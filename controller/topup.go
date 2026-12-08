package controller

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/TranNgocPhuongHieu/LLM-gateway/common"
	"github.com/TranNgocPhuongHieu/LLM-gateway/model"
	"github.com/TranNgocPhuongHieu/LLM-gateway/service"
	"github.com/TranNgocPhuongHieu/LLM-gateway/setting/operation_setting"

	"github.com/gin-gonic/gin"
)

func GetTopUpInfo(c *gin.Context) {
	complianceConfirmed := operation_setting.IsPaymentComplianceConfirmed()
	sepayConfig, _ := model.GetSepayConfig()
	binanceConfig, _ := model.GetBinanceConfig()

	binanceEnabled := binanceCheckoutAvailable(binanceConfig, c.GetInt("id")) && complianceConfirmed
	// Deposit addresses are shown only to users who may top up with USDT.
	binanceAddresses := map[string]string{}
	if binanceEnabled {
		for network, on := range binanceConfig.Networks {
			if on && binanceConfig.Addresses[network] != "" {
				binanceAddresses[network] = binanceConfig.Addresses[network]
			}
		}
	}
	idataRiverLimits, idataRiverEnabled := service.IDataRiverFromEnv().Limits(c.Request.Context())
	data := gin.H{
		"enable_sepay_topup":               sepayConfig.Enabled && sepayConfig.Environment == "production" && complianceConfirmed,
		"enable_binance_topup":             binanceEnabled,
		"enable_idatariver_topup":          idataRiverEnabled,
		"idatariver":                       idataRiverLimits,
		"binance_addresses":                binanceAddresses,
		"binance_min_usdt":                 binanceConfig.MinUSDT,
		"binance_max_usdt":                 binanceConfig.MaxUSDT,
		"binance_usdt_to_vnd":              binanceConfig.USDTToVND,
		"binance_bonus_tiers":              binanceConfig.BonusTiers,
		"binance_networks":                 binanceConfig.Networks,
		"payment_compliance_confirmed":     complianceConfirmed,
		"payment_compliance_terms_version": operation_setting.CurrentComplianceTermsVersion,
		"topup_link":                       common.TopUpLink,
	}
	common.ApiSuccess(c, data)
}

