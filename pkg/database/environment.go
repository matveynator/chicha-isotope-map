package database

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/matveynator/chicha-isotope-map/pkg/environment"
)

// Legacy COPY omits extended metadata. Use database/sql inserts for rows
// containing fields that the existing COPY implementation cannot preserve.
func legacyCopyEligible(markers []Marker) bool {
	for _, marker := range markers {
		if marker.Zoom == 0 && (marker.Original != nil || marker.Environmental != nil) ||
			marker.DeviceID != "" || marker.Transport != "" || marker.DeviceName != "" ||
			marker.Tube != "" || marker.Country != "" {
			return false
		}
	}
	return true
}

type storedOriginal struct {
	*environment.Original
	Archived *environment.ArchivedDetails `json:"archived,omitempty"`
}

func originalMetadata(marker Marker) string {
	if marker.Zoom != 0 {
		return ""
	}
	metadata := storedOriginal{Original: marker.Original}
	if marker.Environmental != nil {
		metadata.Archived = marker.Environmental.Archived
	}
	if metadata.Original == nil && metadata.Archived == nil {
		return ""
	}
	encoded, err := json.Marshal(metadata)
	if err != nil {
		return ""
	}
	return string(encoded)
}

func (db *Database) initEnvironmentSchema(dbType string) error {
	dbType = normalizeDBType(dbType)
	if dbType == "clickhouse" {
		if _, err := db.DB.Exec("ALTER TABLE markers ADD COLUMN IF NOT EXISTS original_metadata String DEFAULT ''"); err != nil {
			return err
		}
		var required int
		if err := db.DB.QueryRow("SELECT count() FROM system.columns WHERE database=currentDatabase() AND table='markers' AND name IN ('altitude','temperature','humidity') AND type='Float64'").Scan(&required); err != nil {
			return err
		}
		if required > 0 {
			if _, err := db.DB.Exec("ALTER TABLE markers MODIFY COLUMN altitude Nullable(Float64), MODIFY COLUMN temperature Nullable(Float64), MODIFY COLUMN humidity Nullable(Float64)"); err != nil {
				return err
			}
		}
		return execStatements(db.DB, []string{
			`CREATE TABLE IF NOT EXISTS environment_records (
kind String, record_key String, payload String, version Int64
) ENGINE = ReplacingMergeTree(version) ORDER BY (kind, record_key)`,
		})
	}
	present, err := db.loadColumnPresence(context.Background(), dbType, "markers")
	if err != nil {
		return err
	}
	if !present["original_metadata"] {
		if _, err := db.DB.Exec("ALTER TABLE markers ADD COLUMN original_metadata TEXT"); err != nil && !isSchemaAlreadyExistsError(err) {
			return err
		}
	}
	_, err = db.DB.Exec(`CREATE TABLE IF NOT EXISTS environment_records (
kind VARCHAR NOT NULL, record_key VARCHAR NOT NULL, payload TEXT NOT NULL, version BIGINT NOT NULL,
PRIMARY KEY (kind, record_key))`)
	return err
}

// EnvironmentRecords fetches a bounded set of current records with one database job.
func (db *Database) EnvironmentRecords(ctx context.Context, kind string, keys []string, lane WorkloadKind) (map[string]json.RawMessage, error) {
	out := make(map[string]json.RawMessage, len(keys))
	err := db.readEnvironmentRecords(ctx, []string{kind}, keys, lane, func(_ string, key, payload string) {
		if _, found := out[key]; !found {
			out[key] = json.RawMessage(payload)
		}
	})
	return out, err
}

