package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/tlsfingerprint"
	"github.com/stretchr/testify/require"
)

type upstreamBillingProbeAccountRepo struct {
	AccountRepository
	mu          sync.Mutex
	accounts    map[int64]*Account
	updates     map[int64][]map[string]any
	bulkUpdates []AccountBulkUpdate
}

type staleDueUpstreamBillingProbeAccountRepo struct {
	*upstreamBillingProbeAccountRepo
	due []Account
}

func (r *staleDueUpstreamBillingProbeAccountRepo) ListDueUpstreamBillingProbeAccounts(_ context.Context, _ time.Time, limit int) ([]Account, error) {
	if limit < len(r.due) {
		return append([]Account(nil), r.due[:limit]...), nil
	}
	return append([]Account(nil), r.due...), nil
}

func (r *upstreamBillingProbeAccountRepo) Create(_ context.Context, account *Account) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.accounts == nil {
		r.accounts = make(map[int64]*Account)
	}
	if account.ID == 0 {
		account.ID = int64(len(r.accounts) + 1)
	}
	r.accounts[account.ID] = account
	return nil
}

func (r *upstreamBillingProbeAccountRepo) Update(_ context.Context, account *Account) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.accounts[account.ID] = account
	return nil
}

func (r *upstreamBillingProbeAccountRepo) BulkUpdate(_ context.Context, ids []int64, updates AccountBulkUpdate) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.bulkUpdates = append(r.bulkUpdates, updates)
	return int64(len(ids)), nil
}

func (r *upstreamBillingProbeAccountRepo) GetByID(_ context.Context, id int64) (*Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	account := r.accounts[id]
	if account == nil {
		return nil, ErrAccountNotFound
	}
	clone := *account
	clone.Credentials = mergeMap(nil, account.Credentials)
	clone.Extra = mergeMap(nil, account.Extra)
	return &clone, nil
}

func (r *upstreamBillingProbeAccountRepo) GetByIDs(_ context.Context, ids []int64) ([]*Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	result := make([]*Account, 0, len(ids))
	for _, id := range ids {
		if account := r.accounts[id]; account != nil {
			result = append(result, account)
		}
	}
	return result, nil
}

func (r *upstreamBillingProbeAccountRepo) UpdateExtra(_ context.Context, id int64, updates map[string]any) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	account := r.accounts[id]
	if account == nil {
		return ErrAccountNotFound
	}
	if account.Extra == nil {
		account.Extra = make(map[string]any)
	}
	for key, value := range updates {
		account.Extra[key] = value
	}
	if r.updates == nil {
		r.updates = make(map[int64][]map[string]any)
	}
	r.updates[id] = append(r.updates[id], updates)
	return nil
}

func (r *upstreamBillingProbeAccountRepo) UpdateUpstreamBillingProbeSnapshot(
	_ context.Context,
	expected *Account,
	snapshot *UpstreamBillingProbeSnapshot,
	rateMultiplier *float64,
) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	account := r.accounts[expected.ID]
	if account == nil || account.Platform != expected.Platform || account.Type != expected.Type || !reflect.DeepEqual(account.Credentials, expected.Credentials) {
		return ErrUpstreamBillingProbeIdentityChanged
	}
	if snapshot.Status == UpstreamBillingProbeStatusOK && rateMultiplier != nil && account.BillingRateMultiplier() != expected.BillingRateMultiplier() {
		return ErrUpstreamBillingProbeIdentityChanged
	}
	if account.Extra == nil {
		account.Extra = make(map[string]any)
	}
	account.Extra[UpstreamBillingProbeExtraKey] = snapshot
	if snapshot.Status == UpstreamBillingProbeStatusOK &&
		rateMultiplier != nil &&
		upstreamBillingRateSyncEnabled(account) {
		value := *rateMultiplier
		account.RateMultiplier = &value
	}
	return nil
}

func (r *upstreamBillingProbeAccountRepo) FindByExtraField(_ context.Context, key string, value any) ([]Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	result := make([]Account, 0)
	for _, account := range r.accounts {
		if account.Extra != nil && account.Extra[key] == value {
			result = append(result, *account)
		}
	}
	return result, nil
}

type upstreamBillingProbeSettingRepo struct {
	SettingRepository
	mu     sync.Mutex
	values map[string]string
}

type upstreamBillingProbeHTTPStub struct {
	// calls counts every upstream request; probes counts rate requests only.
	// One probe sends a rate request and then a balance request, so tests about
	// how many accounts were probed read probes, and tests about total traffic
	// read calls.
	probes         atomic.Int64
	calls          atomic.Int64
	active         atomic.Int64
	maxActive      atomic.Int64
	beforeResponse func()
}

func (u *upstreamBillingProbeHTTPStub) Do(req *http.Request, proxyURL string, accountID int64, accountConcurrency int) (*http.Response, error) {
	u.calls.Add(1)
	isRate := req != nil && strings.HasSuffix(req.URL.Path, "/sub2api/billing")
	if isRate {
		u.probes.Add(1)
	}
	active := u.active.Add(1)
	defer u.active.Add(-1)
	for {
		peak := u.maxActive.Load()
		if active <= peak || u.maxActive.CompareAndSwap(peak, active) {
			break
		}
	}
	if !isRate {
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": []string{"application/json"}},
			Body:       io.NopCloser(strings.NewReader(`{"isValid":true,"remaining":5,"unit":"USD","balance":5}`)),
		}, nil
	}
	// Only the rate request blocks: the tests that use beforeResponse hold a
	// probe open to observe concurrency, and one hold per probe is what they count.
	if u.beforeResponse != nil {
		u.beforeResponse()
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body: io.NopCloser(strings.NewReader(`{
			"object":"sub2api.key_billing",
			"schema_version":1,
			"billing_scope":"token",
			"group_rate_multiplier":0.8,
			"resolved_rate_multiplier":0.8,
			"peak_rate_enabled":false,
			"effective_rate_multiplier":0.8,
			"observed_at":"2026-07-13T01:00:00Z"
		}`)),
	}, nil
}

func (u *upstreamBillingProbeHTTPStub) DoWithTLS(req *http.Request, proxyURL string, accountID int64, accountConcurrency int, profile *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxyURL, accountID, accountConcurrency)
}

func (r *upstreamBillingProbeSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	value, ok := r.values[key]
	if !ok {
		return "", ErrSettingNotFound
	}
	return value, nil
}

func (r *upstreamBillingProbeSettingRepo) Set(_ context.Context, key, value string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.values == nil {
		r.values = make(map[string]string)
	}
	r.values[key] = value
	return nil
}

func newUpstreamBillingProbeTestService(
	repo AccountRepository,
	upstream HTTPUpstream,
	settingRepo SettingRepository,
) *UpstreamBillingProbeService {
	// 测试用桩/本地服务不受「公网目标」策略限制。
	SetAccountTestAllowPrivateTargetsForTest(true)
	cfg := &config.Config{Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{
		Enabled:           false,
		AllowInsecureHTTP: true,
	}}}
	accountTestService := &AccountTestService{accountRepo: repo, httpUpstream: upstream, cfg: cfg}
	return NewUpstreamBillingProbeService(repo, accountTestService, NewSettingService(settingRepo, cfg))
}

// 回归：账号测试 / 计费探测的目标来自账号凭证的 base_url，必须无条件拒绝
// 回环/私网，不能因为 security.url_allowlist.enabled=false 就只剩格式校验。
// 这两条路径会把对端响应体回显到 SSE 并落库到 error_message。
func TestAccountTestValidateUpstreamBaseURLRejectsPrivateTargets(t *testing.T) {
	SetAccountTestAllowPrivateTargetsForTest(false)
	t.Cleanup(func() { SetAccountTestAllowPrivateTargetsForTest(true) })

	cfg := &config.Config{Security: config.SecurityConfig{URLAllowlist: config.URLAllowlistConfig{
		Enabled:           false, // 关闭 allowlist 时也必须拒绝私网目标
		AllowInsecureHTTP: true,
	}}}
	svc := &AccountTestService{cfg: cfg}

	for _, raw := range []string{
		"http://127.0.0.1:8080",
		"http://localhost:8080/v1",
		"http://172.17.0.1:80",
		"http://169.254.169.254/latest/meta-data",
		"http://192.168.50.25:8080",
	} {
		_, err := svc.validateUpstreamBaseURL(raw)
		require.ErrorIs(t, err, errTestTargetNotAllowed, "target %s must be rejected", raw)
	}

	// 解析结果固定为公网地址（不依赖真实 DNS；解析失败现在按拒绝处理）：公网主机必须通过。
	stubOutboundResolver(t, "93.184.216.34")
	_, err := svc.validateUpstreamBaseURL("https://api.example.com/v1")
	require.NoError(t, err, "public host must not be policy-blocked")
}

