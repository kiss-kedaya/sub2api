package service

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"

	"github.com/stretchr/testify/require"
)

type upstreamBalanceNewAPIHTTP struct{ client *http.Client }

func (u upstreamBalanceNewAPIHTTP) Do(r *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	return u.client.Do(r)
}
func (u upstreamBalanceNewAPIHTTP) DoWithTLS(r *http.Request, proxy string, id int64, concurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(r, proxy, id, concurrency)
}

func TestUpstreamBalanceNewAPIDocumentChecklist(t *testing.T) {
	for _, tc := range []struct {
		name         string
		status       int
		body         string
		key          float64
		wallet       any
		walletStatus string
	}{
		{"authorized wallet", 200, `{"code":true,"data":{"object":"token_usage","total_available":1650000,"total_used":350000,"total_granted":2000000,"unlimited_quota":false,"user_quota":{"total_available":9800000,"total_used":220000}}}`, 3.3, 19.6, "available"},
		{"wallet permission missing", 200, `{"code":true,"data":{"object":"token_usage","total_available":500000,"total_used":0,"unlimited_quota":false}}`, 1, nil, "forbidden"},
		{"exhausted key is readable", 200, `{"code":true,"data":{"object":"token_usage","total_available":0,"total_used":500000,"unlimited_quota":false,"expires_at":1}}`, 0, nil, "forbidden"},
		{"invalid key", 401, `{"success":false,"message":"invalid synthetic key"}`, 0, nil, ""},
		{"IP whitelist", 403, `{"success":false}`, 0, nil, ""},
		{"rate limit", 429, `{"success":false}`, 0, nil, ""},
		{"server error", 500, `{"success":false}`, 0, nil, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var usageCalls, statusCalls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == upstreamNewAPIStatusPath {
					statusCalls.Add(1)
					require.Empty(t, r.Header.Get("Authorization"))
					_, _ = io.WriteString(w, `{"data":{"quota_per_unit":500000}}`)
					return
				}
				if r.URL.Path == "/api/usage/token" {
					http.Redirect(w, r, upstreamNewAPIUsagePath, http.StatusMovedPermanently)
					return
				}
				require.Equal(t, upstreamNewAPIUsagePath, r.URL.Path)
				require.Equal(t, http.MethodGet, r.Method)
				require.Equal(t, "Bearer synthetic-balance-key", r.Header.Get("Authorization"))
				usageCalls.Add(1)
				w.WriteHeader(tc.status)
				_, _ = io.WriteString(w, tc.body)
			}))
			defer server.Close()
			a := &Account{ID: 8201, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Status: StatusActive, Credentials: map[string]any{"api_key": "synthetic-balance-key", "base_url": server.URL}, Extra: map[string]any{}}
			repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{a.ID: a}}
			svc := newUpstreamBillingProbeTestService(repo, upstreamBalanceNewAPIHTTP{server.Client()}, &upstreamBillingProbeSettingRepo{})
			now := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
			svc.now = func() time.Time { return now }
			target := upstreamBillingProbeTarget{apiKey: "synthetic-balance-key"}
			result := svc.fetchNewAPIBalance(context.Background(), a, target, server.URL)
			require.Equal(t, tc.status, result.statusCode)
			if tc.status == 200 {
				data, err := svc.parseNewAPIBalance(context.Background(), a, target, server.URL, result.body)
				require.NoError(t, err)
				require.Equal(t, tc.key, data["remaining"])
				require.Equal(t, tc.walletStatus, data["wallet_status"])
				require.Equal(t, tc.wallet, data["wallet_balance"])
				require.Equal(t, false, data["unit_assumed"])
				_, err = svc.parseNewAPIBalance(context.Background(), a, target, server.URL, result.body)
				require.NoError(t, err)
				require.Equal(t, int32(1), statusCalls.Load())
			} else {
				_, err := upstreamBalanceReadResult(result, func(body []byte) (map[string]any, error) { return parseUpstreamNewAPIUsageResponse(body) })
				require.Error(t, err)
				require.NotEmpty(t, upstreamBalanceFailureStatus(result))
			}
			// Repeated clicks reuse the same sample and never extend its observation time.
			now = now.Add(30 * time.Second)
			cached := svc.fetchNewAPIBalance(context.Background(), a, target, server.URL)
			require.Equal(t, result.observedAt, cached.observedAt)
			require.Equal(t, int32(1), usageCalls.Load())
		})
	}
}

func TestUpstreamBalanceNewAPISiteBudgetTwentyMinutes(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_, _ = io.WriteString(w, `{"code":true,"data":{"object":"token_usage","total_available":0,"unlimited_quota":false}}`)
	}))
	defer server.Close()
	a := &Account{ID: 8202, Type: AccountTypeAPIKey, Extra: map[string]any{}}
	svc := newUpstreamBillingProbeTestService(&upstreamBillingProbeAccountRepo{}, upstreamBalanceNewAPIHTTP{server.Client()}, &upstreamBillingProbeSettingRepo{})
	now := time.Date(2026, 11, 18, 0, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return now }
	for minute := 0; minute <= 20; minute++ {
		for click := 0; click < 5; click++ {
			svc.fetchNewAPIBalance(context.Background(), a, upstreamBillingProbeTarget{apiKey: "synthetic-key"}, server.URL)
		}
		now = now.Add(time.Minute)
	}
	require.LessOrEqual(t, calls.Load(), int32(20))
}

