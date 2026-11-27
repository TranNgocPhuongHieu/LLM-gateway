package service

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/TranNgocPhuongHieu/LLM-gateway/common"
	"github.com/TranNgocPhuongHieu/LLM-gateway/model"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type BinancePoller struct {
	Client       BinanceWalletClient
	AccountScope string
	Owner        string
	Now          func() time.Time
}

func StartBinancePollingWorker(ctx context.Context) {
	if strings.ToLower(strings.TrimSpace(os.Getenv("BINANCE_REAL_POLLING_ENABLED"))) != "true" {
		return
	}
	cfg, err := model.GetBinanceConfig()
	if err != nil || !cfg.Enabled || !cfg.RealPollingEnabled {
		return
	}
	clientCfg, err := BinanceHTTPClientConfigFromEnv()
	if err != nil {
		return
	}
	client, err := NewBinanceHTTPClient(clientCfg)
	if err != nil {
		return
	}
	poller := &BinancePoller{Client: client, AccountScope: cfg.AccountScope, Owner: fmt.Sprintf("%s:%d", os.Getenv("HOSTNAME"), os.Getpid())}
	interval := time.Duration(maxInt(cfg.PollIntervalSeconds, 10)) * time.Second
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := poller.PollOnce(ctx); err != nil {
				model.LogBinanceWorkerError(err)
			}
		}
	}
}

func (p *BinancePoller) now() time.Time {
	if p.Now != nil {
		return p.Now()
	}
	return time.Now()
}

func (p *BinancePoller) PollOnce(ctx context.Context) error {
	if p.Client == nil || strings.TrimSpace(p.AccountScope) == "" || strings.TrimSpace(p.Owner) == "" {
		return errors.New("Binance poller is not configured")
	}
	cfg, err := model.GetBinanceConfig()
	if err != nil {
		return err
	}
	if !cfg.Enabled || !cfg.RealPollingEnabled || !cfg.AddressesVerified {
		return errors.New("Binance real polling is disabled")
	}
	if err := model.ExpireStaleBinanceTopUps(); err != nil {
		return err
	}
	if restrictions, err := p.Client.AccountRestrictions(ctx); err != nil {
		return err
	} else if err := ValidateReadOnlyRestrictions(restrictions); err != nil {
		return err
	}
	if reader, ok := p.Client.(BinanceNetworkReader); ok {
		networks, err := reader.CapitalConfig(ctx)
		if err != nil {
			return err
		}
		for _, uiNetwork := range []string{BinanceNetworkBEP20, BinanceNetworkTRC20} {
			if !cfg.Networks[uiNetwork] {
				continue
			}
			providerNetwork, err := BinanceNetworkCode(uiNetwork)
			if err != nil {
				return err
			}
			var networkConfig *BinanceNetworkConfig
			for i := range networks {
				if networks[i].Network == providerNetwork && networks[i].Coin == BinanceCoinUSDT {
					networkConfig = &networks[i]
					break
				}
			}
			if networkConfig == nil {
				return fmt.Errorf("Binance %s network is missing", providerNetwork)
			}
			address, err := reader.DepositAddress(ctx, BinanceCoinUSDT, providerNetwork)
			if err != nil {
				return err
			}
			if err := ValidateBinanceNetworkAddress(*networkConfig, address, providerNetwork, cfg.Addresses[uiNetwork]); err != nil {
				return err
			}
		}
	}
	for _, uiNetwork := range []string{BinanceNetworkBEP20, BinanceNetworkTRC20} {
		if !cfg.Networks[uiNetwork] {
			continue
		}
		if err := p.pollNetwork(ctx, cfg, uiNetwork); err != nil {
			return err
		}
	}
	return nil
}

func (p *BinancePoller) pollNetwork(ctx context.Context, cfg model.BinanceConfig, uiNetwork string) error {
	providerNetwork, err := BinanceNetworkCode(uiNetwork)
	if err != nil {
		return err
	}
	now := p.now()
	cp, claimed, err := claimBinanceCheckpoint(p.AccountScope, uiNetwork, p.Owner, now, time.Duration(maxInt(cfg.PollIntervalSeconds*2, 30))*time.Second)
	if err != nil || !claimed {
		return err
	}
	var start time.Time
	if cp.LastInsertTime.IsZero() {
		start = now.Add(-24 * time.Hour)
	} else {
		start = cp.LastInsertTime.Add(-time.Duration(maxInt(cp.OverlapSeconds, 1800)) * time.Second)
	}
	rows, err := p.Client.DepositHistory(ctx, providerNetwork, start, now)
	if err != nil {
		return failCheckpoint(p.AccountScope, uiNetwork, p.Owner, err)
	}
	for _, row := range rows {
		if err := p.ingestDeposit(cfg, uiNetwork, providerNetwork, row); err != nil {
			return failCheckpoint(p.AccountScope, uiNetwork, p.Owner, err)
		}
		if row.InsertTime.After(cp.LastInsertTime) {
			cp.LastInsertTime = row.InsertTime
		}
	}
	return finishBinanceCheckpoint(p.AccountScope, uiNetwork, p.Owner, cp.LastInsertTime, now)
}

