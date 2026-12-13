//go:build unit

package service

import (
	"context"
	"errors"
	"math"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/paymentauditlog"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type ledgerSyncCall struct {
	userID  int64
	eventID string
	delta   float64
}

type ledgerAuthCacheSpy struct {
	mu      sync.Mutex
	userIDs []int64
	ctxErrs []error
}

func (s *ledgerAuthCacheSpy) InvalidateAuthCacheByKey(context.Context, string)      {}
func (s *ledgerAuthCacheSpy) InvalidateAuthCacheByHash(context.Context, string)     {}
func (s *ledgerAuthCacheSpy) InvalidateAuthCacheForAPIKey(context.Context, *APIKey) {}
func (s *ledgerAuthCacheSpy) InvalidateAuthCacheByGroupID(context.Context, int64)   {}

func (s *ledgerAuthCacheSpy) InvalidateAuthCacheByUserID(ctx context.Context, userID int64) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.userIDs = append(s.userIDs, userID)
	s.ctxErrs = append(s.ctxErrs, ctx.Err())
}

func (s *ledgerAuthCacheSpy) snapshot() ([]int64, []error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ids := make([]int64, len(s.userIDs))
	copy(ids, s.userIDs)
	errs := make([]error, len(s.ctxErrs))
	copy(errs, s.ctxErrs)
	return ids, errs
}

func (s *ledgerAuthCacheSpy) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.userIDs = nil
	s.ctxErrs = nil
}

type ledgerStrictOnlyUserRepo struct {
	UserRepository
}

type failingDetailedAffiliateRepo struct {
	AffiliateRepository
	err error
}

func (r *failingDetailedAffiliateRepo) ReverseQuotaForOrderDetailed(_ context.Context, _ int64, _ float64) (AffiliateRebateReversalDetail, error) {
	return AffiliateRebateReversalDetail{}, r.err
}

type recordingCumulativeSubsiteRepo struct {
	SubsiteRepository
	called atomic.Int32
}

func (r *recordingCumulativeSubsiteRepo) ReverseCommissionForUserOrderByCumulativeRatioAtomic(
	ctx context.Context,
	_, _, _ int64,
	_, _ decimal.Decimal,
	_ time.Time,
	_, _ string,
) (decimal.Decimal, error) {
	if ctx.Err() != nil {
		return decimal.Zero, ctx.Err()
	}
	r.called.Add(1)
	return decimal.NewFromFloat(12.5), nil
}

