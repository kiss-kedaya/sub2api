package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type upstreamProbeSettingsTestRepo struct {
	values map[string]string
}

func (r *upstreamProbeSettingsTestRepo) Get(_ context.Context, key string) (*service.Setting, error) {
	v, ok := r.values[key]
	if !ok {
		return nil, service.ErrSettingNotFound
	}
	return &service.Setting{Key: key, Value: v}, nil
}
func (r *upstreamProbeSettingsTestRepo) GetValue(_ context.Context, key string) (string, error) {
	v, ok := r.values[key]
	if !ok {
		return "", service.ErrSettingNotFound
	}
	return v, nil
}
func (r *upstreamProbeSettingsTestRepo) Set(_ context.Context, key, value string) error {
	if r.values == nil {
		r.values = map[string]string{}
	}
	r.values[key] = value
	return nil
}
func (r *upstreamProbeSettingsTestRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}
func (r *upstreamProbeSettingsTestRepo) SetMultiple(_ context.Context, settings map[string]string) error {
	for k, v := range settings {
		_ = r.Set(context.Background(), k, v)
	}
	return nil
}
func (r *upstreamProbeSettingsTestRepo) GetAll(_ context.Context) (map[string]string, error) {
	out := make(map[string]string, len(r.values))
	for k, v := range r.values {
		out[k] = v
	}
	return out, nil
}
func (r *upstreamProbeSettingsTestRepo) Delete(_ context.Context, key string) error {
	delete(r.values, key)
	return nil
}

func setupUpstreamBillingProbeRouterWithStepUp(stepUpEnabled, granted, adminAPIKey, wireStepUp bool) *gin.Engine {
	gin.SetMode(gin.TestMode)
	handler := NewAccountHandler(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	settingRepo := &upstreamProbeSettingsTestRepo{values: map[string]string{}}
	if stepUpEnabled {
		settingRepo.values[service.SettingKeyStepUpEnabled] = "true"
	} else {
		settingRepo.values[service.SettingKeyStepUpEnabled] = "false"
	}
	settingSvc := service.NewSettingService(settingRepo, &config.Config{})
	handler.SetUpstreamBillingProbeService(service.NewUpstreamBillingProbeService(nil, nil, settingSvc))
	if wireStepUp {
		actorRepo := &totpDemotionActorRepo{actor: &service.User{
			ID: 41, Role: service.RoleAdmin, Status: service.StatusActive, TotpEnabled: true,
		}}
		cache := &totpDemotionGrantCache{}
		if granted {
			cache.grantUserID = 41
			cache.grantSession = "admin-session"
		}
		totpSvc := service.NewTotpService(actorRepo, nil, cache, nil, nil, nil)
		userSvc := service.NewUserService(actorRepo, nil, nil, nil)
		handler.SetStepUpDependencies(totpSvc, userSvc, settingSvc)
	}

	router := gin.New()
	router.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 41})
		c.Set(middleware.ContextKeySessionID, "admin-session")
		if adminAPIKey {
			c.Set("auth_method", service.AuditAuthMethodAdminAPIKey)
		} else {
			c.Set("auth_method", service.AuditAuthMethodJWT)
		}
		c.Next()
	})
	router.GET("/admin/accounts/upstream-billing-probe/settings", handler.GetUpstreamBillingProbeSettings)
	router.PUT("/admin/accounts/upstream-billing-probe/settings", handler.UpdateUpstreamBillingProbeSettings)
	router.POST("/admin/accounts/upstream-billing-probe/batch", handler.ProbeUpstreamBillingBatch)
	router.POST("/admin/accounts/:id/upstream-billing-probe", handler.ProbeUpstreamBilling)
	router.PUT("/admin/accounts/:id/upstream-billing-probe", handler.SetUpstreamBillingProbeEnabled)
	return router
}

func setupUpstreamBillingProbeRouter() *gin.Engine {
	return setupUpstreamBillingProbeRouterWithStepUp(false, true, false, true)
}

