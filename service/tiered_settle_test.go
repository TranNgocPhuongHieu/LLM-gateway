package service

import (
	"fmt"
	"math"
	"math/rand"
	"testing"
	"time"

	"github.com/TranNgocPhuongHieu/LLM-gateway/common"
	"github.com/TranNgocPhuongHieu/LLM-gateway/model"
	"github.com/TranNgocPhuongHieu/LLM-gateway/pkg/billingexpr"
	relaycommon "github.com/TranNgocPhuongHieu/LLM-gateway/relay/common"
	"github.com/TranNgocPhuongHieu/LLM-gateway/relaykit/dto"
	"github.com/TranNgocPhuongHieu/LLM-gateway/types"
	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// truncate installs an isolated in-memory database for tests that exercise
// wallet-backed tiered billing. It never touches the application's database.
func truncate(t *testing.T) {
	t.Helper()
	originalDB := model.DB
	originalRedis, originalBatch := common.RedisEnabled, common.BatchUpdateEnabled
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:tiered-settle-%p?mode=memory&cache=shared", t)), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&model.User{}))
	model.DB = db
	common.RedisEnabled, common.BatchUpdateEnabled = false, false
	t.Cleanup(func() {
		deadline := time.Now().Add(2 * time.Second)
		for gopool.WorkerCount() != 0 && time.Now().Before(deadline) {
			time.Sleep(time.Millisecond)
		}
		model.DB = originalDB
		common.RedisEnabled, common.BatchUpdateEnabled = originalRedis, originalBatch
		if sqlDB, err := db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
}

func seedUser(t *testing.T, id, quota int) {
	t.Helper()
	require.NoError(t, model.DB.Create(&model.User{
		Id: id, Username: fmt.Sprintf("tiered-%d", id), AffCode: fmt.Sprintf("tiered-%d", id), Quota: quota,
	}).Error)
}

// Claude Sonnet-style tiered expression: standard vs long-context
const sonnetTieredExpr = `p <= 200000 ? tier("standard", p * 1.5 + c * 7.5) : tier("long_context", p * 3 + c * 11.25)`

// Simple flat expression
const flatExpr = `tier("default", p * 2 + c * 10)`

// Expression with cache tokens
const cacheExpr = `tier("default", p * 2 + c * 10 + cr * 0.2 + cc * 2.5 + cc1h * 4)`

// Expression with request probes
const probeExpr = `param("service_tier") == "fast" ? tier("fast", p * 4 + c * 20) : tier("normal", p * 2 + c * 10)`

const testQuotaPerUnit = 500_000.0

func makeSnapshot(expr string, groupRatio float64, estPrompt, estCompletion int) *billingexpr.BillingSnapshot {
	return &billingexpr.BillingSnapshot{
		BillingMode:               "tiered_expr",
		ExprString:                expr,
		ExprHash:                  billingexpr.ExprHashString(expr),
		GroupRatio:                groupRatio,
		EstimatedPromptTokens:     estPrompt,
		EstimatedCompletionTokens: estCompletion,
		QuotaPerUnit:              testQuotaPerUnit,
	}
}

func makeRelayInfo(expr string, groupRatio float64, estPrompt, estCompletion int) *relaycommon.RelayInfo {
	snap := makeSnapshot(expr, groupRatio, estPrompt, estCompletion)
	cost, trace, _ := billingexpr.RunExpr(expr, billingexpr.TokenParams{P: float64(estPrompt), C: float64(estCompletion)})
	quotaBeforeGroup := cost / 1_000_000 * testQuotaPerUnit
	snap.EstimatedQuotaBeforeGroup = quotaBeforeGroup
	snap.EstimatedQuotaAfterGroup = billingexpr.QuotaRound(quotaBeforeGroup * groupRatio)
	snap.EstimatedTier = trace.MatchedTier
	return &relaycommon.RelayInfo{
		TieredBillingSnapshot: snap,
		FinalPreConsumedQuota: snap.EstimatedQuotaAfterGroup,
	}
}

// ---------------------------------------------------------------------------
// Existing tests (preserved)
// ---------------------------------------------------------------------------

func TestTryTieredSettleUsesFrozenRequestInput(t *testing.T) {
	exprStr := `param("service_tier") == "fast" ? tier("fast", p * 2) : tier("normal", p)`
	relayInfo := &relaycommon.RelayInfo{
		TieredBillingSnapshot: &billingexpr.BillingSnapshot{
			BillingMode:               "tiered_expr",
			ExprString:                exprStr,
			ExprHash:                  billingexpr.ExprHashString(exprStr),
			GroupRatio:                1.0,
			EstimatedPromptTokens:     100,
			EstimatedCompletionTokens: 0,
			EstimatedQuotaAfterGroup:  50,
			QuotaPerUnit:              testQuotaPerUnit,
		},
		BillingRequestInput: &billingexpr.RequestInput{
			Body: []byte(`{"service_tier":"fast"}`),
		},
	}

	ok, quota, result := TryTieredSettle(relayInfo, billingexpr.TokenParams{P: 100})
	if !ok {
		t.Fatal("expected tiered settle to apply")
	}
	// fast: p*2 = 200; quota = 200 / 1M * 500K = 100
	if quota != 100 {
		t.Fatalf("quota = %d, want 100", quota)
	}
	if result == nil || result.MatchedTier != "fast" {
		t.Fatalf("matched tier = %v, want fast", result)
	}
}

func TestTryTieredSettleFallsBackToFrozenPreConsumeOnExprError(t *testing.T) {
	relayInfo := &relaycommon.RelayInfo{
		FinalPreConsumedQuota: 321,
		TieredBillingSnapshot: &billingexpr.BillingSnapshot{
			BillingMode:              "tiered_expr",
			ExprString:               `invalid +-+ expr`,
			ExprHash:                 billingexpr.ExprHashString(`invalid +-+ expr`),
			GroupRatio:               1.0,
			EstimatedQuotaAfterGroup: 123,
		},
	}

	ok, quota, result := TryTieredSettle(relayInfo, billingexpr.TokenParams{P: 100})
	if !ok {
		t.Fatal("expected tiered settle to apply")
	}
	if quota != 321 {
		t.Fatalf("quota = %d, want 321", quota)
	}
	if result != nil {
		t.Fatalf("result = %#v, want nil", result)
	}
}

// ---------------------------------------------------------------------------
// Pre-consume vs Post-consume consistency
// ---------------------------------------------------------------------------

func TestTryTieredSettle_PreConsumeMatchesPostConsume(t *testing.T) {
	info := makeRelayInfo(flatExpr, 1.0, 1000, 500)
	params := billingexpr.TokenParams{P: 1000, C: 500}

	ok, quota, _ := TryTieredSettle(info, params)
	if !ok {
		t.Fatal("expected tiered settle")
	}
	// p*2 + c*10 = 7000; quota = 7000 / 1M * 500K = 3500
	if quota != 3500 {
		t.Fatalf("quota = %d, want 3500", quota)
	}
	if quota != info.FinalPreConsumedQuota {
		t.Fatalf("pre-consume %d != post-consume %d", info.FinalPreConsumedQuota, quota)
	}
}

func TestTryTieredSettle_PostConsumeOverPreConsume(t *testing.T) {
	info := makeRelayInfo(flatExpr, 1.0, 1000, 500)
	preConsumed := info.FinalPreConsumedQuota // 3500

	// Actual usage is higher than estimated
	params := billingexpr.TokenParams{P: 2000, C: 1000}
	ok, quota, _ := TryTieredSettle(info, params)
	if !ok {
		t.Fatal("expected tiered settle")
	}
	// p*2 + c*10 = 14000; quota = 14000 / 1M * 500K = 7000
	if quota != 7000 {
		t.Fatalf("quota = %d, want 7000", quota)
	}
	if quota <= preConsumed {
		t.Fatalf("expected supplement: actual %d should > pre-consumed %d", quota, preConsumed)
	}
}

func TestTryTieredSettle_PostConsumeUnderPreConsume(t *testing.T) {
	info := makeRelayInfo(flatExpr, 1.0, 1000, 500)
	preConsumed := info.FinalPreConsumedQuota // 3500

	// Actual usage is lower than estimated
	params := billingexpr.TokenParams{P: 100, C: 50}
	ok, quota, _ := TryTieredSettle(info, params)
	if !ok {
		t.Fatal("expected tiered settle")
	}
	// p*2 + c*10 = 700; quota = 700 / 1M * 500K = 350
	if quota != 350 {
		t.Fatalf("quota = %d, want 350", quota)
	}
	if quota >= preConsumed {
		t.Fatalf("expected refund: actual %d should < pre-consumed %d", quota, preConsumed)
	}
}

// ---------------------------------------------------------------------------
// Tiered boundary conditions
// ---------------------------------------------------------------------------

func TestTryTieredSettle_ExactBoundary(t *testing.T) {
	info := makeRelayInfo(sonnetTieredExpr, 1.0, 200000, 1000)

	// p == 200000 => standard tier (p <= 200000)
	ok, quota, result := TryTieredSettle(info, billingexpr.TokenParams{P: 200000, C: 1000})
	if !ok {
		t.Fatal("expected tiered settle")
	}
	// standard: p*1.5 + c*7.5 = 307500; quota = 307500 / 1M * 500K = 153750
	if quota != 153750 {
		t.Fatalf("quota = %d, want 153750", quota)
	}
	if result.MatchedTier != "standard" {
		t.Fatalf("tier = %s, want standard", result.MatchedTier)
	}
}

func TestTryTieredSettle_BoundaryPlusOne(t *testing.T) {
	info := makeRelayInfo(sonnetTieredExpr, 1.0, 200000, 1000)

	// p == 200001 => crosses to long_context tier
	ok, quota, result := TryTieredSettle(info, billingexpr.TokenParams{P: 200001, C: 1000})
	if !ok {
		t.Fatal("expected tiered settle")
	}
	// long_context: p*3 + c*11.25 = 611253; quota = round(611253 / 1M * 500K) = 305627
	if quota != 305627 {
		t.Fatalf("quota = %d, want 305627", quota)
	}
	if result.MatchedTier != "long_context" {
		t.Fatalf("tier = %s, want long_context", result.MatchedTier)
	}
	if !result.CrossedTier {
		t.Fatal("expected CrossedTier = true")
	}
}

func TestTryTieredSettle_ZeroTokens(t *testing.T) {
	info := makeRelayInfo(flatExpr, 1.0, 0, 0)

	ok, quota, result := TryTieredSettle(info, billingexpr.TokenParams{P: 0, C: 0})
	if !ok {
		t.Fatal("expected tiered settle")
	}
	if quota != 0 {
		t.Fatalf("quota = %d, want 0", quota)
	}
	if result == nil {
		t.Fatal("result should not be nil")
	}
}

func TestTryTieredSettle_HugeTokens(t *testing.T) {
	info := makeRelayInfo(flatExpr, 1.0, 10000000, 5000000)

	ok, quota, _ := TryTieredSettle(info, billingexpr.TokenParams{P: 10000000, C: 5000000})
	if !ok {
		t.Fatal("expected tiered settle")
	}
	// p*2 + c*10 = 70000000; quota = 70000000 / 1M * 500K = 35000000
	if quota != 35000000 {
		t.Fatalf("quota = %d, want 35000000", quota)
	}
}

func TestTryTieredSettle_CacheTokensAffectSettlement(t *testing.T) {
	info := makeRelayInfo(cacheExpr, 1.0, 1000, 500)

	// Without cache tokens
	ok1, quota1, _ := TryTieredSettle(info, billingexpr.TokenParams{P: 1000, C: 500})
	if !ok1 {
		t.Fatal("expected tiered settle")
	}
	// p*2 + c*10 = 7000; quota = 7000 / 1M * 500K = 3500

	// With cache tokens
	ok2, quota2, _ := TryTieredSettle(info, billingexpr.TokenParams{P: 1000, C: 500, CR: 10000, CC: 5000, CC1h: 2000})
	if !ok2 {
		t.Fatal("expected tiered settle")
	}
	// 2000 + 5000 + 2000 + 12500 + 8000 = 29500; quota = 29500 / 1M * 500K = 14750

	if quota2 <= quota1 {
		t.Fatalf("cache tokens should increase quota: without=%d, with=%d", quota1, quota2)
	}
	if quota1 != 3500 {
		t.Fatalf("no-cache quota = %d, want 3500", quota1)
	}
	if quota2 != 14750 {
		t.Fatalf("cache quota = %d, want 14750", quota2)
	}
}

// ---------------------------------------------------------------------------
// Request probe tests
// ---------------------------------------------------------------------------

func TestTryTieredSettle_RequestProbeInfluencesBilling(t *testing.T) {
	info := makeRelayInfo(probeExpr, 1.0, 1000, 500)
	info.BillingRequestInput = &billingexpr.RequestInput{
		Body: []byte(`{"service_tier":"fast"}`),
	}

	ok, quota, result := TryTieredSettle(info, billingexpr.TokenParams{P: 1000, C: 500})
	if !ok {
		t.Fatal("expected tiered settle")
	}
	// fast: p*4 + c*20 = 14000; quota = 14000 / 1M * 500K = 7000
	if quota != 7000 {
		t.Fatalf("quota = %d, want 7000", quota)
	}
	if result.MatchedTier != "fast" {
		t.Fatalf("tier = %s, want fast", result.MatchedTier)
	}
}

func TestTryTieredSettle_NoRequestInput_FallsBackToDefault(t *testing.T) {
	info := makeRelayInfo(probeExpr, 1.0, 1000, 500)
	// No BillingRequestInput set — param("service_tier") returns nil, not "fast"

	ok, quota, result := TryTieredSettle(info, billingexpr.TokenParams{P: 1000, C: 500})
	if !ok {
		t.Fatal("expected tiered settle")
	}
	// normal: p*2 + c*10 = 7000; quota = 7000 / 1M * 500K = 3500
	if quota != 3500 {
		t.Fatalf("quota = %d, want 3500", quota)
	}
	if result.MatchedTier != "normal" {
		t.Fatalf("tier = %s, want normal", result.MatchedTier)
	}
}

// ---------------------------------------------------------------------------
// Group ratio tests
// ---------------------------------------------------------------------------

type recordingBillingSettler struct {
	preConsumedQuota int
	reserveTargets   []int
}

func (*recordingBillingSettler) Settle(int) error { return nil }

func (*recordingBillingSettler) Refund(*gin.Context) {}

func (*recordingBillingSettler) NeedsRefund() bool { return false }

func (s *recordingBillingSettler) GetPreConsumedQuota() int {
	return s.preConsumedQuota
}

func (s *recordingBillingSettler) Reserve(targetQuota int) error {
	s.reserveTargets = append(s.reserveTargets, targetQuota)
	if targetQuota > s.preConsumedQuota {
		s.preConsumedQuota = targetQuota
	}
	return nil
}

func TestPrepareTieredBillingForSelectedGroupUpdatesReservation(t *testing.T) {
	const expr = `tier("base", p)`
	billing := &recordingBillingSettler{preConsumedQuota: 50_000}
	relayInfo := &relaycommon.RelayInfo{
		Billing:               billing,
		FinalPreConsumedQuota: 50_000,
		TieredBillingSnapshot: &billingexpr.BillingSnapshot{
			BillingMode:               "tiered_expr",
			ExprString:                expr,
			ExprHash:                  billingexpr.ExprHashString(expr),
			GroupRatio:                0.10,
			EstimatedQuotaBeforeGroup: 500_000,
			EstimatedQuotaAfterGroup:  50_000,
			QuotaPerUnit:              testQuotaPerUnit,
		},
		PriceData: types.PriceData{
			GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 0.20},
		},
	}

	require.Nil(t, PrepareTieredBillingForSelectedGroup(nil, relayInfo))
	require.Equal(t, []int{100_000}, billing.reserveTargets)
	assert.Equal(t, 100_000, billing.preConsumedQuota)
	assert.Equal(t, 100_000, relayInfo.FinalPreConsumedQuota)
	assert.Equal(t, 0.20, relayInfo.TieredBillingSnapshot.GroupRatio)
	assert.Equal(t, 100_000, relayInfo.TieredBillingSnapshot.EstimatedQuotaAfterGroup)
}

func TestPrepareTieredBillingForSelectedGroupStartsBillingAfterFreeGroup(t *testing.T) {
	truncate(t)
	gin.SetMode(gin.TestMode)

	const userID = 700
	seedUser(t, userID, 500_000)

	relayInfo := &relaycommon.RelayInfo{
		UserId:          userID,
		IsPlayground:    true,
		ForcePreConsume: true,
		OriginModelName: "gpt-test",
		UserSetting: dto.UserSetting{
			BillingPreference: "wallet_only",
		},
		TieredBillingSnapshot: &billingexpr.BillingSnapshot{
			BillingMode:               "tiered_expr",
			ExprString:                `tier("base", p)`,
			ExprHash:                  billingexpr.ExprHashString(`tier("base", p)`),
			GroupRatio:                0,
			EstimatedQuotaBeforeGroup: 500_000,
			QuotaPerUnit:              testQuotaPerUnit,
		},
		PriceData: types.PriceData{
			FreeModel:      true,
			GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 0.20},
		},
	}
	ctx, _ := gin.CreateTestContext(nil)

	require.Nil(t, PrepareTieredBillingForSelectedGroup(ctx, relayInfo))
	require.NotNil(t, relayInfo.Billing)
	assert.False(t, relayInfo.PriceData.FreeModel, "FreeModel must be cleared after switching to a paid group")
	assert.Equal(t, 100_000, relayInfo.FinalPreConsumedQuota)
	assert.Equal(t, 0.20, relayInfo.TieredBillingSnapshot.GroupRatio)
	assert.Equal(t, 100_000, relayInfo.TieredBillingSnapshot.EstimatedQuotaAfterGroup)

	userQuota, err := model.GetUserQuota(userID, false)
	require.NoError(t, err)
	assert.Equal(t, 400_000, userQuota)
}

func TestPrepareTieredBillingForSelectedGroupPaidToFreeKeepsFreeModelFalse(t *testing.T) {
	const expr = `tier("base", p)`
	billing := &recordingBillingSettler{preConsumedQuota: 50_000}
	relayInfo := &relaycommon.RelayInfo{
		Billing:               billing,
		FinalPreConsumedQuota: 50_000,
		TieredBillingSnapshot: &billingexpr.BillingSnapshot{
			BillingMode:               "tiered_expr",
			ExprString:                expr,
			ExprHash:                  billingexpr.ExprHashString(expr),
			GroupRatio:                0.10,
			EstimatedQuotaBeforeGroup: 500_000,
			EstimatedQuotaAfterGroup:  50_000,
			QuotaPerUnit:              testQuotaPerUnit,
		},
		PriceData: types.PriceData{
			GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 0},
		},
	}

	require.Nil(t, PrepareTieredBillingForSelectedGroup(nil, relayInfo))

	// Pre-consume did happen under the paid group, so FreeModel stays false;
	// settlement already yields 0 for GroupRatio == 0 and the session refunds.
	assert.False(t, relayInfo.PriceData.FreeModel)
	assert.Empty(t, billing.reserveTargets)
	assert.Equal(t, 50_000, relayInfo.FinalPreConsumedQuota)
}

