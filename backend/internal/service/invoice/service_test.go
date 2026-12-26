//go:build unit

package invoice

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/domain"
	upstreaminvoice "github.com/Wei-Shaw/sub2api/internal/invoice"
	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func setInvoiceClientForTest(svc *InvoiceService, client *upstreaminvoice.Client) {
	svc.client = client
	svc.allowPrivateForTest = true
}

type memInvoiceSettingRepo struct {
	mu                 sync.RWMutex
	vals               map[string]string
	paymentRateReadErr error
}

func newMemInvoiceSettingRepo() *memInvoiceSettingRepo {
	return &memInvoiceSettingRepo{vals: map[string]string{}}
}

func (r *memInvoiceSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	v, ok := r.vals[key]
	if !ok {
		return "", ErrSettingNotFound
	}
	return v, nil
}

func (r *memInvoiceSettingRepo) Set(_ context.Context, key, value string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.vals[key] = value
	return nil
}

func (r *memInvoiceSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if r.paymentRateReadErr != nil {
		for _, k := range keys {
			if k == SettingBalanceRechargeMult || k == SettingSubscriptionUSDToCNYRate {
				return nil, r.paymentRateReadErr
			}
		}
	}
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.vals[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func (r *memInvoiceSettingRepo) SetMultiple(_ context.Context, settings map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, v := range settings {
		r.vals[k] = v
	}
	return nil
}

func (r *memInvoiceSettingRepo) GetAll(_ context.Context) (map[string]string, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make(map[string]string, len(r.vals))
	for k, v := range r.vals {
		out[k] = v
	}
	return out, nil
}

func (r *memInvoiceSettingRepo) Delete(_ context.Context, key string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.vals, key)
	return nil
}

type fakeAuthInvalidator struct {
	mu      sync.Mutex
	userIDs []int64
}

func (f *fakeAuthInvalidator) InvalidateAuthCacheByUserID(_ context.Context, userID int64) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.userIDs = append(f.userIDs, userID)
}

type invoiceTestSubsiteKey struct{}

func withInvoiceTestSubsite(ctx context.Context, subsiteID int64) context.Context {
	return context.WithValue(ctx, invoiceTestSubsiteKey{}, subsiteID)
}

func newTestInvoiceService(
	repo InvoiceRepository,
	settingRepo SettingRepository,
	onSettingsChanged func(context.Context),
	invalidator *fakeAuthInvalidator,
	encryptionKey payment.EncryptionKey,
) *InvoiceService {
	svc := NewInvoiceService(repo, settingRepo, encryptionKey)
	svc.SetRuntimeHooks(RuntimeHooks{
		SubsiteTenantIDFromContext: func(ctx context.Context) int64 {
			v, _ := ctx.Value(invoiceTestSubsiteKey{}).(int64)
			return v
		},
		OnSettingsChanged: onSettingsChanged,
		OnCommittedBalanceChange: func(ctx context.Context, userID int64, _ string, _ float64) {
			if invalidator != nil {
				invalidator.InvalidateAuthCacheByUserID(ctx, userID)
			}
		},
	})
	return svc
}

type memSubsiteMeta struct {
	Name   string
	Domain string
}

type memInvoiceRepo struct {
	mu                sync.Mutex
	nextID            int64
	userBalance       decimal.Decimal
	userUnsettled     decimal.Decimal
	userSubsiteID     int64
	userSubsiteByID   map[int64]int64
	subsites          map[int64]memSubsiteMeta
	orders            map[int64]InvoiceEligibleOrder
	redeemCodes       map[int64]InvoiceEligibleRedeemCode
	requests          map[int64]*InvoiceRequest
	activeOrders      map[int64]int64 // payment_order_id -> invoice_request_id
	activeRedeemCodes map[int64]int64 // redeem_code_id -> invoice_request_id
	webhookEvents     map[string]bool
}

func newMemInvoiceRepo() *memInvoiceRepo {
	return &memInvoiceRepo{
		nextID:            1,
		userBalance:       decimal.NewFromInt(100),
		userSubsiteByID:   map[int64]int64{},
		subsites:          map[int64]memSubsiteMeta{},
		orders:            map[int64]InvoiceEligibleOrder{},
		redeemCodes:       map[int64]InvoiceEligibleRedeemCode{},
		requests:          map[int64]*InvoiceRequest{},
		activeOrders:      map[int64]int64{},
		activeRedeemCodes: map[int64]int64{},
		webhookEvents:     map[string]bool{},
	}
}

func (m *memInvoiceRepo) resolvedUserSubsiteIDLocked(userID int64) int64 {
	if sid, ok := m.userSubsiteByID[userID]; ok {
		return normalizeSubsiteID(sid)
	}
	return normalizeSubsiteID(m.userSubsiteID)
}

func (m *memInvoiceRepo) WithConfigLock(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

func (m *memInvoiceRepo) GetUserBalanceSnapshot(_ context.Context, userID int64) (decimal.Decimal, decimal.Decimal, int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.userBalance, m.userUnsettled, m.resolvedUserSubsiteIDLocked(userID), nil
}

func (m *memInvoiceRepo) GetByUserAndIdempotencyKey(_ context.Context, userID int64, key string) (*InvoiceRequest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, r := range m.requests {
		if r.UserID == userID && r.IdempotencyKey == key {
			cp := *r
			return &cp, nil
		}
	}
	return nil, nil
}

func (m *memInvoiceRepo) GetOrdersForInvoicePreview(_ context.Context, userID int64, orderIDs []int64) ([]InvoiceEligibleOrder, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []InvoiceEligibleOrder
	for _, id := range orderIDs {
		if o, ok := m.orders[id]; ok && o.UserID == userID {
			o.ActiveInvoiceID = m.activeOrders[id]
			out = append(out, o)
		}
	}
	return out, nil
}

func (m *memInvoiceRepo) GetRedeemCodesForInvoicePreview(_ context.Context, userID int64, redeemCodeIDs []int64) ([]InvoiceEligibleRedeemCode, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var out []InvoiceEligibleRedeemCode
	for _, id := range redeemCodeIDs {
		if rc, ok := m.redeemCodes[id]; ok && rc.HasUsedBy && rc.UserID == userID {
			rc.ActiveInvoiceID = m.activeRedeemCodes[id]
			out = append(out, rc)
		}
	}
	return out, nil
}

func (m *memInvoiceRepo) CreateInvoiceRequestAtomic(_ context.Context, input CreateInvoiceRequestAtomicInput) (*InvoiceRequest, float64, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	userSubsiteID := m.resolvedUserSubsiteIDLocked(input.UserID)
	if input.RequestSubsiteID > 0 && userSubsiteID != input.RequestSubsiteID {
		return nil, 0, false, ErrInvoiceDisabled
	}
	if input.IdempotencyKey != "" {
		for _, r := range m.requests {
			if r.UserID == input.UserID && r.IdempotencyKey == input.IdempotencyKey {
				if !SameInvoiceIdempotencyPayloadItemsWithOptions(r, input.PaymentOrderIDs, input.RedeemCodeIDs, input.BuyerName, input.BuyerTaxID, input.Category, input.Seller, input.TaxRate, input.ItemName, input.ItemNameOmitted, input.Specification, input.Unit, input.Remark, input.IncludeFee) {
					return nil, 0, false, ErrInvoiceIdempConflict
				}
				cp := *r
				return &cp, 0, true, nil
			}
		}
	}
	orders := make([]InvoiceEligibleOrder, 0, len(input.PaymentOrderIDs))
	for _, id := range input.PaymentOrderIDs {
		if m.activeOrders[id] > 0 {
			return nil, 0, false, ErrInvoiceOrderAlreadyUsed
		}
		o, ok := m.orders[id]
		if !ok {
			return nil, 0, false, ErrUserNotFound
		}
		if normalizeSubsiteID(o.SubsiteID) != userSubsiteID {
			return nil, 0, false, ErrInvoiceDisabled
		}
		orders = append(orders, o)
	}

	rate := RedeemInvoiceBalanceRate{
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
	type memRedeem struct {
		rc     InvoiceEligibleRedeemCode
		payCNY decimal.Decimal
	}
	redeemRecs := make([]memRedeem, 0, len(input.RedeemCodeIDs))
	redeemFeeItems := make([]InvoiceEligibleOrder, 0, len(input.RedeemCodeIDs))
	for _, id := range input.RedeemCodeIDs {
		if m.activeRedeemCodes[id] > 0 {
			return nil, 0, false, ErrInvoiceOrderAlreadyUsed
		}
		rc, ok := m.redeemCodes[id]
		if !ok {
			return nil, 0, false, ErrUserNotFound
		}
		rc.ActiveInvoiceID = m.activeRedeemCodes[id]
		payCNY, vErr := ValidateRedeemCodeForInvoice(input.UserID, userSubsiteID, rc, rate, true)
		if vErr != nil {
			return nil, 0, false, vErr
		}
		redeemRecs = append(redeemRecs, memRedeem{rc: rc, payCNY: payCNY})
		redeemFeeItems = append(redeemFeeItems, InvoiceEligibleOrder{
			ID:         rc.ID,
			UserID:     rc.UserID,
			OutTradeNo: rc.CodeDisplay,
			OrderType:  payment.OrderTypeBalance,
			Amount:     rc.Value,
			PayAmount:  payCNY,
		})
	}

	allItems := make([]InvoiceEligibleOrder, 0, len(orders)+len(redeemFeeItems))
	allItems = append(allItems, orders...)
	allItems = append(allItems, redeemFeeItems...)

	calc, err := ComputeInvoiceFeeWithOptions(allItems, input.UpstreamFeeRate, input.SurchargeFeeRate, input.OverrideCNYRate, input.IncludeFee)
	if err != nil {
		return nil, 0, false, err
	}
	avail := m.userBalance.Sub(m.userUnsettled)
	if avail.LessThan(calc.FeeBalanceAmount) {
		return nil, 0, false, ErrInvoiceDisabled
	}
	id := m.nextID
	m.nextID++
	baseAmt, _ := calc.BaseAmountCNY.Float64()
	invAmt, _ := calc.InvoiceAmountCNY.Float64()
	credTot, _ := calc.CreditedAmountTotal.Float64()
	feeCNY, _ := calc.FeeAmountCNY.Float64()
	feeBal, _ := calc.FeeBalanceAmount.Float64()
	upRate, _ := calc.UpstreamFeeRate.Float64()
	surRate, _ := calc.SurchargeFeeRate.Float64()
	usrRate, _ := calc.UserFeeRate.Float64()
	convRate, _ := calc.CNYToBalanceRate.Float64()

	req := &InvoiceRequest{
		ID:                  id,
		InvoiceNo:           input.InvoiceNo,
		UserID:              input.UserID,
		IdempotencyKey:      input.IdempotencyKey,
		Status:              InvoiceStatusPendingReview,
		RedFlushStatus:      InvoiceRedFlushNone,
		OrderCount:          len(allItems),
		BaseAmountCNY:       baseAmt,
		InvoiceAmountCNY:    invAmt,
		CreditedAmountTotal: credTot,
		IncludeFee:          calc.IncludeFee,
		UpstreamFeeRate:     upRate,
		SurchargeFeeRate:    surRate,
		UserFeeRate:         usrRate,
		CNYToBalanceRate:    convRate,
		FeeAmountCNY:        feeCNY,
		FeeBalanceAmount:    feeBal,
		FeeDeducted:         calc.FeeBalanceAmount.GreaterThan(decimal.Zero),
		BuyerName:           input.BuyerName,
		BuyerTaxID:          input.BuyerTaxID,
		Category:            input.Category,
		Seller:              input.Seller,
		TaxRate:             input.TaxRate,
		ItemName:            input.ItemName,
		Specification:       input.Specification,
		Unit:                input.Unit,
		Remark:              input.Remark,
	}
	linkedOrders := make([]InvoiceRequestOrder, 0, len(orders))
	for _, o := range orders {
		m.activeOrders[o.ID] = id
		payF, _ := o.PayAmount.Round(2).Float64()
		credF, _ := o.Amount.Round(8).Float64()
		linkedOrders = append(linkedOrders, InvoiceRequestOrder{
			InvoiceRequestID:    id,
			PaymentOrderID:      o.ID,
			UserID:              input.UserID,
			OrderOutTradeNo:     o.OutTradeNo,
			OrderType:           o.OrderType,
			OrderPayAmountCNY:   payF,
			OrderCreditedAmount: credF,
			Active:              true,
		})
	}
	linkedRedeem := make([]InvoiceRequestRedeemItem, 0, len(redeemRecs))
	for _, rec := range redeemRecs {
		m.activeRedeemCodes[rec.rc.ID] = id
		payF, _ := rec.payCNY.Round(2).Float64()
		credF, _ := rec.rc.Value.Round(8).Float64()
		linkedRedeem = append(linkedRedeem, InvoiceRequestRedeemItem{
			InvoiceRequestID:   id,
			RedeemCodeID:       rec.rc.ID,
			UserID:             input.UserID,
			CodeDisplay:        rec.rc.CodeDisplay,
			RedeemType:         rec.rc.Type,
			ItemPayAmountCNY:   payF,
			ItemCreditedAmount: credF,
			Active:             true,
		})
	}
	req.Orders = linkedOrders
	req.RedeemItems = linkedRedeem
	req.UpdatedAt = time.Now()
	m.userBalance = m.userBalance.Sub(calc.FeeBalanceAmount)
	m.requests[id] = req
	cp := *req
	return &cp, -feeBal, false, nil
}

func (m *memInvoiceRepo) ClaimForApproveSubmit(_ context.Context, id, adminID int64, allowRetry bool) (*InvoiceRequest, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, ok := m.requests[id]
	if !ok {
		return nil, false, ErrUserNotFound
	}
	fromUnknown := r.Status == InvoiceStatusUnknown
	if r.Status != InvoiceStatusPendingReview && (!allowRetry || !fromUnknown) {
		return nil, false, ErrInvoiceOrderAlreadyUsed
	}
	r.Status = InvoiceStatusSubmitting
	if adminID > 0 {
		adminCopy := adminID
		r.ReviewedBy = &adminCopy
	}
	now := time.Now()
	if r.ReviewedAt == nil {
		r.ReviewedAt = &now
	}
	r.UpdatedAt = now
	cp := *r
	return &cp, fromUnknown, nil
}

func (m *memInvoiceRepo) RevertSubmittingToPendingReview(_ context.Context, id int64, expectedUpdatedAt time.Time, lastError string) (*InvoiceRequest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.requests[id]
	if r.Status != InvoiceStatusSubmitting || !r.UpdatedAt.Equal(expectedUpdatedAt) {
		return nil, nil
	}
	r.Status = InvoiceStatusPendingReview
	if r.ReviewedBy == nil {
		r.ReviewedAt = nil
	}
	r.LastError = lastError
	r.UpdatedAt = time.Now()
	cp := *r
	return &cp, nil
}

func (m *memInvoiceRepo) RevertUnknownToPendingReview(_ context.Context, id int64, expectedUpdatedAt time.Time, lastError string) (*InvoiceRequest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.requests[id]
	if r.Status != InvoiceStatusUnknown || strings.TrimSpace(r.UpstreamInvoiceID) != "" || !r.UpdatedAt.Equal(expectedUpdatedAt) {
		return nil, nil
	}
	r.Status = InvoiceStatusPendingReview
	if r.ReviewedBy == nil {
		r.ReviewedAt = nil
	}
	r.LastError = lastError
	r.UpdatedAt = time.Now()
	cp := *r
	return &cp, nil
}

func (m *memInvoiceRepo) MarkSubmittingUnknown(_ context.Context, id int64, expectedUpdatedAt *time.Time, lastError string) (*InvoiceRequest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.requests[id]
	if r.Status != InvoiceStatusSubmitting {
		return nil, nil
	}
	if expectedUpdatedAt != nil && !expectedUpdatedAt.IsZero() && !r.UpdatedAt.Equal(*expectedUpdatedAt) {
		return nil, nil
	}
	r.Status = InvoiceStatusUnknown
	r.LastError = lastError
	r.UpdatedAt = time.Now()
	cp := *r
	return &cp, nil
}

func (m *memInvoiceRepo) RejectPendingRequestAtomic(_ context.Context, id, adminID int64, reason string) (*InvoiceRequest, float64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.requests[id]
	r.Status = InvoiceStatusRejected
	r.ReviewedBy = &adminID
	r.RejectReason = reason
	var refund float64
	if r.FeeDeducted && !r.FeeRefunded {
		r.FeeRefunded = true
		refund = r.FeeBalanceAmount
		m.userBalance = m.userBalance.Add(decimal.NewFromFloat(refund))
	}
	for oid, rid := range m.activeOrders {
		if rid == id {
			delete(m.activeOrders, oid)
		}
	}
	for rcid, rid := range m.activeRedeemCodes {
		if rid == id {
			delete(m.activeRedeemCodes, rcid)
		}
	}
	for i := range r.RedeemItems {
		r.RedeemItems[i].Active = false
	}
	cp := *r
	return &cp, refund, nil
}

func (m *memInvoiceRepo) ApplyUpstreamStateAtomic(_ context.Context, input ApplyUpstreamStateInput) (*InvoiceRequest, float64, bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if input.WebhookEventID != "" {
		if m.webhookEvents[input.WebhookEventID] {
			return nil, 0, true, nil
		}
		m.webhookEvents[input.WebhookEventID] = true
	}
	var target *InvoiceRequest
	if input.RequestID > 0 {
		target = m.requests[input.RequestID]
	} else {
		for _, r := range m.requests {
			if r.InvoiceNo == input.InvoiceNo {
				target = r
				break
			}
		}
	}
	if target == nil {
		return nil, 0, true, nil
	}
	if input.WebhookSequence > 0 && target.LastWebhookSequence >= input.WebhookSequence {
		cp := *target
		return &cp, 0, true, nil
	}
	if input.WebhookSequence > target.LastWebhookSequence {
		target.LastWebhookSequence = input.WebhookSequence
	}
	if input.UpstreamStatus != "" {
		target.Status = input.UpstreamStatus
		target.UpstreamStatus = input.UpstreamStatus
	}
	if input.RedFlushStatus != "" {
		if target.RedFlushStatus != InvoiceRedFlushCompleted {
			target.RedFlushStatus = input.RedFlushStatus
		}
	}
	target.UpstreamRefunded = target.UpstreamRefunded || input.UpstreamRefunded
	target.Downloadable = input.Downloadable && target.RedFlushStatus != InvoiceRedFlushCompleted
	target.UpstreamInvoiceID = input.UpstreamInvoiceID
	if input.UpstreamChargeCNY.GreaterThan(decimal.Zero) {
		target.UpstreamChargeCNY, _ = input.UpstreamChargeCNY.Round(2).Float64()
	}
	var refund float64
	isCancelledOrRejected := target.Status == InvoiceStatusCancelled || target.Status == InvoiceStatusRejected
	isRedFlushed := target.RedFlushStatus == InvoiceRedFlushCompleted
	isReleased := isCancelledOrRejected || isRedFlushed
	if isReleased {
		shouldRefundFee := isCancelledOrRejected || (isRedFlushed && target.UpstreamRefunded)
		if shouldRefundFee && target.FeeDeducted && !target.FeeRefunded {
			target.FeeRefunded = true
			refund = target.FeeBalanceAmount
			m.userBalance = m.userBalance.Add(decimal.NewFromFloat(refund))
		}
		for oid, rid := range m.activeOrders {
			if rid == target.ID {
				delete(m.activeOrders, oid)
			}
		}
		for rcid, rid := range m.activeRedeemCodes {
			if rid == target.ID {
				delete(m.activeRedeemCodes, rcid)
			}
		}
		for i := range target.RedeemItems {
			target.RedeemItems[i].Active = false
		}
	}
	cp := *target
	return &cp, refund, false, nil
}

func (m *memInvoiceRepo) GetByID(_ context.Context, id int64) (*InvoiceRequest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cp := *m.requests[id]
	return &cp, nil
}

func (m *memInvoiceRepo) GetByUserAndID(_ context.Context, userID, id int64) (*InvoiceRequest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	r := m.requests[id]
	if r == nil || r.UserID != userID {
		return nil, ErrUserNotFound
	}
	cp := *r
	return &cp, nil
}

func (m *memInvoiceRepo) EnrichSubsiteAttribution(_ context.Context, items []*InvoiceRequest) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, it := range items {
		if it == nil {
			continue
		}
		sid := m.resolvedUserSubsiteIDLocked(it.UserID)
		if sid > 0 {
			meta := m.subsites[sid]
			it.SubsiteID = sid
			it.SubsiteName = meta.Name
			it.SubsiteDomain = meta.Domain
		} else {
			it.SubsiteID = 0
			it.SubsiteName = ""
			it.SubsiteDomain = ""
		}
	}
	return nil
}

func (m *memInvoiceRepo) List(_ context.Context, params InvoiceListParams) (*InvoiceListResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	src := strings.ToLower(strings.TrimSpace(params.Source))
	items := make([]InvoiceRequest, 0, len(m.requests))
	for _, r := range m.requests {
		if params.UserID > 0 && r.UserID != params.UserID {
			continue
		}
		sid := m.resolvedUserSubsiteIDLocked(r.UserID)
		if src == "main" && sid > 0 {
			continue
		}
		if src == "subsite" && sid <= 0 {
			continue
		}
		if params.SubsiteID > 0 && sid != params.SubsiteID {
			continue
		}
		cp := *r
		if params.IncludeSubsiteMeta && sid > 0 {
			meta := m.subsites[sid]
			cp.SubsiteID = sid
			cp.SubsiteName = meta.Name
			cp.SubsiteDomain = meta.Domain
		}
		items = append(items, cp)
	}
	return &InvoiceListResult{Items: items, Total: int64(len(items))}, nil
}

func (m *memInvoiceRepo) GetActiveOrderInvoiceMap(_ context.Context, userID int64, orderIDs []int64) (map[int64]OrderInvoiceSummary, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[int64]OrderInvoiceSummary)
	for _, oid := range orderIDs {
		if rid := m.activeOrders[oid]; rid > 0 {
			if req := m.requests[rid]; req != nil && req.UserID == userID {
				out[oid] = OrderInvoiceSummary{
					InvoiceRequestID: req.ID,
					InvoiceNo:        req.InvoiceNo,
					Status:           req.Status,
					RedFlushStatus:   req.RedFlushStatus,
					Downloadable:     req.Downloadable,
				}
			}
		}
	}
	return out, nil
}