func TestUpstreamBillingProbeSettingsDefaultsAndValidation(t *testing.T) {
	repo := &upstreamBillingProbeSettingRepo{}
	settingsService := NewSettingService(repo, &config.Config{})

	settings, err := settingsService.GetUpstreamBillingProbeSettings(context.Background())
	require.NoError(t, err)
	require.True(t, settings.Enabled)
	require.Equal(t, 30, settings.IntervalMinutes)

	err = settingsService.SetUpstreamBillingProbeSettings(context.Background(), &UpstreamBillingProbeSettings{
		Enabled:         false,
		IntervalMinutes: 4,
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "interval_minutes must be between 5 and 1440")

	err = settingsService.SetUpstreamBillingProbeSettings(context.Background(), &UpstreamBillingProbeSettings{
		Enabled:         false,
		IntervalMinutes: 60,
	})
	require.NoError(t, err)
	settings, err = settingsService.GetUpstreamBillingProbeSettings(context.Background())
	require.NoError(t, err)
	require.False(t, settings.Enabled)
	require.Equal(t, 60, settings.IntervalMinutes)

	repo.values[SettingKeyUpstreamBillingProbeSettings] = `{"interval_minutes":45}`
	settings, err = settingsService.GetUpstreamBillingProbeSettings(context.Background())
	require.NoError(t, err)
	require.True(t, settings.Enabled)
	require.Equal(t, 45, settings.IntervalMinutes)
	repo.values[SettingKeyUpstreamBillingProbeSettings] = `{"enabled":false}`
	settings, err = settingsService.GetUpstreamBillingProbeSettings(context.Background())
	require.NoError(t, err)
	require.False(t, settings.Enabled)
	require.Equal(t, 30, settings.IntervalMinutes)

	repo.values[SettingKeyUpstreamBillingProbeSettings] = `{"enabled":`
	settings, err = settingsService.GetUpstreamBillingProbeSettings(context.Background())
	require.ErrorContains(t, err, "parse upstream billing probe settings")
	require.Nil(t, settings)
}

func TestUpstreamBillingProbeSuccessPersistsSanitizedSnapshot(t *testing.T) {
	initialRate := 0.25
	account := &Account{
		ID:          17,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Concurrency: 2,
		Credentials: map[string]any{
			"api_key":  "sk-sensitive",
			"base_url": "https://upstream.example/v1",
		},
		Extra: map[string]any{
			UpstreamBillingProbeEnabledExtraKey:    true,
			UpstreamBillingRateSyncEnabledExtraKey: true,
		},
		RateMultiplier: &initialRate,
	}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{account.ID: account}}
	billingAndBalanceBody := `{
			"object":"sub2api.key_billing",
			"schema_version":1,
			"billing_scope":"token",
			"group_rate_multiplier":0.8,
			"user_rate_multiplier":0.6,
			"resolved_rate_multiplier":0.6,
			"peak_rate_enabled":true,
			"peak_start":"09:00",
			"peak_end":"18:00",
			"peak_rate_multiplier":1.5,
			"applied_peak_multiplier":1.5,
			"effective_rate_multiplier":0.9,
			"timezone":"Asia/Shanghai",
			"observed_at":"2026-07-13T01:00:00Z",
			"unexpected_secret":"must-not-persist",
			"isValid":true,"remaining":12,"unit":"USD"
		}`
	// The rate request and the balance request each get their own response: a
	// successful probe reads both, and the same body satisfies both parsers.
	upstream := &httpUpstreamRecorder{responses: []*http.Response{
		{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(billingAndBalanceBody))},
		{StatusCode: http.StatusOK, Header: http.Header{"Content-Type": []string{"application/json"}}, Body: io.NopCloser(strings.NewReader(billingAndBalanceBody))},
	}}
	svc := newUpstreamBillingProbeTestService(repo, upstream, &upstreamBillingProbeSettingRepo{})
	fixedNow := time.Date(2026, time.July, 13, 2, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return fixedNow }

	snapshot, err := svc.ProbeAccount(context.Background(), account.ID)
	require.NoError(t, err)
	require.Equal(t, UpstreamBillingProbeStatusOK, snapshot.Status)
	require.Equal(t, 0.9, snapshot.Data["effective_rate_multiplier"])
	require.NotContains(t, snapshot.Data, "unexpected_secret")
	require.NotNil(t, snapshot.ReceivedAt)
	require.Equal(t, fixedNow, *snapshot.ReceivedAt)
	require.NotNil(t, snapshot.FreshUntil)
	require.Equal(t, fixedNow.Add(time.Hour), *snapshot.FreshUntil)
	require.False(t, snapshot.NextProbeAt.Before(fixedNow.Add(24*time.Minute)))
	require.False(t, snapshot.NextProbeAt.After(fixedNow.Add(36*time.Minute)))
	// 写回的是不含高峰因子的 resolved 倍率（0.6），不是探测那一刻含高峰的
	// effective 倍率（0.9）——否则一个探测周期的峰值会被冻结进静态列。
	require.NotNil(t, account.RateMultiplier)
	require.Equal(t, 0.6, *account.RateMultiplier)
	require.NotNil(t, snapshot.SyncedRateMultiplier)
	require.Equal(t, 0.6, *snapshot.SyncedRateMultiplier)
	// The rate request goes first; the balance request follows it.
	require.NotEmpty(t, upstream.requests)
	rateReq := upstream.requests[0]
	require.Equal(t, "https://upstream.example/v1/sub2api/billing", rateReq.URL.String())
	require.Equal(t, http.MethodGet, rateReq.Method)
	require.Equal(t, "Bearer sk-sensitive", rateReq.Header.Get("Authorization"))
	require.True(t, HTTPUpstreamRedirectsDisabled(upstream.lastReq.Context()))

	persisted := decodeUpstreamBillingProbeSnapshot(account.Extra)
	require.NotNil(t, persisted)
	require.Equal(t, snapshot.Status, persisted.Status)
}

func TestUpstreamBillingProbeAdaptiveCNUsesChatProtocolBaseURL(t *testing.T) {
	account := &Account{
		ID:          18,
		Platform:    PlatformKimi,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Concurrency: 1,
		Credentials: map[string]any{
			"api_key":      "sk-sensitive",
			"api_protocol": APIProtocolAdaptive,
			"base_url":     "https://legacy-relay.example/v1",
			"api_base_urls": map[string]any{
				APIProtocolChatCompletions: "https://chat-relay.example/v1",
			},
		},
		Extra: map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
	}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{account.ID: account}}
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       upstreamBillingProbeValidBody(),
	}}
	svc := newUpstreamBillingProbeTestService(repo, upstream, &upstreamBillingProbeSettingRepo{})

	snapshot, err := svc.ProbeAccount(context.Background(), account.ID)

	require.NoError(t, err)
	require.Equal(t, UpstreamBillingProbeStatusOK, snapshot.Status)
	require.NotEmpty(t, upstream.requests)
	require.Equal(t, "https://chat-relay.example/v1/sub2api/billing", upstream.requests[0].URL.String())
}

func TestUpstreamBillingProbeSyncsResolvedRateForAllAPIKeyPlatforms(t *testing.T) {
	for _, platform := range []string{
		PlatformOpenAI,
		PlatformAnthropic,
		PlatformGemini,
		PlatformAntigravity,
		PlatformGrok,
	} {
		t.Run(platform, func(t *testing.T) {
			initialRate := 0.5
			account := &Account{
				ID:             17,
				Platform:       platform,
				Type:           AccountTypeAPIKey,
				Status:         StatusActive,
				Concurrency:    1,
				RateMultiplier: &initialRate,
				Credentials: map[string]any{
					"api_key":  "sk-sensitive",
					"base_url": "https://upstream.example",
				},
				Extra: map[string]any{
					UpstreamBillingProbeEnabledExtraKey:    true,
					UpstreamBillingRateSyncEnabledExtraKey: true,
				},
			}
			repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{account.ID: account}}
			svc := newUpstreamBillingProbeTestService(repo, &upstreamBillingProbeHTTPStub{}, &upstreamBillingProbeSettingRepo{})

			snapshot, err := svc.ProbeAccount(context.Background(), account.ID)

			require.NoError(t, err)
			require.Equal(t, UpstreamBillingProbeStatusOK, snapshot.Status)
			require.NotNil(t, account.RateMultiplier)
			require.Equal(t, 0.8, *account.RateMultiplier)
		})
	}
}

func TestUpstreamBillingProbeOnlyDoesNotChangeAccountRate(t *testing.T) {
	initialRate := 0.25
	account := &Account{
		ID:             18,
		Platform:       PlatformGrok,
		Type:           AccountTypeAPIKey,
		Status:         StatusActive,
		Concurrency:    1,
		RateMultiplier: &initialRate,
		Credentials: map[string]any{
			"api_key":  "sk-sensitive",
			"base_url": "https://upstream.example",
		},
		Extra: map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
	}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{account.ID: account}}
	svc := newUpstreamBillingProbeTestService(repo, &upstreamBillingProbeHTTPStub{}, &upstreamBillingProbeSettingRepo{})

	snapshot, err := svc.ProbeAccount(context.Background(), account.ID)

	require.NoError(t, err)
	require.Equal(t, UpstreamBillingProbeStatusOK, snapshot.Status)
	require.NotNil(t, account.RateMultiplier)
	require.Equal(t, initialRate, *account.RateMultiplier)
	require.Contains(t, account.Extra, UpstreamBillingProbeExtraKey)
}

func TestUpstreamBillingProbeSyncRateRangeAndPrecision(t *testing.T) {
	tests := []struct {
		name  string
		value float64
		want  float64
		ok    bool
	}{
		{name: "round to four decimals", value: 0.07654, want: 0.0765, ok: true},
		{name: "maximum", value: upstreamBillingRateSyncMaxMultiplier, want: upstreamBillingRateSyncMaxMultiplier, ok: true},
		// 0 会让 accountCost 恒为 0，账号配额与成本告警全部静默失效，
		// 自动写回一律拒绝（管理员手工设 0 仍然允许）。
		{name: "zero is rejected", value: 0, ok: false},
		{name: "positive below database precision rounds to zero", value: 0.00001, ok: false},
		{name: "just above the write-back ceiling", value: 100.0001, ok: false},
		{name: "column ceiling is far above the write-back ceiling", value: 999999.9999, ok: false},
		{name: "negative", value: -1, ok: false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, ok := upstreamBillingProbeSyncRate(map[string]any{"resolved_rate_multiplier": tt.value})
			require.Equal(t, tt.ok, ok)
			if tt.ok {
				require.Equal(t, tt.want, got)
			}
		})
	}
}

