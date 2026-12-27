package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestTrimOpenAIEncryptedContentParts_DropsEncryptedFragments(t *testing.T) {
	reqBody := map[string]any{
		"input": []any{
			map[string]any{
				"type": "agent_message",
				"id":   "amsg_1",
				"content": []any{
					map[string]any{"type": "input_text", "text": "task envelope"},
					map[string]any{"type": "encrypted_content", "encrypted_content": "OPAQUE"},
				},
			},
			map[string]any{"type": "message", "role": "user", "content": "hello"},
		},
	}

	changed := trimOpenAIEncryptedContentParts(reqBody)
	require.True(t, changed)

	input, ok := reqBody["input"].([]any)
	require.True(t, ok)
	require.Len(t, input, 2)
	agent, ok := input[0].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "amsg_1", agent["id"], "the item itself must survive")
	parts, ok := agent["content"].([]any)
	require.True(t, ok)
	require.Len(t, parts, 1)
	part0, ok := parts[0].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "input_text", part0["type"])
	require.Equal(t, "task envelope", part0["text"])
	item1, ok := input[1].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "hello", item1["content"], "unrelated items must be untouched")
}

func TestTrimOpenAIEncryptedContentParts_DropsItemWithOnlyEncryptedContent(t *testing.T) {
	t.Run("array_input", func(t *testing.T) {
		reqBody := map[string]any{
			"input": []any{
				map[string]any{"type": "message", "role": "assistant", "content": []any{
					map[string]any{"type": "encrypted_content", "encrypted_content": "OPAQUE"},
				}},
				map[string]any{"type": "message", "role": "user", "content": "keep"},
			},
		}

		changed := trimOpenAIEncryptedContentParts(reqBody)
		require.True(t, changed)
		input, ok := reqBody["input"].([]any)
		require.True(t, ok)
		require.Len(t, input, 1)
		kept, ok := input[0].(map[string]any)
		require.True(t, ok)
		require.Equal(t, "keep", kept["content"])
	})

	t.Run("single_item_input_dropped", func(t *testing.T) {
		reqBody := map[string]any{
			"input": map[string]any{"type": "agent_message", "content": map[string]any{
				"type": "encrypted_content", "encrypted_content": "OPAQUE",
			}},
		}

		changed := trimOpenAIEncryptedContentParts(reqBody)
		require.True(t, changed)
		_, hasInput := reqBody["input"]
		require.False(t, hasInput, "input must be removed when its only item is dropped")
	})
}

func TestTrimOpenAIEncryptedContentParts_PlainContentIsNoop(t *testing.T) {
	reqBody := map[string]any{
		"input": []any{
			map[string]any{"type": "message", "role": "user", "content": "plain text"},
			map[string]any{"type": "agent_message", "content": []any{
				map[string]any{"type": "input_text", "text": "envelope"},
			}},
		},
	}

	require.False(t, trimOpenAIEncryptedContentParts(reqBody))
}

