package enrichment

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"github.com/matveynator/chicha-isotope-map/pkg/database"
	_ "github.com/matveynator/chicha-isotope-map/pkg/database/drivers"
	"github.com/matveynator/chicha-isotope-map/pkg/environment"
)

func TestTerrainBatchAssociatesAndCachesSamples(t *testing.T) {
	config := database.Config{DBType: "sqlite", DBPath: filepath.Join(t.TempDir(), "terrain.db")}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}

	stop := make(chan struct{})
	timer := time.AfterFunc(5*time.Second, func() { close(stop) })
	defer timer.Stop()

	providers := Config{Providers: environment.Providers{Elevation: "test"}}
	const terrainKind = "dem-v1:test"
	cachedHeight := environment.Number("20")
	err = store.SaveEnvironmentRecords(context.Background(), terrainKind, []database.EnvironmentRecord{
		{Key: "45.0000000,10.0000000", Payload: environment.Terrain{Ground: cachedHeight}},
	})
	if err != nil {
		t.Fatal(err)
	}

	markers := []database.Marker{
		{Lat: 45, Lon: 10},
		{Lat: 100, Lon: 20},
		{Lat: 46, Lon: 11},
		{Lat: 47, Lon: 12},
	}
	jobs := make(chan terrainJob)
	requested := make(chan []environment.Location, 1)
	go func() {
		select {
		case <-stop:
		case job := <-jobs:
			requested <- job.Locations
			job.Reply <- terrainReply{Terrain: []environment.Terrain{
				{Ground: environment.Number("0"), Dataset: "srtm30m"},
				{Ground: environment.Number("-12"), Dataset: "srtm30m"},
			}}
		}
	}()

	now := time.Now().UTC()
	samples, err := pageTerrain(stop, store, providers, jobs, markers, now)
	if err != nil {
		t.Fatal(err)
	}
	locations := <-requested
	if len(locations) != 2 || locations[0].Lat != 46 || locations[1].Lat != 47 {
		t.Fatalf("unexpected terrain requests: %+v", locations)
	}
	assertSamples := func(samples []environment.Terrain) {
		t.Helper()
		if len(samples) != 4 ||
			environment.Value(samples[0].Ground) != 20 || samples[1].Ground != nil ||
			samples[2].Ground == nil || *samples[2].Ground != 0 ||
			environment.Value(samples[3].Ground) != -12 {
			t.Fatalf("terrain samples don't match their original positions: %+v", samples)
		}
	}
	assertSamples(samples)

	cached, err := pageTerrain(stop, store, providers, nil, markers, now)
	if err != nil {
		t.Fatalf("second batch did not use the persistent cache: %v", err)
	}
	assertSamples(cached)
}
