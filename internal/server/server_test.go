package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/waustinlynn/homeautomation/internal/sonos"
	"github.com/waustinlynn/homeautomation/internal/spotify"
)

type stubSonosService struct {
	state       sonos.State
	stateErr    error
	stations    []sonos.Station
	stationsErr error
	queue       sonos.Queue
	queueErr    error

	playErr           error
	playSpotifyErr    error
	playTracksErr     error
	playbackErr       error
	playModeErr       error
	seekErr           error
	playQueueErr      error
	removeQueueErr    error
	clearQueueErr     error
	volumeErr         error
	joinErr           error
	ungroupErr        error
	setGroupErr       error

	lastSpeakerID    string
	lastStationID    string
	lastSpotifyURI   string
	lastSpotifyTitle string
	lastQueueOnly    bool
	lastShuffle      bool
	lastTracks       []sonos.SpotifyTrack
	lastAction       string
	lastPlayMode     string
	lastSeekMs       int64
	lastQueuePos     int
	queueCleared     bool
	lastVolume       int
	lastCoordID      string
	lastMembers      []string
}

func (s *stubSonosService) GetState(_ context.Context, _ bool) (sonos.State, error) {
	return s.state, s.stateErr
}

func (s *stubSonosService) ListStations(_ context.Context, _ bool) ([]sonos.Station, error) {
	return s.stations, s.stationsErr
}

func (s *stubSonosService) PlayStation(_ context.Context, speakerID, stationID string) error {
	s.lastSpeakerID = speakerID
	s.lastStationID = stationID
	return s.playErr
}

func (s *stubSonosService) PlaySpotify(_ context.Context, speakerID, spotifyURI, title string, queueOnly, shuffle bool) error {
	s.lastSpeakerID = speakerID
	s.lastSpotifyURI = spotifyURI
	s.lastSpotifyTitle = title
	s.lastQueueOnly = queueOnly
	s.lastShuffle = shuffle
	return s.playSpotifyErr
}

func (s *stubSonosService) PlaySpotifyTracks(_ context.Context, speakerID string, tracks []sonos.SpotifyTrack, queueOnly, shuffle bool) (int, error) {
	s.lastSpeakerID = speakerID
	s.lastTracks = tracks
	s.lastQueueOnly = queueOnly
	s.lastShuffle = shuffle
	if s.playTracksErr != nil {
		return 0, s.playTracksErr
	}
	return len(tracks), nil
}

func (s *stubSonosService) ControlPlayback(_ context.Context, speakerID, action string) error {
	s.lastSpeakerID = speakerID
	s.lastAction = action
	return s.playbackErr
}

func (s *stubSonosService) SetPlayMode(_ context.Context, speakerID, playMode string) error {
	s.lastSpeakerID = speakerID
	s.lastPlayMode = playMode
	return s.playModeErr
}

func (s *stubSonosService) Seek(_ context.Context, speakerID string, positionMs int64) error {
	s.lastSpeakerID = speakerID
	s.lastSeekMs = positionMs
	return s.seekErr
}

func (s *stubSonosService) GetQueue(_ context.Context, speakerID string) (sonos.Queue, error) {
	s.lastSpeakerID = speakerID
	return s.queue, s.queueErr
}

func (s *stubSonosService) PlayQueueTrack(_ context.Context, speakerID string, position int) error {
	s.lastSpeakerID = speakerID
	s.lastQueuePos = position
	return s.playQueueErr
}

func (s *stubSonosService) RemoveQueueTrack(_ context.Context, speakerID string, position int) error {
	s.lastSpeakerID = speakerID
	s.lastQueuePos = position
	return s.removeQueueErr
}

func (s *stubSonosService) ClearQueue(_ context.Context, speakerID string) error {
	s.lastSpeakerID = speakerID
	s.queueCleared = true
	return s.clearQueueErr
}

func (s *stubSonosService) SetVolume(_ context.Context, speakerID string, volume int) error {
	s.lastSpeakerID = speakerID
	s.lastVolume = volume
	return s.volumeErr
}

func (s *stubSonosService) JoinGroup(_ context.Context, speakerID, targetID string) (sonos.State, error) {
	s.lastSpeakerID = speakerID
	s.lastCoordID = targetID
	return s.state, s.joinErr
}

func (s *stubSonosService) Ungroup(_ context.Context, speakerID string) (sonos.State, error) {
	s.lastSpeakerID = speakerID
	return s.state, s.ungroupErr
}

func (s *stubSonosService) SetGroup(_ context.Context, coordinatorID string, memberIDs []string) (sonos.State, error) {
	s.lastCoordID = coordinatorID
	s.lastMembers = memberIDs
	return s.state, s.setGroupErr
}

