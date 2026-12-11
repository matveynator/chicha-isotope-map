// Package dem reads local SRTM3 tiles without a GIS runtime.
package dem

import (
	"archive/zip"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
)

const (
	side = 1201
	tileBytes = side * side * 2
	cacheTiles = 8
)

var ErrDownloading = errors.New("SRTM3 tile not yet available")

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
// The downloader publishes immutable ZIP files by rename, never modifying them.
func Start(stop <-chan struct{}, directory string, downloaded <-chan struct{}) (chan<- Request, <-chan struct{}) {
	requests := make(chan Request)
	done := make(chan struct{})
	go func() {
		defer close(done)
		cache := make([]cachedTile, 0, cacheTiles)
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
					name, row, column, valid := tilePosition(point)
					if !valid {
						continue
					}
					samples, err := cachedSamples(directory, name, &cache)
					if errors.Is(err, os.ErrNotExist) {
						if downloaded != nil {
							select {
							case <-downloaded:
							default:
								result.Err = ErrDownloading
							}
						}
						continue
					}
					if err != nil {
						result.Err = err
						break
					}
					result.Elevations[index] = interpolate(samples, row, column)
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

func tilePosition(point Point) (string, float64, float64, bool) {
	if math.IsNaN(point.Lat) || math.IsNaN(point.Lon) ||
		point.Lat < -56 || point.Lat >= 60 || point.Lon < -180 || point.Lon > 180 {
		return "", 0, 0, false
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
	return name, (float64(south+1)-point.Lat)*1200, (point.Lon-float64(west))*1200, true
}

func cachedSamples(directory, name string, cache *[]cachedTile) ([]byte, error) {
	for index, tile := range *cache {
		if tile.name == name {
			copy((*cache)[index:], (*cache)[index+1:])
			(*cache)[len(*cache)-1] = tile
			return tile.samples, nil
		}
	}
	samples, err := readTile(filepath.Join(directory, name+".hgt.zip"), name)
	if err != nil {
		return nil, err
	}
	if len(*cache) == cacheTiles {
		copy(*cache, (*cache)[1:])
		*cache = (*cache)[:cacheTiles-1]
	}
	*cache = append(*cache, cachedTile{name, samples})
	return samples, nil
}

func readTile(path, name string) ([]byte, error) {
	archive, err := zip.OpenReader(path)
	if err != nil {
		return nil, err
	}
	defer archive.Close()
	for _, entry := range archive.File {
		if filepath.Base(entry.Name) != name+".hgt" {
			continue
		}
		if entry.UncompressedSize64 != tileBytes {
			return nil, fmt.Errorf("invalid SRTM3 tile size: %s", name)
		}
		reader, err := entry.Open()
		if err != nil {
			return nil, err
		}
		samples, err := io.ReadAll(io.LimitReader(reader, tileBytes+1))
		reader.Close()
		if err != nil {
			return nil, err
		}
		if len(samples) != tileBytes {
			return nil, fmt.Errorf("incomplete SRTM3 tile: %s", name)
		}
		return samples, nil
	}
	return nil, fmt.Errorf("SRTM3 archive lacks %s.hgt", name)
}

func interpolate(samples []byte, row, column float64) Elevation {
	row = math.Max(0, math.Min(1200, row))
	column = math.Max(0, math.Min(1200, column))
	y, x := min(int(row), 1199), min(int(column), 1199)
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
