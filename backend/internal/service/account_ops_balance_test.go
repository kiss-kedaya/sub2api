package service

import (
	"context"
	"errors"
	"fmt"
	"github.com/stretchr/testify/require"
	"net/http"
	"sync"
	"testing"
	"time"
)

func TestAccountOpsFreshBalanceBoundary(t *testing.T) {
	now := time.Now()
	received := now.Add(-time.Minute)
	fresh := now.Add(time.Minute)
	a := &Account{ID: 1, Type: AccountTypeAPIKey, Extra: map[string]any{UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{Status: "ok", Balance: &UpstreamBalanceSnapshot{Status: "ok", ReceivedAt: &received, FreshUntil: &fresh, Data: map[string]any{"remaining": 0.0, "unit": "USD"}}}}}
	item := opsBalanceAccount(a, now)
	require.Equal(t, "ok", item.BalanceStatus)
	require.NotNil(t, item.Balance)
	require.Equal(t, 0.0, *item.Balance)
	snapshot, ok := a.Extra[UpstreamBillingProbeExtraKey].(*UpstreamBillingProbeSnapshot)
	require.True(t, ok)
	snapshot.Balance.Status = "failed"
	require.Nil(t, opsBalanceAccount(a, now).Balance)
	snapshot.Balance.Status = "ok"
	snapshot.Balance.FreshUntil = &received
	require.Equal(t, "stale", opsBalanceAccount(a, now).BalanceStatus)
	snapshot.Balance.FreshUntil = &fresh
	snapshot.Balance.Data["unlimited"] = true
	require.Nil(t, opsBalanceAccount(a, now).Balance)
	// New API with unlimited_quota=true and user_quota still monitors the account wallet.
	snapshot.UpstreamKind = UpstreamKindNewAPI
	snapshot.Balance.Data["wallet_balance"] = 209.88
	snapshot.Balance.Data["wallet_status"] = "available"
	newAPIItem := opsBalanceAccount(a, now)
	require.Equal(t, "ok", newAPIItem.BalanceStatus)
	require.True(t, newAPIItem.KeyUnlimited)
	require.NotNil(t, newAPIItem.Balance)
	require.Equal(t, 209.88, *newAPIItem.Balance)
	require.NotNil(t, newAPIItem.WalletBalance)
	require.Equal(t, 209.88, *newAPIItem.WalletBalance)
	delete(snapshot.Balance.Data, "wallet_balance")
	snapshot.Balance.Data["wallet_status"] = "unlimited"
	unlimitedOnly := opsBalanceAccount(a, now)
	require.Equal(t, "unlimited", unlimitedOnly.BalanceStatus)
	require.Nil(t, unlimitedOnly.Balance)
	a.Type = AccountTypeOAuth
	require.Nil(t, opsBalanceAccount(a, now).Balance)
}

func TestAccountOpsThresholdScanIsThrottledSeparatelyFromConfigRefresh(t *testing.T) {
	svc := NewAccountOpsService(&accountOpsSettingsStub{}, &accountOpsRepoStub{}, nil)
	first := time.Date(2026, 10, 28, 10, 0, 0, 0, time.UTC)
	require.False(t, svc.thresholdScanDue(first), "no configured threshold should not scan")
	cfg := defaultAccountOpsConfig()
	cfg.BalanceThresholds = []AccountOpsBalanceRule{{AccountID: 1, Enabled: true, Threshold: 1, Unit: "USD"}}
	svc.config.Store(cfg)
	require.True(t, svc.thresholdScanDue(first))
	require.False(t, svc.thresholdScanDue(first.Add(15*time.Second)), "15s config refresh must not repeat balance probes")
	require.False(t, svc.thresholdScanDue(first.Add(59*time.Second)))
	require.True(t, svc.thresholdScanDue(first.Add(time.Minute)))
}
func TestAccountOpsOAuthPercentNeedsFreshRealWindow(t *testing.T) {
	now := time.Now()
	a := &Account{ID: 2, Type: AccountTypeOAuth, Platform: PlatformOpenAI, Extra: map[string]any{"codex_usage_updated_at": now.Add(-time.Minute).Format(time.RFC3339), "codex_5h_used_percent": 80.0, "codex_5h_reset_at": now.Add(time.Hour).Format(time.RFC3339)}}
	windows := opsExtraUsageWindows(a, now)
	require.Equal(t, "ok", windows[0].Status)
	require.Equal(t, 80.0, *windows[0].UsedPercent)
	a.Extra["codex_usage_updated_at"] = now.Add(-16 * time.Minute).Format(time.RFC3339)
	windows = opsExtraUsageWindows(a, now)
	require.Equal(t, "stale", windows[0].Status)
	require.Nil(t, windows[0].UsedPercent)
	a.Extra["codex_usage_updated_at"] = now.Format(time.RFC3339)
	a.Extra["codex_5h_reset_at"] = now.Add(-time.Minute).Format(time.RFC3339)
	windows = opsExtraUsageWindows(a, now)
	require.Nil(t, windows[0].UsedPercent)
	delete(a.Extra, "codex_5h_used_percent")
	windows = opsExtraUsageWindows(a, now)
	require.Nil(t, windows[0].UsedPercent)
}