func GetUserTopUps(c *gin.Context) {
	if err := model.ExpireStaleBinanceTopUps(); err != nil {
		common.ApiError(c, err)
		return
	}
	userId := c.GetInt("id")
	pageInfo := common.GetPageQuery(c)
	keyword := c.Query("keyword")

	var (
		topups []*model.TopUp
		total  int64
		err    error
	)
	if keyword != "" {
		topups, total, err = model.SearchUserTopUps(userId, keyword, pageInfo)
	} else {
		topups, total, err = model.GetUserTopUps(userId, pageInfo)
	}
	if err != nil {
		common.ApiError(c, err)
		return
	}

	if err := model.EnrichSepayTopups(topups); err != nil {
		common.ApiError(c, err)
		return
	}
	if err := model.EnrichBinanceTopUps(topups); err != nil {
		common.ApiError(c, err)
		return
	}
	if err := model.EnrichIDataRiverTopUps(topups, false); err != nil {
		common.ApiErrorMsg(c, "Unable to read iDataRiver order")
		return
	}
	if err := model.EnrichTopUpUsernames(topups); err != nil {
		common.ApiError(c, err)
		return
	}
	for _, topup := range topups {
		if topup.Sepay != nil {
			topup.Sepay.OrderID = nil
			topup.Sepay.ProviderTransaction = nil
		}
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(topups)
	common.ApiSuccess(c, pageInfo)
}

// adminTopUpKeywordMaxLen bounds the admin search keyword (order ID or TxID).
const adminTopUpKeywordMaxLen = 100

// adminTopUpListQuery is the validated query of GET /api/user/topup.
type adminTopUpListQuery struct {
	filter     model.AdminTopUpFilter
	todayStart int64
	todayEnd   int64
}

// parseOptionalUnixParam returns 0 when the parameter is absent and rejects
// anything that is not a positive unix timestamp.
func parseOptionalUnixParam(c *gin.Context, name string) (int64, error) {
	raw := c.Query(name)
	if raw == "" {
		return 0, nil
	}
	value, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || value <= 0 {
		return 0, fmt.Errorf("invalid %s", name)
	}
	return value, nil
}

// parseAdminTopUpListQuery validates the optional filters of the admin top-up
// list. Without today_start/today_end the bounds of the server-local day of now
// are used.
func parseAdminTopUpListQuery(c *gin.Context, now time.Time) (adminTopUpListQuery, error) {
	var query adminTopUpListQuery
	keyword := strings.TrimSpace(c.Query("keyword"))
	if len(keyword) > adminTopUpKeywordMaxLen {
		return query, fmt.Errorf("keyword must be at most %d characters", adminTopUpKeywordMaxLen)
	}
	query.filter.Keyword = keyword

	switch status := c.Query("status"); status {
	case "", "all":
	case model.AdminTopUpStatusSuccess, model.AdminTopUpStatusExpired, model.AdminTopUpStatusNeedsReview:
		query.filter.Status = status
	default:
		return query, fmt.Errorf("invalid status: %q", status)
	}
	switch method := c.Query("payment_method"); method {
	case "", "all":
	case model.AdminTopUpMethodSepay, model.AdminTopUpMethodBinance, model.PaymentProviderIDataRiver:
		query.filter.PaymentMethod = method
	default:
		return query, fmt.Errorf("invalid payment_method: %q", method)
	}

	start, err := parseOptionalUnixParam(c, "start_timestamp")
	if err != nil {
		return query, err
	}
	end, err := parseOptionalUnixParam(c, "end_timestamp")
	if err != nil {
		return query, err
	}
	if start > 0 && end > 0 && end <= start {
		return query, errors.New("end_timestamp must be after start_timestamp")
	}
	query.filter.StartTime = start
	query.filter.EndTime = end

	todayStart, err := parseOptionalUnixParam(c, "today_start")
	if err != nil {
		return query, err
	}
	todayEnd, err := parseOptionalUnixParam(c, "today_end")
	if err != nil {
		return query, err
	}
	if (todayStart > 0) != (todayEnd > 0) {
		return query, errors.New("today_start and today_end must be provided together")
	}
	if todayStart == 0 {
		localDay := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location())
		todayStart = localDay.Unix()
		todayEnd = localDay.AddDate(0, 0, 1).Unix()
	}
	if todayEnd <= todayStart {
		return query, errors.New("today_end must be after today_start")
	}
	query.todayStart = todayStart
	query.todayEnd = todayEnd
	return query, nil
}

// GetAllTopUps 管理员获取全平台充值记录
func GetAllTopUps(c *gin.Context) {
	query, err := parseAdminTopUpListQuery(c, time.Now())
	if err != nil {
		common.ApiErrorMsg(c, err.Error())
		return
	}
	if err := model.ExpireStaleSepayPayments(); err != nil {
		common.ApiError(c, err)
		return
	}
	if err := model.ExpireStaleBinanceTopUps(); err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo := common.GetPageQuery(c)

	topups, total, err := model.ListAdminTopUps(query.filter, pageInfo)
	if err != nil {
		common.ApiError(c, err)
		return
	}

	if err := model.EnrichSepayTopups(topups); err != nil {
		common.ApiError(c, err)
		return
	}
	if err := model.EnrichBinanceTopUps(topups); err != nil {
		common.ApiError(c, err)
		return
	}
	if err := model.EnrichIDataRiverTopUps(topups, true); err != nil {
		common.ApiErrorMsg(c, "Unable to read iDataRiver order")
		return
	}
	if err := model.EnrichTopUpUsernames(topups); err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(topups)
	summary, err := model.GetTopUpSummary(query.todayStart, query.todayEnd)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"page": pageInfo.Page, "page_size": pageInfo.PageSize, "items": pageInfo.Items, "total": pageInfo.Total, "summary": summary})
}
