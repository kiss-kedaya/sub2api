package service

import (
	"context"
	stdsql "database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/payment/provider"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/servertiming"
	"github.com/shopspring/decimal"
	"golang.org/x/sync/errgroup"
)

// --- Order Creation ---

func (s *PaymentService) CreateOrder(ctx context.Context, req CreateOrderRequest) (*CreateOrderResponse, error) {
	if req.OrderType == "" {
		req.OrderType = payment.OrderTypeBalance
	}
	if normalized := NormalizeVisibleMethod(req.PaymentType); normalized != "" {
		req.PaymentType = normalized
	}
	// Address deposits have no checkout-order association. Do not create an
	// order that can never settle (especially a subscription order).
	if strings.EqualFold(strings.TrimSpace(req.PaymentType), payment.TypeCrypto) {
		return nil, infraerrors.BadRequest("CRYPTO_DIRECT_DEPOSIT_ONLY", "请使用链上充值页面，到账后直接增加余额；订阅请使用其他支付方式")
	}
	cfg, err := s.configService.GetPaymentConfig(ctx)
	if err != nil {
		return nil, fmt.Errorf("get payment config: %w", err)
	}
	if !cfg.Enabled {
		return nil, infraerrors.Forbidden("PAYMENT_DISABLED", "payment system is disabled")
	}
	plan, err := s.validateOrderInput(ctx, req, cfg)
	if err != nil {
		return nil, err
	}
	if err := s.checkCancelRateLimit(ctx, req.UserID, cfg); err != nil {
		return nil, err
	}
	user, err := s.userRepo.GetByID(ctx, req.UserID)
	if err != nil {
		return nil, fmt.Errorf("get user: %w", err)
	}
	if user.Status != payment.EntityStatusActive {
		return nil, infraerrors.Forbidden("USER_INACTIVE", "user account is disabled")
	}
	if user.BalanceDisabled && (req.OrderType == payment.OrderTypeSubscription || req.OrderType == payment.OrderTypeBalance) {
		return nil, ErrBalanceDisabled
	}
	if req.OrderType == payment.OrderTypeSubscription && user.SubsiteID != nil && *user.SubsiteID > 0 {
		return nil, infraerrors.NotFound("PLAN_NOT_AVAILABLE", "plan not found or not for sale")
	}
	if s.notificationEmailService != nil {
		s.notificationEmailService.RememberRecipientLocale(ctx, req.UserID, user.Email, req.Locale)
	}
	orderAmount := req.Amount
	limitAmount := req.Amount
	planCurrency := ""
	if plan != nil {
		orderAmount = plan.Price
		limitAmount = plan.Price
		planCurrency = plan.Currency
	} else if req.OrderType == payment.OrderTypeBalance {
		orderAmount = calculateCreditedBalance(req.Amount, cfg.BalanceRechargeMultiplier)
	}
	feeRate := cfg.RechargeFeeRate
	methodCurrency := payment.DefaultPaymentCurrency
	if s.configService != nil {
		methodCurrency, err = s.configService.ValidateMethodCurrencyConsistency(ctx, req.PaymentType)
		if err != nil {
			return nil, err
		}
	}
	_, payAmount, err := calculateCreateOrderPayAmountForOrderType(limitAmount, feeRate, methodCurrency, req.OrderType, planCurrency, cfg.SubscriptionUSDToCNYRate)
	if err != nil {
		return nil, err
	}
	if isSubsiteWeChatPaymentBypass(ctx, user) {
		req.IsWeChatBrowser = false
		req.OpenID = ""
	}
	sel, err := s.selectCreateOrderInstance(ctx, req, cfg, payAmount)
	if err != nil {
		return nil, err
	}
	if err := s.validateSelectedCreateOrderInstance(ctx, req, sel); err != nil {
		return nil, err
	}
	if sel != nil && sel.ProviderKey == payment.TypeCrypto {
		return nil, infraerrors.BadRequest("CRYPTO_DIRECT_DEPOSIT_ONLY", "请使用链上充值页面，到账后直接增加余额")
	}
	feeRate, multiplier := resolveInstanceRechargeTerms(cfg, sel)
	if plan == nil && req.OrderType == payment.OrderTypeBalance {
		orderAmount = calculateCreditedBalance(req.Amount, multiplier)
	}
	selectedCurrency := payment.DefaultPaymentCurrency
	if sel != nil {
		selectedCurrency = paymentProviderConfigCurrency(sel.ProviderKey, sel.Config)
	}
	payCurrency := methodCurrency
	if selectedCurrency != "" {
		payCurrency = selectedCurrency
	}
	payAmountStr, payAmount, err := calculateCreateOrderPayAmountForOrderType(limitAmount, feeRate, payCurrency, req.OrderType, planCurrency, cfg.SubscriptionUSDToCNYRate)
	if err != nil {
		return nil, err
	}
	if err := validateSelectedCreateOrderAmountCurrency(payAmountStr, sel); err != nil {
		return nil, err
	}
	oauthResp, err := s.maybeBuildWeChatOAuthRequiredResponseForSelection(ctx, req, limitAmount, payAmount, feeRate, sel)
	if err != nil {
		return nil, err
	}
	if oauthResp != nil {
		return oauthResp, nil
	}
	// Reject an attacker-controlled result-page query before an order is stored
	// or a signed checkout request is sent to the provider. Compute once and
	// pass through to invokeProvider so server origin resolution is consistent.
	canonicalReturnURL, err := s.canonicalizeOrderReturnURL(ctx, req, user, sel)
	if err != nil {
		return nil, err
	}
	order, err := s.createOrderInTx(ctx, req, user, plan, cfg, orderAmount, limitAmount, feeRate, payAmount, sel)
	if err != nil {
		return nil, err
	}
	resp, err := s.invokeProvider(ctx, order, req, cfg, limitAmount, payAmountStr, payAmount, plan, sel, canonicalReturnURL)
	if err != nil {
		_, _ = s.entClient.ExecContext(
			ctx,
			`UPDATE payment_orders SET status = $1, updated_at = $2 WHERE id = $3 AND status = $4`,
			OrderStatusFailed, time.Now().UTC(), order.ID, OrderStatusPending,
		)
		return nil, err
	}
	return resp, nil
}

func (s *PaymentService) validateOrderInput(ctx context.Context, req CreateOrderRequest, cfg *PaymentConfig) (*SubscriptionPlan, error) {
	switch req.OrderType {
	case payment.OrderTypeBalance:
		if cfg.BalanceDisabled {
			return nil, infraerrors.Forbidden("BALANCE_PAYMENT_DISABLED", "balance recharge has been disabled")
		}
	case payment.OrderTypeSubscription:
		return s.validateSubOrder(ctx, req)
	default:
		return nil, infraerrors.BadRequest("INVALID_ORDER_TYPE", "order_type must be balance or subscription")
	}
	if math.IsNaN(req.Amount) || math.IsInf(req.Amount, 0) || req.Amount <= 0 {
		return nil, infraerrors.BadRequest("INVALID_AMOUNT", "amount must be a positive number")
	}
	if (cfg.MinAmount > 0 && req.Amount < cfg.MinAmount) || (cfg.MaxAmount > 0 && req.Amount > cfg.MaxAmount) {
		return nil, infraerrors.BadRequest("INVALID_AMOUNT", "amount out of range").
			WithMetadata(map[string]string{"min": fmt.Sprintf("%.2f", cfg.MinAmount), "max": fmt.Sprintf("%.2f", cfg.MaxAmount)})
	}
	return nil, nil
}

func (s *PaymentService) validateSubOrder(ctx context.Context, req CreateOrderRequest) (*SubscriptionPlan, error) {
	if tenant, ok := SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		return nil, infraerrors.NotFound("PLAN_NOT_AVAILABLE", "plan not found or not for sale")
	}
	if req.PlanID == 0 {
		return nil, infraerrors.BadRequest("INVALID_INPUT", "subscription order requires a plan")
	}
	plan, err := s.configService.GetPlan(ctx, req.PlanID)
	if err != nil || !plan.ForSale {
		return nil, infraerrors.NotFound("PLAN_NOT_AVAILABLE", "plan not found or not for sale")
	}
	group, err := s.groupRepo.GetByID(ctx, plan.GroupID)
	if err != nil || group.Status != payment.EntityStatusActive {
		return nil, infraerrors.NotFound("GROUP_NOT_FOUND", "subscription group is no longer available")
	}
	if !group.IsSubscriptionType() {
		return nil, infraerrors.BadRequest("GROUP_TYPE_MISMATCH", "group is not a subscription type")
	}
	return plan, nil
}

func (s *PaymentService) createOrderInTx(ctx context.Context, req CreateOrderRequest, user *User, plan *SubscriptionPlan, cfg *PaymentConfig, orderAmount, limitAmount, feeRate, payAmount float64, sel *payment.InstanceSelection) (*PaymentOrder, error) {
	var lastErr error
	for attempt := 0; attempt < payment.MaxOrderIDAllocationAttempts; attempt++ {
		order, orderID, outTradeNo, err := s.createOrderInSingleTx(ctx, req, user, plan, cfg, orderAmount, limitAmount, feeRate, payAmount, sel)
		if err == nil {
			return order, nil
		}
		lastErr = err
		if !IsPaymentSQLConstraintError(err) || attempt+1 >= payment.MaxOrderIDAllocationAttempts {
			return nil, err
		}
		// Only retry when the rolled-back insert raced against another order
		// claiming the same random primary key or out_trade_no.
		collided, checkErr := PaymentOrderIDOrOutTradeNoExists(ctx, s.entClient, orderID, outTradeNo)
		if checkErr != nil || !collided {
			return nil, err
		}
	}
	return nil, lastErr
}