func TestStripOpenAIUnhydratableEncryptedContent_CoversAllCarriers(t *testing.T) {
	reqBody := map[string]any{
		"input": []any{
			map[string]any{"type": "reasoning", "id": "rs_1", "encrypted_content": "R", "summary": []any{
				map[string]any{"type": "summary_text", "text": "keep summary"},
			}},
			map[string]any{"type": "compaction", "id": "cmp_1", "encrypted_content": "C"},
			map[string]any{"type": "agent_message", "id": "amsg_1", "content": []any{
				map[string]any{"type": "input_text", "text": "envelope"},
				map[string]any{"type": "encrypted_content", "encrypted_content": "A"},
			}},
			map[string]any{"type": "function_call", "call_id": "call_1", "name": "lookup", "arguments": "{}"},
			map[string]any{"type": "function_call_output", "call_id": "call_1", "output": "ok"},
		},
	}

	require.True(t, stripOpenAIUnhydratableEncryptedContent(reqBody))

	input, ok := reqBody["input"].([]any)
	require.True(t, ok)
	require.Len(t, input, 4, "compaction item is dropped by the reactive retry")
	reasoning, ok := input[0].(map[string]any)
	require.True(t, ok)
	_, hasEncrypted := reasoning["encrypted_content"]
	require.False(t, hasEncrypted)
	summary, ok := reasoning["summary"].([]any)
	require.True(t, ok)
	require.Len(t, summary, 1)
	summary0, ok := summary[0].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "keep summary", summary0["text"])
	agent, ok := input[1].(map[string]any)
	require.True(t, ok)
	agentContent, ok := agent["content"].([]any)
	require.True(t, ok)
	require.Len(t, agentContent, 1)
	agentPart0, ok := agentContent[0].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "envelope", agentPart0["text"])
	toolCall, ok := input[2].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "lookup", toolCall["name"])
	toolOutput, ok := input[3].(map[string]any)
	require.True(t, ok)
	require.Equal(t, "ok", toolOutput["output"])
}

func TestSanitizeOpenAIAccountFailoverEncryptedContent_StripsAccountBoundCiphertext(t *testing.T) {
	body := []byte(`{"model":"gpt-5.1","input":[` +
		`{"type":"message","role":"user","content":"hello"},` +
		`{"type":"reasoning","id":"rs_1","encrypted_content":"R","summary":[{"type":"summary_text","text":"keep"}]},` +
		`{"type":"compaction","id":"cmp_1","encrypted_content":"C"},` +
		`{"type":"agent_message","id":"amsg_1","content":[{"type":"input_text","text":"envelope"},{"type":"encrypted_content","encrypted_content":"A"}]},` +
		`{"type":"function_call","call_id":"call_1","name":"lookup","arguments":"{}"},` +
		`{"type":"function_call_output","call_id":"call_1","output":"ok"}` +
		`]}`)

	sanitized, changed, err := SanitizeOpenAIAccountFailoverEncryptedContent(body)
	require.NoError(t, err)
	require.True(t, changed)

	require.Equal(t, "hello", gjson.GetBytes(sanitized, "input.0.content").String())
	require.False(t, gjson.GetBytes(sanitized, "input.1.encrypted_content").Exists())
	require.Equal(t, "keep", gjson.GetBytes(sanitized, "input.1.summary.0.text").String(), "reasoning skeleton must be preserved")
	require.Equal(t, "C", gjson.GetBytes(sanitized, "input.2.encrypted_content").String(), "native compaction must be preserved")
	require.Equal(t, "envelope", gjson.GetBytes(sanitized, "input.3.content.0.text").String())
	require.Equal(t, int64(1), gjson.GetBytes(sanitized, "input.3.content.#").Int())
	require.Equal(t, "lookup", gjson.GetBytes(sanitized, "input.4.name").String())
	require.Equal(t, "ok", gjson.GetBytes(sanitized, "input.5.output").String())

	// The canonical body is immutable.
	require.Contains(t, string(body), `"encrypted_content":"R"`)
	require.Contains(t, string(body), `"encrypted_content":"A"`)
}

func TestSanitizeOpenAIAccountFailoverEncryptedContent_NoEncryptedIsNoop(t *testing.T) {
	body := []byte(`{"model":"gpt-5.1","input":[{"type":"message","role":"user","content":"hi"}]}`)
	sanitized, changed, err := SanitizeOpenAIAccountFailoverEncryptedContent(body)
	require.NoError(t, err)
	require.False(t, changed)
	require.Equal(t, string(body), string(sanitized))
}

