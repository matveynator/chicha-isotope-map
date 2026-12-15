package database

import (
	"context"
	"database/sql"
	"fmt"
	"strings"
	"time"
)

// =====================
// Import history
// =====================

// ImportHistory describes a single import attempt stored for de-duplication.
// The table is intentionally non-authoritative so operators can wipe it and
// force a full re-import without touching the real track data.
type ImportHistory struct {
	Source   string
	SourceID string
	TrackID  string
	Status   string
	Imported int64
	Message  string
}

// FindImportHistory returns an existing import history record for the given
// source ID so importers can skip already-processed payloads.
func (db *Database) FindImportHistory(ctx context.Context, source, sourceID, dbType string) (ImportHistory, bool, error) {
	source = strings.TrimSpace(source)
	sourceID = strings.TrimSpace(sourceID)
	if source == "" || sourceID == "" {
		return ImportHistory{}, false, nil
	}
	phSource := placeholder(dbType, 1)
	phSourceID := placeholder(dbType, 2)
	query := formatSQL(`SELECT source, source_id, track_id, status, imported_at, message FROM import_history WHERE source = %s AND source_id = %s LIMIT 1`, phSource, phSourceID)
	var record ImportHistory
	var (
		trackID sql.NullString
		status  sql.NullString
		message sql.NullString
	)

	ctx, cancel := queueFriendlyContext(ctx, serializedWaitFloor)
	defer cancel()

	found := false
	err := db.withSerializedConnectionFor(ctx, WorkloadArchive, func(runCtx context.Context, conn *sql.DB) error {
		if err := conn.QueryRowContext(runCtx, query, source, sourceID).Scan(&record.Source, &record.SourceID, &trackID, &status, &record.Imported, &message); err != nil {
			if err == sql.ErrNoRows {
				return nil
			}
			return fmt.Errorf("find import history: %w", err)
		}
		found = true
		return nil
	})
	if err != nil {
		return ImportHistory{}, false, err
	}
	if !found {
		return ImportHistory{}, false, nil
	}
	record.TrackID = strings.TrimSpace(trackID.String)
	record.Status = strings.TrimSpace(status.String)
	record.Message = strings.TrimSpace(message.String)
	return record, true, nil
}

// CountImportHistory reports how many records exist for a source so loaders can
// decide whether to run a full backfill or a delta refresh.
func (db *Database) CountImportHistory(ctx context.Context, source, dbType string) (int64, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return 0, nil
	}
	phSource := placeholder(dbType, 1)
	query := formatSQL(`SELECT COUNT(*) FROM import_history WHERE source = %s`, phSource)
	var count int64
	ctx, cancel := queueFriendlyContext(ctx, serializedWaitFloor)
	defer cancel()

	if err := db.withSerializedConnectionFor(ctx, WorkloadArchive, func(runCtx context.Context, conn *sql.DB) error {
		if err := conn.QueryRowContext(runCtx, query, source).Scan(&count); err != nil {
			return fmt.Errorf("count import history: %w", err)
		}
		return nil
	}); err != nil {
		return 0, err
	}
	return count, nil
}

// ImportHistoryStats returns the total count and latest import timestamp for a
// source so callers can log health information without scanning full history.
func (db *Database) ImportHistoryStats(ctx context.Context, source, dbType string) (int64, time.Time, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return 0, time.Time{}, nil
	}
	phSource := placeholder(dbType, 1)
	query := formatSQL(`SELECT COUNT(*), MAX(imported_at) FROM import_history WHERE source = %s`, phSource)
	var (
		count       int64
		lastImport  sql.NullInt64
		latestStamp time.Time
	)
	ctx, cancel := queueFriendlyContext(ctx, serializedWaitFloor)
	defer cancel()

	if err := db.withSerializedConnectionFor(ctx, WorkloadArchive, func(runCtx context.Context, conn *sql.DB) error {
		if err := conn.QueryRowContext(runCtx, query, source).Scan(&count, &lastImport); err != nil {
			return fmt.Errorf("import history stats: %w", err)
		}
		return nil
	}); err != nil {
		return 0, time.Time{}, err
	}
	if lastImport.Valid {
		latestStamp = time.Unix(lastImport.Int64, 0).UTC()
	}
	return count, latestStamp, nil
}

