package database

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"math"
	"strings"
)

// MarkerHistoryVersion stamps mutations in the same commit as their visible
// effects. Engines without atomic writes continue to use legacy validation.
type MarkerHistoryVersion struct {
	Dataset string
	Head    int64
	Region  int64
}

func (db *Database) markerRevisionSupported() bool {
	return db.Driver == "pgx" || db.Driver == "sqlite" || db.Driver == "chai"
}

func (db *Database) initMarkerRevisions() error {
	if !db.markerRevisionSupported() {
		return nil
	}
	if err := execStatements(db.DB, []string{
		`CREATE TABLE IF NOT EXISTS marker_history_version (singleton INTEGER PRIMARY KEY, dataset TEXT NOT NULL, head BIGINT NOT NULL, all_regions BIGINT NOT NULL)`,
		`CREATE TABLE IF NOT EXISTS marker_region_version (latitude INTEGER NOT NULL, longitude INTEGER NOT NULL, revision BIGINT NOT NULL, PRIMARY KEY (latitude, longitude))`,
	}); err != nil {
		return err
	}
	statement := formatSQL("INSERT INTO marker_history_version (singleton,dataset,head,all_regions) VALUES (1,%s,0,0) ON CONFLICT DO NOTHING", placeholder(db.Driver, 1))
	_, err := db.DB.Exec(statement, rand.Text())
	return err
}

func (db *Database) MarkerHistoryRevision(ctx context.Context, bounds *Bounds) (MarkerHistoryVersion, bool, error) {
	if !db.markerRevisionSupported() {
		return MarkerHistoryVersion{}, false, nil
	}
	var version MarkerHistoryVersion
	statement := "SELECT dataset, head, all_regions FROM marker_history_version WHERE singleton = 1"
	var args []any
	if bounds != nil {
		longitude := markerLongitudePredicate(placeholder(db.Driver, 3), placeholder(db.Driver, 4), bounds.MinLon > bounds.MaxLon)
		longitude = strings.ReplaceAll(longitude, "lon", "longitude")
		statement = formatSQL(`SELECT dataset, head, CASE WHEN COALESCE(c.revision, 0) > all_regions THEN c.revision ELSE all_regions END
FROM marker_history_version CROSS JOIN (SELECT MAX(revision) AS revision FROM marker_region_version
WHERE latitude BETWEEN %s AND %s AND %s) AS c WHERE singleton = 1`,
			placeholder(db.Driver, 1), placeholder(db.Driver, 2), longitude)
		args = []any{markerRevisionCell(bounds.MinLat), markerRevisionCell(bounds.MaxLat),
			markerRevisionCell(bounds.MinLon), markerRevisionCell(bounds.MaxLon)}
	}
	err := db.DB.QueryRowContext(ctx, statement, args...).Scan(&version.Dataset, &version.Head, &version.Region)
	return version, err == nil, err
}

func markerRevisionCell(coordinate float64) int {
	return int(math.Floor(coordinate))
}

func (db *Database) updateMarkerRevision(ctx context.Context, tx *sql.Tx, points []Marker) error {
	return db.advanceMarkerRevisions(markerRevisionCells(points), func(statement string, args ...any) error {
		_, err := tx.ExecContext(ctx, statement, args...)
		return err
	})
}

func (db *Database) advanceMarkerRevisions(cells map[[2]int]struct{}, execute func(string, ...any) error) error {
	if len(cells) == 0 {
		return execute("UPDATE marker_history_version SET head = head + 1, all_regions = head + 1 WHERE singleton = 1")
	}
	if err := execute("UPDATE marker_history_version SET head = head + 1 WHERE singleton = 1"); err != nil {
		return err
	}
	return db.writeMarkerRevisionCells(cells, execute)
}

func (db *Database) writeMarkerRevisionCells(cells map[[2]int]struct{}, execute func(string, ...any) error) error {
	const cellBatchSize = 128
	for len(cells) != 0 {
		next := newPlaceholderGenerator(db.Driver)
		var values []string
		var args []any
		for cell := range cells {
			values = append(values, "("+next()+","+next()+",(SELECT head FROM marker_history_version WHERE singleton = 1))")
			args = append(args, cell[0], cell[1])
			delete(cells, cell)
			if len(values) >= cellBatchSize {
				break
			}
		}
		statement := "INSERT INTO marker_region_version (latitude,longitude,revision) VALUES " + strings.Join(values, ",") +
			" ON CONFLICT (latitude,longitude) DO UPDATE SET revision=excluded.revision"
		if err := execute(statement, args...); err != nil {
			return err
		}
	}
	return nil
}

func markerRevisionCells(points []Marker) map[[2]int]struct{} {
	cells := make(map[[2]int]struct{})
	addMarkerRevisionCells(cells, points)
	return cells
}