func TestAccountHandlerGetUpstreamBillingProbeSettingsReturnsDefaults(t *testing.T) {
	router := setupUpstreamBillingProbeRouter()
	recorder := httptest.NewRecorder()
	router.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/admin/accounts/upstream-billing-probe/settings", nil))

	require.Equal(t, http.StatusOK, recorder.Code)
	var response struct {
		Data service.UpstreamBillingProbeSettings `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &response))
	require.True(t, response.Data.Enabled)
	require.Equal(t, 30, response.Data.IntervalMinutes)
	require.Equal(t, 30, response.Data.BalanceIntervalMinutes)
}

func TestAccountHandlerUpdateUpstreamBillingProbeSettingsIndependentIntervals(t *testing.T) {
	router := setupUpstreamBillingProbeRouter()

	putReq := httptest.NewRequest(
		http.MethodPut,
		"/admin/accounts/upstream-billing-probe/settings",
		bytes.NewBufferString(`{"enabled":true,"interval_minutes":60,"balance_interval_minutes":15}`),
	)
	putReq.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, putReq)
	require.Equal(t, http.StatusOK, rec.Code)

	var updated struct {
		Data service.UpstreamBillingProbeSettings `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &updated))
	require.True(t, updated.Data.Enabled)
	require.Equal(t, 60, updated.Data.IntervalMinutes)
	require.Equal(t, 15, updated.Data.BalanceIntervalMinutes)

	// Invalid balance interval is rejected cleanly.
	badReq := httptest.NewRequest(
		http.MethodPut,
		"/admin/accounts/upstream-billing-probe/settings",
		bytes.NewBufferString(`{"enabled":true,"interval_minutes":30,"balance_interval_minutes":4}`),
	)
	badReq.Header.Set("Content-Type", "application/json")
	badRec := httptest.NewRecorder()
	router.ServeHTTP(badRec, badReq)
	require.Equal(t, http.StatusBadRequest, badRec.Code)

	// Legacy payload omitting balance_interval_minutes falls back to interval_minutes.
	legacyReq := httptest.NewRequest(
		http.MethodPut,
		"/admin/accounts/upstream-billing-probe/settings",
		bytes.NewBufferString(`{"enabled":true,"interval_minutes":45}`),
	)
	legacyReq.Header.Set("Content-Type", "application/json")
	legacyRec := httptest.NewRecorder()
	router.ServeHTTP(legacyRec, legacyReq)
	require.Equal(t, http.StatusOK, legacyRec.Code)
	require.NoError(t, json.Unmarshal(legacyRec.Body.Bytes(), &updated))
	require.Equal(t, 45, updated.Data.IntervalMinutes)
	require.Equal(t, 45, updated.Data.BalanceIntervalMinutes)
}

func TestAccountHandlerListAndRatesPropagateUpstreamHostContext(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	adminSvc := newStubAdminService()
	handler := NewAccountHandler(adminSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	router.GET("/api/v1/admin/accounts", handler.List)
	router.GET("/api/v1/admin/accounts/upstream-billing-rates", handler.GetUpstreamBillingRates)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts?upstream_host=https://API.Relay.Example.COM:443/v1", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "api.relay.example.com", adminSvc.lastListAccounts.upstreamHost)

	recRates := httptest.NewRecorder()
	router.ServeHTTP(recRates, httptest.NewRequest(http.MethodGet, "/api/v1/admin/accounts/upstream-billing-rates?upstream_host=__default__", nil))
	require.Equal(t, http.StatusOK, recRates.Code)
	require.Equal(t, service.AccountListUpstreamHostDefaultFilter, adminSvc.lastListAccounts.upstreamHost)
}

func TestAccountHandlerProbeUpstreamBillingBatchValidatesIDs(t *testing.T) {
	router := setupUpstreamBillingProbeRouter()

	for _, body := range []string{`{"account_ids":[]}`, `{"account_ids":[0]}`} {
		recorder := httptest.NewRecorder()
		request := httptest.NewRequest(http.MethodPost, "/admin/accounts/upstream-billing-probe/batch", bytes.NewBufferString(body))
		request.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(recorder, request)
		require.Equal(t, http.StatusBadRequest, recorder.Code)
	}
}

func TestAccountHandlerSetUpstreamBillingProbeEnabledRejectsInvalidID(t *testing.T) {
	router := setupUpstreamBillingProbeRouter()
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPut, "/admin/accounts/not-an-id/upstream-billing-probe", bytes.NewBufferString(`{"enabled":true}`))
	request.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusBadRequest, recorder.Code)
}

func TestAccountHandlerSetUpstreamBillingProbeEnabledRequiresValue(t *testing.T) {
	router := setupUpstreamBillingProbeRouter()
	recorder := httptest.NewRecorder()
	request := httptest.NewRequest(http.MethodPut, "/admin/accounts/1/upstream-billing-probe", bytes.NewBufferString(`{}`))
	request.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(recorder, request)

	require.Equal(t, http.StatusBadRequest, recorder.Code)
}

func TestAccountHandlerProbeUpstreamBillingValidatesConfirmAnomalyOptions(t *testing.T) {
	router := setupUpstreamBillingProbeRouter()

	// Empty body remains accepted (returns 503 here only because stub accountRepo is nil).
	recEmpty := httptest.NewRecorder()
	router.ServeHTTP(recEmpty, httptest.NewRequest(http.MethodPost, "/admin/accounts/1/upstream-billing-probe", nil))
	require.Equal(t, http.StatusServiceUnavailable, recEmpty.Code)

	// confirm_rate_anomaly=true without positive expected_rate_multiplier is rejected 400.
	for _, body := range []string{
		`{"confirm_rate_anomaly":true}`,
		`{"confirm_rate_anomaly":true,"expected_rate_multiplier":0}`,
		`{"confirm_rate_anomaly":true,"expected_rate_multiplier":-1}`,
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/admin/accounts/1/upstream-billing-probe", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusBadRequest, rec.Code, body)
	}
}

