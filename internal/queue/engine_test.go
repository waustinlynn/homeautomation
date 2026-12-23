package queue

import (
	"context"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"
)

type fakePlatformTarget struct {
	active        bool
	playbackState string
	tracks        []Track
	currentPos    int // 1-based
	positionMs    int64
	durationMs    int64
	repeatOne     bool
}

type fakePlatformAdapter struct {
	mu      sync.Mutex
	targets map[string]*fakePlatformTarget
	calls   []string
}

func newFakeAdapter() *fakePlatformAdapter {
	return &fakePlatformAdapter{
		targets: make(map[string]*fakePlatformTarget),
	}
}

func (a *fakePlatformAdapter) ensureTargetLocked(id string) *fakePlatformTarget {
	t, ok := a.targets[id]
	if !ok {
		t = &fakePlatformTarget{playbackState: "STOPPED"}
		a.targets[id] = t
	}
	return t
}

func (a *fakePlatformAdapter) Observe(_ context.Context, targetID string) (PlaybackObservation, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	t := a.ensureTargetLocked(targetID)
	var uri string
	if t.currentPos >= 1 && t.currentPos <= len(t.tracks) {
		uri = t.tracks[t.currentPos-1].URI
	}
	return PlaybackObservation{
		Active:        t.active,
		PlaybackState: t.playbackState,
		TrackURI:      uri,
		QueuePosition: t.currentPos,
		PositionMs:    t.positionMs,
		DurationMs:    t.durationMs,
	}, nil
}

func (a *fakePlatformAdapter) ReadWindow(_ context.Context, targetID string) ([]string, int, bool, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, "ReadWindow")
	t := a.ensureTargetLocked(targetID)
	uris := make([]string, len(t.tracks))
	for i, tr := range t.tracks {
		uris[i] = tr.URI
	}
	return uris, t.currentPos, t.active, nil
}

func (a *fakePlatformAdapter) LoadAndPlay(_ context.Context, targetID string, tracks []Track, startIndex int, repeatOne bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, "LoadAndPlay")
	t := a.ensureTargetLocked(targetID)
	t.tracks = slices.Clone(tracks)
	t.currentPos = startIndex
	t.active = true
	t.playbackState = "PLAYING"
	t.repeatOne = repeatOne
	t.positionMs = 0
	if startIndex >= 1 && startIndex <= len(tracks) {
		t.durationMs = tracks[startIndex-1].DurationMs
	}
	return nil
}

func (a *fakePlatformAdapter) LoadPaused(_ context.Context, targetID string, tracks []Track, startIndex int, repeatOne bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, "LoadPaused")
	t := a.ensureTargetLocked(targetID)
	t.tracks = slices.Clone(tracks)
	t.currentPos = startIndex
	t.active = true
	t.playbackState = "PAUSED_PLAYBACK"
	t.repeatOne = repeatOne
	t.positionMs = 0
	return nil
}

func (a *fakePlatformAdapter) SetRepeatOne(_ context.Context, targetID string, repeatOne bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, "SetRepeatOne")
	t := a.ensureTargetLocked(targetID)
	t.repeatOne = repeatOne
	return nil
}

func (a *fakePlatformAdapter) RemoveTrack(_ context.Context, targetID string, pos int) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, "RemoveTrack")
	t := a.ensureTargetLocked(targetID)
	idx := pos - 1
	if idx < 0 || idx >= len(t.tracks) {
		return nil
	}
	t.tracks = append(slices.Clone(t.tracks[:idx]), t.tracks[idx+1:]...)
	if pos < t.currentPos {
		t.currentPos--
	} else if pos == t.currentPos && t.currentPos > len(t.tracks) {
		t.currentPos = len(t.tracks)
	}
	return nil
}

func (a *fakePlatformAdapter) AppendTrack(_ context.Context, targetID string, track Track) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, "AppendTrack")
	t := a.ensureTargetLocked(targetID)
	t.tracks = append(t.tracks, track)
	return nil
}

func (a *fakePlatformAdapter) ClearQueue(_ context.Context, targetID string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, "ClearQueue")
	t := a.ensureTargetLocked(targetID)
	t.tracks = nil
	t.currentPos = 0
	t.active = false
	t.playbackState = "STOPPED"
	t.repeatOne = false
	return nil
}

