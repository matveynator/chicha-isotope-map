package dem

import (
	"archive/zip"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTilePosition(t *testing.T) {
	for _, test := range []struct {
		point       Point
		model       Model
		name        string
		row, column float64
	}{
		{Point{49.5, 14.5}, SRTM90, "N49E014", 600, 600},
		{Point{-0.5, -0.5}, SRTM90, "S01W001", 600, 600},
		{Point{49.5, 14.5}, Copernicus30, "N49E014", 1800, 1800},
		{Point{80.5, 14.5}, Copernicus30, "N80E014", 1800, 1800},
	} {
		name, row, column, valid := tilePosition(test.point, test.model)
		if !valid || name != test.name || row != test.row || column != test.column {
			t.Fatalf("unexpected tile position: %s %f %f %v", name, row, column, valid)
		}
	}
	if _, _, _, valid := tilePosition(Point{80, 14}, SRTM90); valid {
		t.Fatal("SRTM3 must not pretend to cover the Arctic")
	}
}

func TestInterpolation(t *testing.T) {
	samples := []byte{0, 10, 0, 20, 0, 30, 0, 40}
	if result := interpolate(samples, .5, .5, 2); !result.Valid || result.Metres != 25 {
		t.Fatalf("wrong interpolation: %+v", result)
	}
	samples = []byte{0x80, 0, 0, 0, 0xff, 0xf6, 0, 0}
	if result := interpolate(samples, .5, .5, 2); result.Valid {
		t.Fatal("no-data must not be interpreted as elevation")
	}
	if result := interpolate(samples, 1, 0, 2); !result.Valid || result.Metres != -10 {
		t.Fatalf("negative elevation lost: %+v", result)
	}
	if result := interpolate(samples, 1, 1, 2); !result.Valid || result.Metres != 0 {
		t.Fatalf("zero elevation lost: %+v", result)
	}
}

func writeTestTile(t *testing.T, directory, name string) {
	t.Helper()
	samples := make([]byte, 1201*1201*2)
	for offset := 0; offset < len(samples); offset += 2 {
		binary.BigEndian.PutUint16(samples[offset:], 443)
	}
	file, err := os.Create(filepath.Join(directory, tileFilename(name, SRTM90)))
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	entry, err := writer.Create(name + ".hgt")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write(samples); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestElevationService(t *testing.T) {
	{
		directory := t.TempDir()
		writeTestTile(t, directory, "N49E014")
		stop := make(chan struct{})
		complete := make(chan struct{})
		priority := make(chan string, 2)
		coverage := make(chan map[string]struct{})
		requests, done := Start(stop, directory, SRTM90, priority, coverage, complete)
		defer func() { close(stop); <-done }()
		coverage <- map[string]struct{}{"N49E014": {}, "N49E015": {}}
		reply := make(chan Result, 1)
		session := make(chan struct{})
		select {
		case requests <- Request{Points: []Point{{49.5, 14.5}, {49.5, 15.5}, {49.6, 15.6}, {49.5, 16.5}}, Session: session, Reply: reply}:
		case <-time.After(5 * time.Second):
			t.Fatal("worker did not accept the request")
		}
		select {
		case result := <-reply:
			if !errors.Is(result.Err, ErrDownloading) || !result.Elevations[0].Valid || result.Elevations[0].Metres != 443 || result.Elevations[1].Valid || result.Elevations[2].Valid || result.Elevations[3].Valid {
				t.Fatalf("unexpected elevation response: %+v", result)
			}
		case <-time.After(5 * time.Second):
			t.Fatal("worker did not return elevations")
		}
		select {
		case name := <-priority:
			if name != "N49E015" {
				t.Fatalf("unexpected requested tile %s", name)
			}
		default:
			t.Fatal("missing tile was not prioritized")
		}
		select {
		case name := <-priority:
			t.Fatalf("unexpected duplicate or out-of-coverage priority: %s", name)
		default:
		}
		requests <- Request{Points: []Point{{49.5, 16.5}}, Session: session, Reply: reply}
		if result := <-reply; result.Err != nil || result.Elevations[0].Valid {
			t.Fatalf("out-of-coverage tile must not wait for downloads: %+v", result)
		}
		close(session)
	}
}

func TestModels(t *testing.T) {
	for _, model := range []Model{SRTM90, SRTM30, Copernicus30, ASTER30} {
		got, err := ParseModel(string(model))
		if err != nil || got != model {
			t.Fatalf("model %s: %v %v", model, got, err)
		}
		directory, err := Directory(false, model)
		if err != nil || filepath.Base(directory) != string(model) {
			t.Fatalf("directory: %s %v", directory, err)
		}
	}
	if _, err := ParseModel("mapzen30"); err == nil {
		t.Fatal("obsolete model accepted")
	}
	if _, _, _, valid := tilePosition(Point{80, 14}, SRTM30); valid {
		t.Fatal("SRTM30 does not cover Arctic")
	}
	if _, _, _, valid := tilePosition(Point{85, 14}, ASTER30); valid {
		t.Fatal("ASTER does not cover poles")
	}
}
