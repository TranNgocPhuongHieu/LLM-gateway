package perfmetrics

import "testing"

func TestSummarizeOverallWeightsByRequests(t *testing.T) {
	totals := map[string]counters{
		// A busy, healthy model and a tiny failing one: a per-model average
		// would report 50% success and 2.5 s latency.
		"busy": {requestCount: 1000, successCount: 990, totalLatencyMs: 4_000_000, ttftSumMs: 1_600_000, ttftCount: 800, outputTokens: 300_000, generationMs: 3_000_000},
		"tiny": {requestCount: 10, successCount: 1, totalLatencyMs: 10_000},
	}
	got := summarizeOverall(totals)
	want := SummaryOverall{RequestCount: 1010, SuccessRate: 98.12, AvgLatencyMs: 3970, AvgTtftMs: 2000, AvgTps: 100}
	if got != want {
		t.Fatalf("summarizeOverall = %+v, want %+v", got, want)
	}
}

func TestSummarizeOverallEmpty(t *testing.T) {
	if got := summarizeOverall(nil); got != (SummaryOverall{}) {
		t.Fatalf("summarizeOverall(nil) = %+v, want zero", got)
	}
}
