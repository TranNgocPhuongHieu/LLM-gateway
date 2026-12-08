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
	idataRiverFee         = regexp.MustCompile(`^0\.(0[0-9]|1[0-6])$`)
	idataRiverCurrency    = regexp.MustCompile(`^[A-Z]{3}$`)
	idataRiverHTTP        = &http.Client{
		Timeout: 4 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
)

type IDataRiver struct {
	merchant, project, sku, publicURL, secret string
	platformFeeUSD                            string
	enabled                                   bool
	client                                    *http.Client
}

func IDataRiverFromEnv() IDataRiver {
	return IDataRiver{
		merchant: os.Getenv("IDATARIVER_MERCHANT_ID"), project: os.Getenv("IDATARIVER_PROJECT_ID"),
		sku: os.Getenv("IDATARIVER_SKU_ID"), publicURL: strings.TrimRight(os.Getenv("IDATARIVER_PUBLIC_URL"), "/"),
		secret: os.Getenv("IDATARIVER_DEVELOPER_SECRET"), enabled: os.Getenv("IDATARIVER_CHECKOUT_ENABLED") == "true",
		platformFeeUSD: os.Getenv("IDATARIVER_PLATFORM_FEE_USD"),
		client:         idataRiverHTTP,
	}
}

func ValidIDataRiverID(id string) bool { return idataRiverID.MatchString(id) }

func (p IDataRiver) CanReconcile() bool {
	return ValidIDataRiverID(p.merchant) && p.secret != "" && !strings.ContainsAny(p.secret, " \t\r\n")
}

func (p IDataRiver) CheckoutEnabled() bool {
	u, err := url.Parse(p.publicURL)
	return p.enabled && operation_setting.IsPaymentComplianceConfirmed() &&
		p.CanReconcile() && ValidIDataRiverID(p.project) && ValidIDataRiverID(p.sku) &&
		idataRiverFee.MatchString(p.platformFeeUSD) &&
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
		Method     string `json:"method"`
		Enabled    bool   `json:"enabled"`
		IsPlatform bool   `json:"isPlatform"`
	} `json:"mPayments"`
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
		o.Coupon == "" && moneyEquals(o.Quantity, "1") && moneyEquals(o.Price, row.PriceUSD)
}

func (p IDataRiver) CreateCheckout(ctx context.Context, userID int, method, requestID string) (model.IDataRiverPayment, error) {
	row := model.IDataRiverPayment{}
	if !p.CheckoutEnabled() {
		return row, ErrIDataRiverDisabled
	}
	if userID <= 0 || (method != "alipay" && method != "wxpay") || !idataRiverRequest.MatchString(requestID) {
		return row, ErrIDataRiverRequest
	}
	quota, err := model.IDataRiverQuota()
	if err != nil {
		return row, err
	}
	row = model.IDataRiverPayment{
		TradeNo: "IDR_" + common.GetUUID(), RequestID: requestID, UserID: userID,
		MerchantID: p.merchant, ProjectID: p.project, SKUID: p.sku, Method: method,
		Quota: quota, PlatformFeeUSD: p.platformFeeUSD,
		PriceUSD: decimal.NewFromInt(model.IDataRiverCredits).Add(decimal.RequireFromString(p.platformFeeUSD)).StringFixed(2),
		Status:   model.IDataRiverCreating, NextCheckAt: time.Now().Add(time.Minute).Unix(),
	}
	created, err := model.CreateIDataRiverPayment(ctx, &row)
	if err != nil {
		return row, err
	}
	if !created {
		if row.Method != method {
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
		"orderInfo": map[string]any{"quantity": 1, "coupon": "", "contactInfo": row.TradeNo},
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
	for _, m := range order.Methods {
		if m.Method == method && m.Enabled && m.IsPlatform {
			available = true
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
		(currency == "USD" && decimal.RequireFromString(amount).LessThan(decimal.RequireFromString(row.PriceUSD))) {
		return fail("provider_checkout_invalid")
	}
	if err := model.UpdateIDataRiverCheckout(ctx, &row, map[string]any{
		"pay_url": quote.PayURL, "pay_currency": currency, "pay_amount": amount,
		"status": model.IDataRiverPending, "next_check_at": time.Now().Add(time.Minute).Unix(),
	}); err != nil {
		return row, err
	}
	row.Status, row.PayURL, row.PayCurrency, row.PayAmount = model.IDataRiverPending, quote.PayURL, currency, amount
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
	// The public docs do not guarantee these two captured-payment fields
	// on the private receipt. Missing fields must prevent auto-credit.
	PayCurrency string      `json:"payCurrency"`
	Amount      json.Number `json:"amount"`
}

func (r idataRiverReceipt) matches(row model.IDataRiverPayment) bool {
	return r.Status == "DONE" && r.PayMethod == row.Method && r.PayTo == "platform" &&
		r.PaymentFeeCovered != nil && !*r.PaymentFeeCovered && idataRiverMoney.MatchString(string(r.PaymentFee)) &&
		moneyEquals(r.Price, row.PriceUSD) && moneyEquals(r.Quantity, "1") &&
		moneyEquals(r.PlatformFee, row.PlatformFeeUSD) && moneyEquals(r.Profit, strconv.Itoa(model.IDataRiverCredits)) &&
		strings.ToUpper(r.PayCurrency) == row.PayCurrency && moneyEquals(r.Amount, row.PayAmount)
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
