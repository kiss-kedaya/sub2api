//go:build unit

package service

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"
	"weak"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requesttiming"
	"github.com/Wei-Shaw/sub2api/internal/requestcapture"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestOpenAICompactSSEKeepalive_StopAtomicFastPathAndRace(t *testing.T) {
	t.Run("atomic_fast_path_skips_mutex_after_stop", func(t *testing.T) {
		c, rec := newCompactBridgeTestContext(t, true)
		stop := StartOpenAICompactSSEKeepalive(c, time.Hour)
		defer stop()

		v, ok := c.Get(openAICompactSSEKeepaliveKey)
		require.True(t, ok)
		k, ok := v.(*openAICompactSSEKeepalive)
		require.True(t, ok)
		require.False(t, k.stoppedAtomic.Load())

		k.Stop()
		require.True(t, k.stoppedAtomic.Load())

		// Hold k.mu to prove Stop() and writer Write/WriteString/Flush bypass k.mu
		// via stoppedAtomic without blocking.
		k.mu.Lock()
		done := make(chan struct{})
		go func() {
			defer close(done)
			k.Stop()
			_, _ = c.Writer.Write([]byte("a"))
			_, _ = c.Writer.WriteString("b")
			c.Writer.Flush()
		}()
		select {
		case <-done:
		case <-time.After(2 * time.Second):
			k.mu.Unlock()
			t.Fatal("Stop() fast path blocked on k.mu after keepalive was already stopped")
		}
		k.mu.Unlock()
		require.Equal(t, "ab", rec.Body.String())
	})

	t.Run("beat_write_error_sets_stoppedAtomic", func(t *testing.T) {
		c, _ := newCompactBridgeTestContext(t, true)
		k := &openAICompactSSEKeepalive{
			writer: &failingKeepaliveResponseWriter{ResponseWriter: c.Writer},
			stop:   make(chan struct{}),
		}
		require.False(t, k.beat())
		require.True(t, k.stoppedAtomic.Load())
	})

	t.Run("concurrent_stop_and_writes_race_free", func(t *testing.T) {
		c, rec := newCompactBridgeTestContext(t, true)
		stop := StartOpenAICompactSSEKeepalive(c, 2*time.Millisecond)
		defer stop()

		v, ok := c.Get(openAICompactSSEKeepaliveKey)
		require.True(t, ok)
		k, ok := v.(*openAICompactSSEKeepalive)
		require.True(t, ok)

		time.Sleep(10 * time.Millisecond)
		var wg sync.WaitGroup
		for i := 0; i < 8; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for j := 0; j < 200; j++ {
					k.Stop()
				}
			}()
		}
		_, err := c.Writer.Write([]byte("data: ok\n\n"))
		require.NoError(t, err)
		c.Writer.Flush()
		wg.Wait()

		n := rec.Body.Len()
		time.Sleep(15 * time.Millisecond)
		require.Equal(t, n, rec.Body.Len())
	})
}

type failingKeepaliveResponseWriter struct {
	gin.ResponseWriter
}

func (w *failingKeepaliveResponseWriter) Write(_ []byte) (int, error) {
	return 0, errors.New("broken pipe")
}