func TestIsOpenAIInvalidEncryptedContentError_HydrationMessage(t *testing.T) {
	require.True(t, isOpenAIInvalidEncryptedContentError(http.StatusBadRequest,
		"The encrypted content hydration failed.", []byte(`{"error":{"message":"The encrypted content hydration failed."}}`)))
	require.True(t, isOpenAIInvalidEncryptedContentError(http.StatusBadRequest,
		"nested", []byte(`{"error":{"code":"invalid_encrypted_content","message":"nested"}}`)))
	require.False(t, isOpenAIInvalidEncryptedContentError(http.StatusBadRequest,
		"Invalid value for 'temperature'", []byte(`{"error":{"code":"invalid_value","message":"Invalid value for 'temperature'"}}`)))
	require.False(t, isOpenAIInvalidEncryptedContentError(http.StatusInternalServerError,
		"The encrypted content hydration failed.", []byte(`{"error":{"message":"The encrypted content hydration failed."}}`)))
}

// newEncryptedContentRetryService builds a gateway whose upstream returns the
// supplied responses in order; enough state is wired for the non-WS HTTP path.
func newEncryptedContentRetryService(t *testing.T, responses ...*http.Response) (*OpenAIGatewayService, *httpUpstreamRecorder, *gin.Context) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	upstream := &httpUpstreamRecorder{responses: responses}
	cfg := &config.Config{}
	cfg.Security.URLAllowlist.Enabled = false
	svc := &OpenAIGatewayService{cfg: cfg, httpUpstream: upstream}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	SetOpenAIClientTransport(c, OpenAIClientTransportHTTP)
	return svc, upstream, c
}

func newEncryptedContentRecoveryAccount(id int64) *Account {
	return &Account{
		ID:          id,
		Name:        "openai-oauth",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Concurrency: 1,
		Credentials: map[string]any{
			"api_key":  "test-key-must-not-leak",
			"base_url": "https://example.com",
		},
		Extra: map[string]any{"use_responses_api": true},
	}
}

const openAIEncryptedContentRetryBody = `{"model":"gpt-5.1","stream":false,"input":[` +
	`{"type":"agent_message","id":"amsg_1","content":[{"type":"input_text","text":"envelope"},{"type":"encrypted_content","encrypted_content":"OPAQUE"}]},` +
	`{"type":"reasoning","id":"rs_1","encrypted_content":"R","summary":[{"type":"summary_text","text":"keep"}]},` +
	`{"type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]}` +
	`]}`

func TestOpenAIGatewayService_Forward_RetriesStrippingEncryptedContentParts(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc, upstream, c := newEncryptedContentRetryService(t,
		&http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"invalid_encrypted_content","type":"invalid_request_error","message":"The encrypted content could not be verified."}}`)),
		},
		&http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"usage":{"input_tokens":1,"output_tokens":2}}`)),
		},
	)

	result, err := svc.Forward(context.Background(), c, newEncryptedContentRecoveryAccount(21), []byte(openAIEncryptedContentRetryBody))
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Len(t, upstream.bodies, 2, "invalid_encrypted_content must retry once on the same account")

	first := upstream.bodies[0]
	require.Equal(t, "OPAQUE", gjson.GetBytes(first, `input.0.content.#(type=="encrypted_content").encrypted_content`).String(),
		"the first attempt must not be pre-sanitized")
	second := upstream.bodies[1]
	require.False(t, gjson.GetBytes(second, `input.0.content.#(type=="encrypted_content")`).Exists(),
		"content[] encrypted fragments must be stripped on retry")
	require.Equal(t, "envelope", gjson.GetBytes(second, "input.0.content.0.text").String(), "plaintext parts must be preserved")
	require.Equal(t, "amsg_1", gjson.GetBytes(second, "input.0.id").String())
	require.False(t, gjson.GetBytes(second, "input.1.encrypted_content").Exists())
	require.Equal(t, "keep", gjson.GetBytes(second, "input.1.summary.0.text").String())
	require.Equal(t, "hello", gjson.GetBytes(second, "input.2.content.0.text").String())
}

