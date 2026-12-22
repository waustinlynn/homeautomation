package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/waustinlynn/homeautomation/internal/queue"
	"github.com/waustinlynn/homeautomation/internal/sonos"
)

// SonosService defines the Sonos control operations exposed via HTTP endpoints.
type SonosService interface {
	GetState(ctx context.Context, forceDiscover bool) (sonos.State, error)
	ListStations(ctx context.Context, forceRefresh bool) ([]sonos.Station, error)
	PlayStation(ctx context.Context, speakerID, stationID string) error
	PlaySpotify(ctx context.Context, speakerID, spotifyURI, title string, queueOnly, shuffle bool) error
	PlaySpotifyTracks(ctx context.Context, speakerID string, tracks []sonos.SpotifyTrack, queueOnly, shuffle bool) (int, error)
	EnqueueSpotifyTracksNext(ctx context.Context, speakerID string, tracks []sonos.SpotifyTrack) (int, error)
	ControlPlayback(ctx context.Context, speakerID, action string) error
	SetPlayMode(ctx context.Context, speakerID, playMode string) error
	Seek(ctx context.Context, speakerID string, positionMs int64) error
	GetQueue(ctx context.Context, speakerID string) (sonos.Queue, error)
	PlayQueueTrack(ctx context.Context, speakerID string, position int) error
	RemoveQueueTrack(ctx context.Context, speakerID string, position int) error
	MoveQueueTrack(ctx context.Context, speakerID string, fromPos, toPos int) error
	ClearQueue(ctx context.Context, speakerID string) error
	SetVolume(ctx context.Context, speakerID string, volume int) error
	JoinGroup(ctx context.Context, speakerID, targetID string) (sonos.State, error)
	Ungroup(ctx context.Context, speakerID string) (sonos.State, error)
	SetGroup(ctx context.Context, coordinatorID string, memberIDs []string) (sonos.State, error)
}

type apiErrorResponse struct {
	Error string `json:"error"`
}

type stationsResponse struct {
	Stations []sonos.Station `json:"stations"`
	Message  string          `json:"message,omitempty"`
}

type statusOKResponse struct {
	Status string `json:"status"`
	Count  int    `json:"count,omitempty"`
}

type playStationRequest struct {
	SpeakerID string `json:"speaker_id"`
	StationID string `json:"station_id"`
}

type playbackRequest struct {
	SpeakerID string `json:"speaker_id"`
	Action    string `json:"action"`
}

type playModeRequest struct {
	SpeakerID string `json:"speaker_id"`
	PlayMode  string `json:"play_mode"`
}

type volumeRequest struct {
	SpeakerID string `json:"speaker_id"`
	Volume    *int   `json:"volume"`
}

type joinGroupRequest struct {
	SpeakerID     string `json:"speaker_id"`
	CoordinatorID string `json:"coordinator_id"`
}

type ungroupRequest struct {
	SpeakerID string `json:"speaker_id"`
}

type setGroupRequest struct {
	CoordinatorID string   `json:"coordinator_id"`
	MemberIDs     []string `json:"member_ids"`
}

type sonosSeekRequest struct {
	SpeakerID  string `json:"speaker_id"`
	PositionMs *int64 `json:"position_ms"`
}

type sonosQueuePositionRequest struct {
	SpeakerID string `json:"speaker_id"`
	Position  *int   `json:"position"`
}

type sonosQueueMoveRequest struct {
	SpeakerID    string `json:"speaker_id"`
	FromPosition *int   `json:"from_position"`
	ToPosition   *int   `json:"to_position"`
}

type sonosQueueClearRequest struct {
	SpeakerID string `json:"speaker_id"`
}