func (s *PaymentService) createOrderInSingleTx(ctx context.Context, req CreateOrderRequest, user *User, plan *SubscriptionPlan, cfg *PaymentConfig, orderAmount, limitAmount, feeRate, payAmount float64, sel *payment.InstanceSelection) (*PaymentOrder, int64, string, error) {
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return nil, 0, "", fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	// The pending/daily checks are read-then-write. Serialize every order
	// creation of the same user so a concurrent request cannot count before
	// the previous one commits; the transaction-scoped lock is released on
	// commit/rollback and different users hash to different keys.
	if err := lockPaymentOrderCreateForUser(ctx, s.entClient, tx, req.UserID); err != nil {
		return nil, 0, "", err
	}
	if err := s.checkPendingLimit(ctx, tx, req.UserID, cfg.MaxPendingOrders); err != nil {
		return nil, 0, "", err
	}
	if err := s.checkDailyLimit(ctx, tx, req.UserID, limitAmount, cfg.DailyLimit); err != nil {
		return nil, 0, "", err
	}
	liveSubsiteID, err := loadLiveActiveUserSubsiteIDForOrderCreateTx(ctx, s.entClient, tx, req.UserID, user)
	if err != nil {
		return nil, 0, "", err
	}
	if req.OrderType == payment.OrderTypeSubscription && liveSubsiteID != nil && *liveSubsiteID > 0 {
		return nil, 0, "", infraerrors.NotFound("PLAN_NOT_AVAILABLE", "plan not found or not for sale")
	}
	tm := cfg.OrderTimeoutMin
	if tm <= 0 {
		tm = defaultOrderTimeoutMin
	}
	exp := time.Now().Add(time.Duration(tm) * time.Minute)
	orderID, err := s.allocateOrderID(ctx, tx)
	if err != nil {
		return nil, 0, "", err
	}
	outTradeNo, err := s.allocateOutTradeNo(ctx, tx)
	if err != nil {
		return nil, 0, "", err
	}
	code := fmt.Sprintf("PAY-%d-%d", orderID, time.Now().UnixNano()%100000)
	providerSnapshot := buildPaymentOrderProviderSnapshot(sel, req)
	selectedInstanceID := ""
	selectedProviderKey := ""
	if sel != nil {
		selectedInstanceID = strings.TrimSpace(sel.InstanceID)
		selectedProviderKey = strings.TrimSpace(sel.ProviderKey)
	}
	newOrder := &PaymentOrder{
		ID:               orderID,
		UserID:           req.UserID,
		UserEmail:        user.Email,
		UserName:         user.Username,
		UserNotes:        psNilIfEmpty(user.Notes),
		Amount:           orderAmount,
		PayAmount:        payAmount,
		FeeRate:          feeRate,
		RechargeCode:     code,
		OutTradeNo:       outTradeNo,
		PaymentType:      req.PaymentType,
		PaymentTradeNo:   "",
		OrderType:        req.OrderType,
		Status:           OrderStatusPending,
		ExpiresAt:        exp,
		ClientIP:         req.ClientIP,
		SrcHost:          req.SrcHost,
		ProviderSnapshot: providerSnapshot,
	}
	if req.SrcURL != "" {
		v := req.SrcURL
		newOrder.SrcURL = &v
	}
	if liveSubsiteID != nil && *liveSubsiteID > 0 {
		v := *liveSubsiteID
		newOrder.SubsiteID = &v
	}
	if selectedInstanceID != "" {
		v := selectedInstanceID
		newOrder.ProviderInstanceID = &v
	}
	if selectedProviderKey != "" {
		v := selectedProviderKey
		newOrder.ProviderKey = &v
	}
	if plan != nil {
		planID := plan.ID
		groupID := plan.GroupID
		days := psComputeValidityDays(plan.ValidityDays, plan.ValidityUnit)
		newOrder.PlanID = &planID
		newOrder.SubscriptionGroupID = &groupID
		newOrder.SubscriptionDays = &days
	}
	order, err := CreatePaymentOrder(ctx, tx, newOrder)
	if err != nil {
		return nil, orderID, outTradeNo, fmt.Errorf("create order: %w", err)
	}
	if err := tx.Commit(); err != nil {
		return nil, orderID, outTradeNo, fmt.Errorf("commit order transaction: %w", err)
	}
	return order, orderID, outTradeNo, nil
}

func (s *PaymentService) nextOrderID() (int64, error) {
	if s != nil && s.orderIDGen != nil {
		return s.orderIDGen()
	}
	return payment.GenerateRandomOrderID()
}

func (s *PaymentService) allocateOrderID(ctx context.Context, tx *dbent.Tx) (int64, error) {
	for attempt := 0; attempt < payment.MaxOrderIDAllocationAttempts; attempt++ {
		candidate, err := s.nextOrderID()
		if err != nil {
			return 0, err
		}
		exists, err := PaymentOrderIDExists(ctx, tx, candidate)
		if err != nil {
			return 0, fmt.Errorf("check order id uniqueness: %w", err)
		}
		if !exists {
			return candidate, nil
		}
	}
	return 0, fmt.Errorf("generate unique order id: exhausted %d attempts", payment.MaxOrderIDAllocationAttempts)
}

func (s *PaymentService) allocateOutTradeNo(ctx context.Context, tx *dbent.Tx) (string, error) {
	const maxAttempts = 5
	for attempt := 0; attempt < maxAttempts; attempt++ {
		candidate := generateOutTradeNo()
		exists, err := PaymentOrderOutTradeNoExists(ctx, tx, candidate)
		if err != nil {
			return "", fmt.Errorf("check out_trade_no uniqueness: %w", err)
		}
		if !exists {
			return candidate, nil
		}
	}
	return "", fmt.Errorf("generate unique out_trade_no: exhausted %d attempts", maxAttempts)
}

const (
	// paymentOrderCreateLockNamespace keeps this lock in its own hash space so
	// it never collides with advisories taken for a bare user identifier.
	paymentOrderCreateLockNamespace = "payment-order-create:"
	paymentOrderCreateLockQuery     = "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))"
)

// lockPaymentOrderCreateForUser serializes pending/daily limit checks with the
// order insert for a single user. It is a no-op outside PostgreSQL (unit tests
// and deployments that use another dialect), where the transaction-scoped
// advisory lock does not exist.
func lockPaymentOrderCreateForUser(ctx context.Context, client *dbent.Client, tx *dbent.Tx, userID int64) error {
	if client == nil || tx == nil || client.Dialect() != dbent.DialectPostgres {
		return nil
	}
	key := paymentOrderCreateLockKey(userID)
	rows, err := tx.Client().QueryContext(ctx, paymentOrderCreateLockQuery, key)
	if err != nil {
		return fmt.Errorf("lock payment order creation for user: %w", err)
	}
	_ = rows.Close()
	return nil
}

func paymentOrderCreateLockKey(userID int64) string {
	return paymentOrderCreateLockNamespace + strconv.FormatInt(userID, 10)
}

// loadLiveActiveUserSubsiteIDForOrderCreateTx locks the target user row FOR SHARE
// (on Postgres) without filtering deleted_at IS NULL in the WHERE clause so a
// concurrent SoftDeleteSubsiteUserAtomic (which holds FOR UPDATE and sets deleted_at)
// strictly linearizes with order creation: if the soft-delete commits first, this
// query wakes up, observes deleted_at != NULL, and rejects with ErrUserNotFound
// instead of falling back to stale user data and inserting an orphaned payment_orders row.
func loadLiveActiveUserSubsiteIDForOrderCreateTx(ctx context.Context, client *dbent.Client, tx *dbent.Tx, userID int64, fallbackUser *User) (*int64, error) {
	if client == nil || tx == nil || userID <= 0 {
		return resolvePaymentOrderSubsiteID(ctx, fallbackUser), nil
	}
	query := "SELECT subsite_id, deleted_at FROM users WHERE id = $1"
	if client.Dialect() == dbent.DialectPostgres {
		query += " FOR SHARE"
	}
	rows, err := tx.Client().QueryContext(ctx, query, userID)
	if err != nil {
		return nil, fmt.Errorf("load live active user for order: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("read live active user for order: %w", err)
		}
		return nil, ErrUserNotFound
	}
	var (
		subsiteID stdsql.NullInt64
		deletedAt stdsql.NullTime
	)
	if err := rows.Scan(&subsiteID, &deletedAt); err != nil {
		return nil, fmt.Errorf("scan live active user for order: %w", err)
	}
	if deletedAt.Valid {
		return nil, ErrUserNotFound
	}
	if subsiteID.Valid && subsiteID.Int64 > 0 {
		id := subsiteID.Int64
		return &id, nil
	}
	return nil, nil
}