func addMarkerRevisionCells(cells map[[2]int]struct{}, points []Marker) {
	for _, point := range points {
		cells[[2]int{markerRevisionCell(point.Lat), markerRevisionCell(point.Lon)}] = struct{}{}
	}
}

// execMarkerTrackRowsChange stamps the locations actually touched by SQL.
func (db *Database) execMarkerTrackRowsChange(ctx context.Context, executor sqlExecutor, statement string, args ...any) error {
	if db.Driver != "pgx" && db.Driver != "sqlite" {
		return db.execMarkerChange(ctx, executor, nil, statement, args...)
	}
	return db.withMarkerChangeTransaction(ctx, executor, func(boundary context.Context, tx *sql.Tx) error {
		query := strings.TrimSuffix(strings.TrimSpace(statement), ";") + " RETURNING lat, lon"
		cells, err := markerCellsFromQuery(boundary, tx, query, args...)
		if err != nil || len(cells) == 0 {
			return err
		}
		return db.advanceMarkerRevisions(cells, func(statement string, args ...any) error {
			_, err := tx.ExecContext(boundary, statement, args...)
			return err
		})
	})
}

// Classification depends on track locations at the revision boundary.
// Acquiring the history row before the lookup orders it with marker inserts.
func (db *Database) execMarkerTrackDetailsChange(ctx context.Context, executor sqlExecutor, tracks []string, statement string, args ...any) error {
	if !db.markerRevisionSupported() {
		_, err := executor.ExecContext(ctx, statement, args...)
		return err
	}
	return db.withMarkerChangeTransaction(ctx, executor, func(boundary context.Context, tx *sql.Tx) error {
		result, err := tx.ExecContext(boundary, statement, args...)
		if err != nil {
			return err
		}
		if count, err := result.RowsAffected(); err == nil && count == 0 {
			return nil
		}
		execute := func(statement string, args ...any) error {
			_, err := tx.ExecContext(boundary, statement, args...)
			return err
		}
		if err := execute("UPDATE marker_history_version SET head = head + 1 WHERE singleton = 1"); err != nil {
			return err
		}
		next := newPlaceholderGenerator(db.Driver)
		placeholders := make([]string, len(tracks))
		parameters := make([]any, len(tracks))
		for index, track := range tracks {
			placeholders[index], parameters[index] = next(), track
		}
		query := "SELECT DISTINCT lat,lon FROM markers WHERE trackID IN (" + strings.Join(placeholders, ",") + ")"
		cells, err := markerCellsFromQuery(boundary, tx, query, parameters...)
		if err != nil {
			return err
		}
		return db.writeMarkerRevisionCells(cells, execute)
	})
}

func markerCellsFromQuery(ctx context.Context, tx *sql.Tx, statement string, args ...any) (map[[2]int]struct{}, error) {
	rows, err := tx.QueryContext(ctx, statement, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cells := make(map[[2]int]struct{})
	for rows.Next() {
		var lat, lon float64
		if err := rows.Scan(&lat, &lon); err != nil {
			return nil, err
		}
		cells[[2]int{markerRevisionCell(lat), markerRevisionCell(lon)}] = struct{}{}
	}
	return cells, rows.Err()
}

// execMarkerChange preserves the existing serialization lane and advances
// the revision only when the SQL statement actually modified rows.
func (db *Database) execMarkerChange(ctx context.Context, executor sqlExecutor, points []Marker, statement string, args ...any) error {
	if !db.markerRevisionSupported() {
		_, err := executor.ExecContext(ctx, statement, args...)
		return err
	}
	execute := func(boundary context.Context, tx *sql.Tx) error {
		result, err := tx.ExecContext(boundary, statement, args...)
		if err != nil {
			return err
		}
		count, countErr := result.RowsAffected()
		if countErr == nil && count == 0 {
			return nil
		}
		return db.updateMarkerRevision(boundary, tx, points)
	}
	return db.withMarkerChangeTransaction(ctx, executor, execute)
}

func (db *Database) withMarkerChangeTransaction(ctx context.Context, executor sqlExecutor, execute func(context.Context, *sql.Tx) error) error {
	withTransaction := func(boundary context.Context, conn *sql.DB) error {
		tx, err := conn.BeginTx(boundary, nil)
		if err != nil {
			return err
		}
		defer tx.Rollback()
		if err := execute(boundary, tx); err != nil {
			return err
		}
		return tx.Commit()
	}
	switch executor := executor.(type) {
	case *sql.Tx:
		return execute(ctx, executor)
	case *sql.DB:
		return withTransaction(ctx, executor)
	case serializedExecutor:
		return db.withSerializedConnectionFor(ctx, executor.lane, withTransaction)
	default:
		return errors.New("marker revision requires a transactional SQL executor")
	}
}
