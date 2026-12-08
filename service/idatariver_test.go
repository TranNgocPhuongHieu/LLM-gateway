package service

import (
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
			body.OrderInfo.Quantity != 5 || !strings.HasPrefix(body.OrderInfo.ContactInfo, "IDR_") {
			m.t.Error("incorrect SKU quantity request")
		}
		out = `{"orderId":"provider-order"}`
	case "GET /mapi/order/info":
		if r.URL.Query().Get("id") != "provider-order" {
			m.t.Error("verification queried a different order")
		}
		out = `{"id":"provider-order","merchant":"merchant","projectType":"DIGITAL","project":{"id":"project"},"sku":{"id":"sku"},"quantity":5,"price":` + m.price +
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

const fixtureReceipt = `{"id":"provider-order","status":"DONE","quantity":"5","price":"5.15","payMethod":"alipay","payTo":"platform","paymentFeeCovered":false,"platformFee":"0.15","paymentFee":"0.31","profit":"5.00","payCurrency":"CNY","amount":"39.20"}`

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
	mock := &idataRiverMock{t: t, status: "NEW", method: "alipay", price: "5.15", payAmount: "39.20", receipt: fixtureReceipt}
	p := IDataRiver{merchant: "merchant", project: "project", sku: "sku", publicURL: "https://wallet.example",
		secret: "fixture-only", unitPriceUSD: "1.03", minUSD: 1, maxUSD: 230, enabled: true, client: &http.Client{Timeout: time.Second, Transport: idataRiverTransport(mock.handle)}}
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
			if row.Status != model.IDataRiverPending || row.PayAmount != "39.20" || row.PayCurrency != "CNY" ||
				row.PayURL != "https://checkout.example/order" || row.Units != 5 || row.Credits != 130 ||
				row.PriceUSD != "5.15" || row.PlatformFeeUSD != "0.15" || row.PaymentFeePercent != "6" ||
				row.PaymentFeeUSD != "0.31" || row.TotalUSD != "5.46" || row.ExchangeRate != "7.1795" {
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
		{"base price changed", func(m *idataRiverMock) { m.price = "5.14" }, model.IDataRiverReview},
		{"wrong actual method", func(m *idataRiverMock) { m.receipt = strings.Replace(fixtureReceipt, "alipay", "wxpay", 1) }, model.IDataRiverReview},
		{"wrong quantity on receipt", func(m *idataRiverMock) {
			m.receipt = strings.Replace(fixtureReceipt, `"quantity":"5"`, `"quantity":"4"`, 1)
		}, model.IDataRiverReview},
		{"net no longer covers credit", func(m *idataRiverMock) {
			m.receipt = strings.Replace(fixtureReceipt, `"profit":"5.00"`, `"profit":"4.80"`, 1)
		}, model.IDataRiverReview},
		{"wrong captured amount", func(m *idataRiverMock) { m.receipt = strings.Replace(fixtureReceipt, "39.20", "39.19", 1) }, model.IDataRiverReview},
		{"wrong captured currency", func(m *idataRiverMock) { m.receipt = strings.Replace(fixtureReceipt, "CNY", "USD", 1) }, model.IDataRiverReview},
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
	}{{"crypto", 5}, {"wxpay", 5}, {"alipay", 0}, {"alipay", 231}} {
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
	mock.receipt = strings.Replace(fixtureReceipt, `,"payCurrency":"CNY","amount":"39.20"`, "", 1)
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
		func(p *IDataRiver) { p.unitPriceUSD = "" },
		func(p *IDataRiver) { p.unitPriceUSD = "1.5" },
		func(p *IDataRiver) { p.unitPriceUSD = "1.25" },
		func(p *IDataRiver) { p.minUSD = 0 },
		func(p *IDataRiver) { p.minUSD, p.maxUSD = 10, 5 },
		func(p *IDataRiver) { p.maxUSD = 5000 },
	} {
		c := p
		bad(&c)
		if c.CheckoutEnabled() {
			t.Errorf("invalid config enabled checkout: %+v", c.unitPriceUSD)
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
