package service

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type spyStreamOutcomeReporter struct {
	enabled         bool
	enableCalls     int
	disableCalls    int
	textDeltaCalls  int
	reportedTerms   []string
	allowEnableFunc func() bool
}

func (s *spyStreamOutcomeReporter) EnableDirectStreamOutcome() bool {
	s.enableCalls++
	if s.allowEnableFunc != nil && !s.allowEnableFunc() {
		return false
	}
	s.enabled = true
	return true
}

func (s *spyStreamOutcomeReporter) DisableDirectStreamOutcome() {
	s.disableCalls++
	s.enabled = false
}

func (s *spyStreamOutcomeReporter) MarkStreamTextDelta() {
	s.textDeltaCalls++
}

func (s *spyStreamOutcomeReporter) ReportStreamTerminal(terminal string) {
	s.reportedTerms = append(s.reportedTerms, terminal)
}

func TestDirectStreamOutcome_LifecycleAndPreOutputFailover(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("normal Anthropic stream marks text delta once and reports completed once", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		spy := &spyStreamOutcomeReporter{}
		SetStreamOutcomeReporter(c, spy)

		d := newDirectStreamOutcome(context.Background(), c, nil)
		d.Enable()
		require.True(t, spy.enabled)
		require.Equal(t, 1, spy.enableCalls)

		d.MarkOutputCommitted()
		d.ObserveAnthropicEvent(&apicompat.AnthropicStreamEvent{Type: "message_start"})
		require.Equal(t, 0, spy.textDeltaCalls)

		// Empty delta must not trigger first_output_flush text mark.
		d.ObserveAnthropicEvent(&apicompat.AnthropicStreamEvent{
			Type:  "content_block_delta",
			Delta: &apicompat.AnthropicDelta{Type: "thinking_delta", Thinking: "hmm"},
		})
		require.Equal(t, 0, spy.textDeltaCalls)

		// First visible text delta triggers MarkStreamTextDelta exactly once.
		d.ObserveAnthropicEvent(&apicompat.AnthropicStreamEvent{
			Type:  "content_block_delta",
			Delta: &apicompat.AnthropicDelta{Type: "text_delta", Text: "hello"},
		})
		d.ObserveAnthropicEvent(&apicompat.AnthropicStreamEvent{
			Type:  "content_block_delta",
			Delta: &apicompat.AnthropicDelta{Type: "text_delta", Text: " world"},
		})
		require.Equal(t, 1, spy.textDeltaCalls)

		d.ObserveAnthropicEvent(&apicompat.AnthropicStreamEvent{Type: "message_stop"})
		d.Finish()
		d.Finish() // idempotent
		require.Equal(t, []string{"completed"}, spy.reportedTerms)
		require.Equal(t, 0, spy.disableCalls)
	})

	t.Run("pre-output failover disables direct mode so next attempt stays observable", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		spy := &spyStreamOutcomeReporter{}
		SetStreamOutcomeReporter(c, spy)

		d := newDirectStreamOutcome(context.Background(), c, nil)
		d.Enable()
		require.True(t, spy.enabled)

		// Simulated pre-output error before any client write -> Finish() must disable.
		d.Finish()
		require.False(t, spy.enabled)
		require.Equal(t, 1, spy.disableCalls)
		require.Empty(t, spy.reportedTerms)
	})

	t.Run("mid-stream Responses failure reports failed terminal", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
		spy := &spyStreamOutcomeReporter{}
		SetStreamOutcomeReporter(c, spy)

		d := newDirectStreamOutcome(context.Background(), c, nil)
		d.Enable()
		d.MarkOutputCommitted()
		d.ObserveResponsesEvent(&apicompat.ResponsesStreamEvent{Type: "response.output_text.delta", Delta: "hi"})
		d.ObserveResponsesEvent(&apicompat.ResponsesStreamEvent{Type: "response.failed"})
		d.Finish()

		require.Equal(t, 1, spy.textDeltaCalls)
		require.Equal(t, []string{"failed"}, spy.reportedTerms)
	})

	t.Run("truncated stream without terminal frame reports incomplete", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)
		spy := &spyStreamOutcomeReporter{}
		SetStreamOutcomeReporter(c, spy)

		d := newDirectStreamOutcome(context.Background(), c, nil)
		d.Enable()
		d.MarkOutputCommitted()
		d.MarkExpectsTerminal()
		txt := "partial"
		d.ObserveChatChunk(apicompat.ChatCompletionsChunk{
			Choices: []apicompat.ChatChunkChoice{{Delta: apicompat.ChatDelta{Content: &txt}}},
		})
		d.Finish()

		require.Equal(t, 1, spy.textDeltaCalls)
		require.Equal(t, []string{"incomplete"}, spy.reportedTerms)
	})
}
