package dem

import (
	"bytes"
	"container/list"
	"context"
	"image"
	"image/color"
	"image/png"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const terrainSize = 128
const terrainMinZoom = 7
const terrainMaxZoom = 13
const terrainCacheBytes = 8 << 20

type terrainTile struct{ z, x, y int }
type terrainCacheEntry struct {
	key terrainTile
	data []byte
	expires time.Time
}
type terrainPixel struct {
	x, y int
	row, column float64
}

// TerrainHandler reads the existing DEM independently of track enrichment.
// It never downloads or writes files. A single nonblocking gate owns all
// raster and encoded tile caches; excess concurrent misses are rejected.
func TerrainHandler(directory string, model Model) http.Handler {
	gate := make(chan struct{}, 1)
	var rasters []cachedTile
	cache := list.New()
	index := make(map[terrainTile]*list.Element)
	size := 0
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", http.MethodGet)
			http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		key, valid := parseTerrainTile(r.URL.Path)
		if !valid {
			http.NotFound(w, r)
			return
		}
		select {
		case gate <- struct{}{}:
			defer func() { <-gate }()
		case <-r.Context().Done():
			return
		case <-time.After(2*time.Second):
			w.Header().Set("Retry-After", "1")
			http.Error(w, "terrain busy", http.StatusServiceUnavailable)
			return
		}
		now := time.Now()
		var data []byte
		if element := index[key]; element != nil {
			entry := element.Value.(terrainCacheEntry)
			if now.Before(entry.expires) {
				data = entry.data
				cache.MoveToFront(element)
			} else {
				size -= len(entry.data)
				cache.Remove(element)
				delete(index, key)
			}
		}
		if data == nil {
			var err error
			data, err = renderTerrain(r.Context(), directory, model, key, &rasters)
			if err != nil {
				if r.Context().Err() == nil {
					http.Error(w, "terrain unavailable", http.StatusServiceUnavailable)
				}
				return
			}
			for size+len(data) > terrainCacheBytes || cache.Len() >= 512 {
				last := cache.Back()
				if last == nil { break }
				entry := last.Value.(terrainCacheEntry)
				delete(index, entry.key)
				size -= len(entry.data)
				cache.Remove(last)
			}
			if len(data) <= terrainCacheBytes {
				index[key] = cache.PushFront(terrainCacheEntry{key, data, now.Add(time.Minute)})
				size += len(data)
			}
		}
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Cache-Control", "no-store")
		_, _ = w.Write(data)
	})
}

func parseTerrainTile(path string) (terrainTile, bool) {
	parts := strings.Split(strings.TrimPrefix(path, "/api/terrain/"), "/")
	if len(parts) != 3 || !strings.HasSuffix(parts[2], ".png") {
		return terrainTile{}, false
	}
	z, e1 := strconv.Atoi(parts[0])
	x, e2 := strconv.Atoi(parts[1])
	y, e3 := strconv.Atoi(strings.TrimSuffix(parts[2], ".png"))
	if e1 != nil || e2 != nil || e3 != nil || z < 0 || z > terrainMaxZoom {
		return terrainTile{}, false
	}
	n := 1 << z
	return terrainTile{z, x, y}, x >= 0 && y >= 0 && x < n && y < n
}

func terrarium(height float64) color.NRGBA {
	v := int(math.Round(math.Max(0, math.Min(16777215, (height+32768)*256))))
	return color.NRGBA{R: uint8(v >> 16), G: uint8(v >> 8), B: uint8(v), A: 255}
}

func renderTerrain(ctx context.Context, directory string, model Model, tile terrainTile, rasters *[]cachedTile) ([]byte, error) {
	img := image.NewNRGBA(image.Rect(0, 0, terrainSize, terrainSize))
	flat := terrarium(0)
	groups := make(map[string][]terrainPixel)
	n := math.Exp2(float64(tile.z))
	for y := 0; y < terrainSize; y++ {
		if err := ctx.Err(); err != nil { return nil, err }
		for x := 0; x < terrainSize; x++ {
			img.SetNRGBA(x, y, flat)
			// Avoid scanning thousands of native DEM files for world-scale tiles.
			if tile.z < terrainMinZoom { continue }
			u := (float64(tile.x)+(float64(x)+0.5)/terrainSize)/n
			v := (float64(tile.y)+(float64(y)+0.5)/terrainSize)/n
			lat := math.Atan(math.Sinh(math.Pi*(1-2*v)))*180/math.Pi
			name, row, column, ok := tilePosition(Point{Lat:lat, Lon:u*360-180}, model)
			if ok {
				groups[name] = append(groups[name], terrainPixel{x,y,row,column})
			}
		}
	}
	// Group by native file so adjacent pixels never repeatedly decompress it.
	limit := 2
	if model != SRTM90 { limit = 1 }
	for name, pixels := range groups {
		if err := ctx.Err(); err != nil { return nil, err }
		samples, err := cachedSamples(directory, name, model, limit, rasters)
		if err != nil { continue }
		for _, pixel := range pixels {
			h := samples.at(pixel.row/float64(model.side()-1), pixel.column/float64(model.side()-1))
			if h.Valid { img.SetNRGBA(pixel.x, pixel.y, terrarium(h.Metres)) }
		}
	}
	var output bytes.Buffer
	err := (&png.Encoder{CompressionLevel:png.BestSpeed}).Encode(&output, img)
	return output.Bytes(), err
}
