package enrichment

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/matveynator/chicha-isotope-map/pkg/database"
	"github.com/matveynator/chicha-isotope-map/pkg/dem"
	"github.com/matveynator/chicha-isotope-map/pkg/environment"
)

// A refresh request transfers the right to reply for one page. Its session
// closes when the caller no longer needs the result.
type RefreshRequest struct {
	Track      string
	After      int64
	Stop       <-chan struct{}
	Reply      chan<- RefreshResult
	Checkpoint TerrainCheckpoint
}

// TerrainCheckpoint builds a progress record from the caller's immutable
// snapshot. The terrain worker saves it with the page before replying.
type TerrainCheckpoint func(after int64, terrain TerrainChanges) database.EnvironmentRecord

type RefreshResult struct {
	After           int64
	Complete        bool
	Err             error
	Terrain         TerrainChanges
	CheckpointSaved bool
	Aircraft        database.AircraftStatus
	Spaceflight     bool
}

type TerrainChanges struct {
	Points, Measured  int
	Ground, Clearance environment.HeightChanges
}

func (changes *TerrainChanges) Merge(other TerrainChanges) {
	changes.Points += other.Points
	changes.Measured += other.Measured
	changes.Ground.Merge(other.Ground)
	changes.Clearance.Merge(other.Clearance)
}

type Config struct {
	Refresh      <-chan RefreshRequest
	Aircraft     chan<- AircraftRequest
	ExplicitOnly bool
	Live         bool
	Recover      func(string) error
	Providers    environment.Providers
	DEM          chan<- dem.Request
	DEMModel     dem.Model
	Radius       float64
	Geoid        func(environment.Location) *float64
	Log          func(string, ...any)
}

type cursor struct {
	After     int64
	LiveAfter int64
	NewAfter  int64
	TailSet   bool
	RetryAt   int64
	Attempts  int
	ReviewAt  int64
}

type position struct {
	environment.Location
	Weather   environment.Weather
	CheckedAt time.Time
}

type weatherJob struct {
	Queries []environment.WeatherQuery
	Recent  bool
	Reply   chan weatherReply
}

type weatherReply struct {
	Weather []environment.Weather
	Err     error
}

type terrainJob struct {
	Locations []environment.Location
	Reply     chan terrainReply
}

type terrainReply struct {
	Terrain []environment.Terrain
	Err     error
}

func Start(stop <-chan struct{}, db *database.Database, cfg Config) <-chan struct{} {
	done := make(chan struct{})
	weatherJobs := make(chan weatherJob, 1)
	refresh := cfg.Refresh
	var terrainDone <-chan struct{}
	var terrainJobs chan terrainJob
	if cfg.DEM != nil {
		terrainDone = startTrackTerrain(stop, db, cfg)
		refresh = nil
	} else {
		terrainJobs = make(chan terrainJob, 1)
	}
	go func() {
		for {
			select {
			case <-stop:
				return
			case job := <-weatherJobs:
				select {
				case <-stop:
					return
				default:
				}
				results, err := cfg.Providers.Weather(job.Queries, job.Recent)
				select {
				case <-stop:
					return
				case job.Reply <- weatherReply{results, err}:
				}
			}
		}
	}()
	if terrainJobs != nil {
		go func() {
			for {
				select {
				case <-stop:
					return
				case job := <-terrainJobs:
					select {
					case <-stop:
						return
					default:
					}
					results, err := cfg.Providers.Ground(job.Locations)
					select {
					case <-stop:
						return
					case job.Reply <- terrainReply{results, err}:
					}
				}
			}
		}()
	}
	go func() {
		defer close(done)
		if terrainDone != nil {
			defer func() { <-terrainDone }()
		}
		var state cursor
		if !cfg.ExplicitOnly {
			state = readCursor(db)
		}
		if !cfg.ExplicitOnly && !state.TailSet {
			latest, err := db.LatestEnvironmentMarkerID(context.Background())
			if err == nil {
				state.NewAfter, state.TailSet = latest, true
				_ = saveCursor(db, state)
			}
		}
		tick := 0
		delay := time.Second
		var periodic <-chan time.Time
		if !cfg.ExplicitOnly {
			periodic = time.After(delay)
		}
		var analysisTimer <-chan time.Time
		if !cfg.ExplicitOnly && cfg.DEM != nil {
			analysisTimer = time.After(0)
		}
		var pendingRetry time.Time
		for {
			select {
			case <-stop:
				return
			case request, open := <-refresh:
				if !open {
					refresh = nil
					continue
				}
				select {
				case <-request.Stop:
					continue
				default:
				}
				result := refreshTrackPage(request.Stop, db, cfg, weatherJobs, terrainJobs, request.Track, request.After)
				select {
				case <-stop:
					return
				case <-request.Stop:
				case request.Reply <- result:
				}
			case <-analysisTimer:
				delay, err := processTerrainAnalysis(stop, db, cfg)
				if err != nil && cfg.Log != nil {
					cfg.Log("terrain analysis: %v", err)
				}
				analysisTimer = time.After(delay)
			case <-periodic:
				tick++
				if !time.Now().Before(pendingRetry) && tick%2 == 1 {
					key, track, after, err := db.NextTrackWeather(context.Background())
					if err == nil && key != "" {
						result := refreshWeatherTrackPage(stop, db, cfg, weatherJobs, track, after)
						err = result.Err
						if err == nil {
							err = db.SaveTrackWeather(context.Background(), key, result.After)
						}
						periodic = time.After(time.Second)
					}
					if err != nil {
						pendingRetry = time.Now().Add(RetryDelay(err))
						if cfg.Log != nil {
							cfg.Log("weather refresh %s: %v; retry at %s", track, err, pendingRetry.Format(time.RFC3339))
						}
					}
					if key != "" {
						continue
					}
				}
				nextDelay, err := processPage(stop, db, cfg, weatherJobs, terrainJobs, &state, tick)
				delay = nextDelay
				periodic = time.After(delay)
				if err != nil && cfg.Log != nil {
					cfg.Log("environmental enrichment: %v", err)
				}
			}
		}
	}()
	return done
}

