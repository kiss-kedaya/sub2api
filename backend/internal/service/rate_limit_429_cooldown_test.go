//go:build unit

package service

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type rateLimit429AccountRepoStub struct {
	mockAccountRepoForGemini
	rateLimitCalls     int
	lastRateLimitID    int64
	lastRateLimitReset time.Time
}

func (r *rateLimit429AccountRepoStub) SetRateLimited(_ context.Context, id int64, resetAt time.Time) error {
	r.rateLimitCalls++
	r.lastRateLimitID = id
	r.lastRateLimitReset = resetAt
	return nil
}

func TestGetRateLimit429CooldownSettings_DefaultsWhenNotSet(t *testing.T) {
	repo := newMockSettingRepo()
	svc := NewSettingService(repo, &config.Config{})

	settings, err := svc.GetRateLimit429CooldownSettings(context.Background())
	require.NoError(t, err)
	require.True(t, settings.Enabled)
	require.Equal(t, 5, settings.CooldownSeconds)
}

func TestGetRateLimit429CooldownSettings_ReadsFromDB(t *testing.T) {
	repo := newMockSettingRepo()
	data, _ := json.Marshal(RateLimit429CooldownSettings{Enabled: false, CooldownSeconds: 12})
	repo.data[SettingKeyRateLimit429CooldownSettings] = string(data)
	svc := NewSettingService(repo, &config.Config{})

	settings, err := svc.GetRateLimit429CooldownSettings(context.Background())
	require.NoError(t, err)
	require.False(t, settings.Enabled)
	require.Equal(t, 12, settings.CooldownSeconds)
}

func TestSetRateLimit429CooldownSettings_EnabledRejectsOutOfRange(t *testing.T) {
	svc := NewSettingService(newMockSettingRepo(), &config.Config{})

	for _, seconds := range []int{0, -1, 7201, 99999} {
		err := svc.SetRateLimit429CooldownSettings(context.Background(), &RateLimit429CooldownSettings{
			Enabled: true, CooldownSeconds: seconds,
		})
		require.Error(t, err, "should reject enabled=true + cooldown_seconds=%d", seconds)
		require.Contains(t, err.Error(), "cooldown_seconds must be between 1-7200")
	}
}

