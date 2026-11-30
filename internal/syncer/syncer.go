// Package syncer mirrors Beatport Top 100 charts into Apple Music playlists.
package syncer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/chandlerreid/music-playlisting/internal/applemusic"
	"github.com/chandlerreid/music-playlisting/internal/beatport"
	"github.com/chandlerreid/music-playlisting/internal/config"
	"github.com/chandlerreid/music-playlisting/internal/store"
)

// Interfaces over the API clients, so the syncer can be tested with fakes.
type ChartSource interface {
	Top100(ctx context.Context, genreID int) ([]beatport.Track, error)
}

type Music interface {
	SongsByISRC(ctx context.Context, isrcs []string) (map[string]applemusic.Song, error)
	SearchSongs(ctx context.Context, term string, limit int) ([]applemusic.Song, error)
	CreatePlaylist(ctx context.Context, name, description string, catalogIDs []string) (string, error)
	AddTracks(ctx context.Context, playlistID string, catalogIDs []string) error
	PlaylistCatalogIDs(ctx context.Context, playlistID string) (map[string]bool, error)
}

// negativeTTL is how long a "no match" result is cached before retrying.
const negativeTTL = 7 * 24 * time.Hour

type Syncer struct {
	Charts ChartSource
	Music  Music
	Store  store.Store
	Mode   config.SyncMode
	Prefix string
	Now    func() time.Time
	Log    *slog.Logger
}

type Result struct {
	Chart      string   `json:"chart"`
	PlaylistID string   `json:"playlistId"`
	Created    bool     `json:"created"`
	ChartSize  int      `json:"chartSize"`
	Matched    int      `json:"matched"`
	Added      int      `json:"added"`
	Unmatched  []string `json:"unmatched,omitempty"`
}

// SyncAll syncs every chart. A failure on one chart does not stop the others.
func (s *Syncer) SyncAll(ctx context.Context, charts []config.Chart) ([]Result, error) {
	var results []Result
	var errs []error
	for _, c := range charts {
		r, err := s.SyncChart(ctx, c)
		if err != nil {
			s.Log.Error("chart sync failed", "chart", c.Name, "err", err)
			errs = append(errs, fmt.Errorf("%s: %w", c.Name, err))
			// Every later call would fail with the same expired user token.
			if errors.Is(err, applemusic.ErrUnauthorized) {
				break
			}
			continue
		}
		s.Log.Info("chart synced", "chart", r.Chart, "playlist", r.PlaylistID,
			"matched", r.Matched, "of", r.ChartSize, "added", r.Added, "created", r.Created)
		results = append(results, r)
	}
	return results, errors.Join(errs...)
}

func (s *Syncer) SyncChart(ctx context.Context, c config.Chart) (Result, error) {
	res := Result{Chart: c.Name}

	tracks, err := s.Charts.Top100(ctx, c.GenreID)
	if err != nil {
		return res, fmt.Errorf("fetch chart: %w", err)
	}
	res.ChartSize = len(tracks)

	ids, unmatched, err := s.resolve(ctx, tracks)
	if err != nil {
		return res, fmt.Errorf("match tracks: %w", err)
	}
	res.Matched, res.Unmatched = len(ids), unmatched

	name := fmt.Sprintf("%s: %s", s.Prefix, c.Name)
	desc := fmt.Sprintf("Mirrors the Beatport %s Top 100. Updated %s.", c.Name, s.Now().UTC().Format("2006-01-02"))
	key := chartKey(c)

	if s.Mode == config.ModeSnapshot {
		name = fmt.Sprintf("%s (%s)", name, s.Now().UTC().Format("2006-01-02"))
		return s.create(ctx, res, key, name, desc, ids)
	}

	existing, err := s.Store.GetPlaylist(ctx, key)
	if errors.Is(err, store.ErrNotFound) {
		return s.create(ctx, res, key, name, desc, ids)
	}
	if err != nil {
		return res, err
	}
	res.PlaylistID = existing.PlaylistID

	have, err := s.Music.PlaylistCatalogIDs(ctx, existing.PlaylistID)
	if err != nil {
		return res, fmt.Errorf("list playlist tracks: %w", err)
	}
	var missing []string
	for _, id := range ids {
		if !have[id] {
			missing = append(missing, id)
		}
	}
	if err := s.Music.AddTracks(ctx, existing.PlaylistID, missing); err != nil {
		if errors.Is(err, applemusic.ErrNotFound) {
			s.Log.Warn("playlist gone, recreating", "chart", c.Name, "playlist", existing.PlaylistID)
			return s.create(ctx, res, key, name, desc, ids)
		}
		return res, fmt.Errorf("add tracks: %w", err)
	}
	res.Added = len(missing)
	existing.UpdatedAt = s.Now()
	return res, s.Store.PutPlaylist(ctx, existing)
}