// EnvironmentRecordPage reads the current records in key order for a catalog.
func (db *Database) EnvironmentRecordPage(ctx context.Context, kind, after string, limit int) ([]EnvironmentRecord, error) {
	next := newPlaceholderGenerator(db.Driver)
	query := formatSQL("SELECT record_key,payload FROM environment_records WHERE kind=%s AND record_key>%s ORDER BY record_key LIMIT %s", next(), next(), next())
	if db.Driver == "clickhouse" {
		query = "SELECT record_key,argMax(payload,version) FROM environment_records WHERE kind=? AND record_key>? GROUP BY record_key ORDER BY record_key LIMIT ?"
	}
	var records []EnvironmentRecord
	err := db.withSerializedConnectionFor(ctx, WorkloadWebRead, func(boundary context.Context, connection *sql.DB) error {
		rows, err := connection.QueryContext(boundary, query, kind, after, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var key, payload string
			if err := rows.Scan(&key, &payload); err != nil {
				return err
			}
			records = append(records, EnvironmentRecord{Key: key, Payload: json.RawMessage(payload)})
		}
		return rows.Err()
	})
	return records, err
}

func (db *Database) readEnvironmentRecords(ctx context.Context, kinds, keys []string, lane WorkloadKind, receive func(kind, key, payload string)) error {
	if len(keys) == 0 {
		return nil
	}
	next := newPlaceholderGenerator(db.Driver)
	args := make([]any, 0, len(kinds)+len(keys))
	kindPlaceholders := make([]string, len(kinds))
	for index, kind := range kinds {
		args = append(args, kind)
		kindPlaceholders[index] = next()
	}
	var keyPredicate string
	if db.Driver == "pgx" {
		keyPredicate = "record_key = ANY(" + next() + "::text[])"
		args = append(args, keys)
	} else {
		keyPlaceholders := make([]string, len(keys))
		for index, key := range keys {
			args = append(args, key)
			keyPlaceholders[index] = next()
		}
		keyPredicate = "record_key IN (" + strings.Join(keyPlaceholders, ",") + ")"
	}
	query := formatSQL(
		"SELECT kind,record_key,payload FROM environment_records WHERE kind IN (%s) AND %s ORDER BY version DESC",
		strings.Join(kindPlaceholders, ","), keyPredicate,
	)

	return db.withSerializedConnectionFor(ctx, lane, func(boundary context.Context, connection *sql.DB) error {
		rows, err := connection.QueryContext(boundary, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var kind, key, payload string
			if err := rows.Scan(&kind, &key, &payload); err != nil {
				return err
			}
			receive(kind, key, payload)
		}
		return rows.Err()
	})
}

type EnvironmentRecord struct {
	Key     string
	Payload any
}

// SaveEnvironmentRecords keeps provider I/O outside the serialized database lane.
func (db *Database) SaveEnvironmentRecords(ctx context.Context, kind string, records []EnvironmentRecord) error {
	return db.saveEnvironmentGroups(ctx, environmentRecordGroup{kind, records})
}

type environmentRecordGroup struct {
	kind    string
	records []EnvironmentRecord
}

func (db *Database) saveEnvironmentGroups(ctx context.Context, groups ...environmentRecordGroup) error {
	return db.saveEnvironmentGroupsForMarkers(ctx, nil, groups...)
}

// SaveMarkerCardRecords publishes the card and invalidates the region in one transaction.
func (db *Database) SaveMarkerCardRecords(ctx context.Context, kind string, records []EnvironmentRecord, markers []Marker) error {
	return db.saveEnvironmentGroupsForMarkers(ctx, markers, environmentRecordGroup{kind, records})
}

func (db *Database) saveEnvironmentGroupsForMarkers(ctx context.Context, markers []Marker, groups ...environmentRecordGroup) error {
	query, args, err := db.environmentGroupsQuery(groups)
	if err != nil || len(args) == 0 {
		return err
	}
	var tracks []string
	var changesMarkers bool
	for _, group := range groups {
		switch group.kind {
		case "plane-agl", "plane-confirmed", spaceTrackKind:
			for _, record := range group.records {
				tracks = append(tracks, record.Key)
			}
		case MarkerCardTerrainKind, MarkerCardWeatherKind:
			changesMarkers = changesMarkers || len(group.records) != 0
		}
	}
	return db.withSerializedConnectionFor(ctx, WorkloadEnvironment, func(boundary context.Context, connection *sql.DB) error {
		if len(tracks) != 0 && !changesMarkers {
			return db.execMarkerTrackDetailsChange(boundary, connection, tracks, query, args...)
		}
		if changesMarkers || len(tracks) != 0 {
			return db.execMarkerChange(boundary, connection, markers, query, args...)
		}
		_, err := connection.ExecContext(boundary, query, args...)
		return err
	})
}

