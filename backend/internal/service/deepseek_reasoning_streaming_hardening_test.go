//go:build unit

package service

import (
	"bytes"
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

// GW-01: All DeepSeek streaming paths align with resolveOpenAIRawChatStreamIntervalTimeout:
//   - openAIStreamSilenceBody owns the deadline exclusively (interval returns 0)
//   - DeepSeek accounts extend shorter stream_data_interval_timeout to deepSeekStreamSilenceLimit
//   - Non-DeepSeek accounts keep their configured interval / Grok idle timeout.
func TestDeepSeekStreamIntervalTimeoutAlignment(t *testing.T) {
	cfg := &config.Config{
		Gateway: config.GatewayConfig{
			StreamDataIntervalTimeout: 180,
		},
	}
	svc := &OpenAIGatewayService{cfg: cfg}
	dsAccount := &Account{ID: 701, Platform: PlatformDeepseek, Type: AccountTypeAPIKey}
	oaiAccount := &Account{ID: 702, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	grokAccount := &Account{ID: 703, Platform: PlatformGrok, Type: AccountTypeOAuth}

	cNormal, _ := gin.CreateTestContext(httptest.NewRecorder())
	cNormal.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	cPersist, _ := gin.CreateTestContext(httptest.NewRecorder())
	cPersist.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	cPersist.Set(openAIPersistentRequestContextKey, true)

	// Plain body: DeepSeek extends 180s -> deepSeekStreamSilenceLimit across raw & passthrough resolvers.
	require.Equal(t, deepSeekStreamSilenceLimit, resolveOpenAIRawChatStreamIntervalTimeout(cfg, dsAccount, nil))
	require.Equal(t, deepSeekStreamSilenceLimit, svc.resolveOpenAIPassthroughStreamInterval(cNormal, dsAccount))
	require.Equal(t, deepSeekStreamSilenceLimit, svc.resolveOpenAIPassthroughStreamIntervalForBody(cNormal, dsAccount, io.NopCloser(strings.NewReader(""))))
	require.Equal(t, 180*time.Second, svc.resolveOpenAIPassthroughStreamInterval(cNormal, oaiAccount))
	require.Equal(t, 180*time.Second, svc.resolveOpenAIPassthroughStreamInterval(cNormal, grokAccount))
	require.Zero(t, svc.resolveOpenAIPassthroughStreamInterval(cPersist, dsAccount))

	// openAIStreamSilenceBody wrapped: all resolvers return 0 so watchdog never races silence body.
	silenceCtx, cancel := context.WithCancelCause(context.Background())
	silenceBody := newOpenAIStreamSilenceBody(silenceCtx, cancel, io.NopCloser(strings.NewReader("")), nil, true)
	defer func() { _ = silenceBody.Close() }()

	require.Zero(t, resolveOpenAIRawChatStreamIntervalTimeout(cfg, dsAccount, silenceBody))
	require.Zero(t, svc.resolveOpenAIPassthroughStreamIntervalForBody(cNormal, dsAccount, silenceBody))
	require.Zero(t, applyDeepSeekStreamIntervalOverride(dsAccount, silenceBody, 180*time.Second))
	require.Zero(t, applyDeepSeekStreamIntervalOverride(oaiAccount, silenceBody, 180*time.Second))

	// When stream interval is disabled (0), override stays 0.
	zeroCfg := &config.Config{}
	require.Zero(t, resolveOpenAIRawChatStreamIntervalTimeout(zeroCfg, dsAccount, nil))
	require.Zero(t, applyDeepSeekStreamIntervalOverride(dsAccount, nil, 0))
}

// GW-03: Native CN DeepSeek Responses accounts must not silently strip
// max_output_tokens or input[i].content and retry on 400 on WS HTTP bridge or
// passthrough paths.
func TestGW03_DeepSeekNativeRejectedFieldRetryNotSilentlyStripped(t *testing.T) {
	gin.SetMode(gin.TestMode)

	dsNative := deepSeekNativeReplayAccount()
	oaiAcct := &Account{
		ID:          704,
		Name:        "oai-test",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{"api_key": "model-test-key"},
	}

	reqBody := []byte(`{"type":"response.create","model":"deepseek-v4.1-flash","max_output_tokens":65536,"input":"hello"}`)
	rejected400 := []byte(`{"error":{"type":"invalid_request_error","code":"unknown_parameter","param":"max_output_tokens","message":"Unknown parameter: 'max_output_tokens'."}}`)

	_, _, changedDS, err := normalizeOpenAIResponsesRejectedFieldRetryBodyForAccount(dsNative, http.StatusBadRequest, reqBody, rejected400)
	require.NoError(t, err)
	require.False(t, changedDS, "native DeepSeek must never strip max_output_tokens for retry")

	retriedOAI, _, changedOAI, err := normalizeOpenAIResponsesRejectedFieldRetryBodyForAccount(oaiAcct, http.StatusBadRequest, reqBody, rejected400)
	require.NoError(t, err)
	require.True(t, changedOAI, "non-DeepSeek accounts keep existing rejected-field retry")
	require.False(t, gjson.GetBytes(retriedOAI, "max_output_tokens").Exists())

	// Live WS HTTP bridge turn must make exactly 1 upstream attempt on native DeepSeek 400.
	upstream := &httpUpstreamRecorder{
		resp: &http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(bytes.NewReader(rejected400)),
		},
	}
	svc := &OpenAIGatewayService{
		cfg:          rawChatCompletionsTestConfig(),
		httpUpstream: upstream,
	}
	c, _ := deepSeekNativeReplayContext(21, "gw03-ws-bridge")
	_, bridgeErr := svc.proxyOpenAIWSHTTPBridgeTurn(
		context.Background(), c, dsNative, "model-test-key",
		reqBody, len(reqBody), "deepseek-v4.1-flash", "", "", "", "cache-id", 1,
		func([]byte) error { return nil },
	)
	require.Error(t, bridgeErr)
	require.Equal(t, 1, len(upstream.requests), "native DeepSeek WS HTTP bridge must not strip max_output_tokens and retry")
	require.Equal(t, int64(65536), gjson.GetBytes(upstream.lastBody, "max_output_tokens").Int())
}

// GW-04a2: GatewayService.ForwardAsResponses promotes legacy max_tokens via
// fallbackResponsesMaxOutputTokens when max_output_tokens is omitted.
func TestGW04a2_ForwardAsResponsesPromotesFallbackMaxTokens(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cfg := &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}
	upstream := &anthropicHTTPUpstreamRecorder{resp: queryAllowAnthropicSSE()}
	svc := &GatewayService{
		cfg:                  cfg,
		httpUpstream:         upstream,
		responseHeaderFilter: compileResponseHeaderFilter(cfg),
		claudeTokenProvider:  NewClaudeTokenProvider(nil, queryAllowTokenCache{}, nil),
	}
	body := []byte(`{"model":"claude-opus-4-8","input":"hi","max_tokens":12345,"stream":false}`)
	_, err := svc.ForwardAsResponses(
		context.Background(),
		queryAllowCtx(""),
		newAnthropicAPIKeyAccountForTest(),
		body,
		&ParsedRequest{Body: NewRequestBodyRef(body), Model: "claude-opus-4-8"},
	)
	require.NoError(t, err)
	require.Equal(t, int64(12345), gjson.GetBytes(upstream.lastBody, "max_tokens").Int())
}

