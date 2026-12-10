//go:build unit

package service

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/zerooutputdiag"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type zeroOutputWaiveUsageRepoStub struct {
	openAIRecordUsageLogRepoStub
	assignedID int64
	diags      []UsageZeroOutputDiagnostic
}

func (r *zeroOutputWaiveUsageRepoStub) CreateBestEffort(_ context.Context, log *UsageLog) error {
	r.calls++
	if log != nil && r.assignedID > 0 {
		log.ID = r.assignedID
	}
	r.lastLog = log
	return nil
}

func (r *zeroOutputWaiveUsageRepoStub) RecordZeroOutputDiagnostic(diag UsageZeroOutputDiagnostic) {
	r.diags = append(r.diags, diag)
}

func newZeroOutputWaiveBillingService() *BillingService {
	return NewBillingService(&config.Config{}, &PricingService{
		pricingData: map[string]*LiteLLMModelPricing{
			"gpt-5.1": {
				InputCostPerToken:           2e-6,
				OutputCostPerToken:          10e-6,
				CacheReadInputTokenCost:     0.2e-6,
				CacheCreationInputTokenCost: 2.5e-6,
			},
			"claude-sonnet-4": {
				InputCostPerToken:           3e-6,
				OutputCostPerToken:          15e-6,
				CacheReadInputTokenCost:     0.3e-6,
				CacheCreationInputTokenCost: 3.75e-6,
			},
			"text-embedding-3-small": {
				InputCostPerToken:  0.02e-6,
				OutputCostPerToken: 0,
			},
			"gemini-3.7-flash": {
				InputCostPerToken:  1e-6,
				OutputCostPerToken: 2e-6,
			},
			"gemini-2.5-flash": {
				InputCostPerToken:  1e-6,
				OutputCostPerToken: 2e-6,
			},
			"gpt-fixture": {
				InputCostPerToken:  2e-6,
				OutputCostPerToken: 10e-6,
			},
		},
	})
}

