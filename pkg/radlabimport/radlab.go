package radlabimport

import (
	"context"
	"crypto/sha256"
	"encoding/base32"
	"encoding/csv"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/matveynator/chicha-isotope-map/pkg/database"
	"github.com/matveynator/chicha-isotope-map/pkg/environment"
	"github.com/matveynator/chicha-isotope-map/pkg/importhttp"
)

const endpoint = "https://visualization.osdr.nasa.gov/radlab/api/"
const knowledgebase = "https://visualization.osdr.nasa.gov/radlab/gui/knowledgebase/"

type Dataset struct {
	Instrument string
	Module     string
}

type Series struct {
	Dataset
	Spacecraft string
	Body       string
	Trajectory string
	Family     string
}

func (dataset Dataset) TrackID(month time.Time) string {
	identity := "radlab:ISS:" + month.Format("2006-01") + "\x00" + dataset.Instrument + "\x00" + dataset.Module
	digest := sha256.Sum256([]byte(identity))
	return base32.StdEncoding.EncodeToString(digest[:])[:10]
}

type Sample struct {
	Millis         int64
	Timestamp      string
	Lat, Lon       float64 `json:"-"`
	Dose           float64 `json:"-"`
	Mappable       bool    `json:"-"`
	Latitude       string
	Longitude      string
	AltitudeKM     string
	AbsorbedDose   string
	EquivalentDose string
	Flux           string
	MagneticField  string
	MagneticShell  string
	Family         string `json:"-"`
}

type Batch struct {
	Series map[Series][]Sample
	Digest [sha256.Size]byte
}

