//go:build unit

package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/Wei-Shaw/sub2api/internal/payment/provider"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

type paymentOrderLifecycleQueryProvider struct {
	key               string
	lastQueryTradeNo  string
	lastCancelTradeNo string
	queryCalls        int
	cancelCalls       int
	responses         []*payment.QueryOrderResponse
	resp              *payment.QueryOrderResponse
	queryErr          error
}

type paymentOrderLifecycleRedeemRepo struct {
	codesByCode map[string]*RedeemCode
	useCalls    []struct {
		id     int64
		userID int64
	}
}

func (p *paymentOrderLifecycleQueryProvider) Name() string {
	return "payment-order-lifecycle-query-provider"
}

func (p *paymentOrderLifecycleQueryProvider) ProviderKey() string {
	if p.key != "" {
		return p.key
	}
	return payment.TypeAlipay
}

func (p *paymentOrderLifecycleQueryProvider) SupportedTypes() []payment.PaymentType {
	return []payment.PaymentType{p.ProviderKey()}
}

func (p *paymentOrderLifecycleQueryProvider) CreatePayment(context.Context, payment.CreatePaymentRequest) (*payment.CreatePaymentResponse, error) {
	panic("unexpected call")
}

func (p *paymentOrderLifecycleQueryProvider) QueryOrder(_ context.Context, tradeNo string) (*payment.QueryOrderResponse, error) {
	p.lastQueryTradeNo = tradeNo
	p.queryCalls++
	if p.queryErr != nil {
		return nil, p.queryErr
	}
	if len(p.responses) > 0 {
		resp := p.responses[0]
		if len(p.responses) > 1 {
			p.responses = p.responses[1:]
		}
		return resp, nil
	}
	return p.resp, nil
}

func (p *paymentOrderLifecycleQueryProvider) VerifyNotification(context.Context, string, map[string]string) (*payment.PaymentNotification, error) {
	panic("unexpected call")
}

func (p *paymentOrderLifecycleQueryProvider) Refund(context.Context, payment.RefundRequest) (*payment.RefundResponse, error) {
	panic("unexpected call")
}

func (p *paymentOrderLifecycleQueryProvider) CancelPayment(_ context.Context, tradeNo string) error {
	p.lastCancelTradeNo = tradeNo
	p.cancelCalls++
	return nil
}

func (r *paymentOrderLifecycleRedeemRepo) Create(context.Context, *RedeemCode) error {
	panic("unexpected call")
}

func (r *paymentOrderLifecycleRedeemRepo) CreateBatch(context.Context, []RedeemCode) error {
	panic("unexpected call")
}

func (r *paymentOrderLifecycleRedeemRepo) GetByID(_ context.Context, id int64) (*RedeemCode, error) {
	for _, code := range r.codesByCode {
		if code.ID != id {
			continue
		}
		cloned := *code
		return &cloned, nil
	}
	return nil, ErrRedeemCodeNotFound
}

func (r *paymentOrderLifecycleRedeemRepo) GetByCode(_ context.Context, code string) (*RedeemCode, error) {
	redeemCode, ok := r.codesByCode[code]
	if !ok {
		return nil, ErrRedeemCodeNotFound
	}
	cloned := *redeemCode
	return &cloned, nil
}

func (r *paymentOrderLifecycleRedeemRepo) Update(context.Context, *RedeemCode) error {
	panic("unexpected call")
}

func (r *paymentOrderLifecycleRedeemRepo) BatchUpdate(context.Context, []int64, RedeemCodeBatchUpdateFields) (int64, error) {
	panic("unexpected call")
}

func (r *paymentOrderLifecycleRedeemRepo) Delete(context.Context, int64) error {
	panic("unexpected call")
}

func (r *paymentOrderLifecycleRedeemRepo) Use(_ context.Context, id, userID int64) error {
	for code, redeemCode := range r.codesByCode {
		if redeemCode.ID != id {
			continue
		}
		now := time.Now().UTC()
		redeemCode.Status = StatusUsed
		redeemCode.UsedBy = &userID
		redeemCode.UsedAt = &now
		r.codesByCode[code] = redeemCode
		r.useCalls = append(r.useCalls, struct {
			id     int64
			userID int64
		}{id: id, userID: userID})
		return nil
	}
	return ErrRedeemCodeNotFound
}

func (r *paymentOrderLifecycleRedeemRepo) List(context.Context, pagination.PaginationParams) ([]RedeemCode, *pagination.PaginationResult, error) {
	panic("unexpected call")
}

func (r *paymentOrderLifecycleRedeemRepo) ListWithFilters(context.Context, pagination.PaginationParams, string, string, string) ([]RedeemCode, *pagination.PaginationResult, error) {
	panic("unexpected call")
}

func (r *paymentOrderLifecycleRedeemRepo) ListByUser(context.Context, int64, int) ([]RedeemCode, error) {
	panic("unexpected call")
}

func (r *paymentOrderLifecycleRedeemRepo) ListByUserPaginated(context.Context, int64, pagination.PaginationParams, string) ([]RedeemCode, *pagination.PaginationResult, error) {
	panic("unexpected call")
}

func (r *paymentOrderLifecycleRedeemRepo) SumPositiveBalanceByUser(context.Context, int64) (float64, error) {
	panic("unexpected call")
}

