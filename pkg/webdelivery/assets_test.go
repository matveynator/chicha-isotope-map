package webdelivery

import (
	"compress/gzip"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestVersionedAssetRepresentations(t *testing.T) {
	directory := t.TempDir()
	const source = "console.log('map');\n"
	if err := os.WriteFile(filepath.Join(directory, "map.js"), []byte(source), 0o600); err != nil {
		t.Fatal(err)
	}
	assets, err := ReadAssets(os.DirFS(directory))
	if err != nil {
		t.Fatal(err)
	}
	fetch := func(method, url, encoding, validator string) *httptest.ResponseRecorder {
		request := httptest.NewRequest(method, url, nil)
		request.Header.Set("Accept-Encoding", encoding)
		request.Header.Set("If-None-Match", validator)
		response := httptest.NewRecorder()
		assets.ServeHTTP(response, request)
		return response
	}
	url := assets.Base() + "map.js"
	compressed := fetch(http.MethodGet, url, "gzip", "")
	if compressed.Code != 200 || compressed.Header().Get("Content-Encoding") != "gzip" || !strings.Contains(compressed.Header().Get("Cache-Control"), "immutable") {
		t.Fatalf("gzip response: %d %v", compressed.Code, compressed.Header())
	}
	reader, err := gzip.NewReader(compressed.Body)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	decoded, err := io.ReadAll(reader)
	if err != nil || string(decoded) != source {
		t.Fatalf("asset changed: %q %v", decoded, err)
	}
	plain := fetch(http.MethodGet, "/static/map.js", "gzip;q=0", "")
	if plain.Body.String() != source || plain.Header().Get("Content-Length") != strconv.Itoa(len(source)) || plain.Header().Get("Cache-Control") != "public, no-cache" {
		t.Fatalf("identity response: %d %v, %q", plain.Code, plain.Header(), plain.Body.String())
	}
	head := fetch(http.MethodHead, url, "gzip", "")
	if head.Body.Len() != 0 || head.Header().Get("Content-Length") != compressed.Header().Get("Content-Length") {
		t.Fatalf("HEAD response: %d %v", head.Code, head.Header())
	}
	if cached := fetch(http.MethodGet, url, "gzip", compressed.Header().Get("ETag")); cached.Code != http.StatusNotModified {
		t.Fatal("gzip ETag did not revalidate")
	}
	if stale := fetch(http.MethodGet, "/static/v/old/map.js", "gzip", ""); stale.Code != http.StatusNotFound {
		t.Fatal("a versioned path returned a different build's asset")
	}
}