func TestStreamRawChatCompletions_DirectStreamOutcomeParity(t *testing.T) {
	gin.SetMode(gin.TestMode)

	runRawStream := func(t *testing.T, body string, account *Account, reqBodyLen int, headers http.Header, readErr error) (*mockStreamOutcomeReporter, requesttiming.Snapshot, string, *OpenAIForwardResult, error) {
		t.Helper()
		collector := requesttiming.New(time.Now(), 0)
		var snap requesttiming.Snapshot
		collector.WhenFinished(func(s requesttiming.Snapshot) { snap = s })

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		req = req.WithContext(requesttiming.With(req.Context(), collector))
		c.Request = req

		rep := &mockStreamOutcomeReporter{}
		SetStreamOutcomeReporter(c, rep)

		var reader io.Reader = strings.NewReader(body)
		if readErr != nil {
			reader = io.MultiReader(reader, errReader{err: readErr})
		}
		hdr := http.Header{"Content-Type": []string{"text/event-stream"}}
		for k, vals := range headers {
			hdr[k] = append([]string(nil), vals...)
		}
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     hdr,
			Body:       io.NopCloser(reader),
		}
		svc := &OpenAIGatewayService{
			cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
		}
		if account == nil {
			account = &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
		}
		res, err := svc.streamRawChatCompletions(c, resp, account, "gpt-4o", "gpt-4o", "gpt-4o", nil, nil, time.Now(), reqBodyLen)
		collector.Finish(rec.Code, false)
		return rep, snap, rec.Body.String(), res, err
	}

	// Parity suite: direct reporter output must match OutcomeObserver on the exact wire bytes.
	parityCases := []struct {
		name           string
		sse            string
		wantTerminal   string
		wantTextDelta  bool
		wantErr        bool
		requestBodyLen int
	}{
		{
			name: "cc_standard_with_done",
			sse: "data: {\"id\":\"1\",\"model\":\"gpt-4o\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello\"}}]}\n\n" +
				"data: {\"id\":\"1\",\"model\":\"gpt-4o\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
				"data: [DONE]\n\n",
			wantTerminal:  "completed",
			wantTextDelta: false,
		},
		{
			name: "cc_usage_without_done",
			sse: "data: {\"id\":\"1\",\"model\":\"gpt-4o\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hello\"}}]}\n\n" +
				"data: {\"id\":\"1\",\"model\":\"gpt-4o\",\"choices\":[],\"usage\":{\"prompt_tokens\":3,\"completion_tokens\":2,\"total_tokens\":5}}\n\n",
			wantTerminal:  "",
			wantTextDelta: false,
		},
		{
			name: "responses_text_delta_and_completed",
			sse: "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"r1\"}}\n\n" +
				"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\n" +
				"event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"!\"}\n\n" +
				"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"r1\",\"status\":\"completed\",\"usage\":{\"input_tokens\":5,\"output_tokens\":2}}}\n\n" +
				"data: [DONE]\n\n",
			wantTerminal:  "completed",
			wantTextDelta: true,
		},
		{
			name: "responses_empty_text_delta_not_marked",
			sse: "data: {\"type\":\"response.output_text.delta\",\"delta\":\"\"}\n\n" +
				"data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n" +
				"data: [DONE]\n\n",
			wantTerminal:  "completed",
			wantTextDelta: false,
		},
		{
			name: "responses_text_delta_with_failed_status",
			sse: "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\",\"status\":\"failed\"}\n\n" +
				"data: [DONE]\n\n",
			wantTerminal:  "failed",
			wantTextDelta: false,
		},
		{
			name:          "top_level_status_completed_without_done",
			sse:           "data: {\"id\":\"1\",\"status\":\"completed\",\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\n",
			wantTerminal:  "completed",
			wantTextDelta: false,
		},
		{
			name: "top_level_error_object",
			sse: "data: {\"error\":{\"message\":\"upstream boom\"}}\n\n" +
				"data: [DONE]\n\n",
			wantTerminal:  "failed",
			wantTextDelta: false,
		},
		{
			name: "top_level_error_string",
			sse: "data: {\"error\":\"bad upstream\"}\n\n" +
				"data: [DONE]\n\n",
			wantTerminal:  "failed",
			wantTextDelta: false,
		},
		{
			name: "null_empty_error_not_failed",
			sse: "data: {\"error\":null,\"choices\":[{\"delta\":{\"content\":\"ok\"}}]}\n\n" +
				"data: {\"error\":{},\"choices\":[{\"delta\":{\"content\":\"!\"}}]}\n\n" +
				"data: {\"error\":\"\",\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
				"data: [DONE]\n\n",
			wantTerminal:  "completed",
			wantTextDelta: false,
		},
		{
			name: "response_status_canceled",
			sse: "data: {\"response\":{\"status\":\"canceled\"}}\n\n" +
				"data: [DONE]\n\n",
			wantTerminal:  "failed",
			wantTextDelta: false,
		},
		{
			name: "response_error_object",
			sse: "data: {\"response\":{\"error\":{\"code\":\"server_error\"}}}\n\n" +
				"data: [DONE]\n\n",
			wantTerminal:  "failed",
			wantTextDelta: false,
		},
		{
			name:           "refusal_detector_eof_pending_lines_copy_and_direct_outcome",
			requestBodyLen: openAISilentRefusalMinRequestBodyBytes + 1024,
			// Stays buffered in pendingLines until EOF because there is no content/usage/tool/reasoning
			// and finish_reason is empty until [DONE] (not silent refusal because finish_reason != "stop").
			sse: "data: {\"id\":\"p1\",\"model\":\"gpt-4o\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\"}}]}\n\n" +
				"data: {\"id\":\"p2\",\"model\":\"gpt-4o\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"\"}}]}\n\n" +
				"data: [DONE]\n\n",
			wantTerminal:  "completed",
			wantTextDelta: false,
		},
	}

	for _, tc := range parityCases {
		t.Run(tc.name, func(t *testing.T) {
			rep, snap, wire, _, err := runRawStream(t, tc.sse, nil, tc.requestBodyLen, nil, nil)
			if tc.wantErr {
				require.Error(t, err)
			} else {
				require.NoError(t, err)
			}
			require.True(t, rep.enabled, "EnableDirectStreamOutcome must be enabled before writing SSE")
			require.False(t, rep.disabled)

			// Verify parity with OutcomeObserver on the actual wire output.
			obs := requestcapture.NewOutcomeObserver("text/event-stream")
			obs.WriteString(wire)
			obsTerminal := obs.Finish()
			require.Equal(t, obsTerminal, tc.wantTerminal, "oracle mismatch for %s", tc.name)
			require.Equal(t, obs.TextDeltaSeen(), tc.wantTextDelta, "oracle textDelta mismatch for %s", tc.name)

			if tc.wantTerminal == "" {
				require.Empty(t, rep.terminals)
				require.Empty(t, snap.Terminal)
			} else {
				require.Equal(t, []string{tc.wantTerminal}, rep.terminals)
				require.Equal(t, tc.wantTerminal, snap.Terminal)
			}
			if tc.wantTextDelta {
				require.Equal(t, 1, rep.textMarks)
			} else {
				require.Equal(t, 0, rep.textMarks)
			}
			// For EOF pendingLines case, verify earlier buffered lines were NOT overwritten by scanner.Bytes().
			if tc.requestBodyLen >= openAISilentRefusalMinRequestBodyBytes {
				require.Contains(t, wire, `"id":"p1"`)
				require.Contains(t, wire, `"id":"p2"`)
				require.Contains(t, wire, "data: [DONE]")
			}
		})
	}

	t.Run("pre_output_empty_truncation_never_enables_direct_outcome", func(t *testing.T) {
		rep, _, _, _, err := runRawStream(t, "", nil, 0, nil, nil)
		require.Error(t, err)
		require.False(t, rep.enabled, "pre-output failover must not enable direct outcome")
		require.Empty(t, rep.terminals)
	})

	t.Run("pre_output_silent_refusal_never_enables_direct_outcome", func(t *testing.T) {
		sse := "data: {\"id\":\"sr1\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\"}}]}\n\n" +
			"data: {\"id\":\"sr1\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"stop\"}]}\n\n" +
			"data: [DONE]\n\n"
		rep, _, _, _, err := runRawStream(t, sse, nil, openAISilentRefusalMinRequestBodyBytes+1024, nil, nil)
		require.Error(t, err)
		require.False(t, rep.enabled, "silent refusal failover must not enable direct outcome")
		require.Empty(t, rep.terminals)
	})

	t.Run("grok_moderation_refusal_after_output_reports_failed_with_event_line", func(t *testing.T) {
		grokAcc := &Account{ID: 7, Platform: PlatformGrok, Type: AccountTypeAPIKey}
		sse := "data: {\"id\":\"g1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\n\n" +
			"event: response.failed\n" +
			"data: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"status_code\":403,\"code\":\"content_policy_violation\",\"message\":\"I'm sorry, I can't help with that request.\"}}}\n\n"
		rep, snap, wire, _, err := runRawStream(t, sse, grokAcc, 0, nil, nil)
		require.Error(t, err)
		require.Contains(t, err.Error(), grokContentPolicyRejectionPrefix)
		require.True(t, rep.enabled)
		require.Equal(t, []string{"failed"}, rep.terminals)
		require.Equal(t, "failed", snap.Terminal)
		require.Contains(t, wire, "content_policy_violation")
	})

	t.Run("grok_moderation_refusal_after_output_reports_failed_without_event_line", func(t *testing.T) {
		grokAcc := &Account{ID: 7, Platform: PlatformGrok, Type: AccountTypeAPIKey}
		sse := "data: {\"id\":\"g1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\n\n" +
			"data: {\"type\":\"error\",\"error\":{\"status_code\":403,\"code\":\"content_policy_violation\",\"message\":\"I'm sorry, I can't help with that request.\"}}\n\n"
		rep, snap, _, _, err := runRawStream(t, sse, grokAcc, 0, nil, nil)
		require.Error(t, err)
		require.Contains(t, err.Error(), grokContentPolicyRejectionPrefix)
		require.True(t, rep.enabled)
		require.Equal(t, []string{"failed"}, rep.terminals)
		require.Equal(t, "failed", snap.Terminal)
	})

	t.Run("grok_moderation_refusal_before_output_keeps_default_observer", func(t *testing.T) {
		grokAcc := &Account{ID: 7, Platform: PlatformGrok, Type: AccountTypeAPIKey}
		sse := "data: {\"type\":\"error\",\"error\":{\"status_code\":403,\"code\":\"content_policy_violation\",\"message\":\"I'm sorry, I can't help with that request.\"}}\n\n"
		rep, _, _, _, err := runRawStream(t, sse, grokAcc, 0, nil, nil)
		require.Error(t, err)
		require.Contains(t, err.Error(), grokContentPolicyRejectionPrefix)
		require.False(t, rep.enabled)
	})

	t.Run("upstream_wait_limit_after_output_reports_failed", func(t *testing.T) {
		sse := "data: {\"id\":\"w1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\n\n"
		rep, snap, wire, _, err := runRawStream(t, sse, nil, 0, nil, errOpenAIUpstreamWaitLimit)
		require.Error(t, err)
		require.True(t, rep.enabled)
		require.Equal(t, []string{"failed"}, rep.terminals)
		require.Equal(t, "failed", snap.Terminal)
		require.Contains(t, wire, "Upstream did not respond in time")
	})

	t.Run("upstream_wait_limit_before_output_keeps_default_observer", func(t *testing.T) {
		rep, _, _, _, err := runRawStream(t, "", nil, 0, nil, errOpenAIUpstreamWaitLimit)
		require.Error(t, err)
		require.False(t, rep.enabled)
	})
}

