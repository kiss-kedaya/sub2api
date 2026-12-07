//go:build unit

package service

import (
	"bytes"
	"context"
	"encoding/json"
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
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestWave2B_AnthropicFastSSEAndLifecycleParity(t *testing.T) {
	gin.SetMode(gin.TestMode)

	streamPayload := strings.Join([]string{
		`event: message_start`,
		`data: {"type":"message_start","message":{"id":"msg_01Wave2B","type":"message","role":"assistant","model":"claude-sonnet-4-5-mapped","content":[],"usage":{"input_tokens":120,"cache_creation_input_tokens":40,"cache_read_input_tokens":80,"cache_creation":{"ephemeral_5m_input_tokens":30,"ephemeral_1h_input_tokens":10},"output_tokens":1,"speed":"fast"}}}`,
		``,
		`event: ping`,
		`data: {"type":"ping"}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":0,"content_block":{"type":"redacted_thinking","data":"encrypted-opaque-blob"}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":0}`,
		``,
		`event: content_block_start`,
		`data: {"type":"content_block_start","index":1,"content_block":{"type":"text","text":"Hello"}}`,
		``,
		`event: content_block_delta`,
		`data: {"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":" world\n\"quoted\""}}`,
		``,
		`event: content_block_stop`,
		`data: {"type":"content_block_stop","index":1}`,
		``,
		`event: message_delta`,
		`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":42,"server_tool_use":{"web_search_requests":2}}}`,
		``,
		`event: message_stop`,
		`data: {"type":"message_stop"}`,
		``,
		``,
	}, "\n")

	gw := &GatewayService{
		cfg: &config.Config{},
	}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
	observer := beginUpstreamResponseModelObservation(c)

	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": {"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(streamPayload)),
	}
	account := &Account{ID: 99, Platform: PlatformAnthropic, Type: AccountTypeAPIKey}

	res, err := gw.handleStreamingResponse(context.Background(), resp, c, account, time.Now(), "claude-sonnet-4-5-orig", "claude-sonnet-4-5-mapped", false)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.NotNil(t, res.usage)
	require.Equal(t, 120, res.usage.InputTokens)
	require.Equal(t, 42, res.usage.OutputTokens)
	require.Equal(t, 40, res.usage.CacheCreationInputTokens)
	require.Equal(t, 80, res.usage.CacheReadInputTokens)
	require.Equal(t, 30, res.usage.CacheCreation5mTokens)
	require.Equal(t, 10, res.usage.CacheCreation1hTokens)
	require.Equal(t, 2, res.usage.WebSearchRequests)
	require.True(t, res.progress.outputReported)
	require.Greater(t, res.progress.producedTokens(), 0)

	require.Equal(t, "claude-sonnet-4-5-mapped", observer.Model())
	require.Equal(t, "msg_01Wave2B", observer.MessageID())
	require.Equal(t, "fast", observer.ServiceTier())

	body := rec.Body.String()
	require.Contains(t, body, `"model":"claude-sonnet-4-5-orig"`)
	require.Contains(t, body, `"type":"redacted_thinking","data":"encrypted-opaque-blob"`)
	require.Contains(t, body, `"text":" world\n\"quoted\""`)
}

func TestWave2B_AnthropicLifecycleUsagePatchMatchesMapExtractor(t *testing.T) {
	gw := &GatewayService{}
	cases := []string{
		`{"type":"message_start","message":{"id":"msg_1","model":"claude-opus-4-6","usage":{"input_tokens":100,"output_tokens":1,"cache_creation_input_tokens":20,"cache_read_input_tokens":30,"cache_creation":{"ephemeral_5m_input_tokens":15,"ephemeral_1h_input_tokens":5},"server_tool_use":{"web_search_requests":3}}}}`,
		`{"type":"message_start","message":{"id":"msg_2","model":"claude-opus-4-6","usage":{}}}`,
		`{"type":"message_delta","delta":{"stop_reason":"refusal"}}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":0,"output_tokens":55,"cache_read_input_tokens":0}}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":0,"output_tokens":55,"cache_read_input_tokens":1000}}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"input_tokens":"12","output_tokens":"34","cache_creation_input_tokens":-5}}`,
	}

	for _, raw := range cases {
		var m map[string]any
		require.NoError(t, json.Unmarshal([]byte(raw), &m))
		want := gw.extractSSEUsagePatch(m)

		ev, ok := parseAnthropicSSELifecycleEvent([]byte(raw))
		require.True(t, ok, raw)
		got := ev.extractUsagePatch()
		require.Equal(t, want, got, "mismatch for %s", raw)
	}
}

