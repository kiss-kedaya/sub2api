package service

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestIsOpenAIAudioDeltaSilentOrEmpty(t *testing.T) {
	silentCases := []string{
		"",
		"   \t\r\n",
		"AAAA",
		"AAAAAAAA",
		"AA==",
		"AA",
		"AAA=",
		"AAA",
		"AB==",
		"AAAA\r\nAAAA",
		strings.Repeat("AAAA", 4096),
	}
	for _, c := range silentCases {
		require.True(t, isOpenAIAudioDeltaSilentOrEmpty(c), "expected silent/empty for len=%d sample=%q", len(c), c[:min(len(c), 16)])
	}

	nonSilentCases := []string{
		"YXVkaW8=",
		"AQ==",
		"AAAB",
		strings.Repeat("AAAA", 512) + "AQ==",
		"A",
		"===",
		"AA=A",
		"AAAA=",
		"not-base64!",
	}
	for _, c := range nonSilentCases {
		require.False(t, isOpenAIAudioDeltaSilentOrEmpty(c), "expected non-silent for len=%d sample=%q", len(c), c[:min(len(c), 16)])
	}

	// Verify zero heap allocations on a 16 KiB silent PCM audio chunk.
	bigSilent := strings.Repeat("AAAA", 4096)
	allocs := testing.AllocsPerRun(50, func() {
		if !isOpenAIAudioDeltaSilentOrEmpty(bigSilent) {
			t.Fatal("expected silent")
		}
	})
	require.Zero(t, allocs)
}

func TestOpenAIStreamFakeTTFTDoesNotLockPreOutputFailover(t *testing.T) {
	gin.SetMode(gin.TestMode)

	fakePrefix := strings.Join([]string{
		`event: response.created`,
		`data: {"type":"response.created","response":{"id":"resp_fake_1"}}`,
		"",
		`event: codex.client.keepalive`,
		`data: {"type":"codex.client.keepalive"}`,
		"",
		`event: keepalive`,
		`data: {"type":"keepalive"}`,
		"",
		`event: ping`,
		`data: {"type":"ping"}`,
		"",
		`event: response.audio.delta`,
		`data: {"type":"response.audio.delta","delta":""}`,
		"",
		`event: response.audio.delta`,
		`data: {"type":"response.audio.delta","delta":"AAAAAAAA"}`,
		"",
		`event: response.audio.done`,
		`data: {"type":"response.audio.done"}`,
		"",
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","delta":" "}`,
		"",
		`event: response.reasoning_summary_text.delta`,
		`data: {"type":"response.reasoning_summary_text.delta","delta":"\n\t"}`,
		"",
		`event: response.reasoning_text.delta`,
		`data: {"type":"response.reasoning_text.delta","delta":"  "}`,
		"",
		`event: response.refusal.delta`,
		`data: {"type":"response.refusal.delta","delta":" "}`,
		"",
		`event: response.audio_transcript.delta`,
		`data: {"type":"response.audio_transcript.delta","delta":" "}`,
		"",
	}, "\n")

	endings := []struct {
		name   string
		suffix string
	}{
		{
			name: "retryable_error",
			suffix: strings.Join([]string{
				`event: error`,
				`data: {"type":"error","error":{"code":"server_is_overloaded","message":"overloaded"}}`,
				"",
			}, "\n"),
		},
		{
			name: "empty_completed",
			suffix: strings.Join([]string{
				`event: response.completed`,
				`data: {"type":"response.completed","response":{"id":"resp_fake_1","status":"completed","output":[]}}`,
				"",
			}, "\n"),
		},
		{
			name:   "premature_eof",
			suffix: "",
		},
	}

	for _, passthrough := range []bool{false, true} {
		pathName := "native"
		if passthrough {
			pathName = "passthrough"
		}
		for _, ending := range endings {
			t.Run(pathName+"/"+ending.name, func(t *testing.T) {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
				resp := &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_fake"}},
					Body:       io.NopCloser(strings.NewReader(fakePrefix + ending.suffix)),
				}
				svc := &OpenAIGatewayService{
					cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
				}
				account := &Account{ID: 1, Name: "fake-ttft-acc", Platform: PlatformOpenAI, Type: AccountTypeOAuth}

				var (
					firstTokenMs *int
					err          error
				)
				if passthrough {
					var res *openaiStreamingResultPassthrough
					res, err = svc.handleStreamingResponsePassthrough(context.Background(), resp, c, account, time.Now(), "gpt-5.4", "gpt-5.4")
					if res != nil {
						firstTokenMs = res.firstTokenMs
					}
				} else {
					var res *openaiStreamingResult
					res, err = svc.handleStreamingResponse(context.Background(), resp, c, account, time.Now(), "gpt-5.4", "gpt-5.4")
					if res != nil {
						firstTokenMs = res.firstTokenMs
					}
				}

				var failoverErr *UpstreamFailoverError
				require.ErrorAs(t, err, &failoverErr, "non-output keepalive/silent-audio/whitespace frames must not lock pre-output failover")
				require.Nil(t, firstTokenMs, "fake frames must not set firstTokenMs")
				require.False(t, c.Writer.Written(), "headers must not be committed before real output")
				require.Empty(t, rec.Body.String())
			})
		}
	}
}

