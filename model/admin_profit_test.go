package model

import (
	"encoding/json"
	"math"
	"testing"
	"time"
)

func seedProfitFixtures(t *testing.T) {
	t.Helper()
	db := setupAdminTopUpListDB(t)
	if err := db.AutoMigrate(&User{}, &Log{}, &Channel{}); err != nil {
		t.Fatal(err)
	}
	profitDayCache.Lock()
	profitDayCache.days = make(map[string]profitDay)
	profitDayCache.Unlock()

	// User 7 paid 1,040,000 VND and has had 1,300 credits (25M quota): 800 VND
	// per credit. User 8 never paid. User 1 resells keys.
	users := []User{
		{Id: 1, Username: "root", AffCode: "a1"},
		{Id: 7, Username: "paid", AffCode: "a7", Quota: 5_000_000, UsedQuota: 20_000_000},
		{Id: 8, Username: "free", AffCode: "a8", Quota: 500_000},
	}
	if err := db.Create(&users).Error; err != nil {
		t.Fatal(err)
	}
	topUps := []TopUp{
		{UserId: 7, Money: 1_040_000, TradeNo: "t1", Status: "success"},
		{UserId: 7, Money: 5_000_000, TradeNo: "t2", Status: "pending"},
		{UserId: 8, Money: 0, TradeNo: "t3", Status: "success"},
	}
	if err := db.Create(&topUps).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&[]Channel{{Id: 26, Name: "Claude-kiro-token"}, {Id: 29, Name: "Claude-11860"}}).Error; err != nil {
		t.Fatal(err)
	}

	at := func(day, hour int) int64 {
		month := time.December
		if day > 2 {
			month = time.November
		}
		return time.Date(2026, month, day, hour, 0, 0, 0, profitLocation).Unix()
	}
	other := func(cacheRead, cacheWrite int, upstream string) string {
		data, _ := json.Marshal(map[string]any{"cache_tokens": cacheRead, "cache_creation_tokens": cacheWrite, "upstream_model_name": upstream})
		return string(data)
	}
	logs := []Log{
		// Site customer who paid, Kiro token: all tokens at 400 VND per 1M.
		{UserId: 7, CreatedAt: at(2, 10), ChannelId: 26, ModelName: "claude-opus-5-5", Quota: 1_000_000,
			PromptTokens: 1_000_000, CompletionTokens: 500_000, Other: other(200_000, 300_000, "claude-opus-5.5")},
		// Site customer who never paid, 9router: no revenue, no cost.
		{UserId: 8, CreatedAt: at(2, 10), ChannelId: 10, ModelName: "gpt-6-luna", Quota: 500_000, PromptTokens: 10},
		// vilao: own token price with no minimum per request, 20% fee; Kiro credit by upstream model.
		{UserId: 1, TokenName: "vilao", CreatedAt: at(2, 10), ChannelId: 25, ModelName: "claude-sonnet-5-5", Quota: 10_000,
			PromptTokens: 1000, CompletionTokens: 100, Other: other(0, 0, "claude-sonnet-5.5")},
		// ckey has no own price for sonnet: face value. XPiki at sonnet-5 rates,
		// floored per request.
		{UserId: 1, TokenName: "ckey", CreatedAt: at(2, 10), ChannelId: 29, ModelName: "claude-sonnet-5-5", Quota: 20_000,
			PromptTokens: 10_001, CompletionTokens: 1000, Other: other(3, 0, "claude-sonnet-5")},
		// Admin test key: cost only. A model without an XPiki rate: unknown cost.
		{UserId: 1, TokenName: "test", CreatedAt: at(2, 10), ChannelId: 29, ModelName: "claude-unpriced-test", Quota: 9_000, PromptTokens: 50},
		// funpay at face value; Kiro haiku coefficient changed on 2026-12-01.
		{UserId: 1, TokenName: "funpay", CreatedAt: at(30, 10), ChannelId: 25, ModelName: "claude-haiku-5-5", Quota: 100_000, PromptTokens: 1_000_000},
		{UserId: 1, TokenName: "funpay", CreatedAt: at(2, 10), ChannelId: 25, ModelName: "claude-haiku-5-5", Quota: 100_000, PromptTokens: 1_000_000},
		// ckey's own opus price, in the afternoon.
		{UserId: 1, TokenName: "ckey", CreatedAt: at(2, 13), ChannelId: 26, ModelName: "claude-opus-5-5", Quota: 90_000,
			PromptTokens: 1_000_000, CompletionTokens: 1_000_000},
		// Unknown channel: unknown cost, never 0.
		{UserId: 7, CreatedAt: at(2, 13), ChannelId: 99, ModelName: "claude-opus-5-5", Quota: 1_000_000, PromptTokens: 5},
		// Errors are not revenue.
		{UserId: 7, CreatedAt: at(2, 10), Type: LogTypeError, ChannelId: 26, ModelName: "claude-opus-5-5", Quota: 1_000_000},
	}
	for i := range logs {
		if logs[i].Type == 0 {
			logs[i].Type = LogTypeConsume
		}
	}
	if err := db.Create(&logs).Error; err != nil {
		t.Fatal(err)
	}
}

