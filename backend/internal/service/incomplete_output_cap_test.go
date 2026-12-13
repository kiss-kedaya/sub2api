//go:build unit

package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestExtractRequestedMaxOutputTokens(t *testing.T) {
	tests := []struct {
		name string
		body string
		want int
	}{
		{
			name: "anthropic max_tokens",
			body: `{"model":"claude-sonnet-4-6","max_tokens":8192,"messages":[]}`,
			want: 8192,
		},
		{
			name: "anthropic thinking budget smaller than max_tokens",
			body: `{"model":"claude-opus-4-6","max_tokens":32000,"thinking":{"type":"enabled","budget_tokens":16000}}`,
			want: 32000,
		},
		{
			name: "anthropic thinking budget larger than max_tokens",
			body: `{"model":"claude-opus-4-6","max_tokens":8000,"thinking":{"type":"enabled","budget_tokens":16000}}`,
			want: 16000,
		},
		{
			name: "thinking budget alone without explicit max_tokens falls back to model cap",
			body: `{"model":"claude-opus-4-6","thinking":{"type":"enabled","budget_tokens":16000}}`,
			want: 0,
		},
		{
			name: "openai responses max_output_tokens",
			body: `{"model":"gpt-5.4","max_output_tokens":16384,"input":"hi"}`,
			want: 16384,
		},
		{
			name: "openai chat max_completion_tokens",
			body: `{"model":"gpt-5.4","max_completion_tokens":12000,"messages":[]}`,
			want: 12000,
		},
		{
			name: "gemini camelCase generationConfig",
			body: `{"contents":[],"generationConfig":{"maxOutputTokens":65536,"thinkingConfig":{"thinkingBudget":8192}}}`,
			want: 65536,
		},
		{
			name: "gemini snake_case generation_config with larger thinking_budget",
			body: `{"contents":[],"generation_config":{"max_output_tokens":4096,"thinking_config":{"thinking_budget":12000}}}`,
			want: 12000,
		},
		{
			name: "utf8 bom tolerated",
			body: "\ufeff" + `{"max_tokens":4096}`,
			want: 4096,
		},
		{
			name: "clamps above hard cap",
			body: `{"max_tokens":99999999}`,
			want: maxIncompleteOutputTokensHardCap,
		},
		{
			name: "clamps huge integer without overflow",
			body: `{"max_tokens":999999999999999999999999999}`,
			want: maxIncompleteOutputTokensHardCap,
		},
		{
			name: "ignores zero negative float scientific string and invalid json",
			body: `{"max_tokens":-10,"max_output_tokens":0,"max_completion_tokens":"4096"}`,
			want: 0,
		},
		{
			name: "rejects large float and scientific notation without saturating to hard cap",
			body: `{"max_tokens":99999999.5,"max_output_tokens":10000000e-4,"max_completion_tokens":4096.25}`,
			want: 0,
		},
		{
			name: "escaped key falls back to gjson cleanly",
			body: `{"other\u005fkey":1,"max\u005ftokens":4096,"thinking":{"budget\u005ftokens":8192}}`,
			want: 8192,
		},
		{
			name: "escaped key inside nested generationConfig falls back cleanly",
			body: `{"generationConfig":{"maxOutput\u0054okens":6144,"thinkingConfig":{"thinking\u0042udget":9216}}}`,
			want: 9216,
		},
		{
			name: "malformed json returns 0",
			body: `{"max_tokens":4096`,
			want: 0,
		},
		{
			name: "empty body returns 0",
			body: ``,
			want: 0,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, extractRequestedMaxOutputTokensForProtocol([]byte(tc.body), incompleteProtocolAuto))
		})
	}
}

