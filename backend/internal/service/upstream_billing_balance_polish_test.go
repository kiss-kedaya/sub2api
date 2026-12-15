//go:build unit

package service

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/accounttimer"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/stretchr/testify/require"
)

func TestUpstreamBalanceSustainedFailuresSurfaceStatusAndBackOff(t *testing.T) {
	fastUpstreamBalanceRetryBackoff(t)
	baseNow := time.Date(2026, time.December, 15, 10, 0, 0, 0, time.UTC)
	receivedAt := baseNow.Add(-20 * time.Minute)
	freshUntil := baseNow.Add(40 * time.Minute)

	account := &Account{
		ID:          90101,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		Concurrency: 1,
		Credentials: map[string]any{"api_key": "synthetic-key", "base_url": "https://relay.example.invalid/v1"},
		Extra: map[string]any{
			UpstreamBillingProbeEnabledExtraKey: true,
			UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{
				Status:       UpstreamBillingProbeStatusOK,
				UpstreamKind: UpstreamKindSub2API,
				ReceivedAt:   &receivedAt,
				FreshUntil:   &freshUntil,
				Balance: &UpstreamBalanceSnapshot{
					Status:     UpstreamBillingProbeStatusOK,
					ReceivedAt: &receivedAt,
					FreshUntil: &freshUntil,
					Source:     UpstreamBalanceSourceSub2APIUsage,
					Data:       map[string]any{"is_valid": true, "remaining": 18.5, "wallet_balance": 18.5, "unit": "USD"},
				},
			},
		},
	}

	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{account.ID: account}}
	upstream := &httpUpstreamRecorder{
		resp: upstreamBalanceProbeJSONResponse(http.StatusBadGateway, `{"error":"gateway down"}`),
	}
	svc := newUpstreamBillingProbeTestService(repo, upstream, &upstreamBillingProbeSettingRepo{})
	now := baseNow
	svc.now = func() time.Time { return now }

	// Round 1 & 2: transient retries keep balance status="ok" with last_error & retry_count.
	for round := 1; round <= 2; round++ {
		upstream.responses = []*http.Response{
			upstreamBalanceProbeJSONResponse(http.StatusOK, upstreamBalanceRetryBillingBody),
		}
		snap, err := svc.probeScheduledAccount(context.Background(), account.ID, 30)
		require.NoError(t, err)
		require.NotNil(t, snap.Balance)
		require.Equal(t, UpstreamBillingProbeStatusOK, snap.Balance.Status, "round %d stays ok during transient retries", round)
		require.Equal(t, round, snap.Balance.RetryCount)
		require.Equal(t, "http_error", snap.Balance.LastError)
		require.Equal(t, 18.5, snap.Balance.Data["remaining"])
		// Transient failed-retry snapshot must NEVER be treated as a fresh alert/auto-pause sample.
		_, _, ok := extractUpstreamBalanceAlertSample(account, snap, now)
		require.False(t, ok, "round %d with last_error/retry_count must not trigger balance alert or auto-pause", round)
		now = snap.NextProbeAt.Add(time.Second)
	}

	// Round 3: sustained failure transitions balance status to "failed" while retaining last value.
	upstream.responses = []*http.Response{
		upstreamBalanceProbeJSONResponse(http.StatusOK, upstreamBalanceRetryBillingBody),
	}
	snap3, err := svc.probeScheduledAccount(context.Background(), account.ID, 30)
	require.NoError(t, err)
	require.Equal(t, UpstreamBillingProbeStatusFailed, snap3.Balance.Status)
	require.Equal(t, 3, snap3.Balance.RetryCount)
	require.Equal(t, "http_error", snap3.Balance.LastError)
	require.Equal(t, 18.5, snap3.Balance.Data["remaining"])
	require.Equal(t, receivedAt, *snap3.Balance.ReceivedAt)

	// Round 4: inter-round backoff escalates to 1m (no longer stuck at 9s forever).
	now = snap3.NextProbeAt.Add(time.Second)
	upstream.responses = []*http.Response{
		upstreamBalanceProbeJSONResponse(http.StatusOK, upstreamBalanceRetryBillingBody),
	}
	snap4, err := svc.probeScheduledAccount(context.Background(), account.ID, 30)
	require.NoError(t, err)
	require.Equal(t, UpstreamBillingProbeStatusFailed, snap4.Balance.Status)
	require.Equal(t, 4, snap4.Balance.RetryCount)
	require.Equal(t, now.Add(time.Minute), snap4.NextProbeAt)

	// Manual refresh stays "failed" when still failing, but resets next scheduled backoff.
	now = now.Add(5 * time.Second)
	upstream.responses = []*http.Response{
		upstreamBalanceProbeJSONResponse(http.StatusOK, upstreamBalanceRetryBillingBody),
	}
	manualSnap, err := svc.ProbeAccount(context.Background(), account.ID)
	require.NoError(t, err)
	require.Equal(t, UpstreamBillingProbeStatusFailed, manualSnap.Balance.Status)
	require.True(t, manualSnap.NextProbeAt.Before(now.Add(time.Minute)), "manual retry resets sustained backoff")
}

