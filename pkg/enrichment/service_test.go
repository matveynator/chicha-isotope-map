package enrichment

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/matveynator/chicha-isotope-map/pkg/database"
	_ "github.com/matveynator/chicha-isotope-map/pkg/database/drivers"
	"github.com/matveynator/chicha-isotope-map/pkg/dem"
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

func TestAircraftConfirmedBySustainedHighSpeedClearance(t *testing.T) {
	config := database.Config{DBType: "sqlite", DBPath: filepath.Join(t.TempDir(), "mixed-flight.db")}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}
	for _, track := range []string{"sustained", "single-spike"} {
		var points []database.Marker
		for i := range 24 {
			points = append(points, database.Marker{
				TrackID: track, Date: 1700000000 + int64(i)*5,
				Lat: 45, Lon: 10 + float64(i)/100, Speed: 821 / 3.6, DoseRate: .15,
			})
		}
		if err := store.InsertMarkersBulk(t.Context(), nil, points, store.Driver, 100, nil, database.WorkloadArchive); err != nil {
			t.Fatal(err)
		}
		stored, err := store.EnvironmentMarkers(t.Context(), track, 0, 100)
		if err != nil {
			t.Fatal(err)
		}
		var records []database.EnvironmentRecord
		for i, point := range stored {
			clearance := "5"
			if i == 8 || track == "sustained" && i >= 8 && i <= 14 {
				clearance = "8000"
			}
			details := environment.Details{Environment: &environment.Result{Terrain: environment.Terrain{Relative: environment.Number(clearance)}}}
			records = append(records, database.EnvironmentRecord{Key: key(point), Payload: details})
		}
		if err := store.SaveEnvironmentRecords(t.Context(), "measurement", records); err != nil {
			t.Fatal(err)
		}
		if err := classifyAircraftTrack(t.Context().Done(), store, t.Context(), track); err != nil {
			t.Fatal(err)
		}
	}
	status, err := store.TrackAircraftStatuses(t.Context(), []string{"sustained", "single-spike"})
	if err != nil || status["sustained"] != database.AircraftConfirmed || status["single-spike"] != database.AircraftGround {
		t.Fatalf("classifications: %v, %v", status, err)
	}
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
		speeds    []database.SpeedRange
		want      int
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

func TestQueuedTerrainCompletesWhenWeatherBudgetIsExhausted(t *testing.T) {
	config := database.Config{DBType: "sqlite", DBPath: filepath.Join(t.TempDir(), "terrain-quota.db")}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}
	const archive = "https://weather.example/archive"
	const track = "helicopter"
	boundary := t.Context()
	marker := database.Marker{TrackID: track, Date: 1704150000, Lat: 49.1, Lon: 14.3, Speed: 25, DoseRate: .12,
		Original: &environment.Original{Format: "BNRDD", Datum: "MSL", Fix: "A", Altitude: environment.Number("500")}}
	if err := store.InsertMarkersBulk(boundary, nil, []database.Marker{marker}, store.Driver, 100, nil, database.WorkloadArchive); err != nil {
		t.Fatal(err)
	}
	if err := store.QueueTrackRefresh(boundary, track); err != nil {
		t.Fatal(err)
	}
	if err := reserveQuota(store, "weather-v1:"+archive, time.Now(), 6000, 6000); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	requests := make(chan dem.Request)
	demDone := make(chan struct{})
	go func() {
		defer close(demDone)
		for {
			select {
			case <-stop:
				return
			case request := <-requests:
				elevations := make([]dem.Elevation, len(request.Points))
				for index := range elevations {
					elevations[index] = dem.Elevation{Metres: 385, Valid: true}
				}
				select {
				case <-request.Session:
				case request.Reply <- dem.Result{Elevations: elevations}:
				}
			}
		}
	}()
	aircraft := make(chan AircraftRequest)
	aircraftDone := StartAircraft(stop, store, aircraft, false, t.Logf)
	weatherWaiting := make(chan struct{}, 1)
	logf := func(format string, args ...any) {
		if strings.Contains(fmt.Sprintf(format, args...), "daily provider budget exhausted") {
			select {
			case weatherWaiting <- struct{}{}:
			default:
			}
		}
	}
	done := Start(stop, store, Config{DEM: requests, Aircraft: aircraft, Log: logf, Providers: environment.Providers{Archive: archive}})
	defer func() { close(stop); <-done; <-aircraftDone; <-demDone }()
	select {
	case <-weatherWaiting:
	case <-time.After(5 * time.Second):
		t.Fatal("weather did not reach its exhausted budget")
	}
	deadline := time.Now().Add(5 * time.Second)
	for {
		key, _, _, err := store.NextTrackRefresh(boundary)
		if err != nil {
			t.Fatal(err)
		}
		if key == "" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("terrain queue remained blocked by the weather budget")
		}
		time.Sleep(25 * time.Millisecond)
	}

	markers, err := store.EnvironmentMarkers(boundary, track, 0, 10)
	if err != nil || len(markers) != 1 {
		t.Fatalf("raw measurements: %d, %v", len(markers), err)
	}
	if err := store.HydrateEnvironment(boundary, markers); err != nil {
		t.Fatal(err)
	}
	altitude := environment.AltitudeForMarker(*markers[0].Environmental, nil)
	if altitude.AboveGround == nil || *altitude.AboveGround != 115 || altitude.AirTemperature != nil {
		t.Fatalf("terrain projection depends on unavailable weather: %+v", altitude)
	}
	statuses, err := store.TrackAircraftStatuses(boundary, []string{track})
	if err != nil || statuses[track] != database.AircraftConfirmed {
		t.Fatalf("aircraft projection: %v, %v", statuses, err)
	}
	_, weatherTrack, after, err := store.NextTrackWeather(boundary)
	if err != nil || weatherTrack != track || after != 0 {
		t.Fatalf("weather stage did not stay queued: %q, %d, %v", weatherTrack, after, err)
	}
}

