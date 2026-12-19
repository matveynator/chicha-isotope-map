package tracksync

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/matveynator/chicha-isotope-map/pkg/database"
	"github.com/matveynator/chicha-isotope-map/pkg/enrichment"
	"github.com/matveynator/chicha-isotope-map/pkg/importhttp"
)

const progressKind = database.TrackSyncProgressKind

// Revisit tracks classified using the previous spaceflight criteria.
const progressVersion = "v5"
const parallelSessionKey = "parallel-session"

type parallelSession struct {
	ID, DEM string
	Upper   int64
}

// Progress identifies the completed prefix and the last durable marker page.
type Progress struct {
	Upper, Total, Completed, After int64
	Through, Track                 string
	Recovered, Finished            bool
	RetryAt                        time.Time
	DEM                            string                    `json:"dem,omitempty"`
	SessionID                      string                    `json:"sessionID,omitempty"`
	Terrain                        enrichment.TerrainChanges `json:"terrain,omitzero"`
	TerrainPartial                 bool                      `json:"terrainPartial,omitempty"`
}

type Runner struct {
	DB              *database.Database
	DEM             string
	Refresh         chan<- enrichment.RefreshRequest
	Recover         func(<-chan struct{}, string, io.Writer) error
	RepairOrbit     func(context.Context, string) (bool, error)
	Link            func(context.Context, string, string, string) error
	MergeSafecast   func(context.Context, string, string, string, bool, io.Writer) error
	Archive         func(stop <-chan struct{}, mode, sessionID string, out io.Writer) error
	ArchiveProgress func(context.Context) (ArchiveProgress, error)
	source          string
	sessionID       string
}

type ArchiveProgress struct {
	Finished  bool
	Resume    string
	SessionID string
}

func (runner Runner) Progress(ctx context.Context) (Progress, error) {
	var progress Progress
	key := runner.progressKey()
	records, err := runner.DB.EnvironmentRecords(ctx, progressKind, []string{key}, database.WorkloadEnvironment)
	if err != nil {
		return progress, err
	}
	if record := records[key]; record != nil {
		err = json.Unmarshal(record, &progress)
	}
	if err == nil && (progress.DEM != runner.DEM || progress.SessionID != runner.sessionID) {
		progress = Progress{}
	}
	return progress, err
}

func (runner Runner) progressKey() string {
	if runner.source == "" {
		return progressVersion
	}
	return "v6:" + runner.source
}

func (runner Runner) save(ctx context.Context, progress Progress) error {
	return runner.DB.SaveEnvironmentRecords(ctx, progressKind, []database.EnvironmentRecord{runner.progressRecord(progress)})
}

func (runner Runner) progressRecord(progress Progress) database.EnvironmentRecord {
	progress.DEM = runner.DEM
	progress.SessionID = runner.sessionID
	return database.EnvironmentRecord{Key: runner.progressKey(), Payload: progress}
}

func (progress Progress) withTerrainPage(after int64, terrain enrichment.TerrainChanges) Progress {
	progress.After = after
	progress.RetryAt = time.Time{}
	progress.Terrain.Merge(terrain)
	return progress
}

