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
	for _, method := range []string{"upload", "archive", "sync", "utc-upload", "kml-after-log", "merge", "auto-merge"} {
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
			if method == "sync" || method == "kml-after-log" || method == "merge" || method == "auto-merge" {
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
				if method == "kml-after-log" || method == "merge" || method == "auto-merge" {
					kept, removed := "stored-log", track
					if method != "kml-after-log" {
						kept, removed = track, "stored-log"
						var report strings.Builder
						if err := consolidateSafecastTracks(boundary, store, "64241", kept, removed, originals, false, &report); err != nil {
							t.Fatal(err)
						}
						count, err := store.EnvironmentTrackMarkerCount(boundary, kept)
						if err != nil || count != pointCount || !strings.Contains(report.String(), "24 совпадений") {
							t.Fatalf("preview changed KML or missed matches: %d %v %s", count, err, report.String())
						}
						if method == "merge" {
							if err := consolidateSafecastTracks(boundary, store, "64241", removed, kept, originals, true, &report); err != nil {
								t.Fatal(err)
							}
						} else {
							third, err := load()
							if err != nil {
								t.Fatal(err)
							}
							for index := range third {
								third[index].TrackID = "another-log"
							}
							if err := store.InsertMarkersBulk(boundary, nil, third, store.Driver, 100, nil, database.WorkloadArchive); err != nil {
								t.Fatal(err)
							}
							for range 2 {
								_, target, err := processBGeigieZenFile(safecastimport.NewBytesFile([]byte(log.String()), "flight.log"), "reuploaded-log", store, store.Driver)
								if err != nil || target != kept {
									t.Fatalf("LOG selected %s while both copies exist: %v", target, err)
								}
							}
							thirdReference, err := store.ResolveTrackReference(boundary, "another-log")
							if err != nil || thirdReference.StorageID != kept {
								t.Fatalf("third copy did not become an alias: %+v %v", thirdReference, err)
							}
							count, err := store.EnvironmentTrackMarkerCount(boundary, "another-log")
							if err != nil || count != 0 {
								t.Fatalf("third copy has %d active measurements: %v", count, err)
							}
						}
						reference, err := store.ResolveTrackReference(boundary, removed)
						if err != nil || reference.StorageID != kept || reference.PublicID != kept {
							t.Fatalf("retired link: %+v %v", reference, err)
						}
						rows, err := safecastStoredTrack(boundary, store, kept)
						if err != nil || len(rows) != pointCount+1 {
							t.Fatalf("unique LOG point was not moved: %d, %v", len(rows), err)
						}
						details, err := store.LoadEnvironmentDetails(boundary, rows, database.WorkloadEnvironment)
						if err != nil || environment.Value(details[0].Original.Altitude) != 8000 || environment.Value(details[len(rows)-1].Original.Altitude) != 8000 {
							t.Fatalf("LOG heights were not preserved: %v", err)
						}
					}
					for range 2 {
						_, target, err := processAndStoreMarkersWithContext(boundary, append([]database.Marker(nil), saved...), "new-kml", store, store.Driver)
						if err != nil || target != kept {
							t.Fatalf("KML selected %s: %v", target, err)
						}
					}
					for name, want := range map[string]int64{removed: 0, "new-kml": 0, kept: pointCount + 1} {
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

func TestSafecastDuplicateProofUsesRadiationAcrossBothTracks(t *testing.T) {
	first := make([]database.Marker, 100)
	second := make([]database.Marker, len(first))
	for index := range first {
		point := database.Marker{Date: 1704150000 + int64(index)*5, Lat: 49, Lon: 14 + float64(index)/500, CountRate: 1}
		point.Original = &environment.Original{Format: "kml"}
		first[index] = point
		point.Original = &environment.Original{Format: "BNRDD", MinuteCounts: environment.Number("60")}
		point.Date += 7200
		second[index] = point
	}
	if _, identical := safecastDuplicatePairs(first, second, -7200); !identical {
		t.Fatal("identical CPM and coordinates across time-aligned tracks must match")
	}
	// Sparse discovery can still find the route, but the radiation readings
	// differ along most of it.
	for index := 15; index < len(second); index++ {
		second[index].Original.MinuteCounts = environment.Number("90")
	}
	if _, identical := safecastDuplicatePairs(first, second, -7200); identical {
		t.Fatal("a small matching subset is insufficient to delete another track")
	}
	if _, identical := safecastDuplicatePairs(first[:10], second[:15], -7200); identical {
		t.Fatal("coverage must be sufficient in both directions")
	}
}