func TestPrepareTieredBillingForSelectedGroupTopUpArrearsAllowsNegativeBalance(t *testing.T) {
	truncate(t)

	const userID = 701
	// Balance covers the initial 50k pre-consume (already deducted before this
	// test's seed) but not the 50k top-up to the more expensive retry group.
	// The top-up must NOT abort the request: the full delta is deducted, the
	// uncovered 30k becomes arrears (negative balance), mirroring how
	// settlement charges a positive delta unconditionally.
	seedUser(t, userID, 20_000)

	relayInfo := &relaycommon.RelayInfo{
		UserId:                userID,
		IsPlayground:          true,
		FinalPreConsumedQuota: 50_000,
		TieredBillingSnapshot: &billingexpr.BillingSnapshot{
			BillingMode:               "tiered_expr",
			ExprString:                `tier("base", p)`,
			ExprHash:                  billingexpr.ExprHashString(`tier("base", p)`),
			GroupRatio:                0.10,
			EstimatedQuotaBeforeGroup: 500_000,
			EstimatedQuotaAfterGroup:  50_000,
			QuotaPerUnit:              testQuotaPerUnit,
		},
		PriceData: types.PriceData{
			GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 0.20},
		},
	}
	session := &BillingSession{
		relayInfo:        relayInfo,
		funding:          &WalletFunding{userId: userID, consumed: 50_000},
		preConsumedQuota: 50_000,
	}
	relayInfo.Billing = session

	require.Nil(t, PrepareTieredBillingForSelectedGroup(nil, relayInfo))

	// Full reservation recorded; wallet charged the full delta into arrears.
	assert.Equal(t, 100_000, session.GetPreConsumedQuota())
	assert.Equal(t, 100_000, relayInfo.FinalPreConsumedQuota)
	assert.Equal(t, 100_000, relayInfo.TieredBillingSnapshot.EstimatedQuotaAfterGroup)
	userQuota, err := model.GetUserQuota(userID, false)
	require.NoError(t, err)
	assert.Equal(t, -30_000, userQuota)

	// Settlement still reconciles against the full reservation: actual 80k
	// refunds the 20k over-reserve, landing at seed - (actual - initial) = -10k.
	require.NoError(t, session.Settle(80_000))
	userQuota, err = model.GetUserQuota(userID, false)
	require.NoError(t, err)
	assert.Equal(t, -10_000, userQuota)
}

