//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/service/ticket"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func runM3SubsiteHandlerReqWithParams(handlerFn gin.HandlerFunc, sub *service.Subsite, method, target string, body any, params gin.Params) *httptest.ResponseRecorder {
	var raw []byte
	if body != nil {
		raw, _ = json.Marshal(body)
	}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(method, target, bytes.NewReader(raw))
	if body != nil {
		c.Request.Header.Set("Content-Type", "application/json")
	}
	c.Params = params
	c.Set(middleware2.ContextKeySubsiteOwnerSubsite, sub)
	c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: sub.OwnerUserID})
	handlerFn(c)
	return w
}

type m3HandlerOrderRepo struct {
	*m1StubSubsiteRepo
	mu         sync.Mutex
	orders     map[int64]*service.SubsitePaymentOrderSummary
	lastFilter service.SubsiteOrderFilter
	usersList  []service.SubsiteUserSummary
	previews   map[int64]*service.SubsiteUserClawbackPreview
	seenKeys   map[string]string
}

func (r *m3HandlerOrderRepo) ListSubsiteUsers(_ context.Context, _ int64, filter service.SubsiteUserFilter) ([]service.SubsiteUserSummary, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]service.SubsiteUserSummary(nil), r.usersList...), &pagination.PaginationResult{
		Total:    int64(len(r.usersList)),
		Page:     filter.Page,
		PageSize: filter.Limit(),
	}, nil
}

func (r *m3HandlerOrderRepo) GetSubsiteUserByID(_ context.Context, _ int64, userID int64) (*service.SubsiteUserSummary, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.usersList {
		if r.usersList[i].ID == userID {
			cp := r.usersList[i]
			return &cp, nil
		}
	}
	return nil, service.ErrSubsiteUserNotMember
}

func (r *m3HandlerOrderRepo) ListSubsitePaymentOrders(_ context.Context, subsiteID int64, filter service.SubsiteOrderFilter) ([]service.SubsitePaymentOrderSummary, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lastFilter = filter
	out := make([]service.SubsitePaymentOrderSummary, 0)
	for _, o := range r.orders {
		if o.SubsiteID == nil || *o.SubsiteID != subsiteID {
			continue
		}
		if filter.Status != "" && !strings.EqualFold(o.Status, filter.Status) {
			continue
		}
		if filter.PaymentType != "" && o.PaymentType != filter.PaymentType {
			continue
		}
		if filter.OrderType != "" && o.OrderType != filter.OrderType {
			continue
		}
		out = append(out, *o)
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: filter.Page, PageSize: filter.Limit()}, nil
}

func (r *m3HandlerOrderRepo) GetSubsitePaymentOrderByID(_ context.Context, subsiteID, ownerUserID, orderID int64) (*service.SubsitePaymentOrderSummary, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	o, ok := r.orders[orderID]
	if !ok || o.SubsiteID == nil || *o.SubsiteID != subsiteID || o.UserRole == service.RoleAdmin || o.UserID == ownerUserID {
		return nil, service.ErrSubsiteOrderNotFound
	}
	cp := *o
	return &cp, nil
}

func (r *m3HandlerOrderRepo) GetSubsiteUserClawbackPreview(_ context.Context, subsiteID, ownerUserID, userID int64) (*service.SubsiteUserClawbackPreview, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if userID == ownerUserID {
		return nil, service.ErrSubsiteUserNotMember
	}
	p, ok := r.previews[userID]
	if !ok {
		return nil, service.ErrSubsiteUserNotMember
	}
	cp := *p
	return &cp, nil
}

