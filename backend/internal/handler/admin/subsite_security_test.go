//go:build unit

package admin

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/service/announcement"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestAdminSubsiteHandler_EdgeSecretConfiguredAndContractFields(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &fakeAdminSubsiteRepo{
		subsites: map[int64]*service.Subsite{
			1: {ID: 1, OwnerUserID: 88, Status: service.SubsiteStatusActive, SiteName: "Beta", SiteSubtitle: "Beta Sub", DailyTransferLimit: 800},
		},
		domains: map[int64]*service.SubsiteDomain{
			10: {ID: 10, SubsiteID: 1, Domain: "beta.example.test", Status: service.SubsiteDomainStatusActive, CertStatus: service.SubsiteCertStatusError, CertLastError: "HTTPS endpoint returned status 502"},
		},
		wallets:    map[int64]service.SubsiteWallet{1: {SubsiteID: 1}},
		userCounts: map[int64]int64{1: 3},
	}
	settingRepo := &fakeAdminSettingRepo{values: map[string]string{}}
	cfg := &config.Config{Subsite: config.SubsiteConfig{EdgeSecret: "super-secret-value-never-leak"}}
	settingSvc := service.NewSettingService(settingRepo, cfg)
	subSvc := service.NewSubsiteService(repo, cfg, settingSvc, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, settingSvc)
	h := NewSubsiteHandler(consoleSvc)

	r := gin.New()
	g := r.Group("/api/v1/admin/subsites", func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
		c.Next()
	})
	g.GET("/config", h.GetConfig)
	g.PUT("/config", h.UpdateConfig)
	g.GET("/:id", h.Get)

	// 1. GET /config exposes edge_secret_configured=true and NEVER leaks secret value
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/subsites/config", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"edge_secret_configured":true`)
	require.NotContains(t, w.Body.String(), "super-secret-value-never-leak")

	// 2. PUT /config with invalid JSON returns structured INVALID_REQUEST
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/admin/subsites/config", bytes.NewBufferString(`{bad`)))
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), `"reason":"INVALID_REQUEST"`)

	// 3. GET /:id exposes site_subtitle, daily_transfer_limit, cert_error_code, cert_error_status
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/subsites/1", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"site_subtitle":"Beta Sub"`)
	require.Contains(t, w.Body.String(), `"daily_transfer_limit":800`)
	require.Contains(t, w.Body.String(), `"cert_error_code":"http_status_error"`)
	require.Contains(t, w.Body.String(), `"cert_error_status":502`)

	// 4. Empty EdgeSecret -> edge_secret_configured=false
	emptyCfg := &config.Config{}
	emptySvc := service.NewSubsiteService(repo, emptyCfg, settingSvc, nil, nil, nil)
	emptyH := NewSubsiteHandler(service.NewSubsiteConsoleService(emptySvc, nil, nil, nil, nil, nil, nil, nil, nil, settingSvc))
	rEmpty := gin.New()
	rEmpty.GET("/api/v1/admin/subsites/config", emptyH.GetConfig)
	w = httptest.NewRecorder()
	rEmpty.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/subsites/config", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"edge_secret_configured":false`)
}

// B-2: Admin AnnouncementHandler exposes & persists show_on_subsites.
type announcementShowOnSubsitesRepo struct {
	announcementRepoCapture
	created *announcement.Announcement
	updated *announcement.Announcement
}

func (r *announcementShowOnSubsitesRepo) Create(_ context.Context, a *announcement.Announcement) error {
	a.ID = 77
	a.CreatedAt = time.Now().UTC()
	a.UpdatedAt = a.CreatedAt
	cp := *a
	r.created = &cp
	return nil
}

func (r *announcementShowOnSubsitesRepo) GetByID(_ context.Context, id int64) (*announcement.Announcement, error) {
	if r.created != nil && r.created.ID == id {
		cp := *r.created
		return &cp, nil
	}
	return &announcement.Announcement{ID: id, Title: "t", Content: "c", Status: announcement.AnnouncementStatusActive, ShowOnSubsites: true}, nil
}

func (r *announcementShowOnSubsitesRepo) Update(_ context.Context, a *announcement.Announcement) error {
	cp := *a
	r.updated = &cp
	return nil
}

func TestAdminAnnouncementHandler_B2_ShowOnSubsites(t *testing.T) {
	gin.SetMode(gin.TestMode)
	repo := &announcementShowOnSubsitesRepo{}
	svc := service.NewAnnouncementService(repo, &announcementReadRepoCapture{}, &announcementUserRepoCapture{}, &announcementUserSubRepoCapture{})
	h := NewAnnouncementHandler(svc)

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
		c.Next()
	})
	r.POST("/admin/announcements", h.Create)
	r.PUT("/admin/announcements/:id", h.Update)

	// Create with show_on_subsites=true is forced to false (main-site announcements never leak to subsites)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/admin/announcements", bytes.NewBufferString(`{"title":"Main Only","content":"Hello","show_on_subsites":true}`)))
	require.Equal(t, http.StatusOK, w.Code)
	require.NotNil(t, repo.created)
	require.False(t, repo.created.ShowOnSubsites)
	require.Contains(t, w.Body.String(), `"show_on_subsites":false`)

	// Update trying to toggle show_on_subsites=true is also forced to false
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/admin/announcements/77", bytes.NewBufferString(`{"show_on_subsites":true}`)))
	require.Equal(t, http.StatusOK, w.Code)
	require.NotNil(t, repo.updated)
	require.False(t, repo.updated.ShowOnSubsites)
	require.Contains(t, w.Body.String(), `"show_on_subsites":false`)
}
