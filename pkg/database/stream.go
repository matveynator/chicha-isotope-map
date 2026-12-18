package database

import (
	"context"
	"database/sql"
	"fmt"
	"math"
	"strings"
)

// appendSpeedRangeClause adds a speed filter while keeping SQL portable.
// We merge continuous ranges to give query planners a single BETWEEN when possible.
func appendSpeedRangeClause(sb *strings.Builder, args *[]interface{}, speedRanges []SpeedRange, dbType string) {
	if len(speedRanges) == 0 {
		return
	}
	if ok, lo, hi := mergeContinuousRanges(speedRanges); ok {
		sb.WriteString(" AND speed BETWEEN " + placeholder(dbType, len(*args)+1) + " AND " + placeholder(dbType, len(*args)+2))
		*args = append(*args, lo, hi)
		return
	}
	sb.WriteString(" AND (")
	for i, r := range speedRanges {
		if i > 0 {
			sb.WriteString(" OR ")
		}
		sb.WriteString("speed BETWEEN " + placeholder(dbType, len(*args)+1) + " AND " + placeholder(dbType, len(*args)+2))
		*args = append(*args, r.Min, r.Max)
	}
	sb.WriteString(")")
}

type AircraftSelection uint8

const (
	AircraftUnfiltered AircraftSelection = iota
	AircraftInclude
	AircraftExclude
	AircraftOrbit
	AircraftFlight
	AircraftFlightAndOrbit
)

// A west boundary beyond the east boundary spans the antimeridian.
func markerLongitudePredicate(west, east string, wraps bool) string {
	if wraps {
		return "(lon >= " + west + " OR lon <= " + east + ")"
	}
	return "lon BETWEEN " + west + " AND " + east
}

// A world-scale viewport benefits from building the classification sets once.
// Local views use primary-key lookups rather than scanning all known tracks.
func wideMarkerViewport(minLat, minLon, maxLat, maxLon float64) bool {
	longitudeSpan := maxLon - minLon
	if longitudeSpan < 0 {
		longitudeSpan += 360
	}
	return (maxLat-minLat)*longitudeSpan >= 15000
}

