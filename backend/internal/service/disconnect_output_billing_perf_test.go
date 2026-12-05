//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/antigravity"
	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	openaiwsv2 "github.com/Wei-Shaw/sub2api/internal/service/openai_ws_v2"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func init() {
	gin.SetMode(gin.TestMode)
}

// ---------------------------------------------------------------------------
// Category A regression tests (499 / client-disconnect output_tokens=0 fixes)
// ---------------------------------------------------------------------------

func TestDisconnectBilling_PassthroughChatCompletionsAndReasoningEncrypted(t *testing.T) {
	t.Parallel()

	t.Run("passthrough estimator meters Chat Completions choices delta chunks", func(t *testing.T) {
		var est openAIPassthroughOutputEstimator
		chunks := []string{
			`{"id":"chatcmpl-1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"Analyzing the user request step by step."}}]}`,
			`{"id":"chatcmpl-1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"Here is the complete answer for you."}}]}`,
			`{"id":"chatcmpl-1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"name":"run_query","arguments":"{\"sql\":\"SELECT 1\"}"}}]}}]}`,
		}
		for _, c := range chunks {
			frame := parseOpenAISSEDataFrame([]byte(c), "")
			est.observeFrame(frame, "")
		}
		want := apicompat.EstimateTokensForTextFast("Analyzing the user request step by step.") +
			apicompat.EstimateTokensForTextFast("Here is the complete answer for you.") +
			apicompat.EstimateTokensForTextFast(`run_query{"sql":"SELECT 1"}`)
		require.Equal(t, want, est.tokens())
	})

	t.Run("passthrough estimator meters reasoning encrypted_content without double counting", func(t *testing.T) {
		enc := strings.Repeat("E", 3200) // 200 conservative tokens
		var est openAIPassthroughOutputEstimator
		frames := []struct {
			ev   string
			data string
		}{
			{"response.output_item.added", `{"type":"response.output_item.added","output_index":0,"item":{"type":"reasoning","id":"rs_1","summary":[]}}`},
			{"response.output_item.done", `{"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","id":"rs_1","summary":[],"encrypted_content":"` + enc + `"}}`},
		}
		for _, f := range frames {
			frame := parseOpenAISSEDataFrame([]byte(f.data), f.ev)
			est.observeFrame(frame, f.ev)
		}
		require.Equal(t, 200, est.tokens())
	})
}

type partialDisconnectReader struct {
	chunks [][]byte
	idx    int
	err    error
}

func (r *partialDisconnectReader) Read(p []byte) (int, error) {
	if r.idx < len(r.chunks) {
		n := copy(p, r.chunks[r.idx])
		r.chunks[r.idx] = r.chunks[r.idx][n:]
		if len(r.chunks[r.idx]) == 0 {
			r.idx++
		}
		return n, nil
	}
	return 0, r.err
}

func (r *partialDisconnectReader) Close() error { return nil }

func TestDisconnectBilling_NonStreamingOAuthSSEDisconnectMetersPartialOutput(t *testing.T) {
	t.Parallel()

	enc := strings.Repeat("R", 1600) // 100 tokens
	ssePayload := strings.Join([]string{
		"event: response.created",
		`data: {"type":"response.created","response":{"id":"resp_nonstream_499"}}`,
		"",
		"event: response.output_item.done",
		`data: {"type":"response.output_item.done","output_index":0,"item":{"type":"reasoning","encrypted_content":"` + enc + `"}}`,
		"",
		"event: response.output_text.delta",
		`data: {"type":"response.output_text.delta","output_index":1,"delta":"Partial non-streaming OAuth text before 499 disconnect."}`,
		"",
	}, "\n")

	reqBody := []byte(`{"model":"gpt-6.1-sol","stream":false,"input":"Explain TCP congestion control in detail."}`)
	ctx, cancel := context.WithCancel(context.Background())
	cancel() // simulate client 499 cancel mid-read

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(reqBody)).WithContext(ctx)

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body: &partialDisconnectReader{
			chunks: [][]byte{[]byte(ssePayload)},
			err:    context.Canceled,
		},
	}

	// Production default: PREAUTH=false (guard == nil), inspectSSE == true
	body, partialUsage, estOutput, hasTerminal, err := readUpstreamResponseBodyWithBalanceGuard(ctx, resp, nil, c, nil, true)
	require.ErrorIs(t, err, context.Canceled)
	require.NotEmpty(t, body)
	require.Nil(t, partialUsage)
	require.False(t, hasTerminal)
	wantOutput := 100 + apicompat.EstimateTokensForTextFast("Partial non-streaming OAuth text before 499 disconnect.")
	require.Equal(t, wantOutput, estOutput)

	fwd := newClientGoneOpenAIForwardResultWithPartial(
		c, &Account{ID: 42}, reqBody, "gpt-6.1-sol", "gpt-6.1-sol", "gpt-6.1-sol", nil, false, time.Now(), partialUsage, estOutput, hasTerminal,
	)
	require.NotNil(t, fwd)
	require.True(t, fwd.ClientDisconnect)
	require.Equal(t, wantOutput, fwd.Usage.OutputTokens)
	require.Greater(t, fwd.Usage.InputTokens, 0)
}

