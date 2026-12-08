package service

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/TranNgocPhuongHieu/LLM-gateway/common"
	"github.com/TranNgocPhuongHieu/LLM-gateway/model"
	"github.com/TranNgocPhuongHieu/LLM-gateway/setting/operation_setting"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type idataRiverTransport func(*http.Request) (*http.Response, error)

func (f idataRiverTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type idataRiverMock struct {
	t            *testing.T
	mu           sync.Mutex
	adds, pays   int
	status       string
	method       string
	price        string
	payAmount    string
	receipt      string
	createFailed bool
	quantity     int // expected order/add quantity; 0 means 5
	projectType  string
	stock        string
	globalPrice  bool // live setup: one global fixed pricing, SKU pricingScope global
	unitPrice    string
	catalogCalls int
	onAdd        func() // runs before order/add answers, e.g. a client disconnect
}

func (m *idataRiverMock) handle(r *http.Request) (*http.Response, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if r.URL.Host != "open.idatariver.com" || r.URL.Scheme != "https" ||
		r.Header.Get("Authorization") != "Bearer fixture-only" {
		m.t.Error("unexpected upstream request")
		return nil, errors.New("unexpected upstream request")
	}
	var out string
	switch r.Method + " " + r.URL.Path {
	case "POST /mapi/order/add":
		m.adds++
		if m.onAdd != nil {
			m.onAdd()
		}
		if m.createFailed {
			return nil, errors.New("fixture ambiguous timeout")
		}
		var body struct {
			OrderInfo struct {
				Quantity    int    `json:"quantity"`
				ContactInfo string `json:"contactInfo"`
			} `json:"orderInfo"`
			ProjectID string `json:"projectId"`
			SKUID     string `json:"skuId"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.ProjectID != "project" || body.SKUID != "sku" ||
			body.OrderInfo.Quantity != max(m.quantity, 5) || !strings.HasPrefix(body.OrderInfo.ContactInfo, "IDR_") {
			m.t.Error("incorrect SKU quantity request")
		}
		out = `{"orderId":"provider-order"}`
	case "GET /mapi/order/info":
		if r.URL.Query().Get("id") != "provider-order" {
			m.t.Error("verification queried a different order")
		}
		out = `{"id":"provider-order","merchant":"merchant","projectType":"` + m.projectType + `","project":{"id":"project"},"sku":{"id":"sku"},"quantity":5,"price":` + m.price +
			`,"status":"` + m.status + `","paymentFeeCovered":false,"mPayments":[{"enabled":true,"isPlatform":true,"method":"` + m.method + `","ratioRange":"6.0%"}]}`
	case "POST /mapi/order/pay":
		m.pays++
		var body map[string]string
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["id"] != "provider-order" || body["method"] != m.method ||
			body["callbackUrl"] != "https://wallet.example"+IDataRiverWebhookPath ||
			!strings.HasPrefix(body["redirectUrl"], "https://wallet.example/wallet/?idatariver_order=IDR_") {
			m.t.Error("incorrect checkout fields")
		}
		out = `{"payUrl":"https://checkout.example/order","payCurrency":"CNY","amount":` + m.payAmount + `}`
	case "GET /mapi/project/sku/detail":
		m.catalogCalls++
		if r.URL.Query().Get("id") != "sku" {
			m.t.Error("catalog queried a different SKU")
		}
		// Shape of a live MANUAL SKU: no itemType, stock returned even when hidden.
		out = `{"id":"sku","project":"project","status":"ONLINE","sold":0,"stock":` + m.stock + `,"hiddenStock":true,"order":{"maxQuantity":` + m.stock + `,"quantity":1}}`
	case "GET /mapi/project/detail":
		if r.URL.Query().Get("id") != "project" {
			m.t.Error("catalog queried a different project")
		}
		if m.globalPrice {
			out = `{"id":"project","type":"` + m.projectType + `","skus":[{"id":"sku","pricingScope":"global"}],"pricings":[` +
				`{"status":"ONLINE","scope":"global","policy":"fixed","price":` + m.unitPrice + `,"scopeItems":null}]}`
			break
		}
		out = `{"id":"project","type":"` + m.projectType + `","skus":[{"id":"sku","pricingScope":"specific"},{"id":"other","pricingScope":"specific"}],"pricings":[` +
			`{"status":"ONLINE","scope":"specific","policy":"fixed","price":9.99,"scopeItems":["other"]},` +
			`{"status":"OFFLINE","scope":"specific","policy":"fixed","price":1.50,"scopeItems":["sku"]},` +
			`{"status":"ONLINE","scope":"specific","policy":"fixed","price":` + m.unitPrice + `,"scopeItems":["sku"]}]}`
	case "GET /mapi/order/list":
		if r.URL.Query().Get("status") != "DONE" || r.URL.Query().Get("page") != "1" {
			m.t.Error("expected bounded paid-order list")
		}
		out = `{"hasMore":false,"items":[` + m.receipt + `]}`
	default:
		m.t.Error("unexpected mock path")
		return nil, errors.New("unexpected mock path")
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"code":0,"result":` + out + `}`))}, nil
}

