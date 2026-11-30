// Package beatport is a minimal client for the Beatport v4 catalog API.
//
// Auth: Beatport v4 uses OAuth2 (https://api.beatport.com/v4/docs/). A
// server-side app uses the client-credentials ("secret based") flow against
// https://api.beatport.com/v4/auth/o/token/. OAuth applications are issued
// by Beatport, so you need to request API access from them.
package beatport

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"golang.org/x/oauth2/clientcredentials"
)

// Paths for the Top 100 endpoints. The v4 OpenAPI schema is only served to
// authenticated callers, so verify these against
// https://api.beatport.com/v4/docs/ once you have credentials.
const (
	globalTop100Path = "/catalog/tracks/top/100/"
	genreTop100Path  = "/catalog/genres/%d/top/100/"
)

type Client struct {
	baseURL string
	http    *http.Client
}

func New(ctx context.Context, baseURL, clientID, clientSecret string) *Client {
	baseURL = strings.TrimRight(baseURL, "/")
	cc := clientcredentials.Config{
		ClientID:     clientID,
		ClientSecret: clientSecret,
		TokenURL:     baseURL + "/auth/o/token/",
	}
	hc := cc.Client(ctx) // caches and refreshes the access token
	hc.Timeout = 30 * time.Second
	return &Client{baseURL: baseURL, http: hc}
}

// NewWithHTTPClient is for tests or custom transports.
func NewWithHTTPClient(baseURL string, hc *http.Client) *Client {
	return &Client{baseURL: strings.TrimRight(baseURL, "/"), http: hc}
}

type Artist struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type Track struct {
	ID       int      `json:"id"`
	Name     string   `json:"name"`
	MixName  string   `json:"mix_name"`
	ISRC     string   `json:"isrc"`
	Artists  []Artist `json:"artists"`
	Remixers []Artist `json:"remixers"`
}

// Title returns "Name (Mix Name)", the way Beatport displays it.
func (t Track) Title() string {
	if t.MixName == "" {
		return t.Name
	}
	return fmt.Sprintf("%s (%s)", t.Name, t.MixName)
}

func (t Track) ArtistNames() []string {
	names := make([]string, 0, len(t.Artists))
	for _, a := range t.Artists {
		names = append(names, a.Name)
	}
	return names
}

type page struct {
	Next    *string `json:"next"`
	Results []Track `json:"results"`
}

// Top100 returns the chart in rank order. genreID 0 means the global chart.
func (c *Client) Top100(ctx context.Context, genreID int) ([]Track, error) {
	path := globalTop100Path
	if genreID > 0 {
		path = fmt.Sprintf(genreTop100Path, genreID)
	}
	next := c.baseURL + path + "?" + url.Values{"per_page": {"100"}}.Encode()

	var tracks []Track
	for next != "" && len(tracks) < 100 {
		var p page
		if err := c.getJSON(ctx, next, &p); err != nil {
			return nil, err
		}
		tracks = append(tracks, p.Results...)
		next = ""
		if p.Next != nil {
			next = *p.Next
		}
	}
	if len(tracks) > 100 {
		tracks = tracks[:100]
	}
	return tracks, nil
}

func (c *Client) getJSON(ctx context.Context, u string, v any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("beatport GET %s: %w", u, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("beatport GET %s: %s: %s", u, resp.Status, body)
	}
	return json.NewDecoder(resp.Body).Decode(v)
}