// ingestDeposit stores one Binance deposit row. Deposits are no longer matched
// to orders by amount: a deposit is credited only when a customer claims it by
// its transaction id or a root administrator assigns it to a user.
func (p *BinancePoller) ingestDeposit(cfg model.BinanceConfig, uiNetwork, providerNetwork string, row BinanceDepositRecord) error {
	if row.ProviderDepositID == "" || row.Coin != BinanceCoinUSDT || row.Network != providerNetwork || row.Address == "" || row.AmountUnits <= 0 || row.InsertTime.IsZero() {
		return errors.New("invalid Binance deposit record")
	}
	now := p.now()
	// Deposit history is polled with an overlap window. A replay refreshes
	// provider metadata only, so it never changes who owns the deposit.
	var existing model.BinanceDeposit
	err := model.DB.Where("account_scope = ? AND provider_deposit_id = ?", p.AccountScope, row.ProviderDepositID).First(&existing).Error
	if err == nil {
		return model.DB.Model(&existing).Updates(map[string]any{"status": row.Status, "confirm_times": row.ConfirmTimes, "travel_rule_status": row.TravelRuleStatus, "tx_id": row.TxID, "updated_at": now}).Error
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	matchStatus, reason := model.BinanceDepositUnmatched, ""
	if address := cfg.Addresses[uiNetwork]; address == "" || row.Address != address {
		matchStatus, reason = model.BinanceDepositReview, "deposit address does not match configured address"
	}
	deposit := model.BinanceDeposit{AccountScope: p.AccountScope, ProviderDepositID: row.ProviderDepositID, Coin: model.BinanceCoinUSDT, Network: uiNetwork, Address: row.Address, AmountUnits: row.AmountUnits, AmountUSDT: formatUnits(row.AmountUnits), TxID: row.TxID, Status: row.Status, ConfirmTimes: row.ConfirmTimes, TravelRuleStatus: row.TravelRuleStatus, InsertTime: row.InsertTime, DetectedAt: now, MatchStatus: matchStatus, ReviewReason: reason}
	return model.DB.Clauses(clause.OnConflict{DoNothing: true}).Create(&deposit).Error
}

func formatUnits(units int64) string    { return fmt.Sprintf("%d.%06d", units/1_000_000, units%1_000_000) }
func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func claimBinanceCheckpoint(scope, network, owner string, now time.Time, lease time.Duration) (model.BinancePollCheckpoint, bool, error) {
	var cp model.BinancePollCheckpoint
	claimed := false
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&model.BinancePollCheckpoint{AccountScope: scope, Network: network, OverlapSeconds: 1800}).Error; err != nil {
			return err
		}
		query := tx
		if !common.UsingMainDatabase(common.DatabaseTypeSQLite) {
			query = tx.Clauses(clause.Locking{Strength: "UPDATE"})
		}
		if err := query.Where("account_scope = ? AND network = ?", scope, network).First(&cp).Error; err != nil {
			return err
		}
		if cp.LeaseUntil != nil && cp.LeaseUntil.After(now) && cp.LeaseOwner != owner {
			return nil
		}
		until := now.Add(lease)
		result := tx.Model(&cp).Updates(map[string]any{"lease_owner": owner, "lease_until": until, "last_error": ""})
		if result.Error != nil {
			return result.Error
		}
		claimed = true
		return nil
	})
	return cp, claimed, err
}

func finishBinanceCheckpoint(scope, network, owner string, last time.Time, now time.Time) error {
	return model.DB.Model(&model.BinancePollCheckpoint{}).Where("account_scope = ? AND network = ? AND lease_owner = ?", scope, network, owner).Updates(map[string]any{"last_insert_time": last, "last_success_at": now, "lease_until": nil, "last_error": ""}).Error
}
func failCheckpoint(scope, network, owner string, err error) error {
	_ = model.DB.Model(&model.BinancePollCheckpoint{}).Where("account_scope = ? AND network = ? AND lease_owner = ?", scope, network, owner).Updates(map[string]any{"last_error": err.Error(), "lease_until": nil})
	return err
}
