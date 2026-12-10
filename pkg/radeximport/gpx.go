package radeximport

import (
	"encoding/xml"
	"errors"
	"io"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/matveynator/chicha-isotope-map/pkg/database"
	"github.com/matveynator/chicha-isotope-map/pkg/environment"
)

const (
	gpxNamespace = "http://www.topografix.com/GPX/1/1"
	xsiNamespace = "http://www.w3.org/2001/XMLSchema-instance"
	radexTime    = "2006-01-02T15:04:05.000Z07:00"
)

var ErrNotRadexGPX = errors.New("GPX does not match the RadexM export")

// ParseGPX recognizes the Android RadexM writer by its complete document structure.
// It omits creator and writes time before ele, which standard GPX 1.1 cannot do.
func ParseGPX(source io.Reader) ([]database.Marker, error) {
	reader := gpxReader{decoder: xml.NewDecoder(source)}
	token, err := reader.next()
	root, ok := token.(xml.StartElement)
	if err != nil || !ok {
		return nil, ErrNotRadexGPX
	}
	explicit, recognized := radexGPXRoot(root)
	if !recognized {
		return nil, ErrNotRadexGPX
	}
	reader.namespace = root.Name.Space
	if !reader.tag("trk", false) {
		return nil, ErrNotRadexGPX
	}
	trackName, ok := reader.text("name")
	if !ok || !reader.tag("trkseg", false) {
		return nil, ErrNotRadexGPX
	}
	if !explicit {
		// The Android app uses the export time as the track name.
		if _, err := time.Parse(radexTime, strings.TrimSpace(trackName)); err != nil {
			return nil, ErrNotRadexGPX
		}
	}

	var markers []database.Marker
	for {
		token, err := reader.next()
		if err != nil {
			return nil, ErrNotRadexGPX
		}
		if end, ok := token.(xml.EndElement); ok && end.Name == reader.name("trkseg") {
			break
		}
		point, ok := token.(xml.StartElement)
		if !ok || point.Name != reader.name("trkpt") {
			return nil, ErrNotRadexGPX
		}
		marker, err := reader.point(point)
		if err != nil {
			return nil, err
		}
		// Phone location placeholders carry no usable position.
		if marker.Original != nil {
			markers = append(markers, marker)
		}
	}
	if !reader.tag("trk", true) || !reader.tag("gpx", true) {
		return nil, ErrNotRadexGPX
	}
	if _, err := reader.next(); err != io.EOF {
		return nil, ErrNotRadexGPX
	}
	if len(markers) == 0 {
		return nil, errors.New("RadexM GPX contains no located measurements")
	}
	return markers, nil
}

func radexGPXRoot(root xml.StartElement) (explicit, recognized bool) {
	if root.Name.Local != "gpx" || (root.Name.Space != gpxNamespace && root.Name.Space != "") {
		return false, false
	}
	var version, schema, creator string
	for _, attribute := range root.Attr {
		switch attribute.Name {
		case xml.Name{Local: "version"}:
			version = attribute.Value
		case xml.Name{Space: xsiNamespace, Local: "schemaLocation"}:
			schema = strings.Join(strings.Fields(attribute.Value), " ")
		case xml.Name{Local: "creator"}:
			creator = strings.ToLower(strings.TrimSpace(attribute.Value))
			if creator != "radexm" && !strings.HasPrefix(creator, "radexm ") {
				return false, false
			}
		case xml.Name{Local: "xmlns"}, xml.Name{Space: "xmlns", Local: "xsi"}:
			// Namespace declarations are resolved by encoding/xml.
		default:
			return false, false
		}
	}
	explicit = creator != ""
	recognized = version == "1.1" &&
		(explicit || (root.Name.Space == gpxNamespace && schema == gpxNamespace+" "+gpxNamespace+"/gpx.xsd"))
	return explicit, recognized
}

type gpxReader struct {
	decoder   *xml.Decoder
	namespace string
}

func (reader gpxReader) next() (xml.Token, error) {
	for {
		token, err := reader.decoder.Token()
		if err != nil {
			return nil, err
		}
		switch token := token.(type) {
		case xml.CharData:
			if strings.TrimSpace(string(token)) != "" {
				return token, nil
			}
		case xml.Comment, xml.ProcInst:
		default:
			return token, nil
		}
	}
}

func (reader gpxReader) name(local string) xml.Name {
	return xml.Name{Space: reader.namespace, Local: local}
}

func (reader gpxReader) tag(local string, closing bool) bool {
	token, err := reader.next()
	if err != nil {
		return false
	}
	if closing {
		end, ok := token.(xml.EndElement)
		return ok && end.Name == reader.name(local)
	}
	start, ok := token.(xml.StartElement)
	return ok && start.Name == reader.name(local) && len(start.Attr) == 0
}

func (reader gpxReader) text(local string) (string, bool) {
	token, err := reader.next()
	start, ok := token.(xml.StartElement)
	if err != nil || !ok || start.Name != reader.name(local) || len(start.Attr) != 0 {
		return "", false
	}
	var content string
	err = reader.decoder.DecodeElement(&content, &start)
	return content, err == nil
}

func (reader gpxReader) point(point xml.StartElement) (database.Marker, error) {
	if len(point.Attr) != 2 {
		return database.Marker{}, ErrNotRadexGPX
	}
	latitude, longitude := math.NaN(), math.NaN()
	for _, attribute := range point.Attr {
		coordinate, err := strconv.ParseFloat(attribute.Value, 64)
		if err != nil {
			continue
		}
		switch attribute.Name {
		case xml.Name{Local: "lat"}:
			latitude = coordinate
		case xml.Name{Local: "lon"}:
			longitude = coordinate
		}
	}
	rawTime, ok := reader.text("time")
	if !ok {
		return database.Marker{}, ErrNotRadexGPX
	}
	rawDose, ok := reader.text("ele")
	if !ok || !reader.tag("trkpt", true) {
		return database.Marker{}, ErrNotRadexGPX
	}
	timestamp, err := time.Parse(radexTime, strings.TrimSpace(rawTime))
	exposure := strings.TrimSpace(rawDose)
	// The exporter rounds exposure rate to whole µR/h before writing ele.
	dose, doseErr := strconv.ParseInt(exposure, 10, 64)
	if err != nil || doseErr != nil {
		return database.Marker{}, ErrNotRadexGPX
	}
	if timestamp.Unix() <= 0 || dose < 0 {
		return database.Marker{}, errors.New("invalid RadexM time or dose")
	}
	if math.IsNaN(latitude) || math.IsNaN(longitude) || math.Abs(latitude) > 90 || math.Abs(longitude) > 180 ||
		(latitude == 0 && longitude == 0) {
		return database.Marker{}, nil
	}
	millis := timestamp.UnixMilli()
	return database.Marker{
		Lat: latitude, Lon: longitude, Date: timestamp.Unix(),
		DoseRate: float64(dose) / 100, DoseRateValid: true, DeviceName: "RADEX",
		Original: &environment.Original{Format: "radexm-gpx", TimestampMillis: &millis},
	}, nil
}
