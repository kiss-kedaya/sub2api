package service

import (
	"context"
	"crypto/sha256"
	stdsql "database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/servertiming"
)

func (s *PaymentService) QueryAndFinalizeRefund(ctx context.Context, oid int64) (*RefundResult, error) {
	o, err := GetPaymentOrderByID(ctx, s.entClient, oid)
	if err != nil {
		return nil, infraerrors.NotFound("NOT_FOUND", "order not found")
	}
	if o.Status != OrderStatusRefundPending {
		return nil, infraerrors.BadRequest("INVALID_STATUS", "only refund pending orders can be finalized")
	}

	prov, err := s.getRefundProvider(ctx, o)
	if err != nil {
		return nil, fmt.Errorf("get refund provider: %w", err)
	}
	if err := validateProviderSnapshotMetadata(o, prov.ProviderKey(), providerMerchantIdentityMetadata(prov)); err != nil {
		s.writeAuditLog(ctx, o.ID, "REFUND_PROVIDER_METADATA_MISMATCH", "admin", map[string]any{
			"detail": err.Error(),
		})
		return nil, err
	}
	queryProvider, ok := prov.(payment.RefundQueryProvider)
	if !ok {
		return nil, infraerrors.BadRequest("REFUND_QUERY_UNSUPPORTED", "this payment provider does not support refund status query; please verify manually")
	}

	pendingDetail, err := s.latestRefundPendingDetail(ctx, oid)
	if err != nil {
		return nil, err
	}
	gatewayRefundAmount := calculateGatewayRefundAmount(o.Amount, o.PayAmount, o.RefundAmount, PaymentOrderCurrency(o))
	finishProviderCall := servertiming.ObserveDependency(ctx, "payment")
	resp, err := queryProvider.QueryRefund(ctx, payment.RefundQueryRequest{
		TradeNo:  o.PaymentTradeNo,
		OrderID:  o.OutTradeNo,
		RefundID: pendingDetail.RefundID,
		Amount:   formatGatewayRefundAmount(gatewayRefundAmount, o),
	})
	finishProviderCall()
	if err != nil {
		return nil, fmt.Errorf("query refund: %w", err)
	}
	if resp == nil {
		return nil, fmt.Errorf("query refund: payment refund response missing")
	}
	providerStatus := strings.TrimSpace(resp.Status)
	if providerStatus == payment.ProviderStatusFailed {
		return s.finalizeRefundFailed(ctx, o, pendingDetail, fmt.Errorf("payment refund failed: status %s", providerStatus))
	}
	if err := validateRefundProviderResponse(resp); err != nil {
		return nil, fmt.Errorf("query refund: %w", err)
	}

	plan := s.refundFinalizePlan(o)
	plan.PendingAuditID = pendingDetail.AuditID
	plan.RequirePendingAuditMatch = true
	if pendingDetail.PriorRefundedAmount > 0 {
		plan.PriorRefundedAmount = pendingDetail.PriorRefundedAmount
	}
	if aid := strings.TrimSpace(pendingDetail.AttemptID); aid != "" {
		plan.InstallmentID = aid
	}
	if cm := strings.TrimSpace(pendingDetail.ConsumedRollbackMarker); cm != "" {
		plan.ConsumedRollbackMarker = cm
	}
	if rid := refundResponseID(resp); rid != "" {
		plan.RefundEventID = rid
	} else if pendingDetail.RefundID != "" {
		plan.RefundEventID = pendingDetail.RefundID
	}
	deductAtFinalization := pendingDetail.applyToFinalizationPlan(plan)
	if deductAtFinalization && o.OrderType == payment.OrderTypeSubscription {
		early, dedErr := s.prepDeduct(ctx, o, plan, true)
		if dedErr != nil {
			return nil, fmt.Errorf("prepare subscription deduction: %w", dedErr)
		}
		if early != nil {
			return early, nil
		}
	}
	switch providerStatus {
	case payment.ProviderStatusSuccess, payment.ProviderStatusRefunded:
		return s.finalizePendingRefundSuccessWithDeduction(ctx, plan, deductAtFinalization)
	case payment.ProviderStatusPending:
		s.writeRepeatableAuditLog(ctx, oid, "REFUND_QUERY_PENDING", "admin", resp.RefundID, map[string]any{"refundID": resp.RefundID})
		return &RefundResult{Success: false, Warning: "gateway refund is still pending confirmation"}, nil
	default:
		return nil, fmt.Errorf("query refund: payment refund returned unknown status: %s", providerStatus)
	}
}

