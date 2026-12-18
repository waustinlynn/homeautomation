package connect

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

type apiRoot struct {
	PlaybackReady bool `json:"playback_ready"`
}

type apiTrack struct {
	URI           string   `json:"uri"`
	Name          string   `json:"name"`
	ArtistNames   []string `json:"artist_names"`
	AlbumName     string   `json:"album_name"`
	AlbumURI      string   `json:"album_uri"`
	AlbumCoverURL string   `json:"album_cover_url"`
	Position      int64    `json:"position"`
	Duration      int64    `json:"duration"`
}

func (t *apiTrack) toTrack() *Track {
	if t == nil {
		return nil
	}
	artists := make([]string, len(t.ArtistNames))
	copy(artists, t.ArtistNames)
	return &Track{
		URI:           t.URI,
		Name:          t.Name,
		ArtistNames:   artists,
		AlbumName:     t.AlbumName,
		AlbumURI:      t.AlbumURI,
		AlbumCoverURL: t.AlbumCoverURL,
		PositionMs:    t.Position,
		DurationMs:    t.Duration,
	}
}

type apiStatus struct {
	Username       string    `json:"username"`
	DeviceID       string    `json:"device_id"`
	DeviceType     string    `json:"device_type"`
	DeviceName     string    `json:"device_name"`
	ContextURI     string    `json:"context_uri"`
	ContextName    string    `json:"context_name"`
	Stopped        bool      `json:"stopped"`
	Paused         bool      `json:"paused"`
	Buffering      bool      `json:"buffering"`
	RepeatContext  bool      `json:"repeat_context"`
	RepeatTrack    bool      `json:"repeat_track"`
	ShuffleContext bool      `json:"shuffle_context"`
	Track          *apiTrack `json:"track"`
	NextTrack      *apiTrack `json:"next_track"`
}

type apiQueueEntry struct {
	URI      string    `json:"uri"`
	UID      string    `json:"uid"`
	Provider string    `json:"provider"`
	Track    *apiTrack `json:"track"`
}

func (e apiQueueEntry) toQueueEntry() QueueEntry {
	return QueueEntry{
		URI:      e.URI,
		UID:      e.UID,
		Provider: e.Provider,
		Track:    e.Track.toTrack(),
	}
}

type apiQueue struct {
	PrevTracks []apiQueueEntry `json:"prev_tracks"`
	Track      *apiQueueEntry  `json:"track"`
	NextTracks []apiQueueEntry `json:"next_tracks"`
}

type apiPlayRequest struct {
	URI       string `json:"uri"`
	SkipToURI string `json:"skip_to_uri,omitempty"`
	Paused    bool   `json:"paused,omitempty"`
	Position  int64  `json:"position,omitempty"`
}

// Client communicates with go-librespot's local REST API.
type Client struct {
	baseURL string
	http    *http.Client
}

// NewClient constructs a Client targeting baseURL (for example http://127.0.0.1:3678).
func NewClient(baseURL string, httpClient *http.Client) *Client {
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 5 * time.Second}
	}
	return &Client{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		http:    httpClient,
	}
}

// GetRoot checks API reachability and whether the session is bootstrapped for /player/play.
func (c *Client) GetRoot(ctx context.Context) (bool, error) {
	var resp apiRoot
	status, err := c.doJSON(ctx, http.MethodGet, "/", nil, &resp)
	if err != nil {
		return false, err
	}
	if status != http.StatusOK {
		return false, fmt.Errorf("unexpected root status %d", status)
	}
	return resp.PlaybackReady, nil
}

// GetStatus returns the current player status or ErrNotAuthenticated on HTTP 204.
func (c *Client) GetStatus(ctx context.Context) (*apiStatus, error) {
	var resp apiStatus
	status, err := c.doJSON(ctx, http.MethodGet, "/status", nil, &resp)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNoContent {
		return nil, ErrNotAuthenticated
	}
	return &resp, nil
}

// GetAuthCode returns the active device_auth pairing code/URL, or nil when none is active.
func (c *Client) GetAuthCode(ctx context.Context) (*DeviceAuth, error) {
	var resp DeviceAuth
	status, err := c.doJSON(ctx, http.MethodGet, "/auth/code", nil, &resp)
	if err != nil {
		return nil, err
	}
	if status == http.StatusNoContent || strings.TrimSpace(resp.Code) == "" {
		return nil, nil
	}
	return &resp, nil
}

// Play starts playing a Spotify context or track URI.
func (c *Client) Play(ctx context.Context, uri, skipToURI string, positionMs int64, paused bool) error {
	cleanURI := strings.TrimSpace(uri)
	if cleanURI == "" {
		return fmt.Errorf("%w: spotify uri is required", ErrInvalidArgument)
	}
	req := apiPlayRequest{
		URI:       cleanURI,
		SkipToURI: strings.TrimSpace(skipToURI),
		Paused:    paused,
		Position:  positionMs,
	}
	_, err := c.doJSON(ctx, http.MethodPost, "/player/play", req, nil)
	return err
}

// Pause pauses active playback without disconnecting the Spotify session.
func (c *Client) Pause(ctx context.Context) error {
	_, err := c.doJSON(ctx, http.MethodPost, "/player/pause", nil, nil)
	return err
}

