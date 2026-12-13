package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
)

// SubscriptionPlan represents a subscription plan configuration stored in subscription_plans.
type SubscriptionPlan struct {
	ID            int64     `json:"id,omitempty"`
	GroupID       int64     `json:"group_id,omitempty"`
	Name          string    `json:"name,omitempty"`
	Description   string    `json:"description,omitempty"`
	Price         float64   `json:"price,omitempty"`
	OriginalPrice *float64  `json:"original_price,omitempty"`
	Currency      string    `json:"currency,omitempty"`
	ValidityDays  int       `json:"validity_days,omitempty"`
	ValidityUnit  string    `json:"validity_unit,omitempty"`
	Features      string    `json:"features,omitempty"`
	ProductName   string    `json:"product_name,omitempty"`
	ForSale       bool      `json:"for_sale,omitempty"`
	SortOrder     int       `json:"sort_order,omitempty"`
	CreatedAt     time.Time `json:"created_at,omitempty"`
	UpdatedAt     time.Time `json:"updated_at,omitempty"`
}

const subscriptionPlanColumns = `
	id, group_id, name, description, price, original_price, currency,
	validity_days, validity_unit, features, product_name, for_sale,
	sort_order, created_at, updated_at`

func scanSubscriptionPlanRow(rows *sql.Rows) (*SubscriptionPlan, error) {
	var (
		p             SubscriptionPlan
		originalPrice sql.NullFloat64
	)
	if err := rows.Scan(
		&p.ID,
		&p.GroupID,
		&p.Name,
		&p.Description,
		&p.Price,
		&originalPrice,
		&p.Currency,
		&p.ValidityDays,
		&p.ValidityUnit,
		&p.Features,
		&p.ProductName,
		&p.ForSale,
		&p.SortOrder,
		&p.CreatedAt,
		&p.UpdatedAt,
	); err != nil {
		return nil, err
	}
	if originalPrice.Valid {
		v := originalPrice.Float64
		p.OriginalPrice = &v
	}
	return &p, nil
}

// normalizePlanCurrency validates and normalizes the display-only currency label.
// Empty means "no label" and is kept as-is so existing plans stay unchanged.
func normalizePlanCurrency(raw string) (string, error) {
	if strings.TrimSpace(raw) == "" {
		return "", nil
	}
	currency, err := payment.NormalizePaymentCurrency(raw)
	if err != nil {
		return "", infraerrors.BadRequest("PLAN_CURRENCY_INVALID", "currency must be a 3-letter ISO currency code")
	}
	return currency, nil
}

// validatePlanRequired checks that all required fields for a plan are provided.
func validatePlanRequired(name string, groupID int64, price float64, validityDays int, validityUnit string, originalPrice *float64) error {
	if strings.TrimSpace(name) == "" {
		return infraerrors.BadRequest("PLAN_NAME_REQUIRED", "plan name is required")
	}
	if groupID <= 0 {
		return infraerrors.BadRequest("PLAN_GROUP_REQUIRED", "group is required")
	}
	if price <= 0 {
		return infraerrors.BadRequest("PLAN_PRICE_INVALID", "price must be > 0")
	}
	if validityDays <= 0 {
		return infraerrors.BadRequest("PLAN_VALIDITY_REQUIRED", "validity days must be > 0")
	}
	if strings.TrimSpace(validityUnit) == "" {
		return infraerrors.BadRequest("PLAN_VALIDITY_UNIT_REQUIRED", "validity unit is required")
	}
	if originalPrice != nil && *originalPrice < 0 {
		return infraerrors.BadRequest("PLAN_ORIGINAL_PRICE_INVALID", "original price must be >= 0")
	}
	return nil
}

// validatePlanPatch validates only the non-nil fields in a patch update.
func validatePlanPatch(req UpdatePlanRequest) error {
	if req.Name != nil && strings.TrimSpace(*req.Name) == "" {
		return infraerrors.BadRequest("PLAN_NAME_REQUIRED", "plan name is required")
	}
	if req.GroupID != nil && *req.GroupID <= 0 {
		return infraerrors.BadRequest("PLAN_GROUP_REQUIRED", "group is required")
	}
	if req.Price != nil && *req.Price <= 0 {
		return infraerrors.BadRequest("PLAN_PRICE_INVALID", "price must be > 0")
	}
	if req.ValidityDays != nil && *req.ValidityDays <= 0 {
		return infraerrors.BadRequest("PLAN_VALIDITY_REQUIRED", "validity days must be > 0")
	}
	if req.ValidityUnit != nil && strings.TrimSpace(*req.ValidityUnit) == "" {
		return infraerrors.BadRequest("PLAN_VALIDITY_UNIT_REQUIRED", "validity unit is required")
	}
	if req.OriginalPrice != nil && *req.OriginalPrice < 0 {
		return infraerrors.BadRequest("PLAN_ORIGINAL_PRICE_INVALID", "original price must be >= 0")
	}
	return nil
}

// --- Plan CRUD ---

