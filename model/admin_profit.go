package model

import (
	"math"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/TranNgocPhuongHieu/LLM-gateway/common"
	"github.com/tidwall/gjson"
)

// Profit report for the root admin: revenue, upstream base cost and platform
// fees of successful requests, per local day x source x channel x model.
//
// Every rule below was checked against production logs and the upstream
// invoices on 2026-12-10 (cost of 01-10/12 reproduced to the dong). Changing a
// rate changes past figures too, so add a dated version instead of editing one.

// profitVNDPerQuota: 1 credit = 1,000 VND = 500,000 quota / 26 (26,000 VND/USD).
const profitVNDPerQuota = 0.052

// profitResaleUserID owns the keys resold to partners; its other keys are the
// admin's own tests (cost, no revenue).
const profitResaleUserID = 1

const (
	ProfitSourceSite     = "site"
	ProfitSourceCkey     = "ckey"
	ProfitSourceVilao    = "vilao"
	ProfitSourceFunpay   = "funpay"
	ProfitSourceInternal = "internal"
)

// profitVilaoFeeRate is the vilao platform fee, a share of the revenue.
const profitVilaoFeeRate = 0.2

// profitLocation is Vietnam time (UTC+7, no daylight saving): days are cut at
// local midnight, as on the Overview.
var profitLocation = time.FixedZone("ICT", 7*60*60)

// Upstream channels and their billing.
const (
	profitChannel9Router     = 10 // GPT through 9router: free
	profitChannelKiroCredit  = 25 // Kiro, billed in credits
	profitChannelKiroToken   = 26 // Kiro, billed per token
	profitChannelXPikiOld    = 28 // deleted XPiki channel, same key type
	profitChannelXPiki       = 29
	profitKiroTokenVNDPer1M  = 400.0
	profitKiroVNDPerCredit   = 40.0
	profitKiroOutputWeight   = 53.934
	profitXPikiVNDPerUnit    = 130.0 // VND per 150,000 XPiki credits (bought at 50% off)
	profitXPikiUnitCredits   = 150000.0
	profitXPikiMultiplier    = 4
	profitKiroHaikuChangeDay = "2026-12-01"
)

// profitKiroCoefficient is Kiro's credits per token, by model.
var profitKiroCoefficient = map[string]float64{
	"claude-sonnet-5-5": 5.811,
	"claude-opus-5-5":   8.940076,
	"claude-haiku-5-5":  1.788, // 2.170 before profitKiroHaikuChangeDay
	"claude-sonnet-5":   9.045,
	"claude-opus-5":     12.01, // measured from a Kiro receipt on 2026-12-11 (was 12.465)
}

const profitKiroHaikuCoefficientBefore = 2.170

// profitXPikiRate is XPiki's credits per token in thousandths [input, output];
// cache reads cost half the input rate. Integers keep the per-request floor exact.
var profitXPikiRate = map[string][2]int64{
	"claude-opus-5-5":   {150, 750},
	"claude-opus-4-6":   {150, 750},
	"claude-sonnet-5":   {90, 450},
	"claude-sonnet-5-5": {90, 450},
	"claude-haiku-4-5":  {40, 200},
	"claude-fable-5-1":  {300, 1500},
	"claude-haiku-5-5":  {40, 200},
	"claude-opus-5":     {150, 750},
	"claude-opus-4-8":   {150, 750},
	"claude-fable-5":    {300, 1500},
}

// profitResalePrice is a partner's own price in VND per 1M tokens
// [input, output, cache read, cache write] plus a minimum per request (vilao's
// listed minimum is ignored, as the user decided on 2026-12-11). Other models
// are sold at face value (1 credit = 1,000 VND).
var profitResalePrice = map[string]map[string][5]float64{
	ProfitSourceCkey: {
		"claude-opus-5-5": {1500, 7500, 600, 3000, 0},
	},
	ProfitSourceVilao: {
		"claude-opus-5-5":   {2000, 10000, 1000, 5000, 0},
		"claude-sonnet-5-5": {1000, 5000, 500, 2500, 0},
	},
}

// profitModelKey matches upstream model names ("claude-haiku-5.5") to the
// rate tables.
func profitModelKey(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	if slash := strings.LastIndex(name, "/"); slash >= 0 {
		name = name[slash+1:]
	}
	return strings.ReplaceAll(name, ".", "-")
}

type profitUsage struct {
	day                   string
	channelID             int
	model, upstreamModel  string
	prompt, completion    int64
	cacheRead, cacheWrite int64
}