type errReader struct {
	err error
}

func (r errReader) Read(_ []byte) (int, error) {
	return 0, r.err
}

func TestStreamRawChatCompletions_ZeroCopyObserverStringsAndMSHBuckets(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var sse strings.Builder
	_, _ = sse.WriteString("data: {\"id\":\"c1\",\"model\":\"gpt-4o-mini\",\"service_tier\":\"default\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"start\"}}]}\n\n")
	// Emit >128 KiB of follow-up deltas so the pooled 64 KiB scanner buffer is overwritten many times.
	padding := strings.Repeat("Z", 1024)
	for i := 0; i < 160; i++ {
		fmt.Fprintf(&sse, "data: {\"id\":\"c1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":%q}}]}\n\n", padding)
	}
	_, _ = sse.WriteString("data: {\"id\":\"c1\",\"choices\":[],\"usage\":{\"prompt_tokens\":100,\"completion_tokens\":20,\"total_tokens\":120}}\n\n")
	_, _ = sse.WriteString("data: [DONE]\n\n")

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	hdr := http.Header{
		"Content-Type":        []string{"text/event-stream"},
		mshCacheWrite5mHeader: []string{"500"},
		mshCacheWrite1hHeader: []string{"100"},
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     hdr,
		Body:       io.NopCloser(strings.NewReader(sse.String())),
	}
	svc := &OpenAIGatewayService{
		cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
	}
	res, err := svc.streamRawChatCompletions(c, resp, &Account{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}, "gpt-4o-mini", "gpt-4o-mini", "gpt-4o-mini", nil, nil, time.Now(), 0)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, "gpt-4o-mini", res.UpstreamResponseModel, "observed model must not alias overwritten scanner buffer")
	require.Equal(t, "default", res.UpstreamResponseServiceTier, "observed service_tier must not alias overwritten scanner buffer")
	require.Equal(t, 500, res.Usage.CacheCreation5mTokens)
	require.Equal(t, 100, res.Usage.CacheCreation1hTokens)
	require.Contains(t, rec.Body.String(), `"ephemeral_5m_input_tokens":500`)
	require.Contains(t, rec.Body.String(), `"ephemeral_1h_input_tokens":100`)
}

func TestBuildToolNameRewriteFromBody_DoesNotRetainBody(t *testing.T) {
	cases := []struct {
		name  string
		tools string
	}{
		{
			name: "dynamic_map_over_threshold",
			tools: `[{"name":"tool_alpha","description":"a"},` +
				`{"name":"tool_beta","description":"b"},` +
				`{"name":"tool_gamma","description":"c"},` +
				`{"name":"tool_delta","description":"d"},` +
				`{"name":"tool_epsilon","description":"e"},` +
				`{"name":"tool_zeta","description":"f"}]`,
		},
		{
			name:  "static_prefix_rewrite",
			tools: `[{"name":"sessions_list","description":"a"},{"name":"session_read","description":"b"}]`,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var rw *ToolNameRewrite
			w := func() weak.Pointer[byte] {
				body := []byte(`{"model":"claude-sonnet-4","messages":[{"role":"user","content":"` + strings.Repeat("x", 2<<20) + `"}],"tools":` + tc.tools + `}`)
				base := uintptr(unsafe.Pointer(unsafe.SliceData(body)))
				end := base + uintptr(len(body))

				rw = buildToolNameRewriteFromBody(body)
				require.NotNil(t, rw)
				require.NotEmpty(t, rw.Forward)
				require.NotEmpty(t, rw.Reverse)
				require.NotEmpty(t, rw.ReverseOrdered)

				checkDetached := func(label, s string) {
					if s == "" {
						return
					}
					p := uintptr(unsafe.Pointer(unsafe.StringData(s)))
					require.False(t, p >= base && p < end, "%s %q must not alias request body", label, s)
				}
				for k, v := range rw.Forward {
					checkDetached("Forward key", k)
					checkDetached("Forward val", v)
				}
				for k, v := range rw.Reverse {
					checkDetached("Reverse key", k)
					checkDetached("Reverse val", v)
				}
				for _, pair := range rw.ReverseOrdered {
					checkDetached("ReverseOrdered[0]", pair[0])
					checkDetached("ReverseOrdered[1]", pair[1])
				}

				// Mutating body in place must not affect any stored rewrite strings.
				snapForward := make(map[string]string, len(rw.Forward))
				for k, v := range rw.Forward {
					snapForward[k] = v
				}
				for i := range body {
					body[i] = '!'
				}
				require.Equal(t, snapForward, rw.Forward)
				return weak.Make(&body[0])
			}()

			requireBodyCollected(t, w, "*ToolNameRewrite must not pin the 2 MiB request body")
			runtime.KeepAlive(rw)
		})
	}
}

func legacyBodyMayContainThinkingPattern(body []byte) bool {
	return bytes.Contains(body, []byte(`"type":"thinking"`)) ||
		bytes.Contains(body, []byte(`"type": "thinking"`)) ||
		bytes.Contains(body, []byte(`"type":"redacted_thinking"`)) ||
		bytes.Contains(body, []byte(`"type": "redacted_thinking"`)) ||
		bytes.Contains(body, []byte(`"thinking":`)) ||
		bytes.Contains(body, []byte(`"thinking" :`))
}

func TestBodyMayContainThinkingPattern_MatchesLegacy(t *testing.T) {
	fixed := []string{
		``,
		`{}`,
		`thinking"`,
		`"thinking"`,
		`"thinking":`,
		`"thinking" :`,
		`"thinking"  :`,
		`"type":"thinking"`,
		`"type": "thinking"`,
		`"type":"redacted_thinking"`,
		`"type": "redacted_thinking"`,
		`{"text":"I was thinking"}`,
		`{"text":"I was thinking","x":1,"thinking":true}`,
		`{"text":"prefix thinking\" middle thinking\"","type": "redacted_thinking"}`,
		`{"type":"redacted_thinking`,
		`{"type":"think"`,
		`"thinking":1`,
		`x"thinking" :`,
	}
	for _, s := range fixed {
		b := []byte(s)
		require.Equal(t, legacyBodyMayContainThinkingPattern(b), bodyMayContainThinkingPattern(b), "input: %q", s)
	}

	rng := rand.New(rand.NewSource(20261129))
	tokens := []string{
		`{`, `}`, `,`, ` `, `:`, `"`, `type`, `thinking`, `redacted_thinking`,
		`thinking"`, `"thinking"`, `"type":`, `"type": `, `hello`, `redacted_`,
	}
	for i := 0; i < 1500; i++ {
		var sb strings.Builder
		n := rng.Intn(20)
		for j := 0; j < n; j++ {
			_, _ = sb.WriteString(tokens[rng.Intn(len(tokens))])
		}
		b := []byte(sb.String())
		require.Equal(t, legacyBodyMayContainThinkingPattern(b), bodyMayContainThinkingPattern(b), "random input %d: %q", i, sb.String())
	}
}

