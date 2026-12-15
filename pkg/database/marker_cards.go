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
// the browser. The two workers own independent projections of the same card.
func (db *Database) LoadMarkerCards(ctx context.Context, markers []Marker) error {
	keys := make([]string, len(markers))
	for index, marker := range markers {
		keys[index] = MarkerCardKey(marker)
	}
	type cardPayloads struct {
		terrain string
		weather string
	}
	payloads := make(map[string]cardPayloads, len(keys))
	decoded := make(map[string]*environment.MarkerAltitude, len(keys))
	err := db.readEnvironmentRecords(ctx, []string{MarkerCardTerrainKind, MarkerCardWeatherKind}, keys, WorkloadWebRead, func(kind, key, payload string) {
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
		if altitude, found := decoded[key]; found {
			markers[index].PopupAltitude = altitude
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
		decoded[key] = altitude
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
	return db.streamMarkerCards(ctx, track, zoom, bounds, speeds, aircraft, nil, false, timing...)
}

type MarkerCardPosition struct {
	Date int64
	ID   int64
}

func (db *Database) StreamMarkerCardsAfter(ctx context.Context, zoom int, bounds Bounds, speeds []SpeedRange, aircraft AircraftSelection, after MarkerCardPosition, timing ...chan<- MarkerCardTiming) (<-chan Marker, <-chan error) {
	return db.streamMarkerCards(ctx, "", zoom, bounds, speeds, aircraft, &after, false, timing...)
}

// StreamMarkerSummary projects just the fields the legacy date and track
// summary needs. It does not read or decode measurement cards.
func (db *Database) StreamMarkerSummary(ctx context.Context, zoom int, bounds Bounds, speeds []SpeedRange, aircraft AircraftSelection) (<-chan Marker, <-chan error) {
	return db.streamMarkerCards(ctx, "", zoom, bounds, speeds, aircraft, nil, true)
}

func (db *Database) streamMarkerCards(ctx context.Context, track string, zoom int, bounds Bounds, speeds []SpeedRange, aircraft AircraftSelection, after *MarkerCardPosition, summary bool, timing ...chan<- MarkerCardTiming) (<-chan Marker, <-chan error) {
	out := make(chan Marker)
	failures := make(chan error, 1)
	go func() {
		defer close(out)
		defer close(failures)
		next := newPlaceholderGenerator(db.Driver)
		var where strings.Builder
		where.WriteString("zoom = " + next() + " AND lat BETWEEN " + next() + " AND " + next() + " AND " + markerLongitudePredicate(next(), next(), bounds.MinLon > bounds.MaxLon))
		args := []any{zoom, bounds.MinLat, bounds.MaxLat, bounds.MinLon, bounds.MaxLon}
		if track != "" {
			where.WriteString(" AND trackID = " + next())
			args = append(args, track)
		}
		appendMarkerSpeedFilter(&where, &args, speeds, db.Driver, []AircraftSelection{aircraft}, track == "" && wideMarkerViewport(bounds.MinLat, bounds.MinLon, bounds.MaxLat, bounds.MaxLon))
		columns := "id,doseRate,date,lon,lat,countRate,zoom,speed,trackID,COALESCE(device_name, '')"
		if summary {
			columns = "id,date,lon,lat,trackID"
		}
		base := "SELECT " + columns + " FROM markers WHERE " + where.String()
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
		for {
			page, err := db.markerCardPage(ctx, query, pageArgs, pageSize, summary, sample)
			if err == nil && !summary {
				if sample == nil {
					err = db.LoadMarkerCards(ctx, page)
				} else {
					started := time.Now()
					err = db.LoadMarkerCards(ctx, page)
					sample.Cards = time.Since(started)
					select {
					case timing[0] <- *sample:
					default:
					}
					sample = nil
				}
			}
			if err != nil {
				failures <- err
				return
			}
			for _, marker := range page {
				select {
				case out <- marker:
				case <-ctx.Done():
					return
				}
			}
			if len(page) < pageSize {
				return
			}
			last := page[len(page)-1]
			query, pageSize = nextPage, nextPageSize
			pageArgs = append(args, last.Date, last.Date, last.ID)
		}
	}()
	return out, failures
}

func (db *Database) markerCardPage(ctx context.Context, query string, args []any, pageSize int, summary bool, timing *MarkerCardTiming) ([]Marker, error) {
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
	page := make([]Marker, 0, pageSize)
	for rows.Next() {
		var marker Marker
		var err error
		if summary {
			err = rows.Scan(&marker.ID, &marker.Date, &marker.Lon, &marker.Lat, &marker.TrackID)
		} else {
			err = rows.Scan(&marker.ID, &marker.DoseRate, &marker.Date, &marker.Lon, &marker.Lat,
				&marker.CountRate, &marker.Zoom, &marker.Speed, &marker.TrackID, &marker.DeviceName)
		}
		if err != nil {
			return nil, fmt.Errorf("scan marker card: %w", err)
		}
		if timing != nil && len(page) == 0 {
			timing.FirstRow = time.Since(started)
		}
		page = append(page, marker)
	}
	if timing != nil {
		timing.Page = time.Since(started)
	}
	return page, rows.Err()
}