func (a *fakePlatformAdapter) ClearQueueAfter(_ context.Context, targetID string, afterPos int) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, "ClearQueueAfter")
	t := a.ensureTargetLocked(targetID)
	if afterPos >= 1 && afterPos < len(t.tracks) {
		t.tracks = slices.Clone(t.tracks[:afterPos])
	}
	return nil
}

func (a *fakePlatformAdapter) SeekTime(_ context.Context, targetID string, positionMs int64) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, "SeekTime")
	t := a.ensureTargetLocked(targetID)
	t.positionMs = positionMs
	return nil
}

func (a *fakePlatformAdapter) windowURIs(targetID string) []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	t := a.ensureTargetLocked(targetID)
	out := make([]string, len(t.tracks))
	for i, tr := range t.tracks {
		out[i] = tr.URI
	}
	return out
}

func (a *fakePlatformAdapter) currentPos(targetID string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.ensureTargetLocked(targetID).currentPos
}

func (a *fakePlatformAdapter) countCalls(name string) int {
	a.mu.Lock()
	defer a.mu.Unlock()
	n := 0
	for _, c := range a.calls {
		if c == name {
			n++
		}
	}
	return n
}

func makeTracks(prefix string, count int) []Track {
	out := make([]Track, count)
	for i := 0; i < count; i++ {
		n := string(rune('1' + i))
		if i >= 9 {
			n = string(rune('A' + i - 9))
		}
		out[i] = Track{
			URI:        "spotify:track:" + prefix + n,
			Title:      prefix + " " + n,
			Artist:     "Artist " + prefix,
			DurationMs: 180000,
		}
	}
	return out
}

func TestEngine_PlayAndSequentialAlbumsPreservesOrderAndSlidesWindow(t *testing.T) {
	adapter := newFakeAdapter()
	eng := NewEngine(Config{
		Adapter:       adapter,
		DebounceDelay: -1,
		PollInterval:  -1,
		Lookback:      1,
		Lookahead:     3,
	})
	defer eng.Close()

	ctx := context.Background()
	album1 := makeTracks("A", 4)
	album2 := makeTracks("B", 3)

	if err := eng.PlayTracks(ctx, "coord1", album1, false); err != nil {
		t.Fatalf("PlayTracks failed: %v", err)
	}
	if err := eng.Enqueue(ctx, "coord1", album2, false); err != nil {
		t.Fatalf("Enqueue album2 failed: %v", err)
	}

	snap, ok := eng.Snapshot("coord1")
	if !ok || !snap.Managed || snap.Current == nil || snap.Current.URI != "spotify:track:A1" {
		t.Fatalf("unexpected snapshot after PlayTracks: %+v ok=%v", snap, ok)
	}
	wantUpNext := []string{
		"spotify:track:A2", "spotify:track:A3", "spotify:track:A4",
		"spotify:track:B1", "spotify:track:B2", "spotify:track:B3",
	}
	gotUpNext := make([]string, len(snap.UpNext))
	for i, tr := range snap.UpNext {
		gotUpNext[i] = tr.URI
	}
	if !slices.Equal(gotUpNext, wantUpNext) {
		t.Fatalf("expected exact sequential album order, got %v want %v", gotUpNext, wantUpNext)
	}

	// Platform window must only contain [A1, A2, A3, A4].
	if got := adapter.windowURIs("coord1"); !slices.Equal(got, []string{
		"spotify:track:A1", "spotify:track:A2", "spotify:track:A3", "spotify:track:A4",
	}) {
		t.Fatalf("unexpected initial platform window: %v", got)
	}

	// Advance through A2, A3, A4 via natural platform observations.
	for step, nextURI := range []string{"spotify:track:A2", "spotify:track:A3", "spotify:track:A4"} {
		adapter.mu.Lock()
		pt := adapter.targets["coord1"]
		pt.currentPos++
		pos := pt.currentPos
		adapter.mu.Unlock()

		eng.IngestObservation("coord1", PlaybackObservation{
			Active:        true,
			PlaybackState: "PLAYING",
			TrackURI:      nextURI,
			QueuePosition: pos,
		})

		snap, _ = eng.Snapshot("coord1")
		if snap.Current == nil || snap.Current.URI != nextURI {
			t.Fatalf("step %d: expected current %s, got %+v", step, nextURI, snap.Current)
		}
		if len(snap.History) != step+1 {
			t.Fatalf("step %d: expected %d history items, got %d", step, step+1, len(snap.History))
		}
	}

	// Platform window should now have trimmed old head (keeping 1 lookback A3) and topped up B1..B3:
	// [A3, A4, B1, B2, B3]
	if got := adapter.windowURIs("coord1"); !slices.Equal(got, []string{
		"spotify:track:A3", "spotify:track:A4", "spotify:track:B1", "spotify:track:B2", "spotify:track:B3",
	}) {
		t.Fatalf("unexpected slid platform window: %v", got)
	}
	if pos := adapter.currentPos("coord1"); pos != 2 {
		t.Fatalf("expected currentPos=2 after lookback trim, got %d", pos)
	}
}

