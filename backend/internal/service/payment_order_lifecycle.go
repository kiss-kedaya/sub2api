package service

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/servertiming"
)

// --- Cancel & Expire ---

// Cancel rate limit configuration constants.
const (
	rateLimitUnitDay               = "day"
	rateLimitUnitMinute            = "minute"
	rateLimitUnitHour              = "hour"
	rateLimitModeFixed             = "fixed"
	checkPaidResultAlreadyPaid     = "already_paid"
	checkPaidResultPaidUnfulfilled = "paid_unfulfilled"
	checkPaidResultCancelled       = "cancelled"
	// checkPaidResultQueryFailed means the upstream status is unknown: the
	// order may already be paid, so expiry must not close it yet.
	checkPaidResultQueryFailed = "query_failed"

	pendingPaymentReconcileLimit = 20

	// paymentExpiryQueryRetryWindow bounds how long the expiry job keeps a
	// timed-out order pending while the upstream status query keeps failing.
	// After it the order expires anyway; a late success webhook still
	// recovers it.
	paymentExpiryQueryRetryWindow = time.Hour
)

type checkPaidOptions struct {
	cancelIfUnpaid bool
}

func (s *PaymentService) checkCancelRateLimit(ctx context.Context, userID int64, cfg *PaymentConfig) error {
	if !cfg.CancelRateLimitEnabled || cfg.CancelRateLimitMax <= 0 {
		return nil
	}
	windowStart := cancelRateLimitWindowStart(cfg)
	operator := fmt.Sprintf("user:%d", userID)
	count, err := paymentQueryCount(
		ctx, s.entClient,
		`SELECT COUNT(*) FROM payment_audit_logs WHERE action = $1 AND operator = $2 AND created_at >= $3`,
		"ORDER_CANCELLED", operator, windowStart.UTC(),
	)
	if err != nil {
		slog.Error("check cancel rate limit failed", "userID", userID, "error", err)
		return nil // fail open
	}
	if count >= cfg.CancelRateLimitMax {
		return infraerrors.TooManyRequests("CANCEL_RATE_LIMITED", "cancel rate limited").
			WithMetadata(map[string]string{
				"max":    strconv.Itoa(cfg.CancelRateLimitMax),
				"window": strconv.Itoa(cfg.CancelRateLimitWindow),
				"unit":   cfg.CancelRateLimitUnit,
			})
	}
	return nil
}

func cancelRateLimitWindowStart(cfg *PaymentConfig) time.Time {
	now := time.Now()
	w := cfg.CancelRateLimitWindow
	if w <= 0 {
		w = 1
	}
	unit := cfg.CancelRateLimitUnit
	if unit == "" {
		unit = rateLimitUnitDay
	}
	if cfg.CancelRateLimitMode == rateLimitModeFixed {
		switch unit {
		case rateLimitUnitMinute:
			t := now.Truncate(time.Minute)
			return t.Add(-time.Duration(w-1) * time.Minute)
		case rateLimitUnitDay:
			y, m, d := now.Date()
			t := time.Date(y, m, d, 0, 0, 0, 0, now.Location())
			return t.AddDate(0, 0, -(w - 1))
		default: // hour
			t := now.Truncate(time.Hour)
			return t.Add(-time.Duration(w-1) * time.Hour)
		}
	}
	// rolling window
	switch unit {
	case rateLimitUnitMinute:
		return now.Add(-time.Duration(w) * time.Minute)
	case rateLimitUnitDay:
		return now.AddDate(0, 0, -w)
	default: // hour
		return now.Add(-time.Duration(w) * time.Hour)
	}
}

