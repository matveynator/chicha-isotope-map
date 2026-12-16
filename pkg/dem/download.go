package dem

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const srtmURL = "https://srtm.kurviger.de/SRTM3/"
const copernicusURL = "https://copernicus-dem-30m.s3.amazonaws.com"
const srtm30URL = "https://opentopography.s3.sdsc.edu/raster"
const asterIndex = "https://www.opentopodata.org/datasets/aster30m_urls.txt"

// Directory follows the application's working directory for services and
// the existing per-user application directory for desktop installations.
func Directory(desktop bool, model Model) (string, error) {
	root := "."
	if desktop {
		config, err := os.UserConfigDir()
		if err != nil {
			return "", err
		}
		root = filepath.Join(config, "chicha-isotope-map")
	}
	if _, err := ParseModel(string(model)); err != nil {
		return "", err
	}
	return filepath.Abs(filepath.Join(root, "dem", string(model)))
}

// StableDirectory keeps standalone launches on one path. Adopt an existing
// working-directory catalogue in place when initializing a user's default.
func StableDirectory(model Model) (string, error) {
	directory, err := Directory(true, model)
	if err != nil {
		return "", err
	}
	if _, err := os.Lstat(directory); !os.IsNotExist(err) {
		return directory, nil
	}
	legacy, err := Directory(false, model)
	if err != nil || legacy == directory {
		return directory, nil
	}
	if entries, err := os.ReadDir(legacy); err != nil || len(entries) == 0 {
		return directory, nil
	}
	if err := os.MkdirAll(filepath.Dir(directory), 0o700); err != nil {
		return "", err
	}
	if err := os.Symlink(legacy, directory); err != nil && !os.IsExist(err) {
		return legacy, nil
	}
	return directory, nil
}

type tileDownload struct {
	name string
	url  string
}

// StartDownloader owns the download catalogue and publishes completed files.
// Completion is persistent, while interrupted downloads resume from the files
// already present on disk. A separate channel closes only after the catalogue
// has been completely downloaded.
func StartDownloader(stop <-chan struct{}, directory string, model Model, logf func(string, ...any)) (chan<- string, <-chan map[string]struct{}, <-chan struct{}, <-chan struct{}) {
	priority := make(chan string, 64)
	coverage := make(chan map[string]struct{}, 1)
	complete := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		defer close(coverage)
		// Context is confined to the HTTP adapter so shutdown interrupts I/O.
		boundary, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			select {
			case <-stop:
				cancel()
			case <-boundary.Done():
			}
		}()
		client := &http.Client{Timeout: 2 * time.Minute, CheckRedirect: func(request *http.Request, previous []*http.Request) error {
			if len(previous) >= 10 {
				return fmt.Errorf("too many DEM redirects")
			}
			if request.URL.Scheme != "https" {
				return fmt.Errorf("insecure DEM redirect")
			}
			if request.URL.Host != "e4ftl01.cr.usgs.gov" && request.URL.Host != "data.lpdaac.earthdatacloud.nasa.gov" {
				request.Header.Del("Authorization")
			}
			return nil
		}}
		published := false
		publishCoverage := func(names map[string]struct{}) {
			if !published {
				coverage <- names
				published = true
			}
		}
		for {
			if cancelled(stop, nil) {
				return
			}
			err := downloadCatalogue(boundary, stop, priority, client, directory, model, logf, publishCoverage)
			if err == nil {
				close(complete)
				return
			}
			if logf != nil && !cancelled(stop, nil) {
				logf("DEM download: %v; retrying", err)
			}
			select {
			case <-stop:
				return
			case <-time.After(time.Minute):
			}
		}
	}()
	return priority, coverage, complete, done
}

