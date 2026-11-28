package model

import (
	"slices"
	"testing"
	"time"
)

func setChannelRPMLimitsForTest(t *testing.T, limits map[int]int, now *time.Time) {
	t.Helper()
	channelRPMMu.Lock()
	oldLimits, oldUses, oldNow := channelRPMLimits, channelRPMUses, channelRPMNow
	channelRPMLimits, channelRPMUses = limits, map[int][]time.Time{}
	channelRPMNow = func() time.Time { return *now }
	channelRPMMu.Unlock()
	t.Cleanup(func() {
		channelRPMMu.Lock()
		channelRPMLimits, channelRPMUses, channelRPMNow = oldLimits, oldUses, oldNow
		channelRPMMu.Unlock()
	})
}

func TestChannelRPMLimitFromSettings(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	setChannelRPMLimitsForTest(t, map[int]int{}, &now)
	ch := &Channel{Id: 25, OtherSettings: `{"rpm_limit":1}`}
	setChannelRPMLimit(ch.Id, ch.GetOtherSettings().RPMLimit)
	RecordChannelRPMUse(25)
	if ChannelHasRPMCapacity(25) {
		t.Fatal("rpm_limit from channel settings not applied")
	}
	setChannelRPMLimit(25, 0)
	if !ChannelHasRPMCapacity(25) {
		t.Fatal("clearing rpm_limit did not remove the cap")
	}
}

func TestChannelRPMLimitSlidingWindow(t *testing.T) {
	now := time.Unix(1_000_000, 0)
	setChannelRPMLimitsForTest(t, map[int]int{25: 3}, &now)
	for i := 0; i < 3; i++ {
		if !ChannelHasRPMCapacity(25) {
			t.Fatalf("capacity refused after %d uses", i)
		}
		RecordChannelRPMUse(25)
		now = now.Add(10 * time.Second)
	}
	if ChannelHasRPMCapacity(25) {
		t.Fatal("4th request within a minute allowed")
	}
	if !ChannelHasRPMCapacity(26) {
		t.Fatal("uncapped channel refused")
	}
	now = now.Add(31 * time.Second) // first use is now older than one minute
	if !ChannelHasRPMCapacity(25) {
		t.Fatal("capacity not restored after the window slid")
	}
}

func TestSelectionSkipsChannelAtRPMCap(t *testing.T) {
	for _, cached := range []bool{true, false} {
		setupRetryCandidates(t, cached)
		now := time.Unix(2_000_000, 0)
		// Channels 8, 9, 11, 12 share the top priority; 10 is the fallback.
		setChannelRPMLimitsForTest(t, map[int]int{8: 1, 9: 1, 11: 1, 12: 1}, &now)
		for _, id := range []int{8, 9, 11} {
			RecordChannelRPMUse(id)
		}
		for i := 0; i < 20; i++ {
			ch, err := GetRandomSatisfiedChannel("default", retryTestModel, 0, nil)
			if err != nil || ch == nil || ch.Id != 12 {
				t.Fatalf("cached=%v: got %+v, %v; want the only uncapped top channel 12", cached, ch, err)
			}
		}
		RecordChannelRPMUse(12)
		ch, err := GetRandomSatisfiedChannel("default", retryTestModel, 0, nil)
		if err != nil || ch == nil || ch.Id != 10 {
			t.Fatalf("cached=%v: got %+v, %v; want fallback 10 when all top channels are capped", cached, ch, err)
		}
		if got := filterChannelsByRPMLimit([]int{8, 9}); !slices.Equal(got, []int{8, 9}) {
			t.Fatalf("all-capped list changed: %v", got)
		}
	}
}