func (s *PaymentService) CancelOrder(ctx context.Context, orderID, userID int64) (string, error) {
	o, err := GetPaymentOrderByID(ctx, s.entClient, orderID)
	if err != nil {
		return "", infraerrors.NotFound("NOT_FOUND", "order not found")
	}
	if o.UserID != userID {
		return "", infraerrors.Forbidden("FORBIDDEN", "no permission for this order")
	}
	if o.Status != OrderStatusPending {
		return "", infraerrors.BadRequest("INVALID_STATUS", "order cannot be cancelled in current status")
	}
	return s.cancelCore(ctx, o, OrderStatusCancelled, fmt.Sprintf("user:%d", userID), "user cancelled order")
}

func (s *PaymentService) AdminCancelOrder(ctx context.Context, orderID int64) (string, error) {
	o, err := GetPaymentOrderByID(ctx, s.entClient, orderID)
	if err != nil {
		return "", infraerrors.NotFound("NOT_FOUND", "order not found")
	}
	if o.Status != OrderStatusPending {
		return "", infraerrors.BadRequest("INVALID_STATUS", "order cannot be cancelled in current status")
	}
	return s.cancelCore(ctx, o, OrderStatusCancelled, "admin", "admin cancelled order")
}

func (s *PaymentService) cancelCore(ctx context.Context, o *PaymentOrder, fs, op, ad string) (string, error) {
	if o.PaymentTradeNo != "" || o.PaymentType != "" {
		switch s.checkPaid(ctx, o) {
		case checkPaidResultAlreadyPaid:
			return checkPaidResultAlreadyPaid, nil
		case checkPaidResultPaidUnfulfilled:
			if fs == OrderStatusExpired {
				return checkPaidResultPaidUnfulfilled, nil
			}
			return checkPaidResultAlreadyPaid, nil
		case checkPaidResultQueryFailed:
			if fs == OrderStatusCancelled {
				return "", infraerrors.Conflict("PAYMENT_STATUS_UNCERTAIN", "upstream payment status could not be confirmed as unpaid; please retry or wait for callback")
			}
			if fs == OrderStatusExpired && time.Since(o.ExpiresAt) < paymentExpiryQueryRetryWindow {
				return checkPaidResultQueryFailed, nil
			}
		}
	}
	c, err := paymentExecRowsAffected(
		ctx, s.entClient,
		`UPDATE payment_orders SET status = $1, updated_at = $2 WHERE id = $3 AND status = $4`,
		fs, time.Now().UTC(), o.ID, OrderStatusPending,
	)
	if err != nil {
		return "", fmt.Errorf("update order status: %w", err)
	}
	if c > 0 {
		auditAction := "ORDER_CANCELLED"
		if fs == OrderStatusExpired {
			auditAction = "ORDER_EXPIRED"
		}
		s.writeAuditLog(ctx, o.ID, auditAction, op, map[string]any{"detail": ad})
	}
	return checkPaidResultCancelled, nil
}

func (s *PaymentService) checkPaid(ctx context.Context, o *PaymentOrder) string {
	return s.checkPaidWithOptions(ctx, o, checkPaidOptions{cancelIfUnpaid: true})
}

func (s *PaymentService) reconcilePaid(ctx context.Context, o *PaymentOrder) string {
	return s.checkPaidWithOptions(ctx, o, checkPaidOptions{})
}

