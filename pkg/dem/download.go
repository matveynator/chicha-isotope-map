package dem

import (
	"context"
	"encoding/xml"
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
const mapzenURL = "https://s3.amazonaws.com/elevation-tiles-prod"

// Directory follows the application's working directory for services and
// the existing per-user application directory for desktop installations.
func Directory(desktop, high bool) (string, error) {
	root := "."
	if desktop {
		config, err := os.UserConfigDir()
		if err != nil { return "", err }
		root = filepath.Join(config, "chicha-isotope-map")
	}
	model := "srtm90"
	if high { model = "mapzen30" }
	return filepath.Abs(filepath.Join(root, "dem", model))
}

type tileDownload struct {
	name string
	url string
}

// StartDownloader owns the download catalogue and publishes completed files.
// Completion is persistent, while interrupted downloads resume from the files
// already present on disk. A separate channel closes only after the catalogue
// has been completely downloaded.
func StartDownloader(stop <-chan struct{}, directory string, high bool, logf func(string, ...any)) (chan<- string, <-chan struct{}, <-chan struct{}) {
	priority := make(chan string, 64)
	complete := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		// Context is confined to the HTTP adapter so shutdown interrupts I/O.
		boundary, cancel := context.WithCancel(context.Background())
		defer cancel()
		go func() {
			select {
			case <-stop: cancel()
			case <-boundary.Done():
			}
		}()
		client := &http.Client{Timeout: 2*time.Minute}
		for {
			if cancelled(stop, nil) { return }
			err := downloadCatalogue(boundary, stop, priority, client, directory, high, logf)
			if err == nil {
				close(complete)
				return
			}
			if logf != nil && !cancelled(stop, nil) { logf("DEM download: %v; retrying", err) }
			select {
			case <-stop: return
			case <-time.After(time.Minute):
			}
		}
	}()
	return priority, complete, done
}

func downloadCatalogue(boundary context.Context, stop <-chan struct{}, priority <-chan string, client *http.Client, directory string, high bool, logf func(string, ...any)) error {
	if err := os.MkdirAll(directory, 0o750); err != nil { return err }
	completion := filepath.Join(directory, ".complete-v1")
	if _, err := os.Stat(completion); err == nil { return nil } else if !os.IsNotExist(err) { return err }
	catalogue, err := tileCatalogue(boundary, client, high)
	if err != nil { return err }
	if len(catalogue) == 0 { return fmt.Errorf("empty DEM catalogue") }

	byName := make(map[string]tileDownload, len(catalogue))
	for _, tile := range catalogue { byName[tile.name] = tile }
	failed := false
	for index, tile := range catalogue {
		if cancelled(stop, nil) { return context.Canceled }
		// Prefer a tile requested by a track before resuming the full download.
		select {
		case name := <-priority:
			if urgent, exists := byName[name]; exists {
				if err := downloadTile(boundary, client, directory, urgent, high); err != nil {
					failed = true
					if logf != nil { logf("DEM %s: %v", urgent.name, err) }
				}
			}
		default:
		}
		if err := downloadTile(boundary, client, directory, tile, high); err != nil {
			failed = true
			if logf != nil { logf("DEM %s: %v", tile.name, err) }
		}
		if logf != nil && (index+1)%500 == 0 { logf("DEM: checked %d/%d tiles", index+1, len(catalogue)) }
	}
	if failed { return fmt.Errorf("some DEM tiles could not be downloaded") }
	if err := os.WriteFile(completion, []byte("complete\n"), 0o640); err != nil { return err }
	if logf != nil { logf("DEM ready: %d tiles in %s", len(catalogue), directory) }
	return nil
}

