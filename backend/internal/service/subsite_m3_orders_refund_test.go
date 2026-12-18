//go:build unit

package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
	"math"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

type m3ClawbackRecord struct {
	Channel         string
	UserID          int64
	ZeroOut         bool
	RequestedAmount decimal.Decimal
	Amount          decimal.Decimal
	DebtOffset      decimal.Decimal
	OwnerRefunded   decimal.Decimal
	Reason          string
}

type m3OrdersSubsiteRepo struct {
	SubsiteRepository
	mu               sync.Mutex
	entClient        *dbent.Client
	subsites         map[int64]*Subsite
	auditLogs        []SubsiteAuditLog
	spreadReversed   decimal.Decimal
	spreadPool       decimal.Decimal
	unsettledByUser  map[int64]decimal.Decimal
	bonusByUser      map[int64]decimal.Decimal
	transferByUser   map[int64]decimal.Decimal
	redeemByUser     map[int64]decimal.Decimal
	ownerDebtBalance decimal.Decimal
	clawbacks        map[string]m3ClawbackRecord
	seenRefIDs       map[string]struct{}
	reversalRatios   []float64
	reversalAmounts  []float64
}

func newM3OrdersSubsiteRepo(entClient *dbent.Client) *m3OrdersSubsiteRepo {
	return &m3OrdersSubsiteRepo{
		entClient:       entClient,
		subsites:        make(map[int64]*Subsite),
		unsettledByUser: make(map[int64]decimal.Decimal),
		bonusByUser:     make(map[int64]decimal.Decimal),
		transferByUser:  make(map[int64]decimal.Decimal),
		redeemByUser:    make(map[int64]decimal.Decimal),
		clawbacks:       make(map[string]m3ClawbackRecord),
		seenRefIDs:      make(map[string]struct{}),
	}
}

func (r *m3OrdersSubsiteRepo) GetSubsiteByID(_ context.Context, id int64) (*Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.subsites[id]; ok {
		cp := *s
		return &cp, nil
	}
	return nil, ErrSubsiteNotFound
}

func (r *m3OrdersSubsiteRepo) GetSubsiteByOwnerUserID(_ context.Context, ownerUserID int64) (*Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.subsites {
		if s.OwnerUserID == ownerUserID {
			cp := *s
			return &cp, nil
		}
	}
	return nil, ErrSubsiteNotFound
}

func (r *m3OrdersSubsiteRepo) CreateAuditLog(_ context.Context, log *SubsiteAuditLog) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if log != nil {
		cp := *log
		cp.ID = int64(len(r.auditLogs) + 1)
		r.auditLogs = append(r.auditLogs, cp)
	}
	return nil
}

func (r *m3OrdersSubsiteRepo) GetSubsiteUserUnsettledPersonalSettlements(_ context.Context, _, userID int64) (float64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	v, _ := r.unsettledByUser[userID].Float64()
	return v, nil
}

func (r *m3OrdersSubsiteRepo) ListSubsitePaymentOrders(_ context.Context, _ int64, filter SubsiteOrderFilter) ([]SubsitePaymentOrderSummary, *pagination.PaginationResult, error) {
	return nil, &pagination.PaginationResult{Total: 0, Page: filter.Page, PageSize: filter.Limit()}, nil
}

func (r *m3OrdersSubsiteRepo) GetSubsitePaymentOrderByID(ctx context.Context, subsiteID, ownerUserID, orderID int64) (*SubsitePaymentOrderSummary, error) {
	if subsiteID <= 0 || ownerUserID <= 0 || orderID <= 0 || r.entClient == nil {
		return nil, ErrSubsiteOrderNotFound
	}
	o, err := GetPaymentOrderByID(ctx, r.entClient, orderID)
	if err != nil {
		return nil, ErrSubsiteOrderNotFound
	}
	u, err := GetUserByIDSQL(ctx, r.entClient, o.UserID)
	if err != nil {
		return nil, ErrSubsiteOrderNotFound
	}
	if o.SubsiteID == nil || *o.SubsiteID != subsiteID || u.SubsiteID == nil || *u.SubsiteID != subsiteID || u.Role == RoleAdmin || o.UserID == ownerUserID {
		return nil, ErrSubsiteOrderNotFound
	}
	logs, _ := testListPaymentAuditLogs(ctx, r.entClient, orderID)
	meta := BuildOrderRefundMetaFromAuditLogs(o, logs)
	bal := u.Balance
	r.mu.Lock()
	rev, _ := r.spreadReversed.Float64()
	r.mu.Unlock()
	return &SubsitePaymentOrderSummary{
		ID:                        o.ID,
		SubsiteID:                 o.SubsiteID,
		UserID:                    o.UserID,
		UserEmail:                 o.UserEmail,
		UserName:                  o.UserName,
		OutTradeNo:                o.OutTradeNo,
		OrderType:                 o.OrderType,
		PaymentType:               o.PaymentType,
		Currency:                  PaymentOrderCurrency(o),
		Amount:                    o.Amount,
		PayAmount:                 o.PayAmount,
		FeeRate:                   o.FeeRate,
		Status:                    o.Status,
		RefundAmount:              o.RefundAmount,
		SettledRefundAmount:       meta.SettledRefundAmount,
		RefundDecision:            meta.RefundDecision,
		RefundRejectedAt:          meta.RefundRejectedAt,
		RefundRejectReason:        meta.RefundRejectReason,
		ActiveRequestAuditID:      meta.ActiveRequestAuditID,
		RefundReason:              o.RefundReason,
		RefundAt:                  o.RefundAt,
		ForceRefund:               o.ForceRefund,
		RefundRequestedAt:         o.RefundRequestedAt,
		RefundRequestReason:       o.RefundRequestReason,
		RefundRequestedBy:         o.RefundRequestedBy,
		PlanID:                    o.PlanID,
		SubscriptionGroupID:       o.SubscriptionGroupID,
		SubscriptionDays:          o.SubscriptionDays,
		ExpiresAt:                 o.ExpiresAt,
		PaidAt:                    o.PaidAt,
		CompletedAt:               o.CompletedAt,
		FailedAt:                  o.FailedAt,
		FailedReason:              o.FailedReason,
		CreatedAt:                 o.CreatedAt,
		SubsiteCommissionReversed: rev,
		UserBalance:               &bal,
		UserRole:                  u.Role,
	}, nil
}

func (r *m3OrdersSubsiteRepo) ReverseCommissionForUserOrderByCumulativeRatioAtomic(
	_ context.Context,
	_, _, _ int64,
	cumulativeRatio, refundCap decimal.Decimal,
	_ time.Time,
	refID, _ string,
) (decimal.Decimal, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.seenRefIDs[refID]; exists {
		return decimal.Zero, nil
	}
	r.seenRefIDs[refID] = struct{}{}
	ratioF, _ := cumulativeRatio.Float64()
	r.reversalRatios = append(r.reversalRatios, ratioF)
	target := r.spreadPool.Mul(cumulativeRatio).Truncate(8)
	delta := target.Sub(r.spreadReversed).Truncate(8)
	if delta.GreaterThan(refundCap) {
		delta = refundCap
	}
	if delta.LessThanOrEqual(decimal.Zero) {
		return decimal.Zero, nil
	}
	r.spreadReversed = r.spreadReversed.Add(delta).Truncate(8)
	deltaF, _ := delta.Float64()
	r.reversalAmounts = append(r.reversalAmounts, deltaF)
	return delta, nil
}

func (r *m3OrdersSubsiteRepo) ReverseTeamInjectedCommissionForUserOrderAtomic(
	_ context.Context,
	_, _, _ int64,
	_, _ decimal.Decimal,
	_ time.Time,
	_, _ string,
	_ bool,
) (decimal.Decimal, error) {
	return decimal.Zero, nil
}

