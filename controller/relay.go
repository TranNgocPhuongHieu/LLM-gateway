package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/TranNgocPhuongHieu/LLM-gateway/common"
	"github.com/TranNgocPhuongHieu/LLM-gateway/constant"
	"github.com/TranNgocPhuongHieu/LLM-gateway/logger"
	"github.com/TranNgocPhuongHieu/LLM-gateway/middleware"
	"github.com/TranNgocPhuongHieu/LLM-gateway/model"
	perfmetrics "github.com/TranNgocPhuongHieu/LLM-gateway/pkg/perf_metrics"
	"github.com/TranNgocPhuongHieu/LLM-gateway/relay"
	relaycommon "github.com/TranNgocPhuongHieu/LLM-gateway/relay/common"
	relayconstant "github.com/TranNgocPhuongHieu/LLM-gateway/relay/constant"
	"github.com/TranNgocPhuongHieu/LLM-gateway/relay/helper"
	"github.com/TranNgocPhuongHieu/LLM-gateway/relaykit/dto"
	"github.com/TranNgocPhuongHieu/LLM-gateway/relaykit/types"
	"github.com/TranNgocPhuongHieu/LLM-gateway/service"
	"github.com/TranNgocPhuongHieu/LLM-gateway/setting"
	"github.com/TranNgocPhuongHieu/LLM-gateway/setting/operation_setting"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/samber/lo"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

func relayHandler(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	var err *types.NewAPIError
	switch info.RelayMode {
	case relayconstant.RelayModeImagesGenerations, relayconstant.RelayModeImagesEdits:
		err = relay.ImageHelper(c, info)
	case relayconstant.RelayModeAudioSpeech:
		fallthrough
	case relayconstant.RelayModeAudioTranslation:
		fallthrough
	case relayconstant.RelayModeAudioTranscription:
		err = relay.AudioHelper(c, info)
	case relayconstant.RelayModeRerank:
		err = relay.RerankHelper(c, info)
	case relayconstant.RelayModeEmbeddings:
		err = relay.EmbeddingHelper(c, info)
	case relayconstant.RelayModeResponses, relayconstant.RelayModeResponsesCompact:
		err = relay.ResponsesHelper(c, info)
	case relayconstant.RelayModeAlphaSearch:
		err = relay.AlphaSearchHelper(c, info)
	default:
		err = relay.TextHelper(c, info)
	}
	return err
}

func geminiRelayHandler(c *gin.Context, info *relaycommon.RelayInfo) *types.NewAPIError {
	var err *types.NewAPIError
	if strings.Contains(c.Request.URL.Path, "embed") {
		err = relay.GeminiEmbeddingHandler(c, info)
	} else {
		err = relay.GeminiHelper(c, info)
	}
	return err
}

