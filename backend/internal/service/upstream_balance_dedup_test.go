package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/stretchr/testify/require"
)

type dedupProbeHTTPTransport struct {
	mu           sync.Mutex
	handler      func(req *http.Request) (int, http.Header, string)
	billingCalls atomic.Int32
	usageCalls   atomic.Int32
	newAPICalls  atomic.Int32
	statusCalls  atomic.Int32
	activeByHost map[string]int
	maxByHost    map[string]int
}

func (d *dedupProbeHTTPTransport) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	host := strings.ToLower(req.URL.Host)
	d.mu.Lock()
	if d.activeByHost == nil {
		d.activeByHost = map[string]int{}
		d.maxByHost = map[string]int{}
	}
	d.activeByHost[host]++
	if d.activeByHost[host] > d.maxByHost[host] {
		d.maxByHost[host] = d.activeByHost[host]
	}
	d.mu.Unlock()
	defer func() {
		d.mu.Lock()
		d.activeByHost[host]--
		d.mu.Unlock()
	}()

	switch req.URL.Path {
	case "/v1/sub2api/billing":
		d.billingCalls.Add(1)
	case upstreamBalanceProbePath:
		d.usageCalls.Add(1)
	case upstreamNewAPIUsagePath:
		d.newAPICalls.Add(1)
	case upstreamNewAPIStatusPath:
		d.statusCalls.Add(1)
	}

	status, header, body := d.handler(req)
	if header == nil {
		header = make(http.Header)
	}
	return &http.Response{
		StatusCode: status,
		Header:     header,
		Body:       io.NopCloser(strings.NewReader(body)),
	}, nil
}

func (d *dedupProbeHTTPTransport) DoWithTLS(req *http.Request, proxy string, id int64, concurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return d.Do(req, proxy, id, concurrency)
}

func (d *dedupProbeHTTPTransport) maxConcurrentForHost(host string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.maxByHost[strings.ToLower(host)]
}

func TestUpstreamBillingProbeSettingsBalanceIntervalValidationAndCompatibility(t *testing.T) {
	repo := &upstreamBillingProbeSettingRepo{}
	svc := NewSettingService(repo, &config.Config{})

	// Defaults align both intervals to 30 minutes.
	defaults, err := svc.GetUpstreamBillingProbeSettings(context.Background())
	require.NoError(t, err)
	require.True(t, defaults.Enabled)
	require.Equal(t, 30, defaults.IntervalMinutes)
	require.Equal(t, 30, defaults.BalanceIntervalMinutes)

	// Reject out-of-range balance interval.
	err = svc.SetUpstreamBillingProbeSettings(context.Background(), &UpstreamBillingProbeSettings{
		Enabled:                true,
		IntervalMinutes:        30,
		BalanceIntervalMinutes: 4,
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "balance_interval_minutes must be between 5 and 1440")

	err = svc.SetUpstreamBillingProbeSettings(context.Background(), &UpstreamBillingProbeSettings{
		Enabled:                true,
		IntervalMinutes:        30,
		BalanceIntervalMinutes: 1441,
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "balance_interval_minutes must be between 5 and 1440")

	// Independent intervals persist cleanly.
	err = svc.SetUpstreamBillingProbeSettings(context.Background(), &UpstreamBillingProbeSettings{
		Enabled:                true,
		IntervalMinutes:        60,
		BalanceIntervalMinutes: 15,
	})
	require.NoError(t, err)
	got, err := svc.GetUpstreamBillingProbeSettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, 60, got.IntervalMinutes)
	require.Equal(t, 15, got.BalanceIntervalMinutes)

	// Legacy stored JSON without balance_interval_minutes inherits interval_minutes.
	repo.values[SettingKeyUpstreamBillingProbeSettings] = `{"enabled":true,"interval_minutes":45}`
	got, err = svc.GetUpstreamBillingProbeSettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, 45, got.IntervalMinutes)
	require.Equal(t, 45, got.BalanceIntervalMinutes)

	// Legacy write omitting balance_interval_minutes (0) defaults to interval_minutes.
	err = svc.SetUpstreamBillingProbeSettings(context.Background(), &UpstreamBillingProbeSettings{
		Enabled:         true,
		IntervalMinutes: 25,
	})
	require.NoError(t, err)
	got, err = svc.GetUpstreamBillingProbeSettings(context.Background())
	require.NoError(t, err)
	require.Equal(t, 25, got.IntervalMinutes)
	require.Equal(t, 25, got.BalanceIntervalMinutes)
}

func TestUpstreamBillingProbeIndependentRateAndBalanceIntervals(t *testing.T) {
	prevStagger := upstreamSameHostProbeStaggerDelay
	upstreamSameHostProbeStaggerDelay = 0
	t.Cleanup(func() { upstreamSameHostProbeStaggerDelay = prevStagger })

	billingBody := `{"object":"sub2api.key_billing","schema_version":1,"billing_scope":"token","group_rate_multiplier":1.0,"resolved_rate_multiplier":1.0,"peak_rate_enabled":false,"effective_rate_multiplier":1.0,"observed_at":"2026-12-06T00:00:00Z"}`
	usageBody := `{"isValid":true,"mode":"unrestricted","remaining":42.5,"balance":42.5,"unit":"USD"}`

	t.Run("shorter balance interval skips fresh rate endpoint", func(t *testing.T) {
		now := time.Date(2026, 12, 6, 8, 0, 0, 0, time.UTC)
		acc := &Account{
			ID: 50101, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1,
			Credentials: map[string]any{"api_key": "synthetic-rate-bal-1", "base_url": "https://sub2-intervals.example.invalid/v1"},
			Extra:       map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
		}
		repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{acc.ID: acc}}
		settingsRepo := &upstreamBillingProbeSettingRepo{values: map[string]string{
			SettingKeyUpstreamBillingProbeSettings: `{"enabled":true,"interval_minutes":60,"balance_interval_minutes":10}`,
		}}
		transport := &dedupProbeHTTPTransport{handler: func(req *http.Request) (int, http.Header, string) {
			if req.URL.Path == "/v1/sub2api/billing" {
				return 200, nil, billingBody
			}
			if req.URL.Path == upstreamBalanceProbePath {
				return 200, nil, usageBody
			}
			return 404, nil, `{}`
		}}
		svc := newUpstreamBillingProbeTestService(repo, transport, settingsRepo)
		svc.now = func() time.Time { return now }

		require.NoError(t, svc.RunDue(context.Background()))
		require.Equal(t, int32(1), transport.billingCalls.Load())
		require.Equal(t, int32(1), transport.usageCalls.Load())

		snap1 := decodeUpstreamBillingProbeSnapshot(repo.accounts[acc.ID].Extra)
		require.NotNil(t, snap1)
		require.NotNil(t, snap1.RateNextProbeAt)
		require.NotNil(t, snap1.Balance)
		require.NotNil(t, snap1.Balance.NextProbeAt)
		require.True(t, snap1.Balance.NextProbeAt.Before(*snap1.RateNextProbeAt))
		require.Equal(t, *snap1.Balance.NextProbeAt, snap1.NextProbeAt)

		// Advance past balance next probe (15m), still well before rate next probe (~60m).
		now = now.Add(15 * time.Minute)
		require.NoError(t, svc.RunDue(context.Background()))
		require.Equal(t, int32(1), transport.billingCalls.Load(), "rate endpoint must be skipped while rate schedule is still fresh")
		require.Equal(t, int32(2), transport.usageCalls.Load(), "balance endpoint must refresh on balance_interval_minutes")
	})

	t.Run("shorter rate interval skips fresh balance endpoint", func(t *testing.T) {
		now := time.Date(2026, 12, 6, 8, 0, 0, 0, time.UTC)
		acc := &Account{
			ID: 50102, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1,
			Credentials: map[string]any{"api_key": "synthetic-rate-bal-2", "base_url": "https://sub2-intervals-2.example.invalid/v1"},
			Extra:       map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
		}
		repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{acc.ID: acc}}
		settingsRepo := &upstreamBillingProbeSettingRepo{values: map[string]string{
			SettingKeyUpstreamBillingProbeSettings: `{"enabled":true,"interval_minutes":10,"balance_interval_minutes":60}`,
		}}
		transport := &dedupProbeHTTPTransport{handler: func(req *http.Request) (int, http.Header, string) {
			if req.URL.Path == "/v1/sub2api/billing" {
				return 200, nil, billingBody
			}
			if req.URL.Path == upstreamBalanceProbePath {
				return 200, nil, usageBody
			}
			return 404, nil, `{}`
		}}
		svc := newUpstreamBillingProbeTestService(repo, transport, settingsRepo)
		svc.now = func() time.Time { return now }

		require.NoError(t, svc.RunDue(context.Background()))
		require.Equal(t, int32(1), transport.billingCalls.Load())
		require.Equal(t, int32(1), transport.usageCalls.Load())

		// Advance 15m: rate is due, balance is still fresh (~60m).
		now = now.Add(15 * time.Minute)
		require.NoError(t, svc.RunDue(context.Background()))
		require.Equal(t, int32(2), transport.billingCalls.Load(), "rate endpoint must refresh on interval_minutes")
		require.Equal(t, int32(1), transport.usageCalls.Load(), "balance endpoint must be skipped while balance schedule is still fresh")
	})
}