func TestUpstreamBalanceNewAPICustomRatioAndBillingErrors(t *testing.T) {
	data, err := parseUpstreamNewAPIUsageResponse([]byte(`{"code":true,"data":{"object":"token_usage","total_available":750000,"unlimited_quota":false}}`), 250000)
	require.NoError(t, err)
	require.Equal(t, 3.0, data["remaining"])
	require.Equal(t, false, data["unit_assumed"])
	for _, body := range []string{`{"error":{"message":"synthetic"},"hard_limit_usd":20}`, `{"hard_limit_usd":20}`} {
		usage := []byte(`{"error":{"message":"synthetic"},"total_usage":10}`)
		_, err := parseUpstreamLegacySubscriptionResponse([]byte(body), usage)
		require.Error(t, err)
	}
}

func TestUpstreamBalanceNewAPIRuleScanRefreshesWithoutRateOptIn(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == upstreamNewAPIStatusPath {
			_, _ = io.WriteString(w, `{"data":{"quota_per_unit":250000}}`)
			return
		}
		require.Equal(t, upstreamNewAPIUsagePath, r.URL.Path)
		calls.Add(1)
		_, _ = io.WriteString(w, `{"code":true,"data":{"object":"token_usage","total_available":750000,"unlimited_quota":false,"user_quota":{"total_available":1000000,"total_used":0}}}`)
	}))
	defer server.Close()
	now := time.Now().UTC()
	stale := now.Add(-2 * time.Hour)
	a := &Account{ID: 8301, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true, Credentials: map[string]any{"api_key": "synthetic-key", "base_url": server.URL}, Extra: map[string]any{UpstreamBillingProbeEnabledExtraKey: false, UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{Status: "ok", UpstreamKind: UpstreamKindNewAPI, Balance: &UpstreamBalanceSnapshot{Status: "ok", ReceivedAt: &stale, FreshUntil: &stale, Data: map[string]any{"remaining": 9.0}}}}}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{a.ID: a}}
	probe := newUpstreamBillingProbeTestService(repo, upstreamBalanceNewAPIHTTP{server.Client()}, &upstreamBillingProbeSettingRepo{})
	probe.now = func() time.Time { return now }
	svc := NewAccountOpsService(nil, nil, nil)
	probe.SetAccountOpsService(svc)
	c := defaultAccountOpsConfig()
	c.BalanceThresholds = []AccountOpsBalanceRule{{AccountID: a.ID, Enabled: true, Threshold: 5, Unit: "USD"}}
	members := map[int64]accountOpsThresholdMember{a.ID: {id: a.ID, account: a}}
	require.NotNil(t, svc.balanceProbe)
	require.Equal(t, []int64{a.ID}, thresholdBalanceMemberIDs(c))
	require.True(t, a.IsActive())
	require.False(t, opsConfiguredCustomUsage(a))
	require.Equal(t, "stale", opsBalanceAccount(a, now).BalanceStatus)
	svc.opsRefreshNativeBalances(context.Background(), members, c)
	current := decodeUpstreamBillingProbeSnapshot(members[a.ID].account.Extra)
	require.NotNil(t, current)
	require.Empty(t, current.LastError)
	require.Equal(t, int32(1), calls.Load(), "the rule scan must perform one balance read")
	item := opsBalanceAccount(members[a.ID].account, now)
	require.Equal(t, "ok", item.BalanceStatus)
	require.NotNil(t, item.Balance)
	require.Equal(t, 4.0, *item.Balance)
	require.Equal(t, 3.0, *item.KeyBalance)
	svc.opsRefreshNativeBalances(context.Background(), members, c)
	require.Equal(t, int32(1), calls.Load())
}

