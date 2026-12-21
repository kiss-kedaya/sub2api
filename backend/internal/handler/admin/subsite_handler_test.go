//go:build unit

package admin

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type fakeAdminSubsiteRepo struct {
	service.SubsiteRepository
	mu              sync.Mutex
	subsites        map[int64]*service.Subsite
	domains         map[int64]*service.SubsiteDomain
	wallets         map[int64]service.SubsiteWallet
	userCounts      map[int64]int64
	allGroups       []service.SubsiteDistributableGroup
	applications    map[int64]*service.SubsiteApplication
	userRepo        *fakeAdminUserRepo
	disabledDomains bool
	disabledUsers   []int64
	auditLogs       []service.SubsiteAuditLog
	nextSubsiteID   int64
	nextDomainID    int64
}

func (r *fakeAdminSubsiteRepo) CreateSubsite(_ context.Context, sub *service.Subsite) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextSubsiteID++
	sub.ID = r.nextSubsiteID
	sub.CreatedAt = time.Now().UTC()
	sub.UpdatedAt = sub.CreatedAt
	cp := *sub
	r.subsites[sub.ID] = &cp
	return nil
}

func (r *fakeAdminSubsiteRepo) GetSubsiteByID(_ context.Context, id int64) (*service.Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.subsites[id]; ok {
		cp := *s
		return &cp, nil
	}
	return nil, service.ErrSubsiteNotFound
}

func (r *fakeAdminSubsiteRepo) UpdateSubsiteStatus(_ context.Context, id int64, status string, _ *int64, note *string) (*service.Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.subsites[id]
	if !ok {
		return nil, service.ErrSubsiteNotFound
	}
	s.Status = status
	if note != nil {
		s.AdminNote = *note
	}
	cp := *s
	return &cp, nil
}

func (r *fakeAdminSubsiteRepo) ListSubsites(_ context.Context, filter service.SubsiteListFilter) ([]service.Subsite, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]service.Subsite, 0, len(r.subsites))
	for _, s := range r.subsites {
		if filter.Status != "" && s.Status != filter.Status {
			continue
		}
		if filter.AwaitingDomainsOnly {
			hasAwaiting := false
			for _, d := range r.domains {
				if d.SubsiteID == s.ID && d.Status == service.SubsiteDomainStatusDNSVerified {
					hasAwaiting = true
					break
				}
			}
			if !hasAwaiting {
				continue
			}
		}
		out = append(out, *s)
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: filter.Page, PageSize: filter.PageSize, Pages: 1}, nil
}

func (r *fakeAdminSubsiteRepo) CreateDomain(_ context.Context, dom *service.SubsiteDomain) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextDomainID++
	dom.ID = r.nextDomainID
	cp := *dom
	r.domains[dom.ID] = &cp
	return nil
}

func (r *fakeAdminSubsiteRepo) GetDomainByName(_ context.Context, normalizedDomain string) (*service.SubsiteDomain, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, d := range r.domains {
		if d.Domain == normalizedDomain {
			cp := *d
			return &cp, nil
		}
	}
	return nil, service.ErrSubsiteDomainNotFound
}

func (r *fakeAdminSubsiteRepo) GetDomainByID(_ context.Context, id int64) (*service.SubsiteDomain, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if d, ok := r.domains[id]; ok {
		cp := *d
		return &cp, nil
	}
	return nil, service.ErrSubsiteDomainNotFound
}

func (r *fakeAdminSubsiteRepo) UpdateDomainCertStatus(_ context.Context, domainID int64, certStatus, lastError string, checkedAt time.Time, status string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if d, ok := r.domains[domainID]; ok {
		t := checkedAt
		d.CertStatus = certStatus
		d.CertLastError = lastError
		d.CertCheckedAt = &t
		d.Status = status
		return nil
	}
	return service.ErrSubsiteDomainNotFound
}

func (r *fakeAdminSubsiteRepo) UpdateDomainCertStatusIfActive(_ context.Context, domainID int64, certStatus, lastError string, checkedAt time.Time) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if d, ok := r.domains[domainID]; ok {
		if d.Status != service.SubsiteDomainStatusActive {
			return false, nil
		}
		t := checkedAt
		d.CertStatus = certStatus
		d.CertLastError = lastError
		d.CertCheckedAt = &t
		return true, nil
	}
	return false, nil
}

func (r *fakeAdminSubsiteRepo) CountDomainsByStatus(_ context.Context, status string) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var count int64
	for _, d := range r.domains {
		if d.Status == status {
			count++
		}
	}
	return count, nil
}

func (r *fakeAdminSubsiteRepo) GetPrimaryActiveDomain(_ context.Context, subsiteID int64) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, d := range r.domains {
		if d.SubsiteID == subsiteID && d.Status == service.SubsiteDomainStatusActive && d.IsPrimary {
			return d.Domain, nil
		}
	}
	return "", service.ErrSubsiteDomainNotFound
}

func (r *fakeAdminSubsiteRepo) UpdateSubsiteAdminConfig(_ context.Context, id int64, input service.SubsiteAdminConfigUpdateInput) (*service.Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.subsites[id]
	if !ok {
		return nil, service.ErrSubsiteNotFound
	}
	if input.SiteName != nil {
		s.SiteName = *input.SiteName
	}
	if input.RebateMode != nil {
		s.RebateMode = *input.RebateMode
	}
	if input.MaxMarkupRatio != nil {
		s.MaxMarkupRatio = *input.MaxMarkupRatio
	}
	if input.CommissionFreezeDays != nil {
		s.CommissionFreezeDays = *input.CommissionFreezeDays
	}
	if input.DailyTransferLimit != nil {
		s.DailyTransferLimit = *input.DailyTransferLimit
	}
	if input.AutoApproveDomains != nil {
		s.AutoApproveDomains = *input.AutoApproveDomains
	}
	if input.AllowOnlineBalanceClawback != nil {
		s.AllowOnlineBalanceClawback = *input.AllowOnlineBalanceClawback
	}
	cp := *s
	return &cp, nil
}

