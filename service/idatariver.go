package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/TranNgocPhuongHieu/LLM-gateway/common"
	"github.com/TranNgocPhuongHieu/LLM-gateway/model"
	"github.com/TranNgocPhuongHieu/LLM-gateway/setting/operation_setting"
	"github.com/shopspring/decimal"
)

const IDataRiverWebhookPath = "/api/payment/idatariver/webhook"

var (
	ErrIDataRiverDisabled = errors.New("iDataRiver checkout is unavailable")
	ErrIDataRiverRequest  = errors.New("Invalid iDataRiver payment request")
	idataRiverID          = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	idataRiverRequest     = regexp.MustCompile(`^[A-Za-z0-9_-]{16,64}$`)
	idataRiverMoney       = regexp.MustCompile(`^[0-9]{1,12}(\.[0-9]{1,8})?$`)
	idataRiverUnitPrice   = regexp.MustCompile(`^1\.[0-9]{2}$`)
	idataRiverPercent     = regexp.MustCompile(`^([0-9]{1,2}(\.[0-9]{1,4})?)%$`)
	idataRiverFixedFee    = regexp.MustCompile(`^\$?([0-9]{1,3}(\.[0-9]{1,4})?)\$?$`)
	idataRiverCurrency    = regexp.MustCompile(`^[A-Z]{3}$`)
	idataRiverHTTP        = &http.Client{
		Timeout: 4 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
)

// IDataRiverMethod is the only checkout method offered. WeChat Pay is not
// enabled on the merchant account.
const IDataRiverMethod = "alipay"

// Merchant limits default to fit iDataRiver's $0.2-$253 Alipay range after the
// unit markup and the payment fee are added on top of the credit value.
const (
	idataRiverDefaultMinUSD = 1
	idataRiverDefaultMaxUSD = 230
	idataRiverHardMaxUSD    = 1000
)

// IDataRiver sells one repeat-sale SKU worth 1 USD of wallet credit. Its price
// (unitPriceUSD, e.g. 1.03) carries the platform fee, and a top-up of N USD is
// an order of quantity N, so the amount is chosen freely in whole dollars.
type IDataRiver struct {
	merchant, project, sku, publicURL, secret string
	unitPriceUSD                              string
	minUSD, maxUSD                            int
	enabled                                   bool
	client                                    *http.Client
}

func envInt(name string, fallback int) int {
	v, err := strconv.Atoi(strings.TrimSpace(os.Getenv(name)))
	if err != nil {
		return fallback
	}
	return v
}

func IDataRiverFromEnv() IDataRiver {
	return IDataRiver{
		merchant: os.Getenv("IDATARIVER_MERCHANT_ID"), project: os.Getenv("IDATARIVER_PROJECT_ID"),
		sku: os.Getenv("IDATARIVER_SKU_ID"), publicURL: strings.TrimRight(os.Getenv("IDATARIVER_PUBLIC_URL"), "/"),
		secret: os.Getenv("IDATARIVER_DEVELOPER_SECRET"), enabled: os.Getenv("IDATARIVER_CHECKOUT_ENABLED") == "true",
		unitPriceUSD: strings.TrimSpace(os.Getenv("IDATARIVER_UNIT_PRICE_USD")),
		minUSD:       envInt("IDATARIVER_MIN_USD", idataRiverDefaultMinUSD),
		maxUSD:       envInt("IDATARIVER_MAX_USD", idataRiverDefaultMaxUSD),
		client:       idataRiverHTTP,
	}
}

func (p IDataRiver) validUnitPrice() bool {
	if !idataRiverUnitPrice.MatchString(p.unitPriceUSD) {
		return false
	}
	// The markup only covers the platform fee; never more than 20%.
	return !decimal.RequireFromString(p.unitPriceUSD).GreaterThan(decimal.RequireFromString("1.20"))
}

func (p IDataRiver) validLimits() bool {
	return p.minUSD >= 1 && p.minUSD <= p.maxUSD && p.maxUSD <= idataRiverHardMaxUSD
}

// IDataRiverLimits is the public checkout configuration shown in the wallet.
type IDataRiverLimits struct {
	MinUSD        int    `json:"min_usd"`
	MaxUSD        int    `json:"max_usd"`
	UnitPriceUSD  string `json:"unit_price_usd"`
	CreditsPerUSD int64  `json:"credits_per_usd"`
}

func (p IDataRiver) Limits() (IDataRiverLimits, bool) {
	if !p.CheckoutEnabled() {
		return IDataRiverLimits{}, false
	}
	credits, _, _, err := IDataRiverCredit(1)
	if err != nil {
		return IDataRiverLimits{}, false
	}
	return IDataRiverLimits{MinUSD: p.minUSD, MaxUSD: p.maxUSD, UnitPriceUSD: p.unitPriceUSD, CreditsPerUSD: credits}, true
}

// IDataRiverCredit converts a USD credit value with the admin-configured
// USD/VND rate shared with USDT top-ups, then to quota through the site's
// display rate, exactly like the Binance and SePay paths (1 credit = 1,000 VND).
func IDataRiverCredit(usd int) (credits int64, quota int, rate string, err error) {
	cfg, err := model.GetBinanceConfig()
	if err != nil {
		return 0, 0, "", err
	}
	r, err := decimal.NewFromString(cfg.USDTToVND)
	if err != nil || !r.IsPositive() {
		return 0, 0, "", errors.New("invalid USD/VND rate")
	}
	vndPerUSD := decimal.NewFromFloat(operation_setting.GetUsdToCurrencyRate(operation_setting.USDExchangeRate))
	if !vndPerUSD.IsPositive() {
		return 0, 0, "", errors.New("invalid site exchange rate")
	}
	vnd := decimal.NewFromInt(int64(usd)).Mul(r).RoundDown(0)
	credits = vnd.Div(decimal.NewFromInt(1000)).IntPart()
	quota, err = common.WalletQuotaFromDecimalStrict(vnd.Mul(decimal.NewFromFloat(common.QuotaPerUnit)).Div(vndPerUSD))
	if err == nil && (credits <= 0 || quota <= 0) {
		err = errors.New("amount is not creditable")
	}
	return credits, quota, r.String(), err
}

func ValidIDataRiverID(id string) bool { return idataRiverID.MatchString(id) }

func (p IDataRiver) CanReconcile() bool {
	return ValidIDataRiverID(p.merchant) && p.secret != "" && !strings.ContainsAny(p.secret, " \t\r\n")
}

func (p IDataRiver) CheckoutEnabled() bool {
	u, err := url.Parse(p.publicURL)
	return p.enabled && operation_setting.IsPaymentComplianceConfirmed() &&
		p.CanReconcile() && ValidIDataRiverID(p.project) && ValidIDataRiverID(p.sku) &&
		p.validUnitPrice() && p.validLimits() &&
		err == nil && u.Scheme == "https" && u.User == nil && u.Hostname() != "" &&
		strings.Contains(u.Hostname(), ".") && net.ParseIP(u.Hostname()) == nil &&
		u.Path == "" && u.RawQuery == "" && !u.ForceQuery && !strings.Contains(p.publicURL, "#")
}

func (p IDataRiver) call(ctx context.Context, method, path string, input, output any) error {
	var body io.Reader
	if input != nil {
		buf, err := json.Marshal(input)
		if err != nil {
			return errors.New("invalid iDataRiver request body")
		}
		body = bytes.NewReader(buf)
	}
	req, err := http.NewRequestWithContext(ctx, method, "https://open.idatariver.com/mapi"+path, body)
	if err != nil {
		return errors.New("cannot prepare iDataRiver request")
	}
	req.Header.Set("Authorization", "Bearer "+p.secret)
	if input != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := p.client.Do(req)
	if err != nil {
		return errors.New("iDataRiver request did not complete")
	}
	defer res.Body.Close()
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		return fmt.Errorf("iDataRiver HTTP status %d", res.StatusCode)
	}
	const maxBody = 1 << 20
	data, err := io.ReadAll(io.LimitReader(res.Body, maxBody+1))
	var envelope struct {
		Code   *int            `json:"code"`
		Result json.RawMessage `json:"result"`
	}
	if err != nil || len(data) > maxBody || json.Unmarshal(data, &envelope) != nil || envelope.Code == nil {
		return errors.New("invalid iDataRiver response")
	}
	if *envelope.Code != 0 {
		return fmt.Errorf("iDataRiver business code %d", *envelope.Code)
	}
	if len(envelope.Result) == 0 || bytes.Equal(envelope.Result, []byte("null")) ||
		json.Unmarshal(envelope.Result, output) != nil {
		return errors.New("invalid iDataRiver result")
	}
	return nil
}