func (s *PaymentService) checkPaidWithOptions(ctx context.Context, o *PaymentOrder, opts checkPaidOptions) string {
	prov, err := s.getOrderProvider(ctx, o)
	if err != nil {
		// The provider could not be constructed (missing/undecryptable config,
		// disallowed apiBase host, ambiguous legacy binding, ...). That says
		// nothing about whether the customer already paid upstream, so report
		// the status as unknown instead of "unpaid": callers must not cancel or
		// expire a possibly-paid order on a local configuration failure.
		slog.Warn("resolve order provider failed; upstream status unknown", "orderID", o.ID, "error", err)
		return checkPaidResultQueryFailed
	}
	queryRef := paymentOrderQueryReference(o, prov)
	if queryRef == "" {
		return ""
	}
	finishProviderCall := servertiming.ObserveDependency(ctx, "payment")
	resp, err := prov.QueryOrder(ctx, queryRef)
	finishProviderCall()
	if err != nil || resp == nil {
		slog.Warn("query upstream failed", "orderID", o.ID, "error", err)
		return checkPaidResultQueryFailed
	}
	if resp.Status == payment.ProviderStatusPaid {
		if !isValidProviderAmount(resp.Amount) {
			s.writeAuditLog(ctx, o.ID, "PAYMENT_INVALID_AMOUNT", prov.ProviderKey(), map[string]any{
				"expected": o.PayAmount,
				"paid":     resp.Amount,
				"tradeNo":  resp.TradeNo,
				"queryRef": queryRef,
			})
			slog.Warn("query upstream returned invalid paid amount", "orderID", o.ID, "queryRef", queryRef, "paid", resp.Amount)
			retriedResp, retryOK := requeryPaidOrderOnce(ctx, prov, queryRef)
			if !retryOK {
				// Upstream reported PAID without a valid positive amount (e.g. EPUSDT status endpoint).
				// Treat as query_failed so expiry/cancel never falsely marks a paid order unpaid or closes it.
				return checkPaidResultQueryFailed
			}
			resp = retriedResp
		}
		notificationTradeNo := o.PaymentTradeNo
		if upstreamTradeNo := strings.TrimSpace(resp.TradeNo); paymentOrderShouldPersistUpstreamTradeNo(queryRef, upstreamTradeNo, notificationTradeNo) {
			if _, updateErr := s.entClient.ExecContext(
				ctx,
				`UPDATE payment_orders SET payment_trade_no = $1, updated_at = $2 WHERE id = $3`,
				upstreamTradeNo, time.Now().UTC(), o.ID,
			); updateErr != nil {
				slog.Error("persist upstream trade no during checkPaid failed", "orderID", o.ID, "tradeNo", upstreamTradeNo, "error", updateErr)
			} else {
				o.PaymentTradeNo = upstreamTradeNo
			}
			notificationTradeNo = upstreamTradeNo
		}
		if err := s.HandlePaymentNotification(ctx, &payment.PaymentNotification{TradeNo: notificationTradeNo, OrderID: o.OutTradeNo, Amount: resp.Amount, Status: payment.ProviderStatusSuccess, Metadata: resp.Metadata}, prov.ProviderKey()); err != nil {
			slog.Error("fulfillment failed during checkPaid", "orderID", o.ID, "error", err)
			// Upstream confirmed payment so callers must not cancel or expire the order,
			// while reconciliation must not count an unfulfilled order as recovered.
			return checkPaidResultPaidUnfulfilled
		}
		return checkPaidResultAlreadyPaid
	}
	if !opts.cancelIfUnpaid {
		return ""
	}
	if cp, ok := prov.(payment.CancelableProvider); ok {
		finishProviderCall := servertiming.ObserveDependency(ctx, "payment")
		_ = cp.CancelPayment(ctx, queryRef)
		finishProviderCall()
	}
	return ""
}

func requeryPaidOrderOnce(ctx context.Context, prov payment.Provider, queryRef string) (*payment.QueryOrderResponse, bool) {
	if prov == nil || strings.TrimSpace(queryRef) == "" {
		return nil, false
	}
	finishProviderCall := servertiming.ObserveDependency(ctx, "payment")
	resp, err := prov.QueryOrder(ctx, queryRef)
	finishProviderCall()
	if err != nil {
		slog.Warn("query upstream retry failed", "queryRef", queryRef, "error", err)
		return nil, false
	}
	if resp == nil || resp.Status != payment.ProviderStatusPaid || !isValidProviderAmount(resp.Amount) {
		return nil, false
	}
	return resp, true
}