// PlanGroupInfo holds the group details needed for subscription plan display.
type PlanGroupInfo struct {
	Platform           string   `json:"platform"`
	Name               string   `json:"name"`
	RateMultiplier     float64  `json:"rate_multiplier"`
	PeakRateEnabled    bool     `json:"peak_rate_enabled"`
	PeakStart          string   `json:"peak_start"`
	PeakEnd            string   `json:"peak_end"`
	PeakRateMultiplier float64  `json:"peak_rate_multiplier"`
	DailyLimitUSD      *float64 `json:"daily_limit_usd"`
	WeeklyLimitUSD     *float64 `json:"weekly_limit_usd"`
	MonthlyLimitUSD    *float64 `json:"monthly_limit_usd"`
	ModelScopes        []string `json:"supported_model_scopes"`
}

// GetGroupInfoMap returns a map of group_id → PlanGroupInfo for the given plans.
func (s *PaymentConfigService) GetGroupInfoMap(ctx context.Context, plans []*SubscriptionPlan) map[int64]PlanGroupInfo {
	ids := make([]int64, 0, len(plans))
	seen := make(map[int64]bool)
	for _, p := range plans {
		if !seen[p.GroupID] {
			seen[p.GroupID] = true
			ids = append(ids, p.GroupID)
		}
	}
	if len(ids) == 0 || s.entClient == nil {
		return nil
	}
	exec := s.entClient
	if tx := dbent.TxFromContext(ctx); tx != nil {
		exec = tx.Client()
	}
	placeholders := make([]string, len(ids))
	args := make([]any, len(ids))
	for i, id := range ids {
		placeholders[i] = "$" + strconv.Itoa(i+1)
		args[i] = id
	}
	rows, err := exec.QueryContext(ctx, `
		SELECT
			id, platform, name, rate_multiplier,
			peak_rate_enabled, peak_start, peak_end, peak_rate_multiplier,
			daily_limit_usd, weekly_limit_usd, monthly_limit_usd, supported_model_scopes
		FROM groups
		WHERE deleted_at IS NULL AND id IN (`+strings.Join(placeholders, ",")+`)
	`, args...)
	if err != nil {
		return nil
	}
	defer func() { _ = rows.Close() }()
	m := make(map[int64]PlanGroupInfo, len(ids))
	for rows.Next() {
		var (
			id              int64
			info            PlanGroupInfo
			dailyLimitUSD   sql.NullFloat64
			weeklyLimitUSD  sql.NullFloat64
			monthlyLimitUSD sql.NullFloat64
			scopesRaw       []byte
		)
		if scanErr := rows.Scan(
			&id,
			&info.Platform,
			&info.Name,
			&info.RateMultiplier,
			&info.PeakRateEnabled,
			&info.PeakStart,
			&info.PeakEnd,
			&info.PeakRateMultiplier,
			&dailyLimitUSD,
			&weeklyLimitUSD,
			&monthlyLimitUSD,
			&scopesRaw,
		); scanErr != nil {
			return nil
		}
		if dailyLimitUSD.Valid {
			v := dailyLimitUSD.Float64
			info.DailyLimitUSD = &v
		}
		if weeklyLimitUSD.Valid {
			v := weeklyLimitUSD.Float64
			info.WeeklyLimitUSD = &v
		}
		if monthlyLimitUSD.Valid {
			v := monthlyLimitUSD.Float64
			info.MonthlyLimitUSD = &v
		}
		if len(scopesRaw) > 0 && string(scopesRaw) != "null" {
			_ = json.Unmarshal(scopesRaw, &info.ModelScopes)
		}
		m[id] = info
	}
	if err := rows.Err(); err != nil {
		return nil
	}
	return m
}

func (s *PaymentConfigService) ListPlans(ctx context.Context) ([]*SubscriptionPlan, error) {
	return s.queryPlans(ctx, `SELECT `+subscriptionPlanColumns+` FROM subscription_plans ORDER BY sort_order ASC`)
}

func (s *PaymentConfigService) ListPlansForSale(ctx context.Context) ([]*SubscriptionPlan, error) {
	if tenant, ok := SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		return []*SubscriptionPlan{}, nil
	}
	return s.queryPlans(ctx, `SELECT `+subscriptionPlanColumns+` FROM subscription_plans WHERE for_sale = TRUE ORDER BY sort_order ASC`)
}