func TestOpenAIRequestBodyHasImageGenerationDeclaration_ZeroCopyAndEscapes(t *testing.T) {
	require.False(t, openAIRequestBodyHasImageGenerationDeclaration(nil))
	require.False(t, openAIRequestBodyHasImageGenerationDeclaration([]byte(`{"model":"gpt-5","input":[{"role":"user","content":"hello"}]}`)))
	require.True(t, openAIRequestBodyHasImageGenerationDeclaration([]byte(`{"tools":[{"type":"image_generation"}]}`)))
	require.True(t, openAIRequestBodyHasImageGenerationDeclaration([]byte(`{"tools":[{"type":"namespace","name":"image_gen"}]}`)))
	require.True(t, openAIRequestBodyHasImageGenerationDeclaration([]byte(`{"input":[{"type":"additional_tools","tools":[{"type":"image_generation"}]}]}`)))
	require.True(t, openAIRequestBodyHasImageGenerationDeclaration([]byte(`{"tool_choice":{"type":"image_generation"}}`)))
	// Unicode-escaped key/value must still be detected accurately.
	require.True(t, openAIRequestBodyHasImageGenerationDeclaration([]byte(`{"tools":[{"type":"\u0069mage_generation"}]}`)))
}

func TestEvictStaleBodyTopSlots_KeepsCurrentAndReleasesStale(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	bodyB := []byte(`{"model":"gpt-5-b","input":"` + strings.Repeat("b", 1<<20) + `"}`)
	var idxB *bodyTopIndex
	weakA := func() weak.Pointer[byte] {
		bodyA := []byte(`{"model":"gpt-5-a","input":"` + strings.Repeat("a", 1<<20) + `"}`)
		require.Equal(t, "gpt-5-a", RequestBodyTop(c, bodyA).Get("model").String())
		topB := RequestBodyTop(c, bodyB)
		require.Equal(t, "gpt-5-b", topB.Get("model").String())
		idxB = topB.idx
		require.NotNil(t, idxB)
		return weak.Make(&bodyA[0])
	}()

	EvictStaleBodyTopSlots(c, bodyB)
	requireBodyCollected(t, weakA, "stale BodyTop slot must be collectible after EvictStaleBodyTopSlots")
	require.Same(t, idxB, RequestBodyTop(c, bodyB).idx, "current BodyTop slot must stay warm without rebuild")
	runtime.KeepAlive(bodyB)
	runtime.KeepAlive(c)
}

type r5WSNonRetainingConn struct {
	eventsCh chan []byte
	closed   atomic.Bool
}

func (c *r5WSNonRetainingConn) WriteJSON(_ context.Context, _ any) error {
	if c.closed.Load() {
		return errOpenAIWSConnClosed
	}
	return nil
}

func (c *r5WSNonRetainingConn) ReadMessage(ctx context.Context) ([]byte, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case msg, ok := <-c.eventsCh:
		if !ok {
			return nil, io.EOF
		}
		return msg, nil
	}
}

func (c *r5WSNonRetainingConn) ReadFrame(ctx context.Context) (coderws.MessageType, []byte, error) {
	payload, err := c.ReadMessage(ctx)
	if err != nil {
		return coderws.MessageText, nil, err
	}
	return coderws.MessageText, payload, nil
}

func (c *r5WSNonRetainingConn) WriteFrame(ctx context.Context, _ coderws.MessageType, payload []byte) error {
	return c.WriteJSON(ctx, payload)
}

func (c *r5WSNonRetainingConn) Ping(_ context.Context) error { return nil }

func (c *r5WSNonRetainingConn) Close() error {
	c.closed.Store(true)
	return nil
}

type r5WSDialer struct {
	conn openAIWSClientConn
}

func (d *r5WSDialer) Dial(_ context.Context, _ string, _ http.Header, _ string) (openAIWSClientConn, int, http.Header, error) {
	return d.conn, http.StatusSwitchingProtocols, http.Header{}, nil
}

func TestForwardOpenAIWSV2_MidStreamBodyReleaseAndDisconnectBilling(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cfg := &config.Config{RunMode: config.RunModeSimple}
	cfg.Security.URLAllowlist.Enabled = false
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.MaxConnsPerAccount = 1
	cfg.Gateway.OpenAIWS.MaxIdlePerAccount = 1
	cfg.Gateway.OpenAIWS.QueueLimitPerConn = 4
	cfg.Gateway.OpenAIWS.DialTimeoutSeconds = 3
	cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 5
	cfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 3

	wsConn := &r5WSNonRetainingConn{eventsCh: make(chan []byte, 4)}
	pool := newOpenAIWSConnPool(cfg)
	pool.setClientDialerForTest(&r5WSDialer{conn: wsConn})

	svc := &OpenAIGatewayService{
		cfg:              cfg,
		httpUpstream:     &httpUpstreamRecorder{},
		cache:            &stubGatewayCache{},
		openaiWSResolver: NewOpenAIWSProtocolResolver(cfg),
		toolCorrector:    NewCodexToolCorrector(),
		openaiWSPool:     pool,
	}
	account := &Account{
		ID:          6101,
		Name:        "ws-v2-release",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Credentials: map[string]any{"api_key": "fixture-ws-key"},
		Extra:       map[string]any{"responses_websockets_v2_enabled": true},
	}

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	nw := newMidStreamNotifyWriter()
	c.Writer = nw
	reqCtx, cancelReq := context.WithCancel(context.Background())
	defer cancelReq()
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(reqCtx)
	c.Request.Header.Set("User-Agent", "unit-test-agent/1.0")

	origCopy := []byte(`{"model":"gpt-5.5","stream":true,"service_tier":"priority","reasoning":{"effort":"high"},"input":"` + strings.Repeat("token-word ", 20000) + `"}`)
	expectedInputToks := estimateRequestInputTokensForProtocol(origCopy, incompleteProtocolOpenAIResponses)
	require.Greater(t, expectedInputToks, 1000)

	var weakBody weak.Pointer[byte]
	var res *OpenAIForwardResult
	var fwdErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		body := append([]byte(nil), origCopy...)
		weakBody = weak.Make(&body[0])
		hookCtx, hook := WithRequestBodyReleaseHook(reqCtx, c, func(_ *Account) {
			body = nil
		})
		defer hook.Clear(c)
		res, fwdErr = svc.Forward(hookCtx, c, account, body)
		body = nil
	}()

	wsConn.eventsCh <- []byte(`{"type":"response.output_text.delta","delta":"partial ws output"}`)
	waitForMidStreamOutput(t, nw, "partial ws output")

	// Prove WS request body & decoded map are collectible mid-turn while WS is still open.
	requireBodyCollected(t, weakBody, "forwardOpenAIWSV2 must release request body on first downstream output")

	// Simulate client disconnect after release; billing must still receive the precomputed input estimate and extracted scalars.
	cancelReq()
	<-done
	require.Error(t, fwdErr)
	require.NotNil(t, res)
	require.True(t, res.ClientDisconnect)
	require.Equal(t, expectedInputToks, res.Usage.InputTokens)
	require.NotNil(t, res.ServiceTier)
	require.Equal(t, "priority", *res.ServiceTier)
	require.NotNil(t, res.ReasoningEffort)
	require.Equal(t, "high", *res.ReasoningEffort)
}

