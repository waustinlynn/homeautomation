package bluetooth

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"syscall"
	"time"
)

const (
	defaultRequestTimeout  = 8 * time.Second
	pairConnectTimeout     = 22 * time.Second
	defaultScanDurationSec = 15
	maxScanDurationSec     = 60
)

// Config configures the Bluetooth bridge Unix-socket HTTP client.
type Config struct {
	SocketPath string
	Logger     *slog.Logger
}

// Client communicates with the host Bluetooth/PipeWire bridge over a Unix domain socket.
type Client struct {
	socketPath string
	logger     *slog.Logger
	httpClient *http.Client
}

type bridgeErrorPayload struct {
	Error string `json:"error"`
	Code  string `json:"code"`
}

type scanRequest struct {
	Action          string `json:"action"`
	AdapterID       string `json:"adapter_id,omitempty"`
	DurationSeconds int    `json:"duration_seconds,omitempty"`
}

type adapterPowerRequest struct {
	AdapterID string `json:"adapter_id"`
	Powered   bool   `json:"powered"`
}

type pairRequest struct {
	Address   string `json:"address"`
	AdapterID string `json:"adapter_id,omitempty"`
	Connect   bool   `json:"connect"`
}

type deviceActionRequest struct {
	Address   string `json:"address"`
	AdapterID string `json:"adapter_id,omitempty"`
}

type volumeRequest struct {
	Address string `json:"address"`
	Volume  *int   `json:"volume,omitempty"`
	Muted   *bool  `json:"muted,omitempty"`
}

// NewClient constructs a Client targeting the configured Unix socket path.
func NewClient(cfg Config) *Client {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}
	sock := strings.TrimSpace(cfg.SocketPath)
	dialer := &net.Dialer{Timeout: 3 * time.Second}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, "unix", sock)
		},
		DisableKeepAlives: true,
	}
	return &Client{
		socketPath: sock,
		logger:     logger,
		httpClient: &http.Client{Transport: transport},
	}
}

// GetState returns the current Bluetooth adapters and devices from the bridge.
// When the bridge is not configured or unreachable, it returns Available: false with no error.
func (c *Client) GetState(ctx context.Context) (State, error) {
	if c.socketPath == "" {
		return State{
			Available: false,
			Adapters:  []Adapter{},
			Devices:   []Device{},
			Message:   "Bluetooth bridge is not configured (set BT_BRIDGE_SOCKET).",
		}, nil
	}

	state, err := c.doStateRequest(ctx, http.MethodGet, "/v1/state", nil, defaultRequestTimeout)
	if err != nil {
		if isSocketUnavailable(err) {
			return State{
				Available: false,
				Adapters:  []Adapter{},
				Devices:   []Device{},
				Message:   "Bluetooth bridge is offline or unreachable.",
			}, nil
		}
		return State{}, err
	}
	return state, nil
}

// Scan starts or stops Bluetooth device discovery on the specified (or default) adapter.
func (c *Client) Scan(ctx context.Context, action, adapterID string, durationSec int) (State, error) {
	act := strings.ToLower(strings.TrimSpace(action))
	if act != "start" && act != "stop" {
		return State{}, fmt.Errorf("%w: action must be start or stop", ErrInvalidArgument)
	}
	if act == "start" {
		if durationSec <= 0 {
			durationSec = defaultScanDurationSec
		} else if durationSec > maxScanDurationSec {
			durationSec = maxScanDurationSec
		}
	} else {
		durationSec = 0
	}

	return c.doMutation(ctx, "/v1/scan", scanRequest{
		Action:          act,
		AdapterID:       strings.TrimSpace(adapterID),
		DurationSeconds: durationSec,
	}, defaultRequestTimeout)
}

// SetAdapterPower turns a Bluetooth adapter on or off.
func (c *Client) SetAdapterPower(ctx context.Context, adapterID string, powered bool) (State, error) {
	return c.doMutation(ctx, "/v1/adapter/power", adapterPowerRequest{
		AdapterID: strings.TrimSpace(adapterID),
		Powered:   powered,
	}, defaultRequestTimeout)
}

// Pair pairs (and optionally connects) a Bluetooth device.
func (c *Client) Pair(ctx context.Context, address, adapterID string, connect bool) (State, error) {
	mac, err := NormalizeAddress(address)
	if err != nil {
		return State{}, err
	}
	return c.doMutation(ctx, "/v1/devices/pair", pairRequest{
		Address:   mac,
		AdapterID: strings.TrimSpace(adapterID),
		Connect:   connect,
	}, pairConnectTimeout)
}

