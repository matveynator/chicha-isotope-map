package environment

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

type Providers struct {
	Archive   string
	Forecast  string
	Elevation string
	APIKey    string
	Client    *http.Client
}

func (providers Providers) get(endpoint string, query url.Values, destination any) error {
	parsedURL, err := url.Parse(endpoint)
	if err != nil {
		return fmt.Errorf("invalid environmental provider URL")
	}
	parsedURL.RawQuery = query.Encode()
	response, err := providers.Client.Get(parsedURL.String())
	if err != nil {
		return fmt.Errorf("environmental provider %s unavailable", parsedURL.Host)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return &ProviderError{response.StatusCode, response.Header.Get("Retry-After")}
	}
	return json.NewDecoder(io.LimitReader(response.Body, 4<<20)).Decode(destination)
}

type ProviderError struct {
	Status     int
	RetryAfter string
}

func (failure *ProviderError) Error() string {
	return fmt.Sprintf("environmental provider HTTP %d", failure.Status)
}

func (failure *ProviderError) Delay(now time.Time) time.Duration {
	if seconds, err := strconv.Atoi(failure.RetryAfter); err == nil && seconds >= 0 {
		return time.Duration(seconds) * time.Second
	}
	if parsed, err := http.ParseTime(failure.RetryAfter); err == nil {
		return max(0, parsed.Sub(now))
	}
	return 0
}

type WeatherQuery struct {
	Location
	Hour int64
}

type weatherField struct {
	key         string
	field       string
	unit        string
	factor      float64
	accumulated bool
	destination func(*Weather) **float64
}

func weatherFields() []weatherField {
	return []weatherField{
		{"temperature_2m", "airtemperature", "°C", 1, false, func(w *Weather) **float64 { return &w.AirTemperature }},
		{"relative_humidity_2m", "airhumidity", "%", 1, false, func(w *Weather) **float64 { return &w.AirHumidity }},
		{"surface_pressure", "surfacepressure", "hPa", 1, false, func(w *Weather) **float64 { return &w.SurfacePressure }},
		{"snow_depth", "snowdepth", "mm", 1000, false, func(w *Weather) **float64 { return &w.SnowDepth }},
		{"soil_moisture_0_to_7cm", "soilmoisture", "m³/m³ (0–7 cm)", 1, false, func(w *Weather) **float64 { return &w.SoilMoisture }},
		{"soil_temperature_0_to_7cm", "soiltemperature", "°C (0–7 cm)", 1, false, func(w *Weather) **float64 { return &w.SoilTemperature }},
		{"precipitation", "precipitation", "mm", 1, true, func(w *Weather) **float64 { return &w.Precipitation }},
		{"snowfall", "snowfall", "mm", 10, true, func(w *Weather) **float64 { return &w.Snowfall }},
		{"rain", "rain", "mm", 1, true, func(w *Weather) **float64 { return &w.Rain }},
		{"snow_cover", "snowcover", "%", 1, false, func(w *Weather) **float64 { return &w.SnowCover }},
		{"snow_depth_water_equivalent", "snowwaterequivalent", "mm", 1, false, func(w *Weather) **float64 { return &w.SnowWaterEquivalent }},
	}
}

type weatherResponse struct {
	Hourly map[string]json.RawMessage `json:"hourly"`
	Units  map[string]string          `json:"hourly_units"`
}

