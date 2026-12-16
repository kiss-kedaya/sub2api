//go:build unit

package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

func TestNormalizeAccountUpstreamHostDisplay(t *testing.T) {
	require.Equal(t, "api.openai.com", NormalizeAccountUpstreamHostDisplay("https://api.openai.com/v1/responses?foo=bar"))
	require.Equal(t, "relay.example.com:8443", NormalizeAccountUpstreamHostDisplay("https://user:pass@RELAY.EXAMPLE.COM:8443/v1"))
	require.Equal(t, "relay.example.com", NormalizeAccountUpstreamHostDisplay("https://relay.example.com:443/v1"))
	require.Equal(t, "relay.example.com", NormalizeAccountUpstreamHostDisplay("http://relay.example.com:80/v1"))
	require.Equal(t, "", NormalizeAccountUpstreamHostDisplay(""))
	require.Equal(t, "", NormalizeAccountUpstreamHostDisplay(AccountListUpstreamHostDefaultFilter))
	require.Equal(t, "", NormalizeAccountUpstreamHostDisplay("ftp://relay.example.com"))

	acc := &Account{
		ID:          1,
		Name:        "self-1",
		Credentials: map[string]any{"base_url": "https://secret-user:secret-pass@upstream.partner.test/v1/chat?k=1"},
	}
	require.Equal(t, "upstream.partner.test", ExtractAccountUpstreamHostDisplay(acc))
}