func TestUpstreamBalanceNewAPIRetryAfterServerFailure(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = io.WriteString(w, `{"success":false}`)
			return
		}
		_, _ = io.WriteString(w, `{"code":true,"data":{"object":"token_usage","total_available":0,"unlimited_quota":false}}`)
	}))
	defer server.Close()
	a := &Account{ID: 8401, Type: AccountTypeAPIKey}
	svc := newUpstreamBillingProbeTestService(&upstreamBillingProbeAccountRepo{}, upstreamBalanceNewAPIHTTP{server.Client()}, &upstreamBillingProbeSettingRepo{})
	now := time.Now().UTC()
	svc.now = func() time.Time { return now }
	target := upstreamBillingProbeTarget{apiKey: "synthetic-key"}
	result := svc.fetchNewAPIBalance(context.Background(), a, target, server.URL)
	require.Equal(t, http.StatusInternalServerError, result.statusCode)
	now = now.Add(time.Minute)
	require.Equal(t, http.StatusInternalServerError, svc.fetchNewAPIBalance(context.Background(), a, target, server.URL).statusCode)
	require.Equal(t, int32(1), calls.Load())
	now = now.Add(time.Second)
	require.Equal(t, http.StatusOK, svc.fetchNewAPIBalance(context.Background(), a, target, server.URL).statusCode)
	require.Equal(t, int32(2), calls.Load())
	// Another key on the same site does not consume the same IP's next budget.
	deferred := svc.fetchNewAPIBalance(context.Background(), a, upstreamBillingProbeTarget{apiKey: "synthetic-other-key"}, server.URL)
	require.Zero(t, deferred.statusCode, "a local budget deferral is not an upstream HTTP rejection")
	require.Equal(t, "rate_limited", deferred.failure)
	require.Equal(t, int32(2), calls.Load())
}

func TestUpstreamBalanceNewAPIAuthRejectionUsesBoundedExponentialBackoff(t *testing.T) {
	for _, tc := range []struct {
		status int
		reason string
	}{
		{http.StatusUnauthorized, "invalid_key"},
		{http.StatusForbidden, "ip_forbidden"},
	} {
		t.Run(tc.reason, func(t *testing.T) {
			a := &Account{
				ID: 8501, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true,
				Credentials: map[string]any{"base_url": "https://example.invalid", "api_key": "synthetic-key"},
				Extra: map[string]any{
					UpstreamBillingProbeEnabledExtraKey: true,
					UpstreamBillingProbeExtraKey:        &UpstreamBillingProbeSnapshot{Status: "ok", UpstreamKind: UpstreamKindNewAPI},
				},
			}
			upstream := &upstreamKindRouteStub{routes: map[string]upstreamKindRoute{
				upstreamNewAPIUsagePath: {status: tc.status, body: `{"success":false}`},
			}}
			repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{a.ID: a}}
			svc := newUpstreamBillingProbeTestService(repo, upstream, &upstreamBillingProbeSettingRepo{})
			now := time.Date(2026, time.November, 18, 0, 0, 0, 0, time.UTC)
			svc.now = func() time.Time { return now }

			expectedDelays := []time.Duration{30 * time.Minute, 2 * time.Hour, 6 * time.Hour, 24 * time.Hour, 24 * time.Hour}
			for i, wantDelay := range expectedDelays {
				snapshot, err := svc.probeScheduledAccount(context.Background(), a.ID, 30)
				require.NoError(t, err)
				require.NotNil(t, snapshot)
				require.NotNil(t, snapshot.Balance)
				require.Equal(t, UpstreamBillingProbeStatusFailed, snapshot.Balance.Status)
				require.Equal(t, tc.reason, snapshot.Balance.LastError)
				require.Equal(t, i+1, snapshot.Balance.RetryCount)
				require.Equal(t, now.Add(wantDelay), snapshot.NextProbeAt, "attempt %d", i+1)
				require.NotEqual(t, 9999, snapshot.NextProbeAt.Year())
				now = snapshot.NextProbeAt
			}

			// Manual refresh resets backoff to 30m even after hitting the 24h cap.
			now = now.Add(upstreamNewAPIMinInterval)
			manual, err := svc.ProbeAccount(context.Background(), a.ID)
			require.NoError(t, err)
			require.NotNil(t, manual)
			require.Equal(t, 1, manual.Balance.RetryCount)
			require.Equal(t, tc.reason, manual.Balance.LastError)
			require.Equal(t, now.Add(30*time.Minute), manual.NextProbeAt)
		})
	}
}

