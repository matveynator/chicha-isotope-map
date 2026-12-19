package environment

import (
	"math"
	"slices"
	"strings"
)

type Point struct {
	ID    int64
	Track string
	Unix  int64
	Location
	Model     string
	Transport string
	Speed     float64
	Original  Original
	Result    Result
	Flight    Flight
}

// MarkerAltitude projects only the vertical measurements used by the map popup.
type MarkerAltitude struct {
	SnowDepthMM          *float64 `json:"snowDepthMM,omitempty"`
	AirTemperature       *float64 `json:"airTemperature,omitempty"`
	DeviceTemperature    *float64 `json:"deviceTemperature,omitempty"`
	SeaLevel             *float64 `json:"seaLevel,omitempty"`
	AboveGround          *float64 `json:"aboveGround,omitempty"`
	Recorded             *float64 `json:"recorded,omitempty"`
	Ellipsoid            *float64 `json:"ellipsoid,omitempty"`
	TerrainElevation     *float64 `json:"terrainElevation,omitempty"`
	RecordedDatumUnknown bool     `json:"recordedDatumUnknown,omitempty"`
	SeaLevelEstimated    bool     `json:"seaLevelEstimated,omitempty"`
	GroundEstimated      bool     `json:"groundEstimated,omitempty"`
}

func AltitudeForMarker(details Details, geoidHeight *float64) MarkerAltitude {
	original := Value(details.Original)
	conditions := Value(details.Environment)
	altitude := MarkerAltitude{SnowDepthMM: conditions.SnowDepth, AirTemperature: conditions.AirTemperature}
	if altitude.AirTemperature == nil {
		altitude.DeviceTemperature = original.Temperature
	}
	if !UsableAltitude(original) {
		altitude.TerrainElevation = TerrainElevationForMarker(original, conditions.Terrain)
		return altitude
	}

	terrain := conditions.Terrain
	if terrain.Relative != nil && finiteAltitude(*terrain.Relative) {
		altitude.AboveGround = terrain.Relative
		altitude.GroundEstimated = true
	}
	switch strings.ToUpper(strings.TrimSpace(original.Datum)) {
	case "MSL", "EGM96", "EGM2008":
		altitude.SeaLevel = original.Altitude
		if original.GeoidHeight != nil && finiteAltitude(*original.GeoidHeight) {
			ellipsoid := *original.Altitude + *original.GeoidHeight
			if finiteAltitude(ellipsoid) {
				altitude.Ellipsoid = &ellipsoid
			}
		}
	case "WGS84":
		altitude.Ellipsoid = original.Altitude
		if geoidHeight != nil && finiteAltitude(*geoidHeight) {
			seaLevel := *original.Altitude - *geoidHeight
			altitude.SeaLevel = &seaLevel
		}
	case "AGL":
		altitude.AboveGround = original.Altitude
		altitude.GroundEstimated = false
		if terrain.Ground != nil && finiteAltitude(*terrain.Ground) &&
			(terrain.Datum == "EGM96" || terrain.Datum == "MSL") {
			seaLevel := *original.Altitude + *terrain.Ground
			altitude.SeaLevel = &seaLevel
			altitude.SeaLevelEstimated = true
		}
	}
	if altitude.SeaLevel == nil && altitude.AboveGround == nil {
		altitude.Recorded = original.Altitude
		altitude.RecordedDatumUnknown = original.Datum == "" &&
			(original.Format == "atomcloud-v2" || strings.HasPrefix(original.Provenance["altitude"], "atomfast:"))
	}
	return altitude
}

// TerrainElevationForMarker returns a surface estimate kept apart from GPS and clearance.
func TerrainElevationForMarker(original Original, terrain Terrain) *float64 {
	if original.Altitude != nil || terrain.Ground == nil || !finiteAltitude(*terrain.Ground) {
		return nil
	}
	switch terrain.Datum {
	case "MSL", "EGM96", "EGM2008":
		return terrain.Ground
	default:
		return nil
	}
}

func finiteAltitude(metres float64) bool {
	return !math.IsNaN(metres) && !math.IsInf(metres, 0)
}

