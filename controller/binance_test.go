package controller

import (
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TranNgocPhuongHieu/LLM-gateway/common"
	"github.com/TranNgocPhuongHieu/LLM-gateway/model"
	"github.com/TranNgocPhuongHieu/LLM-gateway/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

const binanceTestAddress = "0x00000000000000000000000000000000000000b1"

type binanceTestResponse struct {
	Success bool   `json:"success"`
	Message string `json:"message"`
	Data    struct {
		Status     string `json:"status"`
		TradeNo    string `json:"trade_no"`
		AmountUSDT string `json:"amount_usdt"`
		Credits    int64  `json:"credits"`
		Reason     string `json:"reason"`
	} `json:"data"`
}

func setupBinanceClaimTest(t *testing.T) *gorm.DB {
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
	general := operation_setting.GetGeneralSetting()
	oldDB, oldLog, oldRedis, oldType, oldDisplay := model.DB, model.LOG_DB, common.RedisEnabled, common.MainDatabaseType(), general.QuotaDisplayType
	model.DB, model.LOG_DB, common.RedisEnabled = db, db, false
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	general.QuotaDisplayType = operation_setting.QuotaDisplayTypeCustom
	t.Cleanup(func() {
		model.DB, model.LOG_DB, common.RedisEnabled = oldDB, oldLog, oldRedis
		common.SetDatabaseTypes(oldType, oldType)
		general.QuotaDisplayType = oldDisplay
		_ = conn.Close()
	})
	if err := db.AutoMigrate(&model.Option{}, &model.User{}, &model.TopUp{}, &model.BinanceTopUp{}, &model.BinanceDeposit{}, &model.BinanceSettlementAudit{}, &model.Log{}, &model.AuditLog{}); err != nil {
		t.Fatal(err)
	}
	cfg := model.DefaultBinanceConfig()
	cfg.Enabled, cfg.CheckoutEnabled, cfg.AddressesVerified, cfg.AutoSettlementEnabled = true, true, true, true
	cfg.RealPollingEnabled = false
	cfg.FeePercent = "2"
	cfg.MinUSDT, cfg.MaxUSDT = "10", "1000"
	cfg.Networks = map[string]bool{model.BinanceNetworkBEP20: true}
	cfg.Addresses = map[string]string{model.BinanceNetworkBEP20: binanceTestAddress}
	raw, err := json.Marshal(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&model.Option{Key: model.BinanceConfigOption, Value: string(raw)}).Error; err != nil {
		t.Fatal(err)
	}
	for id := 1; id <= 3; id++ {
		if err := db.Create(&model.User{Id: id, Username: "usdt-user-" + string(rune('0'+id)), AffCode: "usdt-aff-" + string(rune('0'+id))}).Error; err != nil {
			t.Fatal(err)
		}
	}
	return db
}

func createBinanceTestDeposit(t *testing.T, db *gorm.DB, providerID, txID, amountUSDT string, units int64, status int, matchStatus string) model.BinanceDeposit {
	t.Helper()
	deposit := model.BinanceDeposit{AccountScope: "main", ProviderDepositID: providerID, Coin: model.BinanceCoinUSDT, Network: model.BinanceNetworkBEP20, Address: binanceTestAddress, AmountUnits: units, AmountUSDT: amountUSDT, TxID: txID, Status: status, InsertTime: time.Now().Add(-time.Minute), DetectedAt: time.Now(), MatchStatus: matchStatus}
	if err := db.Create(&deposit).Error; err != nil {
		t.Fatal(err)
	}
	return deposit
}

func callBinance(t *testing.T, handler gin.HandlerFunc, userID int, path, body string) binanceTestResponse {
	t.Helper()
	router := gin.New()
	router.POST("/:trade_no", func(c *gin.Context) {
		c.Set("id", userID)
		c.Set("role", common.RoleRootUser)
		handler(c)
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", path, strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)
	var out binanceTestResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response %q: %v", rec.Body.String(), err)
	}
	return out
}

func claimBinance(t *testing.T, userID int, txID string) binanceTestResponse {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"tx_id": txID})
	return callBinance(t, ClaimBinanceTransaction, userID, "/claim", string(body))
}

