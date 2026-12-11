package dem

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type testTransport func(*http.Request) (*http.Response, error)

func (transport testTransport) RoundTrip(request *http.Request) (*http.Response, error) {
	return transport(request)
}

func testResponse(body []byte) *http.Response {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader(body)), Header: make(http.Header)}
}

func TestDownloadCatalogueResume(t *testing.T) {
	source := t.TempDir()
	writeTestTile(t, source, "N49E014")
	payload, err := os.ReadFile(filepath.Join(source, tileFilename("N49E014", SRTM90)))
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	var downloads, lists int
	client := &http.Client{Transport: testTransport(func(request *http.Request) (*http.Response, error) {
		if strings.HasSuffix(request.URL.Path, ".hgt.zip") {
			downloads++
			return testResponse(payload), nil
		}
		lists++
		return testResponse([]byte("N49E014.hgt.zip")), nil
	})}
	stop := make(chan struct{})
	publishCoverage := func(names map[string]struct{}) {
		if _, covered := names["N49E014"]; !covered || len(names) != 1 {
			t.Fatalf("unexpected coverage: %v", names)
		}
	}
	for range 2 {
		if err := downloadCatalogue(context.Background(), stop, nil, client, directory, SRTM90, nil, publishCoverage); err != nil {
			t.Fatal(err)
		}
	}
	if downloads != 1 || lists != 6 {
		t.Fatalf("resume: %d downloads, %d lists", downloads, lists)
	}
	info, err := os.Stat(filepath.Join(directory, ".complete-v1"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0o077 != 0 {
		t.Fatal("completion file is not private")
	}
	tile, err := readTile(filepath.Join(directory, tileFilename("N49E014", SRTM90)), "N49E014", SRTM90)
	if err != nil || !tile.at(.5, .5).Valid {
		t.Fatalf("downloaded tile: %v", err)
	}
}

func TestCatalogueModels(t *testing.T) {
	for _, test := range []struct {
		model Model
		body  string
		want  string
	}{
		{SRTM30, `<ListBucketResult><Contents><Key>SRTM_GL1/SRTM_GL1_srtm/N49E014.tif</Key></Contents></ListBucketResult>`, "SRTM_GL1_srtm/N49E014.tif"},
		{Copernicus30, `<ListBucketResult><Contents><Key>Copernicus_DSM_COG_10_N49_00_E014_00_DEM/Copernicus_DSM_COG_10_N49_00_E014_00_DEM.tif</Key></Contents></ListBucketResult>`, "Copernicus_DSM_COG_10_N49_00_E014_00_DEM.tif"},
		{ASTER30, "https://e4ftl01.cr.usgs.gov/ASTT/ASTGTM.003/2000.03.01/ASTGTMV003_N49E014.zip\nhttps://wrong.example/ASTGTMV003_N49E015.zip", "ASTGTMV003_N49E014_dem.tif"},
	} {
		t.Run(string(test.model), func(t *testing.T) {
			client := &http.Client{Transport: testTransport(func(request *http.Request) (*http.Response, error) {
				return testResponse([]byte(test.body)), nil
			})}
			tiles, err := tileCatalogue(context.Background(), client, test.model)
			if err != nil || len(tiles) != 1 || tiles[0].name != "N49E014" || !strings.HasSuffix(tiles[0].url, test.want) {
				t.Fatalf("catalogue: %+v %v", tiles, err)
			}
		})
	}
}

func TestDownloadRejectsInvalidRaster(t *testing.T) {
	directory := t.TempDir()
	client := &http.Client{Transport: testTransport(func(request *http.Request) (*http.Response, error) {
		return testResponse([]byte("not an archive")), nil
	})}
	tile := tileDownload{"N49E014", "https://example.test/tile"}
	if err := downloadTile(context.Background(), client, directory, tile, SRTM90); err == nil {
		t.Fatal("invalid raster was published")
	}
	if _, err := os.Stat(filepath.Join(directory, tileFilename(tile.name, SRTM90))); !os.IsNotExist(err) {
		t.Fatalf("invalid tile exists: %v", err)
	}
	entries, err := os.ReadDir(directory)
	if err != nil || len(entries) != 0 {
		t.Fatalf("temporary files not cleaned: %v %v", entries, err)
	}
}

func TestEarthdataTokenOnlyForNASA(t *testing.T) {
	t.Setenv("EARTHDATA_TOKEN", "test-only")
	client := &http.Client{Transport: testTransport(func(request *http.Request) (*http.Response, error) {
		expected := ""
		if request.URL.Host == "data.lpdaac.earthdatacloud.nasa.gov" {
			expected = "Bearer test-only"
		}
		if request.Header.Get("Authorization") != expected {
			return nil, fmt.Errorf("wrong authorization header")
		}
		return testResponse([]byte("ok")), nil
	})}
	for _, endpoint := range []string{"https://data.lpdaac.earthdatacloud.nasa.gov/test", "https://example.test/test"} {
		response, err := get(context.Background(), client, endpoint)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := readResponse(response, 16); err != nil {
			t.Fatal(err)
		}
	}
}