type stubSpotifyService struct {
	status      spotify.Status
	authURL     string
	redirectURI string
	authErr     error
	completeErr error
	playlists   []spotify.Item
	playlistErr error
	tracks      []spotify.Item
	tracksErr   error
	albums         []spotify.Item
	albumsErr      error
	recent         []spotify.Item
	recentErr      error
	topTracks      []spotify.Item
	topTracksErr   error
	playlistTracks []spotify.Item
	playlistTrErr  error
	albumTracks    []spotify.Item
	albumTrErr     error
	savedMap       map[string]bool
	containsErr    error
	saveErr        error
	removeErr      error
	searchRes      []spotify.Item
	searchErr      error

	lastCode        string
	lastState       string
	lastCallbackURL string
	lastTopRange    string
	lastPlaylistID  string
	lastAlbumID     string
	lastSearchQ     string
	lastSearchType  string
	lastSavedURIs   []string
	lastRemovedURIs []string
	lastCheckedURIs []string
	lastRecorded    spotify.Item
	recordedCount   int
	disconnected    bool
}

func (s *stubSpotifyService) Status(_ context.Context) spotify.Status {
	return s.status
}

func (s *stubSpotifyService) StartAuth() (string, string, error) {
	return s.authURL, s.redirectURI, s.authErr
}

func (s *stubSpotifyService) CompleteCallback(_ context.Context, code, state string) (spotify.Status, error) {
	s.lastCode = code
	s.lastState = state
	return s.status, s.completeErr
}

func (s *stubSpotifyService) CompleteFromURL(_ context.Context, rawURL string) (spotify.Status, error) {
	s.lastCallbackURL = rawURL
	return s.status, s.completeErr
}

func (s *stubSpotifyService) Disconnect() spotify.Status {
	s.disconnected = true
	st := s.status
	st.Connected = false
	return st
}

func (s *stubSpotifyService) ListPlaylists(_ context.Context, _ bool) ([]spotify.Item, error) {
	return s.playlists, s.playlistErr
}

func (s *stubSpotifyService) ListSavedTracks(_ context.Context, _ bool) ([]spotify.Item, error) {
	return s.tracks, s.tracksErr
}

func (s *stubSpotifyService) ListSavedAlbums(_ context.Context, _ bool) ([]spotify.Item, error) {
	return s.albums, s.albumsErr
}

func (s *stubSpotifyService) ListRecentlyPlayed(_ context.Context, _ bool) ([]spotify.Item, error) {
	return s.recent, s.recentErr
}

func (s *stubSpotifyService) RecordPlayed(item spotify.Item) {
	s.lastRecorded = item
	s.recordedCount++
}

func (s *stubSpotifyService) ListTopTracks(_ context.Context, timeRange string, _ bool) ([]spotify.Item, error) {
	s.lastTopRange = timeRange
	return s.topTracks, s.topTracksErr
}

func (s *stubSpotifyService) ListPlaylistTracks(_ context.Context, playlistID string) ([]spotify.Item, error) {
	s.lastPlaylistID = playlistID
	return s.playlistTracks, s.playlistTrErr
}

func (s *stubSpotifyService) ListAlbumTracks(_ context.Context, albumID string) ([]spotify.Item, error) {
	s.lastAlbumID = albumID
	return s.albumTracks, s.albumTrErr
}

func (s *stubSpotifyService) SaveToLibrary(_ context.Context, uris []string) ([]string, error) {
	s.lastSavedURIs = uris
	return uris, s.saveErr
}

func (s *stubSpotifyService) RemoveFromLibrary(_ context.Context, uris []string) ([]string, error) {
	s.lastRemovedURIs = uris
	return uris, s.removeErr
}

func (s *stubSpotifyService) CheckLibrary(_ context.Context, uris []string) (map[string]bool, error) {
	s.lastCheckedURIs = uris
	return s.savedMap, s.containsErr
}

func (s *stubSpotifyService) Search(_ context.Context, query, itemType string) ([]spotify.Item, error) {
	s.lastSearchQ = query
	s.lastSearchType = itemType
	return s.searchRes, s.searchErr
}

func newTestHandlerWithServices(sonosSvc SonosService, spotifySvc SpotifyService) http.Handler {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	info := BuildInfo{
		Version:   "v0.1.0",
		Commit:    "abc1234",
		StartedAt: time.Now().Add(-5 * time.Second),
		Hostname:  "pi5-test",
	}
	return NewHandler(info, sonosSvc, spotifySvc, logger)
}

func newTestHandlerWithSonos(svc SonosService) http.Handler {
	return newTestHandlerWithServices(svc, nil)
}

func newTestHandler() http.Handler {
	return newTestHandlerWithServices(nil, nil)
}