func TestOpenAIStreamLeadingWhitespacePreservedAndTTFTDeferred(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, passthrough := range []bool{false, true} {
		name := "native"
		if passthrough {
			name = "passthrough"
		}
		t.Run(name, func(t *testing.T) {
			pr, pw := io.Pipe()
			writerDone := make(chan struct{})
			go func() {
				defer close(writerDone)
				defer func() { _ = pw.Close() }()
				_, _ = io.WriteString(pw, "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_ws\"}}\n\n")
				_, _ = io.WriteString(pw, "event: codex.client.keepalive\ndata: {\"type\":\"codex.client.keepalive\"}\n\n")
				_, _ = io.WriteString(pw, "event: response.audio.delta\ndata: {\"type\":\"response.audio.delta\",\"delta\":\"AAAA\"}\n\n")
				_, _ = io.WriteString(pw, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\" \"}\n\n")
				time.Sleep(120 * time.Millisecond)
				_, _ = io.WriteString(pw, "event: response.output_text.delta\ndata: {\"type\":\"response.output_text.delta\",\"delta\":\"world\"}\n\n")
				_, _ = io.WriteString(pw, "event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_ws\",\"usage\":{\"input_tokens\":5,\"output_tokens\":2}}}\n\n")
			}()

			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       pr,
			}
			svc := &OpenAIGatewayService{
				cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
			}
			account := &Account{ID: 1, Name: "ws-acc", Platform: PlatformOpenAI, Type: AccountTypeOAuth}
			started := time.Now()

			var (
				firstTokenMs *int
				err          error
			)
			if passthrough {
				var res *openaiStreamingResultPassthrough
				res, err = svc.handleStreamingResponsePassthrough(context.Background(), resp, c, account, started, "gpt-5.4", "gpt-5.4")
				if res != nil {
					firstTokenMs = res.firstTokenMs
				}
			} else {
				var res *openaiStreamingResult
				res, err = svc.handleStreamingResponse(context.Background(), resp, c, account, started, "gpt-5.4", "gpt-5.4")
				if res != nil {
					firstTokenMs = res.firstTokenMs
				}
			}

			require.NoError(t, err)
			require.NotNil(t, firstTokenMs)
			require.GreaterOrEqual(t, *firstTokenMs, 100, "TTFT must wait for real output after keepalive/silent-audio/leading-space")

			wire := rec.Body.String()
			wsIdx := strings.Index(wire, `"delta":" "`)
			worldIdx := strings.Index(wire, `"delta":"world"`)
			require.GreaterOrEqual(t, wsIdx, 0, "leading whitespace delta must be preserved in output")
			require.Greater(t, worldIdx, wsIdx, "leading whitespace delta must flush before subsequent real output")

			select {
			case <-writerDone:
			case <-time.After(time.Second):
				t.Fatal("writer did not exit")
			}
		})
	}
}