type opsAccountsStub struct {
	AccountRepository
	account *Account
	err     error
}

func (s *opsAccountsStub) GetByID(context.Context, int64) (*Account, error) { return s.account, s.err }
func (s *opsAccountsStub) ListAllWithFilters(context.Context, string, string, string, string, int64, string) ([]Account, error) {
	if s.account == nil {
		return []Account{}, s.err
	}
	return []Account{*s.account}, s.err
}
func TestAccountOpsDeliveryRechecksAmountUnitTypeIdentityAndRules(t *testing.T) {
	now := time.Now()
	received := now.Add(-time.Minute)
	fresh := now.Add(time.Hour)
	a := &Account{ID: 1, Name: "key", Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": "fake-key"}, Extra: map[string]any{UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{Status: "ok", Balance: &UpstreamBalanceSnapshot{Status: "ok", ReceivedAt: &received, FreshUntil: &fresh, Data: map[string]any{"remaining": 5.0, "unit": "USD"}}}}}
	snapshot, ok := a.Extra[UpstreamBillingProbeExtraKey].(*UpstreamBillingProbeSnapshot)
	require.True(t, ok)
	accounts := &opsAccountsStub{account: a}
	repo := &accountOpsRepoStub{}
	sender := &accountOpsSenderStub{}
	svc := NewAccountOpsService(&accountOpsSettingsStub{}, repo, sender)
	svc.SetNotificationDependencies(accounts, nil, false, "Asia/Shanghai")
	cfg := defaultAccountOpsConfig()
	cfg.Enabled = true
	cfg.Recipient = "ops@example.invalid"
	cfg.UseAdminEmail = opsBool(false)
	cfg.BalanceLow = false
	cfg.WeeklyQuota = false
	cfg.BalanceThresholds = []AccountOpsBalanceRule{{AccountID: 1, Enabled: true, Threshold: 5, Unit: "USD"}}
	require.NoError(t, svc.SaveConfig(context.Background(), cfg))
	e, state := svc.assessThreshold(context.Background(), a, "balance_threshold", cfg, now)
	require.Equal(t, "active", state)
	svc.deliverNotification(context.Background(), e)
	require.Equal(t, 1, sender.calls)
	for _, change := range []func(){func() {
		snapshot.Balance.Data["remaining"] = 5.1
	}, func() {
		snapshot.Balance.Data["unit"] = "CNY"
	}, func() { a.Type = AccountTypeOAuth }, func() { a.Credentials["api_key"] = "rotated-fake-key" }, func() {
		cfg.BalanceThresholds[0].Enabled = false
		cfg.Enabled = false
		require.NoError(t, svc.SaveConfig(context.Background(), cfg))
	}} {
		a.Type = AccountTypeAPIKey
		a.Credentials["api_key"] = "fake-key"
		b := snapshot.Balance
		b.Data["remaining"] = 5.0
		b.Data["unit"] = "USD"
		change()
		e.Deliveries = nil
		svc.deliverNotification(context.Background(), e)
		require.Equal(t, 1, sender.calls)
	}
}
func TestAccountOpsQuotaThresholdBoundaryAndPercentValidation(t *testing.T) {
	now := time.Now()
	a := &Account{ID: 2, Type: AccountTypeOAuth, Platform: PlatformOpenAI, Extra: map[string]any{"codex_usage_updated_at": now.Add(-time.Minute).Format(time.RFC3339), "codex_5h_used_percent": 80.0, "codex_5h_reset_at": now.Add(time.Hour).Format(time.RFC3339), "codex_7d_used_percent": 90.0, "codex_7d_reset_at": now.Add(time.Hour).Format(time.RFC3339)}}
	svc := NewAccountOpsService(&accountOpsSettingsStub{}, &accountOpsRepoStub{}, nil)
	svc.SetNotificationDependencies(&opsAccountsStub{account: a}, nil, false, "Asia/Shanghai")
	cfg := defaultAccountOpsConfig()
	cfg.Enabled = true
	cfg.Recipient = "ops@example.test"
	cfg.QuotaThresholds = []AccountOpsQuotaRule{{AccountID: 2, Enabled: true, ThresholdPercent: 90, Window: "any"}}
	e, state := svc.assessThreshold(context.Background(), a, "quota_threshold", cfg, now)
	require.Equal(t, "active", state)
	require.Equal(t, "7d", e.Details.Window)
	cfg.QuotaThresholds[0].Window = "5h"
	_, state = svc.assessThreshold(context.Background(), a, "quota_threshold", cfg, now)
	require.Equal(t, "resolved", state)
	cfg.QuotaThresholds[0].ThresholdPercent = 0
	require.Error(t, svc.SaveConfig(context.Background(), cfg))
	cfg.QuotaThresholds[0].ThresholdPercent = 101
	require.Error(t, svc.SaveConfig(context.Background(), cfg))
	cfg.QuotaThresholds[0].ThresholdPercent = 80
	require.NoError(t, svc.SaveConfig(context.Background(), cfg))
	a.Type = AccountTypeAPIKey
	require.Error(t, svc.SaveConfig(context.Background(), cfg))
}

func TestAccountOpsQuotaRuleAcceptsActualModelWindow(t *testing.T) {
	cfg := defaultAccountOpsConfig()
	cfg.QuotaThresholds = []AccountOpsQuotaRule{{AccountID: 1, Enabled: true, ThresholdPercent: 80, Window: "gemini-2.5-pro"}}
	require.NoError(t, ValidateAccountOpsConfig(cfg))
}

func TestAccountOpsMalformedPassiveSourceIsUnknown(t *testing.T) {
	now := time.Now()
	reset := now.Add(time.Hour)
	w := opsWindow("5h", "5h", 1e308, 100, &now, &reset, now)
	require.Nil(t, w.UsedPercent)
	require.Equal(t, "unknown", w.Status)
	require.Nil(t, opsTime(1e308))
	require.Nil(t, opsTime(float64(253402300800)))
}

func TestAccountOpsStaleQueuedBalanceIsSuppressedNotRecovered(t *testing.T) {
	now := time.Now()
	received := now.Add(-time.Minute)
	fresh := now.Add(time.Hour)
	b := &UpstreamBalanceSnapshot{Status: "ok", ReceivedAt: &received, FreshUntil: &fresh, Data: map[string]any{"remaining": 1.0, "unit": "USD"}}
	a := &Account{ID: 1, Type: AccountTypeAPIKey, Extra: map[string]any{UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{Status: "ok", Balance: b}}}
	repo := &accountOpsRepoStub{}
	sender := &accountOpsSenderStub{}
	svc := NewAccountOpsService(&accountOpsSettingsStub{}, repo, sender)
	svc.SetNotificationDependencies(&opsAccountsStub{account: a}, nil, false, "Asia/Shanghai")
	cfg := defaultAccountOpsConfig()
	cfg.Enabled = true
	cfg.Recipient = "ops@example.test"
	cfg.BalanceThresholds = []AccountOpsBalanceRule{{AccountID: 1, Enabled: true, Threshold: 5, Unit: "USD"}}
	require.NoError(t, svc.SaveConfig(context.Background(), cfg))
	e, state := svc.assessThreshold(context.Background(), a, "balance_threshold", cfg, now)
	require.Equal(t, "active", state)
	b.FreshUntil = &received
	svc.deliverNotification(context.Background(), e)
	require.Equal(t, "suppressed", repo.state)
	require.Zero(t, sender.calls)
}

func TestAccountOpsAssessmentSeparatesRecoveryFromUnavailable(t *testing.T) {
	now := time.Now()
	received := now.Add(-time.Minute)
	fresh := now.Add(time.Hour)
	svc := NewAccountOpsService(&accountOpsSettingsStub{}, &accountOpsRepoStub{}, nil)
	cfg := defaultAccountOpsConfig()
	cfg.BalanceThresholds = []AccountOpsBalanceRule{{AccountID: 1, Enabled: true, Threshold: 5, Unit: "USD"}}
	for _, tc := range []struct {
		name, state string
		change      func(*Account, *UpstreamBalanceSnapshot)
	}{
		{"known recovered", "resolved", func(a *Account, b *UpstreamBalanceSnapshot) { b.Data["remaining"] = 6.0 }},
		{"missing snapshot", "suppressed", func(a *Account, b *UpstreamBalanceSnapshot) { a.Extra = nil }},
		{"failed snapshot", "suppressed", func(a *Account, b *UpstreamBalanceSnapshot) { b.Status = "failed" }},
		{"missing amount", "suppressed", func(a *Account, b *UpstreamBalanceSnapshot) { delete(b.Data, "remaining") }},
		{"mismatched unit", "suppressed", func(a *Account, b *UpstreamBalanceSnapshot) { b.Data["unit"] = "CNY" }},
		{"changed account type", "suppressed", func(a *Account, b *UpstreamBalanceSnapshot) { a.Type = AccountTypeOAuth }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := &UpstreamBalanceSnapshot{Status: "ok", ReceivedAt: &received, FreshUntil: &fresh, Data: map[string]any{"remaining": 1.0, "unit": "USD"}}
			a := &Account{ID: 1, Type: AccountTypeAPIKey, Extra: map[string]any{UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{Status: "ok", Balance: b}}}
			tc.change(a, b)
			_, state := svc.assessThreshold(context.Background(), a, "balance_threshold", cfg, now)
			require.Equal(t, tc.state, state)
		})
	}
}
func TestAccountOpsQuotaRecoveryNeedsKnownWindowOrAuthoritativeReset(t *testing.T) {
	now := time.Now()
	svc := NewAccountOpsService(&accountOpsSettingsStub{}, &accountOpsRepoStub{}, nil)
	cfg := defaultAccountOpsConfig()
	cfg.QuotaThresholds = []AccountOpsQuotaRule{{AccountID: 2, Enabled: true, ThresholdPercent: 80, Window: "5h"}}
	for _, tc := range []struct {
		name, window, state string
		change              func(map[string]any)
	}{
		{"selected known low", "5h", "resolved", func(e map[string]any) {}},
		{"any missing other window", "any", "suppressed", func(e map[string]any) {}},
		{"any all known low", "any", "resolved", func(e map[string]any) {
			e["codex_7d_used_percent"] = 50.0
			e["codex_7d_reset_at"] = now.Add(time.Hour).Format(time.RFC3339)
		}},
		{"selected amount missing", "5h", "suppressed", func(e map[string]any) { delete(e, "codex_5h_used_percent") }},
		{"selected stale sample", "5h", "suppressed", func(e map[string]any) { e["codex_usage_updated_at"] = now.Add(-16 * time.Minute).Format(time.RFC3339) }},
		{"selected expired reset remains unknown", "5h", "suppressed", func(e map[string]any) {
			e["codex_5h_used_percent"] = 100.0
			e["codex_5h_reset_at"] = now.Add(-30 * time.Second).Format(time.RFC3339)
		}},
		{"old observation cannot prove reset", "5h", "suppressed", func(e map[string]any) {
			e["codex_usage_updated_at"] = now.Add(-16 * time.Minute).Format(time.RFC3339)
			e["codex_5h_reset_at"] = now.Add(-30 * time.Second).Format(time.RFC3339)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			extra := map[string]any{"codex_usage_updated_at": now.Add(-time.Minute).Format(time.RFC3339), "codex_5h_used_percent": 50.0, "codex_5h_reset_at": now.Add(time.Hour).Format(time.RFC3339)}
			tc.change(extra)
			a := &Account{ID: 2, Type: AccountTypeOAuth, Platform: PlatformOpenAI, Extra: extra}
			cfg.QuotaThresholds[0].Window = tc.window
			_, state := svc.assessThreshold(context.Background(), a, "quota_threshold", cfg, now)
			require.Equal(t, tc.state, state)
		})
	}
}