func Relay(c *gin.Context, relayFormat types.RelayFormat) {
	perfmetrics.ActiveRelayRequests.Add(1)
	defer perfmetrics.ActiveRelayRequests.Add(-1)

	requestId := c.GetString(common.RequestIdKey)
	//group := common.GetContextKeyString(c, constant.ContextKeyUsingGroup)
	//originalModel := common.GetContextKeyString(c, constant.ContextKeyOriginalModel)

	var (
		newAPIError           *types.NewAPIError
		ws                    *websocket.Conn
		relayInfo             *relaycommon.RelayInfo
		terminalErrorRecorded bool
	)

	if relayFormat == types.RelayFormatOpenAIRealtime {
		var err error
		ws, err = upgrader.Upgrade(c.Writer, c.Request, nil)
		if err != nil {
			helper.WssError(c, ws, types.NewError(err, types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry()).ToOpenAIError())
			return
		}
		defer ws.Close()
	}

	defer func() {
		if newAPIError != nil {
			recordErrorLog := types.IsRecordErrorLog(newAPIError)
			if service.IsBalanceRejection(newAPIError) {
				// Clients retry empty-wallet rejections in a loop; log and record
				// one per user and code per window instead of every attempt.
				var suppressed int
				recordErrorLog, suppressed = service.AllowClientRejectionLog(c.GetInt("id"), newAPIError.GetErrorCode(), "")
				if recordErrorLog {
					logger.LogWarn(c, "user %d | balance rejection: %s (%d similar suppressed)",
						c.GetInt("id"), common.LocalLogPreview(newAPIError.Error()), suppressed)
				}
			} else {
				logger.LogError(c, fmt.Sprintf("relay error: %s", common.LocalLogPreview(newAPIError.Error())))
			}
			newAPIError.SetMessage(common.MessageWithRequestId(newAPIError.Error(), requestId))
			if !terminalErrorRecorded && constant.ErrorLogEnabled && recordErrorLog {
				isStream := common.GetContextKeyBool(c, constant.ContextKeyIsStream)
				if relayInfo != nil {
					isStream = relayInfo.IsStream
				}
				middleware.RecordEarlyRelayError(c, newAPIError.MaskSensitiveErrorWithStatusCode(), isStream, newAPIError)
			}
			switch relayFormat {
			case types.RelayFormatOpenAIRealtime:
				helper.WssError(c, ws, newAPIError.ToOpenAIError())
			default:
				writeRelayErrorResponse(c, relayFormat, newAPIError)
			}
		}
	}()

	request, err := helper.GetAndValidateRequest(c, relayFormat)
	if err != nil {
		// Map "request body too large" to 413 so clients can handle it correctly
		if common.IsRequestBodyTooLargeError(err) || errors.Is(err, common.ErrRequestBodyTooLarge) {
			newAPIError = types.NewErrorWithStatusCode(err, types.ErrorCodeReadRequestBodyFailed, http.StatusRequestEntityTooLarge, types.ErrOptionWithSkipRetry())
		} else {
			newAPIError = types.NewError(err, types.ErrorCodeInvalidRequest, types.ErrOptionWithStatusCode(http.StatusBadRequest), types.ErrOptionWithSkipRetry())
		}
		return
	}

	relayInfo, err = relaycommon.GenRelayInfo(c, relayFormat, request, ws)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeGenRelayInfoFailed)
		return
	}

	needSensitiveCheck := setting.ShouldCheckPromptSensitive()
	needCountToken := constant.CountToken
	// Avoid building huge CombineText (strings.Join) when token counting and sensitive check are both disabled.
	var meta *types.TokenCountMeta
	if needSensitiveCheck || needCountToken {
		meta = request.GetTokenCountMeta()
	} else {
		meta = fastTokenCountMetaForPricing(request)
	}

	if needSensitiveCheck && meta != nil {
		contains, words := service.CheckSensitiveText(meta.CombineText)
		if contains {
			logger.LogWarn(c, fmt.Sprintf("user sensitive words detected: %s", strings.Join(words, ", ")))
			newAPIError = types.NewError(err, types.ErrorCodeSensitiveWordsDetected)
			return
		}
	}

	tokens, err := service.EstimateRequestToken(c, meta, relayInfo)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeCountTokenFailed)
		return
	}

	relayInfo.SetEstimatePromptTokens(tokens)

	priceData, err := helper.ModelPriceHelper(c, relayInfo, tokens, meta)
	if err != nil {
		newAPIError = types.NewError(err, types.ErrorCodeModelPriceError, types.ErrOptionWithStatusCode(http.StatusBadRequest))
		return
	}

	// common.SetContextKey(c, constant.ContextKeyTokenCountMeta, meta)

	if priceData.FreeModel && relayInfo.TokenQuotaMode != "token" {
		logger.LogInfo(c, fmt.Sprintf("模型 %s 免费，跳过预扣费", relayInfo.OriginModelName))
	} else {
		newAPIError = service.PreConsumeBilling(c, priceData.QuotaToPreConsume, relayInfo)
		if newAPIError != nil {
			return
		}
	}

	defer func() {
		// Only return quota if downstream failed and quota was actually pre-consumed
		if newAPIError != nil {
			newAPIError = service.NormalizeViolationFeeError(newAPIError)
			if relayInfo.Billing != nil {
				relayInfo.Billing.Refund(c)
			}
			service.ChargeViolationFeeIfNeeded(c, relayInfo, newAPIError)
		}
	}()

	retryParam := &service.RetryParam{
		Ctx:         c,
		TokenGroup:  relayInfo.TokenGroup,
		ModelName:   relayInfo.OriginModelName,
		RequestPath: c.Request.URL.Path,
		Retry:       common.GetPointer(0),
	}
	relayInfo.RetryIndex = 0
	relayInfo.LastError = nil

	for ; retryParam.GetRetry() <= common.RetryTimes; retryParam.IncreaseRetry() {
		relayInfo.RetryIndex = retryParam.GetRetry()
		channel, channelErr := getChannel(c, relayInfo, retryParam)
		if channelErr != nil {
			logger.LogError(c, channelErr.Error())
			newAPIError = channelErr
			break
		}
		addUsedChannel(c, channel.Id)
		if relayInfo.TokenGroup != "auto" {
			if _, pinned, _ := service.GetChannelConstraints(c).ResolvedPin(); !pinned {
				retryParam.AttemptedChannelIDs = append(retryParam.AttemptedChannelIDs, channel.Id)
			}
		}
		if billingErr := service.PrepareTieredBillingForSelectedGroup(c, relayInfo); billingErr != nil {
			newAPIError = billingErr
			break
		}

		newAPIError = relayToChannelWithRPMQueue(c, relayInfo, channel, relayFormat)
		if isTerminalBodyError(newAPIError) {
			break
		}

		if newAPIError == nil {
			relayInfo.LastError = nil
			return
		}

		newAPIError = service.NormalizeViolationFeeError(newAPIError)
		if c.Request.Context().Err() != nil {
			newAPIError = classifyCancelledRelayError(newAPIError, relayInfo.IsStream, relayInfo.ReceivedResponseCount, time.Since(relayInfo.StartTime))
		}
		relayInfo.LastError = newAPIError

		// Once any response chunk has reached the client, replaying the request
		// can duplicate provider work and billing. Stream adaptors mark this
		// state through SendResponseCount; keep the current attempt terminal.
		willRetry := shouldRetryRelayAttempt(c, relayInfo, newAPIError, common.RetryTimes-retryParam.GetRetry())
		processChannelError(c, *types.NewChannelError(channel.Id, channel.Type, channel.Name, channel.ChannelInfo.IsMultiKey, common.GetContextKeyString(c, constant.ContextKeyChannelKey), channel.GetAutoBan()), newAPIError, relayInfo, !willRetry)
		terminalErrorRecorded = !willRetry && constant.ErrorLogEnabled && types.IsRecordErrorLog(newAPIError)

		if !willRetry {
			break
		}
		service.RecordFailedRelayAttempt(c, channel.Id, channel.Name, newAPIError)
	}

	useChannel := c.GetStringSlice("use_channel")
	if len(useChannel) > 1 {
		retryLogStr := fmt.Sprintf("重试：%s", strings.Trim(strings.Join(strings.Fields(fmt.Sprint(useChannel)), "->"), "[]"))
		logger.LogInfo(c, retryLogStr)
	}
	if countsAsPerfFailure(newAPIError) {
		gopool.Go(func() {
			perfmetrics.RecordRelaySample(relayInfo, false, 0)
		})
	}
}