func TestDisconnectBilling_AnthropicZeroMessageDeltaAndNewBlocks(t *testing.T) {
	t.Parallel()

	t.Run("message_delta output_tokens=0 does not suppress output estimation", func(t *testing.T) {
		var progress anthropicStreamProgress
		progress.observeData(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Delivered answer before disconnect."}}`)
		progress.observeData(`{"type":"message_delta","delta":{"stop_reason":null},"usage":{"output_tokens":0}}`)
		require.False(t, progress.outputReported)
		require.Equal(t, apicompat.EstimateTokensForTextFast("Delivered answer before disconnect."), progress.producedTokens())

		var tally compatAnthropicTally
		tally.AddData(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Delivered answer before disconnect."}}`)
		tally.AddData(`{"type":"message_delta","delta":{},"usage":{"output_tokens":0}}`)
		require.False(t, tally.sawFinalOutput)
		require.Equal(t, apicompat.EstimateTokensForTextFast("Delivered answer before disconnect."), tally.EstimateTokens())

		require.False(t, anthropicSSELineHasFinalOutput(`data: {"type":"message_delta","usage":{"output_tokens":0}}`))
		require.True(t, anthropicSSELineHasFinalOutput(`data: {"type":"message_delta","usage":{"output_tokens":15}}`))

		// Quoted positive integer output_tokens must preserve sawFinalOutput on incomplete streams.
		var quotedTally compatAnthropicTally
		quotedTally.AddData(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"` + strings.Repeat("word ", 60) + `"}}`)
		quotedTally.AddData(`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":"10"}}`)
		require.True(t, quotedTally.sawFinalOutput)
		recQ := httptest.NewRecorder()
		cQ, _ := gin.CreateTestContext(recQ)
		cQ.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		qUsage := OpenAIUsage{InputTokens: 100, OutputTokens: 10}
		replaceUpTo := 0
		if !quotedTally.sawFinalOutput {
			replaceUpTo = qUsage.OutputTokens
		}
		applyCompatIncompleteUsage(cQ, &qUsage, compatIncompleteUsage{
			Path: "anthropic_native_stream", Model: "claude-opus-5-5", ClientGone: true,
			OutputEstimate: quotedTally.EstimateTokens(), ReplaceOutputUpTo: replaceUpTo,
		})
		require.Equal(t, 10, qUsage.OutputTokens)
	})

	t.Run("redacted_thinking, compaction, compaction_delta, mcp_tool_use metered while signature_delta stays 0", func(t *testing.T) {
		redacted := strings.Repeat("Q", 800) // 50 tokens
		frames := []string{
			`{"type":"content_block_start","index":0,"content_block":{"type":"redacted_thinking","data":"` + redacted + `"}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"signature_delta","signature":"should-be-ignored-completely"}}`,
			`{"type":"content_block_start","index":1,"content_block":{"type":"compaction","content":"Compacted summary block."}}`,
			`{"type":"content_block_delta","index":1,"delta":{"type":"compaction_delta","content":" Additional compacted context."}}`,
			`{"type":"content_block_start","index":2,"content_block":{"type":"mcp_tool_use","id":"mcpt_1","name":"search_knowledge_base"}}`,
		}

		var rawProgress anthropicStreamProgress
		var fastProgress anthropicStreamProgress
		var tally compatAnthropicTally
		var gMeter geminiOutputMeter
		var scratch []byte

		for _, line := range frames {
			rawProgress.observeData(line)
			tally.AddData(line)
			gMeter.observeAnthropicSSELine("data: " + line)

			fast, handled := scanAnthropicFastSSEFrame(line, []byte(line))
			require.True(t, handled, "fast scanner should handle %s", line)
			switch fast.eventType {
			case "content_block_start":
				_, scratch = observeAnthropicFastStartProgress(&fastProgress, fast.blockType, fast.blockPayloadRaw, scratch)
			case "content_block_delta":
				_, scratch = observeAnthropicFastDeltaProgress(&fastProgress, fast.deltaType, fast.deltaPayloadRaw, scratch)
			}

			var ev apicompat.AnthropicStreamEvent
			require.NoError(t, json.Unmarshal([]byte(line), &ev))
			var evProgress anthropicStreamProgress
			evProgress.observeEvent(&ev)
			if strings.Contains(line, "signature_delta") {
				require.Zero(t, evProgress.producedTokens())
			} else {
				require.Greater(t, evProgress.producedTokens(), 0)
			}
		}

		require.Equal(t, rawProgress.producedTokens(), fastProgress.producedTokens())
		require.Greater(t, rawProgress.producedTokens(), 55)
		require.Greater(t, tally.EstimateTokens(), 55)
		require.Greater(t, gMeter.tokens(), 55)

		// Whitespace-padded compaction content json.RawMessage must also be metered in observeEvent.
		var paddedProgress anthropicStreamProgress
		paddedProgress.observeEvent(&apicompat.AnthropicStreamEvent{
			Type: "content_block_start",
			ContentBlock: &apicompat.AnthropicContentBlock{
				Type:    "compaction",
				Content: json.RawMessage(`  "Compacted padded summary."  `),
			},
		})
		require.Equal(t, apicompat.EstimateTokensForTextFast("Compacted padded summary."), paddedProgress.producedTokens())
	})
}

func TestDisconnectBilling_GeminiThoughtSignatureAndFinishReasonEdgeCases(t *testing.T) {
	t.Parallel()

	t.Run("thoughtSignature-only part is conservatively metered, dummy signature ignored, visible part not double counted", func(t *testing.T) {
		var m geminiOutputMeter
		// Dummy signature must be ignored
		m.observe([]byte(`{"candidates":[{"content":{"parts":[{"thoughtSignature":"` + antigravity.DummyThoughtSignature + `"}]}}]}`))
		require.Zero(t, m.tokens())

		// Real thoughtSignature with NO visible text -> conservatively metered
		sig := strings.Repeat("S", 1600) // 100 tokens
		m.observe([]byte(`{"candidates":[{"content":{"parts":[{"thoughtSignature":"` + sig + `"}]}}]}`))
		require.Equal(t, 100, m.tokens())

		// Part with BOTH visible text and thoughtSignature -> visible text only, no signature double count
		var m2 geminiOutputMeter
		m2.observe([]byte(`{"candidates":[{"content":{"parts":[{"text":"visible answer text","thoughtSignature":"` + sig + `"}]}}]}`))
		require.Equal(t, apicompat.EstimateTokensForTextFast("visible answer text"), m2.tokens())
	})

	t.Run("finishReason fast path matches escaped keys, envelopes, and whitespace-only values", func(t *testing.T) {
		require.False(t, geminiSSELineHasFinishReason(`data: {"response":{"candidates":[{"content":{"parts":[{"text":"delta chunk"}]}}]}}`))
		require.False(t, geminiSSELineHasFinishReason(`data: {"candidates":[{"finishReason":"   "}]}`))
		require.True(t, geminiSSELineHasFinishReason(`data: {"response":{"candidates":[{"finishReason":"STOP"}]}}`))
		require.True(t, geminiSSELineHasFinishReason(`data: {"candidates":[{"\u0066inishReason":"MAX_TOKENS"}]}`))
		require.False(t, geminiSSELineHasFinishReason(`data: [DONE]`))
		require.False(t, geminiChunkHasFinishReason(nil))
	})

	t.Run("balance abort never loses delivered output", func(t *testing.T) {
		usage := &ClaudeUsage{InputTokens: 100, OutputTokens: 1}
		progress := &anthropicStreamProgress{}
		progress.observeData(`{"type":"content_block_delta","delta":{"type":"text_delta","text":"` + strings.Repeat("word ", 80) + `"}}`)
		result := &streamingResult{
			usage:            usage,
			incompleteStream: true,
			clientDisconnect: false,
			progress:         progress,
		}
		out, _ := applyIncompleteAnthropicStreamUsageWithCap(&Account{ID: 1}, result, nil, 100, true, 4096, "claude-opus-5-5", "req_bal", ErrBalanceWithholdingFailed)
		require.Greater(t, out, 50)
		require.Equal(t, out, usage.OutputTokens)
	})
}

func TestDisconnectBilling_NeverOverwritesAuthoritativeUsage(t *testing.T) {
	t.Parallel()

	usage := &OpenAIUsage{InputTokens: 500, OutputTokens: 12}
	filledOut, _, _, filledIn := fillIncompleteStreamUsageWithCap(usage, 900, []byte(`{"input":"hello"}`), 0, false, 4096, true)
	require.Zero(t, filledOut)
	require.Zero(t, filledIn)
	require.Equal(t, 12, usage.OutputTokens)
	require.Equal(t, 500, usage.InputTokens)

	// Authoritative partialUsage.OutputTokens (e.g. from response.completed before EOF error)
	// must NEVER be overwritten by a larger output estimate.
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	fwd := newClientGoneOpenAIForwardResultWithPartial(
		c, &Account{ID: 7}, []byte(`{"model":"gpt-6.1-sol","input":"hi"}`),
		"gpt-6.1-sol", "gpt-6.1-sol", "gpt-6.1-sol", nil, false, time.Now(),
		&OpenAIUsage{InputTokens: 500, OutputTokens: 12}, 900, true,
	)
	require.NotNil(t, fwd)
	require.Equal(t, 12, fwd.Usage.OutputTokens)
	require.Equal(t, 500, fwd.Usage.InputTokens)

	// Non-terminal provisional usage (e.g. output_tokens: 1 on response.in_progress)
	// must NOT prevent SWAR output estimation on 499 disconnect.
	provisionalSSE := "event: response.in_progress\n" +
		"data: {\"type\":\"response.in_progress\",\"response\":{\"usage\":{\"input_tokens\":500,\"output_tokens\":1}}}\n\n" +
		"event: response.output_text.delta\n" +
		"data: {\"type\":\"response.output_text.delta\",\"delta\":\"" + strings.Repeat("word ", 120) + "\"}\n\n"
	partialU, estTok, hasTerm := scanPartialOpenAISSEBytes([]byte(provisionalSSE))
	require.NotNil(t, partialU)
	require.Equal(t, 1, partialU.OutputTokens)
	require.False(t, hasTerm)
	require.Greater(t, estTok, 100)
	fwdProv := newClientGoneOpenAIForwardResultWithPartial(
		c, &Account{ID: 7}, []byte(`{"model":"gpt-6.1-sol","input":"hi"}`),
		"gpt-6.1-sol", "gpt-6.1-sol", "gpt-6.1-sol", nil, false, time.Now(),
		partialU, estTok, hasTerm,
	)
	require.NotNil(t, fwdProv)
	require.Equal(t, estTok, fwdProv.Usage.OutputTokens)

	// Terminal response.completed with positive output_tokens marks hasTerminal=true.
	terminalSSE := "event: response.output_text.delta\n" +
		"data: {\"type\":\"response.output_text.delta\",\"delta\":\"" + strings.Repeat("word ", 120) + "\"}\n\n" +
		"event: response.completed\n" +
		"data: {\"type\":\"response.completed\",\"response\":{\"usage\":{\"input_tokens\":500,\"output_tokens\":12}}}\n\n"
	termU, termEst, termFlag := scanPartialOpenAISSEBytes([]byte(terminalSSE))
	require.NotNil(t, termU)
	require.True(t, termFlag)
	require.Greater(t, termEst, 100)
	fwdTerm := newClientGoneOpenAIForwardResultWithPartial(
		c, &Account{ID: 7}, []byte(`{"model":"gpt-6.1-sol","input":"hi"}`),
		"gpt-6.1-sol", "gpt-6.1-sol", "gpt-6.1-sol", nil, false, time.Now(),
		termU, termEst, termFlag,
	)
	require.NotNil(t, fwdTerm)
	require.Equal(t, 12, fwdTerm.Usage.OutputTokens)

	// Guard against accidental error leak when non-disconnect error hits partial scan
	_, _, _, _, err := readUpstreamResponseBodyWithBalanceGuard(context.Background(), &http.Response{
		Body: &partialDisconnectReader{err: errors.New("boom")},
	}, nil, nil, nil, true)
	require.Error(t, err)
}

type notifySubstringWriter struct {
	*httptest.ResponseRecorder
	needle string
	hit    chan struct{}
}

func (w *notifySubstringWriter) Write(p []byte) (int, error) {
	n, err := w.ResponseRecorder.Write(p)
	if w.hit != nil && bytes.Contains(p, []byte(w.needle)) {
		select {
		case <-w.hit:
		default:
			close(w.hit)
		}
	}
	return n, err
}

func TestDisconnectBilling_AntigravityUpstreamEOFAndExtractSSEUsage(t *testing.T) {
	t.Parallel()

	svc := &AntigravityGatewayService{settingService: &SettingService{}}

	t.Run("extractSSEUsage skips non-usage deltas and extracts message_start + message_delta", func(t *testing.T) {
		u := &ClaudeUsage{}
		svc.extractSSEUsage(`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"hello"}}`, u)
		require.Zero(t, u.InputTokens)
		require.Zero(t, u.OutputTokens)

		svc.extractSSEUsage(`data: {"type":"message_start","message":{"usage":{"input_tokens":120,"cache_read_input_tokens":40,"cache_creation_input_tokens":10,"cache_creation":{"ephemeral_5m_input_tokens":10}}}}`, u)
		svc.extractSSEUsage(`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":33}}`, u)
		require.Equal(t, 120, u.InputTokens)
		require.Equal(t, 40, u.CacheReadInputTokens)
		require.Equal(t, 10, u.CacheCreationInputTokens)
		require.Equal(t, 10, u.CacheCreation5mTokens)
		require.Equal(t, 33, u.OutputTokens)
	})

	t.Run("streamUpstreamResponse mid-stream disconnect records estimated output without losing delivered text", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		deltaSeen := make(chan struct{})
		nw := &notifySubstringWriter{
			ResponseRecorder: httptest.NewRecorder(),
			needle:           "Delivered output text before 499 disconnect.",
			hit:              deltaSeen,
		}
		c, _ := gin.CreateTestContext(nw)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil).WithContext(ctx)

		pr, pw := io.Pipe()
		go func() {
			defer func() { _ = pw.Close() }()
			_, _ = pw.Write([]byte("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":80,\"output_tokens\":1}}}\n\n"))
			_, _ = pw.Write([]byte("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"Delivered output text before 499 disconnect.\"}}\n\n"))
			// Wait until streamUpstreamResponse has metered and relayed the delta before simulating 499 cancel.
			select {
			case <-deltaSeen:
			case <-time.After(2 * time.Second):
			}
			cancel()
		}()

		resp := &http.Response{StatusCode: http.StatusOK, Body: pr}
		res := svc.streamUpstreamResponse(c, resp, time.Now())
		select {
		case <-deltaSeen:
		default:
			t.Fatal("timed out waiting for delta to be relayed before canceling")
		}
		require.NotNil(t, res)
		require.True(t, res.clientDisconnect)
		require.False(t, res.hasFinalOutput)
		require.Greater(t, res.outputTokens, 0)
	})

	t.Run("streamUpstreamResponse completed stream is not misclassified as disconnect", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		sse := strings.Join([]string{
			`data: {"type":"message_start","message":{"usage":{"input_tokens":50,"output_tokens":1}}}`,
			`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Done answer."}}`,
			`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":25}}`,
			`data: {"type":"message_stop"}`,
			"",
		}, "\n")
		resp := &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(sse))}
		res := svc.streamUpstreamResponse(c, resp, time.Now())
		require.NotNil(t, res)
		require.False(t, res.clientDisconnect)
		require.True(t, res.hasFinalOutput)
		require.Equal(t, 25, res.usage.OutputTokens)
	})
}