// lockUserRowForRefundTx acquires a PostgreSQL row lock on users(id) BEFORE
// updating payment_orders so refund finalization shares the global
// users -> payment_orders lock order with CreateInvoiceRequestAtomic,
// preventing AB-BA deadlocks. On non-Postgres dialects (SQLite unit tests),
// FOR NO KEY UPDATE is not supported and the lock is skipped.
func lockUserRowForRefundTx(ctx context.Context, client *dbent.Client, tx *dbent.Tx, userID int64) error {
	if client == nil || tx == nil || userID <= 0 || clientDialect(client) != dbent.DialectPostgres {
		return nil
	}
	rows, err := tx.Client().QueryContext(ctx, `SELECT id FROM users WHERE id = $1 FOR NO KEY UPDATE`, userID)
	if err != nil {
		return fmt.Errorf("lock user row for refund: %w", err)
	}
	for rows.Next() {
		var id int64
		if scanErr := rows.Scan(&id); scanErr != nil {
			_ = rows.Close()
			return fmt.Errorf("scan locked user row for refund: %w", scanErr)
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("iterate locked user row for refund: %w", err)
	}
	return rows.Close()
}

func (s *PaymentService) finalizePendingRefundSuccessWithDeduction(ctx context.Context, p *RefundPlan, deductAtFinalization bool) (_ *RefundResult, err error) {
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin refund finalization: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	txCtx := dbent.NewTxContext(ctx, tx)

	if p != nil && p.Order != nil {
		if err = lockUserRowForRefundTx(txCtx, s.entClient, tx, p.Order.UserID); err != nil {
			return nil, err
		}
	}

	claimArgs := []any{OrderStatusRefunding, time.Now().UTC(), p.OrderID, OrderStatusRefundPending}
	claimSQL := `UPDATE payment_orders SET status = $1, updated_at = $2 WHERE id = $3 AND status = $4`
	if p.RequirePendingAuditMatch && p.Order != nil {
		claimArgs = append(claimArgs, p.Order.RefundAmount)
		claimSQL += ` AND refund_amount = $5`
	}
	claimed, err := paymentExecRowsAffected(txCtx, tx, claimSQL, claimArgs...)
	if err != nil {
		return nil, fmt.Errorf("claim pending refund: %w", err)
	}
	if claimed == 0 {
		return nil, infraerrors.Conflict("CONFLICT", "order status changed")
	}
	if p.RequirePendingAuditMatch {
		currentPendingAuditID, checkErr := latestPendingRefundAuditID(txCtx, tx.Client(), p.OrderID)
		if checkErr != nil {
			err = fmt.Errorf("verify pending refund installment: %w", checkErr)
			return nil, err
		}
		if currentPendingAuditID != p.PendingAuditID {
			err = infraerrors.Conflict("CONFLICT", "pending refund installment changed")
			return nil, err
		}
	}

	var balanceMutation LedgerBalanceResult
	if deductAtFinalization {
		balanceMutation, err = s.applyRefundFinalDeduction(txCtx, p)
		if err != nil {
			return nil, err
		}
	}
	result, heldSync, err := s.markRefundOkTx(txCtx, tx.Client(), p)
	if err != nil {
		return nil, err
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit refund finalization: %w", err)
	}
	s.runRefundSuccessPostCommit(ctx, p, balanceMutation, heldSync)
	return result, nil
}

func (s *PaymentService) refundFinalizePlan(o *PaymentOrder) *RefundPlan {
	refundAmount := o.RefundAmount
	reason := strings.TrimSpace(psStringValue(o.RefundReason))
	if reason == "" {
		reason = fmt.Sprintf("refund order:%d", o.ID)
	}
	deductionType := payment.DeductionTypeBalance
	if o.OrderType == payment.OrderTypeSubscription {
		deductionType = payment.DeductionTypeSubscription
	}
	return &RefundPlan{
		OrderID:       o.ID,
		Order:         o,
		RefundAmount:  refundAmount,
		GatewayAmount: calculateGatewayRefundAmount(o.Amount, o.PayAmount, refundAmount, PaymentOrderCurrency(o)),
		Reason:        reason,
		Force:         o.ForceRefund,
		DeductBalance: true,
		DeductionType: deductionType,
		BalanceToDeduct: func() float64 {
			if o.OrderType == payment.OrderTypeBalance {
				return refundAmount
			}
			return 0
		}(),
	}
}

func (s *PaymentService) applyRefundFinalDeduction(ctx context.Context, p *RefundPlan) (LedgerBalanceResult, error) {
	var balRes LedgerBalanceResult
	if p.DeductionType == payment.DeductionTypeBalance && p.BalanceToDeduct > 0 {
		var err error
		balRes, err = s.ledger().DebitAvailableBalance(ctx, p.Order.UserID, p.BalanceToDeduct, "payment-refund-final-deduct")
		if err != nil {
			return LedgerBalanceResult{}, fmt.Errorf("deduction: %w", err)
		}
		if balRes.AppliedDelta < 0 {
			p.BalanceToDeduct = -balRes.AppliedDelta
		} else {
			p.BalanceToDeduct = 0
		}
	}
	if p.DeductionType == payment.DeductionTypeSubscription && p.SubDaysToDeduct > 0 && p.SubscriptionID > 0 {
		if _, err := s.subscriptionSvc.ExtendSubscription(ctx, p.SubscriptionID, -p.SubDaysToDeduct); err != nil {
			if errors.Is(err, ErrAdjustWouldExpire) {
				if revokeErr := s.subscriptionSvc.RevokeSubscription(ctx, p.SubscriptionID); revokeErr != nil {
					return LedgerBalanceResult{}, fmt.Errorf("revoke subscription: %w", revokeErr)
				}
				p.SubscriptionRevoked = true
			} else {
				return LedgerBalanceResult{}, fmt.Errorf("deduct subscription days: %w", err)
			}
		}
	}
	return balRes, nil
}

func (s *PaymentService) finalizeRefundFailed(ctx context.Context, o *PaymentOrder, pendingDetail refundPendingAuditDetail, gErr error) (_ *RefundResult, err error) {
	plan := s.refundFinalizePlan(o)
	releaseRetained := pendingDetail.applyRetainedDeduction(plan)

	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin refund failure finalization: %w", err)
	}
	defer func() {
		if err != nil {
			_ = tx.Rollback()
		}
	}()
	txCtx := dbent.NewTxContext(ctx, tx)

	if o != nil {
		if err = lockUserRowForRefundTx(txCtx, s.entClient, tx, o.UserID); err != nil {
			return nil, err
		}
	}

	claimed, err := paymentExecRowsAffected(
		txCtx, tx,
		`UPDATE payment_orders SET status = $1, updated_at = $2 WHERE id = $3 AND status = $4 AND refund_amount = $5`,
		OrderStatusRefunding, time.Now().UTC(), o.ID, OrderStatusRefundPending, o.RefundAmount,
	)
	if err != nil {
		return nil, fmt.Errorf("claim failed pending refund: %w", err)
	}
	if claimed == 0 {
		return nil, infraerrors.Conflict("CONFLICT", "order status changed")
	}
	currentPendingAuditID, checkErr := latestPendingRefundAuditID(txCtx, tx.Client(), o.ID)
	if checkErr != nil {
		err = fmt.Errorf("verify pending refund installment: %w", checkErr)
		return nil, err
	}
	if currentPendingAuditID != pendingDetail.AuditID {
		err = infraerrors.Conflict("CONFLICT", "pending refund installment changed")
		return nil, err
	}

	var (
		releasedBalance LedgerBalanceResult
		heldReleased    float64
	)
	if releaseRetained {
		if plan.DeductionType == payment.DeductionTypeBalance && plan.BalanceToDeduct > 0 {
			releasedBalance, err = s.ledger().CreditBalanceAdjustment(txCtx, o.UserID, plan.BalanceToDeduct, "payment-refund-failed-release")
			if err != nil {
				if !errors.Is(err, ErrUserNotFound) && !errors.Is(err, stdsql.ErrNoRows) {
					return nil, fmt.Errorf("release retained refund balance: %w", err)
				}
				credited, fallbackErr := creditSoftDeletedUserBalanceForRefundTx(txCtx, tx.Client(), o.UserID, normalizeRefundHoldDecimal(plan.BalanceToDeduct))
				if fallbackErr != nil {
					return nil, fmt.Errorf("release retained refund balance for soft-deleted user: %w", fallbackErr)
				}
				releasedBalance = LedgerBalanceResult{
					UserID:       o.UserID,
					AppliedDelta: credited,
					EventID:      newLiveBalanceAdjustmentEventID("payment-refund-failed-release"),
				}
			}
		}
		if plan.DeductionType == payment.DeductionTypeSubscription && plan.SubscriptionID > 0 && (plan.SubscriptionRevoked || plan.SubDaysToDeduct > 0) {
			if plan.SubscriptionRevoked {
				// RevokeSubscription soft-deleted the subscription without
				// shortening ExpiresAt; restore it directly without adding days.
				if err = s.restoreRevokedSubscriptionForRefund(txCtx, plan.SubscriptionID); err != nil {
					return nil, fmt.Errorf("release retained revoked refund subscription: %w", err)
				}
			} else {
				if _, err = s.subscriptionSvc.ExtendSubscription(txCtx, plan.SubscriptionID, plan.SubDaysToDeduct); err != nil {
					return nil, fmt.Errorf("release retained refund subscription: %w", err)
				}
			}
		}
	}
	if o != nil && o.OrderType == payment.OrderTypeBalance {
		if heldDec := normalizeRefundHoldDecimal(pendingDetail.HeldBalanceAmount); heldDec.IsPositive() {
			if err = releaseUserHeldBalanceForRefundTx(txCtx, tx.Client(), o.UserID, heldDec); err != nil {
				return nil, fmt.Errorf("release held refund balance on async failure: %w", err)
			}
			heldReleased, _ = heldDec.Float64()
		}
	}

	now := time.Now().UTC()
	nextStatus := OrderStatusRefundFailed
	nextRefundAmount := 0.0
	if pendingDetail.PriorRefundedAmount > 0 {
		nextStatus = OrderStatusPartiallyRefunded
		nextRefundAmount = pendingDetail.PriorRefundedAmount
	}
	if _, err = tx.ExecContext(
		txCtx,
		`UPDATE payment_orders
		 SET status = $1, refund_amount = $2, failed_at = $3, failed_reason = $4, updated_at = $5
		 WHERE id = $6`,
		nextStatus, nextRefundAmount, now, preserveSubsiteDriftFailedReason(o, psErrMsg(gErr)), now, o.ID,
	); err != nil {
		return nil, fmt.Errorf("mark refund failed: %w", err)
	}
	balanceReleased := 0.0
	subscriptionDaysReleased := 0
	if releaseRetained {
		balanceReleased = plan.BalanceToDeduct
		subscriptionDaysReleased = plan.SubDaysToDeduct
	}
	failPayload := map[string]any{
		"detail":                   psErrMsg(gErr),
		"deductionState":           pendingDetail.DeductionState,
		"balanceReleased":          balanceReleased,
		"subscriptionDaysReleased": subscriptionDaysReleased,
		"providerFailed":           true,
	}
	if heldReleased > 0 {
		failPayload["heldBalanceReleased"] = heldReleased
	}
	if releaseRetained && plan.SubscriptionRevoked {
		failPayload["subscriptionRestored"] = true
	}
	if aid := strings.TrimSpace(pendingDetail.AttemptID); aid != "" {
		failPayload["attemptID"] = aid
	}
	if cm := strings.TrimSpace(pendingDetail.ConsumedRollbackMarker); cm != "" {
		failPayload["consumedRollbackMarker"] = cm
	}
	detailJSON, err := json.Marshal(failPayload)
	if err != nil {
		return nil, fmt.Errorf("marshal refund failure audit: %w", err)
	}
	failedAction, err := resolveUniquePaymentAuditAction(txCtx, tx.Client(), o.ID, "REFUND_FAILED", pendingDetail.RefundID)
	if err != nil {
		return nil, fmt.Errorf("resolve refund failure audit action: %w", err)
	}
	if _, err = CreatePaymentAuditLog(txCtx, tx, &PaymentAuditLog{
		OrderID:  strconv.FormatInt(o.ID, 10),
		Action:   failedAction,
		Detail:   string(detailJSON),
		Operator: "admin",
	}); err != nil {
		return nil, fmt.Errorf("write refund failure audit: %w", err)
	}
	if err = tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit refund failure finalization: %w", err)
	}
	var postSteps []LedgerPostCommitStep
	if releasedBalance.AppliedDelta != 0 {
		postSteps = append(postSteps, releasedBalance.PostCommitSyncStep(s.ledger(), "refund-failed-balance-release-sync"))
	}
	if heldReleased > 0 && o != nil {
		heldSync := LedgerBalanceResult{
			UserID:       o.UserID,
			AppliedDelta: heldReleased,
			EventID:      newLiveBalanceAdjustmentEventID("payment-refund-failed-held-release"),
		}
		postSteps = append(postSteps, heldSync.PostCommitSyncStep(s.ledger(), "refund-failed-held-balance-release-sync"))
	}
	if len(postSteps) > 0 {
		s.ledger().RunPostCommitSettlement(ctx, postSteps...)
	}
	var failUserID int64
	if o != nil {
		failUserID = o.UserID
		if releasedBalance.AppliedDelta != 0 || heldReleased > 0 {
			s.notifyUserBalanceChanged(o.UserID)
		}
	}
	return &RefundResult{UserID: failUserID, Success: false, Warning: "gateway refund failed: " + psErrMsg(gErr)}, nil
}

