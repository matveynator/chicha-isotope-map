// Package dem reads local elevation tiles without a GIS runtime.
package dem

import (
	"archive/zip"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
)

const (
	lowSide = 1201
	highSide = 3601
)

var ErrDownloading = errors.New("DEM tile not yet available")

type Point struct {
	Lat, Lon float64
}

type Elevation struct {
	Metres float64
	Valid bool
}

type Request struct {
	Points []Point
	Session <-chan struct{}
	Reply chan<- Result
}

type Result struct {
	Elevations []Elevation
	Err error
}

type cachedTile struct {
	name string
	samples []byte
}

// Start gives one goroutine exclusive ownership of the decompressed tile cache.
// The downloader publishes immutable compressed files by rename, never modifying them.
func Start(stop <-chan struct{}, directory string, high bool, priority chan<- string, downloaded <-chan struct{}) (chan<- Request, <-chan struct{}) {
	requests := make(chan Request)
	done := make(chan struct{})
	go func() {
		defer close(done)
		cacheLimit := 8
		if high {
			cacheLimit = 2
		}
		cache := make([]cachedTile, 0, cacheLimit)
		for {
			select {
			case <-stop:
				return
			case request, open := <-requests:
				if !open {
					return
				}
				if request.Reply == nil || cancelled(stop, request.Session) {
					continue
				}
				result := Result{Elevations: make([]Elevation, len(request.Points))}
				for index, point := range request.Points {
					if cancelled(stop, request.Session) {
						break
					}
					name, row, column, valid := tilePosition(point, high)
					if !valid {
						continue
					}
					samples, err := cachedSamples(directory, name, high, cacheLimit, &cache)
					if errors.Is(err, os.ErrNotExist) {
						if downloaded != nil {
							select {
							case <-downloaded:
							default:
								result.Err = ErrDownloading
								select {
								case priority <- name:
								default:
								}
							}
						}
						continue
					}
					if err != nil {
						result.Err = err
						break
					}
					result.Elevations[index] = interpolate(samples, row, column, gridSide(high))
				}
				select {
				case <-stop:
					return
				case <-request.Session:
				case request.Reply <- result:
				}
			}
		}
	}()
	return requests, done
}

func cancelled(stop, session <-chan struct{}) bool {
	select {
	case <-stop:
		return true
	case <-session:
		return true
	default:
		return false
	}
}

func tilePosition(point Point, high bool) (string, float64, float64, bool) {
	if math.IsNaN(point.Lat) || math.IsNaN(point.Lon) ||
		point.Lat < -90 || point.Lat > 90 || (!high && (point.Lat < -56 || point.Lat >= 60)) || point.Lon < -180 || point.Lon > 180 {
		return "", 0, 0, false
	}
	if point.Lat == 90 {
		point.Lat = math.Nextafter(90, 0)
	}
	if point.Lon == 180 {
		point.Lon = -180
	}
	south, west := int(math.Floor(point.Lat)), int(math.Floor(point.Lon))
	latPrefix, lonPrefix := 'N', 'E'
	latDegrees, lonDegrees := south, west
	if south < 0 {
		latPrefix, latDegrees = 'S', -south
	}
	if west < 0 {
		lonPrefix, lonDegrees = 'W', -west
	}
	name := fmt.Sprintf("%c%02d%c%03d", latPrefix, latDegrees, lonPrefix, lonDegrees)
	steps := float64(gridSide(high)-1)
	return name, (float64(south+1)-point.Lat)*steps, (point.Lon-float64(west))*steps, true
}

func cachedSamples(directory, name string, high bool, cacheLimit int, cache *[]cachedTile) ([]byte, error) {
	for index, tile := range *cache {
		if tile.name == name {
			copy((*cache)[index:], (*cache)[index+1:])
			(*cache)[len(*cache)-1] = tile
			return tile.samples, nil
		}
	}
	samples, err := readTile(filepath.Join(directory, tileFilename(name, high)), name, high)
	if err != nil {
		return nil, err
	}
	if len(*cache) == cacheLimit {
		copy(*cache, (*cache)[1:])
		*cache = (*cache)[:cacheLimit-1]
	}
	*cache = append(*cache, cachedTile{name, samples})
	return samples, nil
}

func gridSide(high bool) int {
	if high {
		return highSide
	}
	return lowSide
}

func tileFilename(name string, high bool) string {
	if high {
		return name + ".hgt.gz"
	}
	return name + ".hgt.zip"
}

func readTile(path, name string, high bool) ([]byte, error) {
	side := gridSide(high)
	tileBytes := side*side*2
	if high {
		file, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer file.Close()
		reader, err := gzip.NewReader(file)
		if err != nil {
			return nil, err
		}
		defer reader.Close()
		return readSamples(reader, tileBytes, name)
	}
	archive, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer archive.Close()
	for _, entry := range archive.File {
		if filepath.Base(entry.Name) != name+".hgt" {
			continue
		}
		if entry.UncompressedSize64 != uint64(tileBytes) {
			return nil, fmt.Errorf("invalid SRTM3 tile size: %s", name)
		}
		reader, err := entry.Open()
		if err != nil {
			return nil, err
		}
		samples, err := readSamples(reader, tileBytes, name)
		reader.Close()
		return samples, err
	}
	return nil, fmt.Errorf("SRTM3 archive lacks %s.hgt", name)
}

func readSamples(reader io.Reader, tileBytes int, name string) ([]byte, error) {
	samples, err := io.ReadAll(io.LimitReader(reader, int64(tileBytes)+1))
	if err != nil {
		return nil, err
	}
	if len(samples) != tileBytes {
		return nil, fmt.Errorf("invalid DEM tile size: %s", name)
	}
	return samples, nil
}

func interpolate(samples []byte, row, column float64, side int) Elevation {
	row = math.Max(0, math.Min(float64(side-1), row))
	column = math.Max(0, math.Min(float64(side-1), column))
	y, x := min(int(row), side-2), min(int(column), side-2)
	dy, dx := row-float64(y), column-float64(x)
	weights := [4]float64{(1-dy)*(1-dx), (1-dy)*dx, dy*(1-dx), dy*dx}
	offsets := [4]int{y*side+x, y*side+x+1, (y+1)*side+x, (y+1)*side+x+1}
	var metres float64
	for index, offset := range offsets {
		if weights[index] == 0 {
			continue
		}
		height := int16(binary.BigEndian.Uint16(samples[offset*2:]))
		if height == -32768 {
			return Elevation{}
		}
		metres += float64(height)*weights[index]
	}
	return Elevation{Metres: metres, Valid: true}
}
