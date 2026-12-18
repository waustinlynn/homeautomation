package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"

	"github.com/waustinlynn/homeautomation/internal/sonos"
)

// SonosService defines the Sonos control operations exposed via HTTP endpoints.
type SonosService interface {
	GetState(ctx context.Context, forceDiscover bool) (sonos.State, error)
	ListStations(ctx context.Context, forceRefresh bool) ([]sonos.Station, error)
	PlayStation(ctx context.Context, speakerID, stationID string) error
	PlaySpotify(ctx context.Context, speakerID, spotifyURI, title string, queueOnly, shuffle bool) error
	PlaySpotifyTracks(ctx context.Context, speakerID string, tracks []sonos.SpotifyTrack, queueOnly, shuffle bool) error
	PlayStream(ctx context.Context, speakerID, streamURL, title string) (string, error)
	ControlPlayback(ctx context.Context, speakerID, action string) error
	SetPlayMode(ctx context.Context, speakerID, playMode string) error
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
	Engine string `json:"engine,omitempty"`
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

func registerSonosRoutes(mux *http.ServeMux, svc SonosService, connectSvc ConnectService, logger *slog.Logger) {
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
		enrichSonosStateWithConnect(r.Context(), &state, connectSvc)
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
		if connectSvc != nil && isConnectActiveForSpeaker(r.Context(), svc, connectSvc, req.SpeakerID) {
			connectSvc.SetTargetSpeakerID("")
			if connectSvc.Status(r.Context()).StreamListeners == 0 {
				_ = connectSvc.Pause(r.Context())
			}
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
		if isConnectActiveForSpeaker(r.Context(), svc, connectSvc, req.SpeakerID) {
			if err := handleConnectControl(r.Context(), connectSvc, svc, req.Action, req.SpeakerID, logger); err != nil {
				if errors.Is(err, errBadConnectControl) {
					writeJSON(w, http.StatusBadRequest, apiErrorResponse{Error: err.Error()}, logger)
					return
				}
				writeConnectError(w, logger, err)
				return
			}
			writeJSON(w, http.StatusOK, statusOKResponse{Status: "ok"}, logger)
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
		if isConnectActiveForSpeaker(r.Context(), svc, connectSvc, req.SpeakerID) {
			if err := applySonosPlayModeToConnect(r.Context(), connectSvc, req.PlayMode); err != nil {
				if errors.Is(err, sonos.ErrInvalidArgument) {
					writeSonosError(w, logger, err)
					return
				}
				writeConnectError(w, logger, err)
				return
			}
			writeJSON(w, http.StatusOK, statusOKResponse{Status: "ok"}, logger)
			return
		}
		if err := svc.SetPlayMode(r.Context(), req.SpeakerID, req.PlayMode); err != nil {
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
	case errors.Is(err, sonos.ErrInvalidArgument):
		status = http.StatusBadRequest
	case errors.Is(err, sonos.ErrSpeakerNotFound), errors.Is(err, sonos.ErrStationNotFound):
		status = http.StatusNotFound
	case errors.Is(err, sonos.ErrNoSpeakersFound):
		status = http.StatusServiceUnavailable
	default:
		var soapErr *sonos.SOAPError
		if errors.As(err, &soapErr) {
			if soapErr.UPnPErrorCode == "712" {
				status = http.StatusBadRequest
				msg = "shuffle/repeat is not supported for the current playback source"
			} else {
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

func isConnectStreamURI(uri string) bool {
	return strings.Contains(strings.ToLower(uri), "/stream/spotify.mp3")
}

func enrichSonosStateWithConnect(ctx context.Context, state *sonos.State, connectSvc ConnectService) {
	if connectSvc == nil || state == nil || len(state.Groups) == 0 {
		return
	}
	hasStream := false
	for _, g := range state.Groups {
		if isConnectStreamURI(g.CurrentURI) {
			hasStream = true
			break
		}
	}
	if !hasStream {
		return
	}

	st := connectSvc.Status(ctx)
	if !st.Authenticated || st.Track == nil {
		return
	}

	nowPlaying := st.Track.Name
	if len(st.Track.ArtistNames) > 0 {
		artists := strings.Join(st.Track.ArtistNames, ", ")
		if nowPlaying != "" {
			nowPlaying += " \u2014 " + artists
		} else {
			nowPlaying = artists
		}
	}
	playMode := connectToSonosPlayMode(st.ShuffleContext, st.RepeatContext, st.RepeatTrack)
	pbState := ""
	if st.Paused {
		pbState = "PAUSED_PLAYBACK"
	} else if !st.Stopped {
		pbState = "PLAYING"
	}

	memberUpdate := make(map[string]bool)
	for i := range state.Groups {
		if !isConnectStreamURI(state.Groups[i].CurrentURI) {
			continue
		}
		if nowPlaying != "" {
			state.Groups[i].NowPlaying = nowPlaying
		}
		if pbState != "" {
			state.Groups[i].PlaybackState = pbState
		}
		state.Groups[i].PlayMode = playMode
		memberUpdate[state.Groups[i].CoordinatorID] = true
		for j := range state.Groups[i].Members {
			if nowPlaying != "" {
				state.Groups[i].Members[j].NowPlaying = nowPlaying
			}
			if pbState != "" {
				state.Groups[i].Members[j].PlaybackState = pbState
			}
			state.Groups[i].Members[j].PlayMode = playMode
			memberUpdate[state.Groups[i].Members[j].ID] = true
		}
	}
	for i := range state.Speakers {
		if memberUpdate[state.Speakers[i].ID] || memberUpdate[state.Speakers[i].CoordinatorID] {
			if nowPlaying != "" {
				state.Speakers[i].NowPlaying = nowPlaying
			}
			if pbState != "" {
				state.Speakers[i].PlaybackState = pbState
			}
			state.Speakers[i].PlayMode = playMode
		}
	}
}

func connectToSonosPlayMode(shuffle, repeatContext, repeatTrack bool) string {
	switch {
	case shuffle && repeatTrack:
		return "SHUFFLE_REPEAT_ONE"
	case shuffle && repeatContext:
		return "SHUFFLE"
	case shuffle:
		return "SHUFFLE_NOREPEAT"
	case repeatTrack:
		return "REPEAT_ONE"
	case repeatContext:
		return "REPEAT_ALL"
	default:
		return "NORMAL"
	}
}

func isConnectActiveForSpeaker(ctx context.Context, svc SonosService, connectSvc ConnectService, speakerID string) bool {
	if connectSvc == nil || !connectSvc.IsReady(ctx) {
		return false
	}
	cleanID := strings.TrimSpace(speakerID)
	if cleanID == "" {
		return false
	}
	targetID := connectSvc.TargetSpeakerID()
	if targetID != "" && cleanID == targetID {
		return true
	}
	if svc == nil {
		return false
	}
	st, err := svc.GetState(ctx, false)
	if err != nil {
		return false
	}
	for _, g := range st.Groups {
		belongs := g.CoordinatorID == cleanID
		if !belongs {
			for _, m := range g.Members {
				if m.ID == cleanID {
					belongs = true
					break
				}
			}
		}
		if belongs {
			return (targetID != "" && g.CoordinatorID == targetID) || isConnectStreamURI(g.CurrentURI)
		}
	}
	return false
}

func applySonosPlayModeToConnect(ctx context.Context, connectSvc ConnectService, playMode string) error {
	var shuffle, repeatContext, repeatTrack bool
	switch strings.ToUpper(strings.TrimSpace(playMode)) {
	case "NORMAL":
	case "REPEAT_ALL":
		repeatContext = true
	case "REPEAT_ONE":
		repeatTrack = true
	case "SHUFFLE_NOREPEAT":
		shuffle = true
	case "SHUFFLE":
		shuffle = true
		repeatContext = true
	case "SHUFFLE_REPEAT_ONE":
		shuffle = true
		repeatTrack = true
	default:
		return sonos.ErrInvalidArgument
	}
	if err := connectSvc.SetShuffle(ctx, shuffle); err != nil {
		return err
	}
	if err := connectSvc.SetRepeatContext(ctx, repeatContext); err != nil {
		return err
	}
	return connectSvc.SetRepeatTrack(ctx, repeatTrack)
}