// 只读取 resolved（时间无关的基准倍率）：effective 含探测那一刻的高峰系数，
// 写回它会把一个探测周期的峰值/谷值冻结进静态列。
func TestUpstreamBillingProbeSyncRateIgnoresEffectiveRate(t *testing.T) {
	got, ok := upstreamBillingProbeSyncRate(map[string]any{
		"resolved_rate_multiplier":  0.6,
		"effective_rate_multiplier": 0.9,
	})
	require.True(t, ok)
	require.Equal(t, 0.6, got)

	_, ok = upstreamBillingProbeSyncRate(map[string]any{"effective_rate_multiplier": 0.9})
	require.False(t, ok)
}

// 上游声明超出自动写回值域时保持原倍率，但探测本身是成功的：
// 快照照常记 ok，不累计 failure_count、不进入退避。
func TestUpstreamBillingProbeKeepsRateWhenDeclarationOutOfSyncRange(t *testing.T) {
	for _, tt := range []struct {
		name     string
		declared string
	}{
		{name: "zero", declared: "0"},
		{name: "above ceiling", declared: "1000"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			initialRate := 0.25
			account := &Account{
				ID:             21,
				Platform:       PlatformOpenAI,
				Type:           AccountTypeAPIKey,
				Status:         StatusActive,
				Concurrency:    1,
				RateMultiplier: &initialRate,
				Credentials: map[string]any{
					"api_key":  "sk-sensitive",
					"base_url": "https://upstream.example",
				},
				Extra: map[string]any{
					UpstreamBillingProbeEnabledExtraKey:    true,
					UpstreamBillingRateSyncEnabledExtraKey: true,
				},
			}
			repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{account.ID: account}}
			upstream := &httpUpstreamRecorder{resp: &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body: io.NopCloser(strings.NewReader(fmt.Sprintf(`{
					"object":"sub2api.key_billing",
					"schema_version":1,
					"billing_scope":"token",
					"group_rate_multiplier":%[1]s,
					"resolved_rate_multiplier":%[1]s,
					"peak_rate_enabled":false,
					"effective_rate_multiplier":%[1]s,
					"observed_at":"2026-07-13T01:00:00Z"
				}`, tt.declared))),
			}}
			svc := newUpstreamBillingProbeTestService(repo, upstream, &upstreamBillingProbeSettingRepo{})

			snapshot, err := svc.ProbeAccount(context.Background(), account.ID)

			require.NoError(t, err)
			require.Equal(t, UpstreamBillingProbeStatusOK, snapshot.Status)
			require.Zero(t, snapshot.FailureCount)
			require.Nil(t, snapshot.SyncedRateMultiplier)
			require.NotNil(t, account.RateMultiplier)
			require.Equal(t, initialRate, *account.RateMultiplier)
			// 原始声明仍进快照供展示。
			require.Equal(t, snapshot.Data["resolved_rate_multiplier"], snapshot.Data["effective_rate_multiplier"])
		})
	}
}

// 未开启同步的账号只观察上游声明：声明值不适配 accounts.rate_multiplier
// 不得被记成探测失败（否则会累计 failure_count 并进入指数退避）。
func TestUpstreamBillingProbeWithoutSyncIgnoresUnusableDeclaredRate(t *testing.T) {
	account := &Account{
		ID:          22,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Concurrency: 1,
		Credentials: map[string]any{
			"api_key":  "sk-sensitive",
			"base_url": "https://upstream.example",
		},
		Extra: map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
	}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{account.ID: account}}
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body: io.NopCloser(strings.NewReader(`{
			"object":"sub2api.key_billing",
			"schema_version":1,
			"billing_scope":"token",
			"group_rate_multiplier":0,
			"resolved_rate_multiplier":0,
			"peak_rate_enabled":false,
			"effective_rate_multiplier":0,
			"observed_at":"2026-07-13T01:00:00Z"
		}`)),
	}}
	svc := newUpstreamBillingProbeTestService(repo, upstream, &upstreamBillingProbeSettingRepo{})

	snapshot, err := svc.ProbeAccount(context.Background(), account.ID)

	require.NoError(t, err)
	require.Equal(t, UpstreamBillingProbeStatusOK, snapshot.Status)
	require.Zero(t, snapshot.FailureCount)
	require.Empty(t, snapshot.LastError)
	require.Nil(t, snapshot.SyncedRateMultiplier)
	require.Equal(t, float64(0), snapshot.Data["resolved_rate_multiplier"])
	require.Nil(t, account.RateMultiplier)
}

func TestUpstreamBillingProbeRejectsMissingRequiredMultiplier(t *testing.T) {
	_, err := parseUpstreamBillingProbeResponse([]byte(`{
		"object":"sub2api.key_billing",
		"schema_version":1,
		"billing_scope":"token",
		"group_rate_multiplier":0.8,
		"peak_rate_enabled":false,
		"effective_rate_multiplier":0.8,
		"observed_at":"2026-07-13T01:00:00Z"
	}`))

	require.ErrorContains(t, err, "incomplete billing response")
}

func TestUpstreamBillingProbeDiscardsResultWhenIdentityChangesInFlight(t *testing.T) {
	account := &Account{
		ID:          19,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Concurrency: 1,
		Credentials: map[string]any{"api_key": "sk-old", "base_url": "https://upstream.example"},
		Extra:       map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
	}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{account.ID: account}}
	upstream := &upstreamBillingProbeHTTPStub{beforeResponse: func() {
		repo.mu.Lock()
		defer repo.mu.Unlock()
		repo.accounts[account.ID].Credentials = map[string]any{"api_key": "sk-new", "base_url": "https://new.example"}
	}}
	svc := newUpstreamBillingProbeTestService(repo, upstream, &upstreamBillingProbeSettingRepo{})

	snapshot, err := svc.ProbeAccount(context.Background(), account.ID)

	require.Nil(t, snapshot)
	require.ErrorIs(t, err, ErrUpstreamBillingProbeIdentityChanged)
	require.NotContains(t, repo.accounts[account.ID].Extra, UpstreamBillingProbeExtraKey)
}

func TestUpstreamBillingProbeRejectsInvalidPeakConfiguration(t *testing.T) {
	tests := []struct {
		name     string
		start    string
		end      string
		timezone string
	}{
		{name: "invalid start", start: "25:00", end: "18:00", timezone: "UTC"},
		{name: "cross midnight", start: "22:00", end: "02:00", timezone: "UTC"},
		{name: "invalid timezone", start: "09:00", end: "18:00", timezone: "Mars/Olympus"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body := fmt.Sprintf(`{
				"object":"sub2api.key_billing",
				"schema_version":1,
				"billing_scope":"token",
				"group_rate_multiplier":0.8,
				"resolved_rate_multiplier":0.8,
				"peak_rate_enabled":true,
				"peak_start":%q,
				"peak_end":%q,
				"peak_rate_multiplier":1.5,
				"applied_peak_multiplier":1,
				"effective_rate_multiplier":0.8,
				"timezone":%q,
				"observed_at":"2026-07-13T01:00:00Z"
			}`, tt.start, tt.end, tt.timezone)

			_, err := parseUpstreamBillingProbeResponse([]byte(body))
			require.ErrorContains(t, err, "invalid peak billing response")
		})
	}
}

func TestUpstreamBillingProbeRejectsInconsistentMultipliers(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{
			name: "resolved does not use user override",
			body: `{
				"object":"sub2api.key_billing","schema_version":1,"billing_scope":"token",
				"group_rate_multiplier":0.8,"user_rate_multiplier":0.5,"resolved_rate_multiplier":0.8,
				"peak_rate_enabled":false,"effective_rate_multiplier":0.8,"observed_at":"2026-07-13T01:00:00Z"
			}`,
		},
		{
			name: "effective rate does not match resolved rate",
			body: `{
				"object":"sub2api.key_billing","schema_version":1,"billing_scope":"token",
				"group_rate_multiplier":0.8,"resolved_rate_multiplier":0.8,
				"peak_rate_enabled":false,"effective_rate_multiplier":1.2,"observed_at":"2026-07-13T01:00:00Z"
			}`,
		},
		{
			name: "applied peak does not match observed window",
			body: `{
				"object":"sub2api.key_billing","schema_version":1,"billing_scope":"token",
				"group_rate_multiplier":0.8,"resolved_rate_multiplier":0.8,
				"peak_rate_enabled":true,"peak_start":"09:00","peak_end":"18:00",
				"peak_rate_multiplier":1.5,"applied_peak_multiplier":1,
				"effective_rate_multiplier":0.8,"timezone":"Asia/Shanghai","observed_at":"2026-07-13T01:00:00Z"
			}`,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			_, err := parseUpstreamBillingProbeResponse([]byte(tt.body))
			require.ErrorContains(t, err, "inconsistent")
		})
	}
}

func TestUpstreamBillingRateAtHandlesDST(t *testing.T) {
	data := map[string]any{
		"billing_scope":            "token",
		"resolved_rate_multiplier": 1.0,
		"peak_rate_enabled":        true,
		"peak_start":               "02:00",
		"peak_end":                 "04:00",
		"peak_rate_multiplier":     2.0,
		"timezone":                 "America/New_York",
	}
	beforeJump := time.Date(2026, time.March, 8, 6, 30, 0, 0, time.UTC)
	afterJump := time.Date(2026, time.March, 8, 7, 30, 0, 0, time.UTC)

	rate, ok := upstreamBillingRateAt(data, beforeJump)
	require.True(t, ok)
	require.Equal(t, 1.0, rate)
	rate, ok = upstreamBillingRateAt(data, afterJump)
	require.True(t, ok)
	require.Equal(t, 2.0, rate)
}

