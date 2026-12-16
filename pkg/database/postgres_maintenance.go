package database

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"time"
)

const postgresAutovacuumMigration = "postgres-autovacuum-thresholds-v1"

func (db *Database) migratePostgresMaintenance(boundary context.Context, logf func(string, ...any)) {
	for _, delay := range []time.Duration{10 * time.Second, 45 * time.Second, 0} {
		err := db.runPostgresMaintenance(boundary, logf)
		if err == nil || boundary.Err() != nil {
			return
		}
		var postgresError interface{ SQLState() string }
		retry := errors.As(err, &postgresError) &&
			(postgresError.SQLState() == "55P03" || postgresError.SQLState() == "57014")
		if !retry || delay == 0 {
			logf("PostgreSQL maintenance incomplete: %v", err)
			return
		}
		logf("PostgreSQL maintenance waiting to retry in %s: %v", delay, err)
		timer := time.NewTimer(delay)
		select {
		case <-timer.C:
		case <-boundary.Done():
			timer.Stop()
			return
		}
	}
}

// Concurrent index removal requires its own session outside a transaction.
// Discard that session so its deadlines and advisory lock cannot outlive this job.
func (db *Database) runPostgresMaintenance(boundary context.Context, logf func(string, ...any)) error {
	connection, err := db.DB.Conn(boundary)
	if err != nil {
		return err
	}
	defer connection.Close()
	defer func() { _ = connection.Raw(func(any) error { return driver.ErrBadConn }) }()

	var writable bool
	if err := connection.QueryRowContext(boundary, `
SELECT NOT pg_catalog.pg_is_in_recovery() AND current_setting('transaction_read_only') = 'off'
`).Scan(&writable); err != nil {
		return err
	}
	if !writable {
		logf("PostgreSQL maintenance skipped on read-only connection")
		return nil
	}
	if _, err := connection.ExecContext(boundary, `
SELECT pg_catalog.set_config('lock_timeout', '60s', false),
       pg_catalog.set_config('statement_timeout', '5min', false)
`); err != nil {
		return err
	}
	var acquired bool
	if err := connection.QueryRowContext(boundary, `
SELECT pg_catalog.pg_try_advisory_lock(19380714, pg_catalog.hashtext(current_schema()))
`).Scan(&acquired); err != nil {
		return err
	}
	if !acquired {
		logf("PostgreSQL maintenance is already running on another instance")
		return nil
	}

	duplicates := []struct{ table, index, keptConstraint string }{
		{"markers", "idx_markers_unique", "markers_unique"},
		{"short_links", "idx_short_links_target_lookup", ""},
		{"tracks", "idx_tracks_trackid", ""},
	}
	for _, duplicate := range duplicates {
		var statement sql.NullString
		var bytes int64
		err := connection.QueryRowContext(boundary, postgresDuplicateIndexDropQuery,
			duplicate.table, duplicate.index, duplicate.keptConstraint).Scan(&statement, &bytes)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return fmt.Errorf("inspect index %s: %w", duplicate.index, err)
		}
		if !statement.Valid {
			logf("PostgreSQL maintenance kept index %s: no equivalent index backing an active constraint", duplicate.index)
			continue
		}
		logf("PostgreSQL maintenance dropping duplicate index %s concurrently", duplicate.index)
		if _, err := connection.ExecContext(boundary, statement.String); err != nil {
			return fmt.Errorf("drop duplicate index %s: %w", duplicate.index, err)
		}
		logf("PostgreSQL maintenance dropped duplicate index %s (%d bytes before drop)", duplicate.index, bytes)
	}

	changed, err := migratePostgresAutovacuum(boundary, connection)
	if err != nil {
		return fmt.Errorf("configure autovacuum: %w", err)
	}
	if changed {
		logf("PostgreSQL maintenance configured autovacuum for markers, environment_records and realtime_measurements")
	}
	return nil
}

