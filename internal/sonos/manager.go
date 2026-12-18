package sonos

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"
)

// Config configures the local Sonos UPnP manager.
type Config struct {
	SeedIPs         []string
	DiscoverTimeout time.Duration
	HTTPTimeout     time.Duration
	StationCacheTTL time.Duration
	SettleDelay     time.Duration
	SpotifySID      int
	SpotifySN       int
	HTTPClient      *http.Client
	DiscoverFunc    func(context.Context) ([]string, error)
	Logger          *slog.Logger
}

// Manager discovers Sonos speakers on the LAN, lists stations, controls playback, and manages groups.
type Manager struct {
	cfg    Config
	client *http.Client
	logger *slog.Logger

	mu            sync.RWMutex
	knownAddrs    []string
	stationsCache []Station
	stationsAt    time.Time
	spotifyAcct   *spotifyAccount
}

// NewManager creates a Sonos Manager with sensible defaults for LAN operation.
func NewManager(cfg Config) *Manager {
	if cfg.DiscoverTimeout <= 0 {
		cfg.DiscoverTimeout = 2 * time.Second
	}
	if cfg.HTTPTimeout <= 0 {
		cfg.HTTPTimeout = 4 * time.Second
	}
	if cfg.StationCacheTTL <= 0 {
		cfg.StationCacheTTL = 60 * time.Second
	}
	if cfg.SettleDelay < 0 {
		cfg.SettleDelay = 0
	} else if cfg.SettleDelay == 0 && cfg.DiscoverFunc == nil && cfg.HTTPClient == nil {
		// Default settle delay for real hardware topology convergence after join/ungroup.
		cfg.SettleDelay = 200 * time.Millisecond
	}
	if cfg.DiscoverFunc == nil {
		timeout := cfg.DiscoverTimeout
		cfg.DiscoverFunc = func(ctx context.Context) ([]string, error) {
			return Discover(ctx, timeout)
		}
	}
	client := cfg.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: cfg.HTTPTimeout}
	}
	logger := cfg.Logger
	if logger == nil {
		logger = slog.Default()
	}

	var seeds []string
	for _, raw := range cfg.SeedIPs {
		if ep, ok := normalizeEndpoint(raw); ok && !slices.Contains(seeds, ep) {
			seeds = append(seeds, ep)
		}
	}
	cfg.SeedIPs = seeds

	return &Manager{
		cfg:        cfg,
		client:     client,
		logger:     logger,
		knownAddrs: slices.Clone(seeds),
	}
}

// GetState discovers or queries Sonos topology and enriches groups and speakers with playback and volume state.
func (m *Manager) GetState(ctx context.Context, forceDiscover bool) (State, error) {
	speakers, groups, _, err := m.fetchTopology(ctx, forceDiscover)
	if err != nil {
		return State{}, err
	}

	m.enrichState(ctx, speakers, groups)
	return State{
		Speakers:     speakers,
		Groups:       groups,
		DiscoveredAt: time.Now().UTC(),
	}, nil
}

// ListStations fetches saved Sonos Favorites (FV:2) and Radio Stations (R:0/0), using a short cache.
func (m *Manager) ListStations(ctx context.Context, forceRefresh bool) ([]Station, error) {
	if !forceRefresh {
		m.mu.RLock()
		if len(m.stationsCache) > 0 && time.Since(m.stationsAt) < m.cfg.StationCacheTTL {
			cached := slices.Clone(m.stationsCache)
			m.mu.RUnlock()
			return cached, nil
		}
		m.mu.RUnlock()
	}

	addr, err := m.findReachableAddr(ctx, forceRefresh)
	if err != nil {
		return nil, err
	}

	speakerBaseURL := "http://" + addr
	favs, favErr := m.browseAllStations(ctx, addr, "FV:2", "favorite", speakerBaseURL)
	radios, radioErr := m.browseAllStations(ctx, addr, "R:0/0", "radio", speakerBaseURL)

	if favErr != nil && radioErr != nil {
		return nil, favErr
	}
	if favErr != nil {
		m.logger.Warn("browse sonos favorites failed", "addr", addr, "error", favErr)
	}
	if radioErr != nil {
		m.logger.Warn("browse sonos radio stations failed", "addr", addr, "error", radioErr)
	}

	// Merge FV:2 first so curated favorites take precedence on URI deduplication.
	seenURI := make(map[string]struct{}, len(favs)+len(radios))
	merged := make([]Station, 0, len(favs)+len(radios))
	for _, st := range append(favs, radios...) {
		if _, dup := seenURI[st.URI]; dup {
			continue
		}
		seenURI[st.URI] = struct{}{}
		merged = append(merged, st)
	}

	m.mu.Lock()
	m.stationsCache = slices.Clone(merged)
	m.stationsAt = time.Now()
	m.mu.Unlock()

	return merged, nil
}

