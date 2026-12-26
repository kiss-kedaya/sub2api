package repository

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/util/sliceutil"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
)

type invoiceRepository struct {
	db *sql.DB
}

var (
	_ service.InvoiceRepository          = (*invoiceRepository)(nil)
	_ service.InvoiceConfigTxProvider    = (*invoiceRepository)(nil)
	_ service.InvoiceActiveSampleReader  = (*invoiceRepository)(nil)
	_ service.InvoiceSubsiteMetaEnricher = (*invoiceRepository)(nil)
	_ service.PaymentShadowRedeemFinder  = (*invoiceRepository)(nil)
)

type invoiceSQLQueryer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
}

type invoiceConfigTxRepo struct {
	tx *sql.Tx
}

var _ service.InvoiceConfigTxRepository = (*invoiceConfigTxRepo)(nil)

// NewInvoiceRepository creates the database/sql repository backing invoice requests and atomic order locks.
func NewInvoiceRepository(db *sql.DB) service.InvoiceRepository {
	return &invoiceRepository{db: db}
}

func isInvoiceUniqueViolation(err error, constraint string) bool {
	var pqErr *pq.Error
	if !errors.As(err, &pqErr) || pqErr.Code != "23505" {
		return false
	}
	if constraint == "" {
		return true
	}
	return pqErr.Constraint == constraint
}

func parseInvoiceDecimal(raw string) decimal.Decimal {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return decimal.Zero
	}
	d, err := decimal.NewFromString(trimmed)
	if err != nil {
		return decimal.Zero
	}
	return d
}

func normalizeSortedOrderIDs(ids []int64) []int64 {
	return sliceutil.SortedUniquePositiveInt64s(ids)
}

func (r *invoiceRepository) GetUserBalanceSnapshot(ctx context.Context, userID int64) (decimal.Decimal, decimal.Decimal, int64, error) {
	if r == nil || r.db == nil {
		return decimal.Zero, decimal.Zero, 0, service.ErrServiceUnavailable
	}
	var (
		balStr    string
		subsiteID sql.NullInt64
	)
	err := r.db.QueryRowContext(ctx, `
		SELECT balance::text, subsite_id
		FROM users
		WHERE id = $1 AND deleted_at IS NULL
	`, userID).Scan(&balStr, &subsiteID)
	if errors.Is(err, sql.ErrNoRows) {
		return decimal.Zero, decimal.Zero, 0, service.ErrUserNotFound
	}
	if err != nil {
		return decimal.Zero, decimal.Zero, 0, err
	}
	unsettled, err := sumUnsettledPersonalSettlementsQuery(ctx, r.db, userID)
	if err != nil {
		return decimal.Zero, decimal.Zero, 0, err
	}
	var userSubsiteID int64
	if subsiteID.Valid && subsiteID.Int64 > 0 {
		userSubsiteID = subsiteID.Int64
	}
	return parseInvoiceDecimal(balStr).Truncate(8), unsettled, userSubsiteID, nil
}

