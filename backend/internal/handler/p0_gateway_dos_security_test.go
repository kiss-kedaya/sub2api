//go:build unit

package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/zerooutputdiag"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func TestH3H4_ValidateOpenAIJSONModelRejectsDeepNestingAndOverlongModel(t *testing.T) {
	gin.SetMode(gin.TestMode)

	callValidate := func(body []byte, useTop bool) (string, bool, int, string) {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", strings.NewReader(string(body)))
		c.Request.Header.Set("Content-Type", "application/json")
		var gotStatus int
		var gotMsg string
		model, ok := validateOpenAIJSONModel(c, zap.NewNop(), body, useTop, false, func(c *gin.Context, status int, errType, message string) {
			gotStatus = status
			gotMsg = message
			c.JSON(status, gin.H{"error": gin.H{"type": errType, "message": message}})
		})
		return model, ok, gotStatus, gotMsg
	}

	// H3: deeply nested JSON rejected cleanly without stack overflow.
	deepBody := []byte(`{"model":"gpt-5","x":` + strings.Repeat("[", 10005) + "1" + strings.Repeat("]", 10005) + `}`)
	for _, useTop := range []bool{false, true} {
		_, ok, status, _ := callValidate(deepBody, useTop)
		require.False(t, ok)
		require.Equal(t, http.StatusBadRequest, status)
	}

	// H4: boundary 256 bytes allowed; 257 bytes rejected with HTTP 400.
	okModel := strings.Repeat("a", service.MaxGatewayModelNameLength)
	okBody, err := json.Marshal(map[string]any{"model": okModel})
	require.NoError(t, err)
	gotModel, ok, _, _ := callValidate(okBody, false)
	require.True(t, ok)
	require.Equal(t, okModel, gotModel)

	tooLongModel := strings.Repeat("a", service.MaxGatewayModelNameLength+1)
	tooLongBody, err := json.Marshal(map[string]any{"model": tooLongModel})
	require.NoError(t, err)
	_, ok, status, msg := callValidate(tooLongBody, false)
	require.False(t, ok)
	require.Equal(t, http.StatusBadRequest, status)
	require.Equal(t, service.ErrModelNameTooLong.Error(), msg)

	// Invalid UTF-8 JSON must fail closed at ingress with HTTP 400 (never reach upstream Forward as 502).
	invalidUTF8 := []byte("{\"model\":\"deepseek-flash\",\"input\":\"bad\xffbyte\"}")
	for _, useTop := range []bool{false, true} {
		_, ok, status, msg := callValidate(invalidUTF8, useTop)
		require.False(t, ok)
		require.Equal(t, http.StatusBadRequest, status)
		require.Equal(t, "Request body must be valid UTF-8", msg)
	}
}

func TestH4_AsyncImageHandlerGrokRejectsOverlongModel(t *testing.T) {
	gin.SetMode(gin.TestMode)
	h := &AsyncImageHandler{openAI: &OpenAIGatewayHandler{gatewayService: &service.OpenAIGatewayService{}}}
	tooLongModel := strings.Repeat("g", service.MaxGatewayModelNameLength+1)
	body, err := json.Marshal(map[string]any{"model": tooLongModel, "prompt": "cat"})
	require.NoError(t, err)

	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(string(body)))
	c.Request.Header.Set("Content-Type", "application/json")

	require.ErrorIs(t, h.validateRequest(c, service.PlatformGrok, body), service.ErrModelNameTooLong)
}

func TestH1_OpenAIWSTurnZeroOutputCapturesIsolatedPerTurn(t *testing.T) {
	caps := newOpenAIWSTurnZeroOutputCaptures()
	defer caps.discardAll()

	acc := &service.Account{
		ID: 42,
		Extra: map[string]any{
			service.AccountExtraRelayKeepaliveEvents: []any{"custom.heartbeat"},
		},
	}

	cap1 := caps.reset(1, acc)
	require.NotNil(t, cap1)
	cap1.ResetNonHTTPAttempt(acc.ID)
	cap1.MarkNonHTTPRequestWritten()
	cap1.ObserveNonHTTPPayload("response.created", []byte(`{"type":"response.created"}`))

	// Turn 2 gets an isolated fresh capture; custom relay keepalive stays at "none".
	cap2 := caps.ensure(2, acc)
	require.NotNil(t, cap2)
	require.NotSame(t, cap1, cap2)
	cap2.ResetNonHTTPAttempt(acc.ID)
	cap2.MarkNonHTTPRequestWritten()
	cap2.ObserveNonHTTPFrame("custom.heartbeat", false)

	taken1 := caps.take(1)
	require.Same(t, cap1, taken1)
	snap1 := taken1.Snapshot(0, false)
	require.NotNil(t, snap1)
	require.True(t, snap1.RequestWritten)
	require.Equal(t, zerooutputdiag.UpstreamProgressAccepted, snap1.UpstreamProgress)
	taken1.Discard()

	taken2 := caps.take(2)
	require.Same(t, cap2, taken2)
	snap2 := taken2.Snapshot(0, false)
	require.NotNil(t, snap2)
	require.True(t, snap2.RequestWritten)
	require.Equal(t, zerooutputdiag.UpstreamProgressNone, snap2.UpstreamProgress)
	taken2.Discard()
}
