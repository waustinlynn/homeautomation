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

	"github.com/waustinlynn/homeautomation/internal/bluetooth"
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
	moveQueueErr      error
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
	lastQueueNext    bool
	lastShuffle      bool
	lastTracks       []sonos.SpotifyTrack
	lastAction       string
	lastPlayMode     string
	lastSeekMs       int64
	lastQueuePos     int
	lastMoveFrom     int
	lastMoveTo       int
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
	s.lastQueueNext = false
	s.lastShuffle = shuffle
	if s.playTracksErr != nil {
		return 0, s.playTracksErr
	}
	return len(tracks), nil
}

func (s *stubSonosService) EnqueueSpotifyTracksNext(_ context.Context, speakerID string, tracks []sonos.SpotifyTrack) (int, error) {
	s.lastSpeakerID = speakerID
	s.lastTracks = tracks
	s.lastQueueOnly = true
	s.lastQueueNext = true
	s.lastShuffle = false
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

func (s *stubSonosService) MoveQueueTrack(_ context.Context, speakerID string, fromPos, toPos int) error {
	s.lastSpeakerID = speakerID
	s.lastMoveFrom = fromPos
	s.lastMoveTo = toPos
	return s.moveQueueErr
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
	disconnectErr  error
	setDefaultErr  error

	lastCode             string
	lastState            string
	lastCallbackURL      string
	lastAccountID        string
	lastDefaultAccountID string
	lastPlaylistID       string
	lastAlbumID          string
	lastSearchQ          string
	lastSearchType       string
	lastSavedURIs        []string
	lastRemovedURIs      []string
	lastCheckedURIs      []string
	lastRecorded         spotify.Item
	recordedCount        int
	disconnected         bool
}

func (s *stubSpotifyService) Status(_ context.Context, accountID string) spotify.Status {
	s.lastAccountID = accountID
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

func (s *stubSpotifyService) Disconnect(accountID string) (spotify.Status, error) {
	s.lastAccountID = accountID
	if s.disconnectErr != nil {
		return spotify.Status{}, s.disconnectErr
	}
	s.disconnected = true
	st := s.status
	st.Connected = false
	return st, nil
}

func (s *stubSpotifyService) SetDefaultAccount(accountID string) (spotify.Status, error) {
	s.lastDefaultAccountID = accountID
	if s.setDefaultErr != nil {
		return spotify.Status{}, s.setDefaultErr
	}
	st := s.status
	st.DefaultAccountID = accountID
	st.ActiveAccountID = accountID
	return st, nil
}

func (s *stubSpotifyService) ListPlaylists(_ context.Context, accountID string, _ bool) ([]spotify.Item, error) {
	s.lastAccountID = accountID
	return s.playlists, s.playlistErr
}

func (s *stubSpotifyService) ListSavedTracks(_ context.Context, accountID string, _ bool) ([]spotify.Item, error) {
	s.lastAccountID = accountID
	return s.tracks, s.tracksErr
}

func (s *stubSpotifyService) ListSavedAlbums(_ context.Context, accountID string, _ bool) ([]spotify.Item, error) {
	s.lastAccountID = accountID
	return s.albums, s.albumsErr
}

func (s *stubSpotifyService) ListRecentlyPlayed(_ context.Context, accountID string, _ bool) ([]spotify.Item, error) {
	s.lastAccountID = accountID
	return s.recent, s.recentErr
}

func (s *stubSpotifyService) RecordPlayed(accountID string, item spotify.Item) {
	s.lastAccountID = accountID
	s.lastRecorded = item
	s.recordedCount++
}

func (s *stubSpotifyService) ListPlaylistTracks(_ context.Context, accountID, playlistID string) ([]spotify.Item, error) {
	s.lastAccountID = accountID
	s.lastPlaylistID = playlistID
	return s.playlistTracks, s.playlistTrErr
}

func (s *stubSpotifyService) ListAlbumTracks(_ context.Context, accountID, albumID string) ([]spotify.Item, error) {
	s.lastAccountID = accountID
	s.lastAlbumID = albumID
	return s.albumTracks, s.albumTrErr
}

func (s *stubSpotifyService) SaveToLibrary(_ context.Context, accountID string, uris []string) ([]string, error) {
	s.lastAccountID = accountID
	s.lastSavedURIs = uris
	return uris, s.saveErr
}

func (s *stubSpotifyService) RemoveFromLibrary(_ context.Context, accountID string, uris []string) ([]string, error) {
	s.lastAccountID = accountID
	s.lastRemovedURIs = uris
	return uris, s.removeErr
}

func (s *stubSpotifyService) CheckLibrary(_ context.Context, accountID string, uris []string) (map[string]bool, error) {
	s.lastAccountID = accountID
	s.lastCheckedURIs = uris
	return s.savedMap, s.containsErr
}

func (s *stubSpotifyService) Search(_ context.Context, accountID, query, itemType string) ([]spotify.Item, error) {
	s.lastAccountID = accountID
	s.lastSearchQ = query
	s.lastSearchType = itemType
	return s.searchRes, s.searchErr
}

func newTestHandlerWithServices(sonosSvc SonosService, spotifySvc SpotifyService) http.Handler {
	return newTestHandlerWithAllServices(sonosSvc, spotifySvc, nil)
}

func newTestHandlerWithAllServices(sonosSvc SonosService, spotifySvc SpotifyService, btSvc BluetoothService) http.Handler {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	info := BuildInfo{
		Version:   "v0.1.0",
		Commit:    "abc1234",
		StartedAt: time.Now().Add(-5 * time.Second),
		Hostname:  "pi5-test",
	}
	return NewHandler(info, sonosSvc, spotifySvc, btSvc, logger)
}

func newTestHandlerWithBluetooth(btSvc BluetoothService) http.Handler {
	return newTestHandlerWithAllServices(nil, nil, btSvc)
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
	for _, want := range []string{"Sound · Home Automation", "Home Automation", "Sound", "Music", "System", `href="/music"`, `href="/system"`, "Sonos Speakers", "Bluetooth Speakers", "/static/app.js", "/static/bluetooth.js"} {
		if !strings.Contains(body, want) {
			t.Errorf("expected body to contain %q", want)
		}
	}
	for _, unwant := range []string{`id="spotify-card"`, "Sonos Stations", "System Info"} {
		if strings.Contains(body, unwant) {
			t.Errorf("did not expect Sound page body to contain %q", unwant)
		}
	}
	npIdx := strings.Index(body, `id="sonos-now-playing"`)
	groupsIdx := strings.Index(body, `id="groups-list"`)
	if npIdx <= 0 || groupsIdx <= 0 || npIdx >= groupsIdx {
		t.Errorf("expected sonos-now-playing (%d) to appear before groups-list (%d)", npIdx, groupsIdx)
	}
}

func TestGetMusic(t *testing.T) {
	h := newTestHandler()
	req := httptest.NewRequest(http.MethodGet, "/music", nil)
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
	for _, want := range []string{"Music · Home Automation", "Home Automation", "Sound", "Music", "System", `href="/"`, `href="/system"`, "Spotify", "spotify-account-select", "spotify-target-select", "Sonos Stations", `id="sonos-toast"`, "/static/app.js"} {
		if !strings.Contains(body, want) {
			t.Errorf("expected body to contain %q", want)
		}
	}
	for _, unwant := range []string{"Sonos Speakers", "Bluetooth Speakers", "/static/bluetooth.js", "System Info"} {
		if strings.Contains(body, unwant) {
			t.Errorf("did not expect Music page body to contain %q", unwant)
		}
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
	for _, want := range []string{"Sound", "Music", "System", `href="/"`, `href="/music"`, "Spotify Accounts", "System Info", "v0.1.0", "pi5-test", "abc1234", "/static/system.js"} {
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
		{"/sound", "/"},
		{"/sound?foo=1", "/?foo=1"},
		{"/spotify", "/music"},
		{"/spotify?spotify=connected", "/music?spotify=connected"},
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
		{"/static/bluetooth.js", "javascript"},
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
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/music?spotify=connected" || spotSvc.lastCode != "c1" || spotSvc.lastState != "s1" {
		t.Fatalf("GET callback failed: code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
	}

	// GET callback with error redirects with spotify_error
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/spotify/callback?error=access_denied", nil))
	if rec.Code != http.StatusFound || !strings.HasPrefix(rec.Header().Get("Location"), "/music?spotify_error=") {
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

	// GET recent, playlists/{id}/tracks, albums/{id}/tracks (top-tracks removed -> 404)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/spotify/recent", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"spotify:playlist:P1"`) {
		t.Fatalf("GET recent failed: code=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/spotify/top-tracks?time_range=medium_term", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for removed /api/spotify/top-tracks, got %d", rec.Code)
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

	// POST play (play, queue, shuffle modes, plus invalid mode -> 400 and editorial fallback -> PlaySpotify)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/spotify/play",
		bytes.NewBufferString(`{"speaker_id":"RINCON_1","uri":"spotify:playlist:P1","title":"Mix","subtitle":"Austin · 12 tracks","image_url":"https://img/p1.jpg","track_count":12,"mode":"play"}`)))
	if rec.Code != http.StatusOK || sonosSvc.lastQueueOnly || sonosSvc.lastShuffle || len(sonosSvc.lastTracks) != 1 || sonosSvc.lastTracks[0].URI != "spotify:track:PT1" {
		t.Fatalf("POST play failed: code=%d queueOnly=%v shuffle=%v tracks=%+v", rec.Code, sonosSvc.lastQueueOnly, sonosSvc.lastShuffle, sonosSvc.lastTracks)
	}
	if spotSvc.recordedCount != 1 || spotSvc.lastRecorded.URI != "spotify:playlist:P1" || spotSvc.lastRecorded.Subtitle != "Austin · 12 tracks" || spotSvc.lastRecorded.ImageURL != "https://img/p1.jpg" || spotSvc.lastRecorded.TrackCount != 12 {
		t.Fatalf("expected RecordPlayed called with metadata on play, count=%d recorded=%+v", spotSvc.recordedCount, spotSvc.lastRecorded)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/spotify/play",
		bytes.NewBufferString(`{"speaker_id":"RINCON_1","uri":"spotify:track:T1","title":"Song","subtitle":"Artist · Album","duration_ms":210000,"mode":"queue"}`)))
	if rec.Code != http.StatusOK || !sonosSvc.lastQueueOnly || sonosSvc.lastShuffle || len(sonosSvc.lastTracks) != 1 || sonosSvc.lastTracks[0].URI != "spotify:track:T1" || sonosSvc.lastTracks[0].Artist != "Artist" || sonosSvc.lastTracks[0].Album != "Album" || sonosSvc.lastTracks[0].DurationMs != 210000 {
		t.Fatalf("POST queue failed: code=%d queueOnly=%v shuffle=%v tracks=%+v", rec.Code, sonosSvc.lastQueueOnly, sonosSvc.lastShuffle, sonosSvc.lastTracks)
	}
	if spotSvc.recordedCount != 1 {
		t.Fatalf("expected queue mode not to call RecordPlayed, count=%d", spotSvc.recordedCount)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/spotify/play",
		bytes.NewBufferString(`{"speaker_id":"RINCON_1","uri":"spotify:playlist:P1","title":"Mix","mode":"shuffle"}`)))
	if rec.Code != http.StatusOK || sonosSvc.lastQueueOnly || !sonosSvc.lastShuffle || len(sonosSvc.lastTracks) != 1 {
		t.Fatalf("POST shuffle failed: code=%d queueOnly=%v shuffle=%v", rec.Code, sonosSvc.lastQueueOnly, sonosSvc.lastShuffle)
	}
	if spotSvc.recordedCount != 2 {
		t.Fatalf("expected shuffle mode to call RecordPlayed, count=%d", spotSvc.recordedCount)
	}

	// Unexpandable playlist (e.g. 403 editorial) falls back to native PlaySpotify.
	savedPL := spotSvc.playlistTracks
	spotSvc.playlistTracks = nil
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/spotify/play",
		bytes.NewBufferString(`{"speaker_id":"RINCON_1","uri":"spotify:playlist:P37","title":"Editorial Mix","mode":"play"}`)))
	spotSvc.playlistTracks = savedPL
	if rec.Code != http.StatusOK || sonosSvc.lastSpotifyURI != "spotify:playlist:P37" {
		t.Fatalf("expected native PlaySpotify fallback for unexpandable playlist, code=%d uri=%q", rec.Code, sonosSvc.lastSpotifyURI)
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
	if rec.Code != http.StatusOK || !spotSvc.disconnected || spotSvc.lastAccountID != "" {
		t.Fatalf("POST disconnect failed: code=%d account=%q", rec.Code, spotSvc.lastAccountID)
	}

	// Multi-account forwarding via query param, X-Spotify-Account header, JSON account_id, callback redirect, and default-account
	spotSvc.status.ActiveAccountID = "u2"
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/spotify/callback?code=c3&state=s3", nil))
	if rec.Code != http.StatusFound || rec.Header().Get("Location") != "/music?spotify=connected&spotify_account=u2" {
		t.Fatalf("GET callback with ActiveAccountID failed: code=%d loc=%q", rec.Code, rec.Header().Get("Location"))
	}

	reqStatus := httptest.NewRequest(http.MethodGet, "/api/spotify/status?account=u2", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqStatus)
	if rec.Code != http.StatusOK || spotSvc.lastAccountID != "u2" {
		t.Fatalf("GET status ?account=u2 failed: code=%d account=%q", rec.Code, spotSvc.lastAccountID)
	}

	reqPl := httptest.NewRequest(http.MethodGet, "/api/spotify/playlists", nil)
	reqPl.Header.Set("X-Spotify-Account", "u2")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqPl)
	if rec.Code != http.StatusOK || spotSvc.lastAccountID != "u2" {
		t.Fatalf("GET playlists with X-Spotify-Account failed: code=%d account=%q", rec.Code, spotSvc.lastAccountID)
	}

	reqSearch := httptest.NewRequest(http.MethodGet, "/api/spotify/search?q=jazz&type=track", nil)
	reqSearch.Header.Set("X-Spotify-Account", "u2")
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, reqSearch)
	if rec.Code != http.StatusOK || spotSvc.lastAccountID != "u2" {
		t.Fatalf("GET search with X-Spotify-Account failed: code=%d account=%q", rec.Code, spotSvc.lastAccountID)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPut, "/api/spotify/library",
		bytes.NewBufferString(`{"account_id":"u2","uris":["spotify:track:T1"]}`)))
	if rec.Code != http.StatusOK || spotSvc.lastAccountID != "u2" {
		t.Fatalf("PUT library with account_id failed: code=%d account=%q", rec.Code, spotSvc.lastAccountID)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/spotify/play",
		bytes.NewBufferString(`{"account_id":"u2","speaker_id":"RINCON_1","uri":"spotify:playlist:P1","title":"Mix","mode":"play"}`)))
	if rec.Code != http.StatusOK || spotSvc.lastAccountID != "u2" {
		t.Fatalf("POST play with account_id failed: code=%d account=%q", rec.Code, spotSvc.lastAccountID)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/spotify/play-liked",
		bytes.NewBufferString(`{"account_id":"u2","speaker_id":"RINCON_1","mode":"shuffle"}`)))
	if rec.Code != http.StatusOK || spotSvc.lastAccountID != "u2" {
		t.Fatalf("POST play-liked with account_id failed: code=%d account=%q", rec.Code, spotSvc.lastAccountID)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/spotify/default-account",
		bytes.NewBufferString(`{"account_id":"u2"}`)))
	if rec.Code != http.StatusOK || spotSvc.lastDefaultAccountID != "u2" || !strings.Contains(rec.Body.String(), `"default_account_id":"u2"`) {
		t.Fatalf("POST default-account failed: code=%d def=%q body=%s", rec.Code, spotSvc.lastDefaultAccountID, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/spotify/disconnect",
		bytes.NewBufferString(`{"account_id":"u2"}`)))
	if rec.Code != http.StatusOK || spotSvc.lastAccountID != "u2" {
		t.Fatalf("POST disconnect with account_id failed: code=%d account=%q", rec.Code, spotSvc.lastAccountID)
	}
}

