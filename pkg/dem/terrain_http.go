package dem

import (
	"bytes"
	"container/list"
	"encoding/binary"
	"errors"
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
const terrainMaxRequests = 8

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

type terrainRequest struct {
	key terrainTile
	cancel <-chan struct{}
	reply chan<- terrainReply
}
type terrainReply struct {
	data []byte
	err error
}

// TerrainHandler uses an independent worker that owns both caches. No disk
// writes, downloader requests, or enrichment service calls are made here.
func TerrainHandler(stop <-chan struct{}, directory string, model Model) http.Handler {
	requests := make(chan terrainRequest)
	pending := make(chan struct{}, terrainMaxRequests)
	go serveTerrain(stop, requests, directory, model)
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
		// Reject excess requests before allocating timers or waiting on the worker.
		select {
		case pending <- struct{}{}:
			defer func() { <-pending }()
		default:
			w.Header().Set("Retry-After", "1")
			http.Error(w, "terrain busy", http.StatusServiceUnavailable)
			return
		}
		reply := make(chan terrainReply, 1)
		wait := time.NewTimer(2*time.Second)
		defer wait.Stop()
		select {
		case requests <- terrainRequest{key, r.Context().Done(), reply}:
		case <-r.Context().Done():
			return
		case <-stop:
			http.Error(w, "terrain unavailable", http.StatusServiceUnavailable)
			return
		case <-wait.C:
			w.Header().Set("Retry-After", "1")
			http.Error(w, "terrain busy", http.StatusServiceUnavailable)
			return
		}
		select {
		case result := <-reply:
			if result.err != nil {
				http.Error(w, "terrain unavailable", http.StatusServiceUnavailable)
				return
			}
			w.Header().Set("Content-Type", "image/png")
			w.Header().Set("Cache-Control", "no-store")
			_, _ = w.Write(result.data)
		case <-r.Context().Done():
		case <-stop:
			http.Error(w, "terrain unavailable", http.StatusServiceUnavailable)
		}
	})
}

func serveTerrain(stop <-chan struct{}, requests <-chan terrainRequest, directory string, model Model) {
	var rasters []cachedTile
	cache := list.New()
	index := make(map[terrainTile]*list.Element)
	size := 0
	for {
		select {
		case <-stop:
			return
		case request := <-requests:
			if cancelled(stop, request.cancel) { continue }
			key, now := request.key, time.Now()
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
				data, err = renderTerrain(stop, request.cancel, directory, model, key, &rasters)
				if err != nil {
					request.reply <- terrainReply{err:err}
					continue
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
			request.reply <- terrainReply{data:data}
		}
	}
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
	if math.IsNaN(height) {
		height = 0
	}
	v := uint32(math.Round(math.Max(0, math.Min(16777215, (height+32768)*256))))
	var encoded [4]byte
	binary.BigEndian.PutUint32(encoded[:], v)
	return color.NRGBA{R: encoded[1], G: encoded[2], B: encoded[3], A: 255}
}

func renderTerrain(stop, done <-chan struct{}, directory string, model Model, tile terrainTile, rasters *[]cachedTile) ([]byte, error) {
	img := image.NewNRGBA(image.Rect(0, 0, terrainSize, terrainSize))
	flat := terrarium(0)
	groups := make(map[string][]terrainPixel)
	n := math.Exp2(float64(tile.z))
	for y := 0; y < terrainSize; y++ {
		if cancelled(stop, done) { return nil, errors.New("terrain request cancelled") }
		v := (float64(tile.y)+(float64(y)+0.5)/terrainSize)/n
		lat := math.Atan(math.Sinh(math.Pi*(1-2*v)))*180/math.Pi
		for x := 0; x < terrainSize; x++ {
			img.SetNRGBA(x, y, flat)
			// Avoid scanning thousands of native DEM files for world-scale tiles.
			if tile.z < terrainMinZoom { continue }
			u := (float64(tile.x)+(float64(x)+0.5)/terrainSize)/n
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
		if cancelled(stop, done) { return nil, errors.New("terrain request cancelled") }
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
