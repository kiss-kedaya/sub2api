//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/zerooutputdiag"
	"github.com/stretchr/testify/require"
)

type stubZeroOutputDiagRepo struct {
	UsageLogRepository
	recorded []UsageZeroOutputDiagnostic
}

func (r *stubZeroOutputDiagRepo) RecordZeroOutputDiagnostic(diag UsageZeroOutputDiagnostic) {
	r.recorded = append(r.recorded, diag)
}

func TestShouldRecordZeroOutputDiagnostic(t *testing.T) {
	tokenMode := string(BillingModeToken)
	perReqMode := string(BillingModePerRequest)
	embedEndpoint := "/v1/embeddings"
	countEndpoint := "/v1/messages/count_tokens"
	respEndpoint := "/v1/responses"

	tests := []struct {
		name              string
		log               *UsageLog
		hasNonTokenOutput bool
		nonBillableErr    bool
		waived            bool
		want              bool
	}{
		{
			name: "eligible LLM zero-output billed row",
			log: &UsageLog{
				Model:           "gpt-6.2-sol",
				OutputTokens:    0,
				ActualCost:      0.015,
				BillingMode:     &tokenMode,
				InboundEndpoint: &respEndpoint,
			},
			want: true,
		},
		{
			name: "eligible LLM zero-output waived row with input tokens",
			log: &UsageLog{
				Model:           "gpt-6.2-sol",
				InputTokens:     1200,
				OutputTokens:    0,
				ActualCost:      0,
				BillingMode:     &tokenMode,
				InboundEndpoint: &respEndpoint,
			},
			waived: true,
			want:   true,
		},
		{
			name: "eligible LLM zero-output waived row with cache read tokens only",
			log: &UsageLog{
				Model:           "claude-sonnet-4",
				CacheReadTokens: 800,
				OutputTokens:    0,
				ActualCost:      0,
				BillingMode:     &tokenMode,
			},
			waived: true,
			want:   true,
		},
		{
			name: "excludes waived row with zero prompt tokens",
			log: &UsageLog{
				Model:        "gpt-6.2-sol",
				OutputTokens: 0,
				ActualCost:   0,
				BillingMode:  &tokenMode,
			},
			waived: true,
			want:   false,
		},
		{
			name: "excludes normal output_tokens > 0",
			log: &UsageLog{
				Model:        "gpt-6.2-sol",
				OutputTokens: 12,
				ActualCost:   0.015,
				BillingMode:  &tokenMode,
			},
			want: false,
		},
		{
			name: "excludes unbilled zero-cost row",
			log: &UsageLog{
				Model:        "gpt-6.2-sol",
				OutputTokens: 0,
				ActualCost:   0,
				BillingMode:  &tokenMode,
			},
			want: false,
		},
		{
			name: "excludes hasNonTokenOutput true",
			log: &UsageLog{
				Model:        "gpt-6.2-sol",
				OutputTokens: 0,
				ActualCost:   0.01,
				BillingMode:  &tokenMode,
			},
			hasNonTokenOutput: true,
			want:              false,
		},
		{
			name: "excludes deepseek-tools-search",
			log: &UsageLog{
				Model:        "deepseek-tools-search",
				OutputTokens: 0,
				ActualCost:   0.002,
				BillingMode:  &tokenMode,
			},
			want: false,
		},
		{
			name: "excludes embeddings model and endpoint",
			log: &UsageLog{
				Model:           "text-embedding-3-large",
				OutputTokens:    0,
				ActualCost:      0.001,
				BillingMode:     &tokenMode,
				InboundEndpoint: &embedEndpoint,
			},
			want: false,
		},
		{
			name: "excludes per_request billing mode",
			log: &UsageLog{
				Model:        "gpt-6.2-sol",
				OutputTokens: 0,
				ActualCost:   0.01,
				BillingMode:  &perReqMode,
			},
			want: false,
		},
		{
			name: "excludes count_tokens endpoint",
			log: &UsageLog{
				Model:           "claude-sonnet-4-5",
				OutputTokens:    0,
				ActualCost:      0.001,
				BillingMode:     &tokenMode,
				InboundEndpoint: &countEndpoint,
			},
			hasNonTokenOutput: true,
			want:              false,
		},
		{
			name: "excludes non-billable upstream error",
			log: &UsageLog{
				Model:        "gpt-6.2-sol",
				OutputTokens: 0,
				ActualCost:   0.01,
				BillingMode:  &tokenMode,
			},
			nonBillableErr: true,
			want:           false,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.want, shouldRecordZeroOutputDiagnostic(tt.log, tt.hasNonTokenOutput, tt.nonBillableErr, tt.waived))
		})
	}
}

