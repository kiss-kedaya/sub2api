//go:build unit

package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service/announcement"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type handlerTestAnnRepo struct {
	items []announcement.Announcement
}

func (*handlerTestAnnRepo) Create(context.Context, *announcement.Announcement) error { return nil }
func (r *handlerTestAnnRepo) GetByID(_ context.Context, id int64) (*announcement.Announcement, error) {
	for i := range r.items {
		if r.items[i].ID == id {
			cp := r.items[i]
			return &cp, nil
		}
	}
	return nil, announcement.ErrAnnouncementNotFound
}
func (*handlerTestAnnRepo) Update(context.Context, *announcement.Announcement) error { return nil }
func (*handlerTestAnnRepo) Delete(context.Context, int64) error                      { return nil }
func (*handlerTestAnnRepo) List(context.Context, pagination.PaginationParams, announcement.AnnouncementListFilters) ([]announcement.Announcement, *pagination.PaginationResult, error) {
	return nil, nil, nil
}
func (r *handlerTestAnnRepo) ListActive(context.Context, time.Time) ([]announcement.Announcement, error) {
	return append([]announcement.Announcement(nil), r.items...), nil
}
func (r *handlerTestAnnRepo) ListActiveForScope(_ context.Context, _ time.Time, scope announcement.AnnouncementActiveScope) ([]announcement.Announcement, error) {
	out := make([]announcement.Announcement, 0, len(r.items))
	for _, item := range r.items {
		if announcement.MatchesScope(scope, item) {
			out = append(out, item)
		}
	}
	return out, nil
}

type handlerTestAnnUserRepo struct {
	users map[int64]announcement.UserAccount
}

func (r *handlerTestAnnUserRepo) GetByID(_ context.Context, id int64) (*announcement.UserAccount, error) {
	u, ok := r.users[id]
	if !ok {
		return nil, announcement.ErrUserNotFound
	}
	return &u, nil
}
func (*handlerTestAnnUserRepo) ListWithFilters(context.Context, pagination.PaginationParams, announcement.UserListFilters) ([]announcement.UserAccount, *pagination.PaginationResult, error) {
	return nil, nil, nil
}

type handlerTestAnnSubRepo struct{}

func (*handlerTestAnnSubRepo) ListActiveByUserID(context.Context, int64) ([]announcement.ActiveSubscription, error) {
	return nil, nil
}

type handlerTestAnnReadRepo struct {
	reads map[int64]map[int64]time.Time
}

func newHandlerTestAnnReadRepo() *handlerTestAnnReadRepo {
	return &handlerTestAnnReadRepo{reads: make(map[int64]map[int64]time.Time)}
}

func (r *handlerTestAnnReadRepo) MarkRead(_ context.Context, announcementID, userID int64, readAt time.Time) error {
	if r.reads[userID] == nil {
		r.reads[userID] = make(map[int64]time.Time)
	}
	if _, ok := r.reads[userID][announcementID]; !ok {
		r.reads[userID][announcementID] = readAt
	}
	return nil
}

func (r *handlerTestAnnReadRepo) MarkReadBatch(_ context.Context, userID int64, announcementIDs []int64, readAt time.Time) error {
	for _, id := range announcementIDs {
		_ = r.MarkRead(context.Background(), id, userID, readAt)
	}
	return nil
}

func (r *handlerTestAnnReadRepo) GetReadMapByUser(_ context.Context, userID int64, announcementIDs []int64) (map[int64]time.Time, error) {
	out := make(map[int64]time.Time)
	for _, id := range announcementIDs {
		if ts, ok := r.reads[userID][id]; ok {
			out[id] = ts
		}
	}
	return out, nil
}

func (*handlerTestAnnReadRepo) GetReadMapByUsers(context.Context, int64, []int64) (map[int64]time.Time, error) {
	return map[int64]time.Time{}, nil
}

func (*handlerTestAnnReadRepo) CountByAnnouncementID(context.Context, int64) (int64, error) {
	return 0, nil
}