func TestTerrainQueueLetsReadyTrackPassMissingTiles(t *testing.T) {
	config := database.Config{DBType: "sqlite", DBPath: filepath.Join(t.TempDir(), "terrain-queue.db")}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}
	boundary := t.Context()
	for _, track := range []string{"a", "b", "c", "ready"} {
		lat := 45.0
		if track == "ready" {
			lat = 46
		}
		marker := database.Marker{TrackID: track, Date: 1704150000, Lat: lat, Lon: 10, Speed: 25, DoseRate: .12,
			Original: &environment.Original{Format: "BNRDD", Datum: "MSL", Fix: "A", Altitude: environment.Number("500")}}
		if err := store.InsertMarkersBulk(boundary, nil, []database.Marker{marker}, store.Driver, 100, nil, database.WorkloadArchive); err != nil {
			t.Fatal(err)
		}
		if err := store.QueueTrackRefresh(boundary, track); err != nil {
			t.Fatal(err)
		}
	}

	stop := make(chan struct{})
	requests := make(chan dem.Request)
	demDone := make(chan struct{})
	go func() {
		defer close(demDone)
		for {
			select {
			case <-stop:
				return
			case request := <-requests:
				result := dem.Result{Elevations: make([]dem.Elevation, len(request.Points))}
				for index, point := range request.Points {
					if point.Lat == 46 {
						result.Elevations[index] = dem.Elevation{Metres: 385, Valid: true}
					} else {
						result.Err = dem.ErrDownloading
					}
				}
				select {
				case <-request.Session:
				case request.Reply <- result:
				}
			}
		}
	}()
	aircraft := make(chan AircraftRequest)
	aircraftDone := StartAircraft(stop, store, aircraft, false, t.Logf)
	terrainDone := startTrackTerrain(stop, store, Config{DEM: requests, Aircraft: aircraft})
	defer func() { close(stop); <-terrainDone; <-aircraftDone; <-demDone }()

	deadline := time.Now().Add(4 * time.Second)
	for {
		statuses, err := store.TrackAircraftStatuses(boundary, []string{"ready"})
		if err != nil {
			t.Fatal(err)
		}
		if statuses["ready"] == database.AircraftConfirmed {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("an available tile had to wait for other tracks' missing tiles")
		}
		time.Sleep(25 * time.Millisecond)
	}
	_, waitingTrack, after, err := store.NextTrackRefresh(boundary)
	if err != nil || waitingTrack != "a" || after != 0 {
		t.Fatalf("the missing tile lost its retry: %q, %d, %v", waitingTrack, after, err)
	}
}