func TestAccountHandlerSetUpstreamBillingProbeRejectsRateSyncWhenProbeDisabled(t *testing.T) {
	gin.SetMode(gin.TestMode)
	handler := NewAccountHandler(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	settingSvc := service.NewSettingService(&upstreamProbeSettingsTestRepo{}, &config.Config{})
	// Non-nil stub accountRepo lets SetAccountProbeSettings reach the rate_sync validation before DB lookup.
	handler.SetUpstreamBillingProbeService(service.NewUpstreamBillingProbeService(stubAdminProbeAccountRepo{}, nil, settingSvc))
	router := gin.New()
	router.PUT("/admin/accounts/:id/upstream-billing-probe", handler.SetUpstreamBillingProbeEnabled)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/admin/accounts/1/upstream-billing-probe", bytes.NewBufferString(`{"enabled":false,"rate_sync_enabled":true}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusBadRequest, rec.Code)
}

func TestAccountHandlerProbeUpstreamBillingConfirmRateAnomalyRequiresStepUp(t *testing.T) {
	// 1. Normal probe (confirm_rate_anomaly=false / omitted) does NOT require step-up even when step-up is enabled.
	routerNoGrant := setupUpstreamBillingProbeRouterWithStepUp(true, false, false, true)
	for _, body := range []string{"", `{"confirm_rate_anomaly":false}`} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/admin/accounts/1/upstream-billing-probe", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		routerNoGrant.ServeHTTP(rec, req)
		// Reaches service (returns 503 only because stub accountRepo is nil), never 403 STEP_UP_REQUIRED.
		require.Equal(t, http.StatusServiceUnavailable, rec.Code, body)
		require.NotContains(t, rec.Body.String(), "STEP_UP_REQUIRED")
	}

	// 2. confirm_rate_anomaly=true without step-up grant is rejected with 403 STEP_UP_REQUIRED before calling service.
	recDenied := httptest.NewRecorder()
	reqDenied := httptest.NewRequest(http.MethodPost, "/admin/accounts/1/upstream-billing-probe", bytes.NewBufferString(`{"confirm_rate_anomaly":true,"expected_rate_multiplier":2.5}`))
	reqDenied.Header.Set("Content-Type", "application/json")
	routerNoGrant.ServeHTTP(recDenied, reqDenied)
	require.Equal(t, http.StatusForbidden, recDenied.Code, recDenied.Body.String())
	require.Contains(t, recDenied.Body.String(), "STEP_UP_REQUIRED")

	// 3. confirm_rate_anomaly=true with admin API key is rejected with 403 STEP_UP_ADMIN_API_KEY_FORBIDDEN.
	routerAPIKey := setupUpstreamBillingProbeRouterWithStepUp(true, true, true, true)
	recAPIKey := httptest.NewRecorder()
	reqAPIKey := httptest.NewRequest(http.MethodPost, "/admin/accounts/1/upstream-billing-probe", bytes.NewBufferString(`{"confirm_rate_anomaly":true,"expected_rate_multiplier":2.5}`))
	reqAPIKey.Header.Set("Content-Type", "application/json")
	routerAPIKey.ServeHTTP(recAPIKey, reqAPIKey)
	require.Equal(t, http.StatusForbidden, recAPIKey.Code, recAPIKey.Body.String())
	require.Contains(t, recAPIKey.Body.String(), "STEP_UP_ADMIN_API_KEY_FORBIDDEN")

	// 4. confirm_rate_anomaly=true with unwired step-up dependencies fails closed with 503 STEP_UP_UNAVAILABLE.
	routerUnwired := setupUpstreamBillingProbeRouterWithStepUp(false, false, false, false)
	recUnwired := httptest.NewRecorder()
	reqUnwired := httptest.NewRequest(http.MethodPost, "/admin/accounts/1/upstream-billing-probe", bytes.NewBufferString(`{"confirm_rate_anomaly":true,"expected_rate_multiplier":2.5}`))
	reqUnwired.Header.Set("Content-Type", "application/json")
	routerUnwired.ServeHTTP(recUnwired, reqUnwired)
	require.Equal(t, http.StatusServiceUnavailable, recUnwired.Code, recUnwired.Body.String())
	require.Contains(t, recUnwired.Body.String(), "STEP_UP_UNAVAILABLE")

	// 5. confirm_rate_anomaly=true with valid step-up grant passes the gate and reaches service validation.
	routerGranted := setupUpstreamBillingProbeRouterWithStepUp(true, true, false, true)
	recGranted := httptest.NewRecorder()
	reqGranted := httptest.NewRequest(http.MethodPost, "/admin/accounts/1/upstream-billing-probe", bytes.NewBufferString(`{"confirm_rate_anomaly":true,"expected_rate_multiplier":0}`))
	reqGranted.Header.Set("Content-Type", "application/json")
	routerGranted.ServeHTTP(recGranted, reqGranted)
	require.Equal(t, http.StatusBadRequest, recGranted.Code, recGranted.Body.String())
}

