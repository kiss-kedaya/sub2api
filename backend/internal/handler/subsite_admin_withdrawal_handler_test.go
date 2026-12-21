//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type withdrawalHandlerTestUserRepo struct {
	service.UserRepository
	user *service.User
}

func (r *withdrawalHandlerTestUserRepo) GetByID(_ context.Context, _ int64) (*service.User, error) {
	cp := *r.user
	return &cp, nil
}

type withdrawalHandlerTestEmailCache struct {
	codes map[string]*email.VerificationCodeData
}

func (c *withdrawalHandlerTestEmailCache) GetVerificationCode(_ context.Context, key string) (*email.VerificationCodeData, error) {
	d, ok := c.codes[key]
	if !ok {
		return nil, email.ErrInvalidVerifyCode
	}
	cp := *d
	return &cp, nil
}
func (c *withdrawalHandlerTestEmailCache) SetVerificationCode(_ context.Context, key string, data *email.VerificationCodeData, _ time.Duration) error {
	cp := *data
	c.codes[key] = &cp
	return nil
}
func (c *withdrawalHandlerTestEmailCache) DeleteVerificationCode(_ context.Context, key string) error {
	delete(c.codes, key)
	return nil
}
func (c *withdrawalHandlerTestEmailCache) GetNotifyVerifyCode(context.Context, string) (*email.VerificationCodeData, error) {
	return nil, email.ErrInvalidVerifyCode
}
func (c *withdrawalHandlerTestEmailCache) SetNotifyVerifyCode(context.Context, string, *email.VerificationCodeData, time.Duration) error {
	return nil
}
func (c *withdrawalHandlerTestEmailCache) DeleteNotifyVerifyCode(context.Context, string) error {
	return nil
}
func (c *withdrawalHandlerTestEmailCache) GetPasswordResetToken(context.Context, string) (*email.PasswordResetTokenData, error) {
	return nil, email.ErrInvalidResetToken
}
func (c *withdrawalHandlerTestEmailCache) SetPasswordResetToken(context.Context, string, *email.PasswordResetTokenData, time.Duration) error {
	return nil
}
func (c *withdrawalHandlerTestEmailCache) DeletePasswordResetToken(context.Context, string) error {
	return nil
}
func (c *withdrawalHandlerTestEmailCache) IsPasswordResetEmailInCooldown(context.Context, string) bool {
	return false
}
func (c *withdrawalHandlerTestEmailCache) SetPasswordResetEmailCooldown(context.Context, string, time.Duration) error {
	return nil
}
func (c *withdrawalHandlerTestEmailCache) IncrNotifyCodeUserRate(context.Context, int64, time.Duration) (int64, error) {
	return 1, nil
}
func (c *withdrawalHandlerTestEmailCache) GetNotifyCodeUserRate(context.Context, int64) (int64, error) {
	return 0, nil
}

type withdrawalHandlerTestRepo struct {
	service.SubsiteRepository
	account             *service.SubsitePayoutAccount
	qrBlob              *service.SubsitePayoutQRBlob
	wallet              *service.SubsiteWallet
	lastKey             string
	lastExpectedVersion string
}

