package main

import (
	"archive/zip"
	"bytes"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/matveynator/chicha-isotope-map/pkg/database"
	"github.com/matveynator/chicha-isotope-map/pkg/environment"
)

// Limit the expanded data at both archive layers; images and other attachments
// are never extracted to disk or read into memory.
const zrctrkMaxBytes = 128 << 20

func readZRCTRKBytes(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, zrctrkMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > zrctrkMaxBytes {
		return nil, errors.New("ZRCTRK archive entry exceeds size limit")
	}
	return data, nil
}

func zrctrkEntry(data []byte, extension string) ([]byte, error) {
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	var entry *zip.File
	for _, file := range archive.File {
		if file.FileInfo().IsDir() || !strings.EqualFold(path.Ext(file.Name), extension) {
			continue
		}
		if entry != nil {
			return nil, fmt.Errorf("ZRCTRK contains multiple %s entries", extension)
		}
		entry = file
	}
	if entry == nil {
		return nil, fmt.Errorf("ZRCTRK is missing a %s entry", extension)
	}
	if entry.UncompressedSize64 > zrctrkMaxBytes {
		return nil, errors.New("ZRCTRK archive entry exceeds size limit")
	}
	reader, err := entry.Open()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	return readZRCTRKBytes(reader)
}

func parseZRCTRK(r io.Reader) ([]database.Marker, error) {
	raw, err := readZRCTRKBytes(r)
	if err != nil {
		return nil, err
	}
	kmz, err := zrctrkEntry(raw, ".kmz")
	if err != nil {
		return nil, fmt.Errorf("open ZRCTRK: %w", err)
	}
	kml, err := zrctrkEntry(kmz, ".kml")
	if err != nil {
		return nil, fmt.Errorf("open embedded KMZ: %w", err)
	}
	return parseZRCTRKPoints(bytes.NewReader(kml))
}

var (
	zrctrkDose = regexp.MustCompile(`(?i)([0-9]+(?:[.,][0-9]+)?)\s*(мкр/ч|[µμu]r/h|мкзв/ч|[µμu]sv/h)`)
	zrctrkCount = regexp.MustCompile(`(?i)([0-9]+(?:[.,][0-9]+)?)\s*(?:cps|имп\s*/\s*[cс])`)
	zrctrkAccuracy = regexp.MustCompile(`(?i)(?:точность|accuracy)\s*:\s*(?:±|\+/-)?\s*([0-9]+(?:[.,][0-9]+)?)\s*(?:м|m)`)
)

func zrctrkNumber(raw string) *float64 {
	return environment.Number(strings.ReplaceAll(strings.TrimSpace(raw), ",", "."))
}

// The export contains local wall-clock timestamps unless a KML TimeStamp is
// supplied. Use the same fixed track timezone convention as the KML importer.
func parseZRCTRKPoints(r io.Reader) ([]database.Marker, error) {
	decoder := xml.NewDecoder(r)
	var markers []database.Marker
	var location *time.Location
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		element, ok := token.(xml.StartElement)
		if !ok || element.Name.Local != "Placemark" {
			continue
		}
		var point struct {
			Description string `xml:"description"`
			When string `xml:"TimeStamp>when"`
			Point *struct {
				Coordinates string `xml:"coordinates"`
				AltitudeMode string `xml:"altitudeMode"`
			} `xml:"Point"`
		}
		if err := decoder.DecodeElement(&point, &element); err != nil {
			return nil, err
		}
		if point.Point == nil {
			continue
		}
		coords := strings.Split(strings.TrimSpace(point.Point.Coordinates), ",")
		if len(coords) < 2 || len(coords) > 3 {
			return nil, errors.New("ZRCTRK: invalid point coordinates")
		}
		lon, lat := zrctrkNumber(coords[0]), zrctrkNumber(coords[1])
		if lon == nil || lat == nil || *lat < -90 || *lat > 90 || *lon < -180 || *lon > 180 {
			return nil, errors.New("ZRCTRK: invalid point coordinates")
		}
		if location == nil {
			location = getTimeZoneByLongitude(*lon)
			if location == nil {
				location = time.UTC
			}
		}
		doseFields := zrctrkDose.FindStringSubmatch(point.Description)
		countFields := zrctrkCount.FindStringSubmatch(point.Description)
		if doseFields == nil || countFields == nil {
			return nil, errors.New("ZRCTRK: point is missing dose or count rate")
		}
		dose, count := zrctrkNumber(doseFields[1]), zrctrkNumber(countFields[1])
		if dose == nil || count == nil {
			return nil, errors.New("ZRCTRK: invalid measurement")
		}
		doseSv := *dose
		unit := strings.ToLower(doseFields[2])
		if unit == "мкр/ч" || strings.HasSuffix(unit, "r/h") {
			doseSv /= 100
		}
		date := parseDate(point.Description, location)
		if point.When != "" {
			timestamp, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(point.When))
			if err != nil {
				return nil, fmt.Errorf("ZRCTRK: invalid timestamp: %w", err)
			}
			date = timestamp.Unix()
		}
		if date == 0 {
			return nil, errors.New("ZRCTRK: point is missing a valid timestamp")
		}
		original := &environment.Original{Format: "zrctrk", CountRate: count}
		if len(coords) == 3 {
			original.Altitude = zrctrkNumber(coords[2])
			switch strings.TrimSpace(point.Point.AltitudeMode) {
			case "absolute":
				original.Datum = "EGM96"
			case "relativeToGround":
				original.Datum = "AGL"
			}
		}
		if fields := zrctrkAccuracy.FindStringSubmatch(point.Description); fields != nil {
			original.HorizontalError = zrctrkNumber(fields[1])
		}
		markers = append(markers, database.Marker{
			Original: original, DeviceName: rctrkDeviceFamily,
			Lat: *lat, Lon: *lon, Date: date,
			DoseRate: doseSv, DoseRateValid: true, CountRate: *count,
		})
	}
	if len(markers) == 0 {
		return nil, errors.New("ZRCTRK: no measurement points")
	}
	return markers, nil
}

func processZRCTRKFile(file multipart.File, trackID string, db *database.Database, dbType string) (database.Bounds, string, error) {
	markers, err := parseZRCTRK(file)
	if err != nil {
		return database.Bounds{}, trackID, fmt.Errorf("parse ZRCTRK: %w", err)
	}
	logT(trackID, "ZRCTRK", "parsed %d markers", len(markers))
	return processAndStoreMarkers(markers, trackID, db, dbType)
}
