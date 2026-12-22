package bluetooth

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func startUnixTestBridge(t *testing.T, handler http.Handler) string {
	t.Helper()
	sockPath := filepath.Join(t.TempDir(), "bt.sock")
	ln, err := net.Listen("unix", sockPath)
	if err != nil {
		t.Fatalf("listen unix socket: %v", err)
	}
	srv := httptest.NewUnstartedServer(handler)
	srv.Listener = ln
	srv.Start()
	t.Cleanup(func() {
		srv.Close()
	})
	return sockPath
}

func TestNormalizeAddress(t *testing.T) {
	got, err := NormalizeAddress(" aa:bb:cc:11:22:ff ")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got != "AA:BB:CC:11:22:FF" {
		t.Fatalf("got %q, want AA:BB:CC:11:22:FF", got)
	}

	bad := []string{"", "AA:BB:CC:11:22", "AA-BB-CC-11-22-33", "ZZ:BB:CC:11:22:33", "AA:BB:CC:11:22:333"}
	for _, raw := range bad {
		if _, err := NormalizeAddress(raw); !errors.Is(err, ErrInvalidArgument) {
			t.Fatalf("NormalizeAddress(%q) error = %v, want ErrInvalidArgument", raw, err)
		}
	}
}

func TestClientUnconfiguredAndMissingSocket(t *testing.T) {
	c := NewClient(Config{})
	state, err := c.GetState(context.Background())
	if err != nil {
		t.Fatalf("GetState unconfigured err = %v", err)
	}
	if state.Available || state.Adapters == nil || state.Devices == nil {
		t.Fatalf("unexpected unconfigured state: %+v", state)
	}
	if _, err := c.Scan(context.Background(), "start", "", 15); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Scan unconfigured err = %v, want ErrUnavailable", err)
	}

	missingSock := filepath.Join(t.TempDir(), "does-not-exist.sock")
	cMissing := NewClient(Config{SocketPath: missingSock})
	state, err = cMissing.GetState(context.Background())
	if err != nil {
		t.Fatalf("GetState missing socket err = %v", err)
	}
	if state.Available {
		t.Fatalf("expected Available=false when socket missing, got %+v", state)
	}
	if _, err := cMissing.Connect(context.Background(), "AA:BB:CC:DD:EE:FF", ""); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Connect missing socket err = %v, want ErrUnavailable", err)
	}
}