// The candidate names are fixed. PostgreSQL quotes the actual schema and index
// name and emits DDL only when the replacement enforces an equivalent key.
const postgresDuplicateIndexDropQuery = `
SELECT CASE WHEN duplicate.relkind = 'i' AND NOT duplicate.relispartition
       AND NOT removed.indisprimary AND removed.indisunique = ($3 <> '')
       AND NOT removed.indisexclusion AND NOT removed.indisreplident AND NOT removed.indisclustered
       AND removed.indpred IS NULL AND removed.indexprs IS NULL
       AND NOT EXISTS (SELECT 1 FROM pg_catalog.pg_constraint WHERE conindid = removed.indexrelid)
       AND EXISTS (
         SELECT 1
         FROM pg_catalog.pg_index AS kept
         JOIN pg_catalog.pg_class AS replacement ON replacement.oid = kept.indexrelid
         JOIN pg_catalog.pg_constraint AS constraint_row ON constraint_row.conindid = kept.indexrelid
         WHERE kept.indrelid = removed.indrelid AND kept.indexrelid <> removed.indexrelid
           AND kept.indisvalid AND kept.indisready AND kept.indislive AND kept.indisunique
           AND kept.indimmediate AND kept.indpred IS NULL AND kept.indexprs IS NULL
           AND COALESCE(to_jsonb(kept)->>'indnullsnotdistinct', 'false') =
               COALESCE(to_jsonb(removed)->>'indnullsnotdistinct', 'false')
           AND kept.indkey = removed.indkey AND kept.indclass = removed.indclass
           AND kept.indcollation = removed.indcollation AND kept.indoption = removed.indoption
           AND kept.indnatts = removed.indnatts AND kept.indnkeyatts = removed.indnkeyatts
           AND replacement.relam = duplicate.relam
           AND constraint_row.conrelid = kept.indrelid AND constraint_row.convalidated
           AND constraint_row.contype IN ('p', 'u')
           AND ($3 = '' OR constraint_row.conname = $3)
       )
       THEN pg_catalog.format('DROP INDEX CONCURRENTLY IF EXISTS %I.%I', namespace.nspname, duplicate.relname)
       END, pg_catalog.pg_relation_size(duplicate.oid)
FROM pg_catalog.pg_class AS table_relation
JOIN pg_catalog.pg_namespace AS namespace ON namespace.oid = table_relation.relnamespace
JOIN pg_catalog.pg_index AS removed ON removed.indrelid = table_relation.oid
JOIN pg_catalog.pg_class AS duplicate ON duplicate.oid = removed.indexrelid
WHERE table_relation.relname = $1 AND namespace.nspname = current_schema()
  AND duplicate.relname = $2`

func migratePostgresAutovacuum(boundary context.Context, connection *sql.Conn) (bool, error) {
	var done bool
	if err := connection.QueryRowContext(boundary, `
SELECT EXISTS (SELECT 1 FROM maintenance_state WHERE task = $1 AND status = 'done')
`, postgresAutovacuumMigration).Scan(&done); err != nil || done {
		return false, err
	}

	transaction, err := connection.BeginTx(boundary, nil)
	if err != nil {
		return false, err
	}
	defer transaction.Rollback()

	// ALTER TABLE uses a relation lock, so keep its wait shorter than the
	// concurrent drop, which can wait for transactions already using the index.
	if _, err := transaction.ExecContext(boundary, `
SELECT pg_catalog.set_config('lock_timeout', '5s', true),
       pg_catalog.set_config('statement_timeout', '60s', true)
`); err != nil {
		return false, err
	}

	settings := []struct {
		table, vacuumScale, analyzeScale  string
		vacuumThreshold, analyzeThreshold int
	}{
		{"markers", "0.01", "0.01", 100000, 100000},
		{"environment_records", "0.02", "0.02", 50000, 25000},
		{"realtime_measurements", "0.02", "0.02", 10000, 5000},
	}
	for _, table := range settings {
		statement := formatSQL(`ALTER TABLE ONLY %s SET (
autovacuum_enabled = true,
autovacuum_vacuum_threshold = %d,
autovacuum_vacuum_scale_factor = %s,
autovacuum_analyze_threshold = %d,
autovacuum_analyze_scale_factor = %s)`, table.table, table.vacuumThreshold,
			table.vacuumScale, table.analyzeThreshold, table.analyzeScale)
		if _, err := transaction.ExecContext(boundary, statement); err != nil {
			return false, err
		}
	}
	if _, err := transaction.ExecContext(boundary, `
INSERT INTO maintenance_state (task, status, updated_at, message)
VALUES ($1, 'done', $2, 'Configured table autovacuum thresholds')
ON CONFLICT (task) DO UPDATE SET status = excluded.status, updated_at = excluded.updated_at, message=excluded.message
`, postgresAutovacuumMigration, time.Now().Unix()); err != nil {
		return false, err
	}
	err = transaction.Commit()
	return err == nil, err
}
