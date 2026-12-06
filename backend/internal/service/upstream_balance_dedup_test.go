package service

import (
	"context"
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
				// keyA: remaining $3.80, used $1.20, granted $5.00
				return 200, nil, fmt.Sprintf(
					`{"code":true,"data":{"object":"token_usage","name":"token-a","total_available":1900000,"total_used":600000,"total_granted":2500000,"unlimited_quota":false,"user_quota":{"total_available":%.0f,"total_used":1000000}}}`,
					walletQuotaUnits,
				)
			}
			// keyB: remaining $0.50, used $4.50, granted $5.00
			return 200, nil, fmt.Sprintf(
				`{"code":true,"data":{"object":"token_usage","name":"token-b","total_available":250000,"total_used":2250000,"total_granted":2500000,"unlimited_quota":false,"user_quota":{"total_available":%.0f,"total_used":1000000}}}`,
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

	// Shared wallet must be queried ONLY ONCE across both proven keys!
	require.Equal(t, int32(3), transport.newAPICalls.Load(), "second proven key in the same wallet must reuse donor wallet_balance without hitting upstream")

	snapA := decodeUpstreamBillingProbeSnapshot(repo.accounts[keyA.ID].Extra)
	snapB := decodeUpstreamBillingProbeSnapshot(repo.accounts[keyB.ID].Extra)
	require.NotNil(t, snapA.Balance)
	require.NotNil(t, snapB.Balance)
	require.Equal(t, 18.0, snapA.Balance.Data["wallet_balance"])
	require.Equal(t, 18.0, snapB.Balance.Data["wallet_balance"])

	// Per-key stats MUST NOT be mixed!
	require.Equal(t, 1.2, snapA.Balance.Data["quota_used"])
	require.Equal(t, 3.8, snapA.Balance.Data["remaining"])
	require.Equal(t, "token-a", snapA.Balance.Data["plan_name"])

	require.Equal(t, 4.5, snapB.Balance.Data["quota_used"], "keyB must keep its own token quota_used")
	require.Equal(t, 0.5, snapB.Balance.Data["remaining"], "keyB must keep its own token remaining")
	require.Equal(t, "token-b", snapB.Balance.Data["plan_name"], "keyB must keep its own token name")

	// keyB MUST keep its own wallet_route_identity proof so future checks still pass!
	require.NotEqual(t, snapA.Balance.Data["wallet_route_identity"], snapB.Balance.Data["wallet_route_identity"])
	require.Equal(t, opsBalanceWalletIdentity(repo.accounts[keyA.ID]), opsBalanceWalletIdentity(repo.accounts[keyB.ID]))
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
