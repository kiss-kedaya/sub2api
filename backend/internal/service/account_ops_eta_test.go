package service

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestComputeAccountOpsEta_DualSourceCalibrationAndExternalSpend(t *testing.T) {
	base := time.Date(2026, 12, 21, 10, 0, 0, 0, time.UTC)
	obs1 := base
	spend0 := AccountOpsSpendSummary{
		Spend5m: 5, Spend15m: 15, Spend60m: 60,
		Requests5m: 5, Requests15m: 15, Requests60m: 60,
		ObservedMinutes: 60, Source: "redis",
	}

	// USD gateway-only before second probe.
	s1 := ComputeAccountOpsEta(base, 100, "USD", &obs1, "w1", 20, nil, spend0, AccountOpsEtaState{}, "ep-1")
	require.Equal(t, AccountOpsConfidenceGatewayOnly, s1.Confidence)
	require.True(t, s1.ReliableRate)
	require.NotNil(t, s1.BurnRatePerMin)
	require.InDelta(t, 1.0, *s1.BurnRatePerMin, 0.001)

	// Non-USD uncalibrated stays uncalibrated and does NOT trigger alerts.
	sUncal := ComputeAccountOpsEta(base, 100, "CNY", &obs1, "w-cny", 20, nil, spend0, AccountOpsEtaState{}, "ep-cny")
	require.Equal(t, AccountOpsConfidenceUncalibrated, sUncal.Confidence)
	require.False(t, sUncal.ReliableRate)
	require.False(t, sUncal.TierEval.ShouldNotify)

	// 10m later: balance dropped by 25 USD while gateway saw steady $1/m (calibrates k=2.5, rBlend=2.5 == rProbe=2.5 -> blended).
	obs2 := base.Add(10 * time.Minute)
	minuteMicros := map[int64]int64{}
	for i := 0; i < 10; i++ {
		minuteMicros[base.Add(time.Duration(i)*time.Minute).Unix()/60] = 1_000_000 // $1/m
	}
	spend2 := AccountOpsSpendSummary{
		Spend5m: 5, Spend15m: 15, Spend60m: 60,
		Requests5m: 5, Requests15m: 15, Requests60m: 60,
		ObservedMinutes: 60, MinuteMicros: minuteMicros, Source: "redis",
	}
	s2 := ComputeAccountOpsEta(obs2, 75, "USD", &obs2, "w1", 20, nil, spend2, s1.NextState, "ep-2")
	require.Equal(t, AccountOpsConfidenceCalibrated, s2.Confidence)
	require.True(t, s2.NextState.KCalibrated)
	require.InDelta(t, 2.5, s2.NextState.EwmaK, 0.01)
	require.Equal(t, "blended", s2.RateSource)
	require.NotNil(t, s2.BurnRateProbe)
	require.InDelta(t, 2.5, *s2.BurnRateProbe, 0.001)

	// External spend scenario: already calibrated k=1.0, gateway 1/m, probe drops 2.0/m (> 1.25x).
	calState := AccountOpsEtaState{
		PrevBalance: ptrEtaFloat(80), PrevAt: base.Format(time.RFC3339Nano),
		PrevUnit: "USD", PrevWalletID: "w2", EwmaK: 1.0, KCalibrated: true,
	}
	obs3 := base.Add(10 * time.Minute)
	sExt := ComputeAccountOpsEta(obs3, 60, "USD", &obs3, "w2", 10, nil, spend2, calState, "ep-ext")
	require.Equal(t, "external_probe", sExt.RateSource)
	require.InDelta(t, 2.0, *sExt.BurnRatePerMin, 0.01)
}

func TestComputeAccountOpsEta_TwoRoundConfirmAndAntiSpike(t *testing.T) {
	now := time.Date(2026, 12, 21, 11, 0, 0, 0, time.UTC)
	obs := now
	// 5m spike (10 USD/m) vs 15m baseline (1 USD/m): R_5m capped at 3*R_15m = 3.
	spend := AccountOpsSpendSummary{
		Spend5m: 50, Spend15m: 15, Spend60m: 60,
		Requests5m: 20, Requests15m: 40, Requests60m: 100,
		ObservedMinutes: 60, Source: "redis",
	}
	// R_blend = 0.5*1 + 0.3*3 + 0.2*1 = 1.6 USD/m; balance=40 -> ETA=25m (crosses 60/30 -> triggers 30).
	s1 := ComputeAccountOpsEta(now, 40, "USD", &obs, "w1", 10, nil, spend, AccountOpsEtaState{}, "ep-1")
	require.InDelta(t, 1.6, *s1.BurnRatePerMin, 0.001)
	require.False(t, s1.TierEval.ShouldNotify, "1st scan holds until 2nd confirmation")
	require.Equal(t, 1, s1.NextState.BreachConfirmCount)

	s2 := ComputeAccountOpsEta(now.Add(time.Minute), 40, "USD", &obs, "w1", 10, nil, spend, s1.NextState, "ep-2")
	require.True(t, s2.TierEval.ShouldNotify)
	require.Equal(t, 30, s2.TierEval.TriggeredTier)
	require.Equal(t, []int{60}, s2.TierEval.SkippedTiers)
	require.Equal(t, 30, s2.NextState.LowestTierNotified)
}

