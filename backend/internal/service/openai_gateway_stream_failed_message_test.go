//go:build unit

package service

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/model"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

const (
	streamFailedCustomMessage = "响应中断，请重试"
	streamFailedInternalHint  = "route_internal_demo"
	streamFailedRequestID     = "demo_123"
)

func bindCustomMessagePassthroughRule(c *gin.Context, platform, keyword, customMessage string, passthroughBody bool) {
	message := customMessage
	responseCode := http.StatusBadGateway
	rule := &model.ErrorPassthroughRule{
		ID:              1,
		Name:            "custom-message-rule",
		Enabled:         true,
		Priority:        1,
		Platforms:       []string{platform},
		Keywords:        []string{keyword},
		MatchMode:       model.MatchModeAny,
		ResponseCode:    &responseCode,
		PassthroughBody: passthroughBody,
		CustomMessage:   &message,
	}
	svc := &ErrorPassthroughService{}
	svc.setLocalCache([]*model.ErrorPassthroughRule{rule})
	BindErrorPassthroughService(c, svc)
}

func bindErrorCodeCustomMessageRule(c *gin.Context, platform string, errorCode int, customMessage string) {
	message := customMessage
	responseCode := http.StatusBadGateway
	rule := &model.ErrorPassthroughRule{
		ID:              2,
		Name:            "error-code-custom-message-rule",
		Enabled:         true,
		Priority:        1,
		Platforms:       []string{platform},
		ErrorCodes:      []int{errorCode},
		MatchMode:       model.MatchModeAny,
		ResponseCode:    &responseCode,
		PassthroughBody: false,
		CustomMessage:   &message,
	}
	svc := &ErrorPassthroughService{}
	svc.setLocalCache([]*model.ErrorPassthroughRule{rule})
	BindErrorPassthroughService(c, svc)
}

func committedStreamPrefix() string {
	created := "event: response.created\n" +
		`data: {"type":"response.created","sequence_number":0,"response":{"id":"resp_demo","status":"in_progress"}}` + "\n\n"
	delta := "event: response.output_text.delta\n" +
		`data: {"type":"response.output_text.delta","sequence_number":1,"item_id":"msg_demo","output_index":0,"content_index":0,"delta":"hello"}` + "\n\n"
	return created + delta
}

func internalHintErrorPayload(sequence int) string {
	return `{"type":"response.failed","sequence_number":` + strconv.Itoa(sequence) +
		`,"response":{"id":"resp_demo","status":"failed","error":{"type":"server_error","code":"server_error","message":"` +
		streamFailedInternalHint + `: vendor A aborted, request_id: ` + streamFailedRequestID + `"}}}`
}

func internalHintErrorEventPayload(sequence int) string {
	return `{"type":"error","sequence_number":` + strconv.Itoa(sequence) +
		`,"error":{"type":"server_error","code":"server_error","message":"` +
		streamFailedInternalHint + `: vendor A aborted, request_id: ` + streamFailedRequestID + `"}}`
}

func findSSEDataPayload(t *testing.T, body, payloadType string) gjson.Result {
	t.Helper()
	var found gjson.Result
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "data: ") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data: "))
		if data == "" || data == "[DONE]" || !gjson.Valid(data) {
			continue
		}
		if gjson.Get(data, "type").String() == payloadType {
			found = gjson.Parse(data)
		}
	}
	require.True(t, found.Exists(), "missing SSE payload type %q in body:\n%s", payloadType, body)
	return found
}

func countSSEEventFrames(body, eventName string) int {
	count := 0
	for _, line := range strings.Split(body, "\n") {
		if strings.TrimSpace(line) == "event: "+eventName {
			count++
		}
	}
	return count
}

func runStreamScenario(t *testing.T, stream string, account *Account, passthrough bool, bind func(*gin.Context)) (*httptest.ResponseRecorder, *gin.Context, error) {
	t.Helper()
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	if bind != nil {
		bind(c)
	}
	resp := &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(stream)),
	}
	svc := &OpenAIGatewayService{cfg: &config.Config{Gateway: config.GatewayConfig{MaxLineSize: defaultMaxLineSize}}}
	var err error
	if passthrough {
		_, err = svc.handleStreamingResponsePassthrough(c.Request.Context(), resp, c, account, time.Now(), "gpt-5.6", "gpt-5.6")
	} else {
		_, err = svc.handleStreamingResponse(c.Request.Context(), resp, c, account, time.Now(), "gpt-5.6", "gpt-5.6")
	}
	return rec, c, err
}

