package service

import (
	"context"
	"testing"
	"time"

	"github.com/TranNgocPhuongHieu/LLM-gateway/common"
	"github.com/TranNgocPhuongHieu/LLM-gateway/model"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestBinancePollerStoresDepositsWithoutMatchingByAmount(t *testing.T) {
	oldDB, oldLog, oldType, oldRedis := model.DB, model.LOG_DB, common.MainDatabaseType(), common.RedisEnabled
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	model.DB, model.LOG_DB, common.RedisEnabled = db, db, false
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	t.Cleanup(func() {
		model.DB, model.LOG_DB, common.RedisEnabled = oldDB, oldLog, oldRedis
		common.SetDatabaseTypes(oldType, oldType)
		_ = conn.Close()
	})
	if err := db.AutoMigrate(&model.Option{}, &model.User{}, &model.TopUp{}, &model.BinanceTopUp{}, &model.BinanceDeposit{}, &model.BinancePollCheckpoint{}, &model.BinanceSettlementAudit{}, &model.Log{}); err != nil {
		t.Fatal(err)
	}
	if err := model.SaveBinanceConfig(model.BinanceConfig{Enabled: true, RealPollingEnabled: true, AutoSettlementEnabled: true, AccountScope: "main", MinUSDT: "10", MaxUSDT: "100", FeePercent: "0", BonusPercent: "10", USDTToVND: "26000", Networks: map[string]bool{BinanceNetworkBEP20: true, BinanceNetworkTRC20: true}, Addresses: map[string]string{BinanceNetworkBEP20: "0xgood", BinanceNetworkTRC20: "t-good"}, PollIntervalSeconds: 60, LateReconcileSeconds: 3600}); err != nil {
		t.Fatal(err)
	}
	if err := model.MarkBinanceAddressesVerified(); err != nil {
		t.Fatal(err)
	}
	user := model.User{Username: "worker-test", Password: "password", AffCode: "worker-aff-1"}
	if err := db.Create(&user).Error; err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC()
	// A legacy pending order with the exact amount must no longer be matched:
	// only a claim by transaction id may credit a deposit.
	topup := model.TopUp{UserId: user.Id, Amount: 260, Money: 260000, TradeNo: "BN-worker", PaymentMethod: "binance_usdt_BEP20", PaymentProvider: model.PaymentProviderBinance, Status: common.TopUpStatusPending, CreateTime: now.Unix()}
	if err := db.Create(&topup).Error; err != nil {
		t.Fatal(err)
	}
	order := model.BinanceTopUp{TopUpID: topup.Id, UserID: user.Id, RequestID: "worker-1", AccountScope: "main", TradeNo: topup.TradeNo, Network: model.BinanceNetworkBEP20, Coin: model.BinanceCoinUSDT, DepositAddress: "0xgood", AmountUnits: 10000000, AmountUSDT: "10.000000", RequestedAmountUnits: 10000000, AmountVND: 260000, Credits: 260, QuotaSnapshot: 1000, ExchangeRateSnapshot: "26000", FeePercentSnapshot: "0", BonusSnapshot: "0", Status: model.BinanceOrderPending, CreatedAt: now.Add(-time.Minute), ExpiresAt: now.Add(time.Hour), LateReconcileUntil: now.Add(time.Hour)}
	if err := db.Create(&order).Error; err != nil {
		t.Fatal(err)
	}
	mock := &MockBinanceWalletClient{Restrictions: BinanceAccountRestrictions{EnableReading: true, IPRestrict: true}, Networks: []BinanceNetworkConfig{{Coin: BinanceCoinUSDT, Network: "BSC", DepositEnable: true}, {Coin: BinanceCoinUSDT, Network: "TRX", DepositEnable: true}}, Addresses: map[string]BinanceDepositAddress{"BSC": {Coin: BinanceCoinUSDT, Network: "BSC", Address: "0xgood"}, "TRX": {Coin: BinanceCoinUSDT, Network: "TRX", Address: "t-good"}}, Deposits: []BinanceDepositRecord{
		{ProviderDepositID: "dep-worker", Coin: BinanceCoinUSDT, Network: "BSC", Address: "0xgood", AmountUnits: 10000000, Status: 1, InsertTime: now, ConfirmTimes: "20", TxID: "Off-chain transfer 4001"},
		{ProviderDepositID: "dep-worker-trx", Coin: BinanceCoinUSDT, Network: "TRX", Address: "t-good", AmountUnits: 20000000, Status: 1, InsertTime: now, ConfirmTimes: "20"},
		{ProviderDepositID: "dep-foreign", Coin: BinanceCoinUSDT, Network: "BSC", Address: "0xother", AmountUnits: 30000000, Status: 1, InsertTime: now, ConfirmTimes: "20"},
	}}
	poller := &BinancePoller{Client: mock, AccountScope: "main", Owner: "test-owner", Now: func() time.Time { return now }}
	if err := poller.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	statusOf := func(id string) model.BinanceDeposit {
		var d model.BinanceDeposit
		if err := db.Where("provider_deposit_id = ?", id).First(&d).Error; err != nil {
			t.Fatal(err)
		}
		return d
	}
	if d := statusOf("dep-worker"); d.MatchStatus != model.BinanceDepositUnmatched || d.MatchedOrderID != nil || d.TxID != "Off-chain transfer 4001" {
		t.Fatalf("deposit must be stored unmatched: %+v", d)
	}
	if d := statusOf("dep-worker-trx"); d.MatchStatus != model.BinanceDepositUnmatched {
		t.Fatalf("TRX deposit must be stored unmatched: %+v", d)
	}
	if d := statusOf("dep-foreign"); d.MatchStatus != model.BinanceDepositReview {
		t.Fatalf("deposit to another address must be held for review: %+v", d)
	}
	var orderAfter model.BinanceTopUp
	if err := db.First(&orderAfter, order.ID).Error; err != nil || orderAfter.Status != model.BinanceOrderPending || orderAfter.MatchedDepositID != nil {
		t.Fatalf("worker matched a legacy order by amount: %+v err=%v", orderAfter, err)
	}
	var userAfter model.User
	if err := db.First(&userAfter, user.Id).Error; err != nil || userAfter.Quota != 0 {
		t.Fatalf("worker credited without a claim: quota=%d err=%v", userAfter.Quota, err)
	}

	// Claim the deposit, then replay the overlap window: the replay must keep
	// the owner and settled state and must not credit again.
	claimed, err := model.ClaimBinanceDeposit(model.BinanceClaimInput{AccountScope: "main", DepositID: statusOf("dep-worker").ID, UserID: user.Id, AmountVND: 260000, Credits: 260, Quota: 1000, ExchangeRate: "26000", BonusPercent: "0"})
	if err != nil || claimed.Status != model.BinanceOrderPaid {
		t.Fatalf("claim failed: %+v err=%v", claimed, err)
	}
	if err := poller.PollOnce(context.Background()); err != nil {
		t.Fatal(err)
	}
	if d := statusOf("dep-worker"); d.MatchStatus != model.BinanceDepositSettled || d.MatchedOrderID == nil || *d.MatchedOrderID != claimed.ID {
		t.Fatalf("replay changed the claimed deposit: %+v", d)
	}
	if err := db.First(&userAfter, user.Id).Error; err != nil || userAfter.Quota != 1000 {
		t.Fatalf("unexpected quota after replay: %d err=%v", userAfter.Quota, err)
	}
}