func (providers Providers) Weather(queries []WeatherQuery, recent bool) ([]Weather, error) {
	if len(queries) == 0 {
		return nil, nil
	}
	first, last := queries[0].Hour, queries[0].Hour
	latitudes := make([]string, len(queries))
	longitudes := make([]string, len(queries))
	for index, query := range queries {
		first, last = min(first, query.Hour), max(last, query.Hour)
		latitudes[index] = strconv.FormatFloat(query.Lat, 'f', 6, 64)
		longitudes[index] = strconv.FormatFloat(query.Lon, 'f', 6, 64)
	}
	query := url.Values{
		"latitude": {strings.Join(latitudes, ",")}, "longitude": {strings.Join(longitudes, ",")},
		"start_date": {time.Unix(first, 0).UTC().Format(time.DateOnly)}, "end_date": {time.Unix(last+3600, 0).UTC().Format(time.DateOnly)},
		"timeformat": {"unixtime"}, "timezone": {"GMT"}, "elevation": {"nan"},
	}
	if providers.APIKey != "" {
		query.Set("apikey", providers.APIKey)
	}
	fields := weatherFields()
	results := make([]Weather, len(queries))
	endpoint := providers.Archive
	type modelRequest struct {
		name       string
		fields     []weatherField
		resolution string
		optional   bool
	}
	models := []modelRequest{{"era5_land", fields[:6], "0.1°", false}, {"era5", append(append([]weatherField{}, fields[:3]...), fields[6:9]...), "0.25°", false}}
	if recent {
		endpoint = providers.Forecast
		models = []modelRequest{{"best_match", append(append([]weatherField{}, fields[:4]...), fields[6:9]...), "provider grid", false}}
	} else if endpoint != DefaultArchive {
		models = append(models, modelRequest{"era5_land", fields[9:10], "0.1°", true}, modelRequest{"era5_land", fields[10:], "0.1°", true})
	}
	for _, model := range models {
		var keys []string
		for _, field := range model.fields {
			keys = append(keys, field.key)
		}
		query.Set("hourly", strings.Join(keys, ","))
		query.Set("models", model.name)
		var payload json.RawMessage
		if err := providers.get(endpoint, query, &payload); err != nil {
			if failure, ok := err.(*ProviderError); ok && failure.Status == http.StatusBadRequest && model.optional {
				continue
			}
			return nil, err
		}
		var response []weatherResponse
		if strings.HasPrefix(strings.TrimSpace(string(payload)), "[") {
			if err := json.Unmarshal(payload, &response); err != nil {
				return nil, err
			}
		} else {
			response = make([]weatherResponse, 1)
			if err := json.Unmarshal(payload, &response[0]); err != nil {
				return nil, err
			}
		}
		if len(response) != len(queries) {
			return nil, fmt.Errorf("weather response location count mismatch")
		}
		for index, station := range response {
			var timestamps []int64
			if err := json.Unmarshal(station.Hourly["time"], &timestamps); err != nil {
				return nil, fmt.Errorf("invalid weather times: %w", err)
			}
			for _, field := range model.fields {
				hour := queries[index].Hour
				from := hour
				if field.accumulated {
					hour += 3600
				}
				var numbers []*float64
				if json.Unmarshal(station.Hourly[field.key], &numbers) != nil || len(numbers) != len(timestamps) {
					continue
				}
				for position, timestamp := range timestamps {
					if timestamp != hour || numbers[position] == nil || *field.destination(&results[index]) != nil {
						continue
					}
					factor := field.factor
					if field.field == "snowwaterequivalent" {
						switch station.Units[field.key] {
						case "m":
							factor = 1000
						case "mm", "kg/m²":
						default:
							continue
						}
					}
					normalized := *numbers[position] * factor
					*field.destination(&results[index]) = &normalized
					if results[index].Origins == nil {
						results[index].Origins = make(map[string]Origin)
					}
					results[index].Origins[field.field] = Origin{"Open-Meteo", model.name, "modelled", field.unit, model.resolution, from, hour}
				}
			}
		}
	}
	return results, nil
}

const DefaultArchive = "https://archive-api.open-meteo.com/v1/archive"
const DefaultForecast = "https://api.open-meteo.com/v1/forecast"
const DefaultElevation = "https://api.opentopodata.org/v1/srtm30m,aster30m"

func (providers Providers) Ground(locations []Location) ([]Terrain, error) {
	if len(locations) == 0 {
		return nil, nil
	}
	points := make([]string, len(locations))
	for index, location := range locations {
		points[index] = fmt.Sprintf("%.7f,%.7f", location.Lat, location.Lon)
	}
	request := url.Values{"locations": {strings.Join(points, "|")}, "interpolation": {"nearest"}}
	var response struct {
		Status  string `json:"status"`
		Results []struct {
			Elevation  *float64 `json:"elevation"`
			Dataset    string   `json:"dataset"`
			Datum      string   `json:"datum"`
			Resolution string   `json:"resolution"`
		} `json:"results"`
	}
	if err := providers.get(providers.Elevation, request, &response); err != nil {
		return nil, err
	}
	if response.Status != "OK" || len(response.Results) != len(locations) {
		return nil, fmt.Errorf("invalid terrain response")
	}
	terrain := make([]Terrain, len(locations))
	for index, sample := range response.Results {
		switch sample.Dataset {
		case "srtm30m", "aster30m":
			sample.Datum, sample.Resolution = "EGM96", "1 arc-second"
		}
		if sample.Elevation != nil && sample.Resolution != "" && sample.Datum != "" {
			terrain[index] = Terrain{Ground: sample.Elevation, Dataset: sample.Dataset, Datum: sample.Datum, Resolution: sample.Resolution}
		}
	}
	return terrain, nil
}

func Cell(location Location) [3]int {
	const radians = math.Pi / 180
	const radius = 6371008.8 / 250
	lat, lon := location.Lat*radians, location.Lon*radians
	return [3]int{
		int(math.Floor(radius * math.Cos(lat) * math.Cos(lon))),
		int(math.Floor(radius * math.Cos(lat) * math.Sin(lon))),
		int(math.Floor(radius * math.Sin(lat))),
	}
}

// PreferWeather retains previously available fields while a new model catches up.
func PreferWeather(preferred, previous Weather) Weather {
	provenance := make(map[string]Origin, len(preferred.Origins))
	for field, origin := range preferred.Origins {
		provenance[field] = origin
	}
	preferred.Origins = provenance
	for _, field := range weatherFields() {
		if *field.destination(&preferred) != nil || *field.destination(&previous) == nil {
			continue
		}
		*field.destination(&preferred) = *field.destination(&previous)
		if origin, ok := previous.Origins[field.field]; ok {
			if preferred.Origins == nil {
				preferred.Origins = make(map[string]Origin)
			}
			preferred.Origins[field.field] = origin
		}
	}
	return preferred
}