func registerSonosRoutes(mux *http.ServeMux, svc SonosService, logger *slog.Logger) {
	requireSvc := func(w http.ResponseWriter) bool {
		if svc != nil {
			return true
		}
		writeJSON(w, http.StatusServiceUnavailable, apiErrorResponse{Error: "sonos service is unavailable"}, logger)
		return false
	}

	mux.HandleFunc("GET /api/sonos/state", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		force := r.URL.Query().Get("refresh") == "1"
		state, err := svc.GetState(r.Context(), force)
		if errors.Is(err, sonos.ErrNoSpeakersFound) {
			writeJSON(w, http.StatusOK, sonos.State{
				Speakers: []sonos.Speaker{},
				Groups:   []sonos.Group{},
				Message:  "No Sonos speakers found on the local network.",
			}, logger)
			return
		}
		if err != nil {
			writeSonosError(w, logger, err)
			return
		}
		if state.Speakers == nil {
			state.Speakers = []sonos.Speaker{}
		}
		if state.Groups == nil {
			state.Groups = []sonos.Group{}
		}
		writeJSON(w, http.StatusOK, state, logger)
	})

	mux.HandleFunc("GET /api/sonos/stations", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		force := r.URL.Query().Get("refresh") == "1"
		stations, err := svc.ListStations(r.Context(), force)
		if errors.Is(err, sonos.ErrNoSpeakersFound) {
			writeJSON(w, http.StatusOK, stationsResponse{
				Stations: []sonos.Station{},
				Message:  "No Sonos speakers found on the local network.",
			}, logger)
			return
		}
		if err != nil {
			writeSonosError(w, logger, err)
			return
		}
		if stations == nil {
			stations = []sonos.Station{}
		}
		writeJSON(w, http.StatusOK, stationsResponse{Stations: stations}, logger)
	})

	mux.HandleFunc("POST /api/sonos/play-station", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		var req playStationRequest
		if !decodeJSONBody(w, r, &req, logger) {
			return
		}
		if err := svc.PlayStation(r.Context(), req.SpeakerID, req.StationID); err != nil {
			writeSonosError(w, logger, err)
			return
		}
		writeJSON(w, http.StatusOK, statusOKResponse{Status: "ok"}, logger)
	})

	mux.HandleFunc("POST /api/sonos/playback", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		var req playbackRequest
		if !decodeJSONBody(w, r, &req, logger) {
			return
		}
		if err := svc.ControlPlayback(r.Context(), req.SpeakerID, req.Action); err != nil {
			writeSonosError(w, logger, err)
			return
		}
		writeJSON(w, http.StatusOK, statusOKResponse{Status: "ok"}, logger)
	})

	mux.HandleFunc("POST /api/sonos/play-mode", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		var req playModeRequest
		if !decodeJSONBody(w, r, &req, logger) {
			return
		}
		if err := svc.SetPlayMode(r.Context(), req.SpeakerID, req.PlayMode); err != nil {
			writeSonosError(w, logger, err)
			return
		}
		writeJSON(w, http.StatusOK, statusOKResponse{Status: "ok"}, logger)
	})

	mux.HandleFunc("POST /api/sonos/seek", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		var req sonosSeekRequest
		if !decodeJSONBody(w, r, &req, logger) {
			return
		}
		if req.PositionMs == nil {
			writeJSON(w, http.StatusBadRequest, apiErrorResponse{Error: "position_ms is required"}, logger)
			return
		}
		if err := svc.Seek(r.Context(), req.SpeakerID, *req.PositionMs); err != nil {
			writeSonosError(w, logger, err)
			return
		}
		writeJSON(w, http.StatusOK, statusOKResponse{Status: "ok"}, logger)
	})

	mux.HandleFunc("GET /api/sonos/queue", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		speakerID := strings.TrimSpace(r.URL.Query().Get("speaker_id"))
		if speakerID == "" {
			writeJSON(w, http.StatusBadRequest, apiErrorResponse{Error: "speaker_id query parameter is required"}, logger)
			return
		}
		queue, err := svc.GetQueue(r.Context(), speakerID)
		if err != nil {
			writeSonosError(w, logger, err)
			return
		}
		if queue.Items == nil {
			queue.Items = []sonos.QueueItem{}
		}
		writeJSON(w, http.StatusOK, queue, logger)
	})

	mux.HandleFunc("POST /api/sonos/queue/play", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		var req sonosQueuePositionRequest
		if !decodeJSONBody(w, r, &req, logger) {
			return
		}
		if req.Position == nil {
			writeJSON(w, http.StatusBadRequest, apiErrorResponse{Error: "position is required"}, logger)
			return
		}
		if err := svc.PlayQueueTrack(r.Context(), req.SpeakerID, *req.Position); err != nil {
			writeSonosError(w, logger, err)
			return
		}
		writeJSON(w, http.StatusOK, statusOKResponse{Status: "ok"}, logger)
	})

	mux.HandleFunc("POST /api/sonos/queue/remove", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		var req sonosQueuePositionRequest
		if !decodeJSONBody(w, r, &req, logger) {
			return
		}
		if req.Position == nil {
			writeJSON(w, http.StatusBadRequest, apiErrorResponse{Error: "position is required"}, logger)
			return
		}
		if err := svc.RemoveQueueTrack(r.Context(), req.SpeakerID, *req.Position); err != nil {
			writeSonosError(w, logger, err)
			return
		}
		writeJSON(w, http.StatusOK, statusOKResponse{Status: "ok"}, logger)
	})

	mux.HandleFunc("POST /api/sonos/queue/move", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		var req sonosQueueMoveRequest
		if !decodeJSONBody(w, r, &req, logger) {
			return
		}
		if req.FromPosition == nil || req.ToPosition == nil {
			writeJSON(w, http.StatusBadRequest, apiErrorResponse{Error: "from_position and to_position are required"}, logger)
			return
		}
		if err := svc.MoveQueueTrack(r.Context(), req.SpeakerID, *req.FromPosition, *req.ToPosition); err != nil {
			writeSonosError(w, logger, err)
			return
		}
		writeJSON(w, http.StatusOK, statusOKResponse{Status: "ok"}, logger)
	})

	mux.HandleFunc("POST /api/sonos/queue/clear", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		var req sonosQueueClearRequest
		if !decodeJSONBody(w, r, &req, logger) {
			return
		}
		if err := svc.ClearQueue(r.Context(), req.SpeakerID); err != nil {
			writeSonosError(w, logger, err)
			return
		}
		writeJSON(w, http.StatusOK, statusOKResponse{Status: "ok"}, logger)
	})

	mux.HandleFunc("POST /api/sonos/volume", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		var req volumeRequest
		if !decodeJSONBody(w, r, &req, logger) {
			return
		}
		if req.Volume == nil {
			writeJSON(w, http.StatusBadRequest, apiErrorResponse{Error: "volume is required"}, logger)
			return
		}
		if err := svc.SetVolume(r.Context(), req.SpeakerID, *req.Volume); err != nil {
			writeSonosError(w, logger, err)
			return
		}
		writeJSON(w, http.StatusOK, statusOKResponse{Status: "ok"}, logger)
	})

	mux.HandleFunc("POST /api/sonos/groups/join", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		var req joinGroupRequest
		if !decodeJSONBody(w, r, &req, logger) {
			return
		}
		state, err := svc.JoinGroup(r.Context(), req.SpeakerID, req.CoordinatorID)
		if err != nil {
			writeSonosError(w, logger, err)
			return
		}
		writeJSON(w, http.StatusOK, state, logger)
	})

	mux.HandleFunc("POST /api/sonos/groups/ungroup", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		var req ungroupRequest
		if !decodeJSONBody(w, r, &req, logger) {
			return
		}
		state, err := svc.Ungroup(r.Context(), req.SpeakerID)
		if err != nil {
			writeSonosError(w, logger, err)
			return
		}
		writeJSON(w, http.StatusOK, state, logger)
	})

	mux.HandleFunc("POST /api/sonos/groups/set", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		var req setGroupRequest
		if !decodeJSONBody(w, r, &req, logger) {
			return
		}
		state, err := svc.SetGroup(r.Context(), req.CoordinatorID, req.MemberIDs)
		if err != nil {
			writeSonosError(w, logger, err)
			return
		}
		writeJSON(w, http.StatusOK, state, logger)
	})
}