func TestUpstreamBillingRateAuthFailureBackoffAndErrorCode(t *testing.T) {
	now := time.Date(2026, time.December, 15, 11, 0, 0, 0, time.UTC)
	for _, tc := range []struct {
		status    int
		errorCode string
	}{
		{http.StatusUnauthorized, "invalid_key"},
		{http.StatusForbidden, "ip_forbidden"},
	} {
		t.Run(tc.errorCode, func(t *testing.T) {
			account := &Account{
				ID:          90201,
				Platform:    PlatformOpenAI,
				Type:        AccountTypeAPIKey,
				Status:      StatusActive,
				Concurrency: 1,
				Credentials: map[string]any{"api_key": "synthetic-key", "base_url": "https://relay.example.invalid/v1"},
				Extra: map[string]any{
					UpstreamBillingProbeEnabledExtraKey: true,
					UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{
						Status:       UpstreamBillingProbeStatusOK,
						UpstreamKind: UpstreamKindSub2API,
					},
				},
			}
			repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{account.ID: account}}
			upstream := &httpUpstreamRecorder{resp: upstreamBalanceProbeJSONResponse(tc.status, `{"error":"denied"}`)}
			svc := newUpstreamBillingProbeTestService(repo, upstream, &upstreamBillingProbeSettingRepo{})
			cur := now
			svc.now = func() time.Time { return cur }

			// Automated 401/403 must escalate: ~30m -> 2h -> 6h -> 24h.
			minDelays := []time.Duration{25 * time.Minute, 2 * time.Hour, 6 * time.Hour, 24 * time.Hour}
			for i, wantMin := range minDelays {
				snap, err := svc.probeScheduledAccount(context.Background(), account.ID, 30)
				require.NoError(t, err)
				require.NotNil(t, snap)
				require.Equal(t, UpstreamBillingProbeStatusFailed, snap.Status)
				require.Equal(t, "http_error", snap.LastError, "last_error stays backward-compatible")
				require.Equal(t, tc.errorCode, snap.ErrorCode)
				require.NotNil(t, snap.Balance)
				require.Equal(t, tc.errorCode, snap.Balance.LastError)
				require.False(t, snap.NextProbeAt.Before(cur.Add(wantMin)), "attempt %d expected delay >= %v, got %v", i+1, wantMin, snap.NextProbeAt.Sub(cur))
				cur = snap.NextProbeAt.Add(time.Second)
			}

			// Manual refresh resets backoff to base ~30m interval.
			manualSnap, err := svc.ProbeAccount(context.Background(), account.ID)
			require.NoError(t, err)
			require.Equal(t, tc.errorCode, manualSnap.ErrorCode)
			require.True(t, manualSnap.NextProbeAt.Before(cur.Add(40*time.Minute)))
		})
	}
}