func refreshWeatherTrackPage(stop <-chan struct{}, db *database.Database, cfg Config, weatherJobs chan<- weatherJob, track string, after int64) RefreshResult {
	markers, err := db.EnvironmentMarkers(context.Background(), track, after, 24)
	if err != nil {
		return RefreshResult{After: after, Err: err}
	}
	if len(markers) == 0 {
		return RefreshResult{After: -1, Complete: true}
	}
	if err := refreshObservations(stop, db, cfg, weatherJobs, nil, markers, time.Now().UTC(), true); err != nil {
		return RefreshResult{After: after, Err: err}
	}
	return RefreshResult{After: markers[len(markers)-1].ID}
}

func refreshTrackPage(stop <-chan struct{}, db *database.Database, cfg Config, weatherJobs chan<- weatherJob, terrainJobs chan<- terrainJob, track string, after int64) RefreshResult {
	markers, err := db.EnvironmentMarkers(context.Background(), track, after, 24)
	if err != nil {
		return RefreshResult{After: after, Err: err}
	}
	if len(markers) == 0 {
		err := projectTrackAircraft(stop, cfg.Aircraft, track, false)
		return RefreshResult{After: after, Complete: err == nil, Err: err}
	}
	if err := refreshObservations(stop, db, cfg, weatherJobs, terrainJobs, markers, time.Now().UTC(), true); err != nil {
		return RefreshResult{After: after, Err: err}
	}
	return RefreshResult{After: markers[len(markers)-1].ID}
}

func refreshObservations(stop <-chan struct{}, db *database.Database, cfg Config, weatherJobs chan<- weatherJob, terrainJobs chan<- terrainJob, markers []database.Marker, now time.Time, recheckWeather bool) error {
	var terrain []environment.Terrain
	var terrainErr error
	if terrainJobs != nil {
		terrain, terrainErr = pageTerrain(stop, db, cfg, terrainJobs, markers, now)
	}
	weather, weatherErr := pageWeather(stop, db, cfg, weatherJobs, markers, now, recheckWeather)
	details, err := getDetails(db, markers)
	if err != nil {
		return err
	}
	for index, marker := range markers {
		detail := details[index]
		if detail.Archived == nil && marker.Environmental != nil {
			detail.Archived = marker.Environmental.Archived
		}
		if detail.Original == nil {
			detail.Original = marker.Original
		}
		var geoid *float64
		if cfg.Geoid != nil && detail.Original != nil && detail.Original.Datum == "WGS84" {
			geoid = cfg.Geoid(location(marker))
		}
		result := environment.Value(detail.Environment)
		if weatherErr == nil {
			result.Weather = environment.PreferWeather(weather[index], result.Weather)
		}
		if index < len(terrain) && (terrainErr == nil || terrain[index].Ground != nil) {
			if terrain[index].Ground != nil || result.Ground == nil {
				result.Terrain = environment.CalculateTerrain(environment.Value(detail.Original), terrain[index], geoid)
			}
		}

		detail.Environment = &result
		details[index] = detail
	}
	if err := saveDetails(db, markers, details); err != nil {
		return err
	}
	if err := saveMarkerWeatherCards(db, markers, details); err != nil {
		return err
	}
	if err := analyzeObservations(stop, db, cfg, markers, details); err != nil {
		return err
	}
	return errors.Join(weatherErr, terrainErr)
}