func TestGetIndex(t *testing.T) {
	h := newTestHandler()
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", rec.Code)
	}
	ct := rec.Header().Get("Content-Type")
	if !strings.Contains(ct, "text/html") {
		t.Fatalf("expected text/html content type, got %q", ct)
	}
	body := rec.Body.String()
	for _, want := range []string{"Home Automation", "Music", "System", `href="/system"`, "Sonos Speakers", "Spotify", "spotify-target-select", "Sonos Stations", "/static/app.js"} {
		if !strings.Contains(body, want) {
			t.Errorf("expected body to contain %q", want)
		}
	}
	if strings.Contains(body, "System Info") {
		t.Errorf("did not expect Music page body to contain %q", "System Info")
	}
	npIdx := strings.Index(body, `id="sonos-now-playing"`)
	groupsIdx := strings.Index(body, `id="groups-list"`)
	if npIdx <= 0 || groupsIdx <= 0 || npIdx >= groupsIdx {
		t.Errorf("expected sonos-now-playing (%d) to appear before groups-list (%d)", npIdx, groupsIdx)
	}
}

func TestGetSystem(t *testing.T) {
	h := newTestHandler()
	req := httptest.NewRequest(http.MethodGet, "/system", nil)
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", rec.Code)
	}
	ct := rec.Header().Get("Content-Type")
	if !strings.Contains(ct, "text/html") {
		t.Fatalf("expected text/html content type, got %q", ct)
	}
	body := rec.Body.String()
	for _, want := range []string{"System", "Spotify Account", "System Info", "v0.1.0", "pi5-test", "abc1234", "/static/system.js"} {
		if !strings.Contains(body, want) {
			t.Errorf("expected body to contain %q", want)
		}
	}
}

func TestLegacyPageRedirects(t *testing.T) {
	h := newTestHandler()
	for _, tc := range []struct {
		path string
		want string
	}{
		{"/spotify", "/"},
		{"/spotify?spotify=connected", "/?spotify=connected"},
		{"/account", "/system"},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, tc.path, nil))
		if rec.Code != http.StatusFound || rec.Header().Get("Location") != tc.want {
			t.Errorf("%s expected 302 Location %q, got code=%d loc=%q", tc.path, tc.want, rec.Code, rec.Header().Get("Location"))
		}
	}
}

func TestStaticAssets(t *testing.T) {
	h := newTestHandler()
	for _, tc := range []struct {
		path string
		ct   string
	}{
		{"/static/style.css", "text/css"},
		{"/static/app.js", "javascript"},
		{"/static/system.js", "javascript"},
	} {
		req := httptest.NewRequest(http.MethodGet, tc.path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s expected 200, got %d", tc.path, rec.Code)
		}
		if !strings.Contains(rec.Header().Get("Content-Type"), tc.ct) {
			t.Fatalf("%s expected content type containing %q, got %q", tc.path, tc.ct, rec.Header().Get("Content-Type"))
		}
	}
	for _, removed := range []string{"/static/spotify.js", "/static/account.js"} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, removed, nil))
		if rec.Code != http.StatusNotFound {
			t.Fatalf("%s expected 404 after removal, got %d", removed, rec.Code)
		}
	}
}

func TestGetHealthz(t *testing.T) {
	h := newTestHandler()
	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("expected status 200, got %d", rec.Code)
	}
	ct := rec.Header().Get("Content-Type")
	if !strings.Contains(ct, "application/json") {
		t.Fatalf("expected application/json content type, got %q", ct)
	}

	var resp healthResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode healthz JSON: %v", err)
	}
	if resp.Status != "ok" {
		t.Errorf("expected status ok, got %q", resp.Status)
	}
	if resp.Version != "v0.1.0" {
		t.Errorf("expected version v0.1.0, got %q", resp.Version)
	}
	if resp.Commit != "abc1234" {
		t.Errorf("expected commit abc1234, got %q", resp.Commit)
	}
	if resp.UptimeSeconds < 0 {
		t.Errorf("expected uptime_seconds >= 0, got %v", resp.UptimeSeconds)
	}
}

func TestGetNotFound(t *testing.T) {
	h := newTestHandler()
	req := httptest.NewRequest(http.MethodGet, "/nonexistent", nil)
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected status 404, got %d", rec.Code)
	}
}

func TestPostHealthzMethodNotAllowed(t *testing.T) {
	h := newTestHandler()
	req := httptest.NewRequest(http.MethodPost, "/healthz", nil)
	rec := httptest.NewRecorder()

	h.ServeHTTP(rec, req)

	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("expected status 405, got %d", rec.Code)
	}
}

