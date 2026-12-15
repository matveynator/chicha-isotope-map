package environment

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"strings"
)

//go:embed egm96-15.pgm.gz
var compressedEGM96 string

// The embedded grid is fixed for the lifetime of the process.
var egm96Revision = fmt.Sprintf("egm96-15-%x", sha256.Sum256([]byte(compressedEGM96)))

func EGM96Revision() string {
	return egm96Revision
}

// EGM96 loads the public-domain NGA grid distributed by GeographicLib.
func EGM96() (func(Location) *float64, error) {
	reader, err := gzip.NewReader(strings.NewReader(compressedEGM96))
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	const width, height = 1440, 721
	const pixelBytes = width * height * 2
	raw, err := io.ReadAll(io.LimitReader(reader, pixelBytes+4096))
	if err != nil {
		return nil, err
	}
	header, pixels, ok := bytes.Cut(raw, []byte("1440 721\n65535\n"))
	if !ok || !bytes.HasPrefix(header, []byte("P5\n")) || len(pixels) != pixelBytes {
		return nil, fmt.Errorf("invalid EGM96 grid")
	}
	at := func(row, column int) float64 {
		offset := 2 * (row*width + column%width)
		return -108 + .003*float64(binary.BigEndian.Uint16(pixels[offset:offset+2]))
	}
	return func(location Location) *float64 {
		if !location.Valid() {
			return nil
		}
		x := math.Mod(location.Lon+360, 360) * 4
		y := (90 - location.Lat) * 4
		column, row := int(x), int(y)
		xFraction, yFraction := x-float64(column), y-float64(row)
		nextRow := min(row+1, height-1)
		upper := at(row, column)*(1-xFraction) + at(row, column+1)*xFraction
		lower := at(nextRow, column)*(1-xFraction) + at(nextRow, column+1)*xFraction
		metres := upper*(1-yFraction) + lower*yFraction
		return &metres
	}, nil
}
