//go:build unit

package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

// --- BILL-08: atomicWriteFile ---

func TestAtomicWriteFile_PermCleanupAndConcurrentReaders(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "model_pricing.json")
	payload := []byte(`{"model":"claude-test","input":1}`)

	require.NoError(t, atomicWriteFile(target, payload, 0644))
	got, err := os.ReadFile(target)
	require.NoError(t, err)
	require.Equal(t, payload, got)

	if runtime.GOOS != "windows" {
		info, statErr := os.Stat(target)
		require.NoError(t, statErr)
		require.Equal(t, os.FileMode(0644), info.Mode().Perm())
	}

	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	for _, entry := range entries {
		require.False(t, strings.HasPrefix(entry.Name(), ".tmp-"), "leftover temp file: %s", entry.Name())
	}

	// Error path: target is a non-empty directory so os.Rename fails and cleans up temp file.
	badTarget := filepath.Join(dir, "blocked")
	require.NoError(t, os.MkdirAll(filepath.Join(badTarget, "nested"), 0755))
	require.NoError(t, os.WriteFile(filepath.Join(badTarget, "nested", "x"), []byte("1"), 0644))
	require.Error(t, atomicWriteFile(badTarget, payload, 0644))
	entries, err = os.ReadDir(dir)
	require.NoError(t, err)
	for _, entry := range entries {
		require.False(t, strings.HasPrefix(entry.Name(), ".tmp-"), "leftover temp file after error: %s", entry.Name())
	}

	// Concurrent reader always sees complete valid JSON (never truncated content).
	// On Windows NTFS, os.ReadFile prevents concurrent os.Rename over the target
	// file with ERROR_ACCESS_DENIED, so run the un-synchronized stress loop only
	// on POSIX hosts (production DATA_DIR is Linux).
	if runtime.GOOS != "windows" {
		stop := make(chan struct{})
		var readerErr atomic.Value
		var wg sync.WaitGroup
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
					data, readErr := os.ReadFile(target)
					if readErr != nil {
						if os.IsNotExist(readErr) {
							continue
						}
						readerErr.Store(readErr)
						return
					}
					if !json.Valid(data) {
						readerErr.Store("reader observed truncated/invalid JSON: " + string(data))
						return
					}
				}
			}
		}()

		for i := 0; i < 20; i++ {
			next, marshalErr := json.Marshal(map[string]any{"iter": i, "pad": strings.Repeat("a", 512)})
			require.NoError(t, marshalErr)
			require.NoError(t, atomicWriteFile(target, next, 0644))
		}
		close(stop)
		wg.Wait()
		require.Nil(t, readerErr.Load())
	} else {
		next, marshalErr := json.Marshal(map[string]any{"iter": 1, "pad": strings.Repeat("a", 512)})
		require.NoError(t, marshalErr)
		require.NoError(t, atomicWriteFile(target, next, 0644))
		data, readErr := os.ReadFile(target)
		require.NoError(t, readErr)
		require.True(t, json.Valid(data))
	}
}

// --- GW-03: handleAnthropicStreamingResponse timeout closes body + calls HandleStreamTimeout ---

type batch4TrackingCloser struct {
	io.Reader
	closed atomic.Bool
	close  func() error
}

func (c *batch4TrackingCloser) Close() error {
	c.closed.Store(true)
	return c.close()
}

type batch4TimeoutCounterStub struct {
	calls atomic.Int32
}

func (s *batch4TimeoutCounterStub) IncrementTimeoutCount(context.Context, int64, int) (int64, error) {
	return int64(s.calls.Add(1)), nil
}
func (s *batch4TimeoutCounterStub) GetTimeoutCount(context.Context, int64) (int64, error) {
	return int64(s.calls.Load()), nil
}
func (s *batch4TimeoutCounterStub) ResetTimeoutCount(context.Context, int64) error { return nil }
func (s *batch4TimeoutCounterStub) GetTimeoutCountTTL(context.Context, int64) (time.Duration, error) {
	return time.Minute, nil
}

