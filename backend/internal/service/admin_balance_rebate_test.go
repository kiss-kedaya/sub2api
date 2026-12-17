//go:build unit

package service

import (
	"context"
	"errors"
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
	accrueCtxErr   error
	reverseCtxErr  error
	reconcileCtxEr error
	onReconcile    func()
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

func (s *fullAdminBalanceAffiliateStub) AccrueInviteRebateForAdminBalance(ctx context.Context, inviteeUserID int64, baseAmount float64, adjustmentID int64) (AffiliateRebateAccrualDetail, error) {
	s.accrueCtxErr = ctx.Err()
	s.accrueCalls = append(s.accrueCalls, adminBalanceAccrueCall{
		userID:       inviteeUserID,
		amount:       baseAmount,
		adjustmentID: adjustmentID,
	})
	return s.accrueDetail, s.accrueErr
}

func (s *fullAdminBalanceAffiliateStub) ReverseInviteRebateForAdminBalance(ctx context.Context, inviteeUserID int64, clawbackPrincipal float64, adjustmentID int64) (AffiliateRebateReversalDetail, error) {
	s.reverseCtxErr = ctx.Err()
	s.reverseCalls = append(s.reverseCalls, adminBalanceReverseCall{
		userID:            inviteeUserID,
		clawbackPrincipal: clawbackPrincipal,
		adjustmentID:      adjustmentID,
	})
	return s.reverseDetail, s.reverseErr
}

func (s *fullAdminBalanceAffiliateStub) ReconcileSubsiteOwnerOfflineRebateForAdminBalance(ctx context.Context, ownerUserID int64, adjustmentID int64) (SubsiteOwnerOfflineRebateReversalDetail, error) {
	s.reconcileCtxEr = ctx.Err()
	s.reconcileCalls = append(s.reconcileCalls, adminBalanceReconcileCall{
		ownerUserID:  ownerUserID,
		adjustmentID: adjustmentID,
	})
	if s.onReconcile != nil {
		s.onReconcile()
	}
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

// debtSimulatingBalanceUserRepoStub simulates debt paydown reducing the actual
// net balance credited (balanceDiff < requested add amount).
type debtSimulatingBalanceUserRepoStub struct {
	*userRepoStub
	debt float64
}

func (s *debtSimulatingBalanceUserRepoStub) AdjustBalance(_ context.Context, _ int64, delta float64) (BalanceChange, error) {
	oldBal := s.user.Balance
	effective := delta
	if delta > 0 && s.debt > 0 {
		applied := s.debt
		if delta < applied {
			applied = delta
		}
		s.debt -= applied
		effective = delta - applied
	}
	nextBal := oldBal + effective
	if nextBal < 0 {
		return BalanceChange{Old: oldBal, New: nextBal}, ErrBalanceNegative
	}
	s.user.Balance = nextBal
	return BalanceChange{Old: oldBal, New: nextBal}, nil
}

func (s *debtSimulatingBalanceUserRepoStub) SetBalance(_ context.Context, _ int64, value float64) (BalanceChange, error) {
	oldBal := s.user.Balance
	if value < 0 {
		return BalanceChange{Old: oldBal, New: value}, ErrBalanceNegative
	}
	s.user.Balance = value
	return BalanceChange{Old: oldBal, New: value}, nil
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

	t.Run("Critical #1: set upward accrues on exact balanceDiff with adjustmentID", func(t *testing.T) {
		repo := &balanceUserRepoStub{userRepoStub: &userRepoStub{user: &User{ID: 42, Balance: 100}}}
		redeemRepo := &idAssigningRedeemRepoStub{redeemRepoStub: &redeemRepoStub{}, nextID: 550}
		aff := &fullAdminBalanceAffiliateStub{accrueDetail: AffiliateRebateAccrualDetail{TotalAccrued: 6}}
		svc := &adminServiceImpl{
			userRepo:         repo,
			redeemCodeRepo:   redeemRepo,
			settingService:   adminRechargeSettingService(true),
			affiliateService: aff,
			entClient:        newAdminServiceAuthIdentityBindingTestClient(t),
		}

		user, err := svc.UpdateUserBalance(context.Background(), 42, 160, "set", "set balance upward")
		require.NoError(t, err)
		require.InDelta(t, 160.0, user.Balance, 1e-9)
		require.Equal(t, []adminBalanceAccrueCall{{userID: 42, amount: 60, adjustmentID: 551}}, aff.accrueCalls)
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

	t.Run("Minor #6: Path 2 Tier-4 owner balance deduction refreshes returned user.Balance", func(t *testing.T) {
		repo := &balanceUserRepoStub{userRepoStub: &userRepoStub{user: &User{ID: 42, Balance: 500}}}
		redeemRepo := &idAssigningRedeemRepoStub{redeemRepoStub: &redeemRepoStub{}, nextID: 620}
		aff := &fullAdminBalanceAffiliateStub{
			reconcileDet: SubsiteOwnerOfflineRebateReversalDetail{
				OwnerUserID:     42,
				TotalReversed:   16,
				QuotaDeducted:   2,
				BalanceDeducted: 14,
			},
			onReconcile: func() {
				// Simulate Tier-4 SQL UPDATE users SET balance = balance - 14
				repo.user.Balance -= 14
			},
		}
		svc := &adminServiceImpl{
			userRepo:         repo,
			redeemCodeRepo:   redeemRepo,
			settingService:   adminRechargeSettingService(true),
			affiliateService: aff,
			entClient:        newAdminServiceAuthIdentityBindingTestClient(t),
		}

		user, err := svc.UpdateUserBalance(context.Background(), 42, 300, "subtract", "clawback owner")
		require.NoError(t, err)
		// 500 - 300 (admin subtract) - 14 (Tier-4 offline rebate clawback) = 186
		require.InDelta(t, 186.0, user.Balance, 1e-9)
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

	t.Run("Major #4: 100% debt paydown (balanceDiff==0) accrues nothing and partial debt paydown accrues only on net balanceDiff", func(t *testing.T) {
		// 1) 100% debt paydown: user has $100 debt, add $100 -> balanceDiff == 0 -> NO accrual, NO orphan adjustment.
		fullDebtRepo := &debtSimulatingBalanceUserRepoStub{
			userRepoStub: &userRepoStub{user: &User{ID: 42, Balance: 0}},
			debt:         100,
		}
		redeemRepo := &idAssigningRedeemRepoStub{redeemRepoStub: &redeemRepoStub{}, nextID: 810}
		aff := &fullAdminBalanceAffiliateStub{}
		svc := &adminServiceImpl{
			userRepo:         fullDebtRepo,
			redeemCodeRepo:   redeemRepo,
			settingService:   adminRechargeSettingService(true),
			affiliateService: aff,
			entClient:        newAdminServiceAuthIdentityBindingTestClient(t),
		}

		user, err := svc.UpdateUserBalance(context.Background(), 42, 100, "add", "repay debt")
		require.NoError(t, err)
		require.Zero(t, user.Balance)
		require.Empty(t, redeemRepo.created)
		require.Empty(t, aff.accrueCalls)

		// 2) Partial debt paydown: user has $30 debt, add $100 -> balanceDiff == 70 -> accrues ONLY on 70 with adjustmentID.
		partDebtRepo := &debtSimulatingBalanceUserRepoStub{
			userRepoStub: &userRepoStub{user: &User{ID: 42, Balance: 0}},
			debt:         30,
		}
		svc.userRepo = partDebtRepo
		user, err = svc.UpdateUserBalance(context.Background(), 42, 100, "add", "partial debt + topup")
		require.NoError(t, err)
		require.InDelta(t, 70.0, user.Balance, 1e-9)
		require.Len(t, redeemRepo.created, 1)
		require.Equal(t, []adminBalanceAccrueCall{{userID: 42, amount: 70, adjustmentID: 811}}, aff.accrueCalls)
	})

	t.Run("Major #3: post-commit hooks use detached money context and write *_FAILED audit logs on DB error", func(t *testing.T) {
		client := newAdminServiceAuthIdentityBindingTestClient(t)
		_, err := client.ExecContext(context.Background(), `
			CREATE TABLE IF NOT EXISTS payment_audit_logs (
				id INTEGER PRIMARY KEY AUTOINCREMENT,
				order_id TEXT NOT NULL,
				action TEXT NOT NULL,
				detail TEXT NOT NULL DEFAULT '',
				operator TEXT NOT NULL DEFAULT 'system',
				created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
			);
			CREATE UNIQUE INDEX IF NOT EXISTS idx_payment_audit_logs_order_action_uniq ON payment_audit_logs(order_id, action);
		`)
		require.NoError(t, err)

		// Test accrual failure audit + detached ctx even when hook sees non-canceled ctx.
		repo := &balanceUserRepoStub{userRepoStub: &userRepoStub{user: &User{ID: 42, Balance: 100}}}
		redeemRepo := &idAssigningRedeemRepoStub{redeemRepoStub: &redeemRepoStub{}, nextID: 900}
		aff := &fullAdminBalanceAffiliateStub{
			accrueErr:    errors.New("pg timeout on accrue"),
			reverseErr:   errors.New("pg timeout on reverse"),
			reconcileErr: errors.New("pg timeout on owner reconcile"),
		}
		svc := &adminServiceImpl{
			userRepo:         repo,
			redeemCodeRepo:   redeemRepo,
			settingService:   adminRechargeSettingService(true),
			affiliateService: aff,
			entClient:        client,
		}

		_, err = svc.UpdateUserBalance(context.Background(), 42, 50, "add", "add fail audit")
		require.NoError(t, err)
		require.NoError(t, aff.accrueCtxErr)

		_, err = svc.UpdateUserBalance(context.Background(), 42, 20, "subtract", "sub fail audit")
		require.NoError(t, err)
		require.NoError(t, aff.reverseCtxErr)
		require.NoError(t, aff.reconcileCtxEr)

		assertAudit := func(orderID, action string) {
			t.Helper()
			rows, qErr := client.QueryContext(context.Background(),
				`SELECT COUNT(*) FROM payment_audit_logs WHERE order_id = $1 AND action = $2`,
				orderID, action,
			)
			require.NoError(t, qErr)
			defer func() { _ = rows.Close() }()
			require.True(t, rows.Next())
			var cnt int
			require.NoError(t, rows.Scan(&cnt))
			require.Equal(t, 1, cnt, "expected audit log (%s, %s)", orderID, action)
		}
		assertAudit("admin_balance:901", AdminBalanceRebateAuditActionFailed)
		assertAudit("admin_balance_revoke:902", AdminBalanceRebateAuditActionReversalFailed)
		assertAudit("admin_balance_owner_revoke:902", AdminBalanceOwnerRebateAuditActionReversalFailed)
	})
}

type adminBalanceAffiliateRepoStub struct {
	AffiliateRepository
	summaries    map[int64]*AffiliateSummary
	accrueInputs []AffiliateAdminBalanceAccrualRepoInput
	accrueResult AffiliateSubsiteSplitAccrualResult
	accrueCtxErr error
	reverseCalls []struct {
		inviteeID    int64
		principal    decimal.Decimal
		adjustmentID int64
		ctxErr       error
	}
	reverseResult AffiliateRebateReversalDetail
	cashDropCalls []struct {
		ownerUserID  int64
		adjustmentID int64
		ctxErr       error
	}
	cashDropResult SubsiteOwnerOfflineRebateReversalDetail
}

func (r *adminBalanceAffiliateRepoStub) EnsureUserAffiliate(_ context.Context, userID int64) (*AffiliateSummary, error) {
	if s, ok := r.summaries[userID]; ok {
		return s, nil
	}
	return nil, ErrAffiliateProfileNotFound
}

func (r *adminBalanceAffiliateRepoStub) AccrueAdminBalanceRebate(ctx context.Context, input AffiliateAdminBalanceAccrualRepoInput) (AffiliateSubsiteSplitAccrualResult, error) {
	r.accrueCtxErr = ctx.Err()
	r.accrueInputs = append(r.accrueInputs, input)
	return r.accrueResult, nil
}

func (r *adminBalanceAffiliateRepoStub) ReverseAdminBalanceRebateDetailed(ctx context.Context, inviteeUserID int64, clawbackPrincipal decimal.Decimal, adjustmentID int64) (AffiliateRebateReversalDetail, error) {
	r.reverseCalls = append(r.reverseCalls, struct {
		inviteeID    int64
		principal    decimal.Decimal
		adjustmentID int64
		ctxErr       error
	}{inviteeID: inviteeUserID, principal: clawbackPrincipal, adjustmentID: adjustmentID, ctxErr: ctx.Err()})
	return r.reverseResult, nil
}

func (r *adminBalanceAffiliateRepoStub) ReverseSubsiteOwnerOfflineRebatesForOwnerCashDrop(ctx context.Context, ownerUserID int64, adjustmentID int64) (SubsiteOwnerOfflineRebateReversalDetail, error) {
	r.cashDropCalls = append(r.cashDropCalls, struct {
		ownerUserID  int64
		adjustmentID int64
		ctxErr       error
	}{ownerUserID: ownerUserID, adjustmentID: adjustmentID, ctxErr: ctx.Err()})
	return r.cashDropResult, nil
}

func TestAffiliateService_AdminBalanceRebateAndClawback_CacheAndGuards(t *testing.T) {
	inviterID := int64(7)
	now := time.Now().UTC()

	t.Run("accrual builds canonical admin_balance:<id> ref, detaches canceled parent ctx, and respects toggle", func(t *testing.T) {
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

		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()

		detail, err := svc.AccrueInviteRebateForAdminBalance(canceledCtx, 42, 100.0, 901)
		require.NoError(t, err)
		require.NoError(t, repo.accrueCtxErr, "accrual must run on detached non-canceled money context")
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

	t.Run("reversals run on detached money context even when parent canceled & toggles off, and invalidate auth caches", func(t *testing.T) {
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

		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()

		revDetail, err := svc.ReverseInviteRebateForAdminBalance(canceledCtx, 42, 100.0, 903)
		require.NoError(t, err)
		require.InDelta(t, 15.0, revDetail.TotalReversed, 1e-9)
		require.Len(t, repo.reverseCalls, 1)
		require.NoError(t, repo.reverseCalls[0].ctxErr, "invitee reversal must run on detached non-canceled context")
		require.Equal(t, int64(903), repo.reverseCalls[0].adjustmentID)
		require.Equal(t, "100.00000000", repo.reverseCalls[0].principal.StringFixed(8))

		ownerRev, err := svc.ReconcileSubsiteOwnerOfflineRebateForAdminBalance(canceledCtx, 88, 904)
		require.NoError(t, err)
		require.InDelta(t, 9.0, ownerRev.TotalReversed, 1e-9)
		require.Len(t, repo.cashDropCalls, 1)
		require.NoError(t, repo.cashDropCalls[0].ctxErr, "owner cash-drop reversal must run on detached non-canceled context")
		require.Equal(t, int64(88), repo.cashDropCalls[0].ownerUserID)
		require.Equal(t, int64(904), repo.cashDropCalls[0].adjustmentID)

		// Inviter (7), primary owner (99), extra owner (100), and offline cash-drop owner (88) all invalidated.
		require.Equal(t, []int64{7, 99, 100, 88}, invalidator.userIDs)
	})
}