func (r *m3OrdersSubsiteRepo) ownerNetFundedLocked(userID int64) decimal.Decimal {
	prior := decimal.Zero
	for _, rec := range r.clawbacks {
		if rec.Channel == "balance" && rec.UserID == userID {
			prior = prior.Add(rec.Amount)
		}
	}
	net := r.transferByUser[userID].Add(r.redeemByUser[userID]).Sub(prior).Truncate(8)
	if net.IsNegative() {
		return decimal.Zero
	}
	return net
}

func (r *m3OrdersSubsiteRepo) GetSubsiteUserClawbackPreview(ctx context.Context, subsiteID, ownerUserID, userID int64) (*SubsiteUserClawbackPreview, error) {
	u, err := GetUserByIDSQL(ctx, r.entClient, userID)
	if err != nil || u.SubsiteID == nil || *u.SubsiteID != subsiteID || u.Role == RoleAdmin || u.ID == ownerUserID {
		return nil, ErrSubsiteUserNotMember
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	bonus := r.bonusByUser[userID].Truncate(8)
	userBal := decimal.NewFromFloat(u.Balance).Truncate(8)
	unsettled := r.unsettledByUser[userID].Truncate(8)
	avail := userBal.Sub(unsettled).Truncate(8)
	if avail.IsNegative() {
		avail = decimal.Zero
	}
	netFunded := r.ownerNetFundedLocked(userID)
	maxCB := avail
	if netFunded.LessThan(maxCB) {
		maxCB = netFunded
	}
	bonusF, _ := bonus.Float64()
	userBalF, _ := userBal.Float64()
	unsettledF, _ := unsettled.Float64()
	availF, _ := avail.Float64()
	netF, _ := netFunded.Float64()
	maxF, _ := maxCB.Float64()
	debtF, _ := r.ownerDebtBalance.Truncate(8).Float64()
	return &SubsiteUserClawbackPreview{
		UserID:             u.ID,
		UserEmail:          u.Email,
		Username:           u.Username,
		BonusBalance:       bonusF,
		UserBalance:        userBalF,
		UnsettledBalance:   unsettledF,
		AvailableBalance:   availF,
		OwnerNetFunded:     netF,
		MaxBalanceClawback: maxF,
		OwnerDebtBalance:   debtF,
	}, nil
}

func (r *m3OrdersSubsiteRepo) ClawbackUserBonusAtomic(ctx context.Context, input SubsiteBonusClawbackAtomicInput) (*SubsiteBonusClawbackResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	u, err := GetUserByIDSQL(ctx, r.entClient, input.TargetUserID)
	if err != nil || u.SubsiteID == nil || *u.SubsiteID != input.SubsiteID || u.Role == RoleAdmin || u.ID == input.OwnerUserID {
		return nil, ErrSubsiteUserNotMember
	}

	reqAmt := decimal.Zero
	if !input.ZeroOut {
		reqAmt = input.Amount.Truncate(8)
	}
	if rec, exists := r.clawbacks[input.IdempotencyKey]; exists {
		if rec.Channel != "bonus" || rec.UserID != input.TargetUserID || rec.ZeroOut != input.ZeroOut || !rec.RequestedAmount.Equal(reqAmt) || rec.Reason != input.Reason {
			return nil, infraerrors.Conflict("CLAWBACK_IDEMPOTENCY_CONFLICT", "idempotency_key already used with different clawback parameters")
		}
		dedF, _ := rec.Amount.Float64()
		curF, _ := r.bonusByUser[input.TargetUserID].Float64()
		return &SubsiteBonusClawbackResult{
			UserID:           input.TargetUserID,
			DeductedAmount:   dedF,
			BeforeBalance:    curF + dedF,
			AfterBalance:     curF,
			ZeroOut:          rec.ZeroOut,
			IdempotentReplay: true,
		}, nil
	}

	balBefore := r.bonusByUser[input.TargetUserID].Truncate(8)
	if balBefore.LessThanOrEqual(decimal.Zero) {
		return nil, infraerrors.BadRequest("INSUFFICIENT_BONUS_BALANCE", "customer bonus balance is insufficient")
	}
	deduct := reqAmt
	if input.ZeroOut {
		deduct = balBefore
	} else if balBefore.LessThan(deduct) {
		return nil, infraerrors.BadRequest("INSUFFICIENT_BONUS_BALANCE", "customer bonus balance is insufficient")
	}
	balAfter := balBefore.Sub(deduct).Truncate(8)
	r.bonusByUser[input.TargetUserID] = balAfter
	r.clawbacks[input.IdempotencyKey] = m3ClawbackRecord{
		Channel:         "bonus",
		UserID:          input.TargetUserID,
		ZeroOut:         input.ZeroOut,
		RequestedAmount: reqAmt,
		Amount:          deduct,
		Reason:          input.Reason,
	}
	dedF, _ := deduct.Float64()
	beforeF, _ := balBefore.Float64()
	afterF, _ := balAfter.Float64()
	return &SubsiteBonusClawbackResult{
		UserID:           input.TargetUserID,
		DeductedAmount:   dedF,
		BeforeBalance:    beforeF,
		AfterBalance:     afterF,
		ZeroOut:          input.ZeroOut,
		IdempotentReplay: false,
	}, nil
}

func (r *m3OrdersSubsiteRepo) ClawbackUserBalanceAtomic(ctx context.Context, input SubsiteBalanceClawbackAtomicInput) (*SubsiteBalanceClawbackResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	reqAmt := input.Amount.Truncate(8)
	if rec, exists := r.clawbacks[input.IdempotencyKey]; exists {
		if rec.Channel != "balance" || rec.UserID != input.TargetUserID || rec.ZeroOut || !rec.RequestedAmount.Equal(reqAmt) || rec.Reason != input.Reason {
			return nil, infraerrors.Conflict("CLAWBACK_IDEMPOTENCY_CONFLICT", "idempotency_key already used with different clawback parameters")
		}
		u, err := GetUserByIDSQL(ctx, r.entClient, input.TargetUserID)
		if err != nil {
			return nil, err
		}
		netFunded := r.ownerNetFundedLocked(input.TargetUserID)
		avail := decimal.NewFromFloat(u.Balance).Sub(r.unsettledByUser[input.TargetUserID]).Truncate(8)
		if avail.IsNegative() {
			avail = decimal.Zero
		}
		maxRem := avail
		if netFunded.LessThan(maxRem) {
			maxRem = netFunded
		}
		dedF, _ := rec.Amount.Float64()
		debtF, _ := rec.DebtOffset.Float64()
		ownerRefF, _ := rec.OwnerRefunded.Float64()
		targetSpendF, _ := avail.Float64()
		netF, _ := netFunded.Float64()
		maxRemF, _ := maxRem.Float64()
		return &SubsiteBalanceClawbackResult{
			UserID:                  input.TargetUserID,
			DeductedAmount:          dedF,
			BeforeBalance:           u.Balance,
			AfterBalance:            u.Balance,
			TargetSpendableBalance:  targetSpendF,
			DebtOffset:              debtF,
			OwnerRefunded:           ownerRefF,
			OwnerNetFundedRemaining: netF,
			MaxDeductibleRemaining:  maxRemF,
			IdempotentReplay:        true,
		}, nil
	}

	u, err := GetUserByIDSQL(ctx, r.entClient, input.TargetUserID)
	if err != nil || u.SubsiteID == nil || *u.SubsiteID != input.SubsiteID || u.Role == RoleAdmin || u.ID == input.OwnerUserID {
		return nil, ErrSubsiteUserNotMember
	}
	targetBal := decimal.NewFromFloat(u.Balance).Truncate(8)
	// Intentionally DO NOT subtract u.FrozenBalance (users.balance already reflects direct holds).
	withdrawable := targetBal.Sub(r.unsettledByUser[input.TargetUserID]).Truncate(8)
	if withdrawable.IsNegative() {
		withdrawable = decimal.Zero
	}
	netFunded := r.ownerNetFundedLocked(input.TargetUserID)
	maxDed := withdrawable
	if netFunded.LessThan(maxDed) {
		maxDed = netFunded
	}
	if reqAmt.GreaterThan(maxDed) {
		return nil, infraerrors.BadRequest("CLAWBACK_EXCEEDS_MAX_DEDUCTIBLE", "clawback amount exceeds maximum deductible balance")
	}

	debtOffset := reqAmt
	if r.ownerDebtBalance.LessThan(debtOffset) {
		debtOffset = r.ownerDebtBalance
	}
	ownerRefunded := reqAmt.Sub(debtOffset).Truncate(8)

	dedF, _ := reqAmt.Float64()
	ownerRefF, _ := ownerRefunded.Float64()
	debtOffF, _ := debtOffset.Float64()

	if _, err := AddUserBalanceSQL(ctx, r.entClient, input.TargetUserID, -dedF, false); err != nil {
		return nil, err
	}
	if ownerRefF > 0 {
		if _, err := AddUserBalanceSQL(ctx, r.entClient, input.OwnerUserID, ownerRefF, false); err != nil {
			return nil, err
		}
	}
	r.ownerDebtBalance = r.ownerDebtBalance.Sub(debtOffset).Truncate(8)
	r.clawbacks[input.IdempotencyKey] = m3ClawbackRecord{
		Channel:         "balance",
		UserID:          input.TargetUserID,
		RequestedAmount: reqAmt,
		Amount:          reqAmt,
		DebtOffset:      debtOffset,
		OwnerRefunded:   ownerRefunded,
		Reason:          input.Reason,
	}

	afterBal := targetBal.Sub(reqAmt).Truncate(8)
	targetSpend := afterBal.Sub(r.unsettledByUser[input.TargetUserID]).Truncate(8)
	if targetSpend.IsNegative() {
		targetSpend = decimal.Zero
	}
	netRem := netFunded.Sub(reqAmt).Truncate(8)
	maxRem := maxDed.Sub(reqAmt).Truncate(8)
	beforeF, _ := targetBal.Float64()
	afterF, _ := afterBal.Float64()
	targetSpendF, _ := targetSpend.Float64()
	netRemF, _ := netRem.Float64()
	maxRemF, _ := maxRem.Float64()
	return &SubsiteBalanceClawbackResult{
		UserID:                  input.TargetUserID,
		DeductedAmount:          dedF,
		BeforeBalance:           beforeF,
		AfterBalance:            afterF,
		TargetSpendableBalance:  targetSpendF,
		DebtOffset:              debtOffF,
		OwnerRefunded:           ownerRefF,
		OwnerNetFundedRemaining: netRemF,
		MaxDeductibleRemaining:  maxRemF,
		IdempotentReplay:        false,
	}, nil
}

type m3AvailableBalanceUserRepo struct {
	*transactionalBalanceUserRepo
}

func (r *m3AvailableBalanceUserRepo) GetByID(ctx context.Context, id int64) (*User, error) {
	stored, err := GetUserByIDSQL(ctx, r.clientFor(ctx), id)
	if err != nil {
		return nil, err
	}
	return &User{
		ID:            stored.ID,
		Email:         stored.Email,
		Username:      stored.Username,
		Role:          stored.Role,
		Balance:       stored.Balance,
		FrozenBalance: stored.FrozenBalance,
		SubsiteID:     stored.SubsiteID,
	}, nil
}

func (r *m3AvailableBalanceUserRepo) DeductAvailableBalance(ctx context.Context, id int64, amount float64) (float64, error) {
	c := r.client
	if tx := dbent.TxFromContext(ctx); tx != nil {
		c = tx.Client()
	}
	u, err := GetUserByIDSQL(ctx, c, id)
	if err != nil {
		return 0, err
	}
	avail := math.Max(0, u.Balance)
	deducted := math.Min(avail, amount)
	if deducted <= 0 {
		return 0, nil
	}
	if _, err := AddUserBalanceSQL(ctx, c, id, -deducted, false); err != nil {
		return 0, err
	}
	return deducted, nil
}

type m3OrderRefundHarness struct {
	client          *dbent.Client
	subRepo         *m3OrdersSubsiteRepo
	affRepo         *cumulativeAffiliateReversalStub
	authInvalidator *fakeAuthCacheInvalidator
	billingCache    *liveBalanceAdjustmentCacheStub
	subsite         *Subsite
	owner           *User
	customer        *User
	inst            *PaymentProviderInstance
	consoleSvc      *SubsiteConsoleService
	paymentSvc      *PaymentService
}

func newM3OrderRefundHarness(t *testing.T, initialCustomerBalance float64, subsiteStatus string) *m3OrderRefundHarness {
	t.Helper()
	ctx := context.Background()
	dbName := fmt.Sprintf(
		"file:%s?mode=memory&cache=shared",
		strings.NewReplacer("/", "_", " ", "_").Replace(t.Name()),
	)
	sqlDB, err := sql.Open("sqlite", dbName)
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })
	_, err = sqlDB.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(dbent.OpenDB(dbent.DialectSQLite, sqlDB))))
	t.Cleanup(func() { _ = client.Close() })
	require.NoError(t, EnsurePaymentSQLiteTables(ctx, sqlDB))
	_, err = client.ExecContext(ctx, "CREATE UNIQUE INDEX IF NOT EXISTS idx_payment_audit_logs_order_action_uniq ON payment_audit_logs(order_id, action)")
	require.NoError(t, err)

	subID := int64(10)
	owner, err := CreateUserSQL(ctx, client, &User{Email: "owner10@sub.test", PasswordHash: "hash", Username: "owner10", Role: RoleUser, SubsiteID: UserPtr[int64](subID), Balance: 200})
	require.NoError(t, err)

	customer, err := CreateUserSQL(ctx, client, &User{Email: "cust10@sub.test", PasswordHash: "hash", Username: "cust10", Role: RoleUser, SubsiteID: UserPtr[int64](subID), Balance: initialCustomerBalance})
	require.NoError(t, err)

	inst, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:    payment.TypeStripe,
		Name:           "stripe-m3-test",
		Config:         "{}",
		SupportedTypes: "stripe",
		Enabled:        true,
		RefundEnabled:  true,
	})
	require.NoError(t, err)

	subRepo := newM3OrdersSubsiteRepo(client)
	sub := &Subsite{
		ID:          subID,
		OwnerUserID: owner.ID,
		Status:      subsiteStatus,
		SiteName:    "Sub10",
	}
	subRepo.subsites[subID] = sub
	subRepo.spreadPool = decimal.NewFromInt(12)

	authInvalidator := &fakeAuthCacheInvalidator{}
	cacheStub := &liveBalanceAdjustmentCacheStub{}
	billingCfg := &config.Config{Billing: config.BillingConfig{BalanceMergeSettlementEnabled: true}}
	billingCacheSvc := &BillingCacheService{cache: cacheStub, cfg: billingCfg}

	settingSvc := NewSettingService(nil, billingCfg)
	subSvc := NewSubsiteService(subRepo, billingCfg, settingSvc, nil, nil, nil)

	affRepo := &cumulativeAffiliateReversalStub{
		paymentFulfillmentAffiliateRepoStub: &paymentFulfillmentAffiliateRepoStub{},
		inviterID:                           888,
		accrued:                             5.0,
	}
	affSvc := NewAffiliateService(affRepo, nil, authInvalidator, nil)
	userRepo := &m3AvailableBalanceUserRepo{transactionalBalanceUserRepo: &transactionalBalanceUserRepo{client: client}}

	paymentSvc := &PaymentService{
		entClient:        client,
		userRepo:         userRepo,
		loadBalancer:     &captureLoadBalancer{},
		affiliateService: affSvc,
		subsiteService:   subSvc,
	}
	consoleSvc := NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, nil, nil, billingCacheSvc, authInvalidator, settingSvc)
	consoleSvc.SetPaymentService(paymentSvc)

	return &m3OrderRefundHarness{
		client:          client,
		subRepo:         subRepo,
		affRepo:         affRepo,
		authInvalidator: authInvalidator,
		billingCache:    cacheStub,
		subsite:         sub,
		owner:           owner,
		customer:        customer,
		inst:            inst,
		consoleSvc:      consoleSvc,
		paymentSvc:      paymentSvc,
	}
}

