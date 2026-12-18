package connect

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func boolPtr(v bool) *bool { return &v }

func TestStreamHubLifecycleAndServe(t *testing.T) {
	dir := t.TempDir()
	fifoPath := filepath.Join(dir, "audio.fifo")
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))

	hub := NewStreamHub(fifoPath, "mock-lame", logger)
	hub.EncoderStarter = func(ctx context.Context, _ string) (io.WriteCloser, io.ReadCloser, func() error, error) {
		inR, inW := io.Pipe()
		outR, outW := io.Pipe()
		done := make(chan error, 1)
		go func() {
			defer outW.Close()
			buf := make([]byte, pcmFrameBytes)
			for {
				n, err := inR.Read(buf)
				if n > 0 {
					// Emit a compact 16-byte marker + frame tag so tests can inspect
					// both silence frames and real PCM frames passing through.
					marker := []byte("MP3:")
					marker = append(marker, buf[:16]...)
					if _, werr := outW.Write(marker); werr != nil {
						done <- werr
						return
					}
				}
				if err != nil {
					done <- nil
					return
				}
			}
		}()
		waitFn := func() error {
			_ = inR.Close()
			return <-done
		}
		return inW, outR, waitFn, nil
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if err := hub.Start(ctx); err != nil {
		t.Fatalf("Start failed: %v", err)
	}
	defer func() {
		if err := hub.Close(); err != nil {
			t.Fatalf("Close failed: %v", err)
		}
	}()

	// Write a tagged PCM frame into the FIFO, then flush it before another frame arrives.
	fifoWriter, err := os.OpenFile(fifoPath, os.O_WRONLY, 0)
	if err != nil {
		t.Fatalf("open fifo for write: %v", err)
	}
	defer fifoWriter.Close()

	staleFrame := bytes.Repeat([]byte{0xAA}, pcmFrameBytes)
	if _, err := fifoWriter.Write(staleFrame); err != nil {
		t.Fatalf("write stale frame: %v", err)
	}
	// Give readFIFOLoop a moment to enqueue staleFrame, then FlushPCM.
	deadline := time.Now().Add(time.Second)
	for len(hub.pcmCh) == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	hub.FlushPCM()
	if len(hub.pcmCh) != 0 {
		t.Fatalf("expected FlushPCM to drain pcmCh, got len=%d", len(hub.pcmCh))
	}

	// HEAD request succeeds immediately with MP3 headers.
	headRec := httptest.NewRecorder()
	hub.ServeStream(headRec, httptest.NewRequest(http.MethodHead, "/stream/spotify.mp3", nil))
	if headRec.Code != http.StatusOK || headRec.Header().Get("Content-Type") != "audio/mpeg" {
		t.Fatalf("unexpected HEAD response: code=%d ct=%q", headRec.Code, headRec.Header().Get("Content-Type"))
	}

	// Start a live HTTP streaming server and verify silence + live PCM frames flow.
	srv := httptest.NewServer(http.HandlerFunc(hub.ServeStream))
	defer srv.Close()

	// Wait briefly for pacer to populate burst buffer with silence frames.
	time.Sleep(80 * time.Millisecond)

	streamCtx, streamCancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer streamCancel()
	req, err := http.NewRequestWithContext(streamCtx, http.MethodGet, srv.URL+"/stream/spotify.mp3", nil)
	if err != nil {
		t.Fatalf("NewRequestWithContext: %v", err)
	}
	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("GET stream failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 OK, got %d", resp.StatusCode)
	}

	// While connected, ActiveListeners should be 1.
	waitListener := time.Now().Add(time.Second)
	for hub.ActiveListeners() != 1 && time.Now().Before(waitListener) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := hub.ActiveListeners(); got != 1 {
		t.Fatalf("expected 1 active listener, got %d", got)
	}

	// Write a tagged real PCM frame and confirm it arrives in the stream.
	liveFrame := bytes.Repeat([]byte{0x5A}, pcmFrameBytes)
	if _, err := fifoWriter.Write(liveFrame); err != nil {
		t.Fatalf("write live frame: %v", err)
	}

	wantTag := append([]byte("MP3:"), bytes.Repeat([]byte{0x5A}, 16)...)
	var collected []byte
	tmp := make([]byte, 256)
	for !bytes.Contains(collected, wantTag) {
		n, rerr := resp.Body.Read(tmp)
		if n > 0 {
			collected = append(collected, tmp[:n]...)
		}
		if rerr != nil {
			t.Fatalf("stream ended before tagged frame arrived (got %d bytes): %v", len(collected), rerr)
		}
	}

	if !bytes.Contains(collected, []byte("MP3:")) {
		t.Fatalf("expected MP3 frames in stream")
	}

	streamCancel()
	_ = resp.Body.Close()
	waitGone := time.Now().Add(time.Second)
	for hub.ActiveListeners() != 0 && time.Now().Before(waitGone) {
		time.Sleep(5 * time.Millisecond)
	}
	if got := hub.ActiveListeners(); got != 0 {
		t.Fatalf("expected 0 active listeners after disconnect, got %d", got)
	}
}