func TestAccountOpsValidationErrorPreservesPersistedConfiguration(t *testing.T) {
	settings := &accountOpsSettingsStub{raw: `{"enabled":false,"cooldown_minutes":60}`}
	before := settings.raw
	accounts := &opsAccountsStub{account: &Account{ID: 1, Type: AccountTypeOAuth}}
	svc := NewAccountOpsService(settings, &accountOpsRepoStub{}, nil)
	svc.SetNotificationDependencies(accounts, nil, false, "Asia/Shanghai")
	cfg := defaultAccountOpsConfig()
	cfg.BalanceThresholds = []AccountOpsBalanceRule{{AccountID: 1, Enabled: true, Threshold: 5, Unit: "USD"}}
	err := svc.SaveConfig(context.Background(), cfg)
	require.ErrorIs(t, err, ErrAccountOpsConfigValidation)
	require.Equal(t, before, settings.raw)
	accounts.err = errors.New("private database lookup detail")
	err = svc.SaveConfig(context.Background(), cfg)
	require.Error(t, err)
	require.NotErrorIs(t, err, ErrAccountOpsConfigValidation)
	require.NotContains(t, err.Error(), "private database")
	require.Equal(t, before, settings.raw)
}

// opsCustomUsageRoundTripFixture keeps the upstream HTTP fake counted so tests
// can assert the rules page, alerting and cache reuse never query twice.
type opsCustomUsageFixture struct {
	usage  *CustomUsageService
	calls  int
	body   string
	status int
}

