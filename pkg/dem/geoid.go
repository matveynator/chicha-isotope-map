package dem

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/bzip2"
	"context"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const geoidURL = "https://downloads.sourceforge.net/project/geographiclib/geoids-distrib/egm2008-5.tar.bz2"
const geoidFilename = "egm2008-5.pgm"
const geoidWidth, geoidHeight = 4320, 2161

type geoidGrid struct {
	pixels        string
	offset, scale float64
}

func parseGeoid(raw []byte) (*geoidGrid, error) {
	reader := bufio.NewReader(bytes.NewReader(raw))
	first, err := reader.ReadString('\n')
	if err != nil || strings.TrimSpace(first) != "P5" {
		return nil, fmt.Errorf("invalid geoid PGM")
	}
	grid := &geoidGrid{}
	var dimensions bool
	for count := 0; count < 64; count++ {
		line, err := reader.ReadString('\n')
		if err != nil {
			return nil, err
		}
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if fields[0] == "#" {
			if len(fields) >= 3 {
				switch fields[1] {
				case "Offset":
					grid.offset, err = strconv.ParseFloat(fields[2], 64)
				case "Scale":
					grid.scale, err = strconv.ParseFloat(fields[2], 64)
				}
				if err != nil {
					return nil, err
				}
			}
			continue
		}
		if !dimensions {
			if len(fields) != 2 || fields[0] != "4320" || fields[1] != "2161" {
				return nil, fmt.Errorf("invalid geoid dimensions")
			}
			dimensions = true
			continue
		}
		if len(fields) != 1 || fields[0] != "65535" || !(grid.scale > 0 && grid.scale < 1) || math.IsNaN(grid.offset) || math.IsInf(grid.offset, 0) {
			return nil, fmt.Errorf("invalid geoid sample encoding")
		}
		pixels, err := io.ReadAll(io.LimitReader(reader, geoidWidth*geoidHeight*2+1))
		if err != nil {
			return nil, err
		}
		if len(pixels) != geoidWidth*geoidHeight*2 {
			return nil, fmt.Errorf("invalid geoid sample count")
		}
		grid.pixels = string(pixels)
		return grid, nil
	}
	return nil, fmt.Errorf("invalid geoid header")
}

func loadGeoid(directory string) (*geoidGrid, error) {
	// #nosec G304 -- fixed filename in the model's validated local directory.
	file, err := os.Open(filepath.Join(directory, geoidFilename))
	if err != nil {
		return nil, err
	}
	raw, err := io.ReadAll(io.LimitReader(file, geoidWidth*geoidHeight*2+4096))
	if err = errors.Join(err, file.Close()); err != nil {
		return nil, err
	}
	return parseGeoid(raw)
}

func (grid *geoidGrid) at(point Point) float64 {
	x := math.Mod(point.Lon+360, 360) * 12
	y := (90 - point.Lat) * 12
	column, row := int(x), int(y)
	dx, dy := x-float64(column), y-float64(row)
	nextRow := min(row+1, geoidHeight-1)
	at := func(row, column int) float64 {
		index := 2 * (row*geoidWidth + column%geoidWidth)
		return grid.offset + grid.scale*float64((uint16(grid.pixels[index])<<8|uint16(grid.pixels[index+1])))
	}
	return (at(row, column)*(1-dx)+at(row, column+1)*dx)*(1-dy) + (at(nextRow, column)*(1-dx)+at(nextRow, column+1)*dx)*dy
}

// The downloader publishes the geoid before downloading the Copernicus tiles,
// so readers never convert EGM2008 heights using a different vertical datum.
func downloadGeoid(boundary context.Context, client *http.Client, directory string) error {
	if _, err := loadGeoid(directory); err == nil {
		return nil
	}
	response, err := get(boundary, client, geoidURL)
	if err != nil {
		return err
	}
	raw, err := readResponse(response, 32<<20)
	if err != nil {
		return err
	}
	archive := tar.NewReader(bzip2.NewReader(bytes.NewReader(raw)))
	for count := 0; count < 32; count++ {
		header, err := archive.Next()
		if err != nil {
			return err
		}
		if filepath.Base(header.Name) != geoidFilename {
			continue
		}
		if header.Size > geoidWidth*geoidHeight*2+4096 {
			return fmt.Errorf("oversized geoid")
		}
		pgm, err := io.ReadAll(io.LimitReader(archive, geoidWidth*geoidHeight*2+4096))
		if err != nil {
			return err
		}
		if _, err := parseGeoid(pgm); err != nil {
			return err
		}
		file, err := os.CreateTemp(directory, ".geoid-*")
		if err != nil {
			return err
		}
		defer func() { _ = os.Remove(file.Name()) }()
		_, err = file.Write(pgm)
		if err = errors.Join(err, file.Close()); err != nil {
			return err
		}
		return os.Rename(file.Name(), filepath.Join(directory, geoidFilename))
	}
	return fmt.Errorf("geoid archive lacks %s", geoidFilename)
}

type geoidRequest struct {
	reply chan *geoidGrid
}

func startTerrainGeoid(stop <-chan struct{}, directory string, model Model) chan<- geoidRequest {
	if model != Copernicus30 {
		return nil
	}
	requests := make(chan geoidRequest)
	go func() {
		var grid *geoidGrid
		var loaded time.Time
		for {
			select {
			case <-stop:
				return
			case request := <-requests:
				info, err := os.Stat(filepath.Join(directory, geoidFilename))
				if err != nil {
					request.reply <- nil
					continue
				}
				if grid == nil || loaded != info.ModTime() {
					grid, _ = loadGeoid(directory)
					loaded = info.ModTime()
				}
				request.reply <- grid
			}
		}
	}()
	return requests
}

func requestTerrainGeoid(stop, session <-chan struct{}, requests chan<- geoidRequest) *geoidGrid {
	reply := make(chan *geoidGrid, 1)
	select {
	case requests <- geoidRequest{reply}:
	case <-stop:
		return nil
	case <-session:
		return nil
	}
	select {
	case grid := <-reply:
		return grid
	case <-stop:
		return nil
	case <-session:
		return nil
	}
}
