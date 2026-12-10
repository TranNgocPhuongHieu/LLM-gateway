package model

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/TranNgocPhuongHieu/LLM-gateway/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	PaymentProviderIDataRiver = "idatariver"

	IDataRiverCreating = "creating"
	IDataRiverPending  = "pending"
	IDataRiverPaid     = "paid"
	IDataRiverExpired  = "expired"
	IDataRiverReview   = "review"
	IDataRiverRefund   = "refund"
)

// IDataRiverPayment holds the checkout snapshot separately from TopUp.Money,
// which existing reports aggregate as VND.
type IDataRiverPayment struct {
	ID              int
	TopUpID         int     `gorm:"uniqueIndex;not null"`
	TradeNo         string  `gorm:"size:64;uniqueIndex;not null"`
	UserID          int     `gorm:"uniqueIndex:uidx_idatariver_request;not null"`
	RequestID       string  `gorm:"size:64;uniqueIndex:uidx_idatariver_request;not null"`
	MerchantID      string  `gorm:"size:128;uniqueIndex:uidx_idatariver_provider;not null"`
	ProviderOrderID *string `gorm:"size:128;uniqueIndex:uidx_idatariver_provider"`
	ProjectID       string  `gorm:"size:128;not null"`
	SKUID           string  `gorm:"size:128;not null"`
	Method          string  `gorm:"size:16;not null"`
	// Units is the order quantity: whole USD of credit value (1 unit = 1 USD).
	Units      int    `gorm:"not null;default:0"`
	Credits    int64  `gorm:"not null;default:0"`
	CreditRate string `gorm:"size:32"` // VND per USD used for Credits
	Quota      int
	// UnitPriceUSD is the SKU price read from iDataRiver at checkout;
	// PriceUSD = Units * UnitPriceUSD is what iDataRiver bills before its
	// Alipay fee, and SurchargeUSD is the service surcharge over the credit
	// value (it also pays iDataRiver's platform fee out of the merchant side).
	UnitPriceUSD      string `gorm:"size:32"`
	PriceUSD          string `gorm:"size:32;not null"`
	SurchargePercent  string `gorm:"size:16"`
	SurchargeUSD      string `gorm:"size:32;not null"`
	PaymentFeePercent string `gorm:"size:16"`
	PaymentFeeUSD     string `gorm:"size:32"`
	TotalUSD          string `gorm:"size:32"`
	ExchangeRate      string `gorm:"size:32"` // pay currency per USD, derived from PayAmount
	PayAmount         string `gorm:"size:32"`
	PayCurrency       string `gorm:"size:3"`
	PayURL            string
	Status            string `gorm:"size:16;not null"`
	ReviewReason      string `gorm:"size:64"`
	NextCheckAt       int64  `gorm:"index;not null"`
	LeaseUntil        int64  `gorm:"not null"`
	CreatedAt         time.Time
}

func (IDataRiverPayment) TableName() string { return "idatariver_payments" }

type IDataRiverHistory struct {
	Status      string `json:"status"`
	PayAmount   string `json:"pay_amount,omitempty"`
	PayCurrency string `json:"pay_currency,omitempty"`
	// AmountVND is the credit value before bonus (Units × CreditRate), the
	// same basis USDT orders store in TopUp.Money.
	AmountVND       int64  `json:"amount_vnd,omitempty"`
	ProviderOrderID string `json:"provider_order_id,omitempty"`
	ReviewReason    string `json:"review_reason,omitempty"`
}

// CreditValueVND returns Units × CreditRate, or 0 when the snapshot is missing.
func (p IDataRiverPayment) CreditValueVND() int64 {
	rate, err := strconv.ParseFloat(p.CreditRate, 64)
	if err != nil || rate <= 0 || p.Units <= 0 {
		return 0
	}
	return int64(float64(p.Units) * rate)
}

func CreateIDataRiverPayment(ctx context.Context, p *IDataRiverPayment) (bool, error) {
	duplicate := errors.New("duplicate iDataRiver request")
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		topUp := TopUp{UserId: p.UserID, TradeNo: p.TradeNo, Amount: p.Credits,
			PaymentMethod: "idatariver_" + p.Method, PaymentProvider: PaymentProviderIDataRiver,
			Status: common.TopUpStatusPending, CreateTime: common.GetTimestamp()}
		if err := tx.Create(&topUp).Error; err != nil {
			return err
		}
		p.TopUpID = topUp.Id
		// Reserve the request key before any remote POST. A duplicate must never
		// re-submit order/add, including when its first outcome was ambiguous.
		res := tx.Clauses(clause.OnConflict{
			Columns: []clause.Column{{Name: "user_id"}, {Name: "request_id"}}, DoNothing: true,
		}).Create(p)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return duplicate // roll back the unused TopUp
		}
		maxQuota, err := topUpQuotaMaxCurrent(p.Quota)
		if err != nil {
			return err
		}
		var user User
		if err := tx.Select("quota").Where("id = ?", p.UserID).Take(&user).Error; err != nil {
			return err
		}
		if user.Quota > maxQuota {
			return ErrTopUpQuotaLimitExceeded
		}
		return nil
	})
	if errors.Is(err, duplicate) {
		return false, DB.WithContext(ctx).Where("user_id = ? AND request_id = ?", p.UserID, p.RequestID).Take(p).Error
	}
	return err == nil, err
}

func GetIDataRiverPayment(ctx context.Context, tradeNo string, userID int) (IDataRiverPayment, error) {
	var p IDataRiverPayment
	err := DB.WithContext(ctx).Where("trade_no = ? AND user_id = ?", tradeNo, userID).Take(&p).Error
	return p, err
}

