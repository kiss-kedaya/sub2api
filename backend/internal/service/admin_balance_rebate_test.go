//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type fullAdminBalanceAffiliateStub struct {
	accrueCalls    []adminBalanceAccrueCall
	reverseCalls   []adminBalanceReverseCall
	reconcileCalls []adminBalanceReconcileCall
	accrueDetail   AffiliateRebateAccrualDetail
	reverseDetail  AffiliateRebateReversalDetail
	reconcileDet   SubsiteOwnerOfflineRebateReversalDetail
	accrueErr      error
	reverseErr     error
	reconcileErr   error
}

type adminBalanceAccrueCall struct {
	userID       int64
	amount       float64
	adjustmentID int64
}

type adminBalanceReverseCall struct {
	userID            int64
	clawbackPrincipal float64
	adjustmentID      int64
}

type adminBalanceReconcileCall struct {
	ownerUserID  int64
	adjustmentID int64
}

func (s *fullAdminBalanceAffiliateStub) AccrueInviteRebate(_ context.Context, _ int64, _ float64) (float64, error) {
	panic("AccrueInviteRebate should not be called when AccrueInviteRebateForAdminBalance is implemented")
}

func (s *fullAdminBalanceAffiliateStub) AccrueInviteRebateForAdminBalance(_ context.Context, inviteeUserID int64, baseAmount float64, adjustmentID int64) (AffiliateRebateAccrualDetail, error) {
	s.accrueCalls = append(s.accrueCalls, adminBalanceAccrueCall{
		userID:       inviteeUserID,
		amount:       baseAmount,
		adjustmentID: adjustmentID,
	})
	return s.accrueDetail, s.accrueErr
}

func (s *fullAdminBalanceAffiliateStub) ReverseInviteRebateForAdminBalance(_ context.Context, inviteeUserID int64, clawbackPrincipal float64, adjustmentID int64) (AffiliateRebateReversalDetail, error) {
	s.reverseCalls = append(s.reverseCalls, adminBalanceReverseCall{
		userID:            inviteeUserID,
		clawbackPrincipal: clawbackPrincipal,
		adjustmentID:      adjustmentID,
	})
	return s.reverseDetail, s.reverseErr
}

func (s *fullAdminBalanceAffiliateStub) ReconcileSubsiteOwnerOfflineRebateForAdminBalance(_ context.Context, ownerUserID int64, adjustmentID int64) (SubsiteOwnerOfflineRebateReversalDetail, error) {
	s.reconcileCalls = append(s.reconcileCalls, adminBalanceReconcileCall{
		ownerUserID:  ownerUserID,
		adjustmentID: adjustmentID,
	})
	return s.reconcileDet, s.reconcileErr
}

type idAssigningRedeemRepoStub struct {
	*redeemRepoStub
	nextID  int64
	created []*RedeemCode
}

func (s *idAssigningRedeemRepoStub) Create(_ context.Context, code *RedeemCode) error {
	s.nextID++
	code.ID = s.nextID
	clone := *code
	s.created = append(s.created, &clone)
	return nil
}

