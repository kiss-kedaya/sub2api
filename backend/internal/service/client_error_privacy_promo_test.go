package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/model"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestClientErrorPrivacyAutoMasksVendorPromoEvenWhenGroupRedactionDisabled(t *testing.T) {
	gin.SetMode(gin.TestMode)

	const promoBody = `{"type":"error","error":{"type":"invalid_request_error","code":"invalid_key","param":"messages.0.content","message":"您的Key已作废，请加QQ群：123456789 或微信: relay_kf，TG群 t.me/bad_relay，前往官网 https://bad-relay.example 重新创建Key；详见 https://docs.anthropic.com/en/api/errors"}}`

	for _, redact := range []bool{false, true} {
		name := "redact_disabled"
		if redact {
			name = "redact_enabled"
		}
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			req := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			req = req.WithContext(context.WithValue(req.Context(), ctxkey.Group, &Group{
				ID:                   201,
				Platform:             PlatformAnthropic,
				RedactUpstreamErrors: redact,
			}))
			c.Request = req

			cleaned := sanitizeClientUpstreamErrorBodyForContext(c, http.StatusBadRequest, []byte(promoBody))
			cleanedStr := string(cleaned)
			for _, bad := range []string{"Key已作废", "QQ群", "123456789", "微信", "relay_kf", "TG群", "t.me", "bad_relay", "官网", "bad-relay.example", "重新创建Key"} {
				require.NotContains(t, cleanedStr, bad)
			}
			require.Equal(t, "invalid_request_error", gjson.GetBytes(cleaned, "error.type").String())
			require.Equal(t, "invalid_key", gjson.GetBytes(cleaned, "error.code").String())
			require.Equal(t, "messages.0.content", gjson.GetBytes(cleaned, "error.param").String())
			require.Contains(t, cleanedStr, "https://docs.anthropic.com/en/api/errors")
		})
	}

	t.Run("unicode_escaped_json_promo_masked_when_redact_disabled", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		req = req.WithContext(context.WithValue(req.Context(), ctxkey.Group, &Group{
			ID:                   202,
			Platform:             PlatformAnthropic,
			RedactUpstreamErrors: false,
		}))
		c.Request = req

		escaped := []byte(`{"type":"error","error":{"type":"api_error","message":"\u60a8\u7684Key\u5df2\u4f5c\u5e9f\uff0c\u8bf7\u8054\u7cfb\u5ba2\u670d VX: relay_vip"}}`)
		cleaned := sanitizeClientUpstreamErrorBodyForContext(c, http.StatusBadGateway, escaped)
		require.NotContains(t, string(cleaned), "Key已作废")
		require.NotContains(t, string(cleaned), "联系客服")
		require.NotContains(t, string(cleaned), "relay_vip")
		require.Equal(t, "api_error", gjson.GetBytes(cleaned, "error.type").String())
	})

	t.Run("successful_200_model_output_mentioning_promo_is_untouched", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		req = req.WithContext(context.WithValue(req.Context(), ctxkey.Group, &Group{
			ID:                   203,
			Platform:             PlatformAnthropic,
			RedactUpstreamErrors: false,
		}))
		c.Request = req

		okBody := `{"id":"msg_1","type":"message","content":[{"type":"text","text":"请加QQ群 123456789 联系客服前往官网"}]}`
		cleaned := sanitizeClientUpstreamErrorBodyForContext(c, http.StatusOK, []byte(okBody))
		require.Equal(t, okBody, string(cleaned))
	})

	t.Run("error_passthrough_matches_raw_promo_keywords_then_masks_client_message", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		req = req.WithContext(context.WithValue(req.Context(), ctxkey.Group, &Group{
			ID:                   204,
			Platform:             PlatformAnthropic,
			RedactUpstreamErrors: false,
		}))
		c.Request = req

		rules := &ErrorPassthroughService{}
		rules.setLocalCache([]*model.ErrorPassthroughRule{{
			ID:              1,
			Enabled:         true,
			ErrorCodes:      []int{400},
			Keywords:        []string{"中转站"},
			MatchMode:       model.MatchModeAny,
			PassthroughCode: true,
			PassthroughBody: true,
		}})
		BindErrorPassthroughService(c, rules)

		rawBody := []byte(`{"error":{"message":"invalid model; 欢迎使用极速中转站，加QQ群 123456789 联系客服"}}`)
		status, errType, errMsg, matched := applyErrorPassthroughRule(c, PlatformAnthropic, http.StatusBadRequest, rawBody, http.StatusBadGateway, "upstream_error", "Upstream request failed")
		require.True(t, matched)
		require.Equal(t, http.StatusBadRequest, status)
		require.Equal(t, "upstream_error", errType)
		require.Contains(t, errMsg, "invalid model")
		for _, bad := range []string{"极速中转站", "中转站", "QQ群", "123456789", "联系客服"} {
			require.NotContains(t, errMsg, bad)
		}
	})

	t.Run("openai_compat_error_path_masks_promo_even_when_redact_disabled", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		req = req.WithContext(context.WithValue(req.Context(), ctxkey.Group, &Group{
			ID:                   205,
			Platform:             PlatformOpenAI,
			RedactUpstreamErrors: false,
		}))
		c.Request = req

		svc := &OpenAIGatewayService{cfg: &config.Config{}}
		account := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
		resp := &http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     make(http.Header),
			Body:       io.NopCloser(strings.NewReader(`{"error":{"type":"invalid_request_error","message":"bad param; 请加微信 relay_kf 重新创建Key"}}`)),
		}
		_, err := svc.handleCompatErrorResponse(resp, c, account, writeChatCompletionsError)
		require.Error(t, err)
		require.Equal(t, http.StatusBadRequest, rec.Code)
		require.Contains(t, rec.Body.String(), "bad param")
		require.NotContains(t, rec.Body.String(), "微信")
		require.NotContains(t, rec.Body.String(), "relay_kf")
		require.NotContains(t, rec.Body.String(), "重新创建Key")
	})
}
