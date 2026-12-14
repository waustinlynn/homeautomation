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
	"slices"
	"strings"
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

func TestNormalizeLibraryURI(t *testing.T) {
	valid := []struct {
		in   string
		want string
	}{
		{"spotify:track:7a3LWj5xSFhFRYmztS8wgK", "spotify:track:7a3LWj5xSFhFRYmztS8wgK"},
		{"spotify:album:4aawyAB9vmqN3uQ7FjRGTy", "spotify:album:4aawyAB9vmqN3uQ7FjRGTy"},
		{"spotify:playlist:37i9dQZF1DXcBWIGoYBM5M", "spotify:playlist:37i9dQZF1DXcBWIGoYBM5M"},
		{"spotify:artist:4Z8W4fKeB5YxbusRsdQVPb", "spotify:artist:4Z8W4fKeB5YxbusRsdQVPb"},
		{"spotify:episode:512ojhOuo1ktJprKbVcKyQ", "spotify:episode:512ojhOuo1ktJprKbVcKyQ"},
		{"spotify:show:5CfCWKI5pZ28U0uOzXkDHe", "spotify:show:5CfCWKI5pZ28U0uOzXkDHe"},
		{"spotify:audiobook:7iHfbu1YPACw6oZPAFJtqe", "spotify:audiobook:7iHfbu1YPACw6oZPAFJtqe"},
		{"spotify:user:spotify:playlist:37i9dQZF1DXcBWIGoYBM5M", "spotify:playlist:37i9dQZF1DXcBWIGoYBM5M"},
		{"https://open.spotify.com/intl-en/track/7a3LWj5xSFhFRYmztS8wgK?si=abc123", "spotify:track:7a3LWj5xSFhFRYmztS8wgK"},
		{"https://open.spotify.com/user/demo/playlist/37i9dQZF1DXcBWIGoYBM5M?si=xyz", "spotify:playlist:37i9dQZF1DXcBWIGoYBM5M"},
	}
	for _, tc := range valid {
		got, err := NormalizeLibraryURI(tc.in)
		if err != nil {
			t.Errorf("NormalizeLibraryURI(%q) unexpected error: %v", tc.in, err)
			continue
		}
		if got != tc.want {
			t.Errorf("NormalizeLibraryURI(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	invalid := []string{
		"",
		"   ",
		"https://example.com/track/123",
		"spotify:user:someone",
		"spotify:track:bad-id!",
		"https://open.spotify.com/track/",
		"https://open.spotify.com/genre/pop",
	}
	for _, raw := range invalid {
		if got, err := NormalizeLibraryURI(raw); !errors.Is(err, ErrInvalidArgument) {
			t.Errorf("NormalizeLibraryURI(%q) expected ErrInvalidArgument, got got=%q err=%v", raw, got, err)
		}
	}
}

func TestClientLibraryOperationsTracksAlbumsAndScopes(t *testing.T) {
	var tracksCalls atomic.Int32
	var albumsCalls atomic.Int32
	var playlistCalls atomic.Int32
	var libraryPUTCount atomic.Int32
	var libraryDELCount atomic.Int32
	var lastLibraryMethod string
	var lastLibraryURIs string
	var lastContainsURIs string
	var refreshCount atomic.Int32

	fullScopes := "playlist-read-private playlist-read-collaborative playlist-modify-public playlist-modify-private user-library-read user-library-modify user-follow-read user-follow-modify"

	accURL, apiURL := newMockSpotifyServers(t, func(kind string, w http.ResponseWriter, r *http.Request) {
		if kind == "accounts" {
			n := refreshCount.Add(1)
			if n == 1 {
				_, _ = io.WriteString(w, `{"access_token":"lib-tok-1","refresh_token":"ref-1","expires_in":3600,"scope":"`+fullScopes+`"}`)
				return
			}
			_, _ = io.WriteString(w, `{"access_token":"lib-tok-2","refresh_token":"ref-2","expires_in":3600,"scope":"`+fullScopes+`"}`)
			return
		}

		switch r.URL.Path {
		case "/v1/me":
			_, _ = io.WriteString(w, `{"id":"u1","display_name":"Austin"}`)
		case "/v1/me/playlists":
			playlistCalls.Add(1)
			_, _ = io.WriteString(w, `{"items":[{"id":"p1","uri":"spotify:playlist:P1","name":"Mix"}],"next":""}`)
		case "/v1/me/tracks":
			tracksCalls.Add(1)
			if r.URL.Query().Get("offset") == "0" {
				_, _ = io.WriteString(w, `{"items":[null,{"track":null},{"track":{"id":"t1","uri":"spotify:track:T1","name":"Track 1","artists":[{"name":"Artist A"}],"album":{"name":"Alb 1"}}}],"next":"https://api.spotify.com/v1/me/tracks?offset=3"}`)
				return
			}
			_, _ = io.WriteString(w, `{"items":[{"track":{"id":"t2","uri":"spotify:track:T2","name":"Track 2","artists":[{"name":"Artist B"}]}}],"next":""}`)
		case "/v1/me/albums":
			albumsCalls.Add(1)
			if r.URL.Query().Get("offset") == "0" {
				_, _ = io.WriteString(w, `{"items":[null,{"album":null},{"album":{"id":"a1","uri":"spotify:album:A1","name":"Album 1","artists":[{"name":"Artist C"}],"total_tracks":8}}],"next":"https://api.spotify.com/v1/me/albums?offset=3"}`)
				return
			}
			_, _ = io.WriteString(w, `{"items":[{"album":{"id":"a2","uri":"spotify:album:A2","name":"Album 2","total_tracks":5}}],"next":""}`)
		case "/v1/me/library":
			if r.Header.Get("Authorization") == "Bearer lib-tok-1" && r.Method == http.MethodPut && libraryPUTCount.Load() == 0 {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = io.WriteString(w, `{"error":{"status":401,"message":"expired"}}`)
				return
			}
			lastLibraryMethod = r.Method
			lastLibraryURIs = r.URL.Query().Get("uris")
			if r.Method == http.MethodPut {
				libraryPUTCount.Add(1)
			} else if r.Method == http.MethodDelete {
				libraryDELCount.Add(1)
			}
			w.WriteHeader(http.StatusOK)
		case "/v1/me/library/contains":
			lastContainsURIs = r.URL.Query().Get("uris")
			_, _ = io.WriteString(w, `[true,false]`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	tokenPath := filepath.Join(t.TempDir(), "token.json")
	c := NewClient(Config{
		ClientID:        "cid",
		ClientSecret:    "sec",
		RedirectURI:     "http://127.0.0.1:8080/api/spotify/callback",
		TokenFile:       tokenPath,
		AccountsBaseURL: accURL,
		APIBaseURL:      apiURL,
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
	})

	ctx := context.Background()
	authURL, _, err := c.StartAuth()
	if err != nil {
		t.Fatalf("StartAuth failed: %v", err)
	}
	u, _ := url.Parse(authURL)
	gotScopes := strings.Fields(u.Query().Get("scope"))
	for _, wantScope := range []string{"user-library-read", "user-library-modify", "playlist-modify-public", "playlist-modify-private"} {
		if !slices.Contains(gotScopes, wantScope) {
			t.Fatalf("expected scope %q in auth URL scopes %v", wantScope, gotScopes)
		}
	}

	st, err := c.CompleteCallback(ctx, "c1", u.Query().Get("state"))
	if err != nil {
		t.Fatalf("CompleteCallback failed: %v", err)
	}
	if !st.LibraryEnabled || len(st.Scopes) != 8 {
		t.Fatalf("expected LibraryEnabled=true with 8 scopes, got %+v", st)
	}

	// Reload client from disk and confirm scope persistence & LibraryEnabled.
	cReloaded := NewClient(Config{
		ClientID:        "cid",
		ClientSecret:    "sec",
		RedirectURI:     "http://127.0.0.1:8080/api/spotify/callback",
		TokenFile:       tokenPath,
		AccountsBaseURL: accURL,
		APIBaseURL:      apiURL,
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if stR := cReloaded.Status(ctx); !stR.LibraryEnabled || len(stR.Scopes) != 8 {
		t.Fatalf("expected persisted LibraryEnabled=true on reload, got %+v", stR)
	}

	// Token without library scopes reports LibraryEnabled=false.
	cLimited := NewClient(Config{
		ClientID:        "cid",
		ClientSecret:    "sec",
		RedirectURI:     "http://127.0.0.1:8080/api/spotify/callback",
		RefreshToken:    "ref-old",
		AccountsBaseURL: accURL,
		APIBaseURL:      apiURL,
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if stLim := cLimited.Status(ctx); stLim.LibraryEnabled {
		t.Fatalf("expected LibraryEnabled=false when scope is empty, got %+v", stLim)
	}

	// Populate playlist, track, and album caches.
	if _, err := c.ListPlaylists(ctx, false); err != nil {
		t.Fatalf("ListPlaylists failed: %v", err)
	}
	tracks, err := c.ListSavedTracks(ctx, false)
	if err != nil {
		t.Fatalf("ListSavedTracks failed: %v", err)
	}
	if len(tracks) != 2 || tracks[0].Name != "Track 1" || tracks[1].Name != "Track 2" {
		t.Fatalf("unexpected tracks: %+v", tracks)
	}
	albums, err := c.ListSavedAlbums(ctx, false)
	if err != nil {
		t.Fatalf("ListSavedAlbums failed: %v", err)
	}
	if len(albums) != 2 || albums[0].Name != "Album 1" || albums[1].TrackCount != 5 {
		t.Fatalf("unexpected albums: %+v", albums)
	}

	// Second calls hit caches.
	if _, err := c.ListSavedTracks(ctx, false); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ListSavedAlbums(ctx, false); err != nil {
		t.Fatal(err)
	}
	if tracksCalls.Load() != 2 || albumsCalls.Load() != 2 {
		t.Fatalf("expected cached tracks/albums (2 page calls each), got tracks=%d albums=%d", tracksCalls.Load(), albumsCalls.Load())
	}

	// SaveToLibrary triggers 401 refresh retry, sends PUT with query param uris, and invalidates caches.
	saved, err := c.SaveToLibrary(ctx, []string{"https://open.spotify.com/track/T1?si=1", "spotify:track:T1", "spotify:album:A1"})
	if err != nil {
		t.Fatalf("SaveToLibrary failed: %v", err)
	}
	if !slices.Equal(saved, []string{"spotify:track:T1", "spotify:album:A1"}) {
		t.Fatalf("unexpected saved normalized URIs: %v", saved)
	}
	if lastLibraryMethod != http.MethodPut || lastLibraryURIs != "spotify:track:T1,spotify:album:A1" || libraryPUTCount.Load() != 1 {
		t.Fatalf("unexpected PUT /v1/me/library request: method=%s uris=%q count=%d", lastLibraryMethod, lastLibraryURIs, libraryPUTCount.Load())
	}

	// Verify caches were invalidated by SaveToLibrary.
	if _, err := c.ListPlaylists(ctx, false); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ListSavedTracks(ctx, false); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ListSavedAlbums(ctx, false); err != nil {
		t.Fatal(err)
	}
	if playlistCalls.Load() != 2 || tracksCalls.Load() != 4 || albumsCalls.Load() != 4 {
		t.Fatalf("expected all caches invalidated after SaveToLibrary, got playlists=%d tracks=%d albums=%d",
			playlistCalls.Load(), tracksCalls.Load(), albumsCalls.Load())
	}

	// CheckLibrary queries /v1/me/library/contains and maps booleans by normalized URI.
	contains, err := c.CheckLibrary(ctx, []string{"spotify:track:T1", "spotify:album:A2"})
	if err != nil {
		t.Fatalf("CheckLibrary failed: %v", err)
	}
	if lastContainsURIs != "spotify:track:T1,spotify:album:A2" || !contains["spotify:track:T1"] || contains["spotify:album:A2"] {
		t.Fatalf("unexpected CheckLibrary result: uris=%q map=%+v", lastContainsURIs, contains)
	}

	// RemoveFromLibrary sends DELETE and invalidates caches.
	removed, err := c.RemoveFromLibrary(ctx, []string{"spotify:playlist:P1"})
	if err != nil {
		t.Fatalf("RemoveFromLibrary failed: %v", err)
	}
	if !slices.Equal(removed, []string{"spotify:playlist:P1"}) || lastLibraryMethod != http.MethodDelete || libraryDELCount.Load() != 1 {
		t.Fatalf("unexpected RemoveFromLibrary result: removed=%v method=%s count=%d", removed, lastLibraryMethod, libraryDELCount.Load())
	}

	// Validation errors: empty, invalid URI, >40 URIs.
	if _, err := c.SaveToLibrary(ctx, nil); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for empty URIs, got %v", err)
	}
	if _, err := c.SaveToLibrary(ctx, []string{"not-a-uri"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for invalid URI, got %v", err)
	}
	tooMany := make([]string, 41)
	for i := range tooMany {
		tooMany[i] = "spotify:track:TrackID" + string(rune('A'+(i%26))) + string(rune('0'+(i%10)))
	}
	if _, err := c.CheckLibrary(ctx, tooMany); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for >40 URIs, got %v", err)
	}
}