func TestVerifyOrderByOutTradeNoBackfillsTradeNoFromPaidQuery(t *testing.T) {
	ctx := context.Background()
	client := newPaymentOrderLifecycleTestClient(t)

	user, err := CreateUserSQL(ctx, client, &User{Email: "checkpaid@example.com", PasswordHash: "hash", Username: "checkpaid-user"})
	require.NoError(t, err)

	order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:         user.ID,
		UserEmail:      user.Email,
		UserName:       user.Username,
		Amount:         88,
		PayAmount:      88,
		FeeRate:        0,
		RechargeCode:   "CHECKPAID-UPSTREAM-TRADE-NO",
		OutTradeNo:     "sub2_checkpaid_trade_no_missing",
		PaymentType:    payment.TypeAlipay,
		PaymentTradeNo: "",
		OrderType:      payment.OrderTypeBalance,
		Status:         OrderStatusPending,
		ExpiresAt:      time.Now().Add(time.Hour),
		ClientIP:       "127.0.0.1",
		SrcHost:        "api.example.com",
	})
	require.NoError(t, err)

	userRepo := &mockUserRepo{
		getByIDUser: &User{
			ID:       user.ID,
			Email:    user.Email,
			Username: user.Username,
			Balance:  0,
		},
	}
	userRepo.updateBalanceFn = func(ctx context.Context, id int64, amount float64) error {
		require.Equal(t, user.ID, id)
		if userRepo.getByIDUser != nil {
			userRepo.getByIDUser.Balance += amount
		}
		return nil
	}
	redeemRepo := &paymentOrderLifecycleRedeemRepo{
		codesByCode: map[string]*RedeemCode{
			order.RechargeCode: {
				ID:     1,
				Code:   order.RechargeCode,
				Type:   RedeemTypeBalance,
				Value:  order.Amount,
				Status: StatusUnused,
			},
		},
	}
	redeemService := NewRedeemService(
		redeemRepo,
		userRepo,
		nil,
		nil,
		nil,
		client,
		nil,
		nil,
	)
	registry := payment.NewRegistry()
	provider := &paymentOrderLifecycleQueryProvider{
		resp: &payment.QueryOrderResponse{
			TradeNo: "upstream-trade-123",
			Status:  payment.ProviderStatusPaid,
			Amount:  88,
		},
	}
	registry.Register(provider)

	svc := &PaymentService{
		entClient:       client,
		registry:        registry,
		redeemService:   redeemService,
		userRepo:        userRepo,
		providersLoaded: true,
	}

	got, err := svc.VerifyOrderByOutTradeNo(ctx, order.OutTradeNo, user.ID)
	require.NoError(t, err)
	require.Equal(t, order.OutTradeNo, provider.lastQueryTradeNo)
	require.Equal(t, OrderStatusCompleted, got.Status)
	require.Equal(t, "upstream-trade-123", got.PaymentTradeNo)

	reloaded, err := GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusCompleted, reloaded.Status)
	require.Equal(t, "upstream-trade-123", reloaded.PaymentTradeNo)

	require.Equal(t, 88.0, userRepo.getByIDUser.Balance)
	require.Len(t, redeemRepo.useCalls, 1)
	require.Equal(t, int64(1), redeemRepo.useCalls[0].id)
	require.Equal(t, user.ID, redeemRepo.useCalls[0].userID)
}

func TestVerifyOrderByOutTradeNoRetriesZeroAmountPaidQueryOnce(t *testing.T) {
	ctx := context.Background()
	client := newPaymentOrderLifecycleTestClient(t)

	user, err := CreateUserSQL(ctx, client, &User{Email: "checkpaid-retry@example.com", PasswordHash: "hash", Username: "checkpaid-retry-user"})
	require.NoError(t, err)

	order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:         user.ID,
		UserEmail:      user.Email,
		UserName:       user.Username,
		Amount:         88,
		PayAmount:      88,
		FeeRate:        0,
		RechargeCode:   "CHECKPAID-UPSTREAM-RETRY",
		OutTradeNo:     "sub2_checkpaid_retry_zero_amount",
		PaymentType:    payment.TypeAlipay,
		PaymentTradeNo: "",
		OrderType:      payment.OrderTypeBalance,
		Status:         OrderStatusPending,
		ExpiresAt:      time.Now().Add(time.Hour),
		ClientIP:       "127.0.0.1",
		SrcHost:        "api.example.com",
	})
	require.NoError(t, err)

	userRepo := &mockUserRepo{
		getByIDUser: &User{
			ID:       user.ID,
			Email:    user.Email,
			Username: user.Username,
			Balance:  0,
		},
	}
	userRepo.updateBalanceFn = func(ctx context.Context, id int64, amount float64) error {
		require.Equal(t, user.ID, id)
		if userRepo.getByIDUser != nil {
			userRepo.getByIDUser.Balance += amount
		}
		return nil
	}
	redeemRepo := &paymentOrderLifecycleRedeemRepo{
		codesByCode: map[string]*RedeemCode{
			order.RechargeCode: {
				ID:     1,
				Code:   order.RechargeCode,
				Type:   RedeemTypeBalance,
				Value:  order.Amount,
				Status: StatusUnused,
			},
		},
	}
	redeemService := NewRedeemService(
		redeemRepo,
		userRepo,
		nil,
		nil,
		nil,
		client,
		nil,
		nil,
	)
	registry := payment.NewRegistry()
	provider := &paymentOrderLifecycleQueryProvider{
		responses: []*payment.QueryOrderResponse{
			{
				TradeNo: "upstream-trade-zero",
				Status:  payment.ProviderStatusPaid,
				Amount:  0,
			},
			{
				TradeNo: "upstream-trade-retry",
				Status:  payment.ProviderStatusPaid,
				Amount:  88,
			},
		},
	}
	registry.Register(provider)

	svc := &PaymentService{
		entClient:       client,
		registry:        registry,
		redeemService:   redeemService,
		userRepo:        userRepo,
		providersLoaded: true,
	}

	got, err := svc.VerifyOrderByOutTradeNo(ctx, order.OutTradeNo, user.ID)
	require.NoError(t, err)
	require.Equal(t, 2, provider.queryCalls)
	require.Equal(t, OrderStatusCompleted, got.Status)
	require.Equal(t, "upstream-trade-retry", got.PaymentTradeNo)
}

