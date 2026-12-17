package database

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

func markerRegionPostgres(test testing.TB) *Database {
	test.Helper()
	connection := os.Getenv("PELORA_TEST_PG")
	if connection == "" {
		test.Skip("set PELORA_TEST_PG to a temporary PostgreSQL instance")
	}
	store, err := sql.Open("pgx", connection)
	if err != nil {
		test.Fatal(err)
	}
	test.Cleanup(func() { store.Close() })
	// Temporary inputs shadow the application tables for this connection only.
	store.SetMaxOpenConns(1)
	for _, statement := range []string{
		`CREATE TEMP TABLE markers (id BIGINT PRIMARY KEY,doseRate DOUBLE PRECISION,date BIGINT,
		lon DOUBLE PRECISION,lat DOUBLE PRECISION,countRate DOUBLE PRECISION,zoom INTEGER,
		speed DOUBLE PRECISION,trackID TEXT,device_name TEXT)`,
		`CREATE TEMP TABLE environment_records (kind TEXT,record_key TEXT,payload TEXT,version BIGINT)`,
		`INSERT INTO markers SELECT n,n%31,(n-1)/5,(-62+n%37)/32.0,(-34+n%49)/32.0,
		n%19,4,n%36,CASE WHEN n%21=0 THEN 'live:1' WHEN n%31=0 THEN ' x ' ELSE 'x' END,''
		FROM generate_series(1,50153) AS n`,
		`CREATE INDEX ON markers(zoom,lat,lon)`,
		`CREATE INDEX ON markers(zoom,date)`,
		`ANALYZE markers`,
	} {
		if _, err := store.ExecContext(test.Context(), statement); err != nil {
			test.Fatal(err)
		}
	}
	return &Database{DB: store, Driver: "pgx"}
}

func markerRegionPostgresIDs(test testing.TB, store *Database, pageSize, depth, sqlZoom int) (ids []int64, firstLatency time.Duration) {
	test.Helper()
	winners := make(map[[2]int]Marker)
	const zoom = 4
	filter := func(page []Marker) []Marker {
		selected := page[:0]
		for _, marker := range page {
			cell := [2]int{int(marker.Lat * (1 << zoom)), int(marker.Lon * (1 << zoom))}
			if previous, found := winners[cell]; found {
				switch {
				case marker.DoseRate != previous.DoseRate:
					if marker.DoseRate < previous.DoseRate {
						continue
					}
				case marker.Date != previous.Date:
					if marker.Date < previous.Date {
						continue
					}
				case marker.TrackID != previous.TrackID:
					if marker.TrackID > previous.TrackID {
						continue
					}
				default:
					if marker.ID >= previous.ID {
						continue
					}
				}
			}
			winners[cell] = marker
			selected = append(selected, marker)
		}
		return selected
	}
	started := time.Now()
	markers, failures := store.StreamRegionMarkerCards(test.Context(), zoom, Bounds{MinLat: -2, MaxLat: 2, MinLon: -2, MaxLon: 2}, nil, AircraftUnfiltered, RegionMarkerRead{
		PageSize: pageSize, Prefetch: depth, SQLCellZoom: sqlZoom, SelectPage: filter,
	})
	for marker := range markers {
		if len(ids) == 0 {
			firstLatency = time.Since(started)
		}
		ids = append(ids, marker.ID)
	}
	for err := range failures {
		if err != nil {
			test.Fatal(err)
		}
	}
	return ids, firstLatency
}

func TestPostgresMarkerRegionParity(t *testing.T) {
	store := markerRegionPostgres(t)
	expected, _ := markerRegionPostgresIDs(t, store, 256, 0, 0)
	if len(expected) == 0 {
		t.Fatal("no reference markers")
	}
	for _, size := range []int{256, 512, 1024, 2048, 4096} {
		for _, depth := range []int{0, 1, 2} {
			for _, sqlZoom := range []int{0, 4} {
				actual, _ := markerRegionPostgresIDs(t, store, size, depth, sqlZoom)
				if !reflect.DeepEqual(expected, actual) {
					t.Fatalf("page %d, depth %d, SQL zoom %d: selected %d markers, want ordered %d", size, depth, sqlZoom, len(actual), len(expected))
				}
			}
		}
	}
	region := Bounds{MinLat: -2, MaxLat: 2, MinLon: -2, MaxLon: 2}
	summary, err := store.ReadMarkerRegionSummary(t.Context(), 4, region, nil, AircraftUnfiltered, &region)
	if err != nil {
		t.Fatal(err)
	}
	if summary != (MarkerRegionSummary{TrackCount: 1, MinTs: 1, MaxTs: 10030, VisibleCount: 50148, VisibleMinTs: 1, VisibleMaxTs: 10030}) {
		t.Fatalf("summary = %+v", summary)
	}
}

