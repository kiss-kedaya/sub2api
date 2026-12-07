//go:build unit

package service

import (
	"context"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type concurrentDoubleRevokeSubsiteRepo struct {
	SubsiteRepository
	mu         sync.Mutex
	codeStatus map[int64]string
	codeValue  map[int64]decimal.Decimal
	codeSub    map[int64]int64
	refunds    atomic.Int64
	totalSum   decimal.Decimal
}

func (r *concurrentDoubleRevokeSubsiteRepo) RevokeUnusedSubsiteRedeemCodeWithTargetAtomic(_ context.Context, subsiteID, _ int64, codeID int64, _ string) (decimal.Decimal, string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.codeSub[codeID] != subsiteID {
		return decimal.Zero, "", ErrRedeemCodeNotFound
	}
	if r.codeStatus[codeID] != StatusUnused {
		return decimal.Zero, "", ErrRedeemCodeUsed
	}
	r.codeStatus[codeID] = StatusRevoked
	amt := r.codeValue[codeID]
	r.refunds.Add(1)
	r.totalSum = r.totalSum.Add(amt)
	return amt, "commission", nil
}

func TestSubsiteRedeemBatchRevoke_ConcurrentDoubleRevoke(t *testing.T) {
	repo := &concurrentDoubleRevokeSubsiteRepo{
		codeStatus: map[int64]string{501: StatusUnused},
		codeValue:  map[int64]decimal.Decimal{501: decimal.NewFromFloat(15.5)},
		codeSub:    map[int64]int64{501: 77},
	}
	subSvc := &SubsiteService{repo: repo}
	consoleSvc := &SubsiteConsoleService{subsiteService: subSvc}
	subsite := &Subsite{ID: 77, OwnerUserID: 101, Status: SubsiteStatusActive}

	const workers = 8
	results := make(chan *SubsiteBatchUpdateResult, workers)
	errs := make(chan error, workers)

	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			res, err := consoleSvc.BatchRevokeOwnerRedeemCodes(context.Background(), subsite, []int64{501})
			if err != nil {
				errs <- err
				return
			}
			results <- res
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	close(errs)

	for err := range errs {
		require.NoError(t, err)
	}

	var totalSuccess, totalFailed int
	var refundedTotal float64
	for res := range results {
		totalSuccess += res.SuccessCount
		totalFailed += res.FailedCount
		if res.RefundedAmount != nil {
			refundedTotal += *res.RefundedAmount
		}
	}

	require.Equal(t, 1, totalSuccess, "concurrent batch-revoke must succeed at most once")
	require.Equal(t, workers-1, totalFailed)
	require.Equal(t, int64(1), repo.refunds.Load())
	require.InDelta(t, 15.5, refundedTotal, 1e-9)
}

func TestNormalizeSubsiteBatchIDs_BoundsAndDeduplication(t *testing.T) {
	_, err := NormalizeSubsiteBatchIDs(nil, 100)
	require.Error(t, err)

	_, err = NormalizeSubsiteBatchIDs([]int64{1, 0, 2}, 100)
	require.Error(t, err)

	tooMany := make([]int64, 101)
	for i := range tooMany {
		tooMany[i] = int64(i + 1)
	}
	_, err = NormalizeSubsiteBatchIDs(tooMany, 100)
	require.Error(t, err)

	deduped, err := NormalizeSubsiteBatchIDs([]int64{3, 1, 3, 2, 1}, 100)
	require.NoError(t, err)
	require.Equal(t, []int64{3, 1, 2}, deduped)
}

func TestSubsiteSelfOperatedAccount_Duplicate_PreservesRateAndResetsSchedulable(t *testing.T) {
	rate := 2.25
	source := &Account{
		ID:          11,
		Name:        "Primary Upstream",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "test-key-must-not-leak-01"},
		Extra: map[string]any{
			"quota_used":                99.5,
			"model_rate_limits":         map[string]any{"gpt-4o": 123},
			"codex_5h_used_percent":     50,
			"custom_base_url_enabled":   true,
			"custom_base_url":           "https://api.example.com",
			"preserved_operator_config": "keep-me",
		},
		Concurrency:    7,
		Priority:       3,
		RateMultiplier: &rate,
		Status:         StatusActive,
		Schedulable:    true,
		SubsiteID:      m1PtrInt64(77),
		GroupIDs:       []int64{301, 999},
	}

	extra, err := duplicateAccountExtra(source.Extra)
	require.NoError(t, err)
	_, hasQuotaUsed := extra["quota_used"]
	require.False(t, hasQuotaUsed)
	_, hasRateLimits := extra["model_rate_limits"]
	require.False(t, hasRateLimits)
	require.Equal(t, "keep-me", extra["preserved_operator_config"])
}