func TestVerifyOrderByOutTradeNoRejectsPaidQueryWithZeroAmount(t *testing.T) {
	ctx := context.Background()
	client := newPaymentOrderLifecycleTestClient(t)

	user, err := CreateUserSQL(ctx, client, &User{Email: "checkpaid-zero-amount@example.com", PasswordHash: "hash", Username: "checkpaid-zero-amount-user"})
	require.NoError(t, err)

	order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:         user.ID,
		UserEmail:      user.Email,
		UserName:       user.Username,
		Amount:         88,
		PayAmount:      88,
		FeeRate:        0,
		RechargeCode:   "CHECKPAID-ZERO-AMOUNT",
		OutTradeNo:     "sub2_checkpaid_zero_amount",
		PaymentType:    payment.TypeAlipay,
		PaymentTradeNo: "",
		OrderType:      payment.OrderTypeBalance,
		Status:         OrderStatusPending,
		ExpiresAt:      time.Now().Add(time.Hour),
		ClientIP:       "127.0.0.1",
		SrcHost:        "api.example.com",
	})
	require.NoError(t, err)

	userRepo := &mockUserRepo{
		getByIDUser: &User{
			ID:       user.ID,
			Email:    user.Email,
			Username: user.Username,
			Balance:  0,
		},
	}
	redeemRepo := &paymentOrderLifecycleRedeemRepo{
		codesByCode: map[string]*RedeemCode{
			order.RechargeCode: {
				ID:     1,
				Code:   order.RechargeCode,
				Type:   RedeemTypeBalance,
				Value:  order.Amount,
				Status: StatusUnused,
			},
		},
	}
	redeemService := NewRedeemService(
		redeemRepo,
		userRepo,
		nil,
		nil,
		nil,
		client,
		nil,
		nil,
	)
	registry := payment.NewRegistry()
	provider := &paymentOrderLifecycleQueryProvider{
		resp: &payment.QueryOrderResponse{
			TradeNo: "upstream-trade-zero",
			Status:  payment.ProviderStatusPaid,
			Amount:  0,
		},
	}
	registry.Register(provider)

	svc := &PaymentService{
		entClient:       client,
		registry:        registry,
		redeemService:   redeemService,
		userRepo:        userRepo,
		providersLoaded: true,
	}

	got, err := svc.VerifyOrderByOutTradeNo(ctx, order.OutTradeNo, user.ID)
	require.NoError(t, err)
	require.Equal(t, order.OutTradeNo, provider.lastQueryTradeNo)
	require.Equal(t, OrderStatusPending, got.Status)
	require.Empty(t, got.PaymentTradeNo)

	reloaded, err := GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusPending, reloaded.Status)
	require.Empty(t, reloaded.PaymentTradeNo)

	require.Equal(t, 0.0, userRepo.getByIDUser.Balance)
	require.Empty(t, redeemRepo.useCalls)
}

func TestVerifyOrderByOutTradeNoDoesNotCancelUnpaidUpstreamOrder(t *testing.T) {
	ctx := context.Background()
	client := newPaymentOrderLifecycleTestClient(t)

	user, err := CreateUserSQL(ctx, client, &User{Email: "checkpaid-pending@example.com", PasswordHash: "hash", Username: "checkpaid-pending-user"})
	require.NoError(t, err)

	order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:         user.ID,
		UserEmail:      user.Email,
		UserName:       user.Username,
		Amount:         88,
		PayAmount:      88,
		FeeRate:        0,
		RechargeCode:   "CHECKPAID-PENDING",
		OutTradeNo:     "sub2_checkpaid_pending",
		PaymentType:    payment.TypeAlipay,
		PaymentTradeNo: "",
		OrderType:      payment.OrderTypeBalance,
		Status:         OrderStatusPending,
		ExpiresAt:      time.Now().Add(time.Hour),
		ClientIP:       "127.0.0.1",
		SrcHost:        "api.example.com",
	})
	require.NoError(t, err)

	registry := payment.NewRegistry()
	provider := &paymentOrderLifecycleQueryProvider{
		resp: &payment.QueryOrderResponse{
			TradeNo: order.OutTradeNo,
			Status:  payment.ProviderStatusPending,
			Amount:  0,
		},
	}
	registry.Register(provider)

	svc := &PaymentService{
		entClient:       client,
		registry:        registry,
		providersLoaded: true,
	}

	got, err := svc.VerifyOrderByOutTradeNo(ctx, order.OutTradeNo, user.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusPending, got.Status)
	require.Equal(t, order.OutTradeNo, provider.lastQueryTradeNo)
	require.Zero(t, provider.cancelCalls)

	reloaded, err := GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusPending, reloaded.Status)
}

