package safecastimport

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/matveynator/chicha-isotope-map/pkg/importhttp"
)

// DownloadLogFile downloads a bGeigie log payload from the Safecast source URL
// so the importer can parse it without depending on external storage SDKs.
func (c *Client) DownloadLogFile(ctx context.Context, sourceURL string) ([]byte, string, error) {
	cleanURL := strings.TrimSpace(sourceURL)
	if cleanURL == "" {
		return nil, "", fmt.Errorf("empty source url")
	}

	client := c.httpClient
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, cleanURL, nil)
	if err != nil {
		return nil, "", fmt.Errorf("create download request: %w", err)
	}
	req.Header.Set("User-Agent", c.userAgent)

	resp, err := client.Do(req)
	if err != nil {
		return nil, "", fmt.Errorf("download log: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, "", &importhttp.StatusError{Operation: "Safecast log download", Code: resp.StatusCode, RetryAfter: resp.Header.Get("Retry-After")}
	}

	content, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, "", fmt.Errorf("read log body: %w", err)
	}

	filename := extractFilename(cleanURL)
	if !looksLikeBGeigie(content) {
		return nil, "", fmt.Errorf("invalid log file format")
	}

	return content, filename, nil
}

// extractFilename keeps a readable filename for logs when the source URL
// includes a full S3 path or query string.
func extractFilename(sourceURL string) string {
	base := path.Base(sourceURL)
	if base == "" || base == "." || base == "/" || strings.Contains(base, "?") {
		return "safecast_import.log"
	}
	return base
}

// looksLikeBGeigie does a cheap signature scan so we fail fast on non-log URLs
// without attempting to parse arbitrary content in the importer.
func looksLikeBGeigie(content []byte) bool {
	if len(content) == 0 {
		return false
	}
	for line := range bytes.SplitSeq(content, []byte{'\n'}) {
		signature, _, found := bytes.Cut(bytes.TrimSpace(line), []byte{','})
		if !found {
			continue
		}
		switch string(signature) {
		case "$BNRDD", "$BMRDD", "$BNXRDD", "$CZRA1":
			return true
		}
		if bytes.HasPrefix(signature, []byte("$CZ")) && bytes.HasSuffix(signature, []byte("RDD")) {
			return true
		}
	}
	return false
}

// BytesFile adapts byte slices to the multipart.File interface so we can reuse
// existing parsers without touching their signatures.
type BytesFile struct {
	*bytes.Reader
	name string
}

// NewBytesFile wraps byte content as a multipart.File-compatible reader.
func NewBytesFile(data []byte, filename string) *BytesFile {
	return &BytesFile{
		Reader: bytes.NewReader(data),
		name:   filename,
	}
}

// Close is a no-op because the underlying reader is memory backed.
func (b *BytesFile) Close() error {
	return nil
}

// Seek forwards to the embedded reader so callers can rewind as needed.
func (b *BytesFile) Seek(offset int64, whence int) (int64, error) {
	return b.Reader.Seek(offset, whence)
}

// ReadAt forwards to the embedded reader to satisfy interfaces used by parsers.
func (b *BytesFile) ReadAt(p []byte, off int64) (int, error) {
	return b.Reader.ReadAt(p, off)
}

// Filename returns the stored filename so callers can log or re-use it.
func (b *BytesFile) Filename() string {
	return b.name
}
