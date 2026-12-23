package service

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/zerooutputdiag"
	"go.uber.org/zap"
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
	ID                    int64           `json:"id"`
	UsageLogID            int64           `json:"usage_log_id"`
	RequestID             string          `json:"request_id"`
	ClientRequestID       string          `json:"client_request_id"`
	AccountID             int64           `json:"account_id"`
	GroupID               int64           `json:"group_id"`
	Model                 string          `json:"model"`
	Platform              string          `json:"platform"`
	Phase                 string          `json:"phase"`
	RequestWritten        bool            `json:"request_written"`
	UpstreamStatus        int             `json:"upstream_status"`
	UpstreamRequestID     string          `json:"upstream_request_id"`
	UpstreamHeaders       json.RawMessage `json:"upstream_headers"`
	UpstreamBodySnippet   string          `json:"upstream_body_snippet"`
	BodyBytesTotal        int64           `json:"body_bytes_total"`
	BodyTruncated         bool            `json:"body_truncated"`
	SSEEventCount         int             `json:"sse_event_count"`
	LastSSEEventType      string          `json:"last_sse_event_type"`
	ResponseBytes         int64           `json:"response_bytes"`
	DownstreamBytes       int64           `json:"downstream_bytes"`
	DurationMs            int             `json:"duration_ms"`
	ErrorSummary          string          `json:"error_summary"`
	UpstreamProgress      string          `json:"upstream_progress"`
	VendorFingerprint     string          `json:"vendor_fingerprint"`
	WaiveReason           string          `json:"waive_reason"`
	PreWaiveCost          float64         `json:"pre_waive_cost"`
	StopReason            string          `json:"stop_reason"`
	DeliveredContentBytes int64           `json:"delivered_content_bytes"`
	RawUsageJSON          json.RawMessage `json:"raw_usage_json,omitempty"`
	CreatedAt             time.Time       `json:"created_at"`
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

type zeroOutputBillingWaiveInput struct {
	UsageLog                 *UsageLog
	Cost                     *CostBreakdown
	Account                  *Account
	Snapshot                 *zerooutputdiag.Snapshot
	BillingSettings          ZeroOutputBillingSettings
	CancelGuardBlocked       bool
	ClientDisconnect         bool
	IncompleteStream         bool
	ClaudeRefusal            bool
	PolicyRefusalBilled      bool
	CyberBlocked             bool
	NonBillableUpstreamError bool
	ForcedBillingCost        float64
	HasNonTokenOutput        bool
	WebSearchCalls           int
	SearchCount              int
	FetchCount               int
	GeminiGroundingCharged   bool
	AudioUsage               *AudioUsage
	OCRPages                 int
	CacheStorageTokenHours   float64
}

type zeroOutputWaiveDecision struct {
	WaiveUser             bool
	ClearAccountStatsCost bool
	WaiveReason           string
	EffectivePolicy       ZeroOutputClientCancelPolicy
	UpstreamProgress      string
	DeliveredContentBytes int64
	CancelGuardTriggered  bool
	CacheWarmGuarded      bool
}

func resolveZeroOutputSnapshot(ctx context.Context) *zerooutputdiag.Snapshot {
	if ctx == nil {
		return nil
	}
	if snap := zerooutputdiag.SnapshotFrom(ctx); snap != nil {
		return snap
	}
	if cap := zerooutputdiag.CaptureFrom(ctx); cap != nil && !cap.IsDiscarded() {
		return cap.Snapshot(0, true)
	}
	return nil
}

