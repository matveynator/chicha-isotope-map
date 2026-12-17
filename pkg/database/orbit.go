package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

const orbitRevisionKind = "orbit-revision-v1"
const orbitCalculationKind = "orbit-calculation"
const orbitCalculationVersion = "coordinates-first-v3"
const orbitReferenceKind = "orbit-track-reference"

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
	if err := db.copyOrbitCards(ctx, previous, updated); err != nil {
		return err
	}
	return db.replaceTrackLayers(ctx, track, publicID, previous, raw, layers, updated)
}

func (db *Database) copyOrbitCards(ctx context.Context, previous, updated []Marker) error {
	oldKeys := make(map[int64]string, len(previous))
	for _, marker := range previous {
		oldKeys[marker.ID] = MarkerCardKey(marker)
	}
	for start := 0; start < len(updated); start += 100 {
		keys := make([]string, 0, 100)
		targets := make(map[string]string)
		for _, marker := range updated[start:min(start+100, len(updated))] {
			oldKey, newKey := oldKeys[marker.ID], MarkerCardKey(marker)
			if oldKey != newKey {
				keys = append(keys, oldKey)
				targets[oldKey] = newKey
			}
		}
		for _, kind := range []string{MarkerCardTerrainKind, MarkerCardWeatherKind} {
			records, err := db.EnvironmentRecords(ctx, kind, keys, WorkloadArchive)
			if err != nil {
				return err
			}
			updates := make([]EnvironmentRecord, 0, len(records))
			for key, payload := range records {
				updates = append(updates, EnvironmentRecord{Key: targets[key], Payload: json.RawMessage(payload)})
			}
			if len(updates) > 0 {
				if err := db.SaveEnvironmentRecords(ctx, kind, updates); err != nil {
					return err
				}
			}
		}
	}
	return nil
}

func (db *Database) updateOrbitRows(ctx context.Context, tx *sql.Tx, track string, markers []Marker) error {
	next := newPlaceholderGenerator(db.Driver)
	query := formatSQL(`UPDATE markers SET speed=%s,detector=%s,device_name=%s,transport=%s,altitude=%s,original_metadata=%s WHERE trackID=%s AND zoom=0 AND id=%s`,
		next(), next(), next(), next(), next(), next(), next(), next())
	statement, err := tx.PrepareContext(ctx, query)
	if err != nil {
		return err
	}
	defer statement.Close()
	for _, marker := range markers {
		if _, err := statement.ExecContext(ctx, marker.Speed, marker.Detector, marker.DeviceName, OrbitTransport, orbitAltitude(marker), originalMetadata(marker), track, marker.ID); err != nil {
			return fmt.Errorf("update orbital marker %d: %w", marker.ID, err)
		}
	}
	return nil
}

func orbitAltitude(marker Marker) any {
	if marker.AltitudeValid {
		return marker.Altitude
	}
	return nil
}

// ClickHouse mutations leave raw IDs in place and can replay after a partial run.
func (db *Database) updateClickHouseOrbit(ctx context.Context, track string, markers []Marker) error {
	for start := 0; start < len(markers); start += 250 {
		page := markers[start:min(start+250, len(markers))]
		columns := []string{"speed", "detector", "device_name", "altitude", "original_metadata"}
		var arguments []any
		var assignments []string
		for index, column := range columns {
			var expression strings.Builder
			expression.WriteString(column + "=CASE id")
			for _, marker := range page {
				fields := [5]any{marker.Speed, marker.Detector, marker.DeviceName, orbitAltitude(marker), originalMetadata(marker)}
				expression.WriteString(" WHEN ? THEN ?")
				arguments = append(arguments, marker.ID, fields[index])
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
		query := "ALTER TABLE markers UPDATE " + strings.Join(assignments, ",") +
			",transport=? WHERE trackID=? AND zoom=0 AND id IN (" + strings.Join(ids, ",") + ") SETTINGS mutations_sync=2"
		if _, err := db.DB.ExecContext(ctx, query, arguments...); err != nil {
			return err
		}
	}
	return nil
}
