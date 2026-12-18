//go:build unit

package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestOpenAIPassthroughModelFilter_FullWiring(t *testing.T) {
	t.Run("isModelConfigured enforces model_mapping allowlist when filterOnly enabled", func(t *testing.T) {
		accFilter := &Account{
			ID:       101,
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key": "test-key",
				"model_mapping": map[string]any{
					"gpt-5.4":     "gpt-5.4-upstream-alias",
					"gpt-image-1": "gpt-image-2",
				},
			},
			Extra: map[string]any{
				"openai_passthrough":              true,
				"openai_passthrough_model_filter": true,
			},
		}
		require.True(t, accFilter.IsOpenAIPassthroughModelFilterEnabled())
		require.True(t, accFilter.IsModelSupported("gpt-5.4"))
		require.True(t, accFilter.IsModelSupported("gpt-image-1"))
		require.False(t, accFilter.IsModelSupported("gpt-4o"), "unlisted model must be rejected when filterOnly is enabled")

		// Without filterOnly, passthrough still admits all models (#4936).
		accPlainPassthrough := &Account{
			ID:       102,
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":       "test-key",
				"model_mapping": map[string]any{"gpt-5.4": "gpt-5.4-upstream-alias"},
			},
			Extra: map[string]any{
				"openai_passthrough": true,
			},
		}
		require.False(t, accPlainPassthrough.IsOpenAIPassthroughModelFilterEnabled())
		require.True(t, accPlainPassthrough.IsModelSupported("gpt-4o"))
	})

	t.Run("billing and forward model resolution skip renaming when filterOnly enabled", func(t *testing.T) {
		acc := &Account{
			ID:       103,
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":       "test-key",
				"model_mapping": map[string]any{"gpt-5.4": "gpt-5.4-renamed"},
			},
			Extra: map[string]any{
				"openai_passthrough":              true,
				"openai_passthrough_model_filter": true,
				"use_chat_completions_api":        true,
			},
		}
		require.Equal(t, "gpt-5.4", resolveOpenAIForwardModel(acc, "gpt-5.4", ""))
		billingModel, upstreamModel := resolveOpenAIForwardMappedModels(acc, "gpt-5.4", false)
		require.Equal(t, "gpt-5.4", billingModel)
		require.Equal(t, "gpt-5.4", upstreamModel)
	})

	t.Run("forwardOpenAIImagesOAuth skips GetMappedModel renaming when filterOnly enabled", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		upstream := &httpUpstreamRecorder{
			resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body: io.NopCloser(strings.NewReader(
					"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_img_1\",\"model\":\"gpt-image-1\",\"output\":[{\"type\":\"image_generation_call\",\"result\":\"QUJD\"}],\"usage\":{\"input_tokens\":10,\"output_tokens\":5}}}\n\n",
				)),
			},
		}
		cfg := &config.Config{}
		cfg.Security.URLAllowlist.Enabled = false
		svc := &OpenAIGatewayService{cfg: cfg, httpUpstream: upstream}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)

		acc := &Account{
			ID:       104,
			Platform: PlatformOpenAI,
			Type:     AccountTypeOAuth,
			Credentials: map[string]any{
				"access_token": "tok-test",
				"model_mapping": map[string]any{
					"gpt-image-1": "gpt-image-2",
				},
			},
			Extra: map[string]any{
				"openai_passthrough":              true,
				"openai_passthrough_model_filter": true,
			},
		}
		parsed := &OpenAIImagesRequest{
			Endpoint: openAIImagesGenerationsEndpoint,
			Model:    "gpt-image-1",
			Prompt:   "draw a duck",
			N:        1,
		}
		res, err := svc.forwardOpenAIImagesOAuth(context.Background(), c, acc, parsed, "")
		require.NoError(t, err)
		require.NotNil(t, res)
		require.NotNil(t, upstream.lastReq)
		require.Equal(t, "gpt-image-1", gjson.GetBytes(upstream.lastBody, "tools.0.model").String(),
			"Responses images OAuth must NOT rename image_generation tool model via model_mapping when filterOnly is enabled")
		require.Equal(t, "gpt-image-1", c.GetString(OpsUpstreamModelKey))
	})

	t.Run("OAuth passthrough skips GetMappedModel renaming when filterOnly enabled", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		upstream := &httpUpstreamRecorder{
			resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body: io.NopCloser(strings.NewReader(
					"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_pt_1\",\"model\":\"gpt-5.4\",\"usage\":{\"input_tokens\":5,\"output_tokens\":3}}}\n\n",
				)),
			},
		}
		cfg := &config.Config{}
		cfg.Security.URLAllowlist.Enabled = false
		svc := &OpenAIGatewayService{cfg: cfg, httpUpstream: upstream}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		SetOpenAIClientTransport(c, OpenAIClientTransportHTTP)

		// Map gpt-5.4 -> o3 (which has different reasoning effort rules) to prove filterOnly does NOT rename.
		acc := &Account{
			ID:       105,
			Platform: PlatformOpenAI,
			Type:     AccountTypeOAuth,
			Credentials: map[string]any{
				"access_token":  "tok-test",
				"model_mapping": map[string]any{"gpt-5.4": "o3"},
			},
			Extra: map[string]any{
				"openai_passthrough":              true,
				"openai_passthrough_model_filter": true,
			},
		}
		reqBody := []byte(`{"model":"gpt-5.4","instructions":"be helpful","stream":true,"input":"hi"}`)
		res, err := svc.Forward(context.Background(), c, acc, reqBody)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.NotNil(t, upstream.lastReq)
		require.Equal(t, "gpt-5.4", gjson.GetBytes(upstream.lastBody, "model").String())
	})
}
