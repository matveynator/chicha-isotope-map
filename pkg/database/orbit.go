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

const orbitRevisionKind = "orbit-revision-v1"
const orbitCalculationKind = "orbit-calculation"
const orbitCalculationVersion = "coordinates-first-v3"
const orbitReferenceKind = "orbit-track-reference"
const spaceTrackKind = "space-altitude-v1"

const MaxAircraftSpeed = 1000 // Metres per second.

func AboveAircraftSpeed(speed float64) bool {
	return speed > MaxAircraftSpeed && !math.IsInf(speed, 0)
}

type SpaceTrackEvidence struct {
	Altitude float64 `json:"altitude,omitempty"`
	Speed    float64 `json:"speed,omitempty"`
}

func (evidence SpaceTrackEvidence) Qualifies() bool {
	return evidence.Altitude > 0 || AboveAircraftSpeed(evidence.Speed)
}

func (db *Database) SpaceTrack(ctx context.Context, track string) (SpaceTrackEvidence, error) {
	tracks, err := db.spaceTracks(ctx, []string{track})
	return tracks[track], err
}

func (db *Database) spaceTracks(ctx context.Context, tracks []string) (map[string]SpaceTrackEvidence, error) {
	records, err := db.EnvironmentRecords(ctx, spaceTrackKind, tracks, WorkloadWebRead)
	if err != nil {
		return nil, err
	}
	evidenceByTrack := make(map[string]SpaceTrackEvidence, len(records))
	for track, payload := range records {
		var evidence SpaceTrackEvidence
		var target any = &evidence
		// Earlier records stored the maximum altitude as a number.
		if len(payload) > 0 && payload[0] != '{' {
			target = &evidence.Altitude
		}
		if err := json.Unmarshal(payload, target); err != nil {
			return nil, err
		}
		evidenceByTrack[track] = evidence
	}
	return evidenceByTrack, nil
}

func (db *Database) SaveSpaceTrack(ctx context.Context, track string, evidence SpaceTrackEvidence) error {
	previous, err := db.SpaceTrack(ctx, track)
	if err != nil || previous == evidence {
		return err
	}
	var payload any
	if evidence.Qualifies() {
		payload = evidence
	}
	return db.saveEnvironmentGroups(ctx,
		environmentRecordGroup{spaceTrackKind, []EnvironmentRecord{{Key: track, Payload: payload}}},
		environmentRecordGroup{orbitRevisionKind, []EnvironmentRecord{{Key: "", Payload: time.Now().UnixNano()}}})
}

func spaceTrackPredicate(driver string, wide bool) string {
	if driver == "clickhouse" {
		return "trackID IN (SELECT record_key FROM environment_records WHERE kind='" + spaceTrackKind +
			"' GROUP BY record_key HAVING argMax(payload,version)<>'null')"
	}
	const condition = "kind='" + spaceTrackKind + "' AND payload<>'null'"
	if !wide && (driver == "sqlite" || driver == "pgx") {
		return "EXISTS (SELECT 1 FROM environment_records WHERE " + condition + " AND record_key=markers.trackID)"
	}
	return "trackID IN (SELECT record_key FROM environment_records WHERE " + condition + ")"
}

func orbitProjection(track, publicID string) []environmentRecordGroup {
	revision := time.Now().UnixNano()
	groups := []environmentRecordGroup{
		{"plane-confirmed", []EnvironmentRecord{{Key: track, Payload: true}}},
		{orbitRevisionKind, []EnvironmentRecord{{Key: track, Payload: revision}, {Key: "", Payload: revision}}},
		{orbitCalculationKind, []EnvironmentRecord{{Key: track, Payload: orbitCalculationVersion}}},
	}
	if publicID != "" && publicID != track {
		reference := OrbitTrackReference{StorageID: track, PublicID: publicID}
		groups = append(groups, environmentRecordGroup{orbitReferenceKind, []EnvironmentRecord{
			{Key: track, Payload: reference}, {Key: publicID, Payload: reference},
		}})
	}
	return groups
}

type OrbitTrackReference struct {
	StorageID string
	PublicID  string
}