func TestUpstreamBalanceNewAPIRuleRefreshRetriesAuthFailureAfterBackoffAndLegacy9999(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == upstreamNewAPIStatusPath {
			_, _ = io.WriteString(w, `{"data":{"quota_per_unit":500000}}`)
			return
		}
		calls.Add(1)
		_, _ = io.WriteString(w, `{"code":true,"data":{"object":"token_usage","total_available":500000,"unlimited_quota":false,"user_quota":{"total_available":2500000,"total_used":0}}}`)
	}))
	defer server.Close()

	now := time.Date(2026, time.November, 18, 12, 0, 0, 0, time.UTC)
	past := now.Add(-10 * time.Minute)
	future := now.Add(20 * time.Minute)
	parked := time.Date(9999, time.December, 31, 0, 0, 0, 0, time.UTC)

	makeAcc := func(id int64, nextProbe time.Time) *Account {
		return &Account{
			ID: id, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true,
			Credentials: map[string]any{"api_key": "synthetic-key", "base_url": server.URL},
			Extra: map[string]any{
				UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{
					Status:       "ok",
					UpstreamKind: UpstreamKindNewAPI,
					NextProbeAt:  nextProbe,
					Balance: &UpstreamBalanceSnapshot{
						Status:        UpstreamBillingProbeStatusFailed,
						LastAttemptAt: now.Add(-2 * time.Hour),
						HTTPStatus:    http.StatusUnauthorized,
						LastError:     "invalid_key",
					},
				},
			},
		}
	}

	// Not due yet: still respected.
	aNotDue := makeAcc(8511, future)
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{aNotDue.ID: aNotDue}}
	probe := newUpstreamBillingProbeTestService(repo, upstreamBalanceNewAPIHTTP{server.Client()}, &upstreamBillingProbeSettingRepo{})
	probe.now = func() time.Time { return now }
	ops := NewAccountOpsService(nil, nil, nil)
	probe.SetAccountOpsService(ops)
	cfg := defaultAccountOpsConfig()
	cfg.BalanceThresholds = []AccountOpsBalanceRule{{AccountID: aNotDue.ID, Enabled: true, Threshold: 5, Unit: "USD"}}
	ops.opsRefreshNativeBalances(context.Background(), map[int64]accountOpsThresholdMember{aNotDue.ID: {id: aNotDue.ID, account: aNotDue}}, cfg)
	require.Equal(t, int32(0), calls.Load(), "must respect NextProbeAt before backoff elapses")

	// Due after backoff elapsed: must retry even though LastError was invalid_key.
	aDue := makeAcc(8512, past)
	repo.accounts[aDue.ID] = aDue
	cfg.BalanceThresholds = []AccountOpsBalanceRule{{AccountID: aDue.ID, Enabled: true, Threshold: 5, Unit: "USD"}}
	members := map[int64]accountOpsThresholdMember{aDue.ID: {id: aDue.ID, account: aDue}}
	ops.opsRefreshNativeBalances(context.Background(), members, cfg)
	require.Equal(t, int32(1), calls.Load(), "must retry invalid_key once NextProbeAt elapsed")
	require.Equal(t, "ok", opsBalanceAccount(members[aDue.ID].account, now).BalanceStatus)

	// Legacy year-9999 parked snapshot: automatically wakes up on upgraded build.
	now = now.Add(2 * time.Minute)
	aLegacy := makeAcc(8513, parked)
	repo.accounts[aLegacy.ID] = aLegacy
	cfg.BalanceThresholds = []AccountOpsBalanceRule{{AccountID: aLegacy.ID, Enabled: true, Threshold: 5, Unit: "USD"}}
	members = map[int64]accountOpsThresholdMember{aLegacy.ID: {id: aLegacy.ID, account: aLegacy}}
	ops.opsRefreshNativeBalances(context.Background(), members, cfg)
	require.Equal(t, int32(2), calls.Load(), "legacy year-9999 snapshot must recover automatically")
}

func TestUpstreamBalanceNewAPIRejectsBusinessFailure(t *testing.T) {
	_, err := parseUpstreamNewAPIUsageResponse([]byte(`{"code":false,"data":{"object":"token_usage","total_available":500000,"unlimited_quota":false}}`))
	require.Error(t, err)
}

func TestUpstreamBalanceNewAPIUnlimitedKeepsWalletWithoutPromotingKeyQuota(t *testing.T) {
	data, err := parseUpstreamNewAPIUsageResponse([]byte(`{"code":true,"data":{"object":"token_usage","unlimited_quota":true,"total_available":0,"user_quota":{"total_available":5000000,"total_used":1000000}}}`))
	require.NoError(t, err)
	require.Equal(t, true, data["unlimited"])
	require.NotContains(t, data, "remaining")
	require.NotContains(t, data, "quota_limit")
	require.Equal(t, 10.0, data["wallet_balance"])
	require.Equal(t, 2.0, data["wallet_used"])
	require.Equal(t, "available", data["wallet_status"])
	require.Equal(t, "USD", data["wallet_unit"])
}