func TestWave2B_OpenAIRawStreamTruncationPrefilterEquivalence(t *testing.T) {
	cases := []struct {
		name    string
		payload string
	}{
		{
			name:    "normal delta null finish and null usage",
			payload: `{"id":"chatcmpl-1","object":"chat.completion.chunk","model":"gpt-5.4","choices":[{"index":0,"delta":{"content":"hello"},"logprobs":null,"finish_reason":null}],"usage":null}`,
		},
		{
			name:    "delta text mentions finish_reason and usage",
			payload: `{"id":"chatcmpl-1","choices":[{"index":0,"delta":{"content":"set \"finish_reason\": \"stop\" and \"usage\": {}"},"finish_reason":null}],"usage":null}`,
		},
		{
			name:    "finish_reason stop",
			payload: `{"id":"chatcmpl-1","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":null}`,
		},
		{
			name:    "multi choice second finished",
			payload: `{"id":"chatcmpl-1","choices":[{"index":0,"finish_reason":null},{"index":1,"finish_reason":"length"}]}`,
		},
		{
			name:    "usage object present",
			payload: `{"id":"chatcmpl-1","choices":[],"usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15}}`,
		},
		{
			name:    "unicode escaped usage key",
			payload: `{"id":"chatcmpl-1","choices":[],"us\u0061ge":{"prompt_tokens":10}}`,
		},
		{
			name:    "unicode escaped finish_reason key",
			payload: `{"id":"chatcmpl-1","choices":[{"index":0,"finish_\u0072eason":"stop"}]}`,
		},
		{
			name:    "empty finish_reason string",
			payload: `{"id":"chatcmpl-1","choices":[{"index":0,"finish_reason":"   "}]}`,
		},
		{
			name:    "malformed null prefix",
			payload: `{"id":"chatcmpl-1","choices":[{"index":0,"finish_reason":nullish}]}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var fastState openAIRawStreamTerminalState
			fastState.ObserveRoot(gjson.Parse(tc.payload), tc.payload)

			var refState openAIRawStreamTerminalState
			root := gjson.Parse(tc.payload)
			refState.sawDataLine = true
			if u := root.Get("usage"); u.Exists() && u.IsObject() {
				refState.sawUsage = true
			}
			if ch := root.Get("choices"); ch.IsArray() {
				ch.ForEach(func(_, item gjson.Result) bool {
					if strings.TrimSpace(item.Get("finish_reason").String()) != "" {
						refState.sawFinishReason = true
						return false
					}
					return true
				})
			}

			require.Equal(t, refState, fastState)
		})
	}
}

func TestWave2B_ObserveOpenAIFrameSkipsNonLifecycleResponsesDeltas(t *testing.T) {
	obs := &upstreamResponseModelObserver{}

	// Delta carrying the word "model" inside text must not declare a model.
	delta := parseOpenAISSEDataFrame([]byte(`{"type":"response.output_text.delta","delta":"the model is gpt-fake","model":"ignored"}`), "")
	obs.ObserveOpenAIFrame(delta)
	require.Empty(t, obs.Model())

	created := parseOpenAISSEDataFrame([]byte(`{"type":"response.created","response":{"id":"resp_1","model":"gpt-5.4","service_tier":"priority"}}`), "")
	obs.ObserveOpenAIFrame(created)
	require.Equal(t, "gpt-5.4", obs.Model())
	require.Empty(t, obs.ServiceTier())

	completed := parseOpenAISSEDataFrame([]byte(`{"type":"response.completed","response":{"id":"resp_1","model":"gpt-5.4","service_tier":"default"}}`), "")
	obs.ObserveOpenAIFrame(completed)
	require.Equal(t, "gpt-5.4", obs.Model())
	require.Equal(t, "default", obs.ServiceTier())
	require.False(t, obs.Conflict())

	// Chat Completions untyped chunk still works.
	ccObs := &upstreamResponseModelObserver{}
	for range 5 {
		frame := parseOpenAISSEDataFrame([]byte(`{"id":"chatcmpl-1","model":"gpt-5.4","service_tier":"priority","choices":[{"index":0,"delta":{"content":"hi"}}]}`), "")
		ccObs.ObserveOpenAIFrame(frame)
	}
	require.Equal(t, "gpt-5.4", ccObs.Model())
	require.Equal(t, "priority", ccObs.ServiceTier())
}

func TestWave2B_KeepaliveWriterConcurrentReadAndSuspendRaceFree(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, rec := newCompactBridgeTestContext(t, true)
	stop := StartOpenAICompactSSEKeepalive(c, 2*time.Millisecond)
	defer stop()

	// Exercise Status/Size/Written/AdjustedWrittenSize from the request goroutine
	// while the background heartbeat goroutine is actively beating.
	for range 15 {
		_ = c.Writer.Status()
		_ = c.Writer.Size()
		_ = c.Writer.Written()
		_ = OpenAICompactKeepaliveAdjustedWrittenSize(c)
		time.Sleep(time.Millisecond)
	}

	// Request-side Write suspends the heartbeat and transitions all read/write
	// paths onto the lock-free stoppedAtomic fast path.
	_, err := c.Writer.Write([]byte("data: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\n"))
	require.NoError(t, err)
	c.Writer.Flush()

	for range 10 {
		require.Equal(t, http.StatusOK, c.Writer.Status())
		require.Greater(t, c.Writer.Size(), 0)
		require.True(t, c.Writer.Written())
		require.Greater(t, OpenAICompactKeepaliveAdjustedWrittenSize(c), 0)
	}

	require.Contains(t, rec.Body.String(), `"delta":"hi"`)
}

func TestWave2B_RequestedModelResponseWriterRetainsPoolBufAfterOversizedFrame(t *testing.T) {
	hdr := http.Header{"Content-Type": {"text/event-stream"}}
	dw := discardGinWriter{header: hdr, status: http.StatusOK}
	w := &requestedModelResponseWriter{
		ResponseWriter: &dw,
		protocol:       "openai",
		model:          "client-model",
		enabled:        func() bool { return true },
	}
	defer w.finish()

	// Oversized split frame > 64 KiB overflows w.pending, then resets cleanly
	// while keeping the underlying pooled 4 KiB buffer for subsequent frames.
	bigPart1 := []byte("event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"model\":\"upstream-model\",\"instructions\":\"" + strings.Repeat("a", 70<<10))
	bigPart2 := []byte("\"}}\n\n")
	_, err := w.Write(bigPart1)
	require.NoError(t, err)
	_, err = w.Write(bigPart2)
	require.NoError(t, err)

	require.NotNil(t, w.pendingPoolBuf, "pooled buffer should be retained after oversized frame reset")
	require.LessOrEqual(t, cap(w.pending), requestedModelPendingRetainCap)

	_, err = w.Write([]byte("data: {\"model\":\"upstream-model\"}\n"))
	require.NoError(t, err)
	_, err = w.Write([]byte("\n"))
	require.NoError(t, err)
	require.LessOrEqual(t, cap(w.pending), requestedModelPendingRetainCap)
}

func TestWave2B_SchedulerSnapshotReadOnlyViewsSharePrewarmedMappingCacheRaceFree(t *testing.T) {
	cache := &decodeCacheProbe{
		hit: true,
		accounts: []*Account{
			{
				ID:          101,
				Platform:    PlatformOpenAI,
				Status:      StatusActive,
				Schedulable: true,
				Credentials: map[string]any{
					"model_mapping": map[string]any{
						"gpt-5.4":      "gpt-5.4",
						"gpt-5.4-mini": "gpt-5.4-mini",
					},
					"base_url": "https://api.openai.com/v1",
				},
				Extra: map[string]any{
					"tier": "standard",
				},
			},
			{
				ID:          102,
				Platform:    PlatformAnthropic,
				Status:      StatusActive,
				Schedulable: true,
				Credentials: map[string]any{
					"model_mapping": map[string]any{
						"claude-sonnet-4-5": "claude-sonnet-4-5",
					},
				},
				Extra: map[string]any{
					"nested": map[string]any{"k": "v"},
				},
			},
		},
	}
	svc := NewSchedulerSnapshotService(cache, nil, nil, nil, nil)

	// Warm decode cache.
	initial, _, err := svc.listSchedulableAccountsForRequest(context.Background(), nil, PlatformOpenAI, false)
	require.NoError(t, err)
	require.Len(t, initial, 2)
	require.NotNil(t, initial[0].modelMappingCache, "modelMappingCache should be pre-warmed before publication")

	var wg sync.WaitGroup
	errCh := make(chan error, 64)
	reportErr := func(e error) {
		select {
		case errCh <- e:
		default:
		}
	}
	// 12 concurrent read-only request-path readers
	for range 12 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 40 {
				accs, _, readErr := svc.listSchedulableAccountsForRequest(context.Background(), nil, PlatformOpenAI, false)
				if readErr != nil {
					reportErr(fmt.Errorf("read-only list failed: %w", readErr))
					return
				}
				if len(accs) != 2 {
					reportErr(fmt.Errorf("expected 2 accounts, got %d", len(accs)))
					return
				}
				for i := range accs {
					m := accs[i].GetModelMapping()
					if len(m) == 0 {
						reportErr(fmt.Errorf("empty model mapping for account %d", accs[i].ID))
						return
					}
					_ = accs[i].IsModelSupported("gpt-5.4")
				}
			}
		}()
	}
	// 4 concurrent exported ListSchedulableAccounts callers that mutate their private clones
	for range 4 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 20 {
				cloned, _, cloneErr := svc.ListSchedulableAccounts(context.Background(), nil, PlatformOpenAI, false)
				if cloneErr != nil {
					reportErr(fmt.Errorf("cloned list failed: %w", cloneErr))
					return
				}
				cloned[0].Credentials["base_url"] = "https://mutated.example"
				cloned[0].Extra["tier"] = "mutated"
			}
		}()
	}
	// 6 concurrent Fable scheduling threshold writers exercising setAccountModelRateLimitSnapshot
	// on read-only snapshot candidates (must copy-on-write without racing with shared Extra maps).
	now := time.Now().UTC()
	for worker := range 6 {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for iter := range 30 {
				accs, _, readErr := svc.listSchedulableAccountsForRequest(context.Background(), nil, PlatformOpenAI, false)
				if readErr != nil {
					reportErr(fmt.Errorf("fable worker %d list failed: %w", id, readErr))
					return
				}
				setAccountModelRateLimitSnapshot(
					&accs[0],
					anthropicFableRateLimitKey,
					now.Add(time.Duration(iter+1)*time.Minute),
					fmt.Sprintf("worker-%d-iter-%d", id, iter),
					now,
				)
				if !accs[0].isRateLimitActiveForKey(anthropicFableRateLimitKey) {
					reportErr(fmt.Errorf("fable worker %d expected rate limit active on local copy", id))
					return
				}
			}
		}(worker)
	}
	wg.Wait()
	close(errCh)
	for workerErr := range errCh {
		require.NoError(t, workerErr)
	}

	after, _, err := svc.listSchedulableAccountsForRequest(context.Background(), nil, PlatformOpenAI, false)
	require.NoError(t, err)
	require.Equal(t, "https://api.openai.com/v1", after[0].Credentials["base_url"])
	require.Equal(t, "standard", after[0].Extra["tier"])
	require.False(t, after[0].isRateLimitActiveForKey(anthropicFableRateLimitKey), "copy-on-write rate limit must not pollute shared snapshot")
}

func TestWave2B_DeriveOpenAIContentSessionHashesExactEquivalence(t *testing.T) {
	chatBody, responsesBody := buildRealisticSessionSeedBodies()
	cases := []struct {
		name   string
		body   []byte
		prefix string
	}{
		{name: "empty", body: nil},
		{name: "empty_obj", body: []byte(`{}`)},
		{name: "model_only", body: []byte(`{"model":"gpt-5.4"}`)},
		{name: "model_trailing_ws", body: []byte(`{"model":"gpt-5.4   \t\n"}`)},
		{name: "input_trailing_unicode_ws", body: []byte("{\"model\":\"gpt-5.4\",\"input\":\"hello world\u00a0\u3000  \"}")},
		{name: "grok_prefix", body: chatBody, prefix: "grok-affinity:v1:grok-4.6:"},
		{name: "realistic_chat", body: chatBody},
		{name: "realistic_responses", body: responsesBody},
		{name: "escaped_and_functions", body: []byte(`{"model":"gpt-5.4","functions":[{"name":"fn","params":{"b":1,"a":2}}],"instructions":"line1\nline2  ","messages":[{"role":"system","content":"sys \"quoted\" "},{"role":"user","content":[{"type":"text","text":"hi\t"}]}]}`)},
		{name: "responses_input_text_item", body: []byte(`{"model":"gpt-5.4","input":[{"role":"developer","content":"dev"},{"type":"input_text","text":"prompt text   "}]}`)},
		{name: "malformed_fallback", body: []byte(`{"model":"gpt-5.4","messages":[{"ro\u006ce":"user","content":"hi"}]}`)},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			seed := deriveOpenAIContentSessionSeed(tc.body)
			var wantCurr, wantLegacy string
			if seed != "" {
				full := seed
				if tc.prefix != "" {
					full = tc.prefix + strings.TrimSpace(seed)
				}
				wantCurr, wantLegacy = deriveOpenAISessionHashes(full)
			}
			gotCurr, gotLegacy := deriveOpenAIContentSessionHashes(tc.body, tc.prefix)
			require.Equal(t, wantCurr, gotCurr)
			require.Equal(t, wantLegacy, gotLegacy)
		})
	}

	// Concurrent safety check under -race.
	var wg sync.WaitGroup
	errCh := make(chan error, 32)
	for range 8 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for range 30 {
				c1, l1 := deriveOpenAIContentSessionHashes(chatBody, "")
				c2, l2 := deriveOpenAIContentSessionHashes(responsesBody, "grok-affinity:v1:grok-4.6:")
				if c1 == "" || l1 == "" || c2 == "" || l2 == "" {
					select {
					case errCh <- fmt.Errorf("empty hash output: c1=%q l1=%q c2=%q l2=%q", c1, l1, c2, l2):
					default:
					}
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for workerErr := range errCh {
		require.NoError(t, workerErr)
	}
}

func TestWave2B_ResponsesStreamOutputItemsMemoryCapAndLargeImageSkip(t *testing.T) {
	t.Run("merges skipped >256KiB images in exact output_index order without duplicating small images", func(t *testing.T) {
		doneItems := newResponsesStreamOutputItems()
		seenImages := make(map[string]struct{})
		var imageOutputs []json.RawMessage

		observeEvent := func(raw []byte) {
			frame := parseOpenAISSEDataFrame(raw, "")
			if img, ok := extractImageGenerationOutputFromSSEFrame(frame, seenImages); ok {
				imageOutputs = append(imageOutputs, img)
			}
			doneItems.ObserveFrame(frame)
		}

		largeB64A := strings.Repeat("A", 300<<10)
		largeB64B := strings.Repeat("B", 300<<10)
		smallB64 := strings.Repeat("C", 16<<10)

		observeEvent([]byte(`{"type":"response.output_item.done","output_index":0,"item":{"id":"ig_large_0","type":"image_generation_call","status":"completed","result":"` + largeB64A + `"}}`))
		observeEvent([]byte(`{"type":"response.output_item.done","output_index":1,"item":{"id":"msg_1","type":"message","status":"completed","content":[{"type":"output_text","text":"caption"}]}}`))
		observeEvent([]byte(`{"type":"response.output_item.done","output_index":2,"item":{"id":"ig_small_2","type":"image_generation_call","status":"completed","result":"` + smallB64 + `"}}`))
		observeEvent([]byte(`{"type":"response.output_item.done","output_index":3,"item":{"id":"ig_large_3","type":"image_generation_call","status":"completed","result":"` + largeB64B + `"}}`))

		require.Equal(t, 4, doneItems.Count(), "distinct output_index count must include skipped large images")
		require.Len(t, doneItems.items, 2, "only non-large-image items (msg_1 and ig_small_2) should be retained in doneItems.items")
		require.Len(t, doneItems.skippedLargeImages, 2)
		require.Less(t, doneItems.totalBytes, 32<<10)

		// Empty terminal output must rebuild all 4 items in exact [0,1,2,3] order with zero duplicates.
		normalized, changed := normalizeResponsesStreamingTerminalOutput(
			[]byte(`{"type":"response.completed","response":{"status":"completed","output":[]}}`),
			nil,
			doneItems,
			imageOutputs,
		)
		require.True(t, changed)
		output := gjson.GetBytes(normalized, "response.output").Array()
		require.Len(t, output, 4)
		require.Equal(t, "ig_large_0", output[0].Get("id").String())
		require.Equal(t, "msg_1", output[1].Get("id").String())
		require.Equal(t, "ig_small_2", output[2].Get("id").String())
		require.Equal(t, "ig_large_3", output[3].Get("id").String())
	})

	t.Run("declines partial doneItems when 2MiB cap drops non-image item and falls back to accumulator", func(t *testing.T) {
		doneItems := newResponsesStreamOutputItems()
		acc := apicompat.NewBufferedResponseAccumulator()

		reasoningDelta := parseOpenAISSEDataFrame([]byte(`{"type":"response.reasoning_summary_text.delta","delta":"thinking step"}`), "")
		observeResponsesStreamOutputFrame(acc, reasoningDelta)
		reasoningDone := parseOpenAISSEDataFrame([]byte(`{"type":"response.output_item.done","output_index":0,"item":{"id":"rs_0","type":"reasoning","summary":[{"type":"summary_text","text":"thinking step"}]}}`), "")
		doneItems.ObserveFrame(reasoningDone)

		hugeArgs := strings.Repeat("x", (2<<20)+1024)
		fnEventRaw := []byte(`{"type":"response.output_item.done","output_index":1,"item":{"id":"fc_1","type":"function_call","call_id":"call_1","name":"write_file","arguments":"` + hugeArgs + `"}}`)
		fnFrame := parseOpenAISSEDataFrame(fnEventRaw, "")
		doneItems.ObserveFrame(fnFrame)
		observeResponsesStreamOutputFrame(acc, fnFrame)

		require.Equal(t, 2, doneItems.Count())
		require.True(t, doneItems.cappedNonImage)
		require.LessOrEqual(t, doneItems.totalBytes, responsesStreamOutputItemsMaxBytes)
		_, ok := doneItems.BuildOutput()
		require.False(t, ok, "BuildOutput must decline partial list when a non-image item was dropped by the 2MiB cap")

		// Empty terminal output must fall back to acc so the >2MiB function_call is preserved alongside reasoning.
		normalized, changed := normalizeResponsesStreamingTerminalOutput(
			[]byte(`{"type":"response.completed","response":{"status":"completed","output":[]}}`),
			acc,
			doneItems,
			nil,
		)
		require.True(t, changed)
		output := gjson.GetBytes(normalized, "response.output").Array()
		require.Len(t, output, 2)
		require.Equal(t, "reasoning", output[0].Get("type").String())
		require.Equal(t, "function_call", output[1].Get("type").String())
		require.Equal(t, "call_1", output[1].Get("call_id").String())
		require.Len(t, output[1].Get("arguments").String(), len(hugeArgs))

		// Complete terminal output carrying both items stays untouched.
		completeTerminal := []byte(`{"type":"response.completed","response":{"status":"completed","output":[{"id":"rs_0"},{"id":"fc_1"}]}}`)
		kept, changed := normalizeResponsesStreamingTerminalOutput(completeTerminal, acc, doneItems, nil)
		require.False(t, changed)
		require.Equal(t, string(completeTerminal), string(kept))
	})

	t.Run("enforces 2MiB per-stream retention cap without downgrading non-empty terminal", func(t *testing.T) {
		doneItems := newResponsesStreamOutputItems()
		chunkText := strings.Repeat("x", 600<<10)
		for i := 0; i < 5; i++ {
			ev := fmt.Sprintf(`{"type":"response.output_item.done","output_index":%d,"item":{"id":"msg_%d","type":"message","content":[{"type":"output_text","text":"%s"}]}}`, i, i, chunkText)
			doneItems.Observe([]byte(ev))
		}
		require.Equal(t, 5, doneItems.Count())
		require.True(t, doneItems.cappedNonImage)
		require.LessOrEqual(t, doneItems.totalBytes, responsesStreamOutputItemsMaxBytes)
		require.Equal(t, 3, len(doneItems.items), "3 x 600KiB fits in 2MiB, 4th and 5th are capped")

		// Terminal carrying 4 items must NOT be downgraded or wiped to [].
		terminal := []byte(`{"type":"response.completed","response":{"status":"completed","output":[{"id":"a"},{"id":"b"},{"id":"c"},{"id":"d"}]}}`)
		normalized, changed := normalizeResponsesStreamingTerminalOutput(terminal, nil, doneItems, nil)
		require.False(t, changed)
		require.Equal(t, string(terminal), string(normalized))
	})
}

func TestWave2B_AnthropicLifecycleDuplicateAndCaseSensitiveKeys(t *testing.T) {
	gw := &GatewayService{}
	cases := []struct {
		name string
		raw  string
	}{
		{
			name: "duplicate_output_tokens_overwritten_by_bool",
			raw:  `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":42,"output_tokens":false}}`,
		},
		{
			name: "duplicate_input_tokens_overwritten_by_null",
			raw:  `{"type":"message_start","message":{"id":"msg_1","model":"claude-sonnet-4-5","usage":{"input_tokens":100,"input_tokens":null,"output_tokens":5}}}`,
		},
		{
			name: "duplicate_cache_creation_replaced_not_merged",
			raw:  `{"type":"message_start","message":{"id":"msg_1","model":"claude-sonnet-4-5","usage":{"input_tokens":10,"cache_creation":{"ephemeral_5m_input_tokens":30},"cache_creation":{"ephemeral_1h_input_tokens":10}}}}`,
		},
		{
			name: "case_sensitive_uppercase_does_not_overwrite_lowercase",
			raw:  `{"type":"message_start","message":{"id":"msg_1","model":"claude-sonnet-4-5","usage":{"input_tokens":5,"INPUT_TOKENS":999,"OUTPUT_TOKENS":777}}}`,
		},
		{
			name: "case_sensitive_uppercase_type_ignored",
			raw:  `{"TYPE":"message_start","message":{"id":"msg_1","usage":{"input_tokens":50}}}`,
		},
		{
			name: "case_sensitive_uppercase_only_usage_ignored",
			raw:  `{"type":"message_delta","delta":{"STOP_REASON":"refusal"},"usage":{"OUTPUT_TOKENS":123}}`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var mapEvent map[string]any
			require.NoError(t, json.Unmarshal([]byte(tc.raw), &mapEvent))
			want := gw.extractSSEUsagePatch(mapEvent)

			lifecycle, ok := parseAnthropicSSELifecycleEvent([]byte(tc.raw))
			if !ok {
				// Falling back to map decoder always matches mapEvent.
				return
			}
			got := lifecycle.extractUsagePatch()
			require.Equal(t, want, got, "typed lifecycle patch must match map[string]any decoder for %s", tc.raw)
		})
	}
}

