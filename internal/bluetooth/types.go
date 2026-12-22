package bluetooth

import (
	"errors"
	"fmt"
	"strings"
)

var (
	// ErrUnavailable indicates the host Bluetooth bridge is not configured or unreachable.
	ErrUnavailable = errors.New("bluetooth bridge is unavailable")
	// ErrInvalidArgument indicates a malformed MAC address, scan action, or volume value.
	ErrInvalidArgument = errors.New("invalid bluetooth argument")
	// ErrDeviceNotFound indicates the requested Bluetooth device address was not found.
	ErrDeviceNotFound = errors.New("bluetooth device not found")
	// ErrAdapterNotFound indicates the requested Bluetooth adapter ID was not found.
	ErrAdapterNotFound = errors.New("bluetooth adapter not found")
)

// BridgeError represents an HTTP error returned by the host Bluetooth bridge.
type BridgeError struct {
	StatusCode int
	Message    string
	Err        error
}

func (e *BridgeError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	if e.Err != nil {
		return e.Err.Error()
	}
	return fmt.Sprintf("bluetooth bridge error (status %d)", e.StatusCode)
}

func (e *BridgeError) Unwrap() error {
	return e.Err
}

// Adapter describes a local Bluetooth controller managed by BlueZ.
type Adapter struct {
	ID          string `json:"id"`
	Address     string `json:"address"`
	Name        string `json:"name"`
	Alias       string `json:"alias"`
	Powered     bool   `json:"powered"`
	Discovering bool   `json:"discovering"`
}

// Device describes a Bluetooth device and any associated PipeWire audio sink.
type Device struct {
	Address        string `json:"address"`
	Name           string `json:"name"`
	Alias          string `json:"alias"`
	AdapterID      string `json:"adapter_id"`
	Icon           string `json:"icon"`
	IsAudio        bool   `json:"is_audio"`
	Paired         bool   `json:"paired"`
	Trusted        bool   `json:"trusted"`
	Connected      bool   `json:"connected"`
	RSSI           *int   `json:"rssi,omitempty"`
	BatteryPercent *int   `json:"battery_percent,omitempty"`
	SinkName       string `json:"sink_name,omitempty"`
	Volume         *int   `json:"volume,omitempty"`
	Muted          bool   `json:"muted"`
}

// State captures the overall status of the Bluetooth bridge, adapters, and devices.
type State struct {
	Available    bool      `json:"available"`
	AudioBackend string    `json:"audio_backend,omitempty"`
	Adapters     []Adapter `json:"adapters"`
	Devices      []Device  `json:"devices"`
	Message      string    `json:"message,omitempty"`
}

// NormalizeAddress trims whitespace, validates a 6-byte colon-separated MAC address,
// and returns the uppercase canonical representation (AA:BB:CC:DD:EE:FF).
func NormalizeAddress(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if len(trimmed) != 17 {
		return "", fmt.Errorf("%w: invalid Bluetooth MAC address %q", ErrInvalidArgument, raw)
	}
	parts := strings.Split(trimmed, ":")
	if len(parts) != 6 {
		return "", fmt.Errorf("%w: invalid Bluetooth MAC address %q", ErrInvalidArgument, raw)
	}
	for _, p := range parts {
		if len(p) != 2 || !isHexByte(p[0]) || !isHexByte(p[1]) {
			return "", fmt.Errorf("%w: invalid Bluetooth MAC address %q", ErrInvalidArgument, raw)
		}
	}
	return strings.ToUpper(trimmed), nil
}

func isHexByte(c byte) bool {
	return (c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')
}
