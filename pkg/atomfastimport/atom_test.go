package atomfastimport

import (
	"archive/zip"
	"bytes"
	"encoding/binary"
	"math"
	"strings"
	"testing"

	"github.com/matveynator/chicha-isotope-map/pkg/environment"
)

func TestParseAtom(t *testing.T) {
	const timestamp = 1700000016125
	var frames []byte
	for version, length := range []int{0, 36, 48, 48, 52, 56, 64, 72} {
		if version == 0 {
			continue
		}
		record := make([]byte, length)
		record[0] = byte(version)
		binary.BigEndian.PutUint64(record[1:9], timestamp+uint64(version))
		binary.BigEndian.PutUint32(record[9:13], math.Float32bits(0.125))
		// All reserved bytes must survive unescaping, even in an unused field.
		copy(record[13:17], []byte{0xfd, 0xfe, 0xa5, 0})
		record[25], record[26] = 2, 3
		accuracy := uint32(9)
		if version == 1 {
			accuracy = math.MaxUint32 // Signed -1 represents unavailable accuracy.
		}
		if version >= 3 {
			accuracy = math.Float32bits(9.25)
		}
		binary.BigEndian.PutUint32(record[17:21], accuracy)
		altitudeOffset := 36
		if version >= 6 {
			binary.BigEndian.PutUint64(record[27:35], math.Float64bits(44.125))
			binary.BigEndian.PutUint64(record[35:43], math.Float64bits(-110.5))
			altitudeOffset = 44
		} else {
			binary.BigEndian.PutUint32(record[27:31], math.Float32bits(44.125))
			binary.BigEndian.PutUint32(record[31:35], math.Float32bits(-110.5))
		}
		if version >= 2 {
			binary.BigEndian.PutUint32(record[altitudeOffset:], math.Float32bits(-2.5))
			binary.BigEndian.PutUint32(record[altitudeOffset+4:], math.Float32bits(4))
			binary.BigEndian.PutUint32(record[altitudeOffset+8:], math.Float32bits(5.5))
		}
		if version == 7 {
			binary.BigEndian.PutUint32(record[68:72], math.Float32bits(750))
		}
		frames = append(frames, encodeAtomTestFrame(record)...)
	}
	markers, err := ParseAtom(bytes.NewReader(atomTestZIP(t, "map_synthetic", frames)))
	if err != nil || len(markers) != 7 {
		t.Fatalf("read native archive: %d markers, %v", len(markers), err)
	}
	for index, marker := range markers {
		version := index + 1
		original := marker.Original
		if marker.DeviceName != "AtomFast" || marker.Detector != "AtomFast" || original.DeviceID != nil ||
			marker.Lat != 44.125 || marker.Lon != -110.5 || marker.DoseRate != 0.125 ||
			marker.Date != timestamp/1000 || environment.Value(original.TimestampMillis) != int64(timestamp+version) {
			t.Fatalf("version %d marker: %+v", version, marker)
		}
		expectedAccuracy := 9.0
		if version >= 3 {
			expectedAccuracy = 9.25
		}
		if version == 1 && original.HorizontalError != nil ||
			version > 1 && environment.Value(original.HorizontalError) != expectedAccuracy {
			t.Fatalf("version %d accuracy: %v", version, original.HorizontalError)
		}
		if version == 1 {
			if original.Altitude != nil || original.CountRate != nil || original.Counts != nil {
				t.Fatal("version 1 gained absent telemetry")
			}
		} else if environment.Value(original.Altitude) != -2.5 || original.Datum != "WGS84" ||
			environment.Value(original.Speed) != 4 || environment.Value(original.Counts) != 11 ||
			environment.Value(original.Integration) != 2 || marker.CountRate != 5.5 {
			t.Fatalf("version %d original telemetry: %+v", version, original)
		}
		if version == 7 {
			if original.Temperature == nil || *original.Temperature != 0 ||
				math.Abs(environment.Value(original.Pressure)-999.9179056) > 0.000001 {
				t.Fatalf("version 7 temperature or pressure: %+v", original)
			}
		} else if original.Temperature != nil || original.Pressure != nil {
			t.Fatalf("version %d gained absent temperature or pressure", version)
		}
	}
}

func TestParseAtomRejectsInvalidArchive(t *testing.T) {
	tests := []struct {
		name  string
		entry string
		frame []byte
	}{
		{"unrelated ZIP", "track.csv", []byte("date,test")},
		{"truncated frame", "map_test", []byte{0xfe, 2}},
		{"unknown version", "map_test", []byte{0xfe, 8, 0xa5}},
		{"invalid escape", "map_test", []byte{0xfe, 2, 0xfd, 0, 0xa5}},
		{"incorrect length", "map_test", []byte{0xfe, 2, 0xa5}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			archive := atomTestZIP(t, test.entry, test.frame)
			if markers, err := ParseAtom(bytes.NewReader(archive)); err == nil || len(markers) != 0 {
				t.Fatalf("invalid archive accepted: %v, %v", markers, err)
			}
		})
	}
}

func TestParseAtomRejectsOverflowTimestamp(t *testing.T) {
	record := make([]byte, 48)
	record[0] = 2
	binary.BigEndian.PutUint64(record[1:9], math.MaxUint64)
	archive := atomTestZIP(t, "map_test", encodeAtomTestFrame(record))
	if _, err := ParseAtom(bytes.NewReader(archive)); err == nil || !strings.Contains(err.Error(), "invalid measurement time") {
		t.Fatalf("out-of-range timestamp: %v", err)
	}
}

func encodeAtomTestFrame(record []byte) []byte {
	frame := []byte{0xfe}
	for _, octet := range record {
		if octet == 0xfe || octet == 0xa5 || octet == 0xfd {
			frame = append(frame, 0xfd, ^octet)
		} else {
			frame = append(frame, octet)
		}
	}
	return append(frame, 0xa5)
}

func atomTestZIP(t *testing.T, name string, content []byte) []byte {
	t.Helper()
	var archive bytes.Buffer
	writer := zip.NewWriter(&archive)
	entry, err := writer.Create(name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	return archive.Bytes()
}
