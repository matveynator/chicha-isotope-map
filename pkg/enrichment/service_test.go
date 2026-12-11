package enrichment

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/matveynator/chicha-isotope-map/pkg/database"
	_ "github.com/matveynator/chicha-isotope-map/pkg/database/drivers"
	"github.com/matveynator/chicha-isotope-map/pkg/environment"
)

func TestTerrainBatchAssociatesAndCachesSamples(t *testing.T) {
	config := database.Config{DBType: "sqlite", DBPath: filepath.Join(t.TempDir(), "terrain.db")}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}

	stop := make(chan struct{})
	timer := time.AfterFunc(5*time.Second, func() { close(stop) })
	defer timer.Stop()

	providers := Config{Providers: environment.Providers{Elevation: "test"}}
	const terrainKind = "dem-v1:test"
	cachedHeight := environment.Number("20")
	err = store.SaveEnvironmentRecords(context.Background(), terrainKind, []database.EnvironmentRecord{
		{Key: "45.0000000,10.0000000", Payload: environment.Terrain{Ground: cachedHeight}},
	})
	if err != nil {
		t.Fatal(err)
	}

	markers := []database.Marker{
		{Lat: 45, Lon: 10},
		{Lat: 100, Lon: 20},
		{Lat: 46, Lon: 11},
		{Lat: 47, Lon: 12},
	}
	jobs := make(chan terrainJob)
	requested := make(chan []environment.Location, 1)
	go func() {
		select {
		case <-stop:
		case job := <-jobs:
			requested <- job.Locations
			job.Reply <- terrainReply{Terrain: []environment.Terrain{
				{Ground: environment.Number("0"), Dataset: "srtm30m"},
				{Ground: environment.Number("-12"), Dataset: "srtm30m"},
			}}
		}
	}()

	now := time.Now().UTC()
	samples, err := pageTerrain(stop, store, providers, jobs, markers, now)
	if err != nil {
		t.Fatal(err)
	}
	locations := <-requested
	if len(locations) != 2 || locations[0].Lat != 46 || locations[1].Lat != 47 {
		t.Fatalf("unexpected terrain requests: %+v", locations)
	}
	assertSamples := func(samples []environment.Terrain) {
		t.Helper()
		if len(samples) != 4 ||
			environment.Value(samples[0].Ground) != 20 || samples[1].Ground != nil ||
			samples[2].Ground == nil || *samples[2].Ground != 0 ||
			environment.Value(samples[3].Ground) != -12 {
			t.Fatalf("terrain samples don't match their original positions: %+v", samples)
		}
	}
	assertSamples(samples)

	cached, err := pageTerrain(stop, store, providers, nil, markers, now)
	if err != nil {
		t.Fatalf("second batch did not use the persistent cache: %v", err)
	}
	assertSamples(cached)
}

func TestAircraftTrackAltitudeProjection(t *testing.T) {
	config := database.Config{DBType: "sqlite", DBPath: filepath.Join(t.TempDir(), "aircraft.db")}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}
	boundary := t.Context()
	stop := make(chan struct{})
	const track = "slow-aircraft"
	var raw []database.Marker
	for index := range 10 {
		raw = append(raw, database.Marker{
			TrackID: track, Date: 1700000000 + int64(index), Lat: 45, Lon: 10,
			Speed: 3, DoseRate: .1, CountRate: 3,
		})
	}
	raw = append(raw,
		database.Marker{TrackID: "speed-aircraft", Date: 1700000000, Lat: 45, Lon: 11, Speed: 90, DoseRate: .1},
		database.Marker{TrackID: "walking", Date: 1700000000, Lat: 45, Lon: 12, Speed: 3, DoseRate: .1},
	)
	if err := store.InsertMarkersBulk(boundary, nil, raw, store.Driver, 100, nil, database.WorkloadUserUpload); err != nil {
		t.Fatal(err)
	}
	stored, err := store.EnvironmentMarkers(boundary, track, 0, 100)
	if err != nil || len(stored) != 10 {
		t.Fatalf("raw markers: %d, %v", len(stored), err)
	}
	markHeight := func(index int, height string) {
		t.Helper()
		details := environment.Details{Environment: &environment.Result{Terrain: environment.Terrain{Relative: environment.Number(height)}}}
		if err := store.SaveEnvironmentRecords(boundary, "measurement", []database.EnvironmentRecord{{Key: key(stored[index]), Payload: details}}); err != nil {
			t.Fatal(err)
		}
	}
	for index := range 9 {
		markHeight(index, "10.1")
	}
	assertPlane := func(want int) {
		t.Helper()
		if err := classifyAircraftTrack(stop, store, boundary, track); err != nil {
			t.Fatal(err)
		}
		for _, mode := range []struct {
			selection database.AircraftSelection
			speeds    []database.SpeedRange
			count     int
		}{
			{database.AircraftInclude, []database.SpeedRange{{Min: 70, Max: 1000}}, 1 + want},
			{database.AircraftExclude, []database.SpeedRange{{Min: 0, Max: 7}}, 11 - want},
		} {
			markers, err := store.GetMarkersByZoomBoundsSpeed(boundary, 0, 44, 9, 46, 13, 0, 0, mode.speeds, store.Driver, mode.selection)
			if err != nil || len(markers) != mode.count {
				t.Fatalf("aircraft selection %v: got %d markers, want %d, error %v", mode.selection, len(markers), mode.count, err)
			}
			stream, failures := store.StreamMarkersByZoomBoundsSpeedOrderedByTrackDate(boundary, 0, 44, 9, 46, 13, 0, 0, mode.speeds, store.Driver, mode.selection)
			count := 0
			for range stream {
				count++
			}
			if err := <-failures; err != nil || count != mode.count {
				t.Fatalf("playback selection %v: got %d markers, want %d, error %v", mode.selection, count, mode.count, err)
			}
		}
	}
	assertPlane(10)
	// Exactly eight of ten points above ten metres is not an aircraft track.
	markHeight(8, "10")
	assertPlane(0)
	markHeight(9, "10.1")
	assertPlane(10)

	// A reviewed ground track cannot appear in the aircraft layer by speed alone.
	if err := store.SaveEnvironmentRecords(boundary, "plane-agl", []database.EnvironmentRecord{{Key: "speed-aircraft", Payload: false}}); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		selection database.AircraftSelection
		speeds []database.SpeedRange
		want int
	}{
		{database.AircraftInclude, []database.SpeedRange{{Min: 70, Max: 1000}}, 10},
		{database.AircraftExclude, []database.SpeedRange{{Min: 7, Max: 70}}, 1},
	} {
		markers, err := store.GetMarkersByZoomBoundsSpeed(boundary, 0, 44, 9, 46, 13, 0, 0, test.speeds, store.Driver, test.selection)
		if err != nil || len(markers) != test.want {
			t.Fatalf("reviewed ground filter: got %d want %d, error %v", len(markers), test.want, err)
		}
	}
}