func UsableAltitude(original Original) bool {
	fix := strings.ToUpper(strings.TrimSpace(original.Fix))
	return original.Altitude != nil && finiteAltitude(*original.Altitude) &&
		fix != "V" && fix != "NONE" && fix != "0" &&
		(original.FixQuality == nil || *original.FixQuality > 0)
}

const SpaceAltitudeThreshold = 19_200 // Approximate Armstrong limit in metres.

// SpaceAltitude uses Earth-referenced heights. The filter uses height above
// sea level, so ellipsoidal measurements need a geoid.
func SpaceAltitude(original Original, undulation func() *float64) (float64, bool) {
	// The embedded EGM96 corrections are smaller than this margin.
	if !UsableAltitude(original) || *original.Altitude < SpaceAltitudeThreshold-200 {
		return 0, false
	}
	height := *original.Altitude
	switch strings.ToUpper(strings.TrimSpace(original.Datum)) {
	case "MSL", "EGM96", "EGM2008":
	case "WGS84":
		offset := undulation()
		if offset == nil || !finiteAltitude(*offset) {
			return 0, false
		}
		height -= *offset
	default:
		return 0, false
	}
	return height, height > SpaceAltitudeThreshold
}

func CalculateTerrain(original Original, terrain Terrain, undulation *float64) Terrain {
	if !UsableAltitude(original) || terrain.Ground == nil || !finiteAltitude(*terrain.Ground) {
		return terrain
	}
	altitude := *original.Altitude
	switch {
	case original.Datum == terrain.Datum && terrain.Datum != "":
	case original.Datum == "MSL" && terrain.Datum == "EGM96" &&
		(IsSafecastLogFormat(original.Format) || strings.HasPrefix(original.Provenance["altitudeDatum"], "safecast:") ||
			strings.HasPrefix(original.Provenance["altitude"], "safecast:")):
		// These logs report GPS altitude above sea level, so the DEM gives an estimated clearance.
	case original.Datum == "WGS84" && terrain.Datum == "EGM96" && undulation != nil:
		altitude -= *undulation
	case original.Datum == "AGL":
		altitude += *terrain.Ground
	default:
		return terrain
	}
	relative := altitude - *terrain.Ground
	terrain.Relative = &relative
	if gpsError, ok := gpsUncertainty(original); ok {
		// Native surface models can include canopy and buildings.
		uncertainty := gpsError + 12
		if terrain.Dataset == "aster30m" {
			uncertainty += 8
		}
		terrain.Uncertainty = &uncertainty
	}
	return terrain
}

// IsSafecastLogFormat reports which raw device formats use GPS altitude above sea level.
func IsSafecastLogFormat(format string) bool {
	switch format {
	case "BMRDD", "BNRDD", "BNXRDD", "CZRA1":
		return true
	default:
		return strings.HasPrefix(format, "CZ") && strings.HasSuffix(format, "RDD")
	}
}

func gpsUncertainty(original Original) (float64, bool) {
	switch original.Fix {
	case "V", "none", "2d", "0":
		return 0, false
	}
	if original.HorizontalError != nil && (*original.HorizontalError < 0 || *original.HorizontalError > 30) {
		return 0, false
	}
	if original.HDOP != nil && (*original.HDOP <= 0 || *original.HDOP > 4) {
		return 0, false
	}
	if original.Satellites != nil && *original.Satellites < 4 {
		return 0, false
	}
	if original.VerticalError != nil && *original.VerticalError >= 0 {
		return max(3, *original.VerticalError), true
	}
	if original.HorizontalError != nil {
		return max(15, 2**original.HorizontalError), true
	}
	if original.HDOP != nil && (original.Fix == "A" || original.Fix == "3d" || original.Fix == "dgps") {
		return 30, true
	}
	return 0, false
}

