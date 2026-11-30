// Command server runs the music-playlisting service.
//
//	server          serve HTTP on $PORT (Cloud Run)
//	server -once    run one sync, print results, and exit (local testing)
//
// Set STORE=memory to run without Firestore.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/chandlerreid/music-playlisting/internal/applemusic"
	"github.com/chandlerreid/music-playlisting/internal/beatport"
	"github.com/chandlerreid/music-playlisting/internal/config"
	"github.com/chandlerreid/music-playlisting/internal/store"
	"github.com/chandlerreid/music-playlisting/internal/syncer"
	"github.com/chandlerreid/music-playlisting/internal/web"
)

func main() {
	once := flag.Bool("once", false, "run a single sync and exit")
	flag.Parse()

	// JSON logs to stdout are parsed by Cloud Logging. Rename "msg" to
	// "message" and "level" to "severity" so it picks them up.
	log := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		ReplaceAttr: func(_ []string, a slog.Attr) slog.Attr {
			switch a.Key {
			case slog.MessageKey:
				a.Key = "message"
			case slog.LevelKey:
				a.Key = "severity"
			}
			return a
		},
	}))

	if err := run(*once, log); err != nil {
		log.Error("fatal", "err", err)
		os.Exit(1)
	}
}

func run(once bool, log *slog.Logger) error {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	cfg, err := config.Load()
	if err != nil {
		return err
	}

	tokens, err := applemusic.NewTokenSource(cfg.AppleTeamID, cfg.AppleKeyID, cfg.ApplePrivateKeyPEM)
	if err != nil {
		return err
	}

	var st store.Store
	if os.Getenv("STORE") == "memory" {
		st = store.NewMemory()
	} else {
		fs, err := store.NewFirestore(ctx, cfg.ProjectID)
		if err != nil {
			return err
		}
		defer fs.Close()
		st = fs
	}

	sy := &syncer.Syncer{
		Charts: beatport.New(context.Background(), cfg.BeatportBaseURL, cfg.BeatportClientID, cfg.BeatportClientSecret),
		Music:  applemusic.New(tokens, cfg.AppleMusicUserToken, cfg.AppleStorefront),
		Store:  st,
		Mode:   cfg.Mode,
		Prefix: cfg.PlaylistPrefix,
		Now:    time.Now,
		Log:    log,
	}

	if once {
		results, err := sy.SyncAll(ctx, cfg.Charts)
		enc := json.NewEncoder(os.Stdout)
		enc.SetIndent("", "  ")
		enc.Encode(results)
		return err
	}

	srv := &http.Server{
		Addr: ":" + cfg.Port,
		Handler: (&web.Server{
			Syncer: sy, Charts: cfg.Charts, Tokens: tokens,
			EnableAuthPage: cfg.EnableAuthPage, Log: log,
		}).Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		srv.Shutdown(shutdown)
	}()
	log.Info("listening", "port", cfg.Port, "mode", cfg.Mode, "charts", len(cfg.Charts))
	if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