// evaluateZeroOutputBillingWaive applies the 3-tier progress and per-account
// billing policy engine to determine whether user charges should be waived and
// whether account_stats_cost should be cleared or kept for subsidy tracking.
func evaluateZeroOutputBillingWaive(in zeroOutputBillingWaiveInput) zeroOutputWaiveDecision {
	progress := in.Snapshot.EffectiveUpstreamProgress(AccountRelayKeepaliveEvents(in.Account))
	var deliveredBytes int64
	if in.Snapshot != nil {
		deliveredBytes = in.Snapshot.DeliveredContentBytes
	}
	effectivePolicy := ResolveEffectiveZeroOutputCancelPolicy(in.Account, in.BillingSettings.DefaultPolicy)

	decision := zeroOutputWaiveDecision{
		EffectivePolicy:       effectivePolicy,
		UpstreamProgress:      progress,
		DeliveredContentBytes: deliveredBytes,
	}

	usageLog := in.UsageLog
	cost := in.Cost
	if usageLog == nil || cost == nil {
		return decision
	}
	if cost.TotalCost <= 0 && cost.ActualCost <= 0 {
		return decision
	}
	if usageLog.OutputTokens != 0 {
		return decision
	}
	if in.NonBillableUpstreamError || in.ForcedBillingCost > 0 {
		return decision
	}
	if in.ClaudeRefusal || in.PolicyRefusalBilled || usageLog.RequestType == RequestTypeClaudeRefusal {
		return decision
	}
	if in.CyberBlocked || usageLog.RequestType == RequestTypeCyberBlocked {
		return decision
	}
	if usageLog.RequestType == RequestTypeLive {
		return decision
	}
	if !in.ClientDisconnect && in.IncompleteStream {
		return decision
	}
	if in.HasNonTokenOutput ||
		usageLog.ImageCount > 0 ||
		usageLog.ImageOutputTokens > 0 ||
		usageLog.VideoCount > 0 ||
		in.AudioUsage != nil ||
		in.OCRPages > 0 ||
		in.WebSearchCalls > 0 ||
		in.SearchCount > 0 ||
		in.FetchCount > 0 ||
		in.GeminiGroundingCharged ||
		in.CacheStorageTokenHours > 0 {
		return decision
	}
	if mode := strings.TrimSpace(cost.BillingMode); mode != "" && mode != string(BillingModeToken) {
		return decision
	}
	if usageLog.BillingMode != nil {
		if mode := strings.TrimSpace(*usageLog.BillingMode); mode != "" && mode != string(BillingModeToken) {
			return decision
		}
	}
	if isZeroOutputByDesignEndpoint(optionalStringValue(usageLog.InboundEndpoint), optionalStringValue(usageLog.UpstreamEndpoint)) {
		return decision
	}
	if strings.HasPrefix(strings.TrimSpace(usageLog.RequestID), GeminiCachedContentUsageRequestIDPrefix) {
		return decision
	}
	if isExcludedZeroOutputDiagnosticModel(usageLog.Model) || isExcludedZeroOutputDiagnosticModel(usageLog.RequestedModel) {
		return decision
	}

	// Hard guard 1: NEVER waive when prompt cache creation tokens were generated
	// (prevents free prompt-cache warming abuse).
	if usageLog.CacheCreationTokens > 0 {
		decision.CacheWarmGuarded = true
		decision.WaiveReason = "cache_warm_guarded"
		return decision
	}
	// Hard guard 2: NEVER waive when non-whitespace output/thinking/tool bytes
	// were already delivered downstream.
	if deliveredBytes > 0 || progress == zerooutputdiag.UpstreamProgressDelivered {
		decision.WaiveReason = "delivered_content_guarded"
		return decision
	}

	// Non-client-disconnect upstream empty response: always waive user charge.
	if !in.ClientDisconnect {
		decision.WaiveUser = true
		decision.WaiveReason = "upstream_zero_output"
		switch effectivePolicy {
		case ZeroOutputPolicyWaiveAlways:
			decision.ClearAccountStatsCost = true
		default:
			// Under bill_after_accepted / bill_always: clear account_stats_cost only
			// when capture confirmed upstream never reached "accepted"; keep
			// account_stats_cost on "accepted" (or capture-unavailable WS) for subsidy tracking.
			decision.ClearAccountStatsCost = in.Snapshot != nil && progress == zerooutputdiag.UpstreamProgressNone
		}
		return decision
	}

	// Client-disconnect zero-output: apply resolved per-account policy.
	requestWritten := true
	if in.Snapshot != nil {
		requestWritten = in.Snapshot.RequestWritten
	}
	switch effectivePolicy {
	case ZeroOutputPolicyWaiveAlways:
		decision.WaiveUser = true
		decision.ClearAccountStatsCost = true
		decision.WaiveReason = "client_cancel_waive_always"
		return decision

	case ZeroOutputPolicyBillAlways:
		if requestWritten {
			decision.WaiveUser = false
			decision.ClearAccountStatsCost = false
			decision.WaiveReason = "client_cancel_bill_always"
			return decision
		}
		decision.WaiveUser = true
		decision.ClearAccountStatsCost = true
		decision.WaiveReason = "client_cancel_before_request_written"
		return decision

	default: // ZeroOutputPolicyBillAfterAccepted
		if usageLog.OpenAIWSMode && in.Snapshot == nil && usageLog.InputTokens > 0 {
			// Fail closed on WebSocket client disconnects when capture is absent:
			// without a snapshot we cannot prove upstream had not accepted the turn.
			decision.WaiveUser = false
			decision.ClearAccountStatsCost = false
			decision.WaiveReason = "client_cancel_ws_capture_unavailable"
			return decision
		}
		if progress == zerooutputdiag.UpstreamProgressAccepted {
			decision.WaiveUser = false
			decision.ClearAccountStatsCost = false
			decision.WaiveReason = "client_cancel_after_accepted"
			return decision
		}
		if in.CancelGuardBlocked {
			decision.WaiveUser = false
			decision.ClearAccountStatsCost = false
			decision.CancelGuardTriggered = true
			decision.WaiveReason = "cancel_guard_triggered"
			return decision
		}
		decision.WaiveUser = true
		decision.ClearAccountStatsCost = true
		decision.WaiveReason = "client_cancel_before_accepted"
		return decision
	}
}

