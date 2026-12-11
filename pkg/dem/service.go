// Package dem reads local elevation tiles without a GIS runtime.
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

var ErrDownloading = errors.New("DEM tile not yet available")

type Point struct {
	Lat, Lon float64
}

type Elevation struct {
	Metres float64
	Valid bool
	Geoid *float64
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
	samples raster
}

// Start gives one goroutine exclusive ownership of the decompressed tile cache.
// The downloader publishes immutable compressed files by rename, never modifying them.
func Start(stop <-chan struct{}, directory string, model Model, priority chan<- string, downloaded <-chan struct{}) (chan<- Request, <-chan struct{}) {
	requests := make(chan Request)
	done := make(chan struct{})
	go func() {
		defer close(done)
		cacheLimit := 8
		if model != SRTM90 {
			cacheLimit = 2
		}
		cache := make([]cachedTile, 0, cacheLimit)
		var geoid *geoidGrid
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
					name, row, column, valid := tilePosition(point, model)
					if !valid {
						continue
					}
					samples, err := cachedSamples(directory, name, model, cacheLimit, &cache)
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
					height := samples.at(row/float64(model.side()-1), column/float64(model.side()-1))
					if height.Valid && model == Copernicus30 {
						if geoid == nil {
							geoid, err = loadGeoid(directory)
							if err != nil {
								result.Err = fmt.Errorf("Copernicus geoid: %w", err)
								if errors.Is(err, os.ErrNotExist) {
									result.Err = ErrDownloading
								}
								continue
							}
						}
						undulation := geoid.at(point)
						height.Geoid = &undulation
					}
					result.Elevations[index] = height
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

func tilePosition(point Point, model Model) (string, float64, float64, bool) {
	if math.IsNaN(point.Lat) || math.IsNaN(point.Lon) ||
		point.Lat < -90 || point.Lat > 90 || !model.covers(point.Lat) || point.Lon < -180 || point.Lon > 180 {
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

func cachedSamples(directory, name string, model Model, cacheLimit int, cache *[]cachedTile) (raster, error) {
	for index, tile := range *cache {
		if tile.name == name {
			copy((*cache)[index:], (*cache)[index+1:])
			(*cache)[len(*cache)-1] = tile
			return tile.samples, nil
		}
	}
	samples, err := readTile(filepath.Join(directory, tileFilename(name, model)), name, model)
	if err != nil {
		return raster{}, err
	}
	if len(*cache) == cacheLimit {
		copy(*cache, (*cache)[1:])
		*cache = (*cache)[:cacheLimit-1]
	}
	*cache = append(*cache, cachedTile{name, samples})
	return samples, nil
}

// readTile only accepts a path chosen by the local cache or downloader and
// validates the decoded raster before it can enter the cache.
func readTile(path, name string, model Model) (raster, error) {
	if model == SRTM30 || model == Copernicus30 {
		// #nosec G304 -- path is a generated tile filename or private temporary download.
		file, err := os.Open(path)
		if err != nil { return raster{}, err }
		result, readErr := readTIFF(file, model, name)
		return result, errors.Join(readErr, file.Close())
	}
	// #nosec G304 -- paths are generated from validated coordinates or CreateTemp.
	archive, err := zip.OpenReader(path)
	if err != nil { return raster{}, err }
	var result raster
	var readErr error = fmt.Errorf("DEM archive lacks elevation raster for %s", name)
	for _, entry := range archive.File {
		filename := filepath.Base(entry.Name)
		if model == ASTER30 {
			if filename != "ASTGTMV003_"+name+"_dem.tif" { continue }
			if entry.UncompressedSize64 > 64<<20 { readErr = fmt.Errorf("oversized ASTER tile"); break }
			reader, err := entry.Open()
			if err != nil { readErr = err; break }
			var raw []byte
			raw, err = io.ReadAll(io.LimitReader(reader, (64<<20)+1))
			readErr = errors.Join(err, reader.Close())
			if readErr == nil {
				if len(raw)>64<<20 { readErr = fmt.Errorf("oversized ASTER tile") } else { result, readErr = readTIFFBytes(raw, model, name) }
			}
			break
		}
		if filename != name+".hgt" { continue }
		const tileBytes = 1201*1201*2
		if entry.UncompressedSize64 != tileBytes { readErr = fmt.Errorf("invalid SRTM90 tile size: %s", name); break }
		reader, err := entry.Open()
		if err != nil { readErr = err; break }
		samples, err := readSamples(reader, tileBytes, name)
		readErr = errors.Join(err, reader.Close())
		result = raster{samples: samples, width: 1201, height: 1201, rowSteps: 1200, columnSteps: 1200}
		break
	}
	return result, errors.Join(readErr, archive.Close())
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
	return interpolateRaster(samples, row, column, side, side)
}

func signedHeight(sample []byte) int {
	value := int(binary.BigEndian.Uint16(sample))
	if value >= 32768 { return value - 65536 }
	return value
}

func interpolateRaster(samples []byte, row, column float64, width, height int) Elevation {
	row = math.Max(0, math.Min(float64(height-1), row))
	column = math.Max(0, math.Min(float64(width-1), column))
	y, x := min(int(row), height-2), min(int(column), width-2)
	dy, dx := row-float64(y), column-float64(x)
	weights := [4]float64{(1-dy)*(1-dx), (1-dy)*dx, dy*(1-dx), dy*dx}
	offsets := [4]int{y*width+x, y*width+x+1, (y+1)*width+x, (y+1)*width+x+1}
	var metres float64
	for index, offset := range offsets {
		if weights[index] == 0 {
			continue
		}
		height := signedHeight(samples[offset*2:])
		if height == -32768 {
			return Elevation{}
		}
		metres += float64(height)*weights[index]
	}
	return Elevation{Metres: metres, Valid: true}
}

type raster struct {
	samples []byte
	width, height int
	rowSteps, columnSteps float64
	rowOffset, columnOffset float64
}

func (tile raster) at(row, column float64) Elevation {
	return interpolateRaster(tile.samples, row*tile.rowSteps+tile.rowOffset, column*tile.columnSteps+tile.columnOffset, tile.width, tile.height)
}