func TestSpotifyAPIErrorMapping(t *testing.T) {
	spotSvc := &stubSpotifyService{
		authErr:       spotify.ErrNotConfigured,
		completeErr:   spotify.ErrInvalidArgument,
		playlistErr:   spotify.ErrNotConnected,
		searchErr:     &spotify.APIError{StatusCode: http.StatusTooManyRequests, Message: "rate limit"},
		setDefaultErr: spotify.ErrAccountNotFound,
		disconnectErr: spotify.ErrAccountNotFound,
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
		{http.MethodPost, "/api/spotify/default-account", `{"account_id":"missing"}`, http.StatusNotFound},
		{http.MethodPost, "/api/spotify/disconnect", `{"account_id":"missing"}`, http.StatusNotFound},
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
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/sonos/queue/move", bytes.NewBufferString(`{"speaker_id":"RINCON_1","from_position":2}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 when to_position missing on queue/move, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/sonos/queue/move", bytes.NewBufferString(`{"speaker_id":"RINCON_1","from_position":3,"to_position":2}`)))
	if rec.Code != http.StatusOK || sonosSvc.lastMoveFrom != 3 || sonosSvc.lastMoveTo != 2 {
		t.Fatalf("POST queue/move failed: code=%d from=%d to=%d", rec.Code, sonosSvc.lastMoveFrom, sonosSvc.lastMoveTo)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/sonos/queue/clear", bytes.NewBufferString(`{"speaker_id":"RINCON_1"}`)))
	if rec.Code != http.StatusOK || !sonosSvc.queueCleared {
		t.Fatalf("POST queue/clear failed: code=%d cleared=%v", rec.Code, sonosSvc.queueCleared)
	}

	// POST /api/spotify/play with mode=queue-next
	sonosSvc.lastTracks = nil
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/spotify/play",
		bytes.NewBufferString(`{"speaker_id":"RINCON_1","uri":"spotify:album:A1","title":"Album","mode":"queue-next"}`)))
	if rec.Code != http.StatusOK || !sonosSvc.lastQueueNext || len(sonosSvc.lastTracks) != 1 || sonosSvc.lastTracks[0].URI != "spotify:track:AT1" {
		t.Fatalf("POST queue-next failed: code=%d next=%v tracks=%+v body=%s", rec.Code, sonosSvc.lastQueueNext, sonosSvc.lastTracks, rec.Body.String())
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
	if rec.Code != http.StatusOK || len(sonosSvc.lastTracks) != 1 || sonosSvc.lastTracks[0].URI != "spotify:track:TR9" || !strings.Contains(rec.Body.String(), `"count":1`) {
		t.Fatalf("POST queue-shuffle track failed: code=%d tracks=%+v body=%s", rec.Code, sonosSvc.lastTracks, rec.Body.String())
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

type stubBluetoothService struct {
	state bluetooth.State
	err   error

	lastAction    string
	lastAdapterID string
	lastDuration  int
	lastPowered   bool
	lastAddress   string
	lastConnect   bool
	lastVolume    *int
	lastMuted     *bool
}

func (s *stubBluetoothService) GetState(_ context.Context) (bluetooth.State, error) {
	return s.state, s.err
}

func (s *stubBluetoothService) Scan(_ context.Context, action, adapterID string, durationSec int) (bluetooth.State, error) {
	s.lastAction = action
	s.lastAdapterID = adapterID
	s.lastDuration = durationSec
	return s.state, s.err
}

func (s *stubBluetoothService) SetAdapterPower(_ context.Context, adapterID string, powered bool) (bluetooth.State, error) {
	s.lastAdapterID = adapterID
	s.lastPowered = powered
	return s.state, s.err
}

func (s *stubBluetoothService) Pair(_ context.Context, address, adapterID string, connect bool) (bluetooth.State, error) {
	s.lastAddress = address
	s.lastAdapterID = adapterID
	s.lastConnect = connect
	return s.state, s.err
}

func (s *stubBluetoothService) Connect(_ context.Context, address, adapterID string) (bluetooth.State, error) {
	s.lastAddress = address
	s.lastAdapterID = adapterID
	return s.state, s.err
}

func (s *stubBluetoothService) Disconnect(_ context.Context, address, adapterID string) (bluetooth.State, error) {
	s.lastAddress = address
	s.lastAdapterID = adapterID
	return s.state, s.err
}

func (s *stubBluetoothService) Remove(_ context.Context, address, adapterID string) (bluetooth.State, error) {
	s.lastAddress = address
	s.lastAdapterID = adapterID
	return s.state, s.err
}

func (s *stubBluetoothService) SetVolume(_ context.Context, address string, volume *int, muted *bool) (bluetooth.State, error) {
	s.lastAddress = address
	s.lastVolume = volume
	s.lastMuted = muted
	return s.state, s.err
}

func TestBluetoothAPIEndpointsAndErrors(t *testing.T) {
	// nil service gracefully degrades GET /api/bluetooth/state to 200 Available:false,
	// and mutations return 503.
	hNil := newTestHandlerWithBluetooth(nil)
	rec := httptest.NewRecorder()
	hNil.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/bluetooth/state", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"available":false`) {
		t.Fatalf("nil GET state got code=%d body=%s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	hNil.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/bluetooth/scan", bytes.NewBufferString(`{"action":"start"}`)))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil POST scan got %d, want 503", rec.Code)
	}

	vol := 55
	btSvc := &stubBluetoothService{
		state: bluetooth.State{
			Available:    true,
			AudioBackend: "pipewire",
			Adapters:     []bluetooth.Adapter{{ID: "hci0", Powered: true}},
			Devices:      []bluetooth.Device{{Address: "AA:BB:CC:DD:EE:FF", Name: "Speaker", Connected: true, Volume: &vol}},
		},
	}
	h := newTestHandlerWithBluetooth(btSvc)

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/bluetooth/state", nil))
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), `"available":true`) {
		t.Fatalf("GET state failed: code=%d body=%s", rec.Code, rec.Body.String())
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/bluetooth/scan", bytes.NewBufferString(`{"action":"start","adapter_id":"hci0","duration_seconds":20}`)))
	if rec.Code != http.StatusOK || btSvc.lastAction != "start" || btSvc.lastAdapterID != "hci0" || btSvc.lastDuration != 20 {
		t.Fatalf("POST scan failed: code=%d svc=%+v", rec.Code, btSvc)
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/bluetooth/adapter/power", bytes.NewBufferString(`{"adapter_id":"hci0"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST adapter/power missing powered expected 400, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/bluetooth/adapter/power", bytes.NewBufferString(`{"adapter_id":"hci0","powered":false}`)))
	if rec.Code != http.StatusOK || btSvc.lastPowered {
		t.Fatalf("POST adapter/power failed: code=%d powered=%v", rec.Code, btSvc.lastPowered)
	}

	// Default connect=true when omitted
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/bluetooth/pair", bytes.NewBufferString(`{"address":"AA:BB:CC:DD:EE:FF"}`)))
	if rec.Code != http.StatusOK || btSvc.lastAddress != "AA:BB:CC:DD:EE:FF" || !btSvc.lastConnect {
		t.Fatalf("POST pair failed: code=%d addr=%q connect=%v", rec.Code, btSvc.lastAddress, btSvc.lastConnect)
	}

	for _, ep := range []string{"/api/bluetooth/connect", "/api/bluetooth/disconnect", "/api/bluetooth/remove"} {
		btSvc.lastAddress = ""
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, ep, bytes.NewBufferString(`{"address":"AA:BB:CC:DD:EE:FF","adapter_id":"hci1"}`)))
		if rec.Code != http.StatusOK || btSvc.lastAddress != "AA:BB:CC:DD:EE:FF" || btSvc.lastAdapterID != "hci1" {
			t.Fatalf("POST %s failed: code=%d addr=%q adapter=%q", ep, rec.Code, btSvc.lastAddress, btSvc.lastAdapterID)
		}
	}

	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/bluetooth/volume", bytes.NewBufferString(`{"address":"AA:BB:CC:DD:EE:FF"}`)))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("POST volume empty expected 400, got %d", rec.Code)
	}
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/bluetooth/volume", bytes.NewBufferString(`{"address":"AA:BB:CC:DD:EE:FF","volume":70,"muted":false}`)))
	if rec.Code != http.StatusOK || btSvc.lastVolume == nil || *btSvc.lastVolume != 70 || btSvc.lastMuted == nil || *btSvc.lastMuted {
		t.Fatalf("POST volume failed: code=%d vol=%v muted=%v", rec.Code, btSvc.lastVolume, btSvc.lastMuted)
	}

	// Error mappings
	for _, tc := range []struct {
		err  error
		want int
	}{
		{bluetooth.ErrInvalidArgument, http.StatusBadRequest},
		{bluetooth.ErrDeviceNotFound, http.StatusNotFound},
		{bluetooth.ErrAdapterNotFound, http.StatusNotFound},
		{bluetooth.ErrUnavailable, http.StatusServiceUnavailable},
		{errors.New("boom"), http.StatusBadGateway},
	} {
		btSvc.err = tc.err
		rec = httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/bluetooth/connect", bytes.NewBufferString(`{"address":"AA:BB:CC:DD:EE:FF"}`)))
		if rec.Code != tc.want {
			t.Fatalf("error %v mapped to %d, want %d", tc.err, rec.Code, tc.want)
		}
	}
}
