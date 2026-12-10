//go:build unit

package service

import (
	"context"
	"encoding/json"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

type fakeMigrationSubsiteRepo struct {
	SubsiteRepository
	mu           sync.Mutex
	previewRes   *SubsiteUserMigrationPreviewResult
	executeRes   *SubsiteUserMigrationBatchDetail
	executeErr   error
	rollbackRes  *SubsiteUserMigrationRollbackResult
	rollbackErr  error
	batches      []SubsiteUserMigrationBatch
	batchDetail  *SubsiteUserMigrationBatchDetail
	lastFilter   SubsiteUserMigrationFilterInput
	lastExecute  SubsiteUserMigrationExecuteInput
	lastRollback SubsiteUserMigrationRollbackInput
}

func (r *fakeMigrationSubsiteRepo) PreviewSubsiteUserMigration(_ context.Context, _ int64, filter SubsiteUserMigrationFilterInput) (*SubsiteUserMigrationPreviewResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lastFilter = filter
	return r.previewRes, nil
}

func (r *fakeMigrationSubsiteRepo) ExecuteSubsiteUserMigrationAtomic(_ context.Context, _, _ int64, input SubsiteUserMigrationExecuteInput) (*SubsiteUserMigrationBatchDetail, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lastExecute = input
	return r.executeRes, r.executeErr
}

func (r *fakeMigrationSubsiteRepo) ListSubsiteUserMigrationBatches(_ context.Context, _ int64, params pagination.PaginationParams) ([]SubsiteUserMigrationBatch, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.batches, &pagination.PaginationResult{Total: int64(len(r.batches)), Page: params.Page, PageSize: params.PageSize, Pages: 1}, nil
}

func (r *fakeMigrationSubsiteRepo) GetSubsiteUserMigrationBatchDetail(_ context.Context, _, _ int64) (*SubsiteUserMigrationBatchDetail, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.batchDetail, nil
}

func (r *fakeMigrationSubsiteRepo) RollbackSubsiteUserMigrationAtomic(_ context.Context, _, _, _ int64, input SubsiteUserMigrationRollbackInput) (*SubsiteUserMigrationRollbackResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lastRollback = input
	return r.rollbackRes, r.rollbackErr
}

type fakeMigrationAuthCache struct {
	mu      sync.Mutex
	userIDs []int64
}

func (f *fakeMigrationAuthCache) InvalidateAuthCacheByKey(_ context.Context, _ string)      {}
func (f *fakeMigrationAuthCache) InvalidateAuthCacheByHash(_ context.Context, _ string)     {}
func (f *fakeMigrationAuthCache) InvalidateAuthCacheForAPIKey(_ context.Context, _ *APIKey) {}
func (f *fakeMigrationAuthCache) InvalidateAuthCacheByUserID(_ context.Context, userID int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.userIDs = append(f.userIDs, userID)
}
func (f *fakeMigrationAuthCache) InvalidateAuthCacheByGroupID(_ context.Context, _ int64) {}

type fakeMigrationCacheBus struct {
	mu      sync.Mutex
	pubHits int
}

func (f *fakeMigrationCacheBus) PublishSubsiteChanged(_ context.Context) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.pubHits++
	return nil
}
func (f *fakeMigrationCacheBus) SubscribeSubsiteChanged(_ context.Context, _ func()) error {
	return nil
}