func (r *withdrawalHandlerTestRepo) CreateAuditLog(context.Context, *service.SubsiteAuditLog) error {
	return nil
}
func (r *withdrawalHandlerTestRepo) GetWalletBySubsiteID(_ context.Context, subsiteID int64) (*service.SubsiteWallet, error) {
	if r.wallet != nil {
		cp := *r.wallet
		return &cp, nil
	}
	return &service.SubsiteWallet{
		SubsiteID:           subsiteID,
		AvailableCommission: 120,
		PendingWithdrawal:   20,
		TotalWithdrawn:      80.84,
		PaidWithdrawn:       80,
		ClawbackDeducted:    0.84,
	}, nil
}
func (r *withdrawalHandlerTestRepo) GetPayoutAccount(_ context.Context, subsiteID int64) (*service.SubsitePayoutAccount, error) {
	if r.account != nil {
		cp := *r.account
		return &cp, nil
	}
	return &service.SubsitePayoutAccount{SubsiteID: subsiteID}, nil
}
func (r *withdrawalHandlerTestRepo) GetPayoutAlipayQRBlob(_ context.Context, _ int64) (*service.SubsitePayoutQRBlob, error) {
	if r.qrBlob == nil {
		return nil, service.ErrSubsiteAlipayQRNotFound
	}
	cp := *r.qrBlob
	return &cp, nil
}
func (r *withdrawalHandlerTestRepo) UpsertPayoutAccount(_ context.Context, subsiteID int64, patch service.SubsitePayoutAccountPatch) (*service.SubsitePayoutAccount, error) {
	now := time.Now().UTC()
	r.account = &service.SubsitePayoutAccount{
		SubsiteID:          subsiteID,
		USDTNetwork:        patch.USDTNetwork,
		USDTAddress:        patch.USDTAddress,
		USDTLabel:          patch.USDTLabel,
		AlipayAccountName:  patch.AlipayAccountName,
		LastVerifiedMethod: patch.VerifiedMethod,
		LastVerifiedAt:     &now,
		UpdatedAt:          now,
	}
	cp := *r.account
	return &cp, nil
}
func (r *withdrawalHandlerTestRepo) UpsertPayoutAlipayQR(_ context.Context, subsiteID int64, update service.SubsitePayoutAlipayQRUpdate) (*service.SubsitePayoutAccount, error) {
	now := time.Now().UTC()
	r.qrBlob = &service.SubsitePayoutQRBlob{Data: update.QR.Data, MIME: update.QR.MIME, SHA256: update.QR.SHA256, Width: update.QR.Width, Height: update.QR.Height}
	r.account = &service.SubsitePayoutAccount{
		SubsiteID:          subsiteID,
		AlipayAccountName:  update.AlipayAccountName,
		AlipayQRMIME:       update.QR.MIME,
		AlipayQRSHA256:     update.QR.SHA256,
		AlipayQRSizeBytes:  update.QR.SizeBytes,
		AlipayQRWidth:      update.QR.Width,
		AlipayQRHeight:     update.QR.Height,
		AlipayQRUpdatedAt:  &now,
		LastVerifiedMethod: update.VerifiedMethod,
		LastVerifiedAt:     &now,
		UpdatedAt:          now,
	}
	cp := *r.account
	return &cp, nil
}
func (r *withdrawalHandlerTestRepo) CreateWithdrawalRequestAtomic(_ context.Context, input service.CreateSubsiteWithdrawalAtomicInput) (*service.CreateSubsiteWithdrawalAtomicResult, error) {
	r.lastKey = input.IdempotencyKey
	r.lastExpectedVersion = input.ExpectedPayoutVersion
	amt, _ := input.Amount.Float64()
	now := time.Now().UTC()
	reviewerID := int64(1)
	payerID := int64(2)
	return &service.CreateSubsiteWithdrawalAtomicResult{
		Withdrawal: &service.SubsiteWithdrawalRequest{
			ID:              55,
			RequestNo:       input.RequestNo,
			SubsiteID:       input.SubsiteID,
			SubsiteName:     "My Site",
			OwnerUserID:     input.OwnerUserID,
			Amount:          amt,
			PayoutMethod:    input.PayoutMethod,
			Status:          service.SubsiteWithdrawalStatusPending,
			ReviewedBy:      &reviewerID,
			ReviewedByEmail: "superadmin@platform.internal",
			ReviewedAt:      &now,
			PaidBy:          &payerID,
			PaidByEmail:     "finance-admin@platform.internal",
			PaidAt:          &now,
			AdminNote:       "secret admin memo must never leak to owner",
			CreatedAt:       now,
			UpdatedAt:       now,
		},
		Wallet: &service.SubsiteWallet{
			SubsiteID:           input.SubsiteID,
			AvailableCommission: 100 - amt,
			PendingWithdrawal:   amt,
			TotalWithdrawn:      80,
		},
	}, nil
}
func (r *withdrawalHandlerTestRepo) CancelWithdrawalRequestAtomic(_ context.Context, subsiteID, ownerUserID, withdrawalID int64) (*service.CancelSubsiteWithdrawalAtomicResult, error) {
	now := time.Now().UTC()
	reviewerID := int64(1)
	payerID := int64(2)
	return &service.CancelSubsiteWithdrawalAtomicResult{
		Withdrawal: &service.SubsiteWithdrawalRequest{
			ID:              withdrawalID,
			SubsiteID:       subsiteID,
			OwnerUserID:     ownerUserID,
			Status:          service.SubsiteWithdrawalStatusCancelled,
			ReviewedBy:      &reviewerID,
			ReviewedByEmail: "superadmin@platform.internal",
			PaidBy:          &payerID,
			PaidByEmail:     "finance-admin@platform.internal",
			AdminNote:       "secret admin memo must never leak on cancel",
			CreatedAt:       now,
			UpdatedAt:       now,
		},
		Wallet: &service.SubsiteWallet{SubsiteID: subsiteID, AvailableCommission: 120, PendingWithdrawal: 0, TotalWithdrawn: 80},
	}, nil
}
func (r *withdrawalHandlerTestRepo) ApproveWithdrawalRequestAtomic(context.Context, int64, int64, bool, string, string) (*service.SubsiteWithdrawalRequest, error) {
	return nil, nil
}
func (r *withdrawalHandlerTestRepo) MarkWithdrawalRequestPaidAtomic(context.Context, int64, int64, string, string) (*service.SubsiteWithdrawalRequest, error) {
	return nil, nil
}
func (r *withdrawalHandlerTestRepo) RejectWithdrawalRequestAtomic(context.Context, int64, int64, string, string) (*service.SubsiteWithdrawalRequest, error) {
	return nil, nil
}
func (r *withdrawalHandlerTestRepo) ListWithdrawalRequests(_ context.Context, _ *int64, filter service.SubsiteWithdrawalFilter) ([]service.SubsiteWithdrawalRequest, *pagination.PaginationResult, error) {
	now := time.Now().UTC()
	effectiveSize := filter.PageSize
	if effectiveSize <= 0 {
		effectiveSize = 20
	}
	if effectiveSize > 100 {
		effectiveSize = 100
	}
	reviewerID := int64(1)
	payerID := int64(2)
	return []service.SubsiteWithdrawalRequest{{
		ID:              55,
		RequestNo:       "SW-55",
		SubsiteID:       10,
		OwnerUserID:     7,
		Amount:          20,
		PayoutMethod:    service.SubsitePayoutMethodAlipay,
		Status:          service.SubsiteWithdrawalStatusPending,
		ReviewedBy:      &reviewerID,
		ReviewedByEmail: "superadmin@platform.internal",
		ReviewedAt:      &now,
		PaidBy:          &payerID,
		PaidByEmail:     "finance-admin@platform.internal",
		PaidAt:          &now,
		AdminNote:       "secret admin memo must never leak in list",
		CreatedAt:       now,
		UpdatedAt:       now,
	}}, &pagination.PaginationResult{Total: 1, Page: filter.Page, PageSize: effectiveSize, Pages: 1}, nil
}
func (r *withdrawalHandlerTestRepo) GetWithdrawalAlipayQRBlob(_ context.Context, _ int64, expectedSubsiteID *int64) (*service.SubsitePayoutQRBlob, error) {
	if expectedSubsiteID != nil && *expectedSubsiteID != 10 {
		return nil, service.ErrSubsiteAlipayQRNotFound
	}
	if r.qrBlob == nil {
		return nil, service.ErrSubsiteAlipayQRNotFound
	}
	cp := *r.qrBlob
	return &cp, nil
}
func (r *withdrawalHandlerTestRepo) CountPendingWithdrawalsBySubsiteID(context.Context, int64) (int64, error) {
	return 1, nil
}
func (r *withdrawalHandlerTestRepo) GetAdminWithdrawalSummary(context.Context, *int64) (*service.SubsiteAdminWithdrawalSummary, error) {
	return &service.SubsiteAdminWithdrawalSummary{}, nil
}

func makeHandlerPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	img.Set(1, 1, color.RGBA{R: 1, G: 2, B: 3, A: 255})
	var buf bytes.Buffer
	require.NoError(t, png.Encode(&buf, img))
	return buf.Bytes()
}

func TestSubsiteAdminWithdrawalHandler_QRHeadersAndIdempotencyHeader(t *testing.T) {
	gin.SetMode(gin.TestMode)
	emailCache := &withdrawalHandlerTestEmailCache{codes: map[string]*email.VerificationCodeData{
		"subsite_payout:7:owner@example.test": {
			Code:      "123456",
			CreatedAt: time.Now(),
			ExpiresAt: time.Now().Add(10 * time.Minute),
		},
	}}
	emailSvc := service.NewEmailService(nil, emailCache)
	userRepo := &withdrawalHandlerTestUserRepo{user: &service.User{ID: 7, Email: "owner@example.test", Balance: 55.5}}
	totpSvc := service.NewTotpService(userRepo, nil, nil, nil, emailSvc, nil)
	repo := &withdrawalHandlerTestRepo{}
	subSvc := service.NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, emailSvc, totpSvc, nil, nil, nil)
	h := NewSubsiteAdminHandler(consoleSvc)

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware.ContextKeySubsiteOwnerSubsite, &service.Subsite{ID: 10, OwnerUserID: 7, Status: service.SubsiteStatusActive})
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 7})
		c.Set(string(middleware.ContextKeyUserRole), service.RoleUser)
		c.Next()
	})
	r.POST("/payout-account/alipay-qr", h.UploadPayoutAlipayQR)
	r.GET("/payout-account/alipay-qr", h.GetPayoutAlipayQR)
	r.GET("/withdrawals/:id/alipay-qr", h.GetWithdrawalAlipayQR)
	r.POST("/withdrawals", h.CreateWithdrawal)
	r.POST("/withdrawals/:id/cancel", h.CancelWithdrawal)
	r.GET("/withdrawals", h.ListWithdrawals)

	// 1. Upload Alipay QR via multipart with email_code
	var body bytes.Buffer
	mw := multipart.NewWriter(&body)
	fw, err := mw.CreateFormFile("file", "qr.png")
	require.NoError(t, err)
	_, err = fw.Write(makeHandlerPNG(t))
	require.NoError(t, err)
	require.NoError(t, mw.WriteField("alipay_account_name", "Owner Ali"))
	require.NoError(t, mw.WriteField("verify_method", "email_code"))
	require.NoError(t, mw.WriteField("verify_code", "123456"))
	require.NoError(t, mw.Close())

	req := httptest.NewRequest(http.MethodPost, "/payout-account/alipay-qr", &body)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	// 2. Verify all 6 security headers on GET /payout-account/alipay-qr & GET /withdrawals/:id/alipay-qr
	for _, path := range []string{"/payout-account/alipay-qr", "/withdrawals/55/alipay-qr"} {
		gw := httptest.NewRecorder()
		r.ServeHTTP(gw, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, gw.Code)
		require.Equal(t, "image/png", gw.Header().Get("Content-Type"))
		require.Equal(t, "private, no-store", gw.Header().Get("Cache-Control"))
		require.Equal(t, "Authorization, Cookie", gw.Header().Get("Vary"))
		require.Equal(t, "nosniff", gw.Header().Get("X-Content-Type-Options"))
		require.Equal(t, "default-src 'none'; sandbox", gw.Header().Get("Content-Security-Policy"))
		require.Equal(t, `inline; filename="alipay-qr.png"`, gw.Header().Get("Content-Disposition"))
	}

	// 3. POST /withdrawals honors Idempotency-Key header, forwards expected_payout_version,
	// omits admin_note (CWE-200), and returns { withdrawal, wallet } with pending_withdrawal & total_withdrawn
	cw := httptest.NewRecorder()
	creq := httptest.NewRequest(http.MethodPost, "/withdrawals", bytes.NewBufferString(`{"amount":20,"payout_method":"alipay","owner_note":"test","expected_payout_version":"abc123def4567890"}`))
	creq.Header.Set("Content-Type", "application/json")
	creq.Header.Set("Idempotency-Key", "hdr-idem-99")
	r.ServeHTTP(cw, creq)
	require.Equal(t, http.StatusOK, cw.Code)
	require.Equal(t, "hdr-idem-99", repo.lastKey)
	require.Equal(t, "abc123def4567890", repo.lastExpectedVersion)

	var env struct {
		Code int `json:"code"`
		Data struct {
			Withdrawal map[string]any `json:"withdrawal"`
			Wallet     map[string]any `json:"wallet"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(cw.Body.Bytes(), &env))
	require.Equal(t, 0, env.Code)
	require.Equal(t, float64(20), env.Data.Wallet["pending_withdrawal"])
	require.Equal(t, float64(80), env.Data.Wallet["total_withdrawn"])
	require.InDelta(t, 80.0, env.Data.Wallet["paid_withdrawn"], 1e-9)
	require.InDelta(t, 0.84, env.Data.Wallet["clawback_deducted"], 1e-9)

	// CWE-200: internal admin_note and platform super-admin actor fields MUST NOT be exposed in owner responses
	forbiddenKeys := []string{"admin_note", "reviewed_by", "reviewed_by_email", "paid_by", "paid_by_email"}
	for _, key := range forbiddenKeys {
		_, exists := env.Data.Withdrawal[key]
		require.False(t, exists, "owner withdrawal response must omit %q", key)
	}
	require.NotContains(t, cw.Body.String(), "superadmin@platform.internal")
	require.NotContains(t, cw.Body.String(), "finance-admin@platform.internal")

	// Verify locked owner-safe SubsiteWithdrawalItem fields exist on response JSON
	for _, key := range []string{
		"id", "request_no", "subsite_id", "subsite_name", "owner_user_id",
		"owner_email", "owner_username", "amount", "payout_method",
		"snapshot_usdt_network", "snapshot_usdt_address", "snapshot_usdt_label",
		"snapshot_alipay_account_name", "has_snapshot_alipay_qr",
		"snapshot_alipay_qr_mime", "snapshot_alipay_qr_sha256",
		"owner_note", "status", "reviewed_at",
		"paid_at", "payout_reference",
		"reject_reason", "created_at", "updated_at",
	} {
		_, exists := env.Data.Withdrawal[key]
		require.True(t, exists, "missing owner withdrawal JSON field %q", key)
	}

	// 4. GET /withdrawals omits admin_note and super-admin identity fields, and returns effective clamped page_size
	lw := httptest.NewRecorder()
	r.ServeHTTP(lw, httptest.NewRequest(http.MethodGet, "/withdrawals?page=1&page_size=500", nil))
	require.Equal(t, http.StatusOK, lw.Code)
	var listEnv struct {
		Data struct {
			Items    []map[string]any `json:"items"`
			PageSize int              `json:"page_size"`
			Summary  map[string]any   `json:"summary"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(lw.Body.Bytes(), &listEnv))
	require.Equal(t, 100, listEnv.Data.PageSize)
	require.Len(t, listEnv.Data.Items, 1)
	require.InDelta(t, 80.84, listEnv.Data.Summary["total_withdrawn"], 1e-9)
	require.InDelta(t, 80.0, listEnv.Data.Summary["paid_withdrawn"], 1e-9)
	require.InDelta(t, 0.84, listEnv.Data.Summary["clawback_deducted"], 1e-9)
	for _, key := range forbiddenKeys {
		_, exists := listEnv.Data.Items[0][key]
		require.False(t, exists, "owner withdrawal list must omit %q", key)
	}
	require.NotContains(t, lw.Body.String(), "superadmin@platform.internal")
	require.NotContains(t, lw.Body.String(), "finance-admin@platform.internal")

	// 5. POST /withdrawals/:id/cancel also omits admin_note and super-admin identity fields
	cancelW := httptest.NewRecorder()
	r.ServeHTTP(cancelW, httptest.NewRequest(http.MethodPost, "/withdrawals/55/cancel", nil))
	require.Equal(t, http.StatusOK, cancelW.Code)
	var cancelEnv struct {
		Data struct {
			Withdrawal map[string]any `json:"withdrawal"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(cancelW.Body.Bytes(), &cancelEnv))
	for _, key := range forbiddenKeys {
		_, exists := cancelEnv.Data.Withdrawal[key]
		require.False(t, exists, "owner withdrawal cancel response must omit %q", key)
	}
	require.NotContains(t, cancelW.Body.String(), "superadmin@platform.internal")
	require.NotContains(t, cancelW.Body.String(), "finance-admin@platform.internal")
}
