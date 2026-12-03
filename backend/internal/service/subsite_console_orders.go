package service

import (
	"context"
	"encoding/json"
	"log/slog"
	"math"
	"strconv"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
)

// SubsitePaymentOrderRepository provides single-order tenant-scoped lookup for
// subsite customer order detail and refund request ownership verification.
type SubsitePaymentOrderRepository interface {
	GetSubsitePaymentOrderByID(ctx context.Context, subsiteID, ownerUserID, orderID int64) (*SubsitePaymentOrderSummary, error)
}

// SubsiteUnsettledBalanceRepository optionally checks pending merged balance
// settlement deductions that have not yet flushed to users.balance.
type SubsiteUnsettledBalanceRepository interface {
	GetSubsiteUserUnsettledPersonalSettlements(ctx context.Context, subsiteID, userID int64) (float64, error)
}

// SubsitePaymentRefundService is the narrow subset of PaymentService reused by
// subsite order detail inspection and refund request submission.
// Subsite code NEVER calls PrepareRefund, ExecuteRefund, or QueryAndFinalizeRefund directly.
type SubsitePaymentRefundService interface {
	GetOrderAuditLogs(ctx context.Context, oid int64) ([]*dbent.PaymentAuditLog, error)
	SubmitSubsiteRefundRequest(ctx context.Context, subsiteID, ownerUserID, orderID int64, amount float64, reason, idempotencyKey string) (*SubsiteRefundRequestOutcome, error)
}

// SubsiteOrderAuditLogItem is a tenant-sanitized payment audit log entry exposed
// to the subsite owner console (provider keys, trade IDs, and main-site secrets stripped).
type SubsiteOrderAuditLogItem struct {
	ID        int64     `json:"id"`
	Action    string    `json:"action"`
	Detail    string    `json:"detail"`
	Operator  string    `json:"operator"`
	CreatedAt time.Time `json:"created_at"`
}

// SubsiteOrderDetailResult packages a tenant-scoped order, customer balance,
// and sanitized audit trail for GET /api/v1/subsite-admin/orders/:id.
type SubsiteOrderDetailResult struct {
	Order       SubsitePaymentOrderSummary `json:"order"`
	UserBalance *float64                   `json:"user_balance"`
	AuditLogs   []SubsiteOrderAuditLogItem `json:"auditLogs"`
}

// SubsiteOrderRefundRequestInput defines the owner-submitted online order refund request.
type SubsiteOrderRefundRequestInput struct {
	Amount         float64 `json:"amount"`
	Reason         string  `json:"reason"`
	IdempotencyKey string  `json:"idempotency_key"`
}

// SubsiteOrderRefundRequestResult is returned by POST /api/v1/subsite-admin/orders/:id/refund-request.
type SubsiteOrderRefundRequestResult struct {
	Order            SubsitePaymentOrderSummary `json:"order"`
	IdempotentReplay bool                       `json:"idempotent_replay"`
}

var subsiteAllowedPaymentAuditDetailKeys = map[string]struct{}{
	"refundAmount":              {},
	"cumulativeRefundAmount":    {},
	"requestedAmount":           {},
	"priorStatus":               {},
	"rejectedReason":            {},
	"restoredStatus":            {},
	"idempotencyKey":            {},
	"subsiteId":                 {},
	"deductionType":             {},
	"balanceDeducted":           {},
	"subDaysDeducted":           {},
	"affiliateRebateReversed":   {},
	"subsiteCommissionReversed": {},
	"subsiteDebtAdded":          {},
	"newStatus":                 {},
	"refundStatus":              {},
	"refundTradeNo":             {},
	"balanceReturned":           {},
	"subDaysReturned":           {},
	"balanceReleased":           {},
	"subscriptionDaysReleased":  {},
	"reason":                    {},
	"force":                     {},
	"detail":                    {},
	"amount":                    {},
	"ratio":                     {},
	"previous_status":           {},
	"paymentAmount":             {},
	"creditedAmount":            {},
	"payAmount":                 {},
	"paymentType":               {},
	"orderType":                 {},
	"providerFailed":            {},
	"priorRefundedAmount":       {},
	"paidAmount":                {},
	"expected":                  {},
	"paid":                      {},
	"quotaDeducted":             {},
	"frozenDeducted":            {},
	"subsiteID":                 {},
	"ownerCommissionRefunded":   {},
	"ownerBalanceRefunded":      {},
	"accrued":                   {},
	"alreadyReversed":           {},
	"deductionState":            {},
	"deductionRollbackOK":       {},
	"balanceRolledBack":         {},
	"subDaysRolledBack":         {},
	"paymentSource":             {},
}

