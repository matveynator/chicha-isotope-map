package safecastimport

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestSafecastCatalogAndLogFormats(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(reply http.ResponseWriter, request *http.Request) {
		switch request.URL.Path {
		case "/en-US/bgeigie_imports.json":
			query := request.URL.Query()
			if query.Get("order") != "updated_at desc" || query.Get("page") != "2" || query.Get("by_status") != "done" || query.Get("status") != "approved" {
				http.Error(reply, "wrong catalog query", http.StatusBadRequest)
				return
			}
			fmt.Fprintln(reply, `[{"id":10757,"created_at":"2012-05-26T22:00:44.772Z","updated_at":"2012-05-27T22:00:44.772Z","approved":true,"status":"done","source":{"url":"https://example.test/old.log"}}]`)
		case "/old.log":
			fmt.Fprintln(reply, "# "+strings.Repeat("metadata ", 160))
			fmt.Fprintln(reply, "$BMRDD,9999,2012-05-26T22:00:44Z,77")
		case "/czech.log":
			fmt.Fprintln(reply, "$CZRDD,9999,2026-12-10T15:00:44Z,77")
		case "/error.log":
			fmt.Fprintln(reply, "<html>service unavailable</html>")
		default:
			http.NotFound(reply, request)
		}
	}))
	defer server.Close()

	client := NewClient(Config{BaseURL: server.URL})
	imports, err := client.FetchApprovedImports(t.Context(), 2)
	if err != nil || len(imports) != 1 || imports[0].ID != 10757 || imports[0].UpdatedAt.Day() != 27 {
		t.Fatalf("catalog: %v, %v", imports, err)
	}
	for _, path := range []string{"/old.log", "/czech.log", "/error.log"} {
		_, _, err := client.DownloadLogFile(t.Context(), server.URL+path)
		if (err != nil) != (path == "/error.log") {
			t.Fatalf("file %s: %v", path, err)
		}
	}
}