func (runner Runner) pause(ctx context.Context, stop <-chan struct{}, progress *Progress, out io.Writer, operation string, failure error) error {
	if errors.Is(failure, context.Canceled) {
		return failure
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	now := time.Now()
	var status *importhttp.StatusError
	var network *net.OpError
	archiveUnavailable := errors.As(failure, &status) && (status.Code == http.StatusTooManyRequests || status.Code >= 500)
	if !archiveUnavailable && !enrichment.Retryable(failure) && !errors.As(failure, &network) {
		return fmt.Errorf("%s %s: %w", operation, progress.Track, failure)
	}
	progress.RetryAt = now.Add(enrichment.RetryDelay(failure))
	if archiveUnavailable && status.RetryAt(now).After(progress.RetryAt) {
		progress.RetryAt = status.RetryAt(now)
	}
	if err := runner.save(ctx, *progress); err != nil {
		return errors.Join(failure, err)
	}
	if _, err := fmt.Fprintf(out, "%s %s: %v. Следующая попытка после %s.\n", operation, progress.Track, failure, progress.RetryAt.Local().Format(time.RFC3339)); err != nil {
		return err
	}
	return waitRetry(stop, progress.RetryAt)
}

func waitRetry(stop <-chan struct{}, retryAt time.Time) error {
	if delay := time.Until(retryAt); delay > 0 {
		timer := time.NewTimer(delay)
		defer timer.Stop()
		select {
		case <-stop:
			return context.Canceled
		case <-timer.C:
		}
	}
	return nil
}

func (runner Runner) Run(stop <-chan struct{}, mode string, out io.Writer) error {
	boundary, cancel := context.WithCancel(context.Background())
	defer cancel()
	go func() {
		select {
		case <-stop:
			cancel()
		case <-boundary.Done():
		}
	}()
	if track, orbital := OrbitMode(mode); orbital {
		return runner.repairOrbits(boundary, track, out)
	}
	if sourceID, canonical, duplicate, apply, ok := parseSafecastMerge(mode); ok {
		if runner.MergeSafecast == nil {
			return fmt.Errorf("Safecast consolidation is unavailable")
		}
		return runner.MergeSafecast(boundary, sourceID, canonical, duplicate, apply, out)
	}
	if track, source, sourceID, ok := parseLink(mode); ok {
		if runner.Link == nil {
			return fmt.Errorf("source linking is unavailable")
		}
		if err := runner.Link(boundary, track, source, sourceID); err != nil {
			return err
		}
		fmt.Fprintf(out, "Источник %s:%s связан с %s.\n", source, sourceID, track)
		return nil
	}
	if track, ok := strings.CutPrefix(mode, "confirm-flight:"); ok {
		count, err := runner.DB.EnvironmentTrackMarkerCount(boundary, track)
		if err != nil {
			return err
		}
		if count == 0 {
			return fmt.Errorf("track %q not found", track)
		}
		confirmation := database.EnvironmentRecord{Key: track, Payload: struct {
			Source string
			At     time.Time
		}{"operator", time.Now().UTC()}}
		if err := runner.DB.SaveEnvironmentRecords(boundary, "plane-confirmation", []database.EnvironmentRecord{confirmation}); err != nil {
			return err
		}
		if err := runner.DB.SaveEnvironmentRecords(boundary, "plane-confirmed", []database.EnvironmentRecord{{Key: track, Payload: true}}); err != nil {
			return err
		}
		_, err = fmt.Fprintf(out, "Полёт подтверждён: %s\n", track)
		return err
	}
	if runner.Archive != nil {
		return runner.runWithArchive(boundary, stop, mode, out)
	}
	return runner.runTracks(boundary, stop, mode, out, nil)
}

type sourceSync struct {
	upper  int64
	tracks []string
	legacy Progress
}

func (runner Runner) runWithArchive(boundary context.Context, stop <-chan struct{}, mode string, out io.Writer) error {
	var pass parallelSession
	records, err := runner.DB.EnvironmentRecords(boundary, progressKind, []string{parallelSessionKey}, database.WorkloadEnvironment)
	if err != nil {
		return err
	}
	if payload := records[parallelSessionKey]; payload != nil {
		if err := json.Unmarshal(payload, &pass); err != nil {
			return err
		}
	}
	archive, err := runner.ArchiveProgress(boundary)
	if err != nil {
		return err
	}
	var workers []Runner
	var checkpoints []Progress
	if archive.SessionID != pass.ID {
		archive = ArchiveProgress{}
	}
	upper := pass.Upper
	pending := archive.Resume != "" || pass.ID != "" && !archive.Finished
	parallel := false
	for _, source := range []string{"safecast", "atomfast", "local"} {
		worker := runner
		worker.source = source
		worker.sessionID = pass.ID
		progress, err := worker.Progress(boundary)
		if err != nil {
			return err
		}
		workers = append(workers, worker)
		checkpoints = append(checkpoints, progress)
		if pass.ID == "" {
			upper = max(upper, progress.Upper)
		}
		pending = pending || !progress.Finished && (progress.Upper != 0 || pass.ID != "")
		parallel = parallel || progress.Upper != 0 || progress.Finished
	}
	var legacy Progress
	if pass.ID == "" && !parallel && mode != "restart" {
		legacy, err = runner.Progress(boundary)
		if err != nil {
			return err
		}
		if !legacy.Finished && legacy.Upper != 0 {
			upper, pending = legacy.Upper, true
		}
	}
	if mode == "status" {
		if pass.ID == "" && !parallel {
			if err := runner.runTracks(boundary, stop, mode, out, nil); err != nil {
				return err
			}
		}
		for _, worker := range workers {
			if err := worker.runTracks(boundary, stop, mode, out, nil); err != nil {
				return err
			}
		}
		if archive.Resume != "" {
			_, err = io.WriteString(out, archive.Resume)
		}
		return err
	}
	restart := mode == "restart" || !pending || pass.ID != "" && pass.DEM != runner.DEM
	if restart || pass.ID == "" && upper == 0 {
		upper, err = runner.DB.LatestEnvironmentMarkerID(boundary)
		if err != nil {
			return err
		}
	}
	targets, err := runner.DB.TrackSyncTargets(boundary, upper)
	if err != nil {
		return err
	}
	bySource := make(map[string][]string, len(workers))
	for _, target := range targets {
		source := target.Source
		if source == "" {
			source = "local"
		}
		bySource[source] = append(bySource[source], target.Track)
	}
	if restart {
		// Publish the pass before any worker starts. An older Finished record
		// cannot suppress a worker even if this session stops immediately.
		pass = parallelSession{ID: rand.Text(), DEM: runner.DEM, Upper: upper}
		if err := runner.DB.SaveEnvironmentRecords(boundary, progressKind, []database.EnvironmentRecord{{Key: parallelSessionKey, Payload: pass}}); err != nil {
			return err
		}
	}

	boundary, cancel := context.WithCancel(boundary)
	defer cancel()
	session := make(chan struct{})
	done := make(chan struct{})
	go func(stop, done <-chan struct{}) {
		defer close(session)
		select {
		case <-stop:
		case <-done:
		}
	}(stop, done)
	output := make(chan string)
	results := make(chan error, len(workers)+1)
	writer := syncOutput{output, session}
	active := 0
	for index, worker := range workers {
		if restart || !checkpoints[index].Finished {
			worker.sessionID = pass.ID
			tracks := bySource[worker.source]
			slices.Sort(tracks)
			scope := sourceSync{upper: upper, tracks: tracks, legacy: legacy}
			active++
			go func() { results <- worker.runTracks(boundary, session, mode, writer, &scope) }()
		}
	}
	if restart || !archive.Finished {
		active++
		go func() { results <- runner.Archive(session, mode, pass.ID, writer) }()
	}
	var failures error
	var outputErr error
	for active > 0 {
		select {
		case <-stop:
			outputErr = context.Canceled
			stop = nil
			cancel()
			close(done)
			done = nil
		case line := <-output:
			if outputErr == nil {
				if _, err := io.WriteString(out, line); err != nil {
					outputErr = err
					stop = nil
					cancel()
					close(done)
					done = nil
				}
			}
		case err := <-results:
			active--
			failures = errors.Join(failures, err)
		}
	}
	if done != nil {
		close(done)
	}
	return errors.Join(outputErr, failures)
}

type syncOutput struct {
	lines   chan<- string
	session <-chan struct{}
}

type sourceOutput struct {
	source string
	out    io.Writer
}

func (writer sourceOutput) Write(message []byte) (int, error) {
	if _, err := io.WriteString(writer.out, "["+writer.source+"] "+string(message)); err != nil {
		return 0, err
	}
	return len(message), nil
}

func (writer syncOutput) Write(message []byte) (int, error) {
	select {
	case writer.lines <- string(message):
		return len(message), nil
	case <-writer.session:
		return 0, io.ErrClosedPipe
	}
}

func (runner Runner) runTracks(boundary context.Context, stop <-chan struct{}, mode string, out io.Writer, scope *sourceSync) error {
	progress, err := runner.Progress(boundary)
	if err != nil {
		return err
	}
	if runner.source != "" {
		out = sourceOutput{runner.source, out}
	}
	if mode == "status" {
		if progress.Upper != 0 && !progress.Finished {
			if progress.Track != "" {
				_, err = fmt.Fprintf(out, "Продолжение: %d / %d треков, текущий %s, после точки %d\n", progress.Completed, progress.Total, progress.Track, progress.After)
			} else if progress.Through != "" {
				_, err = fmt.Fprintf(out, "Продолжение: %d / %d треков, после трека %s\n", progress.Completed, progress.Total, progress.Through)
			}
		}
		return err
	}
	if scope != nil && mode != "restart" && progress.Upper == 0 && !scope.legacy.Finished && scope.legacy.Upper != 0 {
		progress = scope.legacy
		if _, found := slices.BinarySearch(scope.tracks, progress.Track); !found {
			progress.Track, progress.After, progress.Recovered, progress.RetryAt = "", 0, false, time.Time{}
		}
	}
	if mode != "restart" && time.Now().Before(progress.RetryAt) {
		if _, err := fmt.Fprintf(out, "Следующая попытка после %s.\n", progress.RetryAt.Local().Format(time.RFC3339)); err != nil {
			return err
		}
		if err := waitRetry(stop, progress.RetryAt); err != nil {
			return err
		}
	}
	if mode == "restart" || progress.Finished || progress.Upper == 0 {
		if scope != nil {
			progress = Progress{Upper: scope.upper}
		} else {
			upper, total, err := runner.DB.TrackSyncScope(boundary)
			if err != nil {
				return err
			}
			progress = Progress{Upper: upper, Total: total}
		}
	}
	if scope != nil {
		progress.Total = int64(len(scope.tracks))
		progress.Completed = int64(syncTrackStart(scope.tracks, progress.Through))
	}
	if err := runner.save(boundary, progress); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, "Треков в базе: %d. Обработано: %d.\n", progress.Total, progress.Completed); err != nil {
		return err
	}
	for {
		var tracks []string
		if scope != nil {
			start := syncTrackStart(scope.tracks, progress.Through)
			tracks = scope.tracks[start:min(len(scope.tracks), start+64)]
		} else {
			tracks, err = runner.DB.TrackSyncIDs(boundary, progress.Through, progress.Upper, 64)
			if err != nil {
				return err
			}
		}
		if len(tracks) == 0 {
			progress.Finished = true
			if err := runner.save(boundary, progress); err != nil {
				return err
			}
			_, err := fmt.Fprintf(out, "Сверка завершена. Обработано %d треков.\n", progress.Completed)
			return err
		}
		for _, track := range tracks {
			if progress.Track != track {
				progress.Track, progress.After, progress.Recovered = track, 0, false
				progress.Terrain = enrichment.TerrainChanges{}
				progress.TerrainPartial = false
				if err := runner.save(boundary, progress); err != nil {
					return err
				}
			}
			if progress.After != 0 {
				// Checkpoints from before terrain reporting have only a cursor.
				progress.TerrainPartial = progress.TerrainPartial || progress.Terrain.Points == 0
				if _, err := fmt.Fprintf(out, "Трек %s: продолжаем после точки %d.\n", track, progress.After); err != nil {
					return err
				}
			}
			for !progress.Recovered && runner.Recover != nil {
				if err := runner.Recover(stop, track, out); err != nil {
					if err := runner.pause(boundary, stop, &progress, out, "Сверка", err); err != nil {
						return err
					}
					continue
				}
				progress.Recovered = true
				progress.RetryAt = time.Time{}
				if err := runner.save(boundary, progress); err != nil {
					return err
				}
			}
			for {
				result := runner.refresh(stop, progress)
				if result.Err != nil {
					if err := runner.pause(boundary, stop, &progress, out, "Расчёт", result.Err); err != nil {
						return err
					}
					continue
				}
				if !result.Complete {
					progress = progress.withTerrainPage(result.After, result.Terrain)
					if !result.CheckpointSaved {
						if err := runner.save(boundary, progress); err != nil {
							return err
						}
					}
					continue
				}
				completed := progress
				completed.Through, completed.Track, completed.After, completed.Recovered = track, "", 0, false
				completed.Completed++
				completed.RetryAt = time.Time{}
				completed.Terrain = enrichment.TerrainChanges{}
				completed.TerrainPartial = false
				if err := runner.save(boundary, completed); err != nil {
					return err
				}
				if err := writeTrackSummary(out, track, completed.Completed, completed.Total, result, progress.Terrain, progress.TerrainPartial); err != nil {
					return err
				}
				progress = completed
				break
			}
		}
	}
}