func TestUpstreamBalanceNewAPILocalPacingDeferralPreservesHealthySnapshotAndUnidentifiedKind(t *testing.T) {
	now := time.Date(2026, time.November, 18, 1, 0, 0, 0, time.UTC)
	freshUntil := now.Add(time.Hour)
	receivedAt := now.Add(-10 * time.Minute)
	a := &Account{
		ID: 8601, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Status: StatusActive,
		Credentials: map[string]any{"base_url": "https://shared-newapi.example.invalid/v1", "api_key": "synthetic-key-a"},
		Extra: map[string]any{
			UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{Status: "ok", UpstreamKind: UpstreamKindNewAPI},
		},
	}
	bHealthy := &Account{
		ID: 8602, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Status: StatusActive,
		Credentials: map[string]any{"base_url": "https://shared-newapi.example.invalid/v1", "api_key": "synthetic-key-b"},
		Extra: map[string]any{
			UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{
				Status:       UpstreamBillingProbeStatusOK,
				UpstreamKind: UpstreamKindNewAPI,
				Balance: &UpstreamBalanceSnapshot{
					Status:        UpstreamBillingProbeStatusOK,
					ReceivedAt:    &receivedAt,
					FreshUntil:    &freshUntil,
					LastAttemptAt: receivedAt,
					Source:        UpstreamBalanceSourceNewAPITokenUsage,
					Data:          map[string]any{"is_valid": true, "remaining": 8.5, "wallet_balance": 50.0, "wallet_status": "available", "unit": "USD"},
				},
			},
		},
	}
	cUnidentifiedWithHeader := &Account{
		ID: 8603, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Status: StatusActive,
		Credentials: map[string]any{"base_url": "https://shared-newapi.example.invalid/v1", "api_key": "synthetic-key-c"},
		Extra:       map[string]any{},
	}
	dUnidentifiedNoSignal := &Account{
		ID: 8604, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Status: StatusActive,
		Credentials: map[string]any{"base_url": "https://shared-newapi.example.invalid/v1", "api_key": "synthetic-key-d"},
		Extra:       map[string]any{},
	}

	upstream := &upstreamKindRouteStub{
		routes: map[string]upstreamKindRoute{
			upstreamNewAPIUsagePath:  {status: http.StatusOK, body: `{"code":true,"data":{"object":"token_usage","total_available":1000000,"unlimited_quota":false,"user_quota":{"total_available":5000000,"total_used":0}}}`},
			upstreamNewAPIStatusPath: {status: http.StatusOK, body: `{"data":{"quota_per_unit":500000}}`},
		},
		headers: map[string]http.Header{
			upstreamKindTestBillingPath: {"X-New-Api-Version": []string{"v1.0"}},
		},
	}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{
		a.ID: a, bHealthy.ID: bHealthy, cUnidentifiedWithHeader.ID: cUnidentifiedWithHeader, dUnidentifiedNoSignal.ID: dUnidentifiedNoSignal,
	}}
	svc := newUpstreamBillingProbeTestService(repo, upstream, &upstreamBillingProbeSettingRepo{})
	svc.now = func() time.Time { return now }

	// Account A consumes the site's 61s budget.
	snapA, err := svc.ProbeAccount(context.Background(), a.ID)
	require.NoError(t, err)
	require.Equal(t, UpstreamBillingProbeStatusOK, snapA.Balance.Status)

	// Account B (healthy New API) hits local 61s lock: must keep healthy snapshot and defer +65s.
	snapB, err := svc.ProbeAccount(context.Background(), bHealthy.ID)
	require.NoError(t, err)
	require.Equal(t, UpstreamKindNewAPI, snapB.UpstreamKind)
	require.Equal(t, UpstreamBillingProbeStatusOK, snapB.Status)
	require.Equal(t, UpstreamBillingProbeStatusOK, snapB.Balance.Status)
	require.Empty(t, snapB.Balance.LastError)
	require.Equal(t, 8.5, snapB.Balance.Data["remaining"])
	require.Equal(t, 50.0, snapB.Balance.Data["wallet_balance"])
	require.Equal(t, now.Add(upstreamNewAPILocalDeferralDelay), snapB.NextProbeAt)

	// Account C (unidentified, with New API header -> adoptNewAPIFromEvidence) hits local 61s lock:
	// must NOT be marked unsupported/balance_unavailable; must stay pending + defer +65s.
	snapC, err := svc.ProbeAccount(context.Background(), cUnidentifiedWithHeader.ID)
	require.NoError(t, err)
	require.Equal(t, UpstreamKindNewAPI, snapC.UpstreamKind)
	require.Equal(t, UpstreamBillingProbeStatusPending, snapC.Balance.Status)
	require.Empty(t, snapC.Balance.LastError)
	require.Nil(t, snapC.Balance.Data)
	require.Equal(t, now.Add(upstreamNewAPILocalDeferralDelay), snapC.NextProbeAt)

	// Account D (unidentified, no header/status) hits local 61s lock:
	// must NOT be mislabeled custom/unsupported; must stay pending + defer +65s.
	upstream.headers = nil
	upstream.routes[upstreamNewAPIStatusPath] = upstreamKindRoute{status: http.StatusNotFound, body: `{}`}
	dUnidentifiedNoSignal.Credentials["base_url"] = "https://shared-newapi.example.invalid/v1"
	snapD, err := svc.ProbeAccount(context.Background(), dUnidentifiedNoSignal.ID)
	require.NoError(t, err)
	require.NotEqual(t, UpstreamKindCustom, snapD.UpstreamKind)
	require.Equal(t, UpstreamBillingProbeStatusPending, snapD.Balance.Status)
	require.Equal(t, now.Add(upstreamNewAPILocalDeferralDelay), snapD.NextProbeAt)
}