func (r *invoiceRepository) GetOrdersForInvoicePreview(ctx context.Context, userID int64, orderIDs []int64) ([]service.InvoiceEligibleOrder, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	sortedIDs := normalizeSortedOrderIDs(orderIDs)
	if len(sortedIDs) == 0 {
		return nil, nil
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT
			po.id,
			po.user_id,
			COALESCE(po.out_trade_no, ''),
			COALESCE(po.order_type, 'balance'),
			COALESCE(po.payment_type, ''),
			COALESCE(po.provider_key, ''),
			COALESCE(po.status, ''),
			po.amount::text,
			po.pay_amount::text,
			COALESCE(po.refund_amount, 0)::text,
			po.provider_snapshot,
			po.subsite_id,
			COALESCE(iro.invoice_request_id, 0),
			COALESCE((
				SELECT SUM(oc.amount)
				FROM subsite_online_order_clawbacks oc
				WHERE oc.source_type = 'payment_order'
				  AND oc.source_id = po.id
			), 0)::text
		FROM payment_orders AS po
		LEFT JOIN invoice_request_orders AS iro
			ON iro.payment_order_id = po.id AND iro.active = TRUE
		WHERE po.id = ANY($1)
		  AND po.user_id = $2
		ORDER BY po.id ASC
	`, pq.Array(sortedIDs), userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]service.InvoiceEligibleOrder, 0, len(sortedIDs))
	for rows.Next() {
		var (
			item              service.InvoiceEligibleOrder
			amtStr, payStr    string
			refundStr         string
			onlineClawbackStr string
			snapshotRaw       []byte
			subsiteID         sql.NullInt64
		)
		if scanErr := rows.Scan(
			&item.ID,
			&item.UserID,
			&item.OutTradeNo,
			&item.OrderType,
			&item.PaymentType,
			&item.ProviderKey,
			&item.Status,
			&amtStr,
			&payStr,
			&refundStr,
			&snapshotRaw,
			&subsiteID,
			&item.ActiveInvoiceID,
			&onlineClawbackStr,
		); scanErr != nil {
			return nil, scanErr
		}
		item.Amount = parseInvoiceDecimal(amtStr)
		item.PayAmount = parseInvoiceDecimal(payStr)
		item.RefundAmount = parseInvoiceDecimal(refundStr)
		item.OnlineClawedBack = parseInvoiceDecimal(onlineClawbackStr)
		item.Currency = service.InvoiceCurrencyFromSnapshotJSONForChannel(snapshotRaw, item.PaymentType, item.ProviderKey)
		if subsiteID.Valid && subsiteID.Int64 > 0 {
			item.SubsiteID = subsiteID.Int64
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) > 0 {
		fetchedIDs := make([]int64, len(out))
		for i := range out {
			fetchedIDs[i] = out[i].ID
		}
		blockedAuditIDs, auditErr := queryBlockedOnlineOrderRefundAuditIDs(ctx, r.db, fetchedIDs)
		if auditErr != nil {
			return nil, auditErr
		}
		for i := range out {
			if blockedAuditIDs[out[i].ID] {
				out[i].HasUnresolvedRefundAudit = true
			}
		}
	}
	return out, nil
}

func formatRedeemCodeDisplay(rawCode, codePrefix string) string {
	display := (&service.RedeemCode{
		Code:       rawCode,
		CodePrefix: codePrefix,
	}).DisplayCode()
	if len(display) > 64 {
		return display[:64]
	}
	return display
}

func (r *invoiceRepository) GetRedeemCodesForInvoicePreview(ctx context.Context, userID int64, redeemCodeIDs []int64) ([]service.InvoiceEligibleRedeemCode, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	sortedIDs := normalizeSortedOrderIDs(redeemCodeIDs)
	if len(sortedIDs) == 0 {
		return nil, nil
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT
			rc.id,
			rc.used_by,
			COALESCE(rc.code, ''),
			COALESCE(rc.code_prefix, ''),
			COALESCE(rc.type, ''),
			rc.value::text,
			COALESCE(rc.status, ''),
			COALESCE(rc.source_ref, ''),
			rc.subsite_id,
			COALESCE(irrc.invoice_request_id, 0)
		FROM redeem_codes AS rc
		LEFT JOIN invoice_request_redeem_codes AS irrc
			ON irrc.redeem_code_id = rc.id AND irrc.active = TRUE
		WHERE rc.id = ANY($1)
		  AND rc.used_by = $2
		  AND (rc.subsite_id IS NULL OR rc.subsite_id <= 0)
		  AND LOWER(BTRIM(COALESCE(rc.source_ref, ''))) NOT LIKE 'subsite:%'
		ORDER BY rc.id ASC
	`, pq.Array(sortedIDs), userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]service.InvoiceEligibleRedeemCode, 0, len(sortedIDs))
	for rows.Next() {
		var (
			item       service.InvoiceEligibleRedeemCode
			usedBy     sql.NullInt64
			rawCode    string
			codePrefix string
			valStr     string
			subsiteID  sql.NullInt64
		)
		if scanErr := rows.Scan(
			&item.ID,
			&usedBy,
			&rawCode,
			&codePrefix,
			&item.Type,
			&valStr,
			&item.Status,
			&item.SourceRef,
			&subsiteID,
			&item.ActiveInvoiceID,
		); scanErr != nil {
			return nil, scanErr
		}
		item.HasUsedBy = usedBy.Valid
		if usedBy.Valid {
			item.UserID = usedBy.Int64
		}
		item.Code = rawCode
		item.CodePrefix = codePrefix
		item.CodeDisplay = formatRedeemCodeDisplay(rawCode, codePrefix)
		item.Value = parseInvoiceDecimal(valStr)
		if subsiteID.Valid && subsiteID.Int64 > 0 {
			item.SubsiteID = subsiteID.Int64
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := markScrubbedPaymentShadows(ctx, r.db, userID, out); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *invoiceRepository) CreateInvoiceRequestAtomic(ctx context.Context, input service.CreateInvoiceRequestAtomicInput) (*service.InvoiceRequest, float64, bool, error) {
	if r == nil || r.db == nil {
		return nil, 0, false, service.ErrServiceUnavailable
	}
	sortedIDs := normalizeSortedOrderIDs(input.PaymentOrderIDs)
	sortedRedeemIDs := normalizeSortedOrderIDs(input.RedeemCodeIDs)
	totalSelected := len(sortedIDs) + len(sortedRedeemIDs)
	if totalSelected == 0 || totalSelected > service.MaxOrdersPerInvoiceRequest {
		return nil, 0, false, infraerrors.BadRequest("INVALID_ORDER_SELECTION", "select between 1 and 100 orders or recharge records")
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, 0, false, err
	}
	defer func() { _ = tx.Rollback() }()

	// Lock 1: user row FOR UPDATE (serializes balance mutations and idempotency checks for this user).
	var (
		userEmail           string
		userBalS            string
		userStat            string
		uSubsite            sql.NullInt64
		userBalanceDisabled bool
	)
	err = tx.QueryRowContext(ctx, `
		SELECT email, balance::text, status, subsite_id, balance_disabled
		FROM users
		WHERE id = $1 AND deleted_at IS NULL
		FOR UPDATE
	`, input.UserID).Scan(&userEmail, &userBalS, &userStat, &uSubsite, &userBalanceDisabled)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, false, service.ErrUserNotFound
	}
	if err != nil {
		return nil, 0, false, err
	}
	var userSubsiteID int64
	if uSubsite.Valid && uSubsite.Int64 > 0 {
		userSubsiteID = uSubsite.Int64
	}
	if input.RequestSubsiteID > 0 && userSubsiteID != input.RequestSubsiteID {
		return nil, 0, false, service.ErrInvoiceDisabled
	}
	if userStat != payment.EntityStatusActive {
		return nil, 0, false, infraerrors.Forbidden("USER_INACTIVE", "user account is disabled")
	}
	userBal := parseInvoiceDecimal(userBalS).Truncate(8)

	// Idempotency replay check inside user lock.
	if input.IdempotencyKey != "" {
		existing, idempErr := loadInvoiceRequestByIdempotencyKeyTx(ctx, tx, input.UserID, input.IdempotencyKey)
		if idempErr != nil && !errors.Is(idempErr, sql.ErrNoRows) {
			return nil, 0, false, idempErr
		}
		if existing != nil {
			if !sameInvoiceIdempotencyPayload(existing, sortedIDs, sortedRedeemIDs, input) {
				return nil, 0, false, service.ErrInvoiceIdempConflict
			}
			return existing, 0, true, nil
		}
	}

	// Lock 2: payment_orders in ascending ID order FOR UPDATE (deadlock-free across overlapping concurrent requests).
	orders := make([]service.InvoiceEligibleOrder, 0, len(sortedIDs))
	if len(sortedIDs) > 0 {
		orderRows, qErr := tx.QueryContext(ctx, `
			SELECT
				id,
				user_id,
				COALESCE(out_trade_no, ''),
				COALESCE(order_type, 'balance'),
				COALESCE(payment_type, ''),
				COALESCE(provider_key, ''),
				COALESCE(status, ''),
				amount::text,
				pay_amount::text,
				COALESCE(refund_amount, 0)::text,
				provider_snapshot,
				subsite_id,
				COALESCE((
					SELECT SUM(oc.amount)
					FROM subsite_online_order_clawbacks oc
					WHERE oc.source_type = 'payment_order'
					  AND oc.source_id = payment_orders.id
				), 0)::text
			FROM payment_orders
			WHERE id = ANY($1) AND user_id = $2
			ORDER BY id ASC
			FOR UPDATE
		`, pq.Array(sortedIDs), input.UserID)
		if qErr != nil {
			return nil, 0, false, qErr
		}
		for orderRows.Next() {
			var (
				o                 service.InvoiceEligibleOrder
				amtStr, payStr    string
				refundStr         string
				onlineClawbackStr string
				snapshotRaw       []byte
				oSubsite          sql.NullInt64
			)
			if scanErr := orderRows.Scan(
				&o.ID,
				&o.UserID,
				&o.OutTradeNo,
				&o.OrderType,
				&o.PaymentType,
				&o.ProviderKey,
				&o.Status,
				&amtStr,
				&payStr,
				&refundStr,
				&snapshotRaw,
				&oSubsite,
				&onlineClawbackStr,
			); scanErr != nil {
				_ = orderRows.Close()
				return nil, 0, false, scanErr
			}
			o.Amount = parseInvoiceDecimal(amtStr)
			o.PayAmount = parseInvoiceDecimal(payStr)
			o.RefundAmount = parseInvoiceDecimal(refundStr)
			o.OnlineClawedBack = parseInvoiceDecimal(onlineClawbackStr)
			o.Currency = service.InvoiceCurrencyFromSnapshotJSONForChannel(snapshotRaw, o.PaymentType, o.ProviderKey)
			if oSubsite.Valid && oSubsite.Int64 > 0 {
				o.SubsiteID = oSubsite.Int64
			}
			orders = append(orders, o)
		}
		if rErr := orderRows.Err(); rErr != nil {
			_ = orderRows.Close()
			return nil, 0, false, rErr
		}
		_ = orderRows.Close()

		if len(orders) != len(sortedIDs) {
			return nil, 0, false, infraerrors.BadRequest("ORDER_NOT_FOUND", "one or more selected orders do not exist")
		}
	}

	minOneCent := decimal.RequireFromString("0.01")
	for _, o := range orders {
		if o.UserID != input.UserID {
			return nil, 0, false, infraerrors.Forbidden("ORDER_FORBIDDEN", "selected order does not belong to current user")
		}
		if o.SubsiteID != userSubsiteID {
			return nil, 0, false, service.ErrInvoiceDisabled
		}
		if o.Status != service.OrderStatusCompleted {
			return nil, 0, false, infraerrors.BadRequest("ORDER_NOT_COMPLETED", "only completed orders are eligible for invoicing")
		}
		if !o.RefundAmount.IsZero() || o.OnlineClawedBack.IsPositive() {
			return nil, 0, false, infraerrors.BadRequest("ORDER_REFUNDED", "refunded orders are not eligible for invoicing")
		}
		if o.OrderType != payment.OrderTypeBalance && o.OrderType != payment.OrderTypeSubscription {
			return nil, 0, false, infraerrors.BadRequest("ORDER_TYPE_UNSUPPORTED", "selected order type is not eligible for invoicing")
		}
		if o.Currency != payment.DefaultPaymentCurrency || !service.IsInvoiceEligiblePaymentChannel(o.PaymentType, o.ProviderKey) {
			return nil, 0, false, infraerrors.BadRequest("ORDER_CURRENCY_UNSUPPORTED", "only CNY payment orders are eligible for invoicing")
		}
		if o.PayAmount.Round(2).LessThan(minOneCent) {
			return nil, 0, false, infraerrors.BadRequest("ORDER_AMOUNT_TOO_SMALL", "order payment amount must be at least 0.01 CNY")
		}
	}
	// Major-2 guardrail: while holding payment_orders FOR UPDATE locks, block orders that have
	// an unresolved gateway refund timeout (REFUND_ATTEMPT) or unconsumed REFUND_ROLLBACK_FAILED
	// audit marker even if local status was rolled back to COMPLETED.
	if len(orders) > 0 {
		blockedAuditIDs, auditErr := queryBlockedOnlineOrderRefundAuditIDs(ctx, tx, sortedIDs)
		if auditErr != nil {
			return nil, 0, false, auditErr
		}
		for _, o := range orders {
			if blockedAuditIDs[o.ID] {
				return nil, 0, false, infraerrors.Conflict("ORDER_REFUND_PENDING", "order has an unresolved refund and is not eligible for invoicing")
			}
		}
	}

	// Lock 3: redeem_codes in ascending ID order FOR UPDATE (deadlock-free locking order: users -> payment_orders -> redeem_codes).
	type validatedRedeemRecord struct {
		rc     service.InvoiceEligibleRedeemCode
		payCNY decimal.Decimal
	}
	redeemRecords := make([]validatedRedeemRecord, 0, len(sortedRedeemIDs))
	redeemFeeItems := make([]service.InvoiceEligibleOrder, 0, len(sortedRedeemIDs))
	if len(sortedRedeemIDs) > 0 {
		redeemRows, qErr := tx.QueryContext(ctx, `
			SELECT
				id,
				used_by,
				COALESCE(code, ''),
				COALESCE(code_prefix, ''),
				COALESCE(type, ''),
				value::text,
				COALESCE(status, ''),
				COALESCE(source_ref, ''),
				subsite_id
			FROM redeem_codes
			WHERE id = ANY($1)
			  AND used_by = $2
			  AND (subsite_id IS NULL OR subsite_id <= 0)
			  AND LOWER(BTRIM(COALESCE(source_ref, ''))) NOT LIKE 'subsite:%'
			ORDER BY id ASC
			FOR UPDATE
		`, pq.Array(sortedRedeemIDs), input.UserID)
		if qErr != nil {
			return nil, 0, false, qErr
		}
		lockedRedeemCodes := make([]service.InvoiceEligibleRedeemCode, 0, len(sortedRedeemIDs))
		for redeemRows.Next() {
			var (
				rc         service.InvoiceEligibleRedeemCode
				usedBy     sql.NullInt64
				rawCode    string
				codePrefix string
				valStr     string
				rSubsite   sql.NullInt64
			)
			if scanErr := redeemRows.Scan(
				&rc.ID,
				&usedBy,
				&rawCode,
				&codePrefix,
				&rc.Type,
				&valStr,
				&rc.Status,
				&rc.SourceRef,
				&rSubsite,
			); scanErr != nil {
				_ = redeemRows.Close()
				return nil, 0, false, scanErr
			}
			rc.HasUsedBy = usedBy.Valid
			if usedBy.Valid {
				rc.UserID = usedBy.Int64
			}
			rc.Code = rawCode
			rc.CodePrefix = codePrefix
			rc.CodeDisplay = formatRedeemCodeDisplay(rawCode, codePrefix)
			rc.Value = parseInvoiceDecimal(valStr)
			if rSubsite.Valid && rSubsite.Int64 > 0 {
				rc.SubsiteID = rSubsite.Int64
			}
			lockedRedeemCodes = append(lockedRedeemCodes, rc)
		}
		if rErr := redeemRows.Err(); rErr != nil {
			_ = redeemRows.Close()
			return nil, 0, false, rErr
		}
		_ = redeemRows.Close()

		if len(lockedRedeemCodes) != len(sortedRedeemIDs) {
			return nil, 0, false, infraerrors.BadRequest("ORDER_NOT_FOUND", "one or more selected recharge records do not exist")
		}
		if err := markScrubbedPaymentShadows(ctx, tx, input.UserID, lockedRedeemCodes); err != nil {
			return nil, 0, false, err
		}

		rate := service.RedeemInvoiceBalanceRate{
			BalancePerCNY: input.RedeemBalancePerCNY,
			CNYPerBalance: input.RedeemCNYPerBalance,
		}
		if !rate.BalancePerCNY.GreaterThan(decimal.Zero) && !rate.CNYPerBalance.GreaterThan(decimal.Zero) {
			if input.OverrideCNYRate.GreaterThan(decimal.Zero) {
				rate.BalancePerCNY = input.OverrideCNYRate
			} else {
				rate.BalancePerCNY = decimal.NewFromInt(1)
			}
		}

		for _, rc := range lockedRedeemCodes {
			payCNY, vErr := service.ValidateRedeemCodeForInvoice(input.UserID, userSubsiteID, rc, rate, true)
			if vErr != nil {
				return nil, 0, false, vErr
			}
			redeemRecords = append(redeemRecords, validatedRedeemRecord{
				rc:     rc,
				payCNY: payCNY,
			})
			redeemFeeItems = append(redeemFeeItems, service.InvoiceEligibleOrder{
				ID:         rc.ID,
				UserID:     rc.UserID,
				OutTradeNo: rc.CodeDisplay,
				OrderType:  payment.OrderTypeBalance,
				Amount:     rc.Value,
				PayAmount:  payCNY,
			})
		}
	}

	allFeeItems := make([]service.InvoiceEligibleOrder, 0, len(orders)+len(redeemFeeItems))
	allFeeItems = append(allFeeItems, orders...)
	allFeeItems = append(allFeeItems, redeemFeeItems...)

	calc, err := service.ComputeInvoiceFeeWithOptions(allFeeItems, input.UpstreamFeeRate, input.SurchargeFeeRate, input.OverrideCNYRate, input.IncludeFee)
	if err != nil {
		return nil, 0, false, err
	}
	minAmount := input.MinAmountCNY
	if minAmount.LessThan(minOneCent) {
		minAmount = minOneCent
	}
	if calc.InvoiceAmountCNY.LessThan(minAmount) {
		return nil, 0, false, infraerrors.BadRequest("INVOICE_AMOUNT_BELOW_MIN", fmt.Sprintf("merged invoice amount must be at least %s CNY", minAmount.StringFixed(2)))
	}
	maxAmount := decimal.RequireFromString("9999999999.99")
	if calc.InvoiceAmountCNY.GreaterThan(maxAmount) {
		return nil, 0, false, infraerrors.BadRequest("INVOICE_AMOUNT_EXCEEDS_MAX", "merged invoice amount exceeds maximum allowed limit")
	}

	feeDeducted := calc.FeeBalanceAmount.GreaterThan(decimal.Zero)
	if feeDeducted && userBalanceDisabled {
		return nil, 0, false, service.ErrBalanceDisabled
	}

	// Check available balance excluding unsettled personal preauth/merge settlements.
	unsettled, err := sumUnsettledPersonalSettlementsQuery(ctx, tx, input.UserID)
	if err != nil {
		return nil, 0, false, err
	}
	available := userBal.Sub(unsettled).Truncate(8)
	if available.IsNegative() {
		available = decimal.Zero
	}
	if feeDeducted && (available.LessThan(calc.FeeBalanceAmount) || userBal.LessThan(calc.FeeBalanceAmount)) {
		return nil, 0, false, infraerrors.BadRequest(
			"INSUFFICIENT_BALANCE",
			fmt.Sprintf("insufficient available balance for invoice fee: required %s, available %s", calc.FeeBalanceAmount.StringFixed(4), available.StringFixed(4)),
		)
	}
	var (
		reqID     int64
		createdAt time.Time
		updatedAt time.Time
	)
	err = tx.QueryRowContext(ctx, `
		INSERT INTO invoice_requests (
			invoice_no, user_id, user_email, idempotency_key, status,
			red_flush_status, downloadable, upstream_refunded,
			order_count, invoice_amount_cny, credited_amount_total,
			upstream_fee_rate, surcharge_fee_rate, user_fee_rate,
			cny_to_balance_rate, fee_amount_cny, fee_balance_amount,
			fee_deducted, fee_refunded,
			buyer_name, buyer_tax_id, category, seller, tax_rate,
			item_name, specification, unit, remark,
			created_at, updated_at
		) VALUES (
			$1, $2, $3, $4, $5,
			'NONE', FALSE, FALSE,
			$6, $7, $8,
			$9, $10, $11,
			$12, $13, $14,
			$15, FALSE,
			$16, $17, $18, $19, $20,
			$21, $22, $23, $24,
			NOW(), NOW()
		)
		RETURNING id, created_at, updated_at
	`,
		input.InvoiceNo,
		input.UserID,
		userEmail,
		input.IdempotencyKey,
		service.InvoiceStatusPendingReview,
		calc.OrderCount,
		calc.InvoiceAmountCNY.StringFixed(2),
		calc.CreditedAmountTotal.StringFixed(8),
		calc.UpstreamFeeRate.StringFixed(4),
		calc.SurchargeFeeRate.StringFixed(4),
		calc.UserFeeRate.StringFixed(4),
		calc.CNYToBalanceRate.StringFixed(8),
		calc.FeeAmountCNY.StringFixed(2),
		calc.FeeBalanceAmount.StringFixed(8),
		feeDeducted,
		input.BuyerName,
		input.BuyerTaxID,
		input.Category,
		input.Seller,
		input.TaxRate,
		input.ItemName,
		input.Specification,
		input.Unit,
		input.Remark,
	).Scan(&reqID, &createdAt, &updatedAt)
	if err != nil {
		if isInvoiceUniqueViolation(err, "uq_invoice_requests_user_idempotency") {
			return nil, 0, false, service.ErrInvoiceIdempConflict
		}
		return nil, 0, false, err
	}

	linkedOrders := make([]service.InvoiceRequestOrder, 0, len(orders))
	for _, o := range orders {
		var (
			linkID     int64
			linkCAt    time.Time
			payRounded = o.PayAmount.Round(2)
		)
		linkErr := tx.QueryRowContext(ctx, `
			INSERT INTO invoice_request_orders (
				invoice_request_id, payment_order_id, user_id,
				order_out_trade_no, order_type, order_pay_amount_cny, order_credited_amount,
				active, created_at
			) VALUES ($1, $2, $3, $4, $5, $6, $7, TRUE, NOW())
			RETURNING id, created_at
		`,
			reqID,
			o.ID,
			input.UserID,
			o.OutTradeNo,
			o.OrderType,
			payRounded.StringFixed(2),
			o.Amount.Round(8).StringFixed(8),
		).Scan(&linkID, &linkCAt)
		if linkErr != nil {
			if isInvoiceUniqueViolation(linkErr, "uq_invoice_request_orders_active_order") {
				return nil, 0, false, service.ErrInvoiceOrderAlreadyUsed
			}
			return nil, 0, false, linkErr
		}
		payF, _ := payRounded.Float64()
		credF, _ := o.Amount.Round(8).Float64()
		linkedOrders = append(linkedOrders, service.InvoiceRequestOrder{
			ID:                  linkID,
			InvoiceRequestID:    reqID,
			PaymentOrderID:      o.ID,
			UserID:              input.UserID,
			OrderOutTradeNo:     o.OutTradeNo,
			OrderType:           o.OrderType,
			OrderPayAmountCNY:   payF,
			OrderCreditedAmount: credF,
			Active:              true,
			CreatedAt:           linkCAt,
		})
	}

	linkedRedeemItems := make([]service.InvoiceRequestRedeemItem, 0, len(redeemRecords))
	for _, rec := range redeemRecords {
		var (
			linkID     int64
			linkCAt    time.Time
			payRounded = rec.payCNY.Round(2)
			credRound  = rec.rc.Value.Round(8)
		)
		linkErr := tx.QueryRowContext(ctx, `
			INSERT INTO invoice_request_redeem_codes (
				invoice_request_id, redeem_code_id, user_id,
				code_display, redeem_type, item_pay_amount_cny, item_credited_amount,
				active, created_at
			) VALUES ($1, $2, $3, $4, $5, $6, $7, TRUE, NOW())
			RETURNING id, created_at
		`,
			reqID,
			rec.rc.ID,
			input.UserID,
			rec.rc.CodeDisplay,
			rec.rc.Type,
			payRounded.StringFixed(2),
			credRound.StringFixed(8),
		).Scan(&linkID, &linkCAt)
		if linkErr != nil {
			if isInvoiceUniqueViolation(linkErr, "uq_invoice_request_redeem_codes_active") {
				return nil, 0, false, service.ErrInvoiceOrderAlreadyUsed
			}
			return nil, 0, false, linkErr
		}
		payF, _ := payRounded.Float64()
		credF, _ := credRound.Float64()
		linkedRedeemItems = append(linkedRedeemItems, service.InvoiceRequestRedeemItem{
			ID:                 linkID,
			InvoiceRequestID:   reqID,
			RedeemCodeID:       rec.rc.ID,
			UserID:             input.UserID,
			CodeDisplay:        rec.rc.CodeDisplay,
			RedeemType:         rec.rc.Type,
			ItemPayAmountCNY:   payF,
			ItemCreditedAmount: credF,
			Active:             true,
			CreatedAt:          linkCAt,
		})
	}

	var balanceDelta float64
	if feeDeducted {
		if _, err := tx.ExecContext(ctx, `
			UPDATE users
			SET balance = balance - $1, updated_at = NOW()
			WHERE id = $2 AND deleted_at IS NULL
		`, calc.FeeBalanceAmount.StringFixed(8), input.UserID); err != nil {
			return nil, 0, false, err
		}
		negFee := calc.FeeBalanceAmount.Neg()
		ledgerNote := fmt.Sprintf("发票服务费扣除 (%s，面额 ¥%s，费率 %s%%)", input.InvoiceNo, calc.InvoiceAmountCNY.StringFixed(2), calc.UserFeeRate.StringFixed(2))
		if calc.IncludeFee {
			ledgerNote = fmt.Sprintf("发票服务费扣除 (%s，面额 ¥%s 含税费，费率 %s%%)", input.InvoiceNo, calc.InvoiceAmountCNY.StringFixed(2), calc.UserFeeRate.StringFixed(2))
		}
		if err := insertInvoiceBalanceLedgerRowTx(
			ctx,
			tx,
			input.UserID,
			service.RedeemTypeInvoiceFee,
			negFee,
			"invoice_fee:"+input.InvoiceNo,
			ledgerNote,
		); err != nil {
			return nil, 0, false, err
		}
		balanceDelta, _ = negFee.Float64()
	}

	if err := tx.Commit(); err != nil {
		return nil, 0, false, err
	}

	baseAmtF, _ := calc.BaseAmountCNY.Float64()
	invAmtF, _ := calc.InvoiceAmountCNY.Float64()
	credTotF, _ := calc.CreditedAmountTotal.Float64()
	upRateF, _ := calc.UpstreamFeeRate.Float64()
	surRateF, _ := calc.SurchargeFeeRate.Float64()
	usrRateF, _ := calc.UserFeeRate.Float64()
	convRateF, _ := calc.CNYToBalanceRate.Float64()
	feeCNYF, _ := calc.FeeAmountCNY.Float64()
	feeBalF, _ := calc.FeeBalanceAmount.Float64()

	return &service.InvoiceRequest{
		ID:                  reqID,
		InvoiceNo:           input.InvoiceNo,
		UserID:              input.UserID,
		UserEmail:           userEmail,
		IdempotencyKey:      input.IdempotencyKey,
		Status:              service.InvoiceStatusPendingReview,
		RedFlushStatus:      service.InvoiceRedFlushNone,
		OrderCount:          calc.OrderCount,
		BaseAmountCNY:       baseAmtF,
		InvoiceAmountCNY:    invAmtF,
		CreditedAmountTotal: credTotF,
		IncludeFee:          calc.IncludeFee,
		UpstreamFeeRate:     upRateF,
		SurchargeFeeRate:    surRateF,
		UserFeeRate:         usrRateF,
		CNYToBalanceRate:    convRateF,
		FeeAmountCNY:        feeCNYF,
		FeeBalanceAmount:    feeBalF,
		FeeDeducted:         feeDeducted,
		BuyerName:           input.BuyerName,
		BuyerTaxID:          input.BuyerTaxID,
		Category:            input.Category,
		Seller:              input.Seller,
		TaxRate:             input.TaxRate,
		ItemName:            input.ItemName,
		Specification:       input.Specification,
		Unit:                input.Unit,
		Remark:              input.Remark,
		Orders:              linkedOrders,
		RedeemItems:         linkedRedeemItems,
		CreatedAt:           createdAt,
		UpdatedAt:           updatedAt,
	}, balanceDelta, false, nil
}

