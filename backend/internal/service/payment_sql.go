package service

import (
	"context"
	stdsql "database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/lib/pq"
)

// PaymentOrder represents a row in payment_orders.
type PaymentOrder struct {
	ID                  int64          `json:"id,omitempty"`
	UserID              int64          `json:"user_id,omitempty"`
	UserEmail           string         `json:"user_email,omitempty"`
	UserName            string         `json:"user_name,omitempty"`
	UserNotes           *string        `json:"user_notes,omitempty"`
	Amount              float64        `json:"amount,omitempty"`
	PayAmount           float64        `json:"pay_amount,omitempty"`
	FeeRate             float64        `json:"fee_rate,omitempty"`
	RechargeCode        string         `json:"recharge_code,omitempty"`
	OutTradeNo          string         `json:"out_trade_no,omitempty"`
	PaymentType         string         `json:"payment_type,omitempty"`
	PaymentTradeNo      string         `json:"payment_trade_no,omitempty"`
	PayURL              *string        `json:"pay_url,omitempty"`
	QrCode              *string        `json:"qr_code,omitempty"`
	QrCodeImg           *string        `json:"qr_code_img,omitempty"`
	OrderType           string         `json:"order_type,omitempty"`
	PlanID              *int64         `json:"plan_id,omitempty"`
	SubscriptionGroupID *int64         `json:"subscription_group_id,omitempty"`
	SubscriptionDays    *int           `json:"subscription_days,omitempty"`
	ProviderInstanceID  *string        `json:"provider_instance_id,omitempty"`
	ProviderKey         *string        `json:"provider_key,omitempty"`
	ProviderSnapshot    map[string]any `json:"provider_snapshot,omitempty"`
	Status              string         `json:"status,omitempty"`
	RefundAmount        float64        `json:"refund_amount,omitempty"`
	RefundReason        *string        `json:"refund_reason,omitempty"`
	RefundAt            *time.Time     `json:"refund_at,omitempty"`
	ForceRefund         bool           `json:"force_refund,omitempty"`
	RefundRequestedAt   *time.Time     `json:"refund_requested_at,omitempty"`
	RefundRequestReason *string        `json:"refund_request_reason,omitempty"`
	RefundRequestedBy   *string        `json:"refund_requested_by,omitempty"`
	ExpiresAt           time.Time      `json:"expires_at,omitempty"`
	PaidAt              *time.Time     `json:"paid_at,omitempty"`
	CompletedAt         *time.Time     `json:"completed_at,omitempty"`
	FailedAt            *time.Time     `json:"failed_at,omitempty"`
	FailedReason        *string        `json:"failed_reason,omitempty"`
	ClientIP            string         `json:"client_ip,omitempty"`
	SrcHost             string         `json:"src_host,omitempty"`
	SrcURL              *string        `json:"src_url,omitempty"`
	SubsiteID           *int64         `json:"subsite_id,omitempty"`
	CreatedAt           time.Time      `json:"created_at,omitempty"`
	UpdatedAt           time.Time      `json:"updated_at,omitempty"`
}

// PaymentProviderInstance represents a row in payment_provider_instances.
type PaymentProviderInstance struct {
	ID                        int64     `json:"id,omitempty"`
	ProviderKey               string    `json:"provider_key,omitempty"`
	Name                      string    `json:"name,omitempty"`
	Config                    string    `json:"config,omitempty"`
	SupportedTypes            string    `json:"supported_types,omitempty"`
	Enabled                   bool      `json:"enabled,omitempty"`
	PaymentMode               string    `json:"payment_mode,omitempty"`
	SortOrder                 int       `json:"sort_order,omitempty"`
	Limits                    string    `json:"limits,omitempty"`
	RefundEnabled             bool      `json:"refund_enabled,omitempty"`
	AllowUserRefund           bool      `json:"allow_user_refund,omitempty"`
	RechargeFeeRate           *float64  `json:"recharge_fee_rate,omitempty"`
	BalanceRechargeMultiplier *float64  `json:"balance_recharge_multiplier,omitempty"`
	CreatedAt                 time.Time `json:"created_at,omitempty"`
	UpdatedAt                 time.Time `json:"updated_at,omitempty"`
}

// PaymentAuditLog represents a row in payment_audit_logs.
type PaymentAuditLog struct {
	ID        int64     `json:"id,omitempty"`
	OrderID   string    `json:"order_id,omitempty"`
	Action    string    `json:"action,omitempty"`
	Detail    string    `json:"detail,omitempty"`
	Operator  string    `json:"operator,omitempty"`
	CreatedAt time.Time `json:"created_at,omitempty"`
}