// The weather worker also owns the derived analyses. Pending terrain jobs run
// from stored data even while weather retries are paused by a provider quota.
func processTerrainAnalysis(stop <-chan struct{}, db *database.Database, cfg Config) (time.Duration, error) {
	boundary := context.Background()
	key, job, err := db.NextTerrainAnalysis(boundary)
	if err != nil {
		return time.Minute, err
	}
	if key == "" {
		return time.Second, nil
	}
	markers, err := db.EnvironmentMarkersThrough(boundary, job.Track, job.After, job.Through, 24)
	if err != nil {
		return time.Minute, err
	}
	if len(markers) == 0 {
		if err := db.SaveTerrainAnalysis(boundary, key, job, true); err != nil {
			return time.Minute, err
		}
		return 0, nil
	}
	details, err := getDetails(db, markers)
	if err != nil {
		return time.Minute, err
	}
	if err := analyzeObservations(stop, db, cfg, markers, details); err != nil {
		return time.Minute, err
	}
	job.After = markers[len(markers)-1].ID
	if err := db.SaveTerrainAnalysis(boundary, key, job, false); err != nil {
		return time.Minute, err
	}
	return 0, nil
}

func analyzeObservations(stop <-chan struct{}, db *database.Database, cfg Config, markers []database.Marker, details []environment.Details) error {
	boundary := context.Background()
	flight := make([]database.EnvironmentRecord, 0, len(markers))
	for index, marker := range markers {
		select {
		case <-stop:
			return context.Canceled
		default:
		}
		if marker.RealtimeSource {
			continue
		}
		previous := environment.Value(details[index].Airborne)
		if err := analyzeMarker(db, cfg, marker, &details[index]); err != nil {
			return err
		}
		current := environment.Value(details[index].Airborne)
		if current.Status == "airborne" || previous.Status == "airborne" {
			flight = append(flight, database.EnvironmentRecord{Key: key(marker), Payload: current})
		}
	}
	if err := db.SaveEnvironmentRecords(boundary, "flight", flight); err != nil {
		return err
	}
	return saveDetails(db, markers, details)
}

func saveMarkerWeatherCards(db *database.Database, markers []database.Marker, details []environment.Details) error {
	cards := make([]database.EnvironmentRecord, 0, len(markers))
	for index, marker := range markers {
		if marker.RealtimeSource {
			continue
		}
		weather := environment.Value(details[index].Environment).Weather
		popup := environment.MarkerAltitude{AirTemperature: weather.AirTemperature, SnowDepthMM: weather.SnowDepth}
		if popup.AirTemperature == nil {
			popup.DeviceTemperature = environment.Value(details[index].Original).Temperature
		}
		cards = append(cards, database.EnvironmentRecord{Key: database.MarkerCardKey(marker), Payload: popup})
	}
	return db.SaveMarkerCardRecords(context.Background(), database.MarkerCardWeatherKind, cards, markers)
}

func readCursor(db *database.Database) cursor {
	var state cursor
	records, err := db.EnvironmentRecords(context.Background(), "backfill", []string{"v1"}, database.WorkloadEnvironment)
	if err == nil && records["v1"] != nil {
		_ = json.Unmarshal(records["v1"], &state)
	}
	return state
}

