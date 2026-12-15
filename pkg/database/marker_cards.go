package database

import (
	"context"
	"crypto/sha256"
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
	if len(markers) == 0 {
		return nil
	}
	keys := make([]string, len(markers))
	unique := make([]string, 0, len(markers))
	seen := make(map[string]struct{}, len(markers))
	for index, marker := range markers {
		key := MarkerCardKey(marker)
		keys[index] = key
		if _, found := seen[key]; !found {
			seen[key] = struct{}{}
			unique = append(unique, key)
		}
	}
	type cardPayloads struct {
		terrain  string
		weather  string
		altitude *environment.MarkerAltitude
	}
	payloads := make(map[string]cardPayloads, len(keys))
	profiling := profiler.Enabled(ctx)
	var cardRows uint64
	if profiling {
		profiler.Count(ctx, "markers/card-keys", uint64(len(unique)))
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
		if card.altitude != nil {
			markers[index].PopupAltitude = card.altitude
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
		card.altitude = altitude
		payloads[key] = card
		markers[index].PopupAltitude = altitude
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
	return db.streamMarkerCards(ctx, track, zoom, bounds, speeds, aircraft, nil, 0, 0, timing...)
}

type MarkerCardPosition struct {
	Date int64
	ID   int64
}

func (db *Database) StreamMarkerCardsAfter(ctx context.Context, zoom int, bounds Bounds, speeds []SpeedRange, aircraft AircraftSelection, after MarkerCardPosition, timing ...chan<- MarkerCardTiming) (<-chan Marker, <-chan error) {
	return db.streamMarkerCards(ctx, "", zoom, bounds, speeds, aircraft, &after, 0, 0, timing...)
}

// StreamRegionMarkerCards leaves dates outside the display window in the
// stream for the summary, while loading cards only for displayed readings.
func (db *Database) StreamRegionMarkerCards(ctx context.Context, zoom int, bounds Bounds, speeds []SpeedRange, aircraft AircraftSelection, after *MarkerCardPosition, dateFrom, dateTo int64, timing ...chan<- MarkerCardTiming) (<-chan Marker, <-chan error) {
	return db.streamMarkerCards(ctx, "", zoom, bounds, speeds, aircraft, after, dateFrom, dateTo, timing...)
}

func (db *Database) loadMarkerCardsInWindow(ctx context.Context, page []Marker, dateFrom, dateTo int64) error {
	if dateFrom == 0 && dateTo == 0 {
		return db.LoadMarkerCards(ctx, page)
	}
	first, last := len(page), len(page)
	for index, marker := range page {
		if dateTo != 0 && marker.Date > dateTo {
			last = index
			break
		}
		if first == len(page) && (dateFrom == 0 || marker.Date >= dateFrom) {
			first = index
		}
	}
	if first >= last {
		return nil
	}
	return db.LoadMarkerCards(ctx, page[first:last])
}

// StreamMarkerSummary projects just the fields the legacy date and track
// summary needs. It does not read or decode measurement cards.
func (db *Database) StreamMarkerSummary(ctx context.Context, zoom int, bounds Bounds, speeds []SpeedRange, aircraft AircraftSelection) (<-chan Marker, <-chan error) {
	out := make(chan Marker, 64)
	failures := make(chan error, 1)
	go func() {
		defer close(out)
		defer close(failures)
		where, args := db.markerCardSelection("", zoom, bounds, speeds, aircraft)
		started := time.Now()
		rows, err := db.DB.QueryContext(ctx, "SELECT date,lon,lat,trackID FROM markers WHERE "+where, args...)
		profiler.Stage(ctx, "markers/sql-summary-query", started, time.Since(started))
		if err != nil {
			failures <- fmt.Errorf("query marker summary: %w", err)
			return
		}
		defer rows.Close()
		var sqlRead, channelWait time.Duration
		var count uint64
		defer func() {
			profiler.Stage(ctx, "markers/sql-summary-scan", started, sqlRead)
			profiler.Stage(ctx, "markers/summary-channel", started, channelWait)
			profiler.Count(ctx, "markers/sql-summary-rows-read", count)
		}()
		profiling := profiler.Enabled(ctx)
		for {
			var step time.Time
			if profiling {
				step = time.Now()
			}
			if !rows.Next() {
				if profiling {
					sqlRead += time.Since(step)
				}
				break
			}
			var marker Marker
			if err := rows.Scan(&marker.Date, &marker.Lon, &marker.Lat, &marker.TrackID); err != nil {
				failures <- fmt.Errorf("scan marker summary: %w", err)
				return
			}
			if profiling {
				sqlRead += time.Since(step)
				step = time.Now()
				count++
			}
			select {
			case out <- marker:
			case <-ctx.Done():
				return
			}
			if profiling {
				channelWait += time.Since(step)
			}
		}
		if err := rows.Err(); err != nil {
			failures <- err
		}
	}()
	return out, failures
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

func (db *Database) streamMarkerCards(ctx context.Context, track string, zoom int, bounds Bounds, speeds []SpeedRange, aircraft AircraftSelection, after *MarkerCardPosition, dateFrom, dateTo int64, timing ...chan<- MarkerCardTiming) (<-chan Marker, <-chan error) {
	out := make(chan Marker)
	failures := make(chan error, 1)
	go func() {
		defer close(out)
		defer close(failures)
		where, args := db.markerCardSelection(track, zoom, bounds, speeds, aircraft)
		// Resumed regions compute their full slider summary separately. The
		// delivery query can skip rows outside the selected dates entirely.
		if after != nil {
			if dateFrom != 0 {
				where += " AND date >= " + placeholder(db.Driver, len(args)+1)
				args = append(args, dateFrom)
			}
			if dateTo != 0 {
				where += " AND date <= " + placeholder(db.Driver, len(args)+1)
				args = append(args, dateTo)
			}
		}
		base := "SELECT id,doseRate,date,lon,lat,countRate,zoom,speed,trackID,COALESCE(device_name, '') FROM markers WHERE " + where
		query := base + " ORDER BY date, id LIMIT 32"
		pageArgs := args
		pageSize := 32
		const nextPageSize = 256
		nextPage := formatSQL("%s AND (date > %s OR (date = %s AND id > %s)) ORDER BY date, id LIMIT %d",
			base, placeholder(db.Driver, len(args)+1), placeholder(db.Driver, len(args)+2), placeholder(db.Driver, len(args)+3), nextPageSize)
		if after != nil {
			query, pageSize = nextPage, nextPageSize
			pageArgs = append(args, after.Date, after.Date, after.ID)
		}
		var sample *MarkerCardTiming
		if len(timing) > 0 && timing[0] != nil {
			sample = &MarkerCardTiming{}
		}
		// Rows are sent by value. The scan destination and page stay with
		// the producer and can be reused after the last row is delivered.
		var scanTarget Marker
		page := make([]Marker, 0, pageSize)
		profiling := profiler.Enabled(ctx)
		firstPage := true
		for {
			var pageStarted time.Time
			if profiling {
				pageStarted = time.Now()
			}
			var err error
			page, err = db.markerCardPage(ctx, query, pageArgs, page, &scanTarget, sample)
			if profiling {
				stage := "markers/sql-next-page"
				if firstPage {
					stage = "markers/sql-initial-page"
				}
				profiler.Stage(ctx, stage, pageStarted, time.Since(pageStarted))
				profiler.Count(ctx, "markers/sql-rows-read", uint64(len(page)))
			}
			firstPage = false
			if err == nil {
				var cardsStarted time.Time
				if profiling || sample != nil {
					cardsStarted = time.Now()
				}
				err = db.loadMarkerCardsInWindow(ctx, page, dateFrom, dateTo)
				if !cardsStarted.IsZero() {
					elapsed := time.Since(cardsStarted)
					profiler.Stage(ctx, "markers/cards-page", cardsStarted, elapsed)
					if sample != nil {
						sample.Cards = elapsed
						select {
						case timing[0] <- *sample:
						default:
						}
						sample = nil
					}
				}
			}
			if err != nil {
				failures <- err
				return
			}
			var sendStarted time.Time
			if profiling {
				sendStarted = time.Now()
			}
			for _, marker := range page {
				select {
				case out <- marker:
				case <-ctx.Done():
					return
				}
			}
			if profiling {
				profiler.Stage(ctx, "markers/row-channel", sendStarted, time.Since(sendStarted))
			}
			if len(page) < pageSize {
				return
			}
			last := page[len(page)-1]
			query, pageSize = nextPage, nextPageSize
			pageArgs = append(args, last.Date, last.Date, last.ID)
			clear(page)
			page = page[:0]
			if cap(page) < pageSize {
				page = make([]Marker, 0, pageSize)
			}
		}
	}()
	return out, failures
}

func (db *Database) markerCardPage(ctx context.Context, query string, args []any, page []Marker, marker *Marker, timing *MarkerCardTiming) ([]Marker, error) {
	var started time.Time
	if timing != nil {
		started = time.Now()
	}
	rows, err := db.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, fmt.Errorf("query marker cards: %w", err)
	}
	defer rows.Close()
	if timing != nil {
		timing.Query = time.Since(started)
	}
	for rows.Next() {
		err := rows.Scan(&marker.ID, &marker.DoseRate, &marker.Date, &marker.Lon, &marker.Lat,
			&marker.CountRate, &marker.Zoom, &marker.Speed, &marker.TrackID, &marker.DeviceName)
		if err != nil {
			return nil, fmt.Errorf("scan marker card: %w", err)
		}
		if timing != nil && len(page) == 0 {
			timing.FirstRow = time.Since(started)
		}
		page = append(page, *marker)
	}
	if timing != nil {
		timing.Page = time.Since(started)
	}
	return page, rows.Err()
}