func TestUpstreamBalanceSharedWalletSingleReadPreservesPerKeyStats(t *testing.T) {
	prevStagger := upstreamSameHostProbeStaggerDelay
	upstreamSameHostProbeStaggerDelay = 0
	t.Cleanup(func() { upstreamSameHostProbeStaggerDelay = prevStagger })

	now := time.Date(2026, 12, 6, 9, 0, 0, 0, time.UTC)
	walletQuotaUnits := 10_000_000.0 // $20.00 initially

	transport := &dedupProbeHTTPTransport{handler: func(req *http.Request) (int, http.Header, string) {
		if req.URL.Path == upstreamNewAPIStatusPath {
			return 200, nil, `{"data":{"quota_per_unit":500000}}`
		}
		if req.URL.Path == upstreamNewAPIUsagePath {
			auth := req.Header.Get("Authorization")
			if auth == "Bearer synthetic-wallet-key-a" {
				// keyA: unlimited token backed purely by shared user wallet
				return 200, nil, fmt.Sprintf(
					`{"code":true,"data":{"object":"token_usage","name":"token-a","total_available":0,"total_used":600000,"total_granted":0,"unlimited_quota":true,"user_quota":{"total_available":%.0f,"total_used":1000000}}}`,
					walletQuotaUnits,
				)
			}
			// keyB: unlimited token backed purely by shared user wallet
			return 200, nil, fmt.Sprintf(
				`{"code":true,"data":{"object":"token_usage","name":"token-b","total_available":0,"total_used":2250000,"total_granted":0,"unlimited_quota":true,"user_quota":{"total_available":%.0f,"total_used":1000000}}}`,
				walletQuotaUnits,
			)
		}
		return 404, nil, `{}`
	}}

	makeNewAPIAcc := func(id int64, key string) *Account {
		return &Account{
			ID: id, Name: fmt.Sprintf("newapi-%d", id), Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
			Status: StatusActive, Schedulable: true, Concurrency: 1,
			Credentials: map[string]any{"api_key": key, "base_url": "https://shared-newapi.example.invalid/v1"},
			Extra: map[string]any{
				accountOpsProviderExtraKey:          "new_api",
				UpstreamBillingUserIDExtraKey:       int64(7),
				UpstreamBillingProbeEnabledExtraKey: true,
				UpstreamBillingProbeExtraKey:        &UpstreamBillingProbeSnapshot{Status: UpstreamBillingProbeStatusOK, UpstreamKind: UpstreamKindNewAPI},
			},
		}
	}

	keyA := makeNewAPIAcc(50201, "synthetic-wallet-key-a")
	keyB := makeNewAPIAcc(50202, "synthetic-wallet-key-b")
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{keyA.ID: keyA, keyB.ID: keyB}}
	settingsRepo := &upstreamBillingProbeSettingRepo{values: map[string]string{
		SettingKeyUpstreamBillingProbeSettings: `{"enabled":true,"interval_minutes":30,"balance_interval_minutes":30}`,
	}}
	svc := newUpstreamBillingProbeTestService(repo, transport, settingsRepo)
	svc.now = func() time.Time { return now }

	// Initial individual authentication proofs for both keys.
	_, err := svc.ProbeAccount(context.Background(), keyA.ID)
	require.NoError(t, err)
	now = now.Add(upstreamNewAPIMinInterval)
	_, err = svc.ProbeAccount(context.Background(), keyB.ID)
	require.NoError(t, err)
	require.Equal(t, int32(2), transport.newAPICalls.Load())
	require.NotEmpty(t, opsBalanceWalletIdentity(repo.accounts[keyA.ID]))
	require.Equal(t, opsBalanceWalletIdentity(repo.accounts[keyA.ID]), opsBalanceWalletIdentity(repo.accounts[keyB.ID]))

	// Advance past balance_interval_minutes so both keys are due simultaneously,
	// and change upstream wallet balance to $18.00 (9_000_000 units).
	walletQuotaUnits = 9_000_000.0
	now = now.Add(45 * time.Minute)

	require.NoError(t, svc.RunDue(context.Background()))

	// Pure shared-wallet keys (unlimited_quota=true) reuse donor wallet_balance
	// in a single upstream read without hitting the relay a second time.
	require.Equal(t, int32(3), transport.newAPICalls.Load(), "second proven pure-wallet key must reuse donor wallet_balance without hitting upstream")

	snapA := decodeUpstreamBillingProbeSnapshot(repo.accounts[keyA.ID].Extra)
	snapB := decodeUpstreamBillingProbeSnapshot(repo.accounts[keyB.ID].Extra)
	require.NotNil(t, snapA.Balance)
	require.NotNil(t, snapB.Balance)
	require.Equal(t, 18.0, snapA.Balance.Data["wallet_balance"])
	require.Equal(t, 18.0, snapB.Balance.Data["wallet_balance"])
	require.Equal(t, "token-a", snapA.Balance.Data["plan_name"])
	require.Equal(t, "token-b", snapB.Balance.Data["plan_name"], "keyB must keep its own token name")
	require.Equal(t, true, snapB.Balance.Data["unlimited"])

	// keyB MUST keep its own wallet_route_identity proof so future checks still pass!
	require.NotEqual(t, snapA.Balance.Data["wallet_route_identity"], snapB.Balance.Data["wallet_route_identity"])
	require.Equal(t, opsBalanceWalletIdentity(repo.accounts[keyA.ID]), opsBalanceWalletIdentity(repo.accounts[keyB.ID]))
}

func TestUpstreamBalanceSharedWalletDoesNotSkipLiveProbeForPerKeyQuotaLimitedKeys(t *testing.T) {
	prevStagger := upstreamSameHostProbeStaggerDelay
	upstreamSameHostProbeStaggerDelay = 0
	t.Cleanup(func() { upstreamSameHostProbeStaggerDelay = prevStagger })

	now := time.Date(2026, 12, 6, 9, 30, 0, 0, time.UTC)
	walletQuotaUnits := 10_000_000.0 // $20.00
	keyBAvailableUnits := 250_000.0  // $0.50 initially -> drops to $0.10 later

	transport := &dedupProbeHTTPTransport{handler: func(req *http.Request) (int, http.Header, string) {
		if req.URL.Path == upstreamNewAPIStatusPath {
			return 200, nil, `{"data":{"quota_per_unit":500000}}`
		}
		if req.URL.Path == upstreamNewAPIUsagePath {
			if req.Header.Get("Authorization") == "Bearer synthetic-limited-key-a" {
				return 200, nil, fmt.Sprintf(
					`{"code":true,"data":{"object":"token_usage","name":"limited-a","total_available":1900000,"total_used":600000,"total_granted":2500000,"unlimited_quota":false,"user_quota":{"total_available":%.0f,"total_used":1000000}}}`,
					walletQuotaUnits,
				)
			}
			return 200, nil, fmt.Sprintf(
				`{"code":true,"data":{"object":"token_usage","name":"limited-b","total_available":%.0f,"total_used":%.0f,"total_granted":2500000,"unlimited_quota":false,"user_quota":{"total_available":%.0f,"total_used":1000000}}}`,
				keyBAvailableUnits,
				2_500_000.0-keyBAvailableUnits,
				walletQuotaUnits,
			)
		}
		return 404, nil, `{}`
	}}

	makeNewAPIAcc := func(id int64, key string) *Account {
		return &Account{
			ID: id, Name: fmt.Sprintf("newapi-limited-%d", id), Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
			Status: StatusActive, Schedulable: true, Concurrency: 1,
			Credentials: map[string]any{"api_key": key, "base_url": "https://limited-newapi.example.invalid/v1"},
			Extra: map[string]any{
				accountOpsProviderExtraKey:          "new_api",
				UpstreamBillingUserIDExtraKey:       int64(7),
				UpstreamBillingProbeEnabledExtraKey: true,
				UpstreamBillingProbeExtraKey:        &UpstreamBillingProbeSnapshot{Status: UpstreamBillingProbeStatusOK, UpstreamKind: UpstreamKindNewAPI},
			},
		}
	}

	keyA := makeNewAPIAcc(50211, "synthetic-limited-key-a")
	keyB := makeNewAPIAcc(50212, "synthetic-limited-key-b")
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{keyA.ID: keyA, keyB.ID: keyB}}
	settingsRepo := &upstreamBillingProbeSettingRepo{values: map[string]string{
		SettingKeyUpstreamBillingProbeSettings: `{"enabled":true,"interval_minutes":30,"balance_interval_minutes":30}`,
	}}
	svc := newUpstreamBillingProbeTestService(repo, transport, settingsRepo)
	svc.now = func() time.Time { return now }

	// Prove both keys initially.
	_, err := svc.ProbeAccount(context.Background(), keyA.ID)
	require.NoError(t, err)
	now = now.Add(upstreamNewAPIMinInterval)
	_, err = svc.ProbeAccount(context.Background(), keyB.ID)
	require.NoError(t, err)
	initialBReceivedAt := *decodeUpstreamBillingProbeSnapshot(repo.accounts[keyB.ID].Extra).Balance.ReceivedAt

	// Advance past balance_interval_minutes; wallet changes to $18, keyB remaining drops to $0.10.
	// Pin NextProbeAt deterministically so keyA always runs first in RunDue and populates sharedWalletCache
	// before keyB is evaluated in the same cycle.
	walletQuotaUnits = 9_000_000.0
	keyBAvailableUnits = 50_000.0
	now = now.Add(45 * time.Minute)
	snapAPre := decodeUpstreamBillingProbeSnapshot(repo.accounts[keyA.ID].Extra)
	snapAPre.NextProbeAt = now.Add(-2 * time.Minute)
	snapAPre.Balance.NextProbeAt = probeTimePtr(now.Add(-2 * time.Minute))
	repo.accounts[keyA.ID].Extra[UpstreamBillingProbeExtraKey] = snapAPre
	snapBPre := decodeUpstreamBillingProbeSnapshot(repo.accounts[keyB.ID].Extra)
	snapBPre.NextProbeAt = now.Add(-1 * time.Minute)
	snapBPre.Balance.NextProbeAt = probeTimePtr(now.Add(-1 * time.Minute))
	repo.accounts[keyB.ID].Extra[UpstreamBillingProbeExtraKey] = snapBPre

	// First RunDue probes keyA live; keyB MUST NOT reuse shared wallet to stamp fresh
	// timestamps onto its stale per-key remaining ($0.50). Instead New API pacing defers keyB.
	require.NoError(t, svc.RunDue(context.Background()))
	require.Equal(t, int32(3), transport.newAPICalls.Load(), "keyA probes live while keyB hits local pacing deferral instead of faking fresh per-key balance")
	snapBAfterFirst := decodeUpstreamBillingProbeSnapshot(repo.accounts[keyB.ID].Extra)
	require.Equal(t, initialBReceivedAt, *snapBAfterFirst.Balance.ReceivedAt, "stale per-key remaining must never receive donor's fresh ReceivedAt")
	require.Equal(t, 0.5, snapBAfterFirst.Balance.Data["remaining"])

	// After the 65s local site pacing deferral elapses, keyB runs its own live probe and sees $0.10!
	now = now.Add(upstreamNewAPILocalDeferralDelay + time.Second)
	require.NoError(t, svc.RunDue(context.Background()))
	snapBAfterLive := decodeUpstreamBillingProbeSnapshot(repo.accounts[keyB.ID].Extra)
	require.Equal(t, int32(4), transport.newAPICalls.Load(), "per-key limited account must run its own live probe")
	require.InDelta(t, 0.1, snapBAfterLive.Balance.Data["remaining"], 1e-9)
	require.Equal(t, 18.0, snapBAfterLive.Balance.Data["wallet_balance"])
	require.True(t, snapBAfterLive.Balance.ReceivedAt.After(initialBReceivedAt))
}