func syncTrackStart(tracks []string, through string) int {
	return sort.Search(len(tracks), func(index int) bool { return tracks[index] > through })
}

func (runner Runner) refresh(stop <-chan struct{}, progress Progress) enrichment.RefreshResult {
	reply := make(chan enrichment.RefreshResult, 1)
	request := enrichment.RefreshRequest{
		Track: progress.Track, After: progress.After, Stop: stop, Reply: reply,
		Checkpoint: func(after int64, terrain enrichment.TerrainChanges) database.EnvironmentRecord {
			return runner.progressRecord(progress.withTerrainPage(after, terrain))
		},
	}
	select {
	case <-stop:
		return enrichment.RefreshResult{Err: context.Canceled}
	case runner.Refresh <- request:
	}
	select {
	case <-stop:
		return enrichment.RefreshResult{Err: context.Canceled}
	case result := <-reply:
		return result
	}
}

func OrbitMode(mode string) (string, bool) {
	if mode == "orbits" {
		return "", true
	}
	track, selected := strings.CutPrefix(mode, "orbits:")
	return track, selected && validTrack(track)
}

func (runner Runner) repairOrbits(ctx context.Context, track string, out io.Writer) error {
	if runner.RepairOrbit == nil {
		return fmt.Errorf("orbital repair is unavailable")
	}
	if track != "" {
		changed, err := runner.RepairOrbit(ctx, track)
		if err != nil {
			return err
		}
		if changed {
			_, err = fmt.Fprintf(out, "Орбитальный трек обновлён — %s\n", track)
		} else {
			_, err = fmt.Fprintf(out, "Трек уже обновлён либо орбита не подтверждена — %s\n", track)
		}
		return err
	}
	var after string
	var repaired int
	for {
		candidates, err := runner.DB.OrbitCandidates(ctx, after)
		if err != nil {
			return err
		}
		if len(candidates) == 0 {
			_, err := fmt.Fprintf(out, "Орбитальных треков обновлено — %d\n", repaired)
			return err
		}
		for _, candidate := range candidates {
			changed, err := runner.RepairOrbit(ctx, candidate)
			if err != nil {
				return fmt.Errorf("orbital repair %s: %w", candidate, err)
			}
			if changed {
				repaired++
				if _, err := fmt.Fprintf(out, "Орбитальный трек обновлён — %s\n", candidate); err != nil {
					return err
				}
			}
			after = candidate
		}
	}
}