// GW-04b: forwardViaNativeAnthropicCommon applies DeepSeek thinking replay
// placeholders (strictly deepseek-*) and exempts PlatformDeepseek from
// StripEmptyTextBlocks / FilterWebSearchHistoryBlocks while keeping them active
// for non-DeepSeek platforms.
func TestGW04b_ForwardViaNativeAnthropicCommon_DeepSeekPlaceholderAndPrefilterExemption(t *testing.T) {
	gin.SetMode(gin.TestMode)

	makeReqBody := func(model string) []byte {
		return []byte(`{
			"model":"` + model + `",
			"max_tokens":1024,
			"stream":true,
			"messages":[
				{"role":"user","content":[{"type":"text","text":"search"},{"type":"text","text":""}]},
				{"role":"assistant","content":[{"type":"tool_use","id":"toolu_1","name":"lookup","input":{"q":"go"}}]},
				{"role":"user","content":[{"type":"tool_result","tool_use_id":"toolu_1","content":"ok"}]}
			]
		}`)
	}

	t.Run("PlatformDeepseek injects thinking placeholder and skips StripEmptyTextBlocks", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{err: io.EOF}
		svc := &OpenAIGatewayService{
			cfg:            rawChatCompletionsTestConfig(),
			settingService: &SettingService{},
			httpUpstream:   upstream,
		}
		account := &Account{
			ID:       710,
			Name:     "ds-native-anth",
			Platform: PlatformDeepseek,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":      "model-test-key",
				"base_url":     "https://ds-anth.example.invalid/anthropic",
				"api_protocol": APIProtocolAnthropic,
			},
		}
		body := makeReqBody("deepseek-v4.1-flash")
		c := adaptiveProtocolTestContext("/v1/responses", body)
		_, _ = svc.forwardViaNativeAnthropicCommon(context.Background(), c, account, openAINativeAnthropicForwardSpec{
			startTime:     time.Now(),
			originalModel: "deepseek-v4.1-flash",
			billingModel:  "deepseek-v4.1-flash",
			upstreamModel: "deepseek-v4.1-flash",
			clientStream:  false,
			anthropicBody: body,
			writeError:    writeResponsesError,
		})
		require.NotEmpty(t, upstream.lastBody)
		// Assistant tool_use message must now begin with the neutral thinking placeholder.
		require.Equal(t, "thinking", gjson.GetBytes(upstream.lastBody, "messages.1.content.0.type").String())
		require.Equal(t, deepSeekThinkingPlaceholderText, gjson.GetBytes(upstream.lastBody, "messages.1.content.0.thinking").String())
		// PlatformDeepseek exempts StripEmptyTextBlocks so user content keeps both text blocks.
		require.Len(t, gjson.GetBytes(upstream.lastBody, "messages.0.content").Array(), 2)
	})

	t.Run("Non-DeepSeek keeps StripEmptyTextBlocks and does not inject DeepSeek placeholder", func(t *testing.T) {
		upstream := &httpUpstreamRecorder{err: io.EOF}
		svc := &OpenAIGatewayService{
			cfg:            rawChatCompletionsTestConfig(),
			settingService: &SettingService{},
			httpUpstream:   upstream,
		}
		account := &Account{
			ID:       711,
			Name:     "kimi-native-anth",
			Platform: PlatformKimi,
			Type:     AccountTypeAPIKey,
			Credentials: map[string]any{
				"api_key":      "model-test-key",
				"base_url":     "https://kimi-anth.example.invalid/anthropic",
				"api_protocol": APIProtocolAnthropic,
			},
		}
		body := makeReqBody("kimi-k3.1-pro")
		c := adaptiveProtocolTestContext("/v1/responses", body)
		_, _ = svc.forwardViaNativeAnthropicCommon(context.Background(), c, account, openAINativeAnthropicForwardSpec{
			startTime:     time.Now(),
			originalModel: "kimi-k3.1-pro",
			billingModel:  "kimi-k3.1-pro",
			upstreamModel: "kimi-k3.1-pro",
			clientStream:  false,
			anthropicBody: body,
			writeError:    writeResponsesError,
		})
		require.NotEmpty(t, upstream.lastBody)
		// Non-DeepSeek must NOT inject DeepSeek thinking placeholder.
		require.Equal(t, "tool_use", gjson.GetBytes(upstream.lastBody, "messages.1.content.0.type").String())
		// Non-DeepSeek still strips empty text blocks.
		require.Len(t, gjson.GetBytes(upstream.lastBody, "messages.0.content").Array(), 1)
	})
}