func TestCancelOrderStillClosesUnpaidUpstreamOrder(t *testing.T) {
	ctx := context.Background()
	client := newPaymentOrderLifecycleTestClient(t)

	user, err := CreateUserSQL(ctx, client, &User{Email: "cancel-pending@example.com", PasswordHash: "hash", Username: "cancel-pending-user"})
	require.NoError(t, err)

	order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:         user.ID,
		UserEmail:      user.Email,
		UserName:       user.Username,
		Amount:         88,
		PayAmount:      88,
		FeeRate:        0,
		RechargeCode:   "CANCEL-PENDING",
		OutTradeNo:     "sub2_cancel_pending",
		PaymentType:    payment.TypeAlipay,
		PaymentTradeNo: "",
		OrderType:      payment.OrderTypeBalance,
		Status:         OrderStatusPending,
		ExpiresAt:      time.Now().Add(time.Hour),
		ClientIP:       "127.0.0.1",
		SrcHost:        "api.example.com",
	})
	require.NoError(t, err)

	registry := payment.NewRegistry()
	provider := &paymentOrderLifecycleQueryProvider{
		resp: &payment.QueryOrderResponse{
			TradeNo: order.OutTradeNo,
			Status:  payment.ProviderStatusPending,
			Amount:  0,
		},
	}
	registry.Register(provider)

	svc := &PaymentService{
		entClient:       client,
		registry:        registry,
		providersLoaded: true,
	}

	outcome, err := svc.CancelOrder(ctx, order.ID, user.ID)
	require.NoError(t, err)
	require.Equal(t, checkPaidResultCancelled, outcome)
	require.Equal(t, order.OutTradeNo, provider.lastCancelTradeNo)
	require.Equal(t, 1, provider.cancelCalls)

	reloaded, err := GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusCancelled, reloaded.Status)
}

func TestReconcilePendingPaymentOrdersBackfillsPaidOrder(t *testing.T) {
	ctx := context.Background()
	client := newPaymentOrderLifecycleTestClient(t)

	user, err := CreateUserSQL(ctx, client, &User{Email: "wxpay-reconcile@example.com", PasswordHash: "hash", Username: "wxpay-reconcile-user"})
	require.NoError(t, err)

	order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:         user.ID,
		UserEmail:      user.Email,
		UserName:       user.Username,
		Amount:         50,
		PayAmount:      50,
		FeeRate:        0,
		RechargeCode:   "WXPAY-RECONCILE",
		OutTradeNo:     "sub2_wxpay_reconcile",
		PaymentType:    payment.TypeWxpay,
		PaymentTradeNo: "",
		OrderType:      payment.OrderTypeBalance,
		Status:         OrderStatusPending,
		ExpiresAt:      time.Now().Add(time.Hour),
		ClientIP:       "127.0.0.1",
		SrcHost:        "api.example.com",
	})
	require.NoError(t, err)

	userRepo := &mockUserRepo{
		getByIDUser: &User{
			ID:       user.ID,
			Email:    user.Email,
			Username: user.Username,
			Balance:  0,
		},
	}
	userRepo.updateBalanceFn = func(ctx context.Context, id int64, amount float64) error {
		require.Equal(t, user.ID, id)
		if userRepo.getByIDUser != nil {
			userRepo.getByIDUser.Balance += amount
		}
		return nil
	}
	redeemRepo := &paymentOrderLifecycleRedeemRepo{
		codesByCode: map[string]*RedeemCode{
			order.RechargeCode: {
				ID:     1,
				Code:   order.RechargeCode,
				Type:   RedeemTypeBalance,
				Value:  order.Amount,
				Status: StatusUnused,
			},
		},
	}
	redeemService := NewRedeemService(
		redeemRepo,
		userRepo,
		nil,
		nil,
		nil,
		client,
		nil,
		nil,
	)
	registry := payment.NewRegistry()
	provider := &paymentOrderLifecycleQueryProvider{
		key: payment.TypeWxpay,
		resp: &payment.QueryOrderResponse{
			TradeNo: "wxpay-upstream-trade-123",
			Status:  payment.ProviderStatusPaid,
			Amount:  50,
			Metadata: map[string]string{
				"trade_state": "SUCCESS",
			},
		},
	}
	registry.Register(provider)

	svc := &PaymentService{
		entClient:       client,
		registry:        registry,
		redeemService:   redeemService,
		userRepo:        userRepo,
		providersLoaded: true,
	}

	recovered, err := svc.ReconcilePendingPaymentOrders(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, recovered)
	require.Equal(t, order.OutTradeNo, provider.lastQueryTradeNo)
	require.Zero(t, provider.cancelCalls)

	reloaded, err := GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusCompleted, reloaded.Status)
	require.Equal(t, "wxpay-upstream-trade-123", reloaded.PaymentTradeNo)
	require.Equal(t, 50.0, userRepo.getByIDUser.Balance)
	require.Len(t, redeemRepo.useCalls, 1)
}

