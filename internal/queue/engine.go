package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	defaultDebounceDelay = 180 * time.Millisecond
	defaultPollInterval  = 2 * time.Second
	defaultLookback      = 1
	defaultLookahead     = 4
	defaultMaxHistory    = 50
	observeGracePeriod   = 800 * time.Millisecond
)

// Config configures the Go-owned reactive queue engine.
type Config struct {
	Adapter       PlatformAdapter
	DebounceDelay time.Duration
	PollInterval  time.Duration
	Lookback      int
	Lookahead     int
	MaxHistory    int
	StateFile     string
	Logger        *slog.Logger
}

type targetState struct {
	syncMu sync.Mutex

	managed    bool
	current    *Track
	upNext     []Track
	origUpNext []Track
	history    []Track
	shuffle    bool
	repeat     RepeatMode
	version    uint64

	syncedPos            int
	suppressObserveUntil time.Time
	lastObsPlaying       bool
	lastObsPosMs         int64
	lastObsDurMs         int64
	manualStop           bool

	debounceTimer     *time.Timer
	pendingPausedSync bool
}

type persistedState struct {
	Version int                       `json:"version"`
	Targets map[string]persistedEntry `json:"targets"`
}

type persistedEntry struct {
	Managed    bool       `json:"managed"`
	Current    *Track     `json:"current,omitempty"`
	UpNext     []Track    `json:"up_next,omitempty"`
	OrigUpNext []Track    `json:"orig_up_next,omitempty"`
	History    []Track    `json:"history,omitempty"`
	Shuffle    bool       `json:"shuffle,omitempty"`
	Repeat     RepeatMode `json:"repeat,omitempty"`
}

// Engine owns canonical per-target playback queues and reconciles a sliding
// window onto the underlying PlatformAdapter using debounced reactive sync.
type Engine struct {
	cfg     Config
	adapter PlatformAdapter
	logger  *slog.Logger

	persistMu sync.Mutex
	mu        sync.Mutex
	targets   map[string]*targetState
	nextID    uint64
	closed    bool

	baseCtx    context.Context
	baseCancel context.CancelFunc
	pollOnce   sync.Once
	wg         sync.WaitGroup
}

// NewEngine creates a queue Engine and restores any persisted managed queues from Config.StateFile.
func NewEngine(cfg Config) *Engine {
	if cfg.DebounceDelay == 0 {
		cfg.DebounceDelay = defaultDebounceDelay
	}
	if cfg.PollInterval == 0 {
		cfg.PollInterval = defaultPollInterval
	}
	if cfg.Lookback <= 0 {
		cfg.Lookback = defaultLookback
	}
	if cfg.Lookahead <= 0 {
		cfg.Lookahead = defaultLookahead
	}
	if cfg.MaxHistory <= 0 {
		cfg.MaxHistory = defaultMaxHistory
	}
	if cfg.Logger == nil {
		cfg.Logger = slog.Default()
	}
	cfg.StateFile = strings.TrimSpace(cfg.StateFile)

	baseCtx, baseCancel := context.WithCancel(context.Background())
	e := &Engine{
		cfg:        cfg,
		adapter:    cfg.Adapter,
		logger:     cfg.Logger,
		targets:    make(map[string]*targetState),
		baseCtx:    baseCtx,
		baseCancel: baseCancel,
	}
	e.loadPersisted()
	return e
}

// Start launches the background observation poller for managed targets.
func (e *Engine) Start(ctx context.Context) {
	if e.cfg.PollInterval < 0 || e.adapter == nil {
		return
	}
	e.pollOnce.Do(func() {
		e.mu.Lock()
		if e.closed {
			e.mu.Unlock()
			return
		}
		e.wg.Add(1)
		e.mu.Unlock()

		go func() {
			defer e.wg.Done()
			ticker := time.NewTicker(e.cfg.PollInterval)
			defer ticker.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-e.baseCtx.Done():
					return
				case <-ticker.C:
					e.pollManagedTargets(ctx)
				}
			}
		}()
	})
}

// Close cancels pending sync timers, stops the background poller, and waits for exit.
func (e *Engine) Close() {
	e.mu.Lock()
	if e.closed {
		e.mu.Unlock()
		e.wg.Wait()
		return
	}
	e.closed = true
	e.baseCancel()
	for _, st := range e.targets {
		if st.debounceTimer != nil {
			st.debounceTimer.Stop()
			st.debounceTimer = nil
		}
	}
	e.mu.Unlock()
	e.wg.Wait()
}

func (e *Engine) pollManagedTargets(parentCtx context.Context) {
	e.mu.Lock()
	var ids []string
	for id, st := range e.targets {
		if st.managed {
			ids = append(ids, id)
		}
	}
	e.mu.Unlock()

	for _, id := range ids {
		if parentCtx.Err() != nil || e.baseCtx.Err() != nil {
			return
		}
		obsCtx, cancel := context.WithTimeout(parentCtx, 2*time.Second)
		obs, err := e.adapter.Observe(obsCtx, id)
		cancel()
		if err != nil {
			continue
		}
		e.IngestObservation(id, obs)
	}
}

func (e *Engine) ensureTargetLocked(targetID string) *targetState {
	st, ok := e.targets[targetID]
	if !ok {
		st = &targetState{repeat: RepeatOff}
		e.targets[targetID] = st
	}
	return st
}

func (e *Engine) getTarget(targetID string) *targetState {
	e.mu.Lock()
	defer e.mu.Unlock()
	return e.ensureTargetLocked(targetID)
}

func (e *Engine) assignIDsLocked(tracks []Track) []Track {
	out := make([]Track, 0, len(tracks))
	for _, tr := range tracks {
		cp := tr
		e.nextID++
		cp.ID = fmt.Sprintf("q-%d", e.nextID)
		out = append(out, cp)
	}
	return out
}

func (e *Engine) cloneTrackWithNewIDLocked(tr Track) Track {
	e.nextID++
	tr.ID = fmt.Sprintf("q-%d", e.nextID)
	return tr
}

// IsManaged reports whether targetID currently has a Go-owned queue.
func (e *Engine) IsManaged(targetID string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	st, ok := e.targets[targetID]
	return ok && st.managed
}