func processPage(stop <-chan struct{}, db *database.Database, cfg Config, weatherJobs chan<- weatherJob, terrainJobs chan<- terrainJob, state *cursor, tick int) (time.Duration, error) {
	now := time.Now().UTC()
	if state.RetryAt > now.Unix() {
		return min(15*time.Second, time.Unix(state.RetryAt, 0).Sub(now)), nil
	}
	markers, cursorType, err := loadPage(db, cfg, *state, tick)
	if err != nil {
		return time.Minute, err
	}
	if len(markers) == 0 {
		// Keep following new IDs while periodically revisiting late commits and recent forecasts.
		if state.ReviewAt == 0 {
			state.ReviewAt = now.Add(24 * time.Hour).Unix()
			err = saveCursor(db, *state)
		} else if now.Unix() >= state.ReviewAt {
			next := *state
			next.After, next.LiveAfter, next.ReviewAt = 0, 0, now.Add(24*time.Hour).Unix()
			if err = saveCursor(db, next); err == nil {
				*state = next
			}
		}
		return 15 * time.Second, err
	}
	if cfg.Recover != nil {
		recoverPage(db, cfg, markers, now)
	}
	if err := refreshObservations(stop, db, cfg, weatherJobs, terrainJobs, markers, now, false); err != nil {
		return deferProviderRetry(db, state, now, err)
	}
	next := *state
	next.RetryAt, next.Attempts = 0, 0
	lastID := markers[len(markers)-1].ID
	switch cursorType {
	case "tail":
		next.NewAfter = lastID
	case "live":
		next.LiveAfter = lastID
	default:
		next.After = lastID
		if next.After > next.NewAfter {
			next.NewAfter = next.After
		}
	}
	if err := saveCursor(db, next); err != nil {
		return time.Minute, err
	}
	*state = next
	return 2 * time.Second, nil
}

func saveCursor(db *database.Database, state cursor) error {
	return db.SaveEnvironmentRecords(context.Background(), "backfill", []database.EnvironmentRecord{{Key: "v1", Payload: state}})
}

func key(marker database.Marker) string {
	return database.EnvironmentMarkerKey(marker)
}

func location(marker database.Marker) environment.Location {
	return environment.Location{Lat: marker.Lat, Lon: marker.Lon}
}

func getDetails(db *database.Database, markers []database.Marker) ([]environment.Details, error) {
	return db.LoadEnvironmentDetails(context.Background(), markers, database.WorkloadEnvironment)
}

func saveDetails(db *database.Database, markers []database.Marker, details []environment.Details) error {
	return db.SaveMeasurementDetails(context.Background(), markers, details)
}

func point(marker database.Marker, details environment.Details) environment.Point {
	model := strings.ToLower(strings.TrimSpace(marker.DeviceName))
	if model == "" {
		model = strings.ToLower(strings.TrimSpace(marker.Detector))
	}
	if model == "radex" || model == "radiacode" {
		// Importers keep a brand for display even when the file has no detector model.
		model = ""
	}
	original := details.Original
	if original == nil {
		original = marker.Original
	}
	// The manufacturer family alone is too broad for count-rate comparisons.
	if original != nil && strings.HasPrefix(original.Format, "BN") {
		switch {
		case original.Format == "BNXRDD":
			model = "bgeigie nx"
		case model == "bgeigie":
			model = "bgeigie nano/zen"
		}
	}
	return environment.Point{ID: marker.ID, Track: marker.TrackID, Unix: marker.Date, Location: location(marker), Model: model, Transport: marker.Transport, Speed: marker.Speed, Original: environment.Value(original), Result: environment.Value(details.Environment), Flight: environment.Value(details.Airborne)}
}

func analyzeMarker(db *database.Database, cfg Config, marker database.Marker, details *environment.Details) error {
	target := point(marker, *details)
	unknown := environment.Flight{Status: "unknown"}
	details.Airborne = &unknown
	details.Snow = nil
	if target.Result.Relative != nil && target.Result.Uncertainty != nil {
		window, err := db.EnvironmentTrackWindow(context.Background(), marker)
		if err != nil {
			return err
		}
		windowDetails, err := getDetails(db, window)
		if err != nil {
			return err
		}
		points := make([]environment.Point, len(window))
		for index, neighbor := range window {
			points[index] = point(neighbor, windowDetails[index])
		}
		environment.ClassifyFlight(points)
		for _, evaluated := range points {
			if evaluated.ID == marker.ID {
				details.Airborne = &evaluated.Flight
				target.Flight = evaluated.Flight
				break
			}
		}
	}
	if target.Flight.Status != "ground" || target.Model == "" || environment.CPS(target.Original) == nil || (target.Result.AirTemperature == nil || *target.Result.AirTemperature > 5) && target.Result.SnowDepth == nil && target.Result.SnowCover == nil && target.Result.SnowWaterEquivalent == nil {
		return nil
	}
	neighbors, err := db.EnvironmentNeighbors(context.Background(), marker, cfg.Radius, 600)
	if err != nil {
		return err
	}
	neighborDetails, err := getDetails(db, neighbors)
	if err != nil {
		return err
	}
	points := make([]environment.Point, len(neighbors))
	for index, neighbor := range neighbors {
		points[index] = point(neighbor, neighborDetails[index])
	}
	details.Snow = environment.AnalyzeSnow(target, points, cfg.Radius)
	return nil
}

