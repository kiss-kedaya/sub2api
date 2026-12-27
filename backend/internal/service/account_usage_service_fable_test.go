package service

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/stretchr/testify/require"
)

func TestClaudeUsageResponse_FableWindowDecoding(t *testing.T) {
	t.Run("seven_day_overage_included", func(t *testing.T) {
		raw := `{
  "five_hour": {"utilization": 12.0, "resets_at": "2026-07-03T10:00:00Z"},
  "seven_day": {"utilization": 34.0, "resets_at": "2026-07-08T00:00:00Z"},
  "seven_day_overage_included": {"utilization": 56.0, "resets_at": "2026-07-08T03:00:00Z"}
}`
		var resp ClaudeUsageResponse
		require.NoError(t, json.Unmarshal([]byte(raw), &resp))
		require.Equal(t, 56.0, resp.SevenDayOverageIncluded.Utilization)
		require.Equal(t, "2026-07-08T03:00:00Z", resp.SevenDayOverageIncluded.ResetsAt)
	})

	t.Run("absent", func(t *testing.T) {
		raw := `{"five_hour": {"utilization": 12.0, "resets_at": "2026-07-03T10:00:00Z"}}`
		var resp ClaudeUsageResponse
		require.NoError(t, json.Unmarshal([]byte(raw), &resp))
		require.Zero(t, resp.SevenDayOverageIncluded.Utilization)
		require.Empty(t, resp.SevenDayOverageIncluded.ResetsAt)
	})
}

func TestBuildUsageInfo_SevenDayFable(t *testing.T) {
	svc := &AccountUsageService{}
	now := time.Now()

	resetAt := now.Add(72 * time.Hour).UTC().Truncate(time.Second)
	var resp ClaudeUsageResponse
	resp.FiveHour.Utilization = 10
	resp.SevenDayOverageIncluded = ClaudeUsageWindow{
		Utilization: 88,
		ResetsAt:    resetAt.Format(time.RFC3339),
	}

	info := svc.buildUsageInfo(&resp, &now)
	require.NotNil(t, info.SevenDayFable)
	require.Equal(t, 88.0, info.SevenDayFable.Utilization)
	require.NotNil(t, info.SevenDayFable.ResetsAt)
	require.True(t, info.SevenDayFable.ResetsAt.Equal(resetAt))
	require.Greater(t, info.SevenDayFable.RemainingSeconds, 0)

	// 无 Fable 数据时不应创建窗口
	var empty ClaudeUsageResponse
	empty.FiveHour.Utilization = 10
	info = svc.buildUsageInfo(&empty, &now)
	require.Nil(t, info.SevenDayFable)
}

func TestBuildPassiveUsageWindow(t *testing.T) {
	future := time.Now().Add(48 * time.Hour).Unix()

	t.Run("utilization and reset", func(t *testing.T) {
		window := buildPassiveUsageWindow(map[string]any{
			"passive_usage_7d_oi_utilization": 0.87,
			"passive_usage_7d_oi_reset":       float64(future),
		}, "passive_usage_7d_oi_utilization", "passive_usage_7d_oi_reset")
		require.NotNil(t, window)
		require.InDelta(t, 87.0, window.Utilization, 1e-9)
		require.NotNil(t, window.ResetsAt)
		require.Equal(t, future, window.ResetsAt.Unix())
		require.Greater(t, window.RemainingSeconds, 0)
	})

	t.Run("no data returns nil", func(t *testing.T) {
		require.Nil(t, buildPassiveUsageWindow(nil, "u", "r"))
		require.Nil(t, buildPassiveUsageWindow(map[string]any{}, "u", "r"))
	})

	t.Run("expired reset clamps remaining to zero", func(t *testing.T) {
		past := time.Now().Add(-time.Hour).Unix()
		window := buildPassiveUsageWindow(map[string]any{
			"u": 0.5,
			"r": float64(past),
		}, "u", "r")
		require.NotNil(t, window)
		require.Equal(t, 0, window.RemainingSeconds)
	})

	t.Run("utilization only", func(t *testing.T) {
		window := buildPassiveUsageWindow(map[string]any{"u": 0.25}, "u", "r")
		require.NotNil(t, window)
		require.InDelta(t, 25.0, window.Utilization, 1e-9)
		require.Nil(t, window.ResetsAt)
	})
}

func TestSyncActiveToPassive_WritesFableExtras(t *testing.T) {
	repo := &accountUsageCodexProbeRepo{updateExtraCh: make(chan map[string]any, 1)}
	svc := &AccountUsageService{accountRepo: repo}

	resetAt := time.Now().Add(72 * time.Hour).Truncate(time.Second)
	usage := &UsageInfo{
		SevenDayFable: &UsageProgress{
			Utilization: 87,
			ResetsAt:    &resetAt,
		},
	}

	svc.syncActiveToPassive(t.Context(), &Account{ID: 1}, usage)

	select {
	case updates := <-repo.updateExtraCh:
		require.InDelta(t, 0.87, updates["passive_usage_7d_oi_utilization"], 1e-9)
		require.Equal(t, resetAt.Unix(), updates["passive_usage_7d_oi_reset"])
		require.Contains(t, updates, "passive_usage_sampled_at")
	default:
		t.Fatal("expected UpdateExtra to be called with fable extras")
	}
}