type idataRiverOrder struct {
	ID                string              `json:"id"`
	Merchant          string              `json:"merchant"`
	ProjectType       string              `json:"projectType"`
	Quantity          json.Number         `json:"quantity"`
	Price             json.Number         `json:"price"`
	Coupon            string              `json:"coupon"`
	Status            string              `json:"status"`
	PaymentFeeCovered *bool               `json:"paymentFeeCovered"`
	Project           struct{ ID string } `json:"project"`
	SKU               struct{ ID string } `json:"sku"`
	Methods           []struct {
		Method        string `json:"method"`
		Enabled       bool   `json:"enabled"`
		IsPlatform    bool   `json:"isPlatform"`
		RatioRange    string `json:"ratioRange"`
		FixedFeeRange string `json:"fixedFeeRange"`
	} `json:"mPayments"`
}

// paymentFee returns the consumer-paid gateway fee iDataRiver advertises for
// the method on this order. Only a single published value is accepted; a range
// or unknown format leaves the fee unknown (empty) rather than guessing.
func paymentFee(ratio, fixed string, price decimal.Decimal) (percent, feeUSD string) {
	m := idataRiverPercent.FindStringSubmatch(strings.TrimSpace(ratio))
	if m == nil {
		return "", ""
	}
	pct := decimal.RequireFromString(m[1])
	fee := price.Mul(pct).Div(decimal.NewFromInt(100))
	if f := strings.TrimSpace(fixed); f != "" {
		fm := idataRiverFixedFee.FindStringSubmatch(f)
		if fm == nil {
			return "", ""
		}
		fee = fee.Add(decimal.RequireFromString(fm[1]))
	}
	return pct.String(), fee.RoundUp(2).StringFixed(2)
}

