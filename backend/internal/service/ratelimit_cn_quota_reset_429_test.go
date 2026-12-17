//go:build unit

package service

import (
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

var beijingTestZone = time.FixedZone("CST", 8*3600)

func zhipuQuotaResetBody(resetAt time.Time) string {
	return `{"error":{"code":"1310","message":"您已达到每周/每月使用上限，您的限额将在 ` +
		resetAt.In(beijingTestZone).Format("2006-01-02 15:04:05") + ` 重置。"}}`
}

func statedResetIn(d time.Duration) time.Time {
	return time.Now().Add(d).Truncate(time.Second)
}

func TestHandleUpstreamError_ZhipuQuota429CoolsUntilStatedReset(t *testing.T) {
	repo := &zhipuRateLimitRepoStub{}
	service := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
	account := newZhipuCodingPlanAccount(12, 100, time.Hour)
	resetAt := statedResetIn(30 * time.Hour)

	runZhipu429(service, account, zhipuQuotaResetBody(resetAt))

	require.Equal(t, 0, repo.setErrorCalls)
	require.Equal(t, 1, repo.rateLimitedCalls)
	require.Equal(t, account.ID, repo.lastRateLimitedID)
	require.True(t, repo.lastRateLimitedAt.Equal(resetAt),
		"want %s, got %s", resetAt.UTC(), repo.lastRateLimitedAt.UTC())
}

func TestHandleUpstreamError_ZhipuQuota429PlainTextAnd1308(t *testing.T) {
	resetAt := statedResetIn(3 * time.Hour)
	stamp := resetAt.In(beijingTestZone).Format("2006-01-02 15:04:05")
	bodies := map[string]string{
		"1308 json":  `{"error":{"code":"1308","message":"已达到 5 小时的使用上限。您的限额将在 ` + stamp + ` 重置。"},"request_id":"x"}`,
		"plain text": `您已达到每周/每月使用上限，您的限额将在 ` + stamp + ` 重置。`,
	}
	for name, body := range bodies {
		t.Run(name, func(t *testing.T) {
			repo := &zhipuRateLimitRepoStub{}
			service := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
			account := newZhipuCodingPlanAccount(100, 40, time.Hour)

			runZhipu429(service, account, body)

			require.Equal(t, 1, repo.rateLimitedCalls)
			require.True(t, repo.lastRateLimitedAt.Equal(resetAt),
				"want %s, got %s", resetAt.UTC(), repo.lastRateLimitedAt.UTC())
		})
	}
}

func TestHandleUpstreamError_ZhipuQuota429InvalidStatedResetFallsBackToSnapshot(t *testing.T) {
	cases := map[string]string{
		"past":        zhipuQuotaResetBody(time.Now().Add(-time.Hour)),
		"far future":  zhipuQuotaResetBody(time.Now().Add(40 * 24 * time.Hour)),
		"unparsable":  `{"error":{"code":"1310","message":"您已达到每周/每月使用上限，您的限额将在 2026-13-45 99:00:00 重置。"}}`,
		"no reset at": `{"error":{"code":"1310","message":"您已达到每周/每月使用上限"}}`,
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			repo := &zhipuRateLimitRepoStub{}
			service := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
			account := newZhipuCodingPlanAccount(100, 40, 2*time.Hour)

			runZhipu429(service, account, body)

			require.Equal(t, 1, repo.rateLimitedCalls)
			require.WithinDuration(t, time.Now().Add(2*time.Hour), repo.lastRateLimitedAt, time.Minute,
				"invalid stated reset must fall back to the snapshot window reset")
		})
	}
}

func TestHandleUpstreamError_NonZhipuIgnoresStatedReset(t *testing.T) {
	repo := &zhipuRateLimitRepoStub{}
	service := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
	account := &Account{
		ID:          702,
		Platform:    PlatformKimi,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"account_mode": AccountModeCoding},
		Extra: map[string]any{
			cnExtraKey(PlatformKimi, cnExtraSuffix5hReset):     time.Now().Add(2 * time.Hour).UTC().Format(time.RFC3339),
			cnExtraKey(PlatformKimi, cnExtraSuffixWeeklyReset): time.Now().Add(4 * 24 * time.Hour).UTC().Format(time.RFC3339),
		},
	}

	runZhipu429(service, account, zhipuQuotaResetBody(statedResetIn(30*time.Hour)))

	require.Equal(t, 1, repo.rateLimitedCalls)
	require.WithinDuration(t, time.Now().Add(2*time.Hour), repo.lastRateLimitedAt, time.Minute)
}

func TestParseZhipuQuotaResetTime_UsesBeijingTime(t *testing.T) {
	now := time.Date(2026, 12, 6, 6, 1, 52, 0, time.UTC)
	body := []byte(`{"error":{"code":"1310","message":"您已达到每周/每月使用上限，您的限额将在 2026-12-07 18:05:04 重置。"}}`)

	got := parseZhipuQuotaResetTime(body, now)

	require.NotNil(t, got)
	require.True(t, got.Equal(time.Date(2026, 12, 7, 10, 5, 4, 0, time.UTC)), "got %s", got.UTC())
}