// Version returns the current monotonic queue version for targetID.
func (e *Engine) Version(targetID string) uint64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	st, ok := e.targets[targetID]
	if !ok {
		return 0
	}
	return st.version
}

// Snapshot returns a copy of targetID's canonical queue state.
func (e *Engine) Snapshot(targetID string) (Snapshot, bool) {
	e.mu.Lock()
	defer e.mu.Unlock()
	st, ok := e.targets[targetID]
	if !ok {
		return Snapshot{}, false
	}
	return e.snapshotLocked(targetID, st), true
}

func (e *Engine) snapshotLocked(targetID string, st *targetState) Snapshot {
	var curCopy *Track
	if st.current != nil {
		cp := *st.current
		curCopy = &cp
	}
	repeat := st.repeat
	if repeat == "" {
		repeat = RepeatOff
	}
	return Snapshot{
		TargetID: targetID,
		Managed:  st.managed,
		Current:  curCopy,
		UpNext:   slices.Clone(st.upNext),
		History:  slices.Clone(st.history),
		Shuffle:  st.shuffle,
		Repeat:   repeat,
		Version:  st.version,
	}
}

// Yield marks targetID as unmanaged (e.g. when external playback or a station takes over).
func (e *Engine) Yield(targetID string) {
	targetID = strings.TrimSpace(targetID)
	if targetID == "" {
		return
	}
	e.mu.Lock()
	st, ok := e.targets[targetID]
	if !ok || !st.managed {
		e.mu.Unlock()
		return
	}
	e.yieldLocked(st)
	e.mu.Unlock()
	e.persist()
}

func (e *Engine) yieldLocked(st *targetState) {
	st.managed = false
	st.syncedPos = 0
	st.manualStop = false
	st.lastObsPlaying = false
	st.pendingPausedSync = false
	if st.debounceTimer != nil {
		st.debounceTimer.Stop()
		st.debounceTimer = nil
	}
	st.version++
}

// MarkStopped notes an explicit Stop command so natural track-completion detection does not pop current.
func (e *Engine) MarkStopped(targetID string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	if st, ok := e.targets[targetID]; ok {
		st.manualStop = true
		st.lastObsPlaying = false
	}
}

// PlayTracks replaces targetID's queue with tracks, optionally shuffles them, and starts playback immediately.
func (e *Engine) PlayTracks(ctx context.Context, targetID string, tracks []Track, shuffle bool) error {
	targetID = strings.TrimSpace(targetID)
	if targetID == "" || len(tracks) == 0 {
		return fmt.Errorf("%w: target_id and at least one track are required", ErrInvalidArgument)
	}
	if e.adapter == nil {
		return errors.New("queue platform adapter is nil")
	}

	st := e.getTarget(targetID)
	st.syncMu.Lock()
	defer st.syncMu.Unlock()

	e.mu.Lock()
	assigned := e.assignIDsLocked(tracks)
	var origOrder []Track
	if shuffle {
		origOrder = slices.Clone(assigned)
		rand.Shuffle(len(assigned), func(i, j int) {
			assigned[i], assigned[j] = assigned[j], assigned[i]
		})
	}

	cur := assigned[0]
	upNext := slices.Clone(assigned[1:])
	if shuffle {
		origOrder = removeTrackByID(origOrder, cur.ID)
	}

	if st.debounceTimer != nil {
		st.debounceTimer.Stop()
		st.debounceTimer = nil
	}
	st.managed = true
	st.current = &cur
	st.upNext = upNext
	st.origUpNext = origOrder
	st.history = nil
	st.shuffle = shuffle
	if st.repeat == "" {
		st.repeat = RepeatOff
	}
	st.manualStop = false
	st.lastObsPlaying = false
	st.pendingPausedSync = false
	st.version++
	window := e.buildWindowLocked(nil, &cur, upNext)
	repeatOne := st.repeat == RepeatOne
	e.mu.Unlock()

	if err := e.adapter.LoadAndPlay(ctx, targetID, window, 1, repeatOne); err != nil {
		return err
	}

	e.mu.Lock()
	st.syncedPos = 1
	e.setObserveGraceLocked(st)
	e.mu.Unlock()
	e.persist()
	return nil
}

// AdoptAndEnqueue seeds an unmanaged target with existing platform tracks plus newly added tracks.
func (e *Engine) AdoptAndEnqueue(ctx context.Context, targetID string, current *Track, existingUpNext []Track, added []Track, front bool) error {
	targetID = strings.TrimSpace(targetID)
	if targetID == "" || len(added) == 0 {
		return fmt.Errorf("%w: target_id and at least one track are required", ErrInvalidArgument)
	}
	if e.adapter == nil {
		return errors.New("queue platform adapter is nil")
	}

	st := e.getTarget(targetID)
	var loadPausedWindow []Track
	var repeatOne bool

	e.mu.Lock()
	if st.debounceTimer != nil {
		st.debounceTimer.Stop()
		st.debounceTimer = nil
	}
	st.managed = true
	st.shuffle = false
	if st.repeat == "" {
		st.repeat = RepeatOff
	}
	st.history = nil
	st.manualStop = false
	st.lastObsPlaying = false

	var curCopy *Track
	if current != nil {
		c := e.assignIDsLocked([]Track{*current})[0]
		curCopy = &c
	}
	existingAssigned := e.assignIDsLocked(existingUpNext)
	addedAssigned := e.assignIDsLocked(added)

	var combined []Track
	if front {
		combined = make([]Track, 0, len(addedAssigned)+len(existingAssigned))
		combined = append(combined, addedAssigned...)
		combined = append(combined, existingAssigned...)
	} else {
		combined = make([]Track, 0, len(existingAssigned)+len(addedAssigned))
		combined = append(combined, existingAssigned...)
		combined = append(combined, addedAssigned...)
	}

	st.current = curCopy
	st.upNext = combined
	st.origUpNext = nil
	st.syncedPos = 0
	st.version++

	if curCopy == nil {
		limit := min(1+e.cfg.Lookahead, len(st.upNext))
		loadPausedWindow = slices.Clone(st.upNext[:limit])
		repeatOne = st.repeat == RepeatOne
		e.mu.Unlock()

		st.syncMu.Lock()
		err := e.adapter.LoadPaused(ctx, targetID, loadPausedWindow, 1, repeatOne)
		st.syncMu.Unlock()
		if err != nil {
			return err
		}
		e.persist()
		return nil
	}

	syncNow := e.scheduleSyncLocked(targetID, st, false)
	e.mu.Unlock()

	e.persist()
	if syncNow {
		return e.reconcileTarget(ctx, targetID, false)
	}
	return nil
}

