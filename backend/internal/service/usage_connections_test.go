//go:build unit

package service

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/requesttiming"
	"github.com/stretchr/testify/require"
)

func TestParseConnectionTraceRetentionDays(t *testing.T) {
	cases := []struct {
		raw  string
		want int
	}{
		{"", 1},
		{"   ", 1},
		{"abc", 1},
		{"0", 1},
		{"-3", 1},
		{"1", 1},
		{"2", 2},
		{"7", 7},
		{"30", 30},
		{"31", 30},
		{"365", 30},
	}
	for _, tc := range cases {
		require.Equal(t, tc.want, ParseConnectionTraceRetentionDays(tc.raw), "raw=%q", tc.raw)
	}
}

func TestParseConnectionTraceOKSampleRate(t *testing.T) {
	cases := []struct {
		raw  string
		want float64
	}{
		{"", DefaultConnectionTraceOKSampleRate},
		{"  ", DefaultConnectionTraceOKSampleRate},
		{"bad", DefaultConnectionTraceOKSampleRate},
		{"NaN", DefaultConnectionTraceOKSampleRate},
		{"+Inf", DefaultConnectionTraceOKSampleRate},
		{"-Inf", DefaultConnectionTraceOKSampleRate},
		{"-0.2", 0},
		{"0", 0},
		{"0.05", 0.05},
		{"0.5", 0.5},
		{"1", 1},
		{"1.5", 1},
	}
	for _, tc := range cases {
		require.Equal(t, tc.want, ParseConnectionTraceOKSampleRate(tc.raw), "raw=%q", tc.raw)
	}
}

func cleanOKConnectionTrace() ConnectionTrace {
	return ConnectionTrace{
		TraceID:   "11111111-1111-1111-1111-111111111111",
		StartedAt: time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC),
		Detail: requesttiming.Snapshot{
			Version:   1,
			TraceID:   "11111111-1111-1111-1111-111111111111",
			StartedAt: time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC),
			Status:    http.StatusOK,
			TotalMS:   120,
			Terminal:  "completed",
			Attempts: []requesttiming.Attempt{
				{Kind: "egress", Parent: 0, Number: 1, Status: http.StatusOK, Terminal: "completed"},
				{Kind: "http", Parent: 1, Number: 2, Status: http.StatusOK, Terminal: "completed"},
			},
			Events: map[string]float64{},
			Spans:  []requesttiming.Span{},
		},
	}
}

func TestShouldRecordConnectionTrace_SamplingBoundaries(t *testing.T) {
	clean := cleanOKConnectionTrace()

	require.False(t, MustRetainConnectionTrace(clean), "normal egress+http 200 pair must be sampleable")
	require.False(t, ShouldRecordConnectionTrace(clean, 0.0, func() float64 { return 0.0 }))
	require.True(t, ShouldRecordConnectionTrace(clean, 1.0, func() float64 { return 0.999999 }))
	require.True(t, ShouldRecordConnectionTrace(clean, 0.05, func() float64 { return 0.049 }))
	require.False(t, ShouldRecordConnectionTrace(clean, 0.05, func() float64 { return 0.05 }))

	// Normal SSE cleanup after completed stream must still be sampleable.
	cleanup := cleanOKConnectionTrace()
	cleanup.Detail.Attempts[0].Error = "canceled"
	cleanup.Detail.Attempts[0].CleanupCanceled = true
	require.False(t, MustRetainConnectionTrace(cleanup))
}