// countsAsPerfFailure reports whether a final relay error is recorded as a
// failed performance sample. A client cancel says nothing about the model's
// health, so it stays out of the success rate, as in the admin overview.
func countsAsPerfFailure(err *types.NewAPIError) bool {
	return err != nil && err.GetErrorCode() != errorCodeClientClosedRequest
}

func shouldRetryRelayAttempt(c *gin.Context, info *relaycommon.RelayInfo, err *types.NewAPIError, remaining int) bool {
	if info != nil && (info.SendResponseCount > 0 || (info.IsStream && c != nil && c.Writer.Written())) {
		return false
	}
	return remaining > 0 && shouldRetry(c, err, remaining)
}

// CountClaudeTokens implements Anthropic's token-counting utility endpoint.
// It deliberately skips upstream generation and billing; callers use this
// endpoint to size prompts before creating a Message.
func CountClaudeTokens(c *gin.Context) {
	request, err := helper.GetAndValidateClaudeRequest(c)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{
			"type": "error",
			"error": gin.H{
				"type":    "invalid_request_error",
				"message": common.MessageWithRequestId(err.Error(), c.GetString(common.RequestIdKey)),
			},
		})
		return
	}

	info := relaycommon.GenRelayInfoClaude(c, request)
	inputTokens, err := service.CountRequestToken(c, request.GetTokenCountMeta(), info)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{
			"type": "error",
			"error": gin.H{
				"type":    "api_error",
				"message": common.MessageWithRequestId(err.Error(), c.GetString(common.RequestIdKey)),
			},
		})
		return
	}

	c.JSON(http.StatusOK, gin.H{"input_tokens": inputTokens})
}

