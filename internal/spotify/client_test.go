package spotify

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
)

func newMockSpotifyServers(t *testing.T, handler func(kind string, w http.ResponseWriter, r *http.Request)) (accountsURL, apiURL string) {
	t.Helper()
	accSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler("accounts", w, r)
	}))
	apiSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		handler("api", w, r)
	}))
	t.Cleanup(accSrv.Close)
	t.Cleanup(apiSrv.Close)
	return accSrv.URL, apiSrv.URL
}

func TestClientAuthCodeWithSecretAndPersistence(t *testing.T) {
	var seenBasic bool
	var seenVerifier bool
	accURL, apiURL := newMockSpotifyServers(t, func(kind string, w http.ResponseWriter, r *http.Request) {
		if kind == "accounts" {
			_ = r.ParseForm()
			expectedAuth := "Basic " + base64.StdEncoding.EncodeToString([]byte("cid:csecret"))
			seenBasic = r.Header.Get("Authorization") == expectedAuth
			seenVerifier = r.Form.Get("code_verifier") != ""
			w.Header().Set("Content-Type", "application/json")
			_, _ = io.WriteString(w, `{"access_token":"acc-1","refresh_token":"ref-1","expires_in":3600}`)
			return
		}
		if r.URL.Path == "/v1/me" && r.Header.Get("Authorization") == "Bearer acc-1" {
			_, _ = io.WriteString(w, `{"id":"u1","display_name":"Austin"}`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	})

	tokenPath := filepath.Join(t.TempDir(), "token.json")
	c := NewClient(Config{
		ClientID:        "cid",
		ClientSecret:    "csecret",
		RedirectURI:     "http://127.0.0.1:8080/api/spotify/callback",
		TokenFile:       tokenPath,
		AccountsBaseURL: accURL,
		APIBaseURL:      apiURL,
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
	})

	authURL, redir, err := c.StartAuth()
	if err != nil {
		t.Fatalf("StartAuth failed: %v", err)
	}
	if redir != "http://127.0.0.1:8080/api/spotify/callback" {
		t.Fatalf("unexpected redirect URI: %q", redir)
	}
	parsedAuth, err := url.Parse(authURL)
	if err != nil {
		t.Fatalf("parse authURL: %v", err)
	}
	if parsedAuth.Query().Get("code_challenge") != "" {
		t.Fatalf("did not expect code_challenge when ClientSecret is set")
	}
	state := parsedAuth.Query().Get("state")

	st, err := c.CompleteFromURL(context.Background(), "http://127.0.0.1:8080/api/spotify/callback?code=authcode&state="+state)
	if err != nil {
		t.Fatalf("CompleteFromURL failed: %v", err)
	}
	if !seenBasic || seenVerifier {
		t.Fatalf("expected Basic auth without code_verifier, got seenBasic=%v seenVerifier=%v", seenBasic, seenVerifier)
	}
	if !st.Configured || !st.Connected || !st.TokenPersisted || st.UserName != "Austin" || st.AuthMode != "secret" {
		t.Fatalf("unexpected status: %+v", st)
	}

	info, err := os.Stat(tokenPath)
	if err != nil {
		t.Fatalf("stat token file: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("expected 0600 permissions, got %o", info.Mode().Perm())
	}

	// Reusing the same state must fail (CSRF + one-time use).
	if _, err := c.CompleteCallback(context.Background(), "authcode", state); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument on reused state, got %v", err)
	}

	// Reloading a fresh client from the persisted token file should remain connected.
	c2 := NewClient(Config{
		ClientID:        "cid",
		ClientSecret:    "csecret",
		RedirectURI:     "http://127.0.0.1:8080/api/spotify/callback",
		TokenFile:       tokenPath,
		AccountsBaseURL: accURL,
		APIBaseURL:      apiURL,
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if st2 := c2.Status(context.Background()); !st2.Connected || !st2.TokenPersisted || st2.UserName != "Austin" {
		t.Fatalf("expected reloaded client to stay connected, got %+v", st2)
	}

	// Disconnect clears tokens and removes persisted file.
	if st3 := c2.Disconnect(); st3.Connected || st3.TokenPersisted {
		t.Fatalf("expected disconnected status, got %+v", st3)
	}
	if _, err := os.Stat(tokenPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected token file removed on disconnect, got err=%v", err)
	}
}

func TestClientPKCEFlow(t *testing.T) {
	var hasAuthHeader bool
	var gotVerifier string
	var gotClientID string
	accURL, apiURL := newMockSpotifyServers(t, func(kind string, w http.ResponseWriter, r *http.Request) {
		if kind == "accounts" {
			_ = r.ParseForm()
			hasAuthHeader = r.Header.Get("Authorization") != ""
			gotVerifier = r.Form.Get("code_verifier")
			gotClientID = r.Form.Get("client_id")
			_, _ = io.WriteString(w, `{"access_token":"pkce-tok","refresh_token":"pkce-ref","expires_in":3600}`)
			return
		}
		_, _ = io.WriteString(w, `{"id":"pkce-user"}`)
	})

	c := NewClient(Config{
		ClientID:        "pkce-cid",
		RedirectURI:     "http://127.0.0.1:8080/api/spotify/callback",
		AccountsBaseURL: accURL,
		APIBaseURL:      apiURL,
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
	})

	authURL, _, err := c.StartAuth()
	if err != nil {
		t.Fatalf("StartAuth failed: %v", err)
	}
	u, _ := url.Parse(authURL)
	if u.Query().Get("code_challenge_method") != "S256" || u.Query().Get("code_challenge") == "" {
		t.Fatalf("expected PKCE challenge parameters in %q", authURL)
	}

	st, err := c.CompleteCallback(context.Background(), "c1", u.Query().Get("state"))
	if err != nil {
		t.Fatalf("CompleteCallback failed: %v", err)
	}
	if hasAuthHeader || gotVerifier == "" || gotClientID != "pkce-cid" {
		t.Fatalf("PKCE token exchange wrong: hasAuthHeader=%v verifier=%q cid=%q", hasAuthHeader, gotVerifier, gotClientID)
	}
	if !st.Connected || st.AuthMode != "pkce" || st.TokenPersisted {
		t.Fatalf("unexpected PKCE status: %+v", st)
	}
}

func TestClientTokenFileWriteFailureNonFatal(t *testing.T) {
	accURL, apiURL := newMockSpotifyServers(t, func(kind string, w http.ResponseWriter, r *http.Request) {
		if kind == "accounts" {
			_, _ = io.WriteString(w, `{"access_token":"t1","refresh_token":"r1","expires_in":3600}`)
			return
		}
		_, _ = io.WriteString(w, `{"display_name":"Tester"}`)
	})

	// Point TokenFile at a path whose parent is an existing regular file so save fails.
	blocker := filepath.Join(t.TempDir(), "not-a-dir")
	if err := os.WriteFile(blocker, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	c := NewClient(Config{
		ClientID:        "cid",
		RedirectURI:     "http://127.0.0.1:8080/api/spotify/callback",
		TokenFile:       filepath.Join(blocker, "token.json"),
		AccountsBaseURL: accURL,
		APIBaseURL:      apiURL,
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	authURL, _, _ := c.StartAuth()
	u, _ := url.Parse(authURL)
	st, err := c.CompleteCallback(context.Background(), "code1", u.Query().Get("state"))
	if err != nil {
		t.Fatalf("expected non-fatal token write failure, got err=%v", err)
	}
	if !st.Connected || st.TokenPersisted || st.Message == "" {
		t.Fatalf("expected connected with TokenPersisted=false warning, got %+v", st)
	}
}

func TestClientPlaylistsSearchAndRefresh(t *testing.T) {
	var playlistCalls atomic.Int32
	var refreshCalls atomic.Int32
	var searchLimit string
	currentBearer := "tok-old"

	accURL, apiURL := newMockSpotifyServers(t, func(kind string, w http.ResponseWriter, r *http.Request) {
		if kind == "accounts" {
			_ = r.ParseForm()
			n := refreshCalls.Add(1)
			if r.Form.Get("refresh_token") == "ref-broken" {
				w.WriteHeader(http.StatusBadRequest)
				_, _ = io.WriteString(w, `{"error":"invalid_grant","error_description":"Refresh token revoked"}`)
				return
			}
			if n == 1 {
				_, _ = io.WriteString(w, `{"access_token":"tok-old","expires_in":3600}`)
				return
			}
			// Simulate rotated refresh token on retry refresh.
			_, _ = io.WriteString(w, `{"access_token":"tok-new","refresh_token":"ref-rotated","expires_in":3600}`)
			return
		}

		switch r.URL.Path {
		case "/v1/me/playlists":
			if r.Header.Get("Authorization") != "Bearer tok-new" && playlistCalls.Load() == 0 && currentBearer == "tok-old" {
				// Trigger one 401 -> refresh -> retry flow.
				if r.Header.Get("Authorization") == "Bearer tok-old" {
					currentBearer = "tok-new"
					w.WriteHeader(http.StatusUnauthorized)
					_, _ = io.WriteString(w, `{"error":{"status":401,"message":"expired"}}`)
					return
				}
			}
			playlistCalls.Add(1)
			if r.URL.Query().Get("offset") == "0" {
				_, _ = io.WriteString(w, `{"items":[null,{"id":"p1","uri":"spotify:playlist:P1","name":"Road Trip","owner":{"display_name":"DJ"},"tracks":{"total":12},"images":[{"url":"https://img/p1.jpg"}]}],"next":"https://api.spotify.com/v1/me/playlists?offset=2"}`)
				return
			}
			_, _ = io.WriteString(w, `{"items":[{"id":"p2","uri":"spotify:playlist:P2","name":"Focus","items":{"total":1}}],"next":""}`)
		case "/v1/search":
			searchLimit = r.URL.Query().Get("limit")
			_, _ = io.WriteString(w, `{
				"playlists":{"items":[null,{"id":"sp1","uri":"spotify:playlist:SP1","name":"Indie Mix","tracks":{"total":20}}]},
				"albums":{"items":[{"id":"sa1","uri":"spotify:album:SA1","name":"Blue Album","artists":[{"name":"Weezer"}],"total_tracks":10}]},
				"tracks":{"items":[{"id":"st1","uri":"spotify:track:ST1","name":"Say It Ain't So","artists":[{"name":"Weezer"}],"album":{"name":"Blue Album","images":[{"url":"https://img/a1.jpg"}]}}]}
			}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	tokenPath := filepath.Join(t.TempDir(), "token.json")
	c := NewClient(Config{
		ClientID:        "cid",
		ClientSecret:    "sec",
		RedirectURI:     "http://127.0.0.1:8080/api/spotify/callback",
		RefreshToken:    "ref-1",
		TokenFile:       tokenPath,
		AccountsBaseURL: accURL,
		APIBaseURL:      apiURL,
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
	})

	ctx := context.Background()
	pls, err := c.ListPlaylists(ctx, false)
	if err != nil {
		t.Fatalf("ListPlaylists failed: %v", err)
	}
	if len(pls) != 2 || pls[0].Name != "Road Trip" || pls[0].TrackCount != 12 || pls[1].TrackCount != 1 || pls[1].Subtitle != "1 track" {
		t.Fatalf("unexpected playlists: %+v", pls)
	}
	if refreshCalls.Load() != 2 {
		t.Fatalf("expected 2 refresh calls (initial + 401 retry), got %d", refreshCalls.Load())
	}

	// Verify rotated refresh token was persisted to disk.
	raw, err := os.ReadFile(tokenPath)
	if err != nil {
		t.Fatalf("read persisted token: %v", err)
	}
	var persisted persistedToken
	if err := json.Unmarshal(raw, &persisted); err != nil || persisted.RefreshToken != "ref-rotated" {
		t.Fatalf("expected rotated refresh token persisted, got %s err=%v", raw, err)
	}

	// Second call hits cache without hitting API again.
	before := playlistCalls.Load()
	if _, err := c.ListPlaylists(ctx, false); err != nil {
		t.Fatalf("cached ListPlaylists failed: %v", err)
	}
	if playlistCalls.Load() != before {
		t.Fatalf("expected ListPlaylists cache hit")
	}

	// Search caps limit=10 and skips null entries cleanly.
	results, err := c.Search(ctx, "weezer", "all")
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if searchLimit != "10" {
		t.Fatalf("expected search limit=10, got %q", searchLimit)
	}
	if len(results) != 3 || results[0].Type != "playlist" || results[1].Type != "album" || results[2].Type != "track" {
		t.Fatalf("unexpected search results: %+v", results)
	}
	if _, err := c.Search(ctx, "", "all"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for empty query, got %v", err)
	}
	if _, err := c.Search(ctx, "abc", "podcast"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for unsupported type, got %v", err)
	}

	// invalid_grant clears tokens and returns ErrNotConnected.
	cBroken := NewClient(Config{
		ClientID:        "cid",
		ClientSecret:    "sec",
		RedirectURI:     "http://127.0.0.1:8080/api/spotify/callback",
		RefreshToken:    "ref-broken",
		AccountsBaseURL: accURL,
		APIBaseURL:      apiURL,
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if _, err := cBroken.ListPlaylists(ctx, true); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("expected ErrNotConnected on invalid_grant, got %v", err)
	}
	if cBroken.Status(ctx).Connected {
		t.Fatalf("expected Connected=false after invalid_grant")
	}
}
