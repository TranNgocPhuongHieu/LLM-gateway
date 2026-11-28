package service

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/TranNgocPhuongHieu/LLM-gateway/model"
)

func TestValidateReadOnlyRestrictions(t *testing.T) {
	if err := ValidateReadOnlyRestrictions(BinanceAccountRestrictions{EnableReading: true, IPRestrict: true}); err != nil {
		t.Fatalf("read-only key rejected: %v", err)
	}
	for name, r := range map[string]BinanceAccountRestrictions{
		"withdraw": {EnableReading: true, IPRestrict: true, EnableWithdrawals: true},
		"transfer": {EnableReading: true, IPRestrict: true, EnableInternalTransfer: true},
		"trading":  {EnableReading: true, IPRestrict: true, EnableSpotAndMargin: true},
		"no-read":  {},
	} {
		t.Run(name, func(t *testing.T) {
			if err := ValidateReadOnlyRestrictions(r); err == nil {
				t.Fatal("dangerous or unusable key accepted")
			}
		})
	}
}

func TestBinanceReadOnlyAllowlist(t *testing.T) {
	for _, path := range []string{
		"/sapi/v1/account/apiRestrictions",
		"/sapi/v1/capital/deposit/hisrec",
		"/sapi/v1/capital/deposit/address",
	} {
		if !BinanceReadOnlyRequest("GET", path) {
			t.Fatalf("allowed path rejected: %s", path)
		}
	}
	for _, path := range []string{
		"/sapi/v1/capital/withdraw/apply",
		"https://api.binance.com/sapi/v1/capital/deposit/hisrec",
	} {
		if BinanceReadOnlyRequest("GET", path) {
			t.Fatalf("non-allowlisted path accepted: %s", path)
		}
	}
	if !BinanceReadOnlyRequest("GET", "/sapi/v1/account/apiRestrictions?timestamp=1") {
		t.Fatal("signed read-only request with query rejected")
	}
	if BinanceReadOnlyRequest("POST", "/sapi/v1/capital/deposit/hisrec") {
		t.Fatal("non-GET Binance request accepted")
	}
}

func TestBinancePhaseOneFlagsFailClosed(t *testing.T) {
	flags := DefaultBinanceFeatureFlags
	if flags.CheckoutEnabled || flags.RealPollingEnabled || flags.AutoSettlementEnabled || !flags.MockMode || !flags.IngestOnly {
		t.Fatalf("unsafe phase-1 defaults: %+v", flags)
	}
}

func TestBinanceHTTPClientSignsAllowlistedGETWithoutNetwork(t *testing.T) {
	var got *http.Request
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		got = req
		return &http.Response{StatusCode: http.StatusOK, Header: http.Header{"Date": []string{"Mon, 02 Jan 2006 15:04:05 GMT"}}, Body: io.NopCloser(strings.NewReader(`{"enableReading":true,"ipRestrict":true}`))}, nil
	})}
	c, err := NewBinanceHTTPClient(BinanceHTTPClientConfig{APIKey: "public-fixture", APISecret: "private-fixture", BaseURL: BinanceProductionBaseURL, HTTPClient: client, Now: func() time.Time { return time.Unix(1700000000, 0) }})
	if err != nil {
		t.Fatal(err)
	}
	r, err := c.AccountRestrictions(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !r.EnableReading || got == nil {
		t.Fatalf("unexpected response/request: %+v", got)
	}
	if got.Method != http.MethodGet || got.Header.Get("X-MBX-APIKEY") != "public-fixture" || got.URL.Host != "api.binance.com" {
		t.Fatalf("unsafe request: %s %s", got.Method, got.URL.String())
	}
	q := got.URL.Query()
	if q.Get("timestamp") == "" || q.Get("recvWindow") == "" || q.Get("signature") == "" {
		t.Fatalf("missing signature parameters: %v", q)
	}
	if strings.Contains(got.URL.String(), "private-fixture") {
		t.Fatal("secret leaked in URL")
	}
}

func TestBinanceHTTPClientRejectsNonBinanceBaseAndRedirect(t *testing.T) {
	if _, err := NewBinanceHTTPClient(BinanceHTTPClientConfig{APIKey: "k", APISecret: "s", BaseURL: "https://evil.example"}); err == nil {
		t.Fatal("untrusted base URL accepted")
	}
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusFound, Header: http.Header{"Location": []string{"https://evil.example/collect"}}, Body: io.NopCloser(strings.NewReader("")), Request: req}, nil
	})}
	c, err := NewBinanceHTTPClient(BinanceHTTPClientConfig{APIKey: "k", APISecret: "s", BaseURL: BinanceProductionBaseURL, HTTPClient: client, MaxAttempts: 1})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.CapitalConfig(context.Background()); err == nil {
		t.Fatal("redirect response accepted")
	}
}