func TestUpstreamBillingProbeFailurePreservesLastSuccessAndRetryAfter(t *testing.T) {
	receivedAt := time.Date(2026, time.July, 12, 12, 0, 0, 0, time.UTC)
	initialRate := 0.35
	previous := &UpstreamBillingProbeSnapshot{
		Status:       UpstreamBillingProbeStatusOK,
		Data:         map[string]any{"effective_rate_multiplier": 0.5},
		ReceivedAt:   &receivedAt,
		FailureCount: 1,
	}
	account := &Account{
		ID:             18,
		Platform:       PlatformOpenAI,
		Type:           AccountTypeAPIKey,
		Status:         StatusActive,
		Concurrency:    1,
		RateMultiplier: &initialRate,
		Credentials:    map[string]any{"api_key": "sk-test", "base_url": "https://upstream.example"},
		Extra: map[string]any{
			UpstreamBillingProbeEnabledExtraKey: true,
			UpstreamBillingProbeExtraKey:        previous,
		},
	}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{account.ID: account}}
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusTooManyRequests,
		Header:     http.Header{"Retry-After": []string{"14400"}},
		Body:       io.NopCloser(strings.NewReader(`{"error":"do not persist this"}`)),
	}}
	svc := newUpstreamBillingProbeTestService(repo, upstream, &upstreamBillingProbeSettingRepo{})
	fixedNow := time.Date(2026, time.July, 13, 2, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return fixedNow }

	snapshot, err := svc.ProbeAccount(context.Background(), account.ID)
	require.NoError(t, err)
	require.Equal(t, UpstreamBillingProbeStatusFailed, snapshot.Status)
	require.Equal(t, previous.Data, snapshot.Data)
	require.Equal(t, previous.ReceivedAt, snapshot.ReceivedAt)
	require.NotNil(t, snapshot.FreshUntil)
	require.Equal(t, receivedAt.Add(time.Hour), *snapshot.FreshUntil)
	require.Equal(t, 2, snapshot.FailureCount)
	require.Equal(t, "http_error", snapshot.LastError)
	// Retry-After is capped at upstreamBillingProbeMaxRetryAfter (15m) so malicious
	// upstream headers cannot pin probing indefinitely.
	require.False(t, snapshot.NextProbeAt.Before(fixedNow.Add(upstreamBillingProbeMaxRetryAfter)))
	require.True(t, snapshot.NextProbeAt.Before(fixedNow.Add(time.Hour)))
	require.NotContains(t, snapshot.LastError, "do not persist")
	require.NotNil(t, account.RateMultiplier)
	require.Equal(t, initialRate, *account.RateMultiplier)
}

func TestUpstreamBillingProbeRetryAfterIsNotShortened(t *testing.T) {
	delay := nextProbeDelay(30, 48*time.Hour)
	require.Equal(t, 48*time.Hour, delay)
}

// unsupported 账号按固定 10 分钟重探：这是「识别到了就自动填、10 分钟刷一次」
// 的直接要求。上游明确要求更久的 Retry-After 时仍然照办。
func TestUpstreamBillingProbeUnsupportedDelayIsTenMinutes(t *testing.T) {
	require.Equal(t, 10*time.Minute, unsupportedProbeDelay(0))
	require.Equal(t, 10*time.Minute, unsupportedProbeDelay(time.Minute))

	// Retry-After 是上游的明确指令：更长时原样保留，不被本地节奏缩短。
	require.Equal(t, 48*time.Hour, unsupportedProbeDelay(48*time.Hour))
	require.Equal(t, time.Hour, unsupportedProbeDelay(time.Hour))
}

// 10 分钟重探只影响 unsupported 账号的节奏，手动探测不受影响。
func TestUpstreamBillingProbeUnsupportedRetriesEveryTenMinutes(t *testing.T) {
	// Ollama Cloud 形态：官方域，不发请求直接落 unsupported。
	account := &Account{
		ID:          31,
		Platform:    PlatformAnthropic,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Concurrency: 1,
		Credentials: map[string]any{"api_key": "sk-ollama", "base_url": "https://ollama.com/v1"},
		Extra:       map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
	}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{account.ID: account}}
	upstream := &upstreamBillingProbeHTTPStub{}
	settingsRepo := &upstreamBillingProbeSettingRepo{values: map[string]string{
		SettingKeyUpstreamBillingProbeSettings: `{"enabled":true,"interval_minutes":30}`,
	}}
	svc := newUpstreamBillingProbeTestService(repo, upstream, settingsRepo)
	start := time.Date(2026, time.July, 26, 2, 0, 0, 0, time.UTC)
	now := start
	svc.now = func() time.Time { return now }

	require.NoError(t, svc.RunDue(context.Background()))
	first := decodeUpstreamBillingProbeSnapshot(account.Extra)
	require.NotNil(t, first)
	require.Equal(t, UpstreamBillingProbeStatusUnsupported, first.Status)
	require.Equal(t, start, first.LastAttemptAt)
	require.Equal(t, start.Add(10*time.Minute), first.NextProbeAt)
	require.Zero(t, upstream.calls.Load())

	// 9 分钟后还没到点：runner 跳过该账号。
	now = start.Add(9 * time.Minute)
	require.NoError(t, svc.RunDue(context.Background()))
	deferred := decodeUpstreamBillingProbeSnapshot(account.Extra)
	require.NotNil(t, deferred)
	require.Equal(t, first.LastAttemptAt, deferred.LastAttemptAt)

	// 到 10 分钟：runner 重新探测，next_probe_at 继续前进。
	now = start.Add(10 * time.Minute)
	require.NoError(t, svc.RunDue(context.Background()))
	retried := decodeUpstreamBillingProbeSnapshot(account.Extra)
	require.NotNil(t, retried)
	require.Equal(t, now, retried.LastAttemptAt)
	require.Equal(t, now.Add(10*time.Minute), retried.NextProbeAt)

	// 手动探测无视退避窗口，管理员随时可以重试。
	manual, err := svc.ProbeAccount(context.Background(), account.ID)
	require.NoError(t, err)
	require.Equal(t, UpstreamBillingProbeStatusUnsupported, manual.Status)
	require.Equal(t, now, manual.LastAttemptAt)
	require.Equal(t, 3, manual.FailureCount)
}

func TestUpstreamBillingProbeEmptyResponseIsPersistedAsFailure(t *testing.T) {
	account := &Account{
		ID:          21,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Concurrency: 1,
		Credentials: map[string]any{"api_key": "sk-test", "base_url": "https://upstream.example"},
	}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{account.ID: account}}
	svc := newUpstreamBillingProbeTestService(repo, &httpUpstreamRecorder{}, &upstreamBillingProbeSettingRepo{})
	fixedNow := time.Date(2026, time.July, 13, 2, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return fixedNow }

	snapshot, err := svc.ProbeAccount(context.Background(), account.ID)
	require.NoError(t, err)
	require.Equal(t, UpstreamBillingProbeStatusFailed, snapshot.Status)
	require.Equal(t, "empty_response", snapshot.LastError)
	require.False(t, snapshot.NextProbeAt.Before(fixedNow.Add(24*time.Minute)))
	require.False(t, snapshot.NextProbeAt.After(fixedNow.Add(36*time.Minute)))

	snapshot, err = svc.ProbeAccount(context.Background(), account.ID)
	require.NoError(t, err)
	require.Equal(t, 2, snapshot.FailureCount)
	require.False(t, snapshot.NextProbeAt.Before(fixedNow.Add(24*time.Minute)))
	require.False(t, snapshot.NextProbeAt.After(fixedNow.Add(36*time.Minute)))
}

func TestUpstreamBillingProbeUnsupportedAndAccountToggle(t *testing.T) {
	account := &Account{
		ID:          19,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Concurrency: 1,
		Credentials: map[string]any{"api_key": "sk-test", "base_url": "https://upstream.example"},
	}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{account.ID: account}}
	upstream := &httpUpstreamRecorder{resp: &http.Response{
		StatusCode: http.StatusNotFound,
		Header:     http.Header{},
		Body:       io.NopCloser(strings.NewReader("not found")),
	}}
	svc := newUpstreamBillingProbeTestService(repo, upstream, &upstreamBillingProbeSettingRepo{})
	fixedNow := time.Date(2026, time.July, 13, 2, 0, 0, 0, time.UTC)
	svc.now = func() time.Time { return fixedNow }

	require.NoError(t, svc.SetAccountEnabled(context.Background(), account.ID, true))
	require.Equal(t, true, account.Extra[UpstreamBillingProbeEnabledExtraKey])
	account.Extra[UpstreamBillingRateSyncEnabledExtraKey] = true
	snapshot, err := svc.ProbeAccount(context.Background(), account.ID)
	require.NoError(t, err)
	require.Equal(t, UpstreamBillingProbeStatusUnsupported, snapshot.Status)
	require.Equal(t, "unsupported", snapshot.LastError)
	// unsupported 也按固定 10 分钟重探，不再按 interval×8 拉到数小时。
	require.Equal(t, fixedNow.Add(10*time.Minute), snapshot.NextProbeAt)

	snapshot, err = svc.ProbeAccount(context.Background(), account.ID)
	require.NoError(t, err)
	require.Equal(t, 2, snapshot.FailureCount)
	require.Equal(t, fixedNow.Add(10*time.Minute), snapshot.NextProbeAt)
	require.NoError(t, svc.SetAccountEnabled(context.Background(), account.ID, false))
	require.Equal(t, false, account.Extra[UpstreamBillingProbeEnabledExtraKey])
	require.Equal(t, false, account.Extra[UpstreamBillingRateSyncEnabledExtraKey])

	invalid := &Account{ID: 20, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	repo.accounts[invalid.ID] = invalid
	err = svc.SetAccountEnabled(context.Background(), invalid.ID, true)
	require.True(t, errors.Is(err, ErrUpstreamBillingProbeAccountInvalid))
}