func TestBillingSessionReserveWalletTopUpDecrementsBalance(t *testing.T) {
	truncate(t)

	const userID = 702
	seedUser(t, userID, 500_000)

	relayInfo := &relaycommon.RelayInfo{
		UserId:       userID,
		IsPlayground: true,
	}
	session := &BillingSession{
		relayInfo:        relayInfo,
		funding:          &WalletFunding{userId: userID, consumed: 50_000},
		preConsumedQuota: 50_000,
	}

	require.NoError(t, session.Reserve(100_000))

	assert.Equal(t, 100_000, session.GetPreConsumedQuota())
	assert.Equal(t, 100_000, relayInfo.FinalPreConsumedQuota)
	userQuota, err := model.GetUserQuota(userID, false)
	require.NoError(t, err)
	assert.Equal(t, 450_000, userQuota)
}

func TestTryTieredSettleUsesFinalGroupAfterRetry(t *testing.T) {
	const expr = `tier("base", p)`
	tests := []struct {
		name            string
		finalGroupRatio float64
		wantQuota       int
	}{
		{name: "more expensive final group", finalGroupRatio: 0.20, wantQuota: 100_000},
		{name: "free final group", finalGroupRatio: 0, wantQuota: 0},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			relayInfo := &relaycommon.RelayInfo{
				Billing:               &recordingBillingSettler{preConsumedQuota: 50_000},
				FinalPreConsumedQuota: 50_000,
				TieredBillingSnapshot: &billingexpr.BillingSnapshot{
					BillingMode:               "tiered_expr",
					ExprString:                expr,
					ExprHash:                  billingexpr.ExprHashString(expr),
					GroupRatio:                0.10,
					EstimatedQuotaBeforeGroup: 500_000,
					EstimatedQuotaAfterGroup:  50_000,
					QuotaPerUnit:              testQuotaPerUnit,
				},
				PriceData: types.PriceData{
					GroupRatioInfo: types.GroupRatioInfo{GroupRatio: tt.finalGroupRatio},
				},
			}

			require.Nil(t, PrepareTieredBillingForSelectedGroup(nil, relayInfo))
			ok, quota, result := TryTieredSettle(relayInfo, billingexpr.TokenParams{P: 1_000_000})

			require.True(t, ok)
			require.NotNil(t, result)
			assert.Equal(t, tt.wantQuota, quota)
			assert.Equal(t, tt.finalGroupRatio, relayInfo.TieredBillingSnapshot.GroupRatio)
			assert.Equal(t, tt.wantQuota, relayInfo.TieredBillingSnapshot.EstimatedQuotaAfterGroup)
		})
	}
}

func TestTryTieredSettle_GroupRatioScaling(t *testing.T) {
	info := makeRelayInfo(flatExpr, 1.5, 1000, 500)

	ok, quota, _ := TryTieredSettle(info, billingexpr.TokenParams{P: 1000, C: 500})
	if !ok {
		t.Fatal("expected tiered settle")
	}
	// exprCost = 7000, quotaBeforeGroup = 3500, afterGroup = round(3500 * 1.5) = 5250
	if quota != 5250 {
		t.Fatalf("quota = %d, want 5250", quota)
	}
}

func TestTryTieredSettle_GroupRatioZero(t *testing.T) {
	info := makeRelayInfo(flatExpr, 0, 1000, 500)

	ok, quota, _ := TryTieredSettle(info, billingexpr.TokenParams{P: 1000, C: 500})
	if !ok {
		t.Fatal("expected tiered settle")
	}
	if quota != 0 {
		t.Fatalf("quota = %d, want 0 (group ratio = 0)", quota)
	}
}