func (h *m3OrderRefundHarness) createBalanceOrder(t *testing.T, user *User, subsiteID *int64, outTradeNo string, amount float64) *PaymentOrder {
	t.Helper()
	now := time.Now()
	order, err := CreatePaymentOrder(context.Background(), h.client, &PaymentOrder{
		UserID:             user.ID,
		UserEmail:          user.Email,
		UserName:           user.Username,
		Amount:             amount,
		PayAmount:          amount,
		FeeRate:            0,
		RechargeCode:       "RC-" + outTradeNo,
		OutTradeNo:         outTradeNo,
		PaymentType:        payment.TypeStripe,
		PaymentTradeNo:     "pi_secret_" + outTradeNo,
		OrderType:          payment.OrderTypeBalance,
		Status:             OrderStatusCompleted,
		ExpiresAt:          now.Add(time.Hour),
		PaidAt:             testPtr(now),
		CompletedAt:        testPtr(now),
		ClientIP:           "10.0.0.55",
		SrcHost:            "sub10.example.com",
		ProviderInstanceID: testPtr(strconv.FormatInt(h.inst.ID, 10)),
		ProviderKey:        testPtr(payment.TypeStripe),
		SubsiteID:          subsiteID,
	})
	require.NoError(t, err)
	return order
}

func TestSubsiteM3_ChannelC_RefundRequestTenantIsolationAndValidation(t *testing.T) {
	ctx := context.Background()
	h := newM3OrderRefundHarness(t, 100, SubsiteStatusActive)

	otherSubID := int64(99)
	otherUser, err := CreateUserSQL(ctx, h.client, &User{Email: "other@sub99.test", PasswordHash: "hash", Username: "other99", Role: RoleUser, SubsiteID: UserPtr[int64](otherSubID), Balance: 100})
	require.NoError(t, err)

	mainUser, err := CreateUserSQL(ctx, h.client, &User{Email: "main@main.test", PasswordHash: "hash", Username: "mainuser", Role: RoleUser, Balance: 100})
	require.NoError(t, err)

	adminUser, err := CreateUserSQL(ctx, h.client, &User{Email: "admin@sub10.test", PasswordHash: "hash", Username: "admin10", Role: RoleAdmin, SubsiteID: UserPtr[int64](h.subsite.ID), Balance: 100})
	require.NoError(t, err)

	foreignOrder := h.createBalanceOrder(t, otherUser, &otherSubID, "sub2_foreign_99", 50)
	mainOrder := h.createBalanceOrder(t, mainUser, nil, "sub2_main_0", 50)
	mismatchedOrder := h.createBalanceOrder(t, otherUser, &h.subsite.ID, "sub2_mismatch_1", 50)
	adminOrder := h.createBalanceOrder(t, adminUser, &h.subsite.ID, "sub2_admin_10", 50)
	ownerSelfOrder := h.createBalanceOrder(t, h.owner, &h.subsite.ID, "sub2_owner_self", 50)
	ownedOrder := h.createBalanceOrder(t, h.customer, &h.subsite.ID, "sub2_owned_10", 50)

	// 1. Cross-tenant / main-site / mismatched / admin / owner-self / non-existent orders MUST return 404 ORDER_NOT_FOUND
	for _, tc := range []struct {
		name    string
		orderID int64
	}{
		{"foreign subsite order", foreignOrder.ID},
		{"main-site order", mainOrder.ID},
		{"mismatched po.subsite vs u.subsite", mismatchedOrder.ID},
		{"admin user order", adminOrder.ID},
		{"owner self order", ownerSelfOrder.ID},
		{"non-existent order", 999999},
	} {
		t.Run(tc.name, func(t *testing.T) {
			detail, err := h.consoleSvc.GetOwnerPaymentOrderDetail(ctx, h.subsite, tc.orderID)
			require.Nil(t, detail)
			require.ErrorIs(t, err, ErrSubsiteOrderNotFound)

			res, err := h.consoleSvc.SubmitOwnerOrderRefundRequest(ctx, h.subsite, h.owner.ID, tc.orderID, SubsiteOrderRefundRequestInput{
				Amount:         10,
				Reason:         "check",
				IdempotencyKey: "k-iso-" + strconv.FormatInt(tc.orderID, 10),
			}, "1.2.3.4")
			require.Nil(t, res)
			require.ErrorIs(t, err, ErrSubsiteOrderNotFound)
		})
	}

	// 2. Inactive subsite & spoofed actor rejected
	for _, st := range []string{SubsiteStatusPending, SubsiteStatusSuspended, SubsiteStatusClosed} {
		inactive := *h.subsite
		inactive.Status = st
		_, err := h.consoleSvc.SubmitOwnerOrderRefundRequest(ctx, &inactive, h.owner.ID, ownedOrder.ID, SubsiteOrderRefundRequestInput{
			Amount:         10,
			Reason:         "inactive",
			IdempotencyKey: "k-inactive",
		}, "1.2.3.4")
		require.ErrorIs(t, err, ErrSubsiteInactive)
	}
	for _, badActor := range []int64{0, h.owner.ID + 999} {
		_, err := h.consoleSvc.SubmitOwnerOrderRefundRequest(ctx, h.subsite, badActor, ownedOrder.ID, SubsiteOrderRefundRequestInput{
			Amount:         10,
			Reason:         "spoofed",
			IdempotencyKey: "k-spoof",
		}, "1.2.3.4")
		require.Error(t, err)
		require.Equal(t, "SUBSITE_NOT_OWNER", infraerrors.Reason(err))
	}

	// 3. Invalid inputs (amount, blank reason, blank idempotency_key)
	for _, amt := range []float64{0, -10, math.NaN(), math.Inf(1)} {
		_, err := h.consoleSvc.SubmitOwnerOrderRefundRequest(ctx, h.subsite, h.owner.ID, ownedOrder.ID, SubsiteOrderRefundRequestInput{
			Amount:         amt,
			Reason:         "valid",
			IdempotencyKey: "k-amt",
		}, "1.2.3.4")
		require.Error(t, err)
		require.Equal(t, "INVALID_AMOUNT", infraerrors.Reason(err))
	}
	_, err = h.consoleSvc.SubmitOwnerOrderRefundRequest(ctx, h.subsite, h.owner.ID, ownedOrder.ID, SubsiteOrderRefundRequestInput{
		Amount:         10,
		Reason:         "   ",
		IdempotencyKey: "k-reason",
	}, "1.2.3.4")
	require.Equal(t, "INVALID_REQUEST", infraerrors.Reason(err))

	_, err = h.consoleSvc.SubmitOwnerOrderRefundRequest(ctx, h.subsite, h.owner.ID, ownedOrder.ID, SubsiteOrderRefundRequestInput{
		Amount:         10,
		Reason:         "valid",
		IdempotencyKey: "   ",
	}, "1.2.3.4")
	require.Equal(t, "INVALID_REQUEST", infraerrors.Reason(err))

	// 4. Order detail & audit log redaction strips provider/trade/admin/error secrets
	baseTime := time.Now().UTC()
	_, err = CreatePaymentAuditLog(ctx, h.client, &PaymentAuditLog{
		OrderID:   strconv.FormatInt(ownedOrder.ID, 10),
		Action:    "ORDER_PAID",
		Operator:  payment.TypeAlipay,
		Detail:    `{"tradeNo":"2026secretTradeNo","paidAmount":50,"expectedProvider":"alipay","rechargeCode":"RC-SECRET"}`,
		CreatedAt: baseTime.Add(-time.Minute),
	})
	require.NoError(t, err)
	_, err = CreatePaymentAuditLog(ctx, h.client, &PaymentAuditLog{
		OrderID:   strconv.FormatInt(ownedOrder.ID, 10),
		Action:    "REFUND_REJECTED",
		Operator:  "admin",
		Detail:    `{"adminId":888,"reason":"nope","error":"raw gateway err","refundAmount":25}`,
		CreatedAt: baseTime,
	})
	require.NoError(t, err)

	detail, err := h.consoleSvc.GetOwnerPaymentOrderDetail(ctx, h.subsite, ownedOrder.ID)
	require.NoError(t, err)
	require.Len(t, detail.AuditLogs, 2)
	require.Equal(t, "provider", detail.AuditLogs[0].Operator)
	require.Equal(t, "platform_admin", detail.AuditLogs[1].Operator)
	rawJSON, err := json.Marshal(detail)
	require.NoError(t, err)
	for _, secret := range []string{"2026secretTradeNo", "expectedProvider", "RC-SECRET", "adminId", "raw gateway err", "pi_secret_"} {
		require.NotContains(t, string(rawJSON), secret)
	}

	// 5. Raw provider/SQL failed_reason is redacted to a standardized safe message for subsite owners (CWE-200).
	_, err = h.client.ExecContext(ctx, `UPDATE payment_orders SET status = $1, failed_reason = $2 WHERE id = $3`,
		OrderStatusRefundFailed,
		"pq: relation payment_orders error; stripe merchant acct_secret_12345 failed on 10.254.0.1:5432",
		ownedOrder.ID,
	)
	require.NoError(t, err)
	failedDetail, err := h.consoleSvc.GetOwnerPaymentOrderDetail(ctx, h.subsite, ownedOrder.ID)
	require.NoError(t, err)
	require.NotNil(t, failedDetail.Order.FailedReason)
	require.Equal(t, "Refund processing failed", *failedDetail.Order.FailedReason)
	require.NotContains(t, *failedDetail.Order.FailedReason, "acct_secret_12345")
	require.NotContains(t, *failedDetail.Order.FailedReason, "10.254.0.1")
}

