package controller

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/TranNgocPhuongHieu/LLM-gateway/model"
	"github.com/gin-gonic/gin"
)

func TestIDataRiverWebhookOnlyQueuesKnownOrder(t *testing.T) {
	setupAdminSummaryControllerDB(t)
	t.Setenv("IDATARIVER_MERCHANT_ID", "fixture")
	t.Setenv("IDATARIVER_DEVELOPER_SECRET", "fixture-only")
	t.Setenv("IDATARIVER_CHECKOUT_ENABLED", "false")
	id := "provider-order"
	p := model.IDataRiverPayment{TopUpID: 1, UserID: 7, TradeNo: "IDR_0123456789abcdef0123456789abcdef",
		RequestID: "fixture-request-001", MerchantID: "fixture", ProviderOrderID: &id,
		Status: model.IDataRiverPaid, PayAmount: "38.25", PayCurrency: "CNY", PayURL: "https://checkout.example/order"}
	if err := model.DB.Create(&p).Error; err != nil {
		t.Fatal(err)
	}
	r := gin.New()
	r.POST("/webhook", IDataRiverWebhook)
	r.GET("/other/:trade_no", func(c *gin.Context) { c.Set("id", 8) }, GetIDataRiverOrder)
	r.GET("/owner/:trade_no", func(c *gin.Context) { c.Set("id", 7) }, GetIDataRiverOrder)
	for _, tc := range []struct {
		body string
		code int
	}{
		{`{"id":"not-a-local-order","status":"DONE"}`, http.StatusOK},
		{`{"id":"bad/id"}`, http.StatusBadRequest},
		{`{"event":"ORDER_COMPLETED"}`, http.StatusBadRequest},
		{`{"id":"provider-order","result":{"id":"other-order"}}`, http.StatusBadRequest},
		{`[{"id":"provider-order"}]`, http.StatusBadRequest},
		{`{"result":{"id":"bad/id"}}`, http.StatusBadRequest},
		{`{"id":"provider-order"} {}`, http.StatusBadRequest},
		{`{"id":"provider-order","status":"REFUND","amount":500,"user_id":123}`, http.StatusOK},
		{`{"id":"provider-order","status":"DONE"}`, http.StatusOK},
	} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(tc.body)))
		if rec.Code != tc.code {
			t.Errorf("callback %s: got %d, want %d", tc.body, rec.Code, tc.code)
		}
	}
	var got model.IDataRiverPayment
	if err := model.DB.First(&got, p.ID).Error; err != nil || got.NextCheckAt == 0 ||
		got.Status != model.IDataRiverPaid || got.PayAmount != "38.25" || got.UserID != 7 {
		t.Fatalf("untrusted callback changed more than the check schedule: %+v, %v", got, err)
	}
	// A live callback had no top-level "id"; the documented "order data" may
	// arrive enveloped. Each shape must queue the known order and nothing else.
	for _, body := range []string{
		`{"code":0,"result":{"id":"provider-order","status":"DONE","projectType":"MANUAL","quantity":1}}`,
		`{"event":"ORDER_COMPLETED","order":{"id":"provider-order","status":"DONE"}}`,
		`{"event":"ORDER_COMPLETED","data":{"_id":"provider-order"}}`,
		`{"orderId":"provider-order","status":"DONE"}`,
		`"{\"code\":0,\"result\":{\"id\":\"provider-order\"}}"`,
	} {
		if err := model.DB.Model(&model.IDataRiverPayment{}).Where("id = ?", p.ID).Update("next_check_at", 0).Error; err != nil {
			t.Fatal(err)
		}
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/webhook", strings.NewReader(body)))
		if err := model.DB.First(&got, p.ID).Error; err != nil || rec.Code != http.StatusOK || got.NextCheckAt == 0 ||
			got.Status != model.IDataRiverPaid {
			t.Errorf("enveloped callback %s: HTTP %d, row %+v, %v", body, rec.Code, got, err)
		}
	}
	if s := describeIDataRiverCallback([]byte(`{"code":0,"result":{"id":"secret-value"},"we\"ird":1}`)); s != "object keys=[code,result{1},we?ird]" ||
		strings.Contains(s, "secret-value") {
		t.Errorf("callback shape log leaks or mangles: %q", s)
	}
	for path, want := range map[string]int{"/other/": http.StatusNotFound, "/owner/": http.StatusOK} {
		rec := httptest.NewRecorder()
		r.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path+p.TradeNo, nil))
		if rec.Code != want || strings.Contains(rec.Body.String(), "fixture-only") ||
			strings.Contains(rec.Body.String(), id) || strings.Contains(rec.Body.String(), p.PayURL) {
			t.Errorf("unsafe status response for %s: HTTP %d", path, rec.Code)
		}
	}
}