// PaymentSQLExecutor is satisfied by *ent.Client, *ent.Tx, *sql.DB, and *sql.Tx.
type PaymentSQLExecutor interface {
	QueryContext(ctx context.Context, query string, args ...any) (*stdsql.Rows, error)
	ExecContext(ctx context.Context, query string, args ...any) (stdsql.Result, error)
}

// ErrPaymentSQLNotSingular is returned when a lookup expected at most one row
// but matched multiple rows (matching Ent's Only() fail-closed invariant).
var ErrPaymentSQLNotSingular = errors.New("payment sql: multiple rows found")

// IsPaymentSQLNotFound reports whether err represents a missing row from
// database/sql or Ent.
func IsPaymentSQLNotFound(err error) bool {
	return err != nil && (errors.Is(err, stdsql.ErrNoRows) || dbent.IsNotFound(err))
}

// IsPaymentSQLConstraintError reports whether err represents a SQL constraint
// violation across PostgreSQL (23xxx), SQLite, and Ent.
func IsPaymentSQLConstraintError(err error) bool {
	if err == nil {
		return false
	}
	if dbent.IsConstraintError(err) {
		return true
	}
	var pgErr *pq.Error
	if errors.As(err, &pgErr) {
		return strings.HasPrefix(string(pgErr.Code), "23")
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "constraint failed") ||
		strings.Contains(msg, "unique constraint") ||
		strings.Contains(msg, "foreign key constraint") ||
		strings.Contains(msg, "not null constraint") ||
		strings.Contains(msg, "check constraint") ||
		strings.Contains(msg, "duplicate key") ||
		strings.Contains(msg, "duplicate entry")
}

func paymentSQLPlaceholders(start, count int) string {
	if count <= 0 {
		return ""
	}
	var sb strings.Builder
	sb.Grow(count * 4)
	for i := 0; i < count; i++ {
		if i > 0 {
			_ = sb.WriteByte(',')
		}
		_ = sb.WriteByte('$')
		_, _ = sb.WriteString(strconv.Itoa(start + i))
	}
	return sb.String()
}

func escapePaymentLikePattern(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)
	return r.Replace(s)
}

func paymentAuditActionFamiliesWhere(startIdx int, bases ...string) (string, []any) {
	parts := make([]string, 0, len(bases)*2)
	args := make([]any, 0, len(bases)*2)
	idx := startIdx
	for _, base := range bases {
		args = append(args, base, escapePaymentLikePattern(base+"_")+"%")
		parts = append(parts, fmt.Sprintf(`action = $%d OR action LIKE $%d ESCAPE '\'`, idx, idx+1))
		idx += 2
	}
	return "(" + strings.Join(parts, " OR ") + ")", args
}

func paymentNullableStringArg(v *string) any {
	if v == nil {
		return nil
	}
	return *v
}

func paymentNullableInt64Arg(v *int64) any {
	if v == nil {
		return nil
	}
	return *v
}

func paymentNullableIntArg(v *int) any {
	if v == nil {
		return nil
	}
	return *v
}

func paymentNullableFloat64Arg(v *float64) any {
	if v == nil {
		return nil
	}
	return *v
}

func paymentNullableTimeArg(v *time.Time) any {
	if v == nil {
		return nil
	}
	return v.UTC()
}

func paymentScanSingleRow(ctx context.Context, exec PaymentSQLExecutor, query string, args []any, dest ...any) (err error) {
	if exec == nil {
		return errors.New("nil payment sql executor")
	}
	rows, err := exec.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	if !rows.Next() {
		if err = rows.Err(); err != nil {
			return err
		}
		return stdsql.ErrNoRows
	}
	if err = rows.Scan(dest...); err != nil {
		return err
	}
	if rows.Next() {
		return ErrPaymentSQLNotSingular
	}
	return rows.Err()
}