type opsCustomUsageClock struct{ at time.Time }

func (c *opsCustomUsageClock) now() time.Time          { return c.at }
func (c *opsCustomUsageClock) advance(d time.Duration) { c.at = c.at.Add(d) }

func newOpsCustomUsageFixture(t *testing.T, a *Account, clock *opsCustomUsageClock) (*AccountOpsService, *opsCustomUsageFixture) {
	t.Helper()
	fixture := &opsCustomUsageFixture{body: `{"remaining":12.5}`, status: http.StatusOK}
	fixture.usage = NewCustomUsageService(&customUsageTestRepo{accounts: map[int64]*Account{a.ID: a}})
	fixture.usage.now = clock.now
	fixture.usage.client.Transport = customUsageRoundTrip(func(*http.Request) (*http.Response, error) {
		fixture.calls++
		return customUsageResponse(fixture.body, fixture.status), nil
	})
	svc := NewAccountOpsService(&accountOpsSettingsStub{}, &accountOpsRepoStub{}, nil)
	svc.SetNotificationDependencies(&opsAccountsStub{account: a}, nil, false, "Asia/Shanghai")
	svc.SetCustomUsageService(fixture.usage)
	return svc, fixture
}

func opsCustomUsageRuleConfig(accountID int64, threshold float64, unit string) AccountOpsConfig {
	cfg := defaultAccountOpsConfig()
	cfg.Enabled = true
	cfg.Recipient = "ops@example.test"
	cfg.BalanceLow = false
	cfg.WeeklyQuota = false
	cfg.BalanceThresholds = []AccountOpsBalanceRule{{AccountID: accountID, Enabled: true, Threshold: threshold, Unit: unit}}
	return cfg
}