func (r *fakeAdminSubsiteRepo) ListDomainsBySubsiteID(_ context.Context, subsiteID int64) ([]service.SubsiteDomain, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []service.SubsiteDomain
	for _, d := range r.domains {
		if d.SubsiteID == subsiteID {
			out = append(out, *d)
		}
	}
	return out, nil
}

func (r *fakeAdminSubsiteRepo) ListDomainsBySubsiteIDs(ctx context.Context, ids []int64) (map[int64][]service.SubsiteDomain, error) {
	res := map[int64][]service.SubsiteDomain{}
	for _, id := range ids {
		list, _ := r.ListDomainsBySubsiteID(ctx, id)
		res[id] = list
	}
	return res, nil
}

func (r *fakeAdminSubsiteRepo) SetPrimaryDomain(_ context.Context, subsiteID, domainID int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, d := range r.domains {
		if d.SubsiteID == subsiteID {
			d.IsPrimary = d.ID == domainID
		}
	}
	return nil
}

func (r *fakeAdminSubsiteRepo) CountUsersBySubsiteIDs(_ context.Context, _ []int64) (map[int64]int64, error) {
	return r.userCounts, nil
}

func (r *fakeAdminSubsiteRepo) EnsureWallet(_ context.Context, subsiteID int64) (*service.SubsiteWallet, error) {
	w := r.wallets[subsiteID]
	w.SubsiteID = subsiteID
	return &w, nil
}

func (r *fakeAdminSubsiteRepo) GetWalletsBySubsiteIDs(_ context.Context, _ []int64) (map[int64]service.SubsiteWallet, error) {
	return r.wallets, nil
}

func (r *fakeAdminSubsiteRepo) DisableAllDomainsForSubsite(_ context.Context, subsiteID int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.disabledDomains = true
	for _, d := range r.domains {
		if d.SubsiteID == subsiteID {
			d.Status = service.SubsiteDomainStatusDisabled
		}
	}
	return nil
}

func (r *fakeAdminSubsiteRepo) DisableAllUsersForSubsite(_ context.Context, _ int64) ([]int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.disabledUsers = []int64{501, 502}
	return r.disabledUsers, nil
}

func (r *fakeAdminSubsiteRepo) CloseSubsiteAtomic(_ context.Context, subsiteID, _ int64, adminNote string, disableUsers bool) (*service.Subsite, []int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.subsites[subsiteID]
	if !ok {
		return nil, nil, service.ErrSubsiteNotFound
	}
	s.Status = service.SubsiteStatusClosed
	s.AdminNote = adminNote
	r.disabledDomains = true
	for _, d := range r.domains {
		if d.SubsiteID == subsiteID {
			d.Status = service.SubsiteDomainStatusDisabled
			d.IsPrimary = false
		}
	}
	var disabled []int64
	if disableUsers {
		r.disabledUsers = []int64{501, 502}
		disabled = append([]int64(nil), r.disabledUsers...)
	}
	cp := *s
	return &cp, disabled, nil
}

func (r *fakeAdminSubsiteRepo) ListAllGroupsForSubsiteAdmin(_ context.Context) ([]service.SubsiteDistributableGroup, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]service.SubsiteDistributableGroup(nil), r.allGroups...), nil
}

func (r *fakeAdminSubsiteRepo) UpdateGroupSubsiteDistribution(_ context.Context, groupID int64, dist bool, minRate *float64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range r.allGroups {
		if r.allGroups[i].ID == groupID {
			r.allGroups[i].SubsiteDistributable = dist
			r.allGroups[i].SubsiteMinRateMultiplier = minRate
		}
	}
	return nil
}

func (r *fakeAdminSubsiteRepo) CreateAuditLog(_ context.Context, entry *service.SubsiteAuditLog) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.auditLogs = append(r.auditLogs, *entry)
	return nil
}

func (r *fakeAdminSubsiteRepo) GetLatestApplicationByUserID(_ context.Context, userID int64) (*service.SubsiteApplication, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var latest *service.SubsiteApplication
	for _, a := range r.applications {
		if a.UserID == userID && (latest == nil || a.ID > latest.ID) {
			latest = a
		}
	}
	if latest == nil {
		return nil, service.ErrSubsiteApplicationNotFound
	}
	cp := *latest
	return &cp, nil
}

func (r *fakeAdminSubsiteRepo) ListApplications(_ context.Context, filter service.SubsiteApplicationFilter) ([]service.SubsiteApplication, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]service.SubsiteApplication, 0, len(r.applications))
	for _, a := range r.applications {
		if filter.Status != "" && filter.Status != "all" && a.Status != filter.Status {
			continue
		}
		out = append(out, *a)
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: filter.Page, PageSize: filter.PageSize, Pages: 1}, nil
}