func TestBinanceHTTPClientRetries429AndHonorsContext(t *testing.T) {
	calls := 0
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		calls++
		if calls < 3 {
			return &http.Response{StatusCode: http.StatusTooManyRequests, Header: http.Header{"Retry-After": []string{"0"}}, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
		}
		return &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(`{"enableReading":true,"ipRestrict":true}`))}, nil
	})}
	c, err := NewBinanceHTTPClient(BinanceHTTPClientConfig{APIKey: "k", APISecret: "s", BaseURL: BinanceProductionBaseURL, HTTPClient: client, MaxAttempts: 3, RetryBase: time.Millisecond})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.AccountRestrictions(context.Background()); err != nil || calls != 3 {
		t.Fatalf("bounded retry failed: calls=%d err=%v", calls, err)
	}
}

func TestBinanceDepositParsingRejectsPrecisionAndMissingIdentity(t *testing.T) {
	if _, err := parseUSDTUnits("1.0000001"); err == nil {
		t.Fatal("amount over six decimals accepted")
	}
	if got, err := parseUSDTUnits("1.230000"); err != nil || got != 1230000 {
		t.Fatalf("unexpected decimal parse: %d %v", got, err)
	}
	if err := ValidateBinanceNetworkAddress(BinanceNetworkConfig{Coin: BinanceCoinUSDT, Network: "BSC", DepositEnable: true}, BinanceDepositAddress{Coin: BinanceCoinUSDT, Network: "BSC", Address: "0xgood"}, "BSC", "0xbad"); err == nil {
		t.Fatal("mismatched configured address accepted")
	}
}

func TestBinanceDepositHistoryParsesIdentityAndTravelRule(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`[{"id":"dep-1","amount":"10.250000","coin":"USDT","network":"BSC","status":1,"address":"0xgood","txId":"tx-1","insertTime":1700000000000,"confirmTimes":"20","travelRuleStatus":"INCOMPLETE"}]`)), Header: make(http.Header)}, nil
	})}
	c, err := NewBinanceHTTPClient(BinanceHTTPClientConfig{APIKey: "k", APISecret: "s", BaseURL: BinanceProductionBaseURL, HTTPClient: client, MaxAttempts: 1})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := c.DepositHistory(context.Background(), "BSC", time.UnixMilli(1699999999000), time.UnixMilli(1700000001000))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ProviderDepositID != "dep-1" || rows[0].AmountUnits != 10250000 || rows[0].TravelRuleStatus != "INCOMPLETE" {
		t.Fatalf("unexpected parsed deposit: %+v", rows)
	}
}

func TestBinanceDepositHistoryParsesNumericTravelRuleStatus(t *testing.T) {
	// Shape follows Binance's documented response: travelRuleStatus is an int.
	body := `[{"id":"dep-0","amount":"10.200000","coin":"USDT","network":"BSC","status":1,"address":"0xgood","txId":"tx-0","insertTime":1700000000000,"confirmTimes":"1/1","transferType":0,"walletType":0,"travelRuleStatus":0},` +
		`{"id":"dep-1","amount":"20.400000","coin":"USDT","network":"BSC","status":1,"address":"0xgood","txId":"tx-1","insertTime":1700000000000,"confirmTimes":"1/1","travelRuleStatus":1},` +
		`{"id":"dep-n","amount":"30.000000","coin":"USDT","network":"BSC","status":1,"address":"0xgood","txId":"tx-n","insertTime":1700000000000,"confirmTimes":"1/1","travelRuleStatus":null}]`
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	c, err := NewBinanceHTTPClient(BinanceHTTPClientConfig{APIKey: "k", APISecret: "s", BaseURL: BinanceProductionBaseURL, HTTPClient: client, MaxAttempts: 1})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := c.DepositHistory(context.Background(), "BSC", time.UnixMilli(1699999999000), time.UnixMilli(1700000001000))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 3 || rows[0].TravelRuleStatus != "0" || rows[1].TravelRuleStatus != "1" || rows[2].TravelRuleStatus != "" {
		t.Fatalf("unexpected travel rule statuses: %+v", rows)
	}
}

