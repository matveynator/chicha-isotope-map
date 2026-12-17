package dem

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/matveynator/chicha-isotope-map/pkg/profiler"
)

const HeightmapPrefix = "/api/cesium-terrain/"
const heightmapSide = 65
const heightmapMinLevel = 7
const heightmapMaxLevel = 13
const heightmapFormat = "float32-ellipsoid-v1"
const heightmapDiskHeader = 2*sha256.Size + 1
const heightmapBytes = heightmapSide * heightmapSide * 4

type heightmapTile struct{ level, x, y int }

// StartMap shares immutable decoded rasters between the relief renderer and
// enrichment. The elevation-only entry point also uses the same cache design.
func StartMap(stop <-chan struct{}, directory string, model Model, priority chan<- string, coverage <-chan map[string]struct{}, downloaded <-chan struct{}, undulation func(Point) (float64, bool), geoidRevision string, logf func(string, ...any)) (chan<- Request, http.Handler, <-chan struct{}) {
	cache := startRasterCache(stop, directory, model, diskSpaceAvailable, logf)
	requests, elevationDone := startElevation(stop, cache, priority, coverage, downloaded)
	handler := heightmapHandler(stop, cache, undulation, geoidRevision)
	done := make(chan struct{})
	go func() {
		defer close(done)
		<-elevationDone
		<-cache.done
	}()
	return requests, handler, done
}

func HeightmapHandler(stop <-chan struct{}, directory string, model Model, undulation func(Point) (float64, bool)) (http.Handler, <-chan struct{}) {
	cache := startRasterCache(stop, directory, model, diskSpaceAvailable, nil)
	return heightmapHandler(stop, cache, undulation, ""), cache.done
}

func heightmapHandler(stop <-chan struct{}, cache rasterCache, undulation func(Point) (float64, bool), geoidRevision string) http.Handler {
	admission := make(chan struct{}, 8)
	renderers := make(chan struct{}, 2)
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
		trace := request.Context()
		select {
		case admission <- struct{}{}:
			defer func() { <-admission }()
		default:
			profiler.Count(trace, "dem/admission-rejected", 1)
			writer.Header().Set("Retry-After", "1")
			http.Error(writer, "terrain busy", http.StatusServiceUnavailable)
			return
		}

		queued := time.Now()
		select {
		case renderers <- struct{}{}:
		case <-trace.Done():
			return
		case <-stop:
			http.Error(writer, "terrain unavailable", http.StatusServiceUnavailable)
			return
		}
		profiler.Stage(trace, "dem/queue", queued, time.Since(queued))
		payload, revision, complete := loadHeightmap(stop, request, cache, tile, undulation, geoidRevision, cache.geoid)
		<-renderers
		if cancelled(stop, trace.Done()) {
			return
		}
		if payload == "" {
			writer.WriteHeader(http.StatusNoContent)
			return
		}
		requestedRevision := request.URL.Query().Get("v")
		if requestedRevision != "" && requestedRevision != revision {
			http.NotFound(writer, request)
			return
		}
		if complete && requestedRevision == revision && revision != "" {
			writer.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
		} else if complete {
			writer.Header().Set("Cache-Control", "public, max-age=60, must-revalidate")
		}
		if revision != "" && complete {
			writer.Header().Set("Content-Location", fmt.Sprintf("%s%d/%d/%d?v=%s", HeightmapPrefix, tile.level, tile.x, tile.y, revision))
		}
		digest := sha256.Sum256([]byte(payload))
		writer.Header().Set("ETag", `"`+hex.EncodeToString(digest[:])+`"`)
		writer.Header().Set("Content-Type", "application/octet-stream")
		etag := writer.Header().Get("ETag")
		if request.Header.Get("If-None-Match") == etag && complete {
			profiler.Count(trace, "dem/heightmap-validator-hit", 1)
		}
		http.ServeContent(writer, request, "terrain", time.Time{}, strings.NewReader(payload))
	})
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

type heightmapGrid struct {
	lat, lon [heightmapSide]float64
}

func makeHeightmapGrid(tile heightmapTile) heightmapGrid {
	var grid heightmapGrid
	step := math.Ldexp(180, -tile.level)
	west := -180 + float64(tile.x)*step
	north := 90 - float64(tile.y)*step
	for index := range heightmapSide {
		grid.lat[index] = north - step*float64(index)/(heightmapSide-1)
		grid.lon[index] = west + step*float64(index)/(heightmapSide-1)
	}
	return grid
}

