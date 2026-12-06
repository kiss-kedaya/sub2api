//go:build unit

package service

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type spreadRetryStubRepo struct {
	SubsiteRepository
	mu              sync.Mutex
	subsites        map[int64]*Subsite
	userSubsiteIDs  map[int64]*int64
	failRemaining   int
	failErr         error
	insertedOnOK    bool
	idempotentByRef bool
	refunded        bool
	creditedRefs    map[string]struct{}
	creditAttempts  int
	creditHook      func(ctx context.Context, attempt int, input SubsiteCommissionCreditInput) (bool, error, bool)
	events          []string
	hourlyDeltas    []SubsiteUsageDeltaInput
	dailyDeltas     []SubsiteUsageDeltaInput
	rollupsFinished chan struct{}
}

func (r *spreadRetryStubRepo) GetSubsiteByID(_ context.Context, id int64) (*Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	sub, ok := r.subsites[id]
	if !ok {
		return nil, ErrSubsiteNotFound
	}
	cp := *sub
	return &cp, nil
}

func (r *spreadRetryStubRepo) GetUserSubsiteID(_ context.Context, userID int64) (*int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.userSubsiteIDs != nil {
		if sid, ok := r.userSubsiteIDs[userID]; ok && sid != nil {
			v := *sid
			return &v, nil
		}
	}
	return nil, nil
}

func (r *spreadRetryStubRepo) ListGroupConfigsBySubsiteID(_ context.Context, _ int64) ([]SubsiteGroupConfig, error) {
	return nil, nil
}

func (r *spreadRetryStubRepo) ListUserGroupRatesBySubsiteID(_ context.Context, _ int64) ([]SubsiteUserGroupRate, error) {
	return nil, nil
}

func (r *spreadRetryStubRepo) ListDistributableGroups(_ context.Context) ([]SubsiteDistributableGroup, error) {
	return nil, nil
}

func (r *spreadRetryStubRepo) CreditFrozenCommissionAtomic(ctx context.Context, input SubsiteCommissionCreditInput) (bool, error) {
	r.mu.Lock()
	r.creditAttempts++
	attempt := r.creditAttempts
	r.events = append(r.events, "credit_attempt")
	hook := r.creditHook
	r.mu.Unlock()

	if hook != nil {
		inserted, err, handled := hook(ctx, attempt, input)
		if handled {
			r.mu.Lock()
			if err == nil {
				r.events = append(r.events, "credit_ok")
			}
			r.mu.Unlock()
			return inserted, err
		}
	}

	r.mu.Lock()
	defer r.mu.Unlock()
	if r.failRemaining > 0 {
		r.failRemaining--
		return false, r.failErr
	}
	if sub, ok := r.subsites[input.SubsiteID]; ok && sub != nil && sub.Status != SubsiteStatusActive {
		return false, nil
	}
	if r.refunded {
		return false, nil
	}
	if r.idempotentByRef {
		key := input.SourceType + ":" + input.SourceRefID
		if r.creditedRefs == nil {
			r.creditedRefs = make(map[string]struct{})
		}
		if _, exists := r.creditedRefs[key]; exists {
			r.events = append(r.events, "credit_dup")
			return false, nil
		}
		r.creditedRefs[key] = struct{}{}
	}
	r.events = append(r.events, "credit_ok")
	return r.insertedOnOK, nil
}

func (r *spreadRetryStubRepo) UpsertUsageHourlyDelta(_ context.Context, input SubsiteUsageDeltaInput) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, "hourly_rollup")
	r.hourlyDeltas = append(r.hourlyDeltas, input)
	return nil
}

func (r *spreadRetryStubRepo) UpsertUsageDailyDelta(_ context.Context, input SubsiteUsageDeltaInput) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.events = append(r.events, "daily_rollup")
	r.dailyDeltas = append(r.dailyDeltas, input)
	if r.rollupsFinished != nil {
		select {
		case r.rollupsFinished <- struct{}{}:
		default:
		}
	}
	return nil
}

type spreadRetryUsageBillingRepo struct {
	UsageBillingRepository
	mu      sync.Mutex
	applied map[string]bool
}

