package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type upstreamMonitorSampleRepo struct {
	UpstreamMonitorRepository
	snapshots   []UpstreamProbeSnapshot
	states      map[int64]UpstreamMonitorState
	rules       map[int64]UpstreamAlertRule
	recordErr   error
	applyErr    error
	recordCalls [][]UpstreamAlert
	applyCalls  [][]UpstreamSampleWrite
}

func (r *upstreamMonitorSampleRepo) ListProbeSnapshots(context.Context) ([]UpstreamProbeSnapshot, error) {
	return r.snapshots, nil
}

func (r *upstreamMonitorSampleRepo) LoadSampleStates(context.Context) (map[int64]UpstreamMonitorState, error) {
	return r.states, nil
}

func (r *upstreamMonitorSampleRepo) LoadAlertRules(context.Context) (map[int64]UpstreamAlertRule, error) {
	return r.rules, nil
}

func (r *upstreamMonitorSampleRepo) RecordAlerts(_ context.Context, alerts []UpstreamAlert, since time.Time) (int, error) {
	r.recordCalls = append(r.recordCalls, append([]UpstreamAlert(nil), alerts...))
	if r.recordErr != nil {
		return len(alerts), r.recordErr // A failed transaction can report affected rows before rollback.
	}
	return len(alerts), nil
}

func (r *upstreamMonitorSampleRepo) ApplySamples(_ context.Context, writes []UpstreamSampleWrite, _, _, _ time.Time) error {
	r.applyCalls = append(r.applyCalls, append([]UpstreamSampleWrite(nil), writes...))
	if r.applyErr != nil {
		return r.applyErr
	}
	// Mirror the repository's state advancement so retry tests do not regenerate
	// alerts accidentally from an unchanged mock state.
	for _, write := range writes {
		state := r.states[write.AccountID]
		if write.HasBalance {
			balance := write.Balance
			state.LastBalance, state.LastUnit = &balance, write.Unit
		}
		if write.HasRate {
			rate := write.Rate
			state.LastRate = &rate
		}
		if write.SampledAt != nil {
			state.LastSampleAt = write.SampledAt
		}
		r.states[write.AccountID] = state
	}
	return nil
}

func TestUpstreamMonitorSampleNowKeepsSamplesAndRetriesFailedAlerts(t *testing.T) {
	for _, sampleFails := range []bool{false, true} {
		name := "alerts_fail"
		if sampleFails {
			name = "alerts_and_samples_fail"
		}
		t.Run(name, func(t *testing.T) {
			lastSample := time.Now().UTC().Add(-time.Minute)
			balance, rate := 15.0, 1.0
			recordErr := errors.New("alert write failed")
			applyErr := errors.New("sample write failed")
			repo := &upstreamMonitorSampleRepo{
				snapshots: []UpstreamProbeSnapshot{
					{AccountID: 1, BalanceText: "5", Unit: "USD", RateText: "1.5"},
					{AccountID: 2, BalanceText: "20", Unit: "USD"},
				},
				states: map[int64]UpstreamMonitorState{
					1: {LastBalance: &balance, LastUnit: "USD", LastRate: &rate, LastSampleAt: &lastSample},
				},
				rules:     map[int64]UpstreamAlertRule{1: {AccountID: 1, Threshold: 10, Unit: "USD", Enabled: true}},
				recordErr: recordErr,
			}
			if sampleFails {
				repo.applyErr = applyErr
			}
			svc := NewUpstreamMonitorService(repo)
			hub := NewNotificationHub()
			notified := 0
			hub.Register(NotificationChannelFunc{ChannelName: "test", Send: func(context.Context, NotificationMessage) error {
				notified++
				return nil
			}})
			svc.SetNotificationHub(hub)

			result, err := svc.SampleNow(context.Background())
			require.ErrorIs(t, err, recordErr)
			if sampleFails {
				require.ErrorIs(t, err, applyErr)
			}
			require.Zero(t, result.Alerts, "rolled-back alerts are not recorded")
			require.Zero(t, notified, "an alert must be committed before notification")
			require.Len(t, repo.applyCalls, 1, "alert errors must not skip the sampling transaction")
			require.Len(t, repo.applyCalls[0], 2, "all accounts must still be sampled")
			require.Equal(t, 10.0, repo.applyCalls[0][0].Spend)
			require.True(t, repo.applyCalls[0][0].RateChanged)
			require.Len(t, repo.recordCalls[0], 2)

			repo.recordErr, repo.applyErr = nil, nil
			result, err = svc.SampleNow(context.Background())
			require.NoError(t, err)
			require.Equal(t, 2, result.Alerts)
			require.Len(t, repo.recordCalls, 2, "unchanged snapshots must still retry the failed alert batch")
			require.Len(t, repo.recordCalls[1], len(repo.recordCalls[0]))
			for _, alert := range repo.recordCalls[0] {
				found := false
				for _, retried := range repo.recordCalls[1] {
					if retried.Kind == alert.Kind && retried.AccountID == alert.AccountID {
						found = true
						require.False(t, retried.CreatedAt.Before(alert.CreatedAt))
						alert.CreatedAt = retried.CreatedAt
						require.Equal(t, alert, retried, "retry must preserve event data without duplicates")
					}
				}
				require.True(t, found)
			}
			require.Equal(t, 2, notified)
			if !sampleFails {
				require.Zero(t, result.Sampled)
				require.Zero(t, result.RateChanges, "retrying an alert must not rewrite rate history")
				require.Empty(t, repo.applyCalls[1], "already committed spend must not be counted twice")
			}
			_, err = svc.SampleNow(context.Background())
			require.NoError(t, err)
			require.Len(t, repo.recordCalls, 2, "successful retries must clear pending alerts")
		})
	}
}

func TestUpstreamMonitorSampleNowRetriesOldPendingAlertsWithFreshCooldown(t *testing.T) {
	old := time.Now().UTC().Add(-7 * time.Hour)
	repo := &upstreamMonitorSampleRepo{
		snapshots: []UpstreamProbeSnapshot{{AccountID: 1, BalanceText: "invalid"}},
		states:    map[int64]UpstreamMonitorState{},
	}
	svc := NewUpstreamMonitorService(repo)
	svc.pendingAlerts = map[string]UpstreamAlert{
		"1:rate_jump": {AccountID: 1, Kind: UpstreamAlertKindRateJump, Message: "original rate change", CreatedAt: old},
		"2:rate_jump": {AccountID: 2, Kind: UpstreamAlertKindRateJump, CreatedAt: old},
	}
	before := time.Now().UTC()
	result, err := svc.SampleNow(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, result.Alerts, "missing accounts must not poison retries for existing accounts")
	require.Len(t, repo.recordCalls, 1)
	require.Len(t, repo.recordCalls[0], 1)
	retried := repo.recordCalls[0][0]
	require.Equal(t, int64(1), retried.AccountID)
	require.Equal(t, "original rate change", retried.Message)
	require.False(t, retried.CreatedAt.Before(before), "recording now must start a full six-hour cooldown")
	require.Empty(t, svc.pendingAlerts)
}

func TestBuildUpstreamSampleWritesFirstSnapshot(t *testing.T) {
	now := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	writes := buildUpstreamSampleWrites([]UpstreamProbeSnapshot{
		{AccountID: 7, BalanceText: "12.5", Unit: "USD", RateText: "0.8"},
	}, map[int64]UpstreamMonitorState{}, now)

	require.Len(t, writes, 1)
	require.True(t, writes[0].HasBalance)
	require.Equal(t, 12.5, writes[0].Balance)
	require.Equal(t, "USD", writes[0].Unit)
	require.NotNil(t, writes[0].SampledAt)
	require.True(t, writes[0].HasRate)
	require.False(t, writes[0].RateChanged, "the first rate has no previous value to report")
}