func TestReconcilePendingPaymentOrdersQueriesAlipayOrder(t *testing.T) {
	ctx := context.Background()
	client := newPaymentOrderLifecycleTestClient(t)

	user, err := CreateUserSQL(ctx, client, &User{Email: "alipay-reconcile@example.com", PasswordHash: "hash", Username: "alipay-reconcile-user"})
	require.NoError(t, err)

	order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:         user.ID,
		UserEmail:      user.Email,
		UserName:       user.Username,
		Amount:         50,
		PayAmount:      50,
		FeeRate:        0,
		RechargeCode:   "ALIPAY-RECONCILE",
		OutTradeNo:     "sub2_alipay_reconcile",
		PaymentType:    payment.TypeAlipay,
		PaymentTradeNo: "",
		OrderType:      payment.OrderTypeBalance,
		Status:         OrderStatusPending,
		ExpiresAt:      time.Now().Add(time.Hour),
		ClientIP:       "127.0.0.1",
		SrcHost:        "api.example.com",
	})
	require.NoError(t, err)

	registry := payment.NewRegistry()
	provider := &paymentOrderLifecycleQueryProvider{
		key: payment.TypeAlipay,
		resp: &payment.QueryOrderResponse{
			TradeNo: order.OutTradeNo,
			Status:  payment.ProviderStatusPending,
		},
	}
	registry.Register(provider)

	svc := &PaymentService{
		entClient:       client,
		registry:        registry,
		providersLoaded: true,
	}

	recovered, err := svc.ReconcilePendingPaymentOrders(ctx)
	require.NoError(t, err)
	require.Zero(t, recovered)
	require.Equal(t, 1, provider.queryCalls)
	require.Equal(t, order.OutTradeNo, provider.lastQueryTradeNo)
}

func TestReconcilePendingPaymentOrders_OneCentOffsetFulfillsAndMismatchDoesNotCountRecovered(t *testing.T) {
	ctx := context.Background()
	client := newPaymentOrderLifecycleTestClient(t)

	user, err := CreateUserSQL(ctx, client, &User{
		Email:        "reconcile-tolerance@example.com",
		PasswordHash: "hash",
		Username:     "reconcile-tolerance-user",
	})
	require.NoError(t, err)

	// Order 1: expected 20.00, upstream paid 20.01 (exact 1-cent float boundary #9521) -> fulfills.
	orderOK, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:         user.ID,
		UserEmail:      user.Email,
		UserName:       user.Username,
		Amount:         20,
		PayAmount:      20.00,
		FeeRate:        0,
		RechargeCode:   "WXPAY-2001",
		OutTradeNo:     "sub2_wxpay_2001",
		PaymentType:    payment.TypeWxpay,
		PaymentTradeNo: "",
		OrderType:      payment.OrderTypeBalance,
		Status:         OrderStatusPending,
		ExpiresAt:      time.Now().Add(time.Hour),
		ClientIP:       "127.0.0.1",
		SrcHost:        "api.example.com",
	})
	require.NoError(t, err)

	// Order 2: expected 20.00, upstream paid 15.00 (true mismatch) -> must NOT count as recovered,
	// and CancelOrder must NOT cancel an order that upstream reports as paid.
	orderMismatch, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:         user.ID,
		UserEmail:      user.Email,
		UserName:       user.Username,
		Amount:         20,
		PayAmount:      20.00,
		FeeRate:        0,
		RechargeCode:   "ALIPAY-MISMATCH",
		OutTradeNo:     "sub2_alipay_mismatch",
		PaymentType:    payment.TypeAlipay,
		PaymentTradeNo: "",
		OrderType:      payment.OrderTypeBalance,
		Status:         OrderStatusPending,
		ExpiresAt:      time.Now().Add(time.Hour),
		ClientIP:       "127.0.0.1",
		SrcHost:        "api.example.com",
	})
	require.NoError(t, err)

	userRepo := &mockUserRepo{
		getByIDUser: &User{ID: user.ID, Email: user.Email, Username: user.Username, Balance: 0},
	}
	userRepo.updateBalanceFn = func(ctx context.Context, id int64, amount float64) error {
		userRepo.getByIDUser.Balance += amount
		return nil
	}
	redeemRepo := &paymentOrderLifecycleRedeemRepo{
		codesByCode: map[string]*RedeemCode{
			orderOK.RechargeCode:       {ID: 101, Code: orderOK.RechargeCode, Type: RedeemTypeBalance, Value: 20, Status: StatusUnused},
			orderMismatch.RechargeCode: {ID: 102, Code: orderMismatch.RechargeCode, Type: RedeemTypeBalance, Value: 20, Status: StatusUnused},
		},
	}
	redeemService := NewRedeemService(redeemRepo, userRepo, nil, nil, nil, client, nil, nil)

	registry := payment.NewRegistry()
	wxProvider := &paymentOrderLifecycleQueryProvider{
		key: payment.TypeWxpay,
		resp: &payment.QueryOrderResponse{
			TradeNo: "wx-trade-2001",
			Status:  payment.ProviderStatusPaid,
			Amount:  20.01,
		},
	}
	alipayProvider := &paymentOrderLifecycleQueryProvider{
		key: payment.TypeAlipay,
		resp: &payment.QueryOrderResponse{
			TradeNo: "ali-trade-mismatch",
			Status:  payment.ProviderStatusPaid,
			Amount:  15.00,
		},
	}
	registry.Register(wxProvider)
	registry.Register(alipayProvider)

	svc := &PaymentService{
		entClient:       client,
		registry:        registry,
		redeemService:   redeemService,
		userRepo:        userRepo,
		providersLoaded: true,
	}

	recovered, err := svc.ReconcilePendingPaymentOrders(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, recovered, "only fulfilled order should count as recovered")

	reloadedOK, err := GetPaymentOrderByID(ctx, client, orderOK.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusCompleted, reloadedOK.Status)
	require.Equal(t, 20.0, userRepo.getByIDUser.Balance)

	reloadedMismatch, err := GetPaymentOrderByID(ctx, client, orderMismatch.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusPending, reloadedMismatch.Status)

	cancelOutcome, err := svc.CancelOrder(ctx, orderMismatch.ID, user.ID)
	require.NoError(t, err)
	require.Equal(t, checkPaidResultAlreadyPaid, cancelOutcome)
	reloadedAfterCancel, err := GetPaymentOrderByID(ctx, client, orderMismatch.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusPending, reloadedAfterCancel.Status)
}

