package enrichment

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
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
		var history terrainHistory
		var nextHistory time.Time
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
				result := refreshLocalTrack(session, db, cfg, request.Track, request.After)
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
				key, track, after, err := db.NextTrackRefreshAfter(context.Background(), afterKey)
				if err != nil || key == "" {
					afterKey = ""
					if err != nil && cfg.Log != nil {
						cfg.Log("DEM upload queue: %v", err)
					}
					if err == nil && time.Now().After(nextHistory) {
						delay, historyErr := refreshTerrainHistory(stop, db, cfg, &history)
						nextHistory = time.Now().Add(delay)
						if historyErr != nil && cfg.Log != nil {
							cfg.Log("DEM history: %v", historyErr)
						}
					}
					timer = time.After(2 * time.Second)
					continue
				}
				result := refreshLocalTrack(stop, db, cfg, track, after)
				if result.Err != nil {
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

func refreshLocalTrack(stop <-chan struct{}, db *database.Database, cfg Config, track string, after int64) RefreshResult {
	markers, err := db.EnvironmentMarkers(context.Background(), track, after, terrainPageSize)
	if err != nil {
		return RefreshResult{After: after, Err: err}
	}
	if len(markers) == 0 {
		err := projectTrackAircraft(stop, cfg.Aircraft, track)
		if err == nil && cfg.Log != nil {
			statuses, statusErr := db.TrackAircraftStatuses(context.Background(), []string{track})
			if statusErr != nil {
				cfg.Log("DEM track %s complete; read aircraft status: %v", track, statusErr)
			} else {
				state := "unknown"
				switch statuses[track] {
				case database.AircraftConfirmed:
					state = "aircraft"
				case database.AircraftGround:
					state = "ground"
				}
				cfg.Log("DEM track %s complete; classification: %s", track, state)
			}
		}
		return RefreshResult{After: after, Complete: err == nil, Err: err}
	}
	withGround, withClearance, err := saveLocalTerrain(stop, db, cfg, markers)
	if err != nil {
		return RefreshResult{After: after, Err: err}
	}
	last := markers[len(markers)-1].ID
	if cfg.Log != nil {
		cfg.Log("DEM track %s: %d points, %d terrain heights, %d clearances (through marker %d)", track, len(markers), withGround, withClearance, last)
	}
	return RefreshResult{After: last}
}

type terrainHistory struct {
	After    int64
	ReviewAt time.Time
}

func refreshTerrainHistory(stop <-chan struct{}, db *database.Database, cfg Config, history *terrainHistory) (time.Duration, error) {
	const kind, cursorKey = "terrain-backfill", "v1"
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
	markers, err := db.EnvironmentMarkers(boundary, "", history.After, terrainPageSize)
	if err != nil {
		return time.Minute, err
	}
	next := *history
	if len(markers) == 0 {
		next = terrainHistory{ReviewAt: time.Now().Add(24 * time.Hour)}
	} else {
		_, _, err := saveLocalTerrain(stop, db, cfg, markers)
		if err != nil && !errors.Is(err, dem.ErrDownloading) {
			return time.Minute, err
		}
		// In the historical sweep, move past absent tiles and revisit
		// them in the next pass. Explicit uploads retain their checkpoint.
		next = terrainHistory{After: markers[len(markers)-1].ID}
	}
	if err := db.SaveEnvironmentRecords(boundary, kind, []database.EnvironmentRecord{{Key: cursorKey, Payload: next}}); err != nil {
		return time.Minute, err
	}
	*history = next
	return 2 * time.Second, nil
}

func saveLocalTerrain(stop <-chan struct{}, db *database.Database, cfg Config, markers []database.Marker) (int, int, error) {
	terrain, lookupErr := localTerrain(stop, cfg, markers)
	if errors.Is(lookupErr, context.Canceled) {
		return 0, 0, lookupErr
	}
	details, err := getDetails(db, markers)
	if err != nil {
		return 0, 0, err
	}
	records := make([]database.EnvironmentRecord, 0, len(terrain))
	var withGround, withClearance int
	for index, sample := range terrain {
		if lookupErr != nil && sample.Ground == nil {
			continue
		}
		marker := markers[index]
		original := environment.Value(details[index].Original)
		var geoid *float64
		if original.Datum == "WGS84" && cfg.Geoid != nil && sample.Ground != nil {
			geoid = cfg.Geoid(location(marker))
		}
		height := environment.CalculateTerrain(original, sample, geoid)
		if height.Ground != nil {
			withGround++
		}
		if height.Relative != nil {
			withClearance++
		}
		// Avoid updating already current heights on every historical pass.
		if reflect.DeepEqual(environment.Value(details[index].Environment).Terrain, height) {
			continue
		}
		records = append(records, database.EnvironmentRecord{Key: key(marker), Payload: height})
	}
	if err := db.SaveEnvironmentRecords(context.Background(), database.LocalTerrainKind, records); err != nil {
		return 0, 0, err
	}
	return withGround, withClearance, lookupErr
}

func projectTrackAircraft(stop <-chan struct{}, queue chan<- AircraftRequest, track string) error {
	if queue == nil {
		return errors.New("aircraft classification worker is unavailable")
	}
	reply := make(chan error, 1)
	select {
	case <-stop:
		return context.Canceled
	case queue <- AircraftRequest{Track: track, Stop: stop, Reply: reply}:
	}
	select {
	case <-stop:
		return context.Canceled
	case err := <-reply:
		return err
	}
}
