package environment

import (
	"math"
	"strconv"
	"strings"
)

// Original contains observations supplied by the recording device or file.
type Original struct {
	Format                   string              `json:"format,omitempty"`
	Source                   string              `json:"source,omitempty"`
	DeviceID                 *string             `json:"deviceID"`
	PublicDeviceID           bool                `json:"publicDeviceID,omitempty"`
	TimestampMillis          *int64              `json:"timestampMillis,omitempty"`
	Altitude                 *float64            `json:"altitude"`
	Datum                    string              `json:"altitudeDatum,omitempty"`
	GeoidHeight              *float64            `json:"geoidHeight"`
	Temperature              *float64            `json:"temperature"`
	Humidity                 *float64            `json:"humidity"`
	Pressure                 *float64            `json:"pressure"`
	Speed                    *float64            `json:"speed"`
	OrbitalSourceSpeed       *float64            `json:"orbitalSourceSpeedMS,omitempty"`
	OrbitalSourceMethod      string              `json:"orbitalSourceMethod,omitempty"`
	OrbitalSpeedMethod       string              `json:"orbitalSpeedMethod,omitempty"`
	OrbitalTimestampConflict bool                `json:"orbitalTimestampConflict,omitempty"`
	FixQuality               *int                `json:"gpsFixQuality"`
	Fix                      string              `json:"gpsFix,omitempty"`
	Satellites               *int                `json:"satellites"`
	HDOP                     *float64            `json:"hdop"`
	VDOP                     *float64            `json:"vdop"`
	HorizontalError          *float64            `json:"horizontalAccuracy"`
	VerticalError            *float64            `json:"verticalAccuracy"`
	Counts                   *float64            `json:"rawCounts"`
	Integration              *float64            `json:"integrationSeconds"`
	MinuteCounts             *float64            `json:"minuteCounts"`
	TotalCounts              *float64            `json:"totalCounts"`
	CountRate                *float64            `json:"reportedCPS"`
	CountStatus              string              `json:"countStatus,omitempty"`
	AtomCloud                *AtomCloudTelemetry `json:"atomCloud,omitempty"`
	Provenance               map[string]string   `json:"provenance,omitempty"`
}

// AtomCloudTelemetry retains the public device codes and instrument readings
// that have no equivalent field in the shared observation model.
type AtomCloudTelemetry struct {
	DeviceCode           *int     `json:"deviceCode,omitempty"`
	DeviceModel          string   `json:"deviceModel,omitempty"`
	SearchMode           *int     `json:"searchMode,omitempty"`
	Sensitivity          *float64 `json:"sensitivity,omitempty"`
	SearchErrorPercent   *float64 `json:"searchErrorPercent,omitempty"`
	MagneticField        *float64 `json:"magneticField,omitempty"`
	MagneticAccuracyCode *int     `json:"magneticAccuracyCode,omitempty"`
}

// Public removes private telemetry identifiers before serving portable records.
func (original Original) Public() Original {
	if !original.PublicDeviceID {
		original.DeviceID = nil
	}
	return original
}

type Origin struct {
	Provider   string `json:"provider"`
	Model      string `json:"model"`
	Kind       string `json:"kind"`
	Unit       string `json:"unit"`
	Resolution string `json:"resolution,omitempty"`
	From       int64  `json:"from"`
	To         int64  `json:"to"`
}

type Weather struct {
	SnowDepth           *float64          `json:"snowdepth"`
	AirTemperature      *float64          `json:"airtemperature"`
	AirHumidity         *float64          `json:"airhumidity"`
	SurfacePressure     *float64          `json:"surfacepressure"`
	Precipitation       *float64          `json:"precipitation"`
	Snowfall            *float64          `json:"snowfall"`
	Rain                *float64          `json:"rain"`
	SoilMoisture        *float64          `json:"soilmoisture"`
	SoilTemperature     *float64          `json:"soiltemperature"`
	SnowCover           *float64          `json:"snowcover"`
	SnowWaterEquivalent *float64          `json:"snowwaterequivalent"`
	Origins             map[string]Origin `json:"provenance,omitempty"`
}

type Terrain struct {
	Ground      *float64 `json:"groundelevation"`
	Relative    *float64 `json:"relativealtitude"`
	Uncertainty *float64 `json:"relativeAltitudeUncertainty"`
	Dataset     string   `json:"terrainDataset,omitempty"`
	Datum       string   `json:"terrainDatum,omitempty"`
	Resolution  string   `json:"terrainResolution,omitempty"`
}

type Result struct {
	Weather
	Terrain
}

type Flight struct {
	Status string `json:"status"`
	From   int64  `json:"segmentFrom,omitempty"`
	To     int64  `json:"segmentTo,omitempty"`
}

type Snow struct {
	Baseline        *float64    `json:"baselineCPS"`
	Attenuation     *float64    `json:"attenuation"`
	Probability     *float64    `json:"snowProbability"`
	BaselineDays    int         `json:"baselineDays"`
	CalibrationDays int         `json:"calibrationDays"`
	Confidence      *[2]float64 `json:"confidence95"`
}

// ArchivedDetails preserves a portable export without using its analyses as local evidence.
type ArchivedDetails struct {
	Environment *Result `json:"environment"`
	Airborne    *Flight `json:"airborne"`
	Snow        *Snow   `json:"snowAnalysis"`
}

type Details struct {
	Archived    *ArchivedDetails `json:"archived,omitempty"`
	Original    *Original        `json:"original"`
	Environment *Result          `json:"environment"`
	Airborne    *Flight          `json:"airborne"`
	Snow        *Snow            `json:"snowAnalysis"`
}

func Number(raw string) *float64 {
	number, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(number) || math.IsInf(number, 0) {
		return nil
	}
	return &number
}

func Integer(raw string) *int {
	number, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil {
		return nil
	}
	return &number
}

func Text(raw string) *string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func Value[T any](pointer *T) T {
	if pointer == nil {
		var zero T
		return zero
	}
	return *pointer
}

type Location struct {
	Lat float64
	Lon float64
}

func (location Location) Valid() bool {
	return math.Abs(location.Lat) <= 90 && math.Abs(location.Lon) <= 180
}

func Distance(first, second Location) float64 {
	const radians = math.Pi / 180
	latitude := math.Sin((second.Lat - first.Lat) * radians / 2)
	longitude := math.Sin((second.Lon - first.Lon) * radians / 2)
	haversine := latitude*latitude + longitude*longitude*math.Cos(first.Lat*radians)*math.Cos(second.Lat*radians)
	return 2 * 6371008.8 * math.Asin(math.Sqrt(min(1, max(0, haversine))))
}

func Hour(unix int64) int64 {
	return unix - (unix%3600+3600)%3600
}

func LongitudeDelta(latitude, radius float64) float64 {
	cosine := math.Cos(latitude * math.Pi / 180)
	if cosine < 1e-8 {
		return 180
	}
	return min(180, radius/(110000*cosine))
}