func TestOpenAIGatewayService_Forward_RetriesOnHydrationFailedMessage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	svc, upstream, c := newEncryptedContentRetryService(t,
		&http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"error":{"type":"invalid_request_error","message":"The encrypted content hydration failed."}}`)),
		},
		&http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"usage":{"input_tokens":1,"output_tokens":2}}`)),
		},
	)

	result, err := svc.Forward(context.Background(), c, newEncryptedContentRecoveryAccount(22), []byte(openAIEncryptedContentRetryBody))
	require.NoError(t, err)
	require.NotNil(t, result)
	require.Len(t, upstream.bodies, 2)
	require.False(t, gjson.GetBytes(upstream.bodies[1], `input.0.content.#(type=="encrypted_content")`).Exists())
}

func TestOpenAIGatewayService_Forward_InvalidEncryptedContentFinalErrorIsRequestScoped(t *testing.T) {
	gin.SetMode(gin.TestMode)
	bad := func() *http.Response {
		return &http.Response{
			StatusCode: http.StatusBadRequest,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"invalid_encrypted_content","type":"invalid_request_error","message":"The encrypted content could not be verified."}}`)),
		}
	}
	svc, upstream, c := newEncryptedContentRetryService(t, bad(), bad())

	result, err := svc.Forward(context.Background(), c, newEncryptedContentRecoveryAccount(23), []byte(openAIEncryptedContentRetryBody))
	require.Nil(t, result)
	require.Error(t, err)
	require.Len(t, upstream.bodies, 2, "recovery must be attempted exactly once")
	require.ErrorIs(t, err, ErrOpenAIInvalidEncryptedContent,
		"the exhausted invalid_encrypted_content failure must be marked request-scoped")
}

func TestOpenAIGatewayService_Forward_TwoStageMultiItemInvalidEncryptedContentRecovery(t *testing.T) {
	gin.SetMode(gin.TestMode)
	multiBody := `{"model":"gpt-5.4","stream":false,"input":[` +
		`{"type":"compaction","id":"cmp_bad_1","encrypted_content":"BAD_CMP_1"},` +
		`{"type":"reasoning","id":"rs_bad_2","encrypted_content":"BAD_RS_2","summary":[{"type":"summary_text","text":"keep"}]},` +
		`{"type":"message","role":"user","content":[{"type":"input_text","text":"hello"}]}` +
		`]}`

	t.Run("HTTP non-WSv2 targeted strip then full-strip fallback poisons all remaining hashes", func(t *testing.T) {
		svc, upstream, c := newEncryptedContentRetryService(t,
			&http.Response{
				StatusCode: http.StatusBadRequest,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"invalid_encrypted_content","type":"invalid_request_error","message":"The encrypted content for item cmp_bad_1 could not be verified."}}`)),
			},
			&http.Response{
				StatusCode: http.StatusBadRequest,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"invalid_encrypted_content","type":"invalid_request_error","message":"The encrypted content for item rs_bad_2 could not be verified."}}`)),
			},
			&http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"id":"resp_multi_ok","usage":{"input_tokens":1,"output_tokens":2}}`)),
			},
		)
		svc.openaiWSStateStore = NewOpenAIWSStateStore(nil)

		result, err := svc.Forward(context.Background(), c, newEncryptedContentRecoveryAccount(24), []byte(multiBody))
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Len(t, upstream.bodies, 3, "stage 1 strips cmp_bad_1, stage 2 strips remaining encrypted items")

		// Attempt 2: only cmp_bad_1 stripped; rs_bad_2 encrypted_content is still preserved.
		require.False(t, gjson.GetBytes(upstream.bodies[1], `input.#(id=="cmp_bad_1")`).Exists())
		require.Equal(t, "BAD_RS_2", gjson.GetBytes(upstream.bodies[1], `input.#(id=="rs_bad_2").encrypted_content`).String())

		// Attempt 3: full-strip fallback strips rs_bad_2 encrypted_content while preserving plaintext/summary.
		require.False(t, gjson.GetBytes(upstream.bodies[2], `input.#(id=="cmp_bad_1")`).Exists())
		require.False(t, gjson.GetBytes(upstream.bodies[2], `input.#(id=="rs_bad_2").encrypted_content`).Exists())
		require.Equal(t, "hello", gjson.GetBytes(upstream.bodies[2], `input.#(type=="message").content.0.text`).String())

		// Session lineage must have poisoned BOTH BAD_CMP_1 and BAD_RS_2 hashes for this account only.
		sessHash := svc.GenerateSessionHash(c, []byte(multiBody))
		digests := svc.invalidEncryptedContentDigestsForAccount(0, sessHash, 0, 24)
		require.Contains(t, digests, openAIEncryptedContentDigest("BAD_CMP_1"))
		require.Contains(t, digests, openAIEncryptedContentDigest("BAD_RS_2"))
		require.Empty(t, svc.invalidEncryptedContentDigestsForAccount(0, sessHash, 0, 999))
	})

	t.Run("Passthrough targeted strip then full-strip fallback poisons all remaining hashes", func(t *testing.T) {
		svc, upstream, c := newEncryptedContentRetryService(t,
			&http.Response{
				StatusCode: http.StatusBadRequest,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"invalid_encrypted_content","type":"invalid_request_error","message":"The encrypted content for item cmp_bad_1 could not be verified."}}`)),
			},
			&http.Response{
				StatusCode: http.StatusBadRequest,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"error":{"code":"invalid_encrypted_content","type":"invalid_request_error","message":"The encrypted content for item rs_bad_2 could not be verified."}}`)),
			},
			&http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(`{"id":"resp_pt_multi_ok","usage":{"input_tokens":1,"output_tokens":2}}`)),
			},
		)
		svc.openaiWSStateStore = NewOpenAIWSStateStore(nil)
		ptAcc := newEncryptedContentRecoveryAccount(25)
		ptAcc.Extra["openai_passthrough"] = true

		result, err := svc.Forward(context.Background(), c, ptAcc, []byte(multiBody))
		require.NoError(t, err)
		require.NotNil(t, result)
		require.Len(t, upstream.bodies, 3)

		// Attempt 2: only cmp_bad_1 removed; rs_bad_2 preserved.
		require.False(t, gjson.GetBytes(upstream.bodies[1], `input.#(id=="cmp_bad_1")`).Exists())
		require.Equal(t, "BAD_RS_2", gjson.GetBytes(upstream.bodies[1], `input.#(id=="rs_bad_2").encrypted_content`).String())

		// Attempt 3: full-strip drops rs_bad_2 and preserves user message.
		require.False(t, gjson.GetBytes(upstream.bodies[2], `input.#(id=="rs_bad_2")`).Exists())
		require.Equal(t, "hello", gjson.GetBytes(upstream.bodies[2], `input.#(type=="message").content.0.text`).String())

		sessHash := svc.GenerateSessionHash(c, []byte(multiBody))
		digests := svc.invalidEncryptedContentDigestsForAccount(0, sessHash, 0, ptAcc.ID)
		require.Contains(t, digests, openAIEncryptedContentDigest("BAD_CMP_1"))
		require.Contains(t, digests, openAIEncryptedContentDigest("BAD_RS_2"))
		require.Empty(t, svc.invalidEncryptedContentDigestsForAccount(0, sessHash, 0, 999))
	})
}

