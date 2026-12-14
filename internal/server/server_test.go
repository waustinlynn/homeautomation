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
)

type stubSonosService struct {
	state       sonos.State
	stateErr    error
	stations    []sonos.Station
	stationsErr error

	playErr     error
	playbackErr error
	volumeErr   error
	joinErr     error
	ungroupErr  error
	setGroupErr error

	lastSpeakerID string
	lastStationID string
	lastAction    string
	lastVolume    int
	lastCoordID   string
	lastMembers   []string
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

func (s *stubSonosService) ControlPlayback(_ context.Context, speakerID, action string) error {
	s.lastSpeakerID = speakerID
	s.lastAction = action
	return s.playbackErr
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

func newTestHandlerWithSonos(svc SonosService) http.Handler {
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	info := BuildInfo{
		Version:   "v0.1.0",
		Commit:    "abc1234",
		StartedAt: time.Now().Add(-5 * time.Second),
		Hostname:  "pi5-test",
	}
	return NewHandler(info, svc, logger)
}

func newTestHandler() http.Handler {
	return newTestHandlerWithSonos(nil)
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
	for _, want := range []string{"Home Automation", "v0.1.0", "pi5-test", "abc1234", "Sonos Speakers", "Sonos Stations"} {
		if !strings.Contains(body, want) {
			t.Errorf("expected body to contain %q", want)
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

	// POST playback
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/sonos/playback",
		bytes.NewBufferString(`{"speaker_id":"RINCON_1","action":"pause"}`)))
	if rec.Code != http.StatusOK || svc.lastAction != "pause" {
		t.Fatalf("POST playback failed: code=%d action=%q", rec.Code, svc.lastAction)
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