func TestSubsiteM3_ChannelC_RequestApproveRejectPartialAndIdempotency(t *testing.T) {
	ctx := context.Background()
	h := newM3OrderRefundHarness(t, 100, SubsiteStatusActive)
	order := h.createBalanceOrder(t, h.customer, &h.subsite.ID, "sub2_m3_c_flow", 100)

	prov := &multiPartialRefundProvider{
		responses: []*payment.RefundResponse{
			{Status: payment.ProviderStatusSuccess, RefundID: "re_c_1"},
			{Status: payment.ProviderStatusSuccess, RefundID: "re_c_2"},
		},
	}
	restore := replacePaymentProviderFactoryForTest(t, prov)
	defer restore()

	// 1. Subsite submits request 1 (50 of 100) -> REFUND_REQUESTED, idempotent replay returns 200 without duplicate audit.
	res1, err := h.consoleSvc.SubmitOwnerOrderRefundRequest(ctx, h.subsite, h.owner.ID, order.ID, SubsiteOrderRefundRequestInput{
		Amount:         50,
		Reason:         "partial 1",
		IdempotencyKey: "req-key-1",
	}, "198.51.100.1")
	require.NoError(t, err)
	require.False(t, res1.IdempotentReplay)
	require.Equal(t, OrderStatusRefundRequested, res1.Order.Status)
	require.Equal(t, "pending", res1.Order.RefundDecision)
	require.InDelta(t, 50.0, res1.Order.RefundAmount, 1e-9)
	require.InDelta(t, 0.0, res1.Order.SettledRefundAmount, 1e-9)

	replay1, err := h.consoleSvc.SubmitOwnerOrderRefundRequest(ctx, h.subsite, h.owner.ID, order.ID, SubsiteOrderRefundRequestInput{
		Amount:         50,
		Reason:         "partial 1",
		IdempotencyKey: "req-key-1",
	}, "198.51.100.1")
	require.NoError(t, err)
	require.True(t, replay1.IdempotentReplay)
	require.Len(t, h.subRepo.auditLogs, 1)
	require.Equal(t, "order_refund_request", h.subRepo.auditLogs[0].Action)

	// Conflicting params on same key -> 409 REFUND_REQUEST_IDEMPOTENCY_CONFLICT
	_, err = h.consoleSvc.SubmitOwnerOrderRefundRequest(ctx, h.subsite, h.owner.ID, order.ID, SubsiteOrderRefundRequestInput{
		Amount:         40,
		Reason:         "partial 1",
		IdempotencyKey: "req-key-1",
	}, "198.51.100.1")
	require.Equal(t, "REFUND_REQUEST_IDEMPOTENCY_CONFLICT", infraerrors.Reason(err))

	// Different key while already pending -> 409 REFUND_ALREADY_REQUESTED
	_, err = h.consoleSvc.SubmitOwnerOrderRefundRequest(ctx, h.subsite, h.owner.ID, order.ID, SubsiteOrderRefundRequestInput{
		Amount:         25,
		Reason:         "another",
		IdempotencyKey: "req-key-other",
	}, "198.51.100.1")
	require.Equal(t, "REFUND_ALREADY_REQUESTED", infraerrors.Reason(err))

	// 2. Main-site Super Admin approves 50 -> PARTIALLY_REFUNDED(50) + proportional clawbacks.
	p1, early, err := h.paymentSvc.PrepareRefund(ctx, order.ID, 50, "admin approve 50", false, true)
	require.NoError(t, err)
	require.Nil(t, early)
	exec1, err := h.paymentSvc.ExecuteRefund(ctx, p1)
	require.NoError(t, err)
	require.True(t, exec1.Success)

	// 3. Subsite submits request 2 (30) -> Main-site Super Admin rejects -> restores PARTIALLY_REFUNDED(50).
	_, err = h.consoleSvc.SubmitOwnerOrderRefundRequest(ctx, h.subsite, h.owner.ID, order.ID, SubsiteOrderRefundRequestInput{
		Amount:         30,
		Reason:         "partial 2",
		IdempotencyKey: "req-key-2",
	}, "198.51.100.1")
	require.NoError(t, err)

	_, err = h.paymentSvc.RejectRefundRequest(ctx, order.ID, "rejected second", 999)
	require.NoError(t, err)

	detailAfterReject, err := h.consoleSvc.GetOwnerPaymentOrderDetail(ctx, h.subsite, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusPartiallyRefunded, detailAfterReject.Order.Status)
	require.Equal(t, "rejected", detailAfterReject.Order.RefundDecision)
	require.NotNil(t, detailAfterReject.Order.RefundRejectedAt)
	require.NotNil(t, detailAfterReject.Order.RefundRejectReason)
	require.Equal(t, "rejected second", *detailAfterReject.Order.RefundRejectReason)
	require.InDelta(t, 50.0, detailAfterReject.Order.SettledRefundAmount, 1e-9)

	// 4. Subsite submits request 3 (remaining 50) -> Main-site Super Admin approves -> REFUNDED(100) + full clawback!
	_, err = h.consoleSvc.SubmitOwnerOrderRefundRequest(ctx, h.subsite, h.owner.ID, order.ID, SubsiteOrderRefundRequestInput{
		Amount:         50,
		Reason:         "final 50",
		IdempotencyKey: "req-key-3",
	}, "198.51.100.1")
	require.NoError(t, err)

	p2, early, err := h.paymentSvc.PrepareRefund(ctx, order.ID, 50, "admin approve final", false, true)
	require.NoError(t, err)
	require.Nil(t, early)
	require.InDelta(t, 50.0, p2.PriorRefundedAmount, 1e-9)
	exec2, err := h.paymentSvc.ExecuteRefund(ctx, p2)
	require.NoError(t, err)
	require.True(t, exec2.Success)

	detailDone, err := h.consoleSvc.GetOwnerPaymentOrderDetail(ctx, h.subsite, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusRefunded, detailDone.Order.Status)
	require.Equal(t, "approved", detailDone.Order.RefundDecision)
	require.Nil(t, detailDone.Order.RefundRejectedAt)
	require.Nil(t, detailDone.Order.RefundRejectReason)
	require.InDelta(t, 100.0, detailDone.Order.SettledRefundAmount, 1e-9)
	require.InDelta(t, 5.0, h.affRepo.alreadyReversed, 1e-9)
	require.Equal(t, []float64{0.5, 1.0}, h.subRepo.reversalRatios)
	require.Equal(t, []float64{6.0, 6.0}, h.subRepo.reversalAmounts)
}

