package handler

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAutomationStreamSuccessRequiresProtocolTerminal(t *testing.T) {
	for _, tc := range []struct {
		name, payload   string
		success, failed bool
	}{
		{"EOF after tokens", "data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\n", false, false},
		{"DONE alone", "data: [DONE]\n\n", false, false},
		{"responses terminal", "data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n", true, false},
		{"terminal then error", "data: {\"type\":\"message_stop\"}\n\ndata: {\"type\":\"error\",\"error\":{\"message\":\"EOF\"}}\n\n", true, true},
		{"chat terminal", "data: {\"choices\":[{\"finish_reason\":\"tool_calls\"}]}\n\n", true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			w := &automationObserverWriter{}
			for _, part := range []string{tc.payload[:len(tc.payload)/2], tc.payload[len(tc.payload)/2:]} {
				w.observe([]byte(part))
			}
			require.Equal(t, tc.success, w.terminal)
			require.Equal(t, tc.failed, w.failed)
		})
	}
}
func TestAutomationNonstreamRejectsErrorEnvelopeAndEmptySuccess(t *testing.T) {
	require.False(t, automationNonstreamSuccess([]byte(`{"error":{"message":"failure"}}`)))
	require.False(t, automationNonstreamSuccess([]byte(`{"object":"response","status":"incomplete","output":[{}]}`)))
	require.True(t, automationNonstreamSuccess([]byte(`{"object":"response","status":"completed","output":[{}]}`)))
}

func TestAutomationLineMayMatterIgnoresObjectKeyMatches(t *testing.T) {
	// Streaming tool-call deltas contain the JSON key "tool_calls":[...]; it must
	// not trigger json.Unmarshal on every delta chunk.
	require.False(t, automationLineMayMatter([]byte(`{"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"{\"k\":\"v\"}"}}]}}]}`)))
	require.False(t, automationLineMayMatter([]byte(`{"choices":[{"delta":{"tool_calls" : []}}]}`)))
	require.False(t, automationLineMayMatter([]byte(`{"stop":true,"length":10,"function_call":{"name":"f"}}`)))

	// Actual terminal values and "error" keys (case-insensitive) / \u escapes must still trigger.
	require.True(t, automationLineMayMatter([]byte(`{"choices":[{"finish_reason":"tool_calls"}]}`)))
	require.True(t, automationLineMayMatter([]byte(`{"choices":[{"finish_reason":"stop"}]}`)))
	require.True(t, automationLineMayMatter([]byte(`{"choices":[{"finish_reason":"tool_\u0063alls"}]}`)))
	require.True(t, automationLineMayMatter([]byte(`{"error":{"message":"boom"}}`)))
	require.True(t, automationLineMayMatter([]byte(`{"ERROR":{"message":"boom"}}`)))
	require.True(t, automationLineMayMatter([]byte(`{"type":"error"}`)))
	require.True(t, automationLineMayMatter([]byte(`{"type":"response.completed","response":{"status":"completed"}}`)))
}

func TestOpsAutomationObserverSkipsWrappingWhenDisabled(t *testing.T) {
	gin.SetMode(gin.TestMode)
	engine := service.NewOpsAutomationService(nil, nil, nil, nil)
	require.False(t, engine.NeedsObservation())

	r := gin.New()
	var wrapped bool
	r.Use(OpsAutomationObserver(engine))
	r.POST("/v1/chat/completions", func(c *gin.Context) {
		_, wrapped = c.Writer.(*automationObserverWriter)
		c.String(http.StatusOK, "ok")
	})

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	require.False(t, wrapped)
}