func TestEngine_DuplicateTracksAdvanceByQueuePosition(t *testing.T) {
	adapter := newFakeAdapter()
	eng := NewEngine(Config{
		Adapter:       adapter,
		DebounceDelay: -1,
		PollInterval:  -1,
		Lookback:      1,
		Lookahead:     3,
	})
	defer eng.Close()

	tracks := []Track{
		{URI: "spotify:track:DUP", Title: "Dup 1"},
		{URI: "spotify:track:DUP", Title: "Dup 2"},
		{URI: "spotify:track:END", Title: "End"},
	}
	if err := eng.PlayTracks(context.Background(), "coord1", tracks, false); err != nil {
		t.Fatalf("PlayTracks failed: %v", err)
	}

	eng.IngestObservation("coord1", PlaybackObservation{
		Active:        true,
		PlaybackState: "PLAYING",
		TrackURI:      "spotify:track:DUP",
		QueuePosition: 2,
	})

	snap, _ := eng.Snapshot("coord1")
	if snap.Current == nil || snap.Current.Title != "Dup 2" || len(snap.History) != 1 || len(snap.UpNext) != 1 {
		t.Fatalf("expected advance to second duplicate track, got %+v", snap)
	}
}

func TestEngine_DebounceCoalescesRapidEdits(t *testing.T) {
	adapter := newFakeAdapter()
	eng := NewEngine(Config{
		Adapter:       adapter,
		DebounceDelay: 35 * time.Millisecond,
		PollInterval:  -1,
		Lookback:      1,
		Lookahead:     3,
	})
	defer eng.Close()

	ctx := context.Background()
	if err := eng.PlayTracks(ctx, "coord1", makeTracks("T", 2), false); err != nil {
		t.Fatalf("PlayTracks failed: %v", err)
	}
	beforeReads := adapter.countCalls("ReadWindow")

	for _, tr := range makeTracks("Q", 4) {
		if err := eng.Enqueue(ctx, "coord1", []Track{tr}, false); err != nil {
			t.Fatalf("Enqueue failed: %v", err)
		}
	}

	time.Sleep(120 * time.Millisecond)
	afterReads := adapter.countCalls("ReadWindow")
	if afterReads-beforeReads != 1 {
		t.Fatalf("expected 4 rapid edits to coalesce into 1 ReadWindow sync, got %d", afterReads-beforeReads)
	}
	if got := adapter.windowURIs("coord1"); !slices.Equal(got, []string{
		"spotify:track:T1", "spotify:track:T2", "spotify:track:Q1", "spotify:track:Q2",
	}) {
		t.Fatalf("unexpected coalesced window: %v", got)
	}
}