func UpdateIDataRiverCheckout(ctx context.Context, p *IDataRiverPayment, updates map[string]any) error {
	result := DB.WithContext(ctx).Model(p).Where("status = ?", IDataRiverCreating).Updates(updates)
	if result.Error != nil {
		return result.Error
	}
	if result.RowsAffected != 1 {
		return ErrTopUpStatusInvalid
	}
	return nil
}

func QueueIDataRiverCheck(ctx context.Context, merchantID, providerID string, now int64) error {
	return DB.WithContext(ctx).Model(&IDataRiverPayment{}).
		Where("merchant_id = ? AND provider_order_id = ? AND status NOT IN ?", merchantID, providerID, []string{IDataRiverCreating, IDataRiverRefund}).
		Where("next_check_at = 0 OR next_check_at > ?", now+15).
		Update("next_check_at", now+15).Error
}

func DueIDataRiverPayments(ctx context.Context, merchantID string, now int64) ([]IDataRiverPayment, error) {
	var rows []IDataRiverPayment
	err := DB.WithContext(ctx).Where("merchant_id = ? AND lease_until <= ?", merchantID, now).
		Where("(next_check_at > 0 AND next_check_at <= ?) OR (next_check_at = 0 AND lease_until > 0)", now).
		Order("next_check_at, id").Limit(10).Find(&rows).Error
	return rows, err
}

func ClaimIDataRiverCheck(ctx context.Context, p IDataRiverPayment, lease int64) (bool, error) {
	res := DB.WithContext(ctx).Model(&IDataRiverPayment{}).
		Where("id = ? AND next_check_at = ? AND lease_until = ? AND status = ?", p.ID, p.NextCheckAt, p.LeaseUntil, p.Status).
		Updates(map[string]any{"next_check_at": 0, "lease_until": lease})
	return res.RowsAffected == 1, res.Error
}

func FinishIDataRiverCheck(ctx context.Context, id int, lease int64, status, reason string, next int64) error {
	var credited bool
	var p IDataRiverPayment
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockForUpdate(tx).Where("id = ? AND lease_until = ?", id, lease).Take(&p).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil // the expired lease was reclaimed
			}
			return err
		}
		var topUp TopUp
		if err := lockForUpdate(tx).Where("id = ? AND payment_provider = ? AND user_id = ?", p.TopUpID, PaymentProviderIDataRiver, p.UserID).Take(&topUp).Error; err != nil {
			return err
		}
		switch status {
		case IDataRiverPaid:
			if topUp.Status != common.TopUpStatusSuccess {
				if topUp.Status != common.TopUpStatusPending || p.Status != IDataRiverPending || p.ProviderOrderID == nil || p.PayAmount == "" {
					return ErrTopUpStatusInvalid
				}
				if err := creditTopUpQuota(tx, p.UserID, p.Quota, nil); err != nil {
					if !errors.Is(err, ErrTopUpQuotaLimitExceeded) && !errors.Is(err, gorm.ErrRecordNotFound) {
						return err
					}
					status, reason = IDataRiverReview, "wallet_credit_unavailable"
				} else {
					topUp.Status, credited = common.TopUpStatusSuccess, true
				}
			}
		case IDataRiverExpired:
			if topUp.Status == common.TopUpStatusPending {
				topUp.Status = common.TopUpStatusExpired
				if err := tx.Model(&topUp).Update("status", topUp.Status).Error; err != nil {
					return err
				}
			}
		case IDataRiverRefund:
			if topUp.Status == common.TopUpStatusPending {
				if err := tx.Model(&topUp).Update("status", common.TopUpStatusFailed).Error; err != nil {
					return err
				}
			}
		}
		if credited {
			if err := tx.Model(&topUp).Updates(map[string]any{"status": topUp.Status, "complete_time": common.GetTimestamp()}).Error; err != nil {
				return err
			}
		}
		updates := map[string]any{"lease_until": 0, "next_check_at": gorm.Expr("CASE WHEN next_check_at = 0 THEN ? ELSE next_check_at END", next)}
		if status != "" {
			updates["status"], updates["review_reason"] = status, reason
		}
		return tx.Model(&p).Updates(updates).Error
	})
	if err == nil && credited {
		syncCreditUserQuotaCache(p.UserID, p.Quota, "idatariver topup")
		RecordTopupLog(p.UserID, fmt.Sprintf("iDataRiver: %d credits (%d USD) / %s", p.Credits, p.Units, p.TradeNo), "", "idatariver_"+p.Method, PaymentProviderIDataRiver)
	}
	return err
}

func EnrichIDataRiverTopUps(topUps []*TopUp, admin bool) error {
	ids := make([]int, 0, len(topUps))
	for _, topUp := range topUps {
		if topUp.PaymentProvider == PaymentProviderIDataRiver {
			ids = append(ids, topUp.Id)
		}
	}
	if len(ids) == 0 {
		return nil
	}
	var payments []IDataRiverPayment
	if err := DB.Select("top_up_id", "status", "pay_amount", "pay_currency", "units", "credit_rate", "provider_order_id", "review_reason").
		Where("top_up_id IN ?", ids).Find(&payments).Error; err != nil {
		return err
	}
	history := make(map[int]*IDataRiverHistory, len(payments))
	for _, p := range payments {
		item := &IDataRiverHistory{Status: p.Status, PayAmount: p.PayAmount, PayCurrency: p.PayCurrency, AmountVND: p.CreditValueVND()}
		if admin {
			item.ReviewReason = p.ReviewReason
			if p.ProviderOrderID != nil {
				item.ProviderOrderID = *p.ProviderOrderID
			}
		}
		history[p.TopUpID] = item
	}
	for _, topUp := range topUps {
		topUp.IDataRiver = history[topUp.Id]
	}
	return nil
}