func TestLedgerService_ApplyBalanceMutation_NonTxImmediateSyncAndAuthInvalidation(t *testing.T) {
	var (
		syncMu    sync.Mutex
		syncCalls []ledgerSyncCall
	)
	recordSync := func(_ *BillingCacheService, userID int64, eventID string, delta float64) {
		syncMu.Lock()
		syncCalls = append(syncCalls, ledgerSyncCall{userID: userID, eventID: eventID, delta: delta})
		syncMu.Unlock()
	}
	authSpy := &ledgerAuthCacheSpy{}

	t.Run("strict debit syncs live balance and invalidates auth cache under detached context", func(t *testing.T) {
		syncCalls = nil
		authSpy.reset()
		updateCalled := false
		repo := &refundUserRepo{
			mockUserRepo: &mockUserRepo{
				updateBalanceFn: func(context.Context, int64, float64) error {
					updateCalled = true
					return nil
				},
			},
			adjustBalanceFn: func(_ context.Context, id int64, delta float64) (BalanceChange, error) {
				require.Equal(t, int64(42), id)
				require.InDelta(t, -25.0, delta, 1e-9)
				return BalanceChange{Old: 100, New: 75}, nil
			},
		}
		ledger := NewLedgerServiceWithOptions(LedgerServiceOptions{
			UserRepo:             repo,
			AuthCacheInvalidator: authSpy,
		})
		ledger.syncLiveBalanceFn = recordSync

		canceledCtx, cancel := context.WithCancel(context.Background())
		cancel()

		res, err := ledger.DebitBalanceStrict(canceledCtx, 42, 25, "payment-refund-deduct")
		require.NoError(t, err)
		require.False(t, updateCalled)
		require.False(t, res.DeferredSync)
		require.InDelta(t, -25.0, res.AppliedDelta, 1e-9)
		require.InDelta(t, 100.0, res.BalanceOld, 1e-9)
		require.InDelta(t, 75.0, res.BalanceNew, 1e-9)
		require.Len(t, syncCalls, 1)
		require.Equal(t, int64(42), syncCalls[0].userID)
		require.InDelta(t, -25.0, syncCalls[0].delta, 1e-9)

		ids, ctxErrs := authSpy.snapshot()
		require.Equal(t, []int64{42}, ids)
		require.Equal(t, []error{nil}, ctxErrs, "auth cache invalidation must survive canceled parent ctx")
	})

	t.Run("strict debit insufficient balance preserves ErrBalanceNegative with zero sync", func(t *testing.T) {
		syncCalls = nil
		authSpy.reset()
		repo := &refundUserRepo{
			mockUserRepo: &mockUserRepo{},
			adjustBalanceFn: func(context.Context, int64, float64) (BalanceChange, error) {
				return BalanceChange{Old: 10, New: 10}, ErrBalanceNegative
			},
		}
		ledger := NewLedgerServiceWithOptions(LedgerServiceOptions{
			UserRepo:             repo,
			AuthCacheInvalidator: authSpy,
		})
		ledger.syncLiveBalanceFn = recordSync

		_, err := ledger.DebitBalanceStrict(context.Background(), 42, 50, "payment-refund-deduct")
		require.ErrorIs(t, err, ErrBalanceNegative)
		require.Empty(t, syncCalls)
		ids, _ := authSpy.snapshot()
		require.Empty(t, ids)
	})

	t.Run("available debit clamps deducted amount and skips sync when zero deducted", func(t *testing.T) {
		syncCalls = nil
		authSpy.reset()
		nextDeducted := 35.0
		repo := &mockUserRepo{
			deductAvailableBalanceFn: func(_ context.Context, id int64, amount float64) (float64, error) {
				require.Equal(t, int64(42), id)
				require.InDelta(t, 100.0, amount, 1e-9)
				return nextDeducted, nil
			},
		}
		ledger := NewLedgerServiceWithOptions(LedgerServiceOptions{
			UserRepo:             repo,
			AuthCacheInvalidator: authSpy,
		})
		ledger.syncLiveBalanceFn = recordSync

		res, err := ledger.DebitAvailableBalance(context.Background(), 42, 100, "payment-refund-deduct")
		require.NoError(t, err)
		require.InDelta(t, -35.0, res.AppliedDelta, 1e-9)
		require.Len(t, syncCalls, 1)
		require.InDelta(t, -35.0, syncCalls[0].delta, 1e-9)
		ids, _ := authSpy.snapshot()
		require.Equal(t, []int64{42}, ids)

		// When 0 is deducted, neither live balance sync nor auth cache invalidation runs.
		syncCalls = nil
		authSpy.reset()
		nextDeducted = 0
		resZero, err := ledger.DebitAvailableBalance(context.Background(), 42, 100, "payment-refund-deduct")
		require.NoError(t, err)
		require.Zero(t, resZero.AppliedDelta)
		require.Empty(t, syncCalls)
		ids, _ = authSpy.snapshot()
		require.Empty(t, ids)
	})

	t.Run("credit adjustment uses AdjustBalance never UpdateBalance", func(t *testing.T) {
		syncCalls = nil
		authSpy.reset()
		updateCalled := false
		adjustCalled := false
		repo := &refundUserRepo{
			mockUserRepo: &mockUserRepo{
				updateBalanceFn: func(context.Context, int64, float64) error {
					updateCalled = true
					return nil
				},
			},
			adjustBalanceFn: func(_ context.Context, id int64, delta float64) (BalanceChange, error) {
				adjustCalled = true
				require.Equal(t, int64(42), id)
				require.InDelta(t, 18.5, delta, 1e-9)
				return BalanceChange{}, nil // also verifies fallback when mock returns empty BalanceChange
			},
		}
		ledger := NewLedgerServiceWithOptions(LedgerServiceOptions{
			UserRepo:             repo,
			AuthCacheInvalidator: authSpy,
		})
		ledger.syncLiveBalanceFn = recordSync

		res, err := ledger.CreditBalanceAdjustment(context.Background(), 42, 18.5, "payment-refund-rollback")
		require.NoError(t, err)
		require.True(t, adjustCalled)
		require.False(t, updateCalled, "credit adjustments must never call UpdateBalance")
		require.InDelta(t, 18.5, res.AppliedDelta, 1e-9)
		require.Len(t, syncCalls, 1)
		require.InDelta(t, 18.5, syncCalls[0].delta, 1e-9)
		ids, _ := authSpy.snapshot()
		require.Equal(t, []int64{42}, ids)
	})

	t.Run("validation guards reject invalid inputs cleanly", func(t *testing.T) {
		var nilLedger *LedgerService
		_, err := nilLedger.ApplyBalanceMutation(context.Background(), LedgerBalanceMutation{UserID: 1, Delta: 5})
		require.Error(t, err)

		emptyLedger := NewLedgerService(nil, nil, nil)
		_, err = emptyLedger.ApplyBalanceMutation(context.Background(), LedgerBalanceMutation{UserID: 0, Delta: 5})
		require.Error(t, err)
		_, err = emptyLedger.ApplyBalanceMutation(context.Background(), LedgerBalanceMutation{UserID: 1, Delta: math.NaN()})
		require.Error(t, err)
		_, err = emptyLedger.ApplyBalanceMutation(context.Background(), LedgerBalanceMutation{UserID: 1, Delta: math.Inf(1)})
		require.Error(t, err)
		_, err = emptyLedger.ApplyBalanceMutation(context.Background(), LedgerBalanceMutation{UserID: 1, Delta: 5})
		require.Error(t, err)

		resZero, err := emptyLedger.ApplyBalanceMutation(context.Background(), LedgerBalanceMutation{UserID: 1, Delta: 0})
		require.NoError(t, err)
		require.Zero(t, resZero.AppliedDelta)

		strictOnlyLedger := NewLedgerService(&ledgerStrictOnlyUserRepo{}, nil, nil)
		_, err = strictOnlyLedger.DebitAvailableBalance(context.Background(), 1, 10, "scope")
		require.Error(t, err)
		_, err = strictOnlyLedger.ApplyBalanceMutation(context.Background(), LedgerBalanceMutation{
			UserID: 1, Delta: 10, Mode: LedgerBalanceModeAvailableDebit,
		})
		require.Error(t, err)
	})
}