func TestResponsesStreamFailedAfterOutputAppliesPassthroughCustomMessage(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name         string
		passthrough  bool
		account      *Account
		stream       string
		terminalType string
		messagePath  string
		codePath     string
	}{
		{
			name:         "native_response_failed",
			account:      &Account{ID: 101, Platform: PlatformOpenAI, Type: AccountTypeOAuth},
			stream:       committedStreamPrefix() + "event: response.failed\n" + "data: " + internalHintErrorPayload(2) + "\n\n",
			terminalType: "response.failed",
			messagePath:  "response.error.message",
			codePath:     "response.error.code",
		},
		{
			name:         "passthrough_response_failed",
			passthrough:  true,
			account:      &Account{ID: 102, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
			stream:       committedStreamPrefix() + "event: response.failed\n" + "data: " + internalHintErrorPayload(2) + "\n\n",
			terminalType: "response.failed",
			messagePath:  "response.error.message",
			codePath:     "response.error.code",
		},
		{
			name:         "native_error_event",
			account:      &Account{ID: 103, Platform: PlatformGrok, Type: AccountTypeAPIKey},
			stream:       committedStreamPrefix() + "event: error\n" + "data: " + internalHintErrorEventPayload(2) + "\n\n",
			terminalType: "error",
			messagePath:  "error.message",
			codePath:     "error.code",
		},
		{
			name:         "native_error_event_flat_message",
			account:      &Account{ID: 104, Platform: PlatformGrok, Type: AccountTypeAPIKey},
			stream:       committedStreamPrefix() + "event: error\n" + `data: {"type":"error","sequence_number":2,"code":"server_error","message":"` + streamFailedInternalHint + `: vendor A aborted, request_id: ` + streamFailedRequestID + `"}` + "\n\n",
			terminalType: "error",
			messagePath:  "message",
			codePath:     "code",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			rec, _, err := runStreamScenario(t, tt.stream, tt.account, tt.passthrough, func(c *gin.Context) {
				bindCustomMessagePassthroughRule(c, tt.account.Platform, streamFailedInternalHint, streamFailedCustomMessage, false)
			})
			require.Error(t, err)

			body := rec.Body.String()
			require.Equal(t, http.StatusOK, rec.Code, "committed SSE keeps the HTTP 200 status")
			require.Contains(t, body, `event: response.output_text.delta`, "prior output must stay on the wire")
			require.Contains(t, body, `"delta":"hello"`)
			require.Equal(t, 1, countSSEEventFrames(body, tt.terminalType), "the terminal frame must be written exactly once")

			terminal := findSSEDataPayload(t, body, tt.terminalType)
			require.Equal(t, streamFailedCustomMessage, terminal.Get(tt.messagePath).String())
			require.Equal(t, "server_error", terminal.Get(tt.codePath).String())
			require.Equal(t, int64(2), terminal.Get("sequence_number").Int(), "sequence_number must be preserved")
			require.NotContains(t, body, streamFailedInternalHint)
			require.NotContains(t, body, streamFailedRequestID)
			require.NotContains(t, body, "vendor A aborted")
		})
	}
}

func TestResponsesStreamBareErrorAfterOutputSynthesizesCustomMessage(t *testing.T) {
	gin.SetMode(gin.TestMode)

	tests := []struct {
		name        string
		passthrough bool
		account     *Account
	}{
		{
			name:    "native",
			account: &Account{ID: 111, Platform: PlatformOpenAI, Type: AccountTypeOAuth},
		},
		{
			name:        "passthrough",
			passthrough: true,
			account:     &Account{ID: 112, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			stream := committedStreamPrefix() + "event: error\n" + "data: " + internalHintErrorEventPayload(2) + "\n\n"
			rec, _, err := runStreamScenario(t, stream, tt.account, tt.passthrough, func(c *gin.Context) {
				bindCustomMessagePassthroughRule(c, PlatformOpenAI, streamFailedInternalHint, streamFailedCustomMessage, false)
			})
			require.Error(t, err)

			body := rec.Body.String()
			require.Equal(t, http.StatusOK, rec.Code)
			require.Equal(t, 0, countSSEEventFrames(body, "error"), "the bare error frame must stay suppressed")
			require.Equal(t, 1, countSSEEventFrames(body, "response.failed"))
			terminal := findSSEDataPayload(t, body, "response.failed")
			require.Equal(t, streamFailedCustomMessage, terminal.Get("response.error.message").String())
			require.Equal(t, "server_error", terminal.Get("response.error.code").String())
			require.Equal(t, "server_error", terminal.Get("response.error.type").String())
			require.NotContains(t, body, streamFailedInternalHint)
			require.NotContains(t, body, streamFailedRequestID)
		})
	}
}