// TestAccountOpsRulesReadConfiguredCustomUsageWithoutBillingProbe is the
// regression for issue #181: the account page's balance query reads the
// configured custom usage endpoint, so the account rules page and threshold
// alerting must read the same sample instead of showing no data.
func TestAccountOpsRulesReadConfiguredCustomUsageWithoutBillingProbe(t *testing.T) {
	clock := &opsCustomUsageClock{at: time.Now()}
	a := &Account{
		ID:          7,
		Name:        "relay-usd",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "sk-test", "base_url": "https://relay.example.test"},
		Extra:       map[string]any{},
	}
	config, _ := customUsageAccountDefaults(a)
	a.Extra[CustomUsageExtraKey] = config
	svc, fixture := newOpsCustomUsageFixture(t, a, clock)
	cfg := opsCustomUsageRuleConfig(a.ID, 20, "USD")
	require.NoError(t, svc.SaveConfig(context.Background(), cfg))

	items, err := svc.ThresholdAccounts(context.Background())
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, "ok", items[0].BalanceStatus)
	require.NotNil(t, items[0].Balance)
	require.Equal(t, 12.5, *items[0].Balance)
	require.Equal(t, "USD", items[0].Unit)
	require.Equal(t, 1, fixture.calls)

	// Threshold alerting evaluates the same sample without the account page open.
	e, state := svc.assessThreshold(context.Background(), a, "balance_threshold", cfg, clock.at)
	require.Equal(t, "active", state)
	require.NotNil(t, e)
	require.NotNil(t, e.Details)
	require.NotNil(t, e.Details.Balance)
	require.Equal(t, 12.5, *e.Details.Balance)
	require.Equal(t, "USD", e.Details.Unit)
	// The configured interval gates upstream traffic: the cached sample is reused.
	require.Equal(t, 1, fixture.calls)

	// A refreshed sample above the threshold resolves the episode.
	clock.advance(11 * time.Minute)
	fixture.body = `{"remaining":25}`
	e, state = svc.assessThreshold(context.Background(), a, "balance_threshold", cfg, clock.at)
	require.Equal(t, "resolved", state)
	require.Equal(t, 25.0, *e.Details.Balance)
	require.Equal(t, 2, fixture.calls)

	// The rule unit must still match the unit reported by the custom usage query.
	cfg.BalanceThresholds[0].Unit = "CNY"
	_, state = svc.assessThreshold(context.Background(), a, "balance_threshold", cfg, clock.at)
	require.Equal(t, "suppressed", state)
	require.Equal(t, 2, fixture.calls)
}