type refundPendingAuditDetail struct {
	AuditID                int64   `json:"-"`
	RefundID               string  `json:"refundID"`
	AttemptID              string  `json:"attemptID"`
	ConsumedRollbackMarker string  `json:"consumedRollbackMarker"`
	PriorRefundedAmount    float64 `json:"priorRefundedAmount"`
	DeductionState         string  `json:"deductionState"`
	BalanceDeducted        float64 `json:"balanceDeducted"`
	HeldBalanceAmount      float64 `json:"heldBalanceAmount"`
	HeldBalanceToConsume   float64 `json:"heldBalanceToConsume"`
	HeldBalanceToRelease   float64 `json:"heldBalanceToRelease"`
	SubDaysDeducted        int     `json:"subDaysDeducted"`
	SubscriptionID         int64   `json:"subscriptionID"`
	SubscriptionRevoked    bool    `json:"subscriptionRevoked"`
	BalanceRolledBack      float64 `json:"balanceRolledBack"`
	SubDaysRolledBack      int     `json:"subDaysRolledBack"`
	DeductionRollbackOK    *bool   `json:"deductionRollbackOK"`
}

const refundDeductionStateRetained = "retained"

func (d refundPendingAuditDetail) applyHeldBalance(p *RefundPlan) {
	if p == nil {
		return
	}
	held := normalizeRefundHoldAmount(d.HeldBalanceAmount)
	if held <= 0 {
		p.HeldBalanceAmount = 0
		p.HeldBalanceToConsume = 0
		p.HeldBalanceToRelease = 0
		return
	}
	consume := normalizeRefundHoldAmount(d.HeldBalanceToConsume)
	release := normalizeRefundHoldAmount(d.HeldBalanceToRelease)
	if consume == 0 && release == 0 {
		consume = normalizeRefundHoldAmount(math.Min(held, p.RefundAmount))
		release = normalizeRefundHoldAmount(held - consume)
	} else {
		if consume > held {
			consume = held
		}
		release = normalizeRefundHoldAmount(held - consume)
	}
	p.HeldBalanceAmount = held
	p.HeldBalanceToConsume = consume
	p.HeldBalanceToRelease = release
}