func TestUpstreamBalanceSharedWalletSub2APIUnrestrictedVsQuotaLimited(t *testing.T) {
	now := time.Date(2026, 12, 6, 9, 45, 0, 0, time.UTC)
	svc := newUpstreamBillingProbeTestService(&upstreamBillingProbeAccountRepo{}, &dedupProbeHTTPTransport{}, &upstreamBillingProbeSettingRepo{})
	svc.now = func() time.Time { return now }

	makeSub2Acc := func(id int64, key string, data map[string]any) *Account {
		acc := &Account{
			ID: id, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1,
			Credentials: map[string]any{"api_key": key, "base_url": "https://sub2-wallet.example.invalid/v1"},
			Extra: map[string]any{
				accountOpsProviderExtraKey:    "sub2api",
				UpstreamBillingUserIDExtraKey: int64(42),
			},
		}
		target := upstreamBillingProbeTarget{apiKey: key}
		cloned := cloneBalanceData(data)
		cloned["wallet_route_identity"] = upstreamWalletRouteProof(acc, target, acc.GetCredential("base_url"))
		past := now.Add(-40 * time.Minute)
		acc.Extra[UpstreamBillingProbeExtraKey] = &UpstreamBillingProbeSnapshot{
			Status:       UpstreamBillingProbeStatusOK,
			UpstreamKind: UpstreamKindSub2API,
			Balance: &UpstreamBalanceSnapshot{
				Status:     UpstreamBillingProbeStatusOK,
				ReceivedAt: probeTimePtr(past),
				FreshUntil: probeTimePtr(past.Add(60 * time.Minute)),
				Source:     UpstreamBalanceSourceSub2APIUsage,
				Data:       cloned,
			},
		}
		return acc
	}

	donor := makeSub2Acc(50221, "synthetic-sub2-donor", map[string]any{
		"is_valid": true, "mode": "unrestricted", "remaining": 99.5, "wallet_balance": 99.5, "unit": "USD",
	})
	donorSnap := decodeUpstreamBillingProbeSnapshot(donor.Extra)
	donorSnap.Balance.ReceivedAt = probeTimePtr(now)
	donorSnap.Balance.FreshUntil = probeTimePtr(now.Add(60 * time.Minute))
	svc.recordSharedBalanceObservation(context.Background(), donor, upstreamBillingProbeTarget{apiKey: "synthetic-sub2-donor"}, donor.GetCredential("base_url"), donorSnap)

	unrestrictedPeer := makeSub2Acc(50222, "synthetic-sub2-unrestricted", map[string]any{
		"is_valid": true, "mode": "unrestricted", "remaining": 50.0, "wallet_balance": 50.0, "unit": "USD",
	})
	quotaLimitedPeer := makeSub2Acc(50223, "synthetic-sub2-limited", map[string]any{
		"is_valid": true, "mode": "quota_limited", "remaining": 2.0, "quota_limit": 10.0, "quota_used": 8.0, "wallet_balance": 50.0, "unit": "USD",
	})

	autoCtx := withUpstreamProbeAutomated(context.Background())

	snapUnrestricted := &UpstreamBillingProbeSnapshot{Status: UpstreamBillingProbeStatusOK, UpstreamKind: UpstreamKindSub2API}
	reused := svc.tryReuseSharedBalance(
		autoCtx,
		unrestrictedPeer,
		upstreamBillingProbeTarget{apiKey: unrestrictedPeer.GetCredential("api_key")},
		unrestrictedPeer.GetCredential("base_url"),
		30,
		now,
		decodeUpstreamBillingProbeSnapshot(unrestrictedPeer.Extra),
		snapUnrestricted,
	)
	require.True(t, reused, "Sub2API unrestricted wallet peer must reuse donor wallet_balance")
	require.Equal(t, 99.5, snapUnrestricted.Balance.Data["wallet_balance"])
	require.Equal(t, 99.5, snapUnrestricted.Balance.Data["remaining"])

	snapLimited := &UpstreamBillingProbeSnapshot{Status: UpstreamBillingProbeStatusOK, UpstreamKind: UpstreamKindSub2API}
	reusedLimited := svc.tryReuseSharedBalance(
		autoCtx,
		quotaLimitedPeer,
		upstreamBillingProbeTarget{apiKey: quotaLimitedPeer.GetCredential("api_key")},
		quotaLimitedPeer.GetCredential("base_url"),
		30,
		now,
		decodeUpstreamBillingProbeSnapshot(quotaLimitedPeer.Extra),
		snapLimited,
	)
	require.False(t, reusedLimited, "Sub2API quota_limited peer must not skip live probe via shared wallet cache")
}

func TestUpstreamBalanceSharedWalletIsolatesDifferentUsersTenantsAndSubsites(t *testing.T) {
	prevStagger := upstreamSameHostProbeStaggerDelay
	upstreamSameHostProbeStaggerDelay = 0
	t.Cleanup(func() { upstreamSameHostProbeStaggerDelay = prevStagger })

	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	transport := &dedupProbeHTTPTransport{handler: func(req *http.Request) (int, http.Header, string) {
		if req.URL.Path == upstreamNewAPIStatusPath {
			return 200, nil, `{"data":{"quota_per_unit":500000}}`
		}
		if req.URL.Path == upstreamNewAPIUsagePath {
			switch strings.TrimPrefix(req.Header.Get("Authorization"), "Bearer ") {
			case "test-donor":
				return 200, nil, `{"code":true,"data":{"object":"token_usage","total_available":500000,"total_used":0,"unlimited_quota":false,"user_quota":{"total_available":25000000}}}`
			case "test-other-user":
				return 200, nil, `{"code":true,"data":{"object":"token_usage","total_available":500000,"total_used":0,"unlimited_quota":false,"user_quota":{"total_available":1000000}}}`
			default:
				return 200, nil, `{"code":true,"data":{"object":"token_usage","total_available":500000,"total_used":0,"unlimited_quota":false,"user_quota":{"total_available":1500000}}}`
			}
		}
		return 404, nil, `{}`
	}}

	subsiteID := int64(99)
	donor := &Account{
		ID: 50301, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1,
		Credentials: map[string]any{"api_key": "test-donor", "base_url": "https://iso-newapi.example.invalid/v1"},
		Extra: map[string]any{
			accountOpsProviderExtraKey:          "new_api",
			UpstreamBillingUserIDExtraKey:       int64(7),
			UpstreamBillingProbeEnabledExtraKey: true,
			UpstreamBillingProbeExtraKey:        &UpstreamBillingProbeSnapshot{Status: UpstreamBillingProbeStatusOK, UpstreamKind: UpstreamKindNewAPI},
		},
	}
	otherUser := &Account{
		ID: 50302, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1,
		Credentials: map[string]any{"api_key": "test-other-user", "base_url": "https://iso-newapi.example.invalid/v1"},
		Extra: map[string]any{
			accountOpsProviderExtraKey:          "new_api",
			UpstreamBillingUserIDExtraKey:       int64(8),
			UpstreamBillingProbeEnabledExtraKey: true,
			UpstreamBillingProbeExtraKey:        &UpstreamBillingProbeSnapshot{Status: UpstreamBillingProbeStatusOK, UpstreamKind: UpstreamKindNewAPI},
		},
	}
	otherSubsite := &Account{
		ID: 50303, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1,
		SubsiteID:   &subsiteID,
		Credentials: map[string]any{"api_key": "test-donor", "base_url": "https://iso-newapi.example.invalid/v1"},
		Extra: map[string]any{
			accountOpsProviderExtraKey:          "new_api",
			UpstreamBillingUserIDExtraKey:       int64(7),
			UpstreamBillingProbeEnabledExtraKey: true,
			UpstreamBillingProbeExtraKey:        &UpstreamBillingProbeSnapshot{Status: UpstreamBillingProbeStatusOK, UpstreamKind: UpstreamKindNewAPI},
		},
	}
	revokedPeer := &Account{
		ID: 50304, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1,
		Credentials: map[string]any{"api_key": "test-revoked", "base_url": "https://iso-newapi.example.invalid/v1"},
		Extra: map[string]any{
			accountOpsProviderExtraKey:          "new_api",
			UpstreamBillingUserIDExtraKey:       int64(7),
			UpstreamBillingProbeEnabledExtraKey: true,
			UpstreamBillingProbeExtraKey:        &UpstreamBillingProbeSnapshot{Status: UpstreamBillingProbeStatusOK, UpstreamKind: UpstreamKindNewAPI},
		},
	}

	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{
		donor.ID: donor, otherUser.ID: otherUser, otherSubsite.ID: otherSubsite, revokedPeer.ID: revokedPeer,
	}}
	svc := newUpstreamBillingProbeTestService(repo, transport, &upstreamBillingProbeSettingRepo{})
	svc.now = func() time.Time { return now }

	// Prove donor ($50), otherUser ($2), revokedPeer ($3).
	_, err := svc.ProbeAccount(context.Background(), donor.ID)
	require.NoError(t, err)
	now = now.Add(upstreamNewAPIMinInterval)
	_, err = svc.ProbeAccount(context.Background(), otherUser.ID)
	require.NoError(t, err)
	now = now.Add(upstreamNewAPIMinInterval)
	_, err = svc.ProbeAccount(context.Background(), revokedPeer.ID)
	require.NoError(t, err)
	// Mark revokedPeer as previously failed with invalid_key.
	revokedSnap := decodeUpstreamBillingProbeSnapshot(repo.accounts[revokedPeer.ID].Extra)
	revokedSnap.Balance.Status = UpstreamBillingProbeStatusFailed
	revokedSnap.Balance.LastError = "invalid_key"
	repo.accounts[revokedPeer.ID].Extra[UpstreamBillingProbeExtraKey] = revokedSnap

	// Re-probe donor so sharedWalletCache & sameKeyBalanceCache are fresh right now.
	now = now.Add(upstreamNewAPIMinInterval)
	_, err = svc.ProbeAccount(context.Background(), donor.ID)
	require.NoError(t, err)

	// Verify NONE of otherUser, otherSubsite, or revokedPeer can borrow donor's cache!
	autoCtx := withUpstreamProbeAutomated(context.Background())
	for _, tc := range []struct {
		name string
		acc  *Account
	}{
		{"different user", repo.accounts[otherUser.ID]},
		{"different subsite even with same key", repo.accounts[otherSubsite.ID]},
		{"revoked peer with invalid_key", repo.accounts[revokedPeer.ID]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			prev := decodeUpstreamBillingProbeSnapshot(tc.acc.Extra)
			snap := &UpstreamBillingProbeSnapshot{Status: UpstreamBillingProbeStatusOK, UpstreamKind: UpstreamKindNewAPI}
			target := upstreamBillingProbeTarget{apiKey: tc.acc.GetCredential("api_key")}
			reused := svc.tryReuseSharedBalance(autoCtx, tc.acc, target, tc.acc.GetCredential("base_url"), 30, now, prev, snap)
			require.False(t, reused, "must never reuse donor wallet balance across %s", tc.name)
		})
	}
}

func TestUpstreamBalanceSameAPIKeyCrossPlatformReusesOnce(t *testing.T) {
	now := time.Date(2026, 12, 6, 11, 0, 0, 0, time.UTC)
	billingBody := `{"object":"sub2api.key_billing","schema_version":1,"billing_scope":"token","group_rate_multiplier":1.0,"resolved_rate_multiplier":1.0,"peak_rate_enabled":false,"effective_rate_multiplier":1.0,"observed_at":"2026-12-06T00:00:00Z"}`
	usageBody := `{"isValid":true,"mode":"unrestricted","remaining":88.5,"balance":88.5,"unit":"USD"}`

	transport := &dedupProbeHTTPTransport{handler: func(req *http.Request) (int, http.Header, string) {
		if req.URL.Path == "/v1/sub2api/billing" {
			return 200, nil, billingBody
		}
		if req.URL.Path == upstreamBalanceProbePath {
			return 200, nil, usageBody
		}
		return 404, nil, `{}`
	}}

	accOpenAI := &Account{
		ID: 50401, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1,
		Credentials: map[string]any{"api_key": "synthetic-same-relay-key", "base_url": "https://multi-plat.example.invalid/v1"},
		Extra:       map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
	}
	accClaude := &Account{
		ID: 50402, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1,
		Credentials: map[string]any{"api_key": "synthetic-same-relay-key", "base_url": "https://multi-plat.example.invalid/v1"},
		Extra:       map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
	}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{
		accOpenAI.ID: accOpenAI, accClaude.ID: accClaude,
	}}
	svc := newUpstreamBillingProbeTestService(repo, transport, &upstreamBillingProbeSettingRepo{})
	svc.now = func() time.Time { return now }

	results := svc.ProbeAccounts(context.Background(), []int64{accOpenAI.ID, accClaude.ID})
	require.Len(t, results, 2)
	require.Empty(t, results[0].Error)
	require.Empty(t, results[1].Error)
	require.Equal(t, int32(1), transport.usageCalls.Load(), "two accounts with identical api_key on same site must only hit /v1/usage once in batch")
	require.Equal(t, 88.5, results[0].Snapshot.Balance.Data["wallet_balance"])
	require.Equal(t, 88.5, results[1].Snapshot.Balance.Data["wallet_balance"])
	require.NotEqual(
		t,
		results[0].Snapshot.Balance.Data["wallet_route_identity"],
		results[1].Snapshot.Balance.Data["wallet_route_identity"],
		"each platform account stamps its own route proof",
	)
}

