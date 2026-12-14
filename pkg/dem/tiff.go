package dem

import (
	"bytes"
	"compress/zlib"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
)

// The supported products use classic single-band geographic TIFF, with signed
// 16-bit or IEEE float32 elevations. Unsupported layouts fail explicitly.
func readTIFF(reader io.Reader, model Model, name string) (raster, error) {
	raw, err := io.ReadAll(io.LimitReader(reader, (128<<20)+1))
	if err != nil {
		return raster{}, err
	}
	if len(raw) > 128<<20 {
		return raster{}, fmt.Errorf("oversized TIFF")
	}
	return readTIFFBytes(raw, model, name)
}

type tiffDirectory struct {
	raw     []byte
	order   binary.ByteOrder
	entries map[uint16][]byte
	types   map[uint16]uint16
}

func parseTIFF(raw []byte) (tiffDirectory, error) {
	directory := tiffDirectory{raw: raw, entries: make(map[uint16][]byte), types: make(map[uint16]uint16)}
	if len(raw) < 8 {
		return directory, fmt.Errorf("truncated TIFF")
	}
	switch string(raw[:2]) {
	case "II":
		directory.order = binary.LittleEndian
	case "MM":
		directory.order = binary.BigEndian
	default:
		return directory, fmt.Errorf("invalid TIFF byte order")
	}
	order := directory.order
	if order.Uint16(raw[2:4]) != 42 {
		return directory, fmt.Errorf("unsupported TIFF version")
	}
	offset := int64(order.Uint32(raw[4:8]))
	if offset < 8 || offset+2 > int64(len(raw)) {
		return directory, fmt.Errorf("invalid TIFF directory")
	}
	count := int64(order.Uint16(raw[offset : offset+2]))
	if count > 512 || offset+2+count*12 > int64(len(raw)) {
		return directory, fmt.Errorf("invalid TIFF directory length")
	}
	for index := int64(0); index < count; index++ {
		entry := raw[offset+2+index*12 : offset+14+index*12]
		tag, kind := order.Uint16(entry[:2]), order.Uint16(entry[2:4])
		var unit int64
		switch kind {
		case 1, 2, 6, 7:
			unit = 1
		case 3, 8:
			unit = 2
		case 4, 9, 11:
			unit = 4
		case 5, 10, 12:
			unit = 8
		default:
			continue
		}
		size := int64(order.Uint32(entry[4:8])) * unit
		if size <= 4 {
			directory.entries[tag] = entry[8 : 8+size]
		} else {
			start := int64(order.Uint32(entry[8:12]))
			if start+size > int64(len(raw)) {
				return directory, fmt.Errorf("TIFF tag outside file")
			}
			directory.entries[tag] = raw[start : start+size]
		}
		directory.types[tag] = kind
	}
	return directory, nil
}

func (directory tiffDirectory) integers(tag uint16) []int {
	raw := directory.entries[tag]
	if len(raw) > 1<<20 {
		return nil
	}
	var result []int
	switch directory.types[tag] {
	case 3:
		for len(raw) >= 2 {
			result = append(result, int(directory.order.Uint16(raw)))
			raw = raw[2:]
		}
	case 4:
		for len(raw) >= 4 {
			number := directory.order.Uint32(raw)
			if number > math.MaxInt32 {
				return nil
			}
			// #nosec G115 -- number was checked against MaxInt32 for every platform.
			result = append(result, int(number))
			raw = raw[4:]
		}
	}
	return result
}

func (directory tiffDirectory) integer(tag uint16, fallback int) int {
	values := directory.integers(tag)
	if len(values) == 1 {
		return values[0]
	}
	return fallback
}

func (directory tiffDirectory) doubles(tag uint16) []float64 {
	if directory.types[tag] != 12 {
		return nil
	}
	raw := directory.entries[tag]
	var result []float64
	for len(raw) >= 8 {
		result = append(result, math.Float64frombits(directory.order.Uint64(raw)))
		raw = raw[8:]
	}
	return result
}

