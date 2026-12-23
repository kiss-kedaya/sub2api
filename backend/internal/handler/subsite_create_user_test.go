//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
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

type createUserTestUserRepo struct {
	service.UserRepository
	mu      sync.Mutex
	nextID  int64
	byEmail map[string]*service.User
	byAlias map[string]*service.User
	created []*service.User
}

func newCreateUserTestUserRepo() *createUserTestUserRepo {
	return &createUserTestUserRepo{
		nextID:  1000,
		byEmail: make(map[string]*service.User),
		byAlias: make(map[string]*service.User),
	}
}

func (r *createUserTestUserRepo) seed(u *service.User) {
	r.mu.Lock()
	defer r.mu.Unlock()
	norm := strings.ToLower(strings.TrimSpace(u.Email))
	r.byEmail[norm] = u
	if alias := service.NormalizeEmailForAliasDedup(norm); alias != "" {
		r.byAlias[alias] = u
	}
}

func (r *createUserTestUserRepo) ExistsByEmail(_ context.Context, email string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	_, ok := r.byEmail[strings.ToLower(strings.TrimSpace(email))]
	return ok, nil
}

func (r *createUserTestUserRepo) ExistsByEmailAlias(_ context.Context, email string) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	alias := service.NormalizeEmailForAliasDedup(strings.ToLower(strings.TrimSpace(email)))
	if alias == "" {
		return false, nil
	}
	_, ok := r.byAlias[alias]
	return ok, nil
}

func (r *createUserTestUserRepo) CreateWithEmailAliasGuard(_ context.Context, user *service.User) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	norm := strings.ToLower(strings.TrimSpace(user.Email))
	if _, exists := r.byEmail[norm]; exists {
		return service.ErrEmailExists
	}
	if alias := service.NormalizeEmailForAliasDedup(norm); alias != "" {
		if _, exists := r.byAlias[alias]; exists {
			return service.ErrEmailExists
		}
		r.byAlias[alias] = user
	}
	r.nextID++
	user.ID = r.nextID
	if user.CreatedAt.IsZero() {
		user.CreatedAt = time.Now().UTC()
	}
	cp := *user
	r.byEmail[norm] = &cp
	r.created = append(r.created, &cp)
	return nil
}

type createUserTestSettingRepo struct {
	service.SettingRepository
	values map[string]string
}

func (r *createUserTestSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	if v, ok := r.values[key]; ok {
		return v, nil
	}
	return "", service.ErrSettingNotFound
}

type createUserTestSubsiteRepo struct {
	fakeConsoleSubsiteRepo
	dailyNewUsersCalls int
	lastListFilter     service.SubsiteUserFilter
}

func (r *createUserTestSubsiteRepo) IncrementDailyNewUsers(_ context.Context, _ int64, _ time.Time, delta int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dailyNewUsersCalls += int(delta)
	return nil
}

func (r *createUserTestSubsiteRepo) ListSubsiteUsers(_ context.Context, subsiteID int64, filter service.SubsiteUserFilter) ([]service.SubsiteUserSummary, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lastListFilter = filter
	var out []service.SubsiteUserSummary
	for _, u := range r.subUsers {
		if u.SubsiteID != subsiteID {
			continue
		}
		if filter.Status != "" && u.Status != filter.Status {
			continue
		}
		if filter.ExcludeDisabled && u.Status == service.StatusDisabled {
			continue
		}
		if filter.ExcludeUnrecharged && u.TotalRecharged <= 0 && u.FundingBreakdown.TotalFunded <= 0 {
			continue
		}
		out = append(out, *u)
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: 1, PageSize: 20}, nil
}