func (r *fakeAdminSubsiteRepo) ApproveApplicationAtomic(_ context.Context, appID, adminUserID int64, note string, opts *service.AdminCreateSubsiteInput) (*service.SubsiteApplication, *service.Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.applications[appID]
	if !ok {
		return nil, nil, service.ErrSubsiteApplicationNotFound
	}
	if r.userRepo != nil {
		u, uok := r.userRepo.users[a.UserID]
		if !uok {
			return nil, nil, service.ErrUserNotFound
		}
		if u.Status != "" && u.Status != service.StatusActive {
			return nil, nil, service.ErrUserNotActive
		}
	}
	if a.Status != service.SubsiteApplicationStatusPending {
		return nil, nil, service.ErrSubsiteApplicationNotPending
	}
	rebateMode := service.SubsiteRebateModeSpreadOnly
	freezeDays := 0
	if opts != nil {
		if strings.TrimSpace(opts.RebateMode) != "" {
			rebateMode = strings.TrimSpace(opts.RebateMode)
		}
		if opts.CommissionFreezeDays != nil && *opts.CommissionFreezeDays >= 0 {
			freezeDays = *opts.CommissionFreezeDays
		}
	}
	now := time.Now().UTC()
	r.nextSubsiteID++
	sub := &service.Subsite{
		ID:                   r.nextSubsiteID,
		OwnerUserID:          a.UserID,
		Status:               service.SubsiteStatusActive,
		SiteName:             a.SiteName,
		RebateMode:           rebateMode,
		CommissionFreezeDays: freezeDays,
		ApprovedAt:           &now,
		ApprovedBy:           &adminUserID,
		CreatedAt:            now,
		UpdatedAt:            now,
	}
	r.subsites[sub.ID] = sub
	r.wallets[sub.ID] = service.SubsiteWallet{SubsiteID: sub.ID}
	a.Status = service.SubsiteApplicationStatusApproved
	sid := sub.ID
	a.SubsiteID = &sid
	a.ReviewedBy = &adminUserID
	a.ReviewedAt = &now
	a.ReviewNote = note
	a.UpdatedAt = now
	appCopy := *a
	subCopy := *sub
	return &appCopy, &subCopy, nil
}

func (r *fakeAdminSubsiteRepo) RejectOrCloseApplicationAtomic(_ context.Context, appID, adminUserID int64, targetStatus, reviewNote, refundRefID string) (*service.SubsiteApplication, decimal.Decimal, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	a, ok := r.applications[appID]
	if !ok {
		return nil, decimal.Zero, service.ErrSubsiteApplicationNotFound
	}
	if a.Status != service.SubsiteApplicationStatusPending {
		return nil, decimal.Zero, service.ErrSubsiteApplicationNotPending
	}
	now := time.Now().UTC()
	refunded := decimal.Zero
	if a.FeeAmount > 0 && a.FeeRefundedAt == nil && r.userRepo != nil {
		if u, ok := r.userRepo.users[a.UserID]; ok {
			feeDec := decimal.NewFromFloat(a.FeeAmount).Truncate(8)
			newBal, _ := decimal.NewFromFloat(u.Balance).Add(feeDec).Float64()
			u.Balance = newBal
			refunded = feeDec
		}
		a.FeeRefundedAt = &now
		a.RefundRefID = refundRefID
	}
	a.Status = targetStatus
	a.ReviewedBy = &adminUserID
	a.ReviewedAt = &now
	a.ReviewNote = reviewNote
	a.UpdatedAt = now
	cp := *a
	return &cp, refunded, nil
}

type fakeAdminUserRepo struct {
	service.UserRepository
	users map[int64]*service.User
}

func (r *fakeAdminUserRepo) GetByID(_ context.Context, id int64) (*service.User, error) {
	if u, ok := r.users[id]; ok {
		cp := *u
		return &cp, nil
	}
	return nil, service.ErrUserNotFound
}

func TestAdminSubsiteHandler_CreateCloseAndDistributableGroups(t *testing.T) {
	repo := &fakeAdminSubsiteRepo{
		subsites:   map[int64]*service.Subsite{},
		domains:    map[int64]*service.SubsiteDomain{},
		wallets:    map[int64]service.SubsiteWallet{1: {SubsiteID: 1, AvailableCommission: 15.5, FrozenCommission: 4.5, TotalEarned: 20}},
		userCounts: map[int64]int64{1: 42},
		allGroups: []service.SubsiteDistributableGroup{
			{ID: 7, Name: "OpenAI Plus", Platform: "openai", Status: "active", RateMultiplier: 1.0, SubsiteDistributable: false},
		},
	}
	userRepo := &fakeAdminUserRepo{
		users: map[int64]*service.User{
			88: {ID: 88, Email: "reseller@example.test", Username: "reseller"},
		},
	}
	subsiteSvc := service.NewSubsiteService(repo, nil, nil, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subsiteSvc, userRepo, nil, nil, nil, nil, nil, nil, nil, nil)
	h := NewSubsiteHandler(consoleSvc)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	g := r.Group("/api/v1/admin/subsites", func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
		c.Next()
	})
	g.GET("", h.List)
	g.POST("", h.Create)
	g.POST("/:id/close", h.Close)
	g.GET("/distributable-groups", h.ListDistributableGroups)
	g.PUT("/distributable-groups/batch", h.BatchUpdateDistributableGroups)
	g.PUT("/distributable-groups/:group_id", h.UpdateDistributableGroup)

	// 1. POST /admin/subsites
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/admin/subsites", bytes.NewBufferString(`{"owner_user_id":88,"site_name":"Beta Partner","initial_domain":"beta.example.test","max_markup_ratio":4.0,"commission_freeze_days":14}`)))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"site_name":"Beta Partner"`)
	require.Contains(t, w.Body.String(), `"domain":"beta.example.test"`)
	require.Contains(t, w.Body.String(), `"downstream_users_count":42`)

	// 2. POST /admin/subsites/1/close with keep_disabled
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/admin/subsites/1/close", bytes.NewBufferString(`{"reason":"policy violation","user_migration_policy":"keep_disabled"}`)))
	require.Equal(t, http.StatusOK, w.Code)
	require.True(t, repo.disabledDomains)
	require.Equal(t, []int64{501, 502}, repo.disabledUsers)
	require.Contains(t, w.Body.String(), `"status":"closed"`)

	// 3. PUT /admin/subsites/distributable-groups/7 sets floor = max(1.0, 1.5) = 1.5
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/admin/subsites/distributable-groups/7", bytes.NewBufferString(`{"subsite_distributable":true,"subsite_min_rate_multiplier":1.5}`)))
	require.Equal(t, http.StatusOK, w.Code)
	var resp struct {
		Data struct {
			GroupID            int64   `json:"group_id"`
			EffectiveFloorRate float64 `json:"effective_floor_rate"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Equal(t, int64(7), resp.Data.GroupID)
	require.InDelta(t, 1.5, resp.Data.EffectiveFloorRate, 1e-9)

	// 4. PUT /admin/subsites/distributable-groups/batch validates all items before writing
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/admin/subsites/distributable-groups/batch", bytes.NewBufferString(`{"items":[]}`)))
	require.Equal(t, http.StatusBadRequest, w.Code)

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/admin/subsites/distributable-groups/batch", bytes.NewBufferString(`{"items":[{"group_id":7,"subsite_distributable":false,"subsite_min_rate_multiplier":-1}]}`)))
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.True(t, repo.allGroups[0].SubsiteDistributable, "invalid batch must not partially mutate group 7")

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/admin/subsites/distributable-groups/batch", bytes.NewBufferString(`{"items":[{"group_id":7,"subsite_distributable":false,"subsite_min_rate_multiplier":null},{"group_id":999,"subsite_distributable":true,"subsite_min_rate_multiplier":null}]}`)))
	require.Equal(t, http.StatusNotFound, w.Code)
	require.True(t, repo.allGroups[0].SubsiteDistributable, "missing group in batch must reject without mutating earlier items")

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/admin/subsites/distributable-groups/batch", bytes.NewBufferString(`{"items":[{"group_id":7,"subsite_distributable":true,"subsite_min_rate_multiplier":null}]}`)))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"updated_count":1`)
	require.Nil(t, repo.allGroups[0].SubsiteMinRateMultiplier)
}

