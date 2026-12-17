package orbit

import (
	"crypto/sha256"
	"encoding/base32"
	"encoding/binary"
	"math"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/matveynator/chicha-isotope-map/pkg/database"
	"github.com/matveynator/chicha-isotope-map/pkg/environment"
)

const (
	sourceEstimate   = "source-circular-estimate"
	sourceMeasured   = "source-measured"
	positionEstimate = "coordinate-estimate"
	unavailable      = "unavailable"
)

var legacyISS = regexp.MustCompile(`(?i)^ISS_(?:DosTel[12]|Lidal)_Columbus_(?:(?:absorbed-proxy|dose-equivalent)_)?[0-9]{8}T[0-9]{6}Z_[0-9a-f]{10}$`)

func IsRadLabISS(original *environment.Original) bool {
	if original == nil || original.Format != "nasa-radlab-csv" || original.Source != "NASA OSDR RadLab" {
		return false
	}
	source, err := url.Parse(original.Provenance["source_url"])
	return err == nil && source.Scheme == "https" && source.Host == "visualization.osdr.nasa.gov" &&
		source.Path == "/radlab/api/" && source.Query().Get("spacecraft") == "ISS"
}

func IsLegacyTrack(track string) bool {
	return len(track) >= 4 && strings.EqualFold(track[:4], "ISS_") && legacyISS.MatchString(track)
}

// IsISSDetector recognizes the label carried by older exports without RadLab metadata.
func IsISSDetector(label string) bool {
	return issInstrument(label) != ""
}

func issInstrument(label string) string {
	label = strings.TrimSpace(label)
	if len(label) < 3 || !strings.EqualFold(label[:3], "ISS") {
		return ""
	}
	station, remaining, separator := strings.Cut(label, "/")
	if !separator || !strings.EqualFold(strings.TrimSpace(station), "ISS") {
		return ""
	}
	detector, remaining, separator := strings.Cut(remaining, "/")
	if !separator {
		return ""
	}
	detector = strings.TrimSpace(detector)
	if !strings.EqualFold(detector, "DosTel1") && !strings.EqualFold(detector, "DosTel2") && !strings.EqualFold(detector, "Lidal") {
		return ""
	}
	module, _, _ := strings.Cut(remaining, "/")
	module = strings.TrimSpace(module)
	if strings.EqualFold(module, "Columbus") || strings.EqualFold(module, "Columbus ABSORBED PROXY Q=1") {
		return strings.ToLower(detector)
	}
	return ""
}

func DetectorPrefix(markers []database.Marker) string {
	for _, marker := range markers {
		instrument := issInstrument(marker.Detector)
		if instrument == "" {
			instrument = issInstrument(marker.DeviceName)
		}
		if instrument != "" {
			return "iss / " + instrument + " / columbus"
		}
	}
	return ""
}

// CompactTrackID uses the same ten-character alphabet as ordinary uploads.
func CompactTrackID(markers []database.Marker) string {
	const length = 10
	hash := sha256.New()
	var fields [48]byte
	for _, marker := range markers {
		binary.BigEndian.PutUint64(fields[0:8], uint64(marker.Date)) // #nosec G115 -- use the timestamp bit representation in the track fingerprint.
		binary.BigEndian.PutUint64(fields[8:16], math.Float64bits(marker.Lat))
		binary.BigEndian.PutUint64(fields[16:24], math.Float64bits(marker.Lon))
		binary.BigEndian.PutUint64(fields[24:32], math.Float64bits(marker.Altitude))
		binary.BigEndian.PutUint64(fields[32:40], math.Float64bits(marker.DoseRate))
		binary.BigEndian.PutUint64(fields[40:48], math.Float64bits(marker.CountRate))
		_, _ = hash.Write(fields[:])
	}
	return base32.StdEncoding.EncodeToString(hash.Sum(nil))[:length]
}

func Confirmed(track string, markers []database.Marker) bool {
	legacy := IsLegacyTrack(track)
	var plausible int
	for _, marker := range markers {
		if marker.Transport == database.OrbitTransport {
			return true
		}
		if IsRadLabISS(marker.Original) {
			return true
		}
		if legacy || IsISSDetector(marker.Detector) || IsISSDetector(marker.DeviceName) {
			if _, ok := orbitalHeight(marker); ok {
				plausible++
				if plausible >= 2 {
					return true
				}
			}
		}
	}
	return false
}

func orbitalSpeed(speed float64) bool {
	return speed >= 5000 && speed <= 10000
}