const fixtureReceipt = `{"id":"provider-order","status":"DONE","quantity":"5","price":"5.20","payMethod":"alipay","payTo":"platform","paymentFeeCovered":false,"platformFee":"0.16","paymentFee":"0.32","profit":"5.04","payCurrency":"CNY","amount":"39.63"}`

func setupIDataRiverMock(t *testing.T) (IDataRiver, *idataRiverMock, int) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	oldDB, oldLog, oldRedis := model.DB, model.LOG_DB, common.RedisEnabled
	oldMain, oldLogType := common.MainDatabaseType(), common.LogDatabaseType()
	payment := operation_setting.GetPaymentSetting()
	oldPayment := *payment
	model.DB, model.LOG_DB, common.RedisEnabled = db, db, false
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	payment.ComplianceConfirmed, payment.ComplianceTermsVersion = true, operation_setting.CurrentComplianceTermsVersion
	t.Cleanup(func() {
		*payment = oldPayment
		model.DB, model.LOG_DB, common.RedisEnabled = oldDB, oldLog, oldRedis
		common.SetDatabaseTypes(oldMain, oldLogType)
		_ = conn.Close()
	})
	if err := db.AutoMigrate(&model.User{}, &model.TopUp{}, &model.IDataRiverPayment{}, &model.Log{}, &model.Option{}); err != nil {
		t.Fatal(err)
	}
	u := model.User{Username: "idatariver-fixture", Quota: 17}
	if err := db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	mock := &idataRiverMock{t: t, status: "NEW", method: "alipay", price: "5.20", payAmount: "39.63", receipt: fixtureReceipt,
		projectType: "MANUAL", stock: "10000", unitPrice: "1.04"}
	resetIDataRiverCatalogCache()
	t.Cleanup(resetIDataRiverCatalogCache)
	p := IDataRiver{merchant: "merchant", project: "project", sku: "sku", publicURL: "https://wallet.example",
		secret: "fixture-only", minUSD: 1, maxUSD: 225, enabled: true, client: &http.Client{Timeout: time.Second, Transport: idataRiverTransport(mock.handle)}}
	return p, mock, u.Id
}

func createIDataRiverFixture(t *testing.T, p IDataRiver, userID int, method string) model.IDataRiverPayment {
	t.Helper()
	row, err := p.CreateCheckout(t.Context(), userID, method, "fixture-request-001", 5)
	if err != nil {
		t.Fatal(err)
	}
	return row
}

func makeIDataRiverDue(t *testing.T, row model.IDataRiverPayment) {
	t.Helper()
	if err := model.DB.Model(&row).Update("next_check_at", time.Now().Unix()-1).Error; err != nil {
		t.Fatal(err)
	}
}