func weatherKey(query environment.WeatherQuery, recent bool) string {
	cell := environment.Cell(query.Location)
	return fmt.Sprintf("%d:%d:%d:%d:%t", query.Hour, cell[0], cell[1], cell[2], recent)
}

func nearbyKeys(query environment.WeatherQuery, recent bool) []string {
	cell := environment.Cell(query.Location)
	keys := make([]string, 0, 125)
	for a := -2; a <= 2; a++ {
		for b := -2; b <= 2; b++ {
			for c := -2; c <= 2; c++ {
				keys = append(keys, fmt.Sprintf("%d:%d:%d:%d:%t", query.Hour, cell[0]+a, cell[1]+b, cell[2]+c, recent))
			}
		}
	}
	return keys
}

func pageWeather(stop <-chan struct{}, db *database.Database, cfg Config, jobs chan<- weatherJob, markers []database.Marker, now time.Time, recheck bool) ([]environment.Weather, error) {
	results := make([]environment.Weather, len(markers))
	for _, recent := range []bool{false, true} {
		kind := "weather-v1:" + cfg.Providers.Archive
		if recent {
			kind = "weather-v1:" + cfg.Providers.Forecast
		}
		requests := make([]environment.WeatherQuery, 0, len(markers))
		indices := make(map[string]int)
		for _, marker := range markers {
			if (marker.Date > now.Add(-6*24*time.Hour).Unix()) != recent || !location(marker).Valid() {
				continue
			}
			request := environment.WeatherQuery{Location: location(marker), Hour: environment.Hour(marker.Date)}
			lookup := weatherKey(request, recent)
			if _, ok := indices[lookup]; ok {
				continue
			}
			indices[lookup] = len(requests)
			requests = append(requests, request)
		}
		pending := make([]environment.WeatherQuery, 0, len(requests))
		cached := make(map[string]position, len(requests))
		for _, request := range requests {
			found, err := db.EnvironmentRecords(context.Background(), kind, nearbyKeys(request, recent), database.WorkloadEnvironment)
			if err != nil {
				return nil, err
			}
			var closest position
			bestDistance := 501.0
			for _, body := range found {
				var previous position
				if json.Unmarshal(body, &previous) != nil {
					continue
				}
				// Old partial cache entries can predate the available weather fields.
				missing := previous.Weather.SnowDepth == nil || previous.Weather.AirTemperature == nil
				if recheck && missing && previous.CheckedAt.Before(now.AddDate(0, -1, 0)) {
					continue
				}
				distance := environment.Distance(request.Location, previous.Location)
				if distance <= 500 && distance < bestDistance {
					closest, bestDistance = previous, distance
				}
			}
			if bestDistance <= 500 {
				cached[weatherKey(request, recent)] = closest
			} else {
				pending = append(pending, request)
			}
		}
		for _, batch := range weatherBatches(pending) {
			if err := reserveQuota(db, kind, now, len(batch)*8, 6000); err != nil {
				return nil, err
			}
			reply := make(chan weatherReply, 1)
			select {
			case <-stop:
				return nil, errors.New("stopped")
			case jobs <- weatherJob{append([]environment.WeatherQuery(nil), batch...), recent, reply}:
			}
			select {
			case <-stop:
				return nil, errors.New("stopped")
			case response := <-reply:
				if response.Err != nil {
					return nil, response.Err
				}
				records := make([]database.EnvironmentRecord, 0, len(batch))
				for index, request := range batch {
					entry := position{Location: request.Location, Weather: response.Weather[index], CheckedAt: now}
					entryKey := weatherKey(request, recent)
					cached[entryKey] = entry
					records = append(records, database.EnvironmentRecord{Key: entryKey, Payload: entry})
				}
				if err := db.SaveEnvironmentRecords(context.Background(), kind, records); err != nil {
					return nil, err
				}
			}
		}
		for index, marker := range markers {
			if (marker.Date > now.Add(-6*24*time.Hour).Unix()) == recent {
				request := environment.WeatherQuery{Location: location(marker), Hour: environment.Hour(marker.Date)}
				results[index] = cached[weatherKey(request, recent)].Weather
			}
		}
	}
	return results, nil
}