func TestAggregateSubsiteSelfOperatedOverview_AnomaliesAndBalances(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	subID := int64(42)
	otherSubID := int64(99)
	bonusMode := SubsiteFundingModeBonusOnly
	balMode := SubsiteFundingModeBalanceOnly

	groups := []Group{
		{ID: 10, Name: "Claude Pro Self", Platform: PlatformAnthropic, Status: StatusActive, SubsiteID: &subID, SelfOperatedFundingMode: &balMode},
		{ID: 11, Name: "OpenAI Bonus", Platform: PlatformOpenAI, Status: StatusActive, SubsiteID: &subID, SelfOperatedFundingMode: &bonusMode},
		{ID: 99, Name: "Foreign Group", Platform: PlatformOpenAI, Status: StatusActive, SubsiteID: &otherSubID},
	}

	future := now.Add(2 * time.Hour)
	past := now.Add(-1 * time.Hour)
	staleTime := now.Add(-10 * time.Minute).Format(time.RFC3339)
	freshTime := now.Add(30 * time.Minute).Format(time.RFC3339)

	accounts := []Account{
		// Group 10: rate guard paused + USD balance ($12.50, healthy)
		{
			ID:          101,
			Name:        "upstream-rate-spike",
			Platform:    PlatformAnthropic,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: false,
			SubsiteID:   &subID,
			GroupIDs:    []int64{10},
			Extra: map[string]any{
				UpstreamRateGuardPauseExtraKey: map[string]any{
					"reason":        "exceeded_selling_price",
					"upstream_rate": 1.8,
					"threshold":     1.2,
				},
				UpstreamBillingProbeExtraKey: map[string]any{
					"status": "ok",
					"balance": map[string]any{
						"status":      "ok",
						"fresh_until": freshTime,
						"data": map[string]any{
							"remaining": 12.5,
							"unit":      "USD",
						},
					},
				},
			},
		},
		// Group 10: unable to fetch upstream rate (probe failed) + white-label leak attempt in last_error
		{
			ID:          102,
			Name:        "upstream-probe-err",
			Platform:    PlatformAnthropic,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			SubsiteID:   &subID,
			GroupIDs:    []int64{10},
			Extra: map[string]any{
				UpstreamBillingProbeExtraKey: map[string]any{
					"status":     "failed",
					"last_error": "sub2api upstream https://internal.secret/v1 failed",
					"balance": map[string]any{
						"status": "failed",
					},
				},
			},
		},
		// Group 11: healthy active with CNY wallet balance (¥200, stale) + low balance alert
		{
			ID:          103,
			Name:        "openai-cny-alert",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			SubsiteID:   &subID,
			GroupIDs:    []int64{11},
			Extra: map[string]any{
				UpstreamBalanceAlertStateExtraKey: map[string]any{
					"alerting":     true,
					"last_balance": 200.0,
				},
				UpstreamBillingProbeExtraKey: map[string]any{
					"status": "ok",
					"balance": map[string]any{
						"status":      "ok",
						"fresh_until": staleTime,
						"data": map[string]any{
							"wallet_balance": 200.0,
							"wallet_unit":    "RMB",
						},
					},
				},
			},
		},
		// Group 11: healthy active USD ($87.50)
		{
			ID:          104,
			Name:        "openai-healthy-usd",
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Schedulable: true,
			SubsiteID:   &subID,
			GroupIDs:    []int64{11},
			Extra: map[string]any{
				UpstreamBillingProbeExtraKey: map[string]any{
					"status": "ok",
					"balance": map[string]any{
						"status":      "ok",
						"fresh_until": freshTime,
						"data": map[string]any{
							"remaining": 87.5,
							"unit":      "usd",
						},
					},
				},
			},
		},
		// Ungrouped: balance_paused + expired + rate_limited
		{
			ID:               105,
			Name:             "ungrouped-paused",
			Platform:         PlatformOpenAI,
			Type:             AccountTypeAPIKey,
			Status:           StatusActive,
			Schedulable:      false,
			SubsiteID:        &subID,
			ExpiresAt:        &past,
			RateLimitResetAt: &future,
			Extra: map[string]any{
				UpstreamBalancePauseExtraKey: map[string]any{
					"balance":   1.5,
					"threshold": 5.0,
				},
				UpstreamBillingProbeExtraKey: map[string]any{
					"status":                    "ok",
					"rate_sync_rejected_reason": "spike_too_high",
					"rate_sync_rejected_value":  4.5,
					"balance": map[string]any{
						"status":      "ok",
						"fresh_until": freshTime,
						"data": map[string]any{
							"remaining": 1.5,
							"unit":      "USD",
						},
					},
				},
			},
		},
		// Foreign subsite account must be ignored completely.
		{
			ID:        999,
			Name:      "foreign-leak-account",
			Platform:  PlatformOpenAI,
			Type:      AccountTypeAPIKey,
			Status:    StatusError,
			SubsiteID: &otherSubID,
			GroupIDs:  []int64{10},
			Extra: map[string]any{
				UpstreamBillingProbeExtraKey: map[string]any{
					"status": "ok",
					"balance": map[string]any{
						"status": "ok",
						"data": map[string]any{
							"remaining": 99999.0,
							"unit":      "USD",
						},
					},
				},
			},
		},
	}

	got := aggregateSubsiteSelfOperatedOverview(subID, groups, accounts, now)
	require.NotNil(t, got)
	require.Equal(t, 2, got.TotalGroups)
	require.Equal(t, 2, got.ActiveGroups)
	require.Equal(t, 5, got.TotalAccounts)
	require.Equal(t, 3, got.ActiveAccounts)
	require.Equal(t, 4, got.AnomalousAccounts)

	// Groups sorted with most anomalies first: Group 10 (2 anomalies) before Group 11 (1 anomaly)
	require.Len(t, got.Groups, 2)
	require.Equal(t, int64(10), got.Groups[0].ID)
	require.Equal(t, 2, got.Groups[0].TotalAccounts)
	require.Equal(t, 2, got.Groups[0].AnomalousAccounts)
	require.Len(t, got.Groups[0].Anomalies, 2)
	require.Equal(t, "rate_guard_paused", got.Groups[0].Anomalies[0].AnomalyType)
	require.Equal(t, "rate_guard_paused", got.Groups[0].Anomalies[0].StatusFilter)
	require.Equal(t, "rate_probe_failed", got.Groups[0].Anomalies[1].AnomalyType)
	require.Equal(t, "rate_probe_failed", got.Groups[0].Anomalies[1].StatusFilter)
	// White-label sanitization: must not leak "sub2api" or raw URL
	require.NotContains(t, got.Groups[0].Anomalies[1].Reason, "sub2api")
	require.NotContains(t, got.Groups[0].Anomalies[1].Reason, "https://")

	require.Equal(t, int64(11), got.Groups[1].ID)
	require.Equal(t, 1, got.Groups[1].AnomalousAccounts)
	require.Equal(t, "balance_alerting", got.Groups[1].Anomalies[0].StatusFilter)

	// Ungrouped anomaly captured cleanly
	require.Equal(t, 1, got.UngroupedAnomalyCount)
	require.Len(t, got.UngroupedAnomalies, 1)
	require.Equal(t, int64(105), got.UngroupedAnomalies[0].ID)
	require.Equal(t, "rate_sync_anomaly", got.UngroupedAnomalies[0].StatusFilter)
	require.Contains(t, got.UngroupedAnomalies[0].AnomalyTypes, "balance_paused")
	require.Contains(t, got.UngroupedAnomalies[0].AnomalyTypes, "expired")

	// Upstream balances strictly split by currency (USD: 12.5 + 87.5 + 1.5 = 101.5; CNY: 200.0; foreign 99999 excluded)
	require.Equal(t, 5, got.UpstreamBalance.TotalAccounts)
	require.Equal(t, 4, got.UpstreamBalance.WithBalance)
	require.Equal(t, 3, got.UpstreamBalance.Healthy)
	require.Equal(t, 1, got.UpstreamBalance.Alerting)
	require.Equal(t, 1, got.UpstreamBalance.Paused)
	require.Equal(t, 1, got.UpstreamBalance.ProbeFailed)
	require.Equal(t, 1, got.UpstreamBalance.Stale)

	require.Len(t, got.UpstreamBalance.Currencies, 2)
	require.Equal(t, "CNY", got.UpstreamBalance.Currencies[0].Currency)
	require.InDelta(t, 200.0, got.UpstreamBalance.Currencies[0].Total, 1e-6)
	require.Equal(t, 1, got.UpstreamBalance.Currencies[0].Accounts)
	require.Equal(t, "USD", got.UpstreamBalance.Currencies[1].Currency)
	require.InDelta(t, 101.5, got.UpstreamBalance.Currencies[1].Total, 1e-6)
	require.Equal(t, 3, got.UpstreamBalance.Currencies[1].Accounts)

	// Low-balance list ONLY includes paused (105), alerting (103), and probe-failed (102) — NEVER healthy (101, 104)!
	require.Len(t, got.UpstreamBalance.LowBalanceAccounts, 3)
	require.Equal(t, int64(105), got.UpstreamBalance.LowBalanceAccounts[0].ID)
	require.Equal(t, "paused", got.UpstreamBalance.LowBalanceAccounts[0].Status)
	require.Equal(t, "balance_paused", got.UpstreamBalance.LowBalanceAccounts[0].StatusFilter)
	require.Equal(t, int64(103), got.UpstreamBalance.LowBalanceAccounts[1].ID)
	require.Equal(t, "alerting", got.UpstreamBalance.LowBalanceAccounts[1].Status)
	require.Equal(t, "balance_alerting", got.UpstreamBalance.LowBalanceAccounts[1].StatusFilter)
	require.Equal(t, int64(102), got.UpstreamBalance.LowBalanceAccounts[2].ID)
	require.Equal(t, "failed", got.UpstreamBalance.LowBalanceAccounts[2].Status)
	require.Equal(t, "rate_probe_failed", got.UpstreamBalance.LowBalanceAccounts[2].StatusFilter)
	require.Nil(t, got.UpstreamBalance.LowBalanceAccounts[2].Balance)

	// Lock canonical JSON wire shape consumed by frontend SubsiteOverviewSelfOperatedCard.vue.
	rawJSON, err := json.Marshal(got)
	require.NoError(t, err)
	var wire map[string]any
	require.NoError(t, json.Unmarshal(rawJSON, &wire))
	require.Contains(t, wire, "total_groups")
	require.Contains(t, wire, "anomalous_accounts")
	ub, ok := wire["upstream_balance"].(map[string]any)
	require.True(t, ok)
	require.Contains(t, ub, "total_accounts")
	require.Contains(t, ub, "with_balance")
	require.Contains(t, ub, "healthy")
	require.Contains(t, ub, "alerting")
	require.Contains(t, ub, "paused")
	require.Contains(t, ub, "probe_failed")
	require.Contains(t, ub, "currencies")
}

