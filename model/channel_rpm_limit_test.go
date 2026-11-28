package model

import (
	"context"
	"errors"
	"testing"
	"time"
)

func useRealRPMClock(t *testing.T, window time.Duration, limits map[int]int) {
	t.Helper()
	channelRPMMu.Lock()
	oldLimits, oldUses, oldNow, oldWindow := channelRPMLimits, channelRPMUses, channelRPMNow, channelRPMWindow
	oldPaused, oldPause := channelRPMPausedUntil, channelRPMPauseAfter429
	channelRPMLimits, channelRPMUses, channelRPMNow, channelRPMWindow = limits, map[int][]time.Time{}, time.Now, window
	channelRPMPausedUntil = map[int]time.Time{}
	channelRPMMu.Unlock()
	t.Cleanup(func() {
		channelRPMMu.Lock()
		channelRPMLimits, channelRPMUses, channelRPMNow, channelRPMWindow = oldLimits, oldUses, oldNow, oldWindow
		channelRPMPausedUntil, channelRPMPauseAfter429 = oldPaused, oldPause
		channelRPMMu.Unlock()
	})
}

func TestChannelRPMLimitFromSettings(t *testing.T) {
	useRealRPMClock(t, time.Minute, map[int]int{})
	ch := &Channel{Id: 25, OtherSettings: `{"rpm_limit":7}`}
	setChannelRPMLimit(ch.Id, ch.GetOtherSettings().RPMLimit)
	if got := ChannelRPMLimit(25); got != 7 {
		t.Fatalf("ChannelRPMLimit = %d, want 7 from channel settings", got)
	}
	setChannelRPMLimit(25, 0)
	if got := ChannelRPMLimit(25); got != 0 {
		t.Fatalf("clearing rpm_limit left %d", got)
	}
}

func TestWaitChannelRPMSlotQueuesUntilWindowSlides(t *testing.T) {
	window := 150 * time.Millisecond
	useRealRPMClock(t, window, map[int]int{25: 2})
	ctx := context.Background()
	deadline := time.Now().Add(5 * time.Second)
	start := time.Now()
	for i := 0; i < 2; i++ {
		if err := WaitChannelRPMSlot(ctx, 25, deadline); err != nil {
			t.Fatalf("slot %d: %v", i, err)
		}
	}
	if time.Since(start) > window/2 {
		t.Fatal("requests under the cap were delayed")
	}
	if err := WaitChannelRPMSlot(ctx, 25, deadline); err != nil {
		t.Fatalf("queued request failed instead of waiting: %v", err)
	}
	if waited := time.Since(start); waited < window-10*time.Millisecond {
		t.Fatalf("3rd request sent after %v, want it queued for about %v", waited, window)
	}
	// Uncapped channels never wait.
	if err := WaitChannelRPMSlot(ctx, 26, time.Now()); err != nil {
		t.Fatalf("uncapped channel: %v", err)
	}
}

func TestWaitChannelRPMSlotStopsOnCancelAndDeadline(t *testing.T) {
	useRealRPMClock(t, time.Minute, map[int]int{25: 1})
	if err := WaitChannelRPMSlot(context.Background(), 25, time.Now().Add(time.Second)); err != nil {
		t.Fatal(err)
	}
	if err := WaitChannelRPMSlot(context.Background(), 25, time.Now().Add(30*time.Millisecond)); !errors.Is(err, ErrChannelRPMWaitTimeout) {
		t.Fatalf("deadline: got %v, want ErrChannelRPMWaitTimeout", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(20 * time.Millisecond); cancel() }()
	if err := WaitChannelRPMSlot(ctx, 25, time.Now().Add(5*time.Second)); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: got %v, want context.Canceled", err)
	}
}

func TestPauseAfterRateLimitHoldsCappedChannel(t *testing.T) {
	useRealRPMClock(t, time.Minute, map[int]int{25: 30})
	channelRPMPauseAfter429 = 120 * time.Millisecond
	PauseChannelAfterRateLimit(25)
	PauseChannelAfterRateLimit(26) // uncapped: no pause
	start := time.Now()
	if err := WaitChannelRPMSlot(context.Background(), 25, time.Now().Add(5*time.Second)); err != nil {
		t.Fatal(err)
	}
	if waited := time.Since(start); waited < 100*time.Millisecond {
		t.Fatalf("request sent %v after a 429, want it held for the pause", waited)
	}
	start = time.Now()
	if err := WaitChannelRPMSlot(context.Background(), 26, time.Now().Add(time.Second)); err != nil || time.Since(start) > 50*time.Millisecond {
		t.Fatalf("uncapped channel paused: err=%v waited=%v", err, time.Since(start))
	}
}
