//go:build unit

package handler

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/service/announcement"
	"github.com/Wei-Shaw/sub2api/internal/service/email"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

type fakeConsoleSubsiteRepo struct {
	service.SubsiteRepository
	mu                     sync.Mutex
	subsites               map[int64]*service.Subsite
	domains                map[int64]*service.SubsiteDomain
	distGroups             []service.SubsiteDistributableGroup
	groupConfigs           map[int64]service.SubsiteGroupConfig
	subUsers               map[int64]*service.SubsiteUserSummary
	wallets                map[int64]*service.SubsiteWallet
	redeemCodes            []service.SubsiteRedeemCodeSummary
	auditLogs              []service.SubsiteAuditLog
	issuedCodes            []service.RedeemCode
	summary                *service.SubsiteDashboardSummary
	dailyTrend             []service.SubsiteUsageDaily
	openTickets            int64
	ownerRates             map[int64]map[int64]float64
	toggleHistory          []service.SubsiteGroupToggleHistoryEntry
	toggleHistorySubsiteID int64
	toggleHistoryFilter    service.SubsiteGroupToggleHistoryFilter
}

func (r *fakeConsoleSubsiteRepo) ListSubsiteGroupToggleHistory(
	_ context.Context,
	subsiteID int64,
	filter service.SubsiteGroupToggleHistoryFilter,
) ([]service.SubsiteGroupToggleHistoryEntry, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.toggleHistorySubsiteID = subsiteID
	r.toggleHistoryFilter = filter
	return append([]service.SubsiteGroupToggleHistoryEntry(nil), r.toggleHistory...), &pagination.PaginationResult{
		Total:    int64(len(r.toggleHistory)),
		Page:     filter.Page,
		PageSize: filter.PageSize,
	}, nil
}

func (r *fakeConsoleSubsiteRepo) GetUserGroupRateMultipliers(_ context.Context, userID int64) (map[int64]float64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[int64]float64)
	for gid, rate := range r.ownerRates[userID] {
		out[gid] = rate
	}
	return out, nil
}

func (r *fakeConsoleSubsiteRepo) GetSubsiteByID(_ context.Context, id int64) (*service.Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if s, ok := r.subsites[id]; ok {
		cp := *s
		return &cp, nil
	}
	return nil, service.ErrSubsiteNotFound
}

func (r *fakeConsoleSubsiteRepo) GetSubsiteByOwnerUserID(_ context.Context, ownerUserID int64) (*service.Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, s := range r.subsites {
		if s.OwnerUserID == ownerUserID {
			cp := *s
			return &cp, nil
		}
	}
	return nil, service.ErrSubsiteNotFound
}

func (r *fakeConsoleSubsiteRepo) EnsureWallet(_ context.Context, subsiteID int64) (*service.SubsiteWallet, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if w, ok := r.wallets[subsiteID]; ok {
		cp := *w
		return &cp, nil
	}
	w := &service.SubsiteWallet{SubsiteID: subsiteID}
	r.wallets[subsiteID] = w
	cp := *w
	return &cp, nil
}

func (r *fakeConsoleSubsiteRepo) GetWalletBySubsiteID(ctx context.Context, subsiteID int64) (*service.SubsiteWallet, error) {
	return r.EnsureWallet(ctx, subsiteID)
}

func (r *fakeConsoleSubsiteRepo) GetDashboardSummary(_ context.Context, subsiteID int64, _ time.Time) (*service.SubsiteDashboardSummary, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.summary != nil {
		cp := *r.summary
		return &cp, nil
	}
	return &service.SubsiteDashboardSummary{SubsiteID: subsiteID}, nil
}

func (r *fakeConsoleSubsiteRepo) QueryUsageDaily(_ context.Context, _ int64, _, _ time.Time) ([]service.SubsiteUsageDaily, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]service.SubsiteUsageDaily(nil), r.dailyTrend...), nil
}

func (r *fakeConsoleSubsiteRepo) ListDomainsBySubsiteID(_ context.Context, subsiteID int64) ([]service.SubsiteDomain, error) {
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

func (r *fakeConsoleSubsiteRepo) GetDomainByID(_ context.Context, id int64) (*service.SubsiteDomain, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if d, ok := r.domains[id]; ok {
		cp := *d
		return &cp, nil
	}
	return nil, service.ErrSubsiteDomainNotFound
}

func (r *fakeConsoleSubsiteRepo) CreateDomain(_ context.Context, dom *service.SubsiteDomain) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.domains == nil {
		r.domains = map[int64]*service.SubsiteDomain{}
	}
	for _, existing := range r.domains {
		if existing.Domain == dom.Domain {
			return service.ErrSubsiteDomainExists
		}
	}
	if dom.ID == 0 {
		var maxID int64
		for id := range r.domains {
			if id > maxID {
				maxID = id
			}
		}
		dom.ID = maxID + 1
	}
	cp := *dom
	r.domains[dom.ID] = &cp
	return nil
}

func (r *fakeConsoleSubsiteRepo) GetPrimaryActiveDomain(_ context.Context, subsiteID int64) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, d := range r.domains {
		if d.SubsiteID == subsiteID && d.Status == service.SubsiteDomainStatusActive {
			return d.Domain, nil
		}
	}
	return "", service.ErrSubsiteDomainNotFound
}

func (r *fakeConsoleSubsiteRepo) UpdateDomainDNSVerified(_ context.Context, domainID int64, verifiedAt time.Time, status string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if d, ok := r.domains[domainID]; ok {
		t := verifiedAt
		d.DNSVerifiedAt = &t
		d.Status = status
	}
	return nil
}

func (r *fakeConsoleSubsiteRepo) UpdateDomainCertStatus(_ context.Context, domainID int64, certStatus, lastError string, checkedAt time.Time, status string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if d, ok := r.domains[domainID]; ok {
		t := checkedAt
		d.CertStatus = certStatus
		d.CertLastError = lastError
		d.CertCheckedAt = &t
		d.Status = status
	}
	return nil
}

func (r *fakeConsoleSubsiteRepo) UpdateDomainCertStatusIfActive(_ context.Context, domainID int64, certStatus, lastError string, checkedAt time.Time) (bool, error) {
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

func (r *fakeConsoleSubsiteRepo) CountDomainsByStatus(_ context.Context, status string) (int64, error) {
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

func (r *fakeConsoleSubsiteRepo) SetPrimaryDomain(_ context.Context, subsiteID, domainID int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, d := range r.domains {
		if d.SubsiteID == subsiteID {
			d.IsPrimary = d.ID == domainID
		}
	}
	return nil
}

func (r *fakeConsoleSubsiteRepo) GetGroupConfig(_ context.Context, _, groupID int64) (*service.SubsiteGroupConfig, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if cfg, ok := r.groupConfigs[groupID]; ok {
		cp := cfg
		return &cp, nil
	}
	return nil, service.ErrSubsiteNotFound
}

func (r *fakeConsoleSubsiteRepo) UpsertGroupDisplay(_ context.Context, subsiteID, groupID int64, patch service.SubsiteGroupDisplayPatch, defaultRateMultiplier float64) (*service.SubsiteGroupConfig, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.groupConfigs == nil {
		r.groupConfigs = map[int64]service.SubsiteGroupConfig{}
	}
	now := time.Now().UTC()
	if existing, ok := r.groupConfigs[groupID]; ok {
		if patch.DisplayName != nil {
			existing.DisplayName = *patch.DisplayName
		}
		if patch.Description != nil {
			existing.Description = *patch.Description
		}
		if patch.HideDescription != nil {
			existing.HideDescription = *patch.HideDescription
		}
		if patch.CCSPreferredModel != nil {
			existing.CCSPreferredModel = *patch.CCSPreferredModel
		}
		existing.UpdatedAt = now
		r.groupConfigs[groupID] = existing
		cp := existing
		return &cp, nil
	}
	created := service.SubsiteGroupConfig{
		SubsiteID:      subsiteID,
		GroupID:        groupID,
		Enabled:        false,
		RateMultiplier: defaultRateMultiplier,
		SortOrder:      0,
		CreatedAt:      now,
		UpdatedAt:      now,
	}
	if patch.DisplayName != nil {
		created.DisplayName = *patch.DisplayName
	}
	if patch.Description != nil {
		created.Description = *patch.Description
	}
	if patch.HideDescription != nil {
		created.HideDescription = *patch.HideDescription
	}
	if patch.CCSPreferredModel != nil {
		created.CCSPreferredModel = *patch.CCSPreferredModel
	}
	r.groupConfigs[groupID] = created
	cp := created
	return &cp, nil
}

func (r *fakeConsoleSubsiteRepo) ListEnabledGroupConfigsBySubsiteID(_ context.Context, _ int64) ([]service.SubsiteGroupConfig, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var out []service.SubsiteGroupConfig
	for _, cfg := range r.groupConfigs {
		if cfg.Enabled {
			out = append(out, cfg)
		}
	}
	return out, nil
}

func (r *fakeConsoleSubsiteRepo) ListGroupConfigsBySubsiteID(_ context.Context, _ int64) ([]service.SubsiteGroupConfig, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]service.SubsiteGroupConfig, 0, len(r.groupConfigs))
	for _, cfg := range r.groupConfigs {
		out = append(out, cfg)
	}
	return out, nil
}