// ClassifyFlight updates points owned by the caller in chronological order.
func ClassifyFlight(points []Point) {
	for index := range points {
		points[index].Flight = Flight{Status: "unknown"}
		terrain := points[index].Result.Terrain
		if terrain.Relative != nil && terrain.Uncertainty != nil && math.Abs(*terrain.Relative) <= *terrain.Uncertainty {
			points[index].Flight.Status = "ground"
		}
	}
	for start := 0; start < len(points); {
		if !above(points[start], 30) {
			start++
			continue
		}
		end := start + 1
		fast := above(points[start], 60)
		for end < len(points) && above(points[end], 30) {
			elapsed := points[end].Unix - points[end-1].Unix
			if elapsed <= 0 || elapsed > 30 {
				break
			}
			speed := Distance(points[end-1].Location, points[end].Location) / float64(elapsed)
			if speed > 400 {
				break
			}
			fast = fast && above(points[end], 60) && speed >= 20
			end++
		}
		elapsed := points[end-1].Unix - points[start].Unix
		takeoff := start > 0 && points[start-1].Flight.Status == "ground" && points[start].Unix-points[start-1].Unix <= 30
		landing := end < len(points) && points[end].Flight.Status == "ground" && points[end].Unix-points[end-1].Unix <= 30
		allHigh := true
		for index := start; index < end; index++ {
			allHigh = allHigh && above(points[index], 60)
		}
		if fast && end-start >= 3 && elapsed >= 30 || (allHigh || takeoff || landing) && end-start >= 5 && elapsed >= 60 {
			for index := start; index < end; index++ {
				points[index].Flight = Flight{"airborne", points[start].Unix, points[end-1].Unix}
			}
		}
		start = end
	}
}

func above(point Point, metres float64) bool {
	terrain := point.Result.Terrain
	return terrain.Relative != nil && terrain.Uncertainty != nil && *terrain.Relative-*terrain.Uncertainty >= metres
}

func CPS(original Original) *float64 {
	if original.CountStatus == "V" && original.Counts == nil {
		return nil
	}
	if original.Counts != nil && original.Integration != nil && *original.Integration > 0 && *original.Counts >= 0 {
		rate := *original.Counts / *original.Integration
		return &rate
	}
	if original.CountRate != nil && *original.CountRate >= 0 {
		return original.CountRate
	}
	return nil
}

func snowLabel(weather Weather) int {
	if weather.SnowDepth != nil && *weather.SnowDepth >= 10 || weather.SnowCover != nil && *weather.SnowCover >= 50 || weather.SnowWaterEquivalent != nil && *weather.SnowWaterEquivalent >= 2 {
		return 1
	}
	if weather.SnowDepth != nil && *weather.SnowDepth == 0 && Value(weather.SnowCover) == 0 && Value(weather.SnowWaterEquivalent) == 0 {
		return -1
	}
	return 0
}

func motion(speed float64) int {
	switch {
	case speed < .5:
		return 0
	case speed <= 3:
		return 1
	case speed <= 12:
		return 2
	default:
		return 3
	}
}

func comparable(first, second Point, radius float64) bool {
	if first.Model == "" || first.Model != second.Model || first.Flight.Status != "ground" || second.Flight.Status != "ground" ||
		Distance(first.Location, second.Location) > radius || motion(first.Speed) != motion(second.Speed) ||
		first.Original.Fix == "V" || second.Original.Fix == "V" ||
		Value(first.Original.HorizontalError) > radius/2 || Value(second.Original.HorizontalError) > radius/2 ||
		first.Transport != "" && second.Transport != "" && first.Transport != second.Transport {
		return false
	}
	return closeOptional(first.Original.Integration, second.Original.Integration, .1) &&
		closeOptional(first.Original.Temperature, second.Original.Temperature, 10) &&
		closeOptional(first.Result.SurfacePressure, second.Result.SurfacePressure, 15) &&
		closeOptional(first.Result.SoilMoisture, second.Result.SoilMoisture, .1) &&
		first.Result.Rain != nil && second.Result.Rain != nil && *first.Result.Rain < .1 && *second.Result.Rain < .1
}

func closeOptional(first, second *float64, maxDelta float64) bool {
	return first == nil || second == nil || math.Abs(*first-*second) <= maxDelta
}

func median(numbers []float64) float64 {
	slices.Sort(numbers)
	return (numbers[len(numbers)/2] + numbers[(len(numbers)-1)/2]) / 2
}