// loadLiveUserSubsiteIDForOrderTx re-reads users.subsite_id inside the order-creation
// or late-recovery transaction under FOR SHARE (on Postgres) so concurrent subsite user
// migration or rollback (which locks users FOR UPDATE in ascending ID order) strictly
// linearizes against order attribution with zero deadlock cycle.
func loadLiveUserSubsiteIDForOrderTx(ctx context.Context, client *dbent.Client, tx *dbent.Tx, userID int64, fallbackUser *User) (*int64, error) {
	return loadLiveUserSubsiteIDWithLockTx(ctx, client, tx, userID, fallbackUser, "FOR SHARE", false)
}

// loadLiveUserSubsiteIDForRedeemTx re-reads users.subsite_id inside a redeem transaction
// under FOR NO KEY UPDATE (on Postgres) because the same transaction subsequently updates
// users.balance; acquiring FOR NO KEY UPDATE upfront avoids a FOR SHARE -> FOR NO KEY UPDATE
// lock-upgrade deadlock when two concurrent subsite balance redeems target the same user,
// while still strictly serializing against migration/rollback/soft-delete's FOR UPDATE.
func loadLiveUserSubsiteIDForRedeemTx(ctx context.Context, client *dbent.Client, tx *dbent.Tx, userID int64, fallbackUser *User) (*int64, error) {
	return loadLiveUserSubsiteIDWithLockTx(ctx, client, tx, userID, fallbackUser, "FOR NO KEY UPDATE", true)
}

func loadLiveUserSubsiteIDWithLockTx(ctx context.Context, client *dbent.Client, tx *dbent.Tx, userID int64, fallbackUser *User, pgLockClause string, rejectSoftDeleted bool) (*int64, error) {
	if client == nil || tx == nil || userID <= 0 {
		return resolvePaymentOrderSubsiteID(ctx, fallbackUser), nil
	}
	query := "SELECT subsite_id FROM users WHERE id = $1 AND deleted_at IS NULL"
	if rejectSoftDeleted {
		query = "SELECT subsite_id, deleted_at FROM users WHERE id = $1"
	}
	if client.Dialect() == dbent.DialectPostgres && pgLockClause != "" {
		query += " " + pgLockClause
	}
	rows, err := tx.Client().QueryContext(ctx, query, userID)
	if err != nil {
		return nil, fmt.Errorf("load live user subsite_id for order: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("read live user subsite_id for order: %w", err)
		}
		return resolvePaymentOrderSubsiteID(ctx, fallbackUser), nil
	}
	var subsiteID stdsql.NullInt64
	if rejectSoftDeleted {
		var deletedAt stdsql.NullTime
		if err := rows.Scan(&subsiteID, &deletedAt); err != nil {
			return nil, fmt.Errorf("scan live user subsite_id for order: %w", err)
		}
		if deletedAt.Valid {
			return nil, ErrUserNotFound
		}
	} else if err := rows.Scan(&subsiteID); err != nil {
		return nil, fmt.Errorf("scan live user subsite_id for order: %w", err)
	}
	if subsiteID.Valid && subsiteID.Int64 > 0 {
		id := subsiteID.Int64
		return &id, nil
	}
	return nil, nil
}

func (s *PaymentService) checkPendingLimit(ctx context.Context, tx *dbent.Tx, userID int64, max int) error {
	if max <= 0 {
		max = defaultMaxPendingOrders
	}
	c, err := paymentQueryCount(
		ctx, tx,
		`SELECT COUNT(*) FROM payment_orders WHERE user_id = $1 AND status = $2`,
		userID, OrderStatusPending,
	)
	if err != nil {
		return fmt.Errorf("count pending orders: %w", err)
	}
	if c >= max {
		return infraerrors.TooManyRequests("TOO_MANY_PENDING", "too_many_pending").
			WithMetadata(map[string]string{"max": strconv.Itoa(max)})
	}
	return nil
}

func buildPaymentOrderProviderSnapshot(sel *payment.InstanceSelection, req CreateOrderRequest) map[string]any {
	if sel == nil {
		return nil
	}

	snapshot := map[string]any{}
	snapshot["schema_version"] = 2

	instanceID := strings.TrimSpace(sel.InstanceID)
	if instanceID != "" {
		snapshot["provider_instance_id"] = instanceID
	}

	providerKey := strings.TrimSpace(sel.ProviderKey)
	if providerKey != "" {
		snapshot["provider_key"] = providerKey
	}

	paymentMode := strings.TrimSpace(sel.PaymentMode)
	if paymentMode != "" {
		snapshot["payment_mode"] = paymentMode
	}

	if providerKey == payment.TypeWxpay {
		if merchantAppID := paymentOrderSnapshotWxpayAppID(sel, req); merchantAppID != "" {
			snapshot["merchant_app_id"] = merchantAppID
		}
		if merchantID := strings.TrimSpace(sel.Config["mchId"]); merchantID != "" {
			snapshot["merchant_id"] = merchantID
		}
		snapshot["currency"] = payment.DefaultPaymentCurrency
	}
	if providerKey == payment.TypeAlipay {
		if merchantAppID := strings.TrimSpace(sel.Config["appId"]); merchantAppID != "" {
			snapshot["merchant_app_id"] = merchantAppID
		}
	}
	if providerKey == payment.TypeEasyPay {
		if merchantID := strings.TrimSpace(sel.Config["pid"]); merchantID != "" {
			snapshot["merchant_id"] = merchantID
		}
	}
	if providerKey == payment.TypeStripe {
		snapshot["currency"] = paymentProviderConfigCurrency(providerKey, sel.Config)
	}
	if providerKey == payment.TypeAirwallex {
		if accountID := strings.TrimSpace(sel.Config["accountId"]); accountID != "" {
			snapshot["merchant_id"] = accountID
		}
		snapshot["currency"] = paymentProviderConfigCurrency(providerKey, sel.Config)
	}
	if providerKey == payment.TypeEpusdt {
		if merchantID := strings.TrimSpace(sel.Config["pid"]); merchantID != "" {
			snapshot["merchant_id"] = merchantID
		}
		snapshot["currency"] = paymentProviderConfigCurrency(providerKey, sel.Config)
	}

	if len(snapshot) == 1 {
		return nil
	}
	return snapshot
}

func paymentOrderSnapshotWxpayAppID(sel *payment.InstanceSelection, req CreateOrderRequest) string {
	if sel == nil || strings.TrimSpace(sel.ProviderKey) != payment.TypeWxpay {
		return ""
	}
	if strings.TrimSpace(req.OpenID) != "" {
		return strings.TrimSpace(provider.ResolveWxpayJSAPIAppID(sel.Config))
	}
	return strings.TrimSpace(sel.Config["appId"])
}

func (s *PaymentService) checkDailyLimit(ctx context.Context, tx *dbent.Tx, userID int64, amount, limit float64) error {
	if limit <= 0 {
		return nil
	}
	ts := psStartOfDayUTC(time.Now())
	rows, err := tx.QueryContext(
		ctx,
		`SELECT order_type, pay_amount, amount
		 FROM payment_orders
		 WHERE user_id = $1 AND status IN ($2, $3, $4) AND paid_at >= $5`,
		userID, OrderStatusPaid, OrderStatusRecharging, OrderStatusCompleted, ts,
	)
	if err != nil {
		return fmt.Errorf("query daily usage: %w", err)
	}
	var used float64
	for rows.Next() {
		var (
			orderType string
			payAmt    float64
			amt       float64
		)
		if scanErr := rows.Scan(&orderType, &payAmt, &amt); scanErr != nil {
			_ = rows.Close()
			return fmt.Errorf("query daily usage: %w", scanErr)
		}
		if orderType == payment.OrderTypeBalance {
			used += payAmt
			continue
		}
		used += amt
	}
	rowsErr := rows.Err()
	closeErr := rows.Close()
	if rowsErr != nil {
		return fmt.Errorf("query daily usage: %w", rowsErr)
	}
	if closeErr != nil {
		return fmt.Errorf("query daily usage: %w", closeErr)
	}
	if used+amount > limit {
		return infraerrors.TooManyRequests("DAILY_LIMIT_EXCEEDED", "daily_limit_exceeded").
			WithMetadata(map[string]string{"remaining": fmt.Sprintf("%.2f", math.Max(0, limit-used))})
	}
	return nil
}

func (s *PaymentService) selectCreateOrderInstance(ctx context.Context, req CreateOrderRequest, cfg *PaymentConfig, payAmount float64) (*payment.InstanceSelection, error) {
	selectCtx, err := s.prepareCreateOrderSelectionContext(ctx, req)
	if err != nil {
		return nil, err
	}
	sel, err := s.loadBalancer.SelectInstance(selectCtx, "", req.PaymentType, payment.Strategy(cfg.LoadBalanceStrategy), payAmount)
	if err != nil {
		return nil, infraerrors.ServiceUnavailable("PAYMENT_GATEWAY_ERROR", "method_not_configured").
			WithMetadata(map[string]string{"payment_type": req.PaymentType})
	}
	if sel == nil {
		return nil, infraerrors.TooManyRequests("NO_AVAILABLE_INSTANCE", "no_available_instance")
	}
	return sel, nil
}

