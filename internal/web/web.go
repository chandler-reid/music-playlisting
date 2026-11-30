// Package web exposes the HTTP endpoints served by Cloud Run.
package web

import (
	"context"
	"encoding/json"
	"html/template"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/chandlerreid/music-playlisting/internal/applemusic"
	"github.com/chandlerreid/music-playlisting/internal/config"
	"github.com/chandlerreid/music-playlisting/internal/syncer"
)

type Server struct {
	Syncer         *syncer.Syncer
	Charts         []config.Chart
	Tokens         *applemusic.TokenSource
	EnableAuthPage bool
	Log            *slog.Logger

	mu sync.Mutex // one sync at a time per instance
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.Write([]byte("ok")) })
	// Cloud Run is deployed with --no-allow-unauthenticated; Cloud Scheduler
	// calls this with an OIDC token for a service account that has
	// roles/run.invoker. Cloud Run's IAM check happens before this handler runs.
	mux.HandleFunc("POST /sync", s.handleSync)
	if s.EnableAuthPage {
		mux.HandleFunc("GET /auth", s.handleAuth)
	}
	return mux
}

func (s *Server) handleSync(w http.ResponseWriter, r *http.Request) {
	if !s.mu.TryLock() {
		http.Error(w, "sync already running", http.StatusConflict)
		return
	}
	defer s.mu.Unlock()

	ctx, cancel := context.WithTimeout(r.Context(), 14*time.Minute)
	defer cancel()

	results, err := s.Syncer.SyncAll(ctx, s.Charts)
	resp := map[string]any{"results": results}
	code := http.StatusOK
	if err != nil {
		resp["error"] = err.Error()
		// A non-2xx tells Cloud Scheduler to retry and shows up in alerting.
		code = http.StatusInternalServerError
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	json.NewEncoder(w).Encode(resp)
}

// handleAuth serves a MusicKit JS page that signs in to Apple Music and shows
// the resulting Music-User-Token, which you then store in Secret Manager.
// Run it locally (http://localhost:8080/auth); it embeds a developer token.
func (s *Server) handleAuth(w http.ResponseWriter, _ *http.Request) {
	tok, err := s.Tokens.Token()
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	authTmpl.Execute(w, map[string]string{"DeveloperToken": tok})
}

var authTmpl = template.Must(template.New("auth").Parse(`<!doctype html>
<html><head><meta charset="utf-8"><title>Apple Music authorization</title>
<script src="https://js-cdn.music.apple.com/musickit/v3/musickit.js" data-web-components async></script>
<style>body{font:16px system-ui;max-width:42rem;margin:3rem auto;padding:0 1rem}textarea{width:100%;height:8rem;font:12px monospace}</style>
</head><body>
<h1>Authorize music-playlisting</h1>
<p>Sign in with the Apple ID whose library should receive the playlists. Then store the token below as the <code>apple-music-user-token</code> secret.</p>
<button id="go" disabled>Sign in with Apple Music</button>
<p><textarea id="out" readonly placeholder="Music-User-Token appears here"></textarea></p>
<script>
document.addEventListener('musickitloaded', async () => {
  const music = await MusicKit.configure({
    developerToken: {{.DeveloperToken}},
    app: { name: 'music-playlisting', build: '1.0.0' },
  });
  const btn = document.getElementById('go');
  btn.disabled = false;
  btn.onclick = async () => {
    document.getElementById('out').value = await music.authorize();
  };
});
</script>
</body></html>`))