func TestPostgresMarkerRegionExplain(t *testing.T) {
	store := markerRegionPostgres(t)
	tx, err := store.DB.BeginTx(t.Context(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	for _, setting := range []string{"SET LOCAL statement_timeout = '10s'", "SET LOCAL temp_file_limit = '32MB'"} {
		if _, err := tx.ExecContext(t.Context(), setting); err != nil {
			t.Fatal(err)
		}
	}
	for _, cursor := range []int{0, 5000, 9700} {
		for _, size := range []int{32, 256, 512, 1024, 2048, 4096} {
			page := fmt.Sprintf("SELECT * FROM markers WHERE zoom=4 AND lat BETWEEN -2 AND 2 AND lon BETWEEN -2 AND 2 AND (date,id) > (%d,0) ORDER BY date,id LIMIT %d", cursor, size)
			for variant, query := range []string{page, rankMarkerPage(page, 4, false)} {
				var plan []byte
				if err := tx.QueryRowContext(t.Context(), "EXPLAIN (ANALYZE, BUFFERS, FORMAT JSON) "+query).Scan(&plan); err != nil {
					t.Fatal(err)
				}
				if !json.Valid(plan) {
					t.Fatalf("invalid plan: %s", plan)
				}
				t.Logf("cursor=%d page=%d SQL=%t %s", cursor, size, variant != 0, plan)
			}
		}
	}
}

func BenchmarkPostgresMarkerRegion(b *testing.B) {
	store := markerRegionPostgres(b)
	for _, size := range []int{256, 512, 1024, 2048, 4096} {
		for _, depth := range []int{0, 1, 2} {
			for _, sqlZoom := range []int{0, 4} {
				b.Run(fmt.Sprintf("%d/prefetch%d/sql%t", size, depth, sqlZoom != 0), func(b *testing.B) {
					var first time.Duration
					for b.Loop() {
						_, latency := markerRegionPostgresIDs(b, store, size, depth, sqlZoom)
						first += latency
					}
					b.ReportMetric(float64(first.Microseconds())/float64(b.N), "us/first")
				})
			}
		}
	}
}

func BenchmarkPostgresMarkerCardBind(b *testing.B) {
	store := markerRegionPostgres(b)
	if _, err := store.DB.ExecContext(b.Context(), `INSERT INTO environment_records
		SELECT 'marker-card-terrain', lpad(to_hex(n),64,'0'), '{}', 1 FROM generate_series(1,4096,37) AS n
	`); err != nil {
		b.Fatal(err)
	}
	for _, size := range []int{256, 512, 1024, 2048, 4096} {
		keys := make([]string, size)
		params := make([]any, size)
		placeholders := make([]string, size)
		for index := range keys {
			keys[index] = fmt.Sprintf("%064x", index+1)
			params[index] = keys[index]
			placeholders[index] = placeholder("pgx", index+1)
		}
		for _, variant := range []struct {
			name, predicate string
			args            []any
		}{
			{"array", "record_key=ANY($1::text[])", []any{keys}},
			{"parameters", "record_key IN (" + strings.Join(placeholders, ",") + ")", params},
		} {
			b.Run(fmt.Sprintf("%d/%s", size, variant.name), func(b *testing.B) {
				query := formatSQL("SELECT record_key,payload FROM environment_records WHERE %s", variant.predicate)
				expected := (size + 36) / 37
				for b.Loop() {
					rows, err := store.DB.QueryContext(b.Context(), query, variant.args...)
					if err != nil {
						b.Fatal(err)
					}
					count := 0
					for rows.Next() {
						var key, payload string
						if err := rows.Scan(&key, &payload); err != nil {
							rows.Close()
							b.Fatal(err)
						}
						count++
					}
					rows.Close()
					if err := rows.Err(); err != nil {
						b.Fatal(err)
					}
					if count != expected {
						b.Fatalf("got %d cards, want %d", count, expected)
					}
				}
			})
		}
	}
}
