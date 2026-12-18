package enrichment

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"strings"
	"time"

	"github.com/matveynator/chicha-isotope-map/pkg/database"
	"github.com/matveynator/chicha-isotope-map/pkg/dem"
	"github.com/matveynator/chicha-isotope-map/pkg/environment"
)

const terrainPageSize = 128

// The terrain worker owns its durable projection and the upload queue. Neither
// its checkpoint nor its aircraft projection depends on a provider quota.
func startTrackTerrain(stop <-chan struct{}, db *database.Database, cfg Config) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		requests := cfg.Refresh
		ready := make(chan time.Time)
		close(ready)
		var timer <-chan time.Time
		if !cfg.ExplicitOnly {
			timer = ready
		}
		var afterKey string
		var nextWaitLog time.Time
		var history, liveHistory terrainHistory
		var nextHistory, nextLive time.Time
		for {
			select {
			case <-stop:
				return
			case request, open := <-requests:
				if !open {
					requests = nil
					continue
				}
				if request.Reply == nil {
					continue
				}
				select {
				case <-request.Stop:
					continue
				default:
				}
				session := make(chan struct{})
				finished := make(chan struct{})
				go func() {
					defer close(session)
					select {
					case <-stop:
					case <-request.Stop:
					case <-finished:
					}
				}()
				result := refreshLocalTrack(session, db, cfg, request.Track, request.After, true, request.Checkpoint)
				close(finished)
				if result.Complete {
					result.Err = db.QueueTrackWeather(context.Background(), request.Track)
				}
				select {
				case <-stop:
					return
				case <-request.Stop:
				case request.Reply <- result:
				}
			case <-timer:
				if cfg.Live && time.Now().After(nextLive) {
					delay, err := refreshTerrainHistory(stop, db, cfg, &liveHistory, true)
					nextLive = time.Now().Add(delay)
					if err != nil && cfg.Log != nil {
						cfg.Log("DEM live measurements: %v", err)
					}
				}
				key, track, after, err := db.NextTrackRefreshAfter(context.Background(), afterKey)
				if err != nil || key == "" {
					afterKey = ""
					if err != nil && cfg.Log != nil {
						cfg.Log("DEM upload queue: %v", err)
					}
					if err == nil && time.Now().After(nextHistory) {
						delay, historyErr := refreshTerrainHistory(stop, db, cfg, &history, false)
						nextHistory = time.Now().Add(delay)
						if historyErr != nil && cfg.Log != nil {
							cfg.Log("DEM history: %v", historyErr)
						}
					}
					timer = time.After(2 * time.Second)
					continue
				}
				result := refreshLocalTrack(stop, db, cfg, track, after, false, nil)
				if result.Err != nil {
					select {
					case <-stop:
						return
					default:
					}
					if !time.Now().Before(nextWaitLog) {
						if cfg.Log != nil {
							cfg.Log("DEM track %s after marker %d: %v; will retry", track, after, result.Err)
						}
						nextWaitLog = time.Now().Add(20 * time.Second)
					}
					// Move past this job for this traversal so another upload
					// can use its already available tiles.
					afterKey = key
					timer = ready
					continue
				}
				if result.Complete {
					if err := db.EnsureTrackWeather(context.Background(), key); err != nil {
						if cfg.Log != nil {
							cfg.Log("DEM track %s weather handoff: %v", track, err)
						}
						afterKey = key
						timer = time.After(2 * time.Second)
						continue
					}
					result.After = -1
				}
				if err := db.SaveTrackRefresh(context.Background(), key, result.After); err != nil {
					if cfg.Log != nil {
						cfg.Log("DEM track %s checkpoint: %v", track, err)
					}
					timer = time.After(2 * time.Second)
					continue
				}
				timer = ready
			}
		}
	}()
	return done
}

func refreshLocalTrack(stop <-chan struct{}, db *database.Database, cfg Config, track string, after int64, force bool, checkpoint TerrainCheckpoint) RefreshResult {
	markers, err := db.EnvironmentMarkers(context.Background(), track, after, terrainPageSize)
	if err != nil {
		return RefreshResult{After: after, Err: err}
	}
	if len(markers) == 0 {
		err := projectTrackAircraft(stop, cfg.Aircraft, track, force)
		if err == nil {
			err = db.QueueTerrainAnalysis(context.Background(), database.TerrainAnalysis{Track: track})
		}
		result := RefreshResult{After: after, Complete: err == nil, Err: err}
		if err == nil && (force || cfg.Log != nil) {
			statuses, statusErr := db.TrackAircraftStatuses(context.Background(), []string{track})
			if statusErr != nil && cfg.Log != nil {
				cfg.Log("DEM track %s complete; read aircraft status: %v", track, statusErr)
			}
			result.Aircraft = statuses[track]
			if force {
				space, spaceErr := db.SpaceTrack(context.Background(), track)
				if spaceErr != nil && cfg.Log != nil {
					cfg.Log("DEM track %s complete; read space status: %v", track, spaceErr)
				}
				result.Spaceflight = space.Qualifies()
			} else if statusErr == nil {
				state := "unknown"
				switch result.Aircraft {
				case database.AircraftConfirmed:
					state = "aircraft"
				case database.AircraftGround:
					state = "ground"
				}
				cfg.Log("DEM track %s complete; classification: %s", track, state)
			}
		}
		return result
	}
	report, err := saveLocalTerrain(stop, db, cfg, markers, 0, false, force, checkpoint)
	if err != nil {
		return RefreshResult{After: after, Err: err}
	}
	last := markers[len(markers)-1].ID
	return RefreshResult{After: last, Terrain: report, CheckpointSaved: checkpoint != nil}
}