// PlayStation plays the specified station on the group containing speakerID.
func (m *Manager) PlayStation(ctx context.Context, speakerID, stationID string) error {
	if strings.TrimSpace(speakerID) == "" || strings.TrimSpace(stationID) == "" {
		return fmt.Errorf("%w: speaker_id and station_id are required", ErrInvalidArgument)
	}

	station, err := m.lookupStation(ctx, stationID)
	if err != nil {
		return err
	}

	speakers, _, _, err := m.fetchTopology(ctx, false)
	if err != nil {
		return err
	}
	coord, err := resolveCoordinator(speakers, speakerID)
	if err != nil {
		return err
	}

	addr := coord.Addr()
	if isContainerStation(station) {
		return m.playViaQueue(ctx, addr, coord.ID, station)
	}

	if err := setAVTransportURI(ctx, m.client, addr, station.URI, station.MetaData); err != nil {
		var soapErr *SOAPError
		if errors.As(err, &soapErr) && (soapErr.UPnPErrorCode == "714" || soapErr.UPnPErrorCode == "804") {
			return m.playViaQueue(ctx, addr, coord.ID, station)
		}
		return err
	}
	if err := playAVTransport(ctx, m.client, addr); err != nil {
		return err
	}
	return nil
}

func (m *Manager) playViaQueue(ctx context.Context, addr, coordinatorID string, station Station) error {
	if err := removeAllTracksFromQueue(ctx, m.client, addr); err != nil {
		return err
	}
	if _, err := addURIToQueue(ctx, m.client, addr, station.URI, station.MetaData); err != nil {
		return err
	}
	if err := setAVTransportURI(ctx, m.client, addr, "x-rincon-queue:"+coordinatorID+"#0", ""); err != nil {
		return err
	}
	if err := playAVTransport(ctx, m.client, addr); err != nil {
		return err
	}
	return nil
}

// PlaySpotify plays or queues a Spotify playlist, album, or track on the group containing speakerID.
func (m *Manager) PlaySpotify(ctx context.Context, speakerID, spotifyURI, title string, queueOnly, shuffle bool) error {
	if strings.TrimSpace(speakerID) == "" {
		return fmt.Errorf("%w: speaker_id is required", ErrInvalidArgument)
	}
	ref, err := ParseSpotifyURI(spotifyURI)
	if err != nil {
		return err
	}

	speakers, _, _, err := m.fetchTopology(ctx, false)
	if err != nil {
		return err
	}
	coord, err := resolveCoordinator(speakers, speakerID)
	if err != nil {
		return err
	}
	addr := coord.Addr()

	candidates := m.spotifyAccountCandidates(ctx, addr)
	if !queueOnly {
		if err := removeAllTracksFromQueue(ctx, m.client, addr); err != nil {
			return err
		}
	}

	var (
		workingAcct *spotifyAccount
		numAdded    int
		lastErr     error
	)
	for _, acct := range candidates {
		uri, metadata := buildSonosSpotifyMedia(ref, title, acct)
		added, err := addURIToQueue(ctx, m.client, addr, uri, metadata)
		if err != nil {
			var soapErr *SOAPError
			if errors.As(err, &soapErr) {
				lastErr = err
				continue
			}
			return err
		}
		acctCopy := acct
		workingAcct = &acctCopy
		numAdded = added
		break
	}
	if workingAcct == nil {
		return lastErr
	}

	m.mu.Lock()
	m.spotifyAcct = workingAcct
	m.mu.Unlock()

	if queueOnly {
		return nil
	}

	if err := setAVTransportURI(ctx, m.client, addr, "x-rincon-queue:"+coord.ID+"#0", ""); err != nil {
		return err
	}
	if shuffle {
		curMode, _ := getTransportSettings(ctx, m.client, addr)
		if err := setPlayMode(ctx, m.client, addr, shufflePlayModePreservingRepeat(curMode)); err != nil {
			var soapErr *SOAPError
			if errors.As(err, &soapErr) && soapErr.UPnPErrorCode == "712" {
				m.logger.Warn("sonos speaker rejected shuffle play mode", "speaker_id", coord.ID, "error", err)
			} else {
				return err
			}
		}
		if numAdded > 1 {
			startTrack := 1 + rand.IntN(numAdded)
			_ = seekTrack(ctx, m.client, addr, startTrack)
		}
	}
	return playAVTransport(ctx, m.client, addr)
}

