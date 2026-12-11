package database

import (
	"fmt"
	"path/filepath"
	"testing"

	"github.com/matveynator/chicha-isotope-map/pkg/environment"
)

func TestMarkerCardStreamReturnsStoredReadingsOnZoomLayers(t *testing.T) {
	config := Config{DBType: "sqlite", DBPath: filepath.Join(t.TempDir(), "marker-cards.db")}
	store, err := NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	boundary := t.Context()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}

	const track = "flight"
	var markers []Marker
	var terrain, weather []EnvironmentRecord
	for index := range 290 {
		point := Marker{TrackID: track, Date: 1704150000, Lat: 49.5, Lon: 14.5, Speed: 25, DoseRate: .12 + float64(index)/100, CountRate: 42, DeviceID: "private"}
		aggregate := point
		aggregate.Zoom = 14
		markers = append(markers, point, aggregate)
		key := MarkerCardKey(point)
		clearance := float64(index) + 10.1
		seaLevel := 487 + float64(index)
		terrain = append(terrain, EnvironmentRecord{Key: key, Payload: environment.MarkerAltitude{SeaLevel: &seaLevel, AboveGround: &clearance}})
		weather = append(weather, EnvironmentRecord{Key: key, Payload: environment.MarkerAltitude{AirTemperature: environment.Number("-2"), SnowDepthMM: environment.Number("40")}})
	}
	if err := store.InsertMarkersBulk(boundary, nil, markers, store.Driver, 100, nil, WorkloadUserUpload); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveEnvironmentRecords(boundary, MarkerCardTerrainKind, terrain); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveEnvironmentRecords(boundary, MarkerCardWeatherKind, weather); err != nil {
		t.Fatal(err)
	}
	for _, zoom := range []int{0, 14} {
		t.Run(fmt.Sprint(zoom), func(t *testing.T) {
			points, failures := store.StreamMarkerCards(t.Context(), track, zoom, Bounds{MinLat: 49, MinLon: 14, MaxLat: 50, MaxLon: 15}, nil, AircraftUnfiltered)
			count := 0
			for point := range points {
				altitude := point.PopupAltitude
				if altitude == nil || environment.Value(altitude.SeaLevel) != 487+float64(count) ||
					environment.Value(altitude.AboveGround) != 10.1+float64(count) ||
					environment.Value(altitude.AirTemperature) != -2 || environment.Value(altitude.SnowDepthMM) != 40 {
					t.Errorf("marker %d: stored readings missing or mismatched: %+v", count, altitude)
				}
				if point.DeviceID != "" {
					t.Error("map card exposed a device ID")
				}
				count++
			}
			if err := <-failures; err != nil || count != 290 {
				t.Fatalf("streamed %d markers: %v", count, err)
			}
		})
	}
}