func TestNormalizeSubsiteUserMigrationFilter(t *testing.T) {
	f, err := NormalizeSubsiteUserMigrationFilter(SubsiteUserMigrationFilterInput{}, true)
	require.NoError(t, err)
	require.Equal(t, SubsiteUserMigrationSourceInviterDirect, f.SourceType)
	require.Equal(t, SubsiteUserMigrationRatePolicyDrop, f.CustomRatePolicy)
	require.Equal(t, SubsiteUserMigrationMaxExecuteLimit, f.Limit)

	// explicit_user_ids requires non-empty valid IDs
	_, err = NormalizeSubsiteUserMigrationFilter(SubsiteUserMigrationFilterInput{
		SourceType: SubsiteUserMigrationSourceExplicitUserIDs,
	}, true)
	require.Error(t, err)

	// Non-empty user_ids containing <= 0 must be rejected with 400 (never degrade to full inviter_direct pool)
	_, err = NormalizeSubsiteUserMigrationFilter(SubsiteUserMigrationFilterInput{
		SourceType: SubsiteUserMigrationSourceInviterDirect,
		UserIDs:    []int64{0},
	}, true)
	require.Error(t, err)

	_, err = NormalizeSubsiteUserMigrationFilter(SubsiteUserMigrationFilterInput{
		SourceType: SubsiteUserMigrationSourceInviterDirect,
		UserIDs:    []int64{10, -5},
	}, false)
	require.Error(t, err)

	_, err = NormalizeSubsiteUserMigrationFilter(SubsiteUserMigrationFilterInput{
		Limit: 101,
	}, true)
	require.Error(t, err)

	after := time.Date(2026, 12, 10, 0, 0, 0, 0, time.UTC)
	before := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	_, err = NormalizeSubsiteUserMigrationFilter(SubsiteUserMigrationFilterInput{
		RegisteredAfter:  &after,
		RegisteredBefore: &before,
	}, false)
	require.Error(t, err)

	require.InDelta(t, 1.5, ComputeSubsiteMigrationCarriedRate(1.1, 1.5), 1e-9)
	require.InDelta(t, 2.2, ComputeSubsiteMigrationCarriedRate(2.2, 1.5), 1e-9)

	// Request fingerprint is order-independent for user_ids and distinguishes parameter diffs
	fp1 := ComputeSubsiteMigrationRequestFingerprint(SubsiteUserMigrationFilterInput{
		SourceType: SubsiteUserMigrationSourceExplicitUserIDs,
		UserIDs:    []int64{20, 10},
		Limit:      50,
	})
	fp2 := ComputeSubsiteMigrationRequestFingerprint(SubsiteUserMigrationFilterInput{
		SourceType: SubsiteUserMigrationSourceExplicitUserIDs,
		UserIDs:    []int64{10, 20},
		Limit:      50,
	})
	fp3 := ComputeSubsiteMigrationRequestFingerprint(SubsiteUserMigrationFilterInput{
		SourceType: SubsiteUserMigrationSourceExplicitUserIDs,
		UserIDs:    []int64{10, 20},
		Limit:      100,
	})
	fp4 := ComputeSubsiteMigrationRequestFingerprint(SubsiteUserMigrationFilterInput{
		SourceType: SubsiteUserMigrationSourceExplicitUserIDs,
		UserIDs:    []int64{10, 20},
		Limit:      50,
	}, "different note")
	require.Equal(t, fp1, fp2)
	require.NotEqual(t, fp1, fp3)
	require.NotEqual(t, fp1, fp4)

	// AppliedRate unmarshals both legacy float and new structured {rate_multiplier, updated_at}
	var legacyMap map[int64]SubsiteMigrationAppliedRate
	require.NoError(t, json.Unmarshal([]byte(`{"10":1.5}`), &legacyMap))
	require.InDelta(t, 1.5, legacyMap[10].RateMultiplier, 1e-9)
	require.Nil(t, legacyMap[10].UpdatedAt)

	var newMap map[int64]SubsiteMigrationAppliedRate
	require.NoError(t, json.Unmarshal([]byte(`{"10":{"rate_multiplier":1.5,"updated_at":"2026-12-10T14:00:00Z"}}`), &newMap))
	require.InDelta(t, 1.5, newMap[10].RateMultiplier, 1e-9)
	require.NotNil(t, newMap[10].UpdatedAt)
}