// ---------------------------------------------------------------------------
// Ratio mode (negative tests) — TryTieredSettle must return false
// ---------------------------------------------------------------------------

func TestTryTieredSettle_RatioMode_NilSnapshot(t *testing.T) {
	info := &relaycommon.RelayInfo{
		TieredBillingSnapshot: nil,
	}

	ok, _, _ := TryTieredSettle(info, billingexpr.TokenParams{P: 1000, C: 500})
	if ok {
		t.Fatal("expected TryTieredSettle to return false when snapshot is nil")
	}
}

func TestTryTieredSettle_RatioMode_WrongBillingMode(t *testing.T) {
	info := &relaycommon.RelayInfo{
		TieredBillingSnapshot: &billingexpr.BillingSnapshot{
			BillingMode: "ratio",
			ExprString:  flatExpr,
			ExprHash:    billingexpr.ExprHashString(flatExpr),
			GroupRatio:  1.0,
		},
	}

	ok, _, _ := TryTieredSettle(info, billingexpr.TokenParams{P: 1000, C: 500})
	if ok {
		t.Fatal("expected TryTieredSettle to return false for ratio billing mode")
	}
}

func TestTryTieredSettle_RatioMode_EmptyBillingMode(t *testing.T) {
	info := &relaycommon.RelayInfo{
		TieredBillingSnapshot: &billingexpr.BillingSnapshot{
			BillingMode: "",
			ExprString:  flatExpr,
			ExprHash:    billingexpr.ExprHashString(flatExpr),
			GroupRatio:  1.0,
		},
	}

	ok, _, _ := TryTieredSettle(info, billingexpr.TokenParams{P: 1000, C: 500})
	if ok {
		t.Fatal("expected TryTieredSettle to return false for empty billing mode")
	}
}

// ---------------------------------------------------------------------------
// Fallback tests
// ---------------------------------------------------------------------------

func TestTryTieredSettle_ErrorFallbackToEstimatedQuotaAfterGroup(t *testing.T) {
	info := &relaycommon.RelayInfo{
		FinalPreConsumedQuota: 0,
		TieredBillingSnapshot: &billingexpr.BillingSnapshot{
			BillingMode:              "tiered_expr",
			ExprString:               `invalid expr!!!`,
			ExprHash:                 billingexpr.ExprHashString(`invalid expr!!!`),
			GroupRatio:               1.0,
			EstimatedQuotaAfterGroup: 999,
		},
	}

	ok, quota, result := TryTieredSettle(info, billingexpr.TokenParams{P: 100})
	if !ok {
		t.Fatal("expected tiered settle to apply")
	}
	// FinalPreConsumedQuota is 0, should fall back to EstimatedQuotaAfterGroup
	if quota != 999 {
		t.Fatalf("quota = %d, want 999", quota)
	}
	if result != nil {
		t.Fatal("result should be nil on error fallback")
	}
}

// ---------------------------------------------------------------------------
// BuildTieredTokenParams: token normalization and ratio parity tests
// ---------------------------------------------------------------------------

func tieredQuota(exprStr string, usage *dto.Usage, isClaudeSemantic bool, groupRatio float64) float64 {
	usedVars := billingexpr.UsedVars(exprStr)
	params := BuildTieredTokenParams(usage, isClaudeSemantic, usedVars)
	cost, _, _ := billingexpr.RunExpr(exprStr, params)
	return cost / 1_000_000 * testQuotaPerUnit * groupRatio
}

func ratioQuota(usage *dto.Usage, isClaudeSemantic bool, modelRatio, completionRatio, cacheRatio, imageRatio, groupRatio float64) float64 {
	dPromptTokens := decimal.NewFromInt(int64(usage.PromptTokens))
	dCacheTokens := decimal.NewFromInt(int64(usage.PromptTokensDetails.CachedTokens))
	dCcTokens := decimal.NewFromInt(int64(usage.PromptTokensDetails.CachedCreationTokens))
	dImgTokens := decimal.NewFromInt(int64(usage.PromptTokensDetails.ImageTokens))
	dCompletionTokens := decimal.NewFromInt(int64(usage.CompletionTokens))
	dModelRatio := decimal.NewFromFloat(modelRatio)
	dCompletionRatio := decimal.NewFromFloat(completionRatio)
	dCacheRatio := decimal.NewFromFloat(cacheRatio)
	dImageRatio := decimal.NewFromFloat(imageRatio)
	dGroupRatio := decimal.NewFromFloat(groupRatio)

	baseTokens := dPromptTokens
	if !isClaudeSemantic {
		baseTokens = baseTokens.Sub(dCacheTokens)
		baseTokens = baseTokens.Sub(dCcTokens)
		baseTokens = baseTokens.Sub(dImgTokens)
	}

	cachedTokensWithRatio := dCacheTokens.Mul(dCacheRatio)
	imageTokensWithRatio := dImgTokens.Mul(dImageRatio)
	promptQuota := baseTokens.Add(cachedTokensWithRatio).Add(imageTokensWithRatio)
	completionQuota := dCompletionTokens.Mul(dCompletionRatio)
	ratio := dModelRatio.Mul(dGroupRatio)

	result := promptQuota.Add(completionQuota).Mul(ratio)
	f, _ := result.Float64()
	return f
}

func TestBuildTieredTokenParams_GPT_WithCache(t *testing.T) {
	usage := &dto.Usage{
		PromptTokens:     1000,
		CompletionTokens: 500,
		PromptTokensDetails: dto.InputTokenDetails{
			CachedTokens: 200,
			TextTokens:   800,
		},
	}
	expr := `tier("base", p * 2.5 + c * 15 + cr * 0.25)`
	got := tieredQuota(expr, usage, false, 1.0)
	// P=800, C=500, CR=200 → (800*2.5 + 500*15 + 200*0.25) * 0.5 = 4775
	want := 4775.0
	if math.Abs(got-want) > 0.01 {
		t.Fatalf("quota = %f, want %f", got, want)
	}
}

func TestBuildTieredTokenParams_GPT_NoCacheVar(t *testing.T) {
	usage := &dto.Usage{
		PromptTokens:     1000,
		CompletionTokens: 500,
		PromptTokensDetails: dto.InputTokenDetails{
			CachedTokens: 200,
			TextTokens:   800,
		},
	}
	expr := `tier("base", p * 2.5 + c * 15)`
	got := tieredQuota(expr, usage, false, 1.0)
	// No cr → P=1000 (cache stays in P), C=500 → (1000*2.5 + 500*15) * 0.5 = 5000
	want := 5000.0
	if math.Abs(got-want) > 0.01 {
		t.Fatalf("quota = %f, want %f", got, want)
	}
}

func TestBuildTieredTokenParams_GPT_WithImage(t *testing.T) {
	usage := &dto.Usage{
		PromptTokens:     1000,
		CompletionTokens: 500,
		PromptTokensDetails: dto.InputTokenDetails{
			ImageTokens: 200,
			TextTokens:  800,
		},
	}
	expr := `tier("base", p * 2 + c * 8 + img * 2.5)`
	got := tieredQuota(expr, usage, false, 1.0)
	// P=800, C=500, Img=200 → (800*2 + 500*8 + 200*2.5) * 0.5 = 3050
	want := 3050.0
	if math.Abs(got-want) > 0.01 {
		t.Fatalf("quota = %f, want %f", got, want)
	}
}

