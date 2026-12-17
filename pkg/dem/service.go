// Package dem reads local elevation tiles without a GIS runtime.
package dem

import (
	"errors"
	"fmt"
	"io"
	"math"
	"os"
)

var ErrDownloading = errors.New("DEM tile not yet available")

type Point struct {
	Lat, Lon float64
}

type Elevation struct {
	Metres float64
	Valid  bool
	Geoid  *float64
}

type Request struct {
	Points  []Point
	Session <-chan struct{}
	Reply   chan<- Result
}

type Result struct {
	Elevations []Elevation
	Err        error
}

// Start provides an elevation-only service for callers without a terrain endpoint.
func Start(stop <-chan struct{}, directory string, model Model, priority chan<- string, coverage <-chan map[string]struct{}, downloaded <-chan struct{}) (chan<- Request, <-chan struct{}) {
	cacheStop := make(chan struct{})
	cache := startRasterCache(cacheStop, directory, model, diskSpaceAvailable, nil)
	requests, elevationDone := startElevation(stop, cache, priority, coverage, downloaded)
	done := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-stop:
		case <-elevationDone:
		}
		close(cacheStop)
		<-cache.done
		<-elevationDone
	}()
	return requests, done
}

func startElevation(stop <-chan struct{}, cache rasterCache, priority chan<- string, coverage <-chan map[string]struct{}, downloaded <-chan struct{}) (chan<- Request, <-chan struct{}) {
	requests := make(chan Request)
	done := make(chan struct{})
	model := cache.model
	go func() {
		defer close(done)
		var geoid *geoidGrid
		var coveredTiles map[string]struct{}
		for {
			select {
			case <-stop:
				return
			case names, open := <-coverage:
				if open {
					coveredTiles = names
				}
				coverage = nil
			case request, open := <-requests:
				if !open {
					return
				}
				if request.Reply == nil || cancelled(stop, request.Session) {
					continue
				}
				result := Result{Elevations: make([]Elevation, len(request.Points))}
				missing := make(map[rasterCoordinate]struct{})
				var lastCoordinate rasterCoordinate
				lastValid := false
				var samples raster
				for index, point := range request.Points {
					if cancelled(stop, request.Session) {
						break
					}
					coordinate, row, column, valid := locateRaster(point, model)
					if !valid {
						continue
					}
					if _, seen := missing[coordinate]; seen {
						continue
					}
					var err error
					var name string
					if !lastValid || coordinate != lastCoordinate {
						lastValid = false
						name = coordinate.name()
						samples, err = cache.load(request.Session, name, rasterEnrichment, nil)
					}
					if errors.Is(err, os.ErrNotExist) {
						missing[coordinate] = struct{}{}
						_, covered := coveredTiles[name]
						if downloaded != nil && (coveredTiles == nil || covered) {
							select {
							case <-downloaded:
							default:
								if result.Err == nil {
									result.Err = fmt.Errorf("%w: %s", ErrDownloading, name)
								}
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
					lastCoordinate, lastValid = coordinate, true
					height := samples.at(row/float64(model.side()-1), column/float64(model.side()-1))
					if height.Valid && model == Copernicus30 {
						if geoid == nil {
							geoid = requestTerrainGeoid(stop, request.Session, cache.geoid)
							if geoid == nil {
								result.Err = ErrDownloading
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
	coordinate, row, column, valid := locateRaster(point, model)
	if !valid {
		return "", 0, 0, false
	}
	return coordinate.name(), row, column, true
}

func locateRaster(point Point, model Model) (rasterCoordinate, float64, float64, bool) {
	if math.IsNaN(point.Lat) || math.IsNaN(point.Lon) ||
		point.Lat < -90 || point.Lat > 90 || !model.covers(point.Lat) || point.Lon < -180 || point.Lon > 180 {
		return rasterCoordinate{}, 0, 0, false
	}
	if point.Lat == 90 {
		point.Lat = math.Nextafter(90, 0)
	}
	if point.Lon == 180 {
		point.Lon = -180
	}
	south, west := int(math.Floor(point.Lat)), int(math.Floor(point.Lon))
	steps := float64(model.side() - 1)
	return rasterCoordinate{south, west}, (float64(south+1) - point.Lat) * steps, (point.Lon - float64(west)) * steps, true
}

func (coordinate rasterCoordinate) name() string {
	south, west := coordinate.south, coordinate.west
	latPrefix, lonPrefix := 'N', 'E'
	latDegrees, lonDegrees := south, west
	if south < 0 {
		latPrefix, latDegrees = 'S', -south
	}
	if west < 0 {
		lonPrefix, lonDegrees = 'W', -west
	}
	return fmt.Sprintf("%c%02d%c%03d", latPrefix, latDegrees, lonPrefix, lonDegrees)
}

// readTile validates incoming downloads before publishing them.
func readTile(path, name string, model Model) (raster, error) {
	if model == SRTM90 {
		samples, _, err := loadSRTM90(path, name, "")
		return srtm90Raster(samples), err
	}
	// #nosec G304 -- path is a generated tile filename or private temporary download.
	file, err := os.Open(path)
	if err != nil {
		return raster{}, err
	}
	result, readErr := readTIFF(file, model, name)
	return result, errors.Join(readErr, file.Close())
}

func srtm90Raster(samples string) raster {
	return raster{samples: samples, width: srtm90Side, height: srtm90Side, rowSteps: srtm90Side - 1, columnSteps: srtm90Side - 1}
}

func readSamples(reader io.Reader, tileBytes int, name string) ([]byte, error) {
	samples := make([]byte, tileBytes)
	if _, err := io.ReadFull(reader, samples); err != nil {
		return nil, err
	}
	// Reading to EOF is required for archive/zip to verify the checksum.
	var trailing [1]byte
	if count, err := io.ReadFull(reader, trailing[:]); count != 0 || !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("invalid DEM tile %s: unexpected trailing data or checksum failure (%v)", name, err)
	}
	return samples, nil
}

func interpolate(samples []byte, row, column float64, side int) Elevation {
	return interpolateRaster(string(samples), row, column, side, side)
}

func interpolateRaster(samples string, row, column float64, width, height int) Elevation {
	row = math.Max(0, math.Min(float64(height-1), row))
	column = math.Max(0, math.Min(float64(width-1), column))
	y, x := min(int(row), height-2), min(int(column), width-2)
	dy, dx := row-float64(y), column-float64(x)
	weights := [4]float64{(1 - dy) * (1 - dx), (1 - dy) * dx, dy * (1 - dx), dy * dx}
	offsets := [4]int{y*width + x, y*width + x + 1, (y+1)*width + x, (y+1)*width + x + 1}
	var metres float64
	for index, offset := range offsets {
		if weights[index] == 0 {
			continue
		}
		height := int(int16(uint16(samples[offset*2])<<8 | uint16(samples[offset*2+1]))) // #nosec G115 -- use the signed HGT sample's exact bit representation.
		if height == -32768 {
			return Elevation{}
		}
		metres += float64(height) * weights[index]
	}
	return Elevation{Metres: metres, Valid: true}
}

type raster struct {
	samples                 string
	width, height           int
	rowSteps, columnSteps   float64
	rowOffset, columnOffset float64
}

func (tile raster) at(row, column float64) Elevation {
	return interpolateRaster(tile.samples, row*tile.rowSteps+tile.rowOffset, column*tile.columnSteps+tile.columnOffset, tile.width, tile.height)
}