// PlaySpotifyTracks enqueues a batch of Spotify tracks on the group containing speakerID
// and returns the number of tracks enqueued.
func (m *Manager) PlaySpotifyTracks(ctx context.Context, speakerID string, tracks []SpotifyTrack, queueOnly, shuffle bool) (int, error) {
	if strings.TrimSpace(speakerID) == "" {
		return 0, fmt.Errorf("%w: speaker_id is required", ErrInvalidArgument)
	}
	if len(tracks) == 0 {
		return 0, fmt.Errorf("%w: at least one spotify track is required", ErrInvalidArgument)
	}
	const maxBatchTracks = 50
	if len(tracks) > maxBatchTracks {
		tracks = tracks[:maxBatchTracks]
	}

	type parsedTrack struct {
		ref   SpotifyRef
		title string
	}
	parsed := make([]parsedTrack, 0, len(tracks))
	for _, tr := range tracks {
		ref, err := ParseSpotifyURI(tr.URI)
		if err != nil {
			return 0, err
		}
		if ref.Kind != "track" {
			return 0, fmt.Errorf("%w: expected spotify track uri, got %q", ErrInvalidArgument, ref.Kind)
		}
		parsed = append(parsed, parsedTrack{ref: ref, title: tr.Title})
	}

	speakers, _, _, err := m.fetchTopology(ctx, false)
	if err != nil {
		return 0, err
	}
	coord, err := resolveCoordinator(speakers, speakerID)
	if err != nil {
		return 0, err
	}
	addr := coord.Addr()

	candidates := m.spotifyAccountCandidates(ctx, addr)
	if !queueOnly {
		if err := removeAllTracksFromQueue(ctx, m.client, addr); err != nil {
			return 0, err
		}
	}

	var (
		workingAcct *spotifyAccount
		lastErr     error
	)
	for _, acct := range candidates {
		uri, metadata := buildSonosSpotifyMedia(parsed[0].ref, parsed[0].title, acct)
		if _, err := addURIToQueue(ctx, m.client, addr, uri, metadata); err != nil {
			var soapErr *SOAPError
			if errors.As(err, &soapErr) {
				lastErr = err
				continue
			}
			return 0, err
		}
		acctCopy := acct
		workingAcct = &acctCopy
		break
	}
	if workingAcct == nil {
		return 0, lastErr
	}

	m.mu.Lock()
	m.spotifyAcct = workingAcct
	m.mu.Unlock()

	added := 1
	for _, item := range parsed[1:] {
		uri, metadata := buildSonosSpotifyMedia(item.ref, item.title, *workingAcct)
		if _, err := addURIToQueue(ctx, m.client, addr, uri, metadata); err != nil {
			var soapErr *SOAPError
			if errors.As(err, &soapErr) {
				m.logger.Warn("failed to enqueue spotify track", "uri", uri, "error", err)
				continue
			}
			return 0, err
		}
		added++
	}

	if queueOnly {
		return added, nil
	}

	if err := setAVTransportURI(ctx, m.client, addr, "x-rincon-queue:"+coord.ID+"#0", ""); err != nil {
		return 0, err
	}
	if shuffle {
		curMode, _ := getTransportSettings(ctx, m.client, addr)
		if err := setPlayMode(ctx, m.client, addr, shufflePlayModePreservingRepeat(curMode)); err != nil {
			var soapErr *SOAPError
			if errors.As(err, &soapErr) && soapErr.UPnPErrorCode == "712" {
				m.logger.Warn("sonos speaker rejected shuffle play mode", "speaker_id", coord.ID, "error", err)
			} else {
				return 0, err
			}
		}
	}
	if err := playAVTransport(ctx, m.client, addr); err != nil {
		return 0, err
	}
	return added, nil
}