func (s *PaymentConfigService) queryPlans(ctx context.Context, query string, args ...any) (plans []*SubscriptionPlan, err error) {
	rows, err := s.entClient.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()

	plans = make([]*SubscriptionPlan, 0)
	for rows.Next() {
		p, scanErr := scanSubscriptionPlanRow(rows)
		if scanErr != nil {
			return nil, scanErr
		}
		plans = append(plans, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return plans, nil
}

func (s *PaymentConfigService) CreatePlan(ctx context.Context, req CreatePlanRequest) (plan *SubscriptionPlan, err error) {
	if err := validatePlanRequired(req.Name, req.GroupID, req.Price, req.ValidityDays, req.ValidityUnit, req.OriginalPrice); err != nil {
		return nil, err
	}
	currency, err := normalizePlanCurrency(req.Currency)
	if err != nil {
		return nil, err
	}
	var originalPrice any
	if req.OriginalPrice != nil {
		originalPrice = *req.OriginalPrice
	}
	now := time.Now().UTC()
	const query = `
		INSERT INTO subscription_plans (
			group_id, name, description, price, original_price, currency,
			validity_days, validity_unit, features, product_name, for_sale,
			sort_order, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14)
		RETURNING ` + subscriptionPlanColumns
	rows, err := s.entClient.QueryContext(
		ctx, query,
		req.GroupID, req.Name, req.Description, req.Price, originalPrice, currency,
		req.ValidityDays, req.ValidityUnit, req.Features, req.ProductName, req.ForSale,
		req.SortOrder, now, now,
	)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, sql.ErrNoRows
	}
	plan, err = scanSubscriptionPlanRow(rows)
	if err != nil {
		return nil, err
	}
	return plan, rows.Err()
}

// UpdatePlan updates a subscription plan by ID (patch semantics).
func (s *PaymentConfigService) UpdatePlan(ctx context.Context, id int64, req UpdatePlanRequest) (plan *SubscriptionPlan, err error) {
	if err := validatePlanPatch(req); err != nil {
		return nil, err
	}
	setClauses := make([]string, 0, 13)
	args := make([]any, 0, 14)
	addField := func(column string, value any) {
		args = append(args, value)
		setClauses = append(setClauses, fmt.Sprintf("%s = $%d", column, len(args)))
	}
	if req.GroupID != nil {
		addField("group_id", *req.GroupID)
	}
	if req.Name != nil {
		addField("name", *req.Name)
	}
	if req.Description != nil {
		addField("description", *req.Description)
	}
	if req.Price != nil {
		addField("price", *req.Price)
	}
	if req.OriginalPrice != nil {
		addField("original_price", *req.OriginalPrice)
	}
	if req.Currency != nil {
		currency, normErr := normalizePlanCurrency(*req.Currency)
		if normErr != nil {
			return nil, normErr
		}
		addField("currency", currency)
	}
	if req.ValidityDays != nil {
		addField("validity_days", *req.ValidityDays)
	}
	if req.ValidityUnit != nil {
		addField("validity_unit", *req.ValidityUnit)
	}
	if req.Features != nil {
		addField("features", *req.Features)
	}
	if req.ProductName != nil {
		addField("product_name", *req.ProductName)
	}
	if req.ForSale != nil {
		addField("for_sale", *req.ForSale)
	}
	if req.SortOrder != nil {
		addField("sort_order", *req.SortOrder)
	}
	addField("updated_at", time.Now().UTC())
	args = append(args, id)
	query := fmt.Sprintf(
		`UPDATE subscription_plans SET %s WHERE id = $%d RETURNING %s`,
		strings.Join(setClauses, ", "),
		len(args),
		subscriptionPlanColumns,
	)
	rows, err := s.entClient.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, infraerrors.NotFound("PLAN_NOT_FOUND", "subscription plan not found")
	}
	plan, err = scanSubscriptionPlanRow(rows)
	if err != nil {
		return nil, err
	}
	return plan, rows.Err()
}

func (s *PaymentConfigService) DeletePlan(ctx context.Context, id int64) error {
	count, err := s.countPendingOrdersByPlan(ctx, id)
	if err != nil {
		return fmt.Errorf("check pending orders: %w", err)
	}
	if count > 0 {
		return infraerrors.Conflict("PENDING_ORDERS",
			fmt.Sprintf("this plan has %d in-progress orders and cannot be deleted — wait for orders to complete first", count))
	}
	res, err := s.entClient.ExecContext(ctx, `DELETE FROM subscription_plans WHERE id = $1`, id)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return infraerrors.NotFound("PLAN_NOT_FOUND", "subscription plan not found")
	}
	return nil
}

// GetPlan returns a subscription plan by ID.
func (s *PaymentConfigService) GetPlan(ctx context.Context, id int64) (plan *SubscriptionPlan, err error) {
	rows, err := s.entClient.QueryContext(
		ctx,
		`SELECT `+subscriptionPlanColumns+` FROM subscription_plans WHERE id = $1`,
		id,
	)
	if err != nil {
		return nil, infraerrors.NotFound("PLAN_NOT_FOUND", "subscription plan not found")
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	if !rows.Next() {
		return nil, infraerrors.NotFound("PLAN_NOT_FOUND", "subscription plan not found")
	}
	plan, err = scanSubscriptionPlanRow(rows)
	if err != nil {
		return nil, infraerrors.NotFound("PLAN_NOT_FOUND", "subscription plan not found")
	}
	if err := rows.Err(); err != nil {
		return nil, infraerrors.NotFound("PLAN_NOT_FOUND", "subscription plan not found")
	}
	return plan, nil
}