// shouldWaiveZeroOutputUserCharge returns true when a token-billed LLM request
// produced output_tokens == 0 and should waive user-facing charges according to
// evaluateZeroOutputBillingWaive.
func shouldWaiveZeroOutputUserCharge(in zeroOutputBillingWaiveInput) bool {
	return evaluateZeroOutputBillingWaive(in).WaiveUser
}

// waiveZeroOutputUserBilling zeroes all user-facing cost fields on cost and
// usageLog while either clearing AccountStatsCost to 0 (when upstream did not
// bill) or preserving AccountStatsCost for subsidy tracking, and emits a
// structured Info log for observability. Returns the pre-waive user actual cost
// (falling back to preWaiveTotalCost) for diagnostic persistence.
func waiveZeroOutputUserBilling(
	component string,
	account *Account,
	user *User,
	usageLog *UsageLog,
	cost *CostBreakdown,
	preWaiveTotalCost float64,
	clientDisconnect bool,
	decision zeroOutputWaiveDecision,
) float64 {
	if usageLog == nil || cost == nil {
		return 0
	}
	preWaiveActualCost := usageLog.ActualCost
	if preWaiveTotalCost <= 0 {
		preWaiveTotalCost = cost.TotalCost
	}
	if decision.ClearAccountStatsCost {
		zero := 0.0
		usageLog.AccountStatsCost = &zero
	} else if usageLog.AccountStatsCost == nil && preWaiveTotalCost > 0 {
		v := preWaiveTotalCost
		usageLog.AccountStatsCost = &v
	}

	cost.InputCost = 0
	cost.ImageInputCost = 0
	cost.OutputCost = 0
	cost.ImageOutputCost = 0
	cost.CacheCreationCost = 0
	cost.CacheReadCost = 0
	cost.TotalCost = 0
	cost.ActualCost = 0

	usageLog.InputCost = 0
	usageLog.ImageInputCost = 0
	usageLog.OutputCost = 0
	usageLog.ImageOutputCost = 0
	usageLog.CacheCreationCost = 0
	usageLog.CacheReadCost = 0
	usageLog.TotalCost = 0
	usageLog.ActualCost = 0
	usageLog.SubsiteBonusDeducted = 0

	var accountID, userID int64
	if account != nil {
		accountID = account.ID
	}
	if user != nil {
		userID = user.ID
	}
	logger.L().With(
		zap.String("component", component),
		zap.Int64("account_id", accountID),
		zap.Int64("user_id", userID),
		zap.String("request_id", strings.TrimSpace(usageLog.RequestID)),
		zap.String("model", strings.TrimSpace(usageLog.Model)),
		zap.Bool("client_disconnect", clientDisconnect),
		zap.String("request_type", usageLog.EffectiveRequestType().String()),
		zap.String("effective_policy", string(decision.EffectivePolicy)),
		zap.String("upstream_progress", decision.UpstreamProgress),
		zap.String("waive_reason", decision.WaiveReason),
		zap.Bool("clear_account_stats_cost", decision.ClearAccountStatsCost),
		zap.Float64("pre_waive_total_cost", preWaiveTotalCost),
		zap.Float64("pre_waive_actual_cost", preWaiveActualCost),
		zap.Int("input_tokens", usageLog.InputTokens),
		zap.Int("cache_read_tokens", usageLog.CacheReadTokens),
		zap.Int("cache_creation_tokens", usageLog.CacheCreationTokens),
		zap.String("upstream_request_id", usageLogUpstreamRequestIDValue(usageLog.UpstreamRequestID)),
	).Info("zero_output_billing_waived")

	if preWaiveActualCost > 0 {
		return preWaiveActualCost
	}
	return preWaiveTotalCost
}