func TestUpstreamBillingRateTransportFailureUpdatesRetainedBalanceAttempt(t *testing.T) {
	baseNow := time.Date(2026, time.December, 15, 12, 0, 0, 0, time.UTC)
	oldTime := baseNow.Add(-72 * time.Hour)
	oldFresh := oldTime.Add(time.Hour)

	for _, tc := range []struct {
		name     string
		err      error
		wantCode string
	}{
		{name: "timeout", err: context.DeadlineExceeded, wantCode: "timeout"},
		{name: "ssrf_blocked", err: fmt.Errorf("dial: %w", urlvalidator.ErrOutboundTargetNotAllowed), wantCode: "blocked_host"},
		{name: "dns_lookup_failure_stays_request_failed", err: fmt.Errorf("%w: %w", urlvalidator.ErrOutboundTargetNotAllowed, urlvalidator.ErrOutboundDNSLookupFailed), wantCode: "request_failed"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := &Account{
				ID:          90301,
				Platform:    PlatformOpenAI,
				Type:        AccountTypeAPIKey,
				Status:      StatusActive,
				Concurrency: 1,
				Credentials: map[string]any{"api_key": "synthetic-key", "base_url": "https://relay.example.invalid/v1"},
				Extra: map[string]any{
					UpstreamBillingProbeEnabledExtraKey: true,
					UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{
						Status:       UpstreamBillingProbeStatusOK,
						UpstreamKind: UpstreamKindSub2API,
						ReceivedAt:   &oldTime,
						FreshUntil:   &oldFresh,
						Balance: &UpstreamBalanceSnapshot{
							Status:        UpstreamBillingProbeStatusOK,
							ReceivedAt:    &oldTime,
							FreshUntil:    &oldFresh,
							LastAttemptAt: oldTime,
							RetryCount:    2,
							Source:        UpstreamBalanceSourceSub2APIUsage,
							Data:          map[string]any{"is_valid": true, "remaining": 42.0, "unit": "USD"},
						},
					},
				},
			}
			repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{account.ID: account}}
			upstream := &httpUpstreamRecorder{err: tc.err}
			svc := newUpstreamBillingProbeTestService(repo, upstream, &upstreamBillingProbeSettingRepo{})
			svc.now = func() time.Time { return baseNow }

			snap, err := svc.ProbeAccount(context.Background(), account.ID)
			require.NoError(t, err)
			require.Len(t, upstream.requests, 1, "transport error must not issue a second balance request")
			require.Equal(t, tc.wantCode, snap.LastError)
			require.Equal(t, tc.wantCode, snap.ErrorCode)
			require.NotNil(t, snap.Balance)
			require.Equal(t, UpstreamBillingProbeStatusFailed, snap.Balance.Status, "3rd failure surfaces failed status")
			require.Equal(t, tc.wantCode, snap.Balance.LastError)
			require.Equal(t, baseNow, snap.Balance.LastAttemptAt)
			require.Equal(t, 3, snap.Balance.RetryCount)
			require.Equal(t, 42.0, snap.Balance.Data["remaining"])
			require.Equal(t, oldTime, *snap.Balance.ReceivedAt)
			require.NotNil(t, snap.Balance.NextProbeAt)
			require.Equal(t, snap.NextProbeAt, *snap.Balance.NextProbeAt)
		})
	}
}

func TestUpstreamProbeSingleflightIsolatesCallerCancellation(t *testing.T) {
	account := &Account{
		ID:          90401,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Concurrency: 1,
		Credentials: map[string]any{"api_key": "synthetic-key", "base_url": "https://relay.example.invalid/v1"},
		Extra:       map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
	}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{account.ID: account}}
	entered := make(chan struct{})
	release := make(chan struct{})
	var enteredOnce sync.Once
	var calls atomic.Int32
	upstream := &upstreamBillingProbeHTTPStub{
		beforeResponse: func() {
			calls.Add(1)
			enteredOnce.Do(func() { close(entered) })
			<-release
		},
	}
	svc := newUpstreamBillingProbeTestService(repo, upstream, &upstreamBillingProbeSettingRepo{})

	ctxA, cancelA := context.WithCancel(context.Background())
	errChA := make(chan error, 1)
	go func() {
		_, err := svc.ProbeAccount(ctxA, account.ID)
		errChA <- err
	}()
	<-entered

	type resultB struct {
		snap *UpstreamBillingProbeSnapshot
		err  error
	}
	resChB := make(chan resultB, 1)
	go func() {
		snap, err := svc.ProbeAccount(context.Background(), account.ID)
		resChB <- resultB{snap: snap, err: err}
	}()
	time.Sleep(20 * time.Millisecond)

	// Cancel caller A while caller B is sharing the flight.
	cancelA()
	require.ErrorIs(t, <-errChA, context.Canceled)

	// Release upstream response; caller B must still succeed on the single shared call.
	close(release)
	resB := <-resChB
	require.NoError(t, resB.err)
	require.NotNil(t, resB.snap)
	require.Equal(t, UpstreamBillingProbeStatusOK, resB.snap.Status)
	require.Equal(t, int32(1), calls.Load())
}

func TestUpstreamNewAPI302LoginRedirectClassifiedAsUnsupported(t *testing.T) {
	now := time.Date(2026, time.December, 15, 13, 0, 0, 0, time.UTC)
	account := &Account{
		ID:          90501,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Concurrency: 1,
		Credentials: map[string]any{"api_key": "synthetic-key", "base_url": "https://newapi-login.example.invalid/v1"},
		Extra: map[string]any{
			UpstreamBillingProbeEnabledExtraKey: true,
			UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{
				Status:       UpstreamBillingProbeStatusUnsupported,
				UpstreamKind: UpstreamKindNewAPI,
			},
		},
	}
	upstream := &upstreamKindRouteStub{
		routes: map[string]upstreamKindRoute{
			upstreamNewAPIUsagePath: {status: http.StatusFound, body: ``},
		},
		headers: map[string]http.Header{
			upstreamNewAPIUsagePath: {"Location": []string{"/login"}},
		},
	}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{account.ID: account}}
	svc := newUpstreamBillingProbeTestService(repo, upstream, &upstreamBillingProbeSettingRepo{})
	svc.now = func() time.Time { return now }

	snap, err := svc.probeScheduledAccount(context.Background(), account.ID, 30)
	require.NoError(t, err)
	require.NotNil(t, snap.Balance)
	require.Equal(t, UpstreamBillingProbeStatusUnsupported, snap.Balance.Status)
	require.Equal(t, "unsupported", snap.Balance.LastError)
	require.Equal(t, now.Add(upstreamBillingProbeUnsupportedRetryInterval), snap.NextProbeAt)
}