// Resume resumes paused playback.
func (c *Client) Resume(ctx context.Context) error {
	_, err := c.doJSON(ctx, http.MethodPost, "/player/resume", nil, nil)
	return err
}

// PlayPause toggles between playing and paused states.
func (c *Client) PlayPause(ctx context.Context) error {
	_, err := c.doJSON(ctx, http.MethodPost, "/player/playpause", nil, nil)
	return err
}

// Next skips to the next track (or to a specific track URI when non-empty).
func (c *Client) Next(ctx context.Context, uri string) error {
	var body any
	if clean := strings.TrimSpace(uri); clean != "" {
		body = map[string]string{"uri": clean}
	}
	_, err := c.doJSON(ctx, http.MethodPost, "/player/next", body, nil)
	return err
}

// Prev skips to the previous track or rewinds the current track.
func (c *Client) Prev(ctx context.Context, allowSeeking bool) error {
	body := map[string]bool{"allow_seeking": allowSeeking}
	_, err := c.doJSON(ctx, http.MethodPost, "/player/prev", body, nil)
	return err
}

// Seek seeks the current track to positionMs milliseconds.
func (c *Client) Seek(ctx context.Context, positionMs int64) error {
	if positionMs < 0 {
		return fmt.Errorf("%w: position_ms must be non-negative", ErrInvalidArgument)
	}
	body := map[string]int64{"position": positionMs}
	_, err := c.doJSON(ctx, http.MethodPost, "/player/seek", body, nil)
	return err
}

// SetShuffle enables or disables context shuffle.
func (c *Client) SetShuffle(ctx context.Context, enabled bool) error {
	body := map[string]bool{"shuffle_context": enabled}
	_, err := c.doJSON(ctx, http.MethodPost, "/player/shuffle_context", body, nil)
	return err
}

// SetRepeatContext enables or disables context repeat.
func (c *Client) SetRepeatContext(ctx context.Context, enabled bool) error {
	body := map[string]bool{"repeat_context": enabled}
	_, err := c.doJSON(ctx, http.MethodPost, "/player/repeat_context", body, nil)
	return err
}

// SetRepeatTrack enables or disables single-track repeat.
func (c *Client) SetRepeatTrack(ctx context.Context, enabled bool) error {
	body := map[string]bool{"repeat_track": enabled}
	_, err := c.doJSON(ctx, http.MethodPost, "/player/repeat_track", body, nil)
	return err
}

// GetQueue fetches the active Spotify Connect play order (including autoplay entries).
func (c *Client) GetQueue(ctx context.Context) (Queue, error) {
	var resp apiQueue
	status, err := c.doJSON(ctx, http.MethodGet, "/player/queue", nil, &resp)
	if err != nil {
		return Queue{}, err
	}
	if status == http.StatusNoContent {
		return Queue{
			PrevTracks: []QueueEntry{},
			NextTracks: []QueueEntry{},
		}, nil
	}
	out := Queue{
		PrevTracks: make([]QueueEntry, 0, len(resp.PrevTracks)),
		NextTracks: make([]QueueEntry, 0, len(resp.NextTracks)),
	}
	for _, entry := range resp.PrevTracks {
		out.PrevTracks = append(out.PrevTracks, entry.toQueueEntry())
	}
	if resp.Track != nil {
		cur := resp.Track.toQueueEntry()
		out.Track = &cur
	}
	for _, entry := range resp.NextTracks {
		out.NextTracks = append(out.NextTracks, entry.toQueueEntry())
	}
	return out, nil
}

// AddToQueue appends a track URI to the user's Spotify Connect queue.
func (c *Client) AddToQueue(ctx context.Context, uri string) error {
	clean := strings.TrimSpace(uri)
	if clean == "" {
		return fmt.Errorf("%w: track uri is required", ErrInvalidArgument)
	}
	body := map[string]string{"uri": clean}
	_, err := c.doJSON(ctx, http.MethodPost, "/player/add_to_queue", body, nil)
	return err
}

func (c *Client) doJSON(ctx context.Context, method, path string, reqBody, dst any) (int, error) {
	var bodyReader io.Reader
	if reqBody != nil {
		encoded, err := json.Marshal(reqBody)
		if err != nil {
			return 0, fmt.Errorf("encode request: %w", err)
		}
		bodyReader = bytes.NewReader(encoded)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.baseURL+path, bodyReader)
	if err != nil {
		return 0, err
	}
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := c.http.Do(req)
	if err != nil {
		return 0, fmt.Errorf("%w: %v", ErrUnavailable, err)
	}
	defer resp.Body.Close()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return resp.StatusCode, err
	}

	if resp.StatusCode == http.StatusNoContent {
		return resp.StatusCode, nil
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := strings.TrimSpace(string(raw))
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		if resp.StatusCode == http.StatusBadRequest {
			return resp.StatusCode, fmt.Errorf("%w: %s", ErrInvalidArgument, msg)
		}
		if resp.StatusCode == http.StatusUnauthorized {
			return resp.StatusCode, fmt.Errorf("%w: %s", ErrNotAuthenticated, msg)
		}
		return resp.StatusCode, fmt.Errorf("go-librespot api error (%d): %s", resp.StatusCode, msg)
	}

	if dst != nil && len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, dst); err != nil {
			return resp.StatusCode, fmt.Errorf("decode go-librespot response: %w", err)
		}
	}
	return resp.StatusCode, nil
}
