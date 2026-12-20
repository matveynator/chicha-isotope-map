package main

import (
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"image/color"
	"image/png"
	"io"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/matveynator/chicha-isotope-map/pkg/api"
	"github.com/matveynator/chicha-isotope-map/pkg/database"
	"github.com/matveynator/chicha-isotope-map/pkg/dem"
	"github.com/matveynator/chicha-isotope-map/pkg/enrichment"
	"github.com/matveynator/chicha-isotope-map/pkg/environment"
	"github.com/matveynator/chicha-isotope-map/pkg/radlabimport"
	"github.com/matveynator/chicha-isotope-map/pkg/safecastimport"
	"github.com/matveynator/chicha-isotope-map/pkg/tracksync"
	"github.com/matveynator/chicha-isotope-map/pkg/webdelivery"
	"golang.org/x/net/websocket"
)

func TestAPIDocsHandlerRejectsHostHeaderMarkup(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "http://example.test/api", nil)
	request.Host = `example.test"><script>alert(1)</script>`
	response := httptest.NewRecorder()

	apiDocsHandler(response, request)

	if response.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusBadRequest)
	}
	if strings.Contains(response.Body.String(), "<script>") {
		t.Fatal("response contains executable Host header markup")
	}
}

func TestAPIDocsHandlerRendersEscapedTemplateModel(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "http://example.test/api", nil)
	response := httptest.NewRecorder()

	apiDocsHandler(response, request)

	if response.Code != http.StatusOK {
		t.Fatalf("status = %d, want %d", response.Code, http.StatusOK)
	}
	body := response.Body.String()
	if strings.Contains(body, "__BASE_URL__") || strings.Contains(body, "{{.BaseURL}}") {
		t.Fatal("API documentation contains an unresolved template placeholder")
	}
	if !strings.Contains(body, "http://example.test/api") {
		t.Fatal("API documentation does not contain its resolved API root")
	}
}

func TestValidateShortRedirectTargetRequiresSameOrigin(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "https://example.test/s/ABC123", nil)

	if target, ok := validateShortRedirectTarget(request, "https://example.test/tracks/1"); !ok || target == "" {
		t.Fatalf("same-origin target rejected: target=%q ok=%v", target, ok)
	}
	for _, target := range []string{
		"https://attacker.test/",
		"javascript:alert(1)",
		"//attacker.test/path",
		"https://user@example.test/path",
	} {
		if validated, ok := validateShortRedirectTarget(request, target); ok {
			t.Fatalf("unsafe target %q accepted as %q", target, validated)
		}
	}
}

func TestRequestOriginRejectsUnsupportedForwardedScheme(t *testing.T) {
	request := httptest.NewRequest(http.MethodGet, "http://example.test/", nil)
	request.Header.Set("X-Forwarded-Proto", "javascript")
	if _, err := requestOrigin(request); err == nil {
		t.Fatal("requestOrigin accepted an unsupported forwarded scheme")
	}
}

func TestMapHandlerRendersConfiguredOSMVectorStylesWithoutCARTO(t *testing.T) {
	previousLightStyleURL := *osmVectorLightStyleURL
	previousDarkStyleURL := *osmVectorDarkStyleURL
	previousTranslations := translations
	t.Cleanup(func() {
		*osmVectorLightStyleURL = previousLightStyleURL
		*osmVectorDarkStyleURL = previousDarkStyleURL
		translations = previousTranslations
	})

	*osmVectorLightStyleURL = "https://maps.example/light.json"
	*osmVectorDarkStyleURL = "https://maps.example/dark.json"
	translations = map[string]map[string]string{"en": {}}

	request := httptest.NewRequest("GET", "http://example.test/?theme=dark", nil)
	response := httptest.NewRecorder()
	mapHandler(response, request)

	if response.Code != 200 {
		t.Fatalf("status = %d, want 200", response.Code)
	}
	responseBody := response.Body.String()
	for _, expected := range []string{
		`light: "https://maps.example/light.json"`,
		`dark: "https://maps.example/dark.json"`,
		embeddedWebAssets.Base() + "map.js",
		embeddedWebAssets.Base() + "map.css",
	} {
		if !strings.Contains(responseBody, expected) {
			t.Fatalf("rendered map does not contain %q", expected)
		}
	}
	if strings.Contains(responseBody, "cartocdn.com") {
		t.Fatal("rendered map still references CARTO tiles")
	}
}

func TestLicenseHandlerServesMapLibreNotices(t *testing.T) {
	for _, licenseCode := range []string{"maplibre", "maplibre-leaflet"} {
		request := httptest.NewRequest("GET", "http://example.test/licenses/"+licenseCode, nil)
		response := httptest.NewRecorder()
		licenseHandler(response, request)

		if response.Code != 200 {
			t.Fatalf("%s status = %d, want 200", licenseCode, response.Code)
		}
		if !strings.Contains(response.Body.String(), "Permission") {
			t.Fatalf("%s notice does not contain its license grant", licenseCode)
		}
	}
}

func TestFastMergeMarkersByZoomKeepsHighestDoseRepresentative(t *testing.T) {
	markers := []database.Marker{
		{ID: 1, Lat: 10.000000, Lon: 20.000000, DoseRate: 0.08, Date: 100, TrackID: "low"},
		{ID: 2, Lat: 10.000001, Lon: 20.000001, DoseRate: 0.42, Date: 90, TrackID: "high", Detector: "detector-a"},
	}

	merged := fastMergeMarkersByZoom(markers, 10, radiusForZoom(10))
	if len(merged) != 1 {
		t.Fatalf("merged len = %d, want 1", len(merged))
	}
	got := merged[0]
	if got.DoseRate != 0.42 {
		t.Fatalf("dose = %v, want high dose", got.DoseRate)
	}
	if got.TrackID != "high" {
		t.Fatalf("trackID = %q, want high marker track", got.TrackID)
	}
	if got.Detector != "detector-a" {
		t.Fatalf("detector = %q, want representative detector", got.Detector)
	}
	if got.Zoom != 10 {
		t.Fatalf("zoom = %d, want 10", got.Zoom)
	}
}

func TestFastMergeMarkersByZoomTieBreaksByLatestDate(t *testing.T) {
	markers := []database.Marker{
		{ID: 1, Lat: 10.000000, Lon: 20.000000, DoseRate: 0.42, Date: 100, TrackID: "older"},
		{ID: 2, Lat: 10.000001, Lon: 20.000001, DoseRate: 0.42, Date: 200, TrackID: "newer"},
	}

	merged := fastMergeMarkersByZoom(markers, 10, radiusForZoom(10))
	if len(merged) != 1 {
		t.Fatalf("merged len = %d, want 1", len(merged))
	}
	if merged[0].TrackID != "newer" {
		t.Fatalf("trackID = %q, want latest marker", merged[0].TrackID)
	}
}

func collectAggregateMarkers(t *testing.T, markers []database.Marker) []database.Marker {
	t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	base := make(chan database.Marker, len(markers))
	out := aggregateMarkers(ctx, base, nil, 10)
	for _, marker := range markers {
		base <- marker
	}
	close(base)

	var got []database.Marker
	for marker := range out {
		got = append(got, marker)
	}
	return got
}

func TestAggregateMarkersEmitsReplacementWinnersInInputOrder(t *testing.T) {
	got := collectAggregateMarkers(t, []database.Marker{
		{ID: 1, Lat: 10.000000, Lon: 20.000000, DoseRate: 0.08, Date: 100, TrackID: "low"},
		{ID: 2, Lat: 10.000001, Lon: 20.000001, DoseRate: 0.42, Date: 120, TrackID: "high"},
	})

	if len(got) != 2 {
		t.Fatalf("aggregated len = %d, want 2 replacement emissions", len(got))
	}
	if got[0].DoseRate != 0.08 || got[1].DoseRate != 0.42 {
		t.Fatalf("aggregated doses = %v, %v; want input-order low then high", got[0].DoseRate, got[1].DoseRate)
	}
	if got[0].AggregateKey == "" || got[0].AggregateKey != got[1].AggregateKey {
		t.Fatalf("aggregate keys = %q, %q; want stable replacement key", got[0].AggregateKey, got[1].AggregateKey)
	}
}

func TestAggregateMarkersPreservesInputOrderAcrossCells(t *testing.T) {
	got := collectAggregateMarkers(t, []database.Marker{
		{ID: 1, Lat: 20.000000, Lon: 20.000000, DoseRate: 0.20, Date: 100, TrackID: "first"},
		{ID: 2, Lat: 10.000000, Lon: 10.000000, DoseRate: 0.30, Date: 120, TrackID: "second"},
	})

	if len(got) != 2 {
		t.Fatalf("aggregated len = %d, want 2", len(got))
	}
	if got[0].TrackID != "first" || got[1].TrackID != "second" {
		t.Fatalf("aggregated order = %q, %q; want input order", got[0].TrackID, got[1].TrackID)
	}
	if got[0].AggregateKey == "" || got[1].AggregateKey == "" || got[0].AggregateKey == got[1].AggregateKey {
		t.Fatalf("aggregate keys = %q, %q; want distinct stable keys", got[0].AggregateKey, got[1].AggregateKey)
	}
}

func TestMapMarkerStreamZoomUsesRequestedZoom(t *testing.T) {
	if got := mapMarkerStreamZoom(8); got != 8 {
		t.Fatalf("map stream zoom = %d, want requested zoom", got)
	}
}

func TestAggregateMarkersSuppressesWeakerLaterMarkerPerCell(t *testing.T) {
	got := collectAggregateMarkers(t, []database.Marker{
		{ID: 1, Lat: 10.000000, Lon: 20.000000, DoseRate: 0.42, Date: 100, TrackID: "high"},
		{ID: 2, Lat: 10.000001, Lon: 20.000001, DoseRate: 0.08, Date: 120, TrackID: "low"},
	})

	if len(got) != 1 {
		t.Fatalf("aggregated len = %d, want 1", len(got))
	}
	if got[0].DoseRate != 0.42 || got[0].TrackID != "high" || got[0].AggregateKey == "" {
		t.Fatalf("aggregated marker = %+v, want high dose marker with aggregate key", got[0])
	}
}

func TestGenerateSerialNumberReturnsDistinctCompactIdentifiers(t *testing.T) {
	const generatedCount = 128
	identifiers := make(map[string]struct{}, generatedCount)

	for range generatedCount {
		identifier := GenerateSerialNumber()
		if len(identifier) != 10 {
			t.Fatalf("identifier length = %d, want 10", len(identifier))
		}
		if _, exists := identifiers[identifier]; exists {
			t.Fatalf("duplicate identifier %q", identifier)
		}
		identifiers[identifier] = struct{}{}
	}
}

func decodeQRHandlerPNG(t *testing.T, response *httptest.ResponseRecorder) color.RGBA {
	t.Helper()

	if response.Code != http.StatusOK {
		t.Fatalf("QR status = %d, want %d", response.Code, http.StatusOK)
	}
	if got := response.Header().Get("Content-Type"); got != "image/png" {
		t.Fatalf("Content-Type = %q, want image/png", got)
	}
	if got := response.Header().Get("Cache-Control"); got != "no-store" {
		t.Fatalf("Cache-Control = %q, want no-store", got)
	}
	if got := response.Header().Get("Content-Disposition"); got != "inline; filename=\"qr.png\"" {
		t.Fatalf("Content-Disposition = %q", got)
	}

	img, err := png.Decode(bytes.NewReader(response.Body.Bytes()))
	if err != nil {
		t.Fatalf("decode QR PNG: %v", err)
	}
	if got := img.Bounds().Dx(); got != 1500 {
		t.Fatalf("QR width = %d, want 1500", got)
	}
	if got := img.Bounds().Dy(); got != 1500 {
		t.Fatalf("QR height = %d, want 1500", got)
	}

	x := img.Bounds().Min.X + img.Bounds().Dx()/2
	y := img.Bounds().Min.Y + img.Bounds().Dy()/2
	r, g, b, a := img.At(x, y).RGBA()
	return color.RGBA{uint8(r >> 8), uint8(g >> 8), uint8(b >> 8), uint8(a >> 8)}
}

func TestQrPngHandlerUsesRadiationLogoByDefault(t *testing.T) {
	request := httptest.NewRequest(
		http.MethodGet,
		"http://example.test/qrpng?u=https%3A%2F%2Fexample.test%2Fmap%3Flat%3D51.3%26lon%3D30.1",
		nil,
	)
	response := httptest.NewRecorder()

	qrPngHandler(response, request)

	center := decodeQRHandlerPNG(t, response)
	want := color.RGBA{233, 192, 35, 255}
	if center != want {
		t.Fatalf("default QR center = %#v, want radiation logo color %#v", center, want)
	}
}

func TestQrPngHandlerPlainModeLeavesQRWithoutRadiationLogo(t *testing.T) {
	request := httptest.NewRequest(
		http.MethodGet,
		"http://example.test/qrpng?plain=1&u=https%3A%2F%2Fexample.test%2Fmap%3Flat%3D51.3%26lon%3D30.1",
		nil,
	)
	response := httptest.NewRecorder()

	qrPngHandler(response, request)

	center := decodeQRHandlerPNG(t, response)
	radiationYellow := color.RGBA{233, 192, 35, 255}
	if center == radiationYellow {
		t.Fatalf("plain QR still contains radiation logo color at center: %#v", center)
	}
	if center != (color.RGBA{0, 0, 0, 255}) && center != (color.RGBA{255, 255, 255, 255}) {
		t.Fatalf("plain QR center = %#v, want a black or white QR module", center)
	}
}

func TestGetPreferredLanguageRecognizesNewLocales(t *testing.T) {
	tests := map[string]string{
		"mn-MN,mn;q=0.9":         "mn",
		"kk-KZ,ru;q=0.8":         "kk",
		"tg-TJ,ru;q=0.8":         "tg",
		"ky-KG,ru;q=0.8":         "ky",
		"tk-TM,ru;q=0.8":         "tk",
		"ur-PK,en;q=0.8":         "ur",
		"ps-AF,fa;q=0.8":         "ps",
		"fa-AF,en;q=0.8":         "fa",
		"fa-IR,en;q=0.8":         "fa",
		"hi-IN,en;q=0.8":         "hi",
		"zh-CN,en;q=0.8":         "zh",
		"ko-KP,en;q=0.8":         "ko",
		"ko-KR,en;q=0.8":         "ko",
		"en-CA,fr;q=0.8":         "en",
		"en-AU,en;q=0.8":         "en",
		"de-AT,en;q=0.8":         "de",
		"es-AR,en;q=0.8":         "es",
		"nl-BE,fr;q=0.8":         "nl",
		"pt-BR,en;q=0.8":         "pt",
		"bg-BG,en;q=0.8":         "bg",
		"ro-RO,en;q=0.8":         "ro",
		"sk-SK,en;q=0.8":         "sk",
		"sl-SI,en;q=0.8":         "sl",
		"uz-UZ,ru;q=0.8":         "uz",
		"et-EE,en;q=0.8":         "et",
		"mg-MG,fr;q=0.8":         "mg",
		"ny-MW,en;q=0.8":         "ny",
		"ha-NE,fr;q=0.8":         "ha",
		"af-ZA,en;q=0.8":         "af",
		"kk-KZ;q=0,ru;q=1":       "ru",
		"kk-KZ;q=0.2,ru;q=0.9":   "ru",
		"ru;q=0.4,kk-KZ;q=0.8":   "kk",
		"kk-KZ;q=0.8,ru;q=0.8":   "kk",
		"kk-KZ;q=0,ru;q=0":       "en",
		"kk-KZ;q=bogus,ru;q=0.7": "ru",
	}

	for header, want := range tests {
		t.Run(header, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, "http://example.test/", nil)
			request.Header.Set("Accept-Language", header)
			if got := getPreferredLanguage(request); got != want {
				t.Fatalf("getPreferredLanguage(%q) = %q, want %q", header, got, want)
			}
		})
	}
}

func TestTranslationsForLanguageLimitsPayload(t *testing.T) {
	oldTranslations := translations
	translations = map[string]map[string]string{
		"en": {"hello": "Hello"},
		"kk": {"hello": "Сәлем"},
		"ru": {"hello": "Привет"},
	}
	t.Cleanup(func() { translations = oldTranslations })

	got := translationsForLanguage("kk")
	if len(got) != 2 {
		t.Fatalf("translationsForLanguage(kk) returned %d dictionaries, want 2", len(got))
	}
	if got["en"]["hello"] != "Hello" || got["kk"]["hello"] != "Сәлем" {
		t.Fatalf("translationsForLanguage(kk) returned wrong dictionaries: %#v", got)
	}
	if _, ok := got["ru"]; ok {
		t.Fatal("translationsForLanguage(kk) unexpectedly included unrelated ru dictionary")
	}

	english := translationsForLanguage("en")
	if len(english) != 1 || english["en"]["hello"] != "Hello" {
		t.Fatalf("translationsForLanguage(en) = %#v, want English only", english)
	}
}

