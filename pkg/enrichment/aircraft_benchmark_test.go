package enrichment

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/matveynator/chicha-isotope-map/pkg/database"
	"github.com/matveynator/chicha-isotope-map/pkg/environment"
)

func BenchmarkClassifyAircraftTrack(b *testing.B) {
	store := aircraftBenchmarkStore(b, "flight")
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if err := classifyAircraftTrack(nil, store, b.Context(), "flight"); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkReviewUnchangedAircraftTrack(b *testing.B) {
	const track = "flight"
	store := aircraftBenchmarkStore(b, track)
	if err := reviewAircraftTrack(nil, store, b.Context(), track, "srtm90", false, nil); err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		if err := reviewAircraftTrack(nil, store, b.Context(), track, "srtm90", false, nil); err != nil {
			b.Fatal(err)
		}
	}
}

func aircraftBenchmarkStore(b *testing.B, track string) *database.Database {
	b.Helper()
	config := database.Config{DBType: "sqlite", DBPath: filepath.Join(b.TempDir(), "aircraft.db")}
	store, err := database.NewDatabase(config)
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = store.DB.Close() })
	if err := store.InitSchema(config, nil); err != nil {
		b.Fatal(err)
	}
	markers := make([]database.Marker, 2000)
	for index := range markers {
		markers[index] = database.Marker{TrackID: track, Date: 1700000000 + int64(index), Lat: 45, Lon: 10, Speed: 90, DoseRate: .1}
	}
	if err := store.InsertMarkersBulk(b.Context(), nil, markers, store.Driver, 100, nil, database.WorkloadUserUpload); err != nil {
		b.Fatal(err)
	}
	for after := int64(0); ; {
		page, err := store.EnvironmentMarkers(b.Context(), track, after, 100)
		if err != nil {
			b.Fatal(err)
		}
		if len(page) == 0 {
			break
		}
		records := make([]database.EnvironmentRecord, len(page))
		for index, marker := range page {
			records[index] = database.EnvironmentRecord{Key: key(marker), Payload: environment.Details{
				Environment: &environment.Result{
					Weather: environment.Weather{Origins: map[string]environment.Origin{strings.Repeat("archive-metadata", 64): {}}},
					Terrain: environment.Terrain{Relative: environment.Number("1500")},
				},
			}}
		}
		if err := store.SaveEnvironmentRecords(b.Context(), "measurement", records); err != nil {
			b.Fatal(err)
		}
		after = page[len(page)-1].ID
	}
	return store
}