func (db *Database) environmentGroupsQuery(groups []environmentRecordGroup) (string, []any, error) {
	next := newPlaceholderGenerator(db.Driver)
	var placeholders []string
	var args []any
	version := time.Now().UnixNano()
	for _, group := range groups {
		for _, record := range group.records {
			payload, err := json.Marshal(record.Payload)
			if err != nil {
				return "", nil, err
			}
			placeholders = append(placeholders, "("+next()+","+next()+","+next()+","+next()+")")
			args = append(args, group.kind, record.Key, string(payload), version)
		}
	}
	if len(args) == 0 {
		return "", nil, nil
	}
	query := formatSQL("INSERT INTO environment_records (kind,record_key,payload,version) VALUES %s", strings.Join(placeholders, ","))
	if db.Driver != "clickhouse" {
		query += " ON CONFLICT (kind,record_key) DO UPDATE SET payload=excluded.payload,version=excluded.version WHERE environment_records.version <= excluded.version"
	}
	return query, args, nil
}

const environmentMarkerColumns = "id,date,lat,lon,speed,trackID,doseRate,countRate,COALESCE(device_name,''),COALESCE(detector,''),COALESCE(transport,''),altitude,temperature,humidity,COALESCE(original_metadata,'')"

func (db *Database) EnvironmentMarkers(ctx context.Context, track string, afterID int64, limit int) ([]Marker, error) {
	return db.EnvironmentMarkersThrough(ctx, track, afterID, 0, limit)
}

func (db *Database) EnvironmentMarkersThrough(ctx context.Context, track string, afterID, throughID int64, limit int) ([]Marker, error) {
	next := newPlaceholderGenerator(db.Driver)
	query := "SELECT " + environmentMarkerColumns + " FROM markers WHERE zoom=0 AND id > " + next()
	args := []any{afterID}
	if throughID > 0 {
		query += " AND id <= " + next()
		args = append(args, throughID)
	}
	if track != "" {
		query += " AND trackID=" + next()
		args = append(args, track)
	}
	query += " ORDER BY id LIMIT " + next()
	args = append(args, limit)
	return db.queryEnvironmentMarkers(ctx, WorkloadEnvironment, query, args)
}

func (db *Database) EnvironmentNeighbors(ctx context.Context, marker Marker, radius float64, limit int) ([]Marker, error) {
	return db.environmentNeighbors(ctx, marker, radius, 0, limit)
}

// MeasurementNeighbors limits the archive probe to nearby raw measurements
// within the possible time zone difference.
func (db *Database) MeasurementNeighbors(ctx context.Context, marker Marker, radius float64, seconds int64, limit int) ([]Marker, error) {
	return db.environmentNeighbors(ctx, marker, radius, seconds, limit)
}

func (db *Database) environmentNeighbors(ctx context.Context, marker Marker, radius float64, seconds int64, limit int) ([]Marker, error) {
	// Longitude expands towards the poles and wraps at the date line.
	latitudeDelta := radius / 110000
	longitudeDelta := environment.LongitudeDelta(marker.Lat, radius)
	next := newPlaceholderGenerator(db.Driver)
	query := "SELECT " + environmentMarkerColumns + " FROM markers WHERE zoom=0 AND lat BETWEEN " + next() + " AND " + next()
	args := []any{marker.Lat - latitudeDelta, marker.Lat + latitudeDelta}
	lower, upper := marker.Lon-longitudeDelta, marker.Lon+longitudeDelta
	switch {
	case longitudeDelta >= 180:
	case lower < -180:
		query += " AND (lon >= " + next() + " OR lon <= " + next() + ")"
		args = append(args, lower+360, upper)
	case upper > 180:
		query += " AND (lon >= " + next() + " OR lon <= " + next() + ")"
		args = append(args, lower, upper-360)
	default:
		query += " AND lon BETWEEN " + next() + " AND " + next()
		args = append(args, lower, upper)
	}
	if seconds > 0 {
		query += " AND date BETWEEN " + next() + " AND " + next()
		args = append(args, marker.Date-seconds, marker.Date+seconds)
	}
	query += " ORDER BY date DESC,id DESC LIMIT " + next()
	args = append(args, limit)
	return db.queryEnvironmentMarkers(ctx, WorkloadEnvironment, query, args)
}

