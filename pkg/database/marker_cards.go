package database

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/matveynator/chicha-isotope-map/pkg/environment"
	"github.com/matveynator/chicha-isotope-map/pkg/profiler"
)

const MarkerCardTerrainKind = "marker-card-terrain"
const MarkerCardWeatherKind = "marker-card-weather"

// The zoom layers retain the selected raw point's measurement fields but
// assign a different row ID. Both layers therefore look up the same card.
func MarkerCardKey(marker Marker) string {
	if marker.RealtimeSource {
		return EnvironmentMarkerKey(marker)
	}
	var fields [48]byte
	key := binary.BigEndian.AppendUint64(fields[:0], uint64(marker.Date)) // #nosec G115 -- use the timestamp's bit representation for identity.
	for _, number := range [5]float64{marker.Lat, marker.Lon, marker.DoseRate, marker.CountRate, marker.Speed} {
		key = binary.BigEndian.AppendUint64(key, math.Float64bits(number+0))
	}
	digest := sha256.New()
	_, _ = digest.Write([]byte(marker.TrackID))
	_, _ = digest.Write(key)
	var checksum [sha256.Size]byte
	var encoded [sha256.Size * 2]byte
	hex.Encode(encoded[:], digest.Sum(checksum[:0]))
	return string(encoded[:])
}

// LoadMarkerCards attaches stored readings to the page before it can reach
// the browser from the independently written terrain and weather projections.
func (db *Database) LoadMarkerCards(ctx context.Context, markers []Marker) error {
	return db.loadMarkerCards(ctx, markers, nil, "")
}

func (db *Database) loadMarkerCards(ctx context.Context, markers []Marker, cache *MarkerCardCache, revision string) error {
	if len(markers) == 0 {
		return nil
	}
	keys := make([]string, len(markers))
	unique := make([]string, 0, len(markers))
	seen := make(map[string]struct{}, len(markers))
	for index, marker := range markers {
		if marker.Transport == OrbitTransport && !marker.SpaceTrack {
			if marker.AltitudeValid {
				recorded := marker.Altitude
				markers[index].PopupAltitude = &environment.MarkerAltitude{Recorded: &recorded}
			}
			continue
		}
		key := MarkerCardKey(marker)
		keys[index] = key
		if _, found := seen[key]; !found {
			seen[key] = struct{}{}
			unique = append(unique, key)
		}
	}
	if len(unique) == 0 {
		return nil
	}
	payloads := make(map[string]markerCardPayload)
	if cache != nil {
		reply := cache.lookup(revision, unique, ctx.Done())
		if reply.hits != nil {
			payloads = reply.hits
		}
		uncached := unique[:0]
		for _, key := range unique {
			if _, ok := payloads[key]; !ok {
				uncached = append(uncached, key)
			}
		}
		profiler.CountSize(ctx, "markers/card-cache-hits", int64(len(unique)-len(uncached)))
		profiler.CountSize(ctx, "markers/card-cache-misses", int64(len(uncached)))
		if profiler.Enabled(ctx) {
			profiler.CountSize(ctx, "markers/card-cache-bytes", int64(reply.bytes))
			profiler.CountSize(ctx, "markers/card-cache-entries", int64(reply.entries))
			profiler.Count(ctx, "markers/card-cache-evictions", reply.evictions)
			profiler.Count(ctx, "markers/card-budget-bytes", markerCardCacheBytes)
		}
		unique = uncached
	}
	profiling := profiler.Enabled(ctx)
	var cardRows uint64
	if profiling {
		profiler.CountSize(ctx, "markers/card-keys", int64(len(unique)))
		defer func() { profiler.Count(ctx, "markers/card-rows", cardRows) }()
	}
	err := db.readEnvironmentRecords(ctx, []string{MarkerCardTerrainKind, MarkerCardWeatherKind}, unique, WorkloadWebRead, func(kind, key, payload string) {
		if profiling {
			cardRows++
		}
		card := payloads[key]
		if kind == MarkerCardWeatherKind {
			if card.weather == "" {
				card.weather = payload
			}
		} else if card.terrain == "" {
			card.terrain = payload
		}
		payloads[key] = card
	})
	if err != nil {
		return err
	}
	for index, key := range keys {
		card, found := payloads[key]
		if !found || (card.terrain == "" && card.weather == "") {
			continue
		}
		altitude := new(environment.MarkerAltitude)
		if card.terrain != "" {
			if err := json.Unmarshal([]byte(card.terrain), altitude); err != nil {
				return err
			}
		}
		if card.weather != "" {
			if err := json.Unmarshal([]byte(card.weather), altitude); err != nil {
				return err
			}
		}
		if altitude.AirTemperature != nil {
			altitude.DeviceTemperature = nil
		}
		markers[index].PopupAltitude = altitude
	}
	if cache != nil && len(unique) != 0 {
		entries := make([]markerCardCacheEntry, 0, len(unique))
		for _, key := range unique {
			entries = append(entries, markerCardCacheEntry{markerCardCacheKey{revision, key}, payloads[key]})
		}
		cache.store(entries, ctx.Done())
	}
	return nil
}