var upgrader = websocket.Upgrader{
	Subprotocols: []string{"realtime"}, // WS 握手支持的协议，如果有使用 Sec-WebSocket-Protocol，则必须在此声明对应的 Protocol TODO add other protocol
	CheckOrigin: func(r *http.Request) bool {
		return true // 允许跨域
	},
}

func addUsedChannel(c *gin.Context, channelId int) {
	useChannel := c.GetStringSlice("use_channel")
	useChannel = append(useChannel, fmt.Sprintf("%d", channelId))
	c.Set("use_channel", useChannel)
}

func fastTokenCountMetaForPricing(request dto.Request) *types.TokenCountMeta {
	if request == nil {
		return &types.TokenCountMeta{}
	}
	meta := &types.TokenCountMeta{
		TokenType: types.TokenTypeTokenizer,
	}
	switch r := request.(type) {
	case *dto.GeneralOpenAIRequest:
		maxCompletionTokens := lo.FromPtrOr(r.MaxCompletionTokens, uint(0))
		maxTokens := lo.FromPtrOr(r.MaxTokens, uint(0))
		if maxCompletionTokens > maxTokens {
			meta.MaxTokens = int(maxCompletionTokens)
		} else {
			meta.MaxTokens = int(maxTokens)
		}
	case *dto.OpenAIResponsesRequest:
		meta.MaxTokens = int(lo.FromPtrOr(r.MaxOutputTokens, uint(0)))
	case *dto.ClaudeRequest:
		meta.MaxTokens = int(lo.FromPtr(r.MaxTokens))
	case *dto.ImageRequest:
		// Pricing for image requests depends on ImagePriceRatio; safe to compute even when CountToken is disabled.
		return r.GetTokenCountMeta()
	default:
		// Best-effort: leave CombineText empty to avoid large allocations.
	}
	return meta
}