func paymentOrderQueryReference(order *PaymentOrder, prov payment.Provider) string {
	if order == nil {
		return ""
	}

	providerKey := ""
	if prov != nil {
		providerKey = strings.TrimSpace(prov.ProviderKey())
	}
	if providerKey == "" {
		if snapshot := psOrderProviderSnapshot(order); snapshot != nil {
			providerKey = strings.TrimSpace(snapshot.ProviderKey)
		}
	}
	if providerKey == "" {
		providerKey = strings.TrimSpace(psStringValue(order.ProviderKey))
	}
	if providerKey == "" {
		providerKey = strings.TrimSpace(order.PaymentType)
	}

	switch payment.GetBasePaymentType(providerKey) {
	case payment.TypeAlipay, payment.TypeEasyPay, payment.TypeWxpay:
		return strings.TrimSpace(order.OutTradeNo)
	default:
		if tradeNo := strings.TrimSpace(order.PaymentTradeNo); tradeNo != "" {
			return tradeNo
		}
		return strings.TrimSpace(order.OutTradeNo)
	}
}

func paymentOrderShouldPersistUpstreamTradeNo(queryRef, upstreamTradeNo, currentTradeNo string) bool {
	upstreamTradeNo = strings.TrimSpace(upstreamTradeNo)
	if upstreamTradeNo == "" {
		return false
	}
	if strings.EqualFold(upstreamTradeNo, strings.TrimSpace(currentTradeNo)) {
		return false
	}
	if strings.EqualFold(upstreamTradeNo, strings.TrimSpace(queryRef)) {
		return false
	}
	return true
}

// VerifyOrderByOutTradeNo actively queries the upstream provider to check
// if a payment was made, and processes it if so. This handles the case where
// the provider's notify callback was missed (e.g. EasyPay popup mode).
func (s *PaymentService) VerifyOrderByOutTradeNo(ctx context.Context, outTradeNo string, userID int64) (*PaymentOrder, error) {
	outTradeNo, err := normalizeOrderLookupOutTradeNo(outTradeNo)
	if err != nil {
		return nil, err
	}
	o, err := GetPaymentOrderByOutTradeNo(ctx, s.entClient, outTradeNo)
	if err != nil {
		return nil, infraerrors.NotFound("NOT_FOUND", "order not found")
	}
	if o.UserID != userID {
		return nil, infraerrors.Forbidden("FORBIDDEN", "no permission for this order")
	}
	// Only verify orders that are still pending or recently expired
	if o.Status == OrderStatusPending || o.Status == OrderStatusExpired {
		result := s.reconcilePaid(ctx, o)
		if result == checkPaidResultAlreadyPaid || result == checkPaidResultPaidUnfulfilled {
			// Reload order to get updated status
			o, err = GetPaymentOrderByID(ctx, s.entClient, o.ID)
			if err != nil {
				return nil, fmt.Errorf("reload order: %w", err)
			}
		}
	}
	return o, nil
}

// ReconcilePendingPaymentOrders actively checks recent pending Alipay and WeChat
// orders so missed provider notifications do not wait until order expiry to fulfill.
func (s *PaymentService) ReconcilePendingPaymentOrders(ctx context.Context) (int, error) {
	now := time.Now().UTC()
	wxPrefix := escapePaymentLikePattern(payment.TypeWxpay+"_") + "%"
	aliPrefix := escapePaymentLikePattern(payment.TypeAlipay+"_") + "%"
	orders, err := queryPaymentOrderRows(
		ctx, s.entClient,
		`SELECT `+paymentOrderColumns+`
		 FROM payment_orders
		 WHERE status = $1
		   AND expires_at > $2
		   AND (
		       payment_type = $3 OR payment_type LIKE $4 ESCAPE '\'
		       OR provider_key = $3 OR provider_key LIKE $4 ESCAPE '\'
		       OR payment_type = $5 OR payment_type LIKE $6 ESCAPE '\'
		       OR provider_key = $5 OR provider_key LIKE $6 ESCAPE '\'
		   )
		 ORDER BY created_at ASC
		 LIMIT $7`,
		OrderStatusPending, now,
		payment.TypeWxpay, wxPrefix,
		payment.TypeAlipay, aliPrefix,
		pendingPaymentReconcileLimit,
	)
	if err != nil {
		return 0, fmt.Errorf("query pending payment orders: %w", err)
	}

	recovered := 0
	for _, order := range orders {
		if s.reconcilePaid(ctx, order) == checkPaidResultAlreadyPaid {
			recovered++
		}
	}
	return recovered, nil
}

