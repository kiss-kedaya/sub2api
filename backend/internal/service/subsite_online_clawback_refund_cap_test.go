//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestSubsiteOnlineClawbackRefundCap_BlocksDoubleRefundAcrossAllEntrypoints(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	_, err := client.ExecContext(ctx, "CREATE UNIQUE INDEX IF NOT EXISTS idx_payment_audit_logs_order_action_uniq ON payment_audit_logs(order_id, action)")
	require.NoError(t, err)

	user, err := CreateUserSQL(ctx, client, &User{
		Email:        "online-cap@example.test",
		PasswordHash: "hash",
		Username:     "online-cap-user",
		SubsiteID:    UserPtr[int64](7),
		Balance:      200,
	})
	require.NoError(t, err)

	inst, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:     payment.TypeStripe,
		Name:            "stripe-online-cap",
		Config:          "{}",
		SupportedTypes:  "stripe",
		Enabled:         true,
		AllowUserRefund: true,
		RefundEnabled:   true,
	})
	require.NoError(t, err)

	createOrder := func(code, outTradeNo string, amount float64) *PaymentOrder {
		t.Helper()
		order, createErr := CreatePaymentOrder(ctx, client, &PaymentOrder{
			UserID:             user.ID,
			UserEmail:          user.Email,
			UserName:           user.Username,
			SubsiteID:          testPtr(int64(7)),
			Amount:             amount,
			PayAmount:          amount,
			FeeRate:            0,
			RechargeCode:       code,
			OutTradeNo:         outTradeNo,
			PaymentType:        payment.TypeStripe,
			PaymentTradeNo:     "pi_" + outTradeNo,
			OrderType:          payment.OrderTypeBalance,
			Status:             OrderStatusCompleted,
			ExpiresAt:          time.Now().Add(time.Hour),
			PaidAt:             testPtr(time.Now()),
			ClientIP:           "127.0.0.1",
			SrcHost:            "sub7.example.test",
			ProviderInstanceID: testPtr(strconv.FormatInt(inst.ID, 10)),
		})
		require.NoError(t, createErr)
		return order
	}

	insertOnlineClawback := func(orderID int64, amount float64) {
		t.Helper()
		_, insErr := client.ExecContext(ctx, `
			INSERT INTO subsite_online_order_clawbacks (
				subsite_id, clawback_id, user_id, source_type, source_id, amount, rebate_reversed
			) VALUES ($1, $2, $3, $4, $5, $6, 0)
		`, int64(7), int64(9001+orderID), user.ID, SubsiteOnlineClawbackSourcePaymentOrder, orderID, amount)
		require.NoError(t, insErr)
	}

	prov := &multiPartialRefundProvider{
		responses: []*payment.RefundResponse{
			{Status: payment.ProviderStatusSuccess, RefundID: "re_cap_ok_1"},
		},
	}
	restore := replacePaymentProviderFactoryForTest(t, prov)
	defer restore()

	svc := &PaymentService{
		entClient:    client,
		userRepo:     &m3AvailableBalanceUserRepo{transactionalBalanceUserRepo: &transactionalBalanceUserRepo{client: client}},
		loadBalancer: &captureLoadBalancer{},
	}

	// 1. Order A ($100) has $60 already clawed back to subsite owner -> remaining gateway-refundable is $40.
	orderA := createOrder("ONLINE-CAP-A", "sub2_online_cap_a", 100)
	insertOnlineClawback(orderA.ID, 60)

	// 1a. End-user RequestRefund (attempts full order remaining $100) MUST fail with white-label-safe REFUND_AMOUNT_EXCEEDS_REMAINING.
	err = svc.RequestRefund(ctx, orderA.ID, user.ID, "want full refund")
	require.Error(t, err)
	require.Equal(t, "REFUND_AMOUNT_EXCEEDS_REMAINING", infraerrors.Reason(err))
	require.NotContains(t, err.Error(), "subsite")

	// 1b. Subsite owner SubmitSubsiteRefundRequest for $50 (> $40 remaining) MUST fail.
	_, err = svc.SubmitSubsiteRefundRequest(ctx, 7, 10, orderA.ID, 50, "over cap", "idem-over-50")
	require.Error(t, err)
	require.Equal(t, "REFUND_AMOUNT_EXCEEDS_REMAINING", infraerrors.Reason(err))

	// 1c. Admin PrepareRefund for $50 (> $40 remaining) MUST fail.
	_, _, err = svc.PrepareRefund(ctx, orderA.ID, 50, "admin over cap", false, false)
	require.Error(t, err)
	require.Equal(t, "REFUND_AMOUNT_EXCEEDED", infraerrors.Reason(err))

	// 1d. Admin PrepareRefund with amount=0 (auto remaining) MUST cap RefundAmount to $40 (NOT $100!).
	planAuto, early, err := svc.PrepareRefund(ctx, orderA.ID, 0, "auto remaining", false, false)
	require.NoError(t, err)
	require.Nil(t, early)
	require.InDelta(t, 40.0, planAuto.RefundAmount, 1e-9)

	// 1e. Subsite owner SubmitSubsiteRefundRequest for exact remaining $40 succeeds!
	subReq, err := svc.SubmitSubsiteRefundRequest(ctx, 7, 10, orderA.ID, 40, "exact remaining", "idem-exact-40")
	require.NoError(t, err)
	require.Equal(t, OrderStatusRefundRequested, subReq.Order.Status)

	// 2. Order B ($100): PrepareRefund succeeds for $80 BEFORE concurrent online clawback inserts $60,
	//    then ExecuteRefund (claimRefundOrderForExecution) MUST reject with 409 REFUND_AMOUNT_EXCEEDS_REMAINING
	//    without ever calling the payment provider (TOCTOU defense)!
	orderB := createOrder("ONLINE-CAP-B", "sub2_online_cap_b", 100)
	planB, earlyB, err := svc.PrepareRefund(ctx, orderB.ID, 80, "before race", false, false)
	require.NoError(t, err)
	require.Nil(t, earlyB)
	require.InDelta(t, 80.0, planB.RefundAmount, 1e-9)

	// Concurrent online clawback lands between PrepareRefund and ExecuteRefund!
	insertOnlineClawback(orderB.ID, 60)

	_, err = svc.ExecuteRefund(ctx, planB)
	require.Error(t, err)
	require.Equal(t, "REFUND_AMOUNT_EXCEEDS_REMAINING", infraerrors.Reason(err))
	require.Empty(t, prov.requests, "payment provider MUST NOT be invoked when concurrent online clawback exhausted cap")

	// 3. Cumulative rebate reversal ratio combines settled online refunds + online clawbacks.
	ratio, err := cumulativeOrderRebateReversalRatio(ctx, client, orderA.ID, 100, 40)
	require.NoError(t, err)
	require.InDelta(t, 1.0, ratio, 1e-9, "$60 clawed back + $40 refunded on $100 order must yield 100% cumulative rebate reversal ratio")

	ratioPartial, err := cumulativeOrderRebateReversalRatio(ctx, client, orderA.ID, 100, 15)
	require.NoError(t, err)
	require.InDelta(t, 0.75, ratioPartial, 1e-9, "$60 clawed back + $15 refunded on $100 order must yield 75% cumulative ratio")
}