func TestResponsesStreamCommittedCapacityShedErrorCodeRuleMatchesRawPayload(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stream := committedStreamPrefix() + "event: response.failed\n" +
		`data: {"type":"response.failed","sequence_number":2,"response":{"id":"resp_demo","status":"failed","error":{"type":"server_error","code":"server_is_overloaded","message":"boom"}}}` + "\n\n"

	rec, _, err := runStreamScenario(t, stream, &Account{ID: 131, Platform: PlatformOpenAI, Type: AccountTypeOAuth}, false, func(c *gin.Context) {
		bindErrorCodeCustomMessageRule(c, PlatformOpenAI, http.StatusServiceUnavailable, streamFailedCustomMessage)
	})
	require.Error(t, err)
	require.Equal(t, http.StatusOK, rec.Code)

	terminal := findSSEDataPayload(t, rec.Body.String(), "response.failed")
	require.Equal(t, streamFailedCustomMessage, terminal.Get("response.error.message").String())
	require.Equal(t, "server_error", terminal.Get("response.error.code").String())
}

func TestResponsesStreamCommittedCyberPolicyKeepsUpstreamMessage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stream := committedStreamPrefix() + "event: error\n" +
		`data: {"type":"error","error":{"code":"cyber_policy","message":"blocked by cyber policy"}}` + "\n\n"

	rec, c, err := runStreamScenario(t, stream, &Account{ID: 132, Platform: PlatformOpenAI, Type: AccountTypeOAuth}, false, func(c *gin.Context) {
		bindCustomMessagePassthroughRule(c, PlatformOpenAI, "cyber_policy", streamFailedCustomMessage, false)
	})
	require.Error(t, err)

	body := rec.Body.String()
	terminal := findSSEDataPayload(t, body, "response.failed")
	require.Equal(t, "blocked by cyber policy", terminal.Get("response.error.message").String())
	require.NotContains(t, body, streamFailedCustomMessage)
	require.NotNil(t, GetOpsCyberPolicy(c), "cyber policy mark should still be recorded")
}

func TestResponsesStreamCommittedFailureKeepsOpsPayload(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stream := committedStreamPrefix() + "event: response.failed\n" + "data: " + internalHintErrorPayload(2) + "\n\n"

	rec, c, err := runStreamScenario(t, stream, &Account{ID: 141, Platform: PlatformOpenAI, Type: AccountTypeOAuth}, false, func(c *gin.Context) {
		bindCustomMessagePassthroughRule(c, PlatformOpenAI, streamFailedInternalHint, streamFailedCustomMessage, false)
	})
	require.Error(t, err)
	require.NotContains(t, rec.Body.String(), streamFailedInternalHint, "client must not see the upstream internal text")

	raw, ok := c.Get(OpsUpstreamErrorsKey)
	require.True(t, ok, "post-output failure must record an ops upstream error event")
	events, ok := raw.([]*OpsUpstreamErrorEvent)
	require.True(t, ok)
	require.NotEmpty(t, events)
	require.Contains(t, events[len(events)-1].Message, streamFailedInternalHint,
		"ops must keep the original upstream message for diagnostics")
}

func TestResponsesStreamCommittedFailurePassthroughBodyKeepsUpstreamMessage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	stream := committedStreamPrefix() + "event: response.failed\n" + "data: " + internalHintErrorPayload(2) + "\n\n"

	rec, _, err := runStreamScenario(t, stream, &Account{ID: 142, Platform: PlatformOpenAI, Type: AccountTypeOAuth}, false, func(c *gin.Context) {
		bindCustomMessagePassthroughRule(c, PlatformOpenAI, streamFailedInternalHint, streamFailedCustomMessage, true)
	})
	require.Error(t, err)
	require.Equal(t, http.StatusOK, rec.Code)
	terminal := findSSEDataPayload(t, rec.Body.String(), "response.failed")
	require.Equal(t, streamFailedInternalHint+": vendor A aborted, request_id: "+streamFailedRequestID,
		terminal.Get("response.error.message").String())
}