func attenuationBin(attenuation float64) int {
	for index, bound := range [...]float64{0, .1, .2, .35} {
		if attenuation < bound {
			return index
		}
	}
	return 4
}

func AnalyzeSnow(target Point, candidates []Point, radius float64) *Snow {
	targetRate := CPS(target.Original)
	if targetRate == nil || (snowLabel(target.Result.Weather) != 1 && (target.Result.AirTemperature == nil || *target.Result.AirTemperature > 5)) {
		return nil
	}
	type dailyObservation struct {
		label int
		rates []float64
	}
	days := make(map[int64]dailyObservation)
	for _, candidate := range candidates {
		label := snowLabel(candidate.Result.Weather)
		rate := CPS(candidate.Original)
		day := Hour(candidate.Unix) / 86400
		if day == Hour(target.Unix)/86400 || label == 0 || rate == nil || !comparable(target, candidate, radius) {
			continue
		}
		observation := days[day]
		if len(observation.rates) > 0 && observation.label != label {
			observation.label = 0
		} else {
			observation.label = label
		}
		observation.rates = append(observation.rates, *rate)
		days[day] = observation
	}
	dry := make(map[int64]float64)
	for day, observation := range days {
		if observation.label == -1 {
			dry[day] = median(observation.rates)
		}
	}
	result := &Snow{BaselineDays: len(dry)}
	if len(dry) < 3 {
		return result
	}
	baselines := make([]float64, 0, len(dry))
	for _, rate := range dry {
		baselines = append(baselines, rate)
	}
	baseline := median(baselines)
	result.Baseline = &baseline
	if baseline <= 0 {
		return result
	}
	attenuation := 1 - *targetRate/baseline
	result.Attenuation = &attenuation
	var snowy, clear, totalSnowy, totalClear int
	for day, observation := range days {
		if observation.label == 0 {
			continue
		}
		baselines = baselines[:0]
		for dryDay, rate := range dry {
			if dryDay != day {
				baselines = append(baselines, rate)
			}
		}
		if len(baselines) < 3 || median(baselines) <= 0 {
			continue
		}
		if observation.label == 1 {
			totalSnowy++
		} else {
			totalClear++
		}
		if attenuationBin(1-median(observation.rates)/median(baselines)) != attenuationBin(attenuation) {
			continue
		}
		if observation.label == 1 {
			snowy++
		} else {
			clear++
		}
	}
	result.CalibrationDays = snowy + clear
	if totalSnowy < 3 || totalClear < 3 || result.CalibrationDays < 5 {
		return result
	}
	count := float64(result.CalibrationDays)
	probability := float64(snowy) / count
	const z = 1.959963984540054
	centre := (probability + z*z/(2*count)) / (1 + z*z/count)
	margin := z * math.Sqrt((probability*(1-probability)+z*z/(4*count))/count) / (1 + z*z/count)
	result.Probability = &probability
	result.Confidence = &[2]float64{max(0, centre-margin), min(1, centre+margin)}
	return result
}

type TrackFlight struct {
	Status   string   `json:"status"`
	Segments []Flight `json:"segments"`
}

func SummarizeFlight(flights []Flight) TrackFlight {
	summary := TrackFlight{Status: "unknown", Segments: []Flight{}}
	for _, flight := range flights {
		switch flight.Status {
		case "airborne":
			summary.Segments = append(summary.Segments, flight)
		case "ground":
			summary.Status = "ground"
		}
	}
	if len(summary.Segments) == 0 {
		return summary
	}
	if summary.Status == "ground" {
		summary.Status = "mixed"
	} else {
		summary.Status = "airborne"
	}
	slices.SortFunc(summary.Segments, func(first, second Flight) int {
		switch {
		case first.From < second.From:
			return -1
		case first.From > second.From:
			return 1
		default:
			return 0
		}
	})
	merged := summary.Segments[:1]
	for _, segment := range summary.Segments[1:] {
		last := &merged[len(merged)-1]
		if segment.From <= last.To {
			last.To = max(last.To, segment.To)
		} else {
			merged = append(merged, segment)
		}
	}
	summary.Segments = merged
	return summary
}