func TestSubsiteM3_ChannelC_ConcurrentRefundRequestRace(t *testing.T) {
	ctx := context.Background()
	h := newM3OrderRefundHarness(t, 100, SubsiteStatusActive)
	order := h.createBalanceOrder(t, h.customer, &h.subsite.ID, "sub2_m3_c_race", 100)

	type outcome struct {
		res *SubsiteOrderRefundRequestResult
		err error
	}
	results := make([]outcome, 2)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			res, err := h.consoleSvc.SubmitOwnerOrderRefundRequest(ctx, h.subsite, h.owner.ID, order.ID, SubsiteOrderRefundRequestInput{
				Amount:         100,
				Reason:         "concurrent request",
				IdempotencyKey: "race-key-" + strconv.Itoa(idx),
			}, "198.51.100.6")
			results[idx] = outcome{res: res, err: err}
		}(i)
	}
	close(start)
	wg.Wait()

	successes := 0
	conflicts := 0
	for _, out := range results {
		if out.err == nil && out.res != nil {
			successes++
		} else if out.err != nil {
			reason := infraerrors.Reason(out.err)
			if reason == "REFUND_ALREADY_REQUESTED" || reason == "CONFLICT" {
				conflicts++
			} else {
				t.Fatalf("unexpected error reason %q: %v", reason, out.err)
			}
		}
	}
	require.Equal(t, 1, successes)
	require.Equal(t, 1, conflicts)
}