type usageLogDiagMetadataInput struct {
	UsageLog            *UsageLog
	Snapshot            *zerooutputdiag.Snapshot
	Account             *Account
	Decision            zeroOutputWaiveDecision
	ClientDisconnect    bool
	IncompleteStream    bool
	TokensEstimated     bool
	ClaudeRefusal       bool
	PolicyRefusalBilled bool
	CyberBlocked        bool
	ExtraDiagFlags      int16
}

// populateUsageLogDiagnosticMetadata stamps DiagFlags, UpstreamStatusCode,
// FailoverAttempts, and StopReason onto usageLog prior to DB persistence.
func populateUsageLogDiagnosticMetadata(in usageLogDiagMetadataInput) {
	u := in.UsageLog
	if u == nil {
		return
	}
	var flags int16
	if in.ClientDisconnect {
		flags |= DiagFlagClientDisconnect
	}
	if in.Decision.WaiveUser {
		flags |= DiagFlagZeroOutputWaived
	}
	if in.TokensEstimated {
		flags |= DiagFlagTokensEstimated
	}
	if in.Snapshot != nil && in.Snapshot.FailoverAttempts > 0 {
		attempts := int16(min(in.Snapshot.FailoverAttempts, 32767))
		u.FailoverAttempts = &attempts
		flags |= DiagFlagHadFailover
	}
	if in.IncompleteStream && !in.ClientDisconnect {
		flags |= DiagFlagStreamTruncated
	}
	if in.Decision.CacheWarmGuarded {
		flags |= DiagFlagCacheWarmGuarded
	}
	progress := in.Decision.UpstreamProgress
	if progress == "" && in.Snapshot != nil {
		progress = in.Snapshot.EffectiveUpstreamProgress(AccountRelayKeepaliveEvents(in.Account))
	}
	if progress == zerooutputdiag.UpstreamProgressAccepted || progress == zerooutputdiag.UpstreamProgressDelivered {
		flags |= DiagFlagUpstreamAccepted
	}
	if in.ClaudeRefusal || in.PolicyRefusalBilled || in.CyberBlocked ||
		u.RequestType == RequestTypeClaudeRefusal || u.RequestType == RequestTypeCyberBlocked {
		flags |= DiagFlagPolicyRefusal
	}
	if in.Decision.CancelGuardTriggered {
		flags |= DiagFlagCancelGuardTriggered
	}
	flags |= in.ExtraDiagFlags
	u.DiagFlags = flags

	if in.Snapshot != nil && in.Snapshot.UpstreamStatus > 0 && in.Snapshot.UpstreamStatus <= 999 {
		code := int16(in.Snapshot.UpstreamStatus)
		u.UpstreamStatusCode = &code
	}

	stopReason := resolveDiagnosticStopReason(u, in.Snapshot, in.ClaudeRefusal, in.PolicyRefusalBilled, in.CyberBlocked)
	if stopReason != "" {
		if len(stopReason) > 48 {
			stopReason = stopReason[:48]
		}
		u.StopReason = &stopReason
	}
}

func resolveDiagnosticStopReason(u *UsageLog, snap *zerooutputdiag.Snapshot, claudeRefusal, policyRefusalBilled, cyberBlocked bool) string {
	if snap != nil {
		if sr := strings.TrimSpace(snap.StopReason); sr != "" {
			return sr
		}
	}
	if u != nil && u.StopReason != nil {
		if sr := strings.TrimSpace(*u.StopReason); sr != "" {
			return sr
		}
	}
	if claudeRefusal {
		return claudeStopReasonRefusal
	}
	if policyRefusalBilled || (u != nil && u.RequestType == RequestTypeClaudeRefusal) {
		return "policy_refusal"
	}
	if cyberBlocked || (u != nil && u.RequestType == RequestTypeCyberBlocked) {
		return "cyber_policy"
	}
	return ""
}

