package dem

import (
	"archive/zip"
	"encoding/binary"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestTerrainTileCoordinates(t *testing.T) {
	for _, path := range []string{"/api/terrain/-1/0/0.png", "/api/terrain/14/0/0.png", "/api/terrain/7/128/0.png", "/api/terrain/7/0/-1.png", "/api/terrain/7/0/0.jpg"} {
		if _, ok := parseTerrainTile(path); ok {
			t.Errorf("accepted invalid path %s", path)
		}
	}
	if tile, ok := parseTerrainTile("/api/terrain/7/127/0.png"); !ok || tile != (terrainTile{7,127,0}) {
		t.Fatalf("valid tile rejected: %v", tile)
	}
}

func TestTerrariumEncoding(t *testing.T) {
	for _, h := range []float64{-420.5, 0, 1250.25, 8848.875} {
		c := terrarium(h)
		got := float64(c.R)*256 + float64(c.G) + float64(c.B)/256 - 32768
		if got != h { t.Errorf("height %v decoded as %v", h, got) }
	}
}

func TestTerrainUsesExistingLocalDEM(t *testing.T) {
	dir := t.TempDir()
	// At z=13, tile 4096/4095 is wholly inside N00E000.
	name := "N00E000"
	file, err := os.Create(filepath.Join(dir, name+".hgt.zip"))
	if err != nil { t.Fatal(err) }
	archive := zip.NewWriter(file)
	entry, err := archive.Create(name+".hgt")
	if err != nil { t.Fatal(err) }
	row := make([]byte,1201*2)
	for i := 0; i < 1201; i++ { binary.BigEndian.PutUint16(row[i*2:], 1234) }
	for i := 0; i < 1201; i++ {
		if _, err := entry.Write(row); err != nil { t.Fatal(err) }
	}
	if err := archive.Close(); err != nil { t.Fatal(err) }
	if err := file.Close(); err != nil { t.Fatal(err) }
	stop := make(chan struct{})
	defer close(stop)
	handler := TerrainHandler(stop, dir, SRTM90)
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet,"/api/terrain/13/4096/4095.png",nil))
	if response.Code != http.StatusOK { t.Fatalf("response status %d: %s",response.Code,response.Body.String()) }
	img, err := png.Decode(response.Body)
	if err != nil { t.Fatal(err) }
	if img.Bounds().Dx() != terrainSize { t.Fatalf("incorrect tile size %v", img.Bounds()) }
	want := terrarium(1234)
	r,g,b,_ := img.At(64,64).RGBA()
	if uint8(r>>8)!=want.R || uint8(g>>8)!=want.G || uint8(b>>8)!=want.B { t.Fatalf("incorrect terrain pixel %d/%d/%d",r,g,b) }
	entries, err := os.ReadDir(dir)
	if err != nil { t.Fatal(err) }
	if len(entries)!=1 { t.Fatalf("unexpected files written: %v",entries) }
}