func TestResolveModelMaxOutputTokens(t *testing.T) {
	ps := &PricingService{
		pricingData: map[string]*LiteLLMModelPricing{
			"claude-3-haiku-20240307":   {MaxOutputTokens: 4_096},
			"claude-haiku-4-5-20251001": {MaxOutputTokens: 64_000},
			"huge-model":                {MaxOutputTokens: 9_999_999},
		},
	}
	billing := &BillingService{pricingService: ps}
	account := &Account{
		ID: 42,
		Extra: map[string]any{
			UpstreamModelMetadataExtraKey: map[string]any{
				"models": map[string]any{
					"claude-haiku-4-5-20251001": map[string]any{"max_output_tokens": 32_000},
					"custom-upstream-model":     map[string]any{"max_output_tokens": 24_000},
					"custom-haiku-alias":        map[string]any{"max_output_tokens": 96_000},
					"huge-upstream-model":       map[string]any{"max_output_tokens": 5_000_000},
				},
			},
		},
	}

	require.Equal(t, 64_000, resolveModelMaxOutputTokens(billing, account, "claude-haiku-4-5-20251001"), "pricing catalog takes priority over account metadata")
	require.Equal(t, 24_000, resolveModelMaxOutputTokens(billing, account, "custom-upstream-model", "claude-haiku-4-5-20251001"), "actual upstream model metadata wins over fallback originalModel catalog")
	require.Equal(t, 64_000, resolveModelMaxOutputTokens(billing, account, "unknown-alias", "claude-haiku-4-5-20251001"), "falls through candidate model list")
	require.Equal(t, 64_000, resolveModelMaxOutputTokens(billing, account, "vendor-haiku-99", "claude-haiku-4-5-20251001"), "must not fuzzy-match claude-3-haiku (4096) and short-circuit originalModel")
	require.Equal(t, 96_000, resolveModelMaxOutputTokens(billing, account, "custom-haiku-alias"), "must not fuzzy-match claude-3-haiku and short-circuit account metadata")
	require.Equal(t, 24_000, resolveModelMaxOutputTokens(billing, account, "custom-upstream-model"), "falls back to account metadata")
	require.Equal(t, 32_000, resolveModelMaxOutputTokens(nil, account, "claude-haiku-4-5-20251001"), "works when billing service is nil")
	require.Equal(t, maxIncompleteOutputTokensHardCap, resolveModelMaxOutputTokens(billing, account, "huge-model"))
	require.Equal(t, maxIncompleteOutputTokensHardCap, resolveModelMaxOutputTokens(billing, account, "huge-upstream-model"))
	require.Equal(t, 0, resolveModelMaxOutputTokens(billing, account, "totally-unknown"))
	require.Equal(t, 0, resolveModelMaxOutputTokens(nil, nil, "claude-haiku-4-5-20251001"))

	// Default pricing service fallback when billing == nil (e.g. Gemini/Antigravity/compat).
	prev := defaultOutputCapPricingService.Load()
	SetDefaultOutputCapPricingService(ps)
	t.Cleanup(func() { SetDefaultOutputCapPricingService(prev) })
	require.Equal(t, 64_000, resolveModelMaxOutputTokens(nil, account, "claude-haiku-4-5-20251001"))
}

func TestResolveIncompleteOutputTokenCapAndClamp(t *testing.T) {
	// Audit H1: for 499 / incomplete-stream already-delivered output, the cap
	// is bounded strictly by the model's physical max_output_tokens (or the
	// 128k default when unknown), NEVER compressed downward by client-supplied
	// requestedMaxTokens (such as max_output_tokens: 1 ignored by a lenient upstream).
	require.Equal(t, 64_000, resolveIncompleteOutputTokenCap(4_096, 64_000))
	require.Equal(t, 64_000, resolveIncompleteOutputTokenCap(1, 64_000))
	require.Equal(t, 64_000, resolveIncompleteOutputTokenCap(999_999, 64_000))
	require.Equal(t, 393_216, resolveIncompleteOutputTokenCap(0, 393_216))
	require.Equal(t, defaultIncompleteOutputTokensCap, resolveIncompleteOutputTokenCap(16_384, 0))
	require.Equal(t, defaultIncompleteOutputTokensCap, resolveIncompleteOutputTokenCap(1, 0))
	require.Equal(t, defaultIncompleteOutputTokensCap, resolveIncompleteOutputTokenCap(5_000_000, 0))
	require.Equal(t, maxIncompleteOutputTokensHardCap, resolveIncompleteOutputTokenCap(0, 5_000_000))
	require.Equal(t, defaultIncompleteOutputTokensCap, resolveIncompleteOutputTokenCap(0, 0))

	clamped, capped := clampIncompleteOutputTokens(0, 64_000)
	require.Equal(t, 0, clamped)
	require.False(t, capped)

	clamped, capped = clampIncompleteOutputTokens(12_000, 64_000)
	require.Equal(t, 12_000, clamped)
	require.False(t, capped)

	clamped, capped = clampIncompleteOutputTokens(709_613, 64_000)
	require.Equal(t, 64_000, clamped)
	require.True(t, capped)

	clamped, capped = clampIncompleteOutputTokens(300_000, 0)
	require.Equal(t, defaultIncompleteOutputTokensCap, clamped)
	require.True(t, capped)
}