func assertIDataRiverState(t *testing.T, row model.IDataRiverPayment, status string, quota int) {
	t.Helper()
	got, err := model.GetIDataRiverPayment(t.Context(), row.TradeNo, row.UserID)
	if err != nil || got.Status != status {
		t.Fatalf("want payment %s, got %s (%v): %s", status, got.Status, err, got.ReviewReason)
	}
	var user model.User
	if err := model.DB.First(&user, row.UserID).Error; err != nil || user.Quota != quota {
		t.Fatalf("want quota %d, got %d (%v)", quota, user.Quota, err)
	}
}

func TestIDataRiverMockCheckoutVerifyAndRefund(t *testing.T) {
	for _, method := range []string{"alipay"} {
		t.Run(method, func(t *testing.T) {
			p, mock, uid := setupIDataRiverMock(t)
			row := createIDataRiverFixture(t, p, uid, method)
			if row.Status != model.IDataRiverPending || row.PayAmount != "39.63" || row.PayCurrency != "CNY" ||
				row.PayURL != "https://checkout.example/order" || row.Units != 5 || row.Credits != 130 ||
				row.UnitPriceUSD != "1.04" || row.PriceUSD != "5.20" || row.SurchargePercent != "4" || row.SurchargeUSD != "0.20" ||
				row.PaymentFeePercent != "6" || row.PaymentFeeUSD != "0.32" || row.TotalUSD != "5.52" || row.ExchangeRate != "7.1793" {
				t.Fatalf("incorrect checkout quote: %+v", row)
			}
			var topUp model.TopUp
			if err := model.DB.First(&topUp, row.TopUpID).Error; err != nil || topUp.Amount != 130 || topUp.CreateTime <= 0 {
				t.Fatalf("ledger row must record credits and creation time: %+v (%v)", topUp, err)
			}
			if replay := createIDataRiverFixture(t, p, uid, method); replay.TradeNo != row.TradeNo || mock.adds != 1 || mock.pays != 1 {
				t.Fatal("duplicate request repeated a remote POST")
			}
			var topupCount int64
			if err := model.DB.Model(&model.TopUp{}).Count(&topupCount).Error; err != nil || topupCount != 1 {
				t.Fatalf("checkout created extra local history records: %d (%v)", topupCount, err)
			}
			if _, err := model.GetIDataRiverPayment(t.Context(), row.TradeNo, uid+100); !errors.Is(err, gorm.ErrRecordNotFound) {
				t.Fatalf("other user could read the order: %v", err)
			}
			makeIDataRiverDue(t, row)
			if err := p.ReconcileDue(t.Context()); err != nil {
				t.Fatal(err)
			}
			assertIDataRiverState(t, row, model.IDataRiverPending, 17)
			mock.status = "DONE"
			makeIDataRiverDue(t, row) // missing callback still reconciles
			var wg sync.WaitGroup
			for range 2 {
				wg.Go(func() {
					if err := p.ReconcileDue(t.Context()); err != nil {
						t.Error(err)
					}
				})
			}
			wg.Wait()
			_, credited, _, err := IDataRiverCredit(5)
			if err != nil {
				t.Fatal(err)
			}
			quota := 17 + credited
			assertIDataRiverState(t, row, model.IDataRiverPaid, quota)

			if err := p.QueueCallback(t.Context(), "provider-order"); err != nil {
				t.Fatal(err)
			}
			makeIDataRiverDue(t, row)
			if err := p.ReconcileDue(t.Context()); err != nil {
				t.Fatal(err)
			}
			assertIDataRiverState(t, row, model.IDataRiverPaid, quota)

			mock.status = "REFUND"
			p.enabled = false // disabling checkout doesn't lose refund callbacks
			if err := p.QueueCallback(t.Context(), "provider-order"); err != nil {
				t.Fatal(err)
			}
			makeIDataRiverDue(t, row)
			if err := p.ReconcileDue(t.Context()); err != nil {
				t.Fatal(err)
			}
			assertIDataRiverState(t, row, model.IDataRiverRefund, quota)
		})
	}
}

