package controller

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/TranNgocPhuongHieu/LLM-gateway/common"
	"github.com/TranNgocPhuongHieu/LLM-gateway/model"
	"github.com/TranNgocPhuongHieu/LLM-gateway/service"
	"github.com/TranNgocPhuongHieu/LLM-gateway/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
)

type binanceClaimRequest struct {
	TxID string `json:"tx_id" binding:"required"`
}

type binanceAssignRequest struct {
	UserID int    `json:"user_id" binding:"required"`
	Reason string `json:"reason" binding:"required"`
}

type binanceRejectRequest struct {
	Reason string `json:"reason" binding:"required"`
}

const binanceOnChainReviewReason = "on-chain transaction requires administrator approval"

func binanceCheckoutAvailable(cfg model.BinanceConfig, userID int) bool {
	return cfg.Enabled && cfg.AddressesVerified && (cfg.CheckoutEnabled || service.IsBinanceCanaryUser(userID))
}

func BinancePublicConfig(c *gin.Context) {
	cfg, err := model.GetBinanceConfig()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"enabled": cfg.Enabled && cfg.CheckoutEnabled && cfg.AddressesVerified, "min_usdt": cfg.MinUSDT, "max_usdt": cfg.MaxUSDT, "networks": cfg.Networks})
}

// binanceClaimPoll throttles the on-demand deposit poll a claim may trigger
// when Binance has reported the deposit but the worker has not stored it yet.
var binanceClaimPoll struct {
	sync.Mutex
	last time.Time
}

func pollBinanceForClaim(ctx context.Context, cfg model.BinanceConfig) {
	if !cfg.RealPollingEnabled || !binanceClaimPoll.TryLock() {
		return
	}
	defer binanceClaimPoll.Unlock()
	if time.Since(binanceClaimPoll.last) < 15*time.Second {
		return
	}
	binanceClaimPoll.last = time.Now()
	clientCfg, err := service.BinanceHTTPClientConfigFromEnv()
	if err != nil {
		return
	}
	client, err := service.NewBinanceHTTPClient(clientCfg)
	if err != nil {
		return
	}
	pollCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	poller := &service.BinancePoller{Client: client, AccountScope: cfg.AccountScope, Owner: "claim"}
	if err := poller.PollOnce(pollCtx); err != nil {
		model.LogBinanceWorkerError(err)
	}
}

func binanceClaimQuote(cfg model.BinanceConfig, deposit model.BinanceDeposit) (service.Quote, error) {
	return service.BinanceClaimQuote(cfg, deposit.AmountUSDT, decimal.NewFromFloat(common.QuotaPerUnit).String(), binanceVNDPerUSD())
}

func binanceDepositConfirmed(cfg model.BinanceConfig, deposit model.BinanceDeposit) bool {
	if deposit.Status != model.BinanceDepositSuccess {
		return false
	}
	if cfg.ConfirmationMinimum <= 0 {
		return true
	}
	var confirmations int
	_, _ = fmt.Sscanf(deposit.ConfirmTimes, "%d", &confirmations)
	return confirmations >= cfg.ConfirmationMinimum
}

func binanceClaimResponse(order *model.BinanceTopUp) gin.H {
	return gin.H{"status": order.Status, "trade_no": order.TradeNo, "network": order.Network, "amount_usdt": order.AmountUSDT, "credits": order.Credits, "reason": order.VerificationReason}
}