func TestSonosAPIEndpoints(t *testing.T) {
	svc := &stubSonosService{
		state: sonos.State{
			Speakers: []sonos.Speaker{{ID: "RINCON_1", Name: "Living Room", IP: "192.168.1.10", Port: 1400, Volume: 30}},
			Groups:   []sonos.Group{{ID: "G1", CoordinatorID: "RINCON_1", CoordinatorName: "Living Room", MemberIDs: []string{"RINCON_1"}}},
		},
		stations: []sonos.Station{{ID: "FV:2/1", Title: "KEXP", Source: "favorite", URI: "x-sonosapi-stream:s1"}},
	}
	h := newTestHandlerWithSonos(svc)

	// GET state
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/sonos/state", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET state status=%d body=%s", rec.Code, rec.Body.String())
	}

	// GET stations
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/sonos/stations", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET stations status=%d", rec.Code)
	}

	// POST play-station
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/sonos/play-station",
		bytes.NewBufferString(`{"speaker_id":"RINCON_1","station_id":"FV:2/1"}`)))
	if rec.Code != http.StatusOK || svc.lastSpeakerID != "RINCON_1" || svc.lastStationID != "FV:2/1" {
		t.Fatalf("POST play-station failed: code=%d speaker=%q station=%q", rec.Code, svc.lastSpeakerID, svc.lastStationID)
	}

	// POST playback (pause, next, previous)
	for _, act := range []string{"pause", "next", "previous"} {
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/sonos/playback",
			bytes.NewBufferString(`{"speaker_id":"RINCON_1","action":"`+act+`"}`)))
		if rec.Code != http.StatusOK || svc.lastAction != act {
			t.Fatalf("POST playback %s failed: code=%d action=%q", act, rec.Code, svc.lastAction)
		}
	}

	// POST play-mode
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/sonos/play-mode",
		bytes.NewBufferString(`{"speaker_id":"RINCON_1","play_mode":"SHUFFLE_NOREPEAT"}`)))
	if rec.Code != http.StatusOK || svc.lastPlayMode != "SHUFFLE_NOREPEAT" {
		t.Fatalf("POST play-mode failed: code=%d playMode=%q", rec.Code, svc.lastPlayMode)
	}

	// POST volume (0 is valid; missing volume field is 400)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/sonos/volume",
		bytes.NewBufferString(`{"speaker_id":"RINCON_1","volume":0}`)))
	if rec.Code != http.StatusOK || svc.lastVolume != 0 {
		t.Fatalf("POST volume=0 failed: code=%d vol=%d", rec.Code, svc.lastVolume)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/sonos/volume",
		bytes.NewBufferString(`{"speaker_id":"RINCON_1"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for missing volume, got %d", rec.Code)
	}

	// POST groups/set
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/sonos/groups/set",
		bytes.NewBufferString(`{"coordinator_id":"RINCON_1","member_ids":["RINCON_2"]}`)))
	if rec.Code != http.StatusOK || svc.lastCoordID != "RINCON_1" {
		t.Fatalf("POST groups/set failed: code=%d", rec.Code)
	}

	// POST groups/join & ungroup
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/sonos/groups/join",
		bytes.NewBufferString(`{"speaker_id":"RINCON_2","coordinator_id":"RINCON_1"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST groups/join failed: code=%d", rec.Code)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/sonos/groups/ungroup",
		bytes.NewBufferString(`{"speaker_id":"RINCON_2"}`)))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST groups/ungroup failed: code=%d", rec.Code)
	}
}

func TestSonosAPIErrorMappingAndEmptyState(t *testing.T) {
	svc := &stubSonosService{
		stateErr:    sonos.ErrNoSpeakersFound,
		stationsErr: sonos.ErrNoSpeakersFound,
		playErr:     sonos.ErrStationNotFound,
		playbackErr: sonos.ErrInvalidArgument,
		volumeErr:   &sonos.SOAPError{HTTPStatus: 500, FaultString: "UPnPError"},
		joinErr:     errors.New("dial tcp timeout"),
	}
	h := newTestHandlerWithSonos(svc)

	// Empty state returns 200 with empty array instead of 503.
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/sonos/state", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"speakers":[]`) {
		t.Fatalf("expected 200 empty speakers JSON, got code=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/sonos/stations", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"stations":[]`) {
		t.Fatalf("expected 200 empty stations JSON, got code=%d body=%s", rec.Code, rec.Body.String())
	}

	// 404 station not found
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/sonos/play-station",
		bytes.NewBufferString(`{"speaker_id":"1","station_id":"missing"}`)))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404, got %d", rec.Code)
	}

	// 400 invalid argument
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/sonos/playback",
		bytes.NewBufferString(`{"speaker_id":"1","action":"bogus"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", rec.Code)
	}

	// 502 SOAPError
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/sonos/volume",
		bytes.NewBufferString(`{"speaker_id":"1","volume":20}`)))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502, got %d", rec.Code)
	}

	// 400 for UPnP 712 (play mode not supported on radio stream)
	svc.playModeErr = &sonos.SOAPError{HTTPStatus: 500, UPnPErrorCode: "712", FaultString: "UPnPError"}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/sonos/play-mode",
		bytes.NewBufferString(`{"speaker_id":"1","play_mode":"SHUFFLE"}`)))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "not supported") {
		t.Fatalf("expected 400 for UPnP 712, got %d body=%s", rec.Code, rec.Body.String())
	}

	// 502 network error
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/sonos/groups/join",
		bytes.NewBufferString(`{"speaker_id":"2","coordinator_id":"1"}`)))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502, got %d", rec.Code)
	}

	// nil service -> 503
	hNil := newTestHandler()
	rec = httptest.NewRecorder()
	hNil.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/sonos/state", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when service is nil, got %d", rec.Code)
	}
}

