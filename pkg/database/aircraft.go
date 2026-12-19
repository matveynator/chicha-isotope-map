package database

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"math"
	"strconv"

	"github.com/matveynator/chicha-isotope-map/pkg/environment"
)

const aircraftAltitudeKind = "aircraft-altitude-v1"
const aircraftInputsKind = "aircraft-inputs-v1"
const aircraftReviewedInputsKind = "aircraft-reviewed-inputs-v1"

type AircraftRevision struct {
	Count     int64
	LastID    int64
	IDSum     int64
	Altitude  string
	PeakSpeed float64
}

// Raw points are append-only under their stable row IDs. The indexed count
// and high-water ID detect new and deleted points even after interrupted imports.
func (db *Database) AircraftTrackRevision(ctx context.Context, track string) (AircraftRevision, error) {
	var revision AircraftRevision
	query := formatSQL("SELECT COUNT(*),COALESCE(MAX(id),0),COALESCE(SUM(id %% 2147483647),0),COALESCE(MAX(speed),0) FROM markers WHERE zoom=0 AND trackID=%s",
		placeholder(db.Driver, 1))
	err := db.withSerializedConnectionFor(ctx, WorkloadEnvironment, func(boundary context.Context, connection *sql.DB) error {
		return connection.QueryRowContext(boundary, query, track).Scan(&revision.Count, &revision.LastID, &revision.IDSum, &revision.PeakSpeed)
	})
	if err != nil {
		return AircraftRevision{}, err
	}
	err = db.readEnvironmentRecords(ctx, []string{aircraftInputsKind}, []string{track}, WorkloadEnvironment, func(_, _, payload string) {
		if revision.Altitude == "" {
			revision.Altitude = payload
		}
	})
	if err != nil {
		return AircraftRevision{}, err
	}
	return revision, nil
}

// SaveAircraftInputs publishes the input revision and measurements together.
// A classification recorded for older inputs stays eligible after a restart.
func (db *Database) SaveAircraftInputs(ctx context.Context, kind string, records []EnvironmentRecord, changedTracks map[string]struct{}) error {
	revisions := aircraftInputRevisions(changedTracks)
	return db.saveEnvironmentGroups(ctx, environmentRecordGroup{kind, records}, environmentRecordGroup{aircraftInputsKind, revisions})
}

const TrackSyncProgressKind = "track-sync"

// SaveTrackTerrainPage publishes heights, cards and their sync checkpoint together
// so replay cannot turn a committed correction into an unchanged height.
func (db *Database) SaveTrackTerrainPage(ctx context.Context, records, cards []EnvironmentRecord, markers []Marker, changedTracks map[string]struct{}, checkpoint EnvironmentRecord) error {
	groups := []environmentRecordGroup{
		{LocalTerrainKind, records},
		{aircraftInputsKind, aircraftInputRevisions(changedTracks)},
		{MarkerCardTerrainKind, cards},
	}
	if checkpoint.Key != "" {
		groups = append(groups, environmentRecordGroup{TrackSyncProgressKind, []EnvironmentRecord{checkpoint}})
	}
	return db.saveEnvironmentGroupsForMarkers(ctx, markers, groups...)
}

// SaveRecoveredOriginals makes newly recovered heights visible even while DEM
// coverage is pending and marks the aircraft calculation for another pass.
func (db *Database) SaveRecoveredOriginals(ctx context.Context, track string, records, cards []EnvironmentRecord, markers []Marker) error {
	return db.saveEnvironmentGroupsForMarkers(ctx, markers,
		environmentRecordGroup{"recovered-original", records},
		environmentRecordGroup{aircraftInputsKind, aircraftInputRevisions(map[string]struct{}{track: {}})},
		environmentRecordGroup{MarkerCardTerrainKind, cards})
}

func aircraftInputRevisions(changedTracks map[string]struct{}) []EnvironmentRecord {
	revisions := make([]EnvironmentRecord, 0, len(changedTracks))
	if len(changedTracks) != 0 {
		token := rand.Text()
		for track := range changedTracks {
			revisions = append(revisions, EnvironmentRecord{Key: track, Payload: token})
		}
	}
	return revisions
}

func (db *Database) SaveAircraftClassification(ctx context.Context, track string, classification *bool, review any, inputs string) error {
	groups := []environmentRecordGroup{
		{"plane-agl", []EnvironmentRecord{{Key: track, Payload: classification}}},
		{"plane-review-v1", []EnvironmentRecord{{Key: track, Payload: review}}},
	}
	if inputs != "" {
		groups = append(groups, environmentRecordGroup{
			aircraftReviewedInputsKind, []EnvironmentRecord{{Key: track, Payload: json.RawMessage(inputs)}},
		})
	}
	return db.saveEnvironmentGroups(ctx, groups...)
}