func TestBuildUpstreamSampleWritesSkipsUnchangedWithinWindow(t *testing.T) {
	now := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	lastSample := now.Add(-5 * time.Minute)
	balance := 12.5
	rate := 0.8

	writes := buildUpstreamSampleWrites([]UpstreamProbeSnapshot{
		{AccountID: 7, BalanceText: "12.5", Unit: "USD", RateText: "0.8"},
	}, map[int64]UpstreamMonitorState{
		7: {LastBalance: &balance, LastUnit: "USD", LastRate: &rate, LastSampleAt: &lastSample},
	}, now)

	require.Empty(t, writes)
}

func TestBuildUpstreamSampleWritesRefreshesAfterWindow(t *testing.T) {
	now := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	lastSample := now.Add(-31 * time.Minute)
	balance := 12.5
	rate := 0.8

	writes := buildUpstreamSampleWrites([]UpstreamProbeSnapshot{
		{AccountID: 7, BalanceText: "12.5", Unit: "USD", RateText: "0.8"},
	}, map[int64]UpstreamMonitorState{
		7: {LastBalance: &balance, LastUnit: "USD", LastRate: &rate, LastSampleAt: &lastSample},
	}, now)

	require.Len(t, writes, 1)
	require.NotNil(t, writes[0].SampledAt)
	require.False(t, writes[0].RateChanged)
}

func TestBuildUpstreamSampleWritesDetectsBalanceAndCurrencyChanges(t *testing.T) {
	now := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	lastSample := now.Add(-5 * time.Minute)
	balance := 12.5
	rate := 0.8

	changed := buildUpstreamSampleWrites([]UpstreamProbeSnapshot{
		{AccountID: 7, BalanceText: "9.25", Unit: "USD", RateText: "0.8"},
	}, map[int64]UpstreamMonitorState{
		7: {LastBalance: &balance, LastUnit: "USD", LastRate: &rate, LastSampleAt: &lastSample},
	}, now)
	require.Len(t, changed, 1)
	require.NotNil(t, changed[0].SampledAt)

	currency := buildUpstreamSampleWrites([]UpstreamProbeSnapshot{
		{AccountID: 7, BalanceText: "12.5", Unit: "CNY", RateText: "0.8"},
	}, map[int64]UpstreamMonitorState{
		7: {LastBalance: &balance, LastUnit: "USD", LastRate: &rate, LastSampleAt: &lastSample},
	}, now)
	require.Len(t, currency, 1)
	require.NotNil(t, currency[0].SampledAt)
}

func TestBuildUpstreamSampleWritesDetectsRateChange(t *testing.T) {
	now := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	lastSample := now.Add(-5 * time.Minute)
	balance := 12.5
	rate := 0.8

	writes := buildUpstreamSampleWrites([]UpstreamProbeSnapshot{
		{AccountID: 7, BalanceText: "12.5", Unit: "USD", RateText: "0.65"},
	}, map[int64]UpstreamMonitorState{
		7: {LastBalance: &balance, LastUnit: "USD", LastRate: &rate, LastSampleAt: &lastSample},
	}, now)

	require.Len(t, writes, 1)
	require.True(t, writes[0].RateChanged)
	require.NotNil(t, writes[0].PreviousRate)
	require.Equal(t, 0.8, *writes[0].PreviousRate)
	require.Equal(t, 0.65, writes[0].Rate)
	require.Nil(t, writes[0].SampledAt, "only the rate changed")
}

func TestBuildUpstreamSampleWritesIgnoresInvalidNumbers(t *testing.T) {
	now := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	writes := buildUpstreamSampleWrites([]UpstreamProbeSnapshot{
		{AccountID: 1, BalanceText: "n/a", Unit: "USD"},
		{AccountID: 2, RateText: "NaN"},
	}, map[int64]UpstreamMonitorState{}, now)
	require.Empty(t, writes)
}

func TestFinalizeMarksExpiredBalanceStale(t *testing.T) {
	now := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	freshUntil := now.Add(-time.Minute)
	account := UpstreamMonitorAccount{BalanceStatus: UpstreamBalanceStatusOK, BalanceFreshTo: &freshUntil}
	account.finalize(now)
	require.Equal(t, UpstreamBalanceStatusStale, account.BalanceStatus)

	empty := UpstreamMonitorAccount{}
	empty.finalize(now)
	require.Equal(t, UpstreamBalanceStatusUnknown, empty.BalanceStatus)
}

func TestDownsampleUpstreamPointsKeepsEndpoints(t *testing.T) {
	base := time.Date(2026, 11, 5, 0, 0, 0, 0, time.UTC)
	points := make([]UpstreamMonitorPoint, 0, 1000)
	for i := 0; i < 1000; i++ {
		points = append(points, UpstreamMonitorPoint{Balance: float64(i), SampledAt: base.Add(time.Duration(i) * time.Minute)})
	}
	out := downsampleUpstreamPoints(points, 240)
	require.LessOrEqual(t, len(out), 241)
	require.Equal(t, points[0], out[0])
	require.Equal(t, points[len(points)-1], out[len(out)-1])
}

func TestNormalizeUpstreamMonitorFilter(t *testing.T) {
	filter := normalizeUpstreamMonitorFilter(UpstreamMonitorFilter{BalanceStatus: "bogus", Sort: "drop table", Page: 0, PageSize: 9999})
	require.Empty(t, filter.BalanceStatus)
	require.Equal(t, "name", filter.Sort)
	require.Equal(t, 1, filter.Page)
	require.Equal(t, 200, filter.PageSize)
}

func TestBuildUpstreamSampleWritesSpendOnlyOnBalanceDrop(t *testing.T) {
	now := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	lastSample := now.Add(-10 * time.Minute)
	previous := 10.0

	drop := buildUpstreamSampleWrites([]UpstreamProbeSnapshot{
		{AccountID: 1, BalanceText: "7.25", Unit: "USD"},
	}, map[int64]UpstreamMonitorState{
		1: {LastBalance: &previous, LastUnit: "USD", LastSampleAt: &lastSample},
	}, now)
	require.Len(t, drop, 1)
	require.Equal(t, 2.75, drop[0].Spend, "a balance drop is spend")

	topUp := buildUpstreamSampleWrites([]UpstreamProbeSnapshot{
		{AccountID: 2, BalanceText: "12", Unit: "USD"},
	}, map[int64]UpstreamMonitorState{
		2: {LastBalance: &previous, LastUnit: "USD", LastSampleAt: &lastSample},
	}, now)
	require.Len(t, topUp, 1)
	require.Zero(t, topUp[0].Spend, "a top-up is not spend")

	otherUnit := buildUpstreamSampleWrites([]UpstreamProbeSnapshot{
		{AccountID: 3, BalanceText: "3", Unit: "CNY"},
	}, map[int64]UpstreamMonitorState{
		3: {LastBalance: &previous, LastUnit: "USD", LastSampleAt: &lastSample},
	}, now)
	require.Len(t, otherUnit, 1)
	require.Zero(t, otherUnit[0].Spend, "a currency change cannot be converted into spend")
}