func TestSubsiteConsoleService_ExecuteAndRollbackInvalidateCachesAndRejectInvalidUserIDs(t *testing.T) {
	repo := &fakeMigrationSubsiteRepo{
		executeRes: &SubsiteUserMigrationBatchDetail{
			Batch: SubsiteUserMigrationBatch{
				ID:             88,
				SubsiteID:      7,
				SourceType:     SubsiteUserMigrationSourceInviterDirect,
				IdempotencyKey: "idem-exec-1",
				MatchedCount:   2,
				MigratedCount:  2,
			},
			MigratedUserIDs: []int64{101, 102},
		},
		rollbackRes: &SubsiteUserMigrationRollbackResult{
			Batch: SubsiteUserMigrationBatch{
				ID:              88,
				SubsiteID:       7,
				Status:          SubsiteUserMigrationBatchStatusRolledBack,
				RolledBackCount: 2,
			},
			RolledBackUserIDs: []int64{101, 102},
		},
	}
	bus := &fakeMigrationCacheBus{}
	authCache := &fakeMigrationAuthCache{}
	subSvc := NewSubsiteService(repo, nil, nil, bus, nil, nil)
	onInvalidateCalls := 0
	subSvc.OnInvalidate(func() { onInvalidateCalls++ })
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, authCache, nil)

	// Execute fresh batch -> passes fingerprint & clientIP to repo (which audits in-tx), then invalidates caches
	detail, err := consoleSvc.AdminExecuteSubsiteUserMigration(context.Background(), 7, 1, SubsiteUserMigrationExecuteInput{
		IdempotencyKey: "idem-exec-1",
		Note:           "initial batch",
	}, "127.0.0.1")
	require.NoError(t, err)
	require.Equal(t, int64(88), detail.Batch.ID)
	require.Equal(t, "127.0.0.1", repo.lastExecute.ClientIP)
	require.NotEmpty(t, repo.lastExecute.RequestFingerprint)
	require.Equal(t, []int64{101, 102}, authCache.userIDs)
	require.Equal(t, 1, bus.pubHits)
	require.Equal(t, 1, onInvalidateCalls)

	// Idempotent replay -> must NOT re-invalidate caches
	repo.executeRes.IdempotentReplay = true
	_, err = consoleSvc.AdminExecuteSubsiteUserMigration(context.Background(), 7, 1, SubsiteUserMigrationExecuteInput{
		IdempotencyKey: "idem-exec-1",
	}, "127.0.0.1")
	require.NoError(t, err)
	require.Equal(t, 1, bus.pubHits)

	// Rollback requires non-empty reason
	_, err = consoleSvc.AdminRollbackSubsiteUserMigration(context.Background(), 7, 88, 1, SubsiteUserMigrationRollbackInput{}, "127.0.0.1")
	require.Error(t, err)

	// Rollback with non-empty invalid user_ids like [0] MUST return 400 (never silently rollback entire batch)
	_, err = consoleSvc.AdminRollbackSubsiteUserMigration(context.Background(), 7, 88, 1, SubsiteUserMigrationRollbackInput{
		UserIDs: []int64{0},
		Reason:  "partial revert",
	}, "127.0.0.1")
	require.Error(t, err)

	// Rollback success -> forwards ClientIP to repo and invalidates caches
	authCache.userIDs = nil
	rbRes, err := consoleSvc.AdminRollbackSubsiteUserMigration(context.Background(), 7, 88, 1, SubsiteUserMigrationRollbackInput{
		Reason: "undo migration",
	}, "127.0.0.1")
	require.NoError(t, err)
	require.Equal(t, "127.0.0.1", repo.lastRollback.ClientIP)
	require.Equal(t, []int64{101, 102}, rbRes.RolledBackUserIDs)
	require.Equal(t, []int64{101, 102}, authCache.userIDs)
	require.Equal(t, 2, bus.pubHits)
	require.Equal(t, 2, onInvalidateCalls)
}