func (r *fakeConsoleSubsiteRepo) ListDistributableGroups(_ context.Context) ([]service.SubsiteDistributableGroup, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]service.SubsiteDistributableGroup(nil), r.distGroups...), nil
}

func (r *fakeConsoleSubsiteRepo) UpsertGroupConfig(_ context.Context, cfg *service.SubsiteGroupConfig) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.groupConfigs == nil {
		r.groupConfigs = map[int64]service.SubsiteGroupConfig{}
	}
	cfg.UpdatedAt = time.Now().UTC()
	r.groupConfigs[cfg.GroupID] = *cfg
	return nil
}

func (r *fakeConsoleSubsiteRepo) CountOpenSubsiteTickets(_ context.Context, _ int64) (int64, error) {
	return r.openTickets, nil
}

func (r *fakeConsoleSubsiteRepo) GetSubsiteUserByID(_ context.Context, subsiteID, userID int64) (*service.SubsiteUserSummary, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	u, ok := r.subUsers[userID]
	if !ok || u.SubsiteID != subsiteID {
		return nil, service.ErrSubsiteUserNotMember
	}
	cp := *u
	return &cp, nil
}

func (r *fakeConsoleSubsiteRepo) CreateAuditLog(_ context.Context, entry *service.SubsiteAuditLog) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.auditLogs = append(r.auditLogs, *entry)
	return nil
}

func (r *fakeConsoleSubsiteRepo) UpdateSubsiteBranding(_ context.Context, id int64, input service.SubsiteBrandUpdateInput) (*service.Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	s, ok := r.subsites[id]
	if !ok {
		return nil, service.ErrSubsiteNotFound
	}
	if input.SiteName != nil {
		s.SiteName = *input.SiteName
	}
	if input.ShowRateChangeHints != nil {
		v := *input.ShowRateChangeHints
		s.ShowRateChangeHints = &v
	}
	cp := *s
	return &cp, nil
}

func (r *fakeConsoleSubsiteRepo) IssueSubsiteRedeemCodesAtomic(_ context.Context, input service.SubsiteIssueRedeemCodesInput) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for i := range input.Codes {
		input.Codes[i].ID = int64(i + 1)
		input.Codes[i].CreatedAt = time.Now().UTC()
		r.issuedCodes = append(r.issuedCodes, input.Codes[i])
		prefix := input.Codes[i].Code
		if len(prefix) > 8 {
			prefix = prefix[:8]
		}
		r.redeemCodes = append(r.redeemCodes, service.SubsiteRedeemCodeSummary{
			ID:         input.Codes[i].ID,
			CodePrefix: prefix,
			Value:      input.Codes[i].Value,
			Status:     service.StatusUnused,
			SubsiteID:  input.SubsiteID,
			CreatedAt:  input.Codes[i].CreatedAt,
		})
	}
	return nil
}

func (r *fakeConsoleSubsiteRepo) ListSubsiteRedeemCodes(_ context.Context, _ int64, filter service.SubsiteRedeemCodeFilter) ([]service.SubsiteRedeemCodeSummary, *pagination.PaginationResult, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]service.SubsiteRedeemCodeSummary(nil), r.redeemCodes...), &pagination.PaginationResult{
		Total: int64(len(r.redeemCodes)), Page: filter.Page, PageSize: filter.PageSize, Pages: 1,
	}, nil
}

type fakeConsoleUserRepo struct {
	service.UserRepository
	users map[int64]*service.User
}

func (r *fakeConsoleUserRepo) GetByID(_ context.Context, id int64) (*service.User, error) {
	if u, ok := r.users[id]; ok {
		cp := *u
		return &cp, nil
	}
	return nil, service.ErrUserNotFound
}

func (r *fakeConsoleUserRepo) Update(_ context.Context, user *service.User, fields service.UserUpdateFields) error {
	existing, ok := r.users[user.ID]
	if !ok {
		return service.ErrUserNotFound
	}
	if fields.PasswordHash {
		existing.PasswordHash = user.PasswordHash
	}
	return nil
}

type fakeConsoleAPIKeyRepo struct {
	service.APIKeyRepository
	keys map[int64][]service.APIKey
}

func (r *fakeConsoleAPIKeyRepo) ListByUserID(_ context.Context, userID int64, params pagination.PaginationParams, _ service.APIKeyListFilters) ([]service.APIKey, *pagination.PaginationResult, error) {
	items := append([]service.APIKey(nil), r.keys[userID]...)
	return items, &pagination.PaginationResult{Total: int64(len(items)), Page: params.Page, PageSize: params.PageSize, Pages: 1}, nil
}

type fakeConsoleAnnouncementRepo struct {
	announcement.AnnouncementRepository
	items map[int64]*announcement.Announcement
}

func (r *fakeConsoleAnnouncementRepo) GetByID(_ context.Context, id int64) (*announcement.Announcement, error) {
	if a, ok := r.items[id]; ok {
		cp := *a
		return &cp, nil
	}
	return nil, announcement.ErrAnnouncementNotFound
}

func (r *fakeConsoleAnnouncementRepo) Update(_ context.Context, a *announcement.Announcement) error {
	cp := *a
	r.items[a.ID] = &cp
	return nil
}

func (r *fakeConsoleAnnouncementRepo) Delete(_ context.Context, id int64) error {
	delete(r.items, id)
	return nil
}

type fakeConsoleDNSResolver struct {
	txt   map[string][]string
	cname map[string]string
}

func (d *fakeConsoleDNSResolver) LookupTXT(_ context.Context, host string) ([]string, error) {
	if vals, ok := d.txt[host]; ok {
		return vals, nil
	}
	return d.txt[strings.ToLower(strings.TrimSuffix(host, "."))], nil
}

func (d *fakeConsoleDNSResolver) LookupCNAME(_ context.Context, host string) (string, error) {
	if val, ok := d.cname[host]; ok {
		return val, nil
	}
	return d.cname[strings.ToLower(strings.TrimSuffix(host, "."))], nil
}

func mountSubsiteAdminTestRouter(h *SubsiteAdminHandler, subsite *service.Subsite) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	g := r.Group("/api/v1/subsite-admin", func(c *gin.Context) {
		c.Set(string(middleware2.ContextKeyUser), middleware2.AuthSubject{UserID: subsite.OwnerUserID})
		c.Set(middleware2.ContextKeySubsiteOwnerSubsite, subsite)
		c.Next()
	})
	g.GET("/overview", h.GetOverview)
	g.GET("/brand", h.GetBrand)
	g.PUT("/brand", h.UpdateBrand)
	g.GET("/domains", h.ListDomains)
	g.POST("/domains", h.AddDomain)
	g.POST("/domains/wildcard", h.ClaimWildcardDomain)
	g.POST("/domains/:id/primary", h.SetPrimaryDomain)
	g.POST("/domains/:id/verify-dns", h.VerifyDomainDNS)
	g.POST("/domains/:id/check-cname", h.CheckDomainCNAME)
	g.POST("/domains/:id/check-https", h.CheckDomainHTTPS)
	g.GET("/groups", h.ListGroups)
	g.GET("/groups/toggle-history", h.ListGroupToggleHistory)
	g.PUT("/groups/batch", h.BatchUpdateGroups)
	g.PUT("/groups/:group_id", h.UpdateGroup)
	g.GET("/users/:id/api-keys", h.ListUserAPIKeys)
	g.POST("/users/:id/reset-password", h.ResetUserPassword)
	g.POST("/users/:id/disable-and-reclaim", h.DisableUserAndReclaim)
	g.GET("/redeem-codes", h.ListRedeemCodes)
	g.POST("/redeem-codes", h.CreateRedeemCodes)
	g.DELETE("/announcements/:id", h.DeleteAnnouncement)
	g.GET("/tickets/settings", h.GetTicketSettings)
	g.PUT("/tickets/settings", h.UpdateTicketSettings)
	return r
}

