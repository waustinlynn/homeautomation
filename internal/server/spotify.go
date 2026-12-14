package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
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
	ListSavedTracks(ctx context.Context, forceRefresh bool) ([]spotify.Item, error)
	ListSavedAlbums(ctx context.Context, forceRefresh bool) ([]spotify.Item, error)
	SaveToLibrary(ctx context.Context, uris []string) ([]string, error)
	RemoveFromLibrary(ctx context.Context, uris []string) ([]string, error)
	CheckLibrary(ctx context.Context, uris []string) (map[string]bool, error)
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

type spotifyLibraryRequest struct {
	URI  string   `json:"uri"`
	URIs []string `json:"uris"`
}

type spotifyLibraryResponse struct {
	Status string   `json:"status"`
	URIs   []string `json:"uris"`
}

type spotifyLibraryContainsResponse struct {
	Saved map[string]bool `json:"saved"`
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

	mux.HandleFunc("GET /api/spotify/tracks", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		force := r.URL.Query().Get("refresh") == "1"
		items, err := svc.ListSavedTracks(r.Context(), force)
		if err != nil {
			writeSpotifyError(w, logger, err)
			return
		}
		if items == nil {
			items = []spotify.Item{}
		}
		writeJSON(w, http.StatusOK, spotifyItemsResponse{Items: items}, logger)
	})

	mux.HandleFunc("GET /api/spotify/albums", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		force := r.URL.Query().Get("refresh") == "1"
		items, err := svc.ListSavedAlbums(r.Context(), force)
		if err != nil {
			writeSpotifyError(w, logger, err)
			return
		}
		if items == nil {
			items = []spotify.Item{}
		}
		writeJSON(w, http.StatusOK, spotifyItemsResponse{Items: items}, logger)
	})

	mux.HandleFunc("GET /api/spotify/library/contains", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		uris := splitCommaURIs(r.URL.Query().Get("uris"))
		if len(uris) == 0 {
			writeJSON(w, http.StatusBadRequest, apiErrorResponse{Error: "uris query parameter is required"}, logger)
			return
		}
		saved, err := svc.CheckLibrary(r.Context(), uris)
		if err != nil {
			writeSpotifyError(w, logger, err)
			return
		}
		if saved == nil {
			saved = map[string]bool{}
		}
		writeJSON(w, http.StatusOK, spotifyLibraryContainsResponse{Saved: saved}, logger)
	})

	mux.HandleFunc("PUT /api/spotify/library", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		var req spotifyLibraryRequest
		if !decodeJSONBody(w, r, &req, logger) {
			return
		}
		saved, err := svc.SaveToLibrary(r.Context(), collectLibraryURIs(req))
		if err != nil {
			writeSpotifyError(w, logger, err)
			return
		}
		writeJSON(w, http.StatusOK, spotifyLibraryResponse{Status: "ok", URIs: saved}, logger)
	})

	mux.HandleFunc("DELETE /api/spotify/library", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		var req spotifyLibraryRequest
		var uris []string
		err := json.NewDecoder(r.Body).Decode(&req)
		if err != nil {
			if errors.Is(err, io.EOF) {
				if raw := strings.TrimSpace(r.URL.Query().Get("uris")); raw != "" {
					uris = splitCommaURIs(raw)
				} else {
					writeJSON(w, http.StatusBadRequest, apiErrorResponse{Error: "invalid JSON request body"}, logger)
					return
				}
			} else {
				writeJSON(w, http.StatusBadRequest, apiErrorResponse{Error: "invalid JSON request body"}, logger)
				return
			}
		} else {
			uris = collectLibraryURIs(req)
		}
		removed, err := svc.RemoveFromLibrary(r.Context(), uris)
		if err != nil {
			writeSpotifyError(w, logger, err)
			return
		}
		writeJSON(w, http.StatusOK, spotifyLibraryResponse{Status: "ok", URIs: removed}, logger)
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
		if errors.As(err, &apiErr) {
			switch apiErr.StatusCode {
			case http.StatusForbidden:
				status = http.StatusForbidden
			case http.StatusTooManyRequests:
				status = http.StatusTooManyRequests
			}
		}
	}
	logger.Warn("spotify request failed", "status", status, "error", err)
	writeJSON(w, status, apiErrorResponse{Error: err.Error()}, logger)
}

func collectLibraryURIs(req spotifyLibraryRequest) []string {
	var uris []string
	if trimmed := strings.TrimSpace(req.URI); trimmed != "" {
		uris = append(uris, trimmed)
	}
	for _, u := range req.URIs {
		if trimmed := strings.TrimSpace(u); trimmed != "" {
			uris = append(uris, trimmed)
		}
	}
	return uris
}

func splitCommaURIs(raw string) []string {
	var out []string
	for _, part := range strings.Split(raw, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}