func (db *Database) queryEnvironmentMarkers(ctx context.Context, lane WorkloadKind, query string, args []any) ([]Marker, error) {
	var markers []Marker
	err := db.withSerializedConnectionFor(ctx, lane, func(boundary context.Context, connection *sql.DB) error {
		rows, err := connection.QueryContext(boundary, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var marker Marker
			var altitude, temperature, humidity sql.NullFloat64
			var raw string
			if err := rows.Scan(&marker.ID, &marker.Date, &marker.Lat, &marker.Lon, &marker.Speed, &marker.TrackID, &marker.DoseRate, &marker.CountRate, &marker.DeviceName, &marker.Detector, &marker.Transport, &altitude, &temperature, &humidity, &raw); err != nil {
				return err
			}
			marker.Altitude, marker.AltitudeValid = altitude.Float64, altitude.Valid
			marker.Temperature, marker.TemperatureValid = temperature.Float64, temperature.Valid
			marker.Humidity, marker.HumidityValid = humidity.Float64, humidity.Valid
			if err := decodeOriginal(&marker, raw, db.Driver); err != nil {
				return err
			}
			markers = append(markers, marker)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return markers, nil
}

func decodeOriginal(marker *Marker, raw string, driver string) error {
	if raw != "" {
		var metadata storedOriginal
		if err := json.Unmarshal([]byte(raw), &metadata); err != nil {
			return fmt.Errorf("original metadata for marker %d: %w", marker.ID, err)
		}
		marker.Original = metadata.Original
		if metadata.Archived != nil {
			marker.Environmental = &environment.Details{Archived: metadata.Archived}
		}
	}
	if marker.Original == nil {
		if driver == "clickhouse" {
			// Old ClickHouse columns used zero for absent telemetry.
			marker.AltitudeValid = marker.AltitudeValid && marker.Altitude != 0
			marker.TemperatureValid = marker.TemperatureValid && marker.Temperature != 0
			marker.HumidityValid = marker.HumidityValid && marker.Humidity != 0
		}
		original := &environment.Original{Format: "legacy"}
		if marker.AltitudeValid {
			original.Altitude = &marker.Altitude
		}
		if marker.TemperatureValid {
			original.Temperature = &marker.Temperature
		}
		if marker.HumidityValid {
			original.Humidity = &marker.Humidity
		}
		marker.Original = original
	}
	return nil
}

const LocalTerrainKind = "measurement-terrain"

// LoadEnvironmentDetails joins the independently owned terrain and weather
// projections. Older measurements can still carry terrain in their payload.
func (db *Database) LoadEnvironmentDetails(ctx context.Context, markers []Marker, lane WorkloadKind) ([]environment.Details, error) {
	out := make([]environment.Details, len(markers))
	for start := 0; start < len(markers); start += 100 {
		end := min(start+100, len(markers))
		keys := make([]string, end-start)
		var hasOrbital bool
		for index, marker := range markers[start:end] {
			if marker.Original != nil && marker.Original.OrbitalSpeedMethod != "" {
				hasOrbital = true
				details := &out[start+index]
				details.Original = marker.Original
				if marker.Environmental != nil {
					details.Archived = marker.Environmental.Archived
				}
				continue
			}
			keys[index] = EnvironmentMarkerKey(marker)
		}
		lookupKeys := keys
		if hasOrbital {
			lookupKeys = make([]string, 0, len(keys))
			for _, key := range keys {
				if key != "" {
					lookupKeys = append(lookupKeys, key)
				}
			}
		}
		if len(lookupKeys) == 0 {
			continue
		}
		kinds := []string{"measurement", "recovered-original", LocalTerrainKind}
		records := make(map[string]map[string]json.RawMessage, len(kinds))
		for _, kind := range kinds {
			records[kind] = make(map[string]json.RawMessage, len(keys))
		}
		if err := db.readEnvironmentRecords(ctx, kinds, lookupKeys, lane, func(kind, key, payload string) {
			projection := records[kind]
			if _, found := projection[key]; !found {
				projection[key] = json.RawMessage(payload)
			}
		}); err != nil {
			return nil, err
		}
		for index, marker := range markers[start:end] {
			if keys[index] == "" {
				continue
			}
			details := &out[start+index]
			if payload := records["measurement"][keys[index]]; payload != nil {
				if err := json.Unmarshal(payload, details); err != nil {
					return nil, err
				}
			}
			if details.Original == nil {
				details.Original = marker.Original
			}
			if details.Archived == nil && marker.Environmental != nil {
				details.Archived = marker.Environmental.Archived
			}
			if payload := records["recovered-original"][keys[index]]; payload != nil {
				var original environment.Original
				if err := json.Unmarshal(payload, &original); err != nil {
					return nil, err
				}
				details.Original = &original
			}
			if payload := records[LocalTerrainKind][keys[index]]; payload != nil {
				result := environment.Value(details.Environment)
				result.Terrain = environment.Terrain{}
				if err := json.Unmarshal(payload, &result.Terrain); err != nil {
					return nil, err
				}
				details.Environment = &result
			}
		}
	}
	return out, nil
}

func (db *Database) HydrateEnvironment(ctx context.Context, markers []Marker) error {
	details, err := db.LoadEnvironmentDetails(ctx, markers, WorkloadWebRead)
	if err != nil {
		return err
	}
	for index, output := range details {
		if output.Original != nil {
			original := output.Original.Public()
			output.Original = &original
			if original.Altitude != nil {
				markers[index].Altitude, markers[index].AltitudeValid = *original.Altitude, true
			}
			if original.Temperature != nil {
				markers[index].Temperature, markers[index].TemperatureValid = *original.Temperature, true
			}
			if original.Humidity != nil {
				markers[index].Humidity, markers[index].HumidityValid = *original.Humidity, true
			}
		}
		markers[index].Environmental = &output
	}
	return nil
}

func (db *Database) EnvironmentTrackWindow(ctx context.Context, marker Marker) ([]Marker, error) {
	next := newPlaceholderGenerator(db.Driver)
	query := "SELECT " + environmentMarkerColumns + " FROM markers WHERE zoom=0 AND trackID=" + next() + " AND date BETWEEN " + next() + " AND " + next() + " ORDER BY date,id LIMIT 2048"
	return db.queryEnvironmentMarkers(ctx, WorkloadEnvironment, query, []any{marker.TrackID, marker.Date - 90, marker.Date + 90})
}

// MapMarkerEnvironment resolves the raw measurement represented by a map
// marker. A zoom aggregate has its own ID but retains the winning point's
// measurement fields, which make up the raw marker's logical key.
func (db *Database) MapMarkerEnvironment(ctx context.Context, marker Marker) (environment.Details, error) {
	next := newPlaceholderGenerator(db.Driver)
	query := formatSQL(`SELECT %s FROM markers WHERE zoom=0 AND trackID=%s
AND date=%s AND lat=%s AND lon=%s AND doseRate=%s AND countRate=%s AND speed=%s`,
		environmentMarkerColumns, next(), next(), next(), next(), next(), next(), next())
	args := []any{marker.TrackID, marker.Date, marker.Lat, marker.Lon, marker.DoseRate, marker.CountRate, marker.Speed}
	if marker.ID > 0 {
		query = formatSQL("%s AND id=%s", query, next())
		args = append(args, marker.ID)
	}
	matches, err := db.queryEnvironmentMarkers(ctx, WorkloadWebRead, formatSQL("%s LIMIT 2", query), args)
	if err != nil || len(matches) != 1 {
		return environment.Details{}, err
	}
	if err := db.HydrateEnvironment(ctx, matches); err != nil {
		return environment.Details{}, err
	}
	return environment.Value(matches[0].Environmental), nil
}

func (db *Database) EnvironmentAirborne(ctx context.Context, track string, bounds Bounds, from, to int64, limit int) ([]Marker, error) {
	next := newPlaceholderGenerator(db.Driver)
	latest := "(SELECT record_key,payload FROM environment_records WHERE kind='flight')"
	id := "CAST(markers.id AS VARCHAR)"
	if db.Driver == "clickhouse" {
		latest = "(SELECT record_key,argMax(payload,version) AS payload FROM environment_records WHERE kind='flight' GROUP BY record_key)"
		id = "toString(markers.id)"
	}
	latitudeFrom, latitudeTo, longitudeFrom, longitudeTo := next(), next(), next(), next()
	query := formatSQL(`SELECT id,doseRate,date,lon,lat,countRate,speed,trackID
FROM markers JOIN %s AS flights ON %s=flights.record_key
WHERE zoom=0 AND flights.payload LIKE '%%"status":"airborne"%%'
AND lat BETWEEN %s AND %s AND lon BETWEEN %s AND %s`,
		latest, id, latitudeFrom, latitudeTo, longitudeFrom, longitudeTo)

	args := []any{bounds.MinLat, bounds.MaxLat, bounds.MinLon, bounds.MaxLon}
	if track != "" {
		query += " AND trackID=" + next()
		args = append(args, track)
	}
	if from > 0 {
		query += " AND date >= " + next()
		args = append(args, from)
	}
	if to > 0 {
		query += " AND date <= " + next()
		args = append(args, to)
	}
	query = formatSQL("%s ORDER BY date,id LIMIT %s", query, next())
	args = append(args, limit)
	var markers []Marker
	err := db.withSerializedConnectionFor(ctx, WorkloadWebRead, func(boundary context.Context, connection *sql.DB) error {
		rows, err := connection.QueryContext(boundary, query, args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var marker Marker
			if err := rows.Scan(&marker.ID, &marker.DoseRate, &marker.Date, &marker.Lon, &marker.Lat, &marker.CountRate, &marker.Speed, &marker.TrackID); err != nil {
				return err
			}
			markers = append(markers, marker)
		}
		return rows.Err()
	})
	return markers, err
}

func originalRealtime(measurement RealtimeMeasurement) *environment.Original {
	original := &environment.Original{Format: "safecast-realtime", DeviceID: environment.Text(measurement.DeviceID), PublicDeviceID: true}
	var observations map[string]float64
	_ = json.Unmarshal([]byte(measurement.Extra), &observations)
	for name, number := range observations {
		switch name {
		case "temperature_c":
			original.Temperature = &number
		case "temperature_f":
			if _, celsius := observations["temperature_c"]; !celsius {
				converted := (number - 32) * 5 / 9
				original.Temperature = &converted
			}
		case "humidity_percent":
			original.Humidity = &number
		case "pressure_hpa":
			original.Pressure = &number
		case "altitude":
			original.Altitude = &number
		case "counts":
			original.Counts = &number
		case "integration_seconds":
			original.Integration = &number
		case "horizontal_accuracy":
			original.HorizontalError = &number
		case "vertical_accuracy":
			original.VerticalError = &number
		}
	}
	switch strings.ToLower(strings.TrimSpace(measurement.Unit)) {
	case "cps", "count/s", "counts/s":
		original.CountRate = &measurement.Value
	case "cpm", "count/min", "counts/min":
		rate := measurement.Value / 60
		original.CountRate = &rate
	}
	return original
}

func (db *Database) EnvironmentLiveMarkers(ctx context.Context, afterID int64, limit int) ([]Marker, error) {
	next := newPlaceholderGenerator(db.Driver)
	query := formatSQL("SELECT id,measured_at,lat,lon,device_id,value,unit,COALESCE(extra,'') FROM realtime_measurements WHERE id > %s ORDER BY id LIMIT %s", next(), next())
	var markers []Marker
	err := db.withSerializedConnectionFor(ctx, WorkloadEnvironment, func(boundary context.Context, connection *sql.DB) error {
		rows, err := connection.QueryContext(boundary, query, afterID, limit)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var measurement RealtimeMeasurement
			if err := rows.Scan(&measurement.ID, &measurement.MeasuredAt, &measurement.Lat, &measurement.Lon, &measurement.DeviceID, &measurement.Value, &measurement.Unit, &measurement.Extra); err != nil {
				return err
			}
			markers = append(markers, Marker{ID: measurement.ID, Date: measurement.MeasuredAt, Lat: measurement.Lat, Lon: measurement.Lon, TrackID: "live:" + measurement.DeviceID, Speed: -1, RealtimeSource: true, Original: originalRealtime(measurement)})
		}
		return rows.Err()
	})
	return markers, err
}

func EnvironmentMarkerKey(marker Marker) string {
	id := strconv.FormatInt(marker.ID, 10)
	if marker.Speed < 0 && strings.HasPrefix(marker.TrackID, "live:") && marker.RealtimeSource {
		return "live:" + id
	}
	return id
}

func (db *Database) LatestEnvironmentMarkerID(ctx context.Context) (int64, error) {
	var position sql.NullInt64
	err := db.withSerializedConnectionFor(ctx, WorkloadEnvironment, func(boundary context.Context, connection *sql.DB) error {
		return connection.QueryRowContext(boundary, "SELECT MAX(id) FROM markers WHERE zoom=0").Scan(&position)
	})
	return position.Int64, err
}

func (db *Database) EnvironmentTrackIDs(ctx context.Context, after string, limit int) ([]string, error) {
	next := newPlaceholderGenerator(db.Driver)
	query := formatSQL("SELECT DISTINCT trackID FROM tracks WHERE trackID > %s ORDER BY trackID LIMIT %s", next(), next())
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
	return tracks, err
}

func (db *Database) EnvironmentTrackMarkerCount(ctx context.Context, track string) (int64, error) {
	query := formatSQL("SELECT COUNT(*) FROM markers WHERE zoom=0 AND trackID=%s", placeholder(db.Driver, 1))
	var count int64
	err := db.withSerializedConnectionFor(ctx, WorkloadEnvironment, func(boundary context.Context, connection *sql.DB) error {
		return connection.QueryRowContext(boundary, query, track).Scan(&count)
	})
	return count, err
}

// AircraftStatus distinguishes an unreviewed track from a reviewed ground track.
type AircraftStatus uint8

const (
	AircraftUnknown AircraftStatus = iota
	AircraftGround
	AircraftConfirmed
)

func (status AircraftStatus) Transport(speed float64) string {
	if status == AircraftConfirmed || (status == AircraftUnknown && speed >= 70) {
		return "plane"
	}
	if speed >= 7 {
		return "car"
	}
	return "ped"
}

// TrackAircraftStatuses performs two indexed reads for a bounded set of tracks,
// never one query per marker. The returned map belongs solely to the caller.
func (db *Database) TrackAircraftStatuses(ctx context.Context, tracks []string) (map[string]AircraftStatus, error) {
	statuses := make(map[string]AircraftStatus, len(tracks))
	automatic, err := db.EnvironmentRecords(ctx, "plane-agl", tracks, WorkloadWebRead)
	if err != nil {
		return nil, err
	}
	for track, payload := range automatic {
		switch string(payload) {
		case "true":
			statuses[track] = AircraftConfirmed
		case "false":
			statuses[track] = AircraftGround
		}
	}
	confirmed, err := db.EnvironmentRecords(ctx, "plane-confirmed", tracks, WorkloadWebRead)
	if err != nil {
		return nil, err
	}
	for track, payload := range confirmed {
		if string(payload) == "true" {
			statuses[track] = AircraftConfirmed
		}
	}
	return statuses, nil
}