func getChannel(c *gin.Context, info *relaycommon.RelayInfo, retryParam *service.RetryParam) (*model.Channel, *types.NewAPIError) {
	if info.ChannelMeta == nil {
		autoBan := c.GetBool("auto_ban")
		autoBanInt := 1
		if !autoBan {
			autoBanInt = 0
		}
		return &model.Channel{
			Id:      c.GetInt("channel_id"),
			Type:    c.GetInt("channel_type"),
			Name:    c.GetString("channel_name"),
			AutoBan: &autoBanInt,
		}, nil
	}
	channel, selectGroup, err := service.CacheGetRandomSatisfiedChannel(retryParam)
	if err != nil {
		return nil, types.NewError(fmt.Errorf("获取分组 %s 下模型 %s 的可用渠道失败（retry）: %s", selectGroup, info.OriginModelName, err.Error()), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}
	if channel == nil {
		// All distinct candidates failed; keep the actual upstream failure
		// rather than replacing it with a channel-selection error.
		if len(retryParam.AttemptedChannelIDs) > 0 && info.LastError != nil {
			return nil, info.LastError
		}
		return nil, types.NewError(fmt.Errorf("分组 %s 下模型 %s 的可用渠道不存在（retry）", selectGroup, info.OriginModelName), types.ErrorCodeGetChannelFailed, types.ErrOptionWithSkipRetry())
	}

	info.PriceData.GroupRatioInfo = helper.HandleGroupRatio(c, info)

	newAPIError := middleware.SetupContextForSelectedChannel(c, channel, info.OriginModelName)
	if newAPIError != nil {
		return nil, newAPIError
	}
	return channel, nil
}

func shouldRetry(c *gin.Context, openaiErr *types.NewAPIError, retryTimes int) bool {
	if openaiErr == nil {
		return false
	}
	if c.Request.Context().Err() != nil {
		return false
	}
	if service.ShouldSkipRetryAfterChannelAffinityFailure(c) {
		return false
	}
	if types.IsSkipRetryError(openaiErr) {
		return false
	}
	if types.IsChannelError(openaiErr) {
		return true
	}
	if retryTimes <= 0 {
		return false
	}
	if service.GetChannelConstraints(c).SuppressesRetry() {
		return false
	}
	code := openaiErr.StatusCode
	if code >= 200 && code < 300 {
		return false
	}
	if code < 100 || code > 599 {
		return true
	}
	// XPiki can fail before delivering any answer with a malformed HTTP-200
	// body or a provider/gateway timeout. The global legacy policy suppresses
	// these errors, preventing selection of the independent 9router fallback.
	// All cancellation, partial-output, pin and budget guards above still apply.
	if service.IsXPikiBaseURL(common.GetContextKeyString(c, constant.ContextKeyChannelBaseUrl)) &&
		(openaiErr.GetErrorCode() == types.ErrorCodeBadResponseBody || code == http.StatusRequestTimeout || code >= 500) {
		return true
	}
	// 9router timeouts before output may use the independent XPiki channels.
	// Keep the cancellation, partial-output, pin and budget guards above.
	if code == http.StatusRequestTimeout || code == http.StatusGatewayTimeout || code == 524 {
		upstream, err := url.Parse(common.GetContextKeyString(c, constant.ContextKeyChannelBaseUrl))
		if err == nil && upstream.User == nil &&
			(upstream.Scheme == "http" || upstream.Scheme == "https") &&
			(strings.EqualFold(upstream.Hostname(), "9router") || strings.EqualFold(upstream.Hostname(), "9router.trnhieu.dev")) {
			return true
		}
	}
	if operation_setting.IsAlwaysSkipRetryCode(openaiErr.GetErrorCode()) {
		return false
	}
	return operation_setting.ShouldRetryByStatusCode(code)
}

func writeRelayErrorResponse(c *gin.Context, format types.RelayFormat, relayErr *types.NewAPIError) {
	if c.Request.Context().Err() != nil {
		return
	}
	var payload gin.H
	if format == types.RelayFormatClaude {
		payload = gin.H{"type": "error", "error": relayErr.ToClaudeError()}
	} else {
		payload = gin.H{"error": relayErr.ToOpenAIError()}
	}
	if c.Writer.Written() && strings.HasPrefix(c.Writer.Header().Get("Content-Type"), "text/event-stream") {
		// Headers may already be committed by keepalive comments or AI output.
		// Send a terminal SSE error, never append bare JSON or a success [DONE].
		if format == types.RelayFormatClaude || format == types.RelayFormatOpenAIResponses {
			c.Render(-1, common.CustomEvent{Data: "event: error\n"})
		}
		if format == types.RelayFormatOpenAIResponses {
			err := relayErr.ToOpenAIError()
			payload = gin.H{"type": "error", "code": err.Code, "message": err.Message, "param": err.Param}
		}
		_ = helper.ObjectData(c, payload)
		return
	}
	c.Writer.Header().Set("Content-Type", "application/json")
	c.Writer.Header().Del("Transfer-Encoding")
	c.JSON(relayErr.StatusCode, payload)
}

func processChannelError(c *gin.Context, channelError types.ChannelError, err *types.NewAPIError, relayInfo *relaycommon.RelayInfo, final bool) {
	logger.LogError(c, fmt.Sprintf("channel error (channel #%d, status code: %d): %s", channelError.ChannelId, err.StatusCode, common.LocalLogPreview(err.Error())))
	// 不要使用context获取渠道信息，异步处理时可能会出现渠道信息不一致的情况
	// do not use context to get channel info, there may be inconsistent channel info when processing asynchronously
	if service.ShouldDisableChannel(err) && channelError.AutoBan {
		gopool.Go(func() {
			service.DisableChannel(channelError, err.ErrorWithStatusCode())
		})
	}

	if final && constant.ErrorLogEnabled && types.IsRecordErrorLog(err) {
		// 保存错误日志到mysql中
		userId := c.GetInt("id")
		tokenName := c.GetString("token_name")
		modelName := c.GetString("original_model")
		tokenId := c.GetInt("token_id")
		userGroup := c.GetString("group")
		other := model.NewLogOther()
		if c.Request != nil && c.Request.URL != nil {
			other.SetPublic("request_path", c.Request.URL.Path)
		}
		other.SetPublic("error_type", err.GetErrorType())
		other.SetPublic("error_code", err.GetErrorCode())
		other.SetPublic("status_code", err.StatusCode)
		other.SetPublic("request_final", final)
		if err.UpstreamStatusCode > 0 {
			other.SetPublic("upstream_status_code", err.UpstreamStatusCode)
			other.SetPublic("failure_origin", "upstream")
		} else if err.GetErrorType() == types.ErrorTypeNewAPIError {
			other.SetPublic("failure_origin", "gateway")
		}
		cancelled := c.Request.Context().Err() != nil
		other.SetPublic("request_cancelled", cancelled)
		if cancelled {
			cause := cancelCause(err)
			other.SetPublic("cancel_cause", cause)
			other.SetPublic("upstream_events", relayInfo.ReceivedResponseCount)
			switch cause {
			case cancelCauseClient:
				other.SetPublic("failure_origin", "client")
			case cancelCauseUpstreamNoResponse:
				other.SetPublic("failure_origin", "upstream")
			}
		}
		service.AppendRelayLogAdminInfo(c, relayInfo, other)
		startTime := common.GetContextKeyTime(c, constant.ContextKeyRequestStartTime)
		if startTime.IsZero() {
			startTime = time.Now()
		}
		useTimeSeconds := int(time.Since(startTime).Seconds())
		model.RecordErrorLog(c, userId, channelError.ChannelId, modelName, tokenName, err.MaskSensitiveErrorWithStatusCode(), tokenId, useTimeSeconds, common.GetContextKeyBool(c, constant.ContextKeyIsStream), userGroup, other)
	}

}

// A client that disconnects surfaces as a context-canceled transport or read
// error, logged before as a gateway 408 or 500. classifyCancelledRelayError
// rewrites it so the error log says who gave up: the client while the
// upstream was answering, or the client after a stream received no upstream
// event for clientGaveUpWithoutResponseAfter.
const (
	// statusClientClosedRequest is nginx's 499; net/http has no constant.
	statusClientClosedRequest = 499
	// clientGaveUpWithoutResponseAfter is how long a stream may go without an
	// upstream event before a client cancel counts as the upstream's failure.
	clientGaveUpWithoutResponseAfter = 60 * time.Second

	errorCodeClientClosedRequest types.ErrorCode = "client_closed_request"
	errorCodeUpstreamNoResponse  types.ErrorCode = "upstream_no_response"

	// Values of the error log's cancel_cause. model/admin_summary.go counts
	// every cancelled row whose cause does not start with "upstream_" as a
	// client cancel.
	cancelCauseClient             = "client"
	cancelCauseUpstreamNoResponse = "upstream_no_response"
	// cancelCauseUpstreamError: the attempt failed for its own reason, for
	// example an upstream error event, while the client was also gone.
	cancelCauseUpstreamError = "upstream_error"
)

// isClientCancellationError reports whether err only reflects the client
// going away. The cancel sites build it with NewOpenAIError, and the request
// sender hides its message, which both drop the wrapped context error, so
// those gateway-made codes are matched too.
func isClientCancellationError(err *types.NewAPIError) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) {
		return true
	}
	if err.UpstreamStatusCode != 0 {
		return false
	}
	switch err.GetErrorCode() {
	case types.ErrorCodeDoRequestFailed:
		return true
	case types.ErrorCodeBadResponse:
		return err.StatusCode == http.StatusRequestTimeout
	}
	return false
}