func TestResolveRunawayStreamOutputLimit(t *testing.T) {
	require.Equal(t, defaultIncompleteOutputTokensCap*runawayStreamOutputMultiplier, resolveRunawayStreamOutputLimit(0))
	require.Equal(t, 64_000*runawayStreamOutputMultiplier, resolveRunawayStreamOutputLimit(64_000))
	require.Equal(t, 128_000*runawayStreamOutputMultiplier, resolveRunawayStreamOutputLimit(128_000))
	require.Equal(t, 393_216*runawayStreamOutputMultiplier, resolveRunawayStreamOutputLimit(393_216))
	require.Equal(t, minRunawayModelMaxOutputTokens*runawayStreamOutputMultiplier, resolveRunawayStreamOutputLimit(10), "corrupted tiny metadata must floor at 5*4096")
	require.Equal(t, maxIncompleteOutputTokensHardCap*runawayStreamOutputMultiplier, resolveRunawayStreamOutputLimit(maxIncompleteOutputTokensHardCap*10))
}

func TestAnthropicOutputMeter_BPEApproxTokens_CliffFree(t *testing.T) {
	// 79% ASCII + 21% CJK: legacy tokens() jumps 4x to 10,000, whereas
	// bpeApproxTokens() smoothly stays at 1975 + 2100 = 4075.
	var mixed anthropicOutputMeter
	mixed.add(strings.Repeat("a", 7900))
	mixed.add(strings.Repeat("汉", 2100))
	require.Equal(t, 10_000, mixed.tokens())
	require.Equal(t, 4_075, mixed.bpeApproxTokens())

	var pureASCII anthropicOutputMeter
	pureASCII.add(strings.Repeat("a", 8000))
	require.Equal(t, 2_000, pureASCII.bpeApproxTokens())

	var pureCJK anthropicOutputMeter
	pureCJK.add(strings.Repeat("汉", 3000))
	require.Equal(t, 3_000, pureCJK.bpeApproxTokens())
}