func orbitalHeight(marker database.Marker) (float64, bool) {
	height, valid := marker.Altitude, marker.AltitudeValid
	if marker.Original != nil && marker.Original.Altitude != nil {
		height, valid = *marker.Original.Altitude, true
	}
	return height, valid && height > 100_000 && height <= 2_000_000
}

// CaptureSource keeps attributed input separate from the speed the map projects.
func CaptureSource(original *environment.Original, metresPerSecond, kilometresPerHour float64) {
	if !IsRadLabISS(original) || original.OrbitalSourceSpeed != nil || original.OrbitalSpeedMethod != "" {
		return
	}
	method := strings.ToLower(strings.TrimSpace(original.Provenance["speed_method"]))
	switch method {
	case "estimated inertial speed of a circular orbit at reported altitude; not measured velocity.":
		if metresPerSecond == 0 {
			metresPerSecond = kilometresPerHour / 3.6
		}
		if kilometresPerHour != 0 && math.Abs(kilometresPerHour/3.6-metresPerSecond) > 0.5 {
			return
		}
		if orbitalSpeed(metresPerSecond) {
			original.OrbitalSourceSpeed = &metresPerSecond
			original.OrbitalSourceMethod = sourceEstimate
		}
	case "measured inertial velocity", "measured inertial speed":
		if original.Speed != nil && orbitalSpeed(*original.Speed) {
			original.OrbitalSourceSpeed = original.Speed
			original.OrbitalSourceMethod = sourceMeasured
		}
	}
}

// NormalizeImportTime avoids parsing the duplicate ISO timestamp on ordinary archives.
func NormalizeImportTime(original *environment.Original, unix int64, utc string) int64 {
	if !IsRadLabISS(original) {
		if unix >= 100_000_000_000 {
			return unix / 1000
		}
		if unix > 0 {
			return unix
		}
		date, _ := ImportTime(unix, utc)
		return date
	}
	date, millis := ImportTime(unix, utc)
	if millis != nil && original.TimestampMillis == nil {
		original.TimestampMillis = millis
	}
	if utc != "" {
		parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(utc))
		original.OrbitalTimestampConflict = err != nil || parsed.Unix() != date ||
			millis != nil && strings.Contains(utc, ".") && parsed.UnixMilli() != *millis
	}
	return date
}

// ImportTime normalizes each portable timestamp and retains its precision.
func ImportTime(unix int64, utc string) (int64, *int64) {
	parsed, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(utc))
	if unix >= 100_000_000_000 {
		return unix / 1000, &unix
	}
	if unix > 0 {
		if err == nil && parsed.Unix() == unix {
			millis := parsed.UnixMilli()
			return unix, &millis
		}
		return unix, nil
	}
	if err == nil {
		millis := parsed.UnixMilli()
		return parsed.Unix(), &millis
	}
	return 0, nil
}

func instant(marker database.Marker) int64 {
	date, _ := ImportTime(marker.Date, "")
	if date <= 0 {
		return 0
	}
	if marker.Original == nil {
		return date * 1000
	}
	original := marker.Original
	if original.OrbitalTimestampConflict {
		return 0
	}
	if utc := original.Provenance["measurement_timestamp_utc"]; utc != "" {
		parsed, err := time.Parse(time.RFC3339Nano, utc)
		if err != nil || parsed.Unix() != date {
			return 0
		}
	}
	if original.TimestampMillis != nil && *original.TimestampMillis/1000 == date {
		return *original.TimestampMillis
	}
	if marker.Date >= 100_000_000_000 {
		return marker.Date
	}
	return date * 1000
}

func orderingTime(marker database.Marker) int64 {
	if marker.Date >= 100_000_000_000 {
		return marker.Date
	}
	if marker.Original != nil && marker.Original.TimestampMillis != nil &&
		*marker.Original.TimestampMillis/1000 == marker.Date {
		return *marker.Original.TimestampMillis
	}
	return marker.Date * 1000
}

type position struct {
	x, y, z float64
	millis  int64
}

func earthFixed(marker database.Marker, millis int64) position {
	height, valid := orbitalHeight(marker)
	if !valid || millis <= 0 || !(environment.Location{Lat: marker.Lat, Lon: marker.Lon}).Valid() {
		return position{}
	}
	if original := marker.Original; original != nil && original.GeoidHeight != nil &&
		strings.EqualFold(original.Datum, "msl") {
		height += *original.GeoidHeight
	}
	latitude, longitude := marker.Lat*math.Pi/180, marker.Lon*math.Pi/180
	sinLatitude, cosLatitude := math.Sincos(latitude)
	sinLongitude, cosLongitude := math.Sincos(longitude)
	const eccentricitySquared = 0.0066943799901413165
	radius := 6378137 / math.Sqrt(1-eccentricitySquared*sinLatitude*sinLatitude)
	return position{
		x:      (radius + height) * cosLatitude * cosLongitude,
		y:      (radius + height) * cosLatitude * sinLongitude,
		z:      (radius*(1-eccentricitySquared) + height) * sinLatitude,
		millis: millis,
	}
}

