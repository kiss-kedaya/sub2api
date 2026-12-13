package service

import (
	"bytes"
	"encoding/json"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

func TestOpenAIPassthroughNormalization_UnicodeEscapeGuardAndOrphanProbe(t *testing.T) {
	oauthAccount := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth}

	t.Run("escaped_type_value_orphan_not_bypassed", func(t *testing.T) {
		// \u0066 = 'f' -> "function_call_output" with no matching call must still be stripped.
		body := []byte(`{"model":"gpt-5.4","store":false,"stream":true,"input":[{"type":"\u0066unction_call_output","call_id":"call_orphan","output":"x"},{"type":"message","role":"user","content":"hi"}]}`)
		normalized, changed, err := normalizeOpenAIResponsesCompatibilityBody(body, oauthAccount, false, false)
		require.NoError(t, err)
		require.True(t, changed)
		require.Equal(t, int64(1), gjson.GetBytes(normalized, "input.#").Int())
		require.Equal(t, "message", gjson.GetBytes(normalized, "input.0.type").String())
	})

	t.Run("escaped_type_key_orphan_not_bypassed", func(t *testing.T) {
		// \u0074 = 't' -> "type" key escaped.
		body := []byte(`{"model":"gpt-5.4","store":false,"stream":true,"input":[{"\u0074ype":"function_call_output","call_id":"call_orphan","output":"x"},{"type":"message","role":"user","content":"hi"}]}`)
		normalized, changed, err := normalizeOpenAIResponsesCompatibilityBody(body, oauthAccount, false, false)
		require.NoError(t, err)
		require.True(t, changed)
		require.Equal(t, int64(1), gjson.GetBytes(normalized, "input.#").Int())
	})

	t.Run("escaped_unsupported_top_key_stripped", func(t *testing.T) {
		// \u0075 = 'u' -> "user" unsupported field must still be deleted.
		body := []byte(`{"model":"gpt-5.4","store":false,"stream":true,"\u0075ser":"u_1","input":[{"type":"message","role":"user","content":"hi"}]}`)
		normalized, changed, err := normalizeOpenAIPassthroughOAuthBody(body, false)
		require.NoError(t, err)
		require.True(t, changed)
		require.False(t, gjson.GetBytes(normalized, "user").Exists())
	})

	t.Run("escaped_json_schema_not_bypassed", func(t *testing.T) {
		// \u006a = 'j' -> "json_schema"; unsupported "uniqueItems" must still be stripped.
		body := []byte(`{"model":"gpt-5.4","store":false,"stream":true,"text":{"format":{"type":"\u006ason_schema","name":"s","schema":{"type":"object","uniqueItems":true,"properties":{"a":{"type":"string"}}}}}}`)
		normalized, changed, err := normalizeOpenAIResponseFormatSchemasBody(body)
		require.NoError(t, err)
		require.True(t, changed)
		require.False(t, gjson.GetBytes(normalized, "text.format.schema.uniqueItems").Exists())
	})

	t.Run("paired_tool_calls_fast_skip_decode", func(t *testing.T) {
		body := []byte(`{"model":"gpt-5.4","store":false,"stream":true,"input":[` +
			`{"type":"message","role":"user","content":"run tool"},` +
			`{"type":"function_call","call_id":"call_1","name":"read","arguments":"{}"},` +
			`{"type":"function_call_output","call_id":"call_1","output":"ok \u0041"},` +
			`{"type":"function_call_output","name":"delegated","output":"standalone"}` +
			`]}`)
		inputRaw := gjson.GetBytes(body, "input").Raw
		require.False(t, openAIResponsesInputMayHaveOrphanToolOutputs(body, inputRaw, false))
		normalized, changed, err := normalizeOpenAIResponsesCompatibilityBody(body, oauthAccount, false, false)
		require.NoError(t, err)
		require.False(t, changed)
		require.Equal(t, string(body), string(normalized))
	})

	t.Run("passthrough_dedup_matches_full_two_step", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest("POST", "/v1/responses", nil)

		body := []byte(`{"model":"gpt-5.4","store":false,"stream":true,"user":"drop_me","input":[` +
			`{"type":"function_call","call_id":"call_1","name":"ls","arguments":"{}"},` +
			`{"type":"function_call_output","call_id":"call_1","output":"a.txt"}` +
			`]}`)
		step1, _, err := normalizeOpenAIPassthroughOAuthBodyWithContext(c, body, "gpt-5.4", false)
		require.NoError(t, err)
		fastOut, _, err := normalizeOpenAIResponsesCompatibilityBodyWithContext(c, step1, oauthAccount, false, false, true)
		require.NoError(t, err)
		fullOut, _, err := normalizeOpenAIResponsesCompatibilityBodyWithContext(nil, step1, oauthAccount, false, false, false)
		require.NoError(t, err)
		require.JSONEq(t, string(fullOut), string(fastOut))
	})
}

func buildCodexBenchBody(numToolTurns int, outputBytes int) []byte {
	var buf bytes.Buffer
	_, _ = buf.WriteString(`{"model":"gpt-5.4","instructions":"You are a coding assistant.","store":false,"stream":true,"reasoning":{"effort":"medium"},"input":[`)
	payload := strings.Repeat("x", outputBytes)
	for i := 0; i < numToolTurns; i++ {
		if i > 0 {
			_ = buf.WriteByte(',')
		}
		cid := "call_" + strconv.Itoa(i)
		_, _ = buf.WriteString(`{"type":"function_call","call_id":"` + cid + `","name":"read_file","arguments":"{\"path\":\"a.go\"}"},`)
		_, _ = buf.WriteString(`{"type":"function_call_output","call_id":"` + cid + `","output":"` + payload + `"}`)
	}
	_, _ = buf.WriteString(`]}`)
	return buf.Bytes()
}

func BenchmarkOpenAIPassthroughNormalize_300KB(b *testing.B) {
	body := buildCodexBenchBody(30, 10*1024) // ~300 KB canonical multi-turn Codex body
	oauthAccount := &Account{Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	gin.SetMode(gin.TestMode)

	b.Run("optimized_http_passthrough_dedup", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(body)))
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest("POST", "/v1/responses", nil)
			b1, _, err := normalizeOpenAIPassthroughOAuthBodyWithContext(c, body, "gpt-5.4", false)
			if err != nil {
				b.Fatal(err)
			}
			_, _, err = normalizeOpenAIResponsesCompatibilityBodyWithContext(c, b1, oauthAccount, false, false, true)
			if err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("legacy_full_decode_orphan_only", func(b *testing.B) {
		b.ReportAllocs()
		b.SetBytes(int64(len(body)))
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			var reqBody map[string]any
			if err := decodeOpenAIJSONUseNumber(body, &reqBody); err != nil {
				b.Fatal(err)
			}
			if input, ok := reqBody["input"].([]any); ok {
				_ = sanitizeOpenAIResponsesOrphanToolOutputs(reqBody, input, false)
			}
			_ = json.Valid(body[:2])
		}
	})
}