func TestResponsesStreamFailedAfterOutputWithoutRuleKeepsUpstreamMessage(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, tt := range []struct {
		name        string
		passthrough bool
		account     *Account
	}{
		{"native", false, &Account{ID: 121, Platform: PlatformOpenAI, Type: AccountTypeOAuth}},
		{"passthrough", true, &Account{ID: 122, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			stream := committedStreamPrefix() + "event: response.failed\n" + "data: " + internalHintErrorPayload(2) + "\n\n"
			rec, _, err := runStreamScenario(t, stream, tt.account, tt.passthrough, nil)
			require.Error(t, err)
			require.Equal(t, http.StatusOK, rec.Code)
			terminal := findSSEDataPayload(t, rec.Body.String(), "response.failed")
			require.Equal(t, streamFailedInternalHint+": vendor A aborted, request_id: "+streamFailedRequestID,
				terminal.Get("response.error.message").String(), "without a rule the frame must stay byte-identical")
		})
	}
}

func TestOpenAIStreamFailedErrorPassthroughMessage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	payload := []byte(internalHintErrorPayload(2))

	t.Run("custom_message_matched", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		bindCustomMessagePassthroughRule(c, PlatformOpenAI, streamFailedInternalHint, streamFailedCustomMessage, false)
		message, ok := openAIStreamFailedErrorPassthroughMessage(c, PlatformOpenAI, payload, "response.failed")
		require.True(t, ok)
		require.Equal(t, streamFailedCustomMessage, message)
	})

	t.Run("financial_error_ignored", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		bindCustomMessagePassthroughRule(c, PlatformOpenAI, "insufficient_quota", streamFailedCustomMessage, false)
		finPayload := []byte(`{"type":"response.failed","response":{"status":"failed","error":{"type":"insufficient_quota","code":"insufficient_quota","message":"You exceeded your current quota"}}}`)
		_, ok := openAIStreamFailedErrorPassthroughMessage(c, PlatformOpenAI, finPayload, "response.failed")
		require.False(t, ok)
	})

	t.Run("passthrough_body_keeps_upstream_text", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		bindCustomMessagePassthroughRule(c, PlatformOpenAI, streamFailedInternalHint, streamFailedCustomMessage, true)
		_, ok := openAIStreamFailedErrorPassthroughMessage(c, PlatformOpenAI, payload, "response.failed")
		require.False(t, ok)
	})

	t.Run("no_rule_bound", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		_, ok := openAIStreamFailedErrorPassthroughMessage(c, PlatformOpenAI, payload, "response.failed")
		require.False(t, ok)
	})

	t.Run("keyword_mismatch", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		bindCustomMessagePassthroughRule(c, PlatformOpenAI, "some_other_upstream", streamFailedCustomMessage, false)
		_, ok := openAIStreamFailedErrorPassthroughMessage(c, PlatformOpenAI, payload, "response.failed")
		require.False(t, ok)
	})

	t.Run("platform_mismatch", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		bindCustomMessagePassthroughRule(c, PlatformAnthropic, streamFailedInternalHint, streamFailedCustomMessage, false)
		_, ok := openAIStreamFailedErrorPassthroughMessage(c, PlatformOpenAI, payload, "response.failed")
		require.False(t, ok)
	})

	t.Run("empty_custom_message_ignored", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		bindCustomMessagePassthroughRule(c, PlatformOpenAI, streamFailedInternalHint, "", false)
		_, ok := openAIStreamFailedErrorPassthroughMessage(c, PlatformOpenAI, payload, "response.failed")
		require.False(t, ok)
	})

	t.Run("whitespace_custom_message_ignored", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		bindCustomMessagePassthroughRule(c, PlatformOpenAI, streamFailedInternalHint, "   ", false)
		_, ok := openAIStreamFailedErrorPassthroughMessage(c, PlatformOpenAI, payload, "response.failed")
		require.False(t, ok)
	})

	t.Run("error_code_rule_matches_semantic_status", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		bindErrorCodeCustomMessageRule(c, PlatformOpenAI, http.StatusTooManyRequests, streamFailedCustomMessage)
		rateLimited := []byte(`{"type":"response.failed","response":{"status":"failed","error":{"type":"requests","code":"rate_limit_exceeded","message":"Rate limit reached"}}}`)
		message, ok := openAIStreamFailedErrorPassthroughMessage(c, PlatformOpenAI, rateLimited, "response.failed")
		require.True(t, ok)
		require.Equal(t, streamFailedCustomMessage, message)
	})

	t.Run("non_terminal_event_ignored", func(t *testing.T) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		bindCustomMessagePassthroughRule(c, PlatformOpenAI, streamFailedInternalHint, streamFailedCustomMessage, false)
		_, ok := openAIStreamFailedErrorPassthroughMessage(c, PlatformOpenAI, payload, "response.output_text.delta")
		require.False(t, ok)
	})
}

