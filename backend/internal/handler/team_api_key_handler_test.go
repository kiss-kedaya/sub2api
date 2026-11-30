//go:build unit

package handler

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type stubTeamKeyHandlerRepo struct {
	service.APIKeyRepository
	mu     sync.Mutex
	keys   map[int64]*service.APIKey
	nextID int64
}

func newStubTeamKeyHandlerRepo() *stubTeamKeyHandlerRepo {
	return &stubTeamKeyHandlerRepo{
		keys:   make(map[int64]*service.APIKey),
		nextID: 1,
	}
}

func (r *stubTeamKeyHandlerRepo) Create(_ context.Context, key *service.APIKey) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if key.ID == 0 {
		key.ID = r.nextID
		r.nextID++
	}
	cp := *key
	r.keys[cp.ID] = &cp
	return nil
}

func (r *stubTeamKeyHandlerRepo) GetByID(_ context.Context, id int64) (*service.APIKey, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	k, ok := r.keys[id]
	if !ok {
		return nil, service.ErrAPIKeyNotFound
	}
	cp := *k
	return &cp, nil
}

func (r *stubTeamKeyHandlerRepo) Update(_ context.Context, key *service.APIKey, fields service.APIKeyUpdateFields) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	cur, ok := r.keys[key.ID]
	if !ok {
		return service.ErrAPIKeyNotFound
	}
	cp := *cur
	if fields.Name {
		cp.Name = key.Name
	}
	if fields.Key {
		cp.Key = key.Key
		cp.KeyHash = key.KeyHash
		cp.KeyPrefix = key.KeyPrefix
	}
	r.keys[key.ID] = &cp
	return nil
}

func (r *stubTeamKeyHandlerRepo) Delete(_ context.Context, id int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.keys, id)
	return nil
}

func (r *stubTeamKeyHandlerRepo) DeleteWithAudit(ctx context.Context, id int64) error {
	return r.Delete(ctx, id)
}

func (r *stubTeamKeyHandlerRepo) ExistsByKey(_ context.Context, key string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, k := range r.keys {
		if k.Key == key {
			return true, nil
		}
	}
	return false, nil
}

func (r *stubTeamKeyHandlerRepo) ReplaceGroupRoutes(_ context.Context, id int64, groupIDs []int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if k, ok := r.keys[id]; ok {
		k.RouteGroupIDs = append([]int64(nil), groupIDs...)
	}
	return nil
}

func (r *stubTeamKeyHandlerRepo) ListByTeamID(_ context.Context, teamID int64, onlyUserID *int64, params pagination.PaginationParams, _ service.APIKeyListFilters) ([]service.APIKey, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []service.APIKey
	for _, k := range r.keys {
		if k.TeamID != nil && *k.TeamID == teamID {
			if onlyUserID != nil && k.UserID != *onlyUserID {
				continue
			}
			out = append(out, *k)
		}
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: params.Page, PageSize: params.PageSize}, nil
}

func (r *stubTeamKeyHandlerRepo) CountActiveByTeamID(_ context.Context, teamID int64) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var cnt int64
	for _, k := range r.keys {
		if k.TeamID != nil && *k.TeamID == teamID && k.Status != service.StatusAPIKeyDisabled {
			cnt++
		}
	}
	return cnt, nil
}

func (r *stubTeamKeyHandlerRepo) DisableTeamKeysByTeamID(_ context.Context, _ int64) error {
	return nil
}
func (r *stubTeamKeyHandlerRepo) DisableTeamKeysByTeamAndUserID(_ context.Context, _, _ int64) error {
	return nil
}
func (r *stubTeamKeyHandlerRepo) DisableTeamKeysByTeamIDTx(_ context.Context, _ *sql.Tx, _ int64) error {
	return nil
}
func (r *stubTeamKeyHandlerRepo) DisableTeamKeysByTeamAndUserIDTx(_ context.Context, _ *sql.Tx, _, _ int64) error {
	return nil
}
func (r *stubTeamKeyHandlerRepo) ListKeyHashesByTeamID(_ context.Context, _ int64) ([]string, error) {
	return nil, nil
}
func (r *stubTeamKeyHandlerRepo) ListKeyHashesByTeamAndUserID(_ context.Context, _, _ int64) ([]string, error) {
	return nil, nil
}

type stubTeamKeyUserRepo struct {
	service.UserRepository
	users map[int64]*service.User
}

func (r *stubTeamKeyUserRepo) GetByID(_ context.Context, id int64) (*service.User, error) {
	u, ok := r.users[id]
	if !ok {
		return nil, service.ErrUserNotFound
	}
	cp := *u
	return &cp, nil
}