func loadHeightmap(stop <-chan struct{}, request *http.Request, cache rasterCache, tile heightmapTile, undulation func(Point) (float64, bool), geoidRevision string, geoid chan<- geoidRequest) (string, string, bool) {
	trace := request.Context()
	grid := makeHeightmapGrid(tile)
	coordinates := grid.rasterCoordinates(cache.model)
	names := make([]string, 0, len(coordinates))
	for _, name := range coordinates {
		names = append(names, name)
	}
	slices.Sort(names)
	fingerprint := sha256.New()
	fmt.Fprintf(fingerprint, "%s/%s/%s/%d/%d/%d", heightmapFormat, cache.model, geoidRevision, tile.level, tile.x, tile.y)
	sources := make(map[string]rasterSource, len(names))
	for _, name := range names {
		source, err := localRasterSource(cache.directory, name, cache.model)
		if err != nil {
			fmt.Fprintf(fingerprint, "/%s:missing", name)
		} else {
			sources[name] = source
			fmt.Fprintf(fingerprint, "/%s:%d:%d", name, source.size, source.modified)
		}
	}
	persist := geoidRevision != ""
	if cache.model == Copernicus30 {
		geoidPath := filepath.Join(cache.directory, geoidFilename)
		if info, err := os.Stat(geoidPath); err == nil {
			fmt.Fprintf(fingerprint, "/%d:%d", info.Size(), info.ModTime().UnixNano())
		} else {
			return "", "", false
		}
	}
	fingerprintBytes := fingerprint.Sum(nil)
	revision := hex.EncodeToString(fingerprintBytes)
	destination := filepath.Join(cache.directory, ".heightmaps", strconv.Itoa(tile.level), strconv.Itoa(tile.x), strconv.Itoa(tile.y)+".bin")
	if persist {
		if payload, complete := readHeightmapCache(destination, string(fingerprintBytes)); payload != "" {
			profiler.Count(trace, "dem/heightmap-disk-hit", 1)
			profiler.Count(trace, "dem/tile-hit", 1)
			return payload, revision, complete
		}
	}
	rasters := make(map[rasterCoordinate]raster, len(names))
	complete := true
	stable := true
	for coordinate, name := range coordinates {
		samples, err := cache.load(trace.Done(), name, rasterInteractive, trace)
		if err != nil {
			complete = false
			stable = stable && errors.Is(err, os.ErrNotExist)
			continue
		}
		rasters[coordinate] = samples
	}
	if cache.model == Copernicus30 {
		grid := requestTerrainGeoid(stop, trace.Done(), geoid)
		if grid == nil {
			return "", "", false
		}
		undulation = func(point Point) (float64, bool) { return grid.at(point), true }
	}
	profiler.Count(trace, "dem/tile-miss", 1)
	started := time.Now()
	payload := renderHeightmap(stop, trace.Done(), grid, cache.model, undulation, rasters)
	profiler.Stage(trace, "dem/render", started, time.Since(started))
	if persist && stable && payload != "" && !cancelled(stop, trace.Done()) {
		for _, name := range names {
			current, err := localRasterSource(cache.directory, name, cache.model)
			if current != sources[name] || err != nil && !errors.Is(err, os.ErrNotExist) {
				return payload, "", false
			}
		}
		digest := sha256.Sum256([]byte(payload))
		completeByte := byte(0)
		if complete {
			completeByte = 1
		}
		header := append(fingerprintBytes, digest[:]...)
		header = append(header, completeByte)
		cache.prepare(destination, string(header)+payload, false)
	}
	return payload, revision, complete && payload != ""
}

type rasterCoordinate struct{ south, west int }

func (grid heightmapGrid) rasterCoordinates(model Model) map[rasterCoordinate]string {
	latitudes := make(map[int]struct{})
	longitudes := make(map[int]struct{})
	for index := range heightmapSide {
		if coordinate, _, _, valid := locateRaster(Point{grid.lat[index], 0}, model); valid {
			latitudes[coordinate.south] = struct{}{}
		}
		coordinate, _, _, _ := locateRaster(Point{0, grid.lon[index]}, model)
		longitudes[coordinate.west] = struct{}{}
	}
	found := make(map[rasterCoordinate]string, len(latitudes)*len(longitudes))
	for south := range latitudes {
		for west := range longitudes {
			coordinate := rasterCoordinate{south, west}
			found[coordinate] = coordinate.name()
		}
	}
	return found
}

func readHeightmapCache(path, fingerprint string) (string, bool) {
	info, err := os.Stat(path)
	if err != nil || info.Size() != heightmapDiskHeader+heightmapBytes {
		return "", false
	}
	// #nosec G304 -- path is assembled from validated integer coordinates.
	file, err := os.Open(path)
	if err != nil {
		return "", false
	}
	defer file.Close()
	buffer, err := readSamples(file, heightmapDiskHeader+heightmapBytes, "heightmap cache")
	if err != nil || string(buffer[:sha256.Size]) != fingerprint {
		return "", false
	}
	payload := buffer[heightmapDiskHeader:]
	digest := sha256.Sum256(payload)
	if string(digest[:]) != string(buffer[sha256.Size:2*sha256.Size]) {
		return "", false
	}
	return string(payload), buffer[heightmapDiskHeader-1] == 1
}

func renderHeightmap(stop, session <-chan struct{}, grid heightmapGrid, model Model, undulation func(Point) (float64, bool), rasters map[rasterCoordinate]raster) string {
	if undulation == nil || len(rasters) == 0 {
		return ""
	}
	payload := make([]byte, heightmapBytes)
	validSamples := 0
	for row, latitude := range grid.lat {
		if cancelled(stop, session) {
			return ""
		}
		for column, longitude := range grid.lon {
			point := Point{latitude, longitude}
			height := float32(math.NaN())
			coordinate, nativeRow, nativeColumn, valid := locateRaster(point, model)
			if samples := rasters[coordinate]; valid && samples.width > 0 {
				elevation := samples.at(nativeRow/float64(model.side()-1), nativeColumn/float64(model.side()-1))
				if elevation.Valid {
					if offset, known := undulation(point); known {
						height = float32(elevation.Metres + offset)
						validSamples++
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