// Aircraft membership is projected by the enrichment worker so map reads never
// have to scan raw measurements or request terrain.
func appendMarkerSpeedFilter(sb *strings.Builder, args *[]interface{}, ranges []SpeedRange, dbType string, aircraft []AircraftSelection, wide bool) {
	if len(aircraft) == 0 || aircraft[0] == AircraftUnfiltered {
		appendSpeedRangeClause(sb, args, ranges, dbType)
		return
	}
	switch aircraft[0] {
	case AircraftFlight:
		sb.WriteString(" AND (transport IS NULL OR transport<>'orbit') AND NOT (" + spaceTrackPredicate(dbType, wide) + ")")
		appendMarkerSpeedFilter(sb, args, ranges, dbType, []AircraftSelection{AircraftInclude}, wide)
		return
	case AircraftOrbit, AircraftFlightAndOrbit:
		sb.WriteString(" AND ((")
		if wide {
			// A world viewport can start from the published orbital track IDs.
			sb.WriteString("trackID IN (SELECT record_key FROM environment_records WHERE kind='orbit-revision-v1' AND record_key<>'')")
		} else {
			sb.WriteString("transport='orbit'")
		}
		sb.WriteString(" OR " + spaceTrackPredicate(dbType, wide) + ")")
		if aircraft[0] == AircraftFlightAndOrbit || len(ranges) > 0 {
			sb.WriteString(" OR (1=1")
			selection := AircraftExclude
			if aircraft[0] == AircraftFlightAndOrbit {
				selection = AircraftFlight
			}
			appendMarkerSpeedFilter(sb, args, ranges, dbType, []AircraftSelection{selection}, wide)
			sb.WriteString(")")
		}
		sb.WriteString(")")
		return
	case AircraftExclude:
		sb.WriteString(" AND NOT (" + spaceTrackPredicate(dbType, true) + ")")
	}
	qualified := "SELECT record_key FROM environment_records WHERE kind IN ('plane-agl','plane-confirmed') AND payload='true'"
	ground := "SELECT record_key FROM environment_records WHERE kind='plane-agl' AND payload='false'"
	if dbType == "clickhouse" {
		qualified = "SELECT record_key FROM environment_records WHERE kind IN ('plane-agl','plane-confirmed') GROUP BY kind,record_key HAVING argMax(payload,version)='true'"
		ground = "SELECT record_key FROM environment_records WHERE kind='plane-agl' GROUP BY record_key HAVING argMax(payload,version)='false'"
	}
	if dbType == "sqlite" || dbType == "pgx" {
		qualified = "SELECT record_key FROM environment_records WHERE kind='plane-agl' AND payload='true' UNION ALL SELECT record_key FROM environment_records WHERE kind='plane-confirmed' AND payload='true'"
	}
	airborne := "trackID IN (" + qualified + ")"
	reviewedGround := "trackID IN (" + ground + ")"
	if !wide && (dbType == "sqlite" || dbType == "pgx") {
		// The composite primary key resolves membership for visible markers
		// without materializing the entire global track classification.
		airborne = "(EXISTS (SELECT 1 FROM environment_records WHERE kind='plane-agl' AND record_key=markers.trackID AND payload='true') OR EXISTS (SELECT 1 FROM environment_records WHERE kind='plane-confirmed' AND record_key=markers.trackID AND payload='true'))"
		reviewedGround = "EXISTS (SELECT 1 FROM environment_records WHERE kind='plane-agl' AND record_key=markers.trackID AND payload='false')"
	}
	// Once a track has been reviewed using elevation, speed alone cannot turn
	// a ground track into an aircraft. Keep the legacy speed fallback only
	// for tracks without a usable height.
	var groundRanges, planeRanges []SpeedRange
	for _, speedRange := range ranges {
		if aircraft[0] == AircraftInclude && speedRange.Min >= 70 {
			planeRanges = append(planeRanges, speedRange)
		} else {
			groundRanges = append(groundRanges, speedRange)
		}
	}
	sb.WriteString(" AND (")
	if aircraft[0] == AircraftInclude {
		sb.WriteString(airborne)
		if len(planeRanges) > 0 {
			sb.WriteString(" OR (NOT (" + reviewedGround + ")")
			appendSpeedRangeClause(sb, args, planeRanges, dbType)
			sb.WriteString(")")
		}
	}
	if len(groundRanges) > 0 {
		if aircraft[0] == AircraftInclude {
			sb.WriteString(" OR ")
		}
		sb.WriteString("(NOT (" + airborne + ") AND ((1=1")
		appendSpeedRangeClause(sb, args, groundRanges, dbType)
		// The car filter also contains reviewed ground tracks above the
		// historical speed-only aircraft threshold.
		sb.WriteString(")")
		for _, speedRange := range groundRanges {
			if speedRange.Max == 70 {
				sb.WriteString(" OR (speed >= 70 AND (" + reviewedGround + "))")
				break
			}
		}
		sb.WriteString("))")
	} else if aircraft[0] == AircraftExclude {
		sb.WriteString("NOT (" + airborne + ")")
	}
	sb.WriteString(")")
}

// Playback resolves the track's classification once before reading its pages.
// This keeps repeated page queries independent of the global classification table.
func appendPlaybackTrackSpeedFilter(sb *strings.Builder, args *[]interface{}, ranges []SpeedRange, dbType string, aircraft []AircraftSelection, status AircraftStatus) {
	if len(aircraft) == 0 || aircraft[0] == AircraftUnfiltered {
		appendSpeedRangeClause(sb, args, ranges, dbType)
		return
	}
	if aircraft[0] == AircraftOrbit || aircraft[0] == AircraftFlight || aircraft[0] == AircraftFlightAndOrbit {
		appendMarkerSpeedFilter(sb, args, ranges, dbType, aircraft, false)
		return
	}
	if status == AircraftConfirmed {
		if aircraft[0] != AircraftInclude {
			sb.WriteString(" AND 1=0")
		}
		return
	}
	if status == AircraftUnknown {
		appendSpeedRangeClause(sb, args, ranges, dbType)
		return
	}
	groundRanges := make([]SpeedRange, 0, len(ranges))
	for _, speedRange := range ranges {
		if aircraft[0] == AircraftInclude && speedRange.Min >= 70 {
			continue
		}
		if speedRange.Max == 70 {
			speedRange.Max = math.MaxFloat64
		}
		groundRanges = append(groundRanges, speedRange)
	}
	if len(groundRanges) == 0 && aircraft[0] == AircraftInclude {
		sb.WriteString(" AND 1=0")
		return
	}
	appendSpeedRangeClause(sb, args, groundRanges, dbType)
}