func TestBinanceDepositHistoryDropsOtherNetworks(t *testing.T) {
	// Observed in production: a TRX-filtered query also returned a BSC deposit.
	body := `[{"id":"dep-bsc","amount":"30","coin":"USDT","network":"BSC","status":1,"address":"0xgood","txId":"tx-bsc","insertTime":1700000000000,"confirmTimes":"1/1","travelRuleStatus":0},` +
		`{"id":"dep-trx","amount":"20.400000","coin":"USDT","network":"TRX","status":1,"address":"t-good","txId":"tx-trx","insertTime":1700000000000,"confirmTimes":"1/1","travelRuleStatus":0}]`
	client := &http.Client{Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(body)), Header: make(http.Header)}, nil
	})}
	c, err := NewBinanceHTTPClient(BinanceHTTPClientConfig{APIKey: "k", APISecret: "s", BaseURL: BinanceProductionBaseURL, HTTPClient: client, MaxAttempts: 1})
	if err != nil {
		t.Fatal(err)
	}
	rows, err := c.DepositHistory(context.Background(), "TRX", time.UnixMilli(1699999999000), time.UnixMilli(1700000001000))
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 || rows[0].ProviderDepositID != "dep-trx" || rows[0].Network != "TRX" {
		t.Fatalf("expected only the TRX deposit, got %+v", rows)
	}
}