func findProfitRow(t *testing.T, report *ProfitReport, day, source string, channel int, model string) ProfitRow {
	t.Helper()
	for _, row := range report.Rows {
		if row.Day == day && row.Source == source && row.ChannelID == channel && row.Model == model {
			return row
		}
	}
	t.Fatalf("no row %s %s %d %s in %+v", day, source, channel, model, report.Rows)
	return ProfitRow{}
}

func assertProfitRow(t *testing.T, row ProfitRow, requests int64, revenue, fee float64, cost *float64) {
	t.Helper()
	near := func(a, b float64) bool { return math.Abs(a-b) < 0.006 }
	if row.Requests != requests || !near(row.RevenueVND, revenue) || !near(row.PlatformFeeVND, fee) {
		t.Fatalf("%s/%d/%s: got requests %d revenue %v fee %v, want %d %v %v",
			row.Source, row.ChannelID, row.Model, row.Requests, row.RevenueVND, row.PlatformFeeVND, requests, revenue, fee)
	}
	if (cost == nil) != (row.BaseCostVND == nil) || (cost != nil && !near(*cost, *row.BaseCostVND)) {
		t.Fatalf("%s/%d/%s: cost %v, want %v", row.Source, row.ChannelID, row.Model, row.BaseCostVND, cost)
	}
}

func vnd(value float64) *float64 { return &value }

