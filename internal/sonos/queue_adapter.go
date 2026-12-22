package sonos

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/waustinlynn/homeautomation/internal/queue"
)

type sonosQueueAdapter struct {
	mgr *Manager
}

func (a *sonosQueueAdapter) resolveCoordAddr(ctx context.Context, coordID string) (Speaker, string, error) {
	speakers, _, _, err := a.mgr.fetchTopology(ctx, false)
	if err != nil {
		return Speaker{}, "", err
	}
	sp, ok := findSpeaker(speakers, coordID)
	if !ok {
		return Speaker{}, "", ErrSpeakerNotFound
	}
	if !sp.IsCoordinator && sp.CoordinatorID != "" && sp.CoordinatorID != sp.ID {
		return Speaker{}, "", fmt.Errorf("%w: speaker %s is no longer a group coordinator", queue.ErrNotManaged, coordID)
	}
	return sp, sp.Addr(), nil
}

func (a *sonosQueueAdapter) Observe(ctx context.Context, targetID string) (queue.PlaybackObservation, error) {
	_, addr, err := a.resolveCoordAddr(ctx, targetID)
	if err != nil {
		return queue.PlaybackObservation{}, err
	}
	pbState, err := getTransportInfo(ctx, a.mgr.client, addr)
	if err != nil {
		return queue.PlaybackObservation{}, err
	}
	currentURI, _, err := getMediaInfo(ctx, a.mgr.client, addr)
	if err != nil {
		return queue.PlaybackObservation{}, err
	}
	pos, err := getPositionInfo(ctx, a.mgr.client, addr)
	if err != nil {
		return queue.PlaybackObservation{}, err
	}
	return buildPlaybackObservation(pbState, currentURI, pos), nil
}

func buildPlaybackObservation(pbState, currentURI string, pos positionInfo) queue.PlaybackObservation {
	active := strings.HasPrefix(strings.ToLower(strings.TrimSpace(currentURI)), "x-rincon-queue:")
	trackURI := extractSpotifyTrackURI(pos.TrackURI)
	if trackURI == "" {
		trackURI = strings.TrimSpace(pos.TrackURI)
	}
	return queue.PlaybackObservation{
		Active:        active,
		PlaybackState: strings.TrimSpace(pbState),
		TrackURI:      trackURI,
		QueuePosition: pos.Track,
		PositionMs:    parseSonosDurationMs(pos.RelTime),
		DurationMs:    parseSonosDurationMs(pos.TrackDuration),
	}
}

func (a *sonosQueueAdapter) ReadWindow(ctx context.Context, targetID string) ([]string, int, bool, error) {
	_, addr, err := a.resolveCoordAddr(ctx, targetID)
	if err != nil {
		return nil, 0, false, err
	}
	currentURI, _, err := getMediaInfo(ctx, a.mgr.client, addr)
	if err != nil {
		return nil, 0, false, err
	}
	active := strings.HasPrefix(strings.ToLower(strings.TrimSpace(currentURI)), "x-rincon-queue:")
	pos, err := getPositionInfo(ctx, a.mgr.client, addr)
	if err != nil {
		return nil, 0, active, err
	}
	resultXML, _, _, err := browseContentDirectory(ctx, a.mgr.client, addr, "Q:0", 0, 50)
	if err != nil {
		return nil, pos.Track, active, err
	}
	items, err := parseDIDLQueueItems(resultXML, "http://"+addr, 1)
	if err != nil {
		return nil, pos.Track, active, err
	}
	uris := make([]string, len(items))
	for i, it := range items {
		if it.SpotifyURI != "" {
			uris[i] = it.SpotifyURI
		} else {
			uris[i] = it.URI
		}
	}
	return uris, pos.Track, active, nil
}

func (a *sonosQueueAdapter) LoadAndPlay(ctx context.Context, targetID string, tracks []queue.Track, startIndex int, repeatOne bool) error {
	return a.loadWindow(ctx, targetID, tracks, startIndex, repeatOne, true)
}

func (a *sonosQueueAdapter) LoadPaused(ctx context.Context, targetID string, tracks []queue.Track, startIndex int, repeatOne bool) error {
	return a.loadWindow(ctx, targetID, tracks, startIndex, repeatOne, false)
}

func (a *sonosQueueAdapter) loadWindow(ctx context.Context, targetID string, tracks []queue.Track, startIndex int, repeatOne, play bool) error {
	if len(tracks) == 0 {
		return fmt.Errorf("%w: cannot load empty track window", ErrInvalidArgument)
	}
	coord, addr, err := a.resolveCoordAddr(ctx, targetID)
	if err != nil {
		return err
	}

	if err := removeAllTracksFromQueue(ctx, a.mgr.client, addr); err != nil {
		return err
	}

	workingAcct, err := a.enqueueTrackDetectingAccount(ctx, addr, tracks[0])
	if err != nil {
		return err
	}
	for _, tr := range tracks[1:] {
		ref, parseErr := ParseSpotifyURI(tr.URI)
		if parseErr != nil {
			a.mgr.logger.Warn("skipping invalid queue track URI", "uri", tr.URI, "error", parseErr)
			continue
		}
		uri, metadata := buildSonosSpotifyTrackMedia(ref, trackToSpotifyTrack(tr), workingAcct)
		if _, err := addURIToQueue(ctx, a.mgr.client, addr, uri, metadata); err != nil {
			var soapErr *SOAPError
			if errors.As(err, &soapErr) {
				a.mgr.logger.Warn("failed to enqueue spotify track", "uri", uri, "error", err)
				continue
			}
			return err
		}
	}

	if err := setAVTransportURI(ctx, a.mgr.client, addr, "x-rincon-queue:"+coord.ID+"#0", ""); err != nil {
		return err
	}

	if err := a.applySonosRepeatOne(ctx, coord.ID, addr, repeatOne); err != nil {
		return err
	}

	if startIndex > 1 && startIndex <= len(tracks) {
		if err := seekTrack(ctx, a.mgr.client, addr, startIndex); err != nil {
			return err
		}
	}

	if play {
		return playAVTransport(ctx, a.mgr.client, addr)
	}
	return nil
}