func TestIncompleteOutputCap_AcrossProtocolFamilies(t *testing.T) {
	t.Run("anthropic clamps runaway produced tokens to explicit cap even after body release", func(t *testing.T) {
		progress := &anthropicStreamProgress{}
		// 380,000 CJK chars => 380,000 estimated tokens from an uncompleted flood.
		progress.text.add(strings.Repeat("汉", 380_000))
		sr := &streamingResult{
			usage:            &ClaudeUsage{InputTokens: 1200, OutputTokens: 1},
			progress:         progress,
			incompleteStream: true,
		}
		out, _ := applyIncompleteAnthropicStreamUsageWithCap(
			&Account{ID: 101}, sr, nil, 1200, true, 64_000,
			"claude-haiku-4-5-20251001", "req_cap_1", errors.New("stream usage incomplete: missing terminal event"),
		)
		require.Equal(t, 64_000, out)
		require.Equal(t, 64_000, sr.usage.OutputTokens)
	})

	t.Run("anthropic preserves authoritative message_delta output_tokens", func(t *testing.T) {
		progress := &anthropicStreamProgress{outputReported: true}
		progress.text.add(strings.Repeat("汉", 380_000))
		sr := &streamingResult{
			usage:            &ClaudeUsage{InputTokens: 1200, OutputTokens: 82_000},
			progress:         progress,
			incompleteStream: true,
		}
		out, _ := applyIncompleteAnthropicStreamUsageWithCap(
			&Account{ID: 101}, sr, nil, 1200, true, 64_000,
			"claude-haiku-4-5-20251001", "req_cap_2", errors.New("stream usage incomplete: missing terminal event"),
		)
		require.Zero(t, out)
		require.Equal(t, 82_000, sr.usage.OutputTokens, "authoritative message_delta usage must never be overwritten")
	})

	t.Run("openai clamps runaway incomplete output on forward and passthrough", func(t *testing.T) {
		fwd := &openaiStreamingResult{
			usage:                  &OpenAIUsage{InputTokens: 500},
			incompleteStream:       true,
			incompleteOutputTokens: 500_000,
		}
		applyIncompleteOpenAIStreamUsageWithCap(&Account{ID: 1}, fwd, nil, 500, true, 16_384, "gpt-5.4", errors.New("unexpected EOF"))
		require.Equal(t, 16_384, fwd.usage.OutputTokens)

		pt := &openaiStreamingResultPassthrough{
			usage:                  &OpenAIUsage{InputTokens: 500},
			incompleteStream:       true,
			incompleteOutputTokens: 500_000,
		}
		applyIncompletePassthroughStreamUsageWithCap(&Account{ID: 1}, pt, nil, 500, true, 32_768, "gpt-5.4", errors.New("unexpected EOF"))
		require.Equal(t, 32_768, pt.usage.OutputTokens)

		// Without explicit cap or model metadata, falls back to 128k default (never
		// compressed by client-supplied max_output_tokens per audit H1).
		u := &OpenAIUsage{}
		out, _ := fillIncompleteStreamUsage(u, 500_000, []byte(`{"model":"gpt-5.4","max_output_tokens":4096,"input":"hi"}`))
		require.Equal(t, defaultIncompleteOutputTokensCap, out)
		require.Equal(t, defaultIncompleteOutputTokensCap, u.OutputTokens)
	})

	t.Run("gemini clamps runaway incomplete output using model physical max_output_tokens after body release", func(t *testing.T) {
		usage := &ClaudeUsage{InputTokens: 300}
		acct := &Account{
			ID: 2,
			Extra: map[string]any{
				UpstreamModelMetadataExtraKey: map[string]any{
					"models": map[string]any{
						"gemini-2.5-pro": map[string]any{"max_output_tokens": 8_192},
					},
				},
			},
		}
		applyIncompleteGeminiUsageWithCapForProtocol(
			"gemini_usage.client_gone_estimated", acct, "gemini-2.5-pro",
			usage, 500_000, nil, 300, true, 1, false, incompleteProtocolGemini,
		)
		require.Equal(t, 8_192, usage.OutputTokens, "must cap at model physical max_output_tokens and ignore client requested=1")

		// Authoritative final output is preserved verbatim.
		finalUsage := &ClaudeUsage{InputTokens: 300, OutputTokens: 20_000}
		applyIncompleteGeminiUsageWithCapForProtocol(
			"gemini_usage.client_gone_estimated", acct, "gemini-2.5-pro",
			finalUsage, 500_000, nil, 300, true, 1, true, incompleteProtocolGemini,
		)
		require.Equal(t, 20_000, finalUsage.OutputTokens)
	})

	t.Run("openai compat clamps runaway incomplete output to model cap without letting client max_tokens compress delivered output", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		acct := &Account{ID: 55}
		stashCompatUpstreamRequestBody(c, acct, []byte(`{"model":"claude-haiku-4-5","max_tokens":4096,"messages":[{"role":"user","content":"hi"}]}`))
		usage := &OpenAIUsage{InputTokens: 100, OutputTokens: 1}
		applyCompatIncompleteUsage(c, usage, compatIncompleteUsage{
			Path:              "messages_anthropic_native",
			Account:           acct,
			Model:             "claude-haiku-4-5",
			RequestID:         "req_compat_cap",
			Cause:             errors.New("missing terminal event"),
			OutputEstimate:    500_000,
			ReplaceOutputUpTo: 1,
		})
		require.Equal(t, defaultIncompleteOutputTokensCap, usage.OutputTokens)
	})

	t.Run("openai ws clamps runaway incomplete output after payload release", func(t *testing.T) {
		usage := &OpenAIUsage{InputTokens: 200}
		// 500_000 output tokens clamped to explicit outputCap=8192 even with nil requestBody.
		filled, raw, effCap, _ := fillIncompleteStreamUsageWithCap(usage, 500_000, nil, 200, true, 8_192, false)
		require.Equal(t, 8_192, filled)
		require.Equal(t, 500_000, raw)
		require.Equal(t, 8_192, effCap)
		require.Equal(t, 8_192, usage.OutputTokens)
	})
}

type trackingReadCloser struct {
	r         io.Reader
	bytesRead atomic.Int64
	closed    atomic.Bool
}