// GW-05 (Part 1): WS HTTP bridge records DeepSeek native reasoning_text frames
// into Redis so follow-up turns restore the real chain of thought.
func TestGW05_OpenAIWSHTTPBridgeRecordsDeepSeekNativeReasoning(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cache := &reasoningRecordingCache{}
	sseBody := strings.Join([]string{
		`event: response.created`,
		`data: {"type":"response.created","response":{"id":"resp_ws_ds_1","status":"in_progress","output":[]}}`,
		``,
		`event: response.output_item.added`,
		`data: {"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs_ws_http_1","summary":[]}}`,
		``,
		`event: response.reasoning_text.delta`,
		`data: {"type":"response.reasoning_text.delta","output_index":0,"content_index":0,"item_id":"rs_ws_http_1","delta":"ws http bridge "}`,
		``,
		`event: response.reasoning_text.delta`,
		`data: {"type":"response.reasoning_text.delta","output_index":0,"content_index":0,"item_id":"rs_ws_http_1","delta":"reasoning"}`,
		``,
		`event: response.completed`,
		`data: {"type":"response.completed","response":{"id":"resp_ws_ds_1","status":"completed","output":[],"usage":{"input_tokens":10,"output_tokens":5}}}`,
		``,
	}, "\n")

	upstream := &httpUpstreamRecorder{
		resp: &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sseBody)),
		},
	}
	svc := &OpenAIGatewayService{
		cfg:          rawChatCompletionsTestConfig(),
		cache:        cache,
		httpUpstream: upstream,
	}
	account := deepSeekNativeReplayAccount()
	c, _ := deepSeekNativeReplayContext(21, "ws-http-bridge-ds")
	turn1Req := []byte(`{"type":"response.create","model":"deepseek-v4.1-flash","input":"solve it"}`)
	turn1Req = svc.prepareDeepSeekNativeReasoningReplay(c, account, turn1Req)

	res, err := svc.proxyOpenAIWSHTTPBridgeTurn(
		context.Background(), c, account, "model-test-key",
		turn1Req, len(turn1Req), "deepseek-v4.1-flash", "", "", "", "cache-ws-1", 1,
		func([]byte) error { return nil },
	)
	require.NoError(t, err)
	require.NotNil(t, res)

	written := cache.snapshotSets()
	require.NotEmpty(t, written, "WS HTTP bridge must record DeepSeek native reasoning to Redis")

	// Turn 2 replays stripped reasoning item and restores exact text from Redis.
	svc.cache = &reasoningRecordingCache{getResp: written}
	turn2Req := []byte(`{"type":"response.create","model":"deepseek-v4.1-flash","input":[{"role":"user","content":"solve it"},{"type":"reasoning","id":"rs_ws_http_1","summary":[]},{"role":"user","content":"继续"}]}`)
	out := svc.prepareDeepSeekNativeReasoningReplay(c, account, turn2Req)
	require.Equal(t, "ws http bridge reasoning", gjson.GetBytes(out, "input.1.content.0.text").String())
}