func TestAdminService_UpdateUserBalance_AdminBalanceRebateAndClawbackRouting(t *testing.T) {
	t.Run("add accrues with adjustmentID by default when setting unset", func(t *testing.T) {
		repo := &balanceUserRepoStub{userRepoStub: &userRepoStub{user: &User{ID: 42, Balance: 100}}}
		redeemRepo := &idAssigningRedeemRepoStub{redeemRepoStub: &redeemRepoStub{}, nextID: 500}
		aff := &fullAdminBalanceAffiliateStub{accrueDetail: AffiliateRebateAccrualDetail{TotalAccrued: 15}}
		svc := &adminServiceImpl{
			userRepo:         repo,
			redeemCodeRepo:   redeemRepo,
			settingService:   NewSettingService(&settingRepoStub{values: map[string]string{}}, nil),
			affiliateService: aff,
			entClient:        newAdminServiceAuthIdentityBindingTestClient(t),
		}

		user, err := svc.UpdateUserBalance(context.Background(), 42, 500, "add", "offline transfer")
		require.NoError(t, err)
		require.InDelta(t, 600.0, user.Balance, 1e-9)
		require.Equal(t, []adminBalanceAccrueCall{{userID: 42, amount: 500, adjustmentID: 501}}, aff.accrueCalls)
		require.Empty(t, aff.reverseCalls)
		require.Empty(t, aff.reconcileCalls)
	})

	t.Run("subtract triggers both invitee reversal and owner cash-drop reconciliation even when admin recharge toggle is off", func(t *testing.T) {
		repo := &balanceUserRepoStub{userRepoStub: &userRepoStub{user: &User{ID: 42, Balance: 500}}}
		redeemRepo := &idAssigningRedeemRepoStub{redeemRepoStub: &redeemRepoStub{}, nextID: 600}
		aff := &fullAdminBalanceAffiliateStub{
			reverseDetail: AffiliateRebateReversalDetail{InviterID: 7, TotalReversed: 9},
			reconcileDet:  SubsiteOwnerOfflineRebateReversalDetail{OwnerUserID: 42, TotalReversed: 9},
		}
		svc := &adminServiceImpl{
			userRepo:         repo,
			redeemCodeRepo:   redeemRepo,
			settingService:   adminRechargeSettingService(false),
			affiliateService: aff,
			entClient:        newAdminServiceAuthIdentityBindingTestClient(t),
		}

		user, err := svc.UpdateUserBalance(context.Background(), 42, 300, "subtract", "clawback")
		require.NoError(t, err)
		require.InDelta(t, 200.0, user.Balance, 1e-9)
		require.Empty(t, aff.accrueCalls)
		require.Equal(t, []adminBalanceReverseCall{{userID: 42, clawbackPrincipal: 300, adjustmentID: 601}}, aff.reverseCalls)
		require.Equal(t, []adminBalanceReconcileCall{{ownerUserID: 42, adjustmentID: 601}}, aff.reconcileCalls)
	})

	t.Run("set downward triggers both reversals with exact -balanceDiff", func(t *testing.T) {
		repo := &balanceUserRepoStub{userRepoStub: &userRepoStub{user: &User{ID: 42, Balance: 100}}}
		redeemRepo := &idAssigningRedeemRepoStub{redeemRepoStub: &redeemRepoStub{}, nextID: 700}
		aff := &fullAdminBalanceAffiliateStub{}
		svc := &adminServiceImpl{
			userRepo:         repo,
			redeemCodeRepo:   redeemRepo,
			settingService:   adminRechargeSettingService(true),
			affiliateService: aff,
			entClient:        newAdminServiceAuthIdentityBindingTestClient(t),
		}

		user, err := svc.UpdateUserBalance(context.Background(), 42, 35, "set", "manual reduce")
		require.NoError(t, err)
		require.InDelta(t, 35.0, user.Balance, 1e-9)
		require.Empty(t, aff.accrueCalls)
		require.Equal(t, []adminBalanceReverseCall{{userID: 42, clawbackPrincipal: 65, adjustmentID: 701}}, aff.reverseCalls)
		require.Equal(t, []adminBalanceReconcileCall{{ownerUserID: 42, adjustmentID: 701}}, aff.reconcileCalls)
	})

	t.Run("negative add routes to clawback instead of accrual", func(t *testing.T) {
		repo := &balanceUserRepoStub{userRepoStub: &userRepoStub{user: &User{ID: 42, Balance: 100}}}
		redeemRepo := &idAssigningRedeemRepoStub{redeemRepoStub: &redeemRepoStub{}, nextID: 800}
		aff := &fullAdminBalanceAffiliateStub{}
		svc := &adminServiceImpl{
			userRepo:         repo,
			redeemCodeRepo:   redeemRepo,
			settingService:   adminRechargeSettingService(true),
			affiliateService: aff,
			entClient:        newAdminServiceAuthIdentityBindingTestClient(t),
		}

		user, err := svc.UpdateUserBalance(context.Background(), 42, -25, "add", "negative add")
		require.NoError(t, err)
		require.InDelta(t, 75.0, user.Balance, 1e-9)
		require.Empty(t, aff.accrueCalls)
		require.Equal(t, []adminBalanceReverseCall{{userID: 42, clawbackPrincipal: 25, adjustmentID: 801}}, aff.reverseCalls)
		require.Equal(t, []adminBalanceReconcileCall{{ownerUserID: 42, adjustmentID: 801}}, aff.reconcileCalls)
	})
}

