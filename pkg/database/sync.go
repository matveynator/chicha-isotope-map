package database

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// TrackSyncScope captures a stable upper bound for raw markers in a run.
func (db *Database) TrackSyncScope(ctx context.Context) (int64, int64, error) {
	var last, total int64
	err := db.DB.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0),COUNT(DISTINCT trackID) FROM markers WHERE zoom=0 AND trackID<>''`).Scan(&last, &total)
	return last, total, err
}

func (db *Database) TrackSyncIDs(ctx context.Context, after string, upper int64, limit int) ([]string, error) {
	next := newPlaceholderGenerator(db.Driver)
	query := formatSQL(`SELECT DISTINCT trackID FROM markers WHERE trackID>%s AND zoom=0 AND id<=%s ORDER BY trackID LIMIT %s`, next(), next(), next())
	rows, err := db.DB.QueryContext(ctx, query, after, upper, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var tracks []string
	for rows.Next() {
		var track string
		if err := rows.Scan(&track); err != nil {
			return nil, err
		}
		tracks = append(tracks, track)
	}
	return tracks, rows.Err()
}

func (db *Database) TrackImportSources(ctx context.Context, track string) ([]ImportHistory, error) {
	query := formatSQL(`SELECT DISTINCT source,source_id FROM import_history WHERE track_id=%s AND status='imported' ORDER BY source,source_id`, placeholder(db.Driver, 1))
	rows, err := db.DB.QueryContext(ctx, query, track)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var sources []ImportHistory
	for rows.Next() {
		record := ImportHistory{TrackID: track}
		if err := rows.Scan(&record.Source, &record.SourceID); err != nil {
			return nil, err
		}
		sources = append(sources, record)
	}
	return sources, rows.Err()
}

const trackRefreshKind = "track-refresh"

func (db *Database) QueueTrackRefresh(ctx context.Context, track string) error {
	key := track + ":" + strconv.FormatInt(time.Now().UnixNano(), 10)
	return db.SaveTrackRefresh(ctx, key, 0)
}

func (db *Database) SaveTrackRefresh(ctx context.Context, key string, after int64) error {
	return db.SaveEnvironmentRecords(ctx, trackRefreshKind, []EnvironmentRecord{{Key: key, Payload: after}})
}

func (db *Database) NextTrackRefresh(ctx context.Context) (key, track string, after int64, err error) {
	query := `SELECT record_key,payload FROM environment_records WHERE kind='track-refresh' AND payload<>'-1' ORDER BY record_key LIMIT 1`
	if db.Driver == "clickhouse" {
		query = `SELECT record_key,argMax(payload,version) AS latest FROM environment_records WHERE kind='track-refresh' GROUP BY record_key HAVING latest<>'-1' ORDER BY record_key LIMIT 1`
	}
	var payload string
	err = db.withSerializedConnectionFor(ctx, WorkloadEnvironment, func(boundary context.Context, connection *sql.DB) error {
		return connection.QueryRowContext(boundary, query).Scan(&key, &payload)
	})
	if err == sql.ErrNoRows {
		return "", "", 0, nil
	}
	if err != nil {
		return "", "", 0, err
	}
	track, _, _ = strings.Cut(key, ":")
	if end := strings.LastIndexByte(key, ':'); end > 0 {
		track = key[:end]
	}
	after, err = strconv.ParseInt(payload, 10, 64)
	if err != nil || track == "" {
		return "", "", 0, fmt.Errorf("invalid track refresh record %q", key)
	}
	return key, track, after, nil
}

func (db *Database) TrackLayersNeedRepair(ctx context.Context, track string) (bool, error) {
	if db.Driver != "clickhouse" {
		return false, nil
	}
	records, err := db.EnvironmentRecords(ctx, "track-layer-repair", []string{track}, WorkloadArchive)
	return string(records[track]) == "true", err
}

// ReplaceTrackLayers commits new raw samples and their map projection together
// where transactions are available. ClickHouse retains a repair intent until
// both layers have been written.
func (db *Database) ReplaceTrackLayers(ctx context.Context, track string, previous, raw, layers []Marker) error {
	query := formatSQL(`DELETE FROM markers WHERE trackID=%s AND zoom>0`, placeholder(db.Driver, 1))
	if db.Driver == "clickhouse" {
		if err := db.SaveEnvironmentRecords(ctx, "track-layer-repair", []EnvironmentRecord{{Key: track, Payload: true}}); err != nil {
			return err
		}
		if err := db.InsertMarkersBulk(ctx, nil, raw, db.Driver, 1000, nil, WorkloadArchive); err != nil {
			return err
		}
		if _, err := db.DB.ExecContext(ctx, query+" SETTINGS lightweight_deletes_sync=2", track); err != nil {
			return err
		}
		if err := db.InsertMarkersBulk(ctx, nil, layers, db.Driver, 1000, nil, WorkloadArchive); err != nil {
			return err
		}
		return db.SaveEnvironmentRecords(ctx, "track-layer-repair", []EnvironmentRecord{{Key: track, Payload: false}})
	}
	return db.withSerializedConnectionFor(ctx, WorkloadArchive, func(run context.Context, conn *sql.DB) error {
		var options *sql.TxOptions
		if db.Driver == "pgx" {
			options = &sql.TxOptions{Isolation: sql.LevelSerializable}
		}
		tx, err := conn.BeginTx(run, options)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		expectedLast := int64(0)
		for _, marker := range previous {
			expectedLast = max(expectedLast, marker.ID)
		}
		check := formatSQL(`SELECT COUNT(*),COALESCE(MAX(id),0) FROM markers WHERE trackID=%s AND zoom=0`, placeholder(db.Driver, 1))
		var count, last int64
		if err := tx.QueryRowContext(run, check, track).Scan(&count, &last); err != nil {
			return err
		}
		if count != int64(len(previous)) || last != expectedLast {
			return fmt.Errorf("track %s changed during layer preparation", track)
		}
		if err := db.InsertMarkersBulk(run, tx, raw, db.Driver, 1000, nil, WorkloadArchive); err != nil {
			return err
		}
		if _, err := tx.ExecContext(run, query, track); err != nil {
			return err
		}
		if err := db.InsertMarkersBulk(run, tx, layers, db.Driver, 1000, nil, WorkloadArchive); err != nil {
			return err
		}
		return tx.Commit()
	})
}
