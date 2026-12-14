package admin

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/service/announcement"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type announcementRepoCapture struct {
	announcement.AnnouncementRepository
	listParams  pagination.PaginationParams
	listFilters announcement.AnnouncementListFilters
	listItems   []announcement.Announcement
}

func (r *announcementRepoCapture) List(ctx context.Context, params pagination.PaginationParams, filters announcement.AnnouncementListFilters) ([]announcement.Announcement, *pagination.PaginationResult, error) {
	r.listParams = params
	r.listFilters = filters
	items := r.listItems
	if items == nil {
		items = []announcement.Announcement{}
	}
	return items, &pagination.PaginationResult{
		Total:    int64(len(items)),
		Page:     params.Page,
		PageSize: params.PageSize,
		Pages:    1,
	}, nil
}

func (r *announcementRepoCapture) GetByID(ctx context.Context, id int64) (*announcement.Announcement, error) {
	return &announcement.Announcement{
		ID:        id,
		Title:     "announcement",
		Content:   "content",
		Status:    announcement.AnnouncementStatusActive,
		CreatedAt: time.Now(),
		UpdatedAt: time.Now(),
	}, nil
}

type announcementUserRepoCapture struct {
	service.UserRepository
	listParams pagination.PaginationParams
}

func (r *announcementUserRepoCapture) ListWithFilters(ctx context.Context, params pagination.PaginationParams, filters service.UserListFilters) ([]service.User, *pagination.PaginationResult, error) {
	r.listParams = params
	return []service.User{}, &pagination.PaginationResult{
		Total:    0,
		Page:     params.Page,
		PageSize: params.PageSize,
		Pages:    0,
	}, nil
}

type announcementReadRepoCapture struct {
	announcement.AnnouncementReadRepository
}

func (r *announcementReadRepoCapture) GetReadMapByUsers(ctx context.Context, announcementID int64, userIDs []int64) (map[int64]time.Time, error) {
	return map[int64]time.Time{}, nil
}

type announcementUserSubRepoCapture struct {
	service.UserSubscriptionRepository
}

func newAnnouncementSortTestRouter(announcementRepo *announcementRepoCapture, userRepo *announcementUserRepoCapture) *gin.Engine {
	gin.SetMode(gin.TestMode)
	svc := service.NewAnnouncementService(
		announcementRepo,
		&announcementReadRepoCapture{},
		userRepo,
		&announcementUserSubRepoCapture{},
	)
	handler := NewAnnouncementHandler(svc)
	router := gin.New()
	router.GET("/admin/announcements", handler.List)
	router.GET("/admin/announcements/:id/read-status", handler.ListReadStatus)
	return router
}

func TestAdminAnnouncementListSortParams(t *testing.T) {
	announcementRepo := &announcementRepoCapture{}
	userRepo := &announcementUserRepoCapture{}
	router := newAnnouncementSortTestRouter(announcementRepo, userRepo)

	req := httptest.NewRequest(http.MethodGet, "/admin/announcements?sort_by=title&sort_order=ASC", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "title", announcementRepo.listParams.SortBy)
	require.Equal(t, "ASC", announcementRepo.listParams.SortOrder)
}

func TestAdminAnnouncementListSortDefaults(t *testing.T) {
	announcementRepo := &announcementRepoCapture{}
	userRepo := &announcementUserRepoCapture{}
	router := newAnnouncementSortTestRouter(announcementRepo, userRepo)

	req := httptest.NewRequest(http.MethodGet, "/admin/announcements", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "created_at", announcementRepo.listParams.SortBy)
	require.Equal(t, "desc", announcementRepo.listParams.SortOrder)
}

func TestAdminAnnouncementReadStatusSortParams(t *testing.T) {
	announcementRepo := &announcementRepoCapture{}
	userRepo := &announcementUserRepoCapture{}
	router := newAnnouncementSortTestRouter(announcementRepo, userRepo)

	req := httptest.NewRequest(http.MethodGet, "/admin/announcements/1/read-status?sort_by=balance&sort_order=DESC", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "balance", userRepo.listParams.SortBy)
	require.Equal(t, "DESC", userRepo.listParams.SortOrder)
}