func TestUpstreamBillingProbeRunnerIsBoundedAndManualProbeIgnoresSwitches(t *testing.T) {
	accounts := make(map[int64]*Account, 25)
	for id := int64(1); id <= 25; id++ {
		accounts[id] = &Account{
			ID:          id,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Concurrency: 1,
			Credentials: map[string]any{
				"api_key":  fmt.Sprintf("synthetic-key-%d", id),
				"base_url": fmt.Sprintf("https://upstream-%d.example", id),
			},
			Extra: map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
		}
	}
	repo := &upstreamBillingProbeAccountRepo{accounts: accounts}
	settingsRepo := &upstreamBillingProbeSettingRepo{values: map[string]string{
		SettingKeyUpstreamBillingProbeSettings: `{"enabled":true,"interval_minutes":30}`,
	}}
	upstream := &upstreamBillingProbeHTTPStub{}
	svc := newUpstreamBillingProbeTestService(repo, upstream, settingsRepo)
	svc.now = func() time.Time { return time.Date(2026, time.July, 13, 2, 0, 0, 0, time.UTC) }

	require.NoError(t, svc.RunDue(context.Background()))
	require.Equal(t, int64(20), upstream.probes.Load())
	// Each probe is a rate request followed by a balance request.
	require.Equal(t, int64(40), upstream.calls.Load())

	settingsRepo.mu.Lock()
	settingsRepo.values[SettingKeyUpstreamBillingProbeSettings] = `{"enabled":false,"interval_minutes":30}`
	settingsRepo.mu.Unlock()
	require.NoError(t, svc.RunDue(context.Background()))
	require.Equal(t, int64(20), upstream.probes.Load())

	accounts[25].Extra[UpstreamBillingProbeEnabledExtraKey] = false
	manualRate := 0.25
	accounts[25].RateMultiplier = &manualRate
	snapshot, err := svc.ProbeAccount(context.Background(), 25)
	require.NoError(t, err)
	require.Equal(t, UpstreamBillingProbeStatusOK, snapshot.Status)
	require.Equal(t, int64(21), upstream.probes.Load())
	require.NotNil(t, accounts[25].RateMultiplier)
	require.Equal(t, manualRate, *accounts[25].RateMultiplier)
}

func TestUpstreamBillingProbeRunnerRechecksEnabledAfterDueSelection(t *testing.T) {
	account := &Account{
		ID:          26,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Concurrency: 1,
		Credentials: map[string]any{"api_key": "sk-test", "base_url": "https://upstream.example"},
		Extra:       map[string]any{UpstreamBillingProbeEnabledExtraKey: false},
	}
	staleDue := *account
	staleDue.Extra = map[string]any{UpstreamBillingProbeEnabledExtraKey: true}
	baseRepo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{account.ID: account}}
	repo := &staleDueUpstreamBillingProbeAccountRepo{upstreamBillingProbeAccountRepo: baseRepo, due: []Account{staleDue}}
	settingsRepo := &upstreamBillingProbeSettingRepo{values: map[string]string{
		SettingKeyUpstreamBillingProbeSettings: `{"enabled":true,"interval_minutes":30}`,
	}}
	upstream := &upstreamBillingProbeHTTPStub{}
	svc := newUpstreamBillingProbeTestService(repo, upstream, settingsRepo)

	require.NoError(t, svc.RunDue(context.Background()))
	require.Zero(t, upstream.calls.Load())
	require.NotContains(t, account.Extra, UpstreamBillingProbeExtraKey)
}

func TestUpstreamBillingProbeNeverDowngradesMissingConfiguredProxyToDirect(t *testing.T) {
	proxyID := int64(7)
	for _, tc := range []struct {
		name       string
		proxy      *Proxy
		wantReason string
		wantErr    error
	}{
		{name: "missing hydrated proxy", wantReason: "proxy_unavailable"},
		{name: "mismatched hydrated proxy", proxy: &Proxy{ID: 8, Protocol: "http", Host: "127.0.0.1", Port: 8080}, wantErr: ErrUpstreamBillingProbeIdentityChanged},
	} {
		t.Run(tc.name, func(t *testing.T) {
			account := &Account{
				ID:          27,
				Platform:    PlatformOpenAI,
				Type:        AccountTypeAPIKey,
				Status:      StatusActive,
				Concurrency: 1,
				Credentials: map[string]any{"api_key": "sk-sensitive", "base_url": "https://upstream.example"},
				ProxyID:     &proxyID,
				Proxy:       tc.proxy,
			}
			repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{account.ID: account}}
			upstream := &upstreamBillingProbeHTTPStub{}
			svc := newUpstreamBillingProbeTestService(repo, upstream, &upstreamBillingProbeSettingRepo{})

			snapshot, err := svc.ProbeAccount(context.Background(), account.ID)
			if tc.wantErr != nil {
				require.ErrorIs(t, err, tc.wantErr)
				require.Nil(t, snapshot)
			} else {
				require.NoError(t, err)
				require.Equal(t, UpstreamBillingProbeStatusFailed, snapshot.Status)
				require.Equal(t, tc.wantReason, snapshot.LastError)
			}
			require.Zero(t, upstream.calls.Load())
			if tc.wantErr != nil {
				require.NotContains(t, account.Extra, UpstreamBillingProbeExtraKey)
			}
		})
	}
}

func TestUpstreamBillingProbeRunnerOnlyScansOnLeader(t *testing.T) {
	account := &Account{
		ID:          31,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Concurrency: 1,
		Credentials: map[string]any{"api_key": "sk-test", "base_url": "https://upstream.example"},
		Extra:       map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
	}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{account.ID: account}}
	upstream := &upstreamBillingProbeHTTPStub{}
	cache := &fakeLeaderLockCache{}
	lockKey := upstreamBillingProbeLeaderLockKeyAt(time.Now())
	peer := newUpstreamBillingProbeTestService(repo, upstream, &upstreamBillingProbeSettingRepo{})
	peer.instanceID = "peer"
	peer.SetLeaderLock(cache, nil)
	_, acquired, err := peer.tryAcquireLeaderLock(context.Background(), lockKey)
	require.NoError(t, err)
	require.True(t, acquired)
	svc := newUpstreamBillingProbeTestService(repo, upstream, &upstreamBillingProbeSettingRepo{})
	svc.SetLeaderLock(cache, nil)

	require.NoError(t, svc.RunDue(context.Background()))
	require.Zero(t, upstream.calls.Load())

	require.NoError(t, cache.ReleaseLeaderLock(context.Background(), lockKey, "peer"))
	require.NoError(t, svc.RunDue(context.Background()))
	require.Equal(t, int64(1), upstream.probes.Load())
}

func TestUpstreamBillingProbeLeaderLockFailsClosedOnCacheError(t *testing.T) {
	svc := newUpstreamBillingProbeTestService(&upstreamBillingProbeAccountRepo{}, &upstreamBillingProbeHTTPStub{}, &upstreamBillingProbeSettingRepo{})
	svc.SetLeaderLock(&fakeLeaderLockCache{acquireErr: context.DeadlineExceeded}, nil)

	release, acquired, err := svc.tryAcquireLeaderLock(context.Background(), upstreamBillingProbeLeaderLockKeyAt(time.Now()))

	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.False(t, acquired)
	require.Nil(t, release)
}

func TestUpstreamBillingProbeLeaderLockUsesCadenceBuckets(t *testing.T) {
	cache := &fakeLeaderLockCache{}
	first := newUpstreamBillingProbeTestService(&upstreamBillingProbeAccountRepo{}, &upstreamBillingProbeHTTPStub{}, &upstreamBillingProbeSettingRepo{})
	second := newUpstreamBillingProbeTestService(&upstreamBillingProbeAccountRepo{}, &upstreamBillingProbeHTTPStub{}, &upstreamBillingProbeSettingRepo{})
	first.SetLeaderLock(cache, nil)
	second.SetLeaderLock(cache, nil)
	beforeBoundary := time.Unix(59, 0)
	afterBoundary := beforeBoundary.Add(time.Second)

	releaseFirst, acquired, err := first.tryAcquireLeaderLock(context.Background(), upstreamBillingProbeLeaderLockKeyAt(beforeBoundary))
	require.NoError(t, err)
	require.True(t, acquired)
	releaseSecond, acquired, err := second.tryAcquireLeaderLock(context.Background(), upstreamBillingProbeLeaderLockKeyAt(afterBoundary))
	require.NoError(t, err)
	require.True(t, acquired, "the prior cadence lock must not suppress the next cadence")
	releaseFirst()
	releaseSecond()
}

func TestUpstreamBillingProbeFiveInstancesRunOneConcurrentBatch(t *testing.T) {
	account := &Account{
		ID:          32,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Concurrency: 1,
		Credentials: map[string]any{"api_key": "sk-test", "base_url": "http://127.0.0.1:8080"},
		Extra:       map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
	}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{account.ID: account}}
	settingsRepo := &upstreamBillingProbeSettingRepo{values: map[string]string{
		SettingKeyUpstreamBillingProbeSettings: `{"enabled":true,"interval_minutes":30}`,
	}}
	cache := &fakeLeaderLockCache{}
	entered := make(chan struct{})
	unblock := make(chan struct{})
	var enteredOnce sync.Once
	upstream := &upstreamBillingProbeHTTPStub{beforeResponse: func() {
		enteredOnce.Do(func() { close(entered) })
		<-unblock
	}}

	start := make(chan struct{})
	results := make(chan error, 5)
	for range 5 {
		svc := newUpstreamBillingProbeTestService(repo, upstream, settingsRepo)
		svc.SetLeaderLock(cache, nil)
		go func() {
			<-start
			results <- svc.RunDue(context.Background())
		}()
	}
	close(start)

	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("leader did not start the probe batch")
	}
	for range 4 {
		select {
		case err := <-results:
			require.NoError(t, err)
		case <-time.After(time.Second):
			t.Fatal("non-leader instance did not skip the active batch")
		}
	}
	require.Equal(t, int64(1), upstream.probes.Load())
	close(unblock)
	require.NoError(t, <-results)
	require.Equal(t, int64(1), upstream.probes.Load())
}