type stubPreemptClientWS struct {
	mu     sync.Mutex
	writes [][]byte
}

func (w *stubPreemptClientWS) Read(ctx context.Context) (coderws.MessageType, []byte, error) {
	<-ctx.Done()
	return 0, nil, ctx.Err()
}

func (w *stubPreemptClientWS) Write(_ context.Context, _ coderws.MessageType, p []byte) error {
	w.mu.Lock()
	w.writes = append(w.writes, append([]byte(nil), p...))
	w.mu.Unlock()
	return nil
}

func (w *stubPreemptClientWS) Close(_ coderws.StatusCode, _ string) error { return nil }
func (w *stubPreemptClientWS) CloseNow() error                            { return nil }
func (w *stubPreemptClientWS) SetReadLimit(int64)                         {}

type openAIWSPreemptAfterReadConn struct {
	*openAIWSCaptureConn
	cancel context.CancelCauseFunc
	once   sync.Once
}

func (c *openAIWSPreemptAfterReadConn) ReadMessage(ctx context.Context) ([]byte, error) {
	msg, err := c.openAIWSCaptureConn.ReadMessage(ctx)
	if err == nil {
		c.once.Do(func() {
			c.cancel(errOpenAIWSSessionPreempted)
		})
	}
	return msg, err
}