func TestZeroOutputWaive_ClientDisconnectPoint1_OpenAIAndAnthropic(t *testing.T) {
	for _, tc := range []struct {
		name             string
		preHeader        bool
		incompleteStream bool
		withPreauth      bool
		withGroupID      bool
		subscription     bool
	}{
		{"pre_header_no_preauth_with_group", true, false, false, true, false},
		{"post_header_incomplete_no_preauth_nil_group", false, true, false, false, false},
		{"pre_header_with_preauth_refunds_to_zero", true, false, true, true, false},
		{"post_header_with_preauth_refunds_to_zero", false, true, true, true, false},
		{"subscription_zero_output_disconnect", true, false, false, true, true},
		{"bonus_only_subsite_zero_output_disconnect", true, false, false, true, false},
	} {
		t.Run("openai/"+tc.name, func(t *testing.T) {
			usageRepo := &zeroOutputWaiveUsageRepoStub{
				openAIRecordUsageLogRepoStub: openAIRecordUsageLogRepoStub{inserted: true},
				assignedID:                   55001,
			}
			billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
			quotaSvc := &openAIRecordUsageAPIKeyQuotaStub{}
			svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(
				usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil,
			)
			svc.billingService = newZeroOutputWaiveBillingService()

			groupID := int64(401)
			teamID := int64(901)
			group := &Group{ID: groupID, Platform: PlatformOpenAI, RateMultiplier: 1.5}
			var sub *UserSubscription
			if tc.subscription {
				group.SubscriptionType = SubscriptionTypeSubscription
				sub = &UserSubscription{ID: 77, UserID: 301, GroupID: groupID}
			}
			apiKey := &APIKey{
				ID:     201,
				UserID: 301,
				TeamID: &teamID,
				Quota:  50,
				Group:  group,
				User:   &User{ID: 301},
			}
			if tc.withGroupID {
				apiKey.GroupID = &groupID
			} else {
				apiKey.Group = nil
			}
			account := &Account{
				ID:       101,
				Platform: PlatformOpenAI,
				Type:     AccountTypeAPIKey,
				Extra: map[string]any{
					"quota_limit":                       100.0,
					AccountExtraUpstreamRequestIDHeader: testUpstreamReqIDHeader,
				},
			}

			ctx := context.Background()
			if tc.withPreauth {
				apiKey.TeamID = nil
				_, w, g, _ := smartRouteGuard(t, 1)
				ctx = ContextWithBalancePreauthorizationGuard(ctx, g)
				defer func() {
					require.Equal(t, 1, w.refundCalls, "preauth hold must finalize and release to 0")
					require.InDelta(t, 10.0, w.balance, 1e-8, "full balance must be restored when waived to 0")
				}()
			}
			snap := &zerooutputdiag.Snapshot{
				RequestWritten: true,
				UpstreamStatus: 0,
				ErrorSummary:   "context canceled",
			}
			if !tc.preHeader {
				snap.UpstreamStatus = http.StatusOK
				snap.ErrorSummary = ""
			}
			ctx = zerooutputdiag.WithSnapshot(ctx, snap)

			var headers http.Header
			if !tc.preHeader {
				headers = http.Header{testUpstreamReqIDHeader: {"up-disc-oa-1"}}
			}
			firstTok := 120
			var subsiteSnap *SubsiteSelfOperatedSnapshot
			if tc.name == "bonus_only_subsite_zero_output_disconnect" {
				subsiteSnap = &SubsiteSelfOperatedSnapshot{
					SubsiteID:      88,
					IsSelfOperated: true,
					FundingMode:    SubsiteFundingModeBonusOnly,
				}
			}
			err := svc.RecordUsage(ctx, &OpenAIRecordUsageInput{
				Result: &OpenAIForwardResult{
					RequestID:        "req-disc-oa-1",
					UpstreamHeaders:  headers,
					Model:            "gpt-5.1",
					Stream:           true,
					Duration:         3 * time.Second,
					FirstTokenMs:     &firstTok,
					ClientDisconnect: true,
					IncompleteStream: tc.incompleteStream,
					Usage: OpenAIUsage{
						InputTokens:          2000,
						CacheReadInputTokens: 500,
						OutputTokens:         0,
					},
				},
				APIKey:           apiKey,
				User:             &User{ID: 301},
				Account:          account,
				Subscription:     sub,
				InboundEndpoint:  "/v1/responses",
				UpstreamEndpoint: "/v1/responses",
				APIKeyService:    quotaSvc,
				SubsiteSnapshot:  subsiteSnap,
			})
			require.NoError(t, err)
			require.Equal(t, 1, usageRepo.calls, "usage_logs row must be preserved")
			require.NotNil(t, usageRepo.lastLog)
			log := usageRepo.lastLog
			require.Equal(t, 1500, log.InputTokens)
			require.Equal(t, 500, log.CacheReadTokens)
			require.Zero(t, log.OutputTokens)
			require.Zero(t, log.InputCost)
			require.Zero(t, log.CacheReadCost)
			require.Zero(t, log.TotalCost)
			require.Zero(t, log.ActualCost)
			require.Zero(t, log.SubsiteBonusDeducted)
			require.NotNil(t, log.BillingMode)
			require.Equal(t, string(BillingModeToken), *log.BillingMode)
			require.NotNil(t, log.AccountStatsCost, "upstream cost traceability must be preserved even when GroupID==nil")
			wantPreWaiveTotal := 1500*2e-6 + 500*0.2e-6
			require.InDelta(t, wantPreWaiveTotal, *log.AccountStatsCost, 1e-12)
			require.NotNil(t, log.DurationMs)
			require.Equal(t, 3000, *log.DurationMs)
			require.NotNil(t, log.FirstTokenMs)
			require.Equal(t, 120, *log.FirstTokenMs)

			require.Equal(t, 1, billingRepo.calls)
			cmd := billingRepo.lastCmd
			require.NotNil(t, cmd)
			require.Zero(t, cmd.BalanceCost)
			require.Zero(t, cmd.SubscriptionCost)
			require.Zero(t, cmd.APIKeyQuotaCost)
			require.Zero(t, cmd.APIKeyRateLimitCost)
			require.InDelta(t, wantPreWaiveTotal*account.BillingRateMultiplier(), cmd.AccountQuotaCost, 1e-8,
				"upstream account quota must still track pre-waive cost when user charge is waived")
			require.Zero(t, cmd.SubsiteBonusCost)
			require.Zero(t, cmd.TeamUsageTotalCost)
			require.Zero(t, cmd.TeamUsageActualCost)

			require.Len(t, usageRepo.diags, 1, "zero-output diagnostic must still be captured for waived prompt tokens")
			require.Equal(t, int64(55001), usageRepo.diags[0].UsageLogID)
			if tc.preHeader {
				require.Equal(t, ZeroOutputPhasePreHeaderClientCancel, usageRepo.diags[0].Phase)
			} else {
				require.Equal(t, ZeroOutputPhasePostHeaderClientCancel, usageRepo.diags[0].Phase)
				require.Equal(t, "up-disc-oa-1", usageRepo.diags[0].UpstreamRequestID)
			}
		})

		t.Run("anthropic/"+tc.name, func(t *testing.T) {
			usageRepo := &zeroOutputWaiveUsageRepoStub{
				openAIRecordUsageLogRepoStub: openAIRecordUsageLogRepoStub{inserted: true},
				assignedID:                   55002,
			}
			billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
			quotaSvc := &openAIRecordUsageAPIKeyQuotaStub{}
			svc := newGatewayRecordUsageServiceWithBillingRepoForTest(
				usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{},
			)
			svc.billingService = newZeroOutputWaiveBillingService()

			groupID := int64(402)
			teamID := int64(902)
			group := &Group{ID: groupID, Platform: PlatformAnthropic, RateMultiplier: 1.5}
			var sub *UserSubscription
			if tc.subscription {
				group.SubscriptionType = SubscriptionTypeSubscription
				sub = &UserSubscription{ID: 78, UserID: 302, GroupID: groupID}
			}
			apiKey := &APIKey{
				ID:     202,
				UserID: 302,
				TeamID: &teamID,
				Quota:  50,
				Group:  group,
				User:   &User{ID: 302},
			}
			if tc.withGroupID {
				apiKey.GroupID = &groupID
			} else {
				apiKey.Group = nil
			}
			account := &Account{
				ID:       102,
				Platform: PlatformAnthropic,
				Type:     AccountTypeAPIKey,
				Extra: map[string]any{
					"quota_limit":                       100.0,
					AccountExtraUpstreamRequestIDHeader: testUpstreamReqIDHeader,
				},
			}

			ctx := context.Background()
			if tc.withPreauth {
				apiKey.TeamID = nil
				_, w, g, _ := smartRouteGuard(t, 1)
				ctx = ContextWithBalancePreauthorizationGuard(ctx, g)
				defer func() {
					require.Equal(t, 1, w.refundCalls, "preauth hold must finalize and release to 0")
					require.InDelta(t, 10.0, w.balance, 1e-8)
				}()
			}
			snap := &zerooutputdiag.Snapshot{
				RequestWritten: true,
				UpstreamStatus: 0,
				ErrorSummary:   "context canceled",
			}
			if !tc.preHeader {
				snap.UpstreamStatus = http.StatusOK
				snap.ErrorSummary = ""
			}
			ctx = zerooutputdiag.WithSnapshot(ctx, snap)

			var headers http.Header
			if !tc.preHeader {
				headers = http.Header{testUpstreamReqIDHeader: {"up-disc-anth-1"}}
			}
			err := svc.RecordUsage(ctx, &RecordUsageInput{
				Result: &ForwardResult{
					RequestID:        "req-disc-anth-1",
					UpstreamHeaders:  headers,
					Model:            "claude-sonnet-4",
					Stream:           true,
					Duration:         2 * time.Second,
					ClientDisconnect: true,
					IncompleteStream: tc.incompleteStream,
					Usage: ClaudeUsage{
						InputTokens:          1000,
						CacheReadInputTokens: 400,
						OutputTokens:         0,
					},
				},
				APIKey:           apiKey,
				User:             &User{ID: 302},
				Account:          account,
				Subscription:     sub,
				InboundEndpoint:  "/v1/messages",
				UpstreamEndpoint: "/v1/messages",
				APIKeyService:    quotaSvc,
			})
			require.NoError(t, err)
			require.Equal(t, 1, usageRepo.calls)
			log := usageRepo.lastLog
			require.NotNil(t, log)
			require.Equal(t, 1000, log.InputTokens)
			require.Equal(t, 400, log.CacheReadTokens)
			require.Zero(t, log.OutputTokens)
			require.Zero(t, log.TotalCost)
			require.Zero(t, log.ActualCost)
			require.NotNil(t, log.AccountStatsCost)
			wantPreWaiveTotal := 1000*3e-6 + 400*0.3e-6
			require.InDelta(t, wantPreWaiveTotal, *log.AccountStatsCost, 1e-12)

			require.Equal(t, 1, billingRepo.calls)
			cmd := billingRepo.lastCmd
			require.Zero(t, cmd.BalanceCost)
			require.Zero(t, cmd.SubscriptionCost)
			require.Zero(t, cmd.APIKeyQuotaCost)
			require.Zero(t, cmd.APIKeyRateLimitCost)
			require.InDelta(t, wantPreWaiveTotal*account.BillingRateMultiplier(), cmd.AccountQuotaCost, 1e-8,
				"upstream account quota must still track pre-waive cost when user charge is waived")
			require.Zero(t, cmd.TeamUsageTotalCost)
			require.Zero(t, cmd.TeamUsageActualCost)

			require.Len(t, usageRepo.diags, 1)
			require.Equal(t, int64(55002), usageRepo.diags[0].UsageLogID)
		})
	}
}

