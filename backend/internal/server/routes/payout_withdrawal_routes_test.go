//go:build unit

package routes

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/handler"
	adminhandler "github.com/Wei-Shaw/sub2api/internal/handler/admin"
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminroutepolicy"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type routeTestPayoutWithdrawalRepo struct {
	routeTestSubsiteRepo
	userSubsiteIDs    map[int64]*int64
	auditSubsiteCalls []int64
	ledgerSourceTypes []string
	payoutAccount     *service.SubsitePayoutAccount
	affiliateItem     *service.SubsiteWithdrawalRequest
}

func (r *routeTestPayoutWithdrawalRepo) GetUserSubsiteID(_ context.Context, userID int64) (*int64, error) {
	if r.userSubsiteIDs != nil {
		return r.userSubsiteIDs[userID], nil
	}
	return nil, nil
}

func (r *routeTestPayoutWithdrawalRepo) CreateAuditLog(_ context.Context, entry *service.SubsiteAuditLog) error {
	if entry != nil {
		r.auditSubsiteCalls = append(r.auditSubsiteCalls, entry.SubsiteID)
	}
	return nil
}

func (r *routeTestPayoutWithdrawalRepo) ListCommissionLedger(_ context.Context, _ int64, filter service.SubsiteLedgerFilter) ([]service.SubsiteCommissionLedgerEntry, *pagination.PaginationResult, error) {
	r.ledgerSourceTypes = append(r.ledgerSourceTypes, filter.SourceType)
	return []service.SubsiteCommissionLedgerEntry{}, &pagination.PaginationResult{Total: 0, Page: 1, PageSize: 20}, nil
}

func (r *routeTestPayoutWithdrawalRepo) ListAllCommissionLedger(_ context.Context, filter service.SubsiteLedgerFilter) ([]service.SubsiteCommissionLedgerEntry, *pagination.PaginationResult, error) {
	r.ledgerSourceTypes = append(r.ledgerSourceTypes, filter.SourceType)
	return []service.SubsiteCommissionLedgerEntry{}, &pagination.PaginationResult{Total: 0, Page: 1, PageSize: 20}, nil
}