func paymentExecRowsAffected(ctx context.Context, exec PaymentSQLExecutor, query string, args ...any) (int64, error) {
	if exec == nil {
		return 0, errors.New("nil payment sql executor")
	}
	res, err := exec.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func paymentQueryCount(ctx context.Context, exec PaymentSQLExecutor, query string, args ...any) (int, error) {
	var count int
	if err := paymentScanSingleRow(ctx, exec, query, args, &count); err != nil {
		if errors.Is(err, stdsql.ErrNoRows) {
			return 0, nil
		}
		return 0, err
	}
	return count, nil
}

func paymentQueryExists(ctx context.Context, exec PaymentSQLExecutor, query string, args ...any) (bool, error) {
	var one int
	err := paymentScanSingleRow(ctx, exec, query, args, &one)
	if err != nil {
		if errors.Is(err, stdsql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	return true, nil
}

// --- PaymentOrder SQL helpers ---

const paymentOrderColumns = `
	id, user_id, user_email, user_name, user_notes,
	amount, pay_amount, fee_rate, recharge_code, out_trade_no,
	payment_type, payment_trade_no, pay_url, qr_code, qr_code_img,
	order_type, plan_id, subscription_group_id, subscription_days,
	provider_instance_id, provider_key, provider_snapshot, status,
	refund_amount, refund_reason, refund_at, force_refund,
	refund_requested_at, refund_request_reason, refund_requested_by,
	expires_at, paid_at, completed_at, failed_at, failed_reason,
	client_ip, src_host, src_url, subsite_id, created_at, updated_at`

func scanPaymentOrderRow(rows *stdsql.Rows) (*PaymentOrder, error) {
	var (
		o                   PaymentOrder
		userNotes           stdsql.NullString
		payURL              stdsql.NullString
		qrCode              stdsql.NullString
		qrCodeImg           stdsql.NullString
		planID              stdsql.NullInt64
		subscriptionGroupID stdsql.NullInt64
		subscriptionDays    stdsql.NullInt64
		providerInstanceID  stdsql.NullString
		providerKey         stdsql.NullString
		providerSnapshotRaw []byte
		refundReason        stdsql.NullString
		refundAt            stdsql.NullTime
		refundRequestedAt   stdsql.NullTime
		refundRequestReason stdsql.NullString
		refundRequestedBy   stdsql.NullString
		paidAt              stdsql.NullTime
		completedAt         stdsql.NullTime
		failedAt            stdsql.NullTime
		failedReason        stdsql.NullString
		srcURL              stdsql.NullString
		subsiteID           stdsql.NullInt64
	)
	if err := rows.Scan(
		&o.ID,
		&o.UserID,
		&o.UserEmail,
		&o.UserName,
		&userNotes,
		&o.Amount,
		&o.PayAmount,
		&o.FeeRate,
		&o.RechargeCode,
		&o.OutTradeNo,
		&o.PaymentType,
		&o.PaymentTradeNo,
		&payURL,
		&qrCode,
		&qrCodeImg,
		&o.OrderType,
		&planID,
		&subscriptionGroupID,
		&subscriptionDays,
		&providerInstanceID,
		&providerKey,
		&providerSnapshotRaw,
		&o.Status,
		&o.RefundAmount,
		&refundReason,
		&refundAt,
		&o.ForceRefund,
		&refundRequestedAt,
		&refundRequestReason,
		&refundRequestedBy,
		&o.ExpiresAt,
		&paidAt,
		&completedAt,
		&failedAt,
		&failedReason,
		&o.ClientIP,
		&o.SrcHost,
		&srcURL,
		&subsiteID,
		&o.CreatedAt,
		&o.UpdatedAt,
	); err != nil {
		return nil, err
	}
	if userNotes.Valid {
		v := userNotes.String
		o.UserNotes = &v
	}
	if payURL.Valid {
		v := payURL.String
		o.PayURL = &v
	}
	if qrCode.Valid {
		v := qrCode.String
		o.QrCode = &v
	}
	if qrCodeImg.Valid {
		v := qrCodeImg.String
		o.QrCodeImg = &v
	}
	if planID.Valid {
		v := planID.Int64
		o.PlanID = &v
	}
	if subscriptionGroupID.Valid {
		v := subscriptionGroupID.Int64
		o.SubscriptionGroupID = &v
	}
	if subscriptionDays.Valid {
		v := int(subscriptionDays.Int64)
		o.SubscriptionDays = &v
	}
	if providerInstanceID.Valid {
		v := providerInstanceID.String
		o.ProviderInstanceID = &v
	}
	if providerKey.Valid {
		v := providerKey.String
		o.ProviderKey = &v
	}
	if len(providerSnapshotRaw) > 0 && string(providerSnapshotRaw) != "null" {
		if err := json.Unmarshal(providerSnapshotRaw, &o.ProviderSnapshot); err != nil {
			return nil, fmt.Errorf("unmarshal payment_order provider_snapshot: %w", err)
		}
	}
	if refundReason.Valid {
		v := refundReason.String
		o.RefundReason = &v
	}
	if refundAt.Valid {
		v := refundAt.Time
		o.RefundAt = &v
	}
	if refundRequestedAt.Valid {
		v := refundRequestedAt.Time
		o.RefundRequestedAt = &v
	}
	if refundRequestReason.Valid {
		v := refundRequestReason.String
		o.RefundRequestReason = &v
	}
	if refundRequestedBy.Valid {
		v := refundRequestedBy.String
		o.RefundRequestedBy = &v
	}
	if paidAt.Valid {
		v := paidAt.Time
		o.PaidAt = &v
	}
	if completedAt.Valid {
		v := completedAt.Time
		o.CompletedAt = &v
	}
	if failedAt.Valid {
		v := failedAt.Time
		o.FailedAt = &v
	}
	if failedReason.Valid {
		v := failedReason.String
		o.FailedReason = &v
	}
	if srcURL.Valid {
		v := srcURL.String
		o.SrcURL = &v
	}
	if subsiteID.Valid {
		v := subsiteID.Int64
		o.SubsiteID = &v
	}
	return &o, nil
}

func queryPaymentOrderRows(ctx context.Context, exec PaymentSQLExecutor, query string, args ...any) (orders []*PaymentOrder, err error) {
	if exec == nil {
		return nil, errors.New("nil payment sql executor")
	}
	rows, err := exec.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	orders = make([]*PaymentOrder, 0)
	for rows.Next() {
		o, scanErr := scanPaymentOrderRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		orders = append(orders, o)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return orders, nil
}

func querySinglePaymentOrder(ctx context.Context, exec PaymentSQLExecutor, query string, args ...any) (order *PaymentOrder, err error) {
	if exec == nil {
		return nil, errors.New("nil payment sql executor")
	}
	rows, err := exec.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	if !rows.Next() {
		if err = rows.Err(); err != nil {
			return nil, err
		}
		return nil, stdsql.ErrNoRows
	}
	order, err = scanPaymentOrderRow(rows)
	if err != nil {
		return nil, err
	}
	if rows.Next() {
		return nil, ErrPaymentSQLNotSingular
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return order, nil
}

// GetPaymentOrderByID loads a single payment_orders row by primary key.
func GetPaymentOrderByID(ctx context.Context, exec PaymentSQLExecutor, id int64) (*PaymentOrder, error) {
	return querySinglePaymentOrder(ctx, exec, `SELECT `+paymentOrderColumns+` FROM payment_orders WHERE id = $1 LIMIT 2`, id)
}

// GetPaymentOrderByOutTradeNo loads a single payment_orders row by out_trade_no.
// Blank values return stdsql.ErrNoRows without querying because payment_orders
// only enforces uniqueness on non-empty out_trade_no via its partial unique index.
func GetPaymentOrderByOutTradeNo(ctx context.Context, exec PaymentSQLExecutor, outTradeNo string) (*PaymentOrder, error) {
	if strings.TrimSpace(outTradeNo) == "" {
		return nil, stdsql.ErrNoRows
	}
	return querySinglePaymentOrder(ctx, exec, `SELECT `+paymentOrderColumns+` FROM payment_orders WHERE out_trade_no = $1 LIMIT 2`, outTradeNo)
}

// PaymentOrderIDExists checks whether a payment_orders row with id exists.
func PaymentOrderIDExists(ctx context.Context, exec PaymentSQLExecutor, id int64) (bool, error) {
	return paymentQueryExists(ctx, exec, `SELECT 1 FROM payment_orders WHERE id = $1 LIMIT 1`, id)
}

// PaymentOrderOutTradeNoExists checks whether a payment_orders row with a non-empty out_trade_no exists.
func PaymentOrderOutTradeNoExists(ctx context.Context, exec PaymentSQLExecutor, outTradeNo string) (bool, error) {
	if strings.TrimSpace(outTradeNo) == "" {
		return false, nil
	}
	return paymentQueryExists(ctx, exec, `SELECT 1 FROM payment_orders WHERE out_trade_no = $1 LIMIT 1`, outTradeNo)
}

// PaymentOrderIDOrOutTradeNoExists checks whether either id or a non-empty out_trade_no already exists.
func PaymentOrderIDOrOutTradeNoExists(ctx context.Context, exec PaymentSQLExecutor, id int64, outTradeNo string) (bool, error) {
	if strings.TrimSpace(outTradeNo) == "" {
		return PaymentOrderIDExists(ctx, exec, id)
	}
	return paymentQueryExists(ctx, exec, `SELECT 1 FROM payment_orders WHERE id = $1 OR out_trade_no = $2 LIMIT 1`, id, outTradeNo)
}

// CreatePaymentOrder inserts a row into payment_orders and returns the persisted row.
// When order.ID > 0, that explicit primary key is inserted; otherwise the database assigns one.
func CreatePaymentOrder(ctx context.Context, exec PaymentSQLExecutor, order *PaymentOrder) (*PaymentOrder, error) {
	if order == nil {
		return nil, errors.New("payment order is nil")
	}
	orderType := order.OrderType
	if orderType == "" {
		orderType = payment.OrderTypeBalance
	}
	status := order.Status
	if status == "" {
		status = OrderStatusPending
	}
	now := time.Now().UTC()
	createdAt := order.CreatedAt
	if createdAt.IsZero() {
		createdAt = now
	} else {
		createdAt = createdAt.UTC()
	}
	updatedAt := order.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = now
	} else {
		updatedAt = updatedAt.UTC()
	}
	expiresAt := order.ExpiresAt
	if !expiresAt.IsZero() {
		expiresAt = expiresAt.UTC()
	}
	var snapshotArg any
	if order.ProviderSnapshot != nil {
		raw, err := json.Marshal(order.ProviderSnapshot)
		if err != nil {
			return nil, fmt.Errorf("marshal payment_order provider_snapshot: %w", err)
		}
		snapshotArg = string(raw)
	}

	commonArgs := []any{
		order.UserID,
		order.UserEmail,
		order.UserName,
		paymentNullableStringArg(order.UserNotes),
		order.Amount,
		order.PayAmount,
		order.FeeRate,
		order.RechargeCode,
		order.OutTradeNo,
		order.PaymentType,
		order.PaymentTradeNo,
		paymentNullableStringArg(order.PayURL),
		paymentNullableStringArg(order.QrCode),
		paymentNullableStringArg(order.QrCodeImg),
		orderType,
		paymentNullableInt64Arg(order.PlanID),
		paymentNullableInt64Arg(order.SubscriptionGroupID),
		paymentNullableIntArg(order.SubscriptionDays),
		paymentNullableStringArg(order.ProviderInstanceID),
		paymentNullableStringArg(order.ProviderKey),
		snapshotArg,
		status,
		order.RefundAmount,
		paymentNullableStringArg(order.RefundReason),
		paymentNullableTimeArg(order.RefundAt),
		order.ForceRefund,
		paymentNullableTimeArg(order.RefundRequestedAt),
		paymentNullableStringArg(order.RefundRequestReason),
		paymentNullableStringArg(order.RefundRequestedBy),
		expiresAt,
		paymentNullableTimeArg(order.PaidAt),
		paymentNullableTimeArg(order.CompletedAt),
		paymentNullableTimeArg(order.FailedAt),
		paymentNullableStringArg(order.FailedReason),
		order.ClientIP,
		order.SrcHost,
		paymentNullableStringArg(order.SrcURL),
		paymentNullableInt64Arg(order.SubsiteID),
		createdAt,
		updatedAt,
	}

	if order.ID > 0 {
		args := make([]any, 0, len(commonArgs)+1)
		args = append(args, order.ID)
		args = append(args, commonArgs...)
		query := `
			INSERT INTO payment_orders (
				id, user_id, user_email, user_name, user_notes,
				amount, pay_amount, fee_rate, recharge_code, out_trade_no,
				payment_type, payment_trade_no, pay_url, qr_code, qr_code_img,
				order_type, plan_id, subscription_group_id, subscription_days,
				provider_instance_id, provider_key, provider_snapshot, status,
				refund_amount, refund_reason, refund_at, force_refund,
				refund_requested_at, refund_request_reason, refund_requested_by,
				expires_at, paid_at, completed_at, failed_at, failed_reason,
				client_ip, src_host, src_url, subsite_id, created_at, updated_at
			) VALUES (` + paymentSQLPlaceholders(1, len(args)) + `)
			RETURNING ` + paymentOrderColumns
		return querySinglePaymentOrder(ctx, exec, query, args...)
	}

	query := `
		INSERT INTO payment_orders (
			user_id, user_email, user_name, user_notes,
			amount, pay_amount, fee_rate, recharge_code, out_trade_no,
			payment_type, payment_trade_no, pay_url, qr_code, qr_code_img,
			order_type, plan_id, subscription_group_id, subscription_days,
			provider_instance_id, provider_key, provider_snapshot, status,
			refund_amount, refund_reason, refund_at, force_refund,
			refund_requested_at, refund_request_reason, refund_requested_by,
			expires_at, paid_at, completed_at, failed_at, failed_reason,
			client_ip, src_host, src_url, subsite_id, created_at, updated_at
		) VALUES (` + paymentSQLPlaceholders(1, len(commonArgs)) + `)
		RETURNING ` + paymentOrderColumns
	return querySinglePaymentOrder(ctx, exec, query, commonArgs...)
}

// --- PaymentProviderInstance SQL helpers ---

const paymentProviderInstanceColumns = `
	id, provider_key, name, config, supported_types, enabled,
	payment_mode, sort_order, limits, refund_enabled, allow_user_refund,
	recharge_fee_rate, balance_recharge_multiplier, created_at, updated_at`

func scanPaymentProviderInstanceRow(rows *stdsql.Rows) (*PaymentProviderInstance, error) {
	var (
		inst            PaymentProviderInstance
		rechargeFeeRate stdsql.NullFloat64
		balanceMult     stdsql.NullFloat64
	)
	if err := rows.Scan(
		&inst.ID,
		&inst.ProviderKey,
		&inst.Name,
		&inst.Config,
		&inst.SupportedTypes,
		&inst.Enabled,
		&inst.PaymentMode,
		&inst.SortOrder,
		&inst.Limits,
		&inst.RefundEnabled,
		&inst.AllowUserRefund,
		&rechargeFeeRate,
		&balanceMult,
		&inst.CreatedAt,
		&inst.UpdatedAt,
	); err != nil {
		return nil, err
	}
	if rechargeFeeRate.Valid {
		v := rechargeFeeRate.Float64
		inst.RechargeFeeRate = &v
	}
	if balanceMult.Valid {
		v := balanceMult.Float64
		inst.BalanceRechargeMultiplier = &v
	}
	return &inst, nil
}

func queryPaymentProviderInstanceRows(ctx context.Context, exec PaymentSQLExecutor, query string, args ...any) (instances []*PaymentProviderInstance, err error) {
	if exec == nil {
		return nil, errors.New("nil payment sql executor")
	}
	rows, err := exec.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	instances = make([]*PaymentProviderInstance, 0)
	for rows.Next() {
		inst, scanErr := scanPaymentProviderInstanceRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		instances = append(instances, inst)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return instances, nil
}

func querySinglePaymentProviderInstance(ctx context.Context, exec PaymentSQLExecutor, query string, args ...any) (inst *PaymentProviderInstance, err error) {
	if exec == nil {
		return nil, errors.New("nil payment sql executor")
	}
	rows, err := exec.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	if !rows.Next() {
		if err = rows.Err(); err != nil {
			return nil, err
		}
		return nil, stdsql.ErrNoRows
	}
	inst, err = scanPaymentProviderInstanceRow(rows)
	if err != nil {
		return nil, err
	}
	if rows.Next() {
		return nil, ErrPaymentSQLNotSingular
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return inst, nil
}

// GetPaymentProviderInstanceByID loads a single payment_provider_instances row by primary key.
func GetPaymentProviderInstanceByID(ctx context.Context, exec PaymentSQLExecutor, id int64) (*PaymentProviderInstance, error) {
	return querySinglePaymentProviderInstance(
		ctx, exec,
		`SELECT `+paymentProviderInstanceColumns+` FROM payment_provider_instances WHERE id = $1 LIMIT 2`,
		id,
	)
}

// CreatePaymentProviderInstance inserts a row into payment_provider_instances and returns it.
func CreatePaymentProviderInstance(ctx context.Context, exec PaymentSQLExecutor, inst *PaymentProviderInstance) (*PaymentProviderInstance, error) {
	if inst == nil {
		return nil, errors.New("payment provider instance is nil")
	}
	now := time.Now().UTC()
	createdAt := inst.CreatedAt
	if createdAt.IsZero() {
		createdAt = now
	} else {
		createdAt = createdAt.UTC()
	}
	updatedAt := inst.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = now
	} else {
		updatedAt = updatedAt.UTC()
	}
	const query = `
		INSERT INTO payment_provider_instances (
			provider_key, name, config, supported_types, enabled,
			payment_mode, sort_order, limits, refund_enabled, allow_user_refund,
			recharge_fee_rate, balance_recharge_multiplier, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		RETURNING ` + paymentProviderInstanceColumns
	return querySinglePaymentProviderInstance(
		ctx, exec, query,
		inst.ProviderKey,
		inst.Name,
		inst.Config,
		inst.SupportedTypes,
		inst.Enabled,
		inst.PaymentMode,
		inst.SortOrder,
		inst.Limits,
		inst.RefundEnabled,
		inst.AllowUserRefund,
		paymentNullableFloat64Arg(inst.RechargeFeeRate),
		paymentNullableFloat64Arg(inst.BalanceRechargeMultiplier),
		createdAt,
		updatedAt,
	)
}

// --- PaymentAuditLog SQL helpers ---

const paymentAuditLogColumns = `id, order_id, action, detail, operator, created_at`

func scanPaymentAuditLogRow(rows *stdsql.Rows) (*PaymentAuditLog, error) {
	var entry PaymentAuditLog
	if err := rows.Scan(
		&entry.ID,
		&entry.OrderID,
		&entry.Action,
		&entry.Detail,
		&entry.Operator,
		&entry.CreatedAt,
	); err != nil {
		return nil, err
	}
	return &entry, nil
}

func queryPaymentAuditLogRows(ctx context.Context, exec PaymentSQLExecutor, query string, args ...any) (entries []*PaymentAuditLog, err error) {
	if exec == nil {
		return nil, errors.New("nil payment sql executor")
	}
	rows, err := exec.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	entries = make([]*PaymentAuditLog, 0)
	for rows.Next() {
		entry, scanErr := scanPaymentAuditLogRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		entries = append(entries, entry)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return entries, nil
}

func querySinglePaymentAuditLog(ctx context.Context, exec PaymentSQLExecutor, query string, args ...any) (entry *PaymentAuditLog, err error) {
	if exec == nil {
		return nil, errors.New("nil payment sql executor")
	}
	rows, err := exec.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	if !rows.Next() {
		if err = rows.Err(); err != nil {
			return nil, err
		}
		return nil, stdsql.ErrNoRows
	}
	entry, err = scanPaymentAuditLogRow(rows)
	if err != nil {
		return nil, err
	}
	if rows.Next() {
		return nil, ErrPaymentSQLNotSingular
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return entry, nil
}

// CreatePaymentAuditLog inserts a row into payment_audit_logs and returns it.
func CreatePaymentAuditLog(ctx context.Context, exec PaymentSQLExecutor, entry *PaymentAuditLog) (*PaymentAuditLog, error) {
	if entry == nil {
		return nil, errors.New("payment audit log is nil")
	}
	createdAt := entry.CreatedAt
	if createdAt.IsZero() {
		createdAt = time.Now().UTC()
	} else {
		createdAt = createdAt.UTC()
	}
	const query = `
		INSERT INTO payment_audit_logs (order_id, action, detail, operator, created_at)
		VALUES ($1, $2, $3, $4, $5)
		RETURNING ` + paymentAuditLogColumns
	return querySinglePaymentAuditLog(
		ctx, exec, query,
		entry.OrderID,
		entry.Action,
		entry.Detail,
		entry.Operator,
		createdAt,
	)
}

// PaymentSQLiteSchemaDDL creates the 3 payment tables and their indexes for SQLite tests.
const PaymentSQLiteSchemaDDL = `
CREATE TABLE IF NOT EXISTS payment_provider_instances (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	provider_key TEXT NOT NULL,
	name TEXT NOT NULL DEFAULT '',
	config TEXT NOT NULL,
	supported_types TEXT NOT NULL DEFAULT '',
	enabled BOOLEAN NOT NULL DEFAULT TRUE,
	payment_mode TEXT NOT NULL DEFAULT '',
	sort_order INTEGER NOT NULL DEFAULT 0,
	limits TEXT NOT NULL DEFAULT '',
	refund_enabled BOOLEAN NOT NULL DEFAULT FALSE,
	allow_user_refund BOOLEAN NOT NULL DEFAULT FALSE,
	recharge_fee_rate REAL NULL,
	balance_recharge_multiplier REAL NULL,
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS paymentproviderinstance_provider_key ON payment_provider_instances (provider_key);
CREATE INDEX IF NOT EXISTS paymentproviderinstance_enabled ON payment_provider_instances (enabled);

CREATE TABLE IF NOT EXISTS payment_orders (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	user_id INTEGER NOT NULL REFERENCES users(id),
	user_email TEXT NOT NULL,
	user_name TEXT NOT NULL,
	user_notes TEXT NULL,
	amount REAL NOT NULL,
	pay_amount REAL NOT NULL,
	fee_rate REAL NOT NULL DEFAULT 0,
	recharge_code TEXT NOT NULL,
	out_trade_no TEXT NOT NULL DEFAULT '',
	payment_type TEXT NOT NULL,
	payment_trade_no TEXT NOT NULL DEFAULT '',
	pay_url TEXT NULL,
	qr_code TEXT NULL,
	qr_code_img TEXT NULL,
	order_type TEXT NOT NULL DEFAULT 'balance',
	plan_id INTEGER NULL,
	subscription_group_id INTEGER NULL,
	subscription_days INTEGER NULL,
	provider_instance_id TEXT NULL,
	provider_key TEXT NULL,
	provider_snapshot TEXT NULL,
	status TEXT NOT NULL DEFAULT 'PENDING',
	refund_amount REAL NOT NULL DEFAULT 0,
	refund_reason TEXT NULL,
	refund_at TIMESTAMP NULL,
	force_refund BOOLEAN NOT NULL DEFAULT FALSE,
	refund_requested_at TIMESTAMP NULL,
	refund_request_reason TEXT NULL,
	refund_requested_by TEXT NULL,
	expires_at TIMESTAMP NOT NULL,
	paid_at TIMESTAMP NULL,
	completed_at TIMESTAMP NULL,
	failed_at TIMESTAMP NULL,
	failed_reason TEXT NULL,
	client_ip TEXT NOT NULL DEFAULT '',
	src_host TEXT NOT NULL DEFAULT '',
	src_url TEXT NULL,
	subsite_id INTEGER NULL,
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
	updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE UNIQUE INDEX IF NOT EXISTS paymentorder_out_trade_no ON payment_orders (out_trade_no) WHERE out_trade_no <> '';
CREATE INDEX IF NOT EXISTS paymentorder_user_id ON payment_orders (user_id);
CREATE INDEX IF NOT EXISTS paymentorder_status ON payment_orders (status);
CREATE INDEX IF NOT EXISTS paymentorder_expires_at ON payment_orders (expires_at);
CREATE INDEX IF NOT EXISTS paymentorder_created_at ON payment_orders (created_at);
CREATE INDEX IF NOT EXISTS paymentorder_paid_at ON payment_orders (paid_at);
CREATE INDEX IF NOT EXISTS paymentorder_payment_type_paid_at ON payment_orders (payment_type, paid_at);
CREATE INDEX IF NOT EXISTS paymentorder_order_type ON payment_orders (order_type);

CREATE TABLE IF NOT EXISTS payment_audit_logs (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	order_id TEXT NOT NULL,
	action TEXT NOT NULL,
	detail TEXT NOT NULL DEFAULT '',
	operator TEXT NOT NULL DEFAULT 'system',
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS paymentauditlog_order_id ON payment_audit_logs (order_id);

CREATE TABLE IF NOT EXISTS subsite_online_order_clawbacks (
	id INTEGER PRIMARY KEY AUTOINCREMENT,
	subsite_id INTEGER NOT NULL,
	clawback_id INTEGER NOT NULL,
	user_id INTEGER NOT NULL,
	source_type TEXT NOT NULL CHECK (source_type IN ('payment_order', 'crypto_deposit')),
	source_id INTEGER NOT NULL,
	amount REAL NOT NULL CHECK (amount > 0),
	rebate_reversed REAL NOT NULL DEFAULT 0 CHECK (rebate_reversed >= 0),
	created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP
);
CREATE INDEX IF NOT EXISTS idx_subsite_online_order_clawbacks_source ON subsite_online_order_clawbacks (source_type, source_id);
CREATE INDEX IF NOT EXISTS idx_subsite_online_order_clawbacks_subsite_user ON subsite_online_order_clawbacks (subsite_id, user_id);
CREATE INDEX IF NOT EXISTS idx_subsite_online_order_clawbacks_clawback_id ON subsite_online_order_clawbacks (clawback_id);
`

// EnsurePaymentSQLiteTables ensures payment_orders, payment_provider_instances,
// and payment_audit_logs exist on a SQLite database connection/client.
func EnsurePaymentSQLiteTables(ctx context.Context, exec PaymentSQLExecutor) error {
	if exec == nil {
		return errors.New("nil payment sql executor")
	}
	_, err := exec.ExecContext(ctx, PaymentSQLiteSchemaDDL)
	return err
}