func tileCatalogue(boundary context.Context, client *http.Client, high bool) ([]tileDownload, error) {
	var catalogue []tileDownload
	seen := make(map[string]bool)
	if !high {
		// Only names from the public region indices are accepted as filenames.
		names := regexp.MustCompile(`[NS][0-9]{2}[EW][0-9]{3}\.hgt\.zip`)
		for _, region := range []string{"Eurasia", "Africa", "Australia", "Islands", "North_America", "South_America"} {
			endpoint := srtmURL+region+"/"
			response, err := get(boundary, client, endpoint)
			if err != nil { return nil, err }
			contents, err := io.ReadAll(io.LimitReader(response.Body, 16<<20))
			response.Body.Close()
			if err != nil { return nil, err }
			matches := names.FindAllString(string(contents), -1)
			if len(matches) == 0 { return nil, fmt.Errorf("empty SRTM region %s", region) }
			for _, filename := range matches {
				name := strings.TrimSuffix(filename, ".hgt.zip")
				if seen[name] { continue }
				seen[name] = true
				catalogue = append(catalogue, tileDownload{name, endpoint+filename})
			}
		}
		return catalogue, nil
	}

	names := regexp.MustCompile(`^skadi/[NS][0-9]{2}/([NS][0-9]{2}[EW][0-9]{3})\.hgt\.gz$`)
	token := ""
	for {
		query := url.Values{"list-type":{"2"}, "prefix":{"skadi/"}}
		if token != "" { query.Set("continuation-token", token) }
		response, err := get(boundary, client, mapzenURL+"?"+query.Encode())
		if err != nil { return nil, err }
		var listing struct {
			Contents []struct { Key string `xml:"Key"` } `xml:"Contents"`
			More bool `xml:"IsTruncated"`
			Next string `xml:"NextContinuationToken"`
		}
		err = xml.NewDecoder(io.LimitReader(response.Body, 16<<20)).Decode(&listing)
		response.Body.Close()
		if err != nil { return nil, err }
		for _, object := range listing.Contents {
			match := names.FindStringSubmatch(object.Key)
			if len(match) != 2 || seen[match[1]] { continue }
			seen[match[1]] = true
			catalogue = append(catalogue, tileDownload{match[1], mapzenURL+"/"+object.Key})
		}
		if !listing.More { return catalogue, nil }
		if listing.Next == "" || listing.Next == token { return nil, fmt.Errorf("invalid DEM catalogue pagination") }
		token = listing.Next
	}
}

func get(boundary context.Context, client *http.Client, endpoint string) (*http.Response, error) {
	request, err := http.NewRequestWithContext(boundary, http.MethodGet, endpoint, nil)
	if err != nil { return nil, err }
	request.Header.Set("User-Agent", "chicha-isotope-map DEM")
	response, err := client.Do(request)
	if err != nil { return nil, err }
	if response.StatusCode != http.StatusOK {
		response.Body.Close()
		return nil, fmt.Errorf("HTTP %d: %s", response.StatusCode, endpoint)
	}
	return response, nil
}

func downloadTile(boundary context.Context, client *http.Client, directory string, tile tileDownload, high bool) error {
	destination := filepath.Join(directory, tileFilename(tile.name, high))
	if _, err := os.Stat(destination); err == nil { return nil } else if !os.IsNotExist(err) { return err }
	// Rate-limit fresh downloads, including priority work.
	select {
	case <-boundary.Done(): return boundary.Err()
	case <-time.After(500*time.Millisecond):
	}
	response, err := get(boundary, client, tile.url)
	if err != nil { return err }
	defer response.Body.Close()
	file, err := os.CreateTemp(directory, ".download-*")
	if err != nil { return err }
	temporary := file.Name()
	defer os.Remove(temporary)
	const maxCompressed = 32<<20
	size, err := io.Copy(file, io.LimitReader(response.Body, maxCompressed+1))
	closeErr := file.Close()
	if err != nil { return err }
	if closeErr != nil { return closeErr }
	if size > maxCompressed { return fmt.Errorf("oversized DEM archive") }
	if _, err := readTile(temporary, tile.name, high); err != nil { return err }
	return os.Rename(temporary, destination)
}