func TestBuildUpstreamAlertsLowBalanceRules(t *testing.T) {
	sampledAt := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	writes := []UpstreamSampleWrite{
		{AccountID: 1, HasBalance: true, Balance: 4.5, Unit: "USD", SampledAt: &sampledAt},
		{AccountID: 2, HasBalance: true, Balance: 0, Unit: "USD", SampledAt: &sampledAt},
		{AccountID: 3, HasBalance: true, Balance: 1, Unit: "USD", SampledAt: &sampledAt},
		{AccountID: 4, HasBalance: true, Balance: 1, Unit: "CNY", SampledAt: &sampledAt},
		{AccountID: 5, HasBalance: true, Balance: 1, Unit: "USD", SampledAt: &sampledAt},
	}
	rules := map[int64]UpstreamAlertRule{
		1: {AccountID: 1, Threshold: 5, Unit: "USD", Enabled: true},
		2: {AccountID: 2, Threshold: 5, Unit: "USD", Enabled: true},
		3: {AccountID: 3, Threshold: 5, Unit: "USD", Enabled: false},
		4: {AccountID: 4, Threshold: 5, Unit: "USD", Enabled: true},
	}

	alerts := buildUpstreamAlerts(writes, rules)
	require.Len(t, alerts, 2)
	require.Equal(t, "balance_low", alerts[0].Kind)
	require.Equal(t, int64(1), alerts[0].AccountID)
	require.Equal(t, "warning", alerts[0].Level)
	require.NotNil(t, alerts[0].Threshold)
	require.Equal(t, "balance_depleted", alerts[1].Kind)
	require.Equal(t, int64(2), alerts[1].AccountID)
	require.Equal(t, "critical", alerts[1].Level)
}

func TestBuildUpstreamAlertsRateJumpThreshold(t *testing.T) {
	sampledAt := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	previous := 0.5
	writes := []UpstreamSampleWrite{
		{AccountID: 1, HasRate: true, Rate: 0.75, PreviousRate: &previous, RateChanged: true, SampledAt: &sampledAt},
	}

	alerts := buildUpstreamAlerts(writes, map[int64]UpstreamAlertRule{
		1: {AccountID: 1, RateMinPct: 10, Enabled: true},
	})
	require.Len(t, alerts, 1)
	require.Equal(t, "rate_jump", alerts[0].Kind)
	require.InDelta(t, 50, UpstreamRateChangePct(previous, 0.75), 0.001)

	strict := buildUpstreamAlerts(writes, map[int64]UpstreamAlertRule{
		1: {AccountID: 1, RateMinPct: 60, Enabled: true},
	})
	require.Empty(t, strict, "a move below the configured percentage stays quiet")
}

func TestUpstreamBeijingDayUsesFixedOffset(t *testing.T) {
	utc := time.Date(2026, 11, 5, 17, 30, 0, 0, time.UTC)
	require.Equal(t, "2026-11-06", UpstreamBeijingDay(utc))
	begin := beginOfUpstreamBeijingDay(utc)
	require.Equal(t, 0, begin.Hour())
	require.Equal(t, 6, begin.Day())
}

func TestParseUpstreamUsageSummaryReadsWindowsAndExpiry(t *testing.T) {
	raw := `{
  "status": "ok",
  "received_at": "2026-11-05T04:00:00Z",
  "data": {
    "is_valid": true,
    "mode": "unrestricted",
    "key_status": "active",
    "plan_name": "Pro 200",
    "unit": "USD",
    "remaining": 12,
    "windows": [
      {"window": "daily", "limit": 5, "used": 4.4, "reset_at": "2026-11-06T00:00:00Z"},
      {"window": "monthly", "limit": 200, "used": 24}
    ],
    "expires_at": "2026-11-20T00:00:00Z"
  }
}`

	usage := ParseUpstreamUsageSummary(raw)
	require.NotNil(t, usage)
	require.Equal(t, "Pro 200", usage.PlanName)
	require.Equal(t, "active", usage.KeyStatus)
	require.Len(t, usage.Windows, 2)
	require.InDelta(t, 12.0, usage.Windows[0].RemainingPct, 0.001)
	require.InDelta(t, 88.0, usage.Windows[1].RemainingPct, 0.001)
	require.NotNil(t, usage.MinRemainingPct)
	require.InDelta(t, 12.0, *usage.MinRemainingPct, 0.001)
	require.NotNil(t, usage.ExpiresAt)
	require.NotNil(t, TightestUpstreamUsageWindow(usage))
	require.Equal(t, "daily", TightestUpstreamUsageWindow(usage).Window)
}

func TestParseUpstreamUsageSummarySkipsWalletOnlyAndFailed(t *testing.T) {
	require.Nil(t, ParseUpstreamUsageSummary(""))
	require.Nil(t, ParseUpstreamUsageSummary("null"))
	require.Nil(t, ParseUpstreamUsageSummary(`{"status":"failed","data":{"remaining":3}}`))
	require.Nil(t, ParseUpstreamUsageSummary(`{"status":"ok","data":{"unit":"USD"}}`))
}

func TestParseUpstreamUsageSummaryPreservesPlanNameWhenStatusNotOK(t *testing.T) {
	for _, status := range []string{"failed", "pending", "unsupported"} {
		usage := ParseUpstreamUsageSummary(`{"status":"` + status + `","received_at":"2026-11-05T04:00:00Z","data":{"plan_name":"Pro 200","unit":"USD","remaining":12,"windows":[{"window":"daily","limit":5,"used":4.9}]}}`)
		require.NotNil(t, usage, status)
		require.Equal(t, "Pro 200", usage.PlanName, status)
		require.Equal(t, status, usage.Status)
		require.Empty(t, usage.Windows, "%s snapshots must not expose stale quota windows", status)
		require.Nil(t, usage.Limit, status)

		// Non-ok usage summary must never trigger quota/expiry alerts.
		alerts := buildUpstreamUsageAlerts([]UpstreamProbeSnapshot{{AccountID: 7, Usage: usage}}, map[int64]UpstreamAlertRule{7: {Enabled: true, UsageMinPct: 20}}, time.Date(2026, 11, 5, 4, 5, 0, 0, time.UTC))
		require.Empty(t, alerts, status)
	}
}

func TestBuildUpstreamSampleWritesSkipsFailedBalanceSnapshots(t *testing.T) {
	now := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	prevRate := 1.0
	writes := buildUpstreamSampleWrites([]UpstreamProbeSnapshot{
		{AccountID: 1, BalanceStatus: UpstreamBalanceStatusFailed, BalanceText: "99.5", Unit: "USD"},
		{AccountID: 2, BalanceStatus: UpstreamBalanceStatusFailed, BalanceText: "99.5", Unit: "USD", RateText: "1.2"},
		{AccountID: 3, BalanceStatus: UpstreamBalanceStatusOK, BalanceText: "15.0", Unit: "USD"},
		{AccountID: 4, BalanceStatus: UpstreamBalanceStatusPending, BalanceText: "88.0", Unit: "USD"},
	}, map[int64]UpstreamMonitorState{
		2: {LastRate: &prevRate},
	}, now)
	require.Len(t, writes, 2)
	require.Equal(t, int64(2), writes[0].AccountID)
	require.False(t, writes[0].HasBalance, "failed balance must not be sampled")
	require.Nil(t, writes[0].SampledAt)
	require.True(t, writes[0].RateChanged)
	require.Equal(t, int64(3), writes[1].AccountID)
	require.True(t, writes[1].HasBalance)
	require.Equal(t, 15.0, writes[1].Balance)
}