func TestAggregateSubsiteSelfOperatedOverview_SharedWalletDeduplication(t *testing.T) {
	now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
	subID := int64(42)
	freshTime := now.Add(30 * time.Minute).Format(time.RFC3339)

	accounts := []Account{
		{
			ID:           201,
			Name:         "shared-wallet-key-1",
			Platform:     PlatformOpenAI,
			Type:         AccountTypeAPIKey,
			Status:       StatusActive,
			Schedulable:  true,
			SubsiteID:    &subID,
			UpstreamHost: "api.shared-vendor.test",
			Extra: map[string]any{
				"upstream_billing_user_id": "u-777",
				UpstreamBillingProbeExtraKey: map[string]any{
					"status": "ok",
					"balance": map[string]any{
						"status":      "ok",
						"fresh_until": freshTime,
						"data": map[string]any{
							"mode":           "unrestricted",
							"remaining":      500.0,
							"wallet_balance": 500.0,
							"unit":           "USD",
						},
					},
				},
			},
		},
		{
			ID:           202,
			Name:         "shared-wallet-key-2",
			Platform:     PlatformOpenAI,
			Type:         AccountTypeAPIKey,
			Status:       StatusActive,
			Schedulable:  true,
			SubsiteID:    &subID,
			UpstreamHost: "api.shared-vendor.test",
			Extra: map[string]any{
				"upstream_billing_user_id": "u-777",
				UpstreamBillingProbeExtraKey: map[string]any{
					"status": "ok",
					"balance": map[string]any{
						"status":      "ok",
						"fresh_until": freshTime,
						"data": map[string]any{
							"mode":           "unrestricted",
							"remaining":      500.0,
							"wallet_balance": 500.0,
							"unit":           "USD",
						},
					},
				},
			},
		},
		{
			ID:           203,
			Name:         "distinct-quota-key-3",
			Platform:     PlatformOpenAI,
			Type:         AccountTypeAPIKey,
			Status:       StatusActive,
			Schedulable:  true,
			SubsiteID:    &subID,
			UpstreamHost: "api.shared-vendor.test",
			Extra: map[string]any{
				"upstream_billing_user_id": "u-777",
				UpstreamBillingProbeExtraKey: map[string]any{
					"status": "ok",
					"balance": map[string]any{
						"status":      "ok",
						"fresh_until": freshTime,
						"data": map[string]any{
							"mode":           "quota_limited",
							"remaining":      25.0,
							"wallet_balance": 500.0,
							"unit":           "USD",
						},
					},
				},
			},
		},
	}

	got := aggregateSubsiteSelfOperatedOverview(subID, nil, accounts, now)
	require.NotNil(t, got)
	require.Equal(t, 3, got.UpstreamBalance.WithBalance)
	require.Len(t, got.UpstreamBalance.Currencies, 1)
	require.Equal(t, "USD", got.UpstreamBalance.Currencies[0].Currency)
	require.Equal(t, 3, got.UpstreamBalance.Currencies[0].Accounts)
	require.InDelta(t, 525.0, got.UpstreamBalance.Currencies[0].Total, 1e-6)
	require.Empty(t, got.UpstreamBalance.LowBalanceAccounts)
}