func TestTerrainCardReusesStoredHeightsOnRepeat(t *testing.T) {
	config := database.Config{DBType: "sqlite", DBPath: filepath.Join(t.TempDir(), "stored-heights.db")}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	boundary := t.Context()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}
	const track = "repeat"
	markers := []database.Marker{{TrackID: track, Date: 1704150000, Lat: 49.5, Lon: 14.5, Speed: 25, DoseRate: .12,
		Original: &environment.Original{Format: "BNRDD", Datum: "MSL", Fix: "A", Altitude: environment.Number("500")}}}
	if err := store.InsertMarkersBulk(boundary, nil, markers, store.Driver, 100, nil, database.WorkloadArchive); err != nil {
		t.Fatal(err)
	}
	markers, err = store.EnvironmentMarkers(boundary, track, 0, 10)
	if err != nil || len(markers) != 1 {
		t.Fatalf("raw markers: %d, %v", len(markers), err)
	}

	stop := make(chan struct{})
	requests := make(chan dem.Request, 1)
	elevations := []dem.Elevation{{Metres: 385, Valid: true}}
	go func() {
		select {
		case <-stop:
		case request := <-requests:
			request.Reply <- dem.Result{Elevations: elevations}
		}
	}()
	cfg := Config{DEM: requests, DEMModel: dem.SRTM90}
	if _, err := saveLocalTerrain(stop, store, cfg, markers, 0, false, false, nil); err != nil {
		t.Fatalf("first terrain calculation: %v", err)
	}
	close(stop)
	if _, err := saveLocalTerrain(stop, store, cfg, markers, 0, false, false, nil); err != nil {
		t.Fatalf("stored terrain was not reused: %v", err)
	}
	if err := store.LoadMarkerCards(boundary, markers); err != nil {
		t.Fatal(err)
	}
	altitude := markers[0].PopupAltitude
	if altitude == nil || environment.Value(altitude.SeaLevel) != 500 || environment.Value(altitude.AboveGround) != 115 {
		t.Fatalf("incorrect saved card: %+v", altitude)
	}
}

func TestLiveTerrainUsesIndependentCursor(t *testing.T) {
	config := database.Config{DBType: "sqlite", DBPath: filepath.Join(t.TempDir(), "live-terrain.db")}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}
	if err := store.InsertRealtimeMeasurement(database.RealtimeMeasurement{
		DeviceID: "test-sensor", Lat: 49, Lon: 14, Value: 12, Unit: "cpm",
		MeasuredAt: 1704150000, FetchedAt: 1704150001,
	}, store.Driver); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	requests := make(chan dem.Request)
	responded := make(chan struct{})
	go func() {
		defer close(responded)
		select {
		case request := <-requests:
			request.Reply <- dem.Result{Elevations: []dem.Elevation{{Metres: 385, Valid: true}}}
		case <-stop:
		}
	}()
	terrainDone := startTrackTerrain(stop, store, Config{Live: true, DEM: requests})
	defer func() { close(stop); <-terrainDone; <-responded }()

	boundary := t.Context()
	markers, err := store.EnvironmentLiveMarkers(boundary, 0, 10)
	if err != nil || len(markers) != 1 {
		t.Fatalf("live markers: %d, %v", len(markers), err)
	}
	ticker := time.NewTicker(20 * time.Millisecond)
	defer ticker.Stop()
	timeout := time.After(4 * time.Second)
	for {
		select {
		case <-timeout:
			t.Fatal("live terrain did not run without the weather worker")
		case <-ticker.C:
		}
		if err := store.HydrateEnvironment(boundary, markers); err != nil {
			t.Fatal(err)
		}
		result := markers[0].Environmental.Environment
		if result != nil && result.Ground != nil {
			if *result.Ground != 385 || result.Dataset != "srtm90m" {
				t.Fatalf("wrong terrain for realtime marker: %+v", result.Terrain)
			}
			break
		}
	}
}