func TestNormalizeUpstreamMonitorFilterAcceptsPending(t *testing.T) {
	filter := normalizeUpstreamMonitorFilter(UpstreamMonitorFilter{BalanceStatus: "pending"})
	require.Equal(t, UpstreamBalanceStatusPending, filter.BalanceStatus)
}

func TestParseUpstreamUsageSummaryUsesKeyQuotaWhenNoWindows(t *testing.T) {
	usage := ParseUpstreamUsageSummary(`{"status":"ok","data":{"mode":"quota_limited","unit":"USD","quota_limit":10,"quota_used":7.5}}`)
	require.NotNil(t, usage)
	require.NotNil(t, usage.MinRemainingPct)
	require.InDelta(t, 25.0, *usage.MinRemainingPct, 0.001)
	require.NotNil(t, usage.Remaining)
	require.InDelta(t, 2.5, *usage.Remaining, 0.001)
}

func TestBuildUpstreamUsageAlertsQuotaAndExpiry(t *testing.T) {
	now := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	received := now.Add(-10 * time.Minute)
	expires := now.Add(3 * 24 * time.Hour)
	snapshots := []UpstreamProbeSnapshot{{
		AccountID: 7,
		Usage: &UpstreamUsageSummary{
			Status:     UpstreamBillingProbeStatusOK,
			Unit:       "USD",
			ReceivedAt: &received,
			ExpiresAt:  &expires,
			Windows: []UpstreamUsageWindow{
				{Window: "daily", Limit: 5, Used: 4.6, Remaining: 0.4, RemainingPct: 8},
			},
			MinRemainingPct: func() *float64 { value := 8.0; return &value }(),
		},
	}}
	rules := map[int64]UpstreamAlertRule{
		7: {AccountID: 7, Enabled: true, UsageMinPct: 20, ExpireDays: 7},
	}

	alerts := buildUpstreamUsageAlerts(snapshots, rules, now)
	require.Len(t, alerts, 2)
	require.Equal(t, UpstreamAlertKindQuotaLow, alerts[0].Kind)
	require.Equal(t, "warning", alerts[0].Level)
	require.Contains(t, alerts[0].Message, "日额度剩余 8.0%")
	require.Equal(t, UpstreamAlertKindExpiring, alerts[1].Kind)
	require.Contains(t, alerts[1].Message, "到期")
}

func TestBuildUpstreamUsageAlertsRespectsRulesAndFreshness(t *testing.T) {
	now := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)
	stale := now.Add(-48 * time.Hour)
	fresh := now.Add(-time.Hour)
	lowPct := func() *float64 { value := 50.0; return &value }()
	base := UpstreamUsageSummary{
		Status:          UpstreamBillingProbeStatusOK,
		Unit:            "USD",
		MinRemainingPct: lowPct,
		Windows:         []UpstreamUsageWindow{{Window: "monthly", Limit: 10, Used: 5, Remaining: 5, RemainingPct: 50}},
	}
	staleUsage := base
	staleUsage.ReceivedAt = &stale
	freshUsage := base
	freshUsage.ReceivedAt = &fresh

	require.Empty(t, buildUpstreamUsageAlerts([]UpstreamProbeSnapshot{{AccountID: 7, Usage: &staleUsage}}, map[int64]UpstreamAlertRule{7: {Enabled: true}}, now),
		"a stale snapshot must not keep alerting")
	require.Empty(t, buildUpstreamUsageAlerts([]UpstreamProbeSnapshot{{AccountID: 7, Usage: &freshUsage}}, map[int64]UpstreamAlertRule{}, now),
		"an account without a rule stays silent")
	require.Empty(t, buildUpstreamUsageAlerts([]UpstreamProbeSnapshot{{AccountID: 7, Usage: &freshUsage}}, map[int64]UpstreamAlertRule{7: {Enabled: true, UsageMinPct: 10}}, now),
		"50% remaining stays above a 10% threshold")
}

func TestBuildUpstreamSampleWritesDoesNotRecordSpendAcrossBalanceScopes(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	prevTime := now.Add(-10 * time.Minute)
	prevRemaining := 19.5

	// Switching from a key-remaining baseline ("USD") to wallet scope ("USD|w")
	// must reset the baseline without counting the scope change as spend.
	writes := buildUpstreamSampleWrites([]UpstreamProbeSnapshot{
		{AccountID: 7, BalanceStatus: UpstreamBalanceStatusOK, BalanceText: "3.0", BalanceScope: "wallet", Unit: "USD"},
	}, map[int64]UpstreamMonitorState{
		7: {LastBalance: &prevRemaining, LastUnit: "USD", LastSampleAt: &prevTime},
	}, now)
	require.Len(t, writes, 1)
	require.Equal(t, "USD", writes[0].Unit, "persisted sample/daily display unit must stay clean")
	require.Equal(t, "USD|w", writes[0].BalanceStateUnit)
	require.Zero(t, writes[0].Spend, "scope switch from remaining to wallet must not record bogus spend")

	// Subsequent drop within the same wallet scope records real spend.
	prevWallet := 3.0
	writes = buildUpstreamSampleWrites([]UpstreamProbeSnapshot{
		{AccountID: 7, BalanceStatus: UpstreamBalanceStatusOK, BalanceText: "2.25", BalanceScope: "wallet", Unit: "USD"},
	}, map[int64]UpstreamMonitorState{
		7: {LastBalance: &prevWallet, LastUnit: "USD|w", LastSampleAt: &prevTime},
	}, now)
	require.Len(t, writes, 1)
	require.InDelta(t, 0.75, writes[0].Spend, 0.0001)

	// Switching back from wallet scope ("USD|w") to finite remaining ("USD")
	// also resets baseline with zero spend and still triggers depletion at 0.
	writes = buildUpstreamSampleWrites([]UpstreamProbeSnapshot{
		{AccountID: 7, BalanceStatus: UpstreamBalanceStatusOK, BalanceText: "0", BalanceScope: "", Unit: "USD"},
	}, map[int64]UpstreamMonitorState{
		7: {LastBalance: &prevRemaining, LastUnit: "USD|w", LastSampleAt: &prevTime},
	}, now)
	require.Len(t, writes, 1)
	require.Zero(t, writes[0].Spend)
	alerts := buildUpstreamAlerts(writes, map[int64]UpstreamAlertRule{
		7: {AccountID: 7, Threshold: 0, Unit: "USD", Enabled: true},
	})
	require.Len(t, alerts, 1)
	require.Equal(t, UpstreamAlertKindBalanceDepleted, alerts[0].Kind)
}