func TestTranslationsCoverAllSupportedLocales(t *testing.T) {
	entries, err := content.ReadDir("public_html/translations")
	if err != nil {
		t.Fatalf("read translations directory: %v", err)
	}
	dictionaries := make(map[string]map[string]string, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || path.Ext(entry.Name()) != ".json" {
			continue
		}
		data, err := content.ReadFile(path.Join("public_html/translations", entry.Name()))
		if err != nil {
			t.Fatalf("read translation %s: %v", entry.Name(), err)
		}
		dictionary := make(map[string]string)
		if err := json.Unmarshal(data, &dictionary); err != nil {
			t.Fatalf("parse translation %s: %v", entry.Name(), err)
		}
		lang := strings.TrimSuffix(entry.Name(), path.Ext(entry.Name()))
		dictionaries[lang] = dictionary
	}
	supported := []string{
		"en", "zh", "es", "hi", "ar", "fr", "ru", "pt", "de", "ja", "tr", "it",
		"ko", "pl", "uk", "mn", "kk", "tg", "ky", "tk", "ur", "ps", "uz",
		"no", "fi", "ka", "sv", "he", "nl", "el", "hu", "cs", "sk", "ro", "th", "vi",
		"id", "ms", "bg", "lt", "et", "lv", "sl", "da", "fa", "af", "mg", "ny", "ha",
	}

	english, ok := dictionaries["en"]
	if !ok || len(english) == 0 {
		t.Fatal("English translation dictionary is missing or empty")
	}

	for _, lang := range supported {
		dict, ok := dictionaries[lang]
		if !ok {
			t.Errorf("supported locale %q has no translation dictionary", lang)
			continue
		}
		for key := range english {
			value, exists := dict[key]
			if !exists {
				t.Errorf("locale %q is missing translation key %q", lang, key)
				continue
			}
			if strings.TrimSpace(value) == "" {
				t.Errorf("locale %q has an empty translation for %q", lang, key)
			}
		}
		if strings.TrimSpace(dict["legend_full"]) == "" {
			t.Errorf("locale %q is missing localized ALARA legend %q", lang, "legend_full")
		}
	}
}

func TestSafecastOriginalTelemetry(t *testing.T) {
	const log = `$BNXRDD,0300,2012-12-16T17:58:31Z,30,1,116,A,4618.9612,N,00658.4831,E,0,A,1.28,1*1D
$BNXSTS,0300,2012-12-16T17:58:31Z,4618.9612,N,00658.4831,E,5,v3.0.3,0,50,3987,,1,1,1*7F`
	markers, err := parseBGeigieLog(strings.NewReader(log))
	if err != nil {
		t.Fatal(err)
	}
	original := markers[0].Original
	if original == nil || original.Altitude == nil || *original.Altitude != 0 || original.Temperature == nil || *original.Temperature != 0 ||
		environment.Value(original.DeviceID) != "0300" || environment.Value(original.Counts) != 1 || environment.Value(original.Integration) != 5 ||
		environment.Value(original.HDOP) != 1.28 || environment.Value(original.Humidity) != 50 {
		t.Fatalf("unexpected original telemetry %+v", original)
	}
}

func TestRCTRKDeviceLabels(t *testing.T) {
	for _, test := range []struct {
		devices []string
		label   string
	}{
		{nil, "RadiaCode"},
		{[]string{"RC-101-000027"}, "RC-101"},
		{[]string{"RadiaCode 103g / serial-10002"}, "RC-103G"},
		{[]string{"RC_102_001234", "RC-102-001235"}, "RC-102"},
		{[]string{"RC-110-1000", "RC-103-1024"}, "RadiaCode"},
		{[]string{"RadiaCode Zero"}, "RC-ZERO"},
		{[]string{"serial-only-123456"}, "RadiaCode"},
	} {
		if got := rctrkDeviceLabel(test.devices); got != test.label {
			t.Errorf("rctrkDeviceLabel(%q) = %q, want %q", test.devices, got, test.label)
		}
	}
	markers, err := parseTextRCTRK("rctrk-example", []byte("Track: test\tRC-103G-000123\n1 2025-08-03 12:34:56 45 12 4 12 11\n"))
	if err != nil || len(markers) != 1 {
		t.Fatalf("read text RCTRK: %d markers, %v", len(markers), err)
	}
	marker := markers[0]
	if marker.DeviceName != "RC-103G" || environment.Value(marker.Original.DeviceID) != "RC-103G-000123" ||
		marker.Original.Public().DeviceID != nil {
		t.Fatalf("unexpected text RCTRK metadata: %+v", marker)
	}
}

// Compressed RadiaCode track imports.

func TestZRCTRKExamples(t *testing.T) {
	tests := []struct {
		name                                      string
		dose, count, altitude, accuracy, lat, lon float64
		date                                      time.Time
	}{
		{"radiacode-zrctrk-reshetikha-excerpt.zrctrk", .0196, 1.39, 107.5, 5, 56.2221065, 43.2916267, time.Date(2026, 8, 26, 14, 34, 24, 0, time.UTC)},
		{"radiacode-zrctrk-vld-excerpt.zrctrk", .0362, 2, 78.5, 13, 56.206557, 43.06923, time.Date(2026, 8, 30, 13, 48, 59, 0, time.UTC)},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			file, err := os.Open("rawdata/radiacode/" + test.name)
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			markers, err := parseZRCTRK(file)
			if err != nil {
				t.Fatal(err)
			}
			if len(markers) != 2 {
				t.Fatalf("got %d markers, want 2", len(markers))
			}
			m := markers[0]
			if m.Original == nil || m.Original.Altitude == nil || m.Original.HorizontalError == nil || m.Original.CountRate == nil {
				t.Fatalf("missing original observations: %+v", m)
			}
			if math.Abs(m.DoseRate-test.dose) > 1e-12 || !m.DoseRateValid ||
				m.CountRate != test.count || *m.Original.CountRate != test.count ||
				*m.Original.Altitude != test.altitude || *m.Original.HorizontalError != test.accuracy ||
				m.Lat != test.lat || m.Lon != test.lon || m.Date != test.date.Unix() ||
				m.DeviceName != "RadiaCode" || m.Original.Datum != "" {
				t.Fatalf("unexpected marker: %+v, original: %+v", m, m.Original)
			}
			if markers[1].Date <= m.Date {
				t.Fatal("timestamps are not increasing")
			}
		})
	}
}

func TestZRCTRKInvalidArchive(t *testing.T) {
	if _, err := parseZRCTRK(strings.NewReader("not a ZIP")); err == nil {
		t.Fatal("invalid archive accepted")
	}
}

func TestZRCTRKExplicitTimestampAndUnits(t *testing.T) {
	kml := `<kml><Document><Placemark><Point><coordinates>43,56,0</coordinates><altitudeMode>absolute</altitudeMode></Point><TimeStamp><when>2026-08-26T17:34:24+03:00</when></TimeStamp><description><![CDATA[0,12 µSv/h</br>0 cps</br>Accuracy: ±5 m]]></description></Placemark></Document></kml>`
	markers, err := parseZRCTRKPoints(strings.NewReader(kml))
	if err != nil || len(markers) != 1 {
		t.Fatalf("markers=%v, err=%v", markers, err)
	}
	m := markers[0]
	if m.DoseRate != .12 || m.CountRate != 0 || m.Date != time.Date(2026, 8, 26, 14, 34, 24, 0, time.UTC).Unix() || m.Original.Datum != "EGM96" {
		t.Fatalf("unexpected marker: %+v", m)
	}
}

func TestRadexMTrackFormats(t *testing.T) {
	tests := []struct {
		name   string
		source string
		format string
		dose   float64
		rate   float64
		parse  func(*strings.Reader) ([]database.Marker, error)
	}{
		{
			"Russian CSV", "\ufeffВремя;Широта;Долгота;мкЗв/ч;мкР/ч;имп/с;Комментарий\r\n" +
				"01.07.2025 15:14;55.75;37.62;0,134;13;4,5;Stop;with semicolon\r\n",
			"radexm-csv", 0.134, 4.5,
			func(reader *strings.Reader) ([]database.Marker, error) { return parseTrackCSV("radexm", reader) },
		},
		{
			"English CSV", "Time;Latitude;Longitude;µSv/h;µR/h;CPS;Comment\n01.07.2025 03:14 PM;55.75;37.62;0.134;13;4.5;\n",
			"radexm-csv", 0.134, 4.5,
			func(reader *strings.Reader) ([]database.Marker, error) { return parseTrackCSV("radexm", reader) },
		},
		{
			"GPX", radexMExportGPX,
			"radexm-gpx", 0.13, 0,
			func(reader *strings.Reader) ([]database.Marker, error) { return parseGPX("radexm", reader) },
		},
		{
			"GPX with creator", strings.Replace(radexMExportGPX, `version="1.1"`, `version="1.1" creator="RadexM"`, 1),
			"radexm-gpx", 0.13, 0,
			func(reader *strings.Reader) ([]database.Marker, error) { return parseGPX("radexm", reader) },
		},
		{
			"KML in KMZ", `<kml><Document><Placemark id="0"><styleUrl>#F0</styleUrl>
<Point><coordinates>37.62,55.75,0</coordinates></Point><description>2025-07-01 15:14:00
0.134 µSv/h
13 µR/h
4.5 CPS</description></Placemark></Document></kml>`,
			"radexm-kml", 0.134, 4.5,
			func(reader *strings.Reader) ([]database.Marker, error) { return parseKML("radexm", reader) },
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			markers, err := test.parse(strings.NewReader(test.source))
			if err != nil || len(markers) != 1 {
				t.Fatalf("read RADEX tracks: %d markers, %v", len(markers), err)
			}
			marker := markers[0]
			if marker.Lat != 55.75 || marker.Lon != 37.62 || marker.Date != 1751372040 ||
				marker.DeviceName != "RADEX" || marker.DoseRate != test.dose || marker.CountRate != test.rate ||
				marker.Original.Format != test.format || marker.Original.Altitude != nil {
				t.Fatalf("unexpected RADEX point: %+v, original %+v", marker, marker.Original)
			}
			if test.format == "radexm-gpx" &&
				(environment.Value(marker.Original.TimestampMillis) != 1751372040123 || marker.Original.CountRate != nil) {
				t.Fatalf("unexpected GPX telemetry: %+v", marker.Original)
			}
		})
	}
}

// The Android exporter omits creator and writes the timestamp before its dose field.
const radexMExportGPX = `<?xml version='1.0' encoding='UTF-8'?>
<gpx version="1.1" xmlns="http://www.topografix.com/GPX/1/1" xmlns:xsi="http://www.w3.org/2001/XMLSchema-instance" xsi:schemaLocation="http://www.topografix.com/GPX/1/1 http://www.topografix.com/GPX/1/1/gpx.xsd"><trk><name>2025-07-01T15:14:00.123+03:00</name><trkseg><trkpt lat="55.75" lon="37.62"><time>2025-07-01T15:14:00.123+03:00</time><ele>13</ele></trkpt></trkseg></trk></gpx>`

func TestGPXAutoDetectionPreservesOrdinaryElevation(t *testing.T) {
	tests := []struct {
		name string
		file string
	}{
		{
			"creator with Radex-like points",
			strings.Replace(radexMExportGPX, `version="1.1"`, `version="1.1" creator="Track logger"`, 1),
		},
		{
			"anonymous standard element order",
			strings.Replace(radexMExportGPX, "<time>2025-07-01T15:14:00.123+03:00</time><ele>13</ele>",
				"<ele>13</ele><time>2025-07-01T15:14:00.123+03:00</time>", 1),
		},
		{
			"anonymous timestamp without milliseconds",
			strings.ReplaceAll(radexMExportGPX, "00.123+03:00", "00+03:00"),
		},
		{
			"anonymous arbitrary track name",
			strings.Replace(radexMExportGPX, "<name>2025-07-01T15:14:00.123+03:00</name>", "<name>Hiking</name>", 1),
		},
		{
			"anonymous mixed point structure",
			strings.Replace(radexMExportGPX, "</trkseg>", `<trkpt lat="55.76" lon="37.63"><ele>200</ele>
<time>2025-07-01T15:14:01.123+03:00</time></trkpt></trkseg>`, 1),
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := parseGPX("anonymous", strings.NewReader(test.file)); err == nil {
				t.Fatal("GPS elevation was incorrectly imported as radiation")
			}
		})
	}
	ordinary := strings.Replace(radexMExportGPX, "</trkpt>", "<extensions><doserate>0.25</doserate></extensions></trkpt>", 1)
	points, err := parseGPX("ordinary", strings.NewReader(ordinary))
	if err != nil || len(points) != 1 || points[0].DeviceName != "" || points[0].DoseRate != 0.25 ||
		environment.Value(points[0].Original.Altitude) != 13 {
		t.Fatalf("ordinary GPX: %+v, %v", points, err)
	}
}

func TestCzechRadSafecastLog(t *testing.T) {
	logfile := "# format=2.0.0CzechRad\n$CZRA1,0292,2025-07-01T12:14:23Z,59,9,59,A,4858.4233,N,01428.3254,E,447.43,A,3,1020*1c\n"
	markers, err := parseBGeigieLog(strings.NewReader(logfile))
	if err != nil || len(markers) != 1 || !isBGeigieSample(logfile) {
		t.Fatalf("read CzechRad LOG: %d markers, %v", len(markers), err)
	}
	point := markers[0]
	if point.DeviceName != "CzechRad" || point.DoseRate != 108.0/328.5 || point.CountRate != 1.8 ||
		point.Original.Format != "CZRA1" || environment.Value(point.Original.DeviceID) != "0292" ||
		environment.Value(point.Original.HDOP) != 10.2 || environment.Value(point.Original.Altitude) != 447.43 {
		t.Fatalf("unexpected CzechRad point: %+v, original %+v", point, point.Original)
	}
}