func TestSubsiteAdminHandler_OverviewVerifyDNSGroupClampingAPIKeyMaskAndPasswordReset(t *testing.T) {
	subID := int64(10)
	otherSubID := int64(20)
	ownerID := int64(100)
	memberID := int64(101)
	outsiderID := int64(201)

	sub := &service.Subsite{
		ID:                   subID,
		OwnerUserID:          ownerID,
		Status:               service.SubsiteStatusActive,
		SiteName:             "Alpha Relay",
		RebateMode:           service.SubsiteRebateModeSpreadOnly,
		MaxMarkupRatio:       3.0,
		CommissionFreezeDays: 7,
		DailyTransferLimit:   1000,
	}
	floorMin := 1.2
	repo := &fakeConsoleSubsiteRepo{
		subsites: map[int64]*service.Subsite{subID: sub},
		domains: map[int64]*service.SubsiteDomain{
			1: {
				ID:          1,
				SubsiteID:   subID,
				Domain:      "alpha.example.test",
				VerifyToken: "kv-token-1234",
				CertStatus:  service.SubsiteCertStatusPendingDNS,
				Status:      service.SubsiteDomainStatusPendingDNS,
			},
		},
		distGroups: []service.SubsiteDistributableGroup{
			{ID: 5, Name: "Claude Pro", Platform: "anthropic", RateMultiplier: 1.0, SubsiteDistributable: true, SubsiteMinRateMultiplier: &floorMin},
		},
		wallets: map[int64]*service.SubsiteWallet{
			subID: {SubsiteID: subID, FrozenCommission: 12.5, AvailableCommission: 30.0, TotalEarned: 42.5},
		},
		summary: &service.SubsiteDashboardSummary{
			SubsiteID: subID, TotalUsers: 15, ActiveUsers: 12,
			TodayRequests: 100, Last7DaysRequests: 700, Last30DaysRequests: 3000,
		},
		dailyTrend: []service.SubsiteUsageDaily{
			{SubsiteID: subID, BucketDate: time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC), Requests: 100, BilledAmount: 18.5, SpreadAmount: 3.5},
		},
		subUsers: map[int64]*service.SubsiteUserSummary{
			memberID:   {ID: memberID, Email: "member@example.test", SubsiteID: subID, Status: service.StatusActive},
			outsiderID: {ID: outsiderID, Email: "outsider@example.test", SubsiteID: otherSubID, Status: service.StatusActive},
		},
		openTickets: 2,
	}
	userRepo := &fakeConsoleUserRepo{
		users: map[int64]*service.User{
			ownerID:    {ID: ownerID, Email: "owner@example.test", Balance: 250.0, TotpEnabled: true, Role: service.RoleUser},
			memberID:   {ID: memberID, Email: "member@example.test", SubsiteID: &subID, Role: service.RoleUser, Status: service.StatusActive},
			outsiderID: {ID: outsiderID, Email: "outsider@example.test", SubsiteID: &otherSubID, Role: service.RoleUser, Status: service.StatusActive},
		},
	}
	apiKeyRepo := &fakeConsoleAPIKeyRepo{
		keys: map[int64][]service.APIKey{
			memberID: {
				{ID: 55, UserID: memberID, Name: "Prod", Key: "test-key-must-not-leak", KeyPrefix: "tk-12345", Status: service.StatusAPIKeyActive},
			},
		},
	}
	annRepo := &fakeConsoleAnnouncementRepo{
		items: map[int64]*announcement.Announcement{
			90: {ID: 90, SubsiteID: nil, Title: "Main Site Announcement"},
			91: {ID: 91, SubsiteID: &otherSubID, Title: "Other Subsite Announcement"},
			92: {ID: 92, SubsiteID: &subID, Title: "Own Subsite Announcement"},
		},
	}
	annSvc := service.NewAnnouncementService(annRepo, nil, nil, nil)
	dns := &fakeConsoleDNSResolver{txt: map[string][]string{}}
	cfg := &config.Config{}
	cfg.Subsite.CnameTarget = "cname.example.test"

	email.SetSMTPAllowPrivateTargetsForTest(true)
	t.Cleanup(func() { email.SetSMTPAllowPrivateTargetsForTest(false) })
	smtpPort, smtpConns := startHandlerFakeSMTPServer(t)
	emailSettingRepo := &oauthPendingFlowSettingRepoStub{
		values: map[string]string{
			service.SettingKeySMTPHost:     "127.0.0.1",
			service.SettingKeySMTPPort:     strconv.Itoa(smtpPort),
			service.SettingKeySMTPUsername: "subsite-test",
			service.SettingKeySMTPPassword: "subsite-test-pass",
			service.SettingKeySMTPFrom:     "noreply@alpha.example.test",
			service.SettingKeySMTPUseTLS:   "false",
		},
	}
	emailSvc := service.NewEmailService(emailSettingRepo, &waveAEmailCache{})

	subsiteSvc := service.NewSubsiteService(repo, cfg, nil, nil, nil, nil)
	subsiteSvc.SetDNSResolver(dns)
	consoleSvc := service.NewSubsiteConsoleService(subsiteSvc, userRepo, apiKeyRepo, annSvc, nil, emailSvc, nil, nil, nil, nil)
	h := NewSubsiteAdminHandler(consoleSvc)
	r := mountSubsiteAdminTestRouter(h, sub)

	// 1. GET /overview
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/overview", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"owner_balance":250`)
	require.Contains(t, w.Body.String(), `"d7_requests":700`)
	require.Contains(t, w.Body.String(), `"d30_requests":3000`)
	require.Contains(t, w.Body.String(), `"cname_target":"cname.example.test"`)
	require.Contains(t, w.Body.String(), `"two_factor_enabled":true`)
	require.Contains(t, w.Body.String(), `"errored_domains_count":0`)

	// Active domain with cert_status=error increments errored_domains_count; disabled domain is excluded
	repo.domains[2] = &service.SubsiteDomain{
		ID:          2,
		SubsiteID:   subID,
		Domain:      "broken-apex.example",
		VerifyToken: "kv-token-2222",
		CertStatus:  service.SubsiteCertStatusError,
		Status:      service.SubsiteDomainStatusActive,
	}
	repo.domains[3] = &service.SubsiteDomain{
		ID:          3,
		SubsiteID:   subID,
		Domain:      "disabled-apex.example",
		VerifyToken: "kv-token-3333",
		CertStatus:  service.SubsiteCertStatusError,
		Status:      service.SubsiteDomainStatusDisabled,
	}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/overview", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"errored_domains_count":1`)
	delete(repo.domains, 2)
	delete(repo.domains, 3)

	// 2. POST /domains/1/verify-dns -> HTTP 200 verified:false before DNS propagation
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/domains/1/verify-dns", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"verified":false`)

	// After TXT record matches -> HTTP 200 verified:true
	dns.txt["_kedaya-verify.alpha.example.test"] = []string{"kv-token-1234"}
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/domains/1/verify-dns", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"verified":true`)

	// 3. PUT /groups/5 rejects below floor (1.2), accepts rates above old 3x ceiling (3.7 / 10.0) and normal 2.0
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/5", bytes.NewBufferString(`{"enabled":true,"display_name":"Pro","description":"Fast","rate_multiplier":1.1}`)))
	require.Equal(t, http.StatusBadRequest, w.Code)

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/5", bytes.NewBufferString(`{"enabled":true,"display_name":"Pro","description":"Fast","rate_multiplier":10.0}`)))
	require.Equal(t, http.StatusOK, w.Code)

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/5", bytes.NewBufferString(`{"enabled":true,"display_name":"Pro","description":"Fast","rate_multiplier":2.0}`)))
	require.Equal(t, http.StatusOK, w.Code)

	// 3b. PUT /groups/batch enforces floor + distributable guardrails atomically without an upper markup cap
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/batch", bytes.NewBufferString(`{"items":[]}`)))
	require.Equal(t, http.StatusBadRequest, w.Code)

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/batch", bytes.NewBufferString(`{"items":[{"group_id":5,"enabled":true,"display_name":"Pro","rate_multiplier":2.4},{"group_id":99,"enabled":true,"display_name":"NonDist","rate_multiplier":1.5}]}`)))
	require.Equal(t, http.StatusForbidden, w.Code)

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/batch", bytes.NewBufferString(`{"items":[{"group_id":5,"enabled":true,"display_name":"Pro","rate_multiplier":1.1}]}`)))
	require.Equal(t, http.StatusBadRequest, w.Code)

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/batch", bytes.NewBufferString(`{"items":[{"group_id":5,"enabled":true,"display_name":"Pro High","rate_multiplier":15.5}]}`)))
	require.Equal(t, http.StatusOK, w.Code)

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/batch", bytes.NewBufferString(`{"items":[{"group_id":5,"enabled":true,"display_name":"Pro Bulk","description":"Fast","rate_multiplier":2.4,"sort_order":1}]}`)))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"updated_count":1`)
	require.Contains(t, w.Body.String(), `"display_name":"Pro Bulk"`)

	// 4. GET /users/:id/api-keys masks keys & blocks cross-subsite IDOR
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/users/101/api-keys", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"key_masked":"tk-12345****"`)
	require.NotContains(t, w.Body.String(), "test-key-must-not-leak")

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/users/201/api-keys", nil))
	require.Equal(t, http.StatusNotFound, w.Code)

	// 5. POST /users/:id/reset-password rejects temp_password (400), rejects cross-subsite IDOR (404),
	// delivers reset_link via email only with no-store, and NEVER returns TempPassword/ResetURL or writes secrets to audit logs.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/users/101/reset-password", bytes.NewBufferString(`{"mode":"temp_password","reason":"user forgot password"}`)))
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "INVALID_RESET_MODE")
	require.Equal(t, int32(0), smtpConns.Load())

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/users/201/reset-password", bytes.NewBufferString(`{"mode":"reset_link","reason":"support"}`)))
	require.Equal(t, http.StatusNotFound, w.Code)

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/users/101/reset-password", bytes.NewBufferString(`{"mode":"reset_link","reason":"user forgot password"}`)))
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.NotContains(t, w.Body.String(), `"temp_password"`)
	require.NotContains(t, w.Body.String(), `"reset_url"`)
	var resetResp struct {
		Data struct {
			EmailSent       bool `json:"email_sent"`
			SessionsRevoked bool `json:"sessions_revoked"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resetResp))
	require.True(t, resetResp.Data.EmailSent)
	require.True(t, resetResp.Data.SessionsRevoked)
	require.GreaterOrEqual(t, smtpConns.Load(), int32(1))

	// Audit log MUST NOT contain temp_password or reset_url
	auditBytes, err := json.Marshal(repo.auditLogs)
	require.NoError(t, err)
	require.NotContains(t, string(auditBytes), "temp_password")
	require.NotContains(t, string(auditBytes), "reset_url")

	// 6. POST /redeem-codes returns plaintext once & audit scrubbed; GET /redeem-codes returns masked
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/redeem-codes", bytes.NewBufferString(`{"value":10,"count":2,"funding_source":"balance","notes":"promo"}`)))
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.Len(t, repo.issuedCodes, 2)
	require.True(t, strings.HasPrefix(repo.issuedCodes[0].Code, "SUB-"))
	auditBytes, _ = json.Marshal(repo.auditLogs)
	require.NotContains(t, string(auditBytes), repo.issuedCodes[0].Code)

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/redeem-codes", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.NotContains(t, w.Body.String(), repo.issuedCodes[0].Code)
	require.Contains(t, w.Body.String(), "****")

	// 7. Announcements IDOR isolation: cannot delete main-site (90) or other-subsite (91), can delete own (92)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/v1/subsite-admin/announcements/90", nil))
	require.Equal(t, http.StatusNotFound, w.Code)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/v1/subsite-admin/announcements/91", nil))
	require.Equal(t, http.StatusNotFound, w.Code)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodDelete, "/api/v1/subsite-admin/announcements/92", nil))
	require.Equal(t, http.StatusOK, w.Code)
}

type fakeConsoleSettingRepo struct {
	service.SettingRepository
	values map[string]string
}

func (r *fakeConsoleSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	if v, ok := r.values[key]; ok {
		return v, nil
	}
	return "", service.ErrSettingNotFound
}

func (r *fakeConsoleSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func TestSubsiteAdminHandler_CheckCNAMECheckHTTPSAndDBCnameTarget(t *testing.T) {
	subID := int64(10)
	otherSubID := int64(20)
	verifiedAt := time.Now().UTC()
	sub := &service.Subsite{
		ID:                   subID,
		OwnerUserID:          100,
		Status:               service.SubsiteStatusActive,
		SiteName:             "Alpha Relay",
		RebateMode:           service.SubsiteRebateModeSpreadOnly,
		MaxMarkupRatio:       3.0,
		CommissionFreezeDays: 7,
		DailyTransferLimit:   1000,
	}
	repo := &fakeConsoleSubsiteRepo{
		subsites: map[int64]*service.Subsite{subID: sub},
		domains: map[int64]*service.SubsiteDomain{
			1: {
				ID:            1,
				SubsiteID:     subID,
				Domain:        "verified.example.test",
				VerifyToken:   "kv-1",
				DNSVerifiedAt: &verifiedAt,
				CertStatus:    service.SubsiteCertStatusPendingDNS,
				Status:        service.SubsiteDomainStatusDNSVerified,
			},
			2: {
				ID:            2,
				SubsiteID:     subID,
				Domain:        "live.example.com",
				VerifyToken:   "kv-2",
				DNSVerifiedAt: &verifiedAt,
				CertStatus:    service.SubsiteCertStatusPendingCert,
				Status:        service.SubsiteDomainStatusActive,
			},
			3: {
				ID:        3,
				SubsiteID: otherSubID,
				Domain:    "other.example.test",
				Status:    service.SubsiteDomainStatusActive,
			},
		},
		wallets: map[int64]*service.SubsiteWallet{subID: {SubsiteID: subID}},
	}
	settingRepo := &fakeConsoleSettingRepo{
		values: map[string]string{
			service.SettingKeySubsiteCnameTarget: "db-cname.example.test",
		},
	}
	cfg := &config.Config{Subsite: config.SubsiteConfig{CnameTarget: "env-cname.example.test"}}
	settingSvc := service.NewSettingService(settingRepo, cfg)
	dns := &fakeConsoleDNSResolver{
		cname: map[string]string{
			"verified.example.test": "db-cname.example.test.",
		},
	}
	subsiteSvc := service.NewSubsiteService(repo, cfg, settingSvc, nil, nil, nil)
	subsiteSvc.SetDNSResolver(dns)

	mode := "ok"
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if mode == "fail" {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	testClient := srv.Client()
	if tr, ok := testClient.Transport.(*http.Transport); ok {
		cloned := tr.Clone()
		cloned.DialContext = func(dialCtx context.Context, network, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(dialCtx, network, srv.Listener.Addr().String())
		}
		testClient.Transport = cloned
	}
	subsiteSvc.SetHTTPSProbeClient(testClient)

	consoleSvc := service.NewSubsiteConsoleService(subsiteSvc, nil, nil, nil, nil, nil, nil, nil, nil, settingSvc)
	h := NewSubsiteAdminHandler(consoleSvc)
	r := mountSubsiteAdminTestRouter(h, sub)

	// 1. GET /domains reflects DB subsite_cname_target override
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/domains", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"cname_target":"db-cname.example.test"`)

	// 2. POST /domains/1/check-cname -> matched=true against DB target, status stays dns_verified
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/domains/1/check-cname", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"matched":true`)
	require.Contains(t, w.Body.String(), `"target_configured":true`)
	require.Contains(t, w.Body.String(), `"resolved_cname":"db-cname.example.test"`)
	require.Equal(t, service.SubsiteDomainStatusDNSVerified, repo.domains[1].Status)

	// 3. Cross-subsite IDOR blocked on check-cname & check-https
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/domains/3/check-cname", nil))
	require.Equal(t, http.StatusNotFound, w.Code)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/domains/3/check-https", nil))
	require.Equal(t, http.StatusNotFound, w.Code)

	// 4. Inactive domain rejected on check-https (400 SUBSITE_DOMAIN_NOT_ACTIVE)
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/domains/1/check-https", nil))
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "SUBSITE_DOMAIN_NOT_ACTIVE")

	// 5. check-https failure sets cert_status=error; success promotes cert_status=active
	mode = "fail"
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/domains/2/check-https", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"reachable":false`)
	require.Contains(t, w.Body.String(), `"cert_status":"error"`)

	mode = "ok"
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/domains/2/check-https", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"reachable":true`)
	require.Contains(t, w.Body.String(), `"cert_status":"active"`)
	require.Equal(t, service.SubsiteCertStatusActive, repo.domains[2].CertStatus)
}

