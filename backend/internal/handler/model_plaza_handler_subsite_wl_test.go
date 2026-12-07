//go:build unit

package handler

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type wlPlazaSettingRepoStub struct {
	service.SettingRepository
	values map[string]string
}

func (r *wlPlazaSettingRepoStub) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

type wlPlazaChannelRepoStub struct {
	service.ChannelRepository
}

func (r *wlPlazaChannelRepoStub) ListAll(_ context.Context) ([]service.Channel, error) {
	return nil, nil
}

type wlPlazaGroupRepoStub struct {
	service.GroupRepository
}

func (r *wlPlazaGroupRepoStub) ListActive(_ context.Context) ([]service.Group, error) {
	return nil, nil
}

type wlPlazaUserRepoStub struct {
	service.UserRepository
	users map[int64]*service.User
}

func (r *wlPlazaUserRepoStub) GetByID(_ context.Context, id int64) (*service.User, error) {
	if u, ok := r.users[id]; ok && u != nil {
		cp := *u
		return &cp, nil
	}
	return nil, service.ErrUserNotFound
}

type wlPlazaSubsiteRepoStub struct {
	service.SubsiteRepository
	subsites map[int64]*service.Subsite
}

func (r *wlPlazaSubsiteRepoStub) GetSubsiteByID(_ context.Context, id int64) (*service.Subsite, error) {
	if s, ok := r.subsites[id]; ok && s != nil {
		cp := *s
		return &cp, nil
	}
	return nil, service.ErrSubsiteNotFound
}

func (r *wlPlazaSubsiteRepoStub) ListGroupConfigsBySubsiteID(_ context.Context, _ int64) ([]service.SubsiteGroupConfig, error) {
	return nil, nil
}

func (r *wlPlazaSubsiteRepoStub) ListUserGroupRatesBySubsiteID(_ context.Context, _ int64) ([]service.SubsiteUserGroupRate, error) {
	return nil, nil
}

type wlPlazaUserSubRepoStub struct {
	service.UserSubscriptionRepository
}

func (r *wlPlazaUserSubRepoStub) ListActiveByUserID(_ context.Context, _ int64) ([]service.UserSubscription, error) {
	return nil, nil
}

type wlPlazaUserGroupRateRepoStub struct {
	service.UserGroupRateRepository
}

func (r *wlPlazaUserGroupRateRepoStub) GetByUserID(_ context.Context, _ int64) (map[int64]float64, error) {
	return map[int64]float64{}, nil
}

