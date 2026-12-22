package queue

import (
	"context"
	"errors"
	"strings"
)

var (
	// ErrInvalidArgument is returned when a queue operation receives invalid inputs or positions.
	ErrInvalidArgument = errors.New("invalid queue argument")
	// ErrNotManaged is returned when an operation targets a queue not currently managed by the engine.
	ErrNotManaged = errors.New("target queue is not managed")
	// ErrEmptyQueue is returned when playback is requested on an empty queue.
	ErrEmptyQueue = errors.New("queue is empty")
)

// RepeatMode represents canonical repeat behavior owned by the Go queue engine.
type RepeatMode string

const (
	RepeatOff RepeatMode = "off"
	RepeatAll RepeatMode = "all"
	RepeatOne RepeatMode = "one"
)

// NormalizeRepeatMode parses and validates a repeat mode string.
func NormalizeRepeatMode(raw string) (RepeatMode, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "off", "none":
		return RepeatOff, true
	case "all":
		return RepeatAll, true
	case "one":
		return RepeatOne, true
	default:
		return "", false
	}
}

// Track represents a single playable track entry in the Go-owned queue.
type Track struct {
	ID          string `json:"id"`
	URI         string `json:"uri"`
	Title       string `json:"title"`
	Artist      string `json:"artist,omitempty"`
	Album       string `json:"album,omitempty"`
	AlbumArtURI string `json:"album_art_uri,omitempty"`
	DurationMs  int64  `json:"duration_ms,omitempty"`
}

// Snapshot is a point-in-time copy of a target's canonical queue state.
type Snapshot struct {
	TargetID string     `json:"target_id"`
	Managed  bool       `json:"managed"`
	Current  *Track     `json:"current,omitempty"`
	UpNext   []Track    `json:"up_next"`
	History  []Track    `json:"history"`
	Shuffle  bool       `json:"shuffle"`
	Repeat   RepeatMode `json:"repeat"`
	Version  uint64     `json:"version"`
}

// PlaybackObservation describes the live state observed from a target playback platform.
type PlaybackObservation struct {
	Active        bool
	PlaybackState string
	TrackURI      string
	QueuePosition int
	PositionMs    int64
	DurationMs    int64
}

// PlatformAdapter abstracts the target playback device (e.g. Sonos UPnP)
// for the reactive sliding-window queue engine.
type PlatformAdapter interface {
	Observe(ctx context.Context, targetID string) (PlaybackObservation, error)
	ReadWindow(ctx context.Context, targetID string) (uris []string, currentPos int, active bool, err error)
	LoadAndPlay(ctx context.Context, targetID string, tracks []Track, startIndex int, repeatOne bool) error
	LoadPaused(ctx context.Context, targetID string, tracks []Track, startIndex int, repeatOne bool) error
	SetRepeatOne(ctx context.Context, targetID string, repeatOne bool) error
	RemoveTrack(ctx context.Context, targetID string, pos int) error
	AppendTrack(ctx context.Context, targetID string, track Track) error
	ClearQueue(ctx context.Context, targetID string) error
	ClearQueueExcept(ctx context.Context, targetID string, keepPos int) error
	SeekTime(ctx context.Context, targetID string, positionMs int64) error
}