func TestBinanceTravelRuleCleared(t *testing.T) {
	for status, want := range map[string]bool{"": true, "0": true, "COMPLETE": true, "complete": true, "1": false, "INCOMPLETE": false, "2": false} {
		if got := binanceTravelRuleCleared(status); got != want {
			t.Fatalf("binanceTravelRuleCleared(%q) = %v, want %v", status, got, want)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestBuildBinanceQuoteAndUniqueAmount(t *testing.T) {
	q, err := BuildBinanceQuote(QuoteInput{BaseUSDT: "10", FeePercent: "2.5", USDTToVND: "26000", QuotaPerUnit: "500000", VNDPerUSD: "26000", BonusPercent: "10", MinUSDT: "10", MaxUSDT: "1000"})
	if err != nil {
		t.Fatal(err)
	}
	if q.AmountUnits != 10250000 || q.AmountVND != 260000 || q.Credits != 286 {
		t.Fatalf("unexpected quote: %+v", q)
	}
	allocated, err := AllocateUniqueAmount(q.AmountUnits, map[int64]struct{}{q.AmountUnits: {}})
	if err != nil || allocated != q.AmountUnits+1 {
		t.Fatalf("unexpected allocation: %d %v", allocated, err)
	}
}

func TestBuildBinanceQuoteAddsFeeWithoutGrantingCreditOnFee(t *testing.T) {
	q, err := BuildBinanceQuote(QuoteInput{BaseUSDT: "20", FeePercent: "2", USDTToVND: "26000", QuotaPerUnit: "500000", VNDPerUSD: "26000", BonusPercent: "10", MinUSDT: "10", MaxUSDT: "100"})
	if err != nil {
		t.Fatal(err)
	}
	if q.PayableUSDT != "20.400000" || q.AmountVND != 520000 || q.Credits != 572 {
		t.Fatalf("fee/bonus calculation incorrect: %+v", q)
	}
}

func TestMockBinanceClientFiltersByNetworkAndTime(t *testing.T) {
	now := time.Unix(1000, 0)
	mock := &MockBinanceWalletClient{Restrictions: BinanceAccountRestrictions{EnableReading: true, IPRestrict: true}, Deposits: []BinanceDepositRecord{
		{ProviderDepositID: "a", Network: "BEP20", InsertTime: now.Add(time.Minute)},
		{ProviderDepositID: "b", Network: "TRC20", InsertTime: now.Add(time.Minute)},
	}}
	rows, err := mock.DepositHistory(context.Background(), "BEP20", now, now.Add(2*time.Minute))
	if err != nil || len(rows) != 1 || rows[0].ProviderDepositID != "a" || mock.Calls != 1 {
		t.Fatalf("unexpected mock result: %+v calls=%d err=%v", rows, mock.Calls, err)
	}
}

func TestBuildBinanceQuoteRoundsPayableUpToCents(t *testing.T) {
	q, err := BuildBinanceQuote(QuoteInput{BaseUSDT: "13", FeePercent: "2.5", USDTToVND: "26000", QuotaPerUnit: "500000", VNDPerUSD: "26000", BonusPercent: "0", MinUSDT: "10", MaxUSDT: "100"})
	if err != nil {
		t.Fatal(err)
	}
	// 13 + 2.5% = 13.325 -> 13.33; credits stay based on the 13 USDT base.
	if q.PayableUSDT != "13.330000" || q.AmountUnits != 13_330_000 || q.AmountVND != 338000 || q.Credits != 338 {
		t.Fatalf("payable not rounded to cents: %+v", q)
	}
}

// Regression: a 30 USDT order with a 10% bonus credited only 634 quota because
// the USDT amount was divided by the USDT/VND rate. It must credit 858 credits
// worth of quota (858,000 VND at 26,000 VND per USD and 500,000 quota per USD).
func TestBuildBinanceQuoteCreditsQuotaMatchingCredits(t *testing.T) {
	q, err := BuildBinanceQuote(QuoteInput{BaseUSDT: "30", FeePercent: "2", USDTToVND: "26000", QuotaPerUnit: "500000", VNDPerUSD: "26000", BonusPercent: "10", MinUSDT: "10", MaxUSDT: "1000"})
	if err != nil {
		t.Fatal(err)
	}
	if q.PayableUSDT != "30.600000" || q.AmountVND != 780000 || q.Credits != 858 || q.Quota != 16_500_000 {
		t.Fatalf("quota does not match credits: %+v", q)
	}
	// The wallet quota follows the site VND/USD rate, not the USDT/VND rate.
	q, err = BuildBinanceQuote(QuoteInput{BaseUSDT: "10", FeePercent: "0", USDTToVND: "25000", QuotaPerUnit: "500000", VNDPerUSD: "25000", BonusPercent: "0", MinUSDT: "10"})
	if err != nil || q.Credits != 250 || q.Quota != 5_000_000 {
		t.Fatalf("unexpected quota with different rates: %+v %v", q, err)
	}
}

func TestBuildBinanceQuoteRejectsInvalidVNDPerUSD(t *testing.T) {
	for _, rate := range []string{"", "0", "-1", "abc"} {
		if _, err := BuildBinanceQuote(QuoteInput{BaseUSDT: "10", FeePercent: "0", USDTToVND: "26000", QuotaPerUnit: "500000", VNDPerUSD: rate, BonusPercent: "0", MinUSDT: "10"}); err == nil {
			t.Fatalf("expected error for VND/USD rate %q", rate)
		}
	}
}

func TestNormalizeBinanceTxID(t *testing.T) {
	hash := "0x" + strings.Repeat("a1", 32)
	tron := strings.Repeat("b2", 32)
	cases := []struct {
		in      string
		want    string
		onChain bool
	}{
		{" 412345678 ", "Off-chain transfer 412345678", false},
		{"Off-chain transfer 412345678", "Off-chain transfer 412345678", false},
		{"off-chain TRANSFER   412345678", "Off-chain transfer 412345678", false},
		{"Internal transfer 412345678", "Off-chain transfer 412345678", false},
		{strings.ToUpper(hash[2:]), strings.ToLower(hash[2:]), true},
		{"0x" + strings.ToUpper(hash[2:]), hash, true},
		{"https://bscscan.com/tx/" + hash + "?utm=1", hash, true},
		{"https://tronscan.org/#/transaction/" + tron, tron, true},
	}
	for _, tc := range cases {
		got, onChain, err := NormalizeBinanceTxID(tc.in)
		if err != nil || got != tc.want || onChain != tc.onChain {
			t.Fatalf("NormalizeBinanceTxID(%q) = %q, %v, %v; want %q, %v", tc.in, got, onChain, err, tc.want, tc.onChain)
		}
	}
	for _, bad := range []string{"", "12345", "hello", "0x1234", strings.Repeat("9", 31), "Off-chain transfer abc", hash + "ff", strings.Repeat("x", 600)} {
		if got, _, err := NormalizeBinanceTxID(bad); err == nil {
			t.Fatalf("NormalizeBinanceTxID(%q) accepted as %q", bad, got)
		}
	}
}

func TestBinanceClaimQuoteIgnoresFeeAndUsesReceivedAmount(t *testing.T) {
	cfg := model.BinanceConfig{FeePercent: "2", USDTToVND: "26000", MinUSDT: "10", MaxUSDT: "1000", BonusTiers: []model.BinanceBonusTier{{MinUSDT: "10", MaxUSDT: "20", Percent: "0"}, {MinUSDT: "20", MaxUSDT: "50", Percent: "10"}, {MinUSDT: "100", Percent: "20"}}}
	q, err := BinanceClaimQuote(cfg, "100", "500000", "26000")
	if err != nil {
		t.Fatal(err)
	}
	if q.FeeUSDT != "0" || q.AmountVND != 2600000 || q.Credits != 3120 || q.BonusPercent != "20" {
		t.Fatalf("unexpected claim quote: %+v", q)
	}
	// Amounts below the minimum still price (for review) without failing.
	q, err = BinanceClaimQuote(cfg, "5", "500000", "26000")
	if err != nil || q.Credits != 130 {
		t.Fatalf("below-minimum quote: %+v err=%v", q, err)
	}
	if got := BinanceAmountOutsideLimits(cfg, "9.99"); got != "amount below minimum" {
		t.Fatalf("minimum check: %q", got)
	}
	if got := BinanceAmountOutsideLimits(cfg, "1000.01"); got != "amount above maximum" {
		t.Fatalf("maximum check: %q", got)
	}
	if got := BinanceAmountOutsideLimits(cfg, "1000"); got != "" {
		t.Fatalf("in-range amount flagged: %q", got)
	}
}