func TestZeroOutputWaive_Issue456IncompleteStreamPreservesBillingPoint2(t *testing.T) {
	t.Run("openai_non_client_truncated_stream_stays_billed", func(t *testing.T) {
		usageRepo := &zeroOutputWaiveUsageRepoStub{
			openAIRecordUsageLogRepoStub: openAIRecordUsageLogRepoStub{inserted: true},
			assignedID:                   55010,
		}
		billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
		svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(
			usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil,
		)
		svc.billingService = newZeroOutputWaiveBillingService()
		groupID := int64(410)
		err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
			Result: &OpenAIForwardResult{
				RequestID:        "req-456-oa",
				Model:            "gpt-5.1",
				Stream:           true,
				ClientDisconnect: false,
				IncompleteStream: true,
				Usage:            OpenAIUsage{InputTokens: 2000, OutputTokens: 0},
			},
			APIKey:  &APIKey{ID: 210, GroupID: &groupID, Group: &Group{ID: groupID, Platform: PlatformOpenAI, RateMultiplier: 1}},
			User:    &User{ID: 310},
			Account: &Account{ID: 110, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
		})
		require.NoError(t, err)
		require.Equal(t, 1, usageRepo.calls)
		require.InDelta(t, 2000*2e-6, usageRepo.lastLog.TotalCost, 1e-12)
		require.InDelta(t, 2000*2e-6, usageRepo.lastLog.ActualCost, 1e-12)
		require.InDelta(t, 2000*2e-6, billingRepo.lastCmd.BalanceCost, 1e-12)
		require.Len(t, usageRepo.diags, 1)
	})

	t.Run("anthropic_non_client_truncated_stream_stays_billed", func(t *testing.T) {
		usageRepo := &zeroOutputWaiveUsageRepoStub{
			openAIRecordUsageLogRepoStub: openAIRecordUsageLogRepoStub{inserted: true},
			assignedID:                   55011,
		}
		billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
		svc := newGatewayRecordUsageServiceWithBillingRepoForTest(
			usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{},
		)
		svc.billingService = newZeroOutputWaiveBillingService()
		groupID := int64(411)
		err := svc.RecordUsage(context.Background(), &RecordUsageInput{
			Result: &ForwardResult{
				RequestID:        "req-456-anth",
				Model:            "claude-sonnet-4",
				Stream:           true,
				ClientDisconnect: false,
				IncompleteStream: true,
				Usage:            ClaudeUsage{InputTokens: 1500, OutputTokens: 0},
			},
			APIKey:  &APIKey{ID: 211, GroupID: &groupID, Group: &Group{ID: groupID, Platform: PlatformAnthropic, RateMultiplier: 1}},
			User:    &User{ID: 311},
			Account: &Account{ID: 111, Platform: PlatformAnthropic, Type: AccountTypeAPIKey},
		})
		require.NoError(t, err)
		require.Equal(t, 1, usageRepo.calls)
		require.InDelta(t, 1500*3e-6, usageRepo.lastLog.TotalCost, 1e-12)
		require.InDelta(t, 1500*3e-6, usageRepo.lastLog.ActualCost, 1e-12)
		require.InDelta(t, 1500*3e-6, billingRepo.lastCmd.BalanceCost, 1e-12)
	})

	t.Run("openai_responses_eof_without_terminal_propagates_IncompleteStream_and_bills", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		truncatedSSE := "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_trunc_456\",\"status\":\"in_progress\"}}\n\n"
		resp := &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}, "X-Request-Id": {"req-trunc-456"}},
			Body:       io.NopCloser(strings.NewReader(truncatedSSE)),
		}
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)

		account := &Account{
			ID:          112,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Credentials: map[string]any{"api_key": "test-upstream-token"},
		}
		svc := openAIClientToolsTestService(&httpUpstreamRecorder{resp: resp})
		reqBody := []byte(`{"model":"gpt-5.1","stream":true,"input":"hello world prompt for issue 456"}`)
		fwdRes, fwdErr := svc.forwardOpenAIPassthrough(context.Background(), c, account, reqBody, reqBody, "gpt-5.1", false, nil, true, time.Now())
		require.Error(t, fwdErr)
		var failoverErr *UpstreamFailoverError
		require.ErrorAs(t, fwdErr, &failoverErr)
		require.True(t, failoverErr.StreamEndedWithoutTerminal)
		require.NotNil(t, fwdRes)
		require.False(t, fwdRes.ClientDisconnect)
		require.True(t, fwdRes.IncompleteStream, "truncated stream without terminal frame must set IncompleteStream=true")
		require.Positive(t, fwdRes.Usage.InputTokens)
		require.Zero(t, fwdRes.Usage.OutputTokens)

		usageRepo := &zeroOutputWaiveUsageRepoStub{
			openAIRecordUsageLogRepoStub: openAIRecordUsageLogRepoStub{inserted: true},
			assignedID:                   55012,
		}
		billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
		billSvc := newOpenAIRecordUsageServiceWithBillingRepoForTest(
			usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil,
		)
		billSvc.billingService = newZeroOutputWaiveBillingService()
		groupID := int64(412)
		require.NoError(t, billSvc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
			Result:  fwdRes,
			APIKey:  &APIKey{ID: 212, GroupID: &groupID, Group: &Group{ID: groupID, Platform: PlatformOpenAI, RateMultiplier: 1}},
			User:    &User{ID: 312},
			Account: account,
		}))
		require.Positive(t, usageRepo.lastLog.ActualCost, "issue #456 truncated stream must remain billed")
		require.Positive(t, billingRepo.lastCmd.BalanceCost)
	})
}

