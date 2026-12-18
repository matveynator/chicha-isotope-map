package atomfastimport

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/matveynator/chicha-isotope-map/pkg/importhttp"

	"github.com/matveynator/chicha-isotope-map/pkg/database"
)

type Config struct {
	BaseURL    string
	PageLimit  int
	UserAgent  string
	Timeout    time.Duration
	HTTPClient *http.Client
}

type TrackPayload struct {
	TrackID    string
	Markers    []database.Marker
	DeviceName string
}

type RecentTrack struct {
	Points     int
	ID         string
	Author     string
	UploadedAt time.Time
}

// Client reads the public API used by the AtomCloud map and feed.
type Client struct {
	baseURL   string
	pageLimit int
	userAgent string
	client    *http.Client
}

func NewClient(cfg Config) *Client {
	base := strings.TrimRight(strings.TrimSpace(cfg.BaseURL), "/")
	if base == "" {
		base = "https://atomfast.net"
	}
	limit := cfg.PageLimit
	if limit <= 0 {
		limit = 20
	}
	agent := strings.TrimSpace(cfg.UserAgent)
	if agent == "" {
		agent = "ChichaIsotopeMap/1.0 (+https://github.com/matveynator/chicha-isotope-map)"
	}
	timeout := cfg.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Second
	}
	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: timeout}
	}
	return &Client{
		baseURL: base, pageLimit: min(limit, 100), userAgent: agent,
		client: httpClient,
	}
}

// Use upload order because measurements can be uploaded long after recording.
func (c *Client) FetchRecentTracks(ctx context.Context, page int) ([]RecentTrack, error) {
	return c.FetchCatalog(ctx, (max(1, page)-1)*c.pageLimit)
}

func (c *Client) FetchCatalog(ctx context.Context, offset int) ([]RecentTrack, error) {
	endpoint := fmt.Sprintf("/catalog/tracks?sort=uploaded&offset=%d&limit=%d", offset, c.pageLimit)
	var catalog struct {
		Items []struct {
			ID         int64     `json:"id"`
			Points     int       `json:"points"`
			UploadedAt time.Time `json:"uploadedAt"`
			Author     *struct {
				Name     string `json:"name"`
				Username string `json:"username"`
			} `json:"author"`
		} `json:"items"`
	}
	if err := c.getJSON(ctx, endpoint, &catalog); err != nil {
		return nil, err
	}
	if catalog.Items == nil {
		return nil, errors.New("AtomCloud catalog response has no items array")
	}
	tracks := make([]RecentTrack, 0, len(catalog.Items))
	for _, item := range catalog.Items {
		if item.ID <= 0 {
			return nil, errors.New("AtomCloud catalog has an invalid track ID")
		}
		track := RecentTrack{ID: strconv.FormatInt(item.ID, 10), UploadedAt: item.UploadedAt, Points: item.Points}
		if item.Author != nil {
			track.Author = strings.TrimSpace(item.Author.Name)
			if track.Author == "" {
				track.Author = strings.TrimSpace(item.Author.Username)
			}
		}
		tracks = append(tracks, track)
	}
	return tracks, nil
}

func (c *Client) FetchTrackPayload(ctx context.Context, trackID string) (TrackPayload, error) {
	path, err := trackPath(trackID)
	if err != nil {
		return TrackPayload{}, err
	}
	deviceName, err := c.FetchDeviceLabel(ctx, trackID)
	if err != nil {
		return TrackPayload{}, err
	}

	var points trackPoints
	if err := c.getJSON(ctx, path+"/points", &points); err != nil {
		return TrackPayload{}, err
	}
	markers, err := points.markers(deviceName)
	if err != nil {
		return TrackPayload{}, fmt.Errorf("AtomCloud track %s: %w", trackID, err)
	}
	return TrackPayload{TrackID: strings.TrimSpace(trackID), DeviceName: deviceName, Markers: markers}, nil
}

func (c *Client) FetchDeviceLabel(ctx context.Context, trackID string) (string, error) {
	path, err := trackPath(trackID)
	if err != nil {
		return "", err
	}
	var details struct {
		ID      int64    `json:"id"`
		Devices []string `json:"devices"`
	}
	if err := c.getJSON(ctx, path, &details); err != nil {
		return "", err
	}
	if details.ID <= 0 || "/tracks/"+strconv.FormatInt(details.ID, 10) != path {
		return "", fmt.Errorf("AtomCloud returned the wrong track for %s", trackID)
	}
	var devices []string
	for _, name := range details.Devices {
		name = strings.TrimSpace(name)
		switch strings.ToLower(name) {
		case "", "unknown", LegacyInvalidDeviceName:
			continue
		}
		devices = append(devices, name)
	}
	if len(devices) == 0 {
		return UnknownDeviceName, nil
	}
	return strings.Join(devices, ", "), nil
}

func trackPath(trackID string) (string, error) {
	id, err := strconv.ParseInt(strings.TrimSpace(trackID), 10, 64)
	if err != nil || id <= 0 {
		return "", fmt.Errorf("invalid AtomCloud track ID %q", trackID)
	}
	return "/tracks/" + strconv.FormatInt(id, 10), nil
}

func (c *Client) getJSON(ctx context.Context, path string, target any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.baseURL+"/api/v2"+path, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", c.userAgent)
	resp, err := c.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return &importhttp.StatusError{Operation: "AtomCloud " + path, Code: resp.StatusCode, RetryAfter: resp.Header.Get("Retry-After")}
	}
	decoder := json.NewDecoder(resp.Body)
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("decode AtomCloud %s: %w", path, err)
	}
	if err := decoder.Decode(new(json.RawMessage)); !errors.Is(err, io.EOF) {
		return fmt.Errorf("unexpected content after AtomCloud JSON at %s", path)
	}
	return nil
}
