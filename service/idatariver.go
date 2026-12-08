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
	"slices"
	"strconv"
	"strings"
	"sync"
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
// service surcharge and the 6% Alipay fee: 225 x 1.04 x 1.06 = 248.04 USD.
const (
	idataRiverDefaultMinUSD = 1
	idataRiverDefaultMaxUSD = 225
	idataRiverHardMaxUSD    = 1000
	idataRiverCatalogTTL    = time.Minute
	idataRiverRetryDelay    = 200 * time.Millisecond
	idataRiverProjectType   = "MANUAL"
)

// IDataRiver sells one SKU of a Manual Service (MANUAL) project; each unit is
// worth 1 USD of wallet credit. A top-up of N USD is an order of quantity N,
// so the amount is chosen freely in whole dollars. MANUAL SKUs need no data
// items and their stock is a merchant-set number, unlike DIGITAL SKUs
// (consumable stock must be uploaded; repeat-sale sells one item per order).
//
// The SKU's fixed price on iDataRiver (e.g. 1.04 = 4% service surcharge) is
// the single source of truth: it is read from the Merchant API, never
// configured locally, so changing the surcharge happens in one place.
type IDataRiver struct {
	merchant, project, sku, publicURL, secret string
	minUSD, maxUSD                            int
	enabled                                   bool
	client                                    *http.Client
}

// idataRiverCatalog is what the Merchant API says the SKU can sell now.
type idataRiverCatalog struct {
	UnitPrice decimal.Decimal
	MaxUnits  int // min(stock, order.maxQuantity)
}

var idataRiverCatalogCache struct {
	sync.Mutex
	key     string
	value   idataRiverCatalog
	err     error
	expires time.Time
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
		minUSD: envInt("IDATARIVER_MIN_USD", idataRiverDefaultMinUSD),
		maxUSD: envInt("IDATARIVER_MAX_USD", idataRiverDefaultMaxUSD),
		client: idataRiverHTTP,
	}
}

// validUnitPrice keeps the surcharge between 0% and 20% with whole cents. The
// receipt check separately requires the merchant's net to cover the credit.
func validUnitPrice(price decimal.Decimal) bool {
	return !price.LessThan(decimal.NewFromInt(1)) && !price.GreaterThan(decimal.RequireFromString("1.20")) &&
		price.Equal(price.Round(2))
}

type idataRiverSKU struct {
	ID      string      `json:"id"`
	Project string      `json:"project"`
	Status  string      `json:"status"`
	Stock   json.Number `json:"stock"`
	Order   struct {
		MaxQuantity json.Number `json:"maxQuantity"`
	} `json:"order"`
}

type idataRiverProject struct {
	ID       string `json:"id"`
	Type     string `json:"type"`
	Pricings []struct {
		Status     string      `json:"status"`
		Scope      string      `json:"scope"`
		Policy     string      `json:"policy"`
		Price      json.Number `json:"price"`
		ScopeItems []string    `json:"scopeItems"`
	} `json:"pricings"`
	SKUs []struct {
		ID           string `json:"id"`
		PricingScope string `json:"pricingScope"`
	} `json:"skus"`
}

func wholeNumber(n json.Number) (int, bool) {
	if n == "" {
		return 0, false
	}
	d, err := decimal.NewFromString(string(n))
	if err != nil || !d.Equal(d.Truncate(0)) || d.IsNegative() || d.GreaterThan(decimal.NewFromInt(1_000_000)) {
		return 0, false
	}
	return int(d.IntPart()), true
}