func TestTerrainRefreshReanalyzesStoredWeatherAfterTileArrives(t *testing.T) {
	config := database.Config{DBType: "sqlite", DBPath: filepath.Join(t.TempDir(), "deferred-analysis.db")}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	boundary := t.Context()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}
	const track = "deferred-terrain"
	var markers []database.Marker
	for index := range 5 {
		markers = append(markers, database.Marker{
			TrackID: track, Date: 1704150000 + int64(index)*15, Lat: 49.5,
			Lon: 14.5 + float64(index)*.006, Speed: 25, DoseRate: .12,
			Original: &environment.Original{Format: "BNRDD", Datum: "MSL", Fix: "A", Altitude: environment.Number("500"), VerticalError: environment.Number("3")},
		})
	}
	if err := store.InsertMarkersBulk(boundary, nil, markers, store.Driver, 100, nil, database.WorkloadArchive); err != nil {
		t.Fatal(err)
	}
	markers, err = store.EnvironmentMarkers(boundary, track, 0, 10)
	if err != nil || len(markers) != 5 {
		t.Fatalf("raw markers: %d, %v", len(markers), err)
	}
	stop := make(chan struct{})
	weatherJobs := make(chan weatherJob)
	weatherDone := make(chan struct{})
	go func() {
		defer close(weatherDone)
		select {
		case job := <-weatherJobs:
			results := make([]environment.Weather, len(job.Queries))
			for index := range results {
				results[index] = environment.Weather{AirTemperature: environment.Number("-2")}
			}
			job.Reply <- weatherReply{Weather: results}
		case <-stop:
		}
	}()
	demRequests := make(chan dem.Request)
	demDone := make(chan struct{})
	go func() {
		defer close(demDone)
		select {
		case request := <-demRequests:
			results := make([]dem.Elevation, len(request.Points))
			results[0] = dem.Elevation{Metres: 370, Valid: true}
			request.Reply <- dem.Result{Elevations: results, Err: dem.ErrDownloading}
		case <-stop:
			return
		}
		select {
		case request := <-demRequests:
			results := make([]dem.Elevation, len(request.Points))
			for index := range results {
				results[index] = dem.Elevation{Metres: 370, Valid: true}
			}
			request.Reply <- dem.Result{Elevations: results}
		case <-stop:
		}
	}()
	aircraftRequests := make(chan AircraftRequest)
	aircraftDone := StartAircraft(stop, store, aircraftRequests, false, t.Logf)
	defer func() { close(stop); <-weatherDone; <-demDone; <-aircraftDone }()

	cfg := Config{DEM: demRequests, Aircraft: aircraftRequests}
	if err := refreshObservations(stop, store, cfg, weatherJobs, nil, markers, time.Now(), false); err != nil {
		t.Fatal(err)
	}
	bounds := database.Bounds{MinLat: 49, MinLon: 14, MaxLat: 50, MaxLon: 15}
	airborne, err := store.EnvironmentAirborne(boundary, track, bounds, 0, 0, 10)
	if err != nil || len(airborne) != 0 {
		t.Fatalf("classified before the tile arrived: %d, %v", len(airborne), err)
	}

	result := refreshLocalTrack(stop, store, cfg, track, 0, true, nil)
	if !errors.Is(result.Err, dem.ErrDownloading) || result.After != 0 {
		t.Fatalf("incomplete tile lookup advanced the page: %+v", result)
	}
	result = refreshLocalTrack(stop, store, cfg, track, 0, true, nil)
	if result.Err != nil || result.After == 0 || result.Terrain.Ground.Added.Count != len(markers) {
		t.Fatalf("saved the terrain page: %+v", result)
	}
	result = refreshLocalTrack(stop, store, cfg, track, result.After, true, nil)
	if result.Err != nil || !result.Complete {
		t.Fatalf("finished the terrain job: %+v", result)
	}
	if _, err := processTerrainAnalysis(stop, store, cfg); err != nil {
		t.Fatal(err)
	}

	airborne, err = store.EnvironmentAirborne(boundary, track, bounds, 0, 0, 10)
	if err != nil || len(airborne) != 5 {
		t.Fatalf("deferred flight analysis classified %d markers: %v", len(airborne), err)
	}
	if err := store.HydrateEnvironment(boundary, markers); err != nil {
		t.Fatal(err)
	}
	if weather := markers[0].Environmental.Environment; weather == nil || environment.Value(weather.AirTemperature) != -2 {
		t.Fatalf("stored weather was lost: %+v", weather)
	}
}

