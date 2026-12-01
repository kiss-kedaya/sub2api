//go:build unit

package handler

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type spyTeamUsageLogRepo struct {
	service.UsageLogRepository
	lastFilters usagestats.UsageLogFilters
}

func (r *spyTeamUsageLogRepo) ListWithFilters(_ context.Context, params pagination.PaginationParams, filters usagestats.UsageLogFilters) ([]service.UsageLog, *pagination.PaginationResult, error) {
	r.lastFilters = filters
	return []service.UsageLog{{
		ID:        1,
		UserID:    filters.UserID,
		TeamID:    filters.TeamID,
		Model:     "claude-sonnet-4-6",
		CreatedAt: time.Now().UTC(),
	}}, &pagination.PaginationResult{Total: 1, Page: params.Page, PageSize: params.PageSize, Pages: 1}, nil
}

func TestTeamUsageAndUserUsageTeamScope(t *testing.T) {
	t.Parallel()
	gin.SetMode(gin.TestMode)

	repo := newStubHandlerTeamRepo()
	repo.users[10] = &service.TeamUserRecord{ID: 10, Email: "owner@example.com", Username: "owner", Status: service.StatusActive}
	repo.users[20] = &service.TeamUserRecord{ID: 20, Email: "member@example.com", Username: "member", Status: service.StatusActive}
	repo.users[30] = &service.TeamUserRecord{ID: 30, Email: "outsider@example.com", Username: "outsider", Status: service.StatusActive}

	now := time.Now().UTC()
	repo.teams[5] = &service.Team{
		ID: 5, Name: "Test Team", OwnerUserID: 10, Status: service.TeamStatusActive, CreatedAt: now, UpdatedAt: now,
	}
	repo.members[5] = map[int64]*service.TeamMember{
		10: {ID: 1, TeamID: 5, UserID: 10, Role: service.TeamRoleOwner, Status: service.TeamMemberStatusActive, JoinedAt: now},
		20: {ID: 2, TeamID: 5, UserID: 20, Role: service.TeamRoleMember, Status: service.TeamMemberStatusActive, JoinedAt: now},
	}

	teamSvc := service.NewTeamService(repo, nil, nil, nil)
	usageRepo := &spyTeamUsageLogRepo{}
	usageSvc := service.NewUsageService(usageRepo, nil, nil, nil)

	teamHandler := NewTeamHandler(teamSvc)
	teamHandler.SetUsageService(usageSvc)

	usageHandler := NewUsageHandler(usageSvc, nil, nil, nil)
	usageHandler.SetTeamService(teamSvc)

	setupRouter := func(callerID int64) *gin.Engine {
		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: callerID})
			c.Next()
		})
		r.GET("/api/v1/teams/:id/usage", teamHandler.GetTeamUsage)
		r.GET("/api/v1/usage", usageHandler.List)
		return r
	}

	// Owner sees all team logs (UserID=0 when unspecified).
	wOwner := httptest.NewRecorder()
	setupRouter(10).ServeHTTP(wOwner, httptest.NewRequest(http.MethodGet, "/api/v1/teams/5/usage", nil))
	require.Equal(t, http.StatusOK, wOwner.Code)
	require.NotNil(t, usageRepo.lastFilters.TeamID)
	require.Equal(t, int64(5), *usageRepo.lastFilters.TeamID)
	require.Equal(t, int64(0), usageRepo.lastFilters.UserID)

	// Member is forced to UserID=20 and rejected when requesting another user_id.
	wMemberForbidden := httptest.NewRecorder()
	setupRouter(20).ServeHTTP(wMemberForbidden, httptest.NewRequest(http.MethodGet, "/api/v1/teams/5/usage?user_id=10", nil))
	require.Equal(t, http.StatusForbidden, wMemberForbidden.Code)

	wMemberOK := httptest.NewRecorder()
	setupRouter(20).ServeHTTP(wMemberOK, httptest.NewRequest(http.MethodGet, "/api/v1/teams/5/usage", nil))
	require.Equal(t, http.StatusOK, wMemberOK.Code)
	require.NotNil(t, usageRepo.lastFilters.TeamID)
	require.Equal(t, int64(5), *usageRepo.lastFilters.TeamID)
	require.Equal(t, int64(20), usageRepo.lastFilters.UserID)

	// Outsider is rejected on both endpoints.
	wOutsider := httptest.NewRecorder()
	setupRouter(30).ServeHTTP(wOutsider, httptest.NewRequest(http.MethodGet, "/api/v1/usage?team_id=5", nil))
	require.Equal(t, http.StatusForbidden, wOutsider.Code)

	// Owner can query /api/v1/usage?team_id=5 across the team.
	wUserUsageOwner := httptest.NewRecorder()
	setupRouter(10).ServeHTTP(wUserUsageOwner, httptest.NewRequest(http.MethodGet, "/api/v1/usage?team_id=5", nil))
	require.Equal(t, http.StatusOK, wUserUsageOwner.Code)
	require.NotNil(t, usageRepo.lastFilters.TeamID)
	require.Equal(t, int64(5), *usageRepo.lastFilters.TeamID)
	require.False(t, usageRepo.lastFilters.PersonalOnly)
	require.Equal(t, int64(0), usageRepo.lastFilters.UserID)

	// Personal scope (omitted team_id) sets PersonalOnly=true with TeamID=nil.
	wPersonal := httptest.NewRecorder()
	setupRouter(10).ServeHTTP(wPersonal, httptest.NewRequest(http.MethodGet, "/api/v1/usage", nil))
	require.Equal(t, http.StatusOK, wPersonal.Code)
	require.Nil(t, usageRepo.lastFilters.TeamID)
	require.True(t, usageRepo.lastFilters.PersonalOnly)
	require.Equal(t, int64(10), usageRepo.lastFilters.UserID)

	// Cursor mode with team_id preserves owner/member/outsider authorization boundaries across pages.
	ts := time.Date(2026, 12, 1, 11, 5, 27, 0, time.UTC)
	cursorRepo := &liveCursorUsageRepoStub{
		rows: []service.UsageLog{
			{ID: 1, UserID: 10, TeamID: &repo.teams[5].ID, Model: "gpt-5", CreatedAt: ts.Add(1 * time.Second)},
			{ID: 2, UserID: 20, TeamID: &repo.teams[5].ID, Model: "gpt-5", CreatedAt: ts.Add(2 * time.Second)},
			{ID: 3, UserID: 10, TeamID: &repo.teams[5].ID, Model: "gpt-5", CreatedAt: ts.Add(3 * time.Second)},
			{ID: 4, UserID: 10, TeamID: nil, Model: "gpt-5", CreatedAt: ts.Add(4 * time.Second)},
		},
	}
	cursorUsageSvc := service.NewUsageService(cursorRepo, nil, nil, nil)
	cursorUsageH := NewUsageHandler(cursorUsageSvc, nil, nil, nil)
	cursorUsageH.SetTeamService(teamSvc)
	setupCursorRouter := func(callerID int64) *gin.Engine {
		r := gin.New()
		r.Use(func(c *gin.Context) {
			c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: callerID})
			c.Next()
		})
		r.GET("/api/v1/usage", cursorUsageH.List)
		return r
	}

	// Outsider is rejected even with cursor_mode=true.
	wOutsiderCursor := httptest.NewRecorder()
	setupCursorRouter(30).ServeHTTP(wOutsiderCursor, httptest.NewRequest(http.MethodGet, "/api/v1/usage?team_id=5&cursor_mode=true&page_size=2", nil))
	require.Equal(t, http.StatusForbidden, wOutsiderCursor.Code)

	// Team owner traverses all team members' rows (UserID=0) without personal rows leaking.
	var ownerIDs []int64
	cursor := ""
	for step := 0; step < 5; step++ {
		q := url.Values{}
		q.Set("team_id", "5")
		q.Set("cursor_mode", "true")
		q.Set("page_size", "2")
		if cursor != "" {
			q.Set("cursor", cursor)
		}
		rec := httptest.NewRecorder()
		setupCursorRouter(10).ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/v1/usage?"+q.Encode(), nil))
		require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())
		require.NotNil(t, cursorRepo.lastFilters.TeamID)
		require.Equal(t, int64(5), *cursorRepo.lastFilters.TeamID)
		require.Equal(t, int64(0), cursorRepo.lastFilters.UserID)
		require.False(t, cursorRepo.lastFilters.PersonalOnly)
		var env struct {
			Data struct {
				Items []struct {
					ID int64 `json:"id"`
				} `json:"items"`
				HasMore    bool   `json:"has_more"`
				NextCursor string `json:"next_cursor"`
			} `json:"data"`
		}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &env))
		for _, item := range env.Data.Items {
			ownerIDs = append(ownerIDs, item.ID)
		}
		if !env.Data.HasMore {
			break
		}
		cursor = env.Data.NextCursor
	}
	require.Equal(t, []int64{3, 2, 1}, ownerIDs)

	// Team member only sees their own team rows (UserID=20).
	wMemberCursor := httptest.NewRecorder()
	setupCursorRouter(20).ServeHTTP(wMemberCursor, httptest.NewRequest(http.MethodGet, "/api/v1/usage?team_id=5&cursor_mode=true&page_size=10", nil))
	require.Equal(t, http.StatusOK, wMemberCursor.Code)
	require.Equal(t, int64(20), cursorRepo.lastFilters.UserID)
	var memberEnv struct {
		Data struct {
			Items []struct {
				ID int64 `json:"id"`
			} `json:"items"`
			HasMore bool `json:"has_more"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wMemberCursor.Body.Bytes(), &memberEnv))
	require.False(t, memberEnv.Data.HasMore)
	require.Len(t, memberEnv.Data.Items, 1)
	require.Equal(t, int64(2), memberEnv.Data.Items[0].ID)
}
