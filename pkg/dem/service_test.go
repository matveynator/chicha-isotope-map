package dem

import (
	"archive/zip"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestTilePosition(t *testing.T) {
	for _, test := range []struct {
		point Point
		high bool
		name string
		row, column float64
	}{
		{Point{49.5, 14.5}, false, "N49E014", 600, 600},
		{Point{-0.5, -0.5}, false, "S01W001", 600, 600},
		{Point{49.5, 14.5}, true, "N49E014", 1800, 1800},
		{Point{80.5, 14.5}, true, "N80E014", 1800, 1800},
	} {
		name, row, column, valid := tilePosition(test.point, test.high)
		if !valid || name != test.name || row != test.row || column != test.column {
			t.Fatalf("unexpected tile position: %s %f %f %v", name, row, column, valid)
		}
	}
	if _, _, _, valid := tilePosition(Point{80, 14}, false); valid {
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

func writeTestTile(t *testing.T, directory, name string, high bool) {
	t.Helper()
	side := gridSide(high)
	samples := make([]byte, side*side*2)
	for offset := 0; offset < len(samples); offset += 2 {
		binary.BigEndian.PutUint16(samples[offset:], 443)
	}
	file, err := os.Create(filepath.Join(directory, tileFilename(name, high)))
	if err != nil { t.Fatal(err) }
	if high {
		writer := gzip.NewWriter(file)
		if _, err := writer.Write(samples); err != nil { t.Fatal(err) }
		if err := writer.Close(); err != nil { t.Fatal(err) }
	} else {
		writer := zip.NewWriter(file)
		entry, err := writer.Create(name+".hgt")
		if err != nil { t.Fatal(err) }
		if _, err := entry.Write(samples); err != nil { t.Fatal(err) }
		if err := writer.Close(); err != nil { t.Fatal(err) }
	}
	if err := file.Close(); err != nil { t.Fatal(err) }
}

func TestElevationService(t *testing.T) {
	for _, high := range []bool{false, true} {
		directory := t.TempDir()
		writeTestTile(t, directory, "N49E014", high)
		stop := make(chan struct{})
		complete := make(chan struct{})
		priority := make(chan string, 2)
		requests, done := Start(stop, directory, high, priority, complete)
		reply := make(chan Result, 1)
		session := make(chan struct{})
		select {
		case requests <- Request{Points: []Point{{49.5, 14.5}, {49.5, 15.5}}, Session: session, Reply: reply}:
		case <-time.After(5*time.Second):
			t.Fatal("worker did not accept the request")
		}
		select {
		case result := <-reply:
			if !errors.Is(result.Err, ErrDownloading) || !result.Elevations[0].Valid || result.Elevations[0].Metres != 443 || result.Elevations[1].Valid {
				t.Fatalf("unexpected elevation response: %+v", result)
			}
		case <-time.After(5*time.Second):
			t.Fatal("worker did not return elevations")
		}
		select {
		case name := <-priority:
			if name != "N49E015" { t.Fatalf("unexpected requested tile %s", name) }
		default:
			t.Fatal("missing tile was not prioritized")
		}
		close(session)
		close(stop)
		<-done
	}
}