// Enqueue adds tracks to the front (Play Next) or back (Add to Queue) of a managed target's UpNext list
// in exact input order without ever shuffling them.
func (e *Engine) Enqueue(ctx context.Context, targetID string, tracks []Track, front bool) error {
	targetID = strings.TrimSpace(targetID)
	if targetID == "" || len(tracks) == 0 {
		return fmt.Errorf("%w: target_id and at least one track are required", ErrInvalidArgument)
	}

	e.mu.Lock()
	st, ok := e.targets[targetID]
	if !ok || !st.managed {
		e.mu.Unlock()
		return ErrNotManaged
	}

	assigned := e.assignIDsLocked(tracks)
	if front {
		st.upNext = append(slices.Clone(assigned), st.upNext...)
		if st.shuffle {
			st.origUpNext = append(slices.Clone(assigned), st.origUpNext...)
		}
	} else {
		st.upNext = append(st.upNext, assigned...)
		if st.shuffle {
			st.origUpNext = append(st.origUpNext, assigned...)
		}
	}
	st.version++
	pausedOnly := st.current == nil
	syncNow := e.scheduleSyncLocked(targetID, st, pausedOnly)
	e.mu.Unlock()

	e.persist()
	if syncNow {
		return e.reconcileTarget(ctx, targetID, pausedOnly)
	}
	return nil
}

// Next advances to the next track in the Go-owned queue and loads the updated window on the platform.
func (e *Engine) Next(ctx context.Context, targetID string) error {
	if e.adapter == nil {
		return errors.New("queue platform adapter is nil")
	}

	st := e.getTarget(targetID)
	st.syncMu.Lock()
	defer st.syncMu.Unlock()

	e.mu.Lock()
	if !st.managed {
		e.mu.Unlock()
		return ErrNotManaged
	}
	if st.current == nil && len(st.upNext) == 0 {
		e.mu.Unlock()
		return ErrEmptyQueue
	}

	if st.debounceTimer != nil {
		st.debounceTimer.Stop()
		st.debounceTimer = nil
	}
	st.pendingPausedSync = false

	if len(st.upNext) == 0 {
		if st.repeat == RepeatOne && st.current != nil {
			cur := *st.current
			st.manualStop = false
			st.version++
			prev := lastTrackPtr(st.history)
			window := e.buildWindowLocked(prev, &cur, nil)
			startIdx := 1
			if prev != nil {
				startIdx = 2
			}
			e.mu.Unlock()

			if err := e.adapter.LoadAndPlay(ctx, targetID, window, startIdx, true); err != nil {
				return err
			}
			e.mu.Lock()
			st.syncedPos = startIdx
			e.setObserveGraceLocked(st)
			e.mu.Unlock()
			e.persist()
			return nil
		}

		// End of queue: pop current into history and clear platform queue.
		if st.current != nil {
			e.pushHistoryLocked(st, *st.current)
			st.current = nil
		}
		st.syncedPos = 0
		st.manualStop = false
		st.lastObsPlaying = false
		st.version++
		e.mu.Unlock()

		if err := e.adapter.ClearQueue(ctx, targetID); err != nil {
			return err
		}
		e.persist()
		return nil
	}

	if st.current != nil {
		e.pushHistoryLocked(st, *st.current)
		if st.repeat == RepeatAll {
			rep := e.cloneTrackWithNewIDLocked(*st.current)
			st.upNext = append(st.upNext, rep)
			if st.shuffle {
				st.origUpNext = append(st.origUpNext, rep)
			}
		}
	}

	next := st.upNext[0]
	st.upNext = slices.Clone(st.upNext[1:])
	if st.shuffle {
		st.origUpNext = removeTrackByID(st.origUpNext, next.ID)
	}
	st.current = &next
	st.manualStop = false
	st.version++

	prev := lastTrackPtr(st.history)
	window := e.buildWindowLocked(prev, &next, st.upNext)
	startIdx := 1
	if prev != nil {
		startIdx = 2
	}
	repeatOne := st.repeat == RepeatOne
	e.mu.Unlock()

	if err := e.adapter.LoadAndPlay(ctx, targetID, window, startIdx, repeatOne); err != nil {
		return err
	}

	e.mu.Lock()
	st.syncedPos = startIdx
	e.setObserveGraceLocked(st)
	e.mu.Unlock()
	e.persist()
	return nil
}

// Previous seeks to 0:00 if >3s into the current track (or when history is empty);
// otherwise it steps back to the most recently played track in history.
func (e *Engine) Previous(ctx context.Context, targetID string) error {
	if e.adapter == nil {
		return errors.New("queue platform adapter is nil")
	}

	st := e.getTarget(targetID)
	st.syncMu.Lock()
	defer st.syncMu.Unlock()

	e.mu.Lock()
	if !st.managed {
		e.mu.Unlock()
		return ErrNotManaged
	}
	hasCurrent := st.current != nil
	hasHistory := len(st.history) > 0
	e.mu.Unlock()

	obs, obsErr := e.adapter.Observe(ctx, targetID)

	e.mu.Lock()
	if !st.managed {
		e.mu.Unlock()
		return ErrNotManaged
	}
	if hasCurrent && ((obsErr == nil && obs.PositionMs > 3000) || !hasHistory) {
		e.mu.Unlock()
		return e.adapter.SeekTime(ctx, targetID, 0)
	}
	if len(st.history) == 0 {
		e.mu.Unlock()
		return ErrEmptyQueue
	}

	if st.debounceTimer != nil {
		st.debounceTimer.Stop()
		st.debounceTimer = nil
	}
	st.pendingPausedSync = false

	prev := st.history[len(st.history)-1]
	st.history = slices.Clone(st.history[:len(st.history)-1])
	if st.current != nil {
		st.upNext = append([]Track{*st.current}, st.upNext...)
		if st.shuffle {
			st.origUpNext = append([]Track{*st.current}, st.origUpNext...)
		}
	}
	st.current = &prev
	st.manualStop = false
	st.version++

	newPrev := lastTrackPtr(st.history)
	window := e.buildWindowLocked(newPrev, &prev, st.upNext)
	startIdx := 1
	if newPrev != nil {
		startIdx = 2
	}
	repeatOne := st.repeat == RepeatOne
	e.mu.Unlock()

	if err := e.adapter.LoadAndPlay(ctx, targetID, window, startIdx, repeatOne); err != nil {
		return err
	}

	e.mu.Lock()
	st.syncedPos = startIdx
	e.setObserveGraceLocked(st)
	e.mu.Unlock()
	e.persist()
	return nil
}