// classifyCancelledRelayError rewrites a cancellation-derived attempt error
// after the client has gone; any other error is returned unchanged. A
// non-stream response only arrives whole, so a long wait there is not proof
// of a silent upstream and stays a client cancel.
func classifyCancelledRelayError(err *types.NewAPIError, isStream bool, upstreamEvents int, waited time.Duration) *types.NewAPIError {
	if !isClientCancellationError(err) {
		return err
	}
	seconds := int(waited.Seconds())
	if isStream && upstreamEvents == 0 && waited >= clientGaveUpWithoutResponseAfter {
		return types.NewErrorWithStatusCode(
			fmt.Errorf("upstream sent no response within %ds; the client gave up", seconds),
			errorCodeUpstreamNoResponse, http.StatusGatewayTimeout, types.ErrOptionWithSkipRetry())
	}
	message := fmt.Sprintf("client closed the request after %ds, before the upstream responded", seconds)
	if upstreamEvents > 0 {
		message = fmt.Sprintf("client closed the request after %ds while the upstream was answering (%d events received)", seconds, upstreamEvents)
	}
	return types.NewErrorWithStatusCode(errors.New(message), errorCodeClientClosedRequest, statusClientClosedRequest, types.ErrOptionWithSkipRetry())
}

// cancelCause names who ended a cancelled request, from the error that
// classifyCancelledRelayError returned.
func cancelCause(err *types.NewAPIError) string {
	switch err.GetErrorCode() {
	case errorCodeClientClosedRequest:
		return cancelCauseClient
	case errorCodeUpstreamNoResponse:
		return cancelCauseUpstreamNoResponse
	}
	return cancelCauseUpstreamError
}

