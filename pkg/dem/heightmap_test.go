package dem

import (
	"encoding/binary"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
)

func TestHeightmapUsesLocalSamplesAndEllipsoid(t *testing.T) {
	directory := t.TempDir()
	writeTestTile(t, directory, "N49E014")
	stop := make(chan struct{})
	handler, done := HeightmapHandler(stop, directory, SRTM90, func(Point) (float64, bool) { return 45, true })
	defer func() { close(stop); <-done }()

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
	files, err := os.ReadDir(directory)
	if err != nil || len(files) != 1 {
		t.Fatalf("heightmap wrote files: %v, %v", files, err)
	}
}
