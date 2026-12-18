package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/waustinlynn/homeautomation/internal/connect"
)

// ConnectService defines the local Spotify Connect daemon and audio stream operations.
type ConnectService interface {
	Status(ctx context.Context) connect.Status
	IsReady(ctx context.Context) bool
	Queue(ctx context.Context) (connect.Queue, error)
	StartPairing(ctx context.Context) (connect.DeviceAuth, error)
	CancelPairing(ctx context.Context) (connect.Status, error)
	Disconnect(ctx context.Context) (connect.Status, error)
	Play(ctx context.Context, uri, skipToURI string, shuffle bool) error
	AddToQueue(ctx context.Context, uri string) error
	Pause(ctx context.Context) error
	Resume(ctx context.Context) error
	PlayPause(ctx context.Context) error
	Next(ctx context.Context) error
	Prev(ctx context.Context) error
	Seek(ctx context.Context, positionMs int64) error
	SetShuffle(ctx context.Context, enabled bool) error
	SetRepeatContext(ctx context.Context, enabled bool) error
	SetRepeatTrack(ctx context.Context, enabled bool) error
	TargetSpeakerID() string
	SetTargetSpeakerID(id string)
	StreamURLOverride() string
	ServeStream(w http.ResponseWriter, r *http.Request)
}

type connectControlRequest struct {
	Action    string `json:"action"`
	SpeakerID string `json:"speaker_id,omitempty"`
}

type connectSeekRequest struct {
	PositionMs *int64 `json:"position_ms"`
}

type connectModeRequest struct {
	Shuffle       *bool `json:"shuffle"`
	RepeatContext *bool `json:"repeat_context"`
	RepeatTrack   *bool `json:"repeat_track"`
}

type connectTransferRequest struct {
	SpeakerID string `json:"speaker_id"`
}