// LatestImportHistory returns the newest source ID and timestamp for a source
// so callers can include the freshest identifier in logs.
func (db *Database) LatestImportHistory(ctx context.Context, source, dbType string) (string, time.Time, error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return "", time.Time{}, nil
	}
	phSource := placeholder(dbType, 1)
	query := formatSQL(`SELECT source_id, imported_at FROM import_history WHERE source = %s ORDER BY imported_at DESC LIMIT 1`, phSource)
	var (
		sourceID  sql.NullString
		imported  sql.NullInt64
		latestAt  time.Time
		latestStr string
	)
	ctx, cancel := queueFriendlyContext(ctx, serializedWaitFloor)
	defer cancel()

	if err := db.withSerializedConnectionFor(ctx, WorkloadArchive, func(runCtx context.Context, conn *sql.DB) error {
		if err := conn.QueryRowContext(runCtx, query, source).Scan(&sourceID, &imported); err != nil {
			if err == sql.ErrNoRows {
				return nil
			}
			return fmt.Errorf("latest import history: %w", err)
		}
		return nil
	}); err != nil {
		return "", time.Time{}, err
	}
	if sourceID.Valid {
		latestStr = strings.TrimSpace(sourceID.String)
	}
	if imported.Valid {
		latestAt = time.Unix(imported.Int64, 0).UTC()
	}
	return latestStr, latestAt, nil
}

// EnsureImportHistory records a completed import so future runs can skip
// already-processed sources. The caller controls the status value.
func (db *Database) EnsureImportHistory(ctx context.Context, source, sourceID, trackID, status, message, dbType string) error {
	source = strings.TrimSpace(source)
	sourceID = strings.TrimSpace(sourceID)
	trackID = strings.TrimSpace(trackID)
	status = strings.TrimSpace(status)
	message = strings.TrimSpace(message)
	if source == "" || sourceID == "" {
		return nil
	}
	if status == "" {
		status = "imported"
	}
	importedAt := time.Now().Unix()

	ctx, cancel := queueFriendlyContext(ctx, serializedWaitFloor)
	defer cancel()

	return db.withSerializedConnectionFor(ctx, WorkloadArchive, func(runCtx context.Context, conn *sql.DB) error {
		if strings.ToLower(dbType) == "clickhouse" {
			existsStmt := "SELECT 1 FROM import_history WHERE source = ? AND source_id = ? LIMIT 1"
			var exists int
			if err := conn.QueryRowContext(runCtx, existsStmt, source, sourceID).Scan(&exists); err == nil {
				return nil
			}
			stmt := "INSERT INTO import_history (source, source_id, track_id, status, imported_at, message) VALUES (?, ?, ?, ?, ?, ?)"
			if _, err := conn.ExecContext(runCtx, stmt, source, sourceID, trackID, status, importedAt, message); err != nil {
				return fmt.Errorf("insert import history: %w", err)
			}
			return nil
		}

		insertSource := placeholder(dbType, 1)
		insertSourceID := placeholder(dbType, 2)
		insertTrackID := placeholder(dbType, 3)
		insertStatus := placeholder(dbType, 4)
		insertImported := placeholder(dbType, 5)
		insertMessage := placeholder(dbType, 6)
		existsSource := placeholder(dbType, 7)
		existsSourceID := placeholder(dbType, 8)
		stmt := formatSQL(`INSERT INTO import_history (source, source_id, track_id, status, imported_at, message)
SELECT %s, %s, %s, %s, %s, %s
WHERE NOT EXISTS (SELECT 1 FROM import_history WHERE source = %s AND source_id = %s);`, insertSource, insertSourceID, insertTrackID, insertStatus, insertImported, insertMessage, existsSource, existsSourceID)
		if _, err := conn.ExecContext(runCtx, stmt, source, sourceID, trackID, status, importedAt, message, source, sourceID); err != nil {
			return fmt.Errorf("insert import history: %w", err)
		}
		return nil
	})
}