func TestHandleAnthropicStreamingResponse_TimeoutClosesBodyAndNotifiesRateLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	enabledSettingsJSON, err := json.Marshal(StreamTimeoutSettings{
		Enabled:                true,
		Action:                 StreamTimeoutActionTempUnsched,
		ThresholdCount:         5,
		ThresholdWindowMinutes: 5,
		TempUnschedMinutes:     5,
	})
	require.NoError(t, err)

	t.Run("notifies_and_closes_when_client_connected", func(t *testing.T) {
		counter := &batch4TimeoutCounterStub{}
		settingRepo := &stubSettingsMapRepo{values: map[string]string{
			SettingKeyStreamTimeoutSettings: string(enabledSettingsJSON),
		}}
		rl := NewRateLimitService(nil, nil, nil, nil, nil)
		rl.SetSettingService(NewSettingService(settingRepo, nil))
		rl.SetTimeoutCounterCache(counter)

		svc := &OpenAIGatewayService{
			cfg:              &config.Config{Gateway: config.GatewayConfig{StreamDataIntervalTimeout: 1}},
			rateLimitService: rl,
		}
		pr, pw := io.Pipe()
		defer func() { _ = pw.Close() }()
		body := &batch4TrackingCloser{Reader: pr, close: pr.Close}
		resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: body}

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)
		account := &Account{ID: 7, Platform: PlatformOpenAI}

		_, streamErr := svc.handleAnthropicStreamingResponse(resp, c, account, "gpt-5", "gpt-5", "gpt-5", time.Now())
		require.Error(t, streamErr)
		require.True(t, body.closed.Load(), "resp.Body must be closed on data interval timeout")
		require.Equal(t, int32(1), counter.calls.Load(), "HandleStreamTimeout must run once on upstream timeout")
	})

	t.Run("skips_rate_limit_after_client_disconnect", func(t *testing.T) {
		counter := &batch4TimeoutCounterStub{}
		settingRepo := &stubSettingsMapRepo{values: map[string]string{
			SettingKeyStreamTimeoutSettings: string(enabledSettingsJSON),
		}}
		rl := NewRateLimitService(nil, nil, nil, nil, nil)
		rl.SetSettingService(NewSettingService(settingRepo, nil))
		rl.SetTimeoutCounterCache(counter)

		svc := &OpenAIGatewayService{
			cfg:              &config.Config{Gateway: config.GatewayConfig{StreamDataIntervalTimeout: 1}},
			rateLimitService: rl,
		}
		pr, pw := io.Pipe()
		defer func() { _ = pw.Close() }()
		body := &batch4TrackingCloser{Reader: pr, close: pr.Close}
		resp := &http.Response{StatusCode: http.StatusOK, Header: make(http.Header), Body: body}

		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/messages", nil)

		ctx, cancel := context.WithCancel(context.Background())
		c.Request = c.Request.WithContext(ctx)
		go func() {
			time.Sleep(50 * time.Millisecond)
			cancel()
		}()
		_, _ = svc.handleAnthropicStreamingResponse(resp, c, &Account{ID: 8, Platform: PlatformOpenAI}, "gpt-5", "gpt-5", "gpt-5", time.Now())
		require.True(t, body.closed.Load())
		require.Equal(t, int32(0), counter.calls.Load(), "HandleStreamTimeout must not fire after client disconnect")
	})
}

// --- GW-05: postUsageBilling guards ---

type batch4QuotaRepo struct {
	fakeQuotaRepo
	incrCalls int
}

func (r *batch4QuotaRepo) IncrementUsageWithReset(context.Context, int64, string, float64, time.Time) error {
	r.incrCalls++
	return nil
}

type batch4QuotaCache struct {
	*fakeFullCache
	incrCalls int
}

func (c *batch4QuotaCache) IncrUserPlatformQuotaUsageCache(context.Context, int64, string, float64, time.Duration, bool) error {
	c.incrCalls++
	return nil
}

func (c *batch4QuotaCache) InvalidateUserBalance(context.Context, int64) error { return nil }

type batch4UserRepoStub struct {
	UserRepository
}