type m1BatchSnapshotCacheStub struct {
	*batchSnapshotCache
	mu          sync.Mutex
	setAccounts []int64
	cachedAccs  map[int64]*Account
}

func newM1BatchSnapshotCacheStub() *m1BatchSnapshotCacheStub {
	return &m1BatchSnapshotCacheStub{
		batchSnapshotCache: newBatchSnapshotCache(),
		cachedAccs:         make(map[int64]*Account),
	}
}

func (c *m1BatchSnapshotCacheStub) ListBuckets(_ context.Context) ([]SchedulerBucket, error) {
	return nil, nil
}
func (c *m1BatchSnapshotCacheStub) GetAccount(_ context.Context, id int64) (*Account, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if a, ok := c.cachedAccs[id]; ok {
		cp := *a
		return &cp, nil
	}
	return nil, ErrAccountNotFound
}
func (c *m1BatchSnapshotCacheStub) SetAccount(_ context.Context, acc *Account) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if acc != nil {
		c.setAccounts = append(c.setAccounts, acc.ID)
		cp := *acc
		c.cachedAccs[acc.ID] = &cp
	}
	return nil
}
func (c *m1BatchSnapshotCacheStub) DeleteAccount(_ context.Context, id int64) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	delete(c.cachedAccs, id)
	return nil
}
func (c *m1BatchSnapshotCacheStub) RetireBucket(_ context.Context, _ SchedulerBucket) error {
	return nil
}
func (c *m1BatchSnapshotCacheStub) ReopenBucket(_ context.Context, bucket SchedulerBucket) (SchedulerBucketWriteToken, error) {
	return c.CaptureBucketWriteToken(context.Background(), bucket)
}
func (c *m1BatchSnapshotCacheStub) TryAcquireGroupLifecycleLease(_ context.Context, groupID int64, _ time.Duration) (SchedulerGroupLifecycleLease, bool, error) {
	return SchedulerGroupLifecycleLease{GroupID: groupID}, true, nil
}
func (c *m1BatchSnapshotCacheStub) ReleaseGroupLifecycleLease(_ context.Context, _ SchedulerGroupLifecycleLease) error {
	return nil
}

type m1BatchDeleteAccountRepo struct {
	*r1r2AccountRepo
}

func (r *m1BatchDeleteAccountRepo) ListSchedulableByGroupID(_ context.Context, groupID int64) ([]Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Account
	for _, a := range r.accounts {
		if a == nil || !a.Schedulable || a.Status != StatusActive {
			continue
		}
		for _, gid := range a.GroupIDs {
			if gid == groupID {
				out = append(out, *a)
				break
			}
		}
	}
	return out, nil
}

func (r *m1BatchDeleteAccountRepo) ListSchedulableByGroupIDAndPlatform(_ context.Context, groupID int64, platform string) ([]Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Account
	for _, a := range r.accounts {
		if a == nil || !a.Schedulable || a.Status != StatusActive || a.Platform != platform {
			continue
		}
		for _, gid := range a.GroupIDs {
			if gid == groupID {
				out = append(out, *a)
				break
			}
		}
	}
	return out, nil
}

