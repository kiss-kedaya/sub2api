//go:build unit

package service

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type wildcardTestSettingRepo struct {
	values      map[string]string
	getValueErr error
}

func (r *wildcardTestSettingRepo) Get(_ context.Context, key string) (*Setting, error) {
	if r.getValueErr != nil {
		return nil, r.getValueErr
	}
	v, ok := r.values[key]
	if !ok {
		return nil, ErrSettingNotFound
	}
	return &Setting{Key: key, Value: v}, nil
}

func (r *wildcardTestSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	if r.getValueErr != nil {
		return "", r.getValueErr
	}
	v, ok := r.values[key]
	if !ok {
		return "", ErrSettingNotFound
	}
	return v, nil
}

func (r *wildcardTestSettingRepo) Set(_ context.Context, key, value string) error {
	if r.values == nil {
		r.values = map[string]string{}
	}
	r.values[key] = value
	return nil
}

func (r *wildcardTestSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	if r.getValueErr != nil {
		return nil, r.getValueErr
	}
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func (r *wildcardTestSettingRepo) SetMultiple(_ context.Context, settings map[string]string) error {
	if r.values == nil {
		r.values = map[string]string{}
	}
	for k, v := range settings {
		r.values[k] = v
	}
	return nil
}

func (r *wildcardTestSettingRepo) GetAll(_ context.Context) (map[string]string, error) {
	out := make(map[string]string, len(r.values))
	for k, v := range r.values {
		out[k] = v
	}
	return out, nil
}

func (r *wildcardTestSettingRepo) Delete(_ context.Context, key string) error {
	delete(r.values, key)
	return nil
}

func TestValidateWildcardPrefix(t *testing.T) {
	valid := map[string]string{
		"abc":                              "abc",
		"My-Shop-01":                       "my-shop-01",
		"a1-b2-c3":                         "a1-b2-c3",
		"123":                              "123",
		"a2345678901234567890123456789012": "a2345678901234567890123456789012",
	}
	for raw, want := range valid {
		got, err := ValidateWildcardPrefix(raw)
		require.NoError(t, err, "expected valid prefix %q", raw)
		require.Equal(t, want, got)
	}

	invalid := []string{
		"",
		"a",
		"ab",
		"a23456789012345678901234567890123", // 33 chars
		"-abc",
		"abc-",
		"ab_cd",
		"ab.cd",
		"ab cd",
		"abc\n",
		"中文前缀",
	}
	for _, raw := range invalid {
		_, err := ValidateWildcardPrefix(raw)
		require.ErrorIs(t, err, ErrSubsiteWildcardPrefixInvalid, "expected invalid prefix %q", raw)
	}

	reserved := []string{
		"www", "api", "admin", "mail", "edge", "cf", "us", "app", "pay", "auth", "static", "cdn", "xn--abc",
	}
	for _, raw := range reserved {
		_, err := ValidateWildcardPrefix(raw)
		require.ErrorIs(t, err, ErrSubsiteWildcardPrefixReserved, "expected reserved prefix %q", raw)
	}
}

func TestSubsiteService_WildcardConfigValidation_BlocksMainSiteAndOverlap(t *testing.T) {
	ctx := context.Background()
	settingRepo := &wildcardTestSettingRepo{
		values: map[string]string{
			SettingKeyFrontendURL: "https://console.mainbrand.com",
			SettingKeyAPIBaseURL:  "https://api.mainapi.org",
		},
	}
	cfg := &config.Config{}
	cfg.Server.FrontendURL = "https://console.mainbrand.com"
	cfg.Subsite.CnameTarget = "edge.neutral-edge.net"
	cfg.Subsite.ReservedDomains = []string{"reserved.example.org"}
	settingSvc := NewSettingService(settingRepo, cfg)
	repo := newStubSubsiteRepo()
	svc := NewSubsiteService(repo, cfg, settingSvc, nil, &stubSubsiteTLSRateLimiter{allowed: true}, nil)

	// Rejects main-site exact host, apex, and sibling subdomain sharing eTLD+1.
	for _, bad := range []string{
		"console.mainbrand.com",
		"mainbrand.com",
		"sites.mainbrand.com",
		"sub.mainapi.org",
		"mainapi.org",
		"reserved.example.org",
		"sub.reserved.example.org",
		"edge.neutral-edge.net",
		"sub.edge.neutral-edge.net",
	} {
		list := []string{bad}
		_, err := svc.UpdateAdminSubsiteConfigWithWildcard(ctx, nil, SubsiteSelfApplyConfigUpdate{}, SubsiteWildcardConfigUpdate{
			BaseDomains: &list,
		})
		require.ErrorIs(t, err, ErrSubsiteWildcardBaseDomainMainSite, "must reject conflicting base domain %q", bad)
	}

	// Rejects malformed / wildcard / IP entries.
	for _, malformed := range []string{"*.sites.neutral-pool.net", "127.0.0.1", "https://sites.neutral-pool.net"} {
		list := []string{malformed}
		_, err := svc.UpdateAdminSubsiteConfigWithWildcard(ctx, nil, SubsiteSelfApplyConfigUpdate{}, SubsiteWildcardConfigUpdate{
			BaseDomains: &list,
		})
		require.ErrorIs(t, err, ErrSubsiteWildcardBaseDomainInvalid, "must reject invalid base domain %q", malformed)
	}

	// Accepts isolated neutral wildcard base domain(s) + valid quota.
	good := []string{"Sites.Neutral-Pool.NET.", "hub.neutral-pool2.org", "sites.neutral-pool.net"}
	maxPer := 2
	res, err := svc.UpdateAdminSubsiteConfigWithWildcard(ctx, nil, SubsiteSelfApplyConfigUpdate{}, SubsiteWildcardConfigUpdate{
		BaseDomains:   &good,
		MaxPerSubsite: &maxPer,
	})
	require.NoError(t, err)
	require.Equal(t, []string{"sites.neutral-pool.net", "hub.neutral-pool2.org"}, res.WildcardBaseDomains)
	require.Equal(t, 2, res.WildcardMaxPerSubsite)

	// Custom AddDomain cannot bypass wildcard claim flow for configured wildcard base domains.
	_, err = svc.AddDomain(ctx, 10, "admin.sites.neutral-pool.net")
	require.ErrorIs(t, err, ErrSubsiteDomainReserved)
	_, err = svc.AddDomain(ctx, 10, "sites.neutral-pool.net")
	require.ErrorIs(t, err, ErrSubsiteDomainReserved)
}

func TestSubsiteService_WildcardClaim_Routing_TLSAsk_Quota_And_Revoke(t *testing.T) {
	ctx := context.Background()
	settingRepo := &wildcardTestSettingRepo{
		values: map[string]string{
			SettingKeyFrontendURL: "https://main.example.com",
		},
	}
	cfg := &config.Config{}
	cfg.Server.FrontendURL = "https://main.example.com"
	settingSvc := NewSettingService(settingRepo, cfg)
	repo := newStubSubsiteRepo()
	repo.subsitesByID[10] = &Subsite{ID: 10, OwnerUserID: 100, Status: SubsiteStatusActive, SiteName: "Studio Ten"}
	repo.subsitesByID[11] = &Subsite{ID: 11, OwnerUserID: 101, Status: SubsiteStatusPending, SiteName: "Studio Eleven"}
	repo.subsitesByID[12] = &Subsite{ID: 12, OwnerUserID: 102, Status: SubsiteStatusActive, SiteName: "Studio Twelve"}

	limiter := &stubSubsiteTLSRateLimiter{allowed: true}
	svc := NewSubsiteService(repo, cfg, settingSvc, nil, limiter, nil)
	svc.SetDNSResolver(&stubSubsiteDNSResolver{}) // empty DNS resolver proves wildcard TLS ask doesn't require per-prefix TXT

	// Before admin configures wildcard base domain -> rejected.
	_, err := svc.ClaimWildcardDomain(ctx, 10, "nova", "", true)
	require.ErrorIs(t, err, ErrSubsiteWildcardNotConfigured)

	// Admin configures isolated neutral wildcard base domain with quota=1.
	bases := []string{"sites.neutral-hub.net"}
	quota := 1
	_, err = svc.UpdateAdminSubsiteConfigWithWildcard(ctx, nil, SubsiteSelfApplyConfigUpdate{}, SubsiteWildcardConfigUpdate{
		BaseDomains:   &bases,
		MaxPerSubsite: &quota,
	})
	require.NoError(t, err)

	// Active subsite 10 claims "nova.sites.neutral-hub.net" -> immediately active + primary.
	dom, err := svc.ClaimWildcardDomain(ctx, 10, "Nova", "sites.neutral-hub.net", false)
	require.NoError(t, err)
	require.Equal(t, "nova.sites.neutral-hub.net", dom.Domain)
	require.Equal(t, SubsiteDomainTypeWildcard, dom.DomainType)
	require.Equal(t, "sites.neutral-hub.net", dom.WildcardBaseDomain)
	require.Equal(t, "nova", dom.WildcardPrefix)
	require.Equal(t, SubsiteDomainStatusActive, dom.Status)
	require.Equal(t, SubsiteCertStatusPendingCert, dom.CertStatus)
	require.NotNil(t, dom.DNSVerifiedAt)
	require.True(t, dom.IsPrimary)

	// Routing & CheckTLSAsk recognize active wildcard domain immediately without TXT record.
	tenant, found, err := svc.ResolveTenantForMiddleware(ctx, "nova.sites.neutral-hub.net")
	require.NoError(t, err)
	require.True(t, found)
	require.NotNil(t, tenant)
	require.Equal(t, int64(10), tenant.ID)
	require.NoError(t, svc.CheckTLSAsk(ctx, "nova.sites.neutral-hub.net"))

	// Unclaimed sibling prefix fails closed on both routing and TLS ask.
	_, foundUnclaimed, err := svc.ResolveTenantForMiddleware(ctx, "ghost.sites.neutral-hub.net")
	require.NoError(t, err)
	require.False(t, foundUnclaimed)
	require.ErrorIs(t, svc.CheckTLSAsk(ctx, "ghost.sites.neutral-hub.net"), ErrSubsiteTLSAskDenied)

	// Cross-subsite duplicate prefix is rejected.
	_, err = svc.ClaimWildcardDomain(ctx, 12, "nova", "sites.neutral-hub.net", false)
	require.ErrorIs(t, err, ErrSubsiteDomainExists)

	// Per-subsite quota=1 blocks claiming a second prefix on subsite 10.
	_, err = svc.ClaimWildcardDomain(ctx, 10, "nova2", "sites.neutral-hub.net", false)
	require.ErrorIs(t, err, ErrSubsiteWildcardQuotaExceeded)

	// Smooth later binding of custom domain + primary switch.
	verifiedAt := time.Now().UTC()
	customDom := &SubsiteDomain{
		ID:            99,
		SubsiteID:     10,
		Domain:        "custom.brand-ten.com",
		DomainType:    SubsiteDomainTypeCustom,
		VerifyToken:   "kv-custom",
		DNSVerifiedAt: &verifiedAt,
		Status:        SubsiteDomainStatusActive,
		CertStatus:    SubsiteCertStatusActive,
	}
	require.NoError(t, repo.CreateDomain(ctx, customDom))
	require.NoError(t, svc.SetPrimaryDomain(ctx, 10, customDom.ID))
	updatedCustom, err := repo.GetDomainByID(ctx, customDom.ID)
	require.NoError(t, err)
	require.True(t, updatedCustom.IsPrimary)

	// Pending subsite 11 claims prefix -> dns_verified (TLS ask denied while pending), then ApproveSubsite activates it!
	pendingDom, err := svc.ClaimWildcardDomain(ctx, 11, "orbit", "sites.neutral-hub.net", false)
	require.NoError(t, err)
	require.Equal(t, SubsiteDomainStatusDNSVerified, pendingDom.Status)
	require.ErrorIs(t, svc.CheckTLSAsk(ctx, "orbit.sites.neutral-hub.net"), ErrSubsiteTLSAskDenied)

	_, err = svc.ApproveSubsite(ctx, 11, 1, "approved")
	require.NoError(t, err)
	require.NoError(t, svc.CheckTLSAsk(ctx, "orbit.sites.neutral-hub.net"))

	// Instant admin revoke cuts off routing and TLS ask immediately AND owner cannot delete or re-claim.
	require.NoError(t, svc.AdminRevokeDomain(ctx, dom.ID))
	_, foundAfterRevoke, err := svc.ResolveTenantForMiddleware(ctx, "nova.sites.neutral-hub.net")
	require.NoError(t, err)
	require.False(t, foundAfterRevoke)
	require.ErrorIs(t, svc.CheckTLSAsk(ctx, "nova.sites.neutral-hub.net"), ErrSubsiteTLSAskDenied)
	require.ErrorIs(t, svc.DeleteDomain(ctx, 10, dom.ID), ErrSubsiteDomainDisabledCannotDelete)
	_, err = svc.ClaimWildcardDomain(ctx, 10, "bypass", "sites.neutral-hub.net", false)
	require.ErrorIs(t, err, ErrSubsiteWildcardQuotaExceeded)

	// Warm domain cache for orbit.sites.neutral-hub.net BEFORE removing wildcard base domain.
	orbitTenant, foundBeforeRemove, err := svc.ResolveTenantForMiddleware(ctx, "orbit.sites.neutral-hub.net")
	require.NoError(t, err)
	require.True(t, foundBeforeRemove)
	require.NotNil(t, orbitTenant)
	require.Equal(t, int64(11), orbitTenant.ID)

	// Subsite 12 holds both a wildcard domain and an active custom domain; revoking the wildcard
	// base must deactivate the wildcard domain and make GetActiveTenantByID fall back to the custom domain.
	sub12Wildcard, err := svc.ClaimWildcardDomain(ctx, 12, "luna12", "sites.neutral-hub.net", true)
	require.NoError(t, err)
	require.True(t, sub12Wildcard.IsPrimary)
	sub12Custom := &SubsiteDomain{
		ID:            120,
		SubsiteID:     12,
		Domain:        "custom.brand-twelve.com",
		DomainType:    SubsiteDomainTypeCustom,
		VerifyToken:   "kv-custom-12",
		DNSVerifiedAt: &verifiedAt,
		Status:        SubsiteDomainStatusActive,
		CertStatus:    SubsiteCertStatusActive,
	}
	require.NoError(t, repo.CreateDomain(ctx, sub12Custom))

	// Removing wildcard base domain from admin config atomically deactivates child wildcard domains,
	// invalidates domain caches, and fails closed on routing, primary-domain resolution, TLS ask, and reactivation.
	emptyBases := []string{}
	_, err = svc.UpdateAdminSubsiteConfigWithWildcard(ctx, nil, SubsiteSelfApplyConfigUpdate{}, SubsiteWildcardConfigUpdate{
		BaseDomains: &emptyBases,
	})
	require.NoError(t, err)

	// Child wildcard domains were atomically disabled and stripped of primary status.
	orbitAfter, err := repo.GetDomainByID(ctx, pendingDom.ID)
	require.NoError(t, err)
	require.Equal(t, SubsiteDomainStatusDisabled, orbitAfter.Status)
	require.False(t, orbitAfter.IsPrimary)

	sub12WildAfter, err := repo.GetDomainByID(ctx, sub12Wildcard.ID)
	require.NoError(t, err)
	require.Equal(t, SubsiteDomainStatusDisabled, sub12WildAfter.Status)
	require.False(t, sub12WildAfter.IsPrimary)

	// Routing and TLS ask fail closed immediately (even for previously cached orbit domain).
	_, foundAfterBaseRemove, err := svc.ResolveTenantForMiddleware(ctx, "orbit.sites.neutral-hub.net")
	require.NoError(t, err)
	require.False(t, foundAfterBaseRemove)
	require.ErrorIs(t, svc.CheckTLSAsk(ctx, "orbit.sites.neutral-hub.net"), ErrSubsiteTLSAskDenied)

	// GetActiveTenantByID drops revoked wildcard domain (empty for subsite 11, falls back to custom for subsite 12).
	t11, ok11 := svc.GetActiveTenantByID(ctx, 11)
	require.True(t, ok11)
	require.Empty(t, t11.Domain)
	t12, ok12 := svc.GetActiveTenantByID(ctx, 12)
	require.True(t, ok12)
	require.Equal(t, "custom.brand-twelve.com", t12.Domain)

	// AdminActivateDomain refuses to reactivate a wildcard domain whose base domain was revoked.
	consoleSvc := NewSubsiteConsoleService(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	_, err = consoleSvc.AdminActivateDomain(ctx, 11, pendingDom.ID)
	require.ErrorIs(t, err, ErrSubsiteWildcardBaseDomainNotAllowed)
}

func TestP1V05_ApproveSubsite_PropagatesWildcardSettingsReadError(t *testing.T) {
	ctx := context.Background()
	cfg := &config.Config{}
	settingRepo := &wildcardTestSettingRepo{
		values: map[string]string{
			SettingKeySubsiteWildcardBaseDomains:   `["sites.neutral-hub.net"]`,
			SettingKeySubsiteWildcardMaxPerSubsite: "2",
		},
	}
	settingSvc := NewSettingService(settingRepo, cfg)
	repo := newStubSubsiteRepo()
	repo.subsitesByID[20] = &Subsite{ID: 20, OwnerUserID: 200, Status: SubsiteStatusPending, SiteName: "PendingSite20"}

	svc := NewSubsiteService(repo, cfg, settingSvc, nil, nil, nil)
	pendingDom, err := svc.ClaimWildcardDomain(ctx, 20, "comet", "sites.neutral-hub.net", false)
	require.NoError(t, err)
	require.Equal(t, SubsiteDomainStatusDNSVerified, pendingDom.Status)

	// Simulate transient settings-read error during ApproveSubsite: must return error
	// instead of silently treating the eligible wildcard domain as ineligible.
	settingRepo.getValueErr = errors.New("settings db timeout")
	_, err = svc.ApproveSubsite(ctx, 20, 1, "approve retryable")
	require.Error(t, err)
	require.Contains(t, err.Error(), "settings db timeout")
	domAfterErr, err := repo.GetDomainByID(ctx, pendingDom.ID)
	require.NoError(t, err)
	require.Equal(t, SubsiteDomainStatusDNSVerified, domAfterErr.Status)

	// Once settings DB recovers, retrying ApproveSubsite promotes the wildcard domain cleanly.
	settingRepo.getValueErr = nil
	_, err = svc.ApproveSubsite(ctx, 20, 1, "approve retry ok")
	require.NoError(t, err)
	domAfterRetry, err := repo.GetDomainByID(ctx, pendingDom.ID)
	require.NoError(t, err)
	require.Equal(t, SubsiteDomainStatusActive, domAfterRetry.Status)
	require.True(t, domAfterRetry.IsPrimary)
}

type v13WildcardTestRepo struct {
	*stubSubsiteRepo
	nextID    int64
	deleteErr error
}

func (r *v13WildcardTestRepo) CreateDomain(_ context.Context, dom *SubsiteDomain) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.domainsByName[dom.Domain]; exists {
		return ErrSubsiteDomainExists
	}
	if r.nextID < 100 {
		r.nextID = 100
	}
	r.nextID++
	dom.ID = r.nextID
	dom.CreatedAt = time.Now().UTC()
	dom.UpdatedAt = dom.CreatedAt
	cp := *dom
	r.domainsByName[dom.Domain] = &cp
	return nil
}

func (r *v13WildcardTestRepo) DeleteDomain(_ context.Context, subsiteID, domainID int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.deleteErr != nil {
		return r.deleteErr
	}
	for name, d := range r.domainsByName {
		if d.ID == domainID && d.SubsiteID == subsiteID {
			delete(r.domainsByName, name)
			return nil
		}
	}
	return ErrSubsiteDomainNotFound
}

func TestV13_WildcardDailyClaimQuota_DeleteCooldown_AndBaseCertCap(t *testing.T) {
	ctx := context.Background()
	cfg := &config.Config{}
	cfg.Server.FrontendURL = "https://main.example.com"
	settingRepo := &wildcardTestSettingRepo{
		values: map[string]string{
			SettingKeyFrontendURL:                  "https://main.example.com",
			SettingKeySubsiteWildcardBaseDomains:   `["sites.neutral-hub.net","alt.neutral-hub2.org"]`,
			SettingKeySubsiteWildcardMaxPerSubsite: "10",
		},
	}
	settingSvc := NewSettingService(settingRepo, cfg)
	repo := &v13WildcardTestRepo{stubSubsiteRepo: newStubSubsiteRepo()}
	repo.subsitesByID[30] = &Subsite{ID: 30, OwnerUserID: 300, Status: SubsiteStatusActive, SiteName: "Studio Thirty"}
	repo.subsitesByID[31] = &Subsite{ID: 31, OwnerUserID: 301, Status: SubsiteStatusActive, SiteName: "Studio ThirtyOne"}

	limiter := &stubSubsiteTLSRateLimiter{allowed: true}
	svc := NewSubsiteService(repo, cfg, settingSvc, nil, limiter, nil)
	now := time.Date(2026, 12, 16, 10, 0, 0, 0, time.UTC)
	svc.ensureWildcardGuard().now = func() time.Time { return now }

	// 1. Failed duplicate-prefix claims must roll back daily quota so a legitimate owner
	// trying taken prefixes is never locked out for 24h.
	seedTaken, err := svc.ClaimWildcardDomain(ctx, 31, "taken", "sites.neutral-hub.net", false)
	require.NoError(t, err)
	require.Equal(t, "taken.sites.neutral-hub.net", seedTaken.Domain)
	for range 8 {
		_, dupErr := svc.ClaimWildcardDomain(ctx, 30, "taken", "sites.neutral-hub.net", false)
		require.ErrorIs(t, dupErr, ErrSubsiteDomainExists)
	}

	// Per-subsite daily wildcard claim quota (5/day) still has full 5 slots for subsite 30.
	var claimed []*SubsiteDomain
	for i := 1; i <= subsiteWildcardDailyClaimLimit; i++ {
		dom, err := svc.ClaimWildcardDomain(ctx, 30, fmt.Sprintf("shop%d", i), "sites.neutral-hub.net", false)
		require.NoError(t, err, "claim #%d within daily quota must succeed", i)
		claimed = append(claimed, dom)
	}
	_, err = svc.ClaimWildcardDomain(ctx, 30, "shop6", "sites.neutral-hub.net", false)
	require.ErrorIs(t, err, ErrSubsiteWildcardDailyQuotaExceeded, "6th claim in same UTC day must be blocked")

	// Next UTC day resets the daily quota.
	now = now.Add(24 * time.Hour)
	domNextDay, err := svc.ClaimWildcardDomain(ctx, 30, "shop6", "sites.neutral-hub.net", false)
	require.NoError(t, err)
	require.Equal(t, "shop6.sites.neutral-hub.net", domNextDay.Domain)

	// 2. Delete cooldown blocks rapid delete-delete and delete-then-reclaim churn on wildcard domains,
	// while allowing unverified mistyped custom domains (pending_dns, no DNSVerifiedAt) to be deleted freely.
	unverifiedCustom1 := &SubsiteDomain{
		ID:         4001,
		SubsiteID:  30,
		Domain:     "typo1.custom-shop.example",
		DomainType: SubsiteDomainTypeCustom,
		Status:     SubsiteDomainStatusPendingDNS,
		CertStatus: SubsiteCertStatusPendingDNS,
	}
	unverifiedCustom2 := &SubsiteDomain{
		ID:         4002,
		SubsiteID:  30,
		Domain:     "typo2.custom-shop.example",
		DomainType: SubsiteDomainTypeCustom,
		Status:     SubsiteDomainStatusPendingDNS,
		CertStatus: SubsiteCertStatusPendingDNS,
	}
	require.NoError(t, repo.CreateDomain(ctx, unverifiedCustom1))
	require.NoError(t, repo.CreateDomain(ctx, unverifiedCustom2))
	require.NoError(t, svc.DeleteDomain(ctx, 30, unverifiedCustom1.ID))
	require.NoError(t, svc.DeleteDomain(ctx, 30, unverifiedCustom2.ID))

	// Deleting a wildcard domain activates the 10m delete cooldown.
	require.NoError(t, svc.DeleteDomain(ctx, 30, claimed[0].ID))
	require.ErrorIs(t, svc.DeleteDomain(ctx, 30, claimed[1].ID), ErrSubsiteDomainDeleteCooldown)
	_, err = svc.ClaimWildcardDomain(ctx, 30, "churn1", "sites.neutral-hub.net", false)
	require.ErrorIs(t, err, ErrSubsiteDomainDeleteCooldown)

	// Even during wildcard delete cooldown, removing an unverified mistyped custom domain is allowed.
	unverifiedCustom3 := &SubsiteDomain{
		ID:         4003,
		SubsiteID:  30,
		Domain:     "typo3.custom-shop.example",
		DomainType: SubsiteDomainTypeCustom,
		Status:     SubsiteDomainStatusPendingDNS,
		CertStatus: SubsiteCertStatusPendingDNS,
	}
	require.NoError(t, repo.CreateDomain(ctx, unverifiedCustom3))
	require.NoError(t, svc.DeleteDomain(ctx, 30, unverifiedCustom3.ID))

	// AdminDeleteDomain bypasses owner delete cooldown.
	require.NoError(t, svc.AdminDeleteDomain(ctx, 30, claimed[1].ID))

	// After cooldown expires, owner can delete and claim again.
	now = now.Add(subsiteDomainDeleteCooldown + time.Second)
	_, err = svc.ClaimWildcardDomain(ctx, 30, "churn2", "sites.neutral-hub.net", false)
	require.NoError(t, err)

	// 3. Per-wildcard-base-domain daily new-cert issuance cap (30/day) in CheckTLSAsk:
	// deduplicated per domain, checked BEFORE Gate 4 AllowTLSAsk, and active certs never blocked.
	verifiedAt := now
	activeWildcard := &SubsiteDomain{
		ID:                 5000,
		SubsiteID:          31,
		Domain:             "live-active.sites.neutral-hub.net",
		DomainType:         SubsiteDomainTypeWildcard,
		WildcardBaseDomain: "sites.neutral-hub.net",
		WildcardPrefix:     "live-active",
		VerifyToken:        "wc-active",
		DNSVerifiedAt:      &verifiedAt,
		CertStatus:         SubsiteCertStatusActive,
		Status:             SubsiteDomainStatusActive,
	}
	require.NoError(t, repo.CreateDomain(ctx, activeWildcard))

	// Active cert asks do NOT consume the new-cert daily budget.
	for range 5 {
		require.NoError(t, svc.CheckTLSAsk(ctx, activeWildcard.Domain))
	}

	// Exhaust all 30 unique new-cert slots on sites.neutral-hub.net; repeated asks for cert01
	// must deduplicate and consume only 1 slot!
	for i := 1; i <= subsiteWildcardBaseCertDailyLimit; i++ {
		prefix := fmt.Sprintf("cert%02d", i)
		d := &SubsiteDomain{
			ID:                 int64(6000 + i),
			SubsiteID:          31,
			Domain:             prefix + ".sites.neutral-hub.net",
			DomainType:         SubsiteDomainTypeWildcard,
			WildcardBaseDomain: "sites.neutral-hub.net",
			WildcardPrefix:     prefix,
			VerifyToken:        fmt.Sprintf("wc-%d", i),
			DNSVerifiedAt:      &verifiedAt,
			CertStatus:         SubsiteCertStatusPendingCert,
			Status:             SubsiteDomainStatusActive,
		}
		require.NoError(t, repo.CreateDomain(ctx, d))
		require.NoError(t, svc.CheckTLSAsk(ctx, d.Domain), "new cert ask #%d must pass", i)
		if i == 1 {
			// Retries for the same domain must NOT consume additional slots.
			for range 4 {
				require.NoError(t, svc.CheckTLSAsk(ctx, d.Domain))
			}
		}
	}

	// 31st distinct new (pending_cert) ask on the same wildcard_base_domain is denied BEFORE Gate 4 AllowTLSAsk!
	overflowDom := &SubsiteDomain{
		ID:                 7001,
		SubsiteID:          31,
		Domain:             "cert31.sites.neutral-hub.net",
		DomainType:         SubsiteDomainTypeWildcard,
		WildcardBaseDomain: "sites.neutral-hub.net",
		WildcardPrefix:     "cert31",
		VerifyToken:        "wc-31",
		DNSVerifiedAt:      &verifiedAt,
		CertStatus:         SubsiteCertStatusPendingCert,
		Status:             SubsiteDomainStatusActive,
	}
	require.NoError(t, repo.CreateDomain(ctx, overflowDom))
	callsBeforeOverflow := limiter.calls
	require.ErrorIs(t, svc.CheckTLSAsk(ctx, overflowDom.Domain), ErrSubsiteTLSAskDenied)
	require.Equal(t, callsBeforeOverflow, limiter.calls, "Gate 5 base-domain cap denial must happen before Gate 4 AllowTLSAsk")

	// Already-admitted domain today (cert01) and active cert still pass even when daily cap is full!
	require.NoError(t, svc.CheckTLSAsk(ctx, "cert01.sites.neutral-hub.net"))
	require.NoError(t, svc.CheckTLSAsk(ctx, activeWildcard.Domain))

	// A different wildcard_base_domain has an independent daily budget.
	altDom := &SubsiteDomain{
		ID:                 7002,
		SubsiteID:          31,
		Domain:             "alt01.alt.neutral-hub2.org",
		DomainType:         SubsiteDomainTypeWildcard,
		WildcardBaseDomain: "alt.neutral-hub2.org",
		WildcardPrefix:     "alt01",
		VerifyToken:        "wc-alt01",
		DNSVerifiedAt:      &verifiedAt,
		CertStatus:         SubsiteCertStatusPendingCert,
		Status:             SubsiteDomainStatusActive,
	}
	require.NoError(t, repo.CreateDomain(ctx, altDom))
	require.NoError(t, svc.CheckTLSAsk(ctx, altDom.Domain))

	// 4. Active domain flipped to cert_status="error" by an HTTP 503 HTTPS probe (with valid TLS
	// handshake) MUST still pass CheckTLSAsk when the base domain's daily new-cert cap is exhausted!
	svc.httpsClient = &http.Client{
		Transport: wildcardProbeRoundTripFunc(func(_ *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusServiceUnavailable,
				Body:       io.NopCloser(strings.NewReader("origin 503")),
				Header:     make(http.Header),
				TLS:        &tls.ConnectionState{PeerCertificates: []*x509.Certificate{{}}},
			}, nil
		}),
	}
	httpsRes, httpsErr := svc.CheckDomainHTTPS(ctx, 31, activeWildcard.ID)
	require.NoError(t, httpsErr)
	require.Equal(t, SubsiteCertStatusError, httpsRes.CertStatus)
	reloadedActive, err := repo.GetDomainByID(ctx, activeWildcard.ID)
	require.NoError(t, err)
	require.Equal(t, SubsiteCertStatusError, reloadedActive.CertStatus)
	// Base cap on sites.neutral-hub.net is still completely full (30/30), yet renewal ask passes!
	require.NoError(t, svc.CheckTLSAsk(ctx, activeWildcard.Domain), "previously issued cert flipped to error by 503 probe must still pass CheckTLSAsk when base cap is full")

	// 5. Atomic SetNX delete cooldown reservation:
	// (a) DB failure releases reserved cooldown so owner is not locked out on failed delete;
	// (b) Redis-recovery merge checks local marker BEFORE accepting a positive Redis SetNX.
	redisStub := &stubWildcardRedisLimiter{tlsAllowed: true, deleteCooldownActive: false}
	svcRedis := NewSubsiteService(repo, cfg, settingSvc, nil, redisStub, nil)
	svcRedis.ensureWildcardGuard().now = func() time.Time { return now }

	repo.deleteErr = errors.New("transient db delete failure")
	require.Error(t, svcRedis.DeleteDomain(ctx, 30, claimed[2].ID))
	require.False(t, svcRedis.isDomainDeleteCooldownActive(ctx, 30), "failed DB delete must release reserved cooldown")
	require.Equal(t, 1, redisStub.releaseCalls)
	repo.deleteErr = nil

	// Simulate cooldown recorded locally during a transient Redis outage, then Redis recovers
	// returning false on IsDomainDeleteCooldownActive and true on ReserveDomainDeleteCooldown.
	require.True(t, svcRedis.ensureWildcardGuard().reserveDeleteCooldown(30, subsiteDomainDeleteCooldown))
	require.True(t, svcRedis.isDomainDeleteCooldownActive(ctx, 30), "local cooldown must merge with Redis false after Redis recovery")
	require.ErrorIs(t, svcRedis.DeleteDomain(ctx, 30, claimed[2].ID), ErrSubsiteDomainDeleteCooldown, "local marker must reject delete even when recovered Redis would return SetNX=true")

	// 6. Bounded in-memory fallback guard never grows past maxEntries under concurrency.
	guard := newSubsiteWildcardLocalGuard(8)
	var wg sync.WaitGroup
	for i := 1; i <= 40; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_ = guard.allowDailyClaim(int64(idx), 5)
			_ = guard.reserveDeleteCooldown(int64(idx), time.Minute)
			_ = guard.isDeleteCooldownActive(int64(idx))
			guard.markCertIssued(fmt.Sprintf("sub-%d.example.net", idx), subsiteTLSIssuedMarkerTTL)
			_ = guard.isCertIssued(fmt.Sprintf("sub-%d.example.net", idx))
			_ = guard.allowBaseTLSAsk(fmt.Sprintf("base-%d.example.net", idx), fmt.Sprintf("sub-%d.base-%d.example.net", idx, idx), 30)
		}(i)
	}
	wg.Wait()
	guard.mu.Lock()
	require.LessOrEqual(t, len(guard.dailyClaims), 8)
	require.LessOrEqual(t, len(guard.deleteCooldown), 8)
	require.LessOrEqual(t, len(guard.baseCerts), 8)
	require.LessOrEqual(t, len(guard.issuedDomains), 8)
	guard.mu.Unlock()
}