func (s *PaymentService) prepareCreateOrderSelectionContext(ctx context.Context, req CreateOrderRequest) (context.Context, error) {
	if !requestNeedsWeChatJSAPICompatibility(req) {
		return ctx, nil
	}
	if !s.usesOfficialWxpayVisibleMethod(ctx) {
		return ctx, nil
	}
	expectedAppID, _, err := s.getWeChatPaymentOAuthCredential(ctx)
	if err != nil {
		return nil, err
	}
	return payment.WithWxpayJSAPIAppID(ctx, expectedAppID), nil
}

func requestNeedsWeChatJSAPICompatibility(req CreateOrderRequest) bool {
	if payment.GetBasePaymentType(req.PaymentType) != payment.TypeWxpay {
		return false
	}
	return req.IsWeChatBrowser || strings.TrimSpace(req.OpenID) != ""
}

func (s *PaymentService) usesOfficialWxpayVisibleMethod(ctx context.Context) bool {
	if s == nil || s.configService == nil {
		return false
	}
	inst, err := s.configService.resolveEnabledVisibleMethodInstance(ctx, payment.TypeWxpay)
	if err != nil {
		return false
	}
	if inst == nil {
		return false
	}
	return inst.ProviderKey == payment.TypeWxpay
}

func (s *PaymentService) resolveAuthoritativeReturnOrigin(ctx context.Context, sel *payment.InstanceSelection) string {
	var dbFrontendURL, dbAPIBaseURL string
	if s != nil && s.configService != nil && s.configService.settingRepo != nil {
		if vals, err := s.configService.settingRepo.GetMultiple(ctx, []string{
			SettingKeyFrontendURL,
			SettingKeyAPIBaseURL,
		}); err == nil {
			dbFrontendURL = vals[SettingKeyFrontendURL]
			dbAPIBaseURL = vals[SettingKeyAPIBaseURL]
		}
	}
	var cfgFrontendURL string
	if s != nil && s.cfg != nil {
		cfgFrontendURL = s.cfg.Server.FrontendURL
	}
	var providerReturnURL string
	if sel != nil && sel.Config != nil {
		providerReturnURL = sel.Config["returnUrl"]
	}
	for _, candidate := range []string{
		dbFrontendURL,
		cfgFrontendURL,
		dbAPIBaseURL,
		providerReturnURL,
	} {
		if origin, ok := ip.ExtractHTTPOrigin(candidate); ok {
			return origin
		}
	}
	return ""
}

// resolvePaymentOrderSubsiteID persists only the paying user's attributed subsite.
// Main-site users (user.SubsiteID == nil) visiting a subsite host must NEVER have
// their orders attached to that subsite (prevents attribution poaching, PII leaks in
// subsite order listings, and bogus refund commission clawbacks).
func resolvePaymentOrderSubsiteID(_ context.Context, user *User) *int64 {
	if user != nil && user.SubsiteID != nil && *user.SubsiteID > 0 {
		id := *user.SubsiteID
		return &id
	}
	return nil
}

func (s *PaymentService) canonicalizeOrderReturnURL(ctx context.Context, req CreateOrderRequest, user *User, sel *payment.InstanceSelection) (string, error) {
	if subsiteReturnURL, matched, err := s.tryCanonicalizeActiveSubsiteReturnURLWithSrcHost(ctx, req.ReturnURL, req.SrcHost, user); err != nil {
		return "", err
	} else if matched {
		return subsiteReturnURL, nil
	}
	authoritativeOrigin := s.resolveAuthoritativeReturnOrigin(ctx, sel)
	requestOrigin := strings.TrimSpace(req.SrcHost)
	if scheme := strings.ToLower(strings.TrimSpace(req.SrcScheme)); (scheme == "http" || scheme == "https") && requestOrigin != "" && !strings.Contains(requestOrigin, "://") {
		requestOrigin = scheme + "://" + requestOrigin
	}
	rawReturnURL := strings.TrimSpace(req.ReturnURL)
	reqTenant, hasReqTenant := SubsiteTenantFromContext(ctx)
	activeReqTenant := hasReqTenant && reqTenant != nil && reqTenant.IsActive()
	if !activeReqTenant &&
		(rawReturnURL == "" || rawReturnURL == paymentResultReturnPath) &&
		strings.TrimSpace(req.SrcHost) != "" &&
		user != nil && user.SubsiteID != nil && *user.SubsiteID > 0 && !user.IsAdmin() {
		if authOrigin, ok := ip.ExtractHTTPOrigin(authoritativeOrigin); ok {
			rawReturnURL = authOrigin + paymentResultReturnPath
		} else if reqOrigin, ok := ip.ExtractHTTPOrigin(requestOrigin); ok {
			rawReturnURL = reqOrigin + paymentResultReturnPath
		}
	}
	return CanonicalizeReturnURLWithOrigin(rawReturnURL, requestOrigin, authoritativeOrigin)
}

// tryCanonicalizeActiveSubsiteReturnURLWithSrcHost permits an HTTPS return URL pointing to
// /payment/result on a verified active subsite domain belonging to the current
// verified subsite tenant or the paying user's attributed subsite.
// When raw is empty or the relative default /payment/result:
//   - On an active subsite host (reqTenant != nil), defaults to https://<verified-subsite-domain>/payment/result.
//   - On the main host (reqTenant == nil) with a non-empty main-host srcHost, returns matched=false
//     so the caller preserves the main-site return_url origin and avoids losing localStorage session.
//   - On the main host with no srcHost (e.g. non-browser API call), falls back to the user's active subsite domain.
//
// Rejects control chars, backslashes, credentials, queries, HTTP downgrade, and
// unverified/inactive domains.
func (s *PaymentService) tryCanonicalizeActiveSubsiteReturnURLWithSrcHost(ctx context.Context, raw string, srcHost string, user *User) (string, bool, error) {
	if hasUnsafePaymentRedirectChars(raw) {
		return "", false, infraerrors.BadRequest("INVALID_RETURN_URL", "return_url contains invalid characters")
	}
	if s == nil || s.subsiteService == nil {
		return "", false, nil
	}
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == paymentResultReturnPath {
		reqTenant, hasReqTenant := SubsiteTenantFromContext(ctx)
		activeReqTenant := hasReqTenant && reqTenant != nil && reqTenant.IsActive()
		if activeReqTenant {
			userBelongsToOtherSubsite := user != nil && user.SubsiteID != nil && *user.SubsiteID > 0 && *user.SubsiteID != reqTenant.ID
			if !userBelongsToOtherSubsite {
				if normDomain, err := NormalizeSubsiteDomain(reqTenant.Domain); err == nil {
					if resolved, err := s.subsiteService.ResolveActiveTenantByDomain(ctx, normDomain); err == nil && resolved != nil && resolved.IsActive() && resolved.ID == reqTenant.ID {
						return "https://" + resolved.Domain + paymentResultReturnPath, true, nil
					}
				}
			}
		}
		// Main-host request (no active subsite tenant in context) with a main-site SrcHost:
		// keep main-site return_url origin so subsite users logged in on the main host do not
		// lose their localStorage session. Never swallow fallback when an active subsite
		// tenant is present in context.
		if !activeReqTenant && strings.TrimSpace(srcHost) != "" {
			return "", false, nil
		}
		if user != nil && user.SubsiteID != nil && *user.SubsiteID > 0 && !user.IsAdmin() {
			if tenant, ok := s.subsiteService.GetActiveTenantByID(ctx, *user.SubsiteID); ok && tenant != nil && tenant.IsActive() {
				if normDomain, err := NormalizeSubsiteDomain(tenant.Domain); err == nil {
					return "https://" + normDomain + paymentResultReturnPath, true, nil
				}
			}
		}
		return "", false, nil
	}
	parsed, err := url.Parse(raw)
	if err != nil || !parsed.IsAbs() || parsed.Host == "" || parsed.User != nil || parsed.Opaque != "" {
		return "", false, nil
	}
	if !strings.EqualFold(parsed.Scheme, "https") {
		return "", false, nil
	}
	if parsed.RawQuery != "" || parsed.ForceQuery {
		return "", false, infraerrors.BadRequest("INVALID_RETURN_URL", "return_url must not contain query parameters or credentials")
	}
	if port := parsed.Port(); port != "" && port != "443" {
		return "", false, nil
	}
	if parsed.Path != paymentResultReturnPath || parsed.EscapedPath() != paymentResultReturnPath {
		return "", false, nil
	}
	normDomain, err := NormalizeSubsiteDomain(parsed.Hostname())
	if err != nil {
		return "", false, nil
	}
	tenant, err := s.subsiteService.ResolveActiveTenantByDomain(ctx, normDomain)
	if err != nil || tenant == nil || !tenant.IsActive() {
		return "", false, nil
	}

	// Ensure the return host matches either the current verified subsite tenant OR the user's subsite.
	allowed := false
	if reqTenant, ok := SubsiteTenantFromContext(ctx); ok && reqTenant != nil && reqTenant.IsActive() && reqTenant.ID == tenant.ID {
		allowed = true
	}
	if !allowed && user != nil && user.SubsiteID != nil && *user.SubsiteID == tenant.ID {
		allowed = true
	}
	if !allowed {
		return "", false, nil
	}
	return "https://" + tenant.Domain + paymentResultReturnPath, true, nil
}