func TestOpenAIPassthrough_ReleasesRejectedFieldRetryBodyOn200UnlessCompactArmed(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("normal_200_releases_retry_body_immediately", func(t *testing.T) {
		pr, pw := io.Pipe()
		defer func() { _ = pw.Close() }()
		pipeReady := make(chan struct{})
		upstream := &midStreamNonRetainingUpstream{
			fn: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				if req != nil && req.Body != nil {
					_, _ = io.Copy(io.Discard, req.Body)
					_ = req.Body.Close()
				}
				close(pipeReady)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       pr,
					Request:    req,
				}, nil
			},
		}

		cfg := &config.Config{RunMode: config.RunModeSimple}
		cfg.Security.URLAllowlist.Enabled = false
		cfg.Security.URLAllowlist.AllowInsecureHTTP = true
		svc := NewOpenAIGatewayService(nil, nil, nil, nil, nil, nil, nil, cfg, nil, nil, NewBillingService(cfg, nil), nil, nil, upstream, &DeferredService{}, nil, nil, nil, nil, nil, nil, nil)
		account := &Account{
			ID:          7101,
			Name:        "oa-pass-retry-release",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Credentials: map[string]any{"api_key": "fixture-key", "base_url": "http://upstream-pass.test"},
			Extra:       map[string]any{"openai_passthrough": true},
		}

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		c.Request.Header.Set("Content-Type", "application/json")

		// Seed a prior rejected-field retry state on c with a 1 MiB body held only
		// by priorState; 200 arrival must clear priorState.initialBody immediately.
		var priorState *openAIResponsesRejectedFieldRetryState
		weakPrior := func() weak.Pointer[byte] {
			prior := []byte(`{"model":"gpt-5","input":"` + strings.Repeat("p", 1<<20) + `"}`)
			priorState = openAIResponsesRejectedFieldRetryStateForRequest(c, prior)
			return weak.Make(&prior[0])
		}()

		done := make(chan error, 1)
		go func() {
			body := []byte(`{"model":"gpt-5","stream":true,"input":"hello"}`)
			_, err := svc.Forward(c.Request.Context(), c, account, body)
			done <- err
		}()

		<-pipeReady
		// Even before any SSE delta arrives (and before TriggerRequestBodyRelease),
		// 200 arrival on a non-compact request releases rejectedFieldRetryState bodies.
		requireBodyCollected(t, weakPrior, "200 passthrough arrival must release rejectedFieldRetryState bodies when compact fallback is not armed")
		runtime.KeepAlive(priorState)

		_, _ = io.WriteString(pw, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"r_ok\",\"status\":\"completed\",\"usage\":{\"input_tokens\":3,\"output_tokens\":1}}}\n\n")
		_ = pw.Close()
		require.NoError(t, <-done)
	})

	t.Run("compact_armed_keeps_retry_body_until_fallback_completes", func(t *testing.T) {
		pr, pw := io.Pipe()
		defer func() { _ = pw.Close() }()
		pipeReady := make(chan struct{})
		upstream := &midStreamNonRetainingUpstream{
			fn: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				if req != nil && req.Body != nil {
					_, _ = io.Copy(io.Discard, req.Body)
					_ = req.Body.Close()
				}
				close(pipeReady)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       pr,
					Request:    req,
				}, nil
			},
		}

		cfg := &config.Config{RunMode: config.RunModeSimple}
		cfg.Security.URLAllowlist.Enabled = false
		cfg.Security.URLAllowlist.AllowInsecureHTTP = true
		svc := NewOpenAIGatewayService(nil, nil, nil, nil, nil, nil, nil, cfg, nil, nil, NewBillingService(cfg, nil), nil, nil, upstream, &DeferredService{}, nil, nil, nil, nil, nil, nil, nil)
		account := &Account{
			ID:          7102,
			Name:        "oa-pass-compact-armed",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Credentials: map[string]any{"api_key": "fixture-key", "base_url": "http://upstream-compact.test"},
			Extra:       map[string]any{"openai_passthrough": true},
		}

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		c.Request.Header.Set("Content-Type", "application/json")
		MarkOpenAINativeCompactionV2(c)

		var priorState *openAIResponsesRejectedFieldRetryState
		weakPrior := func() weak.Pointer[byte] {
			prior := []byte(`{"model":"gpt-5","input":"` + strings.Repeat("c", 1<<20) + `"}`)
			priorState = openAIResponsesRejectedFieldRetryStateForRequest(c, prior)
			return weak.Make(&prior[0])
		}()

		done := make(chan error, 1)
		go func() {
			body := []byte(`{"model":"gpt-5","stream":true,"input":[{"type":"compaction_trigger","text":"compact"}]}`)
			_, err := svc.Forward(c.Request.Context(), c, account, body)
			done <- err
		}()

		<-pipeReady
		time.Sleep(30 * time.Millisecond)
		runtime.GC()
		require.NotNil(t, weakPrior.Value(), "compact-armed passthrough must retain rejectedFieldRetryState body on 200")
		runtime.KeepAlive(priorState)

		_, _ = io.WriteString(pw, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"r_cmp\",\"status\":\"completed\",\"usage\":{\"input_tokens\":3,\"output_tokens\":1}}}\n\n")
		_ = pw.Close()
		require.NoError(t, <-done)
	})
}

func TestOpenAIForward_ReleasesOriginalBodyBeforeTTFBWait(t *testing.T) {
	gin.SetMode(gin.TestMode)

	upstreamEntered := make(chan struct{})
	releaseUpstream := make(chan struct{})
	var capturedModel atomic.Value
	upstream := &midStreamNonRetainingUpstream{
		fn: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
			if req != nil && req.Body != nil {
				b, _ := io.ReadAll(req.Body)
				_ = req.Body.Close()
				capturedModel.Store(string(b[:min(64, len(b))]))
			}
			close(upstreamEntered)
			<-releaseUpstream
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"r_ttfb\",\"status\":\"completed\",\"usage\":{\"input_tokens\":5,\"output_tokens\":1}}}\n\n")),
				Request:    req,
			}, nil
		},
	}

	cfg := &config.Config{RunMode: config.RunModeSimple}
	cfg.Security.URLAllowlist.Enabled = false
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	svc := NewOpenAIGatewayService(nil, nil, nil, nil, nil, nil, nil, cfg, nil, nil, NewBillingService(cfg, nil), nil, nil, upstream, &DeferredService{}, nil, nil, nil, nil, nil, nil, nil)
	account := &Account{
		ID:       7201,
		Name:     "oa-http-ttfb-release",
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":       "fixture-key",
			"base_url":      "http://upstream-ttfb.test",
			"model_mapping": map[string]any{"gpt-5-alias": "gpt-5"},
		},
	}

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Request.Header.Set("Content-Type", "application/json")

	var weakOrig weak.Pointer[byte]
	done := make(chan error, 1)
	go func() {
		// Triggers model rewrite so Forward produces a distinct outbound body while
		// originalBody and stale BodyTop slot previously stayed pinned during TTFB wait.
		_, err := svc.Forward(c.Request.Context(), c, account, func() []byte {
			orig := []byte(`{"model":"gpt-5-alias","stream":true,"input":"` + strings.Repeat("t", 1<<20) + `"}`)
			weakOrig = weak.Make(&orig[0])
			return orig
		}())
		done <- err
	}()

	select {
	case <-upstreamEntered:
	case err := <-done:
		t.Fatalf("Forward exited before upstream TTFB wait: %v", err)
	}
	prefix, _ := capturedModel.Load().(string)
	require.Contains(t, prefix, `"gpt-5"`)
	require.NotContains(t, prefix, `"gpt-5-alias"`)
	// While blocked waiting for upstream response headers (TTFB), the pre-rewrite
	// originalBody (not referenced by caller after passing into Forward) must be collectible!
	requireBodyCollected(t, weakOrig, "pre-rewrite originalBody must be collectible during HTTP TTFB wait")

	close(releaseUpstream)
	require.NoError(t, <-done)
}