type wildcardProbeRoundTripFunc func(*http.Request) (*http.Response, error)

func (f wildcardProbeRoundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req)
}

type stubWildcardRedisLimiter struct {
	tlsAllowed           bool
	deleteCooldownActive bool
	releaseCalls         int
}

func (l *stubWildcardRedisLimiter) AllowTLSAsk(_ context.Context, _ string, _, _ int) (bool, error) {
	return l.tlsAllowed, nil
}
func (l *stubWildcardRedisLimiter) AllowWildcardClaim(_ context.Context, _ int64, _ int) (bool, error) {
	return true, nil
}
func (l *stubWildcardRedisLimiter) RollbackWildcardClaim(_ context.Context, _ int64) error {
	return nil
}
func (l *stubWildcardRedisLimiter) IsDomainDeleteCooldownActive(_ context.Context, _ int64) (bool, error) {
	return l.deleteCooldownActive, nil
}
func (l *stubWildcardRedisLimiter) ReserveDomainDeleteCooldown(_ context.Context, _ int64, _ time.Duration) (bool, error) {
	return !l.deleteCooldownActive, nil
}
func (l *stubWildcardRedisLimiter) ReleaseDomainDeleteCooldown(_ context.Context, _ int64) error {
	l.releaseCalls++
	return nil
}
func (l *stubWildcardRedisLimiter) AllowWildcardBaseTLSAsk(_ context.Context, _, _ string, _ int) (bool, error) {
	return true, nil
}
func (l *stubWildcardRedisLimiter) MarkDomainCertIssued(_ context.Context, _ string, _ time.Duration) error {
	return nil
}
func (l *stubWildcardRedisLimiter) IsDomainCertIssued(_ context.Context, _ string) (bool, error) {
	return false, nil
}

