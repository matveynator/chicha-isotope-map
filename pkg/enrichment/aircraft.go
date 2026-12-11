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

type AircraftRequest struct {
	Track string
	Stop  <-chan struct{}
	Reply chan<- error
}

// StartAircraft projects cached heights even on installations with external enrichment disabled.
func StartAircraft(stop <-chan struct{}, db *database.Database, requests <-chan AircraftRequest, sweep bool, logf func(string, ...any)) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		var periodic <-chan time.Time
		if sweep {
			periodic = time.After(0)
		}
		for {
			select {
			case <-stop:
				return
			case request, open := <-requests:
				if !open {
					requests = nil
					continue
				}
				err := classifyAircraftTrack(request.Stop, db, context.Background(), request.Track)
				select {
				case <-stop:
					return
				case <-request.Stop:
				case request.Reply <- err:
				}
			case <-periodic:
				delay, err := aircraftSweepPage(stop, db, context.Background())
				if err != nil {
					if logf != nil {
						logf("aircraft classification: %v", err)
					}
					delay = time.Minute
				}
				periodic = time.After(delay)
			}
		}
	}()
	return done
}

// The sweep also reconciles tracks whose measurements changed during an
// interrupted import. Terrain reads here use cached measurements exclusively.
func aircraftSweepPage(stop <-chan struct{}, db *database.Database, boundary context.Context) (time.Duration, error) {
	const cursorKey = "v2"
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

func aircraftHeight(details environment.Details, original *environment.Original) *float64 {
	altitude := environment.Value(details.Environment).Relative
	if details.Original != nil {
		original = details.Original
	}
	if altitude == nil && original != nil && original.Datum == "AGL" &&
		original.Fix != "V" && original.Fix != "none" && (original.FixQuality == nil || *original.FixQuality > 0) {
		altitude = original.Altitude
	}
	if altitude == nil || math.IsNaN(*altitude) || math.IsInf(*altitude, 0) {
		return nil
	}
	return altitude
}

func classifyAircraftTrack(stop <-chan struct{}, db *database.Database, boundary context.Context, track string) error {
	select {
	case <-stop:
		return context.Canceled
	default:
	}
	total, err := db.EnvironmentTrackMarkerCount(boundary, track)
	if err != nil {
		return err
	}
	// More than four fifths of all raw measurements must exceed ten metres.
	// Missing heights count against qualification, and exactly 80% is not enough.
	minimum := total - (total+4)/5 + 1
	var after, above, known, checked int64
	for {
		select {
		case <-stop:
			return context.Canceled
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
			if height := aircraftHeight(details, marker.Original); height != nil {
				known++
				if *height > 10 {
					above++
				}
			}
		}
		checked += int64(len(markers))
		after = markers[len(markers)-1].ID
		// Stop once the outcome is mathematically fixed. If no heights are
		// known yet, keep looking to distinguish unknown from reviewed ground.
		if above >= minimum || (known > 0 && above+total-checked < minimum) {
			break
		}
	}
	var classification any
	if known > 0 {
		classification = total > 0 && above >= minimum
	}
	previous, err := db.EnvironmentRecords(boundary, "plane-agl", []string{track}, database.WorkloadEnvironment)
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(classification)
	if err != nil {
		return err
	}
	if string(previous[track]) == string(encoded) {
		return nil
	}
	return db.SaveEnvironmentRecords(boundary, "plane-agl", []database.EnvironmentRecord{{Key: track, Payload: classification}})
}