// VerifyOrderPublic returns the currently persisted public order state without
// triggering any upstream reconciliation. Signed resume-token recovery is the
// only public recovery path allowed to query upstream state.
func (s *PaymentService) VerifyOrderPublic(ctx context.Context, outTradeNo string) (*PaymentOrder, error) {
	outTradeNo, err := normalizeOrderLookupOutTradeNo(outTradeNo)
	if err != nil {
		return nil, err
	}
	o, err := GetPaymentOrderByOutTradeNo(ctx, s.entClient, outTradeNo)
	if err != nil {
		return nil, infraerrors.NotFound("NOT_FOUND", "order not found")
	}
	return o, nil
}

func normalizeOrderLookupOutTradeNo(raw string) (string, error) {
	outTradeNo := strings.TrimSpace(raw)
	if outTradeNo == "" {
		return "", infraerrors.BadRequest("INVALID_OUT_TRADE_NO", "out_trade_no is required")
	}
	if len(outTradeNo) > 64 {
		return "", infraerrors.BadRequest("INVALID_OUT_TRADE_NO", "out_trade_no is invalid")
	}
	for _, ch := range outTradeNo {
		switch {
		case ch >= 'a' && ch <= 'z':
		case ch >= 'A' && ch <= 'Z':
		case ch >= '0' && ch <= '9':
		case ch == '_' || ch == '-':
		default:
			return "", infraerrors.BadRequest("INVALID_OUT_TRADE_NO", "out_trade_no is invalid")
		}
	}
	return outTradeNo, nil
}

func (s *PaymentService) ExpireTimedOutOrders(ctx context.Context) (int, error) {
	now := time.Now().UTC()
	const (
		pageSize     = 200
		maxScanPages = 5
	)
	n := 0
	var lastExpiresAt time.Time
	var lastID int64
	hasCursor := false

	for page := 0; page < maxScanPages; page++ {
		var (
			query string
			args  []any
		)
		if hasCursor {
			query = `SELECT ` + paymentOrderColumns + `
				FROM payment_orders
				WHERE status = $1
				  AND expires_at <= $2
				  AND (expires_at > $3 OR (expires_at = $3 AND id > $4))
				ORDER BY expires_at ASC, id ASC
				LIMIT $5`
			args = []any{OrderStatusPending, now, lastExpiresAt.UTC(), lastID, pageSize}
		} else {
			query = `SELECT ` + paymentOrderColumns + `
				FROM payment_orders
				WHERE status = $1 AND expires_at <= $2
				ORDER BY expires_at ASC, id ASC
				LIMIT $3`
			args = []any{OrderStatusPending, now, pageSize}
		}
		// Bound each page: each order triggers a provider status query, so
		// keyset-advancing only when query failures leave pending orders behind
		// prevents head-of-line starvation without causing an external-call storm.
		orders, err := queryPaymentOrderRows(ctx, s.entClient, query, args...)
		if err != nil {
			if page == 0 {
				return 0, fmt.Errorf("query expired: %w", err)
			}
			slog.Warn("query next expired orders page failed", "page", page, "error", err)
			return n, nil
		}
		if len(orders) == 0 {
			break
		}
		skipped := 0
		for _, o := range orders {
			// Check upstream payment status before expiring — the user may have
			// paid just before timeout and the webhook hasn't arrived yet.
			outcome, _ := s.cancelCore(ctx, o, OrderStatusExpired, "system", "order expired")
			switch outcome {
			case checkPaidResultAlreadyPaid:
				slog.Info("order was paid during expiry", "orderID", o.ID)
			case checkPaidResultPaidUnfulfilled:
				skipped++
				slog.Warn("order was paid upstream but fulfillment failed during expiry, keeping pending and advancing cursor", "orderID", o.ID)
			case checkPaidResultQueryFailed:
				skipped++
				slog.Warn("upstream query failed, keeping order pending for the next expiry run", "orderID", o.ID)
			default:
				if outcome != "" {
					n++
				}
			}
		}
		if len(orders) < pageSize || skipped == 0 {
			break
		}
		tail := orders[len(orders)-1]
		lastExpiresAt = tail.ExpiresAt
		lastID = tail.ID
		hasCursor = true
	}
	return n, nil
}