type adminBalanceAffiliateRepoStub struct {
	AffiliateRepository
	summaries    map[int64]*AffiliateSummary
	accrueInputs []AffiliateAdminBalanceAccrualRepoInput
	accrueResult AffiliateSubsiteSplitAccrualResult
	reverseCalls []struct {
		inviteeID    int64
		principal    decimal.Decimal
		adjustmentID int64
	}
	reverseResult AffiliateRebateReversalDetail
	cashDropCalls []struct {
		ownerUserID  int64
		adjustmentID int64
	}
	cashDropResult SubsiteOwnerOfflineRebateReversalDetail
}

func (r *adminBalanceAffiliateRepoStub) EnsureUserAffiliate(_ context.Context, userID int64) (*AffiliateSummary, error) {
	if s, ok := r.summaries[userID]; ok {
		return s, nil
	}
	return nil, ErrAffiliateProfileNotFound
}

func (r *adminBalanceAffiliateRepoStub) AccrueAdminBalanceRebate(_ context.Context, input AffiliateAdminBalanceAccrualRepoInput) (AffiliateSubsiteSplitAccrualResult, error) {
	r.accrueInputs = append(r.accrueInputs, input)
	return r.accrueResult, nil
}

func (r *adminBalanceAffiliateRepoStub) ReverseAdminBalanceRebateDetailed(_ context.Context, inviteeUserID int64, clawbackPrincipal decimal.Decimal, adjustmentID int64) (AffiliateRebateReversalDetail, error) {
	r.reverseCalls = append(r.reverseCalls, struct {
		inviteeID    int64
		principal    decimal.Decimal
		adjustmentID int64
	}{inviteeID: inviteeUserID, principal: clawbackPrincipal, adjustmentID: adjustmentID})
	return r.reverseResult, nil
}

func (r *adminBalanceAffiliateRepoStub) ReverseSubsiteOwnerOfflineRebatesForOwnerCashDrop(_ context.Context, ownerUserID int64, adjustmentID int64) (SubsiteOwnerOfflineRebateReversalDetail, error) {
	r.cashDropCalls = append(r.cashDropCalls, struct {
		ownerUserID  int64
		adjustmentID int64
	}{ownerUserID: ownerUserID, adjustmentID: adjustmentID})
	return r.cashDropResult, nil
}