func (s *Syncer) create(ctx context.Context, res Result, key, name, desc string, ids []string) (Result, error) {
	id, err := s.Music.CreatePlaylist(ctx, name, desc, ids)
	if err != nil {
		return res, fmt.Errorf("create playlist: %w", err)
	}
	res.PlaylistID, res.Created, res.Added = id, true, len(ids)
	return res, s.Store.PutPlaylist(ctx, &store.Playlist{
		ChartKey: key, PlaylistID: id, Name: name, UpdatedAt: s.Now(),
	})
}

// resolve maps chart tracks to Apple catalog IDs in chart order:
// cached match -> ISRC lookup (batched) -> catalog search.
func (s *Syncer) resolve(ctx context.Context, tracks []beatport.Track) ([]string, []string, error) {
	matches := make([]*store.Match, len(tracks))
	var needISRC []string
	for i, t := range tracks {
		m, err := s.Store.GetMatch(ctx, t.ID)
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			return nil, nil, err
		}
		if m != nil && (m.CatalogID != "" || s.Now().Sub(m.CheckedAt) < negativeTTL) {
			matches[i] = m
			continue
		}
		if t.ISRC != "" {
			needISRC = append(needISRC, strings.ToUpper(t.ISRC))
		}
	}

	byISRC := map[string]applemusic.Song{}
	if len(needISRC) > 0 {
		var err error
		if byISRC, err = s.Music.SongsByISRC(ctx, needISRC); err != nil {
			return nil, nil, err
		}
	}

	for i, t := range tracks {
		if matches[i] != nil {
			continue
		}
		m := &store.Match{BeatportID: t.ID, ISRC: t.ISRC, CheckedAt: s.Now()}
		if song, ok := byISRC[strings.ToUpper(t.ISRC)]; ok && t.ISRC != "" {
			m.CatalogID, m.Method = song.ID, "isrc"
		} else {
			songs, err := s.Music.SearchSongs(ctx, searchTerm(t), 10)
			if err != nil {
				return nil, nil, err
			}
			if song, ok := bestSearchMatch(t, songs); ok {
				m.CatalogID, m.Method = song.ID, "search"
			}
		}
		if err := s.Store.PutMatch(ctx, m); err != nil {
			return nil, nil, err
		}
		matches[i] = m
	}

	var ids, unmatched []string
	seen := map[string]bool{}
	for i, m := range matches {
		if m.CatalogID == "" {
			unmatched = append(unmatched, fmt.Sprintf("%s - %s", strings.Join(tracks[i].ArtistNames(), ", "), tracks[i].Title()))
			continue
		}
		if !seen[m.CatalogID] {
			seen[m.CatalogID] = true
			ids = append(ids, m.CatalogID)
		}
	}
	return ids, unmatched, nil
}

func chartKey(c config.Chart) string {
	if c.GenreID == 0 {
		return "global"
	}
	return fmt.Sprintf("genre-%d", c.GenreID)
}
