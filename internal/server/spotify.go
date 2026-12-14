package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strings"

	"github.com/waustinlynn/homeautomation/internal/spotify"
)

// SpotifyService defines the Spotify OAuth, library, and search operations exposed via HTTP.
type SpotifyService interface {
	Status(ctx context.Context) spotify.Status
	StartAuth() (authURL, redirectURI string, err error)
	CompleteCallback(ctx context.Context, code, state string) (spotify.Status, error)
	CompleteFromURL(ctx context.Context, rawURL string) (spotify.Status, error)
	Disconnect() spotify.Status
	ListPlaylists(ctx context.Context, forceRefresh bool) ([]spotify.Item, error)
	Search(ctx context.Context, query, itemType string) ([]spotify.Item, error)
}

type authURLResponse struct {
	AuthURL     string `json:"auth_url"`
	RedirectURI string `json:"redirect_uri"`
}

type spotifyCompleteRequest struct {
	CallbackURL string `json:"callback_url"`
	Code        string `json:"code"`
	State       string `json:"state"`
}

type spotifyItemsResponse struct {
	Items []spotify.Item `json:"items"`
}

type spotifyPlayRequest struct {
	SpeakerID string `json:"speaker_id"`
	URI       string `json:"uri"`
	Title     string `json:"title"`
	Mode      string `json:"mode"`
}

func registerSpotifyRoutes(mux *http.ServeMux, svc SpotifyService, sonosSvc SonosService, logger *slog.Logger) {
	requireSvc := func(w http.ResponseWriter) bool {
		if svc != nil {
			return true
		}
		writeJSON(w, http.StatusServiceUnavailable, apiErrorResponse{Error: "spotify service is unavailable"}, logger)
		return false
	}

	mux.HandleFunc("GET /api/spotify/status", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		writeJSON(w, http.StatusOK, svc.Status(r.Context()), logger)
	})

	mux.HandleFunc("GET /api/spotify/auth-url", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		authURL, redirectURI, err := svc.StartAuth()
		if err != nil {
			writeSpotifyError(w, logger, err)
			return
		}
		writeJSON(w, http.StatusOK, authURLResponse{
			AuthURL:     authURL,
			RedirectURI: redirectURI,
		}, logger)
	})

	mux.HandleFunc("GET /api/spotify/callback", func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			http.Redirect(w, r, "/?spotify_error="+url.QueryEscape("spotify service is unavailable"), http.StatusFound)
			return
		}
		q := r.URL.Query()
		if oauthErr := strings.TrimSpace(q.Get("error")); oauthErr != "" {
			msg := oauthErr
			if desc := strings.TrimSpace(q.Get("error_description")); desc != "" {
				msg = desc
			}
			http.Redirect(w, r, "/?spotify_error="+url.QueryEscape(msg), http.StatusFound)
			return
		}
		if _, err := svc.CompleteCallback(r.Context(), q.Get("code"), q.Get("state")); err != nil {
			logger.Warn("spotify oauth callback failed", "error", err)
			http.Redirect(w, r, "/?spotify_error="+url.QueryEscape(err.Error()), http.StatusFound)
			return
		}
		http.Redirect(w, r, "/?spotify=connected", http.StatusFound)
	})

	mux.HandleFunc("POST /api/spotify/complete", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		var req spotifyCompleteRequest
		if !decodeJSONBody(w, r, &req, logger) {
			return
		}
		var (
			st  spotify.Status
			err error
		)
		if strings.TrimSpace(req.CallbackURL) != "" {
			st, err = svc.CompleteFromURL(r.Context(), req.CallbackURL)
		} else {
			st, err = svc.CompleteCallback(r.Context(), req.Code, req.State)
		}
		if err != nil {
			writeSpotifyError(w, logger, err)
			return
		}
		writeJSON(w, http.StatusOK, st, logger)
	})

	mux.HandleFunc("POST /api/spotify/disconnect", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		writeJSON(w, http.StatusOK, svc.Disconnect(), logger)
	})

	mux.HandleFunc("GET /api/spotify/playlists", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		force := r.URL.Query().Get("refresh") == "1"
		items, err := svc.ListPlaylists(r.Context(), force)
		if err != nil {
			writeSpotifyError(w, logger, err)
			return
		}
		if items == nil {
			items = []spotify.Item{}
		}
		writeJSON(w, http.StatusOK, spotifyItemsResponse{Items: items}, logger)
	})

	mux.HandleFunc("GET /api/spotify/search", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		q := r.URL.Query()
		items, err := svc.Search(r.Context(), q.Get("q"), q.Get("type"))
		if err != nil {
			writeSpotifyError(w, logger, err)
			return
		}
		if items == nil {
			items = []spotify.Item{}
		}
		writeJSON(w, http.StatusOK, spotifyItemsResponse{Items: items}, logger)
	})

	mux.HandleFunc("POST /api/spotify/play", func(w http.ResponseWriter, r *http.Request) {
		if sonosSvc == nil {
			writeJSON(w, http.StatusServiceUnavailable, apiErrorResponse{Error: "sonos service is unavailable"}, logger)
			return
		}
		var req spotifyPlayRequest
		if !decodeJSONBody(w, r, &req, logger) {
			return
		}
		mode := strings.ToLower(strings.TrimSpace(req.Mode))
		if mode == "" {
			mode = "play"
		}
		if mode != "play" && mode != "queue" {
			writeJSON(w, http.StatusBadRequest, apiErrorResponse{Error: "mode must be play or queue"}, logger)
			return
		}
		if err := sonosSvc.PlaySpotify(r.Context(), req.SpeakerID, req.URI, req.Title, mode == "queue"); err != nil {
			writeSonosError(w, logger, err)
			return
		}
		writeJSON(w, http.StatusOK, statusOKResponse{Status: "ok"}, logger)
	})
}

func writeSpotifyError(w http.ResponseWriter, logger *slog.Logger, err error) {
	status := http.StatusBadGateway
	switch {
	case errors.Is(err, spotify.ErrNotConfigured):
		status = http.StatusServiceUnavailable
	case errors.Is(err, spotify.ErrNotConnected):
		status = http.StatusUnauthorized
	case errors.Is(err, spotify.ErrInvalidArgument):
		status = http.StatusBadRequest
	default:
		var apiErr *spotify.APIError
		if errors.As(err, &apiErr) && apiErr.StatusCode == http.StatusTooManyRequests {
			status = http.StatusTooManyRequests
		}
	}
	logger.Warn("spotify request failed", "status", status, "error", err)
	writeJSON(w, status, apiErrorResponse{Error: err.Error()}, logger)
}