func TestDisconnectBilling_WSIngressPreemptedTurnSettlesDeliveredOutput(t *testing.T) {
	cfg := &config.Config{}
	cfg.Security.URLAllowlist.Enabled = false
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.MaxConnsPerAccount = 1
	cfg.Gateway.OpenAIWS.MinIdlePerAccount = 0
	cfg.Gateway.OpenAIWS.MaxIdlePerAccount = 1
	cfg.Gateway.OpenAIWS.QueueLimitPerConn = 8
	cfg.Gateway.OpenAIWS.DialTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 3

	lifecycleCtx, cancelLifecycle := context.WithCancelCause(context.Background())
	defer cancelLifecycle(context.Canceled)
	controlCtx, cancelControl := context.WithCancelCause(lifecycleCtx)
	defer cancelControl(context.Canceled)

	const deltaText = "Delivered WS text before session preemption."
	upstreamConn := &openAIWSPreemptAfterReadConn{
		openAIWSCaptureConn: &openAIWSCaptureConn{events: [][]byte{
			[]byte(`{"type":"response.output_text.delta","output_index":0,"delta":"` + deltaText + `"}`),
		}},
		cancel: cancelControl,
	}
	pool := newOpenAIWSConnPool(cfg)
	pool.setClientDialerForTest(&openAIWSSingleConnDialer{conn: upstreamConn})
	defer pool.Close()

	svc := &OpenAIGatewayService{
		cfg:              cfg,
		httpUpstream:     &httpUpstreamRecorder{},
		cache:            &stubGatewayCache{},
		openaiWSResolver: NewOpenAIWSProtocolResolver(cfg),
		toolCorrector:    NewCodexToolCorrector(),
		openaiWSPool:     pool,
	}
	account := &Account{
		ID:          119,
		Name:        "openai-ingress-preempt-settle",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Credentials: map[string]any{"api_key": "sk-test"},
		Extra:       map[string]any{"responses_websockets_v2_enabled": true},
	}

	rec := httptest.NewRecorder()
	ginCtx, _ := gin.CreateTestContext(rec)
	req := httptest.NewRequest(http.MethodGet, "/v1/responses", nil).WithContext(controlCtx)
	req.Header.Set("User-Agent", "unit-test-agent/1.0")
	ginCtx.Request = req

	clientWS := &stubPreemptClientWS{}
	var (
		afterTurnCalls int
		settledResult  *OpenAIForwardResult
		settledErr     error
	)
	firstMessage := []byte(`{"type":"response.create","model":"gpt-5.1","input":"Explain distributed consensus briefly."}`)
	err := svc.ProxyResponsesWebSocketFromClient(
		controlCtx,
		ginCtx,
		clientWS,
		account,
		"sk-test",
		firstMessage,
		&OpenAIWSIngressHooks{
			ClientLifecycleContext: lifecycleCtx,
			AfterTurn: func(_ int, result *OpenAIForwardResult, turnErr error) {
				afterTurnCalls++
				settledResult = result
				settledErr = turnErr
			},
		},
	)

	require.ErrorIs(t, err, errOpenAIWSSessionPreempted)
	require.Equal(t, 1, afterTurnCalls)
	require.NotNil(t, settledResult)
	require.True(t, settledResult.ClientDisconnect)
	require.ErrorIs(t, settledErr, errOpenAIWSSessionPreempted)
	require.Equal(t, apicompat.EstimateTokensForTextFast(deltaText), settledResult.Usage.OutputTokens)
	require.Greater(t, settledResult.Usage.InputTokens, 0)
	clientWS.mu.Lock()
	require.NotEmpty(t, clientWS.writes)
	clientWS.mu.Unlock()
}

