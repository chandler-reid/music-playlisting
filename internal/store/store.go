// Package store persists sync state: which Apple Music playlist mirrors which
// Beatport chart, and a cache of Beatport track -> Apple catalog song matches.
//
// Cloud Run instances are ephemeral, so production state lives in Firestore.
package store

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"time"

	"cloud.google.com/go/firestore"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

var ErrNotFound = errors.New("store: not found")

type Playlist struct {
	ChartKey   string    `firestore:"chartKey"`
	PlaylistID string    `firestore:"playlistId"`
	Name       string    `firestore:"name"`
	UpdatedAt  time.Time `firestore:"updatedAt"`
}

// Match caches the result of matching one Beatport track. An empty CatalogID
// is a negative result; it is retried after CheckedAt gets old, because
// Apple's catalog grows over time.
type Match struct {
	BeatportID int       `firestore:"beatportId"`
	ISRC       string    `firestore:"isrc"`
	CatalogID  string    `firestore:"catalogId"`
	Method     string    `firestore:"method"` // "isrc" | "search" | ""
	CheckedAt  time.Time `firestore:"checkedAt"`
}

type Store interface {
	GetPlaylist(ctx context.Context, chartKey string) (*Playlist, error)
	PutPlaylist(ctx context.Context, p *Playlist) error
	GetMatch(ctx context.Context, beatportID int) (*Match, error)
	PutMatch(ctx context.Context, m *Match) error
}

// ---- Firestore ----

type Firestore struct{ c *firestore.Client }

func NewFirestore(ctx context.Context, projectID string) (*Firestore, error) {
	if projectID == "" {
		projectID = firestore.DetectProjectID
	}
	c, err := firestore.NewClient(ctx, projectID)
	if err != nil {
		return nil, fmt.Errorf("firestore: %w", err)
	}
	return &Firestore{c: c}, nil
}

func (f *Firestore) Close() error { return f.c.Close() }

func (f *Firestore) GetPlaylist(ctx context.Context, chartKey string) (*Playlist, error) {
	var p Playlist
	return &p, f.get(ctx, f.c.Collection("playlists").Doc(chartKey), &p)
}

func (f *Firestore) PutPlaylist(ctx context.Context, p *Playlist) error {
	_, err := f.c.Collection("playlists").Doc(p.ChartKey).Set(ctx, p)
	return err
}

func (f *Firestore) GetMatch(ctx context.Context, beatportID int) (*Match, error) {
	var m Match
	return &m, f.get(ctx, f.c.Collection("matches").Doc(fmt.Sprint(beatportID)), &m)
}

func (f *Firestore) PutMatch(ctx context.Context, m *Match) error {
	_, err := f.c.Collection("matches").Doc(fmt.Sprint(m.BeatportID)).Set(ctx, m)
	return err
}

func (f *Firestore) get(ctx context.Context, ref *firestore.DocumentRef, v any) error {
	snap, err := ref.Get(ctx)
	if status.Code(err) == codes.NotFound {
		return ErrNotFound
	}
	if err != nil {
		return err
	}
	return snap.DataTo(v)
}

// ---- In-memory (local dev / tests) ----

type Memory struct {
	mu        sync.Mutex
	playlists map[string]Playlist
	matches   map[int]Match
}

func NewMemory() *Memory {
	return &Memory{playlists: map[string]Playlist{}, matches: map[int]Match{}}
}

func (m *Memory) GetPlaylist(_ context.Context, k string) (*Playlist, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.playlists[k]
	if !ok {
		return nil, ErrNotFound
	}
	return &p, nil
}

func (m *Memory) PutPlaylist(_ context.Context, p *Playlist) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.playlists[p.ChartKey] = *p
	return nil
}

func (m *Memory) GetMatch(_ context.Context, id int) (*Match, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v, ok := m.matches[id]
	if !ok {
		return nil, ErrNotFound
	}
	return &v, nil
}

func (m *Memory) PutMatch(_ context.Context, v *Match) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.matches[v.BeatportID] = *v
	return nil
}