func Fetch(boundary context.Context, client *http.Client, from, until time.Time) (Batch, error) {
	req, err := http.NewRequestWithContext(boundary, http.MethodGet, sourceURL(from, until, ""), nil)
	if err != nil {
		return Batch{}, err
	}
	response, err := client.Do(req)
	if err != nil {
		return Batch{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return Batch{}, &importhttp.StatusError{Operation: "RadLab", Code: response.StatusCode, RetryAfter: response.Header.Get("Retry-After")}
	}

	digest := sha256.New()
	batch, err := readCSV(io.TeeReader(response.Body, digest), from, until)
	if err != nil {
		return Batch{}, err
	}
	copy(batch.Digest[:], digest.Sum(nil))
	return batch, nil
}

func sourceURL(from, until time.Time, spacecraft string) string {
	format := func(stamp time.Time) string {
		return url.QueryEscape(stamp.UTC().Format("2006-01-02T15:04:05"))
	}
	fields := url.Values{
		"spacecraft": {spacecraft}, "format": {"csv"}, "celestial_body": {""}, "trajectory": {""},
		"instrument_family": {""}, "module": {""}, "latitude": {""}, "longitude": {""},
		"altitude": {""}, "absorbed_dose_rate": {""}, "dose_equivalent_rate": {""}, "flux": {""}, "b": {""}, "l": {""},
	}
	return endpoint + "?" + fields.Encode() + "&timestamp%3E=" + format(from) + "&timestamp%3C" + format(until)
}

func readCSV(body io.Reader, from, until time.Time) (Batch, error) {
	rows := csv.NewReader(body)
	rows.ReuseRecord = true
	header, err := rows.Read()
	if err != nil {
		return Batch{}, fmt.Errorf("RadLab CSV header: %w", err)
	}
	columns := make(map[string]int, len(header))
	for index, name := range header {
		columns[strings.ToLower(strings.TrimPrefix(strings.TrimSpace(name), "\uFEFF"))] = index
	}
	for _, name := range []string{"timestamp", "spacecraft", "instrument_id", "instrument_family", "module", "celestial_body", "trajectory", "latitude", "longitude", "altitude", "absorbed_dose_rate", "dose_equivalent_rate", "flux"} {
		if _, found := columns[name]; !found {
			return Batch{}, fmt.Errorf("RadLab CSV has no %s column", name)
		}
	}

	batch := Batch{Series: make(map[Series][]Sample)}
	fromMillis, untilMillis := from.UnixMilli(), until.UnixMilli()
	for line := 2; ; line++ {
		row, err := rows.Read()
		if err == io.EOF {
			return batch, nil
		}
		if err != nil {
			return Batch{}, fmt.Errorf("RadLab CSV row %d: %w", line, err)
		}
		field := func(name string) string {
			if index, found := columns[name]; found {
				return strings.TrimSpace(row[index])
			}
			return ""
		}
		dataset := Dataset{Instrument: field("instrument_id"), Module: NormalizeModule(field("module"))}
		series := Series{Dataset: dataset, Spacecraft: field("spacecraft"), Body: field("celestial_body"),
			Trajectory: field("trajectory"), Family: field("instrument_family")}
		if series.Spacecraft == "" || dataset.Instrument == "" {
			return Batch{}, fmt.Errorf("RadLab CSV row %d: missing spacecraft or instrument", line)
		}
		stamp, err := time.Parse(time.RFC3339Nano, field("timestamp"))
		if err != nil {
			stamp, err = time.Parse("2006-01-02T15:04:05", field("timestamp"))
		}
		if err != nil || stamp.UnixMilli() < fromMillis || stamp.UnixMilli() >= untilMillis {
			return Batch{}, fmt.Errorf("RadLab CSV row %d: timestamp outside requested range: %q", line, field("timestamp"))
		}
		latitude, longitude := field("latitude"), field("longitude")
		lat, hasLatitude := number(latitude)
		lon, hasLongitude := number(longitude)
		absorbed, equivalent := field("absorbed_dose_rate"), field("dose_equivalent_rate")
		dose, hasDose := number(equivalent)
		if !hasDose || dose < 0 {
			dose, hasDose = number(absorbed)
		}
		batch.Series[series] = append(batch.Series[series], Sample{
			Millis: stamp.UnixMilli(), Timestamp: stamp.UTC().Format(time.RFC3339Nano),
			Lat: lat, Lon: lon, Dose: dose, Family: field("instrument_family"),
			Mappable: hasLatitude && hasLongitude && math.Abs(lat) <= 90 && math.Abs(lon) <= 180 && hasDose && dose >= 0,
			Latitude: latitude, Longitude: longitude,
			AltitudeKM: field("altitude"), AbsorbedDose: absorbed, EquivalentDose: equivalent, Flux: field("flux"),
			MagneticField: field("b"), MagneticShell: field("l"),
		})
	}
}

func number(raw string) (float64, bool) {
	parsed, err := strconv.ParseFloat(raw, 64)
	return parsed, err == nil && !math.IsNaN(parsed) && !math.IsInf(parsed, 0)
}

func NormalizeModule(module string) string {
	return strings.Join(strings.Fields(module), " ")
}

func (dataset Dataset) MonthMarkers(month time.Time, track string) func(Sample) database.Marker {
	label := "ISS / " + dataset.Instrument
	if dataset.Module != "" {
		label += " / " + dataset.Module
	}
	instrumentURL := knowledgebase + url.PathEscape(dataset.Instrument)
	monthURL := sourceURL(month, month.AddDate(0, 1, 0), "ISS")
	return func(sample Sample) database.Marker {
		stamp := time.UnixMilli(sample.Millis).UTC()
		provenance := map[string]string{
			"instrument_id": dataset.Instrument, "instrument_family": sample.Family, "module": dataset.Module,
			"instrument_url":            instrumentURL,
			"measurement_timestamp_utc": stamp.Format(time.RFC3339Nano),
			"source_url":                monthURL,
			"source_altitude_km":        sample.AltitudeKM, "source_altitude_datum": "not specified by RadLab API",
			"dose_equivalent_rate_uSv_h": sample.EquivalentDose, "absorbed_dose_rate_uGy_h": sample.AbsorbedDose,
			"flux_cm-2_sr-1_s-1": sample.Flux, "dose_kind": "dose-equivalent",
		}
		if equivalent, valid := number(sample.EquivalentDose); !valid || equivalent < 0 {
			provenance["dose_kind"] = "absorbed-proxy"
			provenance["quality_factor"] = "1"
			provenance["warning"] = "Absorbed dose displayed using quality factor 1; not measured dose equivalent."
		}
		original := &environment.Original{Format: "nasa-radlab-csv", Source: "NASA OSDR RadLab", TimestampMillis: &sample.Millis, Provenance: provenance}
		if height, valid := number(sample.AltitudeKM); valid {
			metres := height * 1000
			original.Altitude = &metres
		}
		return database.Marker{
			Original: original, Date: stamp.Unix(), Lat: sample.Lat, Lon: sample.Lon, DoseRate: sample.Dose, DoseRateValid: true,
			TrackID: track, Detector: label, DeviceName: label, Transport: database.OrbitTransport,
		}
	}
}
