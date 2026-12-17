package orbit

import (
	"math"
	"testing"

	"github.com/matveynator/chicha-isotope-map/pkg/database"
	"github.com/matveynator/chicha-isotope-map/pkg/environment"
)

func TestMultirevolutionOrbit(t *testing.T) {
	const radius = 6778137
	const angularSpeed = 7660.0 / radius
	const earthRotation = 7.292115e-5
	const epoch = int64(1648252800)
	var markers []database.Marker
	for elapsed := int64(0); elapsed < 86400; elapsed += 78 {
		longitude := math.Remainder((angularSpeed-earthRotation)*float64(elapsed)*180/math.Pi, 360)
		markers = append(markers, database.Marker{
			Date: epoch + elapsed, Lon: longitude, Altitude: 400000, AltitudeValid: true,
		})
	}
	Calculate(markers)
	for _, marker := range markers {
		if math.Abs(marker.Speed-7660) > 0.1 || marker.Original.OrbitalSpeedMethod != positionEstimate {
			t.Fatalf("at %d (%f°): %f m/s", marker.Date, marker.Lon, marker.Speed)
		}
	}
}

func TestNoOrbitalSpeedAcrossGaps(t *testing.T) {
	const epoch = int64(1648252800)
	point := database.Marker{Date: epoch, Lon: 179, Altitude: 400000, AltitudeValid: true}
	gap := point
	gap.Date += 1000
	gap.Lon = -176
	missing := gap
	missing.Date++
	missing.AltitudeValid = false
	duplicate := gap
	duplicate.Lon += .5

	markers := []database.Marker{point, gap, missing, duplicate}
	Calculate(markers)
	for _, marker := range markers {
		if marker.Speed != 0 || marker.Original.OrbitalSpeedMethod != unavailable {
			t.Fatalf("invented a speed for %+v", marker)
		}
	}
}

func TestOrbitalSourceProvenance(t *testing.T) {
	original := &environment.Original{Format: "nasa-radlab-csv", Source: "NASA OSDR RadLab", Provenance: map[string]string{
		"source_url":   "https://visualization.osdr.nasa.gov/radlab/api/?spacecraft=ISS",
		"speed_method": "Estimated inertial speed of a circular orbit at reported altitude; not measured velocity.",
	}}
	CaptureSource(original, 7658, 7658)
	if original.OrbitalSourceSpeed != nil {
		t.Fatal("accepted conflicting units")
	}
	CaptureSource(original, 0, 7658*3.6)
	markers := []database.Marker{{Original: original, Detector: "ISS / DosTel1 / Columbus ABSORBED PROXY Q=1"}}
	Calculate(markers)
	if markers[0].Speed != 7658 || markers[0].Original.OrbitalSpeedMethod != sourceEstimate ||
		markers[0].Detector != "ISS / DosTel1 / Columbus" || markers[0].Original.Provenance["quality_factor"] != "1" {
		t.Fatalf("unexpected source projection: %+v / %+v", markers[0], markers[0].Original)
	}
	stamp, millis := ImportTime(1648252800123, "")
	if stamp != 1648252800 || millis == nil || *millis != 1648252800123 {
		t.Fatalf("timestamp %d, original %v", stamp, millis)
	}
	stamp, millis = ImportTime(0, "2022-03-26T01:00:00.123+01:00")
	if stamp != 1648252800 || millis == nil || *millis != 1648252800123 {
		t.Fatalf("timestamp %d, original %v", stamp, millis)
	}
}