func (s *SubsiteConsoleService) loadOwnedCustomerOrder(ctx context.Context, subsite *Subsite, orderID int64) (*SubsitePaymentOrderSummary, error) {
	if s == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	if orderID <= 0 {
		return nil, ErrSubsiteOrderNotFound
	}
	orderRepo, ok := s.repo().(SubsitePaymentOrderRepository)
	if !ok || orderRepo == nil {
		return nil, ErrServiceUnavailable
	}
	order, err := orderRepo.GetSubsitePaymentOrderByID(ctx, subsite.ID, subsite.OwnerUserID, orderID)
	if err != nil {
		return nil, err
	}
	if order == nil || order.SubsiteID == nil || *order.SubsiteID != subsite.ID || strings.EqualFold(strings.TrimSpace(order.UserRole), RoleAdmin) || order.UserID == subsite.OwnerUserID {
		return nil, ErrSubsiteOrderNotFound
	}
	return order, nil
}

// SanitizeSubsiteOrderFailedReason replaces raw provider/platform/SQL error text
// stored in payment_orders.failed_reason with a fixed tenant-safe message so
// subsite owners never see upstream or internal diagnostic details (CWE-200).
func SanitizeSubsiteOrderFailedReason(status string, raw *string) *string {
	if raw == nil || strings.TrimSpace(*raw) == "" {
		return nil
	}
	var msg string
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case OrderStatusRefundFailed:
		msg = "Refund processing failed"
	case OrderStatusFailed:
		msg = "Payment processing failed"
	default:
		msg = "Order processing failed"
	}
	return &msg
}

func sanitizeSubsiteOrderSummaryForOwner(order *SubsitePaymentOrderSummary) {
	if order == nil {
		return
	}
	order.FailedReason = SanitizeSubsiteOrderFailedReason(order.Status, order.FailedReason)
}

// ListOwnerPaymentOrders returns paginated customer payment orders strictly scoped to subsite.ID.
func (s *SubsiteConsoleService) ListOwnerPaymentOrders(
	ctx context.Context,
	subsite *Subsite,
	filter SubsiteOrderFilter,
) ([]SubsitePaymentOrderSummary, *pagination.PaginationResult, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, nil, ErrServiceUnavailable
	}
	filter.Search = SanitizeSubsitePlainText(filter.Search, 128)
	items, pageRes, err := repo.ListSubsitePaymentOrders(ctx, subsite.ID, filter)
	if err != nil {
		return nil, nil, err
	}
	for i := range items {
		sanitizeSubsiteOrderSummaryForOwner(&items[i])
	}
	return items, pageRes, nil
}

// GetOwnerPaymentOrderDetail returns a single tenant-owned customer order, current customer balance,
// and main-site-redacted payment audit logs.
func (s *SubsiteConsoleService) GetOwnerPaymentOrderDetail(
	ctx context.Context,
	subsite *Subsite,
	orderID int64,
) (*SubsiteOrderDetailResult, error) {
	order, err := s.loadOwnedCustomerOrder(ctx, subsite, orderID)
	if err != nil {
		return nil, err
	}
	sanitizeSubsiteOrderSummaryForOwner(order)
	auditItems := make([]SubsiteOrderAuditLogItem, 0)
	if s.paymentSvc != nil {
		rawLogs, logErr := s.paymentSvc.GetOrderAuditLogs(ctx, orderID)
		if logErr != nil {
			slog.Warn("subsite order audit log lookup failed", "subsite_id", subsite.ID, "order_id", orderID, "error", logErr)
		} else {
			auditItems = sanitizeSubsitePaymentAuditLogs(rawLogs)
		}
	}
	return &SubsiteOrderDetailResult{
		Order:       *order,
		UserBalance: order.UserBalance,
		AuditLogs:   auditItems,
	}, nil
}