// StreamMarkersByZoomAndBounds streams markers row by row through a channel.
// It avoids loading large result sets into memory and stops when the context is done.
func (db *Database) StreamMarkersByZoomAndBounds(ctx context.Context, zoom int, minLat, minLon, maxLat, maxLon float64, dbType string) (<-chan Marker, <-chan error) {
	out := make(chan Marker)
	errCh := make(chan error, 1)

	go func() {
		defer close(out)
		defer close(errCh)

		var query string
		// Order by ascending timestamp so map streams paint from oldest to newest.
		switch dbType {
		case "pgx":
			query = `
                SELECT id, doseRate, date, lon, lat, countRate, zoom, speed, trackID,
                       COALESCE(device_name, '') AS device_name
                FROM markers
                WHERE zoom = $1 AND lat BETWEEN $2 AND $3 AND lon BETWEEN $4 AND $5
                ORDER BY date ASC;
            `
		default:
			query = `
                SELECT id, doseRate, date, lon, lat, countRate, zoom, speed, trackID,
                       COALESCE(device_name, '') AS device_name
                FROM markers
                WHERE zoom = ? AND lat BETWEEN ? AND ? AND lon BETWEEN ? AND ?
                ORDER BY date ASC;
            `
		}

		rows, err := db.DB.QueryContext(ctx, query, zoom, minLat, maxLat, minLon, maxLon)
		if err != nil {
			errCh <- fmt.Errorf("query markers: %w", err)
			return
		}
		defer rows.Close()

		for rows.Next() {
			var (
				m         Marker
				deviceRaw sql.NullString
			)
			if err := rows.Scan(&m.ID, &m.DoseRate, &m.Date, &m.Lon, &m.Lat, &m.CountRate, &m.Zoom, &m.Speed, &m.TrackID, &deviceRaw); err != nil {
				errCh <- fmt.Errorf("scan marker: %w", err)
				return
			}
			if deviceRaw.Valid {
				m.DeviceName = deviceRaw.String
			}
			select {
			case out <- m:
			case <-ctx.Done():
				errCh <- ctx.Err()
				return
			}
		}

		if err := rows.Err(); err != nil {
			errCh <- fmt.Errorf("iterate markers: %w", err)
		}
	}()

	return out, errCh
}

// StreamMarkersByZoomBoundsSpeed streams markers for the current viewport and speed filters.
// It mirrors GetMarkersByZoomBoundsSpeed but keeps memory usage low for large tiles.
func (db *Database) StreamMarkersByZoomBoundsSpeed(ctx context.Context, zoom int, minLat, minLon, maxLat, maxLon float64, speedRanges []SpeedRange, dbType string, aircraft ...AircraftSelection) (<-chan Marker, <-chan error) {
	out := make(chan Marker)
	errCh := make(chan error, 1)

	go func() {
		defer close(out)
		defer close(errCh)

		var (
			sb   strings.Builder
			args []interface{}
		)

		sb.WriteString("zoom = " + placeholder(dbType, len(args)+1))
		args = append(args, zoom)
		sb.WriteString(" AND lat BETWEEN " + placeholder(dbType, len(args)+1) + " AND " + placeholder(dbType, len(args)+2))
		args = append(args, minLat, maxLat)
		sb.WriteString(" AND lon BETWEEN " + placeholder(dbType, len(args)+1) + " AND " + placeholder(dbType, len(args)+2))
		args = append(args, minLon, maxLon)
		appendMarkerSpeedFilter(&sb, &args, speedRanges, dbType, aircraft, wideMarkerViewport(minLat, minLon, maxLat, maxLon))

		query := formatSQL(`
                SELECT id, doseRate, date, lon, lat, countRate, zoom, speed, trackID,
                       COALESCE(device_name, '') AS device_name
                FROM markers
                WHERE %s
                ORDER BY date ASC;
            `, sb.String())

		rows, err := db.DB.QueryContext(ctx, query, args...)
		if err != nil {
			errCh <- fmt.Errorf("query markers: %w", err)
			return
		}
		defer rows.Close()

		for rows.Next() {
			var (
				m         Marker
				deviceRaw sql.NullString
			)
			if err := rows.Scan(&m.ID, &m.DoseRate, &m.Date, &m.Lon, &m.Lat, &m.CountRate, &m.Zoom, &m.Speed, &m.TrackID, &deviceRaw); err != nil {
				errCh <- fmt.Errorf("scan marker: %w", err)
				return
			}
			if deviceRaw.Valid {
				m.DeviceName = deviceRaw.String
			}
			select {
			case out <- m:
			case <-ctx.Done():
				errCh <- ctx.Err()
				return
			}
		}

		if err := rows.Err(); err != nil {
			errCh <- fmt.Errorf("iterate markers: %w", err)
		}
	}()

	return out, errCh
}