type MarkerCardTiming struct {
	Query    time.Duration
	FirstRow time.Duration
	Page     time.Duration
	Cards    time.Duration
}

// StreamMarkerCards uses bounded keyset pages. Each cursor closes before its
// card lookup, so concurrent streams cannot hold all available connections
// while waiting for a second query.
func (db *Database) StreamMarkerCards(ctx context.Context, track string, zoom int, bounds Bounds, speeds []SpeedRange, aircraft AircraftSelection, timing ...chan<- MarkerCardTiming) (<-chan Marker, <-chan error) {
	return db.streamMarkerCards(ctx, track, zoom, bounds, speeds, aircraft, RegionMarkerRead{}, timing...)
}

type MarkerCardPosition struct {
	Date int64
	ID   int64
}

func (db *Database) StreamMarkerCardsAfter(ctx context.Context, zoom int, bounds Bounds, speeds []SpeedRange, aircraft AircraftSelection, after MarkerCardPosition, timing ...chan<- MarkerCardTiming) (<-chan Marker, <-chan error) {
	return db.streamMarkerCards(ctx, "", zoom, bounds, speeds, aircraft, RegionMarkerRead{After: &after}, timing...)
}

// RegionMarkerRead configures the historical delivery scan. SelectPage owns its
// page for the duration of the call and runs on the sole delivery worker.
type RegionMarkerRead struct {
	After            *MarkerCardPosition
	DateFrom, DateTo int64
	PageSize         int
	Prefetch         int
	SQLCellZoom      int
	ObservePage      func([]Marker)
	SelectPage       func([]Marker) []Marker
	Complete         func()
	CardCache        *MarkerCardCache
	CardRevision     string
	CachedCandidates []Marker
}

func (db *Database) StreamRegionMarkerCards(ctx context.Context, zoom int, bounds Bounds, speeds []SpeedRange, aircraft AircraftSelection, read RegionMarkerRead, timing ...chan<- MarkerCardTiming) (<-chan Marker, <-chan error) {
	return db.streamMarkerCards(ctx, "", zoom, bounds, speeds, aircraft, read, timing...)
}

type MarkerRegionSummary struct {
	TrackCount   int   `json:"trackCount"`
	MinTs        int64 `json:"minTs"`
	MaxTs        int64 `json:"maxTs"`
	VisibleCount int   `json:"visibleCount"`
	VisibleMinTs int64 `json:"visibleMinTs"`
	VisibleMaxTs int64 `json:"visibleMaxTs"`
}

