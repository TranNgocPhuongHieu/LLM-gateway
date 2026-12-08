package model

import (
	"strings"

	"github.com/TranNgocPhuongHieu/LLM-gateway/common"
	"gorm.io/gorm"
)

// signupGrantLogPrefix is the content prefix written by User.FinishInsert for
// the QuotaForNewUser grant (type LogTypeSystem).
const signupGrantLogPrefix = "新用户注册赠送 "

// adminMicroUSDTUnits converts binance_top_ups.amount_units to USDT.
const adminMicroUSDTUnits = 1000000.0

type AdminTopUpMethodSummary struct {
	Method   string  `json:"method"`
	Currency string  `json:"currency"`
	Amount   float64 `json:"amount"`
	Count    int64   `json:"count"`
	// PaidVND and BonusVND: see AdminTopUpSummary.
	PaidVND  int64 `json:"paid_vnd"`
	BonusVND int64 `json:"bonus_vnd"`
}

type AdminTopUpSummary struct {
	CreditedQuota int64 `json:"credited_quota"`
	// PaidVND is the money customers paid, in VND, before any bonus: the SePay
	// amount, or the Binance USDT base amount converted at the order's rate
	// (fee excluded). It is read from the order, not from quota_snapshot, so
	// Binance orders whose snapshot was wrong are still counted correctly.
	// Only SePay and Binance orders contribute.
	PaidVND int64 `json:"paid_vnd"`
	// BonusVND is the bonus credited on top of PaidVND, in VND
	// (order credits x 1,000 - PaidVND, never negative).
	BonusVND     int64                     `json:"bonus_vnd"`
	Count        int64                     `json:"count"`
	PendingCount int64                     `json:"pending_count"`
	ByMethod     []AdminTopUpMethodSummary `json:"by_method"`
}

type AdminUserSummary struct {
	NewUsers           int64 `json:"new_users"`
	NewGoogleUsers     int64 `json:"new_google_users"`
	SignupQuotaGranted int64 `json:"signup_quota_granted"`
	ActiveUsers        int64 `json:"active_users"`
}

// AdminRequestSummary counts final request outcomes. Requests the client
// ended itself (see clientCancelSQL) are not failures: they are left out of
// Total and Errors and counted in Cancelled.
type AdminRequestSummary struct {
	Total     int64 `json:"total"`
	Errors    int64 `json:"errors"`
	Cancelled int64 `json:"cancelled"`
}

// AdminUserRequestSummary is one user's final request outcomes in the range,
// counted as in AdminRequestSummary. NoResponse is the part of Errors where
// the client gave up because the upstream sent nothing, so the Overview can
// tell a silent upstream from other failures.
type AdminUserRequestSummary struct {
	UserID     int    `json:"user_id"`
	Username   string `json:"username"`
	Total      int64  `json:"total"`
	Errors     int64  `json:"errors"`
	Cancelled  int64  `json:"cancelled"`
	NoResponse int64  `json:"no_response"`
}

type AdminUsageSummary struct {
	// ConsumedQuota is the quota charged on successful (consume) requests.
	ConsumedQuota int64 `json:"consumed_quota"`
}

type AdminSummary struct {
	Topup    AdminTopUpSummary   `json:"topup"`
	Users    AdminUserSummary    `json:"users"`
	Requests AdminRequestSummary `json:"requests"`
	Usage    AdminUsageSummary   `json:"usage"`
	// RequestsByUser splits Requests per user, using the same filters.
	RequestsByUser []AdminUserRequestSummary `json:"requests_by_user"`
}

// GetAdminSummary aggregates platform-wide top-up, signup and request figures
// for [startTimestamp, endTimestamp] (unix seconds, inclusive). PendingCount is
// the only figure that ignores the range: it is the sidebar review badge count.
//
// excludeInternal drops admin and root accounts (internalUserIDs) from the
// usage figures: active users, requests and consumed quota. Top-ups and
// signups are always platform-wide.
func GetAdminSummary(startTimestamp int64, endTimestamp int64, excludeInternal bool) (*AdminSummary, error) {
	var excludeIDs []int
	if excludeInternal {
		ids, err := internalUserIDs()
		if err != nil {
			return nil, err
		}
		excludeIDs = ids
	}
	topup, err := getAdminTopUpSummary(startTimestamp, endTimestamp)
	if err != nil {
		return nil, err
	}
	users, err := getAdminUserSummary(startTimestamp, endTimestamp, excludeIDs)
	if err != nil {
		return nil, err
	}
	requests, usage, err := getAdminRequestSummary(startTimestamp, endTimestamp, excludeIDs)
	if err != nil {
		return nil, err
	}
	requestsByUser, err := getAdminRequestsByUser(startTimestamp, endTimestamp, excludeIDs)
	if err != nil {
		return nil, err
	}
	return &AdminSummary{Topup: topup, Users: users, Requests: requests, Usage: usage, RequestsByUser: requestsByUser}, nil
}