func TestRecordZeroOutputDiagnosticPhases(t *testing.T) {
	dur := 34212
	gid := int64(119)
	cliID := "cli-req-1"
	upID := "up-req-999"

	t.Run("pre_header_client_cancel snapshot", func(t *testing.T) {
		repo := &stubZeroOutputDiagRepo{}
		snap := &zerooutputdiag.Snapshot{
			RequestWritten:  true,
			UpstreamStatus:  0,
			ResponseBytes:   0,
			DownstreamBytes: 26,
			ErrorSummary:    "context canceled",
		}
		ctx := zerooutputdiag.WithSnapshot(context.Background(), snap)
		log := &UsageLog{
			ID:              613074197,
			RequestID:       "client:cli-req-1",
			ClientRequestID: &cliID,
			AccountID:       34787,
			GroupID:         &gid,
			Model:           "gpt-6.2-sol",
			OutputTokens:    0,
			ActualCost:      0.025,
			Stream:          true,
			DurationMs:      &dur,
			CreatedAt:       time.Now().UTC(),
		}
		recordZeroOutputDiagnosticWithMeta(ctx, repo, log, &Account{Platform: PlatformOpenAI}, true, "", false, false, false, zeroOutputDiagnosticMeta{})
		require.Len(t, repo.recorded, 1)
		got := repo.recorded[0]
		require.Equal(t, ZeroOutputPhasePreHeaderClientCancel, got.Phase)
		require.True(t, got.RequestWritten)
		require.Equal(t, 0, got.UpstreamStatus)
		require.Equal(t, int64(26), got.DownstreamBytes)
		require.Equal(t, "context canceled", got.ErrorSummary)
	})

	t.Run("upstream_zero_output with headers and body", func(t *testing.T) {
		repo := &stubZeroOutputDiagRepo{}
		snap := &zerooutputdiag.Snapshot{
			RequestWritten:    true,
			UpstreamStatus:    http.StatusOK,
			UpstreamRequestID: "from-snap",
			UpstreamHeaders:   json.RawMessage(`{"Content-Type":"text/event-stream"}`),
			UpstreamBody:      "event: response.completed\ndata: {\"type\":\"response.completed\"}\n",
			BodyBytesTotal:    62,
			SSEEventCount:     1,
			LastSSEEventType:  "response.completed",
			ResponseBytes:     62,
			BodyEOF:           true,
		}
		ctx := zerooutputdiag.WithSnapshot(context.Background(), snap)
		log := &UsageLog{
			ID:                613074372,
			RequestID:         "up-req-999",
			UpstreamRequestID: &upID,
			AccountID:         34787,
			GroupID:           &gid,
			Model:             "gpt-6.2-sol",
			OutputTokens:      0,
			ActualCost:        0.012,
			Stream:            true,
			DurationMs:        &dur,
		}
		recordZeroOutputDiagnosticWithMeta(ctx, repo, log, &Account{Platform: PlatformOpenAI}, false, "response.completed", false, false, false, zeroOutputDiagnosticMeta{})
		require.Len(t, repo.recorded, 1)
		got := repo.recorded[0]
		require.Equal(t, ZeroOutputPhaseUpstreamZeroOutput, got.Phase)
		require.Equal(t, http.StatusOK, got.UpstreamStatus)
		require.Equal(t, "up-req-999", got.UpstreamRequestID)
		require.Equal(t, 1, got.SSEEventCount)
		require.Equal(t, "response.completed", got.LastSSEEventType)
	})

	t.Run("post_header_client_cancel, stream_truncated, policy_refusal, capture_unavailable, and completed-without-EOF", func(t *testing.T) {
		snapPost := &zerooutputdiag.Snapshot{UpstreamStatus: http.StatusOK, BodyEOF: false}
		require.Equal(t, ZeroOutputPhasePostHeaderClientCancel, classifyZeroOutputPhase(&UsageLog{Stream: true}, snapPost, true, ""))
		require.Equal(t, ZeroOutputPhaseStreamTruncated, classifyZeroOutputPhase(&UsageLog{Stream: true}, snapPost, false, ""))
		require.Equal(t, ZeroOutputPhasePolicyRefusal, classifyZeroOutputPhase(&UsageLog{RequestType: RequestTypeClaudeRefusal}, snapPost, false, ""))

		// Missing HTTP capture (e.g. WebSocket GET) without client disconnect must NOT be misclassified as pre_header_client_cancel.
		require.Equal(t, ZeroOutputPhaseCaptureUnavailable, classifyZeroOutputPhase(&UsageLog{RequestType: RequestTypeWSV2}, nil, false, ""))
		require.Equal(t, ZeroOutputPhasePreHeaderClientCancel, classifyZeroOutputPhase(&UsageLog{Stream: true}, nil, true, ""))

		// Completed Responses SSE stream where parser closed body after response.completed (BodyEOF==false) must be upstream_zero_output.
		snapCompletedNoEOF := &zerooutputdiag.Snapshot{
			UpstreamStatus:   http.StatusOK,
			BodyEOF:          false,
			SSEEventCount:    2,
			LastSSEEventType: "response.completed",
			SawTerminalEvent: true,
		}
		require.Equal(t, ZeroOutputPhaseUpstreamZeroOutput, classifyZeroOutputPhase(&UsageLog{Stream: true}, snapCompletedNoEOF, false, ""))

		// Stream closed at EOF after non-terminal SSE event (no response.completed/message_stop/[DONE]) must be stream_truncated.
		snapEOFNoTerminal := &zerooutputdiag.Snapshot{
			UpstreamStatus:   http.StatusOK,
			BodyEOF:          true,
			SSEEventCount:    1,
			LastSSEEventType: "response.created",
			SawTerminalEvent: false,
		}
		require.Equal(t, ZeroOutputPhaseStreamTruncated, classifyZeroOutputPhase(&UsageLog{Stream: true}, snapEOFNoTerminal, false, ""))
	})
}