func TestOpenAIStreamRealAudioDeltaStartsOutputAndTTFT(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, passthrough := range []bool{false, true} {
		name := "native"
		if passthrough {
			name = "passthrough"
		}
		t.Run(name, func(t *testing.T) {
			stream := strings.Join([]string{
				`event: response.created`,
				`data: {"type":"response.created","response":{"id":"resp_audio"}}`,
				"",
				`event: response.audio.delta`,
				`data: {"type":"response.audio.delta","delta":"YXVkaW8="}`,
				"",
				`event: response.audio.done`,
				`data: {"type":"response.audio.done"}`,
				"",
				`event: response.completed`,
				`data: {"type":"response.completed","response":{"id":"resp_audio","usage":{"input_tokens":5,"output_tokens":3}}}`,
				"",
			}, "\n")
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(stream)),
			}
			svc := &OpenAIGatewayService{
				cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
			}
			account := &Account{ID: 1, Name: "audio-acc", Platform: PlatformOpenAI, Type: AccountTypeOAuth}

			var (
				firstTokenMs *int
				err          error
			)
			if passthrough {
				var res *openaiStreamingResultPassthrough
				res, err = svc.handleStreamingResponsePassthrough(context.Background(), resp, c, account, time.Now(), "gpt-5.4", "gpt-5.4")
				if res != nil {
					firstTokenMs = res.firstTokenMs
				}
			} else {
				var res *openaiStreamingResult
				res, err = svc.handleStreamingResponse(context.Background(), resp, c, account, time.Now(), "gpt-5.4", "gpt-5.4")
				if res != nil {
					firstTokenMs = res.firstTokenMs
				}
			}

			require.NoError(t, err)
			require.NotNil(t, firstTokenMs)
			require.Contains(t, rec.Body.String(), `"delta":"YXVkaW8="`)
		})
	}
}