type anthropicRateLimitRecoveryTestRepo struct {
	accountUsageCodexProbeRepo
	accountClear  bool
	clearErr      error
	clearCalls    int
	lastLimitedAt time.Time
	lastResetAt   time.Time
}

func (r *anthropicRateLimitRecoveryTestRepo) ClearAnthropicOAuthRateLimitIfObserved(_ context.Context, _ int64, observedLimitedAt, observedResetAt time.Time) (bool, error) {
	r.clearCalls++
	r.lastLimitedAt = observedLimitedAt
	r.lastResetAt = observedResetAt
	return r.accountClear, r.clearErr
}

func (r *anthropicRateLimitRecoveryTestRepo) UpdateSessionWindowEnd(_ context.Context, _ int64, _ time.Time) error {
	return nil
}

func (r *anthropicRateLimitRecoveryTestRepo) ClearError(_ context.Context, _ int64) error {
	return nil
}

type staticClaudeUsageFetcher struct {
	raw   string
	calls int
}

func (f *staticClaudeUsageFetcher) FetchUsage(_ context.Context, _, _ string) (*ClaudeUsageResponse, error) {
	return f.decode()
}

func (f *staticClaudeUsageFetcher) FetchUsageWithOptions(_ context.Context, _ *ClaudeUsageFetchOptions) (*ClaudeUsageResponse, error) {
	return f.decode()
}

func (f *staticClaudeUsageFetcher) decode() (*ClaudeUsageResponse, error) {
	f.calls++
	var resp ClaudeUsageResponse
	if err := json.Unmarshal([]byte(f.raw), &resp); err != nil {
		return nil, err
	}
	return &resp, nil
}

func anthropicUsageResponseForRecoveryTest(t *testing.T, raw string) *ClaudeUsageResponse {
	t.Helper()
	var response ClaudeUsageResponse
	require.NoError(t, json.Unmarshal([]byte(raw), &response))
	return &response
}

func TestRecoverAnthropicOAuthAccountRateLimitRequiresExplicitRecoveredWindows(t *testing.T) {
	limitedAt := time.Now().Add(-time.Hour).Truncate(time.Second)
	resetAt := time.Now().Add(24 * time.Hour).Truncate(time.Second)
	account := &Account{
		ID:               42,
		Platform:         PlatformAnthropic,
		Type:             AccountTypeOAuth,
		RateLimitedAt:    &limitedAt,
		RateLimitResetAt: &resetAt,
	}
	repo := &anthropicRateLimitRecoveryTestRepo{accountClear: true}

	response := anthropicUsageResponseForRecoveryTest(t, `{"five_hour":{"utilization":0},"seven_day":{"utilization":0}}`)
	require.True(t, recoverAnthropicOAuthAccountRateLimit(t.Context(), repo, account, response))
	require.Equal(t, 1, repo.clearCalls)
	require.True(t, repo.lastLimitedAt.Equal(limitedAt))
	require.True(t, repo.lastResetAt.Equal(resetAt))
	require.Nil(t, account.RateLimitedAt)
	require.Nil(t, account.RateLimitResetAt)

	for name, raw := range map[string]string{
		"missing five hour":          `{"seven_day":{"utilization":0}}`,
		"missing seven day":          `{"five_hour":{"utilization":0}}`,
		"null five hour":             `{"five_hour":null,"seven_day":{"utilization":0}}`,
		"null seven day":             `{"five_hour":{"utilization":0},"seven_day":null}`,
		"null five hour utilization": `{"five_hour":{"utilization":null},"seven_day":{"utilization":0}}`,
		"null seven day utilization": `{"five_hour":{"utilization":0},"seven_day":{"utilization":null}}`,
		"five hour still exhausted":  `{"five_hour":{"utilization":100},"seven_day":{"utilization":0}}`,
		"seven day still exhausted":  `{"five_hour":{"utilization":0},"seven_day":{"utilization":100}}`,
		"negative utilization":       `{"five_hour":{"utilization":-1},"seven_day":{"utilization":0}}`,
	} {
		t.Run(name, func(t *testing.T) {
			limitedAt := time.Now().Add(-time.Hour)
			resetAt := time.Now().Add(24 * time.Hour)
			account := &Account{ID: 42, Platform: PlatformAnthropic, Type: AccountTypeOAuth, RateLimitedAt: &limitedAt, RateLimitResetAt: &resetAt}
			r := &anthropicRateLimitRecoveryTestRepo{accountClear: true}
			require.False(t, recoverAnthropicOAuthAccountRateLimit(t.Context(), r, account, anthropicUsageResponseForRecoveryTest(t, raw)))
			require.Zero(t, r.clearCalls)
			require.NotNil(t, account.RateLimitResetAt)
		})
	}

	t.Run("non-finite utilization rejected", func(t *testing.T) {
		require.False(t, validRecoveredAnthropicUtilization(math.NaN()))
		require.False(t, validRecoveredAnthropicUtilization(math.Inf(1)))
		require.False(t, validRecoveredAnthropicUtilization(math.Inf(-1)))
		require.False(t, validRecoveredAnthropicUtilization(-0.1))
		require.False(t, validRecoveredAnthropicUtilization(100))
		require.True(t, validRecoveredAnthropicUtilization(0))
		require.True(t, validRecoveredAnthropicUtilization(99.9))
	})

	t.Run("repo error keeps timestamps", func(t *testing.T) {
		limitedAt := time.Now().Add(-time.Hour)
		resetAt := time.Now().Add(24 * time.Hour)
		account := &Account{ID: 42, Platform: PlatformAnthropic, Type: AccountTypeOAuth, RateLimitedAt: &limitedAt, RateLimitResetAt: &resetAt}
		r := &anthropicRateLimitRecoveryTestRepo{accountClear: true, clearErr: errors.New("db unavailable")}
		require.False(t, recoverAnthropicOAuthAccountRateLimit(t.Context(), r, account, anthropicUsageResponseForRecoveryTest(t, `{"five_hour":{"utilization":10},"seven_day":{"utilization":20}}`)))
		require.Equal(t, 1, r.clearCalls)
		require.NotNil(t, account.RateLimitedAt)
		require.NotNil(t, account.RateLimitResetAt)
	})
}