func TestOpenAIAccountBoundAndEncryptedAgentOwnerErrorClassification(t *testing.T) {
	tests := []struct {
		name        string
		status      int
		upstreamMsg string
		body        string
		want        bool
	}{
		{
			name:        "400_account_bound_history_with_msg",
			status:      http.StatusBadRequest,
			upstreamMsg: "this request contains account-bound history or file references; resend a self-contained input on the original account or start a new session",
			body:        `{"error":{"message":"this request contains account-bound history or file references; resend a self-contained input on the original account or start a new session","type":"invalid_request_error"}}`,
			want:        true,
		},
		{
			name:        "400_account_bound_history_body_only_ws_bridge",
			status:      http.StatusBadRequest,
			upstreamMsg: "",
			body:        `{"error":{"message":"this request contains account-bound history or file references; resend a self-contained input on the original account or start a new session","type":"invalid_request_error"}}`,
			want:        true,
		},
		{
			name:        "409_encrypted_agent_recovery_owner_unavailable",
			status:      http.StatusConflict,
			upstreamMsg: "The proven encrypted agent owner is currently unavailable.",
			body:        `{"error":{"code":"encrypted_agent_recovery_owner_unavailable","message":"The proven encrypted agent owner is currently unavailable. Preserve this task and context.","type":"invalid_request_error"}}`,
			want:        true,
		},
		{
			name:        "409_conflicting_compatible_owners",
			status:      http.StatusConflict,
			upstreamMsg: "",
			body:        `{"error":{"message":"The encrypted agent items have conflicting compatible owners. Preserve this task and context.","type":"invalid_request_error"}}`,
			want:        true,
		},
		{
			name:        "400_conflicting_compatible_owners",
			status:      http.StatusBadRequest,
			upstreamMsg: "",
			body:        `{"error":{"message":"The encrypted agent items have conflicting compatible owners.","type":"invalid_request_error"}}`,
			want:        true,
		},
		{
			name:        "409_unrelated_conflict_must_not_match",
			status:      http.StatusConflict,
			upstreamMsg: "resource already exists",
			body:        `{"error":{"code":"resource_conflict","message":"resource already exists","type":"conflict_error"}}`,
			want:        false,
		},
		{
			name:        "409_account_bound_without_agent_owner_must_not_match",
			status:      http.StatusConflict,
			upstreamMsg: "this request contains account-bound history",
			body:        `{"error":{"message":"this request contains account-bound history"}}`,
			want:        false,
		},
		{
			name:        "500_must_not_match",
			status:      http.StatusInternalServerError,
			upstreamMsg: "this request contains account-bound history",
			body:        `{"error":{"code":"encrypted_agent_recovery_owner_unavailable","message":"The proven encrypted agent owner is currently unavailable."}}`,
			want:        false,
		},
	}

	svc := &OpenAIGatewayService{cfg: &config.Config{}}
	acc := newEncryptedContentRecoveryAccount(30772)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := isOpenAIInvalidEncryptedContentError(tc.status, tc.upstreamMsg, []byte(tc.body))
			require.Equal(t, tc.want, got)
			if tc.want {
				require.False(t, svc.shouldFailoverOpenAIUpstreamResponse(acc, tc.status, tc.upstreamMsg, []byte(tc.body)))
				require.False(t, shouldFailoverOpenAIPassthroughResponse(acc, tc.status, []byte(tc.body)))
				reason, canFallback := classifyOpenAIWSErrorEventFromRaw(extractUpstreamErrorCode([]byte(tc.body)), "invalid_request_error", extractUpstreamErrorMessage([]byte(tc.body)))
				require.Equal(t, "invalid_encrypted_content", reason)
				require.True(t, canFallback)
			}
		})
	}
}