func TestZeroOutputWaive_Upstream200CompletedPoint3_WithAndWithoutUpstreamID(t *testing.T) {
	for _, withUpstreamID := range []bool{true, false} {
		name := "without_upstream_id"
		if withUpstreamID {
			name = "with_upstream_id_type7"
		}
		t.Run("openai/"+name, func(t *testing.T) {
			usageRepo := &zeroOutputWaiveUsageRepoStub{
				openAIRecordUsageLogRepoStub: openAIRecordUsageLogRepoStub{inserted: true},
				assignedID:                   55020,
			}
			billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
			svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(
				usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil,
			)
			svc.billingService = newZeroOutputWaiveBillingService()
			account := &Account{ID: 120, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
			var headers http.Header
			if withUpstreamID {
				withTestUpstreamReqIDHeader(account, testUpstreamReqIDHeader)
				headers = http.Header{testUpstreamReqIDHeader: {"up-zero-200-oa"}}
			}
			snap := &zerooutputdiag.Snapshot{
				RequestWritten:   true,
				UpstreamStatus:   http.StatusOK,
				SSEEventCount:    1,
				LastSSEEventType: "response.completed",
				SawTerminalEvent: true,
				BodyEOF:          true,
			}
			ctx := zerooutputdiag.WithSnapshot(context.Background(), snap)
			groupID := int64(420)
			require.NoError(t, svc.RecordUsage(ctx, &OpenAIRecordUsageInput{
				Result: &OpenAIForwardResult{
					RequestID:             "req-zero-200-oa",
					UpstreamHeaders:       headers,
					Model:                 "gpt-5.1",
					Stream:                true,
					UpstreamTerminalEvent: "response.completed",
					Usage:                 OpenAIUsage{InputTokens: 1200, OutputTokens: 0},
				},
				APIKey:  &APIKey{ID: 220, GroupID: &groupID, Group: &Group{ID: groupID, Platform: PlatformOpenAI, RateMultiplier: 1}},
				User:    &User{ID: 320},
				Account: account,
			}))
			require.Equal(t, 1, usageRepo.calls)
			log := usageRepo.lastLog
			require.Zero(t, log.TotalCost)
			require.Zero(t, log.ActualCost)
			require.Zero(t, billingRepo.lastCmd.BalanceCost)
			require.NotNil(t, log.AccountStatsCost)
			require.InDelta(t, 1200*2e-6, *log.AccountStatsCost, 1e-12)
			if withUpstreamID {
				require.Equal(t, RequestTypeUpstreamZeroOutput, log.RequestType)
				require.NotNil(t, log.UpstreamRequestID)
				require.Equal(t, "up-zero-200-oa", *log.UpstreamRequestID)
			} else {
				require.NotEqual(t, RequestTypeUpstreamZeroOutput, log.RequestType)
			}
			require.Len(t, usageRepo.diags, 1)
			require.Equal(t, int64(55020), usageRepo.diags[0].UsageLogID)
			require.Equal(t, ZeroOutputPhaseUpstreamZeroOutput, usageRepo.diags[0].Phase)
		})

		t.Run("anthropic/"+name, func(t *testing.T) {
			usageRepo := &zeroOutputWaiveUsageRepoStub{
				openAIRecordUsageLogRepoStub: openAIRecordUsageLogRepoStub{inserted: true},
				assignedID:                   55021,
			}
			billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
			svc := newGatewayRecordUsageServiceWithBillingRepoForTest(
				usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{},
			)
			svc.billingService = newZeroOutputWaiveBillingService()
			account := &Account{ID: 121, Platform: PlatformAnthropic, Type: AccountTypeAPIKey}
			var headers http.Header
			if withUpstreamID {
				withTestUpstreamReqIDHeader(account, testUpstreamReqIDHeader)
				headers = http.Header{testUpstreamReqIDHeader: {"up-zero-200-anth"}}
			}
			snap := &zerooutputdiag.Snapshot{
				RequestWritten:   true,
				UpstreamStatus:   http.StatusOK,
				SSEEventCount:    2,
				LastSSEEventType: "message_stop",
				SawTerminalEvent: true,
				BodyEOF:          true,
			}
			ctx := zerooutputdiag.WithSnapshot(context.Background(), snap)
			groupID := int64(421)
			require.NoError(t, svc.RecordUsage(ctx, &RecordUsageInput{
				Result: &ForwardResult{
					RequestID:       "req-zero-200-anth",
					UpstreamHeaders: headers,
					Model:           "claude-sonnet-4",
					Stream:          true,
					Usage:           ClaudeUsage{InputTokens: 1000, OutputTokens: 0},
				},
				APIKey:  &APIKey{ID: 221, GroupID: &groupID, Group: &Group{ID: groupID, Platform: PlatformAnthropic, RateMultiplier: 1}},
				User:    &User{ID: 321},
				Account: account,
			}))
			require.Equal(t, 1, usageRepo.calls)
			log := usageRepo.lastLog
			require.Zero(t, log.TotalCost)
			require.Zero(t, log.ActualCost)
			require.Zero(t, billingRepo.lastCmd.BalanceCost)
			require.NotNil(t, log.AccountStatsCost)
			require.InDelta(t, 1000*3e-6, *log.AccountStatsCost, 1e-12)
			if withUpstreamID {
				require.Equal(t, RequestTypeUpstreamZeroOutput, log.RequestType)
			} else {
				require.NotEqual(t, RequestTypeUpstreamZeroOutput, log.RequestType)
			}
			require.Len(t, usageRepo.diags, 1)
			require.Equal(t, int64(55021), usageRepo.diags[0].UsageLogID)
		})
	}

	t.Run("openai_ws_v2_zero_output_disconnect_and_completed_waived", func(t *testing.T) {
		for _, disc := range []bool{true, false} {
			usageRepo := &zeroOutputWaiveUsageRepoStub{
				openAIRecordUsageLogRepoStub: openAIRecordUsageLogRepoStub{inserted: true},
				assignedID:                   55022,
			}
			billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
			svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(
				usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil,
			)
			svc.billingService = newZeroOutputWaiveBillingService()
			groupID := int64(422)
			require.NoError(t, svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
				Result: &OpenAIForwardResult{
					RequestID:        "req-ws-zero",
					Model:            "gpt-5.1",
					Stream:           true,
					OpenAIWSMode:     true,
					ClientDisconnect: disc,
					IncompleteStream: disc,
					Usage:            OpenAIUsage{InputTokens: 900, OutputTokens: 0},
				},
				APIKey:  &APIKey{ID: 222, GroupID: &groupID, Group: &Group{ID: groupID, Platform: PlatformOpenAI, RateMultiplier: 1}},
				User:    &User{ID: 322},
				Account: &Account{ID: 122, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
			}))
			require.Equal(t, 1, usageRepo.calls)
			require.Zero(t, usageRepo.lastLog.ActualCost)
			require.Zero(t, billingRepo.lastCmd.BalanceCost)
			require.NotNil(t, usageRepo.lastLog.AccountStatsCost)
			require.InDelta(t, 900*2e-6, *usageRepo.lastLog.AccountStatsCost, 1e-12)
		}
	})
}