func TestWave2B_OpenAIRawStreamTruncationCorruptedFrames(t *testing.T) {
	cases := []string{
		`{"object":"chat.completion.chunk","id":"chatcmpl-1","choices":[{"index":0,"delta":{"content":"hi"},"finish_reason"\"error"}]}`,
		`{"object":"chat.completion.chunk","id":"chatcmpl-1","choices":[{"index":0,"delta":{"content":"hi"},"finish_reason\q":"stop"}]}`,
		`{"object":"chat.completion.chunk","id":"chatcmpl-1","choices":[{"index":0,"delta":{"content":"hi"},"finish_reason"/*c*/:"stop"}]}`,
		`{"object":"chat.completion.chunk","id":"chatcmpl-1","choices":[],"usage"/*c*/:{"prompt_tokens":1}}`,
	}
	for _, raw := range cases {
		var got, want openAIRawStreamTerminalState
		got.ObserveDataLine(raw)
		refObserveDataLine(&want, raw)
		require.Equal(t, want, got, "mismatch on %q", raw)
	}
}

func BenchmarkWave2B_AnthropicSSEStream(b *testing.B) {
	gin.SetMode(gin.TestMode)
	var sb strings.Builder
	_, _ = sb.WriteString("event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_bench\",\"type\":\"message\",\"role\":\"assistant\",\"model\":\"claude-sonnet-4-5\",\"content\":[],\"usage\":{\"input_tokens\":500,\"output_tokens\":1}}}\n\n")
	_, _ = sb.WriteString("event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n")
	for i := range 200 {
		_, _ = fmt.Fprintf(&sb, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"token_%d \"}}\n\n", i)
	}
	_, _ = sb.WriteString("event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}\n\n")
	_, _ = sb.WriteString("event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":200}}\n\n")
	_, _ = sb.WriteString("event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n")
	payload := []byte(sb.String())

	gw := &GatewayService{cfg: &config.Config{}}
	account := &Account{ID: 1, Platform: PlatformAnthropic, Type: AccountTypeAPIKey}
	req := httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		dw := &discardGinWriter{header: make(http.Header, 8), status: http.StatusOK}
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = req
		c.Writer = dw
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(bytes.NewReader(payload)),
		}
		res, err := gw.handleStreamingResponse(context.Background(), resp, c, account, time.Now(), "claude-sonnet-4-5", "claude-sonnet-4-5", false)
		if err != nil || res == nil || res.usage.OutputTokens != 200 {
			b.Fatalf("unexpected result: res=%v err=%v", res, err)
		}
	}
}