func TestNewClientGoneOpenAIForwardResultWithPartialPreservesUpstreamHeaders(t *testing.T) {
	hdr := http.Header{
		"X-Request-Id": {"req-upstream-456"},
		"Content-Type": {"application/json"},
	}
	res := newClientGoneOpenAIForwardResultWithPartial(
		nil,
		&Account{ID: 7, Platform: PlatformOpenAI},
		[]byte(`{"model":"gpt-6.2-sol","input":"hello world"}`),
		"gpt-6.2-sol",
		"gpt-6.2-sol",
		"gpt-6.2-sol",
		nil,
		false,
		time.Now().Add(-time.Second),
		nil,
		0,
		false,
		hdr,
	)
	require.NotNil(t, res)
	require.Empty(t, res.RequestID, "client-gone must not overwrite RequestID with untrusted upstream header values")
	require.Equal(t, hdr, res.UpstreamHeaders)
}

func TestShouldRecordZeroOutputDiagnosticAfterBilling(t *testing.T) {
	require.True(t, shouldRecordZeroOutputDiagnosticAfterBilling(nil))
	require.True(t, shouldRecordZeroOutputDiagnosticAfterBilling(errUsageBillingAmbiguousCommitDuplicate))
	require.False(t, shouldRecordZeroOutputDiagnosticAfterBilling(errors.New("billing commit failed")))
}

type stubBestEffortBackfillZeroOutputRepo struct {
	stubZeroOutputDiagRepo
	assignedID int64
}

func (r *stubBestEffortBackfillZeroOutputRepo) CreateBestEffort(_ context.Context, log *UsageLog) error {
	if log != nil {
		log.ID = r.assignedID
	}
	return nil
}

func TestRecordZeroOutputDiagnostic_UsesBackfilledBestEffortUsageLogID(t *testing.T) {
	repo := &stubBestEffortBackfillZeroOutputRepo{assignedID: 987654321}
	usageLog := &UsageLog{
		UserID:       1,
		APIKeyID:     2,
		AccountID:    3,
		RequestID:    "req-zero-out-diag-id",
		Model:        "gpt-5.4",
		OutputTokens: 0,
		ActualCost:   0.01,
		Stream:       true,
		CreatedAt:    time.Now().UTC(),
	}

	writeUsageLogBestEffort(context.Background(), repo, usageLog, "service.test")
	require.Equal(t, int64(987654321), usageLog.ID)

	recordZeroOutputDiagnosticWithMeta(context.Background(), repo, usageLog, &Account{Platform: PlatformOpenAI}, false, "response.completed", false, false, false, zeroOutputDiagnosticMeta{})
	require.Len(t, repo.recorded, 1)
	require.Equal(t, int64(987654321), repo.recorded[0].UsageLogID)
}

func TestResolveDiagnosticStopReason_NeutralNonClaudePolicyRefusalFallback(t *testing.T) {
	// Upstream snapshot stop_reason always wins.
	require.Equal(t, "content_filter", resolveDiagnosticStopReason(
		&UsageLog{RequestType: RequestTypeClaudeRefusal},
		&zerooutputdiag.Snapshot{StopReason: "content_filter"},
		false, true, false,
	))

	// Explicit Claude refusal without snapshot falls back to Anthropic's "refusal".
	require.Equal(t, claudeStopReasonRefusal, resolveDiagnosticStopReason(
		&UsageLog{RequestType: RequestTypeClaudeRefusal},
		nil,
		true, true, false,
	))

	// Non-Claude policy refusal without snapshot uses neutral "policy_refusal" instead of Claude's "refusal".
	require.Equal(t, "policy_refusal", resolveDiagnosticStopReason(
		&UsageLog{RequestType: RequestTypeClaudeRefusal},
		nil,
		false, true, false,
	))

	// Already-populated usageLog.StopReason is preserved when recording diagnostics without a snapshot.
	existing := "policy_refusal"
	require.Equal(t, "policy_refusal", resolveDiagnosticStopReason(
		&UsageLog{RequestType: RequestTypeClaudeRefusal, StopReason: &existing},
		nil,
		false, false, false,
	))

	// Cyber policy keeps "cyber_policy".
	require.Equal(t, "cyber_policy", resolveDiagnosticStopReason(
		&UsageLog{RequestType: RequestTypeCyberBlocked},
		nil,
		false, false, true,
	))
}