type stubWildcardConflictRepo struct {
	*stubSubsiteRepo
	domains []*SubsiteDomain
}

func (r *stubWildcardConflictRepo) ListWildcardDomainsByBaseAndPrefixes(_ context.Context, reserved map[string][]string) ([]SubsiteWildcardReservedConflict, error) {
	out := make([]SubsiteWildcardReservedConflict, 0)
	for _, d := range r.domains {
		if d.IsWildcard() && IsPlatformReservedWildcardPrefix(reserved, d.WildcardBaseDomain, d.WildcardPrefix) {
			out = append(out, SubsiteWildcardReservedConflict{
				DomainID:      d.ID,
				SubsiteID:     d.SubsiteID,
				SiteName:      "Existing Subsite",
				SubsiteStatus: SubsiteStatusActive,
				Domain:        d.Domain,
				BaseDomain:    d.WildcardBaseDomain,
				Prefix:        d.WildcardPrefix,
				Status:        d.Status,
				IsPrimary:     d.IsPrimary,
			})
		}
	}
	return out, nil
}

func TestSubsiteWildcardReservedPrefixes_ValidateClaimAndReportConflictsWithoutDisabling(t *testing.T) {
	ctx := context.Background()
	mem := newStubSubsiteRepo()
	mem.subsitesByID[50] = &Subsite{ID: 50, OwnerUserID: 500, Status: SubsiteStatusActive, SiteName: "Existing Subsite"}
	settingRepo := &wildcardTestSettingRepo{
		values: map[string]string{
			SettingKeySubsiteWildcardBaseDomains:   `["sites.neutral-hub.net"]`,
			SettingKeySubsiteWildcardMaxPerSubsite: "5",
		},
	}
	cfg := &config.Config{Server: config.ServerConfig{FrontendURL: "https://brand.example.com"}}
	settingSvc := NewSettingService(settingRepo, cfg)
	svc := NewSubsiteService(mem, cfg, settingSvc, nil, nil, nil)

	// 1. Existing claimed domain "shop.sites.neutral-hub.net" before admin reserves "shop".
	existing, err := svc.ClaimWildcardDomain(ctx, 50, "shop", "sites.neutral-hub.net", true)
	require.NoError(t, err)
	require.Equal(t, SubsiteDomainStatusActive, existing.Status)

	// 2. Attach conflict lister & save reserved prefixes -> reports conflict, does NOT deactivate existing domain.
	conflictRepo := &stubWildcardConflictRepo{
		stubSubsiteRepo: mem,
		domains:         []*SubsiteDomain{existing},
	}
	svc.repo = conflictRepo

	reservedIn := map[string][]string{
		"sites.neutral-hub.net": {"Shop", "shop", "VIP"},
	}
	res, err := svc.UpdateAdminSubsiteConfigWithWildcard(ctx, nil, SubsiteSelfApplyConfigUpdate{}, SubsiteWildcardConfigUpdate{
		ReservedPrefixes: &reservedIn,
	})
	require.NoError(t, err)
	require.Equal(t, map[string][]string{"sites.neutral-hub.net": {"shop", "vip"}}, res.WildcardReservedPrefixes)
	require.Len(t, res.WildcardReservedConflicts, 1)
	require.Equal(t, "shop.sites.neutral-hub.net", res.WildcardReservedConflicts[0].Domain)
	require.Equal(t, SubsiteDomainStatusActive, existing.Status, "existing domain must NOT be auto-disabled")

	// 3. New claim matching exact reserved prefix (case-insensitive) is rejected.
	_, err = svc.ClaimWildcardDomain(ctx, 50, "VIP", "sites.neutral-hub.net", false)
	require.ErrorIs(t, err, ErrSubsiteWildcardPrefixPlatformReserved)

	// 4. Similar prefix with suffix ("shop01") is still allowed.
	okDom, err := svc.ClaimWildcardDomain(ctx, 50, "shop01", "sites.neutral-hub.net", false)
	require.NoError(t, err)
	require.Equal(t, "shop01.sites.neutral-hub.net", okDom.Domain)

	// 5. Invalid prefix syntax & unconfigured base domain rejected.
	badLabel := map[string][]string{"sites.neutral-hub.net": {"-bad"}}
	_, err = ValidateWildcardReservedPrefixesUpdate(badLabel, []string{"sites.neutral-hub.net"}, false)
	require.Error(t, err)
	badBase := map[string][]string{"other.example.net": {"shop"}}
	_, err = ValidateWildcardReservedPrefixesUpdate(badBase, []string{"sites.neutral-hub.net"}, false)
	require.Error(t, err)
}