// internalUserIDs returns the ids of admin and root accounts, soft-deleted
// ones included, whose own usage the admin Overview can hide.
func internalUserIDs() ([]int, error) {
	ids := make([]int, 0)
	err := DB.Unscoped().Model(&User{}).Where("role >= ?", common.RoleAdminUser).Pluck("id", &ids).Error
	return ids, err
}

// excludeUserIDs drops rows owned by ids. An empty list leaves tx unchanged,
// because "NOT IN ()" is invalid SQL.
func excludeUserIDs(tx *gorm.DB, ids []int) *gorm.DB {
	if len(ids) == 0 {
		return tx
	}
	return tx.Where("user_id NOT IN ?", ids)
}

// adminTopUpGroupRow is one (method, currency) bucket of completed top-ups.
type adminTopUpGroupRow struct {
	MethodKey     string  `gorm:"column:method_key"`
	CurrencyKey   string  `gorm:"column:currency_key"`
	RowCount      int64   `gorm:"column:row_count"`
	Amount        float64 `gorm:"column:amount"`
	CreditedQuota int64   `gorm:"column:credited_quota"`
	PaidVND       int64   `gorm:"column:paid_vnd"`
	CreditedVND   int64   `gorm:"column:credited_vnd"`
}

// getAdminTopUpSummary groups successful top-ups by payment method. A top-up
// completes at complete_time, or at create_time when no completion time was
// stored. Each provider table has a unique top_up_id.
//
// Method and currency come from the provider rows when they exist: SePay is
// "sepay" in VND, Binance is "binance" in USDT, and iDataRiver uses the
// verified checkout currency. Other providers (epay, stripe,
// ...) use payment_provider with an empty currency, because their display
// currency is a runtime setting that is not stored on the order.
//
// credited_quota uses the quota_snapshot that the settlement transaction
// credited. Providers without a stored snapshot contribute 0.
func getAdminTopUpSummary(startTimestamp int64, endTimestamp int64) (AdminTopUpSummary, error) {
	summary := AdminTopUpSummary{ByMethod: make([]AdminTopUpMethodSummary, 0)}

	var rows []adminTopUpGroupRow
	err := DB.Model(&TopUp{}).
		Joins("LEFT JOIN binance_top_ups ON binance_top_ups.top_up_id = top_ups.id").
		Joins("LEFT JOIN sepay_payments ON sepay_payments.top_up_id = top_ups.id").
		Joins("LEFT JOIN idatariver_payments ON idatariver_payments.top_up_id = top_ups.id").
		Where("top_ups.status = ?", common.TopUpStatusSuccess).
		Where("COALESCE(NULLIF(top_ups.complete_time, 0), top_ups.create_time) >= ? AND COALESCE(NULLIF(top_ups.complete_time, 0), top_ups.create_time) <= ?",
			startTimestamp, endTimestamp).
		Select("CASE WHEN binance_top_ups.id IS NOT NULL THEN 'binance' " +
			"WHEN sepay_payments.id IS NOT NULL THEN 'sepay' " +
			"ELSE COALESCE(NULLIF(top_ups.payment_provider, ''), top_ups.payment_method, '') END AS method_key, " +
			"CASE WHEN binance_top_ups.id IS NOT NULL THEN binance_top_ups.coin " +
			"WHEN sepay_payments.id IS NOT NULL THEN sepay_payments.currency " +
			"WHEN idatariver_payments.id IS NOT NULL THEN idatariver_payments.pay_currency " +
			"ELSE '' END AS currency_key, " +
			"COUNT(*) AS row_count, " +
			"COALESCE(SUM(CASE WHEN binance_top_ups.id IS NOT NULL THEN binance_top_ups.amount_units / 1000000.0 " +
			"WHEN sepay_payments.id IS NOT NULL THEN sepay_payments.amount_vnd * 1.0 " +
			"WHEN idatariver_payments.id IS NOT NULL THEN CAST(idatariver_payments.pay_amount AS DECIMAL(24,8)) " +
			"ELSE top_ups.money END), 0) AS amount, " +
			"COALESCE(SUM(CASE WHEN binance_top_ups.id IS NOT NULL THEN binance_top_ups.quota_snapshot " +
			"WHEN sepay_payments.id IS NOT NULL THEN sepay_payments.quota_snapshot " +
			"WHEN idatariver_payments.id IS NOT NULL THEN idatariver_payments.quota " +
			"ELSE 0 END), 0) AS credited_quota, " +
			"COALESCE(SUM(CASE WHEN binance_top_ups.id IS NOT NULL THEN binance_top_ups.amount_vnd " +
			"WHEN sepay_payments.id IS NOT NULL THEN sepay_payments.amount_vnd " +
			"ELSE 0 END), 0) AS paid_vnd, " +
			"COALESCE(SUM(CASE WHEN binance_top_ups.id IS NOT NULL THEN binance_top_ups.credits * 1000 " +
			"WHEN sepay_payments.id IS NOT NULL THEN sepay_payments.credits * 1000 " +
			"ELSE 0 END), 0) AS credited_vnd").
		Group("method_key, currency_key").
		Order("method_key, currency_key").
		Scan(&rows).Error
	if err != nil {
		return summary, err
	}
	for _, row := range rows {
		bonusVND := row.CreditedVND - row.PaidVND
		if bonusVND < 0 {
			bonusVND = 0
		}
		summary.Count += row.RowCount
		summary.CreditedQuota += row.CreditedQuota
		summary.PaidVND += row.PaidVND
		summary.BonusVND += bonusVND
		summary.ByMethod = append(summary.ByMethod, AdminTopUpMethodSummary{
			Method:   row.MethodKey,
			Currency: row.CurrencyKey,
			Amount:   row.Amount,
			Count:    row.RowCount,
			PaidVND:  row.PaidVND,
			BonusVND: bonusVND,
		})
	}

	// Same predicate as the admin top-up review badge (needs_review count).
	if err := scopeAdminNeedsReview(DB.Model(&TopUp{})).Count(&summary.PendingCount).Error; err != nil {
		return summary, err
	}
	return summary, nil
}