func TestImageCacheBilling(t *testing.T) {
	const expression = `tier("standard", p * 5 + cr * 1.25 + img * 8 + img_cr * 2 + c * 30)`
	for _, tc := range []struct {
		name              string
		details           *dto.CachedTokenDetails
		expression        string
		p, cr, img, imgCR float64
		quota             int
	}{
		{"mixed cache", &dto.CachedTokenDetails{ImageTokens: common.GetPointer(200), TextTokens: common.GetPointer(100)}, expression, 300, 100, 400, 200, 4113},
		{"explicit free image cache price", &dto.CachedTokenDetails{ImageTokens: common.GetPointer(200)}, `tier("standard", p * 5 + cr * 1.25 + img * 8 + img_cr * 0 + c * 30)`, 300, 100, 400, 200, 3913},
		{"explicit zero", &dto.CachedTokenDetails{ImageTokens: common.GetPointer(0)}, expression, 100, 300, 600, 0, 4338},
		{"missing breakdown", nil, expression, 100, 300, 600, 0, 4338},
		{"missing image modality", &dto.CachedTokenDetails{TextTokens: common.GetPointer(100)}, expression, 100, 300, 600, 0, 4338},
		{"negative image count", &dto.CachedTokenDetails{ImageTokens: common.GetPointer(-1)}, expression, 100, 300, 600, 0, 4338},
		{"image count exceeds cache", &dto.CachedTokenDetails{ImageTokens: common.GetPointer(301)}, expression, 100, 300, 600, 0, 4338},
		{"modality sum exceeds cache", &dto.CachedTokenDetails{ImageTokens: common.GetPointer(200), TextTokens: common.GetPointer(101)}, expression, 100, 300, 600, 0, 4338},
		{"old expression unchanged", &dto.CachedTokenDetails{ImageTokens: common.GetPointer(200)}, `p * 5 + cr * 1.25 + img * 8 + c * 30`, 100, 300, 600, 0, 4338},
		{"only image cache separately priced", &dto.CachedTokenDetails{ImageTokens: common.GetPointer(200)}, `p * 5 + img_cr * 2 + c * 30`, 800, 100, 400, 200, 3700},
	} {
		t.Run(tc.name, func(t *testing.T) {
			usage := &dto.Usage{PromptTokens: 1000, CompletionTokens: 100,
				PromptTokensDetails: dto.InputTokenDetails{CachedTokens: 300, ImageTokens: 600, CachedTokensDetails: tc.details}}
			params := BuildTieredTokenParams(usage, false, billingexpr.UsedVars(tc.expression))
			assert.Equal(t, tc.p, params.P)
			assert.Equal(t, tc.cr, params.CR)
			assert.Equal(t, tc.img, params.Img)
			assert.Equal(t, tc.imgCR, params.ImgCR)
			assert.Equal(t, float64(1000), params.Len)
			result, err := billingexpr.ComputeTieredQuota(makeSnapshot(tc.expression, 1, 1000, 100), params)
			require.NoError(t, err)
			assert.Equal(t, tc.quota, result.ActualQuotaAfterGroup)
		})
	}
}

func TestBuildTieredTokenParams_Claude_WithCache(t *testing.T) {
	usage := &dto.Usage{
		PromptTokens:     800,
		CompletionTokens: 500,
		PromptTokensDetails: dto.InputTokenDetails{
			CachedTokens: 200,
			TextTokens:   800,
		},
	}
	expr := `tier("base", p * 3 + c * 15 + cr * 0.3)`
	got := tieredQuota(expr, usage, true, 1.0)
	// Claude: P=800 (no subtraction), C=500, CR=200 → (800*3 + 500*15 + 200*0.3) * 0.5 = 4980
	want := 4980.0
	if math.Abs(got-want) > 0.01 {
		t.Fatalf("quota = %f, want %f", got, want)
	}
}

func TestBuildTieredTokenParams_GPT_AudioOutput(t *testing.T) {
	usage := &dto.Usage{
		PromptTokens:     1000,
		CompletionTokens: 600,
		CompletionTokenDetails: dto.OutputTokenDetails{
			AudioTokens: 100,
			TextTokens:  500,
		},
	}
	expr := `tier("base", p * 2 + c * 10 + ao * 50)`
	got := tieredQuota(expr, usage, false, 1.0)
	// C=600-100=500, AO=100 → (1000*2 + 500*10 + 100*50) * 0.5 = 6000
	want := 6000.0
	if math.Abs(got-want) > 0.01 {
		t.Fatalf("quota = %f, want %f", got, want)
	}
}

func TestBuildTieredTokenParams_GPT_AudioOutputNoVar(t *testing.T) {
	usage := &dto.Usage{
		PromptTokens:     1000,
		CompletionTokens: 600,
		CompletionTokenDetails: dto.OutputTokenDetails{
			AudioTokens: 100,
			TextTokens:  500,
		},
	}
	expr := `tier("base", p * 2 + c * 10)`
	got := tieredQuota(expr, usage, false, 1.0)
	// No ao → C=600 (audio stays in C) → (1000*2 + 600*10) * 0.5 = 4000
	want := 4000.0
	if math.Abs(got-want) > 0.01 {
		t.Fatalf("quota = %f, want %f", got, want)
	}
}

func TestBuildTieredTokenParams_ParityWithRatio(t *testing.T) {
	// GPT-5.4 prices: input=$2.5, output=$15, cacheRead=$0.25
	// Ratio equivalents: modelRatio=1.25, completionRatio=6, cacheRatio=0.1
	usage := &dto.Usage{
		PromptTokens:     10000,
		CompletionTokens: 2000,
		PromptTokensDetails: dto.InputTokenDetails{
			CachedTokens: 3000,
			TextTokens:   7000,
		},
	}
	expr := `tier("base", p * 2.5 + c * 15 + cr * 0.25)`

	for _, gr := range []float64{1.0, 1.5, 2.0, 0.5} {
		tq := tieredQuota(expr, usage, false, gr)
		rq := ratioQuota(usage, false, 1.25, 6, 0.1, 0, gr)

		if math.Abs(tq-rq) > 0.01 {
			t.Fatalf("groupRatio=%v: tiered=%f ratio=%f (mismatch)", gr, tq, rq)
		}
	}
}

func TestBuildTieredTokenParams_ParityWithRatio_Image(t *testing.T) {
	// gpt-image-1-mini prices: input=$2, output=$8, image=$2.5
	// Ratio equivalents: modelRatio=1, completionRatio=4, imageRatio=1.25
	usage := &dto.Usage{
		PromptTokens:     5000,
		CompletionTokens: 4000,
		PromptTokensDetails: dto.InputTokenDetails{
			ImageTokens: 1000,
			TextTokens:  4000,
		},
	}
	expr := `tier("base", p * 2 + c * 8 + img * 2.5)`

	tq := tieredQuota(expr, usage, false, 1.0)
	rq := ratioQuota(usage, false, 1.0, 4, 0, 1.25, 1.0)

	if math.Abs(tq-rq) > 0.01 {
		t.Fatalf("tiered=%f ratio=%f (mismatch)", tq, rq)
	}
}

// ---------------------------------------------------------------------------
// BuildTieredTokenParams: Len computation tests
// ---------------------------------------------------------------------------

func TestBuildTieredTokenParams_Len_GPT(t *testing.T) {
	usage := &dto.Usage{
		PromptTokens:     10000,
		CompletionTokens: 2000,
		PromptTokensDetails: dto.InputTokenDetails{
			CachedTokens: 3000,
			TextTokens:   7000,
		},
	}
	expr := `tier("base", p * 2.5 + c * 15 + cr * 0.25)`
	usedVars := billingexpr.UsedVars(expr)
	params := BuildTieredTokenParams(usage, false, usedVars)

	// Non-Claude: Len = raw PromptTokens
	if params.Len != 10000 {
		t.Fatalf("Len = %f, want 10000 (raw PromptTokens)", params.Len)
	}
	// P should be reduced by cache
	if params.P != 7000 {
		t.Fatalf("P = %f, want 7000 (PromptTokens - CachedTokens)", params.P)
	}
}

func TestBuildTieredTokenParams_Len_Claude(t *testing.T) {
	usage := &dto.Usage{
		PromptTokens:     5000,
		CompletionTokens: 2000,
		UsageSemantic:    "anthropic",
		PromptTokensDetails: dto.InputTokenDetails{
			CachedTokens: 3000,
			TextTokens:   5000,
		},
		ClaudeCacheCreation5mTokens: 1000,
		ClaudeCacheCreation1hTokens: 500,
	}
	expr := `tier("base", p * 3 + c * 15 + cr * 0.3 + cc * 3.75 + cc1h * 6)`
	usedVars := billingexpr.UsedVars(expr)
	params := BuildTieredTokenParams(usage, true, usedVars)

	// Claude: Len = PromptTokens + CachedTokens + CacheCreation5m + CacheCreation1h
	wantLen := float64(5000 + 3000 + 1000 + 500)
	if params.Len != wantLen {
		t.Fatalf("Len = %f, want %f (text + cache read + cache creation)", params.Len, wantLen)
	}
	// Claude: P is not reduced (isClaudeUsageSemantic = true)
	if params.P != 5000 {
		t.Fatalf("P = %f, want 5000 (no subtraction for Claude)", params.P)
	}
}

