//go:build unit

package service

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"math/rand"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

// legacyIncompleteInputCacheReadPercent and its wrappers stay in unit tests
// (golangci-lint runs without -tags=unit) for historical 95%-split comparisons.
const legacyIncompleteInputCacheReadPercent = 95

func splitIncompleteInput(total int) incompleteInputEstimate {
	return splitIncompleteInputWithPercent(total, legacyIncompleteInputCacheReadPercent)
}

func incompleteCacheReadTokens(total int) int {
	return splitIncompleteInput(total).CacheRead
}

func TestSplitIncompleteInput(t *testing.T) {
	for _, tc := range []struct{ total, cacheRead, fresh int }{
		{-5, 0, 0}, {0, 0, 0}, {1, 0, 1}, {19, 18, 1}, {20, 19, 1}, {100, 95, 5}, {1000, 950, 50}, {123456, 117283, 6173},
	} {
		got := splitIncompleteInput(tc.total)
		if tc.total <= 0 {
			require.Equal(t, incompleteInputEstimate{}, got, "total=%d", tc.total)
			continue
		}
		require.Equal(t, tc.total, got.Total, "total=%d", tc.total)
		require.Equal(t, tc.cacheRead, got.CacheRead, "total=%d", tc.total)
		require.Equal(t, tc.fresh, got.Fresh, "total=%d", tc.total)
		require.Equal(t, got.Total, got.CacheRead+got.Fresh, "the split must add up")
		require.Equal(t, tc.cacheRead, incompleteCacheReadTokens(tc.total))
	}
}

func TestEstimateRequestInputTokens_PicksTheEstimatorByRequestShape(t *testing.T) {
	text := "Write a long story about a fox who learns to code, with a twist at the end."
	responses := []byte(`{"model":"gpt-5.4","input":"` + text + `","stream":true}`)
	anthropic := []byte(`{"model":"claude-sonnet-4","messages":[{"role":"user","content":"` + text + `"}],"max_tokens":64}`)
	gemini := []byte(`{"contents":[{"role":"user","parts":[{"text":"` + text + `"}]}]}`)

	require.Greater(t, estimateRequestInputTokensForProtocol(responses, incompleteProtocolAuto), 0)
	require.Greater(t, estimateRequestInputTokensForProtocol(anthropic, incompleteProtocolAuto), 0)
	geminiGot := estimateRequestInputTokensForProtocol(gemini, incompleteProtocolAuto)
	geminiExact := estimateTokensForText(text)
	require.InDelta(t, float64(geminiExact), float64(geminiGot), float64(geminiExact)*0.25, "gemini fast=%d exact=%d", geminiGot, geminiExact)

	for name, body := range map[string][]byte{
		"empty":         nil,
		"not json":      []byte("not json"),
		"unknown shape": []byte(`{"model":"x","prompt":"` + text + `"}`),
		"empty input":   []byte(`{"model":"x","input":""}`),
	} {
		require.Zero(t, estimateRequestInputTokensForProtocol(body, incompleteProtocolAuto), name)
	}
}

func TestSplitIncompleteInput_OfARequestEstimate(t *testing.T) {
	body := []byte(`{"model":"gpt-5.4","input":"Summarise this paragraph about gateways and billing in two sentences."}`)
	got := splitIncompleteInput(estimateRequestInputTokensForProtocol(body, incompleteProtocolAuto))
	require.Greater(t, got.Total, 0)
	require.Equal(t, got.Total*95/100, got.CacheRead)
	require.Equal(t, got.Total, got.CacheRead+got.Fresh)
	require.Equal(t, incompleteInputEstimate{}, splitIncompleteInput(estimateRequestInputTokensForProtocol([]byte(`{"x":1}`), incompleteProtocolAuto)))
}

// The preauthorization reserve keeps its byte-length floor for shapes the shared
// estimator cannot read, and uses the calibrated folded estimator for known shapes.
func TestEstimateBalancePreauthorizationInputTokens_KeepsTheByteFallback(t *testing.T) {
	unknown := []byte(`{"model":"x","prompt":"hello there"}`)
	require.Equal(t, len(unknown), estimateBalancePreauthorizationInputTokens(unknown))
	require.Zero(t, estimateBalancePreauthorizationInputTokens(nil))
	known := []byte(`{"model":"gpt-5.4","input":"hello there"}`)
	require.Equal(t, estimateRequestInputTokensForProtocol(known, incompleteProtocolAuto), estimateBalancePreauthorizationInputTokens(known))
}

func TestAddOpenAIUsage_KeepsTheEstimatedCacheReadMark(t *testing.T) {
	dst := OpenAIUsage{InputTokens: 10, CacheReadInputTokens: 2}
	addOpenAIUsage(&dst, OpenAIUsage{InputTokens: 100, CacheReadInputTokens: 95, CacheReadEstimated: true})
	require.Equal(t, 110, dst.InputTokens)
	require.Equal(t, 97, dst.CacheReadInputTokens)
	require.True(t, dst.CacheReadEstimated, "a later estimated round must keep the mark")

	clean := OpenAIUsage{}
	addOpenAIUsage(&clean, OpenAIUsage{InputTokens: 5})
	require.False(t, clean.CacheReadEstimated)
}

// withOpenAIIncompleteInputCacheReadPercent sets the OpenAI-family estimate policy
// for one test and restores it afterwards.
func withOpenAIIncompleteInputCacheReadPercent(t *testing.T, percent int) {
	t.Helper()
	previous := OpenAIIncompleteInputCacheReadPercent()
	SetOpenAIIncompleteInputCacheReadPercent(percent)
	t.Cleanup(func() { SetOpenAIIncompleteInputCacheReadPercent(previous) })
}

// withAnthropicIncompleteInputCacheReadPercent sets the Anthropic-family estimate policy
// for one test and restores it afterwards.
func withAnthropicIncompleteInputCacheReadPercent(t *testing.T, percent int) {
	t.Helper()
	previous := AnthropicIncompleteInputCacheReadPercent()
	SetAnthropicIncompleteInputCacheReadPercent(percent)
	t.Cleanup(func() { SetAnthropicIncompleteInputCacheReadPercent(previous) })
}

// withGeminiIncompleteInputCacheReadPercent sets the Gemini/Antigravity-family estimate policy
// for one test and restores it afterwards.
func withGeminiIncompleteInputCacheReadPercent(t *testing.T, percent int) {
	t.Helper()
	previous := GeminiIncompleteInputCacheReadPercent()
	SetGeminiIncompleteInputCacheReadPercent(percent)
	t.Cleanup(func() { SetGeminiIncompleteInputCacheReadPercent(previous) })
}