func (batch4UserRepoStub) DeductBalance(context.Context, int64, float64) error { return nil }

func TestPostUsageBilling_PlatformQuotaGuards(t *testing.T) {
	daily := 10.0
	teamID := int64(55)
	newDeps := func(repo *batch4QuotaRepo, cache *batch4QuotaCache) *billingDeps {
		var bc *BillingCacheService
		if cache != nil {
			bc = &BillingCacheService{cache: cache, cfg: &config.Config{}}
		}
		return &billingDeps{
			userRepo:              batch4UserRepoStub{},
			userPlatformQuotaRepo: repo,
			billingCacheService:   bc,
			cfg:                   &config.Config{},
		}
	}

	t.Run("bonus_only_skips_platform_quota", func(t *testing.T) {
		repo := &batch4QuotaRepo{}
		cache := &batch4QuotaCache{fakeFullCache: &fakeFullCache{entry: &UserPlatformQuotaCacheEntry{DailyLimitUSD: &daily}}}
		p := &postUsageBillingParams{
			User:            &User{ID: 1},
			APIKey:          &APIKey{ID: 2},
			Platform:        PlatformAnthropic,
			Cost:            &CostBreakdown{ActualCost: 1.5},
			SubsiteSnapshot: &SubsiteSelfOperatedSnapshot{IsSelfOperated: true, SubsiteID: 9, FundingMode: SubsiteFundingModeBonusOnly},
		}
		postUsageBilling(context.Background(), p, newDeps(repo, cache))
		require.Equal(t, 0, repo.incrCalls)
		require.Equal(t, 0, cache.incrCalls)
	})

	t.Run("team_key_skips_platform_quota", func(t *testing.T) {
		repo := &batch4QuotaRepo{}
		cache := &batch4QuotaCache{fakeFullCache: &fakeFullCache{entry: &UserPlatformQuotaCacheEntry{DailyLimitUSD: &daily}}}
		p := &postUsageBillingParams{
			User:     &User{ID: 1},
			APIKey:   &APIKey{ID: 2, TeamID: &teamID},
			Platform: PlatformAnthropic,
			Cost:     &CostBreakdown{ActualCost: 1.5},
		}
		postUsageBilling(context.Background(), p, newDeps(repo, cache))
		require.Equal(t, 0, repo.incrCalls)
		require.Equal(t, 0, cache.incrCalls)
	})

	t.Run("nil_billing_cache_does_not_panic", func(t *testing.T) {
		repo := &batch4QuotaRepo{}
		p := &postUsageBillingParams{
			User:     &User{ID: 1},
			APIKey:   &APIKey{ID: 2},
			Platform: PlatformAnthropic,
			Cost:     &CostBreakdown{ActualCost: 1.5},
		}
		require.NotPanics(t, func() {
			postUsageBilling(context.Background(), p, newDeps(repo, nil))
		})
		require.Equal(t, 0, repo.incrCalls)
	})

	t.Run("personal_balance_increments_platform_quota", func(t *testing.T) {
		repo := &batch4QuotaRepo{}
		cache := &batch4QuotaCache{fakeFullCache: &fakeFullCache{entry: &UserPlatformQuotaCacheEntry{DailyLimitUSD: &daily}}}
		p := &postUsageBillingParams{
			User:     &User{ID: 1},
			APIKey:   &APIKey{ID: 2},
			Platform: PlatformAnthropic,
			Cost:     &CostBreakdown{ActualCost: 1.5},
		}
		postUsageBilling(context.Background(), p, newDeps(repo, cache))
		require.Equal(t, 1, repo.incrCalls)
		require.Equal(t, 1, cache.incrCalls)
	})
}

// --- GW-06: buildClaudeMimicDebugLine redaction ---

