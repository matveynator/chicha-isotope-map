package database

import (
	"crypto/rand"
	"database/sql"
	"os"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

func TestPostgresDuplicateIndexCleanup(t *testing.T) {
	connection := os.Getenv("PELORA_TEST_PG")
	if connection == "" {
		t.Skip("set PELORA_TEST_PG to a temporary PostgreSQL instance")
	}
	store, err := sql.Open("pgx", connection)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()

	boundary := t.Context()
	schema := "pelora_index_test_" + strings.ToLower(rand.Text())
	execute := func(statement string) {
		t.Helper()
		if _, err := store.ExecContext(boundary, statement); err != nil {
			t.Fatal(err)
		}
	}
	execute("CREATE SCHEMA " + schema)
	defer func() {
		if _, err := store.Exec("DROP SCHEMA " + schema + " CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	execute("CREATE TABLE " + schema + ".tracks (trackID text PRIMARY KEY, extra text)")
	execute("CREATE INDEX idx_tracks_trackid ON " + schema + ".tracks (extra)")
	execute("CREATE TABLE " + schema + ".short_links (target text UNIQUE NOT NULL)")
	execute("CREATE INDEX idx_short_links_target_lookup ON " + schema + ".short_links (target)")

	execute("CREATE INDEX test_track_prefix_replacement ON " + schema + ".tracks (extra, trackID)")
	audit, err := os.ReadFile("../../scripts/postgres/index-audit.sql")
	if err != nil {
		t.Fatal(err)
	}
	_, overlap, ok := strings.Cut(string(audit), "WITH btree_indexes")
	if !ok {
		t.Fatal("index overlap audit missing")
	}
	overlap, _, _ = strings.Cut(overlap, "COMMIT;")
	pairs, err := store.QueryContext(boundary, "SELECT candidate, covering_index, overlap FROM (WITH btree_indexes "+strings.TrimSuffix(strings.TrimSpace(overlap), ";")+") AS matched_indexes WHERE schema=$1", schema)
	if err != nil {
		t.Fatal(err)
	}
	found := make(map[string]string)
	for pairs.Next() {
		var candidate, replacement, kind string
		if err := pairs.Scan(&candidate, &replacement, &kind); err != nil {
			pairs.Close()
			t.Fatal(err)
		}
		found[candidate+"/"+replacement] = kind
	}
	if err := pairs.Err(); err != nil {
		t.Fatal(err)
	}
	pairs.Close()
	if len(found) != 2 || found["idx_tracks_trackid/test_track_prefix_replacement"] != "leading keys" ||
		found["idx_short_links_target_lookup/short_links_target_key"] != "same keys" {
		t.Fatalf("detected index overlaps = %v", found)
	}

	execute("CREATE TABLE " + schema + ".markers (id bigint PRIMARY KEY, trackid text, zoom integer, date bigint, " +
		"CONSTRAINT markers_unique UNIQUE (trackid,zoom,date))")
	execute("CREATE UNIQUE INDEX idx_markers_unique ON " + schema + ".markers (trackid,zoom,date)")

	config, err := pgx.ParseConfig(connection)
	if err != nil {
		t.Fatal(err)
	}
	config.RuntimeParams["search_path"] = schema
	migrationStore := stdlib.OpenDB(*config)
	defer migrationStore.Close()
	migrationStore.SetMaxOpenConns(1)
	migration := &Database{DB: migrationStore, Driver: "pgx"}

	execute("CREATE TABLE " + schema + ".environment_records (kind text, record_key text, payload text, version bigint, PRIMARY KEY (kind,record_key))")
	execute("CREATE TABLE " + schema + ".realtime_measurements (id bigint PRIMARY KEY)")
	execute("CREATE TABLE " + schema + ".maintenance_state (task text PRIMARY KEY, status text,updated_at bigint, message text)")
	var originalTimeout string
	if err := migrationStore.QueryRowContext(boundary, "SHOW statement_timeout").Scan(&originalTimeout); err != nil {
		t.Fatal(err)
	}
	if err := migration.runPostgresMaintenance(boundary, t.Logf); err != nil {
		t.Fatal(err)
	}
	indexExists := func(name string) bool {
		t.Helper()
		var exists bool
		if err := store.QueryRowContext(boundary, "SELECT to_regclass($1) IS NOT NULL", schema+"."+name).Scan(&exists); err != nil {
			t.Fatal(err)
		}
		return exists
	}
	if indexExists("idx_markers_unique") || indexExists("idx_short_links_target_lookup") ||
		!indexExists("markers_unique") || !indexExists("idx_tracks_trackid") {
		t.Fatal("automatic migration did not distinguish exact duplicates from a different index")
	}
	var timeout, status string
	if err := migrationStore.QueryRowContext(boundary, "SHOW statement_timeout").Scan(&timeout); err != nil || timeout != originalTimeout {
		t.Fatalf("migration session setting leaked to the pool: %q, %v", timeout, err)
	}
	if err := migrationStore.QueryRowContext(boundary, "SELECT status FROM maintenance_state WHERE task=$1", postgresAutovacuumMigration).Scan(&status); err != nil || status != "done" {
		t.Fatalf("autovacuum migration state: %q, %v", status, err)
	}
	execute("INSERT INTO " + schema + ".markers VALUES (1,'track',0,100), (2,'track',0,100) ON CONFLICT ON CONSTRAINT markers_unique DO NOTHING")
	var measurementCount int
	if err := store.QueryRowContext(boundary, "SELECT COUNT(*) FROM "+schema+".markers").Scan(&measurementCount); err != nil || measurementCount != 1 {
		t.Fatalf("marker import conflicts = %d, %v", measurementCount, err)
	}
	execute("INSERT INTO " + schema + ".short_links (target) VALUES ('unique')")
	if _, err := store.ExecContext(boundary, "INSERT INTO "+schema+".short_links (target) VALUES ('unique')"); err == nil {
		t.Fatal("duplicate target accepted after removing secondary index")
	}
	execute("DROP INDEX " + schema + ".idx_tracks_trackid")
	execute("CREATE INDEX idx_tracks_trackid ON " + schema + ".tracks (trackID)")
	execute("ALTER TABLE " + schema + ".markers SET (autovacuum_vacuum_scale_factor=0.005)")
	if err := migration.runPostgresMaintenance(boundary, t.Logf); err != nil {
		t.Fatal(err)
	}
	if indexExists("idx_tracks_trackid") {
		t.Fatal("migration did not remove the tracks duplicate after replacement was available")
	}
	if err := migration.runPostgresMaintenance(boundary, t.Logf); err != nil {
		t.Fatal(err)
	}
	var options string
	if err := store.QueryRowContext(boundary, "SELECT reloptions::text FROM pg_class WHERE oid=to_regclass($1)", schema+".markers").Scan(&options); err != nil ||
		!strings.Contains(options, "autovacuum_vacuum_scale_factor=0.005") {
		t.Fatalf("restart overrode operator settings: %q, %v", options, err)
	}
	execute("CREATE TABLE " + schema + ".import_history (source text, source_id text, track_id text, status text)")
	execute("ALTER TABLE " + schema + ".markers ADD COLUMN lat float8, ADD COLUMN lon float8, ADD COLUMN doserate float8, ADD COLUMN countrate float8, ADD COLUMN speed float8")
	execute("INSERT INTO " + schema + ".environment_records VALUES ('track-terrain-analysis','terrain:1','-1',0)," +
		"('track-terrain-analysis','terrain:2','{}',0),('measurement','1','{}',0)," +
		"('measurement','9999','{}',0),('environment-quota','elevation:2000-01-01','3',0)")
	sqlBody := func(name string) string {
		t.Helper()
		content, err := os.ReadFile("../../scripts/postgres/" + name)
		if err != nil {
			t.Fatal(err)
		}
		var lines []string
		for _, line := range strings.Split(string(content), "\n") {
			if strings.Contains(line, "\\gset") || strings.HasPrefix(line, "\\") {
				continue
			}
			lines = append(lines, line)
		}
		return strings.NewReplacer(`:"schema"`, schema, `:'schema'`, "'"+schema+"'", `:'track_id'`, "'track'").Replace(strings.Join(lines, "\n"))
	}
	execute(sqlBody("data-audit.sql"))
	execute(strings.ReplaceAll(sqlBody("cleanup-completed-jobs.sql"), ":'apply'", "'off'"))
	var saved int
	if err := store.QueryRowContext(boundary, "SELECT COUNT(*) FROM "+schema+".environment_records").Scan(&saved); err != nil || saved != 5 {
		t.Fatalf("preview affected an environment record: %d, %v", saved, err)
	}
	cleanup := strings.ReplaceAll(sqlBody("cleanup-completed-jobs.sql"), ":'apply'", "'on'")
	execute(cleanup)
	execute(cleanup)
	if err := store.QueryRowContext(boundary, "SELECT COUNT(*) FROM "+schema+".environment_records").Scan(&saved); err != nil || saved != 3 {
		t.Fatalf("cleanup did not preserve the pending job and measurements: %d, %v", saved, err)
	}

}