// An OpenAI-family estimate bills the whole input at the plain input price by
// default, matching new-api's abnormal-end fallback (issue #456); the share is
// configurable and clamped.
func TestOpenAIIncompleteInputCacheReadPolicy(t *testing.T) {
	require.Zero(t, OpenAIIncompleteInputCacheReadPercent(), "no cache discount is invented by default")
	require.Equal(t, incompleteInputEstimate{Total: 100, CacheRead: 0, Fresh: 100}, splitOpenAIIncompleteInput(100))
	require.Zero(t, openAIIncompleteCacheReadTokens(100))

	withOpenAIIncompleteInputCacheReadPercent(t, 95)
	require.Equal(t, 95, OpenAIIncompleteInputCacheReadPercent())
	require.Equal(t, incompleteInputEstimate{Total: 100, CacheRead: 95, Fresh: 5}, splitOpenAIIncompleteInput(100))
	require.Equal(t, 950, openAIIncompleteCacheReadTokens(1000))

	SetOpenAIIncompleteInputCacheReadPercent(-7)
	require.Equal(t, 0, OpenAIIncompleteInputCacheReadPercent(), "out-of-range values are clamped")
	SetOpenAIIncompleteInputCacheReadPercent(300)
	require.Equal(t, 100, OpenAIIncompleteInputCacheReadPercent(), "out-of-range values are clamped")
	SetOpenAIIncompleteInputCacheReadPercent(openAIIncompleteInputCacheReadPercentDefault)

	// Anthropic and Gemini families also default to 0% (plain input price) and are independently configurable.
	require.Zero(t, AnthropicIncompleteInputCacheReadPercent())
	require.Zero(t, GeminiIncompleteInputCacheReadPercent())
	require.Equal(t, incompleteInputEstimate{Total: 100, CacheRead: 0, Fresh: 100}, splitAnthropicIncompleteInput(100))
	require.Equal(t, incompleteInputEstimate{Total: 100, CacheRead: 0, Fresh: 100}, splitGeminiIncompleteInput(100))

	withAnthropicIncompleteInputCacheReadPercent(t, 80)
	require.Equal(t, incompleteInputEstimate{Total: 100, CacheRead: 80, Fresh: 20}, splitAnthropicIncompleteInput(100))
	require.Zero(t, splitGeminiIncompleteInput(100).CacheRead)

	withGeminiIncompleteInputCacheReadPercent(t, 95)
	require.Equal(t, incompleteInputEstimate{Total: 100, CacheRead: 95, Fresh: 5}, splitGeminiIncompleteInput(100))
	require.Equal(t, 950, geminiIncompleteCacheReadTokens(1000))

	SetAnthropicIncompleteInputCacheReadPercent(-1)
	require.Equal(t, 0, AnthropicIncompleteInputCacheReadPercent())
	SetAnthropicIncompleteInputCacheReadPercent(120)
	require.Equal(t, 100, AnthropicIncompleteInputCacheReadPercent())
	SetGeminiIncompleteInputCacheReadPercent(-5)
	require.Equal(t, 0, GeminiIncompleteInputCacheReadPercent())
	SetGeminiIncompleteInputCacheReadPercent(200)
	require.Equal(t, 100, GeminiIncompleteInputCacheReadPercent())

	// Legacy helper remains fixed at 95% for historical comparison tests.
	require.Equal(t, 95, splitIncompleteInput(100).CacheRead)
}