func (tr *trackingReadCloser) Read(p []byte) (int, error) {
	if tr.closed.Load() {
		return 0, io.ErrClosedPipe
	}
	n, err := tr.r.Read(p)
	tr.bytesRead.Add(int64(n))
	return n, err
}

func (tr *trackingReadCloser) Close() error {
	tr.closed.Store(true)
	return nil
}

func buildRunawayAnthropicSSE(chunks int, chunkText string, includeTerminal bool) string {
	var b strings.Builder
	_, _ = b.WriteString("event: message_start\n")
	_, _ = b.WriteString(`data: {"type":"message_start","message":{"id":"msg_runaway_1","type":"message","role":"assistant","model":"claude-haiku-4-5-test","content":[],"usage":{"input_tokens":1200,"output_tokens":1}}}` + "\n\n")
	_, _ = b.WriteString("event: content_block_start\n")
	_, _ = b.WriteString(`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}` + "\n\n")
	deltaLine := fmt.Sprintf(`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":%q}}`, chunkText) + "\n\n"
	for i := 0; i < chunks; i++ {
		_, _ = b.WriteString("event: content_block_delta\n")
		_, _ = b.WriteString(deltaLine)
	}
	if includeTerminal {
		_, _ = b.WriteString("event: content_block_stop\n")
		_, _ = b.WriteString(`data: {"type":"content_block_stop","index":0}` + "\n\n")
		_, _ = b.WriteString("event: message_delta\n")
		_, _ = b.WriteString(`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":4075}}` + "\n\n")
		_, _ = b.WriteString("event: message_stop\n")
		_, _ = b.WriteString(`data: {"type":"message_stop"}` + "\n\n")
	}
	return b.String()
}

func newRunawayTestGatewayService(model string, maxOut int) *GatewayService {
	ps := &PricingService{
		pricingData: map[string]*LiteLLMModelPricing{
			model: {MaxOutputTokens: maxOut},
		},
	}
	return &GatewayService{
		cfg:              &config.Config{},
		billingService:   &BillingService{pricingService: ps},
		rateLimitService: &RateLimitService{},
	}
}

func TestAnthropicPassthrough_RunawayStreamAbortsCleanlyAndWaivesBilling(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const model = "claude-haiku-4-5-test"
	// MaxOutputTokens=4096 => runawayOutputLimit=20480 BPE-approx tokens.
	// Stream 400 chunks of 400 ASCII chars (40,000 BPE-approx tokens total) without message_stop.
	sse := buildRunawayAnthropicSSE(400, strings.Repeat("a", 400), false)
	account := &Account{ID: 101, Platform: PlatformAnthropic, Type: AccountTypeAPIKey}
	reqBody := []byte(`{"model":"` + model + `","max_tokens":4096,"stream":true,"messages":[{"role":"user","content":"hi"}]}`)

	for _, redact := range []bool{false, true} {
		t.Run(fmt.Sprintf("redact=%t", redact), func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
			bindGroupRedactOnContext(c, PlatformAnthropic, redact)

			body := &trackingReadCloser{r: strings.NewReader(sse)}
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"text/event-stream"}, "X-Request-Id": {"req_runaway_pt"}},
				Body:       body,
			}
			svc := newRunawayTestGatewayService(model, 4096)
			// Pass unknown upstream alias as mapped model and real model as fallback originalModel.
			sr, err := svc.handleStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), resp, c, account, time.Now(), "vendor-alias-unknown", model)

			var streamErr *AnthropicPassthroughStreamError
			require.ErrorAs(t, err, &streamErr)
			require.Equal(t, http.StatusBadGateway, streamErr.StatusCode)
			require.Equal(t, "upstream_error", streamErr.ErrorType)
			require.True(t, streamErr.ResponseWritten)
			require.NotNil(t, sr)
			require.True(t, sr.nonBillableUpstreamError)
			require.True(t, body.closed.Load(), "upstream body must be closed immediately on runaway abort")
			require.Less(t, body.bytesRead.Load(), int64(len(sse)), "gateway must abort before draining the entire runaway flood")
			opsErr, hasOpsErr := GetOpsStreamError(c)
			require.True(t, hasOpsErr)
			require.Equal(t, "upstream_stream_runaway", opsErr.ErrType)

			// Incomplete usage estimation must be skipped for the aborted runaway stream.
			outEst, inEst := applyIncompleteAnthropicStreamUsageWithCap(account, sr, reqBody, 0, false, 4096, model, "req_runaway_pt", err)
			require.Zero(t, outEst)
			require.Zero(t, inEst)

			partial := partialStreamUsageResult(c, resp, sr, model, model, time.Now(), err)
			require.NotNil(t, partial)
			require.True(t, partial.NonBillableUpstreamError, "runaway upstream flood must waive billing to $0")

			wire := rec.Body.String()
			require.Contains(t, wire, "event: error\ndata: ")
			require.Contains(t, wire, anthropicRunawayStreamErrorMessage)
			require.NotContains(t, wire, "event: content_block_delta\nevent: error", "must discard buffered event header before emitting error frame")
		})
	}
}

