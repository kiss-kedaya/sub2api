//go:build unit

package service

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	"github.com/Wei-Shaw/sub2api/ent/paymentorder"
	dbpredicate "github.com/Wei-Shaw/sub2api/ent/predicate"
	"github.com/stretchr/testify/require"
)

type batchQualityCheckRepoStub struct {
	settings    []*GroupQualityCheckSettings
	batchResult map[int64][]*GroupQualityCheckResult
	batchCalls  atomic.Int32
	singleCalls atomic.Int32
	getCalls    atomic.Int32
}

func (s *batchQualityCheckRepoStub) UpsertSettings(context.Context, *GroupQualityCheckSettings) (*GroupQualityCheckSettings, error) {
	return nil, nil
}
func (s *batchQualityCheckRepoStub) GetSettings(context.Context, int64) (*GroupQualityCheckSettings, error) {
	s.getCalls.Add(1)
	return nil, nil
}
func (s *batchQualityCheckRepoStub) ListAllSettings(context.Context) ([]*GroupQualityCheckSettings, error) {
	return s.settings, nil
}
func (s *batchQualityCheckRepoStub) ListRecentResults(context.Context, int64, time.Time, int) ([]*GroupQualityCheckResult, error) {
	s.singleCalls.Add(1)
	return nil, nil
}
func (s *batchQualityCheckRepoStub) ListRecentResultsByGroupIDs(context.Context, []int64, time.Time, int) (map[int64][]*GroupQualityCheckResult, error) {
	s.batchCalls.Add(1)
	return s.batchResult, nil
}
func (s *batchQualityCheckRepoStub) ListGroupBuckets(context.Context, []int64, time.Time, int64) ([]GroupQualityBucketRow, error) {
	return nil, nil
}
func (s *batchQualityCheckRepoStub) ListGroupEvents(context.Context, int64, int) ([]*GroupQualityEvent, error) {
	return nil, nil
}
func (s *batchQualityCheckRepoStub) GetGroupEventArtwork(context.Context, int64, int64) (string, error) {
	return "", ErrGroupQualityEventNotFound
}

func TestGroupQualityCheckService_ListGroupStatuses_UsesBatchQuery(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	repo := &batchQualityCheckRepoStub{
		settings: []*GroupQualityCheckSettings{
			{GroupID: 1, Enabled: false},
			{GroupID: 2, Enabled: true},
			{GroupID: 3, Enabled: true},
		},
		batchResult: map[int64][]*GroupQualityCheckResult{
			2: {
				{GroupID: 2, AccountID: 10, Status: "success", CreatedAt: now},
				{GroupID: 2, AccountID: 11, Status: "success", CreatedAt: now},
			},
			3: {
				{GroupID: 3, AccountID: 12, Status: "degraded", CreatedAt: now},
				{GroupID: 3, AccountID: 13, Status: "success", CreatedAt: now},
			},
		},
	}
	svc := NewGroupQualityCheckService(repo, nil)
	statuses, err := svc.ListGroupStatuses(context.Background())
	require.NoError(t, err)
	require.Equal(t, int32(1), repo.batchCalls.Load(), "must load all enabled groups in 1 batch query")
	require.Equal(t, int32(0), repo.singleCalls.Load(), "must not fall back to per-group ListRecentResults")
	require.Equal(t, int32(0), repo.getCalls.Load(), "must not re-query GetSettings per group")
	require.Equal(t, "unknown", statuses[1].Status)
	require.False(t, statuses[1].Enabled)
	require.Equal(t, "healthy", statuses[2].Status)
	require.Equal(t, 2, statuses[2].CheckedAccounts)
	require.Equal(t, "suspect", statuses[3].Status)
	require.Equal(t, 1, statuses[3].DegradedAccounts)
}

type slowQualityEventsRepoStub struct {
	flakyQualityCheckRepoStub
	eventsCalls atomic.Int32
	eventsDelay time.Duration
	events      []*GroupQualityEvent
}

