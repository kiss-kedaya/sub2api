package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/dgraph-io/ristretto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type auditHardeningFlushWriter struct {
	gin.ResponseWriter
	mu      sync.Mutex
	buf     strings.Builder
	flushed strings.Builder
}

func newAuditHardeningFlushWriter(w gin.ResponseWriter) *auditHardeningFlushWriter {
	return &auditHardeningFlushWriter{
		ResponseWriter: w,
	}
}

func (w *auditHardeningFlushWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	_, _ = w.buf.Write(p)
	w.mu.Unlock()
	return w.ResponseWriter.Write(p)
}

func (w *auditHardeningFlushWriter) WriteString(s string) (int, error) {
	w.mu.Lock()
	_, _ = w.buf.WriteString(s)
	w.mu.Unlock()
	return w.ResponseWriter.WriteString(s)
}

func (w *auditHardeningFlushWriter) Flush() {
	w.mu.Lock()
	if w.buf.Len() > 0 {
		_, _ = w.flushed.WriteString(w.buf.String())
		w.buf.Reset()
	}
	w.mu.Unlock()
	w.ResponseWriter.Flush()
}

func (w *auditHardeningFlushWriter) FlushedString() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.flushed.String()
}

// #906 [Low]: drop upstream trailing "data: {}" keepalive after terminal finishReason.
func TestGeminiNativeStreamDropsPostTerminalEmptyKeepalive(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-flash:streamGenerateContent?alt=sse", nil)

	sse := strings.Join([]string{
		"data: {}",
		"",
		`data: {"candidates":[{"content":{"parts":[{"text":"hello"}]}}]}`,
		"",
		`data: {"candidates":[{"content":{"parts":[{"text":" done"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":10,"candidatesTokenCount":5,"totalTokenCount":15}}`,
		"",
		"data: {}",
		"",
	}, "\n")

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(sse)),
	}
	svc := &GeminiMessagesCompatService{}
	res, err := svc.handleNativeStreamingResponse(c, resp, time.Now(), false, &Account{ID: 1, Platform: PlatformGemini}, "req_1", nil)
	require.NoError(t, err)
	require.NotNil(t, res)

	body := rec.Body.String()
	// Pre-terminal keepalive is kept; post-terminal "data: {}" must be dropped so finishReason remains final.
	require.Equal(t, 1, strings.Count(body, "data: {}"))
	require.True(t, strings.HasSuffix(strings.TrimSpace(body), `"totalTokenCount":15}}`), "unexpected trailing frame: %q", body)
}

