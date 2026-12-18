package environment

import (
	"io"
	"math"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"
)

func pointer[T any](value T) *T { return &value }

func TestAltitudeForMarkerDistinguishesHeightReferences(t *testing.T) {
	for _, test := range []struct {
		name     string
		original Original
		terrain  Terrain
		want     MarkerAltitude
	}{
		{"below sea level", Original{Altitude: pointer(-2.0), Datum: "MSL"}, Terrain{}, MarkerAltitude{SeaLevel: pointer(-2.0)}},
		{"ground measurement without terrain", Original{Altitude: pointer(0.0), Datum: "AGL"}, Terrain{}, MarkerAltitude{AboveGround: pointer(0.0)}},
		{"ground measurement with terrain", Original{Altitude: pointer(63.0), Datum: "AGL"}, Terrain{Ground: pointer(1185.0), Datum: "EGM96"},
			MarkerAltitude{SeaLevel: pointer(1248.0), AboveGround: pointer(63.0), SeaLevelEstimated: true}},
		{"unknown reference", Original{Altitude: pointer(120.0)}, Terrain{Ground: pointer(100.0), Datum: "EGM96"},
			MarkerAltitude{Recorded: pointer(120.0)}},
		{"missing altitude", Original{}, Terrain{Ground: pointer(100.0), Datum: "EGM96"}, MarkerAltitude{TerrainElevation: pointer(100.0)}},
		{"invalid GPS fix", Original{Altitude: pointer(120.0), Datum: "MSL", Fix: "V"}, Terrain{}, MarkerAltitude{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			details := Details{Original: &test.original, Environment: &Result{Terrain: test.terrain}}
			if altitude := AltitudeForMarker(details, nil); !reflect.DeepEqual(altitude, test.want) {
				t.Fatalf("altitude = %+v, want %+v", altitude, test.want)
			}
		})
	}
}

func TestTerrainPreservesAltitudeAndRequiresCompatibleDatum(t *testing.T) {
	geoid, err := EGM96()
	if err != nil {
		t.Fatal(err)
	}
	undulation := geoid(Location{Lat: 0, Lon: 0})
	if undulation == nil || math.Abs(*undulation-17.16) > .3 {
		t.Fatalf("unexpected geoid undulation %v", Value(undulation))
	}
	original := Original{Altitude: pointer(13.0), Datum: "WGS84", VerticalError: pointer(5.0)}
	dem := Terrain{Ground: pointer(0.0), Dataset: "srtm30m", Datum: "EGM96"}
	terrain := CalculateTerrain(original, dem, undulation)
	if terrain.Relative == nil || *terrain.Relative >= 0 || *original.Altitude != 13 {
		t.Fatalf("terrain %+v, original %+v", terrain, original)
	}
	original.Datum = "MSL"
	if terrain := CalculateTerrain(original, dem, undulation); terrain.Relative != nil {
		t.Fatalf("unknown vertical datum produced AGL: %+v", terrain)
	}
}

func TestClassifyFlightUsesSustainedHeight(t *testing.T) {
	for _, test := range []struct {
		name    string
		agl     float64
		lonStep float64
		fix     string
		want    string
	}{
		{"airliner", 5000, .03, "3d", "airborne"},
		{"hover", 110, 0, "3d", "airborne"},
		{"hill road", 2, .001, "3d", "ground"},
		{"invalid GPS", 110, 0, "V", "unknown"},
	} {
		t.Run(test.name, func(t *testing.T) {
			points := make([]Point, 7)
			for index := range points {
				original := Original{Altitude: pointer(100 + test.agl), Datum: "EGM96", Fix: test.fix, VerticalError: pointer(4.0)}
				points[index] = Point{Unix: int64(index) * 10, Location: Location{Lat: 50, Lon: float64(index) * test.lonStep}, Original: original, Result: Result{Terrain: CalculateTerrain(original, Terrain{Ground: pointer(100.0), Datum: "EGM96"}, nil)}}
			}
			ClassifyFlight(points)
			if points[3].Flight.Status != test.want {
				t.Fatalf("got %+v, expected %s", points[3].Flight, test.want)
			}
			if test.want == "airborne" && points[3].Flight.To-points[3].Flight.From != 60 {
				t.Fatalf("incorrect segment %+v", points[3].Flight)
			}
		})
	}
}

func TestSnowUsesDetectorTypeAndIndependentDays(t *testing.T) {
	const day = 86400
	makePoint := func(date int64, rate, depth float64) Point {
		return Point{Unix: date * day, Location: Location{Lat: 50, Lon: 10}, Model: "rc-103", Flight: Flight{Status: "ground"},
			Original: Original{CountRate: pointer(rate), DeviceID: pointer("different-device")},
			Result:   Result{Weather: Weather{SnowDepth: pointer(depth), Rain: pointer(0.0), AirTemperature: pointer(2.0)}},
		}
	}
	target := makePoint(100, 8, 20)
	target.Original.DeviceID = pointer("target-device")
	var candidates []Point
	for index := int64(1); index <= 6; index++ {
		candidates = append(candidates, makePoint(index, 10, 0), makePoint(index+10, 8, 20))
	}
	for duplicate := 0; duplicate < 250; duplicate++ {
		candidates = append(candidates, makePoint(1, 10, 0))
	}
	result := AnalyzeSnow(target, candidates, 35)
	if result == nil || result.BaselineDays != 6 || Value(result.Baseline) != 10 || math.Abs(Value(result.Attenuation)-.2) > 1e-10 || result.Confidence == nil {
		t.Fatalf("unexpected snow analysis %+v", result)
	}
	if sparse := AnalyzeSnow(target, candidates[:2], 35); sparse.Baseline != nil || sparse.Probability != nil {
		t.Fatalf("insufficient data produced an estimate: %+v", sparse)
	}
}

type testTransport func(*http.Request) (*http.Response, error)

func (transport testTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestWeatherKeepsNullsAndUsesAccumulationInterval(t *testing.T) {
	start := time.Date(2024, 1, 1, 23, 0, 0, 0, time.UTC)
	provider := Providers{Archive: DefaultArchive, Client: &http.Client{Transport: testTransport(func(request *http.Request) (*http.Response, error) {
		query := request.URL.Query()
		if query.Get("end_date") != "2024-01-02" {
			t.Fatalf("midnight request is missing the following day: %s", request.URL)
		}
		body := `{"hourly":{"time":[1704150000,1704153600],"temperature_2m":[0,1],"snow_depth":[0.04,null],"rain":[9,0],"surface_pressure":[1012,1013]}}`
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(body))}, nil
	})}}
	found, err := provider.Weather([]WeatherQuery{{Location{Lat: 0, Lon: 0}, start.Unix()}}, false)
	if err != nil {
		t.Fatal(err)
	}
	weather := found[0]
	if Value(weather.SnowDepth) != 40 || weather.AirTemperature == nil || *weather.AirTemperature != 0 ||
		weather.Rain == nil || *weather.Rain != 0 || weather.SnowWaterEquivalent != nil ||
		weather.Origins["rain"].To-weather.Origins["rain"].From != 3600 {
		t.Fatalf("unexpected weather %+v", weather)
	}
}

func TestWeatherCacheDistanceAcrossDateLine(t *testing.T) {
	first := Location{Lat: 80, Lon: 179.999}
	second := Location{Lat: 80, Lon: -179.999}
	if Distance(first, second) > 500 || Hour(3599) == Hour(3600) || Hour(-1) != -3600 {
		t.Fatal("weather lookup would cross an hour or miss the date line")
	}
}
