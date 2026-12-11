package safecastimport

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/matveynator/chicha-isotope-map/pkg/importhttp"
)

// Config collects Safecast API options so callers can stay explicit about
// endpoints and timeouts without scattering defaults throughout the code.
type Config struct {
	BaseURL    string
	Timeout    time.Duration
	UserAgent  string
	HTTPClient *http.Client
}

// Client wraps the Safecast API endpoints with a lean HTTP client so the
// fetcher can keep its dependency surface tiny and predictable.
type Client struct {
	baseURL    string
	userAgent  string
	httpClient *http.Client
}

// NewClient builds a Safecast API client while normalizing defaults so every
// caller gets consistent behavior without extra setup.
func NewClient(cfg Config) *Client {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = "https://api.safecast.org"
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	agent := strings.TrimSpace(cfg.UserAgent)
	if agent == "" {
		agent = "ChichaIsotopeMap/1.0 (+https://github.com/matveynator/chicha-isotope-map)"
	}
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: timeout}
	}
	return &Client{baseURL: base, userAgent: agent, httpClient: httpClient}
}

// Import captures the minimal Safecast API fields we need to download and
// attribute a bGeigie log payload.
type Import struct {
	ID        int64
	SourceURL string
	UserID    int64
	Name      string
	CreatedAt time.Time
	UpdatedAt time.Time
	Status    string
}

type importRaw struct {
	ID     int64 `json:"id"`
	Source struct {
		URL string `json:"url"`
	} `json:"source"`
	UserID    int64     `json:"user_id"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
	UpdatedAt time.Time `json:"updated_at"`
	Status    string    `json:"status"`
	Approved  bool      `json:"approved"`
}

// FetchApprovedImports pulls the latest approved imports in descending order
// so loaders can walk from newest to oldest without extra sorting work.
func (c *Client) FetchApprovedImports(ctx context.Context, page int) ([]Import, error) {
	if page <= 0 {
		page = 1
	}
	endpoint, err := url.Parse(c.baseURL + "/en-US/bgeigie_imports.json")
	if err != nil {
		return nil, fmt.Errorf("parse base url: %w", err)
	}
	query := endpoint.Query()
	query.Set("by_status", "done")
	query.Set("status", "approved")
	query.Set("order", "updated_at desc")
	query.Set("page", strconv.Itoa(page))
	endpoint.RawQuery = query.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
	if err != nil {
		return nil, fmt.Errorf("create request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request imports: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("imports http %d", resp.StatusCode)
	}

	var raw []importRaw
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, fmt.Errorf("decode imports: %w", err)
	}

	if raw == nil {
		return nil, fmt.Errorf("Safecast returned a null import list")
	}
	imports := make([]Import, 0, len(raw))
	for _, item := range raw {
		if item.ID <= 0 || item.UpdatedAt.IsZero() {
			return nil, fmt.Errorf("Safecast returned an invalid import record")
		}
		if !item.Approved || item.Status != "done" {
			return nil, fmt.Errorf("Safecast returned a track that is not approved and done")
		}
		imports = append(imports, Import{
			ID:        item.ID,
			SourceURL: strings.TrimSpace(item.Source.URL),
			UserID:    item.UserID,
			Name:      strings.TrimSpace(item.Name),
			CreatedAt: item.CreatedAt,
			UpdatedAt: item.UpdatedAt,
			Status:    strings.TrimSpace(item.Status),
		})
	}
	return imports, nil
}

// User records the Safecast username so we can attach a friendly label to
// imported tracks for future account binding.
type User struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

// FetchUser retrieves the Safecast user profile so we can persist the name
// alongside the internal user identifier for future registration flows.
func (c *Client) FetchUser(ctx context.Context, userID int64) (*User, error) {
	if userID <= 0 {
		return nil, nil
	}
	endpoint := fmt.Sprintf("%s/users/%d.json", c.baseURL, userID)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, fmt.Errorf("create user request: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("request user: %w", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("user http %d", resp.StatusCode)
	}

	var user User
	if err := json.NewDecoder(resp.Body).Decode(&user); err != nil {
		return nil, fmt.Errorf("decode user: %w", err)
	}
	user.Name = strings.TrimSpace(user.Name)
	return &user, nil
}

// FetchImport retrieves the original log reference for a known upstream ID.
func (c *Client) FetchImport(ctx context.Context, id int64) (Import, error) {
	endpoint := fmt.Sprintf("%s/en-US/bgeigie_imports/%d.json", c.baseURL, id)
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return Import{}, err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("User-Agent", c.userAgent)
	response, err := c.httpClient.Do(request)
	if err != nil {
		return Import{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return Import{}, &importhttp.StatusError{Operation: fmt.Sprintf("Safecast import %d", id), Code: response.StatusCode, RetryAfter: response.Header.Get("Retry-After")}
	}
	var record importRaw
	if err := json.NewDecoder(response.Body).Decode(&record); err != nil {
		return Import{}, err
	}
	if record.ID == id && strings.TrimSpace(record.Source.URL) == "" {
		return Import{}, &importhttp.StatusError{Operation: fmt.Sprintf("Safecast original log %d", id), Code: http.StatusNotFound}
	}
	if record.ID != id {
		return Import{}, fmt.Errorf("no original log for Safecast import %d", id)
	}
	return Import{ID: record.ID, SourceURL: record.Source.URL, Status: record.Status}, nil
}