// fetchCatalog reads the SKU and its active fixed pricing from the Merchant API.
func (p IDataRiver) fetchCatalog(ctx context.Context) (idataRiverCatalog, error) {
	var sku idataRiverSKU
	if err := p.call(ctx, http.MethodGet, "/project/sku/detail?id="+url.QueryEscape(p.sku), nil, &sku); err != nil {
		return idataRiverCatalog{}, err
	}
	if sku.ID != p.sku || (sku.Project != "" && sku.Project != p.project) || sku.Status != "ONLINE" {
		return idataRiverCatalog{}, errors.New("iDataRiver SKU is not online for this project")
	}
	maxUnits, ok := wholeNumber(sku.Stock)
	if !ok {
		return idataRiverCatalog{}, errors.New("iDataRiver SKU stock is unknown")
	}
	if q, ok := wholeNumber(sku.Order.MaxQuantity); ok && q < maxUnits {
		maxUnits = q
	}
	var project idataRiverProject
	if err := p.call(ctx, http.MethodGet, "/project/detail?id="+url.QueryEscape(p.project), nil, &project); err != nil {
		return idataRiverCatalog{}, err
	}
	if project.ID != p.project || project.Type != idataRiverProjectType {
		return idataRiverCatalog{}, errors.New("iDataRiver project is not the configured MANUAL project")
	}
	scope := ""
	for _, s := range project.SKUs {
		if s.ID == p.sku {
			scope = s.PricingScope
		}
	}
	// A specific pricing for this SKU wins over a global one; two candidates
	// at the same level are ambiguous and stop checkout.
	var specific, global []decimal.Decimal
	for _, pr := range project.Pricings {
		if pr.Status != "ONLINE" || pr.Policy != "fixed" || !idataRiverMoney.MatchString(string(pr.Price)) {
			continue
		}
		price := decimal.RequireFromString(string(pr.Price))
		switch {
		case pr.Scope == "specific" && slices.Contains(pr.ScopeItems, p.sku):
			specific = append(specific, price)
		case pr.Scope == "global" && scope != "specific":
			global = append(global, price)
		}
	}
	candidates := specific
	if len(candidates) == 0 {
		candidates = global
	}
	if len(candidates) != 1 || !validUnitPrice(candidates[0]) {
		return idataRiverCatalog{}, errors.New("iDataRiver SKU needs exactly one fixed price between 1.00 and 1.20 USD")
	}
	return idataRiverCatalog{UnitPrice: candidates[0], MaxUnits: maxUnits}, nil
}

// catalog caches fetchCatalog briefly for the wallet page; checkout passes
// fresh=true so an order is always priced from the current SKU price.
func (p IDataRiver) catalog(ctx context.Context, fresh bool) (idataRiverCatalog, error) {
	key := p.merchant + "|" + p.project + "|" + p.sku
	c := &idataRiverCatalogCache
	c.Lock()
	if !fresh && c.key == key && time.Now().Before(c.expires) {
		v, err := c.value, c.err
		c.Unlock()
		return v, err
	}
	c.Unlock()
	// A failure is cached too, so an iDataRiver outage doesn't add two
	// upstream calls to every wallet page load.
	v, err := p.fetchCatalog(ctx)
	if err != nil {
		common.SysError("iDataRiver catalog check failed: " + err.Error())
	}
	c.Lock()
	c.key, c.value, c.err, c.expires = key, v, err, time.Now().Add(idataRiverCatalogTTL)
	c.Unlock()
	return v, err
}

func (p IDataRiver) validLimits() bool {
	return p.minUSD >= 1 && p.minUSD <= p.maxUSD && p.maxUSD <= idataRiverHardMaxUSD
}

// IDataRiverLimits is the public checkout configuration shown in the wallet.
type IDataRiverLimits struct {
	MinUSD           int    `json:"min_usd"`
	MaxUSD           int    `json:"max_usd"`
	UnitPriceUSD     string `json:"unit_price_usd"`
	SurchargePercent string `json:"surcharge_percent"`
	CreditsPerUSD    int64  `json:"credits_per_usd"` // before bonus
	// RateVND and BonusTiers are the USDT top-up rate and bonus tiers, keyed
	// by the USD top-up value, so the wallet can preview the exact credits.
	RateVND    string                   `json:"rate_vnd"`
	BonusTiers []model.BinanceBonusTier `json:"bonus_tiers"`
}

func surchargePercent(unitPrice decimal.Decimal) string {
	return unitPrice.Sub(decimal.NewFromInt(1)).Mul(decimal.NewFromInt(100)).String()
}