func TestEstimateRequestInputTokens_CalibratedAndZeroAlloc(t *testing.T) {
	t.Run("responses_mixed_code_cjk_tools", func(t *testing.T) {
		chunk := "func step(x int) int { return x + 1 } // 中文注释 🚀\n"
		largeText := strings.Repeat(chunk, 4000) // ~220 KiB
		body, err := json.Marshal(map[string]any{
			"model":        "gpt-5.4",
			"instructions": "Be concise.\nFollow rules.",
			"input": []any{
				map[string]any{
					"role":    "user",
					"type":    "message",
					"content": []any{map[string]any{"type": "input_text", "text": largeText}},
				},
				map[string]any{
					"type":      "function_call",
					"call_id":   "call_1",
					"name":      "run_step",
					"arguments": `{"n":42}`,
				},
				map[string]any{
					"type":    "function_call_output",
					"call_id": "call_1",
					"output":  `{"ok":true}`,
				},
			},
			"tools": []any{
				map[string]any{
					"type":        "function",
					"name":        "run_step",
					"description": "Execute step",
					"parameters":  map[string]any{"type": "object"},
				},
			},
			"tool_choice": "auto",
		})
		require.NoError(t, err)

		exact, err := EstimateOpenAIResponsesInputTokens(body)
		require.NoError(t, err)
		got, err := estimateIncompleteResponsesInput(body)
		require.NoError(t, err)
		require.Equal(t, got, estimateRequestInputTokensForProtocol(body, incompleteProtocolOpenAIResponses))
		require.InDelta(t, float64(exact), float64(got), float64(exact)*0.20, "fast=%d exact=%d", got, exact)
		require.Zero(t, testing.AllocsPerRun(20, func() {
			if estimateRequestInputTokensForProtocol(body, incompleteProtocolOpenAIResponses) != got {
				t.Fatal("non-deterministic estimate")
			}
		}), "hot-path fast estimator must allocate zero bytes")
	})

	t.Run("anthropic_messages_cjk_and_english", func(t *testing.T) {
		body, err := json.Marshal(map[string]any{
			"model":      "claude-sonnet-4",
			"max_tokens": 64,
			"system":     "You are a precise assistant helping review Go gateway code.",
			"messages": []any{
				map[string]any{"role": "user", "content": strings.Repeat("请检查网关计费和流式断开处理逻辑，确保不会重复扣费。 ", 400)},
			},
		})
		require.NoError(t, err)

		exact, err := EstimateAnthropicCountTokens(body)
		require.NoError(t, err)
		got := estimateRequestInputTokensForProtocol(body, incompleteProtocolAnthropic)
		require.InDelta(t, float64(exact), float64(got), float64(exact)*0.25, "fast=%d exact=%d", got, exact)
		require.Zero(t, testing.AllocsPerRun(20, func() {
			if estimateRequestInputTokensForProtocol(body, incompleteProtocolAnthropic) != got {
				t.Fatal("non-deterministic estimate")
			}
		}))
	})

	t.Run("smuggled_empty_foreign_shape_never_zeros_real_shape", func(t *testing.T) {
		body := []byte(`{"model":"claude-sonnet-4","contents":[],"messages":[{"role":"user","content":"` + strings.Repeat("hello world ", 100) + `"}]}`)
		require.Greater(t, estimateRequestInputTokensForProtocol(body, incompleteProtocolAuto), 150)
	})

	t.Run("anthropic_tool_use_counts_input_keys_and_scalars", func(t *testing.T) {
		emptyInput := []byte(`{"model":"claude-sonnet-4","messages":[{"role":"assistant","content":[{"type":"tool_use","id":"tu_1","name":"query_orders","input":{}}]}]}`)
		richInput := []byte(`{"model":"claude-sonnet-4","messages":[{"role":"assistant","content":[{"type":"tool_use","id":"tu_1","name":"query_orders","input":{"limit":123456789,"status":"processing","include_archived":true}}]}]}`)
		require.Greater(t, estimateRequestInputTokensForProtocol(richInput, incompleteProtocolAnthropic), estimateRequestInputTokensForProtocol(emptyInput, incompleteProtocolAnthropic)+8)
	})

	t.Run("large_16MiB_cap_hit_bills_bounded_fallback_and_counts", func(t *testing.T) {
		// Audit C2 (reversing PR #980 zero-on-cap-hit regression): accepted/forwarded
		// requests whose fast input estimate hits the 2M cap must still log Warn and
		// increment gateway.input_estimate_hit_cap, but bill a safe bounded fallback
		// (model max input limit or 200k default) instead of returning 0 (free-ride).
		for _, tc := range []struct {
			name string
			body []byte
		}{
			{
				name: "16MiB_plain_string_input",
				body: []byte(`{"model":"gpt-5.4","stream":true,"input":"` + strings.Repeat("token ", 2_800_000) + `"}`),
			},
			{
				name: "16MiB_escaped_code_items",
				body: []byte(`{"model":"gpt-5.4","stream":true,"input":[{"role":"user","content":[{"type":"input_text","text":"` + strings.Repeat(`func step(x int) int { return x + 1 }\n`, 430_000) + `"}]}]}`),
			},
			{
				name: "16MiB_anthropic_messages",
				body: []byte(`{"model":"claude-sonnet-4","stream":true,"max_tokens":64,"messages":[{"role":"user","content":"` + strings.Repeat("reasoning-and-context ", 800_000) + `"}]}`),
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				require.Greater(t, len(tc.body), 15<<20)
				before := GatewayInputEstimateHitCapTotal()
				got := estimateRequestInputTokensForProtocol(tc.body, incompleteProtocolAuto)
				require.Equal(t, defaultIncompleteInputCapFallback, got, "hitting hard cap must bill bounded fallback instead of returning 0")
				require.Equal(t, before+1, GatewayInputEstimateHitCapTotal())
			})
		}
	})

	t.Run("transition_and_run_calibration_vs_o200k", func(t *testing.T) {
		mkResponses := func(text string) []byte {
			b, err := json.Marshal(map[string]any{
				"model": "gpt-5.4",
				"input": []any{
					map[string]any{
						"role":    "user",
						"type":    "message",
						"content": []any{map[string]any{"type": "input_text", "text": text}},
					},
				},
			})
			require.NoError(t, err)
			return b
		}

		// 1. Git diff with 60-char separator lines (previously overestimated by +87%).
		var diffSB strings.Builder
		for i := 0; i < 80; i++ {
			_, _ = diffSB.WriteString("@@ -100,7 +100,9 @@ func (c *fastTokenCounter) observeJSONString(b []byte, start, end int) {\n")
			_, _ = diffSB.WriteString("     // ------------------------------------------------------------\n")
			_, _ = diffSB.WriteString("     // ============================================================\n")
			_, _ = diffSB.WriteString("-    weight += fastByteClassWeight[cls]\n")
			_, _ = diffSB.WriteString("+    if st >= fastStateJoin && ch == prevByte {\n")
			_, _ = diffSB.WriteString("+        weight += int64(fastRepeatWeight[st])\n")
			_, _ = diffSB.WriteString("+    }\n")
		}

		// 2. Vue/Tailwind + TS code with kebab-case classes and camelCase identifiers (previously +21%).
		vueTS := strings.Repeat(
			`<div class="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-default bg-elevated/60 px-4 py-3 text-highlighted">`+"\n"+
				`  const billingLoadGeneration = handleLedgerOrderPageChange(orderPagination.page_size, selectedOrdersMap[item.id])`+"\n"+
				`</div>`+"\n", 120,
		)

		// 3. Markdown table with CJK text and prices/numbers (previously underestimated by -26%).
		var mdTableSB strings.Builder
		_, _ = mdTableSB.WriteString("| 模型 | 输入价 | 输出价 | 缓存读 | 备注 |\n| --- | --- | --- | --- | --- |\n")
		for i := 0; i < 120; i++ {
			_, _ = mdTableSB.WriteString("| `gpt-6.2-sol-01` | $2.00 | $10.00 | $0.10 | 流式按量计费，支持长上下文缓存命中率 95% |\n")
		}

		// 4. Heavily indented nested JSON tool output.
		nestedItems := make([]map[string]any, 0, 80)
		for i := 0; i < 80; i++ {
			nestedItems = append(nestedItems, map[string]any{
				"id":      544748000 + i,
				"status":  "COMPLETED",
				"model":   "gpt-6.2-sol",
				"path":    "backend/internal/service/incomplete_request_usage.go",
				"message": "func handleRequest(ctx context.Context, req *Request) (int, error) { return 0, nil }",
				"metrics": map[string]any{"input_tokens": 128896, "output_tokens": 256, "duration_ms": 1108},
			})
		}
		nestedJSON, err := json.MarshalIndent(nestedItems, "", "  ")
		require.NoError(t, err)

		for _, tc := range []struct {
			name   string
			body   []byte
			maxRel float64
		}{
			{"git_diff_separators", mkResponses(diffSB.String()), 0.12},
			{"vue_tailwind_ts", mkResponses(vueTS), 0.12},
			{"md_table_cjk_numbers", mkResponses(mdTableSB.String()), 0.15},
			{"nested_json_indented", mkResponses(string(nestedJSON)), 0.12},
		} {
			t.Run(tc.name, func(t *testing.T) {
				exact, err := EstimateOpenAIResponsesInputTokens(tc.body)
				require.NoError(t, err)
				got := estimateRequestInputTokensForProtocol(tc.body, incompleteProtocolOpenAIResponses)
				require.InDelta(t, float64(exact), float64(got), float64(exact)*tc.maxRel, "fast=%d exact=%d", got, exact)
				require.Zero(t, testing.AllocsPerRun(20, func() {
					if estimateRequestInputTokensForProtocol(tc.body, incompleteProtocolOpenAIResponses) != got {
						t.Fatal("non-deterministic estimate")
					}
				}))
			})
		}
	})

	t.Run("invalid_json_or_missing_model_errors", func(t *testing.T) {
		badJSON := append([]byte(`{"model":"gpt-5.4","input":"`+strings.Repeat("a ", 300_000)), []byte(`"`)...)
		_, err := estimateIncompleteResponsesInput(badJSON)
		require.Error(t, err)

		noModel := []byte(`{"input":"` + strings.Repeat("hello ", 100_000) + `"}`)
		_, err = estimateIncompleteResponsesInput(noModel)
		require.Error(t, err)

		// Leading UTF-8 BOM + trailing whitespace must still parse cleanly.
		withBOM := append(append([]byte(nil), utf8BOM...), bytes.Repeat([]byte(" "), 16)...)
		withBOM = append(withBOM, []byte(`{"model":"gpt-5.4","input":"hello world"}   `)...)
		require.Greater(t, estimateRequestInputTokensForProtocol(withBOM, incompleteProtocolOpenAIResponses), 0)
	})
}