// ClaimBinanceTransaction credits the deposit a customer identifies by its
// transaction id. The amount always comes from Binance deposit history.
func ClaimBinanceTransaction(c *gin.Context) {
	var req binanceClaimRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorMsg(c, "invalid transaction id")
		return
	}
	cfg, err := model.GetBinanceConfig()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	userID := c.GetInt("id")
	if !binanceCheckoutAvailable(cfg, userID) {
		common.ApiErrorMsg(c, "Binance top-up is unavailable")
		return
	}
	if operation_setting.GetQuotaDisplayType() != operation_setting.QuotaDisplayTypeCustom {
		common.ApiErrorMsg(c, "Binance top-up requires custom credit currency")
		return
	}
	txID, onChain, err := service.NormalizeBinanceTxID(req.TxID)
	if err != nil {
		common.ApiErrorMsg(c, "invalid transaction id")
		return
	}
	deposits, err := model.FindBinanceDepositsByTxID(cfg.AccountScope, txID)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if len(deposits) == 0 {
		pollBinanceForClaim(c.Request.Context(), cfg)
		if deposits, err = model.FindBinanceDepositsByTxID(cfg.AccountScope, txID); err != nil {
			common.ApiError(c, err)
			return
		}
	}
	if len(deposits) == 0 {
		common.ApiSuccess(c, gin.H{"status": "not_found"})
		return
	}
	if len(deposits) > 1 {
		common.ApiErrorMsg(c, model.ErrBinanceDepositAmbiguous.Error())
		return
	}
	deposit := deposits[0]
	if deposit.MatchedOrderID == nil {
		if deposit.MatchStatus != model.BinanceDepositUnmatched {
			common.ApiErrorMsg(c, "this transaction cannot be claimed automatically; contact the administrator")
			return
		}
		if !binanceDepositConfirmed(cfg, deposit) {
			common.ApiSuccess(c, gin.H{"status": "confirming", "network": deposit.Network, "amount_usdt": deposit.AmountUSDT})
			return
		}
	}
	quote, err := binanceClaimQuote(cfg, deposit)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	reason := ""
	switch {
	case onChain:
		reason = binanceOnChainReviewReason
	case service.BinanceAmountOutsideLimits(cfg, deposit.AmountUSDT) != "":
		reason = service.BinanceAmountOutsideLimits(cfg, deposit.AmountUSDT)
	case !service.BinanceTravelRuleCleared(deposit.TravelRuleStatus):
		reason = "travel rule status is not complete"
	case !cfg.AutoSettlementEnabled:
		reason = "automatic settlement is disabled"
	}
	order, err := model.ClaimBinanceDeposit(model.BinanceClaimInput{AccountScope: cfg.AccountScope, DepositID: deposit.ID, UserID: userID, AmountVND: quote.AmountVND, Credits: quote.Credits, Quota: int(quote.Quota), ExchangeRate: quote.USDTToVND, BonusPercent: quote.BonusPercent, Review: reason != "", ReviewReason: reason})
	switch {
	case errors.Is(err, model.ErrBinanceDepositUsed):
		common.ApiErrorMsg(c, "this transaction was already used")
		return
	case errors.Is(err, model.ErrBinanceDepositPending):
		common.ApiSuccess(c, gin.H{"status": "confirming", "network": deposit.Network, "amount_usdt": deposit.AmountUSDT})
		return
	case err != nil:
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, binanceClaimResponse(order))
}

func GetBinanceOrder(c *gin.Context) {
	order, err := model.GetBinanceTopUp(c.Param("trade_no"))
	if err != nil || order.UserID != c.GetInt("id") {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	common.ApiSuccess(c, gin.H{"trade_no": order.TradeNo, "network": order.Network, "coin": order.Coin, "address": order.DepositAddress, "amount_usdt": order.AmountUSDT, "amount_vnd": order.AmountVND, "credits": order.Credits, "status": order.Status, "reason": order.VerificationReason, "expires_at": order.ExpiresAt, "paid_at": order.PaidAt})
}

func GetBinanceAdminConfig(c *gin.Context) {
	cfg, err := model.GetBinanceConfig()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, cfg)
}
func UpdateBinanceAdminConfig(c *gin.Context) {
	var cfg model.BinanceConfig
	if err := c.ShouldBindJSON(&cfg); err != nil {
		common.ApiErrorMsg(c, "invalid Binance configuration")
		return
	}
	if err := model.SaveBinanceConfig(cfg); err != nil {
		common.ApiError(c, err)
		return
	}
	model.RecordOperationAuditLog(c.GetInt("id"), c.GetInt("role"), "Updated Binance USDT payment configuration", c.ClientIP(), "binance.config.update", map[string]any{"enabled": cfg.Enabled, "checkout_enabled": cfg.CheckoutEnabled, "real_polling_enabled": cfg.RealPollingEnabled, "auto_settlement_enabled": cfg.AutoSettlementEnabled}, nil, nil, c)
	common.ApiSuccess(c, gin.H{"saved": true})
}