// getAdminUserSummary counts accounts created in the range, including
// soft-deleted ones, because they were real signups when created. The users
// table has no index on created_at, so this is a table scan.
func getAdminUserSummary(startTimestamp int64, endTimestamp int64, excludeIDs []int) (AdminUserSummary, error) {
	var summary AdminUserSummary
	newUsers := func() *gorm.DB {
		return DB.Unscoped().Model(&User{}).
			Where("created_at >= ? AND created_at <= ?", startTimestamp, endTimestamp)
	}
	if err := newUsers().Count(&summary.NewUsers).Error; err != nil {
		return summary, err
	}
	// A Google signup creates its claim in the same transaction as the user.
	// A later Google binding of an account created in range is also counted.
	if err := newUsers().
		Where("EXISTS (SELECT 1 FROM external_identity_claims eic WHERE eic.user_id = users.id AND eic.provider = ?)",
			ExternalIdentityProviderGoogle).
		Count(&summary.NewGoogleUsers).Error; err != nil {
		return summary, err
	}

	// The grant amount is not stored on the grant log, so the count of grant
	// logs is multiplied by the current QuotaForNewUser. This is exact only
	// while that setting has not changed inside the range.
	var grants int64
	if err := LOG_DB.Model(&Log{}).
		Where("type = ? AND created_at >= ? AND created_at <= ? AND content LIKE ?",
			LogTypeSystem, startTimestamp, endTimestamp, signupGrantLogPrefix+"%").
		Count(&grants).Error; err != nil {
		return summary, err
	}
	summary.SignupQuotaGranted = grants * int64(common.QuotaForNewUser)

	active := LOG_DB.Model(&Log{}).
		Where("type = ? AND created_at >= ? AND created_at <= ?", LogTypeConsume, startTimestamp, endTimestamp)
	if err := excludeUserIDs(active, excludeIDs).
		Select("COUNT(DISTINCT user_id)").
		Scan(&summary.ActiveUsers).Error; err != nil {
		return summary, err
	}
	return summary, nil
}

// adminLogOtherColumn is the logs.other column as text for LIKE matching.
func adminLogOtherColumn() string {
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return "toString(other)"
	}
	return "other"
}

// Markers of a client cancel. controller/relay.go flags cancelled requests in
// other and names the cause ("client", "upstream_no_response" or
// "upstream_error"); rows written before cancel_cause existed have none, and
// an upstream error event (claude_error) among them is still the upstream's
// failure. The content phrases are the classified cancel messages, which
// older rows may carry without the flags.
const (
	clientCancelFlag          = `"request_cancelled":true`
	clientCancelUpstreamCause = `"cancel_cause":"upstream_`
	clientCancelClaudeError   = `"error_type":"claude_error"`
	clientCancelClosedPhrase  = "client closed the request"
	clientCancelLegacyPhrase  = "client request canceled"
)