func TestMetadataRecoveryAndExport(t *testing.T) {
	for _, driver := range []string{"sqlite", "chai"} {
		t.Run(driver, func(t *testing.T) {
			config := database.Config{DBType: driver, DBPath: filepath.Join(t.TempDir(), "observations.db")}
			store, err := database.NewDatabase(config)
			if err != nil {
				t.Fatal(err)
			}
			defer store.DB.Close()
			for attempt := 0; attempt < 2; attempt++ {
				if err := store.InitSchema(config, t.Logf); err != nil {
					t.Fatal(err)
				}
			}
			ctx := context.Background()
			raw := database.Marker{Date: 1700000000, Lat: 45, Lon: 10, TrackID: "archive-example", DoseRate: .1, CountRate: 3}
			raw.Original = &environment.Original{
				Format:    "legacy",
				AtomCloud: &environment.AtomCloudTelemetry{Sensitivity: environment.Number("42")},
			}
			display := raw
			display.Zoom = 10
			if err := store.InsertMarkersBulk(ctx, nil, []database.Marker{raw, display}, driver, 100, nil, database.WorkloadUserUpload); err != nil {
				t.Fatal(err)
			}
			original := raw
			deviceCode, searchMode := 2, 0
			original.Original = &environment.Original{
				Format: "test", Altitude: environment.Number("0"), Datum: "EGM96",
				DeviceID: environment.Text("private-serial"), Speed: environment.Number("12.6"),
				AtomCloud: &environment.AtomCloudTelemetry{
					DeviceCode: &deviceCode, DeviceModel: "AtomSwift", SearchMode: &searchMode,
					Sensitivity: environment.Number("2250"), SearchErrorPercent: environment.Number("11.547"),
				},
			}
			for attempt, want := range []int{1, 0} {
				got, err := recoverOriginalMeasurements(ctx.Done(), store, raw.TrackID, "sample", []database.Marker{original}, nil)
				if err != nil || got != want {
					t.Fatalf("recovery %d returned %d, %v", attempt, got, err)
				}
			}
			summary, err := store.GetTrackSummary(ctx, raw.TrackID, driver)
			if err != nil || summary.MarkerCount != 1 {
				t.Fatalf("unexpected summary %+v, %v", summary, err)
			}
			stream, failures := store.StreamMarkersByTrackRange(ctx, raw.TrackID, summary.FirstID, summary.LastID, 100, driver)
			for row := range stream {
				telemetry := row.Environmental.Original
				if !row.AltitudeValid || row.Altitude != 0 {
					t.Fatalf("recovered altitude missing from legacy fields: %+v", row)
				}
				if telemetry.Altitude == nil || *telemetry.Altitude != 0 || telemetry.DeviceID != nil || telemetry.Provenance["altitude"] != "sample" {
					t.Fatalf("unexpected exported telemetry %+v", telemetry)
				}
				instrument := telemetry.AtomCloud
				if environment.Value(telemetry.Speed) != 12.6 || instrument == nil ||
					environment.Value(instrument.DeviceCode) != 2 || instrument.DeviceModel != "AtomSwift" ||
					instrument.SearchMode == nil || *instrument.SearchMode != 0 ||
					environment.Value(instrument.Sensitivity) != 42 || environment.Value(instrument.SearchErrorPercent) != 11.547 ||
					telemetry.Provenance["atomCloud.searchMode"] != "sample" || telemetry.Provenance["atomCloud.sensitivity"] != "" {
					t.Fatalf("unexpected recovered AtomCloud instrument %+v, provenance %+v", instrument, telemetry.Provenance)
				}
			}
			if err := <-failures; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestEnvironmentNetworkDatabase(t *testing.T) {
	for name, dsn := range map[string]string{"pgx": os.Getenv("CHICHA_TEST_POSTGRES"), "clickhouse": os.Getenv("CHICHA_TEST_CLICKHOUSE")} {
		t.Run(name, func(t *testing.T) {
			if dsn == "" {
				t.Skip("set the test DSN for a disposable database")
			}
			config := database.Config{DBType: name, DBConn: dsn}
			store, err := database.NewDatabase(config)
			if err != nil {
				t.Fatal(err)
			}
			defer store.DB.Close()
			for attempt := 0; attempt < 2; attempt++ {
				if err := store.InitSchema(config, t.Logf); err != nil {
					t.Fatal(err)
				}
			}
			ctx := context.Background()
			raw := database.Marker{Date: 1700000000, Lat: 45, Lon: 10, TrackID: "environment-test-" + GenerateSerialNumber(), DoseRate: .1, CountRate: 3, Original: &environment.Original{Format: "test", Altitude: environment.Number("0"), Datum: "EGM96"}}
			if err := store.InsertMarkersBulk(ctx, nil, []database.Marker{raw}, name, 100, nil, database.WorkloadUserUpload); err != nil {
				t.Fatal(err)
			}
			markers, err := store.EnvironmentMarkers(ctx, raw.TrackID, 0, 10)
			if err != nil || len(markers) != 1 {
				t.Fatalf("load original measurement %v: %v", markers, err)
			}
			if altitude := markers[0].Original.Altitude; altitude == nil || *altitude != 0 {
				t.Fatalf("lost original altitude: %+v", markers[0].Original)
			}
			if err := store.SaveAircraftInputs(ctx, database.LocalTerrainKind, []database.EnvironmentRecord{
				{Key: database.EnvironmentMarkerKey(markers[0]), Payload: environment.Terrain{Relative: environment.Number("20")}},
			}, map[string]struct{}{raw.TrackID: {}}); err != nil {
				t.Fatal(err)
			}
			revision, err := store.AircraftTrackRevision(ctx, raw.TrackID)
			if err != nil || revision.Count != 1 || revision.Altitude == "" {
				t.Fatalf("aircraft revision: %+v %v", revision, err)
			}
			page, err := store.AircraftSamples(ctx, raw.TrackID, 0, revision.LastID, nil)
			if err != nil || len(page) != 1 || !page[0].Known || !page[0].Above {
				t.Fatalf("aircraft sample: %+v %v", page, err)
			}
			dirty, err := store.DirtyAircraftTracks(ctx, "", 100)
			if err != nil || !slices.Contains(dirty, raw.TrackID) {
				t.Fatalf("pending altitude revision: %v %v", dirty, err)
			}
			plane := true
			if err := store.SaveAircraftClassification(ctx, raw.TrackID, &plane, revision, revision.Altitude); err != nil {
				t.Fatal(err)
			}
			dirty, err = store.DirtyAircraftTracks(ctx, "", 100)
			if err != nil || slices.Contains(dirty, raw.TrackID) {
				t.Fatalf("persisted review left dirty revision: %v %v", dirty, err)
			}
			for _, status := range []string{"unknown", "airborne"} {
				err = store.SaveEnvironmentRecords(ctx, "flight", []database.EnvironmentRecord{{Key: database.EnvironmentMarkerKey(markers[0]), Payload: environment.Flight{Status: status}}})
				if err != nil {
					t.Fatal(err)
				}
			}
			airborne, err := store.EnvironmentAirborne(ctx, raw.TrackID, database.Bounds{MinLat: 44, MaxLat: 46, MinLon: 9, MaxLon: 11}, 0, 0, 100)
			if err != nil || len(airborne) != 1 {
				t.Fatalf("airborne lookup %v: %v", airborne, err)
			}
		})
	}
}

func TestAtomFastArchiveResumesAfterPageShift(t *testing.T) {
	config := database.Config{DBType: "sqlite", DBPath: filepath.Join(t.TempDir(), "import.db")}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}

	now := time.Now().UTC()
	catalog := []archiveTrack{
		{ID: "4", Updated: now},
		{ID: "3", Updated: now.Add(-time.Hour)},
		{ID: "2", Updated: now.Add(-2 * time.Hour)},
		{ID: "1", Updated: now.Add(-3 * time.Hour)},
	}
	stop := make(chan struct{})
	failPage, failAttach := true, true
	downloads := make(map[string]int)
	feed := archiveFeed{
		source: "AtomFast", db: store, overlap: true,
		fetch: func(_ context.Context, offset int) ([]archiveTrack, error) {
			if failPage && offset != 0 {
				return nil, errors.New("page temporarily unavailable")
			}
			return catalog[offset:min(offset+2, len(catalog))], nil
		},
		load: func(_ context.Context, track archiveTrack) ([]database.Marker, error) {
			downloads[track.ID]++
			return []database.Marker{{Date: track.Updated.Unix(), Lat: 45, Lon: 10, DoseRate: .1, CountRate: 3}}, nil
		},
		attach: func(_ context.Context, track archiveTrack, _ string) error {
			if failAttach && track.ID == "3" {
				return errors.New("track saved before author association failed")
			}
			return nil
		},
	}
	if err := feed.sync(stop); err == nil {
		t.Fatal("catalog interruption was lost")
	}
	records, err := store.EnvironmentRecords(t.Context(), "archive-import", []string{feed.source}, database.WorkloadArchive)
	if err != nil {
		t.Fatal(err)
	}
	var progress archiveFeedProgress
	if err := json.Unmarshal(records[feed.source], &progress); err != nil {
		t.Fatal(err)
	}
	if len(progress.Retry) != 1 || progress.Retry[0].Track.ID != "3" {
		t.Fatalf("retry was not saved: %+v", progress.Retry)
	}
	progress.Retry[0].After = time.Time{}
	if err := feed.saveProgress(t.Context(), progress); err != nil {
		t.Fatal(err)
	}
	failPage, failAttach = false, false
	catalog = append([]archiveTrack{{ID: "5", Updated: now.Add(time.Hour)}}, catalog...)
	if err := feed.sync(stop); err != nil {
		t.Fatal(err)
	}
	if err := feed.sync(stop); err != nil {
		t.Fatal(err)
	}
	if err := feed.sync(stop); err != nil {
		t.Fatal(err)
	}
	for _, track := range catalog {
		want := 1
		if track.ID == "3" {
			want = 2
		}
		if downloads[track.ID] != want {
			t.Fatalf("track %s downloaded %d times, want %d", track.ID, downloads[track.ID], want)
		}
		count, err := store.GetTrackSummary(t.Context(), "atomfast-"+track.ID, store.Driver)
		if err != nil || count.MarkerCount != 1 {
			t.Fatalf("track %s markers: %+v, %v", track.ID, count, err)
		}
	}
}

func TestSafecastLegacyInstrumentLabels(t *testing.T) {
	config := database.Config{DBType: "sqlite", DBPath: filepath.Join(t.TempDir(), "instruments.db")}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}
	boundary := t.Context()
	for _, instrument := range []struct {
		track, source, format, previous, label string
	}{
		{"legacy-safecast", "", "BMRDD", "Safecast", "bGeigie"},
		{"legacy-czech", "74649", "CZRDD", "bGeigie", "CzechRad"},
	} {
		raw := database.Marker{
			TrackID: instrument.track, Date: 1400000000, Lat: 45, Lon: 10, DoseRate: .1, CountRate: 3,
			DeviceName: instrument.previous, Original: &environment.Original{Format: instrument.format},
		}
		display := raw
		display.Zoom = 10
		if err := store.InsertMarkersBulk(boundary, nil, []database.Marker{raw, display}, store.Driver, 100, nil, database.WorkloadArchive); err != nil {
			t.Fatal(err)
		}
		if instrument.source != "" {
			if err := store.EnsureImportHistory(boundary, "safecast", instrument.source, instrument.track, "imported", "", store.Driver); err != nil {
				t.Fatal(err)
			}
		}
	}
	candidates, err := store.SafecastDeviceCandidates(boundary, "", 10)
	if err != nil || len(candidates) != 2 {
		t.Fatalf("Safecast candidates: %+v, %v", candidates, err)
	}
	for index, candidate := range candidates {
		want := []string{"CzechRad", "bGeigie"}[index]
		if err := recoverSafecastDevice(make(chan struct{}), boundary, store, nil, candidate); err != nil {
			t.Fatal(err)
		}
		for _, zoom := range []int{0, 10} {
			markers, err := store.GetMarkersByTrackIDZoomAndBounds(boundary, candidate.TrackID, zoom, 44, 9, 46, 11, store.Driver)
			if err != nil || len(markers) != 1 || markers[0].DeviceName != want {
				t.Fatalf("track %s zoom %d: %+v, want %s, error %v", candidate.TrackID, zoom, markers, want, err)
			}
		}
	}
}

func TestAircraftWebSocketMapAndPlayback(t *testing.T) {
	config := database.Config{DBType: "sqlite", DBPath: filepath.Join(t.TempDir(), "map-aircraft.db")}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}
	markers := []database.Marker{
		{TrackID: "slow-aircraft", Date: 1700000000, Lat: 45, Lon: 10, Zoom: 15, Speed: 3, DoseRate: .1},
		{TrackID: "fast-aircraft", Date: 1700000001, Lat: 45, Lon: 11, Zoom: 15, Speed: 90, DoseRate: .1},
		{TrackID: "walking", Date: 1700000002, Lat: 45, Lon: 12, Zoom: 15, Speed: 3, DoseRate: .1},
	}
	if err := store.InsertMarkersBulk(t.Context(), nil, markers, store.Driver, 100, nil, database.WorkloadUserUpload); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveEnvironmentRecords(t.Context(), "plane-agl", []database.EnvironmentRecord{{Key: "slow-aircraft", Payload: true}}); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(websocketEnvironmentHandler(store, nil))
	defer server.Close()
	for _, playback := range []bool{false, true} {
		endpoint := "ws" + strings.TrimPrefix(server.URL, "http") +
			"?speeds=plane&zoom=15&minLat=44&maxLat=46&minLon=9&maxLon=13"
		if playback {
			endpoint += "&playback=1&dateFrom=1700000000&dateTo=1700000000"
		}
		connection, err := websocket.Dial(endpoint, "", server.URL)
		if err != nil {
			t.Fatal(err)
		}
		if err := connection.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
			t.Fatal(err)
		}
		tracks := make(map[string]bool)
		var message environmentMessage
		for {
			message = environmentMessage{}
			if err := websocket.JSON.Receive(connection, &message); err != nil {
				t.Fatal(err)
			}
			if message.Event == "error" {
				t.Fatal(message.Error)
			}
			if message.Event == "done" {
				break
			}
			if message.Marker != nil {
				tracks[message.Marker.TrackID] = true
			}
		}
		if err := connection.Close(); err != nil {
			t.Fatal(err)
		}
		if !tracks["slow-aircraft"] || tracks["fast-aircraft"] == playback || tracks["walking"] {
			t.Fatalf("playback=%t: unexpected markers %v", playback, tracks)
		}
	}
}

func TestMarkerAltitudeWebSocketFindsExactRawMeasurement(t *testing.T) {
	config := database.Config{DBType: "sqlite", DBPath: filepath.Join(t.TempDir(), "marker-altitude.db")}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}

	selected := database.Marker{TrackID: "flight", Date: 1700000000, Lat: 45, Lon: 10, Speed: 90, DoseRate: .4, CountRate: 42}
	neighbour := selected
	neighbour.DoseRate = .5
	neighbour.Original = &environment.Original{Altitude: environment.Number("897"), Datum: "MSL"}
	duplicate := selected
	duplicate.TrackID = "another-flight"
	duplicate.Original = neighbour.Original
	aggregate := selected
	aggregate.Zoom = 15
	if err := store.InsertMarkersBulk(t.Context(), nil, []database.Marker{selected, neighbour, duplicate, aggregate}, store.Driver, 100, nil, database.WorkloadUserUpload); err != nil {
		t.Fatal(err)
	}
	raw, err := store.EnvironmentMarkers(t.Context(), "flight", 0, 10)
	if err != nil || len(raw) != 2 {
		t.Fatalf("load raw markers: %v, %v", raw, err)
	}
	key := database.EnvironmentMarkerKey(raw[0])
	recovered := environment.Original{Altitude: environment.Number("15"), Datum: "WGS84"}
	details := environment.Details{Environment: &environment.Result{Terrain: environment.Terrain{Relative: environment.Number("-4")}}}
	if err := store.SaveEnvironmentRecords(t.Context(), "recovered-original", []database.EnvironmentRecord{{Key: key, Payload: recovered}}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveEnvironmentRecords(t.Context(), "measurement", []database.EnvironmentRecord{{Key: key, Payload: details}}); err != nil {
		t.Fatal(err)
	}

	if err := store.SaveEnvironmentRecords(t.Context(), database.MarkerCardTerrainKind, []database.EnvironmentRecord{
		{Key: database.MarkerCardKey(selected), Payload: environment.AltitudeForMarker(environment.Details{
			Original: &recovered, Environment: details.Environment,
		}, environment.Number("15"))},
		{Key: database.MarkerCardKey(neighbour), Payload: environment.AltitudeForMarker(environment.Details{Original: neighbour.Original}, nil)},
	}); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(websocketEnvironmentHandler(store, nil))
	defer server.Close()
	endpoint := "ws" + strings.TrimPrefix(server.URL, "http") +
		"?marker_altitude=1&trackID=flight&date=1700000000&lat=45&lon=10&speed=90&countRate=42&doseRate="
	for _, test := range []struct {
		name, doseRate string
		seaLevel       *float64
		aboveGround    *float64
		ellipsoid      *float64
		event          string
	}{
		{"zoom winner", "0.4", environment.Number("0"), environment.Number("-4"), environment.Number("15"), "altitude"},
		{"same place and time", "0.5", environment.Number("897"), nil, nil, "altitude"},
		{"no exact match", "0.3", nil, nil, nil, "altitude"},
		{"invalid selector", "NaN", nil, nil, nil, "error"},
	} {
		t.Run(test.name, func(t *testing.T) {
			connection, err := websocket.Dial(endpoint+test.doseRate, "", server.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer connection.Close()
			if err := connection.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
				t.Fatal(err)
			}
			var message environmentMessage
			if err := websocket.JSON.Receive(connection, &message); err != nil {
				t.Fatal(err)
			}
			if message.Event != test.event {
				t.Fatalf("unexpected reply %+v", message)
			}
			if test.event == "altitude" {
				want := environment.MarkerAltitude{SeaLevel: test.seaLevel, AboveGround: test.aboveGround,
					Ellipsoid: test.ellipsoid, GroundEstimated: test.aboveGround != nil}
				if message.Altitude == nil || !reflect.DeepEqual(*message.Altitude, want) {
					t.Fatalf("altitude = %+v, want %+v", message.Altitude, want)
				}
			}
		})
	}
}

