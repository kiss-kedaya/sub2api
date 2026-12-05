//go:build unit

package service

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/stretchr/testify/require"
)

type stubLiveBalanceDisabledCache struct {
	BillingCache
	frozen map[int64]bool
}

func (c *stubLiveBalanceDisabledCache) GetUserBalanceDisabled(_ context.Context, userID int64) (bool, bool, error) {
	v, ok := c.frozen[userID]
	return v, ok, nil
}

func (c *stubLiveBalanceDisabledCache) SetUserBalanceDisabled(_ context.Context, userID int64, disabled bool, _ time.Duration) error {
	if c.frozen == nil {
		c.frozen = map[int64]bool{}
	}
	c.frozen[userID] = disabled
	return nil
}

func (c *stubLiveBalanceDisabledCache) DeleteUserBalanceDisabled(_ context.Context, userID int64) error {
	delete(c.frozen, userID)
	return nil
}

type stubSubsiteBalanceControlRepo struct {
	SubsiteRepository
	balanceDisabledCalls []struct {
		subsiteID int64
		userID    int64
		disabled  bool
	}
	disableReclaimInputs []SubsiteDisableAndReclaimAtomicInput
	disableReclaimResult *SubsiteDisableAndReclaimResult
	summary              *SubsiteUserSummary
	audits               []string
}

func (r *stubSubsiteBalanceControlRepo) UpdateSubsiteUserBalanceDisabled(_ context.Context, subsiteID, userID int64, disabled bool) error {
	r.balanceDisabledCalls = append(r.balanceDisabledCalls, struct {
		subsiteID int64
		userID    int64
		disabled  bool
	}{subsiteID: subsiteID, userID: userID, disabled: disabled})
	if r.summary != nil && r.summary.ID == userID {
		r.summary.BalanceDisabled = disabled
	}
	return nil
}

func (r *stubSubsiteBalanceControlRepo) DisableSubsiteUserAndReclaimAtomic(_ context.Context, input SubsiteDisableAndReclaimAtomicInput) (*SubsiteDisableAndReclaimResult, error) {
	r.disableReclaimInputs = append(r.disableReclaimInputs, input)
	if r.disableReclaimResult != nil {
		cp := *r.disableReclaimResult
		cp.UserID = input.TargetUserID
		cp.ReclaimMode = input.ReclaimMode
		return &cp, nil
	}
	return &SubsiteDisableAndReclaimResult{
		UserID:      input.TargetUserID,
		Status:      StatusDisabled,
		ReclaimMode: input.ReclaimMode,
	}, nil
}

func (r *stubSubsiteBalanceControlRepo) GetSubsiteUserByID(_ context.Context, _, userID int64) (*SubsiteUserSummary, error) {
	if r.summary != nil && r.summary.ID == userID {
		cp := *r.summary
		return &cp, nil
	}
	return &SubsiteUserSummary{ID: userID, Status: StatusActive}, nil
}

func (r *stubSubsiteBalanceControlRepo) CreateAuditLog(_ context.Context, log *SubsiteAuditLog) error {
	if log != nil {
		r.audits = append(r.audits, log.Action)
	}
	return nil
}

func (r *stubSubsiteBalanceControlRepo) GetSubsiteByOwnerUserID(_ context.Context, _ int64) (*Subsite, error) {
	return nil, ErrSubsiteNotFound
}

func (r *stubSubsiteBalanceControlRepo) ListDistributableGroups(_ context.Context) ([]SubsiteDistributableGroup, error) {
	return nil, nil
}

func (r *stubSubsiteBalanceControlRepo) ListGroupConfigsBySubsiteID(_ context.Context, _ int64) ([]SubsiteGroupConfig, error) {
	return nil, nil
}