func (r *spreadRetryUsageBillingRepo) Apply(_ context.Context, cmd *UsageBillingCommand) (*UsageBillingApplyResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.applied == nil {
		r.applied = make(map[string]bool)
	}
	if r.applied[cmd.RequestID] {
		return &UsageBillingApplyResult{Applied: false}, nil
	}
	r.applied[cmd.RequestID] = true
	return &UsageBillingApplyResult{Applied: true}, nil
}

type spreadRetryMediaJobsRepo struct {
	MediaBillingJobRepository
	mu        sync.Mutex
	billed    map[string]bool
	completed map[string]int
}

func (r *spreadRetryMediaJobsRepo) ApplyMediaBillingJob(_ context.Context, jobID string) (*UsageBillingApplyResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.billed == nil {
		r.billed = make(map[string]bool)
	}
	if r.billed[jobID] {
		return &UsageBillingApplyResult{Applied: false}, nil
	}
	r.billed[jobID] = true
	return &UsageBillingApplyResult{Applied: true}, nil
}

func (r *spreadRetryMediaJobsRepo) CompleteMediaBillingJob(_ context.Context, jobID string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.completed == nil {
		r.completed = make(map[string]int)
	}
	r.completed[jobID]++
	return nil
}

type spreadRetryCachedContentRepo struct {
	GeminiCachedContentRepository
	mu        sync.Mutex
	completed int
}

func (r *spreadRetryCachedContentRepo) CommitChargedMutation(context.Context, int64, string, time.Time, *MediaBillingIntent) error {
	return nil
}

func (r *spreadRetryCachedContentRepo) CompleteCharge(context.Context, int64, string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.completed++
	return nil
}

func (r *spreadRetryCachedContentRepo) ListPendingCharges(context.Context, int) ([]*GeminiCachedContent, error) {
	return nil, nil
}

type spreadRetryUsageLogRepo struct {
	UsageLogRepository
	mu      sync.Mutex
	created int
}

func (r *spreadRetryUsageLogRepo) Create(_ context.Context, _ *UsageLog) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.created++
	return true, nil
}