func TestEngine_ShuffleUnshufflePlayNextMoveRemoveJumpPreviousRepeatAndClear(t *testing.T) {
	adapter := newFakeAdapter()
	eng := NewEngine(Config{
		Adapter:       adapter,
		DebounceDelay: -1,
		PollInterval:  -1,
		Lookback:      1,
		Lookahead:     3,
	})
	defer eng.Close()

	ctx := context.Background()
	if err := eng.PlayTracks(ctx, "coord1", makeTracks("S", 6), false); err != nil {
		t.Fatalf("PlayTracks failed: %v", err)
	}

	// Shuffle ON must keep S1 playing without calling LoadAndPlay again.
	loadsBefore := adapter.countCalls("LoadAndPlay")
	if err := eng.SetPlayMode(ctx, "coord1", true, RepeatAll); err != nil {
		t.Fatalf("SetPlayMode shuffle failed: %v", err)
	}
	if adapter.countCalls("LoadAndPlay") != loadsBefore {
		t.Fatalf("expected SetPlayMode not to interrupt current track via LoadAndPlay")
	}

	// Unshuffle must restore S2..S6 order.
	if err := eng.SetPlayMode(ctx, "coord1", false, RepeatAll); err != nil {
		t.Fatalf("SetPlayMode unshuffle failed: %v", err)
	}
	snap, _ := eng.Snapshot("coord1")
	gotURIs := make([]string, len(snap.UpNext))
	for i, tr := range snap.UpNext {
		gotURIs[i] = tr.URI
	}
	if !slices.Equal(gotURIs, []string{
		"spotify:track:S2", "spotify:track:S3", "spotify:track:S4", "spotify:track:S5", "spotify:track:S6",
	}) {
		t.Fatalf("expected restored original order after unshuffle, got %v", gotURIs)
	}

	// Play Next inserts at front of UpNext.
	if err := eng.Enqueue(ctx, "coord1", []Track{{URI: "spotify:track:NEXT", Title: "Next Up"}}, true); err != nil {
		t.Fatalf("Enqueue front failed: %v", err)
	}
	snap, _ = eng.Snapshot("coord1")
	if snap.UpNext[0].URI != "spotify:track:NEXT" {
		t.Fatalf("expected NEXT at front of UpNext, got %+v", snap.UpNext[0])
	}

	// Move visible position 3 (S2) to position 2 (before NEXT).
	if err := eng.Move(ctx, "coord1", 3, 2); err != nil {
		t.Fatalf("Move failed: %v", err)
	}
	snap, _ = eng.Snapshot("coord1")
	if snap.UpNext[0].URI != "spotify:track:S2" || snap.UpNext[1].URI != "spotify:track:NEXT" {
		t.Fatalf("unexpected order after Move: %+v", snap.UpNext[:2])
	}

	// RemoveAt position 3 (NEXT).
	if err := eng.RemoveAt(ctx, "coord1", 3); err != nil {
		t.Fatalf("RemoveAt failed: %v", err)
	}

	// Next moves S1 to history and appends S1 copy to end because RepeatAll is active.
	if err := eng.Next(ctx, "coord1"); err != nil {
		t.Fatalf("Next failed: %v", err)
	}
	snap, _ = eng.Snapshot("coord1")
	if snap.Current.URI != "spotify:track:S2" || len(snap.History) != 1 || snap.UpNext[len(snap.UpNext)-1].URI != "spotify:track:S1" {
		t.Fatalf("unexpected state after Next with RepeatAll: %+v", snap)
	}

	// Previous when PositionMs > 3000 seeks to 0 instead of popping history.
	adapter.mu.Lock()
	adapter.targets["coord1"].positionMs = 5000
	adapter.mu.Unlock()
	if err := eng.Previous(ctx, "coord1"); err != nil {
		t.Fatalf("Previous >3s failed: %v", err)
	}
	snap, _ = eng.Snapshot("coord1")
	if snap.Current.URI != "spotify:track:S2" || adapter.countCalls("SeekTime") != 1 {
		t.Fatalf("expected SeekTime(0) when >3s into track, current=%+v seeks=%d", snap.Current, adapter.countCalls("SeekTime"))
	}

	// Previous when PositionMs <= 3000 pops S1 back from history.
	if err := eng.Previous(ctx, "coord1"); err != nil {
		t.Fatalf("Previous <=3s failed: %v", err)
	}
	snap, _ = eng.Snapshot("coord1")
	if snap.Current.URI != "spotify:track:S1" || len(snap.History) != 0 || snap.UpNext[0].URI != "spotify:track:S2" {
		t.Fatalf("expected step back to S1, got %+v", snap)
	}

	// JumpTo position 3 (S3).
	if err := eng.JumpTo(ctx, "coord1", 3); err != nil {
		t.Fatalf("JumpTo failed: %v", err)
	}
	snap, _ = eng.Snapshot("coord1")
	if snap.Current.URI != "spotify:track:S3" || len(snap.History) != 2 {
		t.Fatalf("expected S3 current and 2 in history after JumpTo, got %+v", snap)
	}

	// RepeatOne sets platform repeatOne.
	if err := eng.SetPlayMode(ctx, "coord1", false, RepeatOne); err != nil {
		t.Fatalf("SetPlayMode RepeatOne failed: %v", err)
	}
	adapter.mu.Lock()
	repOne := adapter.targets["coord1"].repeatOne
	adapter.mu.Unlock()
	if !repOne {
		t.Fatalf("expected platform repeatOne=true")
	}

	// Clear while playing preserves S3 (and lookback S2) and clears UpNext without stopping playback.
	clearsBefore := adapter.countCalls("ClearQueue")
	if err := eng.Clear(ctx, "coord1"); err != nil {
		t.Fatalf("Clear while playing failed: %v", err)
	}
	if !eng.IsManaged("coord1") {
		t.Fatalf("expected target to remain managed while S3 is still playing after Clear")
	}
	snap, _ = eng.Snapshot("coord1")
	if snap.Current == nil || snap.Current.URI != "spotify:track:S3" || len(snap.UpNext) != 0 || len(snap.History) != 2 {
		t.Fatalf("expected S3 current, empty UpNext, and 2 history items after Clear while playing, got %+v", snap)
	}
	if got := adapter.windowURIs("coord1"); !slices.Equal(got, []string{"spotify:track:S2", "spotify:track:S3"}) || adapter.currentPos("coord1") != 2 {
		t.Fatalf("expected platform window [S2, S3] at pos 2, got %v pos=%d", got, adapter.currentPos("coord1"))
	}
	if adapter.countCalls("ClearQueue") != clearsBefore {
		t.Fatalf("expected ClearQueue not to be called while S3 is playing")
	}

	// Stopping playback then clearing empties and unmanages everything.
	adapter.mu.Lock()
	adapter.targets["coord1"].playbackState = "STOPPED"
	adapter.mu.Unlock()
	if err := eng.Clear(ctx, "coord1"); err != nil {
		t.Fatalf("Clear while stopped failed: %v", err)
	}
	if eng.IsManaged("coord1") {
		t.Fatalf("expected target to be unmanaged after Clear while stopped")
	}
	if adapter.countCalls("ClearQueue") != clearsBefore+1 {
		t.Fatalf("expected ClearQueue called when stopped")
	}
}