func TestSubsiteAdminHandler_UpdateGroupDisplayNameOnlyPreservesRateAndFields(t *testing.T) {
	subID := int64(10)
	sub := &service.Subsite{
		ID:                   subID,
		OwnerUserID:          100,
		Status:               service.SubsiteStatusActive,
		SiteName:             "Alpha Relay",
		RebateMode:           service.SubsiteRebateModeSpreadOnly,
		MaxMarkupRatio:       3.0,
		CommissionFreezeDays: 7,
		DailyTransferLimit:   1000,
	}
	repo := &fakeConsoleSubsiteRepo{
		subsites: map[int64]*service.Subsite{subID: sub},
		distGroups: []service.SubsiteDistributableGroup{
			{ID: 10, Name: "DeepSeek Official", Platform: "deepseek", RateMultiplier: 0.3, SubsiteDistributable: true},
			{ID: 11, Name: "Claude Core", Platform: "anthropic", RateMultiplier: 1.0, SubsiteDistributable: true},
		},
		groupConfigs: map[int64]service.SubsiteGroupConfig{
			10: {
				SubsiteID:      subID,
				GroupID:        10,
				Enabled:        true,
				DisplayName:    "DeepSeek Official",
				Description:    "Existing desc",
				RateMultiplier: 0.7,
				SortOrder:      3,
			},
		},
		wallets: map[int64]*service.SubsiteWallet{subID: {SubsiteID: subID}},
	}
	cfg := &config.Config{}
	subsiteSvc := service.NewSubsiteService(repo, cfg, nil, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subsiteSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := NewSubsiteAdminHandler(consoleSvc)
	r := mountSubsiteAdminTestRouter(h, sub)

	// 1. Name-only PUT preserves stored rate_multiplier (0.7), enabled, description, sort_order
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/10", bytes.NewBufferString(`{"display_name":"MAGNECT DeepSeek Pro"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)

	var env struct {
		Data subsiteGroupConfigDTO `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	require.Equal(t, "MAGNECT DeepSeek Pro", env.Data.DisplayName)
	require.InDelta(t, 0.7, env.Data.RateMultiplier, 1e-9)
	require.True(t, env.Data.Enabled)
	require.Equal(t, "Existing desc", env.Data.Description)
	require.Equal(t, 3, env.Data.SortOrder)
	require.InDelta(t, 0.7, repo.groupConfigs[10].RateMultiplier, 1e-9)

	// 2. Name-only PUT on an unconfigured group inserts default hidden + floor rate
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/11", bytes.NewBufferString(`{"display_name":"Custom Claude"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "Custom Claude", repo.groupConfigs[11].DisplayName)
	require.False(t, repo.groupConfigs[11].Enabled)
	require.InDelta(t, 1.0, repo.groupConfigs[11].RateMultiplier, 1e-9)

	// 3. Partial pricing update without rate_multiplier still returns 400
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/10", bytes.NewBufferString(`{"enabled":false,"display_name":"X"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)
}

func TestSubsiteAdminHandler_ListGroupsReportsConfiguredState(t *testing.T) {
	subID := int64(15)
	sub := &service.Subsite{
		ID:                   subID,
		OwnerUserID:          105,
		Status:               service.SubsiteStatusActive,
		SiteName:             "Gamma Relay",
		RebateMode:           service.SubsiteRebateModeHybrid,
		MaxMarkupRatio:       3.0,
		CommissionFreezeDays: 7,
		DailyTransferLimit:   1000,
	}
	repo := &fakeConsoleSubsiteRepo{
		subsites: map[int64]*service.Subsite{subID: sub},
		distGroups: []service.SubsiteDistributableGroup{
			{ID: 10, Name: "Claude Visible", Platform: "anthropic", RateMultiplier: 1.0, SubsiteDistributable: true},
			{ID: 11, Name: "OpenAI Newly Added", Platform: "openai", RateMultiplier: 1.2, SubsiteDistributable: true},
			{ID: 12, Name: "Gemini Hidden", Platform: "gemini", RateMultiplier: 0.8, SubsiteDistributable: true},
		},
		groupConfigs: map[int64]service.SubsiteGroupConfig{
			10: {
				SubsiteID:      subID,
				GroupID:        10,
				Enabled:        true,
				DisplayName:    "Claude Visible",
				RateMultiplier: 1.5,
			},
			12: {
				SubsiteID:      subID,
				GroupID:        12,
				Enabled:        false,
				DisplayName:    "Gemini Hidden",
				RateMultiplier: 1.1,
			},
		},
		wallets: map[int64]*service.SubsiteWallet{subID: {SubsiteID: subID}},
	}
	subsiteSvc := service.NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subsiteSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := NewSubsiteAdminHandler(consoleSvc)
	r := mountSubsiteAdminTestRouter(h, sub)

	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/groups", nil))
	require.Equal(t, http.StatusOK, w.Code)

	var listResp struct {
		Data struct {
			Items []subsiteGroupConfigDTO `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &listResp))
	require.Len(t, listResp.Data.Items, 3)

	byID := make(map[int64]subsiteGroupConfigDTO, 3)
	for _, item := range listResp.Data.Items {
		byID[item.GroupID] = item
	}
	require.True(t, byID[10].Configured)
	require.True(t, byID[10].Enabled)
	require.False(t, byID[11].Configured)
	require.False(t, byID[11].Enabled)
	require.True(t, byID[12].Configured)
	require.False(t, byID[12].Enabled)
	require.InDelta(t, 1.0, byID[10].FloorRateMultiplier, 1e-9)
	require.InDelta(t, 1.0, byID[10].BaseFloorRateMultiplier, 1e-9)
	require.Nil(t, byID[10].OwnerDiscountRateMultiplier)

	// Saving pricing on the new group marks configured=true in both PUT and subsequent GET responses.
	w = httptest.NewRecorder()
	putReq := httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/11", bytes.NewBufferString(`{"enabled":true,"display_name":"OpenAI Pro","description":"","rate_multiplier":1.8,"sort_order":2}`))
	putReq.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, putReq)
	require.Equal(t, http.StatusOK, w.Code)

	var putResp struct {
		Data subsiteGroupConfigDTO `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &putResp))
	require.True(t, putResp.Data.Configured)
	require.True(t, putResp.Data.Enabled)

	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/groups", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &listResp))
	for _, item := range listResp.Data.Items {
		byID[item.GroupID] = item
	}
	require.True(t, byID[11].Configured)
	require.True(t, byID[11].Enabled)
}

func TestSubsiteAdminHandler_GroupDescriptionPartialHideAndBatchPreservation(t *testing.T) {
	subID := int64(25)
	sub := &service.Subsite{
		ID:                   subID,
		OwnerUserID:          205,
		Status:               service.SubsiteStatusActive,
		SiteName:             "Delta Relay",
		RebateMode:           service.SubsiteRebateModeSpreadOnly,
		MaxMarkupRatio:       3.0,
		CommissionFreezeDays: 7,
		DailyTransferLimit:   1000,
	}
	repo := &fakeConsoleSubsiteRepo{
		subsites: map[int64]*service.Subsite{subID: sub},
		distGroups: []service.SubsiteDistributableGroup{
			{ID: 10, Name: "Claude Core", Description: "Platform default Claude desc", Platform: "anthropic", RateMultiplier: 1.0, SubsiteDistributable: true},
			{ID: 11, Name: "OpenAI Fast", Description: "Platform default OpenAI desc", Platform: "openai", RateMultiplier: 1.2, SubsiteDistributable: true},
		},
		groupConfigs: map[int64]service.SubsiteGroupConfig{
			10: {
				SubsiteID:      subID,
				GroupID:        10,
				Enabled:        true,
				DisplayName:    "Delta Claude",
				Description:    "",
				RateMultiplier: 1.6,
				SortOrder:      2,
			},
		},
		wallets: map[int64]*service.SubsiteWallet{subID: {SubsiteID: subID}},
	}
	subsiteSvc := service.NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subsiteSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := NewSubsiteAdminHandler(consoleSvc)
	r := mountSubsiteAdminTestRouter(h, sub)

	// 1. ListGroups exposes platform group_description and hide_description.
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/groups", nil))
	require.Equal(t, http.StatusOK, w.Code)
	var listResp struct {
		Data struct {
			Items []subsiteGroupConfigDTO `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &listResp))
	byID := make(map[int64]subsiteGroupConfigDTO, len(listResp.Data.Items))
	for _, it := range listResp.Data.Items {
		byID[it.GroupID] = it
	}
	require.Equal(t, "Platform default Claude desc", byID[10].GroupDescription)
	require.False(t, byID[10].HideDescription)
	require.Equal(t, "Platform default OpenAI desc", byID[11].GroupDescription)

	// 2. Description-only PUT sanitizes HTML, preserves display_name/rate/enabled/sort_order.
	w = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/10", bytes.NewBufferString(`{"description":"  <b>Custom fast route</b>\nLine 2  "}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	var env struct {
		Data subsiteGroupConfigDTO `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	require.Equal(t, "Delta Claude", env.Data.DisplayName)
	require.Equal(t, "Custom fast route\nLine 2", env.Data.Description)
	require.Equal(t, "Platform default Claude desc", env.Data.GroupDescription)
	require.False(t, env.Data.HideDescription)
	require.True(t, env.Data.Enabled)
	require.InDelta(t, 1.6, env.Data.RateMultiplier, 1e-9)
	require.Equal(t, 2, env.Data.SortOrder)

	// 3. Hide-only PUT suppresses platform description without touching custom rate/display_name.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/10", bytes.NewBufferString(`{"hide_description":true}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	require.True(t, env.Data.HideDescription)
	require.Equal(t, "Delta Claude", env.Data.DisplayName)
	require.InDelta(t, 1.6, env.Data.RateMultiplier, 1e-9)

	// 4. Setting a non-empty description without hide_description implicitly un-hides.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/10", bytes.NewBufferString(`{"description":"Back visible"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	require.Equal(t, "Back visible", env.Data.Description)
	require.False(t, env.Data.HideDescription)

	// 5. Description-only PUT on an unconfigured group inserts default hidden + floor rate.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/11", bytes.NewBufferString(`{"description":"Draft custom desc","hide_description":false}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	require.False(t, env.Data.Enabled)
	require.InDelta(t, 1.2, env.Data.RateMultiplier, 1e-9)
	require.Equal(t, "Draft custom desc", env.Data.Description)

	// 6. BatchUpdateGroups omitting description & hide_description preserves stored values.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/batch", bytes.NewBufferString(`{"items":[{"group_id":10,"enabled":true,"display_name":"Delta Claude","rate_multiplier":1.9,"sort_order":2}]}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "Back visible", repo.groupConfigs[10].Description)
	require.False(t, repo.groupConfigs[10].HideDescription)
	require.InDelta(t, 1.9, repo.groupConfigs[10].RateMultiplier, 1e-9)

	// 7. Full PUT omitting description preserves stored description, while explicit "" clears it.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/10", bytes.NewBufferString(`{"enabled":true,"display_name":"Delta Claude","rate_multiplier":2.0,"sort_order":2}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "Back visible", repo.groupConfigs[10].Description)

	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/10", bytes.NewBufferString(`{"enabled":true,"display_name":"Delta Claude","description":"","hide_description":false,"rate_multiplier":2.0,"sort_order":2}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "", repo.groupConfigs[10].Description)
	require.False(t, repo.groupConfigs[10].HideDescription)

	// 8. 500-rune truncation works on custom description.
	longDesc := strings.Repeat("中", 600)
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/10", bytes.NewBufferString(`{"description":"`+longDesc+`"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &env))
	require.Len(t, []rune(env.Data.Description), 500)
}

func TestOptionalNullableString_SelfOperatedClearDescription(t *testing.T) {
	var body struct {
		Description optionalNullableString `json:"description"`
	}
	require.NoError(t, json.Unmarshal([]byte(`{}`), &body))
	require.False(t, body.Description.Set)

	body = struct {
		Description optionalNullableString `json:"description"`
	}{}
	require.NoError(t, json.Unmarshal([]byte(`{"description":""}`), &body))
	require.True(t, body.Description.Set)
	require.Equal(t, "", body.Description.Value)

	body = struct {
		Description optionalNullableString `json:"description"`
	}{}
	require.NoError(t, json.Unmarshal([]byte(`{"description":null}`), &body))
	require.True(t, body.Description.Set)
	require.Equal(t, "", body.Description.Value)

	body = struct {
		Description optionalNullableString `json:"description"`
	}{}
	require.NoError(t, json.Unmarshal([]byte(`{"description":"Self desc"}`), &body))
	require.True(t, body.Description.Set)
	require.Equal(t, "Self desc", body.Description.Value)
}

func TestSubsiteAdminHandler_OwnerWholesaleDiscountDTOAndValidation(t *testing.T) {
	subID := int64(25)
	ownerID := int64(250)
	sub := &service.Subsite{
		ID:                   subID,
		OwnerUserID:          ownerID,
		Status:               service.SubsiteStatusActive,
		SiteName:             "Wholesale Site",
		RebateMode:           service.SubsiteRebateModeSpreadOnly,
		MaxMarkupRatio:       3.0,
		CommissionFreezeDays: 7,
		DailyTransferLimit:   1000,
	}
	repo := &fakeConsoleSubsiteRepo{
		subsites: map[int64]*service.Subsite{subID: sub},
		distGroups: []service.SubsiteDistributableGroup{
			{ID: 10, Name: "Claude Discounted", Platform: "anthropic", RateMultiplier: 0.80, SubsiteDistributable: true},
			{ID: 11, Name: "OpenAI Surcharged", Platform: "openai", RateMultiplier: 0.80, SubsiteDistributable: true},
		},
		groupConfigs: map[int64]service.SubsiteGroupConfig{
			10: {SubsiteID: subID, GroupID: 10, Enabled: true, DisplayName: "Claude Discounted", RateMultiplier: 0.80},
		},
		ownerRates: map[int64]map[int64]float64{
			ownerID: {
				10: 0.75, // active discount < 0.80
				11: 0.95, // surcharge >= 0.80 -> must NOT raise floor or expose owner_discount_rate_multiplier
			},
		},
		wallets: map[int64]*service.SubsiteWallet{subID: {SubsiteID: subID}},
	}
	subsiteSvc := service.NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subsiteSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := NewSubsiteAdminHandler(consoleSvc)
	r := mountSubsiteAdminTestRouter(h, sub)

	// GET /groups exposes floor_rate_multiplier, base_floor_rate_multiplier, and owner_discount_rate_multiplier
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/groups", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Equal(t, "no-store", w.Header().Get("Cache-Control"))
	require.Equal(t, "Authorization, Cookie", w.Header().Get("Vary"))

	var listResp struct {
		Data struct {
			Items []subsiteGroupConfigDTO `json:"items"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &listResp))
	require.Len(t, listResp.Data.Items, 2)
	byID := make(map[int64]subsiteGroupConfigDTO, 2)
	for _, it := range listResp.Data.Items {
		byID[it.GroupID] = it
	}
	require.InDelta(t, 0.75, byID[10].FloorRateMultiplier, 1e-9)
	require.InDelta(t, 0.80, byID[10].BaseFloorRateMultiplier, 1e-9)
	require.NotNil(t, byID[10].OwnerDiscountRateMultiplier)
	require.InDelta(t, 0.75, *byID[10].OwnerDiscountRateMultiplier, 1e-9)
	require.InDelta(t, 0.80, byID[10].RateMultiplier, 1e-9)

	require.InDelta(t, 0.80, byID[11].FloorRateMultiplier, 1e-9)
	require.InDelta(t, 0.80, byID[11].BaseFloorRateMultiplier, 1e-9)
	require.Nil(t, byID[11].OwnerDiscountRateMultiplier)

	// PUT /groups/10 accepts 0.76 (>= 0.75 wholesale floor, < 0.80 base floor)
	w = httptest.NewRecorder()
	putOK := httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/10", bytes.NewBufferString(`{"enabled":true,"display_name":"Claude Discounted","description":"","rate_multiplier":0.76,"sort_order":1}`))
	putOK.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, putOK)
	require.Equal(t, http.StatusOK, w.Code)
	var putResp struct {
		Data subsiteGroupConfigDTO `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &putResp))
	require.InDelta(t, 0.75, putResp.Data.FloorRateMultiplier, 1e-9)
	require.InDelta(t, 0.80, putResp.Data.BaseFloorRateMultiplier, 1e-9)
	require.NotNil(t, putResp.Data.OwnerDiscountRateMultiplier)
	require.InDelta(t, 0.76, putResp.Data.RateMultiplier, 1e-9)

	// PUT /groups/10 rejects 0.74 (< 0.75 wholesale floor)
	w = httptest.NewRecorder()
	putLow := httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/groups/10", bytes.NewBufferString(`{"enabled":true,"display_name":"Claude Discounted","description":"","rate_multiplier":0.74,"sort_order":1}`))
	putLow.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, putLow)
	require.Equal(t, http.StatusBadRequest, w.Code)
}

func TestSubsiteAdminHandler_WildcardClaimAndSetPrimary(t *testing.T) {
	subID := int64(30)
	sub := &service.Subsite{
		ID:          subID,
		OwnerUserID: 300,
		Status:      service.SubsiteStatusActive,
		SiteName:    "Nebula AI",
	}
	now := time.Now().UTC()
	repo := &fakeConsoleSubsiteRepo{
		subsites: map[int64]*service.Subsite{subID: sub},
		domains: map[int64]*service.SubsiteDomain{
			1: {
				ID:            1,
				SubsiteID:     subID,
				Domain:        "custom.nebula.org",
				DomainType:    service.SubsiteDomainTypeCustom,
				VerifyToken:   "kv-1",
				DNSVerifiedAt: &now,
				Status:        service.SubsiteDomainStatusActive,
				CertStatus:    service.SubsiteCertStatusActive,
				IsPrimary:     false,
			},
		},
		wallets: map[int64]*service.SubsiteWallet{subID: {SubsiteID: subID}},
	}
	settingRepo := &oauthPendingFlowSettingRepoStub{
		values: map[string]string{
			service.SettingKeyFrontendURL:                  "https://main.example.com",
			service.SettingKeySubsiteWildcardBaseDomains:   `["sites.neutral-wild.net"]`,
			service.SettingKeySubsiteWildcardMaxPerSubsite: "1",
		},
	}
	cfg := &config.Config{}
	cfg.Server.FrontendURL = "https://main.example.com"
	settingSvc := service.NewSettingService(settingRepo, cfg)
	subsiteSvc := service.NewSubsiteService(repo, cfg, settingSvc, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subsiteSvc, nil, nil, nil, nil, nil, nil, nil, nil, settingSvc)
	h := NewSubsiteAdminHandler(consoleSvc)
	r := mountSubsiteAdminTestRouter(h, sub)

	// 1. GET /domains returns wildcard config & usage count.
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/domains", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"wildcard_base_domains":["sites.neutral-wild.net"]`)
	require.Contains(t, w.Body.String(), `"wildcard_max_per_subsite":1`)
	require.Contains(t, w.Body.String(), `"wildcard_used_count":0`)

	// 2. Reserved prefix is rejected.
	w = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/domains/wildcard", bytes.NewBufferString(`{"prefix":"admin","base_domain":"sites.neutral-wild.net"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusBadRequest, w.Code)
	require.Contains(t, w.Body.String(), "SUBSITE_WILDCARD_PREFIX_RESERVED")

	// 3. Valid prefix is claimed and activated immediately.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/domains/wildcard", bytes.NewBufferString(`{"prefix":"nebula-01","base_domain":"sites.neutral-wild.net","is_primary":true}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"domain":"nebula-01.sites.neutral-wild.net"`)
	require.Contains(t, w.Body.String(), `"domain_type":"wildcard"`)
	require.Contains(t, w.Body.String(), `"status":"active"`)
	require.Contains(t, w.Body.String(), `"is_primary":true`)

	// 4. Owner can switch primary smoothly to verified custom CNAME domain #1.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/domains/1/primary", nil))
	require.Equal(t, http.StatusOK, w.Code)
	require.Contains(t, w.Body.String(), `"domain":"custom.nebula.org"`)
	require.Contains(t, w.Body.String(), `"is_primary":true`)
}

func TestSubsiteAdminHandler_TicketSettingsGetUpdateAndReset(t *testing.T) {
	subID := int64(31)
	sub := &service.Subsite{
		ID:          subID,
		OwnerUserID: 301,
		Status:      service.SubsiteStatusActive,
		SiteName:    "Ticket Site",
	}
	repo := &fakeConsoleSubsiteRepo{
		subsites: map[int64]*service.Subsite{subID: sub},
		wallets:  map[int64]*service.SubsiteWallet{subID: {SubsiteID: subID}},
	}
	settingRepo := &oauthPendingFlowSettingRepoStub{
		values: map[string]string{
			service.SettingKeyTicketMinBalance: "25",
			service.SettingKeyTicketDailyLimit: "2",
		},
	}
	cfg := &config.Config{}
	settingSvc := service.NewSettingService(settingRepo, cfg)
	subsiteSvc := service.NewSubsiteService(repo, cfg, settingSvc, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subsiteSvc, nil, nil, nil, nil, nil, nil, nil, nil, settingSvc)
	h := NewSubsiteAdminHandler(consoleSvc)
	r := mountSubsiteAdminTestRouter(h, sub)

	// 1. Default GET inherits platform values (25 / 2) with nil overrides.
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/tickets/settings", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	var resp struct {
		Data service.SubsiteTicketSettingsView `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Nil(t, resp.Data.MinBalance)
	require.Nil(t, resp.Data.DailyLimit)
	require.Equal(t, float64(25), resp.Data.EffectiveMinBalance)
	require.Equal(t, 2, resp.Data.EffectiveDailyLimit)
	require.Equal(t, float64(25), resp.Data.GlobalMinBalance)
	require.Equal(t, 2, resp.Data.GlobalDailyLimit)

	// 2. PUT sets subsite-specific min_balance=0 and daily_limit=4.
	w = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/tickets/settings", bytes.NewBufferString(`{"min_balance":0,"daily_limit":4}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.NotNil(t, resp.Data.MinBalance)
	require.Equal(t, float64(0), *resp.Data.MinBalance)
	require.NotNil(t, resp.Data.DailyLimit)
	require.Equal(t, 4, *resp.Data.DailyLimit)
	require.Equal(t, float64(0), resp.Data.EffectiveMinBalance)
	require.Equal(t, 4, resp.Data.EffectiveDailyLimit)

	// 3. PUT with out-of-range values fails with 400.
	for _, body := range []string{
		`{"min_balance":-1}`,
		`{"min_balance":100001}`,
		`{"daily_limit":-1}`,
		`{"daily_limit":101}`,
	} {
		w = httptest.NewRecorder()
		req = httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/tickets/settings", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		require.Equal(t, http.StatusBadRequest, w.Code, "body=%s resp=%s", body, w.Body.String())
	}

	// 4. PUT with explicit nulls resets both overrides back to platform default.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/tickets/settings", bytes.NewBufferString(`{"min_balance":null,"daily_limit":null}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Nil(t, resp.Data.MinBalance)
	require.Nil(t, resp.Data.DailyLimit)
	require.Equal(t, float64(25), resp.Data.EffectiveMinBalance)
	require.Equal(t, 2, resp.Data.EffectiveDailyLimit)
}

func TestSubsiteAdminHandler_AllowOnlineBalanceClawbackIsReadOnlyForOwner(t *testing.T) {
	subID := int64(32)
	sub := &service.Subsite{
		ID:                         subID,
		OwnerUserID:                302,
		Status:                     service.SubsiteStatusActive,
		SiteName:                   "Owner ReadOnly Site",
		AllowOnlineBalanceClawback: false,
	}
	repo := &fakeConsoleSubsiteRepo{
		subsites: map[int64]*service.Subsite{subID: sub},
		wallets:  map[int64]*service.SubsiteWallet{subID: {SubsiteID: subID}},
	}
	subsiteSvc := service.NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subsiteSvc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	h := NewSubsiteAdminHandler(consoleSvc)
	r := mountSubsiteAdminTestRouter(h, sub)

	// 1. Subsite owner attempting to self-enable via PUT /brand MUST have allow_online_balance_clawback ignored.
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/brand", bytes.NewBufferString(`{"site_name":"Renamed Site","allow_online_balance_clawback":true}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.False(t, repo.subsites[subID].AllowOnlineBalanceClawback, "subsite owner must NEVER be able to enable allow_online_balance_clawback")

	// 2. GET /overview exposes allow_online_balance_clawback read-only.
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/overview", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"allow_online_balance_clawback":false`)

	repo.subsites[subID].AllowOnlineBalanceClawback = true
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/overview", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"allow_online_balance_clawback":true`)
}

type fakeConsoleDisableReclaimRepo struct {
	*fakeConsoleSubsiteRepo
	disableResult *service.SubsiteDisableAndReclaimResult
}

func (f *fakeConsoleDisableReclaimRepo) UpdateSubsiteUserBalanceDisabled(context.Context, int64, int64, bool) error {
	return nil
}

func (f *fakeConsoleDisableReclaimRepo) DisableSubsiteUserAndReclaimAtomic(context.Context, service.SubsiteDisableAndReclaimAtomicInput) (*service.SubsiteDisableAndReclaimResult, error) {
	return f.disableResult, nil
}

func TestSubsiteAdminHandler_DisableUserAndReclaim_ReturnsOnlineClawedBackAndRebateReversed(t *testing.T) {
	subID := int64(33)
	ownerID := int64(303)
	memberID := int64(304)
	sub := &service.Subsite{
		ID:                         subID,
		OwnerUserID:                ownerID,
		Status:                     service.SubsiteStatusActive,
		SiteName:                   "Disable Online Site",
		AllowOnlineBalanceClawback: true,
	}
	baseRepo := &fakeConsoleSubsiteRepo{
		subsites: map[int64]*service.Subsite{subID: sub},
		subUsers: map[int64]*service.SubsiteUserSummary{
			memberID: {ID: memberID, Email: "member304@example.test", SubsiteID: subID, Status: service.StatusDisabled},
		},
	}
	repo := &fakeConsoleDisableReclaimRepo{
		fakeConsoleSubsiteRepo: baseRepo,
		disableResult: &service.SubsiteDisableAndReclaimResult{
			UserID:           memberID,
			Status:           service.StatusDisabled,
			ReclaimMode:      service.SubsiteDisableReclaimModeAllAvailable,
			BalanceDeducted:  50,
			BeforeBalance:    50,
			AfterBalance:     0,
			DebtOffset:       0,
			OwnerRefunded:    35,
			OnlineClawedBack: 25,
			ForfeitedAmount:  15,
			RebateReversed:   2.5,
		},
	}
	userRepo := &fakeConsoleUserRepo{
		users: map[int64]*service.User{
			ownerID:  {ID: ownerID, Email: "owner303@example.test", Role: service.RoleUser, Status: service.StatusActive},
			memberID: {ID: memberID, Email: "member304@example.test", SubsiteID: &subID, Role: service.RoleUser, Status: service.StatusActive},
		},
	}
	subsiteSvc := service.NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subsiteSvc, userRepo, nil, nil, nil, nil, nil, nil, nil, nil)
	h := NewSubsiteAdminHandler(consoleSvc)
	r := mountSubsiteAdminTestRouter(h, sub)

	body := `{"reclaim_mode":"all_available","reason":"abuse","idempotency_key":"dr-handler-1"}`
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/users/304/disable-and-reclaim", bytes.NewBufferString(body))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())

	var resp struct {
		Code int `json:"code"`
		Data struct {
			OnlineClawedBack float64 `json:"online_clawed_back"`
			RebateReversed   float64 `json:"rebate_reversed"`
			OwnerRefunded    float64 `json:"owner_refunded"`
			ForfeitedAmount  float64 `json:"forfeited_amount"`
		} `json:"data"`
	}
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &resp))
	require.Equal(t, 0, resp.Code)
	require.InDelta(t, 25.0, resp.Data.OnlineClawedBack, 1e-9)
	require.InDelta(t, 2.5, resp.Data.RebateReversed, 1e-9)
	require.InDelta(t, 35.0, resp.Data.OwnerRefunded, 1e-9)
	require.InDelta(t, 15.0, resp.Data.ForfeitedAmount, 1e-9)

	// When zero, both optional fields are omitted cleanly.
	repo.disableResult = &service.SubsiteDisableAndReclaimResult{
		UserID:          memberID,
		Status:          service.StatusDisabled,
		ReclaimMode:     service.SubsiteDisableReclaimModeOwnerFunded,
		BalanceDeducted: 10,
		OwnerRefunded:   10,
	}
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPost, "/api/v1/subsite-admin/users/304/disable-and-reclaim", bytes.NewBufferString(`{"reclaim_mode":"owner_funded","reason":"off","idempotency_key":"dr-handler-2"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.NotContains(t, w.Body.String(), `"online_clawed_back"`)
	require.NotContains(t, w.Body.String(), `"rebate_reversed"`)
}

func TestSubsiteAdminHandler_BrandShowRateChangeHintsToggle(t *testing.T) {
	gin.SetMode(gin.TestMode)
	subID := int64(222)
	ownerID := int64(10771)
	sub := &service.Subsite{
		ID:          subID,
		OwnerUserID: ownerID,
		Status:      service.SubsiteStatusActive,
		SiteName:    "aizone",
	}
	repo := &fakeConsoleSubsiteRepo{
		subsites: map[int64]*service.Subsite{subID: sub},
	}
	userRepo := &fakeConsoleUserRepo{
		users: map[int64]*service.User{
			ownerID: {ID: ownerID, Email: "owner222@example.test", Role: service.RoleUser, Status: service.StatusActive},
		},
	}
	subsiteSvc := service.NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)
	consoleSvc := service.NewSubsiteConsoleService(subsiteSvc, userRepo, nil, nil, nil, nil, nil, nil, nil, nil)
	h := NewSubsiteAdminHandler(consoleSvc)
	r := mountSubsiteAdminTestRouter(h, sub)

	// Default GET /brand returns show_rate_change_hints: true.
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/api/v1/subsite-admin/brand", nil))
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"show_rate_change_hints":true`)

	// PUT /brand toggles show_rate_change_hints to false.
	w = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/brand", bytes.NewBufferString(`{"show_rate_change_hints":false}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"show_rate_change_hints":false`)
	require.False(t, repo.subsites[subID].ShouldShowRateChangeHints())

	// PUT /brand toggles back to true.
	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodPut, "/api/v1/subsite-admin/brand", bytes.NewBufferString(`{"show_rate_change_hints":true}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	require.Contains(t, w.Body.String(), `"show_rate_change_hints":true`)
	require.True(t, repo.subsites[subID].ShouldShowRateChangeHints())
}