func TestVerifyOrderByOutTradeNoUsesOutTradeNoWhenPaymentTradeNoAlreadyExistsForAlipay(t *testing.T) {
	ctx := context.Background()
	client := newPaymentOrderLifecycleTestClient(t)

	user, err := CreateUserSQL(ctx, client, &User{Email: "checkpaid-existing-trade@example.com", PasswordHash: "hash", Username: "checkpaid-existing-trade-user"})
	require.NoError(t, err)

	order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:         user.ID,
		UserEmail:      user.Email,
		UserName:       user.Username,
		Amount:         88,
		PayAmount:      88,
		FeeRate:        0,
		RechargeCode:   "CHECKPAID-EXISTING-TRADE-NO",
		OutTradeNo:     "sub2_checkpaid_use_out_trade_no",
		PaymentType:    payment.TypeAlipay,
		PaymentTradeNo: "upstream-trade-existing",
		OrderType:      payment.OrderTypeBalance,
		Status:         OrderStatusPending,
		ExpiresAt:      time.Now().Add(time.Hour),
		ClientIP:       "127.0.0.1",
		SrcHost:        "api.example.com",
	})
	require.NoError(t, err)

	userRepo := &mockUserRepo{
		getByIDUser: &User{
			ID:       user.ID,
			Email:    user.Email,
			Username: user.Username,
			Balance:  0,
		},
	}
	userRepo.updateBalanceFn = func(ctx context.Context, id int64, amount float64) error {
		require.Equal(t, user.ID, id)
		if userRepo.getByIDUser != nil {
			userRepo.getByIDUser.Balance += amount
		}
		return nil
	}
	redeemRepo := &paymentOrderLifecycleRedeemRepo{
		codesByCode: map[string]*RedeemCode{
			order.RechargeCode: {
				ID:     1,
				Code:   order.RechargeCode,
				Type:   RedeemTypeBalance,
				Value:  order.Amount,
				Status: StatusUnused,
			},
		},
	}
	redeemService := NewRedeemService(
		redeemRepo,
		userRepo,
		nil,
		nil,
		nil,
		client,
		nil,
		nil,
	)
	registry := payment.NewRegistry()
	provider := &paymentOrderLifecycleQueryProvider{
		resp: &payment.QueryOrderResponse{
			TradeNo: "upstream-trade-existing",
			Status:  payment.ProviderStatusPaid,
			Amount:  88,
		},
	}
	registry.Register(provider)

	svc := &PaymentService{
		entClient:       client,
		registry:        registry,
		redeemService:   redeemService,
		userRepo:        userRepo,
		providersLoaded: true,
	}

	got, err := svc.VerifyOrderByOutTradeNo(ctx, order.OutTradeNo, user.ID)
	require.NoError(t, err)
	require.Equal(t, order.OutTradeNo, provider.lastQueryTradeNo)
	require.Equal(t, "upstream-trade-existing", got.PaymentTradeNo)
}

func TestPaymentOrderAllowsRegistryFallbackOnlyForLegacyOrdersWithoutPinnedProviderState(t *testing.T) {
	t.Parallel()

	require.True(t, paymentOrderAllowsRegistryFallback(&PaymentOrder{
		PaymentType: payment.TypeAlipay,
	}))

	instanceID := "12"
	require.False(t, paymentOrderAllowsRegistryFallback(&PaymentOrder{
		PaymentType:        payment.TypeAlipay,
		ProviderInstanceID: &instanceID,
	}))

	require.False(t, paymentOrderAllowsRegistryFallback(&PaymentOrder{
		PaymentType: payment.TypeAlipay,
		ProviderSnapshot: map[string]any{
			"schema_version":       2,
			"provider_instance_id": "12",
		},
	}))
}