// getOrderProvider creates a provider using the order's original instance config.
// Falls back to registry lookup if instance ID is missing (legacy orders).
func (s *PaymentService) getOrderProvider(ctx context.Context, o *PaymentOrder) (payment.Provider, error) {
	inst, err := s.getOrderProviderInstance(ctx, o)
	if err != nil {
		return nil, fmt.Errorf("load order provider instance: %w", err)
	}
	if inst != nil {
		return s.createProviderFromInstance(ctx, inst)
	}
	if !paymentOrderAllowsRegistryFallback(o) {
		return nil, fmt.Errorf("order %d provider instance is unresolved", o.ID)
	}
	providerKey := paymentOrderFallbackProviderKey(s.registry, o)
	if providerKey == "" {
		return nil, fmt.Errorf("order %d provider fallback key is missing", o.ID)
	}
	if !s.webhookRegistryFallbackAllowed(ctx, providerKey) {
		return nil, fmt.Errorf("order %d provider fallback is ambiguous for %s", o.ID, providerKey)
	}
	s.EnsureProviders(ctx)
	return s.registry.GetProvider(o.PaymentType)
}

func paymentOrderAllowsRegistryFallback(order *PaymentOrder) bool {
	if order == nil {
		return false
	}
	if psOrderProviderSnapshot(order) != nil {
		return false
	}
	if strings.TrimSpace(psStringValue(order.ProviderInstanceID)) != "" {
		return false
	}
	if strings.TrimSpace(psStringValue(order.ProviderKey)) != "" {
		return false
	}
	return true
}

func paymentOrderFallbackProviderKey(registry *payment.Registry, order *PaymentOrder) string {
	if order == nil {
		return ""
	}
	if registry != nil {
		if key := strings.TrimSpace(registry.GetProviderKey(payment.PaymentType(order.PaymentType))); key != "" {
			return key
		}
	}
	return strings.TrimSpace(payment.GetBasePaymentType(strings.TrimSpace(order.PaymentType)))
}

func (s *PaymentService) createProviderFromInstance(ctx context.Context, inst *PaymentProviderInstance) (payment.Provider, error) {
	if inst == nil {
		return nil, fmt.Errorf("payment provider instance is missing")
	}
	if s.providerFactory != nil {
		return s.providerFactory(ctx, inst)
	}

	cfg, err := s.loadBalancer.GetInstanceConfig(ctx, int64(inst.ID))
	if err != nil {
		return nil, fmt.Errorf("load provider instance config: %w", err)
	}
	if inst.PaymentMode != "" {
		cfg["paymentMode"] = inst.PaymentMode
	}
	if err := validateProviderAllowedHosts(inst.ProviderKey, cfg); err != nil {
		return nil, fmt.Errorf("create provider from instance: %w", err)
	}

	instID := strconv.FormatInt(int64(inst.ID), 10)
	prov, err := createPaymentProviderFromInstance(inst.ProviderKey, instID, cfg)
	if err != nil {
		return nil, fmt.Errorf("create provider from instance: %w", err)
	}
	return prov, nil
}

func psStringValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
