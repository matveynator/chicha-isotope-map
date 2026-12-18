package tracksync

import (
	"context"
	"errors"
	"io"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/matveynator/chicha-isotope-map/pkg/database"
	_ "github.com/matveynator/chicha-isotope-map/pkg/database/drivers"
	"github.com/matveynator/chicha-isotope-map/pkg/enrichment"
)

func TestContinueRestoresSourcesFromCurrentSession(t *testing.T) {
	config := database.Config{DBType: "sqlite", DBPath: filepath.Join(t.TempDir(), "sync.db")}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}
	boundary, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	point := database.Marker{TrackID: "safecast-1", Date: 1704150000, Lat: 49, Lon: 14, DoseRate: .18}
	atom := point
	atom.TrackID = "atomfast-2"
	if err := store.InsertMarkersBulk(boundary, nil, []database.Marker{point, atom}, store.Driver, 100, nil, database.WorkloadArchive); err != nil {
		t.Fatal(err)
	}
	upper, err := store.LatestEnvironmentMarkerID(boundary)
	if err != nil {
		t.Fatal(err)
	}
	// Safecast reached a marker page before the restart was interrupted.
	// AtomCloud, local tracks, and RadLab still have the previous session's progress.
	checkpoints := []database.EnvironmentRecord{
		{Key: parallelSessionKey, Payload: parallelSession{ID: "current", Upper: upper}},
		{Key: "v6:safecast", Payload: Progress{Upper: upper, Track: point.TrackID, After: 41, Recovered: true, SessionID: "current"}},
		{Key: "v6:atomfast", Payload: Progress{Upper: upper, Finished: true, SessionID: "previous"}},
		{Key: "v6:local", Payload: Progress{Upper: upper, Finished: true, SessionID: "previous"}},
	}
	if err := store.SaveEnvironmentRecords(boundary, progressKind, checkpoints); err != nil {
		t.Fatal(err)
	}
	refresh := make(chan enrichment.RefreshRequest)
	pages := make(chan enrichment.RefreshRequest, 2)
	go func() {
		for {
			select {
			case <-boundary.Done():
				return
			case request := <-refresh:
				select {
				case pages <- request:
				case <-boundary.Done():
					return
				}
				request.Reply <- enrichment.RefreshResult{Complete: true}
			}
		}
	}()
	archiveStarted := make(chan string, 1)
	runner := Runner{
		DB: store, Refresh: refresh,
		Archive: func(_ <-chan struct{}, mode, sessionID string, _ io.Writer) error {
			if mode != "continue" || sessionID != "current" {
				return errors.New("RadLab did not join the active session")
			}
			archiveStarted <- sessionID
			return nil
		},
		ArchiveProgress: func(context.Context) (ArchiveProgress, error) {
			return ArchiveProgress{Finished: true, SessionID: "previous"}, nil
		},
	}
	var syncLog strings.Builder
	if err := runner.Run(boundary.Done(), "continue", &syncLog); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(syncLog.String(), "статистика только по точкам после возобновления") {
		t.Fatalf("log does not identify a resumed legacy checkpoint:\n%s", syncLog.String())
	}
	got := make(map[string]int64)
	for len(pages) > 0 {
		page := <-pages
		got[page.Track] = page.After
	}
	if firstPage, ok := got[atom.TrackID]; len(got) != 2 || !ok || firstPage != 0 || got[point.TrackID] != 41 {
		t.Fatalf("unexpected resumed pages: %v", got)
	}
	if len(archiveStarted) != 1 {
		t.Fatal("the old RadLab checkpoint suppressed the active session")
	}
}
