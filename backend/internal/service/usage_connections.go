package service

import (
	"context"
	"fmt"
	"math"
	"math/rand/v2"
	"net/http"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/requesttiming"
)

const (
	// DefaultConnectionTraceRetentionDays is the single source of truth for how
	// long request_connection_traces rows are retained and advertised in API responses.
	// ip_whitelist_assist already falls back to audit_logs over a 30d window when
	// traces are absent, so 1 day keeps hot-table disk bounded safely.
	DefaultConnectionTraceRetentionDays = 1
	MinConnectionTraceRetentionDays     = 1
	MaxConnectionTraceRetentionDays     = 30

	// DefaultConnectionTraceOKSampleRate retains 5% of clean HTTP 200 traces while
	// keeping 100% of errors, auth rejections, slow requests, disconnects, and retries.
	DefaultConnectionTraceOKSampleRate = 0.05
	ConnectionTraceSlowRequestMS       = 3000.0

	connectionTraceRetentionDaysEnv = "TRACE_RETENTION_DAYS"
	connectionTraceOKSampleRateEnv  = "TRACE_OK_SAMPLE_RATE"
)

var (
	connectionTraceConfigOnce sync.Once
	cachedTraceRetentionDays  int
	cachedTraceOKSampleRate   float64
)

func loadConnectionTraceConfig() {
	connectionTraceConfigOnce.Do(func() {
		cachedTraceRetentionDays = ParseConnectionTraceRetentionDays(os.Getenv(connectionTraceRetentionDaysEnv))
		cachedTraceOKSampleRate = ParseConnectionTraceOKSampleRate(os.Getenv(connectionTraceOKSampleRateEnv))
	})
}

// ParseConnectionTraceRetentionDays parses TRACE_RETENTION_DAYS, falling back to
// DefaultConnectionTraceRetentionDays on empty/invalid values and clamping valid
// integers to [1, 30].
func ParseConnectionTraceRetentionDays(raw string) int {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultConnectionTraceRetentionDays
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return DefaultConnectionTraceRetentionDays
	}
	if v < MinConnectionTraceRetentionDays {
		return MinConnectionTraceRetentionDays
	}
	if v > MaxConnectionTraceRetentionDays {
		return MaxConnectionTraceRetentionDays
	}
	return v
}

// ParseConnectionTraceOKSampleRate parses TRACE_OK_SAMPLE_RATE, falling back to
// DefaultConnectionTraceOKSampleRate on empty/non-finite/invalid values and
// clamping valid numbers to [0.0, 1.0].
func ParseConnectionTraceOKSampleRate(raw string) float64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return DefaultConnectionTraceOKSampleRate
	}
	v, err := strconv.ParseFloat(raw, 64)
	if err != nil || math.IsNaN(v) || math.IsInf(v, 0) {
		return DefaultConnectionTraceOKSampleRate
	}
	if v < 0 {
		return 0
	}
	if v > 1 {
		return 1
	}
	return v
}

// ConnectionTraceRetentionDays returns the process-cached retention window in days.
func ConnectionTraceRetentionDays() int {
	loadConnectionTraceConfig()
	return cachedTraceRetentionDays
}

// ConnectionTraceOKSampleRate returns the process-cached clean-200 sample rate.
func ConnectionTraceOKSampleRate() float64 {
	loadConnectionTraceConfig()
	return cachedTraceOKSampleRate
}