func (s *slowQualityEventsRepoStub) ListGroupEvents(ctx context.Context, groupID int64, limit int) ([]*GroupQualityEvent, error) {
	s.eventsCalls.Add(1)
	if s.eventsDelay > 0 {
		select {
		case <-time.After(s.eventsDelay):
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return s.events, nil
}

func TestChannelMonitorV2_QualityEventsCachedAndDeepCloned(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	score := 88.5
	qRepo := &slowQualityEventsRepoStub{
		events: []*GroupQualityEvent{{
			ID:        1,
			GroupID:   7,
			Status:    "audit_pass",
			ModelID:   "claude-sonnet",
			CreatedAt: now,
			AuditSummary: &ChanshuiPublicSummary{
				Score:          &score,
				CandidateModel: "claude-sonnet",
				Sections:       []ChanshuiPublicSection{{Name: "reasoning", Status: "pass", Score: &score}},
			},
		}},
	}
	svc := NewChannelMonitorV2Service(&channelMonitorV2RepoStub{config: ChannelMonitorV2Config{Version: 1, Enabled: true}})
	svc.now = func() time.Time { return now }
	svc.SetGroupQualityCheckService(NewGroupQualityCheckService(qRepo, nil))

	ev1, err := svc.QualityEvents(context.Background(), 7, 30)
	require.NoError(t, err)
	require.Len(t, ev1, 1)
	// Mutate caller copy in place to verify cache deep-clone isolation.
	ev1[0].Status = "mutated"
	*ev1[0].AuditSummary.Score = 0

	ev2, err := svc.QualityEvents(context.Background(), 7, 30)
	require.NoError(t, err)
	require.Equal(t, int32(1), qRepo.eventsCalls.Load(), "second call within 45s must hit cache")
	require.Equal(t, "audit_pass", ev2[0].Status)
	require.InDelta(t, 88.5, *ev2[0].AuditSummary.Score, 1e-9)

	// Expire TTL and verify reload.
	now = now.Add(channelMonitorV2QualityEventsCacheTTL + time.Second)
	_, err = svc.QualityEvents(context.Background(), 7, 30)
	require.NoError(t, err)
	require.Equal(t, int32(2), qRepo.eventsCalls.Load())
}

type slowQualityBucketsRepoStub struct {
	flakyQualityCheckRepoStub
	delay time.Duration
}

func (s *slowQualityBucketsRepoStub) ListGroupBuckets(ctx context.Context, groupIDs []int64, since time.Time, bucketSeconds int64) ([]GroupQualityBucketRow, error) {
	select {
	case <-time.After(s.delay):
		return nil, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func TestChannelMonitorV2_MatrixParallelQualityTimeoutDegradesWithoutBlocking(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	gid := int64(7)
	repo := &channelMonitorV2CountingRepoStub{
		channelMonitorV2RepoStub: channelMonitorV2RepoStub{
			config: ChannelMonitorV2Config{Version: 1, Enabled: true},
			matrix: &ChannelMonitorV2Matrix{
				GroupBy: ChannelMonitorV2GroupByPlatformGroup,
				Items: []ChannelMonitorV2MatrixRow{{
					Platform:  "anthropic",
					GroupID:   &gid,
					GroupName: "vip",
				}},
			},
		},
	}
	qRepo := &slowQualityBucketsRepoStub{delay: 10 * time.Second}
	svc := NewChannelMonitorV2Service(repo)
	svc.now = func() time.Time { return now }
	svc.SetGroupQualityCheckService(NewGroupQualityCheckService(qRepo, nil))

	started := time.Now()
	matrix, err := svc.Matrix(context.Background(), ChannelMonitorV2Filter{
		Start:  now.Add(-90 * time.Minute),
		End:    now,
		Bucket: 5 * time.Minute,
	}, ChannelMonitorV2GroupByPlatformGroup, true)
	elapsed := time.Since(started)
	require.NoError(t, err)
	require.Len(t, matrix.Items, 1)
	require.False(t, matrix.Items[0].QualityEnabled)
	require.Less(t, elapsed, 4*time.Second, "quality timeout must cap wait at ~2s instead of stalling 10s+")
}

func TestModelPlazaService_ListGroups_SingleflightCacheAndDeepClone(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	price := 0.000003
	var calls atomic.Int32
	gate := make(chan struct{})
	chRepo := &mockChannelRepository{
		listAllFn: func(ctx context.Context) ([]Channel, error) {
			calls.Add(1)
			<-gate
			return []Channel{{
				ID:       1,
				Name:     "main",
				Status:   StatusActive,
				GroupIDs: []int64{10},
				ModelPricing: []ChannelModelPricing{{
					Platform:    PlatformAnthropic,
					Models:      []string{"claude-sonnet-4-6"},
					BillingMode: BillingModeToken,
					InputPrice:  &price,
				}},
			}}, nil
		},
	}
	grpRepo := &stubGroupRepoForAvailable{
		activeGroups: []Group{{
			ID:             10,
			Name:           "std",
			Platform:       PlatformAnthropic,
			Status:         StatusActive,
			RateMultiplier: 1.0,
		}},
	}
	svc := NewModelPlazaService(chRepo, grpRepo, nil, nil, nil)
	svc.now = func() time.Time { return now }

	// Concurrent burst collapses to 1 repo load via singleflight.
	var wg sync.WaitGroup
	results := make([][]PlazaGroup, 6)
	errs := make([]error, 6)
	for i := range results {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			results[idx], errs[idx] = svc.ListGroups(context.Background())
		}(i)
	}
	close(gate)
	wg.Wait()

	require.Equal(t, int32(1), calls.Load(), "concurrent callers must share one singleflight load")
	for i := range results {
		require.NoError(t, errs[i])
		require.Len(t, results[i], 1)
	}

	// Mutating returned slice/pricing must not pollute cache.
	results[0][0].Name = "mutated"
	*results[0][0].Models[0].Pricing.InputPrice = 999
	cached, err := svc.ListGroups(context.Background())
	require.NoError(t, err)
	require.Equal(t, int32(1), calls.Load())
	require.Equal(t, "std", cached[0].Name)
	require.InDelta(t, price, *cached[0].Models[0].Pricing.InputPrice, 1e-12)

	// After 30s TTL expires, cache reloads cleanly.
	now = now.Add(defaultModelPlazaCacheTTL + time.Second)
	_, err = svc.ListGroups(context.Background())
	require.NoError(t, err)
	require.Equal(t, int32(2), calls.Load())
}

func TestPaymentOrderBoundedCountLimitAndQuery(t *testing.T) {
	require.Equal(t, 10001, paymentOrderBoundedCountLimit(0, 20))
	require.Equal(t, 10001, paymentOrderBoundedCountLimit(5000, 50))
	require.Equal(t, 10051, paymentOrderBoundedCountLimit(10000, 50))
	require.Equal(t, 10001, paymentOrderBoundedCountLimit(-1, -1))

	query, args := paymentOrderBoundedCountQuery(dialect.Postgres, []dbpredicate.PaymentOrder{
		paymentorder.UserIDEQ(42),
		paymentorder.StatusEQ("COMPLETED"),
	}, 10001)
	require.Contains(t, query, `SELECT COUNT(*) FROM (SELECT 1 FROM "payment_orders"`)
	require.Contains(t, query, `LIMIT 10001`)
	require.Equal(t, []any{int64(42), "COMPLETED"}, args)
}