func TestAccountOpsLegacyCooldownSoftClampAndRepeatValidation(t *testing.T) {
	// Legacy config with cooldown_minutes=10 and repeat_minutes=15 loads cleanly (NOT wiped!).
	legacy := `{"enabled":true,"recipient":"ops@example.invalid","cooldown_minutes":10,"balance_thresholds":[{"account_id":7,"enabled":true,"threshold":20,"unit":"USD","repeat_minutes":15}]}`
	settings := &accountOpsSettingsStub{raw: legacy}
	svc := NewAccountOpsService(settings, &accountOpsRepoStub{}, nil)
	cfg, err := svc.GetConfig(context.Background())
	require.NoError(t, err)
	require.True(t, cfg.Enabled)
	require.Len(t, cfg.BalanceThresholds, 1)
	require.Equal(t, 30, cfg.CooldownMinutes)
	require.NotNil(t, cfg.BalanceThresholds[0].RepeatMinutes)
	require.Equal(t, 30, *cfg.BalanceThresholds[0].RepeatMinutes)
	require.True(t, cfg.usesEtaAlerts())
	require.Equal(t, []int{60, 30, 20, 10, 5}, cfg.EtaTiers)

	// Saving cooldown_minutes < 30 is rejected.
	low := 15
	_, err = svc.SaveNotificationSettings(context.Background(), AccountOpsNotificationSettings{CooldownMinutes: &low})
	require.ErrorIs(t, err, ErrAccountOpsConfigValidation)

	// Changing repeat_minutes does NOT change opsCriteria fingerprint.
	require.True(t, cfg.CooldownClamped)
	c1 := AccountOpsConfig{BalanceThresholds: []AccountOpsBalanceRule{{AccountID: 7, Enabled: true, Threshold: 20, Unit: "USD", RepeatMinutes: opsInt(30), EtaEnabled: opsBool(true)}}}
	c2 := AccountOpsConfig{BalanceThresholds: []AccountOpsBalanceRule{{AccountID: 7, Enabled: true, Threshold: 20, Unit: "USD", RepeatMinutes: opsInt(120), EtaEnabled: opsBool(false)}}}
	k1, _, _, _ := opsCriteria(c1, 7, "balance_threshold")
	k2, _, _, _ := opsCriteria(c2, 7, "balance_threshold")
	require.Equal(t, k1, k2)
}

func TestAccountOpsEta_SumSinceStrictAndNonUSDCalibrationGuard(t *testing.T) {
	obs := time.Date(2026, 12, 21, 10, 0, 55, 0, time.UTC)
	sameMin := obs.Unix() / 60
	spend := AccountOpsSpendSummary{
		MinuteMicros: map[int64]int64{
			sameMin:     5_000_000, // must NOT be double-counted for probe at 10:00:55
			sameMin + 1: 2_000_000,
		},
	}
	require.InDelta(t, 2.0, spend.SumSince(obs), 0.0001)

	// Non-USD first extreme ratio (clamped at 20.0) does NOT mark calibrated.
	base := time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)
	prev := AccountOpsEtaState{
		PrevBalance: ptrEtaFloat(200), PrevAt: base.Format(time.RFC3339Nano), PrevUnit: "CNY", PrevWalletID: "w-cny",
	}
	sExtreme := ComputeAccountOpsEta(base.Add(10*time.Minute), 10, "CNY", ptrTime(base.Add(10*time.Minute)), "w-cny", 20, nil,
		AccountOpsSpendSummary{MinuteMicros: map[int64]int64{base.Unix() / 60: 100_000}}, prev, "ep-cny")
	require.False(t, sExtreme.NextState.KCalibrated)
	require.Equal(t, 0, sExtreme.NextState.KCalibSamples)

	// Non-USD reasonable ratios require >=2 samples before marking calibrated.
	sSample1 := ComputeAccountOpsEta(base.Add(10*time.Minute), 150, "CNY", ptrTime(base.Add(10*time.Minute)), "w-cny", 20, nil,
		AccountOpsSpendSummary{MinuteMicros: map[int64]int64{base.Unix() / 60: 10_000_000}}, prev, "ep-cny-1")
	require.False(t, sSample1.NextState.KCalibrated)
	require.Equal(t, 1, sSample1.NextState.KCalibSamples)

	sSample2 := ComputeAccountOpsEta(base.Add(20*time.Minute), 100, "CNY", ptrTime(base.Add(20*time.Minute)), "w-cny", 20, nil,
		AccountOpsSpendSummary{MinuteMicros: map[int64]int64{base.Add(10*time.Minute).Unix() / 60: 10_000_000}}, sSample1.NextState, "ep-cny-2")
	require.True(t, sSample2.NextState.KCalibrated)
	require.Equal(t, 2, sSample2.NextState.KCalibSamples)

	// mergeWalletSpendSummaries isolates different-wallet peers.
	merged := mergeWalletSpendSummaries(1, "", []accountOpsThresholdMember{
		{id: 1, account: &Account{ID: 1}},
		{id: 2, account: &Account{ID: 2}},
	}, map[int64]AccountOpsSpendSummary{
		1: {Spend5m: 3.0},
		2: {Spend5m: 99.0},
	})
	require.InDelta(t, 3.0, merged.Spend5m, 0.0001)
}