func TestIDataRiverMockFailClosed(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*idataRiverMock)
		status string
	}{
		{"paid alias not authoritative", func(m *idataRiverMock) { m.status = "PAID" }, model.IDataRiverReview},
		{"base price changed", func(m *idataRiverMock) { m.price = "5.19" }, model.IDataRiverReview},
		{"wrong actual method", func(m *idataRiverMock) { m.receipt = strings.Replace(fixtureReceipt, "alipay", "wxpay", 1) }, model.IDataRiverReview},
		{"wrong quantity on receipt", func(m *idataRiverMock) {
			m.receipt = strings.Replace(fixtureReceipt, `"quantity":"5"`, `"quantity":"4"`, 1)
		}, model.IDataRiverReview},
		{"net no longer covers credit", func(m *idataRiverMock) {
			m.receipt = strings.Replace(fixtureReceipt, `"profit":"5.04"`, `"profit":"4.99"`, 1)
		}, model.IDataRiverReview},
		{"wrong captured amount", func(m *idataRiverMock) { m.receipt = strings.Replace(fixtureReceipt, "39.63", "39.62", 1) }, model.IDataRiverReview},
		{"wrong captured currency", func(m *idataRiverMock) { m.receipt = strings.Replace(fixtureReceipt, "CNY", "USD", 1) }, model.IDataRiverReview},
		{"order no longer MANUAL", func(m *idataRiverMock) { m.projectType = "DIGITAL" }, model.IDataRiverReview},
		{"undocumented delivery status", func(m *idataRiverMock) { m.status = "DELIVERING" }, model.IDataRiverReview},
		{"expired", func(m *idataRiverMock) { m.status = "EXPIRED" }, model.IDataRiverExpired},
		{"refund before credit", func(m *idataRiverMock) { m.status = "REFUND" }, model.IDataRiverRefund},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, mock, uid := setupIDataRiverMock(t)
			row := createIDataRiverFixture(t, p, uid, "alipay")
			mock.status = "DONE"
			tc.change(mock)
			makeIDataRiverDue(t, row)
			if err := p.ReconcileDue(t.Context()); err != nil {
				t.Fatal(err)
			}
			assertIDataRiverState(t, row, tc.status, 17)
		})
	}
}

func TestIDataRiverMockDisabledAndAmbiguousCreate(t *testing.T) {
	p, mock, uid := setupIDataRiverMock(t)
	t.Setenv("IDATARIVER_CHECKOUT_ENABLED", "")
	if IDataRiverFromEnv().CheckoutEnabled() {
		t.Fatal("checkout must be disabled by default")
	}
	for _, tc := range []struct {
		method string
		usd    int
	}{{"crypto", 5}, {"wxpay", 5}, {"alipay", 0}, {"alipay", 226}} {
		if _, err := p.CreateCheckout(t.Context(), uid, tc.method, "fixture-request-001", tc.usd); !errors.Is(err, ErrIDataRiverRequest) || mock.adds != 0 {
			t.Fatalf("invalid request %+v was not rejected locally: %v", tc, err)
		}
	}
	mock.createFailed = true
	row := createIDataRiverFixture(t, p, uid, "alipay")
	if replay := createIDataRiverFixture(t, p, uid, "alipay"); replay.TradeNo != row.TradeNo || mock.adds != 1 || mock.pays != 0 {
		t.Fatal("ambiguous create retried an unsafe write")
	}
	assertIDataRiverState(t, row, model.IDataRiverReview, 17)
}

func TestIDataRiverMockWalletCapEnforcedAtSettlement(t *testing.T) {
	p, mock, uid := setupIDataRiverMock(t)
	row := createIDataRiverFixture(t, p, uid, "alipay")
	if err := model.DB.Model(&model.User{}).Where("id = ?", uid).Update("quota", common.MaxWalletQuota).Error; err != nil {
		t.Fatal(err)
	}
	mock.status = "DONE"
	makeIDataRiverDue(t, row)
	if err := p.ReconcileDue(t.Context()); err != nil {
		t.Fatal(err)
	}
	assertIDataRiverState(t, row, model.IDataRiverReview, common.MaxWalletQuota)
	topUp := model.GetTopUpByTradeNo(row.TradeNo)
	if topUp == nil || topUp.Status != common.TopUpStatusPending {
		t.Fatal("failed credit must not mark the ledger as successful")
	}
}