func (d refundPendingAuditDetail) applyToFinalizationPlan(p *RefundPlan) bool {
	if d.applyRetainedDeduction(p) {
		return false
	}
	d.applyHeldBalance(p)
	if d.DeductionRollbackOK != nil && *d.DeductionRollbackOK {
		p.BalanceToDeduct = math.Max(0, d.BalanceRolledBack)
		p.SubDaysToDeduct = max(0, d.SubDaysRolledBack)
		if p.DeductionType == payment.DeductionTypeSubscription {
			return p.SubDaysToDeduct > 0
		}
		return p.BalanceToDeduct > 0
	}

	// Missing or malformed legacy audit data cannot prove that funds were
	// released. Prefer retaining the existing deduction over charging twice.
	p.BalanceToDeduct = 0
	p.SubDaysToDeduct = 0
	p.SubscriptionID = 0
	p.SubscriptionRevoked = false
	return false
}

func (d refundPendingAuditDetail) applyRetainedDeduction(p *RefundPlan) bool {
	retained := strings.EqualFold(strings.TrimSpace(d.DeductionState), refundDeductionStateRetained) ||
		(d.DeductionRollbackOK != nil && !*d.DeductionRollbackOK)
	if !retained {
		return false
	}
	p.BalanceToDeduct = d.BalanceDeducted
	p.SubDaysToDeduct = d.SubDaysDeducted
	p.SubscriptionID = d.SubscriptionID
	p.SubscriptionRevoked = d.SubscriptionRevoked
	d.applyHeldBalance(p)
	return true
}