func TestZeroOutputWaive_StrictExclusionsPoint4(t *testing.T) {
	t.Run("openai_exclusions_stay_billed", func(t *testing.T) {
		cases := []struct {
			name         string
			result       *OpenAIForwardResult
			inbound      string
			cyberBlocked bool
		}{
			{
				name: "client_disconnect_with_partial_output_tokens",
				result: &OpenAIForwardResult{
					RequestID:        "req-excl-partial",
					Model:            "gpt-5.1",
					Stream:           true,
					ClientDisconnect: true,
					IncompleteStream: true,
					Usage:            OpenAIUsage{InputTokens: 1000, OutputTokens: 5},
				},
			},
			{
				name: "claude_refusal_type6",
				result: &OpenAIForwardResult{
					RequestID: "req-excl-refusal",
					Model:     "claude-sonnet-4",
					Usage:     OpenAIUsage{InputTokens: 1000, OutputTokens: 0, Refusal: true},
				},
			},
			{
				name: "cyber_blocked_type4",
				result: &OpenAIForwardResult{
					RequestID: "req-excl-cyber",
					Model:     "gpt-5.1",
					Usage:     OpenAIUsage{InputTokens: 1000, OutputTokens: 0},
				},
				cyberBlocked: true,
			},
			{
				name: "deepseek_safety_400_policy_refusal",
				result: &OpenAIForwardResult{
					RequestID:           "req-excl-ds-safety",
					Model:               "gpt-5.1",
					PolicyRefusalBilled: true,
					Usage:               OpenAIUsage{InputTokens: 1000, OutputTokens: 0},
				},
			},
			{
				name: "forced_billing_cost_grok_refusal",
				result: &OpenAIForwardResult{
					RequestID:         "req-excl-forced",
					Model:             "gpt-5.1",
					ForcedBillingCost: 0.05,
					Usage:             OpenAIUsage{InputTokens: 1000, OutputTokens: 0},
				},
			},
			{
				name: "embeddings_endpoint_and_model",
				result: &OpenAIForwardResult{
					RequestID: "req-excl-emb",
					Model:     "text-embedding-3-small",
					Usage:     OpenAIUsage{InputTokens: 1000, OutputTokens: 0},
				},
				inbound: "/v1/embeddings",
			},
			{
				name: "image_generation",
				result: &OpenAIForwardResult{
					RequestID:  "req-excl-img",
					Model:      "gpt-5.1",
					ImageCount: 1,
					ImageSize:  "1K",
					Usage:      OpenAIUsage{InputTokens: 100, OutputTokens: 0},
				},
			},
			{
				name: "web_search_calls_tool",
				result: &OpenAIForwardResult{
					RequestID:      "req-excl-search",
					Model:          "gpt-5.1",
					WebSearchCalls: 1,
				},
			},
			{
				name: "hosted_search_count_with_prompt_tokens",
				result: &OpenAIForwardResult{
					RequestID:        "req-excl-hosted-search",
					Model:            "gpt-5.1",
					ClientDisconnect: true,
					SearchCount:      2,
					Usage:            OpenAIUsage{InputTokens: 500, OutputTokens: 0},
				},
			},
		}

		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
				billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
				svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(
					usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil,
				)
				svc.billingService = newZeroOutputWaiveBillingService()
				searchPrice := 10.0
				groupID := int64(430)
				require.NoError(t, svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
					Result:           tc.result,
					APIKey:           &APIKey{ID: 230, GroupID: &groupID, Group: &Group{ID: groupID, Platform: PlatformOpenAI, RateMultiplier: 1, SearchPricePer1k: &searchPrice}},
					User:             &User{ID: 330},
					Account:          &Account{ID: 130, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
					InboundEndpoint:  tc.inbound,
					UpstreamEndpoint: tc.inbound,
					CyberBlocked:     tc.cyberBlocked,
				}))
				require.Equal(t, 1, usageRepo.calls)
				require.Positive(t, usageRepo.lastLog.ActualCost, "excluded case must stay billed")
				require.Positive(t, billingRepo.lastCmd.BalanceCost, "excluded case must charge balance")
			})
		}
	})

	t.Run("shouldWaiveZeroOutputUserCharge_unit_matrix", func(t *testing.T) {
		tokenMode := string(BillingModeToken)
		perReqMode := string(BillingModePerRequest)
		base := func() zeroOutputBillingWaiveInput {
			return zeroOutputBillingWaiveInput{
				UsageLog: &UsageLog{
					Model:        "gpt-5.1",
					InputTokens:  1000,
					OutputTokens: 0,
					BillingMode:  &tokenMode,
				},
				Cost: &CostBreakdown{
					InputCost:   0.002,
					TotalCost:   0.002,
					ActualCost:  0.002,
					BillingMode: tokenMode,
				},
			}
		}

		// Positive cases: Point 1 & Point 3
		require.True(t, shouldWaiveZeroOutputUserCharge(base()), "Point 3: normal 200 zero output")
		in := base()
		in.ClientDisconnect = true
		require.True(t, shouldWaiveZeroOutputUserCharge(in), "Point 1: client disconnect zero output")
		in.IncompleteStream = true
		require.True(t, shouldWaiveZeroOutputUserCharge(in), "Point 1: client disconnect mid-stream zero output")

		// Point 2: #456 non-client truncated stream
		in = base()
		in.IncompleteStream = true
		require.False(t, shouldWaiveZeroOutputUserCharge(in), "Point 2: #456 non-client incomplete stream stays billed")

		// Point 4 exclusions
		in = base()
		in.UsageLog.RequestType = RequestTypeLive
		require.False(t, shouldWaiveZeroOutputUserCharge(in), "RequestTypeLive stays billed")

		in = base()
		in.Cost.BillingMode = perReqMode
		require.False(t, shouldWaiveZeroOutputUserCharge(in), "non-token BillingMode stays billed")

		in = base()
		in.CacheStorageTokenHours = 10
		require.False(t, shouldWaiveZeroOutputUserCharge(in), "cache storage stays billed")

		in = base()
		in.AudioUsage = &AudioUsage{Mode: "tts", DurationOrUnits: 1}
		require.False(t, shouldWaiveZeroOutputUserCharge(in), "audio usage stays billed")

		in = base()
		in.OCRPages = 2
		require.False(t, shouldWaiveZeroOutputUserCharge(in), "OCR pages stays billed")

		in = base()
		in.NonBillableUpstreamError = true
		require.False(t, shouldWaiveZeroOutputUserCharge(in), "NonBillableUpstreamError stays on #802 path")

		in = base()
		in.UsageLog.OutputTokens = 1
		require.False(t, shouldWaiveZeroOutputUserCharge(in), "positive output tokens stays billed")
	})

	t.Run("non_billable_upstream_error_still_skips_usage_log_and_diag", func(t *testing.T) {
		usageRepo := &zeroOutputWaiveUsageRepoStub{
			openAIRecordUsageLogRepoStub: openAIRecordUsageLogRepoStub{inserted: true},
			assignedID:                   55030,
		}
		billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
		svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(
			usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil,
		)
		svc.billingService = newZeroOutputWaiveBillingService()
		groupID := int64(431)
		require.NoError(t, svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
			Result: &OpenAIForwardResult{
				RequestID:                "req-802-err",
				Model:                    "gpt-5.1",
				NonBillableUpstreamError: true,
				Usage:                    OpenAIUsage{InputTokens: 1000, OutputTokens: 0},
			},
			APIKey:  &APIKey{ID: 231, GroupID: &groupID, Group: &Group{ID: groupID, Platform: PlatformOpenAI, RateMultiplier: 1}},
			User:    &User{ID: 331},
			Account: &Account{ID: 131, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
		}))
		require.Zero(t, usageRepo.calls, "#802 non-billable error must still skip usage_logs")
		require.Empty(t, usageRepo.diags, "#802 non-billable error must still skip diagnostics")
	})
}