func TestMustRetainConnectionTrace_AbnormalAndRetryAlwaysKept(t *testing.T) {
	cases := []struct {
		name   string
		mutate func(*ConnectionTrace)
	}{
		{"status 0", func(tr *ConnectionTrace) { tr.Detail.Status = 0 }},
		{"status 401", func(tr *ConnectionTrace) { tr.Detail.Status = http.StatusUnauthorized }},
		{"status 403", func(tr *ConnectionTrace) { tr.Detail.Status = http.StatusForbidden }},
		{"status 429", func(tr *ConnectionTrace) { tr.Detail.Status = http.StatusTooManyRequests }},
		{"status 499", func(tr *ConnectionTrace) { tr.Detail.Status = 499 }},
		{"status 500", func(tr *ConnectionTrace) { tr.Detail.Status = http.StatusInternalServerError }},
		{"status 502", func(tr *ConnectionTrace) { tr.Detail.Status = http.StatusBadGateway }},
		{"slow request exact 3000ms", func(tr *ConnectionTrace) { tr.Detail.TotalMS = ConnectionTraceSlowRequestMS }},
		{"client disconnect", func(tr *ConnectionTrace) { tr.Detail.ClientDisconnect = true }},
		{"downstream error", func(tr *ConnectionTrace) { tr.Detail.DownstreamError = true }},
		{"canceled", func(tr *ConnectionTrace) { tr.Detail.Canceled = true }},
		{"truncated", func(tr *ConnectionTrace) { tr.Detail.Truncated = true }},
		{"auth rejection", func(tr *ConnectionTrace) { tr.Detail.AuthRejection = "INVALID_API_KEY" }},
		{"network error", func(tr *ConnectionTrace) { tr.NetworkError = "timeout" }},
		{"error log id", func(tr *ConnectionTrace) { tr.ErrorLogID = 9 }},
		{"outcome failed", func(tr *ConnectionTrace) { tr.Detail.Outcome = "failed" }},
		{"terminal failed on 200 SSE", func(tr *ConnectionTrace) { tr.Detail.Terminal = "failed" }},
		{"terminal flushed incomplete", func(tr *ConnectionTrace) { tr.Detail.TerminalFlushed = "incomplete" }},
		{"failover two root egress attempts", func(tr *ConnectionTrace) {
			tr.Detail.Attempts = append(tr.Detail.Attempts, requesttiming.Attempt{Kind: "egress", Parent: 0, Number: 3, Status: 200})
		}},
		{"retry two child http attempts under same parent", func(tr *ConnectionTrace) {
			tr.Detail.Attempts = append(tr.Detail.Attempts, requesttiming.Attempt{Kind: "http", Parent: 1, Number: 3, Status: 200})
		}},
		{"single attempt upstream 503 recovered", func(tr *ConnectionTrace) {
			tr.Detail.Attempts[0].Status = http.StatusServiceUnavailable
		}},
		{"single attempt transport error", func(tr *ConnectionTrace) {
			tr.Detail.Attempts[0].Error = "timeout"
		}},
		{"single attempt terminal failed", func(tr *ConnectionTrace) {
			tr.Detail.Attempts[0].Terminal = "failed"
		}},
		{"multiple routes", func(tr *ConnectionTrace) {
			tr.Detail.Routes = []requesttiming.RouteObservation{
				{Phase: "dispatch", Status: 200},
				{Phase: "fallback", Status: 200},
			}
		}},
		{"route error", func(tr *ConnectionTrace) {
			tr.Detail.Routes = []requesttiming.RouteObservation{{Phase: "dispatch", Error: "timeout"}}
		}},
		{"route 429", func(tr *ConnectionTrace) {
			tr.Detail.Routes = []requesttiming.RouteObservation{{Phase: "dispatch", Status: http.StatusTooManyRequests}}
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr := cleanOKConnectionTrace()
			tc.mutate(&tr)
			require.True(t, ShouldRecordConnectionTrace(tr, 0.0, func() float64 { return 0.99 }))
		})
	}
}

func TestConnectionTraceDetailJSONSlimming(t *testing.T) {
	full := cleanOKConnectionTrace().Detail
	full.TraceID = ""
	full.StartedAt = time.Time{}

	raw, err := json.Marshal(full)
	require.NoError(t, err)
	s := string(raw)

	require.NotContains(t, s, `"trace_id"`)
	require.NotContains(t, s, `"started_at"`)
	require.NotContains(t, s, `"client_disconnect"`)
	require.NotContains(t, s, `"canceled"`)
	require.NotContains(t, s, `"truncated"`)
	require.NotContains(t, s, `"downstream_error"`)
	require.NotContains(t, s, `"body_complete"`)
	require.NotContains(t, s, `"spans"`)
	require.NotContains(t, s, `"events"`)
	require.NotContains(t, s, `"proxy_id"`)
	require.NotContains(t, s, `"body_eof"`)
	require.Contains(t, s, `"version":1`)
	require.Contains(t, s, `"status":200`)
	require.Contains(t, s, `"downstream_bytes":0`)
	require.Contains(t, s, `"terminal":"completed"`)

	// Legacy un-trimmed payload baseline (~420+ bytes) vs slimmed payload must drop markedly.
	const legacySample = `{"client_disconnect":false,"version":1,"trace_id":"11111111-1111-1111-1111-111111111111","started_at":"2026-12-20T10:00:00Z","total_ms":120,"status":200,"canceled":false,"truncated":false,"body_bytes":0,"body_expected":0,"body_complete":false,"body_read_ms":0,"downstream_bytes":0,"downstream_write_ms":0,"downstream_error":false,"terminal":"completed","events":{},"spans":[],"attempts":[{"route":{"transport":"","endpoint":"","request_format":"","response_format":""},"kind":"egress","number":1,"account_id":0,"proxy_id":0,"start_ms":0,"end_ms":null,"status":200,"reused":null,"request_bytes":0,"response_bytes":0,"body_eof":false,"events":{}}]}`
	require.Less(t, len(raw), len(legacySample)-180, "slimmed JSON=%s", s)
}
