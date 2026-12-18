package connect

import (
	"errors"
	"log/slog"
	"net/http"
)

var (
	// ErrUnavailable is returned when Spotify Connect is disabled, missing binaries, or not running.
	ErrUnavailable = errors.New("spotify connect is unavailable")
	// ErrNotAuthenticated is returned when go-librespot has no active Spotify session yet.
	ErrNotAuthenticated = errors.New("spotify connect is not authenticated")
	// ErrInvalidArgument is returned for invalid playback, seek, or pairing inputs.
	ErrInvalidArgument = errors.New("invalid argument")
)

// Config configures the local go-librespot daemon and MP3 stream hub.
type Config struct {
	Enabled     *bool
	BinaryPath  string
	EncoderPath string
	DataDir     string
	DeviceName  string
	APIPort     int
	APIURL      string
	StreamURL   string
	HTTPClient  *http.Client
	Logger      *slog.Logger
}

// Track describes the currently playing or upcoming Spotify Connect track.
type Track struct {
	URI           string   `json:"uri"`
	Name          string   `json:"name"`
	ArtistNames   []string `json:"artist_names"`
	AlbumName     string   `json:"album_name"`
	AlbumURI      string   `json:"album_uri,omitempty"`
	AlbumCoverURL string   `json:"album_cover_url,omitempty"`
	PositionMs    int64    `json:"position_ms"`
	DurationMs    int64    `json:"duration_ms"`
}

// DeviceAuth holds the in-flight spotify.com/pair authorization code and URL.
type DeviceAuth struct {
	URL       string `json:"url"`
	Code      string `json:"code"`
	ExpiresAt string `json:"expires_at"`
}

// QueueEntry describes one item in the active Spotify Connect play order.
type QueueEntry struct {
	URI      string `json:"uri"`
	UID      string `json:"uid,omitempty"`
	Provider string `json:"provider"`
	Track    *Track `json:"track,omitempty"`
}

// Queue represents the previous, current, and upcoming Spotify Connect queue.
type Queue struct {
	PrevTracks []QueueEntry `json:"prev_tracks"`
	Track      *QueueEntry  `json:"track,omitempty"`
	NextTracks []QueueEntry `json:"next_tracks"`
}

// Status summarizes the local Spotify Connect daemon, auth state, playback state, and Sonos target.
type Status struct {
	Enabled         bool        `json:"enabled"`
	Running         bool        `json:"running"`
	Authenticated   bool        `json:"authenticated"`
	PlaybackReady   bool        `json:"playback_ready"`
	AuthMode        string      `json:"auth_mode,omitempty"`
	DeviceName      string      `json:"device_name,omitempty"`
	Username        string      `json:"username,omitempty"`
	Pairing         *DeviceAuth `json:"pairing,omitempty"`
	Stopped         bool        `json:"stopped"`
	Paused          bool        `json:"paused"`
	Buffering       bool        `json:"buffering"`
	RepeatContext   bool        `json:"repeat_context"`
	RepeatTrack     bool        `json:"repeat_track"`
	ShuffleContext  bool        `json:"shuffle_context"`
	ContextURI      string      `json:"context_uri,omitempty"`
	ContextName     string      `json:"context_name,omitempty"`
	Track           *Track      `json:"track,omitempty"`
	NextTrack       *Track      `json:"next_track,omitempty"`
	TargetSpeakerID string      `json:"target_speaker_id,omitempty"`
	StreamListeners int         `json:"stream_listeners"`
	Message         string      `json:"message,omitempty"`
}