func BinanceDiagnostic(c *gin.Context) {
	if !service.DefaultBinanceFeatureFlags.MockMode && !service.DefaultBinanceFeatureFlags.RealPollingEnabled {
		common.ApiErrorMsg(c, "real Binance diagnostic is disabled")
		return
	}
	cfg, err := service.BinanceHTTPClientConfigFromEnv()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	client, err := service.NewBinanceHTTPClient(cfg)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 20*time.Second)
	defer cancel()
	restrictions, err := client.AccountRestrictions(ctx)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if err := service.ValidateReadOnlyRestrictions(restrictions); err != nil {
		common.ApiError(c, err)
		return
	}
	networks, err := client.CapitalConfig(ctx)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	appCfg, err := model.GetBinanceConfig()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	checks := make([]gin.H, 0)
	for _, uiNetwork := range []string{model.BinanceNetworkBEP20, model.BinanceNetworkTRC20} {
		if !appCfg.Networks[uiNetwork] {
			continue
		}
		providerNetwork, mapErr := service.BinanceNetworkCode(uiNetwork)
		if mapErr != nil {
			common.ApiError(c, mapErr)
			return
		}
		address, addrErr := client.DepositAddress(ctx, service.BinanceCoinUSDT, providerNetwork)
		if addrErr != nil {
			common.ApiError(c, addrErr)
			return
		}
		var networkConfig service.BinanceNetworkConfig
		for _, candidate := range networks {
			if candidate.Coin == service.BinanceCoinUSDT && candidate.Network == providerNetwork {
				networkConfig = candidate
				break
			}
		}
		if err := service.ValidateBinanceNetworkAddress(networkConfig, address, providerNetwork, appCfg.Addresses[uiNetwork]); err != nil {
			common.ApiError(c, err)
			return
		}
		checks = append(checks, gin.H{"network": uiNetwork, "provider_network": providerNetwork, "address_verified": true})
	}
	if err := model.MarkBinanceAddressesVerified(); err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"read_only": true, "ip_restricted": restrictions.IPRestrict, "networks": networks, "address_checks": checks})
}

func BinanceAdminReconcile(c *gin.Context) {
	tradeNo := c.Param("trade_no")
	order, err := model.GetBinanceTopUp(tradeNo)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if order.Status == model.BinanceOrderPaid {
		common.ApiSuccess(c, gin.H{"status": order.Status, "already_settled": true})
		return
	}
	cfg, err := model.GetBinanceConfig()
	if err != nil || !cfg.RealPollingEnabled {
		common.ApiErrorMsg(c, "real Binance polling is disabled")
		return
	}
	clientCfg, err := service.BinanceHTTPClientConfigFromEnv()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	client, err := service.NewBinanceHTTPClient(clientCfg)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	poller := &service.BinancePoller{Client: client, AccountScope: cfg.AccountScope, Owner: "admin-reconcile"}
	if err := poller.PollOnce(c.Request.Context()); err != nil {
		common.ApiError(c, err)
		return
	}
	updated, _ := model.GetBinanceTopUp(tradeNo)
	model.RecordOperationAuditLog(c.GetInt("id"), c.GetInt("role"), "Reconciled Binance USDT order", c.ClientIP(), "binance.order.reconcile", map[string]any{"trade_no": tradeNo, "status": updated.Status}, nil, nil, c)
	common.ApiSuccess(c, gin.H{"status": updated.Status, "trade_no": tradeNo})
}

func BinanceAdminReview(c *gin.Context) {
	var request struct {
		Reason string `json:"reason"`
	}
	if err := c.ShouldBindJSON(&request); err != nil || strings.TrimSpace(request.Reason) == "" {
		common.ApiErrorMsg(c, "review reason is required")
		return
	}
	if err := model.MarkBinanceReview(c.Param("trade_no"), request.Reason); err != nil {
		common.ApiError(c, err)
		return
	}
	model.RecordOperationAuditLog(c.GetInt("id"), c.GetInt("role"), "Marked Binance USDT order for manual review", c.ClientIP(), "binance.order.review", map[string]any{"trade_no": c.Param("trade_no")}, nil, nil, c)
	common.ApiSuccess(c, gin.H{"status": model.BinanceOrderReview})
}

// binanceVNDPerUSD returns the site's display rate used to turn credited VND
// into wallet quota, matching the SePay conversion.
func binanceVNDPerUSD() string {
	return decimal.NewFromFloat(operation_setting.GetUsdToCurrencyRate(operation_setting.USDExchangeRate)).String()
}

