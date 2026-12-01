//go:build unit

package admin

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type adminR2SubsiteRepo struct {
	service.SubsiteRepository
	subsites  map[int64]*service.Subsite
	auditLogs []service.SubsiteAuditLog
}

func (r *adminR2SubsiteRepo) GetSubsiteByID(_ context.Context, id int64) (*service.Subsite, error) {
	if r.subsites != nil {
		if sub, ok := r.subsites[id]; ok {
			cp := *sub
			return &cp, nil
		}
	}
	return nil, service.ErrSubsiteNotFound
}

func (r *adminR2SubsiteRepo) CreateAuditLog(_ context.Context, entry *service.SubsiteAuditLog) error {
	r.auditLogs = append(r.auditLogs, *entry)
	return nil
}

type adminR2GroupRepo struct {
	service.GroupRepository
	mu     sync.Mutex
	groups map[int64]*service.Group
}

func (r *adminR2GroupRepo) GetByID(_ context.Context, id int64) (*service.Group, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if g, ok := r.groups[id]; ok {
		cp := *g
		return &cp, nil
	}
	return nil, service.ErrGroupNotFound
}

func (r *adminR2GroupRepo) Update(_ context.Context, g *service.Group) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *g
	r.groups[g.ID] = &cp
	return nil
}

func (r *adminR2GroupRepo) ListBySubsiteID(_ context.Context, subsiteID int64, params pagination.PaginationParams, _, _, _ string) ([]service.Group, *pagination.PaginationResult, error) {
	return r.ListAllSelfOperated(context.Background(), &subsiteID, params, "", "", "")
}

func (r *adminR2GroupRepo) GetByIDForSubsite(_ context.Context, id, subsiteID int64) (*service.Group, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if g, ok := r.groups[id]; ok && g.SubsiteID != nil && *g.SubsiteID == subsiteID {
		cp := *g
		return &cp, nil
	}
	return nil, service.ErrGroupNotFound
}

func (r *adminR2GroupRepo) ListSelfOperatedActiveBySubsite(_ context.Context, subsiteID int64) ([]service.Group, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]service.Group, 0)
	for _, g := range r.groups {
		if g.SubsiteID != nil && *g.SubsiteID == subsiteID && g.Status == service.StatusActive {
			out = append(out, *g)
		}
	}
	return out, nil
}

func (r *adminR2GroupRepo) ListAllSelfOperated(_ context.Context, subsiteID *int64, params pagination.PaginationParams, _, _, _ string) ([]service.Group, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]service.Group, 0)
	for _, g := range r.groups {
		if g.SubsiteID != nil && (subsiteID == nil || *g.SubsiteID == *subsiteID) {
			out = append(out, *g)
		}
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: params.Page, PageSize: params.Limit()}, nil
}

type adminR2AccountRepo struct {
	service.AccountRepository
	mu       sync.Mutex
	accounts map[int64]*service.Account
}

func (r *adminR2AccountRepo) GetByID(_ context.Context, id int64) (*service.Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a, ok := r.accounts[id]; ok {
		cp := *a
		return &cp, nil
	}
	return nil, service.ErrAccountNotFound
}

func (r *adminR2AccountRepo) Update(_ context.Context, a *service.Account) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *a
	r.accounts[a.ID] = &cp
	return nil
}

func (r *adminR2AccountRepo) ListBySubsiteID(_ context.Context, subsiteID int64, params pagination.PaginationParams, _, _, _, _ string) ([]service.Account, *pagination.PaginationResult, error) {
	return r.ListAllSelfOperated(context.Background(), &subsiteID, params, "", "", "", "")
}

func (r *adminR2AccountRepo) GetByIDForSubsite(_ context.Context, id, subsiteID int64) (*service.Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a, ok := r.accounts[id]; ok && a.SubsiteID != nil && *a.SubsiteID == subsiteID {
		cp := *a
		return &cp, nil
	}
	return nil, service.ErrAccountNotFound
}

func (r *adminR2AccountRepo) ListAllSelfOperated(_ context.Context, subsiteID *int64, params pagination.PaginationParams, _, _, _, _ string) ([]service.Account, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]service.Account, 0)
	for _, a := range r.accounts {
		if a.SubsiteID != nil && (subsiteID == nil || *a.SubsiteID == *subsiteID) {
			out = append(out, *a)
		}
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: params.Page, PageSize: params.Limit()}, nil
}

func TestAdminSubsiteHandler_SelfOperatedSupervision(t *testing.T) {
	gin.SetMode(gin.TestMode)
	subID := int64(10)
	mode := service.SubsiteFundingModeBalanceOnly
	secretVal := "test-key-must-not-leak-supervision-secret"

	subRepo := &adminR2SubsiteRepo{
		subsites: map[int64]*service.Subsite{
			10: {ID: 10, SiteName: "Partner Ten"},
		},
	}
	grpRepo := &adminR2GroupRepo{groups: map[int64]*service.Group{
		1: {ID: 1, Name: "main-grp", Platform: service.PlatformOpenAI, Status: service.StatusActive},
		2: {ID: 2, Name: "sub10-grp", Platform: service.PlatformOpenAI, Status: service.StatusActive, SubsiteID: &subID, SelfOperatedFundingMode: &mode},
	}}
	accRepo := &adminR2AccountRepo{accounts: map[int64]*service.Account{
		5: {ID: 5, Name: "sub10-acc", Platform: service.PlatformOpenAI, Type: service.AccountTypeAPIKey, Status: service.StatusActive, Schedulable: true, SubsiteID: &subID, Credentials: map[string]any{"api_key": secretVal}},
	}}

	subSvc := service.NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	consoleSvc.SetSelfOperatedDeps(accRepo, grpRepo, nil)
	h := NewSubsiteHandler(consoleSvc)

	r := gin.New()
	r.GET("/self-operated/groups", h.ListSelfOperatedGroups)
	r.PATCH("/self-operated/groups/:id/status", h.UpdateSelfOperatedGroupStatus)
	r.GET("/self-operated/accounts", h.ListSelfOperatedAccounts)
	r.PATCH("/self-operated/accounts/:id/status", h.UpdateSelfOperatedAccountStatus)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/self-operated/groups", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), "sub10-grp")
	require.Contains(t, w.Body.String(), `"subsite_name":"Partner Ten"`)
	require.NotContains(t, w.Body.String(), "main-grp")

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPatch, "/self-operated/groups/2/status", bytes.NewBufferString(`{"status":"disabled","reason":"policy"}`)))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"status":"disabled"`)
	require.Contains(t, w.Body.String(), `"subsite_name":"Partner Ten"`)

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/self-operated/accounts", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), "sub10-acc")
	require.Contains(t, w.Body.String(), `"subsite_name":"Partner Ten"`)
	require.NotContains(t, w.Body.String(), secretVal, "super-admin listing must mask account credentials")

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPatch, "/self-operated/accounts/5/status", bytes.NewBufferString(`{"status":"disabled","schedulable":false,"reason":"audit"}`)))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"status":"disabled"`)
	require.Contains(t, w.Body.String(), `"subsite_name":"Partner Ten"`)
}