// PlayCurrentOrFirst starts playback of the first UpNext track when current is nil (e.g. after queueing while idle).
func (e *Engine) PlayCurrentOrFirst(ctx context.Context, targetID string) (bool, error) {
	if e.adapter == nil {
		return false, errors.New("queue platform adapter is nil")
	}

	st := e.getTarget(targetID)
	st.syncMu.Lock()
	defer st.syncMu.Unlock()

	e.mu.Lock()
	if !st.managed {
		e.mu.Unlock()
		return false, nil
	}
	st.manualStop = false
	if st.current != nil {
		e.mu.Unlock()
		return false, nil
	}
	if len(st.upNext) == 0 {
		e.mu.Unlock()
		return false, nil
	}

	if st.debounceTimer != nil {
		st.debounceTimer.Stop()
		st.debounceTimer = nil
	}
	st.pendingPausedSync = false

	first := st.upNext[0]
	st.upNext = slices.Clone(st.upNext[1:])
	if st.shuffle {
		st.origUpNext = removeTrackByID(st.origUpNext, first.ID)
	}
	st.current = &first
	st.version++
	prev := lastTrackPtr(st.history)
	window := e.buildWindowLocked(prev, &first, st.upNext)
	startIdx := 1
	if prev != nil {
		startIdx = 2
	}
	repeatOne := st.repeat == RepeatOne
	e.mu.Unlock()

	if err := e.adapter.LoadAndPlay(ctx, targetID, window, startIdx, repeatOne); err != nil {
		return true, err
	}

	e.mu.Lock()
	st.syncedPos = startIdx
	e.setObserveGraceLocked(st)
	e.mu.Unlock()
	e.persist()
	return true, nil
}

// JumpTo jumps to and plays the 1-based position in the canonical visible queue ([Current?, UpNext...]).
func (e *Engine) JumpTo(ctx context.Context, targetID string, position int) error {
	if position < 1 {
		return fmt.Errorf("%w: position must be >= 1", ErrInvalidArgument)
	}
	if e.adapter == nil {
		return errors.New("queue platform adapter is nil")
	}

	st := e.getTarget(targetID)
	st.syncMu.Lock()
	defer st.syncMu.Unlock()

	e.mu.Lock()
	if !st.managed {
		e.mu.Unlock()
		return ErrNotManaged
	}
	if st.debounceTimer != nil {
		st.debounceTimer.Stop()
		st.debounceTimer = nil
	}
	st.pendingPausedSync = false

	if st.current != nil && position == 1 {
		cur := *st.current
		prev := lastTrackPtr(st.history)
		window := e.buildWindowLocked(prev, &cur, st.upNext)
		startIdx := 1
		if prev != nil {
			startIdx = 2
		}
		repeatOne := st.repeat == RepeatOne
		st.manualStop = false
		e.mu.Unlock()

		if err := e.adapter.LoadAndPlay(ctx, targetID, window, startIdx, repeatOne); err != nil {
			return err
		}
		e.mu.Lock()
		st.syncedPos = startIdx
		e.setObserveGraceLocked(st)
		e.mu.Unlock()
		return nil
	}

	var idx int
	if st.current != nil {
		idx = position - 2
	} else {
		idx = position - 1
	}
	if idx < 0 || idx >= len(st.upNext) {
		e.mu.Unlock()
		return fmt.Errorf("%w: queue position %d out of range", ErrInvalidArgument, position)
	}

	if st.current != nil {
		e.pushHistoryLocked(st, *st.current)
		if st.repeat == RepeatAll {
			rep := e.cloneTrackWithNewIDLocked(*st.current)
			st.upNext = append(st.upNext, rep)
			if st.shuffle {
				st.origUpNext = append(st.origUpNext, rep)
			}
		}
	}
	for i := 0; i < idx; i++ {
		skipped := st.upNext[i]
		e.pushHistoryLocked(st, skipped)
		if st.repeat == RepeatAll {
			rep := e.cloneTrackWithNewIDLocked(skipped)
			st.upNext = append(st.upNext, rep)
			if st.shuffle {
				st.origUpNext = append(st.origUpNext, rep)
			}
		} else if st.shuffle {
			st.origUpNext = removeTrackByID(st.origUpNext, skipped.ID)
		}
	}

	targetTrack := st.upNext[idx]
	st.upNext = slices.Clone(st.upNext[idx+1:])
	if st.shuffle {
		st.origUpNext = removeTrackByID(st.origUpNext, targetTrack.ID)
	}
	st.current = &targetTrack
	st.manualStop = false
	st.version++

	prev := lastTrackPtr(st.history)
	window := e.buildWindowLocked(prev, &targetTrack, st.upNext)
	startIdx := 1
	if prev != nil {
		startIdx = 2
	}
	repeatOne := st.repeat == RepeatOne
	e.mu.Unlock()

	if err := e.adapter.LoadAndPlay(ctx, targetID, window, startIdx, repeatOne); err != nil {
		return err
	}

	e.mu.Lock()
	st.syncedPos = startIdx
	e.setObserveGraceLocked(st)
	e.mu.Unlock()
	e.persist()
	return nil
}