type fakeAdminSettingRepo struct {
	service.SettingRepository
	mu       sync.Mutex
	values   map[string]string
	readErr  error
	writeErr error
}

func (r *fakeAdminSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.readErr != nil {
		return "", r.readErr
	}
	if v, ok := r.values[key]; ok {
		return v, nil
	}
	return "", service.ErrSettingNotFound
}

func (r *fakeAdminSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.readErr != nil {
		return nil, r.readErr
	}
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func (r *fakeAdminSettingRepo) Set(_ context.Context, key, value string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.writeErr != nil {
		return r.writeErr
	}
	if r.values == nil {
		r.values = map[string]string{}
	}
	r.values[key] = value
	return nil
}

func (r *fakeAdminSettingRepo) SetMultiple(_ context.Context, settings map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.writeErr != nil {
		return r.writeErr
	}
	if r.values == nil {
		r.values = map[string]string{}
	}
	for k, v := range settings {
		r.values[k] = v
	}
	return nil
}

func TestAdminSubsiteHandler_ConfigListCountAndActivateDomain(t *testing.T) {
	verifiedAt := time.Now().UTC()
	repo := &fakeAdminSubsiteRepo{
		subsites: map[int64]*service.Subsite{
			1: {ID: 1, OwnerUserID: 88, Status: service.SubsiteStatusActive, SiteName: "Beta"},
		},
		domains: map[int64]*service.SubsiteDomain{
			10: {ID: 10, SubsiteID: 1, Domain: "unverified.example.test", Status: service.SubsiteDomainStatusPendingDNS, CertStatus: service.SubsiteCertStatusPendingDNS},
			11: {ID: 11, SubsiteID: 1, Domain: "verified.example.test", Status: service.SubsiteDomainStatusDNSVerified, CertStatus: service.SubsiteCertStatusPendingDNS, DNSVerifiedAt: &verifiedAt},
		},
		wallets:    map[int64]service.SubsiteWallet{1: {SubsiteID: 1}},
		userCounts: map[int64]int64{1: 5},
	}
	settingRepo := &fakeAdminSettingRepo{values: map[string]string{}}
	cfg := &config.Config{Subsite: config.SubsiteConfig{CnameTarget: "env.cname.example.test"}}
	settingSvc := service.NewSettingService(settingRepo, cfg)
	subsiteSvc := service.NewSubsiteService(repo, cfg, settingSvc, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subsiteSvc, nil, nil, nil, nil, nil, nil, nil, nil, settingSvc)
	h := NewSubsiteHandler(consoleSvc)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	g := r.Group("/api/v1/admin/subsites", func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
		c.Next()
	})
	g.GET("", h.List)
	g.GET("/:id", h.Get)
	g.GET("/config", h.GetConfig)
	g.PUT("/config", h.UpdateConfig)
	g.POST("/:id/domains/:domain_id/activate", h.ActivateDomain)

	// 1. GET /config initially falls back to env default
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/subsites/config", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"cname_target":"env.cname.example.test"`)
	require.Contains(t, w.Body.String(), `"db_cname_target":""`)
	require.Contains(t, w.Body.String(), `"env_cname_target":"env.cname.example.test"`)

	// 2. PUT /config rejects invalid payloads (missing field, IP, scheme, wildcard, control chars)
	for _, badBody := range []string{
		`{}`,
		`{"cname_target":"127.0.0.1"}`,
		`{"cname_target":"https://edge.example.test"}`,
		`{"cname_target":"*.edge.example.test"}`,
		`{"cname_target":"edge.example.test/path"}`,
	} {
		w = httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/admin/subsites/config", bytes.NewBufferString(badBody)))
		require.Equal(t, http.StatusBadRequest, w.Code, "expected 400 for %s", badBody)
	}

	// 3. PUT /config persists normalized DB override & reflects in GET /config and List/Get
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/admin/subsites/config", bytes.NewBufferString(`{"cname_target":"  DB-Edge.Example.Test. "}`)))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"cname_target":"db-edge.example.test"`)
	require.Contains(t, w.Body.String(), `"db_cname_target":"db-edge.example.test"`)
	require.Contains(t, w.Body.String(), `"env_cname_target":"env.cname.example.test"`)

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/subsites", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"dns_verified_domains_count":1`)
	require.Contains(t, w.Body.String(), `"cname_target":"db-edge.example.test"`)

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/subsites/1", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"dns_verified_domains_count":1`)
	require.Contains(t, w.Body.String(), `"cname_target":"db-edge.example.test"`)

	// 4. PUT /config with "" clears DB override and reverts to env fallback
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/admin/subsites/config", bytes.NewBufferString(`{"cname_target":""}`)))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"cname_target":"env.cname.example.test"`)
	require.Contains(t, w.Body.String(), `"db_cname_target":""`)

	// 5. CWE-863: ActivateDomain rejects unverified domain 10, activates dns_verified domain 11
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/admin/subsites/1/domains/10/activate", nil))
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "SUBSITE_DOMAIN_DNS_NOT_VERIFIED")

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/admin/subsites/1/domains/11/activate", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"status":"active"`)
	require.Contains(t, w.Body.String(), `"cert_status":"pending_cert"`)

	// 6. Server-side awaiting_domains filter and GetConfig awaiting_domains_count
	repo.subsites[2] = &service.Subsite{ID: 2, OwnerUserID: 89, Status: service.SubsiteStatusActive, SiteName: "Gamma"}
	repo.wallets[2] = service.SubsiteWallet{SubsiteID: 2}
	repo.domains[12] = &service.SubsiteDomain{ID: 12, SubsiteID: 2, Domain: "gamma.example.test", Status: service.SubsiteDomainStatusDNSVerified, CertStatus: service.SubsiteCertStatusPendingDNS, DNSVerifiedAt: &verifiedAt}

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/subsites/config", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"awaiting_domains_count":1`)

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/subsites?awaiting_domains=true", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"site_name":"Gamma"`)
	require.NotContains(t, w.Body.String(), `"site_name":"Beta"`)

	// 7. GetConfig returns error instead of HTTP 200 empty db_cname_target when settings store fails
	subsiteSvc.InvalidateLocalCaches()
	settingRepo.mu.Lock()
	settingRepo.readErr = errors.New("db timeout")
	settingRepo.mu.Unlock()
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/subsites/config", nil))
	require.NotEqual(t, http.StatusOK, w.Code)
}