func TestBillingCacheService_CheckBillingEligibility_BalanceDisabled(t *testing.T) {
	bcs := &BillingCacheService{cfg: &config.Config{RunMode: config.RunModeStandard}}
	gid := int64(10)
	sid := int64(7)
	mode := "bonus_only"

	user := &User{
		ID:              101,
		Status:          StatusActive,
		Balance:         100,
		BalanceDisabled: true,
		SubsiteID:       &sid,
	}

	t.Run("personal balance group blocked with ErrBalanceDisabled", func(t *testing.T) {
		group := &Group{ID: gid, SubscriptionType: SubscriptionTypeStandard}
		key := &APIKey{ID: 1, UserID: user.ID, GroupID: &gid, User: user, Group: group}
		err := bcs.CheckBillingEligibility(context.Background(), user, key, group, nil, PlatformOpenAI)
		require.ErrorIs(t, err, ErrBalanceDisabled)
	})

	t.Run("self-operated bonus_only group blocked with ErrBalanceDisabled", func(t *testing.T) {
		group := &Group{
			ID:                      gid,
			SubscriptionType:        SubscriptionTypeStandard,
			SubsiteID:               &sid,
			SelfOperatedFundingMode: &mode,
		}
		key := &APIKey{ID: 2, UserID: user.ID, GroupID: &gid, User: user, Group: group}
		err := bcs.CheckBillingEligibility(context.Background(), user, key, group, nil, PlatformOpenAI)
		require.ErrorIs(t, err, ErrBalanceDisabled)
	})

	t.Run("live Redis balance-disabled cache blocks stale pre-wait User snapshot on balance and bonus paths", func(t *testing.T) {
		liveBCS := &BillingCacheService{
			cfg:   &config.Config{RunMode: config.RunModeStandard},
			cache: &stubLiveBalanceDisabledCache{frozen: map[int64]bool{101: true}},
		}
		staleUser := &User{ID: 101, Status: StatusActive, Balance: 100, BalanceDisabled: false, SubsiteID: &sid}
		group := &Group{ID: gid, SubscriptionType: SubscriptionTypeStandard}
		key := &APIKey{ID: 3, UserID: staleUser.ID, GroupID: &gid, User: staleUser, Group: group}
		require.ErrorIs(t, liveBCS.CheckBillingEligibility(context.Background(), staleUser, key, group, nil, PlatformOpenAI), ErrBalanceDisabled)

		bonusGroup := &Group{ID: gid, SubscriptionType: SubscriptionTypeStandard, SubsiteID: &sid, SelfOperatedFundingMode: &mode}
		bonusKey := &APIKey{ID: 4, UserID: staleUser.ID, GroupID: &gid, User: staleUser, Group: bonusGroup}
		require.ErrorIs(t, liveBCS.CheckBillingEligibility(context.Background(), staleUser, bonusKey, bonusGroup, nil, PlatformOpenAI), ErrBalanceDisabled)
	})

	t.Run("failed DB reload after freeze invalidation fails closed with ErrBillingServiceUnavailable", func(t *testing.T) {
		failRepo := &stubFailingBalanceDisabledUserRepo{err: errors.New("db transient error")}
		liveBCS := &BillingCacheService{
			cfg:      &config.Config{RunMode: config.RunModeStandard},
			cache:    &stubLiveBalanceDisabledCache{frozen: map[int64]bool{}},
			userRepo: failRepo,
		}
		staleUser := &User{ID: 101, Status: StatusActive, Balance: 100, BalanceDisabled: false, SubsiteID: &sid}
		group := &Group{ID: gid, SubscriptionType: SubscriptionTypeStandard}
		key := &APIKey{ID: 5, UserID: staleUser.ID, GroupID: &gid, User: staleUser, Group: group}
		require.ErrorIs(t, liveBCS.CheckBillingEligibility(context.Background(), staleUser, key, group, nil, PlatformOpenAI), ErrBillingServiceUnavailable)
	})

	t.Run("SubsiteBonusHeldTotal falls back to local bonusHolds when cache lacks SubsiteBonusInflightCache", func(t *testing.T) {
		localHolds := newSubsiteBonusHoldStore()
		ok, _ := localHolds.Reserve(7, 101, "req-1", 10.0, 4.5, time.Minute)
		require.True(t, ok)
		localBCS := &BillingCacheService{
			cfg:        &config.Config{RunMode: config.RunModeStandard},
			bonusHolds: localHolds,
		}
		held, err := localBCS.SubsiteBonusHeldTotal(context.Background(), 7, 101)
		require.NoError(t, err)
		require.InDelta(t, 4.5, held, 1e-9)
	})
}

type stubFailingBalanceDisabledUserRepo struct {
	UserRepository
	err error
}

func (r *stubFailingBalanceDisabledUserRepo) GetByID(_ context.Context, _ int64) (*User, error) {
	return nil, r.err
}

