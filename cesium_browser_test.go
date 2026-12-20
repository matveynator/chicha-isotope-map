package main

import (
	"archive/zip"
	"encoding/binary"
	"fmt"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/matveynator/chicha-isotope-map/pkg/database"
	"github.com/matveynator/chicha-isotope-map/pkg/environment"
	"github.com/matveynator/chicha-isotope-map/pkg/radlabimport"
)

func TestCesiumBrowser(t *testing.T) {
	testCesiumBrowser(t, "")
}

func TestCesiumSpaceBrowser(t *testing.T) {
	testCesiumBrowser(t, "space")
}

func testCesiumBrowser(t *testing.T, scenario string) {
	t.Helper()
	binaryPath := os.Getenv("CHICHA_BROWSER_BINARY")
	if binaryPath == "" {
		t.Skip("set CHICHA_BROWSER_BINARY to the server binary for Chromium integration")
	}
	workDir := t.TempDir()
	host := os.Getenv("PELORA_BENCH_HOST")
	if host == "" {
		host = "127.0.0.1"
	}
	listener, err := net.Listen("tcp4", host+":0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	databasePath := filepath.Join(workDir, fmt.Sprintf("database-%d.sqlite", port))
	seedCesiumBrowserDatabase(t, databasePath)
	if os.Getenv("PELORA_BENCH_REPEATS") != "" {
		seedHighLatencyBrowserDatabase(t, databasePath)
	}
	writeCesiumBrowserDEM(t, filepath.Join(workDir, "dem", "srtm90"))

	server := exec.CommandContext(t.Context(), binaryPath, fmt.Sprintf("-port=%d", port),
		"-dem-path="+filepath.Join(workDir, "dem"), "-environment=false", "-safecast-realtime=false", "-auto-locate-default=false",
		"-osm-vector-light-style-url=", "-osm-vector-dark-style-url=")
	server.Dir = workDir
	logPath := filepath.Join(workDir, "server.log")
	serverLog, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer serverLog.Close()
	server.Stdout, server.Stderr = serverLog, serverLog
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = server.Process.Kill()
		_ = server.Wait()
		if t.Failed() {
			output, _ := os.ReadFile(logPath)
			t.Log(string(output))
			if os.Getenv("PELORA_BENCH_REPEATS") != "" {
				usage, err := exec.CommandContext(t.Context(), "ps", "-o", "rss=,time=", "-p", fmt.Sprint(server.Process.Pid)).Output()
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("Server RSS KiB and cumulative CPU time: %s", usage)
			}
		}
	}()

	address := fmt.Sprintf("http://%s:%d", host, port)
	client := &http.Client{Timeout: time.Second}
	ready := false
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); {
		response, err := client.Head(address)
		if err == nil {
			response.Body.Close()
			if response.StatusCode == http.StatusOK {
				ready = true
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !ready {
		t.Fatal("Pelora HTTP server did not start")
	}
	chrome := exec.CommandContext(t.Context(), "node", "scripts/test-cesium-browser.mjs", address, scenario)
	output, err := chrome.CombinedOutput()
	if err != nil {
		t.Fatalf("full page browser regression: %v\n%s", err, output)
	}
	t.Log(string(output))
	if os.Getenv("PELORA_BENCH_REPEATS") != "" {
		usage, err := exec.CommandContext(t.Context(), "ps", "-o", "rss=,time=", "-p", fmt.Sprint(server.Process.Pid)).Output()
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("Server RSS KiB and cumulative CPU time: %s", usage)
	}

}

func seedCesiumBrowserDatabase(t *testing.T, path string) {
	t.Helper()
	config := database.Config{DBType: "sqlite", DBPath: path}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}
	altitude := 1450.0
	measurements := []database.Marker{
		{TrackID: "walking", Lat: 49.41, Lon: 14.41, Date: 1700030000, Speed: 2, DoseRate: .15},
		{TrackID: "car", Lat: 49.412, Lon: 14.412, Date: 1700030010, Speed: 20, DoseRate: .25},
		{TrackID: "plane", Lat: 49.414, Lon: 14.414, Date: 1700030020, Speed: 140, DoseRate: .5},
		{TrackID: "walking-east", Lat: 0.06, Lon: 179.99, Date: 1700030001, Speed: 2, DoseRate: .21},
		{TrackID: "walking-west", Lat: 0.07, Lon: -179.99, Date: 1700030002, Speed: 2, DoseRate: .24},
		{TrackID: "walking-west-later", Lat: 0.07, Lon: -179.99, Date: 1700030010, Speed: 2, DoseRate: .9},
		{TrackID: "tilt-near", Lat: 49.70, Lon: 14.41, Date: 1700050001, Speed: 2, DoseRate: .2},
		{TrackID: "tilt-distant", Lat: 50.55, Lon: 14.41, Date: 1700050002, Speed: 2, DoseRate: .95},
	}
	var markers []database.Marker
	for zoom := range 21 {
		for _, marker := range measurements {
			marker.Zoom = zoom
			markers = append(markers, marker)
		}
		if zoom == 0 || zoom >= 12 {
			for point := range 5 {
				markers = append(markers, database.Marker{
					TrackID: "tilt-detail", Zoom: zoom, Lat: 49.448 + float64(point)*.0000001, Lon: 14.41,
					Date: 1700050005 + int64(point), Speed: 2, DoseRate: .15 + float64(point)*.02,
				})
			}
		}
	}
	if err := store.InsertMarkersBulk(t.Context(), nil, markers, store.Driver, 100, nil, database.WorkloadUserUpload); err != nil {
		t.Fatal(err)
	}
	const orbitalTrack = "browser-orbit"
	orbitMarker := database.Marker{TrackID: orbitalTrack, Lat: 12, Lon: -33, Date: 1700030030, Speed: 7658,
		Altitude: 420000, AltitudeValid: true, Transport: database.OrbitTransport, DoseRate: 2.5}
	orbitMarkers := []database.Marker{orbitMarker}
	for zoom := 1; zoom <= 20; zoom++ {
		orbitMarker.Zoom = zoom
		orbitMarkers = append(orbitMarkers, orbitMarker)
	}
	if err := store.InsertMarkersBulk(t.Context(), nil, orbitMarkers, store.Driver, 100, nil, database.WorkloadUserUpload); err != nil {
		t.Fatal(err)
	}
	if err := store.PublishOrbit(t.Context(), orbitalTrack); err != nil {
		t.Fatal(err)
	}
	highAltitude := 2200000.0
	spaceMarker := database.Marker{TrackID: "browser-space-altitude", Lat: 12, Lon: -33, Date: 1700030031,
		Altitude: highAltitude, AltitudeValid: true, DoseRate: .18}
	atomMarker := database.Marker{TrackID: "browser-atomfast", Lat: 49.448, Lon: 14.41, Date: 1700030032,
		Altitude: 8450, AltitudeValid: true, Speed: 200, DoseRate: .17}
	var heightMarkers []database.Marker
	for zoom := range 21 {
		spaceMarker.Zoom, atomMarker.Zoom = zoom, zoom
		heightMarkers = append(heightMarkers, spaceMarker, atomMarker)
	}
	if err := store.InsertMarkersBulk(t.Context(), nil, heightMarkers, store.Driver, 100, nil, database.WorkloadArchive); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveSpaceTrack(t.Context(), spaceMarker.TrackID, database.SpaceTrackEvidence{Altitude: highAltitude}); err != nil {
		t.Fatal(err)
	}
	const wideFlight = "browser-uploaded-flight"
	const flightAltitude = 11712.2
	var wideFlightCards []database.EnvironmentRecord
	var wideFlightMarkers []database.Marker
	for index, location := range [][2]float64{{38.92, -77.56}, {51.99, 3.16}} {
		marker := database.Marker{TrackID: wideFlight, Lat: location[0], Lon: location[1],
			Date: 1700100000 + int64(index)*20000, Speed: 230, DoseRate: .18}
		wideFlightCards = append(wideFlightCards, database.EnvironmentRecord{Key: database.MarkerCardKey(marker),
			Payload: environment.MarkerAltitude{Ellipsoid: environment.Number("11712.2")}})
		for zoom := range 21 {
			marker.Zoom = zoom
			wideFlightMarkers = append(wideFlightMarkers, marker)
		}
	}
	if err := store.InsertMarkersBulk(t.Context(), nil, wideFlightMarkers, store.Driver, 100, nil, database.WorkloadArchive); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveEnvironmentRecords(t.Context(), database.MarkerCardTerrainKind, wideFlightCards); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveTrackViewAltitude(t.Context(), wideFlight, flightAltitude); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveEnvironmentRecords(t.Context(), "plane-confirmed", []database.EnvironmentRecord{{Key: wideFlight, Payload: true}}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveEnvironmentRecords(t.Context(), database.MarkerCardTerrainKind, []database.EnvironmentRecord{
		{Key: database.MarkerCardKey(spaceMarker), Payload: environment.MarkerAltitude{Ellipsoid: &highAltitude}},
		{Key: database.MarkerCardKey(atomMarker), Payload: environment.MarkerAltitude{Recorded: &atomMarker.Altitude, RecordedDatumUnknown: true}},
	}); err != nil {
		t.Fatal(err)
	}
	sampleTime := time.Date(2022, time.November, 18, 12, 0, 0, 0, time.UTC)
	orion := radlabimport.Series{Dataset: radlabimport.Dataset{Instrument: "EAD"}, Spacecraft: "Orion", Body: "Moon", Trajectory: "Moon flyby"}
	if err := radlabimport.SaveMonth(t.Context(), store, radlabimport.Month(sampleTime), map[radlabimport.Series][]radlabimport.Sample{
		orion: {{Millis: sampleTime.UnixMilli(), Timestamp: sampleTime.Format(time.RFC3339), AbsorbedDose: "5"}},
	}); err != nil {
		t.Fatal(err)
	}
	card := database.EnvironmentRecord{Key: database.MarkerCardKey(measurements[2]), Payload: environment.MarkerAltitude{SeaLevel: &altitude}}
	if err := store.SaveEnvironmentRecords(t.Context(), database.MarkerCardTerrainKind, []database.EnvironmentRecord{card}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetMaintenanceState(t.Context(), store.Driver, markerZoomRebuildMaintenanceTask, "done", "test fixture"); err != nil {
		t.Fatal(err)
	}
}

func seedHighLatencyBrowserDatabase(t *testing.T, path string) {
	t.Helper()
	store, err := database.NewDatabase(database.Config{DBType: "sqlite", DBPath: path})
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	trackCount := 40
	if configured := os.Getenv("PELORA_BENCH_TRACKS"); configured != "" {
		count, err := strconv.Atoi(configured)
		if err != nil || count < 3 || count > 40 {
			t.Fatalf("invalid PELORA_BENCH_TRACKS %q", configured)
		}
		trackCount = count
	}
	for track := range trackCount {
		speed := []float64{2, 20, 140}[track%3]
		trackID := fmt.Sprintf("benchmark-%02d", track)
		points := make([]database.Marker, 0, 3600)
		for point := range 1200 {
			marker := database.Marker{TrackID: trackID, DeviceName: "Benchmark detector", Date: 1700030000 + int64(track*1200+point),
				Lat: 49.376 + float64(point%48)*.0014, Lon: 14.393 + float64(track-trackCount/2)*.002 + float64(point/48)*.0014,
				Speed: speed, DoseRate: .05 + float64(point%127)/200, CountRate: float64(300 + point%90)}
			for _, zoom := range []int{0, 13, 14} {
				marker.Zoom = zoom
				points = append(points, marker)
			}
		}
		if err := store.InsertMarkersBulk(t.Context(), nil, points, store.Driver, 256, nil, database.WorkloadArchive); err != nil {
			t.Fatal(err)
		}
	}
}

func writeCesiumBrowserDEM(t *testing.T, directory string) {
	t.Helper()
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, ".complete-v1"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(filepath.Join(directory, "N49E014.hgt.zip"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	archive := zip.NewWriter(file)
	tile, err := archive.Create("N49E014.hgt")
	if err != nil {
		t.Fatal(err)
	}
	samples := make([]byte, 1201*1201*2)
	for index := range 1201 * 1201 {
		row, column := index/1201, index%1201
		ridgeNorth := max(0, 130-max(row-300, 300-row))
		ridgeEast := max(0, 140-max(column-276, 276-column))
		height := 480 + column/8 + ridgeNorth*ridgeEast/10
		binary.BigEndian.PutUint16(samples[2*index:], uint16(height))
	}
	if _, err := tile.Write(samples); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
}