// ResolveOrbitTrack gives repaired tracks a public hash while retaining their stored IDs.
func (db *Database) ResolveOrbitTrack(ctx context.Context, id string) (OrbitTrackReference, error) {
	reference := OrbitTrackReference{StorageID: id, PublicID: id}
	records, err := db.EnvironmentRecords(ctx, orbitReferenceKind, []string{id}, WorkloadWebRead)
	if err != nil || len(records[id]) == 0 {
		return reference, err
	}
	err = json.Unmarshal(records[id], &reference)
	return reference, err
}

// ResolveTrackReference follows a consolidated track ID as well as an orbital public ID.
func (db *Database) ResolveTrackReference(ctx context.Context, id string) (OrbitTrackReference, error) {
	seen := make(map[string]bool)
	for !seen[id] {
		seen[id] = true
		reference := OrbitTrackReference{StorageID: id, PublicID: id}
		var selected, selectedKind string
		err := db.readEnvironmentRecords(ctx, []string{trackAliasKind, orbitReferenceKind}, []string{id}, WorkloadWebRead, func(kind, _, payload string) {
			if selected == "" || kind == trackAliasKind {
				selected, selectedKind = payload, kind
			}
		})
		if err != nil || selected == "" {
			return reference, err
		}
		if err := json.Unmarshal([]byte(selected), &reference); err != nil {
			return reference, err
		}
		if selectedKind != trackAliasKind {
			return reference, nil
		}
		id = reference.StorageID
	}
	return OrbitTrackReference{}, fmt.Errorf("track alias cycle at %s", id)
}

func (db *Database) PublishOrbit(ctx context.Context, track string) error {
	return db.saveEnvironmentGroups(ctx, orbitProjection(track, "")...)
}

// OrbitRevision versions both per-track exports and historical viewport caches.
func (db *Database) OrbitRevision(ctx context.Context, track string) (string, error) {
	records, err := db.EnvironmentRecords(ctx, orbitRevisionKind, []string{track}, WorkloadWebRead)
	return string(records[track]), err
}

func (db *Database) OrbitCalculationCurrent(ctx context.Context, track string) (bool, error) {
	records, err := db.EnvironmentRecords(ctx, orbitCalculationKind, []string{track}, WorkloadArchive)
	var version string
	if err != nil || len(records[track]) == 0 {
		return false, err
	}
	err = json.Unmarshal(records[track], &version)
	return version == orbitCalculationVersion, err
}

