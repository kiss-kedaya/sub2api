//go:build unit

package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type uakTestUsageRepo struct {
	service.UsageLogRepository
	logs           map[int64]*service.UsageLog
	listFilters    []usagestats.UsageLogFilters
	trafficFilters []service.TrafficFilter
	keyOptionCalls []bool
}

func (r *uakTestUsageRepo) GetByID(_ context.Context, id int64) (*service.UsageLog, error) {
	if rec, ok := r.logs[id]; ok {
		cp := *rec
		return &cp, nil
	}
	return nil, service.ErrUsageLogNotFound
}

func (r *uakTestUsageRepo) ListWithFilters(_ context.Context, _ pagination.PaginationParams, f usagestats.UsageLogFilters) ([]service.UsageLog, *pagination.PaginationResult, error) {
	r.listFilters = append(r.listFilters, f)
	return []service.UsageLog{}, &pagination.PaginationResult{Total: 0, Page: 1, PageSize: 20}, nil
}

func (r *uakTestUsageRepo) Traffic(_ context.Context, f service.TrafficFilter) (*service.TrafficReport, error) {
	r.trafficFilters = append(r.trafficFilters, f)
	return &service.TrafficReport{}, nil
}

func (r *uakTestUsageRepo) RecordTraffic(context.Context, service.TrafficEvent) error {
	return nil
}

func (r *uakTestUsageRepo) TrafficKeyOptions(_ context.Context, _ int64, _ string) ([]service.TrafficKeyOption, error) {
	r.keyOptionCalls = append(r.keyOptionCalls, false)
	return []service.TrafficKeyOption{}, nil
}

func (r *uakTestUsageRepo) TrafficKeyOptionsScoped(_ context.Context, _ int64, _ string, personalOnly bool) ([]service.TrafficKeyOption, error) {
	r.keyOptionCalls = append(r.keyOptionCalls, personalOnly)
	return []service.TrafficKeyOption{{ID: 11, Name: "Personal Key"}}, nil
}

type uakTestAPIKeyRepo struct {
	service.APIKeyRepository
	keys map[int64]*service.APIKey
}

func (r *uakTestAPIKeyRepo) GetByID(_ context.Context, id int64) (*service.APIKey, error) {
	if k, ok := r.keys[id]; ok {
		cp := *k
		return &cp, nil
	}
	return nil, service.ErrAPIKeyNotFound
}

type uakTestOpsRepo struct {
	service.OpsRepository
	listFilters []*service.OpsErrorLogFilter
	details     map[int64]*service.OpsErrorLogDetail
}

func (r *uakTestOpsRepo) ListErrorLogs(_ context.Context, f *service.OpsErrorLogFilter) (*service.OpsErrorLogList, error) {
	cp := *f
	r.listFilters = append(r.listFilters, &cp)
	return &service.OpsErrorLogList{Errors: []*service.OpsErrorLog{}, Page: 1, PageSize: 20}, nil
}

func (r *uakTestOpsRepo) GetErrorLogByID(_ context.Context, id int64) (*service.OpsErrorLogDetail, error) {
	if d, ok := r.details[id]; ok {
		cp := *d
		return &cp, nil
	}
	return nil, service.ErrOpsDisabled
}

type uakTestSettingRepo struct {
	service.SettingRepository
}

func (uakTestSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	if key == service.SettingKeyAllowUserViewErrorRequests {
		return "true", nil
	}
	return "", service.ErrSettingNotFound
}

func (uakTestSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if k == service.SettingKeyAllowUserViewErrorRequests {
			out[k] = "true"
		}
	}
	return out, nil
}

func (uakTestSettingRepo) Set(context.Context, string, string) error {
	return nil
}