func binanceUserQuota(t *testing.T, db *gorm.DB, userID int) int {
	t.Helper()
	var user model.User
	if err := db.First(&user, userID).Error; err != nil {
		t.Fatal(err)
	}
	return user.Quota
}

func TestClaimBinanceOffChainCreditsReceivedAmountWithoutFeeOnce(t *testing.T) {
	db := setupBinanceClaimTest(t)
	createBinanceTestDeposit(t, db, "dep-off", "Off-chain transfer 412345678", "20.040000", 20040000, model.BinanceDepositSuccess, model.BinanceDepositUnmatched)

	first := claimBinance(t, 1, " 412345678 ")
	if !first.Success || first.Data.Status != model.BinanceOrderPaid {
		t.Fatalf("claim was not credited: %+v", first)
	}
	// 20.04 USDT x 26,000 = 521,040 VND, tier 20-50 adds 10% = 573,144 VND.
	// The 2% fee in the configuration must not be applied.
	if first.Data.Credits != 573 || !strings.HasPrefix(first.Data.AmountUSDT, "20.04") {
		t.Fatalf("unexpected credit snapshot: %+v", first.Data)
	}
	quota := binanceUserQuota(t, db, 1)
	if quota <= 0 {
		t.Fatalf("user was not credited: %d", quota)
	}

	again := claimBinance(t, 1, "Off-chain transfer 412345678")
	if !again.Success || again.Data.TradeNo != first.Data.TradeNo || binanceUserQuota(t, db, 1) != quota {
		t.Fatalf("repeated claim must be idempotent: %+v quota=%d", again, binanceUserQuota(t, db, 1))
	}
	stolen := claimBinance(t, 2, "412345678")
	if stolen.Success || binanceUserQuota(t, db, 2) != 0 {
		t.Fatalf("another user claimed a used transaction: %+v", stolen)
	}
	var topup model.TopUp
	if err := db.Where("trade_no = ?", first.Data.TradeNo).First(&topup).Error; err != nil || topup.Status != common.TopUpStatusSuccess || topup.Amount != 573 {
		t.Fatalf("top-up row not settled: %+v err=%v", topup, err)
	}
	var audits int64
	db.Model(&model.BinanceSettlementAudit{}).Count(&audits)
	if audits != 1 {
		t.Fatalf("expected one settlement audit, got %d", audits)
	}
}

func TestClaimBinanceOnChainWaitsForAdminApproval(t *testing.T) {
	db := setupBinanceClaimTest(t)
	hash := "0x" + strings.Repeat("ab", 32)
	createBinanceTestDeposit(t, db, "dep-chain", hash, "50.000000", 50000000, model.BinanceDepositSuccess, model.BinanceDepositUnmatched)

	claim := claimBinance(t, 1, "https://bscscan.com/tx/0x"+strings.ToUpper(hash[2:]))
	if !claim.Success || claim.Data.Status != model.BinanceOrderReview || claim.Data.Reason != binanceOnChainReviewReason {
		t.Fatalf("on-chain claim must wait for review: %+v", claim)
	}
	if binanceUserQuota(t, db, 1) != 0 {
		t.Fatal("on-chain claim credited before approval")
	}
	if other := claimBinance(t, 2, hash); other.Success {
		t.Fatalf("a claimed transaction must stay owned while in review: %+v", other)
	}

	approved := callBinance(t, BinanceAdminApprove, 3, "/"+claim.Data.TradeNo, "")
	if !approved.Success || approved.Data.Status != model.BinanceOrderPaid {
		t.Fatalf("approval failed: %+v", approved)
	}
	quota := binanceUserQuota(t, db, 1)
	if quota <= 0 {
		t.Fatal("approval did not credit the user")
	}
	if again := callBinance(t, BinanceAdminApprove, 3, "/"+claim.Data.TradeNo, ""); again.Success || binanceUserQuota(t, db, 1) != quota {
		t.Fatalf("second approval must not credit again: %+v", again)
	}
}