func TestInputOnlyCacheWriteUsage_Anthropic(t *testing.T) {
	const expr = `len <= 272000 ? tier("base", cc * 0.3846153846153846 + p * 0.1538461538461539 + c * 0.7692307692307693) : tier("long_context", cc * (0.3846153846153846 * 2) + p * (0.1538461538461539 * 2) + c * (0.7692307692307693 * 2))`
	for _, tc := range []struct {
		name                       string
		total, fiveMinute, oneHour int
	}{
		{name: "aggregate only", total: 325924},
		{name: "explicit mixed TTLs", total: 325924, fiveMinute: 300000, oneHour: 25924},
		{name: "one hour only", total: 325924, oneHour: 325924},
		{name: "split only", fiveMinute: 300000, oneHour: 25924},
		{name: "no cache write"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			usage, ok := dto.NewClaudeMessagesBillingUsage(&dto.ClaudeUsage{
				InputTokens: 4, OutputTokens: 8469,
				CacheCreationInputTokens:    tc.total,
				ClaudeCacheCreation5mTokens: tc.fiveMinute,
				ClaudeCacheCreation1hTokens: tc.oneHour,
			}).CanonicalUsage()
			require.True(t, ok)
			usage.PromptTokensDetails.CachedTokens = 100
			usage.BillingUsage.ClaudeUsage.CacheReadInputTokens = 100
			normalized := inputOnlyCacheWriteUsage(usage, true)
			require.Equal(t, 4, usage.PromptTokens, "must not mutate original usage")
			require.Equal(t, tc.total, usage.BillingUsage.ClaudeUsage.CacheCreationInputTokens)
			require.Equal(t, 100, normalized.PromptTokensDetails.CachedTokens)
			require.Zero(t, normalized.PromptTokensDetails.CacheCreationTokensTotal())
			require.Equal(t, normalized.PromptTokens, effectiveBillingUsage(normalized).PromptTokens)
			require.Equal(t, normalized, inputOnlyCacheWriteUsage(normalized, true))
			params := BuildTieredTokenParams(normalized, true, billingexpr.UsedVars(expr+" + cr * 0"))
			require.Zero(t, params.CC)
			require.Zero(t, params.CC1h)
			write := max(tc.total, tc.fiveMinute+tc.oneHour)
			require.Equal(t, float64(104+write), params.Len)
			require.Equal(t, float64(4+write), params.P)
			if tc.name == "aggregate only" {
				result, err := billingexpr.ComputeTieredQuota(&billingexpr.BillingSnapshot{
					ExprString: expr, QuotaPerUnit: 500000, GroupRatio: 1,
				}, params)
				require.NoError(t, err)
				require.Equal(t, "long_context", result.MatchedTier)
				require.EqualValues(t, 56657, result.ActualQuotaAfterGroup)
			}
		})
	}
}

func TestInputOnlyCacheWriteUsage_Inclusive(t *testing.T) {
	require.Nil(t, inputOnlyCacheWriteUsage(nil, false))
	for _, semantic := range []string{"openai", "gemini", "", "anthropic"} {
		t.Run(semantic, func(t *testing.T) {
			original := &dto.Usage{PromptTokens: 1000, CompletionTokens: 100, UsageSemantic: semantic,
				PromptTokensDetails: dto.InputTokenDetails{CachedTokens: 200, CacheWriteTokens: 300},
				InputTokensDetails:  &dto.InputTokenDetails{CacheWriteTokens: 300},
			}
			usage := original
			if semantic == "openai" {
				usage = effectiveBillingUsage(&dto.Usage{BillingUsage: dto.NewOpenAIChatBillingUsage(original)})
			}
			normalized := inputOnlyCacheWriteUsage(usage, false)
			require.Equal(t, 300, original.PromptTokensDetails.CacheWriteTokens)
			require.Equal(t, 300, original.InputTokensDetails.CacheWriteTokens)
			require.Equal(t, 1000, normalized.PromptTokens)
			require.Equal(t, 1100, normalized.TotalTokens)
			require.Zero(t, normalized.InputTokensDetails.CacheCreationTokensTotal())
			require.Zero(t, effectiveBillingUsage(normalized).PromptTokensDetails.CacheCreationTokensTotal())
			params := BuildTieredTokenParams(normalized, false, map[string]bool{"cc": true, "cc1h": true, "cr": true})
			require.EqualValues(t, 800, params.P)
			require.EqualValues(t, 1000, params.Len)
			require.Zero(t, params.CC)
			require.Zero(t, params.CC1h)
		})
	}
}

func TestInputOnlyCacheWriteUsage_RatioAndRawTokens(t *testing.T) {
	ctx, _ := gin.CreateTestContext(nil)
	info := &relaycommon.RelayInfo{StartTime: time.Now(), PriceData: types.PriceData{
		ModelRatio: 1, CompletionRatio: 2, CacheRatio: 0.5,
		CacheCreationRatio: 99, CacheCreation5mRatio: 99, CacheCreation1hRatio: 99,
		GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1},
	}}
	usage := inputOnlyCacheWriteUsage(&dto.Usage{
		UsageSemantic: "anthropic", PromptTokens: 4, CompletionTokens: 100,
		PromptTokensDetails: dto.InputTokenDetails{CachedTokens: 200, CachedCreationTokens: 300},
	}, true)
	summary := calculateTextQuotaSummary(ctx, info, usage)
	require.Equal(t, 304, summary.PromptTokens)
	require.Equal(t, 604, summary.Quota)
	require.Zero(t, cacheWriteTokensTotal(summary))
	require.Equal(t, 604, rawTextTokenUsage(summary))
}

func TestBuildTieredTokenParams_Len_TierCondition(t *testing.T) {
	// Test that len-based tier conditions work correctly when p is reduced by cache
	usage := &dto.Usage{
		PromptTokens:     300000,
		CompletionTokens: 5000,
		PromptTokensDetails: dto.InputTokenDetails{
			CachedTokens: 250000,
			TextTokens:   50000,
		},
	}
	expr := `len <= 200000 ? tier("standard", p * 3 + c * 15 + cr * 0.3) : tier("long_context", p * 6 + c * 22.5 + cr * 0.6)`
	usedVars := billingexpr.UsedVars(expr)
	params := BuildTieredTokenParams(usage, false, usedVars)

	// Len = 300000 (raw prompt), P = 50000 (300000 - 250000 cache)
	if params.Len != 300000 {
		t.Fatalf("Len = %f, want 300000", params.Len)
	}
	if params.P != 50000 {
		t.Fatalf("P = %f, want 50000", params.P)
	}

	// Run expression: len=300000 > 200000, so long_context tier
	cost, trace, err := billingexpr.RunExpr(expr, params)
	if err != nil {
		t.Fatal(err)
	}
	if trace.MatchedTier != "long_context" {
		t.Fatalf("tier = %s, want long_context (len=300000 but p=50000)", trace.MatchedTier)
	}
	// long_context: 50000*6 + 5000*22.5 + 250000*0.6
	wantCost := 50000.0*6 + 5000*22.5 + 250000*0.6
	if math.Abs(cost-wantCost) > 1e-6 {
		t.Fatalf("cost = %f, want %f", cost, wantCost)
	}
}

const complexTieredExpr = `p <= 200000 ? tier("standard", p * 3 + c * 15 + cr * 0.3 + cc * 3.75 + cc1h * 6 + img * 3 + img_o * 30 + ai * 10 + ao * 40) : tier("long_context", p * 6 + c * 22.5 + cr * 0.6 + cc * 7.5 + cc1h * 12 + img * 6 + img_o * 60 + ai * 20 + ao * 80)`

func randomUsage(rng *rand.Rand) *dto.Usage {
	cacheRead := int(rng.Float64() * 50000)
	cacheCreate := int(rng.Float64() * 10000)
	imgIn := int(rng.Float64() * 5000)
	audioIn := int(rng.Float64() * 3000)
	prompt := int(rng.Float64()*300000) + cacheRead + cacheCreate + imgIn + audioIn

	imgOut := int(rng.Float64() * 2000)
	audioOut := int(rng.Float64() * 1000)
	completion := int(rng.Float64()*50000) + imgOut + audioOut

	return &dto.Usage{
		PromptTokens:     prompt,
		CompletionTokens: completion,
		PromptTokensDetails: dto.InputTokenDetails{
			CachedTokens:         cacheRead,
			CachedCreationTokens: cacheCreate,
			ImageTokens:          imgIn,
			AudioTokens:          audioIn,
			TextTokens:           prompt - cacheRead - cacheCreate - imgIn - audioIn,
		},
		CompletionTokenDetails: dto.OutputTokenDetails{
			ImageTokens: imgOut,
			AudioTokens: audioOut,
			TextTokens:  completion - imgOut - audioOut,
		},
	}
}