func (r *routeTestPayoutWithdrawalRepo) GetPayoutAccount(_ context.Context, subsiteID int64) (*service.SubsitePayoutAccount, error) {
	return &service.SubsitePayoutAccount{SubsiteID: subsiteID}, nil
}
func (r *routeTestPayoutWithdrawalRepo) GetPayoutAlipayQRBlob(_ context.Context, _ int64) (*service.SubsitePayoutQRBlob, error) {
	return nil, service.ErrSubsiteAlipayQRNotFound
}
func (r *routeTestPayoutWithdrawalRepo) UpsertPayoutAccount(_ context.Context, subsiteID int64, _ service.SubsitePayoutAccountPatch) (*service.SubsitePayoutAccount, error) {
	return &service.SubsitePayoutAccount{SubsiteID: subsiteID}, nil
}
func (r *routeTestPayoutWithdrawalRepo) UpsertPayoutAlipayQR(_ context.Context, subsiteID int64, _ service.SubsitePayoutAlipayQRUpdate) (*service.SubsitePayoutAccount, error) {
	return &service.SubsitePayoutAccount{SubsiteID: subsiteID}, nil
}
func (r *routeTestPayoutWithdrawalRepo) CreateWithdrawalRequestAtomic(_ context.Context, _ service.CreateSubsiteWithdrawalAtomicInput) (*service.CreateSubsiteWithdrawalAtomicResult, error) {
	return nil, service.ErrServiceUnavailable
}
func (r *routeTestPayoutWithdrawalRepo) CancelWithdrawalRequestAtomic(_ context.Context, _, _, _ int64) (*service.CancelSubsiteWithdrawalAtomicResult, error) {
	return nil, service.ErrServiceUnavailable
}
func (r *routeTestPayoutWithdrawalRepo) ApproveWithdrawalRequestAtomic(_ context.Context, withdrawalID, adminID int64, _ bool, _, _ string) (*service.SubsiteWithdrawalRequest, error) {
	if r.affiliateItem != nil && r.affiliateItem.ID == withdrawalID {
		cp := *r.affiliateItem
		cp.Status = service.WithdrawalStatusApproved
		cp.ReviewedBy = &adminID
		return &cp, nil
	}
	return nil, service.ErrSubsiteWithdrawalNotFound
}
func (r *routeTestPayoutWithdrawalRepo) MarkWithdrawalRequestPaidAtomic(_ context.Context, withdrawalID, adminID int64, ref, _ string) (*service.SubsiteWithdrawalRequest, error) {
	if r.affiliateItem != nil && r.affiliateItem.ID == withdrawalID {
		cp := *r.affiliateItem
		cp.Status = service.WithdrawalStatusPaid
		cp.PaidBy = &adminID
		cp.PayoutReference = ref
		return &cp, nil
	}
	return nil, service.ErrSubsiteWithdrawalNotFound
}
func (r *routeTestPayoutWithdrawalRepo) RejectWithdrawalRequestAtomic(_ context.Context, withdrawalID, _ int64, reason, _ string) (*service.SubsiteWithdrawalRequest, error) {
	if r.affiliateItem != nil && r.affiliateItem.ID == withdrawalID {
		cp := *r.affiliateItem
		cp.Status = service.WithdrawalStatusRejected
		cp.RejectReason = reason
		return &cp, nil
	}
	return nil, service.ErrSubsiteWithdrawalNotFound
}
func (r *routeTestPayoutWithdrawalRepo) ListWithdrawalRequests(_ context.Context, _ *int64, _ service.SubsiteWithdrawalFilter) ([]service.SubsiteWithdrawalRequest, *pagination.PaginationResult, error) {
	if r.affiliateItem != nil {
		return []service.SubsiteWithdrawalRequest{*r.affiliateItem}, &pagination.PaginationResult{Total: 1, Page: 1, PageSize: 20, Pages: 1}, nil
	}
	return []service.SubsiteWithdrawalRequest{}, &pagination.PaginationResult{Total: 0, Page: 1, PageSize: 20, Pages: 0}, nil
}
func (r *routeTestPayoutWithdrawalRepo) GetWithdrawalAlipayQRBlob(_ context.Context, _ int64, _ *int64) (*service.SubsitePayoutQRBlob, error) {
	return nil, service.ErrSubsiteAlipayQRNotFound
}
func (r *routeTestPayoutWithdrawalRepo) CountPendingWithdrawalsBySubsiteID(_ context.Context, _ int64) (int64, error) {
	return 0, nil
}
func (r *routeTestPayoutWithdrawalRepo) GetAdminWithdrawalSummary(_ context.Context, _ *int64) (*service.SubsiteAdminWithdrawalSummary, error) {
	return &service.SubsiteAdminWithdrawalSummary{}, nil
}
func (r *routeTestPayoutWithdrawalRepo) GetUserPayoutAccount(_ context.Context, userID int64) (*service.SubsitePayoutAccount, error) {
	if r.payoutAccount != nil {
		cp := *r.payoutAccount
		return &cp, nil
	}
	return &service.SubsitePayoutAccount{UserID: userID}, nil
}
func (r *routeTestPayoutWithdrawalRepo) GetUserPayoutAlipayQRBlob(_ context.Context, _ int64) (*service.SubsitePayoutQRBlob, error) {
	return nil, service.ErrAlipayQRNotFound
}
func (r *routeTestPayoutWithdrawalRepo) UpsertUserPayoutAccount(_ context.Context, userID int64, _ service.SubsitePayoutAccountPatch) (*service.SubsitePayoutAccount, error) {
	return &service.SubsitePayoutAccount{UserID: userID}, nil
}
func (r *routeTestPayoutWithdrawalRepo) UpsertUserPayoutAlipayQR(_ context.Context, userID int64, _ service.SubsitePayoutAlipayQRUpdate) (*service.SubsitePayoutAccount, error) {
	return &service.SubsitePayoutAccount{UserID: userID}, nil
}
func (r *routeTestPayoutWithdrawalRepo) FindAffiliateWithdrawalByIdempotencyKey(_ context.Context, _ int64, _ string) (*service.SubsiteWithdrawalRequest, error) {
	return nil, service.ErrWithdrawalNotFound
}
func (r *routeTestPayoutWithdrawalRepo) PreflightAffiliateWithdrawal(_ context.Context, _ int64) (*service.AffiliateWithdrawalPreflightState, error) {
	return &service.AffiliateWithdrawalPreflightState{PayoutAccount: r.payoutAccount}, nil
}
func (r *routeTestPayoutWithdrawalRepo) CreateAffiliateWithdrawalRequestAtomic(_ context.Context, input service.CreateAffiliateWithdrawalAtomicInput) (*service.CreateAffiliateWithdrawalAtomicResult, error) {
	now := time.Now().UTC()
	amtF, _ := input.Amount.Float64()
	w := &service.SubsiteWithdrawalRequest{
		ID:              801,
		RequestNo:       input.RequestNo,
		SourceType:      service.WithdrawalSourceAffiliate,
		SubsiteID:       0,
		OwnerUserID:     input.OwnerUserID,
		Amount:          amtF,
		PayoutMethod:    input.PayoutMethod,
		Status:          service.WithdrawalStatusPending,
		AdminNote:       "internal secret admin note",
		ReviewedByEmail: "secret-admin@internal.test",
		CreatedAt:       now,
		UpdatedAt:       now,
	}
	r.affiliateItem = w
	return &service.CreateAffiliateWithdrawalAtomicResult{
		Withdrawal: w,
		Wallet:     &service.SubsiteWallet{AvailableCommission: 25, PendingWithdrawal: amtF},
	}, nil
}
func (r *routeTestPayoutWithdrawalRepo) CancelAffiliateWithdrawalRequestAtomic(_ context.Context, _, _ int64) (*service.CancelAffiliateWithdrawalAtomicResult, error) {
	return nil, service.ErrWithdrawalNotFound
}
func (r *routeTestPayoutWithdrawalRepo) RejectWithdrawalRequestAtomicWithEffect(_ context.Context, withdrawalID, _ int64, reason, _ string) (*service.RejectWithdrawalAtomicResult, error) {
	if r.affiliateItem != nil && r.affiliateItem.ID == withdrawalID {
		cp := *r.affiliateItem
		cp.Status = service.WithdrawalStatusRejected
		cp.RejectReason = reason
		return &service.RejectWithdrawalAtomicResult{Withdrawal: &cp}, nil
	}
	return nil, service.ErrSubsiteWithdrawalNotFound
}
func (r *routeTestPayoutWithdrawalRepo) ListAffiliateWithdrawals(_ context.Context, _ int64, _ service.SubsiteWithdrawalFilter) ([]service.SubsiteWithdrawalRequest, *pagination.PaginationResult, error) {
	if r.affiliateItem != nil {
		return []service.SubsiteWithdrawalRequest{*r.affiliateItem}, &pagination.PaginationResult{Total: 1, Page: 1, PageSize: 20, Pages: 1}, nil
	}
	return []service.SubsiteWithdrawalRequest{}, &pagination.PaginationResult{Total: 0, Page: 1, PageSize: 20, Pages: 0}, nil
}
func (r *routeTestPayoutWithdrawalRepo) GetAffiliateWithdrawalAlipayQRBlob(_ context.Context, _, _ int64) (*service.SubsitePayoutQRBlob, error) {
	return nil, service.ErrAlipayQRNotFound
}
func (r *routeTestPayoutWithdrawalRepo) GetAffiliateWithdrawalSummary(_ context.Context, _ int64, minAmount float64) (*service.SubsiteOwnerWithdrawalSummary, error) {
	return &service.SubsiteOwnerWithdrawalSummary{MinWithdrawalAmount: minAmount}, nil
}
func (r *routeTestPayoutWithdrawalRepo) GetAffiliateWithdrawalSnapshot(_ context.Context, _, _ int64) (*service.AffiliateWithdrawalUserSnapshot, error) {
	return &service.AffiliateWithdrawalUserSnapshot{}, nil
}
func (r *routeTestPayoutWithdrawalRepo) GetAdminWithdrawalSummaryWithFilter(_ context.Context, _ service.SubsiteWithdrawalFilter) (*service.SubsiteAdminWithdrawalSummary, error) {
	return &service.SubsiteAdminWithdrawalSummary{
		PendingCount:          2,
		SubsitePendingCount:   1,
		AffiliatePendingCount: 1,
	}, nil
}
func (r *routeTestPayoutWithdrawalRepo) GetUserLiveDebtBalance(_ context.Context, _ int64) (float64, error) {
	return 0, nil
}