func (db *Database) TrackHasRawMarkers(ctx context.Context, track string) (bool, error) {
	if track == "" {
		return false, nil
	}
	query := "SELECT 1 FROM markers WHERE trackID = " + placeholder(db.Driver, 1) + " AND zoom = 0 LIMIT 1"
	found := false
	err := db.withSerializedConnectionFor(ctx, WorkloadArchive, func(boundary context.Context, conn *sql.DB) error {
		var one int
		err := conn.QueryRowContext(boundary, query, track).Scan(&one)
		if err == sql.ErrNoRows {
			return nil
		}
		found = err == nil
		return err
	})
	return found, err
}

// ArchiveMeasurement identifies a raw point across revisions of the speed calculation.
type ArchiveMeasurement struct {
	Date                          int64
	Lat, Lon, DoseRate, CountRate float64
}

func ArchiveMeasurementOf(marker Marker) ArchiveMeasurement {
	return ArchiveMeasurement{marker.Date, marker.Lat, marker.Lon, marker.DoseRate, marker.CountRate}
}

func (db *Database) ArchiveMeasurementSpeeds(ctx context.Context, trackID string) (map[ArchiveMeasurement]float64, error) {
	query := formatSQL(`SELECT date,lat,lon,doseRate,countRate,speed FROM markers WHERE trackID=%s AND zoom=0 ORDER BY id DESC`, placeholder(db.Driver, 1))
	rows, err := db.DB.QueryContext(ctx, query, trackID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	speeds := make(map[ArchiveMeasurement]float64)
	for rows.Next() {
		var measurement ArchiveMeasurement
		var speed float64
		if err := rows.Scan(&measurement.Date, &measurement.Lat, &measurement.Lon, &measurement.DoseRate, &measurement.CountRate, &speed); err != nil {
			return nil, err
		}
		speeds[measurement] = speed
	}
	return speeds, rows.Err()
}

type SafecastDeviceCandidate struct {
	TrackID  string
	SourceID string
}

func (db *Database) SafecastDeviceCandidates(ctx context.Context, after string, limit int) ([]SafecastDeviceCandidate, error) {
	next := newPlaceholderGenerator(db.Driver)
	query := formatSQL(`SELECT track_name, MAX(source_id) FROM (
SELECT trackID AS track_name, '' AS source_id FROM tracks WHERE trackID > %s AND trackID LIKE 'safecast-%%'
UNION ALL
SELECT track_id AS track_name, source_id FROM import_history WHERE source='safecast' AND track_id > %s AND status='imported'
UNION ALL
SELECT track_name, '' AS source_id FROM (
	SELECT DISTINCT trackID AS track_name FROM markers
	WHERE trackID > %s AND zoom = 0 AND (device_name IN ('Safecast', 'SAFECAST', 'safecast') OR detector IN ('Safecast', 'SAFECAST', 'safecast'))
	ORDER BY track_name LIMIT %s
) AS legacy
) AS candidates GROUP BY track_name ORDER BY track_name LIMIT %s`, next(), next(), next(), next(), next())
	var candidates []SafecastDeviceCandidate
	err := db.withSerializedConnectionFor(ctx, WorkloadArchive, func(boundary context.Context, conn *sql.DB) error {
		rows, err := conn.QueryContext(boundary, query, after, after, after, limit, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var candidate SafecastDeviceCandidate
			if err := rows.Scan(&candidate.TrackID, &candidate.SourceID); err != nil {
				return err
			}
			candidates = append(candidates, candidate)
		}
		return rows.Err()
	})
	return candidates, err
}

func (db *Database) LabelSafecastDevice(ctx context.Context, track, device string) error {
	next := newPlaceholderGenerator(db.Driver)
	legacyLabel := ""
	if device == "CzechRad" {
		legacyLabel = "bgeigie"
	}
	query := formatSQL(`UPDATE markers SET device_name = %s WHERE trackID = %s
AND LOWER(TRIM(COALESCE(device_name, ''))) IN ('', 'safecast', 'unknown', 'unknown device', %s)`, next(), next(), next())
	return db.withSerializedConnectionFor(ctx, WorkloadArchive, func(boundary context.Context, conn *sql.DB) error {
		return db.execMarkerTrackRowsChange(boundary, conn, query, device, track, legacyLabel)
	})
}