func pageTerrain(stop <-chan struct{}, db *database.Database, cfg Config, jobs chan<- terrainJob, markers []database.Marker, now time.Time) ([]environment.Terrain, error) {
	if cfg.DEM != nil {
		return localTerrain(stop, cfg, markers)
	}
	results := make([]environment.Terrain, len(markers))
	kind := "dem-v1:" + cfg.Providers.Elevation
	keys := make([]string, len(markers))
	for index, marker := range markers {
		keys[index] = fmt.Sprintf("%.7f,%.7f", marker.Lat, marker.Lon)
	}
	stored, err := db.EnvironmentRecords(context.Background(), kind, keys, database.WorkloadEnvironment)
	if err != nil {
		return nil, err
	}
	var pending []environment.Location
	var positions []int
	for index, marker := range markers {
		if payload := stored[keys[index]]; payload != nil && json.Unmarshal(payload, &results[index]) == nil {
			continue
		}
		if location(marker).Valid() {
			pending = append(pending, location(marker))
			positions = append(positions, index)
		}
	}
	if len(pending) == 0 {
		return results, nil
	}
	if err := reserveQuota(db, kind, now, 1, 900); err != nil {
		return nil, err
	}
	reply := make(chan terrainReply, 1)
	select {
	case <-stop:
		return nil, errors.New("stopped")
	case jobs <- terrainJob{append([]environment.Location(nil), pending...), reply}:
	}
	select {
	case <-stop:
		return nil, errors.New("stopped")
	case response := <-reply:
		if response.Err != nil {
			return nil, response.Err
		}
		if len(response.Terrain) != len(positions) {
			return nil, fmt.Errorf("terrain response has %d samples for %d requested positions", len(response.Terrain), len(positions))
		}
		records := make([]database.EnvironmentRecord, 0, len(pending))
		seen := make(map[string]bool, len(pending))
		for index, sample := range response.Terrain {
			markerIndex := positions[index]
			results[markerIndex] = sample
			recordKey := keys[markerIndex]
			if !seen[recordKey] {
				seen[recordKey] = true
				records = append(records, database.EnvironmentRecord{Key: recordKey, Payload: sample})
			}
		}
		return results, db.SaveEnvironmentRecords(context.Background(), kind, records)
	}
}

type quotaError struct{ wait time.Duration }

func (err quotaError) Error() string { return "daily provider budget exhausted" }

func reserveQuota(db *database.Database, kind string, now time.Time, units, limit int) error {
	day := now.UTC().Truncate(24 * time.Hour)
	key := kind + ":" + day.Format(time.DateOnly)
	records, err := db.EnvironmentRecords(context.Background(), "environment-quota", []string{key}, database.WorkloadEnvironment)
	if err != nil {
		return err
	}
	var spent int
	if payload := records[key]; payload != nil {
		if err := json.Unmarshal(payload, &spent); err != nil {
			return err
		}
	}
	if spent+units > limit {
		return quotaError{day.Add(24 * time.Hour).Sub(now)}
	}
	return db.SaveEnvironmentRecords(context.Background(), "environment-quota", []database.EnvironmentRecord{{Key: key, Payload: spent + units}})
}

func RetryDelay(err error) time.Duration {
	var quota quotaError
	if errors.As(err, &quota) {
		return quota.wait
	}
	var provider *environment.ProviderError
	if errors.As(err, &provider) {
		return max(time.Minute, provider.Delay(time.Now()))
	}
	if errors.Is(err, dem.ErrDownloading) {
		return 10 * time.Second
	}
	return time.Minute
}

func Retryable(err error) bool {
	var quota quotaError
	var provider *environment.ProviderError
	return errors.Is(err, dem.ErrDownloading) || errors.As(err, &quota) ||
		errors.As(err, &provider) && (provider.Status == http.StatusTooManyRequests || provider.Status >= 500)
}

