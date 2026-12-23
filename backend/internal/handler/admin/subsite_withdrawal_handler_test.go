//go:build unit

package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type fakeAdminWithdrawalRepo struct {
	service.SubsiteRepository
	qrBlob    *service.SubsitePayoutQRBlob
	items     []service.SubsiteWithdrawalRequest
	auditLogs []service.SubsiteAuditLog
}

func (r *fakeAdminWithdrawalRepo) CreateAuditLog(_ context.Context, log *service.SubsiteAuditLog) error {
	r.auditLogs = append(r.auditLogs, *log)
	return nil
}
func (r *fakeAdminWithdrawalRepo) CountAwaitingDomains(context.Context) (int64, error) { return 0, nil }
func (r *fakeAdminWithdrawalRepo) CountDomainsByStatus(context.Context, string) (int64, error) {
	return 0, nil
}
func (r *fakeAdminWithdrawalRepo) GetPayoutAccount(context.Context, int64) (*service.SubsitePayoutAccount, error) {
	return &service.SubsitePayoutAccount{}, nil
}
func (r *fakeAdminWithdrawalRepo) GetPayoutAlipayQRBlob(context.Context, int64) (*service.SubsitePayoutQRBlob, error) {
	return nil, service.ErrSubsiteAlipayQRNotFound
}
func (r *fakeAdminWithdrawalRepo) UpsertPayoutAccount(context.Context, int64, service.SubsitePayoutAccountPatch) (*service.SubsitePayoutAccount, error) {
	return &service.SubsitePayoutAccount{}, nil
}
func (r *fakeAdminWithdrawalRepo) UpsertPayoutAlipayQR(context.Context, int64, service.SubsitePayoutAlipayQRUpdate) (*service.SubsitePayoutAccount, error) {
	return &service.SubsitePayoutAccount{}, nil
}
func (r *fakeAdminWithdrawalRepo) CreateWithdrawalRequestAtomic(context.Context, service.CreateSubsiteWithdrawalAtomicInput) (*service.CreateSubsiteWithdrawalAtomicResult, error) {
	return nil, nil
}
func (r *fakeAdminWithdrawalRepo) CancelWithdrawalRequestAtomic(context.Context, int64, int64, int64) (*service.CancelSubsiteWithdrawalAtomicResult, error) {
	return nil, nil
}
func (r *fakeAdminWithdrawalRepo) ApproveWithdrawalRequestAtomic(_ context.Context, withdrawalID, adminUserID int64, markPaid bool, payoutReference, adminNote string) (*service.SubsiteWithdrawalRequest, error) {
	now := time.Now().UTC()
	status := service.SubsiteWithdrawalStatusApproved
	var paidBy *int64
	var paidAt *time.Time
	if markPaid {
		status = service.SubsiteWithdrawalStatusPaid
		paidBy = &adminUserID
		paidAt = &now
	}
	return &service.SubsiteWithdrawalRequest{
		ID:              withdrawalID,
		RequestNo:       "SW20261208001",
		SubsiteID:       10,
		OwnerUserID:     7,
		Amount:          50,
		PayoutMethod:    service.SubsitePayoutMethodUSDT,
		Status:          status,
		ReviewedBy:      &adminUserID,
		ReviewedAt:      &now,
		PaidBy:          paidBy,
		PaidAt:          paidAt,
		PayoutReference: payoutReference,
		AdminNote:       adminNote,
		CreatedAt:       now,
		UpdatedAt:       now,
	}, nil
}
func (r *fakeAdminWithdrawalRepo) MarkWithdrawalRequestPaidAtomic(_ context.Context, withdrawalID, adminUserID int64, payoutReference, adminNote string) (*service.SubsiteWithdrawalRequest, error) {
	now := time.Now().UTC()
	return &service.SubsiteWithdrawalRequest{
		ID:              withdrawalID,
		RequestNo:       "SW20261208001",
		SubsiteID:       10,
		OwnerUserID:     7,
		Amount:          50,
		PayoutMethod:    service.SubsitePayoutMethodUSDT,
		Status:          service.SubsiteWithdrawalStatusPaid,
		PaidBy:          &adminUserID,
		PaidAt:          &now,
		PayoutReference: payoutReference,
		AdminNote:       adminNote,
		CreatedAt:       now,
		UpdatedAt:       now,
	}, nil
}
func (r *fakeAdminWithdrawalRepo) RejectWithdrawalRequestAtomic(_ context.Context, withdrawalID, adminUserID int64, rejectReason, adminNote string) (*service.SubsiteWithdrawalRequest, error) {
	now := time.Now().UTC()
	return &service.SubsiteWithdrawalRequest{
		ID:           withdrawalID,
		RequestNo:    "SW20261208001",
		SubsiteID:    10,
		OwnerUserID:  7,
		Amount:       50,
		PayoutMethod: service.SubsitePayoutMethodUSDT,
		Status:       service.SubsiteWithdrawalStatusRejected,
		ReviewedBy:   &adminUserID,
		ReviewedAt:   &now,
		RejectReason: rejectReason,
		AdminNote:    adminNote,
		CreatedAt:    now,
		UpdatedAt:    now,
	}, nil
}
func (r *fakeAdminWithdrawalRepo) ListWithdrawalRequests(_ context.Context, _ *int64, filter service.SubsiteWithdrawalFilter) ([]service.SubsiteWithdrawalRequest, *pagination.PaginationResult, error) {
	effectiveSize := filter.PageSize
	if effectiveSize <= 0 {
		effectiveSize = 20
	}
	if effectiveSize > 100 {
		effectiveSize = 100
	}
	return r.items, &pagination.PaginationResult{Total: int64(len(r.items)), Page: filter.Page, PageSize: effectiveSize, Pages: 1}, nil
}
func (r *fakeAdminWithdrawalRepo) GetWithdrawalAlipayQRBlob(_ context.Context, _ int64, _ *int64) (*service.SubsitePayoutQRBlob, error) {
	if r.qrBlob == nil {
		return nil, service.ErrSubsiteAlipayQRNotFound
	}
	cp := *r.qrBlob
	return &cp, nil
}
func (r *fakeAdminWithdrawalRepo) CountPendingWithdrawalsBySubsiteID(context.Context, int64) (int64, error) {
	return 1, nil
}
func (r *fakeAdminWithdrawalRepo) GetAdminWithdrawalSummary(context.Context, *int64) (*service.SubsiteAdminWithdrawalSummary, error) {
	return &service.SubsiteAdminWithdrawalSummary{
		PendingCount:    2,
		ApprovedCount:   1,
		PendingAmount:   75.5,
		ApprovedAmount:  30,
		PaidTotalAmount: 210,
	}, nil
}