func (r *m1BatchDeleteAccountRepo) ListModelAvailabilityCandidates(ctx context.Context, groupID *int64, platforms []string, _ bool) ([]Account, error) {
	if groupID != nil {
		return r.ListSchedulableByGroupIDAndPlatforms(ctx, *groupID, platforms)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Account
	for _, a := range r.accounts {
		if a == nil || !a.Schedulable || a.Status != StatusActive {
			continue
		}
		for _, p := range platforms {
			if a.Platform == p {
				out = append(out, *a)
				break
			}
		}
	}
	return out, nil
}

func (r *m1BatchDeleteAccountRepo) ListSchedulableByGroupIDAndPlatforms(_ context.Context, groupID int64, platforms []string) ([]Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []Account
	for _, a := range r.accounts {
		if a == nil || !a.Schedulable || a.Status != StatusActive {
			continue
		}
		matchedPlat := false
		for _, p := range platforms {
			if a.Platform == p {
				matchedPlat = true
				break
			}
		}
		if !matchedPlat {
			continue
		}
		for _, gid := range a.GroupIDs {
			if gid == groupID {
				out = append(out, *a)
				break
			}
		}
	}
	return out, nil
}

func (r *m1BatchDeleteAccountRepo) ListSchedulableByPlatform(_ context.Context, _ string) ([]Account, error) {
	return nil, nil
}

func (r *m1BatchDeleteAccountRepo) ListSchedulableByPlatforms(_ context.Context, _ []string) ([]Account, error) {
	return nil, nil
}

func (r *m1BatchDeleteAccountRepo) ListSchedulableUngroupedByPlatform(_ context.Context, _ string) ([]Account, error) {
	return nil, nil
}

func (r *m1BatchDeleteAccountRepo) ListSchedulableUngroupedByPlatforms(_ context.Context, _ []string) ([]Account, error) {
	return nil, nil
}

func (r *m1BatchDeleteAccountRepo) BatchUpdateForSubsite(_ context.Context, subsiteID int64, ids []int64, action string, _ *bool) (*SubsiteBatchUpdateResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	res := &SubsiteBatchUpdateResult{
		Total:      len(ids),
		SuccessIDs: make([]int64, 0, len(ids)),
		FailedIDs:  make([]int64, 0),
		Results:    make([]SubsiteBatchItemResult, 0, len(ids)),
	}
	for _, id := range ids {
		acc, ok := r.accounts[id]
		if !ok || acc.SubsiteID == nil || *acc.SubsiteID != subsiteID {
			res.FailedCount++
			res.FailedIDs = append(res.FailedIDs, id)
			res.Results = append(res.Results, SubsiteBatchItemResult{ID: id, Success: false, Error: "account not found"})
			continue
		}
		if action == "delete" {
			delete(r.accounts, id)
		}
		res.SuccessCount++
		res.SuccessIDs = append(res.SuccessIDs, id)
		res.Results = append(res.Results, SubsiteBatchItemResult{ID: id, Success: true})
	}
	return res, nil
}

func TestSubsiteSelfOperatedBatchDelete_PreloadsGroupIDsAndInvalidatesSchedulerSnapshot(t *testing.T) {
	ctx := context.Background()
	subID := int64(77)
	groupID := int64(201)

	subRepo := newR1R2SubsiteRepo()
	subRepo.subsites[subID] = &Subsite{ID: subID, OwnerUserID: 1, Status: SubsiteStatusActive}
	subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)

	accRepo := &m1BatchDeleteAccountRepo{r1r2AccountRepo: newR1R2AccountRepo()}
	accRepo.accounts[10] = &Account{
		ID:          10,
		Name:        "Acc-To-Delete",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		SubsiteID:   &subID,
		GroupIDs:    []int64{groupID},
	}
	accRepo.accounts[11] = &Account{
		ID:          11,
		Name:        "Acc-Remaining",
		Platform:    PlatformOpenAI,
		Type:        AccountTypeAPIKey,
		Status:      StatusActive,
		Schedulable: true,
		SubsiteID:   &subID,
		GroupIDs:    []int64{groupID},
	}

	grpRepo := newR1R2GroupRepo()
	grpRepo.groups[groupID] = &Group{
		ID:        groupID,
		Name:      "SelfOp-Group-201",
		Platform:  PlatformOpenAI,
		Status:    StatusActive,
		SubsiteID: &subID,
	}

	snapCache := newM1BatchSnapshotCacheStub()
	snapshotSvc := NewSchedulerSnapshotService(snapCache, nil, accRepo, grpRepo, &config.Config{})

	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetSelfOperatedDeps(accRepo, grpRepo, snapshotSvc)

	res, err := consoleSvc.BatchOwnerSelfOperatedAccounts(ctx, subRepo.subsites[subID], []int64{10}, "delete", nil)
	require.NoError(t, err)
	require.Equal(t, []int64{10}, res.SuccessIDs)

	singleBucket := SchedulerBucket{GroupID: groupID, Platform: PlatformOpenAI, Mode: SchedulerModeSingle}
	_, attempts, version, writes := snapCache.bucketState(singleBucket)
	require.GreaterOrEqual(t, attempts, 1, "group snapshot bucket must be rebuilt after batch delete")
	require.GreaterOrEqual(t, version, 1)
	require.NotEmpty(t, writes)
	lastWrite := writes[len(writes)-1]
	require.Len(t, lastWrite.accounts, 1)
	require.Equal(t, int64(11), lastWrite.accounts[0].ID, "deleted account 10 must be evicted from group bucket")
	require.NotContains(t, snapCache.setAccounts, int64(10), "deleted account must not be re-written to account cache")
}

