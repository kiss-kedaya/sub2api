//go:build unit

package admin

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/payment"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/service/invoice"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type adminInvoiceRepoStub struct {
	requests       map[int64]*invoice.InvoiceRequest
	rejectCalls    int
	lastRejectID   int64
	lastReason     string
	lastListParams invoice.InvoiceListParams
}

func (s *adminInvoiceRepoStub) WithConfigLock(ctx context.Context, fn func(context.Context) error) error {
	return fn(ctx)
}

func (s *adminInvoiceRepoStub) GetUserBalanceSnapshot(context.Context, int64) (decimal.Decimal, decimal.Decimal, int64, error) {
	return decimal.Zero, decimal.Zero, 0, nil
}

func (s *adminInvoiceRepoStub) GetOrdersForInvoicePreview(context.Context, int64, []int64) ([]invoice.InvoiceEligibleOrder, error) {
	return nil, nil
}

func (s *adminInvoiceRepoStub) GetRedeemCodesForInvoicePreview(context.Context, int64, []int64) ([]invoice.InvoiceEligibleRedeemCode, error) {
	return nil, nil
}

func (s *adminInvoiceRepoStub) GetByUserAndIdempotencyKey(context.Context, int64, string) (*invoice.InvoiceRequest, error) {
	return nil, nil
}

func (s *adminInvoiceRepoStub) CreateInvoiceRequestAtomic(context.Context, invoice.CreateInvoiceRequestAtomicInput) (*invoice.InvoiceRequest, float64, bool, error) {
	return nil, 0, false, nil
}

func (s *adminInvoiceRepoStub) ClaimForApproveSubmit(context.Context, int64, int64, bool) (*invoice.InvoiceRequest, bool, error) {
	return nil, false, nil
}

func (s *adminInvoiceRepoStub) RevertSubmittingToPendingReview(context.Context, int64, time.Time, string) (*invoice.InvoiceRequest, error) {
	return nil, nil
}

func (s *adminInvoiceRepoStub) MarkSubmittingUnknown(context.Context, int64, *time.Time, string) (*invoice.InvoiceRequest, error) {
	return nil, nil
}

func (s *adminInvoiceRepoStub) RejectPendingRequestAtomic(_ context.Context, id, adminID int64, reason string) (*invoice.InvoiceRequest, float64, error) {
	s.rejectCalls++
	s.lastRejectID = id
	s.lastReason = reason
	req := s.requests[id]
	cp := *req
	cp.Status = invoice.InvoiceStatusRejected
	cp.ReviewedBy = &adminID
	cp.RejectReason = reason
	return &cp, 0, nil
}

func (s *adminInvoiceRepoStub) ApplyUpstreamStateAtomic(context.Context, invoice.ApplyUpstreamStateInput) (*invoice.InvoiceRequest, float64, bool, error) {
	return nil, 0, false, nil
}

func (s *adminInvoiceRepoStub) GetByID(_ context.Context, id int64) (*invoice.InvoiceRequest, error) {
	req, ok := s.requests[id]
	if !ok {
		return nil, service.ErrUserNotFound
	}
	cp := *req
	return &cp, nil
}

func (s *adminInvoiceRepoStub) GetByUserAndID(context.Context, int64, int64) (*invoice.InvoiceRequest, error) {
	return nil, nil
}

func (s *adminInvoiceRepoStub) List(_ context.Context, params invoice.InvoiceListParams) (*invoice.InvoiceListResult, error) {
	s.lastListParams = params
	return &invoice.InvoiceListResult{Items: []invoice.InvoiceRequest{}}, nil
}

func (s *adminInvoiceRepoStub) GetActiveOrderInvoiceMap(context.Context, int64, []int64) (map[int64]invoice.OrderInvoiceSummary, error) {
	return nil, nil
}

func (s *adminInvoiceRepoStub) GetActiveRedeemInvoiceMap(context.Context, int64, []int64) (map[int64]invoice.OrderInvoiceSummary, error) {
	return nil, nil
}

func (s *adminInvoiceRepoStub) HasActiveInvoiceForOrder(context.Context, int64) (bool, error) {
	return false, nil
}

func (s *adminInvoiceRepoStub) CountActiveUpstreamInvoices(context.Context) (int64, error) {
	return 0, nil
}

func (s *adminInvoiceRepoStub) CountUncertainUpstreamInvoices(context.Context) (int64, error) {
	return 0, nil
}

