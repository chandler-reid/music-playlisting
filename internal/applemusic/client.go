// Package applemusic is a minimal Apple Music API client.
//
// Docs: https://developer.apple.com/documentation/applemusicapi
//
// Catalog requests need only the developer token. Library requests (/v1/me/...)
// also need a Music-User-Token, which you get once by authorizing in a browser
// with MusicKit JS (see the /auth page in internal/web).
//
// Limitation: the API can create library playlists and append tracks to them,
// but it has no documented endpoint to remove or reorder tracks or to delete a
// playlist. The syncer works around this (see config.SyncMode).
package applemusic

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

const defaultBaseURL = "https://api.music.apple.com"

// ErrUnauthorized usually means the Music-User-Token expired or was revoked.
var ErrUnauthorized = errors.New("apple music: unauthorized (check developer token / Music-User-Token)")

type Client struct {
	baseURL    string
	storefront string
	tokens     *TokenSource
	userToken  string
	http       *http.Client
}

func New(tokens *TokenSource, userToken, storefront string) *Client {
	return &Client{
		baseURL:    defaultBaseURL,
		storefront: storefront,
		tokens:     tokens,
		userToken:  userToken,
		http:       &http.Client{Timeout: 30 * time.Second},
	}
}

// WithBaseURL is for tests.
func (c *Client) WithBaseURL(u string) *Client { c.baseURL = strings.TrimRight(u, "/"); return c }

type Song struct {
	ID         string `json:"id"`
	Attributes struct {
		Name       string `json:"name"`
		ArtistName string `json:"artistName"`
		ISRC       string `json:"isrc"`
		PlayParams struct {
			CatalogID string `json:"catalogId"`
		} `json:"playParams"`
	} `json:"attributes"`
}

// SongsByISRC looks up catalog songs by ISRC and returns isrc -> catalog song.
// One ISRC can map to several catalog songs (single, album, compilation);
// we keep the first. Apple's examples use comma-separated ISRCs; batches
// of 25 stay within the documented limits for multi-ID catalog requests.
func (c *Client) SongsByISRC(ctx context.Context, isrcs []string) (map[string]Song, error) {
	out := make(map[string]Song, len(isrcs))
	for start := 0; start < len(isrcs); start += 25 {
		end := min(start+25, len(isrcs))
		q := url.Values{"filter[isrc]": {strings.Join(isrcs[start:end], ",")}}
		var resp struct {
			Data []Song `json:"data"`
		}
		if err := c.do(ctx, http.MethodGet, c.catalogPath("/songs")+"?"+q.Encode(), false, nil, &resp); err != nil {
			return nil, err
		}
		for _, s := range resp.Data {
			isrc := strings.ToUpper(s.Attributes.ISRC)
			if _, seen := out[isrc]; !seen {
				out[isrc] = s
			}
		}
	}
	return out, nil
}

// SearchSongs runs a catalog search. Used as a fallback when a Beatport
// track has no ISRC or Apple has no match for it.
func (c *Client) SearchSongs(ctx context.Context, term string, limit int) ([]Song, error) {
	q := url.Values{"term": {term}, "types": {"songs"}, "limit": {fmt.Sprint(limit)}}
	var resp struct {
		Results struct {
			Songs struct {
				Data []Song `json:"data"`
			} `json:"songs"`
		} `json:"results"`
	}
	if err := c.do(ctx, http.MethodGet, c.catalogPath("/search")+"?"+q.Encode(), false, nil, &resp); err != nil {
		return nil, err
	}
	return resp.Results.Songs.Data, nil
}

type resourceRef struct {
	ID   string `json:"id"`
	Type string `json:"type"`
}

func songRefs(catalogIDs []string) []resourceRef {
	refs := make([]resourceRef, len(catalogIDs))
	for i, id := range catalogIDs {
		refs[i] = resourceRef{ID: id, Type: "songs"}
	}
	return refs
}

// CreatePlaylist creates a library playlist, optionally seeded with catalog
// song IDs, and returns its library playlist ID ("p.xxxxx").
func (c *Client) CreatePlaylist(ctx context.Context, name, description string, catalogIDs []string) (string, error) {
	body := map[string]any{
		"attributes": map[string]any{"name": name, "description": description},
	}
	if len(catalogIDs) > 0 {
		body["relationships"] = map[string]any{
			"tracks": map[string]any{"data": songRefs(catalogIDs)},
		}
	}
	var resp struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := c.do(ctx, http.MethodPost, "/v1/me/library/playlists", true, body, &resp); err != nil {
		return "", err
	}
	if len(resp.Data) == 0 {
		return "", errors.New("apple music: create playlist returned no data")
	}
	return resp.Data[0].ID, nil
}

// AddTracks appends catalog songs to the end of a library playlist.
func (c *Client) AddTracks(ctx context.Context, playlistID string, catalogIDs []string) error {
	if len(catalogIDs) == 0 {
		return nil
	}
	body := map[string]any{"data": songRefs(catalogIDs)}
	return c.do(ctx, http.MethodPost, "/v1/me/library/playlists/"+url.PathEscape(playlistID)+"/tracks", true, body, nil)
}

// PlaylistCatalogIDs returns the catalog IDs of the songs already in a
// library playlist, so we only append what is missing.
func (c *Client) PlaylistCatalogIDs(ctx context.Context, playlistID string) (map[string]bool, error) {
	ids := map[string]bool{}
	next := "/v1/me/library/playlists/" + url.PathEscape(playlistID) + "/tracks?limit=100"
	for next != "" {
		var resp struct {
			Next string `json:"next"`
			Data []Song `json:"data"`
		}
		err := c.do(ctx, http.MethodGet, next, true, nil, &resp)
		if errors.Is(err, ErrNotFound) {
			return ids, nil // an empty playlist returns 404 for /tracks
		}
		if err != nil {
			return nil, err
		}
		for _, s := range resp.Data {
			if id := s.Attributes.PlayParams.CatalogID; id != "" {
				ids[id] = true
			}
		}
		next = resp.Next
	}
	return ids, nil
}

// ErrNotFound is returned for 404s, e.g. a playlist the user deleted in the Music app.
var ErrNotFound = errors.New("apple music: not found")

func (c *Client) catalogPath(p string) string {
	return "/v1/catalog/" + url.PathEscape(c.storefront) + p
}

func (c *Client) do(ctx context.Context, method, path string, user bool, body, out any) error {
	var rdr io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rdr = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, rdr)
	if err != nil {
		return err
	}
	dev, err := c.tokens.Token()
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+dev)
	if user {
		if c.userToken == "" {
			return errors.New("apple music: APPLE_MUSIC_USER_TOKEN is not set; visit /auth to obtain one")
		}
		req.Header.Set("Music-User-Token", c.userToken)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("apple music %s %s: %w", method, path, err)
	}
	defer resp.Body.Close()

	switch {
	case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
		return ErrUnauthorized
	case resp.StatusCode == http.StatusNotFound:
		return ErrNotFound
	case resp.StatusCode >= 300:
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return fmt.Errorf("apple music %s %s: %s: %s", method, path, resp.Status, b)
	}
	if out == nil || resp.StatusCode == http.StatusNoContent {
		return nil
	}
	return json.NewDecoder(resp.Body).Decode(out)
}
