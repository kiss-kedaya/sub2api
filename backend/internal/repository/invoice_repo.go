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
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
)

type invoiceRepository struct {
	db *sql.DB
}

var (
	_ service.InvoiceRepository         = (*invoiceRepository)(nil)
	_ service.InvoiceConfigTxProvider   = (*invoiceRepository)(nil)
	_ service.InvoiceActiveSampleReader = (*invoiceRepository)(nil)
)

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
	if len(ids) == 0 {
		return nil
	}
	seen := make(map[int64]struct{}, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func (r *invoiceRepository) GetUserBalanceSnapshot(ctx context.Context, userID int64) (decimal.Decimal, decimal.Decimal, bool, error) {
	if r == nil || r.db == nil {
		return decimal.Zero, decimal.Zero, false, service.ErrServiceUnavailable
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
		return decimal.Zero, decimal.Zero, false, service.ErrUserNotFound
	}
	if err != nil {
		return decimal.Zero, decimal.Zero, false, err
	}
	unsettled, err := sumUnsettledPersonalSettlementsQuery(ctx, r.db, userID)
	if err != nil {
		return decimal.Zero, decimal.Zero, false, err
	}
	isSubsite := subsiteID.Valid && subsiteID.Int64 > 0
	return parseInvoiceDecimal(balStr).Truncate(8), unsettled, isSubsite, nil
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
			COALESCE(iro.invoice_request_id, 0)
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
			item           service.InvoiceEligibleOrder
			amtStr, payStr string
			refundStr      string
			snapshotRaw    []byte
			subsiteID      sql.NullInt64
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
		); scanErr != nil {
			return nil, scanErr
		}
		item.Amount = parseInvoiceDecimal(amtStr)
		item.PayAmount = parseInvoiceDecimal(payStr)
		item.RefundAmount = parseInvoiceDecimal(refundStr)
		item.Currency = service.InvoiceCurrencyFromSnapshotJSON(snapshotRaw)
		item.HasSubsite = subsiteID.Valid && subsiteID.Int64 > 0
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *invoiceRepository) CreateInvoiceRequestAtomic(ctx context.Context, input service.CreateInvoiceRequestAtomicInput) (*service.InvoiceRequest, float64, bool, error) {
	if r == nil || r.db == nil {
		return nil, 0, false, service.ErrServiceUnavailable
	}
	sortedIDs := normalizeSortedOrderIDs(input.PaymentOrderIDs)
	if len(sortedIDs) == 0 || len(sortedIDs) > service.MaxOrdersPerInvoiceRequest {
		return nil, 0, false, infraerrors.BadRequest("INVALID_ORDER_SELECTION", "select between 1 and 100 orders")
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, 0, false, err
	}
	defer func() { _ = tx.Rollback() }()

	// Lock 1: user row FOR UPDATE (serializes balance mutations and idempotency checks for this user).
	var (
		userEmail string
		userBalS  string
		userStat  string
		uSubsite  sql.NullInt64
	)
	err = tx.QueryRowContext(ctx, `
		SELECT email, balance::text, status, subsite_id
		FROM users
		WHERE id = $1 AND deleted_at IS NULL
		FOR UPDATE
	`, input.UserID).Scan(&userEmail, &userBalS, &userStat, &uSubsite)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, 0, false, service.ErrUserNotFound
	}
	if err != nil {
		return nil, 0, false, err
	}
	if uSubsite.Valid && uSubsite.Int64 > 0 {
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
			if !sameInvoiceIdempotencyPayload(existing, sortedIDs, input) {
				return nil, 0, false, service.ErrInvoiceIdempConflict
			}
			return existing, 0, true, nil
		}
	}

	// Lock 2: payment_orders in ascending ID order FOR UPDATE (deadlock-free across overlapping concurrent requests).
	orderRows, err := tx.QueryContext(ctx, `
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
			subsite_id
		FROM payment_orders
		WHERE id = ANY($1)
		ORDER BY id ASC
		FOR UPDATE
	`, pq.Array(sortedIDs))
	if err != nil {
		return nil, 0, false, err
	}
	orders := make([]service.InvoiceEligibleOrder, 0, len(sortedIDs))
	for orderRows.Next() {
		var (
			o              service.InvoiceEligibleOrder
			amtStr, payStr string
			refundStr      string
			snapshotRaw    []byte
			oSubsite       sql.NullInt64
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
		); scanErr != nil {
			_ = orderRows.Close()
			return nil, 0, false, scanErr
		}
		o.Amount = parseInvoiceDecimal(amtStr)
		o.PayAmount = parseInvoiceDecimal(payStr)
		o.RefundAmount = parseInvoiceDecimal(refundStr)
		o.Currency = service.InvoiceCurrencyFromSnapshotJSON(snapshotRaw)
		o.HasSubsite = oSubsite.Valid && oSubsite.Int64 > 0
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

	minOneCent := decimal.RequireFromString("0.01")
	for _, o := range orders {
		if o.UserID != input.UserID {
			return nil, 0, false, infraerrors.Forbidden("ORDER_FORBIDDEN", "selected order does not belong to current user")
		}
		if o.HasSubsite {
			return nil, 0, false, service.ErrInvoiceDisabled
		}
		if o.Status != service.OrderStatusCompleted {
			return nil, 0, false, infraerrors.BadRequest("ORDER_NOT_COMPLETED", "only completed orders are eligible for invoicing")
		}
		if !o.RefundAmount.IsZero() {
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

	calc, err := service.ComputeInvoiceFee(orders, input.UpstreamFeeRate, input.SurchargeFeeRate, input.OverrideCNYRate)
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

	// Check available balance excluding unsettled personal preauth/merge settlements.
	unsettled, err := sumUnsettledPersonalSettlementsQuery(ctx, tx, input.UserID)
	if err != nil {
		return nil, 0, false, err
	}
	available := userBal.Sub(unsettled).Truncate(8)
	if available.IsNegative() {
		available = decimal.Zero
	}
	if calc.FeeBalanceAmount.GreaterThan(decimal.Zero) && (available.LessThan(calc.FeeBalanceAmount) || userBal.LessThan(calc.FeeBalanceAmount)) {
		return nil, 0, false, infraerrors.BadRequest(
			"INSUFFICIENT_BALANCE",
			fmt.Sprintf("insufficient available balance for invoice fee: required %s, available %s", calc.FeeBalanceAmount.StringFixed(4), available.StringFixed(4)),
		)
	}

	feeDeducted := calc.FeeBalanceAmount.GreaterThan(decimal.Zero)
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
		if err := insertInvoiceBalanceLedgerRowTx(
			ctx,
			tx,
			input.UserID,
			service.RedeemTypeInvoiceFee,
			negFee,
			"invoice_fee:"+input.InvoiceNo,
			fmt.Sprintf("发票服务费扣除 (%s，面额 ¥%s，费率 %s%%)", input.InvoiceNo, calc.InvoiceAmountCNY.StringFixed(2), calc.UserFeeRate.StringFixed(2)),
		); err != nil {
			return nil, 0, false, err
		}
		balanceDelta, _ = negFee.Float64()
	}

	if err := tx.Commit(); err != nil {
		return nil, 0, false, err
	}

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
		InvoiceAmountCNY:    invAmtF,
		CreditedAmountTotal: credTotF,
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

func sameInvoiceIdempotencyPayload(existing *service.InvoiceRequest, sortedIDs []int64, input service.CreateInvoiceRequestAtomicInput) bool {
	return service.SameInvoiceIdempotencyPayload(
		existing,
		sortedIDs,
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

type invoiceRowScanner interface {
	Scan(dest ...any) error
}

func scanInvoiceRequestRow(scanner invoiceRowScanner) (*service.InvoiceRequest, error) {
	var (
		req          service.InvoiceRequest
		invAmtS      string
		credTotS     string
		upRateS      string
		surRateS     string
		usrRateS     string
		convRateS    string
		feeCNYS      string
		feeBalS      string
		upChargeS    string
		feeRefundAt  sql.NullTime
		reviewedBy   sql.NullInt64
		reviewedAt   sql.NullTime
		submittedAt  sql.NullTime
		completedAt  sql.NullTime
		lastSyncedAt sql.NullTime
		snapshotRaw  []byte
	)
	if err := scanner.Scan(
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
	); err != nil {
		return nil, err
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
	ordersMap, err := loadInvoiceOrdersByRequestIDs(ctx, tx, []int64{req.ID})
	if err != nil {
		return nil, err
	}
	req.Orders = ordersMap[req.ID]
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
	ordersMap, err := loadInvoiceOrdersByRequestIDs(ctx, r.db, []int64{req.ID})
	if err != nil {
		return nil, err
	}
	req.Orders = ordersMap[req.ID]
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

	req, err := scanInvoiceRequestRow(tx.QueryRowContext(ctx, `
		UPDATE invoice_requests
		SET status = 'SUBMITTING',
			reviewed_by = COALESCE(reviewed_by, $2),
			reviewed_at = COALESCE(reviewed_at, clock_timestamp()),
			last_error = '',
			updated_at = clock_timestamp()
		WHERE id = $1
		RETURNING `+invoiceRequestSelectColumns, id, adminID))
	if err != nil {
		return nil, false, err
	}
	// Load linked orders inside the same transaction so any read failure rolls back SUBMITTING cleanly.
	ordersMap, err := loadInvoiceOrdersByRequestIDs(ctx, tx, []int64{req.ID})
	if err != nil {
		return nil, false, err
	}
	req.Orders = ordersMap[req.ID]
	return req, fromUnknown, nil
}

func (r *invoiceRepository) RevertSubmittingToPendingReview(ctx context.Context, id int64, expectedUpdatedAt time.Time, lastError string) (*service.InvoiceRequest, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	req, err := scanInvoiceRequestRow(r.db.QueryRowContext(ctx, `
		UPDATE invoice_requests
		SET status = 'PENDING_REVIEW',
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
	ordersMap, _ := loadInvoiceOrdersByRequestIDs(ctx, r.db, []int64{req.ID})
	req.Orders = ordersMap[req.ID]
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
	ordersMap, _ := loadInvoiceOrdersByRequestIDs(ctx, r.db, []int64{req.ID})
	req.Orders = ordersMap[req.ID]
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

	ordersMap, err := loadInvoiceOrdersByRequestIDs(ctx, tx, []int64{updated.ID})
	if err != nil {
		return nil, 0, err
	}
	updated.Orders = ordersMap[updated.ID]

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

	nextRedFlush := strings.ToUpper(strings.TrimSpace(input.RedFlushStatus))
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

	isRefundableTerminal := nextStatus == service.InvoiceStatusCancelled ||
		nextStatus == service.InvoiceStatusRejected ||
		nextRedFlush == service.InvoiceRedFlushCompleted
	shouldReleaseOrders := isRefundableTerminal
	shouldRefund := userActive && isRefundableTerminal && current.FeeDeducted && !current.FeeRefunded && feeBalDec.GreaterThan(decimal.Zero)

	refundReason := strings.TrimSpace(input.RefundReason)
	if refundReason == "" {
		switch {
		case nextRedFlush == service.InvoiceRedFlushCompleted:
			refundReason = "发票已红冲退费"
		case nextStatus == service.InvoiceStatusCancelled:
			refundReason = "发票已取消退费"
		case nextStatus == service.InvoiceStatusRejected:
			refundReason = "上游拒绝开票退费"
		}
	}

	upstreamChargeStr := current.UpstreamChargeCNY
	chargeParam := decimal.NewFromFloat(upstreamChargeStr).StringFixed(2)
	if input.UpstreamChargeCNY.GreaterThan(decimal.Zero) {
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

	ordersMap, err := loadInvoiceOrdersByRequestIDs(ctx, tx, []int64{updated.ID})
	if err != nil {
		return nil, 0, false, err
	}
	updated.Orders = ordersMap[updated.ID]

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
	ordersMap, err := loadInvoiceOrdersByRequestIDs(ctx, r.db, []int64{req.ID})
	if err != nil {
		return nil, err
	}
	req.Orders = ordersMap[req.ID]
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
	ordersMap, err := loadInvoiceOrdersByRequestIDs(ctx, r.db, []int64{req.ID})
	if err != nil {
		return nil, err
	}
	req.Orders = ordersMap[req.ID]
	return req, nil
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

	conds := make([]string, 0, 4)
	args := make([]any, 0, 6)
	argPos := 1

	if params.UserID > 0 {
		conds = append(conds, fmt.Sprintf("user_id = $%d", argPos))
		args = append(args, params.UserID)
		argPos++
	}
	if st := strings.ToUpper(strings.TrimSpace(params.Status)); st != "" {
		if st == "PROCESSING" {
			conds = append(conds, "status IN ('SUBMITTING', 'QUEUED', 'UNKNOWN', 'PENDING')")
		} else {
			conds = append(conds, fmt.Sprintf("status = $%d", argPos))
			args = append(args, st)
			argPos++
		}
	}
	if q := strings.TrimSpace(params.Search); q != "" {
		escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(q)
		likePattern := "%" + escaped + "%"
		conds = append(conds, fmt.Sprintf("(invoice_no ILIKE $%d ESCAPE '\\' OR buyer_name ILIKE $%d ESCAPE '\\' OR user_email ILIKE $%d ESCAPE '\\' OR upstream_invoice_id ILIKE $%d ESCAPE '\\')", argPos, argPos, argPos, argPos))
		args = append(args, likePattern)
		argPos++
	}

	whereClause := ""
	if len(conds) > 0 {
		whereClause = "WHERE " + strings.Join(conds, " AND ")
	}

	var total int64
	if err := r.db.QueryRowContext(ctx, "SELECT COUNT(*) FROM invoice_requests "+whereClause, args...).Scan(&total); err != nil {
		return nil, err
	}
	if total == 0 {
		return &service.InvoiceListResult{Items: []service.InvoiceRequest{}, Total: 0}, nil
	}

	offset := (page - 1) * pageSize
	listArgs := append(append([]any{}, args...), pageSize, offset)
	rows, err := r.db.QueryContext(ctx, fmt.Sprintf(`
		SELECT %s
		FROM invoice_requests
		%s
		ORDER BY created_at DESC, id DESC
		LIMIT $%d OFFSET $%d
	`, invoiceRequestSelectColumns, whereClause, argPos, argPos+1), listArgs...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	items := make([]service.InvoiceRequest, 0, pageSize)
	reqIDs := make([]int64, 0, pageSize)
	for rows.Next() {
		item, scanErr := scanInvoiceRequestRow(rows)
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
	for i := range items {
		items[i].Orders = ordersMap[items[i].ID]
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