func (m *memInvoiceRepo) GetActiveRedeemInvoiceMap(_ context.Context, _ int64, redeemCodeIDs []int64) (map[int64]OrderInvoiceSummary, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make(map[int64]OrderInvoiceSummary)
	for _, rcid := range redeemCodeIDs {
		if rid := m.activeRedeemCodes[rcid]; rid > 0 {
			if req := m.requests[rid]; req != nil {
				out[rcid] = OrderInvoiceSummary{
					InvoiceRequestID: req.ID,
					InvoiceNo:        req.InvoiceNo,
					Status:           req.Status,
					RedFlushStatus:   req.RedFlushStatus,
					Downloadable:     req.Downloadable,
				}
			}
		}
	}
	return out, nil
}

func (m *memInvoiceRepo) HasActiveInvoiceForOrder(_ context.Context, paymentOrderID int64) (bool, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.activeOrders[paymentOrderID] > 0, nil
}

func (m *memInvoiceRepo) CountActiveUpstreamInvoices(_ context.Context) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for _, r := range m.requests {
		switch r.Status {
		case InvoiceStatusSubmitting, InvoiceStatusUnknown, InvoiceStatusQueued, InvoiceStatusPending:
			n++
		}
	}
	return n, nil
}

func (m *memInvoiceRepo) CountUncertainUpstreamInvoices(_ context.Context) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for _, r := range m.requests {
		switch r.Status {
		case InvoiceStatusSubmitting, InvoiceStatusUnknown:
			n++
		}
	}
	return n, nil
}

func TestComputeInvoiceFeePrecisionAndModes(t *testing.T) {
	// Case 1: Multi-order merge, subscription USD->CNY exact ratio (71.50 CNY -> $10 credited), 3% + 1% = 4%.
	orders := []InvoiceEligibleOrder{
		{ID: 1, Amount: decimal.RequireFromString("4.00"), PayAmount: decimal.RequireFromString("28.60")},
		{ID: 2, Amount: decimal.RequireFromString("6.00"), PayAmount: decimal.RequireFromString("42.90")},
	}
	calc, err := ComputeInvoiceFee(orders, decimal.NewFromInt(3), decimal.NewFromInt(1), decimal.Zero)
	require.NoError(t, err)
	require.Equal(t, "71.50", calc.InvoiceAmountCNY.StringFixed(2))
	require.Equal(t, "4.0000", calc.UserFeeRate.StringFixed(4))
	require.Equal(t, "2.86", calc.FeeAmountCNY.StringFixed(2))
	// Multiply before divide yields exact 0.40000000 with zero rounding dust!
	require.Equal(t, "0.40000000", calc.FeeBalanceAmount.StringFixed(8))
	require.False(t, calc.UsedOverrideRate)

	// Case 2: Admin override rate (1 CNY = 0.20 balance units), 6% + 1% = 7% on 500 CNY = 35 CNY -> 7.00 balance.
	calcOverride, err := ComputeInvoiceFee(
		[]InvoiceEligibleOrder{{ID: 3, Amount: decimal.NewFromInt(500), PayAmount: decimal.NewFromInt(500)}},
		decimal.NewFromInt(6),
		decimal.NewFromInt(1),
		decimal.RequireFromString("0.20"),
	)
	require.NoError(t, err)
	require.Equal(t, "35.00", calcOverride.FeeAmountCNY.StringFixed(2))
	require.Equal(t, "7.00000000", calcOverride.FeeBalanceAmount.StringFixed(8))
	require.True(t, calcOverride.UsedOverrideRate)
}

func TestComputeInvoiceFeeSubscriptionOrdersDoNotInflateAutoRate(t *testing.T) {
	// Case 1: Pure subscription order (default SubscriptionUSDToCNYRate=0: Amount=71.50 CNY, PayAmount=71.50 CNY)
	// with auto rate (overrideCNYToBalanceRate=0) must be rejected instead of inferring 1 CNY = 1 USD (~7.15x overcharge).
	subOnly := []InvoiceEligibleOrder{
		{
			ID:        10,
			OrderType: payment.OrderTypeSubscription,
			Amount:    decimal.RequireFromString("71.50"),
			PayAmount: decimal.RequireFromString("71.50"),
		},
	}
	_, err := ComputeInvoiceFee(subOnly, decimal.NewFromInt(3), decimal.NewFromInt(1), decimal.Zero)
	require.ErrorIs(t, err, ErrInvoiceInvalidOrderRatio)

	// Case 2: Pure subscription order succeeds when admin explicitly configures overrideCNYToBalanceRate > 0.
	calcSubOverride, err := ComputeInvoiceFee(
		subOnly,
		decimal.NewFromInt(3),
		decimal.NewFromInt(1),
		decimal.RequireFromString("0.14"),
	)
	require.NoError(t, err)
	require.Equal(t, "71.50", calcSubOverride.InvoiceAmountCNY.StringFixed(2))
	require.Equal(t, "2.86", calcSubOverride.FeeAmountCNY.StringFixed(2))
	require.Equal(t, "0.40040000", calcSubOverride.FeeBalanceAmount.StringFixed(8))
	require.True(t, calcSubOverride.UsedOverrideRate)

	// Case 3: Mixed balance ($10 / 71.50 CNY) + subscription (71.50 CNY / 71.50 CNY) with override=0
	// must derive CNY->Balance strictly from the balance order (10 / 71.50), never mixing CNY Amount into USD.
	mixed := []InvoiceEligibleOrder{
		{
			ID:        11,
			OrderType: payment.OrderTypeBalance,
			Amount:    decimal.RequireFromString("10.00"),
			PayAmount: decimal.RequireFromString("71.50"),
		},
		{
			ID:        12,
			OrderType: payment.OrderTypeSubscription,
			Amount:    decimal.RequireFromString("71.50"),
			PayAmount: decimal.RequireFromString("71.50"),
		},
	}
	calcMixed, err := ComputeInvoiceFee(mixed, decimal.NewFromInt(3), decimal.NewFromInt(1), decimal.Zero)
	require.NoError(t, err)
	require.Equal(t, "143.00", calcMixed.InvoiceAmountCNY.StringFixed(2))
	require.Equal(t, "5.72", calcMixed.FeeAmountCNY.StringFixed(2))
	// 5.72 * 10 / 71.50 = 0.80000000 exact USD balance (not ~3.26 USD).
	require.Equal(t, "0.80000000", calcMixed.FeeBalanceAmount.StringFixed(8))
	require.False(t, calcMixed.UsedOverrideRate)
}

func TestInvoiceConfigEncryptionAndOriginBinding(t *testing.T) {
	settingRepo := newMemInvoiceSettingRepo()
	encKey := payment.EncryptionKey([]byte("0123456789abcdef0123456789abcdef"))
	svc := newTestInvoiceService(newMemInvoiceRepo(), settingRepo, nil, nil, encKey)
	ctx := context.Background()

	// Default disabled, surcharge 1%.
	cfg, err := svc.GetConfig(ctx)
	require.NoError(t, err)
	require.False(t, cfg.Enabled)
	require.Equal(t, 1.0, cfg.FeeSurchargePercent)

	// Cannot enable without base URL & API key.
	tr := true
	_, err = svc.UpdateConfig(ctx, UpdateInvoiceConfigRequest{Enabled: &tr})
	require.Error(t, err)

	// Save valid HTTPS origin + API key -> encrypted at rest.
	baseA := "https://invoice-a.example.com/api/v1/"
	keyA := "test-invoice-key-a"
	cfg, err = svc.UpdateConfig(ctx, UpdateInvoiceConfigRequest{
		Enabled:    &tr,
		APIBaseURL: &baseA,
		APIKey:     &keyA,
	})
	require.NoError(t, err)
	require.True(t, cfg.Enabled)
	require.Equal(t, "https://invoice-a.example.com", cfg.APIBaseURL)
	require.True(t, cfg.APIKeyConfigured)
	storedRaw := settingRepo.vals[SettingKeyInvoiceAPIKey]
	require.True(t, strings.HasPrefix(storedRaw, payment.ProviderConfigCipherPrefix))
	require.NotContains(t, storedRaw, keyA)

	// Float IEEE-754 2-decimal-place surcharges (0.29, 1.15, 2.3) MUST be accepted while 3-DP (1.234) rejected.
	for _, validSur := range []float64{0.29, 1.15, 2.3} {
		v := validSur
		cfg, err = svc.UpdateConfig(ctx, UpdateInvoiceConfigRequest{FeeSurchargePercent: &v})
		require.NoError(t, err, "surcharge %v should pass", validSur)
		require.InDelta(t, validSur, cfg.FeeSurchargePercent, 1e-9)
	}
	badSur := 1.234
	_, err = svc.UpdateConfig(ctx, UpdateInvoiceConfigRequest{FeeSurchargePercent: &badSur})
	require.Error(t, err)

	// Nonzero CNY->balance override that rounds to zero at 8 decimal places or overflows NUMERIC(20,8) MUST be rejected.
	tinyRate := 0.000000001
	_, err = svc.UpdateConfig(ctx, UpdateInvoiceConfigRequest{CNYToBalanceRate: &tinyRate})
	require.Error(t, err)
	hugeRate := 1e12
	_, err = svc.UpdateConfig(ctx, UpdateInvoiceConfigRequest{CNYToBalanceRate: &hugeRate})
	require.Error(t, err)

	// ClearAPIKey=true MUST take precedence over a simultaneous APIKey field when validating enablement.
	clearTrue := true
	newKeyIgnored := "ignored-when-clear-true"
	_, err = svc.UpdateConfig(ctx, UpdateInvoiceConfigRequest{
		Enabled:     &tr,
		ClearAPIKey: &clearTrue,
		APIKey:      &newKeyIgnored,
	})
	require.Error(t, err)

	// Changing origin without supplying a new API key MUST wipe stored API key AND auto-disable invoice_enabled.
	baseB := "https://invoice-b.example.com"
	cfg, err = svc.UpdateConfig(ctx, UpdateInvoiceConfigRequest{
		APIBaseURL: &baseB,
	})
	require.NoError(t, err)
	require.False(t, cfg.Enabled, "origin change clearing credentials must auto-disable invoice_enabled")
	require.False(t, cfg.APIKeyConfigured)
	require.Empty(t, settingRepo.vals[SettingKeyInvoiceAPIKey])
}