func TestIDataRiverMockCheckoutWithoutCapturedFields(t *testing.T) {
	p, mock, uid := setupIDataRiverMock(t)
	mock.receipt = strings.Replace(fixtureReceipt, `,"payCurrency":"CNY","amount":"39.63"`, "", 1)
	row := createIDataRiverFixture(t, p, uid, "alipay")
	mock.status = "DONE"
	makeIDataRiverDue(t, row)
	if err := p.ReconcileDue(t.Context()); err != nil {
		t.Fatal(err)
	}
	_, credited, _, err := IDataRiverCredit(5)
	if err != nil {
		t.Fatal(err)
	}
	assertIDataRiverState(t, row, model.IDataRiverPaid, 17+credited)
}

func TestIDataRiverMockRejectsImplausibleRate(t *testing.T) {
	p, mock, uid := setupIDataRiverMock(t)
	mock.payAmount = "200.00"
	row := createIDataRiverFixture(t, p, uid, "alipay")
	if row.Status != model.IDataRiverReview || row.PayURL != "" {
		t.Fatalf("an implausible CNY quote must not be offered: %+v", row)
	}
}

func TestIDataRiverPaymentFee(t *testing.T) {
	price := decimalFromString(t, "10.30")
	for _, tc := range []struct{ ratio, fixed, pct, fee string }{
		{"6.0%", "", "6", "0.62"},
		{"8.0%", "0.5$", "8", "1.33"},
		{"3%-6%", "", "", ""},
		{"", "", "", ""},
	} {
		if pct, fee := paymentFee(tc.ratio, tc.fixed, price); pct != tc.pct || fee != tc.fee {
			t.Errorf("paymentFee(%q,%q) = %q,%q; want %q,%q", tc.ratio, tc.fixed, pct, fee, tc.pct, tc.fee)
		}
	}
}

func TestIDataRiverCheckoutConfigValidation(t *testing.T) {
	p, _, _ := setupIDataRiverMock(t)
	for _, bad := range []func(*IDataRiver){
		func(p *IDataRiver) { p.minUSD = 0 },
		func(p *IDataRiver) { p.minUSD, p.maxUSD = 10, 5 },
		func(p *IDataRiver) { p.maxUSD = 5000 },
	} {
		c := p
		bad(&c)
		if c.CheckoutEnabled() {
			t.Errorf("invalid config enabled checkout: %d-%d", c.minUSD, c.maxUSD)
		}
	}
	if !p.CheckoutEnabled() {
		t.Fatal("fixture config must be valid")
	}
}