func TestHandle429_FallbackUsesDBSeconds(t *testing.T) {
	accountRepo := &rateLimit429AccountRepoStub{}
	settingRepo := newMockSettingRepo()
	data, _ := json.Marshal(RateLimit429CooldownSettings{Enabled: true, CooldownSeconds: 12})
	settingRepo.data[SettingKeyRateLimit429CooldownSettings] = string(data)

	settingSvc := NewSettingService(settingRepo, &config.Config{})
	svc := NewRateLimitService(accountRepo, nil, &config.Config{}, nil, nil)
	svc.SetSettingService(settingSvc)

	account := &Account{ID: 42, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	before := time.Now()
	svc.handle429(context.Background(), account, http.Header{}, []byte(`{"error":{"type":"rate_limit_error","message":"slow down"}}`))
	after := time.Now()

	require.Equal(t, 1, accountRepo.rateLimitCalls)
	require.Equal(t, int64(42), accountRepo.lastRateLimitID)
	require.True(t, !accountRepo.lastRateLimitReset.Before(before.Add(12*time.Second)) && !accountRepo.lastRateLimitReset.After(after.Add(12*time.Second)))
}

func TestHandle429_FallbackDisabledSkipsLocalMark(t *testing.T) {
	accountRepo := &rateLimit429AccountRepoStub{}
	settingRepo := newMockSettingRepo()
	data, _ := json.Marshal(RateLimit429CooldownSettings{Enabled: false, CooldownSeconds: 12})
	settingRepo.data[SettingKeyRateLimit429CooldownSettings] = string(data)

	settingSvc := NewSettingService(settingRepo, &config.Config{})
	svc := NewRateLimitService(accountRepo, nil, &config.Config{}, nil, nil)
	svc.SetSettingService(settingSvc)

	account := &Account{ID: 43, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	svc.handle429(context.Background(), account, http.Header{}, []byte(`{"error":{"type":"rate_limit_error","message":"slow down"}}`))

	require.Zero(t, accountRepo.rateLimitCalls)
}

func TestHandle429_OpenAIAPIKeyRateLimitUsesModelScope(t *testing.T) {
	repo := &modelNotFoundAccountRepoStub{}
	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
	account := &Account{ID: 46, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	headers := http.Header{}
	headers.Set("x-ratelimit-reset-requests", "2s")

	before := time.Now()
	svc.HandleUpstreamError(context.Background(), account, http.StatusTooManyRequests, headers, []byte(`{"error":{"type":"requests","code":"rate_limit_exceeded"}}`), "gpt-5.4")
	after := time.Now()

	require.Len(t, repo.modelRateLimitCalls, 1)
	require.Equal(t, "gpt-5.4", repo.modelRateLimitCalls[0].scope)
	require.Equal(t, openAIAPIKeyRateLimitReason, repo.modelRateLimitCalls[0].reason)
	require.True(t, !repo.modelRateLimitCalls[0].resetAt.Before(before.Add(2*time.Second)) && !repo.modelRateLimitCalls[0].resetAt.After(after.Add(3*time.Second)))
}

func TestHandle429_OpenAIAPIKeyRateLimitFallbackCooldownWithoutResetHeader(t *testing.T) {
	repo := &modelNotFoundAccountRepoStub{}
	settingRepo := newMockSettingRepo()
	data, _ := json.Marshal(RateLimit429CooldownSettings{Enabled: true, CooldownSeconds: 9})
	settingRepo.data[SettingKeyRateLimit429CooldownSettings] = string(data)

	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
	svc.SetSettingService(NewSettingService(settingRepo, &config.Config{}))
	account := &Account{ID: 49, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

	before := time.Now()
	svc.HandleUpstreamError(context.Background(), account, http.StatusTooManyRequests, http.Header{}, []byte(`{"error":{"type":"tokens","code":"rate_limit_exceeded","message":"Please try again in 42s"}}`), "gpt-5.4")
	after := time.Now()

	// Must use configured fallback cooldown (9s), NOT parse 42s from response body.
	require.Len(t, repo.modelRateLimitCalls, 1)
	require.Equal(t, "gpt-5.4", repo.modelRateLimitCalls[0].scope)
	require.Equal(t, openAIAPIKeyRateLimitReason, repo.modelRateLimitCalls[0].reason)
	require.True(t, !repo.modelRateLimitCalls[0].resetAt.Before(before.Add(9*time.Second)) && !repo.modelRateLimitCalls[0].resetAt.After(after.Add(10*time.Second)))
}

func TestHandle429_OpenAIAPIKeyRateLimitWithoutModelKeepsAccountScope(t *testing.T) {
	repo := &rateLimit429AccountRepoStub{}
	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
	account := &Account{ID: 47, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}

	svc.handle429(context.Background(), account, http.Header{"x-ratelimit-remaining-requests": []string{"0"}}, []byte(`{"error":{"type":"tokens","code":"rate_limit_exceeded"}}`))

	require.Equal(t, 1, repo.rateLimitCalls)
}

func TestHandle429_OpenAIOAuthQuotaRemainsAccountScoped(t *testing.T) {
	repo := &rateLimit429AccountRepoStub{}
	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
	account := &Account{ID: 48, Platform: PlatformOpenAI, Type: AccountTypeOAuth}
	headers := http.Header{}

	svc.handle429(context.Background(), account, headers, []byte(`{"error":{"type":"usage_limit_reached","code":"rate_limit_exceeded"}}`), "gpt-5.4")

	require.Equal(t, 1, repo.rateLimitCalls)
}

type combined429AccountRepoStub struct {
	modelNotFoundAccountRepoStub
	rateLimitCalls int
}

func (r *combined429AccountRepoStub) SetRateLimited(_ context.Context, _ int64, _ time.Time) error {
	r.rateLimitCalls++
	return nil
}

func TestHandle429_OpenAIGatewayFastpathUsesContextModelScope(t *testing.T) {
	repo := &combined429AccountRepoStub{}
	rlSvc := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
	gw := &OpenAIGatewayService{rateLimitService: rlSvc}
	account := &Account{ID: 50, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	headers := http.Header{}
	headers.Set("x-ratelimit-remaining-requests", "0")
	headers.Set("x-ratelimit-reset-requests", "1m30s")

	before := time.Now()
	gw.handleOpenAIAccountUpstreamError(
		context.Background(),
		account,
		http.StatusTooManyRequests,
		headers,
		[]byte(`{"error":{"type":"requests","code":"rate_limit_exceeded"}}`),
		"gpt-5.4",
	)
	after := time.Now()

	require.Zero(t, repo.rateLimitCalls, "gateway 429 for identified model must not set account-wide rate limit")
	require.Len(t, repo.modelRateLimitCalls, 1)
	require.Equal(t, "gpt-5.4", repo.modelRateLimitCalls[0].scope)
	require.Equal(t, openAIAPIKeyRateLimitReason, repo.modelRateLimitCalls[0].reason)
	require.True(t, !repo.modelRateLimitCalls[0].resetAt.Before(before.Add(90*time.Second)) && !repo.modelRateLimitCalls[0].resetAt.After(after.Add(91*time.Second)))
}

func TestHandle429_OpenAIAPIKeyQuotaExhaustedWithRateLimitHeadersStaysAccountScoped(t *testing.T) {
	for _, tc := range []struct {
		name string
		body string
	}{
		{
			name: "insufficient_quota",
			body: `{"error":{"type":"insufficient_quota","code":"insufficient_quota","message":"quota exceeded"}}`,
		},
		{
			name: "usage_limit_reached",
			body: `{"error":{"type":"usage_limit_reached","code":"rate_limit_exceeded","resets_in_seconds":120}}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			repo := &combined429AccountRepoStub{}
			svc := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
			account := &Account{ID: 51, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
			headers := http.Header{}
			headers.Set("x-ratelimit-remaining-requests", "0")
			headers.Set("x-ratelimit-reset-requests", "2s")

			svc.HandleUpstreamError(context.Background(), account, http.StatusTooManyRequests, headers, []byte(tc.body), "gpt-5.4")

			require.Empty(t, repo.modelRateLimitCalls, "account-level quota errors must not be swallowed into model cooldown")
			require.Equal(t, 1, repo.rateLimitCalls)
		})
	}
}

func TestHandle429_OpenAIAPIKeyTPMPrefersResetTokensAndParsesCompoundDurations(t *testing.T) {
	repo := &combined429AccountRepoStub{}
	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
	account := &Account{ID: 52, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	headers := http.Header{}
	headers.Set("x-ratelimit-remaining-requests", "99")
	headers.Set("x-ratelimit-reset-requests", "10ms")
	headers.Set("x-ratelimit-remaining-tokens", "0")
	headers.Set("x-ratelimit-reset-tokens", "6m0s")

	before := time.Now()
	svc.HandleUpstreamError(context.Background(), account, http.StatusTooManyRequests, headers, []byte(`{"error":{"type":"tokens","code":"rate_limit_exceeded"}}`), "gpt-5.4")
	after := time.Now()

	require.Zero(t, repo.rateLimitCalls)
	require.Len(t, repo.modelRateLimitCalls, 1)
	require.Equal(t, "gpt-5.4", repo.modelRateLimitCalls[0].scope)
	require.True(t, !repo.modelRateLimitCalls[0].resetAt.Before(before.Add(6*time.Minute)) && !repo.modelRateLimitCalls[0].resetAt.After(after.Add(6*time.Minute+time.Second)))
}

func TestParseOpenAIAPIKeyResetHeader_CompoundDurationsAndOverflowGuards(t *testing.T) {
	now := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)

	for _, tc := range []struct {
		raw  string
		want time.Duration
	}{
		{raw: "6m0s", want: 6 * time.Minute},
		{raw: "1m30s", want: 90 * time.Second},
		{raw: "1h2m3s", want: time.Hour + 2*time.Minute + 3*time.Second},
		{raw: "2.5", want: 2500 * time.Millisecond},
	} {
		got := parseOpenAIAPIKeyResetHeader(tc.raw, now)
		require.NotNil(t, got, tc.raw)
		require.Equal(t, now.Add(tc.want), *got, tc.raw)
	}

	for _, invalid := range []string{"+Inf", "Inf", "-Inf", "NaN", "1e300", "1000000000", "86401", "24h1s", "720h", "-5s", "0", "0s", "1s 2s"} {
		require.Nil(t, parseOpenAIAPIKeyResetHeader(invalid, now), "invalid header %q must be ignored", invalid)
	}
	// Exact 24h cap is accepted; anything above 24h (duration, seconds, or HTTP date) is rejected.
	got24h := parseOpenAIAPIKeyResetHeader("24h", now)
	require.NotNil(t, got24h)
	require.Equal(t, now.Add(24*time.Hour), *got24h)

	httpDate := now.Add(45 * time.Second).UTC().Format(http.TimeFormat)
	gotDate := parseOpenAIAPIKeyResetHeader(httpDate, now)
	require.NotNil(t, gotDate)
	require.Equal(t, now.Add(45*time.Second).UTC(), gotDate.UTC())

	beyondCapHTTPDate := now.Add(25 * time.Hour).UTC().Format(http.TimeFormat)
	require.Nil(t, parseOpenAIAPIKeyResetHeader(beyondCapHTTPDate, now))

	farFutureHTTPDate := now.Add(400 * 24 * time.Hour).UTC().Format(http.TimeFormat)
	require.Nil(t, parseOpenAIAPIKeyResetHeader(farFutureHTTPDate, now))
}

func TestHandle429_OpenAIGatewayFastpathDoesNotDoubleMapChainedModelMapping(t *testing.T) {
	repo := &combined429AccountRepoStub{}
	rlSvc := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
	gw := &OpenAIGatewayService{rateLimitService: rlSvc}
	account := &Account{
		ID:       53,
		Platform: PlatformOpenAI,
		Type:     AccountTypeAPIKey,
		Credentials: map[string]any{
			"model_mapping": map[string]any{
				"alias":   "gpt-5.4",
				"gpt-5.4": "gpt-5.4-mini",
			},
		},
	}
	headers := http.Header{}
	headers.Set("x-ratelimit-remaining-requests", "0")
	headers.Set("x-ratelimit-reset-requests", "5s")

	// Gateway fastpath passes the already-mapped canonical upstream model ("gpt-5.4") via ctx.
	gw.handleOpenAIAccountUpstreamError(
		context.Background(),
		account,
		http.StatusTooManyRequests,
		headers,
		[]byte(`{"error":{"type":"requests","code":"rate_limit_exceeded"}}`),
		"gpt-5.4",
	)
	require.Zero(t, repo.rateLimitCalls)
	require.Len(t, repo.modelRateLimitCalls, 1)
	require.Equal(t, "gpt-5.4", repo.modelRateLimitCalls[0].scope, "canonical model from ctx must not be mapped a second time to gpt-5.4-mini")

	// Direct HandleUpstreamError with the raw requested alias maps once to "gpt-5.4" as well.
	repoDirect := &combined429AccountRepoStub{}
	rlDirect := NewRateLimitService(repoDirect, nil, &config.Config{}, nil, nil)
	rlDirect.HandleUpstreamError(
		context.Background(),
		account,
		http.StatusTooManyRequests,
		headers,
		[]byte(`{"error":{"type":"requests","code":"rate_limit_exceeded"}}`),
		"alias",
	)
	require.Len(t, repoDirect.modelRateLimitCalls, 1)
	require.Equal(t, "gpt-5.4", repoDirect.modelRateLimitCalls[0].scope)

	// Verify scheduler lookup matches the persisted scope.
	setAccountModelRateLimitSnapshot(account, repo.modelRateLimitCalls[0].scope, repo.modelRateLimitCalls[0].resetAt, openAIAPIKeyRateLimitReason, time.Now())
	require.True(t, account.isModelRateLimitedWithContext(context.Background(), "alias"))
}

func TestHandle429_OpenAIAPIKeySubSecondResetCeilsToWholeSecondForRFC3339(t *testing.T) {
	repo := &combined429AccountRepoStub{}
	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
	account := &Account{ID: 54, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	headers := http.Header{}
	headers.Set("x-ratelimit-remaining-requests", "0")
	headers.Set("x-ratelimit-reset-requests", "100ms")

	before := time.Now()
	svc.HandleUpstreamError(context.Background(), account, http.StatusTooManyRequests, headers, []byte(`{"error":{"type":"requests","code":"rate_limit_exceeded"}}`), "gpt-5.4")

	require.Len(t, repo.modelRateLimitCalls, 1)
	resetAt := repo.modelRateLimitCalls[0].resetAt
	require.Zero(t, resetAt.Nanosecond(), "resetAt must be rounded up to whole second so RFC3339 storage never truncates into the past")
	require.True(t, resetAt.After(before), "rounded resetAt %v must remain strictly after %v", resetAt, before)
	parsed, err := time.Parse(time.RFC3339, resetAt.UTC().Format(time.RFC3339))
	require.NoError(t, err)
	require.True(t, parsed.After(before))
}

func TestHandle429_OpenAIAPIKeyHugeNumericRetryAfterFallsBackToCooldown(t *testing.T) {
	repo := &combined429AccountRepoStub{}
	settingRepo := newMockSettingRepo()
	data, _ := json.Marshal(RateLimit429CooldownSettings{Enabled: true, CooldownSeconds: 7})
	settingRepo.data[SettingKeyRateLimit429CooldownSettings] = string(data)

	svc := NewRateLimitService(repo, nil, &config.Config{}, nil, nil)
	svc.SetSettingService(NewSettingService(settingRepo, &config.Config{}))
	account := &Account{ID: 55, Platform: PlatformOpenAI, Type: AccountTypeAPIKey}
	headers := http.Header{}
	headers.Set("Retry-After", "1000000000")

	before := time.Now()
	svc.HandleUpstreamError(context.Background(), account, http.StatusTooManyRequests, headers, []byte(`{"error":{"type":"requests","code":"rate_limit_exceeded"}}`), "gpt-5.4")
	after := time.Now()

	require.Len(t, repo.modelRateLimitCalls, 1)
	require.True(t, !repo.modelRateLimitCalls[0].resetAt.Before(before.Add(7*time.Second)) && !repo.modelRateLimitCalls[0].resetAt.After(after.Add(8*time.Second)))
}

// Anthropic 无 reset 头的 429（如 Extra usage required）也应走兜底冷却，
// 否则账号永不冷却，调度器会让每个请求反复撞同一批 429 账号（旋转木马）。
func TestHandle429_AnthropicNoResetTimeUsesFallbackCooldown(t *testing.T) {
	accountRepo := &rateLimit429AccountRepoStub{}
	settingRepo := newMockSettingRepo()
	data, _ := json.Marshal(RateLimit429CooldownSettings{Enabled: true, CooldownSeconds: 12})
	settingRepo.data[SettingKeyRateLimit429CooldownSettings] = string(data)

	settingSvc := NewSettingService(settingRepo, &config.Config{})
	svc := NewRateLimitService(accountRepo, nil, &config.Config{}, nil, nil)
	svc.SetSettingService(settingSvc)

	account := &Account{ID: 45, Platform: PlatformAnthropic, Type: AccountTypeOAuth}
	before := time.Now()
	svc.handle429(context.Background(), account, http.Header{}, []byte(`{"error":{"type":"rate_limit_error","message":"Extra usage required"}}`))
	after := time.Now()

	require.Equal(t, 1, accountRepo.rateLimitCalls)
	require.Equal(t, int64(45), accountRepo.lastRateLimitID)
	require.True(t, !accountRepo.lastRateLimitReset.Before(before.Add(12*time.Second)) && !accountRepo.lastRateLimitReset.After(after.Add(12*time.Second)))
}

// 管理端关闭兜底冷却时，Anthropic 无 reset 头的 429 保持旧行为：不标记账号。
func TestHandle429_AnthropicNoResetTimeFallbackDisabledSkipsMark(t *testing.T) {
	accountRepo := &rateLimit429AccountRepoStub{}
	settingRepo := newMockSettingRepo()
	data, _ := json.Marshal(RateLimit429CooldownSettings{Enabled: false, CooldownSeconds: 12})
	settingRepo.data[SettingKeyRateLimit429CooldownSettings] = string(data)

	settingSvc := NewSettingService(settingRepo, &config.Config{})
	svc := NewRateLimitService(accountRepo, nil, &config.Config{}, nil, nil)
	svc.SetSettingService(settingSvc)

	account := &Account{ID: 46, Platform: PlatformAnthropic, Type: AccountTypeOAuth}
	svc.handle429(context.Background(), account, http.Header{}, []byte(`{"error":{"type":"rate_limit_error","message":"Extra usage required"}}`))

	require.Zero(t, accountRepo.rateLimitCalls)
}

func TestHandle429_FallbackUsesDefaultSecondsWhenSettingServiceMissing(t *testing.T) {
	accountRepo := &rateLimit429AccountRepoStub{}
	cfg := &config.Config{}
	svc := NewRateLimitService(accountRepo, nil, cfg, nil, nil)

	account := &Account{ID: 44, Platform: PlatformGemini, Type: AccountTypeAPIKey}
	before := time.Now()
	svc.handle429(context.Background(), account, http.Header{}, []byte(`{"error":{"message":"slow down"}}`))
	after := time.Now()

	require.Equal(t, 1, accountRepo.rateLimitCalls)
	require.Equal(t, int64(44), accountRepo.lastRateLimitID)
	require.True(t, !accountRepo.lastRateLimitReset.Before(before.Add(5*time.Second)) && !accountRepo.lastRateLimitReset.After(after.Add(5*time.Second)))
}