func (db *Database) OrbitCandidates(ctx context.Context, after string) ([]string, error) {
	next := newPlaceholderGenerator(db.Driver)
	query := formatSQL(`SELECT DISTINCT track_name FROM (
		SELECT trackID AS track_name FROM tracks WHERE trackID > %s AND trackID LIKE %s
		UNION ALL
		SELECT record_key AS track_name FROM environment_records WHERE kind='orbit-revision-v1' AND record_key > %s
	) AS orbital_tracks ORDER BY track_name LIMIT 64`, next(), next(), next())
	rows, err := db.DB.QueryContext(ctx, query, after, "ISS%", after)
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

func (db *Database) ReplaceOrbitLayers(ctx context.Context, track, publicID string, previous, updated, raw, layers []Marker) error {
	return db.replaceTrackLayers(ctx, track, publicID, previous, raw, layers, updated)
}

func orbitUpdateColumns() []string {
	return []string{"lon", "lat", "doseRate", "countRate", "speed", "altitude",
		"detector", "radiation", "temperature", "humidity", "device_id", "device_name",
		"tube", "country", "original_metadata"}
}

func orbitUpdateValues(marker Marker) []any {
	return []any{marker.Lon, marker.Lat, marker.DoseRate, marker.CountRate, marker.Speed,
		nullableFloat64(marker.AltitudeValid, marker.Altitude), marker.Detector, marker.Radiation,
		nullableFloat64(marker.TemperatureValid, marker.Temperature), nullableFloat64(marker.HumidityValid, marker.Humidity),
		marker.DeviceID, marker.DeviceName, marker.Tube, marker.Country, originalMetadata(marker)}
}

func (db *Database) updateOrbitRows(ctx context.Context, tx *sql.Tx, track string, markers []Marker) error {
	columns := orbitUpdateColumns()
	types := []string{"BIGINT", "DOUBLE PRECISION", "DOUBLE PRECISION", "DOUBLE PRECISION", "DOUBLE PRECISION", "DOUBLE PRECISION",
		"DOUBLE PRECISION", "TEXT", "TEXT", "DOUBLE PRECISION", "DOUBLE PRECISION", "TEXT", "TEXT", "TEXT", "TEXT", "TEXT"}
	assignments := make([]string, len(columns))
	for index, column := range columns {
		assignments[index] = column + "=orbital." + column
	}
	for start := 0; start < len(markers); start += 250 {
		page := markers[start:min(start+250, len(markers))]
		next := newPlaceholderGenerator(db.Driver)
		var values strings.Builder
		arguments := make([]any, 0, len(page)*len(types)+2)
		for index, marker := range page {
			if index > 0 {
				values.WriteByte(',')
			}
			values.WriteByte('(')
			for column, sqlType := range types {
				if column > 0 {
					values.WriteByte(',')
				}
				if db.Driver == "pgx" {
					values.WriteString("CAST(" + next() + " AS " + sqlType + ")")
				} else {
					values.WriteString(next())
				}
			}
			values.WriteByte(')')
			arguments = append(arguments, marker.ID)
			arguments = append(arguments, orbitUpdateValues(marker)...)
		}
		query := formatSQL(`WITH orbital(id,%s) AS (VALUES %s)
			UPDATE markers SET %s,transport=%s FROM orbital
			WHERE markers.trackID=%s AND markers.zoom=0 AND markers.id=orbital.id`,
			strings.Join(columns, ","), values.String(), strings.Join(assignments, ","), next(), next())
		arguments = append(arguments, OrbitTransport, track)
		if _, err := tx.ExecContext(ctx, query, arguments...); err != nil {
			return fmt.Errorf("update orbital markers: %w", err)
		}
	}
	return nil
}

// ClickHouse mutations leave raw IDs in place and can replay after a partial run.
func (db *Database) updateClickHouseOrbit(ctx context.Context, track string, markers []Marker) error {
	for start := 0; start < len(markers); start += 250 {
		page := markers[start:min(start+250, len(markers))]
		columns := orbitUpdateColumns()
		rowValues := make([][]any, len(page))
		for index, marker := range page {
			rowValues[index] = orbitUpdateValues(marker)
		}
		var arguments []any
		var assignments []string
		for index, column := range columns {
			var expression strings.Builder
			expression.WriteString(column + "=CASE id")
			for row, marker := range page {
				expression.WriteString(" WHEN ? THEN ?")
				arguments = append(arguments, marker.ID, rowValues[row][index])
			}
			expression.WriteString(" ELSE " + column + " END")
			assignments = append(assignments, expression.String())
		}
		arguments = append(arguments, OrbitTransport, track)
		ids := make([]string, 0, len(page))
		for _, marker := range page {
			ids = append(ids, "?")
			arguments = append(arguments, marker.ID)
		}
		query := formatSQL(`ALTER TABLE markers UPDATE %s,transport=?
			WHERE trackID=? AND zoom=0 AND id IN (%s) SETTINGS mutations_sync=2`,
			strings.Join(assignments, ","), strings.Join(ids, ","))
		if _, err := db.DB.ExecContext(ctx, query, arguments...); err != nil {
			return err
		}
	}
	return nil
}

// RadLabLegacyTracks limits reconciliation to existing orbital tracks in the
// imported interval. Monthly tracks have their own source identity record.
func (db *Database) RadLabLegacyTracks(ctx context.Context, from, until int64) ([]string, error) {
	next := newPlaceholderGenerator(db.Driver)
	query := formatSQL(`SELECT DISTINCT trackID FROM markers
		WHERE zoom=0 AND date >= %s AND date < %s
		AND (trackID LIKE 'ISS%%' OR trackID IN (
			SELECT record_key FROM environment_records WHERE kind='orbit-revision-v1' AND record_key<>''
		))
		AND trackID NOT IN (SELECT record_key FROM environment_records WHERE kind='radlab-month-track')
		ORDER BY trackID`, next(), next())
	var tracks []string
	err := db.withSerializedConnectionFor(ctx, WorkloadArchive, func(boundary context.Context, conn *sql.DB) error {
		rows, err := conn.QueryContext(boundary, query, from, until)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var track string
			if err := rows.Scan(&track); err != nil {
				return err
			}
			tracks = append(tracks, track)
		}
		return rows.Err()
	})
	return tracks, err
}