type payoutRouteTotpCache struct {
	service.TotpCache
	grants map[string]time.Duration
}

func (c *payoutRouteTotpCache) grantKey(userID int64, sessionKey string, factor service.Factor) string {
	return sessionKey + ":" + factor.String()
}

func (c *payoutRouteTotpCache) SetStepUpGrant(_ context.Context, userID int64, sessionKey string, factor service.Factor, ttl time.Duration) error {
	if c.grants == nil {
		c.grants = make(map[string]time.Duration)
	}
	c.grants[c.grantKey(userID, sessionKey, factor)] = ttl
	return nil
}

func (c *payoutRouteTotpCache) HasStepUpGrant(_ context.Context, userID int64, sessionKey string, factor service.Factor) (bool, error) {
	if c.grants == nil {
		return false, nil
	}
	_, ok := c.grants[c.grantKey(userID, sessionKey, factor)]
	return ok, nil
}

func (c *payoutRouteTotpCache) StepUpGrantRemaining(_ context.Context, userID int64, sessionKey string, factor service.Factor) (time.Duration, bool, error) {
	if c.grants == nil {
		return 0, false, nil
	}
	d, ok := c.grants[c.grantKey(userID, sessionKey, factor)]
	return d, ok, nil
}

func TestAffiliatePayoutRoutes_PersonalAPIKeyForbiddenAndWhiteLabelNeutral404(t *testing.T) {
	gin.SetMode(gin.TestMode)

	subID := int64(9)
	repo := &routeTestPayoutWithdrawalRepo{
		userSubsiteIDs: map[int64]*int64{
			202: &subID, // DB-attributed subsite end-user (even if JWT claim lacks SubsiteID)
		},
		payoutAccount: &service.SubsitePayoutAccount{
			UserID:      101,
			USDTNetwork: service.PayoutUSDTNetworkTRC20,
			USDTAddress: "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t",
		},
	}
	userRepo := &routeTestUserRepo{
		users: map[int64]*service.User{
			101: {ID: 101, Email: "main@example.test", Status: service.StatusActive, Role: service.RoleUser},
			202: {ID: 202, Email: "subuser@example.test", Status: service.StatusActive, Role: service.RoleUser, SubsiteID: &subID},
		},
	}
	settingSvc := stepUpRouteSettings(map[string]string{
		service.SettingKeyAffiliateWithdrawalEnabled:   "true",
		service.SettingKeyAffiliateMinWithdrawalAmount: "10",
	})
	subSvc := service.NewSubsiteService(repo, &config.Config{}, settingSvc, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, nil, nil, nil, nil, settingSvc)

	userHandler := handler.NewUserHandler(nil, nil, nil, nil, nil, nil)
	userHandler.SetSubsiteConsoleService(consoleSvc)

	buildRouter := func(tenant *service.SubsiteTenant, authMethod string, uid int64, claimSubID *int64) *gin.Engine {
		r := gin.New()
		r.Use(func(c *gin.Context) {
			if tenant != nil {
				c.Request = c.Request.WithContext(service.WithSubsiteTenant(c.Request.Context(), tenant))
			}
			c.Next()
		})
		jwt := middleware.JWTAuthMiddleware(func(c *gin.Context) {
			if uid <= 0 {
				c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"code": "UNAUTHORIZED"})
				return
			}
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: uid, SubsiteID: claimSubID})
			c.Set("auth_method", authMethod)
			c.Next()
		})
		RegisterUserRoutes(
			r.Group("/api/v1"),
			&handler.Handlers{User: userHandler},
			jwt,
			middleware.AuditLogMiddleware(func(c *gin.Context) { c.Next() }),
			nil,
			settingSvc,
			nil,
		)
		return r
	}

	endpoints := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/v1/user/aff/payout-account"},
		{http.MethodGet, "/api/v1/user/aff/payout-account/alipay-qr"},
		{http.MethodPost, "/api/v1/user/aff/payout-account/send-verify-code"},
		{http.MethodPut, "/api/v1/user/aff/payout-account"},
		{http.MethodPost, "/api/v1/user/aff/payout-account/alipay-qr"},
		{http.MethodGet, "/api/v1/user/aff/withdrawals"},
		{http.MethodPost, "/api/v1/user/aff/withdrawals"},
		{http.MethodPost, "/api/v1/user/aff/withdrawals/1/cancel"},
		{http.MethodGet, "/api/v1/user/aff/withdrawals/1/alipay-qr"},
	}

	// 1. Personal API key (uak_) blocked on ALL 9 routes (GET + POST + PUT) with 403 PERSONAL_API_KEY_FORBIDDEN
	uakRouter := buildRouter(nil, service.AuditAuthMethodUserAPIKey, 101, nil)
	for _, ep := range endpoints {
		req := httptest.NewRequest(ep.method, ep.path, bytes.NewBufferString(`{}`))
		w := httptest.NewRecorder()
		uakRouter.ServeHTTP(w, req)
		require.Equal(t, http.StatusForbidden, w.Code, "%s %s must forbid personal API key", ep.method, ep.path)
		require.Contains(t, w.Body.String(), "PERSONAL_API_KEY_FORBIDDEN")
	}

	// 2. Subsite host (even unauthenticated!) returns neutral 404 + Cache-Control: no-store (NOT 401!)
	subHostRouter := buildRouter(&service.SubsiteTenant{ID: 9, Status: service.SubsiteStatusActive}, "", 0, nil)
	for _, ep := range endpoints {
		req := httptest.NewRequest(ep.method, ep.path, nil)
		w := httptest.NewRecorder()
		subHostRouter.ServeHTTP(w, req)
		require.Equal(t, http.StatusNotFound, w.Code, "%s %s on subsite host must return neutral 404", ep.method, ep.path)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		require.JSONEq(t, `{"code":"NOT_FOUND","message":"Not found"}`, w.Body.String())
	}

	// 3. Subsite-attributed user on main-site host (via claim OR DB, JWT OR personal API key)
	// returns neutral 404 + Cache-Control: no-store (never 403 PERSONAL_API_KEY_FORBIDDEN!)
	for _, tc := range []struct {
		name       string
		authMethod string
		uid        int64
		claimSubID *int64
	}{
		{"jwt_claim_subsite_id", service.AuditAuthMethodJWT, 101, &subID},
		{"jwt_db_subsite_id_without_claim", service.AuditAuthMethodJWT, 202, nil},
		{"uak_claim_subsite_id_neutral_404", service.AuditAuthMethodUserAPIKey, 101, &subID},
		{"uak_db_subsite_id_neutral_404", service.AuditAuthMethodUserAPIKey, 202, nil},
	} {
		r := buildRouter(nil, tc.authMethod, tc.uid, tc.claimSubID)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/user/aff/withdrawals", nil)
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusNotFound, w.Code, tc.name)
		require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
		require.JSONEq(t, `{"code":"NOT_FOUND","message":"Not found"}`, w.Body.String())
	}

	// 4. Main-site JWT user GET /withdrawals succeeds and strips admin_note / reviewed_by* / subsite_id / subsite_name
	repo.affiliateItem = &service.SubsiteWithdrawalRequest{
		ID:              801,
		RequestNo:       "AW202612180001",
		SourceType:      service.WithdrawalSourceAffiliate,
		SubsiteID:       0,
		OwnerUserID:     101,
		Amount:          30,
		PayoutMethod:    service.PayoutMethodUSDT,
		Status:          service.WithdrawalStatusPending,
		AdminNote:       "secret-admin-note",
		ReviewedByEmail: "admin@internal.test",
		PaidByEmail:     "finance@internal.test",
	}
	okRouter := buildRouter(nil, service.AuditAuthMethodJWT, 101, nil)
	w := httptest.NewRecorder()
	okRouter.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/user/aff/withdrawals", nil))
	require.Equal(t, http.StatusOK, w.Code)
	body := w.Body.String()
	require.NotContains(t, body, "secret-admin-note")
	require.NotContains(t, body, "reviewed_by")
	require.NotContains(t, body, "paid_by")
	require.NotContains(t, body, `"subsite_id"`)
	require.NotContains(t, body, `"subsite_name"`)
}