func (s *PaymentService) invokeProvider(ctx context.Context, order *PaymentOrder, req CreateOrderRequest, cfg *PaymentConfig, limitAmount float64, payAmountStr string, payAmount float64, plan *SubscriptionPlan, sel *payment.InstanceSelection, canonicalReturnURL string) (*CreateOrderResponse, error) {
	if err := validateProviderAllowedHosts(sel.ProviderKey, sel.Config); err != nil {
		slog.Error("[PaymentService] provider host blocked by allowlist", "provider", sel.ProviderKey, "instance", sel.InstanceID, "error", err)
		return nil, infraerrors.ServiceUnavailable("PAYMENT_PROVIDER_MISCONFIGURED", "provider_misconfigured").
			WithMetadata(map[string]string{"provider": sel.ProviderKey, "instance_id": sel.InstanceID})
	}
	prov, err := provider.CreateProvider(sel.ProviderKey, sel.InstanceID, sel.Config)
	if err != nil {
		slog.Error("[PaymentService] CreateProvider failed", "provider", sel.ProviderKey, "instance", sel.InstanceID, "error", err)
		// If the provider returned a structured ApplicationError (e.g. WXPAY_CONFIG_MISSING_KEY),
		// pass it through with provider context added to metadata. Otherwise wrap as PAYMENT_PROVIDER_MISCONFIGURED.
		if appErr := new(infraerrors.ApplicationError); errors.As(err, &appErr) {
			md := map[string]string{"provider": sel.ProviderKey, "instance_id": sel.InstanceID}
			for k, v := range appErr.Metadata {
				md[k] = v
			}
			return nil, appErr.WithMetadata(md)
		}
		return nil, infraerrors.ServiceUnavailable("PAYMENT_PROVIDER_MISCONFIGURED", "provider_misconfigured").
			WithMetadata(map[string]string{"provider": sel.ProviderKey, "instance_id": sel.InstanceID})
	}
	subject := s.buildPaymentSubjectForOrder(ctx, order, plan, limitAmount, cfg, sel)
	outTradeNo := order.OutTradeNo
	resumeToken := ""
	if resume := s.paymentResume(); resume != nil {
		if canonicalReturnURL != "" && resume.isSigningConfigured() {
			resumeToken, err = resume.CreateToken(ResumeTokenClaims{
				OrderID:            order.ID,
				UserID:             order.UserID,
				ProviderInstanceID: sel.InstanceID,
				ProviderKey:        sel.ProviderKey,
				PaymentType:        req.PaymentType,
				CanonicalReturnURL: canonicalReturnURL,
			})
			if err != nil {
				return nil, fmt.Errorf("create payment resume token: %w", err)
			}
		}
	}
	providerReturnURL, err := buildPaymentReturnURL(canonicalReturnURL, order.ID, outTradeNo, resumeToken)
	if err != nil {
		return nil, err
	}
	alipayMobilePrecreate := shouldUseAlipayMobilePrecreate(req, cfg, sel)
	effectiveMobile := effectiveCreateOrderIsMobile(req, cfg, sel, alipayMobilePrecreate)
	providerReq := buildProviderCreatePaymentRequest(CreateOrderRequest{
		PaymentType: req.PaymentType,
		OpenID:      req.OpenID,
		ClientIP:    req.ClientIP,
		IsMobile:    effectiveMobile,
		ReturnURL:   providerReturnURL,
	}, sel, outTradeNo, payAmountStr, subject)
	providerReq.AlipayMobilePrecreate = alipayMobilePrecreate
	// The built-in crypto channel needs the payer's per-user deposit
	// address; every other provider ignores this field.
	if sel != nil && sel.ProviderKey == payment.TypeCrypto && s.depositAddressResolver != nil {
		address, resolveErr := s.depositAddressResolver.ResolveDepositAddress(ctx, req.UserID)
		if resolveErr != nil {
			return nil, infraerrors.ServiceUnavailable(
				"CRYPTO_ADDRESS_UNAVAILABLE",
				"deposit address unavailable, please retry",
			)
		}
		providerReq.DepositAddress = address
	}
	finishProviderCall := servertiming.ObserveDependency(ctx, "payment")
	pr, err := prov.CreatePayment(ctx, providerReq)
	finishProviderCall()
	if err != nil {
		slog.Error("[PaymentService] CreatePayment failed", "provider", sel.ProviderKey, "instance", sel.InstanceID, "error", err)
		if appErr := new(infraerrors.ApplicationError); errors.As(err, &appErr) {
			return nil, appErr
		}
		return nil, classifyCreatePaymentError(req, sel.ProviderKey, err)
	}
	sanitizeCreatePaymentResponseDetails(pr)
	setClauses := make([]string, 0, 6)
	updateArgs := make([]any, 0, 7)
	addUpdateField := func(col string, val *string) {
		if val == nil {
			return
		}
		updateArgs = append(updateArgs, *val)
		setClauses = append(setClauses, fmt.Sprintf("%s = $%d", col, len(updateArgs)))
	}
	addUpdateField("payment_trade_no", psNilIfEmpty(pr.TradeNo))
	addUpdateField("pay_url", psNilIfEmpty(pr.PayURL))
	addUpdateField("qr_code", psNilIfEmpty(pr.QRCode))
	addUpdateField("provider_instance_id", psNilIfEmpty(sel.InstanceID))
	addUpdateField("provider_key", psNilIfEmpty(sel.ProviderKey))
	updateArgs = append(updateArgs, time.Now().UTC())
	setClauses = append(setClauses, fmt.Sprintf("updated_at = $%d", len(updateArgs)))
	updateArgs = append(updateArgs, order.ID)
	updateQuery := fmt.Sprintf(
		`UPDATE payment_orders SET %s WHERE id = $%d`,
		strings.Join(setClauses, ", "),
		len(updateArgs),
	)
	if _, err = s.entClient.ExecContext(ctx, updateQuery, updateArgs...); err != nil {
		return nil, fmt.Errorf("update order with payment details: %w", err)
	}
	s.writeAuditLog(ctx, order.ID, "ORDER_CREATED", fmt.Sprintf("user:%d", req.UserID), map[string]any{
		"paymentAmount":  req.Amount,
		"creditedAmount": order.Amount,
		"payAmount":      order.PayAmount,
		"paymentType":    req.PaymentType,
		"orderType":      req.OrderType,
		"paymentSource":  NormalizePaymentSource(req.PaymentSource),
	})
	resultType := pr.ResultType
	if resultType == "" {
		resultType = payment.CreatePaymentResultOrderCreated
	}
	resp := buildCreateOrderResponse(order, req, payAmount, sel, pr, resultType)
	resp.ResumeToken = resumeToken
	resp.AlipayMobilePrecreateDeepLink = providerReq.AlipayMobilePrecreate && strings.TrimSpace(pr.QRCode) != ""
	return resp, nil
}

func shouldUseAlipayMobilePrecreate(req CreateOrderRequest, cfg *PaymentConfig, sel *payment.InstanceSelection) bool {
	return cfg != nil &&
		cfg.AlipayMobilePrecreateDeepLink &&
		req.IsMobile &&
		sel != nil &&
		strings.EqualFold(strings.TrimSpace(sel.ProviderKey), payment.TypeAlipay)
}

func effectiveCreateOrderIsMobile(req CreateOrderRequest, cfg *PaymentConfig, sel *payment.InstanceSelection, alipayMobilePrecreate bool) bool {
	if !req.IsMobile {
		return false
	}
	if cfg != nil && cfg.AlipayForceQRCode && !alipayMobilePrecreate && isAlipayOrderRequest(req, sel) {
		return false
	}
	return true
}

func isAlipayOrderRequest(req CreateOrderRequest, sel *payment.InstanceSelection) bool {
	if NormalizeVisibleMethod(req.PaymentType) == payment.TypeAlipay {
		return true
	}
	return sel != nil && strings.EqualFold(strings.TrimSpace(sel.ProviderKey), payment.TypeAlipay)
}

func sanitizeCreatePaymentResponseDetails(pr *payment.CreatePaymentResponse) {
	if pr == nil {
		return
	}
	pr.TradeNo = removePostgresTextNUL(pr.TradeNo)
	pr.PayURL = sanitizeExternalHTTPURL(removePostgresTextNUL(pr.PayURL))
	pr.QRCode = removePostgresTextNUL(pr.QRCode)
}

// sanitizeExternalHTTPURL 只放行绝对 http/https 且无 userinfo、控制字符或反斜杠的外部跳转 URL，
// 防止第三方支付网关/上游站点返回 javascript:、data:、自定义协议或钓鱼 userinfo 链接。
func sanitizeExternalHTTPURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	for i := 0; i < len(trimmed); i++ {
		ch := trimmed[i]
		if ch < 0x20 || ch == 0x7f || ch == '\\' {
			return ""
		}
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return ""
	}
	if !strings.EqualFold(parsed.Scheme, "https") && !strings.EqualFold(parsed.Scheme, "http") {
		return ""
	}
	if parsed.Host == "" || parsed.User != nil {
		return ""
	}
	return trimmed
}

func removePostgresTextNUL(value string) string {
	if !strings.ContainsRune(value, 0) {
		return value
	}
	return strings.ReplaceAll(value, "\x00", "")
}