func TestAnthropicStandardStreaming_RunawayStreamAbortsCleanlyAndWaivesBilling(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const model = "claude-haiku-4-5-test"
	sse := buildRunawayAnthropicSSE(400, strings.Repeat("a", 400), false)
	account := &Account{ID: 102, Platform: PlatformAnthropic, Type: AccountTypeOAuth}
	reqBody := []byte(`{"model":"` + model + `","max_tokens":4096,"stream":true,"messages":[{"role":"user","content":"hi"}]}`)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

	body := &trackingReadCloser{r: strings.NewReader(sse)}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/event-stream"}, "X-Request-Id": {"req_runaway_std"}},
		Body:       body,
	}
	svc := newRunawayTestGatewayService(model, 4096)
	sr, err := svc.handleStreamingResponse(context.Background(), resp, c, account, time.Now(), model, model, false)

	var streamErr *AnthropicPassthroughStreamError
	require.ErrorAs(t, err, &streamErr)
	require.Equal(t, http.StatusBadGateway, streamErr.StatusCode)
	require.Equal(t, "upstream_error", streamErr.ErrorType)
	require.True(t, streamErr.ResponseWritten)
	require.NotNil(t, sr)
	require.True(t, sr.nonBillableUpstreamError)
	require.True(t, body.closed.Load())
	require.Less(t, body.bytesRead.Load(), int64(len(sse)))

	outEst, inEst := applyIncompleteAnthropicStreamUsageWithCap(account, sr, reqBody, 0, false, 4096, model, "req_runaway_std", err)
	require.Zero(t, outEst)
	require.Zero(t, inEst)

	partial := partialStreamUsageResult(c, resp, sr, model, model, time.Now(), err)
	require.NotNil(t, partial)
	require.True(t, partial.NonBillableUpstreamError)

	wire := rec.Body.String()
	require.Contains(t, wire, "event: error\ndata: ")
	require.Contains(t, wire, anthropicRunawayStreamErrorMessage)
}

func TestAnthropicStreaming_MixedLanguageLegitimateCompletionDoesNotFalseAbort(t *testing.T) {
	gin.SetMode(gin.TestMode)
	const model = "claude-haiku-4-5-test"
	// MaxOutputTokens=4096 => runawayOutputLimit=20480.
	// 250 chunks * (79 ASCII + 21 CJK) = 25,000 runes (79% ASCII):
	// legacy meter.tokens() would hit 25,000 (> 20,480), while cliff-free
	// bpeApproxTokens() stays at 4,938 + 5,250 = 10,188 (<= 20,480).
	chunk := strings.Repeat("a", 79) + strings.Repeat("汉", 21)
	sse := buildRunawayAnthropicSSE(250, chunk, true)
	account := &Account{ID: 101, Platform: PlatformAnthropic, Type: AccountTypeAPIKey}

	t.Run("passthrough", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}
		svc := newRunawayTestGatewayService(model, 4096)
		sr, err := svc.handleStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), resp, c, account, time.Now(), model)
		require.NoError(t, err)
		require.NotNil(t, sr)
		require.False(t, sr.nonBillableUpstreamError)
		require.Equal(t, 4075, sr.usage.OutputTokens)
	})

	t.Run("standard", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}
		svc := newRunawayTestGatewayService(model, 4096)
		sr, err := svc.handleStreamingResponse(context.Background(), resp, c, account, time.Now(), model, model, false)
		require.NoError(t, err)
		require.NotNil(t, sr)
		require.False(t, sr.nonBillableUpstreamError)
		require.Equal(t, 4075, sr.usage.OutputTokens)
	})
}