type writableRouteSettingsRepo struct {
	stepUpRouteSettingsRepo
}

func (r *writableRouteSettingsRepo) SetMultiple(_ context.Context, settings map[string]string) error {
	if r.values == nil {
		r.values = make(map[string]string, len(settings))
	}
	for k, v := range settings {
		r.values[k] = v
	}
	return nil
}

func TestAdminWithdrawals_PolicyStepUpAuditSafetyAndLedgerSourceTypeFilter(t *testing.T) {
	// 1. Verify adminroutepolicy classification matrix for all /api/v1/admin/withdrawals* routes
	readRoutes := []string{
		"/api/v1/admin/withdrawals",
		"/api/v1/admin/withdrawals/config",
		"/api/v1/admin/withdrawals/:id/alipay-qr",
		"/api/v1/admin/subsites/:id/commission-ledger",
	}
	for _, p := range readRoutes {
		res, ok := adminroutepolicy.Resolve(http.MethodGet, p)
		require.True(t, ok, "GET %s must be classified", p)
		require.Equal(t, adminroutepolicy.ClassSecretFree, res.Class, "GET %s must be secret_free", p)
		require.False(t, adminroutepolicy.IsMachineAllowlisted(http.MethodGet, p), "GET %s must reject machine credentials", p)
	}

	writeRoutes := []struct {
		method string
		path   string
	}{
		{http.MethodPut, "/api/v1/admin/withdrawals/config"},
		{http.MethodPost, "/api/v1/admin/withdrawals/:id/approve"},
		{http.MethodPost, "/api/v1/admin/withdrawals/:id/mark-paid"},
		{http.MethodPost, "/api/v1/admin/withdrawals/:id/reject"},
	}
	for _, wr := range writeRoutes {
		res, ok := adminroutepolicy.Resolve(wr.method, wr.path)
		require.True(t, ok, "%s %s must be classified", wr.method, wr.path)
		require.Equal(t, adminroutepolicy.ClassStepUpRequired, res.Class, "%s %s must require step-up 2FA", wr.method, wr.path)
	}

	// 2. Verify UnclassifiedAdminRoutes == [] across full admin route tree
	fullRouter := buildFullAdminRouteTree(t, stepUpProbe())
	require.Empty(t, adminroutepolicy.UnclassifiedAdminRoutes(adminRoutesOf(fullRouter)))

	// 3. Verify approving/rejecting an affiliate withdrawal (subsite_id == 0) NEVER writes subsite_audit_logs
	//    AND records allowlisted scalar audit extras; also verify commission-ledger ?source_type= filtering!
	gin.SetMode(gin.TestMode)
	repo := &routeTestPayoutWithdrawalRepo{
		affiliateItem: &service.SubsiteWithdrawalRequest{
			ID:           901,
			RequestNo:    "AW202612180901",
			SourceType:   service.WithdrawalSourceAffiliate,
			SubsiteID:    0,
			OwnerUserID:  42,
			Amount:       50,
			PayoutMethod: service.PayoutMethodUSDT,
			Status:       service.WithdrawalStatusPending,
		},
	}
	settingSvc := service.NewSettingService(&writableRouteSettingsRepo{
		stepUpRouteSettingsRepo: stepUpRouteSettingsRepo{
			values: map[string]string{
				service.SettingKeyAffiliateWithdrawalEnabled:   "true",
				service.SettingKeyAffiliateMinWithdrawalAmount: "10",
				service.SettingKeySubsiteMinWithdrawalAmount:   "20",
			},
		},
	}, nil)
	subSvc := service.NewSubsiteService(repo, &config.Config{}, settingSvc, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, settingSvc)
	adminSubsiteHandler := adminhandler.NewSubsiteHandler(consoleSvc)

	r := gin.New()
	var capturedAuditExtra map[string]any
	RegisterAdminRoutes(
		r.Group("/api/v1"),
		&handler.Handlers{Admin: &handler.AdminHandlers{Subsite: adminSubsiteHandler}},
		adminRoutesTestAuth(service.AuditAuthMethodJWT),
		middleware.AuditLogMiddleware(func(c *gin.Context) {
			c.Next()
			if v, ok := c.Get("audit_extra"); ok {
				if m, ok := v.(map[string]any); ok {
					capturedAuditExtra = m
				}
			}
		}),
		middleware.StepUpAuthMiddleware(func(c *gin.Context) { c.Next() }),
		settingSvc,
		nil,
	)

	// Approve affiliate withdrawal (subsite_id == 0) -> 200 and ZERO subsite_audit_logs writes!
	wApprove := httptest.NewRecorder()
	r.ServeHTTP(wApprove, httptest.NewRequest(http.MethodPost, "/api/v1/admin/withdrawals/901/approve", bytes.NewBufferString(`{"admin_note":"ok"}`)))
	require.Equal(t, http.StatusOK, wApprove.Code)
	require.Empty(t, repo.auditSubsiteCalls, "affiliate withdrawal must NEVER insert into subsite_audit_logs (subsite_id NOT NULL)")
	require.Equal(t, int64(901), capturedAuditExtra["withdrawal_id"])
	require.Equal(t, "AW202612180901", capturedAuditExtra["request_no"])
	require.Equal(t, "affiliate", capturedAuditExtra["source_type"])
	require.Equal(t, "usdt", capturedAuditExtra["payout_method"])
	require.Equal(t, "approved", capturedAuditExtra["withdrawal_status"])

	// GET /api/v1/admin/withdrawals/config
	wCfg := httptest.NewRecorder()
	r.ServeHTTP(wCfg, httptest.NewRequest(http.MethodGet, "/api/v1/admin/withdrawals/config", nil))
	require.Equal(t, http.StatusOK, wCfg.Code)
	var cfgResp struct {
		Data service.AdminWithdrawalConfig `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wCfg.Body.Bytes(), &cfgResp))
	require.True(t, cfgResp.Data.AffiliateWithdrawalEnabled)
	require.False(t, cfgResp.Data.AffiliateWithdrawalAutoApprove)
	require.False(t, cfgResp.Data.SubsiteWithdrawalAutoApprove)
	require.InDelta(t, 10.0, cfgResp.Data.AffiliateMinWithdrawalAmount, 1e-9)
	require.InDelta(t, 20.0, cfgResp.Data.SubsiteMinWithdrawalAmount, 1e-9)

	// PUT /api/v1/admin/withdrawals/config toggles both auto-approve switches and emits audit extra
	wCfgPut := httptest.NewRecorder()
	putReq := httptest.NewRequest(http.MethodPut, "/api/v1/admin/withdrawals/config", bytes.NewBufferString(`{"affiliate_withdrawal_auto_approve":true,"subsite_withdrawal_auto_approve":true}`))
	putReq.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(wCfgPut, putReq)
	require.Equal(t, http.StatusOK, wCfgPut.Code)
	require.NoError(t, json.Unmarshal(wCfgPut.Body.Bytes(), &cfgResp))
	require.True(t, cfgResp.Data.AffiliateWithdrawalAutoApprove)
	require.True(t, cfgResp.Data.SubsiteWithdrawalAutoApprove)
	require.Equal(t, true, capturedAuditExtra["affiliate_withdrawal_auto_approve"])
	require.Equal(t, true, capturedAuditExtra["subsite_withdrawal_auto_approve"])

	// GET /api/v1/admin/subsites/5/commission-ledger?source_type=affiliate_wallet_merge
	wLedger := httptest.NewRecorder()
	r.ServeHTTP(wLedger, httptest.NewRequest(http.MethodGet, "/api/v1/admin/subsites/5/commission-ledger?source_type=affiliate_wallet_merge", nil))
	require.Equal(t, http.StatusOK, wLedger.Code)
	require.Equal(t, []string{"affiliate_wallet_merge"}, repo.ledgerSourceTypes)

	// Invalid source_type returns 400
	wBadLedger := httptest.NewRecorder()
	r.ServeHTTP(wBadLedger, httptest.NewRequest(http.MethodGet, "/api/v1/admin/subsites/5/commission-ledger?source_type=bogus", nil))
	require.Equal(t, http.StatusBadRequest, wBadLedger.Code)
}

func TestAffiliatePayoutRoutes_2FAStepUpChallengeAndGrant(t *testing.T) {
	gin.SetMode(gin.TestMode)

	repo := &routeTestPayoutWithdrawalRepo{
		payoutAccount: &service.SubsitePayoutAccount{
			UserID:      303,
			USDTNetwork: service.PayoutUSDTNetworkTRC20,
			USDTAddress: "TR7NHqjeKQxGTCi8q8ZY4pL8otSzgjLj6t",
		},
	}
	userRepo := &routeTestUserRepo{
		users: map[int64]*service.User{
			303: {
				ID:          303,
				Email:       "totpuser@example.test",
				Status:      service.StatusActive,
				Role:        service.RoleUser,
				TotpEnabled: true,
			},
		},
	}
	settingSvc := stepUpRouteSettings(map[string]string{
		service.SettingKeyAffiliateWithdrawalEnabled:   "true",
		service.SettingKeyAffiliateMinWithdrawalAmount: "10",
		service.SettingKeyTotpEnabled:                  "true",
	})
	totpCache := &payoutRouteTotpCache{}
	totpSvc := service.NewTotpService(userRepo, nil, totpCache, settingSvc, nil, nil)
	userSvc := service.NewUserService(userRepo, nil, nil, nil)
	subSvc := service.NewSubsiteService(repo, &config.Config{}, settingSvc, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, nil, totpSvc, nil, nil, settingSvc)

	userHandler := handler.NewUserHandler(userSvc, nil, nil, nil, nil, nil)
	userHandler.SetTotpService(totpSvc)
	userHandler.SetSubsiteConsoleService(consoleSvc)

	r := gin.New()
	jwt := middleware.JWTAuthMiddleware(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 303})
		c.Set("auth_method", service.AuditAuthMethodJWT)
		c.Set(middleware.ContextKeySessionID, "sess-303")
		c.Next()
	})
	RegisterUserRoutes(
		r.Group("/api/v1"),
		&handler.Handlers{User: userHandler},
		jwt,
		middleware.AuditLogMiddleware(func(c *gin.Context) { c.Next() }),
		nil,
		settingSvc,
		nil,
	)

	// 1. 2FA user sending email_code -> 403 PAYOUT_EMAIL_FORBIDDEN_WITH_2FA
	reqEmail := httptest.NewRequest(http.MethodPost, "/api/v1/user/aff/withdrawals", bytes.NewBufferString(`{"amount":20,"payout_method":"usdt","email_code":"123456"}`))
	reqEmail.Header.Set("Content-Type", "application/json")
	wEmail := httptest.NewRecorder()
	r.ServeHTTP(wEmail, reqEmail)
	require.Equal(t, http.StatusForbidden, wEmail.Code)
	require.Contains(t, wEmail.Body.String(), "PAYOUT_EMAIL_FORBIDDEN_WITH_2FA")

	// 2. 2FA user without Step-Up grant -> 403 STEP_UP_REQUIRED with StepUpChallengeMetadata
	reqNoGrant := httptest.NewRequest(http.MethodPost, "/api/v1/user/aff/withdrawals", bytes.NewBufferString(`{"amount":20,"payout_method":"usdt"}`))
	reqNoGrant.Header.Set("Content-Type", "application/json")
	wNoGrant := httptest.NewRecorder()
	r.ServeHTTP(wNoGrant, reqNoGrant)
	require.Equal(t, http.StatusForbidden, wNoGrant.Code)
	var challenge struct {
		Code     string            `json:"code"`
		Metadata map[string]string `json:"metadata"`
	}
	require.NoError(t, json.Unmarshal(wNoGrant.Body.Bytes(), &challenge))
	require.Equal(t, "STEP_UP_REQUIRED", challenge.Code)
	require.Equal(t, "any", challenge.Metadata["step_up_mode"])
	require.Equal(t, "totp", challenge.Metadata["factors"])

	// 3. Conflicting email_code vs verify_code -> 400 INVALID_REQUEST
	reqConflict := httptest.NewRequest(http.MethodPost, "/api/v1/user/aff/withdrawals", bytes.NewBufferString(`{"amount":20,"payout_method":"usdt","email_code":"111111","verify_code":"222222"}`))
	reqConflict.Header.Set("Content-Type", "application/json")
	wConflict := httptest.NewRecorder()
	r.ServeHTTP(wConflict, reqConflict)
	require.Equal(t, http.StatusBadRequest, wConflict.Code)

	// 4. After Step-Up grant -> 200 OK with {withdrawal, wallet} and stripped admin/subsite fields
	require.NoError(t, totpCache.SetStepUpGrant(context.Background(), 303, "sess-303", service.FactorTOTP, 4*time.Minute))
	reqOK := httptest.NewRequest(http.MethodPost, "/api/v1/user/aff/withdrawals", bytes.NewBufferString(`{"amount":20,"payout_method":"usdt"}`))
	reqOK.Header.Set("Content-Type", "application/json")
	wOK := httptest.NewRecorder()
	r.ServeHTTP(wOK, reqOK)
	require.Equal(t, http.StatusOK, wOK.Code)
	body := wOK.Body.String()
	require.Contains(t, body, `"withdrawal"`)
	require.Contains(t, body, `"wallet"`)
	require.NotContains(t, body, "internal secret admin note")
	require.NotContains(t, body, `"subsite_id"`)
	require.NotContains(t, body, `"subsite_name"`)
}