func TestBuildClaudeMimicDebugLine_RedactsURLQueryUserIDAndSystemPrompt(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "https://relay.example.com/v1/messages?beta=true&proxy=http%3A%2F%2Fuser%3Apass%401.2.3.4%3A8080", nil)
	rawUserID := "user_raw_secret_identifier_42"
	sysText := "你好世界-sensitive-system-prompt-body"
	body, err := json.Marshal(map[string]any{
		"metadata": map[string]any{"user_id": rawUserID},
		"system":   sysText,
	})
	require.NoError(t, err)

	line := buildClaudeMimicDebugLine(req, body, &Account{ID: 77, Name: "acct"}, "oauth", true)
	sum := sha256.Sum256([]byte(rawUserID))
	expectedHash := "sha256:" + hex.EncodeToString(sum[:4])

	require.Contains(t, line, "url=https://relay.example.com/v1/messages ")
	require.NotContains(t, line, "proxy=")
	require.NotContains(t, line, "1.2.3.4")
	require.NotContains(t, line, rawUserID)
	require.Contains(t, line, "meta.user_id="+expectedHash)
	require.NotContains(t, line, "sensitive-system-prompt-body")
	require.Contains(t, line, "system.len=")
	require.Contains(t, line, "system.len="+itoaForTest(utf8.RuneCountInString(sysText)))

	emptyLine := buildClaudeMimicDebugLine(req, []byte(`{}`), &Account{ID: 1, Name: "a"}, "oauth", false)
	require.Contains(t, emptyLine, "meta.user_id=none")
	require.Contains(t, emptyLine, "system.len=0")
}

func itoaForTest(n int) string {
	b, _ := json.Marshal(n)
	return string(b)
}

// --- GW-10: sanitizeAndTruncateForLog + modelCapacityExhaustedUntil pruning/caps ---

func TestSanitizeAndTruncateForLog_RedactsBeforeRuneSafeTruncation(t *testing.T) {
	raw := []byte("prefix api_key=dummy-secret-val " + strings.Repeat("中", 25))
	out := sanitizeAndTruncateForLog(raw, 30)
	require.NotContains(t, out, "dummy-secret-val")
	require.True(t, utf8.ValidString(out), "truncated string must stay valid UTF-8")
	require.LessOrEqual(t, utf8.RuneCountInString(out), 30)
	require.NotContains(t, out, "\n")
	require.NotContains(t, out, "\r")
}

func TestRecordModelCapacityExhausted_PrunesExpiredAndCapsSizeAndKeyLen(t *testing.T) {
	modelCapacityExhaustedMu.Lock()
	orig := modelCapacityExhaustedUntil
	modelCapacityExhaustedUntil = make(map[string]time.Time)
	modelCapacityExhaustedMu.Unlock()
	defer func() {
		modelCapacityExhaustedMu.Lock()
		modelCapacityExhaustedUntil = orig
		modelCapacityExhaustedMu.Unlock()
	}()

	now := time.Now()
	modelCapacityExhaustedMu.Lock()
	modelCapacityExhaustedUntil["expired-model"] = now.Add(-time.Second)
	modelCapacityExhaustedMu.Unlock()

	recordModelCapacityExhausted(strings.Repeat("x", antigravityModelCapacityMaxKeyLen+1), now)
	modelCapacityExhaustedMu.RLock()
	_, hasOversized := modelCapacityExhaustedUntil[strings.Repeat("x", antigravityModelCapacityMaxKeyLen+1)]
	modelCapacityExhaustedMu.RUnlock()
	require.False(t, hasOversized)

	recordModelCapacityExhausted("fresh-model", now)
	modelCapacityExhaustedMu.RLock()
	_, hasExpired := modelCapacityExhaustedUntil["expired-model"]
	_, hasFresh := modelCapacityExhaustedUntil["fresh-model"]
	modelCapacityExhaustedMu.RUnlock()
	require.False(t, hasExpired, "expired entries must be pruned on write")
	require.True(t, hasFresh)

	for i := 0; i < antigravityModelCapacityMaxEntries+10; i++ {
		recordModelCapacityExhausted("m-"+itoaForTest(i), now.Add(time.Duration(i)*time.Millisecond))
	}
	modelCapacityExhaustedMu.RLock()
	n := len(modelCapacityExhaustedUntil)
	modelCapacityExhaustedMu.RUnlock()
	require.LessOrEqual(t, n, antigravityModelCapacityMaxEntries)
}