func TestLedgerService_ApplyBalanceMutation_InTxDefersSyncUntilCommit(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	user := newTransactionalBalanceUser(t, client, 100)
	_, err := client.User.UpdateOneID(user.ID).SetTotalRecharged(100).Save(ctx)
	require.NoError(t, err)

	var (
		syncMu    sync.Mutex
		syncCalls []ledgerSyncCall
	)
	authSpy := &ledgerAuthCacheSpy{}
	ledger := NewLedgerServiceWithOptions(LedgerServiceOptions{
		UserRepo:             &transactionalBalanceUserRepo{client: client},
		AuthCacheInvalidator: authSpy,
	})
	ledger.syncLiveBalanceFn = func(_ *BillingCacheService, userID int64, eventID string, delta float64) {
		syncMu.Lock()
		syncCalls = append(syncCalls, ledgerSyncCall{userID: userID, eventID: eventID, delta: delta})
		syncMu.Unlock()
	}

	tx, err := client.Tx(ctx)
	require.NoError(t, err)
	txCtx := dbent.NewTxContext(ctx, tx)

	res, err := ledger.CreditBalanceAdjustment(txCtx, user.ID, 30, "payment-refund-failed-release")
	require.NoError(t, err)
	require.True(t, res.DeferredSync)
	require.InDelta(t, 30.0, res.AppliedDelta, 1e-9)

	// Nothing synced before tx.Commit().
	require.Empty(t, syncCalls)
	ids, _ := authSpy.snapshot()
	require.Empty(t, ids)

	require.NoError(t, tx.Commit())

	// Execute post-commit settlement step after commit.
	report := ledger.RunPostCommitSettlement(ctx, res.PostCommitSyncStep(ledger, "release-sync"))
	require.False(t, report.HasErrors())
	require.Len(t, syncCalls, 1)
	require.Equal(t, user.ID, syncCalls[0].userID)
	require.Equal(t, res.EventID, syncCalls[0].eventID)
	require.InDelta(t, 30.0, syncCalls[0].delta, 1e-9)
	ids, _ = authSpy.snapshot()
	require.Equal(t, []int64{user.ID}, ids)

	reloaded, err := client.User.Get(ctx, user.ID)
	require.NoError(t, err)
	require.InDelta(t, 130.0, reloaded.Balance, 1e-9)
	require.InDelta(t, 100.0, reloaded.TotalRecharged, 1e-9, "AdjustBalance credit must never inflate total_recharged")
}

