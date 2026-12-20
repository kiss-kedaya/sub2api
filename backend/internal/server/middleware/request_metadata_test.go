package middleware

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type recordingLogSink struct {
	mu     sync.Mutex
	events []*logger.LogEvent
}

func (s *recordingLogSink) WriteLogEvent(event *logger.LogEvent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, event)
}

func (s *recordingLogSink) byMessage(msg string) []*logger.LogEvent {
	s.mu.Lock()
	defer s.mu.Unlock()
	var out []*logger.LogEvent
	for _, ev := range s.events {
		if ev != nil && ev.Message == msg {
			out = append(out, ev)
		}
	}
	return out
}

func TestNormalizeCorrelationIDRejectsControlChars(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
		ok    bool
	}{
		{name: "valid uuid", input: "cf929143-9048-445d-90ff-6b5a9ab3aa56", want: "cf929143-9048-445d-90ff-6b5a9ab3aa56", ok: true},
		{name: "trimmed spaces", input: "  req-123  ", want: "req-123", ok: true},
		{name: "empty", input: "   ", want: "", ok: false},
		{name: "too long", input: strings.Repeat("a", maxPersistentRequestIDBytes+1), want: strings.Repeat("a", maxPersistentRequestIDBytes+1), ok: false},
		{name: "crlf injection", input: "req-1\r\nforged:true", want: "", ok: false},
		{name: "newline only", input: "req-1\n", want: "", ok: false},
		{name: "carriage return", input: "req-1\r", want: "", ok: false},
		{name: "tab", input: "req\t1", want: "", ok: false},
		{name: "leading tab", input: "\treq-1", want: "", ok: false},
		{name: "nul byte", input: "req\x001", want: "", ok: false},
		{name: "unit separator", input: "req\x1f1", want: "", ok: false},
		{name: "del char", input: "req\x7f1", want: "", ok: false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := normalizeCorrelationID(tc.input)
			require.Equal(t, tc.ok, ok)
			require.Equal(t, tc.want, got)
		})
	}
}

func TestRequestLoggerAndClientRequestIDDropControlChars(t *testing.T) {
	gin.SetMode(gin.TestMode)
	logger.InitBootstrap()
	sink := &recordingLogSink{}
	logger.SetSink(sink)
	t.Cleanup(func() { logger.SetSink(nil) })

	router := gin.New()
	router.Use(ClientRequestID(), RequestLogger())
	router.GET("/test", func(c *gin.Context) {
		logger.FromContext(c.Request.Context()).Info("probe")
		clientID, _ := c.Request.Context().Value(ctxkey.ClientRequestID).(string)
		c.String(http.StatusOK, clientID)
	})

	req := httptest.NewRequest(http.MethodGet, "/test", nil)
	req.Header.Set(requestIDHeader, "bad\r\ninjected=1")
	req = req.WithContext(context.WithValue(req.Context(), ctxkey.ClientRequestID, "cid\t\x7fbad"))
	w := httptest.NewRecorder()
	router.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code)
	require.Len(t, w.Body.String(), 36)
	require.False(t, strings.ContainsAny(w.Body.String(), "\r\n\t\x7f"))

	entries := sink.byMessage("probe")
	require.Len(t, entries, 1)
	_, hasIncoming := entries[0].Fields["incoming_request_id"]
	require.False(t, hasIncoming, "control-char X-Request-ID must not be logged as incoming_request_id")
	require.Equal(t, w.Body.String(), entries[0].Fields["client_request_id"])
}
