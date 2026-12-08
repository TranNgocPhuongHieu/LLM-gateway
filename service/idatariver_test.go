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
			body.OrderInfo.Quantity != 1 || !strings.HasPrefix(body.OrderInfo.ContactInfo, "IDR_") {
			m.t.Error("incorrect fixed-SKU request")
		}
		out = `{"orderId":"provider-order"}`
	case "GET /mapi/order/info":
		if r.URL.Query().Get("id") != "provider-order" {
			m.t.Error("verification queried a different order")
		}
		out = `{"id":"provider-order","merchant":"merchant","projectType":"DIGITAL","project":{"id":"project"},"sku":{"id":"sku"},"quantity":1,"price":` + m.price +
			`,"status":"` + m.status + `","paymentFeeCovered":false,"mPayments":[{"enabled":true,"isPlatform":true,"method":"` + m.method + `"}]}`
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

const fixtureReceipt = `{"id":"provider-order","status":"DONE","quantity":"1","price":"5.16","payMethod":"alipay","payTo":"platform","paymentFeeCovered":false,"platformFee":"0.16","paymentFee":"0.31","profit":"5","payCurrency":"CNY","amount":"38.25"}`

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
	if err := db.AutoMigrate(&model.User{}, &model.TopUp{}, &model.IDataRiverPayment{}, &model.Log{}); err != nil {
		t.Fatal(err)
	}
	u := model.User{Username: "idatariver-fixture", Quota: 17}
	if err := db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	mock := &idataRiverMock{t: t, status: "NEW", method: "alipay", price: "5.16", payAmount: "38.25", receipt: fixtureReceipt}
	p := IDataRiver{merchant: "merchant", project: "project", sku: "sku", publicURL: "https://wallet.example",
		secret: "fixture-only", platformFeeUSD: "0.16", enabled: true, client: &http.Client{Timeout: time.Second, Transport: idataRiverTransport(mock.handle)}}
	return p, mock, u.Id
}

func createIDataRiverFixture(t *testing.T, p IDataRiver, userID int, method string) model.IDataRiverPayment {
	t.Helper()
	row, err := p.CreateCheckout(t.Context(), userID, method, "fixture-request-001")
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
	for _, method := range []string{"alipay", "wxpay"} {
		t.Run(method, func(t *testing.T) {
			p, mock, uid := setupIDataRiverMock(t)
			mock.method = method
			mock.receipt = strings.Replace(fixtureReceipt, `"alipay"`, `"`+method+`"`, 1)
			row := createIDataRiverFixture(t, p, uid, method)
			if row.Status != model.IDataRiverPending || row.PayAmount != "38.25" || row.PayCurrency != "CNY" ||
				row.PayURL != "https://checkout.example/order" {
				t.Fatal("incorrect checkout quote")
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
			quota := 17 + model.IDataRiverCredits*int(common.QuotaPerUnit)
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
		{"base price changed", func(m *idataRiverMock) { m.price = "5.15" }, model.IDataRiverReview},
		{"wrong actual method", func(m *idataRiverMock) { m.receipt = strings.Replace(fixtureReceipt, "alipay", "wxpay", 1) }, model.IDataRiverReview},
		{"different platform fee", func(m *idataRiverMock) { m.receipt = strings.Replace(fixtureReceipt, "0.16", "0.15", 1) }, model.IDataRiverReview},
		{"missing captured amount and currency", func(m *idataRiverMock) {
			m.receipt = strings.Replace(fixtureReceipt, `,"payCurrency":"CNY","amount":"38.25"`, "", 1)
		}, model.IDataRiverReview},
		{"wrong captured amount", func(m *idataRiverMock) { m.receipt = strings.Replace(fixtureReceipt, "38.25", "38.24", 1) }, model.IDataRiverReview},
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
	if _, err := p.CreateCheckout(t.Context(), uid, "crypto", "fixture-request-001"); !errors.Is(err, ErrIDataRiverRequest) || mock.adds != 0 {
		t.Fatalf("invalid method was not rejected locally: %v", err)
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