// ReadMarkerRegionSummary reduces statistics in SQL. Go still normalizes
// distinct track labels so the slider follows the legacy Unicode rules.
func (db *Database) ReadMarkerRegionSummary(ctx context.Context, zoom int, bounds Bounds, speeds []SpeedRange, aircraft AircraftSelection, visible *Bounds) (MarkerRegionSummary, error) {
	where, args := db.markerCardSelection("", zoom, bounds, speeds, aircraft)
	visiblePredicate := "1=0"
	if visible != nil {
		next := func(offset int) string { return placeholder(db.Driver, len(args)+offset) }
		visiblePredicate = "lat BETWEEN " + next(1) + " AND " + next(2) + " AND " + markerLongitudePredicate(next(3), next(4), visible.MinLon > visible.MaxLon)
		// Anonymous placeholders are bound in textual order.
		visibleArgs := []any{visible.MinLat, visible.MaxLat, visible.MinLon, visible.MaxLon}
		if placeholder(db.Driver, 1) == "?" {
			args = append(visibleArgs, args...)
		} else {
			args = append(args, visibleArgs...)
		}
	}
	trackColumn := "trackID"
	if db.Driver == "pgx" {
		trackColumn = `trackID COLLATE "C" AS trackID`
	}
	query := formatSQL(`SELECT trackID, MIN(CASE WHEN date > 0 THEN date END),
		MAX(CASE WHEN date > 0 THEN date END), COUNT(visible_date),
		MIN(visible_date), MAX(visible_date)
		FROM (SELECT %s,date,CASE WHEN date > 0 AND (%s)
		THEN date END AS visible_date FROM markers WHERE %s) AS region
		GROUP BY trackID`, trackColumn, visiblePredicate, where)
	started := time.Now()
	rows, err := db.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return MarkerRegionSummary{}, fmt.Errorf("query marker summary: %w", err)
	}
	defer rows.Close()
	var summary MarkerRegionSummary
	tracks := make(map[string]struct{})
	var count uint64
	defer func() {
		profiler.Stage(ctx, "markers/sql-summary-query", started, time.Since(started))
		profiler.Count(ctx, "markers/sql-summary-rows-read", count)
	}()
	for rows.Next() {
		var track string
		var first, last, visibleFirst, visibleLast sql.NullInt64
		var visibleCount int
		if err := rows.Scan(&track, &first, &last, &visibleCount, &visibleFirst, &visibleLast); err != nil {
			return MarkerRegionSummary{}, fmt.Errorf("scan marker summary: %w", err)
		}
		count++
		track = strings.TrimSpace(track)
		if track != "" && !strings.HasPrefix(track, "live:") {
			tracks[track] = struct{}{}
		}
		if first.Valid && (summary.MinTs == 0 || first.Int64 < summary.MinTs) {
			summary.MinTs = first.Int64
		}
		summary.MaxTs = max(summary.MaxTs, last.Int64)
		summary.VisibleCount += visibleCount
		if visibleFirst.Valid && (summary.VisibleMinTs == 0 || visibleFirst.Int64 < summary.VisibleMinTs) {
			summary.VisibleMinTs = visibleFirst.Int64
		}
		summary.VisibleMaxTs = max(summary.VisibleMaxTs, visibleLast.Int64)
	}
	summary.TrackCount = len(tracks)
	return summary, rows.Err()
}

func (db *Database) markerCardSelection(track string, zoom int, bounds Bounds, speeds []SpeedRange, aircraft AircraftSelection) (string, []any) {
	next := newPlaceholderGenerator(db.Driver)
	var where strings.Builder
	where.WriteString("zoom = " + next() + " AND lat BETWEEN " + next() + " AND " + next() + " AND " + markerLongitudePredicate(next(), next(), bounds.MinLon > bounds.MaxLon))
	args := []any{zoom, bounds.MinLat, bounds.MaxLat, bounds.MinLon, bounds.MaxLon}
	if track != "" {
		where.WriteString(" AND trackID = " + next())
		args = append(args, track)
	}
	appendMarkerSpeedFilter(&where, &args, speeds, db.Driver, []AircraftSelection{aircraft}, track == "" && wideMarkerViewport(bounds.MinLat, bounds.MinLon, bounds.MaxLat, bounds.MaxLon))
	return where.String(), args
}