type terrainHistory struct {
	After    int64
	ReviewAt time.Time
	Retry    bool
}

func refreshTerrainHistory(stop <-chan struct{}, db *database.Database, cfg Config, history *terrainHistory, realtime bool) (time.Duration, error) {
	const kind = "terrain-backfill"
	// Older cards lack the surface estimate even when DEM data was saved.
	cursorKey := "v4"
	if realtime {
		cursorKey = "live-v1"
	}
	boundary := context.Background()
	if history.After == 0 && history.ReviewAt.IsZero() {
		records, err := db.EnvironmentRecords(boundary, kind, []string{cursorKey}, database.WorkloadEnvironment)
		if err != nil {
			return time.Minute, err
		}
		if payload := records[cursorKey]; payload != nil {
			if err := json.Unmarshal(payload, history); err != nil {
				return time.Minute, err
			}
		}
	}
	if delay := time.Until(history.ReviewAt); delay > 0 {
		return delay, nil
	}
	var markers []database.Marker
	var err error
	if realtime {
		markers, err = db.EnvironmentLiveMarkers(boundary, history.After, terrainPageSize)
	} else {
		markers, err = db.EnvironmentMarkers(boundary, "", history.After, terrainPageSize)
	}
	if err != nil {
		return time.Minute, err
	}
	next := *history
	if len(markers) == 0 {
		if !history.Retry {
			return 15 * time.Second, nil
		}
		next = terrainHistory{ReviewAt: time.Now().Add(24 * time.Hour)}
	} else {
		_, err := saveLocalTerrain(stop, db, cfg, markers, history.After, !realtime, false, nil)
		if err != nil && !errors.Is(err, dem.ErrDownloading) {
			return time.Minute, err
		}
		// In the historical sweep, move past absent tiles and revisit
		// them in the next pass. Explicit uploads retain their checkpoint.
		next = terrainHistory{After: markers[len(markers)-1].ID, Retry: history.Retry || errors.Is(err, dem.ErrDownloading)}
	}
	if err := db.SaveEnvironmentRecords(boundary, kind, []database.EnvironmentRecord{{Key: cursorKey, Payload: next}}); err != nil {
		return time.Minute, err
	}
	*history = next
	return 2 * time.Second, nil
}

type terrainSource struct {
	Format, Datum, Fix                   string
	Altitude, HDOP, Horizontal, Vertical *float64
	FixQuality, Satellites               *int
}

type terrainCard struct {
	environment.MarkerAltitude
	Model    dem.Model
	Source   terrainSource
	Complete bool
}

type terrainUpdate struct {
	index, lookup int
	popupKey      string
	original      environment.Original
	previous      environment.Terrain
	card          terrainCard
	cached        terrainCard
}