func TestProfitReportAppliesEachRule(t *testing.T) {
	seedProfitFixtures(t)
	start := time.Date(2026, time.November, 30, 0, 0, 0, 0, profitLocation).Unix()
	end := time.Date(2026, time.December, 3, 0, 0, 0, 0, profitLocation).Unix() - 1
	now := time.Date(2026, time.December, 5, 0, 0, 0, 0, profitLocation)

	report, err := getProfitReport(start, end, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(report.Rows) != 9 {
		t.Fatalf("rows = %d: %+v", len(report.Rows), report.Rows)
	}
	day := "2026-12-02"
	// 52 credits x 800 VND paid per credit; 2M tokens x 400 VND/1M.
	row := findProfitRow(t, report, day, ProfitSourceSite, 26, "claude-opus-5-5")
	assertProfitRow(t, row, 1, 41_600, 0, vnd(800))
	if row.ChannelName != "Claude-kiro-token" {
		t.Fatalf("channel name = %q", row.ChannelName)
	}
	assertProfitRow(t, findProfitRow(t, report, day, ProfitSourceSite, 10, "gpt-6-luna"), 1, 0, 0, vnd(0))
	// (1000 x 5.811 + 100 x 53.934 x 5.811) / 1M credits x 40 VND.
	assertProfitRow(t, findProfitRow(t, report, day, ProfitSourceVilao, 25, "claude-sonnet-5-5"), 1, 1.5, 0.3, vnd(1.49))
	// floor(10001 x 0.09 + 1000 x 0.45 + 3 x 0.045) = 1350 credits x 4 x 130 / 150,000.
	assertProfitRow(t, findProfitRow(t, report, day, ProfitSourceCkey, 29, "claude-sonnet-5-5"), 1, 1040, 0, vnd(4.68))
	assertProfitRow(t, findProfitRow(t, report, day, ProfitSourceCkey, 26, "claude-opus-5-5"), 1, 9000, 0, vnd(800))
	assertProfitRow(t, findProfitRow(t, report, day, ProfitSourceInternal, 29, "claude-unpriced-test"), 1, 0, 0, nil)
	assertProfitRow(t, findProfitRow(t, report, "2026-11-30", ProfitSourceFunpay, 25, "claude-haiku-5-5"), 1, 5200, 0, vnd(86.8))
	assertProfitRow(t, findProfitRow(t, report, day, ProfitSourceFunpay, 25, "claude-haiku-5-5"), 1, 5200, 0, vnd(71.52))
	assertProfitRow(t, findProfitRow(t, report, day, ProfitSourceSite, 99, "claude-opus-5-5"), 1, 41_600, 0, nil)

	// Finished days now come from the cache with the same result.
	profitDayCache.Lock()
	cachedDays := len(profitDayCache.days)
	profitDayCache.Unlock()
	if cachedDays != 3 {
		t.Fatalf("cached days = %d", cachedDays)
	}
	again, err := getProfitReport(start, end, now)
	if err != nil {
		t.Fatal(err)
	}
	first, _ := json.Marshal(report)
	second, _ := json.Marshal(again)
	if string(first) != string(second) {
		t.Fatalf("cached report differs:\n%s\n%s", first, second)
	}

	// Part of a cached day is read from the logs, not from the cache.
	afternoon, err := getProfitReport(time.Date(2026, time.December, 2, 12, 0, 0, 0, profitLocation).Unix(), end, now)
	if err != nil {
		t.Fatal(err)
	}
	if len(afternoon.Rows) != 2 {
		t.Fatalf("afternoon rows = %+v", afternoon.Rows)
	}
	assertProfitRow(t, findProfitRow(t, afternoon, day, ProfitSourceCkey, 26, "claude-opus-5-5"), 1, 9000, 0, vnd(800))
}

func TestProfitReportDoesNotCacheUnfinishedDays(t *testing.T) {
	seedProfitFixtures(t)
	start := time.Date(2026, time.December, 2, 0, 0, 0, 0, profitLocation).Unix()
	end := time.Date(2026, time.December, 3, 0, 0, 0, 0, profitLocation).Unix() - 1
	// Ten minutes after midnight: late logs of 02/12 may still be written.
	now := time.Date(2026, time.December, 3, 0, 10, 0, 0, profitLocation)
	if _, err := getProfitReport(start, end, now); err != nil {
		t.Fatal(err)
	}
	profitDayCache.Lock()
	defer profitDayCache.Unlock()
	if len(profitDayCache.days) != 0 {
		t.Fatalf("cached %v", profitDayCache.days)
	}
}

func TestProfitXPikiCostFloorsPerRequest(t *testing.T) {
	// 3 x 0.15 + 0 = 0.45 credits floors to 0: XPiki bills nothing.
	cost, ok := profitBaseCost(profitUsage{channelID: 29, model: "claude-opus-5-5", prompt: 3})
	if !ok || cost != 0 {
		t.Fatalf("cost = %v %v", cost, ok)
	}
	// The deleted channel 28 used the same key type.
	cost, ok = profitBaseCost(profitUsage{channelID: 28, model: "claude-opus-5-5", prompt: 1000, completion: 1000})
	if !ok || math.Abs(cost-900*4*130/150000.0) > 1e-9 {
		t.Fatalf("cost = %v %v", cost, ok)
	}
}

func TestProfitXPikiCostMatchesProviderReceipts(t *testing.T) {
	// XPiki key-status logs for test requests sent on 2026-12-11 (credit_cost
	// already includes the x4 multiplier).
	receipts := []struct {
		model              string
		prompt, completion int64
		credits            int64
	}{
		{"claude-sonnet-5", 3929, 5, 1420},
		{"claude-opus-5-5", 4220, 5, 2544},
		{"claude-haiku-4-5", 3934, 5, 632},
		{"claude-fable-5-1", 4218, 5, 5088},
		{"claude-haiku-5-5", 4218, 5, 676},
		{"claude-opus-5", 4212, 5, 2540},
		{"claude-fable-5", 3931, 5, 4744},
		{"claude-opus-4-8", 3939, 5, 2376},
	}
	for _, r := range receipts {
		cost, ok := profitBaseCost(profitUsage{channelID: 29, model: r.model, prompt: r.prompt, completion: r.completion})
		want := float64(r.credits) * 130 / 150000
		if !ok || math.Abs(cost-want) > 1e-9 {
			t.Errorf("%s: cost = %v %v, want %v", r.model, cost, ok, want)
		}
	}
}

func TestProfitKiroCostMatchesProviderReceipts(t *testing.T) {
	// Kiro /api/pub/quota logs for test requests sent on 2026-12-11.
	day := "2026-12-11"
	credit := []struct {
		model                 string
		prompt, completion    int64
		cacheRead, cacheWrite int64
		credits               float64
	}{
		{"claude-sonnet-5-5", 18, 4, 0, 0, 0.0013582544092},
		{"claude-sonnet-5-5", 4, 4, 0, 7681, 0.045911570159},
		{"claude-sonnet-5-5", 7, 7, 0, 35482, 0.2084222293166},
		{"claude-sonnet-5-5", 7, 7, 35482, 0, 0.2084222293166},
		{"claude-haiku-5-5", 4, 4, 0, 7681, 0.014126636972},
		{"claude-opus-5-5", 4, 4, 7681, 0, 0.07063318486},
		{"claude-sonnet-5", 2, 4, 0, 7681, 0.071400365384},
		{"claude-opus-5", 2, 32, 0, 7681, 0.11303215782},
	}
	for _, r := range credit {
		cost, ok := profitBaseCost(profitUsage{day: day, channelID: 25, model: r.model, prompt: r.prompt,
			completion: r.completion, cacheRead: r.cacheRead, cacheWrite: r.cacheWrite})
		want := r.credits * 40
		if !ok || math.Abs(cost/want-1) > 0.001 {
			t.Errorf("Kiro credit %s: cost = %v %v, want %v", r.model, cost, ok, want)
		}
	}
	// Kiro token bills total_tokens at 400 VND per 1M.
	cost, ok := profitBaseCost(profitUsage{day: day, channelID: 26, model: "claude-opus-5-5", prompt: 4, completion: 143, cacheWrite: 7681})
	if !ok || math.Abs(cost-7828*400/1e6) > 1e-9 {
		t.Errorf("Kiro token: cost = %v %v", cost, ok)
	}
}
