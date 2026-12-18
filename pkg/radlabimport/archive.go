package radlabimport

import (
	"bytes"
	"cmp"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/base32"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/matveynator/chicha-isotope-map/pkg/database"
)

const catalogKind = "radlab-catalog-v1"
const archiveKind = "radlab-archive-v1"

var ErrSeriesNotFound = errors.New("RadLab series not found")

type CatalogEntry struct {
	Series
	ID          string
	First, Last int64
	Coordinates bool
}

func (series Series) id() string {
	fields := []string{series.Spacecraft, series.Body, series.Trajectory, series.Instrument, series.Module, series.Family}
	digest := sha256.Sum256([]byte(strings.Join(fields, "\x00")))
	return base32.StdEncoding.EncodeToString(digest[:15])
}

func Month(stamp time.Time) time.Time {
	stamp = stamp.UTC()
	return time.Date(stamp.Year(), stamp.Month(), 1, 0, 0, 0, 0, time.UTC)
}

// SaveMonth publishes compressed samples before the catalog that references
// them. Replaying a month writes the same keys after a partial import.
func SaveMonth(boundary context.Context, store *database.Database, month time.Time, observations map[Series][]Sample) error {
	for series, samples := range observations {
		if err := boundary.Err(); err != nil {
			return err
		}
		if len(samples) == 0 {
			continue
		}
		slices.SortStableFunc(samples, func(first, second Sample) int {
			return cmp.Compare(first.Millis, second.Millis)
		})
		entry := CatalogEntry{Series: series, ID: series.id(), First: samples[0].Millis, Last: samples[len(samples)-1].Millis}
		for _, sample := range samples {
			latitude, latitudeOK := number(sample.Latitude)
			longitude, longitudeOK := number(sample.Longitude)
			entry.Coordinates = entry.Coordinates || latitudeOK && longitudeOK &&
				latitude >= -90 && latitude <= 90 && longitude >= -180 && longitude <= 180
		}
		saved, err := store.EnvironmentRecords(boundary, catalogKind, []string{entry.ID}, database.WorkloadArchive)
		if err != nil {
			return err
		}
		if payload := saved[entry.ID]; payload != nil {
			var previous CatalogEntry
			if err := json.Unmarshal(payload, &previous); err != nil {
				return err
			}
			entry.First, entry.Last = min(entry.First, previous.First), max(entry.Last, previous.Last)
			entry.Coordinates = entry.Coordinates || previous.Coordinates
		}
		var compressed bytes.Buffer
		writer := gzip.NewWriter(&compressed)
		if err := errors.Join(json.NewEncoder(writer).Encode(samples), writer.Close()); err != nil {
			return err
		}
		key := entry.ID + "/" + month.Format("2006-01")
		if err := store.SaveEnvironmentRecords(boundary, archiveKind, []database.EnvironmentRecord{{Key: key, Payload: compressed.Bytes()}}); err != nil {
			return err
		}
		if err := store.SaveEnvironmentRecords(boundary, catalogKind, []database.EnvironmentRecord{{Key: entry.ID, Payload: entry}}); err != nil {
			return err
		}
	}
	return nil
}

func Catalog(boundary context.Context, store *database.Database) ([]CatalogEntry, error) {
	var catalog []CatalogEntry
	var after string
	for {
		page, err := store.EnvironmentRecordPage(boundary, catalogKind, after, 64)
		if err != nil {
			return nil, err
		}
		if len(page) == 0 {
			break
		}
		for _, record := range page {
			var entry CatalogEntry
			if err := json.Unmarshal(record.Payload.(json.RawMessage), &entry); err != nil {
				return nil, err
			}
			catalog = append(catalog, entry)
		}
		after = page[len(page)-1].Key
	}
	slices.SortFunc(catalog, func(first, second CatalogEntry) int {
		return strings.Compare(first.Spacecraft+"\x00"+first.Instrument+"\x00"+first.Module+"\x00"+first.Trajectory,
			second.Spacecraft+"\x00"+second.Instrument+"\x00"+second.Module+"\x00"+second.Trajectory)
	})
	return catalog, nil
}

func FindSeries(boundary context.Context, store *database.Database, id string) (CatalogEntry, error) {
	var entry CatalogEntry
	if _, err := base32.StdEncoding.DecodeString(id); len(id) != 24 || err != nil {
		return entry, ErrSeriesNotFound
	}
	saved, err := store.EnvironmentRecords(boundary, catalogKind, []string{id}, database.WorkloadWebRead)
	if err != nil {
		return entry, err
	}
	if saved[id] == nil {
		return entry, ErrSeriesNotFound
	}
	err = json.Unmarshal(saved[id], &entry)
	return entry, err
}

// VisitSamples keeps a reader's working set to one instrument-month and yields
// samples without holding a SQL cursor across network writes.
func VisitSamples(boundary context.Context, store *database.Database, entry CatalogEntry, from, until time.Time, receive func(Sample) error) error {
	from = from.UTC()
	until = until.UTC()
	first, last := time.UnixMilli(entry.First).UTC(), time.UnixMilli(entry.Last).UTC()
	if from.Before(first) {
		from = first
	}
	if end := last.Add(time.Millisecond); end.Before(until) {
		until = end
	}
	for month := Month(from); month.Before(until) && from.Before(until); month = month.AddDate(0, 1, 0) {
		key := entry.ID + "/" + month.Format("2006-01")
		saved, err := store.EnvironmentRecords(boundary, archiveKind, []string{key}, database.WorkloadWebRead)
		if err != nil {
			return err
		}
		if saved[key] == nil {
			continue
		}
		if err := visitMonth(boundary, saved[key], from.UnixMilli(), until.UnixMilli(), receive); err != nil {
			return err
		}
	}
	return nil
}

func visitMonth(boundary context.Context, payload json.RawMessage, from, until int64, receive func(Sample) error) error {
	var compressed []byte
	if err := json.Unmarshal(payload, &compressed); err != nil {
		return err
	}
	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return err
	}
	defer reader.Close()
	decoder := json.NewDecoder(reader)
	if start, err := decoder.Token(); err != nil || start != json.Delim('[') {
		return errors.Join(err, errors.New("invalid RadLab sample block"))
	}
	for decoder.More() {
		if err := boundary.Err(); err != nil {
			return err
		}
		var sample Sample
		if err := decoder.Decode(&sample); err != nil {
			return err
		}
		if sample.Millis >= from && sample.Millis < until {
			if err := receive(sample); err != nil {
				return err
			}
		}
	}
	_, err = decoder.Token()
	return err
}