func moneyEquals(n json.Number, expected string) bool {
	if !idataRiverMoney.MatchString(string(n)) || !idataRiverMoney.MatchString(expected) {
		return false
	}
	return decimal.RequireFromString(string(n)).Equal(decimal.RequireFromString(expected))
}

func (p IDataRiver) getOrder(ctx context.Context, id string) (idataRiverOrder, error) {
	var order idataRiverOrder
	err := p.call(ctx, http.MethodGet, "/order/info?id="+url.QueryEscape(id), nil, &order)
	return order, err
}

func (o idataRiverOrder) matches(row model.IDataRiverPayment) bool {
	return row.ProviderOrderID != nil && o.ID == *row.ProviderOrderID &&
		o.Merchant == row.MerchantID && o.ProjectType == "DIGITAL" &&
		o.Project.ID == row.ProjectID && o.SKU.ID == row.SKUID &&
		o.Coupon == "" && moneyEquals(o.Quantity, strconv.Itoa(row.Units)) && moneyEquals(o.Price, row.PriceUSD)
}

func (p IDataRiver) CreateCheckout(ctx context.Context, userID int, method, requestID string, usd int) (model.IDataRiverPayment, error) {
	row := model.IDataRiverPayment{}
	if !p.CheckoutEnabled() {
		return row, ErrIDataRiverDisabled
	}
	if userID <= 0 || method != IDataRiverMethod || !idataRiverRequest.MatchString(requestID) ||
		usd < p.minUSD || usd > p.maxUSD {
		return row, ErrIDataRiverRequest
	}
	credits, quota, rate, err := IDataRiverCredit(usd)
	if err != nil {
		return row, err
	}
	units := decimal.NewFromInt(int64(usd))
	price := units.Mul(decimal.RequireFromString(p.unitPriceUSD))
	row = model.IDataRiverPayment{
		TradeNo: "IDR_" + common.GetUUID(), RequestID: requestID, UserID: userID,
		MerchantID: p.merchant, ProjectID: p.project, SKUID: p.sku, Method: method,
		Units: usd, Credits: credits, CreditRate: rate, Quota: quota,
		UnitPriceUSD: p.unitPriceUSD, PriceUSD: price.StringFixed(2),
		PlatformFeeUSD: price.Sub(units).StringFixed(2),
		Status:         model.IDataRiverCreating, NextCheckAt: time.Now().Add(time.Minute).Unix(),
		CreatedAt: time.Now(),
	}
	created, err := model.CreateIDataRiverPayment(ctx, &row)
	if err != nil {
		return row, err
	}
	if !created {
		if row.Method != method || row.Units != usd {
			return row, ErrIDataRiverRequest
		}
		return row, nil
	}

	fail := func(reason string) (model.IDataRiverPayment, error) {
		// If the browser disconnects, the durable creating row still ages
		// into review. Never retry either remote POST after an unknown outcome.
		if err := model.UpdateIDataRiverCheckout(ctx, &row, map[string]any{
			"status": model.IDataRiverReview, "review_reason": reason, "next_check_at": 0,
		}); err != nil {
			return row, err
		}
		row.Status = model.IDataRiverReview
		return row, nil
	}
	var added struct {
		OrderID string `json:"orderId"`
	}
	if err := p.call(ctx, http.MethodPost, "/order/add", map[string]any{
		"projectId": row.ProjectID, "skuId": row.SKUID,
		"orderInfo": map[string]any{"quantity": row.Units, "coupon": "", "contactInfo": row.TradeNo},
	}, &added); err != nil || !ValidIDataRiverID(added.OrderID) {
		return fail("provider_create_unconfirmed")
	}
	if err := model.UpdateIDataRiverCheckout(ctx, &row, map[string]any{"provider_order_id": added.OrderID}); err != nil {
		return row, err
	}
	row.ProviderOrderID = &added.OrderID
	order, err := p.getOrder(ctx, added.OrderID)
	if err != nil || !order.matches(row) || order.Status != "NEW" ||
		order.PaymentFeeCovered == nil || *order.PaymentFeeCovered {
		return fail("provider_order_mismatch")
	}
	available := false
	var feePercent, feeUSD string
	for _, m := range order.Methods {
		if m.Method == method && m.Enabled && m.IsPlatform {
			available = true
			feePercent, feeUSD = paymentFee(m.RatioRange, m.FixedFeeRange, price)
			break
		}
	}
	if !available {
		return fail("provider_method_unavailable")
	}
	var quote struct {
		PayURL      string      `json:"payUrl"`
		PayCurrency string      `json:"payCurrency"`
		Amount      json.Number `json:"amount"`
	}
	if err := p.call(ctx, http.MethodPost, "/order/pay", map[string]string{
		"id": added.OrderID, "method": method, "callbackUrl": p.publicURL + IDataRiverWebhookPath,
		"redirectUrl": p.publicURL + "/wallet/?idatariver_order=" + url.QueryEscape(row.TradeNo),
	}, &quote); err != nil {
		return fail("provider_checkout_unconfirmed")
	}
	payURL, err := url.Parse(quote.PayURL)
	currency, amount := strings.ToUpper(quote.PayCurrency), string(quote.Amount)
	if err != nil || len(quote.PayURL) > 4096 || payURL.Scheme != "https" || payURL.Hostname() == "" || payURL.User != nil ||
		!idataRiverCurrency.MatchString(currency) || !idataRiverMoney.MatchString(amount) ||
		!decimal.RequireFromString(amount).IsPositive() ||
		(currency == "USD" && decimal.RequireFromString(amount).LessThan(price)) {
		return fail("provider_checkout_invalid")
	}
	total := price
	if feeUSD != "" {
		total = price.Add(decimal.RequireFromString(feeUSD))
	}
	// The rate is derived from the amount iDataRiver actually charges, never
	// configured locally. A wildly off CNY quote is held for review instead of
	// being shown to the customer.
	exchangeRate := ""
	if currency == "CNY" {
		r := decimal.RequireFromString(amount).Div(total)
		if r.LessThan(decimal.NewFromInt(5)) || r.GreaterThan(decimal.NewFromInt(10)) {
			return fail("provider_checkout_rate_invalid")
		}
		exchangeRate = r.StringFixed(4)
	}
	if err := model.UpdateIDataRiverCheckout(ctx, &row, map[string]any{
		"pay_url": quote.PayURL, "pay_currency": currency, "pay_amount": amount,
		"payment_fee_percent": feePercent, "payment_fee_usd": feeUSD, "total_usd": total.StringFixed(2),
		"exchange_rate": exchangeRate,
		"status":        model.IDataRiverPending, "next_check_at": time.Now().Add(time.Minute).Unix(),
	}); err != nil {
		return row, err
	}
	row.Status, row.PayURL, row.PayCurrency, row.PayAmount = model.IDataRiverPending, quote.PayURL, currency, amount
	row.PaymentFeePercent, row.PaymentFeeUSD, row.TotalUSD, row.ExchangeRate = feePercent, feeUSD, total.StringFixed(2), exchangeRate
	return row, nil
}