func TestAccountOpsWebhookNewEtaTemplateVariables(t *testing.T) {
	tmpl := `{"rate":"{{burn_rate}}","eta":"{{eta_minutes}}","tier":"{{tier}}","rem":"{{remaining}}","unit":"{{unit}}","title":"{{title}}"}`
	_, err := parseAccountOpsTemplate(tmpl)
	require.NoError(t, err)

	svc := NewAccountOpsService(&accountOpsSettingsStub{}, &accountOpsRepoStub{}, nil)
	bal, thr, rate, eta := 12.5, 20.0, 0.5, 25.0
	tier := 30
	msg := svc.notificationMessage(&AccountOpsEvent{
		AccountID: 9, AccountName: "demo", Kind: "balance_eta", Phase: "alert",
		LastSeen: time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC),
		Details: &AccountOpsDetails{
			Balance: &bal, Threshold: &thr, Unit: "USD",
			BurnRatePerMin: &rate, ETAMinutes: &eta, Tier: &tier, SkippedTiers: []int{60},
		},
	})
	payload, err := accountOpsCustomPayload(tmpl, msg)
	require.NoError(t, err)
	raw, _ := json.Marshal(payload)
	require.Contains(t, string(raw), `"rate":"0.5"`)
	require.Contains(t, string(raw), `"eta":"25.0"`)
	require.Contains(t, string(raw), `"tier":"30"`)
	require.Contains(t, string(raw), `"rem":"12.5"`)
	require.Contains(t, string(raw), `"unit":"USD"`)
	require.Contains(t, msg.plain, "已穿过 60 分钟档")
}

func TestUpstreamBalanceAlertCooldownAndBoundaryUnified(t *testing.T) {
	require.Equal(t, 30, clampUpstreamBalanceAlertCooldown(0))
	require.Equal(t, 30, clampUpstreamBalanceAlertCooldown(5))
	require.Equal(t, 30, clampUpstreamBalanceAlertCooldown(15))
	require.Equal(t, 60, clampUpstreamBalanceAlertCooldown(60))
	require.Equal(t, 1440, clampUpstreamBalanceAlertCooldown(10080))

	thr := 10.0
	cfg := UpstreamBalanceAlertConfig{Enabled: true, Threshold: &thr}
	require.True(t, shouldTriggerUpstreamBalanceAlert(cfg, 10.0))
	require.False(t, shouldRecoverUpstreamBalanceAlert(cfg, &UpstreamBalanceAlertState{Alerting: true}, 10.0))
	require.True(t, shouldRecoverUpstreamBalanceAlert(cfg, &UpstreamBalanceAlertState{Alerting: true}, 10.01))
}

