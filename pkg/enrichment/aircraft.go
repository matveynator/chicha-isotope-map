package enrichment

import (
	"context"
	"encoding/json"
	"time"

	"github.com/matveynator/chicha-isotope-map/pkg/database"
)

const aircraftAlgorithm = "agl-sustained-flight-v2"

type aircraftReview struct {
	Revision  database.AircraftRevision
	Algorithm string
	Model     string
}

type aircraftCursor struct {
	Track    string
	ReviewAt int64
}

type AircraftRequest struct {
	Track string
	Stop  <-chan struct{}
	Reply chan<- error
	Force bool
}

type AircraftConfig struct {
	Model string
	Count func(string, uint64)
}

// StartAircraft projects cached heights even on installations with external enrichment disabled.
func StartAircraft(stop <-chan struct{}, db *database.Database, requests <-chan AircraftRequest, sweep bool, logf func(string, ...any), config ...AircraftConfig) <-chan struct{} {
	var options AircraftConfig
	if len(config) != 0 {
		options = config[0]
	}
	model, count := options.Model, options.Count
	done := make(chan struct{})
	go func() {
		defer close(done)
		var periodic, changes <-chan time.Time
		var dirtyAfter string
		if sweep {
			periodic = time.After(0)
			changes = time.After(2 * time.Second)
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
				err := reviewAircraftTrack(request.Stop, db, context.Background(), request.Track, model, request.Force, count)
				select {
				case <-stop:
					return
				case <-request.Stop:
				case request.Reply <- err:
				}
			case <-changes:
				tracks, err := db.DirtyAircraftTracks(context.Background(), dirtyAfter, 8)
				if err != nil && logf != nil {
					logf("aircraft changed tracks: %v", err)
				}
				if len(tracks) == 0 {
					dirtyAfter = ""
				}
				for _, track := range tracks {
					if err := reviewAircraftTrack(stop, db, context.Background(), track, model, false, count); err != nil && logf != nil {
						logf("aircraft changed track %q: %v", track, err)
					}
					dirtyAfter = track
				}
				changes = time.After(2 * time.Second)
			case <-periodic:
				delay, err := aircraftSweepPage(stop, db, context.Background(), model, count)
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
func aircraftSweepPage(stop <-chan struct{}, db *database.Database, boundary context.Context, model string, count func(string, uint64)) (time.Duration, error) {
	const cursorKey = "v3:" + aircraftAlgorithm
	cursorID := cursorKey + ":" + model
	records, err := db.EnvironmentRecords(boundary, "plane-sweep", []string{cursorID}, database.WorkloadEnvironment)
	if err != nil {
		return 0, err
	}
	var cursor aircraftCursor
	if record := records[cursorID]; record != nil {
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
		if err := reviewAircraftTrack(stop, db, boundary, track, model, false, count); err != nil {
			return 0, err
		}
		cursor.Track = track
	}
	if len(tracks) == 0 {
		cursor = aircraftCursor{ReviewAt: time.Now().Add(30 * time.Minute).Unix()}
	}
	err = db.SaveEnvironmentRecords(boundary, "plane-sweep", []database.EnvironmentRecord{{Key: cursorID, Payload: cursor}})
	return time.Second, err
}

func classifyAircraftTrack(stop <-chan struct{}, db *database.Database, boundary context.Context, track string) error {
	return reviewAircraftTrack(stop, db, boundary, track, "", true, nil)
}

func reviewAircraftTrack(stop <-chan struct{}, db *database.Database, boundary context.Context, track, model string, force bool, count func(string, uint64)) error {
	select {
	case <-stop:
		return context.Canceled
	default:
	}
	if count != nil {
		count("aircraft/tracks-scanned", 1)
	}
	revision, err := db.AircraftTrackRevision(boundary, track)
	if err != nil {
		return err
	}
	review := aircraftReview{Revision: revision, Algorithm: aircraftAlgorithm, Model: model}
	if !force {
		records, err := db.EnvironmentRecords(boundary, "plane-review-v1", []string{track}, database.WorkloadEnvironment)
		if err != nil {
			return err
		}
		var previous aircraftReview
		if payload := records[track]; payload != nil && json.Unmarshal(payload, &previous) == nil && previous == review {
			if count != nil {
				count("aircraft/tracks-unchanged", 1)
			}
			return nil
		}
	}

	// More than four fifths of all raw measurements must exceed ten metres.
	// Missing heights count against qualification, and exactly 80% is not enough.
	total := revision.Count
	minimum := total - (total+4)/5 + 1
	var after, above, known, checked int64
	var firstFast, lastFast int64
	var fastSamples int
	var sustained bool
	for after < revision.LastID {
		select {
		case <-stop:
			return context.Canceled
		default:
		}
		page, err := db.AircraftSamples(boundary, track, after, revision.LastID, count)
		if err != nil {
			return err
		}
		if len(page) == 0 {
			break
		}
		for _, sample := range page {
			if sample.Known {
				known++
				if sample.Above {
					above++
				}
			}
			// A sustained high-speed climb or cruise can identify a flight
			// even when DEM coverage or GPS fixes are missing elsewhere.
			if !sample.High || sample.Speed < 70 || sample.Speed > 400 {
				firstFast, lastFast, fastSamples = 0, 0, 0
				continue
			}
			if lastFast == 0 || sample.Date <= lastFast || sample.Date-lastFast > 30 {
				firstFast, fastSamples = sample.Date, 0
			}
			lastFast = sample.Date
			fastSamples++
			if fastSamples >= 5 && lastFast-firstFast >= 30 {
				sustained = true
				break
			}
		}
		checked += int64(len(page))
		after = page[len(page)-1].ID
		if sustained || above >= minimum || (revision.PeakSpeed < 70 && known > 0 && above+total-checked < minimum) {
			break
		}
	}
	var classification *bool
	if known > 0 {
		isAircraft := sustained || total > 0 && above >= minimum
		classification = &isAircraft
	}
	// A writer can publish new evidence between pages. Leave the old review
	// eligible for retry when an import or terrain update overlaps this pass.
	current, err := db.AircraftTrackRevision(boundary, track)
	if err != nil || current != revision {
		return err
	}
	if err := db.SaveAircraftClassification(boundary, track, classification, review, revision.Altitude); err != nil {
		return err
	}
	if count != nil {
		count("aircraft/tracks-reclassified", 1)
	}
	return nil
}
