package atomfastimport

import (
	"errors"
	"fmt"

	"github.com/matveynator/chicha-isotope-map/pkg/database"
	"github.com/matveynator/chicha-isotope-map/pkg/environment"
)

const UnknownDeviceName = "Unknown"

// The old HTML importer could store a CSS fragment as a device name.
const LegacyInvalidDeviceName = "before {"

// AtomCloud sends parallel columns. Optional measurements may be absent or null.
type trackPoints struct {
	Timestamp            []*int64   `json:"t"`
	Latitude             []*float64 `json:"lat"`
	Longitude            []*float64 `json:"lng"`
	DoseRate             []*float64 `json:"dose"`
	CountRate            []*float64 `json:"cps"`
	Altitude             []*float64 `json:"alt"`
	Accuracy             []*float64 `json:"acc"`
	Temperature          []*float64 `json:"temp"`
	Speed                []*float64 `json:"speed"`
	DeviceCode           []*int     `json:"dv"`
	SearchMode           []*int     `json:"sm"`
	Sensitivity          []*float64 `json:"sens"`
	SearchErrorPercent   []*float64 `json:"err"`
	MagneticField        []*float64 `json:"mag"`
	MagneticAccuracyCode []*int     `json:"magAcc"`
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
		length int
	}{
		{"cps", len(points.CountRate)}, {"alt", len(points.Altitude)}, {"acc", len(points.Accuracy)},
		{"temp", len(points.Temperature)}, {"speed", len(points.Speed)}, {"dv", len(points.DeviceCode)},
		{"sm", len(points.SearchMode)}, {"sens", len(points.Sensitivity)}, {"err", len(points.SearchErrorPercent)},
		{"mag", len(points.MagneticField)}, {"magAcc", len(points.MagneticAccuracyCode)},
	} {
		if column.length != 0 && column.length != count {
			return nil, fmt.Errorf("AtomCloud measurement column %q has the wrong length", column.name)
		}
	}
	if deviceName == "" {
		deviceName = UnknownDeviceName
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
		if speed := optionalReading(points.Speed, index); speed != nil && *speed >= 0 {
			marker.Original.Speed = speed
		}
		if telemetry := points.instrumentTelemetry(index); telemetry != nil {
			marker.Detector = telemetry.DeviceModel
			marker.Original.AtomCloud = telemetry
			if deviceName == UnknownDeviceName && marker.Detector != "" {
				marker.DeviceName = marker.Detector
			}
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

func (points trackPoints) instrumentTelemetry(index int) *environment.AtomCloudTelemetry {
	telemetry := environment.AtomCloudTelemetry{
		DeviceCode:           optionalReading(points.DeviceCode, index),
		SearchMode:           optionalReading(points.SearchMode, index),
		Sensitivity:          optionalReading(points.Sensitivity, index),
		SearchErrorPercent:   optionalReading(points.SearchErrorPercent, index),
		MagneticField:        optionalReading(points.MagneticField, index),
		MagneticAccuracyCode: optionalReading(points.MagneticAccuracyCode, index),
	}
	if telemetry == (environment.AtomCloudTelemetry{}) {
		return nil
	}
	if telemetry.DeviceCode != nil {
		telemetry.DeviceModel = atomDeviceName(*telemetry.DeviceCode)
	}
	return &telemetry
}

func optionalReading[T any](column []*T, index int) *T {
	if len(column) == 0 {
		return nil
	}
	return column[index]
}