func TestSettleConsumptionSpread_RetriesTransientFailuresAndPreservesRollupOrdering(t *testing.T) {
	subID := int64(7)
	gid := int64(10)
	baseInput := SubsiteSpreadSettlementInput{
		User:                 &User{ID: 101, SubsiteID: &subID},
		UserID:               101,
		GroupID:              &gid,
		SourceType:           SubsiteLedgerSourceUsage,
		SourceRefID:          "req-retry-1",
		BaseCostUSD:          1.0,
		BilledAmountUSD:      2.0,
		Tokens:               500,
		OccurredAt:           time.Date(2026, 12, 5, 9, 59, 59, 0, time.UTC),
		HasFrozenRates:       true,
		AppliedEffectiveRate: 2.0,
		AppliedFloorRate:     1.0,
		SpreadEligible:       true,
	}

	t.Run("transient credit errors retry synchronously and write rollups only after credit succeeds", func(t *testing.T) {
		repo := &spreadRetryStubRepo{
			subsites: map[int64]*Subsite{
				subID: {ID: subID, OwnerUserID: 1, Status: SubsiteStatusActive, CommissionFreezeDays: 7},
			},
			failRemaining: 2,
			failErr:       context.DeadlineExceeded,
			insertedOnOK:  true,
		}
		svc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
		svc.spreadCreditRetryWait = time.Millisecond

		err := svc.SettleConsumptionSpread(context.Background(), baseInput)
		require.NoError(t, err)
		require.Equal(t, 3, repo.creditAttempts)
		require.Len(t, repo.hourlyDeltas, 1)
		require.Len(t, repo.dailyDeltas, 1)
		require.Equal(t, []string{
			"credit_attempt",
			"credit_attempt",
			"credit_attempt",
			"credit_ok",
			"hourly_rollup",
			"daily_rollup",
		}, repo.events)
	})

	t.Run("exhausted credit retries return error and skip usage rollups", func(t *testing.T) {
		wantErr := errors.New("db lock timeout")
		repo := &spreadRetryStubRepo{
			subsites: map[int64]*Subsite{
				subID: {ID: subID, OwnerUserID: 1, Status: SubsiteStatusActive, CommissionFreezeDays: 7},
			},
			failRemaining: 10,
			failErr:       wantErr,
			insertedOnOK:  true,
		}
		svc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
		svc.spreadCreditRetryWait = time.Millisecond

		err := svc.SettleConsumptionSpread(context.Background(), baseInput)
		require.ErrorIs(t, err, wantErr)
		require.Equal(t, subsiteSpreadCreditMaxAttempts, repo.creditAttempts)
		require.Empty(t, repo.hourlyDeltas, "rollups must not be written when spread credit fails")
		require.Empty(t, repo.dailyDeltas, "rollups must not be written when spread credit fails")
	})

	t.Run("async retry worker recovers spread credit and writes rollups strictly after credit succeeds", func(t *testing.T) {
		wantErr := errors.New("temporary db outage")
		repo := &spreadRetryStubRepo{
			subsites: map[int64]*Subsite{
				subID: {ID: subID, OwnerUserID: 1, Status: SubsiteStatusActive, CommissionFreezeDays: 7},
			},
			failRemaining:   subsiteSpreadCreditMaxAttempts + 1, // fails all 3 sync attempts + 1st async attempt, succeeds on 2nd async attempt
			failErr:         wantErr,
			insertedOnOK:    true,
			rollupsFinished: make(chan struct{}, 1),
		}
		svc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
		svc.spreadCreditRetryWait = 2 * time.Millisecond
		svc.StartInvalidationSubscriber()
		t.Cleanup(svc.Stop)

		err := svc.SettleConsumptionSpread(context.Background(), baseInput)
		require.ErrorIs(t, err, wantErr)

		select {
		case <-repo.rollupsFinished:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for async spread retry worker to credit and write rollups")
		}

		repo.mu.Lock()
		defer repo.mu.Unlock()
		require.Equal(t, subsiteSpreadCreditMaxAttempts+2, repo.creditAttempts)
		require.Len(t, repo.hourlyDeltas, 1)
		require.Len(t, repo.dailyDeltas, 1)
		require.Equal(t, "credit_ok", repo.events[len(repo.events)-3])
		require.Equal(t, "hourly_rollup", repo.events[len(repo.events)-2])
		require.Equal(t, "daily_rollup", repo.events[len(repo.events)-1])
	})

	t.Run("idempotent duplicate credit (inserted=false) returns nil without double-writing rollups", func(t *testing.T) {
		repo := &spreadRetryStubRepo{
			subsites: map[int64]*Subsite{
				subID: {ID: subID, OwnerUserID: 1, Status: SubsiteStatusActive, CommissionFreezeDays: 7},
			},
			failRemaining: 1,
			failErr:       errors.New("retryable network reset"),
			insertedOnOK:  false,
		}
		svc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
		svc.spreadCreditRetryWait = time.Millisecond

		err := svc.SettleConsumptionSpread(context.Background(), baseInput)
		require.NoError(t, err)
		require.Equal(t, 2, repo.creditAttempts)
		require.Empty(t, repo.hourlyDeltas)
		require.Empty(t, repo.dailyDeltas)
	})

	t.Run("late async retry after refund reversal does not credit or write usage rollups", func(t *testing.T) {
		wantErr := errors.New("db hiccup")
		retrySeen := make(chan struct{}, 1)
		repo := &spreadRetryStubRepo{
			subsites: map[int64]*Subsite{
				subID: {ID: subID, OwnerUserID: 1, Status: SubsiteStatusActive, CommissionFreezeDays: 7},
			},
			failRemaining: subsiteSpreadCreditMaxAttempts,
			failErr:       wantErr,
			insertedOnOK:  true,
		}
		repo.creditHook = func(_ context.Context, attempt int, _ SubsiteCommissionCreditInput) (bool, error, bool) {
			if attempt > subsiteSpreadCreditMaxAttempts {
				// Simulate refund reversal having already completed before the async retry runs.
				repo.mu.Lock()
				repo.refunded = true
				repo.mu.Unlock()
				select {
				case retrySeen <- struct{}{}:
				default:
				}
			}
			return false, nil, false
		}
		svc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
		svc.spreadCreditRetryWait = 2 * time.Millisecond
		svc.StartInvalidationSubscriber()
		t.Cleanup(svc.Stop)

		err := svc.SettleConsumptionSpread(context.Background(), baseInput)
		require.ErrorIs(t, err, wantErr)

		select {
		case <-retrySeen:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for async spread retry attempt")
		}
		// Give the worker a brief moment to complete post-attempt handling before stopping.
		svc.Stop()

		repo.mu.Lock()
		defer repo.mu.Unlock()
		require.Equal(t, subsiteSpreadCreditMaxAttempts+1, repo.creditAttempts)
		require.Empty(t, repo.hourlyDeltas, "late retry after refund reversal must not write hourly rollups")
		require.Empty(t, repo.dailyDeltas, "late retry after refund reversal must not write daily rollups")
	})

	t.Run("async retry worker drops closed subsite without crediting or writing rollups", func(t *testing.T) {
		wantErr := errors.New("temporary timeout")
		repo := &spreadRetryStubRepo{
			subsites: map[int64]*Subsite{
				subID: {ID: subID, OwnerUserID: 1, Status: SubsiteStatusActive, CommissionFreezeDays: 7},
			},
			failRemaining: subsiteSpreadCreditMaxAttempts,
			failErr:       wantErr,
			insertedOnOK:  true,
		}
		svc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
		svc.spreadCreditRetryWait = 15 * time.Millisecond
		svc.StartInvalidationSubscriber()
		t.Cleanup(svc.Stop)

		err := svc.SettleConsumptionSpread(context.Background(), baseInput)
		require.ErrorIs(t, err, wantErr)

		// Close the subsite and flush cache before the async retry fires.
		repo.mu.Lock()
		repo.subsites[subID].Status = SubsiteStatusClosed
		repo.mu.Unlock()
		svc.InvalidateLocalCaches()

		// Wait long enough for the 15ms retry slot to pass, then stop cleanly.
		time.Sleep(60 * time.Millisecond)
		svc.Stop()

		repo.mu.Lock()
		defer repo.mu.Unlock()
		require.Equal(t, subsiteSpreadCreditMaxAttempts, repo.creditAttempts, "closed subsite must be skipped without crediting")
		require.Empty(t, repo.hourlyDeltas)
		require.Empty(t, repo.dailyDeltas)
	})

	t.Run("async retry worker still records both usage rollups if stopped immediately after credit commits", func(t *testing.T) {
		wantErr := errors.New("transient error")
		creditCommitted := make(chan struct{}, 1)
		repo := &spreadRetryStubRepo{
			subsites: map[int64]*Subsite{
				subID: {ID: subID, OwnerUserID: 1, Status: SubsiteStatusActive, CommissionFreezeDays: 7},
			},
			failRemaining:   subsiteSpreadCreditMaxAttempts,
			failErr:         wantErr,
			insertedOnOK:    true,
			rollupsFinished: make(chan struct{}, 1),
		}
		svc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
		svc.spreadCreditRetryWait = 2 * time.Millisecond
		repo.creditHook = func(_ context.Context, attempt int, _ SubsiteCommissionCreditInput) (bool, error, bool) {
			if attempt > subsiteSpreadCreditMaxAttempts {
				// Cancel worker ctx right as the credit commits with inserted=true.
				svc.spreadRetryMu.Lock()
				cancel := svc.spreadRetryCancel
				svc.spreadRetryMu.Unlock()
				if cancel != nil {
					cancel()
				}
				select {
				case creditCommitted <- struct{}{}:
				default:
				}
				return true, nil, true
			}
			return false, nil, false
		}
		svc.StartInvalidationSubscriber()
		t.Cleanup(svc.Stop)

		err := svc.SettleConsumptionSpread(context.Background(), baseInput)
		require.ErrorIs(t, err, wantErr)

		select {
		case <-creditCommitted:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for async credit commit")
		}
		select {
		case <-repo.rollupsFinished:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for detached rollup writes after worker ctx cancellation")
		}
		svc.Stop()

		repo.mu.Lock()
		defer repo.mu.Unlock()
		require.Len(t, repo.hourlyDeltas, 1)
		require.Len(t, repo.dailyDeltas, 1)
	})

	t.Run("bounded sync retry budget stops early and queues remaining credit to async worker", func(t *testing.T) {
		repo := &spreadRetryStubRepo{
			subsites: map[int64]*Subsite{
				subID: {ID: subID, OwnerUserID: 1, Status: SubsiteStatusActive, CommissionFreezeDays: 7},
			},
			insertedOnOK:    true,
			rollupsFinished: make(chan struct{}, 1),
		}
		repo.creditHook = func(ctx context.Context, attempt int, _ SubsiteCommissionCreditInput) (bool, error, bool) {
			if attempt == 1 {
				<-ctx.Done()
				return false, ctx.Err(), true
			}
			return true, nil, true
		}
		svc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
		svc.spreadCreditSyncBudget = 30 * time.Millisecond
		svc.spreadCreditRetryWait = 5 * time.Millisecond
		svc.StartInvalidationSubscriber()
		t.Cleanup(svc.Stop)

		started := time.Now()
		err := svc.SettleConsumptionSpread(context.Background(), baseInput)
		elapsed := time.Since(started)

		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Less(t, elapsed, 250*time.Millisecond, "sync retry budget must bound caller latency")

		select {
		case <-repo.rollupsFinished:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for async worker to recover budget-expired credit")
		}
		repo.mu.Lock()
		defer repo.mu.Unlock()
		require.Equal(t, 2, repo.creditAttempts, "1 timed-out sync attempt + 1 async recovery attempt")
		require.Len(t, repo.hourlyDeltas, 1)
		require.Len(t, repo.dailyDeltas, 1)
	})
}

