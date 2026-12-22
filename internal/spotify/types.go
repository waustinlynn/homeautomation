package spotify

import (
	"errors"
	"fmt"
)

var (
	// ErrNotConfigured is returned when SPOTIFY_CLIENT_ID is not set.
	ErrNotConfigured = errors.New("spotify client_id is not configured")
	// ErrNotConnected is returned when no Spotify refresh/access token is connected.
	ErrNotConnected = errors.New("spotify account is not connected")
	// ErrAccountNotFound is returned when a requested Spotify account ID is not connected.
	ErrAccountNotFound = errors.New("spotify account not found")
	// ErrInvalidArgument is returned for invalid auth parameters, URIs, or search inputs.
	ErrInvalidArgument = errors.New("invalid argument")
)

// APIError captures an upstream Spotify Accounts or Web API error response.
type APIError struct {
	StatusCode int
	Message    string
	RetryAfter int
}

func (e *APIError) Error() string {
	if e.Message != "" {
		return fmt.Sprintf("spotify api error (%d): %s", e.StatusCode, e.Message)
	}
	return fmt.Sprintf("spotify api error (%d)", e.StatusCode)
}

// AccountStatus describes one connected Spotify account.
type AccountStatus struct {
	ID             string   `json:"id"`
	UserName       string   `json:"user_name,omitempty"`
	Default        bool     `json:"default"`
	TokenPersisted bool     `json:"token_persisted"`
	Scopes         []string `json:"scopes,omitempty"`
	LibraryEnabled bool     `json:"library_enabled"`
	HistoryEnabled bool     `json:"history_enabled"`
}

// Status describes the current Spotify configuration and connection state.
type Status struct {
	Configured       bool            `json:"configured"`
	Connected        bool            `json:"connected"`
	UserName         string          `json:"user_name,omitempty"`
	ActiveAccountID  string          `json:"active_account_id,omitempty"`
	DefaultAccountID string          `json:"default_account_id,omitempty"`
	Accounts         []AccountStatus `json:"accounts,omitempty"`
	RedirectURI      string          `json:"redirect_uri,omitempty"`
	TokenPersisted   bool            `json:"token_persisted"`
	AuthMode         string          `json:"auth_mode,omitempty"`
	Scopes           []string        `json:"scopes,omitempty"`
	LibraryEnabled   bool            `json:"library_enabled"`
	HistoryEnabled   bool            `json:"history_enabled"`
	Message          string          `json:"message,omitempty"`
}

// Item represents a playable Spotify playlist, album, or track returned to the UI.
type Item struct {
	ID         string `json:"id"`
	Type       string `json:"type"`
	URI        string `json:"uri"`
	Name       string `json:"name"`
	Subtitle   string `json:"subtitle,omitempty"`
	ImageURL   string `json:"image_url,omitempty"`
	TrackCount int    `json:"track_count,omitempty"`
	DurationMS int    `json:"duration_ms,omitempty"`
	PlayedAt   string `json:"played_at,omitempty"`
}