// TestAccountOpsCustomUsageFailureNeverConfirmsRecovery pins the no-data rule:
// a failed refresh keeps the alert suppressed instead of rendering the stale
// sample as a recovery.
func TestAccountOpsCustomUsageFailureNeverConfirmsRecovery(t *testing.T) {
	clock := &opsCustomUsageClock{at: time.Now()}
	a := &Account{
		ID:          7,
		Name:        "relay-usd",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "sk-test", "base_url": "https://relay.example.test"},
		Extra:       map[string]any{},
	}
	config, _ := customUsageAccountDefaults(a)
	a.Extra[CustomUsageExtraKey] = config
	svc, fixture := newOpsCustomUsageFixture(t, a, clock)
	cfg := opsCustomUsageRuleConfig(a.ID, 20, "USD")
	require.NoError(t, svc.SaveConfig(context.Background(), cfg))

	_, state := svc.assessThreshold(context.Background(), a, "balance_threshold", cfg, clock.at)
	require.Equal(t, "active", state)
	require.Equal(t, 1, fixture.calls)

	clock.advance(11 * time.Minute)
	fixture.body = `{}`
	fixture.status = http.StatusInternalServerError
	_, state = svc.assessThreshold(context.Background(), a, "balance_threshold", cfg, clock.at)
	require.Equal(t, "suppressed", state)
	require.Equal(t, 2, fixture.calls)

	items, err := svc.ThresholdAccounts(context.Background())
	require.NoError(t, err)
	require.Len(t, items, 1)
	require.Equal(t, "failed", items[0].BalanceStatus)
	require.Nil(t, items[0].Balance)
	require.Equal(t, 2, fixture.calls)
}

