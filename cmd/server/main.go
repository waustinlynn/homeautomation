package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/waustinlynn/homeautomation/internal/server"
	"github.com/waustinlynn/homeautomation/internal/sonos"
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
	sonosMgr := sonos.NewManager(sonos.Config{
		SeedIPs: seedIPs,
		Logger:  logger,
	})

	addr := net.JoinHostPort(host, port)
	info := server.BuildInfo{
		Version:   version,
		Commit:    commit,
		StartedAt: time.Now(),
		Hostname:  hostname,
	}

	srv := server.NewServer(addr, info, sonosMgr, logger)

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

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