// ---------------------------------------------------------------------------
// Legacy baseline implementations (verbatim pre-PR logic) for honest benchmarks
// ---------------------------------------------------------------------------

type legacyGeminiOutputMeter struct {
	runes int
	ascii int
}

func (m *legacyGeminiOutputMeter) addText(s string) {
	for _, r := range s {
		m.runes++
		if r <= 0x7f {
			m.ascii++
		}
	}
}

func (m *legacyGeminiOutputMeter) observe(chunk []byte) int {
	added := 0
	gjson.GetBytes(chunk, "candidates").ForEach(func(_, candidate gjson.Result) bool {
		candidate.Get("content.parts").ForEach(func(_, part gjson.Result) bool {
			if s := part.Get("text").String(); s != "" {
				m.addText(s)
				added += len(s)
			}
			if thought := part.Get("thought"); thought.Type == gjson.String && thought.String() != "" {
				s := thought.String()
				m.addText(s)
				added += len(s)
			}
			if call := part.Get("functionCall"); call.Exists() {
				if s := call.Get("name").String(); s != "" {
					m.addText(s)
					added += len(s)
				}
				if args := call.Get("args"); args.Exists() && args.Raw != "" {
					m.addText(args.Raw)
					added += len(args.Raw)
				}
			}
			if s := part.Get("executableCode.code").String(); s != "" {
				m.addText(s)
				added += len(s)
			}
			if s := part.Get("codeExecutionResult.output").String(); s != "" {
				m.addText(s)
				added += len(s)
			}
			return true
		})
		return true
	})
	return added
}