func TestModelPlazaHandler_Get_SubsiteNeverLeaksMainDescription(t *testing.T) {
	gin.SetMode(gin.TestMode)

	subWithCopyID := int64(81)
	subEmptyCopyID := int64(82)
	subEmptyUserID := int64(820)
	mainUserID := int64(800)

	settingRepo := &wlPlazaSettingRepoStub{
		values: map[string]string{
			service.SettingKeyModelPlazaEnabled:     "true",
			service.SettingKeyModelPlazaRequireAuth: "false",
			service.SettingKeyModelPlazaDescription: "Main Secret Brand Plaza — https://main.example.test",
		},
	}
	settingSvc := service.NewSettingService(settingRepo, &config.Config{})
	plazaSvc := service.NewModelPlazaService(&wlPlazaChannelRepoStub{}, &wlPlazaGroupRepoStub{}, nil, nil, nil)

	userRepo := &wlPlazaUserRepoStub{
		users: map[int64]*service.User{
			subEmptyUserID: {ID: subEmptyUserID, Email: "sub82@example.test", Role: service.RoleUser, Status: service.StatusActive, SubsiteID: &subEmptyCopyID},
			mainUserID:     {ID: mainUserID, Email: "main@example.test", Role: service.RoleUser, Status: service.StatusActive},
		},
	}
	subSvc := service.NewSubsiteService(&wlPlazaSubsiteRepoStub{
		subsites: map[int64]*service.Subsite{
			subWithCopyID:  {ID: subWithCopyID, OwnerUserID: 981, Status: service.SubsiteStatusActive, ModelPlazaDescription: "Sub81 Exclusive Copy"},
			subEmptyCopyID: {ID: subEmptyCopyID, OwnerUserID: 982, Status: service.SubsiteStatusActive, ModelPlazaDescription: ""},
		},
	}, &config.Config{}, nil, nil, nil, nil)

	apiKeySvc := service.NewAPIKeyService(nil, userRepo, nil, &wlPlazaUserSubRepoStub{}, &wlPlazaUserGroupRateRepoStub{}, nil, &config.Config{})
	apiKeySvc.SetSubsiteService(subSvc)

	h := NewModelPlazaHandler(plazaSvc, apiKeySvc, settingSvc, nil)

	call := func(userID int64, tenant *service.SubsiteTenant) modelPlazaResponse {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		req := httptest.NewRequest(http.MethodGet, "/api/v1/model-plaza", nil)
		if tenant != nil {
			req = req.WithContext(service.WithSubsiteTenant(req.Context(), tenant))
		}
		c.Request = req
		if userID > 0 {
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: userID})
		}
		h.Get(c)
		require.Equal(t, http.StatusOK, w.Code)
		var env struct {
			Data modelPlazaResponse `json:"data"`
		}
		require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
		return env.Data
	}

	// 1. Main site anonymous & main user receive main-site description.
	mainResp := call(0, nil)
	require.Equal(t, "Main Secret Brand Plaza — https://main.example.test", mainResp.Description)
	require.False(t, mainResp.CustomDescription)

	mainUserResp := call(mainUserID, nil)
	require.Equal(t, "Main Secret Brand Plaza — https://main.example.test", mainUserResp.Description)
	require.False(t, mainUserResp.CustomDescription)

	// 2. Active subsite with custom description receives its own copy.
	tenantWithCopy := &service.SubsiteTenant{
		ID: subWithCopyID, Status: service.SubsiteStatusActive, Domain: "sub81.example.test", DomainStatus: service.SubsiteDomainStatusActive,
		ModelPlazaDescription: "Sub81 Exclusive Copy",
	}
	subCopyResp := call(0, tenantWithCopy)
	require.Equal(t, "Sub81 Exclusive Copy", subCopyResp.Description)
	require.True(t, subCopyResp.CustomDescription)

	// 3. Active subsite with EMPTY description MUST return "" (never leak main-site description).
	tenantEmpty := &service.SubsiteTenant{
		ID: subEmptyCopyID, Status: service.SubsiteStatusActive, Domain: "sub82.example.test", DomainStatus: service.SubsiteDomainStatusActive,
		ModelPlazaDescription: "",
	}
	subEmptyResp := call(0, tenantEmpty)
	require.Empty(t, subEmptyResp.Description)
	require.False(t, subEmptyResp.CustomDescription)

	// 4. Authenticated subsite user (even with nil tenant) whose subsite has empty description MUST return "".
	subUserResp := call(subEmptyUserID, nil)
	require.Empty(t, subUserResp.Description)
	require.False(t, subUserResp.CustomDescription)

	// 5. Nil apiKeyService on active subsite with empty description ALSO returns "" (never leaks main description).
	hNoAPIKey := NewModelPlazaHandler(plazaSvc, nil, settingSvc, nil)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest(http.MethodGet, "/api/v1/model-plaza", nil)
	c.Request = req.WithContext(service.WithSubsiteTenant(req.Context(), tenantEmpty))
	hNoAPIKey.Get(c)
	require.Equal(t, http.StatusOK, w.Code)
	var env struct {
		Data modelPlazaResponse `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	require.Empty(t, env.Data.Description)
}

type countingPlazaChannelRepoStub struct {
	service.ChannelRepository
	channels []service.Channel
	calls    atomic.Int64
}

func (r *countingPlazaChannelRepoStub) ListAll(_ context.Context) ([]service.Channel, error) {
	r.calls.Add(1)
	return r.channels, nil
}

type countingPlazaGroupRepoStub struct {
	service.GroupRepository
	groups []service.Group
	calls  atomic.Int64
}

func (r *countingPlazaGroupRepoStub) ListActive(_ context.Context) ([]service.Group, error) {
	r.calls.Add(1)
	return r.groups, nil
}

type countingPlazaGQCRepoStub struct {
	service.GroupQualityCheckRepository
	settings map[int64]*service.GroupQualityCheckSettings
	calls    atomic.Int64
}

func (r *countingPlazaGQCRepoStub) UpsertSettings(_ context.Context, s *service.GroupQualityCheckSettings) (*service.GroupQualityCheckSettings, error) {
	cp := *s
	r.settings[s.GroupID] = &cp
	return &cp, nil
}

func (r *countingPlazaGQCRepoStub) ListAllSettings(_ context.Context) ([]*service.GroupQualityCheckSettings, error) {
	r.calls.Add(1)
	out := make([]*service.GroupQualityCheckSettings, 0, len(r.settings))
	for _, s := range r.settings {
		out = append(out, s)
	}
	return out, nil
}

func (r *countingPlazaGQCRepoStub) ListRecentResults(_ context.Context, groupID int64, _ time.Time, _ int) ([]*service.GroupQualityCheckResult, error) {
	return []*service.GroupQualityCheckResult{{GroupID: groupID, AccountID: 1, Status: "success", CreatedAt: time.Now()}}, nil
}

func TestModelPlazaHandler_Get_AnonCacheTenantIsolationETag304GzipAndInvalidation(t *testing.T) {
	gin.SetMode(gin.TestMode)

	pIn := 3e-6
	pOut := 1.5e-5
	chRepo := &countingPlazaChannelRepoStub{
		channels: []service.Channel{{
			ID: 1, Name: "ch-main", Status: service.StatusActive, GroupIDs: []int64{10},
			ModelPricing: []service.ChannelModelPricing{{
				Platform: service.PlatformAnthropic, Models: []string{"claude-sonnet-4"},
				BillingMode: service.BillingModeToken, InputPrice: &pIn, OutputPrice: &pOut,
			}},
		}},
	}
	grpRepo := &countingPlazaGroupRepoStub{
		groups: []service.Group{{
			ID: 10, Name: "main-public-group", Platform: service.PlatformAnthropic,
			SubscriptionType: service.SubscriptionTypeStandard, RateMultiplier: 1.0,
		}},
	}
	gqcRepo := &countingPlazaGQCRepoStub{
		settings: map[int64]*service.GroupQualityCheckSettings{
			10: {GroupID: 10, Enabled: true},
		},
	}
	gqcSvc := service.NewGroupQualityCheckService(gqcRepo, nil)
	plazaSvc := service.NewModelPlazaService(chRepo, grpRepo, nil, nil, nil)
	settingRepo := &versionedSettingRepoStub{
		values: map[string]string{
			service.SettingKeyModelPlazaEnabled:     "true",
			service.SettingKeyModelPlazaRequireAuth: "false",
			service.SettingKeyModelPlazaDescription: "Main Secret Plaza Copy",
		},
	}
	settingSvc := service.NewSettingService(settingRepo, &config.Config{})
	userRepo := &wlPlazaUserRepoStub{
		users: map[int64]*service.User{
			500: {ID: 500, Email: "u500@example.test", Role: service.RoleUser, Status: service.StatusActive},
		},
	}
	apiKeySvc := service.NewAPIKeyService(nil, userRepo, nil, &wlPlazaUserSubRepoStub{}, &wlPlazaUserGroupRateRepoStub{}, nil, &config.Config{})
	h := NewModelPlazaHandler(plazaSvc, apiKeySvc, settingSvc, gqcSvc)

	call := func(userID int64, tenant *service.SubsiteTenant, acceptEnc, ifNoneMatch string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		r := httptest.NewRequest(http.MethodGet, "/api/v1/model-plaza", nil)
		if acceptEnc != "" {
			r.Header.Set("Accept-Encoding", acceptEnc)
		}
		if ifNoneMatch != "" {
			r.Header.Set("If-None-Match", ifNoneMatch)
		}
		if tenant != nil {
			r = r.WithContext(service.WithSubsiteTenant(r.Context(), tenant))
		}
		c.Request = r
		if userID > 0 {
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: userID})
		}
		h.Get(c)
		return w
	}

	// 1. Anonymous main cold request -> 200 OK, public max-age=30, Vary: Host, Authorization, Accept-Encoding.
	wAnon := call(0, nil, "", "")
	require.Equal(t, http.StatusOK, wAnon.Code)
	require.Equal(t, "public, max-age=30", wAnon.Header().Get("Cache-Control"))
	vary := strings.Join(wAnon.Header().Values("Vary"), ", ")
	require.Contains(t, vary, "Host")
	require.Contains(t, vary, "Authorization")
	require.Contains(t, vary, "Accept-Encoding")
	rawETag := wAnon.Header().Get("ETag")
	require.NotEmpty(t, rawETag)
	require.Contains(t, wAnon.Body.String(), `"quality_status":"healthy"`)
	require.Equal(t, int64(1), chRepo.calls.Load())
	require.Equal(t, int64(1), gqcRepo.calls.Load())

	// 2. Warm gzip + 304 hit -> 0 DB queries!
	wGzip := call(0, nil, "gzip", "")
	require.Equal(t, http.StatusOK, wGzip.Code)
	require.Equal(t, "gzip", wGzip.Header().Get("Content-Encoding"))
	gzipETag := wGzip.Header().Get("ETag")
	require.NotEqual(t, rawETag, gzipETag)
	require.Equal(t, wAnon.Body.Bytes(), gunzipBytes(t, wGzip.Body.Bytes()))
	require.Equal(t, int64(1), chRepo.calls.Load())
	require.Equal(t, int64(1), gqcRepo.calls.Load())

	w304 := call(0, nil, "gzip", gzipETag)
	require.Equal(t, http.StatusNotModified, w304.Code)
	require.Empty(t, w304.Body.Bytes())

	// 3. Authenticated user gets private, no-cache + ETag + 304 + gzip.
	wAuth := call(500, nil, "gzip", "")
	require.Equal(t, http.StatusOK, wAuth.Code)
	require.Equal(t, "private, no-cache", wAuth.Header().Get("Cache-Control"))
	require.Equal(t, "gzip", wAuth.Header().Get("Content-Encoding"))
	authETag := wAuth.Header().Get("ETag")
	require.NotEmpty(t, authETag)
	wAuth304 := call(500, nil, "gzip", authETag)
	require.Equal(t, http.StatusNotModified, wAuth304.Code)

	// 4. Active subsite anonymous request is strictly isolated from warm main snapshot!
	subTenant := &service.SubsiteTenant{
		ID: 88, Status: service.SubsiteStatusActive, Domain: "sub88.example.test", DomainStatus: service.SubsiteDomainStatusActive,
		ModelPlazaDescription: "",
	}
	wSub := call(0, subTenant, "", "")
	require.Equal(t, http.StatusOK, wSub.Code)
	require.NotContains(t, wSub.Body.String(), "Main Secret Plaza Copy")

	// 5. SetGroupEnabled invalidates GQC + anonymous plaza snapshot immediately.
	_, err := gqcSvc.SetGroupEnabled(context.Background(), 10, false)
	require.NoError(t, err)
	wAfterGQC := call(0, nil, "", rawETag)
	require.Equal(t, http.StatusOK, wAfterGQC.Code)
	require.NotContains(t, wAfterGQC.Body.String(), `"quality_status":"healthy"`)
	require.NotEqual(t, rawETag, wAfterGQC.Header().Get("ETag"))

	// 6. ModelPlazaService.InvalidateCache invalidates anonymous plaza snapshot immediately.
	chRepo.channels[0].ModelPricing[0].Models = []string{"claude-opus-4"}
	plazaSvc.InvalidateCache()
	wAfterPlazaInv := call(0, nil, "", "")
	require.Equal(t, http.StatusOK, wAfterPlazaInv.Code)
	require.Contains(t, wAfterPlazaInv.Body.String(), "claude-opus-4")
}

func BenchmarkModelPlazaHandler_Get_AnonWarmSnapshot(b *testing.B) {
	gin.SetMode(gin.ReleaseMode)

	// Build a realistic ~295 KB model-plaza payload (20 groups × 40 models).
	pIn := 3e-6
	pOut := 1.5e-5
	groups := make([]service.Group, 0, 20)
	groupIDs := make([]int64, 0, 20)
	for i := int64(1); i <= 20; i++ {
		groups = append(groups, service.Group{
			ID:               i,
			Name:             fmt.Sprintf("production-route-group-%02d", i),
			Description:      "Production high-availability model routing group with multi-region failover",
			Platform:         service.PlatformAnthropic,
			SubscriptionType: service.SubscriptionTypeStandard,
			RateMultiplier:   1.0 + float64(i)*0.05,
		})
		groupIDs = append(groupIDs, i)
	}
	models := make([]string, 0, 40)
	for j := 1; j <= 40; j++ {
		models = append(models, fmt.Sprintf("claude-production-model-v%02d-20261207", j))
	}
	chRepo := &countingPlazaChannelRepoStub{
		channels: []service.Channel{{
			ID: 1, Name: "bench-ch", Status: service.StatusActive, GroupIDs: groupIDs,
			ModelPricing: []service.ChannelModelPricing{{
				Platform: service.PlatformAnthropic, Models: models,
				BillingMode: service.BillingModeToken, InputPrice: &pIn, OutputPrice: &pOut,
			}},
		}},
	}
	grpRepo := &countingPlazaGroupRepoStub{groups: groups}
	gqcRepo := &countingPlazaGQCRepoStub{
		settings: map[int64]*service.GroupQualityCheckSettings{1: {GroupID: 1, Enabled: true}},
	}
	plazaSvc := service.NewModelPlazaService(chRepo, grpRepo, nil, nil, nil)
	gqcSvc := service.NewGroupQualityCheckService(gqcRepo, nil)
	settingRepo := &versionedSettingRepoStub{
		values: map[string]string{
			service.SettingKeyModelPlazaEnabled:     "true",
			service.SettingKeyModelPlazaRequireAuth: "false",
			service.SettingKeyModelPlazaDescription: "Benchmark Model Plaza",
		},
	}
	settingSvc := service.NewSettingService(settingRepo, &config.Config{})
	h := NewModelPlazaHandler(plazaSvc, nil, settingSvc, gqcSvc)

	// Warm once.
	warmW := httptest.NewRecorder()
	warmC, _ := gin.CreateTestContext(warmW)
	warmC.Request = httptest.NewRequest(http.MethodGet, "/api/v1/model-plaza", nil)
	warmC.Request.Header.Set("Accept-Encoding", "gzip")
	h.Get(warmC)
	if warmW.Code != http.StatusOK {
		b.Fatalf("expected 200 warm response, got %d", warmW.Code)
	}
	gzipETag := warmW.Header().Get("ETag")
	chCallsAfterWarm := chRepo.calls.Load()
	grpCallsAfterWarm := grpRepo.calls.Load()
	gqcCallsAfterWarm := gqcRepo.calls.Load()

	b.Run("gzip_200", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/model-plaza", nil)
			c.Request.Header.Set("Accept-Encoding", "gzip")
			h.Get(c)
		}
		if chRepo.calls.Load() != chCallsAfterWarm || grpRepo.calls.Load() != grpCallsAfterWarm || gqcRepo.calls.Load() != gqcCallsAfterWarm {
			b.Fatalf("expected 0 DB queries on warm model-plaza path")
		}
	})

	b.Run("etag_304", func(b *testing.B) {
		b.ReportAllocs()
		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			w := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(w)
			c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/model-plaza", nil)
			c.Request.Header.Set("Accept-Encoding", "gzip")
			c.Request.Header.Set("If-None-Match", gzipETag)
			h.Get(c)
		}
		if chRepo.calls.Load() != chCallsAfterWarm || grpRepo.calls.Load() != grpCallsAfterWarm || gqcRepo.calls.Load() != gqcCallsAfterWarm {
			b.Fatalf("expected 0 DB queries on 304 model-plaza path")
		}
	})
}
