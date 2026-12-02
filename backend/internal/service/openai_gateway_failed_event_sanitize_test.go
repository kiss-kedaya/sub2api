//go:build unit

package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"github.com/tidwall/gjson"
)

type wsMisalignmentCaptureConn struct {
	writtenType    coderws.MessageType
	writtenPayload []byte
}

func (w *wsMisalignmentCaptureConn) Read(context.Context) (coderws.MessageType, []byte, error) {
	return coderws.MessageText, nil, nil
}

func (w *wsMisalignmentCaptureConn) Write(_ context.Context, msgType coderws.MessageType, payload []byte) error {
	w.writtenType = msgType
	w.writtenPayload = append([]byte(nil), payload...)
	return nil
}

func (w *wsMisalignmentCaptureConn) Close(coderws.StatusCode, string) error { return nil }
func (w *wsMisalignmentCaptureConn) CloseNow() error                        { return nil }
func (w *wsMisalignmentCaptureConn) SetReadLimit(int64)                     {}

func TestOpenAIWSClientFrameConnWriteFrameStripsMisalignment(t *testing.T) {
	for _, tc := range []struct {
		name    string
		msgType coderws.MessageType
		payload string
		path    string
	}{
		{
			name:    "text_response_failed",
			msgType: coderws.MessageText,
			payload: `{"type":"response.failed","response":{"status":"failed","error":{"code":"misalignment_policy_violation","message":"blocked","misalignment":{"detailed_explanation":"tenant-a secret"}}}}`,
			path:    "response.error.misalignment",
		},
		{
			name:    "binary_error",
			msgType: coderws.MessageBinary,
			payload: `{"type":"error","error":{"code":"misalignment_policy_violation","message":"blocked","misalignment":{"detailed_explanation":"tenant-a secret"}}}`,
			path:    "error.misalignment",
		},
		{
			name:    "text_completed_failed_terminal",
			msgType: coderws.MessageText,
			payload: `{"type":"response.completed","response":{"status":"failed","error":{"code":"misalignment_policy_violation","message":"blocked","misalignment":{"detailed_explanation":"tenant-a secret"}}}}`,
			path:    "response.error.misalignment",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			capture := &wsMisalignmentCaptureConn{}
			frameConn := &openAIWSClientFrameConn{conn: capture}
			err := frameConn.WriteFrame(context.Background(), tc.msgType, []byte(tc.payload))
			require.NoError(t, err)
			require.Equal(t, tc.msgType, capture.writtenType)
			require.False(t, gjson.GetBytes(capture.writtenPayload, tc.path).Exists())
			require.NotContains(t, string(capture.writtenPayload), "tenant-a secret")
		})
	}
}

func TestSanitizeOpenAIResponseFailedEventStripsSafetyReviewDetails(t *testing.T) {
	payload := []byte(`{"type":"response.failed","sequence_number":3,"response":{"id":"resp_1","status":"failed","error":{"type":"invalid_request_error","code":"misalignment_policy_violation","message":"This request was blocked by our safety systems.","misalignment":{"detailed_explanation":"another user's private project summary","steer":{"message":"another user's private instruction"}}}}}`)

	for _, redact := range []bool{true, false} {
		name := "redact=true"
		if !redact {
			name = "redact=false"
		}
		t.Run(name, func(t *testing.T) {
			out, changed := sanitizeOpenAIResponseFailedEventForClientWithRedaction(payload, "response.failed", false, redact)
			require.True(t, changed)
			require.False(t, gjson.GetBytes(out, "response.error.misalignment").Exists())
			require.Equal(t, "misalignment_policy_violation", gjson.GetBytes(out, "response.error.code").String())
			require.Equal(t, "This request was blocked by our safety systems.", gjson.GetBytes(out, "response.error.message").String())
			require.NotContains(t, string(out), "another user's private")
		})
	}
}

func TestSanitizeOpenAIErrorEventStripsSafetyReviewDetails(t *testing.T) {
	payload := []byte(`{"type":"error","sequence_number":3,"error":{"type":"invalid_request_error","code":"misalignment_policy_violation","message":"This request was blocked by our safety systems.","misalignment":{"detailed_explanation":"another user's private project summary"}}}`)

	for _, redact := range []bool{true, false} {
		name := "redact=true"
		if !redact {
			name = "redact=false"
		}
		t.Run(name, func(t *testing.T) {
			out, changed := sanitizeOpenAIResponseFailedEventForClientWithRedaction(payload, "error", false, redact)
			require.True(t, changed)
			require.False(t, gjson.GetBytes(out, "error.misalignment").Exists())
			require.Equal(t, "misalignment_policy_violation", gjson.GetBytes(out, "error.code").String())
			require.Equal(t, "This request was blocked by our safety systems.", gjson.GetBytes(out, "error.message").String())
			require.NotContains(t, string(out), "another user's private")
		})
	}
}

func TestSanitizeOpenAIFailedEventWithoutReviewDetailsIsUnchanged(t *testing.T) {
	payload := []byte(`{"type":"response.failed","response":{"status":"failed","error":{"type":"server_error","code":"upstream_error","message":"Upstream response failed"}}}`)

	out, changed := sanitizeOpenAIResponseFailedEventForClient(payload, "response.failed", false)
	require.False(t, changed)
	require.JSONEq(t, string(payload), string(out))
}

func TestSanitizeOpenAIResponseFailedEventStripsEscapedMisalignmentKey(t *testing.T) {
	payload := []byte(`{"type":"error","error":{"code":"misalignment_policy_violation","message":"blocked","\u006disalignment":{"detailed_explanation":"secret cross-tenant text"}}}`)

	out, changed := sanitizeOpenAIResponseFailedEventForClientWithRedaction(payload, "error", false, false)
	require.True(t, changed)
	require.False(t, gjson.GetBytes(out, "error.misalignment").Exists())
	require.NotContains(t, string(out), "secret cross-tenant text")
	require.Equal(t, "misalignment_policy_violation", gjson.GetBytes(out, "error.code").String())
}

func TestSanitizeClientUpstreamErrorBodyStripsMisalignmentEvenWhenGroupRedactionDisabled(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	req := httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	req = req.WithContext(context.WithValue(req.Context(), ctxkey.Group, &Group{RedactUpstreamErrors: false}))
	c.Request = req
	require.False(t, ContextShouldRedactUpstreamErrors(c))

	body := []byte(`{"id":"resp_1","status":"failed","error":{"type":"invalid_request_error","code":"misalignment_policy_violation","message":"blocked","misalignment":{"detailed_explanation":"cross-tenant secret"}}}`)
	out := sanitizeClientUpstreamErrorBodyForContext(c, http.StatusOK, body)
	require.False(t, gjson.GetBytes(out, "error.misalignment").Exists())
	require.Equal(t, "misalignment_policy_violation", gjson.GetBytes(out, "error.code").String())
	require.NotContains(t, string(out), "cross-tenant secret")
}