func TestClientAndManagerAgainstFakeLibrespot(t *testing.T) {
	var (
		mu             sync.Mutex
		calls          []string
		playbackReady  = true
		authenticated  = true
		pairing        *DeviceAuth
		lastPlayReq    apiPlayRequest
		lastSeekPos    int64
		shuffleEnabled bool
		repeatCtx      bool
		repeatTrack    bool
		queuedURIs     []string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		calls = append(calls, r.Method+" "+r.URL.Path)

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/":
			_ = json.NewEncoder(w).Encode(apiRoot{PlaybackReady: playbackReady})
		case r.Method == http.MethodGet && r.URL.Path == "/status":
			if !authenticated {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			_ = json.NewEncoder(w).Encode(apiStatus{
				Username:       "family-user",
				DeviceName:     "Home Automation",
				ContextURI:     "spotify:playlist:PL1",
				ContextName:    "Evening Jazz",
				ShuffleContext: shuffleEnabled,
				RepeatContext:  repeatCtx,
				RepeatTrack:    repeatTrack,
				Track: &apiTrack{
					URI:           "spotify:track:T1",
					Name:          "Blue in Green",
					ArtistNames:   []string{"Miles Davis"},
					AlbumName:     "Kind of Blue",
					AlbumCoverURL: "https://img/kob.jpg",
					Position:      12000,
					Duration:      337000,
				},
			})
		case r.Method == http.MethodGet && r.URL.Path == "/auth/code":
			if pairing == nil {
				w.WriteHeader(http.StatusNoContent)
				return
			}
			_ = json.NewEncoder(w).Encode(pairing)
		case r.Method == http.MethodPost && r.URL.Path == "/player/shuffle_context":
			var body struct {
				ShuffleContext bool `json:"shuffle_context"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			shuffleEnabled = body.ShuffleContext
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && r.URL.Path == "/player/repeat_context":
			var body struct {
				RepeatContext bool `json:"repeat_context"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			repeatCtx = body.RepeatContext
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && r.URL.Path == "/player/repeat_track":
			var body struct {
				RepeatTrack bool `json:"repeat_track"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			repeatTrack = body.RepeatTrack
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && r.URL.Path == "/player/play":
			if err := json.NewDecoder(r.Body).Decode(&lastPlayReq); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && r.URL.Path == "/player/pause",
			r.Method == http.MethodPost && r.URL.Path == "/player/resume",
			r.Method == http.MethodPost && r.URL.Path == "/player/playpause",
			r.Method == http.MethodPost && r.URL.Path == "/player/next",
			r.Method == http.MethodPost && r.URL.Path == "/player/prev":
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && r.URL.Path == "/player/seek":
			var body struct {
				Position int64 `json:"position"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			lastSeekPos = body.Position
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodPost && r.URL.Path == "/player/add_to_queue":
			var body struct {
				URI string `json:"uri"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			queuedURIs = append(queuedURIs, body.URI)
			w.WriteHeader(http.StatusOK)
		case r.Method == http.MethodGet && r.URL.Path == "/player/queue":
			_ = json.NewEncoder(w).Encode(apiQueue{
				PrevTracks: []apiQueueEntry{},
				Track: &apiQueueEntry{
					URI:      "spotify:track:T1",
					Provider: "context",
					Track:    &apiTrack{URI: "spotify:track:T1", Name: "Blue in Green", Duration: 337000},
				},
				NextTracks: []apiQueueEntry{
					{
						URI:      "spotify:track:T2",
						Provider: "autoplay",
						Track:    &apiTrack{URI: "spotify:track:T2", Name: "Autumn Leaves", Duration: 280000},
					},
				},
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	mgr := NewManager(Config{
		Enabled:    boolPtr(true),
		APIURL:     srv.URL,
		DeviceName: "Living Room Bridge",
		Logger:     slog.New(slog.NewTextHandler(io.Discard, nil)),
	})
	ctx := context.Background()

	if !mgr.IsReady(ctx) {
		t.Fatalf("expected IsReady=true")
	}

	mgr.SetTargetSpeakerID("RINCON_LIVING01400")
	st := mgr.Status(ctx)
	if !st.Enabled || !st.Running || !st.Authenticated || !st.PlaybackReady || st.Username != "family-user" {
		t.Fatalf("unexpected status: %+v", st)
	}
	if st.Track == nil || st.Track.Name != "Blue in Green" || st.Track.PositionMs != 12000 || st.Track.DurationMs != 337000 {
		t.Fatalf("unexpected track metadata: %+v", st.Track)
	}
	if st.TargetSpeakerID != "RINCON_LIVING01400" {
		t.Fatalf("unexpected target speaker: %q", st.TargetSpeakerID)
	}

	// Play must send /player/shuffle_context BEFORE /player/play.
	mu.Lock()
	calls = nil
	mu.Unlock()
	if err := mgr.Play(ctx, "spotify:playlist:PL1", "spotify:track:T5", true); err != nil {
		t.Fatalf("Play failed: %v", err)
	}
	mu.Lock()
	playCalls := slices.Clone(calls)
	playReqCopy := lastPlayReq
	mu.Unlock()
	wantOrder := []string{"POST /player/shuffle_context", "POST /player/play"}
	if !slices.Equal(playCalls, wantOrder) {
		t.Fatalf("expected shuffle_context before play, got %v", playCalls)
	}
	if playReqCopy.URI != "spotify:playlist:PL1" || playReqCopy.SkipToURI != "spotify:track:T5" {
		t.Fatalf("unexpected play payload: %+v", playReqCopy)
	}

	// Controls, seek, repeat, queue, and add_to_queue.
	if err := mgr.Pause(ctx); err != nil {
		t.Fatalf("Pause: %v", err)
	}
	if err := mgr.Resume(ctx); err != nil {
		t.Fatalf("Resume: %v", err)
	}
	if err := mgr.Next(ctx); err != nil {
		t.Fatalf("Next: %v", err)
	}
	if err := mgr.Prev(ctx); err != nil {
		t.Fatalf("Prev: %v", err)
	}
	if err := mgr.Seek(ctx, 45000); err != nil {
		t.Fatalf("Seek: %v", err)
	}
	if err := mgr.Seek(ctx, -1); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for negative seek, got %v", err)
	}
	if err := mgr.SetRepeatContext(ctx, true); err != nil {
		t.Fatalf("SetRepeatContext: %v", err)
	}
	if err := mgr.SetRepeatTrack(ctx, false); err != nil {
		t.Fatalf("SetRepeatTrack: %v", err)
	}
	if err := mgr.AddToQueue(ctx, "spotify:track:T99"); err != nil {
		t.Fatalf("AddToQueue: %v", err)
	}
	q, err := mgr.Queue(ctx)
	if err != nil {
		t.Fatalf("Queue: %v", err)
	}
	if q.Track == nil || len(q.NextTracks) != 1 || q.NextTracks[0].Provider != "autoplay" {
		t.Fatalf("unexpected queue: %+v", q)
	}

	mu.Lock()
	seekPos := lastSeekPos
	qURIs := slices.Clone(queuedURIs)
	mu.Unlock()
	if seekPos != 45000 || !slices.Equal(qURIs, []string{"spotify:track:T99"}) {
		t.Fatalf("unexpected seek=%d queued=%v", seekPos, qURIs)
	}

	// Unauthenticated 204 returns Authenticated=false.
	mu.Lock()
	authenticated = false
	pairing = &DeviceAuth{URL: "https://spotify.com/pair", Code: "ABCD-1234", ExpiresAt: "2026-12-18T17:00:00Z"}
	mu.Unlock()
	st = mgr.Status(ctx)
	if st.Authenticated {
		t.Fatalf("expected Authenticated=false when /status returns 204")
	}
	pairResp, err := mgr.StartPairing(ctx)
	if err != nil || pairResp.Code != "ABCD-1234" {
		t.Fatalf("StartPairing failed: err=%v resp=%+v", err, pairResp)
	}
}

func TestBuildConfigYAML(t *testing.T) {
	zc := buildConfigYAML(`Living "Room"`, 3678, "/data/librespot/audio.fifo", authModeZeroconf)
	for _, want := range []string{
		`device_name: "Living \"Room\""`,
		`audio_backend: "pipe"`,
		`audio_output_pipe: "/data/librespot/audio.fifo"`,
		`audio_output_pipe_format: "s16le"`,
		`disable_autoplay: false`,
		`port: 3678`,
		`zeroconf_enabled: true`,
		`type: "zeroconf"`,
		`persist_credentials: true`,
	} {
		if !strings.Contains(zc, want) {
			t.Errorf("zeroconf config missing %q:\n%s", want, zc)
		}
	}

	da := buildConfigYAML("Home Automation", 3678, "/data/librespot/audio.fifo", authModeDevice)
	for _, want := range []string{
		`zeroconf_enabled: false`,
		`type: "device_auth"`,
	} {
		if !strings.Contains(da, want) {
			t.Errorf("device_auth config missing %q:\n%s", want, da)
		}
	}
}
