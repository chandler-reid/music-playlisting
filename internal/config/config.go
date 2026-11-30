// Package config loads runtime configuration from environment variables.
// On Cloud Run, secrets are injected as env vars from Secret Manager
// (gcloud run deploy --set-secrets), so the binary never talks to
// Secret Manager directly.
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Chart identifies one Beatport Top 100 chart to mirror.
type Chart struct {
	// GenreID is the Beatport genre ID. 0 means the global Top 100.
	GenreID int
	// Name is used for the Apple Music playlist title.
	Name string
}

// SyncMode controls how existing playlists are updated.
type SyncMode string

const (
	// ModeAppend adds tracks that entered the chart to the existing playlist.
	// The Apple Music API cannot remove tracks from library playlists, so
	// tracks that leave the chart stay in the playlist.
	ModeAppend SyncMode = "append"
	// ModeSnapshot creates a new, dated playlist on every run that exactly
	// matches the chart at that moment.
	ModeSnapshot SyncMode = "snapshot"
)

type Config struct {
	Port string

	// GCP
	ProjectID string

	// Beatport OAuth application (client credentials grant).
	BeatportClientID     string
	BeatportClientSecret string
	BeatportBaseURL      string
	Charts               []Chart

	// Apple Music
	AppleTeamID         string
	AppleKeyID          string
	ApplePrivateKeyPEM  string // contents of the MusicKit .p8 key
	AppleMusicUserToken string
	AppleStorefront     string

	PlaylistPrefix string
	Mode           SyncMode

	// EnableAuthPage serves /auth, a MusicKit JS page used once to obtain
	// a Music-User-Token. Leave off in production.
	EnableAuthPage bool
}

func Load() (*Config, error) {
	c := &Config{
		Port:                 getenv("PORT", "8080"),
		ProjectID:            os.Getenv("GOOGLE_CLOUD_PROJECT"),
		BeatportClientID:     os.Getenv("BEATPORT_CLIENT_ID"),
		BeatportClientSecret: os.Getenv("BEATPORT_CLIENT_SECRET"),
		BeatportBaseURL:      getenv("BEATPORT_BASE_URL", "https://api.beatport.com/v4"),
		AppleTeamID:          os.Getenv("APPLE_TEAM_ID"),
		AppleKeyID:           os.Getenv("APPLE_KEY_ID"),
		ApplePrivateKeyPEM:   os.Getenv("APPLE_PRIVATE_KEY"),
		AppleMusicUserToken:  os.Getenv("APPLE_MUSIC_USER_TOKEN"),
		AppleStorefront:      getenv("APPLE_STOREFRONT", "us"),
		PlaylistPrefix:       getenv("PLAYLIST_PREFIX", "Beatport Top 100"),
		Mode:                 SyncMode(getenv("SYNC_MODE", string(ModeAppend))),
		EnableAuthPage:       os.Getenv("ENABLE_AUTH_PAGE") == "true",
	}

	charts, err := ParseCharts(getenv("BEATPORT_CHARTS", "0:Global"))
	if err != nil {
		return nil, err
	}
	c.Charts = charts

	if c.Mode != ModeAppend && c.Mode != ModeSnapshot {
		return nil, fmt.Errorf("SYNC_MODE must be %q or %q, got %q", ModeAppend, ModeSnapshot, c.Mode)
	}

	var missing []string
	for k, v := range map[string]string{
		"BEATPORT_CLIENT_ID":     c.BeatportClientID,
		"BEATPORT_CLIENT_SECRET": c.BeatportClientSecret,
		"APPLE_TEAM_ID":          c.AppleTeamID,
		"APPLE_KEY_ID":           c.AppleKeyID,
		"APPLE_PRIVATE_KEY":      c.ApplePrivateKeyPEM,
	} {
		if v == "" {
			missing = append(missing, k)
		}
	}
	if len(missing) > 0 {
		return nil, fmt.Errorf("missing required env vars: %s", strings.Join(missing, ", "))
	}
	return c, nil
}

// ParseCharts parses "6:Techno (Peak Time),5:House,0:Global".
func ParseCharts(s string) ([]Chart, error) {
	var out []Chart
	for _, part := range strings.Split(s, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		idStr, name, ok := strings.Cut(part, ":")
		if !ok || strings.TrimSpace(name) == "" {
			return nil, fmt.Errorf("BEATPORT_CHARTS entry %q must be <genreID>:<name>", part)
		}
		id, err := strconv.Atoi(strings.TrimSpace(idStr))
		if err != nil || id < 0 {
			return nil, fmt.Errorf("BEATPORT_CHARTS entry %q has invalid genre id", part)
		}
		out = append(out, Chart{GenreID: id, Name: strings.TrimSpace(name)})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("BEATPORT_CHARTS is empty")
	}
	return out, nil
}

func getenv(k, def string) string {
	if v := os.Getenv(k); v != "" {
		return v
	}
	return def
}