func TestBuildUpstreamSampleWritesGuardsSentinelsUnlimitedAnomalyAndWalletDedup(t *testing.T) {
	now := time.Date(2026, 12, 20, 12, 0, 0, 0, time.UTC)
	prevTime := now.Add(-10 * time.Minute)
	prev1000 := 1000.0
	prev10 := 10.0
	prevWallet := 500.0

	writes := buildUpstreamSampleWrites([]UpstreamProbeSnapshot{
		// Negative sentinel skipped completely.
		{AccountID: 1, BalanceStatus: UpstreamBalanceStatusOK, BalanceText: "-1", Unit: "USD"},
		// Unlimited without finite wallet skipped.
		{AccountID: 2, BalanceStatus: UpstreamBalanceStatusOK, BalanceText: "999999", Unlimited: true, Unit: "USD"},
		// Unlimited with wallet_status=unlimited skipped.
		{AccountID: 3, BalanceStatus: UpstreamBalanceStatusOK, BalanceText: "50", Unlimited: true, BalanceScope: "wallet", WalletStatus: "unlimited", Unit: "USD"},
		// Unlimited New API key with finite available wallet kept.
		{AccountID: 4, BalanceStatus: UpstreamBalanceStatusOK, BalanceText: "50", Unlimited: true, BalanceScope: "wallet", WalletStatus: "available", Unit: "USD"},
		// High-balance cliff drop (>90% and <=1 or <10%): updates snapshot but skips spend.
		{AccountID: 5, BalanceStatus: UpstreamBalanceStatusOK, BalanceText: "0", Unit: "USD"},
		// Small balance drop (10 -> 0): normal depletion spend recorded.
		{AccountID: 6, BalanceStatus: UpstreamBalanceStatusOK, BalanceText: "0", Unit: "USD"},
		// Currency alias RMB -> CNY matches previous CNY with no false currency reset.
		{AccountID: 7, BalanceStatus: UpstreamBalanceStatusOK, BalanceText: "8", Unit: "rmb"},
		// Two accounts sharing the same proven wallet: only counted once for spend.
		{AccountID: 8, BalanceStatus: UpstreamBalanceStatusOK, BalanceText: "480", BalanceScope: "wallet", WalletUserID: 77, UpstreamSite: "relay.example.com", Unit: "USD"},
		{AccountID: 9, BalanceStatus: UpstreamBalanceStatusOK, BalanceText: "480", BalanceScope: "wallet", WalletUserID: 77, UpstreamSite: "relay.example.com", Unit: "USD"},
		// Two accounts with proven u1: wallet_group_key share one wallet spend per batch.
		{AccountID: 10, BalanceStatus: UpstreamBalanceStatusOK, BalanceText: "490", BalanceScope: "wallet", WalletGroupKey: "u1:abc", Unit: "USD"},
		{AccountID: 11, BalanceStatus: UpstreamBalanceStatusOK, BalanceText: "490", BalanceScope: "wallet", WalletGroupKey: "u1:abc", Unit: "USD"},
		// Two different accounts with route-only r1: and distinct API-key proofs MUST NOT merge spend.
		{AccountID: 12, BalanceStatus: UpstreamBalanceStatusOK, BalanceText: "490", BalanceScope: "wallet", WalletGroupKey: "r1:shared-route", WalletRouteIdentity: "v2:key-1", Unit: "USD"},
		{AccountID: 13, BalanceStatus: UpstreamBalanceStatusOK, BalanceText: "490", BalanceScope: "wallet", WalletGroupKey: "r1:shared-route", WalletRouteIdentity: "v2:key-2", Unit: "USD"},
		// Two duplicate accounts with identical wallet_route_identity (same API key) share spend once.
		{AccountID: 14, BalanceStatus: UpstreamBalanceStatusOK, BalanceText: "490", BalanceScope: "wallet", WalletRouteIdentity: "v2:same-key", Unit: "USD"},
		{AccountID: 15, BalanceStatus: UpstreamBalanceStatusOK, BalanceText: "490", BalanceScope: "wallet", WalletRouteIdentity: "v2:same-key", Unit: "USD"},
	}, map[int64]UpstreamMonitorState{
		5:  {LastBalance: &prev1000, LastUnit: "USD", LastSampleAt: &prevTime},
		6:  {LastBalance: &prev10, LastUnit: "USD", LastSampleAt: &prevTime},
		7:  {LastBalance: &prev10, LastUnit: "CNY", LastSampleAt: &prevTime},
		8:  {LastBalance: &prevWallet, LastUnit: "USD|w", LastSampleAt: &prevTime},
		9:  {LastBalance: &prevWallet, LastUnit: "USD|w", LastSampleAt: &prevTime},
		10: {LastBalance: &prevWallet, LastUnit: "USD|w", LastSampleAt: &prevTime},
		11: {LastBalance: &prevWallet, LastUnit: "USD|w", LastSampleAt: &prevTime},
		12: {LastBalance: &prevWallet, LastUnit: "USD|w", LastSampleAt: &prevTime},
		13: {LastBalance: &prevWallet, LastUnit: "USD|w", LastSampleAt: &prevTime},
		14: {LastBalance: &prevWallet, LastUnit: "USD|w", LastSampleAt: &prevTime},
		15: {LastBalance: &prevWallet, LastUnit: "USD|w", LastSampleAt: &prevTime},
	}, now)

	byID := make(map[int64]UpstreamSampleWrite, len(writes))
	for _, w := range writes {
		byID[w.AccountID] = w
	}
	require.NotContains(t, byID, int64(1))
	require.NotContains(t, byID, int64(2))
	require.NotContains(t, byID, int64(3))
	require.Contains(t, byID, int64(4))
	require.Equal(t, 50.0, byID[4].Balance)

	require.Contains(t, byID, int64(5))
	require.NotNil(t, byID[5].SampledAt)
	require.Zero(t, byID[5].Spend, "cliff drop >90% from high balance must not pollute daily spend")

	require.InDelta(t, 10.0, byID[6].Spend, 0.0001)
	require.Equal(t, "CNY", byID[7].Unit)
	require.InDelta(t, 2.0, byID[7].Spend, 0.0001)

	require.InDelta(t, 20.0, byID[8].Spend+byID[9].Spend, 0.0001, "shared uid wallet spend must count once per batch")
	require.InDelta(t, 10.0, byID[10].Spend+byID[11].Spend, 0.0001, "shared u1 group key wallet spend must count once per batch")
	require.InDelta(t, 20.0, byID[12].Spend+byID[13].Spend, 0.0001, "route-only r1 keys with distinct proofs must not merge spend")
	require.InDelta(t, 10.0, byID[14].Spend+byID[15].Spend, 0.0001, "identical wallet_route_identity proof must count spend once")
}

func TestNormalizeUpstreamAlertFilterAllKindsAndDefaultWindow(t *testing.T) {
	for _, kind := range []string{
		UpstreamAlertKindBalanceLow,
		UpstreamAlertKindBalanceDepleted,
		UpstreamAlertKindRateJump,
		UpstreamAlertKindQuotaLow,
		UpstreamAlertKindExpiring,
	} {
		f := normalizeUpstreamAlertFilter(UpstreamAlertFilter{Kind: kind, Acked: "open"})
		require.Equal(t, kind, f.Kind)
		daysAgo := time.Since(f.From).Hours() / 24
		require.InDelta(t, 90, daysAgo, 1, "open alerts must default to 90d window")
	}
	bogus := normalizeUpstreamAlertFilter(UpstreamAlertFilter{Kind: "not_real", Acked: "acked"})
	require.Empty(t, bogus.Kind)
	require.InDelta(t, 7, time.Since(bogus.From).Hours()/24, 1)
}

type upstreamMonitorOpsRepoStub struct {
	UpstreamMonitorRepository
	overview      UpstreamMonitorOverview
	spend         []UpstreamSpendTotal
	openByKind    map[string]int
	ackReq        UpstreamAlertAckBatchRequest
	ackBefore     *time.Time
	ackCount      int64
	unhealthyIDs  []int64
	lastStatuses  []string
	lastLimit     int
	allowedIDs    map[int64]bool
	filteredInput []int64
	snapshots     []UpstreamProbeSnapshot
	states        map[int64]UpstreamMonitorState
	rules         map[int64]UpstreamAlertRule
	appliedWrites int
}

