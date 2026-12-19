package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"
)

// =====================
// Track metadata helpers
// =====================

// StreamTrackSummaries streams metadata about tracks ordered by their ID.
// We delegate to the shared streamTrackSummaries helper so future filters
// (year/month) reuse the same channel-based plumbing.
func (db *Database) StreamTrackSummaries(
	ctx context.Context,
	startAfter string,
	limit int,
	dbType string,
) (<-chan TrackSummary, <-chan error) {
	return db.streamTrackSummaries(ctx, startAfter, limit, dbType, false, 0, 0)
}

// StreamTrackSummariesByDateRange restricts tracks to a time window.
// We expose it for the year/month API variants so they can reuse the
// streaming pattern without duplicating SQL logic.
func (db *Database) StreamTrackSummariesByDateRange(
	ctx context.Context,
	startAfter string,
	limit int,
	from int64,
	to int64,
	dbType string,
) (<-chan TrackSummary, <-chan error) {
	return db.streamTrackSummaries(ctx, startAfter, limit, dbType, true, from, to)
}

// streamTrackSummaries performs the actual query and pushes rows over
// channels so handlers can encode responses progressively.
func (db *Database) streamTrackSummaries(
	ctx context.Context,
	startAfter string,
	limit int,
	dbType string,
	restrictDates bool,
	from int64,
	to int64,
) (<-chan TrackSummary, <-chan error) {
	results := make(chan TrackSummary)
	errs := make(chan error, 1)

	go func() {
		defer close(results)
		defer close(errs)

		nextPlaceholder := newPlaceholderGenerator(dbType)
		conditions := []string{formatSQL("trackID > %s", nextPlaceholder())}
		// Skip realtime-only track IDs so JSON archives focus on persisted journeys.
		conditions = append(conditions, formatSQL("trackID NOT LIKE %s", nextPlaceholder()))
		args := []any{startAfter, "live:%"}
		// Avoid filtering by zoom so every stored measurement contributes
		// to the per-track metadata. Keeping the SQL simple mirrors the Go
		// proverb "Simplicity is complicated", but it ensures archives do
		// not miss tracks whose markers were ingested with varying zooms.

		if restrictDates {
			// The API provides inclusive start and exclusive end boundaries
			// so date math stays consistent with Go's time package.
			conditions = append(conditions, formatSQL("date >= %s", nextPlaceholder()))
			args = append(args, from)
			conditions = append(conditions, formatSQL("date < %s", nextPlaceholder()))
			args = append(args, to)
		}

		limitClause := ""
		if limit > 0 {
			limitClause = formatSQL(" LIMIT %s", nextPlaceholder())
			args = append(args, limit)
		}

		query := formatSQL(`SELECT trackID, MIN(id) AS first_id, MAX(id) AS last_id, COUNT(*) AS marker_count
FROM markers
WHERE %s
GROUP BY trackID
ORDER BY trackID%s;`, strings.Join(conditions, " AND "), limitClause)

		rows, err := db.DB.QueryContext(ctx, query, args...)
		if err != nil {
			errs <- fmt.Errorf("list tracks: %w", err)
			return
		}
		defer rows.Close()

		// We read the entire page before emitting results so we can compute the
		// starting index once. This avoids hammering PostgreSQL with COUNT(DISTINCT)
		// calls for every single track, which previously spiked CPU during archive
		// creation. The buffered slice stays small because callers already cap
		// page sizes.
		capHint := limit
		if capHint <= 0 {
			capHint = 1024
		}
		summaries := make([]TrackSummary, 0, capHint)
		for rows.Next() {
			var summary TrackSummary
			if err := rows.Scan(&summary.TrackID, &summary.FirstID, &summary.LastID, &summary.MarkerCount); err != nil {
				errs <- fmt.Errorf("scan track summary: %w", err)
				return
			}
			summaries = append(summaries, summary)
		}

		if err := rows.Err(); err != nil {
			errs <- fmt.Errorf("iterate track summaries: %w", err)
			return
		}

		if len(summaries) == 0 {
			errs <- nil
			return
		}

		trimmed := strings.TrimSpace(startAfter)
		baseIndex := int64(0)
		haveBase := false

		if trimmed != "" {
			// When resuming from a known track we only need its index once
			// per page. Subsequent tracks increment locally without extra SQL.
			var count int64
			if count, err = db.CountTrackIDsUpTo(ctx, trimmed, dbType); err != nil {
				errs <- fmt.Errorf("count track ids base: %w", err)
				return
			}
			baseIndex = count
			haveBase = true
		}

		if !haveBase {
			// For the very first page we derive the base from the first row.
			// Using a second query here is still cheaper than doing it per track
			// and the buffer keeps the connection free before the next query.
			var firstCount int64
			if firstCount, err = db.CountTrackIDsUpTo(ctx, summaries[0].TrackID, dbType); err != nil {
				errs <- fmt.Errorf("count track ids first page: %w", err)
				return
			}
			baseIndex = firstCount - 1
			if baseIndex < 0 {
				baseIndex = 0
			}
		}

		for i := range summaries {
			summaries[i].Index = baseIndex + int64(i) + 1

			select {
			case <-ctx.Done():
				errs <- ctx.Err()
				return
			case results <- summaries[i]:
			}
		}

		errs <- nil
	}()

	return results, errs
}

