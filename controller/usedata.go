package controller

import (
	"net/http"
	"strconv"

	"github.com/TranNgocPhuongHieu/LLM-gateway/common"
	"github.com/TranNgocPhuongHieu/LLM-gateway/model"

	"github.com/gin-gonic/gin"
)

func parseFlowQuotaTimeRange(c *gin.Context) (int64, int64, bool) {
	startTimestamp, err := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	if err != nil || startTimestamp <= 0 {
		common.ApiErrorMsg(c, "invalid start_timestamp")
		return 0, 0, false
	}
	endTimestamp, err := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	if err != nil || endTimestamp <= 0 {
		common.ApiErrorMsg(c, "invalid end_timestamp")
		return 0, 0, false
	}
	if endTimestamp < startTimestamp {
		common.ApiErrorMsg(c, "invalid time range")
		return 0, 0, false
	}
	return startTimestamp, endTimestamp, true
}

func GetAllQuotaDates(c *gin.Context) {
	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	username := c.Query("username")
	model.FlushQuotaDataForRead()
	dates, err := model.GetAllQuotaDates(startTimestamp, endTimestamp, username, c.Query("exclude_internal") == "true")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if dates == nil {
		dates = make([]*model.QuotaData, 0)
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    dates,
	})
	return
}

func GetQuotaDatesByUser(c *gin.Context) {
	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	model.FlushQuotaDataForRead()
	dates, err := model.GetQuotaDataGroupByUser(startTimestamp, endTimestamp)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if dates == nil {
		dates = make([]*model.QuotaData, 0)
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    dates,
	})
}

func GetUserQuotaDates(c *gin.Context) {
	userId := c.GetInt("id")
	startTimestamp, _ := strconv.ParseInt(c.Query("start_timestamp"), 10, 64)
	endTimestamp, _ := strconv.ParseInt(c.Query("end_timestamp"), 10, 64)
	// 判断时间跨度是否超过 1 个月
	if endTimestamp-startTimestamp > 2592000 {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "时间跨度不能超过 1 个月",
		})
		return
	}
	model.FlushQuotaDataForRead()
	dates, err := model.GetQuotaDataByUserId(userId, startTimestamp, endTimestamp)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if dates == nil {
		dates = make([]*model.QuotaData, 0)
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    dates,
	})
	return
}

func GetAllFlowQuotaDates(c *gin.Context) {
	startTimestamp, endTimestamp, ok := parseFlowQuotaTimeRange(c)
	if !ok {
		return
	}
	username := c.Query("username")
	model.FlushQuotaDataForRead()
	dates, err := model.GetFlowQuotaData(startTimestamp, endTimestamp, username, 0, c.GetInt("role"), c.Query("exclude_internal") == "true")
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    dates,
	})
	return
}

func GetUserFlowQuotaDates(c *gin.Context) {
	userId := c.GetInt("id")
	startTimestamp, endTimestamp, ok := parseFlowQuotaTimeRange(c)
	if !ok {
		return
	}
	if endTimestamp-startTimestamp > 2592000 {
		c.JSON(http.StatusOK, gin.H{
			"success": false,
			"message": "时间跨度不能超过 1 个月",
		})
		return
	}
	model.FlushQuotaDataForRead()
	dates, err := model.GetFlowQuotaData(startTimestamp, endTimestamp, "", userId, common.RoleCommonUser, false)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data":    dates,
	})
	return
}

// selfQueryMaxSpanSeconds bounds self-service aggregate queries to 31 days.
const selfQueryMaxSpanSeconds = 2678400

// checkSelfQuerySpan rejects ranges longer than selfQueryMaxSpanSeconds and
// writes the error response when it does.
func checkSelfQuerySpan(c *gin.Context, startTimestamp int64, endTimestamp int64) bool {
	if endTimestamp-startTimestamp > selfQueryMaxSpanSeconds {
		common.ApiErrorMsg(c, "time span cannot exceed 31 days")
		return false
	}
	return true
}

// GetUserUsageBreakdown returns the caller's own usage totals grouped by model
// or token. Only the caller's quota_data rows and token names are read.
func GetUserUsageBreakdown(c *gin.Context) {
	userId := c.GetInt("id")
	startTimestamp, endTimestamp, ok := parseFlowQuotaTimeRange(c)
	if !ok {
		return
	}
	if !checkSelfQuerySpan(c, startTimestamp, endTimestamp) {
		return
	}
	groupBy := c.Query("group_by")
	if groupBy != "model" && groupBy != "token" {
		common.ApiErrorMsg(c, "invalid group_by")
		return
	}
	model.FlushQuotaDataForRead()
	breakdown, err := model.GetUserUsageBreakdown(userId, startTimestamp, endTimestamp, groupBy)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, breakdown)
}
