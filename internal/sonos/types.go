package sonos

import (
	"errors"
	"fmt"
	"time"
)

var (
	// ErrNoSpeakersFound is returned when no Sonos devices respond on the network.
	ErrNoSpeakersFound = errors.New("no sonos speakers found on the local network")
	// ErrSpeakerNotFound is returned when a requested speaker ID is not present in topology.
	ErrSpeakerNotFound = errors.New("sonos speaker not found")
	// ErrStationNotFound is returned when a requested station ID is not found.
	ErrStationNotFound = errors.New("sonos station not found")
	// ErrInvalidArgument is returned for invalid playback, volume, or grouping parameters.
	ErrInvalidArgument = errors.New("invalid argument")
)

// SOAPError captures a UPnP/SOAP fault returned by a Sonos speaker.
type SOAPError struct {
	HTTPStatus    int
	FaultCode     string
	FaultString   string
	UPnPErrorCode string
}

func (e *SOAPError) Error() string {
	if e.UPnPErrorCode != "" {
		return fmt.Sprintf("sonos soap error (http %d, upnp %s): %s", e.HTTPStatus, e.UPnPErrorCode, e.FaultString)
	}
	if e.FaultString != "" {
		return fmt.Sprintf("sonos soap error (http %d, %s): %s", e.HTTPStatus, e.FaultCode, e.FaultString)
	}
	return fmt.Sprintf("sonos soap error (http %d)", e.HTTPStatus)
}

// Speaker describes a visible Sonos zone player discovered on the local network.
type Speaker struct {
	ID            string `json:"id"`
	Name          string `json:"name"`
	IP            string `json:"ip"`
	Port          int    `json:"port"`
	GroupID       string `json:"group_id"`
	CoordinatorID string `json:"coordinator_id"`
	IsCoordinator bool   `json:"is_coordinator"`
	PlaybackState string `json:"playback_state,omitempty"`
	NowPlaying    string `json:"now_playing,omitempty"`
	PlayMode      string `json:"play_mode,omitempty"`
	Volume        int    `json:"volume"`
}

// Addr returns the host:port address for SOAP/HTTP requests to this speaker.
func (s Speaker) Addr() string {
	port := s.Port
	if port <= 0 {
		port = 1400
	}
	return fmt.Sprintf("%s:%d", s.IP, port)
}

// CurrentTrack describes the active track metadata and playback position on a Sonos group.
type CurrentTrack struct {
	Title       string `json:"title,omitempty"`
	Artist      string `json:"artist,omitempty"`
	Album       string `json:"album,omitempty"`
	AlbumArtURI string `json:"album_art_uri,omitempty"`
	TrackURI    string `json:"track_uri,omitempty"`
	SpotifyURI  string `json:"spotify_uri,omitempty"`
	QueueIndex  int    `json:"queue_index,omitempty"`
	PositionMs  int64  `json:"position_ms,omitempty"`
	DurationMs  int64  `json:"duration_ms,omitempty"`
}

// Group describes a Sonos zone group led by a coordinator speaker.
type Group struct {
	ID              string        `json:"id"`
	CoordinatorID   string        `json:"coordinator_id"`
	CoordinatorName string        `json:"coordinator_name"`
	MemberIDs       []string      `json:"member_ids"`
	Members         []Speaker     `json:"members"`
	PlaybackState   string        `json:"playback_state,omitempty"`
	NowPlaying      string        `json:"now_playing,omitempty"`
	CurrentURI      string        `json:"current_uri,omitempty"`
	PlayMode        string        `json:"play_mode,omitempty"`
	CurrentTrack    *CurrentTrack `json:"current_track,omitempty"`
	QueueManaged    bool          `json:"queue_managed,omitempty"`
	QueueVersion    uint64        `json:"queue_version,omitempty"`
}

// QueueItem describes a single entry in a Sonos speaker's Q:0 playback queue.
type QueueItem struct {
	Position    int    `json:"position"`
	ObjectID    string `json:"object_id"`
	Title       string `json:"title"`
	Artist      string `json:"artist,omitempty"`
	Album       string `json:"album,omitempty"`
	AlbumArtURI string `json:"album_art_uri,omitempty"`
	URI         string `json:"uri,omitempty"`
	SpotifyURI  string `json:"spotify_uri,omitempty"`
	DurationMs  int64  `json:"duration_ms,omitempty"`
}

// Queue represents the playback queue for a group coordinator.
type Queue struct {
	CoordinatorID   string      `json:"coordinator_id"`
	Managed         bool        `json:"managed"`
	CurrentPosition int         `json:"current_position"`
	Total           int         `json:"total"`
	Items           []QueueItem `json:"items"`
	History         []QueueItem `json:"history,omitempty"`
	Shuffle         bool        `json:"shuffle,omitempty"`
	Repeat          string      `json:"repeat,omitempty"`
	Version         uint64      `json:"version,omitempty"`
}

// State represents the current Sonos topology and playback/volume state.
type State struct {
	Speakers     []Speaker `json:"speakers"`
	Groups       []Group   `json:"groups"`
	DiscoveredAt time.Time `json:"discovered_at"`
	Message      string    `json:"message,omitempty"`
}

// Station describes a playable Sonos Favorite or saved Radio Station.
type Station struct {
	ID          string `json:"id"`
	Title       string `json:"title"`
	Source      string `json:"source"`
	Description string `json:"description,omitempty"`
	Type        string `json:"type,omitempty"`
	URI         string `json:"uri"`
	MetaData    string `json:"-"`
	AlbumArtURI string `json:"album_art_uri,omitempty"`
}

// SpotifyTrack represents a Spotify track URI and display metadata for queueing.
type SpotifyTrack struct {
	URI         string
	Title       string
	Artist      string
	Album       string
	AlbumArtURI string
	DurationMs  int64
}