// Connect connects an already-paired Bluetooth device.
func (c *Client) Connect(ctx context.Context, address, adapterID string) (State, error) {
	mac, err := NormalizeAddress(address)
	if err != nil {
		return State{}, err
	}
	return c.doMutation(ctx, "/v1/devices/connect", deviceActionRequest{
		Address:   mac,
		AdapterID: strings.TrimSpace(adapterID),
	}, pairConnectTimeout)
}

// Disconnect disconnects a connected Bluetooth device.
func (c *Client) Disconnect(ctx context.Context, address, adapterID string) (State, error) {
	mac, err := NormalizeAddress(address)
	if err != nil {
		return State{}, err
	}
	return c.doMutation(ctx, "/v1/devices/disconnect", deviceActionRequest{
		Address:   mac,
		AdapterID: strings.TrimSpace(adapterID),
	}, defaultRequestTimeout)
}

// Remove unpairs/forgets a Bluetooth device from the adapter.
func (c *Client) Remove(ctx context.Context, address, adapterID string) (State, error) {
	mac, err := NormalizeAddress(address)
	if err != nil {
		return State{}, err
	}
	return c.doMutation(ctx, "/v1/devices/remove", deviceActionRequest{
		Address:   mac,
		AdapterID: strings.TrimSpace(adapterID),
	}, defaultRequestTimeout)
}

// SetVolume updates the PipeWire/PulseAudio sink volume (0..100) and/or mute state for a device.
func (c *Client) SetVolume(ctx context.Context, address string, volume *int, muted *bool) (State, error) {
	mac, err := NormalizeAddress(address)
	if err != nil {
		return State{}, err
	}
	if volume == nil && muted == nil {
		return State{}, fmt.Errorf("%w: volume or muted is required", ErrInvalidArgument)
	}
	if volume != nil && (*volume < 0 || *volume > 100) {
		return State{}, fmt.Errorf("%w: volume must be between 0 and 100", ErrInvalidArgument)
	}
	return c.doMutation(ctx, "/v1/devices/volume", volumeRequest{
		Address: mac,
		Volume:  volume,
		Muted:   muted,
	}, defaultRequestTimeout)
}

func (c *Client) doMutation(ctx context.Context, path string, body any, timeout time.Duration) (State, error) {
	if c.socketPath == "" {
		return State{}, fmt.Errorf("%w: BT_BRIDGE_SOCKET is not configured", ErrUnavailable)
	}
	state, err := c.doStateRequest(ctx, http.MethodPost, path, body, timeout)
	if err != nil {
		if isSocketUnavailable(err) {
			return State{}, fmt.Errorf("%w: %v", ErrUnavailable, err)
		}
		return State{}, err
	}
	return state, nil
}

func (c *Client) doStateRequest(ctx context.Context, method, path string, body any, timeout time.Duration) (State, error) {
	var bodyReader io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		if err != nil {
			return State{}, fmt.Errorf("encode bluetooth request: %w", err)
		}
		bodyReader = bytes.NewReader(encoded)
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, method, "http://unix"+path, bodyReader)
	if err != nil {
		return State{}, fmt.Errorf("build bluetooth request: %w", err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return State{}, err
	}
	defer resp.Body.Close()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return State{}, fmt.Errorf("read bluetooth response: %w", err)
	}

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return State{}, mapBridgeHTTPError(resp.StatusCode, respBytes)
	}

	var state State
	if err := json.Unmarshal(respBytes, &state); err != nil {
		return State{}, fmt.Errorf("decode bluetooth state: %w", err)
	}
	normalizeStateSlices(&state)
	return state, nil
}

func normalizeStateSlices(s *State) {
	if s.Adapters == nil {
		s.Adapters = []Adapter{}
	}
	if s.Devices == nil {
		s.Devices = []Device{}
	}
}

func mapBridgeHTTPError(statusCode int, body []byte) error {
	var payload bridgeErrorPayload
	_ = json.Unmarshal(body, &payload)
	msg := strings.TrimSpace(payload.Error)
	if msg == "" {
		msg = strings.TrimSpace(string(body))
	}
	if msg == "" {
		msg = http.StatusText(statusCode)
	}

	var sentinel error
	switch statusCode {
	case http.StatusBadRequest:
		sentinel = ErrInvalidArgument
	case http.StatusNotFound:
		if payload.Code == "adapter_not_found" {
			sentinel = ErrAdapterNotFound
		} else {
			sentinel = ErrDeviceNotFound
		}
	case http.StatusServiceUnavailable:
		sentinel = ErrUnavailable
	}

	return &BridgeError{
		StatusCode: statusCode,
		Message:    msg,
		Err:        sentinel,
	}
}

func isSocketUnavailable(err error) bool {
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) {
		return true
	}
	var opErr *net.OpError
	return errors.As(err, &opErr)
}