// profitBaseCost returns the upstream cost of one request in VND, or false when
// the channel has no known rate for the model.
func profitBaseCost(u profitUsage) (float64, bool) {
	model := profitModelKey(u.upstreamModel)
	if model == "" {
		model = profitModelKey(u.model)
	}
	p, c, cr, cw := float64(u.prompt), float64(u.completion), float64(u.cacheRead), float64(u.cacheWrite)
	switch u.channelID {
	case profitChannel9Router:
		return 0, true
	case profitChannelKiroToken:
		return (p + c + cr + cw) * profitKiroTokenVNDPer1M / 1e6, true
	case profitChannelKiroCredit:
		a, ok := profitKiroCoefficient[model]
		if !ok {
			return 0, false
		}
		if model == "claude-haiku-5-5" && u.day < profitKiroHaikuChangeDay {
			a = profitKiroHaikuCoefficientBefore
		}
		credits := ((p+cr+cw)*a + c*profitKiroOutputWeight*a) / 1e6
		return credits * profitKiroVNDPerCredit, true
	case profitChannelXPiki, profitChannelXPikiOld:
		rate, ok := profitXPikiRate[model]
		if !ok {
			return 0, false
		}
		// floor(p*in + c*out + cr*in/2) in 1/2000 credit steps, exact.
		halfMilli := 2*u.prompt*rate[0] + 2*u.completion*rate[1] + u.cacheRead*rate[0]
		credits := halfMilli / 2000
		return float64(credits*profitXPikiMultiplier) * profitXPikiVNDPerUnit / profitXPikiUnitCredits, true
	}
	return 0, false
}

func profitSource(userID int, tokenName string) string {
	if userID != profitResaleUserID {
		return ProfitSourceSite
	}
	switch tokenName {
	case ProfitSourceCkey, ProfitSourceVilao, ProfitSourceFunpay:
		return tokenName
	}
	return ProfitSourceInternal
}

// profitResaleRevenue is the VND a partner pays for one request. Site revenue
// depends on what each customer paid and is applied later.
func profitResaleRevenue(source string, u profitUsage, quota int64) float64 {
	if source == ProfitSourceInternal {
		return 0
	}
	if price, ok := profitResalePrice[source][u.model]; ok {
		value := (float64(u.prompt)*price[0] + float64(u.completion)*price[1] +
			float64(u.cacheRead)*price[2] + float64(u.cacheWrite)*price[3]) / 1e6
		return math.Max(value, price[4])
	}
	return float64(quota) * profitVNDPerQuota
}

// profitBucket sums one day x source x channel x model, split by whether the
// cost is known. Site buckets are also split by user (UserID), because each
// customer's credits are worth what that customer paid.
type profitBucketKey struct {
	Day       string
	Source    string
	ChannelID int
	Model     string
	Priced    bool
	UserID    int
}

type profitBucket struct {
	Requests int64
	Quota    int64
	Revenue  float64 // partners only
	Cost     float64
}

type profitDay map[profitBucketKey]*profitBucket

// Finished days do not change (cost rules are code; site revenue is applied
// per request), so they are kept in memory. Bounded: about two years.
const profitDayCacheMax = 800

var profitDayCache = struct {
	sync.Mutex
	days map[string]profitDay
}{days: make(map[string]profitDay)}

// profitSettledAfter: logs are written when a request ends, so a day is only
// cached once it has been over for a while.
const profitSettledAfter = 15 * time.Minute

type ProfitRow struct {
	Day            string   `json:"day"`
	Source         string   `json:"source"`
	ChannelID      int      `json:"channel_id"`
	ChannelName    string   `json:"channel_name"`
	Model          string   `json:"model"`
	Requests       int64    `json:"requests"`
	RevenueVND     float64  `json:"revenue_vnd"`
	PlatformFeeVND float64  `json:"platform_fee_vnd"`
	BaseCostVND    *float64 `json:"base_cost_vnd"` // null: no rate for this channel and model
}

type ProfitReport struct {
	Rows []ProfitRow `json:"rows"`
}

// GetProfitReport covers successful (consume) requests in
// [startTimestamp, endTimestamp], unix seconds inclusive.
func GetProfitReport(startTimestamp, endTimestamp int64) (*ProfitReport, error) {
	return getProfitReport(startTimestamp, endTimestamp, time.Now())
}