func TestStreamRawChatCompletions_KeepaliveAndWhitespaceDoNotLockOutputOrFakeTTFT(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("premature_eof_after_keepalive_empty_and_whitespace_allows_failover", func(t *testing.T) {
		body := []byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":"hello"}],"stream":true}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))

		upstreamWire := strings.Join([]string{
			`: keepalive`,
			"",
			`data: {"type":"keepalive"}`,
			"",
			`data: {"id":"chat_1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}`,
			"",
			`data: {"id":"chat_1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"   "},"finish_reason":null}]}`,
			"",
			`data: {"id":"chat_1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"reasoning_content":"\n\t"},"finish_reason":null}]}`,
			"",
			`data: {"id":"chat_1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"audio":{"data":"AAAAAAAA"}},"finish_reason":null}]}`,
			"",
		}, "\n")
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_cc_fake"}},
			Body:       io.NopCloser(strings.NewReader(upstreamWire)),
		}
		svc := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}}
		acc := &Account{ID: 101, Name: "raw-cc-test", Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

		res, err := svc.streamRawChatCompletions(c, resp, acc, "gpt-5.4", "gpt-5.4", "gpt-5.4", nil, nil, time.Now(), len(body))
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr, "keepalive/empty/whitespace/silent-audio chunks must not lock clientOutputStarted")
		require.NotNil(t, res)
		require.Nil(t, res.FirstTokenMs, "fake chunks must not set FirstTokenMs")
		require.False(t, c.Writer.Written(), "headers must remain uncommitted for failover")
		require.Empty(t, rec.Body.String())
	})

	t.Run("preserves_leading_whitespace_in_order_and_defers_ttft_to_real_content", func(t *testing.T) {
		body := []byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":"hello"}],"stream":true}`)
		pr, pw := io.Pipe()
		writerDone := make(chan struct{})
		go func() {
			defer close(writerDone)
			defer func() { _ = pw.Close() }()
			_, _ = io.WriteString(pw, ": keepalive\n\n")
			_, _ = io.WriteString(pw, `data: {"id":"chat_ws","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":""},"finish_reason":null}]}`+"\n\n")
			_, _ = io.WriteString(pw, `data: {"id":"chat_ws","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":" "},"finish_reason":null}]}`+"\n\n")
			time.Sleep(120 * time.Millisecond)
			_, _ = io.WriteString(pw, `data: {"id":"chat_ws","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"hello"},"finish_reason":null}]}`+"\n\n")
			_, _ = io.WriteString(pw, `data: {"id":"chat_ws","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`+"\n\n")
			_, _ = io.WriteString(pw, "data: [DONE]\n\n")
		}()

		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_cc_ws"}},
			Body:       pr,
		}
		svc := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}}
		acc := &Account{ID: 101, Name: "raw-cc-test", Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

		res, err := svc.streamRawChatCompletions(c, resp, acc, "gpt-5.4", "gpt-5.4", "gpt-5.4", nil, nil, time.Now(), len(body))
		require.NoError(t, err)
		require.NotNil(t, res)
		require.NotNil(t, res.FirstTokenMs)
		require.GreaterOrEqual(t, *res.FirstTokenMs, 100, "FirstTokenMs must wait for real content token")

		wire := rec.Body.String()
		roleIdx := strings.Index(wire, `"role":"assistant"`)
		wsIdx := strings.Index(wire, `"content":" "`)
		helloIdx := strings.Index(wire, `"content":"hello"`)
		require.GreaterOrEqual(t, roleIdx, 0)
		require.Greater(t, wsIdx, roleIdx, "leading whitespace chunk must be flushed in order after role chunk")
		require.Greater(t, helloIdx, wsIdx, "real content chunk must follow leading whitespace chunk")
		require.Contains(t, wire, "data: [DONE]")

		select {
		case <-writerDone:
		case <-time.After(time.Second):
			t.Fatal("writer did not exit")
		}
	})

	t.Run("real_audio_chunk_triggers_output_and_ttft", func(t *testing.T) {
		body := []byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":"hello"}],"stream":true}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))

		upstreamWire := strings.Join([]string{
			`data: {"id":"chat_aud","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"audio":{"data":"AQ=="}},"finish_reason":null}]}`,
			"",
			`data: {"id":"chat_aud","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
			"",
			`data: [DONE]`,
			"",
		}, "\n")
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(upstreamWire)),
		}
		svc := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}}
		acc := &Account{ID: 101, Name: "raw-cc-test", Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

		res, err := svc.streamRawChatCompletions(c, resp, acc, "gpt-5.4", "gpt-5.4", "gpt-5.4", nil, nil, time.Now(), len(body))
		require.NoError(t, err)
		require.NotNil(t, res)
		require.NotNil(t, res.FirstTokenMs)
		require.Contains(t, rec.Body.String(), `"data":"AQ=="`)
	})

	t.Run("content_filter_terminal_releases_before_eof_without_ttft", func(t *testing.T) {
		body := []byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":"hello"}],"stream":true}`)
		pr, pw := io.Pipe()
		flushedCh := make(chan struct{})
		writerDone := make(chan struct{})
		go func() {
			defer close(writerDone)
			defer func() { _ = pw.Close() }()
			_, _ = io.WriteString(pw, "data: {\"id\":\"chat_cf\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\"},\"finish_reason\":null}]}\n\n")
			_, _ = io.WriteString(pw, "data: {\"id\":\"chat_cf\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{},\"finish_reason\":\"content_filter\"}]}\n\n")
			_, _ = io.WriteString(pw, "data: [DONE]\n\n")
			// Keep body open until caller observes immediate delivery (or timeout).
			select {
			case <-flushedCh:
			case <-time.After(2 * time.Second):
			}
		}()

		rec := &syncTestResponseRecorder{ResponseRecorder: httptest.NewRecorder()}
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       pr,
		}
		svc := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}}
		acc := &Account{ID: 101, Name: "raw-cc-test", Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

		done := make(chan struct{})
		var (
			res *OpenAIForwardResult
			err error
		)
		go func() {
			defer close(done)
			res, err = svc.streamRawChatCompletions(c, resp, acc, "gpt-5.4", "gpt-5.4", "gpt-5.4", nil, nil, time.Now(), len(body))
		}()

		require.Eventually(t, func() bool {
			return strings.Contains(rec.bodyString(), "data: [DONE]")
		}, time.Second, 10*time.Millisecond, "content_filter terminal completion and [DONE] must flush before upstream EOF")
		close(flushedCh)

		select {
		case <-done:
		case <-time.After(2 * time.Second):
			t.Fatal("streamRawChatCompletions did not finish")
		}
		<-writerDone

		require.NoError(t, err)
		require.NotNil(t, res)
		require.Nil(t, res.FirstTokenMs, "empty content_filter terminal completion must not fabricate TTFT")
		require.Contains(t, rec.bodyString(), `"finish_reason":"content_filter"`)
	})

	t.Run("silent_refusal_empty_stop_still_stays_buffered_for_failover", func(t *testing.T) {
		body := []byte(`{"model":"gpt-5.4","messages":[{"role":"user","content":"` + strings.Repeat("a", openAISilentRefusalMinRequestBodyBytes) + `"}],"stream":true}`)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(body))

		upstreamWire := strings.Join([]string{
			`data: {"id":"chat_sr","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant"},"finish_reason":null}]}`,
			"",
			`data: {"id":"chat_sr","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}`,
			"",
			`data: [DONE]`,
			"",
		}, "\n")
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(upstreamWire)),
		}
		svc := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}}
		acc := &Account{ID: 101, Name: "raw-cc-test", Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

		_, err := svc.streamRawChatCompletions(c, resp, acc, "gpt-5.4", "gpt-5.4", "gpt-5.4", nil, nil, time.Now(), len(body))
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, err, &failoverErr, "empty finish_reason=stop silent refusal must still fail over")
		require.Empty(t, rec.Body.String())
	})
}