func latestPendingRefundAuditID(ctx context.Context, client *dbent.Client, oid int64) (int64, error) {
	if client == nil || oid <= 0 {
		return 0, nil
	}
	actionWhere, actionArgs := paymentAuditActionFamiliesWhere(2, "REFUND_PENDING")
	args := make([]any, 0, 1+len(actionArgs))
	args = append(args, strconv.FormatInt(oid, 10))
	args = append(args, actionArgs...)
	logEntry, err := querySinglePaymentAuditLog(
		ctx, client,
		`SELECT `+paymentAuditLogColumns+` FROM payment_audit_logs WHERE order_id = $1 AND `+actionWhere+` ORDER BY created_at DESC, id DESC LIMIT 1`,
		args...,
	)
	if err != nil {
		if IsPaymentSQLNotFound(err) {
			return 0, nil
		}
		return 0, err
	}
	if logEntry == nil {
		return 0, nil
	}
	return logEntry.ID, nil
}

func (s *PaymentService) latestRefundPendingDetail(ctx context.Context, oid int64) (refundPendingAuditDetail, error) {
	actionWhere, actionArgs := paymentAuditActionFamiliesWhere(2, "REFUND_PENDING")
	args := make([]any, 0, 1+len(actionArgs))
	args = append(args, strconv.FormatInt(oid, 10))
	args = append(args, actionArgs...)
	logEntry, err := querySinglePaymentAuditLog(
		ctx, s.entClient,
		`SELECT `+paymentAuditLogColumns+` FROM payment_audit_logs WHERE order_id = $1 AND `+actionWhere+` ORDER BY created_at DESC, id DESC LIMIT 1`,
		args...,
	)
	if err != nil {
		if IsPaymentSQLNotFound(err) {
			return refundPendingAuditDetail{}, nil
		}
		return refundPendingAuditDetail{}, fmt.Errorf("read pending refund audit: %w", err)
	}
	if logEntry == nil {
		return refundPendingAuditDetail{}, nil
	}
	detail := refundPendingAuditDetail{}
	_ = json.Unmarshal([]byte(logEntry.Detail), &detail)
	detail.AuditID = logEntry.ID
	detail.RefundID = strings.TrimSpace(detail.RefundID)
	detail.AttemptID = strings.TrimSpace(detail.AttemptID)
	detail.ConsumedRollbackMarker = strings.TrimSpace(detail.ConsumedRollbackMarker)
	return detail, nil
}