func downloadCatalogue(boundary context.Context, stop <-chan struct{}, priority <-chan string, client *http.Client, directory string, model Model, logf func(string, ...any), publishCoverage func(map[string]struct{})) error {
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return err
	}
	if model == Copernicus30 {
		if err := downloadGeoid(boundary, client, directory); err != nil {
			return err
		}
	}
	completion := filepath.Join(directory, ".complete-v1")
	if _, err := os.Stat(completion); err == nil {
		if logf != nil {
			logf("DEM %s: catalogue already downloaded in %s", model, directory)
		}
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	if model == ASTER30 && os.Getenv("EARTHDATA_TOKEN") == "" {
		return fmt.Errorf("ASTER requires EARTHDATA_TOKEN from NASA Earthdata")
	}
	if logf != nil {
		logf("DEM %s: fetching tile catalogue; cached tiles remain available", model)
	}
	catalogue, err := tileCatalogue(boundary, client, model)
	if err != nil {
		return err
	}
	if len(catalogue) == 0 {
		return fmt.Errorf("empty DEM catalogue")
	}

	byName := make(map[string]tileDownload, len(catalogue))
	names := make(map[string]struct{}, len(catalogue))
	for _, tile := range catalogue {
		byName[tile.name] = tile
		names[tile.name] = struct{}{}
	}
	publishCoverage(names)
	if logf != nil {
		logf("DEM %s: catalogue ready, %d tiles; resuming download", model, len(catalogue))
	}
	failed := false
	nextProgress := time.Now().Add(30 * time.Second)
	for index, tile := range catalogue {
		if cancelled(stop, nil) {
			return context.Canceled
		}
		// Prefer a tile requested by a track before resuming the full download.
		select {
		case name := <-priority:
			if urgent, exists := byName[name]; exists {
				if _, err := os.Stat(filepath.Join(directory, tileFilename(name, model))); errors.Is(err, os.ErrNotExist) && logf != nil {
					logf("DEM %s: downloading priority tile %s", model, name)
				}
				if err := downloadTile(boundary, client, directory, urgent, model); err != nil {
					failed = true
					if logf != nil {
						logf("DEM %s: %v", urgent.name, err)
					}
				} else if logf != nil {
					logf("DEM %s: priority tile %s ready", model, name)
				}
			}
		default:
		}
		if err := downloadTile(boundary, client, directory, tile, model); err != nil {
			failed = true
			if logf != nil {
				logf("DEM %s: %v", tile.name, err)
			}
		}
		if logf != nil && time.Now().After(nextProgress) {
			logf("DEM %s: checked %d/%d tiles", model, index+1, len(catalogue))
			nextProgress = time.Now().Add(30 * time.Second)
		}
	}
	if failed {
		return fmt.Errorf("some DEM tiles could not be downloaded")
	}
	if err := os.WriteFile(completion, []byte("complete\n"), 0o600); err != nil {
		return err
	}
	if logf != nil {
		logf("DEM ready: %d tiles in %s", len(catalogue), directory)
	}
	return nil
}

func tileCatalogue(boundary context.Context, client *http.Client, model Model) ([]tileDownload, error) {
	var catalogue []tileDownload
	seen := make(map[string]bool)
	if model == SRTM90 {
		// Only names from the public region indices are accepted as filenames.
		names := regexp.MustCompile(`[NS][0-9]{2}[EW][0-9]{3}\.hgt\.zip`)
		for _, region := range []string{"Eurasia", "Africa", "Australia", "Islands", "North_America", "South_America"} {
			endpoint := srtmURL + region + "/"
			response, err := get(boundary, client, endpoint)
			if err != nil {
				return nil, err
			}
			contents, err := readResponse(response, 16<<20)
			if err != nil {
				return nil, err
			}
			matches := names.FindAllString(string(contents), -1)
			if len(matches) == 0 {
				return nil, fmt.Errorf("empty SRTM region %s", region)
			}
			for _, filename := range matches {
				name := strings.TrimSuffix(filename, ".hgt.zip")
				if seen[name] {
					continue
				}
				seen[name] = true
				catalogue = append(catalogue, tileDownload{name, endpoint + filename})
			}
		}
		return catalogue, nil
	}

	if model == ASTER30 {
		response, err := get(boundary, client, asterIndex)
		if err != nil {
			return nil, err
		}
		contents, err := readResponse(response, 16<<20)
		if err != nil {
			return nil, err
		}
		names := regexp.MustCompile(`^ASTGTMV003_([NS][0-9]{2}[EW][0-9]{3})\.zip$`)
		for _, line := range strings.Fields(string(contents)) {
			endpoint, err := url.Parse(line)
			if err != nil || endpoint.Scheme != "https" || endpoint.Host != "e4ftl01.cr.usgs.gov" {
				continue
			}
			match := names.FindStringSubmatch(filepath.Base(endpoint.Path))
			if len(match) != 2 || seen[match[1]] {
				continue
			}
			seen[match[1]] = true
			catalogue = append(catalogue, tileDownload{match[1], "https://data.lpdaac.earthdatacloud.nasa.gov/lp-prod-protected/ASTGTM.003/ASTGTMV003_" + match[1] + "_dem.tif"})
		}
		return catalogue, nil
	}

	endpoint, prefix := srtm30URL, "SRTM_GL1/SRTM_GL1_srtm/"
	names := regexp.MustCompile(`(?i)^([NS][0-9]{2}[EW][0-9]{3})\.tif$`)
	if model == Copernicus30 {
		endpoint, prefix = copernicusURL, "Copernicus_DSM_COG_10_"
		names = regexp.MustCompile(`^Copernicus_DSM_COG_10_([NS][0-9]{2})_00_([EW][0-9]{3})_00_DEM\.tif$`)
	}
	token := ""
	for {
		query := url.Values{"list-type": {"2"}, "prefix": {prefix}}
		if token != "" {
			query.Set("continuation-token", token)
		}
		response, err := get(boundary, client, endpoint+"?"+query.Encode())
		if err != nil {
			return nil, err
		}
		var listing struct {
			Contents []struct {
				Key string `xml:"Key"`
			} `xml:"Contents"`
			More bool   `xml:"IsTruncated"`
			Next string `xml:"NextContinuationToken"`
		}
		err = xml.NewDecoder(io.LimitReader(response.Body, 16<<20)).Decode(&listing)
		if err = errors.Join(err, response.Body.Close()); err != nil {
			return nil, err
		}
		for _, object := range listing.Contents {
			match := names.FindStringSubmatch(filepath.Base(object.Key))
			if len(match) < 2 {
				continue
			}
			name := strings.ToUpper(strings.Join(match[1:], ""))
			if seen[name] {
				continue
			}
			seen[name] = true
			catalogue = append(catalogue, tileDownload{name, endpoint + "/" + object.Key})
		}
		if !listing.More {
			return catalogue, nil
		}
		if listing.Next == "" || listing.Next == token {
			return nil, fmt.Errorf("invalid DEM catalogue pagination")
		}
		token = listing.Next
	}
}

