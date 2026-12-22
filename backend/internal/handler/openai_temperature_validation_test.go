package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestValidateOpenAICompatTemperature(t *testing.T) {
	t.Run("minimax rejects temperature > 2, < 0, wrong type, and duplicate smuggling", func(t *testing.T) {
		badBodies := []string{
			`{"model":"MiniMax-M4","temperature":2.1,"messages":[{"role":"user","content":"hi"}]}`,
			`{"model":"MiniMax-M4","temperature":99,"messages":[{"role":"user","content":"hi"}]}`,
			`{"model":"MiniMax-M4","temperature":-0.1,"messages":[{"role":"user","content":"hi"}]}`,
			`{"model":"MiniMax-M4","temperature":"1.0","messages":[{"role":"user","content":"hi"}]}`,
			`{"model":"MiniMax-M4","temperature":0.7,"temperature":2.5,"messages":[{"role":"user","content":"hi"}]}`,
		}
		for _, body := range badBodies {
			msg, ok := validateOpenAICompatTemperature("MiniMax-M4", "", service.PlatformMiniMax, []byte(body), false)
			require.False(t, ok, body)
			require.Contains(t, msg, "temperature")
		}
	})

	t.Run("minimax accepts valid [0, 2], null, or omitted temperature", func(t *testing.T) {
		goodBodies := []string{
			`{"model":"MiniMax-M4","messages":[{"role":"user","content":"hi"}]}`,
			`{"model":"MiniMax-M4","temperature":null,"messages":[{"role":"user","content":"hi"}]}`,
			`{"model":"MiniMax-M4","temperature":0,"messages":[{"role":"user","content":"hi"}]}`,
			`{"model":"MiniMax-M4","temperature":1,"messages":[{"role":"user","content":"hi"}]}`,
			`{"model":"MiniMax-M4","temperature":2,"messages":[{"role":"user","content":"hi"}]}`,
		}
		for _, body := range goodBodies {
			msg, ok := validateOpenAICompatTemperature("MiniMax-M4", "", service.PlatformMiniMax, []byte(body), false)
			require.True(t, ok, "%s -> %s", body, msg)
		}
	})

	t.Run("non-minimax openai without strict group stays untouched for upstream 400 passthrough", func(t *testing.T) {
		body := []byte(`{"model":"gpt-5.4","temperature":99,"messages":[{"role":"user","content":"hi"}]}`)
		msg, ok := validateOpenAICompatTemperature("gpt-5.4", "", service.PlatformOpenAI, body, false)
		require.True(t, ok, msg)

		msgStrict, okStrict := validateOpenAICompatTemperature("gpt-5.4", "", service.PlatformOpenAI, body, true)
		require.False(t, okStrict)
		require.Contains(t, msgStrict, "temperature")
	})

	t.Run("messages endpoint rejects temperature > 1 or < 0 on MiniMax-M4", func(t *testing.T) {
		for _, bad := range []string{
			`{"model":"MiniMax-M4","max_tokens":64,"temperature":2.1,"messages":[{"role":"user","content":"hi"}]}`,
			`{"model":"MiniMax-M4","max_tokens":64,"temperature":1.5,"messages":[{"role":"user","content":"hi"}]}`,
			`{"model":"MiniMax-M4","max_tokens":64,"temperature":-0.1,"messages":[{"role":"user","content":"hi"}]}`,
		} {
			msg, ok := ValidateStrictMessagesRequest("MiniMax-M4", "", []byte(bad), false)
			require.False(t, ok, bad)
			require.Contains(t, msg, "temperature")
		}
		for _, good := range []string{
			`{"model":"MiniMax-M4","max_tokens":64,"temperature":0,"messages":[{"role":"user","content":"hi"}]}`,
			`{"model":"MiniMax-M4","max_tokens":64,"temperature":1,"messages":[{"role":"user","content":"hi"}]}`,
			`{"model":"MiniMax-M4","max_tokens":64,"temperature":null,"messages":[{"role":"user","content":"hi"}]}`,
		} {
			msg, ok := ValidateStrictMessagesRequest("MiniMax-M4", "", []byte(good), false)
			require.True(t, ok, "%s -> %s", good, msg)
		}
	})
}

func TestResolveOpenAIMessagesMetadataSession_StructuredMetadataOverridesContentFallback(t *testing.T) {
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

	t.Run("JSON metadata.user_id keeps sticky hash across changing bodies", func(t *testing.T) {
		body1 := []byte(`{"model":"MiniMax-M4","metadata":{"user_id":"{\"device_id\":\"dev1\",\"session_id\":\"sess-uuid-123\"}"},"messages":[{"role":"user","content":"turn 1"}]}`)
		body2 := []byte(`{"model":"MiniMax-M4","metadata":{"user_id":"{\"device_id\":\"dev1\",\"session_id\":\"sess-uuid-123\"}"},"messages":[{"role":"user","content":"turn 2 with different tools"}]}`)
		h1, pck1 := resolveOpenAIMessagesMetadataSession(c, "content-hash-1", "", "MiniMax-M4", body1)
		h2, pck2 := resolveOpenAIMessagesMetadataSession(c, "content-hash-2", "", "MiniMax-M4", body2)
		require.Equal(t, service.DeriveSessionHashFromSeed("MiniMax-M4-sess-uuid-123"), h1)
		require.Equal(t, h1, h2)
		require.Empty(t, pck1)
		require.Empty(t, pck2)
	})

	t.Run("legacy metadata.user_id keeps sticky hash across changing bodies", func(t *testing.T) {
		uid := "user_0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef_account_11111111-2222-3333-4444-555555555555_session_aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"
		body := []byte(`{"model":"MiniMax-M4","metadata":{"user_id":"` + uid + `"},"messages":[{"role":"user","content":"turn 1"}]}`)
		h, pck := resolveOpenAIMessagesMetadataSession(c, "content-hash-1", "", "MiniMax-M4", body)
		require.Equal(t, service.DeriveSessionHashFromSeed("MiniMax-M4-aaaaaaaa-bbbb-cccc-dddd-eeeeeeeeeeee"), h)
		require.Empty(t, pck)
	})
}
