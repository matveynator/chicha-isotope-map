package dem

import (
	"encoding/binary"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The test fixtures are small and should exercise actual writes on any test volume.
func testCacheSpaceAvailable(string, uint64) bool { return true }

func TestHeightmapUsesLocalSamplesAndEllipsoid(t *testing.T) {
	directory := t.TempDir()
	writeTestTile(t, directory, "N49E014")
	stop := make(chan struct{})
	cache := startRasterCache(stop, directory, SRTM90, testCacheSpaceAvailable, nil)
	handler, done := heightmapHandler(stop, cache, func(Point) (float64, bool) { return 45, true }, ""), cache.done
	t.Cleanup(func() { <-done })
	t.Cleanup(func() {
		select {
		case <-stop:
		default:
			close(stop)
		}
	})

	for _, test := range []struct {
		path string
		want int
	}{
		{"10/1106/230", http.StatusOK},
		{"10/1106/229", http.StatusOK},
		{"10/1116/230", http.StatusNoContent},
		{"10/2048/230", http.StatusNotFound},
		{"14/0/0", http.StatusNotFound},
	} {
		recorder := httptest.NewRecorder()
		handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, HeightmapPrefix+test.path, nil))
		if recorder.Code != test.want {
			t.Fatalf("%s returned %d, want %d", test.path, recorder.Code, test.want)
		}
		if test.want != http.StatusOK {
			continue
		}
		response := recorder.Body.Bytes()
		if len(response) != heightmapSide*heightmapSide*4 {
			t.Fatalf("heightmap has %d bytes", len(response))
		}
		center := (heightmapSide*32 + 32) * 4
		if height := math.Float32frombits(binary.LittleEndian.Uint32(response[center:])); height != 488 {
			t.Fatalf("center height %f, want 488 m over WGS84", height)
		}
	}
	close(stop)
	<-done
	files, err := os.ReadDir(directory)
	if err != nil || len(files) != 2 {
		t.Fatalf("expected ZIP and validated HGT: %v, %v", files, err)
	}
}

func TestHeightmapWorksWhenDiskCacheCannotBeWritten(t *testing.T) {
	directory := t.TempDir()
	const tile = "N49E014"
	writeTestTile(t, directory, tile)
	archive := filepath.Join(directory, tileFilename(tile, SRTM90))
	for _, path := range []string{rawSRTM90Path(archive), filepath.Join(directory, ".heightmaps")} {
		if err := os.Mkdir(path, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(path, "keep"), []byte("occupied"), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// Block both optional writes while keeping the legacy archive readable.
	if err := os.WriteFile(filepath.Join(directory, ".heightmaps", "10"), []byte("occupied"), 0o600); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	_, handler, done := StartMap(stop, directory, SRTM90, nil, nil, nil,
		func(Point) (float64, bool) { return 45, true }, "test-geoid", nil)
	t.Cleanup(func() { close(stop); <-done })
	for range 2 {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, HeightmapPrefix+"10/1106/230", nil))
		if response.Code != http.StatusOK || response.Body.Len() != heightmapSide*heightmapSide*4 {
			t.Fatalf("unwritable cache broke terrain delivery: %d (%d bytes)", response.Code, response.Body.Len())
		}
	}
	if _, err := os.Stat(archive); err != nil {
		t.Fatal(err)
	}
}

func TestHeightmapDiskCacheRevalidatesSourceFiles(t *testing.T) {
	directory := t.TempDir()
	writeTestTile(t, directory, "N49E014")
	const path = HeightmapPrefix + "10/1106/230"
	open := func() (http.Handler, func()) {
		stop := make(chan struct{})
		cache := startRasterCache(stop, directory, SRTM90, testCacheSpaceAvailable, nil)
		handler := heightmapHandler(stop, cache, func(Point) (float64, bool) { return 45, true }, "test-geoid")
		return handler, func() { close(stop); <-cache.done }
	}
	request := func(handler http.Handler, path, validator string) *httptest.ResponseRecorder {
		t.Helper()
		response := httptest.NewRecorder()
		get := httptest.NewRequest(http.MethodGet, path, nil)
		if validator != "" {
			get.Header.Set("If-None-Match", validator)
		}
		handler.ServeHTTP(response, get)
		return response
	}
	handler, stop := open()
	first := request(handler, path, "")
	stop()
	versioned := first.Header().Get("Content-Location")
	if first.Code != http.StatusOK || versioned == "" {
		t.Fatalf("heightmap failed: %d %v", first.Code, first.Header())
	}
	cachedFile := filepath.Join(directory, ".heightmaps", "10", "1106", "230.bin")
	if stat, err := os.Stat(cachedFile); err != nil || stat.Size() != heightmapDiskHeader+heightmapBytes {
		t.Fatalf("heightmap was not persisted: %v %v", stat, err)
	}

	handler, stop = open()
	defer stop()
	second := request(handler, versioned, "")
	if second.Body.String() != first.Body.String() || !strings.Contains(second.Header().Get("Cache-Control"), "immutable") {
		t.Fatal("versioned terrain should be byte-identical and immutable")
	}
	if response := request(handler, path, first.Header().Get("ETag")); response.Code != http.StatusNotModified || response.Body.Len() != 0 {
		t.Fatalf("ETag revalidation returned %d and %d bytes", response.Code, response.Body.Len())
	}

	if err := os.WriteFile(cachedFile, make([]byte, heightmapDiskHeader+heightmapBytes), 0o600); err != nil {
		t.Fatal(err)
	}
	if rebuilt := request(handler, path, ""); rebuilt.Body.String() != first.Body.String() {
		t.Fatal("corrupt cached payload was used")
	}
	source := filepath.Join(directory, tileFilename("N49E014", SRTM90))
	replaced := time.Now().Add(time.Second)
	if err := os.Chtimes(source, replaced, replaced); err != nil {
		t.Fatal(err)
	}
	if updated := request(handler, path, ""); updated.Header().Get("Content-Location") == versioned {
		t.Fatal("source replacement did not invalidate the terrain revision")
	}
	if response := request(handler, versioned, ""); response.Code != http.StatusNotFound {
		t.Fatalf("obsolete version returned %d", response.Code)
	}
}

func TestSRTMPreparedRasterFallsBackOnCorruption(t *testing.T) {
	directory := t.TempDir()
	name := "N49E014"
	writeTestTile(t, directory, name)
	path := filepath.Join(directory, tileFilename(name, SRTM90))
	initial, fromRaw, err := loadSRTM90(path, name, rawSRTM90Path(path))
	if err != nil || fromRaw {
		t.Fatalf("first read: raw=%t err=%v", fromRaw, err)
	}
	if err := writeCacheFile(rawSRTM90Path(path), initial, testCacheSpaceAvailable); err != nil {
		t.Fatal(err)
	}
	samples, fromRaw, err := loadSRTM90(path, name, rawSRTM90Path(path))
	if err != nil || !fromRaw || initial != samples {
		t.Fatalf("prepared read: raw=%t err=%v", fromRaw, err)
	}
	corrupted := []byte(samples)
	corrupted[0] ^= 0xff
	if err := os.WriteFile(rawSRTM90Path(path), corrupted, 0o600); err != nil {
		t.Fatal(err)
	}
	samples, fromRaw, err = loadSRTM90(path, name, rawSRTM90Path(path))
	if err != nil || fromRaw || initial != samples {
		t.Fatalf("corrupt raw file did not fall back to archive: raw=%t err=%v", fromRaw, err)
	}
}
