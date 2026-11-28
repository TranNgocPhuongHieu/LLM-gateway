package model

import (
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TranNgocPhuongHieu/LLM-gateway/common"
)

// RELAY_CHANNEL_RPM_LIMITS caps how many requests per rolling minute the
// gateway sends to a channel, e.g. "25:30". Some upstreams count rejected
// requests toward their own sliding-window limit, so sending past it starves
// the channel; skipped requests go to the next eligible channel instead.
const channelRPMLimitsEnv = "RELAY_CHANNEL_RPM_LIMITS"

const channelRPMWindow = time.Minute

var (
	channelRPMLimitsOnce sync.Once
	channelRPMLimits     map[int]int

	channelRPMMu   sync.Mutex
	channelRPMUses = map[int][]time.Time{}

	channelRPMNow = time.Now
)

func parseChannelRPMLimits(raw string) map[int]int {
	limits := map[int]int{}
	for _, entry := range strings.Split(raw, ",") {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			continue
		}
		idText, limitText, ok := strings.Cut(entry, ":")
		id, idErr := strconv.Atoi(strings.TrimSpace(idText))
		limit, limitErr := strconv.Atoi(strings.TrimSpace(limitText))
		if !ok || idErr != nil || limitErr != nil || id <= 0 || limit <= 0 {
			common.SysError("ignoring invalid " + channelRPMLimitsEnv + " entry: " + entry)
			continue
		}
		limits[id] = limit
	}
	return limits
}

func getChannelRPMLimit(channelID int) int {
	channelRPMLimitsOnce.Do(func() {
		channelRPMLimits = parseChannelRPMLimits(common.GetEnvOrDefaultString(channelRPMLimitsEnv, ""))
	})
	return channelRPMLimits[channelID]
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
	limit := getChannelRPMLimit(channelID)
	if limit <= 0 {
		return true
	}
	channelRPMMu.Lock()
	defer channelRPMMu.Unlock()
	return len(pruneChannelRPMUses(channelID, channelRPMNow())) < limit
}

// RecordChannelRPMUse counts one request sent to the channel.
func RecordChannelRPMUse(channelID int) {
	if getChannelRPMLimit(channelID) <= 0 {
		return
	}
	channelRPMMu.Lock()
	defer channelRPMMu.Unlock()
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