func TestSubsiteConsoleService_BalanceDisabledAndDisableReclaim(t *testing.T) {
	subID := int64(7)
	subsite := &Subsite{ID: subID, OwnerUserID: 10, Status: SubsiteStatusActive}

	repo := &stubSubsiteBalanceControlRepo{
		summary: &SubsiteUserSummary{ID: 101, SubsiteID: subID, Status: StatusActive},
		disableReclaimResult: &SubsiteDisableAndReclaimResult{
			Status:          StatusDisabled,
			BalanceDeducted: 25,
			BonusDeducted:   5,
			DebtOffset:      5,
			OwnerRefunded:   10,
			ForfeitedAmount: 10,
		},
	}
	subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
	consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	t.Run("UpdateOwnerUserBalanceDisabled toggles flag and writes audit", func(t *testing.T) {
		updated, err := consoleSvc.UpdateOwnerUserBalanceDisabled(context.Background(), subsite, 10, 101, true, "risk freeze", "1.2.3.4")
		require.NoError(t, err)
		require.True(t, updated.BalanceDisabled)
		require.Len(t, repo.balanceDisabledCalls, 1)
		require.True(t, repo.balanceDisabledCalls[0].disabled)
		require.Contains(t, repo.audits, "subsite.user.balance_disabled.update")
	})

	t.Run("DisableOwnerUserAndReclaim requires reason and idempotency key for reclaim modes", func(t *testing.T) {
		_, err := consoleSvc.DisableOwnerUserAndReclaim(context.Background(), subsite, 10, 101, SubsiteDisableAndReclaimInput{
			ReclaimMode: SubsiteDisableReclaimModeOwnerFunded,
			Reason:      "",
		}, "1.2.3.4")
		require.Equal(t, "INVALID_REQUEST", infraerrors.Reason(err))

		_, err = consoleSvc.DisableOwnerUserAndReclaim(context.Background(), subsite, 10, 101, SubsiteDisableAndReclaimInput{
			ReclaimMode:    SubsiteDisableReclaimModeOwnerFunded,
			Reason:         "refund",
			IdempotencyKey: "",
		}, "1.2.3.4")
		require.Equal(t, "INVALID_REQUEST", infraerrors.Reason(err))
	})

	t.Run("DisableOwnerUserAndReclaim executes atomically and records audit", func(t *testing.T) {
		res, err := consoleSvc.DisableOwnerUserAndReclaim(context.Background(), subsite, 10, 101, SubsiteDisableAndReclaimInput{
			ReclaimMode:    SubsiteDisableReclaimModeAllAvailable,
			Reason:         "chargeback",
			IdempotencyKey: "k-reclaim-1",
		}, "1.2.3.4")
		require.NoError(t, err)
		require.Equal(t, StatusDisabled, res.Status)
		require.InDelta(t, 25.0, res.BalanceDeducted, 1e-9)
		require.InDelta(t, 5.0, res.BonusDeducted, 1e-9)
		require.InDelta(t, 10.0, res.OwnerRefunded, 1e-9)
		require.InDelta(t, 10.0, res.ForfeitedAmount, 1e-9)
		require.Contains(t, repo.audits, "subsite.user.disable_and_reclaim")
	})

	t.Run("BatchOwnerUsersWithOptions supports disable_balance, enable_balance, and disable+reclaim", func(t *testing.T) {
		res1, err := consoleSvc.BatchOwnerUsersWithOptions(context.Background(), subsite, []int64{101, 102}, "disable_balance", SubsiteBatchUsersOptions{
			Reason:      "batch freeze",
			ActorUserID: 10,
		})
		require.NoError(t, err)
		require.Equal(t, 2, res1.SuccessCount)

		res2, err := consoleSvc.BatchOwnerUsersWithOptions(context.Background(), subsite, []int64{101, 102}, "disable", SubsiteBatchUsersOptions{
			Reason:         "batch ban reclaim",
			ReclaimMode:    SubsiteDisableReclaimModeAllAvailable,
			IdempotencyKey: "batch-key-1",
			ActorUserID:    10,
		})
		require.NoError(t, err)
		require.Equal(t, 2, res2.SuccessCount)
		require.NotNil(t, res2.ReclaimedBalance)
		require.InDelta(t, 50.0, *res2.ReclaimedBalance, 1e-9)
		require.NotNil(t, res2.OwnerRefunded)
		require.InDelta(t, 20.0, *res2.OwnerRefunded, 1e-9)
		require.NotNil(t, res2.ForfeitedAmount)
		require.InDelta(t, 20.0, *res2.ForfeitedAmount, 1e-9)
	})
}