// BinanceAdminApprove credits a claimed USDT order held for review.
func BinanceAdminApprove(c *gin.Context) {
	order, err := model.ApproveBinanceClaim(c.Param("trade_no"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	model.RecordOperationAuditLog(c.GetInt("id"), c.GetInt("role"), "Approved Binance USDT claim", c.ClientIP(), "binance.claim.approve", map[string]any{"trade_no": order.TradeNo, "user_id": order.UserID, "amount_usdt": order.AmountUSDT, "credits": order.Credits}, nil, nil, c)
	common.ApiSuccess(c, binanceClaimResponse(order))
}

// BinanceAdminReject voids a claimed USDT order held for review and releases
// its deposit for reassignment.
func BinanceAdminReject(c *gin.Context) {
	var req binanceRejectRequest
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.Reason) == "" {
		common.ApiErrorMsg(c, "review reason is required")
		return
	}
	if err := model.RejectBinanceClaim(c.Param("trade_no"), strings.TrimSpace(req.Reason)); err != nil {
		common.ApiError(c, err)
		return
	}
	model.RecordOperationAuditLog(c.GetInt("id"), c.GetInt("role"), "Rejected Binance USDT claim", c.ClientIP(), "binance.claim.reject", map[string]any{"trade_no": c.Param("trade_no"), "reason": req.Reason}, nil, nil, c)
	common.ApiSuccess(c, gin.H{"status": model.BinanceOrderVoided})
}

// BinanceAdminCancel closes an unpaid USDT order that holds no deposit.
func BinanceAdminCancel(c *gin.Context) {
	if err := model.AdminCancelBinanceTopUp(c.Param("trade_no")); err != nil {
		common.ApiError(c, err)
		return
	}
	model.RecordOperationAuditLog(c.GetInt("id"), c.GetInt("role"), "Cancelled Binance USDT order", c.ClientIP(), "binance.order.cancel", map[string]any{"trade_no": c.Param("trade_no")}, nil, nil, c)
	common.ApiSuccess(c, gin.H{"status": model.BinanceOrderVoided})
}

// BinanceAdminVoidDeposit removes an unclaimed deposit from the assignment
// list.
func BinanceAdminVoidDeposit(c *gin.Context) {
	depositID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || depositID <= 0 {
		common.ApiErrorMsg(c, "invalid deposit id")
		return
	}
	cfg, err := model.GetBinanceConfig()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if err := model.AdminVoidBinanceDeposit(cfg.AccountScope, depositID); err != nil {
		common.ApiError(c, err)
		return
	}
	model.RecordOperationAuditLog(c.GetInt("id"), c.GetInt("role"), "Voided Binance USDT deposit", c.ClientIP(), "binance.deposit.void", map[string]any{"deposit_id": depositID}, nil, nil, c)
	common.ApiSuccess(c, gin.H{"status": model.BinanceDepositVoided})
}

// BinanceAdminUnclaimedDeposits lists successful deposits no order owns.
func BinanceAdminUnclaimedDeposits(c *gin.Context) {
	cfg, err := model.GetBinanceConfig()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	deposits, err := model.ListUnclaimedBinanceDeposits(cfg.AccountScope, 100)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	items := make([]gin.H, 0, len(deposits))
	for _, d := range deposits {
		items = append(items, gin.H{"id": d.ID, "network": d.Network, "amount_usdt": d.AmountUSDT, "tx_id": d.TxID, "insert_time": d.InsertTime})
	}
	common.ApiSuccess(c, items)
}

// BinanceAdminAssignDeposit credits an unclaimed deposit to a user chosen by
// a root administrator, for customers who did not or could not claim it.
func BinanceAdminAssignDeposit(c *gin.Context) {
	var req binanceAssignRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.UserID <= 0 || strings.TrimSpace(req.Reason) == "" {
		common.ApiErrorMsg(c, "user_id and reason are required")
		return
	}
	depositID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || depositID <= 0 {
		common.ApiErrorMsg(c, "invalid deposit id")
		return
	}
	cfg, err := model.GetBinanceConfig()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	var deposit model.BinanceDeposit
	if err := model.DB.Where("id = ? AND account_scope = ?", depositID, cfg.AccountScope).First(&deposit).Error; err != nil {
		common.ApiErrorMsg(c, model.ErrBinanceDepositNotFound.Error())
		return
	}
	if deposit.MatchedOrderID != nil || deposit.MatchStatus != model.BinanceDepositUnmatched {
		common.ApiErrorMsg(c, "this transaction was already used")
		return
	}
	quote, err := binanceClaimQuote(cfg, deposit)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	reason := "assigned by administrator: " + strings.TrimSpace(req.Reason)
	if len(reason) > 255 {
		reason = reason[:255]
	}
	order, err := model.ClaimBinanceDeposit(model.BinanceClaimInput{AccountScope: cfg.AccountScope, DepositID: deposit.ID, UserID: req.UserID, AmountVND: quote.AmountVND, Credits: quote.Credits, Quota: int(quote.Quota), ExchangeRate: quote.USDTToVND, BonusPercent: quote.BonusPercent, ReviewReason: reason})
	if err != nil {
		common.ApiError(c, err)
		return
	}
	model.RecordOperationAuditLog(c.GetInt("id"), c.GetInt("role"), "Assigned Binance USDT deposit", c.ClientIP(), "binance.deposit.assign", map[string]any{"deposit_id": deposit.ID, "user_id": req.UserID, "amount_usdt": deposit.AmountUSDT, "credits": order.Credits, "reason": req.Reason}, nil, nil, c)
	common.ApiSuccess(c, binanceClaimResponse(order))
}