func TestUpstreamBillingProbeManualBatchesShareConcurrencyLimit(t *testing.T) {
	accounts := make(map[int64]*Account, 12)
	for id := int64(1); id <= 12; id++ {
		accounts[id] = &Account{
			ID:          id,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Concurrency: 1,
			Credentials: map[string]any{
				"api_key":  fmt.Sprintf("synthetic-batch-key-%d", id),
				"base_url": fmt.Sprintf("http://127.0.0.1:%d", 8080+id),
			},
		}
	}
	repo := &upstreamBillingProbeAccountRepo{accounts: accounts}
	settingsRepo := &upstreamBillingProbeSettingRepo{values: map[string]string{
		SettingKeyUpstreamBillingProbeSettings: `{"enabled":true,"interval_minutes":30}`,
	}}
	entered := make(chan struct{}, len(accounts))
	unblock := make(chan struct{})
	var unblockOnce sync.Once
	release := func() { unblockOnce.Do(func() { close(unblock) }) }
	t.Cleanup(release)
	upstream := &upstreamBillingProbeHTTPStub{beforeResponse: func() {
		entered <- struct{}{}
		<-unblock
	}}
	svc := newUpstreamBillingProbeTestService(repo, upstream, settingsRepo)

	results := make(chan []UpstreamBillingProbeResult, 3)
	for batch := 0; batch < 3; batch++ {
		firstID := int64(batch*4 + 1)
		ids := []int64{firstID, firstID + 1, firstID + 2, firstID + 3}
		go func() { results <- svc.ProbeAccounts(context.Background(), ids) }()
	}
	for range upstreamBillingProbeConcurrency {
		select {
		case <-entered:
		case <-time.After(time.Second):
			t.Fatal("shared probe slots did not fill")
		}
	}
	select {
	case <-entered:
		release()
		t.Fatal("parallel manual batches exceeded the service-wide concurrency limit")
	case <-time.After(100 * time.Millisecond):
	}
	release()

	for range 3 {
		select {
		case batchResults := <-results:
			for _, result := range batchResults {
				require.Empty(t, result.Error)
				require.NotNil(t, result.Snapshot)
			}
		case <-time.After(time.Second):
			t.Fatal("manual probe batch did not finish")
		}
	}
	require.Equal(t, int64(upstreamBillingProbeConcurrency), upstream.maxActive.Load())
}

func TestUpstreamBillingProbeManualAndScheduledRequestsShareOneNetworkProbe(t *testing.T) {
	account := &Account{
		ID:          46,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Concurrency: 1,
		Credentials: map[string]any{"api_key": "sk-test", "base_url": "https://upstream.example"},
		Extra:       map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
	}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{account.ID: account}}
	started := make(chan struct{})
	unblock := make(chan struct{})
	var startedOnce sync.Once
	upstream := &upstreamBillingProbeHTTPStub{beforeResponse: func() {
		startedOnce.Do(func() { close(started) })
		<-unblock
	}}
	svc := newUpstreamBillingProbeTestService(repo, upstream, &upstreamBillingProbeSettingRepo{})

	errs := make(chan error, 2)
	go func() {
		_, err := svc.probeScheduledAccount(context.Background(), account.ID, 30)
		errs <- err
	}()
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("scheduled probe did not reach the upstream")
	}
	manualStarted := make(chan struct{})
	go func() {
		close(manualStarted)
		_, err := svc.ProbeAccount(context.Background(), account.ID)
		errs <- err
	}()
	<-manualStarted
	time.Sleep(20 * time.Millisecond)
	close(unblock)
	require.NoError(t, <-errs)
	require.NoError(t, <-errs)
	require.Equal(t, int64(1), upstream.probes.Load())
}

func TestUpstreamBillingProbeScheduledRechecksAfterWaitingForSlot(t *testing.T) {
	account := &Account{
		ID:          47,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Concurrency: 1,
		Credentials: map[string]any{"api_key": "sk-test", "base_url": "https://upstream.example"},
		Extra:       map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
	}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{account.ID: account}}
	upstream := &upstreamBillingProbeHTTPStub{}
	svc := newUpstreamBillingProbeTestService(repo, upstream, &upstreamBillingProbeSettingRepo{})
	for range upstreamBillingProbeConcurrency {
		svc.probeSlots <- struct{}{}
	}
	result := make(chan error, 1)
	go func() {
		_, err := svc.probeScheduledAccount(context.Background(), account.ID, 30)
		result <- err
	}()
	time.Sleep(20 * time.Millisecond)
	repo.mu.Lock()
	account.Extra[UpstreamBillingProbeEnabledExtraKey] = false
	repo.mu.Unlock()
	<-svc.probeSlots

	require.NoError(t, <-result)
	require.Zero(t, upstream.calls.Load())
}

func TestUpstreamBillingProbeLeaderLockCoversStaggeredInstancesInCadenceWindow(t *testing.T) {
	account := func(id int64) *Account {
		return &Account{
			ID:          id,
			Platform:    PlatformOpenAI,
			Type:        AccountTypeAPIKey,
			Status:      StatusActive,
			Concurrency: 1,
			Credentials: map[string]any{
				"api_key":  fmt.Sprintf("synthetic-batch-key-%d", id),
				"base_url": fmt.Sprintf("http://127.0.0.1:%d", 8080+id),
			},
			Extra: map[string]any{UpstreamBillingProbeEnabledExtraKey: true},
		}
	}
	repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{41: account(41)}}
	settingsRepo := &upstreamBillingProbeSettingRepo{values: map[string]string{
		SettingKeyUpstreamBillingProbeSettings: `{"enabled":true,"interval_minutes":30}`,
	}}
	cache := &fakeLeaderLockCache{}
	upstream := &upstreamBillingProbeHTTPStub{}
	first := newUpstreamBillingProbeTestService(repo, upstream, settingsRepo)
	first.SetLeaderLock(cache, nil)

	require.NoError(t, first.RunDue(context.Background()))
	require.Equal(t, int64(1), upstream.probes.Load())
	require.Equal(t, first.instanceID, cache.heldBy(upstreamBillingProbeLeaderLockKeyAt(time.Now())))

	repo.mu.Lock()
	repo.accounts[42] = account(42)
	repo.mu.Unlock()
	staggered := newUpstreamBillingProbeTestService(repo, upstream, settingsRepo)
	staggered.SetLeaderLock(cache, nil)
	require.NoError(t, staggered.RunDue(context.Background()))
	require.Equal(t, int64(1), upstream.probes.Load(), "a staggered instance must not start a second batch inside the cadence window")
}

type contextCapturingBillingProbeUpstream struct {
	mu       sync.Mutex
	requests []*http.Request
}

func (u *contextCapturingBillingProbeUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	u.mu.Lock()
	u.requests = append(u.requests, req)
	u.mu.Unlock()
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(`{"isValid":true,"remaining":5,"unit":"USD"}`)),
	}, nil
}

func (u *contextCapturingBillingProbeUpstream) DoWithTLS(req *http.Request, proxyURL string, accountID int64, accountConcurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxyURL, accountID, accountConcurrency)
}

func TestUpstreamBillingProbeMarksRequestsPublicHostsOnlyAndNoRedirects(t *testing.T) {
	repo := &upstreamBillingProbeAccountRepo{}
	settingsRepo := &upstreamBillingProbeSettingRepo{}
	upstream := &contextCapturingBillingProbeUpstream{}
	svc := newUpstreamBillingProbeTestService(repo, upstream, settingsRepo)

	account := &Account{
		ID:          99,
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Concurrency: 1,
	}
	res := svc.fetchUpstreamProbeBody(
		context.Background(),
		account,
		upstreamBillingProbeTarget{apiKey: "test-probe-token"},
		"https://relay.example.com/v1/sub2api/billing",
		4096,
	)
	require.Empty(t, res.failure)
	require.Len(t, upstream.requests, 1)
	reqCtx := upstream.requests[0].Context()
	require.True(t, HTTPUpstreamPublicHostsOnly(reqCtx), "billing probe requests must enforce public-hosts-only dial/redirect checks")
	require.True(t, HTTPUpstreamRedirectsDisabled(reqCtx), "billing probe requests must disable redirects")

	// Redirect sanitizer must reject userinfo and control characters even on same-host targets.
	for _, badLoc := range []string{
		"https://attacker@relay.example.com/api/usage/token/",
		"https://relay.example.com/api/usage/token/\r\nX-Inject: 1",
		`https://relay.example.com\evil`,
	} {
		redirectUpstream := &contextCapturingBillingProbeUpstream{}
		redirectSvc := newUpstreamBillingProbeTestService(repo, redirectUpstream, settingsRepo)
		res := redirectSvc.fetchUpstreamProbeBodyFollowingRedirects(
			context.Background(),
			account,
			upstreamBillingProbeTarget{apiKey: "test-probe-token"},
			"https://relay.example.com/api/usage/token",
			4096,
		)
		require.Empty(t, res.failure)
		parsedCur, parseErr := http.NewRequest(http.MethodGet, "https://relay.example.com/api/usage/token", nil)
		require.NoError(t, parseErr)
		next, ok := upstreamProbeRedirectTarget(parsedCur.URL, upstreamBillingProbeHTTPResult{
			statusCode: http.StatusFound,
			header:     http.Header{"Location": []string{badLoc}},
		})
		require.False(t, ok, "redirect Location %q must be rejected", badLoc)
		require.Nil(t, next)
	}
}