func TestAdminSubsiteHandler_UpdatePolicy_SiteNameUpdateAndValidation(t *testing.T) {
	repo := &fakeAdminSubsiteRepo{
		subsites: map[int64]*service.Subsite{
			1: {
				ID:                   1,
				OwnerUserID:          88,
				Status:               service.SubsiteStatusActive,
				SiteName:             "Initial Name",
				RebateMode:           service.SubsiteRebateModeSpreadOnly,
				MaxMarkupRatio:       3.0,
				CommissionFreezeDays: 7,
			},
		},
		domains:    map[int64]*service.SubsiteDomain{},
		wallets:    map[int64]service.SubsiteWallet{1: {SubsiteID: 1}},
		userCounts: map[int64]int64{1: 0},
	}

	subsiteSvc := service.NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subsiteSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := NewSubsiteHandler(consoleSvc)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	g := r.Group("/api/v1/admin/subsites", func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
		c.Next()
	})
	g.PUT("/:id/policy", h.UpdatePolicy)

	// 1. Omitting site_name keeps the existing name intact
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/admin/subsites/1/policy", bytes.NewBufferString(`{"rebate_mode":"hybrid","max_markup_ratio":4,"commission_freeze_days":10}`)))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"site_name":"Initial Name"`)
	require.Contains(t, w.Body.String(), `"rebate_mode":"hybrid"`)

	// 2. Providing whitespace-only or HTML-only site_name is rejected
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/admin/subsites/1/policy", bytes.NewBufferString(`{"site_name":"   "}`)))
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "SUBSITE_NAME_REQUIRED")
	require.Equal(t, "Initial Name", repo.subsites[1].SiteName)

	// 3. Providing a valid site_name trims/sanitizes, persists, and records audit detail
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/admin/subsites/1/policy", bytes.NewBufferString(`{"site_name":"  <b>星河分站</b>  ","rebate_mode":"spread_only","max_markup_ratio":3.5,"commission_freeze_days":5,"auto_approve_domains":true}`)))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"site_name":"星河分站"`)
	require.Equal(t, "星河分站", repo.subsites[1].SiteName)
	require.True(t, repo.subsites[1].AutoApproveDomains)
	require.NotEmpty(t, repo.auditLogs)
	lastAudit := repo.auditLogs[len(repo.auditLogs)-1]
	require.Equal(t, "admin.subsite.policy.update", lastAudit.Action)
	require.Equal(t, "星河分站", lastAudit.DetailJSON["site_name"])
}