func BenchmarkEstimateRequestInputTokens_256KiB(b *testing.B) {
	chunk := "func step(x int) int { return x + 1 } // 中文注释\n"
	body, err := json.Marshal(map[string]any{
		"model":        "gpt-5.4",
		"instructions": "Be concise.",
		"input": []any{
			map[string]any{
				"role":    "user",
				"type":    "message",
				"content": []any{map[string]any{"type": "input_text", "text": strings.Repeat(chunk, 4500)}},
			},
		},
	})
	require.NoError(b, err)

	b.ReportAllocs()
	b.SetBytes(int64(len(body)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if estimateRequestInputTokensForProtocol(body, incompleteProtocolOpenAIResponses) <= 0 {
			b.Fatal("expected positive estimate")
		}
	}
}

// referenceObserveJSONString is a straightforward readable implementation of the
// 2-state transition + repeat-run + inline-blob estimator used to prove 100%
// bit-for-bit parity with the optimized LUT fast paths.
func referenceObserveJSONString(c *fastTokenCounter, b []byte, start, end int) {
	if c.saturated() || end-start <= 2 || b[start] != '"' || b[end-1] != '"' {
		return
	}
	s := b[start+1 : end-1]
	if len(s) >= opaqueBlobMinRun {
		if payloadStart, ok := matchDataURIBase64Prefix(s); ok {
			if payloadEnd, ok := scanDataURIBase64PayloadEnd(s, payloadStart); ok {
				c.weight += observeShortJSONStringWeight(s[:payloadStart]) + fastWeightOpaqueBlob
				if payloadEnd == len(s) || c.saturated() {
					return
				}
				s = s[payloadEnd:]
			}
		}
	}
	limit := len(s)
	prevState := fastStateNone
	var prevByte byte
	runLen := 0
	segLen := 0
	var runWeight int64
	flushBlob := func() {
		if runLen >= opaqueBlobMinRun {
			c.weight -= runWeight
			c.weight += fastWeightOpaqueBlob
		}
		runLen = 0
		segLen = 0
		runWeight = 0
	}
	stepASCII := func(decoded byte, blobStep int) {
		st := fastASCIIByteState(decoded)
		w := fastASCIIByteStepWeight(prevState, prevByte, decoded, st)
		prevState = st
		prevByte = decoded
		if blobStep > 0 && isOpaqueBlobByte(decoded) {
			c.weight += w
			runLen += blobStep
			segLen++
			runWeight += w
			return
		}
		if runLen > 0 {
			flushBlob()
		}
		c.weight += w
	}

	i := 0
	for i < limit {
		ch := s[i]
		if ch == '\\' {
			if i+1 < limit {
				next := s[i+1]
				if next == '/' {
					stepASCII('/', 2)
					i += 2
					continue
				}
				if runLen > 0 && next == '\\' && i+2 < limit {
					third := s[i+2]
					if third == '/' {
						w1 := fastASCIIByteStepWeight(prevState, prevByte, '\\', fastStatePunct)
						w2 := fastASCIIByteStepWeight(fastStatePunct, '\\', '/', fastStatePunct)
						prevState = fastStatePunct
						prevByte = '/'
						c.weight += w1 + w2
						runWeight += w1 + w2
						runLen++
						segLen++
						i += 3
						continue
					}
					if isWrappedBase64LineLen(segLen) {
						if third == 'r' && i+5 < limit && s[i+3] == '\\' && s[i+4] == '\\' && s[i+5] == 'n' && nextIsBase64After(s, i+6) {
							w1 := fastASCIIByteStepWeight(prevState, prevByte, '\\', fastStatePunct)
							w2 := fastASCIIByteStepWeight(fastStatePunct, '\\', 'r', fastStateLower)
							w3 := fastASCIIByteStepWeight(fastStateLower, 'r', '\\', fastStatePunct)
							w4 := fastASCIIByteStepWeight(fastStatePunct, '\\', 'n', fastStateLower)
							prevState = fastStateLower
							prevByte = 'n'
							c.weight += w1 + w2 + w3 + w4
							runWeight += w1 + w2 + w3 + w4
							segLen = 0
							i += 6
							continue
						}
						if third == 'n' && nextIsBase64After(s, i+3) {
							w1 := fastASCIIByteStepWeight(prevState, prevByte, '\\', fastStatePunct)
							w2 := fastASCIIByteStepWeight(fastStatePunct, '\\', 'n', fastStateLower)
							prevState = fastStateLower
							prevByte = 'n'
							c.weight += w1 + w2
							runWeight += w1 + w2
							segLen = 0
							i += 3
							continue
						}
					}
				}
				if runLen > 0 && isWrappedBase64LineLen(segLen) {
					if next == 'r' && i+3 < limit && s[i+2] == '\\' && s[i+3] == 'n' && nextIsBase64After(s, i+4) {
						w1 := fastASCIIByteStepWeight(prevState, prevByte, '\r', fastStateNewline)
						w2 := fastASCIIByteStepWeight(fastStateNewline, '\r', '\n', fastStateNewline)
						prevState = fastStateNewline
						prevByte = '\n'
						c.weight += w1 + w2
						runWeight += w1 + w2
						segLen = 0
						i += 4
						continue
					}
					if next == 'n' && nextIsBase64After(s, i+2) {
						w := fastASCIIByteStepWeight(prevState, prevByte, '\n', fastStateNewline)
						prevState = fastStateNewline
						prevByte = '\n'
						c.weight += w
						runWeight += w
						segLen = 0
						i += 2
						continue
					}
				}
				if next == 'u' && i+6 <= limit {
					if u, ok := parseFastHex4(s[i+2 : i+6]); ok {
						if u < 0x80 {
							decoded := byte(u)
							if isOpaqueBlobByte(decoded) {
								stepASCII(decoded, 1)
								i += 6
								continue
							}
							stepASCII(decoded, 0)
							i += 6
							if c.weight >= fastMaxWeightCap && runLen == 0 {
								return
							}
							continue
						}
						if runLen > 0 {
							flushBlob()
						}
						if u >= 0xD800 && u <= 0xDBFF && i+12 <= limit && s[i+6] == '\\' && s[i+7] == 'u' {
							if u2, ok2 := parseFastHex4(s[i+8 : i+12]); ok2 && u2 >= 0xDC00 && u2 <= 0xDFFF {
								c.weight += fastWeightUTF8_4
								prevState = fastStateUTF8
								prevByte = 0
								i += 12
								if c.weight >= fastMaxWeightCap && runLen == 0 {
									return
								}
								continue
							}
						}
						if u < 0x800 {
							c.weight += fastWeightUTF8_2
						} else {
							c.weight += fastWeightUTF8_3
						}
						prevState = fastStateUTF8
						prevByte = 0
						i += 6
						if c.weight >= fastMaxWeightCap && runLen == 0 {
							return
						}
						continue
					}
				}
				switch next {
				case 'n':
					stepASCII('\n', 0)
				case 'r':
					stepASCII('\r', 0)
				case 't':
					stepASCII('\t', 0)
				default:
					stepASCII(next, 0)
				}
				i += 2
				if c.weight >= fastMaxWeightCap && runLen == 0 {
					return
				}
				continue
			}
			if runLen > 0 {
				flushBlob()
			}
			i++
			continue
		}
		if ch < 0x80 {
			if runLen > 0 && isWrappedBase64LineLen(segLen) {
				if ch == '\r' && i+1 < limit && s[i+1] == '\n' && nextIsBase64After(s, i+2) {
					w1 := fastASCIIByteStepWeight(prevState, prevByte, '\r', fastStateNewline)
					w2 := fastASCIIByteStepWeight(fastStateNewline, '\r', '\n', fastStateNewline)
					prevState = fastStateNewline
					prevByte = '\n'
					c.weight += w1 + w2
					runWeight += w1 + w2
					segLen = 0
					i += 2
					continue
				}
				if ch == '\n' && nextIsBase64After(s, i+1) {
					w := fastASCIIByteStepWeight(prevState, prevByte, '\n', fastStateNewline)
					prevState = fastStateNewline
					prevByte = '\n'
					c.weight += w
					runWeight += w
					segLen = 0
					i++
					continue
				}
			}
			stepASCII(ch, 1)
			i++
			if c.weight >= fastMaxWeightCap && runLen == 0 {
				return
			}
			continue
		}
		if runLen > 0 {
			flushBlob()
		}
		switch {
		case ch < 0xC0:
			i++
		case ch < 0xE0:
			c.weight += fastWeightUTF8_2
			prevState = fastStateUTF8
			prevByte = 0
			i += 2
		case ch < 0xF0:
			c.weight += fastWeightUTF8_3
			prevState = fastStateUTF8
			prevByte = 0
			i += 3
		default:
			c.weight += fastWeightUTF8_4
			prevState = fastStateUTF8
			prevByte = 0
			i += 4
		}
		if c.weight >= fastMaxWeightCap && runLen == 0 {
			return
		}
	}
	if runLen > 0 {
		flushBlob()
	}
}

func referenceObservePlainBytes(c *fastTokenCounter, p []byte) {
	if c.saturated() || len(p) == 0 {
		return
	}
	prevState := fastStateNone
	var prevByte byte
	for i := 0; i < len(p); {
		ch := p[i]
		switch {
		case ch < 0x80:
			st := fastASCIIByteState(ch)
			c.weight += fastASCIIByteStepWeight(prevState, prevByte, ch, st)
			prevState = st
			prevByte = ch
			i++
		case ch < 0xC0:
			i++
		case ch < 0xE0:
			c.weight += fastWeightUTF8_2
			prevState = fastStateUTF8
			prevByte = 0
			i += 2
		case ch < 0xF0:
			c.weight += fastWeightUTF8_3
			prevState = fastStateUTF8
			prevByte = 0
			i += 3
		default:
			c.weight += fastWeightUTF8_4
			prevState = fastStateUTF8
			prevByte = 0
			i += 4
		}
		if c.weight >= fastMaxWeightCap {
			return
		}
	}
}

func TestObserveJSONString_BitForBitParityWithReference(t *testing.T) {
	check := func(t *testing.T, name string, raw []byte, initWeight int64) {
		t.Helper()
		want := fastTokenCounter{weight: initWeight}
		got := fastTokenCounter{weight: initWeight}
		referenceObserveJSONString(&want, raw, 0, len(raw))
		got.observeJSONString(raw, 0, len(raw))
		require.Equal(t, want.weight, got.weight, "%s weight mismatch (init=%d len=%d)", name, initWeight, len(raw))
		require.Equal(t, want.tokens(), got.tokens(), "%s tokens mismatch (init=%d len=%d)", name, initWeight, len(raw))
	}

	// 1. Every single byte 0..255 in short and long contexts.
	for b := 0; b < 256; b++ {
		rawShort := []byte{'"', byte(b), '"'}
		check(t, "single-byte-short", rawShort, 0)
		rawLong := make([]byte, opaqueBlobMinRun+4)
		rawLong[0] = '"'
		for i := 1; i < len(rawLong)-1; i++ {
			rawLong[i] = byte(b)
		}
		rawLong[len(rawLong)-1] = '"'
		check(t, "single-byte-long", rawLong, 0)
	}

	// 2. Boundary lengths around opaqueBlobMinRun and escape combinations.
	for _, n := range []int{0, 1, 2, 1021, 1022, 1023, 1024, 1025, 1026, 2048} {
		check(t, "alnum-run", []byte(`"`+strings.Repeat("A", n)+`"`), 0)
		check(t, "punct-blob-run", []byte(`"`+strings.Repeat("+/=-", n/4+1)[:n]+`"`), 0)
		check(t, "hex-run", []byte(`"`+strings.Repeat("0123456789abcdef", n/16+1)[:n]+`"`), 0)
		check(t, "space-run", []byte(`"`+strings.Repeat(" \t", n/2+1)[:n]+`"`), 0)
	}

	explicitCases := []string{
		`""`,
		`"hello world"`,
		`"func step(x int) int { return x + 1 } // 中文注释 🚀\n"`,
		`"\n\r\t\"\\\/ \b\f\x"`,
		`"trailing backslash\`,
		`"trailing backslash inside\"`,
		`"trailing lone backslash\"`,
		`"\u0041\u002b\u005c\u000a\u0020\u00e9\u4e2d\uD83D\uDE80\uD83D\uZZZZ\u12"`,
		`"` + strings.Repeat("A", 512) + `\u0041` + strings.Repeat("A", 511) + `"`,
		`"` + strings.Repeat("A", 512) + `\u005c` + strings.Repeat("A", 512) + `"`,
		`"` + strings.Repeat(`ab\/`, 256) + `"`,
		`"` + strings.Repeat(`ab\/`, 255) + `"`,
		`"` + strings.Repeat("A", 1024) + `\` + `"`,
		`"` + strings.Repeat("A", 1024) + `\n` + strings.Repeat("B", 1024) + `"`,
		`"` + strings.Repeat("A", 1024) + `\u000a` + strings.Repeat("B", 1024) + `"`,
		`"` + strings.Repeat("A", 1024) + `\u4e2d` + strings.Repeat("B", 1024) + `"`,
		`"` + strings.Repeat("A", 1024) + `\uD83D\uDE80` + strings.Repeat("B", 1024) + `"`,
		`"` + strings.Repeat("中文", 600) + `"`,
		`"` + strings.Repeat("éΩ", 600) + `"`,
		`"` + strings.Repeat("🚀", 400) + `"`,
		`"` + strings.Repeat(strings.Repeat("AbCd", 19)+`\r\n`, 20) + `"`,
		`"` + strings.Repeat(strings.Repeat("XyZ0", 16)+`\n`, 20) + `"`,
		`"` + strings.Repeat(`ab\\/`, 300) + `"`,
		`"data:image/png;base64,` + strings.Repeat(strings.Repeat("AbCd", 19)+`\r\n`, 20) + `"`,
		string([]byte{'"', 'a', 0x80, 0xBF, 0xC2, 0xE0, 0xF0, '"'}),
	}
	for _, tc := range explicitCases {
		for _, initW := range []int64{0, fastMaxWeightCap - 2000, fastMaxWeightCap - 1, fastMaxWeightCap} {
			check(t, "explicit", []byte(tc), initW)
		}
	}

	// 3. Deterministic pseudo-random corpus of 2,000 mixed strings.
	alphabet := []string{
		"a", "Z", "0", "_", "+", "/", "=", "-", " ", "\t", "\n", "\r", ":", ",", "{", "}", ".",
		`\/`, `\\`, `\n`, `\r`, `\t`, `\"`, `\u0041`, `\u005c`, `\u000a`, `\u00e9`, `\u4e2d`, `\uD83D\uDE80`, `\u12`,
		"中", "é", "🚀", string([]byte{0x80}), string([]byte{0xC3, 0xA9}),
		strings.Repeat("Q", 300),
	}
	rng := rand.New(rand.NewSource(42))
	var sb strings.Builder
	for i := 0; i < 2000; i++ {
		sb.Reset()
		_ = sb.WriteByte('"')
		parts := rng.Intn(40)
		for j := 0; j < parts; j++ {
			_, _ = sb.WriteString(alphabet[rng.Intn(len(alphabet))])
		}
		_ = sb.WriteByte('"')
		raw := []byte(sb.String())
		check(t, "fuzz-string", raw, 0)
		if i < 50 {
			check(t, "fuzz-near-sat", raw, fastMaxWeightCap-int64(rng.Intn(4096)))
		}
	}

	// 4. observePlainBytes parity.
	plainCorpus := [][]byte{
		nil,
		[]byte("1234567890 true false null -3.14e+10"),
		[]byte("中文 🚀 é \\ / + = -"),
		{0x00, 0x20, 0x5c, 0x7f, 0x80, 0xBF, 0xC2, 0xA2, 0xE2, 0x82, 0xAC, 0xF0, 0x9F, 0x9A, 0x80},
	}
	for _, p := range plainCorpus {
		for _, initW := range []int64{0, fastMaxWeightCap - 500, fastMaxWeightCap} {
			want := fastTokenCounter{weight: initW}
			got := fastTokenCounter{weight: initW}
			referenceObservePlainBytes(&want, p)
			got.observePlainBytes(p)
			require.Equal(t, want.weight, got.weight)
			require.Equal(t, want.tokens(), got.tokens())
		}
	}
}

func BenchmarkObserveJSONString_ShortASCII(b *testing.B) {
	samples := [][]byte{
		[]byte(`"gpt-5.4"`),
		[]byte(`"properties"`),
		[]byte(`"The quick brown fox jumps over the lazy dog in a tool description."`),
		[]byte(`"func handleRequest(ctx context.Context, req *Request) error {\n\treturn nil\n}"`),
	}
	var totalBytes int64
	for _, s := range samples {
		totalBytes += int64(len(s))
	}
	b.Run("reference", func(b *testing.B) {
		b.SetBytes(totalBytes)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			var c fastTokenCounter
			for _, s := range samples {
				referenceObserveJSONString(&c, s, 0, len(s))
			}
			if c.weight <= 0 {
				b.Fatal("zero")
			}
		}
	})
	b.Run("optimized", func(b *testing.B) {
		b.SetBytes(totalBytes)
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			var c fastTokenCounter
			for _, s := range samples {
				c.observeJSONString(s, 0, len(s))
			}
			if c.weight <= 0 {
				b.Fatal("zero")
			}
		}
	})
}