// RemoveAt removes the 1-based position from the canonical visible queue ([Current?, UpNext...]).
func (e *Engine) RemoveAt(ctx context.Context, targetID string, position int) error {
	if position < 1 {
		return fmt.Errorf("%w: position must be >= 1", ErrInvalidArgument)
	}

	e.mu.Lock()
	st, ok := e.targets[targetID]
	if !ok || !st.managed {
		e.mu.Unlock()
		return ErrNotManaged
	}
	if st.current != nil && position == 1 {
		e.mu.Unlock()
		return e.Next(ctx, targetID)
	}

	idx := position - 1
	if st.current != nil {
		idx = position - 2
	}
	if idx < 0 || idx >= len(st.upNext) {
		e.mu.Unlock()
		return fmt.Errorf("%w: queue position %d out of range", ErrInvalidArgument, position)
	}

	removed := st.upNext[idx]
	st.upNext = append(slices.Clone(st.upNext[:idx]), st.upNext[idx+1:]...)
	if st.shuffle {
		st.origUpNext = removeTrackByID(st.origUpNext, removed.ID)
	}
	st.version++
	pausedOnly := st.current == nil
	syncNow := e.scheduleSyncLocked(targetID, st, pausedOnly)
	e.mu.Unlock()

	e.persist()
	if syncNow {
		return e.reconcileTarget(ctx, targetID, pausedOnly)
	}
	return nil
}

// Move reorders a track in UpNext from 1-based fromPos to toPos in the visible queue.
func (e *Engine) Move(ctx context.Context, targetID string, fromPos, toPos int) error {
	if fromPos < 1 || toPos < 1 {
		return fmt.Errorf("%w: from_position and to_position must be >= 1", ErrInvalidArgument)
	}

	e.mu.Lock()
	st, ok := e.targets[targetID]
	if !ok || !st.managed {
		e.mu.Unlock()
		return ErrNotManaged
	}
	if st.current != nil && (fromPos == 1 || toPos == 1) {
		e.mu.Unlock()
		return fmt.Errorf("%w: cannot reorder the currently playing track", ErrInvalidArgument)
	}

	offset := 1
	if st.current != nil {
		offset = 2
	}
	fromIdx := fromPos - offset
	toIdx := toPos - offset
	if fromIdx < 0 || fromIdx >= len(st.upNext) || toIdx < 0 || toIdx >= len(st.upNext) {
		e.mu.Unlock()
		return fmt.Errorf("%w: queue position out of range", ErrInvalidArgument)
	}
	if fromIdx == toIdx {
		e.mu.Unlock()
		return nil
	}

	moved := st.upNext[fromIdx]
	without := append(slices.Clone(st.upNext[:fromIdx]), st.upNext[fromIdx+1:]...)
	next := make([]Track, 0, len(st.upNext))
	next = append(next, without[:toIdx]...)
	next = append(next, moved)
	next = append(next, without[toIdx:]...)
	st.upNext = next
	if !st.shuffle {
		st.origUpNext = nil
	}
	st.version++
	pausedOnly := st.current == nil
	syncNow := e.scheduleSyncLocked(targetID, st, pausedOnly)
	e.mu.Unlock()

	e.persist()
	if syncNow {
		return e.reconcileTarget(ctx, targetID, pausedOnly)
	}
	return nil
}

// SetPlayMode updates shuffle and repeat for a managed target without interrupting the current track.
func (e *Engine) SetPlayMode(ctx context.Context, targetID string, shuffle bool, repeat RepeatMode) error {
	if repeat == "" {
		repeat = RepeatOff
	}

	e.mu.Lock()
	st, ok := e.targets[targetID]
	if !ok || !st.managed {
		e.mu.Unlock()
		return ErrNotManaged
	}

	if st.shuffle != shuffle {
		if shuffle {
			st.origUpNext = slices.Clone(st.upNext)
			rand.Shuffle(len(st.upNext), func(i, j int) {
				st.upNext[i], st.upNext[j] = st.upNext[j], st.upNext[i]
			})
		} else {
			if len(st.origUpNext) > 0 {
				remaining := make(map[string]Track, len(st.upNext))
				for _, tr := range st.upNext {
					remaining[tr.ID] = tr
				}
				restored := make([]Track, 0, len(st.upNext))
				used := make(map[string]struct{}, len(st.upNext))
				for _, orig := range st.origUpNext {
					if tr, exists := remaining[orig.ID]; exists {
						restored = append(restored, tr)
						used[orig.ID] = struct{}{}
					}
				}
				for _, tr := range st.upNext {
					if _, done := used[tr.ID]; !done {
						restored = append(restored, tr)
					}
				}
				st.upNext = restored
			}
			st.origUpNext = nil
		}
		st.shuffle = shuffle
	}

	st.repeat = repeat
	st.version++
	pausedOnly := st.current == nil
	syncNow := e.scheduleSyncLocked(targetID, st, pausedOnly)
	e.mu.Unlock()

	e.persist()
	if syncNow {
		return e.reconcileTarget(ctx, targetID, pausedOnly)
	}
	return nil
}

func isPreservedPlaybackState(state string) bool {
	switch strings.ToUpper(strings.TrimSpace(state)) {
	case "PLAYING", "PAUSED_PLAYBACK", "TRANSITIONING":
		return true
	default:
		return false
	}
}

// Clear removes all upcoming and historical tracks from targetID's queue.
// When a managed queue track is actively playing, paused, or transitioning on the platform,
// that track is preserved as Current while the remaining queue is cleared; otherwise the full queue is cleared and unmanaged.
func (e *Engine) Clear(ctx context.Context, targetID string) error {
	if e.adapter == nil {
		return errors.New("queue platform adapter is nil")
	}

	st := e.getTarget(targetID)
	st.syncMu.Lock()
	defer st.syncMu.Unlock()

	e.mu.Lock()
	if st.debounceTimer != nil {
		st.debounceTimer.Stop()
		st.debounceTimer = nil
	}
	st.pendingPausedSync = false
	managed := st.managed
	hasCurrent := st.current != nil
	syncedPos := st.syncedPos
	e.mu.Unlock()

	if managed && hasCurrent {
		obs, err := e.adapter.Observe(ctx, targetID)
		if err != nil {
			return err
		}
		keepPos := obs.QueuePosition
		if keepPos < 1 && strings.EqualFold(strings.TrimSpace(obs.PlaybackState), "TRANSITIONING") && syncedPos >= 1 {
			keepPos = syncedPos
		}
		if obs.Active && isPreservedPlaybackState(obs.PlaybackState) && keepPos >= 1 {
			if err := e.adapter.ClearQueueExcept(ctx, targetID, keepPos); err != nil {
				return err
			}

			e.mu.Lock()
			if st.debounceTimer != nil {
				st.debounceTimer.Stop()
				st.debounceTimer = nil
			}
			st.pendingPausedSync = false
			if st.managed {
				if obs.TrackURI != "" && (st.current == nil || obs.TrackURI != st.current.URI) {
					matched := false
					for i := range st.upNext {
						if st.upNext[i].URI == obs.TrackURI {
							cur := st.upNext[i]
							st.current = &cur
							matched = true
							break
						}
					}
					if !matched {
						for i := len(st.history) - 1; i >= 0; i-- {
							if st.history[i].URI == obs.TrackURI {
								cur := st.history[i]
								st.current = &cur
								matched = true
								break
							}
						}
					}
					if !matched {
						e.yieldLocked(st)
					}
				}
				if st.managed {
					st.upNext = nil
					st.origUpNext = nil
					st.history = nil
					st.syncedPos = 1
					st.version++
				}
			}
			e.mu.Unlock()
			e.persist()
			return nil
		}
	}

	e.mu.Lock()
	if st.debounceTimer != nil {
		st.debounceTimer.Stop()
		st.debounceTimer = nil
	}
	st.managed = false
	st.current = nil
	st.upNext = nil
	st.origUpNext = nil
	st.history = nil
	st.shuffle = false
	st.repeat = RepeatOff
	st.syncedPos = 0
	st.manualStop = false
	st.lastObsPlaying = false
	st.pendingPausedSync = false
	st.version++
	e.mu.Unlock()

	err := e.adapter.ClearQueue(ctx, targetID)
	e.persist()
	return err
}

