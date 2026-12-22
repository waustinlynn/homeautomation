package server

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strings"

	"github.com/waustinlynn/homeautomation/internal/sonos"
	"github.com/waustinlynn/homeautomation/internal/spotify"
)

// SpotifyService defines the Spotify OAuth, library, and search operations exposed via HTTP.
type SpotifyService interface {
	Status(ctx context.Context, accountID string) spotify.Status
	StartAuth() (authURL, redirectURI string, err error)
	CompleteCallback(ctx context.Context, code, state string) (spotify.Status, error)
	CompleteFromURL(ctx context.Context, rawURL string) (spotify.Status, error)
	Disconnect(accountID string) (spotify.Status, error)
	SetDefaultAccount(accountID string) (spotify.Status, error)
	ListPlaylists(ctx context.Context, accountID string, forceRefresh bool) ([]spotify.Item, error)
	ListSavedTracks(ctx context.Context, accountID string, forceRefresh bool) ([]spotify.Item, error)
	ListSavedAlbums(ctx context.Context, accountID string, forceRefresh bool) ([]spotify.Item, error)
	ListRecentlyPlayed(ctx context.Context, accountID string, forceRefresh bool) ([]spotify.Item, error)
	RecordPlayed(accountID string, item spotify.Item)
	ListPlaylistTracks(ctx context.Context, accountID, playlistID string) ([]spotify.Item, error)
	ListAlbumTracks(ctx context.Context, accountID, albumID string) ([]spotify.Item, error)
	SaveToLibrary(ctx context.Context, accountID string, uris []string) ([]string, error)
	RemoveFromLibrary(ctx context.Context, accountID string, uris []string) ([]string, error)
	CheckLibrary(ctx context.Context, accountID string, uris []string) (map[string]bool, error)
	Search(ctx context.Context, accountID, query, itemType string) ([]spotify.Item, error)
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

type spotifyAccountRequest struct {
	AccountID string `json:"account_id"`
}

type spotifyItemsResponse struct {
	Items []spotify.Item `json:"items"`
}

type spotifyPlayRequest struct {
	AccountID  string `json:"account_id,omitempty"`
	SpeakerID  string `json:"speaker_id"`
	URI        string `json:"uri"`
	ContextURI string `json:"context_uri,omitempty"`
	Title      string `json:"title"`
	Subtitle   string `json:"subtitle,omitempty"`
	ImageURL   string `json:"image_url,omitempty"`
	TrackCount int    `json:"track_count,omitempty"`
	DurationMs int64  `json:"duration_ms,omitempty"`
	Mode       string `json:"mode"`
	Shuffle    bool   `json:"shuffle"`
}

type spotifyPlayLikedRequest struct {
	AccountID string `json:"account_id,omitempty"`
	SpeakerID string `json:"speaker_id"`
	Mode      string `json:"mode"`
	Shuffle   bool   `json:"shuffle"`
}

type spotifyPlayLikedResponse struct {
	Status string `json:"status"`
	Count  int    `json:"count"`
}

type spotifyLibraryRequest struct {
	AccountID string   `json:"account_id,omitempty"`
	URI       string   `json:"uri"`
	URIs      []string `json:"uris"`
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
		writeJSON(w, http.StatusOK, svc.Status(r.Context(), spotifyAccountFromRequest(r)), logger)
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
			http.Redirect(w, r, "/music?spotify_error="+url.QueryEscape("spotify service is unavailable"), http.StatusFound)
			return
		}
		q := r.URL.Query()
		if oauthErr := strings.TrimSpace(q.Get("error")); oauthErr != "" {
			msg := oauthErr
			if desc := strings.TrimSpace(q.Get("error_description")); desc != "" {
				msg = desc
			}
			http.Redirect(w, r, "/music?spotify_error="+url.QueryEscape(msg), http.StatusFound)
			return
		}
		st, err := svc.CompleteCallback(r.Context(), q.Get("code"), q.Get("state"))
		if err != nil {
			logger.Warn("spotify oauth callback failed", "error", err)
			http.Redirect(w, r, "/music?spotify_error="+url.QueryEscape(err.Error()), http.StatusFound)
			return
		}
		target := "/music?spotify=connected"
		if st.ActiveAccountID != "" {
			target += "&spotify_account=" + url.QueryEscape(st.ActiveAccountID)
		}
		http.Redirect(w, r, target, http.StatusFound)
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
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		var req spotifyAccountRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && !errors.Is(err, io.EOF) {
			writeJSON(w, http.StatusBadRequest, apiErrorResponse{Error: "invalid JSON request body"}, logger)
			return
		}
		st, err := svc.Disconnect(resolveAccountID(req.AccountID, r))
		if err != nil {
			writeSpotifyError(w, logger, err)
			return
		}
		writeJSON(w, http.StatusOK, st, logger)
	})

	mux.HandleFunc("POST /api/spotify/default-account", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		var req spotifyAccountRequest
		if !decodeJSONBody(w, r, &req, logger) {
			return
		}
		st, err := svc.SetDefaultAccount(resolveAccountID(req.AccountID, r))
		if err != nil {
			writeSpotifyError(w, logger, err)
			return
		}
		writeJSON(w, http.StatusOK, st, logger)
	})

	mux.HandleFunc("GET /api/spotify/playlists", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		force := r.URL.Query().Get("refresh") == "1"
		items, err := svc.ListPlaylists(r.Context(), spotifyAccountFromRequest(r), force)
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
		items, err := svc.ListSavedTracks(r.Context(), spotifyAccountFromRequest(r), force)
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
		items, err := svc.ListSavedAlbums(r.Context(), spotifyAccountFromRequest(r), force)
		if err != nil {
			writeSpotifyError(w, logger, err)
			return
		}
		if items == nil {
			items = []spotify.Item{}
		}
		writeJSON(w, http.StatusOK, spotifyItemsResponse{Items: items}, logger)
	})

	mux.HandleFunc("GET /api/spotify/recent", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		force := r.URL.Query().Get("refresh") == "1"
		items, err := svc.ListRecentlyPlayed(r.Context(), spotifyAccountFromRequest(r), force)
		if err != nil {
			writeSpotifyError(w, logger, err)
			return
		}
		if items == nil {
			items = []spotify.Item{}
		}
		writeJSON(w, http.StatusOK, spotifyItemsResponse{Items: items}, logger)
	})

	mux.HandleFunc("GET /api/spotify/playlists/{id}/tracks", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		items, err := svc.ListPlaylistTracks(r.Context(), spotifyAccountFromRequest(r), r.PathValue("id"))
		if err != nil {
			writeSpotifyError(w, logger, err)
			return
		}
		if items == nil {
			items = []spotify.Item{}
		}
		writeJSON(w, http.StatusOK, spotifyItemsResponse{Items: items}, logger)
	})

	mux.HandleFunc("GET /api/spotify/albums/{id}/tracks", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		items, err := svc.ListAlbumTracks(r.Context(), spotifyAccountFromRequest(r), r.PathValue("id"))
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
		saved, err := svc.CheckLibrary(r.Context(), spotifyAccountFromRequest(r), uris)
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
		saved, err := svc.SaveToLibrary(r.Context(), resolveAccountID(req.AccountID, r), collectLibraryURIs(req))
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
		removed, err := svc.RemoveFromLibrary(r.Context(), resolveAccountID(req.AccountID, r), uris)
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
		items, err := svc.Search(r.Context(), spotifyAccountFromRequest(r), q.Get("q"), q.Get("type"))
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
		accountID := resolveAccountID(req.AccountID, r)
		mode := strings.ToLower(strings.TrimSpace(req.Mode))
		if mode == "" {
			mode = "play"
		}
		if mode != "play" && mode != "queue" && mode != "queue-next" && mode != "shuffle" && mode != "queue-shuffle" {
			writeJSON(w, http.StatusBadRequest, apiErrorResponse{Error: "mode must be play, queue, queue-next, shuffle, or queue-shuffle"}, logger)
			return
		}
		ref, err := sonos.ParseSpotifyURI(req.URI)
		if err != nil {
			writeSonosError(w, logger, err)
			return
		}

		queueNext := mode == "queue-next"
		queueShuffle := mode == "queue-shuffle" || (mode == "queue" && req.Shuffle)
		queueOnly := mode == "queue" || queueNext || queueShuffle
		shuffle := !queueOnly && (mode == "shuffle" || req.Shuffle)

		recordPlayedIfNeeded := func() {
			if !queueOnly && svc != nil {
				svc.RecordPlayed(accountID, spotify.Item{
					URI:        req.URI,
					Name:       req.Title,
					Subtitle:   req.Subtitle,
					ImageURL:   req.ImageURL,
					TrackCount: req.TrackCount,
				})
			}
		}

		if ref.Kind == "track" {
			artist, album := splitArtistAndAlbum(req.Subtitle)
			tracks := []sonos.SpotifyTrack{{
				URI:         req.URI,
				Title:       req.Title,
				Artist:      artist,
				Album:       album,
				AlbumArtURI: req.ImageURL,
				DurationMs:  req.DurationMs,
			}}
			var added int
			if queueNext {
				added, err = sonosSvc.EnqueueSpotifyTracksNext(r.Context(), req.SpeakerID, tracks)
			} else {
				added, err = sonosSvc.PlaySpotifyTracks(r.Context(), req.SpeakerID, tracks, queueOnly, shuffle)
			}
			if err != nil {
				writeSonosError(w, logger, err)
				return
			}
			recordPlayedIfNeeded()
			writeJSON(w, http.StatusOK, statusOKResponse{Status: "ok", Count: added}, logger)
			return
		}

		// Playlist or album: expand to tracks via Spotify Web API when connected so Go owns the queue.
		if (queueNext || queueShuffle) && strings.TrimSpace(req.SpeakerID) == "" {
			writeJSON(w, http.StatusBadRequest, apiErrorResponse{Error: "speaker_id is required"}, logger)
			return
		}

		var (
			items     []spotify.Item
			expandErr error
		)
		if svc != nil {
			switch ref.Kind {
			case "playlist":
				items, expandErr = svc.ListPlaylistTracks(r.Context(), accountID, ref.ID)
			case "album":
				items, expandErr = svc.ListAlbumTracks(r.Context(), accountID, ref.ID)
			}
		} else if queueNext || queueShuffle {
			writeJSON(w, http.StatusServiceUnavailable, apiErrorResponse{Error: "spotify service is unavailable"}, logger)
			return
		}

		if expandErr == nil {
			tracks := spotifyItemsToSonosTracks(items)
			if len(tracks) > 0 {
				var added int
				if queueNext {
					added, err = sonosSvc.EnqueueSpotifyTracksNext(r.Context(), req.SpeakerID, tracks)
				} else if queueShuffle {
					rand.Shuffle(len(tracks), func(i, j int) {
						tracks[i], tracks[j] = tracks[j], tracks[i]
					})
					added, err = sonosSvc.PlaySpotifyTracks(r.Context(), req.SpeakerID, tracks, true, false)
				} else {
					added, err = sonosSvc.PlaySpotifyTracks(r.Context(), req.SpeakerID, tracks, queueOnly, shuffle)
				}
				if err != nil {
					writeSonosError(w, logger, err)
					return
				}
				recordPlayedIfNeeded()
				writeJSON(w, http.StatusOK, statusOKResponse{Status: "ok", Count: added}, logger)
				return
			}
		}

		if queueShuffle {
			if expandErr != nil {
				writeSpotifyError(w, logger, expandErr)
				return
			}
			writeJSON(w, http.StatusBadRequest, apiErrorResponse{Error: "no playable tracks found to shuffle into queue"}, logger)
			return
		}
		if queueNext {
			if expandErr != nil {
				writeSpotifyError(w, logger, expandErr)
				return
			}
			writeJSON(w, http.StatusBadRequest, apiErrorResponse{Error: "no playable tracks found to add next"}, logger)
			return
		}

		// Native Sonos fallback (e.g. Spotify editorial playlists blocked by Web API 403 or unlinked API).
		if err := sonosSvc.PlaySpotify(r.Context(), req.SpeakerID, req.URI, req.Title, queueOnly, shuffle); err != nil {
			writeSonosError(w, logger, err)
			return
		}
		recordPlayedIfNeeded()
		writeJSON(w, http.StatusOK, statusOKResponse{Status: "ok"}, logger)
	})

	mux.HandleFunc("POST /api/spotify/play-liked", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		if sonosSvc == nil {
			writeJSON(w, http.StatusServiceUnavailable, apiErrorResponse{Error: "sonos service is unavailable"}, logger)
			return
		}
		var req spotifyPlayLikedRequest
		if !decodeJSONBody(w, r, &req, logger) {
			return
		}
		accountID := resolveAccountID(req.AccountID, r)
		mode := strings.ToLower(strings.TrimSpace(req.Mode))
		if mode == "" {
			mode = "play"
		}
		if mode != "play" && mode != "queue" && mode != "queue-next" && mode != "shuffle" && mode != "queue-shuffle" {
			writeJSON(w, http.StatusBadRequest, apiErrorResponse{Error: "mode must be play, queue, queue-next, shuffle, or queue-shuffle"}, logger)
			return
		}
		queueNext := mode == "queue-next"
		queueShuffle := mode == "queue-shuffle" || (mode == "queue" && req.Shuffle)
		queueOnly := mode == "queue" || queueNext || queueShuffle
		shuffleTracks := req.Shuffle || mode == "shuffle" || mode == "queue-shuffle"

		items, err := svc.ListSavedTracks(r.Context(), accountID, false)
		if err != nil {
			writeSpotifyError(w, logger, err)
			return
		}
		tracks := spotifyItemsToSonosTracks(items)
		if len(tracks) == 0 {
			writeJSON(w, http.StatusBadRequest, apiErrorResponse{Error: "no liked songs found in your spotify library"}, logger)
			return
		}

		var added int
		if queueNext {
			added, err = sonosSvc.EnqueueSpotifyTracksNext(r.Context(), req.SpeakerID, tracks)
		} else if queueShuffle {
			rand.Shuffle(len(tracks), func(i, j int) {
				tracks[i], tracks[j] = tracks[j], tracks[i]
			})
			added, err = sonosSvc.PlaySpotifyTracks(r.Context(), req.SpeakerID, tracks, true, false)
		} else {
			added, err = sonosSvc.PlaySpotifyTracks(r.Context(), req.SpeakerID, tracks, queueOnly, !queueOnly && shuffleTracks)
		}
		if err != nil {
			writeSonosError(w, logger, err)
			return
		}
		writeJSON(w, http.StatusOK, spotifyPlayLikedResponse{Status: "ok", Count: added}, logger)
	})
}