func TestApplyCachedContentCharge_RetriesFailedSubsiteSpreadAfterAppliedFalse(t *testing.T) {
	ctx := context.Background()
	subID := int64(7)
	gid := int64(10)
	spreadFailErr := errors.New("temporary spread db lock timeout")

	subRepo := &spreadRetryStubRepo{
		subsites: map[int64]*Subsite{
			subID: {ID: subID, OwnerUserID: 1, Status: SubsiteStatusActive, CommissionFreezeDays: 7},
		},
		userSubsiteIDs:  map[int64]*int64{101: &subID},
		failRemaining:   subsiteSpreadCreditMaxAttempts, // Attempt 1 fails all sync retries
		failErr:         spreadFailErr,
		insertedOnOK:    true,
		idempotentByRef: true,
	}
	subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	subSvc.spreadCreditRetryWait = time.Millisecond

	usageBillingRepo := &spreadRetryUsageBillingRepo{}
	usageLogRepo := &spreadRetryUsageLogRepo{}
	gw := &GatewayService{
		usageBillingRepo: usageBillingRepo,
		usageLogRepo:     usageLogRepo,
		subsiteService:   subSvc,
	}
	ccRepo := &spreadRetryCachedContentRepo{}
	ccSvc := &GeminiCachedContentService{
		repo:           ccRepo,
		billingGateway: gw,
	}

	reqID := GeminiCachedContentUsageRequestIDPrefix + "retry-spread-1"
	intent := &MediaBillingIntent{
		Command: UsageBillingCommand{
			RequestID:   reqID,
			UserID:      101,
			APIKeyID:    1,
			AccountID:   1,
			BalanceCost: 2.0,
		},
		Usage: UsageLog{
			RequestID:  reqID,
			UserID:     101,
			APIKeyID:   1,
			AccountID:  1,
			GroupID:    &gid,
			TotalCost:  1.0,
			ActualCost: 2.0,
			CreatedAt:  time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC),
		},
		SubsiteHasFrozenRates: true,
		SubsiteEffectiveRate:  2.0,
		SubsiteFloorRate:      1.0,
		SubsiteSpreadEligible: true,
	}
	record := &GeminiCachedContent{
		ID:           501,
		UserID:       101,
		APIKeyID:     1,
		AccountID:    1,
		ChargeIntent: intent,
	}

	// Attempt 1: Apply returns Applied=true, spread credit fails -> SettleCharge returns error and does NOT call CompleteCharge.
	err := ccSvc.SettleCharge(ctx, record)
	require.ErrorIs(t, err, spreadFailErr)
	require.Equal(t, 0, ccRepo.completed, "CompleteCharge must not run when spread credit fails")
	require.Empty(t, subRepo.hourlyDeltas)

	// Attempt 2: Apply returns Applied=false (already billed), SettleCharge MUST still invoke SettleConsumptionSpread idempotently before CompleteCharge.
	err = ccSvc.SettleCharge(ctx, record)
	require.NoError(t, err)
	require.Equal(t, 1, ccRepo.completed, "CompleteCharge must run once spread credit succeeds on retry")
	require.Len(t, subRepo.creditedRefs, 1)
	require.Len(t, subRepo.hourlyDeltas, 1)
	require.Len(t, subRepo.dailyDeltas, 1)

	// Attempt 3: Replaying an already-settled charge is idempotent (no double credit, no double rollup).
	require.NoError(t, gw.ApplyCachedContentCharge(ctx, intent))
	require.Len(t, subRepo.creditedRefs, 1)
	require.Len(t, subRepo.hourlyDeltas, 1)
	require.Len(t, subRepo.dailyDeltas, 1)
}

