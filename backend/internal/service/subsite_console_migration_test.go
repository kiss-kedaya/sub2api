//go:build unit

package service

import (
	"context"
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
	auditLogs    []SubsiteAuditLog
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

func (r *fakeMigrationSubsiteRepo) CreateAuditLog(_ context.Context, log *SubsiteAuditLog) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if log != nil {
		r.auditLogs = append(r.auditLogs, *log)
	}
	return nil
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

	_, err = NormalizeSubsiteUserMigrationFilter(SubsiteUserMigrationFilterInput{
		SourceType: SubsiteUserMigrationSourceExplicitUserIDs,
	}, true)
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
}

func TestSubsiteConsoleService_ExecuteAndRollbackInvalidateCachesAndAudit(t *testing.T) {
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

	// Execute fresh batch -> invalidates each migrated user's auth cache + global subsite cache + audit log
	detail, err := consoleSvc.AdminExecuteSubsiteUserMigration(context.Background(), 7, 1, SubsiteUserMigrationExecuteInput{
		IdempotencyKey: "idem-exec-1",
		Note:           "initial batch",
	}, "127.0.0.1")
	require.NoError(t, err)
	require.Equal(t, int64(88), detail.Batch.ID)
	require.Equal(t, []int64{101, 102}, authCache.userIDs)
	require.Equal(t, 1, bus.pubHits)
	require.Equal(t, 1, onInvalidateCalls)
	require.Len(t, repo.auditLogs, 1)
	require.Equal(t, "admin.subsite.user_migration.execute", repo.auditLogs[0].Action)

	// Idempotent replay -> must NOT re-invalidate caches or duplicate audit log
	repo.executeRes.IdempotentReplay = true
	_, err = consoleSvc.AdminExecuteSubsiteUserMigration(context.Background(), 7, 1, SubsiteUserMigrationExecuteInput{
		IdempotencyKey: "idem-exec-1",
	}, "127.0.0.1")
	require.NoError(t, err)
	require.Equal(t, 1, bus.pubHits)
	require.Len(t, repo.auditLogs, 1)

	// Rollback requires non-empty reason
	_, err = consoleSvc.AdminRollbackSubsiteUserMigration(context.Background(), 7, 88, 1, SubsiteUserMigrationRollbackInput{}, "127.0.0.1")
	require.Error(t, err)

	// Rollback success -> invalidates rolled-back user auth caches + global subsite cache + audit log
	authCache.userIDs = nil
	rbRes, err := consoleSvc.AdminRollbackSubsiteUserMigration(context.Background(), 7, 88, 1, SubsiteUserMigrationRollbackInput{
		Reason: "undo migration",
	}, "127.0.0.1")
	require.NoError(t, err)
	require.Equal(t, []int64{101, 102}, rbRes.RolledBackUserIDs)
	require.Equal(t, []int64{101, 102}, authCache.userIDs)
	require.Equal(t, 2, bus.pubHits)
	require.Equal(t, 2, onInvalidateCalls)
	require.Len(t, repo.auditLogs, 2)
	require.Equal(t, "admin.subsite.user_migration.rollback", repo.auditLogs[1].Action)
}