func (s *upstreamMonitorOpsRepoStub) Overview(context.Context, time.Time) (UpstreamMonitorOverview, error) {
	return s.overview, nil
}
func (s *upstreamMonitorOpsRepoStub) SpendTotals(context.Context, time.Time) ([]UpstreamSpendTotal, error) {
	return s.spend, nil
}
func (s *upstreamMonitorOpsRepoStub) OpenAlertCountsByKind(context.Context, time.Time) (map[string]int, error) {
	return s.openByKind, nil
}
func (s *upstreamMonitorOpsRepoStub) AckAlertsBatch(_ context.Context, req UpstreamAlertAckBatchRequest, before *time.Time) (int64, error) {
	s.ackReq = req
	s.ackBefore = before
	return s.ackCount, nil
}
func (s *upstreamMonitorOpsRepoStub) FilterMainSiteActiveAccountIDs(_ context.Context, ids []int64) ([]int64, error) {
	s.filteredInput = append([]int64{}, ids...)
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if s.allowedIDs == nil || s.allowedIDs[id] {
			out = append(out, id)
		}
	}
	return out, nil
}
func (s *upstreamMonitorOpsRepoStub) ListUnhealthyAccountIDs(_ context.Context, statuses []string, limit int) ([]int64, error) {
	s.lastStatuses = statuses
	s.lastLimit = limit
	return s.unhealthyIDs, nil
}
func (s *upstreamMonitorOpsRepoStub) ListProbeSnapshots(context.Context) ([]UpstreamProbeSnapshot, error) {
	return s.snapshots, nil
}
func (s *upstreamMonitorOpsRepoStub) LoadSampleStates(context.Context) (map[int64]UpstreamMonitorState, error) {
	return s.states, nil
}
func (s *upstreamMonitorOpsRepoStub) LoadAlertRules(context.Context) (map[int64]UpstreamAlertRule, error) {
	return s.rules, nil
}
func (s *upstreamMonitorOpsRepoStub) ApplySamples(_ context.Context, writes []UpstreamSampleWrite, _, _, _ time.Time) error {
	s.appliedWrites += len(writes)
	return nil
}

type upstreamMonitorProberStub struct {
	calledIDs []int64
	results   []UpstreamBillingProbeResult
}

func (p *upstreamMonitorProberStub) ProbeAccounts(_ context.Context, ids []int64) []UpstreamBillingProbeResult {
	p.calledIDs = append([]int64{}, ids...)
	return p.results
}

func TestUpstreamMonitorOverviewAlertsByKindAndAckBatchAndProbeUnhealthy(t *testing.T) {
	repo := &upstreamMonitorOpsRepoStub{
		overview: UpstreamMonitorOverview{
			TotalAccounts: 10, Healthy: 5, Pending: 0, Stale: 1, Failed: 2, Unsupported: 1, Unknown: 1, UniqueWallets: 4,
		},
		openByKind:   map[string]int{UpstreamAlertKindRateJump: 3, UpstreamAlertKindQuotaLow: 2},
		ackCount:     5,
		unhealthyIDs: []int64{11, 12},
		snapshots:    []UpstreamProbeSnapshot{{AccountID: 11, BalanceStatus: UpstreamBalanceStatusOK, BalanceText: "5", Unit: "USD"}},
	}
	svc := NewUpstreamMonitorService(repo)

	overview, err := svc.Overview(context.Background())
	require.NoError(t, err)
	require.EqualValues(t, 5, overview.OpenAlerts)
	require.Equal(t, 3, overview.OpenAlertsByKind[UpstreamAlertKindRateJump])
	require.Equal(t, 2, overview.OpenAlertsByKind[UpstreamAlertKindQuotaLow])
	require.Equal(t, 0, overview.OpenAlertsByKind[UpstreamAlertKindBalanceLow])
	require.Equal(t, 0, overview.OpenAlertsByKind[UpstreamAlertKindBalanceDepleted])
	require.Equal(t, 0, overview.OpenAlertsByKind[UpstreamAlertKindExpiring])

	_, err = svc.AckAlertsBatch(context.Background(), UpstreamAlertAckBatchRequest{})
	require.Error(t, err)
	_, err = svc.AckAlertsBatch(context.Background(), UpstreamAlertAckBatchRequest{Kind: "bogus"})
	require.Error(t, err)
	_, err = svc.AckAlertsBatch(context.Background(), UpstreamAlertAckBatchRequest{IDs: []int64{0}})
	require.Error(t, err)
	tooMany := make([]int64, 501)
	for i := range tooMany {
		tooMany[i] = int64(i + 1)
	}
	_, err = svc.AckAlertsBatch(context.Background(), UpstreamAlertAckBatchRequest{IDs: tooMany})
	require.Error(t, err)

	acked, err := svc.AckAlertsBatch(context.Background(), UpstreamAlertAckBatchRequest{IDs: []int64{3, 3, 4}, Kind: UpstreamAlertKindQuotaLow, BeforeDays: 7})
	require.NoError(t, err)
	require.EqualValues(t, 5, acked)
	require.Equal(t, []int64{3, 4}, repo.ackReq.IDs)
	require.NotNil(t, repo.ackBefore)

	_, err = svc.ProbeUnhealthy(context.Background(), UpstreamProbeUnhealthyRequest{})
	require.ErrorIs(t, err, ErrUpstreamBillingProbeUnavailable)

	prober := &upstreamMonitorProberStub{
		results: []UpstreamBillingProbeResult{
			{AccountID: 11, Snapshot: &UpstreamBillingProbeSnapshot{Balance: &UpstreamBalanceSnapshot{Status: UpstreamBillingProbeStatusOK}}},
			{AccountID: 12, Error: "upstream timeout"},
		},
	}
	svc.SetProbeService(prober)
	res, err := svc.ProbeUnhealthy(context.Background(), UpstreamProbeUnhealthyRequest{Limit: 99})
	require.NoError(t, err)
	require.Equal(t, []string{UpstreamBalanceStatusFailed, UpstreamBalanceStatusStale}, repo.lastStatuses)
	require.Equal(t, UpstreamBillingProbeMaxBatchSize, repo.lastLimit)
	require.Equal(t, []int64{11, 12}, prober.calledIDs)
	require.Equal(t, 2, res.Requested)
	require.Equal(t, 2, res.Probed)
	require.Equal(t, 1, res.Succeeded)
	require.Equal(t, 1, res.Failed)
	require.Equal(t, 1, repo.appliedWrites, "ProbeUnhealthy must refresh monitor snapshots via SampleNow")

	// Explicit account_ids must be filtered to main-site, non-deleted, non-disabled accounts.
	repo.allowedIDs = map[int64]bool{11: true}
	res, err = svc.ProbeUnhealthy(context.Background(), UpstreamProbeUnhealthyRequest{AccountIDs: []int64{11, 99, 11}, Limit: 5})
	require.NoError(t, err)
	require.Equal(t, []int64{11, 99}, repo.filteredInput)
	require.Equal(t, []int64{11}, prober.calledIDs)
	require.Equal(t, 1, res.Requested)
	require.Equal(t, []int64{11}, res.AccountIDs)
}