// IngestObservation reconciles Go queue state reactively against an observed platform playback state.
func (e *Engine) IngestObservation(targetID string, obs PlaybackObservation) {
	if e.adapter == nil || strings.TrimSpace(targetID) == "" {
		return
	}

	var (
		changed       bool
		needsSync     bool
		syncNow       bool
		pausedSync    bool
		pbUpper       = strings.ToUpper(strings.TrimSpace(obs.PlaybackState))
	)

	e.mu.Lock()
	st, ok := e.targets[targetID]
	if !ok || !st.managed {
		e.mu.Unlock()
		return
	}
	if !st.suppressObserveUntil.IsZero() && time.Now().Before(st.suppressObserveUntil) {
		e.mu.Unlock()
		return
	}
	if pbUpper == "TRANSITIONING" {
		e.mu.Unlock()
		return
	}

	if st.current == nil {
		if pbUpper == "PLAYING" {
			if obs.Active && len(st.upNext) > 0 && obs.TrackURI != "" && obs.TrackURI == st.upNext[0].URI {
				first := st.upNext[0]
				st.upNext = slices.Clone(st.upNext[1:])
				if st.shuffle {
					st.origUpNext = removeTrackByID(st.origUpNext, first.ID)
				}
				st.current = &first
				st.syncedPos = obs.QueuePosition
				st.manualStop = false
				st.lastObsPlaying = true
				st.lastObsPosMs = obs.PositionMs
				st.lastObsDurMs = obs.DurationMs
				st.version++
				changed = true
				needsSync = true
				syncNow = e.scheduleSyncLocked(targetID, st, false)
			} else if !obs.Active || obs.TrackURI != "" {
				e.yieldLocked(st)
				changed = true
			}
		}
		e.mu.Unlock()
		if changed {
			e.persist()
		}
		if needsSync && syncNow {
			_ = e.reconcileTarget(e.baseCtx, targetID, pausedSync)
		}
		return
	}

	// st.current != nil
	if !obs.Active {
		e.yieldLocked(st)
		e.mu.Unlock()
		e.persist()
		return
	}

	if pbUpper == "PLAYING" {
		st.manualStop = false
		st.lastObsPlaying = true
		st.lastObsPosMs = obs.PositionMs
		st.lastObsDurMs = obs.DurationMs
	} else if pbUpper == "STOPPED" {
		nearEnd := st.lastObsDurMs == 0 || st.lastObsPosMs >= st.lastObsDurMs-10_000
		if !st.manualStop && st.lastObsPlaying && len(st.upNext) == 0 && st.repeat == RepeatOff && nearEnd {
			e.pushHistoryLocked(st, *st.current)
			st.current = nil
			st.syncedPos = 0
			st.lastObsPlaying = false
			st.version++
			changed = true
		} else {
			st.lastObsPlaying = false
		}
		e.mu.Unlock()
		if changed {
			e.persist()
		}
		return
	} else {
		st.lastObsPlaying = false
	}

	if obs.TrackURI == "" {
		e.mu.Unlock()
		return
	}

	if obs.TrackURI == st.current.URI && (obs.QueuePosition == 0 || st.syncedPos == 0 || obs.QueuePosition == st.syncedPos) {
		if obs.QueuePosition > 0 && st.syncedPos != obs.QueuePosition {
			st.syncedPos = obs.QueuePosition
		}
		e.mu.Unlock()
		return
	}

	// Forward advance detection.
	if st.syncedPos > 0 && obs.QueuePosition > st.syncedPos {
		delta := obs.QueuePosition - st.syncedPos
		if delta <= len(st.upNext) && st.upNext[delta-1].URI == obs.TrackURI {
			e.advanceLocked(st, delta)
			st.syncedPos = obs.QueuePosition
			st.version++
			changed = true
			needsSync = true
			syncNow = e.scheduleSyncLocked(targetID, st, false)
			e.mu.Unlock()
			if changed {
				e.persist()
			}
			if needsSync && syncNow {
				_ = e.reconcileTarget(e.baseCtx, targetID, false)
			}
			return
		}
	} else if st.syncedPos == 0 {
		maxCheck := min(e.cfg.Lookahead, len(st.upNext))
		for i := 0; i < maxCheck; i++ {
			if st.upNext[i].URI == obs.TrackURI {
				e.advanceLocked(st, i+1)
				st.syncedPos = obs.QueuePosition
				st.version++
				changed = true
				needsSync = true
				syncNow = e.scheduleSyncLocked(targetID, st, false)
				e.mu.Unlock()
				if changed {
					e.persist()
				}
				if needsSync && syncNow {
					_ = e.reconcileTarget(e.baseCtx, targetID, false)
				}
				return
			}
		}
	}

	// Backward step detection (e.g. hardware Previous button).
	if st.syncedPos > 0 && obs.QueuePosition > 0 && obs.QueuePosition < st.syncedPos {
		delta := st.syncedPos - obs.QueuePosition
		if delta <= len(st.history) && st.history[len(st.history)-delta].URI == obs.TrackURI {
			e.stepBackLocked(st, delta)
			st.syncedPos = obs.QueuePosition
			st.version++
			changed = true
			needsSync = true
			syncNow = e.scheduleSyncLocked(targetID, st, false)
			e.mu.Unlock()
			if changed {
				e.persist()
			}
			if needsSync && syncNow {
				_ = e.reconcileTarget(e.baseCtx, targetID, false)
			}
			return
		}
	}

	// Unknown / unrelated track URI while playing or paused -> external takeover.
	e.yieldLocked(st)
	e.mu.Unlock()
	e.persist()
}