// runRefundSuccessPostCommit orchestrates all post-commit settlement steps
// after a refund order commit succeeds through LedgerService.
func (s *PaymentService) runRefundSuccessPostCommit(ctx context.Context, p *RefundPlan, balanceMutations ...LedgerBalanceResult) {
	steps := []LedgerPostCommitStep{
		s.affiliateRebateReversalStep(p),
		s.subsiteCommissionReversalStep(p),
	}
	syncedAuthForUser := false
	for _, balanceMutation := range balanceMutations {
		if balanceMutation.AppliedDelta != 0 {
			steps = append(steps, balanceMutation.PostCommitSyncStep(s.ledger(), "refund-final-balance-sync"))
			if p != nil && p.Order != nil && balanceMutation.UserID == p.Order.UserID {
				syncedAuthForUser = true
			}
		}
	}
	if !syncedAuthForUser && p != nil && p.Order != nil && normalizeRefundHoldAmount(p.HeldBalanceAmount) > 0 {
		uid := p.Order.UserID
		steps = append(steps, LedgerPostCommitStep{
			Name:    "refund-held-auth-cache-invalidate",
			Timeout: liveBalanceAdjustmentTimeout,
			Run: func(invCtx context.Context) error {
				s.ledger().InvalidateUserAuthCache(invCtx, uid)
				return nil
			},
		})
	}
	s.ledger().RunPostCommitSettlement(ctx, steps...)
	if p != nil && p.Order != nil && (syncedAuthForUser || normalizeRefundHoldAmount(p.HeldBalanceAmount) > 0 || p.BalanceToDeduct > 0) {
		s.notifyUserBalanceChanged(p.Order.UserID)
	}
}

// reverseAffiliateRebateForRefund claws back the inviter's rebate for the
// cumulative refunded proportion of the order. Failures are audited, never fail
// the refund (the money already moved; failing here would leave the order half-settled).
func (s *PaymentService) reverseAffiliateRebateForRefund(ctx context.Context, p *RefundPlan) {
	s.ledger().RunPostCommitSettlement(ctx, s.affiliateRebateReversalStep(p))
}