func (m *Manager) spotifyAccountCandidates(ctx context.Context, addr string) []spotifyAccount {
	var candidates []spotifyAccount
	addCandidate := func(acct spotifyAccount) {
		if acct.SID <= 0 {
			return
		}
		if strings.TrimSpace(acct.Desc) == "" {
			acct.Desc = spotifyServiceDesc(acct.SID)
		}
		for _, existing := range candidates {
			if existing.SID == acct.SID && existing.SN == acct.SN {
				return
			}
		}
		candidates = append(candidates, acct)
	}

	if m.cfg.SpotifySID > 0 {
		sn := m.cfg.SpotifySN
		if sn < 0 {
			sn = 0
		}
		addCandidate(spotifyAccount{
			SID:  m.cfg.SpotifySID,
			SN:   sn,
			Desc: spotifyServiceDesc(m.cfg.SpotifySID),
		})
	}

	m.mu.RLock()
	cachedAcct := m.spotifyAcct
	cachedStations := slices.Clone(m.stationsCache)
	m.mu.RUnlock()

	if cachedAcct != nil {
		addCandidate(*cachedAcct)
	}

	if detected, ok := detectSpotifyAccountFromStations(cachedStations); ok {
		addCandidate(detected)
	} else if len(cachedStations) == 0 && len(candidates) == 0 {
		// Best-effort single browse of Sonos Favorites to pick up local Spotify sid/sn if linked.
		if favs, err := m.browseAllStations(ctx, addr, "FV:2", "favorite", "http://"+addr); err == nil {
			if detected, ok := detectSpotifyAccountFromStations(favs); ok {
				addCandidate(detected)
			}
		}
	}

	addCandidate(spotifyAccount{SID: 9, SN: 0, Desc: spotifyServiceDesc(9)})
	addCandidate(spotifyAccount{SID: 12, SN: 0, Desc: spotifyServiceDesc(12)})
	return candidates
}

// ControlPlayback sends play, pause, stop, next, or previous to the coordinator of speakerID's group.
func (m *Manager) ControlPlayback(ctx context.Context, speakerID, action string) error {
	if strings.TrimSpace(speakerID) == "" {
		return fmt.Errorf("%w: speaker_id is required", ErrInvalidArgument)
	}
	act := strings.ToLower(strings.TrimSpace(action))
	switch act {
	case "play", "pause", "stop", "next", "previous", "prev":
	default:
		return fmt.Errorf("%w: action must be play, pause, stop, next, or previous", ErrInvalidArgument)
	}

	speakers, _, _, err := m.fetchTopology(ctx, false)
	if err != nil {
		return err
	}
	coord, err := resolveCoordinator(speakers, speakerID)
	if err != nil {
		return err
	}

	addr := coord.Addr()
	switch act {
	case "play":
		return playAVTransport(ctx, m.client, addr)
	case "pause":
		return pauseAVTransport(ctx, m.client, addr)
	case "stop":
		return stopAVTransport(ctx, m.client, addr)
	case "next":
		return nextAVTransport(ctx, m.client, addr)
	case "previous", "prev":
		return previousAVTransport(ctx, m.client, addr)
	default:
		return ErrInvalidArgument
	}
}

// SetPlayMode sets the AVTransport play mode (shuffle/repeat) on the coordinator of speakerID's group.
func (m *Manager) SetPlayMode(ctx context.Context, speakerID, playMode string) error {
	if strings.TrimSpace(speakerID) == "" {
		return fmt.Errorf("%w: speaker_id is required", ErrInvalidArgument)
	}
	normalized, ok := normalizePlayMode(playMode)
	if !ok {
		return fmt.Errorf("%w: play_mode must be NORMAL, REPEAT_ALL, REPEAT_ONE, SHUFFLE_NOREPEAT, SHUFFLE, or SHUFFLE_REPEAT_ONE", ErrInvalidArgument)
	}

	speakers, _, _, err := m.fetchTopology(ctx, false)
	if err != nil {
		return err
	}
	coord, err := resolveCoordinator(speakers, speakerID)
	if err != nil {
		return err
	}
	return setPlayMode(ctx, m.client, coord.Addr(), normalized)
}

// Seek seeks the current track on the coordinator of speakerID's group to positionMs milliseconds.
func (m *Manager) Seek(ctx context.Context, speakerID string, positionMs int64) error {
	if strings.TrimSpace(speakerID) == "" {
		return fmt.Errorf("%w: speaker_id is required", ErrInvalidArgument)
	}
	if positionMs < 0 {
		return fmt.Errorf("%w: position_ms must be non-negative", ErrInvalidArgument)
	}

	speakers, _, _, err := m.fetchTopology(ctx, false)
	if err != nil {
		return err
	}
	coord, err := resolveCoordinator(speakers, speakerID)
	if err != nil {
		return err
	}
	return seekTime(ctx, m.client, coord.Addr(), formatSonosDuration(positionMs))
}