// StreamMarkersByTrackIDZoomAndBounds streams markers of one track within bounds.
// This keeps memory usage low while focusing on a single track only.
func (db *Database) StreamMarkersByTrackIDZoomAndBounds(ctx context.Context, trackID string, zoom int, minLat, minLon, maxLat, maxLon float64, dbType string) (<-chan Marker, <-chan error) {
	out := make(chan Marker)
	errCh := make(chan error, 1)

	go func() {
		defer close(out)
		defer close(errCh)

		var query string
		// Order by ascending timestamp so track-focused streaming paints from oldest to newest.
		switch dbType {
		case "pgx":
			query = `
                SELECT id, doseRate, date, lon, lat, countRate, zoom, speed, trackID,
                       COALESCE(device_name, '') AS device_name
                FROM markers
                WHERE trackID = $1 AND zoom = $2 AND lat BETWEEN $3 AND $4 AND lon BETWEEN $5 AND $6
                ORDER BY date ASC;
            `
		default:
			query = `
                SELECT id, doseRate, date, lon, lat, countRate, zoom, speed, trackID,
                       COALESCE(device_name, '') AS device_name
                FROM markers
                WHERE trackID = ? AND zoom = ? AND lat BETWEEN ? AND ? AND lon BETWEEN ? AND ?
                ORDER BY date ASC;
            `
		}

		rows, err := db.DB.QueryContext(ctx, query, trackID, zoom, minLat, maxLat, minLon, maxLon)
		if err != nil {
			errCh <- fmt.Errorf("query markers: %w", err)
			return
		}
		defer rows.Close()

		for rows.Next() {
			var (
				m         Marker
				deviceRaw sql.NullString
			)
			if err := rows.Scan(&m.ID, &m.DoseRate, &m.Date, &m.Lon, &m.Lat, &m.CountRate, &m.Zoom, &m.Speed, &m.TrackID, &deviceRaw); err != nil {
				errCh <- fmt.Errorf("scan marker: %w", err)
				return
			}
			if deviceRaw.Valid {
				m.DeviceName = deviceRaw.String
			}
			select {
			case out <- m:
			case <-ctx.Done():
				errCh <- ctx.Err()
				return
			}
		}

		if err := rows.Err(); err != nil {
			errCh <- fmt.Errorf("iterate markers: %w", err)
		}
	}()

	return out, errCh
}

// StreamMarkersByTrackIDZoomBoundsSpeed streams markers for a single track with speed filters.
// Keeping the speed filter in SQL avoids client-side work on large tracks.
func (db *Database) StreamMarkersByTrackIDZoomBoundsSpeed(ctx context.Context, trackID string, zoom int, minLat, minLon, maxLat, maxLon float64, speedRanges []SpeedRange, dbType string, aircraft ...AircraftSelection) (<-chan Marker, <-chan error) {
	out := make(chan Marker)
	errCh := make(chan error, 1)

	go func() {
		defer close(out)
		defer close(errCh)

		var (
			sb   strings.Builder
			args []interface{}
		)

		sb.WriteString("trackID = " + placeholder(dbType, len(args)+1))
		args = append(args, trackID)
		sb.WriteString(" AND zoom = " + placeholder(dbType, len(args)+1))
		args = append(args, zoom)
		sb.WriteString(" AND lat BETWEEN " + placeholder(dbType, len(args)+1) + " AND " + placeholder(dbType, len(args)+2))
		args = append(args, minLat, maxLat)
		sb.WriteString(" AND lon BETWEEN " + placeholder(dbType, len(args)+1) + " AND " + placeholder(dbType, len(args)+2))
		args = append(args, minLon, maxLon)
		appendMarkerSpeedFilter(&sb, &args, speedRanges, dbType, aircraft, false)

		query := formatSQL(`
                SELECT id, doseRate, date, lon, lat, countRate, zoom, speed, trackID,
                       COALESCE(device_name, '') AS device_name
                FROM markers
                WHERE %s
                ORDER BY date ASC;
            `, sb.String())

		rows, err := db.DB.QueryContext(ctx, query, args...)
		if err != nil {
			errCh <- fmt.Errorf("query markers: %w", err)
			return
		}
		defer rows.Close()

		for rows.Next() {
			var (
				m         Marker
				deviceRaw sql.NullString
			)
			if err := rows.Scan(&m.ID, &m.DoseRate, &m.Date, &m.Lon, &m.Lat, &m.CountRate, &m.Zoom, &m.Speed, &m.TrackID, &deviceRaw); err != nil {
				errCh <- fmt.Errorf("scan marker: %w", err)
				return
			}
			if deviceRaw.Valid {
				m.DeviceName = deviceRaw.String
			}
			select {
			case out <- m:
			case <-ctx.Done():
				errCh <- ctx.Err()
				return
			}
		}

		if err := rows.Err(); err != nil {
			errCh <- fmt.Errorf("iterate markers: %w", err)
		}
	}()

	return out, errCh
}