func TestSubsiteM3_ChannelA_BonusClawback(t *testing.T) {
	ctx := context.Background()
	h := newM3OrderRefundHarness(t, 50, SubsiteStatusActive)
	h.subRepo.bonusByUser[h.customer.ID] = decimal.NewFromInt(25)

	// 1. Exact bonus clawback of 10 -> 15 remaining, writes audit log, replay returns idempotent_replay=true.
	res1, err := h.consoleSvc.ClawbackUserBonus(ctx, h.subsite, h.owner.ID, h.customer.ID, SubsiteBonusClawbackInput{
		Amount:         10,
		ZeroOut:        false,
		Reason:         "misissued bonus",
		IdempotencyKey: "bonus-cb-1",
	}, "198.51.100.10")
	require.NoError(t, err)
	require.False(t, res1.IdempotentReplay)
	require.InDelta(t, 10.0, res1.DeductedAmount, 1e-9)
	require.InDelta(t, 25.0, res1.BeforeBalance, 1e-9)
	require.InDelta(t, 15.0, res1.AfterBalance, 1e-9)
	require.Len(t, h.subRepo.auditLogs, 1)
	require.Equal(t, "user_bonus_clawback", h.subRepo.auditLogs[0].Action)

	replay, err := h.consoleSvc.ClawbackUserBonus(ctx, h.subsite, h.owner.ID, h.customer.ID, SubsiteBonusClawbackInput{
		Amount:         10,
		ZeroOut:        false,
		Reason:         "misissued bonus",
		IdempotencyKey: "bonus-cb-1",
	}, "198.51.100.10")
	require.NoError(t, err)
	require.True(t, replay.IdempotentReplay)
	require.Len(t, h.subRepo.auditLogs, 1, "idempotent replay must not duplicate audit log")

	// 2. Same key with different params -> 409 CLAWBACK_IDEMPOTENCY_CONFLICT.
	_, err = h.consoleSvc.ClawbackUserBonus(ctx, h.subsite, h.owner.ID, h.customer.ID, SubsiteBonusClawbackInput{
		Amount:         5,
		ZeroOut:        false,
		Reason:         "misissued bonus",
		IdempotencyKey: "bonus-cb-1",
	}, "198.51.100.10")
	require.Equal(t, "CLAWBACK_IDEMPOTENCY_CONFLICT", infraerrors.Reason(err))

	// 3. Exceeds remaining 15 -> 400 INSUFFICIENT_BONUS_BALANCE.
	_, err = h.consoleSvc.ClawbackUserBonus(ctx, h.subsite, h.owner.ID, h.customer.ID, SubsiteBonusClawbackInput{
		Amount:         20,
		ZeroOut:        false,
		Reason:         "too much",
		IdempotencyKey: "bonus-cb-over",
	}, "198.51.100.10")
	require.Equal(t, "INSUFFICIENT_BONUS_BALANCE", infraerrors.Reason(err))

	// 4. zero_out: true clears remaining 15.
	resZero, err := h.consoleSvc.ClawbackUserBonus(ctx, h.subsite, h.owner.ID, h.customer.ID, SubsiteBonusClawbackInput{
		ZeroOut:        true,
		Reason:         "clear remaining",
		IdempotencyKey: "bonus-cb-zero",
	}, "198.51.100.10")
	require.NoError(t, err)
	require.True(t, resZero.ZeroOut)
	require.InDelta(t, 15.0, resZero.DeductedAmount, 1e-9)
	require.InDelta(t, 0.0, resZero.AfterBalance, 1e-9)

	// 5. Zero remaining -> zero_out returns 400 INSUFFICIENT_BONUS_BALANCE.
	_, err = h.consoleSvc.ClawbackUserBonus(ctx, h.subsite, h.owner.ID, h.customer.ID, SubsiteBonusClawbackInput{
		ZeroOut:        true,
		Reason:         "nothing left",
		IdempotencyKey: "bonus-cb-empty",
	}, "198.51.100.10")
	require.Equal(t, "INSUFFICIENT_BONUS_BALANCE", infraerrors.Reason(err))
}