func TestAtomFastRepairsPreviouslyImportedShortTrack(t *testing.T) {
	config := database.Config{DBType: "sqlite", DBPath: filepath.Join(t.TempDir(), "repair.db")}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}
	boundary := t.Context()
	oldPoint := database.Marker{TrackID: "existing-archive-track", Date: 1700000000, Lat: 45, Lon: 10, DoseRate: .4, Speed: 19, DeviceName: "before {"}
	if err := store.InsertMarkersBulk(boundary, nil, []database.Marker{oldPoint}, store.Driver, 100, nil, database.WorkloadArchive); err != nil {
		t.Fatal(err)
	}
	if err := store.EnsureImportHistory(boundary, "atomfast", "1", oldPoint.TrackID, "imported", "", store.Driver); err != nil {
		t.Fatal(err)
	}
	sourcePoint := oldPoint
	sourcePoint.DeviceName = "Unknown"
	newPoint := sourcePoint
	newPoint.Date++
	catalog := []archiveTrack{{ID: "1", Updated: time.Now(), ExpectedPoints: 3}}
	downloads := 0
	feed := archiveFeed{db: store, source: "AtomFast", overlap: true,
		fetch: func(context.Context, int) ([]archiveTrack, error) { return catalog, nil },
		load: func(context.Context, archiveTrack) ([]database.Marker, error) {
			downloads++
			return []database.Marker{sourcePoint, newPoint}, nil // One catalog entry was invalid.
		},
		attach: func(context.Context, archiveTrack, string) error { return nil },
	}
	stop := make(chan struct{})
	for range 2 {
		if err := feed.sync(stop); err != nil {
			t.Fatal(err)
		}
	}
	count, err := store.EnvironmentTrackMarkerCount(boundary, oldPoint.TrackID)
	if err != nil || count != 2 || downloads != 1 {
		t.Fatalf("raw points = %d, downloads = %d, error = %v", count, downloads, err)
	}
	if err := reconcileExistingTrack(boundary, store, oldPoint.TrackID, "atomfast:1", []database.Marker{sourcePoint, newPoint}, false, nil); err != nil {
		t.Fatal(err)
	}
	var invalidLabels, zoomLabels int
	err = store.DB.QueryRowContext(boundary, `SELECT
		SUM(CASE WHEN COALESCE(device_name, '') <> 'Unknown' THEN 1 ELSE 0 END),
		SUM(CASE WHEN zoom > 0 THEN 1 ELSE 0 END)
		FROM markers WHERE trackID = ?`, oldPoint.TrackID).Scan(&invalidLabels, &zoomLabels)
	if err != nil || invalidLabels != 0 || zoomLabels == 0 {
		t.Fatalf("invalid labels = %d, zoom labels = %d, error = %v", invalidLabels, zoomLabels, err)
	}
	handler := api.NewHandler(store, store.Driver, nil, nil, t.Logf, "")
	defer handler.Cache.Close()
	mux := http.NewServeMux()
	handler.Register(mux)
	response := httptest.NewRecorder()
	mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/track/"+oldPoint.TrackID+".json", nil))
	var exported struct {
		DeviceName  string `json:"deviceName"`
		MarkerCount int    `json:"markerCount"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &exported); err != nil || response.Code != http.StatusOK ||
		exported.DeviceName != "Unknown" || exported.MarkerCount != 2 {
		t.Fatalf("incorrect track export: status %d, track %+v, error %v", response.Code, exported, err)
	}
}

func TestTrackPlaybackReleasesConnectionBeforeSendingPage(t *testing.T) {
	config := database.Config{DBType: "sqlite", DBPath: filepath.Join(t.TempDir(), "playback.db")}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}
	store.DB.SetMaxOpenConns(1)
	markers := make([]database.Marker, 270)
	for index := range markers {
		markers[index] = database.Marker{TrackID: "stream", Zoom: 12, Date: 1700000000, Lat: 45, Lon: 10, DoseRate: .1 + float64(index)/1000}
	}
	if err := store.InsertMarkersBulk(t.Context(), nil, markers, store.Driver, 100, nil, database.WorkloadArchive); err != nil {
		t.Fatal(err)
	}
	boundary, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	stream, failures := store.StreamMarkersByZoomBoundsSpeedOrderedByTrackDate(boundary, 12, 44, 9, 46, 11, 0, 0, nil, store.Driver)
	select {
	case first, ok := <-stream:
		if !ok || first.ID == 0 {
			t.Fatal("first playback point missing")
		}
	case <-boundary.Done():
		t.Fatal(boundary.Err())
	}
	if _, ok, err := store.MarkerTrackBounds(boundary, "stream", 12); err != nil || !ok {
		t.Fatalf("stalled playback retained the read connection: %v", err)
	}
	count := 1
	for range stream {
		count++
	}
	if err := <-failures; err != nil || count != len(markers) {
		t.Fatalf("playback points = %d, want %d, error = %v", count, len(markers), err)
	}
}

type stalledMarkerWriter struct {
	*httptest.ResponseRecorder
	flushes      int
	stalled      chan<- struct{}
	disconnected <-chan struct{}
}

func (writer *stalledMarkerWriter) FlushError() error {
	writer.flushes++
	if writer.flushes == 2 {
		close(writer.stalled)
		<-writer.disconnected
		return io.ErrClosedPipe
	}
	writer.ResponseRecorder.Flush()
	return nil
}

func TestSpatialMarkerStreamsUseOriginalRowsOnlyOnRequest(t *testing.T) {
	config := database.Config{DBType: "sqlite", DBPath: filepath.Join(t.TempDir(), "spatial-map.db")}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}
	previous := db
	db = store
	defer func() { db = previous }()
	original := database.Marker{TrackID: "walk", Date: 1700000000, Lat: 45, Lon: 10, Speed: 2, DoseRate: .4}
	adjacent := original
	adjacent.Date++
	adjacent.Lon += .0000001
	adjacent.DoseRate = .2
	aggregate := original
	aggregate.Zoom = 14
	if err := store.InsertMarkersBulk(t.Context(), nil, []database.Marker{original, adjacent, aggregate}, store.Driver, 100, nil, database.WorkloadArchive); err != nil {
		t.Fatal(err)
	}
	for name, handler := range map[string]http.HandlerFunc{
		"ordinary": func(w http.ResponseWriter, r *http.Request) { streamMarkersHandler(w, r, nil) },
		"filtered": filteredMarkersSSE(store, nil),
	} {
		t.Run(name, func(t *testing.T) {
			for _, resolution := range []string{"", "aggregate", "raw"} {
				recorder := httptest.NewRecorder()
				request := httptest.NewRequest(http.MethodGet,
					"/?spatial=1&zoom=14&minLat=44&maxLat=46&minLon=9&maxLon=11&realtime=0&speeds=ped&resolution="+resolution, nil)
				handler(recorder, request)
				body := recorder.Body.String()
				want := 1
				if resolution == "raw" {
					want = 2
				}
				if got := strings.Count(body, "\"trackID\":\"walk\""); got != want || !strings.Contains(body, "event: done\ndata: end") {
					t.Fatalf("resolution %q: expected %d measurements and end, got %q", resolution, want, body)
				}
				if (resolution == "raw") == strings.Contains(body, "\"aggregateKey\"") {
					t.Fatalf("resolution %q: unexpected aggregation in %q", resolution, body)
				}
			}
		})
	}
}

func TestConcurrentInitialTrackStreamsReleaseDatabaseConnections(t *testing.T) {
	config := database.Config{DBType: "sqlite", DBPath: filepath.Join(t.TempDir(), "initial-map.db")}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}
	store.DB.SetMaxOpenConns(1)
	oldDB := db
	db = store
	defer func() { db = oldDB }()
	raw := database.Marker{TrackID: "track", Date: 1700000000, Lat: 45, Lon: 10, DoseRate: .4}
	display := raw
	display.Zoom = 12
	if err := store.InsertMarkersBulk(t.Context(), nil, []database.Marker{raw, display}, store.Driver, 100, nil, database.WorkloadArchive); err != nil {
		t.Fatal(err)
	}
	boundary, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	const requests = 12
	responses := make(chan string, requests)
	for range requests {
		go func() {
			recorder := httptest.NewRecorder()
			request := httptest.NewRequest(http.MethodGet, "/stream_markers?trackID=track&initialTrack=1&zoom=10&minLat=44&maxLat=46&minLon=9&maxLon=11&realtime=0", nil)
			streamMarkersHandler(recorder, request.WithContext(boundary), nil)
			responses <- recorder.Body.String()
		}()
	}
	for range requests {
		body := <-responses
		bounds := strings.Index(body, "event: bounds")
		marker := strings.Index(body, `"trackID":"track"`)
		if bounds < 0 || marker <= bounds || !strings.Contains(body, "event: done\ndata: end") {
			t.Errorf("incomplete or unordered initial stream: %q", body)
		}
	}
	url := "/stream_markers?trackID=track&initialTrack=1&zoom=10&minLat=44&maxLat=46&minLon=9&maxLon=11&realtime=0&perf=1"
	uncompressed, compressed := httptest.NewRecorder(), httptest.NewRecorder()
	streamMarkersHandler(uncompressed, httptest.NewRequest(http.MethodGet, url, nil), nil)
	gzipRequest := httptest.NewRequest(http.MethodGet, url, nil)
	gzipRequest.Header.Set("Accept-Encoding", "gzip")
	streamMarkersHandler(compressed, gzipRequest, nil)
	reader, err := gzip.NewReader(compressed.Body)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	decoded, err := io.ReadAll(reader)
	if err != nil || !bytes.Equal(decoded, uncompressed.Body.Bytes()) {
		t.Fatalf("decoded database stream changed: %q, %v", decoded, err)
	}
	if timing := compressed.Result().Trailer.Get("Server-Timing"); !strings.Contains(timing, "sql_first_row") {
		t.Fatalf("missing SQL timing from the stream trailer: %q", timing)
	}

	stalled := make(chan struct{})
	networkClosed := make(chan struct{})
	released := make(chan struct{})
	defer func() {
		if networkClosed != nil {
			close(networkClosed)
			<-released
		}
	}()
	slow := &stalledMarkerWriter{ResponseRecorder: httptest.NewRecorder(), stalled: stalled, disconnected: networkClosed}
	request := httptest.NewRequest(http.MethodGet, "/stream_markers?trackID=track&zoom=10&minLat=44&maxLat=46&minLon=9&maxLon=11&realtime=0", nil)
	request.Header.Set("Accept-Encoding", "gzip")
	go func() { defer close(released); streamMarkersHandler(slow, request.WithContext(boundary), nil) }()
	select {
	case <-stalled:
	case <-boundary.Done():
		t.Fatal("first marker did not reach the simulated stalled socket")
	}
	if _, found, err := store.MarkerTrackBounds(boundary, "track", 12); err != nil || !found {
		t.Fatalf("slow socket retained the only database connection: %v", err)
	}
	// A failed flush must return from the handler instead of waiting for more rows.
	close(networkClosed)
	networkClosed = nil
	select {
	case <-released:
	case <-boundary.Done():
		t.Fatal("failed flush left the handler running")
	}
}

func TestSyncRecalculatesPreviouslyEnrichedAndLocalTracks(t *testing.T) {
	config := database.Config{DBType: "sqlite", DBPath: filepath.Join(t.TempDir(), "sync.db")}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}
	first := database.Marker{TrackID: "E2EUMGVPV7", Date: 1704150000, Lat: 49.1, Lon: 14.3, DoseRate: .12, CountRate: 1, Original: &environment.Original{Format: "BNRDD", Datum: "MSL", Fix: "A", Altitude: environment.Number("500")}}
	second := first
	second.TrackID = "local"
	second.Original = nil
	if err := store.InsertMarkersBulk(t.Context(), nil, []database.Marker{first, second}, store.Driver, 100, nil, database.WorkloadArchive); err != nil {
		t.Fatal(err)
	}
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/terrain" {
			_, _ = w.Write([]byte(`{"status":"OK","results":[{"elevation":385,"dataset":"srtm30m"}]}`))
			return
		}
		_, _ = w.Write([]byte(`{"hourly":{"time":[1704150000,1704153600],"temperature_2m":[0,1],"snow_depth":[0.04,null]}}`))
	}))
	defer provider.Close()
	location := environment.Location{Lat: first.Lat, Lon: first.Lon}
	cell := environment.Cell(location)
	cacheKey := fmt.Sprintf("%d:%d:%d:%d:false", environment.Hour(first.Date), cell[0], cell[1], cell[2])
	oldCache := database.EnvironmentRecord{Key: cacheKey, Payload: struct {
		environment.Location
		Weather environment.Weather
	}{location, environment.Weather{AirTemperature: environment.Number("-5")}}}
	if err := store.SaveEnvironmentRecords(t.Context(), "weather-v1:"+provider.URL+"/weather", []database.EnvironmentRecord{oldCache}); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	refresh := make(chan enrichment.RefreshRequest)
	aircraft := make(chan enrichment.AircraftRequest)
	aircraftDone := enrichment.StartAircraft(stop, store, aircraft, false, t.Logf)
	worker := enrichment.Start(stop, store, enrichment.Config{ExplicitOnly: true, Refresh: refresh, Aircraft: aircraft, Providers: environment.Providers{Archive: provider.URL + "/weather", Elevation: provider.URL + "/terrain", Client: provider.Client()}})
	defer func() { close(stop); <-worker; <-aircraftDone }()
	runner := tracksync.Runner{DB: store, Refresh: refresh}
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	_ = listener.Close()
	control := tracksync.Control{Address: address, Path: filepath.Join(t.TempDir(), "control.json")}
	controlStop := make(chan struct{})
	controlDone, err := control.Serve(controlStop, runner)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { close(controlStop); <-controlDone }()
	if err := control.Call(stop, "restart", io.Discard); err != nil {
		t.Fatal(err)
	}
	progress, err := runner.Progress(t.Context())
	if err != nil || !progress.Finished || progress.Completed != 2 {
		t.Fatalf("progress=%+v err=%v", progress, err)
	}
	for _, track := range []string{first.TrackID, second.TrackID} {
		markers, err := store.EnvironmentMarkers(t.Context(), track, 0, 10)
		if err != nil || len(markers) != 1 {
			t.Fatalf("%s: %v %v", track, markers, err)
		}
		if err := store.HydrateEnvironment(t.Context(), markers); err != nil {
			t.Fatal(err)
		}
		conditions := environment.AltitudeForMarker(*markers[0].Environmental, nil)
		if environment.Value(conditions.SnowDepthMM) != 40 || conditions.AirTemperature == nil || *conditions.AirTemperature != 0 {
			t.Fatalf("%s: %+v", track, conditions)
		}
		if track == first.TrackID && (environment.Value(conditions.SeaLevel) != 500 || environment.Value(conditions.AboveGround) != 115) {
			t.Fatalf("altitude: %+v", conditions)
		}
	}
	plane, err := store.EnvironmentRecords(t.Context(), "plane-agl", []string{first.TrackID}, database.WorkloadEnvironment)
	if err != nil || string(plane[first.TrackID]) != "true" {
		t.Fatalf("plane: %v %v", plane, err)
	}
}

func TestSyncResumesAfterLastCommittedPage(t *testing.T) {
	config := database.Config{DBType: "sqlite", DBPath: filepath.Join(t.TempDir(), "sync.db")}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}
	point := database.Marker{TrackID: "flight", Date: 1704150000, Lat: 49.1, Lon: 14.3, DoseRate: .12}
	if err := store.InsertMarkersBulk(t.Context(), nil, []database.Marker{point}, store.Driver, 100, nil, database.WorkloadArchive); err != nil {
		t.Fatal(err)
	}
	refresh := make(chan enrichment.RefreshRequest)
	runner := tracksync.Runner{DB: store, Refresh: refresh}
	firstStop := make(chan struct{})
	firstDone := make(chan error, 1)
	go func() { firstDone <- runner.Run(firstStop, "restart", io.Discard) }()
	initial := <-refresh
	initial.Reply <- enrichment.RefreshResult{After: 42}
	interrupted := <-refresh
	close(firstStop)
	if err := <-firstDone; !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted run returned %v", err)
	}
	progress, err := runner.Progress(t.Context())
	if err != nil || initial.After != 0 || interrupted.After != 42 || progress.After != 42 || progress.Track != point.TrackID || !progress.RetryAt.IsZero() {
		t.Fatalf("initial=%d interrupted=%d checkpoint=%+v err=%v", initial.After, interrupted.After, progress, err)
	}
	secondDone := make(chan error, 1)
	go func() { secondDone <- runner.Run(t.Context().Done(), "continue", io.Discard) }()
	resumed := <-refresh
	resumed.Reply <- enrichment.RefreshResult{Complete: true, After: resumed.After}
	if err := <-secondDone; err != nil {
		t.Fatal(err)
	}
	progress, err = runner.Progress(t.Context())
	if err != nil || resumed.After != 42 || !progress.Finished || progress.Completed != 1 {
		t.Fatalf("resumed=%d checkpoint=%+v err=%v", resumed.After, progress, err)
	}
}

func TestParallelSyncStartsBothSources(t *testing.T) {
	config := database.Config{DBType: "sqlite", DBPath: filepath.Join(t.TempDir(), "sync.db")}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}
	boundary, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	point := database.Marker{TrackID: "linked-safecast", Date: 1704150000, Lat: 49, Lon: 14, DoseRate: .18}
	atom := point
	atom.TrackID = "atomfast-641"
	if err := store.InsertMarkersBulk(boundary, nil, []database.Marker{point, atom}, store.Driver, 100, nil, database.WorkloadArchive); err != nil {
		t.Fatal(err)
	}
	if err := store.EnsureImportHistory(boundary, "safecast", "1", point.TrackID, "imported", "", store.Driver); err != nil {
		t.Fatal(err)
	}
	refresh := make(chan enrichment.RefreshRequest)
	started := make(chan string, 2)
	release := make(chan struct{})
	runner := tracksync.Runner{
		DB: store, Refresh: refresh,
		Recover: func(stop <-chan struct{}, track string, _ io.Writer) error {
			started <- track
			select {
			case <-stop:
				return context.Canceled
			case <-release:
				return nil
			}
		},
		Archive:         func(<-chan struct{}, string, string, io.Writer) error { return nil },
		ArchiveProgress: func(context.Context) (tracksync.ArchiveProgress, error) { return tracksync.ArchiveProgress{}, nil },
	}
	done := make(chan error, 1)
	go func() {
		defer close(done)
		done <- runner.Run(boundary.Done(), "continue", io.Discard)
	}()
	defer func() {
		cancel()
		<-done
	}()
	var tracks []string
	for range 2 {
		select {
		case <-boundary.Done():
			t.Fatalf("the second source did not start while the first was waiting: %v", tracks)
		case track := <-started:
			tracks = append(tracks, track)
		}
	}
	slices.Sort(tracks)
	if !slices.Equal(tracks, []string{atom.TrackID, point.TrackID}) {
		t.Fatalf("unexpected source assignments: %v", tracks)
	}
	close(release)
	for range 2 {
		select {
		case <-boundary.Done():
			t.Fatal(boundary.Err())
		case request := <-refresh:
			request.Reply <- enrichment.RefreshResult{Complete: true}
		}
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
}

type radLabTestTransport func(*http.Request) (*http.Response, error)

func (transport radLabTestTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func TestRadLabSyncResumesAndArchivesUnlocatedSamples(t *testing.T) {
	config := database.Config{DBType: "sqlite", DBPath: filepath.Join(t.TempDir(), "radlab.sqlite")}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}
	boundary, cancel := context.WithCancel(t.Context())
	defer cancel()
	now := time.Date(2006, 2, 2, 12, 0, 0, 0, time.UTC)
	var requests []string
	interrupted := true
	client := &http.Client{Transport: radLabTestTransport(func(request *http.Request) (*http.Response, error) {
		query := request.URL.Query()
		if !query.Has("spacecraft") || query.Get("spacecraft") != "" {
			t.Fatalf("request limits spacecraft: %s", request.URL)
		}
		from := query.Get("timestamp>")
		requests = append(requests, from)
		header := "timestamp,spacecraft,instrument_id,instrument_family,module,celestial_body,trajectory,latitude,longitude,altitude,absorbed_dose_rate,dose_equivalent_rate,flux,b,l\n"
		if from == "2006-02-01T00:00:00" && interrupted {
			cancel()
			return nil, context.Canceled
		}
		if from == "2006-01-01T00:00:00" {
			header += "2006-01-01T00:00:00,ISS,DosTel1,DosTel,Columbus,Earth,LEO,1,2,420,12,16,24,1,2\n"
			header += "2006-01-01T00:00:01,Orion,EAD,EAD,NA,Moon,Moon flyby,NA,NA,NA,5,NA,8,NA,NA\n"
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(header))}, nil
	})}
	if err := syncRadLabArchive(boundary, store, client, "restart", "first-pass", io.Discard, now); !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted archive: %v", err)
	}
	progress, err := loadRadLabProgress(t.Context(), store, "manual")
	if err != nil || progress.Finished || progress.Next.Format(time.DateOnly) != "2006-02-01" {
		t.Fatalf("archive checkpoint %+v: %v", progress, err)
	}
	interrupted = false
	requests = nil
	if err := syncRadLabArchive(t.Context(), store, client, "continue", "first-pass", io.Discard, now); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(requests, []string{"2006-02-01T00:00:00"}) {
		t.Fatalf("resume requests: %v", requests)
	}
	if err := saveRadLabProgress(t.Context(), store, "manual", progress, io.Discard); err != nil {
		t.Fatal(err)
	}
	requests = nil
	if err := syncRadLabArchive(t.Context(), store, client, "continue", "second-pass", io.Discard, now); err != nil {
		t.Fatal(err)
	}
	if len(requests) == 0 || requests[0] != "2006-01-01T00:00:00" {
		t.Fatalf("the new pass resumed an old archive checkpoint: %v", requests)
	}
	dataset := radlabimport.Dataset{Instrument: "DosTel1", Module: "Columbus"}
	iss, err := store.EnvironmentMarkers(t.Context(), dataset.TrackID(radLabFirstMonth()), 0, 5)
	if err != nil || len(iss) != 1 || iss[0].Transport != database.OrbitTransport || iss[0].Altitude != 420000 {
		t.Fatalf("replayed ISS markers %+v: %v", iss, err)
	}
	catalog, err := radlabimport.Catalog(t.Context(), store)
	if err != nil || len(catalog) != 2 || catalog[1].Spacecraft != "Orion" || catalog[1].Coordinates {
		t.Fatalf("archive catalog %+v: %v", catalog, err)
	}
	mux := http.NewServeMux()
	radlabimport.RegisterWeb(mux, store, content, embeddedWebAssets.Base(), getPreferredLanguage)
	for endpoint, want := range map[string]string{
		"/space": "NASA RadLab",
		"/space.csv?from=2006-01-01&to=2006-01-01&series=" + catalog[1].ID: ",Orion,EAD,EAD,NA,Moon,Moon flyby,NA,NA,NA,5,NA,8",
	} {
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, endpoint, nil))
		if response.Code != http.StatusOK || !strings.Contains(response.Body.String(), want) {
			t.Fatalf("GET %s: %d %s", endpoint, response.Code, response.Body)
		}
	}
}

// RadLab storage retries.

func TestRadLabStorageRetry(t *testing.T) {
	for _, scenario := range []struct {
		name, code string
		attempts   int
		cancel     bool
		recovers   bool
	}{
		{name: "sustained serialization", code: "40001", attempts: 11, recovers: true},
		{name: "other SQL error", code: "23505", attempts: 1},
		{name: "cancel during backoff", code: "40001", attempts: 1, cancel: true},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				stop := make(chan struct{})
				failure := fmt.Errorf("bulk exec: %w", &pgconn.PgError{Code: scenario.code})
				want := error(failure)
				if scenario.recovers {
					want = nil
				}
				if scenario.cancel {
					time.AfterFunc(100*time.Millisecond, func() { close(stop) })
					want = context.Canceled
				}
				started := time.Now()
				var attempts int
				err := retryRadLabStorage(stop, "2007-11", io.Discard, func() error {
					attempts++
					if scenario.recovers && attempts == scenario.attempts {
						return nil
					}
					return failure
				})
				if !errors.Is(err, want) || attempts != scenario.attempts {
					t.Fatalf("got %d attempts, %v; want %d attempts, %v", attempts, err, scenario.attempts, want)
				}
				if scenario.cancel && time.Since(started) != 100*time.Millisecond {
					t.Fatalf("backoff did not stop on cancellation: %v", time.Since(started))
				}
				if scenario.recovers && time.Since(started) != 121750*time.Millisecond {
					t.Fatalf("backoff did not cap at 30 seconds: %v", time.Since(started))
				}
			})
		})
	}
}

type radLabRetryLog func([]byte) (int, error)

func (log radLabRetryLog) Write(message []byte) (int, error) { return log(message) }

func TestRadLabRetriesPostgresLayerWrite(t *testing.T) {
	dsn := os.Getenv("CHICHA_TEST_POSTGRES")
	if dsn == "" {
		t.Skip("set CHICHA_TEST_POSTGRES to a disposable PostgreSQL instance")
	}
	boundary := t.Context()
	connection, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	schema := "radlab_test_" + strings.ToLower(rand.Text())
	if _, err := connection.ExecContext(boundary, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if _, err := connection.Exec("DROP SCHEMA " + schema + " CASCADE"); err != nil {
			t.Error(err)
		}
	}()
	pgConfig, err := pgx.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	pgConfig.RuntimeParams["search_path"] = schema
	registered := stdlib.RegisterConnConfig(pgConfig)
	defer stdlib.UnregisterConnConfig(registered)
	config := database.Config{DBType: "pgx", DBConn: registered}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}

	// Fail the first zoom-layer insert after the raw insert. Sequence increments
	// survive rollback so the next transaction can commit.
	for _, statement := range []string{
		`CREATE SEQUENCE radlab_test_attempt`,
		`CREATE FUNCTION radlab_fail_first_layer() RETURNS trigger LANGUAGE plpgsql AS $$
		BEGIN
			IF nextval('radlab_test_attempt') = 1 THEN
				RAISE EXCEPTION 'injected layer write conflict' USING ERRCODE = '40001';
			END IF;
			RETURN NEW;
		END;
		$$`,
		`CREATE TRIGGER radlab_fail_first_layer BEFORE INSERT ON markers
		FOR EACH ROW WHEN (NEW.zoom > 0) EXECUTE FUNCTION radlab_fail_first_layer()`,
	} {
		if _, err := store.DB.ExecContext(boundary, statement); err != nil {
			t.Fatal(err)
		}
	}

	month := time.Date(2007, 11, 1, 0, 0, 0, 0, time.UTC)
	if err := saveRadLabProgress(boundary, store, "manual", radLabProgress{Next: month, SessionID: "test"}, io.Discard); err != nil {
		t.Fatal(err)
	}
	var requests, retries int
	client := &http.Client{Transport: radLabTestTransport(func(*http.Request) (*http.Response, error) {
		requests++
		csv := "timestamp,spacecraft,instrument_id,instrument_family,module,celestial_body,trajectory,latitude,longitude,altitude,absorbed_dose_rate,dose_equivalent_rate,flux,b,l\n" +
			"2007-11-01T00:00:00,ISS,DosTel1,DosTel,Columbus,Earth,LEO,1,2,420,12,16,24,1,2\n"
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(csv))}, nil
	})}
	out := radLabRetryLog(func(message []byte) (int, error) {
		if strings.Contains(string(message), "40001") {
			retries++
			progress, err := loadRadLabProgress(boundary, store, "manual")
			if err != nil || !progress.Next.Equal(month) || progress.Finished {
				t.Fatalf("checkpoint advanced during a failed write: %+v, %v", progress, err)
			}
			var rows int
			if err := store.DB.QueryRowContext(boundary, "SELECT COUNT(*) FROM markers").Scan(&rows); err != nil || rows != 0 {
				t.Fatalf("failed transaction published %d marker rows: %v", rows, err)
			}
		}
		return len(message), nil
	})
	if err := syncRadLabArchive(boundary, store, client, "continue", "test", out, month.Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	progress, err := loadRadLabProgress(boundary, store, "manual")
	if err != nil || !progress.Finished || !progress.Next.Equal(month.AddDate(0, 1, 0)) || requests != 1 || retries != 1 {
		t.Fatalf("checkpoint %+v, requests %d, retries %d, error %v", progress, requests, retries, err)
	}
	dataset := radlabimport.Dataset{Instrument: "DosTel1", Module: "Columbus"}
	var raw, layers int
	err = store.DB.QueryRowContext(boundary, `SELECT COUNT(*) FILTER (WHERE zoom=0),COUNT(*) FILTER (WHERE zoom>0)
		FROM markers WHERE trackID=$1`, dataset.TrackID(month)).Scan(&raw, &layers)
	if err != nil || raw != 1 || layers == 0 {
		t.Fatalf("raw %d, layers %d, error %v", raw, layers, err)
	}
}

func TestRecoveredAltitudeReachesSpatialStreamsBeforeDEM(t *testing.T) {
	for _, driver := range []string{"sqlite", "chai"} {
		t.Run(driver, func(t *testing.T) {
			config := database.Config{DBType: driver, DBPath: filepath.Join(t.TempDir(), "height.db")}
			store, err := database.NewDatabase(config)
			if err != nil {
				t.Fatal(err)
			}
			defer store.DB.Close()
			if err := store.InitSchema(config, t.Logf); err != nil {
				t.Fatal(err)
			}
			boundary := t.Context()
			plane := database.Marker{TrackID: "atomfast-42", Date: 1704150000, Lat: 49, Lon: 14, DoseRate: .18, Speed: 200}
			rocket := database.Marker{TrackID: "rocket", Date: plane.Date, Lat: 48, Lon: 12, DoseRate: .12, Speed: 250}
			ascent := rocket
			ascent.Date++
			ascent.Lon++
			if err := store.InsertMarkersBulk(boundary, nil, []database.Marker{plane, rocket, ascent}, store.Driver, 100, nil, database.WorkloadArchive); err != nil {
				t.Fatal(err)
			}
			plane.Original = &environment.Original{Format: "atomcloud-v2", Altitude: environment.Number("8450")}
			rocket.Original = &environment.Original{Format: "kml", Datum: "EGM96", Altitude: environment.Number("19200")}
			ascent.Original = &environment.Original{Format: "kml", Datum: "EGM96", Altitude: environment.Number("2200000")}
			if _, err := recoverOriginalMeasurements(boundary.Done(), store, plane.TrackID, "atomfast:42", []database.Marker{plane}, nil); err != nil {
				t.Fatal(err)
			}
			bounds := database.Bounds{MinLat: -90, MaxLat: 90, MinLon: -180, MaxLon: 180}
			read := func(track, filter string) []database.Marker {
				ranges, selection := markerSpeedSelection(filter)
				points, failures := store.StreamMarkerCards(boundary, track, 0, bounds, ranges, selection)
				var projected []database.Marker
				for point := range points {
					attachEllipsoidHeight(&point, func(environment.Location) *float64 { return environment.Number("20") })
					projected = append(projected, point)
				}
				if err := <-failures; err != nil {
					t.Fatal(err)
				}
				return projected
			}
			flying := read("", "flight")
			if len(flying) != 3 || environment.Value(flying[0].EllipsoidHeight) != 8450 || !flying[0].PopupAltitude.RecordedDatumUnknown {
				t.Fatalf("unexpected aircraft markers: %+v", flying)
			}
			if _, err := recoverOriginalMeasurements(boundary.Done(), store, rocket.TrackID, "rocket.kml", []database.Marker{rocket}, nil); err != nil {
				t.Fatal(err)
			}
			if err := projectSpaceTrack(boundary, store, rocket.TrackID); err != nil {
				t.Fatal(err)
			}
			if orbital := read("", "orbit"); len(orbital) != 0 {
				t.Fatalf("the boundary alone qualified a track: %+v", orbital)
			}
			if _, err := recoverOriginalMeasurements(boundary.Done(), store, rocket.TrackID, "rocket.kml", []database.Marker{ascent}, nil); err != nil {
				t.Fatal(err)
			}
			if err := projectSpaceTrack(boundary, store, rocket.TrackID); err != nil {
				t.Fatal(err)
			}
			orbital := read("", "orbit")
			if len(orbital) != 2 || orbital[0].Speed != 250 || orbital[0].Transport != database.OrbitTransport ||
				environment.Value(orbital[0].EllipsoidHeight) != 19220 || environment.Value(orbital[1].EllipsoidHeight) != 2200020 {
				t.Fatalf("orbital stream omitted the ascent: %+v", orbital)
			}
			points, failures := store.StreamMarkersByZoomBoundsSpeedOrderedByTrackDate(boundary, 0, -90, -180, 90, 180,
				0, 0, nil, store.Driver, database.AircraftOrbit)
			count := 0
			for point := range points {
				if point.Transport != database.OrbitTransport || !point.SpaceTrack {
					t.Fatalf("playback lost space classification: %+v", point)
				}
				count++
			}
			if err := <-failures; err != nil || count != 2 {
				t.Fatalf("orbital playback returned %d points: %v", count, err)
			}
			// A speed-only track must qualify without any altitude or orbital metadata.
			fast := database.Marker{Date: plane.Date, Lat: 50, Lon: 15, DoseRate: .4, Speed: database.MaxAircraftSpeed}
			faster := fast
			faster.Date += 30
			faster.Lon += .01
			faster.Original = &environment.Original{Speed: environment.Number("1050")}
			if _, _, err := processAndStoreMarkersWithContext(boundary, []database.Marker{fast, faster}, "fast-without-height", store, store.Driver); err != nil {
				t.Fatal(err)
			}
			orbital = read("fast-without-height", "orbit")
			if len(orbital) != 2 || orbital[1].Speed != 1050 || !orbital[1].SpaceTrack || orbital[1].EllipsoidHeight != nil {
				t.Fatalf("speed-only track lost its measurements: %+v", orbital)
			}
			if flying := read("fast-without-height", "flight"); len(flying) != 0 {
				t.Fatalf("speed-only space track also appeared in flight: %+v", flying)
			}
		})
	}
}

func TestRepeatedRawUploadRepairsExistingTrack(t *testing.T) {
	config := database.Config{DBType: "sqlite", DBPath: filepath.Join(t.TempDir(), "duplicate.db")}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}
	oldPoint := database.Marker{Date: 1700000000, Lat: 49.1, Lon: 14.3, DoseRate: .12}
	old := make([]database.Marker, 260)
	for index := range old {
		old[index] = oldPoint
		old[index].Lon += float64(index) / 1000
	}
	if _, _, err := processAndStoreMarkersWithContext(t.Context(), old, "original", store, store.Driver); err != nil {
		t.Fatal(err)
	}
	incoming := append(append([]database.Marker(nil), old...), oldPoint)
	incoming[len(old)].Date += int64(len(old)) * 5
	incoming[len(old)].Lon += float64(len(old)) / 1000
	for index := range incoming {
		incoming[index].Original = &environment.Original{Format: "BNRDD", Datum: "MSL", Fix: "A", Altitude: environment.Number("510")}
	}
	for range 2 {
		_, track, err := processAndStoreMarkersWithContext(t.Context(), append([]database.Marker(nil), incoming...), "repeat", store, store.Driver)
		if err != nil || track != "original" {
			t.Fatalf("upload returned %s: %v", track, err)
		}
	}
	markers, err := store.EnvironmentMarkers(t.Context(), "original", 0, len(incoming)+1)
	if err != nil || len(markers) != len(incoming) {
		t.Fatalf("raw points: %d want %d, error %v", len(markers), len(incoming), err)
	}
	if err := store.HydrateEnvironment(t.Context(), markers); err != nil {
		t.Fatal(err)
	}
	for _, marker := range markers {
		if !marker.AltitudeValid || marker.Altitude != 510 ||
			environment.Value(marker.Environmental.Original.Altitude) != 510 {
			t.Fatalf("existing sample %d did not gain altitude", marker.ID)
		}
	}
	_, queuedTrack, after, err := store.NextTrackRefresh(t.Context())
	if err != nil || queuedTrack != "original" || after != 0 {
		t.Fatalf("reimport must queue the existing track from its first point: %s %d %v", queuedTrack, after, err)
	}
}

func TestSafecastHelicopterExamplePreservesGPSAltitude(t *testing.T) {
	example, err := os.Open("rawdata/safecast/24080827_upload_heli_100m.LOG")
	if err != nil {
		t.Fatal(err)
	}
	defer example.Close()
	markers, err := parseBGeigieLog(example)
	if err != nil {
		t.Fatal(err)
	}
	if len(markers) != 1954 {
		t.Fatalf("helicopter log contains %d parsed measurements, want 1954", len(markers))
	}
	first := markers[0].Original
	if first == nil || first.Datum != "MSL" || first.Altitude == nil || *first.Altitude != 497.1 {
		t.Fatalf("missing original helicopter GPS altitude: %+v", first)
	}
}

// Safecast flight imports and consolidation.

func TestSafecastFlightKMLUsesUTC(t *testing.T) {
	for _, sample := range []struct {
		id, firstTime string
	}{
		{"38324", "2018-07-10T20:31:45Z"},
		{"64241", "2024-06-30T08:47:58Z"},
	} {
		t.Run(sample.id, func(t *testing.T) {
			file, err := os.Open("rawdata/safecast/safecast-airplane-switch-timezones-" + sample.id + ".kml")
			if err != nil {
				t.Fatal(err)
			}
			defer file.Close()
			points, err := parseKML(sample.id, file)
			if err != nil {
				t.Fatal(err)
			}
			if got := time.Unix(points[0].Date, 0).UTC().Format(time.RFC3339); got != sample.firstTime {
				t.Fatalf("first timestamp = %s, want %s", got, sample.firstTime)
			}
			if points[0].Original.Altitude != nil {
				t.Fatal("the KML fixture unexpectedly contains a measured altitude")
			}
		})
	}
}

func TestSafecastFlightLogUpdatesExistingTrack(t *testing.T) {
	for _, method := range []string{"upload", "archive", "sync", "utc-upload", "kml-after-log", "merge", "auto-merge"} {
		t.Run(method, func(t *testing.T) {
			boundary := t.Context()
			config := database.Config{DBType: "sqlite", DBPath: filepath.Join(t.TempDir(), "flight.db")}
			store, err := database.NewDatabase(config)
			if err != nil {
				t.Fatal(err)
			}
			defer store.DB.Close()
			if err := store.InitSchema(config, t.Logf); err != nil {
				t.Fatal(err)
			}

			const track = "public-flight"
			const pointCount = 24
			offset, expected := int64(-2*3600), pointCount
			if method == "utc-upload" {
				offset, expected = 0, pointCount+1
			}
			var log strings.Builder
			var saved []database.Marker
			for index := range pointCount + 1 {
				recorded := time.Date(2024, 7, 1, 12, 0, index*5, 0, time.UTC)
				fix := "A"
				if index == 1 {
					fix = "V"
				}
				fmt.Fprintf(&log, "$BNRDD,123,%s,60,5,120,A,4900.0,N,014%02d.0,E,8000,%s,7,100\n",
					recorded.Format(time.RFC3339), index, fix)
				if index == pointCount {
					break
				}
				saved = append(saved, database.Marker{
					TrackID: track, Date: recorded.Unix() + offset, Lat: 49, Lon: 14 + float64(index)/60,
					DoseRate: .18, CountRate: 1, Original: &environment.Original{Format: "kml", Source: "safecast-kml", Fix: "V"},
				})
			}
			if method != "kml-after-log" {
				if err := store.InsertMarkersBulk(boundary, nil, saved, store.Driver, 100, nil, database.WorkloadArchive); err != nil {
					t.Fatal(err)
				}
			}
			load := func() ([]database.Marker, error) {
				return parseBGeigieLog(strings.NewReader(log.String()))
			}
			recoverLog := func() error {
				switch method {
				case "upload", "utc-upload":
					_, target, err := processBGeigieZenFile(safecastimport.NewBytesFile([]byte(log.String()), "flight.log"), "new-flight", store, store.Driver)
					if err == nil && target != track {
						t.Fatalf("upload selected %s, want %s", target, track)
					}
					return err
				case "archive":
					feed := archiveFeed{
						db: store, source: "Safecast",
						load:   func(_ context.Context, _ archiveTrack) ([]database.Marker, error) { return load() },
						attach: func(_ context.Context, _ archiveTrack, _ string) error { return nil },
					}
					return feed.store(boundary, archiveTrack{ID: "38324"})
				default:
					return syncUpstream(boundary.Done(), store, track, nil, nil, nil)
				}
			}
			if method == "sync" || method == "kml-after-log" || method == "merge" || method == "auto-merge" {
				originals, err := load()
				if err != nil {
					t.Fatal(err)
				}
				for index := range originals {
					originals[index].TrackID = "stored-log"
				}
				if err := store.InsertMarkersBulk(boundary, nil, originals, store.Driver, 100, nil, database.WorkloadArchive); err != nil {
					t.Fatal(err)
				}
				if method == "kml-after-log" || method == "merge" || method == "auto-merge" {
					kept, removed := "stored-log", track
					if method != "kml-after-log" {
						kept, removed = track, "stored-log"
						var report strings.Builder
						if err := consolidateSafecastTracks(boundary, store, "64241", kept, removed, originals, false, &report); err != nil {
							t.Fatal(err)
						}
						count, err := store.EnvironmentTrackMarkerCount(boundary, kept)
						if err != nil || count != pointCount || !strings.Contains(report.String(), "24 совпадений") {
							t.Fatalf("preview changed KML or missed matches: %d %v %s", count, err, report.String())
						}
						if method == "merge" {
							if err := consolidateSafecastTracks(boundary, store, "64241", removed, kept, originals, true, &report); err != nil {
								t.Fatal(err)
							}
						} else {
							third, err := load()
							if err != nil {
								t.Fatal(err)
							}
							for index := range third {
								third[index].TrackID = "another-log"
							}
							if err := store.InsertMarkersBulk(boundary, nil, third, store.Driver, 100, nil, database.WorkloadArchive); err != nil {
								t.Fatal(err)
							}
							for range 2 {
								_, target, err := processBGeigieZenFile(safecastimport.NewBytesFile([]byte(log.String()), "flight.log"), "reuploaded-log", store, store.Driver)
								if err != nil || target != kept {
									t.Fatalf("LOG selected %s while both copies exist: %v", target, err)
								}
							}
							thirdReference, err := store.ResolveTrackReference(boundary, "another-log")
							if err != nil || thirdReference.StorageID != kept {
								t.Fatalf("third copy did not become an alias: %+v %v", thirdReference, err)
							}
							count, err := store.EnvironmentTrackMarkerCount(boundary, "another-log")
							if err != nil || count != 0 {
								t.Fatalf("third copy has %d active measurements: %v", count, err)
							}
						}
						reference, err := store.ResolveTrackReference(boundary, removed)
						if err != nil || reference.StorageID != kept || reference.PublicID != kept {
							t.Fatalf("retired link: %+v %v", reference, err)
						}
						rows, err := safecastStoredTrack(boundary, store, kept)
						if err != nil || len(rows) != pointCount+1 {
							t.Fatalf("unique LOG point was not moved: %d, %v", len(rows), err)
						}
						details, err := store.LoadEnvironmentDetails(boundary, rows, database.WorkloadEnvironment)
						if err != nil || environment.Value(details[0].Original.Altitude) != 8000 || environment.Value(details[len(rows)-1].Original.Altitude) != 8000 {
							t.Fatalf("LOG heights were not preserved: %v", err)
						}
					}
					for range 2 {
						_, target, err := processAndStoreMarkersWithContext(boundary, append([]database.Marker(nil), saved...), "new-kml", store, store.Driver)
						if err != nil || target != kept {
							t.Fatalf("KML selected %s: %v", target, err)
						}
					}
					for name, want := range map[string]int64{removed: 0, "new-kml": 0, kept: pointCount + 1} {
						got, err := store.EnvironmentTrackMarkerCount(boundary, name)
						if err != nil || got != want {
							t.Fatalf("track %s has %d measurements, want %d: %v", name, got, want, err)
						}
					}
					return
				}
			}
			for range 2 {
				if err := recoverLog(); err != nil {
					t.Fatal(err)
				}
			}
			actual, err := store.EnvironmentMarkers(boundary, track, 0, expected+1)
			if err != nil || len(actual) != expected || actual[0].Date != saved[0].Date {
				t.Fatalf("stored track changed: %d points, %v", len(actual), err)
			}
			details, err := store.LoadEnvironmentDetails(boundary, actual, database.WorkloadEnvironment)
			if err != nil {
				t.Fatal(err)
			}
			height := environment.CalculateTerrain(*details[0].Original, environment.Terrain{Datum: "EGM96", Ground: environment.Number("500")}, nil)
			if height.Relative == nil || *height.Relative != 7500 {
				t.Fatalf("AGL = %v, original = %+v", height.Relative, details[0].Original)
			}
			if details[1].Original.Altitude != nil {
				t.Fatal("invalid GPS fix supplied a height")
			}
			bounds, found, err := store.MarkerTrackBounds(boundary, track, 0)
			if err != nil || !found || environment.Value(bounds.MaxAltitudeM) != 8000 {
				t.Fatalf("recovered aircraft bounds: %+v, %v", bounds, err)
			}
		})
	}
}

func TestSafecastDuplicateProofUsesRadiationAcrossBothTracks(t *testing.T) {
	first := make([]database.Marker, 100)
	second := make([]database.Marker, len(first))
	for index := range first {
		point := database.Marker{Date: 1704150000 + int64(index)*5, Lat: 49, Lon: 14 + float64(index)/500, CountRate: 1}
		point.Original = &environment.Original{Format: "kml"}
		first[index] = point
		point.Original = &environment.Original{Format: "BNRDD", MinuteCounts: environment.Number("60")}
		point.Date += 7200
		second[index] = point
	}
	if _, identical := safecastDuplicatePairs(first, second, -7200); !identical {
		t.Fatal("identical CPM and coordinates across time-aligned tracks must match")
	}
	// Sparse discovery can still find the route, but the radiation readings
	// differ along most of it.
	for index := 15; index < len(second); index++ {
		second[index].Original.MinuteCounts = environment.Number("90")
	}
	if _, identical := safecastDuplicatePairs(first, second, -7200); identical {
		t.Fatal("a small matching subset is insufficient to delete another track")
	}
	if _, identical := safecastDuplicatePairs(first[:10], second[:15], -7200); identical {
		t.Fatal("coverage must be sufficient in both directions")
	}
}

func TestSyncRecalculatesLocalDEMAfterSourceRecovery(t *testing.T) {
	config := database.Config{DBType: "sqlite", DBPath: filepath.Join(t.TempDir(), "local-dem-sync.db")}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}
	point := database.Marker{TrackID: "safecast-42", Date: 1704150000, Lat: 49.1, Lon: 14.3, DoseRate: .12, CountRate: 1}
	if err := store.InsertMarkersBulk(t.Context(), nil, []database.Marker{point}, store.Driver, 100, nil, database.WorkloadArchive); err != nil {
		t.Fatal(err)
	}
	stored, err := store.EnvironmentMarkers(t.Context(), point.TrackID, 0, 10)
	if err != nil || len(stored) != 1 {
		t.Fatalf("raw measurements: %v %v", stored, err)
	}
	old := environment.Details{Environment: &environment.Result{Terrain: environment.Terrain{Ground: environment.Number("490"), Relative: environment.Number("10"), Dataset: "old-provider", Datum: "EGM96"}}}
	if err := store.SaveEnvironmentRecords(t.Context(), "measurement", []database.EnvironmentRecord{{Key: database.EnvironmentMarkerKey(stored[0]), Payload: old}}); err != nil {
		t.Fatal(err)
	}

	stop := make(chan struct{})
	requests := make(chan dem.Request)
	demDone := make(chan struct{})
	go func() {
		defer close(demDone)
		for {
			select {
			case <-stop:
				return
			case request := <-requests:
				elevations := make([]dem.Elevation, len(request.Points))
				for index := range elevations {
					elevations[index] = dem.Elevation{Metres: 385, Valid: true}
				}
				select {
				case <-stop:
					return
				case <-request.Session:
				case request.Reply <- dem.Result{Elevations: elevations}:
				}
			}
		}
	}()
	refresh := make(chan enrichment.RefreshRequest)
	aircraft := make(chan enrichment.AircraftRequest)
	aircraftDone := enrichment.StartAircraft(stop, store, aircraft, false, t.Logf)
	weatherServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		writer.Header().Set("Content-Type", "application/json")
		hour := environment.Hour(point.Date)
		_, err := fmt.Fprintf(writer, `{"hourly":{"time":[%d],"temperature_2m":[-2.5],"snow_depth":[0.04]}}`, hour)
		if err != nil {
			t.Error(err)
		}
	}))
	defer weatherServer.Close()
	worker := enrichment.Start(stop, store, enrichment.Config{
		ExplicitOnly: true, Refresh: refresh, Aircraft: aircraft, DEM: requests,
	})
	defer func() { close(stop); <-worker; <-aircraftDone; <-demDone }()
	runner := tracksync.Runner{DB: store, Refresh: refresh, Recover: func(session <-chan struct{}, track string, out io.Writer) error {
		original := point
		original.Original = &environment.Original{Format: "BNRDD", Datum: "MSL", Fix: "A", Altitude: environment.Number("500")}
		_, err := recoverOriginalMeasurements(session, store, track, "safecast:42", []database.Marker{original}, out)
		return err
	}}
	var syncLog strings.Builder
	// Interrupt after the terrain worker commits, before the runner receives
	// the result. Resume must keep the original before/after comparison.
	firstStop := make(chan struct{})
	firstRefresh := make(chan enrichment.RefreshRequest)
	firstRunner := runner
	firstRunner.Refresh = firstRefresh
	go func() {
		defer close(firstStop)
		select {
		case <-t.Context().Done():
		case request := <-firstRefresh:
			reply := make(chan enrichment.RefreshResult, 1)
			request.Reply = reply
			select {
			case <-t.Context().Done():
			case refresh <- request:
				select {
				case <-t.Context().Done():
				case <-reply:
				}
			}
		}
	}()
	if err := firstRunner.Run(firstStop, "restart", &syncLog); !errors.Is(err, context.Canceled) {
		t.Fatalf("interrupted run returned %v", err)
	}
	progress, err := runner.Progress(t.Context())
	if err != nil || progress.After != stored[0].ID || progress.Terrain.Ground.Corrected.Count != 1 || !progress.Recovered {
		t.Fatalf("missing terrain from durable checkpoint: %+v, %v", progress, err)
	}
	if err := runner.Run(stop, "continue", &syncLog); err != nil {
		t.Fatal(err)
	}
	for _, expected := range []string{
		"Исходные высоты: добавлено 1 (500.00 м)",
		"рельеф DEM: скорректировано 1 (было 490.00 м, стало 385.00 м)",
		"просвет над рельефом: скорректировано 1 (было 10.00 м, стало 115.00 м)",
	} {
		if !strings.Contains(syncLog.String(), expected) {
			t.Fatalf("missing %q in sync log:\n%s", expected, syncLog.String())
		}
	}
	if err := store.HydrateEnvironment(t.Context(), stored); err != nil {
		t.Fatal(err)
	}
	details := stored[0].Environmental
	if details == nil || details.Environment == nil || details.Environment.Dataset != "srtm90m" {
		t.Fatalf("old DEM was not replaced: %+v", details)
	}
	altitude := environment.AltitudeForMarker(*details, nil)
	if environment.Value(altitude.SeaLevel) != 500 || environment.Value(altitude.AboveGround) != 115 {
		t.Fatalf("recovered GPS and local terrain not combined: %+v", altitude)
	}
	weatherStop := make(chan struct{})
	weatherDone := enrichment.Start(weatherStop, store, enrichment.Config{
		Providers: environment.Providers{Archive: weatherServer.URL, Client: weatherServer.Client()},
	})
	defer func() { close(weatherStop); <-weatherDone }()
	deadline := time.Now().Add(8 * time.Second)
	for altitude.AirTemperature == nil && time.Now().Before(deadline) {
		time.Sleep(25 * time.Millisecond)
		if err := store.HydrateEnvironment(t.Context(), stored); err != nil {
			t.Fatal(err)
		}
		altitude = environment.AltitudeForMarker(*stored[0].Environmental, nil)
	}
	if altitude.AirTemperature == nil || *altitude.AirTemperature != -2.5 ||
		altitude.SnowDepthMM == nil || *altitude.SnowDepthMM != 40 ||
		altitude.AboveGround == nil || *altitude.AboveGround != 115 {
		t.Fatalf("weather and terrain did not reach the marker popup: %+v", altitude)
	}

	plane, err := store.EnvironmentRecords(t.Context(), "plane-agl", []string{point.TrackID}, database.WorkloadEnvironment)
	if err != nil || string(plane[point.TrackID]) != "true" {
		t.Fatalf("classification: %v %v", plane, err)
	}
}

func TestPreparedRegionReusesMarkersWithDifferentVisibleSummary(t *testing.T) {
	for _, driver := range []string{"sqlite", "chai"} {
		t.Run(driver, func(t *testing.T) { checkPreparedRegionDifferentVisibleSummary(t, driver) })
	}
}

func checkPreparedRegionDifferentVisibleSummary(t *testing.T, driver string) {
	t.Helper()
	config := database.Config{DBType: driver, DBPath: filepath.Join(t.TempDir(), "regions.db")}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}
	points := []database.Marker{
		{TrackID: "first", Date: 100, Lat: 45.125, Lon: 10.125, Speed: 2, DoseRate: .4},
		{TrackID: "second", Date: 200, Lat: 45.25, Lon: 10.25, Speed: 2, DoseRate: .8},
	}
	if err := store.InsertMarkersBulk(t.Context(), nil, points, store.Driver, 100, nil, database.WorkloadArchive); err != nil {
		t.Fatal(err)
	}
	packages := webdelivery.NewPreparedMarkerCache(t.TempDir(), 16<<20, t.Context().Done())
	cards := database.NewMarkerCardCache(t.Context().Done())
	secret := []byte("test-secret")
	type recordedRegion struct {
		summary                  markerStreamSummary
		payload, cursor, outcome string
		replayed                 bool
	}
	read := func(url string) recordedRegion {
		t.Helper()
		var result recordedRegion
		emit := func(event, payload, cursor string) error {
			switch event {
			case "meta":
				if err := json.Unmarshal([]byte(payload), &result.summary); err != nil {
					t.Fatal(err)
				}
			case "done":
				result.outcome = payload
			case "", "markers":
				result.payload += payload
				result.cursor = cursor
			}
			return nil
		}
		replay := func(block webdelivery.PreparedMarkerBlock, cursor string) error {
			result.replayed = true
			result.payload += string(block.Payload)
			result.cursor = cursor
			return nil
		}
		request := httptest.NewRequest(http.MethodGet, url, nil).WithContext(t.Context())
		if !writeVersionedMarkerRegion(store, request, nil, secret, packages, cards, emit, replay) {
			t.Fatal("region was not handled")
		}
		return result
	}
	base := "/?zoom=10&resolution=raw&speeds=ped&minLat=45&maxLat=45.4&minLon=10&maxLon=10.4"
	world := "&visibleMinLat=45&visibleMinLon=10&visibleMaxLat=46&visibleMaxLon=11"
	cropped := "&visibleMinLat=45&visibleMinLon=10&visibleMaxLat=45.2&visibleMaxLon=10.2"
	first := read(base + world)
	second := read(base + cropped)
	if first.replayed || !second.replayed || first.payload == "" || first.payload != second.payload ||
		first.outcome != "end" || second.outcome != "end" || first.summary.VisibleCount != 2 ||
		second.summary.VisibleCount != 1 || second.summary.VisibleMaxTs != 100 || first.cursor == second.cursor {
		t.Fatalf("first = %+v, second = %+v", first, second)
	}
	staleCursor := read(base + cropped + "&resume=" + first.cursor)
	if staleCursor.outcome != "reset" {
		t.Fatalf("cross-scope resume = %+v", staleCursor)
	}
	resumed := read(base + cropped + "&resume=" + second.cursor)
	if resumed.outcome != "end" || len(resumed.payload) != 0 || resumed.summary != second.summary {
		t.Fatalf("resume after the last block = %+v", resumed)
	}
	partialRead := read("/?zoom=10&resolution=raw&speeds=ped&minLat=45.1&maxLat=45.2&minLon=10.1&maxLon=10.2" + world)
	// The larger read above covers no complete 0.5-degree tile.
	if partialRead.summary.VisibleCount != 1 || strings.Contains(partialRead.payload, "second") {
		t.Fatalf("clipped read = %+v", partialRead)
	}
}

func TestMarkerCandidateBlocksReuseClippedAndOrderedRows(t *testing.T) {
	cache := webdelivery.NewPreparedMarkerCache(t.TempDir(), 16<<20, t.Context().Done())
	bounds := database.Bounds{MinLat: 45, MaxLat: 45.5, MinLon: 10, MaxLon: 10.5}
	var read database.RegionMarkerRead
	_, capture := useMarkerCandidateBlocks(t.Context(), cache, bounds, 0, 10, "ped", "revision", true, &read)
	if capture == nil {
		t.Fatal("full tile was not admitted")
	}
	read.ObservePage([]database.Marker{
		{ID: 5, Date: 52, Lat: 45.25, Lon: 10.125},
		{ID: 4, Date: 52, Lat: 45.125, Lon: 10.125},
		{ID: 6, Date: 54, Lat: 45.4, Lon: 10.4},
		{ID: 7, Date: 55, Lat: 45.5, Lon: 10.25},
	})
	read.Complete()
	for tile, markers := range <-capture {
		encoded, err := json.Marshal(markers)
		if err != nil {
			t.Fatal(err)
		}
		cache.StoreMetadata(tile.cacheKey("revision", 0, 10, "ped"), string(encoded))
	}
	bounds.MaxLat, bounds.MaxLon = 45.3, 10.3
	cached, _ := useMarkerCandidateBlocks(t.Context(), cache, bounds, 0, 10, "ped", "revision", false, &database.RegionMarkerRead{})
	if len(cached) != 2 || cached[0].ID != 4 || cached[1].ID != 5 {
		t.Fatalf("cached candidates = %+v", cached)
	}
	stale, _ := useMarkerCandidateBlocks(t.Context(), cache, bounds, 0, 10, "ped", "changed", false, &database.RegionMarkerRead{})
	if stale != nil {
		t.Fatal("obsolete revision reused")
	}
}

// Orbital overview and playback.

func TestOrbitalPlaybackStreamsZoomRowsOnDemand(t *testing.T) {
	config := database.Config{DBType: "sqlite", DBPath: filepath.Join(t.TempDir(), "orbit.db")}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}
	sample := database.Marker{TrackID: "orbit-playback", Date: 1700000000, Lat: 12, Lon: -33,
		Speed: 7658, Altitude: 420000, AltitudeValid: true, Transport: database.OrbitTransport, DoseRate: .4}
	points := []database.Marker{sample}
	for index := range 130 {
		point := sample
		point.Zoom = 3
		point.Date += int64(index + 1)
		points = append(points, point)
	}
	if err := store.InsertMarkersBulk(t.Context(), nil, points, store.Driver, 100, nil, database.WorkloadArchive); err != nil {
		t.Fatal(err)
	}
	server := httptest.NewServer(websocketEnvironmentHandler(store, nil))
	defer server.Close()
	endpoint := "ws" + strings.TrimPrefix(server.URL, "http") +
		"?zoom=3&minLat=11&maxLat=13&minLon=-34&maxLon=-32&speeds=orbit&spatial=1&playback=1&flow=1"
	connection, err := websocket.Dial(endpoint, "", server.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	if err := connection.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	counted := 0
	for {
		var event environmentMessage
		if err := websocket.JSON.Receive(connection, &event); err != nil {
			t.Fatal(err)
		}
		switch event.Event {
		case "marker":
			counted++
			if event.Marker == nil || event.Marker.Date != sample.Date+int64(counted) || event.Marker.EllipsoidHeight == nil {
				t.Fatalf("unexpected orbital point %d: %+v", counted, event.Marker)
			}
		case "more":
			if counted != 128 {
				t.Fatalf("flow signal after %d points", counted)
			}
			if err := websocket.JSON.Send(connection, "next"); err != nil {
				t.Fatal(err)
			}
		case "done":
			if counted != 130 {
				t.Fatalf("playback streamed %d points", counted)
			}
			return
		default:
			t.Fatalf("unexpected playback event: %+v", event)
		}
	}
}

func TestOrbitalOverviewCombinesNearbyTracks(t *testing.T) {
	sample := database.Marker{TrackID: "first", Lat: 12, Lon: -33, Altitude: 420000,
		AltitudeValid: true, Transport: database.OrbitTransport, DoseRate: .4}
	neighbor := sample
	neighbor.TrackID = "second"
	neighbor.Lat += .5
	neighbor.DoseRate = .2
	selectMarker := newMarkerCellSelection(3, true)
	if !selectMarker(&sample) || selectMarker(&neighbor) || sample.AggregateKey == "" {
		t.Fatalf("wider orbital view did not merge nearby measurements: %+v", sample)
	}
	selectMarker = newMarkerCellSelection(15, true)
	if !selectMarker(&sample) || !selectMarker(&neighbor) {
		t.Fatal("detailed orbital view merged distinct observations")
	}
}

func TestSyncOrbitalTrack(t *testing.T) {
	for _, driver := range []string{"sqlite", "chai"} {
		t.Run(driver, func(t *testing.T) { testSyncOrbitalTrack(t, driver) })
	}
}

func testSyncOrbitalTrack(t *testing.T, driver string) {
	config := database.Config{DBType: driver, DBPath: filepath.Join(t.TempDir(), "orbit.db")}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}
	const track = "ISS_DosTel1_Columbus_absorbed-proxy_20220402T000000Z_0119282fcf"
	const detector = "ISS / DosTel1 / Columbus"
	points := []database.Marker{
		{Date: 1648252800, Lat: -19.234603, Lon: -170.763177, Altitude: 420697.326},
		{Date: 1648252878, Lat: -15.3848, Lon: -167.662576, Altitude: 419633.382},
		{Date: 1648253090, Lat: -4.696519, Lon: -159.761958, Altitude: 417488.2},
		{Date: 1648253100, Lat: -4.187524, Lon: -159.400603, Altitude: 417417.983},
	}
	for index := range points {
		points[index].TrackID = track
		points[index].AltitudeValid = true
		points[index].Speed = 96.8 / 3.6
		points[index].DoseRate = 2.5
		points[index].Detector = detector + " ABSORBED PROXY Q=1"
		points[index].DeviceName = points[index].Detector
	}
	ctx := t.Context()
	if err := store.EnsureTrackPresence(ctx, track, store.Driver); err != nil {
		t.Fatal(err)
	}
	if err := store.InsertMarkersBulk(ctx, nil, append(slices.Clone(points), precomputeMarkersForAllZoomLevels(points)...), store.Driver, 1000, nil, database.WorkloadArchive); err != nil {
		t.Fatal(err)
	}
	before, err := loadRawMarkersForZoomRebuild(ctx, store, store.Driver, track)
	if err != nil || len(before) != len(points) {
		t.Fatalf("legacy track %d points: %v", len(before), err)
	}
	handler := api.NewHandler(store, store.Driver, nil, nil, t.Logf, "")
	defer handler.Cache.Close()
	mux := http.NewServeMux()
	handler.Register(mux)
	readTrack := func() string {
		response := httptest.NewRecorder()
		mux.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/track/"+track+".json", nil))
		if response.Code != http.StatusOK {
			t.Fatalf("track export %d: %s", response.Code, response.Body)
		}
		return response.Body.String()
	}
	if firstExport := readTrack(); !strings.Contains(firstExport, `"speedKMH": 96.8`) {
		t.Fatalf("unexpected legacy export: %s", firstExport)
	}
	runner := newSyncRunner(store, nil, nil, nil, nil)
	if err := runner.Run(ctx.Done(), "orbits", io.Discard); err != nil {
		t.Fatal(err)
	}
	after, err := loadRawMarkersForZoomRebuild(ctx, store, store.Driver, track)
	if err != nil || len(after) != len(points) {
		t.Fatalf("repaired track %d points: %v", len(after), err)
	}
	for index, marker := range after {
		if marker.ID != before[index].ID || marker.Speed < 7600 || marker.Speed > 7700 ||
			marker.Detector != detector || marker.DeviceName != detector ||
			marker.Original.Provenance["dose_kind"] != "absorbed-proxy" {
			t.Fatalf("incorrect repaired marker: %+v / %+v", marker, marker.Original)
		}
	}
	bounds := database.Bounds{MinLat: -90, MaxLat: 90, MinLon: -180, MaxLon: 180}
	for zoom := 0; zoom <= 20; zoom++ {
		ranges, selection := markerSpeedSelection("plane")
		stream, failures := store.StreamMarkerCards(ctx, track, zoom, bounds, ranges, selection)
		var count int
		for marker := range stream {
			count++
			attachEllipsoidHeight(&marker, nil)
			if marker.TrackType != "plane" || marker.EllipsoidHeight == nil || *marker.EllipsoidHeight < 400000 || marker.Speed < 7600 {
				t.Fatalf("incorrect projection at zoom %d: %+v", zoom, marker)
			}
		}
		if err := <-failures; err != nil || count == 0 {
			t.Fatalf("plane zoom %d: %d points, %v", zoom, count, err)
		}
	}
	if exported := readTrack(); !strings.Contains(exported, `"speedMethod": "coordinate-estimate"`) ||
		strings.Contains(exported, "ABSORBED PROXY Q=1") {
		t.Fatalf("unexpected repaired export: %s", exported)
	}
	ranges, selection := markerSpeedSelection("plane")
	playback, playbackErrors := store.StreamMarkersByZoomBoundsSpeedOrderedByTrackDate(ctx, 0, -90, -180, 90, 180, 0, 0, ranges, store.Driver, selection)
	count := 0
	for marker := range playback {
		if marker.TrackType != "plane" || marker.Speed < 7600 {
			t.Fatalf("unexpected playback: %+v", marker)
		}
		count++
	}
	if err := <-playbackErrors; count != len(points) || err != nil {
		t.Fatalf("playback points %d, error %v", count, err)
	}
	revision, err := store.OrbitRevision(ctx, track)
	if err != nil || revision == "" {
		t.Fatalf("missing orbit revision: %q, %v", revision, err)
	}
	if err := runner.Run(ctx.Done(), "orbits:"+track, io.Discard); err != nil {
		t.Fatal(err)
	}
	if current, err := store.OrbitRevision(ctx, track); err != nil || current != revision {
		t.Fatalf("repeated repair changed revision: %q, %v", current, err)
	}
	var sourcePoints []map[string]any
	for _, marker := range points {
		sourcePoints = append(sourcePoints, map[string]any{
			"timeUnix": marker.Date * 1000, "lat": marker.Lat, "lon": marker.Lon,
			"altitudeM": marker.Altitude, "doseRateMicroSvH": marker.DoseRate,
			"detectorType": detector, "speedMS": 7658.174729350798, "speedKMH": 27569.429025662874,
			"original": map[string]any{
				"format": "nasa-radlab-csv", "source": "NASA OSDR RadLab", "altitude": marker.Altitude,
				"provenance": map[string]string{
					"source_url":   "https://visualization.osdr.nasa.gov/radlab/api/?spacecraft=ISS",
					"speed_method": "Estimated inertial speed of a circular orbit at reported altitude; not measured velocity.",
				},
			},
		})
	}
	data, err := json.Marshal(map[string]any{
		"trackID": strings.Replace(track, "_absorbed-proxy", "", 1), "markers": sourcePoints,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, foundTrack, inserted, err := processTrackExportReader(ctx, bytes.NewReader(data), "incoming", store, store.Driver); err != nil || inserted || foundTrack != track {
		t.Fatalf("reimport %q, inserted %v, error %v", foundTrack, inserted, err)
	}
	reimported, err := loadRawMarkersForZoomRebuild(ctx, store, store.Driver, track)
	if err != nil || len(reimported) != len(before) {
		t.Fatalf("reimported %d points: %v", len(reimported), err)
	}
	for index, marker := range reimported {
		if marker.ID != before[index].ID || marker.Speed < 7600 || marker.Speed > 7700 ||
			marker.Original.OrbitalSpeedMethod != "coordinate-estimate" ||
			environment.Value(marker.Original.OrbitalSourceSpeed) != 7658.174729350798 {
			t.Fatalf("reimport lost attributed source speed: %+v / %+v", marker, marker.Original)
		}
	}
}

func TestGroundAndAircraftSpeedLimits(t *testing.T) {
	for _, test := range []struct {
		name                      string
		degrees, minimum, maximum float64
	}{
		{"ground", .001, 10, 12},
		{"aircraft", .024, 260, 275},
		{"rejected jump", .5, 0, 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			markers := calculateSpeedForMarkers([]database.Marker{
				{Date: 1648252800, Lat: 0, Lon: 10},
				{Date: 1648252810, Lat: 0, Lon: 10 + test.degrees},
			})
			for _, marker := range markers {
				if marker.Speed < test.minimum || marker.Speed > test.maximum {
					t.Fatalf("unexpected speed %f", marker.Speed)
				}
			}
		})
	}
}

// Cesium browser integration and fixtures.

func TestCesiumBrowser(t *testing.T) {
	testCesiumBrowser(t, "")
}

func TestCesiumSpaceBrowser(t *testing.T) {
	testCesiumBrowser(t, "space")
}

func testCesiumBrowser(t *testing.T, scenario string) {
	t.Helper()
	binaryPath := os.Getenv("CHICHA_BROWSER_BINARY")
	if binaryPath == "" {
		t.Skip("set CHICHA_BROWSER_BINARY to the server binary for Chromium integration")
	}
	workDir := t.TempDir()
	host := os.Getenv("PELORA_BENCH_HOST")
	if host == "" {
		host = "127.0.0.1"
	}
	listener, err := net.Listen("tcp4", host+":0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	_ = listener.Close()
	databasePath := filepath.Join(workDir, fmt.Sprintf("database-%d.sqlite", port))
	seedCesiumBrowserDatabase(t, databasePath)
	if os.Getenv("PELORA_BENCH_REPEATS") != "" {
		seedHighLatencyBrowserDatabase(t, databasePath)
	}
	writeCesiumBrowserDEM(t, filepath.Join(workDir, "dem", "srtm90"))

	server := exec.CommandContext(t.Context(), binaryPath, fmt.Sprintf("-port=%d", port),
		"-dem-path="+filepath.Join(workDir, "dem"), "-environment=false", "-safecast-realtime=false", "-auto-locate-default=false",
		"-osm-vector-light-style-url=", "-osm-vector-dark-style-url=")
	server.Dir = workDir
	logPath := filepath.Join(workDir, "server.log")
	serverLog, err := os.Create(logPath)
	if err != nil {
		t.Fatal(err)
	}
	defer serverLog.Close()
	server.Stdout, server.Stderr = serverLog, serverLog
	if err := server.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = server.Process.Kill()
		_ = server.Wait()
		if t.Failed() {
			output, _ := os.ReadFile(logPath)
			t.Log(string(output))
			if os.Getenv("PELORA_BENCH_REPEATS") != "" {
				usage, err := exec.CommandContext(t.Context(), "ps", "-o", "rss=,time=", "-p", fmt.Sprint(server.Process.Pid)).Output()
				if err != nil {
					t.Fatal(err)
				}
				t.Logf("Server RSS KiB and cumulative CPU time: %s", usage)
			}
		}
	}()

	address := fmt.Sprintf("http://%s:%d", host, port)
	client := &http.Client{Timeout: time.Second}
	ready := false
	for deadline := time.Now().Add(20 * time.Second); time.Now().Before(deadline); {
		response, err := client.Head(address)
		if err == nil {
			response.Body.Close()
			if response.StatusCode == http.StatusOK {
				ready = true
				break
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !ready {
		t.Fatal("Pelora HTTP server did not start")
	}
	chrome := exec.CommandContext(t.Context(), "node", "scripts/test-cesium-browser.mjs", address, scenario)
	output, err := chrome.CombinedOutput()
	if err != nil {
		t.Fatalf("full page browser regression: %v\n%s", err, output)
	}
	t.Log(string(output))
	if os.Getenv("PELORA_BENCH_REPEATS") != "" {
		usage, err := exec.CommandContext(t.Context(), "ps", "-o", "rss=,time=", "-p", fmt.Sprint(server.Process.Pid)).Output()
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("Server RSS KiB and cumulative CPU time: %s", usage)
	}

}

func seedCesiumBrowserDatabase(t *testing.T, path string) {
	t.Helper()
	config := database.Config{DBType: "sqlite", DBPath: path}
	store, err := database.NewDatabase(config)
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	if err := store.InitSchema(config, t.Logf); err != nil {
		t.Fatal(err)
	}
	altitude := 1450.0
	measurements := []database.Marker{
		{TrackID: "walking", Lat: 49.41, Lon: 14.41, Date: 1700030000, Speed: 2, DoseRate: .15},
		{TrackID: "car", Lat: 49.412, Lon: 14.412, Date: 1700030010, Speed: 20, DoseRate: .25},
		{TrackID: "plane", Lat: 49.414, Lon: 14.414, Date: 1700030020, Speed: 140, DoseRate: .5},
		{TrackID: "walking-east", Lat: 0.06, Lon: 179.99, Date: 1700030001, Speed: 2, DoseRate: .21},
		{TrackID: "walking-west", Lat: 0.07, Lon: -179.99, Date: 1700030002, Speed: 2, DoseRate: .24},
		{TrackID: "walking-west-later", Lat: 0.07, Lon: -179.99, Date: 1700030010, Speed: 2, DoseRate: .9},
		{TrackID: "tilt-near", Lat: 49.70, Lon: 14.41, Date: 1700050001, Speed: 2, DoseRate: .2},
		{TrackID: "tilt-distant", Lat: 50.55, Lon: 14.41, Date: 1700050002, Speed: 2, DoseRate: .95},
	}
	var markers []database.Marker
	for zoom := range 21 {
		for _, marker := range measurements {
			marker.Zoom = zoom
			markers = append(markers, marker)
		}
		if zoom == 0 || zoom >= 12 {
			for point := range 5 {
				markers = append(markers, database.Marker{
					TrackID: "tilt-detail", Zoom: zoom, Lat: 49.448 + float64(point)*.0000001, Lon: 14.41,
					Date: 1700050005 + int64(point), Speed: 2, DoseRate: .15 + float64(point)*.02,
				})
			}
		}
	}
	if err := store.InsertMarkersBulk(t.Context(), nil, markers, store.Driver, 100, nil, database.WorkloadUserUpload); err != nil {
		t.Fatal(err)
	}
	const orbitalTrack = "browser-orbit"
	orbitMarker := database.Marker{TrackID: orbitalTrack, Lat: 12, Lon: -33, Date: 1700030030, Speed: 7658,
		Altitude: 420000, AltitudeValid: true, Transport: database.OrbitTransport, DoseRate: 2.5}
	orbitMarkers := []database.Marker{orbitMarker}
	for zoom := 1; zoom <= 20; zoom++ {
		orbitMarker.Zoom = zoom
		orbitMarkers = append(orbitMarkers, orbitMarker)
	}
	if err := store.InsertMarkersBulk(t.Context(), nil, orbitMarkers, store.Driver, 100, nil, database.WorkloadUserUpload); err != nil {
		t.Fatal(err)
	}
	if err := store.PublishOrbit(t.Context(), orbitalTrack); err != nil {
		t.Fatal(err)
	}
	highAltitude := 2200000.0
	spaceMarker := database.Marker{TrackID: "browser-space-altitude", Lat: 12, Lon: -33, Date: 1700030031,
		Altitude: highAltitude, AltitudeValid: true, DoseRate: .18}
	atomMarker := database.Marker{TrackID: "browser-atomfast", Lat: 49.448, Lon: 14.41, Date: 1700030032,
		Altitude: 8450, AltitudeValid: true, Speed: 200, DoseRate: .17}
	var heightMarkers []database.Marker
	for zoom := range 21 {
		spaceMarker.Zoom, atomMarker.Zoom = zoom, zoom
		heightMarkers = append(heightMarkers, spaceMarker, atomMarker)
	}
	if err := store.InsertMarkersBulk(t.Context(), nil, heightMarkers, store.Driver, 100, nil, database.WorkloadArchive); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveSpaceTrack(t.Context(), spaceMarker.TrackID, database.SpaceTrackEvidence{Altitude: highAltitude}); err != nil {
		t.Fatal(err)
	}
	const wideFlight = "browser-uploaded-flight"
	const flightAltitude = 11712.2
	var wideFlightCards []database.EnvironmentRecord
	var wideFlightMarkers []database.Marker
	for index, location := range [][2]float64{{38.92, -77.56}, {51.99, 3.16}} {
		marker := database.Marker{TrackID: wideFlight, Lat: location[0], Lon: location[1],
			Date: 1700100000 + int64(index)*20000, Speed: 230, DoseRate: .18}
		wideFlightCards = append(wideFlightCards, database.EnvironmentRecord{Key: database.MarkerCardKey(marker),
			Payload: environment.MarkerAltitude{Ellipsoid: environment.Number("11712.2")}})
		for zoom := range 21 {
			marker.Zoom = zoom
			wideFlightMarkers = append(wideFlightMarkers, marker)
		}
	}
	if err := store.InsertMarkersBulk(t.Context(), nil, wideFlightMarkers, store.Driver, 100, nil, database.WorkloadArchive); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveEnvironmentRecords(t.Context(), database.MarkerCardTerrainKind, wideFlightCards); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveTrackViewAltitude(t.Context(), wideFlight, flightAltitude); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveEnvironmentRecords(t.Context(), "plane-confirmed", []database.EnvironmentRecord{{Key: wideFlight, Payload: true}}); err != nil {
		t.Fatal(err)
	}
	if err := store.SaveEnvironmentRecords(t.Context(), database.MarkerCardTerrainKind, []database.EnvironmentRecord{
		{Key: database.MarkerCardKey(spaceMarker), Payload: environment.MarkerAltitude{Ellipsoid: &highAltitude}},
		{Key: database.MarkerCardKey(atomMarker), Payload: environment.MarkerAltitude{Recorded: &atomMarker.Altitude, RecordedDatumUnknown: true}},
	}); err != nil {
		t.Fatal(err)
	}
	sampleTime := time.Date(2022, time.November, 18, 12, 0, 0, 0, time.UTC)
	orion := radlabimport.Series{Dataset: radlabimport.Dataset{Instrument: "EAD"}, Spacecraft: "Orion", Body: "Moon", Trajectory: "Moon flyby"}
	if err := radlabimport.SaveMonth(t.Context(), store, radlabimport.Month(sampleTime), map[radlabimport.Series][]radlabimport.Sample{
		orion: {{Millis: sampleTime.UnixMilli(), Timestamp: sampleTime.Format(time.RFC3339), AbsorbedDose: "5"}},
	}); err != nil {
		t.Fatal(err)
	}
	card := database.EnvironmentRecord{Key: database.MarkerCardKey(measurements[2]), Payload: environment.MarkerAltitude{SeaLevel: &altitude}}
	if err := store.SaveEnvironmentRecords(t.Context(), database.MarkerCardTerrainKind, []database.EnvironmentRecord{card}); err != nil {
		t.Fatal(err)
	}
	if err := store.SetMaintenanceState(t.Context(), store.Driver, markerZoomRebuildMaintenanceTask, "done", "test fixture"); err != nil {
		t.Fatal(err)
	}
}

func seedHighLatencyBrowserDatabase(t *testing.T, path string) {
	t.Helper()
	store, err := database.NewDatabase(database.Config{DBType: "sqlite", DBPath: path})
	if err != nil {
		t.Fatal(err)
	}
	defer store.DB.Close()
	trackCount := 40
	if configured := os.Getenv("PELORA_BENCH_TRACKS"); configured != "" {
		count, err := strconv.Atoi(configured)
		if err != nil || count < 3 || count > 40 {
			t.Fatalf("invalid PELORA_BENCH_TRACKS %q", configured)
		}
		trackCount = count
	}
	for track := range trackCount {
		speed := []float64{2, 20, 140}[track%3]
		trackID := fmt.Sprintf("benchmark-%02d", track)
		points := make([]database.Marker, 0, 3600)
		for point := range 1200 {
			marker := database.Marker{TrackID: trackID, DeviceName: "Benchmark detector", Date: 1700030000 + int64(track*1200+point),
				Lat: 49.376 + float64(point%48)*.0014, Lon: 14.393 + float64(track-trackCount/2)*.002 + float64(point/48)*.0014,
				Speed: speed, DoseRate: .05 + float64(point%127)/200, CountRate: float64(300 + point%90)}
			for _, zoom := range []int{0, 13, 14} {
				marker.Zoom = zoom
				points = append(points, marker)
			}
		}
		if err := store.InsertMarkersBulk(t.Context(), nil, points, store.Driver, 256, nil, database.WorkloadArchive); err != nil {
			t.Fatal(err)
		}
	}
}

func writeCesiumBrowserDEM(t *testing.T, directory string) {
	t.Helper()
	if err := os.MkdirAll(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(directory, ".complete-v1"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	file, err := os.Create(filepath.Join(directory, "N49E014.hgt.zip"))
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	archive := zip.NewWriter(file)
	tile, err := archive.Create("N49E014.hgt")
	if err != nil {
		t.Fatal(err)
	}
	samples := make([]byte, 1201*1201*2)
	for index := range 1201 * 1201 {
		row, column := index/1201, index%1201
		ridgeNorth := max(0, 130-max(row-300, 300-row))
		ridgeEast := max(0, 140-max(column-276, 276-column))
		height := 480 + column/8 + ridgeNorth*ridgeEast/10
		binary.BigEndian.PutUint16(samples[2*index:], uint16(height))
	}
	if _, err := tile.Write(samples); err != nil {
		t.Fatal(err)
	}
	if err := archive.Close(); err != nil {
		t.Fatal(err)
	}
}