func TestUpstreamBillingProbeRateSyncOverflowProducesMarshalableSnapshot(t *testing.T) {
	now := time.Now().UTC()
	account := &Account{
		ID:       701,
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Extra: map[string]any{
			UpstreamBillingProbeEnabledExtraKey:    true,
			UpstreamBillingRateSyncEnabledExtraKey: true,
		},
	}

	t.Run("positive_overflow_1e308_snapshot_marshalable", func(t *testing.T) {
		body := []byte(`{"object":"sub2api.key_billing","schema_version":1,"billing_scope":"token","group_rate_multiplier":1e308,"resolved_rate_multiplier":1e308,"peak_rate_enabled":false,"effective_rate_multiplier":1e308,"observed_at":"2026-12-03T18:00:00Z"}`)
		snap, syncRate := upstreamBillingRateSnapshotFromResultWithOptions(
			account,
			5,
			now,
			upstreamBillingProbeHTTPResult{
				statusCode: http.StatusOK,
				body:       body,
			},
			1.0,
			false,
			nil,
		)
		require.Nil(t, syncRate)
		require.NotNil(t, snap)
		require.Equal(t, UpstreamBillingProbeStatusOK, snap.Status)
		require.Equal(t, "out_of_range", snap.RateSyncRejectedReason)
		require.NotNil(t, snap.RateSyncRejectedValue)
		require.False(t, math.IsInf(*snap.RateSyncRejectedValue, 0), "RateSyncRejectedValue must never be Inf")
		require.False(t, math.IsNaN(*snap.RateSyncRejectedValue), "RateSyncRejectedValue must never be NaN")
		require.Equal(t, 1e308, *snap.RateSyncRejectedValue)

		encoded, err := json.Marshal(snap)
		require.NoError(t, err, "snapshot with extreme rejected multiplier must remain JSON-marshalable")
		require.Contains(t, string(encoded), "rate_sync_rejected_value")
	})

	t.Run("negative_overflow_neg1e308_validator_finite", func(t *testing.T) {
		_, reason, declared, valid := validateUpstreamBillingProbeSyncRate(
			map[string]any{"resolved_rate_multiplier": -1e308},
			1.0,
			false,
			nil,
		)
		require.False(t, valid)
		require.Equal(t, "out_of_range", reason)
		require.NotNil(t, declared)
		require.False(t, math.IsInf(*declared, 0), "declared rejected value must never be -Inf")
		require.False(t, math.IsNaN(*declared), "declared rejected value must never be NaN")
		require.Equal(t, -1e308, *declared)
	})
}