func TestUpstreamNewAPICacheIdentityIsolatesSubsites(t *testing.T) {
	subA := int64(101)
	subB := int64(202)
	target := upstreamBillingProbeTarget{apiKey: "synthetic-shared-key"}
	base := "https://relay.example.invalid/v1"

	mainAcc := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": target.apiKey, "base_url": base}}
	subAccA := &Account{ID: 2, SubsiteID: &subA, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": target.apiKey, "base_url": base}}
	subAccB := &Account{ID: 3, SubsiteID: &subB, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Credentials: map[string]any{"api_key": target.apiKey, "base_url": base}}

	idMain := upstreamNewAPIResponseIdentity(mainAcc, target, base, false)
	idSubA := upstreamNewAPIResponseIdentity(subAccA, target, base, false)
	idSubB := upstreamNewAPIResponseIdentity(subAccB, target, base, false)

	// Main-site identity must preserve the legacy hash (without a "subsite" key)
	// so rolling deploys keep matching persisted main-site wallet_route_identity.
	legacyIdentity := upstreamBillingProbeIdentity(mainAcc)
	legacyHeaders := make(http.Header)
	legacyHeaders.Set("Accept", "application/json")
	legacyHeaders.Set("Authorization", "Bearer "+target.apiKey)
	legacyIdentity["effective_headers"] = legacyHeaders
	legacyIdentity["effective_proxy"] = target.proxyURL
	legacyIdentity["effective_base"] = base
	legacyRaw, err := json.Marshal(legacyIdentity)
	require.NoError(t, err)
	require.Equal(t, sha256.Sum256(legacyRaw), idMain, "main-site identity must match legacy hash")

	require.NotEqual(t, idMain, idSubA)
	require.NotEqual(t, idSubA, idSubB)
	require.NotEqual(t, idMain, idSubB)
}

func TestSetAccountProbeSettingsDisablingClearsBalancePause(t *testing.T) {
	acc := &Account{
		ID:          90601,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: false,
		UpdatedAt:   time.Date(2026, time.December, 15, 10, 0, 0, 0, time.UTC),
		Extra: map[string]any{
			UpstreamBillingProbeEnabledExtraKey: true,
			UpstreamBalanceAlertExtraKey: map[string]any{
				"enabled":              false,
				"auto_pause_enabled":   true,
				"auto_pause_threshold": 5.0,
			},
			UpstreamBalancePauseExtraKey: map[string]any{
				"reason":    UpstreamBalancePauseReasonLowBalance,
				"balance":   1.0,
				"threshold": 5.0,
			},
		},
	}
	repo := &stubSetProbeSettingsPauseRepo{stubBalanceAutoPauseAccountRepo: stubBalanceAutoPauseAccountRepo{account: acc}}
	svc := NewUpstreamBillingProbeService(repo, nil, nil)

	require.NoError(t, svc.SetAccountProbeSettings(context.Background(), acc.ID, false, nil))
	require.Equal(t, false, acc.Extra[UpstreamBillingProbeEnabledExtraKey])
	require.Equal(t, false, acc.Extra[UpstreamBillingRateSyncEnabledExtraKey])
	require.Len(t, repo.clearCalls, 1)
	require.True(t, repo.clearCalls[0])
	require.True(t, acc.Schedulable)
	require.False(t, accounttimer.HasBalancePause(acc.Extra))
}

type stubSetProbeSettingsPauseRepo struct {
	stubBalanceAutoPauseAccountRepo
}

func (r *stubSetProbeSettingsPauseRepo) UpdateExtra(_ context.Context, id int64, updates map[string]any) error {
	if r.account == nil || r.account.ID != id {
		return ErrAccountNotFound
	}
	if r.account.Extra == nil {
		r.account.Extra = map[string]any{}
	}
	for k, v := range updates {
		r.account.Extra[k] = v
	}
	return nil
}

func TestBuildUpstreamBillingRateSnapshotItemsIncludesPauseMarkers(t *testing.T) {
	items := BuildUpstreamBillingRateSnapshotItems([]Account{
		{
			ID:          10,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Schedulable: false,
			Extra: map[string]any{
				UpstreamBalancePauseExtraKey: map[string]any{
					"reason":    UpstreamBalancePauseReasonLowBalance,
					"balance":   0.5,
					"threshold": 2.0,
					"unit":      "USD",
				},
				UpstreamRateGuardPauseExtraKey: map[string]any{
					"reason":        UpstreamRateGuardReasonSellingPrice,
					"upstream_rate": 1.5,
					"threshold":     1.0,
				},
			},
		},
		{
			ID:          11,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeOAuth,
			Schedulable: true,
			Extra: map[string]any{
				UpstreamBalancePauseExtraKey: map[string]any{"reason": UpstreamBalancePauseReasonLowBalance},
			},
		},
		{
			ID:          12,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Schedulable: true,
		},
	})
	require.Len(t, items, 3)
	require.NotNil(t, items[0].Schedulable)
	require.False(t, *items[0].Schedulable)
	require.NotNil(t, items[0].BalancePause)
	require.Equal(t, UpstreamBalancePauseReasonLowBalance, items[0].BalancePause.Reason)
	require.NotNil(t, items[0].RateGuardPause)
	require.Equal(t, UpstreamRateGuardReasonSellingPrice, items[0].RateGuardPause.Reason)
	require.NotNil(t, items[1].Schedulable)
	require.True(t, *items[1].Schedulable)
	require.Nil(t, items[1].BalancePause)
	require.Nil(t, items[1].RateGuardPause)
	require.NotNil(t, items[2].Schedulable)
	require.True(t, *items[2].Schedulable)

	raw, err := json.Marshal(items)
	require.NoError(t, err)
	// Explicit "schedulable":false must not be dropped by omitempty so polling
	// synchronizes both auto-pause and recovery transitions.
	require.Contains(t, string(raw), `"account_id":10,"schedulable":false`)
	require.Contains(t, string(raw), `"account_id":12,"schedulable":true`)
}

func TestInferUpstreamBalanceScope(t *testing.T) {
	// Sub2API mirrored wallet (136/136 production wallet accounts) -> "wallet".
	require.Equal(t, UpstreamBalanceScopeWallet, inferUpstreamBalanceScope(map[string]any{
		"mode": "unrestricted", "remaining": 4780.34, "wallet_balance": 4780.34, "unit": "USD",
	}))
	// Distinct key remaining & wallet balance -> "key_and_wallet".
	require.Equal(t, UpstreamBalanceScopeKeyAndWallet, inferUpstreamBalanceScope(map[string]any{
		"mode": "quota_limited", "remaining": 50.0, "quota_limit": 100.0, "wallet_balance": 4780.34, "unit": "USD",
	}))
	// New API unlimited key + finite account wallet -> "wallet".
	newAPIUnlimitedWallet, err := parseUpstreamNewAPIUsageResponse([]byte(`{"code":true,"data":{"object":"token_usage","total_used":500000,"unlimited_quota":true,"user_quota":{"total_available":2500000,"total_used":500000}}}`), 500000)
	require.NoError(t, err)
	require.Equal(t, UpstreamBalanceScopeWallet, newAPIUnlimitedWallet["balance_scope"])
	// New API limited key + finite wallet -> "key_and_wallet".
	newAPIBoth, err := parseUpstreamNewAPIUsageResponse([]byte(`{"code":true,"data":{"object":"token_usage","total_available":1000000,"total_used":500000,"total_granted":1500000,"unlimited_quota":false,"user_quota":{"total_available":2500000,"total_used":500000}}}`), 500000)
	require.NoError(t, err)
	require.Equal(t, UpstreamBalanceScopeKeyAndWallet, newAPIBoth["balance_scope"])
	// New API limited key without wallet -> "key_quota".
	newAPIKeyOnly, err := parseUpstreamNewAPIUsageResponse([]byte(`{"code":true,"data":{"object":"token_usage","total_available":1000000,"total_used":0,"total_granted":1000000,"unlimited_quota":false}}`), 500000)
	require.NoError(t, err)
	require.Equal(t, UpstreamBalanceScopeKeyQuota, newAPIKeyOnly["balance_scope"])
}

type recordingCNPushNotifier struct {
	mu    sync.Mutex
	calls int
}

func (n *recordingCNPushNotifier) PushToAdmins(_ context.Context, _, _, _ string) error {
	n.mu.Lock()
	n.calls++
	n.mu.Unlock()
	return nil
}

func (n *recordingCNPushNotifier) PushToUser(_ context.Context, _ int64, _, _, _ string) error {
	return nil
}

func TestCNProviderBalanceCheckPushAdminsIsolatesSubsiteAccounts(t *testing.T) {
	notifier := &recordingCNPushNotifier{}
	svc := &CNProviderBalanceCheckService{cfg: &config.Config{}}
	svc.SetPushNotifier(notifier)

	subID := int64(42)
	subAcc := &Account{ID: 1, Platform: PlatformDeepseek, SubsiteID: &subID}
	mainAcc := &Account{ID: 2, Platform: PlatformDeepseek}
	res := &CNProviderBalanceResult{Success: true, Available: true, Balance: 1.0, Currency: "CNY"}

	svc.pushAdmins(subAcc, res, 5.0)
	require.Equal(t, 0, notifier.calls, "subsite self-operated account must never trigger main-site admin push")

	svc.pushAdmins(mainAcc, res, 5.0)
	require.Equal(t, 1, notifier.calls)
}

func TestUpstreamBillingRateTransportFailurePreservesUnsupportedBalance(t *testing.T) {
	baseNow := time.Date(2026, time.December, 15, 14, 0, 0, 0, time.UTC)
	account := &Account{
		ID:          90701,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Concurrency: 1,
		Credentials: map[string]any{"api_key": "synthetic-key", "base_url": "https://custom.example.invalid/v1"},
		Extra: map[string]any{
			UpstreamBillingProbeEnabledExtraKey: true,
			UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{
				Status:       UpstreamBillingProbeStatusUnsupported,
				UpstreamKind: UpstreamKindCustom,
				Balance: &UpstreamBalanceSnapshot{
					Status:        UpstreamBillingProbeStatusUnsupported,
					LastAttemptAt: baseNow.Add(-time.Hour),
					LastError:     "unsupported",
				},
			},
		},
	}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{account.ID: account}}
	upstream := &httpUpstreamRecorder{err: context.DeadlineExceeded}
	svc := newUpstreamBillingProbeTestService(repo, upstream, &upstreamBillingProbeSettingRepo{})
	svc.now = func() time.Time { return baseNow }

	snap, err := svc.ProbeAccount(context.Background(), account.ID)
	require.NoError(t, err)
	require.NotNil(t, snap.Balance)
	require.Equal(t, UpstreamBillingProbeStatusUnsupported, snap.Balance.Status)
	require.Equal(t, "unsupported", snap.Balance.LastError)
	require.Zero(t, snap.Balance.RetryCount)
}

