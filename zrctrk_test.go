package main

import (
	"math"
	"os"
	"strings"
	"testing"
	"time"
)

func TestZRCTRKExamples(t *testing.T) {
	tests := []struct {
		name string
		dose, count, altitude, accuracy, lat, lon float64
		date time.Time
	}{
		{"radiacode-zrctrk-reshetikha-excerpt.zrctrk", .0196, 1.39, 107.5, 5, 56.2221065, 43.2916267, time.Date(2026, 8, 26, 14, 34, 24, 0, time.UTC)},
		{"radiacode-zrctrk-vld-excerpt.zrctrk", .0362, 2, 78.5, 13, 56.206557, 43.06923, time.Date(2026, 8, 30, 13, 48, 59, 0, time.UTC)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			file, err := os.Open("rawdata/radiacode/" + test.name)
			if err != nil { t.Fatal(err) }
			defer file.Close()
			markers, err := parseZRCTRK(file)
			if err != nil { t.Fatal(err) }
			if len(markers) != 2 { t.Fatalf("got %d markers, want 2", len(markers)) }
			m := markers[0]
			if m.Original == nil || m.Original.Altitude == nil || m.Original.HorizontalError == nil || m.Original.CountRate == nil {
				t.Fatalf("missing original observations: %+v", m)
			}
			if math.Abs(m.DoseRate-test.dose) > 1e-12 || !m.DoseRateValid ||
				m.CountRate != test.count || *m.Original.CountRate != test.count ||
				*m.Original.Altitude != test.altitude || *m.Original.HorizontalError != test.accuracy ||
				m.Lat != test.lat || m.Lon != test.lon || m.Date != test.date.Unix() ||
				m.DeviceName != "RadiaCode" || m.Original.Datum != "" {
				t.Fatalf("unexpected marker: %+v, original: %+v", m, m.Original)
			}
			if markers[1].Date <= m.Date { t.Fatal("timestamps are not increasing") }
		})
	}
}

func TestZRCTRKInvalidArchive(t *testing.T) {
	if _, err := parseZRCTRK(strings.NewReader("not a ZIP")); err == nil {
		t.Fatal("invalid archive accepted")
	}
}

func TestZRCTRKExplicitTimestampAndUnits(t *testing.T) {
	kml := `<kml><Document><Placemark><Point><coordinates>43,56,0</coordinates><altitudeMode>absolute</altitudeMode></Point><TimeStamp><when>2026-08-26T17:34:24+03:00</when></TimeStamp><description><![CDATA[0,12 µSv/h</br>0 cps</br>Accuracy: ±5 m]]></description></Placemark></Document></kml>`
	markers, err := parseZRCTRKPoints(strings.NewReader(kml))
	if err != nil || len(markers) != 1 { t.Fatalf("markers=%v, err=%v", markers, err) }
	m := markers[0]
	if m.DoseRate != .12 || m.CountRate != 0 || m.Date != time.Date(2026, 8, 26, 14, 34, 24, 0, time.UTC).Unix() || m.Original.Datum != "EGM96" {
		t.Fatalf("unexpected marker: %+v", m)
	}
}