// Each SQL page is complete before its card query begins. This keeps the
// delivery pipeline bounded even when PostgreSQL and the browser run at
// different rates.
func (db *Database) streamMarkerCards(ctx context.Context, track string, zoom int, bounds Bounds, speeds []SpeedRange, aircraft AircraftSelection, read RegionMarkerRead, timing ...chan<- MarkerCardTiming) (<-chan Marker, <-chan error) {
	out := make(chan Marker)
	failures := make(chan error, 1)
	go func() {
		defer close(out)
		defer close(failures)
		if read.Complete != nil {
			defer read.Complete()
		}
		where, args := db.markerCardSelection(track, zoom, bounds, speeds, aircraft)
		if read.DateFrom != 0 {
			where += " AND date >= " + placeholder(db.Driver, len(args)+1)
			args = append(args, read.DateFrom)
		}
		if read.DateTo != 0 {
			where += " AND date <= " + placeholder(db.Driver, len(args)+1)
			args = append(args, read.DateTo)
		}
		const firstPageSize = 32
		nextPageSize := read.PageSize
		if nextPageSize == 0 {
			nextPageSize = 256
		}
		orbital := track != "" || aircraft == AircraftInclude || aircraft == AircraftOrbit || aircraft == AircraftFlightAndOrbit
		columns := "id,doseRate,date,lon,lat,countRate,zoom,speed,trackID,COALESCE(device_name, '') AS device_name"
		if orbital {
			columns += `, CASE WHEN transport='orbit' THEN 1 WHEN (` + spaceTrackPredicate(db.Driver, false) + `) THEN 2 ELSE 0 END AS orbital,
				CASE WHEN transport='orbit' THEN altitude END AS orbit_height,
				CASE WHEN transport='orbit' THEN COALESCE(detector,'') ELSE '' END AS orbit_detector`
		}
		base := formatSQL("SELECT %s FROM markers WHERE %s", columns, where)
		cursor := formatSQL(" AND (date > %s OR (date = %s AND id > %s))",
			placeholder(db.Driver, len(args)+1), placeholder(db.Driver, len(args)+2), placeholder(db.Driver, len(args)+3))
		if db.Driver == "pgx" || db.Driver == "sqlite" {
			cursor = formatSQL(" AND (date,id) > (%s,%s)", placeholder(db.Driver, len(args)+1), placeholder(db.Driver, len(args)+2))
		}
		firstQuery := base + " ORDER BY date, id LIMIT 32"
		firstAfterQuery := base + cursor + " ORDER BY date,id LIMIT 32"
		nextQuery := base + cursor + formatSQL(" ORDER BY date,id LIMIT %d", nextPageSize)
		ranked := db.Driver == "pgx" && read.SQLCellZoom > 0
		if ranked {
			nextQuery = rankMarkerPage(nextQuery, read.SQLCellZoom, orbital)
		}
		var sample *MarkerCardTiming
		if len(timing) > 0 && timing[0] != nil {
			sample = &MarkerCardTiming{}
		}
		profiling := profiler.Enabled(ctx)
		after := read.After
		nextArgs := append(make([]any, 0, len(args)+3), args...)
		var scanTarget Marker
		initial := true
		readPage := func(page []Marker, firstSample *MarkerCardTiming) ([]Marker, int, error) {
			query, pageArgs, size := firstQuery, args, firstPageSize
			useRank := after != nil && ranked && !initial
			if after != nil {
				query, size = nextQuery, nextPageSize
				if initial {
					query, size = firstAfterQuery, firstPageSize
				}
				pageArgs = append(nextArgs[:len(args)], after.Date, after.ID)
				if db.Driver != "pgx" && db.Driver != "sqlite" {
					pageArgs = append(nextArgs[:len(args)], after.Date, after.Date, after.ID)
				}
			}
			if cap(page) < size {
				page = make([]Marker, 0, size)
			}
			started := time.Now()
			page, sourceRows, last, err := db.markerCardPage(ctx, query, pageArgs, page, &scanTarget, useRank, orbital, firstSample)
			if profiling {
				stage := "markers/sql-next-page"
				if initial {
					stage = "markers/sql-initial-page"
				}
				profiler.Stage(ctx, stage, started, time.Since(started))
				profiler.CountSize(ctx, "markers/sql-rows-read", int64(len(page)))
				profiler.CountSize(ctx, "markers/sql-page-candidates", int64(sourceRows))
			}
			initial = false
			after = &last
			return page, size - sourceRows, err
		}
		deliver := func(page []Marker, pageTiming *MarkerCardTiming) error {
			var started time.Time
			stage := func(name string, work func()) {
				if profiling {
					started = time.Now()
				}
				work()
				if profiling {
					profiler.Stage(ctx, name, started, time.Since(started))
				}
			}
			if read.ObservePage != nil {
				stage("markers/summary-compute", func() { read.ObservePage(page) })
			}
			if read.SelectPage != nil {
				stage("markers/cell-compute", func() { page = read.SelectPage(page) })
			}
			if profiling || pageTiming != nil {
				started = time.Now()
			}
			err := db.loadMarkerCards(ctx, page, read.CardCache, read.CardRevision)
			if profiling || pageTiming != nil {
				elapsed := time.Since(started)
				profiler.Stage(ctx, "markers/cards-page", started, elapsed)
				if pageTiming != nil {
					pageTiming.Cards = elapsed
					select {
					case timing[0] <- *pageTiming:
					default:
					}
				}
			}
			if err != nil {
				return err
			}
			if profiling {
				started = time.Now()
			}
			for _, marker := range page {
				select {
				case out <- marker:
				case <-ctx.Done():
					return ctx.Err()
				}
			}
			if profiling {
				profiler.Stage(ctx, "markers/row-channel", started, time.Since(started))
			}
			return nil
		}
		if read.CachedCandidates != nil {
			size := firstPageSize
			for len(read.CachedCandidates) != 0 {
				count := min(size, len(read.CachedCandidates))
				if err := deliver(read.CachedCandidates[:count], sample); err != nil {
					failures <- err
					return
				}
				read.CachedCandidates = read.CachedCandidates[count:]
				sample = nil
				size = nextPageSize
			}
			return
		}
		// The initial page is delivered before starting speculative reads.
		page, remaining, err := readPage(nil, sample)
		if err == nil {
			err = deliver(page, sample)
		}
		if err != nil {
			failures <- err
			return
		}
		if remaining != 0 {
			return
		}
		if read.Prefetch > 0 {
			err = deliverPrefetchedMarkerPages(ctx.Done(), min(read.Prefetch, 2), readPage, deliver)
			if err != nil {
				failures <- err
			}
			return
		}
		for remaining == 0 {
			clear(page)
			page, remaining, err = readPage(page[:0], nil)
			if err == nil {
				err = deliver(page, nil)
			}
			if err != nil {
				failures <- err
				return
			}
		}
	}()
	return out, failures
}