func TestAdminSubsiteHandler_SelfApplyConfigAndApplicationReview(t *testing.T) {
	now := time.Now().UTC()
	userRepo := &fakeAdminUserRepo{
		users: map[int64]*service.User{
			88: {ID: 88, Email: "owner88@example.test", Status: service.StatusActive, Balance: 112},
			89: {ID: 89, Email: "owner89@example.test", Status: service.StatusActive, Balance: 20},
			90: {ID: 90, Email: "owner90@example.test", Status: service.StatusActive, Balance: 12},
			91: {ID: 91, Email: "owner91@example.test", Status: service.StatusDisabled, Balance: 12},
		},
	}
	repo := &fakeAdminSubsiteRepo{
		subsites:   map[int64]*service.Subsite{},
		domains:    map[int64]*service.SubsiteDomain{},
		wallets:    map[int64]service.SubsiteWallet{},
		userCounts: map[int64]int64{},
		userRepo:   userRepo,
		applications: map[int64]*service.SubsiteApplication{
			1: {ID: 1, UserID: 88, UserEmail: "owner88@example.test", SiteName: "AppOne", ApplyReason: "Reason 1", Status: service.SubsiteApplicationStatusPending, QualificationType: service.SubsiteQualificationBalanceFee, FeeAmount: 188, CreatedAt: now, UpdatedAt: now},
			2: {ID: 2, UserID: 89, UserEmail: "owner89@example.test", SiteName: "AppTwo", ApplyReason: "Reason 2", Status: service.SubsiteApplicationStatusPending, QualificationType: service.SubsiteQualificationBalanceFee, FeeAmount: 188, CreatedAt: now, UpdatedAt: now},
			3: {ID: 3, UserID: 90, UserEmail: "owner90@example.test", SiteName: "AppThree", ApplyReason: "Reason 3", Status: service.SubsiteApplicationStatusPending, QualificationType: service.SubsiteQualificationCumulativeRecharge, FeeAmount: 0, CreatedAt: now, UpdatedAt: now},
			4: {ID: 4, UserID: 91, UserEmail: "owner91@example.test", SiteName: "AppFour", ApplyReason: "Reason 4", Status: service.SubsiteApplicationStatusPending, QualificationType: service.SubsiteQualificationCumulativeRecharge, FeeAmount: 0, CreatedAt: now, UpdatedAt: now},
		},
	}
	settingRepo := &fakeAdminSettingRepo{values: map[string]string{
		service.SettingKeySubsiteCnameTarget: "edge.example.test",
	}}
	cfg := &config.Config{}
	settingSvc := service.NewSettingService(settingRepo, cfg)
	subSvc := service.NewSubsiteService(repo, cfg, settingSvc, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subSvc, userRepo, nil, nil, nil, nil, nil, nil, nil, settingSvc)
	h := NewSubsiteHandler(consoleSvc)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	g := r.Group("/api/v1/admin/subsites", func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
		c.Next()
	})
	g.GET("/config", h.GetConfig)
	g.PUT("/config", h.UpdateConfig)
	g.GET("/applications", h.ListApplications)
	g.POST("/applications/:id/approve", h.ApproveApplication)
	g.POST("/applications/:id/reject", h.RejectApplication)
	g.POST("/applications/:id/close", h.CloseApplication)

	// 1. GET /config exposes self-apply defaults alongside cname_target.
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/subsites/config", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"self_apply_enabled":true`)
	require.Contains(t, w.Body.String(), `"min_total_recharged":1000`)
	require.Contains(t, w.Body.String(), `"balance_fee":188`)

	// 2. PUT /config rejects invalid balance_fee before mutating cname_target.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/admin/subsites/config", bytes.NewBufferString(`{"cname_target":"changed.example.test","balance_fee":-5}`)))
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Equal(t, "edge.example.test", settingRepo.values[service.SettingKeySubsiteCnameTarget])

	// 3. PUT /config updates self-apply config without touching cname_target.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/admin/subsites/config", bytes.NewBufferString(`{"self_apply_enabled":false,"min_total_recharged":2000,"balance_fee":99}`)))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"cname_target":"edge.example.test"`)
	require.Contains(t, w.Body.String(), `"self_apply_enabled":false`)
	require.Contains(t, w.Body.String(), `"min_total_recharged":2000`)
	require.Contains(t, w.Body.String(), `"balance_fee":99`)

	// 4. GET /applications lists pending applications.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/subsites/applications?status=pending", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"AppOne"`)
	require.Contains(t, w.Body.String(), `"Reason 1"`)

	// 5. Reject requires non-empty sanitized reason; valid reject refunds fee once & writes NO subsite_audit_logs.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/admin/subsites/applications/1/reject", bytes.NewBufferString(`{"reason":"<b></b>"}`)))
	require.Equal(t, http.StatusBadRequest, w.Code)

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/admin/subsites/applications/1/reject", bytes.NewBufferString(`{"reason":"资质不足"}`)))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"status":"rejected"`)
	require.InDelta(t, 300.0, userRepo.users[88].Balance, 1e-9)
	require.Empty(t, repo.auditLogs, "reject must not write subsite_audit_logs with subsite_id=0")

	// Second reject/close returns 409 without double-refund.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/admin/subsites/applications/1/close", bytes.NewBufferString(`{"reason":"再次关闭"}`)))
	require.Equal(t, http.StatusConflict, w.Code)
	require.InDelta(t, 300.0, userRepo.users[88].Balance, 1e-9)

	// 6. Close refunds fee once & writes NO subsite_audit_logs.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/admin/subsites/applications/2/close", bytes.NewBufferString(`{"reason":"管理员关闭"}`)))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"status":"closed"`)
	require.InDelta(t, 208.0, userRepo.users[89].Balance, 1e-9)
	require.Empty(t, repo.auditLogs)

	// 7. Approve rejects malformed JSON body without mutating application or creating subsite.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/admin/subsites/applications/3/approve", bytes.NewBufferString(`{"note":{}}`)))
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "INVALID_REQUEST")
	require.Empty(t, repo.subsites)

	// Valid approve creates active subsite and writes subsite_audit_logs with real subsite_id > 0.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/admin/subsites/applications/3/approve", bytes.NewBufferString(`{"note":"欢迎"}`)))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"status":"approved"`)
	require.Len(t, repo.auditLogs, 1)
	require.Greater(t, repo.auditLogs[0].SubsiteID, int64(0))
	require.Equal(t, "admin.subsite_application.approve", repo.auditLogs[0].Action)

	// 8. Approve for disabled user returns 403 USER_NOT_ACTIVE without creating subsite.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/admin/subsites/applications/4/approve", bytes.NewBufferString(`{"note":"deny"}`)))
	require.Equal(t, http.StatusForbidden, w.Code)
	require.Contains(t, w.Body.String(), "USER_NOT_ACTIVE")
	require.Len(t, repo.subsites, 1)

	// 9. PUT /config write error leaves all fields unchanged (atomic SetMultiple).
	settingRepo.mu.Lock()
	settingRepo.writeErr = errors.New("write failed")
	settingRepo.mu.Unlock()
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/admin/subsites/config", bytes.NewBufferString(`{"cname_target":"new-edge.example.test","self_apply_enabled":true,"balance_fee":300}`)))
	require.NotEqual(t, http.StatusOK, w.Code)
	require.Equal(t, "edge.example.test", settingRepo.values[service.SettingKeySubsiteCnameTarget])
	require.Equal(t, "false", settingRepo.values[service.SettingKeySubsiteSelfApplyEnabled])
	require.Equal(t, "99", settingRepo.values[service.SettingKeySubsiteApplyBalanceFee])
}