func spotifyAccountFromRequest(r *http.Request) string {
	if r == nil {
		return ""
	}
	if acc := strings.TrimSpace(r.URL.Query().Get("account")); acc != "" {
		return acc
	}
	return strings.TrimSpace(r.Header.Get("X-Spotify-Account"))
}

func resolveAccountID(bodyAccount string, r *http.Request) string {
	if acc := strings.TrimSpace(bodyAccount); acc != "" {
		return acc
	}
	return spotifyAccountFromRequest(r)
}

func writeSpotifyError(w http.ResponseWriter, logger *slog.Logger, err error) {
	status := http.StatusBadGateway
	switch {
	case errors.Is(err, spotify.ErrNotConfigured):
		status = http.StatusServiceUnavailable
	case errors.Is(err, spotify.ErrNotConnected):
		status = http.StatusUnauthorized
	case errors.Is(err, spotify.ErrAccountNotFound):
		status = http.StatusNotFound
	case errors.Is(err, spotify.ErrInvalidArgument):
		status = http.StatusBadRequest
	default:
		var apiErr *spotify.APIError
		if errors.As(err, &apiErr) {
			switch apiErr.StatusCode {
			case http.StatusForbidden:
				status = http.StatusForbidden
			case http.StatusNotFound:
				status = http.StatusNotFound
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

func splitArtistAndAlbum(subtitle string) (artist, album string) {
	sub := strings.TrimSpace(subtitle)
	if sub == "" {
		return "", ""
	}
	parts := strings.SplitN(sub, " \u00b7 ", 2)
	artist = strings.TrimSpace(parts[0])
	if len(parts) == 2 {
		album = strings.TrimSpace(parts[1])
	}
	return artist, album
}

func spotifyItemsToSonosTracks(items []spotify.Item) []sonos.SpotifyTrack {
	tracks := make([]sonos.SpotifyTrack, 0, len(items))
	for _, it := range items {
		if !strings.HasPrefix(strings.ToLower(strings.TrimSpace(it.URI)), "spotify:track:") {
			continue
		}
		artist, album := splitArtistAndAlbum(it.Subtitle)
		tracks = append(tracks, sonos.SpotifyTrack{
			URI:         it.URI,
			Title:       it.Name,
			Artist:      artist,
			Album:       album,
			AlbumArtURI: it.ImageURL,
			DurationMs:  int64(it.DurationMS),
		})
	}
	return tracks
}