// GW-05 (Part 2): WS v2 passthrough records DeepSeek native reasoning_text
// frames on Turn 1 and restores exact cached reasoning on Turn 2.
func TestGW05_OpenAIWSV2PassthroughRecordsAndReplaysDeepSeekNativeReasoning(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cache := &reasoningRecordingCache{}
	upstream := newStagedPassthroughConn()
	cfg := passthroughLifecycleConfig()
	svc := newPassthroughLifecycleService(cfg, upstream)
	svc.cache = cache

	account := deepSeekNativeReplayAccount()
	account.Extra = map[string]any{
		"openai_apikey_responses_websockets_v2_mode": OpenAIWSIngressModePassthrough,
	}

	controlCtx, cancelControl := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancelControl()

	serverErr := make(chan error, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := coderws.Accept(w, r, &coderws.AcceptOptions{CompressionMode: coderws.CompressionContextTakeover})
		if err != nil {
			serverErr <- err
			return
		}
		defer func() { _ = conn.CloseNow() }()

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = r.Clone(controlCtx)
		c.Request.Header.Set("session-id", "ws-v2-ds-session")
		c.Set("api_key", &APIKey{ID: 21})

		_, firstMsg, err := conn.Read(controlCtx)
		if err != nil {
			serverErr <- err
			return
		}
		serverErr <- svc.proxyResponsesWebSocketV2Passthrough(
			controlCtx, c, conn, account, "model-test-key", firstMsg, nil,
			OpenAIWSProtocolDecision{Transport: OpenAIUpstreamTransportResponsesWebsocketV2},
		)
	}))
	defer server.Close()

	wsURL := "ws" + strings.TrimPrefix(server.URL, "http")
	clientConn, _, err := coderws.Dial(controlCtx, wsURL, nil)
	require.NoError(t, err)
	defer func() { _ = clientConn.CloseNow() }()

	// Turn 1: client sends response.create, upstream streams reasoning_text deltas + completed.
	require.NoError(t, clientConn.Write(controlCtx, coderws.MessageText, []byte(`{"type":"response.create","model":"deepseek-v4.1-flash","input":"first turn"}`)))
	select {
	case <-upstream.writes:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for turn 1 upstream write")
	}

	upstream.Send(`{"type":"response.created","response":{"id":"resp_v2_1","status":"in_progress","output":[]}}`)
	upstream.Send(`{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs_v2_1","summary":[]}}`)
	upstream.Send(`{"type":"response.reasoning_text.delta","output_index":0,"content_index":0,"item_id":"rs_v2_1","delta":"ws v2 native reasoning"}`)
	upstream.Send(`{"type":"response.completed","response":{"id":"resp_v2_1","status":"completed","output":[],"usage":{"input_tokens":8,"output_tokens":4}}}`)

	for i := 0; i < 4; i++ {
		_, msg, readErr := clientConn.Read(controlCtx)
		require.NoError(t, readErr)
		if i == 3 {
			require.Equal(t, "response.completed", gjson.GetBytes(msg, "type").String())
		}
	}

	// Verify Redis cache recorded Turn 1's reasoning_text before Turn 2 even begins.
	written := cache.snapshotSets()
	require.NotEmpty(t, written, "WS v2 passthrough must record DeepSeek native reasoning to Redis")
	cache.mu.Lock()
	cache.getResp = written
	cache.mu.Unlock()

	// Turn 2: client replays stripped reasoning item; outbound WS frame must carry restored reasoning_text.
	require.NoError(t, clientConn.Write(controlCtx, coderws.MessageText, []byte(`{"type":"response.create","model":"deepseek-v4.1-flash","input":[{"role":"user","content":"first turn"},{"type":"reasoning","id":"rs_v2_1","summary":[]},{"role":"user","content":"继续"}]}`)))

	var turn2Outbound []byte
	select {
	case turn2Outbound = <-upstream.writes:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for turn 2 upstream write")
	}
	require.Equal(t, "ws v2 native reasoning", gjson.GetBytes(turn2Outbound, "input.1.content.0.text").String())

	upstream.Send(`{"type":"response.created","response":{"id":"resp_v2_2","status":"in_progress","output":[]}}`)
	upstream.Send(`{"type":"response.completed","response":{"id":"resp_v2_2","status":"completed","output":[],"usage":{"input_tokens":12,"output_tokens":3}}}`)
	for i := 0; i < 2; i++ {
		_, _, readErr := clientConn.Read(controlCtx)
		require.NoError(t, readErr)
	}
	_ = clientConn.Close(coderws.StatusNormalClosure, "done")
	select {
	case <-serverErr:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for WS v2 passthrough server exit")
	}
}