func TestUpstreamBillingProbeSameHostSerializedInRunDueAndBatch(t *testing.T) {
	prevStagger := upstreamSameHostProbeStaggerDelay
	upstreamSameHostProbeStaggerDelay = 5 * time.Millisecond
	t.Cleanup(func() { upstreamSameHostProbeStaggerDelay = prevStagger })

	now := time.Date(2026, 12, 6, 12, 0, 0, 0, time.UTC)
	billingBody := `{"object":"sub2api.key_billing","schema_version":1,"billing_scope":"token","group_rate_multiplier":1.0,"resolved_rate_multiplier":1.0,"peak_rate_enabled":false,"effective_rate_multiplier":1.0,"observed_at":"2026-12-06T00:00:00Z"}`
	usageBody := `{"isValid":true,"mode":"unrestricted","remaining":10.0,"balance":10.0,"unit":"USD"}`

	transport := &dedupProbeHTTPTransport{handler: func(req *http.Request) (int, http.Header, string) {
		time.Sleep(15 * time.Millisecond)
		if req.URL.Path == "/v1/sub2api/billing" {
			return 200, nil, billingBody
		}
		if req.URL.Path == upstreamBalanceProbePath {
			return 200, nil, usageBody
		}
		return 404, nil, `{}`
	}}

	accounts := map[int64]*Account{}
	ids := make([]int64, 0, 4)
	for i := int64(1); i <= 4; i++ {
		id := 50500 + i
		ids = append(ids, id)
		accounts[id] = &Account{
			ID: id, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1,
			Credentials: map[string]any{
				"api_key":  fmt.Sprintf("synthetic-distinct-key-%d", id),
				"base_url": "https://same-host-serial.example.invalid/v1",
			},
			Extra: map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
		}
	}

	repo := &upstreamBillingProbeAccountRepo{accounts: accounts}
	settingsRepo := &upstreamBillingProbeSettingRepo{values: map[string]string{
		SettingKeyUpstreamBillingProbeSettings: `{"enabled":true,"interval_minutes":30,"balance_interval_minutes":30}`,
	}}
	svc := newUpstreamBillingProbeTestService(repo, transport, settingsRepo)
	svc.now = func() time.Time { return now }

	// Scheduled RunDue must serialize keys targeting the same host.
	require.NoError(t, svc.RunDue(context.Background()))
	require.Equal(t, 1, transport.maxConcurrentForHost("same-host-serial.example.invalid"), "RunDue must never probe multiple keys on the same host concurrently")

	// Manual ProbeAccounts batch must also serialize keys targeting the same host.
	results := svc.ProbeAccounts(context.Background(), ids)
	require.Len(t, results, 4)
	for _, res := range results {
		require.Empty(t, res.Error)
		require.NotNil(t, res.Snapshot)
	}
	require.Equal(t, 1, transport.maxConcurrentForHost("same-host-serial.example.invalid"), "ProbeAccounts must serialize keys on the same host")
}

func TestUpstreamBalanceExactKeyIsolatesPathRoutedTenants(t *testing.T) {
	now := time.Date(2026, 12, 6, 13, 0, 0, 0, time.UTC)
	billingBody := `{"object":"sub2api.key_billing","schema_version":1,"billing_scope":"token","group_rate_multiplier":1.0,"resolved_rate_multiplier":1.0,"peak_rate_enabled":false,"effective_rate_multiplier":1.0,"observed_at":"2026-12-06T00:00:00Z"}`

	var tenantACalls, tenantBCalls atomic.Int32
	transport := &dedupProbeHTTPTransport{handler: func(req *http.Request) (int, http.Header, string) {
		switch req.URL.Path {
		case "/tenant-a/v1/sub2api/billing", "/tenant-b/v1/sub2api/billing":
			return 200, nil, billingBody
		case "/tenant-a/v1/usage":
			tenantACalls.Add(1)
			return 200, nil, `{"isValid":true,"mode":"unrestricted","remaining":11.5,"balance":11.5,"unit":"USD"}`
		case "/tenant-b/v1/usage":
			tenantBCalls.Add(1)
			return 200, nil, `{"isValid":true,"mode":"unrestricted","remaining":77.5,"balance":77.5,"unit":"USD"}`
		default:
			return 404, nil, `{}`
		}
	}}

	accTenantA := &Account{
		ID: 50601, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1,
		Credentials: map[string]any{"api_key": "synthetic-shared-path-key", "base_url": "https://relay.example.invalid/tenant-a/v1"},
		Extra:       map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
	}
	accTenantB := &Account{
		ID: 50602, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1,
		Credentials: map[string]any{"api_key": "synthetic-shared-path-key", "base_url": "https://relay.example.invalid/tenant-b/v1"},
		Extra:       map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
	}

	keyA := upstreamExactKeyBalanceCacheKey(accTenantA, upstreamBillingProbeTarget{apiKey: "synthetic-shared-path-key"}, accTenantA.GetCredential("base_url"))
	keyB := upstreamExactKeyBalanceCacheKey(accTenantB, upstreamBillingProbeTarget{apiKey: "synthetic-shared-path-key"}, accTenantB.GetCredential("base_url"))
	require.NotEmpty(t, keyA)
	require.NotEmpty(t, keyB)
	require.NotEqual(t, keyA, keyB, "different path-routed tenants must produce distinct exact-key cache keys")

	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{accTenantA.ID: accTenantA, accTenantB.ID: accTenantB}}
	svc := newUpstreamBillingProbeTestService(repo, transport, &upstreamBillingProbeSettingRepo{})
	svc.now = func() time.Time { return now }

	results := svc.ProbeAccounts(context.Background(), []int64{accTenantA.ID, accTenantB.ID})
	require.Len(t, results, 2)
	require.Empty(t, results[0].Error)
	require.Empty(t, results[1].Error)
	require.Equal(t, int32(1), tenantACalls.Load())
	require.Equal(t, int32(1), tenantBCalls.Load(), "tenant-b must not reuse tenant-a's cached balance")
	require.Equal(t, 11.5, results[0].Snapshot.Balance.Data["wallet_balance"])
	require.Equal(t, 77.5, results[1].Snapshot.Balance.Data["wallet_balance"])
}

func TestUpstreamBalanceCustomUsageExcludedFromSharedCache(t *testing.T) {
	now := time.Date(2026, 12, 6, 13, 30, 0, 0, time.UTC)
	svc := newUpstreamBillingProbeTestService(&upstreamBillingProbeAccountRepo{}, &dedupProbeHTTPTransport{}, &upstreamBillingProbeSettingRepo{})
	svc.now = func() time.Time { return now }

	baseURL := "https://custom-usage-dedup.example.invalid/v1"
	target := upstreamBillingProbeTarget{apiKey: "synthetic-custom-usage-key"}
	accNormal := &Account{
		ID: 50701, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1,
		Credentials: map[string]any{"api_key": target.apiKey, "base_url": baseURL},
		Extra:       map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
	}
	accCustom := &Account{
		ID: 50702, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1,
		Credentials: map[string]any{"api_key": target.apiKey, "base_url": baseURL},
		Extra: map[string]any{
			UpstreamBillingProbeEnabledExtraKey: true,
			CustomUsageExtraKey:                 map[string]any{"enabled": true, "template": "custom"},
		},
	}

	// 1. Custom usage result must never be published into sameKeyBalanceCache.
	customSnap := &UpstreamBillingProbeSnapshot{
		Status:       UpstreamBillingProbeStatusOK,
		UpstreamKind: UpstreamKindNewAPI,
		Balance: &UpstreamBalanceSnapshot{
			Status:     UpstreamBillingProbeStatusOK,
			ReceivedAt: probeTimePtr(now),
			FreshUntil: probeTimePtr(now.Add(60 * time.Minute)),
			Source:     UpstreamBalanceSourceCustomUsage,
			Data:       map[string]any{"is_valid": true, "remaining": 12.5, "wallet_balance": 12.5, "unit": "USD"},
		},
	}
	svc.recordSharedBalanceObservation(context.Background(), accCustom, target, baseURL, customSnap)

	autoCtx := withUpstreamProbeAutomated(context.Background())
	normalSnap := &UpstreamBillingProbeSnapshot{Status: UpstreamBillingProbeStatusOK}
	require.False(
		t,
		svc.tryReuseSharedBalance(autoCtx, accNormal, target, baseURL, 30, now, nil, normalSnap),
		"custom_usage balance must never enter or be reused by normal credential cache",
	)

	// 2. Normal probe observation must not be reused by an account with custom usage enabled.
	normalOKSnap := &UpstreamBillingProbeSnapshot{
		Status:       UpstreamBillingProbeStatusOK,
		UpstreamKind: UpstreamKindSub2API,
		Balance: &UpstreamBalanceSnapshot{
			Status:     UpstreamBillingProbeStatusOK,
			ReceivedAt: probeTimePtr(now),
			FreshUntil: probeTimePtr(now.Add(60 * time.Minute)),
			Source:     UpstreamBalanceSourceSub2APIUsage,
			Data:       map[string]any{"is_valid": true, "mode": "unrestricted", "remaining": 88.0, "wallet_balance": 88.0, "unit": "USD"},
		},
	}
	svc.recordSharedBalanceObservation(context.Background(), accNormal, target, baseURL, normalOKSnap)

	customAttempt := &UpstreamBillingProbeSnapshot{Status: UpstreamBillingProbeStatusOK}
	require.False(
		t,
		svc.tryReuseSharedBalance(autoCtx, accCustom, target, baseURL, 30, now, nil, customAttempt),
		"account with active custom usage extractor must not reuse normal credential cache",
	)
}

func TestUpstreamBillingProbeRateAuthRejectionEvictsAndNeverReusesSameKeyCache(t *testing.T) {
	now := time.Date(2026, 12, 6, 14, 0, 0, 0, time.UTC)
	billingBody := `{"object":"sub2api.key_billing","schema_version":1,"billing_scope":"token","group_rate_multiplier":1.0,"resolved_rate_multiplier":1.0,"peak_rate_enabled":false,"effective_rate_multiplier":1.0,"observed_at":"2026-12-06T00:00:00Z"}`
	usageBody := `{"isValid":true,"mode":"unrestricted","remaining":64.0,"balance":64.0,"unit":"USD"}`

	var revoked atomic.Bool
	transport := &dedupProbeHTTPTransport{handler: func(req *http.Request) (int, http.Header, string) {
		if revoked.Load() {
			if req.URL.Path == "/v1/sub2api/billing" || req.URL.Path == upstreamBalanceProbePath || req.URL.Path == upstreamNewAPIUsagePath {
				return http.StatusUnauthorized, nil, `{"error":"invalid api key"}`
			}
			return http.StatusNotFound, nil, `{}`
		}
		if req.URL.Path == "/v1/sub2api/billing" {
			return 200, nil, billingBody
		}
		if req.URL.Path == upstreamBalanceProbePath {
			return 200, nil, usageBody
		}
		return 404, nil, `{}`
	}}

	accA := &Account{
		ID: 50801, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1,
		Credentials: map[string]any{"api_key": "synthetic-revoke-key", "base_url": "https://revoke-test.example.invalid/v1"},
		Extra:       map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
	}
	accB := &Account{
		ID: 50802, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1,
		Credentials: map[string]any{"api_key": "synthetic-revoke-key", "base_url": "https://revoke-test.example.invalid/v1"},
		Extra:       map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
	}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{accA.ID: accA, accB.ID: accB}}
	svc := newUpstreamBillingProbeTestService(repo, transport, &upstreamBillingProbeSettingRepo{})
	svc.now = func() time.Time { return now }

	// Warm sameKeyBalanceCache via accA while key is valid.
	snapA, err := svc.ProbeAccount(context.Background(), accA.ID)
	require.NoError(t, err)
	require.Equal(t, UpstreamBillingProbeStatusOK, snapA.Balance.Status)

	// Revoke the key; accB probes in an automated cycle and gets 401 on /v1/sub2api/billing.
	revoked.Store(true)
	snapB, err := svc.probeScheduledAccountWithIntervals(context.Background(), accB.ID, 30, 30)
	require.NoError(t, err)
	require.NotNil(t, snapB.Balance)
	require.NotEqual(t, UpstreamBillingProbeStatusOK, snapB.Balance.Status, "401 on billing probe must never be masked by cached OK balance")
	require.Equal(t, "invalid_key", snapB.Balance.LastError)

	// Cache entry must also have been evicted so subsequent peers cannot reuse it.
	exactKey := upstreamExactKeyBalanceCacheKey(accA, upstreamBillingProbeTarget{apiKey: "synthetic-revoke-key"}, accA.GetCredential("base_url"))
	_, stillCached := svc.sameKeyBalanceCache.Load(exactKey)
	require.False(t, stillCached, "401 on billing probe must evict sameKeyBalanceCache immediately")
}