func saveLocalTerrain(stop <-chan struct{}, db *database.Database, cfg Config, markers []database.Marker, after int64, queueAnalysis, force bool, checkpoint TerrainCheckpoint) (TerrainChanges, error) {
	boundary := context.Background()
	var report TerrainChanges
	details, err := getDetails(db, markers)
	if err != nil {
		return report, err
	}
	keys := make([]string, len(markers))
	for index, marker := range markers {
		keys[index] = database.MarkerCardKey(marker)
	}
	saved, err := db.EnvironmentRecords(boundary, database.MarkerCardTerrainKind, keys, database.WorkloadEnvironment)
	if err != nil {
		return report, err
	}
	model := cfg.DEMModel
	if model == "" {
		model = dem.DefaultModel
	}
	var updates []terrainUpdate
	var missing []database.Marker
	var cards []database.EnvironmentRecord
	var withGround int
	for index, marker := range markers {
		original := environment.Value(details[index].Original)
		previous := environment.Value(details[index].Environment).Terrain
		source := terrainSource{Format: original.Format, Datum: original.Datum, Fix: original.Fix, Altitude: original.Altitude,
			HDOP: original.HDOP, Horizontal: original.HorizontalError, Vertical: original.VerticalError,
			FixQuality: original.FixQuality, Satellites: original.Satellites}
		var cached terrainCard
		if payload := saved[keys[index]]; payload != nil {
			if err := json.Unmarshal(payload, &cached); err != nil {
				return report, err
			}
		}
		if !force && cached.Complete && cached.Model == model && reflect.DeepEqual(cached.Source, source) {
			elevation := environment.TerrainElevationForMarker(original, previous)
			if !reflect.DeepEqual(cached.TerrainElevation, elevation) {
				cached.TerrainElevation = elevation
				cards = append(cards, database.EnvironmentRecord{Key: keys[index], Payload: cached})
			}
			if previous.Ground != nil {
				withGround++
			}
			continue
		}
		update := terrainUpdate{index: index, lookup: -1, popupKey: keys[index], original: original,
			previous: previous, card: terrainCard{Model: model, Source: source, Complete: true}, cached: cached}
		if force || previous.Ground == nil || previous.Dataset != model.Dataset() {
			update.lookup = len(missing)
			missing = append(missing, marker)
		}
		updates = append(updates, update)
	}
	var terrain []environment.Terrain
	var lookupErr error
	if len(missing) != 0 {
		terrain, lookupErr = localTerrain(stop, cfg, missing)
		// Explicit sync must keep the previous heights until it can commit
		// the entire page with its report and cursor.
		if force && lookupErr != nil {
			return report, lookupErr
		}
		if len(terrain) != len(missing) {
			return report, errors.Join(lookupErr, errors.New("incomplete DEM reply"))
		}
	}
	records := make([]database.EnvironmentRecord, 0, len(updates))
	changedAircraft := make(map[string]struct{})
	for _, update := range updates {
		marker := markers[update.index]
		height := update.previous
		if update.lookup >= 0 {
			height = terrain[update.lookup]
			if lookupErr != nil && height.Ground == nil {
				update.card.Complete = false
			}
		}
		var geoid *float64
		if strings.EqualFold(strings.TrimSpace(update.original.Datum), "WGS84") && cfg.Geoid != nil {
			geoid = cfg.Geoid(location(marker))
		}
		if update.card.Complete {
			height.Relative, height.Uncertainty = nil, nil
			height = environment.CalculateTerrain(update.original, height, geoid)
			if !reflect.DeepEqual(update.previous, height) {
				records = append(records, database.EnvironmentRecord{Key: key(marker), Payload: height})
				if !marker.RealtimeSource && !reflect.DeepEqual(update.previous.Relative, height.Relative) {
					changedAircraft[marker.TrackID] = struct{}{}
				}
			}
		}
		if height.Ground != nil {
			withGround++
		}
		if force {
			report.Points++
			report.Ground.Observe(update.previous.Ground, height.Ground)
			report.Clearance.Observe(update.previous.Relative, height.Relative)
			if environment.UsableAltitude(update.original) {
				report.Measured++
			}
		}
		update.card.MarkerAltitude = environment.AltitudeForMarker(environment.Details{
			Original: &update.original, Environment: &environment.Result{Terrain: height},
		}, geoid)
		update.card.DeviceTemperature = nil // The weather worker owns temperature.
		if !force || !reflect.DeepEqual(update.cached, update.card) {
			cards = append(cards, database.EnvironmentRecord{Key: update.popupKey, Payload: update.card})
		}
	}
	if force {
		select {
		case <-stop:
			return report, context.Canceled
		default:
		}
		var progress database.EnvironmentRecord
		if checkpoint != nil {
			progress = checkpoint(markers[len(markers)-1].ID, report)
		}
		return report, db.SaveTrackTerrainPage(boundary, records, cards, markers, changedAircraft, progress)
	}
	if err := db.SaveAircraftInputs(boundary, database.LocalTerrainKind, records, changedAircraft); err != nil {
		return report, err
	}
	// Commit the analysis request before marking the card complete. A failed
	// handoff is then retried with the same page after restart.
	if queueAnalysis && len(updates) != 0 && withGround != 0 {
		job := database.TerrainAnalysis{After: after, Through: markers[len(markers)-1].ID}
		if err := db.QueueTerrainAnalysis(boundary, job); err != nil {
			return report, err
		}
	}
	if err := db.SaveMarkerCardRecords(boundary, database.MarkerCardTerrainKind, cards, markers); err != nil {
		return report, err
	}
	return report, lookupErr
}

func projectTrackAircraft(stop <-chan struct{}, queue chan<- AircraftRequest, track string, force bool) error {
	if queue == nil {
		return errors.New("aircraft classification worker is unavailable")
	}
	reply := make(chan error, 1)
	select {
	case <-stop:
		return context.Canceled
	case queue <- AircraftRequest{Track: track, Stop: stop, Reply: reply, Force: force}:
	}
	select {
	case <-stop:
		return context.Canceled
	case err := <-reply:
		return err
	}
}