func TestAircraftReviewIsDurableAndReactsToEvidence(t *testing.T) {
	for _, driver := range []string{"sqlite", "chai"} {
		t.Run(driver, func(t *testing.T) { testAircraftReview(t, driver) })
	}
}

func testAircraftReview(t *testing.T, driver string) {
	t.Helper()
	config := database.Config{DBType: driver, DBPath: filepath.Join(t.TempDir(), "review.db")}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { store.DB.Close() }()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}
	const track = "incremental-aircraft"
	ctx := t.Context()
	markers := make([]database.Marker, 10)
	for index := range markers {
		markers[index] = database.Marker{TrackID: track, Date: int64(index + 1), Lat: 45, Lon: 10,
			Original: &environment.Original{Altitude: environment.Number("20"), Datum: "AGL"}}
	}
	if err := store.InsertMarkersBulk(ctx, nil, markers, store.Driver, 100, nil, database.WorkloadUserUpload); err != nil {
		t.Fatal(err)
	}
	page, err := store.EnvironmentMarkers(ctx, track, 0, 100)
	if err != nil || len(page) != len(markers) {
		t.Fatalf("fixture markers: %d %v", len(page), err)
	}

	check := func(want database.AircraftStatus) {
		t.Helper()
		if err := reviewAircraftTrack(nil, store, ctx, track, "srtm90", false, nil); err != nil {
			t.Fatal(err)
		}
		status, err := store.TrackAircraftStatuses(ctx, []string{track})
		if err != nil || status[track] != want {
			t.Fatalf("classification %v, want %v (%v)", status, want, err)
		}
	}
	version := func() int64 {
		t.Helper()
		var version int64
		if err := store.DB.QueryRow("SELECT version FROM environment_records WHERE kind='plane-review-v1' AND record_key=?", track).Scan(&version); err != nil {
			t.Fatal(err)
		}
		return version
	}

	check(database.AircraftConfirmed)
	first := version()
	if err := store.DB.Close(); err != nil {
		t.Fatal(err)
	}
	store, err = database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	check(database.AircraftConfirmed)
	if version() != first {
		t.Fatal("restart reclassified unchanged evidence")
	}

	terrain := make([]database.EnvironmentRecord, 2)
	for index := range terrain {
		terrain[index] = database.EnvironmentRecord{Key: key(page[index]), Payload: environment.Terrain{Relative: environment.Number("10")}}
	}
	if err := store.SaveAircraftInputs(ctx, database.LocalTerrainKind, terrain, map[string]struct{}{track: {}}); err != nil {
		t.Fatal(err)
	}
	dirty, err := store.DirtyAircraftTracks(ctx, "", 8)
	if err != nil || len(dirty) != 1 || dirty[0] != track {
		t.Fatalf("new altitude revision was not queued: %v, %v", dirty, err)
	}
	check(database.AircraftGround)
	dirty, err = store.DirtyAircraftTracks(ctx, "", 8)
	if err != nil || len(dirty) != 0 {
		t.Fatalf("reviewed altitude revision remained queued: %v, %v", dirty, err)
	}

	if _, err := store.DB.Exec("DELETE FROM markers WHERE id=?", page[0].ID); err != nil {
		t.Fatal(err)
	}
	check(database.AircraftConfirmed)
	if err := reviewAircraftTrack(nil, store, ctx, track, "copernicus30", false, nil); err != nil {
		t.Fatal(err)
	}
	reviews, err := store.EnvironmentRecords(ctx, "plane-review-v1", []string{track}, database.WorkloadEnvironment)
	if err != nil || !strings.Contains(string(reviews[track]), "copernicus30") {
		t.Fatalf("DEM model did not invalidate review: %v %v", reviews, err)
	}
}
