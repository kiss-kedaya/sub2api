//go:build unit

package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openai_compat"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type issue802TeamRecorderStub struct {
	deltas []TeamUsageDailyDelta
}

func (s *issue802TeamRecorderStub) UpsertTeamUsageDaily(_ context.Context, delta TeamUsageDailyDelta) error {
	s.deltas = append(s.deltas, delta)
	return nil
}

func TestIssue802_NonBillableUpstreamErrorSkipsUsageLogAndTeamRollups(t *testing.T) {
	teamID := int64(8021)
	groupID := int64(8022)

	t.Run("openai_standard_mode_skips_usage_and_team_rollups_but_refunds_preauth", func(t *testing.T) {
		usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
		billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
		teamRecorder := &issue802TeamRecorderStub{}
		svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
		svc.SetTeamUsageDailyRecorder(teamRecorder)

		fixture := newPreauthorizationFixture()
		guard, err := fixture.service.Preauthorize(context.Background(), balancePreauthorizationTestRequest())
		require.NoError(t, err)
		ctx := ContextWithBalancePreauthorizationGuard(context.Background(), guard)

		err = svc.RecordUsage(ctx, &OpenAIRecordUsageInput{
			Result: &OpenAIForwardResult{
				RequestID:                "resp_issue802_midstream_failed",
				Usage:                    OpenAIUsage{InputTokens: 212510, OutputTokens: 0},
				Model:                    "gpt-5.4",
				Stream:                   true,
				Duration:                 34679 * time.Millisecond,
				NonBillableUpstreamError: true,
			},
			APIKey:  &APIKey{ID: 1000, TeamID: &teamID, GroupID: &groupID, Group: &Group{ID: groupID, Platform: PlatformOpenAI, RateMultiplier: 1}},
			User:    &User{ID: 2000},
			Account: &Account{ID: 3000, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
		})
		require.NoError(t, err)
		require.Equal(t, 0, usageRepo.calls, "non-billable upstream error must not write usage_logs")
		require.Nil(t, usageRepo.lastLog)
		require.Empty(t, teamRecorder.deltas, "non-billable upstream error must not increment team_usage_daily")
		require.Equal(t, 1, billingRepo.calls, "zero-cost settlement must still claim dedup and release preauth")
		require.NotNil(t, billingRepo.lastCmd)
		require.Zero(t, billingRepo.lastCmd.BalanceCost)
		require.Empty(t, billingRepo.lastCmd.TeamUsageBucketDate, "in-tx team_usage_daily must stay skipped")
		require.Equal(t, 1, fixture.wallet.refundCalls, "preauthorized hold must be refunded")
		require.Zero(t, fixture.repo.finalizedAmount)
	})

	t.Run("openai_simple_mode_skips_usage_and_team_rollups", func(t *testing.T) {
		usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
		teamRecorder := &issue802TeamRecorderStub{}
		svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, nil, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)
		svc.cfg = &config.Config{RunMode: config.RunModeSimple}
		svc.SetTeamUsageDailyRecorder(teamRecorder)

		err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
			Result: &OpenAIForwardResult{
				RequestID:                "resp_issue802_simple",
				Usage:                    OpenAIUsage{InputTokens: 212510},
				Model:                    "gpt-5.4",
				Stream:                   true,
				Duration:                 time.Second,
				NonBillableUpstreamError: true,
			},
			APIKey:  &APIKey{ID: 1000, TeamID: &teamID, GroupID: &groupID, Group: &Group{ID: groupID, Platform: PlatformOpenAI, RateMultiplier: 1}},
			User:    &User{ID: 2000},
			Account: &Account{ID: 3000, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
		})
		require.NoError(t, err)
		require.Equal(t, 0, usageRepo.calls)
		require.Empty(t, teamRecorder.deltas)
	})

	t.Run("openai_billing_error_still_skips_usage_log_when_non_billable", func(t *testing.T) {
		usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
		billingRepo := &openAIRecordUsageBillingRepoStub{err: errors.New("db unavailable")}
		svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)

		err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
			Result: &OpenAIForwardResult{
				RequestID:                "resp_issue802_billing_err",
				Usage:                    OpenAIUsage{InputTokens: 212510},
				Model:                    "gpt-5.4",
				Stream:                   true,
				Duration:                 time.Second,
				NonBillableUpstreamError: true,
			},
			APIKey:  &APIKey{ID: 1000, GroupID: &groupID, Group: &Group{ID: groupID, Platform: PlatformOpenAI, RateMultiplier: 1}},
			User:    &User{ID: 2000},
			Account: &Account{ID: 3000, Platform: PlatformOpenAI, Type: AccountTypeAPIKey},
		})
		require.Error(t, err)
		require.Equal(t, 0, usageRepo.calls)
		require.Nil(t, usageRepo.lastLog)
	})

	t.Run("gateway_service_skips_usage_and_team_rollups_on_non_billable", func(t *testing.T) {
		usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
		billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
		teamRecorder := &issue802TeamRecorderStub{}
		svc := newGatewayRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{})
		svc.SetTeamUsageDailyRecorder(teamRecorder)

		err := svc.RecordUsage(context.Background(), &RecordUsageInput{
			Result: &ForwardResult{
				RequestID:                "msg_issue802_non_billable",
				Usage:                    ClaudeUsage{InputTokens: 150000},
				Model:                    "claude-3-7-sonnet-20250219",
				Stream:                   true,
				Duration:                 time.Second,
				NonBillableUpstreamError: true,
			},
			APIKey:  &APIKey{ID: 1000, TeamID: &teamID, GroupID: &groupID, Group: &Group{ID: groupID, Platform: PlatformAnthropic, RateMultiplier: 1}},
			User:    &User{ID: 2000},
			Account: &Account{ID: 3000, Platform: PlatformAnthropic, Type: AccountTypeAPIKey},
		})
		require.NoError(t, err)
		require.Equal(t, 0, usageRepo.calls)
		require.Nil(t, usageRepo.lastLog)
		require.Empty(t, teamRecorder.deltas)
		require.Equal(t, 1, billingRepo.calls)
		require.Zero(t, billingRepo.lastCmd.BalanceCost)
		require.Empty(t, billingRepo.lastCmd.TeamUsageBucketDate)
	})

	t.Run("forced_billing_still_writes_usage_log", func(t *testing.T) {
		usageRepo := &openAIRecordUsageLogRepoStub{inserted: true}
		billingRepo := &openAIRecordUsageBillingRepoStub{result: &UsageBillingApplyResult{Applied: true}}
		svc := newOpenAIRecordUsageServiceWithBillingRepoForTest(usageRepo, billingRepo, &openAIRecordUsageUserRepoStub{}, &openAIRecordUsageSubRepoStub{}, nil)

		err := svc.RecordUsage(context.Background(), &OpenAIRecordUsageInput{
			Result: &OpenAIForwardResult{
				RequestID:           "resp_issue802_forced_fee",
				Usage:               OpenAIUsage{InputTokens: 100},
				Model:               "grok-4.7",
				Duration:            time.Second,
				ForcedBillingCost:   0.1,
				ForceBalanceBilling: true,
			},
			APIKey:  &APIKey{ID: 1000, GroupID: &groupID, Group: &Group{ID: groupID, Platform: PlatformGrok, RateMultiplier: 1}},
			User:    &User{ID: 2000},
			Account: &Account{ID: 3000, Platform: PlatformGrok, Type: AccountTypeAPIKey},
		})
		require.NoError(t, err)
		require.Equal(t, 1, usageRepo.calls)
		require.NotNil(t, usageRepo.lastLog)
		require.InDelta(t, 0.1, usageRepo.lastLog.ActualCost, 1e-9)
	})
}

