package radlabimport

import (
	"context"
	"encoding/csv"
	"errors"
	"fmt"
	"html/template"
	"io/fs"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/matveynator/chicha-isotope-map/pkg/database"
	"golang.org/x/net/websocket"
)

func RegisterWeb(mux *http.ServeMux, store *database.Database, assets fs.FS, assetBase string, language func(*http.Request) string) {
	page := template.Must(template.New("space.html").Funcs(template.FuncMap{
		"day": func(millis int64) string { return time.UnixMilli(millis).UTC().Format(time.DateOnly) },
	}).ParseFS(assets, "public_html/space.html"))
	mux.HandleFunc("GET /space", func(writer http.ResponseWriter, request *http.Request) {
		catalog, err := Catalog(request.Context(), store)
		if err != nil {
			log.Printf("RadLab catalog: %v", err)
			http.Error(writer, "RadLab catalog unavailable", http.StatusInternalServerError)
			return
		}
		writer.Header().Set("Content-Type", "text/html; charset=utf-8")
		writer.Header().Set("Vary", "Accept-Language")
		if err := page.Execute(writer, struct {
			Russian   bool
			AssetBase string
			Catalog   []CatalogEntry
		}{language(request) == "ru", assetBase, catalog}); err != nil {
			log.Printf("RadLab page: %v", err)
		}
	})
	mux.Handle("GET /ws/space", websocket.Server{
		Handshake: func(config *websocket.Config, request *http.Request) error {
			origin, err := websocket.Origin(config, request)
			if err != nil {
				return err
			}
			if origin == nil || origin.Host != request.Host {
				return errors.New("RadLab WebSocket origin must match the request host")
			}
			return nil
		},
		Handler: func(connection *websocket.Conn) {
			serveChart(store, connection)
		},
	})
	mux.HandleFunc("GET /space.csv", func(writer http.ResponseWriter, request *http.Request) {
		serveCSV(store, writer, request)
	})
}

func requestedSamples(store *database.Database, request *http.Request) (CatalogEntry, time.Time, time.Time, error) {
	query := request.URL.Query()
	from, fromErr := time.Parse(time.DateOnly, query.Get("from"))
	lastDay, untilErr := time.Parse(time.DateOnly, query.Get("to"))
	if fromErr != nil || untilErr != nil || lastDay.Before(from) {
		return CatalogEntry{}, time.Time{}, time.Time{}, errors.New("select a valid date range")
	}
	entry, err := FindSeries(request.Context(), store, query.Get("series"))
	return entry, from, lastDay.AddDate(0, 0, 1), err
}

type chartBin struct {
	From     int64   `json:"from"`
	Minimum  float64 `json:"min"`
	Maximum  float64 `json:"max"`
	Readings int     `json:"readings"`
}

func serveChart(store *database.Database, connection *websocket.Conn) {
	request := connection.Request()
	_ = connection.SetWriteDeadline(time.Now().Add(2 * time.Minute))
	entry, from, until, err := requestedSamples(store, request)
	if err != nil {
		_ = websocket.JSON.Send(connection, map[string]string{"error": "range"})
		return
	}
	metric := request.URL.Query().Get("metric")
	if metric != "absorbed" && metric != "equivalent" && metric != "flux" {
		_ = websocket.JSON.Send(connection, map[string]string{"error": "metric"})
		return
	}
	boundary, cancel := context.WithTimeout(request.Context(), 2*time.Minute)
	defer cancel()
	go func() {
		var unused [1]byte
		_, _ = connection.Read(unused[:])
		cancel()
	}()
	bins, err := chartSamples(boundary, store, entry, from, until, metric)
	if err != nil {
		if boundary.Err() == nil {
			log.Printf("RadLab chart: %v", err)
			_ = websocket.JSON.Send(connection, map[string]string{"error": "read"})
		}
		return
	}
	_ = websocket.JSON.Send(connection, struct {
		Bins []chartBin `json:"bins"`
	}{Bins: bins})
}

func chartSamples(boundary context.Context, store *database.Database, entry CatalogEntry, from, until time.Time, metric string) ([]chartBin, error) {
	const pixels = 720
	start := from.UnixMilli()
	span := until.UnixMilli() - start
	bins := make([]chartBin, pixels)
	err := VisitSamples(boundary, store, entry, from, until, func(sample Sample) error {
		reading := sample.AbsorbedDose
		switch metric {
		case "equivalent":
			reading = sample.EquivalentDose
		case "flux":
			reading = sample.Flux
		}
		amount, valid := number(reading)
		if !valid || amount < 0 {
			return nil
		}
		index := (sample.Millis - start) * pixels / span
		bin := &bins[index]
		if bin.Readings == 0 {
			bin.From = start + (index*span+pixels-1)/pixels
			bin.Minimum, bin.Maximum = amount, amount
		} else {
			bin.Minimum, bin.Maximum = min(bin.Minimum, amount), max(bin.Maximum, amount)
		}
		bin.Readings++
		return nil
	})
	return bins, err
}

func serveCSV(store *database.Database, writer http.ResponseWriter, request *http.Request) {
	entry, from, until, err := requestedSamples(store, request)
	if err != nil {
		if errors.Is(err, ErrSeriesNotFound) {
			http.NotFound(writer, request)
		} else {
			http.Error(writer, "Could not open RadLab series", http.StatusBadRequest)
		}
		return
	}
	writer.Header().Set("Content-Type", "text/csv; charset=utf-8")
	writer.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=radlab-%s.csv", entry.ID))
	rows := csv.NewWriter(writer)
	if err := rows.Write([]string{"timestamp_utc", "spacecraft", "instrument_id", "instrument_family", "module", "celestial_body", "trajectory",
		"latitude_deg", "longitude_deg", "altitude_km", "absorbed_dose_rate_uGy_h", "dose_equivalent_rate_uSv_h", "flux_cm-2_sr-1_s-1", "b_nT", "l"}); err != nil {
		return
	}
	err = VisitSamples(request.Context(), store, entry, from, until, func(sample Sample) error {
		return rows.Write([]string{sample.Timestamp, spreadsheetText(entry.Spacecraft), spreadsheetText(entry.Instrument),
			spreadsheetText(entry.Family), spreadsheetText(entry.Module), spreadsheetText(entry.Body), spreadsheetText(entry.Trajectory),
			spreadsheetReading(sample.Latitude), spreadsheetReading(sample.Longitude), spreadsheetReading(sample.AltitudeKM),
			spreadsheetReading(sample.AbsorbedDose), spreadsheetReading(sample.EquivalentDose), spreadsheetReading(sample.Flux),
			spreadsheetReading(sample.MagneticField), spreadsheetReading(sample.MagneticShell)})
	})
	rows.Flush()
	if err := errors.Join(err, rows.Error()); err != nil && request.Context().Err() == nil {
		log.Printf("RadLab CSV: %v", err)
	}
}

func spreadsheetText(field string) string {
	if strings.HasPrefix(field, "=") || strings.HasPrefix(field, "+") || strings.HasPrefix(field, "-") || strings.HasPrefix(field, "@") {
		return "'" + field
	}
	return field
}

func spreadsheetReading(field string) string {
	if _, valid := number(field); valid {
		return field
	}
	return spreadsheetText(field)
}