func getProfitReport(startTimestamp, endTimestamp int64, now time.Time) (*ProfitReport, error) {
	merged := make(profitDay)
	add := func(day profitDay) {
		for key, bucket := range day {
			target := merged[key]
			if target == nil {
				target = &profitBucket{}
				merged[key] = target
			}
			target.Requests += bucket.Requests
			target.Quota += bucket.Quota
			target.Revenue += bucket.Revenue
			target.Cost += bucket.Cost
		}
	}

	// Whole, settled days come from the cache; the rest is read in one pass.
	cached := make(map[string]bool)
	var toCache []string
	var scanFrom, scanTo int64 = -1, -1
	start := time.Unix(startTimestamp, 0).In(profitLocation)
	for dayStart := time.Date(start.Year(), start.Month(), start.Day(), 0, 0, 0, 0, profitLocation); dayStart.Unix() <= endTimestamp; dayStart = dayStart.AddDate(0, 0, 1) {
		dayEnd := dayStart.AddDate(0, 0, 1).Unix() - 1
		key := dayStart.Format("2006-01-02")
		whole := dayStart.Unix() >= startTimestamp && dayEnd <= endTimestamp
		settled := now.Unix() > dayEnd+int64(profitSettledAfter/time.Second)
		if whole && settled {
			profitDayCache.Lock()
			day, ok := profitDayCache.days[key]
			profitDayCache.Unlock()
			if ok {
				add(day)
				cached[key] = true
				continue
			}
			toCache = append(toCache, key)
		}
		from, to := max(dayStart.Unix(), startTimestamp), min(dayEnd, endTimestamp)
		if scanFrom < 0 {
			scanFrom = from
		}
		scanTo = to
	}

	if scanFrom >= 0 {
		days, err := scanProfitDays(scanFrom, scanTo, cached)
		if err != nil {
			return nil, err
		}
		for _, day := range days {
			add(day)
		}
		// Days without requests are cached too, as empty days.
		for _, key := range toCache {
			day := days[key]
			if day == nil {
				day = make(profitDay)
			}
			storeProfitDay(key, day)
		}
	}

	cashPerCredit, err := profitCashPerCredit()
	if err != nil {
		return nil, err
	}
	names, err := profitChannelNames()
	if err != nil {
		return nil, err
	}
	return buildProfitReport(merged, cashPerCredit, names), nil
}

func storeProfitDay(key string, day profitDay) {
	profitDayCache.Lock()
	defer profitDayCache.Unlock()
	if len(profitDayCache.days) >= profitDayCacheMax {
		oldest := ""
		for existing := range profitDayCache.days {
			if oldest == "" || existing < oldest {
				oldest = existing
			}
		}
		delete(profitDayCache.days, oldest)
	}
	profitDayCache.days[key] = day
}

// scanProfitDays reads every consume log in the range once, skipping days
// already served from the cache.
func scanProfitDays(from, to int64, skip map[string]bool) (map[string]profitDay, error) {
	rows, err := LOG_DB.Model(&Log{}).
		Select("created_at, user_id, token_name, channel_id, model_name, quota, prompt_tokens, completion_tokens, other").
		Where("type = ? AND created_at >= ? AND created_at <= ?", LogTypeConsume, from, to).
		Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	days := make(map[string]profitDay)
	for rows.Next() {
		var (
			createdAt, quota, prompt, completion int64
			userID, channelID                    int
			tokenName, modelName, other          *string
		)
		if err := rows.Scan(&createdAt, &userID, &tokenName, &channelID, &modelName, &quota, &prompt, &completion, &other); err != nil {
			return nil, err
		}
		day := time.Unix(createdAt, 0).In(profitLocation).Format("2006-01-02")
		if skip[day] {
			continue
		}
		extra := profitText(other)
		usage := profitUsage{
			day:           day,
			channelID:     channelID,
			model:         profitText(modelName),
			upstreamModel: gjson.Get(extra, "upstream_model_name").String(),
			prompt:        prompt,
			completion:    completion,
			cacheRead:     gjson.Get(extra, "cache_tokens").Int(),
			cacheWrite:    gjson.Get(extra, "cache_creation_tokens").Int(),
		}
		source := profitSource(userID, profitText(tokenName))
		cost, priced := profitBaseCost(usage)
		key := profitBucketKey{Day: day, Source: source, ChannelID: channelID, Model: usage.model, Priced: priced}
		if source == ProfitSourceSite {
			key.UserID = userID
		}
		bucketsOfDay := days[day]
		if bucketsOfDay == nil {
			bucketsOfDay = make(profitDay)
			days[day] = bucketsOfDay
		}
		bucket := bucketsOfDay[key]
		if bucket == nil {
			bucket = &profitBucket{}
			bucketsOfDay[key] = bucket
		}
		bucket.Requests++
		bucket.Quota += quota
		if source != ProfitSourceSite {
			bucket.Revenue += profitResaleRevenue(source, usage, quota)
		}
		if priced {
			bucket.Cost += cost
		}
	}
	return days, rows.Err()
}

