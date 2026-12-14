//go:build unit

package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestPricingGuardNeutral503Envelopes_ZeroInternalLeak(t *testing.T) {
	gin.SetMode(gin.TestMode)
	forbidden := []string{"channel", "group_id", "account", "upstream", "mapping", "litellm"}

	assertNoLeak := func(t *testing.T, body string) {
		t.Helper()
		lower := strings.ToLower(body)
		for _, word := range forbidden {
			require.NotContains(t, lower, word, "neutral 503 envelope must not leak internal term %q", word)
		}
		require.Contains(t, body, service.BillingPricingUnavailableClientMessage)
	}

	t.Run("anthropic_envelope", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		gh := &GatewayHandler{}
		writeAnthropicPricingUnavailableError(gh, c, false)
		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
		assertNoLeak(t, rec.Body.String())

		var payload map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
		errObj, ok := payload["error"].(map[string]any)
		require.True(t, ok)
		require.Equal(t, "api_error", errObj["type"])
		require.Equal(t, service.BillingPricingUnavailableClientMessage, errObj["message"])
	})

	t.Run("openai_envelope", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		oh := &OpenAIGatewayHandler{}
		writeOpenAIPricingUnavailableError(oh, c, false)
		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
		assertNoLeak(t, rec.Body.String())

		var payload map[string]any
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &payload))
		errObj, ok := payload["error"].(map[string]any)
		require.True(t, ok)
		require.Equal(t, "billing_configuration_error", errObj["type"])
		require.Equal(t, "model_pricing_unavailable", errObj["code"])
		require.Equal(t, service.BillingPricingUnavailableClientMessage, errObj["message"])
	})

	t.Run("gemini_envelope", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		writeGeminiPricingUnavailableError(c)
		require.Equal(t, http.StatusServiceUnavailable, rec.Code)
		assertNoLeak(t, rec.Body.String())
	})
}

func TestRetainedOpenAIUsage_SettlesOnEarlyPricingGuardReject(t *testing.T) {
	var settled bool
	retained := &retainedOpenAIUsage{}
	retained.retain(func() { settled = true })
	retained.settle(nil)
	require.True(t, settled, "Minor 2: retainedUsage.settle(nil) must flush retained prior attempt usage on reject")
}
