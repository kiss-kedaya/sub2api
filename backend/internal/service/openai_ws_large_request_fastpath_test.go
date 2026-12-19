//go:build unit

package service

import (
	"encoding/json"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestOpenAIWSHTTPBridgeRawFieldFastPath(t *testing.T) {
	body := []byte(`{"input":[{"role":"user","content":"hello"}],"tools":[{"type":"function","name":"shell"}]}`)
	tools, ok := openAIWSHTTPBridgeRawField(body, "tools")
	require.True(t, ok)
	require.JSONEq(t, `[{"type":"function","name":"shell"}]`, string(tools))

	_, ok = openAIWSHTTPBridgeRawField(body, "missing")
	require.False(t, ok)
}

func TestOpenAIWSRawItemsHasPrefixRejectsDifferentJSONKinds(t *testing.T) {
	require.False(t, openAIWSRawItemsHasPrefix(
		[]json.RawMessage{json.RawMessage(`{"content":"hello"}`)},
		[]json.RawMessage{json.RawMessage(`"hello"`)},
	))
	require.True(t, openAIWSRawItemsHasPrefix(
		[]json.RawMessage{json.RawMessage(` { "b": 2, "a": 1 } `)},
		[]json.RawMessage{json.RawMessage(`{"a":1,"b":2}`)},
	))
}

func TestSanitizeGrokReasoningNullContentFastPath(t *testing.T) {
	plain := []byte(`{"input":[{"role":"user","content":[{"type":"input_text","text":"hello"}]}]}`)
	out, err := sanitizeGrokReasoningNullContent(plain)
	require.NoError(t, err)
	require.Equal(t, plain, out)

	withNull := []byte(`{"input":[{"role":"user","content":null}]}`)
	out, err = sanitizeGrokReasoningNullContent(withNull)
	require.NoError(t, err)
	require.NotContains(t, string(out), `"content":null`)
}

func TestStripRedundantGrokViewImageToolEarlyReturns(t *testing.T) {
	plain := []byte(`{"input":[{"role":"user","content":[{"type":"input_image","image_url":"data:image/png;base64,AA=="}]}]}`)
	out, err := stripRedundantGrokViewImageTool(plain)
	require.NoError(t, err)
	require.Equal(t, plain, out)
}

func TestResolveGrokWSCacheIdentityEarlyReturns(t *testing.T) {
	// Missing API key skips parsing even invalid seed JSON.
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("GET", "/v1/responses", nil)
	id, err := resolveGrokWSCacheIdentity(c, &Account{Platform: PlatformGrok}, []byte(`{invalid`), nil, "grok-4.6")
	require.NoError(t, err)
	require.Empty(t, id)

	// Compact path skips parsing even with a valid API key.
	compactCtx := newGrokCacheTestContext(101)
	compactCtx.Request = httptest.NewRequest("POST", "/v1/responses/compact", nil)
	id, err = resolveGrokWSCacheIdentity(compactCtx, &Account{Platform: PlatformGrok}, []byte(`{invalid`), nil, "grok-4.6")
	require.NoError(t, err)
	require.Empty(t, id)
}
