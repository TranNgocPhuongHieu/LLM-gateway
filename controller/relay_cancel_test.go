package controller

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/TranNgocPhuongHieu/LLM-gateway/common"
	"github.com/TranNgocPhuongHieu/LLM-gateway/constant"
	"github.com/TranNgocPhuongHieu/LLM-gateway/model"
	relaycommon "github.com/TranNgocPhuongHieu/LLM-gateway/relay/common"
	"github.com/TranNgocPhuongHieu/LLM-gateway/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// clientCanceledStreamError is what the stream handlers return once the
// client has gone (relay-claude.go validateClaudeStreamEnd and friends).
func clientCanceledStreamError() *types.NewAPIError {
	return types.NewOpenAIError(fmt.Errorf("client request canceled: %w", context.Canceled), types.ErrorCodeBadResponse, http.StatusRequestTimeout, types.ErrOptionWithSkipRetry())
}

func TestClassifyCancelledRelayError(t *testing.T) {
	doRequestFailed := types.NewError(context.Canceled, types.ErrorCodeDoRequestFailed, types.ErrOptionWithHideErrMsg("upstream error: do request failed"))
	readCanceled := types.NewErrorWithStatusCode(fmt.Errorf("read upstream body: %w", context.Canceled), types.ErrorCodeBadResponseBody, http.StatusInternalServerError)
	for _, tc := range []struct {
		name        string
		err         *types.NewAPIError
		stream      bool
		events      int
		waited      time.Duration
		wantStatus  int
		wantCode    types.ErrorCode
		wantMessage string
	}{
		{"answering", clientCanceledStreamError(), true, 12, 40 * time.Second, 499, errorCodeClientClosedRequest,
			"client closed the request after 40s while the upstream was answering (12 events received)"},
		{"answering long", clientCanceledStreamError(), true, 3, 300 * time.Second, 499, errorCodeClientClosedRequest,
			"client closed the request after 300s while the upstream was answering (3 events received)"},
		{"silent briefly", clientCanceledStreamError(), true, 0, 59 * time.Second, 499, errorCodeClientClosedRequest,
			"client closed the request after 59s, before the upstream responded"},
		{"silent at threshold", clientCanceledStreamError(), true, 0, 60 * time.Second, http.StatusGatewayTimeout, errorCodeUpstreamNoResponse,
			"upstream sent no response within 60s; the client gave up"},
		{"no response headers", doRequestFailed, true, 0, 118 * time.Second, http.StatusGatewayTimeout, errorCodeUpstreamNoResponse,
			"upstream sent no response within 118s; the client gave up"},
		{"non-stream long wait", doRequestFailed, false, 0, 200 * time.Second, 499, errorCodeClientClosedRequest,
			"client closed the request after 200s, before the upstream responded"},
		{"wrapped context error", readCanceled, true, 5, 10 * time.Second, 499, errorCodeClientClosedRequest,
			"client closed the request after 10s while the upstream was answering (5 events received)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := classifyCancelledRelayError(tc.err, tc.stream, tc.events, tc.waited)
			if got.StatusCode != tc.wantStatus || got.GetErrorCode() != tc.wantCode || got.Error() != tc.wantMessage {
				t.Fatalf("got %d %s %q, want %d %s %q", got.StatusCode, got.GetErrorCode(), got.Error(), tc.wantStatus, tc.wantCode, tc.wantMessage)
			}
			if !types.IsSkipRetryError(got) {
				t.Fatal("a classified cancel must not be retried")
			}
		})
	}
}

func TestClassifyCancelledRelayErrorKeepsRealFailures(t *testing.T) {
	upstreamTimeout := types.NewOpenAIError(errors.New("upstream timed out"), types.ErrorCodeBadResponse, http.StatusRequestTimeout)
	upstreamTimeout.UpstreamStatusCode = http.StatusRequestTimeout
	for _, tc := range []struct {
		name string
		err  *types.NewAPIError
	}{
		{"upstream error event", types.WithClaudeError(types.ClaudeError{Type: "api_error", Message: "generation timed out"}, http.StatusInternalServerError)},
		{"upstream HTTP 408", upstreamTimeout},
		{"gateway 502", types.NewOpenAIError(errors.New("interrupted"), types.ErrorCodeBadResponse, http.StatusBadGateway)},
		{"nil", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := classifyCancelledRelayError(tc.err, true, 0, 120*time.Second); got != tc.err {
				t.Fatalf("rewrote %v into %v", tc.err, got)
			}
		})
	}
}