func insertInvoiceBalanceLedgerRowTx(
	ctx context.Context,
	tx *sql.Tx,
	userID int64,
	ledgerType string,
	delta decimal.Decimal,
	sourceRef string,
	notes string,
) error {
	rawCode, err := service.GenerateRedeemCode()
	if err != nil {
		return fmt.Errorf("generate invoice ledger code: %w", err)
	}
	sum := sha256.Sum256([]byte(rawCode))
	codeHash := hex.EncodeToString(sum[:])
	codePrefix := rawCode
	if len(codePrefix) > 8 {
		codePrefix = codePrefix[:8]
	}
	now := time.Now()
	var redeemID int64
	if err := tx.QueryRowContext(ctx, `
		INSERT INTO redeem_codes (
			code, code_hash, code_prefix, type, value, status,
			used_by, used_at, notes, source_ref, validity_days, created_at
		) VALUES (
			NULL, $1, $2, $3, $4, $5,
			$6, $7, $8, $9, 0, $7
		)
		RETURNING id
	`,
		codeHash,
		codePrefix,
		ledgerType,
		delta.StringFixed(8),
		service.StatusUsed,
		userID,
		now,
		notes,
		sourceRef,
	).Scan(&redeemID); err != nil {
		return fmt.Errorf("insert invoice balance ledger row: %w", err)
	}
	if _, err := tx.ExecContext(ctx, upsertRedeemCodeHashSQL, redeemID, codeHash, codePrefix, now); err != nil {
		return fmt.Errorf("upsert invoice balance ledger hash: %w", err)
	}
	return nil
}

func sameInvoiceIdempotencyPayload(existing *service.InvoiceRequest, sortedOrderIDs, sortedRedeemIDs []int64, input service.CreateInvoiceRequestAtomicInput) bool {
	return service.SameInvoiceIdempotencyPayloadItemsWithOptions(
		existing,
		sortedOrderIDs,
		sortedRedeemIDs,
		input.BuyerName,
		input.BuyerTaxID,
		input.Category,
		input.Seller,
		input.TaxRate,
		input.ItemName,
		input.ItemNameOmitted,
		input.Specification,
		input.Unit,
		input.Remark,
		input.IncludeFee,
	)
}