type overviewProjectionPreferStubAccountRepo struct {
	AccountRepository
	projectionCalls int
	fullListCalls   int
	accounts        []Account
}

func (r *overviewProjectionPreferStubAccountRepo) ListOverviewProjectionBySubsiteID(_ context.Context, _ int64, _ int) ([]Account, error) {
	r.projectionCalls++
	return r.accounts, nil
}

func (r *overviewProjectionPreferStubAccountRepo) ListBySubsiteID(_ context.Context, _ int64, _ pagination.PaginationParams, _, _, _, _ string) ([]Account, *pagination.PaginationResult, error) {
	r.fullListCalls++
	return r.accounts, &pagination.PaginationResult{Total: int64(len(r.accounts))}, nil
}

func (r *overviewProjectionPreferStubAccountRepo) ListAllSelfOperated(_ context.Context, _ *int64, _ pagination.PaginationParams, _, _, _, _ string) ([]Account, *pagination.PaginationResult, error) {
	return nil, nil, nil
}

func (r *overviewProjectionPreferStubAccountRepo) GetByIDForSubsite(_ context.Context, _, _ int64) (*Account, error) {
	return nil, ErrAccountNotFound
}

func TestBuildOwnerSelfOperatedOverviewSummary_PrefersLightweightProjection(t *testing.T) {
	subID := int64(42)
	stubAcc := &overviewProjectionPreferStubAccountRepo{
		accounts: []Account{
			{ID: 1, Name: "proj-acct", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, SubsiteID: &subID},
		},
	}
	svc := &SubsiteConsoleService{}
	svc.SetSelfOperatedDeps(stubAcc, nil, nil)

	got := svc.buildOwnerSelfOperatedOverviewSummary(context.Background(), &Subsite{ID: subID}, time.Now().UTC())
	require.NotNil(t, got)
	require.Equal(t, 1, stubAcc.projectionCalls, "overview must use lightweight zero-decryption projection")
	require.Equal(t, 0, stubAcc.fullListCalls, "overview must NOT fall back to full credential-decrypting ListBySubsiteID")
	require.Equal(t, 1, got.TotalAccounts)
}