// GetQueue fetches the coordinator's active Sonos queue (Q:0) and current queue position.
func (m *Manager) GetQueue(ctx context.Context, speakerID string) (Queue, error) {
	if strings.TrimSpace(speakerID) == "" {
		return Queue{}, fmt.Errorf("%w: speaker_id is required", ErrInvalidArgument)
	}

	speakers, _, _, err := m.fetchTopology(ctx, false)
	if err != nil {
		return Queue{}, err
	}
	coord, err := resolveCoordinator(speakers, speakerID)
	if err != nil {
		return Queue{}, err
	}

	addr := coord.Addr()
	currentURI, _, _ := getMediaInfo(ctx, m.client, addr)
	pos, _ := getPositionInfo(ctx, m.client, addr)
	currentPos := 0
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(currentURI)), "x-rincon-queue:") && pos.Track > 0 {
		currentPos = pos.Track
	}

	const pageSize = 100
	const maxItems = 200
	start := 0
	if currentPos > pageSize {
		start = currentPos - 11
	}

	speakerBaseURL := "http://" + addr
	items := make([]QueueItem, 0)
	total := 0
	for len(items) < maxItems {
		reqCount := min(pageSize, maxItems-len(items))
		resultXML, returned, totalMatches, err := browseContentDirectory(ctx, m.client, addr, "Q:0", start, reqCount)
		if err != nil {
			if len(items) == 0 {
				return Queue{}, err
			}
			break
		}
		if totalMatches > total {
			total = totalMatches
		}
		page, err := parseDIDLQueueItems(resultXML, speakerBaseURL, start+1)
		if err != nil {
			if len(items) == 0 {
				return Queue{}, err
			}
			break
		}
		items = append(items, page...)
		if returned <= 0 || (totalMatches > 0 && start+returned >= totalMatches) || len(page) == 0 {
			break
		}
		start += returned
	}

	return Queue{
		CoordinatorID:   coord.ID,
		CurrentPosition: currentPos,
		Total:           total,
		Items:           items,
	}, nil
}

// PlayQueueTrack jumps to and plays the 1-based queue track position on speakerID's coordinator.
func (m *Manager) PlayQueueTrack(ctx context.Context, speakerID string, position int) error {
	if strings.TrimSpace(speakerID) == "" {
		return fmt.Errorf("%w: speaker_id is required", ErrInvalidArgument)
	}
	if position < 1 {
		return fmt.Errorf("%w: position must be >= 1", ErrInvalidArgument)
	}

	speakers, _, _, err := m.fetchTopology(ctx, false)
	if err != nil {
		return err
	}
	coord, err := resolveCoordinator(speakers, speakerID)
	if err != nil {
		return err
	}

	addr := coord.Addr()
	if err := setAVTransportURI(ctx, m.client, addr, "x-rincon-queue:"+coord.ID+"#0", ""); err != nil {
		return err
	}
	if err := seekTrack(ctx, m.client, addr, position); err != nil {
		return err
	}
	return playAVTransport(ctx, m.client, addr)
}

// RemoveQueueTrack removes the 1-based queue track position from speakerID's coordinator queue.
func (m *Manager) RemoveQueueTrack(ctx context.Context, speakerID string, position int) error {
	if strings.TrimSpace(speakerID) == "" {
		return fmt.Errorf("%w: speaker_id is required", ErrInvalidArgument)
	}
	if position < 1 {
		return fmt.Errorf("%w: position must be >= 1", ErrInvalidArgument)
	}

	speakers, _, _, err := m.fetchTopology(ctx, false)
	if err != nil {
		return err
	}
	coord, err := resolveCoordinator(speakers, speakerID)
	if err != nil {
		return err
	}
	return removeTrackFromQueue(ctx, m.client, coord.Addr(), fmt.Sprintf("Q:0/%d", position))
}

// ClearQueue removes all tracks from speakerID's coordinator queue.
func (m *Manager) ClearQueue(ctx context.Context, speakerID string) error {
	if strings.TrimSpace(speakerID) == "" {
		return fmt.Errorf("%w: speaker_id is required", ErrInvalidArgument)
	}

	speakers, _, _, err := m.fetchTopology(ctx, false)
	if err != nil {
		return err
	}
	coord, err := resolveCoordinator(speakers, speakerID)
	if err != nil {
		return err
	}
	return removeAllTracksFromQueue(ctx, m.client, coord.Addr())
}

func normalizePlayMode(raw string) (string, bool) {
	switch strings.ToUpper(strings.TrimSpace(raw)) {
	case "NORMAL", "REPEAT_ALL", "REPEAT_ONE", "SHUFFLE_NOREPEAT", "SHUFFLE", "SHUFFLE_REPEAT_ONE":
		return strings.ToUpper(strings.TrimSpace(raw)), true
	default:
		return "", false
	}
}

