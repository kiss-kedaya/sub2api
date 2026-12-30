//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type keyLifecycleAPIKeyRepoStub struct {
	service.APIKeyRepository
	keys map[int64]*service.APIKey
}

func (r *keyLifecycleAPIKeyRepoStub) GetByID(_ context.Context, id int64) (*service.APIKey, error) {
	k, ok := r.keys[id]
	if !ok {
		return nil, service.ErrAPIKeyNotFound
	}
	cp := *k
	return &cp, nil
}

func (r *keyLifecycleAPIKeyRepoStub) Update(_ context.Context, key *service.APIKey, _ service.APIKeyUpdateFields) error {
	cp := *key
	r.keys[key.ID] = &cp
	return nil
}

func (r *keyLifecycleAPIKeyRepoStub) ListByUserID(_ context.Context, userID int64, _ pagination.PaginationParams, _ service.APIKeyListFilters) ([]service.APIKey, *pagination.PaginationResult, error) {
	out := make([]service.APIKey, 0)
	for _, k := range r.keys {
		if k.UserID == userID {
			out = append(out, *k)
		}
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: 1, PageSize: 200}, nil
}

func TestSubsiteAdminHandler_APIKeyDisableAndRestoreLifecycle(t *testing.T) {
	subID := int64(37)
	subsite := &service.Subsite{ID: subID, OwnerUserID: 10, Status: service.SubsiteStatusActive, SiteName: "Demo"}
	repo := &fakeConsoleSubsiteRepo{
		subsites: map[int64]*service.Subsite{subID: subsite},
		wallets:  map[int64]*service.SubsiteWallet{subID: {SubsiteID: subID}},
		subUsers: map[int64]*service.SubsiteUserSummary{
			201: {ID: 201, SubsiteID: subID, Email: "u201@demo.test", Status: service.StatusActive},
		},
	}
	keyRepo := &keyLifecycleAPIKeyRepoStub{
		keys: map[int64]*service.APIKey{
			1001: {ID: 1001, UserID: 201, KeyHash: "h1001", KeyPrefix: "ak-1001", Name: "normal", Status: service.StatusAPIKeyActive},
			1002: {ID: 1002, UserID: 201, KeyHash: "h1002", KeyPrefix: "ak-1002", Name: "locked", Status: service.StatusAPIKeyDisabled, DisabledByScope: service.APIKeyDisabledByScopeSuperAdmin, DisableReason: "super_admin lock"},
		},
	}

	subSvc := service.NewSubsiteService(repo, nil, nil, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, nil, keyRepo, nil, nil, nil, nil, nil, nil, nil)
	h := NewSubsiteAdminHandler(consoleSvc)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	g := r.Group("/api/v1/subsite-admin", func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: subsite.OwnerUserID})
		c.Set(middleware2.ContextKeySubsiteOwnerSubsite, subsite)
		c.Next()
	})
	g.GET("/users/:id/api-keys", h.ListUserAPIKeys)
	g.POST("/users/:id/api-keys/:key_id/disable", h.DisableUserAPIKey)
	g.POST("/users/:id/api-keys/:key_id/restore", h.RestoreUserAPIKey)

	// 1. Disable key 1001 with reason
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/users/201/api-keys/1001/disable", bytes.NewBufferString(`{"reason":"异常调用已停用"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)

	// 2. List user API keys shows can_restore=true for 1001 and platform_locked for 1002
	recList := httptest.NewRecorder()
	r.ServeHTTP(recList, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/users/201/api-keys", nil))
	require.Equal(t, http.StatusOK, recList.Code)
	var listEnv struct {
		Data struct {
			Items []subsiteUserAPIKeyDTO `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recList.Body.Bytes(), &listEnv))
	byID := map[int64]subsiteUserAPIKeyDTO{}
	for _, it := range listEnv.Data.Items {
		byID[it.ID] = it
	}
	require.True(t, byID[1001].CanRestore)
	require.Equal(t, "异常调用已停用", byID[1001].DisableReason)
	require.NotNil(t, byID[1001].DisabledAt)
	require.Empty(t, byID[1001].RestoreBlockedReason)

	require.False(t, byID[1002].CanRestore)
	require.Equal(t, service.APIKeyRestoreBlockedReasonPlatformLocked, byID[1002].RestoreBlockedReason)

	// 3. Restore key 1002 (super-admin locked) fails closed with 403 API_KEY_RESTORE_FORBIDDEN
	recForbid := httptest.NewRecorder()
	r.ServeHTTP(recForbid, httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/users/201/api-keys/1002/restore", nil))
	require.Equal(t, http.StatusForbidden, recForbid.Code)
	require.Contains(t, recForbid.Body.String(), "API_KEY_RESTORE_FORBIDDEN")

	// 4. Restore key 1001 succeeds and clears disable metadata
	recRestore := httptest.NewRecorder()
	r.ServeHTTP(recRestore, httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/users/201/api-keys/1001/restore", nil))
	require.Equal(t, http.StatusOK, recRestore.Code)
	var restoreEnv struct {
		Data struct {
			ID     int64  `json:"id"`
			Status string `json:"status"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(recRestore.Body.Bytes(), &restoreEnv))
	require.Equal(t, int64(1001), restoreEnv.Data.ID)
	require.Equal(t, service.StatusAPIKeyActive, restoreEnv.Data.Status)
	require.Empty(t, keyRepo.keys[1001].DisableReason)
	require.Empty(t, keyRepo.keys[1001].DisabledByScope)
}

func TestEndUserAPIKeyDTO_DisableReasonZeroTraceWhiteLabel(t *testing.T) {
	subID := int64(37)
	now := time.Now().UTC()

	// Neutral reason on disabled key appears; internal scope/subsite fields NEVER appear in JSON.
	neutral := dto.APIKeyFromService(&service.APIKey{
		ID:                  1,
		UserID:              100,
		Status:              service.StatusAPIKeyDisabled,
		DisabledByScope:     service.APIKeyDisabledByScopeSubsiteOwner,
		DisabledBySubsiteID: &subID,
		DisableReason:       "检测到异常频率，已临时停用",
		DisabledAt:          &now,
	})
	rawNeutral, err := json.Marshal(neutral)
	require.NoError(t, err)
	require.Contains(t, string(rawNeutral), `"disable_reason":"检测到异常频率，已临时停用"`)
	require.NotContains(t, string(rawNeutral), "disabled_by_scope")
	require.NotContains(t, string(rawNeutral), "disabled_by_subsite_id")

	// Tainted reason (reseller/subsite/upstream/brand/URL/IP) is omitted completely.
	tainted := dto.APIKeyFromService(&service.APIKey{
		ID:              2,
		UserID:          100,
		Status:          service.StatusAPIKeyDisabled,
		DisabledByScope: service.APIKeyDisabledByScopeSubsiteOwner,
		DisableReason:   "分站自营上游异常 kedaya.ai",
	})
	rawTainted, err := json.Marshal(tainted)
	require.NoError(t, err)
	require.NotContains(t, string(rawTainted), "disable_reason")

	// Active key never emits disable_reason even if stale text existed.
	active := dto.APIKeyFromService(&service.APIKey{
		ID:            3,
		UserID:        100,
		Status:        service.StatusAPIKeyActive,
		DisableReason: "old note",
	})
	rawActive, err := json.Marshal(active)
	require.NoError(t, err)
	require.NotContains(t, string(rawActive), "disable_reason")
}