func BenchmarkObserveJSONString_Long256KiB(b *testing.B) {
	chunk := `func step(x int) int { return x + 1 } // 中文注释\n`
	raw := []byte(`"` + strings.Repeat(chunk, 4500) + `"`)
	b.Run("reference", func(b *testing.B) {
		b.SetBytes(int64(len(raw)))
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			var c fastTokenCounter
			referenceObserveJSONString(&c, raw, 0, len(raw))
			if c.weight <= 0 {
				b.Fatal("zero")
			}
		}
	})
	b.Run("optimized", func(b *testing.B) {
		b.SetBytes(int64(len(raw)))
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			var c fastTokenCounter
			c.observeJSONString(raw, 0, len(raw))
			if c.weight <= 0 {
				b.Fatal("zero")
			}
		}
	})
}

func makeWrappedBase64(seed int64, rawBytes, lineWidth int, sep string) string {
	raw := make([]byte, rawBytes)
	_, _ = rand.New(rand.NewSource(seed)).Read(raw)
	encoded := base64.StdEncoding.EncodeToString(raw)
	if lineWidth <= 0 || sep == "" {
		return encoded
	}
	var sb strings.Builder
	sb.Grow(len(encoded) + (len(encoded)/lineWidth+1)*len(sep))
	for i := 0; i < len(encoded); i += lineWidth {
		end := i + lineWidth
		if end > len(encoded) {
			end = len(encoded)
		}
		if i > 0 {
			_, _ = sb.WriteString(sep)
		}
		_, _ = sb.WriteString(encoded[i:end])
	}
	return sb.String()
}

