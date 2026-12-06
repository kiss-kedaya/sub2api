//go:build unit

package handler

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
	"github.com/Wei-Shaw/sub2api/internal/pkg/adminroutepolicy"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type r1r2HandlerSubsiteRepo struct {
	service.SubsiteRepository
	mu        sync.Mutex
	subsites  map[int64]*service.Subsite
	wallets   map[int64]*service.SubsiteWallet
	userRates map[int64]map[int64]service.SubsiteUserInviteRate
	subUsers  map[int64][]service.SubsiteUserSummary
	auditLogs []service.SubsiteAuditLog
}

func newR1R2HandlerSubsiteRepo() *r1r2HandlerSubsiteRepo {
	return &r1r2HandlerSubsiteRepo{
		subsites:  make(map[int64]*service.Subsite),
		wallets:   make(map[int64]*service.SubsiteWallet),
		userRates: make(map[int64]map[int64]service.SubsiteUserInviteRate),
		subUsers:  make(map[int64][]service.SubsiteUserSummary),
	}
}

func (r *r1r2HandlerSubsiteRepo) GetSubsiteByID(_ context.Context, id int64) (*service.Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.subsites[id]; ok {
		cp := *s
		return &cp, nil
	}
	return nil, service.ErrSubsiteNotFound
}

func (r *r1r2HandlerSubsiteRepo) GetSubsiteByOwnerUserID(_ context.Context, ownerID int64) (*service.Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.subsites {
		if s.OwnerUserID == ownerID {
			cp := *s
			return &cp, nil
		}
	}
	return nil, service.ErrSubsiteNotFound
}

func (r *r1r2HandlerSubsiteRepo) EnsureWallet(_ context.Context, subsiteID int64) (*service.SubsiteWallet, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if w, ok := r.wallets[subsiteID]; ok {
		cp := *w
		return &cp, nil
	}
	return &service.SubsiteWallet{SubsiteID: subsiteID}, nil
}

func (r *r1r2HandlerSubsiteRepo) UpdateSubsiteInviteRebateConfig(_ context.Context, subsiteID int64, input service.SubsiteInviteRebateConfigUpdateInput) (*service.Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s := r.subsites[subsiteID]
	if input.InviteRebateEnabled != nil {
		v := *input.InviteRebateEnabled
		s.InviteRebateEnabled = &v
	}
	if input.ClearInviteRatePercent {
		s.InviteRebateRatePercent = nil
	} else if input.InviteRebateRatePercent != nil {
		v := *input.InviteRebateRatePercent
		s.InviteRebateRatePercent = &v
	}
	cp := *s
	return &cp, nil
}

func (r *r1r2HandlerSubsiteRepo) UpsertSubsiteUserInviteRate(_ context.Context, rate *service.SubsiteUserInviteRate) (*service.SubsiteUserInviteRate, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.userRates[rate.SubsiteID] == nil {
		r.userRates[rate.SubsiteID] = make(map[int64]service.SubsiteUserInviteRate)
	}
	cp := *rate
	cp.CreatedAt = time.Now().UTC()
	cp.UpdatedAt = cp.CreatedAt
	r.userRates[rate.SubsiteID][rate.UserID] = cp
	return &cp, nil
}

func (r *r1r2HandlerSubsiteRepo) GetSubsiteUserInviteRate(_ context.Context, subsiteID, userID int64) (*service.SubsiteUserInviteRate, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if m, ok := r.userRates[subsiteID]; ok {
		if v, exists := m[userID]; exists {
			cp := v
			return &cp, nil
		}
	}
	return nil, nil
}

func (r *r1r2HandlerSubsiteRepo) ListSubsiteUserInviteRates(_ context.Context, subsiteID int64, params pagination.PaginationParams) ([]service.SubsiteUserInviteRate, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]service.SubsiteUserInviteRate, 0)
	for _, v := range r.userRates[subsiteID] {
		out = append(out, v)
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: params.Page, PageSize: params.Limit()}, nil
}

func (r *r1r2HandlerSubsiteRepo) DeleteSubsiteUserInviteRate(_ context.Context, subsiteID, userID int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if m, ok := r.userRates[subsiteID]; ok {
		delete(m, userID)
	}
	return nil
}

