package service

import (
	"errors"
	"strings"
	"testing"
	"time"

	relaycommon "github.com/TranNgocPhuongHieu/LLM-gateway/relay/common"
	"github.com/TranNgocPhuongHieu/LLM-gateway/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestFailedRelayAttemptsAreLoggedUnderRootInfo(t *testing.T) {
	ctx, _ := gin.CreateTestContext(nil)
	info := &relaycommon.RelayInfo{StartTime: time.Now(), ChannelMeta: &relaycommon.ChannelMeta{}}

	RecordFailedRelayAttempt(ctx, 25, "Claude-kiro", types.NewErrorWithStatusCode(errors.New("upstream overloaded"), types.ErrorCodeBadResponseStatusCode, 529))
	RecordFailedRelayAttempt(ctx, 26, "Claude-kiro-token", types.NewErrorWithStatusCode(errors.New(strings.Repeat("x", 600)), types.ErrorCodeBadResponseStatusCode, 502))

	other := GenerateClaudeOtherInfo(ctx, info, 1, 1, 5, 0, 0.1, 0, 1.25, 0, 1.25, 0, 2, 0, -1).Snapshot()
	rootInfo, ok := other["root_info"].(map[string]any)
	require.True(t, ok, "failed attempts belong in root_info")
	attempts, ok := rootInfo["failed_attempts"].([]FailedRelayAttempt)
	require.True(t, ok)
	require.Len(t, attempts, 2)
	require.Equal(t, FailedRelayAttempt{
		ChannelID:   25,
		ChannelName: "Claude-kiro",
		StatusCode:  529,
		ErrorCode:   string(types.ErrorCodeBadResponseStatusCode),
		Message:     "upstream overloaded",
	}, attempts[0])
	require.Equal(t, failedRelayAttemptMessageMax+1, len([]rune(attempts[1].Message)))

	adminInfo, _ := other["admin_info"].(map[string]any)
	require.NotContains(t, adminInfo, "failed_attempts")
}

func TestNoFailedAttemptsLeavesRootInfoOut(t *testing.T) {
	ctx, _ := gin.CreateTestContext(nil)
	info := &relaycommon.RelayInfo{StartTime: time.Now(), ChannelMeta: &relaycommon.ChannelMeta{}}
	other := GenerateClaudeOtherInfo(ctx, info, 1, 1, 5, 0, 0.1, 0, 1.25, 0, 1.25, 0, 2, 0, -1).Snapshot()
	require.NotContains(t, other, "root_info")
}