func (db *Database) DirtyAircraftTracks(ctx context.Context, after string, limit int) ([]string, error) {
	next := newPlaceholderGenerator(db.Driver)
	query := formatSQL(`SELECT inputs.record_key FROM environment_records inputs LEFT JOIN environment_records reviewed
ON reviewed.kind='aircraft-reviewed-inputs-v1' AND reviewed.record_key=inputs.record_key
WHERE inputs.kind='aircraft-inputs-v1' AND inputs.record_key>%s
AND (reviewed.payload IS NULL OR reviewed.payload <> inputs.payload)
ORDER BY inputs.record_key LIMIT %s`, next(), next())
	if db.Driver == "clickhouse" {
		query = "SELECT inputs.record_key FROM" +
			" (SELECT record_key,argMax(payload,version) AS payload FROM environment_records WHERE kind='aircraft-inputs-v1' GROUP BY record_key) inputs LEFT JOIN" +
			" (SELECT record_key,argMax(payload,version) AS payload FROM environment_records WHERE kind='aircraft-reviewed-inputs-v1' GROUP BY record_key) reviewed" +
			" ON reviewed.record_key=inputs.record_key WHERE inputs.record_key>? AND coalesce(reviewed.payload,'') <> inputs.payload" +
			" ORDER BY inputs.record_key LIMIT ?"
	}
	var tracks []string
	err := db.withSerializedConnectionFor(ctx, WorkloadEnvironment, func(boundary context.Context, connection *sql.DB) error {
		rows, err := connection.QueryContext(boundary, query, after, limit)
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
	if err != nil {
		return nil, err
	}
	return tracks, nil
}

type aircraftOriginal struct {
	Altitude *float64 `json:"altitude"`
	Datum    string   `json:"altitudeDatum"`
	Fix      string   `json:"gpsFix"`
	Quality  *int     `json:"gpsFixQuality"`
}

type aircraftHeight struct {
	Relative *float64 `json:"relativealtitude"`
}

type aircraftDetails struct {
	Original    *aircraftOriginal `json:"original"`
	Environment aircraftHeight    `json:"environment"`
}

type AircraftSample struct {
	ID, Date           int64
	Speed              float64
	Above, High, Known bool
}

type aircraftRow struct {
	id       int64
	date     int64
	speed    float64
	original string
}

// AircraftSamples reads only indexed IDs and the original's altitude fields.
// Local terrain takes precedence and removes the need to read legacy weather
// payloads once a local clearance is known.
func (db *Database) AircraftSamples(ctx context.Context, track string, after, through int64, count func(string, uint64)) ([]AircraftSample, error) {
	var decoded uint64
	if count != nil {
		defer func() { count("aircraft/json-bytes-decoded", decoded) }()
	}
	next := newPlaceholderGenerator(db.Driver)
	query := formatSQL(`SELECT id,date,speed,COALESCE(original_metadata,'') FROM markers WHERE zoom=0 AND trackID=%s
AND id>%s AND id<=%s ORDER BY id LIMIT 128`, next(), next(), next())
	var page []aircraftRow
	err := db.withSerializedConnectionFor(ctx, WorkloadEnvironment, func(boundary context.Context, connection *sql.DB) error {
		rows, err := connection.QueryContext(boundary, query, track, after, through)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var row aircraftRow
			if err := rows.Scan(&row.id, &row.date, &row.speed, &row.original); err != nil {
				return err
			}
			page = append(page, row)
		}
		return rows.Err()
	})
	if err != nil || len(page) == 0 {
		return nil, err
	}

	keys := make([]string, len(page))
	for index, row := range page {
		keys[index] = strconv.FormatInt(row.id, 10)
	}
	local, err := db.EnvironmentRecords(ctx, LocalTerrainKind, keys, WorkloadEnvironment)
	if err != nil {
		return nil, err
	}
	output := make([]AircraftSample, len(page))
	var fallback []string
	for index, key := range keys {
		row := page[index]
		output[index] = AircraftSample{ID: row.id, Date: row.date, Speed: row.speed}
		var height aircraftHeight
		if payload := local[key]; payload != nil {
			decoded += uint64(len(payload))
			if err := json.Unmarshal(payload, &height); err != nil {
				return nil, err
			}
		}
		if height.Relative == nil {
			fallback = append(fallback, key)
		} else {
			output[index].setHeight(height.Relative)
		}
	}
	if len(fallback) == 0 {
		return output, nil
	}
	type legacyInputs struct{ recovered, compact, measurement string }
	inputs := make(map[string]legacyInputs, len(fallback))
	if err := db.readEnvironmentRecords(ctx, []string{"recovered-original", aircraftAltitudeKind}, fallback, WorkloadEnvironment, func(kind, key, payload string) {
		input := inputs[key]
		if kind == aircraftAltitudeKind && input.compact == "" {
			input.compact = payload
		}
		if kind == "recovered-original" && input.recovered == "" {
			input.recovered = payload
		}
		inputs[key] = input
	}); err != nil {
		return nil, err
	}
	var legacy []string
	for _, key := range fallback {
		if inputs[key].compact == "" && (local[key] == nil || inputs[key].recovered == "") {
			legacy = append(legacy, key)
		}
	}
	if err := db.readEnvironmentRecords(ctx, []string{"measurement"}, legacy, WorkloadEnvironment, func(_, key, payload string) {
		input := inputs[key]
		if input.measurement == "" {
			input.measurement = payload
			inputs[key] = input
		}
	}); err != nil {
		return nil, err
	}
	for index, key := range keys {
		if output[index].Known {
			continue
		}
		input := inputs[key]
		var details aircraftDetails
		payload := input.compact
		if payload == "" {
			payload = input.measurement
		}
		if payload != "" {
			decoded += uint64(len(payload))
			if err := json.Unmarshal([]byte(payload), &details); err != nil {
				return nil, err
			}
		}
		if local[key] == nil && details.Environment.Relative != nil {
			output[index].setHeight(details.Environment.Relative)
			continue
		}
		original := details.Original
		if input.recovered != "" {
			original = new(aircraftOriginal)
			decoded += uint64(len(input.recovered))
			if err := json.Unmarshal([]byte(input.recovered), original); err != nil {
				return nil, err
			}
		}
		if original == nil && page[index].original != "" {
			original = new(aircraftOriginal)
			decoded += uint64(len(page[index].original))
			if err := json.Unmarshal([]byte(page[index].original), original); err != nil {
				return nil, err
			}
		}
		if original != nil && original.Datum == "AGL" && original.Fix != "V" && original.Fix != "none" &&
			(original.Quality == nil || *original.Quality > 0) {
			output[index].setHeight(original.Altitude)
		}
	}
	return output, nil
}

func (sample *AircraftSample) setHeight(height *float64) {
	sample.Known = height != nil && !math.IsNaN(*height) && !math.IsInf(*height, 0)
	sample.Above = sample.Known && *height > 10
	sample.High = sample.Known && *height >= 300
}

func (db *Database) SaveMeasurementDetails(ctx context.Context, markers []Marker, details []environment.Details) error {
	measurements := make([]EnvironmentRecord, len(markers))
	keys := make([]string, 0, len(markers))
	for index, marker := range markers {
		key := EnvironmentMarkerKey(marker)
		measurements[index] = EnvironmentRecord{Key: key, Payload: details[index]}
		if !marker.RealtimeSource {
			keys = append(keys, key)
		}
	}
	prior, err := db.EnvironmentRecords(ctx, aircraftAltitudeKind, keys, WorkloadEnvironment)
	if err != nil {
		return err
	}
	var projections []EnvironmentRecord
	changed := make(map[string]struct{})
	for index, marker := range markers {
		if marker.RealtimeSource {
			continue
		}
		detail := details[index]
		projection := aircraftDetails{Environment: aircraftHeight{environment.Value(detail.Environment).Relative}}
		if original := detail.Original; original != nil {
			projection.Original = &aircraftOriginal{original.Altitude, original.Datum, original.Fix, original.FixQuality}
		}
		key := measurements[index].Key
		payload, err := json.Marshal(projection)
		if err != nil {
			return err
		}
		if string(payload) != string(prior[key]) {
			projections = append(projections, EnvironmentRecord{Key: key, Payload: json.RawMessage(payload)})
			changed[marker.TrackID] = struct{}{}
		}
	}
	revisions := aircraftInputRevisions(changed)
	return db.saveEnvironmentGroups(ctx, environmentRecordGroup{"measurement", measurements},
		environmentRecordGroup{aircraftAltitudeKind, projections}, environmentRecordGroup{aircraftInputsKind, revisions})
}