func (r *r1r2HandlerSubsiteRepo) ListSubsiteUsers(_ context.Context, subsiteID int64, filter service.SubsiteUserFilter) ([]service.SubsiteUserSummary, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	items := append([]service.SubsiteUserSummary(nil), r.subUsers[subsiteID]...)
	return items, &pagination.PaginationResult{Total: int64(len(items)), Page: filter.Page, PageSize: filter.Limit()}, nil
}

func (r *r1r2HandlerSubsiteRepo) GetSubsiteUserByID(_ context.Context, subsiteID, userID int64) (*service.SubsiteUserSummary, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, u := range r.subUsers[subsiteID] {
		if u.ID == userID {
			cp := u
			return &cp, nil
		}
	}
	return nil, service.ErrSubsiteUserNotMember
}

func (r *r1r2HandlerSubsiteRepo) CreateAuditLog(_ context.Context, entry *service.SubsiteAuditLog) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.auditLogs = append(r.auditLogs, *entry)
	return nil
}

type r1r2HandlerAccountRepo struct {
	service.AccountRepository
	mu       sync.Mutex
	accounts map[int64]*service.Account
	nextID   int64
}

func (r *r1r2HandlerAccountRepo) Create(_ context.Context, acc *service.Account) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextID++
	acc.ID = r.nextID
	cp := *acc
	r.accounts[acc.ID] = &cp
	return nil
}

func (r *r1r2HandlerAccountRepo) GetByID(_ context.Context, id int64) (*service.Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a, ok := r.accounts[id]; ok {
		cp := *a
		return &cp, nil
	}
	return nil, service.ErrAccountNotFound
}

func (r *r1r2HandlerAccountRepo) GetByIDs(_ context.Context, ids []int64) ([]*service.Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]*service.Account, 0, len(ids))
	for _, id := range ids {
		if a, ok := r.accounts[id]; ok && a != nil {
			cp := *a
			out = append(out, &cp)
		}
	}
	return out, nil
}

func (r *r1r2HandlerAccountRepo) Update(_ context.Context, acc *service.Account) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *acc
	r.accounts[acc.ID] = &cp
	return nil
}

func (r *r1r2HandlerAccountRepo) Delete(_ context.Context, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.accounts, id)
	return nil
}

func (r *r1r2HandlerAccountRepo) BindGroups(_ context.Context, _ int64, _ []int64) error {
	return nil
}

func (r *r1r2HandlerAccountRepo) ListBySubsiteID(_ context.Context, subsiteID int64, params pagination.PaginationParams, _, _, _, _ string) ([]service.Account, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]service.Account, 0)
	for _, a := range r.accounts {
		if a.SubsiteID != nil && *a.SubsiteID == subsiteID {
			out = append(out, *a)
		}
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: params.Page, PageSize: params.Limit()}, nil
}

func (r *r1r2HandlerAccountRepo) GetByIDForSubsite(_ context.Context, id, subsiteID int64) (*service.Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if a, ok := r.accounts[id]; ok && a.SubsiteID != nil && *a.SubsiteID == subsiteID {
		cp := *a
		return &cp, nil
	}
	return nil, service.ErrAccountNotFound
}

func (r *r1r2HandlerAccountRepo) FindByExtraField(_ context.Context, key string, value any) ([]service.Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]service.Account, 0)
	for _, a := range r.accounts {
		if a != nil && a.Extra != nil && a.Extra[key] == value {
			out = append(out, *a)
		}
	}
	return out, nil
}

type r1r2HandlerGroupRepo struct {
	service.GroupRepository
	mu     sync.Mutex
	groups map[int64]*service.Group
	nextID int64
}

func (r *r1r2HandlerGroupRepo) Create(_ context.Context, g *service.Group) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, existing := range r.groups {
		if existing.Name == g.Name {
			return service.ErrGroupExists
		}
		if g.DuplicateOperationID != "" && existing.DuplicateOperationID == g.DuplicateOperationID {
			return service.ErrGroupExists
		}
	}
	r.nextID++
	g.ID = r.nextID
	cp := *g
	r.groups[g.ID] = &cp
	return nil
}