func TestSubsiteOnlineClawback_Major3_AffiliateRebateReversalFailClosedAndMergedSeed(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	_, err := client.ExecContext(ctx, "CREATE UNIQUE INDEX IF NOT EXISTS idx_payment_audit_logs_order_action_uniq ON payment_audit_logs(order_id, action)")
	require.NoError(t, err)

	// Insert $60 online clawback on order 901 ($100 order).
	_, err = client.ExecContext(ctx, `
		INSERT INTO subsite_online_order_clawbacks (
			subsite_id, clawback_id, user_id, source_type, source_id, amount, rebate_reversed
		) VALUES (7, 9001, 101, 'payment_order', 901, 60, 6)
	`)
	require.NoError(t, err)

	t.Run("merged ratio updates seed and OnFailure audit ratio", func(t *testing.T) {
		affRepo := &detailedReversalRecordingAffiliateRepo{
			err: errors.New("db lock timeout"),
		}
		svc := &PaymentService{
			entClient:        client,
			affiliateService: NewAffiliateService(affRepo, nil, nil, nil),
		}
		plan := &RefundPlan{
			OrderID:       901,
			RefundEventID: "ev-aff-merged-1",
			RefundAmount:  40, // $60 online clawback + $40 refund = 100%
			Order: &PaymentOrder{
				ID:        901,
				UserID:    101,
				SubsiteID: testPtr(int64(7)),
				Amount:    100,
			},
		}
		step := svc.affiliateRebateReversalStep(plan)
		runErr := step.Run(ctx)
		require.Error(t, runErr)
		require.Equal(t, 1, affRepo.calls)
		require.InDelta(t, 1.0, affRepo.lastRatio, 1e-9, "must pass merged 1.0 ratio (60 clawback + 40 refund)/100")

		step.OnFailure(ctx, runErr)
		logs, lErr := queryPaymentAuditLogRows(ctx, client,
			`SELECT `+paymentAuditLogColumns+` FROM payment_audit_logs WHERE order_id = $1 ORDER BY id ASC`,
			"901",
		)
		require.NoError(t, lErr)
		require.Len(t, logs, 1)
		require.Equal(t, "AFFILIATE_REBATE_REVERSAL_FAILED", logs[0].Action)
		var detail map[string]any
		require.NoError(t, json.Unmarshal([]byte(logs[0].Detail), &detail))
		require.InDelta(t, 1.0, detail["ratio"], 1e-9, "OnFailure audit MUST log merged ratio 1.0")
	})

	t.Run("query error fails closed and writes AFFILIATE_REBATE_REVERSAL_FAILED never SKIPPED", func(t *testing.T) {
		// Force a real storage error on subsite_online_order_clawbacks by replacing it with a broken view.
		errClient := newPaymentConfigServiceTestClient(t)
		_, dropErr := errClient.ExecContext(ctx, "DROP TABLE subsite_online_order_clawbacks")
		require.NoError(t, dropErr)
		_, viewErr := errClient.ExecContext(ctx, "CREATE VIEW subsite_online_order_clawbacks AS SELECT 1 AS missing_col")
		require.NoError(t, viewErr)

		affRepo := &detailedReversalRecordingAffiliateRepo{
			result: AffiliateRebateReversalDetail{InviterID: 55, Accrued: 10, AlreadyReversed: 6},
		}
		svc := &PaymentService{
			entClient:        errClient,
			affiliateService: NewAffiliateService(affRepo, nil, nil, nil),
		}
		plan := &RefundPlan{
			OrderID:       902,
			RefundEventID: "ev-aff-failclosed-1",
			RefundAmount:  40,
			Order: &PaymentOrder{
				ID:        902,
				UserID:    101,
				SubsiteID: testPtr(int64(7)),
				Amount:    100,
			},
		}
		step := svc.affiliateRebateReversalStep(plan)
		runErr := step.Run(ctx)
		require.Error(t, runErr, "cumulativeOrderRebateReversalRatio MUST fail closed on DB errors")
		require.Zero(t, affRepo.calls, "must not call ReverseInviteRebateForOrderDetailed with degraded ratio on DB error")

		step.OnFailure(ctx, runErr)
		logs, lErr := queryPaymentAuditLogRows(ctx, errClient,
			`SELECT `+paymentAuditLogColumns+` FROM payment_audit_logs WHERE order_id = $1 ORDER BY id ASC`,
			"902",
		)
		require.NoError(t, lErr)
		require.Len(t, logs, 1)
		require.Equal(t, "AFFILIATE_REBATE_REVERSAL_FAILED", logs[0].Action)
	})
}