func TestSubsiteHandler_Config_WildcardBaseDomainsValidationAndPersistence(t *testing.T) {
	settingRepo := &fakeAdminSettingRepo{
		values: map[string]string{
			service.SettingKeyFrontendURL: "https://main.brand.com",
		},
	}
	cfg := &config.Config{}
	cfg.Server.FrontendURL = "https://main.brand.com"
	cfg.Subsite.CnameTarget = "edge.neutral-edge.net"
	settingSvc := service.NewSettingService(settingRepo, cfg)
	repo := &fakeAdminSubsiteRepo{
		subsites: map[int64]*service.Subsite{},
		domains:  map[int64]*service.SubsiteDomain{},
		wallets:  map[int64]service.SubsiteWallet{},
	}
	subsiteSvc := service.NewSubsiteService(repo, cfg, settingSvc, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subsiteSvc, nil, nil, nil, nil, nil, nil, nil, nil, settingSvc)
	h := NewSubsiteHandler(consoleSvc)
	gin.SetMode(gin.TestMode)
	r := gin.New()
	g := r.Group("/api/v1/admin/subsites", func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
		c.Next()
	})
	g.GET("/config", h.GetConfig)
	g.PUT("/config", h.UpdateConfig)

	// Rejects main-site root / subdomain overlap.
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/admin/subsites/config", bytes.NewBufferString(`{"wildcard_base_domains":["sites.brand.com"]}`)))
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "SUBSITE_WILDCARD_BASE_DOMAIN_MAIN_SITE")

	// Saves neutral isolated wildcard base domain + quota.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/admin/subsites/config", bytes.NewBufferString(`{"wildcard_base_domains":["sites.neutral-sub.net"],"wildcard_max_per_subsite":2}`)))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"wildcard_base_domains":["sites.neutral-sub.net"]`)
	require.Contains(t, w.Body.String(), `"wildcard_max_per_subsite":2`)

	// GET /config returns persisted values.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/subsites/config", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"wildcard_base_domains":["sites.neutral-sub.net"]`)
	require.Contains(t, w.Body.String(), `"wildcard_max_per_subsite":2`)

	// Rejects reserved prefix for unconfigured base domain.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/admin/subsites/config", bytes.NewBufferString(`{"wildcard_reserved_prefixes":{"unconfigured.net":["shop"]}}`)))
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "INVALID_WILDCARD_RESERVED_PREFIXES")

	// Saves per-base reserved prefixes (normalized lowercase & deduped) and echoes them on GET.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/admin/subsites/config", bytes.NewBufferString(`{"wildcard_reserved_prefixes":{"sites.neutral-sub.net":["Shop","shop","vip"]}}`)))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"wildcard_reserved_prefixes":{"sites.neutral-sub.net":["shop","vip"]}`)

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/subsites/config", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"wildcard_reserved_prefixes":{"sites.neutral-sub.net":["shop","vip"]}`)
}

func TestSubsiteHandler_UpdatePolicy_TogglesAllowOnlineBalanceClawback(t *testing.T) {
	now := time.Now().UTC()
	repo := &fakeAdminSubsiteRepo{
		subsites: map[int64]*service.Subsite{
			10: {
				ID:                         10,
				OwnerUserID:                100,
				Status:                     service.SubsiteStatusActive,
				SiteName:                   "Alpha Cloud",
				RebateMode:                 service.SubsiteRebateModeHybrid,
				MaxMarkupRatio:             3,
				CommissionFreezeDays:       7,
				AllowOnlineBalanceClawback: false,
				CreatedAt:                  now,
				UpdatedAt:                  now,
			},
		},
		domains: map[int64]*service.SubsiteDomain{},
		wallets: map[int64]service.SubsiteWallet{10: {SubsiteID: 10}},
	}
	cfg := &config.Config{}
	subsiteSvc := service.NewSubsiteService(repo, cfg, nil, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subsiteSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := NewSubsiteHandler(consoleSvc)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	g := r.Group("/api/v1/admin/subsites", func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
		c.Next()
	})
	g.PUT("/:id/policy", h.UpdatePolicy)

	// Enable switch -> persisted & echoed in DTO + audit log.
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/subsites/10/policy", bytes.NewBufferString(`{"allow_online_balance_clawback":true}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"allow_online_balance_clawback":true`)
	require.True(t, repo.subsites[10].AllowOnlineBalanceClawback)
	require.NotEmpty(t, repo.auditLogs)
	detailRaw, err := json.Marshal(repo.auditLogs[len(repo.auditLogs)-1].DetailJSON)
	require.NoError(t, err)
	require.Contains(t, string(detailRaw), `"allow_online_balance_clawback":true`)

	// Disable switch -> reverts to false.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/v1/admin/subsites/10/policy", bytes.NewBufferString(`{"allow_online_balance_clawback":false}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"allow_online_balance_clawback":false`)
	require.False(t, repo.subsites[10].AllowOnlineBalanceClawback)
}

