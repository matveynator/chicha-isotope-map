package main

import (
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/matveynator/chicha-isotope-map/pkg/database"
	"golang.org/x/net/websocket"
)

func TestOrbitalPlaybackStreamsZoomRowsOnDemand(t *testing.T) {
	config := database.Config{DBType: "sqlite", DBPath: filepath.Join(t.TempDir(), "orbit.db")}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}
	sample := database.Marker{TrackID: "orbit-playback", Date: 1700000000, Lat: 12, Lon: -33,
		Speed: 7658, Altitude: 420000, AltitudeValid: true, Transport: database.OrbitTransport, DoseRate: .4}
	points := []database.Marker{sample}
	for index := range 130 {
		point := sample
		point.Zoom = 3
		point.Date += int64(index + 1)
		points = append(points, point)
	}
	if err := store.InsertMarkersBulk(t.Context(), nil, points, store.Driver, 100, nil, database.WorkloadArchive); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(websocketEnvironmentHandler(store, nil))
	defer server.Close()
	endpoint := "ws" + strings.TrimPrefix(server.URL, "http") +
		"?zoom=3&minLat=11&maxLat=13&minLon=-34&maxLon=-32&speeds=orbit&spatial=1&playback=1&flow=1"
	connection, err := websocket.Dial(endpoint, "", server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	if err := connection.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	counted := 0
	for {
		var event environmentMessage
		if err := websocket.JSON.Receive(connection, &event); err != nil {
			t.Fatal(err)
		}
		switch event.Event {
		case "marker":
			counted++
			if event.Marker == nil || event.Marker.Date != sample.Date+int64(counted) || event.Marker.EllipsoidHeight == nil {
				t.Fatalf("unexpected orbital point %d: %+v", counted, event.Marker)
			}
		case "more":
			if counted != 128 {
				t.Fatalf("flow signal after %d points", counted)
			}
			if err := websocket.JSON.Send(connection, "next"); err != nil {
				t.Fatal(err)
			}
		case "done":
			if counted != 130 {
				t.Fatalf("playback streamed %d points", counted)
			}
			return
		default:
			t.Fatalf("unexpected playback event: %+v", event)
		}
	}
}

func TestOrbitalOverviewCombinesNearbyTracks(t *testing.T) {
	sample := database.Marker{TrackID: "first", Lat: 12, Lon: -33, Altitude: 420000,
		AltitudeValid: true, Transport: database.OrbitTransport, DoseRate: .4}
	neighbor := sample
	neighbor.TrackID = "second"
	neighbor.Lat += .5
	neighbor.DoseRate = .2
	selectMarker := newMarkerCellSelection(3, true)
	if !selectMarker(&sample) || selectMarker(&neighbor) || sample.AggregateKey == "" {
		t.Fatalf("wider orbital view did not merge nearby measurements: %+v", sample)
	}
	selectMarker = newMarkerCellSelection(15, true)
	if !selectMarker(&sample) || !selectMarker(&neighbor) {
		t.Fatal("detailed orbital view merged distinct observations")
	}
}