func (s *PaymentService) affiliateRebateReversalStep(p *RefundPlan) LedgerPostCommitStep {
	if s == nil || s.affiliateService == nil || p == nil || p.Order == nil || p.Order.Amount <= 0 || p.RefundAmount <= 0 {
		return LedgerPostCommitStep{}
	}
	priorRefunded := refundPlanPriorRefunded(p)
	cumulativeRefunded := priorRefunded + p.RefundAmount
	baseRatio := cumulativeRefunded / p.Order.Amount
	if baseRatio <= 0 {
		return LedgerPostCommitStep{}
	}
	if baseRatio > 1 {
		baseRatio = 1
	}
	effectiveRatio := baseRatio
	effectiveSeed := fmt.Sprintf("%s|%.8f", p.RefundEventID, effectiveRatio)
	return LedgerPostCommitStep{
		Name:        "affiliate-rebate-reversal",
		Timeout:     paymentMoneyContextTimeout,
		MaxAttempts: 1,
		Run: func(rebateCtx context.Context) error {
			ratio, err := cumulativeOrderRebateReversalRatio(rebateCtx, s.entClient, p.OrderID, p.Order.Amount, cumulativeRefunded)
			if err != nil {
				return err
			}
			effectiveRatio = ratio
			effectiveSeed = fmt.Sprintf("%s|%.8f", p.RefundEventID, ratio)
			detail, err := s.affiliateService.ReverseInviteRebateForOrderDetailed(rebateCtx, p.OrderID, ratio)
			if err != nil {
				return err
			}
			if detail.TotalReversed > 0 {
				auditDetail := map[string]any{
					"amount":          detail.TotalReversed,
					"ratio":           ratio,
					"quotaDeducted":   detail.QuotaDeducted,
					"frozenDeducted":  detail.FrozenDeducted,
					"balanceDeducted": detail.BalanceDeducted,
				}
				if detail.InviterID > 0 {
					auditDetail["inviterID"] = detail.InviterID
				}
				if detail.SubsiteID != nil && *detail.SubsiteID > 0 {
					auditDetail["subsiteID"] = *detail.SubsiteID
				}
				if detail.OwnerCommissionRefunded > 0 {
					auditDetail["ownerCommissionRefunded"] = detail.OwnerCommissionRefunded
				}
				if detail.OwnerBalanceRefunded > 0 {
					auditDetail["ownerBalanceRefunded"] = detail.OwnerBalanceRefunded
				}
				s.writeRepeatableAuditLog(rebateCtx, p.OrderID, "AFFILIATE_REBATE_REVERSED", "system", effectiveSeed, auditDetail)
				return nil
			}
			if detail.Accrued > 0 || detail.InviterID > 0 {
				reason := "no_deductible_balance"
				if detail.Accrued > 0 && detail.AlreadyReversed >= math.Min(detail.Accrued, roundTo(detail.Accrued*ratio, 8))-1e-9 {
					reason = "already_reversed"
				}
				auditDetail := map[string]any{
					"ratio":           ratio,
					"reason":          reason,
					"accrued":         detail.Accrued,
					"alreadyReversed": detail.AlreadyReversed,
				}
				if detail.InviterID > 0 {
					auditDetail["inviterID"] = detail.InviterID
				}
				s.writeRepeatableAuditLog(rebateCtx, p.OrderID, "AFFILIATE_REBATE_REVERSAL_SKIPPED", "system", effectiveSeed, auditDetail)
			}
			return nil
		},
		OnFailure: func(rebateCtx context.Context, err error) {
			s.writeRepeatableAuditLog(rebateCtx, p.OrderID, "AFFILIATE_REBATE_REVERSAL_FAILED", "system", effectiveSeed, map[string]any{
				"error": psErrMsg(err),
				"ratio": effectiveRatio,
			})
		},
	}
}

// reverseSubsiteCommissionForRefund proportionally claws back frozen (or thawed -> debt)
// subsite spread commission when a subsite user's recharge order is refunded.
func (s *PaymentService) reverseSubsiteCommissionForRefund(ctx context.Context, p *RefundPlan) {
	s.ledger().RunPostCommitSettlement(ctx, s.subsiteCommissionReversalStep(p))
}