func TestSubsiteM3_ChannelB_BalanceClawbackPreviewDebtLiveCacheAndRace(t *testing.T) {
	ctx := context.Background()
	h := newM3OrderRefundHarness(t, 50, SubsiteStatusActive)
	// Customer has frozen_balance=20 (must NOT be subtracted!), unsettled=10 -> available=40.
	_, err := h.client.ExecContext(ctx, `UPDATE users SET frozen_balance = $1, updated_at = $2 WHERE id = $3`, 20, time.Now().UTC(), h.customer.ID)
	require.NoError(t, err)

	h.subRepo.bonusByUser[h.customer.ID] = decimal.NewFromInt(12)
	h.subRepo.unsettledByUser[h.customer.ID] = decimal.NewFromInt(10)
	h.subRepo.transferByUser[h.customer.ID] = decimal.NewFromInt(20)
	h.subRepo.redeemByUser[h.customer.ID] = decimal.NewFromInt(15)
	h.subRepo.ownerDebtBalance = decimal.NewFromInt(5)
	// ownerNetFunded = 20 + 15 = 35; available = 50 - 10 = 40 -> max_balance_clawback = min(40, 35) = 35.

	preview, err := h.consoleSvc.GetOwnerUserClawbackPreview(ctx, h.subsite, h.customer.ID)
	require.NoError(t, err)
	require.InDelta(t, 12.0, preview.BonusBalance, 1e-9)
	require.InDelta(t, 50.0, preview.UserBalance, 1e-9)
	require.InDelta(t, 10.0, preview.UnsettledBalance, 1e-9)
	require.InDelta(t, 40.0, preview.AvailableBalance, 1e-9)
	require.InDelta(t, 35.0, preview.OwnerNetFunded, 1e-9)
	require.InDelta(t, 35.0, preview.MaxBalanceClawback, 1e-9)
	require.InDelta(t, 5.0, preview.OwnerDebtBalance, 1e-9)

	// Exceeding max (e.g. 36 > 35) is rejected.
	_, err = h.consoleSvc.ClawbackUserBalance(ctx, h.subsite, h.owner.ID, h.customer.ID, SubsiteBalanceClawbackInput{
		Amount:         36,
		Reason:         "exceeds net funded",
		IdempotencyKey: "bal-over",
	}, "198.51.100.11")
	require.Equal(t, "CLAWBACK_EXCEEDS_MAX_DEDUCTIBLE", infraerrors.Reason(err))

	// Seed stale pre-clawback legacy balance cache ($40 = $50 balance - $10 unsettled)
	// before clawback so we verify SetUserBalanceIfLower monotonically lowers it to $25.
	require.NoError(t, h.billingCache.SetUserBalance(ctx, h.customer.ID, 40.0))

	// Clawback 15 -> debt_offset=5, owner_refunded=10; target 50->35 (spendable 40->25), owner 200->210.
	res1, err := h.consoleSvc.ClawbackUserBalance(ctx, h.subsite, h.owner.ID, h.customer.ID, SubsiteBalanceClawbackInput{
		Amount:         15,
		Reason:         "wrong transfer",
		IdempotencyKey: "bal-cb-1",
	}, "198.51.100.11")
	require.NoError(t, err)
	require.False(t, res1.IdempotentReplay)
	require.InDelta(t, 15.0, res1.DeductedAmount, 1e-9)
	require.InDelta(t, 50.0, res1.BeforeBalance, 1e-9)
	require.InDelta(t, 35.0, res1.AfterBalance, 1e-9)
	require.InDelta(t, 25.0, res1.TargetSpendableBalance, 1e-9)
	require.InDelta(t, 5.0, res1.DebtOffset, 1e-9)
	require.InDelta(t, 10.0, res1.OwnerRefunded, 1e-9)
	require.InDelta(t, 20.0, res1.OwnerNetFundedRemaining, 1e-9)
	require.InDelta(t, 20.0, res1.MaxDeductibleRemaining, 1e-9)

	// Verify DB balances, monotonic billing cache lowering + owner invalidation, auth invalidation, audit log.
	custAfter, err := GetUserByIDSQL(ctx, h.client, h.customer.ID)
	require.NoError(t, err)
	require.InDelta(t, 35.0, custAfter.Balance, 1e-9)
	ownerAfter, err := GetUserByIDSQL(ctx, h.client, h.owner.ID)
	require.NoError(t, err)
	require.InDelta(t, 210.0, ownerAfter.Balance, 1e-9)

	require.Zero(t, h.billingCache.deductCalls, "merge-settlement clawback must use monotonic SetUserBalanceIfLower instead of relative deduct")
	require.Equal(t, 1, h.billingCache.setLowerCalls)
	require.Equal(t, h.customer.ID, h.billingCache.setLowerUserID)
	require.InDelta(t, 25.0, h.billingCache.setLowerBalance, 1e-9)
	cachedBal, err := h.billingCache.GetUserBalance(ctx, h.customer.ID)
	require.NoError(t, err)
	require.InDelta(t, 25.0, cachedBal, 1e-9, "fresh commit must lower stale $40 cache to spendable $25")
	require.Equal(t, 1, h.billingCache.invalidateCalls)
	require.Contains(t, h.authInvalidator.invalidatedUserIDs, h.customer.ID)
	require.Len(t, h.subRepo.auditLogs, 1)
	require.Equal(t, "user_balance_clawback", h.subRepo.auditLogs[0].Action)

	// Scenario 2 (post-commit cache already at $25): idempotent replay must NOT double-deduct (stays $25),
	// and under merge-settlement mode clamps ownerUserID monotonically via SetBalanceCacheAtMost instead
	// of DEL-ing owner balance cache (which could resurrect unsettled queued charges when offline rebate
	// deductions made the net delta negative).
	replay, err := h.consoleSvc.ClawbackUserBalance(ctx, h.subsite, h.owner.ID, h.customer.ID, SubsiteBalanceClawbackInput{
		Amount:         15,
		Reason:         "wrong transfer",
		IdempotencyKey: "bal-cb-1",
	}, "198.51.100.11")
	require.NoError(t, err)
	require.True(t, replay.IdempotentReplay)
	require.InDelta(t, 25.0, replay.TargetSpendableBalance, 1e-9)
	cachedBal, err = h.billingCache.GetUserBalance(ctx, h.customer.ID)
	require.NoError(t, err)
	require.InDelta(t, 25.0, cachedBal, 1e-9, "post-commit cache fill/replay must stay at $25 without double deduction")
	require.Equal(t, 1, h.billingCache.invalidateCalls, "merge-settlement replay must clamp owner monotonically instead of DEL-ing owner balance cache")
	require.Equal(t, 3, h.billingCache.setLowerCalls, "replay clamps target ($25) and owner ($210) via SetUserBalanceIfLower")
	require.Equal(t, h.owner.ID, h.billingCache.setLowerUserID)
	require.InDelta(t, 210.0, h.billingCache.setLowerBalance, 1e-9)
	require.NotContains(t, h.billingCache.invalidatedUserIDs, h.customer.ID, "merge-settlement mode must never invalidate target legacy balance cache")
	require.Len(t, h.subRepo.auditLogs, 1, "idempotent replay must not duplicate audit log")

	// Scenario 3 (cache miss racing pre-commit fill): delete cache key, replay writes $25 so a lagging
	// pre-commit SetUserBalanceIfAbsent($50) cannot overwrite it!
	h.billingCache.mu.Lock()
	delete(h.billingCache.cachedBalances, h.customer.ID)
	h.billingCache.mu.Unlock()
	_, err = h.consoleSvc.ClawbackUserBalance(ctx, h.subsite, h.owner.ID, h.customer.ID, SubsiteBalanceClawbackInput{
		Amount:         15,
		Reason:         "wrong transfer",
		IdempotencyKey: "bal-cb-1",
	}, "198.51.100.11")
	require.NoError(t, err)
	require.NoError(t, h.billingCache.SetUserBalanceIfAbsent(ctx, h.customer.ID, 50.0))
	cachedBal, err = h.billingCache.GetUserBalance(ctx, h.customer.ID)
	require.NoError(t, err)
	require.InDelta(t, 25.0, cachedBal, 1e-9, "SetUserBalanceIfLower on cache miss must block stale SetUserBalanceIfAbsent($50)")

	// Scenario 4 (post-commit usage drops cache lower to $15): replay with TargetSpendableBalance=$25
	// MUST NOT resurrect $15 back to $25!
	require.NoError(t, h.billingCache.SetUserBalance(ctx, h.customer.ID, 15.0))
	_, err = h.consoleSvc.ClawbackUserBalance(ctx, h.subsite, h.owner.ID, h.customer.ID, SubsiteBalanceClawbackInput{
		Amount:         15,
		Reason:         "wrong transfer",
		IdempotencyKey: "bal-cb-1",
	}, "198.51.100.11")
	require.NoError(t, err)
	cachedBal, err = h.billingCache.GetUserBalance(ctx, h.customer.ID)
	require.NoError(t, err)
	require.InDelta(t, 15.0, cachedBal, 1e-9, "monotonic lowering must never resurrect lower post-commit usage balance")

	// Scenario 5 (crash-recovery replay in merge-settlement mode): if DB commits a clawback ($5 ->
	// users.balance 35->30, spendable 25->20) while Redis is down and cache holds stale $25,
	// replay after Redis recovery lowers cache to $20 cleanly without invalidating!
	require.NoError(t, h.billingCache.SetUserBalance(ctx, h.customer.ID, 25.0))
	h.billingCache.mu.Lock()
	h.billingCache.setLowerErr = fmt.Errorf("simulated post-commit redis outage")
	h.billingCache.mu.Unlock()
	crashRes, err := h.consoleSvc.ClawbackUserBalance(ctx, h.subsite, h.owner.ID, h.customer.ID, SubsiteBalanceClawbackInput{
		Amount:         5,
		Reason:         "crash before cache sync",
		IdempotencyKey: "bal-cb-crash",
	}, "198.51.100.11")
	require.NoError(t, err)
	require.False(t, crashRes.IdempotentReplay)
	require.InDelta(t, 20.0, crashRes.TargetSpendableBalance, 1e-9)
	cachedBal, err = h.billingCache.GetUserBalance(ctx, h.customer.ID)
	require.NoError(t, err)
	require.InDelta(t, 25.0, cachedBal, 1e-9, "failed initial sync left stale $25 in cache")
	require.NotContains(t, h.billingCache.invalidatedUserIDs, h.customer.ID)

	// Redis recovers; client retries the same idempotency key -> cache lowers $25 -> $20!
	h.billingCache.mu.Lock()
	h.billingCache.setLowerErr = nil
	h.billingCache.mu.Unlock()
	crashReplay1, err := h.consoleSvc.ClawbackUserBalance(ctx, h.subsite, h.owner.ID, h.customer.ID, SubsiteBalanceClawbackInput{
		Amount:         5,
		Reason:         "crash before cache sync",
		IdempotencyKey: "bal-cb-crash",
	}, "198.51.100.11")
	require.NoError(t, err)
	require.True(t, crashReplay1.IdempotentReplay)
	cachedBal, err = h.billingCache.GetUserBalance(ctx, h.customer.ID)
	require.NoError(t, err)
	require.InDelta(t, 20.0, cachedBal, 1e-9, "replay must recover missed monotonic target balance sync")
	require.NotContains(t, h.billingCache.invalidatedUserIDs, h.customer.ID, "merge-settlement replay must not invalidate target cache")

	// Second replay after recovery remains idempotent at $20.
	crashReplay2, err := h.consoleSvc.ClawbackUserBalance(ctx, h.subsite, h.owner.ID, h.customer.ID, SubsiteBalanceClawbackInput{
		Amount:         5,
		Reason:         "crash before cache sync",
		IdempotencyKey: "bal-cb-crash",
	}, "198.51.100.11")
	require.NoError(t, err)
	require.True(t, crashReplay2.IdempotentReplay)
	cachedBal, err = h.billingCache.GetUserBalance(ctx, h.customer.ID)
	require.NoError(t, err)
	require.InDelta(t, 20.0, cachedBal, 1e-9)

	// Scenario 6 (replay 48h later after +$100 top-up): DB balance is $130 (spendable $120) and cache
	// is $120 -> replaying old idempotency key computes current TargetSpendableBalance=$120 and NEVER
	// lowers $120 back to $20 or double-deducts!
	_, err = AddUserBalanceSQL(ctx, h.client, h.customer.ID, 100, false)
	require.NoError(t, err)
	require.NoError(t, h.billingCache.SetUserBalance(ctx, h.customer.ID, 120.0))
	topupReplay, err := h.consoleSvc.ClawbackUserBalance(ctx, h.subsite, h.owner.ID, h.customer.ID, SubsiteBalanceClawbackInput{
		Amount:         5,
		Reason:         "crash before cache sync",
		IdempotencyKey: "bal-cb-crash",
	}, "198.51.100.11")
	require.NoError(t, err)
	require.True(t, topupReplay.IdempotentReplay)
	require.InDelta(t, 120.0, topupReplay.TargetSpendableBalance, 1e-9)
	cachedBal, err = h.billingCache.GetUserBalance(ctx, h.customer.ID)
	require.NoError(t, err)
	require.InDelta(t, 120.0, cachedBal, 1e-9, "replay after top-up must never clobber new balance or double-deduct")

	// Restore customer balance back to 30 before concurrent race below.
	_, err = AddUserBalanceSQL(ctx, h.client, h.customer.ID, -100, false)
	require.NoError(t, err)

	// With BalanceMergeSettlementEnabled=false, replay invalidates both target and owner caches safely.
	legacyCacheStub := &liveBalanceAdjustmentCacheStub{}
	legacyBillingCfg := &config.Config{Billing: config.BillingConfig{BalanceMergeSettlementEnabled: false}}
	legacyConsoleSvc := NewSubsiteConsoleService(
		h.consoleSvc.subsiteService,
		h.consoleSvc.userRepo,
		nil, nil, nil, nil, nil,
		&BillingCacheService{cache: legacyCacheStub, cfg: legacyBillingCfg},
		h.authInvalidator,
		nil,
	)
	legacyReplay, err := legacyConsoleSvc.ClawbackUserBalance(ctx, h.subsite, h.owner.ID, h.customer.ID, SubsiteBalanceClawbackInput{
		Amount:         15,
		Reason:         "wrong transfer",
		IdempotencyKey: "bal-cb-1",
	}, "198.51.100.11")
	require.NoError(t, err)
	require.True(t, legacyReplay.IdempotentReplay)
	require.Zero(t, legacyCacheStub.deductCalls)
	require.Zero(t, legacyCacheStub.setLowerCalls)
	require.Equal(t, 2, legacyCacheStub.invalidateCalls, "legacy mode replay invalidates both target and owner balance caches")

	// Concurrent clawback race on remaining 20: two concurrent calls of 15 -> only 1 succeeds!
	type cbOut struct {
		res *SubsiteBalanceClawbackResult
		err error
	}
	outs := make([]cbOut, 2)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			<-start
			r, e := h.consoleSvc.ClawbackUserBalance(ctx, h.subsite, h.owner.ID, h.customer.ID, SubsiteBalanceClawbackInput{
				Amount:         15,
				Reason:         "concurrent cb",
				IdempotencyKey: "bal-race-" + strconv.Itoa(idx),
			}, "198.51.100.11")
			outs[idx] = cbOut{res: r, err: e}
		}(i)
	}
	close(start)
	wg.Wait()

	okCount := 0
	exceedCount := 0
	for _, o := range outs {
		if o.err == nil && o.res != nil {
			okCount++
		} else if o.err != nil && infraerrors.Reason(o.err) == "CLAWBACK_EXCEEDS_MAX_DEDUCTIBLE" {
			exceedCount++
		} else {
			t.Fatalf("unexpected concurrent clawback outcome: res=%v err=%v", o.res, o.err)
		}
	}
	require.Equal(t, 1, okCount)
	require.Equal(t, 1, exceedCount)
}