func profitText(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

// profitCashPerCredit is, per customer, the VND they paid divided by every
// credit they ever had (top-ups with bonus, signup gift, admin grants): free
// credits bring no revenue, and a customer who never paid brings 0. It uses
// today's totals, so a new top-up slightly re-prices that customer's past use.
func profitCashPerCredit() (map[int]float64, error) {
	var paid []struct {
		UserID int     `gorm:"column:user_id"`
		VND    float64 `gorm:"column:paid_vnd"`
	}
	err := DB.Model(&TopUp{}).
		Joins("LEFT JOIN binance_top_ups ON binance_top_ups.top_up_id = top_ups.id").
		Joins("LEFT JOIN sepay_payments ON sepay_payments.top_up_id = top_ups.id").
		Joins("LEFT JOIN idatariver_payments ON idatariver_payments.top_up_id = top_ups.id").
		Where("top_ups.status = ? AND idatariver_payments.id IS NULL", common.TopUpStatusSuccess).
		Select("top_ups.user_id AS user_id, COALESCE(SUM(CASE " +
			"WHEN binance_top_ups.id IS NOT NULL THEN binance_top_ups.amount_vnd " +
			"WHEN sepay_payments.id IS NOT NULL THEN sepay_payments.amount_vnd " +
			"ELSE top_ups.money END), 0) AS paid_vnd").
		Group("top_ups.user_id").
		Scan(&paid).Error
	if err != nil {
		return nil, err
	}
	paidByUser := make(map[int]float64, len(paid))
	for _, row := range paid {
		paidByUser[row.UserID] += row.VND
	}
	// iDataRiver orders keep TopUp.Money at 0; their VND value is on the payment.
	var alipay []IDataRiverPayment
	if err := DB.Joins("JOIN top_ups ON top_ups.id = idatariver_payments.top_up_id").
		Where("top_ups.status = ?", common.TopUpStatusSuccess).
		Find(&alipay).Error; err != nil {
		return nil, err
	}
	for _, payment := range alipay {
		paidByUser[payment.UserID] += float64(payment.CreditValueVND())
	}

	var users []struct {
		Id        int
		Quota     int64
		UsedQuota int64
	}
	if err := DB.Unscoped().Model(&User{}).Select("id, quota, used_quota").Scan(&users).Error; err != nil {
		return nil, err
	}
	rates := make(map[int]float64, len(users))
	for _, user := range users {
		credits := float64(user.Quota+user.UsedQuota) * profitVNDPerQuota / 1000
		if credits > 0 && paidByUser[user.Id] > 0 {
			rates[user.Id] = paidByUser[user.Id] / credits
		}
	}
	return rates, nil
}

func profitChannelNames() (map[int]string, error) {
	var channels []struct {
		Id   int
		Name string
	}
	if err := DB.Model(&Channel{}).Select("id, name").Scan(&channels).Error; err != nil {
		return nil, err
	}
	names := make(map[int]string, len(channels))
	for _, channel := range channels {
		names[channel.Id] = channel.Name
	}
	return names, nil
}

func buildProfitReport(buckets profitDay, cashPerCredit map[int]float64, names map[int]string) *ProfitReport {
	type rowKey struct {
		Day       string
		Source    string
		ChannelID int
		Model     string
		Priced    bool
	}
	type rowSum struct {
		requests           int64
		revenue, fee, cost float64
	}
	sums := make(map[rowKey]*rowSum)
	for key, bucket := range buckets {
		k := rowKey{key.Day, key.Source, key.ChannelID, key.Model, key.Priced}
		sum := sums[k]
		if sum == nil {
			sum = &rowSum{}
			sums[k] = sum
		}
		revenue := bucket.Revenue
		if key.Source == ProfitSourceSite {
			revenue = float64(bucket.Quota) * profitVNDPerQuota / 1000 * cashPerCredit[key.UserID]
		}
		sum.requests += bucket.Requests
		sum.revenue += revenue
		if key.Source == ProfitSourceVilao {
			sum.fee += revenue * profitVilaoFeeRate
		}
		sum.cost += bucket.Cost
	}

	report := &ProfitReport{Rows: make([]ProfitRow, 0, len(sums))}
	for key, sum := range sums {
		row := ProfitRow{
			Day:            key.Day,
			Source:         key.Source,
			ChannelID:      key.ChannelID,
			ChannelName:    names[key.ChannelID],
			Model:          key.Model,
			Requests:       sum.requests,
			RevenueVND:     roundVND(sum.revenue),
			PlatformFeeVND: roundVND(sum.fee),
		}
		if key.Priced {
			cost := roundVND(sum.cost)
			row.BaseCostVND = &cost
		}
		report.Rows = append(report.Rows, row)
	}
	sort.Slice(report.Rows, func(i, j int) bool {
		a, b := report.Rows[i], report.Rows[j]
		if a.Day != b.Day {
			return a.Day < b.Day
		}
		if a.Source != b.Source {
			return a.Source < b.Source
		}
		if a.ChannelID != b.ChannelID {
			return a.ChannelID < b.ChannelID
		}
		if a.Model != b.Model {
			return a.Model < b.Model
		}
		return a.BaseCostVND != nil && b.BaseCostVND == nil
	})
	return report
}

// roundVND keeps two decimals; the page rounds to whole VND after summing.
func roundVND(value float64) float64 {
	return math.Round(value*100) / 100
}
