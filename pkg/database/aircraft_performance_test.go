package database

import (
	"path/filepath"
	"reflect"
	"testing"

	_ "github.com/matveynator/chicha-isotope-map/pkg/database/drivers"
)

func TestAircraftIndexMigrationAndViewportSelection(t *testing.T) {
	for _, driver := range []string{"sqlite", "chai"} {
		t.Run(driver, func(t *testing.T) {
			config := Config{DBType: driver, DBPath: filepath.Join(t.TempDir(), "migration.db")}
			store, err := NewDatabase(config)
			if err != nil {
				t.Fatal(err)
			}
			defer store.DB.Close()
			if err := store.InitSchema(config, t.Logf); err != nil {
				t.Fatal(err)
			}
			markers := []Marker{
				{TrackID: "walking", Lat: 49, Lon: 14, Date: 1700000000, Speed: 3, DoseRate: .1},
				{TrackID: "driving", Lat: 49, Lon: 14.01, Date: 1700000001, Speed: 20, DoseRate: .1},
				{TrackID: "slow-plane", Lat: 49, Lon: 14.02, Date: 1700000002, Speed: 3, DoseRate: .1},
				{TrackID: "reviewed-ground", Lat: 49, Lon: 14.03, Date: 1700000003, Speed: 90, DoseRate: .1},
				{TrackID: "unknown-fast", Lat: 49, Lon: 14.04, Date: 1700000004, Speed: 90, DoseRate: .1},
				{TrackID: "manual-plane", Lat: 49, Lon: 14.05, Date: 1700000005, Speed: 3, DoseRate: .1},
			}
			if err := store.InsertMarkersBulk(t.Context(), nil, markers, driver, 100, nil, WorkloadUserUpload); err != nil {
				t.Fatal(err)
			}
			if err := store.SaveEnvironmentRecords(t.Context(), "plane-agl", []EnvironmentRecord{
				{Key: "slow-plane", Payload: true}, {Key: "reviewed-ground", Payload: false},
				{Key: "manual-plane", Payload: false},
			}); err != nil {
				t.Fatal(err)
			}
			if err := store.SaveEnvironmentRecords(t.Context(), "plane-confirmed", []EnvironmentRecord{{Key: "manual-plane", Payload: true}}); err != nil {
				t.Fatal(err)
			}
			if err := store.QueueTrackRefresh(t.Context(), "walking"); err != nil {
				t.Fatal(err)
			}

			// Upgrade an already populated database twice to check that the
			// normal background migration is repeatable and retains its data.
			for range 2 {
				<-store.EnsureIndexesAsync(t.Context(), config, t.Logf)
			}
			names := []string{"idx_markers_raw_track_id", "idx_markers_environment_id", "idx_markers_zoom_bounds_speed"}
			if driver == "sqlite" {
				names = append(names, "idx_environment_pending_refresh_cover", "idx_environment_plane_agl", "idx_environment_plane_confirmed")
			}
			for _, name := range names {
				exists, err := store.indexExistsPortable(t.Context(), driver, name)
				if err != nil || !exists {
					t.Fatalf("migration missing index %s: %v", name, err)
				}
			}
			for _, bounds := range []Bounds{
				{MinLat: 48, MinLon: 13, MaxLat: 50, MaxLon: 15},
				{MinLat: -90, MinLon: -180, MaxLat: 90, MaxLon: 180},
			} {
				for _, test := range []struct {
					selection AircraftSelection
					ranges []SpeedRange
					want map[string]bool
				}{
					{AircraftInclude, []SpeedRange{{Min: 70, Max: 1000}}, map[string]bool{"slow-plane": true, "unknown-fast": true, "manual-plane": true}},
					{AircraftExclude, []SpeedRange{{Min: 7, Max: 70}}, map[string]bool{"driving": true, "reviewed-ground": true}},
					{AircraftExclude, []SpeedRange{{Min: 0, Max: 7}}, map[string]bool{"walking": true}},
				} {
					result, err := store.GetMarkersByZoomBoundsSpeed(t.Context(), 0, bounds.MinLat, bounds.MinLon, bounds.MaxLat, bounds.MaxLon, 0, 0, test.ranges, driver, test.selection)
					if err != nil {
						t.Fatal(err)
					}
					got := make(map[string]bool)
					for _, marker := range result {
						got[marker.TrackID] = true
					}
					if !reflect.DeepEqual(got, test.want) {
						t.Fatalf("bounds %+v: got %v, want %v", bounds, got, test.want)
					}
				}
			}
			_, track, after, err := store.NextTrackRefresh(t.Context())
			if err != nil || track != "walking" || after != 0 {
				t.Fatalf("pending refresh lost after migration: %s %d %v", track, after, err)
			}
			statuses, err := store.TrackAircraftStatuses(t.Context(), []string{"manual-plane", "reviewed-ground", "walking"})
			if err != nil || statuses["manual-plane"].Transport(3) != "plane" || statuses["reviewed-ground"].Transport(90) != "car" || statuses["walking"].Transport(3) != "ped" {
				t.Fatalf("transport mismatch: %v %v", statuses, err)
			}
		})
	}
}
