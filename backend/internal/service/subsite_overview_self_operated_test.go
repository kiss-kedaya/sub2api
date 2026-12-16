//go:build unit

package service

import (
	"testing"
	"time"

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
	require.Equal(t, 2, got.Groups[0].AccountCount)
	require.Equal(t, 2, got.Groups[0].AnomalousAccountCount)
	require.Len(t, got.Groups[0].Anomalies, 2)
	require.Equal(t, "rate_guard_paused", got.Groups[0].Anomalies[0].PrimaryFilterStatus)
	require.Equal(t, "rate_probe_failed", got.Groups[0].Anomalies[1].PrimaryFilterStatus)
	// White-label sanitization: must not leak "sub2api" or raw URL
	require.NotContains(t, got.Groups[0].Anomalies[1].SummaryReason, "sub2api")
	require.NotContains(t, got.Groups[0].Anomalies[1].SummaryReason, "https://")

	require.Equal(t, int64(11), got.Groups[1].ID)
	require.Equal(t, 1, got.Groups[1].AnomalousAccountCount)
	require.Equal(t, "balance_alerting", got.Groups[1].Anomalies[0].PrimaryFilterStatus)

	// Ungrouped anomaly captured cleanly
	require.Equal(t, 1, got.UngroupedAnomalyCount)
	require.Len(t, got.UngroupedAnomalies, 1)
	require.Equal(t, int64(105), got.UngroupedAnomalies[0].AccountID)
	require.Equal(t, "rate_sync_anomaly", got.UngroupedAnomalies[0].PrimaryFilterStatus)
	require.Contains(t, got.UngroupedAnomalies[0].AnomalyTypes, "balance_paused")
	require.Contains(t, got.UngroupedAnomalies[0].AnomalyTypes, "expired")

	// Upstream balances strictly split by currency (USD: 12.5 + 87.5 + 1.5 = 101.5; CNY: 200.0; foreign 99999 excluded)
	require.Equal(t, 5, got.UpstreamBalance.TotalAPIKeyAccounts)
	require.Equal(t, 4, got.UpstreamBalance.WithBalanceCount)
	require.Equal(t, 3, got.UpstreamBalance.HealthyCount)
	require.Equal(t, 1, got.UpstreamBalance.AlertingCount)
	require.Equal(t, 1, got.UpstreamBalance.PausedCount)
	require.Equal(t, 1, got.UpstreamBalance.FailedCount)
	require.Equal(t, 1, got.UpstreamBalance.StaleCount)

	require.Len(t, got.UpstreamBalance.Currencies, 2)
	require.Equal(t, "CNY", got.UpstreamBalance.Currencies[0].Unit)
	require.InDelta(t, 200.0, got.UpstreamBalance.Currencies[0].Total, 1e-6)
	require.Equal(t, 1, got.UpstreamBalance.Currencies[0].Accounts)
	require.Equal(t, "USD", got.UpstreamBalance.Currencies[1].Unit)
	require.InDelta(t, 101.5, got.UpstreamBalance.Currencies[1].Total, 1e-6)
	require.Equal(t, 3, got.UpstreamBalance.Currencies[1].Accounts)

	// Low balance accounts sorted: paused (#105) -> alerting (#103) -> failed (#102) -> lowest amount (#101 -> #104)
	require.Len(t, got.UpstreamBalance.LowBalanceAccounts, 5)
	require.Equal(t, int64(105), got.UpstreamBalance.LowBalanceAccounts[0].AccountID)
	require.True(t, got.UpstreamBalance.LowBalanceAccounts[0].Paused)
	require.Equal(t, int64(103), got.UpstreamBalance.LowBalanceAccounts[1].AccountID)
	require.True(t, got.UpstreamBalance.LowBalanceAccounts[1].Alerting)
	require.Equal(t, int64(102), got.UpstreamBalance.LowBalanceAccounts[2].AccountID)
	require.True(t, got.UpstreamBalance.LowBalanceAccounts[2].Failed)
}