func (r *r1r2HandlerGroupRepo) FindByDuplicateOperationID(_ context.Context, operationID string) (*service.Group, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if operationID == "" {
		return nil, nil
	}
	for _, g := range r.groups {
		if g.DuplicateOperationID == operationID {
			cp := *g
			return &cp, nil
		}
	}
	return nil, nil
}

func (r *r1r2HandlerGroupRepo) GetByID(_ context.Context, id int64) (*service.Group, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if g, ok := r.groups[id]; ok {
		cp := *g
		return &cp, nil
	}
	return nil, service.ErrGroupNotFound
}

func (r *r1r2HandlerGroupRepo) Update(_ context.Context, g *service.Group) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cp := *g
	r.groups[g.ID] = &cp
	return nil
}

func (r *r1r2HandlerGroupRepo) Delete(_ context.Context, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.groups, id)
	return nil
}

func (r *r1r2HandlerGroupRepo) DeleteAccountGroupsByGroupID(_ context.Context, _ int64) (int64, error) {
	return 0, nil
}

func (r *r1r2HandlerGroupRepo) BindAccountsToGroup(_ context.Context, _ int64, _ []int64) error {
	return nil
}

func (r *r1r2HandlerGroupRepo) ListBySubsiteID(_ context.Context, subsiteID int64, params pagination.PaginationParams, _, _, _ string) ([]service.Group, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]service.Group, 0)
	for _, g := range r.groups {
		if g.SubsiteID != nil && *g.SubsiteID == subsiteID {
			out = append(out, *g)
		}
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: params.Page, PageSize: params.Limit()}, nil
}

func (r *r1r2HandlerGroupRepo) GetByIDForSubsite(_ context.Context, id, subsiteID int64) (*service.Group, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if g, ok := r.groups[id]; ok && g.SubsiteID != nil && *g.SubsiteID == subsiteID {
		cp := *g
		return &cp, nil
	}
	return nil, service.ErrGroupNotFound
}

type r1r2HandlerUserRepo struct {
	service.UserRepository
	users map[int64]*service.User
}

func (r *r1r2HandlerUserRepo) GetByID(_ context.Context, id int64) (*service.User, error) {
	if u, ok := r.users[id]; ok {
		cp := *u
		return &cp, nil
	}
	return nil, service.ErrUserNotFound
}

type r1r2HandlerSettingRepo struct {
	service.SettingRepository
	vals map[string]string
}

func (r *r1r2HandlerSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	if v, ok := r.vals[key]; ok {
		return v, nil
	}
	return "", service.ErrSettingNotFound
}