func (a *sonosQueueAdapter) SetRepeatOne(ctx context.Context, targetID string, repeatOne bool) error {
	coord, addr, err := a.resolveCoordAddr(ctx, targetID)
	if err != nil {
		return err
	}
	return a.applySonosRepeatOne(ctx, coord.ID, addr, repeatOne)
}

func (a *sonosQueueAdapter) applySonosRepeatOne(ctx context.Context, coordID, addr string, repeatOne bool) error {
	desired := "NORMAL"
	if repeatOne {
		desired = "REPEAT_ONE"
	}
	curMode, err := getTransportSettings(ctx, a.mgr.client, addr)
	if err == nil && strings.EqualFold(strings.TrimSpace(curMode), desired) {
		return nil
	}
	if err := setPlayMode(ctx, a.mgr.client, addr, desired); err != nil {
		var soapErr *SOAPError
		if errors.As(err, &soapErr) && soapErr.UPnPErrorCode == "712" {
			a.mgr.logger.Warn("sonos speaker rejected play mode", "speaker_id", coordID, "play_mode", desired, "error", err)
			return nil
		}
		return err
	}
	return nil
}

func (a *sonosQueueAdapter) RemoveTrack(ctx context.Context, targetID string, pos int) error {
	_, addr, err := a.resolveCoordAddr(ctx, targetID)
	if err != nil {
		return err
	}
	return removeTrackFromQueue(ctx, a.mgr.client, addr, fmt.Sprintf("Q:0/%d", pos))
}

func (a *sonosQueueAdapter) AppendTrack(ctx context.Context, targetID string, track queue.Track) error {
	_, addr, err := a.resolveCoordAddr(ctx, targetID)
	if err != nil {
		return err
	}
	_, err = a.enqueueTrackDetectingAccount(ctx, addr, track)
	return err
}

func (a *sonosQueueAdapter) ClearQueue(ctx context.Context, targetID string) error {
	coord, addr, err := a.resolveCoordAddr(ctx, targetID)
	if err != nil {
		return err
	}
	if err := removeAllTracksFromQueue(ctx, a.mgr.client, addr); err != nil {
		return err
	}
	return a.applySonosRepeatOne(ctx, coord.ID, addr, false)
}

func (a *sonosQueueAdapter) ClearQueueExcept(ctx context.Context, targetID string, keepPos int) error {
	_, addr, err := a.resolveCoordAddr(ctx, targetID)
	if err != nil {
		return err
	}
	return a.mgr.clearSonosQueueExcept(ctx, addr, keepPos)
}

func (a *sonosQueueAdapter) SeekTime(ctx context.Context, targetID string, positionMs int64) error {
	_, addr, err := a.resolveCoordAddr(ctx, targetID)
	if err != nil {
		return err
	}
	return seekTime(ctx, a.mgr.client, addr, formatSonosDuration(positionMs))
}

func (a *sonosQueueAdapter) enqueueTrackDetectingAccount(ctx context.Context, addr string, tr queue.Track) (spotifyAccount, error) {
	ref, err := ParseSpotifyURI(tr.URI)
	if err != nil {
		return spotifyAccount{}, err
	}
	candidates := a.mgr.spotifyAccountCandidates(ctx, addr)
	var (
		workingAcct *spotifyAccount
		lastErr     error
	)
	spTrack := trackToSpotifyTrack(tr)
	for _, acct := range candidates {
		uri, metadata := buildSonosSpotifyTrackMedia(ref, spTrack, acct)
		if _, err := addURIToQueue(ctx, a.mgr.client, addr, uri, metadata); err != nil {
			var soapErr *SOAPError
			if errors.As(err, &soapErr) {
				lastErr = err
				continue
			}
			return spotifyAccount{}, err
		}
		acctCopy := acct
		workingAcct = &acctCopy
		break
	}
	if workingAcct == nil {
		if lastErr == nil {
			lastErr = errors.New("no working sonos spotify account candidate")
		}
		return spotifyAccount{}, lastErr
	}

	a.mgr.mu.Lock()
	a.mgr.spotifyAcct = workingAcct
	a.mgr.mu.Unlock()
	return *workingAcct, nil
}

func trackToSpotifyTrack(tr queue.Track) SpotifyTrack {
	return SpotifyTrack{
		URI:         tr.URI,
		Title:       tr.Title,
		Artist:      tr.Artist,
		Album:       tr.Album,
		AlbumArtURI: tr.AlbumArtURI,
		DurationMs:  tr.DurationMs,
	}
}