func TestRewriteOpenAIStreamFailedErrorMessage(t *testing.T) {
	const custom = "响应中断，请重试"

	t.Run("response_failed_nested", func(t *testing.T) {
		payload := []byte(`{"type":"response.failed","sequence_number":2,"response":{"id":"resp_demo","status":"failed","error":{"type":"server_error","code":"server_error","message":"leak"}}}`)
		out, changed := rewriteOpenAIStreamFailedErrorMessage(payload, custom)
		require.True(t, changed)
		require.Equal(t, custom, gjson.GetBytes(out, "response.error.message").String())
		require.Equal(t, "server_error", gjson.GetBytes(out, "response.error.code").String())
		require.Equal(t, "response.failed", gjson.GetBytes(out, "type").String())
		require.Equal(t, int64(2), gjson.GetBytes(out, "sequence_number").Int())
	})

	t.Run("error_nested", func(t *testing.T) {
		payload := []byte(`{"type":"error","sequence_number":2,"error":{"type":"server_error","code":"server_error","message":"leak"}}`)
		out, changed := rewriteOpenAIStreamFailedErrorMessage(payload, custom)
		require.True(t, changed)
		require.Equal(t, custom, gjson.GetBytes(out, "error.message").String())
		require.Equal(t, "server_error", gjson.GetBytes(out, "error.code").String())
	})

	t.Run("flat_message", func(t *testing.T) {
		payload := []byte(`{"type":"error","code":"server_error","message":"leak"}`)
		out, changed := rewriteOpenAIStreamFailedErrorMessage(payload, custom)
		require.True(t, changed)
		require.Equal(t, custom, gjson.GetBytes(out, "message").String())
		require.Equal(t, "server_error", gjson.GetBytes(out, "code").String())
	})

	t.Run("duplicate_nested_and_flat_copies_all_rewritten", func(t *testing.T) {
		payload := []byte(`{"type":"error","error":{"message":"leak"},"detail":"leak","message":"leak"}`)
		out, changed := rewriteOpenAIStreamFailedErrorMessage(payload, custom)
		require.True(t, changed)
		require.Equal(t, custom, gjson.GetBytes(out, "error.message").String())
		require.Equal(t, custom, gjson.GetBytes(out, "detail").String())
		require.Equal(t, custom, gjson.GetBytes(out, "message").String())
	})

	t.Run("string_error_field", func(t *testing.T) {
		payload := []byte(`{"type":"error","code":"server_error","error":"leak"}`)
		out, changed := rewriteOpenAIStreamFailedErrorMessage(payload, custom)
		require.True(t, changed)
		require.Equal(t, custom, gjson.GetBytes(out, "error").String())
		require.Equal(t, "server_error", gjson.GetBytes(out, "code").String())
	})

	t.Run("detail_only", func(t *testing.T) {
		payload := []byte(`{"type":"error","detail":"leak"}`)
		out, changed := rewriteOpenAIStreamFailedErrorMessage(payload, custom)
		require.True(t, changed)
		require.Equal(t, custom, gjson.GetBytes(out, "detail").String())
	})

	t.Run("non_string_fields_keep_their_type", func(t *testing.T) {
		for _, payload := range []string{
			`{"type":"error","error":null,"detail":["leak"]}`,
			`{"type":"error","detail":{"message":"leak"}}`,
		} {
			out, changed := rewriteOpenAIStreamFailedErrorMessage([]byte(payload), custom)
			require.False(t, changed)
			require.JSONEq(t, payload, string(out))
		}
	})

	t.Run("no_known_message_field_is_unchanged", func(t *testing.T) {
		payload := []byte(`{"type":"response.failed","response":{"status":"failed"}}`)
		out, changed := rewriteOpenAIStreamFailedErrorMessage(payload, custom)
		require.False(t, changed)
		require.JSONEq(t, string(payload), string(out))
	})

	t.Run("already_equal_is_unchanged", func(t *testing.T) {
		payload := []byte(`{"type":"error","error":{"message":"响应中断，请重试"}}`)
		out, changed := rewriteOpenAIStreamFailedErrorMessage(payload, custom)
		require.False(t, changed)
		require.JSONEq(t, string(payload), string(out))
	})

	t.Run("invalid_json_is_unchanged", func(t *testing.T) {
		payload := []byte(`not json`)
		out, changed := rewriteOpenAIStreamFailedErrorMessage(payload, custom)
		require.False(t, changed)
		require.Equal(t, string(payload), string(out))
	})
}