func newCreateUserTestHarness(subsite *service.Subsite, settings map[string]string) (*gin.Engine, *createUserTestUserRepo, *createUserTestSubsiteRepo) {
	gin.SetMode(gin.TestMode)
	subRepo := &createUserTestSubsiteRepo{
		fakeConsoleSubsiteRepo: fakeConsoleSubsiteRepo{
			subsites: map[int64]*service.Subsite{subsite.ID: subsite},
			subUsers: map[int64]*service.SubsiteUserSummary{},
		},
	}
	userRepo := newCreateUserTestUserRepo()
	cfg := &config.Config{
		Default: config.DefaultConfig{
			UserBalance:     99.5, // Must NEVER be inherited by subsite manual user creation
			UserConcurrency: 7,
		},
	}
	settingRepo := &createUserTestSettingRepo{values: settings}
	settingSvc := service.NewSettingService(settingRepo, cfg)
	subSvc := service.NewSubsiteService(subRepo, cfg, settingSvc, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, nil, nil, nil, nil, settingSvc)
	h := NewSubsiteAdminHandler(consoleSvc)

	r := gin.New()
	r.Use(func(c *gin.Context) {
		c.Set(middleware2.ContextKeySubsiteOwnerSubsite, subsite)
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: subsite.OwnerUserID})
		c.Next()
	})
	r.GET("/api/v1/subsite-admin/users", h.ListUsers)
	r.POST("/api/v1/subsite-admin/users", h.CreateUser)
	return r, userRepo, subRepo
}