func TestNormalizeOpenAIOAuthResponsesCompatibilityBody_UnicodeEscapedMetadataKey(t *testing.T) {
	t.Run("unicode_escaped_key_still_deleted", func(t *testing.T) {
		body := []byte(`{"model":"gpt-5","input":[{"type":"message","role":"user","content":"hi","internal_chat_message_metadata_pass\u0074hrough":{"foo":"bar"}},{"type":"message","role":"user","content":"internal_chat_message_metadata_passthrough","internal_chat_message_metadata_passthrough":true}]}`)
		out, changed, err := normalizeOpenAIOAuthResponsesCompatibilityBody(body)
		require.NoError(t, err)
		require.True(t, changed)
		require.False(t, gjson.GetBytes(out, "input.0.internal_chat_message_metadata_passthrough").Exists())
		require.False(t, gjson.GetBytes(out, "input.1.internal_chat_message_metadata_passthrough").Exists())
		require.Equal(t, "internal_chat_message_metadata_passthrough", gjson.GetBytes(out, "input.1.content").String())
	})

	t.Run("plain_body_without_metadata_fast_path_unchanged", func(t *testing.T) {
		body := []byte(`{"model":"gpt-5","input":[{"type":"message","role":"user","content":"hello"}]}`)
		out, changed, err := normalizeOpenAIOAuthResponsesCompatibilityBody(body)
		require.NoError(t, err)
		require.False(t, changed)
		require.Equal(t, unsafe.SliceData(body), unsafe.SliceData(out))
	})
}

func TestOpenAICompactSSEKeepalive_NilStopIsNoop(t *testing.T) {
	var k *openAICompactSSEKeepalive
	require.NotPanics(t, func() {
		k.Stop()
	})
}

type chunkBoundaryRecorderWriter struct {
	gin.ResponseWriter
	chunks []string
}

func (w *chunkBoundaryRecorderWriter) Write(p []byte) (int, error) {
	w.chunks = append(w.chunks, string(p))
	return w.ResponseWriter.Write(p)
}

func (w *chunkBoundaryRecorderWriter) WriteString(s string) (int, error) {
	w.chunks = append(w.chunks, s)
	return w.ResponseWriter.WriteString(s)
}

type failAfterFirstWriteWriter struct {
	gin.ResponseWriter
	writes int
	failAt int
}

func (w *failAfterFirstWriteWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.writes >= w.failAt {
		return 0, errors.New("client disconnected")
	}
	return w.ResponseWriter.Write(p)
}

func TestStreamRawChatCompletions_OpsFastPathNewlineLargeLineAndFailedRefusalWrite(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("every_write_ends_with_newline_including_over_64k_line", func(t *testing.T) {
		largeContent := strings.Repeat("A", 80*1024)
		sse := fmt.Sprintf("data: {\"id\":\"big1\",\"model\":\"gpt-4o\",\"choices\":[{\"index\":0,\"delta\":{\"content\":%q}}]}\n\n", largeContent) +
			"data: {\"id\":\"big1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"tail\"},\"finish_reason\":\"stop\"}]}\n\n" +
			"data: [DONE]\n\n"

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		cw := &chunkBoundaryRecorderWriter{ResponseWriter: c.Writer}
		c.Writer = cw

		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}
		svc := &OpenAIGatewayService{
			cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
		}
		res, err := svc.streamRawChatCompletions(c, resp, &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}, "gpt-4o", "gpt-4o", "gpt-4o", nil, nil, time.Now(), 0)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.NotEmpty(t, cw.chunks)
		for i, chunk := range cw.chunks {
			require.True(t, strings.HasSuffix(chunk, "\n"), "chunk %d must end with '\\n' for opsCaptureWriter #725 fast path", i)
		}
		require.Contains(t, rec.Body.String(), largeContent)
	})

	t.Run("grok_refusal_failed_write_does_not_mark_direct_failed", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		// Writes: 1=data chunk, 2=blank line, 3=buffered event: response.failed + refusal data (fail here).
		c.Writer = &failAfterFirstWriteWriter{ResponseWriter: c.Writer, failAt: 3}

		rep := &mockStreamOutcomeReporter{}
		SetStreamOutcomeReporter(c, rep)

		sse := "data: {\"id\":\"g1\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"hi\"}}]}\n\n" +
			"event: response.failed\n" +
			"data: {\"type\":\"response.failed\",\"response\":{\"status\":\"failed\",\"error\":{\"status_code\":403,\"code\":\"content_policy_violation\",\"message\":\"I'm sorry, I can't help with that request.\"}}}\n\n"
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(sse)),
		}
		svc := &OpenAIGatewayService{
			cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
		}
		grokAcc := &Account{ID: 7, Platform: PlatformGrok, Type: AccountTypeAPIKey}
		_, err := svc.streamRawChatCompletions(c, resp, grokAcc, "grok-4", "grok-4", "grok-4", nil, nil, time.Now(), 0)
		require.Error(t, err)
		require.True(t, rep.enabled)
		// Matches OutcomeObserver: write #4 returned 0 bytes, so no terminal frame was delivered.
		obs := requestcapture.NewOutcomeObserver("text/event-stream")
		obs.WriteString(rec.Body.String())
		require.Equal(t, obs.Finish(), "")
		require.Empty(t, rep.terminals)
	})

	t.Run("escaped_keys_and_truncated_response_created_parity", func(t *testing.T) {
		cases := []struct {
			name string
			sse  string
		}{
			{name: "escaped_type_failed", sse: "data: {\"\\u0074ype\":\"response.failed\"}\n\ndata: [DONE]\n\n"},
			{name: "escaped_type_and_delta", sse: "data: {\"\\u0074ype\":\"response.output_text.delta\",\"\\u0064elta\":\"hi\"}\n\ndata: {\"type\":\"response.completed\"}\n\n"},
			{name: "escaped_error_key", sse: "data: {\"\\u0065rror\":\"boom\"}\n\ndata: [DONE]\n\n"},
			{name: "escaped_status_completed", sse: "data: {\"\\u0073tatus\":\"completed\"}\n\n"},
			{name: "truncated_response_created", sse: "data: {\"type\":\"response.created\",\"response\":{\"id\":\"r1\"}}\n\n"},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
				rep := &mockStreamOutcomeReporter{}
				SetStreamOutcomeReporter(c, rep)

				resp := &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
					Body:       io.NopCloser(strings.NewReader(tc.sse)),
				}
				svc := &OpenAIGatewayService{
					cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
				}
				_, _ = svc.streamRawChatCompletions(c, resp, &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}, "gpt-4o", "gpt-4o", "gpt-4o", nil, nil, time.Now(), 0)

				obs := requestcapture.NewOutcomeObserver("text/event-stream")
				obs.WriteString(rec.Body.String())
				wantTerm := obs.Finish()
				gotTerm := ""
				if len(rep.terminals) > 0 {
					gotTerm = rep.terminals[len(rep.terminals)-1]
				}
				require.Equal(t, wantTerm, gotTerm)
				require.Equal(t, obs.TextDeltaSeen(), rep.textMarks > 0)
			})
		}
	})
}