func TestIssue802_OpenAIResponsesRecordsActualResponsesUpstreamEndpoint(t *testing.T) {
	gin.SetMode(gin.TestMode)

	for _, tc := range []struct {
		name        string
		passthrough bool
		path        string
		wantEndpt   string
	}{
		{name: "passthrough_responses_probe_false", passthrough: true, path: "/v1/responses", wantEndpt: "/v1/responses"},
		{name: "passthrough_compact_probe_false", passthrough: true, path: "/v1/responses/compact", wantEndpt: "/v1/responses/compact"},
		{name: "forward_responses_probe_false", passthrough: false, path: "/v1/responses", wantEndpt: "/v1/responses"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := []byte(`{"model":"gpt-5.4","input":"hello","stream":false}`)
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest(http.MethodPost, tc.path, bytes.NewReader(body))
			c.Request.Header.Set("Content-Type", "application/json")

			upstream := &httpUpstreamRecorder{resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}, "x-request-id": []string{"rid_issue802_ep"}},
				Body:       io.NopCloser(strings.NewReader(`{"id":"resp_ok","object":"response","status":"completed","model":"gpt-5.4","output":[],"usage":{"input_tokens":12,"output_tokens":3}}`)),
			}}
			svc := &OpenAIGatewayService{
				cfg:          rawChatCompletionsTestConfig(),
				httpUpstream: upstream,
			}
			account := rawChatCompletionsTestAccount()
			account.Extra = map[string]any{
				openai_compat.ExtraKeyResponsesSupported: false,
				"openai_passthrough":                     tc.passthrough,
			}

			result, err := svc.Forward(context.Background(), c, account, body)
			require.NoError(t, err)
			require.NotNil(t, result)
			require.Equal(t, tc.wantEndpt, result.UpstreamEndpoint)
			require.Equal(t, tc.wantEndpt, GetActualOpenAIUpstreamEndpoint(c))
			require.Equal(t, "http://upstream.example"+tc.wantEndpt, upstream.lastReq.URL.String())
		})
	}
}