func TestSubsiteAdminHandler_R1AffiliateAndR2SelfOperatedEndpoints(t *testing.T) {
	gin.SetMode(gin.TestMode)
	subID := int64(10)
	subRepo := newR1R2HandlerSubsiteRepo()
	enabled := true
	subRepo.subsites[subID] = &service.Subsite{
		ID:                  subID,
		OwnerUserID:         1,
		Status:              service.SubsiteStatusActive,
		InviteRebateEnabled: &enabled,
	}
	subRepo.wallets[subID] = &service.SubsiteWallet{SubsiteID: subID, AvailableCommission: 40}
	subRepo.subUsers[subID] = []service.SubsiteUserSummary{
		{ID: 101, Email: "u101@test.com", Username: "u101", Status: service.StatusActive},
	}

	userRepo := &r1r2HandlerUserRepo{users: map[int64]*service.User{
		1:   {ID: 1, Role: service.RoleUser, Balance: 80},
		101: {ID: 101, Role: service.RoleUser, Email: "u101@test.com", Username: "u101", SubsiteID: &subID},
	}}
	settingSvc := service.NewSettingService(&r1r2HandlerSettingRepo{vals: map[string]string{
		service.SettingKeyAffiliateRebateRate: "3",
	}}, &config.Config{})
	accRepo := &r1r2HandlerAccountRepo{accounts: make(map[int64]*service.Account)}
	grpRepo := &r1r2HandlerGroupRepo{groups: make(map[int64]*service.Group)}

	subSvc := service.NewSubsiteService(subRepo, nil, nil, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, nil, nil, nil, nil, settingSvc)
	consoleSvc.SetSelfOperatedDeps(accRepo, grpRepo, nil)
	h := NewSubsiteAdminHandler(consoleSvc)

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: 1})
		c.Set(middleware2.ContextKeySubsiteOwnerSubsite, subRepo.subsites[subID])
		c.Next()
	})
	r.GET("/affiliate-config", h.GetAffiliateConfig)
	r.PUT("/affiliate-config", h.UpdateAffiliateConfig)
	r.GET("/affiliate-user-rates", h.ListAffiliateUserRates)
	r.PUT("/users/:id/affiliate-rate", h.SetUserAffiliateRate)
	r.DELETE("/users/:id/affiliate-rate", h.DeleteUserAffiliateRate)
	r.POST("/self-operated/accounts", h.CreateSelfOperatedAccount)
	r.GET("/self-operated/accounts", h.ListSelfOperatedAccounts)
	r.PATCH("/self-operated/accounts/:id/status", h.ToggleSelfOperatedAccountStatus)
	r.POST("/self-operated/groups", h.CreateSelfOperatedGroup)
	r.PATCH("/self-operated/groups/:id/funding-mode", h.SwitchSelfOperatedGroupFundingMode)
	r.PUT("/self-operated/groups/:id/accounts", h.BindSelfOperatedGroupAccounts)

	// 1. PUT affiliate-config (rate 12.5) + GET
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/affiliate-config", bytes.NewBufferString(`{"enabled":true,"rate_percent":12.5}`))
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/affiliate-config", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var cfgResp struct {
		Data service.SubsiteOwnerAffiliateConfig `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &cfgResp))
	require.NotNil(t, cfgResp.Data.RatePercent)
	require.InDelta(t, 12.5, *cfgResp.Data.RatePercent, 1e-9)
	require.InDelta(t, 40.0, cfgResp.Data.AvailableCommission, 1e-9)

	// 2. PUT & GET & DELETE user affiliate-rate
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/users/101/affiliate-rate", bytes.NewBufferString(`{"rate_percent":20}`)))
	require.Equal(t, http.StatusOK, w.Code)

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/affiliate-user-rates", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"rate_percent":20`)

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/users/101/affiliate-rate", nil))
	require.Equal(t, http.StatusOK, w.Code)

	// 3. Create self-operated account -> secret masked in response!
	secretVal := "test-key-must-not-leak-secret-123"
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/self-operated/accounts", bytes.NewBufferString(`{
		"name":"Sub10 OpenAI",
		"platform":"openai",
		"type":"apikey",
		"credentials":{"api_key":"`+secretVal+`"}
	}`)))
	require.Equal(t, http.StatusOK, w.Code)
	require.NotContains(t, w.Body.String(), secretVal, "decrypted API key must never leak in HTTP response")

	// 4. Create self-operated group, switch funding mode, bind account
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/self-operated/groups", bytes.NewBufferString(`{
		"name":"Sub10 Group",
		"platform":"openai",
		"rate_multiplier":1.2,
		"funding_mode":"bonus_only"
	}`)))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"is_self_operated":true`)

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPatch, "/self-operated/groups/1/funding-mode", bytes.NewBufferString(`{"funding_mode":"balance_only"}`)))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"self_operated_funding_mode":"balance_only"`)

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/self-operated/groups/1/accounts", bytes.NewBufferString(`{"account_ids":[1]}`)))
	require.Equal(t, http.StatusOK, w.Code)
}

func TestAdminRoutePolicy_SelfOperatedSupervisionRoutes(t *testing.T) {
	c, ok := adminroutepolicy.Resolve(http.MethodGet, "/api/v1/admin/subsites/self-operated/groups")
	require.True(t, ok)
	require.Equal(t, adminroutepolicy.ClassSecretFree, c.Class)

	c, ok = adminroutepolicy.Resolve(http.MethodPatch, "/api/v1/admin/subsites/self-operated/groups/:id/status")
	require.True(t, ok)
	require.Equal(t, adminroutepolicy.ClassStepUpRequired, c.Class)

	c, ok = adminroutepolicy.Resolve(http.MethodPatch, "/api/v1/admin/subsites/self-operated/accounts/:id/status")
	require.True(t, ok)
	require.Equal(t, adminroutepolicy.ClassStepUpRequired, c.Class)
}