func TestNormalizeClaudeOAuthRequestBody_ModelIDDoesNotPinBody(t *testing.T) {
	var returnedModel string
	w := func() weak.Pointer[byte] {
		body := []byte(`{"model":"claude-3-5-sonnet-20241022","max_tokens":1024,"temperature":1,"tools":[],"messages":[{"role":"user","content":"` + strings.Repeat("m", 2<<20) + `"}]}`)
		base := uintptr(unsafe.Pointer(unsafe.SliceData(body)))
		end := base + uintptr(len(body))
		_, returnedModel = normalizeClaudeOAuthRequestBody(body, "claude-3-5-sonnet-20241022", claudeOAuthNormalizeOptions{})
		if returnedModel != "" {
			p := uintptr(unsafe.Pointer(unsafe.StringData(returnedModel)))
			require.False(t, p >= base && p < end, "returned modelID must not alias body")
		}
		return weak.Make(&body[0])
	}()
	requireBodyCollected(t, w, "returned modelID from normalizeClaudeOAuthRequestBody must not pin 2 MiB body")
	runtime.KeepAlive(returnedModel)
}

func TestOpenAIForward_InvalidEncryptedContentRetryAfterClearingReqBody(t *testing.T) {
	gin.SetMode(gin.TestMode)

	var calls atomic.Int32
	var seenBodies [][]byte
	var mu sync.Mutex
	upstream := &midStreamNonRetainingUpstream{
		fn: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
			n := calls.Add(1)
			b, _ := io.ReadAll(req.Body)
			_ = req.Body.Close()
			mu.Lock()
			seenBodies = append(seenBodies, b)
			mu.Unlock()
			if n == 1 {
				return &http.Response{
					StatusCode: http.StatusBadRequest,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"invalid_encrypted_content","type":"invalid_request_error","message":"The encrypted content could not be verified."}}`)),
					Request:    req,
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader("event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"r_enc_ok\",\"status\":\"completed\",\"usage\":{\"input_tokens\":10,\"output_tokens\":2}}}\n\n")),
				Request:    req,
			}, nil
		},
	}

	cfg := &config.Config{RunMode: config.RunModeSimple}
	cfg.Security.URLAllowlist.Enabled = false
	cfg.Security.URLAllowlist.AllowInsecureHTTP = true
	svc := NewOpenAIGatewayService(nil, nil, nil, nil, nil, nil, nil, cfg, nil, nil, NewBillingService(cfg, nil), nil, nil, upstream, &DeferredService{}, nil, nil, nil, nil, nil, nil, nil)
	account := &Account{
		ID:       7211,
		Name:     "oa-http-enc-retry",
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"api_key":       "fixture-key",
			"base_url":      "http://upstream-enc.test",
			"model_mapping": map[string]any{"gpt-5-alias": "gpt-5"},
		},
	}

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Request.Header.Set("Content-Type", "application/json")

	body := []byte(`{"model":"gpt-5-alias","stream":true,"input":[{"type":"reasoning","encrypted_content":"enc_blob_123"},{"type":"message","role":"user","content":"hi"}]}`)
	res, err := svc.Forward(c.Request.Context(), c, account, body)
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Equal(t, int32(2), calls.Load(), "must lazily re-decode via ensureReqBody and retry once")
	require.Len(t, seenBodies, 2)
	require.Contains(t, string(seenBodies[0]), "encrypted_content")
	require.NotContains(t, string(seenBodies[1]), "encrypted_content")
}

func TestOpenAIPassthrough_NonStreaming200RejectedFieldRetryBodyRelease(t *testing.T) {
	gin.SetMode(gin.TestMode)

	runCase := func(t *testing.T, compact bool) {
		pr, pw := io.Pipe()
		defer func() { _ = pw.Close() }()
		pipeReady := make(chan struct{})
		upstream := &midStreamNonRetainingUpstream{
			fn: func(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
				if req != nil && req.Body != nil {
					_, _ = io.Copy(io.Discard, req.Body)
					_ = req.Body.Close()
				}
				close(pipeReady)
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       pr,
					Request:    req,
				}, nil
			},
		}

		cfg := &config.Config{RunMode: config.RunModeSimple}
		cfg.Security.URLAllowlist.Enabled = false
		cfg.Security.URLAllowlist.AllowInsecureHTTP = true
		svc := NewOpenAIGatewayService(nil, nil, nil, nil, nil, nil, nil, cfg, nil, nil, NewBillingService(cfg, nil), nil, nil, upstream, &DeferredService{}, nil, nil, nil, nil, nil, nil, nil)
		account := &Account{
			ID:          7103,
			Name:        "oa-pass-nonstream",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Credentials: map[string]any{"api_key": "fixture-key", "base_url": "http://upstream-pass-ns.test"},
			Extra:       map[string]any{"openai_passthrough": true},
		}

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		c.Request.Header.Set("Content-Type", "application/json")
		if compact {
			MarkOpenAINativeCompactionV2(c)
		}

		var priorState *openAIResponsesRejectedFieldRetryState
		weakPrior := func() weak.Pointer[byte] {
			prior := []byte(`{"model":"gpt-5","input":"` + strings.Repeat("n", 1<<20) + `"}`)
			priorState = openAIResponsesRejectedFieldRetryStateForRequest(c, prior)
			return weak.Make(&prior[0])
		}()

		done := make(chan error, 1)
		go func() {
			body := []byte(`{"model":"gpt-5","stream":false,"input":"hello"}`)
			_, err := svc.Forward(c.Request.Context(), c, account, body)
			done <- err
		}()

		<-pipeReady
		if compact {
			time.Sleep(30 * time.Millisecond)
			runtime.GC()
			require.NotNil(t, weakPrior.Value(), "compact-armed non-streaming 200 must retain retry body")
		} else {
			requireBodyCollected(t, weakPrior, "normal non-streaming 200 must release retry body immediately")
		}
		runtime.KeepAlive(priorState)

		_, _ = io.WriteString(pw, `{"id":"resp_ns","status":"completed","usage":{"input_tokens":4,"output_tokens":2}}`)
		_ = pw.Close()
		require.NoError(t, <-done)
	}

	t.Run("normal_nonstream_200_releases", func(t *testing.T) { runCase(t, false) })
	t.Run("compact_armed_nonstream_200_retains", func(t *testing.T) { runCase(t, true) })
}

func TestForwardOpenAIWSV2_BalanceAbortAfterReleaseAndPreReleaseDisconnect(t *testing.T) {
	gin.SetMode(gin.TestMode)

	newWSSvc := func(wsConn openAIWSClientConn) (*OpenAIGatewayService, *Account) {
		cfg := &config.Config{RunMode: config.RunModeSimple}
		cfg.Security.URLAllowlist.Enabled = false
		cfg.Security.URLAllowlist.AllowInsecureHTTP = true
		cfg.Gateway.OpenAIWS.Enabled = true
		cfg.Gateway.OpenAIWS.APIKeyEnabled = true
		cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
		cfg.Gateway.OpenAIWS.MaxConnsPerAccount = 1
		cfg.Gateway.OpenAIWS.MaxIdlePerAccount = 1
		cfg.Gateway.OpenAIWS.QueueLimitPerConn = 4
		cfg.Gateway.OpenAIWS.DialTimeoutSeconds = 3
		cfg.Gateway.OpenAIWS.ReadTimeoutSeconds = 5
		cfg.Gateway.OpenAIWS.WriteTimeoutSeconds = 3

		pool := newOpenAIWSConnPool(cfg)
		pool.setClientDialerForTest(&r5WSDialer{conn: wsConn})

		svc := &OpenAIGatewayService{
			cfg:              cfg,
			httpUpstream:     &httpUpstreamRecorder{},
			cache:            &stubGatewayCache{},
			openaiWSResolver: NewOpenAIWSProtocolResolver(cfg),
			toolCorrector:    NewCodexToolCorrector(),
			openaiWSPool:     pool,
		}
		account := &Account{
			ID:          6102,
			Name:        "ws-v2-abort-bill",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			Concurrency: 1,
			Credentials: map[string]any{"api_key": "fixture-ws-key"},
			Extra:       map[string]any{"responses_websockets_v2_enabled": true},
		}
		return svc, account
	}

	t.Run("balance_abort_after_release_bills_precomputed_input_and_output", func(t *testing.T) {
		wsConn := &r5WSNonRetainingConn{eventsCh: make(chan []byte, 64)}
		svc, account := newWSSvc(wsConn)

		fixture := newPreauthorizationFixture()
		fixture.wallet.topUp = []LiveBalanceResult{{Outcome: LiveBalanceOutcomeInsufficient, State: LiveBalanceAttemptAuthorized}}
		guard := streamingPreauthorizationGuard(t, fixture)

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		c.Request.Header.Set("User-Agent", "unit-test-agent/1.0")
		baseCtx := ContextWithBalancePreauthorizationGuard(c.Request.Context(), guard)
		c.Request = c.Request.WithContext(baseCtx)

		body := []byte(`{"model":"gpt-5.5","stream":true,"input":"` + strings.Repeat("ws-word ", 4000) + `"}`)
		expectedInputToks := estimateRequestInputTokensForProtocol(body, incompleteProtocolOpenAIResponses)
		require.Greater(t, expectedInputToks, 200)

		// Enqueue enough deltas so first delta triggers body release and later delta crosses the preauth window and aborts.
		chunk := strings.Repeat("output-token ", 32)
		for i := 0; i < 40; i++ {
			wsConn.eventsCh <- []byte(fmt.Sprintf(`{"type":"response.output_text.delta","delta":%q}`, chunk))
		}

		res, err := svc.Forward(baseCtx, c, account, body)
		require.ErrorIs(t, err, ErrBalanceWithholdingFailed)
		require.NotNil(t, res)
		require.Equal(t, expectedInputToks, res.Usage.InputTokens, "balance abort after mid-stream release must bill precomputed input")
		require.Greater(t, res.Usage.OutputTokens, 0, "balance abort after mid-stream release must bill delivered output")
	})

	t.Run("client_disconnect_before_first_output_bills_from_unreleased_payload", func(t *testing.T) {
		wsConn := &r5WSNonRetainingConn{eventsCh: make(chan []byte, 4)}
		svc, account := newWSSvc(wsConn)

		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		reqCtx, cancelReq := context.WithCancel(context.Background())
		defer cancelReq()
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil).WithContext(reqCtx)
		c.Request.Header.Set("User-Agent", "unit-test-agent/1.0")

		body := []byte(`{"model":"gpt-5.5","stream":true,"input":"` + strings.Repeat("early-cancel ", 3000) + `"}`)
		expectedInputToks := estimateRequestInputTokensForProtocol(body, incompleteProtocolOpenAIResponses)
		require.Greater(t, expectedInputToks, 200)

		done := make(chan struct{})
		var res *OpenAIForwardResult
		var fwdErr error
		go func() {
			defer close(done)
			res, fwdErr = svc.Forward(reqCtx, c, account, body)
		}()

		// Send only a buffered non-token event so TriggerRequestBodyRelease has NOT fired, then cancel.
		wsConn.eventsCh <- []byte(`{"type":"response.created","response":{"id":"r_pre"}}`)
		time.Sleep(25 * time.Millisecond)
		cancelReq()
		<-done

		require.Error(t, fwdErr)
		require.NotNil(t, res)
		require.True(t, res.ClientDisconnect)
		require.Equal(t, expectedInputToks, res.Usage.InputTokens)
	})
}

func TestEvictStaleBodyTopSlots_ConcurrentAndFailoverRetries(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

	bodies := make([][]byte, 4)
	for i := range bodies {
		bodies[i] = []byte(fmt.Sprintf(`{"model":"gpt-5-%d","input":"%s"}`, i, strings.Repeat("r", 32<<10)))
	}
	// Seed memo on c before spawning goroutines (gin.Context.Set itself is request-goroutine scoped).
	require.Equal(t, "gpt-5-0", RequestBodyTop(c, bodies[0]).Get("model").String())

	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				b := bodies[(id+i)%len(bodies)]
				require.Equal(t, fmt.Sprintf("gpt-5-%d", (id+i)%len(bodies)), RequestBodyTop(c, b).Get("model").String())
				EvictStaleBodyTopSlots(c, b)
			}
		}(g)
	}
	wg.Wait()
}

func TestOpenAINativeSearchBodyIdentity_EmptyAndDistinctSlices(t *testing.T) {
	emptyID := makeOpenAINativeSearchBodyIdentity(nil)
	require.True(t, emptyID.matches(nil))
	require.True(t, emptyID.matches([]byte{}))
	require.False(t, emptyID.matches([]byte(`{}`)))

	a := []byte(`{"tools":[{"type":"function","name":"a"}]}`)
	b := []byte(`{"tools":[{"type":"function","name":"b"}]}`)
	idA := makeOpenAINativeSearchBodyIdentity(a)
	require.True(t, idA.matches(a))
	require.False(t, idA.matches(b))
}