func TestLedgerService_RunPostCommitSettlement_DetachedContextRetriesIsolationAndHooks(t *testing.T) {
	errTransient := errors.New("temporary db blip")
	errFatal := errors.New("permanent schema mismatch")

	var (
		hookMu         sync.Mutex
		hookStepNames  []string
		hookStepErrors []error
	)
	ledger := NewLedgerServiceWithOptions(LedgerServiceOptions{
		OnPostCommitStepError: func(ctx context.Context, step LedgerPostCommitStep, err error) {
			require.NoError(t, ctx.Err(), "failure hook must receive live detached context")
			hookMu.Lock()
			hookStepNames = append(hookStepNames, step.Name)
			hookStepErrors = append(hookStepErrors, err)
			hookMu.Unlock()
		},
	})

	parentCtx, cancel := context.WithCancel(context.Background())
	cancel()

	var (
		step1Calls        int
		step1FailureHook  bool
		step2Calls        int
		step2FailureHook  bool
		step3RanAfterFail bool
	)

	report := ledger.RunPostCommitSettlement(
		parentCtx,
		LedgerPostCommitStep{}, // nil Run skipped cleanly
		LedgerPostCommitStep{
			Name:        "retriable-transient-step",
			MaxAttempts: 3,
			RetryDelay:  time.Millisecond,
			Run: func(ctx context.Context) error {
				require.NoError(t, ctx.Err(), "step must run under detached money context")
				_, hasDeadline := ctx.Deadline()
				require.True(t, hasDeadline)
				step1Calls++
				if step1Calls < 3 {
					return errTransient
				}
				return nil
			},
			OnFailure: func(context.Context, error) {
				step1FailureHook = true
			},
		},
		LedgerPostCommitStep{
			Name:        "non-retryable-failing-step",
			MaxAttempts: 4,
			RetryDelay:  time.Millisecond,
			Retryable: func(err error) bool {
				return errors.Is(err, errTransient)
			},
			Run: func(ctx context.Context) error {
				require.NoError(t, ctx.Err())
				step2Calls++
				return errFatal
			},
			OnFailure: func(ctx context.Context, err error) {
				require.NoError(t, ctx.Err())
				require.ErrorIs(t, err, errFatal)
				step2FailureHook = true
			},
		},
		LedgerPostCommitStep{
			Name: "isolated-following-step",
			Run: func(ctx context.Context) error {
				require.NoError(t, ctx.Err())
				step3RanAfterFail = true
				return nil
			},
		},
	)

	require.True(t, report.HasErrors())
	require.ErrorIs(t, report.Err(), errFatal)
	require.Len(t, report.Steps, 3)

	require.Equal(t, "retriable-transient-step", report.Steps[0].Name)
	require.Equal(t, 3, report.Steps[0].Attempts)
	require.Equal(t, 3, step1Calls)
	require.NoError(t, report.Steps[0].Err)
	require.False(t, step1FailureHook)

	require.Equal(t, "non-retryable-failing-step", report.Steps[1].Name)
	require.Equal(t, 1, report.Steps[1].Attempts, "non-retryable error must stop without burning retries")
	require.Equal(t, 1, step2Calls)
	require.ErrorIs(t, report.Steps[1].Err, errFatal)
	require.True(t, step2FailureHook)

	require.Equal(t, "isolated-following-step", report.Steps[2].Name)
	require.Equal(t, 1, report.Steps[2].Attempts)
	require.NoError(t, report.Steps[2].Err)
	require.True(t, step3RanAfterFail, "failure in one post-commit step must never block subsequent steps")

	require.Equal(t, []string{"non-retryable-failing-step"}, hookStepNames)
	require.Len(t, hookStepErrors, 1)
	require.ErrorIs(t, hookStepErrors[0], errFatal)
}