func TestSubsiteAdminHandler_CreateUser_EnforcesSecurityInvariants(t *testing.T) {
	subsite := &service.Subsite{ID: 88, OwnerUserID: 501, Status: service.SubsiteStatusActive, SiteName: "Alpha"}
	r, userRepo, subRepo := newCreateUserTestHarness(subsite, map[string]string{
		service.SettingKeyDefaultBalance:       "50",
		service.SettingKeyDefaultConcurrency:   "9",
		service.SettingKeyDefaultUserRPMLimit:  "120",
		service.SettingKeyDefaultSubscriptions: `[{"group_id":1,"validity_days":30}]`,
	})

	// Deliberately attempt mass-assignment escalation fields alongside valid payload.
	body := `{
		"email": "  NewMember@Example.COM ",
		"password": "StrongPassword!123",
		"username": "Alice_01",
		"role": "admin",
		"balance": 9999,
		"subsite_id": 999,
		"status": "disabled",
		"notes": "injected-note"
	}`
	req := httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/users", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))

	var resp struct {
		Code int `json:"code"`
		Data struct {
			ID       int64   `json:"id"`
			Email    string  `json:"email"`
			Username string  `json:"username"`
			Status   string  `json:"status"`
			Balance  float64 `json:"balance"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Equal(t, 0, resp.Code)
	require.Equal(t, "newmember@example.com", resp.Data.Email)
	require.Equal(t, "Alice_01", resp.Data.Username)
	require.Equal(t, service.StatusActive, resp.Data.Status)
	require.Zero(t, resp.Data.Balance)
	require.NotContains(t, w.Body.String(), "StrongPassword!123")

	// Verify persisted User invariants.
	require.Len(t, userRepo.created, 1)
	u := userRepo.created[0]
	require.Equal(t, service.RoleUser, u.Role)
	require.Equal(t, service.StatusActive, u.Status)
	require.Zero(t, u.Balance, "must NOT inherit platform default_balance")
	require.Empty(t, u.Notes, "subsite owners must not write admin-only notes")
	require.Equal(t, 9, u.Concurrency)
	require.Equal(t, 120, u.RPMLimit)
	require.NotNil(t, u.SubsiteID)
	require.Equal(t, int64(88), *u.SubsiteID)
	require.NotNil(t, u.SubsiteBoundAt)
	require.True(t, u.CheckPassword("StrongPassword!123"))
	require.NotEqual(t, "StrongPassword!123", u.PasswordHash)
	require.Equal(t, 1, subRepo.dailyNewUsersCalls)

	// Verify audit log recorded without password.
	require.Len(t, subRepo.auditLogs, 1)
	require.Equal(t, "subsite.user.create", subRepo.auditLogs[0].Action)
	require.Equal(t, "user", subRepo.auditLogs[0].TargetType)
	rawDetail, _ := json.Marshal(subRepo.auditLogs[0].DetailJSON)
	require.NotContains(t, string(rawDetail), "StrongPassword!123")
	require.Contains(t, string(rawDetail), "newmember@example.com")
}

func TestSubsiteAdminHandler_CreateUser_RejectsDuplicatesBlacklistAndInvalidInputs(t *testing.T) {
	subsite := &service.Subsite{ID: 88, OwnerUserID: 501, Status: service.SubsiteStatusActive}
	r, userRepo, _ := newCreateUserTestHarness(subsite, map[string]string{
		service.SettingKeyRegistrationEmailBlacklist: `["blocked@example.com"]`,
	})
	otherSubID := int64(777)
	userRepo.seed(&service.User{ID: 10, Email: "existing@gmail.com", SubsiteID: &otherSubID})
	userRepo.seed(&service.User{ID: 11, Email: "mainuser@example.com", SubsiteID: nil})

	cases := []struct {
		name       string
		payload    map[string]string
		wantStatus int
		wantReason string
	}{
		{
			name:       "exact duplicate on main site returns neutral EMAIL_EXISTS",
			payload:    map[string]string{"email": "MainUser@example.com", "password": "Password123!"},
			wantStatus: http.StatusConflict,
			wantReason: "EMAIL_EXISTS",
		},
		{
			name:       "gmail alias duplicate on other subsite returns neutral EMAIL_EXISTS",
			payload:    map[string]string{"email": "e.xisting+promo@gmail.com", "password": "Password123!"},
			wantStatus: http.StatusConflict,
			wantReason: "EMAIL_EXISTS",
		},
		{
			name:       "blacklisted email rejected",
			payload:    map[string]string{"email": "blocked@example.com", "password": "Password123!"},
			wantStatus: http.StatusBadRequest,
			wantReason: "EMAIL_BLOCKED",
		},
		{
			name:       "reserved synthetic oauth email rejected",
			payload:    map[string]string{"email": "u123@linuxdo-connect.invalid", "password": "Password123!"},
			wantStatus: http.StatusBadRequest,
			wantReason: "EMAIL_RESERVED",
		},
		{
			name:       "invalid email format rejected",
			payload:    map[string]string{"email": "not-an-email", "password": "Password123!"},
			wantStatus: http.StatusBadRequest,
			wantReason: "EMAIL_FORMAT_INVALID",
		},
		{
			name:       "short password rejected",
			payload:    map[string]string{"email": "ok1@example.com", "password": "short"},
			wantStatus: http.StatusBadRequest,
			wantReason: "INVALID_PASSWORD",
		},
		{
			name:       "whitespace-only password rejected",
			payload:    map[string]string{"email": "ok2@example.com", "password": "        "},
			wantStatus: http.StatusBadRequest,
			wantReason: "INVALID_PASSWORD",
		},
		{
			name:       "over-72-byte password rejected",
			payload:    map[string]string{"email": "ok3@example.com", "password": strings.Repeat("a", 73)},
			wantStatus: http.StatusBadRequest,
			wantReason: "INVALID_PASSWORD",
		},
		{
			name:       "xss username rejected",
			payload:    map[string]string{"email": "ok4@example.com", "password": "Password123!", "username": "<script>alert(1)</script>"},
			wantStatus: http.StatusBadRequest,
			wantReason: "USERNAME_INVALID",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			raw, _ := json.Marshal(tc.payload)
			req := httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/users", bytes.NewReader(raw))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			require.Equal(t, tc.wantStatus, w.Code, w.Body.String())
			require.Contains(t, w.Body.String(), tc.wantReason)
		})
	}
	require.Empty(t, userRepo.created)
}

func TestSubsiteAdminHandler_CreateUser_RejectsInactiveSubsiteDefenseInDepth(t *testing.T) {
	for _, status := range []string{service.SubsiteStatusPending, service.SubsiteStatusSuspended, service.SubsiteStatusClosed} {
		t.Run(status, func(t *testing.T) {
			subsite := &service.Subsite{ID: 88, OwnerUserID: 501, Status: status}
			r, userRepo, _ := newCreateUserTestHarness(subsite, nil)

			req := httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/users", strings.NewReader(`{"email":"ok@example.com","password":"Password123!"}`))
			req.Header.Set("Content-Type", "application/json")
			w := httptest.NewRecorder()
			r.ServeHTTP(w, req)

			require.Equal(t, http.StatusForbidden, w.Code, w.Body.String())
			require.Contains(t, w.Body.String(), "SUBSITE_INACTIVE")
			require.Empty(t, userRepo.created)
		})
	}
}

func TestSubsiteAdminHandler_ListUsers_ExcludeDisabled(t *testing.T) {
	subsite := &service.Subsite{ID: 88, OwnerUserID: 501, Status: service.SubsiteStatusActive}
	r, _, subRepo := newCreateUserTestHarness(subsite, nil)
	subRepo.subUsers[1] = &service.SubsiteUserSummary{ID: 1, SubsiteID: 88, Email: "active@example.com", Status: service.StatusActive}
	subRepo.subUsers[2] = &service.SubsiteUserSummary{ID: 2, SubsiteID: 88, Email: "disabled@example.com", Status: service.StatusDisabled}

	// Default returns both users.
	w1 := httptest.NewRecorder()
	r.ServeHTTP(w1, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/users", nil))
	require.Equal(t, http.StatusOK, w1.Code)
	require.False(t, subRepo.lastListFilter.ExcludeDisabled)
	require.Contains(t, w1.Body.String(), "active@example.com")
	require.Contains(t, w1.Body.String(), "disabled@example.com")

	// exclude_disabled=true filters out disabled users.
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/users?exclude_disabled=true", nil))
	require.Equal(t, http.StatusOK, w2.Code)
	require.True(t, subRepo.lastListFilter.ExcludeDisabled)
	require.Contains(t, w2.Body.String(), "active@example.com")
	require.NotContains(t, w2.Body.String(), "disabled@example.com")
}

func TestSubsiteAdminHandler_ListUsers_ExcludeUnrecharged(t *testing.T) {
	subsite := &service.Subsite{ID: 88, OwnerUserID: 501, Status: service.SubsiteStatusActive}
	r, _, subRepo := newCreateUserTestHarness(subsite, nil)
	subRepo.subUsers[1] = &service.SubsiteUserSummary{
		ID:             1,
		SubsiteID:      88,
		Email:          "recharged@example.com",
		Status:         service.StatusActive,
		TotalRecharged: 50,
	}
	subRepo.subUsers[2] = &service.SubsiteUserSummary{
		ID:        2,
		SubsiteID: 88,
		Email:     "unrecharged@example.com",
		Status:    service.StatusActive,
	}
	subRepo.subUsers[3] = &service.SubsiteUserSummary{
		ID:        3,
		SubsiteID: 88,
		Email:     "ownerfunded@example.com",
		Status:    service.StatusActive,
		FundingBreakdown: service.SubsiteUserFundingBreakdown{
			OwnerTransferIn: 25,
			TotalFunded:     25,
		},
	}

	// Default returns all users.
	w1 := httptest.NewRecorder()
	r.ServeHTTP(w1, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/users", nil))
	require.Equal(t, http.StatusOK, w1.Code)
	require.False(t, subRepo.lastListFilter.ExcludeUnrecharged)
	require.Contains(t, w1.Body.String(), "recharged@example.com")
	require.Contains(t, w1.Body.String(), "unrecharged@example.com")
	require.Contains(t, w1.Body.String(), "ownerfunded@example.com")

	// exclude_unrecharged=true filters out unrecharged users while keeping funded users.
	w2 := httptest.NewRecorder()
	r.ServeHTTP(w2, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/users?exclude_unrecharged=true", nil))
	require.Equal(t, http.StatusOK, w2.Code)
	require.True(t, subRepo.lastListFilter.ExcludeUnrecharged)
	require.Contains(t, w2.Body.String(), "recharged@example.com")
	require.Contains(t, w2.Body.String(), "ownerfunded@example.com")
	require.NotContains(t, w2.Body.String(), "unrecharged@example.com")

	// exclude_unrecharged=1 also enables the filter.
	w3 := httptest.NewRecorder()
	r.ServeHTTP(w3, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/users?exclude_unrecharged=1", nil))
	require.Equal(t, http.StatusOK, w3.Code)
	require.True(t, subRepo.lastListFilter.ExcludeUnrecharged)

	// exclude_unrecharged=false keeps unrecharged users.
	w4 := httptest.NewRecorder()
	r.ServeHTTP(w4, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/users?exclude_unrecharged=false", nil))
	require.Equal(t, http.StatusOK, w4.Code)
	require.False(t, subRepo.lastListFilter.ExcludeUnrecharged)
}