func (e *Engine) advanceLocked(st *targetState, steps int) {
	for i := 0; i < steps && len(st.upNext) > 0; i++ {
		if st.current != nil {
			e.pushHistoryLocked(st, *st.current)
			if st.repeat == RepeatAll {
				rep := e.cloneTrackWithNewIDLocked(*st.current)
				st.upNext = append(st.upNext, rep)
				if st.shuffle {
					st.origUpNext = append(st.origUpNext, rep)
				}
			}
		}
		next := st.upNext[0]
		st.upNext = slices.Clone(st.upNext[1:])
		if st.shuffle {
			st.origUpNext = removeTrackByID(st.origUpNext, next.ID)
		}
		st.current = &next
	}
}

func (e *Engine) stepBackLocked(st *targetState, steps int) {
	for i := 0; i < steps && len(st.history) > 0; i++ {
		prev := st.history[len(st.history)-1]
		st.history = slices.Clone(st.history[:len(st.history)-1])
		if st.current != nil {
			st.upNext = append([]Track{*st.current}, st.upNext...)
			if st.shuffle {
				st.origUpNext = append([]Track{*st.current}, st.origUpNext...)
			}
		}
		st.current = &prev
	}
}

// scheduleSyncLocked arms (or resets) the per-target debounce timer.
// Returns true if DebounceDelay < 0 and the caller must run reconcileTarget synchronously after unlocking e.mu.
func (e *Engine) scheduleSyncLocked(targetID string, st *targetState, pausedOnly bool) bool {
	if e.closed || e.adapter == nil {
		return false
	}
	st.pendingPausedSync = pausedOnly
	if st.debounceTimer != nil {
		st.debounceTimer.Stop()
		st.debounceTimer = nil
	}
	if e.cfg.DebounceDelay < 0 {
		return true
	}

	delay := e.cfg.DebounceDelay
	st.debounceTimer = time.AfterFunc(delay, func() {
		e.mu.Lock()
		if e.closed {
			e.mu.Unlock()
			return
		}
		paused := st.pendingPausedSync
		e.wg.Add(1)
		e.mu.Unlock()
		defer e.wg.Done()

		syncCtx, cancel := context.WithTimeout(e.baseCtx, 8*time.Second)
		defer cancel()
		if err := e.reconcileTarget(syncCtx, targetID, paused); err != nil {
			e.logger.Warn("debounced queue sync failed", "target_id", targetID, "error", err)
		}
	})
	return false
}

func (e *Engine) reconcileTarget(ctx context.Context, targetID string, pausedOnly bool) error {
	if e.adapter == nil {
		return nil
	}
	st := e.getTarget(targetID)
	st.syncMu.Lock()
	defer st.syncMu.Unlock()

	for pass := 0; pass < 4; pass++ {
		e.mu.Lock()
		if e.closed || !st.managed {
			e.mu.Unlock()
			return nil
		}
		syncedVersion := st.version
		hasCurrent := st.current != nil
		var curURI string
		if hasCurrent {
			curURI = st.current.URI
		}
		upNext := slices.Clone(st.upNext)
		repeat := st.repeat
		e.mu.Unlock()

		if !hasCurrent || pausedOnly {
			if len(upNext) == 0 {
				if err := e.adapter.ClearQueue(ctx, targetID); err != nil {
					return err
				}
				e.mu.Lock()
				st.syncedPos = 0
				e.mu.Unlock()
				return nil
			}
			limit := min(1+e.cfg.Lookahead, len(upNext))
			window := slices.Clone(upNext[:limit])
			if err := e.adapter.LoadPaused(ctx, targetID, window, 1, repeat == RepeatOne); err != nil {
				return err
			}
			e.mu.Lock()
			st.syncedPos = 0
			if st.version != syncedVersion && st.managed {
				pausedOnly = st.current == nil
				if e.cfg.DebounceDelay < 0 {
					e.mu.Unlock()
					continue
				}
				_ = e.scheduleSyncLocked(targetID, st, pausedOnly)
			}
			e.mu.Unlock()
			return nil
		}

		actualURIs, actualPos, active, err := e.adapter.ReadWindow(ctx, targetID)
		if err != nil {
			return err
		}
		if !active {
			e.Yield(targetID)
			return nil
		}
		if len(actualURIs) == 0 || actualPos < 1 || actualPos > len(actualURIs) {
			return nil
		}

		if actualURIs[actualPos-1] != curURI {
			e.mu.Lock()
			if !st.managed {
				e.mu.Unlock()
				return nil
			}
			if len(st.upNext) > 0 && actualURIs[actualPos-1] == st.upNext[0].URI {
				e.advanceLocked(st, 1)
				st.syncedPos = actualPos
				st.version++
				syncedVersion = st.version
				upNext = slices.Clone(st.upNext)
				repeat = st.repeat
				e.mu.Unlock()
				e.persist()
			} else if len(st.history) > 0 && actualURIs[actualPos-1] == st.history[len(st.history)-1].URI {
				e.stepBackLocked(st, 1)
				st.syncedPos = actualPos
				st.version++
				syncedVersion = st.version
				upNext = slices.Clone(st.upNext)
				repeat = st.repeat
				e.mu.Unlock()
				e.persist()
			} else {
				e.yieldLocked(st)
				e.mu.Unlock()
				e.persist()
				return nil
			}
		}

		limit := min(e.cfg.Lookahead, len(upNext))
		desiredTail := upNext[:limit]
		actualTail := actualURIs[actualPos:]

		common := 0
		for common < len(actualTail) && common < len(desiredTail) && actualTail[common] == desiredTail[common].URI {
			common++
		}

		// Remove mismatched suffix from the end backwards so indices don't shift under us.
		for pos := len(actualURIs); pos >= actualPos+common+1; pos-- {
			if err := e.adapter.RemoveTrack(ctx, targetID, pos); err != nil {
				return err
			}
		}
		for i := common; i < len(desiredTail); i++ {
			if err := e.adapter.AppendTrack(ctx, targetID, desiredTail[i]); err != nil {
				return err
			}
		}

		// Trim excess head behind the lookback window.
		for actualPos > 1+e.cfg.Lookback {
			if err := e.adapter.RemoveTrack(ctx, targetID, 1); err != nil {
				return err
			}
			actualPos--
		}

		if err := e.adapter.SetRepeatOne(ctx, targetID, repeat == RepeatOne); err != nil {
			return err
		}

		e.mu.Lock()
		if st.managed {
			st.syncedPos = actualPos
			if st.version != syncedVersion {
				pausedOnly = st.current == nil
				if e.cfg.DebounceDelay < 0 {
					e.mu.Unlock()
					continue
				}
				_ = e.scheduleSyncLocked(targetID, st, pausedOnly)
			}
		}
		e.mu.Unlock()
		return nil
	}
	return nil
}

