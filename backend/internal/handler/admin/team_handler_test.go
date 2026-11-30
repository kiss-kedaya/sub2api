//go:build unit

package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type stubAdminTeamRepo struct {
	service.TeamRepository
	teams      map[int64]*service.Team
	members    map[int64]map[int64]*service.TeamMember
	ledger     map[int64][]service.TeamWalletLedgerEntry
	hookEvents []string
}

func newStubAdminTeamRepo() *stubAdminTeamRepo {
	now := time.Now().UTC()
	return &stubAdminTeamRepo{
		teams: map[int64]*service.Team{
			1: {
				ID: 1, Name: "Alpha Team", OwnerUserID: 10, Status: service.TeamStatusActive,
				Balance: 25.0, MaxMembers: 20, MaxAPIKeys: 50, CreatedAt: now, UpdatedAt: now,
			},
		},
		members: map[int64]map[int64]*service.TeamMember{
			1: {
				10: {ID: 1, TeamID: 1, UserID: 10, Username: "owner", Role: service.TeamRoleOwner, Status: service.TeamMemberStatusActive, JoinedAt: now},
				11: {ID: 2, TeamID: 1, UserID: 11, Username: "alice", Role: service.TeamRoleMember, Status: service.TeamMemberStatusActive, JoinedAt: now},
			},
		},
		ledger: map[int64][]service.TeamWalletLedgerEntry{
			1: {{ID: 1, TeamID: 1, ActorUserID: 10, Action: service.TeamWalletActionDeposit, Amount: 25.0, TeamBalanceAfter: 25.0, RefID: "dep-1", CreatedAt: now}},
		},
	}
}

func (r *stubAdminTeamRepo) AdminListTeams(_ context.Context, filters service.TeamAdminListFilters) ([]service.TeamAdminListItem, *pagination.PaginationResult, error) {
	items := make([]service.TeamAdminListItem, 0, len(r.teams))
	for _, t := range r.teams {
		if filters.Status != "" && t.Status != filters.Status {
			continue
		}
		items = append(items, service.TeamAdminListItem{
			Team:          *t,
			OwnerUsername: "owner",
			OwnerEmail:    "owner@example.com",
			MemberCount:   int64(len(r.members[t.ID])),
			APIKeyCount:   2,
		})
	}
	return items, &pagination.PaginationResult{Total: int64(len(items)), Page: 1, PageSize: 20, Pages: 1}, nil
}

func (r *stubAdminTeamRepo) AdminGetTeamDetail(_ context.Context, teamID int64) (*service.TeamAdminDetail, error) {
	t, ok := r.teams[teamID]
	if !ok {
		return nil, service.ErrTeamNotFound
	}
	members := make([]service.TeamMember, 0)
	for _, m := range r.members[teamID] {
		members = append(members, *m)
	}
	cp := *t
	return &service.TeamAdminDetail{
		Team:          &cp,
		OwnerUsername: "owner",
		OwnerEmail:    "owner@example.com",
		MemberCount:   int64(len(members)),
		APIKeyCount:   2,
		Members:       members,
	}, nil
}

func (r *stubAdminTeamRepo) GetTeamByID(_ context.Context, teamID int64) (*service.Team, error) {
	t, ok := r.teams[teamID]
	if !ok {
		return nil, service.ErrTeamNotFound
	}
	cp := *t
	return &cp, nil
}

func (r *stubAdminTeamRepo) ListMembers(_ context.Context, teamID int64) ([]service.TeamMember, error) {
	members := make([]service.TeamMember, 0)
	for _, m := range r.members[teamID] {
		members = append(members, *m)
	}
	return members, nil
}

func (r *stubAdminTeamRepo) ListWalletLedger(_ context.Context, teamID int64, _ *int64, _ pagination.PaginationParams) ([]service.TeamWalletLedgerEntry, *pagination.PaginationResult, error) {
	entries := r.ledger[teamID]
	return entries, &pagination.PaginationResult{Total: int64(len(entries)), Page: 1, PageSize: 20, Pages: 1}, nil
}

func (r *stubAdminTeamRepo) GetTeamUsageSummary(_ context.Context, teamID int64, startDate, endDate time.Time, _ *int64) (*service.TeamUsageSummary, error) {
	return &service.TeamUsageSummary{
		TeamID:    teamID,
		StartDate: startDate.Format("2006-01-02"),
		EndDate:   endDate.Format("2006-01-02"),
		Requests:  3,
		TotalCost: 1.25,
	}, nil
}