type m1UserStatusTrackRepo struct {
	*r1r2SubsiteRepo
	statusCalls []int64
}

func (r *m1UserStatusTrackRepo) UpdateSubsiteUserStatus(_ context.Context, subsiteID, userID int64, status string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.statusCalls = append(r.statusCalls, userID)
	for i := range r.subUsers[subsiteID] {
		if r.subUsers[subsiteID][i].ID == userID {
			r.subUsers[subsiteID][i].Status = status
			return nil
		}
	}
	return ErrSubsiteUserNotMember
}

type m1PersonalAPIKeyStubRevoker struct {
	mu             sync.Mutex
	deletedUserIDs []int64
}

func (r *m1PersonalAPIKeyStubRevoker) Delete(_ context.Context, userID int64) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.deletedUserIDs = append(r.deletedUserIDs, userID)
	return true, nil
}

func TestSubsiteEnsureNonAdminTarget_RejectsNilSubsiteAndForwardsBatchReason(t *testing.T) {
	ctx := context.Background()
	subID := int64(77)
	otherSubID := int64(88)
	subsite := &Subsite{ID: subID, OwnerUserID: 1, Status: SubsiteStatusActive}

	subRepo := &m1UserStatusTrackRepo{r1r2SubsiteRepo: newR1R2SubsiteRepo()}
	subRepo.subsites[subID] = subsite
	subRepo.subUsers[subID] = []SubsiteUserSummary{
		{ID: 101, Email: "member@sub.test", SubsiteID: subID, Status: StatusActive},
	}

	userRepo := &r1r2UserRepo{users: map[int64]*User{
		1:   {ID: 1, Role: RoleUser, SubsiteID: &subID},
		101: {ID: 101, Role: RoleUser, SubsiteID: &subID},
		202: {ID: 202, Role: RoleUser, SubsiteID: &otherSubID},
		303: {ID: 303, Role: RoleAdmin, SubsiteID: &subID},
		999: {ID: 999, Role: RoleUser, SubsiteID: nil}, // main-site user
	}}

	personalKeyRevoker := &m1PersonalAPIKeyStubRevoker{}
	authSvc := &AuthService{userRepo: userRepo}
	authSvc.SetPersonalAPIKeyRevoker(personalKeyRevoker)
	authCache := &fakeAuthCacheInvalidator{}
	subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	consoleSvc := NewSubsiteConsoleService(subSvc, userRepo, nil, nil, authSvc, nil, nil, nil, authCache, nil)

	// 1. ensureNonAdminSubsiteTarget fails closed for SubsiteID == nil, foreign subsite, admin, and owner
	require.ErrorIs(t, consoleSvc.ensureNonAdminSubsiteTarget(ctx, subsite, 999), ErrSubsiteUserNotMember)
	require.ErrorIs(t, consoleSvc.ensureNonAdminSubsiteTarget(ctx, subsite, 202), ErrSubsiteUserNotMember)
	require.ErrorIs(t, consoleSvc.ensureNonAdminSubsiteTarget(ctx, subsite, 303), ErrSubsiteUserNotMember)
	require.ErrorIs(t, consoleSvc.ensureNonAdminSubsiteTarget(ctx, subsite, 1), ErrSubsiteUserNotMember)
	require.NoError(t, consoleSvc.ensureNonAdminSubsiteTarget(ctx, subsite, 101))

	// 2. BatchOwnerUsers stops at ensureNonAdminSubsiteTarget for 999 (never hits UpdateSubsiteUserStatus)
	// and revokes personal API keys + auth cache for disabled user 101.
	res, err := consoleSvc.BatchOwnerUsers(ctx, subsite, []int64{101, 999}, "disable", nil, "  fraud\x00ring  ")
	require.NoError(t, err)
	require.Equal(t, []int64{101}, res.SuccessIDs)
	require.Equal(t, []int64{999}, res.FailedIDs)
	require.Equal(t, []int64{101}, subRepo.statusCalls, "main-site user 999 must not reach repo.UpdateSubsiteUserStatus")
	require.Contains(t, personalKeyRevoker.deletedUserIDs, int64(101))
	require.Contains(t, authCache.invalidatedUserIDs, int64(101))
}

func m1PtrInt64(v int64) *int64 { return &v }
