package service

import (
	"context"
	"net/http"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/apicompat"
	"github.com/Wei-Shaw/sub2api/internal/pkg/requesttiming"
	"github.com/gin-gonic/gin"
)

// directStreamOutcome coordinates StreamOutcomeReporter + requesttiming.Output
// for streaming handlers that already parse SSE frames, bypassing timingWriter's
// per-byte OutcomeObserver while keeping first_output_flush, Terminal, and
// pre-output failover disable semantics aligned.
type directStreamOutcome struct {
	reporter         StreamOutcomeReporter
	timingCtx        context.Context
	enabled          bool
	outputCommitted  bool
	textReported     bool
	expectsTerminal  bool
	sawCompleted     bool
	sawFailed        bool
	terminalReported bool
}

func newDirectStreamOutcome(ctx context.Context, c *gin.Context, resp *http.Response) *directStreamOutcome {
	timingCtx := ctx
	if c != nil && c.Request != nil && requesttiming.From(c.Request.Context()) != nil {
		timingCtx = c.Request.Context()
	}
	if timingCtx == nil {
		timingCtx = context.Background()
	}
	timingCtx = requesttiming.ResponseContext(timingCtx, resp)
	return &directStreamOutcome{
		reporter:  streamOutcomeReporterFromContext(c),
		timingCtx: timingCtx,
	}
}

func (d *directStreamOutcome) Enable() {
	if d == nil || d.enabled || d.reporter == nil {
		return
	}
	d.enabled = d.reporter.EnableDirectStreamOutcome()
}

func (d *directStreamOutcome) Disable() {
	if d == nil || !d.enabled {
		return
	}
	d.reporter.DisableDirectStreamOutcome()
	d.enabled = false
}

func (d *directStreamOutcome) MarkOutputCommitted() {
	if d != nil {
		d.outputCommitted = true
	}
}

func (d *directStreamOutcome) MarkTextDelta() {
	if d == nil || d.textReported || !d.enabled {
		return
	}
	d.reporter.MarkStreamTextDelta()
	d.textReported = true
}

func (d *directStreamOutcome) MarkExpectsTerminal() {
	if d != nil {
		d.expectsTerminal = true
	}
}

func (d *directStreamOutcome) MarkCompleted() {
	if d != nil {
		d.expectsTerminal = true
		d.sawCompleted = true
	}
}

func (d *directStreamOutcome) MarkFailed() {
	if d != nil {
		d.expectsTerminal = true
		d.sawFailed = true
	}
}

func (d *directStreamOutcome) ObserveEvent(eventType string) {
	if d == nil || eventType == "" {
		return
	}
	switch eventType {
	case "[DONE]", "response.completed", "response.done", "message_stop":
		d.expectsTerminal = true
		d.sawCompleted = true
	case "response.failed", "response.incomplete", "response.cancelled", "response.canceled", "error":
		d.expectsTerminal = true
		d.sawFailed = true
	case "message_start", "message_delta":
		d.expectsTerminal = true
	default:
		if strings.HasPrefix(eventType, "response.") {
			d.expectsTerminal = true
		}
	}
}

func (d *directStreamOutcome) ObserveChatChunk(chunk apicompat.ChatCompletionsChunk) {
	if d == nil || d.textReported || !d.enabled {
		return
	}
	for i := range chunk.Choices {
		if chunk.Choices[i].Delta.Content != nil && *chunk.Choices[i].Delta.Content != "" {
			d.MarkTextDelta()
			return
		}
	}
}

func (d *directStreamOutcome) ObserveResponsesEvent(evt *apicompat.ResponsesStreamEvent) {
	if d == nil || evt == nil {
		return
	}
	d.ObserveEvent(evt.Type)
	if evt.Type == "response.output_text.delta" && evt.Delta != "" {
		d.MarkTextDelta()
	}
}

func (d *directStreamOutcome) ObserveAnthropicEvent(evt *apicompat.AnthropicStreamEvent) {
	if d == nil || evt == nil {
		return
	}
	d.ObserveEvent(evt.Type)
	if evt.Type == "content_block_delta" && evt.Delta != nil && evt.Delta.Text != "" {
		d.MarkTextDelta()
	}
}

func (d *directStreamOutcome) ReportTerminalOnce() {
	if d == nil || d.terminalReported {
		return
	}
	terminal := ""
	switch {
	case d.sawFailed:
		terminal = "failed"
	case d.sawCompleted:
		terminal = "completed"
	case d.expectsTerminal:
		terminal = "incomplete"
	}
	if terminal == "" {
		return
	}
	d.terminalReported = true
	requesttiming.Output(d.timingCtx, false, false, terminal)
	if d.enabled && d.reporter != nil {
		d.reporter.ReportStreamTerminal(terminal)
	}
}

func (d *directStreamOutcome) Finish() {
	if d == nil || !d.enabled {
		return
	}
	if d.sawFailed || d.sawCompleted || d.expectsTerminal {
		d.ReportTerminalOnce()
		return
	}
	if !d.outputCommitted {
		d.reporter.DisableDirectStreamOutcome()
		d.enabled = false
	}
}