func (e *Engine) buildWindowLocked(prev, cur *Track, upNext []Track) []Track {
	window := make([]Track, 0, 2+e.cfg.Lookahead)
	if prev != nil {
		window = append(window, *prev)
	}
	if cur != nil {
		window = append(window, *cur)
	}
	limit := min(e.cfg.Lookahead, len(upNext))
	if limit > 0 {
		window = append(window, upNext[:limit]...)
	}
	return window
}

func (e *Engine) pushHistoryLocked(st *targetState, tr Track) {
	st.history = append(st.history, tr)
	if len(st.history) > e.cfg.MaxHistory {
		trim := len(st.history) - e.cfg.MaxHistory
		st.history = slices.Clone(st.history[trim:])
	}
}

func (e *Engine) setObserveGraceLocked(st *targetState) {
	if e.cfg.DebounceDelay < 0 {
		st.suppressObserveUntil = time.Time{}
		return
	}
	st.suppressObserveUntil = time.Now().Add(observeGracePeriod)
}

func removeTrackByID(items []Track, id string) []Track {
	for i, item := range items {
		if item.ID == id {
			return append(slices.Clone(items[:i]), items[i+1:]...)
		}
	}
	return items
}

func lastTrackPtr(items []Track) *Track {
	if len(items) == 0 {
		return nil
	}
	cp := items[len(items)-1]
	return &cp
}

func (e *Engine) loadPersisted() {
	if e.cfg.StateFile == "" {
		return
	}
	raw, err := os.ReadFile(e.cfg.StateFile)
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			e.logger.Warn("failed to read queue state file", "path", e.cfg.StateFile, "error", err)
		}
		return
	}
	var ps persistedState
	if err := json.Unmarshal(raw, &ps); err != nil {
		e.logger.Warn("failed to parse queue state file", "path", e.cfg.StateFile, "error", err)
		return
	}

	var maxID uint64
	bumpID := func(id string) {
		if strings.HasPrefix(id, "q-") {
			if n, convErr := strconv.ParseUint(strings.TrimPrefix(id, "q-"), 10, 64); convErr == nil && n > maxID {
				maxID = n
			}
		}
	}

	e.mu.Lock()
	defer e.mu.Unlock()
	for targetID, entry := range ps.Targets {
		if !entry.Managed {
			continue
		}
		repeat, ok := NormalizeRepeatMode(string(entry.Repeat))
		if !ok {
			repeat = RepeatOff
		}
		st := &targetState{
			managed:    true,
			current:    entry.Current,
			upNext:     slices.Clone(entry.UpNext),
			origUpNext: slices.Clone(entry.OrigUpNext),
			history:    slices.Clone(entry.History),
			shuffle:    entry.Shuffle,
			repeat:     repeat,
			version:    1,
			syncedPos:  0,
		}
		if st.current != nil {
			cp := *st.current
			bumpID(cp.ID)
			st.current = &cp
		}
		for _, tr := range st.upNext {
			bumpID(tr.ID)
		}
		for _, tr := range st.origUpNext {
			bumpID(tr.ID)
		}
		for _, tr := range st.history {
			bumpID(tr.ID)
		}
		e.targets[targetID] = st
	}
	if maxID > e.nextID {
		e.nextID = maxID
	}
}

func (e *Engine) persist() {
	if e.cfg.StateFile == "" {
		return
	}
	e.persistMu.Lock()
	defer e.persistMu.Unlock()

	e.mu.Lock()
	ps := persistedState{
		Version: 1,
		Targets: make(map[string]persistedEntry, len(e.targets)),
	}
	for id, st := range e.targets {
		if !st.managed {
			continue
		}
		var cur *Track
		if st.current != nil {
			cp := *st.current
			cur = &cp
		}
		ps.Targets[id] = persistedEntry{
			Managed:    true,
			Current:    cur,
			UpNext:     slices.Clone(st.upNext),
			OrigUpNext: slices.Clone(st.origUpNext),
			History:    slices.Clone(st.history),
			Shuffle:    st.shuffle,
			Repeat:     st.repeat,
		}
	}
	e.mu.Unlock()

	data, err := json.MarshalIndent(ps, "", "  ")
	if err != nil {
		e.logger.Warn("failed to marshal queue state", "error", err)
		return
	}

	dir := filepath.Dir(e.cfg.StateFile)
	if dir != "" && dir != "." {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			e.logger.Warn("failed to create queue state dir (non-fatal)", "dir", dir, "error", err)
			return
		}
	}
	tmpFile := e.cfg.StateFile + ".tmp"
	if err := os.WriteFile(tmpFile, data, 0o600); err != nil {
		e.logger.Warn("failed to write queue state temp file (non-fatal)", "path", tmpFile, "error", err)
		return
	}
	if err := os.Rename(tmpFile, e.cfg.StateFile); err != nil {
		_ = os.Remove(tmpFile)
		e.logger.Warn("failed to rename queue state file (non-fatal)", "path", e.cfg.StateFile, "error", err)
	}
}