func BenchmarkWave2B_UpstreamErrorFrameReader(b *testing.B) {
	var sb strings.Builder
	for i := range 200 {
		_, _ = fmt.Fprintf(&sb, "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"chunk_%d\"}}\n\n", i)
	}
	payload := []byte(sb.String())
	readBuf := make([]byte, 4096)

	b.SetBytes(int64(len(payload)))
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		r := newUpstreamErrorFrameReader(bytes.NewReader(payload), 1<<20)
		for {
			_, err := r.Read(readBuf)
			if err == io.EOF {
				break
			}
			if err != nil {
				b.Fatal(err)
			}
		}
	}
}

func BenchmarkWave2B_OpenAIRawStreamTruncationDelta(b *testing.B) {
	payload := `{"id":"chatcmpl-123","object":"chat.completion.chunk","created":1700000000,"model":"gpt-5.4","choices":[{"index":0,"delta":{"content":"streaming token delta"},"logprobs":null,"finish_reason":null}],"usage":null}`
	root := gjson.Parse(payload)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		var st openAIRawStreamTerminalState
		st.ObserveRoot(root, payload)
	}
}

func BenchmarkWave2B_SchedulerSnapshotReadOnlyVsClone(b *testing.B) {
	accounts := make([]*Account, 50)
	for i := range accounts {
		accounts[i] = &Account{
			ID:       int64(i + 1),
			Platform: PlatformOpenAI,
			Status:   StatusActive,
			Credentials: map[string]any{
				"base_url": "https://api.openai.com/v1",
				"model_mapping": map[string]any{
					"gpt-5.4":      "gpt-5.4",
					"gpt-5.4-mini": "gpt-5.4-mini",
					"gpt-6.1-sol":  "gpt-6.1-sol",
				},
			},
			Extra: map[string]any{
				"limits": map[string]any{"rpm": float64(500), "tpm": float64(100000)},
				"tier":   "priority",
			},
		}
	}
	prepared := prepareDecodedSnapshotAccounts(accounts)

	b.Run("ReadOnlyView_50Accounts", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			views := derefAccountsReadOnly(prepared)
			for i := range views {
				_ = views[i].GetModelMapping()
			}
		}
	})

	b.Run("DeepClone_50Accounts", func(b *testing.B) {
		b.ReportAllocs()
		for range b.N {
			cloned := derefAccounts(prepared)
			for i := range cloned {
				_ = cloned[i].GetModelMapping()
			}
		}
	})
}

func BenchmarkWave2B_DeriveOpenAIContentSessionHashes(b *testing.B) {
	chatBody, responsesBody := buildRealisticSessionSeedBodies()
	_ = deriveOpenAIContentSessionSeed(chatBody)
	_ = deriveOpenAIContentSessionSeed(responsesBody)

	for _, tc := range []struct {
		name string
		body []byte
	}{
		{"ChatCompletions_110KB", chatBody},
		{"Responses_110KB", responsesBody},
	} {
		b.Run(tc.name+"/streaming_hash", func(b *testing.B) {
			b.SetBytes(int64(len(tc.body)))
			b.ReportAllocs()
			for range b.N {
				c, l := deriveOpenAIContentSessionHashes(tc.body, "")
				if c == "" || l == "" {
					b.Fatal("empty hash")
				}
			}
		})
		b.Run(tc.name+"/legacy_string_then_hash", func(b *testing.B) {
			b.SetBytes(int64(len(tc.body)))
			b.ReportAllocs()
			for range b.N {
				seed := deriveOpenAIContentSessionSeed(tc.body)
				c, l := deriveOpenAISessionHashes(seed)
				if c == "" || l == "" {
					b.Fatal("empty hash")
				}
			}
		})
	}
}