func TestEngine_ClearPreservesPlayingAndPausedTrack(t *testing.T) {
	adapter := newFakeAdapter()
	eng := NewEngine(Config{
		Adapter:       adapter,
		DebounceDelay: -1,
		PollInterval:  -1,
		Lookback:      1,
		Lookahead:     3,
	})
	defer eng.Close()

	ctx := context.Background()
	if err := eng.PlayTracks(ctx, "coord1", makeTracks("C", 5), false); err != nil {
		t.Fatalf("PlayTracks failed: %v", err)
	}
	// Advance to C2 so platform window has lookback C1 + playing C2 + lookahead C3..C5.
	adapter.mu.Lock()
	adapter.targets["coord1"].currentPos = 2
	adapter.mu.Unlock()
	eng.IngestObservation("coord1", PlaybackObservation{
		Active:        true,
		PlaybackState: "PLAYING",
		TrackURI:      "spotify:track:C2",
		QueuePosition: 2,
	})

	// Clear while playing keeps [C1, C2] intact and allows subsequent Enqueue without interrupting playback.
	loadsBefore := adapter.countCalls("LoadAndPlay")
	if err := eng.Clear(ctx, "coord1"); err != nil {
		t.Fatalf("Clear while playing failed: %v", err)
	}
	snap, _ := eng.Snapshot("coord1")
	if !snap.Managed || snap.Current == nil || snap.Current.URI != "spotify:track:C2" || len(snap.UpNext) != 0 || len(snap.History) != 1 || snap.History[0].URI != "spotify:track:C1" {
		t.Fatalf("unexpected snapshot after Clear while playing: %+v", snap)
	}
	if got := adapter.windowURIs("coord1"); !slices.Equal(got, []string{"spotify:track:C1", "spotify:track:C2"}) || adapter.currentPos("coord1") != 2 {
		t.Fatalf("expected platform window [C1, C2] at pos 2, got %v pos=%d", got, adapter.currentPos("coord1"))
	}
	if err := eng.Enqueue(ctx, "coord1", []Track{{URI: "spotify:track:NEW", Title: "New Track"}}, false); err != nil {
		t.Fatalf("Enqueue after Clear failed: %v", err)
	}
	if adapter.countCalls("LoadAndPlay") != loadsBefore {
		t.Fatalf("expected Enqueue after Clear not to call LoadAndPlay")
	}
	if got := adapter.windowURIs("coord1"); !slices.Equal(got, []string{"spotify:track:C1", "spotify:track:C2", "spotify:track:NEW"}) {
		t.Fatalf("expected platform window [C1, C2, NEW], got %v", got)
	}

	// If platform already advanced to upNext[0] (NEW at pos 3) before Clear ran, reconcile Current to NEW.
	adapter.mu.Lock()
	adapter.targets["coord1"].currentPos = 3
	adapter.targets["coord1"].playbackState = "PAUSED_PLAYBACK"
	adapter.mu.Unlock()
	if err := eng.Clear(ctx, "coord1"); err != nil {
		t.Fatalf("Clear while paused after track advance failed: %v", err)
	}
	snap, _ = eng.Snapshot("coord1")
	if !snap.Managed || snap.Current == nil || snap.Current.URI != "spotify:track:NEW" || len(snap.UpNext) != 0 || len(snap.History) != 2 {
		t.Fatalf("expected NEW preserved when paused with 2 history items, got %+v", snap)
	}

	// Idle queued tracks (current == nil) clear completely and unmanage.
	if err := eng.AdoptAndEnqueue(ctx, "coord2", nil, nil, makeTracks("I", 2), false); err != nil {
		t.Fatalf("AdoptAndEnqueue idle failed: %v", err)
	}
	if err := eng.Clear(ctx, "coord2"); err != nil {
		t.Fatalf("Clear idle queue failed: %v", err)
	}
	if eng.IsManaged("coord2") {
		t.Fatalf("expected idle queue to unmanage on Clear")
	}
}