func buildProviderCreatePaymentRequest(req CreateOrderRequest, sel *payment.InstanceSelection, orderID, amount, subject string) payment.CreatePaymentRequest {
	return payment.CreatePaymentRequest{
		OrderID:            orderID,
		Amount:             amount,
		PaymentType:        req.PaymentType,
		Subject:            subject,
		ReturnURL:          req.ReturnURL,
		OpenID:             strings.TrimSpace(req.OpenID),
		ClientIP:           req.ClientIP,
		IsMobile:           req.IsMobile,
		InstanceSubMethods: selectedInstanceSupportedTypes(sel),
	}
}

func selectedInstanceSupportedTypes(sel *payment.InstanceSelection) string {
	if sel == nil {
		return ""
	}
	return sel.SupportedTypes
}

func (s *PaymentService) buildPaymentSubject(plan *SubscriptionPlan, limitAmount float64, cfg *PaymentConfig, sel *payment.InstanceSelection) string {
	return s.buildPaymentSubjectForOrder(context.Background(), nil, plan, limitAmount, cfg, sel)
}

func (s *PaymentService) resolveActiveSubsiteTenantForPayment(ctx context.Context, order *PaymentOrder) *SubsiteTenant {
	if order != nil && order.SubsiteID != nil && *order.SubsiteID > 0 {
		if s != nil && s.subsiteService != nil {
			if tenant, ok := s.subsiteService.GetActiveTenantByID(ctx, *order.SubsiteID); ok && tenant != nil && tenant.IsActive() {
				return tenant
			}
		}
		if reqTenant, ok := SubsiteTenantFromContext(ctx); ok && reqTenant != nil && reqTenant.IsActive() && reqTenant.ID == *order.SubsiteID {
			return reqTenant
		}
	}
	if reqTenant, ok := SubsiteTenantFromContext(ctx); ok && reqTenant != nil && reqTenant.IsActive() {
		return reqTenant
	}
	return nil
}

func (s *PaymentService) buildPaymentSubjectForOrder(ctx context.Context, order *PaymentOrder, plan *SubscriptionPlan, limitAmount float64, cfg *PaymentConfig, sel *payment.InstanceSelection) string {
	subsiteTenant := s.resolveActiveSubsiteTenantForPayment(ctx, order)
	if subsiteTenant != nil {
		brand := subsiteTenant.DisplayName()
		if brand == "" {
			brand = "AI API Gateway"
		}
		if plan != nil {
			productName := strings.TrimSpace(plan.ProductName)
			if productName == "" {
				productName = brand + " Subscription " + plan.Name
			}
			// Never prepend/append main-site ProductNamePrefix/Suffix onto subsite orders.
			return productName
		}
		currency := payment.DefaultPaymentCurrency
		if sel != nil {
			currency = paymentProviderConfigCurrency(sel.ProviderKey, sel.Config)
		}
		amountStr := payment.FormatAmountForCurrency(limitAmount, currency)
		return brand + " " + amountStr + " " + currency
	}

	if plan != nil {
		productName := plan.ProductName
		if productName == "" {
			productName = "AI API Gateway Subscription " + plan.Name
		}
		return applyPaymentProductNameAffix(productName, cfg)
	}
	currency := payment.DefaultPaymentCurrency
	if sel != nil {
		currency = paymentProviderConfigCurrency(sel.ProviderKey, sel.Config)
	}
	amountStr := payment.FormatAmountForCurrency(limitAmount, currency)
	if hasPaymentProductNameAffix(cfg) {
		return applyPaymentProductNameAffix(amountStr, cfg)
	}
	return "AI API Gateway " + amountStr + " " + currency
}

func hasPaymentProductNameAffix(cfg *PaymentConfig) bool {
	if cfg == nil {
		return false
	}
	pf := strings.TrimSpace(cfg.ProductNamePrefix)
	sf := strings.TrimSpace(cfg.ProductNameSuffix)
	return pf != "" || sf != ""
}

func applyPaymentProductNameAffix(productName string, cfg *PaymentConfig) string {
	if !hasPaymentProductNameAffix(cfg) {
		return productName
	}
	pf := strings.TrimSpace(cfg.ProductNamePrefix)
	sf := strings.TrimSpace(cfg.ProductNameSuffix)
	return strings.TrimSpace(pf + " " + productName + " " + sf)
}

func (s *PaymentService) maybeBuildWeChatOAuthRequiredResponse(ctx context.Context, req CreateOrderRequest, amount, payAmount, feeRate float64) (*CreateOrderResponse, error) {
	return s.maybeBuildWeChatOAuthRequiredResponseForSelection(ctx, req, amount, payAmount, feeRate, nil)
}

func isSubsiteWeChatPaymentBypass(ctx context.Context, user *User) bool {
	if tenant, ok := SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		return true
	}
	return user != nil && user.SubsiteID != nil && *user.SubsiteID > 0
}

func (s *PaymentService) maybeBuildWeChatOAuthRequiredResponseForSelection(ctx context.Context, req CreateOrderRequest, amount, payAmount, feeRate float64, sel *payment.InstanceSelection) (*CreateOrderResponse, error) {
	// Zero-trace white-label isolation: never trigger main-site WeChat payment OAuth
	// redirect on active subsites; fall back to non-OAuth QR/native checkout.
	if tenant, ok := SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		return nil, nil
	}
	if sel != nil && sel.ProviderKey != "" && sel.ProviderKey != payment.TypeWxpay {
		return nil, nil
	}
	if strings.TrimSpace(req.OpenID) != "" || !req.IsWeChatBrowser || payment.GetBasePaymentType(req.PaymentType) != payment.TypeWxpay {
		return nil, nil
	}
	return s.buildWeChatOAuthRequiredResponse(ctx, req, amount, payAmount, feeRate)
}