func TestOpenAIStreamFakeTTFTSpaceMessageDoneBeforeFailedStillFailsOver(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// Mirrors fake-TTFT relays (resp_ft_...) that emit a whitespace-only message
	// item (delta=" " + .done + content_part.done + output_item.done) right before
	// response.failed carrying codex_unsupported_capability without an error.type.
	failedPayload := `{"response":{"created_at":1797947338,"error":{"code":"codex_unsupported_capability","message":"codex 暂不支持音频或视频输入"},"id":"resp_ft_test","model":"gpt-6.3-astra","object":"response","output":[{"content":[{"annotations":[],"logprobs":[],"text":" ","type":"output_text"}],"id":"item_ws","role":"assistant","status":"completed","type":"message"}],"status":"failed"},"sequence_number":8,"type":"response.failed"}`
	require.Equal(t, http.StatusBadRequest, openAIStreamFailedEventSemanticStatus([]byte(failedPayload), "codex 暂不支持音频或视频输入"))

	streamBody := strings.Join([]string{
		`event: response.created`,
		`data: {"type":"response.created","sequence_number":0,"response":{"id":"resp_ft_test","status":"in_progress"}}`,
		"",
		`event: response.in_progress`,
		`data: {"type":"response.in_progress","sequence_number":1,"response":{"id":"resp_ft_test","status":"in_progress"}}`,
		"",
		`event: response.output_item.added`,
		`data: {"type":"response.output_item.added","sequence_number":2,"item":{"id":"item_ws","type":"message","role":"assistant","status":"in_progress","content":[]}}`,
		"",
		`event: response.content_part.added`,
		`data: {"type":"response.content_part.added","sequence_number":3,"part":{"type":"output_text","text":""}}`,
		"",
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","sequence_number":4,"delta":" "}`,
		"",
		`event: response.output_text.done`,
		`data: {"type":"response.output_text.done","sequence_number":5,"text":" "}`,
		"",
		`event: response.content_part.done`,
		`data: {"type":"response.content_part.done","sequence_number":6,"part":{"type":"output_text","text":" "}}`,
		"",
		`event: response.output_item.done`,
		`data: {"type":"response.output_item.done","sequence_number":7,"item":{"id":"item_ws","type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":" "}]}}`,
		"",
		`event: response.failed`,
		`data: ` + failedPayload,
		"",
	}, "\n")

	for _, passthrough := range []bool{false, true} {
		name := "native"
		if passthrough {
			name = "passthrough"
		}
		t.Run(name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
			resp := &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}, "x-request-id": []string{"rid_ft"}},
				Body:       io.NopCloser(strings.NewReader(streamBody)),
			}
			svc := &OpenAIGatewayService{
				cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
			}
			account := &Account{ID: 77, Name: "fake-ttft-relay", Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

			var err error
			if passthrough {
				_, err = svc.handleStreamingResponsePassthrough(context.Background(), resp, c, account, time.Now(), "gpt-6.3-astra", "gpt-6.3-astra")
			} else {
				_, err = svc.handleStreamingResponse(context.Background(), resp, c, account, time.Now(), "gpt-6.3-astra", "gpt-6.3-astra")
			}

			var failoverErr *UpstreamFailoverError
			require.ErrorAs(t, err, &failoverErr, "whitespace-only .done/item.done before response.failed must keep pre-output failover open")
			require.Equal(t, OpenAISubscriptionSharingUnsupportedCapabilityReason, failoverErr.Reason)
			require.Equal(t, http.StatusBadRequest, failoverErr.StatusCode)
			require.Equal(t, http.StatusBadRequest, failoverErr.ClientStatusCode)
			require.False(t, c.Writer.Written(), "HTTP 200 SSE must not commit before real output")
			require.Empty(t, rec.Body.String())
		})
	}

	// Legitimate whitespace-only completed reply with usage must still flush cleanly.
	completedBody := strings.Join([]string{
		`event: response.created`,
		`data: {"type":"response.created","response":{"id":"resp_ws_ok","status":"in_progress"}}`,
		"",
		`event: response.output_text.delta`,
		`data: {"type":"response.output_text.delta","delta":" "}`,
		"",
		`event: response.output_text.done`,
		`data: {"type":"response.output_text.done","text":" "}`,
		"",
		`event: response.completed`,
		`data: {"type":"response.completed","response":{"id":"resp_ws_ok","status":"completed","output":[{"type":"message","role":"assistant","status":"completed","content":[{"type":"output_text","text":" "}]}],"usage":{"input_tokens":5,"output_tokens":1}}}`,
		"",
	}, "\n")
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(completedBody)),
	}
	svc := &OpenAIGatewayService{
		cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}},
	}
	account := &Account{ID: 78, Name: "ok-acc", Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	_, err := svc.handleStreamingResponsePassthrough(context.Background(), resp, c, account, time.Now(), "gpt-6.3-astra", "gpt-6.3-astra")
	require.NoError(t, err)
	require.Contains(t, rec.Body.String(), `"text":" "`)
	require.Contains(t, rec.Body.String(), `"type":"response.completed"`)

	// WS token helper stays consistent for whitespace-only output_text.done.
	require.False(t, isOpenAIWSTokenEventWithPayload("response.output_text.done", []byte(`{"type":"response.output_text.done","text":" "}`)))
	require.True(t, isOpenAIWSTokenEventWithPayload("response.output_text.done", []byte(`{"type":"response.output_text.done","text":"ok"}`)))
}