func TestSubsiteHandler_Config_DefaultRebateModeAndFreezeDays(t *testing.T) {
	settingRepo := &fakeAdminSettingRepo{values: map[string]string{}}
	cfg := &config.Config{}
	settingSvc := service.NewSettingService(settingRepo, cfg)
	userRepo := &fakeAdminUserRepo{
		users: map[int64]*service.User{
			201: {ID: 201, Email: "u201@example.test", Status: service.StatusActive},
			202: {ID: 202, Email: "u202@example.test", Status: service.StatusActive},
			203: {ID: 203, Email: "u203@example.test", Status: service.StatusActive},
		},
	}
	repo := &fakeAdminSubsiteRepo{
		subsites: map[int64]*service.Subsite{},
		domains:  map[int64]*service.SubsiteDomain{},
		wallets:  map[int64]service.SubsiteWallet{},
		userRepo: userRepo,
		applications: map[int64]*service.SubsiteApplication{
			11: {ID: 11, UserID: 203, SiteName: "PendingPartner", Status: service.SubsiteApplicationStatusPending},
		},
	}
	subsiteSvc := service.NewSubsiteService(repo, cfg, settingSvc, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subsiteSvc, userRepo, nil, nil, nil, nil, nil, nil, nil, settingSvc)
	h := NewSubsiteHandler(consoleSvc)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	g := r.Group("/api/v1/admin/subsites", func(c *gin.Context) {
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
		c.Next()
	})
	g.GET("/config", h.GetConfig)
	g.PUT("/config", h.UpdateConfig)
	g.POST("", h.Create)
	g.POST("/applications/:id/approve", h.ApproveApplication)

	// 1. Default GET /config returns hybrid and 7 days.
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/admin/subsites/config", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"default_rebate_mode":"hybrid"`)
	require.Contains(t, w.Body.String(), `"default_commission_freeze_days":7`)

	// 2. Reject invalid enum, negative/over-limit freeze days, and non-integer freeze days.
	for _, tc := range []struct {
		body string
		code string
	}{
		{`{"default_rebate_mode":"bogus"}`, "INVALID_DEFAULT_REBATE_MODE"},
		{`{"default_rebate_mode":""}`, "INVALID_DEFAULT_REBATE_MODE"},
		{`{"default_commission_freeze_days":-1}`, "INVALID_DEFAULT_FREEZE_DAYS"},
		{`{"default_commission_freeze_days":366}`, "INVALID_DEFAULT_FREEZE_DAYS"},
		{`{"default_commission_freeze_days":1.5}`, "INVALID_REQUEST"},
	} {
		w = httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/subsites/config", bytes.NewBufferString(tc.body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusBadRequest, w.Code, tc.body)
		require.Contains(t, w.Body.String(), tc.code, tc.body)
	}

	// 3. Persist valid defaults (spread_only, 14) and confirm GET returns them.
	w = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/admin/subsites/config", bytes.NewBufferString(`{"default_rebate_mode":"spread_only","default_commission_freeze_days":14}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"default_rebate_mode":"spread_only"`)
	require.Contains(t, w.Body.String(), `"default_commission_freeze_days":14`)
	require.Equal(t, "spread_only", settingRepo.values[service.SettingKeySubsiteDefaultRebateMode])
	require.Equal(t, "14", settingRepo.values[service.SettingKeySubsiteDefaultCommissionFreezeDays])

	// 4. POST /admin/subsites omitting policy fields applies global defaults.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/admin/subsites", bytes.NewBufferString(`{"owner_user_id":201,"site_name":"DefaultSub"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"rebate_mode":"spread_only"`)
	require.Contains(t, w.Body.String(), `"commission_freeze_days":14`)

	// 5. Explicit values override defaults (including 0 days).
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/admin/subsites", bytes.NewBufferString(`{"owner_user_id":202,"site_name":"OverrideSub","rebate_mode":"hybrid","commission_freeze_days":0}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"rebate_mode":"hybrid"`)
	require.Contains(t, w.Body.String(), `"commission_freeze_days":0`)

	// 6. Manual approval applies saved defaults.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/admin/subsites/applications/11/approve", bytes.NewBufferString(`{"note":"ok"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"rebate_mode":"spread_only"`)
	require.Contains(t, w.Body.String(), `"commission_freeze_days":14`)
}

func TestToAdminSubsiteItemDTO_ExposesPaidWithdrawnAndClawbackDeducted(t *testing.T) {
	h := &SubsiteHandler{}
	dto := h.toAdminSubsiteItemDTO(service.AdminSubsiteDetailView{
		Subsite: service.Subsite{
			ID:          37,
			OwnerUserID: 288,
			Status:      service.SubsiteStatusActive,
			SiteName:    "Subsite 37",
			RebateMode:  service.SubsiteRebateModeHybrid,
		},
		Wallet: service.SubsiteWallet{
			SubsiteID:           37,
			AvailableCommission: 10.0,
			TotalEarned:         10.84,
			TotalWithdrawn:      0.84,
			PaidWithdrawn:       0.0,
			ClawbackDeducted:    0.84,
		},
	}, "cname.example.test")
	require.InDelta(t, 0.84, dto.TotalWithdrawn, 1e-9)
	require.InDelta(t, 0.0, dto.PaidWithdrawn, 1e-9)
	require.InDelta(t, 0.84, dto.ClawbackDeducted, 1e-9)
}
