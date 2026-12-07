//go:build unit

package service

import (
	"context"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type batchDGroup2Repo struct {
	AccountRepository
	accounts             map[int64]*Account
	clearedScopes        []string
	updatedExtra         map[string]any
	sessionWindowEndCall int
	modelCandidates      []Account
}

func (r *batchDGroup2Repo) GetByID(_ context.Context, id int64) (*Account, error) {
	if acc, ok := r.accounts[id]; ok {
		cp := *acc
		return &cp, nil
	}
	return nil, ErrAccountNotFound
}

func (r *batchDGroup2Repo) ClearModelRateLimit(_ context.Context, _ int64, scope string) error {
	r.clearedScopes = append(r.clearedScopes, scope)
	return nil
}

func (r *batchDGroup2Repo) UpdateExtra(_ context.Context, _ int64, updates map[string]any) error {
	if r.updatedExtra == nil {
		r.updatedExtra = make(map[string]any)
	}
	for k, v := range updates {
		r.updatedExtra[k] = v
	}
	return nil
}

func (r *batchDGroup2Repo) UpdateSessionWindow(_ context.Context, _ int64, _, _ *time.Time, _ string) error {
	return nil
}

func (r *batchDGroup2Repo) UpdateSessionWindowEnd(_ context.Context, _ int64, _ time.Time) error {
	r.sessionWindowEndCall++
	return nil
}

func (r *batchDGroup2Repo) ListModelAvailabilityCandidates(context.Context, *int64, []string, bool) ([]Account, error) {
	panic("SchedulerSnapshotService must not call diagnostic ListModelAvailabilityCandidates")
}

func (r *batchDGroup2Repo) ListSchedulerSnapshotPoolAccounts(context.Context, *int64, []string, bool) ([]Account, error) {
	return append([]Account(nil), r.modelCandidates...), nil
}

// #8723 + #8553: 5h rollover preserves valid 7d/7d_oi fields, and setup-token weekly sampling works without 5h status.
func TestBatchD_5hRolloverPreserves7dAndSetupTokenWeeklySampling(t *testing.T) {
	now := time.Now().UTC()
	future7d := now.Add(48 * time.Hour).Unix()
	past7d := now.Add(-time.Hour).Unix()

	// #8723: 5h rollover clears 5h utilization while keeping unexpired 7d/7d_oi fields.
	clearsKeep := rolloverPassiveUsageClears(map[string]any{
		"session_window_utilization":      0.9,
		"passive_usage_7d_utilization":    0.42,
		"passive_usage_7d_reset":          float64(future7d),
		"passive_usage_7d_oi_utilization": 0.30,
		"passive_usage_7d_oi_reset":       float64(future7d),
	}, now)
	require.Contains(t, clearsKeep, "session_window_utilization")
	require.Nil(t, clearsKeep["session_window_utilization"])
	require.NotContains(t, clearsKeep, "passive_usage_7d_utilization")
	require.NotContains(t, clearsKeep, "passive_usage_7d_oi_utilization")
	require.NotContains(t, clearsKeep, "passive_usage_sampled_at")

	// Expired weekly windows ARE cleared together with passive_usage_sampled_at.
	clearsDrop := rolloverPassiveUsageClears(map[string]any{
		"session_window_utilization":   0.9,
		"passive_usage_7d_utilization": 0.42,
		"passive_usage_7d_reset":       float64(past7d),
	}, now)
	require.Contains(t, clearsDrop, "passive_usage_7d_utilization")
	require.Contains(t, clearsDrop, "passive_usage_sampled_at")

	// #8553: setup-token without 5h headers still parses and samples 7d weekly usage.
	headers := http.Header{
		"Anthropic-Ratelimit-Unified-7d-Utilization": []string{"0.45"},
		"Anthropic-Ratelimit-Unified-7d-Reset":       []string{strconv.FormatInt(future7d, 10)},
	}
	sample, ok := parsePassiveUsageSample(headers)
	require.True(t, ok, "setup-token without 5h headers must still sample 7d usage")
	updates := sample.extraUpdates(now)
	require.InDelta(t, 0.45, updates["passive_usage_7d_utilization"], 1e-9)
}

// #8779: 7d_oi utilization dropping below 1.0 clears Fable model rate limit.
func TestBatchD_7dOIRecoveryClearsFableModelRateLimit(t *testing.T) {
	future := time.Now().Add(time.Hour).UTC().Format(time.RFC3339)
	acc := &Account{
		ID:       402,
		Platform: PlatformAnthropic,
		Type:     AccountTypeOAuth,
		Extra: map[string]any{
			modelRateLimitsKey: map[string]any{
				anthropicFableRateLimitKey: map[string]any{
					"rate_limit_reset_at": future,
					"reason":              anthropicFableWindowReason,
				},
			},
		},
	}
	repo := &batchDGroup2Repo{}
	require.True(t, recoverAnthropicFableWindowLimit(context.Background(), repo, acc, 0.25))
	require.Equal(t, []string{anthropicFableRateLimitKey}, repo.clearedScopes)
	require.False(t, acc.isRateLimitActiveForKey(anthropicFableRateLimitKey))
}

// #8737: Claude 401 reloads rotated OAuth token from repository and invalidates cache.
func TestBatchD_Claude401RotatedTokenReload(t *testing.T) {
	repo := &batchDGroup2Repo{
		accounts: map[int64]*Account{
			403: {
				ID:          403,
				Platform:    PlatformAnthropic,
				Type:        AccountTypeOAuth,
				Status:      StatusActive,
				Schedulable: true,
				Credentials: map[string]any{"access_token": "fresh-rotated-token"},
			},
		},
	}
	svc := &GatewayService{accountRepo: repo}
	staleAcc := &Account{
		ID:          403,
		Platform:    PlatformAnthropic,
		Type:        AccountTypeOAuth,
		Status:      StatusActive,
		Schedulable: true,
		Credentials: map[string]any{"access_token": "stale-token"},
	}

	got := svc.rotatedClaudeAccessToken(context.Background(), staleAcc, "stale-token")
	require.Equal(t, "fresh-rotated-token", got)

	// If token did not change, return empty so normal 401 policy applies.
	gotSame := svc.rotatedClaudeAccessToken(context.Background(), staleAcc, "fresh-rotated-token")
	require.Empty(t, gotSame)
}

// #8729: Snapshot retains cooling accounts and re-exposes them automatically once cooldown expires.
func TestBatchD_SchedulerSnapshotRetainsCoolingAccountUntilExpiry(t *testing.T) {
	cooldownUntil := time.Now().Add(80 * time.Millisecond)
	coolingAcc := Account{
		ID:               404,
		Platform:         PlatformOpenAI,
		Type:             AccountTypeOAuth,
		Status:           StatusActive,
		Schedulable:      true,
		Credentials:      map[string]any{"access_token": "full-token-kept"},
		RateLimitResetAt: &cooldownUntil,
	}
	cache := &decodeCacheProbe{hit: false}
	repo := &batchDGroup2Repo{modelCandidates: []Account{coolingAcc}}
	svc := NewSchedulerSnapshotService(cache, nil, repo, nil, nil)

	// Initial fallback loads cooling account into cache, but filters it out while cooling.
	accounts, _, err := svc.ListSchedulableAccounts(context.Background(), nil, PlatformOpenAI, false)
	require.NoError(t, err)
	require.Empty(t, accounts, "cooling account must not be scheduled before reset_at")
	require.Len(t, cache.accounts, 1, "cooling account must remain stored in snapshot cache")
	require.Equal(t, "full-token-kept", cache.accounts[0].GetCredential("access_token"))

	// After cooldown expires, snapshot automatically exposes the account without DB rebuild.
	time.Sleep(100 * time.Millisecond)
	accounts, _, err = svc.ListSchedulableAccounts(context.Background(), nil, PlatformOpenAI, false)
	require.NoError(t, err)
	require.Len(t, accounts, 1)
	require.Equal(t, int64(404), accounts[0].ID)
	require.Equal(t, "full-token-kept", accounts[0].GetCredential("access_token"))
}
