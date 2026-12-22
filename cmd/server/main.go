package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/waustinlynn/homeautomation/internal/bluetooth"
	"github.com/waustinlynn/homeautomation/internal/server"
	"github.com/waustinlynn/homeautomation/internal/sonos"
	"github.com/waustinlynn/homeautomation/internal/spotify"
)

var (
	version = "dev"
	commit  = "none"
)

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stdout, nil))

	host := os.Getenv("HOST")
	if host == "" {
		host = "0.0.0.0"
	}
	port := os.Getenv("PORT")
	if port == "" {
		port = "8080"
	}

	hostname, err := os.Hostname()
	if err != nil || hostname == "" {
		hostname = "unknown"
	}

	var seedIPs []string
	for _, raw := range strings.Split(os.Getenv("SONOS_SPEAKER_IPS"), ",") {
		if trimmed := strings.TrimSpace(raw); trimmed != "" {
			seedIPs = append(seedIPs, trimmed)
		}
	}
	sonosSpotifySID := parseOptionalIntEnv("SONOS_SPOTIFY_SID", logger)
	sonosSpotifySN := parseOptionalIntEnv("SONOS_SPOTIFY_SN", logger)

	tokenFile := strings.TrimSpace(os.Getenv("SPOTIFY_TOKEN_FILE"))
	if tokenFile == "" {
		tokenFile = ".spotify-token.json"
	}
	queueStateFile := strings.TrimSpace(os.Getenv("QUEUE_STATE_FILE"))
	if queueStateFile == "" {
		dir := filepath.Dir(tokenFile)
		if dir != "" && dir != "." {
			queueStateFile = filepath.Join(dir, "sonos-queues.json")
		} else {
			queueStateFile = ".sonos-queues.json"
		}
	}

	sonosMgr := sonos.NewManager(sonos.Config{
		SeedIPs:        seedIPs,
		SpotifySID:     sonosSpotifySID,
		SpotifySN:      sonosSpotifySN,
		QueueStateFile: queueStateFile,
		Logger:         logger,
	})

	redirectURI := strings.TrimSpace(os.Getenv("SPOTIFY_REDIRECT_URI"))
	if redirectURI == "" {
		redirectURI = "http://127.0.0.1:" + port + "/api/spotify/callback"
	}
	spotifyClient := spotify.NewClient(spotify.Config{
		ClientID:     os.Getenv("SPOTIFY_CLIENT_ID"),
		ClientSecret: os.Getenv("SPOTIFY_CLIENT_SECRET"),
		RedirectURI:  redirectURI,
		RefreshToken: os.Getenv("SPOTIFY_REFRESH_TOKEN"),
		TokenFile:    tokenFile,
		RecentFile:   strings.TrimSpace(os.Getenv("SPOTIFY_RECENT_FILE")),
		Logger:       logger,
	})

	btClient := bluetooth.NewClient(bluetooth.Config{
		SocketPath: strings.TrimSpace(os.Getenv("BT_BRIDGE_SOCKET")),
		Logger:     logger,
	})

	addr := net.JoinHostPort(host, port)
	info := server.BuildInfo{
		Version:   version,
		Commit:    commit,
		StartedAt: time.Now(),
		Hostname:  hostname,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	sonosMgr.Start(ctx)
	defer sonosMgr.Close()

	srv := server.NewServer(addr, info, sonosMgr, spotifyClient, btClient, logger)

	errCh := make(chan error, 1)
	go func() {
		logger.Info("starting http server", "addr", addr, "version", version, "commit", commit)
		if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			errCh <- err
			return
		}
		errCh <- nil
	}()

	select {
	case err := <-errCh:
		if err != nil {
			logger.Error("server exited with error", "error", err)
			os.Exit(1)
		}
	case <-ctx.Done():
		logger.Info("shutting down server")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := srv.Shutdown(shutdownCtx); err != nil {
			logger.Error("graceful shutdown failed", "error", err)
			os.Exit(1)
		}
		if err := <-errCh; err != nil {
			logger.Error("server exited with error", "error", err)
			os.Exit(1)
		}
		logger.Info("server stopped")
	}
}

func parseOptionalIntEnv(name string, logger *slog.Logger) int {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return 0
	}
	v, err := strconv.Atoi(raw)
	if err != nil || v < 0 {
		logger.Warn("ignoring invalid integer env var", "name", name, "value", raw)
		return 0
	}
	return v
}