func TestUpstreamBalanceDueSyncPreventsHeadOfLineStarvation(t *testing.T) {
	now := time.Date(2026, time.December, 15, 15, 0, 0, 0, time.UTC)

	t.Run("not_due_yet_matches_sql_balance_next_probe_at", func(t *testing.T) {
		future := now.Add(20 * time.Minute)
		past := now.Add(-time.Minute)
		sentinel := time.Date(9999, time.December, 31, 0, 0, 0, 0, time.UTC)

		require.False(t, upstreamBillingProbeNotDueYet(&UpstreamBillingProbeSnapshot{
			Status:      UpstreamBillingProbeStatusOK,
			NextProbeAt: future,
			Balance:     &UpstreamBalanceSnapshot{Status: UpstreamBillingProbeStatusOK, NextProbeAt: &past},
		}, now), "overdue balance.next_probe_at must be due even when top-level next_probe_at is future")

		require.False(t, upstreamBillingProbeNotDueYet(&UpstreamBillingProbeSnapshot{
			Status:      UpstreamBillingProbeStatusOK,
			NextProbeAt: future,
			Balance:     &UpstreamBalanceSnapshot{Status: UpstreamBillingProbeStatusOK, NextProbeAt: &sentinel},
		}, now), "legacy 9999 balance.next_probe_at sentinel must be immediately due")

		require.True(t, upstreamBillingProbeNotDueYet(&UpstreamBillingProbeSnapshot{
			Status:      UpstreamBillingProbeStatusFailed,
			NextProbeAt: future,
			Balance:     &UpstreamBalanceSnapshot{Status: UpstreamBillingProbeStatusFailed, NextProbeAt: nil},
		}, now), "nil balance.next_probe_at defers to future top-level next_probe_at")
	})

	t.Run("defer_newapi_local_pacing_advances_balance_next_probe_at", func(t *testing.T) {
		oldNext := now.Add(-5 * time.Minute)
		accA := &Account{
			ID:          90801,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Concurrency: 1,
			Credentials: map[string]any{"api_key": "synthetic-newapi-a", "base_url": "https://paced.example.invalid/v1"},
			Extra: map[string]any{
				UpstreamBillingProbeEnabledExtraKey: true,
				UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{
					Status:       UpstreamBillingProbeStatusOK,
					UpstreamKind: UpstreamKindNewAPI,
					NextProbeAt:  oldNext,
				},
			},
		}
		accB := &Account{
			ID:          90802,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Concurrency: 1,
			Credentials: map[string]any{"api_key": "synthetic-newapi-b", "base_url": "https://paced.example.invalid/v1"},
			Extra: map[string]any{
				UpstreamBillingProbeEnabledExtraKey: true,
				UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{
					Status:       UpstreamBillingProbeStatusOK,
					UpstreamKind: UpstreamKindNewAPI,
					NextProbeAt:  oldNext,
					Balance: &UpstreamBalanceSnapshot{
						Status:      UpstreamBillingProbeStatusOK,
						NextProbeAt: &oldNext,
						Data:        map[string]any{"is_valid": true, "remaining": 20.0, "unit": "USD"},
					},
				},
			},
		}
		upstream := &upstreamKindRouteStub{
			routes: map[string]upstreamKindRoute{
				upstreamNewAPIUsagePath:  {status: http.StatusOK, body: `{"code":true,"data":{"object":"token_usage","total_available":500000,"total_used":0,"total_granted":500000,"unlimited_quota":false}}`},
				upstreamNewAPIStatusPath: {status: http.StatusOK, body: `{"success":true,"data":{"quota_per_unit":500000}}`},
			},
		}
		repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{accA.ID: accA, accB.ID: accB}}
		svc := newUpstreamBillingProbeTestService(repo, upstream, &upstreamBillingProbeSettingRepo{})
		svc.now = func() time.Time { return now }

		_, err := svc.ProbeAccount(context.Background(), accA.ID)
		require.NoError(t, err)
		snapB, err := svc.ProbeAccount(context.Background(), accB.ID)
		require.NoError(t, err)
		require.Equal(t, now.Add(upstreamNewAPILocalDeferralDelay), snapB.NextProbeAt)
		require.NotNil(t, snapB.Balance)
		require.NotNil(t, snapB.Balance.NextProbeAt)
		require.Equal(t, now.Add(upstreamNewAPILocalDeferralDelay), *snapB.Balance.NextProbeAt)
		require.True(t, upstreamBillingProbeNotDueYet(snapB, now.Add(time.Second)))
	})

	t.Run("prior_rate_blocked_both_self_heals_stale_balance_next_probe_at_without_http", func(t *testing.T) {
		rateBackoffUntil := now.Add(2 * time.Hour)
		staleBalanceNext := now.Add(-10 * time.Minute)
		acc := &Account{
			ID:          90803,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Concurrency: 1,
			Credentials: map[string]any{"api_key": "synthetic-blocked-key", "base_url": "https://blocked.example.invalid/v1"},
			Extra: map[string]any{
				UpstreamBillingProbeEnabledExtraKey: true,
				UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{
					Status:          UpstreamBillingProbeStatusFailed,
					UpstreamKind:    UpstreamKindSub2API,
					HTTPStatus:      http.StatusForbidden,
					LastError:       "http_error",
					ErrorCode:       "ip_forbidden",
					FailureCount:    2,
					NextProbeAt:     rateBackoffUntil,
					RateNextProbeAt: &rateBackoffUntil,
					Balance: &UpstreamBalanceSnapshot{
						Status:      UpstreamBillingProbeStatusFailed,
						LastError:   "ip_forbidden",
						NextProbeAt: &staleBalanceNext,
					},
				},
			},
		}
		repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{acc.ID: acc}}
		upstream := &httpUpstreamRecorder{resp: upstreamBalanceProbeJSONResponse(http.StatusOK, `{}`)}
		svc := newUpstreamBillingProbeTestService(repo, upstream, &upstreamBillingProbeSettingRepo{})
		svc.now = func() time.Time { return now }

		require.NoError(t, svc.RunDue(context.Background()))
		require.Empty(t, upstream.requests, "priorRateBlockedBoth must not issue any upstream HTTP calls")
		healed := decodeUpstreamBillingProbeSnapshot(acc.Extra)
		require.NotNil(t, healed)
		require.NotNil(t, healed.Balance)
		require.NotNil(t, healed.Balance.NextProbeAt)
		require.Equal(t, rateBackoffUntil, *healed.Balance.NextProbeAt)
		require.True(t, upstreamBillingProbeNotDueYet(healed, now), "healed snapshot must no longer trigger due loop")
	})

	t.Run("run_due_refreshes_account_when_only_balance_next_probe_at_is_overdue", func(t *testing.T) {
		rateFuture := now.Add(25 * time.Minute)
		balPast := now.Add(-time.Minute)
		acc := &Account{
			ID:          90804,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Concurrency: 1,
			Credentials: map[string]any{"api_key": "synthetic-bal-due", "base_url": "https://baldue.example.invalid/v1"},
			Extra: map[string]any{
				UpstreamBillingProbeEnabledExtraKey: true,
				UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{
					Status:          UpstreamBillingProbeStatusOK,
					UpstreamKind:    UpstreamKindSub2API,
					NextProbeAt:     rateFuture,
					RateNextProbeAt: &rateFuture,
					Data:            map[string]any{"object": "sub2api.key_billing", "billing_scope": "token", "resolved_rate_multiplier": 1.0},
					Balance: &UpstreamBalanceSnapshot{
						Status:      UpstreamBillingProbeStatusOK,
						NextProbeAt: &balPast,
						Data:        map[string]any{"is_valid": true, "remaining": 10.0, "unit": "USD"},
					},
				},
			},
		}
		repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{acc.ID: acc}}
		upstream := &httpUpstreamRecorder{
			resp: upstreamBalanceProbeJSONResponse(http.StatusOK, `{"isValid":true,"mode":"unrestricted","remaining":9.5,"balance":9.5,"unit":"USD"}`),
		}
		svc := newUpstreamBillingProbeTestService(repo, upstream, &upstreamBillingProbeSettingRepo{})
		svc.now = func() time.Time { return now }

		require.NoError(t, svc.RunDue(context.Background()))
		require.Len(t, upstream.requests, 1, "only balance endpoint should be queried while rate is fresh")
		updated := decodeUpstreamBillingProbeSnapshot(acc.Extra)
		require.NotNil(t, updated.Balance)
		require.Equal(t, 9.5, updated.Balance.Data["remaining"])
		require.True(t, updated.Balance.NextProbeAt.After(now))
	})
}