func (s *PaymentService) buildWeChatOAuthRequiredResponse(ctx context.Context, req CreateOrderRequest, amount, payAmount, feeRate float64) (*CreateOrderResponse, error) {
	appID, _, err := s.getWeChatPaymentOAuthCredential(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.paymentResume().ensureSigningKey(); err != nil {
		return nil, err
	}

	authorizeURL, err := buildWeChatPaymentOAuthStartURL(req, "snsapi_base")
	if err != nil {
		return nil, err
	}

	return &CreateOrderResponse{
		Amount:      amount,
		PayAmount:   payAmount,
		FeeRate:     feeRate,
		ResultType:  payment.CreatePaymentResultOAuthRequired,
		PaymentType: req.PaymentType,
		OAuth: &payment.WechatOAuthInfo{
			AuthorizeURL: authorizeURL,
			AppID:        appID,
			Scope:        "snsapi_base",
			RedirectURL:  "/auth/wechat/payment/callback",
		},
	}, nil
}

func (s *PaymentService) validateSelectedCreateOrderInstance(ctx context.Context, req CreateOrderRequest, sel *payment.InstanceSelection) error {
	if !requiresWeChatJSAPICompatibleSelection(req, sel) {
		return nil
	}
	expectedAppID, _, err := s.getWeChatPaymentOAuthCredential(ctx)
	if err != nil {
		return err
	}
	selectedAppID := provider.ResolveWxpayJSAPIAppID(sel.Config)
	if selectedAppID == "" || selectedAppID != expectedAppID {
		return infraerrors.TooManyRequests("NO_AVAILABLE_INSTANCE", "selected payment instance is not compatible with the current WeChat OAuth app")
	}
	return nil
}

func calculateCreateOrderPayAmount(limitAmount, feeRate float64, currency string) (string, float64, error) {
	if err := validateCreateOrderAmountCurrency(limitAmount, currency); err != nil {
		return "", 0, err
	}
	payAmountStr := payment.CalculatePayAmountForCurrency(limitAmount, feeRate, currency)
	if _, err := payment.AmountToMinorUnit(payAmountStr, currency); err != nil {
		return "", 0, infraerrors.BadRequest("INVALID_AMOUNT", err.Error()).
			WithMetadata(map[string]string{"currency": currency})
	}
	payAmount, err := strconv.ParseFloat(payAmountStr, 64)
	if err != nil {
		return "", 0, infraerrors.BadRequest("INVALID_AMOUNT", "invalid payment amount").
			WithMetadata(map[string]string{"currency": currency})
	}
	return payAmountStr, payAmount, nil
}

func calculateCreateOrderPayAmountForOrderType(limitAmount, feeRate float64, currency, orderType, planCurrency string, usdToCnyRate float64) (string, float64, error) {
	paymentAmount := limitAmount
	if orderType == payment.OrderTypeSubscription {
		var err error
		paymentAmount, err = calculateSubscriptionGatewayBaseAmount(limitAmount, planCurrency, usdToCnyRate, currency)
		if err != nil {
			return "", 0, err
		}
	}
	return calculateCreateOrderPayAmount(paymentAmount, feeRate, currency)
}

// calculateSubscriptionGatewayBaseAmount 校验订阅套餐币种与支付网关币种一致性并计算网关扣款基数。
// 仅允许同币种直付，或显式配置的 USD -> CNY 汇率换算（rate > 0）；
// 其余任何跨币种组合一律返回 400 UNSUPPORTED_PAYMENT_CURRENCY，严禁按面值直收 JPY/KRW/HKD 等低面值币种。
func calculateSubscriptionGatewayBaseAmount(amount float64, planCurrency string, usdToCnyRate float64, gatewayCurrency string) (float64, error) {
	normGatewayCurrency, err := payment.NormalizePaymentCurrency(gatewayCurrency)
	if err != nil {
		return 0, infraerrors.BadRequest("UNSUPPORTED_PAYMENT_CURRENCY", "unsupported payment currency for subscription plan").
			WithMetadata(map[string]string{"payment_currency": strings.TrimSpace(gatewayCurrency)})
	}
	rate := normalizeSubscriptionUSDToCNYRate(usdToCnyRate)

	effectivePlanCurrency := strings.TrimSpace(planCurrency)
	if effectivePlanCurrency == "" {
		// 兼容未显式填写 currency 字段的存量套餐：开启订阅汇率时按 USD 计价，否则按默认币种 CNY 计价。
		if rate > 0 {
			effectivePlanCurrency = "USD"
		} else {
			effectivePlanCurrency = payment.DefaultPaymentCurrency
		}
	} else {
		effectivePlanCurrency, err = payment.NormalizePaymentCurrency(effectivePlanCurrency)
		if err != nil {
			return 0, infraerrors.BadRequest("UNSUPPORTED_PAYMENT_CURRENCY", "subscription plan has invalid currency").
				WithMetadata(map[string]string{
					"plan_currency":    strings.TrimSpace(planCurrency),
					"payment_currency": normGatewayCurrency,
				})
		}
	}

	if effectivePlanCurrency == normGatewayCurrency {
		return amount, nil
	}
	if effectivePlanCurrency == "USD" && normGatewayCurrency == payment.DefaultPaymentCurrency && rate > 0 {
		return decimal.NewFromFloat(amount).
			Mul(decimal.NewFromFloat(rate)).
			Round(int32(payment.CurrencyMaxFractionDigits(normGatewayCurrency))).
			InexactFloat64(), nil
	}
	return 0, infraerrors.BadRequest(
		"UNSUPPORTED_PAYMENT_CURRENCY",
		fmt.Sprintf("subscription plan currency %s does not match payment currency %s", effectivePlanCurrency, normGatewayCurrency),
	).WithMetadata(map[string]string{
		"plan_currency":    effectivePlanCurrency,
		"payment_currency": normGatewayCurrency,
	})
}

func validateCreateOrderAmountCurrency(amount float64, currency string) error {
	amountStr := strconv.FormatFloat(amount, 'f', -1, 64)
	if _, err := payment.AmountToMinorUnit(amountStr, currency); err != nil {
		return infraerrors.BadRequest("INVALID_AMOUNT", err.Error()).
			WithMetadata(map[string]string{"currency": currency})
	}
	return nil
}

func validateSelectedCreateOrderAmountCurrency(payAmount string, sel *payment.InstanceSelection) error {
	if sel == nil {
		return nil
	}
	currency := paymentProviderConfigCurrency(sel.ProviderKey, sel.Config)
	if _, err := payment.AmountToMinorUnit(payAmount, currency); err != nil {
		return infraerrors.BadRequest("INVALID_AMOUNT", err.Error()).
			WithMetadata(map[string]string{"currency": currency})
	}
	return nil
}

func requiresWeChatJSAPICompatibleSelection(req CreateOrderRequest, sel *payment.InstanceSelection) bool {
	if sel == nil || sel.ProviderKey != payment.TypeWxpay || payment.GetBasePaymentType(req.PaymentType) != payment.TypeWxpay {
		return false
	}
	return req.IsWeChatBrowser || strings.TrimSpace(req.OpenID) != ""
}

func (s *PaymentService) getWeChatPaymentOAuthCredential(ctx context.Context) (string, string, error) {
	if s == nil || s.configService == nil || s.configService.settingRepo == nil {
		return "", "", infraerrors.ServiceUnavailable(
			"WECHAT_PAYMENT_MP_NOT_CONFIGURED",
			"wechat in-app payment requires a complete WeChat MP OAuth credential",
		)
	}
	cfg, err := (&SettingService{settingRepo: s.configService.settingRepo}).GetPlatformWeChatConnectOAuthConfig(ctx)
	appID := strings.TrimSpace(cfg.AppIDForMode("mp"))
	appSecret := strings.TrimSpace(cfg.AppSecretForMode("mp"))
	if err != nil || !cfg.SupportsMode("mp") || appID == "" || appSecret == "" {
		return "", "", infraerrors.ServiceUnavailable(
			"WECHAT_PAYMENT_MP_NOT_CONFIGURED",
			"wechat in-app payment requires a complete WeChat MP OAuth credential",
		)
	}
	return appID, appSecret, nil
}

func classifyCreatePaymentError(req CreateOrderRequest, providerKey string, err error) error {
	if err == nil {
		return nil
	}
	if providerKey == payment.TypeWxpay &&
		payment.GetBasePaymentType(req.PaymentType) == payment.TypeWxpay &&
		strings.Contains(err.Error(), "wxpay h5 payments are not authorized for this merchant") {
		return infraerrors.ServiceUnavailable(
			"WECHAT_H5_NOT_AUTHORIZED",
			"wechat h5 payment is not available for this merchant",
		).WithMetadata(map[string]string{
			"action": "open_in_wechat_or_scan_qr",
		})
	}
	return infraerrors.ServiceUnavailable("PAYMENT_GATEWAY_ERROR", "payment gateway temporarily unavailable")
}

func buildCreateOrderResponse(order *PaymentOrder, req CreateOrderRequest, payAmount float64, sel *payment.InstanceSelection, pr *payment.CreatePaymentResponse, resultType payment.CreatePaymentResultType) *CreateOrderResponse {
	return &CreateOrderResponse{
		OrderID:      order.ID,
		Amount:       order.Amount,
		PayAmount:    payAmount,
		FeeRate:      order.FeeRate,
		Status:       OrderStatusPending,
		ResultType:   resultType,
		PaymentType:  req.PaymentType,
		OutTradeNo:   order.OutTradeNo,
		PayURL:       pr.PayURL,
		QRCode:       pr.QRCode,
		ClientSecret: pr.ClientSecret,
		IntentID:     pr.IntentID,
		Currency:     pr.Currency,
		CountryCode:  pr.CountryCode,
		PaymentEnv:   pr.PaymentEnv,
		OAuth:        pr.OAuth,
		JSAPI:        pr.JSAPI,
		JSAPIPayload: pr.JSAPI,
		ExpiresAt:    order.ExpiresAt,
		PaymentMode:  sel.PaymentMode,
	}
}

func buildWeChatPaymentOAuthStartURL(req CreateOrderRequest, scope string) (string, error) {
	u, err := url.Parse("/api/v1/auth/oauth/wechat/payment/start")
	if err != nil {
		return "", fmt.Errorf("build wechat payment oauth start url: %w", err)
	}
	q := u.Query()
	q.Set("payment_type", strings.TrimSpace(req.PaymentType))
	if req.Amount > 0 {
		q.Set("amount", strconv.FormatFloat(req.Amount, 'f', -1, 64))
	}
	if orderType := strings.TrimSpace(req.OrderType); orderType != "" {
		q.Set("order_type", orderType)
	}
	if req.PlanID > 0 {
		q.Set("plan_id", strconv.FormatInt(req.PlanID, 10))
	}
	if scope = strings.TrimSpace(scope); scope != "" {
		q.Set("scope", scope)
	}
	if redirectTo := paymentRedirectPathFromURL(req.SrcURL); redirectTo != "" {
		q.Set("redirect", redirectTo)
	}
	u.RawQuery = q.Encode()
	return u.String(), nil
}

func hasUnsafePaymentRedirectChars(value string) bool {
	for i := 0; i < len(value); i++ {
		ch := value[i]
		if ch < 0x20 || ch == 0x7f || ch == '\\' {
			return true
		}
	}
	return false
}

func paymentRedirectPathFromURL(rawURL string) string {
	rawURL = strings.TrimSpace(rawURL)
	if rawURL == "" || hasUnsafePaymentRedirectChars(rawURL) {
		return "/purchase"
	}
	if strings.HasPrefix(rawURL, "/") {
		if strings.HasPrefix(rawURL, "//") || strings.Contains(rawURL, "://") {
			return "/purchase"
		}
		return normalizePaymentRedirectPath(rawURL)
	}
	u, err := url.Parse(rawURL)
	if err != nil {
		return "/purchase"
	}
	path := strings.TrimSpace(u.EscapedPath())
	if path == "" {
		path = strings.TrimSpace(u.Path)
	}
	if path == "" || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") ||
		strings.Contains(path, "://") || hasUnsafePaymentRedirectChars(path) || hasUnsafePaymentRedirectChars(u.RawQuery) {
		return "/purchase"
	}
	if strings.TrimSpace(u.RawQuery) != "" {
		path += "?" + u.RawQuery
	}
	return normalizePaymentRedirectPath(path)
}

func normalizePaymentRedirectPath(path string) string {
	path = strings.TrimSpace(path)
	if path == "" || !strings.HasPrefix(path, "/") || strings.HasPrefix(path, "//") ||
		strings.Contains(path, "://") || hasUnsafePaymentRedirectChars(path) {
		return "/purchase"
	}
	if path == "/payment" {
		return "/purchase"
	}
	if strings.HasPrefix(path, "/payment?") {
		return "/purchase" + strings.TrimPrefix(path, "/payment")
	}
	return path
}

// --- Order Queries ---

func (s *PaymentService) GetOrder(ctx context.Context, orderID, userID int64) (*PaymentOrder, error) {
	o, err := GetPaymentOrderByID(ctx, s.entClient, orderID)
	if err != nil {
		return nil, infraerrors.NotFound("NOT_FOUND", "order not found")
	}
	if o.UserID != userID {
		return nil, infraerrors.Forbidden("FORBIDDEN", "no permission for this order")
	}
	return o, nil
}

func (s *PaymentService) GetOrderByID(ctx context.Context, orderID int64) (*PaymentOrder, error) {
	o, err := GetPaymentOrderByID(ctx, s.entClient, orderID)
	if err != nil {
		return nil, infraerrors.NotFound("NOT_FOUND", "order not found")
	}
	return o, nil
}

const paymentOrderBoundedCountCap = 10001

func paymentOrderBoundedCountLimit(offset, pageSize int) int {
	if offset < 0 {
		offset = 0
	}
	if pageSize < 0 {
		pageSize = 0
	}
	needed := offset + pageSize + 1
	if needed < paymentOrderBoundedCountCap {
		return paymentOrderBoundedCountCap
	}
	return needed
}

func buildPaymentOrderListWhere(userID int64, p OrderListParams, includeAdminFilters bool) (string, []any) {
	whereParts := make([]string, 0, 7)
	args := make([]any, 0, 7)
	if userID > 0 {
		args = append(args, userID)
		whereParts = append(whereParts, fmt.Sprintf("user_id = $%d", len(args)))
	}
	if p.Status != "" {
		args = append(args, p.Status)
		whereParts = append(whereParts, fmt.Sprintf("status = $%d", len(args)))
	}
	if p.OrderType != "" {
		args = append(args, p.OrderType)
		whereParts = append(whereParts, fmt.Sprintf("order_type = $%d", len(args)))
	}
	if p.PaymentType != "" {
		args = append(args, p.PaymentType)
		whereParts = append(whereParts, fmt.Sprintf("payment_type = $%d", len(args)))
	}
	if includeAdminFilters {
		if p.Keyword != "" {
			args = append(args, "%"+escapePaymentLikePattern(p.Keyword)+"%")
			idx := len(args)
			whereParts = append(whereParts, fmt.Sprintf(
				`(LOWER(out_trade_no) LIKE LOWER($%d) ESCAPE '\' OR LOWER(user_email) LIKE LOWER($%d) ESCAPE '\' OR LOWER(user_name) LIKE LOWER($%d) ESCAPE '\')`,
				idx, idx, idx,
			))
		}
		if p.StartTime != nil {
			args = append(args, p.StartTime.UTC())
			whereParts = append(whereParts, fmt.Sprintf("created_at >= $%d", len(args)))
		}
		if p.EndTime != nil {
			args = append(args, p.EndTime.UTC())
			whereParts = append(whereParts, fmt.Sprintf("created_at < $%d", len(args)))
		}
	}
	return strings.Join(whereParts, " AND "), args
}

func paymentOrderBoundedCountQuery(whereSQL string, baseArgs []any, countCap int) (string, []any) {
	args := make([]any, 0, len(baseArgs)+1)
	args = append(args, baseArgs...)
	args = append(args, countCap)
	var sub string
	if strings.TrimSpace(whereSQL) == "" {
		sub = fmt.Sprintf(`SELECT 1 FROM payment_orders LIMIT $%d`, len(args))
	} else {
		sub = fmt.Sprintf(`SELECT 1 FROM payment_orders WHERE %s LIMIT $%d`, whereSQL, len(args))
	}
	return `SELECT COUNT(*) FROM (` + sub + `) AS _c`, args
}

func (s *PaymentService) boundedPaymentOrderCount(ctx context.Context, whereSQL string, baseArgs []any, countCap int) (int, error) {
	query, args := paymentOrderBoundedCountQuery(whereSQL, baseArgs, countCap)
	return paymentQueryCount(ctx, s.entClient, query, args...)
}

func (s *PaymentService) listPaymentOrdersByWhere(ctx context.Context, whereSQL string, baseArgs []any, limit, offset int) ([]*PaymentOrder, error) {
	args := make([]any, 0, len(baseArgs)+2)
	args = append(args, baseArgs...)
	args = append(args, limit, offset)
	var query string
	if strings.TrimSpace(whereSQL) == "" {
		query = fmt.Sprintf(
			`SELECT %s FROM payment_orders ORDER BY created_at DESC, id DESC LIMIT $%d OFFSET $%d`,
			paymentOrderColumns, len(baseArgs)+1, len(baseArgs)+2,
		)
	} else {
		query = fmt.Sprintf(
			`SELECT %s FROM payment_orders WHERE %s ORDER BY created_at DESC, id DESC LIMIT $%d OFFSET $%d`,
			paymentOrderColumns, whereSQL, len(baseArgs)+1, len(baseArgs)+2,
		)
	}
	return queryPaymentOrderRows(ctx, s.entClient, query, args...)
}

func (s *PaymentService) GetUserOrders(ctx context.Context, userID int64, p OrderListParams) ([]*PaymentOrder, int, error) {
	if s == nil || s.entClient == nil {
		return nil, 0, errors.New("payment service is not initialized")
	}
	whereSQL, baseArgs := buildPaymentOrderListWhere(userID, p, false)
	if userID <= 0 {
		// Preserve exact user_id = $1 filter even if caller passes 0.
		baseArgs = append([]any{userID}, baseArgs...)
		whereParts := []string{"user_id = $1"}
		if p.Status != "" {
			whereParts = append(whereParts, fmt.Sprintf("status = $%d", len(whereParts)+1))
		}
		if p.OrderType != "" {
			whereParts = append(whereParts, fmt.Sprintf("order_type = $%d", len(whereParts)+1))
		}
		if p.PaymentType != "" {
			whereParts = append(whereParts, fmt.Sprintf("payment_type = $%d", len(whereParts)+1))
		}
		whereSQL = strings.Join(whereParts, " AND ")
	}
	ps, pg := applyPagination(p.PageSize, p.Page)
	offset := (pg - 1) * ps
	countCap := paymentOrderBoundedCountLimit(offset, ps)
	if !canParallelizePaymentClient(ctx, s.entClient) {
		total, err := s.boundedPaymentOrderCount(ctx, whereSQL, baseArgs, countCap)
		if err != nil {
			return nil, 0, fmt.Errorf("count user orders: %w", err)
		}
		orders, err := s.listPaymentOrdersByWhere(ctx, whereSQL, baseArgs, ps, offset)
		if err != nil {
			return nil, 0, fmt.Errorf("query user orders: %w", err)
		}
		return orders, total, nil
	}
	var (
		total  int
		orders []*PaymentOrder
	)
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		var err error
		total, err = s.boundedPaymentOrderCount(gctx, whereSQL, baseArgs, countCap)
		if err != nil {
			return fmt.Errorf("count user orders: %w", err)
		}
		return nil
	})
	g.Go(func() error {
		var err error
		orders, err = s.listPaymentOrdersByWhere(gctx, whereSQL, baseArgs, ps, offset)
		if err != nil {
			return fmt.Errorf("query user orders: %w", err)
		}
		return nil
	})
	if err := g.Wait(); err != nil {
		return nil, 0, err
	}
	return orders, total, nil
}