func readResponse(response *http.Response, limit int64) ([]byte, error) {
	contents, err := io.ReadAll(io.LimitReader(response.Body, limit+1))
	err = errors.Join(err, response.Body.Close())
	if err == nil && int64(len(contents)) > limit {
		err = fmt.Errorf("oversized DEM response")
	}
	return contents, err
}

func get(boundary context.Context, client *http.Client, endpoint string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(boundary, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", "chicha-isotope-map DEM")
	if request.URL.Host == "e4ftl01.cr.usgs.gov" || request.URL.Host == "data.lpdaac.earthdatacloud.nasa.gov" {
		if token := os.Getenv("EARTHDATA_TOKEN"); token != "" {
			request.Header.Set("Authorization", "Bearer "+token)
		}
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		return nil, errors.Join(fmt.Errorf("HTTP %d: %s", response.StatusCode, endpoint), response.Body.Close())
	}
	return response, nil
}

func downloadTile(boundary context.Context, client *http.Client, directory string, tile tileDownload, model Model) error {
	destination := filepath.Join(directory, tileFilename(tile.name, model))
	if info, err := os.Stat(destination); err == nil {
		if !info.Mode().IsRegular() {
			return fmt.Errorf("DEM tile path is not a file: %s", destination)
		}
		if info.Size() > 0 {
			return nil
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	// Rate-limit fresh downloads, including priority work.
	select {
	case <-boundary.Done():
		return boundary.Err()
	case <-time.After(500 * time.Millisecond):
	}
	response, err := get(boundary, client, tile.url)
	if err != nil {
		return err
	}
	file, err := os.CreateTemp(directory, ".download-*")
	if err != nil {
		return errors.Join(err, response.Body.Close())
	}
	temporary := file.Name()
	defer func() { _ = os.Remove(temporary) }()
	const maxCompressed = 128 << 20
	size, err := io.Copy(file, io.LimitReader(response.Body, maxCompressed+1))
	if err := errors.Join(err, file.Close(), response.Body.Close()); err != nil {
		return err
	}
	if size > maxCompressed {
		return fmt.Errorf("oversized DEM archive")
	}
	samples, err := readTile(temporary, tile.name, model)
	if err != nil {
		return err
	}
	if model == SRTM90 {
		_ = writeCacheFile(rawSRTM90Path(destination), samples.samples)
	}
	return os.Rename(temporary, destination)
}
