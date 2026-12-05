//go:build unit

package service

import (
	"bytes"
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

	require.Greater(t, estimateRequestInputTokens(responses), 0)
	require.Greater(t, estimateRequestInputTokens(anthropic), 0)
	geminiGot := estimateRequestInputTokens(gemini)
	geminiExact := estimateTokensForText(text)
	require.InDelta(t, float64(geminiExact), float64(geminiGot), float64(geminiExact)*0.25, "gemini fast=%d exact=%d", geminiGot, geminiExact)

	for name, body := range map[string][]byte{
		"empty":         nil,
		"not json":      []byte("not json"),
		"unknown shape": []byte(`{"model":"x","prompt":"` + text + `"}`),
		"empty input":   []byte(`{"model":"x","input":""}`),
	} {
		require.Zero(t, estimateRequestInputTokens(body), name)
	}
}

func TestSplitIncompleteInput_OfARequestEstimate(t *testing.T) {
	body := []byte(`{"model":"gpt-5.4","input":"Summarise this paragraph about gateways and billing in two sentences."}`)
	got := splitIncompleteInput(estimateRequestInputTokens(body))
	require.Greater(t, got.Total, 0)
	require.Equal(t, got.Total*95/100, got.CacheRead)
	require.Equal(t, got.Total, got.CacheRead+got.Fresh)
	require.Equal(t, incompleteInputEstimate{}, splitIncompleteInput(estimateRequestInputTokens([]byte(`{"x":1}`))))
}

// The preauthorization reserve keeps its byte-length floor for shapes the shared
// estimator cannot read, and its raw tiktoken bound for known shapes.
func TestEstimateBalancePreauthorizationInputTokens_KeepsTheByteFallback(t *testing.T) {
	unknown := []byte(`{"model":"x","prompt":"hello there"}`)
	require.Equal(t, len(unknown), estimateBalancePreauthorizationInputTokens(unknown))
	require.Zero(t, estimateBalancePreauthorizationInputTokens(nil))
	known := []byte(`{"model":"gpt-5.4","input":"hello there"}`)
	require.Equal(t, estimateRequestInputTokensRaw(known), estimateBalancePreauthorizationInputTokens(known))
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
		require.Equal(t, got, estimateRequestInputTokens(body))
		require.InDelta(t, float64(exact), float64(got), float64(exact)*0.20, "fast=%d exact=%d", got, exact)
		require.Zero(t, testing.AllocsPerRun(20, func() {
			if estimateRequestInputTokens(body) != got {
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
		got := estimateRequestInputTokens(body)
		require.InDelta(t, float64(exact), float64(got), float64(exact)*0.25, "fast=%d exact=%d", got, exact)
		require.Zero(t, testing.AllocsPerRun(20, func() {
			if estimateRequestInputTokens(body) != got {
				t.Fatal("non-deterministic estimate")
			}
		}))
	})

	t.Run("smuggled_empty_foreign_shape_never_zeros_real_shape", func(t *testing.T) {
		body := []byte(`{"model":"claude-sonnet-4","contents":[],"messages":[{"role":"user","content":"` + strings.Repeat("hello world ", 100) + `"}]}`)
		require.Greater(t, estimateRequestInputTokens(body), 150)
	})

	t.Run("anthropic_tool_use_counts_input_keys_and_scalars", func(t *testing.T) {
		emptyInput := []byte(`{"model":"claude-sonnet-4","messages":[{"role":"assistant","content":[{"type":"tool_use","id":"tu_1","name":"query_orders","input":{}}]}]}`)
		richInput := []byte(`{"model":"claude-sonnet-4","messages":[{"role":"assistant","content":[{"type":"tool_use","id":"tu_1","name":"query_orders","input":{"limit":123456789,"status":"processing","include_archived":true}}]}]}`)
		require.Greater(t, estimateRequestInputTokens(richInput), estimateRequestInputTokens(emptyInput)+8)
	})

	t.Run("large_16MiB_clamped_deterministically", func(t *testing.T) {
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
				require.Equal(t, maxIncompleteInputTokens, estimateRequestInputTokens(tc.body))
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
			diffSB.WriteString("@@ -100,7 +100,9 @@ func (c *fastTokenCounter) observeJSONString(b []byte, start, end int) {\n")
			diffSB.WriteString("     // ------------------------------------------------------------\n")
			diffSB.WriteString("     // ============================================================\n")
			diffSB.WriteString("-    weight += fastByteClassWeight[cls]\n")
			diffSB.WriteString("+    if st >= fastStateJoin && ch == prevByte {\n")
			diffSB.WriteString("+        weight += int64(fastRepeatWeight[st])\n")
			diffSB.WriteString("+    }\n")
		}

		// 2. Vue/Tailwind + TS code with kebab-case classes and camelCase identifiers (previously +21%).
		vueTS := strings.Repeat(
			`<div class="flex flex-wrap items-center justify-between gap-3 rounded-xl border border-default bg-elevated/60 px-4 py-3 text-highlighted">`+"\n"+
				`  const billingLoadGeneration = handleLedgerOrderPageChange(orderPagination.page_size, selectedOrdersMap[item.id])`+"\n"+
				`</div>`+"\n", 120,
		)

		// 3. Markdown table with CJK text and prices/numbers (previously underestimated by -26%).
		var mdTableSB strings.Builder
		mdTableSB.WriteString("| 模型 | 输入价 | 输出价 | 缓存读 | 备注 |\n| --- | --- | --- | --- | --- |\n")
		for i := 0; i < 120; i++ {
			mdTableSB.WriteString("| `gpt-6.2-sol-01` | $2.00 | $10.00 | $0.10 | 流式按量计费，支持长上下文缓存命中率 95% |\n")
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
				got := estimateRequestInputTokens(tc.body)
				require.InDelta(t, float64(exact), float64(got), float64(exact)*tc.maxRel, "fast=%d exact=%d", got, exact)
				require.Zero(t, testing.AllocsPerRun(20, func() {
					if estimateRequestInputTokens(tc.body) != got {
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
		require.Greater(t, estimateRequestInputTokens(withBOM), 0)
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
		if estimateRequestInputTokens(body) <= 0 {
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
	limit := end - 1
	prevState := fastStateNone
	var prevByte byte
	runLen := 0
	var runWeight int64
	flushBlob := func() {
		if runLen >= opaqueBlobMinRun {
			c.weight -= runWeight
			c.weight += fastWeightOpaqueBlob
		}
		runLen = 0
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
			runWeight += w
			return
		}
		if runLen > 0 {
			flushBlob()
		}
		c.weight += w
	}

	i := start + 1
	for i < limit {
		ch := b[i]
		if ch == '\\' {
			if i+1 < limit {
				next := b[i+1]
				if next == '/' {
					stepASCII('/', 2)
					i += 2
					continue
				}
				if next == 'u' && i+6 <= limit {
					if u, ok := parseFastHex4(b[i+2 : i+6]); ok {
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
						if u >= 0xD800 && u <= 0xDBFF && i+12 <= limit && b[i+6] == '\\' && b[i+7] == 'u' {
							if u2, ok2 := parseFastHex4(b[i+8 : i+12]); ok2 && u2 >= 0xDC00 && u2 <= 0xDFFF {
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