func shufflePlayModePreservingRepeat(current string) string {
	switch strings.ToUpper(strings.TrimSpace(current)) {
	case "REPEAT_ALL", "SHUFFLE":
		return "SHUFFLE"
	case "REPEAT_ONE", "SHUFFLE_REPEAT_ONE":
		return "SHUFFLE_REPEAT_ONE"
	default:
		return "SHUFFLE_NOREPEAT"
	}
}

// SetVolume sets volume (0-100) on the specific speaker.
func (m *Manager) SetVolume(ctx context.Context, speakerID string, volume int) error {
	if strings.TrimSpace(speakerID) == "" {
		return fmt.Errorf("%w: speaker_id is required", ErrInvalidArgument)
	}
	if volume < 0 || volume > 100 {
		return fmt.Errorf("%w: volume must be between 0 and 100", ErrInvalidArgument)
	}

	speakers, _, _, err := m.fetchTopology(ctx, false)
	if err != nil {
		return err
	}
	sp, ok := findSpeaker(speakers, speakerID)
	if !ok {
		return ErrSpeakerNotFound
	}
	return setVolume(ctx, m.client, sp.Addr(), volume)
}

// JoinGroup joins speakerID to the group led by targetID (or targetID's coordinator).
func (m *Manager) JoinGroup(ctx context.Context, speakerID, targetID string) (State, error) {
	if strings.TrimSpace(speakerID) == "" || strings.TrimSpace(targetID) == "" {
		return State{}, fmt.Errorf("%w: speaker_id and coordinator_id are required", ErrInvalidArgument)
	}

	speakers, _, _, err := m.fetchTopology(ctx, false)
	if err != nil {
		return State{}, err
	}
	sp, ok := findSpeaker(speakers, speakerID)
	if !ok {
		return State{}, ErrSpeakerNotFound
	}
	coord, err := resolveCoordinator(speakers, targetID)
	if err != nil {
		return State{}, err
	}

	if sp.ID != coord.ID && sp.CoordinatorID != coord.ID {
		if err := setAVTransportURI(ctx, m.client, sp.Addr(), "x-rincon:"+coord.ID, ""); err != nil {
			return State{}, err
		}
		m.waitSettle(ctx)
	}
	return m.GetState(ctx, false)
}

// Ungroup removes speakerID from its current group into a standalone group.
func (m *Manager) Ungroup(ctx context.Context, speakerID string) (State, error) {
	if strings.TrimSpace(speakerID) == "" {
		return State{}, fmt.Errorf("%w: speaker_id is required", ErrInvalidArgument)
	}

	speakers, _, _, err := m.fetchTopology(ctx, false)
	if err != nil {
		return State{}, err
	}
	sp, ok := findSpeaker(speakers, speakerID)
	if !ok {
		return State{}, ErrSpeakerNotFound
	}

	if err := becomeCoordinatorOfStandaloneGroup(ctx, m.client, sp.Addr()); err != nil {
		return State{}, err
	}
	m.waitSettle(ctx)
	return m.GetState(ctx, false)
}

// SetGroup makes coordinatorID lead a group containing exactly coordinatorID plus memberIDs.
func (m *Manager) SetGroup(ctx context.Context, coordinatorID string, memberIDs []string) (State, error) {
	if strings.TrimSpace(coordinatorID) == "" {
		return State{}, fmt.Errorf("%w: coordinator_id is required", ErrInvalidArgument)
	}

	speakers, _, _, err := m.fetchTopology(ctx, false)
	if err != nil {
		return State{}, err
	}
	coord, ok := findSpeaker(speakers, coordinatorID)
	if !ok {
		return State{}, ErrSpeakerNotFound
	}

	desired := map[string]struct{}{coord.ID: {}}
	for _, id := range memberIDs {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, exists := findSpeaker(speakers, id); !exists {
			return State{}, ErrSpeakerNotFound
		}
		desired[id] = struct{}{}
	}

	changed := false
	if !coord.IsCoordinator {
		if err := becomeCoordinatorOfStandaloneGroup(ctx, m.client, coord.Addr()); err != nil {
			return State{}, err
		}
		changed = true
	}

	// Remove current members of coordinator's group that are no longer desired.
	for _, sp := range speakers {
		if sp.CoordinatorID == coord.ID && sp.ID != coord.ID {
			if _, keep := desired[sp.ID]; !keep {
				if err := becomeCoordinatorOfStandaloneGroup(ctx, m.client, sp.Addr()); err != nil {
					return State{}, err
				}
				changed = true
			}
		}
	}

	// Join desired members that are not yet attached to coordinator.
	for id := range desired {
		if id == coord.ID {
			continue
		}
		sp, _ := findSpeaker(speakers, id)
		if sp.CoordinatorID != coord.ID {
			if err := setAVTransportURI(ctx, m.client, sp.Addr(), "x-rincon:"+coord.ID, ""); err != nil {
				return State{}, err
			}
			changed = true
		}
	}

	if changed {
		m.waitSettle(ctx)
	}
	return m.GetState(ctx, false)
}