type stubAdminProbeAccountRepo struct {
	service.AccountRepository
}

type recordingAdminProbeAccountRepo struct {
	service.AccountRepository
	mu        sync.Mutex
	probedIDs []int64
	probedCh  chan int64
}

func (r *recordingAdminProbeAccountRepo) GetByID(_ context.Context, id int64) (*service.Account, error) {
	r.mu.Lock()
	r.probedIDs = append(r.probedIDs, id)
	ch := r.probedCh
	r.mu.Unlock()
	if ch != nil {
		select {
		case ch <- id:
		default:
		}
	}
	return nil, service.ErrAccountNotFound
}

type bulkProbeAdminService struct {
	*stubAdminService
	accounts map[int64]*service.Account
}

func (s *bulkProbeAdminService) GetAccountsByIDs(_ context.Context, ids []int64) ([]*service.Account, error) {
	out := make([]*service.Account, 0, len(ids))
	for _, id := range ids {
		if acc, ok := s.accounts[id]; ok {
			out = append(out, acc)
		}
	}
	return out, nil
}

func TestAccountHandlerBulkUpdateSchedulesAsyncProbeForEligibleCredentialRotation(t *testing.T) {
	gin.SetMode(gin.TestMode)

	adminSvc := &bulkProbeAdminService{
		stubAdminService: newStubAdminService(),
		accounts: map[int64]*service.Account{
			101: {
				ID:       101,
				Platform: service.PlatformOpenAI,
				Type:     service.AccountTypeAPIKey,
				Status:   service.StatusActive,
				Extra: map[string]any{
					service.UpstreamBillingProbeEnabledExtraKey: true,
				},
			},
			102: {
				ID:       102,
				Platform: service.PlatformOpenAI,
				Type:     service.AccountTypeAPIKey,
				Status:   service.StatusActive,
				Extra: map[string]any{
					service.UpstreamBillingProbeEnabledExtraKey: false,
				},
			},
		},
	}
	probeRepo := &recordingAdminProbeAccountRepo{probedCh: make(chan int64, 4)}
	settingSvc := service.NewSettingService(&upstreamProbeSettingsTestRepo{values: map[string]string{
		service.SettingKeyStepUpEnabled: "false",
	}}, &config.Config{})
	probeSvc := service.NewUpstreamBillingProbeService(probeRepo, nil, settingSvc)
	t.Cleanup(func() { probeSvc.Stop() })

	handler := NewAccountHandler(adminSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	handler.SetUpstreamBillingProbeService(probeSvc)

	router := gin.New()
	router.POST("/admin/accounts/bulk-update", handler.BulkUpdate)

	// 1. Bulk api_key rotation schedules async probe ONLY for eligible probe-enabled account 101 (not opt-out 102).
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/admin/accounts/bulk-update", bytes.NewBufferString(`{"account_ids":[101,102],"credentials":{"api_key":"test-rotated-val"}}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	select {
	case gotID := <-probeRepo.probedCh:
		require.Equal(t, int64(101), gotID)
	case <-time.After(3 * time.Second):
		t.Fatal("expected ScheduleAccountProbeAsync to probe eligible account 101 after bulk credential update")
	}

	// Ensure opt-out account 102 was not scheduled.
	probeSvc.Stop()
	probeRepo.mu.Lock()
	require.Equal(t, []int64{101}, probeRepo.probedIDs)
	probeRepo.mu.Unlock()

	// 2. Non-identity credential patch (pool_mode) must NOT schedule async probes.
	probeRepo2 := &recordingAdminProbeAccountRepo{probedCh: make(chan int64, 4)}
	probeSvc2 := service.NewUpstreamBillingProbeService(probeRepo2, nil, settingSvc)
	handler.SetUpstreamBillingProbeService(probeSvc2)
	rec2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/admin/accounts/bulk-update", bytes.NewBufferString(`{"account_ids":[101],"credentials":{"pool_mode":true}}`))
	req2.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec2, req2)
	require.Equal(t, http.StatusOK, rec2.Code, rec2.Body.String())
	probeSvc2.Stop()
	probeRepo2.mu.Lock()
	require.Empty(t, probeRepo2.probedIDs, "non-identity credential patch must not trigger async probes")
	probeRepo2.mu.Unlock()
}