// MustRetainConnectionTrace reports whether a trace carries an error, slow
// latency, disconnect, rejection, retry, or failover signal and must bypass
// healthy-200 sampling.
func MustRetainConnectionTrace(record ConnectionTrace) bool {
	d := record.Detail
	if d.Status != http.StatusOK {
		return true
	}
	if d.TotalMS >= ConnectionTraceSlowRequestMS {
		return true
	}
	if d.ClientDisconnect || d.DownstreamError || d.Canceled || d.Truncated {
		return true
	}
	if d.AuthRejection != "" || record.NetworkError != "" || record.ErrorLogID > 0 || record.ErrorType != "" || record.ErrorStatus > 0 {
		return true
	}
	if d.Outcome != "" && d.Outcome != "completed" {
		return true
	}
	if d.Terminal != "" && d.Terminal != "completed" {
		return true
	}
	if d.TerminalFlushed != "" && d.TerminalFlushed != "completed" {
		return true
	}
	if len(d.Routes) > 1 {
		return true
	}
	for _, r := range d.Routes {
		if r.Error != "" || r.Status >= http.StatusBadRequest {
			return true
		}
	}
	rootAttempts := 0
	for i, a := range d.Attempts {
		if a.Status >= http.StatusBadRequest {
			return true
		}
		if a.Error != "" && !a.CleanupCanceled {
			return true
		}
		if a.Terminal != "" && a.Terminal != "completed" {
			return true
		}
		if a.Parent == 0 {
			rootAttempts++
			if rootAttempts > 1 {
				return true
			}
		} else {
			for j := i + 1; j < len(d.Attempts); j++ {
				if d.Attempts[j].Parent == a.Parent {
					return true
				}
			}
		}
	}
	return false
}

// ShouldRecordConnectionTrace keeps every abnormal/slow/retried trace and
// samples clean HTTP 200 traces at sampleRate in [0.0, 1.0].
func ShouldRecordConnectionTrace(record ConnectionTrace, sampleRate float64, roll func() float64) bool {
	if MustRetainConnectionTrace(record) {
		return true
	}
	if sampleRate <= 0 {
		return false
	}
	if sampleRate >= 1 {
		return true
	}
	if roll == nil {
		roll = rand.Float64
	}
	return roll() < sampleRate
}

// ConnectionTrace is independent of billing: zero-usage HTTP requests must
// remain diagnosable. It contains no bodies, credentials or raw transport errors.
type ConnectionTrace struct {
	ErrorLogID      int64                  `json:"error_log_id"`
	ErrorType       string                 `json:"error_type"`
	ErrorStatus     int                    `json:"error_status"`
	Source          string                 `json:"source"`
	Host            string                 `json:"host"`
	Scheme          string                 `json:"scheme"`
	Method          string                 `json:"method"`
	HTTPVersion     string                 `json:"http_version"`
	TLSVersion      string                 `json:"tls_version"`
	UpstreamStatus  string                 `json:"upstream_status"`
	NetworkError    string                 `json:"network_error"`
	TraceID         string                 `json:"trace_id"`
	RequestID       string                 `json:"request_id"`
	ClientRequestID string                 `json:"client_request_id"`
	UserID          int64                  `json:"user_id"`
	APIKeyID        int64                  `json:"api_key_id"`
	AccountID       int64                  `json:"account_id"`
	GroupID         int64                  `json:"group_id"`
	Model           string                 `json:"model"`
	Path            string                 `json:"path"`
	ClientIP        string                 `json:"client_ip"`
	UserAgent       string                 `json:"user_agent"`
	Stream          bool                   `json:"stream"`
	StartedAt       time.Time              `json:"started_at"`
	UserName        string                 `json:"user_name"`
	UserEmail       string                 `json:"user_email"`
	APIKeyName      string                 `json:"api_key_name"`
	AccountName     string                 `json:"account_name"`
	GroupName       string                 `json:"group_name"`
	State           string                 `json:"state"`
	Legacy          bool                   `json:"legacy"`
	Detail          requesttiming.Snapshot `json:"detail"`
}

type ConnectionTraceFilter struct {
	Host, Source                         string
	Start, End                           time.Time
	UserID, APIKeyID, AccountID, GroupID int64
	Model, RequestID, ClientIP, State    string
	Page, PageSize                       int
}

type ConnectionTraceList struct {
	Items         []ConnectionTrace `json:"items"`
	HasMore       bool              `json:"has_more"`
	Page          int               `json:"page"`
	PageSize      int               `json:"page_size"`
	RetentionDays int               `json:"retention_days"`
}