func registerConnectRoutes(mux *http.ServeMux, connectSvc ConnectService, sonosSvc SonosService, logger *slog.Logger) {
	streamHandler := func(w http.ResponseWriter, r *http.Request) {
		if connectSvc == nil {
			http.Error(w, "spotify stream is unavailable", http.StatusServiceUnavailable)
			return
		}
		connectSvc.ServeStream(w, r)
	}
	mux.HandleFunc("GET /stream/spotify.mp3", streamHandler)
	mux.HandleFunc("HEAD /stream/spotify.mp3", streamHandler)

	requireConnect := func(w http.ResponseWriter) bool {
		if connectSvc != nil {
			return true
		}
		writeJSON(w, http.StatusServiceUnavailable, apiErrorResponse{Error: "spotify connect service is unavailable"}, logger)
		return false
	}

	mux.HandleFunc("GET /api/spotify/connect/status", func(w http.ResponseWriter, r *http.Request) {
		if connectSvc == nil {
			writeJSON(w, http.StatusOK, connect.Status{
				Enabled: false,
				Message: "Spotify Connect is unavailable.",
			}, logger)
			return
		}
		writeJSON(w, http.StatusOK, connectSvc.Status(r.Context()), logger)
	})

	mux.HandleFunc("GET /api/spotify/connect/queue", func(w http.ResponseWriter, r *http.Request) {
		if !requireConnect(w) {
			return
		}
		q, err := connectSvc.Queue(r.Context())
		if err != nil {
			writeConnectError(w, logger, err)
			return
		}
		if q.PrevTracks == nil {
			q.PrevTracks = []connect.QueueEntry{}
		}
		if q.NextTracks == nil {
			q.NextTracks = []connect.QueueEntry{}
		}
		writeJSON(w, http.StatusOK, q, logger)
	})

	mux.HandleFunc("POST /api/spotify/connect/pair", func(w http.ResponseWriter, r *http.Request) {
		if !requireConnect(w) {
			return
		}
		auth, err := connectSvc.StartPairing(r.Context())
		if err != nil {
			writeConnectError(w, logger, err)
			return
		}
		writeJSON(w, http.StatusOK, auth, logger)
	})

	mux.HandleFunc("POST /api/spotify/connect/cancel-pair", func(w http.ResponseWriter, r *http.Request) {
		if !requireConnect(w) {
			return
		}
		st, err := connectSvc.CancelPairing(r.Context())
		if err != nil {
			writeConnectError(w, logger, err)
			return
		}
		writeJSON(w, http.StatusOK, st, logger)
	})

	mux.HandleFunc("POST /api/spotify/connect/disconnect", func(w http.ResponseWriter, r *http.Request) {
		if !requireConnect(w) {
			return
		}
		st, err := connectSvc.Disconnect(r.Context())
		if err != nil {
			writeConnectError(w, logger, err)
			return
		}
		writeJSON(w, http.StatusOK, st, logger)
	})

	mux.HandleFunc("POST /api/spotify/connect/control", func(w http.ResponseWriter, r *http.Request) {
		if !requireConnect(w) {
			return
		}
		var req connectControlRequest
		if !decodeJSONBody(w, r, &req, logger) {
			return
		}
		if err := handleConnectControl(r.Context(), connectSvc, sonosSvc, req.Action, req.SpeakerID, logger); err != nil {
			if errors.Is(err, errBadConnectControl) {
				writeJSON(w, http.StatusBadRequest, apiErrorResponse{Error: err.Error()}, logger)
				return
			}
			writeConnectError(w, logger, err)
			return
		}
		writeJSON(w, http.StatusOK, statusOKResponse{Status: "ok"}, logger)
	})

	mux.HandleFunc("POST /api/spotify/connect/seek", func(w http.ResponseWriter, r *http.Request) {
		if !requireConnect(w) {
			return
		}
		var req connectSeekRequest
		if !decodeJSONBody(w, r, &req, logger) {
			return
		}
		if req.PositionMs == nil {
			writeJSON(w, http.StatusBadRequest, apiErrorResponse{Error: "position_ms is required"}, logger)
			return
		}
		if err := connectSvc.Seek(r.Context(), *req.PositionMs); err != nil {
			writeConnectError(w, logger, err)
			return
		}
		writeJSON(w, http.StatusOK, statusOKResponse{Status: "ok"}, logger)
	})

	mux.HandleFunc("POST /api/spotify/connect/mode", func(w http.ResponseWriter, r *http.Request) {
		if !requireConnect(w) {
			return
		}
		var req connectModeRequest
		if !decodeJSONBody(w, r, &req, logger) {
			return
		}
		if req.Shuffle == nil && req.RepeatContext == nil && req.RepeatTrack == nil {
			writeJSON(w, http.StatusBadRequest, apiErrorResponse{Error: "at least one mode flag is required"}, logger)
			return
		}
		if req.Shuffle != nil {
			if err := connectSvc.SetShuffle(r.Context(), *req.Shuffle); err != nil {
				writeConnectError(w, logger, err)
				return
			}
		}
		if req.RepeatContext != nil && *req.RepeatContext && req.RepeatTrack == nil {
			_ = connectSvc.SetRepeatTrack(r.Context(), false)
		}
		if req.RepeatTrack != nil && *req.RepeatTrack && req.RepeatContext == nil {
			_ = connectSvc.SetRepeatContext(r.Context(), false)
		}
		if req.RepeatContext != nil {
			if err := connectSvc.SetRepeatContext(r.Context(), *req.RepeatContext); err != nil {
				writeConnectError(w, logger, err)
				return
			}
		}
		if req.RepeatTrack != nil {
			if err := connectSvc.SetRepeatTrack(r.Context(), *req.RepeatTrack); err != nil {
				writeConnectError(w, logger, err)
				return
			}
		}
		writeJSON(w, http.StatusOK, statusOKResponse{Status: "ok"}, logger)
	})

	mux.HandleFunc("POST /api/spotify/connect/transfer", func(w http.ResponseWriter, r *http.Request) {
		if !requireConnect(w) {
			return
		}
		if sonosSvc == nil {
			writeJSON(w, http.StatusServiceUnavailable, apiErrorResponse{Error: "sonos service is unavailable"}, logger)
			return
		}
		var req connectTransferRequest
		if !decodeJSONBody(w, r, &req, logger) {
			return
		}
		if strings.TrimSpace(req.SpeakerID) == "" {
			writeJSON(w, http.StatusBadRequest, apiErrorResponse{Error: "speaker_id is required"}, logger)
			return
		}
		if _, err := tuneSonosToConnectStream(r.Context(), sonosSvc, connectSvc, req.SpeakerID, logger); err != nil {
			writeSonosError(w, logger, err)
			return
		}
		writeJSON(w, http.StatusOK, statusOKResponse{Status: "ok"}, logger)
	})
}

