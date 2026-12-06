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
	failRemaining   int
	failErr         error
	insertedOnOK    bool
	creditAttempts  int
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

func (r *spreadRetryStubRepo) ListGroupConfigsBySubsiteID(_ context.Context, _ int64) ([]SubsiteGroupConfig, error) {
	return nil, nil
}

func (r *spreadRetryStubRepo) ListUserGroupRatesBySubsiteID(_ context.Context, _ int64) ([]SubsiteUserGroupRate, error) {
	return nil, nil
}

func (r *spreadRetryStubRepo) ListDistributableGroups(_ context.Context) ([]SubsiteDistributableGroup, error) {
	return nil, nil
}

func (r *spreadRetryStubRepo) CreditFrozenCommissionAtomic(_ context.Context, _ SubsiteCommissionCreditInput) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.creditAttempts++
	r.events = append(r.events, "credit_attempt")
	if r.failRemaining > 0 {
		r.failRemaining--
		return false, r.failErr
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
}