// shouldRecordZeroOutputDiagnostic returns true ONLY for billed or waived LLM
// token-mode rows where output_tokens == 0 and zero output is unexpected
// (strictly excluding tools, embeddings, audio/OCR/TTS/ASR, image/video,
// count_tokens).
func shouldRecordZeroOutputDiagnostic(
	usageLog *UsageLog,
	hasNonTokenOutput bool,
	nonBillableUpstreamError bool,
	zeroOutputBillingWaived bool,
) bool {
	if usageLog == nil || nonBillableUpstreamError || hasNonTokenOutput {
		return false
	}
	if usageLog.OutputTokens != 0 {
		return false
	}
	hasWaivedPromptTokens := zeroOutputBillingWaived &&
		(usageLog.InputTokens > 0 || usageLog.CacheReadTokens > 0 || usageLog.CacheCreationTokens > 0)
	isForcedDiagRequestType := usageLog.RequestType == RequestTypeCyberBlocked ||
		usageLog.RequestType == RequestTypeClaudeRefusal ||
		usageLog.RequestType == RequestTypeUpstreamZeroOutput
	if usageLog.ActualCost <= 0 && !hasWaivedPromptTokens && !isForcedDiagRequestType {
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
	if strings.HasPrefix(strings.TrimSpace(usageLog.RequestID), GeminiCachedContentUsageRequestIDPrefix) {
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
	if usageLog != nil && (usageLog.RequestType == RequestTypeClaudeRefusal || usageLog.RequestType == RequestTypeCyberBlocked) {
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

type zeroOutputDiagnosticMeta struct {
	Snapshot     *zerooutputdiag.Snapshot
	Decision     zeroOutputWaiveDecision
	PreWaiveCost float64
}

func recordZeroOutputDiagnosticWithMeta(
	ctx context.Context,
	repo UsageLogRepository,
	usageLog *UsageLog,
	account *Account,
	clientDisconnect bool,
	upstreamTerminalEvent string,
	hasNonTokenOutput bool,
	nonBillableUpstreamError bool,
	zeroOutputBillingWaived bool,
	meta zeroOutputDiagnosticMeta,
) {
	if !shouldRecordZeroOutputDiagnostic(usageLog, hasNonTokenOutput, nonBillableUpstreamError, zeroOutputBillingWaived) {
		return
	}
	recorder, ok := repo.(zeroOutputDiagnosticRecorder)
	if !ok {
		return
	}

	snap := meta.Snapshot
	if snap == nil {
		snap = resolveZeroOutputSnapshot(ctx)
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

	progress := meta.Decision.UpstreamProgress
	if progress == "" {
		progress = snap.EffectiveUpstreamProgress(AccountRelayKeepaliveEvents(account))
	}
	vendorFP := AccountVendorFingerprintOverride(account)
	if vendorFP == "" && snap != nil {
		vendorFP = snap.VendorFingerprint
	}
	stopReason := resolveDiagnosticStopReason(usageLog, snap, false, false, false)
	preWaiveCost := 0.0
	if zeroOutputBillingWaived && meta.PreWaiveCost > 0 {
		preWaiveCost = meta.PreWaiveCost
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
		UpstreamProgress:  progress,
		VendorFingerprint: vendorFP,
		WaiveReason:       strings.TrimSpace(meta.Decision.WaiveReason),
		PreWaiveCost:      preWaiveCost,
		StopReason:        stopReason,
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
		diag.DeliveredContentBytes = snap.DeliveredContentBytes
		diag.RawUsageJSON = snap.RawUsageJSON
	} else if clientDisconnect {
		diag.ErrorSummary = "client disconnected before upstream response headers"
	}
	diag.UpstreamRequestID = zerooutputdiag.ScrubSensitiveTokens(diag.UpstreamRequestID)

	recorder.RecordZeroOutputDiagnostic(diag)
}