func deliverPrefetchedMarkerPages(stop <-chan struct{}, depth int, read func([]Marker, *MarkerCardTiming) ([]Marker, int, error), deliver func([]Marker, *MarkerCardTiming) error) error {
	type batch struct {
		markers []Marker
		err     error
	}
	pages := make(chan batch, depth)
	slots := make(chan struct{}, depth)
	finished := make(chan struct{})
	defer close(finished)
	go func() {
		defer close(pages)
		for {
			select {
			case <-stop:
				return
			case <-finished:
				return
			case slots <- struct{}{}:
			}
			page, remaining, err := read(nil, nil)
			select {
			case <-stop:
				return
			case <-finished:
				return
			case pages <- batch{page, err}:
			}
			if remaining != 0 || err != nil {
				return
			}
		}
	}()
	for page := range pages {
		<-slots
		if page.err != nil {
			return page.err
		}
		if err := deliver(page.markers, nil); err != nil {
			return err
		}
	}
	return nil
}

// A record in the full ordered stream must also set a record on its page.
// Carry the original keyset boundary even if the last row is discarded.
func rankMarkerPage(pageQuery string, zoom int, orbital bool) string {
	extraColumns := ""
	if orbital {
		extraColumns = ",orbital,orbit_height,orbit_detector"
	}
	scale := int64(1) << min(zoom, 20)
	return formatSQL(`WITH page AS MATERIALIZED (%s), ranked AS (
		SELECT page.*, ROW_NUMBER() OVER (PARTITION BY trunc(lat*%d),trunc(lon*%d)
			ORDER BY doseRate DESC,date DESC,trackID COLLATE "C",id) AS strength,
			trunc(lat*%d) AS lat_cell,trunc(lon*%d) AS lon_cell
		FROM page
	), records AS (
		SELECT ranked.*,MIN(strength) OVER (PARTITION BY lat_cell,lon_cell ORDER BY date,id
			ROWS BETWEEN UNBOUNDED PRECEDING AND 1 PRECEDING) AS previous
		FROM ranked
	), boundary AS (SELECT date,id,COUNT(*) OVER () AS source_count FROM page ORDER BY date DESC,id DESC LIMIT 1)
	SELECT records.id,doseRate,records.date,lon,lat,countRate,zoom,speed,trackID,device_name%s,
		boundary.date,boundary.id,boundary.source_count
	FROM records CROSS JOIN boundary WHERE previous IS NULL OR strength < previous ORDER BY records.date,records.id`,
		pageQuery, scale, scale, scale, scale, extraColumns)
}