func TestPaymentOrderQueryReferenceUsesOutTradeNoForOfficialProviders(t *testing.T) {
	t.Parallel()

	order := &PaymentOrder{
		PaymentType:    payment.TypeWxpay,
		OutTradeNo:     "sub2_out_trade_no",
		PaymentTradeNo: "wx-transaction-id",
	}

	require.Equal(t, "sub2_out_trade_no", paymentOrderQueryReference(order, &paymentOrderLifecycleQueryProvider{}))
	require.Equal(t, "sub2_out_trade_no", paymentOrderQueryReference(order, paymentFulfillmentTestProvider{
		key: payment.TypeWxpay,
	}))
}

func newPaymentOrderLifecycleTestClient(t *testing.T) *dbent.Client {
	t.Helper()

	db, err := sql.Open("sqlite", "file:payment_order_lifecycle?mode=memory&cache=shared&_fk=1")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)

	drv := dbent.OpenDB(dbent.DialectSQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })
	require.NoError(t, EnsurePaymentSQLiteTables(context.Background(), db))
	return client
}

// Reproduces a production incident: the upstream status query failed with
// "connection reset by peer" right at expiry, and the order was expired
// without knowing whether it had been paid.
func TestExpireTimedOutOrdersKeepsOrderPendingWhenUpstreamQueryFails(t *testing.T) {
	ctx := context.Background()
	client := newPaymentOrderLifecycleTestClient(t)

	user, err := CreateUserSQL(ctx, client, &User{Email: "expire-query-failed@example.com", PasswordHash: "hash", Username: "expire-query-failed-user"})
	require.NoError(t, err)

	createOrder := func(outTradeNo string, expiresAt time.Time) *PaymentOrder {
		order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
			UserID:         user.ID,
			UserEmail:      user.Email,
			UserName:       user.Username,
			Amount:         100,
			PayAmount:      100,
			FeeRate:        0,
			RechargeCode:   "RC-" + outTradeNo,
			OutTradeNo:     outTradeNo,
			PaymentType:    payment.TypeAlipay,
			PaymentTradeNo: "",
			OrderType:      payment.OrderTypeBalance,
			Status:         OrderStatusPending,
			ExpiresAt:      expiresAt,
			ClientIP:       "127.0.0.1",
			SrcHost:        "api.example.com",
		})
		require.NoError(t, err)
		return order
	}
	justTimedOut := createOrder("sub2_expire_query_failed_recent", time.Now().Add(-time.Minute))
	longTimedOut := createOrder("sub2_expire_query_failed_old", time.Now().Add(-paymentExpiryQueryRetryWindow-time.Minute))

	registry := payment.NewRegistry()
	provider := &paymentOrderLifecycleQueryProvider{queryErr: errors.New("read: connection reset by peer")}
	registry.Register(provider)
	svc := &PaymentService{entClient: client, registry: registry, providersLoaded: true}

	expired, err := svc.ExpireTimedOutOrders(ctx)
	require.NoError(t, err)
	require.Equal(t, 1, expired)
	require.Zero(t, provider.cancelCalls, "an order whose upstream status is unknown must not be closed upstream")

	reloaded, err := GetPaymentOrderByID(ctx, client, justTimedOut.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusPending, reloaded.Status, "a failed upstream query must not expire the order")

	reloaded, err = GetPaymentOrderByID(ctx, client, longTimedOut.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusExpired, reloaded.Status, "after the retry window the order expires anyway")
}

func TestCheckPaidTreatsProviderResolutionFailureAsUnknown(t *testing.T) {
	ctx := context.Background()
	client := newPaymentOrderLifecycleTestClient(t)

	user, err := CreateUserSQL(ctx, client, &User{Email: "provider-unresolved@example.com", PasswordHash: "hash", Username: "provider-unresolved-user"})
	require.NoError(t, err)

	order, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		UserID:         user.ID,
		UserEmail:      user.Email,
		UserName:       user.Username,
		Amount:         60,
		PayAmount:      60,
		FeeRate:        0,
		RechargeCode:   "RC-UNRESOLVED",
		OutTradeNo:     "sub2_provider_unresolved",
		PaymentType:    payment.TypeAlipay,
		PaymentTradeNo: "trade-unresolved",
		OrderType:      payment.OrderTypeBalance,
		Status:         OrderStatusPending,
		ExpiresAt:      time.Now().Add(-paymentExpiryQueryRetryWindow - time.Minute),
		ClientIP:       "127.0.0.1",
		SrcHost:        "api.example.com",
	})
	require.NoError(t, err)

	// A legacy order with no instance binding and no registered provider cannot be
	// queried. The local resolution failure must not be read as "unpaid".
	svc := &PaymentService{entClient: client, registry: payment.NewRegistry(), providersLoaded: true}
	require.Equal(t, checkPaidResultQueryFailed, svc.checkPaid(ctx, order))

	_, err = svc.AdminCancelOrder(ctx, order.ID)
	require.Error(t, err)
	require.Equal(t, "PAYMENT_STATUS_UNCERTAIN", infraerrors.Reason(err))

	reloaded, err := GetPaymentOrderByID(ctx, client, order.ID)
	require.NoError(t, err)
	require.Equal(t, OrderStatusPending, reloaded.Status)
}

type staticPaymentOrderTestLB struct {
	sel *payment.InstanceSelection
}

func (l *staticPaymentOrderTestLB) GetInstanceConfig(context.Context, int64) (map[string]string, error) {
	return l.sel.Config, nil
}