func TestSubsiteM3_SanitizePaymentAuditOperatorAndDetails(t *testing.T) {
	now := time.Now().UTC()
	logs := []*PaymentAuditLog{
		{ID: 1, Action: "ORDER_CREATED", Operator: "user:42", Detail: `{"paymentAmount":50,"creditedAmount":50,"paymentType":"alipay","orderType":"balance"}`, CreatedAt: now},
		{ID: 2, Action: "ORDER_PAID", Operator: "easypay", Detail: `{"tradeNo":"secret-trade","paidAmount":50}`, CreatedAt: now},
		{ID: 3, Action: "REFUND_REJECTED", Operator: "admin", Detail: `{"adminId":99,"reason":"nope","error":"raw provider err","refundAmount":25}`, CreatedAt: now},
		{ID: 4, Action: "REFUND_REQUESTED", Operator: "subsite_owner:10", Detail: `{"requestedAmount":25,"idempotencyKey":"k1","subsiteId":10}`, CreatedAt: now},
		{ID: 5, Action: "CORRUPT", Operator: "stripe", Detail: `not-json`, CreatedAt: now},
	}
	sanitized := sanitizeSubsitePaymentAuditLogs(logs)
	require.Len(t, sanitized, 5)
	require.Equal(t, "user:42", sanitized[0].Operator)
	require.Equal(t, "provider", sanitized[1].Operator)
	require.NotContains(t, sanitized[1].Detail, "secret-trade")
	require.Contains(t, sanitized[1].Detail, `"paidAmount":50`)
	require.Equal(t, "platform_admin", sanitized[2].Operator)
	require.NotContains(t, sanitized[2].Detail, "adminId")
	require.NotContains(t, sanitized[2].Detail, "raw provider err")
	require.Contains(t, sanitized[2].Detail, `"refundAmount":25`)
	require.Equal(t, "subsite_owner", sanitized[3].Operator)
	require.Contains(t, sanitized[3].Detail, `"requestedAmount":25`)
	require.Equal(t, "provider", sanitized[4].Operator)
	require.Equal(t, "{}", sanitized[4].Detail)

	if !strings.Contains(sanitized[0].Detail, "paymentAmount") {
		t.Fatalf("expected paymentAmount in %s", sanitized[0].Detail)
	}
}