func (r *m3HandlerOrderRepo) ClawbackUserBonusAtomic(_ context.Context, input service.SubsiteBonusClawbackAtomicInput) (*service.SubsiteBonusClawbackResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.previews[input.TargetUserID]
	if !ok {
		return nil, service.ErrSubsiteUserNotMember
	}
	if prev, exists := r.seenKeys[input.IdempotencyKey]; exists {
		if prev != "bonus:"+input.Reason {
			return nil, infraerrors.Conflict("CLAWBACK_IDEMPOTENCY_CONFLICT", "conflict")
		}
		return &service.SubsiteBonusClawbackResult{
			UserID:           input.TargetUserID,
			DeductedAmount:   10,
			BeforeBalance:    p.BonusBalance + 10,
			AfterBalance:     p.BonusBalance,
			ZeroOut:          input.ZeroOut,
			IdempotentReplay: true,
		}, nil
	}
	amt, _ := input.Amount.Float64()
	if input.ZeroOut {
		amt = p.BonusBalance
	}
	if amt <= 0 || amt > p.BonusBalance {
		return nil, infraerrors.BadRequest("INSUFFICIENT_BONUS_BALANCE", "insufficient bonus")
	}
	before := p.BonusBalance
	p.BonusBalance -= amt
	r.seenKeys[input.IdempotencyKey] = "bonus:" + input.Reason
	return &service.SubsiteBonusClawbackResult{
		UserID:           input.TargetUserID,
		DeductedAmount:   amt,
		BeforeBalance:    before,
		AfterBalance:     p.BonusBalance,
		ZeroOut:          input.ZeroOut,
		IdempotentReplay: false,
	}, nil
}

func (r *m3HandlerOrderRepo) ClawbackUserBalanceAtomic(_ context.Context, input service.SubsiteBalanceClawbackAtomicInput) (*service.SubsiteBalanceClawbackResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	p, ok := r.previews[input.TargetUserID]
	if !ok {
		return nil, service.ErrSubsiteUserNotMember
	}
	if prev, exists := r.seenKeys[input.IdempotencyKey]; exists {
		if prev != "balance:"+input.Reason {
			return nil, infraerrors.Conflict("CLAWBACK_IDEMPOTENCY_CONFLICT", "conflict")
		}
		return &service.SubsiteBalanceClawbackResult{
			UserID:                  input.TargetUserID,
			DeductedAmount:          15,
			BeforeBalance:           p.UserBalance,
			AfterBalance:            p.UserBalance,
			TargetSpendableBalance:  p.AvailableBalance,
			DebtOffset:              5,
			OwnerRefunded:           10,
			OwnerNetFundedRemaining: p.OwnerNetFunded,
			MaxDeductibleRemaining:  p.MaxBalanceClawback,
			IdempotentReplay:        true,
		}, nil
	}
	amt, _ := input.Amount.Float64()
	if amt <= 0 || amt > p.MaxBalanceClawback {
		return nil, infraerrors.BadRequest("CLAWBACK_EXCEEDS_MAX_DEDUCTIBLE", "exceeds max")
	}
	before := p.UserBalance
	debtOff := amt
	if p.OwnerDebtBalance < debtOff {
		debtOff = p.OwnerDebtBalance
	}
	ownerRef := amt - debtOff
	p.UserBalance -= amt
	p.AvailableBalance -= amt
	p.OwnerNetFunded -= amt
	p.MaxBalanceClawback -= amt
	p.OwnerDebtBalance -= debtOff
	r.seenKeys[input.IdempotencyKey] = "balance:" + input.Reason
	return &service.SubsiteBalanceClawbackResult{
		UserID:                  input.TargetUserID,
		DeductedAmount:          amt,
		BeforeBalance:           before,
		AfterBalance:            p.UserBalance,
		TargetSpendableBalance:  p.AvailableBalance,
		DebtOffset:              debtOff,
		OwnerRefunded:           ownerRef,
		OwnerNetFundedRemaining: p.OwnerNetFunded,
		MaxDeductibleRemaining:  p.MaxBalanceClawback,
		IdempotentReplay:        false,
	}, nil
}

type m3HandlerPaymentStub struct {
	mu          sync.Mutex
	auditLogs   map[int64][]*service.PaymentAuditLog
	submitFn    func(ctx context.Context, subsiteID, ownerUserID, orderID int64, amount float64, reason, idempotencyKey string) (*service.SubsiteRefundRequestOutcome, error)
	submitCalls int
	seenReqKeys map[string]float64
	orderRepo   *m3HandlerOrderRepo
}

func (p *m3HandlerPaymentStub) GetOrderAuditLogs(_ context.Context, oid int64) ([]*service.PaymentAuditLog, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.auditLogs[oid], nil
}