func TestSpotifyAPIEndpoints(t *testing.T) {
	sonosSvc := &stubSonosService{}
	spotSvc := &stubSpotifyService{
		status: spotify.Status{
			Configured:     true,
			Connected:      true,
			UserName:       "Austin",
			RedirectURI:    "http://127.0.0.1:8080/api/spotify/callback",
			TokenPersisted: true,
			AuthMode:       "secret",
		},
		authURL:     "https://accounts.spotify.com/authorize?state=abc",
		redirectURI: "http://127.0.0.1:8080/api/spotify/callback",
		playlists:      []spotify.Item{{ID: "p1", Type: "playlist", URI: "spotify:playlist:P1", Name: "Mix"}},
		tracks:         []spotify.Item{{ID: "t1", Type: "track", URI: "spotify:track:T1", Name: "Liked Track"}},
		albums:         []spotify.Item{{ID: "a1", Type: "album", URI: "spotify:album:A1", Name: "Saved Album"}},
		recent:         []spotify.Item{{ID: "p1", Type: "playlist", URI: "spotify:playlist:P1", Name: "Recent Mix"}},
		topTracks:      []spotify.Item{{ID: "top1", Type: "track", URI: "spotify:track:TOP1", Name: "Top Track"}},
		playlistTracks: []spotify.Item{{ID: "pt1", Type: "track", URI: "spotify:track:PT1", Name: "Playlist Track"}},
		albumTracks:    []spotify.Item{{ID: "at1", Type: "track", URI: "spotify:track:AT1", Name: "Album Track"}},
		savedMap:       map[string]bool{"spotify:track:T1": true},
		searchRes:      []spotify.Item{{ID: "t1", Type: "track", URI: "spotify:track:T1", Name: "Song"}},
	}
	h := newTestHandlerWithServices(sonosSvc, spotSvc)

	// GET status
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/spotify/status", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"user_name":"Austin"`) {
		t.Fatalf("GET spotify status failed: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// GET auth-url
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/spotify/auth-url", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"auth_url"`) {
		t.Fatalf("GET auth-url failed: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// GET callback success redirects
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/spotify/callback?code=c1&state=s1", nil))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/?spotify=connected" || spotSvc.lastCode != "c1" || spotSvc.lastState != "s1" {
		t.Fatalf("GET callback failed: code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
	}

	// GET callback with error redirects with spotify_error
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/spotify/callback?error=access_denied", nil))
	if rec.Code != http.StatusFound || !strings.HasPrefix(rec.Header().Get("Location"), "/?spotify_error=") {
		t.Fatalf("GET callback error redirect failed: code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
	}

	// POST complete with callback_url
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/spotify/complete",
		bytes.NewBufferString(`{"callback_url":"http://127.0.0.1:8080/api/spotify/callback?code=c2&state=s2"}`)))
	if rec.Code != http.StatusOK || !strings.Contains(spotSvc.lastCallbackURL, "code=c2") {
		t.Fatalf("POST complete failed: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// GET playlists, tracks, albums & search
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/spotify/playlists", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"spotify:playlist:P1"`) {
		t.Fatalf("GET playlists failed: code=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/spotify/tracks", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"spotify:track:T1"`) {
		t.Fatalf("GET tracks failed: code=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/spotify/albums", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"spotify:album:A1"`) {
		t.Fatalf("GET albums failed: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// GET recent, top-tracks, playlists/{id}/tracks, albums/{id}/tracks
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/spotify/recent", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"spotify:playlist:P1"`) {
		t.Fatalf("GET recent failed: code=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/spotify/top-tracks?time_range=medium_term", nil))
	if rec.Code != http.StatusOK || spotSvc.lastTopRange != "medium_term" || !strings.Contains(rec.Body.String(), `"spotify:track:TOP1"`) {
		t.Fatalf("GET top-tracks failed: code=%d range=%q body=%s", rec.Code, spotSvc.lastTopRange, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/spotify/playlists/P1/tracks", nil))
	if rec.Code != http.StatusOK || spotSvc.lastPlaylistID != "P1" || !strings.Contains(rec.Body.String(), `"spotify:track:PT1"`) {
		t.Fatalf("GET playlist tracks failed: code=%d id=%q body=%s", rec.Code, spotSvc.lastPlaylistID, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/spotify/albums/A1/tracks", nil))
	if rec.Code != http.StatusOK || spotSvc.lastAlbumID != "A1" || !strings.Contains(rec.Body.String(), `"spotify:track:AT1"`) {
		t.Fatalf("GET album tracks failed: code=%d id=%q body=%s", rec.Code, spotSvc.lastAlbumID, rec.Body.String())
	}

	// GET library/contains
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/spotify/library/contains?uris=spotify:track:T1", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"spotify:track:T1":true`) {
		t.Fatalf("GET library/contains failed: code=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/spotify/library/contains", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when uris query missing, got %d", rec.Code)
	}

	// PUT & DELETE /api/spotify/library
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/spotify/library",
		bytes.NewBufferString(`{"uri":"spotify:track:T1","uris":["spotify:album:A1"]}`)))
	if rec.Code != http.StatusOK || len(spotSvc.lastSavedURIs) != 2 {
		t.Fatalf("PUT library failed: code=%d uris=%v body=%s", rec.Code, spotSvc.lastSavedURIs, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/spotify/library",
		bytes.NewBufferString(`{"uri":"spotify:track:T1"}`)))
	if rec.Code != http.StatusOK || len(spotSvc.lastRemovedURIs) != 1 || spotSvc.lastRemovedURIs[0] != "spotify:track:T1" {
		t.Fatalf("DELETE library JSON failed: code=%d uris=%v", rec.Code, spotSvc.lastRemovedURIs)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodDelete, "/api/spotify/library?uris=spotify:album:A1,spotify:playlist:P1", nil))
	if rec.Code != http.StatusOK || len(spotSvc.lastRemovedURIs) != 2 || spotSvc.lastRemovedURIs[1] != "spotify:playlist:P1" {
		t.Fatalf("DELETE library query failed: code=%d uris=%v body=%s", rec.Code, spotSvc.lastRemovedURIs, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/spotify/search?q=weezer&type=track", nil))
	if rec.Code != http.StatusOK || spotSvc.lastSearchQ != "weezer" || spotSvc.lastSearchType != "track" {
		t.Fatalf("GET search failed: code=%d q=%q type=%q", rec.Code, spotSvc.lastSearchQ, spotSvc.lastSearchType)
	}

	// POST play (play, queue, shuffle modes, plus invalid mode -> 400)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/spotify/play",
		bytes.NewBufferString(`{"speaker_id":"RINCON_1","uri":"spotify:playlist:P1","title":"Mix","subtitle":"Austin · 12 tracks","image_url":"https://img/p1.jpg","track_count":12,"mode":"play"}`)))
	if rec.Code != http.StatusOK || sonosSvc.lastQueueOnly || sonosSvc.lastShuffle || sonosSvc.lastSpotifyURI != "spotify:playlist:P1" {
		t.Fatalf("POST play failed: code=%d queueOnly=%v shuffle=%v", rec.Code, sonosSvc.lastQueueOnly, sonosSvc.lastShuffle)
	}
	if spotSvc.recordedCount != 1 || spotSvc.lastRecorded.URI != "spotify:playlist:P1" || spotSvc.lastRecorded.Subtitle != "Austin · 12 tracks" || spotSvc.lastRecorded.ImageURL != "https://img/p1.jpg" || spotSvc.lastRecorded.TrackCount != 12 {
		t.Fatalf("expected RecordPlayed called with metadata on play, count=%d recorded=%+v", spotSvc.recordedCount, spotSvc.lastRecorded)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/spotify/play",
		bytes.NewBufferString(`{"speaker_id":"RINCON_1","uri":"spotify:track:T1","title":"Song","mode":"queue"}`)))
	if rec.Code != http.StatusOK || !sonosSvc.lastQueueOnly || sonosSvc.lastShuffle || sonosSvc.lastSpotifyURI != "spotify:track:T1" {
		t.Fatalf("POST queue failed: code=%d queueOnly=%v shuffle=%v", rec.Code, sonosSvc.lastQueueOnly, sonosSvc.lastShuffle)
	}
	if spotSvc.recordedCount != 1 {
		t.Fatalf("expected queue mode not to call RecordPlayed, count=%d", spotSvc.recordedCount)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/spotify/play",
		bytes.NewBufferString(`{"speaker_id":"RINCON_1","uri":"spotify:playlist:P1","title":"Mix","mode":"shuffle"}`)))
	if rec.Code != http.StatusOK || sonosSvc.lastQueueOnly || !sonosSvc.lastShuffle {
		t.Fatalf("POST shuffle failed: code=%d queueOnly=%v shuffle=%v", rec.Code, sonosSvc.lastQueueOnly, sonosSvc.lastShuffle)
	}
	if spotSvc.recordedCount != 2 {
		t.Fatalf("expected shuffle mode to call RecordPlayed, count=%d", spotSvc.recordedCount)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/spotify/play",
		bytes.NewBufferString(`{"speaker_id":"RINCON_1","uri":"spotify:track:T1","mode":"bogus"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for invalid mode, got %d", rec.Code)
	}

	// POST play-liked (shuffle and empty tracks -> 400)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/spotify/play-liked",
		bytes.NewBufferString(`{"speaker_id":"RINCON_1","mode":"shuffle"}`)))
	if rec.Code != http.StatusOK || !sonosSvc.lastShuffle || len(sonosSvc.lastTracks) != 1 || sonosSvc.lastTracks[0].URI != "spotify:track:T1" {
		t.Fatalf("POST play-liked failed: code=%d shuffle=%v tracks=%+v body=%s", rec.Code, sonosSvc.lastShuffle, sonosSvc.lastTracks, rec.Body.String())
	}

	savedTracks := spotSvc.tracks
	spotSvc.tracks = nil
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/spotify/play-liked",
		bytes.NewBufferString(`{"speaker_id":"RINCON_1","mode":"shuffle"}`)))
	spotSvc.tracks = savedTracks
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty liked songs, got %d", rec.Code)
	}

	// POST disconnect
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/spotify/disconnect", nil))
	if rec.Code != http.StatusOK || !spotSvc.disconnected {
		t.Fatalf("POST disconnect failed: code=%d", rec.Code)
	}
}

func TestSpotifyAPIErrorMapping(t *testing.T) {
	spotSvc := &stubSpotifyService{
		authErr:     spotify.ErrNotConfigured,
		completeErr: spotify.ErrInvalidArgument,
		playlistErr: spotify.ErrNotConnected,
		searchErr:   &spotify.APIError{StatusCode: http.StatusTooManyRequests, Message: "rate limit"},
	}
	h := newTestHandlerWithServices(&stubSonosService{}, spotSvc)

	cases := []struct {
		method string
		path   string
		body   string
		want   int
	}{
		{http.MethodGet, "/api/spotify/auth-url", "", http.StatusServiceUnavailable},
		{http.MethodPost, "/api/spotify/complete", `{"code":"c","state":"bad"}`, http.StatusBadRequest},
		{http.MethodGet, "/api/spotify/playlists", "", http.StatusUnauthorized},
		{http.MethodGet, "/api/spotify/search?q=test", "", http.StatusTooManyRequests},
	}
	for _, tc := range cases {
		var rBody io.Reader
		if tc.body != "" {
			rBody = bytes.NewBufferString(tc.body)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, rBody))
		if rec.Code != tc.want {
			t.Errorf("%s %s expected status %d, got %d body=%s", tc.method, tc.path, tc.want, rec.Code, rec.Body.String())
		}
	}

	// 502 upstream API error
	spotSvc.searchErr = &spotify.APIError{StatusCode: http.StatusInternalServerError, Message: "upstream down"}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/spotify/search?q=test", nil))
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("expected 502 for 500 upstream API error, got %d", rec.Code)
	}

	// 403 Forbidden upstream API error
	spotSvc.tracksErr = &spotify.APIError{StatusCode: http.StatusForbidden, Message: "insufficient scope"}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/spotify/tracks", nil))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for forbidden upstream API error, got %d", rec.Code)
	}

	// nil service -> 503
	hNil := newTestHandler()
	rec = httptest.NewRecorder()
	hNil.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/spotify/status", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("expected 503 when spotify service is nil, got %d", rec.Code)
	}
}

func TestSonosSeekQueueAndShuffleIntoQueueRoutes(t *testing.T) {
	sonosSvc := &stubSonosService{
		queue: sonos.Queue{
			CoordinatorID:   "RINCON_1",
			CurrentPosition: 2,
			Total:           2,
			Items: []sonos.QueueItem{
				{Position: 1, ObjectID: "Q:0/1", Title: "Song 1", SpotifyURI: "spotify:track:T1"},
				{Position: 2, ObjectID: "Q:0/2", Title: "Song 2", SpotifyURI: "spotify:track:T2"},
			},
		},
	}
	spotSvc := &stubSpotifyService{
		playlistTracks: []spotify.Item{
			{URI: "spotify:track:PT1", Name: "Playlist Track 1"},
			{URI: "spotify:track:PT2", Name: "Playlist Track 2"},
		},
		albumTracks: []spotify.Item{
			{URI: "spotify:track:AT1", Name: "Album Track 1"},
		},
		tracks: []spotify.Item{
			{URI: "spotify:track:LT1", Name: "Liked Track 1"},
			{URI: "spotify:track:LT2", Name: "Liked Track 2"},
		},
	}
	h := newTestHandlerWithServices(sonosSvc, spotSvc)

	// POST /api/sonos/seek
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/sonos/seek", bytes.NewBufferString(`{"speaker_id":"RINCON_1"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when position_ms missing, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/sonos/seek", bytes.NewBufferString(`{"speaker_id":"RINCON_1","position_ms":95000}`)))
	if rec.Code != http.StatusOK || sonosSvc.lastSeekMs != 95000 {
		t.Fatalf("POST seek failed: code=%d seek=%d body=%s", rec.Code, sonosSvc.lastSeekMs, rec.Body.String())
	}

	// UPnP 711 maps to 400
	sonosSvc.seekErr = &sonos.SOAPError{HTTPStatus: 500, UPnPErrorCode: "711"}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/sonos/seek", bytes.NewBufferString(`{"speaker_id":"RINCON_1","position_ms":1000}`)))
	if rec.Code != http.StatusBadRequest || !strings.Contains(rec.Body.String(), "seeking is not supported") {
		t.Fatalf("expected 400 for UPnP 711 seek error, got code=%d body=%s", rec.Code, rec.Body.String())
	}
	sonosSvc.seekErr = nil

	// GET /api/sonos/queue
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/sonos/queue", nil))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when speaker_id query param missing, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/sonos/queue?speaker_id=RINCON_1", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"current_position":2`) {
		t.Fatalf("GET queue failed: code=%d body=%s", rec.Code, rec.Body.String())
	}

	// POST /api/sonos/queue/play, /remove, /clear
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/sonos/queue/play", bytes.NewBufferString(`{"speaker_id":"RINCON_1"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when position missing on queue/play, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/sonos/queue/play", bytes.NewBufferString(`{"speaker_id":"RINCON_1","position":2}`)))
	if rec.Code != http.StatusOK || sonosSvc.lastQueuePos != 2 {
		t.Fatalf("POST queue/play failed: code=%d pos=%d", rec.Code, sonosSvc.lastQueuePos)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/sonos/queue/remove", bytes.NewBufferString(`{"speaker_id":"RINCON_1","position":1}`)))
	if rec.Code != http.StatusOK || sonosSvc.lastQueuePos != 1 {
		t.Fatalf("POST queue/remove failed: code=%d pos=%d", rec.Code, sonosSvc.lastQueuePos)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/sonos/queue/clear", bytes.NewBufferString(`{"speaker_id":"RINCON_1"}`)))
	if rec.Code != http.StatusOK || !sonosSvc.queueCleared {
		t.Fatalf("POST queue/clear failed: code=%d cleared=%v", rec.Code, sonosSvc.queueCleared)
	}

	// POST /api/spotify/play with mode=queue-shuffle (playlist)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/spotify/play",
		bytes.NewBufferString(`{"speaker_id":"RINCON_1","uri":"spotify:playlist:P1","title":"Mix","mode":"queue-shuffle"}`)))
	if rec.Code != http.StatusOK || !sonosSvc.lastQueueOnly || sonosSvc.lastShuffle || len(sonosSvc.lastTracks) != 2 || !strings.Contains(rec.Body.String(), `"count":2`) {
		t.Fatalf("POST queue-shuffle playlist failed: code=%d queueOnly=%v shuffle=%v tracks=%+v body=%s",
			rec.Code, sonosSvc.lastQueueOnly, sonosSvc.lastShuffle, sonosSvc.lastTracks, rec.Body.String())
	}

	// POST /api/spotify/play with mode=queue-shuffle (album)
	sonosSvc.lastTracks = nil
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/spotify/play",
		bytes.NewBufferString(`{"speaker_id":"RINCON_1","uri":"spotify:album:A1","title":"Album","mode":"queue-shuffle"}`)))
	if rec.Code != http.StatusOK || !sonosSvc.lastQueueOnly || len(sonosSvc.lastTracks) != 1 || sonosSvc.lastTracks[0].URI != "spotify:track:AT1" {
		t.Fatalf("POST queue-shuffle album failed: code=%d tracks=%+v body=%s", rec.Code, sonosSvc.lastTracks, rec.Body.String())
	}

	// POST /api/spotify/play with mode=queue-shuffle (track)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/spotify/play",
		bytes.NewBufferString(`{"speaker_id":"RINCON_1","uri":"spotify:track:TR9","title":"Single","mode":"queue-shuffle"}`)))
	if rec.Code != http.StatusOK || sonosSvc.lastSpotifyURI != "spotify:track:TR9" || !strings.Contains(rec.Body.String(), `"count":1`) {
		t.Fatalf("POST queue-shuffle track failed: code=%d uri=%q body=%s", rec.Code, sonosSvc.lastSpotifyURI, rec.Body.String())
	}

	// POST /api/spotify/play with mode=queue-shuffle when playlist has 0 playable tracks -> 400
	savedPL := spotSvc.playlistTracks
	spotSvc.playlistTracks = nil
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/spotify/play",
		bytes.NewBufferString(`{"speaker_id":"RINCON_1","uri":"spotify:playlist:P1","mode":"queue-shuffle"}`)))
	spotSvc.playlistTracks = savedPL
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for empty playlist queue-shuffle, got %d body=%s", rec.Code, rec.Body.String())
	}

	// POST /api/spotify/play-liked with mode=queue-shuffle -> queueOnly=true, shuffle=false on PlaySpotifyTracks
	sonosSvc.lastTracks = nil
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/spotify/play-liked",
		bytes.NewBufferString(`{"speaker_id":"RINCON_1","mode":"queue-shuffle"}`)))
	if rec.Code != http.StatusOK || !sonosSvc.lastQueueOnly || sonosSvc.lastShuffle || len(sonosSvc.lastTracks) != 2 || !strings.Contains(rec.Body.String(), `"count":2`) {
		t.Fatalf("POST play-liked queue-shuffle failed: code=%d queueOnly=%v shuffle=%v tracks=%+v body=%s",
			rec.Code, sonosSvc.lastQueueOnly, sonosSvc.lastShuffle, sonosSvc.lastTracks, rec.Body.String())
	}
}
