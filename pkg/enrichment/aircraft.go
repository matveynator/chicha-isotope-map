package enrichment

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"time"

	"github.com/matveynator/chicha-isotope-map/pkg/database"
	"github.com/matveynator/chicha-isotope-map/pkg/environment"
)

type aircraftCursor struct {
	Track    string
	ReviewAt int64
}

// StartAircraft projects cached heights even on installations with external enrichment disabled.
func StartAircraft(stop <-chan struct{}, db *database.Database, logf func(string, ...any)) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		runAircraftSweep(stop, db, logf)
	}()
	return done
}

// The sweep also reconciles tracks whose measurements changed during an
// interrupted import. Terrain reads here use cached measurements exclusively.
func runAircraftSweep(stop <-chan struct{}, db *database.Database, logf func(string, ...any)) {
	boundary := context.Background()
	for {
		select {
		case <-stop:
			return
		default:
		}
		delay, err := aircraftSweepPage(stop, db, boundary)
		if err != nil {
			if logf != nil {
				logf("aircraft classification: %v", err)
			}
			delay = time.Minute
		}
		select {
		case <-stop:
			return
		case <-time.After(delay):
		}
	}
}

func aircraftSweepPage(stop <-chan struct{}, db *database.Database, boundary context.Context) (time.Duration, error) {
	const cursorKey = "v1"
	records, err := db.EnvironmentRecords(boundary, "plane-sweep", []string{cursorKey}, database.WorkloadEnvironment)
	if err != nil {
		return 0, err
	}
	var cursor aircraftCursor
	if record := records[cursorKey]; record != nil {
		if err := json.Unmarshal(record, &cursor); err != nil {
			return 0, err
		}
	}
	if wait := time.Until(time.Unix(cursor.ReviewAt, 0)); wait > 0 {
		return wait, nil
	}
	tracks, err := db.EnvironmentTrackIDs(boundary, cursor.Track, 32)
	if err != nil {
		return 0, err
	}
	for _, track := range tracks {
		select {
		case <-stop:
			return 0, nil
		default:
		}
		if err := classifyAircraftTrack(stop, db, boundary, track); err != nil {
			return 0, err
		}
		cursor.Track = track
	}
	if len(tracks) == 0 {
		cursor = aircraftCursor{ReviewAt: time.Now().Add(30 * time.Minute).Unix()}
	}
	err = db.SaveEnvironmentRecords(boundary, "plane-sweep", []database.EnvironmentRecord{{Key: cursorKey, Payload: cursor}})
	return time.Second, err
}

func aboveAircraftHeight(details environment.Details, original *environment.Original) bool {
	altitude := environment.Value(details.Environment).Relative
	if details.Original != nil {
		original = details.Original
	}
	if altitude == nil && original != nil && original.Datum == "AGL" &&
		original.Fix != "V" && original.Fix != "none" && (original.FixQuality == nil || *original.FixQuality > 0) {
		altitude = original.Altitude
	}
	return altitude != nil && *altitude > 10 && !math.IsInf(*altitude, 0)
}

func classifyAircraftTrack(stop <-chan struct{}, db *database.Database, boundary context.Context, track string) error {
	total, err := db.EnvironmentTrackMarkerCount(boundary, track)
	if err != nil {
		return err
	}
	minimum := total - total/10
	var after, above, checked int64
	for above < minimum && checked-above <= total-minimum {
		select {
		case <-stop:
			return nil
		default:
		}
		markers, err := db.EnvironmentMarkers(boundary, track, after, 100)
		if err != nil {
			return err
		}
		if len(markers) == 0 {
			break
		}
		keys := make([]string, len(markers))
		for index, marker := range markers {
			keys[index] = database.EnvironmentMarkerKey(marker)
		}
		saved, err := db.EnvironmentRecords(boundary, "measurement", keys, database.WorkloadEnvironment)
		if err != nil {
			return err
		}
		recovered, err := db.EnvironmentRecords(boundary, "recovered-original", keys, database.WorkloadEnvironment)
		if err != nil {
			return err
		}
		for index, marker := range markers {
			var details environment.Details
			if record := saved[keys[index]]; record != nil {
				if err := json.Unmarshal(record, &details); err != nil {
					return fmt.Errorf("decode altitude for %s: %w", track, err)
				}
			}
			if record := recovered[keys[index]]; record != nil {
				var original environment.Original
				if err := json.Unmarshal(record, &original); err != nil {
					return fmt.Errorf("decode recovered altitude for %s: %w", track, err)
				}
				details.Original = &original
			}
			if aboveAircraftHeight(details, marker.Original) {
				above++
			}
		}
		checked += int64(len(markers))
		after = markers[len(markers)-1].ID
	}
	qualifies := total > 0 && above >= minimum
	previous, err := db.EnvironmentRecords(boundary, "plane-agl", []string{track}, database.WorkloadEnvironment)
	if err != nil {
		return err
	}
	if (string(previous[track]) == "true") == qualifies {
		return nil
	}
	return db.SaveEnvironmentRecords(boundary, "plane-agl", []database.EnvironmentRecord{{Key: track, Payload: qualifies}})
}