func TestProcessChannelErrorRecordsCancelCause(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	if err != nil {
		t.Fatal(err)
	}
	conn, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	conn.SetMaxOpenConns(1)
	oldDB, oldLogDB, oldRedis, oldLogging := model.DB, model.LOG_DB, common.RedisEnabled, constant.ErrorLogEnabled
	model.DB, model.LOG_DB, common.RedisEnabled, constant.ErrorLogEnabled = db, db, false, true
	t.Cleanup(func() {
		model.DB, model.LOG_DB, common.RedisEnabled, constant.ErrorLogEnabled = oldDB, oldLogDB, oldRedis, oldLogging
		_ = conn.Close()
	})
	if err := db.AutoMigrate(&model.Log{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Exec("CREATE TABLE users (id INTEGER PRIMARY KEY, setting TEXT)").Error; err != nil {
		t.Fatal(err)
	}

	type metadata struct {
		Cancelled *bool  `json:"request_cancelled"`
		Cause     string `json:"cancel_cause"`
		Events    *int   `json:"upstream_events"`
		Origin    string `json:"failure_origin"`
		Status    int    `json:"status_code"`
	}
	events := func(n int) *int { return &n }
	yes, no := true, false
	for _, tc := range []struct {
		name      string
		cancelled bool
		events    int
		waited    time.Duration
		err       *types.NewAPIError
		want      metadata
	}{
		{"client left mid-answer", true, 7, 45 * time.Second, clientCanceledStreamError(),
			metadata{&yes, cancelCauseClient, events(7), "client", 499}},
		{"upstream silent", true, 0, 90 * time.Second, clientCanceledStreamError(),
			metadata{&yes, cancelCauseUpstreamNoResponse, events(0), "upstream", http.StatusGatewayTimeout}},
		{"upstream error event", true, 2, 30 * time.Second, types.WithClaudeError(types.ClaudeError{Type: "api_error", Message: "generation timed out"}, http.StatusInternalServerError),
			metadata{&yes, cancelCauseUpstreamError, events(2), "", http.StatusInternalServerError}},
		{"client still connected", false, 0, 90 * time.Second, types.NewOpenAIError(errors.New("bad gateway"), types.ErrorCodeBadResponse, http.StatusBadGateway),
			metadata{&no, "", nil, "", http.StatusBadGateway}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := db.Exec("DELETE FROM logs").Error; err != nil {
				t.Fatal(err)
			}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(`{}`)).WithContext(ctx)
			if tc.cancelled {
				cancel()
			}
			c.Set("id", 1)
			info := &relaycommon.RelayInfo{IsStream: true, StartTime: time.Now().Add(-tc.waited), ReceivedResponseCount: tc.events}
			relayErr := tc.err
			if c.Request.Context().Err() != nil {
				relayErr = classifyCancelledRelayError(relayErr, info.IsStream, info.ReceivedResponseCount, time.Since(info.StartTime))
			}
			processChannelError(c, *types.NewChannelError(26, 0, "kiro", false, "", false), relayErr, info, true)

			var logs []model.Log
			if err := db.Find(&logs).Error; err != nil {
				t.Fatal(err)
			}
			if len(logs) != 1 {
				t.Fatalf("got %d logs, want 1", len(logs))
			}
			var got metadata
			if err := json.Unmarshal([]byte(logs[0].Other), &got); err != nil {
				t.Fatal(err)
			}
			if got.Cancelled == nil || *got.Cancelled != *tc.want.Cancelled || got.Cause != tc.want.Cause || got.Origin != tc.want.Origin || got.Status != tc.want.Status ||
				(got.Events == nil) != (tc.want.Events == nil) || got.Events != nil && *got.Events != *tc.want.Events {
				t.Fatalf("metadata = %s, want %+v", logs[0].Other, tc.want)
			}
		})
	}
}

func TestCountsAsPerfFailureSkipsClientCancels(t *testing.T) {
	clientCancel := classifyCancelledRelayError(clientCanceledStreamError(), true, 4, 20*time.Second)
	silentUpstream := classifyCancelledRelayError(clientCanceledStreamError(), true, 0, 90*time.Second)
	for _, tc := range []struct {
		name string
		err  *types.NewAPIError
		want bool
	}{
		{"client cancel", clientCancel, false},
		{"upstream sent nothing", silentUpstream, true},
		{"gateway 502", types.NewOpenAIError(errors.New("interrupted"), types.ErrorCodeBadResponse, http.StatusBadGateway), true},
		{"success", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := countsAsPerfFailure(tc.err); got != tc.want {
				t.Fatalf("countsAsPerfFailure = %v, want %v", got, tc.want)
			}
		})
	}
}