func (m *legacyGeminiOutputMeter) observeSSELine(line string) int {
	payload, ok := strings.CutPrefix(strings.TrimSpace(line), "data:")
	if !ok {
		return 0
	}
	payload = strings.TrimSpace(payload)
	if inner := gjson.Get(payload, "response"); inner.Type == gjson.JSON {
		payload = inner.Raw
	}
	return m.observe([]byte(payload))
}

func legacyGeminiSSELineHasFinishReason(line string) bool {
	payload, ok := strings.CutPrefix(strings.TrimSpace(line), "data:")
	if !ok {
		return false
	}
	payload = strings.TrimSpace(payload)
	if payload == "" || payload == "[DONE]" {
		return false
	}
	if inner := gjson.Get(payload, "response"); inner.Type == gjson.JSON {
		payload = inner.Raw
	}
	found := false
	gjson.GetBytes([]byte(payload), "candidates").ForEach(func(_, candidate gjson.Result) bool {
		if fr := strings.TrimSpace(candidate.Get("finishReason").String()); fr != "" {
			found = true
			return false
		}
		return true
	})
	return found
}

func legacyAnthropicSSELineHasFinalOutput(line string) bool {
	payload, ok := strings.CutPrefix(strings.TrimSpace(line), "data:")
	if !ok {
		return false
	}
	event := gjson.Parse(strings.TrimSpace(payload))
	if event.Get("type").String() != "message_delta" {
		return false
	}
	out := event.Get("usage.output_tokens")
	return out.Exists() && out.Type == gjson.Number && out.Int() > 0
}

type legacyAnthropicStreamProgress struct {
	textRunes, textASCII int
	thRunes, thASCII     int
	toolRunes, toolASCII int
	outputReported       bool
}

func legacyAddRunes(s string, runes, ascii *int) {
	for _, r := range s {
		*runes++
		if r <= 0x7f {
			*ascii++
		}
	}
}

func (p *legacyAnthropicStreamProgress) observeData(data string) int {
	parsed := gjson.Parse(data)
	switch parsed.Get("type").String() {
	case "content_block_start":
		block := parsed.Get("content_block")
		switch block.Get("type").String() {
		case "text":
			s := block.Get("text").String()
			legacyAddRunes(s, &p.textRunes, &p.textASCII)
			return len(s)
		case "thinking":
			s := block.Get("thinking").String()
			legacyAddRunes(s, &p.thRunes, &p.thASCII)
			return len(s)
		case "tool_use", "server_tool_use":
			s := block.Get("name").String()
			legacyAddRunes(s, &p.toolRunes, &p.toolASCII)
			return len(s)
		}
	case "content_block_delta":
		delta := parsed.Get("delta")
		switch delta.Get("type").String() {
		case "text_delta":
			s := delta.Get("text").String()
			legacyAddRunes(s, &p.textRunes, &p.textASCII)
			return len(s)
		case "thinking_delta":
			s := delta.Get("thinking").String()
			legacyAddRunes(s, &p.thRunes, &p.thASCII)
			return len(s)
		case "input_json_delta":
			s := delta.Get("partial_json").String()
			legacyAddRunes(s, &p.toolRunes, &p.toolASCII)
			return len(s)
		}
	case "message_delta":
		if v := parsed.Get("usage.output_tokens"); v.Type == gjson.Number {
			p.outputReported = true
		}
	}
	return 0
}