func RelayNotImplemented(c *gin.Context) {
	err := types.OpenAIError{
		Message: "API not implemented",
		Type:    "new_api_error",
		Param:   "",
		Code:    "api_not_implemented",
	}
	c.JSON(http.StatusNotImplemented, gin.H{
		"error": err,
	})
}

func RelayNotFound(c *gin.Context) {
	// The web fallback may already have applied static-asset cache headers.
	// A missing API or asset can appear after an upgrade; never cache its 404.
	c.Header("Cache-Control", "no-store, no-cache, must-revalidate, private, max-age=0")
	c.Header("Pragma", "no-cache")
	c.Header("Expires", "0")
	err := types.OpenAIError{
		Message: fmt.Sprintf("Invalid URL (%s %s)", c.Request.Method, c.Request.URL.Path),
		Type:    "invalid_request_error",
		Param:   "",
		Code:    "",
	}
	c.JSON(http.StatusNotFound, gin.H{
		"error": err,
	})
}

// channelRPMMaxWait bounds how long a request queues for a capped channel,
// requeues included. It stays below common client time-outs (about 60 s), so
// a request that cannot get a slot moves to the next channel instead of the
// client giving up.
const channelRPMMaxWait = 45 * time.Second

// channelRPMMaxRequeues is how many upstream 429s a request may wait out on a
// capped channel before it moves to the next channel. The upstream counts
// rejected requests toward its own limit, so repeated resends keep the
// channel saturated.
const channelRPMMaxRequeues = 1

var errRequestBodyUnavailable = errors.New("request body unavailable")