func TestZeroOutputWaive_CodeRabbitMajorRegressions(t *testing.T) {
	t.Run("native_gemini_truncated_sse_without_finishReason_stays_billed_456", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		truncatedSSE := "data: {\"candidates\":[{\"content\":{\"parts\":[]}}],\"usageMetadata\":{\"promptTokenCount\":500,\"totalTokenCount\":500}}\n\n"
		svc := newGeminiSignalService("text/event-stream; charset=utf-8", truncatedSSE)
		c, _ := newGeminiNativeTestContext(t)
		account := geminiSignalTestAccount()

		res, err := svc.ForwardNative(context.Background(), c, account, "gemini-3.7-flash", "streamGenerateContent", true, geminiSignalTestRequest())
		require.NoError(t, err)
		require.NotNil(t, res)
		require.False(t, res.ClientDisconnect)
		require.True(t, res.IncompleteStream, "Gemini SSE EOF without finishReason must mark IncompleteStream")
		require.Equal(t, 500, res.Usage.InputTokens)
		require.Zero(t, res.Usage.OutputTokens)

		usageRepo := &zeroOutputWaiveUsageRepoStub{openAIRecordUsageLogRepoStub: openAIRecordUsageLogRepoStub{inserted: true}}
		billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
		gw := newGatewayRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{})
		gw.billingService = newZeroOutputWaiveBillingService()
		groupID := int64(501)
		require.NoError(t, gw.RecordUsage(context.Background(), &RecordUsageInput{
			Result:  res,
			APIKey:  &APIKey{ID: 501, GroupID: &groupID, Group: &Group{ID: groupID, Platform: PlatformGemini, RateMultiplier: 1}},
			User:    &User{ID: 501},
			Account: account,
		}))
		require.Equal(t, 1, usageRepo.calls)
		require.Positive(t, usageRepo.lastLog.ActualCost, "truncated Gemini SSE must remain billed per #456")
		require.Positive(t, billingRepo.lastCmd.BalanceCost)
	})

	t.Run("native_gemini_oauth_buffered_truncated_sse_without_finishReason_stays_billed_456", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		truncatedSSE := "data: {\"response\":{\"candidates\":[{\"content\":{\"parts\":[]}}],\"usageMetadata\":{\"promptTokenCount\":400,\"totalTokenCount\":400}}}\n\n"
		svc := newGeminiSignalService("text/event-stream; charset=utf-8", truncatedSSE)
		svc.tokenProvider = &GeminiTokenProvider{}
		account := &Account{
			ID:       704,
			Platform: PlatformGemini,
			Type:     AccountTypeOAuth,
			Credentials: map[string]any{
				"access_token": "synthetic-access-token",
				"project_id":   "synthetic-project",
			},
		}
		c, _ := newGeminiNativeTestContext(t)
		res, err := svc.ForwardNative(context.Background(), c, account, "gemini-3.7-flash", "generateContent", false, geminiSignalTestRequest())
		require.NoError(t, err)
		require.NotNil(t, res)
		require.False(t, res.ClientDisconnect)
		require.True(t, res.IncompleteStream, "OAuth buffered Gemini SSE EOF without finishReason must mark IncompleteStream")
		require.Equal(t, 400, res.Usage.InputTokens)
		require.Zero(t, res.Usage.OutputTokens)
	})

	t.Run("gemini_chat_completions_compat_truncated_sse_not_masked_by_synthetic_done", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		truncatedSSE := "data: {\"candidates\":[{\"content\":{\"parts\":[]}}],\"usageMetadata\":{\"promptTokenCount\":350,\"totalTokenCount\":350}}\n\n"
		svc := newGeminiSignalService("text/event-stream; charset=utf-8", truncatedSSE)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		reqBody := []byte(`{"model":"gemini-3.7-flash","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(reqBody))

		res, err := svc.ForwardAsChatCompletions(context.Background(), c, geminiSignalTestAccount(), reqBody)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.Contains(t, rec.Body.String(), "data: [DONE]", "downstream receives synthetic DONE")
		require.True(t, res.IncompleteStream, "synthetic downstream DONE must not mask missing upstream finishReason")
		require.Equal(t, 350, res.Usage.InputTokens)
		require.Zero(t, res.Usage.OutputTokens)
	})

	t.Run("gemini_bridge_cyber_policy_prelude_then_client_disconnect_stays_billed", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		preludeConsumed := make(chan struct{})
		preludePayload := []byte("event: error\ndata: {\"type\":\"error\",\"error\":{\"code\":\"cyber_policy\",\"message\":\"blocked by policy\"},\"usage\":{\"input_tokens\":120,\"output_tokens\":0}}\n\n")
		reader := &zeroOutputPreludeThenWaitReader{
			ctx:      ctx,
			payload:  preludePayload,
			onSecond: func() { close(preludeConsumed) },
		}

		svc := &GeminiMessagesCompatService{
			httpUpstream: &geminiBridgeUpstream{do: func(*http.Request) (*http.Response, error) {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": {"text/event-stream"}},
					Body:       reader,
				}, nil
			}},
		}
		account := geminiBridgeAccount(APIProtocolResponses)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1beta/models/gemini-2.5-flash:streamGenerateContent", nil).WithContext(ctx)

		type out struct {
			res *ForwardResult
			err error
		}
		done := make(chan out, 1)
		go func() {
			res, err := svc.ForwardNative(ctx, c, account, "gemini-2.5-flash", "streamGenerateContent", true, []byte(geminiBridgeRequest))
			done <- out{res: res, err: err}
		}()

		<-preludeConsumed
		cancel()

		got := <-done
		require.Error(t, got.err)
		require.NotNil(t, got.res)
		require.True(t, got.res.ClientDisconnect)
		require.True(t, got.res.PolicyRefusalBilled, "pending cyber_policy refusal must survive client disconnect")
		require.False(t, got.res.NonBillableUpstreamError)

		usageRepo := &zeroOutputWaiveUsageRepoStub{openAIRecordUsageLogRepoStub: openAIRecordUsageLogRepoStub{inserted: true}}
		billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
		gw := newGatewayRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{})
		gw.billingService = newZeroOutputWaiveBillingService()
		groupID := int64(502)
		require.NoError(t, gw.RecordUsage(context.Background(), &RecordUsageInput{
			Result:  got.res,
			APIKey:  &APIKey{ID: 502, GroupID: &groupID, Group: &Group{ID: groupID, Platform: PlatformGemini, RateMultiplier: 1}},
			User:    &User{ID: 502},
			Account: account,
		}))
		require.Positive(t, usageRepo.lastLog.ActualCost, "cyber_policy refusal must remain billed even if client disconnects")
		require.Positive(t, billingRepo.lastCmd.BalanceCost)
	})

	t.Run("gemini_bridge_cyber_policy_prelude_superseded_by_completed_clears_policy_refusal", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		body := "event: error\ndata: {\"type\":\"error\",\"error\":{\"code\":\"cyber_policy\",\"message\":\"transient prelude\"}}\n\n" +
			"event: response.completed\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\",\"usage\":{\"input_tokens\":120,\"output_tokens\":0}}}\n\n"
		svc := &GeminiMessagesCompatService{
			httpUpstream: &geminiBridgeUpstream{do: func(*http.Request) (*http.Response, error) {
				return geminiBridgeResponse(body), nil
			}},
		}
		account := geminiBridgeAccount(APIProtocolResponses)
		c, _ := geminiBridgeContext()
		res, err := svc.ForwardNative(context.Background(), c, account, "gemini-2.5-flash", "streamGenerateContent", true, []byte(geminiBridgeRequest))
		require.NoError(t, err)
		require.NotNil(t, res)
		require.False(t, res.PolicyRefusalBilled, "successful terminal must supersede preceding cyber_policy prelude")
		require.False(t, res.IncompleteStream)
	})

	t.Run("excel_bps_buffered_truncated_sse_with_non_nil_v_marks_IncompleteStream_456", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		wire := "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_excel_trunc\",\"status\":\"in_progress\",\"usage\":{\"input_tokens\":250,\"output_tokens\":0}}}\n\n"
		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(wire)),
		}}
		svc, account := excelBPSGatewayFixture(t, upstream)
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		body := []byte(`{"model":"gpt-fixture","stream":false,"prompt_cache_key":"conversation-trunc","input":"hello"}`)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
		c.Set("api_key", &APIKey{ID: 8})

		res, handled, err := svc.forwardSelectedExcelBPS(c.Request.Context(), c, account, body, time.Now(), "gpt-fixture")
		require.True(t, handled)
		require.Error(t, err)
		require.NotNil(t, res)
		require.False(t, res.ClientDisconnect)
		require.False(t, res.NonBillableUpstreamError)
		require.True(t, res.IncompleteStream, "buffered Excel BPS EOF without terminal must mark IncompleteStream even when passthrough returns non-nil result")
		require.Equal(t, 250, res.Usage.InputTokens)
		require.Zero(t, res.Usage.OutputTokens)

		usageRepo := &zeroOutputWaiveUsageRepoStub{openAIRecordUsageLogRepoStub: openAIRecordUsageLogRepoStub{inserted: true}}
		billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
		billSvc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
		billSvc.billingService = newZeroOutputWaiveBillingService()
		groupID := int64(503)
		require.NoError(t, billSvc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
			Result:  res,
			APIKey:  &APIKey{ID: 503, GroupID: &groupID, Group: &Group{ID: groupID, Platform: PlatformOpenAI, RateMultiplier: 1}},
			User:    &User{ID: 503},
			Account: account,
		}))
		require.Positive(t, usageRepo.lastLog.ActualCost, "truncated Excel BPS turn must remain billed per #456")
		require.Positive(t, billingRepo.lastCmd.BalanceCost)
	})

	t.Run("waived_zero_output_preserves_account_quota_with_account_rate_multiplier", func(t *testing.T) {
		rateMult := 1.25
		account := &Account{
			ID:             504,
			Platform:       PlatformOpenAI,
			Type:           AccountTypeAPIKey,
			RateMultiplier: &rateMult,
			Extra:          map[string]any{"quota_limit": 100.0},
		}
		usageRepo := &zeroOutputWaiveUsageRepoStub{openAIRecordUsageLogRepoStub: openAIRecordUsageLogRepoStub{inserted: true}}
		billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
		svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
		svc.billingService = newZeroOutputWaiveBillingService()
		groupID := int64(504)
		require.NoError(t, svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
			Result: &OpenAIForwardResult{
				RequestID:        "req-quota-waive-1",
				Model:            "gpt-5.1",
				ClientDisconnect: true,
				Usage:            OpenAIUsage{InputTokens: 2000, OutputTokens: 0},
			},
			APIKey:  &APIKey{ID: 504, GroupID: &groupID, Group: &Group{ID: groupID, Platform: PlatformOpenAI, RateMultiplier: 2.0}},
			User:    &User{ID: 504},
			Account: account,
		}))
		wantPreWaive := 2000 * 2e-6
		require.Zero(t, usageRepo.lastLog.ActualCost)
		require.Zero(t, usageRepo.lastLog.TotalCost)
		require.NotNil(t, usageRepo.lastLog.AccountStatsCost)
		require.InDelta(t, wantPreWaive, *usageRepo.lastLog.AccountStatsCost, 1e-12)
		require.Zero(t, billingRepo.lastCmd.BalanceCost)
		require.Zero(t, billingRepo.lastCmd.SubscriptionCost)
		require.Zero(t, billingRepo.lastCmd.APIKeyQuotaCost)
		require.Zero(t, billingRepo.lastCmd.APIKeyRateLimitCost)
		require.Zero(t, billingRepo.lastCmd.SubsiteBonusCost)
		require.Zero(t, billingRepo.lastCmd.TeamUsageTotalCost)
		require.Zero(t, billingRepo.lastCmd.TeamUsageActualCost)
		require.InDelta(t, wantPreWaive*rateMult, billingRepo.lastCmd.AccountQuotaCost, 1e-8)

		// Contrast: NonBillableUpstreamError (#802) must keep AccountQuotaCost == 0.
		billingRepo2 := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
		usageRepo2 := &zeroOutputWaiveUsageRepoStub{openAIRecordUsageLogRepoStub: openAIRecordUsageLogRepoStub{inserted: true}}
		svc2 := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo2, billingRepo2, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
		svc2.billingService = newZeroOutputWaiveBillingService()
		require.NoError(t, svc2.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
			Result: &OpenAIForwardResult{
				RequestID:                "req-quota-802-1",
				Model:                    "gpt-5.1",
				NonBillableUpstreamError: true,
				Usage:                    OpenAIUsage{InputTokens: 2000, OutputTokens: 0},
			},
			APIKey:  &APIKey{ID: 504, GroupID: &groupID, Group: &Group{ID: groupID, Platform: PlatformOpenAI, RateMultiplier: 2.0}},
			User:    &User{ID: 504},
			Account: account,
		}))
		require.Zero(t, billingRepo2.lastCmd.AccountQuotaCost)
	})

	t.Run("gemini_cached_contents_input_only_never_waived_or_diagnosed", func(t *testing.T) {
		endpoint := "/v1beta/cachedContents"
		tokenMode := string(BillingModeToken)
		log := &UsageLog{
			RequestID:       GeminiCachedContentUsageRequestIDPrefix + "create:orphan",
			Model:           "gemini-2.5-pro",
			InputTokens:     100000,
			OutputTokens:    0,
			ActualCost:      0.125,
			BillingMode:     &tokenMode,
			InboundEndpoint: &endpoint,
		}
		require.False(t, shouldWaiveZeroOutputUserCharge(zeroOutputBillingWaiveInput{
			UsageLog: log,
			Cost:     &CostBreakdown{InputCost: 0.125, TotalCost: 0.125, ActualCost: 0.125, BillingMode: tokenMode},
		}))
		require.False(t, shouldRecordZeroOutputDiagnostic(log, false, false, false))
	})

	t.Run("gemini_chat_whitespace_finish_reason_stays_incomplete_456", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		sse := "data: {\"candidates\":[{\"content\":{\"role\":\"model\",\"parts\":[]},\"finishReason\":\"   \"}],\"usageMetadata\":{\"promptTokenCount\":120,\"candidatesTokenCount\":0}}\n\n"
		svc := newGeminiSignalService("text/event-stream; charset=utf-8", sse)
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		reqBody := []byte(`{"model":"gemini-3.7-flash","stream":true,"messages":[{"role":"user","content":"hi"}]}`)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", bytes.NewReader(reqBody))

		res, err := svc.ForwardAsChatCompletions(context.Background(), c, geminiSignalTestAccount(), reqBody)
		require.NoError(t, err)
		require.NotNil(t, res)
		require.True(t, res.IncompleteStream, "whitespace-only finishReason must not count as upstream terminal")
	})

	t.Run("excel_bps_local_synthetic_failed_marks_IncompleteStream_456", func(t *testing.T) {
		gin.SetMode(gin.TestMode)
		wire := "event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_excel_syn\",\"status\":\"in_progress\",\"usage\":{\"input_tokens\":250,\"output_tokens\":0}}}\n\n" +
			"data: {\"type\":\"response.output_text.delta\",\"delta\":\"unterminated"
		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       io.NopCloser(strings.NewReader(wire)),
		}}
		svc, account := excelBPSGatewayFixture(t, upstream)
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		body := []byte(`{"model":"gpt-fixture","stream":false,"prompt_cache_key":"conversation-syn","input":"hello"}`)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", bytes.NewReader(body))
		c.Set("api_key", &APIKey{ID: 8})

		res, handled, err := svc.forwardSelectedExcelBPS(c.Request.Context(), c, account, body, time.Now(), "gpt-fixture")
		require.True(t, handled)
		require.Error(t, err)
		require.NotNil(t, res)
		require.False(t, res.NonBillableUpstreamError)
		require.True(t, res.IncompleteStream, "local synthetic response.failed must not count as upstream terminal completion")
	})
}

type zeroOutputPreludeThenWaitReader struct {
	ctx      context.Context
	payload  []byte
	sent     bool
	signaled bool
	onSecond func()
}

func (r *zeroOutputPreludeThenWaitReader) Read(p []byte) (int, error) {
	if !r.sent {
		r.sent = true
		n := copy(p, r.payload)
		r.payload = r.payload[n:]
		if len(r.payload) > 0 {
			r.sent = false
		}
		return n, nil
	}
	if !r.signaled {
		r.signaled = true
		if r.onSecond != nil {
			r.onSecond()
		}
	}
	<-r.ctx.Done()
	return 0, r.ctx.Err()
}

func (r *zeroOutputPreludeThenWaitReader) Close() error { return nil }
