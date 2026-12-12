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
	"testing"
	"time"

	"github.com/matveynator/chicha-isotope-map/pkg/database"
	"github.com/matveynator/chicha-isotope-map/pkg/environment"
)

func TestCesiumBrowser(t *testing.T) {
	binaryPath := os.Getenv("CHICHA_BROWSER_BINARY")
	if binaryPath == "" {
		t.Skip("set CHICHA_BROWSER_BINARY to the server binary for Chromium integration")
	}
	workDir := t.TempDir()
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	seedCesiumBrowserDatabase(t, filepath.Join(workDir, fmt.Sprintf("database-%d.sqlite", port)))
	writeCesiumBrowserDEM(t, filepath.Join(workDir, "dem", "srtm90"))

	server := exec.CommandContext(t.Context(), binaryPath, fmt.Sprintf("-port=%d", port),
		"-environment=false", "-safecast-realtime=false", "-auto-locate-default=false",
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
		}
	}()

	address := fmt.Sprintf("http://127.0.0.1:%d", port)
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
	chrome := exec.CommandContext(t.Context(), "node", "scripts/test-cesium-browser.mjs", address)
	output, err := chrome.CombinedOutput()
	if err != nil {
		t.Fatalf("full page browser regression: %v\n%s", err, output)
	}
	t.Log(string(output))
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
	}
	var markers []database.Marker
	for zoom := range 21 {
		for _, marker := range measurements {
			marker.Zoom = zoom
			markers = append(markers, marker)
		}
	}
	if err := store.InsertMarkersBulk(t.Context(), nil, markers, store.Driver, 100, nil, database.WorkloadUserUpload); err != nil {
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
		height := uint16(480 + index%1201/8) // Sample elevations are between 480 and 630 metres.
		binary.BigEndian.PutUint16(samples[2*index:], height)
	}
	if _, err := tile.Write(samples); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
}