// SubmitOwnerOrderRefundRequest submits an idempotent online-order refund request
// into REFUND_REQUESTED for main-site super-admin approval or rejection.
func (s *SubsiteConsoleService) SubmitOwnerOrderRefundRequest(
	ctx context.Context,
	subsite *Subsite,
	actorUserID, orderID int64,
	input SubsiteOrderRefundRequestInput,
	clientIP string,
) (*SubsiteOrderRefundRequestResult, error) {
	if s == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	if actorUserID <= 0 || actorUserID != subsite.OwnerUserID {
		return nil, infraerrors.Forbidden("SUBSITE_NOT_OWNER", "actor must be the subsite owner")
	}
	if subsite.Status != SubsiteStatusActive {
		return nil, ErrSubsiteInactive
	}
	if orderID <= 0 {
		return nil, ErrSubsiteOrderNotFound
	}
	reason := SanitizeSubsitePlainText(input.Reason, 500)
	if reason == "" {
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "refund reason is required")
	}
	idempKey := SanitizeSubsitePlainText(input.IdempotencyKey, 128)
	if idempKey == "" {
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "idempotency_key is required")
	}
	if math.IsNaN(input.Amount) || math.IsInf(input.Amount, 0) || input.Amount <= 0 {
		return nil, infraerrors.BadRequest("INVALID_AMOUNT", "refund amount must be greater than zero")
	}
	if s.paymentSvc == nil {
		return nil, ErrServiceUnavailable
	}

	order, err := s.loadOwnedCustomerOrder(ctx, subsite, orderID)
	if err != nil {
		return nil, err
	}

	outcome, err := s.paymentSvc.SubmitSubsiteRefundRequest(ctx, subsite.ID, actorUserID, orderID, input.Amount, reason, idempKey)
	if err != nil {
		return nil, err
	}
	if outcome == nil || outcome.Order == nil {
		return nil, ErrServiceUnavailable
	}

	if !outcome.IdempotentReplay {
		s.RecordAuditLog(ctx, subsite.ID, actorUserID, "order_refund_request", "payment_order", strconv.FormatInt(orderID, 10), map[string]any{
			"order_id":        orderID,
			"user_id":         order.UserID,
			"out_trade_no":    order.OutTradeNo,
			"amount":          outcome.Order.RefundAmount,
			"reason":          reason,
			"idempotency_key": idempKey,
		}, clientIP)
	}

	updatedOrder, reloadErr := s.loadOwnedCustomerOrder(ctx, subsite, orderID)
	if reloadErr == nil && updatedOrder != nil {
		sanitizeSubsiteOrderSummaryForOwner(updatedOrder)
		return &SubsiteOrderRefundRequestResult{
			Order:            *updatedOrder,
			IdempotentReplay: outcome.IdempotentReplay,
		}, nil
	}
	fallbackOrder := *order
	fallbackOrder.Status = outcome.Order.Status
	fallbackOrder.RefundAmount = outcome.Order.RefundAmount
	fallbackOrder.RefundRequestedAt = outcome.Order.RefundRequestedAt
	fallbackOrder.RefundRequestReason = outcome.Order.RefundRequestReason
	fallbackOrder.RefundRequestedBy = outcome.Order.RefundRequestedBy
	fallbackOrder.RefundDecision = "pending"
	fallbackOrder.RefundRejectedAt = nil
	fallbackOrder.RefundRejectReason = nil
	fallbackOrder.ActiveRequestAuditID = outcome.RequestAuditID
	sanitizeSubsiteOrderSummaryForOwner(&fallbackOrder)
	return &SubsiteOrderRefundRequestResult{
		Order:            fallbackOrder,
		IdempotentReplay: outcome.IdempotentReplay,
	}, nil
}

func sanitizeSubsitePaymentAuditLogs(logs []*dbent.PaymentAuditLog) []SubsiteOrderAuditLogItem {
	out := make([]SubsiteOrderAuditLogItem, 0, len(logs))
	for _, entry := range logs {
		if entry == nil {
			continue
		}
		out = append(out, SubsiteOrderAuditLogItem{
			ID:        entry.ID,
			Action:    SanitizeSubsitePlainText(entry.Action, 100),
			Detail:    sanitizeSubsitePaymentAuditDetailJSON(entry.Detail),
			Operator:  sanitizeSubsitePaymentAuditOperator(entry.Operator),
			CreatedAt: entry.CreatedAt,
		})
	}
	return out
}

func sanitizeSubsitePaymentAuditOperator(raw string) string {
	op := strings.TrimSpace(raw)
	switch {
	case op == "admin":
		return "platform_admin"
	case op == "subsite_owner" || strings.HasPrefix(op, "subsite_owner:"):
		return "subsite_owner"
	case op == "system" || strings.HasPrefix(op, "user:"):
		return SanitizeSubsitePlainText(op, 64)
	default:
		return "provider"
	}
}

func sanitizeSubsitePaymentAuditDetailJSON(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "{}"
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(trimmed), &decoded); err != nil {
		return "{}"
	}
	cleaned := make(map[string]any)
	for k, v := range decoded {
		if _, allowed := subsiteAllowedPaymentAuditDetailKeys[k]; !allowed {
			continue
		}
		if strVal, ok := v.(string); ok {
			cleaned[k] = SanitizeSubsitePlainText(strVal, 500)
		} else {
			cleaned[k] = v
		}
	}
	if len(cleaned) == 0 {
		return "{}"
	}
	encoded, err := json.Marshal(cleaned)
	if err != nil {
		return "{}"
	}
	return string(encoded)
}