func TestUpstreamMonitorAccountScopedPaginationAndRuleUnitNormalization(t *testing.T) {
	// RateChanges and Alerts must preserve explicit page > 1 even when account_id > 0.
	rateFilter := struct {
		gotPage int
	}{}
	repo := &upstreamMonitorOpsRepoStubWithQueries{
		onRateChanges: func(f UpstreamRateFilter) { rateFilter.gotPage = f.Page },
	}
	svc := NewUpstreamMonitorService(repo)
	_, _, err := svc.RateChanges(context.Background(), UpstreamRateFilter{AccountID: 7, Page: 2, PageSize: 20})
	require.NoError(t, err)
	require.Equal(t, 2, rateFilter.gotPage)

	alertFilter := normalizeUpstreamAlertFilter(UpstreamAlertFilter{AccountID: 7, Page: 2, PageSize: 20})
	require.Equal(t, 2, alertFilter.Page)

	// SaveAlertRule normalizes RMB/usd while keeping empty unit as wildcard.
	saved, err := svc.SaveAlertRule(context.Background(), UpstreamAlertRule{AccountID: 7, Unit: " rmb ", Threshold: 10, Enabled: true})
	require.NoError(t, err)
	require.Equal(t, "CNY", saved.Unit)
	savedWildcard, err := svc.SaveAlertRule(context.Background(), UpstreamAlertRule{AccountID: 7, Unit: " ", Threshold: 10, Enabled: true})
	require.NoError(t, err)
	require.Empty(t, savedWildcard.Unit)

	// buildUpstreamAlerts normalizes rule.Unit ("RMB"/"usd") against write.Unit ("CNY"/"USD").
	now := time.Date(2026, 12, 21, 0, 0, 0, 0, time.UTC)
	alerts := buildUpstreamAlerts(
		[]UpstreamSampleWrite{
			{AccountID: 1, HasBalance: true, Balance: 5, Unit: "CNY", SampledAt: &now},
			{AccountID: 2, HasBalance: true, Balance: 0, Unit: "USD", SampledAt: &now},
		},
		map[int64]UpstreamAlertRule{
			1: {AccountID: 1, Threshold: 10, Unit: "RMB", Enabled: true},
			2: {AccountID: 2, Threshold: 10, Unit: "usd", Enabled: true},
		},
	)
	require.Len(t, alerts, 2)
	require.Equal(t, "balance_low", alerts[0].Kind)
	require.Equal(t, "CNY", alerts[0].Unit)
	require.Equal(t, "balance_depleted", alerts[1].Kind)
	require.Equal(t, "USD", alerts[1].Unit)
}

type upstreamMonitorOpsRepoStubWithQueries struct {
	upstreamMonitorOpsRepoStub
	onRateChanges func(UpstreamRateFilter)
}

func (s *upstreamMonitorOpsRepoStubWithQueries) RateChanges(_ context.Context, filter UpstreamRateFilter) ([]UpstreamRateChange, int64, error) {
	if s.onRateChanges != nil {
		s.onRateChanges(filter)
	}
	return []UpstreamRateChange{}, 0, nil
}
func (s *upstreamMonitorOpsRepoStubWithQueries) UpsertAlertRule(_ context.Context, rule UpstreamAlertRule) (UpstreamAlertRule, error) {
	return rule, nil
}

func TestUpstreamWalletGroupKeyExcludesAPIKeyAndSupportsUserID(t *testing.T) {
	accA := &Account{ID: 1, Credentials: map[string]any{"base_url": "https://relay.example.com/v1", "api_key": "key-alpha"}}
	accB := &Account{ID: 2, Credentials: map[string]any{"base_url": "https://relay.example.com/v1", "api_key": "key-beta"}}
	dataA, err := parseUpstreamNewAPIUsageResponse([]byte(`{"code":true,"data":{"object":"token_usage","user_id":88,"unlimited_quota":true,"user_quota":{"total_available":500000}}}`), 500000)
	require.NoError(t, err)
	dataB, err := parseUpstreamNewAPIUsageResponse([]byte(`{"code":true,"data":{"object":"token_usage","user_id":88,"unlimited_quota":true,"user_quota":{"total_available":500000}}}`), 500000)
	require.NoError(t, err)

	stampUpstreamWalletMetadata(accA, upstreamBillingProbeTarget{apiKey: "key-alpha"}, "https://relay.example.com/v1", dataA)
	stampUpstreamWalletMetadata(accB, upstreamBillingProbeTarget{apiKey: "key-beta"}, "https://relay.example.com/v1", dataB)

	require.EqualValues(t, 88, dataA[UpstreamBillingUserIDExtraKey])
	require.Equal(t, dataA["wallet_group_key"], dataB["wallet_group_key"])
	groupKeyA, ok := dataA["wallet_group_key"].(string)
	require.True(t, ok)
	require.True(t, len(groupKeyA) > 3 && groupKeyA[:3] == "u1:")
	require.NotEqual(t, dataA["wallet_route_identity"], dataB["wallet_route_identity"])

	dataNoUIDA := map[string]any{}
	dataNoUIDB := map[string]any{}
	stampUpstreamWalletMetadata(accA, upstreamBillingProbeTarget{apiKey: "key-alpha"}, "https://relay.example.com/v1", dataNoUIDA)
	stampUpstreamWalletMetadata(accB, upstreamBillingProbeTarget{apiKey: "key-beta"}, "https://relay.example.com/v1", dataNoUIDB)
	require.Equal(t, dataNoUIDA["wallet_group_key"], dataNoUIDB["wallet_group_key"])
	groupKeyNoUIDA, ok := dataNoUIDA["wallet_group_key"].(string)
	require.True(t, ok)
	require.True(t, len(groupKeyNoUIDA) > 3 && groupKeyNoUIDA[:3] == "r1:")

	dataOtherProxy := map[string]any{}
	stampUpstreamWalletMetadata(accB, upstreamBillingProbeTarget{apiKey: "key-beta", proxyURL: "http://proxy.example.com:8080"}, "https://relay.example.com/v1", dataOtherProxy)
	require.NotEqual(t, dataNoUIDA["wallet_group_key"], dataOtherProxy["wallet_group_key"])
}

type upstreamMonitorDedupModeRepoStub struct {
	upstreamMonitorOpsRepoStub
	lastOverviewMode string
	lastTrendMode    string
	trendPoints      []UpstreamTrendPoint
}

func (s *upstreamMonitorDedupModeRepoStub) OverviewWithDedupMode(_ context.Context, _ time.Time, dedupMode string) (UpstreamMonitorOverview, error) {
	s.lastOverviewMode = dedupMode
	return s.overview, nil
}

func (s *upstreamMonitorDedupModeRepoStub) TrendWithDedupMode(_ context.Context, _ time.Time, dedupMode string) ([]UpstreamTrendPoint, error) {
	s.lastTrendMode = dedupMode
	return s.trendPoints, nil
}