func TestOpenAIAccountBoundAndEncryptedAgentOwnerRecovery(t *testing.T) {
	bodyWithEncrypted := `{"model":"gpt-6.3-astra","stream":false,"input":[{"type":"reasoning","id":"rs_foreign","encrypted_content":"FOREIGN_CIPHERTEXT","summary":[]},{"type":"message","role":"user","content":[{"type":"input_text","text":"continue"}]}]}`
	bodyWithoutEncrypted := `{"model":"gpt-6.3-astra","stream":false,"input":[{"type":"message","role":"user","content":[{"type":"input_file","file_id":"file_other_account"},{"type":"input_text","text":"read"}]}]}`

	errorCases := []struct {
		name   string
		status int
		body   string
	}{
		{
			name:   "400_account_bound_history",
			status: http.StatusBadRequest,
			body:   `{"error":{"message":"this request contains account-bound history or file references; resend a self-contained input on the original account or start a new session","type":"invalid_request_error"}}`,
		},
		{
			name:   "409_encrypted_agent_owner_unavailable",
			status: http.StatusConflict,
			body:   `{"error":{"code":"encrypted_agent_recovery_owner_unavailable","message":"The proven encrypted agent owner is currently unavailable. Preserve this task and context.","type":"invalid_request_error"}}`,
		},
	}

	for _, ec := range errorCases {
		for _, passthrough := range []bool{false, true} {
			mode := "non_passthrough"
			if passthrough {
				mode = "passthrough"
			}
			t.Run(ec.name+"_"+mode+"_recovers_when_encrypted_present", func(t *testing.T) {
				svc, upstream, c := newEncryptedContentRetryService(t,
					&http.Response{
						StatusCode: ec.status,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(ec.body)),
					},
					&http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"id":"resp_recovered","usage":{"input_tokens":5,"output_tokens":3}}`)),
					},
				)
				svc.openaiWSStateStore = NewOpenAIWSStateStore(nil)
				acc := newEncryptedContentRecoveryAccount(30772)
				if passthrough {
					acc.Extra["openai_passthrough"] = true
				}

				res, err := svc.Forward(context.Background(), c, acc, []byte(bodyWithEncrypted))
				require.NoError(t, err)
				require.NotNil(t, res)
				require.Len(t, upstream.bodies, 2, "must strip encrypted content and retry once")
				require.NotContains(t, string(upstream.bodies[1]), "FOREIGN_CIPHERTEXT")
				require.Contains(t, string(upstream.bodies[1]), "continue")
			})

			t.Run(ec.name+"_"+mode+"_no_retry_when_no_encrypted_content", func(t *testing.T) {
				svc, upstream, c := newEncryptedContentRetryService(t,
					&http.Response{
						StatusCode: ec.status,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(ec.body)),
					},
				)
				acc := newEncryptedContentRecoveryAccount(30772)
				if passthrough {
					acc.Extra["openai_passthrough"] = true
				}

				res, err := svc.Forward(context.Background(), c, acc, []byte(bodyWithoutEncrypted))
				require.Nil(t, res)
				require.Error(t, err)
				require.True(t, IsOpenAIInvalidEncryptedContentError(err), "must classify as request-scoped ErrOpenAIInvalidEncryptedContent")
				require.Len(t, upstream.bodies, 1, "must not retry when payload has no encrypted items")
			})
		}

		t.Run(ec.name+"_non_passthrough_custom_error_codes_preserves_status_and_request_scope", func(t *testing.T) {
			svc, upstream, c := newEncryptedContentRetryService(t,
				&http.Response{
					StatusCode: ec.status,
					Header:     http.Header{"Content-Type": []string{"application/json"}},
					Body:       io.NopCloser(strings.NewReader(ec.body)),
				},
			)
			acc := newEncryptedContentRecoveryAccount(30772)
			acc.Extra["custom_error_codes_enabled"] = true
			acc.Extra["custom_error_codes"] = []any{float64(http.StatusTooManyRequests), float64(http.StatusInternalServerError)}

			res, err := svc.Forward(context.Background(), c, acc, []byte(bodyWithoutEncrypted))
			require.Nil(t, res)
			require.Error(t, err)
			require.True(t, IsOpenAIInvalidEncryptedContentError(err), "custom_error_codes_enabled must not swallow ErrOpenAIInvalidEncryptedContent")
			require.Len(t, upstream.bodies, 1)
			require.Equal(t, ec.status, c.Writer.Status(), "must preserve upstream 400/409 instead of turning into 500")
		})
	}

	t.Run("ws_status_maps_encrypted_agent_recovery_owner_unavailable_to_409", func(t *testing.T) {
		require.Equal(t, http.StatusConflict, openAIWSErrorHTTPStatusFromFields("encrypted_agent_recovery_owner_unavailable", "invalid_request_error", ""))
	})
}