func TestAdminAnnouncementReadStatusSortDefaults(t *testing.T) {
	announcementRepo := &announcementRepoCapture{}
	userRepo := &announcementUserRepoCapture{}
	router := newAnnouncementSortTestRouter(announcementRepo, userRepo)

	req := httptest.NewRequest(http.MethodGet, "/admin/announcements/1/read-status", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "email", userRepo.listParams.SortBy)
	require.Equal(t, "asc", userRepo.listParams.SortOrder)
}

type stubAnnouncementSubsiteMetaResolver struct {
	meta  map[int64]service.AdminSubsiteDisplayMeta
	calls int
}

func (r *stubAnnouncementSubsiteMetaResolver) AdminResolveSubsiteDisplayMeta(_ context.Context, _ []int64) map[int64]service.AdminSubsiteDisplayMeta {
	r.calls++
	return r.meta
}

func TestAdminAnnouncementListScopeSeparationAndSubsiteMeta(t *testing.T) {
	gin.SetMode(gin.TestMode)
	subID := int64(42)
	announcementRepo := &announcementRepoCapture{
		listItems: []announcement.Announcement{
			{
				ID:        73,
				Title:     "Subsite Notice",
				Content:   "Only for subsite",
				Status:    announcement.AnnouncementStatusActive,
				SubsiteID: &subID,
				CreatedAt: time.Now(),
				UpdatedAt: time.Now(),
			},
		},
	}
	resolver := &stubAnnouncementSubsiteMetaResolver{
		meta: map[int64]service.AdminSubsiteDisplayMeta{
			42: {Name: "Alpha Station", Domain: "alpha.example.test"},
		},
	}
	svc := service.NewAnnouncementService(
		announcementRepo,
		&announcementReadRepoCapture{},
		&announcementUserRepoCapture{},
		&announcementUserSubRepoCapture{},
	)
	h := NewAnnouncementHandler(svc)
	h.SetSubsiteMetaResolver(resolver)
	router := gin.New()
	router.GET("/admin/announcements", h.List)

	// 1. Default omits scope -> MainOnly=true
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/announcements", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.True(t, announcementRepo.listFilters.MainOnly)
	require.False(t, announcementRepo.listFilters.SubsitesOnly)
	require.Nil(t, announcementRepo.listFilters.SubsiteID)

	// 2. scope=subsite -> SubsitesOnly=true & enriches subsite_id/subsite_name/subsite_domain
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/announcements?scope=subsite", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.False(t, announcementRepo.listFilters.MainOnly)
	require.True(t, announcementRepo.listFilters.SubsitesOnly)
	require.Nil(t, announcementRepo.listFilters.SubsiteID)
	require.Contains(t, rec.Body.String(), `"subsite_id":42`)
	require.Contains(t, rec.Body.String(), `"subsite_name":"Alpha Station"`)
	require.Contains(t, rec.Body.String(), `"subsite_domain":"alpha.example.test"`)

	// 3. scope=subsite&subsite_id=42 -> SubsiteID=42
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/announcements?scope=subsite&subsite_id=42", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.NotNil(t, announcementRepo.listFilters.SubsiteID)
	require.Equal(t, int64(42), *announcementRepo.listFilters.SubsiteID)
	require.False(t, announcementRepo.listFilters.MainOnly)
	require.False(t, announcementRepo.listFilters.SubsitesOnly)

	// 4. scope=all -> neither MainOnly nor SubsitesOnly
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/announcements?scope=all", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.False(t, announcementRepo.listFilters.MainOnly)
	require.False(t, announcementRepo.listFilters.SubsitesOnly)

	// 5. Invalid scope or conflicting scope=main&subsite_id=42 -> 400
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/announcements?scope=invalid", nil))
	require.Equal(t, http.StatusBadRequest, rec.Code)

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/announcements?scope=main&subsite_id=42", nil))
	require.Equal(t, http.StatusBadRequest, rec.Code)

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/announcements?subsite_id=0", nil))
	require.Equal(t, http.StatusBadRequest, rec.Code)

	// 6. Main-only rows skip subsite metadata lookups entirely
	announcementRepo.listItems = []announcement.Announcement{
		{ID: 1, Title: "Main Notice", Content: "Global", Status: announcement.AnnouncementStatusActive},
	}
	callsBefore := resolver.calls
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/admin/announcements?scope=main", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, callsBefore, resolver.calls)
}
