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
	if st2 := c2.Status(context.Background(), ""); !st2.Connected || !st2.TokenPersisted || st2.UserName != "Austin" {
		t.Fatalf("expected reloaded client to stay connected, got %+v", st2)
	}

	// Disconnect clears tokens and removes persisted file.
	st3, err := c2.Disconnect("")
	if err != nil {
		t.Fatalf("Disconnect failed: %v", err)
	}
	if st3.Connected || st3.TokenPersisted {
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
	pls, err := c.ListPlaylists(ctx, "", false)
	if err != nil {
		t.Fatalf("ListPlaylists failed: %v", err)
	}
	if len(pls) != 2 || pls[0].Name != "Road Trip" || pls[0].TrackCount != 12 || pls[1].TrackCount != 1 || pls[1].Subtitle != "1 track" {
		t.Fatalf("unexpected playlists: %+v", pls)
	}
	if refreshCalls.Load() != 2 {
		t.Fatalf("expected 2 refresh calls (initial + 401 retry), got %d", refreshCalls.Load())
	}

	// Verify rotated refresh token was persisted to disk in v2 format.
	raw, err := os.ReadFile(tokenPath)
	if err != nil {
		t.Fatalf("read persisted token: %v", err)
	}
	var persisted persistedTokens
	if err := json.Unmarshal(raw, &persisted); err != nil || persisted.Version != 2 || len(persisted.Accounts) != 1 || persisted.Accounts[0].RefreshToken != "ref-rotated" {
		t.Fatalf("expected rotated refresh token persisted in v2 format, got %s err=%v", raw, err)
	}

	// Second call hits cache without hitting API again.
	before := playlistCalls.Load()
	if _, err := c.ListPlaylists(ctx, "", false); err != nil {
		t.Fatalf("cached ListPlaylists failed: %v", err)
	}
	if playlistCalls.Load() != before {
		t.Fatalf("expected ListPlaylists cache hit")
	}

	// Search caps limit=10 and skips null entries cleanly.
	results, err := c.Search(ctx, "", "weezer", "all")
	if err != nil {
		t.Fatalf("Search failed: %v", err)
	}
	if searchLimit != "10" {
		t.Fatalf("expected search limit=10, got %q", searchLimit)
	}
	if len(results) != 3 || results[0].Type != "playlist" || results[1].Type != "album" || results[2].Type != "track" {
		t.Fatalf("unexpected search results: %+v", results)
	}
	if _, err := c.Search(ctx, "", "", "all"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for empty query, got %v", err)
	}
	if _, err := c.Search(ctx, "", "abc", "podcast"); !errors.Is(err, ErrInvalidArgument) {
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
	if _, err := cBroken.ListPlaylists(ctx, "", true); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("expected ErrNotConnected on invalid_grant, got %v", err)
	}
	if cBroken.Status(ctx, "").Connected {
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
			_ = r.ParseForm()
			if r.Form.Get("refresh_token") == "ref-old" {
				_, _ = io.WriteString(w, `{"access_token":"lim-tok","expires_in":3600}`)
				return
			}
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
	if stR := cReloaded.Status(ctx, ""); !stR.LibraryEnabled || len(stR.Scopes) != 8 {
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
	if stLim := cLimited.Status(ctx, ""); stLim.LibraryEnabled {
		t.Fatalf("expected LibraryEnabled=false when scope is empty, got %+v", stLim)
	}

	// Populate playlist, track, and album caches.
	if _, err := c.ListPlaylists(ctx, "", false); err != nil {
		t.Fatalf("ListPlaylists failed: %v", err)
	}
	tracks, err := c.ListSavedTracks(ctx, "", false)
	if err != nil {
		t.Fatalf("ListSavedTracks failed: %v", err)
	}
	if len(tracks) != 2 || tracks[0].Name != "Track 1" || tracks[1].Name != "Track 2" {
		t.Fatalf("unexpected tracks: %+v", tracks)
	}
	albums, err := c.ListSavedAlbums(ctx, "", false)
	if err != nil {
		t.Fatalf("ListSavedAlbums failed: %v", err)
	}
	if len(albums) != 2 || albums[0].Name != "Album 1" || albums[1].TrackCount != 5 {
		t.Fatalf("unexpected albums: %+v", albums)
	}

	// Second calls hit caches.
	if _, err := c.ListSavedTracks(ctx, "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ListSavedAlbums(ctx, "", false); err != nil {
		t.Fatal(err)
	}
	if tracksCalls.Load() != 2 || albumsCalls.Load() != 2 {
		t.Fatalf("expected cached tracks/albums (2 page calls each), got tracks=%d albums=%d", tracksCalls.Load(), albumsCalls.Load())
	}

	// SaveToLibrary triggers 401 refresh retry, sends PUT with query param uris, and invalidates caches.
	saved, err := c.SaveToLibrary(ctx, "", []string{"https://open.spotify.com/track/T1?si=1", "spotify:track:T1", "spotify:album:A1"})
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
	if _, err := c.ListPlaylists(ctx, "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ListSavedTracks(ctx, "", false); err != nil {
		t.Fatal(err)
	}
	if _, err := c.ListSavedAlbums(ctx, "", false); err != nil {
		t.Fatal(err)
	}
	if playlistCalls.Load() != 2 || tracksCalls.Load() != 4 || albumsCalls.Load() != 4 {
		t.Fatalf("expected all caches invalidated after SaveToLibrary, got playlists=%d tracks=%d albums=%d",
			playlistCalls.Load(), tracksCalls.Load(), albumsCalls.Load())
	}

	// CheckLibrary queries /v1/me/library/contains and maps booleans by normalized URI.
	contains, err := c.CheckLibrary(ctx, "", []string{"spotify:track:T1", "spotify:album:A2"})
	if err != nil {
		t.Fatalf("CheckLibrary failed: %v", err)
	}
	if lastContainsURIs != "spotify:track:T1,spotify:album:A2" || !contains["spotify:track:T1"] || contains["spotify:album:A2"] {
		t.Fatalf("unexpected CheckLibrary result: uris=%q map=%+v", lastContainsURIs, contains)
	}

	// RemoveFromLibrary sends DELETE and invalidates caches.
	removed, err := c.RemoveFromLibrary(ctx, "", []string{"spotify:playlist:P1"})
	if err != nil {
		t.Fatalf("RemoveFromLibrary failed: %v", err)
	}
	if !slices.Equal(removed, []string{"spotify:playlist:P1"}) || lastLibraryMethod != http.MethodDelete || libraryDELCount.Load() != 1 {
		t.Fatalf("unexpected RemoveFromLibrary result: removed=%v method=%s count=%d", removed, lastLibraryMethod, libraryDELCount.Load())
	}

	// Validation errors: empty, invalid URI, >40 URIs.
	if _, err := c.SaveToLibrary(ctx, "", nil); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for empty URIs, got %v", err)
	}
	if _, err := c.SaveToLibrary(ctx, "", []string{"not-a-uri"}); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for invalid URI, got %v", err)
	}
	tooMany := make([]string, 41)
	for i := range tooMany {
		tooMany[i] = "spotify:track:TrackID" + string(rune('A'+(i%26))) + string(rune('0'+(i%10)))
	}
	if _, err := c.CheckLibrary(ctx, "", tooMany); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for >40 URIs, got %v", err)
	}
}

