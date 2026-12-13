//go:build unit

package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRequestTimingNoRecorderSkipsOutcomeAndPreservesBody(t *testing.T) {
	gin.SetMode(gin.TestMode)
	for _, tc := range []struct {
		name string
		mw   gin.HandlerFunc
	}{
		{"no_recorder", RequestTiming()},
		{"nil_recorder", RequestTiming(nil)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := gin.New()
			var tw *timingWriter
			r.Use(tc.mw)
			r.POST("/v1/responses", func(c *gin.Context) {
				var ok bool
				tw, ok = c.Writer.(*timingWriter)
				require.True(t, ok)
				require.True(t, tw.skipOutcome)
				c.Header("Content-Type", "text/event-stream")
				_, err := c.Writer.WriteString("data: {\"type\":\"response.output_text.delta\",\"delta\":\"hi\"}\n\n")
				require.NoError(t, err)
				_, err = c.Writer.Write([]byte("data: {\"type\":\"response.completed\"}\n\n"))
				require.NoError(t, err)
				c.Writer.Flush()
			})
			rec := httptest.NewRecorder()
			r.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/v1/responses", nil))
			require.Equal(t, http.StatusOK, rec.Code)
			require.Contains(t, rec.Body.String(), `"response.completed"`)
			require.Nil(t, tw.outcome)
		})
	}
}

func TestRequestTimingWithRecorderCapturesOutcomeViaWriteString(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := &diagnosticRecorder{}
	r := gin.New()
	r.Use(RequestTiming(rec))
	r.POST("/v1/responses", func(c *gin.Context) {
		c.Header("Content-Type", "text/event-stream")
		for _, line := range []string{
			"event: response.output_text.delta\n",
			"data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n",
			"\n",
		} {
			_, err := c.Writer.WriteString(line)
			require.NoError(t, err)
		}
		c.Writer.Flush()
		for _, line := range []string{
			"event: response.completed\n",
			"data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n",
			"\n",
		} {
			_, err := c.Writer.WriteString(line)
			require.NoError(t, err)
		}
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/responses", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Len(t, rec.rows, 1)
	require.Equal(t, "completed", rec.rows[0].Detail.Terminal)
	_, hasFlush := rec.rows[0].Detail.Events["first_output_flush"]
	require.True(t, hasFlush)
}

func TestRequestTimingDirectStreamOutcomeBypassesOutcomeObserver(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("completed_with_flush_bypasses_outcome_observer", func(t *testing.T) {
		rec := &diagnosticRecorder{}
		r := gin.New()
		r.Use(RequestTiming(rec))
		var tw *timingWriter
		r.POST("/v1/responses", func(c *gin.Context) {
			var ok bool
			tw, ok = c.Writer.(*timingWriter)
			require.True(t, ok)
			require.False(t, tw.skipOutcome)
			require.True(t, tw.EnableDirectStreamOutcome())

			c.Header("Content-Type", "text/event-stream")
			_, err := c.Writer.WriteString("data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\n")
			require.NoError(t, err)
			tw.MarkStreamTextDelta()
			c.Writer.Flush()

			_, err = c.Writer.Write([]byte("data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n"))
			require.NoError(t, err)
			c.Writer.Flush()
			tw.ReportStreamTerminal("completed")
		})
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/responses", nil))
		require.Equal(t, http.StatusOK, w.Code)
		require.Nil(t, tw.outcome, "OutcomeObserver must never be allocated when direct reporting is enabled")
		require.Len(t, rec.rows, 1)
		d := rec.rows[0].Detail
		require.Equal(t, "completed", d.Terminal)
		require.Equal(t, "completed", d.TerminalFlushed)
		require.Contains(t, d.Events, "first_output_flush")
		require.Contains(t, d.Events, "terminal_output_flush")
	})

	t.Run("unflushed_terminal_does_not_mark_terminal_flushed", func(t *testing.T) {
		rec := &diagnosticRecorder{}
		r := gin.New()
		r.Use(RequestTiming(rec))
		r.POST("/v1/responses", func(c *gin.Context) {
			tw, ok := c.Writer.(*timingWriter)
			require.True(t, ok)
			require.True(t, tw.EnableDirectStreamOutcome())
			c.Header("Content-Type", "text/event-stream")
			_, _ = c.Writer.WriteString("data: {\"type\":\"response.output_text.delta\",\"delta\":\"hello\"}\n\n")
			tw.MarkStreamTextDelta()
			tw.ReportStreamTerminal("completed")
		})
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/responses", nil))
		require.Len(t, rec.rows, 1)
		d := rec.rows[0].Detail
		require.Equal(t, "completed", d.Terminal)
		require.Empty(t, d.TerminalFlushed)
		require.NotContains(t, d.Events, "first_output_flush")
	})

	t.Run("failed_and_incomplete_terminals", func(t *testing.T) {
		for _, want := range []string{"failed", "incomplete"} {
			t.Run(want, func(t *testing.T) {
				rec := &diagnosticRecorder{}
				r := gin.New()
				r.Use(RequestTiming(rec))
				r.POST("/v1/responses", func(c *gin.Context) {
					tw, ok := c.Writer.(*timingWriter)
					require.True(t, ok)
					require.True(t, tw.EnableDirectStreamOutcome())
					c.Header("Content-Type", "text/event-stream")
					_, _ = c.Writer.WriteString("data: {\"type\":\"error\"}\n\n")
					c.Writer.Flush()
					tw.ReportStreamTerminal(want)
				})
				r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/responses", nil))
				require.Len(t, rec.rows, 1)
				require.Equal(t, want, rec.rows[0].Detail.Terminal)
				require.Equal(t, want, rec.rows[0].Detail.TerminalFlushed)
			})
		}
	})

	t.Run("disable_restores_outcome_observer_after_pre_output_failover", func(t *testing.T) {
		rec := &diagnosticRecorder{}
		r := gin.New()
		r.Use(RequestTiming(rec))
		r.POST("/v1/responses", func(c *gin.Context) {
			tw, ok := c.Writer.(*timingWriter)
			require.True(t, ok)
			require.True(t, tw.EnableDirectStreamOutcome())
			// Simulate pre-output failover restoring OutcomeObserver before error JSON.
			tw.DisableDirectStreamOutcome()
			c.JSON(http.StatusBadGateway, gin.H{"error": gin.H{"message": "upstream failed"}})
		})
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/responses", nil))
		require.Equal(t, http.StatusBadGateway, w.Code)
		require.Len(t, rec.rows, 1)
		require.Equal(t, "failed", rec.rows[0].Detail.Terminal)
	})

	t.Run("no_recorder_keeps_direct_enable_false", func(t *testing.T) {
		r := gin.New()
		r.Use(RequestTiming())
		r.POST("/v1/responses", func(c *gin.Context) {
			tw, ok := c.Writer.(*timingWriter)
			require.True(t, ok)
			require.False(t, tw.EnableDirectStreamOutcome())
			var _ service.StreamOutcomeReporter = tw
		})
		r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/v1/responses", nil))
	})
}