func TestUpstreamBillingProbeFailureRetriesNotPostponedByOtherSideInterval(t *testing.T) {
	prevBase := upstreamBalanceRetryBaseDelay
	prevMax := upstreamBalanceRetryMaxDelay
	upstreamBalanceRetryBaseDelay = 2 * time.Second
	upstreamBalanceRetryMaxDelay = 10 * time.Second
	t.Cleanup(func() {
		upstreamBalanceRetryBaseDelay = prevBase
		upstreamBalanceRetryMaxDelay = prevMax
	})

	billingBody := `{"object":"sub2api.key_billing","schema_version":1,"billing_scope":"token","group_rate_multiplier":1.0,"resolved_rate_multiplier":1.0,"peak_rate_enabled":false,"effective_rate_multiplier":1.0,"observed_at":"2026-12-06T00:00:00Z"}`
	usageBody := `{"isValid":true,"mode":"unrestricted","remaining":25.0,"balance":25.0,"unit":"USD"}`

	t.Run("rate failure is not postponed by longer balance interval", func(t *testing.T) {
		now := time.Date(2026, 12, 6, 15, 0, 0, 0, time.UTC)
		transport := &dedupProbeHTTPTransport{handler: func(req *http.Request) (int, http.Header, string) {
			if req.URL.Path == "/v1/sub2api/billing" {
				return http.StatusInternalServerError, nil, `{"error":"temporary failure"}`
			}
			if req.URL.Path == upstreamBalanceProbePath {
				return http.StatusOK, nil, usageBody
			}
			return 404, nil, `{}`
		}}
		acc := &Account{
			ID: 50901, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1,
			Credentials: map[string]any{"api_key": "synthetic-sched-1", "base_url": "https://sched-rate-fail.example.invalid/v1"},
			Extra: map[string]any{
				UpstreamBillingProbeEnabledExtraKey: true,
				UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{
					Status:       UpstreamBillingProbeStatusOK,
					UpstreamKind: UpstreamKindSub2API,
				},
			},
		}
		repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{acc.ID: acc}}
		svc := newUpstreamBillingProbeTestService(repo, transport, &upstreamBillingProbeSettingRepo{})
		svc.now = func() time.Time { return now }

		snap, err := svc.probeAccountWithModeAndIntervals(context.Background(), acc.ID, 10, 60, false)
		require.NoError(t, err)
		require.NotNil(t, snap.RateNextProbeAt)
		require.NotNil(t, snap.Balance)
		require.NotNil(t, snap.Balance.NextProbeAt)
		require.True(t, snap.RateNextProbeAt.Before(*snap.Balance.NextProbeAt), "failed rate retry must be scheduled on rate interval (~10m), before balance interval (~60m)")
		require.Equal(t, *snap.RateNextProbeAt, snap.NextProbeAt, "NextProbeAt must wake for the failed rate retry rather than waiting for the 60m balance interval")
	})

	t.Run("balance retry preserving OK status is not aligned to rate interval", func(t *testing.T) {
		now := time.Date(2026, 12, 6, 15, 30, 0, 0, time.UTC)
		transport := &dedupProbeHTTPTransport{handler: func(req *http.Request) (int, http.Header, string) {
			if req.URL.Path == "/v1/sub2api/billing" {
				return http.StatusOK, nil, billingBody
			}
			if req.URL.Path == upstreamBalanceProbePath {
				return http.StatusInternalServerError, nil, `{"error":"usage backend down"}`
			}
			return 404, nil, `{}`
		}}
		prevReceived := now.Add(-30 * time.Minute)
		acc := &Account{
			ID: 50902, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1,
			Credentials: map[string]any{"api_key": "synthetic-sched-2", "base_url": "https://sched-bal-fail.example.invalid/v1"},
			Extra: map[string]any{
				UpstreamBillingProbeEnabledExtraKey: true,
				UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{
					Status:       UpstreamBillingProbeStatusOK,
					UpstreamKind: UpstreamKindSub2API,
					Balance: &UpstreamBalanceSnapshot{
						Status:     UpstreamBillingProbeStatusOK,
						ReceivedAt: probeTimePtr(prevReceived),
						FreshUntil: probeTimePtr(prevReceived.Add(60 * time.Minute)),
						Source:     UpstreamBalanceSourceSub2APIUsage,
						Data:       map[string]any{"is_valid": true, "remaining": 25.0, "unit": "USD"},
					},
				},
			},
		}
		repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{acc.ID: acc}}
		svc := newUpstreamBillingProbeTestService(repo, transport, &upstreamBillingProbeSettingRepo{})
		svc.now = func() time.Time { return now }

		// Equal intervals (30m == 30m): rate succeeds while balance fails and keeps
		// Status=="ok" with LastError="http_error" and RetryCount==1.
		snap, err := svc.probeAccountWithModeAndIntervals(context.Background(), acc.ID, 30, 30, false)
		require.NoError(t, err)
		require.NotNil(t, snap.Balance)
		require.Equal(t, UpstreamBillingProbeStatusOK, snap.Balance.Status)
		require.Equal(t, "http_error", snap.Balance.LastError)
		require.Equal(t, 1, snap.Balance.RetryCount)
		require.Nil(t, snap.Balance.NextProbeAt, "failed balance retry must not be marked fresh for 30m")
		require.NotNil(t, snap.RateNextProbeAt)
		require.True(t, snap.NextProbeAt.Before(now.Add(time.Minute)), "NextProbeAt must keep short balance retry delay instead of aligning to 30m rate interval")
	})
}