func segmentSpeed(first, second position) float64 {
	delta := float64(second.millis-first.millis) / 1000
	if first.millis == 0 || second.millis == 0 || delta <= 0 || delta > 600 {
		return 0
	}
	// The relative rotation puts both positions in the inertial axes of the first epoch.
	sine, cosine := math.Sincos(7.292115e-5 * delta)
	x := cosine*second.x - sine*second.y
	y := sine*second.x + cosine*second.y
	dot := first.x*x + first.y*y + first.z*second.z
	cross := math.Hypot(math.Hypot(first.y*second.z-first.z*y, first.z*x-first.x*second.z), first.x*y-first.y*x)
	angle := math.Atan2(cross, dot)
	firstRadius := math.Hypot(math.Hypot(first.x, first.y), first.z)
	secondRadius := math.Hypot(math.Hypot(x, y), second.z)
	speed := math.Hypot(angle*(firstRadius+secondRadius)/2, secondRadius-firstRadius) / delta
	if orbitalSpeed(speed) {
		return speed
	}
	return 0
}

// Calculate owns the slice. Source and display methods stay with the raw measurement.
func Calculate(markers []database.Marker) {
	stamps := make(map[int64]int, len(markers))
	for _, marker := range markers {
		stamps[instant(marker)]++
	}
	slices.SortStableFunc(markers, func(first, second database.Marker) int {
		firstTime, secondTime := orderingTime(first), orderingTime(second)
		if firstTime < secondTime {
			return -1
		}
		if firstTime > secondTime {
			return 1
		}
		return 0
	})
	positions := make([]position, len(markers))
	for index, marker := range markers {
		stamp := instant(marker)
		if stamps[stamp] == 1 {
			positions[index] = earthFixed(marker, stamp)
		}
	}
	for index := range markers {
		marker := &markers[index]
		original := environment.Value(marker.Original)
		marker.Transport = database.OrbitTransport
		marker.Speed = 0
		original.OrbitalSpeedMethod = unavailable
		hasSourceSpeed := IsRadLabISS(&original) && original.OrbitalSourceSpeed != nil &&
			orbitalSpeed(*original.OrbitalSourceSpeed)
		if hasSourceSpeed && original.OrbitalSourceMethod == sourceMeasured {
			marker.Speed = *original.OrbitalSourceSpeed
			original.OrbitalSpeedMethod = sourceMeasured
		} else {
			if index > 0 {
				marker.Speed = segmentSpeed(positions[index-1], positions[index])
			}
			if marker.Speed == 0 && index+1 < len(markers) {
				marker.Speed = segmentSpeed(positions[index], positions[index+1])
			}
			if marker.Speed > 0 {
				original.OrbitalSpeedMethod = positionEstimate
			} else if hasSourceSpeed && original.OrbitalSourceMethod == sourceEstimate {
				marker.Speed = *original.OrbitalSourceSpeed
				original.OrbitalSpeedMethod = sourceEstimate
			}
		}
		marker.Detector = cleanDetector(marker.Detector, &original)
		marker.DeviceName = cleanDetector(marker.DeviceName, &original)
		marker.Original = &original
		// The marker owns the updated original, including any archived details.
		if marker.Environmental != nil {
			details := *marker.Environmental
			details.Original = marker.Original
			marker.Environmental = &details
		}
	}
}

func cleanDetector(name string, original *environment.Original) string {
	candidate := strings.TrimRight(strings.TrimSpace(name), " )]")
	const suffix = "ABSORBED PROXY Q=1"
	if !strings.HasSuffix(strings.ToUpper(candidate), suffix) {
		return name
	}
	if original.Provenance["dose_kind"] == "" || original.Provenance["warning"] == "" || original.Provenance["quality_factor"] == "" {
		provenance := make(map[string]string, len(original.Provenance)+2)
		for key, recorded := range original.Provenance {
			provenance[key] = recorded
		}
		if provenance["dose_kind"] == "" {
			provenance["dose_kind"] = "absorbed-proxy"
		}
		provenance["quality_factor"] = "1"
		if provenance["warning"] == "" {
			provenance["warning"] = "Absorbed dose displayed using quality factor 1; not measured dose equivalent."
		}
		original.Provenance = provenance
	}
	return strings.TrimRight(strings.TrimSpace(candidate[:len(candidate)-len(suffix)]), " /-(:[")
}