func TestRecoverAnthropicOAuthAccountRateLimitDoesNotClearNewerGeneration(t *testing.T) {
	limitedAt := time.Now().Add(-time.Hour)
	resetAt := time.Now().Add(24 * time.Hour)
	account := &Account{
		ID:               42,
		Platform:         PlatformAnthropic,
		Type:             AccountTypeOAuth,
		RateLimitedAt:    &limitedAt,
		RateLimitResetAt: &resetAt,
	}
	repo := &anthropicRateLimitRecoveryTestRepo{accountClear: false}

	require.False(t, recoverAnthropicOAuthAccountRateLimit(t.Context(), repo, account,
		anthropicUsageResponseForRecoveryTest(t, `{"five_hour":{"utilization":0},"seven_day":{"utilization":0}}`)))
	require.Equal(t, 1, repo.clearCalls)
	require.NotNil(t, account.RateLimitedAt)
	require.NotNil(t, account.RateLimitResetAt)
}

type staticWindowUsageLogRepo struct {
	UsageLogRepository
}

func (staticWindowUsageLogRepo) GetAccountWindowStats(_ context.Context, _ int64, _ time.Time) (*usagestats.AccountStats, error) {
	return &usagestats.AccountStats{}, nil
}

func TestGetUsageForAccount_AnthropicOAuthRecoversRateLimitOnlyOnFreshFetch(t *testing.T) {
	limitedAt := time.Now().Add(-time.Hour).Truncate(time.Second)
	resetAt := time.Now().Add(24 * time.Hour).Truncate(time.Second)
	repo := &anthropicRateLimitRecoveryTestRepo{accountClear: true}
	fetcher := &staticClaudeUsageFetcher{
		raw: `{"five_hour":{"utilization":12,"resets_at":"2026-12-28T10:00:00Z"},"seven_day":{"utilization":34,"resets_at":"2027-01-02T00:00:00Z"}}`,
	}
	svc := NewAccountUsageService(repo, staticWindowUsageLogRepo{}, fetcher, nil, nil, nil, nil, nil, NewUsageCache(), nil, nil)

	account := &Account{
		ID:       42,
		Platform: PlatformAnthropic,
		Type:     AccountTypeOAuth,
		Credentials: map[string]any{
			"access_token": "oauth-access-token",
			"scope":        "user:inference user:profile",
		},
		RateLimitedAt:    &limitedAt,
		RateLimitResetAt: &resetAt,
	}

	usage, err := svc.GetUsageForAccount(t.Context(), account)
	require.NoError(t, err)
	require.NotNil(t, usage)
	require.Equal(t, 1, fetcher.calls)
	require.Equal(t, 1, repo.clearCalls, "fresh usage fetch must trigger rate-limit recovery")
	require.Nil(t, account.RateLimitedAt)
	require.Nil(t, account.RateLimitResetAt)

	// Simulate a new rate limit armed after the cached usage snapshot was stored:
	// reading the cached response must NOT clear the newer rate limit.
	newLimitedAt := time.Now().Truncate(time.Second)
	newResetAt := time.Now().Add(2 * time.Hour).Truncate(time.Second)
	account.RateLimitedAt = &newLimitedAt
	account.RateLimitResetAt = &newResetAt

	usage, err = svc.GetUsageForAccount(t.Context(), account)
	require.NoError(t, err)
	require.NotNil(t, usage)
	require.Equal(t, 1, fetcher.calls, "second call should hit cache")
	require.Equal(t, 1, repo.clearCalls, "cached usage response must not trigger rate-limit recovery")
	require.NotNil(t, account.RateLimitedAt)
	require.NotNil(t, account.RateLimitResetAt)
}