func ValidMode(mode string) bool {
	if _, _, _, _, ok := parseSafecastMerge(mode); ok {
		return true
	}
	if _, orbital := OrbitMode(mode); orbital {
		return true
	}
	if mode == "continue" || mode == "restart" || mode == "status" {
		return true
	}
	track, confirm := strings.CutPrefix(mode, "confirm-flight:")
	if confirm {
		return validTrack(track)
	}
	_, _, _, ok := parseLink(mode)
	return ok
}

func parseSafecastMerge(mode string) (sourceID, canonical, duplicate string, apply, ok bool) {
	fields, found := strings.CutPrefix(mode, "merge-safecast:")
	if !found {
		return "", "", "", false, false
	}
	parts := strings.Split(fields, ":")
	if len(parts) != 3 && !(len(parts) == 4 && parts[3] == "apply") {
		return "", "", "", false, false
	}
	if !validTrack(parts[1]) || !validTrack(parts[2]) || parts[1] == parts[2] ||
		parts[0] == "" || strings.IndexFunc(parts[0], func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
		return "", "", "", false, false
	}
	return parts[0], parts[1], parts[2], len(parts) == 4, true
}

func validTrack(track string) bool {
	return track != "" && len(track) <= 128 && !strings.ContainsAny(track, "\r\n\x00/\\")
}

func parseLink(mode string) (track, source, id string, ok bool) {
	fields, linked := strings.CutPrefix(mode, "link:")
	if !linked {
		return "", "", "", false
	}
	parts := strings.Split(fields, ":")
	if len(parts) != 3 || !validTrack(parts[0]) || (parts[1] != "safecast" && parts[1] != "atomfast") {
		return "", "", "", false
	}
	if parts[2] == "" || strings.IndexFunc(parts[2], func(r rune) bool { return r < '0' || r > '9' }) >= 0 {
		return "", "", "", false
	}
	return parts[0], parts[1], parts[2], true
}