func TestUpstreamBillingProbeRebaselineAndPerAccountIntervals(t *testing.T) {
	t.Run("rebaseline_allows_large_jump_once_within_ttl_and_enforces_legal_bounds", func(t *testing.T) {
		now := time.Date(2026, 12, 16, 1, 0, 0, 0, time.UTC)
		oldRate := 0.3
		account := &Account{
			ID:             711,
			Platform:       PlatformOpenAI,
			Type:           AccountTypeAPIKey,
			RateMultiplier: &oldRate,
			Extra: map[string]any{
				UpstreamBillingProbeEnabledExtraKey:       true,
				UpstreamBillingRateSyncEnabledExtraKey:    true,
				UpstreamBillingRateSyncRebaselineExtraKey: NewUpstreamBillingRateSyncRebaselineDeadline(now),
			},
		}
		// Jump from 0.3x -> 2.0x (>3x ratio): without rebaseline would be rejected as spike_too_high;
		// with unexpired RFC3339 rebaseline deadline it must succeed once!
		body := []byte(`{"object":"sub2api.key_billing","schema_version":1,"billing_scope":"token","group_rate_multiplier":2.0,"resolved_rate_multiplier":2.0,"peak_rate_enabled":false,"effective_rate_multiplier":2.0,"observed_at":"2026-12-16T01:00:00Z"}`)
		snap, syncRate := upstreamBillingRateSnapshotFromResultWithOptions(
			account, 30, now.Add(time.Minute),
			upstreamBillingProbeHTTPResult{statusCode: http.StatusOK, body: body},
			oldRate, false, nil,
		)
		require.NotNil(t, syncRate)
		require.InDelta(t, 2.0, *syncRate, 1e-9)
		require.Empty(t, snap.RateSyncRejectedReason)

		// Expired rebaseline deadline (past 15m TTL) must be ignored -> blocked as spike_too_high.
		snapExpired, syncRateExpired := upstreamBillingRateSnapshotFromResultWithOptions(
			account, 30, now.Add(UpstreamBillingRateSyncRebaselineTTL+time.Second),
			upstreamBillingProbeHTTPResult{statusCode: http.StatusOK, body: body},
			oldRate, false, nil,
		)
		require.Nil(t, syncRateExpired)
		require.Equal(t, "spike_too_high", snapExpired.RateSyncRejectedReason)

		// Bare boolean true without TTL must NOT bypass the delta guard.
		account.Extra[UpstreamBillingRateSyncRebaselineExtraKey] = true
		snapBool, syncRateBool := upstreamBillingRateSnapshotFromResultWithOptions(
			account, 30, now,
			upstreamBillingProbeHTTPResult{statusCode: http.StatusOK, body: body},
			oldRate, false, nil,
		)
		require.Nil(t, syncRateBool)
		require.Equal(t, "spike_too_high", snapBool.RateSyncRejectedReason)

		// Without rebaseline, same jump from 0.3x -> 2.0x is blocked as spike_too_high.
		delete(account.Extra, UpstreamBillingRateSyncRebaselineExtraKey)
		snap2, syncRate2 := upstreamBillingRateSnapshotFromResultWithOptions(
			account, 30, now,
			upstreamBillingProbeHTTPResult{statusCode: http.StatusOK, body: body},
			oldRate, false, nil,
		)
		require.Nil(t, syncRate2)
		require.Equal(t, "spike_too_high", snap2.RateSyncRejectedReason)

		// Even WITH active rebaseline deadline, out-of-range (>100 or <=0) must still be rejected!
		account.Extra[UpstreamBillingRateSyncRebaselineExtraKey] = NewUpstreamBillingRateSyncRebaselineDeadline(now)
		badBody := []byte(`{"object":"sub2api.key_billing","schema_version":1,"billing_scope":"token","group_rate_multiplier":150,"resolved_rate_multiplier":150,"peak_rate_enabled":false,"effective_rate_multiplier":150,"observed_at":"2026-12-16T01:00:00Z"}`)
		snap3, syncRate3 := upstreamBillingRateSnapshotFromResultWithOptions(
			account, 30, now,
			upstreamBillingProbeHTTPResult{statusCode: http.StatusOK, body: badBody},
			oldRate, false, nil,
		)
		require.Nil(t, syncRate3)
		require.Equal(t, "out_of_range", snap3.RateSyncRejectedReason)
	})

	t.Run("per_account_interval_validation_and_resolution", func(t *testing.T) {
		// Valid overrides normalize cleanly and resolve over global base intervals.
		extra := map[string]any{
			UpstreamBillingProbeIntervalMinutesExtraKey:        float64(10),
			UpstreamBillingProbeBalanceIntervalMinutesExtraKey: float64(45),
		}
		require.NoError(t, ValidateAndNormalizeUpstreamBillingProbeIntervalsExtra(extra))
		require.Equal(t, 10, extra[UpstreamBillingProbeIntervalMinutesExtraKey])
		require.Equal(t, 45, extra[UpstreamBillingProbeBalanceIntervalMinutesExtraKey])

		acc := &Account{ID: 712, Extra: extra}
		rateInt, balInt := resolveAccountProbeIntervalsFromBase(acc, 30, 60)
		require.Equal(t, 10, rateInt)
		require.Equal(t, 45, balInt)

		// Setting only rate interval while leaving balance interval blank must keep global baseBalanceMinutes.
		rateOnlyAcc := &Account{ID: 713, Extra: map[string]any{
			UpstreamBillingProbeIntervalMinutesExtraKey: 15,
		}}
		rateInt, balInt = resolveAccountProbeIntervalsFromBase(rateOnlyAcc, 30, 60)
		require.Equal(t, 15, rateInt)
		require.Equal(t, 60, balInt)

		// 0 / nil removes override -> falls back to global defaults.
		extraZero := map[string]any{
			UpstreamBillingProbeIntervalMinutesExtraKey:        0,
			UpstreamBillingProbeBalanceIntervalMinutesExtraKey: nil,
		}
		require.NoError(t, ValidateAndNormalizeUpstreamBillingProbeIntervalsExtra(extraZero))
		require.NotContains(t, extraZero, UpstreamBillingProbeIntervalMinutesExtraKey)
		require.NotContains(t, extraZero, UpstreamBillingProbeBalanceIntervalMinutesExtraKey)
		rateInt, balInt = resolveAccountProbeIntervalsFromBase(&Account{ID: 712, Extra: extraZero}, 30, 60)
		require.Equal(t, 30, rateInt)
		require.Equal(t, 60, balInt)

		// Invalid values / types (including float64/int64 overflow) are rejected.
		for _, bad := range []any{-1, 4, 1441, 10.5, float64(1e20), -float64(1e20), math.NaN(), math.Inf(1), int64(1 << 40), json.Number("999999999999999999"), "15", true, map[string]any{}} {
			m := map[string]any{UpstreamBillingProbeIntervalMinutesExtraKey: bad}
			require.Error(t, ValidateAndNormalizeUpstreamBillingProbeIntervalsExtra(m), "bad=%#v", bad)
		}
	})

	t.Run("schedule_account_probe_async_coalesces_with_singleflight", func(t *testing.T) {
		started := make(chan struct{}, 1)
		release := make(chan struct{})
		oldRate := 0.3
		account := &Account{
			ID:             715,
			Platform:       PlatformOpenAI,
			Type:           AccountTypeAPIKey,
			Status:         StatusActive,
			Concurrency:    1,
			RateMultiplier: &oldRate,
			Credentials:    map[string]any{"api_key": "test-probe-token", "base_url": "https://93.184.216.34"},
			Extra: map[string]any{
				UpstreamBillingProbeEnabledExtraKey:       true,
				UpstreamBillingRateSyncEnabledExtraKey:    true,
				UpstreamBillingRateSyncRebaselineExtraKey: NewUpstreamBillingRateSyncRebaselineDeadline(time.Now().UTC()),
			},
		}
		repo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{715: account}}
		var calls atomic.Int32
		upstream := &funcBillingProbeUpstream{
			fn: func(req *http.Request) (*http.Response, error) {
				if strings.HasSuffix(req.URL.Path, "/v1/sub2api/billing") {
					if calls.Add(1) == 1 {
						select {
						case started <- struct{}{}:
						default:
						}
						<-release
					}
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"object":"sub2api.key_billing","schema_version":1,"billing_scope":"token","group_rate_multiplier":0.4,"resolved_rate_multiplier":0.4,"peak_rate_enabled":false,"effective_rate_multiplier":0.4,"observed_at":"2026-12-16T01:00:00Z"}`)),
					}, nil
				}
				return &http.Response{StatusCode: http.StatusNotFound, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(""))}, nil
			},
		}
		svc := newUpstreamBillingProbeTestService(repo, upstream, &upstreamBillingProbeSettingRepo{})
		svc.ScheduleAccountProbeAsync(715)
		<-started
		// Concurrent manual ProbeAccount must coalesce onto the in-flight singleflight call.
		done := make(chan *UpstreamBillingProbeSnapshot, 1)
		go func() {
			res, err := svc.ProbeAccount(context.Background(), 715)
			require.NoError(t, err)
			done <- res
		}()
		time.Sleep(25 * time.Millisecond)
		close(release)
		res := <-done
		svc.Stop()
		require.NotNil(t, res)
		require.Equal(t, UpstreamBillingProbeStatusOK, res.Status)
		require.NotNil(t, account.RateMultiplier)
		require.InDelta(t, 0.4, *account.RateMultiplier, 1e-9)
		require.Equal(t, int32(1), calls.Load(), "async and manual probe must coalesce into one upstream billing request")
	})

	t.Run("clamp_deadlines_preserves_backoff_and_respects_blank_balance_interval", func(t *testing.T) {
		now := time.Date(2026, 12, 16, 12, 0, 0, 0, time.UTC)
		farFuture := now.Add(3 * time.Hour)

		// 1. Healthy snapshot with only rateMinutes=15 (balanceMinutes=0) clamps rate only, leaving balance untouched.
		healthy := &UpstreamBillingProbeSnapshot{
			Status:          UpstreamBillingProbeStatusOK,
			LastAttemptAt:   now,
			NextProbeAt:     farFuture,
			RateNextProbeAt: probeTimePtr(farFuture),
			Balance: &UpstreamBalanceSnapshot{
				Status:        UpstreamBillingProbeStatusOK,
				LastAttemptAt: now,
				NextProbeAt:   probeTimePtr(farFuture),
			},
		}
		clampedRaw, changed := ClampUpstreamBillingProbeSnapshotDeadlines(healthy, 15, 0, now)
		require.True(t, changed)
		clamped, ok := clampedRaw.(*UpstreamBillingProbeSnapshot)
		require.True(t, ok)
		require.Equal(t, now.Add(15*time.Minute), clamped.NextProbeAt)
		require.Equal(t, now.Add(15*time.Minute), *clamped.RateNextProbeAt)
		require.Equal(t, farFuture, *clamped.Balance.NextProbeAt)

		// 2. 429 rate-limited snapshot must NOT be shortened by lowering intervals.
		rateLimited := &UpstreamBillingProbeSnapshot{
			Status:          UpstreamBillingProbeStatusFailed,
			HTTPStatus:      http.StatusTooManyRequests,
			ErrorCode:       "rate_limited",
			FailureCount:    1,
			LastAttemptAt:   now,
			NextProbeAt:     farFuture,
			RateNextProbeAt: probeTimePtr(farFuture),
			Balance: &UpstreamBalanceSnapshot{
				Status:        UpstreamBillingProbeStatusOK,
				LastAttemptAt: now,
				NextProbeAt:   probeTimePtr(farFuture),
			},
		}
		_, changed = ClampUpstreamBillingProbeSnapshotDeadlines(rateLimited, 5, 5, now)
		require.False(t, changed)

		// 3. Healthy rate + 429 balance backoff clamps rate only and keeps balance Retry-After deadline.
		balLimited := &UpstreamBillingProbeSnapshot{
			Status:          UpstreamBillingProbeStatusOK,
			LastAttemptAt:   now,
			NextProbeAt:     farFuture,
			RateNextProbeAt: probeTimePtr(farFuture),
			Balance: &UpstreamBalanceSnapshot{
				Status:        UpstreamBillingProbeStatusFailed,
				HTTPStatus:    http.StatusTooManyRequests,
				LastAttemptAt: now,
				NextProbeAt:   probeTimePtr(farFuture),
			},
		}
		clampedBalRaw, changed := ClampUpstreamBillingProbeSnapshotDeadlines(balLimited, 10, 5, now)
		require.True(t, changed)
		clampedBal, ok := clampedBalRaw.(*UpstreamBillingProbeSnapshot)
		require.True(t, ok)
		require.Equal(t, now.Add(10*time.Minute), *clampedBal.RateNextProbeAt)
		require.Equal(t, farFuture, *clampedBal.Balance.NextProbeAt)
	})

	t.Run("schedule_account_probe_async_retries_once_on_identity_changed", func(t *testing.T) {
		oldRate := 0.3
		account := &Account{
			ID:             716,
			Platform:       PlatformOpenAI,
			Type:           AccountTypeAPIKey,
			Status:         StatusActive,
			Concurrency:    1,
			RateMultiplier: &oldRate,
			Credentials:    map[string]any{"api_key": "test-new-key-retry", "base_url": "https://93.184.216.34"},
			Extra: map[string]any{
				UpstreamBillingProbeEnabledExtraKey:       true,
				UpstreamBillingRateSyncEnabledExtraKey:    true,
				UpstreamBillingRateSyncRebaselineExtraKey: NewUpstreamBillingRateSyncRebaselineDeadline(time.Now().UTC()),
			},
		}
		baseRepo := &upstreamBillingProbeAccountRepo{accounts: map[int64]*Account{716: account}}
		var casCalls atomic.Int32
		repo := &identityCollisionOnceProbeRepo{
			upstreamBillingProbeAccountRepo: baseRepo,
			onUpdate: func() error {
				if casCalls.Add(1) == 1 {
					return ErrUpstreamBillingProbeIdentityChanged
				}
				return nil
			},
		}
		upstream := &funcBillingProbeUpstream{
			fn: func(req *http.Request) (*http.Response, error) {
				if strings.HasSuffix(req.URL.Path, "/v1/sub2api/billing") {
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/json"}},
						Body:       io.NopCloser(strings.NewReader(`{"object":"sub2api.key_billing","schema_version":1,"billing_scope":"token","group_rate_multiplier":0.4,"resolved_rate_multiplier":0.4,"peak_rate_enabled":false,"effective_rate_multiplier":0.4,"observed_at":"2026-12-16T01:00:00Z"}`)),
					}, nil
				}
				return &http.Response{StatusCode: http.StatusNotFound, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(""))}, nil
			},
		}
		svc := newUpstreamBillingProbeTestService(repo, upstream, &upstreamBillingProbeSettingRepo{})
		svc.ScheduleAccountProbeAsync(716)
		require.Eventually(t, func() bool {
			return casCalls.Load() == 2
		}, 2*time.Second, 10*time.Millisecond, "async probe must retry once after ErrUpstreamBillingProbeIdentityChanged")
		svc.Stop()
		require.Equal(t, int32(2), casCalls.Load(), "async probe must retry once after ErrUpstreamBillingProbeIdentityChanged")
		require.NotNil(t, account.RateMultiplier)
		require.InDelta(t, 0.4, *account.RateMultiplier, 1e-9)
	})
}

type identityCollisionOnceProbeRepo struct {
	*upstreamBillingProbeAccountRepo
	onUpdate func() error
}

func (r *identityCollisionOnceProbeRepo) UpdateUpstreamBillingProbeSnapshot(
	ctx context.Context,
	account *Account,
	snapshot *UpstreamBillingProbeSnapshot,
	rateMultiplier *float64,
) error {
	if r.onUpdate != nil {
		if err := r.onUpdate(); err != nil {
			return err
		}
	}
	return r.upstreamBillingProbeAccountRepo.UpdateUpstreamBillingProbeSnapshot(ctx, account, snapshot, rateMultiplier)
}

type funcBillingProbeUpstream struct {
	fn func(req *http.Request) (*http.Response, error)
}

func (u *funcBillingProbeUpstream) Do(req *http.Request, _ string, _ int64, _ int) (*http.Response, error) {
	return u.fn(req)
}

func (u *funcBillingProbeUpstream) DoWithTLS(req *http.Request, proxyURL string, accountID int64, accountConcurrency int, _ *tlsfingerprint.Profile) (*http.Response, error) {
	return u.Do(req, proxyURL, accountID, accountConcurrency)
}
