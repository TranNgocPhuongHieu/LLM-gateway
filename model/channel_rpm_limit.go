package model

import (
	"sync"
	"time"
)

// Per-channel request caps come from the channel's other settings
// (rpm_limit). Some upstreams count rejected requests toward their own
// sliding-window limit, so sending past it starves the channel; requests over
// the cap go to the next eligible channel instead.
const channelRPMWindow = time.Minute

var (
	channelRPMMu     sync.Mutex
	channelRPMLimits = map[int]int{}
	channelRPMUses   = map[int][]time.Time{}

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

// ChannelHasRPMCapacity reports whether the channel can take another request
// within its configured per-minute cap. Channels without a cap always can.
func ChannelHasRPMCapacity(channelID int) bool {
	channelRPMMu.Lock()
	defer channelRPMMu.Unlock()
	limit := channelRPMLimits[channelID]
	if limit <= 0 {
		return true
	}
	return len(pruneChannelRPMUses(channelID, channelRPMNow())) < limit
}

// RecordChannelRPMUse counts one request sent to the channel.
func RecordChannelRPMUse(channelID int) {
	channelRPMMu.Lock()
	defer channelRPMMu.Unlock()
	if channelRPMLimits[channelID] <= 0 {
		return
	}
	now := channelRPMNow()
	channelRPMUses[channelID] = append(pruneChannelRPMUses(channelID, now), now)
}

// filterChannelsByRPMLimit removes channels at their cap. When every candidate
// is capped it keeps the list unchanged, so the upstream still decides.
func filterChannelsByRPMLimit(ids []int) []int {
	if len(ids) == 0 {
		return ids
	}
	open := make([]int, 0, len(ids))
	for _, id := range ids {
		if ChannelHasRPMCapacity(id) {
			open = append(open, id)
		}
	}
	if len(open) == 0 {
		return ids
	}
	return open
}