// Limits hides the Alipay tab (false) when the config or the live SKU cannot
// sell at least the minimum amount.
func (p IDataRiver) Limits(ctx context.Context) (IDataRiverLimits, bool) {
	if !p.CheckoutEnabled() {
		return IDataRiverLimits{}, false
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cat, err := p.catalog(ctx, false)
	if err != nil {
		return IDataRiverLimits{}, false
	}
	maxUSD := min(p.maxUSD, cat.MaxUnits)
	cfg, rate, err := idataRiverRate()
	if err != nil || maxUSD < p.minUSD {
		return IDataRiverLimits{}, false
	}
	if _, _, _, err := IDataRiverCredit(maxUSD); err != nil {
		return IDataRiverLimits{}, false
	}
	tiers := cfg.BonusTiers
	if tiers == nil {
		tiers = []model.BinanceBonusTier{}
	}
	return IDataRiverLimits{MinUSD: p.minUSD, MaxUSD: maxUSD, UnitPriceUSD: cat.UnitPrice.StringFixed(2),
		SurchargePercent: surchargePercent(cat.UnitPrice), CreditsPerUSD: rate.Div(decimal.NewFromInt(1000)).IntPart(),
		RateVND: rate.String(), BonusTiers: tiers}, true
}

func idataRiverRate() (model.BinanceConfig, decimal.Decimal, error) {
	cfg, err := model.GetBinanceConfig()
	if err != nil {
		return cfg, decimal.Zero, err
	}
	r, err := decimal.NewFromString(cfg.USDTToVND)
	if err != nil || !r.IsPositive() {
		return cfg, decimal.Zero, errors.New("invalid USD/VND rate")
	}
	return cfg, r, nil
}

// IDataRiverCredit converts a USD credit value with the admin-configured
// USD/VND rate shared with USDT top-ups, adds the USDT bonus tier for that
// value (1 USD counts as 1 USDT), then converts to quota through the site's
// display rate, exactly like BuildBinanceQuote (1 credit = 1,000 VND).
func IDataRiverCredit(usd int) (credits int64, quota int, rate string, err error) {
	cfg, r, err := idataRiverRate()
	if err != nil {
		return 0, 0, "", err
	}
	bonus, err := cfg.BonusFor(decimal.NewFromInt(int64(usd)))
	if err != nil {
		return 0, 0, "", err
	}
	vndPerUSD := decimal.NewFromFloat(operation_setting.GetUsdToCurrencyRate(operation_setting.USDExchangeRate))
	if !vndPerUSD.IsPositive() {
		return 0, 0, "", errors.New("invalid site exchange rate")
	}
	baseVND := decimal.NewFromInt(int64(usd)).Mul(r).RoundDown(0)
	bonusVND := baseVND.Mul(bonus).Div(decimal.NewFromInt(100)).RoundDown(0)
	vnd := baseVND.Add(bonusVND)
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
		p.validLimits() &&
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
	// Reads are idempotent, so a GET that failed in transport (connection
	// reset, DNS hiccup) is tried once more; writes are never retried.
	if err != nil && method == http.MethodGet && ctx.Err() == nil {
		common.SysError("iDataRiver GET failed, retrying once: " + err.Error())
		select {
		case <-ctx.Done():
		case <-time.After(idataRiverRetryDelay):
			res, err = p.client.Do(req.Clone(ctx))
		}
	}
	if err != nil {
		common.SysError("iDataRiver " + method + " request did not complete: " + err.Error())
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
		o.Merchant == row.MerchantID && o.ProjectType == idataRiverProjectType &&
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
	cat, err := p.catalog(ctx, true)
	if err != nil || cat.MaxUnits < p.minUSD {
		return row, ErrIDataRiverDisabled
	}
	if usd > cat.MaxUnits {
		return row, ErrIDataRiverRequest
	}
	units := decimal.NewFromInt(int64(usd))
	price := units.Mul(cat.UnitPrice)
	row = model.IDataRiverPayment{
		TradeNo: "IDR_" + common.GetUUID(), RequestID: requestID, UserID: userID,
		MerchantID: p.merchant, ProjectID: p.project, SKUID: p.sku, Method: method,
		Units: usd, Credits: credits, CreditRate: rate, Quota: quota,
		UnitPriceUSD: cat.UnitPrice.StringFixed(2), PriceUSD: price.StringFixed(2),
		SurchargePercent: surchargePercent(cat.UnitPrice), SurchargeUSD: price.Sub(units).StringFixed(2),
		Status: model.IDataRiverCreating, NextCheckAt: time.Now().Add(time.Minute).Unix(),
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

	// Local writes outlive the request: a browser disconnect or the request
	// deadline during a remote call must still record what happened, rather
	// than leave the row to age into a generic review.
	store, cancelStore := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancelStore()
	fail := func(reason string) (model.IDataRiverPayment, error) {
		// Never retry either remote POST after an unknown outcome.
		if err := model.UpdateIDataRiverCheckout(store, &row, map[string]any{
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
	if err := model.UpdateIDataRiverCheckout(store, &row, map[string]any{"provider_order_id": added.OrderID}); err != nil {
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
	if err := model.UpdateIDataRiverCheckout(store, &row, map[string]any{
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
	// The merchant's net (price minus iDataRiver's platform fee) must cover
	// the credited value; otherwise the surcharge no longer covers the fee.
	if r.Profit != "" {
		if !idataRiverMoney.MatchString(string(r.Profit)) {
			return false
		}
		minNet := decimal.NewFromInt(int64(row.Units))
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