func newAnnouncementTestRouter(h *AnnouncementHandler, injectUserID *int64) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	if injectUserID != nil {
		r.Use(func(c *gin.Context) {
			if *injectUserID > 0 {
				c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: *injectUserID})
			}
			c.Next()
		})
	}
	// Mirror RegisterUserRoutes exactly so any Gin route conflict fails immediately.
	announcements := r.Group("/api/v1/announcements")
	{
		announcements.GET("", h.List)
		announcements.GET("/summary", h.Summary)
		announcements.GET("/popups", h.Popups)
		announcements.GET("/item/:id", h.Get)
		announcements.POST("/read-all", h.MarkAllRead)
		announcements.POST("/:id/read", h.MarkRead)
	}
	return r
}

func TestAnnouncementHandler_MarkAllRead_TenantIsolationAndOver20(t *testing.T) {
	subA := int64(55)
	items := make([]announcement.Announcement, 0, 50)
	for i := int64(1); i <= 25; i++ {
		items = append(items, announcement.Announcement{
			ID:             i,
			Status:         announcement.AnnouncementStatusActive,
			Title:          "Main announcement",
			Content:        "Main body",
			SubsiteID:      nil,
			ShowOnSubsites: true,
		})
	}
	for i := int64(101); i <= 125; i++ {
		items = append(items, announcement.Announcement{
			ID:        i,
			Status:    announcement.AnnouncementStatusActive,
			Title:     "Subsite A announcement",
			Content:   "Subsite body",
			SubsiteID: &subA,
		})
	}

	readRepo := newHandlerTestAnnReadRepo()
	svc := announcement.NewAnnouncementService(
		&handlerTestAnnRepo{items: items},
		readRepo,
		&handlerTestAnnUserRepo{
			users: map[int64]announcement.UserAccount{
				1: {ID: 1, SubsiteID: nil},
				2: {ID: 2, SubsiteID: &subA},
			},
		},
		&handlerTestAnnSubRepo{},
	)
	h := NewAnnouncementHandler(svc)

	var currentUserID int64
	router := newAnnouncementTestRouter(h, &currentUserID)

	// Unauthenticated caller -> 401
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/announcements/read-all", nil))
	require.Equal(t, http.StatusUnauthorized, rec.Code)

	decodeSummary := func(body []byte) (int, int) {
		t.Helper()
		var env struct {
			Code int `json:"code"`
			Data struct {
				Total  int `json:"total"`
				Unread int `json:"unread"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(body, &env))
		require.Equal(t, 0, env.Code)
		return env.Data.Total, env.Data.Unread
	}

	// Main-site user: 25 unread -> POST /read-all -> 0 unread, ZERO subsite rows marked.
	currentUserID = 1
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/announcements/summary", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	total, unread := decodeSummary(rec.Body.Bytes())
	require.Equal(t, 25, total)
	require.Equal(t, 25, unread)

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/announcements/read-all", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.NotContains(t, rec.Body.String(), "subsite")

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/announcements/summary", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	total, unread = decodeSummary(rec.Body.Bytes())
	require.Equal(t, 25, total)
	require.Equal(t, 0, unread)
	require.Len(t, readRepo.reads[1], 25)
	for i := int64(101); i <= 125; i++ {
		require.NotContains(t, readRepo.reads[1], i, "main user must never mark subsite announcements")
	}

	// Subsite A user: 25 unread -> POST /read-all -> 0 unread, ZERO main-site rows marked.
	currentUserID = 2
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/announcements/summary", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	total, unread = decodeSummary(rec.Body.Bytes())
	require.Equal(t, 25, total)
	require.Equal(t, 25, unread)

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/announcements/read-all", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	require.NotContains(t, rec.Body.String(), "subsite")

	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/announcements/summary", nil))
	require.Equal(t, http.StatusOK, rec.Code)
	total, unread = decodeSummary(rec.Body.Bytes())
	require.Equal(t, 25, total)
	require.Equal(t, 0, unread)
	require.Len(t, readRepo.reads[2], 25)
	for i := int64(1); i <= 25; i++ {
		require.NotContains(t, readRepo.reads[2], i, "subsite user must never mark main announcements")
	}

	// Single-item POST /:id/read continues to coexist cleanly alongside POST /read-all.
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/announcements/101/read", nil))
	require.Equal(t, http.StatusOK, rec.Code)

	// Cross-tenant POST /:id/read still fails closed with 404.
	rec = httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/api/v1/announcements/1/read", nil))
	require.Equal(t, http.StatusNotFound, rec.Code)
}