// PopulateConnectionTraceFromDetail fills top-level summary columns
// (upstream_status, network_error, tls_version) from recorded attempt details
// whenever they were not already provided by an edge collector or TLS listener.
func PopulateConnectionTraceFromDetail(record *ConnectionTrace) {
	if record == nil {
		return
	}
	if strings.TrimSpace(record.UpstreamStatus) == "" && len(record.Detail.Attempts) > 0 {
		var egressStatuses []string
		var httpStatuses []string
		for _, a := range record.Detail.Attempts {
			if a.Status <= 0 {
				continue
			}
			code := strconv.Itoa(a.Status)
			if a.Kind == "egress" {
				egressStatuses = append(egressStatuses, code)
			} else {
				httpStatuses = append(httpStatuses, code)
			}
		}
		chosen := egressStatuses
		if len(chosen) == 0 {
			chosen = httpStatuses
		}
		if len(chosen) > 0 {
			joined := strings.Join(chosen, ",")
			if len(joined) > 64 {
				joined = joined[:64]
			}
			record.UpstreamStatus = joined
		}
	}
	if strings.TrimSpace(record.NetworkError) == "" {
		for i := len(record.Detail.Attempts) - 1; i >= 0; i-- {
			a := record.Detail.Attempts[i]
			if a.CleanupCanceled {
				continue
			}
			if errStr := strings.TrimSpace(a.Error); errStr != "" {
				if len(errStr) > 64 {
					errStr = errStr[:64]
				}
				record.NetworkError = errStr
				break
			}
		}
		if strings.TrimSpace(record.NetworkError) == "" && record.Detail.DownstreamError {
			record.NetworkError = "downstream_write_error"
		}
	}
	if strings.TrimSpace(record.TLSVersion) == "" {
		for i := len(record.Detail.Attempts) - 1; i >= 0; i-- {
			if v := strings.TrimSpace(record.Detail.Attempts[i].TLSVersion); v != "" {
				if len(v) > 32 {
					v = v[:32]
				}
				record.TLSVersion = v
				break
			}
		}
	}
}

func (s *UsageService) RecordConnectionTrace(record ConnectionTrace) {
	PopulateConnectionTraceFromDetail(&record)
	if !ShouldRecordConnectionTrace(record, ConnectionTraceOKSampleRate(), nil) {
		return
	}
	if repo, ok := s.usageRepo.(interface{ RecordConnectionTrace(ConnectionTrace) }); ok {
		repo.RecordConnectionTrace(record)
	}
}

func (s *UsageService) ListConnectionTraces(ctx context.Context, filter ConnectionTraceFilter) (*ConnectionTraceList, error) {
	if repo, ok := s.usageRepo.(interface {
		ListConnectionTraces(context.Context, ConnectionTraceFilter) (*ConnectionTraceList, error)
	}); ok {
		return repo.ListConnectionTraces(ctx, filter)
	}
	return &ConnectionTraceList{Items: []ConnectionTrace{}, Page: filter.Page, PageSize: filter.PageSize, RetentionDays: ConnectionTraceRetentionDays()}, nil
}

// Keep a useful URL path without query/fragment or known capability tokens.
func ConnectionPath(raw string) string {
	path := strings.SplitN(strings.SplitN(raw, "?", 2)[0], "#", 2)[0]
	// Unknown path components can be credential capabilities. Keep route words,
	// not arbitrary IDs, filenames or signed path tokens.
	allowed := map[string]bool{}
	for _, word := range strings.Fields("v1 v1beta openai antigravity backend-api codex api models messages responses compact chat completions embeddings images generations edits variations videos audio transcriptions translations speech live realtime health readyz usage sub2api billing admin connections edge") {
		allowed[word] = true
	}
	parts := strings.Split(path, "/")
	for i, part := range parts {
		if part != "" && !allowed[part] {
			parts[i] = "[redacted]"
		}
	}
	path = strings.Join(parts, "/")
	if !strings.HasPrefix(path, "/") || len(path) > 128 {
		return "/[redacted]"
	}
	return path
}

func (s *UsageService) ImportEdgeConnections(ctx context.Context, records []ConnectionTrace) error {
	if repo, ok := s.usageRepo.(interface {
		ImportEdgeConnections(context.Context, []ConnectionTrace) error
	}); ok {
		return repo.ImportEdgeConnections(ctx, records)
	}
	return fmt.Errorf("edge diagnostic storage unavailable")
}

func (s *UsageService) StopConnectionDiagnostics() {
	if repo, ok := s.usageRepo.(interface{ StopConnectionDiagnostics() }); ok {
		repo.StopConnectionDiagnostics()
	}
}