func TestEstimateRequestInputTokens_CapHitBillsBoundedFallbackLogsAndCounts(t *testing.T) {
	sink, cleanup := captureStructuredLog(t)
	defer cleanup()

	startTotal := GatewayInputEstimateHitCapTotal()

	// Direct clampIncompleteInputTokensForModels boundaries.
	// Audit C2: hitting >= maxIncompleteInputTokens must NEVER return 0 (which
	// allowed oversized or crafted requests to free-ride 499 / safety-block billing);
	// instead it emits Warn + increments hit-cap metric and returns the safe bounded
	// fallback (model physical max input limit when known, else defaultIncompleteInputCapFallback).
	require.Zero(t, clampIncompleteInputTokensForModels(-10))
	require.Zero(t, clampIncompleteInputTokensForModels(0))
	require.Equal(t, maxIncompleteInputTokens-1, clampIncompleteInputTokensForModels(maxIncompleteInputTokens-1))
	require.Equal(t, startTotal, GatewayInputEstimateHitCapTotal())

	require.Equal(t, defaultIncompleteInputCapFallback, clampIncompleteInputTokensForModels(maxIncompleteInputTokens))
	require.Equal(t, defaultIncompleteInputCapFallback, clampIncompleteInputTokensForModels(12_319_222))
	require.Equal(t, startTotal+2, GatewayInputEstimateHitCapTotal())
	require.Equal(t, startTotal+2, SnapshotIncompleteInputEstimateMetrics().GatewayInputEstimateHitCapTotal)
	require.True(t, sink.ContainsMessageAtLevel("gateway.input_estimate_hit_cap", "warn"))
	require.True(t, sink.ContainsFieldValue("metric", "gateway.input_estimate_hit_cap"))

	// OpenAI Responses cap-hitting body via estimateIncompleteResponsesInput must
	// return bounded fallback AND increment the counter exactly once (no double scan/count).
	oversizedResponses := []byte(`{"model":"gpt-5.4","stream":true,"input":"` + strings.Repeat("token ", 2_800_000) + `"}`)
	before := GatewayInputEstimateHitCapTotal()
	gotResp, err := estimateIncompleteResponsesInput(oversizedResponses)
	require.NoError(t, err)
	require.Equal(t, defaultIncompleteInputCapFallback, gotResp)
	require.Equal(t, before+1, GatewayInputEstimateHitCapTotal(), "estimateIncompleteResponsesInput must not double-count cap hits")

	var openAIUsage OpenAIUsage
	_, _, _, filledOpenAI := fillIncompleteStreamUsageWithCap(&openAIUsage, 0, oversizedResponses, 0, false, 0, false)
	require.Equal(t, defaultIncompleteInputCapFallback, filledOpenAI)
	require.Equal(t, defaultIncompleteInputCapFallback, openAIUsage.InputTokens)
	require.True(t, openAIUsage.CacheReadEstimated)

	// Anthropic / Chat Completions cap-hitting body (also with a smuggled tiny
	// Gemini "contents" field that must NOT mask the cap hit).
	oversizedAnthropic := []byte(`{"model":"claude-sonnet-4","contents":[{"role":"user","parts":[{"text":"hi"}]}],"messages":[{"role":"user","content":"` + strings.Repeat("reasoning-and-context ", 800_000) + `"}]}`)
	before = GatewayInputEstimateHitCapTotal()
	var claudeUsage ClaudeUsage
	_, _, _, filledClaude := fillIncompleteAnthropicUsageWithCap(&claudeUsage, nil, oversizedAnthropic, 0, false, 0)
	require.Equal(t, defaultIncompleteInputCapFallback, filledClaude)
	require.Equal(t, defaultIncompleteInputCapFallback, claudeUsage.InputTokens+claudeUsage.CacheReadInputTokens)
	require.Equal(t, before+1, GatewayInputEstimateHitCapTotal())

	// Gemini cap-hitting body.
	oversizedGemini := []byte(`{"contents":[{"role":"user","parts":[{"text":"` + strings.Repeat("gemini context text ", 450_000) + `"}]}]}`)
	before = GatewayInputEstimateHitCapTotal()
	var geminiUsage ClaudeUsage
	_, _, _, filledGemini := fillIncompleteGeminiUsageWithCapForProtocol(&geminiUsage, 0, oversizedGemini, 0, false, 0, false, incompleteProtocolGemini)
	require.Equal(t, defaultIncompleteInputCapFallback, filledGemini)
	require.Equal(t, defaultIncompleteInputCapFallback, geminiUsage.InputTokens+geminiUsage.CacheReadInputTokens)
	require.Equal(t, before+1, GatewayInputEstimateHitCapTotal())
}