func TestInvoiceServiceLifecycleAndSubsiteIsolation(t *testing.T) {
	var (
		mu             sync.Mutex
		failMode       string
		createCount    int
		lastOrderID    string
		syncReturns409 bool
		optionsDown    bool
		decodeErr      error
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		mode := failMode
		sync409 := syncReturns409
		optsDown := optionsDown
		mu.Unlock()

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/options":
			if optsDown {
				w.WriteHeader(http.StatusServiceUnavailable)
				_, _ = w.Write([]byte(`{"error":{"code":"service_unavailable","message":"down"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"rates":{"EXEMPT":3,"6%":10,"13%":17},"tax_rates":{"default_normal":["EXEMPT","6%","13%"],"default_special":["6%","13%"]},"processing_days":"2-3 个工作日"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/invoices":
			var body upstreaminvoice.CreateInvoiceRequest
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				mu.Lock()
				decodeErr = err
				mu.Unlock()
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			mu.Lock()
			createCount++
			lastOrderID = body.OrderID
			mu.Unlock()
			switch mode {
			case "insufficient_balance":
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":{"code":"insufficient_balance","message":"merchant balance too low"},"request_id":"r1"}`))
				return
			case "timeout_502":
				w.WriteHeader(http.StatusBadGateway)
				_, _ = w.Write([]byte(`{"error":{"code":"upstream_error","message":"gateway failed"},"request_id":"r2"}`))
				return
			}
			w.WriteHeader(http.StatusAccepted)
			resp := upstreaminvoice.InvoiceSnapshot{
				ID:             "inv_up_1",
				Request:        body,
				Charge:         "15.00",
				Status:         upstreaminvoice.StatusQueued,
				RedFlushStatus: upstreaminvoice.RedFlushStatusNone,
			}
			_ = json.NewEncoder(w).Encode(resp)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/sync"):
			if sync409 {
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":{"code":"invoice_queued","message":"queued"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"inv_up_1","request":{"order_id":"` + lastOrderID + `"},"charge":"15.00","status":"COMPLETED","downloadable":true,"refunded":false,"red_flush_status":"NONE"}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/invoices/"):
			_, _ = w.Write([]byte(`{"id":"inv_up_1","request":{"order_id":"` + lastOrderID + `"},"charge":"15.00","status":"QUEUED","downloadable":false,"refunded":false,"red_flush_status":"NONE"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/webhook":
			_, _ = w.Write([]byte(`{"url":"https://hook.example.com/api/v1/payment/webhook/invoice","enabled":true,"secret":"whsec_live_test"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	settingRepo := newMemInvoiceSettingRepo()
	repo := newMemInvoiceRepo()
	repo.userBalance = decimal.NewFromInt(100)
	repo.orders[10] = InvoiceEligibleOrder{ID: 10, UserID: 7, OutTradeNo: "ord_10", OrderType: payment.OrderTypeBalance, Status: OrderStatusCompleted, Amount: decimal.NewFromInt(200), PayAmount: decimal.NewFromInt(200), Currency: "CNY"}
	repo.orders[11] = InvoiceEligibleOrder{ID: 11, UserID: 7, OutTradeNo: "ord_11", OrderType: payment.OrderTypeBalance, Status: OrderStatusCompleted, Amount: decimal.NewFromInt(300), PayAmount: decimal.NewFromInt(300), Currency: "CNY"}

	invalidator := &fakeAuthInvalidator{}
	encKey := payment.EncryptionKey([]byte("0123456789abcdef0123456789abcdef"))
	svc := newTestInvoiceService(repo, settingRepo, nil, invalidator, encKey)
	setInvoiceClientForTest(svc, upstreaminvoice.NewClientForTest())

	ctx := context.Background()
	tr := true
	baseURL := srv.URL
	apiKey := "test-upstream-key"
	minAmt := 10.0
	_, err := svc.UpdateConfig(ctx, UpdateInvoiceConfigRequest{
		Enabled:      &tr,
		APIBaseURL:   &baseURL,
		APIKey:       &apiKey,
		MinAmountCNY: &minAmt,
	})
	require.NoError(t, err)

	// Cross-tenant (main-site user on an active subsite host) MUST be rejected with neutral white-label error.
	subsiteCtx := withInvoiceTestSubsite(ctx, 42)
	_, err = svc.GetUserOptions(subsiteCtx, 7)
	require.ErrorIs(t, err, ErrInvoiceDisabled)
	require.NotContains(t, strings.ToLower(err.Error()), "subsite")
	require.NotContains(t, strings.ToLower(err.Error()), "main site")

	// PreviewInvoice rejects non-positive IDs, EPUSDT orders, and below-min amounts.
	_, err = svc.PreviewInvoice(ctx, 7, InvoicePreviewRequest{PaymentOrderIDs: []int64{0}, Category: "normal", Seller: "default", TaxRate: "EXEMPT"})
	require.Error(t, err)
	repo.orders[12] = InvoiceEligibleOrder{ID: 12, UserID: 7, OutTradeNo: "ord_usdt", OrderType: payment.OrderTypeBalance, PaymentType: "epusdt", ProviderKey: "epusdt", Status: OrderStatusCompleted, Amount: decimal.NewFromInt(100), PayAmount: decimal.NewFromInt(100), Currency: "CNY"}
	_, err = svc.PreviewInvoice(ctx, 7, InvoicePreviewRequest{PaymentOrderIDs: []int64{12}, Category: "normal", Seller: "default", TaxRate: "EXEMPT"})
	require.Error(t, err)
	repo.orders[13] = InvoiceEligibleOrder{ID: 13, UserID: 7, OutTradeNo: "ord_small", OrderType: payment.OrderTypeBalance, PaymentType: "alipay", Status: OrderStatusCompleted, Amount: decimal.NewFromInt(5), PayAmount: decimal.NewFromInt(5), Currency: "CNY"}
	_, err = svc.PreviewInvoice(ctx, 7, InvoicePreviewRequest{PaymentOrderIDs: []int64{13}, Category: "normal", Seller: "default", TaxRate: "EXEMPT"})
	require.Error(t, err)

	// SyncUpstreamWebhook fails BEFORE touching upstream when encryption key is missing.
	svcNoKey := newTestInvoiceService(repo, settingRepo, nil, invalidator, nil)
	setInvoiceClientForTest(svcNoKey, upstreaminvoice.NewClientForTest())
	_, err = svcNoKey.SyncUpstreamWebhook(ctx, "https://hook.example.com/api/v1/payment/webhook/invoice", true)
	require.Error(t, err)

	// Main-site user submits merged 2 orders (500 CNY, EXEMPT 3% + 1% = 4% -> 20 balance deducted).
	created, replay, err := svc.SubmitInvoiceRequest(ctx, 7, SubmitInvoiceRequestInput{
		PaymentOrderIDs: []int64{10, 11},
		IdempotencyKey:  "idem-1",
		BuyerName:       "测试有限公司",
		BuyerTaxID:      "91310000MA00000001",
		Category:        "normal",
		Seller:          "default",
		TaxRate:         "EXEMPT",
	})
	require.NoError(t, err)
	require.False(t, replay)
	require.Equal(t, InvoiceStatusPendingReview, created.Status)
	require.Equal(t, 500.0, created.InvoiceAmountCNY)
	require.Equal(t, 20.0, created.FeeBalanceAmount)
	require.Equal(t, "80.00", repo.userBalance.StringFixed(2))
	require.Len(t, invalidator.userIDs, 1)

	// Idempotent replay succeeds even when upstream /options is down and cache is invalidated (does not double deduct).
	svc.InvalidateOptionsCache()
	mu.Lock()
	optionsDown = true
	mu.Unlock()
	replayed, isReplay, err := svc.SubmitInvoiceRequest(ctx, 7, SubmitInvoiceRequestInput{
		PaymentOrderIDs: []int64{10, 11},
		IdempotencyKey:  "idem-1",
		BuyerName:       "测试有限公司",
		BuyerTaxID:      "91310000MA00000001",
		Category:        "normal",
		Seller:          "default",
		TaxRate:         "EXEMPT",
	})
	require.NoError(t, err)
	require.True(t, isReplay)
	require.Equal(t, created.ID, replayed.ID)
	require.Equal(t, "80.00", repo.userBalance.StringFixed(2))
	mu.Lock()
	optionsDown = false
	mu.Unlock()

	// Definite upstream rejection on first attempt (insufficient merchant balance) reverts to PENDING_REVIEW.
	mu.Lock()
	failMode = "insufficient_balance"
	mu.Unlock()
	_, err = svc.ApproveInvoiceRequest(ctx, 1, created.ID)
	require.Error(t, err)
	afterFail, _ := svc.GetAdminInvoice(ctx, created.ID)
	require.Equal(t, InvoiceStatusPendingReview, afterFail.Status)

	// Ambiguous 502 moves to UNKNOWN preserving InvoiceNo; rotating credentials MUST be blocked while UNKNOWN!
	mu.Lock()
	failMode = "timeout_502"
	mu.Unlock()
	_, err = svc.ApproveInvoiceRequest(ctx, 1, created.ID)
	require.Error(t, err)
	afterUnk, _ := svc.GetAdminInvoice(ctx, created.ID)
	require.Equal(t, InvoiceStatusUnknown, afterUnk.Status)

	rotatedKey := "test-rotated-key"
	_, err = svc.UpdateConfig(ctx, UpdateInvoiceConfigRequest{APIKey: &rotatedKey})
	require.Error(t, err, "rotating API key while an UNKNOWN invoice exists must be blocked")

	// Retrying an UNKNOWN invoice that hits a definite rejection MUST stay UNKNOWN (never revert to PENDING_REVIEW).
	mu.Lock()
	failMode = "insufficient_balance"
	mu.Unlock()
	_, err = svc.ApproveInvoiceRequest(ctx, 1, created.ID)
	require.Error(t, err)
	afterUnkRetryFail, _ := svc.GetAdminInvoice(ctx, created.ID)
	require.Equal(t, InvoiceStatusUnknown, afterUnkRetryFail.Status)

	// Successful retry from UNKNOWN moves to QUEUED reusing the exact InvoiceNo.
	mu.Lock()
	failMode = ""
	mu.Unlock()
	approved, err := svc.ApproveInvoiceRequest(ctx, 1, created.ID)
	require.NoError(t, err)
	require.Equal(t, InvoiceStatusQueued, approved.Status)
	require.Equal(t, created.InvoiceNo, lastOrderID)
	mu.Lock()
	require.NoError(t, decodeErr)
	mu.Unlock()

	// Sync when upstream returns 409 (QUEUED) gracefully falls back to GET snapshot.
	mu.Lock()
	syncReturns409 = true
	mu.Unlock()
	synced, err := svc.SyncAdminInvoice(ctx, created.ID)
	require.NoError(t, err)
	require.Equal(t, InvoiceStatusQueued, synced.Status)

	// Sync webhook secret, then simulate signed red-flush webhook -> refunds 20 balance & releases orders!
	_, err = svc.SyncUpstreamWebhook(ctx, "https://hook.example.com/api/v1/payment/webhook/invoice", true)
	require.NoError(t, err)

	whBody, _ := json.Marshal(map[string]any{
		"id":         "evt_redflush_1",
		"sequence":   55,
		"type":       upstreaminvoice.EventInvoiceUpdated,
		"created_at": time.Now().Unix(),
		"data": map[string]any{
			"id":               "inv_up_1",
			"request":          map[string]any{"order_id": created.InvoiceNo},
			"charge":           "15.00",
			"status":           "COMPLETED",
			"downloadable":     false,
			"refunded":         true,
			"red_flush_status": "COMPLETED",
		},
	})
	ts := strconv.FormatInt(time.Now().Unix(), 10)
	mac := hmac.New(sha256.New, []byte("whsec_live_test"))
	_, _ = mac.Write([]byte(ts + "."))
	_, _ = mac.Write(whBody)
	headers := http.Header{}
	headers.Set(upstreaminvoice.HeaderWebhookID, "evt_redflush_1")
	headers.Set(upstreaminvoice.HeaderWebhookEvent, upstreaminvoice.EventInvoiceUpdated)
	headers.Set(upstreaminvoice.HeaderWebhookTimestamp, ts)
	headers.Set(upstreaminvoice.HeaderWebhookSignature, "sha256="+hex.EncodeToString(mac.Sum(nil)))

	require.NoError(t, svc.HandleWebhook(ctx, headers, whBody))
	require.Equal(t, "100.00", repo.userBalance.StringFixed(2))
	hasActive, _ := svc.HasActiveInvoiceForOrder(ctx, 10)
	require.False(t, hasActive, "orders must be released after red flush")
}

func (m *memInvoiceRepo) GetActiveUpstreamInvoiceSample(_ context.Context) (*InvoiceRequest, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var best *InvoiceRequest
	for _, r := range m.requests {
		if (r.Status == InvoiceStatusQueued || r.Status == InvoiceStatusPending) && strings.TrimSpace(r.InvoiceNo) != "" {
			if best == nil || r.ID > best.ID {
				cp := *r
				best = &cp
			}
		}
	}
	return best, nil
}

type spySettingRepoWithInvalidator struct {
	*memInvoiceSettingRepo
	mu               sync.Mutex
	invalidatedKeys  []string
	getMultipleCalls atomic.Int64
	setMultipleCalls atomic.Int64
	failGetMultiple  bool
}

func (s *spySettingRepoWithInvalidator) GetMultiple(ctx context.Context, keys []string) (map[string]string, error) {
	s.getMultipleCalls.Add(1)
	if s.failGetMultiple {
		return nil, errors.New("nested settingRepo.GetMultiple forbidden during WithConfigLockTx")
	}
	return s.memInvoiceSettingRepo.GetMultiple(ctx, keys)
}

func (s *spySettingRepoWithInvalidator) SetMultiple(ctx context.Context, settings map[string]string) error {
	s.setMultipleCalls.Add(1)
	return s.memInvoiceSettingRepo.SetMultiple(ctx, settings)
}

func (s *spySettingRepoWithInvalidator) InvalidateKeys(keys ...string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.invalidatedKeys = append(s.invalidatedKeys, keys...)
}

type spySingleTxInvoiceRepo struct {
	*memInvoiceRepo
	settingRepo *memInvoiceSettingRepo

	txMu             sync.Mutex
	inTx             bool
	txCount          int
	nestedTxAttempts int
	nonTxCallsInTx   int
	claimTxCalls     int
	upsertFailCount  int
	onUpsertHook     func()
	onEnterTxHook    func(txIndex int)
}

type spyInvoiceConfigTx struct {
	parent *spySingleTxInvoiceRepo
}

func (r *spySingleTxInvoiceRepo) assertNotInTx(op string) {
	r.txMu.Lock()
	defer r.txMu.Unlock()
	if r.inTx {
		r.nonTxCallsInTx++
		panic(fmt.Sprintf("nested pool access %s while config tx is open", op))
	}
}

func (r *spySingleTxInvoiceRepo) WithConfigLock(_ context.Context, _ func(context.Context) error) error {
	r.txMu.Lock()
	r.nestedTxAttempts++
	r.txMu.Unlock()
	return errors.New("unexpected legacy WithConfigLock when InvoiceConfigTxProvider is implemented")
}

func (r *spySingleTxInvoiceRepo) WithConfigLockTx(ctx context.Context, fn func(txCtx context.Context, txRepo InvoiceConfigTxRepository) error) error {
	r.txMu.Lock()
	if r.inTx {
		r.nestedTxAttempts++
		r.txMu.Unlock()
		return errors.New("deadlock: nested WithConfigLockTx attempted")
	}
	r.inTx = true
	r.txCount++
	txIdx := r.txCount
	enterHook := r.onEnterTxHook
	r.txMu.Unlock()

	defer func() {
		r.txMu.Lock()
		r.inTx = false
		r.txMu.Unlock()
	}()

	if enterHook != nil {
		enterHook(txIdx)
	}
	if err := ctx.Err(); err != nil {
		return err
	}

	return fn(ctx, &spyInvoiceConfigTx{parent: r})
}

func (r *spySingleTxInvoiceRepo) ClaimForApproveSubmit(ctx context.Context, id, adminID int64, allowRetry bool) (*InvoiceRequest, bool, error) {
	r.assertNotInTx("ClaimForApproveSubmit")
	return r.memInvoiceRepo.ClaimForApproveSubmit(ctx, id, adminID, allowRetry)
}

func (r *spySingleTxInvoiceRepo) CountActiveUpstreamInvoices(ctx context.Context) (int64, error) {
	r.assertNotInTx("CountActiveUpstreamInvoices")
	return r.memInvoiceRepo.CountActiveUpstreamInvoices(ctx)
}

func (r *spySingleTxInvoiceRepo) CountUncertainUpstreamInvoices(ctx context.Context) (int64, error) {
	r.assertNotInTx("CountUncertainUpstreamInvoices")
	return r.memInvoiceRepo.CountUncertainUpstreamInvoices(ctx)
}

func (t *spyInvoiceConfigTx) GetSettingsMapTx(ctx context.Context, keys []string) (map[string]string, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return t.parent.settingRepo.GetMultiple(ctx, keys)
}

func (t *spyInvoiceConfigTx) UpsertSettingsMapTx(ctx context.Context, updates map[string]string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if t.parent.onUpsertHook != nil {
		t.parent.onUpsertHook()
	}
	t.parent.txMu.Lock()
	if t.parent.upsertFailCount > 0 {
		t.parent.upsertFailCount--
		t.parent.txMu.Unlock()
		return errors.New("simulated db write error")
	}
	t.parent.txMu.Unlock()
	return t.parent.settingRepo.SetMultiple(ctx, updates)
}

func (t *spyInvoiceConfigTx) CountActiveUpstreamInvoicesTx(ctx context.Context) (int64, error) {
	return t.parent.memInvoiceRepo.CountActiveUpstreamInvoices(ctx)
}

func (t *spyInvoiceConfigTx) CountUncertainUpstreamInvoicesTx(ctx context.Context) (int64, error) {
	return t.parent.memInvoiceRepo.CountUncertainUpstreamInvoices(ctx)
}

func (t *spyInvoiceConfigTx) GetActiveUpstreamInvoiceSampleTx(ctx context.Context) (*InvoiceRequest, error) {
	return t.parent.GetActiveUpstreamInvoiceSample(ctx)
}

func (t *spyInvoiceConfigTx) ClaimForApproveSubmitTx(ctx context.Context, id, operatorUserID int64, allowRetry bool) (*InvoiceRequest, bool, error) {
	t.parent.txMu.Lock()
	t.parent.claimTxCalls++
	t.parent.txMu.Unlock()
	return t.parent.memInvoiceRepo.ClaimForApproveSubmit(ctx, id, operatorUserID, allowRetry)
}

func TestApproveInvoiceRequest_SinglePoolNoDeadlock(t *testing.T) {
	var (
		spyRepo        *spySingleTxInvoiceRepo
		httpUnderTxErr string
		mu             sync.Mutex
	)
	checkNoTxDuringHTTP := func(route string) {
		spyRepo.txMu.Lock()
		inTx := spyRepo.inTx
		spyRepo.txMu.Unlock()
		if inTx {
			mu.Lock()
			httpUnderTxErr = fmt.Sprintf("HTTP %s executed while DB tx was held", route)
			mu.Unlock()
		}
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		checkNoTxDuringHTTP(r.Method + " " + r.URL.Path)
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/invoices":
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"id":"inv_single_pool_1","request":{"order_id":"INV-POOL-1"},"charge":"4.00","status":"QUEUED","red_flush_status":"NONE"}`))
		case r.Method == http.MethodPut && r.URL.Path == "/api/v1/webhook":
			_, _ = w.Write([]byte(`{"url":"https://hook.example.com/api/v1/payment/webhook/invoice","enabled":true,"secret":"whsec_pool_ok"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/invoices/INV-POOL-1":
			_, _ = w.Write([]byte(`{"id":"inv_single_pool_1","user_id":"merch_pool","request":{"order_id":"INV-POOL-1"},"charge":"4.00","status":"QUEUED","red_flush_status":"NONE"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	baseSettingRepo := newMemInvoiceSettingRepo()
	spySettings := &spySettingRepoWithInvalidator{
		memInvoiceSettingRepo: baseSettingRepo,
		// Any direct settingRepo.GetMultiple during WithConfigLockTx would indicate a nested pool connection.
		failGetMultiple: true,
	}
	memRepo := newMemInvoiceRepo()
	memRepo.requests[1] = &InvoiceRequest{
		ID:               1,
		InvoiceNo:        "INV-POOL-1",
		UserID:           7,
		Status:           InvoiceStatusPendingReview,
		RedFlushStatus:   InvoiceRedFlushNone,
		InvoiceAmountCNY: 100,
		BuyerName:        "单连接测试企业",
		Category:         "normal",
		Seller:           "default",
		TaxRate:          "EXEMPT",
		ItemName:         "技术服务费",
	}
	spyRepo = &spySingleTxInvoiceRepo{
		memInvoiceRepo: memRepo,
		settingRepo:    baseSettingRepo,
	}

	encKey := payment.EncryptionKey([]byte("0123456789abcdef0123456789abcdef"))
	svc := newTestInvoiceService(spyRepo, spySettings, nil, nil, encKey)
	setInvoiceClientForTest(svc, upstreaminvoice.NewClientForTest())
	ctx := context.Background()

	// 1. UpdateConfigWithAuditSnapshot: reads/writes inside single tx without calling settingRepo.GetMultiple.
	tr := true
	baseURL := srv.URL
	apiKey := "test-single-pool-key-1"
	before, after, err := svc.UpdateConfigWithAuditSnapshot(ctx, UpdateInvoiceConfigRequest{
		Enabled:    &tr,
		APIBaseURL: &baseURL,
		APIKey:     &apiKey,
	})
	require.NoError(t, err)
	require.False(t, before.Enabled)
	require.True(t, after.Enabled)
	require.Equal(t, int64(0), spySettings.getMultipleCalls.Load())
	require.Equal(t, int64(0), spySettings.setMultipleCalls.Load())
	require.Contains(t, spySettings.invalidatedKeys, SettingKeyInvoiceAPIKey)

	// 2. ApproveInvoiceRequest: single tx claim via ClaimForApproveSubmitTx, then HTTP outside tx.
	approved, err := svc.ApproveInvoiceRequest(ctx, 99, 1)
	require.NoError(t, err)
	require.Equal(t, InvoiceStatusQueued, approved.Status)
	require.Equal(t, 1, spyRepo.claimTxCalls)

	// 3. Same-origin key rotation with active QUEUED invoice: Phase A tx -> outside-tx GET probe -> Phase C tx.
	rotatedKey := "test-single-pool-key-2"
	_, _, err = svc.UpdateConfigWithAuditSnapshot(ctx, UpdateInvoiceConfigRequest{
		APIKey: &rotatedKey,
	})
	require.NoError(t, err)

	// 4. SyncUpstreamWebhook: Phase 1 tx -> outside-tx PUT webhook -> Phase 3 tx.
	wh, err := svc.SyncUpstreamWebhook(ctx, "https://hook.example.com/api/v1/payment/webhook/invoice", true)
	require.NoError(t, err)
	require.Empty(t, wh.Secret)
	require.Contains(t, spySettings.invalidatedKeys, SettingKeyInvoiceWebhookSecret)

	require.Equal(t, 0, spyRepo.nestedTxAttempts)
	require.Equal(t, 0, spyRepo.nonTxCallsInTx)
	mu.Lock()
	require.Empty(t, httpUnderTxErr)
	mu.Unlock()
}

func TestUpdateConfig_SameOriginKeyRotationAccountValidation(t *testing.T) {
	var (
		mu             sync.Mutex
		keyMode        = "match"
		getInvoiceHits int
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/api/v1/invoices/INV-ROT-1" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		mu.Lock()
		getInvoiceHits++
		mode := keyMode
		mu.Unlock()

		auth := r.Header.Get("Authorization")
		switch mode {
		case "forbidden":
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":{"code":"forbidden","message":"wrong account"}}`))
		case "wrong_upstream_id":
			_, _ = w.Write([]byte(`{"id":"up_other","user_id":"merch_alpha","request":{"order_id":"INV-ROT-1"},"status":"QUEUED"}`))
		case "wrong_user_id":
			_, _ = w.Write([]byte(`{"id":"up_rot_1","user_id":"merch_beta","request":{"order_id":"INV-ROT-1"},"status":"QUEUED"}`))
		case "wrong_order_id":
			_, _ = w.Write([]byte(`{"id":"up_rot_1","user_id":"merch_alpha","request":{"order_id":"INV-OTHER"},"status":"QUEUED"}`))
		default:
			if auth == "Bearer test-bad-key" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"error":{"code":"unauthorized","message":"bad key"}}`))
				return
			}
			_, _ = w.Write([]byte(`{"id":"up_rot_1","user_id":"merch_alpha","request":{"order_id":"INV-ROT-1"},"status":"QUEUED"}`))
		}
	}))
	defer srv.Close()

	baseSettingRepo := newMemInvoiceSettingRepo()
	memRepo := newMemInvoiceRepo()
	spyRepo := &spySingleTxInvoiceRepo{
		memInvoiceRepo: memRepo,
		settingRepo:    baseSettingRepo,
	}
	encKey := payment.EncryptionKey([]byte("0123456789abcdef0123456789abcdef"))
	svc := newTestInvoiceService(spyRepo, baseSettingRepo, nil, nil, encKey)
	setInvoiceClientForTest(svc, upstreaminvoice.NewClientForTest())
	ctx := context.Background()

	tr := true
	baseURL := srv.URL
	initialKey := "test-initial-key"
	_, err := svc.UpdateConfig(ctx, UpdateInvoiceConfigRequest{
		Enabled:    &tr,
		APIBaseURL: &baseURL,
		APIKey:     &initialKey,
	})
	require.NoError(t, err)

	// Case 1: 0 active upstream invoices -> same-origin key rotation allowed WITHOUT external GetInvoice probe.
	rotatedOffline := "test-rotated-offline"
	_, err = svc.UpdateConfig(ctx, UpdateInvoiceConfigRequest{APIKey: &rotatedOffline})
	require.NoError(t, err)
	mu.Lock()
	require.Equal(t, 0, getInvoiceHits)
	mu.Unlock()

	// Seed an active QUEUED invoice with upstream ID + user_id in snapshot.
	memRepo.mu.Lock()
	memRepo.requests[55] = &InvoiceRequest{
		ID:                55,
		InvoiceNo:         "INV-ROT-1",
		UserID:            7,
		Status:            InvoiceStatusQueued,
		UpstreamInvoiceID: "up_rot_1",
		UpstreamSnapshot:  json.RawMessage(`{"id":"up_rot_1","user_id":"merch_alpha"}`),
	}
	memRepo.mu.Unlock()

	// Case 2: Mismatched accounts (403, wrong upstream ID, wrong user_id, wrong order_id) MUST fail with 409 INVOICE_KEY_ACCOUNT_MISMATCH
	// in both ValidateConfigUpdate (fast-fail) and UpdateConfig.
	for _, tc := range []string{"forbidden", "wrong_upstream_id", "wrong_user_id", "wrong_order_id"} {
		mu.Lock()
		keyMode = tc
		mu.Unlock()
		candidate := "test-candidate-" + tc
		valErr := svc.ValidateConfigUpdate(ctx, UpdateInvoiceConfigRequest{APIKey: &candidate})
		require.ErrorIs(t, valErr, ErrInvoiceKeyAccountMismatch, "ValidateConfigUpdate case=%s", tc)
		_, updErr := svc.UpdateConfig(ctx, UpdateInvoiceConfigRequest{APIKey: &candidate})
		require.ErrorIs(t, updErr, ErrInvoiceKeyAccountMismatch, "UpdateConfig case=%s", tc)
	}

	// Case 3: Matching upstream merchant account succeeds and encrypts new key.
	mu.Lock()
	keyMode = "match"
	mu.Unlock()
	validRotated := "test-valid-same-account"
	require.NoError(t, svc.ValidateConfigUpdate(ctx, UpdateInvoiceConfigRequest{APIKey: &validRotated}))
	_, err = svc.UpdateConfig(ctx, UpdateInvoiceConfigRequest{APIKey: &validRotated})
	require.NoError(t, err)
	resolved, err := svc.getResolvedConfig(ctx, true)
	require.NoError(t, err)
	require.Equal(t, validRotated, resolved.APIKey)

	// Case 4: TOCTOU — if active invoice sample changes during the external probe, Phase C aborts with ErrInvoiceConfigConflict.
	var toctouOnce sync.Once
	svc2 := newTestInvoiceService(spyRepo, baseSettingRepo, nil, nil, encKey)
	setInvoiceClientForTest(svc2, upstreaminvoice.NewClientForTest())
	// Replace server handler behavior via a dedicated server that mutates sample mid-probe.
	toctouSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		toctouOnce.Do(func() {
			memRepo.mu.Lock()
			memRepo.requests[56] = &InvoiceRequest{
				ID:                56,
				InvoiceNo:         "INV-ROT-2",
				UserID:            7,
				Status:            InvoiceStatusPending,
				UpstreamInvoiceID: "up_rot_2",
				UpstreamSnapshot:  json.RawMessage(`{"id":"up_rot_2","user_id":"merch_alpha"}`),
			}
			memRepo.mu.Unlock()
		})
		_, _ = w.Write([]byte(`{"id":"up_rot_1","user_id":"merch_alpha","request":{"order_id":"INV-ROT-1"},"status":"QUEUED"}`))
	}))
	defer toctouSrv.Close()
	baseSettingRepo.vals[SettingKeyInvoiceAPIBaseURL] = toctouSrv.URL
	anotherKey := "test-toctou-key"
	_, _, err = svc2.UpdateConfigWithAuditSnapshot(ctx, UpdateInvoiceConfigRequest{APIKey: &anotherKey})
	require.ErrorIs(t, err, ErrInvoiceConfigConflict)
}

func TestSyncUpstreamWebhook_DetachedPersistenceRecovery(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && r.URL.Path == "/api/v1/webhook" {
			_, _ = w.Write([]byte(`{"url":"https://hook.example.com/api/v1/payment/webhook/invoice","enabled":true,"secret":"whsec_rotated_detached"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	baseSettingRepo := newMemInvoiceSettingRepo()
	spySettings := &spySettingRepoWithInvalidator{memInvoiceSettingRepo: baseSettingRepo}
	var (
		onUpdateCalls atomic.Int64
		listenerCalls atomic.Int64
	)
	onSettingsChanged := func(context.Context) {
		onUpdateCalls.Add(1)
		listenerCalls.Add(1)
	}

	memRepo := newMemInvoiceRepo()
	spyRepo := &spySingleTxInvoiceRepo{
		memInvoiceRepo: memRepo,
		settingRepo:    baseSettingRepo,
	}
	encKey := payment.EncryptionKey([]byte("0123456789abcdef0123456789abcdef"))
	svc := newTestInvoiceService(spyRepo, spySettings, onSettingsChanged, nil, encKey)
	setInvoiceClientForTest(svc, upstreaminvoice.NewClientForTest())

	tr := true
	baseURL := srv.URL
	apiKey := "test-webhook-sync-key"
	_, err := svc.UpdateConfig(context.Background(), UpdateInvoiceConfigRequest{
		Enabled:    &tr,
		APIBaseURL: &baseURL,
		APIKey:     &apiKey,
	})
	require.NoError(t, err)

	// Reset counters before webhook sync.
	spySettings.mu.Lock()
	spySettings.invalidatedKeys = nil
	spySettings.mu.Unlock()
	onUpdateCalls.Store(0)
	listenerCalls.Store(0)

	// 1. Caller cancels ctx immediately after SaveWebhook returns secret (before Phase 3 persists it)
	// -> detached persistence still saves secret & notifies.
	reqCtx, cancel := context.WithCancel(context.Background())
	spyRepo.txMu.Lock()
	phase1TxCount := spyRepo.txCount
	spyRepo.onEnterTxHook = func(txIndex int) {
		if txIndex > phase1TxCount+1 {
			// Phase 3 persistence tx: caller disconnects right after SaveWebhook returned.
			cancel()
		}
	}
	spyRepo.txMu.Unlock()
	resp, err := svc.SyncUpstreamWebhook(reqCtx, "https://hook.example.com/api/v1/payment/webhook/invoice", true)
	cancel()
	spyRepo.txMu.Lock()
	spyRepo.onEnterTxHook = nil
	spyRepo.txMu.Unlock()
	require.NoError(t, err)
	require.Empty(t, resp.Secret, "plaintext secret must never be returned to admin UI")

	resolved, err := svc.getResolvedConfig(context.Background(), true)
	require.NoError(t, err)
	require.Equal(t, "whsec_rotated_detached", resolved.WebhookSecret)
	spySettings.mu.Lock()
	require.Contains(t, spySettings.invalidatedKeys, SettingKeyInvoiceWebhookURL)
	require.Contains(t, spySettings.invalidatedKeys, SettingKeyInvoiceWebhookSecret)
	spySettings.mu.Unlock()
	require.Equal(t, int64(1), onUpdateCalls.Load())
	require.Equal(t, int64(1), listenerCalls.Load())

	// 2. Persistent DB failure during Phase 3 after SaveWebhook -> returns INVOICE_WEBHOOK_PERSIST_FAILED
	// without holding tx across HTTP, and releases the lease so the next retry is not blocked.
	spyRepo.txMu.Lock()
	phase2StartTxCount := spyRepo.txCount
	spyRepo.onEnterTxHook = func(txIndex int) {
		if txIndex == phase2StartTxCount+2 {
			// Inject 3 failures specifically for Phase 3 persistence retries (after Phase 1 lease acquire).
			spyRepo.txMu.Lock()
			spyRepo.upsertFailCount = 3
			spyRepo.txMu.Unlock()
		}
	}
	spyRepo.txMu.Unlock()
	onUpdateCalls.Store(0)
	listenerCalls.Store(0)

	_, err = svc.SyncUpstreamWebhook(context.Background(), "https://hook.example.com/api/v1/payment/webhook/invoice", true)
	spyRepo.txMu.Lock()
	spyRepo.onEnterTxHook = nil
	spyRepo.upsertFailCount = 0
	spyRepo.txMu.Unlock()
	require.ErrorIs(t, err, ErrInvoiceWebhookPersistFailed)
	require.Equal(t, int64(0), onUpdateCalls.Load())
	require.Equal(t, int64(0), listenerCalls.Load())

	// 3. Concurrent origin change between Phase 1 and Phase 3 -> returns ErrInvoiceConfigConflict without overwriting.
	spyRepo.onUpsertHook = nil
	baseSettingRepo.mu.Lock()
	baseSettingRepo.vals[SettingKeyInvoiceAPIBaseURL] = srv.URL
	baseSettingRepo.mu.Unlock()
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && r.URL.Path == "/api/v1/webhook" {
			// Concurrent admin switched base URL while HTTP was in flight.
			baseSettingRepo.mu.Lock()
			baseSettingRepo.vals[SettingKeyInvoiceAPIBaseURL] = "https://other-origin.example.com"
			baseSettingRepo.mu.Unlock()
			_, _ = w.Write([]byte(`{"url":"https://hook.example.com/api/v1/payment/webhook/invoice","enabled":true,"secret":"whsec_should_not_overwrite"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv2.Close()
	baseSettingRepo.mu.Lock()
	baseSettingRepo.vals[SettingKeyInvoiceAPIBaseURL] = srv2.URL
	baseSettingRepo.mu.Unlock()

	_, err = svc.SyncUpstreamWebhook(context.Background(), "https://hook.example.com/api/v1/payment/webhook/invoice", true)
	require.ErrorIs(t, err, ErrInvoiceConfigConflict)
}

func TestSyncUpstreamWebhook_CrossReplicaLeaseSerializationAndStaleFencing(t *testing.T) {
	var (
		upstreamCalls atomic.Int64
		enteredA      = make(chan struct{})
		releaseA      = make(chan struct{})
	)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodPut && r.URL.Path == "/api/v1/webhook" {
			n := upstreamCalls.Add(1)
			if n == 1 {
				close(enteredA)
				<-releaseA
				_, _ = w.Write([]byte(`{"url":"https://hook.example.com/api/v1/payment/webhook/invoice","enabled":true,"secret":"whsec_replica_A"}`))
				return
			}
			_, _ = w.Write([]byte(`{"url":"https://hook.example.com/api/v1/payment/webhook/invoice","enabled":true,"secret":"whsec_replica_B"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	// Two independent InvoiceService instances (simulating two replicas sharing PG settings).
	sharedSettings := newMemInvoiceSettingRepo()
	sharedMemRepo := newMemInvoiceRepo()
	repoA := &spySingleTxInvoiceRepo{memInvoiceRepo: sharedMemRepo, settingRepo: sharedSettings}
	repoB := &spySingleTxInvoiceRepo{memInvoiceRepo: sharedMemRepo, settingRepo: sharedSettings}
	encKey := payment.EncryptionKey([]byte("0123456789abcdef0123456789abcdef"))

	replicaA := newTestInvoiceService(repoA, sharedSettings, nil, nil, encKey)
	replicaB := newTestInvoiceService(repoB, sharedSettings, nil, nil, encKey)
	setInvoiceClientForTest(replicaA, upstreaminvoice.NewClientForTest())
	setInvoiceClientForTest(replicaB, upstreaminvoice.NewClientForTest())

	tr := true
	baseURL := srv.URL
	apiKey := "test-cross-replica-key"
	_, err := replicaA.UpdateConfig(context.Background(), UpdateInvoiceConfigRequest{
		Enabled:    &tr,
		APIBaseURL: &baseURL,
		APIKey:     &apiKey,
	})
	require.NoError(t, err)

	// 1. Replica A starts SyncUpstreamWebhook and holds the cross-replica lease during HTTP.
	errACh := make(chan error, 1)
	go func() {
		_, syncErr := replicaA.SyncUpstreamWebhook(context.Background(), "https://hook.example.com/api/v1/payment/webhook/invoice", true)
		errACh <- syncErr
	}()
	<-enteredA

	// 2. While Replica A's lease is active, Replica B MUST fail fast with ErrInvoiceWebhookSyncInProgress
	// without issuing a second upstream SaveWebhook rotation.
	_, errB := replicaB.SyncUpstreamWebhook(context.Background(), "https://hook.example.com/api/v1/payment/webhook/invoice", true)
	require.ErrorIs(t, errB, ErrInvoiceWebhookSyncInProgress)
	require.Equal(t, int64(1), upstreamCalls.Load(), "Replica B must not rotate upstream secret while lease is active")

	// 3. Simulate Replica A's lease expiring (e.g. prolonged pause): Replica B can now take over,
	// rotate to whsec_replica_B, and commit it.
	expiredLease, mErr := json.Marshal(invoiceWebhookSyncLease{
		Token:     "expired-token-from-A",
		ExpiresAt: time.Now().UTC().Add(-1 * time.Second).UnixNano(),
	})
	require.NoError(t, mErr)
	sharedSettings.mu.Lock()
	sharedSettings.vals[SettingKeyInvoiceWebhookSyncLease] = string(expiredLease)
	sharedSettings.mu.Unlock()

	_, errB = replicaB.SyncUpstreamWebhook(context.Background(), "https://hook.example.com/api/v1/payment/webhook/invoice", true)
	require.NoError(t, errB)
	require.Equal(t, int64(2), upstreamCalls.Load())

	// 4. Now let slow Replica A finish Phase 2 and enter Phase 3 with stale whsec_replica_A:
	// Replica A MUST be fenced with ErrInvoiceConfigConflict and MUST NOT overwrite whsec_replica_B!
	close(releaseA)
	errA := <-errACh
	require.ErrorIs(t, errA, ErrInvoiceConfigConflict)

	resolved, err := replicaB.getResolvedConfig(context.Background(), true)
	require.NoError(t, err)
	require.Equal(t, "whsec_replica_B", resolved.WebhookSecret, "stale replica A must never overwrite newer replica B secret")
}

func TestResolveRedeemInvoiceBalanceRatePrecedence(t *testing.T) {
	credited := decimal.NewFromInt(25)

	// 1. invoiceCfg.CNYToBalanceRate > 0 takes top priority.
	r1 := ResolveRedeemInvoiceBalanceRate(
		&InvoiceConfig{CNYToBalanceRate: 0.5},
		&PaymentRateConfig{BalanceRechargeMultiplier: 1.0, SubscriptionUSDToCNYRate: 7.2},
	)
	require.Equal(t, "50.00", ResolveRedeemItemPayAmountCNY(credited, "", r1).StringFixed(2))

	// 2. BalanceRechargeMultiplier == 1.0 MUST stay 1:1 and MUST NOT fall through to SubscriptionUSDToCNYRate (7.2x).
	r2 := ResolveRedeemInvoiceBalanceRate(
		&InvoiceConfig{CNYToBalanceRate: 0},
		&PaymentRateConfig{BalanceRechargeMultiplier: 1.0, SubscriptionUSDToCNYRate: 7.2},
	)
	require.Equal(t, "25.00", ResolveRedeemItemPayAmountCNY(credited, "", r2).StringFixed(2))

	// 3. BalanceRechargeMultiplier == 2.0 (1 CNY = 2 balance) -> $25 = ¥12.50.
	r3 := ResolveRedeemInvoiceBalanceRate(
		&InvoiceConfig{CNYToBalanceRate: 0},
		&PaymentRateConfig{BalanceRechargeMultiplier: 2.0, SubscriptionUSDToCNYRate: 7.2},
	)
	require.Equal(t, "12.50", ResolveRedeemItemPayAmountCNY(credited, "", r3).StringFixed(2))

	// 4. Only when BalanceRechargeMultiplier <= 0 does SubscriptionUSDToCNYRate apply.
	r4 := ResolveRedeemInvoiceBalanceRate(
		&InvoiceConfig{CNYToBalanceRate: 0},
		&PaymentRateConfig{BalanceRechargeMultiplier: 0, SubscriptionUSDToCNYRate: 7.2},
	)
	require.Equal(t, "180.00", ResolveRedeemItemPayAmountCNY(credited, "", r4).StringFixed(2))

	// 5. Fallback default 1.0 when both are <= 0.
	r5 := ResolveRedeemInvoiceBalanceRate(nil, nil)
	require.Equal(t, "25.00", ResolveRedeemItemPayAmountCNY(credited, "", r5).StringFixed(2))

	// 6. Explicit source_ref cny:<amount> overrides conversion.
	require.Equal(t, "71.50", ResolveRedeemItemPayAmountCNY(credited, "cny:71.50", r2).StringFixed(2))
	require.Equal(t, "25.00", ResolveRedeemItemPayAmountCNY(credited, "crypto_deposit:1:tron:0xabc:0", r2).StringFixed(2))
}

func TestRedeemCodeInvoiceEligibilityPreviewSubmitAndRelease(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/options" {
			_, _ = w.Write([]byte(`{"rates":{"EXEMPT":3},"tax_rates":{"default_normal":["EXEMPT"]},"processing_days":"2-3 个工作日"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	settingRepo := newMemInvoiceSettingRepo()
	repo := newMemInvoiceRepo()
	repo.userBalance = decimal.NewFromInt(200)
	// Payment order #10 (50 CNY)
	repo.orders[10] = InvoiceEligibleOrder{
		ID:          10,
		UserID:      7,
		OutTradeNo:  "ord_10",
		OrderType:   payment.OrderTypeBalance,
		PaymentType: "alipay",
		Status:      OrderStatusCompleted,
		Amount:      decimal.NewFromInt(50),
		PayAmount:   decimal.NewFromInt(50),
		Currency:    "CNY",
	}
	// Eligible positive balance redeem codes (#101 & #109)
	repo.redeemCodes[101] = InvoiceEligibleRedeemCode{
		ID:          101,
		UserID:      7,
		HasUsedBy:   true,
		CodeDisplay: "REDE****",
		Type:        RedeemTypeBalance,
		Value:       decimal.NewFromInt(25),
		Status:      StatusUsed,
	}
	repo.redeemCodes[109] = InvoiceEligibleRedeemCode{
		ID:          109,
		UserID:      7,
		HasUsedBy:   true,
		CodeDisplay: "BAL2****",
		Type:        RedeemTypeBalance,
		Value:       decimal.NewFromInt(75),
		Status:      StatusUsed,
	}
	// Ineligible records (including positive admin_balance #102):
	repo.redeemCodes[102] = InvoiceEligibleRedeemCode{
		ID:          102,
		UserID:      7,
		HasUsedBy:   true,
		CodeDisplay: "ADMN****",
		Type:        domain.AdjustmentTypeAdminBalance,
		Value:       decimal.NewFromInt(75),
		Status:      StatusUsed,
	}
	repo.redeemCodes[103] = InvoiceEligibleRedeemCode{ID: 103, UserID: 7, HasUsedBy: true, CodeDisplay: "PAYB****", Type: domain.RedeemTypePaymentBalance, Value: decimal.NewFromInt(50), Status: StatusUsed}
	repo.redeemCodes[104] = InvoiceEligibleRedeemCode{ID: 104, UserID: 7, HasUsedBy: true, CodeDisplay: "NEGA****", Type: domain.AdjustmentTypeAdminBalance, Value: decimal.NewFromInt(-10), Status: StatusUsed}
	repo.redeemCodes[105] = InvoiceEligibleRedeemCode{ID: 105, UserID: 7, HasUsedBy: true, CodeDisplay: "CONC****", Type: domain.RedeemTypeConcurrency, Value: decimal.NewFromInt(5), Status: StatusUsed}
	repo.redeemCodes[106] = InvoiceEligibleRedeemCode{ID: 106, UserID: 7, HasUsedBy: true, CodeDisplay: "SUBS****", Type: domain.RedeemTypeSubscription, Value: decimal.NewFromInt(30), Status: StatusUsed}
	repo.redeemCodes[107] = InvoiceEligibleRedeemCode{ID: 107, UserID: 7, HasUsedBy: true, CodeDisplay: "SUBB****", Type: RedeemTypeBalance, Value: decimal.NewFromInt(30), Status: StatusUsed, SubsiteID: 99}
	repo.redeemCodes[108] = InvoiceEligibleRedeemCode{ID: 108, UserID: 7, HasUsedBy: true, CodeDisplay: "TINY****", Type: RedeemTypeBalance, Value: decimal.RequireFromString("0.001"), Status: StatusUsed}

	encKey := payment.EncryptionKey([]byte("0123456789abcdef0123456789abcdef"))
	svc := newTestInvoiceService(repo, settingRepo, nil, nil, encKey)
	setInvoiceClientForTest(svc, upstreaminvoice.NewClientForTest())

	ctx := context.Background()
	tr := true
	baseURL := srv.URL
	apiKey := "test-redeem-inv-key"
	_, err := svc.UpdateConfig(ctx, UpdateInvoiceConfigRequest{
		Enabled:    &tr,
		APIBaseURL: &baseURL,
		APIKey:     &apiKey,
	})
	require.NoError(t, err)
	// Configure SubscriptionUSDToCNYRate=7.2 and leave BalanceRechargeMultiplier unset (defaults to 1.0).
	// Balance redeem records MUST stay 1:1 (never fall through to 7.2x).
	require.NoError(t, settingRepo.Set(ctx, SettingSubscriptionUSDToCNYRate, "7.2"))

	// Rejects positive admin_balance (refunds/compensations/manual adjustments are never self-service invoiceable).
	_, err = svc.PreviewInvoice(ctx, 7, InvoicePreviewRequest{RedeemCodeIDs: []int64{102}, Category: "normal", Seller: "default", TaxRate: "EXEMPT"})
	require.ErrorIs(t, err, ErrRedeemTypeUnsupported)
	_, _, err = svc.SubmitInvoiceRequest(ctx, 7, SubmitInvoiceRequestInput{
		RedeemCodeIDs:  []int64{102},
		IdempotencyKey: "redeem-admin-blocked",
		BuyerName:      "测试企业",
		Category:       "normal",
		Seller:         "default",
		TaxRate:        "EXEMPT",
	})
	require.ErrorIs(t, err, ErrRedeemTypeUnsupported)

	// Rejects ineligible types/values/subsite/tiny amounts.
	_, err = svc.PreviewInvoice(ctx, 7, InvoicePreviewRequest{RedeemCodeIDs: []int64{103}, Category: "normal", Seller: "default", TaxRate: "EXEMPT"})
	require.Error(t, err)
	require.Contains(t, err.Error(), "eligible")

	_, err = svc.PreviewInvoice(ctx, 7, InvoicePreviewRequest{RedeemCodeIDs: []int64{104}, Category: "normal", Seller: "default", TaxRate: "EXEMPT"})
	require.Error(t, err)

	_, err = svc.PreviewInvoice(ctx, 7, InvoicePreviewRequest{RedeemCodeIDs: []int64{105}, Category: "normal", Seller: "default", TaxRate: "EXEMPT"})
	require.Error(t, err)

	_, err = svc.PreviewInvoice(ctx, 7, InvoicePreviewRequest{RedeemCodeIDs: []int64{106}, Category: "normal", Seller: "default", TaxRate: "EXEMPT"})
	require.Error(t, err)

	_, err = svc.PreviewInvoice(ctx, 7, InvoicePreviewRequest{RedeemCodeIDs: []int64{107}, Category: "normal", Seller: "default", TaxRate: "EXEMPT"})
	require.ErrorIs(t, err, ErrInvoiceDisabled)

	_, err = svc.PreviewInvoice(ctx, 7, InvoicePreviewRequest{RedeemCodeIDs: []int64{108}, Category: "normal", Seller: "default", TaxRate: "EXEMPT"})
	require.Error(t, err)

	// Preview redeem-only (25 + 75 = 100 CNY, 4% fee = 4.00 CNY / 4.00 balance).
	prev, err := svc.PreviewInvoice(ctx, 7, InvoicePreviewRequest{
		RedeemCodeIDs: []int64{101, 109},
		Category:      "normal",
		Seller:        "default",
		TaxRate:       "EXEMPT",
	})
	require.NoError(t, err)
	require.Equal(t, 2, prev.OrderCount)
	require.Equal(t, 100.0, prev.InvoiceAmountCNY)
	require.Equal(t, 4.0, prev.FeeAmountCNY)
	require.Equal(t, 4.0, prev.FeeBalanceAmount)

	// Submit redeem-only (empty PaymentOrderIDs) -> exact parity with Preview.
	created, replay, err := svc.SubmitInvoiceRequest(ctx, 7, SubmitInvoiceRequestInput{
		RedeemCodeIDs:  []int64{101, 109},
		IdempotencyKey: "redeem-idem-1",
		BuyerName:      "测试企业",
		Category:       "normal",
		Seller:         "default",
		TaxRate:        "EXEMPT",
	})
	require.NoError(t, err)
	require.False(t, replay)
	require.Equal(t, prev.InvoiceAmountCNY, created.InvoiceAmountCNY)
	require.Equal(t, prev.FeeBalanceAmount, created.FeeBalanceAmount)
	require.Len(t, created.RedeemItems, 2)

	// Idempotent conflict when RedeemCodeIDs differ for same key.
	_, _, err = svc.SubmitInvoiceRequest(ctx, 7, SubmitInvoiceRequestInput{
		PaymentOrderIDs: []int64{10},
		RedeemCodeIDs:   []int64{101},
		IdempotencyKey:  "redeem-idem-1",
		BuyerName:       "测试企业",
		Category:        "normal",
		Seller:          "default",
		TaxRate:         "EXEMPT",
	})
	require.ErrorIs(t, err, ErrInvoiceIdempConflict)

	// Already-invoiced redeem code cannot be selected again.
	_, err = svc.PreviewInvoice(ctx, 7, InvoicePreviewRequest{RedeemCodeIDs: []int64{101}, Category: "normal", Seller: "default", TaxRate: "EXEMPT"})
	require.ErrorIs(t, err, ErrInvoiceOrderAlreadyUsed)

	// Rejecting releases redeem codes so they can be merged with payment orders!
	_, err = svc.RejectInvoiceRequest(ctx, 1, created.ID, "重开")
	require.NoError(t, err)

	mixedPrev, err := svc.PreviewInvoice(ctx, 7, InvoicePreviewRequest{
		PaymentOrderIDs: []int64{10},
		RedeemCodeIDs:   []int64{101},
		Category:        "normal",
		Seller:          "default",
		TaxRate:         "EXEMPT",
	})
	require.NoError(t, err)
	require.Equal(t, 2, mixedPrev.OrderCount)
	require.Equal(t, 75.0, mixedPrev.InvoiceAmountCNY)
	require.Equal(t, 3.0, mixedPrev.FeeAmountCNY)

	mixedCreated, replay, err := svc.SubmitInvoiceRequest(ctx, 7, SubmitInvoiceRequestInput{
		PaymentOrderIDs: []int64{10},
		RedeemCodeIDs:   []int64{101},
		IdempotencyKey:  "redeem-idem-2",
		BuyerName:       "测试企业",
		Category:        "normal",
		Seller:          "default",
		TaxRate:         "EXEMPT",
	})
	require.NoError(t, err)
	require.False(t, replay)
	require.Equal(t, mixedPrev.InvoiceAmountCNY, mixedCreated.InvoiceAmountCNY)
	require.Len(t, mixedCreated.Orders, 1)
	require.Len(t, mixedCreated.RedeemItems, 1)

	// History enrichment gates on subsite and strictly limits eligibility to positive balance redeem codes (excluding admin_balance).
	subsiteID := int64(99)
	sampleCodes := []RedeemCodeSnapshot{
		{ID: 101, Type: RedeemTypeBalance, Value: 25, Status: StatusUsed},
		{ID: 109, Type: RedeemTypeBalance, Value: 75, Status: StatusUsed},
		{ID: 102, Type: domain.AdjustmentTypeAdminBalance, Value: 75, Status: StatusUsed},
		{ID: 103, Type: domain.RedeemTypePaymentBalance, Value: 50, Status: StatusUsed},
		{ID: 104, Type: domain.AdjustmentTypeAdminBalance, Value: -10, Status: StatusUsed},
		{ID: 107, Type: RedeemTypeBalance, Value: 30, Status: StatusUsed, SubsiteID: &subsiteID},
	}
	enriched, err := svc.EnrichRedeemHistoryForUser(ctx, 7, sampleCodes)
	require.NoError(t, err)
	require.NotNil(t, enriched[101].Invoice)
	require.False(t, enriched[101].InvoiceEligible)
	require.True(t, enriched[109].InvoiceEligible)
	require.NotNil(t, enriched[109].InvoiceAmountCNY)
	require.Equal(t, 75.0, *enriched[109].InvoiceAmountCNY)
	_, has102 := enriched[102]
	require.False(t, has102)
	_, has103 := enriched[103]
	require.False(t, has103)
	_, has104 := enriched[104]
	require.False(t, has104)
	_, has107 := enriched[107]
	require.False(t, has107)

	// Cross-tenant subsite host (main-site user 7 on subsite 99 host) returns nil enrichment.
	subCtx := withInvoiceTestSubsite(ctx, 99)
	subEnriched, err := svc.EnrichRedeemHistoryForUser(subCtx, 7, sampleCodes)
	require.NoError(t, err)
	require.Nil(t, subEnriched)

	// Legacy PAY-* and crypto-* shadow records with type=balance MUST be rejected on PreviewInvoice & SubmitInvoiceRequest.
	repo.redeemCodes[109] = InvoiceEligibleRedeemCode{
		ID: 109, UserID: 7, HasUsedBy: true, Code: "PAY-7-1700000000", CodePrefix: "PAY-7-17", CodeDisplay: "PAY-****",
		Type: RedeemTypeBalance, Value: decimal.NewFromInt(100), Status: StatusUsed,
	}
	repo.redeemCodes[110] = InvoiceEligibleRedeemCode{
		ID: 110, UserID: 7, HasUsedBy: true, Code: "", CodePrefix: "crypto-d", CodeDisplay: "cryp****",
		Type: RedeemTypeBalance, Value: decimal.NewFromInt(50), Status: StatusUsed,
	}
	for _, shadowID := range []int64{109, 110} {
		_, pErr := svc.PreviewInvoice(ctx, 7, InvoicePreviewRequest{
			RedeemCodeIDs: []int64{shadowID}, Category: "normal", Seller: "default", TaxRate: "EXEMPT",
		})
		require.ErrorIs(t, pErr, ErrRedeemTypeUnsupported, "PreviewInvoice must reject shadow redeem code %d", shadowID)

		_, _, sErr := svc.SubmitInvoiceRequest(ctx, 7, SubmitInvoiceRequestInput{
			RedeemCodeIDs: []int64{shadowID}, BuyerName: "测试企业", Category: "normal", Seller: "default", TaxRate: "EXEMPT",
		})
		require.ErrorIs(t, sErr, ErrRedeemTypeUnsupported, "SubmitInvoiceRequest must reject shadow redeem code %d", shadowID)
	}
}

func TestInvoiceService_RedeemRateReadErrorAndMaxCapAndZeroFeeRelease(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/api/v1/options" {
			_, _ = w.Write([]byte(`{"rates":{"EXEMPT":3},"tax_rates":{"default_normal":["EXEMPT"]},"processing_days":"2-3 个工作日"}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	settingRepo := newMemInvoiceSettingRepo()
	repo := newMemInvoiceRepo()
	repo.userBalance = decimal.NewFromInt(200)
	repo.redeemCodes[201] = InvoiceEligibleRedeemCode{
		ID: 201, UserID: 7, HasUsedBy: true, CodeDisplay: "RATE****",
		Type: RedeemTypeBalance, Value: decimal.NewFromInt(25), Status: StatusUsed,
	}
	repo.redeemCodes[202] = InvoiceEligibleRedeemCode{
		ID: 202, UserID: 7, HasUsedBy: true, CodeDisplay: "CENT****",
		Type: RedeemTypeBalance, Value: decimal.RequireFromString("0.01"), Status: StatusUsed,
	}

	encKey := payment.EncryptionKey([]byte("0123456789abcdef0123456789abcdef"))
	svc := newTestInvoiceService(repo, settingRepo, nil, nil, encKey)
	setInvoiceClientForTest(svc, upstreaminvoice.NewClientForTest())

	ctx := context.Background()
	tr := true
	baseURL := srv.URL
	apiKey := "test-rate-err-key"
	minAmt := 0.01
	_, err := svc.UpdateConfig(ctx, UpdateInvoiceConfigRequest{
		Enabled:      &tr,
		APIBaseURL:   &baseURL,
		APIKey:       &apiKey,
		MinAmountCNY: &minAmt,
	})
	require.NoError(t, err)
	require.NoError(t, settingRepo.Set(ctx, SettingBalanceRechargeMult, "2"))

	// Prime config cache via successful preview (25 / 2 = 12.50 CNY).
	prevOK, err := svc.PreviewInvoice(ctx, 7, InvoicePreviewRequest{
		RedeemCodeIDs: []int64{201}, Category: "normal", Seller: "default", TaxRate: "EXEMPT",
	})
	require.NoError(t, err)
	require.Equal(t, 12.5, prevOK.InvoiceAmountCNY)

	// When payment settings read fails and no invoice override rate is configured, MUST fail instead of falling back to 1:1.
	dbErr := errors.New("settings read transient failure")
	settingRepo.mu.Lock()
	settingRepo.paymentRateReadErr = dbErr
	settingRepo.mu.Unlock()

	_, err = svc.PreviewInvoice(ctx, 7, InvoicePreviewRequest{
		RedeemCodeIDs: []int64{201}, Category: "normal", Seller: "default", TaxRate: "EXEMPT",
	})
	require.ErrorIs(t, err, dbErr)

	_, _, err = svc.SubmitInvoiceRequest(ctx, 7, SubmitInvoiceRequestInput{
		RedeemCodeIDs: []int64{201}, BuyerName: "测试企业", Category: "normal", Seller: "default", TaxRate: "EXEMPT",
	})
	require.ErrorIs(t, err, dbErr)

	_, err = svc.EnrichRedeemHistoryForUser(ctx, 7, []RedeemCodeSnapshot{
		{ID: 201, Type: RedeemTypeBalance, Value: 25, Status: StatusUsed},
	})
	require.ErrorIs(t, err, dbErr)

	// Clear error and verify override rate avoids payment settings read & enforces max invoice cap in history enrichment.
	settingRepo.mu.Lock()
	settingRepo.paymentRateReadErr = nil
	settingRepo.mu.Unlock()
	tinyOverride := 0.00000001
	_, err = svc.UpdateConfig(ctx, UpdateInvoiceConfigRequest{CNYToBalanceRate: &tinyOverride})
	require.NoError(t, err)
	settingRepo.mu.Lock()
	settingRepo.paymentRateReadErr = dbErr
	settingRepo.mu.Unlock()

	// 100 / 0.00000001 = 10,000,000,000 CNY > 9,999,999,999.99 cap -> must NOT be marked eligible.
	enrichedCap, err := svc.EnrichRedeemHistoryForUser(ctx, 7, []RedeemCodeSnapshot{
		{ID: 201, Type: RedeemTypeBalance, Value: 100, Status: StatusUsed},
	})
	require.NoError(t, err)
	_, markedOverCap := enrichedCap[201]
	require.False(t, markedOverCap)

	// Zero-fee invoice (0.01 CNY at 4% -> fee=0, FeeDeducted=false) cancellation must still release redeem code reservation.
	settingRepo.mu.Lock()
	settingRepo.paymentRateReadErr = nil
	settingRepo.mu.Unlock()
	oneToOne := 1.0
	_, err = svc.UpdateConfig(ctx, UpdateInvoiceConfigRequest{CNYToBalanceRate: &oneToOne})
	require.NoError(t, err)

	zeroCreated, _, err := svc.SubmitInvoiceRequest(ctx, 7, SubmitInvoiceRequestInput{
		RedeemCodeIDs: []int64{202}, BuyerName: "测试企业", Category: "normal", Seller: "default", TaxRate: "EXEMPT",
	})
	require.NoError(t, err)
	require.False(t, zeroCreated.FeeDeducted)

	_, _, _, err = repo.ApplyUpstreamStateAtomic(ctx, ApplyUpstreamStateInput{
		RequestID:      zeroCreated.ID,
		UpstreamStatus: InvoiceStatusCancelled,
	})
	require.NoError(t, err)

	// After cancellation of a zero-fee invoice, follow-up preview MUST succeed (no ErrInvoiceOrderAlreadyUsed).
	rePrev, err := svc.PreviewInvoice(ctx, 7, InvoicePreviewRequest{
		RedeemCodeIDs: []int64{202}, Category: "normal", Seller: "default", TaxRate: "EXEMPT",
	})
	require.NoError(t, err)
	require.Equal(t, 0.01, rePrev.InvoiceAmountCNY)
}

func TestInvoiceService_SubsiteTenantCohesionZeroTraceAndSuperAdminApproval(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/options":
			_, _ = w.Write([]byte(`{"rates":{"EXEMPT":3,"6%":10},"tax_rates":{"default_normal":["EXEMPT","6%"],"default_special":["6%"]},"processing_days":"1-2 个工作日"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/invoices":
			var body upstreaminvoice.CreateInvoiceRequest
			_ = json.NewDecoder(r.Body).Decode(&body)
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(upstreaminvoice.InvoiceSnapshot{
				ID:             "up_sub_1",
				Request:        body,
				Charge:         "6.00",
				Status:         upstreaminvoice.StatusQueued,
				RedFlushStatus: upstreaminvoice.RedFlushStatusNone,
			})
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/sync"):
			_, _ = w.Write([]byte(`{"id":"up_sub_1","request":{"order_id":"inv"},"charge":"6.00","status":"COMPLETED","downloadable":true,"refunded":false,"red_flush_status":"NONE"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	settingRepo := newMemInvoiceSettingRepo()
	repo := newMemInvoiceRepo()
	repo.userBalance = decimal.NewFromInt(200)
	repo.userSubsiteByID[7] = 0   // main-site user
	repo.userSubsiteByID[42] = 10 // subsite 10 user
	repo.userSubsiteByID[99] = 20 // subsite 20 user
	repo.subsites[10] = memSubsiteMeta{Name: "星辰云", Domain: "star.example.com"}
	repo.subsites[20] = memSubsiteMeta{Name: "海蓝AI", Domain: "ocean.example.com"}

	repo.orders[1] = InvoiceEligibleOrder{ID: 1, UserID: 7, OutTradeNo: "ord_main", OrderType: payment.OrderTypeBalance, PaymentType: "alipay", Status: OrderStatusCompleted, Amount: decimal.NewFromInt(100), PayAmount: decimal.NewFromInt(100), Currency: "CNY", SubsiteID: 0}
	repo.orders[2] = InvoiceEligibleOrder{ID: 2, UserID: 42, OutTradeNo: "ord_sub10", OrderType: payment.OrderTypeBalance, PaymentType: "wxpay", Status: OrderStatusCompleted, Amount: decimal.NewFromInt(150), PayAmount: decimal.NewFromInt(150), Currency: "CNY", SubsiteID: 10}
	repo.orders[3] = InvoiceEligibleOrder{ID: 3, UserID: 42, OutTradeNo: "ord_cross_main", OrderType: payment.OrderTypeBalance, PaymentType: "alipay", Status: OrderStatusCompleted, Amount: decimal.NewFromInt(80), PayAmount: decimal.NewFromInt(80), Currency: "CNY", SubsiteID: 0}
	repo.orders[4] = InvoiceEligibleOrder{ID: 4, UserID: 42, OutTradeNo: "ord_cross_sub20", OrderType: payment.OrderTypeBalance, PaymentType: "alipay", Status: OrderStatusCompleted, Amount: decimal.NewFromInt(80), PayAmount: decimal.NewFromInt(80), Currency: "CNY", SubsiteID: 20}

	repo.redeemCodes[201] = InvoiceEligibleRedeemCode{ID: 201, UserID: 42, HasUsedBy: true, CodeDisplay: "SUB1****", Type: RedeemTypeBalance, Value: decimal.NewFromInt(50), Status: StatusUsed, SubsiteID: 10}
	repo.redeemCodes[202] = InvoiceEligibleRedeemCode{ID: 202, UserID: 42, HasUsedBy: true, CodeDisplay: "BONU****", Type: domain.RedeemTypeSubsiteBonus, Value: decimal.NewFromInt(50), Status: StatusUsed, SubsiteID: 10}
	repo.redeemCodes[203] = InvoiceEligibleRedeemCode{ID: 203, UserID: 42, HasUsedBy: true, CodeDisplay: "OTHR****", Type: RedeemTypeBalance, Value: decimal.NewFromInt(50), Status: StatusUsed, SubsiteID: 20}

	invalidator := &fakeAuthInvalidator{}
	encKey := payment.EncryptionKey([]byte("0123456789abcdef0123456789abcdef"))
	svc := newTestInvoiceService(repo, settingRepo, nil, invalidator, encKey)
	setInvoiceClientForTest(svc, upstreaminvoice.NewClientForTest())

	mainCtx := context.Background()
	sub10Ctx := withInvoiceTestSubsite(mainCtx, 10)
	sub20Ctx := withInvoiceTestSubsite(mainCtx, 20)

	tr := true
	baseURL := srv.URL
	apiKey := "test-subsite-inv-key"
	_, err := svc.UpdateConfig(mainCtx, UpdateInvoiceConfigRequest{
		Enabled:    &tr,
		APIBaseURL: &baseURL,
		APIKey:     &apiKey,
	})
	require.NoError(t, err)

	// 1. Subsite 10 user on subsite 10 host: options, preview, submit succeed for CNY payment orders,
	// while subsite-issued redeem codes (even balance type) are blocked from VAT invoicing (H-01).
	opts, err := svc.GetUserOptions(sub10Ctx, 42)
	require.NoError(t, err)
	require.True(t, opts.Enabled)

	_, err = svc.PreviewInvoice(sub10Ctx, 42, InvoicePreviewRequest{
		PaymentOrderIDs: []int64{2},
		RedeemCodeIDs:   []int64{201},
		Category:        "normal",
		Seller:          "default",
		TaxRate:         "EXEMPT",
	})
	require.ErrorIs(t, err, ErrRedeemTypeUnsupported)

	prev, err := svc.PreviewInvoice(sub10Ctx, 42, InvoicePreviewRequest{
		PaymentOrderIDs: []int64{2},
		Category:        "normal",
		Seller:          "default",
		TaxRate:         "EXEMPT",
	})
	require.NoError(t, err)
	require.Equal(t, 1, prev.OrderCount)
	require.Equal(t, 150.0, prev.InvoiceAmountCNY)
	require.Equal(t, 6.0, prev.FeeAmountCNY)

	// 2. Cross-tenant host rejections (user 42 on subsite 20 host, main user 7 on subsite 10 host).
	_, err = svc.GetUserOptions(sub20Ctx, 42)
	require.ErrorIs(t, err, ErrInvoiceDisabled)
	_, err = svc.PreviewInvoice(sub20Ctx, 42, InvoicePreviewRequest{PaymentOrderIDs: []int64{2}, Category: "normal", Seller: "default", TaxRate: "EXEMPT"})
	require.ErrorIs(t, err, ErrInvoiceDisabled)
	_, _, err = svc.SubmitInvoiceRequest(sub20Ctx, 42, SubmitInvoiceRequestInput{PaymentOrderIDs: []int64{2}, BuyerName: "测试", Category: "normal", Seller: "default", TaxRate: "EXEMPT"})
	require.ErrorIs(t, err, ErrInvoiceDisabled)
	_, err = svc.ListMyInvoices(sub20Ctx, 42, InvoiceListParams{Page: 1, PageSize: 20})
	require.ErrorIs(t, err, ErrInvoiceDisabled)
	_, err = svc.GetUserOptions(sub10Ctx, 7)
	require.ErrorIs(t, err, ErrInvoiceDisabled)

	// 3. Cross-tenant item rejections & subsite_bonus rejection on subsite 10 host.
	for _, badOrderID := range []int64{3, 4} {
		_, err = svc.PreviewInvoice(sub10Ctx, 42, InvoicePreviewRequest{PaymentOrderIDs: []int64{badOrderID}, Category: "normal", Seller: "default", TaxRate: "EXEMPT"})
		require.ErrorIs(t, err, ErrInvoiceDisabled)
		_, _, err = svc.SubmitInvoiceRequest(sub10Ctx, 42, SubmitInvoiceRequestInput{PaymentOrderIDs: []int64{badOrderID}, BuyerName: "测试", Category: "normal", Seller: "default", TaxRate: "EXEMPT"})
		require.ErrorIs(t, err, ErrInvoiceDisabled)
	}
	_, err = svc.PreviewInvoice(sub10Ctx, 42, InvoicePreviewRequest{RedeemCodeIDs: []int64{202}, Category: "normal", Seller: "default", TaxRate: "EXEMPT"})
	require.ErrorIs(t, err, ErrRedeemTypeUnsupported)
	_, err = svc.PreviewInvoice(sub10Ctx, 42, InvoicePreviewRequest{RedeemCodeIDs: []int64{203}, Category: "normal", Seller: "default", TaxRate: "EXEMPT"})
	require.ErrorIs(t, err, ErrInvoiceDisabled)

	// 4. Submit main-site invoice AND subsite-10 invoice, verifying zero-trace white-label on end-user responses.
	_, _, err = svc.SubmitInvoiceRequest(mainCtx, 7, SubmitInvoiceRequestInput{
		PaymentOrderIDs: []int64{1},
		IdempotencyKey:  "main-idem-1",
		BuyerName:       "主站企业",
		Category:        "normal",
		Seller:          "default",
		TaxRate:         "EXEMPT",
	})
	require.NoError(t, err)

	_, _, err = svc.SubmitInvoiceRequest(sub10Ctx, 42, SubmitInvoiceRequestInput{
		PaymentOrderIDs: []int64{2},
		RedeemCodeIDs:   []int64{201},
		IdempotencyKey:  "sub10-idem-blocked-redeem",
		BuyerName:       "分站企业",
		Category:        "normal",
		Seller:          "default",
		TaxRate:         "EXEMPT",
	})
	require.ErrorIs(t, err, ErrRedeemTypeUnsupported)

	subReq, replay, err := svc.SubmitInvoiceRequest(sub10Ctx, 42, SubmitInvoiceRequestInput{
		PaymentOrderIDs: []int64{2},
		IdempotencyKey:  "sub10-idem-1",
		BuyerName:       "分站企业",
		Category:        "normal",
		Seller:          "default",
		TaxRate:         "EXEMPT",
	})
	require.NoError(t, err)
	require.False(t, replay)
	require.Zero(t, subReq.SubsiteID)
	require.Empty(t, subReq.SubsiteName)
	require.Empty(t, subReq.SubsiteDomain)
	rawSubJSON, err := json.Marshal(subReq)
	require.NoError(t, err)
	require.NotContains(t, string(rawSubJSON), "subsite_")

	// End-user ListMyInvoices & GetMyInvoice strip subsite attribution completely.
	myList, err := svc.ListMyInvoices(sub10Ctx, 42, InvoiceListParams{Page: 1, PageSize: 20, Source: "subsite"})
	require.NoError(t, err)
	require.Len(t, myList.Items, 1)
	require.Zero(t, myList.Items[0].SubsiteID)
	require.Empty(t, myList.Items[0].SubsiteName)
	require.Empty(t, myList.Items[0].SubsiteDomain)

	myGot, err := svc.GetMyInvoice(sub10Ctx, 42, subReq.ID)
	require.NoError(t, err)
	require.Zero(t, myGot.SubsiteID)

	// GetActiveOrderInvoiceMap returns badge on matching subsite host, nil on mismatched subsite host.
	orderMapOK, err := svc.GetActiveOrderInvoiceMap(sub10Ctx, 42, []int64{2})
	require.NoError(t, err)
	require.Contains(t, orderMapOK, int64(2))
	orderMapCross, err := svc.GetActiveOrderInvoiceMap(sub20Ctx, 42, []int64{2})
	require.NoError(t, err)
	require.Empty(t, orderMapCross)

	// EnrichRedeemHistoryForUser excludes all subsite redeem codes from VAT invoicing (H-01)
	// as well as cross-tenant and main-site codes on a subsite host.
	sid10 := int64(10)
	sid20 := int64(20)
	enriched, err := svc.EnrichRedeemHistoryForUser(sub10Ctx, 42, []RedeemCodeSnapshot{
		{ID: 201, SubsiteID: &sid10, Type: RedeemTypeBalance, Value: 50, Status: StatusUsed},
		{ID: 202, SubsiteID: &sid10, Type: domain.RedeemTypeSubsiteBonus, Value: 50, Status: StatusUsed},
		{ID: 203, SubsiteID: &sid20, Type: RedeemTypeBalance, Value: 50, Status: StatusUsed},
		{ID: 204, SubsiteID: nil, Type: RedeemTypeBalance, Value: 50, Status: StatusUsed},
		{ID: 205, SubsiteID: &sid10, Type: RedeemTypeBalance, Value: 40, Status: StatusUsed},
	})
	require.NoError(t, err)
	require.Empty(t, enriched)

	// 5. Super-admin unified visibility, source filtering, detail, and approval on subsite invoice.
	allAdmin, err := svc.ListAdminInvoices(mainCtx, InvoiceListParams{Page: 1, PageSize: 20})
	require.NoError(t, err)
	require.Equal(t, int64(2), allAdmin.Total)

	subOnlyAdmin, err := svc.ListAdminInvoices(mainCtx, InvoiceListParams{Page: 1, PageSize: 20, Source: "subsite"})
	require.NoError(t, err)
	require.Equal(t, int64(1), subOnlyAdmin.Total)
	require.Equal(t, int64(10), subOnlyAdmin.Items[0].SubsiteID)
	require.Equal(t, "星辰云", subOnlyAdmin.Items[0].SubsiteName)
	require.Equal(t, "star.example.com", subOnlyAdmin.Items[0].SubsiteDomain)

	mainOnlyAdmin, err := svc.ListAdminInvoices(mainCtx, InvoiceListParams{Page: 1, PageSize: 20, Source: "main"})
	require.NoError(t, err)
	require.Equal(t, int64(1), mainOnlyAdmin.Total)
	require.Zero(t, mainOnlyAdmin.Items[0].SubsiteID)

	detailAdmin, err := svc.GetAdminInvoice(mainCtx, subReq.ID)
	require.NoError(t, err)
	require.Equal(t, int64(10), detailAdmin.SubsiteID)
	require.Equal(t, "星辰云", detailAdmin.SubsiteName)
	require.Equal(t, "star.example.com", detailAdmin.SubsiteDomain)

	approved, err := svc.ApproveInvoiceRequest(mainCtx, 1, subReq.ID)
	require.NoError(t, err)
	require.Equal(t, InvoiceStatusQueued, approved.Status)
	require.Equal(t, int64(10), approved.SubsiteID)
	require.Equal(t, "星辰云", approved.SubsiteName)
	require.Equal(t, "star.example.com", approved.SubsiteDomain)

	// Subsite user sync still strips subsite attribution.
	syncedUser, err := svc.SyncMyInvoice(sub10Ctx, 42, subReq.ID)
	require.NoError(t, err)
	require.Equal(t, InvoiceStatusCompleted, syncedUser.Status)
	require.Zero(t, syncedUser.SubsiteID)
	require.Empty(t, syncedUser.SubsiteName)
	require.Empty(t, syncedUser.SubsiteDomain)
}

func TestNormalizeInvoiceTaxID(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "empty personal invoice", in: "", want: ""},
		{name: "ascii spaces only", in: "   \t\r\n  ", want: ""},
		{name: "grouped spaces like issue 80", in: "9131 0000 ma00 0000 01", want: "91310000MA00000001"},
		{name: "unicode fullwidth and nbsp spaces", in: "9131\u30000000\u00a0ma00\t0000\r\n01", want: "91310000MA00000001"},
		{name: "control chars stripped", in: "9131\x000000\x7fMA00000001", want: "91310000MA00000001"},
		{name: "bounded after stripping whitespace", in: "  " + strings.Repeat("a b ", 25), want: strings.Repeat("AB", 25)},
		{name: "max 64 runes", in: strings.Repeat("a", 80), want: strings.Repeat("A", 64)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			require.Equal(t, tc.want, normalizeInvoiceTaxID(tc.in))
		})
	}
}

func TestSubmitAndApproveInvoiceNormalizeBuyerTaxID(t *testing.T) {
	var mu sync.Mutex
	var capturedTaxID string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/options":
			_, _ = w.Write([]byte(`{"rates":{"EXEMPT":"3.0","1%":"4.0"},"tax_rates":{"default_normal":["EXEMPT"],"default_special":["1%"]},"processing_days":"1-3"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/invoices":
			var body upstreaminvoice.CreateInvoiceRequest
			_ = json.NewDecoder(r.Body).Decode(&body)
			mu.Lock()
			capturedTaxID = body.Buyer.TaxID
			mu.Unlock()
			w.WriteHeader(http.StatusAccepted)
			_ = json.NewEncoder(w).Encode(upstreaminvoice.InvoiceSnapshot{
				ID:             "inv_tax_1",
				Request:        body,
				Charge:         "4.00",
				Status:         upstreaminvoice.StatusQueued,
				RedFlushStatus: upstreaminvoice.RedFlushStatusNone,
			})
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	settingRepo := newMemInvoiceSettingRepo()
	repo := newMemInvoiceRepo()
	repo.userBalance = decimal.NewFromInt(100)
	repo.orders[1] = InvoiceEligibleOrder{ID: 1, UserID: 7, OutTradeNo: "o1", OrderType: payment.OrderTypeBalance, Status: OrderStatusCompleted, Amount: decimal.NewFromInt(100), PayAmount: decimal.NewFromInt(100), Currency: "CNY"}
	repo.orders[2] = InvoiceEligibleOrder{ID: 2, UserID: 7, OutTradeNo: "o2", OrderType: payment.OrderTypeBalance, Status: OrderStatusCompleted, Amount: decimal.NewFromInt(100), PayAmount: decimal.NewFromInt(100), Currency: "CNY"}
	repo.orders[3] = InvoiceEligibleOrder{ID: 3, UserID: 7, OutTradeNo: "o3", OrderType: payment.OrderTypeBalance, Status: OrderStatusCompleted, Amount: decimal.NewFromInt(100), PayAmount: decimal.NewFromInt(100), Currency: "CNY"}

	encKey := payment.EncryptionKey([]byte("0123456789abcdef0123456789abcdef"))
	svc := newTestInvoiceService(repo, settingRepo, nil, &fakeAuthInvalidator{}, encKey)
	setInvoiceClientForTest(svc, upstreaminvoice.NewClientForTest())

	ctx := context.Background()
	tr := true
	baseURL := srv.URL
	apiKey := "test-upstream-key"
	minAmt := 10.0
	_, err := svc.UpdateConfig(ctx, UpdateInvoiceConfigRequest{
		Enabled:      &tr,
		APIBaseURL:   &baseURL,
		APIKey:       &apiKey,
		MinAmountCNY: &minAmt,
	})
	require.NoError(t, err)

	// Personal normal invoice with empty tax ID stays allowed.
	personal, _, err := svc.SubmitInvoiceRequest(ctx, 7, SubmitInvoiceRequestInput{
		PaymentOrderIDs: []int64{1},
		BuyerName:       "个人",
		BuyerTaxID:      "   ",
		Category:        "normal",
		Seller:          "default",
		TaxRate:         "EXEMPT",
	})
	require.NoError(t, err)
	require.Empty(t, personal.BuyerTaxID)

	// Special invoice with empty tax ID is rejected with BUYER_TAX_ID_REQUIRED.
	_, _, err = svc.SubmitInvoiceRequest(ctx, 7, SubmitInvoiceRequestInput{
		PaymentOrderIDs: []int64{2},
		BuyerName:       "企业",
		BuyerTaxID:      "   ",
		Category:        "special",
		Seller:          "default",
		TaxRate:         "1%",
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "BUYER_TAX_ID_REQUIRED")

	// Special invoice whose tax ID is only 5 chars once whitespace is stripped is rejected with BUYER_TAX_ID_INVALID.
	_, _, err = svc.SubmitInvoiceRequest(ctx, 7, SubmitInvoiceRequestInput{
		PaymentOrderIDs: []int64{2},
		BuyerName:       "企业",
		BuyerTaxID:      "12 34 5",
		Category:        "special",
		Seller:          "default",
		TaxRate:         "1%",
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "BUYER_TAX_ID_INVALID")

	// Major-3: UTF-8 byte-length bypass ("测试" = 6 bytes) is rejected on both special and normal invoices.
	_, _, err = svc.SubmitInvoiceRequest(ctx, 7, SubmitInvoiceRequestInput{
		PaymentOrderIDs: []int64{2},
		BuyerName:       "企业",
		BuyerTaxID:      "测试",
		Category:        "special",
		Seller:          "default",
		TaxRate:         "1%",
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "BUYER_TAX_ID_INVALID")

	_, _, err = svc.SubmitInvoiceRequest(ctx, 7, SubmitInvoiceRequestInput{
		PaymentOrderIDs: []int64{2},
		BuyerName:       "企业",
		BuyerTaxID:      "测试汉字绕过",
		Category:        "normal",
		Seller:          "default",
		TaxRate:         "EXEMPT",
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "BUYER_TAX_ID_INVALID")

	// Non-standard lengths (e.g. 16 chars) are rejected while 15 / 18 / 20 ASCII alphanumeric tax IDs are accepted.
	_, _, err = svc.SubmitInvoiceRequest(ctx, 7, SubmitInvoiceRequestInput{
		PaymentOrderIDs: []int64{2},
		BuyerName:       "企业",
		BuyerTaxID:      "91310000MA000001",
		Category:        "normal",
		Seller:          "default",
		TaxRate:         "EXEMPT",
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "BUYER_TAX_ID_INVALID")
	require.True(t, isValidInvoiceTaxID("110101199001011"))      // 15 chars
	require.True(t, isValidInvoiceTaxID("91310000MA00000001"))   // 18 chars
	require.True(t, isValidInvoiceTaxID("91310000MA0000000100")) // 20 chars

	// Submit with internal ASCII + Unicode spaces normalizes stored BuyerTaxID and idempotency replays cleanly.
	company, _, err := svc.SubmitInvoiceRequest(ctx, 7, SubmitInvoiceRequestInput{
		PaymentOrderIDs: []int64{2},
		IdempotencyKey:  "tax-idem-1",
		BuyerName:       "测试有限公司",
		BuyerTaxID:      "9131 0000\u3000ma00\u00a00000 01",
		Category:        "special",
		Seller:          "default",
		TaxRate:         "1%",
	})
	require.NoError(t, err)
	require.Equal(t, "91310000MA00000001", company.BuyerTaxID)

	replay, isReplay, err := svc.SubmitInvoiceRequest(ctx, 7, SubmitInvoiceRequestInput{
		PaymentOrderIDs: []int64{2},
		IdempotencyKey:  "tax-idem-1",
		BuyerName:       "测试有限公司",
		BuyerTaxID:      "91310000MA00000001",
		Category:        "special",
		Seller:          "default",
		TaxRate:         "1%",
	})
	require.NoError(t, err)
	require.True(t, isReplay)
	require.Equal(t, company.ID, replay.ID)

	// Legacy row with spaces stored before this fix is also sanitized when sent upstream.
	legacy, _, err := svc.SubmitInvoiceRequest(ctx, 7, SubmitInvoiceRequestInput{
		PaymentOrderIDs: []int64{3},
		BuyerName:       "历史企业",
		BuyerTaxID:      "91310000MA00000002",
		Category:        "normal",
		Seller:          "default",
		TaxRate:         "EXEMPT",
	})
	require.NoError(t, err)
	repo.mu.Lock()
	repo.requests[legacy.ID].BuyerTaxID = "9131 0000 ma00 0000 02"
	repo.mu.Unlock()

	_, err = svc.ApproveInvoiceRequest(ctx, 1, legacy.ID)
	require.NoError(t, err)
	mu.Lock()
	gotUpstream := capturedTaxID
	mu.Unlock()
	require.Equal(t, "91310000MA00000002", gotUpstream)
}

func TestComputeInvoiceFeeWithOptionsIncludeFee(t *testing.T) {
	// 1. Standard 6000 CNY order at 3% upstream + 1% surcharge = 4% user fee.
	// Gross-up formula: I = 6000 / (1 - 0.04) = 6250.00, F = 250.00; upstream = 6250 * 3% = 187.50 (profit +62.50).
	orders := []InvoiceEligibleOrder{
		{ID: 1, OrderType: payment.OrderTypeBalance, Amount: decimal.NewFromInt(6000), PayAmount: decimal.NewFromInt(6000)},
	}
	calcOff, err := ComputeInvoiceFeeWithOptions(orders, decimal.NewFromInt(3), decimal.NewFromInt(1), decimal.Zero, false)
	require.NoError(t, err)
	require.Equal(t, "6000.00", calcOff.BaseAmountCNY.StringFixed(2))
	require.Equal(t, "6000.00", calcOff.InvoiceAmountCNY.StringFixed(2))
	require.Equal(t, "240.00", calcOff.FeeAmountCNY.StringFixed(2))
	require.Equal(t, "240.00000000", calcOff.FeeBalanceAmount.StringFixed(8))
	require.False(t, calcOff.IncludeFee)

	calcOn, err := ComputeInvoiceFeeWithOptions(orders, decimal.NewFromInt(3), decimal.NewFromInt(1), decimal.Zero, true)
	require.NoError(t, err)
	require.Equal(t, "6000.00", calcOn.BaseAmountCNY.StringFixed(2))
	require.Equal(t, "6250.00", calcOn.InvoiceAmountCNY.StringFixed(2))
	require.Equal(t, "250.00", calcOn.FeeAmountCNY.StringFixed(2))
	require.Equal(t, "250.00000000", calcOn.FeeBalanceAmount.StringFixed(8))
	require.True(t, calcOn.IncludeFee)

	// 2. Non-1:1 CNY->USD exchange rate (71.50 CNY -> $10 credited): gross-up I = 71.50 / 0.96 = 74.48,
	// F = 2.98, FeeBalance = 2.98 * 10 / 71.50 = 0.41678322 while credited_amount_total stays 10.00000000.
	fxOrders := []InvoiceEligibleOrder{
		{ID: 2, OrderType: payment.OrderTypeBalance, Amount: decimal.RequireFromString("10.00"), PayAmount: decimal.RequireFromString("71.50")},
	}
	calcFX, err := ComputeInvoiceFeeWithOptions(fxOrders, decimal.NewFromInt(3), decimal.NewFromInt(1), decimal.Zero, true)
	require.NoError(t, err)
	require.Equal(t, "71.50", calcFX.BaseAmountCNY.StringFixed(2))
	require.Equal(t, "74.48", calcFX.InvoiceAmountCNY.StringFixed(2))
	require.Equal(t, "10.00000000", calcFX.CreditedAmountTotal.StringFixed(8))
	require.Equal(t, "2.98", calcFX.FeeAmountCNY.StringFixed(2))
	require.Equal(t, "0.41678322", calcFX.FeeBalanceAmount.StringFixed(8))
	require.True(t, calcFX.IncludeFee)

	// 3. Major-1 zero-loss guarantee: 13% upstream + 1% surcharge = 14% on 1000 CNY -> I=1162.79, F=162.79;
	// upstream charge = 1162.79 * 13% = 151.1627 -> strictly zero loss (+11.63 margin).
	highTaxOrders := []InvoiceEligibleOrder{
		{ID: 3, OrderType: payment.OrderTypeBalance, Amount: decimal.NewFromInt(1000), PayAmount: decimal.NewFromInt(1000)},
	}
	calcHighTax, err := ComputeInvoiceFeeWithOptions(highTaxOrders, decimal.NewFromInt(13), decimal.NewFromInt(1), decimal.Zero, true)
	require.NoError(t, err)
	require.Equal(t, "1162.79", calcHighTax.InvoiceAmountCNY.StringFixed(2))
	require.Equal(t, "162.79", calcHighTax.FeeAmountCNY.StringFixed(2))
	upstreamFee := calcHighTax.InvoiceAmountCNY.Mul(decimal.NewFromInt(13)).Div(decimal.NewFromInt(100))
	require.True(t, calcHighTax.FeeAmountCNY.GreaterThanOrEqual(upstreamFee), "fee %s must cover upstream fee %s", calcHighTax.FeeAmountCNY, upstreamFee)

	// 4. Zero-surcharge edge cases where standard Round(2) would under-collect by a fraction of a cent:
	// RoundCeil guard ensures feeAmountCNY >= invoiceAmountCNY * upstreamRate / 100 for ALL base amounts.
	for _, tc := range []struct {
		base     string
		upstream int64
	}{
		{"1000.00", 13},
		{"10.00", 13},
		{"100.00", 6},
		{"0.01", 13},
	} {
		ord := []InvoiceEligibleOrder{{ID: 4, OrderType: payment.OrderTypeBalance, Amount: decimal.RequireFromString(tc.base), PayAmount: decimal.RequireFromString(tc.base)}}
		c, cErr := ComputeInvoiceFeeWithOptions(ord, decimal.NewFromInt(tc.upstream), decimal.Zero, decimal.Zero, true)
		require.NoError(t, cErr)
		upCost := c.InvoiceAmountCNY.Mul(decimal.NewFromInt(tc.upstream)).Div(decimal.NewFromInt(100))
		require.True(t, c.FeeAmountCNY.GreaterThanOrEqual(upCost), "base=%s rate=%d%% fee=%s < upstream=%s", tc.base, tc.upstream, c.FeeAmountCNY, upCost)
	}

	// 5. Combined fee rate >= 100% with include_fee=true returns ErrInvoiceInvalidFeeRate instead of dividing by zero.
	_, err = ComputeInvoiceFeeWithOptions(orders, decimal.NewFromInt(10), decimal.NewFromInt(90), decimal.Zero, true)
	require.ErrorIs(t, err, ErrInvoiceInvalidFeeRate)

	// 6. Zero fee rate: includeFee=true keeps InvoiceAmountCNY == BaseAmountCNY and effective IncludeFee=false.
	calcZeroFee, err := ComputeInvoiceFeeWithOptions(orders, decimal.Zero, decimal.Zero, decimal.Zero, true)
	require.NoError(t, err)
	require.Equal(t, "6000.00", calcZeroFee.BaseAmountCNY.StringFixed(2))
	require.Equal(t, "6000.00", calcZeroFee.InvoiceAmountCNY.StringFixed(2))
	require.Equal(t, "0.00", calcZeroFee.FeeAmountCNY.StringFixed(2))
	require.False(t, calcZeroFee.IncludeFee)
}

func TestInvoiceIncludeFeePreviewSubmitApproveIdempotencyAndRefund(t *testing.T) {
	ctx := context.Background()
	var (
		mu             sync.Mutex
		capturedAmount string
	)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/options":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"rates":{"EXEMPT":3,"ZERO":0},"tax_rates":{"default_normal":["EXEMPT","ZERO"]},"processing_days":"2-3"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/invoices":
			var body upstreaminvoice.CreateInvoiceRequest
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			mu.Lock()
			capturedAmount = body.Amount
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			_, _ = fmt.Fprintf(w, `{"id":"up_inc_1","status":"QUEUED","charge":"187.50","downloadable":false,"refunded":false,"red_flush_status":"NONE","request":{"order_id":%q,"amount":%q}}`, body.OrderID, body.Amount)
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/cancel"):
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"id":"up_inc_1","status":"CANCELLED","charge":"187.50","downloadable":false,"refunded":true,"red_flush_status":"NONE"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	encKey := payment.EncryptionKey([]byte("0123456789abcdef0123456789abcdef"))
	encAPIKey, err := payment.EncryptProviderConfig("test-key", encKey)
	require.NoError(t, err)
	settingRepo := newMemInvoiceSettingRepo()
	settingRepo.vals[SettingKeyInvoiceEnabled] = "true"
	settingRepo.vals[SettingKeyInvoiceAPIBaseURL] = upstream.URL
	settingRepo.vals[SettingKeyInvoiceAPIKey] = encAPIKey
	settingRepo.vals[SettingKeyInvoiceFeeSurchargePercent] = "1"
	settingRepo.vals[SettingKeyInvoiceMinAmountCNY] = "10"

	repo := newMemInvoiceRepo()
	repo.userBalance = decimal.NewFromInt(500)
	repo.orders[1] = InvoiceEligibleOrder{
		ID:          1,
		UserID:      7,
		OutTradeNo:  "ORD-6000",
		OrderType:   payment.OrderTypeBalance,
		PaymentType: "alipay",
		ProviderKey: "alipay",
		Status:      OrderStatusCompleted,
		Amount:      decimal.NewFromInt(6000),
		PayAmount:   decimal.NewFromInt(6000),
		Currency:    payment.DefaultPaymentCurrency,
	}
	repo.orders[2] = InvoiceEligibleOrder{
		ID:          2,
		UserID:      7,
		OutTradeNo:  "ORD-HUGE",
		OrderType:   payment.OrderTypeBalance,
		PaymentType: "alipay",
		ProviderKey: "alipay",
		Status:      OrderStatusCompleted,
		Amount:      decimal.RequireFromString("9999999990.00"),
		PayAmount:   decimal.RequireFromString("9999999990.00"),
		Currency:    payment.DefaultPaymentCurrency,
	}

	svc := newTestInvoiceService(repo, settingRepo, nil, nil, encKey)
	setInvoiceClientForTest(svc, upstreaminvoice.NewClientForTest())

	// 1. Preview without include_fee keeps legacy 6000.00 face value.
	prevOff, err := svc.PreviewInvoice(ctx, 7, InvoicePreviewRequest{
		PaymentOrderIDs: []int64{1},
		Category:        "normal",
		Seller:          "default",
		TaxRate:         "EXEMPT",
	})
	require.NoError(t, err)
	require.Equal(t, 6000.0, prevOff.BaseAmountCNY)
	require.Equal(t, 6000.0, prevOff.InvoiceAmountCNY)
	require.Equal(t, 240.0, prevOff.FeeAmountCNY)
	require.Equal(t, 240.0, prevOff.FeeBalanceAmount)
	require.False(t, prevOff.IncludeFee)

	// 2. Preview with include_fee=true yields grossed-up 6250.00 and fee 250.00 (6000 / 0.96).
	prevOn, err := svc.PreviewInvoice(ctx, 7, InvoicePreviewRequest{
		PaymentOrderIDs: []int64{1},
		Category:        "normal",
		Seller:          "default",
		TaxRate:         "EXEMPT",
		IncludeFee:      true,
	})
	require.NoError(t, err)
	require.Equal(t, 6000.0, prevOn.BaseAmountCNY)
	require.Equal(t, 6250.0, prevOn.InvoiceAmountCNY)
	require.Equal(t, 250.0, prevOn.FeeAmountCNY)
	require.Equal(t, 250.0, prevOn.FeeBalanceAmount)
	require.True(t, prevOn.IncludeFee)

	// 3. Upper bound guard: grossed-up face value > 9999999999.99 is rejected cleanly.
	_, err = svc.PreviewInvoice(ctx, 7, InvoicePreviewRequest{
		PaymentOrderIDs: []int64{2},
		Category:        "normal",
		Seller:          "default",
		TaxRate:         "EXEMPT",
		IncludeFee:      true,
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "INVOICE_AMOUNT_EXCEEDS_MAX")

	// 4. Submit with include_fee=true matches preview identically.
	created, replay, err := svc.SubmitInvoiceRequest(ctx, 7, SubmitInvoiceRequestInput{
		PaymentOrderIDs: []int64{1},
		IdempotencyKey:  "inc-fee-idem-1",
		BuyerName:       "含税开票测试有限公司",
		Category:        "normal",
		Seller:          "default",
		TaxRate:         "EXEMPT",
		IncludeFee:      true,
	})
	require.NoError(t, err)
	require.False(t, replay)
	require.Equal(t, prevOn.InvoiceAmountCNY, created.InvoiceAmountCNY)
	require.Equal(t, 6000.0, created.BaseAmountCNY)
	require.Equal(t, 6250.0, created.InvoiceAmountCNY)
	require.Equal(t, 250.0, created.FeeAmountCNY)
	require.Equal(t, 250.0, created.FeeBalanceAmount)
	require.True(t, created.IncludeFee)
	require.Equal(t, "250.00", repo.userBalance.StringFixed(2))

	// 5. Idempotent replay with same include_fee=true succeeds without double charge.
	replayed, isReplay, err := svc.SubmitInvoiceRequest(ctx, 7, SubmitInvoiceRequestInput{
		PaymentOrderIDs: []int64{1},
		IdempotencyKey:  "inc-fee-idem-1",
		BuyerName:       "含税开票测试有限公司",
		Category:        "normal",
		Seller:          "default",
		TaxRate:         "EXEMPT",
		IncludeFee:      true,
	})
	require.NoError(t, err)
	require.True(t, isReplay)
	require.Equal(t, created.ID, replayed.ID)
	require.True(t, replayed.IncludeFee)
	require.Equal(t, "250.00", repo.userBalance.StringFixed(2))

	// 6. Same idempotency key with include_fee toggled to false conflicts (409).
	_, _, err = svc.SubmitInvoiceRequest(ctx, 7, SubmitInvoiceRequestInput{
		PaymentOrderIDs: []int64{1},
		IdempotencyKey:  "inc-fee-idem-1",
		BuyerName:       "含税开票测试有限公司",
		Category:        "normal",
		Seller:          "default",
		TaxRate:         "EXEMPT",
		IncludeFee:      false,
	})
	require.ErrorIs(t, err, ErrInvoiceIdempConflict)

	// 7. Approve submits 6250.00 to upstream and persists upstream_charge_cny (187.50).
	approved, err := svc.ApproveInvoiceRequest(ctx, 1, created.ID)
	require.NoError(t, err)
	mu.Lock()
	gotAmt := capturedAmount
	mu.Unlock()
	require.Equal(t, "6250.00", gotAmt)
	require.Equal(t, 187.5, approved.UpstreamChargeCNY)

	// 8. Cancel refunds exact persisted fee_balance_amount (250.00) and releases order lock.
	cancelled, err := svc.CancelInvoiceRequest(ctx, 1, created.ID, "用户改开")
	require.NoError(t, err)
	require.Equal(t, InvoiceStatusCancelled, cancelled.Status)
	require.True(t, cancelled.FeeRefunded)
	require.Equal(t, "500.00", repo.userBalance.StringFixed(2))
	require.Zero(t, repo.activeOrders[1])
}

func TestInvoiceAutoApproveGuardrailsAndUpstreamOutcomes(t *testing.T) {
	ctx := context.Background()
	var (
		mu              sync.Mutex
		upstreamMode    = "ok"
		createCalls     int
		lastCreatedNo   string
		lastCreatedItem string
	)
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/v1/options":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"rates":{"EXEMPT":3,"1%":4,"13%":13},"tax_rates":{"default_normal":["EXEMPT"],"default_special":["1%","13%"]},"processing_days":"1-2"}`))
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/invoices":
			var body upstreaminvoice.CreateInvoiceRequest
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			mu.Lock()
			createCalls++
			lastCreatedNo = body.OrderID
			lastCreatedItem = body.Item
			mode := upstreamMode
			mu.Unlock()
			w.Header().Set("Content-Type", "application/json")
			switch mode {
			case "reject_409":
				w.WriteHeader(http.StatusConflict)
				_, _ = w.Write([]byte(`{"error":{"code":"insufficient_balance","message":"merchant quota exhausted"}}`))
			case "error_500":
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"error":{"code":"internal_error","message":"upstream timeout"}}`))
			default:
				_, _ = fmt.Fprintf(w, `{"id":"up_auto_%d","status":"QUEUED","charge":"3.00","downloadable":false,"refunded":false,"red_flush_status":"NONE","request":{"order_id":%q,"amount":%q}}`, createCalls, body.OrderID, body.Amount)
			}
		default:
			http.NotFound(w, r)
		}
	}))
	defer upstream.Close()

	encKey := payment.EncryptionKey([]byte("0123456789abcdef0123456789abcdef"))
	encAPIKey, err := payment.EncryptProviderConfig("test-key", encKey)
	require.NoError(t, err)
	settingRepo := newMemInvoiceSettingRepo()
	settingRepo.vals[SettingKeyInvoiceEnabled] = "true"
	settingRepo.vals[SettingKeyInvoiceAPIBaseURL] = upstream.URL
	settingRepo.vals[SettingKeyInvoiceAPIKey] = encAPIKey
	settingRepo.vals[SettingKeyInvoiceFeeSurchargePercent] = "1"
	settingRepo.vals[SettingKeyInvoiceDefaultItem] = "技术服务费"
	settingRepo.vals[SettingKeyInvoiceMinAmountCNY] = "1"
	settingRepo.vals[SettingKeyInvoiceAutoApproveEnabled] = "true"
	settingRepo.vals[SettingKeyInvoiceAutoApproveMaxAmountCNY] = "200.00"

	repo := newMemInvoiceRepo()
	repo.userBalance = decimal.NewFromInt(1000)
	addOrder := func(id int64, pay float64) {
		repo.orders[id] = InvoiceEligibleOrder{
			ID:          id,
			UserID:      7,
			OutTradeNo:  fmt.Sprintf("ORD-%d", id),
			OrderType:   payment.OrderTypeBalance,
			PaymentType: "alipay",
			ProviderKey: "alipay",
			Status:      OrderStatusCompleted,
			Amount:      decimal.NewFromFloat(pay),
			PayAmount:   decimal.NewFromFloat(pay),
			Currency:    payment.DefaultPaymentCurrency,
		}
	}
	addOrder(1, 100) // eligible for auto-approve
	addOrder(2, 50)  // mixed with redeem -> manual
	addOrder(3, 250) // over 200 cap -> manual
	addOrder(4, 100) // custom item -> manual
	addOrder(5, 100) // special VAT with valid tax ID -> auto-approve
	addOrder(6, 100) // upstream 500 -> UNKNOWN, HTTP 200
	addOrder(7, 100) // upstream 409 quota -> PENDING_REVIEW, HTTP 200
	addOrder(8, 195) // include_fee=true gross-up 195/0.96=203.13 > 200 cap -> manual
	repo.redeemCodes[901] = InvoiceEligibleRedeemCode{
		ID:          901,
		UserID:      7,
		HasUsedBy:   true,
		Code:        "FREE-GIFT-01",
		CodePrefix:  "FREEGIFT",
		CodeDisplay: "FREE****",
		Type:        RedeemTypeBalance,
		Value:       decimal.NewFromInt(100),
		Status:      StatusUsed,
	}

	svc := newTestInvoiceService(repo, settingRepo, nil, nil, encKey)
	setInvoiceClientForTest(svc, upstreaminvoice.NewClientForTest())

	// 1. Pure online paid CNY normal invoice with default item within limit -> auto-approved with reviewed_by=nil.
	req1, replay1, err := svc.SubmitInvoiceRequest(ctx, 7, SubmitInvoiceRequestInput{
		PaymentOrderIDs: []int64{1},
		IdempotencyKey:  "auto-ok-1",
		BuyerName:       "自动过审测试企业",
		BuyerTaxID:      "91310000MA00000001",
		Category:        "normal",
		Seller:          "default",
		TaxRate:         "EXEMPT",
	})
	require.NoError(t, err)
	require.False(t, replay1)
	require.Equal(t, InvoiceStatusQueued, req1.Status)
	require.Nil(t, req1.ReviewedBy, "auto-approved invoice must keep reviewed_by=NULL")
	require.NotNil(t, req1.ReviewedAt)
	require.Equal(t, "up_auto_1", req1.UpstreamInvoiceID)
	mu.Lock()
	require.Equal(t, 1, createCalls)
	require.Equal(t, req1.InvoiceNo, lastCreatedNo)
	require.Equal(t, "技术服务费", lastCreatedItem)
	mu.Unlock()

	// Idempotent replay after auto-approve returns stored QUEUED status without re-calling upstream.
	rep1, isRep1, err := svc.SubmitInvoiceRequest(ctx, 7, SubmitInvoiceRequestInput{
		PaymentOrderIDs: []int64{1},
		IdempotencyKey:  "auto-ok-1",
		BuyerName:       "自动过审测试企业",
		BuyerTaxID:      "91310000MA00000001",
		Category:        "normal",
		Seller:          "default",
		TaxRate:         "EXEMPT",
	})
	require.NoError(t, err)
	require.True(t, isRep1)
	require.Equal(t, InvoiceStatusQueued, rep1.Status)
	mu.Lock()
	require.Equal(t, 1, createCalls)
	mu.Unlock()

	// 2. Critical-1 guardrail: ANY redeem code (mixed with real order or pure redeem) forces PENDING_REVIEW.
	reqRedeem, _, err := svc.SubmitInvoiceRequest(ctx, 7, SubmitInvoiceRequestInput{
		PaymentOrderIDs: []int64{2},
		RedeemCodeIDs:   []int64{901},
		BuyerName:       "兑换码混开企业",
		Category:        "normal",
		Seller:          "default",
		TaxRate:         "EXEMPT",
	})
	require.NoError(t, err)
	require.Equal(t, InvoiceStatusPendingReview, reqRedeem.Status)
	require.Nil(t, reqRedeem.ReviewedBy)

	repo.redeemCodes[902] = InvoiceEligibleRedeemCode{
		ID:          902,
		UserID:      7,
		HasUsedBy:   true,
		Code:        "FREE-GIFT-02",
		CodePrefix:  "FREEGIFT",
		CodeDisplay: "FREE****",
		Type:        RedeemTypeBalance,
		Value:       decimal.NewFromInt(50),
		Status:      StatusUsed,
	}
	reqPureRedeem, _, err := svc.SubmitInvoiceRequest(ctx, 7, SubmitInvoiceRequestInput{
		RedeemCodeIDs: []int64{902},
		BuyerName:     "纯兑换码企业",
		Category:      "normal",
		Seller:        "default",
		TaxRate:       "EXEMPT",
	})
	require.NoError(t, err)
	require.Equal(t, InvoiceStatusPendingReview, reqPureRedeem.Status)
	require.Nil(t, reqPureRedeem.ReviewedBy)

	// 3. Max amount cap guardrail: > 200.00 falls back to PENDING_REVIEW.
	reqOverCap, _, err := svc.SubmitInvoiceRequest(ctx, 7, SubmitInvoiceRequestInput{
		PaymentOrderIDs: []int64{3},
		BuyerName:       "超限额企业",
		Category:        "normal",
		Seller:          "default",
		TaxRate:         "EXEMPT",
	})
	require.NoError(t, err)
	require.Equal(t, InvoiceStatusPendingReview, reqOverCap.Status)

	// 3b. Grossed-up include_fee face value (195 / 0.96 = 203.13 > 200) also falls back to PENDING_REVIEW.
	reqOverCapGrossUp, _, err := svc.SubmitInvoiceRequest(ctx, 7, SubmitInvoiceRequestInput{
		PaymentOrderIDs: []int64{8},
		BuyerName:       "含税超限企业",
		Category:        "normal",
		Seller:          "default",
		TaxRate:         "EXEMPT",
		IncludeFee:      true,
	})
	require.NoError(t, err)
	require.Equal(t, InvoiceStatusPendingReview, reqOverCapGrossUp.Status)

	// 4. Major-3 guardrail: custom item_name falls back to PENDING_REVIEW.
	reqCustomItem, _, err := svc.SubmitInvoiceRequest(ctx, 7, SubmitInvoiceRequestInput{
		PaymentOrderIDs: []int64{4},
		BuyerName:       "自定义品名企业",
		ItemName:        "餐饮费",
		Category:        "normal",
		Seller:          "default",
		TaxRate:         "EXEMPT",
	})
	require.NoError(t, err)
	require.Equal(t, InvoiceStatusPendingReview, reqCustomItem.Status)

	// 5. Special VAT invoice with valid tax ID, default item, and real online CNY orders -> auto-approved.
	reqSpecial, _, err := svc.SubmitInvoiceRequest(ctx, 7, SubmitInvoiceRequestInput{
		PaymentOrderIDs: []int64{5},
		BuyerName:       "专票测试企业",
		BuyerTaxID:      "91310000MA00000002",
		Category:        "special",
		Seller:          "default",
		TaxRate:         "1%",
	})
	require.NoError(t, err)
	require.Equal(t, InvoiceStatusQueued, reqSpecial.Status)
	require.Nil(t, reqSpecial.ReviewedBy, "auto-approved special VAT invoice must keep reviewed_by=NULL")
	require.NotNil(t, reqSpecial.ReviewedAt)
	require.Equal(t, "up_auto_2", reqSpecial.UpstreamInvoiceID)

	// Guarded requests (2..4) did not call upstream; only normal #1 and special #5 did.
	mu.Lock()
	require.Equal(t, 2, createCalls)
	upstreamMode = "error_500"
	mu.Unlock()

	// Defense-in-depth helper guardrails: special VAT without tax ID and unknown categories never auto-approve.
	guardCfg := &invoiceResolvedConfig{
		InvoiceConfig: InvoiceConfig{
			Enabled:            true,
			AutoApproveEnabled: true,
			DefaultItem:        "技术服务费",
		},
	}
	baseReq := &InvoiceRequest{
		Status:   InvoiceStatusPendingReview,
		Orders:   []InvoiceRequestOrder{{PaymentOrderID: 1}},
		Category: upstreaminvoice.CategorySpecial,
	}
	require.False(t, isInvoiceAutoApproveEligible(guardCfg, baseReq, "技术服务费"), "special VAT without tax ID must not auto-approve")
	baseReq.BuyerTaxID = "INVALID!"
	require.False(t, isInvoiceAutoApproveEligible(guardCfg, baseReq, "技术服务费"), "special VAT with invalid tax ID must not auto-approve")
	baseReq.BuyerTaxID = "91310000MA00000002"
	require.True(t, isInvoiceAutoApproveEligible(guardCfg, baseReq, "技术服务费"), "special VAT with valid tax ID should auto-approve")
	baseReq.Category = "paper_special"
	require.False(t, isInvoiceAutoApproveEligible(guardCfg, baseReq, "技术服务费"), "unknown category must not auto-approve")

	// 6. Upstream 5xx / timeout during auto-approve -> persists UNKNOWN and returns err==nil (HTTP 200).
	reqUnknown, _, err := svc.SubmitInvoiceRequest(ctx, 7, SubmitInvoiceRequestInput{
		PaymentOrderIDs: []int64{6},
		BuyerName:       "上游超时企业",
		Category:        "normal",
		Seller:          "default",
		TaxRate:         "EXEMPT",
	})
	require.NoError(t, err)
	require.Equal(t, InvoiceStatusUnknown, reqUnknown.Status)
	require.Nil(t, reqUnknown.ReviewedBy)

	// 7. Upstream deterministic rejection (409 quota exhausted) -> reverts to PENDING_REVIEW and returns err==nil (HTTP 200).
	mu.Lock()
	upstreamMode = "reject_409"
	mu.Unlock()
	reqReverted, _, err := svc.SubmitInvoiceRequest(ctx, 7, SubmitInvoiceRequestInput{
		PaymentOrderIDs: []int64{7},
		BuyerName:       "上游配额不足企业",
		Category:        "normal",
		Seller:          "default",
		TaxRate:         "EXEMPT",
	})
	require.NoError(t, err)
	require.Equal(t, InvoiceStatusPendingReview, reqReverted.Status)
	require.Nil(t, reqReverted.ReviewedBy)
	require.Nil(t, reqReverted.ReviewedAt)
}

func TestInvoiceAutoApproveConfigValidationAndDefaults(t *testing.T) {
	ctx := context.Background()
	settingRepo := newMemInvoiceSettingRepo()
	encKey := payment.EncryptionKey([]byte("0123456789abcdef0123456789abcdef"))
	svc := newTestInvoiceService(newMemInvoiceRepo(), settingRepo, nil, nil, encKey)

	// Defaults: safe off + 0 (no extra limit).
	cfg, err := svc.GetConfig(ctx)
	require.NoError(t, err)
	require.False(t, cfg.AutoApproveEnabled)
	require.Equal(t, 0.0, cfg.AutoApproveMaxAmountCNY)

	// Invalid negative or 3-decimal max amount rejected.
	neg := -10.0
	_, err = svc.UpdateConfig(ctx, UpdateInvoiceConfigRequest{AutoApproveMaxAmountCNY: &neg})
	require.Error(t, err)
	require.Contains(t, err.Error(), "INVALID_INVOICE_AUTO_APPROVE_MAX_AMOUNT")

	threeDec := 99.123
	_, err = svc.UpdateConfig(ctx, UpdateInvoiceConfigRequest{AutoApproveMaxAmountCNY: &threeDec})
	require.Error(t, err)
	require.Contains(t, err.Error(), "INVALID_INVOICE_AUTO_APPROVE_MAX_AMOUNT")

	// Valid toggle + cap persist and reload cleanly.
	tr := true
	capAmt := 500.5
	updated, err := svc.UpdateConfig(ctx, UpdateInvoiceConfigRequest{
		AutoApproveEnabled:      &tr,
		AutoApproveMaxAmountCNY: &capAmt,
	})
	require.NoError(t, err)
	require.True(t, updated.AutoApproveEnabled)
	require.Equal(t, 500.5, updated.AutoApproveMaxAmountCNY)

	reloaded, err := svc.GetConfig(ctx)
	require.NoError(t, err)
	require.True(t, reloaded.AutoApproveEnabled)
	require.Equal(t, 500.5, reloaded.AutoApproveMaxAmountCNY)
}

func TestComputeInvoiceFeeMixedOrderAntiArbitrageAndCurrencyGuard(t *testing.T) {
	// Major-5: Mixing a high-multiplier balance order ($100 / 100 CNY, rate=1.0),
	// a low-multiplier balance order ($140 / 1000 CNY, rate=0.14), and a subscription (1000 CNY)
	// with override=0 must convert each balance order at its own rate ($4.00 + $5.60) and
	// price the subscription at the highest balance-order rate (1.0 -> $40.00), totaling $49.60
	// rather than being dragged down to the diluted weighted average (~$27.36).
	mixed := []InvoiceEligibleOrder{
		{ID: 1, OrderType: payment.OrderTypeBalance, Amount: decimal.NewFromInt(100), PayAmount: decimal.NewFromInt(100)},
		{ID: 2, OrderType: payment.OrderTypeBalance, Amount: decimal.NewFromInt(140), PayAmount: decimal.NewFromInt(1000)},
		{ID: 3, OrderType: payment.OrderTypeSubscription, Amount: decimal.NewFromInt(1000), PayAmount: decimal.NewFromInt(1000)},
	}
	calc, err := ComputeInvoiceFee(mixed, decimal.NewFromInt(3), decimal.NewFromInt(1), decimal.Zero)
	require.NoError(t, err)
	require.Equal(t, "2100.00", calc.InvoiceAmountCNY.StringFixed(2))
	require.Equal(t, "84.00", calc.FeeAmountCNY.StringFixed(2))
	require.Equal(t, "49.60000000", calc.FeeBalanceAmount.StringFixed(8))

	// Pure mixed balance orders convert independently without cross-order dilution: 4.00 + 0.56 = 4.56.
	pureMixedBal := []InvoiceEligibleOrder{
		{ID: 1, OrderType: payment.OrderTypeBalance, Amount: decimal.NewFromInt(100), PayAmount: decimal.NewFromInt(100)},
		{ID: 2, OrderType: payment.OrderTypeBalance, Amount: decimal.NewFromInt(14), PayAmount: decimal.NewFromInt(100)},
	}
	calcBal, err := ComputeInvoiceFee(pureMixedBal, decimal.NewFromInt(3), decimal.NewFromInt(1), decimal.Zero)
	require.NoError(t, err)
	require.Equal(t, "4.56000000", calcBal.FeeBalanceAmount.StringFixed(8))

	// Zero-credit balance order cannot be bundled in auto mode to depress rates.
	badBal := []InvoiceEligibleOrder{
		{ID: 1, OrderType: payment.OrderTypeBalance, Amount: decimal.NewFromInt(100), PayAmount: decimal.NewFromInt(100)},
		{ID: 2, OrderType: payment.OrderTypeBalance, Amount: decimal.Zero, PayAmount: decimal.NewFromInt(100)},
	}
	_, err = ComputeInvoiceFee(badBal, decimal.NewFromInt(3), decimal.NewFromInt(1), decimal.Zero)
	require.ErrorIs(t, err, ErrInvoiceInvalidOrderRatio)

	// Minor-1: Missing provider_snapshot.currency only falls back to CNY for domestic channels.
	require.Equal(t, "CNY", InvoiceCurrencyFromSnapshotJSONForChannel([]byte(`{}`), "alipay", "alipay"))
	require.Equal(t, "CNY", InvoiceCurrencyFromSnapshotJSONForChannel([]byte(`{}`), "alipay_direct", "alipay"))
	require.Equal(t, "CNY", InvoiceCurrencyFromSnapshotJSONForChannel([]byte(`{}`), "wxpay", "wxpay"))
	require.Equal(t, "CNY", InvoiceCurrencyFromSnapshotJSONForChannel([]byte(`{}`), "wxpay", "easypay"))
	require.Equal(t, "", InvoiceCurrencyFromSnapshotJSONForChannel([]byte(`{}`), "stripe", "stripe"))
	require.Equal(t, "", InvoiceCurrencyFromSnapshotJSONForChannel([]byte(`{}`), "airwallex", "airwallex"))
	require.Equal(t, "", InvoiceCurrencyFromSnapshotJSONForChannel([]byte(`{}`), "alipay", "stripe"))
	require.Equal(t, "CNY", InvoiceCurrencyFromSnapshotJSONForChannel([]byte(`{"currency":"cny"}`), "alipay", "stripe"))
	require.Equal(t, "", InvoiceCurrencyFromSnapshotJSONForChannel([]byte(`{}`), "usdt_trc20", "easypay"))
	require.Equal(t, "", InvoiceCurrencyFromSnapshotJSONForChannel([]byte(`{}`), "", ""))
	require.Equal(t, "USD", InvoiceCurrencyFromSnapshotJSON([]byte(`{"currency":"USD"}`)))
	require.Equal(t, "", InvoiceCurrencyFromSnapshotJSON([]byte(`{}`)))
}

func TestPreviewInvoiceBlocksUnresolvedRefundAuditOrder(t *testing.T) {
	ctx := context.Background()
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"rates":{"EXEMPT":3},"tax_rates":{"default_normal":["EXEMPT"]},"processing_days":"1-2"}`))
	}))
	defer upstream.Close()

	encKey := payment.EncryptionKey([]byte("0123456789abcdef0123456789abcdef"))
	encAPIKey, err := payment.EncryptProviderConfig("test-key", encKey)
	require.NoError(t, err)
	settingRepo := newMemInvoiceSettingRepo()
	settingRepo.vals[SettingKeyInvoiceEnabled] = "true"
	settingRepo.vals[SettingKeyInvoiceAPIBaseURL] = upstream.URL
	settingRepo.vals[SettingKeyInvoiceAPIKey] = encAPIKey

	repo := newMemInvoiceRepo()
	repo.userBalance = decimal.NewFromInt(100)
	repo.orders[1] = InvoiceEligibleOrder{
		ID:                       1,
		UserID:                   7,
		OutTradeNo:               "ORD-REFUND-TIMEOUT",
		OrderType:                payment.OrderTypeBalance,
		PaymentType:              "alipay",
		ProviderKey:              "alipay",
		Status:                   OrderStatusCompleted,
		Amount:                   decimal.NewFromInt(100),
		PayAmount:                decimal.NewFromInt(100),
		HasUnresolvedRefundAudit: true,
		Currency:                 payment.DefaultPaymentCurrency,
	}

	svc := newTestInvoiceService(repo, settingRepo, nil, nil, encKey)
	setInvoiceClientForTest(svc, upstreaminvoice.NewClientForTest())

	_, err = svc.PreviewInvoice(ctx, 7, InvoicePreviewRequest{
		PaymentOrderIDs: []int64{1},
		Category:        "normal",
		Seller:          "default",
		TaxRate:         "EXEMPT",
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "ORDER_REFUND_PENDING")
}

func TestApproveSellerCapacityRevertsAndSyncUnknown404Recovers(t *testing.T) {
	ctx := context.Background()
	var syncCalls, getCalls int
	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodPost && r.URL.Path == "/api/v1/invoices":
			w.WriteHeader(http.StatusConflict)
			_, _ = w.Write([]byte(`{"error":{"code":"seller_capacity","message":"支持该票种和税率的同类出票公司均无足够可用额度，请稍后重试"},"request_id":"req_cap"}`))
		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/sync"):
			syncCalls++
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"记录不存在"},"request_id":"req_sync404"}`))
		case r.Method == http.MethodGet && strings.HasPrefix(r.URL.Path, "/api/v1/invoices/"):
			getCalls++
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"code":"not_found","message":"记录不存在"},"request_id":"req_get404"}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer upstream.Close()

	encKey := payment.EncryptionKey([]byte("0123456789abcdef0123456789abcdef"))
	encAPIKey, err := payment.EncryptProviderConfig("test-key", encKey)
	require.NoError(t, err)
	settingRepo := newMemInvoiceSettingRepo()
	settingRepo.vals[SettingKeyInvoiceEnabled] = "true"
	settingRepo.vals[SettingKeyInvoiceAPIBaseURL] = upstream.URL
	settingRepo.vals[SettingKeyInvoiceAPIKey] = encAPIKey

	repo := newMemInvoiceRepo()
	now := time.Now().Add(-2 * time.Minute)
	repo.requests[111] = &InvoiceRequest{
		ID:               111,
		InvoiceNo:        "INV-CAP-111",
		UserID:           22,
		Status:           InvoiceStatusPendingReview,
		InvoiceAmountCNY: 1200,
		BuyerName:        "Test Co",
		Category:         upstreaminvoice.CategoryNormal,
		Seller:           upstreaminvoice.SellerDefault,
		TaxRate:          "EXEMPT",
		ItemName:         "技术服务费",
		UpdatedAt:        now,
	}
	repo.requests[112] = &InvoiceRequest{
		ID:               112,
		InvoiceNo:        "INV-UNK-112",
		UserID:           22,
		Status:           InvoiceStatusUnknown,
		InvoiceAmountCNY: 500,
		LastError:        "invoice upstream error (http=409 code=seller_capacity): 无足够可用额度",
		UpdatedAt:        now,
	}
	repo.requests[113] = &InvoiceRequest{
		ID:                113,
		InvoiceNo:         "INV-UNK-WITH-ID-113",
		UserID:            22,
		Status:            InvoiceStatusUnknown,
		UpstreamInvoiceID: "up_existing_113",
		InvoiceAmountCNY:  3000,
		UpdatedAt:         now,
	}
	repo.requests[114] = &InvoiceRequest{
		ID:               114,
		InvoiceNo:        "INV-UNK-RECENT-114",
		UserID:           22,
		Status:           InvoiceStatusUnknown,
		InvoiceAmountCNY: 800,
		LastError:        "invoice upstream request failed: context deadline exceeded",
		UpdatedAt:        time.Now(),
	}

	svc := newTestInvoiceService(repo, settingRepo, nil, nil, encKey)
	setInvoiceClientForTest(svc, upstreaminvoice.NewClientForTest())

	// 1. Approve hitting 409 seller_capacity reverts immediately to PENDING_REVIEW with upstream message.
	_, err = svc.ApproveInvoiceRequest(ctx, 1, 111)
	require.Error(t, err)
	require.Contains(t, err.Error(), "INVOICE_UPSTREAM_REJECTED")
	require.Contains(t, err.Error(), "无足够可用额度")
	require.Equal(t, InvoiceStatusPendingReview, repo.requests[111].Status)

	// 2. Sync on UNKNOWN with empty UpstreamInvoiceID recovers to PENDING_REVIEW after double-404.
	recovered, err := svc.SyncAdminInvoice(ctx, 112)
	require.NoError(t, err)
	require.Equal(t, InvoiceStatusPendingReview, recovered.Status)
	require.Contains(t, recovered.LastError, "seller_capacity")
	require.Equal(t, 1, syncCalls)
	require.Equal(t, 1, getCalls)

	// 3. Sync on UNKNOWN that ALREADY has an UpstreamInvoiceID never reverts on 404.
	_, err = svc.SyncAdminInvoice(ctx, 113)
	require.Error(t, err)
	require.Contains(t, err.Error(), "INVOICE_SYNC_FAILED")
	require.Equal(t, InvoiceStatusUnknown, repo.requests[113].Status)

	// 4. A freshly UNKNOWN request stays UNKNOWN: the create call may still be in flight upstream,
	// so an immediate 404 must not unlock a retry/refund or credential rotation.
	_, err = svc.SyncAdminInvoice(ctx, 114)
	require.Error(t, err)
	require.Contains(t, err.Error(), "INVOICE_SYNC_FAILED")
	require.Equal(t, InvoiceStatusUnknown, repo.requests[114].Status)
	require.Equal(t, 3, syncCalls)
	require.Equal(t, 1, getCalls)
}
