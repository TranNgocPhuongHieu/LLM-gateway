package controller

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"time"

	"github.com/TranNgocPhuongHieu/LLM-gateway/common"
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
	var req struct {
		ID string `json:"id"`
	}
	if err := decodeIDataRiverBody(c, 128<<10, &req, false); err != nil || !service.ValidIDataRiverID(req.ID) {
		c.Status(http.StatusBadRequest)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 3*time.Second)
	defer cancel()
	if err := provider.QueueCallback(ctx, req.ID); err != nil {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	// Do not reveal whether the supplied provider order ID belongs to us.
	c.Status(http.StatusOK)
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