func (m *Manager) waitSettle(ctx context.Context) {
	if m.cfg.SettleDelay <= 0 {
		return
	}
	select {
	case <-ctx.Done():
	case <-time.After(m.cfg.SettleDelay):
	}
}

func (m *Manager) lookupStation(ctx context.Context, stationID string) (Station, error) {
	m.mu.RLock()
	for _, st := range m.stationsCache {
		if st.ID == stationID {
			m.mu.RUnlock()
			return st, nil
		}
	}
	m.mu.RUnlock()

	stations, err := m.ListStations(ctx, true)
	if err != nil {
		return Station{}, err
	}
	for _, st := range stations {
		if st.ID == stationID {
			return st, nil
		}
	}
	return Station{}, ErrStationNotFound
}

func (m *Manager) findReachableAddr(ctx context.Context, forceDiscover bool) (string, error) {
	_, _, addr, err := m.fetchTopology(ctx, forceDiscover)
	return addr, err
}

func (m *Manager) fetchTopology(ctx context.Context, forceDiscover bool) ([]Speaker, []Group, string, error) {
	var candidates []string
	if !forceDiscover {
		candidates = m.candidateAddrs()
	}

	if len(candidates) > 0 {
		if speakers, groups, addr, ok := m.tryTopologyCandidates(ctx, candidates); ok {
			m.updateKnownAddrs(speakers)
			return speakers, groups, addr, nil
		}
	}

	discovered, err := m.cfg.DiscoverFunc(ctx)
	if err != nil {
		m.logger.Warn("sonos ssdp discovery error", "error", err)
	}
	candidates = mergeUniqueAddrs(discovered, m.cfg.SeedIPs)
	if len(candidates) == 0 {
		return nil, nil, "", ErrNoSpeakersFound
	}

	if speakers, groups, addr, ok := m.tryTopologyCandidates(ctx, candidates); ok {
		m.updateKnownAddrs(speakers)
		return speakers, groups, addr, nil
	}

	return nil, nil, "", ErrNoSpeakersFound
}

func (m *Manager) candidateAddrs() []string {
	m.mu.RLock()
	known := slices.Clone(m.knownAddrs)
	m.mu.RUnlock()
	return mergeUniqueAddrs(known, m.cfg.SeedIPs)
}

func mergeUniqueAddrs(groups ...[]string) []string {
	seen := make(map[string]struct{})
	var out []string
	for _, g := range groups {
		for _, raw := range g {
			ep, ok := normalizeEndpoint(raw)
			if !ok {
				continue
			}
			if _, exists := seen[ep]; !exists {
				seen[ep] = struct{}{}
				out = append(out, ep)
			}
		}
	}
	return out
}

func (m *Manager) tryTopologyCandidates(ctx context.Context, candidates []string) ([]Speaker, []Group, string, bool) {
	for _, addr := range candidates {
		rawXML, err := getZoneGroupState(ctx, m.client, addr)
		if err != nil {
			continue
		}
		speakers, groups, err := parseZoneGroupState(rawXML)
		if err != nil || len(speakers) == 0 {
			continue
		}
		return speakers, groups, addr, true
	}
	return nil, nil, "", false
}

func (m *Manager) updateKnownAddrs(speakers []Speaker) {
	addrs := make([]string, 0, len(speakers))
	for _, sp := range speakers {
		addr := sp.Addr()
		if !slices.Contains(addrs, addr) {
			addrs = append(addrs, addr)
		}
	}
	m.mu.Lock()
	m.knownAddrs = addrs
	m.mu.Unlock()
}