type legacyCompatChatTally struct {
	text      strings.Builder
	refusal   strings.Builder
	reasoning strings.Builder
	tools     strings.Builder
}

func (t *legacyCompatChatTally) AddPayload(payload string) int {
	if !strings.Contains(payload, `"delta"`) {
		return 0
	}
	root := gjson.Parse(payload)
	added := 0
	root.Get("choices").ForEach(func(_, choice gjson.Result) bool {
		delta := choice.Get("delta")
		if !delta.IsObject() {
			return true
		}
		var hasRC bool
		var fallback gjson.Result
		delta.ForEach(func(k, v gjson.Result) bool {
			switch k.Str {
			case "content":
				if v.Type == gjson.String {
					s := v.String()
					_, _ = t.text.WriteString(s)
					added += len(s)
				}
			case "refusal":
				if v.Type == gjson.String {
					s := v.String()
					_, _ = t.refusal.WriteString(s)
					added += len(s)
				}
			case "reasoning_content":
				if v.Type == gjson.String {
					s := v.String()
					_, _ = t.reasoning.WriteString(s)
					added += len(s)
					hasRC = true
				}
			case "reasoning":
				if !hasRC {
					fallback = v
				}
			case "tool_calls":
				v.ForEach(func(_, call gjson.Result) bool {
					if fn := call.Get("function"); fn.IsObject() {
						if nv := fn.Get("name"); nv.Type == gjson.String {
							s := nv.String()
							_, _ = t.tools.WriteString(s)
							added += len(s)
						}
						if av := fn.Get("arguments"); av.Type == gjson.String {
							s := av.String()
							_, _ = t.tools.WriteString(s)
							added += len(s)
						}
					}
					return true
				})
			}
			return true
		})
		if !hasRC && fallback.Type == gjson.String {
			s := fallback.String()
			_, _ = t.reasoning.WriteString(s)
			added += len(s)
		}
		return true
	})
	return added
}

func (t *legacyCompatChatTally) EstimateTokens() int {
	return estimateTokensForText(t.text.String()) +
		estimateTokensForText(t.refusal.String()) +
		estimateTokensForText(t.reasoning.String()) +
		estimateTokensForText(t.tools.String())
}

func legacyResponsesSSEDataOutputBytes(eventType string, data []byte) int {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("[DONE]")) {
		return 0
	}
	et := strings.TrimSpace(eventType)
	if et == "" {
		et = strings.TrimSpace(gjson.GetBytes(trimmed, "type").String())
	}
	switch et {
	case "response.output_text.delta",
		"response.refusal.delta",
		"response.function_call_arguments.delta",
		"response.custom_tool_call_input.delta",
		"response.reasoning_summary_text.delta",
		"response.reasoning_text.delta",
		"response.code_interpreter_call_code.delta",
		"response.mcp_call_arguments.delta":
		return len(gjson.GetBytes(trimmed, "delta").String())
	}
	if strings.HasPrefix(et, "response.") {
		return 0
	}
	return 0
}

// Keep unicode referenced for parity verification helpers if needed.
var _ = unicode.IsSpace

// ---------------------------------------------------------------------------
// Before-vs-After Benchmarks (run with -cpu=1 -benchtime=200ms -benchmem)
// ---------------------------------------------------------------------------

var (
	benchGeminiDeltaLine = `data: {"response":{"candidates":[{"content":{"parts":[{"text":"Here is a streaming Gemini response token with typical length and metadata."}],"role":"model"},"index":0}],"modelVersion":"gemini-2.5-pro","responseId":"resp_gem_001"}}`
	benchAnthropicDelta  = `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Streaming Anthropic token chunk with realistic content length."}}`
	benchAnthropicLine   = "data: " + benchAnthropicDelta
	benchResponsesDelta  = []byte(`{"type":"response.output_text.delta","sequence_number":42,"item_id":"msg_0123456789abcdef","output_index":0,"content_index":0,"delta":"Streaming OpenAI Responses output token with typical payload size."}`)
	benchResponsesDone   = []byte(`{"type":"response.completed","sequence_number":99,"response":{"id":"resp_01","status":"completed","output":[{"type":"message","content":[{"type":"output_text","text":"` + strings.Repeat("completed text ", 200) + `"}]}],"usage":{"input_tokens":1000,"output_tokens":400}}}`)
	benchChatDeltaStr    = `{"id":"chatcmpl-987654","object":"chat.completion.chunk","created":1790892388,"model":"deepseek-reasoner","choices":[{"index":0,"delta":{"content":"Streaming Chat Completions output token chunk."},"finish_reason":null}]}`
	benchLargeASCII      = strings.Repeat("The quick brown fox jumps over the lazy dog 1234567890. ", 32)
	benchSinkInt         int
	benchSinkBool        bool
)