func TestUpstreamBalanceNewAPIStatusFailureCacheExpiresAfterShortTTL(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, upstreamNewAPIStatusPath, r.URL.Path)
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = io.WriteString(w, `bad gateway`)
			return
		}
		_, _ = io.WriteString(w, `{"data":{"quota_per_unit":250000}}`)
	}))
	defer server.Close()

	a := &Account{ID: 8701, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Credentials: map[string]any{"base_url": server.URL, "api_key": "synthetic-key"}}
	svc := newUpstreamBillingProbeTestService(&upstreamBillingProbeAccountRepo{}, upstreamBalanceNewAPIHTTP{server.Client()}, &upstreamBillingProbeSettingRepo{})
	now := time.Date(2026, time.November, 18, 2, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return now }
	target := upstreamBillingProbeTarget{apiKey: "synthetic-key"}

	first := svc.newAPIStatus(context.Background(), a, target, server.URL)
	require.Equal(t, http.StatusBadGateway, first.statusCode)
	require.Equal(t, int32(1), calls.Load())

	// Within the negative cache TTL, the failure is served from cache.
	now = now.Add(upstreamNewAPIStatusFailureTTL - time.Second)
	cached := svc.newAPIStatus(context.Background(), a, target, server.URL)
	require.Equal(t, http.StatusBadGateway, cached.statusCode)
	require.Equal(t, int32(1), calls.Load())

	// Once the short negative TTL expires, /api/status is fetched again and recovers.
	now = now.Add(2 * time.Second)
	recovered := svc.newAPIStatus(context.Background(), a, target, server.URL)
	require.Equal(t, http.StatusOK, recovered.statusCode)
	require.Equal(t, int32(2), calls.Load())

	// Successful status reads remain cached across subsequent calls.
	now = now.Add(time.Hour)
	stillCached := svc.newAPIStatus(context.Background(), a, target, server.URL)
	require.Equal(t, http.StatusOK, stillCached.statusCode)
	require.Equal(t, int32(2), calls.Load())
}

