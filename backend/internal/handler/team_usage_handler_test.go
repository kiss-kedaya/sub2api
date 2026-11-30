//go:build unit

package handler

import (
	"context"
	"net/http"
	"net/http/httptest"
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
}