type stubTeamKeyGroupRepo struct {
	service.GroupRepository
	groups map[int64]*service.Group
}

func (r *stubTeamKeyGroupRepo) GetByID(_ context.Context, id int64) (*service.Group, error) {
	g, ok := r.groups[id]
	if !ok {
		return nil, service.ErrGroupNotFound
	}
	cp := *g
	return &cp, nil
}

func TestTeamAPIKeyHandler_CRUDAndPersonalKeyGuard(t *testing.T) {
	gin.SetMode(gin.TestMode)

	teamRepo := newStubHandlerTeamRepo()
	teamRepo.users[1] = &service.TeamUserRecord{ID: 1, Email: "owner@example.test", Username: "owner", Status: service.StatusActive}
	teamRepo.users[2] = &service.TeamUserRecord{ID: 2, Email: "mem@example.test", Username: "mem", Status: service.StatusActive}

	team, _, err := teamRepo.CreateTeamAtomic(context.Background(), service.TeamCreateInput{
		OwnerUserID:            1,
		Name:                   "Platform Team",
		MaxMembers:             10,
		MaxAPIKeys:             5,
		AllowMemberKeyCreation: true,
	})
	require.NoError(t, err)
	team.Balance = 123.45
	team.FrozenBalance = 6.50
	teamRepo.members[team.ID][2] = &service.TeamMember{
		ID: 202, TeamID: team.ID, UserID: 2, Role: service.TeamRoleMember, Status: service.TeamMemberStatusActive,
	}

	keyRepo := newStubTeamKeyHandlerRepo()
	userRepo := &stubTeamKeyUserRepo{users: map[int64]*service.User{
		1: {ID: 1, Status: service.StatusActive, Role: service.RoleUser},
		2: {ID: 2, Status: service.StatusActive, Role: service.RoleUser},
	}}
	groupRepo := &stubTeamKeyGroupRepo{groups: map[int64]*service.Group{
		10: {ID: 10, Name: "std", Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard},
	}}

	apiKeySvc := service.NewAPIKeyService(keyRepo, userRepo, groupRepo, nil, nil, nil, &config.Config{})
	apiKeySvc.SetTeamDependencies(teamRepo, nil)
	teamKeyHandler := NewTeamAPIKeyHandler(apiKeySvc, nil)
	personalHandler := NewAPIKeyHandler(apiKeySvc, nil)

	doReq := func(userID int64, authMethod string, h gin.HandlerFunc, method, path string, params gin.Params, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			require.NoError(t, json.NewEncoder(&buf).Encode(body))
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = httptest.NewRequest(method, path, &buf)
		c.Request.Header.Set("Content-Type", "application/json")
		c.Params = params
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: userID})
		if authMethod != "" {
			c.Set("auth_method", authMethod)
		}
		h(c)
		return w
	}

	// 1. Personal API key auth_method cannot access team key endpoints.
	wForbidden := doReq(1, service.AuditAuthMethodUserAPIKey, teamKeyHandler.List, http.MethodGet, "/api/v1/teams/1/api-keys",
		gin.Params{{Key: "id", Value: "1"}}, nil)
	require.Equal(t, http.StatusForbidden, wForbidden.Code)

	// 2. Owner creates team key -> 200 with plaintext key and team_id.
	gid := int64(10)
	wCreate := doReq(1, service.AuditAuthMethodJWT, teamKeyHandler.Create, http.MethodPost, "/api/v1/teams/1/api-keys",
		gin.Params{{Key: "id", Value: "1"}}, map[string]any{"name": "ci-bot", "group_id": gid})
	require.Equal(t, http.StatusOK, wCreate.Code)
	var createResp struct {
		Data struct {
			ID     int64  `json:"id"`
			TeamID *int64 `json:"team_id"`
			Key    string `json:"key"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(wCreate.Body.Bytes(), &createResp))
	require.NotNil(t, createResp.Data.TeamID)
	require.Equal(t, team.ID, *createResp.Data.TeamID)
	require.NotEmpty(t, createResp.Data.Key)

	// 3. Personal /api/v1/keys* handler refuses team key on GetByID, Update, Delete (404).
	keyIDStr := "1"
	wPersonalGet := doReq(1, service.AuditAuthMethodJWT, personalHandler.GetByID, http.MethodGet, "/api/v1/keys/1",
		gin.Params{{Key: "id", Value: keyIDStr}}, nil)
	require.Equal(t, http.StatusNotFound, wPersonalGet.Code)

	wPersonalUpd := doReq(1, service.AuditAuthMethodJWT, personalHandler.Update, http.MethodPut, "/api/v1/keys/1",
		gin.Params{{Key: "id", Value: keyIDStr}}, map[string]any{"name": "hijack"})
	require.Equal(t, http.StatusNotFound, wPersonalUpd.Code)

	wPersonalDel := doReq(1, service.AuditAuthMethodJWT, personalHandler.Delete, http.MethodDelete, "/api/v1/keys/1",
		gin.Params{{Key: "id", Value: keyIDStr}}, nil)
	require.Equal(t, http.StatusNotFound, wPersonalDel.Code)

	// 4. Member cannot update owner's team key, owner can rotate it.
	wMemUpd := doReq(2, service.AuditAuthMethodJWT, teamKeyHandler.Update, http.MethodPut, "/api/v1/teams/1/api-keys/1",
		gin.Params{{Key: "id", Value: "1"}, {Key: "key_id", Value: "1"}}, map[string]any{"name": "nope"})
	require.Equal(t, http.StatusForbidden, wMemUpd.Code)

	wRotate := doReq(1, service.AuditAuthMethodJWT, teamKeyHandler.Update, http.MethodPut, "/api/v1/teams/1/api-keys/1",
		gin.Params{{Key: "id", Value: "1"}, {Key: "key_id", Value: "1"}}, map[string]any{"regenerate_key": true})
	require.Equal(t, http.StatusOK, wRotate.Code)

	// 5. Delete team key succeeds for owner.
	wDel := doReq(1, service.AuditAuthMethodJWT, teamKeyHandler.Delete, http.MethodDelete, "/api/v1/teams/1/api-keys/1",
		gin.Params{{Key: "id", Value: "1"}, {Key: "key_id", Value: "1"}}, nil)
	require.Equal(t, http.StatusOK, wDel.Code)
}

type teamAccountStubRepo struct {
	*stubHandlerTeamRepo
	usageSummary map[int64]*service.TeamUsageSummary
}

func (r *teamAccountStubRepo) GetTeamUsageSummary(_ context.Context, teamID int64, _, _ time.Time, _ *int64) (*service.TeamUsageSummary, error) {
	if s, ok := r.usageSummary[teamID]; ok {
		cp := *s
		return &cp, nil
	}
	return &service.TeamUsageSummary{}, nil
}

func TestGatewayKeyAccount_TeamKeyReturnsTeamWalletEmptySubsAndTeamDailyUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)

	teamRepo := &teamAccountStubRepo{
		stubHandlerTeamRepo: newStubHandlerTeamRepo(),
		usageSummary:        make(map[int64]*service.TeamUsageSummary),
	}
	teamRepo.users[1] = &service.TeamUserRecord{ID: 1, Email: "owner@example.test", Username: "owner", Status: service.StatusActive}
	team, _, err := teamRepo.CreateTeamAtomic(context.Background(), service.TeamCreateInput{
		OwnerUserID: 1, Name: "Billing Team", MaxMembers: 10, MaxAPIKeys: 10,
	})
	require.NoError(t, err)
	team.Balance = 88.88
	team.FrozenBalance = 3.21

	teamRepo.usageSummary[team.ID] = &service.TeamUsageSummary{
		Requests:     10,
		InputTokens:  500,
		OutputTokens: 200,
		TotalCost:    4.50,
		ActualCost:   4.00,
	}

	apiKeySvc := service.NewAPIKeyService(newStubTeamKeyHandlerRepo(), nil, nil, nil, nil, nil, &config.Config{})
	apiKeySvc.SetTeamDependencies(teamRepo, nil)
	h := &GatewayHandler{apiKeyService: apiKeySvc}

	teamID := team.ID
	teamAPIKey := &service.APIKey{
		ID:     50,
		UserID: 1,
		TeamID: &teamID,
		Status: service.StatusActive,
		// Creator has completely different personal balance that MUST NOT be returned.
		User: &service.User{ID: 1, Status: service.StatusActive, Balance: 9999.99, FrozenBalance: 555.55},
	}

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/v1/sub2api/account?timezone=UTC", nil)
	c.Set(string(middleware2.ContextKeyAPIKey), teamAPIKey)

	h.KeyAccount(c)
	require.Equal(t, http.StatusOK, w.Code)

	var resp keyAccountResponse
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.NotNil(t, resp.Balance)
	require.InDelta(t, 88.88, resp.Balance.Wallet, 1e-9)
	require.InDelta(t, 3.21, resp.Balance.Frozen, 1e-9)
	require.NotNil(t, resp.Subscriptions)
	require.Empty(t, *resp.Subscriptions)
	require.NotNil(t, resp.Today)
	require.Equal(t, int64(10), resp.Today.Requests)
	require.Equal(t, int64(700), resp.Today.TotalTokens)
	require.InDelta(t, 4.0, resp.Today.ActualCost, 1e-9)
	require.Empty(t, resp.Partial)
}
