//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type wildcardTestSettingRepo struct {
	values map[string]string
}

func (r *wildcardTestSettingRepo) Get(_ context.Context, key string) (*Setting, error) {
	v, ok := r.values[key]
	if !ok {
		return nil, ErrSettingNotFound
	}
	return &Setting{Key: key, Value: v}, nil
}

func (r *wildcardTestSettingRepo) GetValue(_ context.Context, key string) (string, error) {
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

	// Removing wildcard base domain from admin config fails closed on TLS ask for remaining wildcard domains.
	emptyBases := []string{}
	_, err = svc.UpdateAdminSubsiteConfigWithWildcard(ctx, nil, SubsiteSelfApplyConfigUpdate{}, SubsiteWildcardConfigUpdate{
		BaseDomains: &emptyBases,
	})
	require.NoError(t, err)
	require.ErrorIs(t, svc.CheckTLSAsk(ctx, "orbit.sites.neutral-hub.net"), ErrSubsiteTLSAskDenied)
}