func BenchmarkTieredBilling_ComplexExpr(b *testing.B) {
	rng := rand.New(rand.NewSource(42))
	usedVars := billingexpr.UsedVars(complexTieredExpr)
	usages := make([]*dto.Usage, 1000)
	for i := range usages {
		usages[i] = randomUsage(rng)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		usage := usages[i%len(usages)]
		params := BuildTieredTokenParams(usage, false, usedVars)
		billingexpr.RunExpr(complexTieredExpr, params)
	}
}

func BenchmarkRatioBilling_Equivalent(b *testing.B) {
	rng := rand.New(rand.NewSource(42))
	usages := make([]*dto.Usage, 1000)
	for i := range usages {
		usages[i] = randomUsage(rng)
	}

	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		usage := usages[i%len(usages)]
		ratioQuota(usage, false, 1.5, 5.0, 0.1, 1.0, 1.5)
	}
}

func BenchmarkTieredBilling_Parallel(b *testing.B) {
	usedVars := billingexpr.UsedVars(complexTieredExpr)

	b.RunParallel(func(pb *testing.PB) {
		rng := rand.New(rand.NewSource(rand.Int63()))
		for pb.Next() {
			usage := randomUsage(rng)
			params := BuildTieredTokenParams(usage, false, usedVars)
			billingexpr.RunExpr(complexTieredExpr, params)
		}
	})
}

func BenchmarkRatioBilling_Parallel(b *testing.B) {
	b.RunParallel(func(pb *testing.PB) {
		rng := rand.New(rand.NewSource(rand.Int63()))
		for pb.Next() {
			usage := randomUsage(rng)
			ratioQuota(usage, false, 1.5, 5.0, 0.1, 1.0, 1.5)
		}
	})
}

func TestSamePriceCacheReadsRemainInInput(t *testing.T) {
	for _, tc := range []struct {
		name        string
		usage       dto.Usage
		extra       string
		input, cost float64
	}{
		{"openai", dto.Usage{PromptTokens: 1000, CompletionTokens: 100, PromptTokensDetails: dto.InputTokenDetails{CachedTokens: 200}}, "", 1000, 72000},
		{"anthropic", dto.Usage{PromptTokens: 800, CompletionTokens: 100, UsageSemantic: "anthropic", PromptTokensDetails: dto.InputTokenDetails{CachedTokens: 200}}, "", 1000, 72000},
		{"anthropic mixed cache TTLs", dto.Usage{PromptTokens: 750, CompletionTokens: 100, UsageSemantic: "anthropic", ClaudeCacheCreation5mTokens: 30, ClaudeCacheCreation1hTokens: 20, PromptTokensDetails: dto.InputTokenDetails{CachedTokens: 200, CachedCreationTokens: 50}}, " + cc * 75 + cc1h * 120", 950, 73650},
	} {
		t.Run(tc.name, func(t *testing.T) {
			merged := `tier("base", p * 60 + c * 120` + tc.extra + `)`
			separate := `tier("base", p * 60 + c * 120 + cr * 60` + tc.extra + `)`
			params := BuildTieredTokenParams(&tc.usage, tc.usage.UsageSemantic == "anthropic", billingexpr.UsedVars(merged))
			assert.Equal(t, tc.input, params.P)
			cost, _, err := billingexpr.RunExpr(merged, params)
			require.NoError(t, err)
			assert.Equal(t, tc.cost, cost)
			separateParams := BuildTieredTokenParams(&tc.usage, tc.usage.UsageSemantic == "anthropic", billingexpr.UsedVars(separate))
			previousCost, _, err := billingexpr.RunExpr(separate, separateParams)
			require.NoError(t, err)
			assert.Equal(t, previousCost, cost, "folding cache reads into input must preserve the charge")
			assert.Equal(t, separateParams.Len, params.Len, "tier conditions keep the full context length")
		})
	}
}

func TestCacheWriteAsCacheReadUsage_Anthropic(t *testing.T) {
	const expr = `tier("base", p * 0.1538461538461539 + c * 0.7692307692307693 + cr * 0.0769230769230769 + cc * 0.3846153846153846)`
	for _, tc := range []struct {
		name                       string
		total, fiveMinute, oneHour int
	}{
		{name: "aggregate only", total: 325924},
		{name: "explicit mixed TTLs", total: 325924, fiveMinute: 300000, oneHour: 25924},
		{name: "split only", fiveMinute: 300000, oneHour: 25924},
		{name: "no cache write"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			usage, ok := dto.NewClaudeMessagesBillingUsage(&dto.ClaudeUsage{
				InputTokens: 4, OutputTokens: 8469, CacheReadInputTokens: 100,
				CacheCreationInputTokens:    tc.total,
				ClaudeCacheCreation5mTokens: tc.fiveMinute,
				ClaudeCacheCreation1hTokens: tc.oneHour,
			}).CanonicalUsage()
			require.True(t, ok)
			write := max(tc.total, tc.fiveMinute+tc.oneHour)
			normalized := cacheWriteAsCacheReadUsage(usage, true)
			require.Equal(t, 4, usage.PromptTokens, "must not mutate original usage")
			require.Equal(t, 100, usage.PromptTokensDetails.CachedTokens, "must not mutate original usage")
			require.Equal(t, 4, normalized.PromptTokens)
			require.Equal(t, 100+write, normalized.PromptTokensDetails.CachedTokens)
			require.Zero(t, normalized.PromptTokensDetails.CacheCreationTokensTotal())
			reparsed := effectiveBillingUsage(normalized)
			require.Equal(t, normalized.PromptTokens, reparsed.PromptTokens)
			require.Equal(t, normalized.PromptTokensDetails.CachedTokens, reparsed.PromptTokensDetails.CachedTokens)
			require.Zero(t, reparsed.PromptTokensDetails.CacheCreationTokensTotal())
			params := BuildTieredTokenParams(normalized, true, billingexpr.UsedVars(expr))
			require.EqualValues(t, 4, params.P)
			require.EqualValues(t, 100+write, params.CR)
			require.Zero(t, params.CC)
			require.Zero(t, params.CC1h)
			require.EqualValues(t, 104+write, params.Len)
		})
	}
}

func TestCacheWriteAsCacheReadUsage_Inclusive(t *testing.T) {
	require.Nil(t, cacheWriteAsCacheReadUsage(nil, false))
	for _, tc := range []struct {
		name                  string
		cached, write, wantCR int
	}{
		{name: "moves writes into cache", cached: 200, write: 300, wantCR: 500},
		{name: "caps at prompt", cached: 900, write: 300, wantCR: 1000},
		{name: "no cache write", cached: 200, wantCR: 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := &dto.Usage{PromptTokens: 1000, CompletionTokens: 100,
				PromptTokensDetails: dto.InputTokenDetails{CachedTokens: tc.cached, CacheWriteTokens: tc.write},
				InputTokensDetails:  &dto.InputTokenDetails{CachedTokens: tc.cached, CacheWriteTokens: tc.write},
			}
			usage := effectiveBillingUsage(&dto.Usage{BillingUsage: dto.NewOpenAIChatBillingUsage(original)})
			normalized := cacheWriteAsCacheReadUsage(usage, false)
			require.Equal(t, tc.cached, original.PromptTokensDetails.CachedTokens, "must not mutate original usage")
			require.Equal(t, 1000, normalized.PromptTokens)
			require.Equal(t, 1100, normalized.TotalTokens)
			require.Equal(t, tc.wantCR, normalized.PromptTokensDetails.CachedTokens)
			require.Equal(t, tc.wantCR, effectiveBillingUsage(normalized).PromptTokensDetails.CachedTokens)
			require.Zero(t, effectiveBillingUsage(normalized).PromptTokensDetails.CacheCreationTokensTotal())
			params := BuildTieredTokenParams(normalized, false, map[string]bool{"cc": true, "cc1h": true, "cr": true})
			require.EqualValues(t, 1000-tc.wantCR, params.P)
			require.EqualValues(t, tc.wantCR, params.CR)
			require.EqualValues(t, 1000, params.Len)
			require.Zero(t, params.CC)
		})
	}
}

