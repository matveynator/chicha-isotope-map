package database

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"time"

	"github.com/matveynator/chicha-isotope-map/pkg/environment"
)

const trackAliasKind = "track-alias"

// SafecastMergePoint keeps the duplicate's original readings for provenance,
// including distinct values and any measurement moved into the oldest track.
type SafecastMergePoint struct {
	Canonical Marker
	Duplicate Marker
	Details   environment.Details
	Recovered *environment.Original
	Card      *environment.MarkerAltitude
	Moved     *Marker
}

func (db *Database) MergeSafecastDuplicate(ctx context.Context, canonical, duplicate, sourceID string, expected []Marker, points []SafecastMergePoint, layers []Marker) error {
	if canonical == "" || duplicate == "" || canonical == duplicate || len(expected) == 0 || len(points) == 0 {
		return fmt.Errorf("Safecast consolidation requires two distinct non-empty tracks")
	}
	if db.Driver == "clickhouse" {
		return fmt.Errorf("Safecast consolidation requires transactional marker storage (current driver: %s)", db.Driver)
	}
	return db.withSerializedConnectionFor(ctx, WorkloadArchive, func(boundary context.Context, connection *sql.DB) error {
		var options *sql.TxOptions
		if db.Driver == "pgx" {
			options = &sql.TxOptions{Isolation: sql.LevelSerializable}
		}
		tx, err := connection.BeginTx(boundary, options)
		if err != nil {
			return err
		}
		defer tx.Rollback()

		check := formatSQL("SELECT COUNT(*),COALESCE(MIN(id),0),COALESCE(MAX(id),0) FROM markers WHERE zoom=0 AND trackID=%s", placeholder(db.Driver, 1))
		removed := make([]Marker, len(points))
		for index, point := range points {
			removed[index] = point.Duplicate
		}
		var earliest [2]int64
		for index, markers := range [][]Marker{expected, removed} {
			expectedFirst, expectedLast := markers[0].ID, markers[0].ID
			for _, marker := range markers {
				expectedFirst, expectedLast = min(expectedFirst, marker.ID), max(expectedLast, marker.ID)
			}
			track := [2]string{canonical, duplicate}[index]
			var count int
			var first, last int64
			if err := tx.QueryRowContext(boundary, check, track).Scan(&count, &first, &last); err != nil {
				return err
			}
			if count != len(markers) || first != expectedFirst || last != expectedLast {
				return fmt.Errorf("track %s changed during Safecast merge preparation", track)
			}
			earliest[index] = first
		}
		if earliest[0] >= earliest[1] {
			return fmt.Errorf("track %s was imported before %s", duplicate, canonical)
		}

		save := func(groups ...environmentRecordGroup) error {
			query, args, err := db.environmentGroupsQuery(groups)
			if err != nil {
				return err
			}
			_, err = tx.ExecContext(boundary, query, args...)
			return err
		}
		for start := 0; start < len(points); start += 128 {
			var evidence, recovered, cards []EnvironmentRecord
			for _, point := range points[start:min(start+128, len(points))] {
				evidence = append(evidence, EnvironmentRecord{Key: EnvironmentMarkerKey(point.Duplicate), Payload: point})
				if point.Moved != nil {
					card := environment.AltitudeForMarker(point.Details, nil)
					cards = append(cards, EnvironmentRecord{Key: MarkerCardKey(*point.Moved), Payload: card})
				}
				if point.Card != nil {
					cards = append(cards, EnvironmentRecord{Key: MarkerCardKey(point.Canonical), Payload: point.Card})
				}
				if point.Recovered != nil {
					recovered = append(recovered, EnvironmentRecord{Key: EnvironmentMarkerKey(point.Canonical), Payload: point.Recovered})
				}
			}
			if err := save(environmentRecordGroup{"safecast-merged-measurement", evidence}, environmentRecordGroup{"recovered-original", recovered}, environmentRecordGroup{MarkerCardTerrainKind, cards}); err != nil {
				return err
			}
		}
		reference := OrbitTrackReference{StorageID: canonical, PublicID: canonical}
		refresh := canonical + ":" + strconv.FormatInt(time.Now().UnixNano(), 10)
		if err := save(
			environmentRecordGroup{trackAliasKind, []EnvironmentRecord{{Key: duplicate, Payload: reference}}},
			environmentRecordGroup{aircraftInputsKind, aircraftInputRevisions(map[string]struct{}{canonical: {}})},
			environmentRecordGroup{"track-refresh", []EnvironmentRecord{{Key: refresh, Payload: 0}}},
		); err != nil {
			return err
		}
		one, two, three := placeholder(db.Driver, 1), placeholder(db.Driver, 2), placeholder(db.Driver, 3)
		authors := formatSQL(`INSERT INTO track_users (track_id,user_id,source)
SELECT %s,user_id,source FROM track_users WHERE track_id=%s ON CONFLICT (track_id,user_id) DO NOTHING`, one, two)
		if _, err := tx.ExecContext(boundary, authors, canonical, duplicate); err != nil {
			return err
		}
		history := formatSQL(`UPDATE import_history SET track_id=%s WHERE track_id=%s`, one, two)
		if _, err := tx.ExecContext(boundary, history, canonical, duplicate); err != nil {
			return err
		}
		if sourceID != "" {
			link := formatSQL(`INSERT INTO import_history (source,source_id,track_id,status,imported_at,message)
VALUES ('safecast',%s,%s,'imported',%s,'verified LOG and KML merge') ON CONFLICT (source,source_id) DO NOTHING`, one, two, three)
			if _, err := tx.ExecContext(boundary, link, sourceID, canonical, time.Now().Unix()); err != nil {
				return err
			}
			var linked string
			if err := tx.QueryRowContext(boundary, formatSQL("SELECT track_id FROM import_history WHERE source='safecast' AND source_id=%s", one), sourceID).Scan(&linked); err != nil {
				return err
			}
			if linked != canonical {
				return fmt.Errorf("Safecast %s is already linked to %s", sourceID, linked)
			}
		}

		four := placeholder(db.Driver, 4)
		move := formatSQL("UPDATE markers SET trackID=%s,date=%s WHERE id=%s AND trackID=%s", one, two, three, four)
		for _, point := range points {
			if point.Moved != nil {
				if err := db.execMarkerChange(boundary, tx, []Marker{point.Duplicate, *point.Moved}, move,
					canonical, point.Moved.Date, point.Moved.ID, duplicate); err != nil {
					return err
				}
			}
		}
		if len(layers) != 0 {
			query := formatSQL("DELETE FROM markers WHERE trackID=%s AND zoom>0", one)
			if err := db.execMarkerChange(boundary, tx, expected, query, canonical); err != nil {
				return err
			}
			if err := db.InsertMarkersBulk(boundary, tx, layers, db.Driver, 1000, nil, WorkloadArchive); err != nil {
				return err
			}
		}

		deleteMarkers := formatSQL("DELETE FROM markers WHERE trackID=%s", one)
		if err := db.execMarkerChange(boundary, tx, removed, deleteMarkers, duplicate); err != nil {
			return err
		}
		if _, err := tx.ExecContext(boundary, formatSQL("DELETE FROM tracks WHERE trackID=%s", one), duplicate); err != nil {
			return err
		}
		return tx.Commit()
	})
}