// relayToChannelWithRPMQueue sends the request to channel. When the channel
// has a requests-per-minute cap, the request first waits for a free slot, and
// one upstream 429 puts it back in that queue, as long as nothing has reached
// the client yet. Past channelRPMMaxWait or channelRPMMaxRequeues it returns
// a retryable 429 so the caller falls back to the next channel.
func relayToChannelWithRPMQueue(c *gin.Context, relayInfo *relaycommon.RelayInfo, channel *model.Channel, relayFormat types.RelayFormat) *types.NewAPIError {
	deadline := time.Now().Add(channelRPMMaxWait)
	for requeues := 0; ; requeues++ {
		if waitErr := model.WaitChannelRPMSlot(c.Request.Context(), channel.Id, deadline); waitErr != nil {
			if errors.Is(waitErr, model.ErrChannelRPMWaitTimeout) {
				logger.LogInfo(c, fmt.Sprintf("channel #%d has no requests-per-minute slot within %s; trying the next channel", channel.Id, channelRPMMaxWait))
				return types.NewErrorWithStatusCode(waitErr, types.ErrorCodeBadResponseStatusCode, http.StatusTooManyRequests)
			}
			return types.NewOpenAIError(fmt.Errorf("client request canceled: %w", waitErr), types.ErrorCodeBadResponse, http.StatusRequestTimeout, types.ErrOptionWithSkipRetry())
		}

		bodyStorage, bodyErr := common.GetBodyStorage(c)
		if bodyErr != nil {
			// Ensure consistent 413 for oversized bodies even when error occurs later (e.g., retry path)
			if common.IsRequestBodyTooLargeError(bodyErr) || errors.Is(bodyErr, common.ErrRequestBodyTooLarge) {
				return types.NewErrorWithStatusCode(fmt.Errorf("%w: %w", errRequestBodyUnavailable, bodyErr), types.ErrorCodeReadRequestBodyFailed, http.StatusRequestEntityTooLarge, types.ErrOptionWithSkipRetry())
			}
			return types.NewErrorWithStatusCode(fmt.Errorf("%w: %w", errRequestBodyUnavailable, bodyErr), types.ErrorCodeReadRequestBodyFailed, http.StatusBadRequest, types.ErrOptionWithSkipRetry())
		}
		c.Request.Body = io.NopCloser(bodyStorage)
		c.Set(common.UpstreamRequestIdKey, "")

		var newAPIError *types.NewAPIError
		switch relayFormat {
		case types.RelayFormatOpenAIRealtime:
			newAPIError = relay.WssHelper(c, relayInfo)
		case types.RelayFormatClaude:
			newAPIError = relay.ClaudeHelper(c, relayInfo)
		case types.RelayFormatGemini:
			newAPIError = geminiRelayHandler(c, relayInfo)
		default:
			newAPIError = relayHandler(c, relayInfo)
		}
		if !shouldRequeueOnUpstreamRateLimit(c, relayInfo, channel, newAPIError, deadline, requeues) {
			if isUpstreamRateLimit(newAPIError) {
				model.PauseChannelAfterRateLimit(channel.Id)
			}
			return newAPIError
		}
		model.PauseChannelAfterRateLimit(channel.Id)
		logger.LogInfo(c, fmt.Sprintf("channel #%d returned 429; queued for its next requests-per-minute slot", channel.Id))
		// The first attempt may carry only the channel's id, type and name, so
		// reload the full channel before setting up the next attempt.
		fullChannel, cacheErr := model.CacheGetChannel(channel.Id)
		if cacheErr != nil || fullChannel == nil {
			return newAPIError
		}
		if setupErr := middleware.SetupContextForSelectedChannel(c, fullChannel, relayInfo.OriginModelName); setupErr != nil {
			return setupErr
		}
	}
}

func isUpstreamRateLimit(err *types.NewAPIError) bool {
	return err != nil && (err.UpstreamStatusCode == http.StatusTooManyRequests || err.StatusCode == http.StatusTooManyRequests)
}

func shouldRequeueOnUpstreamRateLimit(c *gin.Context, relayInfo *relaycommon.RelayInfo, channel *model.Channel, err *types.NewAPIError, deadline time.Time, requeues int) bool {
	if !isUpstreamRateLimit(err) || model.ChannelRPMLimit(channel.Id) <= 0 {
		return false
	}
	if requeues >= channelRPMMaxRequeues {
		return false
	}
	if relayInfo.SendResponseCount > 0 || c.Writer.Written() {
		return false
	}
	return c.Request.Context().Err() == nil && time.Now().Before(deadline)
}

func isTerminalBodyError(err *types.NewAPIError) bool {
	return err != nil && errors.Is(err.Err, errRequestBodyUnavailable)
}