// #908 [Medium #7]: non-terminal provisional output_tokens must not mask SWAR estimate on 499.
func TestOpenAIGatewayClientGoneProvisionalUsageDoesNotMaskSWAR(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	sse := strings.Join([]string{
		"event: response.in_progress",
		`data: {"type":"response.in_progress","response":{"usage":{"input_tokens":200,"output_tokens":1}}}`,
		"",
		"event: response.output_text.delta",
		`data: {"type":"response.output_text.delta","delta":"` + strings.Repeat("billing token check ", 60) + `"}`,
		"",
	}, "\n")
	partialUsage, est, hasTerminal := scanPartialOpenAISSEBytes([]byte(sse))
	require.NotNil(t, partialUsage)
	require.Equal(t, 1, partialUsage.OutputTokens)
	require.False(t, hasTerminal)
	require.Greater(t, est, 100)

	fwd := newClientGoneOpenAIForwardResultWithPartial(
		c,
		&Account{ID: 99, Platform: PlatformOpenAI},
		[]byte(`{"model":"gpt-5","input":"hi"}`),
		"gpt-5", "gpt-5", "gpt-5", nil, false, time.Now(),
		partialUsage, est, hasTerminal,
	)
	require.NotNil(t, fwd)
	require.Equal(t, est, fwd.Usage.OutputTokens, "provisional non-terminal output_tokens=1 must not suppress SWAR estimate")

	// Chat Completions SSE with finish_reason + final usage marks hasTerminal=true and preserves authoritative count.
	ccSSE := strings.Join([]string{
		`data: {"choices":[{"index":0,"delta":{"content":"` + strings.Repeat("chat output ", 80) + `"},"finish_reason":null}]}`,
		"",
		`data: {"choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
		"",
		`data: {"choices":[],"usage":{"prompt_tokens":150,"completion_tokens":14,"total_tokens":164}}`,
		"",
		"data: [DONE]",
		"",
	}, "\n")
	ccUsage, ccEst, ccTerminal := scanPartialOpenAISSEBytes([]byte(ccSSE))
	require.NotNil(t, ccUsage)
	require.True(t, ccTerminal)
	require.Greater(t, ccEst, 100)
	fwdCC := newClientGoneOpenAIForwardResultWithPartial(
		c,
		&Account{ID: 99, Platform: PlatformOpenAI},
		[]byte(`{"model":"gpt-5","messages":[{"role":"user","content":"hi"}]}`),
		"gpt-5", "gpt-5", "gpt-5", nil, false, time.Now(),
		ccUsage, ccEst, ccTerminal,
	)
	require.NotNil(t, fwdCC)
	require.Equal(t, 14, fwdCC.Usage.OutputTokens)

	// Terminal cancellation and failure events (both spellings and payload-only type) with positive
	// output_tokens must preserve upstream authoritative counts over larger SWAR estimates;
	// zero output_tokens still falls back to SWAR estimation.
	for _, tc := range []struct {
		name      string
		eventLine string
		termType  string
		outTokens int
		wantTerm  bool
	}{
		{name: "response.cancelled with event header", eventLine: "event: response.cancelled", termType: "response.cancelled", outTokens: 12, wantTerm: true},
		{name: "response.cancelled payload only", eventLine: "", termType: "response.cancelled", outTokens: 12, wantTerm: true},
		{name: "response.canceled payload only", eventLine: "", termType: "response.canceled", outTokens: 12, wantTerm: true},
		{name: "response.failed payload only", eventLine: "", termType: "response.failed", outTokens: 12, wantTerm: true},
		{name: "response.cancelled zero output stays provisional", eventLine: "event: response.cancelled", termType: "response.cancelled", outTokens: 0, wantTerm: false},
		{name: "response.failed zero output stays provisional", eventLine: "", termType: "response.failed", outTokens: 0, wantTerm: false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lines := []string{
				"event: response.output_text.delta",
				`data: {"type":"response.output_text.delta","delta":"` + strings.Repeat("billing token check ", 60) + `"}`,
				"",
			}
			if tc.eventLine != "" {
				lines = append(lines, tc.eventLine)
			}
			lines = append(lines,
				fmt.Sprintf(`data: {"type":%q,"response":{"usage":{"input_tokens":200,"output_tokens":%d}}}`, tc.termType, tc.outTokens),
				"",
			)
			termUsage, termEst, isTerm := scanPartialOpenAISSEBytes([]byte(strings.Join(lines, "\n")))
			require.NotNil(t, termUsage)
			require.Greater(t, termEst, 100)
			require.Equal(t, tc.wantTerm, isTerm)

			fwdTerm := newClientGoneOpenAIForwardResultWithPartial(
				c,
				&Account{ID: 99, Platform: PlatformOpenAI},
				[]byte(`{"model":"gpt-5","input":"hi"}`),
				"gpt-5", "gpt-5", "gpt-5", nil, false, time.Now(),
				termUsage, termEst, isTerm,
			)
			require.NotNil(t, fwdTerm)
			if tc.wantTerm {
				require.Equal(t, tc.outTokens, fwdTerm.Usage.OutputTokens, "authoritative terminal event usage must be preserved over larger SWAR estimate")
			} else {
				require.Equal(t, termEst, fwdTerm.Usage.OutputTokens, "zero terminal output_tokens must remain eligible for SWAR estimation")
			}
		})
	}
}

// #910 [Low #4]: parseRawJSONView skips leading UTF-8 BOM without copying.
func TestParseRawJSONView_SkipsUTF8BOMZeroCopy(t *testing.T) {
	bomPayload := append([]byte{0xef, 0xbb, 0xbf}, []byte(`{"model":"claude-sonnet-4-5","stream":true}`)...)
	root := parseRawJSONView(bomPayload)
	require.True(t, root.IsObject())
	require.Equal(t, "claude-sonnet-4-5", root.Get("model").String())
	require.True(t, root.Get("stream").Bool())

	bomOnly := parseRawJSONView([]byte{0xef, 0xbb, 0xbf})
	require.False(t, bomOnly.Exists())
}

// #910 [Medium #10]: raw chat completions flushes unflushed completed event when a non-empty line drains the queue.
func TestStreamRawChatCompletions_FlushesUnflushedOutputOnDrainedNonEmptyLine(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	fw := newAuditHardeningFlushWriter(c.Writer)
	c.Writer = fw

	pr, pw := io.Pipe()
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       pr,
	}
	svc := &OpenAIGatewayService{
		cfg: &config.Config{
			Gateway: config.GatewayConfig{
				MaxLineSize:               defaultMaxLineSize,
				StreamDataIntervalTimeout: 30,
			},
		},
	}

	done := make(chan error, 1)
	go func() {
		_, err := svc.streamRawChatCompletions(c, resp, &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}, "gpt-4o", "gpt-4o", "gpt-4o", nil, nil, time.Now(), 0)
		done <- err
	}()

	// Event 1 flushes immediately (firstEventFlushed=false).
	_, err := io.WriteString(pw, "data: {\"id\":\"1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"one\"}}]}\n\n")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		return strings.Contains(fw.FlushedString(), `"one"`)
	}, 2*time.Second, 5*time.Millisecond)

	// Send Event 2 (complete with blank line) + Event 3's data line WITHOUT trailing blank line in one burst,
	// then pause upstream: Event 2 and Event 3's data line MUST flush once the queue drains.
	_, err = io.WriteString(pw,
		"data: {\"id\":\"1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"two\"}}]}\n\n"+
			"data: {\"id\":\"1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"three\"}}]}\n")
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		flushed := fw.FlushedString()
		return strings.Contains(flushed, `"two"`) && strings.Contains(flushed, `"three"`)
	}, 2*time.Second, 5*time.Millisecond, "completed event + drained completeDataLine must flush immediately without waiting for next blank line")

	_, err = io.WriteString(pw, "\ndata: [DONE]\n\n")
	require.NoError(t, err)
	require.NoError(t, pw.Close())

	select {
	case streamErr := <-done:
		require.NoError(t, streamErr)
	case <-time.After(2 * time.Second):
		t.Fatal("streamRawChatCompletions did not finish")
	}
}

// #910 [Medium #10] + #916 [High #3]: Anthropic passthrough flushes drained completeDataLine and disables upstream request gzip.
func TestAnthropicPassthrough_FlushesUnflushedOutputOnDrainedCompleteDataLineAndDisablesGzip(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("buildUpstreamRequestAnthropicAPIKeyPassthrough disables request gzip", func(t *testing.T) {
		svc := &GatewayService{
			cfg:            &config.Config{},
			settingService: &SettingService{},
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		account := &Account{
			ID:          11,
			Platform:    PlatformAnthropic,
			Type:        AccountTypeAPIKey,
			Credentials: map[string]any{"api_key": "test-key-must-not-leak"},
		}
		req, _, err := svc.buildUpstreamRequestAnthropicAPIKeyPassthrough(
			context.Background(), c, account, []byte(`{"model":"claude-sonnet-4-5","messages":[]}`), "test-key-must-not-leak",
		)
		require.NoError(t, err)
		require.True(t, HTTPUpstreamRequestGzipDisabled(req.Context()))
	})

	t.Run("streaming passthrough flushes completeDataLine when queue drains", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		fw := newAuditHardeningFlushWriter(c.Writer)
		c.Writer = fw

		pr, pw := io.Pipe()
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       pr,
		}
		svc := &GatewayService{
			cfg: &config.Config{
				Gateway: config.GatewayConfig{
					MaxLineSize:               defaultMaxLineSize,
					StreamDataIntervalTimeout: 30,
				},
			},
		}

		done := make(chan error, 1)
		go func() {
			_, err := svc.handleStreamingResponseAnthropicAPIKeyPassthrough(
				c.Request.Context(), resp, c, &Account{ID: 42}, time.Now(), "claude-sonnet-4-5",
			)
			done <- err
		}()

		// First event flushes immediately.
		_, err := io.WriteString(pw, "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_1\",\"usage\":{\"input_tokens\":5,\"output_tokens\":0}}}\n\n")
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			return strings.Contains(fw.FlushedString(), `"message_start"`)
		}, 2*time.Second, 5*time.Millisecond)

		// Burst event 2 (with blank line) + event 3's complete data line without blank line, then pause.
		_, err = io.WriteString(pw,
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"alpha\"}}\n\n"+
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"beta\"}}\n")
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			flushed := fw.FlushedString()
			return strings.Contains(flushed, `"alpha"`) && strings.Contains(flushed, `"beta"`)
		}, 2*time.Second, 5*time.Millisecond, "Anthropic passthrough must flush unflushed output on drained completeDataLine")

		_, err = io.WriteString(pw, "\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
		require.NoError(t, err)
		require.NoError(t, pw.Close())

		select {
		case streamErr := <-done:
			require.NoError(t, streamErr)
		case <-time.After(2 * time.Second):
			t.Fatal("handleStreamingResponseAnthropicAPIKeyPassthrough did not finish")
		}
	})
}

// #911 [Medium #2]: reconnect after disconnect clears L1 + negative L1 caches; healthy first connect preserves L1.
func TestAuthCacheInvalidationSubscriber_ClearsL1OnReconnectNotInitialConnect(t *testing.T) {
	ready := make(chan int, 2)
	disconnect := make(chan struct{})
	var calls int
	cache := &authInvalidationCacheStub{subscribeFn: func(ctx context.Context, _ func(string)) error {
		calls++
		NotifyAuthCacheSubscriptionReady(ctx)
		ready <- calls
		if calls == 1 {
			select {
			case <-disconnect:
				return errors.New("pubsub disconnected")
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		<-ctx.Done()
		return ctx.Err()
	}}

	svc := NewAPIKeyService(nil, nil, nil, nil, nil, cache, nil)
	posCache, err := ristretto.NewCache(&ristretto.Config{NumCounters: 1000, MaxCost: 1000, BufferItems: 64, IgnoreInternalCost: true})
	require.NoError(t, err)
	defer posCache.Close()
	negCache, err := ristretto.NewCache(&ristretto.Config{NumCounters: 1000, MaxCost: 1000, BufferItems: 64, IgnoreInternalCost: true})
	require.NoError(t, err)
	defer negCache.Close()
	svc.authCacheL1 = posCache
	svc.authNegativeCacheL1 = negCache

	// Seed entries before initial healthy connect: initial connect (failures==0) must NOT clear them.
	require.True(t, posCache.Set("k-pos", &APIKeyAuthCacheEntry{}, 1))
	require.True(t, negCache.Set("k-neg", &APIKeyAuthCacheEntry{NotFound: true}, 1))
	posCache.Wait()
	negCache.Wait()

	svc.StartAuthCacheInvalidationSubscriber(context.Background())
	defer svc.StopAuthCacheInvalidationSubscriber()

	select {
	case call := <-ready:
		require.Equal(t, 1, call)
	case <-time.After(time.Second):
		t.Fatal("initial subscription did not become ready")
	}
	_, okPos := posCache.Get("k-pos")
	_, okNeg := negCache.Get("k-neg")
	require.True(t, okPos, "initial healthy connect must not clear L1 cache")
	require.True(t, okNeg, "initial healthy connect must not clear negative L1 cache")

	// Trigger disconnect -> reconnect (failures > 0): both L1 caches must be cleared.
	close(disconnect)
	select {
	case call := <-ready:
		require.Equal(t, 2, call)
	case <-time.After(3 * time.Second):
		t.Fatal("subscriber did not reconnect")
	}
	_, okPos = posCache.Get("k-pos")
	_, okNeg = negCache.Get("k-neg")
	require.False(t, okPos, "reconnect after disconnect must clear L1 auth cache")
	require.False(t, okNeg, "reconnect after disconnect must clear negative L1 auth cache")
}

// #914 [Medium #1]: Gemini ChatCompletions compat resolves mappedModel first and passes TargetModel.
func TestGeminiChatCompletionsCompatPassesMappedModelTarget(t *testing.T) {
	gin.SetMode(gin.TestMode)
	var capturedBody []byte
	upstream := &queuedHTTPUpstreamStub{
		responses: []*http.Response{{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body: io.NopCloser(strings.NewReader(
				`{"candidates":[{"content":{"parts":[{"text":"ok"}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":2,"totalTokenCount":7}}`,
			)),
		}},
	}
	svc := &GeminiMessagesCompatService{
		httpUpstream: upstream,
		cfg:          &config.Config{},
	}
	account := &Account{
		ID:       77,
		Name:     "gemini-apikey",
		Platform: PlatformGemini,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":  "test-key-must-not-leak",
			"base_url": "https://generativelanguage.googleapis.com",
			"model_mapping": map[string]any{
				"kimi-k3.1-pro": "gemini-2.5-pro",
			},
		},
	}

	reqBody := []byte(`{"model":"kimi-k3.1-pro","messages":[{"role":"user","content":"hello"}]}`)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(reqBody))

	res, err := svc.ForwardAsChatCompletions(context.Background(), c, account, reqBody)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Len(t, upstream.requestBodies, 1)
	capturedBody = upstream.requestBodies[0]
	// Mapped target is gemini-2.5-pro (not Kimi), so default maxOutputTokens must be 8192 instead of 131072.
	require.Equal(t, int64(8192), gjson.GetBytes(capturedBody, "generationConfig.maxOutputTokens").Int())
}