type fakeAdminWithdrawalSettingRepo struct {
	service.SettingRepository
	values map[string]string
}

func (r *fakeAdminWithdrawalSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	if v, ok := r.values[key]; ok {
		return v, nil
	}
	return "", service.ErrSettingNotFound
}
func (r *fakeAdminWithdrawalSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}
func (r *fakeAdminWithdrawalSettingRepo) SetMultiple(_ context.Context, settings map[string]string) error {
	for k, v := range settings {
		r.values[k] = v
	}
	return nil
}

func TestAdminSubsiteWithdrawalHandler_EndpointsAndConfigMinWithdrawal(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &fakeAdminWithdrawalRepo{
		qrBlob: &service.SubsitePayoutQRBlob{
			Data:   []byte("fake-webp-bytes"),
			MIME:   "image/webp",
			SHA256: "abc",
			Width:  100,
			Height: 100,
		},
		items: []service.SubsiteWithdrawalRequest{{
			ID:           1,
			RequestNo:    "SW20261208001",
			SubsiteID:    10,
			OwnerUserID:  7,
			Amount:       50,
			PayoutMethod: service.SubsitePayoutMethodAlipay,
			Status:       service.SubsiteWithdrawalStatusPending,
		}},
	}
	settingRepo := &fakeAdminWithdrawalSettingRepo{values: map[string]string{}}
	settingSvc := service.NewSettingService(settingRepo, &config.Config{})
	subSvc := service.NewSubsiteService(repo, &config.Config{}, settingSvc, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, settingSvc)
	h := NewSubsiteHandler(consoleSvc)

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
		c.Set(string(middleware.ContextKeyUserRole), service.RoleAdmin)
		c.Next()
	})
	r.GET("/config", h.GetConfig)
	r.PUT("/config", h.UpdateConfig)
	r.GET("/withdrawals/config", h.GetWithdrawalConfig)
	r.PUT("/withdrawals/config", h.UpdateWithdrawalConfig)
	r.GET("/withdrawals", h.ListWithdrawals)
	r.GET("/withdrawals/:id/alipay-qr", h.GetWithdrawalAlipayQR)
	r.POST("/withdrawals/:id/approve", h.ApproveWithdrawal)
	r.POST("/withdrawals/:id/mark-paid", h.MarkWithdrawalPaid)
	r.POST("/withdrawals/:id/reject", h.RejectWithdrawal)

	// 1. GET/PUT /config exposes & updates min_withdrawal_amount and withdrawal_auto_approve
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/config", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var cfgResp struct {
		Data struct {
			MinWithdrawalAmount   float64 `json:"min_withdrawal_amount"`
			WithdrawalAutoApprove bool    `json:"withdrawal_auto_approve"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &cfgResp))
	require.InDelta(t, 10.0, cfgResp.Data.MinWithdrawalAmount, 1e-9)
	require.False(t, cfgResp.Data.WithdrawalAutoApprove)

	uw := httptest.NewRecorder()
	ureq := httptest.NewRequest(http.MethodPut, "/config", bytes.NewBufferString(`{"min_withdrawal_amount":25.5,"withdrawal_auto_approve":true}`))
	ureq.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(uw, ureq)
	require.Equal(t, http.StatusOK, uw.Code)
	require.NoError(t, json.Unmarshal(uw.Body.Bytes(), &cfgResp))
	require.InDelta(t, 25.5, cfgResp.Data.MinWithdrawalAmount, 1e-9)
	require.True(t, cfgResp.Data.WithdrawalAutoApprove)

	// 1b. GET/PUT /withdrawals/config exposes & updates both auto-approve switches independently
	wcfg := httptest.NewRecorder()
	r.ServeHTTP(wcfg, httptest.NewRequest(http.MethodGet, "/withdrawals/config", nil))
	require.Equal(t, http.StatusOK, wcfg.Code)
	var wdCfgResp struct {
		Data service.AdminWithdrawalConfig `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wcfg.Body.Bytes(), &wdCfgResp))
	require.False(t, wdCfgResp.Data.AffiliateWithdrawalAutoApprove)
	require.True(t, wdCfgResp.Data.SubsiteWithdrawalAutoApprove)

	wcfgPut := httptest.NewRecorder()
	wcfgReq := httptest.NewRequest(http.MethodPut, "/withdrawals/config", bytes.NewBufferString(`{"affiliate_withdrawal_auto_approve":true,"subsite_withdrawal_auto_approve":false}`))
	wcfgReq.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(wcfgPut, wcfgReq)
	require.Equal(t, http.StatusOK, wcfgPut.Code)
	require.NoError(t, json.Unmarshal(wcfgPut.Body.Bytes(), &wdCfgResp))
	require.True(t, wdCfgResp.Data.AffiliateWithdrawalAutoApprove)
	require.False(t, wdCfgResp.Data.SubsiteWithdrawalAutoApprove)

	// 2. GET /withdrawals returns items + summary + effective clamped page_size
	lw := httptest.NewRecorder()
	r.ServeHTTP(lw, httptest.NewRequest(http.MethodGet, "/withdrawals?page=1&page_size=500", nil))
	require.Equal(t, http.StatusOK, lw.Code)
	var listResp struct {
		Data struct {
			Items    []map[string]any `json:"items"`
			Total    int64            `json:"total"`
			PageSize int              `json:"page_size"`
			Summary  map[string]any   `json:"summary"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(lw.Body.Bytes(), &listResp))
	require.Equal(t, int64(1), listResp.Data.Total)
	require.Equal(t, 100, listResp.Data.PageSize)
	require.Equal(t, float64(75.5), listResp.Data.Summary["pending_amount"])
	require.Equal(t, float64(210), listResp.Data.Summary["paid_total_amount"])

	// 3. GET /withdrawals/:id/alipay-qr returns private snapshot blob + all 6 headers
	qw := httptest.NewRecorder()
	r.ServeHTTP(qw, httptest.NewRequest(http.MethodGet, "/withdrawals/1/alipay-qr", nil))
	require.Equal(t, http.StatusOK, qw.Code)
	require.Equal(t, "image/webp", qw.Header().Get("Content-Type"))
	require.Equal(t, "private, no-store", qw.Header().Get("Cache-Control"))
	require.Equal(t, "Authorization, Cookie", qw.Header().Get("Vary"))
	require.Equal(t, "nosniff", qw.Header().Get("X-Content-Type-Options"))
	require.Equal(t, "default-src 'none'; sandbox", qw.Header().Get("Content-Security-Policy"))
	require.Equal(t, `inline; filename="alipay-qr.webp"`, qw.Header().Get("Content-Disposition"))

	// 4. POST /approve (mark_paid=true rejected; mark_paid=false locks for payout; mark-paid finishes)
	awShortcut := httptest.NewRecorder()
	areqShortcut := httptest.NewRequest(http.MethodPost, "/withdrawals/1/approve", bytes.NewBufferString(`{"mark_paid":true,"payout_reference":"tx-99","admin_note":"secret"}`))
	areqShortcut.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(awShortcut, areqShortcut)
	require.Equal(t, http.StatusConflict, awShortcut.Code)

	aw := httptest.NewRecorder()
	areq := httptest.NewRequest(http.MethodPost, "/withdrawals/1/approve", bytes.NewBufferString(`{"mark_paid":false,"admin_note":"internal secret note"}`))
	areq.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(aw, areq)
	require.Equal(t, http.StatusOK, aw.Code)

	mpw := httptest.NewRecorder()
	mpreq := httptest.NewRequest(http.MethodPost, "/withdrawals/1/mark-paid", bytes.NewBufferString(`{"payout_reference":"tx-99","admin_note":"internal paid note"}`))
	mpreq.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(mpw, mpreq)
	require.Equal(t, http.StatusOK, mpw.Code)

	// 5. POST /reject requires non-empty reject_reason
	rwBad := httptest.NewRecorder()
	rreqBad := httptest.NewRequest(http.MethodPost, "/withdrawals/1/reject", bytes.NewBufferString(`{"reject_reason":"   "}`))
	rreqBad.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rwBad, rreqBad)
	require.Equal(t, http.StatusBadRequest, rwBad.Code)

	rwGood := httptest.NewRecorder()
	rreqGood := httptest.NewRequest(http.MethodPost, "/withdrawals/1/reject", bytes.NewBufferString(`{"reject_reason":"QR blurry","admin_note":"internal reject note"}`))
	rreqGood.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rwGood, rreqGood)
	require.Equal(t, http.StatusOK, rwGood.Code)

	// 6. CWE-200: None of the owner-visible subsite audit logs may contain admin_note
	require.Len(t, repo.auditLogs, 3)
	for _, entry := range repo.auditLogs {
		require.NotContains(t, entry.DetailJSON, "admin_note")
	}
}