func TestUpstreamMonitorOverviewAndTrendDedupModeDelegation(t *testing.T) {
	require.Equal(t, UpstreamBalanceDedupModeSite, NormalizeUpstreamBalanceDedupMode(""))
	require.Equal(t, UpstreamBalanceDedupModeSite, NormalizeUpstreamBalanceDedupMode("  SITE "))
	require.Equal(t, UpstreamBalanceDedupModeWallet, NormalizeUpstreamBalanceDedupMode("wallet"))
	require.Equal(t, UpstreamBalanceDedupModeAccount, NormalizeUpstreamBalanceDedupMode("account"))
	require.Equal(t, UpstreamBalanceDedupModeSite, NormalizeUpstreamBalanceDedupMode("bogus"))

	repo := &upstreamMonitorDedupModeRepoStub{
		upstreamMonitorOpsRepoStub: upstreamMonitorOpsRepoStub{
			overview: UpstreamMonitorOverview{
				TotalAccounts: 80,
				WithBalance:   80,
				UniqueWallets: 6,
				UniqueSites:   6,
				Currencies: []UpstreamCurrencyTotal{
					{Unit: "USD", Total: 2800, Accounts: 80, UniqueWallets: 6, UniqueSites: 6, DedupMode: "site"},
				},
			},
		},
		trendPoints: []UpstreamTrendPoint{{Day: "2026-12-22", Unit: "USD", Accounts: 6}},
	}
	svc := NewUpstreamMonitorService(repo)

	ov, err := svc.Overview(context.Background())
	require.NoError(t, err)
	require.Equal(t, UpstreamBalanceDedupModeSite, repo.lastOverviewMode)
	require.Equal(t, UpstreamBalanceDedupModeSite, ov.DedupMode)
	require.EqualValues(t, 74, ov.Currencies[0].CollapsedAccounts)

	ovWallet, err := svc.OverviewWithDedupMode(context.Background(), "wallet")
	require.NoError(t, err)
	require.Equal(t, UpstreamBalanceDedupModeWallet, repo.lastOverviewMode)
	require.Equal(t, UpstreamBalanceDedupModeWallet, ovWallet.DedupMode)

	pts, err := svc.TrendWithDedupMode(context.Background(), 14, "account")
	require.NoError(t, err)
	require.Equal(t, UpstreamBalanceDedupModeAccount, repo.lastTrendMode)
	require.Len(t, pts, 1)
}

func TestUpstreamMonitorSampleNowDeduplicatesBalanceAlertsByUpstream(t *testing.T) {
	prevRate := 1.0
	repo := &upstreamMonitorSampleRepo{
		snapshots: []UpstreamProbeSnapshot{
			// 3 accounts on the same custom relay (different path prefixes, no user_id) -> 1 consolidated alert
			{AccountID: 1, BalanceStatus: UpstreamBalanceStatusOK, BalanceText: "4", Unit: "USD", UpstreamSite: "https://relay1.example.com", RateText: "1.5"},
			{AccountID: 2, BalanceStatus: UpstreamBalanceStatusOK, BalanceText: "4", Unit: "USD", UpstreamSite: "https://relay1.example.com/claude"},
			{AccountID: 3, BalanceStatus: UpstreamBalanceStatusOK, BalanceText: "4", Unit: "USD", UpstreamSite: "https://relay1.example.com/openai"},
			// 2 accounts on relay2 with DISTINCT user_ids -> 2 separate alerts
			{AccountID: 4, BalanceStatus: UpstreamBalanceStatusOK, BalanceText: "3", Unit: "USD", UpstreamSite: "https://relay2.example.com", WalletUserID: 101},
			{AccountID: 5, BalanceStatus: UpstreamBalanceStatusOK, BalanceText: "2", Unit: "USD", UpstreamSite: "https://relay2.example.com", WalletUserID: 202},
			// 2 accounts on official OpenAI API -> NOT collapsed, 2 separate alerts
			{AccountID: 6, BalanceStatus: UpstreamBalanceStatusOK, BalanceText: "1", Unit: "USD", UpstreamSite: "https://api.openai.com"},
			{AccountID: 7, BalanceStatus: UpstreamBalanceStatusOK, BalanceText: "1.5", Unit: "USD", UpstreamSite: "https://api.openai.com"},
		},
		states: map[int64]UpstreamMonitorState{
			1: {LastRate: &prevRate},
		},
		rules: map[int64]UpstreamAlertRule{
			1: {AccountID: 1, Threshold: 10, Unit: "USD", RateMinPct: 10, Enabled: true},
			2: {AccountID: 2, Threshold: 10, Unit: "USD", Enabled: true},
			3: {AccountID: 3, Threshold: 10, Unit: "USD", Enabled: true},
			4: {AccountID: 4, Threshold: 10, Unit: "USD", Enabled: true},
			5: {AccountID: 5, Threshold: 10, Unit: "USD", Enabled: true},
			6: {AccountID: 6, Threshold: 10, Unit: "USD", Enabled: true},
			7: {AccountID: 7, Threshold: 10, Unit: "USD", Enabled: true},
		},
	}

	svc := NewUpstreamMonitorService(repo)
	hub := NewNotificationHub()
	var published []NotificationMessage
	hub.Register(NotificationChannelFunc{ChannelName: "test", Send: func(_ context.Context, msg NotificationMessage) error {
		published = append(published, msg)
		return nil
	}})
	svc.SetNotificationHub(hub)

	res, err := svc.SampleNow(context.Background())
	require.NoError(t, err)
	// Expected alerts: 1 (relay1 balance_low) + 1 (acct 1 rate_jump) + 2 (relay2 uid 101 & 202) + 2 (official openai 6 & 7) = 6
	require.Equal(t, 6, res.Alerts)
	require.Len(t, repo.recordCalls, 1)
	require.Len(t, repo.recordCalls[0], 6)

	var relay1BalanceAlerts []UpstreamAlert
	var relay1RateAlerts []UpstreamAlert
	for _, al := range repo.recordCalls[0] {
		if al.AccountID <= 3 && al.Kind == UpstreamAlertKindBalanceLow {
			relay1BalanceAlerts = append(relay1BalanceAlerts, al)
		}
		if al.AccountID == 1 && al.Kind == UpstreamAlertKindRateJump {
			relay1RateAlerts = append(relay1RateAlerts, al)
		}
	}
	require.Len(t, relay1BalanceAlerts, 1, "3 accounts on relay1 must collapse into 1 balance_low alert")
	require.Equal(t, int64(1), relay1BalanceAlerts[0].AccountID)
	require.Contains(t, relay1BalanceAlerts[0].Message, "relay1.example.com")
	require.Contains(t, relay1BalanceAlerts[0].Message, "共 3 个账号受影响")
	require.Len(t, relay1RateAlerts, 1, "rate_jump must not be suppressed by balance alert dedup")

	var foundUpDedupe bool
	for _, msg := range published {
		if msg.Metadata["upstream_host"] == "relay1.example.com" {
			foundUpDedupe = true
			require.Contains(t, msg.DedupeKey, "upstream:alert:up:")
		}
	}
	require.True(t, foundUpDedupe)

	// Next cycle: a 4th sibling account on relay1 drops low within 6h -> suppressed by per-upstream cooldown!
	repo.snapshots = append(repo.snapshots, UpstreamProbeSnapshot{
		AccountID: 8, BalanceStatus: UpstreamBalanceStatusOK, BalanceText: "3.5", Unit: "USD", UpstreamSite: "https://relay1.example.com/v1",
	})
	repo.rules[8] = UpstreamAlertRule{AccountID: 8, Threshold: 10, Unit: "USD", Enabled: true}
	res2, err := svc.SampleNow(context.Background())
	require.NoError(t, err)
	require.Zero(t, res2.Alerts, "sibling account on relay1 within 6h cooldown must be suppressed")

	// Escalation from balance_low to balance_depleted on relay1 MUST fire immediately.
	repo.snapshots[0].BalanceText = "0"
	res3, err := svc.SampleNow(context.Background())
	require.NoError(t, err)
	require.Equal(t, 1, res3.Alerts)
	require.Equal(t, UpstreamAlertKindBalanceDepleted, repo.recordCalls[1][0].Kind)
}