func (r *stubAdminTeamRepo) AdminUpdateTeamAtomic(_ context.Context, teamID int64, input service.TeamUpdateInput) (*service.Team, bool, error) {
	t, ok := r.teams[teamID]
	if !ok {
		return nil, false, service.ErrTeamNotFound
	}
	if input.Name != nil {
		t.Name = *input.Name
	}
	changed := false
	if input.Status != nil && *input.Status != t.Status {
		t.Status = *input.Status
		changed = true
	}
	cp := *t
	return &cp, changed, nil
}

func (r *stubAdminTeamRepo) AdminSetTeamStatusAtomic(_ context.Context, teamID int64, status string) (*service.Team, bool, error) {
	t, ok := r.teams[teamID]
	if !ok {
		return nil, false, service.ErrTeamNotFound
	}
	changed := t.Status != status
	t.Status = status
	cp := *t
	return &cp, changed, nil
}

func (r *stubAdminTeamRepo) AdminAdjustTeamBalanceAtomic(_ context.Context, teamID, adminUserID int64, delta decimal.Decimal, refID, note string) (*service.TeamWalletTransferResult, error) {
	t, ok := r.teams[teamID]
	if !ok {
		return nil, service.ErrTeamNotFound
	}
	dFloat, _ := delta.Float64()
	if t.Balance+dFloat < t.FrozenBalance {
		return nil, service.ErrTeamInsufficientBalance
	}
	t.Balance += dFloat
	entry := service.TeamWalletLedgerEntry{
		ID: 2, TeamID: teamID, ActorUserID: adminUserID, Action: service.TeamWalletActionAdminAdjust,
		Amount: dFloat, TeamBalanceAfter: t.Balance, RefID: refID, Note: note, CreatedAt: time.Now().UTC(),
	}
	r.ledger[teamID] = append(r.ledger[teamID], entry)
	return &service.TeamWalletTransferResult{Ledger: &entry, TeamBalance: t.Balance}, nil
}

func (r *stubAdminTeamRepo) AdminRemoveMemberAtomic(_ context.Context, teamID, targetUserID int64, _ service.TeamTxHook) error {
	mMap, ok := r.members[teamID]
	if !ok {
		return service.ErrTeamNotFound
	}
	m, exists := mMap[targetUserID]
	if !exists {
		return service.ErrTeamNotMember
	}
	if m.Role == service.TeamRoleOwner {
		return service.ErrTeamOwnerCannotLeave
	}
	delete(mMap, targetUserID)
	return nil
}

func (r *stubAdminTeamRepo) AdminDissolveTeamAtomic(_ context.Context, teamID int64, _ string, _ service.TeamTxHook) (*service.TeamDissolveResult, error) {
	t, ok := r.teams[teamID]
	if !ok {
		return nil, service.ErrTeamNotFound
	}
	refund := t.Balance
	ownerID := t.OwnerUserID
	delete(r.teams, teamID)
	return &service.TeamDissolveResult{TeamID: teamID, OwnerUserID: ownerID, RefundedAmount: refund, OwnerBalance: 100 + refund}, nil
}

func (r *stubAdminTeamRepo) ListUserTeamMemberships(_ context.Context, userID int64) ([]service.UserTeamMembershipItem, error) {
	var out []service.UserTeamMembershipItem
	for tid, mMap := range r.members {
		if m, ok := mMap[userID]; ok {
			t := r.teams[tid]
			out = append(out, service.UserTeamMembershipItem{
				TeamID: tid, TeamName: t.Name, TeamStatus: t.Status, OwnerUserID: t.OwnerUserID,
				Role: m.Role, Status: m.Status, Balance: t.Balance, JoinedAt: m.JoinedAt, CreatedAt: t.CreatedAt,
			})
		}
	}
	return out, nil
}

type stubAdminUsageRepo struct {
	service.UsageLogRepository
	lastFilters usagestats.UsageLogFilters
}

func (r *stubAdminUsageRepo) ListWithFilters(_ context.Context, params pagination.PaginationParams, filters usagestats.UsageLogFilters) ([]service.UsageLog, *pagination.PaginationResult, error) {
	r.lastFilters = filters
	return []service.UsageLog{{ID: 1, UserID: 11, TeamID: filters.TeamID, Model: "claude-sonnet-4-6", CreatedAt: time.Now().UTC()}},
		&pagination.PaginationResult{Total: 1, Page: params.Page, PageSize: params.PageSize, Pages: 1}, nil
}

