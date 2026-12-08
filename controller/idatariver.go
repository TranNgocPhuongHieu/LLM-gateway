package controller

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/TranNgocPhuongHieu/LLM-gateway/common"
	"github.com/TranNgocPhuongHieu/LLM-gateway/logger"
	"github.com/TranNgocPhuongHieu/LLM-gateway/model"
	"github.com/TranNgocPhuongHieu/LLM-gateway/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func idataRiverOrderView(p model.IDataRiverPayment) gin.H {
	view := gin.H{
		"trade_no": p.TradeNo, "status": p.Status, "method": p.Method,
		"amount_usd": p.Units, "credits": p.Credits, "unit_price_usd": p.UnitPriceUSD, "price_usd": p.PriceUSD,
		"surcharge_percent": p.SurchargePercent, "surcharge_usd": p.SurchargeUSD,
		"payment_fee_percent": p.PaymentFeePercent,
		"payment_fee_usd":     p.PaymentFeeUSD, "total_usd": p.TotalUSD, "exchange_rate": p.ExchangeRate,
		"pay_amount": p.PayAmount, "pay_currency": p.PayCurrency,
	}
	if p.Status == model.IDataRiverPending {
		view["pay_url"] = p.PayURL
	}
	return view
}

func CreateIDataRiverOrder(c *gin.Context) {
	if mediaType, _, err := mime.ParseMediaType(c.GetHeader("Content-Type")); err != nil || mediaType != "application/json" {
		c.Status(http.StatusUnsupportedMediaType)
		return
	}
	var req struct {
		Method    string `json:"method"`
		RequestID string `json:"request_id"`
		AmountUSD int    `json:"amount_usd"`
	}
	if err := decodeIDataRiverBody(c, 4096, &req, true); err != nil {
		common.ApiError(c, service.ErrIDataRiverRequest)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 18*time.Second)
	defer cancel()
	p, err := service.IDataRiverFromEnv().CreateCheckout(ctx, c.GetInt("id"), req.Method, req.RequestID, req.AmountUSD)
	switch {
	case err == nil:
		common.ApiSuccess(c, idataRiverOrderView(p))
	case errors.Is(err, service.ErrIDataRiverRequest), errors.Is(err, service.ErrIDataRiverDisabled),
		errors.Is(err, model.ErrTopUpQuotaLimitExceeded), errors.Is(err, model.ErrInvalidTopUpQuota):
		common.ApiError(c, err)
	default:
		common.SysError("iDataRiver checkout failed locally")
		common.ApiErrorMsg(c, "Unable to prepare iDataRiver checkout")
	}
}

func GetIDataRiverOrder(c *gin.Context) {
	tradeNo := c.Param("trade_no")
	if c.GetInt("id") <= 0 || len(tradeNo) != 36 || tradeNo[:4] != "IDR_" || !service.ValidIDataRiverID(tradeNo) {
		c.Status(http.StatusNotFound)
		return
	}
	p, err := model.GetIDataRiverPayment(c.Request.Context(), tradeNo, c.GetInt("id"))
	switch {
	case err == nil:
		common.ApiSuccess(c, idataRiverOrderView(p))
	case errors.Is(err, gorm.ErrRecordNotFound):
		c.Status(http.StatusNotFound)
	default:
		common.ApiErrorMsg(c, "Unable to read iDataRiver order")
	}
}

func IDataRiverWebhook(c *gin.Context) {
	provider := service.IDataRiverFromEnv()
	if !provider.CanReconcile() {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	var body json.RawMessage
	if err := decodeIDataRiverBody(c, 128<<10, &body, false); err != nil {
		c.Status(http.StatusBadRequest)
		return
	}
	id, ok := idataRiverCallbackOrderID(body)
	if !ok {
		// Key names only, never values: enough to adapt to the real envelope.
		logger.LogWarn(c.Request.Context(), "iDataRiver callback without a usable order id: %s", describeIDataRiverCallback(body))
		c.Status(http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
	defer cancel()
	if err := provider.QueueCallback(ctx, id); err != nil {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	// Do not reveal whether the supplied provider order ID belongs to us.
	c.Status(http.StatusOK)
}

// iDataRiver documents the callback only as "the order data" (fields as in
// order/info). A live callback carried no top-level "id", so the ID is also
// looked up in the usual envelopes. The callback is unsigned: the ID is only a
// hint to re-check a known order through the API and its receipt.
var (
	idataRiverCallbackIDKeys      = []string{"id", "_id", "orderId"}
	idataRiverCallbackWrapperKeys = []string{"result", "data", "order"}
)

func idataRiverCallbackOrderID(body json.RawMessage) (string, bool) {
	// Tolerate a body that is the order JSON encoded once more as a string.
	var inner string
	if json.Unmarshal(body, &inner) == nil {
		body = json.RawMessage(inner)
	}
	var top map[string]json.RawMessage
	if json.Unmarshal(body, &top) != nil {
		return "", false
	}
	objects := []map[string]json.RawMessage{top}
	for _, key := range idataRiverCallbackWrapperKeys {
		var nested map[string]json.RawMessage
		if raw, ok := top[key]; ok && json.Unmarshal(raw, &nested) == nil {
			objects = append(objects, nested)
		}
	}
	found := ""
	for _, obj := range objects {
		for _, key := range idataRiverCallbackIDKeys {
			var id string
			if raw, ok := obj[key]; !ok || json.Unmarshal(raw, &id) != nil || !service.ValidIDataRiverID(id) {
				continue
			}
			if found != "" && found != id {
				return "", false
			}
			found = id
		}
	}
	return found, found != ""
}

// describeIDataRiverCallback summarises a callback's shape without values.
func describeIDataRiverCallback(body json.RawMessage) string {
	var inner string
	prefix := ""
	if json.Unmarshal(body, &inner) == nil {
		body, prefix = json.RawMessage(inner), "string-encoded "
	}
	var top map[string]json.RawMessage
	if json.Unmarshal(body, &top) != nil {
		return prefix + "non-object body"
	}
	keys := make([]string, 0, len(top))
	for key, raw := range top {
		name := safeIDataRiverKey(key)
		var nested map[string]json.RawMessage
		if json.Unmarshal(raw, &nested) == nil {
			name += "{" + strconv.Itoa(len(nested)) + "}"
		}
		keys = append(keys, name)
	}
	sort.Strings(keys)
	if len(keys) > 40 {
		keys = append(keys[:40], "...")
	}
	return prefix + "object keys=[" + strings.Join(keys, ",") + "]"
}

func safeIDataRiverKey(key string) string {
	out := make([]rune, 0, 32)
	for _, r := range key {
		if len(out) == 32 {
			break
		}
		if r == '_' || r == '-' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' {
			out = append(out, r)
		} else {
			out = append(out, '?')
		}
	}
	return string(out)
}

func decodeIDataRiverBody(c *gin.Context, limit int64, dst any, strict bool) error {
	d := json.NewDecoder(http.MaxBytesReader(c.Writer, c.Request.Body, limit))
	if strict {
		d.DisallowUnknownFields()
	}
	if err := d.Decode(dst); err != nil {
		return err
	}
	if err := d.Decode(new(json.RawMessage)); err != io.EOF {
		return service.ErrIDataRiverRequest
	}
	return nil
}