const invoiceRequestSelectColumns = `
	id, invoice_no, user_id, user_email, idempotency_key, status,
	upstream_invoice_id, upstream_status, red_flush_status, downloadable, upstream_refunded,
	order_count, invoice_amount_cny::text, credited_amount_total::text,
	upstream_fee_rate::text, surcharge_fee_rate::text, user_fee_rate::text,
	cny_to_balance_rate::text, fee_amount_cny::text, fee_balance_amount::text, upstream_charge_cny::text,
	fee_deducted, fee_refunded, fee_refunded_at, fee_refund_reason,
	buyer_name, buyer_tax_id, category, seller, tax_rate,
	item_name, specification, unit, remark,
	reviewed_by, reviewed_at, reject_reason, submitted_at, completed_at,
	last_error, last_synced_at, last_webhook_sequence, upstream_snapshot,
	created_at, updated_at
`

const invoiceRequestSelectColumnsAliased = `
	ir.id, ir.invoice_no, ir.user_id, ir.user_email, ir.idempotency_key, ir.status,
	ir.upstream_invoice_id, ir.upstream_status, ir.red_flush_status, ir.downloadable, ir.upstream_refunded,
	ir.order_count, ir.invoice_amount_cny::text, ir.credited_amount_total::text,
	ir.upstream_fee_rate::text, ir.surcharge_fee_rate::text, ir.user_fee_rate::text,
	ir.cny_to_balance_rate::text, ir.fee_amount_cny::text, ir.fee_balance_amount::text, ir.upstream_charge_cny::text,
	ir.fee_deducted, ir.fee_refunded, ir.fee_refunded_at, ir.fee_refund_reason,
	ir.buyer_name, ir.buyer_tax_id, ir.category, ir.seller, ir.tax_rate,
	ir.item_name, ir.specification, ir.unit, ir.remark,
	ir.reviewed_by, ir.reviewed_at, ir.reject_reason, ir.submitted_at, ir.completed_at,
	ir.last_error, ir.last_synced_at, ir.last_webhook_sequence, ir.upstream_snapshot,
	ir.created_at, ir.updated_at
`

type invoiceRowScanner interface {
	Scan(dest ...any) error
}

func scanInvoiceRequestRow(scanner invoiceRowScanner) (*service.InvoiceRequest, error) {
	return scanInvoiceRequestRowInternal(scanner, false)
}

func scanInvoiceRequestRowWithSubsite(scanner invoiceRowScanner) (*service.InvoiceRequest, error) {
	return scanInvoiceRequestRowInternal(scanner, true)
}

func scanInvoiceRequestRowInternal(scanner invoiceRowScanner, withSubsite bool) (*service.InvoiceRequest, error) {
	var (
		req           service.InvoiceRequest
		invAmtS       string
		credTotS      string
		upRateS       string
		surRateS      string
		usrRateS      string
		convRateS     string
		feeCNYS       string
		feeBalS       string
		upChargeS     string
		feeRefundAt   sql.NullTime
		reviewedBy    sql.NullInt64
		reviewedAt    sql.NullTime
		submittedAt   sql.NullTime
		completedAt   sql.NullTime
		lastSyncedAt  sql.NullTime
		snapshotRaw   []byte
		subsiteID     sql.NullInt64
		subsiteName   string
		subsiteDomain string
	)
	dest := []any{
		&req.ID, &req.InvoiceNo, &req.UserID, &req.UserEmail, &req.IdempotencyKey, &req.Status,
		&req.UpstreamInvoiceID, &req.UpstreamStatus, &req.RedFlushStatus, &req.Downloadable, &req.UpstreamRefunded,
		&req.OrderCount, &invAmtS, &credTotS,
		&upRateS, &surRateS, &usrRateS,
		&convRateS, &feeCNYS, &feeBalS, &upChargeS,
		&req.FeeDeducted, &req.FeeRefunded, &feeRefundAt, &req.FeeRefundReason,
		&req.BuyerName, &req.BuyerTaxID, &req.Category, &req.Seller, &req.TaxRate,
		&req.ItemName, &req.Specification, &req.Unit, &req.Remark,
		&reviewedBy, &reviewedAt, &req.RejectReason, &submittedAt, &completedAt,
		&req.LastError, &lastSyncedAt, &req.LastWebhookSequence, &snapshotRaw,
		&req.CreatedAt, &req.UpdatedAt,
	}
	if withSubsite {
		dest = append(dest, &subsiteID, &subsiteName, &subsiteDomain)
	}
	if err := scanner.Scan(dest...); err != nil {
		return nil, err
	}
	if withSubsite && subsiteID.Valid && subsiteID.Int64 > 0 {
		req.SubsiteID = subsiteID.Int64
		req.SubsiteName = strings.TrimSpace(subsiteName)
		req.SubsiteDomain = strings.TrimSpace(subsiteDomain)
	}
	req.InvoiceAmountCNY, _ = parseInvoiceDecimal(invAmtS).Float64()
	req.CreditedAmountTotal, _ = parseInvoiceDecimal(credTotS).Float64()
	req.UpstreamFeeRate, _ = parseInvoiceDecimal(upRateS).Float64()
	req.SurchargeFeeRate, _ = parseInvoiceDecimal(surRateS).Float64()
	req.UserFeeRate, _ = parseInvoiceDecimal(usrRateS).Float64()
	req.CNYToBalanceRate, _ = parseInvoiceDecimal(convRateS).Float64()
	req.FeeAmountCNY, _ = parseInvoiceDecimal(feeCNYS).Float64()
	req.FeeBalanceAmount, _ = parseInvoiceDecimal(feeBalS).Float64()
	req.UpstreamChargeCNY, _ = parseInvoiceDecimal(upChargeS).Float64()
	if feeRefundAt.Valid {
		t := feeRefundAt.Time
		req.FeeRefundedAt = &t
	}
	if reviewedBy.Valid {
		v := reviewedBy.Int64
		req.ReviewedBy = &v
	}
	if reviewedAt.Valid {
		t := reviewedAt.Time
		req.ReviewedAt = &t
	}
	if submittedAt.Valid {
		t := submittedAt.Time
		req.SubmittedAt = &t
	}
	if completedAt.Valid {
		t := completedAt.Time
		req.CompletedAt = &t
	}
	if lastSyncedAt.Valid {
		t := lastSyncedAt.Time
		req.LastSyncedAt = &t
	}
	if len(snapshotRaw) > 0 && json.Valid(snapshotRaw) {
		req.UpstreamSnapshot = append(json.RawMessage(nil), snapshotRaw...)
	}
	return &req, nil
}

