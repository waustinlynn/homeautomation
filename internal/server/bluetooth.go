package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"github.com/waustinlynn/homeautomation/internal/bluetooth"
)

// BluetoothService defines the Bluetooth adapter, device, and audio volume operations exposed via HTTP.
type BluetoothService interface {
	GetState(ctx context.Context) (bluetooth.State, error)
	Scan(ctx context.Context, action, adapterID string, durationSec int) (bluetooth.State, error)
	SetAdapterPower(ctx context.Context, adapterID string, powered bool) (bluetooth.State, error)
	Pair(ctx context.Context, address, adapterID string, connect bool) (bluetooth.State, error)
	Connect(ctx context.Context, address, adapterID string) (bluetooth.State, error)
	Disconnect(ctx context.Context, address, adapterID string) (bluetooth.State, error)
	Remove(ctx context.Context, address, adapterID string) (bluetooth.State, error)
	SetVolume(ctx context.Context, address string, volume *int, muted *bool) (bluetooth.State, error)
}

type bluetoothScanRequest struct {
	Action          string `json:"action"`
	AdapterID       string `json:"adapter_id"`
	DurationSeconds int    `json:"duration_seconds"`
}

type bluetoothAdapterPowerRequest struct {
	AdapterID string `json:"adapter_id"`
	Powered   *bool  `json:"powered"`
}

type bluetoothPairRequest struct {
	Address   string `json:"address"`
	AdapterID string `json:"adapter_id"`
	Connect   *bool  `json:"connect"`
}

type bluetoothDeviceRequest struct {
	Address   string `json:"address"`
	AdapterID string `json:"adapter_id"`
}

type bluetoothVolumeRequest struct {
	Address string `json:"address"`
	Volume  *int   `json:"volume"`
	Muted   *bool  `json:"muted"`
}

func registerBluetoothRoutes(mux *http.ServeMux, svc BluetoothService, logger *slog.Logger) {
	requireSvc := func(w http.ResponseWriter) bool {
		if svc != nil {
			return true
		}
		writeJSON(w, http.StatusServiceUnavailable, apiErrorResponse{Error: "bluetooth service is unavailable"}, logger)
		return false
	}

	mux.HandleFunc("GET /api/bluetooth/state", func(w http.ResponseWriter, r *http.Request) {
		if svc == nil {
			writeJSON(w, http.StatusOK, bluetooth.State{
				Available: false,
				Adapters:  []bluetooth.Adapter{},
				Devices:   []bluetooth.Device{},
				Message:   "Bluetooth service is unavailable.",
			}, logger)
			return
		}
		state, err := svc.GetState(r.Context())
		if err != nil {
			writeBluetoothError(w, logger, err)
			return
		}
		ensureBluetoothStateSlices(&state)
		writeJSON(w, http.StatusOK, state, logger)
	})

	mux.HandleFunc("POST /api/bluetooth/scan", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		var req bluetoothScanRequest
		if !decodeJSONBody(w, r, &req, logger) {
			return
		}
		state, err := svc.Scan(r.Context(), req.Action, req.AdapterID, req.DurationSeconds)
		if err != nil {
			writeBluetoothError(w, logger, err)
			return
		}
		ensureBluetoothStateSlices(&state)
		writeJSON(w, http.StatusOK, state, logger)
	})

	mux.HandleFunc("POST /api/bluetooth/adapter/power", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		var req bluetoothAdapterPowerRequest
		if !decodeJSONBody(w, r, &req, logger) {
			return
		}
		if req.Powered == nil {
			writeJSON(w, http.StatusBadRequest, apiErrorResponse{Error: "powered is required"}, logger)
			return
		}
		state, err := svc.SetAdapterPower(r.Context(), req.AdapterID, *req.Powered)
		if err != nil {
			writeBluetoothError(w, logger, err)
			return
		}
		ensureBluetoothStateSlices(&state)
		writeJSON(w, http.StatusOK, state, logger)
	})

	mux.HandleFunc("POST /api/bluetooth/pair", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		var req bluetoothPairRequest
		if !decodeJSONBody(w, r, &req, logger) {
			return
		}
		connect := true
		if req.Connect != nil {
			connect = *req.Connect
		}
		state, err := svc.Pair(r.Context(), req.Address, req.AdapterID, connect)
		if err != nil {
			writeBluetoothError(w, logger, err)
			return
		}
		ensureBluetoothStateSlices(&state)
		writeJSON(w, http.StatusOK, state, logger)
	})

	mux.HandleFunc("POST /api/bluetooth/connect", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		var req bluetoothDeviceRequest
		if !decodeJSONBody(w, r, &req, logger) {
			return
		}
		state, err := svc.Connect(r.Context(), req.Address, req.AdapterID)
		if err != nil {
			writeBluetoothError(w, logger, err)
			return
		}
		ensureBluetoothStateSlices(&state)
		writeJSON(w, http.StatusOK, state, logger)
	})

	mux.HandleFunc("POST /api/bluetooth/disconnect", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		var req bluetoothDeviceRequest
		if !decodeJSONBody(w, r, &req, logger) {
			return
		}
		state, err := svc.Disconnect(r.Context(), req.Address, req.AdapterID)
		if err != nil {
			writeBluetoothError(w, logger, err)
			return
		}
		ensureBluetoothStateSlices(&state)
		writeJSON(w, http.StatusOK, state, logger)
	})

	mux.HandleFunc("POST /api/bluetooth/remove", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		var req bluetoothDeviceRequest
		if !decodeJSONBody(w, r, &req, logger) {
			return
		}
		state, err := svc.Remove(r.Context(), req.Address, req.AdapterID)
		if err != nil {
			writeBluetoothError(w, logger, err)
			return
		}
		ensureBluetoothStateSlices(&state)
		writeJSON(w, http.StatusOK, state, logger)
	})

	mux.HandleFunc("POST /api/bluetooth/volume", func(w http.ResponseWriter, r *http.Request) {
		if !requireSvc(w) {
			return
		}
		var req bluetoothVolumeRequest
		if !decodeJSONBody(w, r, &req, logger) {
			return
		}
		if req.Volume == nil && req.Muted == nil {
			writeJSON(w, http.StatusBadRequest, apiErrorResponse{Error: "volume or muted is required"}, logger)
			return
		}
		state, err := svc.SetVolume(r.Context(), req.Address, req.Volume, req.Muted)
		if err != nil {
			writeBluetoothError(w, logger, err)
			return
		}
		ensureBluetoothStateSlices(&state)
		writeJSON(w, http.StatusOK, state, logger)
	})
}

func ensureBluetoothStateSlices(s *bluetooth.State) {
	if s.Adapters == nil {
		s.Adapters = []bluetooth.Adapter{}
	}
	if s.Devices == nil {
		s.Devices = []bluetooth.Device{}
	}
}

func writeBluetoothError(w http.ResponseWriter, logger *slog.Logger, err error) {
	status := http.StatusBadGateway
	switch {
	case errors.Is(err, bluetooth.ErrInvalidArgument):
		status = http.StatusBadRequest
	case errors.Is(err, bluetooth.ErrDeviceNotFound), errors.Is(err, bluetooth.ErrAdapterNotFound):
		status = http.StatusNotFound
	case errors.Is(err, bluetooth.ErrUnavailable):
		status = http.StatusServiceUnavailable
	}
	logger.Warn("bluetooth request failed", "status", status, "error", err)
	writeJSON(w, status, apiErrorResponse{Error: err.Error()}, logger)
}