type recordingOnlineCommissionSubsiteRepo struct {
	*m3OrdersSubsiteRepo
	lastCap decimal.Decimal
}

func (r *recordingOnlineCommissionSubsiteRepo) ReverseCommissionForUserOrderByCumulativeRatioAtomic(
	ctx context.Context,
	subsiteID, userID, orderID int64,
	cumulativeRatio, refundCap decimal.Decimal,
	orderCreatedAt time.Time,
	refID, note string,
) (decimal.Decimal, error) {
	r.lastCap = refundCap
	return r.m3OrdersSubsiteRepo.ReverseCommissionForUserOrderByCumulativeRatioAtomic(
		ctx, subsiteID, userID, orderID, cumulativeRatio, refundCap, orderCreatedAt, refID, note,
	)
}

func TestSubsiteOnlineClawback_Major4_SubsiteCommissionReversalIncludesOnlineClawback(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)
	_, err := client.ExecContext(ctx, "CREATE UNIQUE INDEX IF NOT EXISTS idx_payment_audit_logs_order_action_uniq ON payment_audit_logs(order_id, action)")
	require.NoError(t, err)

	// Order 905 ($100) had $60 clawed back online, then $40 refunded via gateway.
	_, err = client.ExecContext(ctx, `
		INSERT INTO subsite_online_order_clawbacks (
			subsite_id, clawback_id, user_id, source_type, source_id, amount, rebate_reversed
		) VALUES (7, 9005, 101, 'payment_order', 905, 60, 0)
	`)
	require.NoError(t, err)

	subRepo := &recordingOnlineCommissionSubsiteRepo{
		m3OrdersSubsiteRepo: &m3OrdersSubsiteRepo{
			seenRefIDs: make(map[string]struct{}),
			spreadPool: decimal.NewFromInt(20),
		},
	}
	subSvc := NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	svc := &PaymentService{
		entClient:      client,
		subsiteService: subSvc,
	}
	plan := &RefundPlan{
		OrderID:       905,
		RefundEventID: "ev-sub-comm-1",
		RefundAmount:  40,
		Order: &PaymentOrder{
			ID:        905,
			UserID:    101,
			SubsiteID: testPtr(int64(7)),
			Amount:    100,
			CreatedAt: time.Now().Add(-time.Hour),
		},
	}
	step := svc.subsiteCommissionReversalStep(plan)
	require.NoError(t, step.Run(ctx))
	require.Len(t, subRepo.reversalRatios, 1)
	require.InDelta(t, 1.0, subRepo.reversalRatios[0], 1e-9, "cumulativeRatio must merge $60 online clawback + $40 refund = 1.0")
	require.True(t, subRepo.lastCap.Equal(decimal.NewFromInt(40)), "refundCap must remain p.RefundAmount ($40)")

	logs, err := queryPaymentAuditLogRows(ctx, client,
		`SELECT `+paymentAuditLogColumns+` FROM payment_audit_logs WHERE order_id = $1 ORDER BY id ASC`,
		"905",
	)
	require.NoError(t, err)
	require.Len(t, logs, 1)
	require.Equal(t, "SUBSITE_COMMISSION_REVERSED", logs[0].Action)
	var detail map[string]any
	require.NoError(t, json.Unmarshal([]byte(logs[0].Detail), &detail))
	require.InDelta(t, 1.0, detail["ratio"], 1e-9)

	// Fail closed when subsite_online_order_clawbacks query errors.
	errClient := newPaymentConfigServiceTestClient(t)
	_, err = errClient.ExecContext(ctx, "DROP TABLE subsite_online_order_clawbacks")
	require.NoError(t, err)
	_, err = errClient.ExecContext(ctx, "CREATE VIEW subsite_online_order_clawbacks AS SELECT 1 AS missing_col")
	require.NoError(t, err)

	errSvc := &PaymentService{entClient: errClient, subsiteService: subSvc}
	errStep := errSvc.subsiteCommissionReversalStep(&RefundPlan{
		OrderID:       906,
		RefundEventID: "ev-sub-comm-err",
		RefundAmount:  40,
		Order:         &PaymentOrder{ID: 906, UserID: 101, SubsiteID: testPtr(int64(7)), Amount: 100},
	})
	runErr := errStep.Run(ctx)
	require.Error(t, runErr)
	errStep.OnFailure(ctx, runErr)
	errLogs, err := queryPaymentAuditLogRows(ctx, errClient,
		`SELECT `+paymentAuditLogColumns+` FROM payment_audit_logs WHERE order_id = $1 ORDER BY id ASC`,
		"906",
	)
	require.NoError(t, err)
	require.Len(t, errLogs, 1)
	require.Equal(t, "SUBSITE_COMMISSION_REVERSAL_FAILED", errLogs[0].Action)
}