func decimalFromString(t *testing.T, v string) decimal.Decimal {
	t.Helper()
	d, err := decimal.NewFromString(v)
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func resetIDataRiverCatalogCache() {
	c := &idataRiverCatalogCache
	c.Lock()
	c.key, c.value, c.err, c.expires = "", idataRiverCatalog{}, nil, time.Time{}
	c.Unlock()
}

func TestIDataRiverLimitsFollowLiveSKU(t *testing.T) {
	p, mock, _ := setupIDataRiverMock(t)
	got, ok := p.Limits(t.Context())
	if !ok || got.MinUSD != 1 || got.MaxUSD != 225 || got.UnitPriceUSD != "1.04" || got.SurchargePercent != "4" || got.CreditsPerUSD != 26 {
		t.Fatalf("unexpected limits: %+v %v", got, ok)
	}
	if _, ok := p.Limits(t.Context()); !ok || mock.catalogCalls != 1 {
		t.Fatalf("wallet page must use the cached catalog, calls=%d", mock.catalogCalls)
	}
	resetIDataRiverCatalogCache()
	mock.stock = "40"
	if got, ok := p.Limits(t.Context()); !ok || got.MaxUSD != 40 {
		t.Fatalf("max must follow stock: %+v", got)
	}
	for _, tc := range []struct {
		name   string
		change func(*idataRiverMock)
	}{
		{"DIGITAL project", func(m *idataRiverMock) { m.projectType = "DIGITAL" }},
		{"out of stock", func(m *idataRiverMock) { m.stock = "0" }},
		{"surcharge above 20%", func(m *idataRiverMock) { m.unitPrice = "1.25" }},
		{"price below credit value", func(m *idataRiverMock) { m.unitPrice = "0.99" }},
		{"fractional cent", func(m *idataRiverMock) { m.unitPrice = "1.035" }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, mock, uid := setupIDataRiverMock(t)
			tc.change(mock)
			if _, ok := p.Limits(t.Context()); ok {
				t.Fatal("wallet must hide Alipay when the live SKU is unusable")
			}
			if _, err := p.CreateCheckout(t.Context(), uid, "alipay", "fixture-request-001", 5); !errors.Is(err, ErrIDataRiverDisabled) || mock.adds != 0 {
				t.Fatalf("checkout must stop before order/add: %v", err)
			}
		})
	}
}

func TestIDataRiverGlobalPricingOnManualProject(t *testing.T) {
	p, mock, _ := setupIDataRiverMock(t)
	mock.globalPrice, mock.stock = true, "999999"
	got, ok := p.Limits(t.Context())
	if !ok || got.MaxUSD != 225 || got.UnitPriceUSD != "1.04" || got.SurchargePercent != "4" {
		t.Fatalf("live MANUAL setup must be sellable up to the configured max: %+v %v", got, ok)
	}
}

func TestIDataRiverCheckoutUsesFreshPriceAndStock(t *testing.T) {
	p, mock, uid := setupIDataRiverMock(t)
	if _, ok := p.Limits(t.Context()); !ok {
		t.Fatal("limits")
	}
	mock.stock = "3" // sold since the wallet page cached the catalog
	if _, err := p.CreateCheckout(t.Context(), uid, "alipay", "fixture-request-001", 5); !errors.Is(err, ErrIDataRiverRequest) || mock.adds != 0 {
		t.Fatalf("checkout must re-read stock: %v", err)
	}
}

func TestIDataRiverCheckoutRecordsOutcomeAfterClientDisconnect(t *testing.T) {
	p, mock, uid := setupIDataRiverMock(t)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	mock.createFailed, mock.onAdd = true, cancel
	row, err := p.CreateCheckout(ctx, uid, "alipay", "fixture-request-disconnect", 5)
	if err != nil || row.Status != model.IDataRiverReview {
		t.Fatalf("disconnect during order/add: status %q, %v", row.Status, err)
	}
	var got model.IDataRiverPayment
	if err := model.DB.First(&got, row.ID).Error; err != nil || got.Status != model.IDataRiverReview ||
		got.ReviewReason != "provider_create_unconfirmed" || mock.adds != 1 {
		t.Fatalf("outcome not recorded after disconnect: %+v, %v", got, err)
	}
}