func (s *PaymentService) subsiteCommissionReversalStep(p *RefundPlan) LedgerPostCommitStep {
	if s == nil || s.subsiteService == nil || p == nil || p.Order == nil || p.Order.Amount <= 0 || p.RefundAmount <= 0 {
		return LedgerPostCommitStep{}
	}
	// N-2: Because SumUserEarnedSpreadSince returns the remaining unreversed spread,
	// compute the proportion against the remaining refundable order amount
	// (Order.Amount - PriorRefundedAmount) rather than the original total Order.Amount,
	// guaranteeing multi-partial refunds (e.g. 2x50%, 4x25%) cumulatively reverse 100%.
	priorRefunded := refundPlanPriorRefunded(p)
	cumulativeRefunded := priorRefunded + p.RefundAmount
	cumulativeRatio := cumulativeRefunded / p.Order.Amount
	if cumulativeRatio <= 0 {
		return LedgerPostCommitStep{}
	}
	if cumulativeRatio > 1 {
		cumulativeRatio = 1
	}
	remainingOrderAmount := p.Order.Amount - priorRefunded
	var remainingRatio float64
	if remainingOrderAmount <= 0 {
		remainingRatio = 1
	} else {
		remainingRatio = p.RefundAmount / remainingOrderAmount
	}
	if remainingRatio <= 0 {
		return LedgerPostCommitStep{}
	}
	if remainingRatio > 1 {
		remainingRatio = 1
	}
	// Build a refund-event-unique idempotency key so two equal-amount partial refunds
	// on the same order never collide on uq_subsite_commission_ledger_source, while
	// replaying the exact same refund event remains idempotent.
	refID := buildSubsiteRefundReversalRefID(p)
	note := fmt.Sprintf("payment refund order #%d", p.OrderID)
	effectiveCumulativeRatio := cumulativeRatio
	return LedgerPostCommitStep{
		Name:        "subsite-commission-reversal",
		Timeout:     paymentMoneyContextTimeout,
		MaxAttempts: 1,
		Run: func(subsiteCtx context.Context) error {
			mergedRatio, err := cumulativeOrderRebateReversalRatio(subsiteCtx, s.entClient, p.OrderID, p.Order.Amount, cumulativeRefunded)
			if err != nil {
				return err
			}
			effectiveCumulativeRatio = mergedRatio
			reversed, err := s.subsiteService.ReverseCommissionForRefundOrderCumulative(
				subsiteCtx, p.Order.UserID, p.Order.SubsiteID, p.OrderID, mergedRatio, remainingRatio, p.RefundAmount, p.Order.CreatedAt, refID, note,
			)
			if err != nil {
				return err
			}
			if reversed > 0 {
				s.writeRepeatableAuditLog(subsiteCtx, p.OrderID, "SUBSITE_COMMISSION_REVERSED", "system", refID, map[string]any{"amount": reversed, "ratio": mergedRatio})
				s.ledger().InvalidateUserAuthCache(subsiteCtx, p.Order.UserID)
			}
			return nil
		},
		OnFailure: func(subsiteCtx context.Context, err error) {
			s.writeRepeatableAuditLog(subsiteCtx, p.OrderID, "SUBSITE_COMMISSION_REVERSAL_FAILED", "system", refID, map[string]any{"error": psErrMsg(err), "ratio": effectiveCumulativeRatio})
		},
	}
}

func buildSubsiteRefundReversalRefID(p *RefundPlan) string {
	deltaStr := strconv.FormatFloat(p.RefundAmount, 'f', 4, 64)
	instID := strings.TrimSpace(p.InstallmentID)
	eventID := strings.TrimSpace(p.RefundEventID)
	var refID string
	switch {
	case instID != "" && eventID != "" && eventID != instID:
		refID = fmt.Sprintf("refund:order:%d:ev:%s:inst:%s:delta:%s", p.OrderID, eventID, instID, deltaStr)
	case instID != "":
		refID = fmt.Sprintf("refund:order:%d:inst:%s:delta:%s", p.OrderID, instID, deltaStr)
	case eventID != "":
		refID = fmt.Sprintf("refund:order:%d:ev:%s:delta:%s", p.OrderID, eventID, deltaStr)
	case p.Order != nil && p.Order.RefundAt != nil && !p.Order.RefundAt.IsZero():
		refID = fmt.Sprintf("refund:order:%d:at:%d:delta:%s", p.OrderID, p.Order.RefundAt.UnixNano(), deltaStr)
	default:
		cumRefunded := p.PriorRefundedAmount + p.RefundAmount
		refID = fmt.Sprintf("refund:order:%d:cum:%s:delta:%s", p.OrderID, strconv.FormatFloat(cumRefunded, 'f', 4, 64), deltaStr)
	}
	// Keep within subsite_commission_ledger.source_ref_id VARCHAR(160).
	if len(refID) > 160 {
		sum := sha256.Sum256([]byte(refID))
		refID = fmt.Sprintf("refund:order:%d:h:%s", p.OrderID, hex.EncodeToString(sum[:]))
	}
	return refID
}