// clientCancelSQL matches final error rows the client ended itself. It is the
// SQL form of isClientCancelLog; the KPIs and the error groups use the same
// rule so their counts agree.
func clientCancelSQL() (string, []any) {
	other := "COALESCE(" + adminLogOtherColumn() + ", '')"
	content := "COALESCE(content, '')"
	return "(type = ? AND ((" + other + " LIKE ? AND " + other + " NOT LIKE ? AND " + other + " NOT LIKE ?) OR " +
			content + " LIKE ? OR " + content + " LIKE ?))",
		[]any{LogTypeError,
			"%" + clientCancelFlag + "%", "%" + clientCancelUpstreamCause + "%", "%" + clientCancelClaudeError + "%",
			"%" + clientCancelClosedPhrase + "%", "%" + clientCancelLegacyPhrase + "%"}
}

// isClientCancelLog reports whether an error row's content and other mark a
// client cancel, exactly as clientCancelSQL does.
func isClientCancelLog(content string, other string) bool {
	if strings.Contains(content, clientCancelClosedPhrase) || strings.Contains(content, clientCancelLegacyPhrase) {
		return true
	}
	return strings.Contains(other, clientCancelFlag) &&
		!strings.Contains(other, clientCancelUpstreamCause) &&
		!strings.Contains(other, clientCancelClaudeError)
}

// getAdminRequestSummary counts final customer-visible outcomes: successful
// consume logs (LogTypeConsume) and final error logs (LogTypeError). Retry
// attempts flagged request_final=false are excluded, as in the self summary.
// Client cancels are counted apart (see AdminRequestSummary).
// The usage summary is the quota charged on the same consume logs.
func getAdminRequestSummary(startTimestamp int64, endTimestamp int64, excludeIDs []int) (AdminRequestSummary, AdminUsageSummary, error) {
	var summary AdminRequestSummary
	var usage AdminUsageSummary
	var rows []struct {
		Type      int   `gorm:"column:type"`
		RowCount  int64 `gorm:"column:row_count"`
		Cancelled int64 `gorm:"column:cancelled"`
		Quota     int64 `gorm:"column:quota_sum"`
	}
	cancelled, cancelledArgs := clientCancelSQL()
	tx := LOG_DB.Model(&Log{}).
		Select("type, COUNT(*) AS row_count, "+
			"SUM(CASE WHEN "+cancelled+" THEN 1 ELSE 0 END) AS cancelled, "+
			"COALESCE(SUM(quota), 0) AS quota_sum", cancelledArgs...).
		Where("type IN ? AND created_at >= ? AND created_at <= ?",
			[]int{LogTypeConsume, LogTypeError}, startTimestamp, endTimestamp)
	tx = hideIntermediateRelayErrors(excludeUserIDs(tx, excludeIDs), "")
	if err := tx.Group("type").Scan(&rows).Error; err != nil {
		return summary, usage, err
	}
	for _, row := range rows {
		switch row.Type {
		case LogTypeConsume:
			summary.Total += row.RowCount
			usage.ConsumedQuota += row.Quota
		case LogTypeError:
			summary.Total += row.RowCount - row.Cancelled
			summary.Errors += row.RowCount - row.Cancelled
			summary.Cancelled += row.Cancelled
		}
	}
	return summary, usage, nil
}

// getAdminRequestsByUser counts the same final outcomes as
// getAdminRequestSummary, grouped by user, ordered by total requests.
func getAdminRequestsByUser(startTimestamp int64, endTimestamp int64, excludeIDs []int) ([]AdminUserRequestSummary, error) {
	cancelled, cancelledArgs := clientCancelSQL()
	args := make([]any, 0, 3*len(cancelledArgs)+3)
	args = append(args, cancelledArgs...)
	args = append(args, LogTypeError)
	args = append(args, cancelledArgs...)
	args = append(args, cancelledArgs...)
	args = append(args, LogTypeError, `%"cancel_cause":"upstream_no_response"%`)
	rows := make([]AdminUserRequestSummary, 0)
	tx := LOG_DB.Model(&Log{}).
		Select("user_id, MAX(username) AS username, "+
			"SUM(CASE WHEN "+cancelled+" THEN 0 ELSE 1 END) AS total, "+
			"SUM(CASE WHEN type = ? AND NOT "+cancelled+" THEN 1 ELSE 0 END) AS errors, "+
			"SUM(CASE WHEN "+cancelled+" THEN 1 ELSE 0 END) AS cancelled, "+
			"SUM(CASE WHEN type = ? AND COALESCE("+adminLogOtherColumn()+", '') LIKE ? THEN 1 ELSE 0 END) AS no_response",
			args...).
		Where("type IN ? AND created_at >= ? AND created_at <= ?",
			[]int{LogTypeConsume, LogTypeError}, startTimestamp, endTimestamp)
	tx = hideIntermediateRelayErrors(excludeUserIDs(tx, excludeIDs), "")
	if err := tx.Group("user_id").Order("total DESC").Order("user_id").Scan(&rows).Error; err != nil {
		return nil, err
	}
	return rows, nil
}