func (m *Manager) enrichState(ctx context.Context, speakers []Speaker, groups []Group) {
	enrichCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()

	type coordInfo struct {
		state        string
		nowPlaying   string
		currentURI   string
		playMode     string
		currentTrack *CurrentTrack
	}

	coordMap := make(map[string]*coordInfo, len(groups))
	for i := range groups {
		coordID := groups[i].CoordinatorID
		if _, exists := coordMap[coordID]; !exists {
			coordMap[coordID] = &coordInfo{}
		}
	}

	var (
		wg sync.WaitGroup
		mu sync.Mutex
	)

	// Query each unique coordinator's playback and now-playing metadata concurrently.
	for coordID := range coordMap {
		coord, ok := findSpeaker(speakers, coordID)
		if !ok {
			continue
		}
		wg.Add(1)
		go func(c Speaker) {
			defer wg.Done()
			addr := c.Addr()
			state, _ := getTransportInfo(enrichCtx, m.client, addr)
			currentURI, mediaMeta, _ := getMediaInfo(enrichCtx, m.client, addr)
			pos, _ := getPositionInfo(enrichCtx, m.client, addr)
			nowPlaying := parseNowPlaying(mediaMeta, pos.TrackMetaData)
			curTrack := parseCurrentTrack(pos, currentURI, "http://"+addr)
			playMode, _ := getTransportSettings(enrichCtx, m.client, addr)

			mu.Lock()
			coordMap[c.ID].state = state
			coordMap[c.ID].nowPlaying = nowPlaying
			coordMap[c.ID].currentURI = currentURI
			coordMap[c.ID].playMode = playMode
			coordMap[c.ID].currentTrack = curTrack
			mu.Unlock()
		}(coord)
	}

	// Query each speaker's volume concurrently.
	volumes := make(map[string]int, len(speakers))
	for _, sp := range speakers {
		wg.Add(1)
		go func(s Speaker) {
			defer wg.Done()
			vol, err := getVolume(enrichCtx, m.client, s.Addr())
			if err != nil {
				return
			}
			mu.Lock()
			volumes[s.ID] = vol
			mu.Unlock()
		}(sp)
	}

	wg.Wait()

	for i := range speakers {
		if info, ok := coordMap[speakers[i].CoordinatorID]; ok {
			speakers[i].PlaybackState = info.state
			speakers[i].NowPlaying = info.nowPlaying
			speakers[i].PlayMode = info.playMode
		}
		if vol, ok := volumes[speakers[i].ID]; ok {
			speakers[i].Volume = vol
		}
	}

	for i := range groups {
		if info, ok := coordMap[groups[i].CoordinatorID]; ok {
			groups[i].PlaybackState = info.state
			groups[i].NowPlaying = info.nowPlaying
			groups[i].CurrentURI = info.currentURI
			groups[i].PlayMode = info.playMode
			groups[i].CurrentTrack = info.currentTrack
		}
		for j := range groups[i].Members {
			id := groups[i].Members[j].ID
			if info, ok := coordMap[groups[i].CoordinatorID]; ok {
				groups[i].Members[j].PlaybackState = info.state
				groups[i].Members[j].NowPlaying = info.nowPlaying
				groups[i].Members[j].PlayMode = info.playMode
			}
			if vol, ok := volumes[id]; ok {
				groups[i].Members[j].Volume = vol
			}
		}
	}
}

func (m *Manager) browseAllStations(ctx context.Context, addr, objectID, source, speakerBaseURL string) ([]Station, error) {
	const pageSize = 100
	const maxItems = 500

	var all []Station
	start := 0
	for start < maxItems {
		resultXML, returned, total, err := browseContentDirectory(ctx, m.client, addr, objectID, start, pageSize)
		if err != nil {
			if start == 0 {
				return nil, err
			}
			break
		}
		page, err := parseDIDLStations(resultXML, source, speakerBaseURL)
		if err != nil {
			if start == 0 {
				return nil, err
			}
			break
		}
		all = append(all, page...)
		if returned <= 0 || start+returned >= total {
			break
		}
		start += returned
	}
	return all, nil
}

func findSpeaker(speakers []Speaker, id string) (Speaker, bool) {
	for _, sp := range speakers {
		if sp.ID == id {
			return sp, true
		}
	}
	return Speaker{}, false
}

func resolveCoordinator(speakers []Speaker, speakerID string) (Speaker, error) {
	sp, ok := findSpeaker(speakers, speakerID)
	if !ok {
		return Speaker{}, ErrSpeakerNotFound
	}
	if sp.IsCoordinator || sp.CoordinatorID == "" || sp.CoordinatorID == sp.ID {
		return sp, nil
	}
	coord, ok := findSpeaker(speakers, sp.CoordinatorID)
	if !ok {
		return sp, nil
	}
	return coord, nil
}