func TestUpstreamBalanceExactKeyRouteAndKindIsolation(t *testing.T) {
	now := time.Date(2026, 12, 6, 16, 0, 0, 0, time.UTC)
	target := upstreamBillingProbeTarget{apiKey: "synthetic-route-v2-key"}

	t.Run("versioned route paths stay distinct while root and /v1 share", func(t *testing.T) {
		accRoot := &Account{ID: 51001, Platform: PlatformAnthropic, Type: AccountTypeAPIKey}
		accV1 := &Account{ID: 51002, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
		accV2 := &Account{ID: 51003, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
		accV2V1 := &Account{ID: 51004, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

		kRoot := upstreamExactKeyBalanceCacheKey(accRoot, target, "https://route-iso.example.invalid")
		kV1 := upstreamExactKeyBalanceCacheKey(accV1, target, "https://route-iso.example.invalid/v1")
		kV2 := upstreamExactKeyBalanceCacheKey(accV2, target, "https://route-iso.example.invalid/tenant/v2")
		kV2V1 := upstreamExactKeyBalanceCacheKey(accV2V1, target, "https://route-iso.example.invalid/tenant/v2/v1")

		require.Equal(t, kRoot, kV1, "root and /v1 resolve to the same /v1/usage endpoint")
		require.NotEmpty(t, kV2)
		require.NotEmpty(t, kV2V1)
		require.NotEqual(t, kV2, kV2V1, "/tenant/v2 and /tenant/v2/v1 resolve to different endpoints and must not collide")
	})

	t.Run("exact-key cache entry with conflicting upstream kind never overwrites proved kind", func(t *testing.T) {
		svc := newUpstreamBillingProbeTestService(&upstreamBillingProbeAccountRepo{}, &dedupProbeHTTPTransport{}, &upstreamBillingProbeSettingRepo{})
		svc.now = func() time.Time { return now }
		baseURL := "https://kind-switch.example.invalid/v1"

		accDonor := &Account{
			ID: 51011, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1,
			Credentials: map[string]any{"api_key": target.apiKey, "base_url": baseURL},
		}
		accPeer := &Account{
			ID: 51012, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1,
			Credentials: map[string]any{"api_key": target.apiKey, "base_url": baseURL},
		}

		// Donor cached a New API observation before the relay switched to Sub2API.
		svc.recordSharedBalanceObservation(context.Background(), accDonor, target, baseURL, &UpstreamBillingProbeSnapshot{
			Status:       UpstreamBillingProbeStatusOK,
			UpstreamKind: UpstreamKindNewAPI,
			Balance: &UpstreamBalanceSnapshot{
				Status:     UpstreamBillingProbeStatusOK,
				ReceivedAt: probeTimePtr(now),
				FreshUntil: probeTimePtr(now.Add(60 * time.Minute)),
				Source:     UpstreamBalanceSourceNewAPITokenUsage,
				Data:       map[string]any{"is_valid": true, "wallet_balance": 50.0, "unit": "USD"},
			},
		})

		// Peer just proved Sub2API via /v1/sub2api/billing (Status OK + UpstreamKindSub2API).
		peerSnap := &UpstreamBillingProbeSnapshot{
			Status:       UpstreamBillingProbeStatusOK,
			UpstreamKind: UpstreamKindSub2API,
		}
		reused := svc.tryReuseSharedBalance(withUpstreamProbeAutomated(context.Background()), accPeer, target, baseURL, 30, now, nil, peerSnap)
		require.False(t, reused, "conflicting New API cached entry must be rejected when Sub2API is proved")
		require.Equal(t, UpstreamKindSub2API, peerSnap.UpstreamKind, "proved Sub2API classification must not be overwritten")
	})
}

func TestUpstreamBillingProbeRateBackoffHonoredOnBalanceWake(t *testing.T) {
	now := time.Date(2026, 12, 6, 16, 30, 0, 0, time.UTC)
	usageBody := `{"isValid":true,"mode":"unrestricted","remaining":42.0,"balance":42.0,"unit":"USD"}`

	t.Run("non-blocking rate backoff skips early rate request during balance wake", func(t *testing.T) {
		var rateCalls, usageCalls atomic.Int32
		transport := &dedupProbeHTTPTransport{handler: func(req *http.Request) (int, http.Header, string) {
			if req.URL.Path == "/v1/sub2api/billing" {
				rateCalls.Add(1)
				return http.StatusInternalServerError, nil, `{"error":"rate down"}`
			}
			if req.URL.Path == upstreamBalanceProbePath {
				usageCalls.Add(1)
				return http.StatusOK, nil, usageBody
			}
			return 404, nil, `{}`
		}}
		rateBackoffUntil := now.Add(17 * time.Minute)
		acc := &Account{
			ID: 51101, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1,
			Credentials: map[string]any{"api_key": "synthetic-backoff-1", "base_url": "https://rate-backoff.example.invalid/v1"},
			Extra: map[string]any{
				UpstreamBillingProbeEnabledExtraKey: true,
				UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{
					Status:          UpstreamBillingProbeStatusFailed,
					HTTPStatus:      http.StatusInternalServerError,
					LastError:       "http_error",
					FailureCount:    1,
					UpstreamKind:    UpstreamKindSub2API,
					NextProbeAt:     now.Add(-time.Second),
					RateNextProbeAt: probeTimePtr(rateBackoffUntil),
					Balance: &UpstreamBalanceSnapshot{
						Status:      UpstreamBillingProbeStatusOK,
						ReceivedAt:  probeTimePtr(now.Add(-30 * time.Minute)),
						FreshUntil:  probeTimePtr(now.Add(30 * time.Minute)),
						NextProbeAt: probeTimePtr(now.Add(-time.Second)),
						Source:      UpstreamBalanceSourceSub2APIUsage,
						Data:        map[string]any{"is_valid": true, "remaining": 40.0, "unit": "USD"},
					},
				},
			},
		}
		repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{acc.ID: acc}}
		svc := newUpstreamBillingProbeTestService(repo, transport, &upstreamBillingProbeSettingRepo{})
		svc.now = func() time.Time { return now }

		snap, err := svc.probeScheduledAccountWithIntervals(context.Background(), acc.ID, 30, 30)
		require.NoError(t, err)
		require.Equal(t, int32(0), rateCalls.Load(), "rate endpoint must not be retried before RateNextProbeAt")
		require.Equal(t, int32(1), usageCalls.Load(), "due balance read must still run on balance wake")
		require.NotNil(t, snap.RateNextProbeAt)
		require.Equal(t, rateBackoffUntil, *snap.RateNextProbeAt)
		require.Equal(t, UpstreamBillingProbeStatusFailed, snap.Status, "balance wake must not mask failed rate backoff status")
	})

	t.Run("429 Retry-After on known Sub2API defers both rate and balance reads", func(t *testing.T) {
		var rateCalls, usageCalls atomic.Int32
		transport := &dedupProbeHTTPTransport{handler: func(req *http.Request) (int, http.Header, string) {
			if req.URL.Path == "/v1/sub2api/billing" {
				rateCalls.Add(1)
				h := http.Header{"Retry-After": []string{"1200"}}
				return http.StatusTooManyRequests, h, `{"error":"rate limited"}`
			}
			if req.URL.Path == upstreamBalanceProbePath {
				usageCalls.Add(1)
				return http.StatusOK, nil, usageBody
			}
			return 404, nil, `{}`
		}}
		acc := &Account{
			ID: 51102, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1,
			Credentials: map[string]any{"api_key": "synthetic-backoff-2", "base_url": "https://rate-429.example.invalid/v1"},
			Extra: map[string]any{
				UpstreamBillingProbeEnabledExtraKey: true,
				UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{
					Status:       UpstreamBillingProbeStatusOK,
					UpstreamKind: UpstreamKindSub2API,
					Balance: &UpstreamBalanceSnapshot{
						Status:      UpstreamBillingProbeStatusOK,
						ReceivedAt:  probeTimePtr(now.Add(-27 * time.Minute)),
						FreshUntil:  probeTimePtr(now.Add(33 * time.Minute)),
						NextProbeAt: probeTimePtr(now.Add(3 * time.Minute)),
						Source:      UpstreamBalanceSourceSub2APIUsage,
						Data:        map[string]any{"is_valid": true, "remaining": 40.0, "unit": "USD"},
					},
				},
			},
		}
		repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{acc.ID: acc}}
		svc := newUpstreamBillingProbeTestService(repo, transport, &upstreamBillingProbeSettingRepo{})
		svc.now = func() time.Time { return now }

		snap, err := svc.probeScheduledAccountWithIntervals(context.Background(), acc.ID, 30, 30)
		require.NoError(t, err)
		require.Equal(t, int32(1), rateCalls.Load())
		require.Equal(t, int32(0), usageCalls.Load())
		require.True(t, !snap.NextProbeAt.Before(now.Add(upstreamBillingProbeMaxRetryAfter)), "429 Retry-After must defer NextProbeAt up to max Retry-After cap")
		require.NotNil(t, snap.Balance)
		require.NotNil(t, snap.Balance.NextProbeAt)
		require.True(t, !snap.Balance.NextProbeAt.Before(now.Add(upstreamBillingProbeMaxRetryAfter)), "429 Retry-After must defer Balance.NextProbeAt too")

		// Even if an automated wake runs 3 minutes later, neither rate nor balance fires early.
		svc.now = func() time.Time { return now.Add(3 * time.Minute) }
		_, err = svc.probeAutomatedAccount(context.Background(), acc.ID)
		require.NoError(t, err)
		require.Equal(t, int32(1), rateCalls.Load(), "rate must not fire early during 429 backoff")
		require.Equal(t, int32(0), usageCalls.Load(), "balance must also stay deferred during 429 backoff")
	})
}

func TestUpstreamBalanceBorrowedObservationNotAlignedToNewRateDeadline(t *testing.T) {
	t0 := time.Date(2026, 12, 6, 17, 0, 0, 0, time.UTC)
	t1 := t0.Add(25 * time.Minute)
	billingBody := `{"object":"sub2api.key_billing","schema_version":1,"billing_scope":"token","group_rate_multiplier":1.0,"resolved_rate_multiplier":1.0,"peak_rate_enabled":false,"effective_rate_multiplier":1.0,"observed_at":"2026-12-06T00:00:00Z"}`
	usageBody := `{"isValid":true,"mode":"unrestricted","remaining":55.0,"balance":55.0,"unit":"USD"}`

	var usageCalls atomic.Int32
	transport := &dedupProbeHTTPTransport{handler: func(req *http.Request) (int, http.Header, string) {
		if req.URL.Path == "/v1/sub2api/billing" {
			return http.StatusOK, nil, billingBody
		}
		if req.URL.Path == upstreamBalanceProbePath {
			usageCalls.Add(1)
			return http.StatusOK, nil, usageBody
		}
		return 404, nil, `{}`
	}}

	baseURL := "https://borrow-deadline.example.invalid/v1"
	accA := &Account{
		ID: 51201, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1,
		Credentials: map[string]any{"api_key": "synthetic-borrow-key", "base_url": baseURL},
		Extra:       map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
	}
	accB := &Account{
		ID: 51202, Platform: PlatformAnthropic, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1,
		Credentials: map[string]any{"api_key": "synthetic-borrow-key", "base_url": baseURL},
		Extra:       map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
	}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{accA.ID: accA, accB.ID: accB}}
	svc := newUpstreamBillingProbeTestService(repo, transport, &upstreamBillingProbeSettingRepo{})
	svc.now = func() time.Time { return t0 }

	_, err := svc.probeScheduledAccountWithIntervals(context.Background(), accA.ID, 30, 30)
	require.NoError(t, err)
	require.Equal(t, int32(1), usageCalls.Load())

	// 25 minutes later (within 30m TTL), accB runs: rate is live (RateNextProbeAt ~ t1+30m),
	// balance is borrowed from t0 (Balance.NextProbeAt ~ t0+30m = t1+5m, NOT aligned to t1+30m).
	svc.now = func() time.Time { return t1 }
	snapB, err := svc.probeScheduledAccountWithIntervals(context.Background(), accB.ID, 30, 30)
	require.NoError(t, err)
	require.Equal(t, int32(1), usageCalls.Load(), "accB should reuse accA's exact-key observation")
	require.NotNil(t, snapB.Balance)
	require.NotNil(t, snapB.Balance.NextProbeAt)
	require.NotNil(t, snapB.RateNextProbeAt)
	require.True(t, snapB.Balance.NextProbeAt.Before(t1.Add(15*time.Minute)), "borrowed balance deadline must stay anchored to donor observedAt rather than aligning to new 30m rate deadline")
	require.Equal(t, *snapB.Balance.NextProbeAt, snapB.NextProbeAt, "NextProbeAt must wake when the borrowed balance expires")
}

func TestUpstreamBillingProbeSiteGateDoesNotStarveOtherHosts(t *testing.T) {
	now := time.Date(2026, 12, 6, 17, 30, 0, 0, time.UTC)
	billingBody := `{"object":"sub2api.key_billing","schema_version":1,"billing_scope":"token","group_rate_multiplier":1.0,"resolved_rate_multiplier":1.0,"peak_rate_enabled":false,"effective_rate_multiplier":1.0,"observed_at":"2026-12-06T00:00:00Z"}`
	usageBody := `{"isValid":true,"mode":"unrestricted","remaining":10.0,"balance":10.0,"unit":"USD"}`

	hostAStarted := make(chan struct{}, 1)
	releaseHostA := make(chan struct{})
	transport := &dedupProbeHTTPTransport{handler: func(req *http.Request) (int, http.Header, string) {
		if req.URL.Hostname() == "slow-host-a.example.invalid" {
			select {
			case hostAStarted <- struct{}{}:
			default:
			}
			<-releaseHostA
		}
		if req.URL.Path == "/v1/sub2api/billing" {
			return http.StatusOK, nil, billingBody
		}
		if req.URL.Path == upstreamBalanceProbePath {
			return http.StatusOK, nil, usageBody
		}
		return 404, nil, `{}`
	}}

	accounts := map[int64]*Account{
		51301: {ID: 51301, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1, Credentials: map[string]any{"api_key": "synthetic-gate-a1", "base_url": "https://slow-host-a.example.invalid/v1"}},
		51302: {ID: 51302, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1, Credentials: map[string]any{"api_key": "synthetic-gate-a2", "base_url": "https://slow-host-a.example.invalid/v1"}},
		51303: {ID: 51303, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1, Credentials: map[string]any{"api_key": "synthetic-gate-a3", "base_url": "https://slow-host-a.example.invalid/v1"}},
		51304: {ID: 51304, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1, Credentials: map[string]any{"api_key": "synthetic-gate-a4", "base_url": "https://slow-host-a.example.invalid/v1"}},
		51305: {ID: 51305, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Concurrency: 1, Credentials: map[string]any{"api_key": "synthetic-gate-b1", "base_url": "https://fast-host-b.example.invalid/v1"}},
	}
	repo := &upstreamBillingProbeAccountRepo{accounts: accounts}
	svc := newUpstreamBillingProbeTestService(repo, transport, &upstreamBillingProbeSettingRepo{})
	svc.now = func() time.Time { return now }

	// Start 4 concurrent probes for host A (matching global probeSlots=4).
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	doneA := make(chan struct{}, 4)
	for _, id := range []int64{51301, 51302, 51303, 51304} {
		id := id
		go func() {
			_, _ = svc.ProbeAccount(ctx, id)
			doneA <- struct{}{}
		}()
	}
	<-hostAStarted
	time.Sleep(25 * time.Millisecond)

	// Host B must complete immediately without waiting for host A's queued probes.
	ctxB, cancelB := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancelB()
	snapB, err := svc.ProbeAccount(ctxB, 51305)
	require.NoError(t, err, "host B probe must not be starved by probes queued on host A's site gate")
	require.NotNil(t, snapB)
	require.Equal(t, UpstreamBillingProbeStatusOK, snapB.Status)

	close(releaseHostA)
	for range 4 {
		<-doneA
	}
}