func TestClearOpsUpstreamStatusCode(t *testing.T) {
	gin.SetMode(gin.TestMode)

	// No-op when absent so first-attempt contexts keep (_, false).
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	ClearOpsUpstreamStatusCode(c)
	_, exists := c.Get(OpsUpstreamStatusCodeKey)
	require.False(t, exists)

	// Resets stale status code to 0 without deleting historical upstream error events.
	setOpsUpstreamError(c, http.StatusTooManyRequests, "rate limited", "detail")
	appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
		AccountID:          1,
		UpstreamStatusCode: http.StatusTooManyRequests,
		Kind:               "failover",
		Message:            "rate limited",
	})
	require.Equal(t, http.StatusTooManyRequests, c.GetInt(OpsUpstreamStatusCodeKey))

	ClearOpsUpstreamStatusCode(c)
	require.Equal(t, 0, c.GetInt(OpsUpstreamStatusCodeKey))
	rawEvents, ok := c.Get(OpsUpstreamErrorsKey)
	require.True(t, ok)
	events, ok := rawEvents.([]*OpsUpstreamErrorEvent)
	require.True(t, ok)
	require.Len(t, events, 1)
	require.Equal(t, http.StatusTooManyRequests, events[0].UpstreamStatusCode)
}

type syncTestResponseRecorder struct {
	*httptest.ResponseRecorder
	mu sync.Mutex
}

func (r *syncTestResponseRecorder) Write(b []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ResponseRecorder.Write(b)
}

func (r *syncTestResponseRecorder) WriteString(s string) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.ResponseRecorder.WriteString(s)
}

func (r *syncTestResponseRecorder) WriteHeader(code int) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ResponseRecorder.WriteHeader(code)
}

func (r *syncTestResponseRecorder) Flush() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ResponseRecorder.Flush()
}

func (r *syncTestResponseRecorder) bodyString() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.Body.String()
}