func TestLedgerService_RunPostCommitSettlement_TimeoutProvidesLiveHookContext(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)

	var (
		globalHookCalled  bool
		globalHookCtxErr  error
		globalHasDeadline bool
		stepHookCalled    bool
		stepHookCtxErr    error
		stepHasDeadline   bool
	)

	ledger := NewLedgerServiceWithOptions(LedgerServiceOptions{
		OnPostCommitStepError: func(hookCtx context.Context, step LedgerPostCommitStep, err error) {
			globalHookCalled = true
			globalHookCtxErr = hookCtx.Err()
			_, globalHasDeadline = hookCtx.Deadline()
			require.Equal(t, "timed-out-step", step.Name)
			require.ErrorIs(t, err, context.DeadlineExceeded)
		},
	})
	svc := &PaymentService{entClient: client}

	report := ledger.RunPostCommitSettlement(ctx, LedgerPostCommitStep{
		Name:        "timed-out-step",
		Timeout:     15 * time.Millisecond,
		MaxAttempts: 3,
		RetryDelay:  50 * time.Millisecond,
		Run: func(stepCtx context.Context) error {
			<-stepCtx.Done()
			return stepCtx.Err()
		},
		OnFailure: func(hookCtx context.Context, err error) {
			stepHookCalled = true
			stepHookCtxErr = hookCtx.Err()
			_, stepHasDeadline = hookCtx.Deadline()
			require.ErrorIs(t, err, context.DeadlineExceeded)
			// Verify durable DB audit write actually succeeds using hookCtx.
			svc.writeRepeatableAuditLog(hookCtx, 99123, "AFFILIATE_REBATE_REVERSAL_FAILED", "system", "timeout-seed", map[string]any{
				"error": err.Error(),
			})
		},
	})

	require.True(t, report.HasErrors())
	require.Len(t, report.Steps, 1)
	require.ErrorIs(t, report.Steps[0].Err, context.DeadlineExceeded)

	require.True(t, stepHookCalled, "per-step OnFailure hook must run after timeout")
	require.NoError(t, stepHookCtxErr, "per-step OnFailure hook must receive a live context after stepCtx timeout")
	require.True(t, stepHasDeadline, "per-step OnFailure hook context must remain bounded")

	require.True(t, globalHookCalled, "service-level OnPostCommitStepError hook must run after timeout")
	require.NoError(t, globalHookCtxErr, "service-level OnPostCommitStepError hook must receive a live context after stepCtx timeout")
	require.True(t, globalHasDeadline, "service-level OnPostCommitStepError hook context must remain bounded")

	audits, err := client.PaymentAuditLog.Query().
		Where(
			paymentauditlog.OrderIDEQ("99123"),
			paymentauditlog.ActionEQ("AFFILIATE_REBATE_REVERSAL_FAILED"),
		).
		All(ctx)
	require.NoError(t, err)
	require.Len(t, audits, 1, "durable audit log must persist even when stepCtx timed out")
}

func TestLedgerService_PaymentServiceLazyInitConcurrentSafe(t *testing.T) {
	authSpy := &ledgerAuthCacheSpy{}
	svc := &PaymentService{
		redeemService: &RedeemService{
			authCacheInvalidator: authSpy,
		},
	}

	const workers = 16
	ptrs := make([]*LedgerService, workers)
	var wg sync.WaitGroup
	wg.Add(workers)
	for i := range workers {
		go func(idx int) {
			defer wg.Done()
			l := svc.Ledger()
			ptrs[idx] = l
			l.InvalidateUserAuthCache(context.Background(), int64(idx+1))
		}(i)
	}
	wg.Wait()

	require.NotNil(t, ptrs[0])
	for i := 1; i < workers; i++ {
		require.Same(t, ptrs[0], ptrs[i], "concurrent lazy init must converge on one authoritative LedgerService")
	}
	ids, _ := authSpy.snapshot()
	require.Len(t, ids, workers)

	// Custom override via SetLedgerService replaces the default lazily created instance.
	custom := NewLedgerService(nil, nil, nil)
	svc.SetLedgerService(custom)
	require.Same(t, custom, svc.Ledger())

	// Nil PaymentService never panics when accessing Ledger().
	var nilSvc *PaymentService
	require.NotNil(t, nilSvc.Ledger())
	nilSvc.Ledger().InvalidateUserAuthCache(context.Background(), 1)
}