func readTIFFBytes(raw []byte, model Model, name string) (raster, error) {
	directory, err := parseTIFF(raw)
	if err != nil {
		return raster{}, err
	}
	width, height := directory.integer(256, 0), directory.integer(257, 0)
	bits, format := directory.integer(258, 0), directory.integer(339, 1)
	if width < 2 || height < 2 || width > 3601 || height > 3601 || directory.integer(277, 1) != 1 ||
		(bits != 16 || format != 2) && (bits != 32 || format != 3) {
		return raster{}, fmt.Errorf("unsupported DEM TIFF dimensions or sample format")
	}
	if height != 3600 && height != 3601 {
		return raster{}, fmt.Errorf("unexpected DEM latitude resolution")
	}
	if directory.integer(274, 1) != 1 {
		return raster{}, fmt.Errorf("unsupported TIFF orientation")
	}
	scale, tie := directory.doubles(33550), directory.doubles(33922)
	if len(scale) < 2 || len(tie) < 6 || !(scale[0] > 0 && scale[1] > 0) ||
		math.Abs(scale[0]*float64(width-1)-1) > 0.01 || math.Abs(scale[1]*float64(height-1)-1) > 0.01 {
		return raster{}, fmt.Errorf("missing or invalid geographic TIFF transform")
	}
	// The named one-degree cell and TIFF transform must agree. Pixel-is-area
	// tiepoints refer to a corner, while pixel-is-point refers to a sample.
	south, west, err := tileOrigin(name)
	if err != nil {
		return raster{}, err
	}
	for _, coordinate := range tie[:6] {
		if math.IsNaN(coordinate) || math.IsInf(coordinate, 0) {
			return raster{}, fmt.Errorf("non-finite TIFF tiepoint")
		}
	}
	pixelShift := 0.5
	keys := directory.integers(34735)
	if len(keys) >= 4 {
		for index := 4; index+3 < len(keys); index += 4 {
			if keys[index] == 1025 && keys[index+1] == 0 && keys[index+3] == 2 {
				pixelShift = 0
			}
		}
	}
	westSample := tie[3] + (pixelShift-tie[0])*scale[0]
	northSample := tie[4] - (pixelShift-tie[1])*scale[1]
	if !(math.Abs(westSample-west) <= 2*scale[0] && math.Abs(northSample-(south+1)) <= 2*scale[1]) {
		return raster{}, fmt.Errorf("TIFF coordinates disagree with tile %s", name)
	}
	samples := make([]byte, width*height*2)
	output := raster{width: width, height: height,
		rowSteps: 1 / scale[1], columnSteps: 1 / scale[0], rowOffset: (northSample - (south + 1)) / scale[1], columnOffset: (west - westSample) / scale[0]}
	bytesPerSample := bits / 8
	blockWidth, blockHeight := directory.integer(322, 0), directory.integer(323, 0)
	offsets, counts := directory.integers(324), directory.integers(325)
	tiled := blockWidth > 0 && blockHeight > 0
	if !tiled {
		blockWidth, blockHeight = width, directory.integer(278, height)
		offsets, counts = directory.integers(273), directory.integers(279)
	}
	if blockWidth < 1 || blockHeight < 1 || blockWidth > 4096 || blockHeight > 4096 ||
		len(offsets) != len(counts) || len(offsets) != ((width+blockWidth-1)/blockWidth)*((height+blockHeight-1)/blockHeight) {
		return raster{}, fmt.Errorf("invalid TIFF block layout")
	}
	nodata := math.NaN()
	if field := directory.entries[42113]; len(field) > 0 {
		if number, err := strconv.ParseFloat(strings.TrimSpace(strings.TrimRight(string(field), "\x00")), 64); err == nil {
			nodata = number
		}
	}
	compression, predictor := directory.integer(259, 1), directory.integer(317, 1)
	blocksAcross := (width + blockWidth - 1) / blockWidth
	for index, offset := range offsets {
		size := counts[index]
		if offset < 0 || size < 0 || offset > len(raw) || size > len(raw)-offset {
			return raster{}, fmt.Errorf("TIFF block outside file")
		}
		x0, y0 := (index%blocksAcross)*blockWidth, (index/blocksAcross)*blockHeight
		rows := blockHeight
		if !tiled {
			rows = min(rows, height-y0)
		}
		block, err := decodeTIFFBlock(raw[offset:offset+size], compression, blockWidth*rows*bytesPerSample)
		if err != nil {
			return raster{}, err
		}
		if err := undoPredictor(block, blockWidth, rows, bytesPerSample, predictor, directory.order); err != nil {
			return raster{}, err
		}
		for y := 0; y < min(rows, height-y0); y++ {
			for x := 0; x < min(blockWidth, width-x0); x++ {
				position := (y*blockWidth + x) * bytesPerSample
				var metres float64
				if bits == 16 {
					number := int(directory.order.Uint16(block[position:]))
					if number >= 32768 {
						number -= 65536
					}
					metres = float64(number)
				} else {
					metres = float64(math.Float32frombits(directory.order.Uint32(block[position:])))
				}
				// The local cache stores integer metres, with a reserved no-data code.
				encoded := uint16(32768)
				if !math.IsNaN(metres) && !math.IsInf(metres, 0) && metres != nodata &&
					metres >= -12000 && metres <= 10000 && metres != -9999 {
					rounded := int(math.Round(metres))
					if rounded < 0 {
						rounded += 65536
					}
					// #nosec G115 -- rounded is bounded by the validated elevation range.
					encoded = uint16(rounded)
				}
				binary.BigEndian.PutUint16(samples[((y0+y)*width+x0+x)*2:], encoded)
			}
		}
	}
	output.samples = string(samples)
	return output, nil
}

