package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/matveynator/chicha-isotope-map/pkg/database"
	"github.com/matveynator/chicha-isotope-map/pkg/environment"
	"github.com/matveynator/chicha-isotope-map/pkg/safecastimport"
)

func TestSafecastFlightKMLUsesUTC(t *testing.T) {
	for _, sample := range []struct {
		id, firstTime string
	}{
		{"38324", "2018-07-10T20:31:45Z"},
		{"64241", "2024-06-30T08:47:58Z"},
	} {
		t.Run(sample.id, func(t *testing.T) {
			file, err := os.Open("rawdata/safecast/safecast-airplane-switch-timezones-" + sample.id + ".kml")
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			points, err := parseKML(sample.id, file)
			if err != nil {
				t.Fatal(err)
			}
			if got := time.Unix(points[0].Date, 0).UTC().Format(time.RFC3339); got != sample.firstTime {
				t.Fatalf("first timestamp = %s, want %s", got, sample.firstTime)
			}
			if points[0].Original.Altitude != nil {
				t.Fatal("the KML fixture unexpectedly contains a measured altitude")
			}
		})
	}
}

func TestSafecastFlightLogUpdatesExistingTrack(t *testing.T) {
	for _, method := range []string{"upload", "archive", "sync", "utc-upload", "kml-after-log", "merge"} {
		t.Run(method, func(t *testing.T) {
			boundary := t.Context()
			config := database.Config{DBType: "sqlite", DBPath: filepath.Join(t.TempDir(), "flight.db")}
			store, err := database.NewDatabase(config)
			if err != nil {
				t.Fatal(err)
			}
			defer store.DB.Close()
			if err := store.InitSchema(config, t.Logf); err != nil {
				t.Fatal(err)
			}

			const track = "public-flight"
			const pointCount = 24
			offset, expected := int64(-2*3600), pointCount
			if method == "utc-upload" {
				offset, expected = 0, pointCount+1
			}
			var log strings.Builder
			var saved []database.Marker
			for index := range pointCount + 1 {
				recorded := time.Date(2024, 7, 1, 12, 0, index*5, 0, time.UTC)
				fix := "A"
				if index == 1 {
					fix = "V"
				}
				fmt.Fprintf(&log, "$BNRDD,123,%s,60,5,120,A,4900.0,N,014%02d.0,E,8000,%s,7,100\n",
					recorded.Format(time.RFC3339), index, fix)
				if index == pointCount {
					break
				}
				saved = append(saved, database.Marker{
					TrackID: track, Date: recorded.Unix() + offset, Lat: 49, Lon: 14 + float64(index)/60,
					DoseRate: .18, CountRate: 1, Original: &environment.Original{Format: "kml", Source: "safecast-kml", Fix: "V"},
				})
			}
			if method != "kml-after-log" {
				if err := store.InsertMarkersBulk(boundary, nil, saved, store.Driver, 100, nil, database.WorkloadArchive); err != nil {
					t.Fatal(err)
				}
			}
			load := func() ([]database.Marker, error) {
				return parseBGeigieLog(strings.NewReader(log.String()))
			}
			recoverLog := func() error {
				switch method {
				case "upload", "utc-upload":
					_, target, err := processBGeigieZenFile(safecastimport.NewBytesFile([]byte(log.String()), "flight.log"), "new-flight", store, store.Driver)
					if err == nil && target != track {
						t.Fatalf("upload selected %s, want %s", target, track)
					}
					return err
				case "archive":
					feed := archiveFeed{
						db: store, source: "Safecast",
						load:   func(_ context.Context, _ archiveTrack) ([]database.Marker, error) { return load() },
						attach: func(_ context.Context, _ archiveTrack, _ string) error { return nil },
					}
					return feed.store(boundary, archiveTrack{ID: "38324"})
				default:
					return syncUpstream(boundary.Done(), store, track, nil, nil, nil)
				}
			}
			if method == "sync" || method == "kml-after-log" || method == "merge" {
				originals, err := load()
				if err != nil {
					t.Fatal(err)
				}
				for index := range originals {
					originals[index].TrackID = "stored-log"
				}
				if err := store.InsertMarkersBulk(boundary, nil, originals, store.Driver, 100, nil, database.WorkloadArchive); err != nil {
					t.Fatal(err)
				}
				if method == "kml-after-log" || method == "merge" {
					if method == "merge" {
						var report strings.Builder
						for range 2 {
							_, target, err := processBGeigieZenFile(safecastimport.NewBytesFile([]byte(log.String()), "flight.log"), "reuploaded-log", store, store.Driver)
							if err != nil || target != "stored-log" {
								t.Fatalf("LOG selected %s while both copies exist: %v", target, err)
							}
						}
						if err := consolidateSafecastTracks(boundary, store, "64241", "stored-log", track, originals, false, &report); err != nil {
							t.Fatal(err)
						}
						count, err := store.EnvironmentTrackMarkerCount(boundary, track)
						if err != nil || count != pointCount || !strings.Contains(report.String(), "24 совпадений") {
							t.Fatalf("preview changed KML or missed matches: %d %v %s", count, err, report.String())
						}
						if err := consolidateSafecastTracks(boundary, store, "64241", "stored-log", track, originals, true, &report); err != nil {
							t.Fatal(err)
						}
						reference, err := store.ResolveTrackReference(boundary, track)
						if err != nil || reference.StorageID != "stored-log" || reference.PublicID != "stored-log" {
							t.Fatalf("old link: %+v %v", reference, err)
						}
					}
					for range 2 {
						_, target, err := processAndStoreMarkersWithContext(boundary, append([]database.Marker(nil), saved...), "new-kml", store, store.Driver)
						if err != nil || target != "stored-log" {
							t.Fatalf("KML selected %s: %v", target, err)
						}
					}
					for name, want := range map[string]int64{track: 0, "new-kml": 0, "stored-log": pointCount + 1} {
						got, err := store.EnvironmentTrackMarkerCount(boundary, name)
						if err != nil || got != want {
							t.Fatalf("track %s has %d measurements, want %d: %v", name, got, want, err)
						}
					}
					return
				}
			}
			for range 2 {
				if err := recoverLog(); err != nil {
					t.Fatal(err)
				}
			}
			actual, err := store.EnvironmentMarkers(boundary, track, 0, expected+1)
			if err != nil || len(actual) != expected || actual[0].Date != saved[0].Date {
				t.Fatalf("stored track changed: %d points, %v", len(actual), err)
			}
			details, err := store.LoadEnvironmentDetails(boundary, actual, database.WorkloadEnvironment)
			if err != nil {
				t.Fatal(err)
			}
			height := environment.CalculateTerrain(*details[0].Original, environment.Terrain{Datum: "EGM96", Ground: environment.Number("500")}, nil)
			if height.Relative == nil || *height.Relative != 7500 {
				t.Fatalf("AGL = %v, original = %+v", height.Relative, details[0].Original)
			}
			if details[1].Original.Altitude != nil {
				t.Fatal("invalid GPS fix supplied a height")
			}
			bounds, found, err := store.MarkerTrackBounds(boundary, track, 0)
			if err != nil || !found || environment.Value(bounds.MaxAltitudeM) != 8000 {
				t.Fatalf("recovered aircraft bounds: %+v, %v", bounds, err)
			}
		})
	}
}
