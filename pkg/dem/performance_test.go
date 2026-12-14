package dem

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
)

func BenchmarkHeightmapRegion(b *testing.B) {
	directory := b.TempDir()
	requests := make([]*http.Request, 0, 64)
	for longitude := 12; longitude < 20; longitude++ {
		writeTestTile(b, directory, fmt.Sprintf("N49E%03d", longitude))
		for offset := range 8 {
			x := (longitude+180)*1024/180 + 1 + offset%4
			y := 229 + offset/4
			requests = append(requests, httptest.NewRequest(http.MethodGet, fmt.Sprintf("%s10/%d/%d", HeightmapPrefix, x, y), nil))
		}
	}
	stop := make(chan struct{})
	handler, done := HeightmapHandler(stop, directory, SRTM90, func(Point) (float64, bool) { return 45, true })
	b.Cleanup(func() { close(stop); <-done })
	b.ReportAllocs()
	b.ResetTimer()
	for index := range b.N {
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, requests[index%len(requests)])
		if response.Code != http.StatusOK {
			b.Fatalf("terrain HTTP %d for %s", response.Code, requests[index%len(requests)].URL)
		}
	}
}