func tileOrigin(name string) (float64, float64, error) {
	if len(name) != 7 || (name[0] != 'N' && name[0] != 'S') || (name[3] != 'E' && name[3] != 'W') {
		return 0, 0, fmt.Errorf("invalid tile name")
	}
	lat, err := strconv.Atoi(name[1:3])
	if err != nil || lat > 90 || lat < 0 {
		return 0, 0, fmt.Errorf("invalid tile latitude")
	}
	lon, err := strconv.Atoi(name[4:])
	if err != nil || lon > 180 || lon < 0 {
		return 0, 0, fmt.Errorf("invalid tile longitude")
	}
	if name[0] == 'S' {
		lat = -lat
	}
	if name[3] == 'W' {
		lon = -lon
	}
	return float64(lat), float64(lon), nil
}

func decodeTIFFBlock(raw []byte, compression, expected int) ([]byte, error) {
	switch compression {
	case 1:
		if len(raw) == expected {
			return bytes.Clone(raw), nil
		}
	case 5:
		return decodeTIFFLZW(raw, expected)
	case 8, 32946:
		reader, err := zlib.NewReader(bytes.NewReader(raw))
		if err != nil {
			return nil, err
		}
		block, err := io.ReadAll(io.LimitReader(reader, int64(expected)+1))
		closeErr := reader.Close()
		if err != nil {
			return nil, err
		}
		if closeErr != nil {
			return nil, closeErr
		}
		if len(block) == expected {
			return block, nil
		}
	default:
		return nil, fmt.Errorf("unsupported TIFF compression %d", compression)
	}
	return nil, fmt.Errorf("invalid TIFF block size")
}

func undoPredictor(block []byte, width, rows, sampleBytes, predictor int, order binary.ByteOrder) error {
	if predictor == 1 {
		return nil
	}
	if predictor == 2 && sampleBytes == 2 {
		for y := 0; y < rows; y++ {
			line := block[y*width*2 : (y+1)*width*2]
			for x := 1; x < width; x++ {
				order.PutUint16(line[x*2:], order.Uint16(line[x*2:])+order.Uint16(line[(x-1)*2:]))
			}
		}
		return nil
	}
	if predictor == 3 && sampleBytes == 4 {
		// Floating predictor shuffles bytes into significance planes before
		// differencing. Undo differencing, then restore file byte order.
		lineBytes := width * 4
		temporary := make([]byte, lineBytes)
		for y := 0; y < rows; y++ {
			line := block[y*lineBytes : (y+1)*lineBytes]
			for index := 1; index < len(line); index++ {
				line[index] += line[index-1]
			}
			for x := 0; x < width; x++ {
				for plane := 0; plane < 4; plane++ {
					target := plane
					if order == binary.LittleEndian {
						target = 3 - plane
					}
					temporary[x*4+target] = line[plane*width+x]
				}
			}
			copy(line, temporary)
		}
		return nil
	}
	return fmt.Errorf("unsupported TIFF predictor %d", predictor)
}

// TIFF uses MSB-first LZW with an early code-width change. The dictionary
// belongs to this block and is discarded immediately after decoding.
func decodeTIFFLZW(raw []byte, expected int) ([]byte, error) {
	var dictionary [4096][]byte
	for index := 0; index < 256; index++ { // #nosec G115 -- loop is bounded to one byte.
		dictionary[index] = []byte{byte(index)}
	}
	position, width, next := 0, 9, 258
	var previous []byte
	output := make([]byte, 0, expected)
	for position+width <= len(raw)*8 {
		code := 0
		for bit := 0; bit < width; bit++ {
			code = code*2 + int((raw[position/8]>>uint(7-position%8))&1)
			position++
		}
		if code == 256 {
			width, next, previous = 9, 258, nil
			continue
		}
		if code == 257 {
			if len(output) == expected {
				return output, nil
			}
			break
		}
		var sequence []byte
		if code < next && code != 256 && code != 257 {
			sequence = dictionary[code]
		} else if code == next && len(previous) > 0 {
			sequence = append(bytes.Clone(previous), previous[0])
		}
		if len(sequence) == 0 || len(sequence) > expected-len(output) {
			return nil, fmt.Errorf("invalid TIFF LZW code")
		}
		output = append(output, sequence...)
		if len(previous) > 0 && next < len(dictionary) {
			dictionary[next] = append(bytes.Clone(previous), sequence[0])
			next++
			if next == (1<<width)-1 && width < 12 {
				width++
			}
		}
		previous = sequence
	}
	return nil, fmt.Errorf("incomplete TIFF LZW block")
}
