package model

import (
	"context"
	"errors"
	"sync"
	"time"
)

// Per-channel request caps come from the channel's other settings
// (rpm_limit). Some upstreams count rejected requests toward their own
// sliding-window limit, so sending past it starves the channel; requests over
// the cap wait for a free slot instead of being sent.
var channelRPMWindow = time.Minute

// channelRPMPauseAfter429 is how long a capped channel takes no new requests
// after the upstream answers 429.
var channelRPMPauseAfter429 = 15 * time.Second

var (
	channelRPMMu     sync.Mutex
	channelRPMLimits = map[int]int{}
	channelRPMUses   = map[int][]time.Time{}
	// channelRPMPausedUntil holds capped channels back after an upstream 429,
	// since the upstream also counts rejected requests in its window.
	channelRPMPausedUntil = map[int]time.Time{}

	channelRPMNow = time.Now
)

// setChannelRPMLimits replaces all caps after a full channel cache refresh.
func setChannelRPMLimits(limits map[int]int) {
	channelRPMMu.Lock()
	defer channelRPMMu.Unlock()
	channelRPMLimits = limits
}

// setChannelRPMLimit updates one channel's cap; limit <= 0 removes it.
func setChannelRPMLimit(channelID int, limit int) {
	channelRPMMu.Lock()
	defer channelRPMMu.Unlock()
	if limit > 0 {
		channelRPMLimits[channelID] = limit
	} else {
		delete(channelRPMLimits, channelID)
	}
}

// pruneChannelRPMUses drops uses older than the window. Caller holds channelRPMMu.
func pruneChannelRPMUses(channelID int, now time.Time) []time.Time {
	uses := channelRPMUses[channelID]
	cutoff := now.Add(-channelRPMWindow)
	kept := 0
	for kept < len(uses) && !uses[kept].After(cutoff) {
		kept++
	}
	uses = uses[kept:]
	if len(uses) == 0 {
		delete(channelRPMUses, channelID)
	} else {
		channelRPMUses[channelID] = uses
	}
	return uses
}

// ErrChannelRPMWaitTimeout is returned when a request waited the maximum time
// for a slot on a capped channel.
var ErrChannelRPMWaitTimeout = errors.New("timed out waiting for the channel's requests-per-minute limit")

// ChannelRPMLimit returns the channel's requests-per-minute cap, 0 if none.
func ChannelRPMLimit(channelID int) int {
	channelRPMMu.Lock()
	defer channelRPMMu.Unlock()
	return channelRPMLimits[channelID]
}

// WaitChannelRPMSlot blocks until the channel has room under its cap, then
// counts the request. Requests over the cap queue here instead of failing.
// It returns ctx.Err() if the client goes away and ErrChannelRPMWaitTimeout
// once deadline passes. Channels without a cap return immediately.
func WaitChannelRPMSlot(ctx context.Context, channelID int, deadline time.Time) error {
	for {
		channelRPMMu.Lock()
		limit := channelRPMLimits[channelID]
		if limit <= 0 {
			channelRPMMu.Unlock()
			return nil
		}
		now := channelRPMNow()
		uses := pruneChannelRPMUses(channelID, now)
		var wake time.Duration
		if pausedUntil := channelRPMPausedUntil[channelID]; now.Before(pausedUntil) {
			wake = pausedUntil.Sub(now)
		} else if len(uses) < limit {
			channelRPMUses[channelID] = append(uses, now)
			channelRPMMu.Unlock()
			return nil
		} else {
			// The oldest use leaves the window first; a later caller may still
			// take the slot, in which case this one loops and waits again.
			wake = uses[0].Add(channelRPMWindow).Sub(now)
		}
		channelRPMMu.Unlock()

		if !now.Before(deadline) {
			return ErrChannelRPMWaitTimeout
		}
		if untilDeadline := deadline.Sub(now); wake > untilDeadline {
			wake = untilDeadline
		}
		if wake < 10*time.Millisecond {
			wake = 10 * time.Millisecond
		}
		timer := time.NewTimer(wake)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// PauseChannelAfterRateLimit stops a capped channel from taking new requests
// for channelRPMPauseAfter429 after the upstream answered 429.
func PauseChannelAfterRateLimit(channelID int) {
	channelRPMMu.Lock()
	defer channelRPMMu.Unlock()
	if channelRPMLimits[channelID] <= 0 {
		return
	}
	until := channelRPMNow().Add(channelRPMPauseAfter429)
	if until.After(channelRPMPausedUntil[channelID]) {
		channelRPMPausedUntil[channelID] = until
	}
}