func TestClientHistoryAndDrillDown(t *testing.T) {
	var recentCalls atomic.Int32
	var playlistsCalls atomic.Int32
	var playlistMetaCalls atomic.Int32
	var albumMetaCalls atomic.Int32
	var playlistItemsCalls atomic.Int32
	var playlistTracksCalls atomic.Int32

	allScopes := "playlist-read-private playlist-read-collaborative playlist-modify-public playlist-modify-private user-library-read user-library-modify user-follow-read user-follow-modify user-read-recently-played user-read-currently-playing"

	accURL, apiURL := newMockSpotifyServers(t, func(kind string, w http.ResponseWriter, r *http.Request) {
		if kind == "accounts" {
			_, _ = io.WriteString(w, `{"access_token":"hist-tok","refresh_token":"hist-ref","expires_in":3600,"scope":"`+allScopes+`"}`)
			return
		}

		switch r.URL.Path {
		case "/v1/me":
			_, _ = io.WriteString(w, `{"id":"u1","display_name":"Austin"}`)
		case "/v1/me/playlists":
			playlistsCalls.Add(1)
			_, _ = io.WriteString(w, `{"items":[{"id":"PLME","uri":"spotify:playlist:PLME","name":"My Library Mix","owner":{"display_name":"Austin"},"tracks":{"total":18},"images":[{"url":"https://img/plme.jpg"}]}],"next":""}`)
		case "/v1/playlists/PLNOW":
			playlistMetaCalls.Add(1)
			_, _ = io.WriteString(w, `{"id":"PLNOW","uri":"spotify:playlist:PLNOW","name":"Playing Right Now","owner":{"display_name":"Austin"},"items":{"total":42},"images":[{"url":"https://img/plnow.jpg"}]}`)
		case "/v1/playlists/PLUNLISTED":
			playlistMetaCalls.Add(1)
			_, _ = io.WriteString(w, `{"id":"PLUNLISTED","uri":"spotify:playlist:PLUNLISTED","name":"Unlisted Chill","owner":{"display_name":"Curator"},"items":{"total":24},"images":[{"url":"https://img/unlisted.jpg"}]}`)
		case "/v1/playlists/PL404":
			playlistMetaCalls.Add(1)
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":{"status":404,"message":"not found"}}`)
		case "/v1/albums/ALBINLINE":
			albumMetaCalls.Add(1)
			w.WriteHeader(http.StatusInternalServerError)
		case "/v1/me/player/currently-playing":
			_, _ = io.WriteString(w, `{"timestamp":1797280000000,"is_playing":true,"context":{"type":"playlist","uri":"spotify:playlist:PLNOW"},"item":{"id":"now1","uri":"spotify:track:NOW1","name":"Live Track","duration_ms":200000}}`)
		case "/v1/me/player/recently-played":
			recentCalls.Add(1)
			_, _ = io.WriteString(w, `{"items":[
				null,
				{"track":null,"played_at":"2026-12-14T20:05:00Z"},
				{"track":{"id":"r1","uri":"spotify:track:R1","name":"Song 1","duration_ms":210000,"artists":[{"name":"Artist R1"}],"album":{"id":"ALBR1","uri":"spotify:album:ALBR1","name":"Alb R1","total_tracks":10,"images":[{"url":"https://img/r1.jpg"}]}},"played_at":"2026-12-14T20:00:00Z","context":{"type":"playlist","uri":"spotify:user:austin:playlist:PLME"}},
				{"track":{"id":"r1b","uri":"spotify:track:R1B","name":"Song 1b","duration_ms":190000,"artists":[{"name":"Artist R1"}],"album":{"id":"ALBR1","uri":"spotify:album:ALBR1","name":"Alb R1"}},"played_at":"2026-12-14T19:55:00Z","context":{"type":"playlist","uri":"spotify:playlist:PLME"}},
				{"track":{"id":"r2","uri":"spotify:track:R2","name":"Song 2","duration_ms":180000,"artists":[{"name":"Artist R2"}],"album":{"id":"ALBINLINE","uri":"spotify:album:ALBINLINE","name":"Inline Album","total_tracks":9,"images":[{"url":"https://img/inline.jpg"}]}},"played_at":"2026-12-14T19:40:00Z","context":{"type":"album","uri":"spotify:album:ALBINLINE"}},
				{"track":{"id":"r3","uri":"spotify:track:R3","name":"Song 3","duration_ms":200000,"artists":[{"name":"Artist R3"}],"album":{"id":"ALBR3","uri":"spotify:album:ALBR3","name":"Fallback For Unlisted"}},"played_at":"2026-12-14T19:30:00Z","context":{"type":"playlist","uri":"spotify:playlist:PLUNLISTED"}},
				{"track":{"id":"r3b","uri":"spotify:track:R3B","name":"Artist Radio Song","duration_ms":185000,"artists":[{"name":"Artist Radio"}],"album":{"id":"ALBART","uri":"spotify:album:ALBART","name":"Fake Artist Album","total_tracks":11}},"played_at":"2026-12-14T19:25:00Z","context":{"type":"artist","uri":"spotify:artist:ART1"}},
				{"track":{"id":"r4","uri":"spotify:track:R4","name":"Song 4","duration_ms":175000,"artists":[{"name":"Track Artist Fallback"}],"album":{"id":"ALBNULL","uri":"spotify:album:ALBNULL","name":"Null Context Album","total_tracks":12,"images":[{"url":"https://img/nullctx.jpg"}]}},"played_at":"2026-12-14T19:20:00Z","context":null},
				{"track":{"id":"r5","uri":"spotify:track:R5","name":"Song 5","duration_ms":165000,"artists":[{"name":"Artist R5"}],"album":{"id":"ALB404FALLBACK","uri":"spotify:album:ALB404FALLBACK","name":"Recovered Album","total_tracks":7}},"played_at":"2026-12-14T19:10:00Z","context":{"type":"playlist","uri":"spotify:playlist:PL404"}}
			]}`)
		case "/v1/playlists/PLNEW/items":
			playlistItemsCalls.Add(1)
			_, _ = io.WriteString(w, `{"items":[
				null,
				{"item":null,"track":null},
				{"item":{"id":"ep1","uri":"spotify:episode:EP1","name":"Podcast Ep"}},
				{"item":{"id":"loc1","uri":"spotify:local:foo","name":"Local File"}},
				{"item":{"id":"pt1","uri":"spotify:track:PT1","name":"From Item","duration_ms":200000,"artists":[{"name":"A1"}]}},
				{"track":{"id":"pt2","uri":"spotify:track:PT2","name":"From Track","duration_ms":150000,"artists":[{"name":"A2"}]}}
			],"next":""}`)
		case "/v1/playlists/PLOLD/items":
			playlistItemsCalls.Add(1)
			w.WriteHeader(http.StatusNotFound)
			_, _ = io.WriteString(w, `{"error":{"status":404,"message":"not found"}}`)
		case "/v1/playlists/PLOLD/tracks":
			playlistTracksCalls.Add(1)
			_, _ = io.WriteString(w, `{"items":[
				{"track":{"id":"po1","uri":"spotify:track:PO1","name":"Fallback Track","duration_ms":123000,"artists":[{"name":"Fallback Artist"}]}}
			],"next":""}`)
		case "/v1/albums/ALB1":
			_, _ = io.WriteString(w, `{
				"name":"Parent Album",
				"images":[{"url":"https://img/parent.jpg"}],
				"tracks":{
					"items":[
						null,
						{"id":"at1","uri":"spotify:track:AT1","name":"Album Track 1","duration_ms":170000,"artists":[{"name":"Alb Artist"}]}
					],
					"next":"https://api.spotify.com/v1/albums/ALB1/tracks?offset=2"
				}
			}`)
		case "/v1/albums/ALB1/tracks":
			_, _ = io.WriteString(w, `{
				"items":[
					{"id":"at2","uri":"spotify:track:AT2","name":"Album Track 2","duration_ms":220000,"artists":[{"name":"Alb Artist"}]}
				],
				"next":""
			}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	c := NewClient(Config{
		ClientID:        "cid",
		ClientSecret:    "sec",
		RedirectURI:     "http://127.0.0.1:8080/api/spotify/callback",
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
	for _, wantScope := range []string{"user-read-recently-played", "user-read-currently-playing"} {
		if !slices.Contains(gotScopes, wantScope) {
			t.Fatalf("expected scope %q in auth URL scopes %v", wantScope, gotScopes)
		}
	}
	if slices.Contains(gotScopes, "user-top-read") {
		t.Fatalf("did not expect user-top-read in auth URL scopes %v", gotScopes)
	}

	st, err := c.CompleteCallback(ctx, "c1", u.Query().Get("state"))
	if err != nil {
		t.Fatalf("CompleteCallback failed: %v", err)
	}
	if !st.HistoryEnabled || !st.LibraryEnabled {
		t.Fatalf("expected HistoryEnabled=true and LibraryEnabled=true, got %+v", st)
	}

	// ListRecentlyPlayed returns currently-playing + recently-played playlists & albums only (excludes null/artist contexts and 404 playlist fallbacks).
	recent, err := c.ListRecentlyPlayed(ctx, "", false)
	if err != nil {
		t.Fatalf("ListRecentlyPlayed failed: %v", err)
	}
	if len(recent) != 4 {
		t.Fatalf("expected 4 recently played containers, got %d: %+v", len(recent), recent)
	}
	if recent[0].URI != "spotify:playlist:PLNOW" || recent[0].Name != "Playing Right Now" || recent[0].TrackCount != 42 {
		t.Fatalf("unexpected recent[0] (currently playing playlist): %+v", recent[0])
	}
	if recent[1].URI != "spotify:playlist:PLME" || recent[1].Name != "My Library Mix" || recent[1].PlayedAt != "2026-12-14T20:00:00Z" || recent[1].TrackCount != 18 {
		t.Fatalf("unexpected recent[1] (library playlist): %+v", recent[1])
	}
	if recent[2].URI != "spotify:album:ALBINLINE" || recent[2].Name != "Inline Album" || albumMetaCalls.Load() != 0 {
		t.Fatalf("unexpected recent[2] (inline album, calls=%d): %+v", albumMetaCalls.Load(), recent[2])
	}
	if recent[3].URI != "spotify:playlist:PLUNLISTED" || recent[3].Name != "Unlisted Chill" || recent[3].TrackCount != 24 {
		t.Fatalf("unexpected recent[3] (unlisted playlist): %+v", recent[3])
	}
	if playlistsCalls.Load() != 1 || playlistMetaCalls.Load() != 3 {
		t.Fatalf("expected 1 /me/playlists call and 3 playlist meta calls, got playlists=%d meta=%d", playlistsCalls.Load(), playlistMetaCalls.Load())
	}
	if _, err := c.ListRecentlyPlayed(ctx, "", false); err != nil {
		t.Fatal(err)
	}
	if recentCalls.Load() != 1 {
		t.Fatalf("expected ListRecentlyPlayed cache hit, got %d calls", recentCalls.Load())
	}

	// Force refresh reuses cached playlist metadata (PLNOW, PLUNLISTED) without re-fetching, only retrying PL404.
	if _, err := c.ListRecentlyPlayed(ctx, "", true); err != nil {
		t.Fatalf("ListRecentlyPlayed forceRefresh failed: %v", err)
	}
	if recentCalls.Load() != 2 || playlistMetaCalls.Load() != 4 {
		t.Fatalf("expected PLNOW and PLUNLISTED cached on refresh (only PL404 retried), got recentCalls=%d playlistMetaCalls=%d", recentCalls.Load(), playlistMetaCalls.Load())
	}

	// RecordPlayed tracks local playlist/album plays, ignores tracks, enriches from cache, updates warm recentCache in-place, and sorts first.
	c.RecordPlayed("", Item{URI: "spotify:track:IGNORED", Name: "Ignored Track"})
	c.RecordPlayed("", Item{
		URI:      "https://open.spotify.com/album/LOCALB1?si=xyz",
		Name:     "Locally Played Album",
		Subtitle: "Local Artist · 11 tracks",
		ImageURL: "https://img/local.jpg",
	})
	c.RecordPlayed("", Item{URI: "spotify:playlist:PLME", Name: ""}) // Enriched from playlistCache
	withLocal, err := c.ListRecentlyPlayed(ctx, "", false)
	if err != nil {
		t.Fatalf("ListRecentlyPlayed after RecordPlayed failed: %v", err)
	}
	if recentCalls.Load() != 2 {
		t.Fatalf("expected RecordPlayed to update warm recentCache without extra API call, got %d calls", recentCalls.Load())
	}
	if len(withLocal) != 5 {
		t.Fatalf("expected 5 items after RecordPlayed, got %d: %+v", len(withLocal), withLocal)
	}
	if withLocal[0].URI != "spotify:playlist:PLME" || withLocal[1].URI != "spotify:album:LOCALB1" {
		t.Fatalf("expected PLME then LOCALB1 at top of recently played, got %+v", withLocal[:2])
	}

	// ListPlaylistTracks supports both item & track, skips non-tracks, falls back on 404, validates ID.
	plTracks, err := c.ListPlaylistTracks(ctx, "", "PLNEW")
	if err != nil {
		t.Fatalf("ListPlaylistTracks PLNEW failed: %v", err)
	}
	if len(plTracks) != 2 || plTracks[0].URI != "spotify:track:PT1" || plTracks[1].URI != "spotify:track:PT2" {
		t.Fatalf("unexpected PLNEW tracks: %+v", plTracks)
	}
	plFallback, err := c.ListPlaylistTracks(ctx, "", "PLOLD")
	if err != nil {
		t.Fatalf("ListPlaylistTracks PLOLD fallback failed: %v", err)
	}
	if len(plFallback) != 1 || plFallback[0].URI != "spotify:track:PO1" || playlistTracksCalls.Load() != 1 {
		t.Fatalf("unexpected PLOLD fallback result: items=%+v calls=%d", plFallback, playlistTracksCalls.Load())
	}
	if _, err := c.ListPlaylistTracks(ctx, "", "bad-id!"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for invalid playlist id, got %v", err)
	}

	// ListAlbumTracks attaches parent album name/image and paginates.
	albTracks, err := c.ListAlbumTracks(ctx, "", "ALB1")
	if err != nil {
		t.Fatalf("ListAlbumTracks failed: %v", err)
	}
	if len(albTracks) != 2 || albTracks[0].ImageURL != "https://img/parent.jpg" ||
		!strings.Contains(albTracks[0].Subtitle, "Parent Album") || albTracks[1].URI != "spotify:track:AT2" {
		t.Fatalf("unexpected album tracks: %+v", albTracks)
	}
	if _, err := c.ListAlbumTracks(ctx, "", "../bad"); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for invalid album id, got %v", err)
	}

	// Disconnect clears accounts and caches.
	if _, err := c.Disconnect(""); err != nil {
		t.Fatalf("Disconnect failed: %v", err)
	}
	c.mu.RLock()
	acctLen := len(c.accounts)
	c.mu.RUnlock()
	if acctLen != 0 {
		t.Fatalf("expected Disconnect to clear accounts, got len=%d", acctLen)
	}
}

func TestClientLocalRecentPersistenceAndCurrentlyPlayingErrors(t *testing.T) {
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, ".spotify-token.json")
	recentFile := filepath.Join(dir, ".spotify-recent.json")

	var curStatus atomic.Int32
	curStatus.Store(http.StatusNoContent)

	accURL, apiURL := newMockSpotifyServers(t, func(kind string, w http.ResponseWriter, r *http.Request) {
		if kind == "accounts" {
			_, _ = io.WriteString(w, `{"access_token":"tok","refresh_token":"ref","expires_in":3600}`)
			return
		}
		switch r.URL.Path {
		case "/v1/me/player/currently-playing":
			st := int(curStatus.Load())
			w.WriteHeader(st)
			if st == http.StatusUnauthorized {
				_, _ = io.WriteString(w, `{"error":{"status":401,"message":"Permissions missing"}}`)
			}
		case "/v1/me/player/recently-played":
			_, _ = io.WriteString(w, `{"items":[]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	c1 := NewClient(Config{
		ClientID:        "cid",
		ClientSecret:    "sec",
		RedirectURI:     "http://127.0.0.1:8080/api/spotify/callback",
		RefreshToken:    "ref",
		TokenFile:       tokenFile,
		AccountsBaseURL: accURL,
		APIBaseURL:      apiURL,
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	if c1.cfg.RecentFile != recentFile {
		t.Fatalf("expected derived recent file %q, got %q", recentFile, c1.cfg.RecentFile)
	}

	c1.RecordPlayed("", Item{
		URI:        "spotify:playlist:SONOS1",
		Name:       "Sonos Morning Mix",
		Subtitle:   "Austin · 25 tracks",
		ImageURL:   "https://img/sonos1.jpg",
		TrackCount: 25,
	})

	if _, err := os.Stat(recentFile); err != nil {
		t.Fatalf("expected recent file %q to exist after RecordPlayed: %v", recentFile, err)
	}

	// Non-dot TokenFile derives non-dot sibling spotify-recent.json.
	if got := deriveRecentFile(filepath.Join(dir, "spotify-token.json")); got != filepath.Join(dir, "spotify-recent.json") {
		t.Fatalf("unexpected derived non-dot recent file: %q", got)
	}

	// Fresh client loads persisted localRecent and tolerates 204 and 401 from currently-playing.
	c2 := NewClient(Config{
		ClientID:        "cid",
		ClientSecret:    "sec",
		RedirectURI:     "http://127.0.0.1:8080/api/spotify/callback",
		RefreshToken:    "ref",
		TokenFile:       tokenFile,
		AccountsBaseURL: accURL,
		APIBaseURL:      apiURL,
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	ctx := context.Background()
	items, err := c2.ListRecentlyPlayed(ctx, "", false)
	if err != nil {
		t.Fatalf("ListRecentlyPlayed with 204 currently-playing failed: %v", err)
	}
	if len(items) != 1 || items[0].URI != "spotify:playlist:SONOS1" || items[0].Name != "Sonos Morning Mix" {
		t.Fatalf("expected persisted SONOS1 item after restart, got %+v", items)
	}

	curStatus.Store(http.StatusUnauthorized)
	items, err = c2.ListRecentlyPlayed(ctx, "", true)
	if err != nil {
		t.Fatalf("ListRecentlyPlayed with 401 currently-playing should be best-effort, got: %v", err)
	}
	if len(items) != 1 || items[0].URI != "spotify:playlist:SONOS1" {
		t.Fatalf("expected SONOS1 preserved when currently-playing returns 401, got %+v", items)
	}

	// Disconnect removes persisted recent file.
	if _, err := c2.Disconnect(""); err != nil {
		t.Fatalf("Disconnect failed: %v", err)
	}
	if _, err := os.Stat(recentFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected Disconnect to delete recent file, got stat err=%v", err)
	}
}

func TestClientMultiAccountLifecycleAndIsolation(t *testing.T) {
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, "tokens.json")
	recentFile := filepath.Join(dir, "recent.json")

	var u2Revoked atomic.Bool
	fullScopes := "playlist-read-private user-library-read user-library-modify playlist-modify-public playlist-modify-private user-read-recently-played user-read-currently-playing"

	accURL, apiURL := newMockSpotifyServers(t, func(kind string, w http.ResponseWriter, r *http.Request) {
		if kind == "accounts" {
			_ = r.ParseForm()
			switch r.Form.Get("code") {
			case "code-u1":
				_, _ = io.WriteString(w, `{"access_token":"tok-u1","refresh_token":"ref-u1","expires_in":3600,"scope":"`+fullScopes+`"}`)
			case "code-u1-reauth":
				_, _ = io.WriteString(w, `{"access_token":"tok-u1-new","refresh_token":"ref-u1-new","expires_in":3600,"scope":"`+fullScopes+`"}`)
			case "code-u2":
				_, _ = io.WriteString(w, `{"access_token":"tok-u2","refresh_token":"ref-u2","expires_in":3600,"scope":"playlist-read-private"}`)
			default:
				if r.Form.Get("grant_type") == "refresh_token" {
					switch r.Form.Get("refresh_token") {
					case "ref-u1", "ref-u1-new":
						_, _ = io.WriteString(w, `{"access_token":"tok-u1-ref","expires_in":3600}`)
					case "ref-u2":
						if u2Revoked.Load() {
							w.WriteHeader(http.StatusBadRequest)
							_, _ = io.WriteString(w, `{"error":"invalid_grant","error_description":"revoked"}`)
							return
						}
						_, _ = io.WriteString(w, `{"access_token":"tok-u2-ref","expires_in":3600}`)
					default:
						w.WriteHeader(http.StatusBadRequest)
						_, _ = io.WriteString(w, `{"error":"invalid_grant"}`)
					}
					return
				}
				w.WriteHeader(http.StatusBadRequest)
			}
			return
		}

		auth := r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/v1/me":
			switch auth {
			case "Bearer tok-u1", "Bearer tok-u1-new", "Bearer tok-u1-ref":
				_, _ = io.WriteString(w, `{"id":"u1","display_name":"Austin"}`)
			case "Bearer tok-u2", "Bearer tok-u2-ref":
				_, _ = io.WriteString(w, `{"id":"u2","display_name":"Alex"}`)
			default:
				w.WriteHeader(http.StatusUnauthorized)
			}
		case "/v1/me/playlists":
			switch auth {
			case "Bearer tok-u1", "Bearer tok-u1-new", "Bearer tok-u1-ref":
				_, _ = io.WriteString(w, `{"items":[{"id":"p1","uri":"spotify:playlist:P1","name":"Austin Mix"}],"next":""}`)
			case "Bearer tok-u2", "Bearer tok-u2-ref":
				_, _ = io.WriteString(w, `{"items":[{"id":"p2","uri":"spotify:playlist:P2","name":"Alex Mix"}],"next":""}`)
			default:
				w.WriteHeader(http.StatusUnauthorized)
			}
		case "/v1/me/player/currently-playing":
			w.WriteHeader(http.StatusNoContent)
		case "/v1/me/player/recently-played":
			_, _ = io.WriteString(w, `{"items":[]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	c := NewClient(Config{
		ClientID:        "cid",
		ClientSecret:    "sec",
		RedirectURI:     "http://127.0.0.1:8080/api/spotify/callback",
		TokenFile:       tokenFile,
		RecentFile:      recentFile,
		AccountsBaseURL: accURL,
		APIBaseURL:      apiURL,
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	ctx := context.Background()

	// StartAuth includes show_dialog=true so household members can sign in as different users.
	auth1, _, err := c.StartAuth()
	if err != nil {
		t.Fatalf("StartAuth 1 failed: %v", err)
	}
	uAuth1, _ := url.Parse(auth1)
	if uAuth1.Query().Get("show_dialog") != "true" {
		t.Fatalf("expected show_dialog=true in auth URL %q", auth1)
	}
	st1, err := c.CompleteCallback(ctx, "code-u1", uAuth1.Query().Get("state"))
	if err != nil {
		t.Fatalf("CompleteCallback u1 failed: %v", err)
	}
	if !st1.Connected || st1.ActiveAccountID != "u1" || st1.DefaultAccountID != "u1" || len(st1.Accounts) != 1 {
		t.Fatalf("unexpected st1: %+v", st1)
	}

	// Connect second account u2.
	auth2, _, _ := c.StartAuth()
	uAuth2, _ := url.Parse(auth2)
	st2, err := c.CompleteCallback(ctx, "code-u2", uAuth2.Query().Get("state"))
	if err != nil {
		t.Fatalf("CompleteCallback u2 failed: %v", err)
	}
	if !st2.Connected || st2.ActiveAccountID != "u2" || st2.DefaultAccountID != "u1" || len(st2.Accounts) != 2 {
		t.Fatalf("unexpected st2: %+v", st2)
	}
	if st2.Accounts[0].ID != "u1" || !st2.Accounts[0].Default || !st2.Accounts[0].LibraryEnabled ||
		st2.Accounts[1].ID != "u2" || st2.Accounts[1].Default || st2.Accounts[1].LibraryEnabled {
		t.Fatalf("unexpected accounts slice: %+v", st2.Accounts)
	}

	// Verify per-account playlists and local recent isolation.
	pls1, err := c.ListPlaylists(ctx, "u1", false)
	if err != nil || len(pls1) != 1 || pls1[0].Name != "Austin Mix" {
		t.Fatalf("expected u1 playlist Austin Mix, got %+v err=%v", pls1, err)
	}
	pls2, err := c.ListPlaylists(ctx, "u2", false)
	if err != nil || len(pls2) != 1 || pls2[0].Name != "Alex Mix" {
		t.Fatalf("expected u2 playlist Alex Mix, got %+v err=%v", pls2, err)
	}
	c.RecordPlayed("u1", Item{URI: "spotify:playlist:U1REC", Name: "U1 Recent"})
	c.RecordPlayed("u2", Item{URI: "spotify:playlist:U2REC", Name: "U2 Recent"})

	rec1, err := c.ListRecentlyPlayed(ctx, "u1", false)
	if err != nil || len(rec1) != 1 || rec1[0].URI != "spotify:playlist:U1REC" {
		t.Fatalf("unexpected u1 recent: %+v err=%v", rec1, err)
	}
	rec2, err := c.ListRecentlyPlayed(ctx, "u2", false)
	if err != nil || len(rec2) != 1 || rec2[0].URI != "spotify:playlist:U2REC" {
		t.Fatalf("unexpected u2 recent: %+v err=%v", rec2, err)
	}

	// Reconnecting u1 updates in place without duplicating u1 and preserves u1 localRecent.
	authRe, _, _ := c.StartAuth()
	uAuthRe, _ := url.Parse(authRe)
	stRe, err := c.CompleteCallback(ctx, "code-u1-reauth", uAuthRe.Query().Get("state"))
	if err != nil {
		t.Fatalf("CompleteCallback u1 reauth failed: %v", err)
	}
	if len(stRe.Accounts) != 2 || stRe.ActiveAccountID != "u1" {
		t.Fatalf("expected 2 accounts after u1 reauth, got %+v", stRe)
	}
	rec1After, err := c.ListRecentlyPlayed(ctx, "u1", false)
	if err != nil || len(rec1After) != 1 || rec1After[0].URI != "spotify:playlist:U1REC" {
		t.Fatalf("expected u1 localRecent preserved after reauth, got %+v err=%v", rec1After, err)
	}

	// Unknown account returns ErrAccountNotFound on data methods and falls back to default on Status.
	if _, err := c.ListPlaylists(ctx, "missing", false); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("expected ErrAccountNotFound on ListPlaylists, got %v", err)
	}
	if _, err := c.Search(ctx, "missing", "foo", "all"); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("expected ErrAccountNotFound on Search, got %v", err)
	}
	if _, err := c.ListSavedTracks(ctx, "missing", false); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("expected ErrAccountNotFound on ListSavedTracks, got %v", err)
	}
	if _, err := c.ListSavedAlbums(ctx, "missing", false); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("expected ErrAccountNotFound on ListSavedAlbums, got %v", err)
	}
	if _, err := c.ListRecentlyPlayed(ctx, "missing", false); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("expected ErrAccountNotFound on ListRecentlyPlayed, got %v", err)
	}
	if _, err := c.ListPlaylistTracks(ctx, "missing", "P1"); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("expected ErrAccountNotFound on ListPlaylistTracks, got %v", err)
	}
	if _, err := c.ListAlbumTracks(ctx, "missing", "A1"); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("expected ErrAccountNotFound on ListAlbumTracks, got %v", err)
	}
	if _, err := c.SaveToLibrary(ctx, "missing", []string{"spotify:track:T1"}); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("expected ErrAccountNotFound on SaveToLibrary, got %v", err)
	}
	if _, err := c.RemoveFromLibrary(ctx, "missing", []string{"spotify:track:T1"}); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("expected ErrAccountNotFound on RemoveFromLibrary, got %v", err)
	}
	if _, err := c.CheckLibrary(ctx, "missing", []string{"spotify:track:T1"}); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("expected ErrAccountNotFound on CheckLibrary, got %v", err)
	}
	if stFallback := c.Status(ctx, "missing"); stFallback.ActiveAccountID != "u1" {
		t.Fatalf("expected Status fallback to default u1, got %+v", stFallback)
	}

	// SetDefaultAccount updates default and persists across reload.
	if _, err := c.SetDefaultAccount(""); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for empty SetDefaultAccount, got %v", err)
	}
	if _, err := c.SetDefaultAccount("missing"); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("expected ErrAccountNotFound for unknown SetDefaultAccount, got %v", err)
	}
	stDef, err := c.SetDefaultAccount("u2")
	if err != nil || stDef.DefaultAccountID != "u2" || stDef.ActiveAccountID != "u2" {
		t.Fatalf("SetDefaultAccount u2 failed: %+v err=%v", stDef, err)
	}

	cReload := NewClient(Config{
		ClientID:        "cid",
		ClientSecret:    "sec",
		RedirectURI:     "http://127.0.0.1:8080/api/spotify/callback",
		TokenFile:       tokenFile,
		RecentFile:      recentFile,
		AccountsBaseURL: accURL,
		APIBaseURL:      apiURL,
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	stReload := cReload.Status(ctx, "")
	if stReload.DefaultAccountID != "u2" || stReload.ActiveAccountID != "u2" || len(stReload.Accounts) != 2 {
		t.Fatalf("unexpected status after reload: %+v", stReload)
	}

	// invalid_grant on u2 removes only u2 and promotes u1 to default.
	u2Revoked.Store(true)
	cReload.mu.Lock()
	cReload.accounts["u2"].accessToken = ""
	cReload.mu.Unlock()
	if _, err := cReload.ListPlaylists(ctx, "u2", true); !errors.Is(err, ErrNotConnected) {
		t.Fatalf("expected ErrNotConnected on revoked u2, got %v", err)
	}
	stAfterRevoke := cReload.Status(ctx, "")
	if !stAfterRevoke.Connected || len(stAfterRevoke.Accounts) != 1 || stAfterRevoke.DefaultAccountID != "u1" {
		t.Fatalf("expected only u1 remaining and default after u2 invalid_grant, got %+v", stAfterRevoke)
	}

	// Re-add u2, then Disconnect("u1") promotes u2 to default, and Disconnect("") clears all.
	u2Revoked.Store(false)
	auth2b, _, _ := cReload.StartAuth()
	uAuth2b, _ := url.Parse(auth2b)
	if _, err := cReload.CompleteCallback(ctx, "code-u2", uAuth2b.Query().Get("state")); err != nil {
		t.Fatalf("re-adding u2 failed: %v", err)
	}
	stAfterDel1, err := cReload.Disconnect("u1")
	if err != nil {
		t.Fatalf("Disconnect(u1) failed: %v", err)
	}
	if !stAfterDel1.Connected || len(stAfterDel1.Accounts) != 1 || stAfterDel1.DefaultAccountID != "u2" {
		t.Fatalf("expected u2 promoted to default after Disconnect(u1), got %+v", stAfterDel1)
	}
	if _, err := cReload.Disconnect("missing"); !errors.Is(err, ErrAccountNotFound) {
		t.Fatalf("expected ErrAccountNotFound on Disconnect(missing), got %v", err)
	}
	stCleared, err := cReload.Disconnect("")
	if err != nil || stCleared.Connected || len(stCleared.Accounts) != 0 {
		t.Fatalf("expected all accounts cleared after Disconnect(\"\"), got %+v err=%v", stCleared, err)
	}
	if _, err := os.Stat(tokenFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected tokenFile removed after Disconnect(\"\"), got err=%v", err)
	}
	if _, err := os.Stat(recentFile); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected recentFile removed after Disconnect(\"\"), got err=%v", err)
	}
}

func TestClientLegacyV1Migration(t *testing.T) {
	dir := t.TempDir()
	tokenFile := filepath.Join(dir, ".spotify-token.json")
	recentFile := filepath.Join(dir, ".spotify-recent.json")

	if err := os.WriteFile(tokenFile, []byte(`{"refresh_token":"ref-legacy","user_name":"Legacy User","scope":"user-library-read"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(recentFile, []byte(`{"items":[{"uri":"spotify:playlist:OLD1","name":"Old Mix"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}

	accURL, apiURL := newMockSpotifyServers(t, func(kind string, w http.ResponseWriter, r *http.Request) {
		if kind == "accounts" {
			_, _ = io.WriteString(w, `{"access_token":"tok-legacy","expires_in":3600}`)
			return
		}
		switch r.URL.Path {
		case "/v1/me":
			_, _ = io.WriteString(w, `{"id":"u-legacy","display_name":"Legacy User"}`)
		case "/v1/me/player/recently-played":
			_, _ = io.WriteString(w, `{"items":[]}`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	c := NewClient(Config{
		ClientID:        "cid",
		ClientSecret:    "sec",
		RedirectURI:     "http://127.0.0.1:8080/api/spotify/callback",
		TokenFile:       tokenFile,
		AccountsBaseURL: accURL,
		APIBaseURL:      apiURL,
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
	})

	ctx := context.Background()
	st := c.Status(ctx, "")
	if !st.Connected || st.ActiveAccountID != "u-legacy" || st.DefaultAccountID != "u-legacy" || st.UserName != "Legacy User" {
		t.Fatalf("expected legacy account migrated to u-legacy, got %+v", st)
	}

	// Reload from migrated v2 files and verify recent item preserved under u-legacy.
	c2 := NewClient(Config{
		ClientID:        "cid",
		ClientSecret:    "sec",
		RedirectURI:     "http://127.0.0.1:8080/api/spotify/callback",
		TokenFile:       tokenFile,
		AccountsBaseURL: accURL,
		APIBaseURL:      apiURL,
		Logger:          slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	st2 := c2.Status(ctx, "")
	if !st2.Connected || st2.ActiveAccountID != "u-legacy" || len(st2.Accounts) != 1 {
		t.Fatalf("expected migrated v2 token file on reload, got %+v", st2)
	}
	rec, err := c2.ListRecentlyPlayed(ctx, "u-legacy", false)
	if err != nil || len(rec) != 1 || rec[0].URI != "spotify:playlist:OLD1" {
		t.Fatalf("expected legacy recent item migrated under u-legacy, got %+v err=%v", rec, err)
	}
}
