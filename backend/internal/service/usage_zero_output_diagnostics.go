package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/zerooutputdiag"
)

const (
	ZeroOutputPhasePreHeaderClientCancel  = "pre_header_client_cancel"
	ZeroOutputPhasePostHeaderClientCancel = "post_header_client_cancel"
	ZeroOutputPhaseUpstreamZeroOutput     = "upstream_zero_output"
	ZeroOutputPhaseStreamTruncated        = "stream_truncated"
	ZeroOutputPhasePolicyRefusal          = "policy_refusal"
	ZeroOutputPhaseCaptureUnavailable     = "capture_unavailable"
)

// UsageZeroOutputDiagnostic captures a bounded, redacted snapshot of the
// upstream response (or pre-header disconnect state) for a billed LLM request
// that produced output_tokens == 0. Stored in usage_zero_output_diagnostics
// (3-day retention, excluded from Vault backups, super-admin step-up only).
type UsageZeroOutputDiagnostic struct {
	ID                  int64           `json:"id"`
	UsageLogID          int64           `json:"usage_log_id"`
	RequestID           string          `json:"request_id"`
	ClientRequestID     string          `json:"client_request_id"`
	AccountID           int64           `json:"account_id"`
	GroupID             int64           `json:"group_id"`
	Model               string          `json:"model"`
	Platform            string          `json:"platform"`
	Phase               string          `json:"phase"`
	RequestWritten      bool            `json:"request_written"`
	UpstreamStatus      int             `json:"upstream_status"`
	UpstreamRequestID   string          `json:"upstream_request_id"`
	UpstreamHeaders     json.RawMessage `json:"upstream_headers"`
	UpstreamBodySnippet string          `json:"upstream_body_snippet"`
	BodyBytesTotal      int64           `json:"body_bytes_total"`
	BodyTruncated       bool            `json:"body_truncated"`
	SSEEventCount       int             `json:"sse_event_count"`
	LastSSEEventType    string          `json:"last_sse_event_type"`
	ResponseBytes       int64           `json:"response_bytes"`
	DownstreamBytes     int64           `json:"downstream_bytes"`
	DurationMs          int             `json:"duration_ms"`
	ErrorSummary        string          `json:"error_summary"`
	CreatedAt           time.Time       `json:"created_at"`
}

type zeroOutputDiagnosticRecorder interface {
	RecordZeroOutputDiagnostic(UsageZeroOutputDiagnostic)
}

type zeroOutputDiagnosticReader interface {
	GetZeroOutputDiagnosticByUsageLogID(ctx context.Context, usageLogID int64) (*UsageZeroOutputDiagnostic, error)
}

// GetZeroOutputDiagnostic returns the captured diagnostic snapshot for a
// usage_logs row (matching usage_log_id first, then falling back to
// usage_logs.request_id and client_request_id within a +/-5m window).
func (s *UsageService) GetZeroOutputDiagnostic(ctx context.Context, usageLogID int64) (*UsageZeroOutputDiagnostic, error) {
	if s == nil || usageLogID <= 0 {
		return nil, nil
	}
	reader, ok := s.usageRepo.(zeroOutputDiagnosticReader)
	if !ok {
		return nil, nil
	}
	return reader.GetZeroOutputDiagnosticByUsageLogID(ctx, usageLogID)
}

// shouldRecordZeroOutputDiagnostic returns true ONLY for billed LLM token-mode
// rows where output_tokens == 0 and zero output is unexpected (strictly
// excluding tools, embeddings, audio/OCR/TTS/ASR, image/video, count_tokens).
func shouldRecordZeroOutputDiagnostic(
	usageLog *UsageLog,
	hasNonTokenOutput bool,
	nonBillableUpstreamError bool,
) bool {
	if usageLog == nil || nonBillableUpstreamError || hasNonTokenOutput {
		return false
	}
	if usageLog.OutputTokens != 0 || usageLog.ActualCost <= 0 {
		return false
	}
	if usageLog.ImageCount > 0 || usageLog.ImageOutputTokens > 0 || usageLog.VideoCount > 0 {
		return false
	}
	if usageLog.BillingMode != nil {
		mode := strings.TrimSpace(*usageLog.BillingMode)
		if mode != "" && mode != string(BillingModeToken) {
			return false
		}
	}
	if isZeroOutputByDesignEndpoint(optionalStringValue(usageLog.InboundEndpoint), optionalStringValue(usageLog.UpstreamEndpoint)) {
		return false
	}
	if isExcludedZeroOutputDiagnosticModel(usageLog.Model) || isExcludedZeroOutputDiagnosticModel(usageLog.RequestedModel) {
		return false
	}
	return true
}

func isExcludedZeroOutputDiagnosticModel(model string) bool {
	lower := strings.ToLower(strings.TrimSpace(model))
	if lower == "" {
		return false
	}
	if strings.HasPrefix(lower, "deepseek-tools-") ||
		strings.Contains(lower, "embedding") ||
		strings.Contains(lower, "rerank") ||
		strings.HasPrefix(lower, "whisper") ||
		strings.HasPrefix(lower, "tts-") ||
		strings.Contains(lower, "-tts") ||
		strings.Contains(lower, "-asr") ||
		strings.Contains(lower, "-ocr") ||
		strings.HasPrefix(lower, "gpt-image") ||
		strings.HasPrefix(lower, "dall-e") ||
		strings.HasPrefix(lower, "imagen") ||
		strings.HasPrefix(lower, "sora") ||
		strings.HasPrefix(lower, "veo") ||
		strings.HasPrefix(lower, "kling") ||
		strings.HasPrefix(lower, "cogvideo") {
		return true
	}
	return false
}