func TestAccountOpsGroupBalanceAnchorSkipsUnprovenFirstMember(t *testing.T) {
	now := time.Now().UTC()
	fresh := now.Add(-time.Minute)
	until := now.Add(10 * time.Minute)
	a1 := &Account{
		ID: 1, Name: "unproven-first", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true,
		Credentials: map[string]any{"api_key": "k1", "base_url": "https://example.invalid"},
		Extra:       map[string]any{"upstream_billing_provider": "newapi", "upstream_billing_user_id": 42},
	}
	a2 := &Account{
		ID: 2, Name: "proven-second", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true,
		Credentials: map[string]any{"api_key": "k2", "base_url": "https://example.invalid"},
		Extra: map[string]any{
			"upstream_billing_provider": "newapi",
			"upstream_billing_user_id":  42,
			UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{
				Status:       UpstreamBillingProbeStatusOK,
				UpstreamKind: UpstreamKindNewAPI,
				Balance: &UpstreamBalanceSnapshot{
					Status: "ok", ReceivedAt: &fresh, FreshUntil: &until,
					Data: map[string]any{"wallet_balance": 3.0, "unit": "USD"},
				},
			},
		},
	}
	// Mark a2 with its own valid wallet_route_identity proof.
	target := upstreamBillingProbeTarget{apiKey: "k2"}
	authID := upstreamNewAPIResponseIdentity(a2, target, "https://example.invalid", false)
	probeSnap, ok := a2.Extra[UpstreamBillingProbeExtraKey].(*UpstreamBillingProbeSnapshot)
	require.True(t, ok)
	probeSnap.Balance.Data["wallet_route_identity"] = "v2:" + hexString(authID)

	cfg := AccountOpsConfig{
		Enabled:           true,
		GroupsInitialized: true,
		Groups:            []AccountOpsGroup{{ID: "manual-wallet", Name: "Wallet", AccountIDs: []int64{1, 2}}},
		BalanceThresholds: []AccountOpsBalanceRule{{AccountID: 1, Enabled: true, Threshold: 5.0, Unit: "USD", RepeatMinutes: opsInt(30)}},
	}
	svc := NewAccountOpsService(&accountOpsSettingsStub{}, &accountOpsRepoStub{}, nil)
	members := []accountOpsThresholdMember{{id: 1, account: a1}, {id: 2, account: a2}}
	group := AccountOpsGroupAssignment{ID: "manual-wallet", Name: "Wallet", Mode: "manual"}
	// When rule owner (a1) lacks wallet proof, do NOT substitute a2's unrelated wallet balance.
	_, stateUnproven := svc.assessThresholdGroup(context.Background(), group, members, "balance_threshold", cfg, now)
	require.Equal(t, "unknown", stateUnproven)

	// When rule owner (a2) holds proof, assessThresholdGroup reads a2 cleanly.
	cfg.BalanceThresholds[0].AccountID = 2
	ev, state := svc.assessThresholdGroup(context.Background(), group, members, "balance_threshold", cfg, now)
	require.Equal(t, "active", state)
	require.NotNil(t, ev)
	require.Equal(t, int64(2), ev.AccountID)
	require.Equal(t, 3.0, *ev.Details.Balance)
	require.Equal(t, 30, ev.RepeatMinutes)
}

