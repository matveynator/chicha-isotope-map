package atomfastimport

import (
	"archive/zip"
	"bufio"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"math"
	"strings"

	"github.com/matveynator/chicha-isotope-map/pkg/database"
	"github.com/matveynator/chicha-isotope-map/pkg/environment"
)

const (
	atomFrameStart = 0xfe
	atomFrameEnd   = 0xa5
	atomEscape     = 0xfd
	maxAtomPayload = 32 << 20
)

// ParseAtom reads the native AtomSwift map archive without extracting files to disk.
func ParseAtom(source interface {
	io.ReaderAt
	io.Seeker
}) ([]database.Marker, error) {
	size, err := source.Seek(0, io.SeekEnd)
	if err != nil {
		return nil, err
	}
	archive, err := zip.NewReader(source, size)
	if err != nil {
		return nil, fmt.Errorf("open .atom ZIP: %w", err)
	}
	if len(archive.File) != 1 || !archive.File[0].Mode().IsRegular() ||
		!strings.HasPrefix(archive.File[0].Name, "map_") || strings.ContainsAny(archive.File[0].Name, "/\\") {
		return nil, errors.New(".atom ZIP must contain a single map_ file")
	}
	entry := archive.File[0]
	if entry.UncompressedSize64 > maxAtomPayload {
		return nil, errors.New(".atom map exceeds 32 MiB after decompression")
	}
	stream, err := entry.Open()
	if err != nil {
		return nil, err
	}
	defer stream.Close()
	reader := bufio.NewReader(stream)

	var markers []database.Marker
	for index := 1; ; index++ {
		frame, err := reader.ReadSlice(atomFrameEnd)
		if err == io.EOF && len(frame) == 0 {
			break
		}
		if err != nil {
			return nil, fmt.Errorf(".atom record %d: %w", index, err)
		}
		marker, err := parseAtomFrame(frame)
		if err != nil {
			return nil, fmt.Errorf(".atom record %d: %w", index, err)
		}
		// AtomSwift places manually recorded points without GPS at (0, 0).
		if marker.Lat == 0 && marker.Lon == 0 && environment.Value(marker.Original.HorizontalError) == 0 {
			continue
		}
		markers = append(markers, marker)
	}
	if len(markers) == 0 {
		return nil, errors.New(".atom map contains no located measurements")
	}
	return markers, nil
}

func parseAtomFrame(frame []byte) (database.Marker, error) {
	// Each escaped byte is the one's complement of a framing byte.
	if len(frame) < 3 || len(frame) > 2+2*72 || frame[0] != atomFrameStart {
		return database.Marker{}, errors.New("invalid framing")
	}
	var decoded [72]byte
	length := 0
	for offset := 1; offset < len(frame)-1; offset++ {
		octet := frame[offset]
		switch octet {
		case atomFrameStart:
			return database.Marker{}, errors.New("unexpected frame start")
		case atomEscape:
			offset++
			if offset == len(frame)-1 {
				return database.Marker{}, errors.New("truncated escape")
			}
			octet = ^frame[offset]
			if octet != atomFrameStart && octet != atomFrameEnd && octet != atomEscape {
				return database.Marker{}, errors.New("invalid escape")
			}
		}
		if length == len(decoded) {
			return database.Marker{}, errors.New("record is too long")
		}
		decoded[length] = octet
		length++
	}
	version := decoded[0]
	sizes := [...]int{0, 36, 48, 48, 52, 56, 64, 72}
	if version == 0 || int(version) >= len(sizes) {
		return database.Marker{}, fmt.Errorf("unsupported record version %d", version)
	}
	if length != sizes[version] {
		return database.Marker{}, fmt.Errorf("invalid length %d for record version %d", length, version)
	}
	return parseAtomRecord(decoded[:length], version)
}

func parseAtomRecord(record []byte, version byte) (database.Marker, error) {
	// AtomSwift versions 1–5 store coordinates as float32, versions 6–7 as float64.
	rawTimestamp := binary.BigEndian.Uint64(record[1:9])
	if rawTimestamp == 0 || rawTimestamp > math.MaxInt64 {
		return database.Marker{}, errors.New("invalid measurement time")
	}
	timestamp := int64(rawTimestamp)
	dose := atomFloat(record[9:13])
	accuracy := atomFloat(record[17:21])
	if version < 3 {
		legacyAccuracy := binary.BigEndian.Uint32(record[17:21])
		accuracy = -1
		if legacyAccuracy <= math.MaxInt32 {
			accuracy = float64(legacyAccuracy)
		}
	}
	deviceType := record[26]
	lat, lon := atomFloat(record[27:31]), atomFloat(record[31:35])
	altitudeOffset := 36
	if version >= 6 {
		lat = math.Float64frombits(binary.BigEndian.Uint64(record[27:35]))
		lon = math.Float64frombits(binary.BigEndian.Uint64(record[35:43]))
		altitudeOffset = 44
	}
	if atomNumber(dose) == nil || dose < 0 ||
		atomNumber(lat) == nil || math.Abs(lat) > 90 || atomNumber(lon) == nil || math.Abs(lon) > 180 {
		return database.Marker{}, errors.New("invalid dose rate or coordinates")
	}
	original := &environment.Original{Format: "atomswift-atom", TimestampMillis: &timestamp}
	if accuracy >= 0 {
		original.HorizontalError = atomNumber(accuracy)
	}
	if version >= 2 {
		original.Altitude = atomNumber(atomFloat(record[altitudeOffset:]))
		if original.Altitude != nil {
			original.Datum = "WGS84"
		}
		speed := atomFloat(record[altitudeOffset+4:])
		if speed >= 0 {
			original.Speed = atomNumber(speed)
		}
		rate := atomFloat(record[altitudeOffset+8:])
		if rate >= 0 {
			original.CountRate = atomNumber(rate)
		}
		// Automatic points from the Atom two-second pulse counter store pulses/2.
		// Manual points can average multiple samples. Obsidian reports its own CPS.
		pulses := rate * 2
		directCounter := deviceType >= 1 && deviceType <= 5 || deviceType == 7
		if original.CountRate != nil && record[25] == 2 && directCounter && math.Trunc(pulses) == pulses {
			windowSeconds := 2.0
			original.Counts, original.Integration = &pulses, &windowSeconds
		}
	}
	if version == 7 {
		original.Temperature = atomNumber(atomFloat(record[64:68]))
		pressureMMHg := atomFloat(record[68:72])
		if pressureMMHg > 0 {
			original.Pressure = atomNumber(pressureMMHg * 1.33322387415)
		}
	}
	deviceName := atomDeviceName(int(deviceType))
	return database.Marker{
		Original:   original,
		DoseRate:   dose,
		CountRate:  environment.Value(original.CountRate),
		Lat:        lat,
		Lon:        lon,
		Date:       timestamp / 1000,
		Speed:      environment.Value(original.Speed),
		Detector:   deviceName,
		DeviceName: deviceName,
	}, nil
}

func atomFloat(raw []byte) float64 {
	return float64(math.Float32frombits(binary.BigEndian.Uint32(raw)))
}

func atomNumber(number float64) *float64 {
	if math.IsNaN(number) || math.IsInf(number, 0) {
		return nil
	}
	return &number
}

func atomDeviceName(deviceType int) string {
	names := [...]string{"", "AtomTag", "AtomSwift", "AtomFast", "AtomStart", "AtomGamma", "RadiaCode", "AtomSpectra", "RADEX Obsidian"}
	if deviceType < 0 || deviceType >= len(names) {
		return ""
	}
	return names[deviceType]
}