// shouldRecordZeroOutputDiagnosticAfterBilling returns true only when billing
// succeeded or the charge already committed on an earlier attempt before a
// transient disconnect. Unbilled failures must not persist upstream bodies.
func shouldRecordZeroOutputDiagnosticAfterBilling(billingErr error) bool {
	return billingErr == nil || errors.Is(billingErr, errUsageBillingAmbiguousCommitDuplicate)
}

func classifyZeroOutputPhase(usageLog *UsageLog, snap *zerooutputdiag.Snapshot, clientDisconnect bool, upstreamTerminalEvent string) string {
	if usageLog != nil && usageLog.RequestType == RequestTypeClaudeRefusal {
		return ZeroOutputPhasePolicyRefusal
	}
	if snap == nil || snap.UpstreamStatus == 0 {
		if clientDisconnect {
			return ZeroOutputPhasePreHeaderClientCancel
		}
		return ZeroOutputPhaseCaptureUnavailable
	}
	if clientDisconnect {
		return ZeroOutputPhasePostHeaderClientCancel
	}
	if usageLog != nil && usageLog.Stream {
		if snap.ErrorSummary != "" {
			return ZeroOutputPhaseStreamTruncated
		}
		sawTerminal := snap.SawTerminalEvent ||
			zerooutputdiag.IsTerminalSSEEventType(snap.LastSSEEventType) ||
			zerooutputdiag.IsTerminalSSEEventType(upstreamTerminalEvent)
		if sawTerminal {
			return ZeroOutputPhaseUpstreamZeroOutput
		}
		// An SSE stream that emitted events without any protocol terminal event
		// (even if TCP closed cleanly at EOF), or ended before EOF with no
		// terminal signal, is truncated.
		if snap.SSEEventCount > 0 || !snap.BodyEOF {
			return ZeroOutputPhaseStreamTruncated
		}
	}
	return ZeroOutputPhaseUpstreamZeroOutput
}

func recordZeroOutputDiagnosticIfEligible(
	ctx context.Context,
	repo UsageLogRepository,
	usageLog *UsageLog,
	account *Account,
	clientDisconnect bool,
	upstreamTerminalEvent string,
	hasNonTokenOutput bool,
	nonBillableUpstreamError bool,
) {
	if !shouldRecordZeroOutputDiagnostic(usageLog, hasNonTokenOutput, nonBillableUpstreamError) {
		return
	}
	recorder, ok := repo.(zeroOutputDiagnosticRecorder)
	if !ok {
		return
	}

	snap := zerooutputdiag.SnapshotFrom(ctx)
	if snap == nil {
		if cap := zerooutputdiag.CaptureFrom(ctx); cap != nil && !cap.IsDiscarded() {
			snap = cap.Snapshot(0, true)
		}
	}

	var groupID int64
	if usageLog.GroupID != nil {
		groupID = *usageLog.GroupID
	}
	var durationMs int
	if usageLog.DurationMs != nil {
		durationMs = *usageLog.DurationMs
	}
	platform := ""
	if account != nil {
		platform = strings.TrimSpace(account.Platform)
	}
	model := strings.TrimSpace(usageLog.Model)
	if model == "" {
		model = strings.TrimSpace(usageLog.RequestedModel)
	}
	upstreamReqID := usageLogUpstreamRequestIDValue(usageLog.UpstreamRequestID)
	createdAt := usageLog.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	}

	diag := UsageZeroOutputDiagnostic{
		UsageLogID:        usageLog.ID,
		RequestID:         strings.TrimSpace(usageLog.RequestID),
		ClientRequestID:   strings.TrimSpace(optionalStringValue(usageLog.ClientRequestID)),
		AccountID:         usageLog.AccountID,
		GroupID:           groupID,
		Model:             model,
		Platform:          platform,
		Phase:             classifyZeroOutputPhase(usageLog, snap, clientDisconnect, upstreamTerminalEvent),
		RequestWritten:    snap != nil || clientDisconnect,
		UpstreamRequestID: upstreamReqID,
		DurationMs:        durationMs,
		CreatedAt:         createdAt,
	}

	if snap != nil {
		diag.RequestWritten = snap.RequestWritten
		diag.UpstreamStatus = snap.UpstreamStatus
		if diag.UpstreamRequestID == "" {
			diag.UpstreamRequestID = snap.UpstreamRequestID
		}
		diag.UpstreamHeaders = snap.UpstreamHeaders
		diag.UpstreamBodySnippet = snap.UpstreamBody
		diag.BodyBytesTotal = snap.BodyBytesTotal
		diag.BodyTruncated = snap.BodyTruncated
		diag.SSEEventCount = snap.SSEEventCount
		diag.LastSSEEventType = snap.LastSSEEventType
		diag.ResponseBytes = snap.ResponseBytes
		diag.DownstreamBytes = snap.DownstreamBytes
		diag.ErrorSummary = snap.ErrorSummary
	} else if clientDisconnect {
		diag.ErrorSummary = "client disconnected before upstream response headers"
	}
	diag.UpstreamRequestID = zerooutputdiag.ScrubSensitiveTokens(diag.UpstreamRequestID)

	recorder.RecordZeroOutputDiagnostic(diag)
}
