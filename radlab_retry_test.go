package main

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/matveynator/chicha-isotope-map/pkg/database"
	"github.com/matveynator/chicha-isotope-map/pkg/radlabimport"
)

func TestRadLabStorageRetry(t *testing.T) {
	for _, scenario := range []struct {
		name, code string
		attempts   int
		cancel     bool
	}{
		{name: "serialization", code: "40001", attempts: 5},
		{name: "other SQL error", code: "23505", attempts: 1},
		{name: "cancel during backoff", code: "40001", attempts: 1, cancel: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				stop := make(chan struct{})
				failure := fmt.Errorf("bulk exec: %w", &pgconn.PgError{Code: scenario.code})
				want := error(failure)
				if scenario.cancel {
					time.AfterFunc(100*time.Millisecond, func() { close(stop) })
					want = context.Canceled
				}
				started := time.Now()
				var attempts int
				err := retryRadLabStorage(stop, "2007-11", io.Discard, func() error {
					attempts++
					return failure
				})
				if !errors.Is(err, want) || attempts != scenario.attempts {
					t.Fatalf("got %d attempts, %v; want %d attempts, %v", attempts, err, scenario.attempts, want)
				}
				if scenario.cancel && time.Since(started) != 100*time.Millisecond {
					t.Fatalf("backoff did not stop on cancellation: %v", time.Since(started))
				}
			})
		})
	}
}

type radLabRetryLog func([]byte) (int, error)

func (log radLabRetryLog) Write(message []byte) (int, error) { return log(message) }

func TestRadLabRetriesPostgresLayerWrite(t *testing.T) {
	dsn := os.Getenv("CHICHA_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("set CHICHA_TEST_POSTGRES to a disposable PostgreSQL instance")
	}
	boundary := t.Context()
	connection, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	schema := "radlab_test_" + strings.ToLower(rand.Text())
	if _, err := connection.ExecContext(boundary, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := connection.Exec("DROP SCHEMA " + schema + " CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	pgConfig, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	pgConfig.RuntimeParams["search_path"] = schema
	registered := stdlib.RegisterConnConfig(pgConfig)
	defer stdlib.UnregisterConnConfig(registered)
	config := database.Config{DBType: "pgx", DBConn: registered}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}

	// Fail the first zoom-layer insert after the raw insert. Sequence increments
	// survive rollback so the next transaction can commit.
	for _, statement := range []string{
		`CREATE SEQUENCE radlab_test_attempt`,
		`CREATE FUNCTION radlab_fail_first_layer() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF nextval('radlab_test_attempt') = 1 THEN
				RAISE EXCEPTION 'injected layer write conflict' USING ERRCODE = '40001';
			END IF;
			RETURN NEW;
		END;
		$$`,
		`CREATE TRIGGER radlab_fail_first_layer BEFORE INSERT ON markers
		FOR EACH ROW WHEN (NEW.zoom > 0) EXECUTE FUNCTION radlab_fail_first_layer()`,
	} {
		if _, err := store.DB.ExecContext(boundary, statement); err != nil {
			t.Fatal(err)
		}
	}

	month := time.Date(2007, 11, 1, 0, 0, 0, 0, time.UTC)
	if err := saveRadLabProgress(boundary, store, "manual", radLabProgress{Next: month, SessionID: "test"}); err != nil {
		t.Fatal(err)
	}
	var requests, retries int
	client := &http.Client{Transport: radLabTestTransport(func(*http.Request) (*http.Response, error) {
		requests++
		csv := "timestamp,spacecraft,instrument_id,instrument_family,module,celestial_body,trajectory,latitude,longitude,altitude,absorbed_dose_rate,dose_equivalent_rate,flux,b,l\n" +
			"2007-11-01T00:00:00,ISS,DosTel1,DosTel,Columbus,Earth,LEO,1,2,420,12,16,24,1,2\n"
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(csv))}, nil
	})}
	out := radLabRetryLog(func(message []byte) (int, error) {
		if strings.Contains(string(message), "40001") {
			retries++
			progress, err := loadRadLabProgress(boundary, store, "manual")
			if err != nil || !progress.Next.Equal(month) || progress.Finished {
				t.Fatalf("checkpoint advanced during a failed write: %+v, %v", progress, err)
			}
			var rows int
			if err := store.DB.QueryRowContext(boundary, "SELECT COUNT(*) FROM markers").Scan(&rows); err != nil || rows != 0 {
				t.Fatalf("failed transaction published %d marker rows: %v", rows, err)
			}
		}
		return len(message), nil
	})
	if err := syncRadLabArchive(boundary, store, client, "continue", "test", out, month.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	progress, err := loadRadLabProgress(boundary, store, "manual")
	if err != nil || !progress.Finished || !progress.Next.Equal(month.AddDate(0, 1, 0)) || requests != 1 || retries != 1 {
		t.Fatalf("checkpoint %+v, requests %d, retries %d, error %v", progress, requests, retries, err)
	}
	dataset := radlabimport.Dataset{Instrument: "DosTel1", Module: "Columbus"}
	var raw, layers int
	err = store.DB.QueryRowContext(boundary, `SELECT COUNT(*) FILTER (WHERE zoom=0),COUNT(*) FILTER (WHERE zoom>0)
		FROM markers WHERE trackID=$1`, dataset.TrackID(month)).Scan(&raw, &layers)
	if err != nil || raw != 1 || layers == 0 {
		t.Fatalf("raw %d, layers %d, error %v", raw, layers, err)
	}
}