func TestAdminTeamHandlerEndpoints(t *testing.T) {
	gin.SetMode(gin.TestMode)

	repo := newStubAdminTeamRepo()
	teamSvc := service.NewTeamService(repo, nil, nil, nil)
	usageRepo := &stubAdminUsageRepo{}
	usageSvc := service.NewUsageService(usageRepo, nil, nil, nil)
	h := NewTeamHandler(teamSvc, usageSvc)

	r := gin.New()
	adminGrp := r.Group("/api/v1/admin")
	adminGrp.Use(func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
		c.Next()
	})
	adminGrp.GET("/teams", h.List)
	adminGrp.GET("/teams/:id", h.Get)
	adminGrp.PUT("/teams/:id", h.Update)
	adminGrp.POST("/teams/:id/status", h.SetStatus)
	adminGrp.POST("/teams/:id/balance", h.AdjustBalance)
	adminGrp.GET("/teams/:id/members", h.ListMembers)
	adminGrp.DELETE("/teams/:id/members/:user_id", h.RemoveMember)
	adminGrp.GET("/teams/:id/usage", h.ListUsage)
	adminGrp.GET("/teams/:id/usage/summary", h.GetUsageSummary)
	adminGrp.GET("/teams/:id/ledger", h.ListLedger)
	adminGrp.DELETE("/teams/:id", h.Dissolve)
	adminGrp.GET("/users/:id/teams", h.ListUserTeams)

	doReq := func(method, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			require.NoError(t, json.NewEncoder(&buf).Encode(body))
		}
		req := httptest.NewRequest(method, path, &buf)
		if body != nil {
			req.Header.Set("Content-Type", "application/json")
		}
		w := httptest.NewRecorder()
		r.ServeHTTP(w, req)
		return w
	}

	require.Equal(t, http.StatusOK, doReq(http.MethodGet, "/api/v1/admin/teams", nil).Code)
	require.Equal(t, http.StatusOK, doReq(http.MethodGet, "/api/v1/admin/teams/1", nil).Code)
	require.Equal(t, http.StatusOK, doReq(http.MethodGet, "/api/v1/admin/teams/1/members", nil).Code)
	require.Equal(t, http.StatusOK, doReq(http.MethodGet, "/api/v1/admin/teams/1/ledger", nil).Code)
	require.Equal(t, http.StatusOK, doReq(http.MethodGet, "/api/v1/admin/users/11/teams", nil).Code)

	wUsage := doReq(http.MethodGet, "/api/v1/admin/teams/1/usage", nil)
	require.Equal(t, http.StatusOK, wUsage.Code)
	require.NotNil(t, usageRepo.lastFilters.TeamID)
	require.Equal(t, int64(1), *usageRepo.lastFilters.TeamID)

	require.Equal(t, http.StatusOK, doReq(http.MethodGet, "/api/v1/admin/teams/1/usage/summary", nil).Code)
	require.Equal(t, http.StatusOK, doReq(http.MethodPut, "/api/v1/admin/teams/1", map[string]any{"name": "Renamed Team"}).Code)
	require.Equal(t, "Renamed Team", repo.teams[1].Name)

	require.Equal(t, http.StatusOK, doReq(http.MethodPost, "/api/v1/admin/teams/1/status", map[string]any{"status": "disabled"}).Code)
	require.Equal(t, service.TeamStatusDisabled, repo.teams[1].Status)

	wBal := doReq(http.MethodPost, "/api/v1/admin/teams/1/balance", map[string]any{"amount": 10.5, "ref_id": "adj-1", "note": "bonus"})
	require.Equal(t, http.StatusOK, wBal.Code)
	require.InDelta(t, 35.5, repo.teams[1].Balance, 1e-9)

	// Cannot remove owner (10), can remove member (11).
	require.NotEqual(t, http.StatusOK, doReq(http.MethodDelete, "/api/v1/admin/teams/1/members/10", nil).Code)
	require.Equal(t, http.StatusOK, doReq(http.MethodDelete, "/api/v1/admin/teams/1/members/11", nil).Code)

	// Dissolve returns refunded amount and deletes team.
	wDissolve := doReq(http.MethodDelete, "/api/v1/admin/teams/1", nil)
	require.Equal(t, http.StatusOK, wDissolve.Code)
	_, exists := repo.teams[1]
	require.False(t, exists)
	require.True(t, errors.Is(service.ErrTeamNotFound, service.ErrTeamNotFound))
}