func TestUpstreamProbeSingleflightSlowCancelDrainsBoundedAndSerializesNextCaller(t *testing.T) {
	account := &Account{
		ID:          90901,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Concurrency: 1,
		Credentials: map[string]any{"api_key": "synthetic-key", "base_url": "https://slow-cancel.example.invalid/v1"},
		Extra:       map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
	}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{account.ID: account}}
	enteredFirst := make(chan struct{})
	releaseFirst := make(chan struct{})
	var calls atomic.Int32
	upstream := &upstreamBillingProbeHTTPStub{
		beforeResponse: func() {
			if calls.Add(1) == 1 {
				close(enteredFirst)
				<-releaseFirst
			}
		},
	}
	svc := newUpstreamBillingProbeTestService(repo, upstream, &upstreamBillingProbeSettingRepo{})

	ctxA, cancelA := context.WithCancel(context.Background())
	errChA := make(chan error, 1)
	go func() {
		_, err := svc.ProbeAccount(ctxA, account.ID)
		errChA <- err
	}()
	<-enteredFirst

	// Cancel solo caller while the transport ignores cancellation: caller must
	// still return after upstreamProbeCancelDrainTimeout rather than blocking forever.
	startCancel := time.Now()
	cancelA()
	select {
	case err := <-errChA:
		require.ErrorIs(t, err, context.Canceled)
	case <-time.After(time.Second):
		t.Fatal("solo canceled caller blocked indefinitely on slow flight")
	}
	require.Less(t, time.Since(startCancel), 800*time.Millisecond)

	// A second caller arriving while the first flight is still winding down must
	// serialize behind it (no duplicate concurrent probe) and then succeed cleanly.
	type probeRes struct {
		snap *UpstreamBillingProbeSnapshot
		err  error
	}
	resChB := make(chan probeRes, 1)
	go func() {
		snap, err := svc.ProbeAccount(context.Background(), account.ID)
		resChB <- probeRes{snap: snap, err: err}
	}()
	time.Sleep(40 * time.Millisecond)
	require.Equal(t, int32(1), calls.Load(), "must not start concurrent probe while canceled flight is unwinding")

	close(releaseFirst)
	resB := <-resChB
	require.NoError(t, resB.err)
	require.NotNil(t, resB.snap)
	require.Equal(t, UpstreamBillingProbeStatusOK, resB.snap.Status)
	require.Equal(t, int32(2), calls.Load())

	// Stop() must reject subsequent flights cleanly.
	svc.Stop()
	_, err := svc.ProbeAccount(context.Background(), account.ID)
	require.ErrorIs(t, err, context.Canceled)
}