func TestIDataRiverRetriesOnlyReadsAfterTransportError(t *testing.T) {
	for _, tc := range []struct {
		method    string
		wantCalls int
		wantErr   bool
	}{
		{http.MethodGet, 2, false},
		{http.MethodPost, 1, true},
	} {
		calls := 0
		p := IDataRiver{secret: "fixture-only", client: &http.Client{Timeout: time.Second, Transport: idataRiverTransport(func(r *http.Request) (*http.Response, error) {
			calls++
			if calls == 1 {
				return nil, errors.New("connection reset by peer")
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"code":0,"result":{}}`)), Header: http.Header{}}, nil
		})}}
		var input any
		if tc.method == http.MethodPost {
			input = map[string]string{"k": "v"}
		}
		var out map[string]any
		err := p.call(t.Context(), tc.method, "/order/info?id=x", input, &out)
		if calls != tc.wantCalls || (err != nil) != tc.wantErr {
			t.Fatalf("%s: calls=%d err=%v, want calls=%d err=%v", tc.method, calls, err, tc.wantCalls, tc.wantErr)
		}
	}
}

func TestIDataRiverReadRetryStopsWhenContextIsDone(t *testing.T) {
	calls := 0
	ctx, cancel := context.WithCancel(t.Context())
	p := IDataRiver{secret: "fixture-only", client: &http.Client{Timeout: time.Second, Transport: idataRiverTransport(func(r *http.Request) (*http.Response, error) {
		calls++
		cancel()
		return nil, errors.New("connection reset by peer")
	})}}
	if err := p.call(ctx, http.MethodGet, "/project/detail?id=x", nil, &map[string]any{}); err == nil || calls != 1 {
		t.Fatalf("calls=%d err=%v, want one call and an error", calls, err)
	}
}

func TestIDataRiverCreditsUseUSDTBonusTiers(t *testing.T) {
	p, mock, userID := setupIDataRiverMock(t)
	mock.quantity = 50
	cfg := model.DefaultBinanceConfig()
	cfg.Addresses = map[string]string{BinanceNetworkBEP20: "0xfixture", BinanceNetworkTRC20: "t-fixture"}
	cfg.BonusTiers = []model.BinanceBonusTier{{MinUSDT: "10", MaxUSDT: "20", Percent: "0"}, {MinUSDT: "20", MaxUSDT: "50", Percent: "5"},
		{MinUSDT: "50", MaxUSDT: "100", Percent: "7.5"}, {MinUSDT: "100", Percent: "10"}}
	if err := model.SaveBinanceConfig(cfg); err != nil {
		t.Fatal(err)
	}
	_, baseQuota, _, err := IDataRiverCredit(1)
	if err != nil {
		t.Fatal(err)
	}
	for usd, want := range map[int]struct{ credits, vnd int64 }{1: {26, 26000}, 19: {494, 494000}, 20: {546, 546000},
		50: {1397, 1397500}, 99: {2767, 2767050}, 100: {2860, 2860000}, 225: {6435, 6435000}} {
		credits, quota, rate, err := IDataRiverCredit(usd)
		if err != nil || credits != want.credits || rate != "26000" {
			t.Fatalf("%d USD: credits=%d rate=%s err=%v, want %d", usd, credits, rate, err, want.credits)
		}
		// Quota follows the credited VND (base + bonus), like USDT top-ups.
		if wantQuota := decimal.NewFromInt(int64(baseQuota)).Mul(decimal.NewFromInt(want.vnd)).Div(decimal.NewFromInt(26000)).IntPart(); int64(quota) < wantQuota-1 || int64(quota) > wantQuota+1 {
			t.Fatalf("%d USD: quota=%d, want about %d", usd, quota, wantQuota)
		}
	}
	limits, ok := p.Limits(t.Context())
	if !ok || limits.CreditsPerUSD != 26 || limits.RateVND != "26000" || len(limits.BonusTiers) != 4 || limits.BonusTiers[2].Percent != "7.5" {
		t.Fatalf("limits must expose the base rate and USDT tiers: %+v %v", limits, ok)
	}
	row, err := p.CreateCheckout(t.Context(), userID, "alipay", "fixture-request-bonus-50", 50)
	if err != nil || row.Credits != 1397 || row.Units != 50 {
		t.Fatalf("checkout must lock bonus credits: credits=%d units=%d err=%v", row.Credits, row.Units, err)
	}
	cfg.BonusTiers = []model.BinanceBonusTier{{MinUSDT: "x", Percent: "5"}}
	if err := model.SaveBinanceConfig(cfg); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := IDataRiverCredit(50); err == nil {
		t.Fatal("an invalid bonus tier must fail closed")
	}
}
