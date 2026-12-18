package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// TrackSyncScope captures a stable upper bound for raw markers in a run.
func (db *Database) TrackSyncScope(ctx context.Context) (int64, int64, error) {
	var last, total int64
	err := db.DB.QueryRowContext(ctx, `SELECT COALESCE(MAX(id),0),COUNT(DISTINCT trackID) FROM markers WHERE zoom=0 AND trackID<>'' AND COALESCE(transport,'')<>'orbit'`).Scan(&last, &total)
	return last, total, err
}

func (db *Database) TrackSyncIDs(ctx context.Context, after string, upper int64, limit int) ([]string, error) {
	next := newPlaceholderGenerator(db.Driver)
	query := formatSQL(`SELECT DISTINCT trackID FROM markers WHERE trackID>%s AND zoom=0 AND id<=%s AND COALESCE(transport,'')<>'orbit' ORDER BY trackID LIMIT %s`, next(), next(), next())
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

type TrackSyncTarget struct {
	Track, Source string
}

// TrackSyncTargets assigns each track to one worker for the session, including
// older imports linked to an upstream source under a different track ID.
func (db *Database) TrackSyncTargets(ctx context.Context, upper int64) ([]TrackSyncTarget, error) {
	query := formatSQL(`SELECT trackID, CASE
		WHEN trackID IN (SELECT track_id FROM import_history WHERE status='imported' AND source='safecast') THEN 'safecast'
		WHEN trackID IN (SELECT track_id FROM import_history WHERE status='imported' AND source='atomfast') THEN 'atomfast'
		ELSE '' END
		FROM (SELECT DISTINCT trackID FROM markers
		      WHERE zoom=0 AND trackID<>'' AND COALESCE(transport,'')<>'orbit' AND id<=%s) sync_tracks`, placeholder(db.Driver, 1))
	rows, err := db.DB.QueryContext(ctx, query, upper)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var targets []TrackSyncTarget
	for rows.Next() {
		var target TrackSyncTarget
		if err := rows.Scan(&target.Track, &target.Source); err != nil {
			return nil, err
		}
		if target.Source == "" {
			source, id, prefixed := strings.Cut(target.Track, "-")
			if number, err := strconv.ParseInt(id, 10, 64); prefixed && err == nil && number > 0 &&
				(source == "safecast" || source == "atomfast") {
				target.Source = source
			}
		}
		targets = append(targets, target)
	}
	return targets, rows.Err()
}

func (db *Database) TrackImportSources(ctx context.Context, track string) ([]ImportHistory, error) {
	query := formatSQL(`SELECT DISTINCT source,source_id FROM import_history WHERE track_id=%s AND status='imported' AND source IN ('safecast','atomfast') ORDER BY source,source_id`, placeholder(db.Driver, 1))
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
const trackWeatherKind = "track-weather"
const trackAnalysisKind = "track-terrain-analysis"

func (db *Database) QueueTrackRefresh(ctx context.Context, track string) error {
	key := track + ":" + strconv.FormatInt(time.Now().UnixNano(), 10)
	// Each stage can make progress even if scheduling the other stage fails.
	return errors.Join(db.SaveTrackWeather(ctx, key, 0), db.SaveTrackRefresh(ctx, key, 0))
}

func (db *Database) QueueTrackWeather(ctx context.Context, track string) error {
	key := track + ":" + strconv.FormatInt(time.Now().UnixNano(), 10)
	return db.SaveTrackWeather(ctx, key, 0)
}

func (db *Database) SaveTrackRefresh(ctx context.Context, key string, after int64) error {
	return db.SaveEnvironmentRecords(ctx, trackRefreshKind, []EnvironmentRecord{{Key: key, Payload: after}})
}

// EnsureTrackWeather promotes uploads queued by older versions without
// overwriting weather progress already recorded by the independent worker.
func (db *Database) EnsureTrackWeather(ctx context.Context, key string) error {
	records, err := db.EnvironmentRecords(ctx, trackWeatherKind, []string{key}, WorkloadEnvironment)
	if err != nil || records[key] != nil {
		return err
	}
	return db.SaveTrackWeather(ctx, key, 0)
}

func (db *Database) SaveTrackWeather(ctx context.Context, key string, after int64) error {
	return db.SaveEnvironmentRecords(ctx, trackWeatherKind, []EnvironmentRecord{{Key: key, Payload: after}})
}

func (db *Database) NextTrackRefresh(ctx context.Context) (key, track string, after int64, err error) {
	return db.NextTrackRefreshAfter(ctx, "")
}

func (db *Database) NextTrackRefreshAfter(ctx context.Context, afterKey string) (key, track string, after int64, err error) {
	return db.nextTrackStage(ctx, trackRefreshKind, afterKey)
}

func (db *Database) NextTrackWeather(ctx context.Context) (key, track string, after int64, err error) {
	return db.nextTrackStage(ctx, trackWeatherKind, "")
}

func (db *Database) nextTrackStage(ctx context.Context, kind, afterKey string) (key, track string, after int64, err error) {
	key, payload, err := db.nextEnvironmentTask(ctx, kind, afterKey)
	if err != nil || key == "" {
		return "", "", 0, err
	}
	end := strings.LastIndexByte(key, ':')
	after, err = strconv.ParseInt(payload, 10, 64)
	if err != nil || end <= 0 {
		return "", "", 0, fmt.Errorf("invalid track refresh record %q", key)
	}
	return key, key[:end], after, nil
}

// TerrainAnalysis identifies a track or a bounded part of the raw marker stream.
type TerrainAnalysis struct {
	Track          string
	After, Through int64
}

func (db *Database) QueueTerrainAnalysis(ctx context.Context, job TerrainAnalysis) error {
	key := "terrain:" + strconv.FormatInt(time.Now().UnixNano(), 10)
	return db.SaveEnvironmentRecords(ctx, trackAnalysisKind, []EnvironmentRecord{{Key: key, Payload: job}})
}

func (db *Database) NextTerrainAnalysis(ctx context.Context) (string, TerrainAnalysis, error) {
	var job TerrainAnalysis
	key, payload, err := db.nextEnvironmentTask(ctx, trackAnalysisKind, "")
	if err == nil && key != "" {
		err = json.Unmarshal([]byte(payload), &job)
	}
	return key, job, err
}

func (db *Database) SaveTerrainAnalysis(ctx context.Context, key string, job TerrainAnalysis, complete bool) error {
	var payload any = job
	if complete {
		payload = -1
	}
	return db.SaveEnvironmentRecords(ctx, trackAnalysisKind, []EnvironmentRecord{{Key: key, Payload: payload}})
}

func (db *Database) nextEnvironmentTask(ctx context.Context, kind, afterKey string) (key, payload string, err error) {
	// Kind strings come from the internal queue constants. Literal predicates
	// let the planners use partial indexes on SQLite and PostgreSQL.
	afterArg := placeholder(db.Driver, 1)
	query := formatSQL("SELECT record_key,payload FROM environment_records WHERE kind='%s' AND payload<>'-1' AND record_key>%s ORDER BY record_key LIMIT 1", kind, afterArg)
	if db.Driver == "clickhouse" {
		query = formatSQL("SELECT record_key,argMax(payload,version) AS latest FROM environment_records WHERE kind='%s' AND record_key>%s GROUP BY record_key HAVING latest<>'-1' ORDER BY record_key LIMIT 1", kind, afterArg)
	}
	err = db.withSerializedConnectionFor(ctx, WorkloadEnvironment, func(boundary context.Context, connection *sql.DB) error {
		return connection.QueryRowContext(boundary, query, afterKey).Scan(&key, &payload)
	})
	if err == sql.ErrNoRows {
		return "", "", nil
	}
	return key, payload, err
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
	return db.replaceTrackLayers(ctx, track, "", previous, raw, layers, nil)
}

func (db *Database) replaceTrackLayers(ctx context.Context, track, publicID string, previous, raw, layers, orbital []Marker) error {
	query := formatSQL(`DELETE FROM markers WHERE trackID=%s AND zoom>0`, placeholder(db.Driver, 1))
	if db.Driver == "clickhouse" {
		if err := db.SaveEnvironmentRecords(ctx, "track-layer-repair", []EnvironmentRecord{{Key: track, Payload: true}}); err != nil {
			return err
		}
		if err := db.updateClickHouseOrbit(ctx, track, orbital); err != nil {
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
		if orbital != nil {
			if err := db.saveEnvironmentGroups(ctx, orbitProjection(track, publicID)...); err != nil {
				return err
			}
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
		if orbital != nil {
			if err := db.updateOrbitRows(run, tx, track, orbital); err != nil {
				return err
			}
			projection, args, err := db.environmentGroupsQuery(orbitProjection(track, publicID))
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(run, projection, args...); err != nil {
				return err
			}
		}
		if err := db.InsertMarkersBulk(run, tx, raw, db.Driver, 1000, nil, WorkloadArchive); err != nil {
			return err
		}
		if err := db.execMarkerChange(run, tx, previous, query, track); err != nil {
			return err
		}
		if err := db.InsertMarkersBulk(run, tx, layers, db.Driver, 1000, nil, WorkloadArchive); err != nil {
			return err
		}
		return tx.Commit()
	})
}