func TestCodeRabbitRegressions_EarlyMessageDeltaNonNumericAndProvisionalCap(t *testing.T) {
	t.Run("non-numeric message_delta output_tokens does not mark outputReported", func(t *testing.T) {
		p := &anthropicStreamProgress{}
		p.observeData(`{"type":"message_delta","usage":{"output_tokens":"unknown"}}`)
		require.False(t, p.outputReported)
		p.observeData(`{"type":"message_delta","usage":{"output_tokens":42}}`)
		require.True(t, p.outputReported)
	})

	t.Run("early message_delta without message_stop cannot bypass runaway abort", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		const model = "claude-haiku-4-5-test"
		var b strings.Builder
		_, _ = b.WriteString("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_early_1\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"" + model + "\",\"content\":[],\"usage\":{\"input_tokens\":500,\"output_tokens\":1}}}\n\n")
		_, _ = b.WriteString("event: message_delta\ndata: {\"type\":\"message_delta\",\"usage\":{\"output_tokens\":1}}\n\n")
		deltaLine := fmt.Sprintf("event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":%q}}\n\n", strings.Repeat("a", 400))
		for i := 0; i < 400; i++ {
			_, _ = b.WriteString(deltaLine)
		}
		sse := b.String()
		account := &Account{ID: 103, Platform: PlatformAnthropic, Type: AccountTypeAPIKey}

		for _, mode := range []string{"passthrough", "standard"} {
			t.Run(mode, func(t *testing.T) {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader(sse)),
				}
				svc := newRunawayTestGatewayService(model, 4096)
				var sr *streamingResult
				var err error
				if mode == "passthrough" {
					sr, err = svc.handleStreamingResponseAnthropicAPIKeyPassthrough(context.Background(), resp, c, account, time.Now(), model)
				} else {
					sr, err = svc.handleStreamingResponse(context.Background(), resp, c, account, time.Now(), model, model, false)
				}
				var streamErr *AnthropicPassthroughStreamError
				require.ErrorAs(t, err, &streamErr)
				require.NotNil(t, sr)
				require.True(t, sr.nonBillableUpstreamError)
			})
		}
	})

	t.Run("gemini clamps runaway provisional output to cap without lowering valid hidden-thinking count", func(t *testing.T) {
		runaway := &ClaudeUsage{InputTokens: 100, OutputTokens: 500_000}
		filled, raw, capUsed, _ := fillIncompleteGeminiUsageWithCapForProtocol(runaway, 50, nil, 100, true, 8_192, false, incompleteProtocolGemini)
		require.Equal(t, 8_192, filled)
		require.Equal(t, 500_000, raw)
		require.Equal(t, 8_192, capUsed)
		require.Equal(t, 8_192, runaway.OutputTokens)

		// Legitimate provisional count (500 including hidden thinking) <= cap (8192) must NOT be lowered to visible-only 50.
		thinking := &ClaudeUsage{InputTokens: 100, OutputTokens: 500}
		filled, _, _, _ = fillIncompleteGeminiUsageWithCapForProtocol(thinking, 50, nil, 100, true, 8_192, false, incompleteProtocolGemini)
		require.Zero(t, filled)
		require.Equal(t, 500, thinking.OutputTokens)
	})

	t.Run("openai compat uses upstream model metadata before client model", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		acct := &Account{
			ID: 56,
			Extra: map[string]any{
				UpstreamModelMetadataExtraKey: map[string]any{
					"models": map[string]any{
						"mapped-small-model": map[string]any{"max_output_tokens": 1024},
					},
				},
			},
		}
		stashCompatUpstreamRequestBody(c, acct, []byte(`{"model":"mapped-small-model","max_tokens":8192,"messages":[{"role":"user","content":"hi"}]}`))
		usage := &OpenAIUsage{InputTokens: 100}
		applyCompatIncompleteUsage(c, usage, compatIncompleteUsage{
			Path:           "messages_stream",
			Account:        acct,
			Model:          "claude-opus-4-6",
			UpstreamModel:  "mapped-small-model",
			RequestID:      "req_compat_up_model",
			Cause:          errors.New("missing terminal event"),
			OutputEstimate: 5000,
		})
		require.Equal(t, 1024, usage.OutputTokens)
	})
}