func TestAffiliateService_AdminBalanceRebateAndClawback_CacheAndGuards(t *testing.T) {
	inviterID := int64(7)
	now := time.Now().UTC()

	t.Run("accrual builds canonical admin_balance:<id> ref and respects toggle", func(t *testing.T) {
		repo := &adminBalanceAffiliateRepoStub{
			summaries: map[int64]*AffiliateSummary{
				7:  {UserID: 7, AffCode: "INVITER07", CreatedAt: now},
				42: {UserID: 42, AffCode: "INVITEE42", InviterID: &inviterID, CreatedAt: now},
			},
			accrueResult: AffiliateSubsiteSplitAccrualResult{
				TotalAccrued:   10.0,
				PlatformAmount: 10.0,
			},
		}
		settings := NewSettingService(&settingRepoStub{values: map[string]string{
			SettingKeyAffiliateEnabled:             "true",
			SettingKeyAffiliateRebateRate:          "10",
			SettingKeyAffiliateRebateFreezeHours:   "72",
			SettingKeyAffiliateRebatePerInviteeCap: "50",
		}}, nil)
		svc := NewAffiliateService(repo, settings, nil, nil)

		detail, err := svc.AccrueInviteRebateForAdminBalance(context.Background(), 42, 100.0, 901)
		require.NoError(t, err)
		require.InDelta(t, 10.0, detail.TotalAccrued, 1e-9)
		require.Len(t, repo.accrueInputs, 1)
		got := repo.accrueInputs[0]
		require.Equal(t, int64(901), got.AdjustmentID)
		require.Equal(t, "admin_balance:901", got.SourceRefID)
		require.Equal(t, int64(7), got.InviterID)
		require.Equal(t, int64(42), got.InviteeUserID)
		require.Equal(t, "100.00000000", got.Principal.StringFixed(8))
		require.Equal(t, "10.00000000", got.PlatformAmount.StringFixed(8))
		require.Equal(t, "0.00000000", got.OwnerExcessAmount.StringFixed(8))
		require.Equal(t, 72, got.FreezeHours)
		require.InDelta(t, 50.0, got.PerInviteeCap, 1e-9)

		// Turning admin recharge toggle off blocks new accruals.
		disabledSettings := NewSettingService(&settingRepoStub{values: map[string]string{
			SettingKeyAffiliateEnabled:              "true",
			SettingKeyAffiliateAdminRechargeEnabled: "false",
			SettingKeyAffiliateRebateRate:           "10",
		}}, nil)
		svcDisabled := NewAffiliateService(repo, disabledSettings, nil, nil)
		disabledDetail, err := svcDisabled.AccrueInviteRebateForAdminBalance(context.Background(), 42, 100.0, 902)
		require.NoError(t, err)
		require.Zero(t, disabledDetail.TotalAccrued)
		require.Len(t, repo.accrueInputs, 1)
	})

	t.Run("reversals run even when affiliate & admin recharge toggles are off and invalidate auth caches", func(t *testing.T) {
		invalidator := &authCacheInvalidatorStub{}
		repo := &adminBalanceAffiliateRepoStub{
			reverseResult: AffiliateRebateReversalDetail{
				InviterID:            7,
				OwnerUserID:          99,
				TotalReversed:        15.0,
				BalanceDeducted:      5.0,
				OwnerBalanceRefunded: 2.0,
				ExtraOwnerBalanceRefunds: []AffiliateOwnerBalanceRefund{
					{OwnerUserID: 100, Amount: 1.0},
				},
			},
			cashDropResult: SubsiteOwnerOfflineRebateReversalDetail{
				OwnerUserID:       88,
				ExcessPrincipal:   300.0,
				ReversedPrincipal: 300.0,
				TotalReversed:     9.0,
				BalanceDeducted:   4.0,
			},
		}
		offSettings := NewSettingService(&settingRepoStub{values: map[string]string{
			SettingKeyAffiliateEnabled:              "false",
			SettingKeyAffiliateAdminRechargeEnabled: "false",
		}}, nil)
		svc := NewAffiliateService(repo, offSettings, invalidator, nil)

		revDetail, err := svc.ReverseInviteRebateForAdminBalance(context.Background(), 42, 100.0, 903)
		require.NoError(t, err)
		require.InDelta(t, 15.0, revDetail.TotalReversed, 1e-9)
		require.Len(t, repo.reverseCalls, 1)
		require.Equal(t, int64(903), repo.reverseCalls[0].adjustmentID)
		require.Equal(t, "100.00000000", repo.reverseCalls[0].principal.StringFixed(8))

		ownerRev, err := svc.ReconcileSubsiteOwnerOfflineRebateForAdminBalance(context.Background(), 88, 904)
		require.NoError(t, err)
		require.InDelta(t, 9.0, ownerRev.TotalReversed, 1e-9)
		require.Len(t, repo.cashDropCalls, 1)
		require.Equal(t, int64(88), repo.cashDropCalls[0].ownerUserID)
		require.Equal(t, int64(904), repo.cashDropCalls[0].adjustmentID)

		// Inviter (7), primary owner (99), extra owner (100), and offline cash-drop owner (88) all invalidated.
		require.Equal(t, []int64{7, 99, 100, 88}, invalidator.userIDs)
	})
}