type idataRiverReceipt struct {
	ID                string      `json:"id"`
	Status            string      `json:"status"`
	Price             json.Number `json:"price"`
	Quantity          json.Number `json:"quantity"`
	PayMethod         string      `json:"payMethod"`
	PayTo             string      `json:"payTo"`
	PlatformFee       json.Number `json:"platformFee"`
	PaymentFee        json.Number `json:"paymentFee"`
	PaymentFeeCovered *bool       `json:"paymentFeeCovered"`
	Profit            json.Number `json:"profit"`
	// Not documented on the private receipt. When present they must match
	// the quoted charge; when absent the documented fields decide.
	PayCurrency string      `json:"payCurrency"`
	Amount      json.Number `json:"amount"`
}

func (r idataRiverReceipt) matches(row model.IDataRiverPayment) bool {
	if r.Status != "DONE" || r.PayMethod != row.Method || r.PayTo != "platform" ||
		r.PaymentFeeCovered == nil || *r.PaymentFeeCovered ||
		!moneyEquals(r.Price, row.PriceUSD) || !moneyEquals(r.Quantity, strconv.Itoa(row.Units)) {
		return false
	}
	// The merchant's net (price minus the platform fee) must still cover the
	// credited value; otherwise the platform fee changed and needs a look.
	if r.Profit != "" {
		if !idataRiverMoney.MatchString(string(r.Profit)) {
			return false
		}
		minNet := decimal.NewFromInt(int64(row.Units)).Mul(decimal.RequireFromString("0.99"))
		if decimal.RequireFromString(string(r.Profit)).LessThan(minNet) {
			return false
		}
	}
	if r.PayCurrency != "" && strings.ToUpper(r.PayCurrency) != row.PayCurrency {
		return false
	}
	if r.Amount != "" && !moneyEquals(r.Amount, row.PayAmount) {
		return false
	}
	return true
}

