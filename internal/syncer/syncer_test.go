package syncer

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/chandlerreid/music-playlisting/internal/applemusic"
	"github.com/chandlerreid/music-playlisting/internal/beatport"
	"github.com/chandlerreid/music-playlisting/internal/config"
	"github.com/chandlerreid/music-playlisting/internal/store"
)

type fakeCharts struct{ tracks []beatport.Track }

func (f *fakeCharts) Top100(context.Context, int) ([]beatport.Track, error) { return f.tracks, nil }

type fakeMusic struct {
	isrc      map[string]string // isrc -> catalog id
	search    []applemusic.Song
	playlists map[string][]string
	nextID    int
	searches  int
}

func song(id, name, artist, isrc string) applemusic.Song {
	var s applemusic.Song
	s.ID = id
	s.Attributes.Name, s.Attributes.ArtistName, s.Attributes.ISRC = name, artist, isrc
	return s
}

func (f *fakeMusic) SongsByISRC(_ context.Context, isrcs []string) (map[string]applemusic.Song, error) {
	out := map[string]applemusic.Song{}
	for _, i := range isrcs {
		if id, ok := f.isrc[i]; ok {
			out[i] = song(id, "", "", i)
		}
	}
	return out, nil
}

func (f *fakeMusic) SearchSongs(context.Context, string, int) ([]applemusic.Song, error) {
	f.searches++
	return f.search, nil
}

func (f *fakeMusic) CreatePlaylist(_ context.Context, _, _ string, ids []string) (string, error) {
	f.nextID++
	id := "p." + string(rune('A'+f.nextID))
	f.playlists[id] = append([]string(nil), ids...)
	return id, nil
}

func (f *fakeMusic) AddTracks(_ context.Context, id string, ids []string) error {
	if _, ok := f.playlists[id]; !ok {
		return applemusic.ErrNotFound
	}
	f.playlists[id] = append(f.playlists[id], ids...)
	return nil
}

func (f *fakeMusic) PlaylistCatalogIDs(_ context.Context, id string) (map[string]bool, error) {
	m := map[string]bool{}
	for _, x := range f.playlists[id] {
		m[x] = true
	}
	return m, nil
}

func newSyncer(c *fakeCharts, m *fakeMusic, mode config.SyncMode) *Syncer {
	return &Syncer{
		Charts: c, Music: m, Store: store.NewMemory(), Mode: mode, Prefix: "BP",
		Now: func() time.Time { return time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC) },
		Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
	}
}

func track(id int, name, mix, isrc, artist string) beatport.Track {
	return beatport.Track{ID: id, Name: name, MixName: mix, ISRC: isrc, Artists: []beatport.Artist{{Name: artist}}}
}

func TestAppendModeAddsOnlyNewTracks(t *testing.T) {
	charts := &fakeCharts{tracks: []beatport.Track{
		track(1, "One", "Original Mix", "AAA", "X"),
		track(2, "Two", "Original Mix", "BBB", "Y"),
	}}
	music := &fakeMusic{isrc: map[string]string{"AAA": "100", "BBB": "200", "CCC": "300"}, playlists: map[string][]string{}}
	s := newSyncer(charts, music, config.ModeAppend)
	chart := config.Chart{GenreID: 6, Name: "Techno"}

	r, err := s.SyncChart(context.Background(), chart)
	if err != nil {
		t.Fatal(err)
	}
	if !r.Created || r.Added != 2 {
		t.Fatalf("first run: %+v", r)
	}

	charts.tracks = append(charts.tracks, track(3, "Three", "Original Mix", "CCC", "Z"))
	r, err = s.SyncChart(context.Background(), chart)
	if err != nil {
		t.Fatal(err)
	}
	if r.Created || r.Added != 1 {
		t.Fatalf("second run: %+v", r)
	}
	if got := music.playlists[r.PlaylistID]; len(got) != 3 || got[2] != "300" {
		t.Fatalf("playlist = %v", got)
	}
}

func TestRecreatesDeletedPlaylist(t *testing.T) {
	charts := &fakeCharts{tracks: []beatport.Track{track(1, "One", "", "AAA", "X")}}
	music := &fakeMusic{isrc: map[string]string{"AAA": "100"}, playlists: map[string][]string{}}
	s := newSyncer(charts, music, config.ModeAppend)
	chart := config.Chart{Name: "Global"}

	r1, _ := s.SyncChart(context.Background(), chart)
	delete(music.playlists, r1.PlaylistID)
	charts.tracks = append(charts.tracks, track(2, "Two", "", "BBB", "Y"))
	music.isrc["BBB"] = "200"

	r2, err := s.SyncChart(context.Background(), chart)
	if err != nil {
		t.Fatal(err)
	}
	if !r2.Created || r2.PlaylistID == r1.PlaylistID {
		t.Fatalf("expected a new playlist, got %+v", r2)
	}
}

func TestSearchFallbackAndNegativeCache(t *testing.T) {
	charts := &fakeCharts{tracks: []beatport.Track{
		track(1, "Found", "Dub Mix", "", "Artist A"),
		track(2, "Missing", "Original Mix", "", "Nobody"),
	}}
	music := &fakeMusic{
		search: []applemusic.Song{
			song("900", "Found", "Artist A", ""),           // wrong mix: rejected
			song("901", "Found (Dub Mix)", "Artist A", ""), // match
		},
		playlists: map[string][]string{},
	}
	s := newSyncer(charts, music, config.ModeSnapshot)

	r, err := s.SyncChart(context.Background(), config.Chart{Name: "Global"})
	if err != nil {
		t.Fatal(err)
	}
	if r.Matched != 1 || len(r.Unmatched) != 1 || music.playlists[r.PlaylistID][0] != "901" {
		t.Fatalf("result %+v playlist %v", r, music.playlists[r.PlaylistID])
	}
	if music.searches != 2 {
		t.Fatalf("searches = %d, want 2", music.searches)
	}
	// Second run: both results (including the miss) come from the cache.
	if _, err := s.SyncChart(context.Background(), config.Chart{Name: "Global"}); err != nil {
		t.Fatal(err)
	}
	if music.searches != 2 {
		t.Fatalf("searches after cached run = %d, want 2", music.searches)
	}
}

func TestNormalize(t *testing.T) {
	if got := normalize("  Café — Del Mar (Original Mix) "); got != "cafe del mar original mix" {
		t.Fatalf("got %q", got)
	}
}