type replayInviterUserRepoStub struct {
	UserRepository
	users map[int64]*User
}

func (r *replayInviterUserRepoStub) GetByID(_ context.Context, id int64) (*User, error) {
	if u, ok := r.users[id]; ok {
		return u, nil
	}
	return nil, ErrUserNotFound
}

func TestSubsiteConsoleClawback_Major5AndMinor10_ReplayEvictsInviterCachesAndNoOwnerDoubleDeduct(t *testing.T) {
	ctx := context.Background()
	subID := int64(7)
	ownerID := int64(10)
	targetID := int64(101)
	inviterA := int64(55)
	inviterB := int64(66)
	sub := &Subsite{ID: subID, OwnerUserID: ownerID, Status: SubsiteStatusActive, AllowOnlineBalanceClawback: true}

	t.Run("Major #5: replay evicts third-party inviter balance & auth caches (standard mode)", func(t *testing.T) {
		liveCache := &liveBalanceAdjustmentCacheStub{}
		invalidator := &authCacheInvalidatorStub{}
		repo := &optionAClawbackStubRepo{
			balResult: &SubsiteBalanceClawbackResult{
				UserID:                   targetID,
				DeductedAmount:           30,
				OwnerRefunded:            30,
				OnlineClawedBack:         30,
				RebateReversed:           3.0,
				ReplayAffectedInviterIDs: []int64{inviterA, inviterB},
				IdempotentReplay:         true,
			},
			disableResult: &SubsiteDisableAndReclaimResult{
				UserID:                   targetID,
				Status:                   StatusDisabled,
				ReclaimMode:              SubsiteDisableReclaimModeAllAvailable,
				BalanceDeducted:          30,
				OwnerRefunded:            30,
				OnlineClawedBack:         30,
				RebateReversed:           3.0,
				ReplayAffectedInviterIDs: []int64{inviterA},
				IdempotentReplay:         true,
			},
		}
		subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
		consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, &BillingCacheService{cache: liveCache}, invalidator, nil)

		res, err := consoleSvc.ClawbackUserBalance(ctx, sub, ownerID, targetID, SubsiteBalanceClawbackInput{
			Amount: 30, Reason: "replay heal", IdempotencyKey: "k-replay-inv-1",
		}, "127.0.0.1")
		require.NoError(t, err)
		require.True(t, res.IdempotentReplay)
		require.Contains(t, liveCache.invalidatedUserIDs, inviterA)
		require.Contains(t, liveCache.invalidatedUserIDs, inviterB)
		require.Contains(t, invalidator.userIDs, inviterA)
		require.Contains(t, invalidator.userIDs, inviterB)

		liveCache2 := &liveBalanceAdjustmentCacheStub{}
		invalidator2 := &authCacheInvalidatorStub{}
		consoleSvc2 := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, &BillingCacheService{cache: liveCache2}, invalidator2, nil)
		dRes, err := consoleSvc2.DisableOwnerUserAndReclaim(ctx, sub, ownerID, targetID, SubsiteDisableAndReclaimInput{
			ReclaimMode: SubsiteDisableReclaimModeAllAvailable, Reason: "replay heal dr", IdempotencyKey: "k-replay-dr-1",
		}, "127.0.0.1")
		require.NoError(t, err)
		require.True(t, dRes.IdempotentReplay)
		require.Contains(t, liveCache2.invalidatedUserIDs, inviterA)
		require.Contains(t, invalidator2.userIDs, inviterA)
	})

	t.Run("Major #5: replay under merge-settlement monotonically clamps negative inviter balance", func(t *testing.T) {
		mergeCfg := &config.Config{Billing: config.BillingConfig{BalanceMergeSettlementEnabled: true}}
		liveCache := &liveBalanceAdjustmentCacheStub{}
		invalidator := &authCacheInvalidatorStub{}
		userRepo := &replayInviterUserRepoStub{
			users: map[int64]*User{
				targetID: {ID: targetID, SubsiteID: &subID, Role: RoleUser, Balance: 0},
				inviterA: {ID: inviterA, Balance: -4.5},
			},
		}
		repo := &optionAClawbackStubRepo{
			balResult: &SubsiteBalanceClawbackResult{
				UserID:                   targetID,
				DeductedAmount:           30,
				TargetSpendableBalance:   0,
				OwnerRefunded:            30,
				OnlineClawedBack:         30,
				ReplayAffectedInviterIDs: []int64{inviterA},
				IdempotentReplay:         true,
			},
		}
		subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
		consoleSvc := NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, nil, nil, &BillingCacheService{cfg: mergeCfg, cache: liveCache, userRepo: userRepo}, invalidator, nil)

		_, err := consoleSvc.ClawbackUserBalance(ctx, sub, ownerID, targetID, SubsiteBalanceClawbackInput{
			Amount: 30, Reason: "replay merge clamp", IdempotencyKey: "k-replay-merge-1",
		}, "127.0.0.1")
		require.NoError(t, err)
		require.Equal(t, 2, liveCache.setLowerCalls, "target + inviterA must both be clamped via SetUserBalanceIfLower")
		require.Equal(t, inviterA, liveCache.setLowerUserID)
		require.Contains(t, invalidator.userIDs, inviterA)
	})

	t.Run("Minor #10: Tier 1b RebateBalanceDeducted is logged in audit without double-deducting owner cache", func(t *testing.T) {
		mergeCfg := &config.Config{Billing: config.BillingConfig{BalanceMergeSettlementEnabled: true}}
		liveCache := &liveBalanceAdjustmentCacheStub{}
		invalidator := &authCacheInvalidatorStub{}
		repo := &optionAClawbackStubRepo{
			balResult: &SubsiteBalanceClawbackResult{
				UserID:                      targetID,
				DeductedAmount:              50,
				TargetSpendableBalance:      0,
				DebtOffset:                  49,
				OwnerRefunded:               1.0,
				OnlineClawedBack:            30,
				RebateReversed:              4.5,
				RebateBalanceDeducted:       2.5, // $1.5 offline owner + $1.0 online third-party inviter 55
				OnlineRebateBalanceDeducted: 1.0,
				OnlineRebateBalanceDeltas: []SubsiteClawbackBalanceDelta{
					{UserID: inviterA, Delta: -1.0},
				},
				IdempotentReplay: false,
			},
		}
		subSvc := NewSubsiteService(repo, nil, nil, nil, nil, nil)
		consoleSvc := NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, &BillingCacheService{cfg: mergeCfg, cache: liveCache}, invalidator, nil)

		_, err := consoleSvc.ClawbackUserBalance(ctx, sub, ownerID, targetID, SubsiteBalanceClawbackInput{
			Amount: 50, Reason: "tier1b audit + cache", IdempotencyKey: "k-tier1b-audit-1",
		}, "127.0.0.1")
		require.NoError(t, err)
		// Audit MUST include full $2.5 (Tier 1a $1.5 + Tier 1b $1.0).
		require.Len(t, repo.audits, 1)
		require.InDelta(t, 2.5, repo.audits[0].DetailJSON["rebate_balance_deducted"], 1e-9)
		// Under merge-settlement:
		//   - owner net delta = +1.0 - 1.5 = -0.5 (NOT -1.5, zero double deduction of inviterA's $1.0!)
		//   - inviterA delta = -1.0
		// Total DeductUserBalance calls = 2 (owner -0.5, inviterA -1.0).
		require.Equal(t, 2, liveCache.deductCalls)
		require.Contains(t, invalidator.userIDs, ownerID)
		require.Contains(t, invalidator.userIDs, inviterA)
	})
}

func TestSubsiteToTenant_WhiteLabelNeverExposesAllowOnlineBalanceClawback(t *testing.T) {
	sub := &Subsite{
		ID:                         12,
		OwnerUserID:                99,
		Status:                     SubsiteStatusActive,
		SiteName:                   "Partner Cloud",
		AllowOnlineBalanceClawback: true,
	}
	tenant := sub.ToTenant("partner.example.test", SubsiteDomainStatusActive)
	raw, err := json.Marshal(tenant)
	require.NoError(t, err)
	require.NotContains(t, string(raw), "allow_online_balance_clawback")
	require.NotContains(t, string(raw), "clawback")
}