func (db *Database) markerCardPage(ctx context.Context, query string, args []any, page []Marker, marker *Marker, ranked, includeOrbit bool, timing *MarkerCardTiming) ([]Marker, int, MarkerCardPosition, error) {
	var started time.Time
	if timing != nil {
		started = time.Now()
	}
	rows, err := db.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, 0, MarkerCardPosition{}, fmt.Errorf("query marker cards: %w", err)
	}
	defer rows.Close()
	if timing != nil {
		timing.Query = time.Since(started)
	}
	var last MarkerCardPosition
	var sourceRows int
	var orbital int
	var altitude sql.NullFloat64
	destinations := []any{&marker.ID, &marker.DoseRate, &marker.Date, &marker.Lon, &marker.Lat,
		&marker.CountRate, &marker.Zoom, &marker.Speed, &marker.TrackID, &marker.DeviceName}
	if includeOrbit {
		destinations = append(destinations, &orbital, &altitude, &marker.Detector)
	}
	if ranked {
		destinations = append(destinations, &last.Date, &last.ID, &sourceRows)
	}
	for rows.Next() {
		if err := rows.Scan(destinations...); err != nil {
			return nil, 0, MarkerCardPosition{}, fmt.Errorf("scan marker card: %w", err)
		}
		if includeOrbit {
			marker.Transport, marker.TrackType = "", ""
			marker.SpaceTrack = orbital == 2
			marker.Altitude, marker.AltitudeValid = altitude.Float64, altitude.Valid
			if orbital != 0 {
				marker.Transport, marker.TrackType = OrbitTransport, "plane"
			}
			if marker.SpaceTrack {
				marker.TrackType = OrbitTransport
			}
		}
		if timing != nil && len(page) == 0 {
			timing.FirstRow = time.Since(started)
		}
		page = append(page, *marker)
	}
	if timing != nil {
		timing.Page = time.Since(started)
	}
	if !ranked {
		sourceRows = len(page)
		if sourceRows != 0 {
			last = MarkerCardPosition{Date: marker.Date, ID: marker.ID}
		}
	}
	return page, sourceRows, last, rows.Err()
}