var errBadConnectControl = errors.New("action must be play, pause, playpause, stop, next, or previous")

func handleConnectControl(ctx context.Context, connectSvc ConnectService, sonosSvc SonosService, action, speakerID string, logger *slog.Logger) error {
	act := strings.ToLower(strings.TrimSpace(action))
	targetID := strings.TrimSpace(speakerID)
	if targetID == "" {
		targetID = connectSvc.TargetSpeakerID()
	}

	if act == "playpause" {
		if connectSvc.Status(ctx).Paused {
			act = "play"
		} else {
			act = "pause"
		}
	}

	switch act {
	case "play":
		if err := connectSvc.Resume(ctx); err != nil {
			return err
		}
		if targetID != "" && sonosSvc != nil {
			if _, err := tuneSonosToConnectStream(ctx, sonosSvc, connectSvc, targetID, logger); err != nil {
				logger.Warn("failed tuning sonos speaker on connect resume", "speaker_id", targetID, "error", err)
			}
		}
		return nil
	case "pause":
		if err := connectSvc.Pause(ctx); err != nil {
			return err
		}
		if targetID != "" && sonosSvc != nil {
			if err := sonosSvc.ControlPlayback(ctx, targetID, "pause"); err != nil {
				logger.Warn("failed pausing sonos target on connect pause", "speaker_id", targetID, "error", err)
			}
		}
		return nil
	case "stop":
		if err := connectSvc.Pause(ctx); err != nil {
			return err
		}
		if targetID != "" && sonosSvc != nil {
			if err := sonosSvc.ControlPlayback(ctx, targetID, "stop"); err != nil {
				logger.Warn("failed stopping sonos target on connect stop", "speaker_id", targetID, "error", err)
			}
		}
		connectSvc.SetTargetSpeakerID("")
		return nil
	case "next":
		return connectSvc.Next(ctx)
	case "prev", "previous":
		return connectSvc.Prev(ctx)
	default:
		return errBadConnectControl
	}
}

func tuneSonosToConnectStream(ctx context.Context, sonosSvc SonosService, connectSvc ConnectService, speakerID string, logger *slog.Logger) (string, error) {
	prevTarget := connectSvc.TargetSpeakerID()
	coordID, err := sonosSvc.PlayStream(ctx, speakerID, connectSvc.StreamURLOverride(), "Spotify")
	if err != nil {
		return "", err
	}
	if prevTarget != "" && prevTarget != coordID {
		if stopErr := sonosSvc.ControlPlayback(ctx, prevTarget, "stop"); stopErr != nil {
			logger.Warn("failed stopping previous connect target speaker", "speaker_id", prevTarget, "error", stopErr)
		}
	}
	connectSvc.SetTargetSpeakerID(coordID)
	return coordID, nil
}

func writeConnectError(w http.ResponseWriter, logger *slog.Logger, err error) {
	status := http.StatusBadGateway
	switch {
	case errors.Is(err, connect.ErrUnavailable):
		status = http.StatusServiceUnavailable
	case errors.Is(err, connect.ErrNotAuthenticated):
		status = http.StatusUnauthorized
	case errors.Is(err, connect.ErrInvalidArgument):
		status = http.StatusBadRequest
	}
	logger.Warn("spotify connect request failed", "status", status, "error", err)
	writeJSON(w, status, apiErrorResponse{Error: err.Error()}, logger)
}
