//go:build unit

package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	coderws "github.com/coder/websocket"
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

	t.Run("GatewayService scheduling and models catalog respect filterOnly allowlist", func(t *testing.T) {
		accFilter := &Account{
			ID:       106,
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":       "test-key",
				"model_mapping": map[string]any{"gpt-5.4": "gpt-5.4-alias"},
			},
			Extra: map[string]any{
				"openai_passthrough":              true,
				"openai_passthrough_model_filter": true,
			},
		}
		accOpen := &Account{
			ID:       107,
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":       "test-key",
				"model_mapping": map[string]any{"gpt-5.4": "gpt-5.4-alias"},
			},
			Extra: map[string]any{
				"openai_passthrough": true,
			},
		}
		gw := &GatewayService{}
		checkModel := func(a *Account, model string) bool { return a.IsModelSupported(model) }
		require.True(t, gw.isModelSupportedByAccountWithChecker(accFilter, "gpt-5.4", checkModel))
		require.False(t, gw.isModelSupportedByAccountWithChecker(accFilter, "gpt-4o", checkModel))
		require.True(t, gw.isModelSupportedByAccountWithChecker(accOpen, "gpt-4o", checkModel))

		require.False(t, accountPassthroughsAllModels(accFilter))
		require.True(t, accountPassthroughsAllModels(accOpen))

		models, closed := modelsFromSchedulableAccountsWithState([]Account{*accFilter}, PlatformOpenAI)
		require.True(t, closed, "filterOnly passthrough account must expose a closed model allowlist in group catalog")
		require.Equal(t, []string{"gpt-5.4"}, models)

		openModels, openClosed := modelsFromSchedulableAccountsWithState([]Account{*accOpen}, PlatformOpenAI)
		require.False(t, openClosed)
		require.Nil(t, openModels)
	})

	t.Run("reasoning mode normalization skips GetMappedModel when filterOnly enabled", func(t *testing.T) {
		// gpt-6.3-astra preserves reasoning.effort="xhigh", whereas gpt-5.4 would be treated differently
		// if account.GetMappedModel renamed it during OAuth compatibility normalization.
		acc := &Account{
			ID:       108,
			Platform: PlatformOpenAI,
			Type:     AccountTypeOAuth,
			Credentials: map[string]any{
				"access_token":  "tok-test",
				"model_mapping": map[string]any{"gpt-6.3-astra": "gpt-5.2-codex"},
			},
			Extra: map[string]any{
				"openai_passthrough":              true,
				"openai_passthrough_model_filter": true,
			},
		}
		// reasoning.mode on Astra is preserved verbatim while non-Astra rewrites it to reasoning.effort.
		body := []byte(`{"model":"gpt-6.3-astra","instructions":"hi","stream":true,"reasoning":{"mode":"deep"},"input":"ping"}`)
		out, _, err := normalizeOpenAIResponsesCompatibilityBodyWithContext(nil, body, acc, false, false, false)
		require.NoError(t, err)
		require.Equal(t, "deep", gjson.GetBytes(out, "reasoning.mode").String(),
			"filterOnly must NOT rename gpt-6.3-astra via model_mapping during reasoning.mode normalization")
	})

	t.Run("WS ingress passthrough skips GetMappedModel renaming", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		var capturedModel string
		wsServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, err := acceptOpenAITestWS(w, r, nil)
			if err != nil {
				t.Errorf("upgrade ws failed: %v", err)
				return
			}
			defer func() { _ = conn.Close() }()
			var req map[string]any
			if err := conn.ReadJSON(&req); err != nil {
				t.Errorf("read ws req failed: %v", err)
				return
			}
			if m, ok := req["model"].(string); ok {
				capturedModel = m
			}
			_ = conn.WriteJSON(map[string]any{
				"type": "response.completed",
				"response": map[string]any{
					"id":    "resp_ws_filter_1",
					"model": capturedModel,
					"usage": map[string]any{"input_tokens": 2, "output_tokens": 1},
				},
			})
		}))
		defer wsServer.Close()

		cfg := &config.Config{}
		cfg.Security.URLAllowlist.Enabled = false
		cfg.Security.URLAllowlist.AllowInsecureHTTP = true
		cfg.Security.URLAllowlist.AllowPrivateHosts = true
		cfg.Gateway.OpenAIWS.Enabled = true
		cfg.Gateway.OpenAIWS.APIKeyEnabled = true
		cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
		svc := &OpenAIGatewayService{
			cfg:              cfg,
			openaiWSResolver: NewOpenAIWSProtocolResolver(cfg),
			toolCorrector:    NewCodexToolCorrector(),
		}
		acc := &Account{
			ID:          109,
			Name:        "ws-filter-acc",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Concurrency: 1,
			Credentials: map[string]any{
				"api_key":       "test-key",
				"base_url":      wsServer.URL,
				"model_mapping": map[string]any{"gpt-5.4": "gpt-5.4-renamed"},
			},
			Extra: map[string]any{
				"openai_passthrough":              true,
				"openai_passthrough_model_filter": true,
				"responses_websockets_v2_enabled": true,
			},
		}

		// Test WS ingress normalization via client websocket -> ProxyResponsesWebSocketFromClient
		serverErrCh := make(chan error, 1)
		ingressSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			conn, acceptErr := coderws.Accept(w, r, &coderws.AcceptOptions{InsecureSkipVerify: true})
			if acceptErr != nil {
				serverErrCh <- acceptErr
				return
			}
			defer func() { _ = conn.CloseNow() }()
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			req := r.Clone(r.Context())
			req.Header = req.Header.Clone()
			req.Header.Set("User-Agent", "unit-test-agent/1.0")
			c.Request = req
			readCtx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
			_, firstMsg, readErr := conn.Read(readCtx)
			cancel()
			if readErr != nil {
				serverErrCh <- readErr
				return
			}
			serverErrCh <- svc.ProxyResponsesWebSocketFromClient(r.Context(), c, conn, acc, "test-key", firstMsg, nil)
		}))
		defer ingressSrv.Close()

		dialCtx, cancelDial := context.WithTimeout(context.Background(), 3*time.Second)
		clientConn, _, err := coderws.Dial(dialCtx, "ws"+strings.TrimPrefix(ingressSrv.URL, "http"), nil)
		cancelDial()
		require.NoError(t, err)
		defer func() { _ = clientConn.CloseNow() }()

		writeCtx, cancelWrite := context.WithTimeout(context.Background(), 3*time.Second)
		require.NoError(t, clientConn.Write(writeCtx, coderws.MessageText, []byte(`{"type":"response.create","model":"gpt-5.4","stream":false,"input":[{"type":"input_text","text":"hello"}]}`)))
		cancelWrite()

		readCtx, cancelRead := context.WithTimeout(context.Background(), 5*time.Second)
		_, respBytes, err := clientConn.Read(readCtx)
		cancelRead()
		require.NoError(t, err)
		require.Equal(t, "resp_ws_filter_1", gjson.GetBytes(respBytes, "response.id").String())
		require.NoError(t, clientConn.Close(coderws.StatusNormalClosure, "done"))
		select {
		case srvErr := <-serverErrCh:
			require.NoError(t, srvErr)
		case <-time.After(5 * time.Second):
			t.Fatal("timeout waiting for WS ingress handler")
		}
		require.Equal(t, "gpt-5.4", capturedModel, "WS ingress passthrough/filterOnly must NOT rename model via model_mapping")
	})

	t.Run("auxiliary consumers treat model_mapping as allowlist only when filterOnly enabled", func(t *testing.T) {
		filterAcc := Account{
			ID:       110,
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":       "test-key",
				"model_mapping": map[string]any{"gpt-5.4": "gpt-5.4-renamed"},
			},
			Extra: map[string]any{
				"openai_passthrough":              true,
				"openai_passthrough_model_filter": true,
			},
		}
		normalAcc := Account{
			ID:       111,
			Platform: PlatformOpenAI,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":       "test-key",
				"model_mapping": map[string]any{"gpt-5.4": "gpt-5.4-renamed"},
			},
		}
		require.Equal(t, "gpt-5.4", filterAcc.mappedModelForRequest("gpt-5.4"))
		require.Empty(t, accountMappedModelsFrom([]Account{filterAcc}, "gpt-5.4"),
			"filterOnly accounts must not contribute account-mapped fallback billing models")
		require.Equal(t, []string{"gpt-5.4-renamed"}, accountMappedModelsFrom([]Account{normalAcc}, "gpt-5.4"),
			"non-filter accounts must keep account-mapped fallback billing models")
	})
}