func TestUAK_TeamIsolationAcrossAllUsageTrafficAndErrorEndpoints(t *testing.T) {
	gin.SetMode(gin.TestMode)

	teamID := int64(55)
	teamKeyID := int64(10)
	personalKeyID := int64(11)
	uid := int64(7)
	now := time.Now().UTC()

	usageRepo := &uakTestUsageRepo{
		logs: map[int64]*service.UsageLog{
			100: {ID: 100, UserID: uid, TeamID: &teamID, APIKeyID: teamKeyID, CreatedAt: now},
			101: {ID: 101, UserID: uid, APIKeyID: personalKeyID, CreatedAt: now},
		},
	}
	apiKeyRepo := &uakTestAPIKeyRepo{
		keys: map[int64]*service.APIKey{
			teamKeyID:     {ID: teamKeyID, UserID: uid, TeamID: &teamID, Name: "TeamKey", Status: service.StatusActive},
			personalKeyID: {ID: personalKeyID, UserID: uid, Name: "PersonalKey", Status: service.StatusActive},
		},
	}
	opsRepo := &uakTestOpsRepo{
		details: map[int64]*service.OpsErrorLogDetail{
			55: {
				OpsErrorLog: service.OpsErrorLog{
					ID:         55,
					CreatedAt:  now,
					UserID:     &uid,
					APIKeyID:   &teamKeyID,
					Platform:   service.PlatformOpenAI,
					Model:      "gpt-5",
					StatusCode: http.StatusBadGateway,
					Phase:      "upstream",
					Type:       "upstream_error",
				},
				ErrorBody: `{"error":"boom"}`,
			},
		},
	}

	cfg := &config.Config{Ops: config.OpsConfig{Enabled: true}}
	apiKeySvc := service.NewAPIKeyService(apiKeyRepo, nil, nil, nil, nil, nil, cfg)
	usageSvc := service.NewUsageService(usageRepo, nil, nil, nil)
	settingSvc := service.NewSettingService(uakTestSettingRepo{}, cfg)
	opsSvc := service.NewOpsService(opsRepo, uakTestSettingRepo{}, cfg, nil, nil, nil, nil, nil, nil, nil, nil)
	opsSvc.SetAPIKeyService(apiKeySvc)

	h := NewUsageHandler(usageSvc, apiKeySvc, opsSvc, settingSvc)

	buildRouter := func(authMethod string) *gin.Engine {
		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: uid})
			c.Set("auth_method", authMethod)
			c.Next()
		})
		r.GET("/api/v1/usage", h.List)
		r.GET("/api/v1/usage/:id", h.GetByID)
		r.GET("/api/v1/usage/traffic", h.Traffic)
		r.GET("/api/v1/usage/traffic/keys", h.TrafficKeys)
		r.GET("/api/v1/usage/errors", h.ListErrors)
		r.GET("/api/v1/usage/errors/:id", h.GetErrorDetail)
		r.GET("/api/v1/user/api-keys/:id/usage", h.GetMyAPIKeyUsage)
		r.GET("/api/v1/user/api-keys/:id/usage/daily", h.GetMyAPIKeyDailyUsage)
		return r
	}

	rUak := buildRouter(service.AuditAuthMethodUserAPIKey)
	rJWT := buildRouter(service.AuditAuthMethodJWT)

	// 1. ?team_id= forbidden under uak_
	w := httptest.NewRecorder()
	rUak.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/usage?team_id=55", nil))
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), "PERSONAL_API_KEY_FORBIDDEN")

	// 2. ?api_key_id=<teamKeyID> forbidden under uak_
	w = httptest.NewRecorder()
	rUak.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/usage?api_key_id=10", nil))
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), "PERSONAL_API_KEY_FORBIDDEN")

	// 3. Default usage list under uak_ enforces PersonalOnly=true
	w = httptest.NewRecorder()
	rUak.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/usage", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Len(t, usageRepo.listFilters, 1)
	require.True(t, usageRepo.listFilters[0].PersonalOnly)
	require.Nil(t, usageRepo.listFilters[0].TeamID)

	// 4. GET /usage/:id rejects team usage record under uak_
	w = httptest.NewRecorder()
	rUak.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/usage/100", nil))
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), "PERSONAL_API_KEY_FORBIDDEN")

	// 5. GET /user/api-keys/:id/usage & /daily reject team key under uak_
	for _, path := range []string{"/api/v1/user/api-keys/10/usage", "/api/v1/user/api-keys/10/usage/daily"} {
		w = httptest.NewRecorder()
		rUak.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusForbidden, w.Code, path)
		require.Contains(t, w.Body.String(), "PERSONAL_API_KEY_FORBIDDEN")
	}

	// 6. Traffic & TrafficKeys enforce PersonalOnly=true and reject team api_key_id
	w = httptest.NewRecorder()
	rUak.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/usage/traffic?api_key_id=10", nil))
	require.Equal(t, http.StatusForbidden, w.Code)

	w = httptest.NewRecorder()
	rUak.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/usage/traffic", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Len(t, usageRepo.trafficFilters, 1)
	require.True(t, usageRepo.trafficFilters[0].PersonalOnly)

	w = httptest.NewRecorder()
	rUak.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/usage/traffic/keys", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, []bool{true}, usageRepo.keyOptionCalls)

	// 7. Errors list & detail enforce ExcludeTeamKeys=true under uak_, while JWT still sees team error
	w = httptest.NewRecorder()
	rUak.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/usage/errors?api_key_id=10", nil))
	require.Equal(t, http.StatusForbidden, w.Code)

	w = httptest.NewRecorder()
	rUak.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/usage/errors", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Len(t, opsRepo.listFilters, 1)
	require.True(t, opsRepo.listFilters[0].ExcludeTeamKeys)

	w = httptest.NewRecorder()
	rUak.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/usage/errors/55", nil))
	require.Equal(t, http.StatusNotFound, w.Code)

	w = httptest.NewRecorder()
	rJWT.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/usage/errors/55", nil))
	require.Equal(t, http.StatusOK, w.Code)
}
