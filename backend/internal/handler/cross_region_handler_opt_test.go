//go:build unit

package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type overlapConcurrencyCache struct {
	service.ConcurrencyCache
	trackStarted chan struct{}
	userStarted  chan struct{}
	trackOnce    sync.Once
	userOnce     sync.Once
}

func (c *overlapConcurrencyCache) AcquireUserSlot(_ context.Context, _ int64, _ int, _ string) (bool, error) {
	c.userOnce.Do(func() { close(c.userStarted) })
	select {
	case <-c.trackStarted:
	case <-time.After(500 * time.Millisecond):
	}
	return true, nil
}

func (c *overlapConcurrencyCache) ReleaseUserSlot(_ context.Context, _ int64, _ string) error {
	return nil
}

func (c *overlapConcurrencyCache) TrackAPIKeySlot(_ context.Context, _ int64, _ string) error {
	c.trackOnce.Do(func() { close(c.trackStarted) })
	select {
	case <-c.userStarted:
	case <-time.After(500 * time.Millisecond):
	}
	return nil
}

func (c *overlapConcurrencyCache) RenewAPIKeySlot(_ context.Context, _ int64, _ string) error {
	return nil
}

func (c *overlapConcurrencyCache) ReleaseAPIKeySlot(_ context.Context, _ int64, _ string) error {
	return nil
}

func (c *overlapConcurrencyCache) GetAPIKeyConcurrencyBatch(_ context.Context, ids []int64) (map[int64]int, error) {
	out := make(map[int64]int, len(ids))
	return out, nil
}

func TestAcquireUserSlotWithWait_ParallelizesUnlimitedKeyTrackWithUserSlot(t *testing.T) {
	gin.SetMode(gin.TestMode)
	cache := &overlapConcurrencyCache{
		trackStarted: make(chan struct{}),
		userStarted:  make(chan struct{}),
	}
	concSvc := service.NewConcurrencyService(cache)
	t.Cleanup(concSvc.StopAPIKeySlotRenewer)
	helper := NewConcurrencyHelper(concSvc, SSEPingFormatComment, 0)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/responses", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), &service.APIKey{
		ID:               99,
		UserID:           10,
		ConcurrencyLimit: 0, // unlimited => stats-only TrackAPIKeySlot overlaps TryAcquireUserSlot
	})

	start := time.Now()
	streamStarted := false
	release, err := helper.AcquireUserSlotWithWait(c, 10, 5, false, &streamStarted)
	elapsed := time.Since(start)
	require.NoError(t, err)
	require.NotNil(t, release)
	// Both barriers must have met immediately rather than timing out at 500ms.
	require.Less(t, elapsed, 250*time.Millisecond, "TrackAPIKeySlot and TryAcquireUserSlot must overlap in parallel")
	release()
}

type countingQuotaBillingCache struct {
	service.BillingCache
	mu       sync.Mutex
	getCalls int
}

func (c *countingQuotaBillingCache) GetUserBalance(_ context.Context, _ int64) (float64, error) {
	return 100.0, nil
}

func (c *countingQuotaBillingCache) GetUserPlatformQuotaCache(_ context.Context, _ int64, _ string) (*service.UserPlatformQuotaCacheEntry, bool, error) {
	c.mu.Lock()
	c.getCalls++
	c.mu.Unlock()
	now := time.Now().UTC()
	return &service.UserPlatformQuotaCacheEntry{
		SchemaVersion:      service.UserPlatformQuotaCacheSchemaV1,
		DailyWindowStart:   &now,
		WeeklyWindowStart:  &now,
		MonthlyWindowStart: &now,
	}, true, nil
}

func (c *countingQuotaBillingCache) calls() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.getCalls
}

type noopQuotaRepo struct {
	service.UserPlatformQuotaRepository
}

func TestUsageRecordContext_PreservesUserPlatformQuotaLimitState(t *testing.T) {
	cfg := &config.Config{}
	cfg.Billing.UserPlatformQuotaCacheTTLSeconds = 300
	cache := &countingQuotaBillingCache{}
	billingSvc := service.NewBillingCacheService(cache, nil, nil, nil, nil, nil, cfg, &noopQuotaRepo{})
	t.Cleanup(billingSvc.Stop)

	gw := &service.GatewayService{}
	reqCtx := gw.PrepareSchedulerRequestContext(context.Background())
	err := billingSvc.CheckBillingEligibility(reqCtx, &service.User{ID: 7}, &service.APIKey{ID: 8, UserID: 7}, nil, nil, "openai")
	require.NoError(t, err)
	require.Equal(t, 1, cache.calls())

	detached := usageRecordContext(reqCtx, context.Background())
	require.False(t, billingSvc.HasUserPlatformQuotaLimit(detached, 7, "openai"))
	require.Equal(t, 1, cache.calls(), "HasUserPlatformQuotaLimit must reuse propagated admission decision with 0 extra Redis reads")
}

func TestUsageRecordContext_PreservesForcePlatformAndResolvedTargetPlatform(t *testing.T) {
	parent := context.WithValue(context.Background(), ctxkey.ForcePlatform, service.PlatformAntigravity)
	parent = service.WithResolvedTargetPlatform(parent, service.PlatformDeepseek)

	detached := usageRecordContext(parent, context.Background())
	gotForce, _ := detached.Value(ctxkey.ForcePlatform).(string)
	require.Equal(t, service.PlatformAntigravity, gotForce)
	gotResolved, ok := service.ResolvedTargetPlatformFromContext(detached)
	require.True(t, ok)
	require.Equal(t, service.PlatformDeepseek, gotResolved)

	// Blank / unset values must not be propagated.
	emptyDetached := usageRecordContext(context.WithValue(context.Background(), ctxkey.ForcePlatform, "   "), context.Background())
	_, hasForce := emptyDetached.Value(ctxkey.ForcePlatform).(string)
	require.False(t, hasForce)
	_, hasResolved := service.ResolvedTargetPlatformFromContext(emptyDetached)
	require.False(t, hasResolved)
}