func recoverPage(db *database.Database, cfg Config, markers []database.Marker, now time.Time) {
	seen := make(map[string]bool)
	for _, marker := range markers {
		if marker.Original == nil || marker.Original.Format != "legacy" || seen[marker.TrackID] ||
			!(strings.HasPrefix(marker.TrackID, "safecast-") || strings.HasPrefix(marker.TrackID, "atomfast-")) {
			continue
		}
		seen[marker.TrackID] = true
		records, err := db.EnvironmentRecords(context.Background(), "metadata-recovery", []string{marker.TrackID}, database.WorkloadEnvironment)
		if err != nil {
			continue
		}
		var retryAt int64
		if body := records[marker.TrackID]; body != nil {
			_ = json.Unmarshal(body, &retryAt)
			if retryAt == 0 || retryAt > now.Unix() {
				continue
			}
		}
		retryAt = 0
		if err := cfg.Recover(marker.TrackID); err != nil {
			retryAt = now.Add(24 * time.Hour).Unix()
			if cfg.Log != nil {
				cfg.Log("track metadata recovery %s: %v", marker.TrackID, err)
			}
		}
		if err := db.SaveEnvironmentRecords(context.Background(), "metadata-recovery", []database.EnvironmentRecord{{Key: marker.TrackID, Payload: retryAt}}); err != nil && cfg.Log != nil {
			cfg.Log("save metadata recovery progress: %v", err)
		}
	}
}

func loadPage(db *database.Database, cfg Config, state cursor, tick int) ([]database.Marker, string, error) {
	boundary := context.Background()
	if cfg.Live && tick%3 == 0 {
		markers, err := db.EnvironmentLiveMarkers(boundary, state.LiveAfter, 24)
		if err != nil || len(markers) > 0 {
			return markers, "live", err
		}
	}
	if state.TailSet && tick%3 == 1 {
		markers, err := db.EnvironmentMarkers(boundary, "", state.NewAfter, 24)
		if err != nil || len(markers) > 0 {
			return markers, "tail", err
		}
	}
	markers, err := db.EnvironmentMarkers(boundary, "", state.After, 24)
	return markers, "historical", err
}

func deferProviderRetry(db *database.Database, state *cursor, now time.Time, failure error) (time.Duration, error) {
	delay := max(RetryDelay(failure), time.Minute<<min(state.Attempts, 6))
	next := *state
	next.Attempts = min(state.Attempts+1, 7)
	next.RetryAt = now.Add(delay).Unix()
	err := saveCursor(db, next)
	if err == nil {
		*state = next
	}
	return 15 * time.Second, errors.Join(failure, err)
}

func weatherBatches(requests []environment.WeatherQuery) [][]environment.WeatherQuery {
	batches := make(map[int64][]environment.WeatherQuery)
	var orderedDays []int64
	for _, request := range requests {
		day := time.Unix(request.Hour, 0).UTC().Truncate(24 * time.Hour).Unix()
		if _, found := batches[day]; !found {
			orderedDays = append(orderedDays, day)
		}
		batches[day] = append(batches[day], request)
	}
	out := make([][]environment.WeatherQuery, 0, len(orderedDays))
	for _, day := range orderedDays {
		out = append(out, batches[day])
	}
	return out
}

// The channel service owns its cache; callers transfer coordinates and receive
// only the elevation results. No per-point network request or SQL cache is needed.
func localTerrain(stop <-chan struct{}, cfg Config, markers []database.Marker) ([]environment.Terrain, error) {
	points := make([]dem.Point, len(markers))
	for index, marker := range markers {
		points[index] = dem.Point{Lat: marker.Lat, Lon: marker.Lon}
	}
	reply := make(chan dem.Result, 1)
	select {
	case <-stop:
		return nil, context.Canceled
	case cfg.DEM <- dem.Request{Points: points, Session: stop, Reply: reply}:
	}
	select {
	case <-stop:
		return nil, context.Canceled
	case result := <-reply:
		terrain := make([]environment.Terrain, len(result.Elevations))
		model := cfg.DEMModel
		if model == "" {
			model = dem.DefaultModel
		}
		dataset, resolution := model.Dataset(), model.Resolution()
		for index, elevation := range result.Elevations {
			if elevation.Valid {
				height := elevation.Metres
				datum := model.Datum()
				if datum == "EGM2008" && elevation.Geoid != nil && cfg.Geoid != nil {
					if egm96 := cfg.Geoid(location(markers[index])); egm96 != nil {
						height += *elevation.Geoid - *egm96
						datum = "EGM96"
					}
				}
				terrain[index] = environment.Terrain{Ground: &height, Dataset: dataset, Datum: datum, Resolution: resolution}
			}
		}
		return terrain, result.Err
	}
}