func TestClientOperationsAndValidation(t *testing.T) {
	var lastPath string
	var lastBody map[string]any

	mux := http.NewServeMux()
	respondState := func(w http.ResponseWriter) {
		vol := 65
		_ = json.NewEncoder(w).Encode(State{
			Available:    true,
			AudioBackend: "pipewire",
			Adapters: []Adapter{{
				ID:      "hci0",
				Address: "11:22:33:44:55:66",
				Name:    "pi5",
				Alias:   "pi5",
				Powered: true,
			}},
			Devices: []Device{{
				Address:   "AA:BB:CC:DD:EE:FF",
				Name:      "JBL Flip 6",
				Alias:     "JBL Flip 6",
				AdapterID: "hci0",
				IsAudio:   true,
				Paired:    true,
				Trusted:   true,
				Connected: true,
				SinkName:  "bluez_output.AA_BB_CC_DD_EE_FF.1",
				Volume:    &vol,
			}},
		})
	}

	mux.HandleFunc("GET /v1/state", func(w http.ResponseWriter, r *http.Request) {
		lastPath = r.URL.Path
		respondState(w)
	})
	for _, p := range []string{
		"/v1/scan",
		"/v1/adapter/power",
		"/v1/devices/pair",
		"/v1/devices/connect",
		"/v1/devices/disconnect",
		"/v1/devices/remove",
		"/v1/devices/volume",
	} {
		path := p
		mux.HandleFunc("POST "+path, func(w http.ResponseWriter, r *http.Request) {
			lastPath = path
			lastBody = map[string]any{}
			if err := json.NewDecoder(r.Body).Decode(&lastBody); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			respondState(w)
		})
	}

	sock := startUnixTestBridge(t, mux)
	c := NewClient(Config{SocketPath: sock})
	ctx := context.Background()

	st, err := c.GetState(ctx)
	if err != nil || lastPath != "/v1/state" || !st.Available || len(st.Devices) != 1 {
		t.Fatalf("GetState failed: st=%+v err=%v path=%s", st, err, lastPath)
	}

	// Scan start with duration clamping (>60 -> 60, <=0 -> 15)
	if _, err := c.Scan(ctx, "start", "hci0", 120); err != nil {
		t.Fatalf("Scan start failed: %v", err)
	}
	if lastPath != "/v1/scan" || lastBody["duration_seconds"] != float64(60) || lastBody["action"] != "start" {
		t.Fatalf("unexpected scan body: %+v", lastBody)
	}
	if _, err := c.Scan(ctx, "start", "", 0); err != nil {
		t.Fatalf("Scan start default failed: %v", err)
	}
	if lastBody["duration_seconds"] != float64(15) {
		t.Fatalf("expected default duration 15, got %+v", lastBody)
	}
	if _, err := c.Scan(ctx, "stop", "hci0", 0); err != nil {
		t.Fatalf("Scan stop failed: %v", err)
	}
	if _, err := c.Scan(ctx, "bogus", "", 10); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for bogus scan action, got %v", err)
	}

	if _, err := c.SetAdapterPower(ctx, "hci0", true); err != nil || lastPath != "/v1/adapter/power" {
		t.Fatalf("SetAdapterPower failed: err=%v path=%s", err, lastPath)
	}

	if _, err := c.Pair(ctx, "aa:bb:cc:dd:ee:ff", "hci0", true); err != nil || lastPath != "/v1/devices/pair" {
		t.Fatalf("Pair failed: err=%v path=%s", err, lastPath)
	}
	if lastBody["address"] != "AA:BB:CC:DD:EE:FF" || lastBody["connect"] != true {
		t.Fatalf("unexpected pair payload: %+v", lastBody)
	}

	if _, err := c.Connect(ctx, "aa:bb:cc:dd:ee:ff", ""); err != nil || lastPath != "/v1/devices/connect" {
		t.Fatalf("Connect failed: err=%v path=%s", err, lastPath)
	}
	if _, err := c.Disconnect(ctx, "aa:bb:cc:dd:ee:ff", ""); err != nil || lastPath != "/v1/devices/disconnect" {
		t.Fatalf("Disconnect failed: err=%v path=%s", err, lastPath)
	}
	if _, err := c.Remove(ctx, "aa:bb:cc:dd:ee:ff", ""); err != nil || lastPath != "/v1/devices/remove" {
		t.Fatalf("Remove failed: err=%v path=%s", err, lastPath)
	}

	vol := 42
	muted := true
	if _, err := c.SetVolume(ctx, "aa:bb:cc:dd:ee:ff", &vol, &muted); err != nil || lastPath != "/v1/devices/volume" {
		t.Fatalf("SetVolume failed: err=%v path=%s", err, lastPath)
	}
	if lastBody["volume"] != float64(42) || lastBody["muted"] != true {
		t.Fatalf("unexpected volume payload: %+v", lastBody)
	}

	// Client-side validations
	if _, err := c.Pair(ctx, "bad-mac", "", true); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for bad mac, got %v", err)
	}
	if _, err := c.SetVolume(ctx, "AA:BB:CC:DD:EE:FF", nil, nil); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for empty volume/muted, got %v", err)
	}
	badVol := 101
	if _, err := c.SetVolume(ctx, "AA:BB:CC:DD:EE:FF", &badVol, nil); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("expected ErrInvalidArgument for volume 101, got %v", err)
	}
}

func TestClientErrorMapping(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /v1/devices/connect", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(bridgeErrorPayload{Error: "device missing", Code: "device_not_found"})
	})
	mux.HandleFunc("POST /v1/adapter/power", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusNotFound)
		_ = json.NewEncoder(w).Encode(bridgeErrorPayload{Error: "adapter missing", Code: "adapter_not_found"})
	})
	mux.HandleFunc("POST /v1/scan", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(bridgeErrorPayload{Error: "bad scan"})
	})
	mux.HandleFunc("POST /v1/devices/disconnect", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
		_ = json.NewEncoder(w).Encode(bridgeErrorPayload{Error: "dbus down"})
	})
	mux.HandleFunc("POST /v1/devices/remove", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
		_ = json.NewEncoder(w).Encode(bridgeErrorPayload{Error: "unexpected failure"})
	})

	sock := startUnixTestBridge(t, mux)
	c := NewClient(Config{SocketPath: sock})
	ctx := context.Background()

	if _, err := c.Connect(ctx, "AA:BB:CC:DD:EE:FF", ""); !errors.Is(err, ErrDeviceNotFound) {
		t.Fatalf("got %v, want ErrDeviceNotFound", err)
	}
	if _, err := c.SetAdapterPower(ctx, "hci9", true); !errors.Is(err, ErrAdapterNotFound) {
		t.Fatalf("got %v, want ErrAdapterNotFound", err)
	}
	if _, err := c.Scan(ctx, "start", "", 10); !errors.Is(err, ErrInvalidArgument) {
		t.Fatalf("got %v, want ErrInvalidArgument", err)
	}
	if _, err := c.Disconnect(ctx, "AA:BB:CC:DD:EE:FF", ""); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("got %v, want ErrUnavailable", err)
	}
	_, err := c.Remove(ctx, "AA:BB:CC:DD:EE:FF", "")
	var bridgeErr *BridgeError
	if !errors.As(err, &bridgeErr) || bridgeErr.StatusCode != http.StatusInternalServerError {
		t.Fatalf("got %v, want *BridgeError(500)", err)
	}
}