func TestEstimateRequestInputTokens_FixesSchemaDoubleCountAndOpaquePayloads(t *testing.T) {
	t.Run("anthropic_tool_use_input_not_double_counted", func(t *testing.T) {
		codePayload := strings.Repeat("func processOrder(id int64, status string) error { return nil }\n", 1500)
		body, err := json.Marshal(map[string]any{
			"model":      "claude-sonnet-4",
			"max_tokens": 64,
			"messages": []any{
				map[string]any{
					"role": "assistant",
					"content": []any{
						map[string]any{
							"type": "tool_use",
							"id":   "tu_write_1",
							"name": "write_file",
							"input": map[string]any{
								"path":    "backend/internal/service/orders.go",
								"content": codePayload,
								"line":    42,
							},
						},
					},
				},
			},
		})
		require.NoError(t, err)

		exact, err := EstimateAnthropicCountTokens(body)
		require.NoError(t, err)
		got := estimateRequestInputTokensForProtocol(body, incompleteProtocolAnthropic)
		require.InDelta(t, float64(exact), float64(got), float64(exact)*0.25, "tool_use.input must not be 2x double-counted: fast=%d exact=%d", got, exact)
		require.Zero(t, testing.AllocsPerRun(10, func() {
			if estimateRequestInputTokensForProtocol(body, incompleteProtocolAnthropic) != got {
				t.Fatal("non-deterministic")
			}
		}))
	})

	t.Run("wrapped_base64_and_structured_binary_fields_never_hit_cap", func(t *testing.T) {
		// ~4 MiB base64 payload (~2.2M tokens if unfolded as text — previously hit the 2M cap).
		mime76 := makeWrappedBase64(11, 3_000_000, 76, "\r\n")
		pem64 := makeWrappedBase64(12, 3_000_000, 64, "\n")
		urlEncoded := strings.NewReplacer("+", "%2B", "/", "%2F", "=", "%3D").Replace(makeWrappedBase64(13, 3_000_000, 0, ""))
		doubleEscapedSlash := strings.ReplaceAll(makeWrappedBase64(14, 3_000_000, 0, ""), "/", `\/`)

		marshal := func(v any) []byte {
			b, err := json.Marshal(v)
			require.NoError(t, err)
			return b
		}

		cases := map[string][]byte{
			"openai_responses_input_file_mime76": marshal(map[string]any{
				"model": "gpt-5.4",
				"input": []any{map[string]any{
					"role": "user",
					"content": []any{
						map[string]any{"type": "input_text", "text": "summarize this pdf"},
						map[string]any{"type": "input_file", "filename": "report.pdf", "file_data": "data:application/pdf;base64," + mime76},
					},
				}},
			}),
			"openai_chat_input_audio_mime76": marshal(map[string]any{
				"model": "gpt-5.4",
				"messages": []any{map[string]any{
					"role": "user",
					"content": []any{
						map[string]any{"type": "text", "text": "transcribe audio"},
						map[string]any{"type": "input_audio", "input_audio": map[string]any{"data": mime76, "format": "wav"}},
					},
				}},
			}),
			"openai_chat_image_url_mime76": marshal(map[string]any{
				"model": "gpt-5.4",
				"messages": []any{map[string]any{
					"role": "user",
					"content": []any{
						map[string]any{"type": "text", "text": "describe image"},
						map[string]any{"type": "image_url", "image_url": map[string]any{"url": "data:image/png;base64," + mime76}},
					},
				}},
			}),
			"openai_chat_image_url_percent_encoded_escaped_slash": []byte(
				`{"model":"gpt-5.4","messages":[{"role":"user","content":[{"type":"text","text":"look"},{"type":"image_url","image_url":{"url":"data:image\/png;base64,` + urlEncoded + `"}}]}]}`,
			),
			"openai_responses_raw_pem64_tool_output": marshal(map[string]any{
				"model": "gpt-5.4",
				"input": []any{
					map[string]any{"type": "function_call_output", "call_id": "c1", "output": pem64},
				},
			}),
			"openai_responses_double_escaped_json_in_json_arguments": marshal(map[string]any{
				"model": "gpt-5.4",
				"input": []any{
					map[string]any{
						"type":      "function_call",
						"call_id":   "c1",
						"name":      "upload_blob",
						"arguments": `{"blob":"` + doubleEscapedSlash + `"}`,
					},
				},
			}),
			"anthropic_redacted_thinking_and_thought_signature": marshal(map[string]any{
				"model":      "claude-sonnet-4",
				"max_tokens": 64,
				"messages": []any{map[string]any{
					"role": "assistant",
					"content": []any{
						map[string]any{"type": "redacted_thinking", "data": mime76},
						map[string]any{"type": "text", "text": "done", "thoughtSignature": mime76},
					},
				}},
			}),
			"gemini_text_wrapped_data_uri": marshal(map[string]any{
				"contents": []any{map[string]any{
					"role":  "user",
					"parts": []any{map[string]any{"text": "data:image/png;base64," + mime76}},
				}},
			}),
		}

		beforeHits := GatewayInputEstimateHitCapTotal()
		for name, body := range cases {
			t.Run(name, func(t *testing.T) {
				got := estimateRequestInputTokensForProtocol(body, incompleteProtocolAuto)
				require.Greater(t, got, 0, "%s should still count non-blob text/metadata", name)
				require.Less(t, got, 200, "%s must fold opaque binary payload instead of inflating to 2M", name)
			})
		}
		require.Equal(t, beforeHits, GatewayInputEstimateHitCapTotal(), "properly folded binary payloads must not trigger cap hits")
	})

	t.Run("prose_smuggled_under_data_uri_is_still_counted", func(t *testing.T) {
		prose := strings.Repeat("This is normal English prompt text that must never be folded as base64 ", 500)
		body, err := json.Marshal(map[string]any{
			"model": "gpt-5.4",
			"input": "data:text/plain;base64," + prose,
		})
		require.NoError(t, err)
		got := estimateRequestInputTokensForProtocol(body, incompleteProtocolOpenAIResponses)
		require.Greater(t, got, 5000, "natural prose after data:;base64, must not bypass billing")
	})

	t.Run("percent_escape_only_extends_base64_for_valid_base64_bytes", func(t *testing.T) {
		// Valid percent-encoded base64 (+ -> %2B, / -> %2F, = -> %3D) still folds.
		validPctB64 := strings.NewReplacer("+", "%2B", "/", "%2F", "=", "%3D").Replace(makeWrappedBase64(21, 100_000, 0, ""))
		validBody, err := json.Marshal(map[string]any{
			"model": "gpt-5.4",
			"input": "data:image/png;base64," + validPctB64,
		})
		require.NoError(t, err)
		require.Less(t, estimateRequestInputTokensForProtocol(validBody, incompleteProtocolOpenAIResponses), 50)

		// %20-encoded prose under data:;base64, must NEVER be treated as base64.
		pctProse := strings.Repeat("hello%20world%20billing%20must%20count%20every%20token%20", 300)
		pctProseBody, err := json.Marshal(map[string]any{
			"model": "gpt-5.4",
			"input": "data:text/plain;base64," + pctProse,
		})
		require.NoError(t, err)
		require.Greater(t, estimateRequestInputTokensForProtocol(pctProseBody, incompleteProtocolOpenAIResponses), 3000, "%%20 must not extend base64 runs")

		// Valid data URI followed by %20-encoded trailing prose folds only the blob and bills the prose.
		mixedBody, err := json.Marshal(map[string]any{
			"model": "gpt-5.4",
			"input": "data:image/png;base64," + validPctB64 + "%20" + pctProse,
		})
		require.NoError(t, err)
		mixedGot := estimateRequestInputTokensForProtocol(mixedBody, incompleteProtocolOpenAIResponses)
		proseOnlyGot := estimateRequestInputTokensForProtocol(pctProseBody, incompleteProtocolOpenAIResponses)
		require.InDelta(t, float64(proseOnlyGot), float64(mixedGot), 200, "trailing %%20 prose after valid data URI must still be billed: mixed=%d prose=%d", mixedGot, proseOnlyGot)
	})

	t.Run("trailing_prose_after_valid_data_uri_is_always_billed", func(t *testing.T) {
		blobSingle := makeWrappedBase64(31, 150_000, 0, "")      // ~200 KB single-line base64
		blobMIME76 := makeWrappedBase64(32, 150_000, 76, "\r\n") // ~200 KB 76-col wrapped base64
		blobPEM64 := makeWrappedBase64(33, 150_001, 64, "\n")    // ~200 KB 64-col wrapped base64 ending with '='
		prose := strings.Repeat("Please summarize the invoice line items and reconcile total tax amounts carefully. ", 300)
		newlineWords := strings.Repeat("invoice\nsummary\nreconcile\ntotal\n", 400)

		marshalInput := func(val string) []byte {
			b, err := json.Marshal(map[string]any{"model": "gpt-5.4", "input": val})
			require.NoError(t, err)
			return b
		}
		proseBaseline := estimateRequestInputTokensForProtocol(marshalInput(prose), incompleteProtocolOpenAIResponses)
		newlineBaseline := estimateRequestInputTokensForProtocol(marshalInput(newlineWords), incompleteProtocolOpenAIResponses)
		require.Greater(t, proseBaseline, 3000)
		require.Greater(t, newlineBaseline, 1500)

		for _, tc := range []struct {
			name     string
			input    string
			baseline int
		}{
			{"single_line_blob_plus_space_prose", "data:image/png;base64," + blobSingle + " " + prose, proseBaseline},
			{"single_line_blob_plus_newline_prose", "data:image/png;base64," + blobSingle + "\n" + prose, proseBaseline},
			{"mime76_blob_plus_newline_prose", "data:application/pdf;base64," + blobMIME76 + "\n" + prose, proseBaseline},
			{"mime76_blob_plus_blank_line_prose", "data:application/pdf;base64," + blobMIME76 + "\n\n" + prose, proseBaseline},
			{"pem64_padded_blob_plus_newline_prose", "data:image/png;base64," + blobPEM64 + "\n" + prose, proseBaseline},
			{"single_line_blob_plus_newline_short_words", "data:image/png;base64," + blobSingle + "\n" + newlineWords, newlineBaseline},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got := estimateRequestInputTokensForProtocol(marshalInput(tc.input), incompleteProtocolOpenAIResponses)
				require.InDelta(t, float64(tc.baseline), float64(got), 200, "blob must fold while trailing prose stays billed: got=%d baseline=%d", got, tc.baseline)
			})
		}

		// Pure wrapped base64 data URIs (both padded and unpadded) still fold cleanly.
		mimeGot := estimateRequestInputTokensForProtocol(marshalInput("data:application/pdf;base64,"+blobMIME76), incompleteProtocolOpenAIResponses)
		require.Greater(t, mimeGot, 0)
		require.Less(t, mimeGot, 50)
		pemGot := estimateRequestInputTokensForProtocol(marshalInput("data:image/png;base64,"+blobPEM64), incompleteProtocolOpenAIResponses)
		require.Greater(t, pemGot, 0)
		require.Less(t, pemGot, 50)

		// Terminal padding ('=' / '==' / '%3D%3D') on a full 64-char line must end folding
		// immediately so wrapped identifier/prose lines appended after padding are billed.
		// 144_046 raw bytes -> 192_064 base64 chars = 3001 exact 64-char lines ending in "==".
		exactLinePadded := makeWrappedBase64(34, 144_046, 64, "\n")
		require.True(t, strings.HasSuffix(exactLinePadded, "=="))
		exactLinePctPadded := strings.TrimSuffix(exactLinePadded, "==") + "%3D%3D"
		wrappedFollowingLines := strings.Repeat("billing_must_count_every_identifier_after_padding_line\n", 400)
		wrappedFollowingBaseline := estimateRequestInputTokensForProtocol(marshalInput(wrappedFollowingLines), incompleteProtocolOpenAIResponses)
		require.Greater(t, wrappedFollowingBaseline, 3000)

		for _, tc := range []struct {
			name  string
			input string
		}{
			{"literal_padding_followed_by_wrapped_lines", "data:image/png;base64," + exactLinePadded + "\n" + wrappedFollowingLines},
			{"percent_padding_followed_by_wrapped_lines", "data:image/png;base64," + exactLinePctPadded + "\n" + wrappedFollowingLines},
		} {
			t.Run(tc.name, func(t *testing.T) {
				got := estimateRequestInputTokensForProtocol(marshalInput(tc.input), incompleteProtocolOpenAIResponses)
				require.InDelta(t, float64(wrappedFollowingBaseline), float64(got), 200, "lines after terminal base64 padding must stay billed: got=%d baseline=%d", got, wrappedFollowingBaseline)
			})
		}

		// JSON Unicode-escaped \u000d\u000a / \u000D\u000A line wraps must match \r\n identically.
		rawCRLF := []byte(`{"model":"gpt-5.4","input":"data:application/pdf;base64,` + strings.ReplaceAll(blobMIME76, "\r\n", `\r\n`) + `"}`)
		rawUnicodeLower := []byte(`{"model":"gpt-5.4","input":"data:application/pdf;base64,` + strings.ReplaceAll(blobMIME76, "\r\n", `\u000d\u000a`) + `"}`)
		rawUnicodeUpper := []byte(`{"model":"gpt-5.4","input":"data:application/pdf;base64,` + strings.ReplaceAll(blobMIME76, "\r\n", `\u000D\u000A`) + `"}`)
		crlfGot := estimateRequestInputTokensForProtocol(rawCRLF, incompleteProtocolOpenAIResponses)
		require.Greater(t, crlfGot, 0)
		require.Less(t, crlfGot, 50)
		require.Equal(t, crlfGot, estimateRequestInputTokensForProtocol(rawUnicodeLower, incompleteProtocolOpenAIResponses))
		require.Equal(t, crlfGot, estimateRequestInputTokensForProtocol(rawUnicodeUpper, incompleteProtocolOpenAIResponses))
	})
}