func (l *staticPaymentOrderTestLB) SelectInstance(context.Context, string, payment.PaymentType, payment.Strategy, float64) (*payment.InstanceSelection, error) {
	return l.sel, nil
}

func TestCreateOrderProviderErrorDoesNotOverwriteSettledOrder(t *testing.T) {
	t.Cleanup(provider.SetAllowPrivateOutboundForTest(true))
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)

	user, err := CreateUserSQL(ctx, client, &User{
		Email:        "provider-err-guard@example.com",
		PasswordHash: "hash",
		Username:     "provider-err-user",
		Status:       payment.EntityStatusActive,
	})
	require.NoError(t, err)

	var settleBeforeError atomic.Bool
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseForm())
		outTradeNo := r.FormValue("out_trade_no")
		if settleBeforeError.Load() && outTradeNo != "" {
			// Simulate a concurrent async webhook settling the order before the
			// upstream create call returns a gateway/network error.
			_, execErr := client.ExecContext(
				context.Background(),
				`UPDATE payment_orders SET status = $1 WHERE out_trade_no = $2`,
				OrderStatusCompleted, outTradeNo,
			)
			require.NoError(t, execErr)
		}
		w.WriteHeader(http.StatusBadGateway)
		_, _ = w.Write([]byte(`{"code":-1,"msg":"upstream timeout after settle"}`))
	}))
	defer upstream.Close()

	cfgMap := map[string]string{
		"pid":       "1001",
		"pkey":      "test-pkey-1234",
		"apiBase":   upstream.URL,
		"notifyUrl": "https://app.example.com/api/v1/payment/notify/easypay",
		"returnUrl": "https://app.example.com/payment/result",
	}
	cfgJSON, err := json.Marshal(cfgMap)
	require.NoError(t, err)

	inst, err := CreatePaymentProviderInstance(ctx, client, &PaymentProviderInstance{
		ProviderKey:    payment.TypeEasyPay,
		Name:           "EasyPay Popup",
		Config:         string(cfgJSON),
		SupportedTypes: "alipay",
		PaymentMode:    "popup",
		Enabled:        true,
		SortOrder:      1,
	})
	require.NoError(t, err)

	settingRepo := &paymentConfigSettingRepoStub{
		values: map[string]string{
			SettingPaymentEnabled:                    "true",
			SettingPaymentVisibleMethodAlipayEnabled: "true",
			SettingPaymentVisibleMethodAlipaySource:  VisibleMethodSourceEasyPayAlipay,
		},
	}
	cfgSvc := &PaymentConfigService{
		entClient:   client,
		settingRepo: settingRepo,
	}
	userRepo := &mockUserRepo{
		getByIDUser: &User{
			ID:       user.ID,
			Email:    user.Email,
			Username: user.Username,
			Status:   payment.EntityStatusActive,
		},
	}
	svc := &PaymentService{
		entClient:     client,
		configService: cfgSvc,
		userRepo:      userRepo,
		loadBalancer: &staticPaymentOrderTestLB{
			sel: &payment.InstanceSelection{
				InstanceID:     strconv.FormatInt(inst.ID, 10),
				ProviderKey:    payment.TypeEasyPay,
				SupportedTypes: "alipay",
				PaymentMode:    "popup",
				Config:         cfgMap,
			},
		},
	}

	// Case 1: Concurrent webhook settles order to COMPLETED before CreatePayment errors.
	settleBeforeError.Store(true)
	_, err = svc.CreateOrder(ctx, CreateOrderRequest{
		UserID:      user.ID,
		Amount:      25,
		PaymentType: payment.TypeAlipay,
		OrderType:   payment.OrderTypeBalance,
		ClientIP:    "127.0.0.1",
		SrcHost:     "app.example.com",
	})
	require.Error(t, err)

	orders, err := listPaymentOrdersByUserForTest(ctx, client, user.ID)
	require.NoError(t, err)
	require.Len(t, orders, 1)
	require.Equal(t, OrderStatusCompleted, orders[0].Status, "provider error after concurrent settlement MUST NOT overwrite COMPLETED to FAILED")

	// Case 2: Normal provider error while order is still PENDING marks order FAILED.
	settleBeforeError.Store(false)
	_, err = svc.CreateOrder(ctx, CreateOrderRequest{
		UserID:      user.ID,
		Amount:      30,
		PaymentType: payment.TypeAlipay,
		OrderType:   payment.OrderTypeBalance,
		ClientIP:    "127.0.0.1",
		SrcHost:     "app.example.com",
	})
	require.Error(t, err)

	orders, err = listPaymentOrdersByUserForTest(ctx, client, user.ID)
	require.NoError(t, err)
	require.Len(t, orders, 2)
	require.Equal(t, OrderStatusCompleted, orders[0].Status)
	require.Equal(t, OrderStatusFailed, orders[1].Status)
}

func listPaymentOrdersByUserForTest(ctx context.Context, client *dbent.Client, userID int64) ([]*PaymentOrder, error) {
	rows, err := client.QueryContext(ctx, `SELECT id, status FROM payment_orders WHERE user_id = $1 ORDER BY created_at ASC, id ASC`, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	var out []*PaymentOrder
	for rows.Next() {
		var o PaymentOrder
		if err := rows.Scan(&o.ID, &o.Status); err != nil {
			return nil, err
		}
		out = append(out, &o)
	}
	return out, rows.Err()
}