func TestCacheWriteAsCacheReadUsage_RatioAndRawTokens(t *testing.T) {
	ctx, _ := gin.CreateTestContext(nil)
	info := &relaycommon.RelayInfo{StartTime: time.Now(), PriceData: types.PriceData{
		ModelRatio: 1, CompletionRatio: 2, CacheRatio: 0.5,
		CacheCreationRatio: 99, CacheCreation5mRatio: 99, CacheCreation1hRatio: 99,
		GroupRatioInfo: types.GroupRatioInfo{GroupRatio: 1},
	}}
	usage := cacheWriteAsCacheReadUsage(&dto.Usage{
		UsageSemantic: "anthropic", PromptTokens: 4, CompletionTokens: 100,
		PromptTokensDetails: dto.InputTokenDetails{CachedTokens: 200, CachedCreationTokens: 300},
	}, true)
	summary := calculateTextQuotaSummary(ctx, info, usage)
	// 4 input + (200 read + 300 write) * 0.5 + 100 output * 2
	require.Equal(t, 4, summary.PromptTokens)
	require.Equal(t, 500, summary.CacheTokens)
	require.Equal(t, 454, summary.Quota)
	require.Zero(t, cacheWriteTokensTotal(summary))
	require.Equal(t, 604, rawTextTokenUsage(summary))
}

// tieredCacheWriteParams builds tiered params the way PostTextConsumeQuota
// does: writes counted as input, then priced apart by applyCacheWritePricing.
func tieredCacheWriteParams(usage *dto.Usage, separateInput bool, expr string) billingexpr.TokenParams {
	usedVars := billingexpr.UsedVars(expr)
	writes5m, writes1h := cacheWriteTokenSplit(usage)
	params := BuildTieredTokenParams(inputOnlyCacheWriteUsage(usage, separateInput), separateInput, usedVars)
	applyCacheWritePricing(&params, writes5m, writes1h, usedVars)
	return params
}

func TestCacheWriteTokenSplit(t *testing.T) {
	for _, tc := range []struct {
		name                       string
		total, fiveMinute, oneHour int
		want5m, want1h             int
	}{
		{"aggregate only", 1000, 0, 0, 1000, 0},
		{"split only", 0, 700, 300, 700, 300},
		{"total covers more than split", 1200, 700, 300, 900, 300},
		{"none", 0, 0, 0, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			usage, ok := dto.NewClaudeMessagesBillingUsage(&dto.ClaudeUsage{
				InputTokens: 4, OutputTokens: 10,
				CacheCreationInputTokens:    tc.total,
				ClaudeCacheCreation5mTokens: tc.fiveMinute,
				ClaudeCacheCreation1hTokens: tc.oneHour,
			}).CanonicalUsage()
			require.True(t, ok)
			got5m, got1h := cacheWriteTokenSplit(usage)
			require.Equal(t, tc.want5m, got5m)
			require.Equal(t, tc.want1h, got1h)
		})
	}
	w5m, w1h := cacheWriteTokenSplit(nil)
	require.Zero(t, w5m)
	require.Zero(t, w1h)
}

func TestApplyCacheWritePricing_Anthropic(t *testing.T) {
	const withCC = `tier("base", p * 2 + c * 10 + cr * 0.2 + cc * 2.5)`
	const withCC1h = `tier("base", p * 2 + c * 10 + cr * 0.2 + cc * 2.5 + cc1h * 4)`
	const withoutCC = `tier("base", p * 2 + c * 10 + cr * 0.2)`
	usage, ok := dto.NewClaudeMessagesBillingUsage(&dto.ClaudeUsage{
		InputTokens: 100, OutputTokens: 50, CacheReadInputTokens: 1000,
		CacheCreationInputTokens:    800,
		ClaudeCacheCreation5mTokens: 600,
		ClaudeCacheCreation1hTokens: 200,
	}).CanonicalUsage()
	require.True(t, ok)
	for _, tc := range []struct {
		name     string
		expr     string
		wantCost float64
		wantC    float64
		wantCC   float64
		wantCC1h float64
	}{
		// 100*2 + 50*10 + 1000*0.2 + 800*2.5 (1h writes fall back to cc)
		{"cc prices all writes", withCC, 200 + 500 + 200 + 2000, 50, 800, 0},
		// 600*2.5 + 200*4
		{"cc1h prices 1h writes", withCC1h, 200 + 500 + 200 + 1500 + 800, 50, 600, 200},
		// writes at a quarter of output: 800/4 more output tokens
		{"no cc uses quarter of output", withoutCC, 200 + (50+200)*10 + 200, 250, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			params := tieredCacheWriteParams(usage, true, tc.expr)
			require.EqualValues(t, 100, params.P, "writes must leave input")
			require.EqualValues(t, 1000, params.CR, "writes must not be billed as cache reads")
			require.EqualValues(t, 100+1000+800, params.Len, "context length keeps the writes")
			require.InDelta(t, tc.wantC, params.C, 1e-9)
			require.InDelta(t, tc.wantCC, params.CC, 1e-9)
			require.InDelta(t, tc.wantCC1h, params.CC1h, 1e-9)
			cost, _, err := billingexpr.RunExpr(tc.expr, params)
			require.NoError(t, err)
			require.InDelta(t, tc.wantCost, cost, 1e-6)
		})
	}
}

func TestApplyCacheWritePricing_Inclusive(t *testing.T) {
	const withCC = `tier("base", p * 2 + c * 10 + cr * 0.2 + cc * 2.5)`
	const withoutCC = `tier("base", p * 2 + c * 10 + cr * 0.2)`
	usage := &dto.Usage{
		PromptTokens: 2000, CompletionTokens: 40, TotalTokens: 2040,
		PromptTokensDetails: dto.InputTokenDetails{CachedTokens: 500, CacheWriteTokens: 300},
	}
	// OpenAI input already includes reads and writes: 2000 - 500 - 300 = 1200.
	params := tieredCacheWriteParams(usage, false, withCC)
	require.EqualValues(t, 1200, params.P)
	require.EqualValues(t, 500, params.CR)
	require.EqualValues(t, 300, params.CC)
	require.EqualValues(t, 2000, params.Len)
	params = tieredCacheWriteParams(usage, false, withoutCC)
	require.EqualValues(t, 1200, params.P)
	require.Zero(t, params.CC)
	require.InDelta(t, 40+75, params.C, 1e-9)
}

func TestApplyCacheWritePricing_LongContextTier(t *testing.T) {
	// The default share follows the output price of the matched tier.
	const expr = `len <= 1000 ? tier("base", p * 2 + c * 10 + cr * 0.2) : tier("long_context", p * 4 + c * 20 + cr * 0.4)`
	usage, ok := dto.NewClaudeMessagesBillingUsage(&dto.ClaudeUsage{
		InputTokens: 100, OutputTokens: 10, CacheCreationInputTokens: 2000,
	}).CanonicalUsage()
	require.True(t, ok)
	params := tieredCacheWriteParams(usage, true, expr)
	cost, trace, err := billingexpr.RunExpr(expr, params)
	require.NoError(t, err)
	require.Equal(t, "long_context", trace.MatchedTier)
	require.InDelta(t, 100*4+(10+500)*20, cost, 1e-6)
}

func TestApplyCacheWritePricing_NoWritesLeavesParams(t *testing.T) {
	params := billingexpr.TokenParams{P: 10, C: 5, CR: 3, Len: 13}
	applyCacheWritePricing(&params, 0, 0, map[string]bool{"cc": true})
	require.Equal(t, billingexpr.TokenParams{P: 10, C: 5, CR: 3, Len: 13}, params)
	applyCacheWritePricing(nil, 5, 0, nil)
}

func TestSetTieredCacheTokens(t *testing.T) {
	summary := textQuotaSummary{IsClaudeUsageSemantic: true, PromptTokens: 100, CompletionTokens: 50, CacheTokens: 1800}
	rawBefore := rawTextTokenUsage(summary)
	setTieredCacheTokens(&summary, 1000, 600, 200)
	require.Equal(t, 1000, summary.CacheTokens)
	require.Equal(t, 800, summary.CacheCreationTokens)
	require.Equal(t, 600, summary.CacheCreationTokens5m)
	require.Equal(t, 200, summary.CacheCreationTokens1h)
	require.Equal(t, rawBefore, rawTextTokenUsage(summary), "raw token usage must not change")

	setTieredCacheTokens(&summary, 1000, 800, 0)
	require.Equal(t, 800, summary.CacheCreationTokens)
	require.Zero(t, summary.CacheCreationTokens5m)
	require.Zero(t, summary.CacheCreationTokens1h)
}