func TestEngine_ExternalYieldAndNaturalEndAndPersistence(t *testing.T) {
	stateFile := filepath.Join(t.TempDir(), "queues.json")
	adapter := newFakeAdapter()
	eng := NewEngine(Config{
		Adapter:       adapter,
		DebounceDelay: -1,
		PollInterval:  -1,
		StateFile:     stateFile,
	})

	ctx := context.Background()
	if err := eng.PlayTracks(ctx, "coord1", makeTracks("E", 2), false); err != nil {
		t.Fatalf("PlayTracks failed: %v", err)
	}

	// Reload from persisted StateFile into a fresh Engine.
	eng.Close()
	eng2 := NewEngine(Config{
		Adapter:       adapter,
		DebounceDelay: -1,
		PollInterval:  -1,
		StateFile:     stateFile,
	})
	defer eng2.Close()

	snap, ok := eng2.Snapshot("coord1")
	if !ok || !snap.Managed || snap.Current.URI != "spotify:track:E1" || len(snap.UpNext) != 1 {
		t.Fatalf("expected persisted queue restored, got %+v ok=%v", snap, ok)
	}

	// Advance to last track E2, then simulate natural completion (PLAYING -> STOPPED near end).
	adapter.mu.Lock()
	adapter.targets["coord1"].currentPos = 2
	adapter.mu.Unlock()
	eng2.IngestObservation("coord1", PlaybackObservation{
		Active:        true,
		PlaybackState: "PLAYING",
		TrackURI:      "spotify:track:E2",
		QueuePosition: 2,
		PositionMs:    175000,
		DurationMs:    180000,
	})
	eng2.IngestObservation("coord1", PlaybackObservation{
		Active:        true,
		PlaybackState: "STOPPED",
		TrackURI:      "spotify:track:E2",
		QueuePosition: 2,
	})
	snap, _ = eng2.Snapshot("coord1")
	if snap.Current != nil || len(snap.History) != 2 {
		t.Fatalf("expected last track popped into history on natural end, got %+v", snap)
	}

	// Re-arm and test external takeover yield (!Active).
	if err := eng2.PlayTracks(ctx, "coord1", makeTracks("X", 2), false); err != nil {
		t.Fatalf("PlayTracks X failed: %v", err)
	}
	eng2.IngestObservation("coord1", PlaybackObservation{
		Active:        false,
		PlaybackState: "PLAYING",
		TrackURI:      "x-sonosapi-stream:radio",
	})
	if eng2.IsManaged("coord1") {
		t.Fatalf("expected engine to yield on external non-queue playback")
	}
}