func TestPaymentRefund_LedgerServicePostCommitFailureHookCapturesReversalErrors(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	user := newTransactionalBalanceUser(t, client, 100)
	order, err := client.PaymentOrder.Create().
		SetUserID(user.ID).
		SetUserEmail(user.Email).
		SetUserName(user.Username).
		SetAmount(100).
		SetPayAmount(100).
		SetFeeRate(0).
		SetRechargeCode("LEDGER-POST-COMMIT-1").
		SetOutTradeNo("ledger_post_commit_1").
		SetPaymentType(payment.TypeStripe).
		SetPaymentTradeNo("pi_ledger_post_commit_1").
		SetOrderType(payment.OrderTypeBalance).
		SetStatus(OrderStatusRefunding).
		SetExpiresAt(time.Now().Add(time.Hour)).
		SetPaidAt(time.Now()).
		SetClientIP("127.0.0.1").
		SetSrcHost("api.example.com").
		SetSubsiteID(77).
		Save(ctx)
	require.NoError(t, err)

	errRebateDown := errors.New("affiliate ledger timeout")
	subsiteRepo := &recordingCumulativeSubsiteRepo{}
	authSpy := &ledgerAuthCacheSpy{}

	var (
		failedStepMu   sync.Mutex
		failedSteps    []string
		failedStepErrs []error
	)

	svc := &PaymentService{
		entClient:        client,
		userRepo:         &transactionalBalanceUserRepo{client: client},
		affiliateService: &AffiliateService{repo: &failingDetailedAffiliateRepo{err: errRebateDown}},
		subsiteService:   &SubsiteService{repo: subsiteRepo},
		redeemService:    &RedeemService{authCacheInvalidator: authSpy},
	}
	svc.SetLedgerService(NewLedgerServiceWithOptions(LedgerServiceOptions{
		UserRepoResolver:     func() UserRepository { return svc.userRepo },
		BillingCacheResolver: svc.provisionalRevokeBillingCache,
		AuthCacheResolver:    svc.provisionalRevokeAuthCacheInvalidator,
		OnPostCommitStepError: func(_ context.Context, step LedgerPostCommitStep, stepErr error) {
			failedStepMu.Lock()
			failedSteps = append(failedSteps, step.Name)
			failedStepErrs = append(failedStepErrs, stepErr)
			failedStepMu.Unlock()
		},
	}))

	// Cancel parent context BEFORE calling post-commit settlement to verify detached execution.
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()

	plan := &RefundPlan{
		OrderID:       order.ID,
		Order:         order,
		RefundAmount:  50,
		GatewayAmount: 50,
		RefundEventID: "ev-ledger-hook-1",
		InstallmentID: "inst-ledger-hook-1",
		Reason:        "post-commit hook check",
	}
	svc.runRefundSuccessPostCommit(canceledCtx, plan, LedgerBalanceResult{})

	// 1. Failing affiliate reversal triggers both durable PaymentAuditLog and LedgerService failure hook.
	require.Equal(t, []string{"affiliate-rebate-reversal"}, failedSteps)
	require.Len(t, failedStepErrs, 1)
	require.ErrorIs(t, failedStepErrs[0], errRebateDown)

	failAudits, err := client.PaymentAuditLog.Query().
		Where(
			paymentauditlog.OrderIDEQ(strconv.FormatInt(order.ID, 10)),
			paymentauditlog.ActionEQ("AFFILIATE_REBATE_REVERSAL_FAILED"),
		).
		All(ctx)
	require.NoError(t, err)
	require.Len(t, failAudits, 1)

	// 2. Subsite commission reversal still ran despite affiliate failure and invalidated auth cache.
	require.Equal(t, int32(1), subsiteRepo.called.Load())
	revAudits, err := client.PaymentAuditLog.Query().
		Where(
			paymentauditlog.OrderIDEQ(strconv.FormatInt(order.ID, 10)),
			paymentauditlog.ActionEQ("SUBSITE_COMMISSION_REVERSED"),
		).
		All(ctx)
	require.NoError(t, err)
	require.Len(t, revAudits, 1)

	ids, ctxErrs := authSpy.snapshot()
	require.Equal(t, []int64{user.ID}, ids)
	require.Equal(t, []error{nil}, ctxErrs)
}