func TestSettleMediaBillingJob_RetriesFailedSubsiteSpreadAfterAppliedFalse(t *testing.T) {
	ctx := context.Background()
	subID := int64(7)
	gid := int64(10)
	spreadFailErr := errors.New("temporary spread db lock timeout")

	subRepo := &spreadRetryStubRepo{
		subsites: map[int64]*Subsite{
			subID: {ID: subID, OwnerUserID: 1, Status: SubsiteStatusActive, CommissionFreezeDays: 7},
		},
		userSubsiteIDs:  map[int64]*int64{101: &subID},
		failRemaining:   subsiteSpreadCreditMaxAttempts * 2, // Attempt 1 and Attempt 2 both fail; Attempt 3 succeeds
		failErr:         spreadFailErr,
		insertedOnOK:    true,
		idempotentByRef: true,
	}
	subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	subSvc.spreadCreditRetryWait = time.Millisecond

	mediaJobsRepo := &spreadRetryMediaJobsRepo{}
	usageLogRepo := &spreadRetryUsageLogRepo{}
	openaiSvc := &OpenAIGatewayService{
		mediaBillingJobs: mediaJobsRepo,
		usageLogRepo:     usageLogRepo,
		subsiteService:   subSvc,
	}

	job := &MediaBillingJob{
		ID:      "media-retry-spread-1",
		Kind:    MediaBillingKindImage,
		UserID:  101,
		GroupID: gid,
		Intent: &MediaBillingIntent{
			Command: UsageBillingCommand{
				RequestID:   "req-media-retry-spread-1",
				UserID:      101,
				APIKeyID:    1,
				AccountID:   1,
				BalanceCost: 2.0,
			},
			Usage: UsageLog{
				RequestID:  "req-media-retry-spread-1",
				UserID:     101,
				APIKeyID:   1,
				AccountID:  1,
				GroupID:    &gid,
				TotalCost:  1.0,
				ActualCost: 2.0,
				CreatedAt:  time.Date(2026, 12, 5, 10, 0, 0, 0, time.UTC),
			},
			SubsiteHasFrozenRates: true,
			SubsiteEffectiveRate:  2.0,
			SubsiteFloorRate:      1.0,
			SubsiteSpreadEligible: true,
		},
	}

	// Attempt 1: ApplyMediaBillingJob returns Applied=true, spread fails -> job NOT completed.
	err := openaiSvc.settleMediaBillingJob(ctx, job, nil)
	require.ErrorIs(t, err, spreadFailErr)
	require.Zero(t, mediaJobsRepo.completed[job.ID])
	require.Empty(t, subRepo.hourlyDeltas)

	// Attempt 2: ApplyMediaBillingJob returns Applied=false (already billed), spread STILL fails -> returns error and does NOT complete job.
	err = openaiSvc.settleMediaBillingJob(ctx, job, nil)
	require.ErrorIs(t, err, spreadFailErr)
	require.Zero(t, mediaJobsRepo.completed[job.ID], "job must remain incomplete while retried spread credit still fails")
	require.Empty(t, subRepo.hourlyDeltas)

	// Attempt 3: ApplyMediaBillingJob returns Applied=false, spread succeeds -> credits once, writes rollups once, and completes job.
	err = openaiSvc.settleMediaBillingJob(ctx, job, nil)
	require.NoError(t, err)
	require.Equal(t, 1, mediaJobsRepo.completed[job.ID])
	require.Len(t, subRepo.creditedRefs, 1)
	require.Len(t, subRepo.hourlyDeltas, 1)
	require.Len(t, subRepo.dailyDeltas, 1)
}