func TestClaimBinanceBelowMinimumRejectThenAssign(t *testing.T) {
	db := setupBinanceClaimTest(t)
	deposit := createBinanceTestDeposit(t, db, "dep-small", "Off-chain transfer 499999999", "5.000000", 5000000, model.BinanceDepositSuccess, model.BinanceDepositUnmatched)

	claim := claimBinance(t, 1, "499999999")
	if !claim.Success || claim.Data.Status != model.BinanceOrderReview || claim.Data.Reason != "amount below minimum" {
		t.Fatalf("below-minimum claim must wait for review: %+v", claim)
	}
	rejected := callBinance(t, BinanceAdminReject, 3, "/"+claim.Data.TradeNo, `{"reason":"wrong account"}`)
	if !rejected.Success {
		t.Fatalf("reject failed: %+v", rejected)
	}
	var released model.BinanceDeposit
	if err := db.First(&released, deposit.ID).Error; err != nil || released.MatchStatus != model.BinanceDepositUnmatched || released.MatchedOrderID != nil {
		t.Fatalf("deposit not released: %+v err=%v", released, err)
	}
	var topup model.TopUp
	if err := db.Where("trade_no = ?", claim.Data.TradeNo).First(&topup).Error; err != nil || topup.Status != common.TopUpStatusFailed {
		t.Fatalf("rejected top-up not failed: %+v err=%v", topup, err)
	}

	router := gin.New()
	router.POST("/deposits/:id/assign", func(c *gin.Context) {
		c.Set("id", 3)
		c.Set("role", common.RoleRootUser)
		BinanceAdminAssignDeposit(c)
	})
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("POST", "/deposits/"+itoa(deposit.ID)+"/assign", strings.NewReader(`{"user_id":2,"reason":"customer sent from a friend"}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)
	var assigned binanceTestResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &assigned); err != nil {
		t.Fatal(err)
	}
	if !assigned.Success || assigned.Data.Status != model.BinanceOrderPaid || assigned.Data.Credits != 130 {
		t.Fatalf("assignment failed: %+v", assigned)
	}
	if binanceUserQuota(t, db, 1) != 0 || binanceUserQuota(t, db, 2) <= 0 {
		t.Fatal("assignment credited the wrong user")
	}
}

func TestClaimBinanceRejectsUnknownUnconfirmedAndForeignDeposits(t *testing.T) {
	db := setupBinanceClaimTest(t)
	createBinanceTestDeposit(t, db, "dep-wait", "Off-chain transfer 400000001", "20.000000", 20000000, 0, model.BinanceDepositUnmatched)
	createBinanceTestDeposit(t, db, "dep-foreign", "Off-chain transfer 400000002", "20.000000", 20000000, model.BinanceDepositSuccess, model.BinanceDepositReview)

	if got := claimBinance(t, 1, "not a transaction"); got.Success {
		t.Fatalf("invalid id accepted: %+v", got)
	}
	if got := claimBinance(t, 1, "400000009"); !got.Success || got.Data.Status != "not_found" {
		t.Fatalf("unknown id must report not_found: %+v", got)
	}
	if got := claimBinance(t, 1, "400000001"); !got.Success || got.Data.Status != "confirming" {
		t.Fatalf("unconfirmed deposit must report confirming: %+v", got)
	}
	if got := claimBinance(t, 1, "400000002"); got.Success {
		t.Fatalf("deposit to a foreign address was claimable: %+v", got)
	}
	if binanceUserQuota(t, db, 1) != 0 {
		t.Fatal("rejected claims credited the user")
	}
	var orders int64
	db.Model(&model.BinanceTopUp{}).Count(&orders)
	if orders != 0 {
		t.Fatalf("rejected claims created %d orders", orders)
	}
}

func TestManualCompleteTopUpRefusesBinanceOrders(t *testing.T) {
	db := setupBinanceClaimTest(t)
	topup := model.TopUp{UserId: 1, Amount: 572, Money: 520000, TradeNo: "BN-manual", PaymentMethod: "binance_usdt_BEP20", PaymentProvider: model.PaymentProviderBinance, Status: common.TopUpStatusPending, CreateTime: time.Now().Unix()}
	if err := db.Create(&topup).Error; err != nil {
		t.Fatal(err)
	}
	if err := model.ManualCompleteTopUp("BN-manual", "127.0.0.1"); err == nil {
		t.Fatal("manual completion of a Binance order must be refused")
	}
	if binanceUserQuota(t, db, 1) != 0 {
		t.Fatal("manual completion credited a Binance order")
	}
}

func itoa(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}