// CountTracks returns the total number of distinct track IDs.
// The API layer uses this to hint clients about the upper bound of the
// pagination sequence so they can plan how many requests to issue. We count all
// markers regardless of zoom so archive exports never miss tracks whose data
// arrived with differing zoom levels, while filtering out realtime and blank
// IDs so the total matches the paged track summaries.
func (db *Database) CountTracks(ctx context.Context) (int64, error) {
	// Counting without zoom filters keeps the archive progress estimates
	// accurate because every stored measurement contributes to the total
	// upfront. This follows the proverb "Simplicity is complicated" by
	// preferring a portable query that still covers all ingestion paths.
	// We also exclude realtime-only IDs to keep this count aligned with the
	// archive and API summary streams.
	row := db.DB.QueryRowContext(ctx, `SELECT COUNT(DISTINCT trackID)
FROM markers
WHERE trackID IS NOT NULL
  AND trackID <> ''
  AND trackID NOT LIKE 'live:%'`)
	var count sql.NullInt64
	if err := row.Scan(&count); err != nil {
		return 0, fmt.Errorf("count tracks: %w", err)
	}
	if !count.Valid {
		return 0, nil
	}
	return count.Int64, nil
}

// TrackExists checks whether a track identifier already exists in the registry
// table. We keep it lightweight so loaders can avoid duplicate network fetches.
func (db *Database) TrackExists(ctx context.Context, trackID, dbType string) (bool, error) {
	if db == nil || db.DB == nil {
		return false, fmt.Errorf("database unavailable")
	}
	trackID = strings.TrimSpace(trackID)
	if trackID == "" {
		return false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	query := formatSQL("SELECT 1 FROM tracks WHERE trackID = %s LIMIT 1", placeholder(dbType, 1))
	var one int
	ctx, cancel := queueFriendlyContext(ctx, serializedWaitFloor)
	defer cancel()

	err := db.withSerializedConnectionFor(ctx, WorkloadWebRead, func(runCtx context.Context, conn *sql.DB) error {
		if err := conn.QueryRowContext(runCtx, query, trackID).Scan(&one); err != nil {
			if err == sql.ErrNoRows {
				return nil
			}
			return fmt.Errorf("track exists: %w", err)
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	return one == 1, nil
}

// GetTrackSummary returns metadata for a single track.
// Keeping this function tiny lets the HTTP handler reuse the information
// for range validation without duplicating SQL statements.
func (db *Database) GetTrackSummary(ctx context.Context, trackID, dbType string) (TrackSummary, error) {
	summary := TrackSummary{TrackID: trackID}
	query := `SELECT MIN(id) AS first_id, MAX(id) AS last_id, COUNT(*) AS marker_count
FROM markers
WHERE trackID = %s GROUP BY zoom ORDER BY zoom LIMIT 1;`

	placeholder := "?"
	if strings.ToLower(dbType) == "pgx" {
		placeholder = "$1"
	}

	// The lowest stored layer is the raw track where raw data are available.
	query = formatSQL(query, placeholder)

	ctx, cancel := queueFriendlyContext(ctx, serializedWaitFloor)
	defer cancel()

	err := db.withSerializedConnectionFor(ctx, WorkloadWebRead, func(ctx context.Context, conn *sql.DB) error {
		row := conn.QueryRowContext(ctx, query, trackID)
		var firstID sql.NullInt64
		var lastID sql.NullInt64
		var markerCount sql.NullInt64
		if err := row.Scan(&firstID, &lastID, &markerCount); err != nil {
			if err == sql.ErrNoRows {
				return nil
			}
			return fmt.Errorf("track summary: %w", err)
		}
		// Aggregates can return NULL for empty datasets, so normalize to zero to keep
		// downstream logic simple and avoid scan errors when a track has no markers.
		if firstID.Valid {
			summary.FirstID = firstID.Int64
		}
		if lastID.Valid {
			summary.LastID = lastID.Int64
		}
		if markerCount.Valid {
			summary.MarkerCount = markerCount.Int64
		}
		return nil
	})
	if err != nil {
		return summary, err
	}
	return summary, nil
}

// ResolveTrackMarkerZoom returns the densest precomputed zoom layer at or below
// the requested zoom, falling back to the nearest higher layer when older
// databases do not have a lower layer for that track.
func (db *Database) ResolveTrackMarkerZoom(ctx context.Context, trackID string, requestedZoom int, dbType string) (int, error) {
	if requestedZoom < 1 {
		requestedZoom = 1
	}
	if requestedZoom > 20 {
		requestedZoom = 20
	}

	firstPlaceholder := "?"
	secondPlaceholder := "?"
	if strings.ToLower(dbType) == "pgx" {
		firstPlaceholder = "$1"
		secondPlaceholder = "$2"
	}
	maxAtOrBelowQuery := formatSQL(
		`SELECT MAX(zoom) FROM markers WHERE trackID = %s AND zoom > 0 AND zoom <= %s;`,
		firstPlaceholder,
		secondPlaceholder,
	)
	minAboveQuery := formatSQL(
		`SELECT MIN(zoom) FROM markers WHERE trackID = %s AND zoom > %s;`,
		firstPlaceholder,
		secondPlaceholder,
	)

	var maxZoom sql.NullInt64
	if err := db.DB.QueryRowContext(ctx, maxAtOrBelowQuery, trackID, requestedZoom).Scan(&maxZoom); err != nil {
		return requestedZoom, fmt.Errorf("resolve track marker zoom: %w", err)
	}
	if maxZoom.Valid && maxZoom.Int64 > 0 {
		return int(maxZoom.Int64), nil
	}

	var minZoom sql.NullInt64
	if err := db.DB.QueryRowContext(ctx, minAboveQuery, trackID, requestedZoom).Scan(&minZoom); err != nil {
		return requestedZoom, fmt.Errorf("resolve track marker zoom fallback: %w", err)
	}
	if minZoom.Valid && minZoom.Int64 > 0 {
		return int(minZoom.Int64), nil
	}
	return requestedZoom, nil
}

type TrackViewBounds struct {
	Bounds
	West, East   float64
	MaxAltitudeM *float64 `json:",omitempty"`
}

const trackViewAltitudeKind = "track-view-altitude"

func (db *Database) trackViewAltitude(ctx context.Context, track string) (float64, error) {
	records, err := db.EnvironmentRecords(ctx, trackViewAltitudeKind, []string{track}, WorkloadWebRead)
	if err != nil || len(records[track]) == 0 {
		return 0, err
	}
	var height float64
	err = json.Unmarshal(records[track], &height)
	return height, err
}

// SaveTrackViewAltitude preserves the maximum when telemetry was recovered
// separately from the original marker rows.
func (db *Database) SaveTrackViewAltitude(ctx context.Context, track string, height float64) error {
	previous, err := db.trackViewAltitude(ctx, track)
	if err != nil || previous == height {
		return err
	}
	return db.SaveEnvironmentRecords(ctx, trackViewAltitudeKind, []EnvironmentRecord{{Key: track, Payload: height}})
}

// MarkerTrackBounds fits tracks across the antimeridian and includes their highest raw measurement.
func (db *Database) MarkerTrackBounds(ctx context.Context, trackID string, zoom int) (TrackViewBounds, bool, error) {
	query := formatSQL(`SELECT MIN(lat),MIN(lon),MAX(lat),MAX(lon),MAX(altitude),
		MIN(CASE WHEN lon<0 THEN lon+360 ELSE lon END),
		MAX(CASE WHEN lon<0 THEN lon+360 ELSE lon END)
		FROM markers WHERE trackID=%s AND zoom=%s GROUP BY zoom`, placeholder(db.Driver, 1), placeholder(db.Driver, 2))
	var bounds TrackViewBounds
	var altitude sql.NullFloat64
	var shiftedWest, shiftedEast float64
	err := db.DB.QueryRowContext(ctx, query, trackID, zoom).Scan(
		&bounds.MinLat, &bounds.MinLon, &bounds.MaxLat, &bounds.MaxLon, &altitude, &shiftedWest, &shiftedEast)
	if err == sql.ErrNoRows {
		return TrackViewBounds{}, false, nil
	}
	bounds.West, bounds.East = bounds.MinLon, bounds.MaxLon
	if shiftedEast-shiftedWest < bounds.East-bounds.West {
		bounds.West, bounds.East = shiftedWest, shiftedEast
	}
	if altitude.Valid && !math.IsNaN(altitude.Float64) && !math.IsInf(altitude.Float64, 0) {
		bounds.MaxAltitudeM = &altitude.Float64
	}
	if err == nil && zoom == 0 {
		var space SpaceTrackEvidence
		space, err = db.SpaceTrack(ctx, trackID)
		if space.Altitude > 0 && (bounds.MaxAltitudeM == nil || space.Altitude > *bounds.MaxAltitudeM) {
			bounds.MaxAltitudeM = &space.Altitude
		}
		if err == nil {
			var height float64
			height, err = db.trackViewAltitude(ctx, trackID)
			if height > 0 && (bounds.MaxAltitudeM == nil || height > *bounds.MaxAltitudeM) {
				bounds.MaxAltitudeM = &height
			}
		}
	}
	return bounds, err == nil, err
}

// =========================
// Marker range streaming API
// =========================

// StreamMarkersByTrackRange streams markers by track ID and ID range.
// An optional LIMIT keeps the dataset bounded when callers request a
// window; otherwise we stream the entire track.
func (db *Database) StreamMarkersByTrackRange(
	ctx context.Context,
	trackID string,
	fromID int64,
	toID int64,
	limit int,
	dbType string,
) (<-chan Marker, <-chan error) {
	out := make(chan Marker)
	errs := make(chan error, 1)

	go func() {
		defer close(out)
		defer close(errs)

		ctx, cancel := queueFriendlyContext(ctx, serializedWaitFloor)
		defer cancel()

		if toID <= 0 || toID < fromID {
			toID = math.MaxInt64
		}

		nextPlaceholder := newPlaceholderGenerator(dbType)
		trackPlaceholder := nextPlaceholder()
		fromPlaceholder := nextPlaceholder()
		toPlaceholder := nextPlaceholder()
		zoomTrackPlaceholder := nextPlaceholder()

		limitClause := ""
		args := []any{trackID, fromID, toID, trackID}
		if limit > 0 {
			limitClause = formatSQL(" LIMIT %s", nextPlaceholder())
			args = append(args, limit)
		}

		query := formatSQL(`SELECT id, doseRate, date, lon, lat, countRate, zoom, speed, trackID,
       altitude,
       COALESCE(detector, '') AS detector,
       COALESCE(radiation, '') AS radiation,
       temperature,
       humidity,
       COALESCE(original_metadata, '')
FROM markers
WHERE trackID = %s AND id >= %s AND id <= %s
AND zoom = (SELECT MIN(zoom) FROM markers WHERE trackID = %s)
ORDER BY id%s;`, trackPlaceholder, fromPlaceholder, toPlaceholder, zoomTrackPlaceholder, limitClause)

		var batch []Marker
		err := db.withSerializedConnectionFor(ctx, WorkloadWebRead, func(ctx context.Context, conn *sql.DB) error {
			rows, err := conn.QueryContext(ctx, query, args...)
			if err != nil {
				return fmt.Errorf("stream markers: %w", err)
			}
			defer rows.Close()

			for rows.Next() {
				var m Marker
				var altitude sql.NullFloat64
				var temperature sql.NullFloat64
				var humidity sql.NullFloat64
				var rawOriginal string
				if err := rows.Scan(&m.ID, &m.DoseRate, &m.Date, &m.Lon, &m.Lat, &m.CountRate, &m.Zoom, &m.Speed, &m.TrackID,
					&altitude, &m.Detector, &m.Radiation, &temperature, &humidity, &rawOriginal); err != nil {
					return fmt.Errorf("scan marker: %w", err)
				}
				if altitude.Valid {
					m.Altitude = altitude.Float64
					m.AltitudeValid = true
				}
				if temperature.Valid {
					m.Temperature = temperature.Float64
					m.TemperatureValid = true
				}
				if humidity.Valid {
					m.Humidity = humidity.Float64
					m.HumidityValid = true
				}
				if err := decodeOriginal(&m, rawOriginal, dbType); err != nil {
					return err
				}
				batch = append(batch, m)
			}

			if err := rows.Err(); err != nil {
				return fmt.Errorf("iterate markers: %w", err)
			}
			return nil
		})
		if err != nil {
			errs <- err
			return
		}

		for start := 0; start < len(batch); start += 100 {
			if err := db.HydrateEnvironment(ctx, batch[start:min(len(batch), start+100)]); err != nil {
				errs <- err
				return
			}
		}

		for _, m := range batch {
			select {
			case <-ctx.Done():
				errs <- ctx.Err()
				return
			case out <- m:
			}
		}

		errs <- nil
	}()

	return out, errs
}

// StreamRawMarkersByTrackID releases the database worker between pages so a
// background rebuild can prepare map layers without delaying viewport reads.
func (db *Database) StreamRawMarkersByTrackID(
	ctx context.Context,
	trackID string,
	dbType string,
) (<-chan Marker, <-chan error) {
	out := make(chan Marker)
	errs := make(chan error, 1)

	go func() {
		defer close(out)
		defer close(errs)

		ctx, cancel := queueFriendlyContext(ctx, serializedWaitFloor)
		defer cancel()

		const pageSize = 256
		const columns = `SELECT id, doseRate, date, lon, lat, countRate, zoom, speed, trackID,
       altitude,
       COALESCE(detector, '') AS detector,
       COALESCE(radiation, '') AS radiation,
       temperature,
       humidity,
       COALESCE(device_id, '') AS device_id,
       COALESCE(transport, '') AS transport,
       COALESCE(device_name, '') AS device_name,
       COALESCE(tube, '') AS tube,
       COALESCE(country, '') AS country,
       COALESCE(original_metadata, '')
FROM markers
WHERE trackID = %s AND zoom = 0`
		trackPlaceholder := placeholder(dbType, 1)
		afterDate := placeholder(dbType, 2)
		sameDate := placeholder(dbType, 3)
		afterID := placeholder(dbType, 4)
		query := formatSQL(columns+` AND date >= %s AND (date > %s OR id > %s) ORDER BY date, id LIMIT %s`, trackPlaceholder, afterDate, sameDate, afterID, placeholder(dbType, 5))
		firstPage := formatSQL(columns+` ORDER BY date, id LIMIT %s`, trackPlaceholder, placeholder(dbType, 2))

		readPage := func(statement string, args []any) ([]Marker, error) {
			batch := make([]Marker, 0, pageSize)
			err := db.withSerializedConnectionFor(ctx, WorkloadArchive, func(ctx context.Context, conn *sql.DB) error {
				rows, err := conn.QueryContext(ctx, statement, args...)
				if err != nil {
					return fmt.Errorf("stream raw markers: %w", err)
				}
				defer rows.Close()

				for rows.Next() {
					var m Marker
					var altitude sql.NullFloat64
					var temperature sql.NullFloat64
					var humidity sql.NullFloat64
					var rawOriginal string
					if err := rows.Scan(&m.ID, &m.DoseRate, &m.Date, &m.Lon, &m.Lat, &m.CountRate, &m.Zoom, &m.Speed, &m.TrackID,
						&altitude, &m.Detector, &m.Radiation, &temperature, &humidity,
						&m.DeviceID, &m.Transport, &m.DeviceName, &m.Tube, &m.Country, &rawOriginal); err != nil {
						return fmt.Errorf("scan raw marker: %w", err)
					}
					if altitude.Valid {
						m.Altitude = altitude.Float64
						m.AltitudeValid = true
					}
					if temperature.Valid {
						m.Temperature = temperature.Float64
						m.TemperatureValid = true
					}
					if humidity.Valid {
						m.Humidity = humidity.Float64
						m.HumidityValid = true
					}
					if err := decodeOriginal(&m, rawOriginal, dbType); err != nil {
						return err
					}
					batch = append(batch, m)
				}

				if err := rows.Err(); err != nil {
					return fmt.Errorf("iterate raw markers: %w", err)
				}
				return nil
			})
			if err != nil {
				return nil, err
			}
			return batch, nil
		}
		statement, args := firstPage, []any{trackID, pageSize}
		for {
			batch, err := readPage(statement, args)
			if err != nil {
				errs <- err
				return
			}
			for _, m := range batch {
				select {
				case <-ctx.Done():
					errs <- ctx.Err()
					return
				case out <- m:
				}
			}
			if len(batch) < pageSize {
				return
			}
			last := batch[len(batch)-1]
			statement, args = query, []any{trackID, last.Date, last.Date, last.ID, pageSize}
		}
	}()

	return out, errs
}

// DeleteTrackZoomAggregates removes derived map layers while preserving raw
// zoom=0 measurements for exports and future rebuilds.
func (db *Database) DeleteTrackZoomAggregates(ctx context.Context, trackID, dbType string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	nextPlaceholder := newPlaceholderGenerator(dbType)
	trackPlaceholder := nextPlaceholder()
	zoomPlaceholder := nextPlaceholder()
	query := formatSQL(`DELETE FROM markers WHERE trackID = %s AND zoom > %s`, trackPlaceholder, zoomPlaceholder)

	ctx, cancel := queueFriendlyContext(ctx, serializedWaitFloor)
	defer cancel()

	return db.withSerializedConnectionFor(ctx, WorkloadGeneral, func(ctx context.Context, conn *sql.DB) error {
		if err := db.execMarkerTrackRowsChange(ctx, conn, query, trackID, 0); err != nil {
			return fmt.Errorf("delete track zoom aggregates: %w", err)
		}
		return nil
	})
}

// EnsureTrackPresence keeps the lightweight tracks registry in sync with
// incoming marker inserts so pagination can avoid repeated DISTINCT scans.
// We deliberately use INSERT…WHERE NOT EXISTS instead of ON CONFLICT to stay
// portable across the supported engines while still preventing duplicate rows.
func (db *Database) EnsureTrackPresence(ctx context.Context, trackID, dbType string) error {
	trackID = strings.TrimSpace(trackID)
	if trackID == "" {
		return nil
	}

	nextPlaceholder := newPlaceholderGenerator(dbType)
	insertValue := nextPlaceholder()
	existsValue := nextPlaceholder()
	stmt := formatSQL(`INSERT INTO tracks (trackID)
SELECT %s
WHERE NOT EXISTS (SELECT 1 FROM tracks WHERE trackID = %s);`, insertValue, existsValue)

	ctx, cancel := queueFriendlyContext(ctx, serializedWaitFloor)
	defer cancel()

	return db.withSerializedConnectionFor(ctx, WorkloadUserUpload, func(ctx context.Context, conn *sql.DB) error {
		// We pass the track ID twice to satisfy both placeholders in the
		// portable NOT EXISTS insert statement.
		if _, err := conn.ExecContext(ctx, stmt, trackID, trackID); err != nil {
			return fmt.Errorf("ensure track presence: %w", err)
		}
		return nil
	})
}

// UpdateTrackDeviceName stamps a device label onto all markers in a track so
// the UI can show instrument names without extra joins.
func (db *Database) UpdateTrackDeviceName(ctx context.Context, trackID, deviceName, dbType string) error {
	if db == nil || db.DB == nil {
		return fmt.Errorf("database unavailable")
	}
	trackID = strings.TrimSpace(trackID)
	deviceName = strings.TrimSpace(deviceName)
	if trackID == "" || deviceName == "" {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	ph := placeholder(dbType, 1)
	ph2 := placeholder(dbType, 2)
	stmt := formatSQL(`UPDATE markers
SET device_name = %s
WHERE trackID = %s AND (device_name IS NULL OR device_name <> %s);`, ph, ph2, placeholder(dbType, 3))
	if err := db.execMarkerTrackRowsChange(ctx, db.DB, stmt, deviceName, trackID, deviceName); err != nil {
		return fmt.Errorf("update track device name: %w", err)
	}
	return nil
}

// ReplaceTrackDeviceName repairs a known legacy label across all zoom levels
// while preserving other device labels and invalidating affected map regions.
func (db *Database) ReplaceTrackDeviceName(ctx context.Context, track, previous, replacement string) error {
	next := newPlaceholderGenerator(db.Driver)
	query := formatSQL(`UPDATE markers SET device_name = %s WHERE trackID = %s
AND LOWER(TRIM(device_name)) = %s`, next(), next(), next())
	return db.withSerializedConnectionFor(ctx, WorkloadArchive, func(boundary context.Context, conn *sql.DB) error {
		return db.execMarkerTrackRowsChange(boundary, conn, query, replacement, track, strings.ToLower(strings.TrimSpace(previous)))
	})
}

// FillMissingTrackDeviceName updates only empty device_name values so existing labels remain unchanged.
func (db *Database) FillMissingTrackDeviceName(ctx context.Context, trackID, deviceName, dbType string) error {
	if db == nil || db.DB == nil {
		return fmt.Errorf("database unavailable")
	}
	trackID = strings.TrimSpace(trackID)
	deviceName = strings.TrimSpace(deviceName)
	if trackID == "" || deviceName == "" {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	ph := placeholder(dbType, 1)
	ph2 := placeholder(dbType, 2)
	stmt := formatSQL(`UPDATE markers
SET device_name = %s
WHERE trackID = %s AND (device_name IS NULL OR device_name = '');`, ph, ph2)
	if err := db.execMarkerTrackRowsChange(ctx, db.DB, stmt, deviceName, trackID); err != nil {
		return fmt.Errorf("fill track device name: %w", err)
	}
	return nil
}

// AnnotateTrackRadiationWindow writes qualitative isotope composition into the
// radiation field for markers captured in a time window.
func (db *Database) AnnotateTrackRadiationWindow(ctx context.Context, trackID string, fromUnix, toUnix int64, radiationText, dbType string) error {
	if db == nil || db.DB == nil {
		return fmt.Errorf("database unavailable")
	}
	trackID = strings.TrimSpace(trackID)
	radiationText = strings.TrimSpace(radiationText)
	if trackID == "" || radiationText == "" {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if fromUnix > toUnix {
		fromUnix, toUnix = toUnix, fromUnix
	}

	ph1 := placeholder(dbType, 1)
	ph2 := placeholder(dbType, 2)
	ph3 := placeholder(dbType, 3)
	ph4 := placeholder(dbType, 4)
	stmt := formatSQL(`UPDATE markers
SET radiation = %s
WHERE trackID = %s AND date >= %s AND date <= %s;`, ph1, ph2, ph3, ph4)

	ctx, cancel := queueFriendlyContext(ctx, serializedWaitFloor)
	defer cancel()

	return db.withSerializedConnectionFor(ctx, WorkloadUserUpload, func(runCtx context.Context, conn *sql.DB) error {
		if _, err := conn.ExecContext(runCtx, stmt, radiationText, trackID, fromUnix, toUnix); err != nil {
			return fmt.Errorf("annotate track radiation window: %w", err)
		}
		return nil
	})
}

// AnnotateAreaRadiationWindow writes qualitative isotope composition into
// markers inside a bounding box and time window.
func (db *Database) AnnotateAreaRadiationWindow(ctx context.Context, fromUnix, toUnix int64, minLat, minLon, maxLat, maxLon float64, radiationText, dbType string) error {
	if db == nil || db.DB == nil {
		return fmt.Errorf("database unavailable")
	}
	radiationText = strings.TrimSpace(radiationText)
	if radiationText == "" {
		return nil
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if fromUnix > toUnix {
		fromUnix, toUnix = toUnix, fromUnix
	}
	if minLat > maxLat {
		minLat, maxLat = maxLat, minLat
	}
	if minLon > maxLon {
		minLon, maxLon = maxLon, minLon
	}

	ph1 := placeholder(dbType, 1)
	ph2 := placeholder(dbType, 2)
	ph3 := placeholder(dbType, 3)
	ph4 := placeholder(dbType, 4)
	ph5 := placeholder(dbType, 5)
	ph6 := placeholder(dbType, 6)
	ph7 := placeholder(dbType, 7)
	stmt := formatSQL(`UPDATE markers
SET radiation = %s
WHERE date >= %s AND date <= %s
  AND lat >= %s AND lat <= %s
  AND lon >= %s AND lon <= %s;`, ph1, ph2, ph3, ph4, ph5, ph6, ph7)

	ctx, cancel := queueFriendlyContext(ctx, serializedWaitFloor)
	defer cancel()

	return db.withSerializedConnectionFor(ctx, WorkloadUserUpload, func(runCtx context.Context, conn *sql.DB) error {
		if _, err := conn.ExecContext(runCtx, stmt, radiationText, fromUnix, toUnix, minLat, maxLat, minLon, maxLon); err != nil {
			return fmt.Errorf("annotate area radiation window: %w", err)
		}
		return nil
	})
}

// TrackHasDeviceName checks whether any marker in the track already carries a device label.
// We use it to avoid downloading full track payloads when only the device name is missing.
func (db *Database) TrackHasDeviceName(ctx context.Context, trackID, dbType string) (bool, error) {
	if db == nil || db.DB == nil {
		return false, fmt.Errorf("database unavailable")
	}
	trackID = strings.TrimSpace(trackID)
	if trackID == "" {
		return false, nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	ph := placeholder(dbType, 1)
	query := formatSQL(`SELECT 1 FROM markers WHERE trackID = %s AND device_name IS NOT NULL AND device_name <> '' LIMIT 1;`, ph)
	var one int
	ctx, cancel := queueFriendlyContext(ctx, serializedWaitFloor)
	defer cancel()

	err := db.withSerializedConnectionFor(ctx, WorkloadWebRead, func(runCtx context.Context, conn *sql.DB) error {
		if err := conn.QueryRowContext(runCtx, query, trackID).Scan(&one); err != nil {
			if err == sql.ErrNoRows {
				return nil
			}
			return fmt.Errorf("track device name check: %w", err)
		}
		return nil
	})
	if err != nil {
		return false, err
	}
	return one == 1, nil
}

// GetTrackDeviceName returns the first non-empty device name for a track so
// exports can attach a track-level instrument label.
func (db *Database) GetTrackDeviceName(ctx context.Context, trackID, dbType string) (string, error) {
	if db == nil || db.DB == nil {
		return "", fmt.Errorf("database unavailable")
	}
	trackID = strings.TrimSpace(trackID)
	if trackID == "" {
		return "", nil
	}
	if ctx == nil {
		ctx = context.Background()
	}

	ph := placeholder(dbType, 1)
	query := formatSQL(`SELECT device_name FROM markers WHERE trackID = %s AND device_name IS NOT NULL AND device_name <> '' LIMIT 1;`, ph)
	var name sql.NullString
	ctx, cancel := queueFriendlyContext(ctx, serializedWaitFloor)
	defer cancel()

	err := db.withSerializedConnectionFor(ctx, WorkloadWebRead, func(runCtx context.Context, conn *sql.DB) error {
		if err := conn.QueryRowContext(runCtx, query, trackID).Scan(&name); err != nil {
			if err == sql.ErrNoRows {
				return nil
			}
			return fmt.Errorf("track device name: %w", err)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	if !name.Valid {
		return "", nil
	}
	return strings.TrimSpace(name.String), nil
}

// ---- Track registry maintenance --------------------------------------------
// We keep the legacy backfill path here so operators can see why the work runs
// and so the logic stays close to the tracks registry usage.

const maintenanceTaskTrackBackfill = "tracks_backfill"

// backfillTracksTable refreshes the tracks registry from existing markers so
// older databases inherit the faster pagination path without manual scripts.
// The operation is idempotent thanks to the NOT EXISTS guard above the SELECT
// DISTINCT stage, keeping the work minimal for already-synced datasets.
func (db *Database) backfillTracksTable(ctx context.Context, dbType string, logf func(string, ...any)) error {
	if logf == nil {
		logf = func(string, ...any) {}
	}
	if ctx == nil {
		ctx = context.Background()
	}

	if status, ok, err := db.getMaintenanceState(ctx, dbType, maintenanceTaskTrackBackfill); err != nil {
		logf("⚠️  track registry backfill state read failed: %v", err)
	} else if ok {
		logf("⏭️  track registry backfill already %s; skipping.", status)
		return nil
	}

	needed, reason, err := db.trackBackfillNeeded(ctx, dbType)
	if err != nil {
		return err
	}
	if !needed {
		logf("⏭️  track registry backfill skipped: %s.", reason)
		status := "skipped"
		if reason == "tracks registry already populated" {
			status = "done"
		}
		if err := db.setMaintenanceState(ctx, dbType, maintenanceTaskTrackBackfill, status, reason); err != nil {
			logf("⚠️  track registry backfill state update failed: %v", err)
		}
		return nil
	}

	logf("🧭 track registry backfill starting: syncing legacy markers into tracks for faster pagination.")
	stmt := `INSERT INTO tracks (trackID)
SELECT DISTINCT m.trackID
FROM markers m
WHERE m.trackID IS NOT NULL AND m.trackID <> ''
  AND NOT EXISTS (SELECT 1 FROM tracks t WHERE t.trackID = m.trackID);`

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	ctx, queueCancel := queueFriendlyContext(ctx, serializedWaitFloor)
	defer queueCancel()

	err = db.withSerializedConnectionFor(ctx, WorkloadGeneral, func(ctx context.Context, conn *sql.DB) error {
		if _, err := conn.ExecContext(ctx, stmt); err != nil {
			return fmt.Errorf("backfill tracks: %w", err)
		}
		return nil
	})
	if err != nil {
		if err := db.setMaintenanceState(ctx, dbType, maintenanceTaskTrackBackfill, "failed", err.Error()); err != nil {
			logf("⚠️  track registry backfill state update failed: %v", err)
		}
		return err
	}

	logf("✅ track registry backfill complete.")
	if err := db.setMaintenanceState(ctx, dbType, maintenanceTaskTrackBackfill, "done", "tracks registry synced"); err != nil {
		logf("⚠️  track registry backfill state update failed: %v", err)
	}
	return nil
}

// trackBackfillNeeded decides whether legacy markers still need to be copied
// into the tracks registry. Returning a reason helps log why we skipped work.
func (db *Database) trackBackfillNeeded(ctx context.Context, dbType string) (bool, string, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	ctx, cancel := queueFriendlyContext(ctx, serializedWaitFloor)
	defer cancel()

	var (
		needs  bool
		reason string
	)

	err := db.withSerializedConnectionFor(ctx, WorkloadGeneral, func(ctx context.Context, conn *sql.DB) error {
		var trackID string
		if err := conn.QueryRowContext(ctx, `SELECT trackID FROM tracks LIMIT 1`).Scan(&trackID); err == nil {
			reason = "tracks registry already populated"
			return nil
		} else if err != sql.ErrNoRows {
			return fmt.Errorf("check tracks registry: %w", err)
		}

		if err := conn.QueryRowContext(ctx, `SELECT trackID FROM markers WHERE trackID IS NOT NULL AND trackID <> '' LIMIT 1`).Scan(&trackID); err == nil {
			needs = true
			reason = "tracks registry empty"
			return nil
		} else if err != sql.ErrNoRows {
			return fmt.Errorf("check markers for backfill: %w", err)
		}
		reason = "no marker tracks to backfill"
		return nil
	})
	if err != nil {
		return false, "", err
	}
	if needs {
		return true, reason, nil
	}
	if reason == "" {
		reason = "tracks registry already populated"
	}
	return false, reason, nil
}

// CountTrackIDsUpTo returns how many distinct track IDs are lexicographically
// less than or equal to the provided ID. We use it to translate string track
// IDs into stable numeric indices for the API, skipping realtime-only entries
// so indices align with paged track summaries.
func (db *Database) CountTrackIDsUpTo(ctx context.Context, trackID, dbType string) (int64, error) {
	if strings.TrimSpace(trackID) == "" {
		return 0, nil
	}

	nextPlaceholder := newPlaceholderGenerator(dbType)
	where := formatSQL("trackID <= %s AND trackID IS NOT NULL AND trackID <> '' AND trackID NOT LIKE 'live:%%'", nextPlaceholder())
	query := formatSQL(`SELECT COUNT(*) FROM tracks WHERE %s;`, where)

	ctx, cancel := queueFriendlyContext(ctx, serializedWaitFloor)
	defer cancel()

	var count sql.NullInt64
	err := db.withSerializedConnectionFor(ctx, WorkloadWebRead, func(ctx context.Context, conn *sql.DB) error {
		row := conn.QueryRowContext(ctx, query, trackID)
		if err := row.Scan(&count); err != nil {
			return fmt.Errorf("count track ids up to: %w", err)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	if !count.Valid {
		return 0, nil
	}
	return count.Int64, nil
}

// GetTrackIDByIndex resolves a 1-based numeric index to the actual track ID.
// Returning an empty string keeps HTTP handlers free to decide how to map it
// to status codes, while filtering realtime-only IDs to keep indexes aligned.
func (db *Database) GetTrackIDByIndex(ctx context.Context, index int64, dbType string) (string, error) {
	if index <= 0 {
		return "", fmt.Errorf("index must be positive")
	}

	nextPlaceholder := newPlaceholderGenerator(dbType)
	offsetPlaceholder := nextPlaceholder()
	query := formatSQL(`SELECT trackID FROM tracks
WHERE trackID IS NOT NULL
  AND trackID <> ''
  AND trackID NOT LIKE 'live:%%'
ORDER BY trackID
LIMIT 1 OFFSET %s;`, offsetPlaceholder)

	ctx, cancel := queueFriendlyContext(ctx, serializedWaitFloor)
	defer cancel()

	var trackID string
	err := db.withSerializedConnectionFor(ctx, WorkloadWebRead, func(ctx context.Context, conn *sql.DB) error {
		row := conn.QueryRowContext(ctx, query, index-1)
		if err := row.Scan(&trackID); err != nil {
			if err == sql.ErrNoRows {
				return nil
			}
			return fmt.Errorf("track id by index: %w", err)
		}
		return nil
	})
	if err != nil {
		return "", err
	}
	return trackID, nil
}

// CountTracksInRange reports how many distinct tracks contain markers inside
// the provided date window. Handlers expose the number so API users know how
// many pages exist for the requested period, excluding realtime-only IDs so
// the totals match the paged summary streams.
func (db *Database) CountTracksInRange(ctx context.Context, from, to int64, dbType string) (int64, error) {
	nextPlaceholder := newPlaceholderGenerator(dbType)
	condFrom := formatSQL("date >= %s", nextPlaceholder())
	condTo := formatSQL("date < %s", nextPlaceholder())
	query := formatSQL(`SELECT COUNT(*) FROM (
  SELECT DISTINCT trackID
  FROM markers
  WHERE %s AND %s
    AND trackID IS NOT NULL
    AND trackID <> ''
    AND trackID NOT LIKE 'live:%%'
) AS sub;`, condFrom, condTo)

	ctx, cancel := queueFriendlyContext(ctx, serializedWaitFloor)
	defer cancel()

	var count sql.NullInt64
	err := db.withSerializedConnectionFor(ctx, WorkloadWebRead, func(ctx context.Context, conn *sql.DB) error {
		row := conn.QueryRowContext(ctx, query, from, to)
		if err := row.Scan(&count); err != nil {
			return fmt.Errorf("count tracks in range: %w", err)
		}
		return nil
	})
	if err != nil {
		return 0, err
	}
	if !count.Valid {
		return 0, nil
	}
	return count.Int64, nil
}

// newPlaceholderGenerator returns a closure that produces the correct
// placeholder syntax for the configured driver. Using a generator keeps the
// SQL assembly readable even as the number of filters grows.
func newPlaceholderGenerator(dbType string) func() string {
	if strings.ToLower(dbType) == "pgx" {
		counter := 0
		return func() string {
			counter++
			return fmt.Sprintf("$%d", counter)
		}
	}
	return func() string { return "?" }
}