func decodeJSONBody(w http.ResponseWriter, r *http.Request, dst any, logger *slog.Logger) bool {
	r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(dst); err != nil {
		writeJSON(w, http.StatusBadRequest, apiErrorResponse{Error: "invalid JSON request body"}, logger)
		return false
	}
	return true
}

func writeSonosError(w http.ResponseWriter, logger *slog.Logger, err error) {
	status := http.StatusBadGateway
	msg := err.Error()
	switch {
	case errors.Is(err, sonos.ErrInvalidArgument), errors.Is(err, queue.ErrInvalidArgument), errors.Is(err, queue.ErrNotManaged), errors.Is(err, queue.ErrEmptyQueue):
		status = http.StatusBadRequest
	case errors.Is(err, sonos.ErrSpeakerNotFound), errors.Is(err, sonos.ErrStationNotFound):
		status = http.StatusNotFound
	case errors.Is(err, sonos.ErrNoSpeakersFound):
		status = http.StatusServiceUnavailable
	default:
		var soapErr *sonos.SOAPError
		if errors.As(err, &soapErr) {
			switch soapErr.UPnPErrorCode {
			case "711":
				status = http.StatusBadRequest
				msg = "seeking is not supported for the current playback source"
			case "712":
				status = http.StatusBadRequest
				msg = "shuffle/repeat is not supported for the current playback source"
			default:
				status = http.StatusBadGateway
			}
		}
	}
	logger.Warn("sonos request failed", "status", status, "error", err)
	writeJSON(w, status, apiErrorResponse{Error: msg}, logger)
}

func writeJSON(w http.ResponseWriter, status int, payload any, logger *slog.Logger) {
	var buf bytes.Buffer
	if err := json.NewEncoder(&buf).Encode(payload); err != nil {
		logger.Error("encode json response", "error", err)
		http.Error(w, "internal server error", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = buf.WriteTo(w)
}