// TestAccountOpsCustomUsageDisabledOrUnconfiguredKeepsBillingProbe preserves the
// previous billing probe behavior for accounts that do not opt into custom usage.
func TestAccountOpsCustomUsageDisabledOrUnconfiguredKeepsBillingProbe(t *testing.T) {
	now := time.Now()
	received := now.Add(-time.Minute)
	fresh := now.Add(time.Hour)
	for _, tc := range []struct {
		name        string
		credentials map[string]any
		extra       map[string]any
	}{
		{"unconfigured", map[string]any{"api_key": "sk-test"}, map[string]any{}},
		{"disabled", map[string]any{"api_key": "sk-test", "base_url": "https://relay.example.test"}, map[string]any{CustomUsageExtraKey: map[string]any{"enabled": false}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			extra := map[string]any{UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{Status: "ok", Balance: &UpstreamBalanceSnapshot{Status: "ok", ReceivedAt: &received, FreshUntil: &fresh, Data: map[string]any{"remaining": 7.0, "unit": "USD"}}}}
			for k, v := range tc.extra {
				extra[k] = v
			}
			clock := &opsCustomUsageClock{at: now}
			a := &Account{ID: 8, Name: "probe-key", Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: tc.credentials, Extra: extra}
			svc, fixture := newOpsCustomUsageFixture(t, a, clock)
			cfg := opsCustomUsageRuleConfig(a.ID, 10, "USD")
			require.NoError(t, svc.SaveConfig(context.Background(), cfg))

			items, err := svc.ThresholdAccounts(context.Background())
			require.NoError(t, err)
			require.Len(t, items, 1)
			require.Equal(t, "ok", items[0].BalanceStatus)
			require.NotNil(t, items[0].Balance)
			require.Equal(t, 7.0, *items[0].Balance)

			e, state := svc.assessThreshold(context.Background(), a, "balance_threshold", cfg, now)
			require.Equal(t, "active", state)
			require.Equal(t, 7.0, *e.Details.Balance)
			// Disabled and unconfigured custom usage must never hit the upstream query.
			require.Zero(t, fixture.calls)
		})
	}
}

// opsMultiAccountsStub serves several accounts so prefetch behaviour can be
// asserted across a whole rules page.
type opsMultiAccountsStub struct {
	AccountRepository
	accounts map[int64]*Account
	ids      []int64
}

func (s *opsMultiAccountsStub) GetByID(_ context.Context, id int64) (*Account, error) {
	if a := s.accounts[id]; a != nil {
		return a, nil
	}
	return nil, ErrAccountNotFound
}

func (s *opsMultiAccountsStub) GetByIDs(_ context.Context, ids []int64) ([]*Account, error) {
	out := make([]*Account, 0, len(ids))
	for _, id := range ids {
		if a := s.accounts[id]; a != nil {
			out = append(out, a)
		}
	}
	return out, nil
}

func (s *opsMultiAccountsStub) ListAllWithFilters(context.Context, string, string, string, string, int64, string) ([]Account, error) {
	out := make([]Account, 0, len(s.ids))
	for _, id := range s.ids {
		out = append(out, *s.accounts[id])
	}
	return out, nil
}