// AdminListOrders returns a paginated list of orders. If userID > 0, filters by user.
func (s *PaymentService) AdminListOrders(ctx context.Context, userID int64, p OrderListParams) ([]*PaymentOrder, int, error) {
	if s == nil || s.entClient == nil {
		return nil, 0, errors.New("payment service is not initialized")
	}
	whereSQL, baseArgs := buildPaymentOrderListWhere(userID, p, true)
	ps, pg := applyPagination(p.PageSize, p.Page)
	offset := (pg - 1) * ps
	countCap := paymentOrderBoundedCountLimit(offset, ps)
	if !canParallelizePaymentClient(ctx, s.entClient) {
		total, err := s.boundedPaymentOrderCount(ctx, whereSQL, baseArgs, countCap)
		if err != nil {
			return nil, 0, fmt.Errorf("count admin orders: %w", err)
		}
		orders, err := s.listPaymentOrdersByWhere(ctx, whereSQL, baseArgs, ps, offset)
		if err != nil {
			return nil, 0, fmt.Errorf("query admin orders: %w", err)
		}
		return orders, total, nil
	}
	var (
		total  int
		orders []*PaymentOrder
	)
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		var err error
		total, err = s.boundedPaymentOrderCount(gctx, whereSQL, baseArgs, countCap)
		if err != nil {
			return fmt.Errorf("count admin orders: %w", err)
		}
		return nil
	})
	g.Go(func() error {
		var err error
		orders, err = s.listPaymentOrdersByWhere(gctx, whereSQL, baseArgs, ps, offset)
		if err != nil {
			return fmt.Errorf("query admin orders: %w", err)
		}
		return nil
	})
	if err := g.Wait(); err != nil {
		return nil, 0, err
	}
	return orders, total, nil
}
