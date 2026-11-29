package controller

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/TranNgocPhuongHieu/LLM-gateway/common"
	"github.com/TranNgocPhuongHieu/LLM-gateway/model"
	relaycommon "github.com/TranNgocPhuongHieu/LLM-gateway/relay/common"
	"github.com/TranNgocPhuongHieu/LLM-gateway/relaykit/types"
	"github.com/gin-gonic/gin"
)

func setChannelRPMForTest(t *testing.T, id int, settings string) *model.Channel {
	t.Helper()
	old := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	ch := &model.Channel{Id: id, OtherSettings: settings}
	model.CacheUpdateChannel(ch)
	t.Cleanup(func() {
		model.CacheUpdateChannel(&model.Channel{Id: id, OtherSettings: "{}"})
		common.MemoryCacheEnabled = old
	})
	return ch
}

func TestRequeueOnUpstream429OnlyForCappedChannels(t *testing.T) {
	capped := setChannelRPMForTest(t, 987001, `{"rpm_limit":30}`)
	uncapped := setChannelRPMForTest(t, 987002, `{}`)
	rateLimited := types.NewErrorWithStatusCode(errors.New("rate limited"), types.ErrorCodeBadResponseStatusCode, http.StatusTooManyRequests)
	rateLimited.UpstreamStatusCode = http.StatusTooManyRequests
	serverErr := types.NewErrorWithStatusCode(errors.New("boom"), types.ErrorCodeBadResponseStatusCode, http.StatusInternalServerError)
	future := time.Now().Add(time.Minute)

	newCtx := func() *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		return c
	}
	info := &relaycommon.RelayInfo{}

	if !shouldRequeueOnUpstreamRateLimit(newCtx(), info, capped, rateLimited, future, 0) {
		t.Fatal("upstream 429 on a capped channel was not queued")
	}
	if shouldRequeueOnUpstreamRateLimit(newCtx(), info, uncapped, rateLimited, future, 0) {
		t.Fatal("upstream 429 on an uncapped channel was queued")
	}
	if shouldRequeueOnUpstreamRateLimit(newCtx(), info, capped, serverErr, future, 0) {
		t.Fatal("non-429 error was queued")
	}
	if shouldRequeueOnUpstreamRateLimit(newCtx(), info, capped, rateLimited, time.Now().Add(-time.Second), 0) {
		t.Fatal("queued past the wait deadline")
	}
	if shouldRequeueOnUpstreamRateLimit(newCtx(), &relaycommon.RelayInfo{SendResponseCount: 1}, capped, rateLimited, future, 0) {
		t.Fatal("queued after output already reached the client")
	}
	if shouldRequeueOnUpstreamRateLimit(newCtx(), info, capped, rateLimited, future, channelRPMMaxRequeues) {
		t.Fatal("requeued past the 429 budget instead of moving to the next channel")
	}
	canceled := newCtx()
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	canceled.Request = canceled.Request.WithContext(ctx)
	if shouldRequeueOnUpstreamRateLimit(canceled, info, capped, rateLimited, future, 0) {
		t.Fatal("queued after the client went away")
	}
}