// TestAccountOpsRulesPrefetchQueriesEachAccountOnce pins the cold-cache rule for
// the rules page: enabled-rule accounts are warmed concurrently but upstream is
// still queried exactly once per account, and the interval cache serves the next
// page load without duplicate queries.
func TestAccountOpsRulesPrefetchQueriesEachAccountOnce(t *testing.T) {
	clock := &opsCustomUsageClock{at: time.Now()}
	const count = 5
	accounts := make(map[int64]*Account, count)
	ids := make([]int64, 0, count)
	for i := 0; i < count; i++ {
		id := int64(11 + i)
		accounts[id] = &Account{
			ID:          id,
			Name:        fmt.Sprintf("relay-%d", id),
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Credentials: map[string]any{"api_key": "sk-test", "base_url": fmt.Sprintf("https://relay%d.example.test", id)},
			Extra:       map[string]any{},
		}
		config, _ := customUsageAccountDefaults(accounts[id])
		accounts[id].Extra[CustomUsageExtraKey] = config
		ids = append(ids, id)
	}
	usage := NewCustomUsageService(&customUsageTestRepo{accounts: accounts})
	usage.now = clock.now
	var requestMu sync.Mutex
	requests := map[string]int{}
	usage.client.Transport = customUsageRoundTrip(func(r *http.Request) (*http.Response, error) {
		requestMu.Lock()
		requests[r.URL.Host]++
		requestMu.Unlock()
		var id int64
		_, _ = fmt.Sscanf(r.URL.Host, "relay%d.example.test", &id)
		return customUsageResponse(fmt.Sprintf(`{"remaining":%d}`, id), http.StatusOK), nil
	})
	svc := NewAccountOpsService(&accountOpsSettingsStub{}, &accountOpsRepoStub{}, nil)
	svc.SetNotificationDependencies(&opsMultiAccountsStub{accounts: accounts, ids: ids}, nil, false, "Asia/Shanghai")
	svc.SetCustomUsageService(usage)
	cfg := defaultAccountOpsConfig()
	cfg.Enabled = true
	cfg.Recipient = "ops@example.test"
	cfg.BalanceLow = false
	cfg.WeeklyQuota = false
	for _, id := range ids {
		cfg.BalanceThresholds = append(cfg.BalanceThresholds, AccountOpsBalanceRule{AccountID: id, Enabled: true, Threshold: 100, Unit: "USD"})
	}
	require.NoError(t, svc.SaveConfig(context.Background(), cfg))

	items, err := svc.ThresholdAccounts(context.Background())
	require.NoError(t, err)
	require.Len(t, items, count)
	require.Len(t, requests, count)
	for host, n := range requests {
		require.Equal(t, 1, n, host)
	}
	byID := make(map[int64]AccountOpsBalanceAccount, count)
	for _, item := range items {
		byID[item.AccountID] = item
	}
	for _, id := range ids {
		item, ok := byID[id]
		require.True(t, ok)
		require.Equal(t, "ok", item.BalanceStatus)
		require.NotNil(t, item.Balance)
		require.Equal(t, float64(id), *item.Balance)
		require.Equal(t, "USD", item.Unit)
	}

	// A second rules-page load is served by the interval cache: no extra queries.
	_, err = svc.ThresholdAccounts(context.Background())
	require.NoError(t, err)
	require.Len(t, requests, count)
	for host, n := range requests {
		require.Equal(t, 1, n, host)
	}
}

// TestAccountOpsCustomUsagePrefetchedResultMapping keeps the failure semantics
// after prefetch: fresh samples render, while stale and failed samples keep the
// value unavailable so a recovery can never be confirmed from them.
func TestAccountOpsCustomUsagePrefetchedResultMapping(t *testing.T) {
	now := time.Now()
	a := &Account{ID: 21, Name: "relay-mapped", Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	remaining := 12.5
	fresh := CustomUsageResult{Configured: true, Enabled: true, Unit: "USD", Remaining: &remaining, UpdatedAt: &now}

	item, mapped := opsCustomUsageBalanceAccount(a, fresh)
	require.True(t, mapped)
	require.Equal(t, "ok", item.BalanceStatus)
	require.NotNil(t, item.Balance)
	require.Equal(t, remaining, *item.Balance)
	require.Equal(t, "USD", item.Unit)

	stale := fresh
	stale.Stale = true
	item, mapped = opsCustomUsageBalanceAccount(a, stale)
	require.True(t, mapped)
	require.Equal(t, "stale", item.BalanceStatus)
	require.Nil(t, item.Balance)

	failed := fresh
	failed.Error = "upstream_error"
	item, mapped = opsCustomUsageBalanceAccount(a, failed)
	require.True(t, mapped)
	require.Equal(t, "failed", item.BalanceStatus)
	require.Nil(t, item.Balance)

	// The render path maps prefetched results the same way.
	prefetched := map[int64]CustomUsageResult{a.ID: failed}
	require.Equal(t, "failed", opsRuleBalanceAccount(a, now, prefetched).BalanceStatus)
	prefetched[a.ID] = fresh
	require.Equal(t, "ok", opsRuleBalanceAccount(a, now, prefetched).BalanceStatus)
}