func TestAdminRejectAndCancelInvoice_OversizedBodyReturns413(t *testing.T) {
	gin.SetMode(gin.TestMode)

	repo := &adminInvoiceRepoStub{
		requests: map[int64]*invoice.InvoiceRequest{
			101: {
				ID:        101,
				InvoiceNo: "INV-ADMIN-101",
				UserID:    7,
				Status:    invoice.InvoiceStatusPendingReview,
			},
		},
	}
	settingRepo := &settingHandlerRepoStub{values: map[string]string{}}
	encKey := payment.EncryptionKey([]byte("0123456789abcdef0123456789abcdef"))
	invSvc := service.NewInvoiceService(repo, settingRepo, nil, nil, nil, encKey)

	h := NewPaymentHandler(nil, nil)
	h.SetInvoiceService(invSvc)

	doAction := func(action string, rawBody []byte) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		var bodyReader *bytes.Reader
		if rawBody != nil {
			bodyReader = bytes.NewReader(rawBody)
			c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/payment/invoices/101/"+action, bodyReader)
			c.Request.Header.Set("Content-Type", "application/json")
		} else {
			c.Request = httptest.NewRequest(http.MethodPost, "/api/v1/admin/payment/invoices/101/"+action, nil)
		}
		c.Params = gin.Params{{Key: "id", Value: "101"}}
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 1})
		if action == "reject" {
			h.RejectInvoice(c)
		} else {
			h.CancelInvoice(c)
		}
		return w
	}

	// Build a valid JSON body strictly larger than 1 MiB (maxAdminInvoiceReasonBodyBytes = 1<<20).
	oversizedPayload := []byte(`{"reason":"` + strings.Repeat("a", int(maxAdminInvoiceReasonBodyBytes)) + `"}`)
	require.Greater(t, int64(len(oversizedPayload)), maxAdminInvoiceReasonBodyBytes)

	// 1. Oversized (> 1 MiB) MUST return 413 on both RejectInvoice and CancelInvoice.
	for _, action := range []string{"reject", "cancel"} {
		w := doAction(action, oversizedPayload)
		require.Equal(t, http.StatusRequestEntityTooLarge, w.Code, "action=%s body=%s", action, w.Body.String())
		require.Contains(t, w.Body.String(), "Request body too large")
	}
	require.Equal(t, 0, repo.rejectCalls, "oversized payloads must fail before hitting service/repo")

	// 2. Malformed JSON and trailing content still return 400.
	wBad := doAction("reject", []byte(`{"reason":`))
	require.Equal(t, http.StatusBadRequest, wBad.Code)
	wTrailing := doAction("cancel", []byte(`{"reason":"ok"}{"extra":1}`))
	require.Equal(t, http.StatusBadRequest, wTrailing.Code)

	// 3. Empty body and valid <= 1 MiB JSON succeed cleanly.
	wEmptyReject := doAction("reject", nil)
	require.Equal(t, http.StatusOK, wEmptyReject.Code, wEmptyReject.Body.String())
	require.Equal(t, "", repo.lastReason)

	wEmptyCancel := doAction("cancel", []byte("   "))
	require.Equal(t, http.StatusOK, wEmptyCancel.Code, wEmptyCancel.Body.String())
	require.Equal(t, "管理员取消", repo.lastReason)

	wValidReject := doAction("reject", []byte(`{"reason":"抬头信息填写有误"}`))
	require.Equal(t, http.StatusOK, wValidReject.Code, wValidReject.Body.String())
	require.Equal(t, "抬头信息填写有误", repo.lastReason)
	require.Equal(t, 3, repo.rejectCalls)
}

func TestAdminListInvoices_SourceAndSubsiteFilter(t *testing.T) {
	gin.SetMode(gin.TestMode)

	repo := &adminInvoiceRepoStub{requests: map[int64]*invoice.InvoiceRequest{}}
	settingRepo := &settingHandlerRepoStub{values: map[string]string{}}
	encKey := payment.EncryptionKey([]byte("0123456789abcdef0123456789abcdef"))
	invSvc := service.NewInvoiceService(repo, settingRepo, nil, nil, nil, encKey)

	h := NewPaymentHandler(nil, nil)
	h.SetInvoiceService(invSvc)

	doList := func(query string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/payment/invoices"+query, nil)
		h.ListInvoices(c)
		return w
	}

	wAll := doList("?source=all")
	require.Equal(t, http.StatusOK, wAll.Code)
	require.Equal(t, "", repo.lastListParams.Source)
	require.True(t, repo.lastListParams.IncludeSubsiteMeta)

	wMain := doList("?source=main")
	require.Equal(t, http.StatusOK, wMain.Code)
	require.Equal(t, "main", repo.lastListParams.Source)
	require.True(t, repo.lastListParams.IncludeSubsiteMeta)

	wSub := doList("?source=subsite&subsite_id=42&search=star")
	require.Equal(t, http.StatusOK, wSub.Code)
	require.Equal(t, "subsite", repo.lastListParams.Source)
	require.Equal(t, int64(42), repo.lastListParams.SubsiteID)
	require.Equal(t, "star", repo.lastListParams.Search)

	wBad := doList("?source=invalid")
	require.Equal(t, http.StatusBadRequest, wBad.Code)
}