func TestAccountOpsEta_ProbeOnlyTwoRoundConfirmRearmGenAndSingleAccountIdentity(t *testing.T) {
	now := time.Date(2026, 12, 21, 14, 0, 0, 0, time.UTC)
	obs1 := now.Add(-10 * time.Minute)
	obs2 := now
	// 1st scan records probe rate = (60-40)/10 = 2.0/m (ETA=20m <= 30m), holds for 2nd confirm.
	prev := AccountOpsEtaState{
		PrevBalance: ptrEtaFloat(60), PrevAt: obs1.Format(time.RFC3339Nano),
		PrevUnit: "USD", PrevWalletID: "w-probe",
	}
	s1 := ComputeAccountOpsEta(now, 40, "USD", &obs2, "w-probe", 5, nil, AccountOpsSpendSummary{}, prev, "ep-p1")
	require.Equal(t, AccountOpsConfidenceProbeOnly, s1.Confidence)
	require.False(t, s1.TierEval.ShouldNotify)
	require.NotNil(t, s1.NextState.LastProbeRate)
	require.NotEmpty(t, s1.NextState.LastProbeRateAt)

	// 2nd scan 1 minute later with unchanged obs2 still confirms via persisted LastProbeRate!
	s2 := ComputeAccountOpsEta(now.Add(time.Minute), 40, "USD", &obs2, "w-probe", 5, nil, AccountOpsSpendSummary{}, s1.NextState, "ep-p2")
	require.Equal(t, AccountOpsConfidenceProbeOnly, s2.Confidence)
	require.True(t, s2.TierEval.ShouldNotify)
	require.Equal(t, 20, s2.TierEval.TriggeredTier)
	require.Equal(t, 0, s2.NextState.RearmGen)

	// Partial rearm after probe rate ages past 30m window (ETA 40/1.1=36.4m > 20*1.35=27m, <= 30*1.35=40.5m)
	// sustained for 5m hysteresis keeps 30m/60m armed and increments RearmGen.
	sRearm1 := ComputeAccountOpsEta(now.Add(35*time.Minute), 40, "USD", &obs2, "w-probe", 5, nil, AccountOpsSpendSummary{
		Spend5m: 5.5, Spend15m: 16.5, Spend60m: 66, Requests60m: 20, ObservedMinutes: 60, Source: "redis",
	}, s2.NextState, "ep-p3")
	sRearm2 := ComputeAccountOpsEta(now.Add(40*time.Minute), 40, "USD", &obs2, "w-probe", 5, nil, AccountOpsSpendSummary{
		Spend5m: 5.5, Spend15m: 16.5, Spend60m: 66, Requests60m: 20, ObservedMinutes: 60, Source: "redis",
	}, sRearm1.NextState, "ep-p3")
	require.True(t, sRearm2.TierEval.Rearmed)
	require.Equal(t, 30, sRearm2.NextState.LowestTierNotified)
	require.NotEmpty(t, sRearm2.NextState.TierEpisodeID)
	require.Greater(t, sRearm2.NextState.RearmGen, s2.NextState.RearmGen)

	// Single-account balance_eta uses opsAccountIdentity(a) matching recheckThreshold.
	acct := &Account{ID: 77, Name: "Solo", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Credentials: map[string]any{"api_key": "solo-k"}}
	freshObs := now
	repo := &etaCaptureRepoStub{eligible: true}
	cfg := AccountOpsConfig{
		Enabled:           true,
		Recipient:         "ops@example.invalid",
		BalanceThresholds: []AccountOpsBalanceRule{{AccountID: 77, Enabled: true, Threshold: 10, Unit: "USD"}},
	}
	accRepo := &opsSingleAccountRepoStub{acct: acct}
	svc := NewAccountOpsService(&accountOpsSettingsStub{}, repo, nil)
	svc.accounts = accRepo
	bal := 10.0
	crit, _, _, _ := opsCriteria(cfg, 77, "balance_threshold")
	err := svc.observeGroupEta(
		context.Background(),
		AccountOpsGroupAssignment{ID: "account:77", Name: "Solo", Mode: "account"},
		[]accountOpsThresholdMember{{id: 77, account: acct}},
		cfg.BalanceThresholds[0], crit, true, cfg,
		AccountOpsBalanceAccount{AccountID: 77, AccountName: "Solo", Balance: &bal, BalanceStatus: "ok", Unit: "USD", ReceivedAt: &freshObs},
		77,
		map[int64]AccountOpsSpendSummary{77: {Spend5m: 5, Spend15m: 15, Spend60m: 60, Requests60m: 20, ObservedMinutes: 60, Source: "redis"}},
		map[string]AccountOpsMonitorState{"account:77": {EtaState: AccountOpsEtaState{BreachConfirmCount: 1}}},
		now,
	)
	require.NoError(t, err)
	require.Equal(t, opsAccountIdentity(acct), repo.lastEvent.Identity)
	require.Contains(t, repo.lastEvent.EpisodeID, ":g0:tier:")
	recheckState, err := svc.recheckThreshold(context.Background(), &repo.lastEvent, cfg)
	require.NoError(t, err)
	require.Equal(t, "active", recheckState)
}

type etaCaptureRepoStub struct {
	accountOpsRepoStub
	lastEvent serviceAccountOpsEventAlias
	eligible  bool
}
type serviceAccountOpsEventAlias = AccountOpsEvent

func (r *etaCaptureRepoStub) ObserveBalanceEta(_ context.Context, e AccountOpsEvent, _ []byte, _ bool, _ bool, _ bool) error {
	r.lastEvent = e
	return nil
}
func (r *etaCaptureRepoStub) ThresholdEventEligible(context.Context, *AccountOpsEvent) (bool, error) {
	return r.eligible, nil
}
func (r *etaCaptureRepoStub) ObserveThreshold(context.Context, AccountOpsEvent, string, time.Time, bool, bool) error {
	return nil
}

type opsSingleAccountRepoStub struct {
	AccountRepository
	acct *Account
}

func (r *opsSingleAccountRepoStub) GetByID(context.Context, int64) (*Account, error) {
	return r.acct, nil
}

func hexString(b [32]byte) string {
	const digits = "0123456789abcdef"
	out := make([]byte, 64)
	for i, v := range b {
		out[i*2] = digits[v>>4]
		out[i*2+1] = digits[v&0x0f]
	}
	return string(out)
}
