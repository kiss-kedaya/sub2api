package service

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func newBedrockCCCompatTestService(groupID int64) *GatewayService {
	ch := &Channel{
		ID:             501,
		Status:         StatusActive,
		FeaturesConfig: map[string]any{featureKeyBedrockCCCompat: true},
	}
	chSvc := &ChannelService{}
	chSvc.cache.Store(&channelCache{
		channelByGroupID: map[int64]*Channel{groupID: ch},
		byID:             map[int64]*Channel{ch.ID: ch},
		loadedAt:         time.Now(),
	})
	return &GatewayService{channelService: chSvc}
}

// bedrock_cc_compat 渠道也必须按最终 beta tokens 决定 context_management 的保留/剥离，
// 不能在 beta 解析之前无条件删除。
func TestApplyBedrockCCCompat_ContextManagementFollowsBetaAuthorization(t *testing.T) {
	gin.SetMode(gin.TestMode)
	groupID := int64(73)
	svc := newBedrockCCCompatTestService(groupID)
	account := &Account{Platform: PlatformAnthropic, Type: AccountTypeBedrock}
	model := "us.anthropic.claude-opus-4-6-v1"
	body := []byte(`{"model":"us.anthropic.claude-opus-4-6-v1","max_tokens":1024,"context_management":{"edits":[{"type":"compact_20260112","trigger":{"type":"input_tokens","value":50000}}]},"messages":[{"role":"user","content":"hi"}]}`)

	newContext := func(beta string) *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		if beta != "" {
			c.Request.Header.Set("Anthropic-Beta", beta)
		}
		return c
	}

	t.Run("compact beta keeps context_management", func(t *testing.T) {
		c := newContext("compact-2026-01-12")
		out := svc.ApplyBedrockCCCompat(c, body, model, account, &groupID)
		require.True(t, gjson.GetBytes(out, "context_management").Exists(),
			"context_management must survive cc-compat sanitization when compact beta is authorized")
		require.Equal(t, "compact_20260112", gjson.GetBytes(out, "context_management.edits.0.type").String())
		require.Contains(t, c.GetHeader("anthropic-beta"), "compact-2026-01-12")
	})

	t.Run("context-management beta keeps context_management", func(t *testing.T) {
		c := newContext("context-management-2025-06-27")
		out := svc.ApplyBedrockCCCompat(c, body, model, account, &groupID)
		require.True(t, gjson.GetBytes(out, "context_management").Exists())
	})

	t.Run("no authorized beta strips context_management", func(t *testing.T) {
		c := newContext("")
		out := svc.ApplyBedrockCCCompat(c, body, model, account, &groupID)
		require.False(t, gjson.GetBytes(out, "context_management").Exists())
	})
}