func (p *m3HandlerPaymentStub) SubmitSubsiteRefundRequest(ctx context.Context, subsiteID, ownerUserID, orderID int64, amount float64, reason, idempotencyKey string) (*service.SubsiteRefundRequestOutcome, error) {
	p.mu.Lock()
	p.submitCalls++
	fn := p.submitFn
	p.mu.Unlock()
	if fn != nil {
		return fn(ctx, subsiteID, ownerUserID, orderID, amount, reason, idempotencyKey)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if prevAmt, exists := p.seenReqKeys[idempotencyKey]; exists {
		if prevAmt != amount {
			return nil, infraerrors.Conflict("REFUND_REQUEST_IDEMPOTENCY_CONFLICT", "conflict")
		}
		ord := p.orderRepo.orders[orderID]
		return &service.SubsiteRefundRequestOutcome{
			Order: &service.PaymentOrder{
				ID:           orderID,
				Status:       service.OrderStatusRefundRequested,
				RefundAmount: ord.RefundAmount,
			},
			IdempotentReplay: true,
		}, nil
	}
	ord := p.orderRepo.orders[orderID]
	if ord.Status == service.OrderStatusRefundRequested {
		return nil, infraerrors.Conflict("REFUND_ALREADY_REQUESTED", "already requested")
	}
	if amount > ord.Amount {
		return nil, infraerrors.BadRequest("REFUND_AMOUNT_EXCEEDS_REMAINING", "exceeds remaining")
	}
	now := time.Now().UTC()
	by := "subsite_owner"
	ord.Status = service.OrderStatusRefundRequested
	ord.RefundAmount = amount
	ord.RefundDecision = "pending"
	ord.RefundRequestedAt = &now
	ord.RefundRequestReason = &reason
	ord.RefundRequestedBy = &by
	ord.ActiveRequestAuditID = 9001
	p.seenReqKeys[idempotencyKey] = amount
	return &service.SubsiteRefundRequestOutcome{
		Order: &service.PaymentOrder{
			ID:                  orderID,
			Status:              ord.Status,
			RefundAmount:        ord.RefundAmount,
			RefundRequestedAt:   ord.RefundRequestedAt,
			RefundRequestReason: ord.RefundRequestReason,
			RefundRequestedBy:   ord.RefundRequestedBy,
		},
		IdempotentReplay: false,
		RequestAuditID:   9001,
	}, nil
}

func newM3HandlerTestSetup(t *testing.T) (*SubsiteAdminHandler, *m3HandlerOrderRepo, *m3HandlerPaymentStub, *m1StubUsageRepo, *service.Subsite) {
	t.Helper()
	gin.SetMode(gin.TestMode)

	subID := int64(7)
	ownerID := int64(50)
	sub := &service.Subsite{
		ID:          subID,
		OwnerUserID: ownerID,
		Status:      service.SubsiteStatusActive,
		SiteName:    "M3 Sub",
	}
	baseRepo := &m1StubSubsiteRepo{
		r1r2HandlerSubsiteRepo: &r1r2HandlerSubsiteRepo{
			subsites: map[int64]*service.Subsite{subID: sub},
		},
		groupCfgs: make(map[int64]service.SubsiteGroupConfig),
		tickets:   make(map[int64]*ticket.Ticket),
	}
	now := time.Now().UTC()
	bal := 120.5
	otherSubID := int64(99)
	rejReason := "prior rejected"
	orderRepo := &m3HandlerOrderRepo{
		m1StubSubsiteRepo: baseRepo,
		seenKeys:          make(map[string]string),
		usersList: []service.SubsiteUserSummary{
			{
				ID:                    101,
				Email:                 "alice@sub.test",
				Username:              "Alice",
				Status:                service.StatusActive,
				Balance:               bal,
				BonusBalance:          25.0,
				OwnerNetFunded:        35.0,
				MaxRefundableClawback: 35.0,
				MaxBalanceClawback:    35.0,
				TotalSpent:            42.5,
				TotalRecharged:        60.0,
				FundingBreakdown: service.SubsiteUserFundingBreakdown{
					OwnerTransferIn:  30.0,
					OwnerRedeemIn:    15.0,
					OwnerClawbackOut: 10.0,
					OwnerNetFunded:   35.0,
					UserRecharged:    45.0,
					TotalFunded:      90.0,
				},
				SubsiteID: subID,
				CreatedAt: now,
			},
		},
		previews: map[int64]*service.SubsiteUserClawbackPreview{
			101: {
				UserID:             101,
				UserEmail:          "alice@sub.test",
				Username:           "Alice",
				BonusBalance:       25.0,
				UserBalance:        50.0,
				UnsettledBalance:   10.0,
				AvailableBalance:   40.0,
				OwnerNetFunded:     35.0,
				MaxBalanceClawback: 35.0,
				OwnerDebtBalance:   5.0,
			},
		},
		orders: map[int64]*service.SubsitePaymentOrderSummary{
			801: {
				ID:                        801,
				SubsiteID:                 &subID,
				UserID:                    101,
				UserEmail:                 "alice@sub.test",
				UserName:                  "Alice",
				OutTradeNo:                "sub2_801",
				OrderType:                 "balance",
				PaymentType:               "alipay",
				Currency:                  "CNY",
				Amount:                    100,
				PayAmount:                 100,
				FeeRate:                   0,
				Status:                    service.OrderStatusCompleted,
				SettledRefundAmount:       0,
				RefundDecision:            "rejected",
				RefundRejectedAt:          &now,
				RefundRejectReason:        &rejReason,
				ExpiresAt:                 now.Add(time.Hour),
				PaidAt:                    &now,
				CompletedAt:               &now,
				CreatedAt:                 now,
				SubsiteCommissionReversed: 3.25,
				UserBalance:               &bal,
				UserRole:                  service.RoleUser,
			},
			802: {
				ID:          802,
				SubsiteID:   &otherSubID,
				UserID:      202,
				UserEmail:   "bob@other.test",
				OutTradeNo:  "sub2_802",
				OrderType:   "balance",
				PaymentType: "stripe",
				Currency:    "USD",
				Amount:      50,
				PayAmount:   50,
				Status:      service.OrderStatusCompleted,
				ExpiresAt:   now.Add(time.Hour),
				CreatedAt:   now,
				UserRole:    service.RoleUser,
			},
		},
	}

	payStub := &m3HandlerPaymentStub{
		orderRepo:   orderRepo,
		seenReqKeys: make(map[string]float64),
		auditLogs: map[int64][]*service.PaymentAuditLog{
			801: {
				{
					ID:        1,
					OrderID:   "801",
					Action:    "ORDER_PAID",
					Operator:  "alipay",
					Detail:    `{"tradeNo":"ali_secret_trade_801","paidAmount":100,"expectedProvider":"alipay","inviterID":999}`,
					CreatedAt: now,
				},
				{
					ID:        2,
					OrderID:   "801",
					Action:    "REFUND_REJECTED",
					Operator:  "admin",
					Detail:    `{"adminId":1,"reason":"prior rejected","error":"raw err"}`,
					CreatedAt: now,
				},
			},
		},
	}

	userRepo := &r1r2HandlerUserRepo{users: map[int64]*service.User{
		ownerID: {ID: ownerID, Role: service.RoleUser, SubsiteID: &subID, Balance: 50},
		101:     {ID: 101, Role: service.RoleUser, SubsiteID: &subID, Balance: bal},
	}}
	settingSvc := service.NewSettingService(&r1r2HandlerSettingRepo{}, &config.Config{})
	subSvc := service.NewSubsiteService(orderRepo, &config.Config{}, settingSvc, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, nil, nil, nil, nil, settingSvc)
	consoleSvc.SetPaymentService(payStub)

	usageRepo := &m1StubUsageRepo{
		logs: []service.UsageLog{
			{ID: 1, UserID: 101, APIKeyID: 1, Model: "gpt-4o", RequestID: "req_1", CreatedAt: now},
		},
		stats: &usagestats.UsageStats{},
	}
	usageSvc := service.NewUsageService(usageRepo, userRepo, nil, nil)

	h := NewSubsiteAdminHandler(consoleSvc)
	h.SetUsageService(usageSvc)
	return h, orderRepo, payStub, usageRepo, sub
}

func TestSubsiteOrders_ListOrdersFiltersAndRedaction(t *testing.T) {
	h, orderRepo, _, _, sub := newM3HandlerTestSetup(t)

	longKeyword := strings.Repeat("k", 150)
	w := runSubsiteHandlerReq(
		h.ListOrders,
		sub,
		http.MethodGet,
		"/api/v1/subsite-admin/orders?status=COMPLETED&payment_type=alipay&order_type=balance&keyword="+longKeyword+"&start_date=2026-12-01&end_date=2026-12-03&timezone=UTC",
		nil,
	)
	require.Equal(t, http.StatusOK, w.Code)
	require.Len(t, []rune(orderRepo.lastFilter.Search), 128)
	require.Equal(t, "alipay", orderRepo.lastFilter.PaymentType)
	require.Equal(t, "balance", orderRepo.lastFilter.OrderType)
	require.NotNil(t, orderRepo.lastFilter.StartTime)
	require.NotNil(t, orderRepo.lastFilter.EndTime)

	var resp struct {
		Code int `json:"code"`
		Data struct {
			Items []map[string]any `json:"items"`
			Total int64            `json:"total"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Equal(t, int64(1), resp.Data.Total)
	require.Len(t, resp.Data.Items, 1)
	item := resp.Data.Items[0]
	require.Equal(t, float64(801), item["id"])
	require.Equal(t, "Alice", item["user_name"])
	require.Equal(t, "balance", item["order_type"])
	require.Equal(t, "rejected", item["refund_decision"])
	require.Equal(t, "prior rejected", item["refund_reject_reason"])
	require.Equal(t, float64(3.25), item["subsite_commission_reversed"])

	body := w.Body.String()
	for _, forbidden := range []string{"provider_instance_id", "provider_key", "provider_snapshot", "payment_trade_no", "pay_url", "qr_code", "recharge_code", "user_notes"} {
		require.NotContains(t, body, forbidden)
	}

	wBadDate := runSubsiteHandlerReq(h.ListOrders, sub, http.MethodGet, "/api/v1/subsite-admin/orders?start_date=2026-12-05&end_date=2026-12-01", nil)
	require.Equal(t, http.StatusBadRequest, wBadDate.Code)

	// Keyset cursor pagination validation & passthrough.
	wOnlyTime := runSubsiteHandlerReq(h.ListOrders, sub, http.MethodGet, "/api/v1/subsite-admin/orders?before_created_at=2026-12-03T12:00:00Z", nil)
	require.Equal(t, http.StatusBadRequest, wOnlyTime.Code)

	wOnlyID := runSubsiteHandlerReq(h.ListOrders, sub, http.MethodGet, "/api/v1/subsite-admin/orders?before_id=801", nil)
	require.Equal(t, http.StatusBadRequest, wOnlyID.Code)

	wBadTime := runSubsiteHandlerReq(h.ListOrders, sub, http.MethodGet, "/api/v1/subsite-admin/orders?before_created_at=not-a-time&before_id=801", nil)
	require.Equal(t, http.StatusBadRequest, wBadTime.Code)

	wBadID := runSubsiteHandlerReq(h.ListOrders, sub, http.MethodGet, "/api/v1/subsite-admin/orders?before_created_at=2026-12-03T12:00:00Z&before_id=0", nil)
	require.Equal(t, http.StatusBadRequest, wBadID.Code)

	wCursorOK := runSubsiteHandlerReq(h.ListOrders, sub, http.MethodGet, "/api/v1/subsite-admin/orders?before_created_at=2026-12-03T12:34:56.789123Z&before_id=801", nil)
	require.Equal(t, http.StatusOK, wCursorOK.Code)
	require.NotNil(t, orderRepo.lastFilter.BeforeCreatedAt)
	require.NotNil(t, orderRepo.lastFilter.BeforeID)
	require.Equal(t, int64(801), *orderRepo.lastFilter.BeforeID)
	require.Equal(t, "2026-12-03T12:34:56.789123Z", orderRepo.lastFilter.BeforeCreatedAt.UTC().Format(time.RFC3339Nano))
}

func TestSubsiteOrders_GetOrderDetailAndCrossTenant404(t *testing.T) {
	h, orderRepo, _, _, sub := newM3HandlerTestSetup(t)
	rawErr := "pq: deadlock detected; easypay merchant_key=secret999 dial tcp 10.254.0.2:443"
	orderRepo.orders[801].FailedReason = &rawErr

	w := runM3SubsiteHandlerReqWithParams(h.GetOrderDetail, sub, http.MethodGet, "/api/v1/subsite-admin/orders/801", nil, gin.Params{{Key: "id", Value: "801"}})
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	body := w.Body.String()
	require.Contains(t, body, `"user_balance":120.5`)
	require.Contains(t, body, `"operator":"provider"`)
	require.Contains(t, body, `"operator":"platform_admin"`)
	require.Contains(t, body, `"failed_reason":"Order processing failed"`)
	for _, secret := range []string{"ali_secret_trade_801", "expectedProvider", "inviterID", "adminId", "raw err", "secret999", "10.254.0.2", "deadlock"} {
		require.NotContains(t, body, secret)
	}
	// ListOrders also redacts failed_reason.
	wList := runSubsiteHandlerReq(h.ListOrders, sub, http.MethodGet, "/api/v1/subsite-admin/orders", nil)
	require.Equal(t, http.StatusOK, wList.Code)
	require.Contains(t, wList.Body.String(), `"failed_reason":"Order processing failed"`)
	require.NotContains(t, wList.Body.String(), "secret999")
	require.NotContains(t, wList.Body.String(), "10.254.0.2")

	var detailResp struct {
		Data struct {
			AuditLogs []service.SubsiteOrderAuditLogItem `json:"auditLogs"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &detailResp))
	require.Len(t, detailResp.Data.AuditLogs, 2)
	require.Contains(t, detailResp.Data.AuditLogs[0].Detail, `"paidAmount":100`)

	wForeign := runM3SubsiteHandlerReqWithParams(h.GetOrderDetail, sub, http.MethodGet, "/api/v1/subsite-admin/orders/802", nil, gin.Params{{Key: "id", Value: "802"}})
	require.Equal(t, http.StatusNotFound, wForeign.Code)
}

func TestSubsiteOrders_SubmitOrderRefundRequestHandler(t *testing.T) {
	h, _, payStub, _, sub := newM3HandlerTestSetup(t)

	// 1. Blank reason / missing key / invalid amount -> 400
	wBad := runM3SubsiteHandlerReqWithParams(
		h.SubmitOrderRefundRequest, sub, http.MethodPost,
		"/api/v1/subsite-admin/orders/801/refund-request",
		map[string]any{"amount": 40, "reason": "   ", "idempotency_key": "k1"},
		gin.Params{{Key: "id", Value: "801"}},
	)
	require.Equal(t, http.StatusBadRequest, wBad.Code)
	require.Equal(t, "no-store", wBad.Header().Get("Cache-Control"))
	require.Equal(t, 0, payStub.submitCalls)

	wZero := runM3SubsiteHandlerReqWithParams(
		h.SubmitOrderRefundRequest, sub, http.MethodPost,
		"/api/v1/subsite-admin/orders/801/refund-request",
		map[string]any{"amount": 0, "reason": "bad", "idempotency_key": "k1"},
		gin.Params{{Key: "id", Value: "801"}},
	)
	require.Equal(t, http.StatusBadRequest, wZero.Code)
	require.Contains(t, wZero.Body.String(), "INVALID_AMOUNT")

	// 2. Cross-subsite order -> 404
	wForeign := runM3SubsiteHandlerReqWithParams(
		h.SubmitOrderRefundRequest, sub, http.MethodPost,
		"/api/v1/subsite-admin/orders/802/refund-request",
		map[string]any{"amount": 25, "reason": "foreign", "idempotency_key": "k2"},
		gin.Params{{Key: "id", Value: "802"}},
	)
	require.Equal(t, http.StatusNotFound, wForeign.Code)
	require.Equal(t, 0, payStub.submitCalls)

	// 3. Valid request -> 200 with order REFUND_REQUESTED & idempotent_replay=false
	wOK := runM3SubsiteHandlerReqWithParams(
		h.SubmitOrderRefundRequest, sub, http.MethodPost,
		"/api/v1/subsite-admin/orders/801/refund-request",
		map[string]any{"amount": 40, "reason": "customer request", "idempotency_key": "k-ok-1"},
		gin.Params{{Key: "id", Value: "801"}},
	)
	require.Equal(t, http.StatusOK, wOK.Code)
	require.Equal(t, "no-store", wOK.Header().Get("Cache-Control"))
	require.Contains(t, wOK.Body.String(), `"status":"REFUND_REQUESTED"`)
	require.Contains(t, wOK.Body.String(), `"active_refund_request_audit_id":9001`)
	require.Contains(t, wOK.Body.String(), `"idempotent_replay":false`)

	// 4. Replay same key -> 200 idempotent_replay=true
	wReplay := runM3SubsiteHandlerReqWithParams(
		h.SubmitOrderRefundRequest, sub, http.MethodPost,
		"/api/v1/subsite-admin/orders/801/refund-request",
		map[string]any{"amount": 40, "reason": "customer request", "idempotency_key": "k-ok-1"},
		gin.Params{{Key: "id", Value: "801"}},
	)
	require.Equal(t, http.StatusOK, wReplay.Code)
	require.Contains(t, wReplay.Body.String(), `"idempotent_replay":true`)

	// 5. Conflicting params on same key -> 409
	wConflict := runM3SubsiteHandlerReqWithParams(
		h.SubmitOrderRefundRequest, sub, http.MethodPost,
		"/api/v1/subsite-admin/orders/801/refund-request",
		map[string]any{"amount": 30, "reason": "customer request", "idempotency_key": "k-ok-1"},
		gin.Params{{Key: "id", Value: "801"}},
	)
	require.Equal(t, http.StatusConflict, wConflict.Code)
	require.Contains(t, wConflict.Body.String(), "REFUND_REQUEST_IDEMPOTENCY_CONFLICT")
}

func TestSubsiteUsers_ClawbackHandlersAndEnrichedDTO(t *testing.T) {
	h, _, _, _, sub := newM3HandlerTestSetup(t)

	// 1. ListUsers & GetUser include bonus_balance, owner_net_funded, max_balance_clawback, and funding_breakdown
	wList := runSubsiteHandlerReq(h.ListUsers, sub, http.MethodGet, "/api/v1/subsite-admin/users", nil)
	require.Equal(t, http.StatusOK, wList.Code)
	require.Contains(t, wList.Body.String(), `"bonus_balance":25`)
	require.Contains(t, wList.Body.String(), `"owner_net_funded":35`)
	require.Contains(t, wList.Body.String(), `"max_refundable_clawback":35`)
	require.Contains(t, wList.Body.String(), `"max_balance_clawback":35`)
	require.Contains(t, wList.Body.String(), `"total_spent":42.5`)
	require.Contains(t, wList.Body.String(), `"total_recharged":60`)
	require.Contains(t, wList.Body.String(), `"funding_breakdown":{"owner_transfer_in":30,"owner_redeem_in":15,"owner_clawback_out":10,"owner_net_funded":35,"user_recharged":45,"total_funded":90}`)

	wGet := runM3SubsiteHandlerReqWithParams(h.GetUser, sub, http.MethodGet, "/api/v1/subsite-admin/users/101", nil, gin.Params{{Key: "id", Value: "101"}})
	require.Equal(t, http.StatusOK, wGet.Code)
	require.Contains(t, wGet.Body.String(), `"bonus_balance":25`)
	require.Contains(t, wGet.Body.String(), `"funding_breakdown":{"owner_transfer_in":30,"owner_redeem_in":15,"owner_clawback_out":10,"owner_net_funded":35,"user_recharged":45,"total_funded":90}`)

	// 2. Preview endpoint
	wPrev := runM3SubsiteHandlerReqWithParams(h.GetUserClawbackPreview, sub, http.MethodGet, "/api/v1/subsite-admin/users/101/clawback-preview", nil, gin.Params{{Key: "id", Value: "101"}})
	require.Equal(t, http.StatusOK, wPrev.Code)
	require.Equal(t, "no-store", wPrev.Header().Get("Cache-Control"))
	require.Contains(t, wPrev.Body.String(), `"max_balance_clawback":35`)
	require.Contains(t, wPrev.Body.String(), `"owner_debt_balance":5`)

	wPrevForeign := runM3SubsiteHandlerReqWithParams(h.GetUserClawbackPreview, sub, http.MethodGet, "/api/v1/subsite-admin/users/999/clawback-preview", nil, gin.Params{{Key: "id", Value: "999"}})
	require.Equal(t, http.StatusNotFound, wPrevForeign.Code)

	// 3. Bonus clawback
	wBonus := runM3SubsiteHandlerReqWithParams(
		h.ClawbackUserBonus, sub, http.MethodPost,
		"/api/v1/subsite-admin/users/101/bonus-clawback",
		map[string]any{"amount": 10, "zero_out": false, "reason": "bonus cb", "idempotency_key": "cb-b-1"},
		gin.Params{{Key: "id", Value: "101"}},
	)
	require.Equal(t, http.StatusOK, wBonus.Code)
	require.Equal(t, "no-store", wBonus.Header().Get("Cache-Control"))
	require.Contains(t, wBonus.Body.String(), `"deducted_amount":10`)
	require.Contains(t, wBonus.Body.String(), `"after_balance":15`)

	// 4. Balance clawback
	wBal := runM3SubsiteHandlerReqWithParams(
		h.ClawbackUserBalance, sub, http.MethodPost,
		"/api/v1/subsite-admin/users/101/balance-clawback",
		map[string]any{"amount": 15, "reason": "bal cb", "idempotency_key": "cb-u-1"},
		gin.Params{{Key: "id", Value: "101"}},
	)
	require.Equal(t, http.StatusOK, wBal.Code)
	require.Equal(t, "no-store", wBal.Header().Get("Cache-Control"))
	require.Contains(t, wBal.Body.String(), `"debt_offset":5`)
	require.Contains(t, wBal.Body.String(), `"owner_refunded":10`)

	// Exceeding remaining max -> 400 CLAWBACK_EXCEEDS_MAX_DEDUCTIBLE
	wBalOver := runM3SubsiteHandlerReqWithParams(
		h.ClawbackUserBalance, sub, http.MethodPost,
		"/api/v1/subsite-admin/users/101/balance-clawback",
		map[string]any{"amount": 25, "reason": "over", "idempotency_key": "cb-u-over"},
		gin.Params{{Key: "id", Value: "101"}},
	)
	require.Equal(t, http.StatusBadRequest, wBalOver.Code)
	require.Contains(t, wBalOver.Body.String(), "CLAWBACK_EXCEEDS_MAX_DEDUCTIBLE")
}

func TestSubsiteUsage_HardcodedNoExactTotalAndSummaryScope(t *testing.T) {
	h, _, _, usageRepo, sub := newM3HandlerTestSetup(t)

	wList := runSubsiteHandlerReq(h.ListUsage, sub, http.MethodGet, "/api/v1/subsite-admin/usage?exact_total=true", nil)
	require.Equal(t, http.StatusOK, wList.Code)
	usageRepo.mu.Lock()
	exactTotal := usageRepo.lastListQuery.ExactTotal
	usageRepo.mu.Unlock()
	require.False(t, exactTotal, "subsite usage list must ignore exact_total=true and keep ExactTotal=false")

	wStats := runSubsiteHandlerReq(h.GetUsageStats, sub, http.MethodGet, "/api/v1/subsite-admin/usage/stats", nil)
	require.Equal(t, http.StatusOK, wStats.Code)
	usageRepo.mu.Lock()
	statsScope := usageRepo.lastStatsFilt.StatsScope
	statsExact := usageRepo.lastStatsFilt.ExactTotal
	usageRepo.mu.Unlock()
	require.Equal(t, usagestats.StatsScopeSummary, statsScope)
	require.False(t, statsExact)
}

func TestSubsiteUsage_ExportRecordsAuditLog(t *testing.T) {
	h, orderRepo, _, _, sub := newM3HandlerTestSetup(t)
	w := runSubsiteHandlerReq(h.ExportUsage, sub, http.MethodGet, "/api/v1/subsite-admin/usage/export", nil)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.NotEmpty(t, orderRepo.auditLogs)
	last := orderRepo.auditLogs[len(orderRepo.auditLogs)-1]
	require.Equal(t, "subsite.usage.export", last.Action)
	require.Equal(t, "usage", last.TargetType)
	require.Equal(t, "csv", last.TargetID)
	require.Equal(t, 1, last.DetailJSON["rows"])
	require.Equal(t, false, last.DetailJSON["truncated"])
}