func TestBoundedSharedBalanceCache_CapacityLRUExpiryAndRace(t *testing.T) {
	t.Run("enforces maxEntries with LRU eviction", func(t *testing.T) {
		cache := &boundedSharedBalanceCache{maxEntries: 3, maxTTL: time.Hour}
		base := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

		cache.StoreAt("k1", upstreamBalanceSharedEntry{donorAccountID: 1, observedAt: base}, base)
		cache.StoreAt("k2", upstreamBalanceSharedEntry{donorAccountID: 2, observedAt: base}, base)
		cache.StoreAt("k3", upstreamBalanceSharedEntry{donorAccountID: 3, observedAt: base}, base)
		require.Equal(t, 3, cache.Len())

		// Touch k1 so k2 becomes the least-recently-used entry.
		got, ok := cache.LoadAt("k1", base.Add(time.Minute))
		require.True(t, ok)
		require.EqualValues(t, 1, got.donorAccountID)

		// Inserting k4 must evict k2 and keep k1, k3, k4.
		cache.StoreAt("k4", upstreamBalanceSharedEntry{donorAccountID: 4, observedAt: base}, base.Add(2*time.Minute))
		require.Equal(t, 3, cache.Len())
		_, ok = cache.LoadAt("k2", base.Add(2*time.Minute))
		require.False(t, ok, "LRU key k2 must be evicted at capacity")
		_, ok = cache.LoadAt("k1", base.Add(2*time.Minute))
		require.True(t, ok, "recently touched k1 must survive eviction")
		_, ok = cache.LoadAt("k3", base.Add(2*time.Minute))
		require.True(t, ok)
		_, ok = cache.LoadAt("k4", base.Add(2*time.Minute))
		require.True(t, ok)
	})

	t.Run("expires entries by TTL and supports donor account invalidation", func(t *testing.T) {
		cache := &boundedSharedBalanceCache{maxEntries: 8, maxTTL: 10 * time.Minute}
		base := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

		cache.StoreAt("old-a", upstreamBalanceSharedEntry{donorAccountID: 10, observedAt: base}, base)
		cache.StoreAt("old-b", upstreamBalanceSharedEntry{donorAccountID: 11, observedAt: base}, base)
		cache.StoreAt("fresh-c", upstreamBalanceSharedEntry{donorAccountID: 10, observedAt: base.Add(6 * time.Minute)}, base.Add(6*time.Minute))

		// At +11m, old-a and old-b are expired while fresh-c is still valid.
		_, ok := cache.LoadAt("old-a", base.Add(11*time.Minute))
		require.False(t, ok, "expired entry must be lazily evicted on LoadAt")
		swept := cache.SweepExpired(base.Add(11 * time.Minute))
		require.Equal(t, 1, swept, "SweepExpired must reclaim remaining expired entry old-b")
		require.Equal(t, 1, cache.Len())

		// Donor invalidation clears entries donated by account 10.
		removed := cache.DeleteByDonorAccountID(10)
		require.Equal(t, 1, removed)
		require.Zero(t, cache.Len())
	})

	t.Run("UpstreamBillingProbeService.InvalidateAccountCache clears both dedup caches", func(t *testing.T) {
		now := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)
		svc := &UpstreamBillingProbeService{now: func() time.Time { return now }}
		svc.sameKeyBalanceCache.StoreAt("exact-1", upstreamBalanceSharedEntry{donorAccountID: 77, observedAt: now}, now)
		svc.sameKeyBalanceCache.StoreAt("exact-2", upstreamBalanceSharedEntry{donorAccountID: 88, observedAt: now}, now)
		svc.sharedWalletCache.StoreAt("wallet-1", upstreamBalanceSharedEntry{donorAccountID: 77, observedAt: now}, now)
		svc.sharedWalletCache.StoreAt("wallet-2", upstreamBalanceSharedEntry{donorAccountID: 88, observedAt: now}, now)

		svc.InvalidateAccountCache(77)

		require.Equal(t, 1, svc.sameKeyBalanceCache.Len())
		require.Equal(t, 1, svc.sharedWalletCache.Len())
		_, ok := svc.sameKeyBalanceCache.LoadAt("exact-1", now)
		require.False(t, ok)
		_, ok = svc.sharedWalletCache.LoadAt("wallet-1", now)
		require.False(t, ok)
		_, ok = svc.sameKeyBalanceCache.LoadAt("exact-2", now)
		require.True(t, ok)
		_, ok = svc.sharedWalletCache.LoadAt("wallet-2", now)
		require.True(t, ok)
	})

	t.Run("concurrent stress stays bounded and race-free", func(t *testing.T) {
		cache := &boundedSharedBalanceCache{maxEntries: 64, maxTTL: 5 * time.Minute}
		base := time.Date(2026, 12, 9, 10, 0, 0, 0, time.UTC)

		var wg sync.WaitGroup
		for worker := range 8 {
			worker := worker
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range 200 {
					now := base.Add(time.Duration(i) * time.Second)
					key := fmt.Sprintf("subsite:%d:key:%d", worker, i)
					cache.StoreAt(key, upstreamBalanceSharedEntry{
						donorAccountID: int64(worker*1000 + i),
						observedAt:     now,
					}, now)
					_, _ = cache.LoadAt(key, now)
					if i%17 == 0 {
						cache.DeleteByDonorAccountID(int64(worker*1000 + i))
					}
					if i%29 == 0 {
						cache.SweepExpired(now.Add(10 * time.Minute))
					}
				}
			}()
		}
		wg.Wait()
		require.LessOrEqual(t, cache.Len(), 64)
	})
}

func TestBoundedSiteGatePool_RefCountEvictionTTLAndRace(t *testing.T) {
	t.Run("caps idle gates at maxEntries and reclaims expired idle entries", func(t *testing.T) {
		now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
		svc := &UpstreamBillingProbeService{
			siteGates: boundedSiteGatePool{maxEntries: 4, idleTTL: 10 * time.Minute},
			now:       func() time.Time { return now },
		}

		for i := range 20 {
			rel, _, ok := svc.acquireSiteGate(context.Background(), fmt.Sprintf("https://rot-%d.example.invalid", i))
			require.True(t, ok)
			rel()
		}
		require.LessOrEqual(t, svc.siteGates.Len(), 4, "rotating URLs must never grow siteGates past maxEntries")

		now = now.Add(15 * time.Minute)
		swept := svc.siteGates.SweepIdle(now)
		require.Equal(t, 4, swept)
		require.Zero(t, svc.siteGates.Len(), "idle gates past idleTTL must be reclaimed")
	})

	t.Run("active burst never evicts held gate and reclaims immediately on release", func(t *testing.T) {
		now := time.Date(2026, 12, 9, 12, 0, 0, 0, time.UTC)
		svc := &UpstreamBillingProbeService{
			siteGates: boundedSiteGatePool{maxEntries: 2, idleTTL: 10 * time.Minute},
			now:       func() time.Time { return now },
		}

		// Hold 4 distinct active sites simultaneously (> maxEntries=2).
		releases := make([]func(), 0, 4)
		for i := range 4 {
			rel, _, ok := svc.acquireSiteGate(context.Background(), fmt.Sprintf("https://active-%d.example.invalid", i))
			require.True(t, ok)
			releases = append(releases, rel)
		}
		require.Equal(t, 4, svc.siteGates.Len(), "active gates must not be evicted while held")

		// Contending on active-0 must still serialize against the held gate!
		cancelCtx, cancel := context.WithTimeout(context.Background(), 30*time.Millisecond)
		defer cancel()
		_, waited, ok := svc.acquireSiteGate(cancelCtx, "https://active-0.example.invalid")
		require.False(t, ok, "contending on an active gate must block until released or canceled")
		require.True(t, waited)

		// Releasing all 4 active gates brings total retained entries back down to <= maxEntries (2).
		for _, rel := range releases {
			rel()
		}
		require.LessOrEqual(t, svc.siteGates.Len(), 2, "excess active gates must be reclaimed once idle")
	})

	t.Run("concurrent rotation and same-host contention stay serialized and race-free", func(t *testing.T) {
		svc := &UpstreamBillingProbeService{
			siteGates: boundedSiteGatePool{maxEntries: 16, idleTTL: 5 * time.Minute},
		}
		var hotActive atomic.Int32
		var hotMax atomic.Int32

		var wg sync.WaitGroup
		for worker := range 8 {
			worker := worker
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range 60 {
					var site string
					if i%3 == 0 {
						site = "https://hot-relay.example.invalid"
					} else {
						site = fmt.Sprintf("https://churn-%d-%d.example.invalid", worker, i)
					}
					rel, _, ok := svc.acquireSiteGate(context.Background(), site)
					require.True(t, ok)
					if site == "https://hot-relay.example.invalid" {
						cur := hotActive.Add(1)
						for {
							prev := hotMax.Load()
							if cur <= prev || hotMax.CompareAndSwap(prev, cur) {
								break
							}
						}
						time.Sleep(100 * time.Microsecond)
						hotActive.Add(-1)
					}
					rel()
					// Verify double-release is safe no-op.
					rel()
				}
			}()
		}
		wg.Wait()
		require.EqualValues(t, 1, hotMax.Load(), "hot site must never allow concurrent execution even under heavy site gate churn")
		require.LessOrEqual(t, svc.siteGates.Len(), 16)
	})
}

type hookUpstreamBillingProbeAccountRepo struct {
	*upstreamBillingProbeAccountRepo
	updateErr       error
	onUpdateAttempt func(account *Account)
}

func (r *hookUpstreamBillingProbeAccountRepo) UpdateUpstreamBillingProbeSnapshot(
	ctx context.Context,
	account *Account,
	snapshot *UpstreamBillingProbeSnapshot,
	rateMultiplier *float64,
) error {
	if r.onUpdateAttempt != nil {
		r.onUpdateAttempt(account)
	}
	if r.updateErr != nil {
		return r.updateErr
	}
	return r.upstreamBillingProbeAccountRepo.UpdateUpstreamBillingProbeSnapshot(ctx, account, snapshot, rateMultiplier)
}