func loadInvoiceOrdersByRequestIDs(ctx context.Context, q subsiteSQLQuerier, reqIDs []int64) (map[int64][]service.InvoiceRequestOrder, error) {
	out := make(map[int64][]service.InvoiceRequestOrder, len(reqIDs))
	if len(reqIDs) == 0 {
		return out, nil
	}
	rows, err := q.QueryContext(ctx, `
		SELECT
			id, invoice_request_id, payment_order_id, user_id,
			order_out_trade_no, order_type, order_pay_amount_cny::text, order_credited_amount::text,
			active, created_at
		FROM invoice_request_orders
		WHERE invoice_request_id = ANY($1)
		ORDER BY payment_order_id ASC
	`, pq.Array(reqIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			item    service.InvoiceRequestOrder
			payStr  string
			credStr string
		)
		if scanErr := rows.Scan(
			&item.ID, &item.InvoiceRequestID, &item.PaymentOrderID, &item.UserID,
			&item.OrderOutTradeNo, &item.OrderType, &payStr, &credStr,
			&item.Active, &item.CreatedAt,
		); scanErr != nil {
			return nil, scanErr
		}
		item.OrderPayAmountCNY, _ = parseInvoiceDecimal(payStr).Float64()
		item.OrderCreditedAmount, _ = parseInvoiceDecimal(credStr).Float64()
		out[item.InvoiceRequestID] = append(out[item.InvoiceRequestID], item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func loadInvoiceRedeemItemsByRequestIDs(ctx context.Context, q subsiteSQLQuerier, reqIDs []int64) (map[int64][]service.InvoiceRequestRedeemItem, error) {
	out := make(map[int64][]service.InvoiceRequestRedeemItem, len(reqIDs))
	if len(reqIDs) == 0 {
		return out, nil
	}
	rows, err := q.QueryContext(ctx, `
		SELECT
			id, invoice_request_id, redeem_code_id, user_id,
			code_display, redeem_type, item_pay_amount_cny::text, item_credited_amount::text,
			active, created_at
		FROM invoice_request_redeem_codes
		WHERE invoice_request_id = ANY($1)
		ORDER BY redeem_code_id ASC
	`, pq.Array(reqIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var (
			item    service.InvoiceRequestRedeemItem
			payStr  string
			credStr string
		)
		if scanErr := rows.Scan(
			&item.ID, &item.InvoiceRequestID, &item.RedeemCodeID, &item.UserID,
			&item.CodeDisplay, &item.RedeemType, &payStr, &credStr,
			&item.Active, &item.CreatedAt,
		); scanErr != nil {
			return nil, scanErr
		}
		item.ItemPayAmountCNY, _ = parseInvoiceDecimal(payStr).Float64()
		item.ItemCreditedAmount, _ = parseInvoiceDecimal(credStr).Float64()
		out[item.InvoiceRequestID] = append(out[item.InvoiceRequestID], item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func populateInvoiceRequestItems(ctx context.Context, q subsiteSQLQuerier, items []*service.InvoiceRequest) error {
	if len(items) == 0 {
		return nil
	}
	reqIDs := make([]int64, 0, len(items))
	for _, it := range items {
		if it != nil && it.ID > 0 {
			reqIDs = append(reqIDs, it.ID)
		}
	}
	if len(reqIDs) == 0 {
		return nil
	}
	ordersMap, err := loadInvoiceOrdersByRequestIDs(ctx, q, reqIDs)
	if err != nil {
		return err
	}
	for _, it := range items {
		if it == nil {
			continue
		}
		it.Orders = ordersMap[it.ID]
	}
	redeemMap, err := loadInvoiceRedeemItemsByRequestIDs(ctx, q, reqIDs)
	if err != nil {
		return err
	}
	for _, it := range items {
		if it == nil {
			continue
		}
		it.RedeemItems = redeemMap[it.ID]
		it.PopulateDerivedFeeInclusion()
	}
	return nil
}

func loadInvoiceRequestByIdempotencyKeyTx(ctx context.Context, tx *sql.Tx, userID int64, key string) (*service.InvoiceRequest, error) {
	row := tx.QueryRowContext(ctx, `
		SELECT `+invoiceRequestSelectColumns+`
		FROM invoice_requests
		WHERE user_id = $1 AND idempotency_key = $2
	`, userID, key)
	req, err := scanInvoiceRequestRow(row)
	if err != nil {
		return nil, err
	}
	if err := populateInvoiceRequestItems(ctx, tx, []*service.InvoiceRequest{req}); err != nil {
		return nil, err
	}
	return req, nil
}

func (r *invoiceRepository) WithConfigLock(ctx context.Context, fn func(context.Context) error) error {
	if r == nil || r.db == nil {
		return fn(ctx)
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('invoice_config_update', 0))`); err != nil {
		return err
	}
	if err := fn(ctx); err != nil {
		return err
	}
	return tx.Commit()
}

func (r *invoiceRepository) WithConfigLockTx(ctx context.Context, fn func(txCtx context.Context, txRepo service.InvoiceConfigTxRepository) error) error {
	if r == nil || r.db == nil {
		return service.ErrServiceUnavailable
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('invoice_config_update', 0))`); err != nil {
		return err
	}
	if err := fn(ctx, &invoiceConfigTxRepo{tx: tx}); err != nil {
		return err
	}
	return tx.Commit()
}

func (t *invoiceConfigTxRepo) GetSettingsMapTx(ctx context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	if t == nil || t.tx == nil || len(keys) == 0 {
		return out, nil
	}
	rows, err := t.tx.QueryContext(ctx, `
		SELECT key, value
		FROM settings
		WHERE key = ANY($1)
	`, pq.Array(keys))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var k, rawVal string
		if scanErr := rows.Scan(&k, &rawVal); scanErr != nil {
			return nil, scanErr
		}
		val, decErr := decodeSettingValue(k, rawVal)
		if decErr != nil {
			return nil, decErr
		}
		out[k] = val
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (t *invoiceConfigTxRepo) UpsertSettingsMapTx(ctx context.Context, updates map[string]string) error {
	if t == nil || t.tx == nil || len(updates) == 0 {
		return nil
	}
	keys := make([]string, 0, len(updates))
	for k := range updates {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	placeholders := make([]string, 0, len(keys))
	args := make([]any, 0, len(keys)*2)
	for i, k := range keys {
		encoded, encErr := encodeSettingValue(k, updates[k])
		if encErr != nil {
			return encErr
		}
		placeholders = append(placeholders, fmt.Sprintf("($%d, $%d, NOW())", i*2+1, i*2+2))
		args = append(args, k, encoded)
	}
	query := `INSERT INTO settings (key, value, updated_at) VALUES ` +
		strings.Join(placeholders, ", ") +
		` ON CONFLICT (key) DO UPDATE SET value = EXCLUDED.value, updated_at = NOW()`
	_, err := t.tx.ExecContext(ctx, query, args...)
	return err
}

func (t *invoiceConfigTxRepo) CountActiveUpstreamInvoicesTx(ctx context.Context) (int64, error) {
	if t == nil || t.tx == nil {
		return 0, service.ErrServiceUnavailable
	}
	return countActiveUpstreamInvoicesQuery(ctx, t.tx)
}

func (t *invoiceConfigTxRepo) CountUncertainUpstreamInvoicesTx(ctx context.Context) (int64, error) {
	if t == nil || t.tx == nil {
		return 0, service.ErrServiceUnavailable
	}
	return countUncertainUpstreamInvoicesQuery(ctx, t.tx)
}

func (t *invoiceConfigTxRepo) GetActiveUpstreamInvoiceSampleTx(ctx context.Context) (*service.InvoiceRequest, error) {
	if t == nil || t.tx == nil {
		return nil, service.ErrServiceUnavailable
	}
	return getActiveUpstreamInvoiceSampleQuery(ctx, t.tx)
}

func (t *invoiceConfigTxRepo) ClaimForApproveSubmitTx(ctx context.Context, id, operatorUserID int64, allowRetry bool) (*service.InvoiceRequest, bool, error) {
	if t == nil || t.tx == nil {
		return nil, false, service.ErrServiceUnavailable
	}
	return claimForApproveSubmitWithTx(ctx, t.tx, id, operatorUserID, allowRetry)
}

func (r *invoiceRepository) GetByUserAndIdempotencyKey(ctx context.Context, userID int64, key string) (*service.InvoiceRequest, error) {
	if r == nil || r.db == nil || userID <= 0 || strings.TrimSpace(key) == "" {
		return nil, nil
	}
	row := r.db.QueryRowContext(ctx, `
		SELECT `+invoiceRequestSelectColumns+`
		FROM invoice_requests
		WHERE user_id = $1 AND idempotency_key = $2
	`, userID, key)
	req, err := scanInvoiceRequestRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := populateInvoiceRequestItems(ctx, r.db, []*service.InvoiceRequest{req}); err != nil {
		return nil, err
	}
	return req, nil
}

func (r *invoiceRepository) ClaimForApproveSubmit(ctx context.Context, id, adminID int64, allowRetry bool) (*service.InvoiceRequest, bool, error) {
	if r == nil || r.db == nil {
		return nil, false, service.ErrServiceUnavailable
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = tx.Rollback() }()

	req, fromUnknown, err := claimForApproveSubmitWithTx(ctx, tx, id, adminID, allowRetry)
	if err != nil {
		return nil, false, err
	}
	if err := tx.Commit(); err != nil {
		return nil, false, err
	}
	return req, fromUnknown, nil
}

func claimForApproveSubmitWithTx(ctx context.Context, tx *sql.Tx, id, adminID int64, allowRetry bool) (*service.InvoiceRequest, bool, error) {
	var prevStatus string
	err := tx.QueryRowContext(ctx, `
		SELECT status
		FROM invoice_requests
		WHERE id = $1
		FOR UPDATE
	`, id).Scan(&prevStatus)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, infraerrors.NotFound("INVOICE_NOT_FOUND", "invoice request not found")
	}
	if err != nil {
		return nil, false, err
	}
	fromUnknown := prevStatus == service.InvoiceStatusUnknown
	if prevStatus != service.InvoiceStatusPendingReview && (!allowRetry || !fromUnknown) {
		return nil, false, infraerrors.Conflict("INVOICE_STATUS_CONFLICT", "invoice request is not in a reviewable state or is already being submitted")
	}

	reviewedByParam := sql.NullInt64{Int64: adminID, Valid: adminID > 0}
	req, err := scanInvoiceRequestRow(tx.QueryRowContext(ctx, `
		UPDATE invoice_requests
		SET status = 'SUBMITTING',
			reviewed_by = COALESCE(reviewed_by, $2),
			reviewed_at = COALESCE(reviewed_at, clock_timestamp()),
			last_error = '',
			updated_at = clock_timestamp()
		WHERE id = $1
		RETURNING `+invoiceRequestSelectColumns, id, reviewedByParam))
	if err != nil {
		return nil, false, err
	}
	// Load linked orders & redeem items inside the same transaction so any read failure rolls back SUBMITTING cleanly.
	if err := populateInvoiceRequestItems(ctx, tx, []*service.InvoiceRequest{req}); err != nil {
		return nil, false, err
	}
	return req, fromUnknown, nil
}

func (r *invoiceRepository) RevertSubmittingToPendingReview(ctx context.Context, id int64, expectedUpdatedAt time.Time, lastError string) (*service.InvoiceRequest, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	req, err := scanInvoiceRequestRow(r.db.QueryRowContext(ctx, `
		UPDATE invoice_requests
		SET status = 'PENDING_REVIEW',
			reviewed_at = CASE WHEN reviewed_by IS NULL THEN NULL ELSE reviewed_at END,
			last_error = $2,
			updated_at = NOW()
		WHERE id = $1 AND status = 'SUBMITTING' AND updated_at = $3
		RETURNING `+invoiceRequestSelectColumns, id, strings.TrimSpace(lastError), expectedUpdatedAt))
	if errors.Is(err, sql.ErrNoRows) {
		// Claim was already superseded by sync recovery or a newer approval; leave untouched.
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_ = populateInvoiceRequestItems(ctx, r.db, []*service.InvoiceRequest{req})
	return req, nil
}

func (r *invoiceRepository) RevertUnknownToPendingReview(ctx context.Context, id int64, expectedUpdatedAt time.Time, lastError string) (*service.InvoiceRequest, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	req, err := scanInvoiceRequestRow(tx.QueryRowContext(ctx, `
		UPDATE invoice_requests
		SET status = 'PENDING_REVIEW',
			reviewed_at = CASE WHEN reviewed_by IS NULL THEN NULL ELSE reviewed_at END,
			last_error = $2,
			updated_at = NOW()
		WHERE id = $1
		  AND status = 'UNKNOWN'
		  AND COALESCE(upstream_invoice_id, '') = ''
		  AND updated_at = $3
		RETURNING `+invoiceRequestSelectColumns, id, strings.TrimSpace(lastError), expectedUpdatedAt))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if err := populateInvoiceRequestItems(ctx, tx, []*service.InvoiceRequest{req}); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return req, nil
}

func (r *invoiceRepository) MarkSubmittingUnknown(ctx context.Context, id int64, expectedUpdatedAt *time.Time, lastError string) (*service.InvoiceRequest, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	var row *sql.Row
	if expectedUpdatedAt != nil && !expectedUpdatedAt.IsZero() {
		row = r.db.QueryRowContext(ctx, `
			UPDATE invoice_requests
			SET status = 'UNKNOWN',
				last_error = $2,
				updated_at = NOW()
			WHERE id = $1 AND status = 'SUBMITTING' AND updated_at = $3
			RETURNING `+invoiceRequestSelectColumns, id, strings.TrimSpace(lastError), *expectedUpdatedAt)
	} else {
		row = r.db.QueryRowContext(ctx, `
			UPDATE invoice_requests
			SET status = 'UNKNOWN',
				last_error = $2,
				updated_at = NOW()
			WHERE id = $1 AND status = 'SUBMITTING'
			RETURNING `+invoiceRequestSelectColumns, id, strings.TrimSpace(lastError))
	}
	req, err := scanInvoiceRequestRow(row)
	if errors.Is(err, sql.ErrNoRows) {
		// Row was already updated by a newer approval or webhook; leave untouched.
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	_ = populateInvoiceRequestItems(ctx, r.db, []*service.InvoiceRequest{req})
	return req, nil
}

func (r *invoiceRepository) RejectPendingRequestAtomic(ctx context.Context, id, adminID int64, reason string) (*service.InvoiceRequest, float64, error) {
	if r == nil || r.db == nil {
		return nil, 0, service.ErrServiceUnavailable
	}
	reason = strings.TrimSpace(reason)

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = tx.Rollback() }()

	// Lock order invariant across all invoice transactions: users -> invoice_requests -> invoice_request_orders.
	// Read immutable user_id lock-free first so we can acquire users FOR UPDATE before invoice_requests,
	// eliminating AB-BA deadlocks with CreateInvoiceRequestAtomic.
	var lockedUserID int64
	err = tx.QueryRowContext(ctx, `SELECT user_id FROM invoice_requests WHERE id = $1`, id).Scan(&lockedUserID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, infraerrors.NotFound("INVOICE_NOT_FOUND", "invoice request not found")
	}
	if err != nil {
		return nil, 0, err
	}

	var userActive bool
	err = tx.QueryRowContext(ctx, `SELECT deleted_at IS NULL FROM users WHERE id = $1 FOR UPDATE`, lockedUserID).Scan(&userActive)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, 0, err
	}

	current, err := scanInvoiceRequestRow(tx.QueryRowContext(ctx, `
		SELECT `+invoiceRequestSelectColumns+`
		FROM invoice_requests
		WHERE id = $1
		FOR UPDATE
	`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, infraerrors.NotFound("INVOICE_NOT_FOUND", "invoice request not found")
	}
	if err != nil {
		return nil, 0, err
	}
	if current.UserID != lockedUserID {
		return nil, 0, infraerrors.Conflict("INVOICE_USER_MISMATCH", "invoice owner mismatch")
	}
	if current.Status != service.InvoiceStatusPendingReview {
		return nil, 0, infraerrors.Conflict("INVOICE_STATUS_CONFLICT", "only pending review invoice requests can be rejected")
	}

	var (
		feeBalStr   string
		refundDelta float64
	)
	if err := tx.QueryRowContext(ctx, `SELECT fee_balance_amount::text FROM invoice_requests WHERE id = $1`, id).Scan(&feeBalStr); err != nil {
		return nil, 0, err
	}
	feeBalDec := parseInvoiceDecimal(feeBalStr).Truncate(8)
	shouldRefund := userActive && current.FeeDeducted && !current.FeeRefunded && feeBalDec.GreaterThan(decimal.Zero)

	refundReason := "管理员审核拒绝"
	if reason != "" {
		refundReason = "管理员审核拒绝：" + reason
	}

	updated, err := scanInvoiceRequestRow(tx.QueryRowContext(ctx, `
		UPDATE invoice_requests
		SET status = 'REJECTED',
			reviewed_by = $2,
			reviewed_at = NOW(),
			reject_reason = $3,
			fee_refunded = CASE WHEN $4 THEN TRUE ELSE fee_refunded END,
			fee_refunded_at = CASE WHEN $4 THEN NOW() ELSE fee_refunded_at END,
			fee_refund_reason = CASE WHEN $4 THEN $5 ELSE fee_refund_reason END,
			updated_at = NOW()
		WHERE id = $1
		RETURNING `+invoiceRequestSelectColumns, id, adminID, reason, shouldRefund, refundReason))
	if err != nil {
		return nil, 0, err
	}

	if _, err := tx.ExecContext(ctx, `
		UPDATE invoice_request_orders
		SET active = FALSE
		WHERE invoice_request_id = $1 AND active = TRUE
	`, id); err != nil {
		return nil, 0, err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE invoice_request_redeem_codes
		SET active = FALSE
		WHERE invoice_request_id = $1 AND active = TRUE
	`, id); err != nil {
		return nil, 0, err
	}

	if shouldRefund {
		res, err := tx.ExecContext(ctx, `
			UPDATE users
			SET balance = balance + $1, updated_at = NOW()
			WHERE id = $2 AND deleted_at IS NULL
		`, feeBalDec.StringFixed(8), current.UserID)
		if err != nil {
			return nil, 0, err
		}
		if affected, _ := res.RowsAffected(); affected > 0 {
			if err := insertInvoiceBalanceLedgerRowTx(
				ctx,
				tx,
				current.UserID,
				service.RedeemTypeInvoiceFeeRefund,
				feeBalDec,
				"invoice_fee_refund:"+current.InvoiceNo,
				fmt.Sprintf("发票服务费退回 (%s：%s)", current.InvoiceNo, refundReason),
			); err != nil {
				return nil, 0, err
			}
			refundDelta, _ = feeBalDec.Float64()
		}
	}

	if err := populateInvoiceRequestItems(ctx, tx, []*service.InvoiceRequest{updated}); err != nil {
		return nil, 0, err
	}

	if err := tx.Commit(); err != nil {
		return nil, 0, err
	}
	return updated, refundDelta, nil
}

func (r *invoiceRepository) ApplyUpstreamStateAtomic(ctx context.Context, input service.ApplyUpstreamStateInput) (*service.InvoiceRequest, float64, bool, error) {
	if r == nil || r.db == nil {
		return nil, 0, false, service.ErrServiceUnavailable
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, 0, false, err
	}
	defer func() { _ = tx.Rollback() }()

	if input.WebhookEventID != "" {
		res, insErr := tx.ExecContext(ctx, `
			INSERT INTO invoice_webhook_events (event_id, event_type, sequence, invoice_no, received_at)
			VALUES ($1, $2, $3, $4, NOW())
			ON CONFLICT (event_id) DO NOTHING
		`, input.WebhookEventID, input.WebhookEventType, input.WebhookSequence, input.InvoiceNo)
		if insErr != nil {
			return nil, 0, false, insErr
		}
		affected, _ := res.RowsAffected()
		if affected == 0 {
			return nil, 0, true, nil
		}
	}

	// Lock order invariant: read immutable user_id lock-free first, then lock users FOR UPDATE
	// before locking invoice_requests FOR UPDATE to prevent AB-BA deadlocks with CreateInvoiceRequestAtomic.
	var lockedUserID int64
	if input.RequestID > 0 {
		err = tx.QueryRowContext(ctx, `SELECT user_id FROM invoice_requests WHERE id = $1`, input.RequestID).Scan(&lockedUserID)
	} else {
		err = tx.QueryRowContext(ctx, `SELECT user_id FROM invoice_requests WHERE invoice_no = $1`, input.InvoiceNo).Scan(&lockedUserID)
	}
	if errors.Is(err, sql.ErrNoRows) {
		if input.WebhookEventID != "" {
			// Record event for unknown invoice_no (e.g. web-created invoice on same upstream account) and ack 204 cleanly.
			if cErr := tx.Commit(); cErr != nil {
				return nil, 0, false, cErr
			}
			return nil, 0, true, nil
		}
		return nil, 0, false, infraerrors.NotFound("INVOICE_NOT_FOUND", "invoice request not found")
	}
	if err != nil {
		return nil, 0, false, err
	}

	var userActive bool
	err = tx.QueryRowContext(ctx, `SELECT deleted_at IS NULL FROM users WHERE id = $1 FOR UPDATE`, lockedUserID).Scan(&userActive)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, 0, false, err
	}

	var current *service.InvoiceRequest
	if input.RequestID > 0 {
		current, err = scanInvoiceRequestRow(tx.QueryRowContext(ctx, `
			SELECT `+invoiceRequestSelectColumns+`
			FROM invoice_requests
			WHERE id = $1
			FOR UPDATE
		`, input.RequestID))
	} else {
		current, err = scanInvoiceRequestRow(tx.QueryRowContext(ctx, `
			SELECT `+invoiceRequestSelectColumns+`
			FROM invoice_requests
			WHERE invoice_no = $1
			FOR UPDATE
		`, input.InvoiceNo))
	}
	if errors.Is(err, sql.ErrNoRows) {
		if input.WebhookEventID != "" {
			if cErr := tx.Commit(); cErr != nil {
				return nil, 0, false, cErr
			}
			return nil, 0, true, nil
		}
		return nil, 0, false, infraerrors.NotFound("INVOICE_NOT_FOUND", "invoice request not found")
	}
	if err != nil {
		return nil, 0, false, err
	}
	if current.UserID != lockedUserID {
		return nil, 0, false, infraerrors.Conflict("INVOICE_USER_MISMATCH", "invoice owner mismatch")
	}
	if current.Status == service.InvoiceStatusPendingReview {
		return nil, 0, false, infraerrors.Conflict("INVOICE_NOT_SUBMITTED", "invoice request has not been approved and submitted upstream")
	}

	if input.WebhookSequence > 0 && current.LastWebhookSequence >= input.WebhookSequence {
		if cErr := tx.Commit(); cErr != nil {
			return nil, 0, false, cErr
		}
		return current, 0, true, nil
	}

	candidateStatus := normalizeUpstreamStatus(input.UpstreamStatus, current.Status)
	regressed := false
	nextStatus := candidateStatus
	if invoiceStatusRank(candidateStatus) < invoiceStatusRank(current.Status) {
		// Monotonic guard: never let a stale CreateInvoice/Sync response (WebhookSequence == 0)
		// regress COMPLETED/PENDING/CANCELLED/REJECTED back to QUEUED/SUBMITTING/UNKNOWN.
		nextStatus = current.Status
		regressed = true
	}

	incomingRedFlush := strings.ToUpper(strings.TrimSpace(input.RedFlushStatus))
	if current.RedFlushStatus == service.InvoiceRedFlushCompleted && incomingRedFlush != service.InvoiceRedFlushCompleted {
		// Minor-2 monotonic guard: once red-flushed, never let a delayed pre-red-flush
		// COMPLETED webhook overwrite upstream_snapshot or upstream_status.
		regressed = true
	}

	nextRedFlush := incomingRedFlush
	if nextRedFlush == "" {
		nextRedFlush = current.RedFlushStatus
	}
	if nextRedFlush == "" {
		nextRedFlush = service.InvoiceRedFlushNone
	}
	if current.RedFlushStatus == service.InvoiceRedFlushCompleted {
		nextRedFlush = service.InvoiceRedFlushCompleted
	}

	nextDownloadable := current.Downloadable || input.Downloadable
	if nextRedFlush == service.InvoiceRedFlushCompleted || nextStatus == service.InvoiceStatusCancelled || nextStatus == service.InvoiceStatusRejected {
		nextDownloadable = false
	}

	nextUpstreamID := strings.TrimSpace(input.UpstreamInvoiceID)
	if nextUpstreamID == "" {
		nextUpstreamID = current.UpstreamInvoiceID
	}
	nextUpstreamStatus := strings.ToUpper(strings.TrimSpace(input.UpstreamStatus))
	if nextUpstreamStatus == "" || regressed {
		nextUpstreamStatus = current.UpstreamStatus
	}
	nextWebhookSeq := current.LastWebhookSequence
	if input.WebhookSequence > nextWebhookSeq {
		nextWebhookSeq = input.WebhookSequence
	}

	snapshotJSON := "{}"
	if !regressed && len(input.UpstreamSnapshot) > 0 && json.Valid(input.UpstreamSnapshot) {
		snapshotJSON = string(input.UpstreamSnapshot)
	} else if len(current.UpstreamSnapshot) > 0 && json.Valid(current.UpstreamSnapshot) {
		snapshotJSON = string(current.UpstreamSnapshot)
	}

	var feeBalStr string
	if err := tx.QueryRowContext(ctx, `SELECT fee_balance_amount::text FROM invoice_requests WHERE id = $1`, current.ID).Scan(&feeBalStr); err != nil {
		return nil, 0, false, err
	}
	feeBalDec := parseInvoiceDecimal(feeBalStr).Truncate(8)

	isCancelledOrRejected := nextStatus == service.InvoiceStatusCancelled || nextStatus == service.InvoiceStatusRejected
	isRedFlushed := nextRedFlush == service.InvoiceRedFlushCompleted
	effectiveUpstreamRefunded := current.UpstreamRefunded || input.UpstreamRefunded
	shouldReleaseOrders := isCancelledOrRejected || isRedFlushed
	// Major-4 guardrail: on red-flush completion, release linked orders/redeems so the user
	// may re-apply, but ONLY refund the platform service fee automatically when upstream
	// actually refunded the merchant charge (UpstreamRefunded == true).
	shouldRefund := userActive && (isCancelledOrRejected || (isRedFlushed && effectiveUpstreamRefunded)) &&
		current.FeeDeducted && !current.FeeRefunded && feeBalDec.GreaterThan(decimal.Zero)

	refundReason := strings.TrimSpace(input.RefundReason)
	if refundReason == "" {
		switch {
		case isRedFlushed:
			refundReason = "发票已红冲退费"
		case nextStatus == service.InvoiceStatusCancelled:
			refundReason = "发票已取消退费"
		case nextStatus == service.InvoiceStatusRejected:
			refundReason = "上游拒绝开票退费"
		}
	}

	upstreamChargeStr := current.UpstreamChargeCNY
	chargeParam := decimal.NewFromFloat(upstreamChargeStr).StringFixed(2)
	if !regressed && input.UpstreamChargeCNY.GreaterThan(decimal.Zero) {
		chargeParam = input.UpstreamChargeCNY.Round(2).StringFixed(2)
	}

	markCompleted := nextStatus == service.InvoiceStatusCompleted && current.CompletedAt == nil

	updated, err := scanInvoiceRequestRow(tx.QueryRowContext(ctx, `
		UPDATE invoice_requests
		SET status = $2,
			upstream_invoice_id = $3,
			upstream_status = $4,
			red_flush_status = $5,
			downloadable = $6,
			upstream_refunded = (upstream_refunded OR $7),
			upstream_charge_cny = $8,
			upstream_snapshot = $9::jsonb,
			last_error = $10,
			last_synced_at = NOW(),
			last_webhook_sequence = $11,
			submitted_at = CASE WHEN $12 THEN COALESCE(submitted_at, NOW()) ELSE submitted_at END,
			completed_at = CASE WHEN $13 THEN NOW() ELSE completed_at END,
			fee_refunded = CASE WHEN $14 THEN TRUE ELSE fee_refunded END,
			fee_refunded_at = CASE WHEN $14 THEN NOW() ELSE fee_refunded_at END,
			fee_refund_reason = CASE WHEN $14 THEN $15 ELSE fee_refund_reason END,
			updated_at = NOW()
		WHERE id = $1
		RETURNING `+invoiceRequestSelectColumns,
		current.ID,
		nextStatus,
		nextUpstreamID,
		nextUpstreamStatus,
		nextRedFlush,
		nextDownloadable,
		input.UpstreamRefunded,
		chargeParam,
		snapshotJSON,
		strings.TrimSpace(input.LastError),
		nextWebhookSeq,
		input.MarkSubmitted,
		markCompleted,
		shouldRefund,
		refundReason,
	))
	if err != nil {
		return nil, 0, false, err
	}

	if shouldReleaseOrders {
		if _, err := tx.ExecContext(ctx, `
			UPDATE invoice_request_orders
			SET active = FALSE
			WHERE invoice_request_id = $1 AND active = TRUE
		`, current.ID); err != nil {
			return nil, 0, false, err
		}
		if _, err := tx.ExecContext(ctx, `
			UPDATE invoice_request_redeem_codes
			SET active = FALSE
			WHERE invoice_request_id = $1 AND active = TRUE
		`, current.ID); err != nil {
			return nil, 0, false, err
		}
	}

	var refundDelta float64
	if shouldRefund {
		res, err := tx.ExecContext(ctx, `
			UPDATE users
			SET balance = balance + $1, updated_at = NOW()
			WHERE id = $2 AND deleted_at IS NULL
		`, feeBalDec.StringFixed(8), current.UserID)
		if err != nil {
			return nil, 0, false, err
		}
		if affected, _ := res.RowsAffected(); affected > 0 {
			if err := insertInvoiceBalanceLedgerRowTx(
				ctx,
				tx,
				current.UserID,
				service.RedeemTypeInvoiceFeeRefund,
				feeBalDec,
				"invoice_fee_refund:"+current.InvoiceNo,
				fmt.Sprintf("发票服务费退回 (%s：%s)", current.InvoiceNo, refundReason),
			); err != nil {
				return nil, 0, false, err
			}
			refundDelta, _ = feeBalDec.Float64()
		}
	}

	if err := populateInvoiceRequestItems(ctx, tx, []*service.InvoiceRequest{updated}); err != nil {
		return nil, 0, false, err
	}

	if err := tx.Commit(); err != nil {
		return nil, 0, false, err
	}
	return updated, refundDelta, false, nil
}

func invoiceStatusRank(status string) int {
	switch strings.ToUpper(strings.TrimSpace(status)) {
	case service.InvoiceStatusPendingReview:
		return 10
	case service.InvoiceStatusSubmitting:
		return 20
	case service.InvoiceStatusUnknown:
		return 25
	case service.InvoiceStatusQueued:
		return 30
	case service.InvoiceStatusPending:
		return 40
	case service.InvoiceStatusCompleted:
		return 50
	case service.InvoiceStatusCancelled, service.InvoiceStatusRejected:
		return 100
	default:
		return 0
	}
}

func normalizeUpstreamStatus(upstreamStatus, fallback string) string {
	switch strings.ToUpper(strings.TrimSpace(upstreamStatus)) {
	case service.InvoiceStatusQueued:
		return service.InvoiceStatusQueued
	case service.InvoiceStatusSubmitting:
		return service.InvoiceStatusSubmitting
	case service.InvoiceStatusUnknown:
		return service.InvoiceStatusUnknown
	case service.InvoiceStatusPending:
		return service.InvoiceStatusPending
	case service.InvoiceStatusCompleted:
		return service.InvoiceStatusCompleted
	case service.InvoiceStatusCancelled:
		return service.InvoiceStatusCancelled
	case service.InvoiceStatusRejected:
		return service.InvoiceStatusRejected
	default:
		return fallback
	}
}

func (r *invoiceRepository) GetByID(ctx context.Context, id int64) (*service.InvoiceRequest, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	req, err := scanInvoiceRequestRow(r.db.QueryRowContext(ctx, `
		SELECT `+invoiceRequestSelectColumns+`
		FROM invoice_requests
		WHERE id = $1
	`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, infraerrors.NotFound("INVOICE_NOT_FOUND", "invoice request not found")
	}
	if err != nil {
		return nil, err
	}
	if err := populateInvoiceRequestItems(ctx, r.db, []*service.InvoiceRequest{req}); err != nil {
		return nil, err
	}
	return req, nil
}

func (r *invoiceRepository) GetByUserAndID(ctx context.Context, userID, id int64) (*service.InvoiceRequest, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	req, err := scanInvoiceRequestRow(r.db.QueryRowContext(ctx, `
		SELECT `+invoiceRequestSelectColumns+`
		FROM invoice_requests
		WHERE id = $1 AND user_id = $2
	`, id, userID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, infraerrors.NotFound("INVOICE_NOT_FOUND", "invoice request not found")
	}
	if err != nil {
		return nil, err
	}
	if err := populateInvoiceRequestItems(ctx, r.db, []*service.InvoiceRequest{req}); err != nil {
		return nil, err
	}
	return req, nil
}

func (r *invoiceRepository) EnrichSubsiteAttribution(ctx context.Context, items []*service.InvoiceRequest) error {
	if r == nil || r.db == nil || len(items) == 0 {
		return nil
	}
	userIDs := make([]int64, 0, len(items))
	seen := make(map[int64]struct{}, len(items))
	for _, it := range items {
		if it == nil || it.UserID <= 0 {
			continue
		}
		if _, ok := seen[it.UserID]; !ok {
			seen[it.UserID] = struct{}{}
			userIDs = append(userIDs, it.UserID)
		}
	}
	if len(userIDs) == 0 {
		return nil
	}
	sort.Slice(userIDs, func(i, j int) bool { return userIDs[i] < userIDs[j] })
	rows, err := r.db.QueryContext(ctx, `
		SELECT
			u.id,
			COALESCE(u.subsite_id, 0),
			COALESCE(s.site_name, ''),
			COALESCE((
				SELECT d.domain
				FROM subsite_domains d
				WHERE d.subsite_id = s.id
				ORDER BY (d.status = 'active') DESC, d.is_primary DESC, d.id ASC
				LIMIT 1
			), '')
		FROM users u
		LEFT JOIN subsites s ON s.id = u.subsite_id
		WHERE u.id = ANY($1)
	`, pq.Array(userIDs))
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()

	type subsiteMeta struct {
		id     int64
		name   string
		domain string
	}
	metaByUser := make(map[int64]subsiteMeta, len(userIDs))
	for rows.Next() {
		var (
			uid    int64
			sid    int64
			name   string
			domain string
		)
		if scanErr := rows.Scan(&uid, &sid, &name, &domain); scanErr != nil {
			return scanErr
		}
		if sid > 0 {
			metaByUser[uid] = subsiteMeta{
				id:     sid,
				name:   strings.TrimSpace(name),
				domain: strings.TrimSpace(domain),
			}
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, it := range items {
		if it == nil {
			continue
		}
		if meta, ok := metaByUser[it.UserID]; ok && meta.id > 0 {
			it.SubsiteID = meta.id
			it.SubsiteName = meta.name
			it.SubsiteDomain = meta.domain
		} else {
			it.SubsiteID = 0
			it.SubsiteName = ""
			it.SubsiteDomain = ""
		}
	}
	return nil
}

func (r *invoiceRepository) List(ctx context.Context, params service.InvoiceListParams) (*service.InvoiceListResult, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	page := params.Page
	if page < 1 {
		page = 1
	}
	pageSize := params.PageSize
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}

	source := strings.ToLower(strings.TrimSpace(params.Source))
	withSubsiteJoin := params.IncludeSubsiteMeta || source == "main" || source == "subsite" || params.SubsiteID > 0

	colPrefix := ""
	if withSubsiteJoin {
		colPrefix = "ir."
	}

	conds := make([]string, 0, 6)
	args := make([]any, 0, 8)
	argPos := 1

	if params.UserID > 0 {
		conds = append(conds, fmt.Sprintf("%suser_id = $%d", colPrefix, argPos))
		args = append(args, params.UserID)
		argPos++
	}
	if st := strings.ToUpper(strings.TrimSpace(params.Status)); st != "" {
		if st == "PROCESSING" {
			conds = append(conds, colPrefix+"status IN ('SUBMITTING', 'QUEUED', 'UNKNOWN', 'PENDING')")
		} else {
			conds = append(conds, fmt.Sprintf("%sstatus = $%d", colPrefix, argPos))
			args = append(args, st)
			argPos++
		}
	}
	if withSubsiteJoin {
		switch source {
		case "main":
			conds = append(conds, "(u.subsite_id IS NULL OR u.subsite_id <= 0)")
		case "subsite":
			conds = append(conds, "(u.subsite_id IS NOT NULL AND u.subsite_id > 0)")
		}
		if params.SubsiteID > 0 {
			conds = append(conds, fmt.Sprintf("u.subsite_id = $%d", argPos))
			args = append(args, params.SubsiteID)
			argPos++
		}
	}
	if q := strings.TrimSpace(params.Search); q != "" {
		escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q)
		likePattern := "%" + escaped + "%"
		if withSubsiteJoin {
			conds = append(conds, fmt.Sprintf(
				"(ir.invoice_no ILIKE $%d ESCAPE '\\' OR ir.buyer_name ILIKE $%d ESCAPE '\\' OR ir.user_email ILIKE $%d ESCAPE '\\' OR ir.upstream_invoice_id ILIKE $%d ESCAPE '\\' OR COALESCE(s.site_name, '') ILIKE $%d ESCAPE '\\' OR EXISTS (SELECT 1 FROM subsite_domains d WHERE d.subsite_id = s.id AND d.domain ILIKE $%d ESCAPE '\\'))",
				argPos, argPos, argPos, argPos, argPos, argPos,
			))
		} else {
			conds = append(conds, fmt.Sprintf("(invoice_no ILIKE $%d ESCAPE '\\' OR buyer_name ILIKE $%d ESCAPE '\\' OR user_email ILIKE $%d ESCAPE '\\' OR upstream_invoice_id ILIKE $%d ESCAPE '\\')", argPos, argPos, argPos, argPos))
		}
		args = append(args, likePattern)
		argPos++
	}

	whereClause := ""
	if len(conds) > 0 {
		whereClause = "WHERE " + strings.Join(conds, " AND ")
	}

	var total int64
	if withSubsiteJoin {
		if err := r.db.QueryRowContext(ctx, `
			SELECT COUNT(*)
			FROM invoice_requests ir
			LEFT JOIN users u ON u.id = ir.user_id
			LEFT JOIN subsites s ON s.id = u.subsite_id
		`+whereClause, args...).Scan(&total); err != nil {
			return nil, err
		}
	} else {
		if err := r.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM invoice_requests "+whereClause, args...).Scan(&total); err != nil {
			return nil, err
		}
	}
	if total == 0 {
		return &service.InvoiceListResult{Items: []service.InvoiceRequest{}, Total: 0}, nil
	}

	offset := (page - 1) * pageSize
	listArgs := append(append([]any{}, args...), pageSize, offset)
	var (
		rows *sql.Rows
		err  error
	)
	if withSubsiteJoin {
		rows, err = r.db.QueryContext(ctx, fmt.Sprintf(`
			SELECT %s,
				COALESCE(u.subsite_id, 0),
				COALESCE(s.site_name, ''),
				COALESCE((
					SELECT d.domain
					FROM subsite_domains d
					WHERE d.subsite_id = s.id
					ORDER BY (d.status = 'active') DESC, d.is_primary DESC, d.id ASC
					LIMIT 1
				), '')
			FROM invoice_requests ir
			LEFT JOIN users u ON u.id = ir.user_id
			LEFT JOIN subsites s ON s.id = u.subsite_id
			%s
			ORDER BY ir.created_at DESC, ir.id DESC
			LIMIT $%d OFFSET $%d
		`, invoiceRequestSelectColumnsAliased, whereClause, argPos, argPos+1), listArgs...)
	} else {
		rows, err = r.db.QueryContext(ctx, fmt.Sprintf(`
			SELECT %s
			FROM invoice_requests
			%s
			ORDER BY created_at DESC, id DESC
			LIMIT $%d OFFSET $%d
		`, invoiceRequestSelectColumns, whereClause, argPos, argPos+1), listArgs...)
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	items := make([]service.InvoiceRequest, 0, pageSize)
	reqIDs := make([]int64, 0, pageSize)
	for rows.Next() {
		var (
			item    *service.InvoiceRequest
			scanErr error
		)
		if withSubsiteJoin {
			item, scanErr = scanInvoiceRequestRowWithSubsite(rows)
		} else {
			item, scanErr = scanInvoiceRequestRow(rows)
		}
		if scanErr != nil {
			return nil, scanErr
		}
		items = append(items, *item)
		reqIDs = append(reqIDs, item.ID)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	ordersMap, err := loadInvoiceOrdersByRequestIDs(ctx, r.db, reqIDs)
	if err != nil {
		return nil, err
	}
	redeemMap, err := loadInvoiceRedeemItemsByRequestIDs(ctx, r.db, reqIDs)
	if err != nil {
		return nil, err
	}
	for i := range items {
		items[i].Orders = ordersMap[items[i].ID]
		items[i].RedeemItems = redeemMap[items[i].ID]
		items[i].PopulateDerivedFeeInclusion()
	}

	return &service.InvoiceListResult{
		Items: items,
		Total: total,
	}, nil
}

func (r *invoiceRepository) GetActiveOrderInvoiceMap(ctx context.Context, userID int64, orderIDs []int64) (map[int64]service.OrderInvoiceSummary, error) {
	out := make(map[int64]service.OrderInvoiceSummary)
	if r == nil || r.db == nil || len(orderIDs) == 0 {
		return out, nil
	}
	sortedIDs := normalizeSortedOrderIDs(orderIDs)
	rows, err := r.db.QueryContext(ctx, `
		SELECT
			iro.payment_order_id,
			ir.id,
			ir.invoice_no,
			ir.status,
			ir.red_flush_status,
			ir.downloadable
		FROM invoice_request_orders AS iro
		JOIN invoice_requests AS ir ON ir.id = iro.invoice_request_id
		WHERE iro.user_id = $1
		  AND iro.payment_order_id = ANY($2)
		  AND iro.active = TRUE
	`, userID, pq.Array(sortedIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var (
			orderID int64
			summary service.OrderInvoiceSummary
		)
		if scanErr := rows.Scan(
			&orderID,
			&summary.InvoiceRequestID,
			&summary.InvoiceNo,
			&summary.Status,
			&summary.RedFlushStatus,
			&summary.Downloadable,
		); scanErr != nil {
			return nil, scanErr
		}
		out[orderID] = summary
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *invoiceRepository) GetActiveRedeemInvoiceMap(ctx context.Context, userID int64, redeemCodeIDs []int64) (map[int64]service.OrderInvoiceSummary, error) {
	out := make(map[int64]service.OrderInvoiceSummary)
	if r == nil || r.db == nil || len(redeemCodeIDs) == 0 {
		return out, nil
	}
	sortedIDs := normalizeSortedOrderIDs(redeemCodeIDs)
	if len(sortedIDs) == 0 {
		return out, nil
	}
	rows, err := r.db.QueryContext(ctx, `
		SELECT
			irrc.redeem_code_id,
			ir.id,
			ir.invoice_no,
			ir.status,
			ir.red_flush_status,
			ir.downloadable
		FROM invoice_request_redeem_codes AS irrc
		JOIN invoice_requests AS ir ON ir.id = irrc.invoice_request_id
		WHERE irrc.user_id = $1
		  AND irrc.redeem_code_id = ANY($2)
		  AND irrc.active = TRUE
	`, userID, pq.Array(sortedIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var (
			redeemID int64
			summary  service.OrderInvoiceSummary
		)
		if scanErr := rows.Scan(
			&redeemID,
			&summary.InvoiceRequestID,
			&summary.InvoiceNo,
			&summary.Status,
			&summary.RedFlushStatus,
			&summary.Downloadable,
		); scanErr != nil {
			return nil, scanErr
		}
		out[redeemID] = summary
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

// FindPaymentShadowRedeemCodeIDs identifies legacy scrubbed type='balance'
// redeem_codes rows whose creation and redemption timestamps are tightly
// anchored to a completed balance payment_orders fulfillment for the same user
// and amount, preventing double-invoicing after legacy code scrubbing removed
// the original PAY-* prefix.
func (r *invoiceRepository) FindPaymentShadowRedeemCodeIDs(ctx context.Context, userID int64, redeemCodeIDs []int64) (map[int64]bool, error) {
	if r == nil || r.db == nil || userID <= 0 || len(redeemCodeIDs) == 0 {
		return map[int64]bool{}, nil
	}
	return findPaymentShadowRedeemCodeIDs(ctx, r.db, userID, redeemCodeIDs)
}

func markScrubbedPaymentShadows(ctx context.Context, q invoiceSQLQueryer, userID int64, items []service.InvoiceEligibleRedeemCode) error {
	if len(items) == 0 || userID <= 0 {
		return nil
	}
	var candidateIDs []int64
	for i := range items {
		if items[i].Type == service.RedeemTypeBalance && service.IsScrubbedPaymentShadowCandidate(items[i].Code, items[i].CodePrefix, items[i].SourceRef) {
			candidateIDs = append(candidateIDs, items[i].ID)
		}
	}
	if len(candidateIDs) == 0 {
		return nil
	}
	shadows, err := findPaymentShadowRedeemCodeIDs(ctx, q, userID, candidateIDs)
	if err != nil {
		return err
	}
	for i := range items {
		if shadows[items[i].ID] {
			items[i].PaymentShadow = true
		}
	}
	return nil
}

func findPaymentShadowRedeemCodeIDs(ctx context.Context, q invoiceSQLQueryer, userID int64, redeemCodeIDs []int64) (map[int64]bool, error) {
	out := make(map[int64]bool)
	if q == nil || userID <= 0 || len(redeemCodeIDs) == 0 {
		return out, nil
	}
	sortedIDs := normalizeSortedOrderIDs(redeemCodeIDs)
	if len(sortedIDs) == 0 {
		return out, nil
	}
	rows, err := q.QueryContext(ctx, `
		SELECT DISTINCT rc.id
		FROM redeem_codes AS rc
		WHERE rc.id = ANY($1)
		  AND rc.used_by = $2
		  AND rc.type = 'balance'
		  AND rc.status = 'used'
		  AND LOWER(BTRIM(COALESCE(rc.code, ''))) LIKE 'scrubbed-%'
		  AND NULLIF(BTRIM(COALESCE(rc.code_prefix, '')), '') IS NULL
		  AND NULLIF(BTRIM(COALESCE(rc.source_ref, '')), '') IS NULL
		  AND rc.used_at IS NOT NULL
		  AND rc.created_at IS NOT NULL
		  AND rc.used_at >= rc.created_at
		  AND EXISTS (
			SELECT 1
			FROM payment_orders AS po
			WHERE po.user_id = rc.used_by
			  AND po.order_type = 'balance'
			  AND po.status NOT IN ('PENDING', 'CANCELLED', 'EXPIRED', 'FAILED')
			  AND po.paid_at IS NOT NULL
			  AND po.completed_at IS NOT NULL
			  AND po.amount = rc.value
			  AND rc.created_at >= po.paid_at - INTERVAL '1 second'
			  AND rc.created_at <= po.paid_at + INTERVAL '15 seconds'
			  AND rc.used_at <= po.completed_at + INTERVAL '2 seconds'
			  AND ABS(EXTRACT(EPOCH FROM (po.completed_at - rc.used_at))) <= 10
		  )
	`, pq.Array(sortedIDs), userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var id int64
		if scanErr := rows.Scan(&id); scanErr != nil {
			return nil, scanErr
		}
		out[id] = true
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *invoiceRepository) HasActiveInvoiceForOrder(ctx context.Context, paymentOrderID int64) (bool, error) {
	if r == nil || r.db == nil || paymentOrderID <= 0 {
		return false, nil
	}
	var exists bool
	if err := r.db.QueryRowContext(ctx, `
		SELECT EXISTS(
			SELECT 1
			FROM invoice_request_orders
			WHERE payment_order_id = $1 AND active = TRUE
		)
	`, paymentOrderID).Scan(&exists); err != nil {
		return false, err
	}
	return exists, nil
}

func (r *invoiceRepository) CountActiveUpstreamInvoices(ctx context.Context) (int64, error) {
	if r == nil || r.db == nil {
		return 0, nil
	}
	return countActiveUpstreamInvoicesQuery(ctx, r.db)
}

func countActiveUpstreamInvoicesQuery(ctx context.Context, q subsiteSQLQuerier) (int64, error) {
	var count int64
	if err := q.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM invoice_requests
		WHERE status IN ('SUBMITTING', 'UNKNOWN', 'QUEUED', 'PENDING')
	`).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

func (r *invoiceRepository) CountUncertainUpstreamInvoices(ctx context.Context) (int64, error) {
	if r == nil || r.db == nil {
		return 0, nil
	}
	return countUncertainUpstreamInvoicesQuery(ctx, r.db)
}

func countUncertainUpstreamInvoicesQuery(ctx context.Context, q subsiteSQLQuerier) (int64, error) {
	var count int64
	if err := q.QueryRowContext(ctx, `
		SELECT COUNT(*)
		FROM invoice_requests
		WHERE status IN ('SUBMITTING', 'UNKNOWN')
	`).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

func (r *invoiceRepository) GetActiveUpstreamInvoiceSample(ctx context.Context) (*service.InvoiceRequest, error) {
	if r == nil || r.db == nil {
		return nil, nil
	}
	return getActiveUpstreamInvoiceSampleQuery(ctx, r.db)
}

func getActiveUpstreamInvoiceSampleQuery(ctx context.Context, q subsiteSQLQuerier) (*service.InvoiceRequest, error) {
	req, err := scanInvoiceRequestRow(q.QueryRowContext(ctx, `
		SELECT `+invoiceRequestSelectColumns+`
		FROM invoice_requests
		WHERE status IN ('QUEUED', 'PENDING') AND invoice_no <> ''
		ORDER BY id DESC
		LIMIT 1
	`))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return req, nil
}