func BenchmarkGeminiSSELineHasFinishReason(b *testing.B) {
	b.Run("Legacy_gjson", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			benchSinkBool = legacyGeminiSSELineHasFinishReason(benchGeminiDeltaLine)
		}
	})
	b.Run("New_ZeroAlloc", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			benchSinkBool = geminiSSELineHasFinishReason(benchGeminiDeltaLine)
		}
	})
}

func BenchmarkAnthropicSSELineHasFinalOutput(b *testing.B) {
	b.Run("Legacy_gjson", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			benchSinkBool = legacyAnthropicSSELineHasFinalOutput(benchAnthropicLine)
		}
	})
	b.Run("New_ZeroAlloc", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			benchSinkBool = anthropicSSELineHasFinalOutput(benchAnthropicLine)
		}
	})
}

func BenchmarkGeminiOutputMeter_ObserveSSELine(b *testing.B) {
	b.Run("Legacy_gjson", func(b *testing.B) {
		var m legacyGeminiOutputMeter
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			benchSinkInt = m.observeSSELine(benchGeminiDeltaLine)
		}
	})
	b.Run("New_ZeroAlloc", func(b *testing.B) {
		var m geminiOutputMeter
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			benchSinkInt = m.observeSSELine(benchGeminiDeltaLine)
		}
	})
}

func BenchmarkAnthropicStreamProgress_ObserveData(b *testing.B) {
	b.Run("Legacy_gjson", func(b *testing.B) {
		var p legacyAnthropicStreamProgress
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			benchSinkInt = p.observeData(benchAnthropicDelta)
		}
	})
	b.Run("New_ZeroAlloc", func(b *testing.B) {
		var p anthropicStreamProgress
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			benchSinkInt = p.observeData(benchAnthropicDelta)
		}
	})
}

func BenchmarkCompatChatTally_100ChunkTurn(b *testing.B) {
	b.Run("Legacy_gjson_Builder_RuneSlice", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			var t legacyCompatChatTally
			for j := 0; j < 100; j++ {
				t.AddPayload(benchChatDeltaStr)
			}
			benchSinkInt = t.EstimateTokens()
		}
	})
	b.Run("New_ZeroAlloc", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			var t compatChatTally
			for j := 0; j < 100; j++ {
				t.AddPayload(benchChatDeltaStr)
			}
			benchSinkInt = t.EstimateTokens()
		}
	})
}

func legacyEstimateIncompleteStreamOutputTokens(acc *apicompat.BufferedResponseAccumulator) int {
	if acc == nil || !acc.HasContent() {
		return 0
	}
	total := 0
	for _, item := range acc.BuildOutput() {
		for _, summary := range item.Summary {
			total += estimateTokensForText(summary.Text)
		}
		for _, part := range item.Content {
			total += estimateTokensForText(part.Text)
			total += estimateTokensForText(part.Refusal)
		}
		total += estimateTokensForText(item.Name)
		total += estimateTokensForText(item.Arguments)
	}
	return total
}

func BenchmarkWSAndResponsesMeter_100ChunkTurn(b *testing.B) {
	b.Run("Legacy_ObserveOutputEvent_Accumulator", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			acc := apicompat.NewBufferedResponseAccumulator()
			for j := 0; j < 100; j++ {
				openaiwsv2.ObserveOutputEvent(acc, "response.output_text.delta", benchResponsesDelta)
			}
			benchSinkInt = legacyEstimateIncompleteStreamOutputTokens(acc)
		}
	})
	b.Run("New_ResponsesOutputMeter_ZeroAlloc", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			var m apicompat.ResponsesOutputMeter
			for j := 0; j < 100; j++ {
				m.ObserveEvent("response.output_text.delta", benchResponsesDelta)
			}
			benchSinkInt = m.Tokens()
		}
	})
}

func BenchmarkResponsesSSEDataOutputBytes_CompletedFrame(b *testing.B) {
	b.Run("Legacy_gjson", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			benchSinkInt = legacyResponsesSSEDataOutputBytes("response.completed", benchResponsesDone)
		}
	})
	b.Run("New_ZeroAlloc", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			benchSinkInt = responsesSSEDataOutputBytes("response.completed", benchResponsesDone)
		}
	})
}

func BenchmarkResponsesSSEDataOutputBytes_DeltaFrame(b *testing.B) {
	b.Run("Legacy_gjson", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			benchSinkInt = legacyResponsesSSEDataOutputBytes("response.output_text.delta", benchResponsesDelta)
		}
	})
	b.Run("New_ZeroAlloc", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			benchSinkInt = responsesSSEDataOutputBytes("response.output_text.delta", benchResponsesDelta)
		}
	})
}

func BenchmarkEstimateTokensForText_LargeASCII(b *testing.B) {
	b.Run("Legacy_RuneSlice", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			benchSinkInt = estimateTokensForText(benchLargeASCII)
		}
	})
	b.Run("New_SWAR_ZeroAlloc", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			benchSinkInt = apicompat.EstimateTokensForTextFast(benchLargeASCII)
		}
	})
}

// Keep io imported if needed for future reader tests.
var _ io.Reader = (*partialDisconnectReader)(nil)