func TestUpstreamBalanceNewAPIStatusHTMLOrNonStatusExpiresAfterShortTTL(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{"html_maintenance_200", `<html><body>Under maintenance</body></html>`},
		{"generic_json_200", `{"success":false,"message":"temporarily unavailable"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				require.Equal(t, upstreamNewAPIStatusPath, r.URL.Path)
				if calls.Add(1) == 1 {
					w.WriteHeader(http.StatusOK)
					_, _ = io.WriteString(w, tc.body)
					return
				}
				w.WriteHeader(http.StatusOK)
				_, _ = io.WriteString(w, `{"data":{"quota_per_unit":250000}}`)
			}))
			defer server.Close()

			a := &Account{ID: 8702, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Credentials: map[string]any{"base_url": server.URL, "api_key": "synthetic-key"}}
			svc := newUpstreamBillingProbeTestService(&upstreamBillingProbeAccountRepo{}, upstreamBalanceNewAPIHTTP{server.Client()}, &upstreamBillingProbeSettingRepo{})
			now := time.Date(2026, time.November, 18, 3, 0, 0, 0, time.UTC)
			svc.now = func() time.Time { return now }
			target := upstreamBillingProbeTarget{apiKey: "synthetic-key"}

			first := svc.newAPIStatus(context.Background(), a, target, server.URL)
			require.Equal(t, http.StatusOK, first.statusCode)
			require.Equal(t, int32(1), calls.Load())

			// Within the short negative TTL, non-status HTTP 200 stays cached.
			now = now.Add(upstreamNewAPIStatusFailureTTL - time.Second)
			_ = svc.newAPIStatus(context.Background(), a, target, server.URL)
			require.Equal(t, int32(1), calls.Load())

			// After TTL expires, non-status HTTP 200 must NOT poison the process forever.
			now = now.Add(2 * time.Second)
			recovered := svc.newAPIStatus(context.Background(), a, target, server.URL)
			require.Equal(t, http.StatusOK, recovered.statusCode)
			require.Contains(t, string(recovered.body), "250000")
			require.Equal(t, int32(2), calls.Load())
		})
	}
}

func TestUpstreamBalanceNewAPIRuleRefreshAdvancesAuthBackoff(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Equal(t, upstreamNewAPIUsagePath, r.URL.Path)
		calls.Add(1)
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = io.WriteString(w, `{"success":false,"message":"invalid synthetic token"}`)
	}))
	defer server.Close()

	now := time.Date(2026, time.November, 18, 4, 0, 0, 0, time.UTC)
	a := &Account{
		ID: 8711, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true,
		Credentials: map[string]any{"api_key": "synthetic-key", "base_url": server.URL},
		Extra: map[string]any{
			UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{
				Status:       UpstreamBillingProbeStatusOK,
				UpstreamKind: UpstreamKindNewAPI,
			},
		},
	}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{a.ID: a}}
	probe := newUpstreamBillingProbeTestService(repo, upstreamBalanceNewAPIHTTP{server.Client()}, &upstreamBillingProbeSettingRepo{})
	probe.now = func() time.Time { return now }
	ops := NewAccountOpsService(nil, nil, nil)
	probe.SetAccountOpsService(ops)
	cfg := defaultAccountOpsConfig()
	cfg.BalanceThresholds = []AccountOpsBalanceRule{{AccountID: a.ID, Enabled: true, Threshold: 5, Unit: "USD"}}

	wantDelays := []time.Duration{30 * time.Minute, 2 * time.Hour, 6 * time.Hour, 24 * time.Hour}
	for i, wantDelay := range wantDelays {
		members := map[int64]accountOpsThresholdMember{a.ID: {id: a.ID, account: repo.accounts[a.ID]}}
		ops.opsRefreshNativeBalances(context.Background(), members, cfg)
		snap := decodeUpstreamBillingProbeSnapshot(members[a.ID].account.Extra)
		require.NotNil(t, snap)
		require.NotNil(t, snap.Balance)
		require.Equal(t, "invalid_key", snap.Balance.LastError)
		require.Equal(t, i+1, snap.Balance.RetryCount, "attempt %d must advance exponential backoff", i+1)
		require.Equal(t, now.Add(wantDelay), snap.NextProbeAt, "attempt %d", i+1)
		now = snap.NextProbeAt
	}
	require.Equal(t, int32(4), calls.Load())

	// Explicit manual ProbeAccount still resets backoff to 30m.
	now = now.Add(upstreamNewAPIMinInterval)
	manual, err := probe.ProbeAccount(context.Background(), a.ID)
	require.NoError(t, err)
	require.Equal(t, 1, manual.Balance.RetryCount)
	require.Equal(t, now.Add(30*time.Minute), manual.NextProbeAt)
}

func TestUpstreamBalanceNewAPIRuleRefreshRespectsLocalDeferralPendingAndStale(t *testing.T) {
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == upstreamNewAPIStatusPath {
			_, _ = io.WriteString(w, `{"data":{"quota_per_unit":500000}}`)
			return
		}
		if r.URL.Path == upstreamNewAPIUsagePath {
			calls.Add(1)
			_, _ = io.WriteString(w, `{"code":true,"data":{"object":"token_usage","total_available":500000,"unlimited_quota":false,"user_quota":{"total_available":2500000,"total_used":0}}}`)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	now := time.Date(2026, time.November, 18, 5, 0, 0, 0, time.UTC)
	staleAt := now.Add(-2 * time.Hour)
	a := &Account{
		ID: 8721, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true,
		Credentials: map[string]any{"api_key": "synthetic-key-a", "base_url": server.URL},
		Extra:       map[string]any{UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{Status: "ok", UpstreamKind: UpstreamKindNewAPI}},
	}
	bStale := &Account{
		ID: 8722, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true,
		Credentials: map[string]any{"api_key": "synthetic-key-b", "base_url": server.URL},
		Extra: map[string]any{
			UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{
				Status:       UpstreamBillingProbeStatusOK,
				UpstreamKind: UpstreamKindNewAPI,
				Balance: &UpstreamBalanceSnapshot{
					Status:        UpstreamBillingProbeStatusOK,
					ReceivedAt:    &staleAt,
					FreshUntil:    &staleAt,
					LastAttemptAt: staleAt,
					Data:          map[string]any{"is_valid": true, "remaining": 8.0, "wallet_balance": 20.0, "wallet_status": "available", "unit": "USD"},
				},
			},
		},
	}
	cPending := &Account{
		ID: 8723, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true,
		Credentials: map[string]any{"api_key": "synthetic-key-c", "base_url": server.URL},
		Extra:       map[string]any{UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{Status: "ok", UpstreamKind: UpstreamKindNewAPI}},
	}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{a.ID: a, bStale.ID: bStale, cPending.ID: cPending}}
	probe := newUpstreamBillingProbeTestService(repo, upstreamBalanceNewAPIHTTP{server.Client()}, &upstreamBillingProbeSettingRepo{})
	probe.now = func() time.Time { return now }
	ops := NewAccountOpsService(nil, nil, nil)
	probe.SetAccountOpsService(ops)

	// Account A spends the site's 61s budget.
	_, err := probe.ProbeAccount(context.Background(), a.ID)
	require.NoError(t, err)
	require.Equal(t, int32(1), calls.Load())

	// Accounts B (stale) and C (no prior balance) hit local deferral and get NextProbeAt = now + 65s.
	snapB, err := probe.probeAutomatedAccount(context.Background(), bStale.ID)
	require.NoError(t, err)
	require.Equal(t, UpstreamBillingProbeStatusOK, snapB.Balance.Status)
	require.Equal(t, now, snapB.Balance.LastAttemptAt)
	require.Equal(t, now.Add(upstreamNewAPILocalDeferralDelay), snapB.NextProbeAt)

	snapC, err := probe.probeAutomatedAccount(context.Background(), cPending.ID)
	require.NoError(t, err)
	require.Equal(t, UpstreamBillingProbeStatusPending, snapC.Balance.Status)
	require.Equal(t, now.Add(upstreamNewAPILocalDeferralDelay), snapC.NextProbeAt)

	// At t+60s (1 minute tick, still 5s before NextProbeAt and 1s before the 61s lock expires),
	// opsRefreshNativeBalances must NOT re-probe B or C into another local deferral livelock.
	now = now.Add(time.Minute)
	cfg := defaultAccountOpsConfig()
	cfg.BalanceThresholds = []AccountOpsBalanceRule{
		{AccountID: bStale.ID, Enabled: true, Threshold: 5, Unit: "USD"},
		{AccountID: cPending.ID, Enabled: true, Threshold: 5, Unit: "USD"},
	}
	members := map[int64]accountOpsThresholdMember{
		bStale.ID:   {id: bStale.ID, account: repo.accounts[bStale.ID]},
		cPending.ID: {id: cPending.ID, account: repo.accounts[cPending.ID]},
	}
	ops.opsRefreshNativeBalances(context.Background(), members, cfg)
	require.Equal(t, int32(1), calls.Load())
	require.Equal(t, snapB.NextProbeAt, decodeUpstreamBillingProbeSnapshot(members[bStale.ID].account.Extra).NextProbeAt)
	require.Equal(t, snapC.NextProbeAt, decodeUpstreamBillingProbeSnapshot(members[cPending.ID].account.Extra).NextProbeAt)

	// Once NextProbeAt (+65s) elapses, B probes cleanly and updates balance.
	now = now.Add(6 * time.Second)
	ops.opsRefreshNativeBalances(context.Background(), members, cfg)
	require.Equal(t, int32(2), calls.Load())
}

func TestUpstreamBalanceNewAPIRecognisedBackoffAndRetryAfterNotCappedBySynthetic404(t *testing.T) {
	now := time.Date(2026, time.November, 18, 6, 0, 0, 0, time.UTC)
	a := &Account{
		ID: 8731, Type: AccountTypeAPIKey, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true,
		Credentials: map[string]any{"base_url": "https://example.invalid", "api_key": "synthetic-key"},
		Extra: map[string]any{
			UpstreamBillingProbeEnabledExtraKey: true,
			UpstreamBillingProbeExtraKey:        &UpstreamBillingProbeSnapshot{Status: "ok", UpstreamKind: UpstreamKindNewAPI},
		},
	}
	upstream := &upstreamKindRouteStub{
		routes: map[string]upstreamKindRoute{
			upstreamNewAPIUsagePath: {status: http.StatusTooManyRequests, body: `{"success":false}`},
		},
		headers: map[string]http.Header{
			upstreamNewAPIUsagePath: {"Retry-After": []string{"1800"}},
		},
	}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{a.ID: a}}
	svc := newUpstreamBillingProbeTestService(repo, upstream, &upstreamBillingProbeSettingRepo{})
	svc.now = func() time.Time { return now }

	snap, err := svc.probeScheduledAccount(context.Background(), a.ID, 30)
	require.NoError(t, err)
	require.NotNil(t, snap)
	require.Equal(t, UpstreamBillingProbeStatusFailed, snap.Balance.Status)
	require.Equal(t, "rate_limited", snap.Balance.LastError)
	require.Equal(t, now.Add(upstreamBillingProbeMaxRetryAfter), snap.NextProbeAt, "New API Retry-After must honour up to max cap (15m) and not be truncated to synthetic 404 10m delay")
}

func TestUpstreamBalanceNewAPIGroupRejectsUnprovenRepresentative(t *testing.T) {
	now := time.Now().UTC()
	fresh := now.Add(time.Hour)
	missing := &Account{ID: 8101, Type: AccountTypeAPIKey, Credentials: map[string]any{"base_url": "https://example.invalid"}, Extra: map[string]any{UpstreamBillingUserIDExtraKey: int64(7)}}
	available := &Account{ID: 8102, Type: AccountTypeAPIKey, Credentials: map[string]any{"base_url": "https://example.invalid"}, Extra: map[string]any{UpstreamBillingUserIDExtraKey: int64(7), UpstreamBillingProbeExtraKey: &UpstreamBillingProbeSnapshot{Status: "ok", Balance: &UpstreamBalanceSnapshot{Status: "ok", ReceivedAt: &now, FreshUntil: &fresh, Data: map[string]any{"remaining": 2.0, "unit": "USD"}}}}}
	c := defaultAccountOpsConfig()
	c.Groups = []AccountOpsGroup{{ID: "manual-synthetic", Name: "Synthetic wallet", AccountIDs: []int64{missing.ID, available.ID}}}
	c.BalanceThresholds = []AccountOpsBalanceRule{{AccountID: missing.ID, Enabled: true, Threshold: 5, Unit: "USD"}, {AccountID: available.ID, Enabled: true, Threshold: 5, Unit: "USD"}}
	svc := NewAccountOpsService(nil, nil, nil)
	group := accountOpsGroupAssignment(missing, c)
	event, state := svc.assessThresholdGroup(context.Background(), group, []accountOpsThresholdMember{{id: missing.ID, account: missing}, {id: available.ID, account: available}}, "balance_threshold", c, now)
	require.Equal(t, "unknown", state)
	require.Nil(t, event.Details, "legacy snapshots do not prove a shared authenticated route")
}
