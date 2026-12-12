package dem

import (
	"encoding/binary"
	"io"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

const HeightmapPrefix = "/api/cesium-terrain/"
const heightmapSide = 65
const heightmapMinLevel = 7
const heightmapMaxLevel = 13

type heightmapTile struct{ level, x, y int }

type heightmapRequest struct {
	tile  heightmapTile
	done  <-chan struct{}
	reply chan<- string
}

type heightmapCacheEntry struct {
	tile    heightmapTile
	payload string
	expires time.Time
}

// HeightmapHandler reads the configured model through a single cache owner.
// Tile bytes are immutable and may outlive their cache entry while HTTP writes them.
func HeightmapHandler(stop <-chan struct{}, directory string, model Model, undulation func(Point) (float64, bool)) (http.Handler, <-chan struct{}) {
	queue := make(chan heightmapRequest)
	admission := make(chan struct{}, 8)
	done := make(chan struct{})
	go func() {
		defer close(done)
		serveHeightmaps(stop, queue, directory, model, undulation)
	}()
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet {
			writer.Header().Set("Allow", http.MethodGet)
			http.Error(writer, "method not allowed", http.StatusMethodNotAllowed)
			return
		}
		tile, valid := parseHeightmapTile(request.URL.Path)
		if !valid {
			http.NotFound(writer, request)
			return
		}
		writer.Header().Set("Cache-Control", "no-store")
		select {
		case admission <- struct{}{}:
			defer func() { <-admission }()
		default:
			writer.Header().Set("Retry-After", "1")
			http.Error(writer, "terrain busy", http.StatusServiceUnavailable)
			return
		}
		disconnected := request.Context().Done()
		reply := make(chan string, 1)
		select {
		case queue <- heightmapRequest{tile: tile, done: disconnected, reply: reply}:
		case <-disconnected:
			return
		case <-stop:
			http.Error(writer, "terrain unavailable", http.StatusServiceUnavailable)
			return
		}
		select {
		case payload := <-reply:
			if payload == "" {
				writer.WriteHeader(http.StatusNoContent)
				return
			}
			writer.Header().Set("Content-Type", "application/octet-stream")
			_, _ = io.WriteString(writer, payload)
		case <-disconnected:
		case <-stop:
			http.Error(writer, "terrain unavailable", http.StatusServiceUnavailable)
		}
	}), done
}

func parseHeightmapTile(path string) (heightmapTile, bool) {
	suffix, ok := strings.CutPrefix(path, HeightmapPrefix)
	fields := strings.Split(suffix, "/")
	if !ok || len(fields) != 3 {
		return heightmapTile{}, false
	}
	level, levelError := strconv.Atoi(fields[0])
	x, xError := strconv.Atoi(fields[1])
	y, yError := strconv.Atoi(fields[2])
	if levelError != nil || xError != nil || yError != nil || level < heightmapMinLevel || level > heightmapMaxLevel {
		return heightmapTile{}, false
	}
	return heightmapTile{level, x, y}, x >= 0 && x < 2<<level && y >= 0 && y < 1<<level
}

func serveHeightmaps(stop <-chan struct{}, requests <-chan heightmapRequest, directory string, model Model, undulation func(Point) (float64, bool)) {
	var rasters []cachedTile
	var copernicusGeoid *geoidGrid
	nextGeoidRead := time.Time{}
	if model == Copernicus30 {
		undulation = func(point Point) (float64, bool) {
			if copernicusGeoid == nil && time.Now().After(nextGeoidRead) {
				copernicusGeoid, _ = loadGeoid(directory)
				nextGeoidRead = time.Now().Add(time.Minute)
			}
			if copernicusGeoid == nil {
				return 0, false
			}
			return copernicusGeoid.at(point), true
		}
	}
	// A fixed-size ring bounds both positive and negative entries.
	cache := make([]heightmapCacheEntry, 256)
	cacheIndex := make(map[heightmapTile]int, len(cache))
	next := 0
	for {
		select {
		case <-stop:
			return
		case request := <-requests:
			if cancelled(stop, request.done) {
				continue
			}
			if index, found := cacheIndex[request.tile]; found && time.Now().Before(cache[index].expires) {
				request.reply <- cache[index].payload
				continue
			}
			payload := renderHeightmap(stop, request.done, request.tile, directory, model, undulation, &rasters)
			if cancelled(stop, request.done) {
				continue
			}
			index, found := cacheIndex[request.tile]
			if !found {
				index = next
				delete(cacheIndex, cache[index].tile)
				next = (next + 1) % len(cache)
			}
			cacheIndex[request.tile] = index
			cache[index] = heightmapCacheEntry{request.tile, payload, time.Now().Add(time.Minute)}
			request.reply <- payload
		}
	}
}

func renderHeightmap(stop, done <-chan struct{}, tile heightmapTile, directory string, model Model, undulation func(Point) (float64, bool), cache *[]cachedTile) string {
	if undulation == nil {
		return ""
	}
	payload := make([]byte, heightmapSide*heightmapSide*4)
	step := math.Ldexp(180, -tile.level)
	west := -180 + float64(tile.x)*step
	north := 90 - float64(tile.y)*step
	files := make(map[string]raster)
	validSamples := 0
	for row := range heightmapSide {
		if cancelled(stop, done) {
			return ""
		}
		for column := range heightmapSide {
			point := Point{Lat: north - step*float64(row)/(heightmapSide-1), Lon: west + step*float64(column)/(heightmapSide-1)}
			height := float32(math.NaN())
			name, nativeRow, nativeColumn, valid := tilePosition(point, model)
			if valid {
				samples, found := files[name]
				if !found {
					samples, _ = cachedSamples(directory, name, model, 2, cache)
					files[name] = samples
				}
				if samples.width > 0 {
					elevation := samples.at(nativeRow/float64(model.side()-1), nativeColumn/float64(model.side()-1))
					if elevation.Valid {
						if offset, known := undulation(point); known {
							height = float32(elevation.Metres + offset)
							validSamples++
						}
					}
				}
			}
			binary.LittleEndian.PutUint32(payload[(row*heightmapSide+column)*4:], math.Float32bits(height))
		}
	}
	if validSamples == 0 {
		return ""
	}
	return string(payload)
}