func TestUpstreamBalanceSharedCache_PublishAfterPersistAndInvalidationGuard(t *testing.T) {
	prevStagger := upstreamSameHostProbeStaggerDelay
	upstreamSameHostProbeStaggerDelay = 0
	t.Cleanup(func() { upstreamSameHostProbeStaggerDelay = prevStagger })

	billingBody := `{"object":"sub2api.key_billing","schema_version":1,"billing_scope":"token","group_rate_multiplier":1.0,"resolved_rate_multiplier":1.0,"peak_rate_enabled":false,"effective_rate_multiplier":1.0,"observed_at":"2026-12-09T00:00:00Z"}`
	usageBody := `{"isValid":true,"mode":"unrestricted","remaining":55.0,"balance":55.0,"unit":"USD"}`

	t.Run("updateSnapshot failure does not publish donor balance into shared caches", func(t *testing.T) {
		now := time.Date(2026, 12, 9, 13, 0, 0, 0, time.UTC)
		donor := &Account{
			ID: 50901, Name: "donor-fail-persist", Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
			Status: StatusActive, Schedulable: true, Concurrency: 1,
			Credentials: map[string]any{"api_key": "synthetic-fail-persist-key", "base_url": "https://persist-guard.example.invalid/v1"},
			Extra:       map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
		}
		baseRepo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{donor.ID: donor}}
		repo := &hookUpstreamBillingProbeAccountRepo{
			upstreamBillingProbeAccountRepo: baseRepo,
			updateErr:                       errors.New("simulated snapshot persist error"),
		}
		settingsRepo := &upstreamBillingProbeSettingRepo{values: map[string]string{
			SettingKeyUpstreamBillingProbeSettings: `{"enabled":true,"interval_minutes":30,"balance_interval_minutes":30}`,
		}}
		transport := &dedupProbeHTTPTransport{handler: func(req *http.Request) (int, http.Header, string) {
			switch req.URL.Path {
			case "/v1/sub2api/billing":
				return 200, nil, billingBody
			case upstreamBalanceProbePath:
				return 200, nil, usageBody
			default:
				return 404, nil, `{}`
			}
		}}
		svc := newUpstreamBillingProbeTestService(repo, transport, settingsRepo)
		svc.now = func() time.Time { return now }

		_, err := svc.ProbeAccount(context.Background(), donor.ID)
		require.ErrorContains(t, err, "simulated snapshot persist error")
		require.Zero(t, svc.sameKeyBalanceCache.Len(), "failed snapshot persist must not publish into sameKeyBalanceCache")
		require.Zero(t, svc.sharedWalletCache.Len(), "failed snapshot persist must not publish into sharedWalletCache")
	})

	t.Run("InvalidateAccountCache during in-flight probe blocks stale cache repopulation", func(t *testing.T) {
		now := time.Date(2026, 12, 9, 13, 30, 0, 0, time.UTC)
		donor := &Account{
			ID: 50902, Name: "donor-inflight-inv", Platform: PlatformOpenAI, Type: AccountTypeAPIKey,
			Status: StatusActive, Schedulable: true, Concurrency: 1,
			Credentials: map[string]any{"api_key": "synthetic-inflight-inv-key", "base_url": "https://inflight-guard.example.invalid/v1"},
			Extra:       map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
		}
		baseRepo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{donor.ID: donor}}
		var svc *UpstreamBillingProbeService
		repo := &hookUpstreamBillingProbeAccountRepo{
			upstreamBillingProbeAccountRepo: baseRepo,
			onUpdateAttempt: func(account *Account) {
				// Simulate an account credential edit/delete invalidation landing while the probe is in flight.
				svc.InvalidateAccountCache(account.ID)
			},
		}
		settingsRepo := &upstreamBillingProbeSettingRepo{values: map[string]string{
			SettingKeyUpstreamBillingProbeSettings: `{"enabled":true,"interval_minutes":30,"balance_interval_minutes":30}`,
		}}
		transport := &dedupProbeHTTPTransport{handler: func(req *http.Request) (int, http.Header, string) {
			switch req.URL.Path {
			case "/v1/sub2api/billing":
				return 200, nil, billingBody
			case upstreamBalanceProbePath:
				return 200, nil, usageBody
			default:
				return 404, nil, `{}`
			}
		}}
		svc = newUpstreamBillingProbeTestService(repo, transport, settingsRepo)
		svc.now = func() time.Time { return now }

		snap, err := svc.ProbeAccount(context.Background(), donor.ID)
		require.NoError(t, err)
		require.NotNil(t, snap)
		require.Zero(t, svc.sameKeyBalanceCache.Len(), "in-flight invalidation must stop probe from repopulating sameKeyBalanceCache")
		require.Zero(t, svc.sharedWalletCache.Len(), "in-flight invalidation must stop probe from repopulating sharedWalletCache")

		// A fresh subsequent probe without invalidation publishes normally.
		repo.onUpdateAttempt = nil
		now = now.Add(35 * time.Minute)
		_, err = svc.ProbeAccount(context.Background(), donor.ID)
		require.NoError(t, err)
		require.Equal(t, 1, svc.sameKeyBalanceCache.Len(), "subsequent probe after invalidation must publish normally")
	})

	t.Run("boundedAccountInvalidationTracker enforces capacity with conservative watermark and stays race-free", func(t *testing.T) {
		tracker := &boundedAccountInvalidationTracker{maxEntries: 2}
		start0 := tracker.SnapshotSeq()
		tracker.Record(101)
		tracker.Record(102)
		startBeforeEvict := tracker.SnapshotSeq()
		// Account 103 evicts 101 -> evictedWatermark advances to 101's seq (> start0, < startBeforeEvict).
		tracker.Record(103)

		require.True(t, tracker.InvalidatedSince(101, start0), "evicted account invalidated after start0 must stay conservative")
		require.False(t, tracker.InvalidatedSince(999, startBeforeEvict), "unrelated account started after evictedWatermark must not false-positive")
		require.True(t, tracker.InvalidatedSince(103, startBeforeEvict))

		var wg sync.WaitGroup
		for worker := range 8 {
			worker := worker
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range 200 {
					seq := tracker.SnapshotSeq()
					id := int64(worker*100 + i%15 + 1)
					tracker.Record(id)
					_ = tracker.InvalidatedSince(id, seq)
				}
			}()
		}
		wg.Wait()
	})
}

func TestBoundedNewAPIBalanceAndStatusCaches_BoundsPacingTTLAndRace(t *testing.T) {
	t.Run("boundedNewAPIBalanceCache preserves active reads and enforces maxEntries cap by evicting oldest idle entries", func(t *testing.T) {
		base := time.Date(2026, 12, 9, 14, 0, 0, 0, time.UTC)
		cache := &boundedNewAPIBalanceCache{maxEntries: 2, idleTTL: 10 * time.Minute}

		// 1. Site A has an active in-flight ref; Site B has an unexpired pacing deadline; Site C arrives.
		itemA := cache.checkout("https://site-a.example.invalid", base)
		itemB := cache.checkout("https://site-b.example.invalid", base)
		cache.checkin(itemB, base.Add(2*time.Minute), base)

		itemC := cache.checkout("https://site-c.example.invalid", base.Add(10*time.Second))
		cache.checkin(itemC, base.Add(2*time.Minute), base.Add(10*time.Second))

		// P1-V06: Active in-flight entry A (refs=1) MUST be preserved, while pass-2 eviction
		// evicts the oldest idle entry (B) even with an unexpired pacing deadline to enforce maxEntries.
		require.Equal(t, 2, cache.Len())
		_, okA := cache.Load("https://site-a.example.invalid")
		_, okB := cache.Load("https://site-b.example.invalid")
		_, okC := cache.Load("https://site-c.example.invalid")
		require.True(t, okA, "in-flight entry must not be evicted")
		require.False(t, okB, "oldest idle entry must be evicted when over maxEntries even with future pacing deadline")
		require.True(t, okC, "newest entry must remain cached")

		// Release A with an already-elapsed deadline, advance past +2m pacing deadline -> new checkout stays bounded at maxEntries.
		cache.checkin(itemA, base.Add(30*time.Second), base.Add(3*time.Minute))
		itemD := cache.checkout("https://site-d.example.invalid", base.Add(3*time.Minute))
		cache.checkin(itemD, base.Add(4*time.Minute), base.Add(3*time.Minute))
		require.LessOrEqual(t, cache.Len(), 2, "cache must remain bounded at maxEntries")

		// Advance past idleTTL -> SweepExpired physically removes remaining idle entries.
		removed := cache.SweepExpired(base.Add(20 * time.Minute))
		require.Equal(t, 2, removed)
		require.Zero(t, cache.Len())
	})

	t.Run("boundedNewAPIStatusCache enforces maxEntries LRU and physically cleans expired entries", func(t *testing.T) {
		base := time.Date(2026, 12, 9, 14, 0, 0, 0, time.UTC)
		cache := &boundedNewAPIStatusCache{maxEntries: 2}

		var k1, k2, k3 [32]byte
		k1[0], k2[0], k3[0] = 1, 2, 3

		cache.StoreAt(k1, upstreamNewAPIStatusCacheEntry{
			result:    upstreamBillingProbeHTTPResult{statusCode: 200, body: []byte("ok-1")},
			expiresAt: base.Add(upstreamNewAPIStatusSuccessTTL),
		}, base)
		cache.StoreAt(k2, upstreamNewAPIStatusCacheEntry{
			result:    upstreamBillingProbeHTTPResult{statusCode: 500},
			expiresAt: base.Add(upstreamNewAPIStatusFailureTTL),
		}, base)
		// Touch k1 so k2 is LRU.
		got, ok := cache.LoadAt(k1, base.Add(time.Minute))
		require.True(t, ok)
		require.Equal(t, 200, got.statusCode)

		// Inserting k3 evicts LRU k2.
		cache.StoreAt(k3, upstreamNewAPIStatusCacheEntry{
			result:    upstreamBillingProbeHTTPResult{statusCode: 502},
			expiresAt: base.Add(upstreamNewAPIStatusFailureTTL),
		}, base.Add(time.Minute))
		require.Equal(t, 2, cache.Len())
		_, ok = cache.LoadAt(k2, base.Add(time.Minute))
		require.False(t, ok, "LRU k2 must be evicted at capacity")

		// At +6m, k3 (5m failure TTL) expires and is physically removed on LoadAt; k1 (24h success TTL) stays.
		_, ok = cache.LoadAt(k3, base.Add(6*time.Minute))
		require.False(t, ok, "expired status entry must miss and be physically deleted")
		require.Equal(t, 1, cache.Len())

		// At +25h, k1 expires and SweepExpired physically removes it.
		swept := cache.SweepExpired(base.Add(25 * time.Hour))
		require.Equal(t, 1, swept)
		require.Zero(t, cache.Len())
	})

	t.Run("sweepDedupCaches and InvalidateAccountCache sweep balanceCache and statusCache under -race", func(t *testing.T) {
		now := time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC)
		svc := &UpstreamBillingProbeService{
			balanceCache: boundedNewAPIBalanceCache{maxEntries: 16, idleTTL: 5 * time.Minute},
			statusCache:  boundedNewAPIStatusCache{maxEntries: 16},
			now:          func() time.Time { return now },
		}

		var wg sync.WaitGroup
		for worker := range 8 {
			worker := worker
			wg.Add(1)
			go func() {
				defer wg.Done()
				for i := range 100 {
					site := fmt.Sprintf("https://rot-newapi-%d-%d.example.invalid", worker, i%25)
					tNow := now.Add(time.Duration(i) * time.Second)
					item := svc.balanceCache.checkout(site, tNow)
					svc.balanceCache.checkin(item, tNow.Add(time.Second), tNow)

					var statusKey [32]byte
					statusKey[0] = byte(worker)
					statusKey[1] = byte(i % 25)
					svc.statusCache.StoreAt(statusKey, upstreamNewAPIStatusCacheEntry{
						result:    upstreamBillingProbeHTTPResult{statusCode: 200},
						expiresAt: tNow.Add(time.Minute),
					}, tNow)
					_, _ = svc.statusCache.LoadAt(statusKey, tNow)
					if i%19 == 0 {
						svc.InvalidateAccountCache(int64(worker + 1))
					}
				}
			}()
		}
		wg.Wait()

		require.LessOrEqual(t, svc.statusCache.Len(), 16)
		// After advancing past idleTTL and failure/success TTLs, sweep reclaims all entries.
		svc.sweepDedupCaches(now.Add(2 * time.Hour))
		require.Zero(t, svc.balanceCache.Len())
		require.Zero(t, svc.statusCache.Len())
	})
}