func (p IDataRiver) receipt(ctx context.Context, id string) (idataRiverReceipt, error) {
	// /order/info does not document the method actually used. Read the
	// merchant's private order list, bounded to avoid a full merchant scan.
	for page := 1; page <= 5; page++ {
		var result struct {
			Items   []idataRiverReceipt `json:"items"`
			HasMore bool                `json:"hasMore"`
		}
		if err := p.call(ctx, http.MethodGet, "/order/list?status=DONE&page="+strconv.Itoa(page), nil, &result); err != nil {
			return idataRiverReceipt{}, err
		}
		for _, receipt := range result.Items {
			if receipt.ID == id {
				return receipt, nil
			}
		}
		if !result.HasMore {
			break
		}
	}
	return idataRiverReceipt{}, errors.New("iDataRiver paid receipt not found")
}

func (p IDataRiver) QueueCallback(ctx context.Context, providerID string) error {
	return model.QueueIDataRiverCheck(ctx, p.merchant, providerID, time.Now().Unix())
}

func (p IDataRiver) reconcile(ctx context.Context, row model.IDataRiverPayment) (status, reason string, next int64) {
	if row.Status == model.IDataRiverCreating || row.ProviderOrderID == nil {
		return model.IDataRiverReview, "checkout_interrupted", 0
	}
	now := time.Now()
	retry := func() (string, string, int64) {
		// Let a delayed provider status/receipt become visible without
		// polling a stale checkout every minute for the whole day.
		switch age := now.Sub(row.CreatedAt); {
		case age < 10*time.Minute:
			return "", "", now.Add(time.Minute).Unix()
		case age < time.Hour:
			return "", "", now.Add(5 * time.Minute).Unix()
		case age < 24*time.Hour:
			return "", "", now.Add(15 * time.Minute).Unix()
		}
		if row.Status == model.IDataRiverPaid {
			return model.IDataRiverReview, "refund_check_unconfirmed", 0
		}
		if row.Status == model.IDataRiverPending {
			return model.IDataRiverReview, "payment_check_unconfirmed", 0
		}
		return "", "", 0
	}
	order, err := p.getOrder(ctx, *row.ProviderOrderID)
	if err != nil {
		return retry()
	}
	if !order.matches(row) {
		return model.IDataRiverReview, "provider_order_mismatch", 0
	}
	if order.Status == "REFUND" {
		return model.IDataRiverRefund, "provider_refund", 0
	}
	if row.Status != model.IDataRiverPending {
		// A successful order is only rechecked for refunds. An expired
		// or flagged checkout must not be resurrected automatically.
		if row.Status == model.IDataRiverExpired && order.Status == "DONE" {
			return model.IDataRiverReview, "provider_paid_after_expiry", 0
		}
		return "", "", 0
	}
	switch order.Status {
	case "NEW":
		return retry()
	case "EXPIRED":
		return model.IDataRiverExpired, "", 0
	case "DONE":
		if order.PaymentFeeCovered == nil || *order.PaymentFeeCovered {
			return model.IDataRiverReview, "payment_fee_policy_mismatch", 0
		}
		receipt, err := p.receipt(ctx, order.ID)
		if err != nil {
			return retry()
		}
		if !receipt.matches(row) {
			return model.IDataRiverReview, "provider_receipt_mismatch", 0
		}
		return model.IDataRiverPaid, "", 0
	default:
		return model.IDataRiverReview, "provider_status_unknown", 0
	}
}

func (p IDataRiver) ReconcileDue(ctx context.Context) error {
	if !p.CanReconcile() {
		return ErrIDataRiverDisabled
	}
	rows, err := model.DueIDataRiverPayments(ctx, p.merchant, time.Now().Unix())
	if err != nil {
		return err
	}
	for _, row := range rows {
		lease := time.Now().Add(45 * time.Second).Unix()
		claimed, err := model.ClaimIDataRiverCheck(ctx, row, lease)
		if err != nil {
			return err
		}
		if !claimed {
			continue
		}
		check, cancel := context.WithTimeout(ctx, 15*time.Second)
		status, reason, next := p.reconcile(check, row)
		cancel()
		if err := model.FinishIDataRiverCheck(ctx, row.ID, lease, status, reason, next); err != nil {
			return err
		}
	}
	return nil
}

func StartIDataRiverReconciler(ctx context.Context) {
	p := IDataRiverFromEnv()
	if !p.CanReconcile() {
		return
	}
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		if err := p.ReconcileDue(ctx); err != nil && ctx.Err() == nil {
			common.SysError("iDataRiver reconciliation failed; unfinished checks will retry after the lease")
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