// #914 [Medium #1]: Antigravity compat resolves mappedModel as TargetModel and clamps synthesized MaxTokens.
func TestAntigravityCompatClampsSynthesizedMaxTokensAndPassesTargetModel(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("preserveChatCompletionTokenLimit clamps synthesized MaxTokens when client omits limit", func(t *testing.T) {
		claudeReq := &apicompat.AnthropicRequest{MaxTokens: 131072}
		preserveChatCompletionTokenLimit(&apicompat.ChatCompletionsRequest{Model: "kimi-k3.1-pro"}, claudeReq)
		require.Equal(t, antigravityCompatMaxTokens, claudeReq.MaxTokens)
	})

	t.Run("ForwardAsChatCompletions and ForwardAsResponses pass mappedModel TargetModel and clamp ceiling", func(t *testing.T) {
		acc := newAntigravityCompatAccount(AccountTypeOAuth)
		acc.Credentials["model_mapping"] = map[string]any{
			"kimi-k3.1-pro": "gemini-3.1-pro-high",
		}

		// Chat Completions: mapped to gemini-3.1-pro-high -> TargetModel resolves 8192 (never 131072).
		ccUpstream := &queuedHTTPUpstreamStub{responses: []*http.Response{antigravityCompatSuccessResponse()}}
		ccSvc := newAntigravityCompatService(config.GatewayConfig{MaxLineSize: defaultMaxLineSize}, ccUpstream)
		ccBody := []byte(`{"model":"kimi-k3.1-pro","messages":[{"role":"user","content":"ok"}]}`)
		ccCtx, _ := newAntigravityCompatContext(http.MethodPost, "/v1/chat/completions", ccBody)
		res, err := ccSvc.ForwardAsChatCompletions(context.Background(), ccCtx, acc, ccBody, nil)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Len(t, ccUpstream.requestBodies, 1)
		require.Equal(t, int64(8192), gjson.GetBytes(ccUpstream.requestBodies[0], "request.generationConfig.maxOutputTokens").Int())

		// Responses: mapped to gemini-3.1-pro-high -> 8192; explicit 131072 -> clamped to 64000.
		respUpstream := &queuedHTTPUpstreamStub{responses: []*http.Response{
			antigravityCompatSuccessResponse(),
			antigravityCompatSuccessResponse(),
		}}
		respSvc := newAntigravityCompatService(config.GatewayConfig{MaxLineSize: defaultMaxLineSize}, respUpstream)

		respBodyDefault := []byte(`{"model":"kimi-k3.1-pro","input":"ok"}`)
		rCtx1, _ := newAntigravityCompatContext(http.MethodPost, "/v1/responses", respBodyDefault)
		res1, err := respSvc.ForwardAsResponses(context.Background(), rCtx1, acc, respBodyDefault, nil)
		require.NoError(t, err)
		require.NotNil(t, res1)

		respBodyLarge := []byte(`{"model":"kimi-k3.1-pro","input":"ok","max_output_tokens":131072}`)
		rCtx2, _ := newAntigravityCompatContext(http.MethodPost, "/v1/responses", respBodyLarge)
		res2, err := respSvc.ForwardAsResponses(context.Background(), rCtx2, acc, respBodyLarge, nil)
		require.NoError(t, err)
		require.NotNil(t, res2)

		require.Len(t, respUpstream.requestBodies, 2)
		require.Equal(t, int64(8192), gjson.GetBytes(respUpstream.requestBodies[0], "request.generationConfig.maxOutputTokens").Int())
		require.Equal(t, int64(antigravityCompatMaxTokens), gjson.GetBytes(respUpstream.requestBodies[1], "request.generationConfig.maxOutputTokens").Int())
	})
}
