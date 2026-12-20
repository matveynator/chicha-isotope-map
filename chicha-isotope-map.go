//new: stream markers by track

package main

import (
	"cmp"
	// http://localhost:8765/debug/pprof/profile?seconds=30
	// go tool pprof -http=:8080 Downloads/profile
	//_ "net/http/pprof"

	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/hmac"
	cryptorand "crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"database/sql"
	"embed"
	"encoding/base64"
	"encoding/csv"
	"encoding/json"
	"encoding/xml"
	"errors"
	"flag"
	"fmt"
	"golang.org/x/crypto/acme/autocert"
	"golang.org/x/net/websocket"
	"html"
	"html/template"
	"image/color"
	"io"
	"io/fs"
	"log"
	"maps"
	"math"
	"mime/multipart"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"runtime/trace"
	"slices"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/matveynator/chicha-isotope-map/pkg/analytics"
	"github.com/matveynator/chicha-isotope-map/pkg/api"
	"github.com/matveynator/chicha-isotope-map/pkg/atomfastimport"
	"github.com/matveynator/chicha-isotope-map/pkg/cimimport"
	"github.com/matveynator/chicha-isotope-map/pkg/database"
	"github.com/matveynator/chicha-isotope-map/pkg/database/drivers"
	"github.com/matveynator/chicha-isotope-map/pkg/dem"
	"github.com/matveynator/chicha-isotope-map/pkg/desktop"
	"github.com/matveynator/chicha-isotope-map/pkg/enrichment"
	"github.com/matveynator/chicha-isotope-map/pkg/environment"
	"github.com/matveynator/chicha-isotope-map/pkg/importhttp"
	"github.com/matveynator/chicha-isotope-map/pkg/jsonarchive"
	"github.com/matveynator/chicha-isotope-map/pkg/logger"
	"github.com/matveynator/chicha-isotope-map/pkg/orbit"
	"github.com/matveynator/chicha-isotope-map/pkg/profiler"
	"github.com/matveynator/chicha-isotope-map/pkg/qrlogoext"
	"github.com/matveynator/chicha-isotope-map/pkg/radeximport"
	"github.com/matveynator/chicha-isotope-map/pkg/radlabimport"
	safecastrealtime "github.com/matveynator/chicha-isotope-map/pkg/safecast-realtime"
	"github.com/matveynator/chicha-isotope-map/pkg/safecastimport"
	"github.com/matveynator/chicha-isotope-map/pkg/setupwizard"
	"github.com/matveynator/chicha-isotope-map/pkg/spectrum"
	"github.com/matveynator/chicha-isotope-map/pkg/tracksync"
	"github.com/matveynator/chicha-isotope-map/pkg/webdelivery"
)

// content bundles the UI and the license texts so single-file binaries still
// expose the legal notice when served offline. Embedding keeps deployment
// simple and mirrors the "A little copying is better than a little dependency"
// proverb by avoiding extra runtime file IO.
//
//go:embed public_html/* LICENSE licenses/*
//go:embed public_html/translations/*.json all:public_html/precompressed
var content embed.FS

var embeddedWebAssets = loadWebAssets()

func loadWebAssets() *webdelivery.Assets {
	filesystem, err := fs.Sub(content, "public_html")
	if err != nil {
		panic(err)
	}
	assets, err := webdelivery.ReadAssets(filesystem)
	if err != nil {
		panic(err)
	}
	return assets
}

var preparedMapTemplate = template.Must(template.New("map.html").Funcs(template.FuncMap{
	"translate": lookupTranslation,
	"translateDomain": func(language, displayDomain, key string) string {
		return strings.ReplaceAll(lookupTranslation(language, key), "[[domain]]", displayDomain)
	},
}).ParseFS(content, "public_html/map.html"))

var domain = flag.String("domain", "", "Serve HTTPS on 80/443 via Let's Encrypt when a domain is provided.")
var dbType = flag.String("db-type", "sqlite", "Database driver: chai, sqlite, pgx (PostgreSQL), or clickhouse")
var storagePath = flag.String("path", "", "Root directory for application data.")
var markerCacheMiB = flag.Int("marker-cache-mib", 512, "RAM budget in MiB for prepared marker packages (0–2048).")
var rebuildPostgresMarkerZoom = flag.Bool("rebuild-postgres-marker-zoom", false, "Explicitly run the legacy PostgreSQL zoom-layer rebuild")
var demPath = flag.String("dem-path", "", "Root directory for DEM files, with a subdirectory per model.")
var dbPath = flag.String("db-path", "", "Filesystem path for chai/sqlite databases; defaults to the working directory.")
var dbConn = flag.String("db-conn", "", "Connection URI for network databases.\n  PostgreSQL: postgres://user:pass@host:5432/<database>?sslmode=verify-full\n  ClickHouse: clickhouse://user:pass@host:9000/<database>?secure=true")
var port = flag.Int("port", 8765, "Port for running the HTTP server when not using -domain.")
var version = flag.Bool("version", false, "Show the application version")
var buildRevision = flag.Bool("build-revision", false, "Print the source Git revision of this binary")
var profilerEnabled = flag.Bool("profiler", false, "Enable the public web performance profiler (no authentication; temporary diagnostics only)")
var defaultLat = flag.Float64("default-lat", 44.08832, "Default map latitude")
var defaultLon = flag.Float64("default-lon", 42.97577, "Default map longitude")
var defaultZoom = flag.Int("default-zoom", 11, "Default map zoom")

// mapboxToken lets operators wire in Mapbox tiles without hardcoding secrets into HTML.
var mapboxToken = flag.String("mapbox-token", "", "Mapbox access token used for the optional Mapbox Satellite base layer")
var defaultLayer = flag.String("default-layer", "OpenStreetMap", `Default base layer: "OpenStreetMap", "Google Satellite", or "Mapbox Satellite"`)
var osmVectorLightStyleURL = flag.String("osm-vector-light-style-url", "https://vector.openstreetmap.org/styles/shortbread/colorful.json", "MapLibre style URL for the light OpenStreetMap vector base layer; empty uses the raster fallback")
var osmVectorDarkStyleURL = flag.String("osm-vector-dark-style-url", "https://vector.openstreetmap.org/styles/shortbread/eclipse.json", "MapLibre style URL for the dark OpenStreetMap vector base layer; empty uses the raster fallback")
var autoLocateDefault = flag.Bool("auto-locate-default", true, "Auto-center initial map view using browser or GeoIP fallbacks when no URL bounds are provided.")
var environmentRecovery = flag.String("recover-metadata", "", "Recover original metadata using a track ID and file CSV manifest, then exit")
var demModel = flag.String("dem", string(dem.DefaultModel), dem.Help)
var environmentEnabled = flag.Bool("environment", true, "Enrich measurement history in the background")
var environmentSnowRadius = flag.Float64("snow-radius-m", 35, "Maximum snow comparison distance (20–50 metres)")
var environmentWeatherArchive = flag.String("environment-weather-url", environment.DefaultArchive, "Open-Meteo compatible weather archive")
var environmentWeatherForecast = flag.String("environment-forecast-url", environment.DefaultForecast, "Open-Meteo compatible recent weather endpoint")
var environmentElevation = flag.String("environment-dem-url", environment.DefaultElevation, "Open Topo Data compatible native DEM endpoint")

var safecastRealtimeEnabled = flag.Bool("safecast-realtime", false, "Enable polling and display of Safecast realtime devices")

// Keep the default UI toggle explicit so operators can expose realtime data without auto-enabling it.
var safecastRealtimeDefault = flag.Bool("safecast-realtime-default", false, "Show Safecast realtime markers by default when realtime polling is enabled")
var importSourcesFlag = flag.String("import", "", "Enable importers: safecast, atomfast, iss, a comma-separated list, or all")
var jsonArchivePathFlag = flag.String("json-archive-path", "", "Filesystem destination for the generated JSON archive tgz bundle")
var jsonArchiveFrequencyFlag = flag.String("json-archive-frequency", "weekly", "How often to rebuild the JSON archive: daily, weekly, monthly, or yearly")
var importTGZURLFlag = flag.String("import-tgz-url", "", "Download and import a remote .tgz of exported JSON files, log progress, and exit once finished. Example: https://pelora.org/api/json/weekly.tgz")
var importTGZFileFlag = flag.String("import-tgz-file", "", "Import a local .tgz of exported JSON files, log progress, and exit once finished.")
var supportEmail = flag.String("support-email", "", "Contact e-mail shown in the legal notice for feedback")
var logoPath = flag.String("logo-path", "", "Filesystem path to a custom logo image that replaces the default branding.")
var logoLink = flag.String("logo-link", "", "Destination URL for the logo link; defaults to the Chicha Isotope Map GitHub repository.")
var desktopMode = flag.Bool("desktop", desktop.DefaultEnabled(), "Run as desktop app with an embedded webview window (build with -tags desktop).")

var installService = flag.Bool("install", false, "Configure and install a system service")
var uninstallService = flag.Bool("uninstall", false, "Stop and unregister a system service (select the instance with --port)")
var setupWizardEnabled = flag.Bool("setup", false, "Alias for --install")
var servicePort = flag.Int("service-port", 0, "Start a registered system service")
var serviceImport = flag.Bool("service-import", false, "Run the installer's initial archive import")

const chichaGitHubURL = "https://github.com/matveynator/chicha-isotope-map"

// logoAsset stores an in-memory custom logo so we can serve it without
// filesystem reads on every request.
type logoAsset struct {
	Data        []byte
	ContentType string
	ModTime     time.Time
}

// logoConfig captures the resolved UI branding choices to keep handlers lean.
type logoConfig struct {
	ImageURL              string
	LinkURL               string
	ShowGithubLinkTooltip bool
}

var (
	activeLogoConfig logoConfig
	customLogoAsset  *logoAsset
	analyticsService *analytics.Service
)

// usageSection groups CLI flags so operators can scan help output quickly. This keeps
// the help text approachable without duplicating flag registration everywhere.
type usageSection struct {
	Key   string
	Flags []string
}

const (
	cliSectionGeneral    = "general"
	cliSectionDatabase   = "database"
	cliSectionAppearance = "appearance"
	cliSectionPlugins    = "plugins"
	cliSectionImport     = "import"
	cliSectionExport     = "export"
)

var cliUsageSections = []usageSection{
	{Key: cliSectionGeneral, Flags: []string{"version", "domain", "port", "desktop", "install", "uninstall", "setup", "profiler", "path", "marker-cache-mib"}},
	{Key: cliSectionDatabase, Flags: []string{"db-type", "db-path", "db-conn"}},
	{Key: cliSectionAppearance, Flags: []string{"default-lat", "default-lon", "default-zoom", "default-layer", "osm-vector-light-style-url", "osm-vector-dark-style-url", "auto-locate-default", "support-email", "logo-path", "logo-link"}},
	{Key: cliSectionPlugins, Flags: []string{"safecast-realtime", "safecast-realtime-default", "dem", "dem-path"}},
	{Key: cliSectionImport, Flags: []string{"import", "import-tgz-url", "import-tgz-file"}},
	{Key: cliSectionExport, Flags: []string{"json-archive-path", "json-archive-frequency"}},
}

// cliUsageSectionTranslations keeps the help headings localized so operators see familiar
// labels in -h output. We keep the map in code to avoid pulling UI translation files into
// the CLI path, keeping startup lightweight and predictable.
var cliUsageSectionTranslations = map[string]map[string]string{
	"ar": {
		cliSectionGeneral:    "الإعدادات العامة للتطبيق",
		cliSectionDatabase:   "قاعدة البيانات",
		cliSectionAppearance: "المظهر والتوطين",
		cliSectionPlugins:    "الإضافات (الزمن الحقيقي وغيرها)",
		cliSectionImport:     "استيراد البيانات",
		cliSectionExport:     "تصدير البيانات",
	},
	"cs": {
		cliSectionGeneral:    "Obecná nastavení aplikace",
		cliSectionDatabase:   "Databáze",
		cliSectionAppearance: "Vzhled a lokalizace",
		cliSectionPlugins:    "Doplňkové pluginy (reálný čas apod.)",
		cliSectionImport:     "Import dat",
		cliSectionExport:     "Export dat",
	},
	"da": {
		cliSectionGeneral:    "Generelle programindstillinger",
		cliSectionDatabase:   "Database",
		cliSectionAppearance: "Udseende og lokalisering",
		cliSectionPlugins:    "Ekstra plugins (realtid m.m.)",
		cliSectionImport:     "Dataimport",
		cliSectionExport:     "Dataeksport",
	},
	"de": {
		cliSectionGeneral:    "Allgemeine Anwendungseinstellungen",
		cliSectionDatabase:   "Datenbank",
		cliSectionAppearance: "Design und Lokalisierung",
		cliSectionPlugins:    "Zusatz-Plugins (Realtime usw.)",
		cliSectionImport:     "Datenimport",
		cliSectionExport:     "Datenexport",
	},
	"el": {
		cliSectionGeneral:    "Γενικές ρυθμίσεις εφαρμογής",
		cliSectionDatabase:   "Βάση δεδομένων",
		cliSectionAppearance: "Εμφάνιση και τοπικοποίηση",
		cliSectionPlugins:    "Πρόσθετα πρόσθετα (πραγματικού χρόνου κ.λπ.)",
		cliSectionImport:     "Εισαγωγή δεδομένων",
		cliSectionExport:     "Εξαγωγή δεδομένων",
	},
	"en": {
		cliSectionGeneral:    "General application settings",
		cliSectionDatabase:   "Database",
		cliSectionAppearance: "Appearance & localization",
		cliSectionPlugins:    "Add-on plugins (realtime, etc.)",
		cliSectionImport:     "Data import",
		cliSectionExport:     "Data export",
	},
	"es": {
		cliSectionGeneral:    "Configuración general de la aplicación",
		cliSectionDatabase:   "Base de datos",
		cliSectionAppearance: "Apariencia y localización",
		cliSectionPlugins:    "Plugins adicionales (tiempo real, etc.)",
		cliSectionImport:     "Importación de datos",
		cliSectionExport:     "Exportación de datos",
	},
	"fa": {
		cliSectionGeneral:    "تنظیمات عمومی برنامه",
		cliSectionDatabase:   "پایگاه داده",
		cliSectionAppearance: "ظاهر و بومی‌سازی",
		cliSectionPlugins:    "افزونه‌های اضافی (بلادرنگ و غیره)",
		cliSectionImport:     "واردات داده",
		cliSectionExport:     "صادرات داده",
	},
	"fi": {
		cliSectionGeneral:    "Yleiset sovellusasetukset",
		cliSectionDatabase:   "Tietokanta",
		cliSectionAppearance: "Ulkoasu ja lokalisointi",
		cliSectionPlugins:    "Lisäliitännäiset (reaaliaikaiset jne.)",
		cliSectionImport:     "Tietojen tuonti",
		cliSectionExport:     "Tietojen vienti",
	},
	"fr": {
		cliSectionGeneral:    "Paramètres généraux de l'application",
		cliSectionDatabase:   "Base de données",
		cliSectionAppearance: "Apparence et localisation",
		cliSectionPlugins:    "Plugins supplémentaires (temps réel, etc.)",
		cliSectionImport:     "Importation des données",
		cliSectionExport:     "Exportation des données",
	},
	"he": {
		cliSectionGeneral:    "הגדרות כלליות של היישום",
		cliSectionDatabase:   "מסד נתונים",
		cliSectionAppearance: "מראה ולוקליזציה",
		cliSectionPlugins:    "תוספים נוספים (זמן אמת וכו׳)",
		cliSectionImport:     "ייבוא נתונים",
		cliSectionExport:     "ייצוא נתונים",
	},
	"hi": {
		cliSectionGeneral:    "एप्लिकेशन की सामान्य सेटिंग्स",
		cliSectionDatabase:   "डेटाबेस",
		cliSectionAppearance: "रूप-रंग और स्थानीयकरण",
		cliSectionPlugins:    "अतिरिक्त प्लगइन्स (रीयल-टाइम आदि)",
		cliSectionImport:     "डेटा आयात",
		cliSectionExport:     "डेटा निर्यात",
	},
	"hu": {
		cliSectionGeneral:    "Alkalmazás általános beállításai",
		cliSectionDatabase:   "Adatbázis",
		cliSectionAppearance: "Megjelenés és lokalizáció",
		cliSectionPlugins:    "Kiegészítő bővítmények (valós idejű stb.)",
		cliSectionImport:     "Adatimport",
		cliSectionExport:     "Adatexport",
	},
	"id": {
		cliSectionGeneral:    "Pengaturan umum aplikasi",
		cliSectionDatabase:   "Basis data",
		cliSectionAppearance: "Tampilan dan lokalisasi",
		cliSectionPlugins:    "Plugin tambahan (waktu nyata, dll.)",
		cliSectionImport:     "Impor data",
		cliSectionExport:     "Ekspor data",
	},
	"it": {
		cliSectionGeneral:    "Impostazioni generali dell'applicazione",
		cliSectionDatabase:   "Database",
		cliSectionAppearance: "Aspetto e localizzazione",
		cliSectionPlugins:    "Plugin aggiuntivi (tempo reale, ecc.)",
		cliSectionImport:     "Importazione dati",
		cliSectionExport:     "Esportazione dati",
	},
	"ja": {
		cliSectionGeneral:    "アプリの一般設定",
		cliSectionDatabase:   "データベース",
		cliSectionAppearance: "外観と言語設定",
		cliSectionPlugins:    "追加プラグイン（リアルタイムなど）",
		cliSectionImport:     "データのインポート",
		cliSectionExport:     "データのエクスポート",
	},
	"ka": {
		cliSectionGeneral:    "აპლიკაციის ზოგადი პარამეტრები",
		cliSectionDatabase:   "მონაცემთა ბაზა",
		cliSectionAppearance: "გარეგნობა და ლოკალიზაცია",
		cliSectionPlugins:    "დამატებითი პლაგინები (რეალური დრო და სხვ.)",
		cliSectionImport:     "მონაცემთა იმპორტი",
		cliSectionExport:     "მონაცემთა ექსპორტი",
	},
	"ko": {
		cliSectionGeneral:    "애플리케이션 일반 설정",
		cliSectionDatabase:   "데이터베이스",
		cliSectionAppearance: "모양 및 현지화",
		cliSectionPlugins:    "추가 플러그인(실시간 등)",
		cliSectionImport:     "데이터 가져오기",
		cliSectionExport:     "데이터 내보내기",
	},
	"lt": {
		cliSectionGeneral:    "Bendrieji programos nustatymai",
		cliSectionDatabase:   "Duomenų bazė",
		cliSectionAppearance: "Išvaizda ir lokalizavimas",
		cliSectionPlugins:    "Papildomi įskiepiai (realaus laiko ir kt.)",
		cliSectionImport:     "Duomenų importas",
		cliSectionExport:     "Duomenų eksportas",
	},
	"lv": {
		cliSectionGeneral:    "Vispārīgie lietotnes iestatījumi",
		cliSectionDatabase:   "Datubāze",
		cliSectionAppearance: "Izskats un lokalizācija",
		cliSectionPlugins:    "Papildu spraudņi (reāllaika u.c.)",
		cliSectionImport:     "Datu imports",
		cliSectionExport:     "Datu eksports",
	},
	"ms": {
		cliSectionGeneral:    "Tetapan umum aplikasi",
		cliSectionDatabase:   "Pangkalan data",
		cliSectionAppearance: "Penampilan dan penyetempatan",
		cliSectionPlugins:    "Pemalam tambahan (masa nyata, dll.)",
		cliSectionImport:     "Import data",
		cliSectionExport:     "Eksport data",
	},
	"nl": {
		cliSectionGeneral:    "Algemene toepassingsinstellingen",
		cliSectionDatabase:   "Database",
		cliSectionAppearance: "Uiterlijk en lokalisatie",
		cliSectionPlugins:    "Extra plugins (realtime e.d.)",
		cliSectionImport:     "Gegevensimport",
		cliSectionExport:     "Gegevensexport",
	},
	"no": {
		cliSectionGeneral:    "Generelle programinnstillinger",
		cliSectionDatabase:   "Database",
		cliSectionAppearance: "Utseende og lokalisering",
		cliSectionPlugins:    "Tilleggs-plugins (sanntid m.m.)",
		cliSectionImport:     "Dataimport",
		cliSectionExport:     "Dataeksport",
	},
	"pl": {
		cliSectionGeneral:    "Ogólne ustawienia aplikacji",
		cliSectionDatabase:   "Baza danych",
		cliSectionAppearance: "Wygląd i lokalizacja",
		cliSectionPlugins:    "Dodatkowe wtyczki (czas rzeczywisty itp.)",
		cliSectionImport:     "Import danych",
		cliSectionExport:     "Eksport danych",
	},
	"pt": {
		cliSectionGeneral:    "Configurações gerais do aplicativo",
		cliSectionDatabase:   "Banco de dados",
		cliSectionAppearance: "Aparência e localização",
		cliSectionPlugins:    "Plugins adicionais (tempo real etc.)",
		cliSectionImport:     "Importação de dados",
		cliSectionExport:     "Exportação de dados",
	},
	"ru": {
		cliSectionGeneral:    "Общие настройки приложения",
		cliSectionDatabase:   "База данных",
		cliSectionAppearance: "Оформление и локализация",
		cliSectionPlugins:    "Дополнительные плагины (реaltime и т.п.)",
		cliSectionImport:     "Импорт данных",
		cliSectionExport:     "Экспорт данных",
	},
	"sv": {
		cliSectionGeneral:    "Allmänna programinställningar",
		cliSectionDatabase:   "Databas",
		cliSectionAppearance: "Utseende och lokalisering",
		cliSectionPlugins:    "Extra plugins (realtid m.m.)",
		cliSectionImport:     "Dataimport",
		cliSectionExport:     "Dataexport",
	},
	"th": {
		cliSectionGeneral:    "การตั้งค่าทั่วไปของแอป",
		cliSectionDatabase:   "ฐานข้อมูล",
		cliSectionAppearance: "รูปลักษณ์และการแปลภาษา",
		cliSectionPlugins:    "ปลั๊กอินเพิ่มเติม (แบบเรียลไทม์ ฯลฯ)",
		cliSectionImport:     "นำเข้าข้อมูล",
		cliSectionExport:     "ส่งออกข้อมูล",
	},
	"tr": {
		cliSectionGeneral:    "Uygulama genel ayarları",
		cliSectionDatabase:   "Veritabanı",
		cliSectionAppearance: "Görünüm ve yerelleştirme",
		cliSectionPlugins:    "Ek eklentiler (gerçek zamanlı vb.)",
		cliSectionImport:     "Veri içe aktarma",
		cliSectionExport:     "Veri dışa aktarma",
	},
	"uk": {
		cliSectionGeneral:    "Загальні налаштування застосунку",
		cliSectionDatabase:   "База даних",
		cliSectionAppearance: "Оформлення та локалізація",
		cliSectionPlugins:    "Додаткові плагіни (реального часу тощо)",
		cliSectionImport:     "Імпорт даних",
		cliSectionExport:     "Експорт даних",
	},
	"vi": {
		cliSectionGeneral:    "Cài đặt chung của ứng dụng",
		cliSectionDatabase:   "Cơ sở dữ liệu",
		cliSectionAppearance: "Giao diện và bản địa hóa",
		cliSectionPlugins:    "Plugin bổ sung (thời gian thực, v.v.)",
		cliSectionImport:     "Nhập dữ liệu",
		cliSectionExport:     "Xuất dữ liệu",
	},
	"zh": {
		cliSectionGeneral:    "应用常规设置",
		cliSectionDatabase:   "数据库",
		cliSectionAppearance: "外观与本地化",
		cliSectionPlugins:    "附加插件（实时等）",
		cliSectionImport:     "数据导入",
		cliSectionExport:     "数据导出",
	},
}

// resolveCLILanguage inspects locale environment variables so CLI help follows the
// operator's preferred language without extra flags.
func resolveCLILanguage() string {
	for _, key := range []string{"LC_ALL", "LC_MESSAGES", "LANG"} {
		raw := strings.TrimSpace(os.Getenv(key))
		if raw == "" {
			continue
		}
		raw = strings.Split(raw, ".")[0]
		raw = strings.ReplaceAll(raw, "-", "_")
		parts := strings.Split(raw, "_")
		if len(parts) == 0 {
			continue
		}
		lang := strings.ToLower(parts[0])
		if _, ok := cliUsageSectionTranslations[lang]; ok {
			return lang
		}
	}
	return "en"
}

// cliUsageSectionTitle returns a localized title for the given section key. We
// keep the fallback simple so help never fails due to missing translations.
func cliUsageSectionTitle(sectionKey string) string {
	lang := resolveCLILanguage()
	if translations, ok := cliUsageSectionTranslations[lang]; ok {
		if title, ok := translations[sectionKey]; ok {
			return title
		}
	}
	return cliUsageSectionTranslations["en"][sectionKey]
}

// importSelection captures which background importers should run based on the
// CLI flag so startup wiring stays explicit and testable.
type importSelection struct {
	ISS      bool
	AtomFast bool
	Safecast bool
}

// parseImportSelection normalizes the comma-separated import flag into a simple
// boolean map so callers can branch without repeating string parsing logic.
func parseImportSelection(raw string) importSelection {
	selection := importSelection{}
	clean := strings.ToLower(strings.TrimSpace(raw))
	if clean == "" {
		return selection
	}
	if clean == "all" {
		selection.AtomFast = true
		selection.Safecast = true
		selection.ISS = true
		return selection
	}
	for _, part := range strings.Split(clean, ",") {
		item := strings.TrimSpace(part)
		switch item {
		case "iss":
			selection.ISS = true
		case "atomfast":
			selection.AtomFast = true
		case "safecast":
			selection.Safecast = true
		}
	}
	return selection
}

// cliColorTheme centralises ANSI escape sequences so we can keep colourful help output
// consistent while still falling back to plain text when stdout is redirected. By
// wrapping colour codes in a struct we avoid scattering control characters throughout
// the printing logic and make future tweaks easier to follow.
type cliColorTheme struct {
	Enabled bool
	Section string
	Flag    string
	Usage   string
	Default string
	Reset   string
}

// resolveCLIColorTheme inspects the provided writer to decide whether colourful output is
// appropriate. We only enable ANSI sequences when stdout points to a terminal and the
// operator has not explicitly disabled colour via NO_COLOR, aligning with the "don't
// fight the tool" proverb by respecting common shell conventions.
func resolveCLIColorTheme(out io.Writer) cliColorTheme {
	theme := cliColorTheme{}
	file, ok := out.(*os.File)
	if !ok {
		return theme
	}
	if os.Getenv("NO_COLOR") != "" {
		return theme
	}
	info, err := file.Stat()
	if err != nil {
		return theme
	}
	if (info.Mode() & os.ModeCharDevice) == 0 {
		return theme
	}

	theme.Enabled = true
	// We switch to a punchier palette that keeps contrast on both dark and light
	// backgrounds without feeling gaudy. Section headings lean on a deep ocean blue,
	// flags use a vibrant amber, usage strings stay in neutral charcoal, and defaults
	// adopt a rich forest green. The tones remain saturated enough to pop on light
	// themes while still carrying enough depth for dark terminals.
	theme.Section = "\033[38;5;25m"
	theme.Flag = "\033[38;5;208m"
	theme.Usage = "\033[38;5;240m"
	theme.Default = "\033[38;5;34m"
	theme.Reset = "\033[0m"
	return theme
}

// configureCLIUsage replaces the default flag help with a grouped layout. We do this in init()
// so operators immediately see logically clustered options when running -h, without juggling
// extra wiring at call sites.
func configureCLIUsage() {
	flag.CommandLine.SetOutput(os.Stdout)
	flag.Usage = func() {
		out := flag.CommandLine.Output()
		theme := resolveCLIColorTheme(out)

		fmt.Fprintf(out, "Usage: %s [flags]\n\n", os.Args[0])
		if theme.Enabled {
			fmt.Fprintf(out, "%sFlags:%s\n", theme.Section, theme.Reset)
		} else {
			fmt.Fprintln(out, "Flags:")
		}

		printed := map[string]bool{}
		for _, section := range cliUsageSections {
			sectionTitle := cliUsageSectionTitle(section.Key)
			var sectionFlags []*flag.Flag
			for _, name := range section.Flags {
				if f := flag.Lookup(name); f != nil {
					sectionFlags = append(sectionFlags, f)
					printed[f.Name] = true
				}
			}
			if len(sectionFlags) == 0 {
				continue
			}

			if theme.Enabled {
				fmt.Fprintf(out, "%s%s:%s\n", theme.Section, sectionTitle, theme.Reset)
			} else {
				fmt.Fprintf(out, "%s:\n", sectionTitle)
			}
			for _, f := range sectionFlags {
				writeFlagUsage(out, f, theme)
			}
			fmt.Fprintln(out)
		}

		var leftovers []string
		flag.VisitAll(func(f *flag.Flag) {
			if !printed[f.Name] && f.Name != "service-port" && f.Name != "service-import" {
				leftovers = append(leftovers, f.Name)
			}
		})
		if len(leftovers) > 0 {
			sort.Strings(leftovers)
			if theme.Enabled {
				fmt.Fprintf(out, "%sAdditional flags:%s\n", theme.Section, theme.Reset)
			} else {
				fmt.Fprintln(out, "Additional flags:")
			}
			for _, name := range leftovers {
				if f := flag.Lookup(name); f != nil {
					writeFlagUsage(out, f, theme)
				}
			}
		}

		printCLILicenseNote(out, theme)
	}
}

// writeFlagUsage mirrors flag.PrintDefaults but adds indentation and multiline support so the
// help output stays legible even when descriptions contain examples.
func writeFlagUsage(out io.Writer, f *flag.Flag, theme cliColorTheme) {
	if f == nil {
		return
	}
	name, usage := flag.UnquoteUsage(f)
	if f.Name == "dem" {
		name = "<model>"
	}
	if theme.Enabled {
		fmt.Fprintf(out, "  %s-%s%s", theme.Flag, f.Name, theme.Reset)
	} else {
		fmt.Fprintf(out, "  -%s", f.Name)
	}
	if name != "" {
		fmt.Fprintf(out, " %s", name)
	}
	fmt.Fprintln(out)

	if usage != "" {
		for _, part := range strings.Split(usage, "\n") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			if theme.Enabled {
				fmt.Fprintf(out, "      %s%s%s\n", theme.Usage, part, theme.Reset)
			} else {
				fmt.Fprintf(out, "      %s\n", part)
			}
		}
	}

	if def := strings.TrimSpace(f.DefValue); def != "" {
		if theme.Enabled {
			fmt.Fprintf(out, "      %sDefault:%s %s%s%s\n", theme.Flag, theme.Reset, theme.Default, def, theme.Reset)
		} else {
			fmt.Fprintf(out, "      Default: %s\n", def)
		}
	}
}

// printCLILicenseNote mirrors the in-app license block so terminal operators see the
// same promise: code under MIT, research data under CC0, and an open invitation to
// collaborate. Keeping the wording here ensures the CLI reflects the project ethos
// without forcing admins to open the UI.
func printCLILicenseNote(out io.Writer, theme cliColorTheme) {
	if out == nil {
		return
	}

	fmt.Fprintln(out)
	if theme.Enabled {
		fmt.Fprintf(out, "%sLicense & community:%s\n", theme.Section, theme.Reset)
	} else {
		fmt.Fprintln(out, "License & community:")
	}

	lines := []string{
		"Code: MIT License.",
		"Research datasets: CC0 1.0 Universal (Public Domain).",
		"Thank you for using this program and sharing your tracks. This work is fragile — care for it, and it will grow.",
		"Support the sources, share honest knowledge, and run your own nodes so the maps stay free and safe.",
	}

	for _, line := range lines {
		if strings.TrimSpace(line) == "" {
			continue
		}
		if theme.Enabled {
			fmt.Fprintf(out, "  %s%s%s\n", theme.Usage, line, theme.Reset)
		} else {
			fmt.Fprintf(out, "  %s\n", line)
		}
	}
}

var CompileVersion = "dev"

var (
	apiDocsArchiveEnabled   bool
	apiDocsArchiveRoute     string
	apiDocsArchiveFrequency string
)

var db *database.Database
var runtimeDBDriverName string
var desktopAdminImportSlot = make(chan struct{}, 1)
var importStatusUpdateCh = make(chan importStatusEvent, 128)
var importStatusReadCh = make(chan chan string)

type importStatusEvent struct {
	Source string
	Text   string
}

type desktopAdminSettings struct {
	DBPath                 string `json:"dbPath"`
	MapboxToken            string `json:"mapboxToken"`
	MapboxEnabled          bool   `json:"mapboxEnabled"`
	EnableHistoricalImport bool   `json:"enableHistoricalImport"`
	EnableSafecastImport   bool   `json:"enableSafecastImport"`
	EnableAtomFastImport   bool   `json:"enableAtomFastImport"`
	EnableRealtimeUpdates  bool   `json:"enableRealtimeUpdates"`
}

const desktopHistoricalImportURL = "https://pelora.org/api/json/weekly.tgz"

func init() {
	// We trigger driver registration here so "go run chicha-isotope-map.go" keeps
	// working even when auxiliary files are skipped; relying on init avoids extra
	// coordination primitives and mirrors Go's preference for simplicity.
	drivers.Ready()
	// CLI usage grouping is also configured once during init so every entry point
	// inherits the readable help layout without repeating boilerplate.
	configureCLIUsage()
	// Desktop admin imports run one archive job at a time so operators do not
	// accidentally launch overlapping 300 GB syncs from repeated clicks.
	desktopAdminImportSlot <- struct{}{}
	startImportStatusTracker()
}

// startImportStatusTracker keeps a compact import summary in a single goroutine
// so readers and writers communicate only through channels.
func startImportStatusTracker() {
	go func() {
		statusBySource := map[string]string{
			"TGZ":      "idle",
			"Safecast": "idle",
			"AtomFast": "idle",
			"ISS":      "idle",
		}
		for {
			select {
			case event := <-importStatusUpdateCh:
				source := strings.TrimSpace(event.Source)
				text := strings.TrimSpace(event.Text)
				if source == "" || text == "" {
					continue
				}
				statusBySource[source] = text
			case replyCh := <-importStatusReadCh:
				replyCh <- fmt.Sprintf("TGZ: %s · Safecast: %s · AtomFast: %s · ISS: %s", statusBySource["TGZ"], statusBySource["Safecast"], statusBySource["AtomFast"], statusBySource["ISS"])
			}
		}
	}()
}

func setImportStatus(source, text string) {
	event := importStatusEvent{Source: source, Text: text}
	select {
	case importStatusUpdateCh <- event:
	default:
	}
}

func readImportStatusLine() string {
	replyCh := make(chan string, 1)
	select {
	case importStatusReadCh <- replyCh:
	case <-time.After(100 * time.Millisecond):
		return "TGZ: unknown · Safecast: unknown · AtomFast: unknown · ISS: unknown"
	}
	select {
	case summary := <-replyCh:
		return summary
	case <-time.After(100 * time.Millisecond):
		return "TGZ: unknown · Safecast: unknown · AtomFast: unknown · ISS: unknown"
	}
}

// =====================
// WEB — API docs page
// =====================
func apiDocsHandler(w http.ResponseWriter, r *http.Request) {
	// Serve a static, embedded HTML with API usage instructions.
	// Keep it simple and cacheable by default; clients can refresh as needed.
	b, err := content.ReadFile("public_html/api-usage.html")
	if err != nil {
		http.NotFound(w, r)
		return
	}

	origin, err := requestOrigin(r)
	if err != nil {
		http.Error(w, "invalid request host", http.StatusBadRequest)
		return
	}
	baseURL := origin.String()
	apiRoot := strings.TrimRight(baseURL, "/") + "/api"

	route := strings.TrimSpace(apiDocsArchiveRoute)
	if route == "" {
		route = "/api/json/weekly.tgz"
	}
	freq := strings.TrimSpace(apiDocsArchiveFrequency)
	if freq == "" {
		freq = "weekly"
	}

	pageTemplate, err := template.New("api-usage").Parse(string(b))
	if err != nil {
		http.Error(w, "api documentation unavailable", http.StatusInternalServerError)
		return
	}
	var page bytes.Buffer
	if err := pageTemplate.Execute(&page, struct {
		ArchiveEnabled   bool
		ArchiveFrequency string
		ArchiveRoute     string
		APIRoot          string
		BaseURL          string
		DisplayHost      string
	}{
		ArchiveEnabled:   apiDocsArchiveEnabled,
		ArchiveFrequency: freq,
		ArchiveRoute:     route,
		APIRoot:          apiRoot,
		BaseURL:          baseURL,
		DisplayHost:      origin.Host,
	}); err != nil {
		http.Error(w, "api documentation unavailable", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	if _, err := page.WriteTo(w); err != nil && !isClientDisconnect(err) {
		log.Printf("api documentation response write failed: %v", err)
	}
}

// requestOrigin accepts only an HTTP origin with a syntactically valid host.
// Keeping validation at the boundary prevents Host headers from becoming
// executable markup or redirect destinations in downstream handlers.
func requestOrigin(r *http.Request) (*url.URL, error) {
	if r == nil {
		return nil, errors.New("nil request")
	}
	scheme := "http"
	if r.TLS != nil {
		scheme = "https"
	}
	forwarded := strings.TrimSpace(strings.Split(r.Header.Get("X-Forwarded-Proto"), ",")[0])
	if forwarded != "" {
		forwarded = strings.ToLower(forwarded)
		if forwarded != "http" && forwarded != "https" {
			return nil, errors.New("unsupported forwarded scheme")
		}
		scheme = forwarded
	}

	host := strings.TrimSpace(r.Host)
	if host == "" {
		host = strings.TrimSpace(*domain)
	}
	if host == "" {
		host = fmt.Sprintf("localhost:%d", *port)
	}
	if strings.ContainsAny(host, "\r\n") {
		return nil, errors.New("host contains control characters")
	}
	parsedHost, err := url.Parse("//" + host)
	if err != nil || parsedHost.Host != host || parsedHost.Hostname() == "" || parsedHost.User != nil {
		return nil, errors.New("invalid host")
	}
	return &url.URL{Scheme: scheme, Host: host}, nil
}

// resolveArchivePath decides where the JSON archive tgz should live.
// We prefer explicit destinations from flags, otherwise fall back to the user's
// home directory so long-running services do not clutter the repository tree.
// We log resolution failures so operators notice and can correct their setup.
// The defaultFile argument feeds through the configured cadence and domain so
// implicit directories still produce predictable filenames.
func resolveArchivePath(flagValue, defaultFile string, logf func(string, ...any)) string {
	cleaned := strings.TrimSpace(flagValue)
	fallback := strings.TrimSpace(defaultFile)
	if fallback == "" {
		fallback = "weekly-json.tgz"
	}
	if cleaned != "" {
		abs, err := filepath.Abs(cleaned)
		if err != nil {
			if logf != nil {
				logf("json archive path resolution fallback for %q: %v", cleaned, err)
			}
			return filepath.Clean(cleaned)
		}
		return abs
	}

	home, err := os.UserHomeDir()
	if err == nil && strings.TrimSpace(home) != "" {
		return filepath.Join(home, fallback)
	}

	// Falling back to the working directory keeps the archive predictable even
	// in minimal environments where HOME is undefined, trading cleverness for
	// clarity per the Go proverbs.
	wd, wdErr := os.Getwd()
	if wdErr == nil && strings.TrimSpace(wd) != "" {
		return filepath.Join(wd, fallback)
	}

	// As a last resort return a relative filename so the generator can still run.
	return fallback
}

// applyDBConnection parses a DSN passed via -db-conn and copies relevant fields into the
// database configuration. We normalise defaults for host, port, and SSL/TLS so operators can
// supply concise URLs while the rest of the application continues using structured settings.
func applyDBConnection(driverName, conn string, cfg *database.Config) error {
	if cfg == nil {
		return fmt.Errorf("db config is nil")
	}
	cleaned := strings.TrimSpace(conn)
	if cleaned == "" {
		return nil
	}

	parsed, err := url.Parse(cleaned)
	if err != nil {
		return fmt.Errorf("%s connection string: %w", driverName, err)
	}

	driver := strings.ToLower(strings.TrimSpace(driverName))
	switch driver {
	case "pgx":
		if parsed.Scheme == "" {
			parsed.Scheme = "postgres"
		}
	case "clickhouse":
		if parsed.Scheme == "" {
			parsed.Scheme = "clickhouse"
		}
	default:
		return fmt.Errorf("db-conn is only supported for pgx or clickhouse (got %q)", driverName)
	}

	host := parsed.Hostname()
	if host == "" {
		host = "127.0.0.1"
	}
	cfg.DBHost = host

	portValue := parsed.Port()
	var port int
	if portValue != "" {
		port, err = strconv.Atoi(portValue)
		if err != nil {
			return fmt.Errorf("%s connection string: invalid port %q", driverName, portValue)
		}
	} else {
		if driver == "pgx" {
			port = 5432
		} else {
			port = 9000
		}
	}
	cfg.DBPort = port

	if parsed.User != nil {
		if user := strings.TrimSpace(parsed.User.Username()); user != "" {
			cfg.DBUser = user
		}
		if pass, ok := parsed.User.Password(); ok {
			cfg.DBPass = pass
		}
	}

	name := strings.Trim(strings.TrimPrefix(parsed.Path, "/"), " ")
	if driver == "pgx" && name == "" {
		return fmt.Errorf("%s connection string must include a database name", driverName)
	}
	if name != "" || driver == "pgx" {
		cfg.DBName = name
	}

	query := parsed.Query()
	switch driver {
	case "pgx":
		sslMode := strings.TrimSpace(query.Get("sslmode"))
		if sslMode == "" {
			sslMode = "prefer"
			query.Set("sslmode", sslMode)
		}
		cfg.PGSSLMode = sslMode
	case "clickhouse":
		secureValue := strings.TrimSpace(query.Get("secure"))
		secure := false
		if secureValue != "" {
			secure = secureValue == "1" || strings.EqualFold(secureValue, "true") || strings.EqualFold(secureValue, "yes") || strings.EqualFold(secureValue, "on")
		} else if strings.EqualFold(parsed.Scheme, "https") {
			secure = true
			query.Set("secure", "true")
		}
		cfg.ClickSecure = secure
	}
	parsed.RawQuery = query.Encode()

	cfg.DBConn = parsed.String()
	return nil
}

// handleServerError logs startup failures while allowing normal shutdowns to
// remain quiet. This keeps error handling centralized without the self-upgrade
// rollback behavior.
func handleServerError(err error, logf func(string, ...any)) {
	if err == nil || errors.Is(err, http.ErrServerClosed) || errors.Is(err, net.ErrClosed) {
		return
	}
	if logf != nil {
		logf("HTTP server error: %v", err)
	}
}

// ==========
// Константы для слияния маркеров
// ==========
const (
	markerRadiusPx = 10.0       // радиус кружка в пикселях
	minValidTS     = 1262304000 // 2010-01-01 00:00:00 UTC
)

// microRoentgenPerMicroSievert keeps conversion logic explicit so both the API
// exporter and the JSON importer agree on the units we advertise publicly.
const microRoentgenPerMicroSievert = 100.0

type SpeedRange struct{ Min, Max float64 }

var errNotChichaTrackJSON = errors.New("not chicha track json payload")

// Original measurement parsing

func setOriginalField(original *environment.Original, field, raw string) {
	switch field {
	case "ele", "altitude", "altitudem", "altitude (m)":
		original.Altitude = environment.Number(raw)
	case "wgs84_alt (m.)":
		original.Altitude = environment.Number(raw)
		original.Datum = "WGS84"
	case "altitudedatum":
		original.Datum = strings.TrimSpace(raw)
	case "geoidheight":
		original.GeoidHeight = environment.Number(raw)
	case "fix", "gpsfix":
		original.Fix = strings.TrimSpace(raw)
	case "sat", "satellites":
		original.Satellites = environment.Integer(raw)
	case "hdop":
		original.HDOP = environment.Number(raw)
	case "vdop":
		original.VDOP = environment.Number(raw)
	case "atemp", "temp", "temperature", "temperaturec", "temperature (°c)":
		original.Temperature = environment.Number(raw)
	case "humidity", "humiditypercent", "humidity (%)":
		original.Humidity = environment.Number(raw)
	case "pressure", "pressurehpa", "pressure (hpa)":
		original.Pressure = environment.Number(raw)
	case "deviceid", "device_id":
		original.DeviceID = environment.Text(raw)
	case "horizontalaccuracy", "horizontal accuracy (radius of 68% confidence [m])":
		original.HorizontalError = environment.Number(raw)
	case "verticalaccuracy":
		original.VerticalError = environment.Number(raw)
	case "counts", "rawcounts":
		original.Counts = environment.Number(raw)
	case "integrationtime", "integrationseconds":
		original.Integration = environment.Number(raw)
	case "cp_2s":
		original.Counts = environment.Number(raw)
		seconds := 2.0
		original.Integration = &seconds
	case "cps":
		original.CountRate = environment.Number(raw)
	}
}

func applyOriginalMetadata(marker *database.Marker) {
	if marker.Original == nil {
		return
	}
	if marker.Original.Altitude != nil {
		marker.Altitude, marker.AltitudeValid = *marker.Original.Altitude, true
	}
	if marker.Original.Temperature != nil {
		marker.Temperature, marker.TemperatureValid = *marker.Original.Temperature, true
	}
	if marker.Original.Humidity != nil {
		marker.Humidity, marker.HumidityValid = *marker.Original.Humidity, true
	}
}

func isBGeigieSample(sample string) bool {
	for _, line := range strings.Split(sample, "\n") {
		if looksLikeBGeigieLine(line) {
			return true
		}
	}
	return false
}

// processBGeigieZenFile parses bGeigie Zen/Nano $BNRDD logs.
// Supports ISO8601 timestamps at field[2] and DMM coordinates with N/S/E/W.
func processBGeigieZenFile(
	file multipart.File,
	trackID string,
	db *database.Database,
	dbType string,
) (database.Bounds, string, error) {
	logT(trackID, "BGEIGIE", "▶ start (stream)")

	markers, err := parseBGeigieLog(file)
	if err != nil {
		return database.Bounds{}, trackID, err
	}
	return processAndStoreMarkers(markers, trackID, db, dbType)
}

func parseBGeigieLog(reader io.Reader) ([]database.Marker, error) {

	sc := bufio.NewScanner(reader)
	sc.Buffer(make([]byte, 0, 64*1024), 2*1024*1024)

	const cpmPerMicroSv = 334.0
	markers := make([]database.Marker, 0, 4096)

	status := make(map[string]environment.Original)
	parsed := 0
	skipped := 0
	for sc.Scan() {
		line := strings.TrimSpace(strings.TrimRight(sc.Text(), "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			skipped++
			continue
		}
		if !looksLikeBGeigieLine(line) && !strings.HasPrefix(line, "$BNXSTS,") {
			skipped++
			continue
		}
		if i := strings.IndexByte(line, '*'); i != -1 {
			line = line[:i]
		}
		p := strings.Split(line, ",")
		if p[0] == "$BNXSTS" && len(p) >= 11 {
			if _, err := time.Parse(time.RFC3339, p[2]); err == nil {
				key := p[1] + " " + p[2]
				if _, exists := status[key]; exists {
					status[key] = environment.Original{}
				} else {
					status[key] = environment.Original{Satellites: environment.Integer(p[7]), Temperature: environment.Number(p[9]), Humidity: environment.Number(p[10])}
				}
			}
			continue
		}
		if len(p) < 6 { // need at least up to CPMvalid
			skipped++
			continue
		}

		var (
			ts  int64
			cps float64
			cpm float64
			lat float64
			lon float64
		)

		// bGeigie variants: 0:$B[MN]RDD 1:ver 2:ISO8601 3:CPM 4:CPS 5:TotalCounts 6:fix 7:LATdmm 8:N/S 9:LONdmm 10:E/W ...
		// We rely on CPM for the µSv/h conversion because CPS is instantaneous and noisy.
		if len(p) >= 11 && strings.Contains(p[2], "T") {
			if t, err := time.Parse(time.RFC3339, strings.TrimSpace(p[2])); err == nil {
				ts = t.Unix()
			}
			// Many Safecast logs store CPS and CPM swapped compared to the Zen docs.
			// We treat the larger value as CPM and the smaller as CPS so both layouts work.
			cpmRaw := parseFloat(p[3])
			cpsRaw := parseFloat(p[4])
			if cpmRaw < cpsRaw {
				cpmRaw, cpsRaw = cpsRaw, cpmRaw
			}
			cpm = cpmRaw
			cps = cpsRaw
			lat = parseDMM(p[7], p[8], 2)
			lon = parseDMM(p[9], p[10], 3)
		} else if len(p) >= 8 { // legacy fallback: decimals (+ optional suffix)
			// We only accept if date/time parse succeeds via known helper; otherwise skip silently.
			// If parseBGeigieDateTime isn't present, ts remains 0 and entry is skipped.
			ts = 0
			// try compact forms if helper exists in build
			// cps/cpm & coords
			cpm = parseFloat(p[3])
			cps = parseFloat(p[4])
			lat = parseBGeigieCoord(p[6])
			lon = parseBGeigieCoord(p[7])
		}

		if ts == 0 || (lat == 0 && lon == 0) {
			skipped++
			continue
		}

		dose := 0.0
		deviceName := "bGeigie"
		czechRad := strings.HasPrefix(p[0], "$CZ")
		if cpm > 0 {
			dose = cpm / cpmPerMicroSv
		} else if cps > 0 {
			dose = (cps * 60.0) / cpmPerMicroSv
		} else if environment.Number(p[3]) == nil || environment.Number(p[4]) == nil {
			skipped++
			continue
		}

		countRate := cps
		if countRate == 0 && cpm > 0 {
			countRate = cpm / 60.0
		}
		if czechRad {
			pulses := environment.Number(p[4])
			if pulses == nil || *pulses < 0 {
				skipped++
				continue
			}
			// SÚRO's converter uses five-second pulses and 328.5 CPM per µSv/h.
			deviceName = "CzechRad"
			countRate = *pulses / 5
			dose = *pulses * 12 / 328.5
		}

		original := &environment.Original{
			Format: strings.TrimPrefix(p[0], "$"), Source: p[2], DeviceID: environment.Text(p[1]),
			MinuteCounts: environment.Number(p[3]), Counts: environment.Number(p[4]), TotalCounts: environment.Number(p[5]),
		}
		if len(p) >= 12 {
			original.Altitude = environment.Number(p[11])
			original.Datum = "MSL"
		}
		if len(p) >= 13 {
			original.Fix = p[12]
		}
		original.CountStatus = p[6]
		switch {
		case p[0] == "$BNXRDD":
			fiveSeconds := 5.0
			original.Integration = &fiveSeconds
			if len(p) >= 14 {
				original.HDOP = environment.Number(p[13])
			}
			if len(p) >= 15 {
				original.FixQuality = environment.Integer(p[14])
			}
		case p[0] == "$BNRDD" || czechRad:
			fiveSeconds := 5.0
			original.Integration = &fiveSeconds
			if len(p) >= 14 {
				original.Satellites = environment.Integer(p[13])
			}
			if len(p) >= 15 {
				original.HDOP = environment.Number(p[14])
				if original.HDOP != nil && !strings.Contains(p[14], ".") {
					*original.HDOP /= 100
				}
			}
		}
		markers = append(markers, database.Marker{
			Original:   original,
			DeviceName: deviceName,
			DoseRate:   dose,
			Date:       ts,
			Lon:        lon,
			Lat:        lat,
			CountRate:  countRate,
			Zoom:       0,
			Speed:      0,
		})
		parsed++
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(markers) == 0 {
		return nil, fmt.Errorf("no valid $BNRDD points found (parsed=%d skipped=%d)", parsed, skipped)
	}

	for index := range markers {
		marker := &markers[index]
		if marker.Original.Format != "BNXRDD" {
			continue
		}
		extra := status[environment.Value(marker.Original.DeviceID)+" "+marker.Original.Source]
		marker.Original.Temperature = extra.Temperature
		marker.Original.Humidity = extra.Humidity
		marker.Original.Satellites = extra.Satellites
	}
	return markers, nil
}

// looksLikeBGeigieLine keeps parsing flexible across variants like $BNRDD or
// $CZRDD while avoiding non-track metadata lines.
func looksLikeBGeigieLine(line string) bool {
	line = strings.TrimSpace(line)
	if !strings.HasPrefix(line, "$") {
		return false
	}
	if len(line) < 5 {
		return false
	}
	head := line[1:]
	if idx := strings.IndexByte(head, ','); idx != -1 {
		head = head[:idx]
	}
	if len(head) < 4 {
		return false
	}
	return strings.HasSuffix(head, "RDD") || head == "CZRA1"
}

var speedCatalog = map[string]SpeedRange{
	"ped":   {0, 7},                          // < 7 м/с (~0-25 км/ч)
	"car":   {7, 70},                         // 7–70 м/с (~25-250 км/ч)
	"plane": {70, database.MaxAircraftSpeed}, // > 70 м/с (>250 км/ч)
}

// withServerHeader оборачивает любой http.Handler, добавляя
// заголовок "Server: chicha-isotope-map/<CompileVersion>".
//
// На запрос HEAD к “/” сразу отвечает 200 OK без тела, чтобы
// показать, что сервис жив.

func withServerHeader(h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Server", "chicha-isotope-map/"+CompileVersion)

		if r.Method == http.MethodHead && r.URL.Path == "/" {
			mapHandler(w, r)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// serveWithDomain запускает:
//   • :80  — ACME HTTP-01 + 301-redirect на https://<domain>/…
//   • :443 — HTTPS с автоматическими сертификатами Let’s Encrypt.
//
// Новое: если autocert не может выдать cert (любой host/SNI),
//        сервер всё-таки отдаёт ранее полученный fallback-cert,
//        тем самым устраняя «host not configured» в логах.
//
// Public HTTPS requires TLS 1.2 or newer while retaining HTTP/1.0 ALPN for legacy clients.
// Все ошибки только логируются.

func serveWithDomain(domain string, handler http.Handler, httpListener, httpsListener net.Listener) {
	// ----------- ACME manager -----------
	certMgr := &autocert.Manager{
		Prompt: autocert.AcceptTOS,
		Cache:  autocert.DirCache(filepath.Join(*storagePath, "certs")),
		HostPolicy: func(ctx context.Context, host string) error {
			// Разрешаем голый и www.<domain>
			if host == domain || host == "www."+domain {
				return nil
			}
			// IP-адрес? — не блокируем, просто не пытаемся получить cert.
			if net.ParseIP(host) != nil {
				return nil
			}
			return errors.New("acme/autocert: host not configured")
		},
	}

	// ----------- :80 (challenge + redirect) -----------
	go func() {
		mux80 := http.NewServeMux()
		mux80.Handle("/.well-known/acme-challenge/", certMgr.HTTPHandler(nil))
		mux80.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
			target := (&url.URL{
				Scheme:   "https",
				Host:     domain,
				Path:     r.URL.Path,
				RawPath:  r.URL.RawPath,
				RawQuery: r.URL.RawQuery,
			}).String()
			http.Redirect(w, r, target, http.StatusMovedPermanently)
		})

		log.Printf("HTTP  server (ACME+redirect) ➜ :80")
		if err := (&http.Server{
			Addr:              ":80",
			Handler:           mux80,
			ReadHeaderTimeout: 10 * time.Second,
		}).Serve(httpListener); err != nil {
			handleServerError(err, log.Printf)
		}
	}()

	// ----------- ежедневная проверка сертификата -----------
	go func() {
		t := time.NewTicker(24 * time.Hour)
		defer t.Stop()
		for range t.C {
			if _, err := certMgr.GetCertificate(&tls.ClientHelloInfo{ServerName: domain}); err != nil {
				log.Printf("autocert renewal check: %v", err)
			}
		}
	}()

	// ----------- :443 (HTTPS) -----------
	tlsCfg := certMgr.TLSConfig()
	tlsCfg.MinVersion = tls.VersionTLS12
	tlsCfg.NextProtos = append([]string{"http/1.0"}, tlsCfg.NextProtos...)

	// fallback-сертификат для IP / странных SNI
	var defaultCert *tls.Certificate
	go func() {
		for defaultCert == nil {
			if c, err := certMgr.GetCertificate(&tls.ClientHelloInfo{ServerName: domain}); err == nil {
				defaultCert = c
			}
			time.Sleep(time.Minute)
		}
	}()
	tlsCfg.GetCertificate = func(chi *tls.ClientHelloInfo) (*tls.Certificate, error) {
		c, err := certMgr.GetCertificate(chi)
		if err == nil {
			return c, nil
		}
		// Любой сбой — пытаемся отдать fallback-cert (если уже есть)
		if defaultCert != nil {
			return defaultCert, nil
		}
		// Пока fallback нет — повторяем оригинальную ошибку
		return nil, err
	}

	log.Printf("HTTPS server for %s ➜ :443 (TLS ≥1.2, ALPN h2/http1.1/1.0)", domain)
	if err := (&http.Server{
		Addr:              ":443",
		Handler:           handler,
		TLSConfig:         tlsCfg,
		ReadHeaderTimeout: 10 * time.Second,
		IdleTimeout:       2 * time.Minute,
	}).ServeTLS(httpsListener, "", ""); err != nil {
		handleServerError(err, log.Printf)
	}
}

// logT формирует строку "[trackID][component] …" и передаёт её в пакет logger.
// logger сам решит: буферизовать или вывести сразу.
func logT(trackID, component, format string, v ...any) {
	line := fmt.Sprintf("[%-6s][%s] %s", trackID, component, fmt.Sprintf(format, v...))
	logger.Append(trackID, line)
}

// rxFind returns the first submatch (group #1) of pattern in s or an empty string.
// Entities are unescaped and result is TrimSpace-обработан.
func rxFind(s, pattern string) string {
	re := regexp.MustCompile(pattern)
	m := re.FindStringSubmatch(s)
	if len(m) > 1 {
		return strings.TrimSpace(html.UnescapeString(m[1]))
	}
	return ""
}

// isClientDisconnect returns true for network errors indicating that the client
// has gone away (e.g., browser navigated away or closed the tab) while we were
// writing the response. These are normal and should not be logged as errors.
func isClientDisconnect(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, syscall.EPIPE) || errors.Is(err, syscall.ECONNRESET) {
		return true
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "broken pipe") || strings.Contains(msg, "connection reset by peer")
}

// GenerateSerialNumber returns a compact, cryptographically random track ID.
func GenerateSerialNumber() string {
	const trackIDLength = 10
	return cryptorand.Text()[:trackIDLength]
}

// convertRhToSv и convertSvToRh - вспомогательные функции перевода
func convertRhToSv(markers []database.Marker) []database.Marker {
	filteredMarkers := []database.Marker{}
	const conversionFactor = 0.01 // 1 Rh = 0.01 Sv

	for _, newMarker := range markers {
		newMarker.DoseRate = newMarker.DoseRate * conversionFactor
		filteredMarkers = append(filteredMarkers, newMarker)
	}
	return filteredMarkers
}

// filterZeroMarkers убирает маркеры с нулевым значением дозы
func filterZeroMarkers(markers []database.Marker) []database.Marker {
	filteredMarkers := []database.Marker{}
	for _, m := range markers {
		if m.DoseRate == 0 && !m.DoseRateValid && m.CountRate == 0 && (m.Original == nil || environment.CPS(*m.Original) == nil) {
			continue
		}
		filteredMarkers = append(filteredMarkers, m)
	}
	return filteredMarkers
}

// NEW ────────────────
func isValidDate(ts int64) bool {
	// допустимо «сегодня плюс сутки» с учётом часовых поясов
	max := time.Now().Add(24 * time.Hour).Unix()
	return ts >= minValidTS && ts <= max
}

func filterInvalidDateMarkers(markers []database.Marker) []database.Marker {
	out := markers[:0]
	for _, m := range markers {
		if isValidDate(m.Date) {
			out = append(out, m)
		}
	}
	return out
}

// Проекция Web Mercator приблизительно переводит широту/долготу в "метры".
// Формулы стандартные, здесь используется для перевода в пиксельные координаты.
func latLonToWebMercator(lat, lon float64) (x, y float64) {
	// const радиус Земли для WebMercator
	const originShift = 2.0 * math.Pi * 6378137.0 / 2.0

	x = lon * originShift / 180.0
	y = math.Log(math.Tan((90.0+lat)*math.Pi/360.0)) / (math.Pi / 180.0)
	y = y * originShift / 180.0
	return x, y
}

// webMercatorToPixel переводит Web Mercator координаты (x,y) в пиксели на данном зуме.
func webMercatorToPixel(x, y float64, zoom int) (px, py float64) {
	// тайл 256x256, увеличиваем в 2^zoom
	scale := math.Exp2(float64(zoom))
	px = (x + 2.0*math.Pi*6378137.0/2.0) / (2.0 * math.Pi * 6378137.0) * 256.0 * scale
	py = (2.0*math.Pi*6378137.0/2.0 - y) / (2.0 * math.Pi * 6378137.0) * 256.0 * scale
	return
}

// latLonToPixel - удобная обёртка
func latLonToPixel(lat, lon float64, zoom int) (px, py float64) {
	x, y := latLonToWebMercator(lat, lon)
	return webMercatorToPixel(x, y, zoom)
}

// fastMergeMarkersByZoom groups markers into screen-space cells and keeps the
// highest-dose representative. Map aggregation must never hide a local peak by
// averaging it with safer neighbours.
func fastMergeMarkersByZoom(markers []database.Marker, zoom int, radiusPx float64) []database.Marker {
	if len(markers) == 0 {
		return nil
	}

	cell := 2*radiusPx + 1                // px
	cl := make(map[int64]database.Marker) // key := cx<<32 | cy

	for _, m := range markers {
		px, py := latLonToPixel(m.Lat, m.Lon, zoom)
		key := int64(int(px/cell))<<32 | int64(int32(py/cell))
		if prev, ok := cl[key]; !ok || markerDoseWinner(m, prev) {
			m.Zoom = zoom
			m.Original = nil
			m.Environmental = nil
			cl[key] = m
		}
	}

	out := make([]database.Marker, 0, len(cl))
	for _, marker := range cl {
		out = append(out, marker)
	}
	return out
}

type markerStrength struct {
	dose  float64
	date  int64
	track string
	id    int64
}

func strengthOf(marker database.Marker) markerStrength {
	return markerStrength{marker.DoseRate, marker.Date, marker.TrackID, marker.ID}
}

func (candidate markerStrength) wins(current markerStrength) bool {
	if candidate.dose != current.dose {
		return candidate.dose > current.dose
	}
	if candidate.date != current.date {
		return candidate.date > current.date
	}
	if candidate.track != current.track {
		return candidate.track < current.track
	}
	return candidate.id < current.id
}

func markerDoseWinner(candidate, current database.Marker) bool {
	return strengthOf(candidate).wins(strengthOf(current))
}

// mergeMarkersByZoom “сливает” (усредняет) маркеры, которые пересекаются в пиксельных координатах
// на текущем зуме. Если расстояние между центрами меньше 2*markerRadiusPx (плюс 1px “запас”), то объединяем.
// deprecated
func mergeMarkersByZoom(markers []database.Marker, zoom int, radiusPx float64) []database.Marker {
	if len(markers) == 0 {
		return nil
	}

	// Сначала готовим структуру с пиксельными координатами
	type markerPixel struct {
		Marker    database.Marker
		Px, Py    float64
		MergedIdx int // -1, если ни с кем ещё не сливался
	}

	mPixels := make([]markerPixel, len(markers))
	for i, m := range markers {
		px, py := latLonToPixel(m.Lat, m.Lon, zoom)
		mPixels[i] = markerPixel{
			Marker:    m,
			Px:        px,
			Py:        py,
			MergedIdx: -1,
		}
	}

	var result []database.Marker

	// Жадно идём по списку, сливаем близкие друг к другу
	for i := 0; i < len(mPixels); i++ {
		if mPixels[i].MergedIdx != -1 {
			// уже слит с кем-то
			continue
		}
		// начинаем новый кластер
		cluster := []markerPixel{mPixels[i]}
		mPixels[i].MergedIdx = i

		// проверяем всех последующих
		for j := i + 1; j < len(mPixels); j++ {
			if mPixels[j].MergedIdx != -1 {
				continue
			}
			dist := math.Hypot(mPixels[i].Px-mPixels[j].Px, mPixels[i].Py-mPixels[j].Py)
			if dist < 2.0*radiusPx {
				// Сливаем
				cluster = append(cluster, mPixels[j])
				mPixels[j].MergedIdx = i // значит, слит к кластеру i
			}
		}

		// Усредняем данные кластера
		var sumLat, sumLon, sumDose, sumCount float64
		var sumAlt, sumTemp, sumHum float64
		var altCount, tempCount, humCount int
		var latestDate int64
		detector := ""
		radiation := ""
		deviceName := ""
		for _, c := range cluster {
			sumLat += c.Marker.Lat
			sumLon += c.Marker.Lon
			sumDose += c.Marker.DoseRate
			sumCount += c.Marker.CountRate
			if c.Marker.AltitudeValid {
				sumAlt += c.Marker.Altitude
				altCount++
			}
			if c.Marker.TemperatureValid {
				sumTemp += c.Marker.Temperature
				tempCount++
			}
			if c.Marker.HumidityValid {
				sumHum += c.Marker.Humidity
				humCount++
			}
			if detector == "" && c.Marker.Detector != "" {
				detector = c.Marker.Detector
			}
			if radiation == "" && c.Marker.Radiation != "" {
				radiation = c.Marker.Radiation
			}
			if deviceName == "" && c.Marker.DeviceName != "" {
				deviceName = c.Marker.DeviceName
			}
			// возьмём дату последнего
			if c.Marker.Date > latestDate {
				latestDate = c.Marker.Date
			}
		}
		n := float64(len(cluster))
		avgLat := sumLat / n
		avgLon := sumLon / n
		avgDose := sumDose / n
		avgCount := sumCount / n

		var sumSpeed float64
		for _, c := range cluster {
			sumSpeed += c.Marker.Speed
		}
		avgSpeed := sumSpeed / n

		var altitude float64
		var temp float64
		var hum float64
		var altValid bool
		var tempValid bool
		var humValid bool
		if altCount > 0 {
			altitude = sumAlt / float64(altCount)
			altValid = true
		}
		if tempCount > 0 {
			temp = sumTemp / float64(tempCount)
			tempValid = true
		}
		if humCount > 0 {
			hum = sumHum / float64(humCount)
			humValid = true
		}

		// Создаём новый слитый маркер
		newMarker := database.Marker{
			Lat:              avgLat,
			Lon:              avgLon,
			DoseRate:         avgDose,
			CountRate:        avgCount,
			Altitude:         altitude,
			Temperature:      temp,
			Humidity:         hum,
			Detector:         detector,
			Radiation:        radiation,
			DeviceName:       deviceName,
			Date:             latestDate,
			Speed:            avgSpeed,
			Zoom:             zoom,
			TrackID:          cluster[0].Marker.TrackID, // берем хотя бы у первого
			AltitudeValid:    altValid,
			TemperatureValid: tempValid,
			HumidityValid:    humValid,
		}
		result = append(result, newMarker)
	}

	return result
}

// pickIdentityProbe returns up to 'limit' evenly spaced, non-zero markers
// to cheaply "probe" the DB for an existing track. This avoids thousands
// of random point-lookups on huge tables.
// • No mutexes: pure functional slice logic.
// • Streaming friendly: does not allocate more than needed.
func pickIdentityProbe(src []database.Marker, limit int) []database.Marker {
	if limit <= 0 || len(src) == 0 {
		return nil
	}
	// 1) filter out zero-dose points (they are common and uninformative)
	tmp := make([]database.Marker, 0, min(len(src), limit*2))
	for _, m := range src {
		if m.DoseRate != 0 || m.CountRate != 0 {
			tmp = append(tmp, m)
		}
	}
	if len(tmp) == 0 {
		// fall back to original src if everything was zero
		tmp = src
	}
	// 2) take evenly spaced sample up to 'limit'
	n := len(tmp)
	if n <= limit {
		out := make([]database.Marker, n)
		copy(out, tmp)
		return out
	}
	out := make([]database.Marker, 0, limit)
	stride := n / limit
	if stride <= 0 {
		stride = 1
	}
	for i := 0; i < n && len(out) < limit; i += stride {
		out = append(out, tmp[i])
	}
	return out
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// calculateSpeedForMarkers owns the slice. Confirmed orbits use their own
// speed model. For other tracks, reported high speeds survive the sanity
// limit applied to GPS-derived aircraft speeds.
func calculateSpeedForMarkers(markers []database.Marker) []database.Marker {
	if len(markers) == 0 {
		return markers
	}
	if orbit.Confirmed(markers[0].TrackID, markers) {
		orbit.Calculate(markers)
		return markers
	}
	return calculateTerrestrialSpeed(markers)
}

func calculateTerrestrialSpeed(markers []database.Marker) []database.Marker {
	// 1) Chronological order to keep Δt positive and stable.
	sort.Slice(markers, func(i, j int) bool { return markers[i].Date < markers[j].Date })

	// 2) Decide the epoch units once per track:
	//    ~1e9 → seconds (Unix s), ~1e12 → milliseconds (Unix ms).
	//    Check both ends to be safe with mixed sources.
	scale := 1.0 // seconds by default
	if markers[0].Date > 1_000_000_000_000 || markers[len(markers)-1].Date > 1_000_000_000_000 {
		scale = 1000.0 // timestamps are in ms → convert Δt to seconds
	}

	// helper to get Δt in seconds
	dtSec := func(prev, curr int64) float64 {
		if curr <= prev {
			return 0
		}
		return float64(curr-prev) / scale
	}

	const maxSpeed = database.MaxAircraftSpeed // Sanity cap for coordinate-derived aircraft speeds.

	// 3) Recompute pairwise speeds from distance / Δt.
	for index := range markers {
		marker := &markers[index]
		if speed := recordedSpaceSpeed(*marker, environment.Value(marker.Original)); speed > 0 {
			marker.Speed = speed
		}
	}
	for i := 1; i < len(markers); i++ {
		if database.AboveAircraftSpeed(markers[i].Speed) {
			continue
		}
		dt := dtSec(markers[i-1].Date, markers[i].Date)
		if dt <= 0 {
			continue // duplicate or invalid timestamp
		}
		dist := haversineDistance(
			markers[i-1].Lat, markers[i-1].Lon,
			markers[i].Lat, markers[i].Lon,
		)
		v := dist / dt // m/s
		if v >= 0 && v <= maxSpeed {
			markers[i].Speed = v
		} else {
			// Leave zero if insane (spikes/outliers)
			markers[i].Speed = 0
		}
	}

	// 4) Seed the very first point if needed.
	if len(markers) > 1 && markers[0].Speed == 0 && !database.AboveAircraftSpeed(markers[1].Speed) {
		markers[0].Speed = markers[1].Speed
	}

	// 5) Fill zero-speed gaps by borrowing from neighbours.
	lastWithSpeed := -1
	for i := 0; i < len(markers); {
		if markers[i].Speed > 0 {
			lastWithSpeed = i
			i++
			continue
		}
		// zero-run [gapStart..gapEnd]
		gapStart := i
		for i < len(markers) && markers[i].Speed == 0 {
			i++
		}
		gapEnd := i - 1

		// right anchor (if any)
		nextWithSpeed := -1
		if i < len(markers) && markers[i].Speed > 0 {
			nextWithSpeed = i
		}

		var fill float64
		switch {
		case lastWithSpeed != -1 && nextWithSpeed != -1:
			// Prefer average speed derived from anchors distance/time.
			dt := dtSec(markers[lastWithSpeed].Date, markers[nextWithSpeed].Date)
			if dt > 0 {
				dist := haversineDistance(
					markers[lastWithSpeed].Lat, markers[lastWithSpeed].Lon,
					markers[nextWithSpeed].Lat, markers[nextWithSpeed].Lon,
				)
				fill = dist / dt
			}
		case lastWithSpeed != -1:
			fill = markers[lastWithSpeed].Speed
		case nextWithSpeed != -1:
			fill = markers[nextWithSpeed].Speed
		}

		if fill > 0 && fill <= maxSpeed {
			for j := gapStart; j <= gapEnd; j++ {
				markers[j].Speed = fill
			}
		}
	}

	// 6) Global fallback: if anything is still zero, use total distance / total time.
	needFallback := false
	for _, m := range markers {
		if m.Speed == 0 {
			needFallback = true
			break
		}
	}
	if needFallback && len(markers) >= 2 {
		totalDt := dtSec(markers[0].Date, markers[len(markers)-1].Date)
		if totalDt > 0 {
			dist := haversineDistance(
				markers[0].Lat, markers[0].Lon,
				markers[len(markers)-1].Lat, markers[len(markers)-1].Lon,
			)
			v := dist / totalDt
			if v >= 0 && v <= maxSpeed {
				for k := range markers {
					if markers[k].Speed == 0 {
						markers[k].Speed = v
					}
				}
			}
		}
	}

	return markers
}

func haversineDistance(lat1, lon1, lat2, lon2 float64) float64 {
	const R = 6371000
	phi1, phi2 := lat1*math.Pi/180, lat2*math.Pi/180
	dPhi, dLambda := (lat2-lat1)*math.Pi/180, (lon2-lon1)*math.Pi/180
	a := math.Sin(dPhi/2)*math.Sin(dPhi/2) + math.Cos(phi1)*math.Cos(phi2)*math.Sin(dLambda/2)*math.Sin(dLambda/2)
	return 2 * R * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))
}

func radiusForZoom(zoom int) float64 {
	// линейная шкала: z=20 → 10 px, z=10 → 5 px, z=5 → 2.5 px …
	return markerRadiusPx * float64(zoom) / 20.0
}

// precomputeMarkersForAllZoomLevels создаёт агрегаты для z=1…20
// Параллельно: для каждого зума — своя goroutine, сбор через канал.
func precomputeMarkersForAllZoomLevels(src []database.Marker) []database.Marker {
	type job struct {
		z   int
		out []database.Marker
	}
	ch := make(chan job, 20)

	for z := 1; z <= 20; z++ {
		go func(zoom int) {
			merged := fastMergeMarkersByZoom(src, zoom, radiusForZoom(zoom))
			ch <- job{z: zoom, out: merged}
		}(z)
	}

	var res []database.Marker
	for i := 0; i < 20; i++ {
		res = append(res, (<-ch).out...)
	}
	return res
}

const markerZoomRebuildMaintenanceTask = "marker_zoom_rebuild_high_dose_v2"

func startMarkerZoomRebuildAsync(ctx context.Context, db *database.Database, dbType string, logf func(string, ...any)) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		if err := rebuildMarkerZoomAggregates(ctx, db, dbType, logf); err != nil {
			if logf != nil {
				logf("marker zoom rebuild failed: %v", err)
			}
		}
	}()
	return done
}

func rebuildMarkerZoomAggregates(ctx context.Context, db *database.Database, dbType string, logf func(string, ...any)) error {
	if db == nil {
		return nil
	}
	if logf == nil {
		logf = func(string, ...any) {}
	}
	if ctx == nil {
		ctx = context.Background()
	}

	if status, ok, err := db.GetMaintenanceState(ctx, dbType, markerZoomRebuildMaintenanceTask); err != nil {
		logf("marker zoom rebuild state read failed: %v", err)
	} else if ok && status == "done" {
		logf("marker zoom rebuild already done; skipping.")
		return nil
	}

	if err := db.SetMaintenanceState(ctx, dbType, markerZoomRebuildMaintenanceTask, "running", "rebuilding high-dose zoom aggregates"); err != nil {
		logf("marker zoom rebuild state update failed: %v", err)
	}

	started := time.Now()
	summaries, errs := db.StreamTrackSummaries(ctx, "", 0, dbType)
	processed := 0
	for summary := range summaries {
		if err := observeContext(ctx); err != nil {
			_ = db.SetMaintenanceState(ctx, dbType, markerZoomRebuildMaintenanceTask, "failed", err.Error())
			return err
		}
		rawMarkers, err := loadRawMarkersForZoomRebuild(ctx, db, dbType, summary.TrackID)
		if err != nil {
			_ = db.SetMaintenanceState(ctx, dbType, markerZoomRebuildMaintenanceTask, "failed", err.Error())
			return err
		}
		if len(rawMarkers) == 0 {
			continue
		}
		aggregates := precomputeMarkersForAllZoomLevels(rawMarkers)
		if err := db.ReplaceTrackLayers(ctx, summary.TrackID, rawMarkers, nil, aggregates); err != nil {
			_ = db.SetMaintenanceState(ctx, dbType, markerZoomRebuildMaintenanceTask, "failed", err.Error())
			return err
		}
		processed++
		if processed == 1 || processed%50 == 0 {
			logf("marker zoom rebuild: %d tracks processed in %s", processed, time.Since(started).Truncate(time.Second))
		}
	}
	if err := <-errs; err != nil {
		_ = db.SetMaintenanceState(ctx, dbType, markerZoomRebuildMaintenanceTask, "failed", err.Error())
		return err
	}
	message := fmt.Sprintf("rebuilt %d tracks in %s", processed, time.Since(started).Truncate(time.Second))
	if err := db.SetMaintenanceState(ctx, dbType, markerZoomRebuildMaintenanceTask, "done", message); err != nil {
		logf("marker zoom rebuild state update failed: %v", err)
	}
	logf("marker zoom rebuild complete: %s", message)
	return nil
}

func loadRawMarkersForZoomRebuild(ctx context.Context, db *database.Database, dbType, trackID string) ([]database.Marker, error) {
	markersCh, errCh := db.StreamRawMarkersByTrackID(ctx, trackID, dbType)
	markers := make([]database.Marker, 0, 1024)
	for marker := range markersCh {
		marker.Zoom = 0
		markers = append(markers, marker)
	}
	if err := <-errCh; err != nil {
		return nil, err
	}
	return markers, nil
}

// =====================
// Транслейт
// =====================
var translations map[string]map[string]string
var preparedMapTranslations map[string]template.JS

func loadTranslations(fs embed.FS, dirname string) {
	entries, err := fs.ReadDir(dirname)
	if err != nil {
		log.Fatalf("Error opening translation directory: %v", err)
	}

	translations = make(map[string]map[string]string, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || path.Ext(entry.Name()) != ".json" {
			continue
		}
		data, err := fs.ReadFile(path.Join(dirname, entry.Name()))
		if err != nil {
			log.Fatalf("Error reading translation file %s: %v", entry.Name(), err)
		}
		dictionary := make(map[string]string)
		if err := json.Unmarshal(data, &dictionary); err != nil {
			log.Fatalf("Error decoding translation file %s: %v", entry.Name(), err)
		}
		lang := strings.TrimSuffix(entry.Name(), path.Ext(entry.Name()))
		translations[lang] = dictionary
	}
	preparedMapTranslations = make(map[string]template.JS, len(translations))
	for language := range translations {
		encoded, err := marshalTemplateJS(translationsForLanguage(language))
		if err != nil {
			log.Fatalf("Encode map translations: %v", err)
		}
		preparedMapTranslations[language] = encoded
	}
}

func lookupTranslation(lang, key string) string {
	if byLanguage, ok := translations[lang]; ok {
		if val, ok := byLanguage[key]; ok {
			return val
		}
	}
	if byLanguage, ok := translations["en"]; ok {
		return byLanguage[key]
	}
	return key
}

func getPreferredLanguage(r *http.Request) string {
	langHeader := r.Header.Get("Accept-Language")
	if langHeader == "" {
		return "en"
	}

	// Supported UI languages. Translation strings live in public_html/translations/<lang>.json.
	supported := map[string]struct{}{
		"en": {}, "zh": {}, "es": {}, "hi": {}, "ar": {}, "fr": {}, "ru": {}, "pt": {}, "de": {}, "ja": {}, "tr": {}, "it": {},
		"ko": {}, "pl": {}, "uk": {}, "mn": {}, "kk": {}, "tg": {}, "ky": {}, "tk": {}, "ur": {}, "ps": {}, "uz": {},
		"no": {}, "fi": {}, "ka": {}, "sv": {}, "he": {}, "nl": {}, "el": {}, "hu": {}, "cs": {}, "sk": {}, "ro": {}, "th": {}, "vi": {},
		"id": {}, "ms": {}, "bg": {}, "lt": {}, "et": {}, "lv": {}, "sl": {}, "da": {}, "fa": {}, "af": {}, "mg": {}, "ny": {}, "ha": {},
	}

	aliases := map[string]string{
		"iw":    "he",
		"in":    "id",
		"nb":    "no",
		"nn":    "no",
		"zh-cn": "zh", "zh-sg": "zh", "zh-hans": "zh",
		"zh-tw": "zh", "zh-hk": "zh", "zh-hant": "zh",
		"pt-br": "pt", "pt-pt": "pt",
	}

	type languageRange struct {
		code  string
		q     float64
		order int
	}

	var ranges []languageRange
	for order, raw := range strings.Split(langHeader, ",") {
		parts := strings.Split(raw, ";")
		code := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(parts[0]), "_", "-"))
		if code == "" {
			continue
		}

		q := 1.0
		valid := true
		for _, param := range parts[1:] {
			param = strings.TrimSpace(param)
			if len(param) < 2 || !strings.EqualFold(strings.TrimSpace(strings.SplitN(param, "=", 2)[0]), "q") {
				continue
			}
			kv := strings.SplitN(param, "=", 2)
			if len(kv) != 2 {
				valid = false
				break
			}
			parsed, err := strconv.ParseFloat(strings.TrimSpace(kv[1]), 64)
			if err != nil || parsed < 0 || parsed > 1 {
				valid = false
				break
			}
			q = parsed
		}
		if !valid || q == 0 {
			continue
		}
		ranges = append(ranges, languageRange{code: code, q: q, order: order})
	}

	sort.SliceStable(ranges, func(i, j int) bool {
		if ranges[i].q == ranges[j].q {
			return ranges[i].order < ranges[j].order
		}
		return ranges[i].q > ranges[j].q
	})

	for _, candidate := range ranges {
		if candidate.code == "*" {
			return "en"
		}

		base := candidate.code
		if i := strings.Index(base, "-"); i != -1 {
			base = base[:i]
		}
		if alias, ok := aliases[candidate.code]; ok {
			base = alias
		} else if alias, ok := aliases[base]; ok {
			base = alias
		}
		if _, ok := supported[base]; ok {
			return base
		}
	}

	return "en"
}

// translationsForLanguage returns only the fallback English dictionary and the
// selected locale. This keeps per-request HTML payloads small as locale coverage grows.
func translationsForLanguage(lang string) map[string]map[string]string {
	selected := make(map[string]map[string]string, 2)
	if english, ok := translations["en"]; ok {
		selected["en"] = english
	}
	if lang != "en" {
		if localized, ok := translations[lang]; ok {
			selected[lang] = localized
		}
	}
	return selected
}

// =====================
// Парсинг файлов
// =====================
func parseFloat(value string) float64 {
	parsedValue, _ := strconv.ParseFloat(value, 64)
	return parsedValue
}

func getTimeZoneByLongitude(lon float64) *time.Location {
	switch {
	case lon >= -10 && lon <= 0:
		loc, _ := time.LoadLocation("Europe/London")
		return loc
	case lon > 0 && lon <= 15:
		loc, _ := time.LoadLocation("Europe/Berlin")
		return loc
	case lon > 15 && lon <= 30:
		loc, _ := time.LoadLocation("Europe/Kiev")
		return loc
	case lon > 30 && lon <= 45:
		loc, _ := time.LoadLocation("Europe/Moscow")
		return loc
	case lon > 45 && lon <= 60:
		loc, _ := time.LoadLocation("Asia/Yekaterinburg")
		return loc
	case lon > 60 && lon <= 90:
		loc, _ := time.LoadLocation("Asia/Novosibirsk")
		return loc
	case lon > 90 && lon <= 120:
		loc, _ := time.LoadLocation("Asia/Irkutsk")
		return loc
	case lon > 120 && lon <= 135:
		loc, _ := time.LoadLocation("Asia/Yakutsk")
		return loc
	case lon > 135 && lon <= 180:
		loc, _ := time.LoadLocation("Asia/Vladivostok")
		return loc

	case lon >= -180 && lon < -150:
		loc, _ := time.LoadLocation("America/Anchorage")
		return loc
	case lon >= -150 && lon < -120:
		loc, _ := time.LoadLocation("America/Los_Angeles")
		return loc
	case lon >= -120 && lon < -90:
		loc, _ := time.LoadLocation("America/Denver")
		return loc
	case lon >= -90 && lon < -60:
		loc, _ := time.LoadLocation("America/Chicago")
		return loc
	case lon >= -60 && lon < -30:
		loc, _ := time.LoadLocation("America/New_York")
		return loc
	case lon >= -30 && lon < 0:
		loc, _ := time.LoadLocation("America/Halifax")
		return loc

	case lon >= 60 && lon < 75:
		loc, _ := time.LoadLocation("Asia/Karachi")
		return loc
	case lon >= 75 && lon < 90:
		loc, _ := time.LoadLocation("Asia/Kolkata")
		return loc
	case lon >= 90 && lon < 105:
		loc, _ := time.LoadLocation("Asia/Dhaka")
		return loc
	case lon >= 105 && lon < 120:
		loc, _ := time.LoadLocation("Asia/Bangkok")
		return loc
	case lon >= 120 && lon < 135:
		loc, _ := time.LoadLocation("Asia/Shanghai")
		return loc
	case lon >= 135 && lon < 150:
		loc, _ := time.LoadLocation("Asia/Tokyo")
		return loc
	case lon >= 150 && lon <= 180:
		loc, _ := time.LoadLocation("Australia/Sydney")
		return loc

	default:
		loc, _ := time.LoadLocation("UTC")
		return loc
	}
}

// -----------------------------------------------------------------------------
// extractDoseRate — extracts the dose rate from an arbitrary text fragment.
//
//   - «12.3 µR/h»  → 0.123 µSv/h      (1 µR/h ≈ 0.01 µSv/h, legacy iPhone dump)
//   - «0.136 uSv/h»→ 0.136 µSv/h      (Safecast)
//   - «0.29 мкЗв/ч»→ 0.29  µSv/h      (Radiacode-101 Android, RU locale)
//
// -----------------------------------------------------------------------------
func extractDoseRate(s string) float64 {
	// block: legacy µR/h → µSv/h
	reMicroRh := regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*µ?R/h`)
	if m := reMicroRh.FindStringSubmatch(s); len(m) > 0 {
		return parseFloat(m[1]) / 100.0 // convert µR/h → µSv/h
	}

	// block: standard uSv/h (Safecast, iPhone)
	reMicroSv := regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*uSv/h`)
	if m := reMicroSv.FindStringSubmatch(s); len(m) > 0 {
		return parseFloat(m[1]) // already in µSv/h
	}

	// block: russian «мкЗв/ч» (μSv/h in Cyrillic)
	reRuMicroSv := regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*мк?з?в/ч`)
	if m := reRuMicroSv.FindStringSubmatch(s); len(m) > 0 {
		return parseFloat(m[1]) // already in µSv/h
	}
	return 0
}

// -----------------------------------------------------------------------------
// extractCountRate — searches for count rate and normalises it to cps.
//
//   - «24 cps»      → 24
//   - «1500 CPM»    → 25  (1 min → sec)
//   - «24.7 имп/c»  → 24.7 (Radiacode-101 Android, RU locale)
//
// -----------------------------------------------------------------------------
func extractCountRate(s string) float64 {
	// block: cps (all locales)
	reCPS := regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*cps`)
	if m := reCPS.FindStringSubmatch(s); len(m) > 0 {
		return parseFloat(m[1])
	}

	// block: CPM (Safecast CSV)
	reCPM := regexp.MustCompile(`(?i)CPM\s*Value\s*=\s*(\d+(?:\.\d+)?)`)
	if m := reCPM.FindStringSubmatch(s); len(m) > 0 {
		return parseFloat(m[1]) / 60.0 // 1 minute → seconds
	}

	// block: russian «имп/с» or «имп/c» (cyrillic / latin 'c')
	reRU := regexp.MustCompile(`(?i)(\d+(?:\.\d+)?)\s*имп\s*/\s*[cс]`)
	if m := reRU.FindStringSubmatch(s); len(m) > 0 {
		return parseFloat(m[1])
	}
	return 0
}

// -----------------------------------------------------------------------------
// parseDate — recognises three date formats:
//
//   - «May 23, 2012 04:10:08»      (old .rctrk / AtomFast KML)
//   - «2012/05/23 04:10:08»        (Safecast)
//   - «26 июл 2025 11:29:54»       (Radiacode-101 Android, RU locale)
//
// loc — time-zone calculated from longitude (nil → UTC).
// -----------------------------------------------------------------------------
func parseDate(s string, loc *time.Location) int64 {
	if loc == nil {
		loc = time.UTC
	}

	// block: English «Jan 2, 2006 …»
	if m := regexp.MustCompile(`([A-Za-z]{3} \d{1,2}, \d{4} \d{2}:\d{2}:\d{2})`).FindStringSubmatch(s); len(m) > 0 {
		const layout = "Jan 2, 2006 15:04:05"
		if t, err := time.ParseInLocation(layout, m[1], loc); err == nil {
			return t.Unix()
		}
	}

	// block: ISO-ish «2006/01/02 …»
	if m := regexp.MustCompile(`(\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2})`).FindStringSubmatch(s); len(m) > 0 {
		const layout = "2006/01/02 15:04:05"
		if t, err := time.ParseInLocation(layout, m[1], loc); err == nil {
			return t.Unix()
		}
	}

	// block: Russian «02 янв 2006 …»
	reRu := regexp.MustCompile(`(\d{1,2})\s+([А-Яа-я]{3})\s+(\d{4})\s+(\d{2}:\d{2}:\d{2})`)
	if m := reRu.FindStringSubmatch(s); len(m) > 0 {
		// map short russian month → number
		ruMon := map[string]string{
			"янв": "01", "фев": "02", "мар": "03", "апр": "04",
			"май": "05", "июн": "06", "июл": "07", "авг": "08",
			"сен": "09", "окт": "10", "ноя": "11", "дек": "12",
		}
		monNum, ok := ruMon[strings.ToLower(m[2])]
		if !ok {
			return 0
		}

		// build ISO-like string and parse
		dateStr := fmt.Sprintf("%s-%s-%02s %s", m[3], monNum, m[1], m[4])
		if t, err := time.ParseInLocation("2006-01-02 15:04:05", dateStr, loc); err == nil {
			return t.Unix()
		}
	}
	return 0
}

// =====================================================================================
// parseGPX.go — потоковый парсер GPX 1.1 (AtomSwift)
// =====================================================================================
//
// Формат AtomSwift:
//
//	<trkpt lat="…" lon="…">
//	  <time>2025-04-19T14:57:46Z</time>
//	  …
//	  <extensions>
//	    <atom:marker>
//	       <atom:doserate>0.018526316</atom:doserate>  <!-- µSv/h -->
//	       <atom:cp2s>1.0</atom:cp2s>                   <!-- counts / 2 s -->
//	       <atom:speed>0.41898388</atom:speed>          <!-- m/s -->
//	    </atom:marker>
//	  </extensions>
//
// Все интересующие поля находятся внутри <trkpt>.  Парсим потоково без
// дополнительного выделения памяти, никаких mutex – только канал результатов
// внутри ф-ции (go-routine → main goroutine).
//
// =====================================================================================
// parseGPX (stream) — token-driven GPX 1.1 parser (AtomSwift).
// Uses xml.Decoder directly on io.Reader, so we do *zero* extra allocations.
// =====================================================================================
func parseGPX(trackID string, r io.ReadSeeker) ([]database.Marker, error) {
	markers, err := radeximport.ParseGPX(r)
	if !errors.Is(err, radeximport.ErrNotRadexGPX) {
		return markers, err
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	return parseStandardGPX(trackID, r)
}

func parseStandardGPX(trackID string, r io.Reader) ([]database.Marker, error) {
	logT(trackID, "GPX", "parser start (stream)")

	type result struct {
		marker database.Marker
		err    error
	}

	out := make(chan result)
	go func() { // parser goroutine
		defer close(out)

		dec := xml.NewDecoder(r)
		var (
			inTrkpt       bool
			lat, lon      float64
			tUnix, doseSv float64
			count, speed  float64
			original      *environment.Original
		)

		for {
			tok, err := dec.Token()
			if err == io.EOF {
				return
			}
			if err != nil {
				out <- result{err: fmt.Errorf("XML decode: %w", err)}
				return
			}

			switch el := tok.(type) {
			case xml.StartElement:
				switch el.Name.Local {
				case "trkpt":
					inTrkpt = true
					original = &environment.Original{Format: "gpx"}
					lat, lon, tUnix, doseSv, count, speed = 0, 0, 0, 0, 0, 0
					for _, a := range el.Attr {
						if a.Name.Local == "lat" {
							lat = parseFloat(a.Value)
						} else if a.Name.Local == "lon" {
							lon = parseFloat(a.Value)
						}
					}
				case "ele", "geoidheight", "fix", "sat", "hdop", "vdop", "atemp", "temp", "humidity", "pressure", "deviceid", "horizontalaccuracy", "verticalaccuracy", "counts", "integrationtime":
					if inTrkpt {
						var raw string
						if err := dec.DecodeElement(&raw, &el); err != nil {
							out <- result{err: err}
							return
						}
						setOriginalField(original, el.Name.Local, raw)
					}
				case "time":
					if inTrkpt {
						var ts string
						_ = dec.DecodeElement(&ts, &el)
						if tt, err := time.Parse(time.RFC3339, ts); err == nil {
							tUnix = float64(tt.Unix())
						}
					}
				case "doserate":
					if inTrkpt {
						var s string
						_ = dec.DecodeElement(&s, &el)
						doseSv = parseFloat(s)
					}
				case "cp2s":
					if inTrkpt {
						var s string
						_ = dec.DecodeElement(&s, &el)
						original.Counts = environment.Number(s)
						seconds := 2.0
						original.Integration = &seconds
						count = parseFloat(s) / seconds
					}
				case "speed":
					if inTrkpt {
						var s string
						_ = dec.DecodeElement(&s, &el)
						speed = parseFloat(s)
						original.Speed = environment.Number(s)
					}
				}
			case xml.EndElement:
				if el.Name.Local == "trkpt" && inTrkpt {
					inTrkpt = false
					if doseSv == 0 && count == 0 && environment.CPS(*original) == nil {
						continue
					}
					out <- result{marker: database.Marker{
						Original:  original,
						Lat:       lat,
						Lon:       lon,
						Date:      int64(tUnix),
						DoseRate:  doseSv,
						CountRate: count,
						Speed:     speed,
					}}
				}
			}
		}
	}()

	var markers []database.Marker
	for r := range out {
		if r.err != nil {
			logT(trackID, "GPX", "✖ %v", r.err)
			return nil, r.err
		}
		markers = append(markers, r.marker)
	}
	logT(trackID, "GPX", "parser done, parsed=%d markers", len(markers))
	if len(markers) == 0 {
		return nil, fmt.Errorf("no <trkpt> with numeric data found")
	}
	return markers, nil
}

// parseKML (stream) — SAX-style KML parser with *constant* time-zone
// for the whole file.  Fixes wrong speeds on tracks that cross
// several time-zones (e.g. airplanes).
func parseKML(trackID string, r io.Reader) ([]database.Marker, error) {
	logT(trackID, "KML", "parser start (stream)")

	dec := xml.NewDecoder(r)
	safecastExport := false
	safecastDates := make(map[int]int64)

	var (
		inPlacemark  bool
		lat, lon     float64
		name, desc   string
		styleURL     string
		markers      []database.Marker
		tz           *time.Location // ← NEW: chosen once
		original     *environment.Original
		altitudeMode string
		inPoint      bool
		tzLocked     bool // ←   and then locked
	)

	for {
		tok, err := dec.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("XML decode: %v", err)
		}

		switch el := tok.(type) {
		case xml.StartElement:
			switch el.Name.Local {
			case "Placemark":
				inPlacemark, lat, lon, name, desc = true, 0, 0, "", ""
				styleURL = ""
				original = &environment.Original{Format: "kml"}
				altitudeMode = ""
				inPoint = false
			case "name":
				if inPlacemark {
					_ = dec.DecodeElement(&name, &el)
				}
			case "description":
				if inPlacemark {
					_ = dec.DecodeElement(&desc, &el)
				}
			case "styleUrl":
				if inPlacemark {
					_ = dec.DecodeElement(&styleURL, &el)
				}
			case "href":
				if !inPlacemark {
					var href string
					if err := dec.DecodeElement(&href, &el); err != nil {
						return nil, err
					}
					safecastExport = safecastExport || strings.HasPrefix(strings.TrimSpace(href), "https://api.safecast.org/kml/")
				}
			case "Point":
				inPoint = inPlacemark
			case "altitudeMode":
				if inPoint {
					if err := dec.DecodeElement(&altitudeMode, &el); err != nil {
						return nil, err
					}
				}
			case "Data", "SimpleData":
				if inPlacemark {
					var field struct {
						Value string `xml:"value"`
						Text  string `xml:",chardata"`
					}
					if err := dec.DecodeElement(&field, &el); err != nil {
						return nil, err
					}
					for _, attribute := range el.Attr {
						if attribute.Name.Local == "name" {
							setOriginalField(original, strings.ToLower(attribute.Value), strings.TrimSpace(field.Value+field.Text))
						}
					}
				}
			case "coordinates":
				if inPlacemark {
					var coord string
					_ = dec.DecodeElement(&coord, &el)
					parts := strings.Split(coord, ",")
					if len(parts) >= 2 {
						lon = parseFloat(parts[0])
						lat = parseFloat(parts[1])
						if inPoint && len(parts) == 3 && original.Altitude == nil {
							original.Altitude = environment.Number(parts[2])
						}
					}
					// ── выбираем TZ только *один раз* ─────────────
					if !tzLocked {
						tz = getTimeZoneByLongitude(lon)
						tzLocked = true
					}
				}
			}
		case xml.EndElement:
			if el.Name.Local == "Point" {
				inPoint = false
			}
			if el.Name.Local == "Placemark" && inPlacemark {
				if original.Datum == "" {
					switch strings.TrimSpace(altitudeMode) {
					case "absolute":
						original.Datum = "EGM96"
					case "relativeToGround":
						original.Datum = "AGL"
					}
				}
				inPlacemark = false
				if devicePoint, ok := parseRadexMPlacemark(styleURL, desc, lat, lon, tz); ok {
					markers = append(markers, devicePoint)
					continue
				}
				dose := extractDoseRate(name)
				if dose == 0 {
					dose = extractDoseRate(desc)
				}
				count := extractCountRate(desc)
				date := parseDate(desc, tz) // ← используем ЕДИНЫЙ TZ
				if dose == 0 && count == 0 {
					continue
				}
				if strings.HasPrefix(strings.TrimSpace(desc), "CPM Value =") && strings.HasSuffix(strings.TrimSpace(name), " uSv/h") {
					safecastDates[len(markers)] = parseDate(desc, time.UTC)
				}
				markers = append(markers, database.Marker{
					Original:  original,
					DoseRate:  dose,
					CountRate: count,
					Lat:       lat,
					Lon:       lon,
					Date:      date,
				})
			}
		}
	}

	if safecastExport {
		for index, date := range safecastDates {
			if date != 0 {
				markers[index].Date = date
				markers[index].Original.Source = "safecast-kml"
			}
		}
	}
	logT(trackID, "KML", "parser done, parsed=%d markers", len(markers))
	if len(markers) == 0 {
		return nil, fmt.Errorf("no valid <Placemark> with numeric data found")
	}
	return markers, nil
}

// RadexM KMZ uses numbered point styles and writes both dose units into the description.
var radexMPlacemark = regexp.MustCompile(`(?i)^([^\r\n]+)\r?\n([0-9.,]+)\s+(?:[µμu]sv/h|мкзв/ч)\r?\n[0-9.,]+\s+(?:[µμu]r/h|мкр/ч)\r?\n([0-9.,]+)\s+(?:cps|имп/[сc])$`)

func parseRadexMPlacemark(styleURL, description string, lat, lon float64, location *time.Location) (database.Marker, bool) {
	styleID, found := strings.CutPrefix(strings.TrimSpace(styleURL), "#F")
	if !found || !validRadexCoordinates(lat, lon) {
		return database.Marker{}, false
	}
	if _, err := strconv.Atoi(styleID); err != nil {
		return database.Marker{}, false
	}
	fields := radexMPlacemark.FindStringSubmatch(strings.TrimSpace(description))
	if fields == nil {
		return database.Marker{}, false
	}
	if location == nil {
		location = time.UTC
	}
	timestamp, err := time.ParseInLocation("2006-01-02 15:04:05", fields[1], location)
	dose := environment.Number(strings.ReplaceAll(fields[2], ",", "."))
	rate := environment.Number(strings.ReplaceAll(fields[3], ",", "."))
	if err != nil || dose == nil || rate == nil {
		return database.Marker{}, false
	}
	// The zero elevation in the exported coordinate triple is a placeholder.
	return database.Marker{
		Original:   &environment.Original{Format: "radexm-kml", Source: fields[1], CountRate: rate},
		DeviceName: "RADEX", DoseRate: *dose, DoseRateValid: true, CountRate: *rate,
		Lat: lat, Lon: lon, Date: timestamp.Unix(),
	}, true
}

// =====================================================================================
// parseTextRCTRK.go  — теперь принимает trackID
// =====================================================================================
func parseTextRCTRK(trackID string, data []byte) ([]database.Marker, error) {
	logT(trackID, "RCTRK", "text parser start")

	var markers []database.Marker
	lines := strings.Split(string(data), "\n")
	var deviceID *string
	deviceName := rctrkDeviceFamily
	if header := strings.Split(lines[0], "\t"); len(header) > 1 {
		deviceID = environment.Text(header[1])
		deviceName = rctrkDeviceLabel(header[1:2])
	}

	for idx, line := range lines {
		if idx == 0 || strings.HasPrefix(line, "Timestamp") || strings.TrimSpace(line) == "" {
			continue
		}

		fields := strings.Fields(line)
		if len(fields) < 8 {
			logT(trackID, "RCTRK", "skip line %d: insufficient fields (%d)", idx+1, len(fields))
			continue
		}

		tsStr := fields[1] + " " + fields[2]
		t, err := time.Parse("2006-01-02 15:04:05", tsStr)
		if err != nil {
			logT(trackID, "RCTRK", "skip line %d: time parse error: %v", idx+1, err)
			continue
		}

		lat, lon := parseFloat(fields[3]), parseFloat(fields[4])
		if (lat == 0 && lon == 0) || math.Abs(lat) > 90 || math.Abs(lon) > 180 {
			logT(trackID, "RCTRK", "skip line %d: invalid coords (%.6f,%.6f)", idx+1, lat, lon)
			continue
		}

		doseRaw, countRaw := parseFloat(fields[6]), parseFloat(fields[7])
		if doseRaw < 0 || countRaw < 0 {
			logT(trackID, "RCTRK", "skip line %d: negative dose/count", idx+1)
			continue
		}

		markers = append(markers, database.Marker{
			Original:   &environment.Original{Format: "rctrk-text", DeviceID: deviceID, HorizontalError: environment.Number(fields[5]), CountRate: environment.Number(fields[7])},
			DeviceName: deviceName,
			DoseRate:   doseRaw / 100.0,
			CountRate:  countRaw,
			Lat:        lat,
			Lon:        lon,
			Date:       t.Unix(),
		})
	}

	logT(trackID, "RCTRK", "text parser done, parsed=%d markers", len(markers))
	if len(markers) == 0 {
		return nil, errors.New("no valid text RCTRK measurements")
	}
	return markers, nil
}

// parseTrackCSV reads AtomSwift and RadexM exports without buffering the input file.
func parseTrackCSV(trackID string, r io.Reader) ([]database.Marker, error) {
	logT(trackID, "CSV", "parser start (stream)")

	br := bufio.NewReaderSize(r, 512*1024) // 512 KiB read-ahead buffer
	cr := csv.NewReader(br)
	cr.Comma = ';'
	cr.FieldsPerRecord = -1 // keep tolerant

	// skip header -----------------------------------------------------------
	header, err := cr.Read()
	if err != nil {
		return nil, fmt.Errorf("CSV header: %v", err)
	}
	if isRadexMCSVHeader(header) {
		return parseRadexMCSV(cr)
	}

	markers := make([]database.Marker, 0, 4096) // pre-allocate reasonable cap
	rowN := 1
	for {
		rec, err := cr.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			logT(trackID, "CSV", "row %d: %v", rowN+1, err)
			continue
		}
		rowN++

		if len(rec) < 7 {
			logT(trackID, "CSV", "skip row %d: insufficient fields (%d)", rowN, len(rec))
			continue
		}

		ts, err := strconv.ParseInt(strings.TrimSpace(rec[0]), 10, 64)
		if err != nil {
			logT(trackID, "CSV", "skip row %d: bad timestamp", rowN)
			continue
		}

		dose := parseFloat(rec[1]) // µSv/h
		lat := parseFloat(rec[2])
		lon := parseFloat(rec[3])
		speed := parseFloat(rec[5]) // m/s
		cps := parseFloat(rec[6])

		if (lat == 0 && lon == 0) || (dose == 0 && environment.Number(rec[6]) == nil) {
			continue
		}

		original := &environment.Original{Format: "atomswift-csv", CountRate: environment.Number(rec[6]), Speed: environment.Number(rec[5])}
		for column, label := range header {
			if column < len(rec) {
				setOriginalField(original, strings.ToLower(strings.TrimSpace(label)), rec[column])
			}
		}
		markers = append(markers, database.Marker{
			Original:  original,
			DoseRate:  dose,
			CountRate: cps,
			Lat:       lat,
			Lon:       lon,
			Date:      ts,
			Speed:     speed,
		})
	}

	if len(markers) == 0 {
		return nil, fmt.Errorf("no valid data rows found")
	}
	logT(trackID, "CSV", "parser done, parsed=%d markers", len(markers))
	return markers, nil
}

// RadexM CSV writes localized headings and the phone's clock without its offset.
func isRadexMCSVHeader(columns []string) bool {
	if len(columns) != 7 {
		return false
	}
	heading := strings.ToLower(strings.Join(columns, ";"))
	heading = strings.TrimPrefix(heading, "\ufeff")
	heading = strings.ReplaceAll(heading, "μ", "µ")
	return heading == "time;latitude;longitude;µsv/h;µr/h;cps;comment" ||
		heading == "время;широта;долгота;мкзв/ч;мкр/ч;имп/с;комментарий"
}

func parseRadexMCSV(reader *csv.Reader) ([]database.Marker, error) {
	var markers []database.Marker
	var location *time.Location
	for row := 2; ; row++ {
		record, err := reader.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("RadexM CSV row %d: %w", row, err)
		}
		if len(record) < 6 {
			continue
		}
		lat := environment.Number(strings.ReplaceAll(record[1], ",", "."))
		lon := environment.Number(strings.ReplaceAll(record[2], ",", "."))
		dose := environment.Number(strings.ReplaceAll(record[3], ",", "."))
		if lat == nil || lon == nil || !validRadexCoordinates(*lat, *lon) || dose == nil || *dose < 0 {
			continue
		}
		if location == nil {
			location = getTimeZoneByLongitude(*lon)
			if location == nil {
				location = time.UTC
			}
		}
		recordedTime := strings.TrimSpace(record[0])
		timestamp, err := time.ParseInLocation("02.01.2006 15:04", recordedTime, location)
		if err != nil {
			timestamp, err = time.ParseInLocation("02.01.2006 03:04 PM", recordedTime, location)
		}
		if err != nil {
			continue
		}
		original := &environment.Original{
			Format: "radexm-csv", Source: recordedTime,
			CountRate: environment.Number(strings.ReplaceAll(record[5], ",", ".")),
		}
		markers = append(markers, database.Marker{
			Original: original, DeviceName: "RADEX", DoseRate: *dose, DoseRateValid: true,
			CountRate: environment.Value(original.CountRate), Lat: *lat, Lon: *lon, Date: timestamp.Unix(),
		})
	}
	if len(markers) == 0 {
		return nil, errors.New("RadexM CSV contains no located measurements")
	}
	return markers, nil
}

func validRadexCoordinates(lat, lon float64) bool {
	return (lat != 0 || lon != 0) && math.Abs(lat) <= 90 && math.Abs(lon) <= 180
}

// processTrackCSVFile handles AtomSwift and RadexM track exports.
func processTrackCSVFile(
	file multipart.File,
	trackID string,
	db *database.Database,
	dbType string,
) (database.Bounds, string, error) {

	logT(trackID, "CSV", "▶ start (stream)")

	markers, err := parseTrackCSV(trackID, file)
	if err != nil {
		return database.Bounds{}, trackID, fmt.Errorf("parse CSV: %w", err)
	}
	logT(trackID, "CSV", "parsed %d markers", len(markers))

	bbox, trackID, err := processAndStoreMarkers(markers, trackID, db, dbType)
	if err != nil {
		return bbox, trackID, err
	}
	logT(trackID, "CSV", "✔ done")
	return bbox, trackID, nil
}

// processGPXFile handles plain *.gpx uploads in streaming mode.
func processGPXFile(
	file multipart.File,
	trackID string,
	db *database.Database,
	dbType string,
) (database.Bounds, string, error) {
	logT(trackID, "GPX", "▶ start (stream)")

	markers, err := parseGPX(trackID, file)
	if err != nil {
		return database.Bounds{}, trackID, fmt.Errorf("parse GPX: %w", err)
	}
	logT(trackID, "GPX", "parsed %d markers", len(markers))

	bbox, trackID, err := processAndStoreMarkers(markers, trackID, db, dbType)
	if err != nil {
		return bbox, trackID, err
	}

	logT(trackID, "GPX", "✔ done")
	return bbox, trackID, nil
}

// processKMLFile handles plain *.kml uploads in streaming mode.
func processKMLFile(
	file multipart.File,
	trackID string,
	db *database.Database,
	dbType string,
) (database.Bounds, string, error) {
	logT(trackID, "KML", "▶ start (stream)")

	markers, err := parseKML(trackID, file)
	if err != nil {
		return database.Bounds{}, trackID, fmt.Errorf("parse KML: %w", err)
	}
	logT(trackID, "KML", "parsed %d markers", len(markers))

	bbox, trackID, err := processAndStoreMarkers(markers, trackID, db, dbType)
	if err != nil {
		return bbox, trackID, err
	}
	logT(trackID, "KML", "✔ done")
	return bbox, trackID, nil
}

// processKMZFile handles *.kmz (ZIP archive with KML inside).
func processKMZFile(
	file multipart.File,
	trackID string,
	db *database.Database,
	dbType string,
) (database.Bounds, string, error) {

	logT(trackID, "KMZ", "▶ start")

	data, err := io.ReadAll(file)
	if err != nil {
		return database.Bounds{}, trackID, fmt.Errorf("read KMZ: %w", err)
	}

	zipR, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return database.Bounds{}, trackID, fmt.Errorf("open KMZ as ZIP: %w", err)
	}

	// accumulate bbox of *all* KML entries inside KMZ
	global := database.Bounds{MinLat: 90, MinLon: 180, MaxLat: -90, MaxLon: -180}

	for _, zf := range zipR.File {
		if filepath.Ext(zf.Name) != ".kml" {
			continue
		}

		kmlF, err := zf.Open()
		if err != nil {
			return global, trackID, fmt.Errorf("open %s: %w", zf.Name, err)
		}
		kmlMarkers, err := parseKML(trackID, kmlF)
		_ = kmlF.Close()
		if err != nil {
			return global, trackID, fmt.Errorf("parse %s: %w", zf.Name, err)
		}
		logT(trackID, "KMZ", "parsed %d markers from %q", len(kmlMarkers), zf.Name)

		bbox, trackID, err := processAndStoreMarkers(kmlMarkers, trackID, db, dbType)
		if err != nil {
			return global, trackID, err
		}

		// expand global bbox
		if bbox.MinLat < global.MinLat {
			global.MinLat = bbox.MinLat
		}
		if bbox.MaxLat > global.MaxLat {
			global.MaxLat = bbox.MaxLat
		}
		if bbox.MinLon < global.MinLon {
			global.MinLon = bbox.MinLon
		}
		if bbox.MaxLon > global.MaxLon {
			global.MaxLon = bbox.MaxLon
		}

		logT(trackID, "KMZ", "✔ done")
		return global, trackID, nil

	}

	logT(trackID, "KMZ", "✔ done")
	return global, trackID, nil
}

// -----------------------------------------------------------------------------
// RCTRK device helpers.
// -----------------------------------------------------------------------------

const rctrkDeviceFamily = "RadiaCode"

var rctrkDeviceModel = regexp.MustCompile(`(?i)^(?:radia[\s_-]*code|rc)[\s_-]*([0-9]{3}g?|zero)(?:$|[^[:alnum:]])`)

// rctrkDeviceLabel publishes the common model while keeping serials in original metadata.
func rctrkDeviceLabel(devices []string) string {
	var model string
	for _, raw := range devices {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		match := rctrkDeviceModel.FindStringSubmatch(raw)
		if match == nil {
			return rctrkDeviceFamily
		}
		detected := strings.ToUpper(match[1])
		if model != "" && model != detected {
			return rctrkDeviceFamily
		}
		model = detected
	}
	if model != "" {
		return "RC-" + model
	}
	return rctrkDeviceFamily
}

// applyDeviceNameToMarkers keeps the pipeline simple by stamping the label once.
func applyDeviceNameToMarkers(markers []database.Marker, deviceName string) {
	if deviceName == "" {
		return
	}
	for i := range markers {
		markers[i].DeviceName = deviceName
	}
}

// -----------------------------------------------------------------------------
// processRCTRKFile — принимает *.rctrk (Radiacode) в JSON- или текстовом виде.
// Поддерживает оба признака единиц: "sv" (новый Android) и "isSievert" (старый iOS).
// Если ни одного флага нет — считаем, что числа уже в µSv/h и конвертацию НЕ делаем.
// -----------------------------------------------------------------------------
func processRCTRKFile(
	file multipart.File,
	trackID string,
	db *database.Database,
	dbType string,
) (database.Bounds, string, error) {

	logT(trackID, "RCTRK", "▶ start")

	raw, err := io.ReadAll(file)
	if err != nil {
		return database.Bounds{}, trackID, fmt.Errorf("read RCTRK: %w", err)
	}

	// ---------- JSON ----------------------------------------------------------
	// По умолчанию оба флага TRUE ⇒ «единицы уже µSv/h».
	data := database.Data{
		IsSievert:       true,
		IsSievertLegacy: true,
	}

	if err := json.Unmarshal(raw, &data); err == nil && len(data.Markers) > 0 {
		logT(trackID, "RCTRK", "JSON detected, %d markers", len(data.Markers))

		// Выясняем, были ли в файле хоть какие-то флаги.
		// Для этого дешево парсим ключи верхнего уровня.
		var keys map[string]json.RawMessage
		_ = json.Unmarshal(raw, &keys) // ошибок игнорируем — структура уже распарсена

		_, hasSV := keys["sv"]
		_, hasOld := keys["isSievert"]

		flagPresent := hasSV || hasOld

		needConvert := flagPresent && (!data.IsSievert || !data.IsSievertLegacy)
		if needConvert {
			logT(trackID, "RCTRK", "µR/h detected → converting to µSv/h")
			data.Markers = convertRhToSv(data.Markers)
		}

		var telemetry struct {
			Markers []struct {
				Altitude    *float64 `json:"altitude"`
				Temperature *float64 `json:"temperature"`
				Humidity    *float64 `json:"humidity"`
				Pressure    *float64 `json:"pressure"`
				Accuracy    *float64 `json:"accuracy"`
				Counts      *float64 `json:"counts"`
				Integration *float64 `json:"integrationSeconds"`
				CountRate   *float64 `json:"countRate"`
				Speed       *float64 `json:"speed"`
			} `json:"markers"`
		}
		if err := json.Unmarshal(raw, &telemetry); err != nil {
			return database.Bounds{}, trackID, err
		}
		var deviceID *string
		if len(data.Devices) == 1 {
			deviceID = environment.Text(data.Devices[0])
		}
		for index, measurement := range telemetry.Markers {
			data.Markers[index].Original = &environment.Original{Format: "rctrk-json", DeviceID: deviceID, Altitude: measurement.Altitude, Temperature: measurement.Temperature, Humidity: measurement.Humidity, Pressure: measurement.Pressure, HorizontalError: measurement.Accuracy, Counts: measurement.Counts, Integration: measurement.Integration, CountRate: measurement.CountRate, Speed: measurement.Speed}
		}
		deviceName := rctrkDeviceLabel(data.Devices)
		logT(trackID, "RCTRK", "device name: %s", deviceName)
		for index := range data.Markers {
			marker := &data.Markers[index]
			if rctrkDeviceModel.MatchString(strings.TrimSpace(marker.DeviceName)) {
				marker.DeviceName = rctrkDeviceLabel([]string{marker.DeviceName})
			} else if rctrkDeviceModel.MatchString(strings.TrimSpace(marker.Detector)) {
				marker.DeviceName = rctrkDeviceLabel([]string{marker.Detector})
			} else {
				marker.DeviceName = deviceName
			}
		}

		bbox, storedTrackID, err := processAndStoreMarkers(data.Markers, trackID, db, dbType)
		if err != nil {
			return bbox, storedTrackID, err
		}
		// Fill missing labels after insert because ON CONFLICT can skip rows on duplicates.
		if err := db.FillMissingTrackDeviceName(context.Background(), storedTrackID, deviceName, dbType); err != nil {
			return bbox, storedTrackID, err
		}
		return bbox, storedTrackID, nil
	}

	// ---------- plain-text fallback ------------------------------------------
	markers, err := parseTextRCTRK(trackID, raw)
	if err != nil {
		return database.Bounds{}, trackID, fmt.Errorf("parse text RCTRK: %w", err)
	}
	logT(trackID, "RCTRK", "parsed %d markers (text)", len(markers))

	deviceName := markers[0].DeviceName
	bbox, storedTrackID, err := processAndStoreMarkers(markers, trackID, db, dbType)
	if err != nil {
		return bbox, storedTrackID, err
	}
	return bbox, storedTrackID, db.FillMissingTrackDeviceName(context.Background(), storedTrackID, deviceName, dbType)
}

// Limit the expanded data at both archive layers; images and other attachments
// are never extracted to disk or read into memory.
const zrctrkMaxBytes = 128 << 20

func readZRCTRKBytes(r io.Reader) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(r, zrctrkMaxBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > zrctrkMaxBytes {
		return nil, errors.New("ZRCTRK archive entry exceeds size limit")
	}
	return data, nil
}

func zrctrkEntry(data []byte, extension string) ([]byte, error) {
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	var entry *zip.File
	for _, file := range archive.File {
		if file.FileInfo().IsDir() || !strings.EqualFold(path.Ext(file.Name), extension) {
			continue
		}
		if entry != nil {
			return nil, fmt.Errorf("ZRCTRK contains multiple %s entries", extension)
		}
		entry = file
	}
	if entry == nil {
		return nil, fmt.Errorf("ZRCTRK is missing a %s entry", extension)
	}
	if entry.UncompressedSize64 > zrctrkMaxBytes {
		return nil, errors.New("ZRCTRK archive entry exceeds size limit")
	}
	reader, err := entry.Open()
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	return readZRCTRKBytes(reader)
}

func parseZRCTRK(r io.Reader) ([]database.Marker, error) {
	raw, err := readZRCTRKBytes(r)
	if err != nil {
		return nil, err
	}
	kmz, err := zrctrkEntry(raw, ".kmz")
	if err != nil {
		return nil, fmt.Errorf("open ZRCTRK: %w", err)
	}
	kml, err := zrctrkEntry(kmz, ".kml")
	if err != nil {
		return nil, fmt.Errorf("open embedded KMZ: %w", err)
	}
	return parseZRCTRKPoints(bytes.NewReader(kml))
}

var (
	zrctrkDose     = regexp.MustCompile(`(?i)([0-9]+(?:[.,][0-9]+)?)\s*(мкр/ч|[µμu]r/h|мкзв/ч|[µμu]sv/h)`)
	zrctrkCount    = regexp.MustCompile(`(?i)([0-9]+(?:[.,][0-9]+)?)\s*(?:cps|имп\s*/\s*[cс])`)
	zrctrkAccuracy = regexp.MustCompile(`(?i)(?:точность|accuracy)\s*:\s*(?:±|\+/-)?\s*([0-9]+(?:[.,][0-9]+)?)\s*(?:м|m)`)
)

func zrctrkNumber(raw string) *float64 {
	return environment.Number(strings.ReplaceAll(strings.TrimSpace(raw), ",", "."))
}

// The export contains local wall-clock timestamps unless a KML TimeStamp is
// supplied. Use the same fixed track timezone convention as the KML importer.
func parseZRCTRKPoints(r io.Reader) ([]database.Marker, error) {
	decoder := xml.NewDecoder(r)
	var markers []database.Marker
	var location *time.Location
	for {
		token, err := decoder.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		element, ok := token.(xml.StartElement)
		if !ok || element.Name.Local != "Placemark" {
			continue
		}
		var point struct {
			Description string `xml:"description"`
			When        string `xml:"TimeStamp>when"`
			Point       *struct {
				Coordinates  string `xml:"coordinates"`
				AltitudeMode string `xml:"altitudeMode"`
			} `xml:"Point"`
		}
		if err := decoder.DecodeElement(&point, &element); err != nil {
			return nil, err
		}
		if point.Point == nil {
			continue
		}
		coords := strings.Split(strings.TrimSpace(point.Point.Coordinates), ",")
		if len(coords) < 2 || len(coords) > 3 {
			return nil, errors.New("ZRCTRK: invalid point coordinates")
		}
		lon, lat := zrctrkNumber(coords[0]), zrctrkNumber(coords[1])
		if lon == nil || lat == nil || *lat < -90 || *lat > 90 || *lon < -180 || *lon > 180 {
			return nil, errors.New("ZRCTRK: invalid point coordinates")
		}
		if location == nil {
			location = getTimeZoneByLongitude(*lon)
			if location == nil {
				location = time.UTC
			}
		}
		doseFields := zrctrkDose.FindStringSubmatch(point.Description)
		countFields := zrctrkCount.FindStringSubmatch(point.Description)
		if doseFields == nil || countFields == nil {
			return nil, errors.New("ZRCTRK: point is missing dose or count rate")
		}
		dose, count := zrctrkNumber(doseFields[1]), zrctrkNumber(countFields[1])
		if dose == nil || count == nil {
			return nil, errors.New("ZRCTRK: invalid measurement")
		}
		doseSv := *dose
		unit := strings.ToLower(doseFields[2])
		if unit == "мкр/ч" || strings.HasSuffix(unit, "r/h") {
			doseSv /= 100
		}
		date := parseDate(point.Description, location)
		if point.When != "" {
			timestamp, err := time.Parse(time.RFC3339Nano, strings.TrimSpace(point.When))
			if err != nil {
				return nil, fmt.Errorf("ZRCTRK: invalid timestamp: %w", err)
			}
			date = timestamp.Unix()
		}
		if date == 0 {
			return nil, errors.New("ZRCTRK: point is missing a valid timestamp")
		}
		original := &environment.Original{Format: "zrctrk", CountRate: count}
		if len(coords) == 3 {
			original.Altitude = zrctrkNumber(coords[2])
			switch strings.TrimSpace(point.Point.AltitudeMode) {
			case "absolute":
				original.Datum = "EGM96"
			case "relativeToGround":
				original.Datum = "AGL"
			}
		}
		if fields := zrctrkAccuracy.FindStringSubmatch(point.Description); fields != nil {
			original.HorizontalError = zrctrkNumber(fields[1])
		}
		markers = append(markers, database.Marker{
			Original: original, DeviceName: rctrkDeviceFamily,
			Lat: *lat, Lon: *lon, Date: date,
			DoseRate: doseSv, DoseRateValid: true, CountRate: *count,
		})
	}
	if len(markers) == 0 {
		return nil, errors.New("ZRCTRK: no measurement points")
	}
	return markers, nil
}

func processZRCTRKFile(file multipart.File, trackID string, db *database.Database, dbType string) (database.Bounds, string, error) {
	markers, err := parseZRCTRK(file)
	if err != nil {
		return database.Bounds{}, trackID, fmt.Errorf("parse ZRCTRK: %w", err)
	}
	logT(trackID, "ZRCTRK", "parsed %d markers", len(markers))
	return processAndStoreMarkers(markers, trackID, db, dbType)
}

// processAtomFastFile handles Atom Fast JSON export (*.json).
func processAtomFastFile(
	file multipart.File,
	trackID string,
	db *database.Database,
	dbType string,
) (database.Bounds, string, error) {

	logT(trackID, "AtomFast", "▶ start")

	data, err := io.ReadAll(file)
	if err != nil {
		return database.Bounds{}, trackID, fmt.Errorf("read AtomFast JSON: %w", err)
	}

	return processAtomFastData(data, trackID, db, dbType)
}

func processAtomFastData(
	data []byte,
	trackID string,
	db *database.Database,
	dbType string,
) (database.Bounds, string, error) {
	markers, err := parseAtomFast(data, nil)
	if err != nil {
		return database.Bounds{}, trackID, err
	}
	return processAndStoreMarkers(markers, trackID, db, dbType)
}

func processAtomArchiveFile(file multipart.File, trackID string, db *database.Database, dbType string) (database.Bounds, string, error) {
	markers, err := atomfastimport.ParseAtom(file)
	if err != nil {
		return database.Bounds{}, trackID, err
	}
	return processAndStoreMarkers(markers, trackID, db, dbType)
}

func parseAtomFast(data []byte, deviceID *string) ([]database.Marker, error) {
	var records []struct {
		Altitude    *float64 `json:"altitude"`
		Temperature *float64 `json:"temperature"`
		Humidity    *float64 `json:"humidity"`
		Pressure    *float64 `json:"pressure"`
		Accuracy    *float64 `json:"accuracy"`
		Counts      *float64 `json:"counts"`
		Integration *float64 `json:"integrationSeconds"`
		CPS         *float64 `json:"cps"`
		DeviceID    *string  `json:"deviceId"`
		D           float64  `json:"d"`
		Lat         float64  `json:"lat"`
		Lng         float64  `json:"lng"`
		T           int64    `json:"t"`
	}
	if err := json.Unmarshal(data, &records); err != nil {
		return nil, fmt.Errorf("parse AtomFast JSON: %w", err)
	}

	markers := make([]database.Marker, 0, len(records))
	for _, r := range records {
		original := &environment.Original{Format: "atomfast-json", DeviceID: r.DeviceID, Altitude: r.Altitude, Temperature: r.Temperature, Humidity: r.Humidity, Pressure: r.Pressure, HorizontalError: r.Accuracy, Counts: r.Counts, Integration: r.Integration, CountRate: r.CPS}
		if r.T > 0 {
			original.TimestampMillis = &r.T
		}
		if original.DeviceID == nil {
			original.DeviceID = deviceID
		}
		markers = append(markers, database.Marker{
			Original:   original,
			DeviceName: "AtomFast",
			DoseRate:   r.D,
			CountRate:  r.D, // AtomFast stores cps in same field
			Lat:        r.Lat,
			Lon:        r.Lng,
			Date:       r.T / 1000, // ms → s
		})
	}

	return markers, nil
}

// processTrackExportFile ingests a single JSON track generated by our exporter.
// The helper performs an optimistic duplicate probe before touching the
// database so re-uploaded exports simply reuse the existing track.
func processTrackExportFile(
	ctx context.Context,
	file multipart.File,
	trackID string,
	db *database.Database,
	dbType string,
) (database.Bounds, string, bool, error) {
	return processTrackExportReader(ctx, file, trackID, db, dbType)
}

// archiveProgress keeps the streaming import loop and the logger connected via
// a channel so we avoid mutexes. Each update notes how many entries we have
// consumed and the most recent filename so operators can track forward motion
// on gigantic archives without staring at a static log line.
type archiveProgress struct {
	entries  int
	filename string
}

// archiveEntryResult carries the outcome of a single archive item import through
// a channel so the tar reader loop can enforce timeouts without blocking on a
// stuck DB call. Using a struct keeps the select statement tidy while remaining
// explicit about the data we expect back.
type archiveEntryResult struct {
	bounds   database.Bounds
	track    string
	inserted bool
	err      error
}

// observeContext lets long-running import stages bail out quickly when the caller
// cancels, keeping goroutines from running past their deadlines. Returning the
// context error keeps the caller aware that nothing beyond this point was
// committed, which in turn prevents duplicate progress accounting.
func observeContext(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
		return nil
	}
}

// processTrackExportArchive handles the weekly tgz bundle produced by the API.
// We iterate entries sequentially because tar readers are streaming, yet still
// lean on channels inside the parser so each export stays memory-light.
func processTrackExportArchive(
	ctx context.Context,
	file multipart.File,
	trackID string,
	db *database.Database,
	dbType string,
) (database.Bounds, string, bool, error) {
	return processTrackExportArchiveReader(ctx, file, trackID, db, dbType, nil)
}

// processTrackExportArchiveReader is the shared implementation for multipart
// uploads and remote downloads. The optional progress channel lets callers
// stream status to logs without blocking the parsing loop.
func processTrackExportArchiveReader(
	ctx context.Context,
	r io.Reader,
	trackID string,
	db *database.Database,
	dbType string,
	updates chan<- archiveProgress,
) (database.Bounds, string, bool, error) {
	logT(trackID, "Export-TGZ", "▶ start")

	gz, err := gzip.NewReader(r)
	if err != nil {
		return database.Bounds{}, trackID, false, fmt.Errorf("open tgz: %w", err)
	}
	defer gz.Close()

	tr := tar.NewReader(gz)

	combined := database.Bounds{}
	haveBounds := false
	importedAny := false
	primaryTrack := trackID
	entryIndex := 0

	sendProgress := func(name string) {
		if updates == nil {
			return
		}
		select {
		case updates <- archiveProgress{entries: entryIndex, filename: name}:
		default:
		}
	}

	for {
		select {
		case <-ctx.Done():
			return combined, primaryTrack, importedAny, ctx.Err()
		default:
		}

		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return combined, primaryTrack, importedAny, fmt.Errorf("read tgz entry: %w", err)
		}
		if hdr.FileInfo().IsDir() {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(hdr.Name))
		if !strings.HasSuffix(name, ".cim") && !strings.HasSuffix(name, ".json") {
			continue
		}

		logT(trackID, "Export-TGZ", "processing %s", hdr.Name)
		sendProgress(hdr.Name)

		limited := io.LimitReader(tr, hdr.Size)
		payload, readErr := io.ReadAll(limited)
		if readErr != nil {
			logT(trackID, "Export-TGZ", "skip %s: read failure: %v", hdr.Name, readErr)
			entryIndex++
			sendProgress(hdr.Name)
			continue
		}

		// Avoid fixed per-entry timeouts so gigantic tracks can finish peacefully.
		// A cancellation from the caller still flows through entryCtx, keeping the
		// goroutine responsive without discarding legitimate long-running imports.
		entryCtx, cancel := context.WithCancel(ctx)
		results := make(chan archiveEntryResult, 1)
		go func(data []byte) {
			defer close(results)
			entryBounds, entryTrack, inserted, err := processTrackExportReader(entryCtx, bytes.NewReader(data), GenerateSerialNumber(), db, dbType)
			results <- archiveEntryResult{bounds: entryBounds, track: entryTrack, inserted: inserted, err: err}
		}(payload)

		select {
		case <-ctx.Done():
			cancel()
			// Wait briefly so the worker can observe the cancellation before we move on.
			select {
			case <-results:
			case <-time.After(15 * time.Second):
				logT(trackID, "Export-TGZ", "waited for cancelled %s worker to exit", hdr.Name)
			}
			return combined, primaryTrack, importedAny, ctx.Err()
		case result := <-results:
			cancel()
			if result.err != nil {
				logT(trackID, "Export-TGZ", "skip %s: %v", hdr.Name, result.err)
				entryIndex++
				sendProgress(hdr.Name)
				continue
			}
			if result.track != "" && primaryTrack == trackID {
				primaryTrack = result.track
			}
			combined, haveBounds = mergeBounds(combined, result.bounds, haveBounds)
			if result.inserted {
				importedAny = true
			}
			entryIndex++
			sendProgress(hdr.Name)
		}
	}

	if entryIndex == 0 {
		return database.Bounds{}, trackID, false, fmt.Errorf("tgz archive contained no track export files")
	}
	logT(trackID, "Export-TGZ", "✔ done (entries=%d imported=%v)", entryIndex, importedAny)
	return combined, primaryTrack, importedAny, nil
}

// Original measurement recovery

func recoverOriginalMeasurements(done <-chan struct{}, db *database.Database, trackID, source string, originals []database.Marker, out io.Writer) (int, error) {
	return recoverOriginalMeasurementsAtOffset(done, db, trackID, source, originals, 0, out)
}

func recoverOriginalMeasurementsAtOffset(done <-chan struct{}, db *database.Database, trackID, source string, originals []database.Marker, offset int64, out io.Writer) (int, error) {
	if trackID == "" {
		return 0, fmt.Errorf("metadata recovery requires an existing track ID")
	}
	candidates := make(map[int64][]database.Marker)
	report := out != nil || strings.HasPrefix(source, "safecast:") || strings.HasPrefix(source, "atomfast:")
	var withAltitude int
	for _, original := range originals {
		if original.Original != nil {
			if report && environment.UsableAltitude(*original.Original) {
				withAltitude++
			}
			if original.Original.Speed == nil && database.AboveAircraftSpeed(original.Speed) {
				telemetry := *original.Original
				telemetry.Speed = &original.Speed
				original.Original = &telemetry
			}
			candidates[original.Date+offset] = append(candidates[original.Date+offset], original)
		}
	}
	// Check uniqueness across the whole track before writing any recovered fields.
	local := make(map[int64][]database.Marker)
	var cursor int64
	for {
		select {
		case <-done:
			return 0, context.Canceled
		default:
		}
		markers, err := db.EnvironmentMarkers(context.Background(), trackID, cursor, 100)
		if err != nil {
			return 0, err
		}
		if len(markers) == 0 {
			break
		}
		for _, marker := range markers {
			if len(candidates[marker.Date]) > 0 {
				local[marker.Date] = append(local[marker.Date], marker)
			}
		}
		cursor = markers[len(markers)-1].ID
	}
	var matches []database.Marker
	sourceFor := make(map[int64]*environment.Original)
	for stamp, points := range local {
		for _, marker := range points {
			match, unique := uniqueEnvironmentSample(marker, candidates[stamp])
			if !unique {
				continue
			}
			reverse, unique := uniqueEnvironmentSample(match, points)
			if unique && reverse.ID == marker.ID {
				matches = append(matches, marker)
				sourceFor[marker.ID] = match.Original
			}
		}
	}
	var recovered, updatedDatums int
	var heights environment.HeightChanges
	for start := 0; start < len(matches); start += 100 {
		select {
		case <-done:
			return recovered, context.Canceled
		default:
		}
		page := matches[start:min(start+100, len(matches))]
		keys := make([]string, len(page))
		for index, marker := range page {
			keys[index] = database.EnvironmentMarkerKey(marker)
		}
		stored, err := db.EnvironmentRecords(context.Background(), "recovered-original", keys, database.WorkloadEnvironment)
		if err != nil {
			return recovered, err
		}
		var updates, cards []database.EnvironmentRecord
		var changedMarkers []database.Marker
		for index, marker := range page {
			original := environment.Value(marker.Original)
			if payload := stored[keys[index]]; payload != nil {
				if err := json.Unmarshal(payload, &original); err != nil {
					return recovered, err
				}
			}
			previous := original
			before := environment.AltitudeForMarker(environment.Details{Original: &original}, nil)
			if fillOriginal(&original, *sourceFor[marker.ID], source) {
				updates = append(updates, database.EnvironmentRecord{Key: keys[index], Payload: original})
				after := environment.AltitudeForMarker(environment.Details{Original: &original}, nil)
				// The weather worker owns temperature.
				before.DeviceTemperature, after.DeviceTemperature = nil, nil
				if !reflect.DeepEqual(before, after) && (before.SeaLevel != nil || after.SeaLevel != nil ||
					before.Ellipsoid != nil || after.Ellipsoid != nil || before.AboveGround != nil ||
					after.AboveGround != nil || before.Recorded != nil || after.Recorded != nil) {
					cards = append(cards, database.EnvironmentRecord{Key: database.MarkerCardKey(marker), Payload: after})
					changedMarkers = append(changedMarkers, marker)
				}
			}
			if report {
				var oldHeight, newHeight *float64
				if environment.UsableAltitude(previous) {
					oldHeight = previous.Altitude
				}
				if environment.UsableAltitude(original) {
					newHeight = original.Altitude
				}
				heights.Observe(oldHeight, newHeight)
				if oldHeight != nil && newHeight != nil && previous.Datum != original.Datum {
					updatedDatums++
				}
			}
		}
		if len(updates) != 0 {
			if err := db.SaveRecoveredOriginals(context.Background(), trackID, updates, cards, changedMarkers); err != nil {
				return recovered, err
			}
		}
		recovered += len(updates)
	}
	if report {
		summary := fmt.Sprintf("%s: в оригинале высота у %d/%d точек, сопоставлено %d", source, withAltitude, len(originals), len(matches))
		if offset != 0 {
			summary += fmt.Sprintf(" (сдвиг времени %+d мин)", offset/60)
		}
		if len(matches) != 0 {
			summary += ". Исходные высоты: " + tracksync.FormatHeightChanges(heights)
		}
		if updatedDatums != 0 {
			summary += fmt.Sprintf(". Уточнена система отсчёта у %d точек", updatedDatums)
		}
		if out == nil {
			logT(trackID, "Sync", "%s.", summary)
		} else if _, err := fmt.Fprintf(out, "Трек %s — %s.\n", trackID, summary); err != nil {
			return recovered, err
		}
	}
	return recovered, nil
}

// Exact coordinates take precedence over a tolerance match. When both sides
// retain millisecond timestamps, distinct acquisitions cannot share a match.
func uniqueEnvironmentSample(marker database.Marker, candidates []database.Marker) (database.Marker, bool) {
	var match database.Marker
	var best, hits int
	stamp := environment.Value(marker.Original).TimestampMillis
	for _, candidate := range candidates {
		candidateStamp := environment.Value(candidate.Original).TimestampMillis
		if stamp != nil && candidateStamp != nil && *stamp != *candidateStamp {
			continue
		}
		var rank int
		switch {
		case marker.Lat == candidate.Lat && marker.Lon == candidate.Lon:
			rank = 2
		case nearEnvironmentMarker(marker, candidate):
			rank = 1
		}
		if rank > best {
			match, best, hits = candidate, rank, 1
		} else if rank != 0 && rank == best {
			hits++
		}
	}
	return match, hits == 1
}

func nearEnvironmentMarker(a, b database.Marker) bool {
	return environment.Distance(environment.Location{Lat: a.Lat, Lon: a.Lon}, environment.Location{Lat: b.Lat, Lon: b.Lon}) <= 5
}

// Safecast archive identity

const safecastTimeWindow int64 = 14 * 60 * 60
const safecastTimeStep int64 = 15 * 60

func safecastTrackProbe(markers []database.Marker, limit int) []database.Marker {
	count := min(len(markers), limit)
	probe := make([]database.Marker, count)
	for index := range probe {
		probe[index] = markers[index*len(markers)/count]
	}
	return probe
}

func safecastStoredTrack(boundary context.Context, store *database.Database, track string) ([]database.Marker, error) {
	var markers []database.Marker
	var after int64
	for {
		page, err := store.EnvironmentMarkers(boundary, track, after, 512)
		if err != nil {
			return nil, err
		}
		if len(page) == 0 {
			return markers, nil
		}
		markers = append(markers, page...)
		after = page[len(page)-1].ID
	}
}

// The offset is measured from the UTC LOG to the saved KML timestamps.
func safecastAlignment(saved, original []database.Marker) (int64, bool, error) {
	probe := safecastTrackProbe(saved, 128)
	if len(probe) == 0 {
		return 0, false, nil
	}
	savedAt := make(map[int64][]database.Marker)
	originalAt := make(map[int64][]database.Marker)
	for _, marker := range saved {
		savedAt[marker.Date] = append(savedAt[marker.Date], marker)
	}
	for _, marker := range original {
		originalAt[marker.Date] = append(originalAt[marker.Date], marker)
	}
	countMatches := func(offset int64) (int, int, [3]bool) {
		var matches int
		var thirds [3]bool
		positions := make([]database.Marker, 0, len(probe))
		for index, marker := range probe {
			candidate, unique := uniqueEnvironmentSample(marker, originalAt[marker.Date-offset])
			if !unique {
				continue
			}
			reverse, unique := uniqueEnvironmentSample(candidate, savedAt[marker.Date])
			if !unique || reverse.ID != marker.ID || reverse.Lat != marker.Lat || reverse.Lon != marker.Lon {
				continue
			}
			matches++
			if !slices.ContainsFunc(positions, func(other database.Marker) bool { return nearEnvironmentMarker(marker, other) }) {
				positions = append(positions, marker)
				thirds[index*len(thirds)/len(probe)] = true
			}
		}
		return matches, len(positions), thirds
	}
	required := (len(probe)*9 + 9) / 10
	if matches, _, _ := countMatches(0); matches >= max(required, min(len(probe), 10)) {
		return 0, true, nil
	}
	if environment.Value(saved[0].Original).Format != "kml" || len(probe) < 10 {
		return 0, false, nil
	}
	var selected int64
	for offset := -safecastTimeWindow; offset <= safecastTimeWindow; offset += safecastTimeStep {
		if offset == 0 {
			continue
		}
		matches, distinct, thirds := countMatches(offset)
		if matches >= required && distinct >= 10 && thirds[0] && thirds[1] && thirds[2] {
			if selected != 0 {
				return 0, false, errAmbiguousSafecastTrack
			}
			selected = offset
		}
	}
	return selected, selected != 0, nil
}

var errAmbiguousSafecastTrack = errors.New("несколько возможных совпадений Safecast")

// Probe indexed raw measurements before loading any candidate track in full.
// In reverse the probe is a local KML and candidates are already stored LOGs.
func findSafecastTrack(boundary context.Context, store *database.Database, points []database.Marker, reverse, consolidate bool) (string, error) {
	probe := safecastTrackProbe(points, 32)
	hits := make(map[string]int)
	var usableProbes int
	for _, marker := range probe {
		const limit = 256
		neighbors, err := store.MeasurementNeighbors(boundary, marker, 5, safecastTimeWindow, limit)
		if err != nil {
			return "", err
		}
		if len(neighbors) == limit {
			// A stationary device may produce hundreds of readings in one
			// place. Omit saturated probes and use other parts of the route.
			continue
		}
		usableProbes++
		seen := make(map[string]bool)
		for _, neighbor := range neighbors {
			format := environment.Value(neighbor.Original).Format
			offset := neighbor.Date - marker.Date
			if (reverse && !consolidate && neighbor.TrackID == marker.TrackID) || !nearEnvironmentMarker(neighbor, marker) ||
				(offset != 0 && offset%safecastTimeStep != 0) || seen[neighbor.TrackID] {
				continue
			}
			if !environment.IsSafecastLogFormat(format) && (format != "kml" || reverse && !consolidate) {
				continue
			}
			seen[neighbor.TrackID] = true
			hits[neighbor.TrackID]++
		}
	}
	if usableProbes < min(len(probe), 10) {
		return "", errAmbiguousSafecastTrack
	}
	type match struct {
		track   string
		markers []database.Marker
		offset  int64
	}
	var matches []match
	for track, count := range hits {
		if count < min(len(probe), 3) {
			continue
		}
		candidate, err := safecastStoredTrack(boundary, store, track)
		if err != nil {
			return "", err
		}
		saved, original := candidate, points
		if reverse {
			saved, original = points, candidate
		}
		offset, matched, err := safecastAlignment(saved, original)
		if err != nil {
			return "", err
		}
		if reverse {
			offset = -offset
		}
		if matched {
			_, identical := safecastDuplicatePairs(candidate, points, offset)
			if identical {
				matches = append(matches, match{track, candidate, offset})
			}
		}
	}
	if len(matches) == 1 {
		return matches[0].track, nil
	}
	if len(matches) > 1 {
		slices.SortFunc(matches, func(a, b match) int { return cmp.Compare(a.markers[0].ID, b.markers[0].ID) })
		oldest := matches[0]
		// All later copies must also match the oldest copy directly. Matching
		// the same upload alone does not establish a transitive identity.
		proved := consolidate
		for index, first := range matches {
			for _, second := range matches[index+1:] {
				_, identical := safecastDuplicatePairs(second.markers, first.markers, second.offset-first.offset)
				proved = proved && identical && min(len(first.markers), len(second.markers)) >= 10
			}
		}
		if proved {
			for _, duplicate := range matches[1:] {
				if err := mergeStoredSafecast(boundary, store, "", oldest.track, duplicate.track, duplicate.offset-oldest.offset, true, io.Discard); err != nil {
					return "", err
				}
			}
			return oldest.track, nil
		}
		tracks := make([]string, 0, len(matches))
		for _, candidate := range matches {
			tracks = append(tracks, candidate.track)
		}
		return "", fmt.Errorf("%w: %s", errAmbiguousSafecastTrack, strings.Join(tracks, ", "))
	}
	if !reverse {
		// Old imports may predate raw format metadata. Keep the existing
		// exact identity check available for those tracks.
		legacyProbe := pickIdentityProbe(points, 128)
		track, err := store.DetectExistingTrackID(legacyProbe, min(10, len(legacyProbe)), store.Driver)
		if err != nil || track == "" {
			return track, err
		}
		first, err := store.EnvironmentMarkers(boundary, track, 0, 1)
		if err != nil || len(first) == 0 || environment.Value(first[0].Original).Format == "legacy" {
			return track, err
		}
	}
	return "", nil
}

// Pair all raw measurements after the time alignment has been established.
// Candidate discovery may sample the track, but retirement requires bilateral
// coverage from the full time, position and radiation data.
func safecastDuplicatePairs(first, second []database.Marker, offset int64) ([]int, bool) {
	firstAt, secondAt := make(map[int64][]int), make(map[int64][]int)
	for index, marker := range first {
		firstAt[marker.Date] = append(firstAt[marker.Date], index)
	}
	for index, marker := range second {
		secondAt[marker.Date] = append(secondAt[marker.Date], index)
	}
	unique := func(marker database.Marker, candidates []int, points []database.Marker) int {
		match := -1
		for _, index := range candidates {
			other := points[index]
			if nearEnvironmentMarker(marker, other) && sameSafecastRadiation(marker, other) {
				if match != -1 {
					return -1
				}
				match = index
			}
		}
		return match
	}
	pairs := make([]int, len(first))
	var matched int
	for index, marker := range first {
		pairs[index] = -1
		other := unique(marker, secondAt[marker.Date-offset], second)
		if other != -1 && unique(second[other], firstAt[marker.Date], first) == index {
			pairs[index] = other
			matched++
		}
	}
	minimum := min(10, max(len(first), len(second)))
	// Safecast exports can omit part of the recording. Keep unmatched rows,
	// and require at least 85 percent coverage in each direction.
	return pairs, matched > 0 && matched >= minimum && 100*matched >= 85*max(len(first), len(second))
}

func sameSafecastRadiation(first, second database.Marker) bool {
	a, b := environment.Value(first.Original), environment.Value(second.Original)
	if a.DeviceID != nil && b.DeviceID != nil && *a.DeviceID != *b.DeviceID {
		return false
	}
	for _, values := range [][2]*float64{{a.Counts, b.Counts}, {a.TotalCounts, b.TotalCounts}} {
		if values[0] != nil && values[1] != nil && *values[0] != *values[1] {
			return false
		}
	}
	cpm := func(marker database.Marker, original environment.Original) (float64, bool) {
		if original.MinuteCounts != nil {
			return *original.MinuteCounts, true
		}
		if original.Format == "kml" && marker.CountRate > 0 {
			return marker.CountRate * 60, true
		}
		return 0, false
	}
	firstCPM, hasFirst := cpm(first, a)
	secondCPM, hasSecond := cpm(second, b)
	if hasFirst && hasSecond {
		return math.Abs(firstCPM-secondCPM) < 0.001
	}
	return math.Abs(first.DoseRate-second.DoseRate) < 0.00051
}

func recoverField[T any](into **T, from *T, name, source string, provenance map[string]string) {
	if *into == nil && from != nil {
		*into = from
		provenance[name] = source
	}
}

func fillOriginal(target *environment.Original, source environment.Original, origin string) bool {
	provenance := make(map[string]string)
	for name, recorded := range target.Provenance {
		provenance[name] = recorded
	}
	orbitalSourceChanged, altitudeRecovered := false, false
	sourceAltitude := source.Altitude
	safecast := strings.HasPrefix(origin, "safecast:") && environment.IsSafecastLogFormat(source.Format)
	if safecast {
		if !environment.UsableAltitude(source) {
			sourceAltitude = nil
			// GPS flags from an invalid fix must not invalidate an existing height.
			source.Fix, source.FixQuality = "", nil
		} else if !environment.UsableAltitude(*target) || target.Datum == "" {
			target.Altitude, target.Datum = source.Altitude, source.Datum
			target.Fix, target.FixQuality = source.Fix, source.FixQuality
			altitudeRecovered = true
			for _, name := range []string{"altitude", "altitudeDatum", "gpsFix", "gpsFixQuality"} {
				provenance[name] = origin
			}
		}
	}
	if target.DeviceID == nil && source.DeviceID != nil {
		target.PublicDeviceID = source.PublicDeviceID
	}
	// A zero coordinate in a clamped KML point carries no measured height.
	if target.Format == "kml" && target.Datum == "" && target.Altitude != nil && *target.Altitude == 0 &&
		environment.UsableAltitude(source) {
		target.Altitude = nil
	}
	if sourceAltitude != nil && (target.Altitude == nil || target.Datum == "" && *target.Altitude == *sourceAltitude) {
		if source.Datum != "" && target.Datum != source.Datum {
			target.Datum = source.Datum
			provenance["altitudeDatum"] = origin
		}
	}
	if environment.UsableAltitude(source) && source.Format == "atomcloud-v2" && target.Altitude != nil &&
		*target.Altitude == *source.Altitude && target.Datum == "" && provenance["altitude"] == "" &&
		strings.HasPrefix(origin, "atomfast:") {
		provenance["altitude"] = origin
	}
	if target.Fix == "" && source.Fix != "" {
		target.Fix = source.Fix
		provenance["gpsFix"] = origin
	}
	if target.CountStatus == "" && source.CountStatus != "" {
		target.CountStatus = source.CountStatus
		provenance["countStatus"] = origin
	}
	recoverField(&target.DeviceID, source.DeviceID, "deviceID", origin, provenance)
	recoverField(&target.TimestampMillis, source.TimestampMillis, "timestampMillis", origin, provenance)
	recoverField(&target.Altitude, sourceAltitude, "altitude", origin, provenance)
	recoverField(&target.GeoidHeight, source.GeoidHeight, "geoidHeight", origin, provenance)
	recoverField(&target.Temperature, source.Temperature, "temperature", origin, provenance)
	recoverField(&target.Humidity, source.Humidity, "humidity", origin, provenance)
	recoverField(&target.Pressure, source.Pressure, "pressure", origin, provenance)
	recoverField(&target.Speed, source.Speed, "speed", origin, provenance)
	recoverField(&target.FixQuality, source.FixQuality, "gpsFixQuality", origin, provenance)
	recoverField(&target.Satellites, source.Satellites, "satellites", origin, provenance)
	recoverField(&target.HDOP, source.HDOP, "hdop", origin, provenance)
	recoverField(&target.VDOP, source.VDOP, "vdop", origin, provenance)
	recoverField(&target.HorizontalError, source.HorizontalError, "horizontalAccuracy", origin, provenance)
	recoverField(&target.VerticalError, source.VerticalError, "verticalAccuracy", origin, provenance)
	recoverField(&target.Counts, source.Counts, "rawCounts", origin, provenance)
	recoverField(&target.Integration, source.Integration, "integrationSeconds", origin, provenance)
	recoverField(&target.MinuteCounts, source.MinuteCounts, "minuteCounts", origin, provenance)
	recoverField(&target.TotalCounts, source.TotalCounts, "totalCounts", origin, provenance)
	recoverField(&target.CountRate, source.CountRate, "reportedCPS", origin, provenance)
	if orbit.IsRadLabISS(&source) {
		if target.Source != source.Source || target.Format != source.Format {
			target.Source, target.Format = source.Source, source.Format
			orbitalSourceChanged = true
			provenance["source"] = origin
		}
		for key, recorded := range source.Provenance {
			if _, exists := provenance[key]; !exists {
				provenance[key] = recorded
			}
		}
		if source.OrbitalSourceSpeed != nil && (target.OrbitalSourceSpeed == nil ||
			*target.OrbitalSourceSpeed != *source.OrbitalSourceSpeed || target.OrbitalSourceMethod != source.OrbitalSourceMethod) {
			target.OrbitalSourceSpeed, target.OrbitalSourceMethod = source.OrbitalSourceSpeed, source.OrbitalSourceMethod
			orbitalSourceChanged = true
		}
	}
	if source.AtomCloud != nil {
		recoverAtomCloudTelemetry(target, *source.AtomCloud, origin, provenance)
	}
	if maps.Equal(provenance, target.Provenance) && !orbitalSourceChanged && !altitudeRecovered {
		return false
	}
	target.Provenance = provenance
	if target.Format == "legacy" || target.Format == "" {
		target.Format = source.Format
	}
	return true
}

func recoverAtomCloudTelemetry(target *environment.Original, source environment.AtomCloudTelemetry, origin string, provenance map[string]string) {
	telemetry := environment.Value(target.AtomCloud)
	before := len(provenance)
	recoverField(&telemetry.DeviceCode, source.DeviceCode, "atomCloud.deviceCode", origin, provenance)
	recoverField(&telemetry.SearchMode, source.SearchMode, "atomCloud.searchMode", origin, provenance)
	recoverField(&telemetry.Sensitivity, source.Sensitivity, "atomCloud.sensitivity", origin, provenance)
	recoverField(&telemetry.SearchErrorPercent, source.SearchErrorPercent, "atomCloud.searchErrorPercent", origin, provenance)
	recoverField(&telemetry.MagneticField, source.MagneticField, "atomCloud.magneticField", origin, provenance)
	recoverField(&telemetry.MagneticAccuracyCode, source.MagneticAccuracyCode, "atomCloud.magneticAccuracyCode", origin, provenance)
	if telemetry.DeviceModel == "" && source.DeviceModel != "" &&
		(telemetry.DeviceCode == nil || source.DeviceCode != nil && *telemetry.DeviceCode == *source.DeviceCode) {
		telemetry.DeviceModel = source.DeviceModel
		provenance["atomCloud.deviceModel"] = origin
	}
	if len(provenance) > before {
		target.AtomCloud = &telemetry
	}
}

// The manifest binds original files to existing tracks without filename inference.
func recoverMetadataManifest(done <-chan struct{}, db *database.Database, manifestPath string) error {
	// #nosec G304 -- the local operator selects the manifest with -recover-metadata.
	file, err := os.Open(manifestPath)
	if err != nil {
		return err
	}
	defer file.Close()
	manifest := csv.NewReader(file)
	manifest.FieldsPerRecord = 2
	for {
		entry, err := manifest.Read()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		trackID, path := strings.TrimSpace(entry[0]), strings.TrimSpace(entry[1])
		if !filepath.IsAbs(path) {
			path = filepath.Join(filepath.Dir(manifestPath), path)
		}
		if err := recoverMetadataFile(done, db, trackID, path); err != nil {
			return fmt.Errorf("%s: %w", filepath.Base(path), err)
		}
	}
}

func recoverMetadataFile(done <-chan struct{}, db *database.Database, trackID, path string) error {
	// #nosec G304 -- a local operator manifest explicitly names each original file.
	file, err := os.Open(path)
	if err != nil {
		return err
	}
	defer file.Close()
	name := filepath.Base(path)
	var markers []database.Marker
	switch strings.ToLower(filepath.Ext(path)) {
	case ".log", ".txt":
		markers, err = parseBGeigieLog(file)
	case ".gpx":
		markers, err = parseGPX(trackID, file)
	case ".kml":
		markers, err = parseKML(trackID, file)
	case ".csv":
		markers, err = parseTrackCSV(trackID, file)
	case ".atom":
		markers, err = atomfastimport.ParseAtom(file)
	case ".tgz", ".gz":
		gzipReader, err := gzip.NewReader(file)
		if err != nil {
			return err
		}
		defer gzipReader.Close()
		archive := tar.NewReader(gzipReader)
		for {
			header, err := archive.Next()
			if errors.Is(err, io.EOF) {
				return nil
			}
			if err != nil {
				return err
			}
			if header.Typeflag != tar.TypeReg || !strings.EqualFold(filepath.Ext(header.Name), ".json") {
				continue
			}
			export, err := cimimport.Parse(archive)
			if err != nil {
				return err
			}
			markers, _ := export.ToDatabaseMarkers(export.TrackID)
			if _, err := recoverOriginalMeasurements(done, db, export.TrackID, name+"/"+filepath.Base(header.Name), markers, nil); err != nil {
				return err
			}
		}
	case ".json", ".cim":
		export, parseErr := cimimport.Parse(file)
		err = parseErr
		if err == nil {
			markers, _ = export.ToDatabaseMarkers(trackID)
		}
	default:
		return fmt.Errorf("unsupported recovery format")
	}
	if err != nil {
		return err
	}
	_, err = recoverOriginalMeasurements(done, db, trackID, name, markers, nil)
	return err
}

func recoverUpstream(db *database.Database, trackID string, safecastClient *safecastimport.Client, atomFastClient *atomfastimport.Client) error {
	return syncUpstream(nil, db, trackID, safecastClient, atomFastClient, nil)
}

func syncUpstream(stop <-chan struct{}, db *database.Database, trackID string, safecastClient *safecastimport.Client, atomFastClient *atomfastimport.Client, out io.Writer) error {
	boundary, cancel := context.WithCancel(context.Background())
	defer cancel()
	go cancelOnSessionClose(stop, boundary.Done(), cancel)
	sources, err := db.TrackImportSources(boundary, trackID)
	if err != nil {
		return err
	}
	if len(sources) == 0 {
		links, err := db.EnvironmentRecords(boundary, "safecast-original-link", []string{trackID}, database.WorkloadEnvironment)
		if err != nil {
			return err
		}
		if binding := links[trackID]; binding != nil {
			var sourceID string
			if err := json.Unmarshal(binding, &sourceID); err != nil {
				return err
			}
			sources = append(sources, database.ImportHistory{Source: "safecast", SourceID: sourceID})
		}
	}
	if len(sources) == 0 {
		// Earlier automatic imports named tracks after the upstream ID.
		source, id, found := strings.Cut(trackID, "-")
		if number, err := strconv.ParseInt(id, 10, 64); found && err == nil && number > 0 && (source == "safecast" || source == "atomfast") {
			sources = append(sources, database.ImportHistory{Source: source, SourceID: id})
		}
	}
	if len(sources) == 0 {
		if err := recoverStoredSafecastLog(boundary, db, trackID, out); err != nil {
			return err
		}
	}
	for _, source := range sources {
		if source.Source != "safecast" && source.Source != "atomfast" {
			continue
		}
		if err := syncSource(boundary, db, trackID, source.Source, source.SourceID, safecastClient, atomFastClient, out); err != nil {
			var status *importhttp.StatusError
			if errors.As(err, &status) && (status.Code == http.StatusNotFound || status.Code == http.StatusGone) {
				message := fmt.Sprintf("%s:%s: оригинал недоступен (%v).", source.Source, source.SourceID, err)
				if out == nil {
					logT(trackID, "Sync", "%s", message)
				} else if _, err := fmt.Fprintf(out, "Трек %s — %s\n", trackID, message); err != nil {
					return err
				}
				continue
			}
			return err
		}
	}
	return projectSpaceTrack(boundary, db, trackID)
}

func recoverStoredSafecastLog(boundary context.Context, store *database.Database, track string, out io.Writer) error {
	first, err := store.EnvironmentMarkers(boundary, track, 0, 1)
	if err != nil || len(first) == 0 || environment.Value(first[0].Original).Format != "kml" {
		return err
	}
	saved, err := safecastStoredTrack(boundary, store, track)
	if err != nil {
		return err
	}
	source, err := findSafecastTrack(boundary, store, saved, true, false)
	if errors.Is(err, errAmbiguousSafecastTrack) || err == nil && source == "" {
		if out == nil {
			return nil
		}
		reason := "подходящий LOG отсутствует в базе"
		if err != nil {
			reason = err.Error()
		}
		_, err = fmt.Fprintf(out, "Трек %s — %s. Для привязки оригинала: --sync=link:%s:safecast:ID.\n", track, reason, track)
		return err
	}
	if err != nil {
		return err
	}
	original, err := safecastStoredTrack(boundary, store, source)
	if err != nil {
		return err
	}
	return reconcileExistingTrack(boundary, store, track, "safecast:stored-log:"+source, original, false, out)
}

// Measure spaceflight membership outside viewport queries and before DEM work.
func projectSpaceTrack(boundary context.Context, store *database.Database, track string) error {
	var evidence database.SpaceTrackEvidence
	var geoid markerGeoid
	var after int64
	var viewAltitude float64
	for {
		markers, err := store.EnvironmentMarkers(boundary, track, after, 100)
		if err != nil {
			return err
		}
		if len(markers) == 0 {
			if err := store.SaveTrackViewAltitude(boundary, track, viewAltitude); err != nil {
				return err
			}
			return store.SaveSpaceTrack(boundary, track, evidence)
		}
		details, err := store.LoadEnvironmentDetails(boundary, markers, database.WorkloadEnvironment)
		if err != nil {
			return err
		}
		for index, marker := range markers {
			original := environment.Value(details[index].Original)
			updateSpaceEvidence(&evidence, original, marker, &geoid)
			if original.Provenance["altitude"] != "" || original.Provenance["altitudeDatum"] != "" {
				height := environment.AltitudeForMarker(details[index], nil)
				viewAltitude = max(viewAltitude, environment.Value(height.SeaLevel), environment.Value(height.Ellipsoid))
			}
		}
		after = markers[len(markers)-1].ID
	}
}

func recordedSpaceSpeed(marker database.Marker, original environment.Original) float64 {
	if speed := environment.Value(original.Speed); database.AboveAircraftSpeed(speed) {
		return speed
	}
	if database.AboveAircraftSpeed(marker.Speed) {
		return marker.Speed
	}
	return 0
}

func updateSpaceEvidence(evidence *database.SpaceTrackEvidence, original environment.Original, marker database.Marker, geoid *markerGeoid) {
	location := environment.Location{Lat: marker.Lat, Lon: marker.Lon}
	if marker.Transport == database.OrbitTransport || !location.Valid() {
		return
	}
	evidence.Speed = max(evidence.Speed, recordedSpaceSpeed(marker, original))
	height, qualifies := environment.SpaceAltitude(original, func() *float64 {
		if *geoid == nil {
			lookup, err := environment.EGM96()
			if err != nil {
				log.Printf("space altitude geoid: %v", err)
				return nil
			}
			*geoid = lookup
		}
		return (*geoid)(location)
	})
	if qualifies {
		evidence.Altitude = max(evidence.Altitude, height)
	}
}

func syncSource(ctx context.Context, db *database.Database, track, source, sourceID string, safecastClient *safecastimport.Client, atomFastClient *atomfastimport.Client, out io.Writer) error {
	markers, err := loadSyncSource(ctx, source, sourceID, safecastClient, atomFastClient)
	if err != nil {
		return err
	}
	return reconcileExistingTrack(ctx, db, track, source+":"+sourceID, markers, false, out)
}

func loadSyncSource(ctx context.Context, source, sourceID string, safecastClient *safecastimport.Client, atomFastClient *atomfastimport.Client) ([]database.Marker, error) {
	var markers []database.Marker
	switch source {
	case "safecast":
		id, err := strconv.ParseInt(sourceID, 10, 64)
		if err != nil || id <= 0 {
			return nil, fmt.Errorf("invalid Safecast track ID %q", sourceID)
		}
		entry, err := safecastClient.FetchImport(ctx, id)
		if err != nil {
			return nil, err
		}
		body, _, err := safecastClient.DownloadLogFile(ctx, entry.SourceURL)
		if err != nil {
			return nil, err
		}
		markers, err = parseBGeigieLog(bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		for index := range markers {
			markers[index].Original.PublicDeviceID = true
		}
	case "atomfast":
		entry, err := atomFastClient.FetchTrackPayload(ctx, sourceID)
		if err != nil {
			return nil, err
		}
		markers = entry.Markers
	default:
		return nil, fmt.Errorf("unsupported track source %q", source)
	}
	return markers, nil
}

func linkSyncSource(ctx context.Context, store *database.Database, track, source, sourceID string, safecastClient *safecastimport.Client, atomFastClient *atomfastimport.Client) error {
	history, exists, err := store.FindImportHistory(ctx, source, sourceID, store.Driver)
	if err != nil {
		return err
	}
	alreadyImported := exists && history.TrackID != track
	if alreadyImported && source != "safecast" {
		return fmt.Errorf("%s:%s уже связан с %s", source, sourceID, history.TrackID)
	}
	points, err := loadSyncSource(ctx, source, sourceID, safecastClient, atomFastClient)
	if err != nil {
		return err
	}
	var confirmed bool
	if source == "safecast" {
		saved, err := safecastStoredTrack(ctx, store, track)
		if err != nil {
			return err
		}
		_, confirmed, err = safecastAlignment(saved, points)
		if err != nil {
			return err
		}
	} else {
		probe := pickIdentityProbe(points, 128)
		matched, err := store.DetectExistingTrackID(probe, min(10, len(probe)), store.Driver)
		if err != nil {
			return err
		}
		confirmed = matched == track
	}
	if !confirmed {
		return fmt.Errorf("замеры %s:%s не подтверждают связь с %s", source, sourceID, track)
	}
	if err := reconcileExistingTrack(ctx, store, track, source+":"+sourceID, points, true, nil); err != nil {
		return err
	}
	if alreadyImported {
		// An existing public copy can use the same original LOG for telemetry.
		// The separate link keeps the archive import's canonical track intact.
		return store.SaveEnvironmentRecords(ctx, "safecast-original-link", []database.EnvironmentRecord{{Key: track, Payload: sourceID}})
	}
	return store.EnsureImportHistory(ctx, source, sourceID, track, "imported", "confirmed original log", store.Driver)
}

func reconcileExistingTrack(ctx context.Context, db *database.Database, track, source string, incoming []database.Marker, queueRefresh bool, out io.Writer) error {
	if orbit.Confirmed(track, incoming) {
		return reconcileOrbitalTrack(ctx, db, track, incoming)
	}

	var offset int64
	if strings.HasPrefix(source, "safecast:") {
		first, err := db.EnvironmentMarkers(ctx, track, 0, 1)
		if err != nil {
			return err
		}
		if len(first) != 0 && environment.Value(first[0].Original).Format == "kml" {
			saved, err := safecastStoredTrack(ctx, db, track)
			if err != nil {
				return err
			}
			var confirmed bool
			offset, confirmed, err = safecastAlignment(saved, incoming)
			if err != nil {
				if errors.Is(err, errAmbiguousSafecastTrack) && out != nil {
					_, err = fmt.Fprintf(out, "Трек %s — %s: %v.\n", track, source, err)
				}
				return err
			}
			if !confirmed {
				if out != nil {
					_, err = fmt.Fprintf(out, "Трек %s — %s: совпадение замеров не подтверждено.\n", track, source)
					return err
				}
				return fmt.Errorf("%s: совпадение замеров с треком %s не подтверждено", source, track)
			}
		}
	}
	if _, err := recoverOriginalMeasurementsAtOffset(ctx.Done(), db, track, source, incoming, offset, out); err != nil {
		return err
	}
	// A time zone correction is used for telemetry only. Adding UTC samples to
	// the old time axis would create a second copy of the flight.
	if offset != 0 {
		return finishTrackReconciliation(ctx, db, track, queueRefresh)
	}
	previous, err := db.ArchiveMeasurementSpeeds(ctx, track)
	if err != nil {
		return err
	}
	positions := make(map[int64][]database.ArchiveMeasurement)
	for point := range previous {
		positions[point.Date] = append(positions[point.Date], point)
	}
	var missing []database.Marker
	pending := make(map[database.ArchiveMeasurement]struct{})
	matched := make(map[database.ArchiveMeasurement]struct{})
	for _, marker := range incoming {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		position := environment.Location{Lat: marker.Lat, Lon: marker.Lon}
		hits := 0
		var existingSample database.ArchiveMeasurement
		for _, existing := range positions[marker.Date] {
			if environment.Distance(position, environment.Location{Lat: existing.Lat, Lon: existing.Lon}) <= 5 {
				existingSample = existing
				hits++
			}
		}
		if hits == 1 {
			matched[existingSample] = struct{}{}
		}
		if hits == 0 && isValidDate(marker.Date) {
			sample := database.ArchiveMeasurementOf(marker)
			if _, duplicate := pending[sample]; duplicate {
				continue
			}
			pending[sample] = struct{}{}
			marker.TrackID, marker.ID, marker.Zoom = track, 0, 0
			applyOriginalMetadata(&marker)
			missing = append(missing, marker)
		}
	}
	// Only append after demonstrating that the incoming run covers the existing run.
	needsRepair, err := db.TrackLayersNeedRepair(ctx, track)
	if err != nil {
		return err
	}
	coversExistingTrack := len(previous) > 0 && len(matched) == len(previous)
	canAppend := len(missing) > 0 && coversExistingTrack
	if needsRepair || canAppend {
		originals, err := loadRawMarkersForZoomRebuild(ctx, db, db.Driver, track)
		if err != nil {
			return err
		}
		for _, point := range originals {
			if _, wasPresent := previous[database.ArchiveMeasurementOf(point)]; !wasPresent {
				return fmt.Errorf("track %s changed during reconciliation", track)
			}
		}
		if !canAppend {
			missing = nil
		}
		if orbit.Confirmed(track, originals) {
			if err := loadOrbitalSourceMetadata(ctx, db, originals); err != nil {
				return err
			}
			return repairOrbitLayers(ctx, db, track, originals, originals, missing)
		}
		all := calculateSpeedForMarkers(append(slices.Clone(originals), missing...))
		missing = nil
		for index, point := range all {
			if point.ID != 0 {
				all[index].Speed = previous[database.ArchiveMeasurementOf(point)]
			} else {
				missing = append(missing, point)
			}
		}
		if err := db.ReplaceTrackLayers(ctx, track, originals, missing, precomputeMarkersForAllZoomLevels(all)); err != nil {
			return err
		}
		if out != nil && len(missing) != 0 {
			var heights environment.HeightChanges
			for _, measurement := range missing {
				var altitude *float64
				if environment.UsableAltitude(environment.Value(measurement.Original)) {
					altitude = measurement.Original.Altitude
				}
				heights.Observe(nil, altitude)
			}
			if _, err := fmt.Fprintf(out, "Трек %s — добавлено замеров %d. Исходные высоты: %s.\n",
				track, len(missing), tracksync.FormatHeightChanges(heights)); err != nil {
				return err
			}
		}
	}
	if coversExistingTrack && strings.HasPrefix(source, "atomfast:") {
		deviceName := incoming[0].DeviceName
		for _, marker := range incoming {
			if marker.DeviceName != deviceName {
				deviceName = atomfastimport.UnknownDeviceName
				break
			}
		}
		if deviceName == "" {
			deviceName = atomfastimport.UnknownDeviceName
		}
		if err := db.ReplaceTrackDeviceName(ctx, track, atomfastimport.LegacyInvalidDeviceName, deviceName); err != nil {
			return err
		}
	}
	return finishTrackReconciliation(ctx, db, track, queueRefresh)
}

func finishTrackReconciliation(ctx context.Context, db *database.Database, track string, queueRefresh bool) error {
	if queueRefresh {
		if err := projectSpaceTrack(ctx, db, track); err != nil {
			return err
		}
		return db.QueueTrackRefresh(ctx, track)
	}
	return nil
}

// Match acquisition positions and times so corrected dose readings can replace their originals.
func reconcileOrbitalTrack(ctx context.Context, store *database.Database, track string, incoming []database.Marker) error {
	previous, err := loadRawMarkersForZoomRebuild(ctx, store, store.Driver, track)
	if err != nil {
		return err
	}
	oldDetector, newDetector := orbit.DetectorPrefix(previous), orbit.DetectorPrefix(incoming)
	if oldDetector != "" && newDetector != "" && oldDetector != newDetector {
		return fmt.Errorf("measurement instrument does not match orbital track %s", track)
	}
	updated := slices.Clone(previous)
	byTime := make(map[int64][]int, len(previous))
	for index, marker := range previous {
		byTime[marker.Date] = append(byTime[marker.Date], index)
	}
	matched := make([]bool, len(previous))
	var added []database.Marker
	pending := make(map[database.ArchiveMeasurement]struct{})
	var replacements int
	for _, marker := range incoming {
		if err := ctx.Err(); err != nil {
			return err
		}
		position := environment.Location{Lat: marker.Lat, Lon: marker.Lon}
		if !isValidDate(marker.Date) || !position.Valid() {
			continue
		}
		applyOriginalMetadata(&marker)
		marker.TrackID, marker.ID, marker.Zoom = track, 0, 0
		match := -1
		hits := 0
		for _, index := range byTime[marker.Date] {
			prior := previous[index]
			if marker.Lat == prior.Lat && marker.Lon == prior.Lon || nearEnvironmentMarker(marker, prior) {
				match = index
				hits++
			}
		}
		switch {
		case hits == 1 && !matched[match]:
			marker.ID = previous[match].ID
			updated[match] = marker
			matched[match] = true
			replacements++
		case hits == 1:
			if database.ArchiveMeasurementOf(marker) != database.ArchiveMeasurementOf(updated[match]) {
				return fmt.Errorf("ambiguous replacement for orbital marker %d", previous[match].ID)
			}
		case hits > 1:
			return fmt.Errorf("ambiguous orbital measurements at %d", marker.Date)
		default:
			sample := database.ArchiveMeasurementOf(marker)
			if _, duplicate := pending[sample]; !duplicate {
				pending[sample] = struct{}{}
				added = append(added, marker)
			}
		}
	}
	if replacements == 0 {
		return fmt.Errorf("source measurements do not identify orbital track %s", track)
	}
	// A partial export may correct matching rows. Extending the run requires full coverage.
	if replacements != len(previous) {
		added = nil
		if err := loadOrbitalSourceMetadata(ctx, store, updated); err != nil {
			return err
		}
	}
	return repairOrbitLayers(ctx, store, track, previous, updated, added)
}

func repairStoredOrbit(ctx context.Context, store *database.Database, track string) (bool, error) {
	reference, err := store.ResolveOrbitTrack(ctx, track)
	if err != nil {
		return false, err
	}
	track = reference.StorageID
	current, err := store.OrbitCalculationCurrent(ctx, track)
	if err != nil {
		return false, err
	}
	pending, err := store.TrackLayersNeedRepair(ctx, track)
	if err != nil || current && !pending {
		return false, err
	}
	originals, err := loadRawMarkersForZoomRebuild(ctx, store, store.Driver, track)
	if err != nil {
		return false, err
	}
	if err := loadOrbitalSourceMetadata(ctx, store, originals); err != nil {
		return false, err
	}
	if !orbit.Confirmed(track, originals) {
		return false, nil
	}
	return true, repairOrbitLayers(ctx, store, track, originals, originals, nil)
}

func loadOrbitalSourceMetadata(ctx context.Context, store *database.Database, originals []database.Marker) error {
	for start := 0; start < len(originals); start += 500 {
		page := originals[start:min(start+500, len(originals))]
		keys := make([]string, 0, len(page))
		positions := make([]int, 0, len(page))
		for index, marker := range page {
			if orbit.IsRadLabISS(marker.Original) || marker.Original != nil && marker.Original.OrbitalSpeedMethod != "" {
				continue
			}
			keys = append(keys, database.EnvironmentMarkerKey(marker))
			positions = append(positions, index)
		}
		if len(keys) == 0 {
			continue
		}
		recovered, err := store.EnvironmentRecords(ctx, "recovered-original", keys, database.WorkloadArchive)
		if err != nil {
			return err
		}
		for index, key := range keys {
			if recovered[key] != nil {
				var original environment.Original
				if err := json.Unmarshal(recovered[key], &original); err != nil {
					return err
				}
				if orbit.IsRadLabISS(&original) {
					page[positions[index]].Original = &original
				}
			}
		}
	}
	return nil
}

func repairOrbitLayers(ctx context.Context, store *database.Database, track string, originals, replacement, missing []database.Marker) error {
	updated := append(slices.Clone(replacement), missing...)
	for index := range updated {
		applyOriginalMetadata(&updated[index])
	}
	orbit.Calculate(updated)
	previousByID := make(map[int64]int, len(originals))
	for index, marker := range originals {
		previousByID[marker.ID] = index
	}
	existing := make([]database.Marker, 0)
	added := make([]database.Marker, 0, len(missing))
	for _, marker := range updated {
		if marker.ID == 0 {
			added = append(added, marker)
		} else if index, found := previousByID[marker.ID]; !found || !sameOrbitalMeasurement(originals[index], marker) {
			existing = append(existing, marker)
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	reference, err := store.ResolveOrbitTrack(ctx, track)
	if err != nil {
		return err
	}
	publicID := reference.PublicID
	if publicID == track && len(track) != 10 {
		candidate := orbit.CompactTrackID(updated)
		reference, err := store.ResolveOrbitTrack(ctx, candidate)
		if err != nil {
			return err
		}
		exists, err := store.TrackExists(ctx, candidate, store.Driver)
		if err != nil {
			return err
		}
		if !exists && reference.StorageID == candidate {
			publicID = candidate
		}
	}
	if len(added) == 0 && publicID == reference.PublicID && len(existing) == 0 {
		current, err := store.OrbitCalculationCurrent(ctx, track)
		if err != nil {
			return err
		}
		pending, err := store.TrackLayersNeedRepair(ctx, track)
		if err != nil || current && !pending {
			return err
		}
	}
	layers := precomputeMarkersForAllZoomLevels(updated)
	for index := range layers {
		layers[index].ID = 0
	}
	return store.ReplaceOrbitLayers(ctx, track, publicID, originals, existing, added, layers)
}

func sameOrbitalMeasurement(before, after database.Marker) bool {
	beforeArchive := environment.Value(before.Environmental).Archived
	afterArchive := environment.Value(after.Environmental).Archived
	before.Environmental, after.Environmental = nil, nil
	before.DoseRateValid, after.DoseRateValid = false, false
	return reflect.DeepEqual(before, after) && reflect.DeepEqual(beforeArchive, afterArchive)
}

// processTrackExportReader centralises the decoding and duplicate detection shared by
// single-file and archive imports. We keep the logic small so the upload handler
// simply forwards the context and fallback TrackID.
func processTrackExportReader(
	ctx context.Context,
	r io.Reader,
	fallbackTrackID string,
	db *database.Database,
	dbType string,
) (database.Bounds, string, bool, error) {
	// Early exit keeps the goroutine responsive to caller cancellation so timeouts
	// never leak work into the next archive entry.
	if err := observeContext(ctx); err != nil {
		return database.Bounds{}, fallbackTrackID, false, err
	}

	payload, err := cimimport.Parse(r)
	if err != nil {
		return database.Bounds{}, fallbackTrackID, false, err
	}

	// Respect overrides in the payload but keep a fallback for archive-level defaults.
	parsedTrackID := strings.TrimSpace(payload.TrackID)
	trackID := fallbackTrackID
	if parsedTrackID != "" {
		trackID = parsedTrackID
	}

	deviceName := strings.TrimSpace(payload.DeviceName)
	if deviceName != "" {
		// Logging the device name here keeps export imports observable before we touch the DB.
		logT(trackID, "Export", "device name: %s", deviceName)
	}

	// Ignore live-only exports because they belong to the realtime cache.
	// Skipping them keeps weekly archives from stalling on transient snapshots
	// while the map still renders live points directly from the realtime table.
	if strings.HasPrefix(trackID, "live:") {
		logT(trackID, "Export", "skip live track export payload")
		return database.Bounds{}, trackID, false, nil
	}

	markers, bounds := payload.ToDatabaseMarkers(trackID)
	if len(markers) == 0 {
		return bounds, trackID, false, fmt.Errorf("track export import: no usable markers")
	}

	logT(trackID, "Export", "parsed %d markers", len(markers))

	if err := observeContext(ctx); err != nil {
		return bounds, trackID, false, err
	}

	orbital := orbit.Confirmed(trackID, markers)
	existing := ""
	if orbital && parsedTrackID != "" {
		reference, err := db.ResolveOrbitTrack(ctx, parsedTrackID)
		if err != nil {
			return bounds, trackID, false, err
		}
		candidate := reference.StorageID
		history, found, err := db.FindImportHistory(ctx, "orbital-export", parsedTrackID, dbType)
		if err != nil {
			return bounds, trackID, false, err
		}
		if found {
			candidate = history.TrackID
		}
		found, err = db.TrackExists(ctx, candidate, dbType)
		if err != nil {
			return bounds, trackID, false, err
		}
		if found {
			existing = candidate
		}
	}
	if existing == "" {
		probe := pickIdentityProbe(markers, 128)
		var err error
		detector := ""
		if orbital {
			detector = orbit.DetectorPrefix(probe)
		}
		if detector != "" {
			existing, err = db.DetectExistingOrbitalTrackID(probe, min(len(probe), 10), dbType, detector)
		} else {
			existing, err = db.DetectExistingTrackID(probe, min(len(probe), 10), dbType)
		}
		if err != nil {
			return bounds, trackID, false, fmt.Errorf("detect duplicate: %w", err)
		}
	}
	if existing != "" {
		if orbital {
			if err := reconcileOrbitalTrack(ctx, db, existing, markers); err != nil {
				return bounds, existing, false, err
			}
		} else if err := reconcileExistingTrack(ctx, db, existing, "chicha-export", markers, true, nil); err != nil {
			return bounds, existing, false, err
		}
		if orbital && parsedTrackID != "" {
			if err := db.EnsureImportHistory(ctx, "orbital-export", parsedTrackID, existing, "imported", "", dbType); err != nil {
				return bounds, existing, false, err
			}
		}
		return bounds, existing, false, nil
	}
	if orbital {
		for index := range markers {
			markers[index].Transport = database.OrbitTransport
		}
		trackID = orbit.CompactTrackID(markers)
		reference, err := db.ResolveOrbitTrack(ctx, trackID)
		if err != nil {
			return bounds, trackID, false, err
		}
		exists, err := db.TrackExists(ctx, reference.StorageID, dbType)
		if err != nil {
			return bounds, trackID, false, err
		}
		if exists {
			if err := reconcileOrbitalTrack(ctx, db, reference.StorageID, markers); err != nil {
				return bounds, trackID, false, err
			}
			if parsedTrackID != "" {
				if err := db.EnsureImportHistory(ctx, "orbital-export", parsedTrackID, reference.StorageID, "imported", "", dbType); err != nil {
					return bounds, trackID, false, err
				}
			}
			return bounds, reference.StorageID, false, nil
		}
	}
	storedBounds, finalTrackID, err := processAndStoreMarkersWithContextOptions(ctx, markers, trackID, db, dbType, false, database.WorkloadUserUpload)
	if err == nil && orbital && parsedTrackID != "" {
		err = db.EnsureImportHistory(ctx, "orbital-export", parsedTrackID, finalTrackID, "imported", "", dbType)
	}
	if err != nil {
		return storedBounds, finalTrackID, false, err
	}
	return storedBounds, finalTrackID, true, nil
}

// processTrackExportPayload lets callers attempt to import a raw JSON payload
// as an export while allowing graceful fallback to other JSON parsers when the
// payload does not match our schema. Using a byte slice keeps retries cheap for
// callers that need multiple attempts.
func processTrackExportPayload(
	ctx context.Context,
	data []byte,
	trackID string,
	db *database.Database,
	dbType string,
) (database.Bounds, string, bool, error) {
	reader := bytes.NewReader(data)
	return processTrackExportReader(ctx, reader, trackID, db, dbType)
}

// countingReader forwards Read calls while emitting byte deltas over a channel.
// We prefer this tiny helper over mutex-protected counters so the progress
// logger can stay decoupled and responsive even when the network stream stalls.
type countingReader struct {
	r       io.Reader
	updates chan<- int64
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	if n > 0 && c.updates != nil {
		select {
		case c.updates <- int64(n):
		default:
		}
	}
	return n, err
}

// logArchiveImportProgress aggregates download and parse progress for remote
// tgz imports. A ticker throttles updates so huge archives do not overwhelm the
// logs while still giving operators confidence that the stream is moving.
func logArchiveImportProgress(
	ctx context.Context,
	logf func(string, ...any),
	source string,
	contentLength int64,
	byteUpdates <-chan int64,
	entryUpdates <-chan archiveProgress,
	done chan<- struct{},
) {
	defer close(done)

	// Emit an immediate status line so operators see that the goroutine is alive
	// even before bytes start flowing. This keeps "no logs" confusion at bay when
	// network buffers stall at the start of a long transfer.
	logf("tgz import [%s]: starting (size=%d bytes)", source, contentLength)

	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()

	var downloaded int64
	var entries int
	lastFile := ""
	lastLoggedBytes := int64(-1)
	lastLoggedEntries := -1
	lastLoggedFile := ""
	lastLoggedPercent := -1.0
	var lastLogTime time.Time
	lastLogLine := ""

	byteCh := byteUpdates
	entryCh := entryUpdates

	logSnapshot := func(force bool) {
		percent := float64(0)
		if contentLength > 0 && downloaded > 0 {
			percent = (float64(downloaded) / float64(contentLength)) * 100
		}

		progressed := percent != lastLoggedPercent || entries != lastLoggedEntries || lastFile != lastLoggedFile
		enoughTime := lastLogTime.IsZero() || time.Since(lastLogTime) >= 30*time.Second
		percentJump := percent >= 0 && lastLoggedPercent >= 0 && (percent-lastLoggedPercent) >= 0.5
		byteJump := contentLength == 0 && lastLoggedBytes >= 0 && (downloaded-lastLoggedBytes) >= 8*1024*1024

		if !force && (!progressed || !(enoughTime || percentJump || byteJump)) {
			return
		}

		line := fmt.Sprintf("tgz import [%s]: %.1f%% (%d/%d bytes) entries=%d last=%s", source, percent, downloaded, contentLength, entries, lastFile)

		// Avoid emitting identical consecutive snapshots so operators do not see doubled lines
		// when the final forced update matches the last timed tick.
		if line == lastLogLine {
			return
		}

		logf("%s", line)
		lastLogLine = line
		lastLoggedBytes = downloaded
		lastLoggedEntries = entries
		lastLoggedFile = lastFile
		lastLoggedPercent = percent
		lastLogTime = time.Now()
	}

	for {
		select {
		case <-ctx.Done():
			return
		case delta, ok := <-byteCh:
			if !ok {
				byteCh = nil
				continue
			}
			downloaded += delta
		case progress, ok := <-entryCh:
			if !ok {
				entryCh = nil
				continue
			}
			entries = progress.entries
			lastFile = progress.filename
		case <-ticker.C:
			logSnapshot(false)
		}

		// When both channels close we break out so the caller sees the done
		// signal instead of blocking forever on a goroutine that cannot progress.
		if byteCh == nil && entryCh == nil {
			break
		}
	}

	logSnapshot(true)
}

// importArchiveFromFile streams a local tgz through the shared parser so offline
// operators can preload bundles without relying on HTTP. The function mirrors
// the remote helper by emitting byte and entry progress over channels, keeping
// the UI responsive on slow disks without extra mutexes.
func importArchiveFromFile(
	ctx context.Context,
	path string,
	trackID string,
	db *database.Database,
	dbType string,
	logf func(string, ...any),
) error {
	if logf == nil {
		logf = func(string, ...any) {}
	}

	// #nosec G304 -- path is supplied by the local -import-tgz-file operator flag.
	file, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("open tgz file: %w", err)
	}
	defer file.Close()

	info, err := file.Stat()
	if err != nil {
		return fmt.Errorf("stat tgz file: %w", err)
	}

	bytesCh := make(chan int64, 256)
	entriesCh := make(chan archiveProgress, 64)
	done := make(chan struct{})
	go logArchiveImportProgress(ctx, logf, path, info.Size(), bytesCh, entriesCh, done)

	reader := &countingReader{r: file, updates: bytesCh}
	bounds, finalTrack, imported, err := processTrackExportArchiveReader(ctx, reader, trackID, db, dbType, entriesCh)
	close(bytesCh)
	close(entriesCh)
	<-done
	if err != nil {
		return fmt.Errorf("local tgz import: %w", err)
	}

	logf("local tgz import complete: imported=%v track=%s bounds=%v", imported, finalTrack, bounds)
	if imported {

	}
	return nil
}

// importArchiveFromURL streams a remote tgz into the existing archive parser so
// operators can refresh a deployment directly from an external weekly bundle.
// The function runs synchronously to match the explicit CLI flag and exits the
// program after finishing, keeping behaviour predictable for automation.
func importArchiveFromURL(
	ctx context.Context,
	sourceURL string,
	trackID string,
	db *database.Database,
	dbType string,
	logf func(string, ...any),
) error {
	if logf == nil {
		logf = func(string, ...any) {}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, sourceURL, nil)
	if err != nil {
		return fmt.Errorf("build request: %w", err)
	}

	client := &http.Client{Timeout: 0}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("download tgz: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("download tgz: unexpected status %s", resp.Status)
	}

	bytesCh := make(chan int64, 256)
	entriesCh := make(chan archiveProgress, 64)
	done := make(chan struct{})
	go logArchiveImportProgress(ctx, logf, sourceURL, resp.ContentLength, bytesCh, entriesCh, done)

	reader := &countingReader{r: resp.Body, updates: bytesCh}
	bounds, finalTrack, imported, err := processTrackExportArchiveReader(ctx, reader, trackID, db, dbType, entriesCh)
	close(bytesCh)
	close(entriesCh)
	<-done
	if err != nil {
		return fmt.Errorf("remote tgz import: %w", err)
	}

	logf("remote tgz import complete: imported=%v track=%s bounds=%v", imported, finalTrack, bounds)
	if imported {

	}
	return nil
}

// startBackgroundArchiveImport kicks off a non-blocking import pipeline so startup
// flags cannot prevent the HTTP listener from coming up. Progress and completion
// are reported through the provided logger, keeping the goroutine simple and free
// of shared state.
func startBackgroundArchiveImport(
	ctx context.Context,
	label string,
	importer func(context.Context) error,
	logf func(string, ...any),
) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		if logf == nil {
			logf = func(string, ...any) {}
		}
		setImportStatus("TGZ", "running")
		logf("background tgz import queued: %s", label)
		if err := importer(ctx); err != nil {
			logf("background tgz import failed (%s): %v", label, err)
			setImportStatus("TGZ", "error")
			return
		}
		logf("background tgz import finished (%s)", label)
		setImportStatus("TGZ", "done")
	}()
	return done
}

// isSingleUserDriver reports whether the selected database driver relies on a
// single process-local connection. We gate import shielding on this so that
// multi-tenant engines like PostgreSQL keep serving traffic while the archive
// loader runs without any extra branching.
func isSingleUserDriver(dbType string) bool {
	switch strings.ToLower(strings.TrimSpace(dbType)) {
	case "sqlite", "chai":
		return true
	default:
		return false
	}
}

// importStillRunning checks the done channel without blocking, letting HTTP
// handlers quickly decide whether to short-circuit DB-heavy paths. Using a
// select keeps the check goroutine-free and stays faithful to "Don't
// communicate by sharing memory; share memory by communicating."
func importStillRunning(done <-chan struct{}) bool {
	if done == nil {
		return false
	}
	select {
	case <-done:
		return false
	default:
		return true
	}
}

// importShield builds a middleware that gently nudges DB-backed HTTP requests
// while an import is inflight against single-user file databases. The earlier
// version deprioritised uploads and URL shortener calls, but now that all
// engines flow through the serialized channel pipeline we can let requests
// proceed with a bounded deadline instead of outright rejecting them. This
// keeps user interactions responsive while still protecting the importer from
// unbounded queues.
// withMinimumDeadline ensures requests get a chance to wait in the serialized
// pipeline instead of failing instantly when an import is running. We only add
// a timeout when the caller has none or when it is too short to let the round-
// robin scheduler pick the job. This keeps the single-writer engines feeling
// multi-user without hiding cancellations from the client. The helper follows
// the Go Proverb "Don't communicate by sharing memory; share memory by
// communicating" by letting the channel-owned pipeline enforce ordering while
// we merely bound total wait time.
func withMinimumDeadline(ctx context.Context, min time.Duration) (context.Context, context.CancelFunc) {
	deadline, ok := ctx.Deadline()
	if ok {
		if time.Until(deadline) >= min {
			// Caller already supplied a generous deadline; keep it.
			return ctx, func() {}
		}
		// Extend only if the existing deadline is shorter than we need while
		// preserving values stored on the incoming context.
		return context.WithTimeout(context.WithoutCancel(ctx), min)
	}
	// No deadline: give the pipeline room to queue the work.
	return context.WithTimeout(ctx, min)
}

func importShield(done <-chan struct{}, dbType string, logf func(string, ...any)) func(http.Handler) http.Handler {
	if !isSingleUserDriver(dbType) || done == nil {
		return nil
	}

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if !importStillRunning(done) {
				next.ServeHTTP(w, r)
				return
			}

			// Keep the middleware non-blocking by always passing work through while
			// allowing enough time for the queue to drain. This mirrors the round-
			// robin lane scheduler in the database package so imports, uploads, and
			// reads all get a turn without starving each other.
			notice := "Идет импорт новых данных; ответы могут задерживаться."
			w.Header().Set("Retry-After", "1")
			w.Header().Set("X-Import-Notice", notice)

			// Give uploads and map queries a healthy window to reach the worker
			// goroutine instead of cancelling after one second when a TGZ import is
			// active. We still cap the wait to avoid hiding client disconnects.
			ctx, cancel := withMinimumDeadline(r.Context(), 2*time.Minute)
			defer cancel()
			next.ServeHTTP(w, r.WithContext(ctx))
		})
	}
}

// mergeBounds combines multiple bounding boxes while tracking whether we already
// have a baseline. This keeps archive imports from misreporting coordinates when
// the first few entries happen to be duplicates.
func mergeBounds(current database.Bounds, incoming database.Bounds, have bool) (database.Bounds, bool) {
	if incoming == (database.Bounds{}) {
		return current, have
	}
	if !have {
		return incoming, true
	}
	if incoming.MinLat < current.MinLat {
		current.MinLat = incoming.MinLat
	}
	if incoming.MinLon < current.MinLon {
		current.MinLon = incoming.MinLon
	}
	if incoming.MaxLat > current.MaxLat {
		current.MaxLat = incoming.MaxLat
	}
	if incoming.MaxLon > current.MaxLon {
		current.MaxLon = incoming.MaxLon
	}
	return current, true
}

func processChichaTrackJSON(
	data []byte,
	trackID string,
	db *database.Database,
	dbType string,
) (database.Bounds, string, error) {
	var payload struct {
		Format     string `json:"format"`
		Version    int    `json:"version"`
		DeviceName string `json:"deviceName"`
		Track      struct {
			TrackID        string   `json:"trackID"`
			DetectorName   string   `json:"detectorName"`
			DetectorType   string   `json:"detectorType"`
			RadiationTypes []string `json:"radiationTypes"`
			DeviceName     string   `json:"deviceName"`
		} `json:"track"`
		Markers []struct {
			Original           *environment.Original `json:"original"`
			ID                 int64                 `json:"id"`
			TrackID            string                `json:"trackID"`
			TimeUnix           int64                 `json:"timeUnix"`
			TimeUTC            string                `json:"timeUTC"`
			Lat                float64               `json:"lat"`
			Lon                float64               `json:"lon"`
			AltitudeM          *float64              `json:"altitudeM"`
			DoseMicroSvH       float64               `json:"doseRateMicroSvH"`
			DoseMicroRoentgenH float64               `json:"doseRateMicroRh"`
			DoseMilliSvH       float64               `json:"doseRateMilliSvH"`
			DoseMilliRH        float64               `json:"doseRateMilliRH"`
			CountRateCPS       *float64              `json:"countRateCPS"`
			SpeedMS            float64               `json:"speedMS"`
			SpeedKMH           float64               `json:"speedKMH"`
			TemperatureC       *float64              `json:"temperatureC"`
			HumidityPercent    *float64              `json:"humidityPercent"`
			DetectorName       string                `json:"detectorName"`
			DetectorType       string                `json:"detectorType"`
			RadiationTypes     []string              `json:"radiationTypes"`
		} `json:"markers"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return database.Bounds{}, trackID, errNotChichaTrackJSON
	}
	if !strings.EqualFold(payload.Format, "chicha-track-json") {
		return database.Bounds{}, trackID, errNotChichaTrackJSON
	}
	if len(payload.Markers) == 0 {
		return database.Bounds{}, trackID, fmt.Errorf("chicha track json: no markers")
	}

	candidateTrackID := strings.TrimSpace(payload.Track.TrackID)
	defaultDetectorType := strings.TrimSpace(payload.Track.DetectorType)
	defaultDetectorName := strings.TrimSpace(payload.Track.DetectorName)
	defaultRadiation := normalizeRadiationList(payload.Track.RadiationTypes)
	defaultDeviceName := strings.TrimSpace(payload.Track.DeviceName)
	if defaultDeviceName == "" {
		defaultDeviceName = strings.TrimSpace(payload.DeviceName)
	}

	markers := make([]database.Marker, 0, len(payload.Markers))
	for _, item := range payload.Markers {
		dose := item.DoseMicroSvH
		if dose == 0 && item.DoseMicroRoentgenH != 0 {
			dose = item.DoseMicroRoentgenH / microRoentgenPerMicroSievert
		}
		if dose == 0 && item.DoseMilliSvH != 0 {
			dose = item.DoseMilliSvH * 1000.0
		}
		if dose == 0 && item.DoseMilliRH != 0 {
			dose = item.DoseMilliRH * 10.0
		}

		speed := item.SpeedMS
		if speed == 0 && item.SpeedKMH != 0 {
			speed = item.SpeedKMH / 3.6
		}

		detectorName := strings.TrimSpace(item.DetectorName)
		if detectorName == "" {
			detectorName = defaultDetectorName
		}

		detector := strings.TrimSpace(item.DetectorType)
		if detector == "" {
			detector = defaultDetectorType
		}
		if detector == "" {
			detector = detectorTypeFromName(detectorName)
		}

		radiationList := normalizeRadiationList(item.RadiationTypes)
		if len(radiationList) == 0 {
			radiationList = defaultRadiation
		}

		deviceName := strings.TrimSpace(defaultDeviceName)

		var altitude float64
		var altitudeValid bool
		if item.AltitudeM != nil {
			altitude = *item.AltitudeM
			altitudeValid = true
		}
		var temperature float64
		var temperatureValid bool
		if item.TemperatureC != nil {
			temperature = *item.TemperatureC
			temperatureValid = true
		}
		var humidity float64
		var humidityValid bool
		if item.HumidityPercent != nil {
			humidity = *item.HumidityPercent
			humidityValid = true
		}

		original := item.Original
		if original != nil {
			original.PublicDeviceID = false
		}
		if original == nil {
			original = &environment.Original{Format: "chicha-track-json", Altitude: item.AltitudeM, Temperature: item.TemperatureC, Humidity: item.HumidityPercent, CountRate: item.CountRateCPS}
		}
		ts := orbit.NormalizeImportTime(original, item.TimeUnix, item.TimeUTC)
		orbit.CaptureSource(original, item.SpeedMS, item.SpeedKMH)
		markers = append(markers, database.Marker{
			Original:         original,
			ID:               0,
			DoseRate:         dose,
			Date:             ts,
			Lon:              item.Lon,
			Lat:              item.Lat,
			CountRate:        environment.Value(item.CountRateCPS),
			Speed:            speed,
			Altitude:         altitude,
			Temperature:      temperature,
			Humidity:         humidity,
			Detector:         detector,
			Radiation:        strings.Join(radiationList, ","),
			DeviceName:       deviceName,
			AltitudeValid:    altitudeValid,
			TemperatureValid: temperatureValid,
			HumidityValid:    humidityValid,
		})

		if candidateTrackID == "" {
			candidateTrackID = strings.TrimSpace(item.TrackID)
		}
	}

	if candidateTrackID != "" {
		trackID = candidateTrackID
	}

	if defaultDeviceName != "" {
		logT(trackID, "ChichaJSON", "device name: %s", defaultDeviceName)
	}

	logT(trackID, "ChichaJSON", "parsed %d markers", len(markers))
	return processAndStoreMarkers(markers, trackID, db, dbType)
}

func normalizeRadiationList(values []string) []string {
	if len(values) == 0 {
		return nil
	}
	seen := make(map[string]struct{})
	out := make([]string, 0, len(values))
	for _, raw := range values {
		channel := strings.ToLower(strings.TrimSpace(raw))
		if channel == "" {
			continue
		}
		if _, ok := seen[channel]; ok {
			continue
		}
		seen[channel] = struct{}{}
		out = append(out, channel)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// detectorTypeFromName extracts the type hint that we encode into detectorName
// during export. We slice on the first ':' because stableDetectorName prefixes
// the trackID before the reported detector model.
func detectorTypeFromName(detectorName string) string {
	detectorName = strings.TrimSpace(detectorName)
	if detectorName == "" {
		return ""
	}
	if idx := strings.Index(detectorName, ":"); idx >= 0 && idx+1 < len(detectorName) {
		candidate := strings.TrimSpace(detectorName[idx+1:])
		if candidate != "" {
			return candidate
		}
	}
	return ""
}

// parseBGeigieCoord parses coordinates that may have hemisphere suffix.
func parseBGeigieCoord(s string) float64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	r := s[len(s)-1]
	if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') {
		base := s[:len(s)-1]
		v, _ := strconv.ParseFloat(base, 64)
		switch strings.ToUpper(string(r)) {
		case "S", "W":
			return -v
		default:
			return v
		}
	}
	v, _ := strconv.ParseFloat(s, 64)
	return v
}

// parseDMM parses degrees+minutes (DDMM.MMMM or DDDMM.MMMM) with hemisphere.
func parseDMM(val, hemi string, degDigits int) float64 {
	val = strings.TrimSpace(val)
	hemi = strings.TrimSpace(hemi)
	if val == "" {
		return 0
	}
	f, err := strconv.ParseFloat(val, 64)
	if err != nil {
		return 0
	}
	deg := int(f / 100.0)
	minutes := f - float64(deg*100)
	d := float64(deg) + minutes/60.0
	switch strings.ToUpper(hemi) {
	case "S", "W":
		d = -d
	}
	if degDigits == 2 {
		if d < -90 || d > 90 {
			return 0
		}
	} else {
		if d < -180 || d > 180 {
			return 0
		}
	}
	return d
}

// processAndStoreMarkers is the common pipeline:
// 0. bbox calculation             • O(N)
// 1. fast duplicate-track probe   • O(K·q), K ≪ N (early-exit)
// 2. assign final TrackID         • O(N)
// 3. basic filters                • O(N)
// 4. speed calculation            • O(N)
// 5. pre-compute 20 zoom levels   • O(N) parallel
// 6. batch-insert into DB         • one transaction, multi-row VALUES
//
// Concurrency-friendly: no mutexes; DB/sql pool handles connection safety.
func processAndStoreMarkers(
	markers []database.Marker,
	initTrackID string, // initially generated ID
	db *database.Database,
	dbType string,
) (database.Bounds, string, error) {
	// Keep legacy callers working by delegating to the context-aware variant.
	return processAndStoreMarkersWithContext(context.Background(), markers, initTrackID, db, dbType)
}

func processAndStoreMarkersWithContext(
	ctx context.Context,
	markers []database.Marker,
	initTrackID string, // initially generated ID
	db *database.Database,
	dbType string,
) (database.Bounds, string, error) {
	return processAndStoreMarkersWithContextOptions(ctx, markers, initTrackID, db, dbType, true, database.WorkloadUserUpload)
}

// processAndStoreMarkersWithContextFixedID stores markers without probing for
// an existing track ID so external loaders can preserve the upstream identity.
func processAndStoreMarkersWithContextFixedID(
	ctx context.Context,
	markers []database.Marker,
	initTrackID string,
	db *database.Database,
	dbType string,
) (database.Bounds, string, error) {
	return processAndStoreMarkersWithContextOptions(ctx, markers, initTrackID, db, dbType, false, database.WorkloadUserUpload)
}

func processAndStoreMarkersWithContextOptions(
	ctx context.Context,
	markers []database.Marker,
	initTrackID string,
	db *database.Database,
	dbType string,
	probeExisting bool,
	insertLane database.WorkloadKind,
	archiveSpeeds ...map[database.ArchiveMeasurement]float64,
) (database.Bounds, string, error) {

	// ── step 0: bounding box (cheap) ────────────────────────────────
	bbox := database.Bounds{MinLat: 90, MinLon: 180, MaxLat: -90, MaxLon: -180}
	for _, m := range markers {
		if err := observeContext(ctx); err != nil {
			return bbox, initTrackID, err
		}
		if m.Lat < bbox.MinLat {
			bbox.MinLat = m.Lat
		}
		if m.Lat > bbox.MaxLat {
			bbox.MaxLat = m.Lat
		}
		if m.Lon < bbox.MinLon {
			bbox.MinLon = m.Lon
		}
		if m.Lon > bbox.MaxLon {
			bbox.MaxLon = m.Lon
		}
	}

	trackID := initTrackID

	// ── step 1: fast probe instead of full-scan ─────────────────────
	// Limit DB random lookups to a tiny sample (e.g. 128 points).
	if err := observeContext(ctx); err != nil {
		return bbox, trackID, err
	}
	if probeExisting {
		var existing string
		var err error
		source := "uploaded-original"
		if len(markers) > 0 && environment.IsSafecastLogFormat(environment.Value(markers[0].Original).Format) {
			source = "safecast:uploaded-log"
			existing, err = findSafecastTrack(ctx, db, markers, false, true)
		} else {
			if len(markers) > 0 && environment.Value(markers[0].Original).Source == "safecast-kml" {
				existing, err = findSafecastTrack(ctx, db, markers, true, true)
				if err == nil && existing != "" {
					return bbox, existing, reconcileSafecastKML(ctx, db, existing, markers)
				}
			}
			if err == nil {
				probe := pickIdentityProbe(markers, 128)
				existing, err = db.DetectExistingTrackID(probe, min(10, len(probe)), dbType)
			}
		}
		if err != nil {
			return bbox, trackID, err
		} else if existing != "" {
			logT(trackID, "Store", "⚠ detected existing trackID %s — reusing", existing)
			return bbox, existing, reconcileExistingTrack(ctx, db, existing, source, markers, true, nil)
		} else {
			logT(trackID, "Store", "unique track, proceed with new trackID (%s)", trackID)
		}
	} else {
		logT(trackID, "Store", "skip duplicate probe; preserving upstream track ID")
	}

	// ── step 2: attach FINAL TrackID ────────────────────────────────
	for i := range markers {
		if err := observeContext(ctx); err != nil {
			return bbox, trackID, err
		}
		markers[i].TrackID = trackID
	}

	orbitalCandidate := orbit.IsLegacyTrack(trackID)
	for index := range markers {
		marker := &markers[index]
		applyOriginalMetadata(marker)
		orbitalCandidate = orbitalCandidate || marker.Transport == database.OrbitTransport ||
			(marker.Original != nil && marker.Original.Format == "nasa-radlab-csv") ||
			orbit.IsISSDetector(marker.Detector) || orbit.IsISSDetector(marker.DeviceName)
	}

	// ── step 3: light filters ───────────────────────────────────────
	markers = filterZeroMarkers(markers)
	if err := observeContext(ctx); err != nil {
		return bbox, trackID, err
	}
	markers = filterInvalidDateMarkers(markers)
	if len(markers) == 0 {
		return bbox, trackID, fmt.Errorf("all markers filtered out")
	}

	// ── step 4: speed calculation (pure Go) ─────────────────────────
	if orbitalCandidate {
		markers = calculateSpeedForMarkers(markers)
	} else {
		markers = calculateTerrestrialSpeed(markers)
	}
	orbital := markers[0].Transport == database.OrbitTransport
	if orbital && probeExisting {
		compactID := orbit.CompactTrackID(markers)
		if compactID != trackID {
			exists, err := db.TrackExists(ctx, compactID, dbType)
			if err != nil {
				return bbox, trackID, err
			}
			if exists {
				return bbox, trackID, fmt.Errorf("orbital track ID %s is already in use", compactID)
			}
			trackID = compactID
			for index := range markers {
				markers[index].TrackID = trackID
			}
		}
	}

	// Keep the track registry in sync so pagination queries avoid expensive DISTINCT scans.
	if err := db.EnsureTrackPresence(ctx, trackID, dbType); err != nil {
		return bbox, trackID, err
	}

	if !orbital && len(archiveSpeeds) != 0 && len(archiveSpeeds[0]) != 0 {
		for index, marker := range markers {
			if previousSpeed, known := archiveSpeeds[0][database.ArchiveMeasurementOf(marker)]; known {
				markers[index].Speed = previousSpeed
			}
		}
	}
	if err := observeContext(ctx); err != nil {
		return bbox, trackID, err
	}

	// ── step 5: build aggregates for 20 zooms — O(N)+goroutines ─────
	if err := observeContext(ctx); err != nil {
		return bbox, trackID, err
	}
	// We keep the raw zoom=0 markers in front so downstream exports
	// retain the exact coordinates users uploaded while still storing
	// clustered variants for map views. Mixing raw and aggregates was
	// the root cause of shifted coordinates in legacy .cim exports
	// because the database lacked an unsmoothed copy to serialize.
	allZoom := append(markers, precomputeMarkersForAllZoomLevels(markers)...)
	logT(trackID, "Store", "precomputed %d zoom-markers", len(allZoom))

	progressCh := make(chan database.MarkerBatchProgress, 16)
	progressDone := make(chan struct{})

	go func(total int) {
		defer close(progressDone)
		started := time.Now()
		lastLog := time.Time{}
		for p := range progressCh {
			if lastLog.IsZero() || time.Since(lastLog) >= 5*time.Second || p.Done >= total {
				logT(trackID, "Store", "storing markers %d/%d (+%d via %s) in %s elapsed %s",
					p.Done, p.Total, p.Batch, p.Mode, p.Duration.Truncate(time.Millisecond),
					time.Since(started).Truncate(time.Second))
				lastLog = time.Now()
			}
		}
	}(len(allZoom))

	// ── step 6: single transaction + multi-row VALUES ───────────────
	if err := observeContext(ctx); err != nil {
		close(progressCh)
		<-progressDone
		return bbox, trackID, err
	}
	if strings.EqualFold(dbType, "clickhouse") {
		if err := db.InsertMarkersBulk(ctx, nil, allZoom, dbType, 1000, progressCh, insertLane); err != nil {
			close(progressCh)
			<-progressDone
			return bbox, trackID, fmt.Errorf("bulk insert: %w", err)
		}
	} else {
		useTx := !(strings.EqualFold(dbType, "sqlite") || strings.EqualFold(dbType, "chai"))
		var tx *sql.Tx
		var err error
		if useTx {
			tx, err = db.DB.Begin()
			if err != nil {
				close(progressCh)
				<-progressDone
				return bbox, trackID, err
			}
			// Keep bulk insert batches in one transaction to avoid per-chunk commits.
			if err := observeContext(ctx); err != nil {
				_ = tx.Rollback()
				close(progressCh)
				<-progressDone
				return bbox, trackID, err
			}
		}
		if err := db.InsertMarkersBulk(ctx, tx, allZoom, dbType, 1000, progressCh, insertLane); err != nil {
			if tx != nil {
				_ = tx.Rollback()
			}
			close(progressCh)
			<-progressDone
			return bbox, trackID, fmt.Errorf("bulk insert: %w", err)
		}
		if tx != nil {
			if err := tx.Commit(); err != nil {
				close(progressCh)
				<-progressDone
				return bbox, trackID, err
			}
		}
	}

	close(progressCh)
	<-progressDone

	logT(trackID, "Store", "✔ stored (new %d markers)", len(allZoom))
	if orbital {
		if err := db.PublishOrbit(ctx, trackID); err != nil {
			return bbox, trackID, err
		}
	} else {
		var evidence database.SpaceTrackEvidence
		var geoid markerGeoid
		for _, marker := range markers {
			updateSpaceEvidence(&evidence, environment.Value(marker.Original), marker, &geoid)
		}
		if evidence.Qualifies() {
			if err := db.SaveSpaceTrack(ctx, trackID, evidence); err != nil {
				return bbox, trackID, err
			}
		}
		if insertLane == database.WorkloadUserUpload {
			if err := db.QueueTrackRefresh(context.Background(), trackID); err != nil {
				logT(trackID, "DEM", "queue elevation: %v", err)
			}
		}
	}
	return bbox, trackID, nil
}

func reconcileSafecastKML(ctx context.Context, store *database.Database, track string, incoming []database.Marker) error {
	original, err := safecastStoredTrack(ctx, store, track)
	if err != nil {
		return err
	}
	offset, confirmed, err := safecastAlignment(incoming, original)
	if err != nil {
		return err
	}
	if !confirmed {
		return fmt.Errorf("KML no longer matches Safecast track %s", track)
	}
	if offset == 0 {
		return reconcileExistingTrack(ctx, store, track, "uploaded-kml", incoming, true, nil)
	}
	if _, err := recoverOriginalMeasurementsAtOffset(ctx.Done(), store, track, "uploaded-kml", incoming, -offset, nil); err != nil {
		return err
	}
	return finishTrackReconciliation(ctx, store, track, true)
}

func mergeSafecastDuplicate(ctx context.Context, store *database.Database, client *safecastimport.Client, sourceID, first, second string, apply bool, out io.Writer) error {
	firstReference, err := store.ResolveTrackReference(ctx, first)
	if err != nil {
		return err
	}
	secondReference, err := store.ResolveTrackReference(ctx, second)
	if err != nil {
		return err
	}
	if firstReference.StorageID == secondReference.StorageID {
		_, err := fmt.Fprintf(out, "Треки уже объединены под ID %s.\n", firstReference.StorageID)
		return err
	}
	original, err := loadSyncSource(ctx, "safecast", sourceID, client, nil)
	if err != nil {
		return err
	}
	return consolidateSafecastTracks(ctx, store, sourceID, firstReference.StorageID, secondReference.StorageID, original, apply, out)
}

func consolidateSafecastTracks(ctx context.Context, store *database.Database, sourceID, first, second string, original []database.Marker, apply bool, out io.Writer) error {
	tracks := [2]string{first, second}
	var offsets [2]int64
	var firstIDs [2]int64
	for index, track := range tracks {
		saved, err := safecastStoredTrack(ctx, store, track)
		if err != nil {
			return err
		}
		offset, aligned, err := safecastAlignment(saved, original)
		if err != nil {
			return err
		}
		if _, identical := safecastDuplicatePairs(saved, original, offset); !aligned || !identical || min(len(saved), len(original)) < 10 {
			return fmt.Errorf("track %s does not sufficiently match Safecast LOG %s by time, position and radiation", track, sourceID)
		}
		offsets[index], firstIDs[index] = offset, saved[0].ID
	}
	if firstIDs[1] < firstIDs[0] {
		return mergeStoredSafecast(ctx, store, sourceID, second, first, offsets[0]-offsets[1], apply, out)
	}
	return mergeStoredSafecast(ctx, store, sourceID, first, second, offsets[1]-offsets[0], apply, out)
}

func mergeStoredSafecast(ctx context.Context, store *database.Database, sourceID, canonical, duplicate string, offset int64, apply bool, out io.Writer) error {
	kept, err := loadRawMarkersForZoomRebuild(ctx, store, store.Driver, canonical)
	if err != nil {
		return err
	}
	redundant, err := loadRawMarkersForZoomRebuild(ctx, store, store.Driver, duplicate)
	if err != nil {
		return err
	}
	matches, identical := safecastDuplicatePairs(redundant, kept, offset)
	if !identical {
		return fmt.Errorf("tracks %s and %s do not sufficiently match by time, position and radiation", canonical, duplicate)
	}
	keptDetails, err := store.LoadEnvironmentDetails(ctx, kept, database.WorkloadEnvironment)
	if err != nil {
		return err
	}
	details, err := store.LoadEnvironmentDetails(ctx, redundant, database.WorkloadEnvironment)
	if err != nil {
		return err
	}
	var heights, enriched int
	var moved []database.Marker
	points := make([]database.SafecastMergePoint, len(redundant))
	for index, match := range matches {
		source := environment.Value(details[index].Original)
		if source.Format == "kml" && source.Datum == "" {
			source.Altitude = nil
		}
		point := database.SafecastMergePoint{Duplicate: redundant[index], Details: details[index]}
		if match < 0 {
			marker := redundant[index]
			marker.TrackID, marker.Date = canonical, marker.Date-offset
			point.Moved = &marker
			moved = append(moved, marker)
			if environment.UsableAltitude(source) {
				heights++
			}
		} else {
			point.Canonical = kept[match]
			original := environment.Value(keptDetails[match].Original)
			origin := "merged-kml:" + duplicate
			if environment.IsSafecastLogFormat(source.Format) {
				origin = "safecast:merged-log:" + duplicate
			}
			if fillOriginal(&original, source, origin) {
				point.Recovered = &original
				keptDetails[match].Original = &original
				card := environment.AltitudeForMarker(keptDetails[match], nil)
				point.Card = &card
				enriched++
			}
			if environment.UsableAltitude(original) {
				heights++
			}
		}
		points[index] = point
	}
	if _, err := fmt.Fprintf(out, "Safecast %s — %d совпадений, %d точек с GPS-высотой, %d точек дополнено, %d уникальных точек перенесено. Основной трек %s, ссылка %s сохранится.\n",
		sourceID, len(points)-len(moved), heights, enriched, len(moved), canonical, duplicate); err != nil {
		return err
	}
	if !apply {
		return nil
	}
	var layers []database.Marker
	if len(moved) != 0 {
		layers = precomputeMarkersForAllZoomLevels(append(slices.Clone(kept), moved...))
		for index := range layers {
			layers[index].ID = 0
		}
	}
	if err := store.MergeSafecastDuplicate(ctx, canonical, duplicate, sourceID, kept, points, layers); err != nil {
		return err
	}
	if err := projectSpaceTrack(ctx, store, canonical); err != nil {
		return err
	}
	logT(canonical, "Safecast", "merged duplicate %s (%d matches, %d unique points)", duplicate, len(points)-len(moved), len(moved))
	_, err = fmt.Fprintln(out, "Треки объединены.")
	return err
}

// =====================
// NASA RadLab archive
// =====================

const (
	radLabProgressKind = "radlab-progress-v2"
	radLabDigestKind   = "radlab-window-digest-v2"
	radLabTrackKind    = "radlab-month-track"
)

type radLabProgress struct {
	Next, Until, RecentAt, RetryAt time.Time
	Finished                       bool
	SessionID                      string `json:"sessionID,omitempty"`
}

type radLabRequest struct {
	mode, sessionID string
	stop            <-chan struct{}
	out             io.Writer
	reply           chan<- error
}

func radLabFirstMonth() time.Time {
	return time.Date(2006, time.January, 1, 0, 0, 0, 0, time.UTC)
}

func loadRadLabProgress(boundary context.Context, store *database.Database, key string) (radLabProgress, error) {
	var progress radLabProgress
	records, err := store.EnvironmentRecords(boundary, radLabProgressKind, []string{key}, database.WorkloadArchive)
	if err == nil && records[key] != nil {
		err = json.Unmarshal(records[key], &progress)
	}
	return progress, err
}

func saveRadLabProgress(boundary context.Context, store *database.Database, key string, progress radLabProgress, out io.Writer) error {
	label := "контрольная точка " + progress.Next.Format("2006-01")
	return retryRadLabStorage(boundary.Done(), label, out, func() error {
		return store.SaveEnvironmentRecords(boundary, radLabProgressKind, []database.EnvironmentRecord{{Key: key, Payload: progress}})
	})
}

func startRadLabImport(stop <-chan struct{}, store *database.Database, client *http.Client, automatic bool) (chan<- radLabRequest, <-chan struct{}) {
	requests := make(chan radLabRequest)
	done := make(chan struct{})
	go func() {
		defer close(done)
		boundary, cancel := context.WithCancel(context.Background())
		defer cancel()
		go cancelOnSessionClose(stop, boundary.Done(), cancel)

		var poll <-chan time.Time
		if automatic {
			poll = time.After(0)
		}
		for {
			select {
			case <-stop:
				return
			case request := <-requests:
				runRadLabRequest(boundary, store, client, request)
			case <-poll:
				delay, err := pollRadLab(boundary, store, client, time.Now())
				if err != nil {
					if boundary.Err() != nil {
						return
					}
					log.Printf("RadLab: %v", err)
					setImportStatus("ISS", "retry")
					delay = radLabRetryDelay(err)
					if delay == 0 {
						delay = archivePollInterval
					}
				}
				poll = time.After(delay)
			}
		}
	}()
	return requests, done
}

func runRadLabRequest(parent context.Context, store *database.Database, client *http.Client, request radLabRequest) {
	boundary, cancel := context.WithCancel(parent)
	defer cancel()
	go cancelOnSessionClose(request.stop, boundary.Done(), cancel)
	err := boundary.Err()
	if err == nil {
		err = syncRadLabArchive(boundary, store, client, request.mode, request.sessionID, request.out, time.Now())
	}
	request.reply <- err
}

func radLabSyncProgress(boundary context.Context, store *database.Database) (tracksync.ArchiveProgress, error) {
	progress, err := loadRadLabProgress(boundary, store, "manual")
	info := tracksync.ArchiveProgress{Finished: progress.Finished, SessionID: progress.SessionID}
	if err == nil && !progress.Next.IsZero() && !progress.Finished {
		info.Resume = fmt.Sprintf("NASA RadLab: продолжение с %s.\n", progress.Next.Format("2006-01"))
	}
	return info, err
}

func syncRadLabArchive(boundary context.Context, store *database.Database, client *http.Client, mode, sessionID string, out io.Writer, now time.Time) error {
	const key = "manual"
	progress, err := loadRadLabProgress(boundary, store, key)
	if err != nil {
		return err
	}
	if mode == "restart" || progress.SessionID != sessionID || progress.Next.IsZero() || progress.Finished {
		progress = radLabProgress{Next: radLabFirstMonth(), SessionID: sessionID}
	}
	progress.Until = now.UTC().Truncate(time.Second)
	if err := saveRadLabProgress(boundary, store, key, progress, out); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, "NASA RadLab: %s — %s UTC.\n", progress.Next.Format(time.DateOnly), progress.Until.Format(time.DateTime)); err != nil {
		return err
	}
	for progress.Next.Before(progress.Until) {
		next := progress.Next.AddDate(0, 1, 0)
		end := minTime(next, progress.Until)
		month := progress.Next.Format("2006-01")
		if _, err := fmt.Fprintf(out, "NASA RadLab: %s.\n", month); err != nil {
			return err
		}
		for {
			if delay := time.Until(progress.RetryAt); delay > 0 {
				timer := time.NewTimer(delay)
				select {
				case <-boundary.Done():
					timer.Stop()
					return boundary.Err()
				case <-timer.C:
				}
			}
			err := syncRadLabWindow(boundary, store, client, month, progress.Next, end, out)
			if err == nil {
				break
			}
			if delay := radLabRetryDelay(err); delay > 0 && boundary.Err() == nil {
				progress.RetryAt = time.Now().UTC().Add(delay)
				if err := saveRadLabProgress(boundary, store, key, progress, out); err != nil {
					return err
				}
				if _, err := fmt.Fprintf(out, "NASA RadLab: %v. Повтор после %s.\n", err, progress.RetryAt.Format(time.RFC3339)); err != nil {
					return err
				}
				continue
			}
			return fmt.Errorf("NASA RadLab %s: %w", month, err)
		}
		progress.Next = next
		progress.RetryAt = time.Time{}
		progress.Finished = !next.Before(progress.Until)
		if err := saveRadLabProgress(boundary, store, key, progress, out); err != nil {
			return err
		}
	}
	_, err = fmt.Fprintln(out, "NASA RadLab: сверка завершена.")
	return err
}

func radLabRetryDelay(err error) time.Duration {
	var status *importhttp.StatusError
	var network net.Error
	if errors.As(err, &status) && (status.Code == http.StatusTooManyRequests || status.Code >= 500) {
		now := time.Now()
		return max(time.Minute, status.RetryAt(now).Sub(now))
	}
	if errors.As(err, &network) {
		return time.Minute
	}
	return 0
}

// A serialization failure aborts the transaction. Retry from durable state
// while keeping the downloaded observations in the owner's current session.
func retryRadLabStorage(stop <-chan struct{}, operation string, out io.Writer, save func() error) error {
	delay := 250 * time.Millisecond
	for attempt := 2; ; attempt++ {
		select {
		case <-stop:
			return context.Canceled
		default:
		}
		err := save()
		var failure interface{ SQLState() string }
		if !errors.As(err, &failure) || failure.SQLState() != "40001" {
			return err
		}
		if _, err := fmt.Fprintf(out, "NASA RadLab %s: конфликт записи PostgreSQL (40001). Попытка %d через %s.\n",
			operation, attempt, delay); err != nil {
			return err
		}
		timer := time.NewTimer(delay)
		select {
		case <-stop:
			timer.Stop()
			return context.Canceled
		case <-timer.C:
		}
		delay = min(2*delay, 30*time.Second)
	}
}

func minTime(first, second time.Time) time.Time {
	if first.Before(second) {
		return first
	}
	return second
}

// Poll one month at a time so an operator can take over at a durable boundary.
func pollRadLab(boundary context.Context, store *database.Database, client *http.Client, now time.Time) (time.Duration, error) {
	const key = "automatic"
	progress, err := loadRadLabProgress(boundary, store, key)
	if err != nil {
		return 0, err
	}
	now = now.UTC().Truncate(time.Second)
	month := radlabimport.Month(now)
	setImportStatus("ISS", "refresh")
	var refreshedPrevious bool
	if !now.Before(progress.RecentAt) {
		for current := month; !current.Before(month.AddDate(0, 0, -7)); current = current.AddDate(0, -1, 0) {
			if err := syncRadLabWindow(boundary, store, client, current.Format("2006-01"), current, minTime(now, current.AddDate(0, 1, 0)), log.Writer()); err != nil {
				return 0, err
			}
			refreshedPrevious = !current.Equal(month)
		}
		progress.RecentAt = now.Add(archivePollInterval)
	}
	if progress.Next.Before(radLabFirstMonth()) {
		progress.Next = month.AddDate(0, -1, 0)
	}
	target := progress.Next
	if !refreshedPrevious || !target.Equal(month.AddDate(0, -1, 0)) {
		if err := syncRadLabWindow(boundary, store, client, target.Format("2006-01"), target, minTime(now, target.AddDate(0, 1, 0)), log.Writer()); err != nil {
			return 0, err
		}
	}
	progress.Next = target.AddDate(0, -1, 0)
	progress.Finished = progress.Finished || progress.Next.Before(radLabFirstMonth())
	if err := saveRadLabProgress(boundary, store, key, progress, log.Writer()); err != nil {
		return 0, err
	}
	setImportStatus("ISS", "idle")
	if progress.Finished {
		return archivePollInterval, nil
	}
	return 0, nil
}

func syncRadLabWindow(boundary context.Context, store *database.Database, client *http.Client, key string, from, until time.Time, out io.Writer) error {
	digest := sha256.New()
	_, _ = fmt.Fprint(digest, from.Unix())
	observations := make(map[radlabimport.Series][]radlabimport.Sample)
	for start := from; start.Before(until); {
		end := start.AddDate(0, 0, 7)
		if end.After(until) {
			end = until
		}
		batch, err := radlabimport.Fetch(boundary, client, start, end)
		if err != nil {
			return fmt.Errorf("%s to %s: %w", start.Format(time.DateOnly), end.Format(time.DateOnly), err)
		}
		_, _ = digest.Write(batch.Digest[:])
		for series, samples := range batch.Series {
			observations[series] = append(observations[series], samples...)
		}
		start = end
	}
	revision := fmt.Sprintf("%x", digest.Sum(nil))
	return retryRadLabStorage(boundary.Done(), key, out, func() error {
		return saveRadLabWindow(boundary, store, key, revision, from, until, observations)
	})
}

func saveRadLabWindow(boundary context.Context, store *database.Database, key, revision string, from, until time.Time,
	observations map[radlabimport.Series][]radlabimport.Sample) error {
	saved, err := store.EnvironmentRecords(boundary, radLabDigestKind, []string{key}, database.WorkloadArchive)
	if err != nil {
		return err
	}
	if string(saved[key]) == strconv.Quote(revision) {
		return nil
	}
	month := radlabimport.Month(from)
	if err := radlabimport.SaveMonth(boundary, store, month, observations); err != nil {
		return err
	}
	iss := make(map[radlabimport.Dataset][]radlabimport.Sample)
	for series, samples := range observations {
		if !strings.EqualFold(series.Spacecraft, "ISS") || !strings.EqualFold(series.Body, "Earth") {
			continue
		}
		for _, sample := range samples {
			if sample.Mappable {
				iss[series.Dataset] = append(iss[series.Dataset], sample)
			}
		}
	}
	if len(iss) > 0 {
		if err := storeRadLabWindow(boundary, store, month, from, until, iss); err != nil {
			return err
		}
	}
	if err := store.SaveEnvironmentRecords(boundary, radLabDigestKind, []database.EnvironmentRecord{{Key: key, Payload: revision}}); err != nil {
		return err
	}
	if len(observations) > 0 {
		log.Printf("RadLab %s: %d instrument series, %d ISS datasets with map points", key, len(observations), len(iss))
	}
	return nil
}

func storeRadLabWindow(boundary context.Context, store *database.Database, month, from, until time.Time, samples map[radlabimport.Dataset][]radlabimport.Sample) error {
	// A RadLab dataset has one position and set of measurement fields per instant.
	// Keep the first occurrence of identical rows and surface conflicting rows.
	pending := make(map[radlabimport.Dataset]map[int64]radlabimport.Sample, len(samples))
	monthlyTracks := make(map[string]bool, len(samples))
	for dataset, observations := range samples {
		byInstant := make(map[int64]radlabimport.Sample, len(observations))
		for _, sample := range observations {
			if previous, found := byInstant[sample.Millis]; found {
				if preferRadLabSample(previous, sample) {
					continue
				}
			}
			byInstant[sample.Millis] = sample
		}
		pending[dataset] = byInstant
		monthlyTracks[dataset.TrackID(month)] = true
	}

	legacy, err := store.RadLabLegacyTracks(boundary, from.Unix(), until.Unix())
	if err != nil {
		return err
	}
	for _, track := range legacy {
		if monthlyTracks[track] {
			continue
		}
		previous, err := loadRawMarkersForZoomRebuild(boundary, store, store.Driver, track)
		if err != nil {
			return err
		}
		if err := loadOrbitalSourceMetadata(boundary, store, previous); err != nil {
			return err
		}
		dataset := radLabStoredDataset(track, previous)
		if len(pending[dataset]) == 0 {
			continue
		}
		if err := mergeRadLabTrack(boundary, store, track, month, dataset, previous, pending[dataset], false); err != nil {
			return err
		}
	}
	for dataset, observations := range pending {
		if len(observations) == 0 {
			continue
		}
		track := dataset.TrackID(month)
		previous, err := loadRawMarkersForZoomRebuild(boundary, store, store.Driver, track)
		if err != nil {
			return err
		}
		if len(previous) > 0 && radLabStoredDataset(track, previous) != dataset {
			return fmt.Errorf("RadLab monthly ID %s is already in use", track)
		}
		if err := mergeRadLabTrack(boundary, store, track, month, dataset, previous, observations, true); err != nil {
			return err
		}
		if err := store.SaveEnvironmentRecords(boundary, radLabTrackKind, []database.EnvironmentRecord{{Key: track, Payload: dataset}}); err != nil {
			return err
		}
	}
	return nil
}

// The archive retains all observations. The existing ISS track projection
// selects a single sample for each instant and prefers measured equivalent dose.
func preferRadLabSample(first, second radlabimport.Sample) bool {
	equivalent := func(sample radlabimport.Sample) bool {
		dose := environment.Number(sample.EquivalentDose)
		return dose != nil && *dose >= 0
	}
	if equivalent(first) != equivalent(second) {
		return equivalent(first)
	}
	fields := func(sample radlabimport.Sample) string {
		return strings.Join([]string{sample.Timestamp, sample.Family, sample.Latitude, sample.Longitude,
			sample.AltitudeKM, sample.EquivalentDose, sample.AbsorbedDose, sample.Flux}, "\x00")
	}
	return fields(first) <= fields(second)
}

func radLabStoredDataset(track string, markers []database.Marker) radlabimport.Dataset {
	for _, marker := range markers {
		if orbit.IsRadLabISS(marker.Original) {
			fields := marker.Original.Provenance
			return radlabimport.Dataset{Instrument: fields["instrument_id"], Module: radlabimport.NormalizeModule(fields["module"])}
		}
	}
	if orbit.Confirmed(track, markers) {
		switch orbit.DetectorPrefix(markers) {
		case "iss / dostel1 / columbus":
			return radlabimport.Dataset{Instrument: "DosTel1", Module: "Columbus"}
		case "iss / dostel2 / columbus":
			return radlabimport.Dataset{Instrument: "DosTel2", Module: "Columbus"}
		case "iss / lidal / columbus":
			return radlabimport.Dataset{Instrument: "Lidal", Module: "Columbus"}
		}
	}
	return radlabimport.Dataset{}
}

func mergeRadLabTrack(boundary context.Context, store *database.Database, track string, month time.Time, dataset radlabimport.Dataset,
	previous []database.Marker, observations map[int64]radlabimport.Sample, monthly bool) error {
	var replacement []database.Marker
	makeMarker := dataset.MonthMarkers(month, track)
	for index, marker := range previous {
		stamp := marker.Date * 1000
		if marker.Original != nil && marker.Original.TimestampMillis != nil {
			stamp = *marker.Original.TimestampMillis
		}
		sample, found := observations[stamp]
		if !found {
			continue
		}
		incoming := makeMarker(sample)
		incoming.ID = marker.ID
		if marker.Original != nil {
			if description := marker.Original.Provenance["instrument_description"]; description != "" {
				incoming.Original.Provenance["instrument_description"] = description
			}
			if marker.Original.OrbitalSourceMethod == "source-measured" {
				incoming.Original.OrbitalSourceMethod = marker.Original.OrbitalSourceMethod
				incoming.Original.OrbitalSourceSpeed = marker.Original.OrbitalSourceSpeed
			}
		}
		if marker.Original == nil || marker.Lat != incoming.Lat || marker.Lon != incoming.Lon || marker.DoseRate != incoming.DoseRate ||
			!reflect.DeepEqual(marker.Original.Provenance, incoming.Original.Provenance) {
			if replacement == nil {
				replacement = slices.Clone(previous)
			}
			replacement[index] = incoming
		}
		delete(observations, stamp)
	}

	var added []database.Marker
	if monthly {
		added = make([]database.Marker, 0, len(observations))
		for _, sample := range observations {
			added = append(added, makeMarker(sample))
		}
	}
	if replacement == nil && len(added) == 0 {
		repair, err := store.TrackLayersNeedRepair(boundary, track)
		if err != nil || !repair {
			return err
		}
	}
	if len(previous) == 0 {
		if err := store.EnsureTrackPresence(boundary, track, store.Driver); err != nil {
			return err
		}
	}
	if replacement == nil {
		replacement = previous
	}
	return repairOrbitLayers(boundary, store, track, previous, replacement, added)
}

// =====================
// Public archive importers
// =====================

const (
	importHistorySourceSafecast = "safecast"
	archivePollInterval         = 30 * time.Minute
	atomFastReconcileVersion    = 1
)

type archiveTrack struct {
	ExpectedPoints int
	ID             string
	Updated        time.Time
	Author         string
	UserID         int64
	SourceURL      string
}

type archiveRetry struct {
	Track    archiveTrack
	After    time.Time
	Attempts int
}

type archiveFeedProgress struct {
	ReconcileVersion int
	Watermark        time.Time
	Head             time.Time
	Position         int
	Anchor           string
	LastSaved        string
	Retry            []archiveRetry
}

type archiveFeed struct {
	source  string
	db      *database.Database
	fetch   func(context.Context, int) ([]archiveTrack, error)
	load    func(context.Context, archiveTrack) ([]database.Marker, error)
	attach  func(context.Context, archiveTrack, string) error
	overlap bool
}

func startArchiveFeed(stop <-chan struct{}, feed archiveFeed) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			setImportStatus(feed.source, "refresh")
			if err := feed.sync(stop); err != nil {
				log.Printf("%s import: %v", feed.source, err)
				setImportStatus(feed.source, "retry")
			} else {
				setImportStatus(feed.source, "idle")
			}
			select {
			case <-stop:
				return
			case <-time.After(archivePollInterval):
			}
		}
	}()
	return done
}

func cancelOnSessionClose(stop, done <-chan struct{}, cancel func()) {
	select {
	case <-stop:
		cancel()
	case <-done:
	}
}

func (feed archiveFeed) sync(stop <-chan struct{}) error {
	// Adapt the session channel to net/http and database/sql at their boundary.
	boundary, cancel := context.WithCancel(context.Background())
	defer cancel()
	go cancelOnSessionClose(stop, boundary.Done(), cancel)
	records, err := feed.db.EnvironmentRecords(boundary, "archive-import", []string{feed.source}, database.WorkloadArchive)
	if err != nil {
		return err
	}
	var progress archiveFeedProgress
	if saved := records[feed.source]; saved != nil {
		if err := json.Unmarshal(saved, &progress); err != nil {
			return err
		}
	} else if feed.source == "Safecast" {
		_, last, err := feed.db.ImportHistoryStats(boundary, importHistorySourceSafecast, feed.db.Driver)
		if err != nil {
			return err
		}
		if !last.IsZero() {
			progress.Watermark = last.Add(-48 * time.Hour)
		}
	}

	if feed.source == "AtomFast" && progress.ReconcileVersion < atomFastReconcileVersion {
		progress.ReconcileVersion = atomFastReconcileVersion
		progress.Watermark, progress.Head = time.Time{}, time.Time{}
		progress.Position, progress.Anchor = 0, ""
		if err := feed.saveProgress(boundary, progress); err != nil {
			return err
		}
	}

	retried := 0
	for index := 0; index < len(progress.Retry) && retried < 10; {
		retry := progress.Retry[index]
		if retry.After.After(time.Now()) {
			index++
			continue
		}
		retried++
		if err := feed.store(boundary, retry.Track); err != nil {
			progress.Retry[index].Attempts++
			delay := archivePollInterval << min(progress.Retry[index].Attempts, 6)
			if delay > 24*time.Hour {
				delay = 24 * time.Hour
			}
			progress.Retry[index].After = time.Now().Add(delay)
			index++
		} else {
			progress.LastSaved = retry.Track.ID
			progress.Retry = slices.Delete(progress.Retry, index, index+1)
		}
		if err := feed.saveProgress(boundary, progress); err != nil {
			return err
		}
	}

	for {
		select {
		case <-stop:
			return nil
		default:
		}
		tracks, err := feed.fetch(boundary, progress.Position)
		if err != nil {
			return err
		}
		if progress.Position == 0 {
			if len(tracks) == 0 {
				return fmt.Errorf("empty first catalog page")
			}
			progress.Head = tracks[0].Updated
		}

		// AtomCloud positions are offsets into a changing list. An overlap
		// lets us verify the preceding page before moving any checkpoint.
		for index := 1; index < len(tracks); index++ {
			if tracks[index].Updated.After(tracks[index-1].Updated) {
				return fmt.Errorf("catalog is out of chronological order")
			}
		}

		step := 1
		if feed.overlap {
			step = len(tracks) - 1
			if progress.Anchor != "" {
				index := slices.IndexFunc(tracks, func(track archiveTrack) bool { return track.ID == progress.Anchor })
				if index < 0 {
					progress.Position, progress.Anchor = 0, ""
					if err := feed.saveProgress(boundary, progress); err != nil {
						return err
					}
					return fmt.Errorf("catalog moved; restarting from the newest page")
				}
				tracks = tracks[index+1:]
			}
		}

		finished := len(tracks) == 0 && (!feed.overlap || step <= 0)
		for _, track := range tracks {
			select {
			case <-stop:
				return nil
			default:
			}
			if track.Updated.Before(progress.Watermark) {
				finished = true
				break
			}
			if pending := slices.IndexFunc(progress.Retry, func(retry archiveRetry) bool { return retry.Track.ID == track.ID }); pending >= 0 {
				progress.Retry[pending].Track = track
				continue
			}
			imported, err := feed.imported(boundary, track)
			if err != nil {
				return err
			}
			if imported {
				continue
			}
			if err := feed.store(boundary, track); err != nil {
				if boundary.Err() != nil {
					return boundary.Err()
				}
				log.Printf("%s track %s scheduled for retry: %v", feed.source, track.ID, err)
				progress.Retry = append(progress.Retry, archiveRetry{Track: track, After: time.Now().Add(archivePollInterval)})
			} else {
				progress.LastSaved = track.ID
			}
		}
		if finished || (feed.overlap && step == 0) {
			resumedArchive := progress.Watermark.IsZero() || progress.Position != 0
			if progress.Head.After(progress.Watermark) {
				progress.Watermark = progress.Head
			}
			progress.Position, progress.Anchor = 0, ""
			if err := feed.saveProgress(boundary, progress); err != nil {
				return err
			}
			log.Printf("%s import: last saved track %s, %d retries pending", feed.source, progress.LastSaved, len(progress.Retry))
			if resumedArchive {
				// Check the head again on the next poll for arrivals during the scan.
				log.Printf("%s import: catalog traversal complete", feed.source)
			}
			return nil
		}
		progress.Position += step
		if feed.overlap && len(tracks) > 0 {
			progress.Anchor = tracks[len(tracks)-1].ID
		}
		if err := feed.saveProgress(boundary, progress); err != nil {
			return err
		}
	}
}

func (feed archiveFeed) saveProgress(boundary context.Context, progress archiveFeedProgress) error {
	return feed.db.SaveEnvironmentRecords(boundary, "archive-import", []database.EnvironmentRecord{{Key: feed.source, Payload: progress}})
}

func (feed archiveFeed) imported(boundary context.Context, track archiveTrack) (bool, error) {
	history, found, err := feed.db.FindImportHistory(boundary, strings.ToLower(feed.source), track.ID, feed.db.Driver)
	if err != nil || !found {
		return false, err
	}
	if history.Status == "skipped" {
		return true, nil
	}
	if feed.source == "Safecast" && !track.Updated.IsZero() {
		verified, err := feed.db.EnvironmentRecords(boundary, "safecast-revision", []string{track.ID}, database.WorkloadArchive)
		if err != nil {
			return false, err
		}
		if payload := verified[track.ID]; payload != nil {
			var updated time.Time
			if err := json.Unmarshal(payload, &updated); err != nil {
				return false, err
			}
			if track.Updated.After(updated) {
				return false, nil
			}
		} else if track.Updated.After(time.Unix(history.Imported, 0).Add(time.Second)) {
			return false, nil
		}
	}
	if feed.source != "AtomFast" || track.ExpectedPoints <= 0 {
		return feed.db.TrackHasRawMarkers(boundary, history.TrackID)
	}
	count, err := feed.db.EnvironmentTrackMarkerCount(boundary, history.TrackID)
	if err != nil || count == 0 {
		return false, err
	}
	if count >= int64(track.ExpectedPoints) {
		return true, nil
	}
	// The catalog count can include invalid or duplicate rows. Remember a successful
	// reconciliation against the same source count and local result.
	verified, err := feed.db.EnvironmentRecords(boundary, "atomfast-verified", []string{track.ID}, database.WorkloadArchive)
	if err != nil || verified[track.ID] == nil {
		return false, err
	}
	var proof atomFastVerification
	if err := json.Unmarshal(verified[track.ID], &proof); err != nil {
		return false, err
	}
	return proof.TrackID == history.TrackID && proof.SourceCount == track.ExpectedPoints && proof.LocalCount == count, nil
}

type atomFastVerification struct {
	TrackID     string
	SourceCount int
	LocalCount  int64
}

func (feed archiveFeed) store(boundary context.Context, track archiveTrack) error {
	markers, err := feed.load(boundary, track)
	if err != nil {
		return err
	}
	if len(markers) == 0 {
		return fmt.Errorf("empty track")
	}
	source := strings.ToLower(feed.source)
	storedID := source + "-" + track.ID
	history, found, err := feed.db.FindImportHistory(boundary, source, track.ID, feed.db.Driver)
	if err != nil {
		return err
	}
	if found && history.TrackID != "" {
		storedID = history.TrackID
	}
	identity := source + ":" + track.ID
	identities, err := feed.db.EnvironmentRecords(boundary, "archive-track-target", []string{identity}, database.WorkloadArchive)
	if err != nil {
		return err
	}
	if target := identities[identity]; target != nil && !found {
		if err := json.Unmarshal(target, &storedID); err != nil {
			return err
		}
	} else if !found {
		existing, err := feed.db.TrackHasRawMarkers(boundary, storedID)
		if err != nil {
			return err
		}
		if !existing {
			var matched string
			if source == "safecast" {
				matched, err = findSafecastTrack(boundary, feed.db, markers, false, true)
			} else {
				matched, err = feed.db.DetectExistingTrackID(pickIdentityProbe(markers, 128), 10, feed.db.Driver)
			}
			if err != nil {
				return err
			}
			if matched != "" {
				storedID = matched
			}
		}
		if err := feed.db.SaveEnvironmentRecords(boundary, "archive-track-target", []database.EnvironmentRecord{{Key: identity, Payload: storedID}}); err != nil {
			return err
		}
	}
	if source == "safecast" {
		reference, err := feed.db.ResolveTrackReference(boundary, storedID)
		if err != nil {
			return err
		}
		storedID = reference.StorageID
	}
	device := ""
	if source == "safecast" {
		device = archiveSafecastDevice(markers)
	}
	var previousSpeeds map[database.ArchiveMeasurement]float64
	if source == "atomfast" {
		previousSpeeds, err = feed.db.ArchiveMeasurementSpeeds(boundary, storedID)
		if err != nil {
			return err
		}
	}
	finalID := storedID
	hasRaw, err := feed.db.TrackHasRawMarkers(boundary, storedID)
	if err != nil {
		return err
	}
	if hasRaw {
		err = reconcileExistingTrack(boundary, feed.db, storedID, identity, markers, true, nil)
	} else {
		_, finalID, err = processAndStoreMarkersWithContextOptions(boundary, markers, storedID, feed.db, feed.db.Driver, false, database.WorkloadArchive, previousSpeeds)
	}
	if err != nil {
		return err
	}
	if source == "safecast" && device != "" {
		if err := feed.db.LabelSafecastDevice(boundary, finalID, device); err != nil {
			return err
		}
	}
	if err := feed.attach(boundary, track, finalID); err != nil {
		return err
	}
	if err := feed.db.EnsureImportHistory(boundary, source, track.ID, finalID, "imported", "", feed.db.Driver); err != nil {
		return err
	}
	if source == "safecast" && !track.Updated.IsZero() {
		if err := feed.db.SaveEnvironmentRecords(boundary, "safecast-revision", []database.EnvironmentRecord{{Key: track.ID, Payload: track.Updated}}); err != nil {
			return err
		}
	}
	if source == "atomfast" && track.ExpectedPoints > 0 {
		count, err := feed.db.EnvironmentTrackMarkerCount(boundary, finalID)
		if err != nil {
			return err
		}
		proof := atomFastVerification{TrackID: finalID, SourceCount: track.ExpectedPoints, LocalCount: count}
		if err := feed.db.SaveEnvironmentRecords(boundary, "atomfast-verified", []database.EnvironmentRecord{{Key: track.ID, Payload: proof}}); err != nil {
			return err
		}
	}
	logT(finalID, feed.source, "imported source %s", track.ID)
	return nil
}

func atomFastFeed(store *database.Database, client *atomfastimport.Client) archiveFeed {
	return archiveFeed{
		source: "AtomFast", db: store, overlap: true,
		fetch: func(boundary context.Context, offset int) ([]archiveTrack, error) {
			rows, err := client.FetchCatalog(boundary, offset)
			if err != nil {
				return nil, err
			}
			tracks := make([]archiveTrack, len(rows))
			for index, row := range rows {
				if row.UploadedAt.IsZero() {
					return nil, fmt.Errorf("AtomCloud track %s has no upload timestamp", row.ID)
				}
				tracks[index] = archiveTrack{ID: row.ID, Updated: row.UploadedAt, Author: row.Author, ExpectedPoints: row.Points}
			}
			return tracks, nil
		},
		load: func(boundary context.Context, track archiveTrack) ([]database.Marker, error) {
			payload, err := client.FetchTrackPayload(boundary, track.ID)
			return payload.Markers, err
		},
		attach: func(boundary context.Context, track archiveTrack, storedID string) error {
			return attachArchiveUser(boundary, store, "atomfast", strings.ToLower(track.Author), track.Author, storedID)
		},
	}
}

func safecastFeed(store *database.Database, client *safecastimport.Client) archiveFeed {
	return archiveFeed{
		source: "Safecast", db: store,
		fetch: func(boundary context.Context, page int) ([]archiveTrack, error) {
			rows, err := client.FetchApprovedImports(boundary, page+1)
			if err != nil {
				return nil, err
			}
			tracks := make([]archiveTrack, len(rows))
			for index, row := range rows {
				tracks[index] = archiveTrack{ID: strconv.FormatInt(row.ID, 10), Updated: row.UpdatedAt, UserID: row.UserID, SourceURL: row.SourceURL}
			}
			return tracks, nil
		},
		load: func(boundary context.Context, track archiveTrack) ([]database.Marker, error) {
			body, _, err := client.DownloadLogFile(boundary, track.SourceURL)
			if err != nil {
				return nil, err
			}
			markers, err := parseBGeigieLog(bytes.NewReader(body))
			for index := range markers {
				markers[index].Original.PublicDeviceID = true
				markers[index].Original.Source = "safecast:" + track.ID
			}
			return markers, err
		},
		attach: func(boundary context.Context, track archiveTrack, storedID string) error {
			if track.UserID <= 0 {
				return nil
			}
			id := strconv.FormatInt(track.UserID, 10)
			user, _, err := store.ResolveUserBySource(boundary, "safecast", id, store.Driver)
			if err != nil {
				return err
			}
			if user != "" {
				return store.EnsureTrackUser(boundary, storedID, user, "safecast", store.Driver)
			}
			name := ""
			profile, err := client.FetchUser(boundary, track.UserID)
			if err != nil {
				log.Printf("Safecast profile %d: %v", track.UserID, err)
			} else if profile != nil {
				name = profile.Name
			}
			return attachArchiveUser(boundary, store, "safecast", id, name, storedID)
		},
	}
}

func attachArchiveUser(boundary context.Context, db *database.Database, source, sourceID, name, track string) error {
	if sourceID == "" {
		return nil
	}
	user, err := db.EnsureUserBySource(boundary, source, sourceID, name, db.Driver)
	if err != nil || user == "" {
		return err
	}
	return db.EnsureTrackUser(boundary, track, user, source, db.Driver)
}

// Safecast instrument recovery

func safecastDeviceName(marker database.Marker) string {
	switch {
	case strings.Contains(strings.ToLower(marker.Detector), "czechrad"),
		strings.Contains(strings.ToLower(marker.DeviceName), "czechrad"):
		return "CzechRad"
	}
	if device := safecastFormatDevice(marker); device != "" {
		return device
	}
	if strings.HasPrefix(strings.ToLower(marker.DeviceName), "bgeigie") ||
		strings.HasPrefix(strings.ToLower(marker.Detector), "bgeigie") {
		return "bGeigie"
	}
	return ""
}

func safecastFormatDevice(marker database.Marker) string {
	original := marker.Original
	if marker.Environmental != nil && marker.Environmental.Original != nil {
		original = marker.Environmental.Original
	}
	format := environment.Value(original).Format
	switch {
	case format == "CZRA1", strings.HasPrefix(format, "CZ") && strings.HasSuffix(format, "RDD"):
		return "CzechRad"
	case format == "BMRDD", format == "BNRDD", format == "BNXRDD":
		return "bGeigie"
	}
	return ""
}

func archiveSafecastDevice(markers []database.Marker) string {
	device := ""
	for _, marker := range markers {
		detected := safecastDeviceName(marker)
		if detected == "" {
			continue
		}
		if device != "" && device != detected {
			return ""
		}
		device = detected
	}
	return device
}

func startSafecastDeviceRecovery(stop <-chan struct{}, db *database.Database, client *safecastimport.Client) <-chan struct{} {
	done := make(chan struct{})
	go func() {
		defer close(done)
		boundary, cancel := context.WithCancel(context.Background())
		defer cancel()
		go cancelOnSessionClose(stop, boundary.Done(), cancel)
		for {
			select {
			case <-stop:
				return
			default:
			}
			delay, err := recoverSafecastDevicePage(stop, boundary, db, client)
			if err != nil {
				log.Printf("Safecast device recovery: %v", err)
				delay = time.Minute
			}
			select {
			case <-stop:
				return
			case <-time.After(delay):
			}
		}
	}()
	return done
}

type safecastDeviceCursor struct {
	Track    string
	ReviewAt time.Time
}

func recoverSafecastDevicePage(stop <-chan struct{}, boundary context.Context, db *database.Database, client *safecastimport.Client) (time.Duration, error) {
	const cursorKey = "v1"
	stored, err := db.EnvironmentRecords(boundary, "safecast-device-sweep", []string{cursorKey}, database.WorkloadArchive)
	if err != nil {
		return 0, err
	}
	var cursor safecastDeviceCursor
	if record := stored[cursorKey]; record != nil {
		if err := json.Unmarshal(record, &cursor); err != nil {
			return 0, err
		}
	}
	if delay := time.Until(cursor.ReviewAt); delay > 0 {
		return delay, nil
	}
	candidates, err := db.SafecastDeviceCandidates(boundary, cursor.Track, 24)
	if err != nil {
		return 0, err
	}
	for _, candidate := range candidates {
		select {
		case <-stop:
			return 0, nil
		default:
		}
		if err := recoverSafecastDevice(stop, boundary, db, client, candidate); err != nil {
			return 0, err
		}
		cursor.Track = candidate.TrackID
	}
	if len(candidates) == 0 {
		cursor = safecastDeviceCursor{ReviewAt: time.Now().Add(24 * time.Hour)}
	}
	err = db.SaveEnvironmentRecords(boundary, "safecast-device-sweep", []database.EnvironmentRecord{{Key: cursorKey, Payload: cursor}})
	return time.Second, err
}

func recoverSafecastDevice(stop <-chan struct{}, boundary context.Context, db *database.Database, client *safecastimport.Client, candidate database.SafecastDeviceCandidate) error {
	track := candidate.TrackID
	previous, err := db.EnvironmentRecords(boundary, "safecast-device", []string{track}, database.WorkloadArchive)
	if err != nil {
		return err
	}
	var retryAt time.Time
	if record := previous[track]; record != nil {
		if err := json.Unmarshal(record, &retryAt); err != nil {
			return err
		}
		if retryAt.IsZero() || retryAt.After(time.Now()) {
			return nil
		}
	}

	var cursor int64
	var device string
	needsLabel, genericBGeigie := false, false
	for {
		select {
		case <-stop:
			return nil
		default:
		}
		markers, err := db.EnvironmentMarkers(boundary, track, cursor, 100)
		if err != nil {
			return err
		}
		if len(markers) == 0 {
			break
		}
		if err := db.HydrateEnvironment(boundary, markers); err != nil {
			return err
		}
		for _, marker := range markers {
			switch strings.ToLower(strings.TrimSpace(marker.DeviceName)) {
			case "", "safecast", "unknown", "unknown device":
				needsLabel = true
			case "bgeigie":
				genericBGeigie = true
			}
			detected := safecastFormatDevice(marker)
			if detected == "" {
				detected = safecastDeviceName(marker)
				if detected == "bGeigie" && strings.EqualFold(strings.TrimSpace(marker.DeviceName), "bGeigie") {
					// An old generic label can coexist with points that identify CzechRad.
					detected = ""
				}
			}
			if detected != "" {
				if device != "" && device != detected {
					return db.SaveEnvironmentRecords(boundary, "safecast-device", []database.EnvironmentRecord{{Key: track, Payload: time.Time{}}})
				}
				device = detected
			}
		}
		cursor = markers[len(markers)-1].ID
	}
	retryAt = time.Time{}
	if (needsLabel || genericBGeigie) && device == "" {
		id := candidate.SourceID
		if id == "" {
			id = strings.TrimPrefix(track, "safecast-")
		}
		sourceID, err := strconv.ParseInt(id, 10, 64)
		if err == nil && sourceID > 0 {
			device, err = loadSafecastDevice(boundary, client, sourceID)
			if err != nil {
				log.Printf("Safecast device for %s: %v", track, err)
				retryAt = time.Now().Add(24 * time.Hour)
			}
		}
	}
	if (needsLabel && device != "") || (genericBGeigie && device == "CzechRad") {
		if err := db.LabelSafecastDevice(boundary, track, device); err != nil {
			return err
		}
	}
	return db.SaveEnvironmentRecords(boundary, "safecast-device", []database.EnvironmentRecord{{Key: track, Payload: retryAt}})
}

func loadSafecastDevice(boundary context.Context, client *safecastimport.Client, id int64) (string, error) {
	entry, err := client.FetchImport(boundary, id)
	if err != nil {
		return "", err
	}
	body, _, err := client.DownloadLogFile(boundary, entry.SourceURL)
	if err != nil {
		return "", err
	}
	markers, err := parseBGeigieLog(bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	return archiveSafecastDevice(markers), nil
}

// enqueueArchiveImport writes the uploaded tgz to a temporary file and processes it in the background.
// Using a goroutine prevents the HTTP handler from blocking while still reusing the common parser.
func enqueueArchiveImport(fh *multipart.FileHeader, trackID string, db *database.Database, dbType string) error {
	src, err := fh.Open()
	if err != nil {
		return fmt.Errorf("open upload: %w", err)
	}
	defer src.Close()

	tmp, err := os.CreateTemp("", "upload-*.tgz")
	if err != nil {
		return fmt.Errorf("temp tgz: %w", err)
	}
	defer tmp.Close()

	if _, err := io.Copy(tmp, src); err != nil {
		return fmt.Errorf("copy tgz: %w", err)
	}

	path := tmp.Name()

	go func(localPath string) {
		defer os.Remove(localPath)
		ctx := context.Background()
		logf := func(format string, v ...any) {
			logT(trackID, "Upload", format, v...)
		}
		logf("queued tgz import in background: %s", fh.Filename)
		if err := importArchiveFromFile(ctx, localPath, trackID, db, dbType, logf); err != nil {
			logf("background tgz import failed: %v", err)
		}
	}(path)

	return nil
}

// enqueueArchiveImportPath reuses the archive importer for desktop-native file picks.
// The work runs in a goroutine so the UI stays responsive while large archives import.
func enqueueArchiveImportPath(path, filename, trackID string, db *database.Database, dbType string) {
	go func(localPath string) {
		ctx := context.Background()
		logf := func(format string, v ...any) {
			logT(trackID, "Upload", format, v...)
		}
		logf("queued tgz import in background: %s", filename)
		if err := importArchiveFromFile(ctx, localPath, trackID, db, dbType, logf); err != nil {
			logf("background tgz import failed: %v", err)
		}
	}(path)
}

func formatFileTypeSummary(fileTypes map[string]int) string {
	if len(fileTypes) == 0 {
		return "none"
	}
	keys := make([]string, 0, len(fileTypes))
	for key := range fileTypes {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, fmt.Sprintf("%s=%d", key, fileTypes[key]))
	}
	return strings.Join(parts, ", ")
}

type desktopUploadProgressEvent struct {
	Type                     string         `json:"type"`
	FileName                 string         `json:"fileName,omitempty"`
	Index                    int            `json:"index,omitempty"`
	Total                    int            `json:"total,omitempty"`
	Percent                  int            `json:"percent,omitempty"`
	Status                   string         `json:"status,omitempty"`
	Message                  string         `json:"message,omitempty"`
	TrackURL                 string         `json:"trackURL,omitempty"`
	StatusCode               int            `json:"statusCode,omitempty"`
	SpectrumNeedsManualPoint bool           `json:"spectrumNeedsManualPoint,omitempty"`
	SpectrumQualitative      string         `json:"spectrumQualitative,omitempty"`
	SpectrumContext          map[string]any `json:"spectrumContext,omitempty"`
}

// spectrumTrackCandidate keeps linking decisions explicit so XML uploads can
// attach to the best matching track without hidden global state.
type spectrumTrackCandidate struct {
	TrackID         string
	Bounds          database.Bounds
	MatchedMarkers  int
	DeviceNameMatch bool
	TrackStartUnix  int64
	TrackEndUnix    int64
	OverlapSec      int64
	CenterDeltaSec  int64
	Score           int64
}

func spectrumQualitativeSummary(analysis spectrum.Analysis) string {
	scoreByNuclide := make(map[string]float64)
	for _, hit := range analysis.Isotopes {
		nuclideID := strings.TrimSpace(hit.NuclideID)
		if nuclideID == "" {
			continue
		}
		scoreByNuclide[nuclideID] += hit.Confidence
	}
	if len(scoreByNuclide) == 0 {
		return "qualitative composition: isotopes detected"
	}

	type nuclideShare struct {
		NuclideID string
		Score     float64
	}
	shares := make([]nuclideShare, 0, len(scoreByNuclide))
	totalScore := 0.0
	for nuclideID, score := range scoreByNuclide {
		totalScore += score
		shares = append(shares, nuclideShare{NuclideID: nuclideID, Score: score})
	}
	sort.Slice(shares, func(i, j int) bool {
		if shares[i].Score == shares[j].Score {
			return shares[i].NuclideID < shares[j].NuclideID
		}
		return shares[i].Score > shares[j].Score
	})

	if totalScore <= 0 {
		return "qualitative composition: isotopes detected"
	}

	parts := make([]string, 0, 6)
	for index, share := range shares {
		if index >= 6 {
			break
		}
		percent := int(math.Round((share.Score / totalScore) * 100))
		parts = append(parts, fmt.Sprintf("%s (%d%%)", share.NuclideID, percent))
	}
	return "qualitative composition: " + strings.Join(parts, ", ")
}

func spectrumComponentSummary(analysis spectrum.Analysis) string {
	if len(analysis.Components) == 0 {
		return ""
	}
	parts := make([]string, 0, len(analysis.Components))
	for _, component := range analysis.Components {
		percent := int(math.Round(component.Contribution * 100))
		if percent <= 0 {
			continue
		}
		parts = append(parts, fmt.Sprintf("%s (%d%%)", component.DisplayName, percent))
	}
	if len(parts) == 0 {
		return ""
	}
	return strings.Join(parts, ", ")
}

// uploaderIdentityKey derives a lightweight user key for correlation between
// uploads. We avoid database-specific auth coupling and keep the heuristic
// stable across desktop/web by preferring explicit headers, then remote IP.
func uploaderIdentityKey(r *http.Request) string {
	if r == nil {
		return "desktop-native"
	}
	for _, headerName := range []string{"X-Upload-User", "X-Forwarded-For", "CF-Connecting-IP"} {
		value := strings.TrimSpace(r.Header.Get(headerName))
		if value != "" {
			return strings.ToLower(value)
		}
	}
	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && strings.TrimSpace(host) != "" {
		return strings.ToLower(strings.TrimSpace(host))
	}
	return strings.ToLower(strings.TrimSpace(r.RemoteAddr))
}

func deriveBoundsFromTrack(
	ctx context.Context,
	db *database.Database,
	dbType string,
	trackID string,
) (database.Bounds, int, error) {
	summary, err := db.GetTrackSummary(ctx, trackID, dbType)
	if err != nil {
		return database.Bounds{}, 0, err
	}
	if summary.MarkerCount == 0 {
		return database.Bounds{}, 0, nil
	}

	markersCh, errCh := db.StreamMarkersByTrackRange(ctx, trackID, summary.FirstID, summary.LastID, 0, dbType)
	bounds := database.Bounds{MinLat: 90, MinLon: 180, MaxLat: -90, MaxLon: -180}
	matchedCount := 0
	for marker := range markersCh {
		matchedCount++
		if marker.Lat < bounds.MinLat {
			bounds.MinLat = marker.Lat
		}
		if marker.Lat > bounds.MaxLat {
			bounds.MaxLat = marker.Lat
		}
		if marker.Lon < bounds.MinLon {
			bounds.MinLon = marker.Lon
		}
		if marker.Lon > bounds.MaxLon {
			bounds.MaxLon = marker.Lon
		}
	}
	if streamErr := <-errCh; streamErr != nil {
		return database.Bounds{}, 0, streamErr
	}
	if matchedCount == 0 {
		return database.Bounds{}, 0, nil
	}
	return bounds, matchedCount, nil
}

func deriveTrackMatchDetails(
	ctx context.Context,
	db *database.Database,
	dbType string,
	trackID string,
) (database.Bounds, int, int64, int64, error) {
	summary, err := db.GetTrackSummary(ctx, trackID, dbType)
	if err != nil {
		return database.Bounds{}, 0, 0, 0, err
	}
	if summary.MarkerCount == 0 {
		return database.Bounds{}, 0, 0, 0, nil
	}

	markersCh, errCh := db.StreamMarkersByTrackRange(ctx, trackID, summary.FirstID, summary.LastID, 0, dbType)
	bounds := database.Bounds{MinLat: 90, MinLon: 180, MaxLat: -90, MaxLon: -180}
	matchedCount := 0
	trackStartUnix := int64(0)
	trackEndUnix := int64(0)

	for marker := range markersCh {
		matchedCount++
		if marker.Lat < bounds.MinLat {
			bounds.MinLat = marker.Lat
		}
		if marker.Lat > bounds.MaxLat {
			bounds.MaxLat = marker.Lat
		}
		if marker.Lon < bounds.MinLon {
			bounds.MinLon = marker.Lon
		}
		if marker.Lon > bounds.MaxLon {
			bounds.MaxLon = marker.Lon
		}
		if trackStartUnix == 0 || marker.Date < trackStartUnix {
			trackStartUnix = marker.Date
		}
		if trackEndUnix == 0 || marker.Date > trackEndUnix {
			trackEndUnix = marker.Date
		}
	}
	if streamErr := <-errCh; streamErr != nil {
		return database.Bounds{}, 0, 0, 0, streamErr
	}
	if matchedCount == 0 {
		return database.Bounds{}, 0, 0, 0, nil
	}
	return bounds, matchedCount, trackStartUnix, trackEndUnix, nil
}

func linkSpectrumToTrackByTime(
	ctx context.Context,
	db *database.Database,
	dbType string,
	analysis spectrum.Analysis,
) ([]spectrumTrackCandidate, bool) {
	if db == nil {
		return nil, false
	}
	measurementStartUnix := analysis.Measurement.StartTime.Unix()
	measurementEndUnix := analysis.Measurement.EndTime.Unix()
	startUnix := measurementStartUnix - 7200
	endUnix := measurementEndUnix + 7200
	tracksCh, errCh := db.StreamTrackSummariesByDateRange(ctx, "", 40, startUnix, endUnix, dbType)
	candidates := make([]spectrumTrackCandidate, 0, 5)
	deviceNeedle := strings.ToLower(strings.TrimSpace(analysis.Measurement.DeviceName))
	serialNeedle := strings.ToLower(strings.TrimSpace(analysis.Measurement.DeviceSerial))
	measurementCenterUnix := measurementStartUnix + (measurementEndUnix-measurementStartUnix)/2

	for summary := range tracksCh {
		trackBounds, markerCount, trackStartUnix, trackEndUnix, boundsErr := deriveTrackMatchDetails(ctx, db, dbType, summary.TrackID)
		if boundsErr != nil || markerCount == 0 {
			continue
		}

		trackDeviceName, _ := db.GetTrackDeviceName(ctx, summary.TrackID, dbType)
		normalizedTrackDevice := strings.ToLower(strings.TrimSpace(trackDeviceName))
		deviceMatch := false
		if normalizedTrackDevice != "" && (normalizedTrackDevice == deviceNeedle || strings.Contains(normalizedTrackDevice, serialNeedle) || strings.Contains(serialNeedle, normalizedTrackDevice)) {
			deviceMatch = true
		}

		overlapStart := measurementStartUnix
		if trackStartUnix > overlapStart {
			overlapStart = trackStartUnix
		}
		overlapEnd := measurementEndUnix
		if trackEndUnix < overlapEnd {
			overlapEnd = trackEndUnix
		}
		overlapSec := overlapEnd - overlapStart
		if overlapSec < 0 {
			overlapSec = 0
		}

		trackCenterUnix := trackStartUnix + (trackEndUnix-trackStartUnix)/2
		centerDeltaSec := trackCenterUnix - measurementCenterUnix
		if centerDeltaSec < 0 {
			centerDeltaSec = -centerDeltaSec
		}

		score := overlapSec*20 + int64(markerCount)
		if deviceMatch {
			score += 120000
		}
		score -= centerDeltaSec / 3

		candidate := spectrumTrackCandidate{
			TrackID:         summary.TrackID,
			Bounds:          trackBounds,
			MatchedMarkers:  markerCount,
			DeviceNameMatch: deviceMatch,
			TrackStartUnix:  trackStartUnix,
			TrackEndUnix:    trackEndUnix,
			OverlapSec:      overlapSec,
			CenterDeltaSec:  centerDeltaSec,
			Score:           score,
		}
		candidates = append(candidates, candidate)
	}

	if streamErr := <-errCh; streamErr != nil {
		log.Printf("spectrum link track scan failed: %v", streamErr)
		return nil, false
	}
	if len(candidates) == 0 {
		return nil, false
	}
	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].Score == candidates[j].Score {
			return candidates[i].TrackID < candidates[j].TrackID
		}
		return candidates[i].Score > candidates[j].Score
	})
	if len(candidates) > 5 {
		candidates = candidates[:5]
	}
	return candidates, true
}

func processSpectrumXMLUpload(
	ctx context.Context,
	reader io.Reader,
	db *database.Database,
	dbType string,
	currentTrackID string,
	currentBounds database.Bounds,
	currentHasBounds bool,
) (database.Bounds, string, bool, map[string]any, error) {
	raw, err := io.ReadAll(reader)
	if err != nil {
		return database.Bounds{}, currentTrackID, currentHasBounds, nil, fmt.Errorf("read spectrum xml: %w", err)
	}
	analysis, err := spectrum.AnalyzeWithKnownDrivers(raw)
	if err != nil {
		return database.Bounds{}, currentTrackID, currentHasBounds, nil, fmt.Errorf("parse spectrum xml: %w", err)
	}

	// Spectrum counting windows are separate observations. Attaching a spectrum
	// to a track does not turn its channel totals into per-GPS-point counts.
	digest := sha256.Sum256(raw)
	var counts float64
	for _, channel := range analysis.Measurement.Channels {
		counts += channel
	}
	telemetry := struct {
		Original environment.Original `json:"original"`
		Start    int64                `json:"startUnix"`
		End      int64                `json:"endUnix"`
		Track    string               `json:"trackID,omitempty"`
	}{
		Original: environment.Original{Format: analysis.Measurement.Format, DeviceID: environment.Text(analysis.Measurement.DeviceSerial), Counts: &counts},
		Start:    analysis.Measurement.StartTime.Unix(), End: analysis.Measurement.EndTime.Unix(), Track: currentTrackID,
	}
	if analysis.Measurement.MeasurementSec > 0 {
		seconds := float64(analysis.Measurement.MeasurementSec)
		telemetry.Original.Integration = &seconds
	}
	if err := db.SaveEnvironmentRecords(ctx, "spectrum", []database.EnvironmentRecord{{Key: fmt.Sprintf("%x", digest), Payload: telemetry}}); err != nil {
		return database.Bounds{}, currentTrackID, currentHasBounds, nil, fmt.Errorf("store spectrum acquisition metadata: %w", err)
	}

	detail := map[string]any{
		"spectrum_format": analysis.Measurement.Format,
		"device_name":     analysis.Measurement.DeviceName,
		"device_serial":   analysis.Measurement.DeviceSerial,
		"isotope_hits":    len(analysis.Isotopes),
		"composites":      len(analysis.CompositeModels),
		"qualitative":     spectrumQualitativeSummary(analysis),
		"components":      analysis.Components,
		"component_text":  spectrumComponentSummary(analysis),
		"group_checks":    analysis.GroupChecks,
		"explanation":     analysis.Explanation,
	}

	if currentTrackID != "" && currentHasBounds {
		_ = db.AnnotateTrackRadiationWindow(ctx, currentTrackID, analysis.Measurement.StartTime.Unix()-60, analysis.Measurement.EndTime.Unix()+60, spectrumQualitativeSummary(analysis), dbType)
		detail["linked_track_id"] = currentTrackID
		detail["link_reason"] = "same-upload-batch"
		return currentBounds, currentTrackID, true, detail, nil
	}

	candidates, ok := linkSpectrumToTrackByTime(ctx, db, dbType, analysis)
	if !ok {
		detail["link_reason"] = "no-track-candidate"
		detail["start_unix"] = analysis.Measurement.StartTime.Unix()
		detail["end_unix"] = analysis.Measurement.EndTime.Unix()
		return currentBounds, currentTrackID, currentHasBounds, detail, nil
	}
	bestCandidate := candidates[0]
	detail["linked_track_id"] = bestCandidate.TrackID
	detail["matched_markers"] = bestCandidate.MatchedMarkers
	detail["device_match"] = bestCandidate.DeviceNameMatch
	detail["track_start_unix"] = bestCandidate.TrackStartUnix
	detail["track_end_unix"] = bestCandidate.TrackEndUnix
	detail["overlap_sec"] = bestCandidate.OverlapSec
	detail["center_delta_sec"] = bestCandidate.CenterDeltaSec
	detail["link_reason"] = "candidate-required-confirmation"
	detail["start_unix"] = analysis.Measurement.StartTime.Unix()
	detail["end_unix"] = analysis.Measurement.EndTime.Unix()
	candidateTracks := make([]map[string]any, 0, len(candidates))
	for _, candidate := range candidates {
		candidateTracks = append(candidateTracks, map[string]any{
			"trackID":        candidate.TrackID,
			"matchedPoints":  candidate.MatchedMarkers,
			"deviceMatch":    candidate.DeviceNameMatch,
			"trackStartUnix": candidate.TrackStartUnix,
			"trackEndUnix":   candidate.TrackEndUnix,
			"overlapSec":     candidate.OverlapSec,
			"centerDeltaSec": candidate.CenterDeltaSec,
			"score":          candidate.Score,
			"minLat":         candidate.Bounds.MinLat,
			"minLon":         candidate.Bounds.MinLon,
			"maxLat":         candidate.Bounds.MaxLat,
			"maxLon":         candidate.Bounds.MaxLon,
			"trackURL": fmt.Sprintf(
				"/trackid/%s?minLat=%f&minLon=%f&maxLat=%f&maxLon=%f&zoom=14&layer=%s",
				candidate.TrackID,
				candidate.Bounds.MinLat,
				candidate.Bounds.MinLon,
				candidate.Bounds.MaxLat,
				candidate.Bounds.MaxLon,
				"OpenStreetMap",
			),
		})
	}
	detail["candidate_tracks"] = candidateTracks
	return currentBounds, currentTrackID, currentHasBounds, detail, nil
}

// uploadLocalFiles processes files selected by a desktop-native picker.
// It mirrors uploadHandler logic so macOS desktop builds can import files even
// when the embedded WebView blocks <input type="file">.
func uploadLocalFiles(ctx context.Context, filePaths []string, emitProgress func(desktopUploadProgressEvent)) (map[string]interface{}, int, error) {
	if len(filePaths) == 0 {
		return nil, http.StatusBadRequest, fmt.Errorf("no files selected")
	}
	if emitProgress != nil {
		emitProgress(desktopUploadProgressEvent{Type: "start", Total: len(filePaths), Percent: 0})
	}

	trackID := GenerateSerialNumber()
	logT(trackID, "Upload", "▶ desktop native start, total=%d", len(filePaths))

	global := database.Bounds{MinLat: 90, MinLon: 180, MaxLat: -90, MaxLon: -180}
	hasBounds := false
	backgroundImport := false
	fileTypes := map[string]int{}
	spectrumNeedsManualPoint := false
	spectrumManualSummary := ""
	spectrumContext := map[string]any{}

	for fileIndex, currentPath := range filePaths {
		filename := filepath.Base(currentPath)
		logT(trackID, "Upload", "desktop file received: %s", filename)
		if emitProgress != nil {
			emitProgress(desktopUploadProgressEvent{
				Type:     "file",
				FileName: filename,
				Index:    fileIndex + 1,
				Total:    len(filePaths),
				Percent:  0,
				Status:   "processing",
				Message:  "processing started",
			})
		}

		// #nosec G304 -- desktop mode receives absolute paths from the native local file picker.
		openedFile, openErr := os.Open(currentPath)
		if openErr != nil {
			return nil, http.StatusInternalServerError, fmt.Errorf("open %s: %w", filename, openErr)
		}

		var (
			bbox database.Bounds
			err  error
		)

		ext := strings.ToLower(filepath.Ext(filename))
		if strings.HasSuffix(strings.ToLower(filename), ".tar.gz") {
			ext = ".tar.gz"
		}
		if ext == "" {
			ext = "unknown"
		}
		fileTypes[ext]++

		switch ext {
		case ".kml":
			bbox, trackID, err = processKMLFile(openedFile, trackID, db, *dbType)
		case ".kmz":
			bbox, trackID, err = processKMZFile(openedFile, trackID, db, *dbType)
		case ".gpx":
			bbox, trackID, err = processGPXFile(openedFile, trackID, db, *dbType)
		case ".csv":
			bbox, trackID, err = processTrackCSVFile(openedFile, trackID, db, *dbType)
		case ".atom":
			bbox, trackID, err = processAtomArchiveFile(openedFile, trackID, db, *dbType)
		case ".rctrk":
			bbox, trackID, err = processRCTRKFile(openedFile, trackID, db, *dbType)
		case ".zrctrk":
			bbox, trackID, err = processZRCTRKFile(openedFile, trackID, db, *dbType)
		case ".xml":
			var linked bool
			linkedDetails := map[string]any{}
			bbox, trackID, linked, linkedDetails, err = processSpectrumXMLUpload(ctx, openedFile, db, *dbType, trackID, global, hasBounds)
			if err == nil {
				logT(trackID, "Upload", "desktop spectrum linked=%t details=%v", linked, linkedDetails)
				if !linked {
					spectrumNeedsManualPoint = true
					spectrumContext = linkedDetails
					if text, ok := linkedDetails["qualitative"].(string); ok {
						spectrumManualSummary = text
					}
				}
			}
		case ".cim":
			var imported bool
			bbox, trackID, imported, err = processTrackExportFile(ctx, openedFile, trackID, db, *dbType)
			if err == nil && !imported {
				logT(trackID, "Upload", "reconciled existing legacy track")
			}
		case ".json":
			raw, readErr := io.ReadAll(openedFile)
			if readErr != nil {
				_ = openedFile.Close()
				return nil, http.StatusInternalServerError, fmt.Errorf("read JSON %s: %w", filename, readErr)
			}
			var imported bool
			bbox, trackID, imported, err = processTrackExportPayload(ctx, raw, trackID, db, *dbType)
			if errors.Is(err, cimimport.ErrInvalidExportFormat) {
				bbox, trackID, err = processChichaTrackJSON(raw, trackID, db, *dbType)
			}
			if errors.Is(err, errNotChichaTrackJSON) {
				bbox, trackID, err = processAtomFastData(raw, trackID, db, *dbType)
			}
			if err == nil && !imported {
				logT(trackID, "Upload", "reconciled existing JSON track")
			}
		case ".tgz", ".tar.gz":
			backgroundImport = true
			enqueueArchiveImportPath(currentPath, filename, trackID, db, *dbType)
			if emitProgress != nil {
				percent := int(float64(fileIndex+1) * 100 / float64(len(filePaths)))
				emitProgress(desktopUploadProgressEvent{
					Type:     "file",
					FileName: filename,
					Index:    fileIndex + 1,
					Total:    len(filePaths),
					Percent:  percent,
					Status:   "processing",
					Message:  "queued for background import",
				})
			}
			_ = openedFile.Close()
			continue
		case ".log", ".txt":
			bbox, trackID, err = processBGeigieZenFile(openedFile, trackID, db, *dbType)
		default:
			sample := make([]byte, 1024)
			bytesRead, _ := openedFile.Read(sample)
			_ = openedFile.Close()
			if isBGeigieSample(string(sample[:bytesRead])) {
				// #nosec G304 -- currentPath was accepted from the native local file picker above.
				reopenedFile, reopenErr := os.Open(currentPath)
				if reopenErr != nil {
					return nil, http.StatusInternalServerError, fmt.Errorf("re-open %s: %w", filename, reopenErr)
				}
				bbox, trackID, err = processBGeigieZenFile(reopenedFile, trackID, db, *dbType)
				_ = reopenedFile.Close()
				if err != nil {
					return nil, http.StatusInternalServerError, err
				}
				break
			}
			return nil, http.StatusBadRequest, fmt.Errorf("unsupported file type: %s", filename)
		}

		_ = openedFile.Close()
		if err != nil {
			if emitProgress != nil {
				emitProgress(desktopUploadProgressEvent{
					Type:     "file",
					FileName: filename,
					Index:    fileIndex + 1,
					Total:    len(filePaths),
					Status:   "error",
					Message:  err.Error(),
				})
			}
			return nil, http.StatusInternalServerError, err
		}
		if emitProgress != nil {
			percent := int(float64(fileIndex+1) * 100 / float64(len(filePaths)))
			emitProgress(desktopUploadProgressEvent{
				Type:     "file",
				FileName: filename,
				Index:    fileIndex + 1,
				Total:    len(filePaths),
				Percent:  percent,
				Status:   "done",
				Message:  "processing complete",
			})
		}

		if bbox.MinLat <= bbox.MaxLat && bbox.MinLon <= bbox.MaxLon {
			if !hasBounds {
				global = bbox
				hasBounds = true
			} else {
				if bbox.MinLat < global.MinLat {
					global.MinLat = bbox.MinLat
				}
				if bbox.MinLon < global.MinLon {
					global.MinLon = bbox.MinLon
				}
				if bbox.MaxLat > global.MaxLat {
					global.MaxLat = bbox.MaxLat
				}
				if bbox.MaxLon > global.MaxLon {
					global.MaxLon = bbox.MaxLon
				}
			}
		}
	}

	if hasBounds {
		logT(trackID, "Upload", "desktop all files done, bounds=%.5f %.5f %.5f %.5f", global.MinLat, global.MinLon, global.MaxLat, global.MaxLon)
	} else {
		logT(trackID, "Upload", "desktop all files done, no map bounds from files")
	}
	if len(fileTypes) > 0 {
		logT(trackID, "Upload", "desktop file type summary: %s", formatFileTypeSummary(fileTypes))
	}

	if backgroundImport {
		return map[string]interface{}{
			"status":  "processing",
			"message": "import queued",
			"trackID": trackID,
		}, http.StatusOK, nil
	}

	publicID := publicUploadedTrackID(ctx, db, trackID)
	trackURL := "/"
	if hasBounds {
		trackURL = fmt.Sprintf(
			"/trackid/%s?minLat=%f&minLon=%f&maxLat=%f&maxLon=%f&zoom=14",
			publicID, global.MinLat, global.MinLon, global.MaxLat, global.MaxLon,
		)
	}
	if spectrumNeedsManualPoint {
		// Force modal-first UX for spectrum uploads that require an explicit user decision.
		trackURL = "/"
	}
	return map[string]interface{}{
		"status":                   "success",
		"trackID":                  publicID,
		"trackURL":                 trackURL,
		"mapBounds":                global,
		"hasMapBounds":             hasBounds,
		"spectrumNeedsManualPoint": spectrumNeedsManualPoint,
		"spectrumQualitative":      spectrumManualSummary,
		"spectrumContext":          spectrumContext,
	}, http.StatusOK, nil
}

func desktopNativeUploadHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !*desktopMode {
		http.Error(w, "desktop mode disabled", http.StatusConflict)
		return
	}
	if !isTrustedDesktopAdminRequest(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	paths, err := desktop.PickFiles()
	if err != nil {
		if errors.Is(err, desktop.ErrNativeDialogCanceled) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "cancelled"})
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/x-ndjson")
	flusher, hasFlusher := w.(http.Flusher)
	writeEvent := func(event desktopUploadProgressEvent) {
		_ = json.NewEncoder(w).Encode(event)
		if hasFlusher {
			flusher.Flush()
		}
	}

	response, status, processErr := uploadLocalFiles(r.Context(), paths, writeEvent)
	if processErr != nil {
		writeEvent(desktopUploadProgressEvent{
			Type:       "error",
			Status:     "error",
			Message:    processErr.Error(),
			StatusCode: status,
		})
		return
	}

	payloadStatus, _ := response["status"].(string)
	trackURL, _ := response["trackURL"].(string)
	spectrumNeedsManualPoint, _ := response["spectrumNeedsManualPoint"].(bool)
	spectrumQualitative, _ := response["spectrumQualitative"].(string)
	spectrumContext, _ := response["spectrumContext"].(map[string]any)
	writeEvent(desktopUploadProgressEvent{
		Type:                     "result",
		Status:                   payloadStatus,
		TrackURL:                 trackURL,
		Message:                  "desktop upload completed",
		Percent:                  100,
		StatusCode:               status,
		SpectrumNeedsManualPoint: spectrumNeedsManualPoint,
		SpectrumQualitative:      spectrumQualitative,
		SpectrumContext:          spectrumContext,
	})
}

func desktopTrackDownloadHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !*desktopMode {
		http.Error(w, "desktop mode disabled", http.StatusConflict)
		return
	}
	if !isTrustedDesktopAdminRequest(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	trimmed := strings.Trim(strings.TrimPrefix(r.URL.Path, "/desktop/download-track/"), "/")
	if trimmed == "" {
		http.Error(w, "missing track id", http.StatusBadRequest)
		return
	}
	trackID := strings.TrimSuffix(trimmed, ".json")
	trackID = strings.TrimSpace(trackID)
	if trackID == "" {
		http.Error(w, "missing track id", http.StatusBadRequest)
		return
	}

	internalURL := fmt.Sprintf("http://127.0.0.1:%d/api/track/%s.json", *port, url.PathEscape(trackID))
	// The scheme and host are fixed to loopback; the untrusted track ID is path-escaped.
	request, err := http.NewRequestWithContext(r.Context(), http.MethodGet, internalURL, nil) // #nosec G704 -- fixed loopback destination
	if err != nil {
		http.Error(w, "build track request failed", http.StatusInternalServerError)
		return
	}

	response, err := http.DefaultClient.Do(request) // #nosec G704 -- fixed loopback destination
	if err != nil {
		http.Error(w, "track export request failed", http.StatusBadGateway)
		return
	}
	defer response.Body.Close()

	if response.StatusCode != http.StatusOK {
		http.Error(w, "track export endpoint returned error", http.StatusBadGateway)
		return
	}

	payload, err := io.ReadAll(response.Body)
	if err != nil {
		http.Error(w, "track export read failed", http.StatusBadGateway)
		return
	}

	filename := trackID + ".json"
	savedPath, err := desktop.SaveFile(filename, payload)
	if err != nil {
		if errors.Is(err, desktop.ErrNativeDialogCanceled) {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]interface{}{"status": "cancelled"})
			return
		}
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]interface{}{
		"status":    "saved",
		"trackID":   trackID,
		"fileName":  filename,
		"savedPath": savedPath,
	})
}

func desktopOpenExternalHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !*desktopMode {
		http.Error(w, "desktop mode disabled", http.StatusConflict)
		return
	}
	if !isTrustedDesktopAdminRequest(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	var payload struct {
		URL string `json:"url"`
	}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		http.Error(w, "invalid json payload", http.StatusBadRequest)
		return
	}
	if err := desktop.OpenExternalURL(payload.URL); err != nil {
		http.Error(w, "failed to open external url", http.StatusBadRequest)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]string{"status": "ok"})
}

// desktopAdminBootstrapImportHandler accepts a desktop-admin request to launch
// an initial historical TGZ import in the background. We serialize jobs through
// a channel slot instead of shared mutable flags so concurrent clicks remain
// deterministic without mutexes.
func desktopAdminBootstrapImportHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", "POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !*desktopMode {
		http.Error(w, "desktop mode disabled", http.StatusConflict)
		return
	}
	if !isTrustedDesktopAdminRequest(r) {
		http.Error(w, "forbidden", http.StatusForbidden)
		return
	}

	select {
	case <-desktopAdminImportSlot:
	default:
		http.Error(w, "import already running", http.StatusConflict)
		return
	}

	type importRequest struct {
		EnableHistoricalImport bool `json:"enableHistoricalImport"`
		EnableSafecastImport   bool `json:"enableSafecastImport"`
		EnableAtomFastImport   bool `json:"enableAtomFastImport"`
		EnableRealtimeUpdates  bool `json:"enableRealtimeUpdates"`
	}
	var payload importRequest
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		desktopAdminImportSlot <- struct{}{}
		http.Error(w, "invalid request payload", http.StatusBadRequest)
		return
	}

	if !payload.EnableHistoricalImport {
		desktopAdminImportSlot <- struct{}{}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "skipped"})
		return
	}
	remoteURL := desktopHistoricalImportURL

	// Save desktop choices immediately so restart follows the selected checkboxes.
	settingsSnapshot, _ := loadDesktopAdminSettings()
	settingsSnapshot.EnableHistoricalImport = payload.EnableHistoricalImport
	settingsSnapshot.EnableSafecastImport = payload.EnableSafecastImport
	settingsSnapshot.EnableAtomFastImport = payload.EnableAtomFastImport
	settingsSnapshot.EnableRealtimeUpdates = payload.EnableRealtimeUpdates
	_ = storeDesktopAdminSettings(settingsSnapshot)

	fallbackTrackID := GenerateSerialNumber()
	setImportStatus("TGZ", "running")
	startBackgroundArchiveImport(context.Background(), fmt.Sprintf("desktop admin %s", remoteURL), func(ctx context.Context) error {
		defer func() {
			desktopAdminImportSlot <- struct{}{}
		}()
		err := importArchiveFromURL(ctx, remoteURL, fallbackTrackID, db, runtimeDBDriverName, log.Printf)
		if err != nil {
			setImportStatus("TGZ", "error")
			return err
		}
		setImportStatus("TGZ", "done")
		return nil
	}, log.Printf)

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"status": "started",
		"url":    remoteURL,
	})
}

func desktopAdminSettingsHandler(w http.ResponseWriter, r *http.Request) {
	if !*desktopMode {
		http.Error(w, "desktop mode disabled", http.StatusConflict)
		return
	}
	switch r.Method {
	case http.MethodGet:
		response := map[string]any{
			"dbPath":                 strings.TrimSpace(*dbPath),
			"dbSizeGB":               measureDatabaseFileSizeGB(strings.TrimSpace(*dbPath)),
			"mapboxToken":            strings.TrimSpace(*mapboxToken),
			"mapboxEnabled":          strings.TrimSpace(*mapboxToken) != "",
			"enableHistoricalImport": true,
			"enableSafecastImport":   parseImportSelection(*importSourcesFlag).Safecast,
			"enableAtomFastImport":   parseImportSelection(*importSourcesFlag).AtomFast,
			"enableRealtimeUpdates":  *safecastRealtimeEnabled,
			"importStatus":           readImportStatusLine(),
			"desktopNotice":          "Changes to DB path/import sources are applied on next start.",
		}
		if savedSettings, loadErr := loadDesktopAdminSettings(); loadErr == nil {
			response["mapboxEnabled"] = savedSettings.MapboxEnabled
			response["enableHistoricalImport"] = savedSettings.EnableHistoricalImport
			response["enableSafecastImport"] = savedSettings.EnableSafecastImport
			response["enableAtomFastImport"] = savedSettings.EnableAtomFastImport
			response["enableRealtimeUpdates"] = savedSettings.EnableRealtimeUpdates
			if strings.TrimSpace(savedSettings.MapboxToken) != "" {
				response["mapboxToken"] = strings.TrimSpace(savedSettings.MapboxToken)
			}
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(response)
	case http.MethodPost:
		if !isTrustedDesktopAdminRequest(r) {
			http.Error(w, "forbidden", http.StatusForbidden)
			return
		}
		var payload desktopAdminSettings
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
			http.Error(w, "invalid request payload", http.StatusBadRequest)
			return
		}
		payload.DBPath = strings.TrimSpace(payload.DBPath)
		payload.MapboxToken = strings.TrimSpace(payload.MapboxToken)
		if err := storeDesktopAdminSettings(payload); err != nil {
			http.Error(w, "cannot save settings", http.StatusInternalServerError)
			return
		}
		if payload.MapboxEnabled && payload.MapboxToken != "" {
			*mapboxToken = payload.MapboxToken
		} else {
			*mapboxToken = ""
		}
		*safecastRealtimeEnabled = payload.EnableRealtimeUpdates
		if payload.DBPath != "" {
			*dbPath = payload.DBPath
		}
		w.Header().Set("Content-Type", "application/json; charset=utf-8")
		_ = json.NewEncoder(w).Encode(map[string]any{"status": "saved"})
	default:
		w.Header().Set("Allow", "GET, POST")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func desktopAdminStatusHandler(w http.ResponseWriter, r *http.Request) {
	if !*desktopMode {
		http.Error(w, "desktop mode disabled", http.StatusConflict)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	_ = json.NewEncoder(w).Encode(map[string]any{
		"line":     readImportStatusLine(),
		"dbSizeGB": measureDatabaseFileSizeGB(strings.TrimSpace(*dbPath)),
	})
}

func publicUploadedTrackID(ctx context.Context, store *database.Database, trackID string) string {
	if store == nil || len(trackID) <= 10 {
		return trackID
	}
	reference, err := store.ResolveOrbitTrack(ctx, trackID)
	if err != nil {
		return trackID
	}
	return reference.PublicID
}

func uploadHandler(w http.ResponseWriter, r *http.Request) {
	const maximumUploadBytes = 110 << 20
	r.Body = http.MaxBytesReader(w, r.Body, maximumUploadBytes)
	// #nosec G120 -- MaxBytesReader caps the complete request before multipart parsing.
	if err := r.ParseMultipartForm(100 << 20); err != nil {
		var maximumBytesError *http.MaxBytesError
		if errors.As(err, &maximumBytesError) {
			http.Error(w, "upload too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "multipart parse error", http.StatusBadRequest)
		return
	}
	files := r.MultipartForm.File["files[]"]
	if len(files) == 0 {
		http.Error(w, "no files selected", http.StatusBadRequest)
		return
	}

	trackID := GenerateSerialNumber()
	logT(trackID, "Upload", "▶ start, total=%d", len(files))

	// глобальные границы всего набора файлов
	global := database.Bounds{MinLat: 90, MinLon: 180, MaxLat: -90, MaxLon: -180}
	hasBounds := false
	backgroundImport := false
	fileTypes := map[string]int{}
	spectrumNeedsManualPoint := false
	spectrumManualSummary := ""
	spectrumContext := map[string]any{}

	for _, fh := range files {
		logT(trackID, "Upload", "file received: %s", fh.Filename)

		f, _ := fh.Open()
		// don't defer yet; may re-open for sniffing

		var (
			bbox database.Bounds
			err  error
		)
		ext := strings.ToLower(filepath.Ext(fh.Filename))
		if strings.HasSuffix(strings.ToLower(fh.Filename), ".tar.gz") {
			ext = ".tar.gz"
		}
		if ext == "" {
			ext = "unknown"
		}
		fileTypes[ext]++
		switch ext {
		case ".kml":
			bbox, trackID, err = processKMLFile(f, trackID, db, *dbType)
		case ".kmz":
			bbox, trackID, err = processKMZFile(f, trackID, db, *dbType)
		case ".gpx":
			bbox, trackID, err = processGPXFile(f, trackID, db, *dbType)
		case ".csv":
			bbox, trackID, err = processTrackCSVFile(f, trackID, db, *dbType)
		case ".atom":
			bbox, trackID, err = processAtomArchiveFile(f, trackID, db, *dbType)
		case ".rctrk":
			bbox, trackID, err = processRCTRKFile(f, trackID, db, *dbType)
		case ".zrctrk":
			bbox, trackID, err = processZRCTRKFile(f, trackID, db, *dbType)
		case ".xml":
			var linked bool
			linkedDetails := map[string]any{}
			bbox, trackID, linked, linkedDetails, err = processSpectrumXMLUpload(r.Context(), f, db, *dbType, trackID, global, hasBounds)
			if err == nil {
				linkedDetails["uploader_key"] = uploaderIdentityKey(r)
				logT(trackID, "Upload", "spectrum linked=%t details=%v", linked, linkedDetails)
				if !linked {
					spectrumNeedsManualPoint = true
					spectrumContext = linkedDetails
					if text, ok := linkedDetails["qualitative"].(string); ok {
						spectrumManualSummary = text
					}
				}
			}
		case ".cim":
			var imported bool
			bbox, trackID, imported, err = processTrackExportFile(r.Context(), f, trackID, db, *dbType)
			if err == nil && !imported {
				logT(trackID, "Upload", "reconciled existing legacy track")
			}
		case ".json":
			raw, readErr := io.ReadAll(f)
			if readErr != nil {
				bbox = database.Bounds{}
				err = fmt.Errorf("read JSON: %w", readErr)
				break
			}
			var imported bool
			bbox, trackID, imported, err = processTrackExportPayload(r.Context(), raw, trackID, db, *dbType)
			if errors.Is(err, cimimport.ErrInvalidExportFormat) {
				bbox, trackID, err = processChichaTrackJSON(raw, trackID, db, *dbType)
			}
			if errors.Is(err, errNotChichaTrackJSON) {
				bbox, trackID, err = processAtomFastData(raw, trackID, db, *dbType)
			}
			if err == nil && !imported {
				logT(trackID, "Upload", "reconciled existing JSON track")
			}
		case ".tgz":
			backgroundImport = true
			_ = f.Close()
			if queueErr := enqueueArchiveImport(fh, trackID, db, *dbType); queueErr != nil {
				err = queueErr
				break
			}
			continue
		case ".log", ".txt":
			bbox, trackID, err = processBGeigieZenFile(f, trackID, db, *dbType)
		default:
			// Sniff for bGeigie $BNRDD content if extension is missing/wrong
			// Read up to 1024 bytes, then re-open the file for processing if needed
			buf := make([]byte, 1024)
			n, _ := f.Read(buf)
			_ = f.Close()
			content := string(buf[:n])
			if isBGeigieSample(content) {
				logT(trackID, "Upload", "sniffed bGeigie content for %s (ext=%q)", fh.Filename, ext)
				// reopen fresh handle
				f2, _ := fh.Open()
				bbox, trackID, err = processBGeigieZenFile(f2, trackID, db, *dbType)
				_ = f2.Close()
				if err != nil {
					logT(trackID, "Upload", "error processing (sniffed) %s: %v", fh.Filename, err)
					http.Error(w, err.Error(), http.StatusInternalServerError)
					return
				}
				break
			}

			if strings.HasSuffix(strings.ToLower(fh.Filename), ".tar.gz") {
				backgroundImport = true
				_ = f.Close()
				if queueErr := enqueueArchiveImport(fh, trackID, db, *dbType); queueErr != nil {
					err = queueErr
					break
				}
				continue
			}

			logT(trackID, "Upload", "unsupported file type: %s (ext=%q)", fh.Filename, ext)
			http.Error(w, "unsupported file type", http.StatusBadRequest)
			return
		}
		// ensure we close handle if not closed by default/sniff
		_ = f.Close()
		if err != nil {
			logT(trackID, "Upload", "error processing %s: %v", fh.Filename, err)
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}

		if bbox != (database.Bounds{}) {
			hasBounds = true
			// расширяем глобальные границы
			if bbox.MinLat < global.MinLat {
				global.MinLat = bbox.MinLat
			}
			if bbox.MaxLat > global.MaxLat {
				global.MaxLat = bbox.MaxLat
			}
			if bbox.MinLon < global.MinLon {
				global.MinLon = bbox.MinLon
			}
			if bbox.MaxLon > global.MaxLon {
				global.MaxLon = bbox.MaxLon
			}
		}
	}

	publicID := publicUploadedTrackID(r.Context(), db, trackID)
	trackURL := "/"
	if hasBounds {
		trackURL = fmt.Sprintf(
			"/trackid/%s?minLat=%f&minLon=%f&maxLat=%f&maxLon=%f&zoom=14",
			publicID, global.MinLat, global.MinLon, global.MaxLat, global.MaxLon)
	}
	if spectrumNeedsManualPoint {
		// Force modal-first UX for spectrum uploads that require an explicit user decision.
		trackURL = "/"
	}

	status := "success"
	if backgroundImport {
		status = "processing"
		logT(trackID, "Upload", "tgz archive queued for background import; map stays responsive during processing")
	} else {
		logT(trackID, "Upload", "redirecting browser to: %s", trackURL)
	}

	deviceSummary := database.DeviceSummary{}
	if !backgroundImport && trackID != "" && db != nil {
		if summary, err := db.GetTrackDeviceSummary(r.Context(), trackID, *dbType); err == nil {
			deviceSummary = summary
		} else {
			logT(trackID, "Upload", "device summary lookup failed: %v", err)
		}
	}

	detail := map[string]any{
		"track_id":          trackID,
		"track_url":         trackURL,
		"file_types":        fileTypes,
		"background_import": backgroundImport,
		"status":            status,
		"spectrum_manual":   spectrumNeedsManualPoint,
		"spectrum_context":  spectrumContext,
	}
	if deviceSummary.Detector != "" {
		detail["detector"] = deviceSummary.Detector
	}
	if deviceSummary.DeviceName != "" {
		detail["device_name"] = deviceSummary.DeviceName
	}
	if deviceSummary.Tube != "" {
		detail["tube"] = deviceSummary.Tube
	}
	if deviceSummary.Transport != "" {
		detail["transport"] = deviceSummary.Transport
	}
	recordActivity(r, database.AnalyticsEvent{
		Kind:     "track_upload",
		TrackID:  trackID,
		Detector: deviceSummary.Detector,
		Detail:   encodeActivityDetail(detail),
	})

	w.Header().Set("Content-Type", "application/json")
	if err := json.NewEncoder(w).Encode(map[string]any{
		"status":                   status,
		"trackURL":                 trackURL,
		"spectrumNeedsManualPoint": spectrumNeedsManualPoint,
		"spectrumQualitative":      spectrumManualSummary,
		"spectrumContext":          spectrumContext,
	}); err != nil {
		if isClientDisconnect(err) {
			log.Printf("client disconnected while writing upload response")
		} else {
			log.Printf("upload response write error: %v", err)
		}
	}
}

func manualSpectrumPointHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var payload struct {
		Lat         float64 `json:"lat"`
		Lon         float64 `json:"lon"`
		Qualitative string  `json:"qualitative"`
		DeviceName  string  `json:"deviceName"`
	}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		http.Error(w, "invalid payload", http.StatusBadRequest)
		return
	}
	if math.IsNaN(payload.Lat) || math.IsNaN(payload.Lon) || payload.Lat < -90 || payload.Lat > 90 || payload.Lon < -180 || payload.Lon > 180 {
		http.Error(w, "invalid coordinates", http.StatusBadRequest)
		return
	}
	trackID := "spectrum-manual-" + GenerateSerialNumber()
	markers := []database.Marker{
		{
			Date:      time.Now().Unix(),
			Lat:       payload.Lat,
			Lon:       payload.Lon,
			DoseRate:  0.01,
			CountRate: 0.01,
			TrackID:   trackID,
			Detector:  strings.TrimSpace(payload.DeviceName),
			Radiation: strings.TrimSpace(payload.Qualitative),
		},
	}
	bbox, finalTrackID, err := processAndStoreMarkers(markers, trackID, db, *dbType)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	trackURL := fmt.Sprintf("/trackid/%s?minLat=%f&minLon=%f&maxLat=%f&maxLon=%f&zoom=14&layer=%s", finalTrackID, bbox.MinLat, bbox.MinLon, bbox.MaxLat, bbox.MaxLon, "OpenStreetMap")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "trackURL": trackURL})
}

func attachSpectrumToTrackHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var payload struct {
		TrackID     string `json:"trackID"`
		Qualitative string `json:"qualitative"`
		StartUnix   int64  `json:"startUnix"`
		EndUnix     int64  `json:"endUnix"`
	}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		http.Error(w, "invalid payload", http.StatusBadRequest)
		return
	}
	if strings.TrimSpace(payload.TrackID) == "" {
		http.Error(w, "track id required", http.StatusBadRequest)
		return
	}
	trackSummary, err := db.GetTrackSummary(r.Context(), payload.TrackID, *dbType)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if trackSummary.MarkerCount == 0 {
		http.Error(w, "track id not found", http.StatusBadRequest)
		return
	}
	if err := db.AnnotateTrackRadiationWindow(r.Context(), payload.TrackID, payload.StartUnix-60, payload.EndUnix+60, payload.Qualitative, *dbType); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	bounds, _, err := deriveBoundsFromTrack(r.Context(), db, *dbType, payload.TrackID)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	trackURL := fmt.Sprintf("/trackid/%s?minLat=%f&minLon=%f&maxLat=%f&maxLon=%f&zoom=14&layer=%s", payload.TrackID, bounds.MinLat, bounds.MinLon, bounds.MaxLat, bounds.MaxLon, "OpenStreetMap")
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "success", "trackURL": trackURL})
}

func attachSpectrumToAreaHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	var payload struct {
		MinLat      float64 `json:"minLat"`
		MinLon      float64 `json:"minLon"`
		MaxLat      float64 `json:"maxLat"`
		MaxLon      float64 `json:"maxLon"`
		Qualitative string  `json:"qualitative"`
		StartUnix   int64   `json:"startUnix"`
		EndUnix     int64   `json:"endUnix"`
	}
	if err := json.NewDecoder(r.Body).Decode(&payload); err != nil {
		http.Error(w, "invalid payload", http.StatusBadRequest)
		return
	}
	if err := db.AnnotateAreaRadiationWindow(r.Context(), payload.StartUnix-60, payload.EndUnix+60, payload.MinLat, payload.MinLon, payload.MaxLat, payload.MaxLon, payload.Qualitative, *dbType); err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(map[string]any{"status": "success"})
}

// =====================
// WEB
// =====================
// =====================
// WEB  — главная карта
// =====================
// marshalTemplateJS encodes the provided value into JSON and tags it as safe
// JavaScript for html/template. We return template.JS so scripts can embed the
// literal without tripping the context analyser, following "A little copying is
// better than a little dependency" by keeping the helper tiny and local.
func marshalTemplateJS(value interface{}) (template.JS, error) {
	payload, err := json.Marshal(value)
	if err != nil {
		return template.JS(""), err
	}
	// #nosec G203 -- encoding/json escapes HTML metacharacters before the value enters a script context.
	return template.JS(payload), nil
}

// buildMetaGenerator localizes the attribution metadata so the head section
// matches the chosen language without HTML formatting.
func buildMetaGenerator(lang, version, githubURL string, translations map[string]map[string]string) string {
	template := ""
	if lang != "" {
		template = translations[lang]["meta_generator"]
	}
	if template == "" {
		template = translations["en"]["meta_generator"]
	}
	template = strings.ReplaceAll(template, "{version}", version)
	template = strings.ReplaceAll(template, "{github}", githubURL)
	return template
}

// resolveDisplayVersion normalizes the compile version so templates show
// a friendly label even in development builds.
func resolveDisplayVersion() string {
	if CompileVersion == "dev" {
		return "latest"
	}
	return CompileVersion
}

// resolveLogoConfig loads optional branding overrides and returns the
// resulting UI configuration plus an in-memory logo asset when provided.
func resolveLogoConfig(path, link string, logf func(string, ...interface{})) (logoConfig, *logoAsset) {
	config := logoConfig{
		ImageURL:              "/static/images/chicha-isotope-map-round-logo.png",
		LinkURL:               chichaGitHubURL,
		ShowGithubLinkTooltip: true,
	}
	link = strings.TrimSpace(link)
	if link != "" {
		config.LinkURL = link
		config.ShowGithubLinkTooltip = link == chichaGitHubURL
	}

	path = strings.TrimSpace(path)
	if path == "" {
		return config, nil
	}

	absPath := path
	if abs, err := filepath.Abs(path); err == nil {
		absPath = abs
	}

	// #nosec G304 -- absPath comes from the local operator's explicit -logo-path flag.
	logoBytes, err := os.ReadFile(absPath)
	if err != nil {
		logf("custom logo read failed (%s): %v", absPath, err)
		return config, nil
	}

	config.ImageURL = "/custom-logo"
	asset := &logoAsset{
		Data:        logoBytes,
		ContentType: http.DetectContentType(logoBytes),
		ModTime:     time.Now(),
	}
	logf("custom logo loaded from %s", absPath)
	return config, asset
}

// customLogoHandler serves the override logo bytes to match the configured UI.
func customLogoHandler(w http.ResponseWriter, r *http.Request) {
	if customLogoAsset == nil {
		http.NotFound(w, r)
		return
	}

	w.Header().Set("Content-Type", customLogoAsset.ContentType)
	// Disable caching so brand updates appear immediately after upload.
	w.Header().Set("Cache-Control", "no-store, max-age=0, must-revalidate")
	w.Header().Set("Pragma", "no-cache")
	w.Header().Set("Expires", "0")
	reader := bytes.NewReader(customLogoAsset.Data)
	http.ServeContent(w, r, "custom-logo", customLogoAsset.ModTime, reader)
}

// requestClientIP mirrors the API rate-limiter helper so template handlers can
// decide whether to surface diagnostics. We respect X-Forwarded-For first so the
// overlay still works when the service sits behind a proxy.
func requestClientIP(r *http.Request) string {
	forwarded := strings.TrimSpace(r.Header.Get("X-Forwarded-For"))
	if forwarded != "" {
		parts := strings.Split(forwarded, ",")
		candidate := strings.TrimSpace(parts[0])
		if candidate != "" {
			return candidate
		}
	}

	host, _, err := net.SplitHostPort(strings.TrimSpace(r.RemoteAddr))
	if err == nil && strings.TrimSpace(host) != "" {
		return host
	}
	if trimmed := strings.TrimSpace(r.RemoteAddr); trimmed != "" {
		return trimmed
	}
	return ""
}

func isFlagExplicitlySet(flagName string) bool {
	seen := false
	flag.Visit(func(current *flag.Flag) {
		if current == nil {
			return
		}
		if strings.EqualFold(strings.TrimSpace(current.Name), strings.TrimSpace(flagName)) {
			seen = true
		}
	})
	return seen
}

// isTrustedDesktopAdminRequest allows desktop admin mutations only from local
// loopback callers and same-origin form submissions to reduce CSRF/remote abuse.
func isTrustedDesktopAdminRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	clientIP := strings.TrimSpace(requestClientIP(r))
	parsedIP := net.ParseIP(clientIP)
	if parsedIP == nil || !parsedIP.IsLoopback() {
		return false
	}

	origin := strings.TrimSpace(r.Header.Get("Origin"))
	if origin == "" {
		return true
	}
	parsedOrigin, err := url.Parse(origin)
	if err != nil {
		return false
	}
	originHost := strings.TrimSpace(parsedOrigin.Host)
	requestHost := strings.TrimSpace(r.Host)
	return originHost != "" && strings.EqualFold(originHost, requestHost)
}

// recordActivity captures a single user action with session context so logs can
// attribute behavior to a stable human-readable name without blocking handlers.
func recordActivity(r *http.Request, event database.AnalyticsEvent) {
	if analyticsService == nil || r == nil {
		return
	}
	session, ok := analytics.SessionFromContext(r.Context())
	if !ok {
		return
	}
	event.SessionID = session.ID
	event.DisplayName = session.Name
	if event.OccurredAt == 0 {
		event.OccurredAt = time.Now().UTC().Unix()
	}
	if strings.TrimSpace(event.Path) == "" {
		event.Path = r.URL.Path
	}
	if strings.TrimSpace(event.IP) == "" {
		event.IP = requestClientIP(r)
	}
	if strings.TrimSpace(event.Referer) == "" {
		event.Referer = strings.TrimSpace(r.Referer())
	}
	if strings.TrimSpace(event.UserAgent) == "" {
		event.UserAgent = strings.TrimSpace(r.UserAgent())
	}
	analyticsService.RecordEvent(event)
}

// encodeActivityDetail keeps JSON payloads consistent for logging without
// forcing callers to repeat error handling boilerplate.
func encodeActivityDetail(detail map[string]any) string {
	if detail == nil {
		return ""
	}
	payload, err := json.Marshal(detail)
	if err != nil {
		return ""
	}
	return string(payload)
}

// logMapQueryActivity captures map query parameters plus a coarse dose summary
// so hourly reports show which regions and exposure bands were popular.
func logMapQueryActivity(r *http.Request, trackID string, zoom int, minLat, minLon, maxLat, maxLon float64, speeds string, dateFrom, dateTo int64, markers []database.Marker) {
	if analyticsService == nil {
		return
	}
	centerLat := (minLat + maxLat) / 2
	centerLon := (minLon + maxLon) / 2
	doseClass, maxDose := analytics.ClassifyDose(markers)
	region := analytics.ApproximateRegion(centerLat, centerLon)
	detail := map[string]any{
		"bounds": map[string]float64{
			"min_lat": minLat,
			"min_lon": minLon,
			"max_lat": maxLat,
			"max_lon": maxLon,
		},
		"speed":        speeds,
		"date_from":    dateFrom,
		"date_to":      dateTo,
		"marker_count": len(markers),
		"max_dose":     maxDose,
	}
	if trackID != "" {
		detail["track_id"] = trackID
	}
	recordActivity(r, database.AnalyticsEvent{
		Kind:      "map_query",
		Region:    region,
		Theme:     "",
		Layer:     "",
		Speed:     speeds,
		MapZoom:   zoom,
		CenterLat: centerLat,
		CenterLon: centerLon,
		DoseClass: doseClass,
		TrackKind: speeds,
		TrackID:   trackID,
		Detail:    encodeActivityDetail(detail),
	})
}

// logStreamActivity tracks streaming endpoints so playback usage appears in logs.
func logStreamActivity(r *http.Request, kind string, zoom int, minLat, minLon, maxLat, maxLon float64, speeds string, dateFrom, dateTo int64) {
	if analyticsService == nil {
		return
	}
	centerLat := (minLat + maxLat) / 2
	centerLon := (minLon + maxLon) / 2
	region := analytics.ApproximateRegion(centerLat, centerLon)
	detail := map[string]any{
		"bounds": map[string]float64{
			"min_lat": minLat,
			"min_lon": minLon,
			"max_lat": maxLat,
			"max_lon": maxLon,
		},
		"speed":     speeds,
		"date_from": dateFrom,
		"date_to":   dateTo,
	}
	recordActivity(r, database.AnalyticsEvent{
		Kind:      kind,
		Region:    region,
		Speed:     speeds,
		MapZoom:   zoom,
		CenterLat: centerLat,
		CenterLon: centerLon,
		Detail:    encodeActivityDetail(detail),
	})
}

// geoIPLookup asks an external service for approximate coordinates of the
// caller. A short timeout keeps page loads responsive, following the Go
// proverb that "a little copying is better than a little dependency" by using
// the standard library instead of bundling heavy GeoIP datasets.
func geoIPLookup(ctx context.Context, ip string) (float64, float64, error) {
	parsedIP := net.ParseIP(strings.TrimSpace(ip))
	if parsedIP == nil {
		return 0, 0, errors.New("missing ip")
	}

	endpoint := fmt.Sprintf("https://ipapi.co/%s/json/", url.PathEscape(parsedIP.String()))
	// The external host is fixed; only a canonical net.ParseIP result enters the path.
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil) // #nosec G704 -- fixed host and validated IP path
	if err != nil {
		return 0, 0, err
	}

	resp, err := http.DefaultClient.Do(req) // #nosec G704 -- fixed host and validated IP path
	if err != nil {
		return 0, 0, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return 0, 0, fmt.Errorf("geoip status %d", resp.StatusCode)
	}

	var payload struct {
		Latitude  float64 `json:"latitude"`
		Longitude float64 `json:"longitude"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return 0, 0, err
	}
	return payload.Latitude, payload.Longitude, nil
}

func mapHandler(w http.ResponseWriter, r *http.Request) {
	renderMapPage(w, r, database.OrbitTrackReference{}, nil)
}

func renderMapPage(w http.ResponseWriter, r *http.Request, track database.OrbitTrackReference, initialBounds *database.TrackViewBounds) {
	started := time.Now()
	lang := getPreferredLanguage(r)
	displayVersion := resolveDisplayVersion()
	metaGenerator := buildMetaGenerator(lang, displayVersion, chichaGitHubURL, translations)
	displayDomain := resolveDisplayDomain(r)
	// Mapbox requires a token, so we fall back early if the default layer cannot load.
	resolvedDefaultLayer := strings.TrimSpace(*defaultLayer)
	resolvedMapboxToken := strings.TrimSpace(*mapboxToken)
	if strings.EqualFold(resolvedDefaultLayer, "Mapbox Satellite") && resolvedMapboxToken == "" {
		log.Printf("map handler: default layer is Mapbox Satellite but no mapbox-token provided, falling back to OpenStreetMap")
		resolvedDefaultLayer = "OpenStreetMap"
	}

	translationsJSON := preparedMapTranslations[lang]
	if translationsJSON == "" {
		var err error
		translationsJSON, err = marshalTemplateJS(translationsForLanguage(lang))
		if err != nil {
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
			return
		}
	}

	// Данные для шаблона
	// Default social preview stays stable so crawlers have a reliable fallback.
	defaultSocialImage := activeLogoConfig.ImageURL

	var orbitalRevision string
	var spaceTrack database.SpaceTrackEvidence
	if db != nil && (track.StorageID != "" || db.Driver == "clickhouse") {
		// Revision-aware map streams already validate cached viewport coverage.
		revision, err := db.OrbitRevision(r.Context(), track.StorageID)
		if err != nil {
			log.Printf("map orbital revision: %v", err)
		}
		orbitalRevision = revision
		if track.StorageID != "" {
			var err error
			spaceTrack, err = db.SpaceTrack(r.Context(), track.StorageID)
			if err != nil {
				log.Printf("map space track: %v", err)
			}
		}
	}
	view := r.URL.Query().Get("view")
	if initialBounds == nil && track.StorageID != "" && (orbitalRevision != "" || spaceTrack.Qualifies()) && !strings.EqualFold(view, "2d") {
		bounds, found, err := db.MarkerTrackBounds(r.Context(), track.StorageID, 0)
		if err == nil && found {
			initialBounds = &bounds
		}
	}
	orbitalTrack := track.StorageID != "" && (orbitalRevision != "" || spaceTrack.Qualifies() ||
		orbit.IsLegacyTrack(track.StorageID) && initialBounds != nil && initialBounds.MaxAltitudeM != nil && *initialBounds.MaxAltitudeM > 100_000)
	data := struct {
		OrbitalTrack        bool
		OrbitalRevision     string
		TrackStorageID      string
		InitialTrackBounds  *database.TrackViewBounds
		Version             string
		DisplayDomain       string
		AssetBase           string
		ProfilerEnabled     bool
		PreloadGlobe        bool
		Lang                string
		DefaultLat          float64
		DefaultLon          float64
		DefaultZoom         int
		DefaultLayer        string
		MapboxToken         string
		OSMVectorLightStyle string
		OSMVectorDarkStyle  string
		AutoLocateDefault   bool
		RealtimeAvailable   bool
		RealtimeDefault     bool
		SupportEmail        string
		TranslationsJSON    template.JS
		CurrentURL          string
		DefaultSocialImage  string
		MetaGenerator       string
		CanonicalURL        string
		LogoImageURL        string
		LogoLink            string
		ShowGithubTooltip   bool
		DesktopWebView      bool
		DesktopNativeUpload bool
		ChichaGitHubURL     string
	}{
		OrbitalTrack:        orbitalTrack,
		OrbitalRevision:     orbitalRevision,
		TrackStorageID:      track.StorageID,
		InitialTrackBounds:  initialBounds,
		Version:             displayVersion,
		DisplayDomain:       displayDomain,
		AssetBase:           embeddedWebAssets.Base(),
		ProfilerEnabled:     *profilerEnabled,
		PreloadGlobe:        strings.EqualFold(view, "3d") || (view == "" && initialBounds != nil),
		Lang:                lang,
		DefaultLat:          *defaultLat,
		DefaultLon:          *defaultLon,
		DefaultZoom:         *defaultZoom,
		DefaultLayer:        resolvedDefaultLayer,
		MapboxToken:         resolvedMapboxToken,
		OSMVectorLightStyle: strings.TrimSpace(*osmVectorLightStyleURL),
		OSMVectorDarkStyle:  strings.TrimSpace(*osmVectorDarkStyleURL),
		AutoLocateDefault:   *autoLocateDefault,
		RealtimeAvailable:   *safecastRealtimeEnabled,
		// Keep the default toggle false unless realtime is active so the UI stays consistent.
		RealtimeDefault:     *safecastRealtimeEnabled && *safecastRealtimeDefault,
		SupportEmail:        strings.TrimSpace(*supportEmail),
		TranslationsJSON:    translationsJSON,
		CurrentURL:          resolveCurrentURL(r),
		DefaultSocialImage:  defaultSocialImage,
		MetaGenerator:       metaGenerator,
		CanonicalURL:        resolveCanonicalURL(r),
		LogoImageURL:        activeLogoConfig.ImageURL,
		LogoLink:            activeLogoConfig.LinkURL,
		ShowGithubTooltip:   activeLogoConfig.ShowGithubLinkTooltip,
		DesktopWebView:      *desktopMode,
		DesktopNativeUpload: *desktopMode && runtime.GOOS == "darwin",
		ChichaGitHubURL:     chichaGitHubURL,
	}

	// Рендерим в буфер, чтобы не дублировать WriteHeader
	var buf bytes.Buffer
	if err := preparedMapTemplate.Execute(&buf, data); err != nil {
		log.Printf("Error executing template: %v", err)
		http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		return
	}

	if r.URL.Query().Get("perf") == "1" {
		w.Header().Set("Server-Timing", fmt.Sprintf("html;dur=%.2f", float64(time.Since(started).Microseconds())/1000))
	}
	w.Header().Set("Cache-Control", "private, no-cache")
	w.Header().Add("Vary", "Accept-Language")
	if err := webdelivery.WriteText(w, r, "text/html; charset=utf-8", buf.Bytes()); err != nil {
		if isClientDisconnect(err) {
			log.Printf("client disconnected while writing response")
		} else {
			log.Printf("Error writing response: %v", err)
		}
	}
}

// resolveCurrentURL rebuilds the full request URL so OpenGraph tags match the active page.
// We honor X-Forwarded-Proto to avoid leaking internal schemes behind proxies.
func resolveCurrentURL(r *http.Request) string {
	scheme := "http"
	if proto := strings.TrimSpace(r.Header.Get("X-Forwarded-Proto")); proto != "" {
		scheme = strings.ToLower(proto)
	} else if r.TLS != nil {
		scheme = "https"
	}

	host := strings.TrimSpace(r.Host)
	if host == "" {
		if strings.TrimSpace(*domain) != "" {
			host = strings.TrimSpace(*domain)
		} else {
			host = fmt.Sprintf("localhost:%d", *port)
		}
	}

	path := r.URL.RequestURI()
	if path == "" {
		path = "/"
	}

	return fmt.Sprintf("%s://%s%s", scheme, host, path)
}

func resolveDisplayDomain(r *http.Request) string {
	configured := strings.TrimSpace(*domain)
	if configured != "" {
		return stripDomainForDisplay(configured)
	}
	host := strings.TrimSpace(r.Host)
	if host == "" {
		host = fmt.Sprintf("localhost:%d", *port)
	}
	return stripDomainForDisplay(host)
}

func stripDomainForDisplay(raw string) string {
	candidate := strings.TrimSpace(raw)
	if candidate == "" {
		return ""
	}
	if strings.Contains(candidate, "://") {
		if parsed, err := url.Parse(candidate); err == nil && parsed.Host != "" {
			candidate = parsed.Host
		}
	}
	return strings.Trim(candidate, "/")
}

// resolveCanonicalURL builds a stable canonical root URL so crawlers see a consistent domain.
// We prefer the configured domain flag because it is explicit, and fall back to the current request
// to avoid emitting an empty canonical tag when running locally.
func resolveCanonicalURL(r *http.Request) string {
	configured := strings.TrimSpace(*domain)
	if configured == "" {
		return resolveCurrentURL(r)
	}

	candidate := configured
	if !strings.Contains(candidate, "://") {
		candidate = "https://" + candidate
	}
	parsed, err := url.Parse(candidate)
	if err != nil {
		return "https://" + strings.Trim(candidate, "/") + "/"
	}
	if parsed.Scheme == "" {
		parsed.Scheme = "https"
	}
	parsed.Path = "/"
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String()
}

// geoIPHandler returns a lightweight latitude/longitude pair derived from the
// remote address. We keep it optional behind a flag so operators can disable
// automatic centring if local policy demands manual map starts instead.
func geoIPHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}
	if !*autoLocateDefault {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	ip := requestClientIP(r)
	if ip == "" {
		w.WriteHeader(http.StatusNoContent)
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()

	lat, lon, err := geoIPLookup(ctx, ip)
	if err != nil {
		log.Printf("geoip lookup failed")
		w.WriteHeader(http.StatusNoContent)
		return
	}

	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	if err := json.NewEncoder(w).Encode(map[string]float64{"lat": lat, "lon": lon}); err != nil {
		log.Printf("geoip response encode failed: %v", err)
	}
}

// licenseHandler serves the embedded license documents even in offline mode.
func licenseHandler(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		w.Header().Set("Allow", "GET, HEAD")
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
		return
	}

	rawPath := strings.TrimPrefix(r.URL.Path, "/licenses/")
	if rawPath == r.URL.Path {
		http.NotFound(w, r)
		return
	}
	code := strings.ToLower(strings.Trim(rawPath, "/"))

	var file string
	switch code {
	case "mit":
		file = "LICENSE"
	case "cc0":
		file = "licenses/LICENSE.CC0"
	case "maplibre":
		file = "licenses/LICENSE.MAPLIBRE"
	case "maplibre-leaflet":
		file = "licenses/LICENSE.MAPLIBRE-LEAFLET"
	default:
		http.NotFound(w, r)
		return
	}

	data, err := content.ReadFile(file)
	if err != nil {
		log.Printf("license handler: %s read error: %v", file, err)
		http.Error(w, "unable to load license", http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	http.ServeContent(w, r, file, time.Time{}, bytes.NewReader(data))
}

// shortRedirectHandler resolves a short code and redirects visitors to the
// stored long URL. We lean on context timeouts instead of bespoke timers,
// echoing "The bigger the interface, the weaker the abstraction" by keeping
// the signature small.
func shortRedirectHandler(w http.ResponseWriter, r *http.Request) {
	code := strings.TrimSpace(strings.TrimPrefix(r.URL.Path, "/s/"))
	if !isSafeShortCode(code) {
		http.NotFound(w, r)
		return
	}
	if db == nil || db.DB == nil {
		http.NotFound(w, r)
		return
	}

	// Give short redirects room to wait behind archive work while still
	// respecting caller cancellations. Two seconds was too short once TGZ
	// imports filled the serialized queue, so we stretch the deadline to a
	// friendly window instead of forcing retries.
	ctx, cancel := withMinimumDeadline(r.Context(), 30*time.Second)
	defer cancel()

	target, err := db.ResolveShortLink(ctx, code)
	if err != nil {
		log.Printf("short link lookup failed: %v", err)
		http.Error(w, "short link lookup failed", http.StatusInternalServerError)
		return
	}
	validatedTarget, ok := validateShortRedirectTarget(r, target)
	if !ok {
		http.NotFound(w, r)
		return
	}

	recordActivity(r, database.AnalyticsEvent{
		Kind:   "short_link_redirect",
		Detail: encodeActivityDetail(map[string]any{"code": code}),
	})

	// #nosec G710 -- validateShortRedirectTarget enforces http(s) and exact same-origin host matching.
	http.Redirect(w, r, validatedTarget, http.StatusFound)
}

func isSafeShortCode(code string) bool {
	if code == "" || len(code) > 64 {
		return false
	}
	for _, character := range code {
		if character < '0' || character > '9' {
			if character < 'A' || character > 'Z' {
				if character < 'a' || character > 'z' {
					return false
				}
			}
		}
	}
	return true
}

// validateShortRedirectTarget applies the same-origin policy again when a link
// is read so legacy or manually modified database rows cannot become redirects
// to an attacker-controlled site.
func validateShortRedirectTarget(r *http.Request, target string) (string, bool) {
	origin, err := requestOrigin(r)
	if err != nil {
		return "", false
	}
	parsedTarget, err := url.Parse(strings.TrimSpace(target))
	if err != nil || parsedTarget.User != nil || parsedTarget.Host == "" {
		return "", false
	}
	if parsedTarget.Scheme != "http" && parsedTarget.Scheme != "https" {
		return "", false
	}
	if !strings.EqualFold(parsedTarget.Host, origin.Host) {
		return "", false
	}
	return parsedTarget.String(), true
}

// =====================
// WEB  — страница трека
// =====================
// trackHandler — страница одного трека.
// Теперь НЕ загружает маркеры в HTML: JS сам запросит нужный зум.
func trackHandler(w http.ResponseWriter, r *http.Request) {
	// /trackid/<ID>
	parts := strings.Split(r.URL.Path, "/")
	if len(parts) < 3 {
		http.Error(w, "TrackID not provided", http.StatusBadRequest)
		return
	}
	trackID := parts[2]
	reference := database.OrbitTrackReference{StorageID: trackID, PublicID: trackID}
	var initialBounds *database.TrackViewBounds
	if db != nil {
		resolved, err := db.ResolveTrackReference(r.Context(), trackID)
		if err != nil {
			log.Printf("resolve orbital track: %v", err)
		} else {
			reference = resolved
		}
		if reference.PublicID != trackID {
			target := &url.URL{Path: "/trackid/" + reference.PublicID, RawQuery: r.URL.RawQuery}
			http.Redirect(w, r, target.String(), http.StatusTemporaryRedirect)
			return
		}
		if reference.PublicID != reference.StorageID || orbit.IsLegacyTrack(reference.StorageID) {
			bounds, found, err := db.MarkerTrackBounds(r.Context(), reference.StorageID, 0)
			if err == nil && found {
				initialBounds = &bounds
			}
		}
	}
	recordActivity(r, database.AnalyticsEvent{
		Kind:    "track_page_view",
		TrackID: reference.StorageID,
		Detail:  encodeActivityDetail(map[string]any{"track_id": trackID}),
	})
	renderMapPage(w, r, reference, initialBounds)
}

// qrPngHandler generates a QR code image for a given URL.
func qrPngHandler(w http.ResponseWriter, r *http.Request) {
	u := r.URL.Query().Get("u")
	if u == "" {
		if ref := r.Referer(); ref != "" {
			u = ref
		} else {
			scheme := "http"
			if r.TLS != nil {
				scheme = "https"
			}
			u = scheme + "://" + r.Host + r.URL.RequestURI()
		}
	}
	if len(u) > 4096 {
		u = u[:4096]
	}

	truncated := u
	if len(truncated) > 256 {
		truncated = truncated[:256]
	}
	recordActivity(r, database.AnalyticsEvent{
		Kind:   "qr_request",
		Detail: encodeActivityDetail(map[string]any{"target": truncated}),
	})

	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Disposition", "inline; filename=\"qr.png\"")

	// (А) если логотип лежит в файле:
	// logoBytes, _ := os.ReadFile("static/radiation.png")

	// (Б) или без файла — пусть пакет нарисует знак сам:
	var logoBytes []byte

	opts := qrlogoext.Options{
		TargetPx:    1500,
		Fg:          color.RGBA{0, 0, 0, 255},       // чёрные модули
		Bg:          color.RGBA{255, 255, 255, 255}, // БЕЛЫЙ фон
		Logo:        color.RGBA{233, 192, 35, 255},  // ЖЕЛТЫЙ знак радиации
		LogoBoxFrac: 0.32,                           // большой центральный квадрат
		LogoPadding: 16,                             // отступ для картинки (если PNG вставляешь)
		NoLogo:      r.URL.Query().Get("plain") == "1",
	}

	if err := qrlogoext.EncodePNG(w, []byte(u), logoBytes, opts); err != nil {
		http.Error(w, "QR encode: "+err.Error(), http.StatusInternalServerError)
		return
	}
}

// getMarkersHandler — берёт маркеры в заданном окне и фильтрах
// +НОВОЕ: dateFrom/dateTo (UNIX-seconds) диапазон времени.
// Environmental map queries and WebSocket boundary

func markerSpeedSelection(tags string) ([]database.SpeedRange, database.AircraftSelection) {
	var ranges []database.SpeedRange
	aircraft := database.AircraftUnfiltered
	orbital := false
	for _, tag := range strings.Split(tags, ",") {
		switch tag {
		case "orbit":
			orbital = true
		case "flight":
			ranges = append(ranges, database.SpeedRange(speedCatalog["plane"]))
			if aircraft != database.AircraftInclude {
				aircraft = database.AircraftFlight
			}
		default:
			if speedRange, known := speedCatalog[tag]; known {
				ranges = append(ranges, database.SpeedRange(speedRange))
				if tag == "plane" {
					aircraft = database.AircraftInclude
				} else if aircraft == database.AircraftUnfiltered {
					aircraft = database.AircraftExclude
				}
			}
		}
	}
	if orbital {
		switch aircraft {
		case database.AircraftFlight:
			aircraft = database.AircraftFlightAndOrbit
		case database.AircraftUnfiltered, database.AircraftExclude:
			aircraft = database.AircraftOrbit
		}
	}
	return ranges, aircraft
}

func flightMarkerSelection(selection database.AircraftSelection) bool {
	return selection == database.AircraftInclude || selection == database.AircraftOrbit ||
		selection == database.AircraftFlight || selection == database.AircraftFlightAndOrbit
}

func airborneMatches(query url.Values) bool {
	return query.Get("airborne") == "1"
}

func airborneMarkers(store *database.Database, request *http.Request, zoom int, playback bool) ([]database.Marker, error) {
	query := request.URL.Query()
	number := func(key string) float64 {
		number, _ := strconv.ParseFloat(query.Get(key), 64)
		return number
	}
	timestamp := func(key string) int64 {
		value, _ := strconv.ParseInt(query.Get(key), 10, 64)
		return value
	}
	bounds := database.Bounds{MinLat: number("minLat"), MaxLat: number("maxLat"), MinLon: number("minLon"), MaxLon: number("maxLon")}
	markers, err := store.EnvironmentAirborne(request.Context(), query.Get("trackID"), bounds, timestamp("dateFrom"), timestamp("dateTo"), 25000)
	if err != nil {
		return nil, err
	}
	if supplied := query.Get("speeds"); supplied != "" {
		ranges := make([]database.SpeedRange, 0, 3)
		for _, label := range strings.Split(supplied, ",") {
			if speedRange, known := speedCatalog[label]; known {
				ranges = append(ranges, database.SpeedRange(speedRange))
			}
		}
		markers = slices.DeleteFunc(markers, func(marker database.Marker) bool {
			for _, speedRange := range ranges {
				if marker.Speed >= speedRange.Min && marker.Speed <= speedRange.Max {
					return false
				}
			}
			return true
		})
	}
	if !playback && zoom > 0 {
		markers = fastMergeMarkersByZoom(markers, zoom, radiusForZoom(zoom))
	}
	if query.Get("include") == "environment" {
		for start := 0; start < len(markers); start += 100 {
			if err := store.HydrateEnvironment(request.Context(), markers[start:min(start+100, len(markers))]); err != nil {
				return nil, err
			}
		}
	}
	return markers, nil
}

type environmentMessage struct {
	Event     string                      `json:"event"`
	Marker    *database.Marker            `json:"marker,omitempty"`
	Summary   *markerStreamSummary        `json:"summary,omitempty"`
	Altitude  *environment.MarkerAltitude `json:"altitude,omitempty"`
	TrackType string                      `json:"trackType,omitempty"`
	Error     string                      `json:"error,omitempty"`
}

type markerGeoid func(environment.Location) *float64

func attachEllipsoidHeight(marker *database.Marker, geoid markerGeoid) {
	if marker.Transport == database.OrbitTransport && !marker.SpaceTrack {
		if marker.AltitudeValid && !math.IsNaN(marker.Altitude) && !math.IsInf(marker.Altitude, 0) {
			height := marker.Altitude
			marker.EllipsoidHeight = &height
		}
		return
	}
	altitude := marker.PopupAltitude
	if altitude == nil {
		return
	}
	if altitude.Ellipsoid != nil {
		marker.EllipsoidHeight = altitude.Ellipsoid
		return
	}
	if altitude.RecordedDatumUnknown && altitude.Recorded != nil && *altitude.Recorded > 0 {
		// Cesium uses this estimate only for the aircraft layer.
		marker.EllipsoidHeight = altitude.Recorded
		return
	}
	if geoid == nil || altitude.SeaLevel == nil {
		return
	}
	offset := geoid(environment.Location{Lat: marker.Lat, Lon: marker.Lon})
	if offset != nil {
		height := *altitude.SeaLevel + *offset
		if !math.IsNaN(height) && !math.IsInf(height, 0) {
			marker.EllipsoidHeight = &height
		}
	}
}

func websocketEnvironmentHandler(store *database.Database, geoid markerGeoid) http.Handler {
	return websocket.Server{
		Handshake: func(config *websocket.Config, request *http.Request) error {
			origin, err := websocket.Origin(config, request)
			if err != nil {
				return err
			}
			if origin == nil || origin.Host != request.Host {
				return errors.New("environment WebSocket origin must match the request host")
			}
			return nil
		},
		Handler: func(connection *websocket.Conn) {
			_ = connection.SetWriteDeadline(time.Now().Add(45 * time.Second))
			request := connection.Request()
			query := request.URL.Query()
			if query.Get("marker_altitude") == "1" {
				markerAltitudeWebSocket(store, connection, query)
				return
			}
			if query.Has("speeds") {
				streamFilteredMarkersWebSocket(store, connection, request, geoid)
				return
			}
			zoom := parseMarkerStreamZoom(query.Get("zoom"))
			markers, err := airborneMarkers(store, request, zoom, query.Get("playback") == "1")
			if err != nil {
				_ = websocket.JSON.Send(connection, environmentMessage{Event: "error", Error: "airborne lookup failed"})
				return
			}
			for index := range markers {
				if err := websocket.JSON.Send(connection, environmentMessage{Event: "marker", Marker: &markers[index]}); err != nil {
					return
				}
			}
			_ = websocket.JSON.Send(connection, environmentMessage{Event: "done"})
		},
	}
}

func parseAltitudeMarker(query url.Values) (database.Marker, bool) {
	marker := database.Marker{TrackID: query.Get("trackID")}
	date, err := strconv.ParseInt(query.Get("date"), 10, 64)
	if err != nil || marker.TrackID == "" {
		return database.Marker{}, false
	}
	marker.Date = date
	if rawID := query.Get("rawID"); rawID != "" {
		id, err := strconv.ParseInt(rawID, 10, 64)
		if err != nil || id <= 0 {
			return database.Marker{}, false
		}
		marker.ID = id
	}
	for _, field := range []struct {
		key    string
		target *float64
	}{
		{"lat", &marker.Lat}, {"lon", &marker.Lon}, {"doseRate", &marker.DoseRate},
		{"countRate", &marker.CountRate}, {"speed", &marker.Speed},
	} {
		number, err := strconv.ParseFloat(query.Get(field.key), 64)
		if err != nil || math.IsNaN(number) || math.IsInf(number, 0) {
			return database.Marker{}, false
		}
		*field.target = number
	}
	return marker, marker.Speed >= 0 && (environment.Location{Lat: marker.Lat, Lon: marker.Lon}).Valid()
}

func markerAltitudeWebSocket(store *database.Database, connection *websocket.Conn, query url.Values) {
	const lookupTimeout = 5 * time.Second
	_ = connection.SetDeadline(time.Now().Add(lookupTimeout))
	marker, valid := parseAltitudeMarker(query)
	if !valid {
		_ = websocket.JSON.Send(connection, environmentMessage{Event: "error", Error: "invalid marker"})
		return
	}

	// Socket closure cancels the queued SQL read even if the popup closed
	// before the server wrote its reply.
	session := make(chan struct{})
	go func() {
		defer close(session)
		var unused [1]byte
		_, _ = connection.Read(unused[:])
	}()
	boundary, cancel := context.WithTimeout(connection.Request().Context(), lookupTimeout)
	defer cancel()
	go cancelOnSessionClose(session, boundary.Done(), cancel)

	markers := []database.Marker{marker}
	if err := store.LoadMarkerCards(boundary, markers); err != nil {
		if boundary.Err() == nil {
			log.Printf("marker altitude lookup: %v", err)
			_ = websocket.JSON.Send(connection, environmentMessage{Event: "error", Error: "marker altitude lookup failed"})
		}
		return
	}
	altitude := environment.Value(markers[0].PopupAltitude)
	statuses, err := store.TrackAircraftStatuses(boundary, []string{marker.TrackID})
	if err != nil {
		log.Printf("marker transport lookup: %v", err)
	}
	var trackType string
	if err == nil {
		trackType = statuses[marker.TrackID].Transport(marker.Speed)
	}
	_ = websocket.JSON.Send(connection, environmentMessage{Event: "altitude", Altitude: &altitude, TrackType: trackType})
}

func streamFilteredMarkersWebSocket(store *database.Database, connection *websocket.Conn, request *http.Request, geoid markerGeoid) {
	// A send failure terminates the SQL boundary and its streaming channels.
	boundary, cancel := context.WithCancel(request.Context())
	defer cancel()

	session := make(chan struct{})
	query := request.URL.Query()
	flowControlled := query.Get("playback") == "1" && query.Get("flow") == "1"
	if flowControlled {
		connection.MaxPayloadBytes = 64
	}
	credits := make(chan struct{}, 1)
	go func() {
		defer close(session)
		if flowControlled {
			for {
				var command string
				if err := websocket.JSON.Receive(connection, &command); err != nil || command != "next" {
					return
				}
				select {
				case credits <- struct{}{}:
				default:
				}
			}
		}
		var unused [1]byte
		_, _ = connection.Read(unused[:])
	}()
	go cancelOnSessionClose(session, boundary.Done(), cancel)

	const batchSize = 128
	var sent int
	send := func(message environmentMessage) error {
		_ = connection.SetWriteDeadline(time.Now().Add(45 * time.Second))
		return websocket.JSON.Send(connection, message)
	}
	waitForCredit := func() error {
		heartbeat := time.NewTicker(20 * time.Second)
		defer heartbeat.Stop()
		for {
			select {
			case <-boundary.Done():
				return boundary.Err()
			case <-credits:
				return nil
			case <-heartbeat.C:
				if err := send(environmentMessage{Event: "heartbeat"}); err != nil {
					return err
				}
			}
		}
	}
	streamFilteredMarkers(boundary, store, query, geoid, func(message environmentMessage) error {
		if !flowControlled || message.Event != "marker" {
			return send(message)
		}
		if sent == batchSize {
			if err := waitForCredit(); err != nil {
				return err
			}
			sent = 0
		}
		if err := send(message); err != nil {
			return err
		}
		sent++
		if sent == batchSize {
			return send(environmentMessage{Event: "more"})
		}
		return nil
	}, nil)
}

// The filtered query and its event ordering are shared by both transports.
func streamFilteredMarkers(boundary context.Context, store *database.Database, query url.Values, geoid markerGeoid, send func(environmentMessage) error, transfer *webdelivery.EventStream) {
	started := time.Now()
	var cardTiming chan database.MarkerCardTiming
	firstSent := false
	if profiler.Enabled(boundary) {
		cardTiming = make(chan database.MarkerCardTiming, 1)
		defer func() {
			select {
			case sample := <-cardTiming:
				profiler.Stage(boundary, "filtered/sql-query", started, sample.Query)
				profiler.Stage(boundary, "filtered/sql-first-row", started, sample.FirstRow)
				profiler.Stage(boundary, "filtered/sql-first-page", started, sample.Page)
				profiler.Stage(boundary, "filtered/cards", started, sample.Cards)
			default:
			}
		}()
	}
	zoom := parseMarkerStreamZoom(query.Get("zoom"))
	minLat, _ := strconv.ParseFloat(query.Get("minLat"), 64)
	minLon, _ := strconv.ParseFloat(query.Get("minLon"), 64)
	maxLat, _ := strconv.ParseFloat(query.Get("maxLat"), 64)
	maxLon, _ := strconv.ParseFloat(query.Get("maxLon"), 64)
	dateFrom, _ := strconv.ParseInt(query.Get("dateFrom"), 10, 64)
	dateTo, _ := strconv.ParseInt(query.Get("dateTo"), 10, 64)
	ranges, aircraft := markerSpeedSelection(query.Get("speeds"))
	if len(ranges) == 0 && aircraft != database.AircraftOrbit {
		_ = send(environmentMessage{Event: "done"})
		return
	}

	spatial := query.Get("spatial") == "1"
	var markers <-chan database.Marker
	var failures <-chan error
	var summaries <-chan markerStreamSummary
	if query.Get("playback") == "1" {
		if spatial && aircraft == database.AircraftInclude && len(ranges) == 1 {
			zoom = 0
		}
		markers, failures = store.StreamMarkersByZoomBoundsSpeedOrderedByTrackDate(
			boundary, zoom, minLat, minLon, maxLat, maxLon, dateFrom, dateTo, ranges, store.Driver, aircraft)
	} else {
		layerZoom := zoom
		resolution := query.Get("resolution")
		detailedFlight := resolution == "raw" ||
			(resolution == "" && spatial && flightMarkerSelection(aircraft) && zoom >= 15)
		if detailedFlight {
			layerZoom = 0
		}
		markers, failures = store.StreamMarkerCards(
			boundary, "", layerZoom, database.Bounds{MinLat: minLat, MinLon: minLon, MaxLat: maxLat, MaxLon: maxLon}, ranges, aircraft, cardTiming)
		markers, summaries = summarizeMarkerStream(boundary, markers, parseMarkerStreamVisibleBounds(query), dateFrom, dateTo)
		if !detailedFlight {
			markers = aggregateMarkerCells(boundary, markers, nil, zoom, spatial && flightMarkerSelection(aircraft))
		}
	}
	for markers != nil || failures != nil {
		var flushDue <-chan time.Time
		if transfer != nil {
			flushDue = transfer.FlushDue()
		}
		select {
		case <-flushDue:
			if transfer.Flush() != nil {
				return
			}
		case <-boundary.Done():
			return
		case failure, open := <-failures:
			if !open {
				failures = nil
			} else if failure != nil {
				log.Printf("stream filtered markers: %v", failure)
				_ = send(environmentMessage{Event: "error", Error: "marker lookup failed"})
				return
			}
		case marker, open := <-markers:
			if !open {
				markers = nil
				continue
			}
			if spatial {
				attachEllipsoidHeight(&marker, geoid)
			}
			if err := send(environmentMessage{Event: "marker", Marker: &marker}); err != nil {
				return
			}
			if cardTiming != nil && !firstSent {
				firstSent = true
				profiler.Stage(boundary, "filtered/first-send", started, time.Since(started))
			}
		}
	}
	if summaries != nil {
		if summary, open := <-summaries; open {
			if err := send(environmentMessage{Event: "meta", Summary: &summary}); err != nil {
				return
			}
		}
	}
	_ = send(environmentMessage{Event: "done"})
}

func filteredMarkersSSE(store *database.Database, geoid markerGeoid, pools ...webdelivery.CompressorPool) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		transfer, err := webdelivery.OpenEventStream(writer, request, pools...)
		if err != nil || transfer == nil {
			return
		}
		defer transfer.Stop()
		writeFilteredMarkerEvents(store, request, geoid, transfer)
	}
}

func writeFilteredMarkerEvents(store *database.Database, request *http.Request, geoid markerGeoid, transfer *webdelivery.EventStream) {
	boundary, cancel := context.WithCancel(request.Context())
	defer cancel()
	streamFilteredMarkers(boundary, store, request.URL.Query(), geoid, func(message environmentMessage) error {
		switch message.Event {
		case "marker":
			return transfer.SendJSONMarker(message.Marker)
		case "meta":
			encoded, err := json.Marshal(message.Summary)
			if err != nil {
				return err
			}
			return transfer.Send("meta", string(encoded))
		case "error", "done":
			completion := "end"
			if message.Event == "error" {
				completion = message.Error
			}
			if err := transfer.Send("done", completion); err != nil {
				return err
			}
			return transfer.Finish()
		}
		return nil
	}, transfer)
}

const markerRegionLimit = 16

type markerRegionRequest struct {
	ID    int    `json:"regionID"`
	Layer string `json:"layer"`
	Query string `json:"query"`
}

type markerRegionEvent struct {
	ID       int                              `json:"regionID"`
	Event    string                           `json:"event"`
	Data     string                           `json:"payload"`
	Cursor   string                           `json:"cursor,omitempty"`
	Prepared *webdelivery.PreparedMarkerBlock `json:"-"`
}

type markerRegionCursor struct {
	Scope    string `json:"scope"`
	Revision string `json:"revision"`
	Date     int64  `json:"date"`
	ID       int64  `json:"id"`
}

func signMarkerRegionCursor(secret []byte, cursor markerRegionCursor) string {
	payload, _ := json.Marshal(cursor)
	signature := hmac.New(sha256.New, secret)
	_, _ = signature.Write(payload)
	return "v2." + base64.RawURLEncoding.EncodeToString(payload) + "." +
		base64.RawURLEncoding.EncodeToString(signature.Sum(nil))
}

func readMarkerRegionCursor(secret []byte, token string) (markerRegionCursor, bool) {
	var cursor markerRegionCursor
	prefix, token, ok := strings.Cut(token, ".")
	payload, signature, separated := strings.Cut(token, ".")
	if !ok || prefix != "v2" || !separated || len(token) > 1024 {
		return cursor, false
	}
	raw, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return cursor, false
	}
	digest, err := base64.RawURLEncoding.DecodeString(signature)
	if err != nil {
		return cursor, false
	}
	expected := hmac.New(sha256.New, secret)
	_, _ = expected.Write(raw)
	if !hmac.Equal(expected.Sum(nil), digest) || json.Unmarshal(raw, &cursor) != nil {
		return markerRegionCursor{}, false
	}
	return cursor, true
}

func markerHistoryTag(version database.MarkerHistoryVersion, epoch int64) string {
	return fmt.Sprintf("markers-v2:%s:%s:%d", version.Dataset, environment.EGM96Revision(), epoch)
}

func markerRevisionHandler(store *database.Database) http.HandlerFunc {
	return func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet && request.Method != http.MethodHead {
			writer.Header().Set("Allow", "GET, HEAD")
			http.Error(writer, "GET required", http.StatusMethodNotAllowed)
			return
		}
		version, supported, err := store.MarkerHistoryRevision(request.Context(), nil)
		if err != nil || !supported {
			writer.Header().Set("Cache-Control", "no-store")
			writer.WriteHeader(http.StatusNoContent)
			return
		}
		tag := markerHistoryTag(version, version.Head)
		etag := strconv.Quote(tag)
		writer.Header().Set("ETag", etag)
		writer.Header().Set("Cache-Control", "private, no-cache")
		if request.Header.Get("If-None-Match") == etag {
			writer.WriteHeader(http.StatusNotModified)
			return
		}
		writer.Header().Set("Content-Type", "application/json")
		if request.Method != http.MethodHead {
			_ = json.NewEncoder(writer).Encode(tag)
		}
	}
}

// A revision covers the streamed measurements, card projections and cell
// winners. Confirm it again before publishing a completed region.
func writeVersionedMarkerRegion(store *database.Database, request *http.Request, geoid markerGeoid, secret []byte, cache *webdelivery.PreparedMarkerCache, cards *database.MarkerCardCache, emit func(event, data, cursor string) error, emitPrepared func(block webdelivery.PreparedMarkerBlock, cursor string) error) bool {
	boundary, cancel := context.WithCancel(request.Context())
	defer cancel()
	query := request.URL.Query()
	coordinate := func(field string) float64 {
		number, _ := strconv.ParseFloat(query.Get(field), 64)
		return number
	}
	bounds := database.Bounds{MinLat: coordinate("minLat"), MinLon: coordinate("minLon"), MaxLat: coordinate("maxLat"), MaxLon: coordinate("maxLon")}
	profiling := profiler.Enabled(boundary)
	readRevision := func() (database.MarkerHistoryVersion, bool, error) {
		if profiling {
			started := time.Now()
			defer func() { profiler.Stage(boundary, "markers/revision-query", started, time.Since(started)) }()
		}
		return store.MarkerHistoryRevision(boundary, &bounds)
	}
	version, supported, err := readRevision()
	if err != nil || !supported {
		if strings.HasPrefix(query.Get("resume"), "v2.") {
			_ = emit("done", "reset", "")
			return true
		}
		return false
	}
	revision := markerHistoryTag(version, version.Region)
	head := markerHistoryTag(version, version.Head)
	validation, resume := query.Get("validate"), query.Get("resume")
	query.Del("validate")
	query.Del("resume")
	// The endpoint serves public historical data only. Bind its versioned
	// scope to the canonical query, including the region and its filters.
	queryScope := sha256.Sum256([]byte("public-historical:" + query.Encode()))
	scope := fmt.Sprintf("%x", queryScope[:])
	var after *database.MarkerCardPosition
	if resume != "" {
		cursor, valid := readMarkerRegionCursor(secret, resume)
		if !valid || cursor.Revision != revision || cursor.Scope != scope {
			_ = emit("done", "reset", "")
			return true
		}
		after = &database.MarkerCardPosition{Date: cursor.Date, ID: cursor.ID}
	}
	revisionPayload, _ := json.Marshal(struct {
		Revision string `json:"revision"`
		Head     string `json:"head"`
	}{revision, head})
	if emit("revision", string(revisionPayload), "") != nil {
		return true
	}
	if validation == revision && after == nil {
		profiler.Count(boundary, "markers/region-revision-unchanged", 1)
		_ = emit("done", "unchanged", "")
		return true
	}
	if validation != "" {
		profiler.Count(boundary, "markers/region-revision-changed", 1)
	}
	sign := func(date, id int64) string {
		return signMarkerRegionCursor(secret, markerRegionCursor{Scope: scope, Revision: revision, Date: date, ID: id})
	}
	zoom := parseMarkerStreamZoom(query.Get("zoom"))
	stagePrefix := "markers/"
	ranges, aircraft := markerSpeedSelection(query.Get("speeds"))
	spatial := flightMarkerSelection(aircraft)
	if spatial {
		stagePrefix = "filtered/"
	} else {
		zoom = mapMarkerStreamZoom(zoom)
	}
	raw := query.Get("resolution") == "raw" ||
		(spatial && query.Get("resolution") == "" && zoom >= 15)
	layerZoom := zoom
	if raw {
		layerZoom = 0
	}
	dateFrom, _ := strconv.ParseInt(query.Get("dateFrom"), 10, 64)
	dateTo, _ := strconv.ParseInt(query.Get("dateTo"), 10, 64)
	visibleBounds := parseMarkerStreamVisibleBounds(query)
	var visible *database.Bounds
	if visibleBounds != nil {
		visible = &visibleBounds.bounds
	}
	summaryKey, preparedKey, legacyKey := markerRegionCacheKeys(query, revision, scope)
	readSummary := func() (markerStreamSummary, error) {
		return store.ReadMarkerRegionSummary(boundary, layerZoom, bounds, ranges, aircraft, visible)
	}
	if profiling && cache != nil {
		defer func() {
			stats := cache.Stats()
			profiler.CountSize(boundary, "markers/prepared-budget-bytes", stats.Budget)
			profiler.CountSize(boundary, "markers/prepared-cache-bytes", stats.Bytes)
			profiler.CountSize(boundary, "markers/prepared-build-reserved-bytes", stats.Reserved)
			profiler.CountSize(boundary, "markers/prepared-cache-entries", int64(stats.Entries))
			profiler.Count(boundary, "markers/prepared-cache-evictions", stats.Evictions)
		}()
	}
	var prepared *webdelivery.PreparedMarkerWriter
	if cache != nil && emitPrepared != nil {
		replay := func(packageKey string) bool {
			file, err := cache.Open(packageKey)
			if err != nil {
				return false
			}
			defer func() {
				if err := file.Close(); err != nil {
					log.Printf("close prepared marker package: %v", err)
				}
			}()
			var payload string
			var reused int64
			replayed, replayErr := replayPreparedRegion(boundary.Done(), file, after,
				func(event, body, cursor string) error {
					payload = body
					return nil
				}, func(block webdelivery.PreparedMarkerBlock, cursor string) error {
					reused += int64(len(block.Payload))
					return emitPrepared(block, cursor)
				}, sign)
			if replayErr != nil {
				if !errors.Is(replayErr, errPreparedMarkerDelivery) {
					cache.Remove(packageKey, file)
					profiler.Count(boundary, "markers/prepared-invalid", 1)
					if replayed {
						_ = emit("done", "error", "")
					}
				}
				return replayed
			}
			if !replayed {
				return false
			}
			if payload == "null" {
				payload = cache.LookupMetadata(summaryKey)
				if payload == "" {
					profiler.Count(boundary, "markers/prepared-summary-misses", 1)
					summary, err := readSummary()
					if err != nil {
						_ = emit("done", "error", "")
						return true
					}
					encoded, _ := json.Marshal(summary)
					payload = string(encoded)
				} else {
					profiler.Count(boundary, "markers/prepared-summary-hits", 1)
				}
			}
			current, supported, err := readRevision()
			if err != nil || !supported || markerHistoryTag(current, current.Region) != revision {
				_ = emit("done", "reset", "")
				return true
			}
			cache.StoreMetadata(summaryKey, payload)
			if emit("meta", payload, "") != nil {
				return true
			}
			profiler.CountSize(boundary, "markers/prepared-reused-bytes", reused)
			if file.InMemory() {
				profiler.Count(boundary, "markers/prepared-memory-hits", 1)
			} else {
				profiler.Count(boundary, "markers/prepared-disk-hits", 1)
				cache.Remember(packageKey, file)
			}
			_ = emit("done", "end", "")
			return true
		}
		for {
			if replay(preparedKey) || replay(legacyKey) {
				return true
			}
			if after != nil {
				break
			}
			wait, release := cache.Claim(preparedKey, boundary.Done())
			if release != nil {
				defer release()
				// Publication may have completed between the read and the claim.
				if replay(preparedKey) {
					return true
				}
				prepared = cache.Create()
				break
			}
			if wait == nil {
				profiler.Count(boundary, "markers/prepared-admission-miss", 1)
				break
			}
			queuedAt := time.Now()
			select {
			case <-wait:
				profiler.Stage(boundary, "markers/prepared-queue", queuedAt, time.Since(queuedAt))
				if replay(preparedKey) {
					return true
				}
			case <-boundary.Done():
				return true
			}
			break
		}
		profiler.Count(boundary, "markers/prepared-misses", 1)
	}
	summaryRecorded := false
	preparationStarted := time.Now()
	defer func() {
		if prepared != nil && !summaryRecorded {
			profiler.Count(boundary, "markers/prepared-incomplete", 1)
		}

	}()
	var position database.MarkerCardPosition
	recordingEmit := func(event, payload, cursor string) error {
		if err := emit(event, payload, cursor); err != nil {
			return err
		}
		if prepared != nil {
			var err error
			switch event {
			case "":
				err = prepared.Add(webdelivery.PreparedMarker, position.Date, position.ID, payload)
			case "markers":
				err = prepared.Add(webdelivery.PreparedMarkers, position.Date, position.ID, payload)
			case "meta":
				err = prepared.Add(webdelivery.PreparedSummary, 0, 0, "null")
				summaryRecorded = err == nil
			}
			if err != nil {
				profiler.Count(boundary, "markers/prepared-oversize", 1)
				prepared = nil
			}
		}
		return nil
	}
	transfer := webdelivery.NewKeysetRegionStream(boundary, recordingEmit, func(date, id int64) string {
		position = database.MarkerCardPosition{Date: date, ID: id}
		return sign(date, id)
	})
	defer transfer.Stop()
	type summaryResult struct {
		summary markerStreamSummary
		err     error
	}
	var summaryReply <-chan summaryResult
	var inlineSummary *markerSummaryAccumulator
	started := time.Now()
	var cardTiming chan database.MarkerCardTiming
	if profiling {
		cardTiming = make(chan database.MarkerCardTiming, 1)
		defer func() {
			select {
			case sample := <-cardTiming:
				profiler.Stage(boundary, stagePrefix+"sql-query", started, sample.Query)
				profiler.Stage(boundary, stagePrefix+"sql-first-row", started, sample.FirstRow)
				profiler.Stage(boundary, stagePrefix+"sql-first-page", started, sample.Page)
				profiler.Stage(boundary, stagePrefix+"cards", started, sample.Cards)
			default:
			}
		}()
	}
	read := database.RegionMarkerRead{After: after, DateFrom: dateFrom, DateTo: dateTo, CardCache: cards, CardRevision: revision}
	if store.Driver == "pgx" {
		read.PageSize = 4096
	}
	heightSelection := !raw && spatial
	var selectMarker func(*database.Marker) bool
	if !raw && !heightSelection {
		selectMarker = newMarkerCellSelection(zoom, false)
	}
	var summary markerStreamSummary
	var summaryPayload string
	if cache != nil {
		summaryPayload = cache.LookupMetadata(summaryKey)
	}
	if summaryPayload != "" {
		if err := json.Unmarshal([]byte(summaryPayload), &summary); err != nil {
			summaryPayload = ""
		}
	}
	if summaryPayload == "" {
		if after != nil || dateFrom != 0 || dateTo != 0 {
			replies := make(chan summaryResult, 1)
			summaryReply = replies
			go func() {
				summary, err := readSummary()
				replies <- summaryResult{summary, err}
			}()
		} else {
			inlineSummary = &markerSummaryAccumulator{visibleBounds: visibleBounds}
		}
	}
	var inlineReply chan markerStreamSummary
	if inlineSummary != nil {
		inlineReply = make(chan markerStreamSummary, 1)
		read.ObservePage = inlineSummary.addPage
		read.Complete = func() { inlineReply <- inlineSummary.result() }
	}
	var candidateBlocks <-chan map[markerCandidateTile][]database.Marker
	if cache != nil && cache.Enabled() && after == nil && dateFrom == 0 && dateTo == 0 {
		read.CachedCandidates, candidateBlocks = useMarkerCandidateBlocks(boundary, cache, bounds, layerZoom, zoom, query.Get("speeds"), revision, prepared != nil, &read)
	}
	if selectMarker != nil {
		read.SelectPage = func(page []database.Marker) []database.Marker {
			selected := page[:0]
			for _, marker := range page {
				if selectMarker(&marker) {
					selected = append(selected, marker)
				}
			}
			return selected
		}
	}
	markers, failures := store.StreamRegionMarkerCards(boundary, layerZoom, bounds, ranges, aircraft, read, cardTiming)
	if heightSelection {
		markers = aggregateMarkerCells(boundary, markers, nil, zoom, true)
	}
	firstSent := false
	var delivered uint64
	defer func() { profiler.Count(boundary, "markers/sql-rows-delivered", delivered) }()
	for markers != nil || failures != nil || summaryReply != nil {
		select {
		case <-boundary.Done():
			return true
		case <-transfer.FlushDue():
			if transfer.Flush() != nil {
				return true
			}
		case err, open := <-failures:
			if open && err != nil {
				_ = emit("done", "error", "")
				return true
			}
			failures = nil
		case result := <-summaryReply:
			if result.err != nil {
				_ = emit("done", "error", "")
				return true
			}
			summary = result.summary
			summaryReply = nil
		case marker, open := <-markers:
			if !open {
				markers = nil
				continue
			}
			if spatial {
				attachEllipsoidHeight(&marker, geoid)
			}
			if transfer.SendKeysetMarker(marker, marker.Date, marker.ID) != nil {
				return true
			}
			delivered++
			if !firstSent && cardTiming != nil {
				firstSent = true
				profiler.Stage(boundary, stagePrefix+"first-send", started, time.Since(started))
			}
		}
	}
	current, supported, err := readRevision()
	if err != nil || !supported || markerHistoryTag(current, current.Region) != revision {
		_ = emit("done", "reset", "")
		return true
	}
	if inlineReply != nil {
		select {
		case summary = <-inlineReply:
		case <-boundary.Done():
			return true
		}
	}
	if candidateBlocks != nil {
		blocks := <-candidateBlocks
		for tile, markers := range blocks {
			encoded, err := json.Marshal(markers)
			if err == nil && len(encoded) <= markerCandidateBlockBytes {
				cache.StoreMetadata(tile.cacheKey(revision, layerZoom, zoom, query.Get("speeds")), string(encoded))
			}
		}
	}
	payload, _ := json.Marshal(summary)
	if cache != nil && summaryPayload == "" {
		cache.StoreMetadata(summaryKey, string(payload))
	}
	if transfer.Send("meta", string(payload)) != nil {
		return true
	}
	if transfer.Send("done", "end") == nil && prepared != nil && summaryRecorded {
		bytes := cache.Commit(preparedKey, prepared)
		profiler.Stage(boundary, "markers/prepared-build", preparationStarted, time.Since(preparationStarted))
		profiler.CountSize(boundary, "markers/prepared-generated-bytes", int64(bytes))
	}
	return true
}

// A block contains input rows before viewport clipping or LOD selection.
// A warm region uses blocks only when their coverage is complete.
type markerCandidateTile struct{ lat, lon int }

const markerCandidateBlockBytes = 512 << 10
const markerCandidateRegionRows = 4096

func (tile markerCandidateTile) cacheKey(revision string, layerZoom, gridZoom int, speeds string) string {
	return fmt.Sprintf("candidate-v1:%s:%d:%d:%d:%d:%s", revision, layerZoom, gridZoom, tile.lat, tile.lon, speeds)
}

func useMarkerCandidateBlocks(boundary context.Context, cache *webdelivery.PreparedMarkerCache, bounds database.Bounds, layerZoom, gridZoom int, speeds, revision string, collect bool, read *database.RegionMarkerRead) ([]database.Marker, <-chan map[markerCandidateTile][]database.Marker) {
	if bounds.MinLat < -90 || bounds.MaxLat > 90 || bounds.MinLon < -180 || bounds.MaxLon > 180 ||
		bounds.MinLat > bounds.MaxLat || bounds.MinLon > bounds.MaxLon ||
		math.IsNaN(bounds.MinLat+bounds.MaxLat+bounds.MinLon+bounds.MaxLon) {
		return nil, nil
	}
	width := math.Ldexp(512, -gridZoom)
	cell := func(latitude, longitude float64) markerCandidateTile {
		return markerCandidateTile{int(math.Floor(latitude / width)), int(math.Floor(longitude / width))}
	}
	first, last := cell(bounds.MinLat, bounds.MinLon), cell(bounds.MaxLat, bounds.MaxLon)
	if (last.lat-first.lat+1)*(last.lon-first.lon+1) > markerRegionLimit {
		return nil, nil
	}
	capture := make(map[markerCandidateTile][]database.Marker)
	var results = make([]database.Marker, 0)
	complete := true
	for lat := first.lat; lat <= last.lat; lat++ {
		for lon := first.lon; lon <= last.lon; lon++ {
			tile := markerCandidateTile{lat, lon}
			key := tile.cacheKey(revision, layerZoom, gridZoom, speeds)
			encoded := cache.LookupMetadata(key)
			var rows []database.Marker
			if encoded == "" || json.NewDecoder(strings.NewReader(encoded)).Decode(&rows) != nil {
				complete = false
				if collect && float64(lat)*width >= bounds.MinLat && float64(lat+1)*width <= bounds.MaxLat &&
					float64(lon)*width >= bounds.MinLon && float64(lon+1)*width <= bounds.MaxLon {
					capture[tile] = nil
				}
				continue
			}
			for _, marker := range rows {
				if marker.Lat >= bounds.MinLat && marker.Lat <= bounds.MaxLat && marker.Lon >= bounds.MinLon && marker.Lon <= bounds.MaxLon {
					results = append(results, marker)
				}
			}
			if len(results) > markerCandidateRegionRows {
				return nil, nil
			}
		}
	}
	if complete {
		sort.Slice(results, func(i, j int) bool {
			if results[i].Date != results[j].Date {
				return results[i].Date < results[j].Date
			}
			return results[i].ID < results[j].ID
		})
		profiler.Count(boundary, "markers/candidate-cache-hits", 1)
		profiler.Count(boundary, "markers/candidate-cache-reused-rows", uint64(len(results)))
		return results, nil
	}
	profiler.Count(boundary, "markers/candidate-cache-misses", 1)
	if len(capture) == 0 {
		return nil, nil
	}
	observe, completeRead := read.ObservePage, read.Complete
	storedRows := 0
	result := make(chan map[markerCandidateTile][]database.Marker, 1)
	read.ObservePage = func(page []database.Marker) {
		if observe != nil {
			observe(page)
		}
		for _, marker := range page {
			tile := cell(marker.Lat, marker.Lon)
			if rows, found := capture[tile]; found {
				storedRows++
				if storedRows > markerCandidateRegionRows {
					capture = nil
					break
				}
				capture[tile] = append(rows, marker)
			}
		}
	}
	read.Complete = func() {
		if completeRead != nil {
			completeRead()
		}
		result <- capture
	}
	return nil, result
}

// Visible bounds only affect metadata. Keep the original cursor scope and
// legacy disk key so existing clients and complete on-disk packages still work.
func markerRegionCacheKeys(query url.Values, revision, scope string) (summary, packageKey, legacy string) {
	copyQuery := make(url.Values, len(query))
	for name, values := range query {
		copyQuery[name] = values
	}
	copyQuery.Del("dateFrom")
	copyQuery.Del("dateTo")
	hash := func(namespace, key string) string {
		if query.Get("speeds") == "orbit" {
			namespace += ":orbit-lod-v2"
		}
		digest := sha256.Sum256([]byte(namespace + ":" + revision + ":" + key))
		return fmt.Sprintf("%x", digest)
	}
	summary = hash("pelora-marker-summary-v1", copyQuery.Encode())
	for name, values := range query {
		copyQuery[name] = values
	}
	for _, name := range []string{"visibleMinLat", "visibleMinLon", "visibleMaxLat", "visibleMaxLon"} {
		copyQuery.Del(name)
	}
	return summary, hash("pelora-marker-blocks-v2", copyQuery.Encode()), hash("pelora-marker-blocks-v1", scope)
}

var errPreparedMarkerDelivery = errors.New("prepared marker delivery stopped")

func replayPreparedRegion(stop <-chan struct{}, file *webdelivery.PreparedMarkerReader, after *database.MarkerCardPosition,
	emit func(event, data, cursor string) error, emitPrepared func(block webdelivery.PreparedMarkerBlock, cursor string) error,
	sign func(date, id int64) string) (bool, error) {
	found := after == nil
	sent := false
	for {
		select {
		case <-stop:
			return sent, errPreparedMarkerDelivery
		default:
		}
		block, err := webdelivery.ReadPreparedMarkerBlock(file)
		if err != nil {
			return sent, err
		}
		if block.Kind == webdelivery.PreparedSummary {
			var trailing [1]byte
			if count, err := file.Read(trailing[:]); count != 0 || !errors.Is(err, io.EOF) {
				return sent, errors.New("invalid prepared marker package trailer")
			}
			if !found {
				return false, nil
			}
			if err := emit("meta", string(block.Payload), ""); err != nil {
				return sent, errPreparedMarkerDelivery
			}
			return true, nil
		}
		if !found {
			found = block.Date == after.Date && block.ID == after.ID
			continue
		}
		if err := emitPrepared(block, sign(block.Date, block.ID)); err != nil {
			return sent, errPreparedMarkerDelivery
		}
		sent = true
	}
}

// One writer owns the HTTP connection. Region workers reuse the historical
// queries and can only hand complete events to the writer.
func markerRegionsHandler(store *database.Database, geoid markerGeoid, pool webdelivery.CompressorPool, cache *webdelivery.PreparedMarkerCache, cards ...*database.MarkerCardCache) http.HandlerFunc {
	var cardCache *database.MarkerCardCache
	if len(cards) != 0 {
		cardCache = cards[0]
	}
	var secret [32]byte
	if _, err := cryptorand.Read(secret[:]); err != nil {
		return func(writer http.ResponseWriter, _ *http.Request) {
			http.Error(writer, "Marker regions unavailable", http.StatusServiceUnavailable)
		}
	}
	return func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodPost {
			writer.Header().Set("Allow", http.MethodPost)
			http.Error(writer, "POST required", http.StatusMethodNotAllowed)
			return
		}
		decoder := json.NewDecoder(http.MaxBytesReader(writer, request.Body, 64<<10))
		decoder.DisallowUnknownFields()
		var regions []markerRegionRequest
		if err := decoder.Decode(&regions); err != nil || len(regions) == 0 || len(regions) > markerRegionLimit || decoder.Decode(new(any)) != io.EOF {
			http.Error(writer, "Invalid marker regions", http.StatusBadRequest)
			return
		}
		jobs := make(chan markerRegionRequest, len(regions))
		seen := make(map[int]struct{}, len(regions))
		for _, region := range regions {
			query, err := url.ParseQuery(region.Query)
			_, duplicate := seen[region.ID]
			if err != nil || duplicate || region.ID < 0 ||
				(region.Layer != "ped" && region.Layer != "car" && region.Layer != "plane" && region.Layer != "orbit") {
				http.Error(writer, "Invalid marker region", http.StatusBadRequest)
				return
			}
			for field, values := range query {
				switch field {
				case "zoom", "minLat", "minLon", "maxLat", "maxLon", "dateFrom", "dateTo",
					"visibleMinLat", "visibleMinLon", "visibleMaxLat", "visibleMaxLon", "resolution", "resume", "validate":
				case "realtime", "speeds", "spatial", "batch", "cursor", "perf":
					delete(query, field)
				default:
					http.Error(writer, "Unsupported marker region field", http.StatusBadRequest)
					return
				}
				if len(values) != 1 {
					http.Error(writer, "Repeated marker region field", http.StatusBadRequest)
					return
				}
			}
			for _, field := range []string{"minLat", "maxLat", "minLon", "maxLon"} {
				coord, err := strconv.ParseFloat(query.Get(field), 64)
				limit := 180.0
				if strings.HasSuffix(field, "Lat") {
					limit = 90
				}
				if err != nil || math.IsNaN(coord) || coord < -limit || coord > limit {
					http.Error(writer, "Invalid marker region bounds", http.StatusBadRequest)
					return
				}
			}
			if query.Get("resolution") != "" && query.Get("resolution") != "raw" && query.Get("resolution") != "aggregate" {
				http.Error(writer, "Invalid marker region resolution", http.StatusBadRequest)
				return
			}
			speedFilter := region.Layer
			if speedFilter == "plane" {
				speedFilter = "flight"
			}
			query.Set("speeds", speedFilter)
			query.Set("realtime", "0")
			query.Set("batch", "1")
			query.Set("cursor", "1")
			if region.Layer == "plane" || region.Layer == "orbit" {
				query.Set("spatial", "1")
			}
			seen[region.ID] = struct{}{}
			region.Query = query.Encode()
			jobs <- region
		}
		close(jobs)
		transfer, err := webdelivery.OpenEventStream(writer, request, pool)
		if err != nil || transfer == nil {
			return
		}
		defer transfer.Stop()
		boundary, cancel := context.WithCancel(request.Context())
		defer cancel()
		events := make(chan markerRegionEvent, 4)
		exited := make(chan struct{}, 4)
		workers := min(4, len(regions))
		rawMarkers := request.Header.Get("X-Pelora-Marker-Format") == "json"
		dispatchedAt := time.Now()
		profiling := profiler.Enabled(boundary)
		requestIDForTrace := writer.Header().Get("X-Pelora-Request-ID")
		writeRegion := func(region markerRegionRequest) {
			regionContext := profiler.MarkerRegion(boundary, region.ID)
			if trace.IsEnabled() {
				var task *trace.Task
				regionContext, task = trace.NewTask(regionContext, "marker-region")
				defer task.End()
				trace.Log(regionContext, "request", requestIDForTrace)
				trace.Log(regionContext, "region", strconv.Itoa(region.ID))
			}
			request := request.Clone(regionContext)
			request.URL.RawQuery = region.Query
			var channelWait time.Duration
			outcome := ""
			if profiling {
				started := time.Now()
				profiler.Stage(regionContext, "markers/dispatch-queue", dispatchedAt, started.Sub(dispatchedAt))
				defer func() {
					profiler.Stage(regionContext, "markers/region-wall", started, time.Since(started))
					profiler.Stage(regionContext, "markers/event-channel", started, channelWait)
					switch outcome {
					case "end", "unchanged":
						profiler.Count(regionContext, "markers/region-completed", 1)
					default:
						profiler.Count(regionContext, "markers/region-failed", 1)
					}
				}()
			}
			send := func(event markerRegionEvent) error {
				if profiling {
					start := time.Now()
					defer func() { channelWait += time.Since(start) }()
				}
				select {
				case events <- event:
					return nil
				case <-boundary.Done():
					return boundary.Err()
				}
			}
			emit := func(event, data, cursor string) error {
				err := send(markerRegionEvent{ID: region.ID, Event: event, Data: data, Cursor: cursor})
				if err == nil && event == "done" {
					outcome = data
				}
				return err
			}
			var emitPrepared func(block webdelivery.PreparedMarkerBlock, cursor string) error
			if rawMarkers {
				emitPrepared = func(block webdelivery.PreparedMarkerBlock, cursor string) error {
					event := ""
					if block.Kind == webdelivery.PreparedMarkers {
						event = "markers"
					}
					return send(markerRegionEvent{ID: region.ID, Event: event, Cursor: cursor, Prepared: &block})
				}
			}
			if !writeVersionedMarkerRegion(store, request, geoid, secret[:], cache, cardCache, emit, emitPrepared) {
				stream := webdelivery.NewRegionStream(request, emit)
				if region.Layer == "plane" || region.Layer == "orbit" {
					writeFilteredMarkerEvents(store, request, geoid, stream)
				} else {
					writeMarkerEvents(nil, request, store, geoid, stream, nil, time.Now())
				}
				stream.Stop()
			}
			if outcome == "" {
				_ = emit("done", "error", "")
			}
		}
		for range workers {
			go func() {
				defer func() { exited <- struct{}{} }()
				for region := range jobs {
					if boundary.Err() != nil {
						return
					}
					writeRegion(region)
				}
			}()
		}
		firstMarker := make(map[int]bool, workers)
		var frame []byte
		var flushTimer *time.Timer
		var flushDue <-chan time.Time
		pendingBytes := 0
		defer func() {
			if flushTimer != nil {
				flushTimer.Stop()
			}
		}()
		flush := func() error {
			if flushDue != nil {
				flushTimer.Stop()
				flushDue = nil
			}
			pendingBytes = 0
			return transfer.Flush()
		}
		writeEvent := func(event markerRegionEvent) error {
			eventContext := profiler.MarkerRegion(boundary, event.ID)
			var serializeStarted time.Time
			if profiling {
				transfer.UseDiagnostics(eventContext)
				defer transfer.UseDiagnostics(boundary)
				serializeStarted = time.Now()
			}
			markers := event.Event == "" || event.Event == "markers"
			if markers && rawMarkers {
				// Marker events already contain a JSON object or array produced by EventStream.
				frame = frame[:0]
				if event.Prepared != nil {
					frame = append(frame, "event: region\ndata: "...)
				}
				frame = append(frame, `{"regionID":`...)
				frame = strconv.AppendInt(frame, int64(event.ID), 10)
				frame = append(frame, `,"event":`...)
				frame = strconv.AppendQuote(frame, event.Event)
				frame = append(frame, `,"cursor":`...)
				frame = strconv.AppendQuote(frame, event.Cursor)
				frame = append(frame, `,"payload":`...)
				if event.Prepared == nil {
					frame = append(frame, event.Data...)
					frame = append(frame, '}')
				}
			} else {
				encoded, err := json.Marshal(event)
				if err != nil {
					return err
				}
				frame = encoded
			}
			var writeStarted time.Time
			if profiling {
				writeStarted = time.Now()
				profiler.Stage(eventContext, "sse/serialize", serializeStarted, writeStarted.Sub(serializeStarted))
			}
			var err error
			if event.Prepared != nil {
				err = transfer.SendPreparedMarkers(frame, *event.Prepared)
				pendingBytes += event.Prepared.RawBytes
			} else {
				err = transfer.SendBytes("region", frame)
			}
			if profiling {
				profiler.Stage(eventContext, "sse/write-frame", writeStarted, time.Since(writeStarted))
			}
			if err != nil {
				return err
			}
			pendingBytes += len(frame)
			if markers && !firstMarker[event.ID] {
				firstMarker[event.ID] = true
				return flush()
			}
			if event.Event == "done" || pendingBytes >= 32<<10 {
				return flush()
			}
			if flushDue == nil {
				const flushInterval = 8 * time.Millisecond
				if flushTimer == nil {
					flushTimer = time.NewTimer(flushInterval)
				} else {
					flushTimer.Reset(flushInterval)
				}
				flushDue = flushTimer.C
			}
			return nil
		}
		for workers != 0 {
			select {
			case <-boundary.Done():
				return
			case <-flushDue:
				if flush() != nil {
					return
				}
			case event := <-events:
				if writeEvent(event) != nil {
					return
				}
			case <-exited:
				workers--
			}
		}
		// Workers only signal exit after their last enqueue.
		for len(events) > 0 {
			if writeEvent(<-events) != nil {
				return
			}
		}
		_ = transfer.Finish()
	}
}

func hydrateMapEnvironment(ctx context.Context, markers []database.Marker) error {
	for start := 0; start < len(markers); start += 100 {
		if err := db.HydrateEnvironment(ctx, markers[start:min(start+100, len(markers))]); err != nil {
			return err
		}
	}
	return nil
}

func getMarkersHandler(w http.ResponseWriter, r *http.Request) {
	if airborneMatches(r.URL.Query()) {
		zoom := parseMarkerStreamZoom(r.URL.Query().Get("zoom"))
		markers, err := airborneMarkers(db, r, zoom, false)
		if err != nil {
			http.Error(w, "Airborne marker lookup failed", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(markers)
		return
	}

	// Use the request context so map tiles cancel promptly when the browser closes,
	// freeing the serialized database lane for ongoing imports.
	ctx := r.Context()

	q := r.URL.Query()
	zoom, _ := strconv.Atoi(q.Get("zoom"))
	minLat, _ := strconv.ParseFloat(q.Get("minLat"), 64)
	minLon, _ := strconv.ParseFloat(q.Get("minLon"), 64)
	maxLat, _ := strconv.ParseFloat(q.Get("maxLat"), 64)
	maxLon, _ := strconv.ParseFloat(q.Get("maxLon"), 64)
	trackID := q.Get("trackID")
	if trackID != "" {
		reference, err := db.ResolveTrackReference(r.Context(), trackID)
		if err != nil {
			http.Error(w, "Track lookup failed", http.StatusInternalServerError)
			return
		}
		trackID = reference.StorageID
	}

	// ----- ✈️🚗🚶 фильтр скорости  ---------------------------------
	sr, aircraft := markerSpeedSelection(q.Get("speeds"))
	if len(sr) == 0 && aircraft != database.AircraftOrbit && q.Get("speeds") != "" { // все выключены
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte("[]"))
		return
	}

	// ----- ⏱️  фильтр времени  ------------------------------------
	var (
		dateFrom int64
		dateTo   int64
	)
	if s := q.Get("dateFrom"); s != "" {
		dateFrom, _ = strconv.ParseInt(s, 10, 64)
	}
	if s := q.Get("dateTo"); s != "" {
		dateTo, _ = strconv.ParseInt(s, 10, 64)
	}

	// ----- запрос к БД  ------------------------------------------
	var (
		markers []database.Marker
		err     error
	)
	if trackID != "" {
		markers, err = db.GetMarkersByTrackIDZoomBoundsSpeed(
			ctx,
			trackID, zoom, minLat, minLon, maxLat, maxLon,
			dateFrom, dateTo, sr, *dbType, aircraft)
	} else {
		markers, err = db.GetMarkersByZoomBoundsSpeed(
			ctx,
			zoom, minLat, minLon, maxLat, maxLon,
			dateFrom, dateTo, sr, *dbType, aircraft)
	}
	if err != nil {
		http.Error(w, "Error fetching markers", http.StatusInternalServerError)
		return
	}

	if *safecastRealtimeEnabled {
		// We only touch realtime tables when the operator explicitly enables the feature.
		if rt, err := db.GetLatestRealtimeByBounds(ctx, minLat, minLon, maxLat, maxLon, *dbType); err == nil {
			for i := range rt {
				// Sanitise detector names on the fly so legacy rows without
				// the new resolver still produce friendly popups.
				rt[i].Tube = safecastrealtime.DetectorLabel(rt[i].Tube, rt[i].Transport, rt[i].DeviceName)
			}
			markers = append(markers, rt...)
		} else {
			log.Printf("realtime query: %v", err)
		}
	}

	if q.Get("include") == "environment" {
		if err := hydrateMapEnvironment(ctx, markers); err != nil {
			http.Error(w, "environment lookup failed", http.StatusInternalServerError)
			return
		}
	}
	logMapQueryActivity(r, trackID, zoom, minLat, minLon, maxLat, maxLon, q.Get("speeds"), dateFrom, dateTo, markers)

	var payload bytes.Buffer
	if err := json.NewEncoder(&payload).Encode(markers); err != nil {
		http.Error(w, "Cannot encode markers", http.StatusInternalServerError)
		return
	}
	_ = webdelivery.WriteText(w, r, "application/json", payload.Bytes())
}

// ========
// Streaming playback markers via NDJSON
// ========

// streamPlaybackHandler streams ordered markers so playback can start once the
// first track buffer is ready, avoiding a full-buffer wait in the browser.
func streamPlaybackHandler(w http.ResponseWriter, r *http.Request) {
	if airborneMatches(r.URL.Query()) {
		markers, err := airborneMarkers(db, r, 0, true)
		if err != nil {
			http.Error(w, "Airborne marker lookup failed", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "application/x-ndjson")
		encoder := json.NewEncoder(w)
		for _, marker := range markers {
			if err := encoder.Encode(marker); err != nil {
				return
			}
		}
		return
	}

	// Use the request context so cancelled playback stops the query promptly.
	ctx := r.Context()

	q := r.URL.Query()
	zoom, _ := strconv.Atoi(q.Get("zoom"))
	minLat, _ := strconv.ParseFloat(q.Get("minLat"), 64)
	minLon, _ := strconv.ParseFloat(q.Get("minLon"), 64)
	maxLat, _ := strconv.ParseFloat(q.Get("maxLat"), 64)
	maxLon, _ := strconv.ParseFloat(q.Get("maxLon"), 64)

	// ----- speed filter ----------------------------------------------------
	sr, aircraft := markerSpeedSelection(q.Get("speeds"))
	if len(sr) == 0 && aircraft != database.AircraftOrbit && q.Get("speeds") != "" {
		w.Header().Set("Content-Type", "application/x-ndjson")
		return
	}

	// ----- date filter -----------------------------------------------------
	var (
		dateFrom int64
		dateTo   int64
	)
	if s := q.Get("dateFrom"); s != "" {
		dateFrom, _ = strconv.ParseInt(s, 10, 64)
	}
	if s := q.Get("dateTo"); s != "" {
		dateTo, _ = strconv.ParseInt(s, 10, 64)
	}

	logStreamActivity(r, "playback_stream", zoom, minLat, minLon, maxLat, maxLon, q.Get("speeds"), dateFrom, dateTo)

	stream, errCh := db.StreamMarkersByZoomBoundsSpeedOrderedByTrackDate(
		ctx,
		zoom, minLat, minLon, maxLat, maxLon,
		dateFrom, dateTo, sr, *dbType, aircraft)

	w.Header().Set("Content-Type", "application/x-ndjson")
	w.Header().Set("Cache-Control", "no-cache")
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "Streaming unsupported", http.StatusInternalServerError)
		return
	}

	enc := json.NewEncoder(w)
	for {
		select {
		case <-ctx.Done():
			return
		case err, ok := <-errCh:
			if !ok {
				errCh = nil
				continue
			}
			if err != nil {
				log.Printf("stream playback markers: %v", err)
				return
			}
			errCh = nil
		case m, ok := <-stream:
			if !ok {
				return
			}
			if err := enc.Encode(m); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// ========
// Streaming markers via SSE
// ========

// aggregateMarkers chooses the most radioactive marker per grid cell while merging the
// static query feed with an optional live stream. Keeping the grid map inside the goroutine
// lets us reuse previous emissions and drop later duplicates without mutexes.
// markerStreamSummary captures stream-wide metadata so the UI can decide when
// to show the date range slider even if the aggregated markers come from a
// single dominant track.
type markerStreamSummary = database.MarkerRegionSummary

type markerSummaryAccumulator struct {
	visibleBounds *markerStreamVisibleBounds
	tracks        map[string]struct{}
	summary       markerStreamSummary
}

func (accumulator *markerSummaryAccumulator) addPage(markers []database.Marker) {
	for _, marker := range markers {
		accumulator.add(marker)
	}
}

func (accumulator *markerSummaryAccumulator) add(marker database.Marker) {
	track := strings.TrimSpace(marker.TrackID)
	if track != "" && !strings.HasPrefix(track, "live:") {
		if accumulator.tracks == nil {
			accumulator.tracks = make(map[string]struct{})
		}
		accumulator.tracks[track] = struct{}{}
	}
	if marker.Date <= 0 {
		return
	}
	summary := &accumulator.summary
	if summary.MinTs == 0 || marker.Date < summary.MinTs {
		summary.MinTs = marker.Date
	}
	summary.MaxTs = max(summary.MaxTs, marker.Date)
	if markerInsideVisibleBounds(marker, accumulator.visibleBounds) {
		summary.VisibleCount++
		if summary.VisibleMinTs == 0 || marker.Date < summary.VisibleMinTs {
			summary.VisibleMinTs = marker.Date
		}
		summary.VisibleMaxTs = max(summary.VisibleMaxTs, marker.Date)
	}
}

func (accumulator *markerSummaryAccumulator) result() markerStreamSummary {
	accumulator.summary.TrackCount = len(accumulator.tracks)
	return accumulator.summary
}

type markerStreamVisibleBounds struct {
	bounds database.Bounds
}

func markerInsideVisibleBounds(m database.Marker, visibleBounds *markerStreamVisibleBounds) bool {
	if visibleBounds == nil {
		return false
	}
	bounds := visibleBounds.bounds
	if m.Lat < bounds.MinLat || m.Lat > bounds.MaxLat {
		return false
	}
	if bounds.MinLon > bounds.MaxLon {
		return m.Lon >= bounds.MinLon || m.Lon <= bounds.MaxLon
	}
	return m.Lon >= bounds.MinLon && m.Lon <= bounds.MaxLon
}

func parseMarkerStreamVisibleBounds(values url.Values) *markerStreamVisibleBounds {
	minLat, errMinLat := strconv.ParseFloat(values.Get("visibleMinLat"), 64)
	minLon, errMinLon := strconv.ParseFloat(values.Get("visibleMinLon"), 64)
	maxLat, errMaxLat := strconv.ParseFloat(values.Get("visibleMaxLat"), 64)
	maxLon, errMaxLon := strconv.ParseFloat(values.Get("visibleMaxLon"), 64)
	if errMinLat != nil || errMinLon != nil || errMaxLat != nil || errMaxLon != nil {
		return nil
	}
	if minLat > maxLat || math.IsNaN(minLat+maxLat+minLon+maxLon) {
		return nil
	}
	return &markerStreamVisibleBounds{
		bounds: database.Bounds{
			MinLat: minLat,
			MinLon: minLon,
			MaxLat: maxLat,
			MaxLon: maxLon,
		},
	}
}

// summarizeMarkerStream forwards markers while tracking aggregate metadata.
// Using a single goroutine and a buffered summary channel keeps the stream
// non-blocking and avoids locks per the Go proverb "Don't communicate by
// sharing memory; share memory by communicating."
func summarizeMarkerStream(ctx context.Context, in <-chan database.Marker, visibleBounds *markerStreamVisibleBounds, dateFrom, dateTo int64, summaryOnly ...bool) (<-chan database.Marker, <-chan markerStreamSummary) {
	out := make(chan database.Marker)
	summaryCh := make(chan markerStreamSummary, 1)

	go func() {
		onlySummary := len(summaryOnly) != 0 && summaryOnly[0]
		profiling := profiler.Enabled(ctx)
		started := time.Now()
		var computing time.Duration
		if profiling {
			defer func() { profiler.Stage(ctx, "markers/summary-compute", started, computing) }()
		}
		defer close(out)
		defer close(summaryCh)

		accumulator := markerSummaryAccumulator{visibleBounds: visibleBounds}

		for {
			select {
			case <-ctx.Done():
				return
			case m, ok := <-in:
				if !ok {
					summaryCh <- accumulator.result()
					return
				}

				var computeStarted time.Time
				if profiling {
					computeStarted = time.Now()
				}
				accumulator.add(m)

				// Apply the selected dates before choosing cell winners. The
				// slider still needs the range of all readings in the view.
				if profiling {
					computing += time.Since(computeStarted)
				}
				if onlySummary || (dateFrom != 0 && m.Date < dateFrom) || (dateTo != 0 && m.Date > dateTo) {
					continue
				}
				select {
				case out <- m:
				case <-ctx.Done():
					return
				}
			}
		}
	}()

	return out, summaryCh
}

func aggregateMarkers(ctx context.Context, base <-chan database.Marker, updates <-chan database.Marker, zoom int) <-chan database.Marker {
	return aggregateMarkerCells(ctx, base, updates, zoom, false)
}

func newMarkerCellSelection(zoom int, spatial bool) func(*database.Marker) bool {
	type cell struct {
		lat, lon int
		height   string
	}
	cells := make(map[cell]markerStrength)
	scale := math.Pow(2, float64(zoom))
	return func(marker *database.Marker) bool {
		cellScale := scale
		if spatial && marker.Transport == database.OrbitTransport && zoom < 15 {
			// Spaceflight tracks cover much larger areas than ground tracks.
			cellScale = math.Max(0.125, math.Ldexp(scale, -min(6, 15-zoom)))
		}
		key := cell{lat: int(marker.Lat * cellScale), lon: int(marker.Lon * cellScale)}
		if spatial {
			key.height = flightHeightCell(*marker, scale)
		}
		strength := strengthOf(*marker)
		if previous, found := cells[key]; found && !strength.wins(previous) {
			return false
		}
		cells[key] = strength
		marker.AggregateKey = strconv.Itoa(key.lat) + ":" + strconv.Itoa(key.lon) + key.height
		return true
	}
}

func aggregateMarkerCells(ctx context.Context, base <-chan database.Marker, updates <-chan database.Marker, zoom int, spatial bool) <-chan database.Marker {
	out := make(chan database.Marker)
	go func() {
		defer close(out)
		selectMarker := newMarkerCellSelection(zoom, spatial)
		baseCh := base
		updateCh := updates

		profiling := profiler.Enabled(ctx)
		started := time.Now()
		var computing time.Duration
		if profiling {
			defer func() { profiler.Stage(ctx, "markers/cell-compute", started, computing) }()
		}
		emit := func(m database.Marker) {
			var computeStarted time.Time
			if profiling {
				computeStarted = time.Now()
			}
			if selectMarker(&m) {
				select {
				case out <- m:
				case <-ctx.Done():
				}
			} else if profiling {
				computing += time.Since(computeStarted)
			}
		}

		for {
			select {
			case <-ctx.Done():
				return
			case m, ok := <-baseCh:
				if !ok {
					baseCh = nil
					if baseCh == nil && updateCh == nil {
						return
					}
					continue
				}
				emit(m)
			case m, ok := <-updateCh:
				if !ok {
					updateCh = nil
					if baseCh == nil && updateCh == nil {
						return
					}
					continue
				}
				emit(m)
			}
		}
	}()
	return out
}

// Keep vertical details that are resolvable at the requested map scale.
func flightHeightCell(marker database.Marker, scale float64) string {
	if marker.Transport == database.OrbitTransport && marker.AltitudeValid {
		return fmt.Sprintf(":orbit:%.0f", math.Floor(marker.Altitude/math.Max(1, 156543/scale)))
	}
	if marker.PopupAltitude == nil {
		return ":unknown"
	}
	altitude := marker.PopupAltitude
	metresPerPixel := math.Max(1, 156543.03392804097*math.Cos(marker.Lat*math.Pi/180)/scale)
	if altitude.SeaLevel != nil {
		return fmt.Sprintf(":msl:%.0f", math.Floor(*altitude.SeaLevel/metresPerPixel))
	}
	if altitude.Ellipsoid != nil {
		return fmt.Sprintf(":ellipsoid:%.0f", math.Floor(*altitude.Ellipsoid/metresPerPixel))
	}
	if altitude.RecordedDatumUnknown && altitude.Recorded != nil && *altitude.Recorded > 0 {
		return fmt.Sprintf(":recorded:%.0f", math.Floor(*altitude.Recorded/metresPerPixel))
	}
	if altitude.AboveGround != nil && !altitude.GroundEstimated {
		return fmt.Sprintf(":agl:%.0f", math.Floor(*altitude.AboveGround/metresPerPixel))
	}
	return ":unknown"
}

func parseMarkerStreamZoom(raw string) int {
	zoom, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || math.IsNaN(zoom) || math.IsInf(zoom, 0) {
		return 1
	}
	rounded := int(math.Round(zoom))
	if rounded < 1 {
		return 1
	}
	if rounded > 20 {
		return 20
	}
	return rounded
}

const (
	trackViewMarkerZoomBoost = 2
)

func mapMarkerStreamZoom(zoom int) int {
	return zoom
}

// streamMarkersHandler streams markers via Server-Sent Events.
// Map views are aggregated for responsiveness while track views preserve order.
func streamMarkersHandler(w http.ResponseWriter, r *http.Request, geoid markerGeoid, pools ...webdelivery.CompressorPool) {
	started := time.Now()
	q := r.URL.Query()
	var airborne []database.Marker
	if airborneMatches(q) && r.Method != http.MethodHead {
		var err error
		airborne, err = airborneMarkers(db, r, parseMarkerStreamZoom(q.Get("zoom")), false)
		if err != nil {
			http.Error(w, "Airborne marker lookup failed", http.StatusInternalServerError)
			return
		}
	}
	var cardTiming chan database.MarkerCardTiming
	if q.Get("perf") == "1" || profiler.Enabled(r.Context()) {
		cardTiming = make(chan database.MarkerCardTiming, 1)
		w.Header().Add("Trailer", "Server-Timing")
	}
	transfer, err := webdelivery.OpenEventStream(w, r, pools...)
	if err != nil || transfer == nil {
		return
	}
	defer transfer.Stop()
	finish := func(message string) {
		if transfer.Send("done", message) == nil {
			_ = transfer.Finish()
		}
	}
	if airborneMatches(q) {
		for _, marker := range airborne {
			if r.Context().Err() != nil {
				return
			}
			if transfer.SendJSONMarker(marker) != nil {
				return
			}
		}
		finish("end")
		return
	}

	writeMarkerEvents(w.Header(), r, db, geoid, transfer, cardTiming, started)
}

func writeMarkerEvents(headers http.Header, r *http.Request, store *database.Database, geoid markerGeoid, transfer *webdelivery.EventStream, cardTiming chan database.MarkerCardTiming, started time.Time) {
	q := r.URL.Query()
	finish := func(message string) {
		if transfer.Send("done", message) == nil {
			_ = transfer.Finish()
		}
	}
	zoom := parseMarkerStreamZoom(q.Get("zoom"))
	minLat, _ := strconv.ParseFloat(q.Get("minLat"), 64)
	minLon, _ := strconv.ParseFloat(q.Get("minLon"), 64)
	maxLat, _ := strconv.ParseFloat(q.Get("maxLat"), 64)
	maxLon, _ := strconv.ParseFloat(q.Get("maxLon"), 64)
	trackID := q.Get("trackID")
	visibleBounds := parseMarkerStreamVisibleBounds(q)
	if trackID != "" {
		reference, err := store.ResolveTrackReference(r.Context(), trackID)
		if err != nil {
			finish("track lookup failed")
			return
		}
		trackID = reference.StorageID
	}
	// parseBool accepts the most common on-values so clients stay lightweight.
	parseBool := func(raw string) bool {
		switch strings.ToLower(strings.TrimSpace(raw)) {
		case "1", "true", "yes", "on":
			return true
		default:
			return false
		}
	}
	includeRealtime := *safecastRealtimeEnabled
	if raw := strings.TrimSpace(q.Get("realtime")); raw != "" {
		includeRealtime = parseBool(raw)
	}
	liveOnly := parseBool(q.Get("liveOnly"))

	// ----- speed filter ----------------------------------------------------
	sr, aircraft := markerSpeedSelection(q.Get("speeds"))
	if len(sr) == 0 && aircraft != database.AircraftOrbit && q.Get("speeds") != "" {
		finish("end")
		return
	}

	dateFrom, _ := strconv.ParseInt(q.Get("dateFrom"), 10, 64)
	dateTo, _ := strconv.ParseInt(q.Get("dateTo"), 10, 64)
	logStreamActivity(r, "marker_stream", zoom, minLat, minLon, maxLat, maxLon, q.Get("speeds"), dateFrom, dateTo)

	// Choose streaming source: either entire map or a single track.
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()
	mapStreamZoom := mapMarkerStreamZoom(zoom)
	rawMeasurements := q.Get("resolution") == "raw"
	trackStreamZoom := zoom
	if trackID != "" {
		// Single-track views can afford denser precomputed layers while
		// staying on the indexed zoom pipeline instead of loading raw tracks.
		trackStreamZoom = zoom + trackViewMarkerZoomBoost
		if trackStreamZoom > 20 {
			trackStreamZoom = 20
		}
		if trackStreamZoom < 1 {
			trackStreamZoom = 1
		}
		if resolvedZoom, err := store.ResolveTrackMarkerZoom(ctx, trackID, trackStreamZoom, *dbType); err == nil {
			trackStreamZoom = resolvedZoom
		} else {
			log.Printf("resolve track marker zoom: %v", err)
		}
	}

	// Resolve one track's transport before opening its marker cursor.
	// Ordinary map streams already identify their transport through the layer.
	var trackStatus database.AircraftStatus
	if trackID != "" && !liveOnly {
		statuses, err := store.TrackAircraftStatuses(ctx, []string{trackID})
		if err != nil {
			log.Printf("stream track transport: %v", err)
		} else {
			trackStatus = statuses[trackID]
		}
	}

	if trackID != "" && parseBool(q.Get("initialTrack")) {
		bounds, found, err := store.MarkerTrackBounds(ctx, trackID, 0)
		if !found && err == nil {
			bounds, found, err = store.MarkerTrackBounds(ctx, trackID, trackStreamZoom)
		}
		if err != nil {
			log.Printf("initial track bounds: %v", err)
		}
		if found {
			trackType := ""
			if trackStatus == database.AircraftConfirmed {
				trackType = trackStatus.Transport(0)
			}
			encoded, _ := json.Marshal(struct {
				database.TrackViewBounds
				TrackType string `json:"trackType,omitempty"`
			}{bounds, trackType})
			if transfer.Send("bounds", string(encoded)) != nil || transfer.Flush() != nil {
				return
			}
		}
	}

	// Resolve the bounds before opening a cursor that waits for this handler to consume it.
	var (
		baseSrc <-chan database.Marker
		errCh   <-chan error
	)
	if !liveOnly {
		streamZoom := mapStreamZoom
		if trackID != "" {
			streamZoom = trackStreamZoom
			if q.Get("spatial") == "1" && zoom >= 15 {
				streamZoom = 0
			}
		}
		if rawMeasurements {
			streamZoom = 0
		}
		baseSrc, errCh = store.StreamMarkerCards(ctx, trackID, streamZoom,
			database.Bounds{MinLat: minLat, MinLon: minLon, MaxLat: maxLat, MaxLon: maxLon}, sr, aircraft, cardTiming)
	}

	var realtime <-chan []database.Marker
	if includeRealtime && *safecastRealtimeEnabled {
		result := make(chan []database.Marker, 1)
		realtime = result
		go func() {
			markers, err := store.GetLatestRealtimeByBounds(ctx, minLat, minLon, maxLat, maxLon, *dbType)
			if err != nil && ctx.Err() == nil {
				log.Printf("realtime query: %v", err)
			}
			select {
			case result <- markers:
			case <-ctx.Done():
			}
		}()
	}

	var streamSrc <-chan database.Marker
	var summaryCh <-chan markerStreamSummary
	if !liveOnly {
		streamSrc, summaryCh = summarizeMarkerStream(ctx, baseSrc, visibleBounds, dateFrom, dateTo)
		if trackID == "" && !rawMeasurements {
			streamSrc = aggregateMarkers(ctx, streamSrc, nil, mapStreamZoom)
		}
	}

	var firstSent time.Duration
	sendMarker := func(marker database.Marker) error {
		if trackID != "" && marker.TrackID == trackID && marker.Speed >= 0 && marker.Transport != database.OrbitTransport {
			marker.TrackType = trackStatus.Transport(marker.Speed)
		}
		if trackID != "" && (q.Get("spatial") == "1" || (q.Get("spatialHeight") == "1" && marker.TrackType == "plane")) {
			attachEllipsoidHeight(&marker, geoid)
		}
		if err := transfer.SendJSONMarker(marker); err != nil {
			return err
		}
		if cardTiming != nil && firstSent == 0 {
			firstSent = time.Since(started)
			profiler.Stage(r.Context(), "markers/first-send", started, firstSent)
		}
		return nil
	}

	for streamSrc != nil || errCh != nil || realtime != nil {
		select {
		case <-ctx.Done():
			return
		case <-transfer.FlushDue():
			if transfer.Flush() != nil {
				return
			}
		case markers := <-realtime:
			realtime = nil
			for _, marker := range markers {
				if sendMarker(marker) != nil {
					return
				}
			}
		case err, ok := <-errCh:
			errCh = nil
			if ok && err != nil {
				finish(err.Error())
				return
			}
		case marker, ok := <-streamSrc:
			if !ok {
				streamSrc = nil
				continue
			}
			if sendMarker(marker) != nil {
				return
			}
		}
	}
	if summaryCh != nil {
		if summary, ok := <-summaryCh; ok {
			encoded, _ := json.Marshal(summary)
			if transfer.Send("meta", string(encoded)) != nil {
				return
			}
		}
	}
	if cardTiming != nil {
		timing := fmt.Sprintf("first_marker_flush;dur=%.2f", float64(firstSent.Microseconds())/1000)
		select {
		case sample := <-cardTiming:
			profiler.Stage(r.Context(), "markers/sql-query", started, sample.Query)
			profiler.Stage(r.Context(), "markers/sql-first-row", started, sample.FirstRow)
			profiler.Stage(r.Context(), "markers/sql-first-page", started, sample.Page)
			profiler.Stage(r.Context(), "markers/cards", started, sample.Cards)
			timing += fmt.Sprintf(", sql_query;dur=%.2f, sql_first_row;dur=%.2f, sql_first_page;dur=%.2f, marker_cards;dur=%.2f",
				float64(sample.Query.Microseconds())/1000, float64(sample.FirstRow.Microseconds())/1000,
				float64(sample.Page.Microseconds())/1000, float64(sample.Cards.Microseconds())/1000)
		default:
		}
		headers.Set("Server-Timing", timing)
	}
	finish("end")
}

// realtimePoint holds a single measurement for realtime history charts.
// Keeping the struct tiny helps when we duplicate slices for aggregation.
type realtimePoint struct {
	Timestamp int64   `json:"timestamp"`
	Value     float64 `json:"value"`
}

// rangeSummary describes the plotted window and aggregation bucket.
// Returning it to the frontend lets JavaScript render friendly titles.
type rangeSummary struct {
	Start         int64 `json:"start"`
	End           int64 `json:"end"`
	BucketSeconds int64 `json:"bucketSeconds"`
}

// historyAggregate bundles the processed realtime readings so the handler can
// serialise the JSON response without juggling several parallel slices.
type historyAggregate struct {
	Series      map[string][]realtimePoint
	ExtraSeries map[string]map[string][]realtimePoint
	Extra       map[string]float64
	Ranges      map[string]rangeSummary
	DeviceName  string
	Transport   string
	Tube        string
	Country     string
}

// realtimeMeasurementPayload moves measurements between goroutines without
// sharing mutable state and keeps channel signatures consistent across helpers.
type realtimeMeasurementPayload struct {
	timestamp int64
	radiation float64
	extras    map[string]float64
	name      string
	transport string
	tube      string
	country   string
}

// decodeRealtimeExtras converts the optional JSON blob with temperature or
// humidity hints into a float map.  Invalid payloads are ignored so noisy
// devices do not break chart rendering.
func decodeRealtimeExtras(raw string) map[string]float64 {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil
	}
	var parsed map[string]float64
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		log.Printf("decode realtime extras: %v", err)
		return nil
	}
	clean := make(map[string]float64, len(parsed))
	for key, value := range parsed {
		if math.IsNaN(value) || math.IsInf(value, 0) {
			continue
		}
		clean[key] = value
	}
	if len(clean) == 0 {
		return nil
	}
	return clean
}

// copyFloatMap duplicates a float map so later mutations do not affect cached
// responses.  We prefer copying over shared state to follow Go's advice of
// communicating values explicitly.
func copyFloatMap(src map[string]float64) map[string]float64 {
	if len(src) == 0 {
		return nil
	}
	dst := make(map[string]float64, len(src))
	for key, value := range src {
		dst[key] = value
	}
	return dst
}

// cloneRealtimePoints allocates a fresh slice so callers can trim or
// resample without affecting other views.
func cloneRealtimePoints(points []realtimePoint) []realtimePoint {
	if len(points) == 0 {
		return nil
	}
	out := make([]realtimePoint, len(points))
	copy(out, points)
	return out
}

// filterPointsSince keeps only values with timestamps at or after the cutoff.
// The helper assumes the input slice is sorted by timestamp.
func filterPointsSince(points []realtimePoint, cutoff int64) []realtimePoint {
	if cutoff <= 0 || len(points) == 0 {
		return cloneRealtimePoints(points)
	}
	idx := sort.Search(len(points), func(i int) bool {
		return points[i].Timestamp >= cutoff
	})
	if idx >= len(points) {
		return nil
	}
	return cloneRealtimePoints(points[idx:])
}

// resampleRealtimePoints collapses samples into evenly sized buckets using the
// average value per bucket.  Returning a new slice keeps the caller's data
// immutable and mirrors the "don't mutate shared structures" guidance.
func resampleRealtimePoints(points []realtimePoint, bucket int64) []realtimePoint {
	if bucket <= 0 || len(points) == 0 {
		return cloneRealtimePoints(points)
	}
	out := make([]realtimePoint, 0, len(points))
	currentBucket := (points[0].Timestamp / bucket) * bucket
	var sum float64
	var count int
	for _, p := range points {
		bucketID := (p.Timestamp / bucket) * bucket
		if bucketID != currentBucket && count > 0 {
			out = append(out, realtimePoint{
				Timestamp: currentBucket + bucket/2,
				Value:     sum / float64(count),
			})
			currentBucket = bucketID
			sum = 0
			count = 0
		}
		sum += p.Value
		count++
	}
	if count > 0 {
		out = append(out, realtimePoint{
			Timestamp: currentBucket + bucket/2,
			Value:     sum / float64(count),
		})
	}
	return out
}

// lastNRealtimePoints keeps only the newest buckets so short charts honour fixed
// divisions without redrawing hundreds of samples. Copying avoids sharing slices.
func lastNRealtimePoints(points []realtimePoint, keep int) []realtimePoint {
	if keep <= 0 || len(points) == 0 {
		return nil
	}
	if len(points) <= keep {
		return points
	}
	out := make([]realtimePoint, keep)
	copy(out, points[len(points)-keep:])
	return out
}

// alignToCeil snaps timestamps up to the next step boundary so chart grids show
// whole buckets even when the latest measurement arrives mid-interval.
func alignToCeil(t time.Time, step time.Duration) time.Time {
	if step <= 0 {
		return t.UTC()
	}
	tt := t.UTC()
	truncated := tt.Truncate(step)
	if tt.Equal(truncated) {
		return tt
	}
	return truncated.Add(step)
}

// alignMonthCeil advances to the first day of the next month so the long-term
// chart can display complete calendar months without partial buckets.
func alignMonthCeil(t time.Time) time.Time {
	tt := t.UTC()
	base := time.Date(tt.Year(), tt.Month(), 1, 0, 0, 0, 0, time.UTC)
	return base.AddDate(0, 1, 0)
}

// aggregateMonthly groups samples by calendar month using the average value per
// month. This keeps the "months" chart faithful to calendar boundaries.
func aggregateMonthly(points []realtimePoint, start time.Time, months int) []realtimePoint {
	if months <= 0 || len(points) == 0 {
		return nil
	}
	startUTC := time.Date(start.UTC().Year(), start.UTC().Month(), 1, 0, 0, 0, 0, time.UTC)
	filtered := filterPointsSince(points, startUTC.Unix())
	if len(filtered) == 0 {
		return nil
	}
	out := make([]realtimePoint, 0, months)
	idx := 0
	for i := 0; i < months; i++ {
		monthStart := startUTC.AddDate(0, i, 0)
		monthEnd := monthStart.AddDate(0, 1, 0)
		startUnix := monthStart.Unix()
		endUnix := monthEnd.Unix()
		for idx < len(filtered) && filtered[idx].Timestamp < startUnix {
			idx++
		}
		if idx >= len(filtered) {
			break
		}
		sum := 0.0
		count := 0
		j := idx
		for j < len(filtered) {
			ts := filtered[j].Timestamp
			if ts >= endUnix {
				break
			}
			sum += filtered[j].Value
			count++
			j++
		}
		if count > 0 {
			mid := startUnix + (endUnix-startUnix)/2
			out = append(out, realtimePoint{Timestamp: mid, Value: sum / float64(count)})
			idx = j
		}
	}
	return out
}

// realtimeBucketSteps enumerates pleasant aggregation steps from minutes to
// months.  The list keeps resampling predictable and friendly on charts.
var realtimeBucketSteps = []int64{
	60,
	120,
	300,
	600,
	900,
	1800,
	3600,
	7200,
	14400,
	28800,
	43200,
	86400,
	172800,
	604800,
	1209600,
	2592000,
	7776000,
}

// pickNiceBucket chooses the smallest bucket from realtimeBucketSteps that is
// greater or equal to the requested minimum.  Falling back to doubling keeps
// the function total when the data spans many years.
func pickNiceBucket(minStep int64) int64 {
	if minStep <= 1 {
		return 1
	}
	for _, step := range realtimeBucketSteps {
		if step >= minStep {
			return step
		}
	}
	return realtimeBucketSteps[len(realtimeBucketSteps)-1]
}

// nextBucket returns the next larger bucket after the provided step.
func nextBucket(step int64) int64 {
	for _, candidate := range realtimeBucketSteps {
		if candidate > step {
			return candidate
		}
	}
	if step <= 0 {
		return 1
	}
	return step * 2
}

// prepareRealtimeSeries optionally resamples a slice so the frontend receives
// at most "limit" points.  When defaultBucket is positive we always aggregate
// using that duration; otherwise the function derives a pleasant step.
func prepareRealtimeSeries(points []realtimePoint, limit int, defaultBucket int64) ([]realtimePoint, int64) {
	if len(points) == 0 {
		return nil, 0
	}
	if defaultBucket > 0 {
		bucket := defaultBucket
		resampled := resampleRealtimePoints(points, bucket)
		for len(resampled) > limit {
			bucket = nextBucket(bucket)
			resampled = resampleRealtimePoints(points, bucket)
		}
		return resampled, bucket
	}
	if len(points) <= limit {
		return cloneRealtimePoints(points), 0
	}
	span := points[len(points)-1].Timestamp - points[0].Timestamp
	if span <= 0 {
		return cloneRealtimePoints(points), 0
	}
	approx := span / int64(limit)
	if approx <= 0 {
		approx = 1
	}
	bucket := pickNiceBucket(approx)
	resampled := resampleRealtimePoints(points, bucket)
	for len(resampled) > limit {
		bucket = nextBucket(bucket)
		resampled = resampleRealtimePoints(points, bucket)
	}
	return resampled, bucket
}

// summariseRealtimeHistory processes DB rows on a background goroutine and
// returns aggregated series for day, week, month, and all-time windows.
func summariseRealtimeHistory(rows []database.RealtimeMeasurement, now time.Time) historyAggregate {
	input := make(chan realtimeMeasurementPayload)
	go func() {
		defer close(input)
		for _, row := range rows {
			val, ok := safecastrealtime.FromRealtime(row.Value, row.Unit)
			if !ok {
				continue
			}
			payload := realtimeMeasurementPayload{
				timestamp: row.MeasuredAt,
				radiation: safecastrealtime.ToMicroRoentgen(val),
				extras:    decodeRealtimeExtras(row.Extra),
				name:      row.DeviceName,
				transport: row.Transport,
				tube:      row.Tube,
				country:   row.Country,
			}
			input <- payload
		}
	}()

	return collectRealtimeMeasurements(input, now, len(rows))
}

// collectRealtimeMeasurements consumes the measurement stream, keeps track of
// metadata, and prepares slices for each chart timeframe.
func collectRealtimeMeasurements(input <-chan realtimeMeasurementPayload, now time.Time, expected int) historyAggregate {
	agg := historyAggregate{
		Series: map[string][]realtimePoint{
			"day":   {},
			"week":  {},
			"month": {},
			"all":   {},
		},
		ExtraSeries: map[string]map[string][]realtimePoint{
			"day":   {},
			"week":  {},
			"month": {},
			"all":   {},
		},
		Ranges: make(map[string]rangeSummary, 4),
	}

	extrasAll := make(map[string][]realtimePoint)
	if expected <= 0 {
		expected = 1024
	}
	allPoints := make([]realtimePoint, 0, expected)
	var lastTs int64

	for payload := range input {
		point := realtimePoint{Timestamp: payload.timestamp, Value: payload.radiation}
		allPoints = append(allPoints, point)
		lastTs = payload.timestamp

		if agg.DeviceName == "" && payload.name != "" {
			agg.DeviceName = payload.name
		}
		if agg.Transport == "" && payload.transport != "" {
			agg.Transport = payload.transport
		}
		if agg.Country == "" && payload.country != "" {
			agg.Country = payload.country
		}
		if agg.Tube == "" {
			if label := safecastrealtime.DetectorLabel(payload.tube, payload.transport, payload.name); label != "" {
				agg.Tube = label
			}
		}

		if len(payload.extras) > 0 {
			agg.Extra = copyFloatMap(payload.extras)
			for key, value := range payload.extras {
				extrasAll[key] = append(extrasAll[key], realtimePoint{Timestamp: payload.timestamp, Value: value})
			}
		}
	}

	reference := now.UTC()
	if lastTs > 0 {
		lastSeen := time.Unix(lastTs, 0).UTC()
		if lastSeen.After(reference) {
			reference = lastSeen
		}
	}

	const (
		hourlySegments  = 24
		weeklySegments  = 24 * 7
		dailySegments   = 24
		monthlySegments = 24
	)
	const dayDuration = 24 * time.Hour

	dayEnd := alignToCeil(reference, time.Hour)
	dayStart := dayEnd.Add(-time.Duration(hourlySegments) * time.Hour)
	weekEnd := dayEnd
	weekStart := weekEnd.Add(-time.Duration(weeklySegments) * time.Hour)
	monthEnd := alignToCeil(reference, dayDuration)
	monthStart := monthEnd.Add(-time.Duration(dailySegments) * dayDuration)
	allEnd := alignMonthCeil(reference)
	allStart := allEnd.AddDate(0, -monthlySegments, 0)

	dayCutoff := dayStart.Unix()
	weekCutoff := weekStart.Unix()
	monthCutoff := monthStart.Unix()
	allCutoff := allStart.Unix()

	hourBucket := int64(time.Hour / time.Second)
	daySeries := lastNRealtimePoints(resampleRealtimePoints(filterPointsSince(allPoints, dayCutoff), hourBucket), hourlySegments)
	weekSeries := lastNRealtimePoints(resampleRealtimePoints(filterPointsSince(allPoints, weekCutoff), hourBucket), weeklySegments)

	dayBucketSeconds := int64(dayDuration / time.Second)
	monthSeries := lastNRealtimePoints(resampleRealtimePoints(filterPointsSince(allPoints, monthCutoff), dayBucketSeconds), dailySegments)

	allSeries := aggregateMonthly(allPoints, allStart, monthlySegments)
	avgBucket := (allEnd.Sub(allStart) / time.Duration(monthlySegments)) / time.Second
	allBucketSeconds := int64(avgBucket)
	if allBucketSeconds <= 0 {
		allBucketSeconds = int64(30 * dayDuration / time.Second)
	}

	agg.Series["day"] = daySeries
	agg.Series["week"] = weekSeries
	agg.Series["month"] = monthSeries
	agg.Series["all"] = allSeries
	agg.Ranges["day"] = rangeSummary{Start: dayCutoff, End: dayEnd.Unix(), BucketSeconds: hourBucket}
	agg.Ranges["week"] = rangeSummary{Start: weekCutoff, End: weekEnd.Unix(), BucketSeconds: hourBucket}
	agg.Ranges["month"] = rangeSummary{Start: monthCutoff, End: monthEnd.Unix(), BucketSeconds: dayBucketSeconds}
	agg.Ranges["all"] = rangeSummary{Start: allCutoff, End: allEnd.Unix(), BucketSeconds: allBucketSeconds}

	buildExtras := func(target string, cutoff int64, bucket int64) {
		if len(extrasAll) == 0 {
			return
		}
		series := make(map[string][]realtimePoint)
		for key, pts := range extrasAll {
			filtered := filterPointsSince(pts, cutoff)
			if len(filtered) == 0 {
				continue
			}
			if bucket > 0 {
				series[key] = resampleRealtimePoints(filtered, bucket)
			} else {
				series[key] = filtered
			}
		}
		if len(series) > 0 {
			agg.ExtraSeries[target] = series
		}
	}

	buildMonthlyExtras := func(target string, start time.Time, months int) {
		if len(extrasAll) == 0 {
			return
		}
		series := make(map[string][]realtimePoint)
		for key, pts := range extrasAll {
			aggregated := aggregateMonthly(pts, start, months)
			if len(aggregated) == 0 {
				continue
			}
			series[key] = aggregated
		}
		if len(series) > 0 {
			agg.ExtraSeries[target] = series
		}
	}

	buildExtras("day", dayCutoff, hourBucket)
	buildExtras("week", weekCutoff, hourBucket)
	buildExtras("month", monthCutoff, dayBucketSeconds)
	buildMonthlyExtras("all", allStart, monthlySegments)

	if agg.Series["day"] == nil {
		agg.Series["day"] = []realtimePoint{}
	}
	if agg.Series["week"] == nil {
		agg.Series["week"] = []realtimePoint{}
	}
	if agg.Series["month"] == nil {
		agg.Series["month"] = []realtimePoint{}
	}
	if agg.Series["all"] == nil {
		agg.Series["all"] = []realtimePoint{}
	}

	return agg
}

// realtimeHistoryHandler returns one year of realtime measurements for a device.
// The handler keeps the response lightweight so the frontend can draw Grafana-style
// charts without shipping a dedicated dashboard backend.
func realtimeHistoryHandler(w http.ResponseWriter, r *http.Request) {
	if !*safecastRealtimeEnabled {
		http.NotFound(w, r)
		return
	}

	device := strings.TrimSpace(r.URL.Query().Get("device"))
	if device == "" {
		http.Error(w, "missing device", http.StatusBadRequest)
		return
	}
	if strings.HasPrefix(device, "live:") {
		device = strings.TrimPrefix(device, "live:")
	}

	now := time.Now()
	rows, err := db.GetRealtimeHistory(device, 0, *dbType)
	if err != nil {
		http.Error(w, "history error", http.StatusInternalServerError)
		return
	}

	historyCh := make(chan historyAggregate, 1)
	go func() {
		historyCh <- summariseRealtimeHistory(rows, now)
	}()

	var agg historyAggregate
	select {
	case <-r.Context().Done():
		http.Error(w, "request cancelled", http.StatusRequestTimeout)
		return
	case agg = <-historyCh:
	}

	var observationDetails []environment.Details
	if r.URL.Query().Get("include") == "environment" {
		markers := make([]database.Marker, len(rows))
		for index, row := range rows {
			markers[index] = database.Marker{ID: row.ID, TrackID: "live:" + row.DeviceID, Speed: -1, RealtimeSource: true}
		}
		if err := hydrateMapEnvironment(r.Context(), markers); err != nil {
			http.Error(w, "environment lookup failed", http.StatusInternalServerError)
			return
		}
		// Detail order follows the original measurement history.
		for _, marker := range markers {
			observationDetails = append(observationDetails, *marker.Environmental)
		}
	}

	resp := struct {
		Environmental []environment.Details                 `json:"observations,omitempty"`
		DeviceID      string                                `json:"deviceID"`
		DeviceName    string                                `json:"deviceName,omitempty"`
		Transport     string                                `json:"transport,omitempty"`
		Tube          string                                `json:"tube,omitempty"`
		Country       string                                `json:"country,omitempty"`
		Series        map[string][]realtimePoint            `json:"series"`
		Extra         map[string]float64                    `json:"extra,omitempty"`
		ExtraSeries   map[string]map[string][]realtimePoint `json:"extraSeries,omitempty"`
		Ranges        map[string]rangeSummary               `json:"ranges,omitempty"`
	}{
		Environmental: observationDetails,
		DeviceID:      device,
		DeviceName:    agg.DeviceName,
		Transport:     agg.Transport,
		Tube:          agg.Tube,
		Country:       agg.Country,
		Series:        agg.Series,
		Extra:         agg.Extra,
		ExtraSeries:   agg.ExtraSeries,
		Ranges:        agg.Ranges,
	}

	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(resp)
}

// resolveDesktopDefaultDBPath returns a writable per-user DB path for desktop
// launches when operators did not pass -db-path explicitly.
func resolveDesktopDefaultDBPath(driverName string, port int, logf func(string, ...any)) string {
	var extension string
	switch driverName {
	case "sqlite", "chai":
		extension = driverName
	default:
		return ""
	}

	configDir, err := os.UserConfigDir()
	if err != nil {
		logf("desktop mode: user config dir unavailable, keeping implicit DB path: %v", err)
		return ""
	}

	appDir := filepath.Join(configDir, "chicha-isotope-map")
	if mkErr := os.MkdirAll(appDir, 0o750); mkErr != nil {
		logf("desktop mode: cannot prepare DB directory %s: %v", appDir, mkErr)
		return ""
	}

	defaultFile := fmt.Sprintf("database-%d.%s", port, extension)
	resolvedPath := filepath.Join(appDir, defaultFile)
	logf("desktop mode: resolved default DB path to %s", resolvedPath)
	return resolvedPath
}

func desktopSettingsFilePath() (string, error) {
	if *storagePath != "" {
		return filepath.Join(*storagePath, "desktop-settings.json"), nil
	}
	configDir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	appDir := filepath.Join(configDir, "chicha-isotope-map")
	if err := os.MkdirAll(appDir, 0o750); err != nil {
		return "", err
	}
	return filepath.Join(appDir, "desktop-settings.json"), nil
}

func loadDesktopAdminSettings() (desktopAdminSettings, error) {
	settingsPath, err := desktopSettingsFilePath()
	if err != nil {
		return desktopAdminSettings{}, err
	}
	// #nosec G304 -- settingsPath is a fixed filename beneath os.UserConfigDir.
	payload, err := os.ReadFile(settingsPath)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return desktopAdminSettings{}, nil
		}
		return desktopAdminSettings{}, err
	}
	var saved desktopAdminSettings
	if err := json.Unmarshal(payload, &saved); err != nil {
		return desktopAdminSettings{}, err
	}
	return saved, nil
}

func storeDesktopAdminSettings(saved desktopAdminSettings) error {
	settingsPath, err := desktopSettingsFilePath()
	if err != nil {
		return err
	}
	encoded, err := json.MarshalIndent(saved, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(settingsPath, append(encoded, '\n'), 0o600); err != nil {
		return err
	}
	return os.Chmod(settingsPath, 0o600)
}

func measureDatabaseFileSizeGB(path string) float64 {
	trimmedPath := strings.TrimSpace(path)
	if trimmedPath == "" {
		return 0
	}
	info, err := os.Stat(trimmedPath)
	if err != nil || info.IsDir() {
		return 0
	}
	const gib = 1024 * 1024 * 1024
	return float64(info.Size()) / float64(gib)
}

func desktopSettingsFileExists() bool {
	settingsPath, err := desktopSettingsFilePath()
	if err != nil {
		return false
	}
	_, err = os.Stat(settingsPath)
	return err == nil
}

// =====================
// MAIN
// =====================

// main parses flags, initialises the DB & routes, then either
// (a) serves plain HTTP on a custom port, or
// (b) if -domain is given, serves ACME-backed HTTPS on 443 plus
//     an ACME/redirect helper on 80.
//
// If any web-server returns an error it is only logged – the
// application continues running.  A final `select{}` keeps the
// main goroutine alive without resorting to mutexes.

// main: парсинг флагов, инициализация БД и запуск веб-серверов.
// Добавлен withServerHeader для всех запросов.
// =====================
// MAIN
// =====================
type trackSyncMode string

func (mode *trackSyncMode) String() string   { return string(*mode) }
func (mode *trackSyncMode) IsBoolFlag() bool { return true }
func (mode *trackSyncMode) Set(input string) error {
	if input == "true" {
		input = "continue"
	}
	if !tracksync.ValidMode(input) || input == "status" {
		return fmt.Errorf("use --sync, --sync=restart, --sync=link:TRACK:SOURCE:ID, --sync=confirm-flight:TRACK or --sync=merge-safecast:ID:TRACK:TRACK[:apply]")
	}
	*mode = trackSyncMode(input)
	return nil
}

var syncMode trackSyncMode

func applySyncServiceSettings() error {
	if isFlagExplicitlySet("db-path") || isFlagExplicitlySet("db-type") || isFlagExplicitlySet("db-conn") || isFlagExplicitlySet("path") {
		return nil
	}
	settings, directory, found, err := setupwizard.SyncSettings(*port, isFlagExplicitlySet("port"))
	if err != nil || !found {
		return err
	}
	if settings.Port != 0 {
		*port = settings.Port
	}
	*dbType, *dbPath, *dbConn = settings.DBType, settings.DBPath, settings.DBConn
	*storagePath = settings.DataPath
	if !isFlagExplicitlySet("dem-path") {
		*demPath = settings.DEMPath
		if *demPath == "" {
			*demPath = filepath.Join(directory, "dem")
		}
	}
	if !isFlagExplicitlySet("dem") && settings.DEM != "" {
		*demModel = settings.DEM
	}
	if *dbType == "" {
		*dbType = "sqlite"
	}
	*desktopMode = false
	return os.Chdir(directory)
}

func syncControl(config database.Config) (tracksync.Control, error) {
	if config.DBType == "sqlite" || config.DBType == "chai" {
		path := config.DBPath
		if path == "" {
			path = fmt.Sprintf("database-%d.%s", config.Port, config.DBType)
		}
		absolute, err := filepath.Abs(path)
		if err != nil {
			return tracksync.Control{}, err
		}
		if resolved, err := filepath.EvalSymlinks(absolute); err == nil {
			absolute = resolved
		}
		return tracksync.LocalControl(absolute, *storagePath)
	}
	return tracksync.LocalControl(config.DBType+":"+config.DBConn+":"+fmt.Sprint(config.Port), *storagePath)
}

func syncCommand(stop <-chan struct{}, mode string, run func(string, io.Writer) error) error {
	if mode == "continue" {
		var status strings.Builder
		if err := run("status", &status); err != nil {
			return err
		}
		if status.Len() > 0 {
			fmt.Print(status.String())
			if input, err := os.Stdin.Stat(); err == nil && input.Mode()&os.ModeCharDevice != 0 {
				fmt.Print("Продолжить [Enter] или начать заново [r]? ")
				choice := make(chan string, 1)
				go func() { line, _ := bufio.NewReader(os.Stdin).ReadString('\n'); choice <- strings.TrimSpace(line) }()
				select {
				case <-stop:
					return context.Canceled
				case answer := <-choice:
					if strings.EqualFold(answer, "r") {
						mode = "restart"
					}
				}
			}
		}
	}
	return run(mode, os.Stdout)
}

func syncSignals() (<-chan struct{}, func()) {
	stop, done := make(chan struct{}), make(chan struct{})
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, os.Interrupt, syscall.SIGTERM)
	go func() {
		select {
		case <-signals:
			close(stop)
		case <-done:
		}
	}()
	return stop, func() { signal.Stop(signals); close(done) }
}

func trackEnrichmentConfig(refresh <-chan enrichment.RefreshRequest, aircraft chan<- enrichment.AircraftRequest, httpClient *http.Client, geoid func(environment.Location) *float64) enrichment.Config {
	return enrichment.Config{Refresh: refresh, Aircraft: aircraft, Live: *safecastRealtimeEnabled,
		Radius: math.Max(20, math.Min(50, *environmentSnowRadius)), Geoid: geoid, Log: log.Printf,
		Providers: environment.Providers{Archive: *environmentWeatherArchive, Forecast: *environmentWeatherForecast, Elevation: *environmentElevation, APIKey: os.Getenv("CHICHA_WEATHER_API_KEY"), Client: httpClient}}
}

func startLocalDEM(stop <-chan struct{}, config *enrichment.Config, geoid func(environment.Location) *float64) (http.Handler, <-chan struct{}, <-chan struct{}) {
	model, err := dem.ParseModel(*demModel)
	if err != nil {
		log.Fatal(err)
	}
	demRoot := *demPath
	if demRoot == "" && *storagePath != "" {
		demRoot = filepath.Join(*storagePath, "dem")
	}
	var directory string
	if demRoot == "" && *desktopMode {
		directory, err = dem.Directory(true, model)
	} else if demRoot == "" {
		directory, err = dem.StableDirectory(model)
	} else {
		directory = filepath.Join(demRoot, string(model))
		directory, err = filepath.Abs(directory)
	}
	if err == nil {
		err = os.MkdirAll(directory, 0o700)
	}
	if err == nil {
		directory, err = filepath.EvalSymlinks(directory)
	}
	if err != nil {
		log.Fatalf("DEM directory %q: %v", directory, err)
	}
	log.Printf("DEM %s: %s", model, directory)
	priority, coverage, complete, downloadDone := dem.StartDownloader(stop, directory, model, log.Printf)
	requests, terrain, serviceDone := dem.StartMap(stop, directory, model, priority, coverage, complete, func(point dem.Point) (float64, bool) {
		if geoid != nil {
			if offset := geoid(environment.Location{Lat: point.Lat, Lon: point.Lon}); offset != nil {
				return *offset, true
			}
		}
		return 0, false
	}, environment.EGM96Revision(), log.Printf)
	config.DEM = requests
	config.DEMModel = model
	return terrain, serviceDone, downloadDone
}

func newSyncRunner(store *database.Database, refresh chan<- enrichment.RefreshRequest, safecastClient *safecastimport.Client, atomClient *atomfastimport.Client, radlab chan<- radLabRequest) tracksync.Runner {
	runner := tracksync.Runner{DB: store, Refresh: refresh, DEM: *demModel, Recover: func(stop <-chan struct{}, track string, out io.Writer) error {
		return syncUpstream(stop, store, track, safecastClient, atomClient, out)
	}, MergeSafecast: func(ctx context.Context, id, canonical, duplicate string, apply bool, out io.Writer) error {
		return mergeSafecastDuplicate(ctx, store, safecastClient, id, canonical, duplicate, apply, out)
	}, RepairOrbit: func(ctx context.Context, track string) (bool, error) {
		return repairStoredOrbit(ctx, store, track)
	}, Link: func(ctx context.Context, track, source, id string) error {
		return linkSyncSource(ctx, store, track, source, id, safecastClient, atomClient)
	}}
	if radlab != nil {
		runner.ArchiveProgress = func(boundary context.Context) (tracksync.ArchiveProgress, error) {
			return radLabSyncProgress(boundary, store)
		}
		runner.Archive = func(stop <-chan struct{}, mode, sessionID string, out io.Writer) error {
			reply := make(chan error, 1)
			select {
			case <-stop:
				return context.Canceled
			case radlab <- radLabRequest{mode: mode, sessionID: sessionID, stop: stop, out: out, reply: reply}:
			}
			return <-reply
		}
	}
	return runner
}

func runStandaloneSync(stop <-chan struct{}, store *database.Database, mode string) error {
	if strings.HasPrefix(mode, "merge-safecast:") {
		client := safecastimport.NewClient(safecastimport.Config{})
		runner := newSyncRunner(store, nil, client, nil, nil)
		return runner.Run(stop, mode, os.Stdout)
	}
	if _, orbital := tracksync.OrbitMode(mode); orbital {
		runner := newSyncRunner(store, nil, nil, nil, nil)
		return syncCommand(stop, mode, func(mode string, out io.Writer) error { return runner.Run(stop, mode, out) })
	}
	workersStop := make(chan struct{})
	safecastHTTP, safecastDone := importhttp.NewClient(workersStop, 2*time.Second)
	atomHTTP, atomDone := importhttp.NewClient(workersStop, 2*time.Second)
	radlabHTTP, radlabHTTPDone := importhttp.NewClient(workersStop, 2*time.Second)
	radlab, radlabDone := startRadLabImport(workersStop, store, radlabHTTP, false)
	weatherHTTP, weatherDone := importhttp.NewClient(workersStop, 2*time.Second)
	refresh := make(chan enrichment.RefreshRequest)
	aircraft := make(chan enrichment.AircraftRequest)
	aircraftDone := enrichment.StartAircraft(workersStop, store, aircraft, false, log.Printf, enrichment.AircraftConfig{Model: *demModel})
	geoid, err := environment.EGM96()
	if err != nil {
		log.Printf("environmental geoid: %v", err)
	}
	config := trackEnrichmentConfig(refresh, aircraft, weatherHTTP, geoid)
	config.ExplicitOnly = true
	_, demDone, downloadDone := startLocalDEM(workersStop, &config, geoid)
	done := enrichment.Start(workersStop, store, config)
	defer func() {
		close(workersStop)
		<-done
		<-aircraftDone
		<-safecastDone
		<-atomDone
		<-radlabDone
		<-radlabHTTPDone
		<-weatherDone
		<-demDone
		<-downloadDone
	}()
	safecastClient := safecastimport.NewClient(safecastimport.Config{HTTPClient: safecastHTTP})
	atomClient := atomfastimport.NewClient(atomfastimport.Config{HTTPClient: atomHTTP})
	runner := newSyncRunner(store, refresh, safecastClient, atomClient, radlab)
	return syncCommand(stop, mode, func(mode string, out io.Writer) error { return runner.Run(stop, mode, out) })
}

func resolveStorageFlags() error {
	for _, path := range []*string{storagePath, demPath} {
		if *path == "" {
			continue
		}
		absolute, err := filepath.Abs(*path)
		if err != nil {
			return err
		}
		*path = absolute
	}
	return nil
}

func main() {
	flag.Var(&syncMode, "sync", "Refresh track sources and environment data. Use --sync=orbits for orbital repairs or --sync=merge-safecast:ID:TRACK:TRACK[:apply] to preview or apply consolidation")
	flag.Parse()
	if *buildRevision {
		revision, _ := profiler.SourceRevision()
		fmt.Println(revision)
		return
	}
	if err := resolveStorageFlags(); err != nil {
		log.Fatal(err)
	}
	if _, err := dem.ParseModel(*demModel); err != nil {
		log.Fatal(err)
	}
	if syncMode != "" {
		if err := applySyncServiceSettings(); err != nil {
			log.Fatal(err)
		}
		runMap(nil, nil)
		return
	}
	install := *installService || *setupWizardEnabled
	if install && *uninstallService {
		log.Fatal("choose one of --install or --uninstall")
	}
	if *uninstallService {
		if err := setupwizard.Uninstall(*port); err != nil {
			log.Fatalf("uninstall service: %v", err)
		}
		fmt.Println("Service unregistered. Instance data and archives are available for reinstall.")
		return
	}
	if install {
		databaseType := ""
		if isFlagExplicitlySet("db-type") {
			databaseType = *dbType
		}
		defaults := setupwizard.Defaults{
			Port: *port, Domain: *domain, DBType: databaseType, DBPath: *dbPath, DBConn: *dbConn,
			SafecastLive: *safecastRealtimeEnabled, ArchivePath: *jsonArchivePathFlag,
			DEM: *demModel, DEMSet: isFlagExplicitlySet("dem"), DataPath: *storagePath, DEMPath: *demPath,
			ImportTGZURL: *importTGZURLFlag, SupportEmail: *supportEmail,
		}
		if err := setupwizard.Run(os.Stdin, os.Stdout, defaults); err != nil {
			log.Fatalf("install service: %v", err)
		}
		return
	}
	if *serviceImport {
		var arguments []string
		if err := json.NewDecoder(os.Stdin).Decode(&arguments); err != nil {
			log.Fatalf("initial import arguments: %v", err)
		}
		if err := flag.CommandLine.Parse(arguments); err != nil || *importTGZURLFlag == "" {
			log.Fatal("initial import requires an archive URL")
		}
		runMap(nil, nil)
		return
	}
	if *servicePort != 0 {
		err := setupwizard.RunService(*servicePort, func(stop <-chan struct{}, ready func()) {
			arguments, output, err := setupwizard.OpenRuntime(*servicePort)
			if err != nil {
				log.Fatalf("service settings: %v", err)
			}
			defer output.Close()
			log.SetOutput(output)
			if err := flag.CommandLine.Parse(arguments); err != nil {
				log.Fatalf("service flags: %v", err)
			}
			runMap(stop, ready)
		})
		if err != nil {
			log.Fatalf("run service: %v", err)
		}
		return
	}
	runMap(nil, nil)
}

func runMap(serviceStop <-chan struct{}, ready func()) {
	if _, err := dem.ParseModel(*demModel); err != nil {
		log.Fatal(err)
	}
	loadTranslations(content, "public_html/translations")
	// Resolve UI branding early so handlers can rely on the final logo settings.
	activeLogoConfig, customLogoAsset = resolveLogoConfig(*logoPath, *logoLink, log.Printf)

	archiveFrequency, freqErr := jsonarchive.ParseFrequency(*jsonArchiveFrequencyFlag)
	if freqErr != nil {
		log.Fatalf("json archive frequency: %v", freqErr)
	}
	archiveFileName := jsonarchive.FileName(*domain, archiveFrequency)

	if *version {
		fmt.Printf("chicha-isotope-map version %s\n", CompileVersion)
		return
	}
	if err := resolveStorageFlags(); err != nil {
		log.Fatal(err)
	}
	if *storagePath != "" {
		if err := os.MkdirAll(*storagePath, 0o700); err != nil {
			log.Fatalf("application data directory %q: %v", *storagePath, err)
		}
		log.Printf("Application data: %s", *storagePath)
	}
	if *desktopMode && strings.TrimSpace(*domain) != "" {
		log.Fatal("desktop mode requires local HTTP mode; remove -domain")
	}
	if *desktopMode {
		savedSettings, settingsErr := loadDesktopAdminSettings()
		if settingsErr != nil {
			log.Printf("desktop settings load failed: %v", settingsErr)
		} else {
			if !isFlagExplicitlySet("db-path") && strings.TrimSpace(*dbPath) == "" && strings.TrimSpace(savedSettings.DBPath) != "" {
				*dbPath = strings.TrimSpace(savedSettings.DBPath)
			}
			if !isFlagExplicitlySet("mapbox-token") && savedSettings.MapboxEnabled && strings.TrimSpace(*mapboxToken) == "" && strings.TrimSpace(savedSettings.MapboxToken) != "" {
				*mapboxToken = strings.TrimSpace(savedSettings.MapboxToken)
			}
			if !isFlagExplicitlySet("mapbox-token") && !savedSettings.MapboxEnabled {
				*mapboxToken = ""
			}
			if !isFlagExplicitlySet("import") && strings.TrimSpace(*importSourcesFlag) == "" {
				sources := make([]string, 0, 2)
				if savedSettings.EnableSafecastImport {
					sources = append(sources, "safecast")
				}
				if savedSettings.EnableAtomFastImport {
					sources = append(sources, "atomfast")
				}
				*importSourcesFlag = strings.Join(sources, ",")
			}
			if !isFlagExplicitlySet("safecast-realtime") {
				*safecastRealtimeEnabled = savedSettings.EnableRealtimeUpdates
			}
		}
	}
	if *desktopMode {
		// Desktop bundles should feel ready on first launch, so we default
		// importer and realtime toggles to enabled unless operators override
		// them via explicit CLI flags.
		if strings.TrimSpace(*importSourcesFlag) == "" && !desktopSettingsFileExists() {
			*importSourcesFlag = "all"
		}
		if !*safecastRealtimeEnabled && !desktopSettingsFileExists() && !isFlagExplicitlySet("safecast-realtime") {
			*safecastRealtimeEnabled = true
		}
	}

	// 2. Предупреждение о привилегиях (для :80 / :443)
	if *domain != "" && runtime.GOOS != "windows" && os.Geteuid() != 0 {
		log.Println("⚠  Binding to :80 / :443 requires super-user rights; run as root or Administrator.")
	}

	// 3. База данных
	driverName := strings.ToLower(strings.TrimSpace(*dbType))
	runtimeDBDriverName = driverName
	// Persist the normalized driver back into the flag so downstream helpers never
	// miss engine-specific branches because of incidental casing or whitespace.
	*dbType = driverName
	resolvedDBPath := strings.TrimSpace(*dbPath)
	if resolvedDBPath == "" && *storagePath != "" && (driverName == "sqlite" || driverName == "chai") {
		resolvedDBPath = filepath.Join(*storagePath, "database."+driverName)
	}
	if *desktopMode && resolvedDBPath == "" {
		// Finder-launched desktop apps often start outside writable project folders.
		// We place file-based databases in a per-user config directory to keep
		// startup deterministic regardless of the current working directory.
		if autoPath := resolveDesktopDefaultDBPath(driverName, *port, log.Printf); autoPath != "" {
			resolvedDBPath = autoPath
		}
	}
	*dbPath = resolvedDBPath
	dbCfg := database.Config{
		DBType: driverName,
		DBPath: resolvedDBPath,
		Port:   *port,
	}
	switch driverName {
	case "pgx":
		dbCfg.DBHost = "127.0.0.1"
		dbCfg.DBPort = 5432
		dbCfg.DBUser = "postgres"
		dbCfg.DBName = "IsotopePathways"
		dbCfg.PGSSLMode = "prefer"
		if err := applyDBConnection(driverName, *dbConn, &dbCfg); err != nil {
			log.Fatalf("DB config: %v", err)
		}
	case "clickhouse":
		dbCfg.DBHost = "127.0.0.1"
		dbCfg.DBPort = 9000
		dbCfg.DBName = "IsotopePathways"
		if err := applyDBConnection(driverName, *dbConn, &dbCfg); err != nil {
			log.Fatalf("DB config: %v", err)
		}
	default:
		if strings.TrimSpace(*dbConn) != "" {
			log.Fatalf("db-conn is only valid for pgx or clickhouse drivers (current: %s)", *dbType)
		}
	}
	control, controlErr := syncControl(dbCfg)
	if syncMode != "" && controlErr != nil {
		log.Fatal(controlErr)
	}
	var syncStop <-chan struct{}
	if syncMode != "" {
		stop, release := syncSignals()
		defer release()
		syncStop = stop
		if control.Active() {
			if isFlagExplicitlySet("dem") || isFlagExplicitlySet("dem-path") {
				log.Fatal("the running service selects the DEM; change its DEM settings and restart it before --sync")
			}
			if err := syncCommand(stop, string(syncMode), func(mode string, out io.Writer) error { return control.Call(stop, mode, out) }); err != nil {
				log.Fatal(err)
			}
			return
		}
		reservation, err := net.Listen("tcp", control.Address)
		if err != nil {
			log.Fatal(err)
		}
		defer reservation.Close()
		if driverName == "sqlite" || driverName == "chai" {
			path := dbCfg.DBPath
			if path == "" {
				path = fmt.Sprintf("database-%d.%s", dbCfg.Port, driverName)
			}
			if _, err := os.Stat(path); err != nil {
				log.Fatalf("sync database: %v", err)
			}
		}
	}
	var err error
	db, err = database.NewDatabase(dbCfg)
	if err != nil {
		log.Fatalf("DB init: %v", err)
	}
	if err = db.InitSchema(dbCfg, log.Printf); err != nil {
		log.Fatalf("DB schema: %v", err)
	}
	if syncMode != "" {
		// Standalone sync must migrate the existing database before scanning it.
		// The running-server path already uses the normal background index worker.
		indexBoundary, cancelIndexes := context.WithCancel(context.Background())
		defer cancelIndexes()
		go cancelOnSessionClose(syncStop, indexBoundary.Done(), cancelIndexes)
		if indexDone := db.EnsureIndexesAsync(indexBoundary, dbCfg, log.Printf); indexDone != nil {
			select {
			case <-syncStop:
				return
			case <-indexDone:
			}
		}
		if err := runStandaloneSync(syncStop, db, string(syncMode)); err != nil {
			log.Fatal(err)
		}
		return
	}
	if *environmentRecovery != "" {
		if err := recoverMetadataManifest(nil, db, *environmentRecovery); err != nil {
			log.Fatalf("metadata recovery: %v", err)
		}
		return
	}

	if *serviceImport {
		if err := importArchiveFromURL(context.Background(), *importTGZURLFlag, GenerateSerialNumber(), db, driverName, log.Printf); err != nil {
			log.Fatalf("initial archive import: %v", err)
		}
		return
	}

	analyticsCtx, analyticsCancel := context.WithCancel(context.Background())
	defer analyticsCancel()
	analyticsService = analytics.NewService(db, *dbType, log.Printf)
	analyticsService.Start(analyticsCtx)

	importers := parseImportSelection(*importSourcesFlag)
	importStop := make(chan struct{})
	safecastHTTP, safecastHTTPDone := importhttp.NewClient(importStop, 2*time.Second)
	safecastClient := safecastimport.NewClient(safecastimport.Config{HTTPClient: safecastHTTP})
	var importWorkers []<-chan struct{}
	importWorkers = append(importWorkers, safecastHTTPDone, startSafecastDeviceRecovery(importStop, db, safecastClient))
	atomFastHTTP, atomFastHTTPDone := importhttp.NewClient(importStop, 2*time.Second)
	atomFastClient := atomfastimport.NewClient(atomfastimport.Config{PageLimit: 100, HTTPClient: atomFastHTTP})
	importWorkers = append(importWorkers, atomFastHTTPDone)
	if importers.AtomFast {
		importWorkers = append(importWorkers, startArchiveFeed(importStop, atomFastFeed(db, atomFastClient)))
	}
	if importers.Safecast {
		importWorkers = append(importWorkers, startArchiveFeed(importStop, safecastFeed(db, safecastClient)))
	}
	radlabHTTP, radlabHTTPDone := importhttp.NewClient(importStop, 2*time.Second)
	radlab, radlabDone := startRadLabImport(importStop, db, radlabHTTP, importers.ISS)
	importWorkers = append(importWorkers, radlabHTTPDone, radlabDone)
	defer func() {
		close(importStop)
		for _, worker := range importWorkers {
			<-worker
		}
	}()

	remoteURL := strings.TrimSpace(*importTGZURLFlag)
	localArchive := strings.TrimSpace(*importTGZFileFlag)
	if remoteURL != "" && localArchive != "" {
		log.Fatalf("choose only one import flag: -import-tgz-url or -import-tgz-file")
	}

	var importDone <-chan struct{}

	if localArchive != "" {
		fallback := GenerateSerialNumber()
		importDone = startBackgroundArchiveImport(context.Background(), fmt.Sprintf("local file %s", localArchive), func(ctx context.Context) error {
			return importArchiveFromFile(ctx, localArchive, fallback, db, driverName, log.Printf)
		}, log.Printf)
	}

	if remoteURL != "" {
		fallback := GenerateSerialNumber()
		importDone = startBackgroundArchiveImport(context.Background(), fmt.Sprintf("remote url %s", remoteURL), func(ctx context.Context) error {
			return importArchiveFromURL(ctx, remoteURL, fallback, db, driverName, log.Printf)
		}, log.Printf)
	}

	if *safecastRealtimeEnabled {
		// Launch realtime Safecast polling under the dedicated flag so the
		// feature stays opt-in.
		database.SetRealtimeConverter(safecastrealtime.FromRealtime)
		ctxRT, cancelRT := context.WithCancel(context.Background())
		defer cancelRT()
		safecastrealtime.Start(ctxRT, db, *dbType, log.Printf)
	}

	// Build a JSON archive tgz with all known exported tracks only when
	// operators explicitly opt in via -json-archive-path. The cadence flag
	// keeps IO predictable while letting deployments choose how fresh the
	// bundle should be.
	var (
		archiveGen     *jsonarchive.Generator
		archiveCancel  context.CancelFunc
		archivePath    string
		archiveEnabled = strings.TrimSpace(*jsonArchivePathFlag) != ""
	)
	if archiveEnabled {
		ctxArchive, cancelArchive := context.WithCancel(context.Background())
		archiveCancel = cancelArchive
		archivePath = resolveArchivePath(*jsonArchivePathFlag, archiveFileName, log.Printf)
		if abs, err := filepath.Abs(archivePath); err == nil {
			archivePath = abs
		}
		log.Printf("json archive destination resolved: %s", archivePath)
		archiveGen = jsonarchive.Start(ctxArchive, db, *dbType, archivePath, archiveFileName, archiveFrequency.Interval(), log.Printf)
	} else {
		log.Printf("json archive disabled: set -json-archive-path to enable tarball generation")
	}
	if archiveCancel != nil {
		defer archiveCancel()
	}

	apiDocsArchiveEnabled = archiveEnabled
	route := archiveFrequency.RoutePath()
	if strings.TrimSpace(route) == "" {
		route = "/api/json/weekly.tgz"
	}
	apiDocsArchiveRoute = route
	apiDocsArchiveFrequency = archiveFrequency.HumanInterval()

	// 4. Маршруты и статика
	http.Handle("/static/", embeddedWebAssets)
	if customLogoAsset != nil {
		// Only register the custom logo handler when an override was loaded.
		http.HandleFunc("/custom-logo", customLogoHandler)
	}
	http.HandleFunc("/", mapHandler)
	// Serve license documents straight from the embedded filesystem so UI
	// modals can reuse the same source without relying on external storage.
	http.HandleFunc("/licenses/", licenseHandler)
	http.HandleFunc("/upload", uploadHandler)
	http.HandleFunc("/desktop/upload-native", desktopNativeUploadHandler)
	http.HandleFunc("/api/spectrum/manual-point", manualSpectrumPointHandler)
	http.HandleFunc("/api/spectrum/attach-track", attachSpectrumToTrackHandler)
	http.HandleFunc("/api/spectrum/attach-area", attachSpectrumToAreaHandler)
	http.HandleFunc("/desktop/download-track/", desktopTrackDownloadHandler)
	http.HandleFunc("/desktop/admin/bootstrap-import", desktopAdminBootstrapImportHandler)
	http.HandleFunc("/desktop/admin/settings", desktopAdminSettingsHandler)
	http.HandleFunc("/desktop/admin/status", desktopAdminStatusHandler)
	http.HandleFunc("/desktop/open-external", desktopOpenExternalHandler)
	geoid, geoidErr := environment.EGM96()
	if geoidErr != nil {
		log.Printf("environmental geoid: %v", geoidErr)
	}
	var diagnostics *profiler.Service
	var countAircraft func(string, uint64)
	if *profilerEnabled {
		var err error
		diagnostics, err = profiler.NewInDirectory(resolveDisplayVersion(), *dbType, db.DB, *storagePath, *demModel)
		if err != nil {
			log.Fatalf("profiler: %v", err)
		}
		defer diagnostics.Close()
		countAircraft = diagnostics.Counter
	}
	environmentStop := make(chan struct{})
	aircraft := make(chan enrichment.AircraftRequest)
	aircraftDone := enrichment.StartAircraft(environmentStop, db, aircraft, true, log.Printf, enrichment.AircraftConfig{Model: *demModel, Count: countAircraft})
	weatherHTTP, weatherDone := importhttp.NewClient(environmentStop, 2*time.Second)
	refresh := make(chan enrichment.RefreshRequest)
	config := trackEnrichmentConfig(refresh, aircraft, weatherHTTP, geoid)
	config.ExplicitOnly = !*environmentEnabled
	config.Recover = func(track string) error { return recoverUpstream(db, track, safecastClient, atomFastClient) }
	terrain, demDone, downloadDone := startLocalDEM(environmentStop, &config, geoid)
	http.Handle(dem.HeightmapPrefix, terrain)
	environmentDone := enrichment.Start(environmentStop, db, config)
	var syncDone <-chan struct{}
	if controlErr == nil {
		syncDone, controlErr = control.Serve(environmentStop, newSyncRunner(db, refresh, safecastClient, atomFastClient, radlab))
	}
	if controlErr != nil {
		log.Printf("local sync control: %v", controlErr)
	}
	defer func() {
		close(environmentStop)
		if syncDone != nil {
			<-syncDone
		}
		<-aircraftDone
		<-environmentDone
		<-weatherDone
		<-demDone
		<-downloadDone
	}()

	http.Handle("/ws/environment", websocketEnvironmentHandler(db, geoid))
	markerCompressors := webdelivery.NewCompressorPool(16)
	http.Handle("/stream_filtered_markers", filteredMarkersSSE(db, geoid, markerCompressors))
	packageRoot := *storagePath
	if packageRoot == "" && *desktopMode {
		if configDirectory, err := os.UserConfigDir(); err == nil {
			packageRoot = filepath.Join(configDirectory, "chicha-isotope-map")
		}
	}
	if *markerCacheMiB < 0 || *markerCacheMiB > 2048 {
		log.Fatal("marker-cache-mib must be between 0 and 2048")
	}
	markerPackages := webdelivery.NewPreparedMarkerCache(filepath.Join(packageRoot, "cache", "marker-regions-v1"), int64(*markerCacheMiB)<<20, environmentStop)
	http.Handle("/api/marker-regions/stream", markerRegionsHandler(db, geoid, markerCompressors, markerPackages, database.NewMarkerCardCache(environmentStop)))
	http.Handle("/api/marker-revision", markerRevisionHandler(db))
	http.HandleFunc("/get_markers", getMarkersHandler)
	http.HandleFunc("/stream_playback", streamPlaybackHandler)
	http.HandleFunc("/stream_markers", func(writer http.ResponseWriter, request *http.Request) {
		streamMarkersHandler(writer, request, geoid, markerCompressors)
	})
	http.HandleFunc("/realtime_history", realtimeHistoryHandler)
	http.HandleFunc("/trackid/", trackHandler)
	http.HandleFunc("/qrpng", qrPngHandler)
	http.HandleFunc("/api/geoip", geoIPHandler)
	http.HandleFunc("/s/", shortRedirectHandler)
	http.HandleFunc("/api/docs", apiDocsHandler)
	radlabimport.RegisterWeb(http.DefaultServeMux, db, content, embeddedWebAssets.Base(), getPreferredLanguage)

	// API endpoints ship JSON/archives. Keeping registration close to other
	// routes avoids surprises for operators scanning main() for handlers.
	limiter := api.NewRateLimiter(time.Minute)
	apiHandler := api.NewHandler(db, *dbType, archiveGen, limiter, log.Printf, archiveFrequency)
	apiHandler.Register(http.DefaultServeMux)

	var rootHandler http.Handler = http.DefaultServeMux
	if shield := importShield(importDone, driverName, log.Printf); shield != nil {
		// Keep HTTP responsive while a single-user DB import runs by declining
		// DB-backed endpoints. The middleware only activates for file engines
		// so multi-user databases remain fully live during imports.
		rootHandler = shield(rootHandler)
	}
	if analyticsService != nil {
		rootHandler = analyticsService.Middleware(rootHandler)
	}
	if diagnostics != nil {
		http.Handle("/profiler/", diagnostics)
		rootHandler = diagnostics.Observe(rootHandler)
	} else {
		http.HandleFunc("/profiler/", http.NotFound)
	}
	rootHandler = withServerHeader(rootHandler)

	// Bind before reporting readiness so a port conflict fails startup.
	address := fmt.Sprintf(":%d", *port)
	if *domain != "" {
		address = ":80"
	}
	listener, err := net.Listen("tcp", address)
	if err != nil {
		log.Fatalf("listen on %s: %v", address, err)
	}
	defer listener.Close()
	var tlsListener net.Listener
	if *domain != "" {
		// #nosec G102 -- domain mode serves public HTTPS on port 443.
		tlsListener, err = net.Listen("tcp", ":443")
		if err != nil {
			log.Fatalf("listen on :443: %v", errors.Join(err, listener.Close()))
		}
		defer tlsListener.Close()
		go serveWithDomain(*domain, rootHandler, listener, tlsListener)
	} else {
		server := &http.Server{
			Addr: address, Handler: rootHandler,
			ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute,
		}
		go func() {
			log.Printf("HTTP server ➜ http://localhost:%d", *port)
			handleServerError(server.Serve(listener), log.Printf)
		}()
	}
	if ready != nil {
		ready()
	}
	// Start database maintenance before entering the desktop event loop.
	ctxIdx, cancelIdx := context.WithCancel(context.Background())
	defer cancelIdx()
	indexDone := db.EnsureIndexesAsync(ctxIdx, dbCfg, log.Printf)
	markerZoomRebuildDone := make(chan struct{})
	go func() {
		defer close(markerZoomRebuildDone)
		if indexDone != nil {
			<-indexDone
		}
		if dbCfg.DBType == "pgx" && !*rebuildPostgresMarkerZoom {
			return
		}
		rebuildDone := startMarkerZoomRebuildAsync(ctxIdx, db, dbCfg.DBType, log.Printf)
		<-rebuildDone
	}()

	desktopFallbackActive := false
	if *desktopMode {
		address := fmt.Sprintf("127.0.0.1:%d", *port)
		if err := desktop.RunWebviewWindow(address, resolveDisplayVersion()); err != nil {
			if errors.Is(err, desktop.ErrExternalBrowserLaunched) {
				log.Printf("desktop mode: launched system browser fallback; keeping server running")
				desktopFallbackActive = true
			} else {
				log.Fatalf("desktop mode: %v", err)
			}
		}
		if !desktopFallbackActive {
			log.Printf("desktop mode: window closed, exiting")
			return
		}
	}

	// The native service manager and an interactive process use the same shutdown path.
	stopSignals := make(chan os.Signal, 1)
	signal.Notify(stopSignals, os.Interrupt, syscall.SIGTERM)
	defer signal.Stop(stopSignals)
	select {
	case sig := <-stopSignals:
		log.Printf("shutdown signal received: %v", sig)
	case <-serviceStop:
		log.Print("service stop requested")
	}
	closeErr := listener.Close()
	if tlsListener != nil {
		closeErr = errors.Join(closeErr, tlsListener.Close())
	}
	if closeErr != nil {
		log.Printf("close service listeners: %v", closeErr)
	}
	if analyticsCancel != nil {
		analyticsCancel()
	}
	cancelIdx()
	if indexDone != nil {
		<-indexDone
	}
	if markerZoomRebuildDone != nil {
		<-markerZoomRebuildDone
	}
	log.Print("shutdown complete")
}
