package atomfastimport

import (
	"errors"
	"fmt"

	"github.com/matveynator/chicha-isotope-map/pkg/database"
	"github.com/matveynator/chicha-isotope-map/pkg/environment"
)

// AtomCloud sends parallel columns. Optional measurements may be absent or null.
type trackPoints struct {
	Timestamp   []*int64   `json:"t"`
	Latitude    []*float64 `json:"lat"`
	Longitude   []*float64 `json:"lng"`
	DoseRate    []*float64 `json:"dose"`
	CountRate   []*float64 `json:"cps"`
	Altitude    []*float64 `json:"alt"`
	Accuracy    []*float64 `json:"acc"`
	Temperature []*float64 `json:"temp"`
}

func (points trackPoints) markers(deviceName string) ([]database.Marker, error) {
	count := len(points.Timestamp)
	if count == 0 {
		return nil, errors.New("no AtomCloud measurements")
	}
	if len(points.Latitude) != count || len(points.Longitude) != count || len(points.DoseRate) != count {
		return nil, errors.New("AtomCloud measurement columns have different lengths")
	}
	for _, column := range []struct {
		name   string
		values []*float64
	}{
		{"cps", points.CountRate}, {"alt", points.Altitude}, {"acc", points.Accuracy}, {"temp", points.Temperature},
	} {
		if len(column.values) != 0 && len(column.values) != count {
			return nil, fmt.Errorf("AtomCloud measurement column %q has the wrong length", column.name)
		}
	}
	if deviceName == "" {
		deviceName = "AtomFast"
	}
	markers := make([]database.Marker, 0, count)
	for index, timestamp := range points.Timestamp {
		latitude, longitude, doseRate := points.Latitude[index], points.Longitude[index], points.DoseRate[index]
		if timestamp == nil || *timestamp <= 0 || latitude == nil || longitude == nil || doseRate == nil ||
			*latitude < -90 || *latitude > 90 || *longitude < -180 || *longitude > 180 || *doseRate < 0 {
			continue
		}
		marker := database.Marker{
			Lat: *latitude, Lon: *longitude, Date: *timestamp / 1000, DoseRate: *doseRate,
			DoseRateValid: true, DeviceName: deviceName,
			Original: &environment.Original{
				Format: "atomcloud-v2", TimestampMillis: timestamp,
				Altitude: optionalReading(points.Altitude, index), Temperature: optionalReading(points.Temperature, index),
			},
		}
		if accuracy := optionalReading(points.Accuracy, index); accuracy != nil && *accuracy > 0 {
			marker.Original.HorizontalError = accuracy
		}
		if cps := optionalReading(points.CountRate, index); cps != nil && *cps >= 0 {
			marker.CountRate, marker.Original.CountRate = *cps, cps
		}
		markers = append(markers, marker)
	}
	if len(markers) == 0 {
		return nil, errors.New("no valid AtomCloud measurements")
	}
	return markers, nil
}

func optionalReading(column []*float64, index int) *float64 {
	if len(column) == 0 {
		return nil
	}
	return column[index]
}
