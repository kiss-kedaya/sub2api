//go:build unit

package service

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/service/announcement"
	"github.com/Wei-Shaw/sub2api/internal/service/captcha"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/stretchr/testify/require"
)

type stubSubsiteRepo struct {
	SubsiteRepository
	mu                  sync.Mutex
	subsitesByID        map[int64]*Subsite
	domainsByName       map[string]*SubsiteDomain
	userSubsite         map[int64]*int64
	lookupDomainCnt     int
	lookupIDCnt         int
	dailyNewUserCalls   int64
	bindBound           bool
	bindErr             error
	listDomainsErr      error
	updateDomainCertErr error
	onAfterDNSVerified  func(domainID int64)
	setPrimaryCalls     int
}

func newStubSubsiteRepo() *stubSubsiteRepo {
	return &stubSubsiteRepo{
		subsitesByID:  map[int64]*Subsite{},
		domainsByName: map[string]*SubsiteDomain{},
		userSubsite:   map[int64]*int64{},
		bindBound:     true,
	}
}

func (r *stubSubsiteRepo) GetTenantByDomain(_ context.Context, domain string) (*SubsiteTenant, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lookupDomainCnt++
	d, ok := r.domainsByName[domain]
	if !ok {
		return nil, ErrSubsiteDomainNotFound
	}
	sub, ok := r.subsitesByID[d.SubsiteID]
	if !ok {
		return nil, ErrSubsiteNotFound
	}
	tenant := sub.ToTenant(d.Domain, d.Status)
	tenant.DomainType = d.DomainType
	tenant.WildcardBaseDomain = d.WildcardBaseDomain
	return tenant, nil
}

func (r *stubSubsiteRepo) DeactivateWildcardDomainsNotInBasesAtomic(_ context.Context, allowedBases []string) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	allowed := make(map[string]struct{}, len(allowedBases))
	for _, b := range allowedBases {
		if nb, err := NormalizeSubsiteDomain(b); err == nil && nb != "" {
			allowed[nb] = struct{}{}
		}
	}
	var affected int64
	for _, d := range r.domainsByName {
		if d.DomainType != SubsiteDomainTypeWildcard {
			continue
		}
		if d.Status == SubsiteDomainStatusDisabled || d.Status == SubsiteDomainStatusRevoked {
			continue
		}
		base, _ := NormalizeSubsiteDomain(d.WildcardBaseDomain)
		if _, ok := allowed[base]; !ok {
			d.Status = SubsiteDomainStatusDisabled
			d.IsPrimary = false
			affected++
		}
	}
	return affected, nil
}

func (r *stubSubsiteRepo) GetPrimaryActiveDomain(_ context.Context, subsiteID int64) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, d := range r.domainsByName {
		if d.SubsiteID == subsiteID && d.Status == SubsiteDomainStatusActive {
			return d.Domain, nil
		}
	}
	return "", ErrSubsiteDomainNotFound
}

func (r *stubSubsiteRepo) GetDomainByName(_ context.Context, domain string) (*SubsiteDomain, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	d, ok := r.domainsByName[domain]
	if !ok {
		return nil, ErrSubsiteDomainNotFound
	}
	dCopy := *d
	return &dCopy, nil
}

func (r *stubSubsiteRepo) IncrementDailyNewUsers(_ context.Context, _ int64, _ time.Time, delta int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dailyNewUserCalls += delta
	return nil
}

func (r *stubSubsiteRepo) UpdateSubsiteStatus(_ context.Context, id int64, status string, _ *int64, _ *string) (*Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	sub, ok := r.subsitesByID[id]
	if !ok {
		return nil, ErrSubsiteNotFound
	}
	sub.Status = status
	cp := *sub
	return &cp, nil
}

func (r *stubSubsiteRepo) UpdateSubsiteBranding(_ context.Context, id int64, input SubsiteBrandUpdateInput) (*Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	sub, ok := r.subsitesByID[id]
	if !ok {
		return nil, ErrSubsiteNotFound
	}
	if input.SiteName != nil {
		sub.SiteName = *input.SiteName
	}
	if input.SiteSubtitle != nil {
		sub.SiteSubtitle = *input.SiteSubtitle
	}
	if input.LogoURL != nil {
		sub.LogoURL = *input.LogoURL
	}
	if input.ContactURL != nil {
		sub.ContactURL = *input.ContactURL
	}
	if input.FooterText != nil {
		sub.FooterText = *input.FooterText
	}
	if input.ModelPlazaDescription != nil {
		sub.ModelPlazaDescription = *input.ModelPlazaDescription
	}
	if input.ShowMainAnnouncements != nil {
		sub.ShowMainAnnouncements = *input.ShowMainAnnouncements
	}
	if input.ShowSelfOperatedMonitor != nil {
		sub.ShowSelfOperatedMonitor = *input.ShowSelfOperatedMonitor
	}
	if input.ShowRateChangeHints != nil {
		v := *input.ShowRateChangeHints
		sub.ShowRateChangeHints = &v
	}
	if input.UsageRankingPublicEnabled != nil {
		sub.UsageRankingPublicEnabled = *input.UsageRankingPublicEnabled
	}
	cp := *sub
	return &cp, nil
}

func (r *stubSubsiteRepo) ListGroupConfigsBySubsiteID(_ context.Context, _ int64) ([]SubsiteGroupConfig, error) {
	return nil, nil
}

func (r *stubSubsiteRepo) ListUserGroupRatesBySubsiteID(_ context.Context, _ int64) ([]SubsiteUserGroupRate, error) {
	return nil, nil
}

func (r *stubSubsiteRepo) GetDomainByID(_ context.Context, domainID int64) (*SubsiteDomain, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, d := range r.domainsByName {
		if d.ID == domainID {
			cp := *d
			return &cp, nil
		}
	}
	return nil, ErrSubsiteDomainNotFound
}

func (r *stubSubsiteRepo) UpdateDomainDNSVerified(_ context.Context, domainID int64, verifiedAt time.Time, status string) error {
	r.mu.Lock()
	var hook func(int64)
	found := false
	for _, d := range r.domainsByName {
		if d.ID == domainID {
			if d.Status == SubsiteDomainStatusDisabled || d.Status == SubsiteDomainStatusRevoked {
				r.mu.Unlock()
				return ErrSubsiteDomainNotVerified
			}
			t := verifiedAt
			d.DNSVerifiedAt = &t
			d.Status = status
			hook = r.onAfterDNSVerified
			found = true
			break
		}
	}
	r.mu.Unlock()
	if !found {
		return ErrSubsiteDomainNotFound
	}
	if hook != nil {
		hook(domainID)
	}
	return nil
}

func (r *stubSubsiteRepo) UpdateDomainCertStatus(_ context.Context, domainID int64, certStatus, lastError string, checkedAt time.Time, status string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.updateDomainCertErr != nil {
		return r.updateDomainCertErr
	}
	for _, d := range r.domainsByName {
		if d.ID == domainID {
			t := checkedAt
			d.CertStatus = certStatus
			d.CertLastError = lastError
			d.CertCheckedAt = &t
			d.Status = status
			return nil
		}
	}
	return ErrSubsiteDomainNotFound
}

func (r *stubSubsiteRepo) ActivateDomainIfNotDisabled(_ context.Context, domainID int64, certStatus, lastError string, checkedAt time.Time) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.updateDomainCertErr != nil {
		return r.updateDomainCertErr
	}
	for _, d := range r.domainsByName {
		if d.ID == domainID {
			if d.Status == SubsiteDomainStatusDisabled || d.Status == SubsiteDomainStatusRevoked {
				return ErrSubsiteDomainNotVerified
			}
			t := checkedAt
			d.CertStatus = certStatus
			d.CertLastError = lastError
			d.CertCheckedAt = &t
			d.Status = SubsiteDomainStatusActive
			return nil
		}
	}
	return ErrSubsiteDomainNotFound
}

func (r *stubSubsiteRepo) UpdateDomainCertStatusIfActive(_ context.Context, domainID int64, certStatus, lastError string, checkedAt time.Time) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.updateDomainCertErr != nil {
		return false, r.updateDomainCertErr
	}
	for _, d := range r.domainsByName {
		if d.ID == domainID {
			if d.Status != SubsiteDomainStatusActive {
				return false, nil
			}
			t := checkedAt
			d.CertStatus = certStatus
			d.CertLastError = lastError
			d.CertCheckedAt = &t
			return true, nil
		}
	}
	return false, nil
}

func (r *stubSubsiteRepo) CountDomainsByStatus(_ context.Context, status string) (int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	var count int64
	for _, d := range r.domainsByName {
		if d.Status == status {
			count++
		}
	}
	return count, nil
}

func (r *stubSubsiteRepo) CreateSubsite(_ context.Context, sub *Subsite) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if sub.ID == 0 {
		sub.ID = int64(len(r.subsitesByID) + 1000)
	}
	cp := *sub
	r.subsitesByID[sub.ID] = &cp
	return nil
}

func (r *stubSubsiteRepo) UpdateDomainStatus(_ context.Context, domainID int64, status string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, d := range r.domainsByName {
		if d.ID == domainID {
			d.Status = status
			return nil
		}
	}
	return ErrSubsiteDomainNotFound
}

func (r *stubSubsiteRepo) SetPrimaryDomain(_ context.Context, subsiteID, domainID int64) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.setPrimaryCalls++
	for _, d := range r.domainsByName {
		if d.SubsiteID == subsiteID {
			d.IsPrimary = d.ID == domainID
		}
	}
	return nil
}

func (r *stubSubsiteRepo) GetDomainWithSubsiteByDomain(_ context.Context, domain string) (*SubsiteDomain, *Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lookupDomainCnt++
	d, ok := r.domainsByName[domain]
	if !ok {
		return nil, nil, ErrSubsiteDomainNotFound
	}
	sub, ok := r.subsitesByID[d.SubsiteID]
	if !ok {
		return nil, nil, ErrSubsiteNotFound
	}
	dCopy := *d
	sCopy := *sub
	return &dCopy, &sCopy, nil
}

func (r *stubSubsiteRepo) GetSubsiteByID(_ context.Context, id int64) (*Subsite, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.lookupIDCnt++
	sub, ok := r.subsitesByID[id]
	if !ok {
		return nil, ErrSubsiteNotFound
	}
	sCopy := *sub
	return &sCopy, nil
}

func (r *stubSubsiteRepo) ListDomainsBySubsiteID(_ context.Context, subsiteID int64) ([]SubsiteDomain, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.listDomainsErr != nil {
		return nil, r.listDomainsErr
	}
	var out []SubsiteDomain
	for _, d := range r.domainsByName {
		if d.SubsiteID == subsiteID {
			out = append(out, *d)
		}
	}
	return out, nil
}

func (r *stubSubsiteRepo) GetUserSubsiteID(_ context.Context, userID int64) (*int64, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	id, ok := r.userSubsite[userID]
	if !ok || id == nil {
		return nil, nil
	}
	v := *id
	return &v, nil
}

func (r *stubSubsiteRepo) BindUserSubsiteIfEmpty(_ context.Context, userID, subsiteID int64) (bool, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.bindErr != nil {
		return false, r.bindErr
	}
	if !r.bindBound {
		return false, nil
	}
	if existing, ok := r.userSubsite[userID]; ok && existing != nil {
		return false, nil
	}
	v := subsiteID
	r.userSubsite[userID] = &v
	return true, nil
}

type stubSubsiteDNSResolver struct {
	txtRecords    map[string][]string
	cname         map[string]string
	ipAddrs       map[string][]net.IPAddr
	err           error
	lastTXTLookup string
}

func (d *stubSubsiteDNSResolver) LookupTXT(_ context.Context, name string) ([]string, error) {
	d.lastTXTLookup = name
	if d.err != nil {
		return nil, d.err
	}
	return d.txtRecords[strings.ToLower(strings.TrimSuffix(name, "."))], nil
}

func (d *stubSubsiteDNSResolver) LookupCNAME(_ context.Context, host string) (string, error) {
	if d.err != nil {
		return "", d.err
	}
	return d.cname[strings.ToLower(strings.TrimSuffix(host, "."))], nil
}

func (d *stubSubsiteDNSResolver) LookupIPAddr(_ context.Context, host string) ([]net.IPAddr, error) {
	if d.err != nil {
		return nil, d.err
	}
	return d.ipAddrs[strings.ToLower(strings.TrimSuffix(host, "."))], nil
}

type stubSubsiteTLSRateLimiter struct {
	allowed bool
	err     error
	calls   int
}

func (l *stubSubsiteTLSRateLimiter) AllowTLSAsk(_ context.Context, _ string, _, _ int) (bool, error) {
	l.calls++
	if l.err != nil {
		return false, l.err
	}
	return l.allowed, nil
}

type memSubsiteTicketStore struct {
	mu      sync.Mutex
	tickets map[string]*SubsiteOAuthTicket
}

func newMemSubsiteTicketStore() *memSubsiteTicketStore {
	return &memSubsiteTicketStore{tickets: map[string]*SubsiteOAuthTicket{}}
}

func (s *memSubsiteTicketStore) StoreSubsiteOAuthTicket(_ context.Context, hash string, ticket *SubsiteOAuthTicket, _ time.Duration) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	cp := *ticket
	s.tickets[hash] = &cp
	return nil
}

func (s *memSubsiteTicketStore) ConsumeSubsiteOAuthTicket(_ context.Context, hash string) (*SubsiteOAuthTicket, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	t, ok := s.tickets[hash]
	if !ok {
		return nil, ErrSubsiteOAuthTicketInvalid
	}
	delete(s.tickets, hash)
	cp := *t
	return &cp, nil
}

type stubAffiliateBinder struct {
	calls [][2]int64
}

func (b *stubAffiliateBinder) BindInviterIfEmpty(_ context.Context, userID, inviterID int64) (bool, error) {
	b.calls = append(b.calls, [2]int64{userID, inviterID})
	return true, nil
}

func TestNormalizeSubsiteDomain(t *testing.T) {
	t.Run("accepts valid domains and IDN punycode", func(t *testing.T) {
		got, err := NormalizeSubsiteDomain("  API.Sub-Site.Example.COM. ")
		require.NoError(t, err)
		require.Equal(t, "api.sub-site.example.com", got)

		idn, err := NormalizeSubsiteDomain("测试.example.com")
		require.NoError(t, err)
		require.True(t, strings.HasPrefix(idn, "xn--"))
		require.True(t, strings.HasSuffix(idn, ".example.com"))
	})

	t.Run("rejects malformed domains, wildcards, internal hosts, and IP/non-canonical IPv4 literals", func(t *testing.T) {
		bad := []string{
			"",
			"localhost",
			"foo.localhost",
			"api.internal",
			"app.local",
			"*.example.com",
			"https://sub.example.com",
			"sub.example.com:443",
			"sub.example.com/path",
			"sub.example.com\r\n",
			"sub\\example.com",
			"127.0.0.1",
			"8.8.8.8",
			"::1",
			"[::1]",
			"127.1",
			"2130706433",
			"0x7f000001",
			"0177.0.0.1",
			"0xa9fea9fe",
			"-bad.example.com",
			"bad-.example.com",
		}
		for _, raw := range bad {
			_, err := NormalizeSubsiteDomain(raw)
			require.Error(t, err, "expected domain %q to be rejected", raw)
		}
	})
}

func TestSanitizeSubsiteBrandURL(t *testing.T) {
	got, err := SanitizeSubsiteBrandURL("", true)
	require.NoError(t, err)
	require.Equal(t, "", got)

	got, err = SanitizeSubsiteBrandURL("https://cdn.example.com/assets/logo.png", true)
	require.NoError(t, err)
	require.Equal(t, "https://cdn.example.com/assets/logo.png", got)

	bad := []string{
		"http://cdn.example.com/logo.png",
		"javascript:alert(1)",
		"data:image/png;base64,AAAA",
		"https://cdn.example.com/logo.svg",
		"https://cdn.example.com/logo.svgz",
		"https://cdn.example.com/image?format=svg",
		"https://user:pass@cdn.example.com/logo.png",
		"https://127.0.0.1/logo.png",
		"https://169.254.169.254/latest/meta-data",
		"https://127.1/logo.png",
		"https://0xa9fea9fe/logo.png",
		"https://localhost/logo.png",
		"https://cdn.example.com/logo.png\r\nX-Injected: 1",
		"https://cdn.example.com\\evil.com/logo.png",
	}
	for _, raw := range bad {
		_, err := SanitizeSubsiteBrandURL(raw, true)
		require.Error(t, err, "expected brand url %q to be rejected", raw)
	}
}

func TestSubsiteService_CheckTLSAsk_FourGates(t *testing.T) {
	ctx := context.Background()
	verifiedAt := time.Now().UTC()
	repo := newStubSubsiteRepo()
	repo.subsitesByID[10] = &Subsite{ID: 10, OwnerUserID: 100, Status: SubsiteStatusActive, SiteName: "Alpha"}
	repo.subsitesByID[11] = &Subsite{ID: 11, OwnerUserID: 101, Status: SubsiteStatusSuspended, SiteName: "Suspended"}
	repo.domainsByName["ok.example.com"] = &SubsiteDomain{
		ID: 1, SubsiteID: 10, Domain: "ok.example.com", Status: SubsiteDomainStatusDNSVerified, VerifyToken: "tok-ok-123", DNSVerifiedAt: &verifiedAt,
	}
	repo.domainsByName["pending.example.com"] = &SubsiteDomain{
		ID: 2, SubsiteID: 10, Domain: "pending.example.com", Status: SubsiteDomainStatusPendingDNS, VerifyToken: "tok-pend",
	}
	repo.domainsByName["susp.example.com"] = &SubsiteDomain{
		ID: 3, SubsiteID: 11, Domain: "susp.example.com", Status: SubsiteDomainStatusActive, VerifyToken: "tok-susp", DNSVerifiedAt: &verifiedAt,
	}
	repo.domainsByName["cname.example.com"] = &SubsiteDomain{
		ID: 4, SubsiteID: 10, Domain: "cname.example.com", Status: SubsiteDomainStatusActive, VerifyToken: "tok-cname", DNSVerifiedAt: &verifiedAt,
	}
	repo.domainsByName["unverified-ts.example.com"] = &SubsiteDomain{
		ID: 5, SubsiteID: 10, Domain: "unverified-ts.example.com", Status: SubsiteDomainStatusDNSVerified, VerifyToken: "tok-ok-123", DNSVerifiedAt: nil,
	}
	repo.domainsByName["wrong-cname.example.com"] = &SubsiteDomain{
		ID: 6, SubsiteID: 10, Domain: "wrong-cname.example.com", Status: SubsiteDomainStatusActive, VerifyToken: "tok-wrong-cname", DNSVerifiedAt: &verifiedAt,
	}

	dns := &stubSubsiteDNSResolver{
		txtRecords: map[string][]string{
			"_kedaya-verify.ok.example.com": {"tok-ok-123"},
		},
		cname: map[string]string{
			"cname.example.com":       "edge.cname.example.com.",
			"wrong-cname.example.com": "evil.other.example.net.",
		},
	}
	limiter := &stubSubsiteTLSRateLimiter{allowed: true}
	cfg := &config.Config{
		Subsite: config.SubsiteConfig{
			CnameTarget:                "edge.cname.example.com",
			ReservedDomains:            []string{"main.example.com"},
			TLSCertRatePerDomainPerDay: 5,
			TLSCertGlobalPerMinute:     10,
		},
	}
	svc := NewSubsiteService(repo, cfg, nil, nil, limiter, nil)
	svc.SetDNSResolver(dns)

	// Gate 1: invalid & reserved domains denied immediately (including subdomains of CnameTarget)
	require.ErrorIs(t, svc.CheckTLSAsk(ctx, "127.0.0.1"), ErrSubsiteTLSAskDenied)
	require.ErrorIs(t, svc.CheckTLSAsk(ctx, "main.example.com"), ErrSubsiteTLSAskDenied)
	require.ErrorIs(t, svc.CheckTLSAsk(ctx, "sub.main.example.com"), ErrSubsiteTLSAskDenied)
	require.ErrorIs(t, svc.CheckTLSAsk(ctx, "evil.edge.cname.example.com"), ErrSubsiteTLSAskDenied)

	// Gate 2: missing / pending_dns / suspended subsite / missing dns_verified_at denied
	require.ErrorIs(t, svc.CheckTLSAsk(ctx, "unknown.example.com"), ErrSubsiteTLSAskDenied)
	require.ErrorIs(t, svc.CheckTLSAsk(ctx, "pending.example.com"), ErrSubsiteTLSAskDenied)
	require.ErrorIs(t, svc.CheckTLSAsk(ctx, "susp.example.com"), ErrSubsiteTLSAskDenied)
	require.ErrorIs(t, svc.CheckTLSAsk(ctx, "unverified-ts.example.com"), ErrSubsiteTLSAskDenied)

	// Gate 3 + Gate 4 pass: TXT fallback match succeeds (with absolute FQDN trailing dot),
	// AND CNAME directly pointing to platform edge target succeeds without TXT;
	// foreign/unpointed CNAME without TXT MUST be denied.
	require.NoError(t, svc.CheckTLSAsk(ctx, "OK.EXAMPLE.COM."))
	require.Equal(t, "_kedaya-verify.ok.example.com.", dns.lastTXTLookup)
	require.NoError(t, svc.CheckTLSAsk(ctx, "cname.example.com"))
	require.ErrorIs(t, svc.CheckTLSAsk(ctx, "wrong-cname.example.com"), ErrSubsiteTLSAskDenied)

	// Gate 3 fail: DNS TXT mismatch
	dns.txtRecords["_kedaya-verify.ok.example.com"] = []string{"wrong-token"}
	require.ErrorIs(t, svc.CheckTLSAsk(ctx, "ok.example.com"), ErrSubsiteTLSAskDenied)
	dns.txtRecords["_kedaya-verify.ok.example.com"] = []string{"tok-ok-123"}

	// Gate 4 fail: rate limit exceeded, Redis error fail-closed, AND nil limiter fail-closed
	limiter.allowed = false
	require.ErrorIs(t, svc.CheckTLSAsk(ctx, "ok.example.com"), ErrSubsiteTLSAskDenied)
	limiter.allowed = true
	limiter.err = errors.New("redis down")
	require.ErrorIs(t, svc.CheckTLSAsk(ctx, "ok.example.com"), ErrSubsiteTLSAskDenied)

	nilLimiterSvc := NewSubsiteService(repo, cfg, nil, nil, nil, nil)
	nilLimiterSvc.SetDNSResolver(dns)
	require.ErrorIs(t, nilLimiterSvc.CheckTLSAsk(ctx, "ok.example.com"), ErrSubsiteTLSAskDenied)
}

func TestSubsiteService_ApprovePromotesVerifiedDomainsAndPreservesActiveCert(t *testing.T) {
	ctx := context.Background()
	verifiedAt := time.Now().UTC()
	repo := newStubSubsiteRepo()
	repo.subsitesByID[80] = &Subsite{ID: 80, OwnerUserID: 800, Status: SubsiteStatusPending, SiteName: "PendingSub"}
	repo.domainsByName["pre.example.com"] = &SubsiteDomain{
		ID: 801, SubsiteID: 80, Domain: "pre.example.com",
		Status: SubsiteDomainStatusDNSVerified, CertStatus: SubsiteCertStatusPendingDNS,
		VerifyToken: "tok-801", DNSVerifiedAt: &verifiedAt,
	}
	dns := &stubSubsiteDNSResolver{
		txtRecords: map[string][]string{"_kedaya-verify.pre.example.com": {"tok-801"}},
	}
	svc := NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)
	svc.SetDNSResolver(dns)

	// Approving subsite promotes dns_verified domain -> active + primary so middleware recognizes it immediately
	sub, err := svc.ApproveSubsite(ctx, 80, 1, "approved")
	require.NoError(t, err)
	require.Equal(t, SubsiteStatusActive, sub.Status)

	tenant, err := svc.ResolveActiveTenantByDomain(ctx, "pre.example.com")
	require.NoError(t, err)
	require.True(t, tenant.IsActive())
	require.True(t, repo.domainsByName["pre.example.com"].IsPrimary)
	require.Equal(t, SubsiteCertStatusPendingCert, repo.domainsByName["pre.example.com"].CertStatus)

	// Re-running VerifyDomainDNS on an already cert_status=active domain must NOT downgrade cert_status
	repo.domainsByName["pre.example.com"].CertStatus = SubsiteCertStatusActive
	updated, method, err := svc.VerifyDomainDNS(ctx, 80, 801)
	require.NoError(t, err)
	require.Equal(t, "txt", method)
	require.Equal(t, SubsiteCertStatusActive, updated.CertStatus)
}

func TestPaymentOrderSubsiteID_NeverPoachesMainUserAndOAuthCountsNewUsers(t *testing.T) {
	ctx := context.Background()
	subID := int64(50)
	tenantCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID: subID, OwnerUserID: 500, Status: SubsiteStatusActive, Domain: "pay.example.com", DomainStatus: SubsiteDomainStatusActive,
	})

	// Main-site user browsing a subsite host must NOT have their order tagged to that subsite
	mainUser := &User{ID: 1, SubsiteID: nil}
	require.Nil(t, resolvePaymentOrderSubsiteID(tenantCtx, mainUser))

	// Subsite user paying from main site keeps their attributed subsite_id on the order
	subUser := &User{ID: 2, SubsiteID: &subID}
	gotSubID := resolvePaymentOrderSubsiteID(ctx, subUser)
	require.NotNil(t, gotSubID)
	require.Equal(t, subID, *gotSubID)

	// OAuth new-user registration increments daily new_users even when users.subsite_id was persisted during Create
	repo := newStubSubsiteRepo()
	repo.subsitesByID[subID] = &Subsite{ID: subID, OwnerUserID: 500, Status: SubsiteStatusActive}
	binder := &stubAffiliateBinder{}
	subSvc := NewSubsiteService(repo, &config.Config{}, nil, nil, nil, binder)
	authSvc := &AuthService{subsiteService: subSvc}

	newOAuthUser := &User{ID: 777, SubsiteID: &subID}
	authSvc.bindOAuthAffiliate(tenantCtx, newOAuthUser, "", nil)
	require.Equal(t, int64(1), repo.dailyNewUserCalls)
	require.Len(t, binder.calls, 1)
	require.Equal(t, [2]int64{777, 500}, binder.calls[0])
}

func TestSubsiteService_CacheNegativeCachingAndInvalidation(t *testing.T) {
	ctx := context.Background()
	repo := newStubSubsiteRepo()
	repo.subsitesByID[20] = &Subsite{ID: 20, OwnerUserID: 200, Status: SubsiteStatusActive, SiteName: "Beta"}
	repo.domainsByName["beta.example.com"] = &SubsiteDomain{ID: 1, SubsiteID: 20, Domain: "beta.example.com", Status: SubsiteDomainStatusActive}

	svc := NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)
	invalidated := 0
	svc.OnInvalidate(func() { invalidated++ })

	// Positive cache hit
	t1, found, err := svc.ResolveTenantForMiddleware(ctx, "beta.example.com")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, int64(20), t1.ID)

	t2, found, err := svc.ResolveTenantForMiddleware(ctx, "BETA.EXAMPLE.COM")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, int64(20), t2.ID)
	require.Equal(t, 1, repo.lookupDomainCnt)

	// Negative cache hit
	_, found, err = svc.ResolveTenantForMiddleware(ctx, "missing.example.com")
	require.NoError(t, err)
	require.False(t, found)
	_, found, err = svc.ResolveTenantForMiddleware(ctx, "missing.example.com")
	require.NoError(t, err)
	require.False(t, found)
	require.Equal(t, 2, repo.lookupDomainCnt)

	// Invalidation clears cache and triggers listener
	svc.InvalidateLocalCaches()
	require.Equal(t, 1, invalidated)
	_, found, err = svc.ResolveTenantForMiddleware(ctx, "beta.example.com")
	require.NoError(t, err)
	require.True(t, found)
	require.Equal(t, 3, repo.lookupDomainCnt)
}

func TestSubsiteOAuthBrokerService_SingleUseAndDomainBinding(t *testing.T) {
	ctx := context.Background()
	repo := newStubSubsiteRepo()
	repo.subsitesByID[30] = &Subsite{ID: 30, OwnerUserID: 300, Status: SubsiteStatusActive, SiteName: "Gamma"}
	repo.domainsByName["gamma.example.com"] = &SubsiteDomain{ID: 1, SubsiteID: 30, Domain: "gamma.example.com", Status: SubsiteDomainStatusActive}
	repo.subsitesByID[31] = &Subsite{ID: 31, OwnerUserID: 301, Status: SubsiteStatusActive, SiteName: "Delta"}
	repo.domainsByName["delta.example.com"] = &SubsiteDomain{ID: 2, SubsiteID: 31, Domain: "delta.example.com", Status: SubsiteDomainStatusActive}

	svc := NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)
	store := newMemSubsiteTicketStore()
	broker := NewSubsiteOAuthBrokerService(store, svc)

	// 1. Happy path + open-redirect sanitization
	ticket, err := broker.IssueTicket(ctx, 999, 30, "gamma.example.com", "https://evil.example.com/phish", "github")
	require.NoError(t, err)
	require.NotEmpty(t, ticket)

	consumed, err := broker.ConsumeTicket(ctx, ticket, "gamma.example.com")
	require.NoError(t, err)
	require.Equal(t, int64(999), consumed.UserID)
	require.Equal(t, int64(30), consumed.SubsiteID)
	require.Equal(t, "gamma.example.com", consumed.Domain)
	require.Equal(t, "/dashboard", consumed.RedirectTo)

	// 2. Replay attack fails
	_, err = broker.ConsumeTicket(ctx, ticket, "gamma.example.com")
	require.ErrorIs(t, err, ErrSubsiteOAuthTicketInvalid)

	// 3. Cross-domain theft fails AND consumes/destroys ticket
	ticket2, err := broker.IssueTicket(ctx, 999, 30, "gamma.example.com", "/keys", "google")
	require.NoError(t, err)
	_, err = broker.ConsumeTicket(ctx, ticket2, "delta.example.com")
	require.ErrorIs(t, err, ErrSubsiteOAuthTicketInvalid)
	_, err = broker.ConsumeTicket(ctx, ticket2, "gamma.example.com")
	require.ErrorIs(t, err, ErrSubsiteOAuthTicketInvalid)
}

func TestSubsiteService_BindUserToSubsiteIfEmpty(t *testing.T) {
	ctx := context.Background()
	repo := newStubSubsiteRepo()
	repo.subsitesByID[40] = &Subsite{ID: 40, OwnerUserID: 400, Status: SubsiteStatusActive}
	repo.subsitesByID[41] = &Subsite{ID: 41, OwnerUserID: 401, Status: SubsiteStatusActive}
	binder := &stubAffiliateBinder{}
	svc := NewSubsiteService(repo, &config.Config{}, nil, nil, nil, binder)

	// Regular user binds subsite and owner as affiliate inviter
	bound, err := svc.BindUserToSubsiteIfEmpty(ctx, 501, 40)
	require.NoError(t, err)
	require.True(t, bound)
	require.Len(t, binder.calls, 1)
	require.Equal(t, [2]int64{501, 400}, binder.calls[0])

	// Re-binding existing user must NOT steal attribution or re-bind inviter
	bound, err = svc.BindUserToSubsiteIfEmpty(ctx, 501, 41)
	require.NoError(t, err)
	require.False(t, bound)
	require.Len(t, binder.calls, 1)
	require.Equal(t, int64(40), *repo.userSubsite[501])

	// Owner self-binding skips self-bind & self-invite
	bound, err = svc.BindUserToSubsiteIfEmpty(ctx, 400, 40)
	require.NoError(t, err)
	require.False(t, bound)
	require.Len(t, binder.calls, 1)
}

type stubTurnstileVerifier struct {
	resp *captcha.TurnstileVerifyResponse
}

func (v *stubTurnstileVerifier) VerifyToken(_ context.Context, _, _, _ string) (*captcha.TurnstileVerifyResponse, error) {
	return v.resp, nil
}

type stubActiveDomainChecker map[string]bool

func (m stubActiveDomainChecker) IsActiveDomain(_ context.Context, domain string) bool {
	return m[domain]
}

func TestTurnstileService_SubsiteHostnameValidation(t *testing.T) {
	ctx := context.Background()
	cfg := &config.Config{Server: config.ServerConfig{FrontendURL: "https://main.example.com"}}
	settingSvc := NewSettingService(nil, cfg)

	verifier := &stubTurnstileVerifier{resp: &captcha.TurnstileVerifyResponse{Success: true}}
	svc := NewTurnstileService(settingSvc, verifier)
	svc.SetSubsiteDomainChecker(stubActiveDomainChecker{"sub.example.com": true})

	// Empty hostname allowed for legacy mock compatibility
	require.NoError(t, svc.ValidateVerifiedHostname(ctx, ""))
	// Main host allowed on main-site request
	require.NoError(t, svc.ValidateVerifiedHostname(ctx, "main.example.com"))
	// Active subsite host MUST be REJECTED on main-site request (no SubsiteTenant in ctx)
	require.ErrorIs(t, svc.ValidateVerifiedHostname(ctx, "sub.example.com"), captcha.ErrTurnstileVerificationFailed)
	require.ErrorIs(t, svc.ValidateVerifiedHostname(ctx, "SUB.EXAMPLE.COM."), captcha.ErrTurnstileVerificationFailed)
	// Active subsite host allowed ONLY when matching active SubsiteTenant is in ctx
	subCtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID: 1, Status: SubsiteStatusActive, Domain: "sub.example.com", DomainStatus: SubsiteDomainStatusActive,
	})
	require.NoError(t, svc.ValidateVerifiedHostname(subCtx, "SUB.EXAMPLE.COM."))
	require.ErrorIs(t, svc.ValidateVerifiedHostname(subCtx, "main.example.com"), captcha.ErrTurnstileVerificationFailed)
	// Unknown attacker host rejected
	require.ErrorIs(t, svc.ValidateVerifiedHostname(ctx, "evil.example.com"), captcha.ErrTurnstileVerificationFailed)
	// Control chars rejected
	require.ErrorIs(t, svc.ValidateVerifiedHostname(ctx, "sub.example.com\r\n"), captcha.ErrTurnstileVerificationFailed)

	// Unconfigured main site (no frontend_url / api_base_url / ReservedDomains):
	// allows verified non-subsite tokens while still rejecting active subsite domains.
	unconfiguredSvc := NewTurnstileService(NewSettingService(nil, &config.Config{}), verifier)
	unconfiguredSvc.SetSubsiteDomainChecker(stubActiveDomainChecker{"sub.example.com": true})
	require.NoError(t, unconfiguredSvc.ValidateVerifiedHostname(ctx, "fresh-install.example.com"))
	require.ErrorIs(t, unconfiguredSvc.ValidateVerifiedHostname(ctx, "sub.example.com"), captcha.ErrTurnstileVerificationFailed)
}

func TestAnnouncementVisibleForUser_SubsiteIsolation(t *testing.T) {
	ctx := context.Background()
	subA := int64(10)
	subB := int64(20)

	mainOnly := announcement.Announcement{ID: 1, Status: announcement.AnnouncementStatusActive, SubsiteID: nil, ShowOnSubsites: false}
	mainBroadcast := announcement.Announcement{ID: 2, Status: announcement.AnnouncementStatusActive, SubsiteID: nil, ShowOnSubsites: true}
	subAAnn := announcement.Announcement{ID: 3, Status: announcement.AnnouncementStatusActive, SubsiteID: &subA}
	subBAnn := announcement.Announcement{ID: 4, Status: announcement.AnnouncementStatusActive, SubsiteID: &subB}

	mainUser := &User{ID: 1, SubsiteID: nil}
	subAUser := &User{ID: 2, SubsiteID: &subA}

	// Main user sees main announcements only, never subsite announcements
	require.True(t, announcementVisibleForUserSubsite(ctx, mainUser, mainOnly))
	require.True(t, announcementVisibleForUserSubsite(ctx, mainUser, mainBroadcast))
	require.False(t, announcementVisibleForUserSubsite(ctx, mainUser, subAAnn))
	require.False(t, announcementVisibleForUserSubsite(ctx, mainUser, subBAnn))

	// Subsite A user ONLY sees subsite A announcements, never any main-site announcements (even with legacy ShowOnSubsites=true) or subsite B
	require.False(t, announcementVisibleForUserSubsite(ctx, subAUser, mainOnly))
	require.False(t, announcementVisibleForUserSubsite(ctx, subAUser, mainBroadcast))
	require.True(t, announcementVisibleForUserSubsite(ctx, subAUser, subAAnn))
	require.False(t, announcementVisibleForUserSubsite(ctx, subAUser, subBAnn))

	// Request arriving under Subsite B tenant context strictly isolates to Subsite B (never main-site announcements)
	ctxSubB := WithSubsiteTenant(ctx, &SubsiteTenant{ID: subB, Status: SubsiteStatusActive, Domain: "b.example.com", DomainStatus: SubsiteDomainStatusActive})
	require.False(t, announcementVisibleForUserSubsite(ctxSubB, mainUser, mainOnly))
	require.False(t, announcementVisibleForUserSubsite(ctxSubB, mainUser, mainBroadcast))
	require.False(t, announcementVisibleForUserSubsite(ctxSubB, mainUser, subAAnn))
	require.True(t, announcementVisibleForUserSubsite(ctxSubB, mainUser, subBAnn))
}

func TestPaymentService_TryCanonicalizeActiveSubsiteReturnURL(t *testing.T) {
	ctx := context.Background()
	repo := newStubSubsiteRepo()
	repo.subsitesByID[50] = &Subsite{ID: 50, OwnerUserID: 500, Status: SubsiteStatusActive, SiteName: "PaySub"}
	repo.domainsByName["pay.example.com"] = &SubsiteDomain{ID: 1, SubsiteID: 50, Domain: "pay.example.com", Status: SubsiteDomainStatusActive}
	subSvc := NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)

	paySvc := &PaymentService{}
	paySvc.SetSubsiteService(subSvc)

	subID := int64(50)
	otherSubID := int64(99)
	subUser := &User{ID: 1, SubsiteID: &subID}
	otherUser := &User{ID: 2, SubsiteID: &otherSubID}

	// Valid HTTPS subsite return URL for matching user's subsite
	got, matched, err := paySvc.tryCanonicalizeActiveSubsiteReturnURLWithSrcHost(ctx, "https://pay.example.com/payment/result", "", subUser)
	require.NoError(t, err)
	require.True(t, matched)
	require.Equal(t, "https://pay.example.com/payment/result", got)

	// Valid via request tenant context
	tenantCtx := WithSubsiteTenant(ctx, &SubsiteTenant{ID: 50, Status: SubsiteStatusActive, Domain: "pay.example.com", DomainStatus: SubsiteDomainStatusActive})
	got, matched, err = paySvc.tryCanonicalizeActiveSubsiteReturnURLWithSrcHost(tenantCtx, "https://PAY.EXAMPLE.COM/payment/result", "", otherUser)
	require.NoError(t, err)
	require.True(t, matched)
	require.Equal(t, "https://pay.example.com/payment/result", got)

	// HTTP downgrade rejected (not matched)
	_, matched, err = paySvc.tryCanonicalizeActiveSubsiteReturnURLWithSrcHost(ctx, "http://pay.example.com/payment/result", "", subUser)
	require.NoError(t, err)
	require.False(t, matched)

	// Other subsite / unattributed user cannot bounce to another subsite
	_, matched, err = paySvc.tryCanonicalizeActiveSubsiteReturnURLWithSrcHost(ctx, "https://pay.example.com/payment/result", "", otherUser)
	require.NoError(t, err)
	require.False(t, matched)

	// Control chars & backslashes return explicit 400 error
	_, _, err = paySvc.tryCanonicalizeActiveSubsiteReturnURLWithSrcHost(ctx, "https://pay.example.com/payment/result\r\n", "", subUser)
	require.Error(t, err)
	_, _, err = paySvc.tryCanonicalizeActiveSubsiteReturnURLWithSrcHost(ctx, "https://pay.example.com\\evil.com/payment/result", "", subUser)
	require.Error(t, err)

	// Query params rejected
	_, _, err = paySvc.tryCanonicalizeActiveSubsiteReturnURLWithSrcHost(ctx, "https://pay.example.com/payment/result?next=https://evil.com", "", subUser)
	require.Error(t, err)
}

func TestNotificationEmailService_SubsiteBrandingResolution(t *testing.T) {
	ctx := context.Background()
	repo := newStubSubsiteRepo()
	subID := int64(60)
	repo.subsitesByID[60] = &Subsite{ID: 60, OwnerUserID: 600, Status: SubsiteStatusActive, SiteName: "BrandSub"}
	repo.domainsByName["mail.example.com"] = &SubsiteDomain{ID: 1, SubsiteID: 60, Domain: "mail.example.com", Status: SubsiteDomainStatusActive, IsPrimary: true}
	repo.userSubsite[701] = &subID

	subSvc := NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)
	emailSvc := &NotificationEmailService{}
	emailSvc.SetSubsiteService(subSvc)

	siteName, origin := emailSvc.resolveSubsiteEmailBrand(ctx, 701)
	require.Equal(t, "BrandSub", siteName)
	require.Equal(t, "https://mail.example.com", origin)

	// Main user gets empty override (falls back to main site)
	siteName, origin = emailSvc.resolveSubsiteEmailBrand(ctx, 702)
	require.Equal(t, "", siteName)
	require.Equal(t, "", origin)

	// URL rewrite helper replaces main-site origin cleanly without touching external hosts
	require.Equal(t,
		"https://mail.example.com/purchase?tab=balance",
		rewriteURLOriginForSubsiteCandidates("https://main.example.com/purchase?tab=balance", []string{"https://main.example.com"}, "https://mail.example.com"),
	)
	require.Equal(t,
		"https://mail.example.com/tickets/42",
		rewriteURLOriginForSubsiteCandidates("/tickets/42", []string{"https://main.example.com"}, "https://mail.example.com"),
	)
	require.Equal(t,
		"https://other.example.com/external",
		rewriteURLOriginForSubsiteCandidates("https://other.example.com/external", []string{"https://main.example.com"}, "https://mail.example.com"),
	)
}

func TestVerifySubsiteDomainDNS_RequiresAbsoluteFQDNAndTXTOwnership(t *testing.T) {
	ctx := context.Background()
	dns := &stubSubsiteDNSResolver{
		txtRecords: map[string][]string{
			"_kedaya-verify.owned.example.com": {"kv-secret-token"},
		},
		cname: map[string]string{
			"cname-ok.example.com":    "edge.cname.example.com.",
			"wrong-cname.example.com": "other.provider.example.net.",
		},
		ipAddrs: map[string][]net.IPAddr{
			"edge.cname.example.com": {{IP: net.ParseIP("198.51.100.10")}, {IP: net.ParseIP("198.51.100.11")}},
			"apex-ok.example.com":    {{IP: net.ParseIP("198.51.100.10")}},
			"cf-proxied.example.com": {{IP: net.ParseIP("203.0.113.55")}},
			"mixed-edge.example.com": {{IP: net.ParseIP("198.51.100.10")}, {IP: net.ParseIP("203.0.113.55")}},
			"mixed-priv.example.com": {{IP: net.ParseIP("198.51.100.10")}, {IP: net.ParseIP("127.0.0.1")}},
		},
	}

	// 1. Primary path (TXT-free): CNAME directly pointing to edge target passes without TXT.
	method, verified, err := VerifySubsiteDomainDNS(ctx, dns, "cname-ok.example.com", "kv-unused", "edge.cname.example.com")
	require.NoError(t, err)
	require.True(t, verified)
	require.Equal(t, "cname", method)

	// 2. Apex / CNAME-flattening path (TXT-free): public A record subset of edge IPs passes.
	method, verified, err = VerifySubsiteDomainDNS(ctx, dns, "apex-ok.example.com", "kv-unused", "edge.cname.example.com")
	require.NoError(t, err)
	require.True(t, verified)
	require.Equal(t, "a_record", method)

	// 3. Reject foreign IP (e.g. Cloudflare proxy), mixed edge+foreign, mixed edge+private, and mismatched CNAME.
	for _, badDom := range []string{"cf-proxied.example.com", "mixed-edge.example.com", "mixed-priv.example.com", "wrong-cname.example.com"} {
		m, ok, vErr := VerifySubsiteDomainDNS(ctx, dns, badDom, "kv-other-token", "edge.cname.example.com")
		require.NoError(t, vErr, "domain=%s", badDom)
		require.False(t, ok, "domain=%s should fail DNS verification", badDom)
		require.Empty(t, m, "domain=%s", badDom)
	}

	// 4. Legacy TXT fallback passes and queries absolute FQDN with trailing dot.
	method, verified, err = VerifySubsiteDomainDNS(ctx, dns, "owned.example.com", "kv-secret-token", "edge.cname.example.com")
	require.NoError(t, err)
	require.True(t, verified)
	require.Equal(t, "txt", method)
	require.Equal(t, "_kedaya-verify.owned.example.com.", dns.lastTXTLookup)
}

type stubPasswordResetUserRepo struct {
	UserRepository
	usersByEmail map[string]*User
}

func (r *stubPasswordResetUserRepo) GetByEmail(_ context.Context, email string) (*User, error) {
	if u, ok := r.usersByEmail[email]; ok {
		cp := *u
		return &cp, nil
	}
	return nil, ErrUserNotFound
}

func TestAuthService_PreparePasswordReset_SubsiteIsolation(t *testing.T) {
	ctx := context.Background()
	subA := int64(10)
	subB := int64(20)
	subSusp := int64(30)

	subRepo := newStubSubsiteRepo()
	subRepo.subsitesByID[subA] = &Subsite{ID: subA, OwnerUserID: 100, Status: SubsiteStatusActive, SiteName: "Subsite Alpha"}
	subRepo.subsitesByID[subB] = &Subsite{ID: subB, OwnerUserID: 200, Status: SubsiteStatusActive, SiteName: "Subsite Beta"}
	subRepo.subsitesByID[subSusp] = &Subsite{ID: subSusp, OwnerUserID: 300, Status: SubsiteStatusSuspended, SiteName: "Subsite Susp"}
	subRepo.domainsByName["sub-a.example.com"] = &SubsiteDomain{ID: 1, SubsiteID: subA, Domain: "sub-a.example.com", Status: SubsiteDomainStatusActive, IsPrimary: true}
	subRepo.domainsByName["sub-b.example.com"] = &SubsiteDomain{ID: 2, SubsiteID: subB, Domain: "sub-b.example.com", Status: SubsiteDomainStatusActive, IsPrimary: true}
	subRepo.domainsByName["susp.example.com"] = &SubsiteDomain{ID: 3, SubsiteID: subSusp, Domain: "susp.example.com", Status: SubsiteDomainStatusActive, IsPrimary: true}

	userRepo := &stubPasswordResetUserRepo{
		usersByEmail: map[string]*User{
			"main@example.com":      {ID: 1, Email: "main@example.com", Role: RoleUser, Status: StatusActive, SubsiteID: nil},
			"admin@example.com":     {ID: 2, Email: "admin@example.com", Role: RoleAdmin, Status: StatusActive, SubsiteID: nil},
			"admin-sub@example.com": {ID: 3, Email: "admin-sub@example.com", Role: RoleAdmin, Status: StatusActive, SubsiteID: &subA},
			"user-a@example.com":    {ID: 4, Email: "user-a@example.com", Role: RoleUser, Status: StatusActive, SubsiteID: &subA},
			"user-b@example.com":    {ID: 5, Email: "user-b@example.com", Role: RoleUser, Status: StatusActive, SubsiteID: &subB},
			"user-susp@example.com": {ID: 6, Email: "user-susp@example.com", Role: RoleUser, Status: StatusActive, SubsiteID: &subSusp},
		},
	}

	subSvc := NewSubsiteService(subRepo, &config.Config{}, nil, nil, nil, nil)
	authSvc := &AuthService{userRepo: userRepo, subsiteService: subSvc}

	// Simulate request arriving on Subsite A's host (attacker or legitimate subsite host).
	subACtx := WithSubsiteTenant(ctx, &SubsiteTenant{
		ID: subA, OwnerUserID: 100, Status: SubsiteStatusActive, Domain: "sub-a.example.com", DomainStatus: SubsiteDomainStatusActive, SiteName: "Subsite Alpha",
	})
	mainURL := "https://main.example.com"

	// Main-site user MUST receive main-site reset URL (never hijacked to Subsite A)
	siteName, resetURL, tenant, ok := authSvc.preparePasswordResetWithSubsite(subACtx, "main@example.com", mainURL)
	require.True(t, ok)
	require.Nil(t, tenant)
	require.Equal(t, "AI API Gateway", siteName)
	require.Equal(t, "https://main.example.com/reset-password", resetURL)

	// Admins (even if SubsiteID is set) MUST ALWAYS receive main-site reset URL
	for _, email := range []string{"admin@example.com", "admin-sub@example.com"} {
		siteName, resetURL, tenant, ok = authSvc.preparePasswordResetWithSubsite(subACtx, email, mainURL)
		require.True(t, ok)
		require.Nil(t, tenant)
		require.Equal(t, "AI API Gateway", siteName)
		require.Equal(t, "https://main.example.com/reset-password", resetURL)
	}

	// Subsite A non-admin user receives Subsite A's reset URL
	siteName, resetURL, tenant, ok = authSvc.preparePasswordResetWithSubsite(subACtx, "user-a@example.com", mainURL)
	require.True(t, ok)
	require.NotNil(t, tenant)
	require.Equal(t, subA, tenant.ID)
	require.Equal(t, "Subsite Alpha", siteName)
	require.Equal(t, "https://sub-a.example.com/reset-password", resetURL)

	// Subsite B user requested from Subsite A's host receives Subsite B's OWN URL, never Subsite A's
	siteName, resetURL, tenant, ok = authSvc.preparePasswordResetWithSubsite(subACtx, "user-b@example.com", mainURL)
	require.True(t, ok)
	require.NotNil(t, tenant)
	require.Equal(t, subB, tenant.ID)
	require.Equal(t, "Subsite Beta", siteName)
	require.Equal(t, "https://sub-b.example.com/reset-password", resetURL)

	// Suspended subsite user falls back to main-site URL
	siteName, resetURL, tenant, ok = authSvc.preparePasswordResetWithSubsite(subACtx, "user-susp@example.com", mainURL)
	require.True(t, ok)
	require.Nil(t, tenant)
	require.Equal(t, "AI API Gateway", siteName)
	require.Equal(t, "https://main.example.com/reset-password", resetURL)
}

func TestSubsiteService_ApproveSubsite_PropagatesErrorsAndRetriesIdempotently(t *testing.T) {
	ctx := context.Background()
	verifiedAt := time.Now().UTC()
	repo := newStubSubsiteRepo()
	repo.subsitesByID[90] = &Subsite{ID: 90, OwnerUserID: 900, Status: SubsiteStatusPending, SiteName: "RetrySub"}
	repo.domainsByName["retry.example.com"] = &SubsiteDomain{
		ID: 901, SubsiteID: 90, Domain: "retry.example.com",
		Status: SubsiteDomainStatusDNSVerified, CertStatus: SubsiteCertStatusPendingDNS,
		VerifyToken: "tok-901", DNSVerifiedAt: &verifiedAt,
	}
	svc := NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)

	// 1. ListDomainsBySubsiteID failure propagates error instead of returning silent success
	repo.listDomainsErr = errors.New("db list failure")
	_, err := svc.ApproveSubsite(ctx, 90, 1, "approve-try-1")
	require.Error(t, err)
	require.Contains(t, err.Error(), "db list failure")
	require.Equal(t, SubsiteStatusActive, repo.subsitesByID[90].Status)
	require.Equal(t, SubsiteDomainStatusDNSVerified, repo.domainsByName["retry.example.com"].Status)

	// 2. UpdateDomainCertStatus failure propagates error
	repo.listDomainsErr = nil
	repo.updateDomainCertErr = errors.New("db promote failure")
	_, err = svc.ApproveSubsite(ctx, 90, 1, "approve-try-2")
	require.Error(t, err)
	require.Contains(t, err.Error(), "db promote failure")

	// 3. Idempotent retry on already-active subsite promotes remaining dns_verified domain & sets primary
	repo.updateDomainCertErr = nil
	sub, err := svc.ApproveSubsite(ctx, 90, 1, "approve-try-3")
	require.NoError(t, err)
	require.Equal(t, SubsiteStatusActive, sub.Status)
	require.Equal(t, SubsiteDomainStatusActive, repo.domainsByName["retry.example.com"].Status)
	require.True(t, repo.domainsByName["retry.example.com"].IsPrimary)
}

func (r *stubSubsiteRepo) CreateDomain(_ context.Context, dom *SubsiteDomain) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.domainsByName[dom.Domain]; exists {
		return ErrSubsiteDomainExists
	}
	dom.ID = int64(len(r.domainsByName) + 100)
	dom.CreatedAt = time.Now().UTC()
	dom.UpdatedAt = dom.CreatedAt
	cp := *dom
	r.domainsByName[dom.Domain] = &cp
	return nil
}

type stubSubsiteAtomicSettingRepo struct {
	SettingRepository
	mu           sync.Mutex
	values       map[string]string
	uncachedHits int
	onReadHook   func()
}

func (r *stubSubsiteAtomicSettingRepo) Get(_ context.Context, key string) (*Setting, error) {
	v, err := r.GetValue(context.Background(), key)
	if err != nil {
		return nil, err
	}
	return &Setting{Key: key, Value: v}, nil
}

func (r *stubSubsiteAtomicSettingRepo) GetValue(_ context.Context, key string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if v, ok := r.values[key]; ok {
		return v, nil
	}
	return "", ErrSettingNotFound
}

func (r *stubSubsiteAtomicSettingRepo) GetMultiple(_ context.Context, keys []string) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make(map[string]string, len(keys))
	for _, k := range keys {
		if v, ok := r.values[k]; ok {
			out[k] = v
		}
	}
	return out, nil
}

func (r *stubSubsiteAtomicSettingRepo) GetValueUncached(_ context.Context, key string) (string, error) {
	r.mu.Lock()
	r.uncachedHits++
	v, ok := r.values[key]
	hook := r.onReadHook
	r.mu.Unlock()
	if hook != nil {
		hook()
	}
	if ok {
		return v, nil
	}
	return "", ErrSettingNotFound
}

func (r *stubSubsiteAtomicSettingRepo) Set(_ context.Context, key, value string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.values == nil {
		r.values = map[string]string{}
	}
	r.values[key] = value
	return nil
}

func (r *stubSubsiteAtomicSettingRepo) SetMultiple(_ context.Context, settings map[string]string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.values == nil {
		r.values = map[string]string{}
	}
	for k, v := range settings {
		r.values[k] = v
	}
	return nil
}

func (r *stubSubsiteAtomicSettingRepo) CompareAndSwapValue(_ context.Context, _ string, _ *string, _ string) (bool, error) {
	return false, nil
}

func TestSubsiteService_ResolveAndUpdateCnameTarget_DBFallbackValidationAndCache(t *testing.T) {
	ctx := context.Background()
	repo := newStubSubsiteRepo()
	repo.subsitesByID[10] = &Subsite{ID: 10, OwnerUserID: 100, Status: SubsiteStatusActive, SiteName: "Alpha"}
	settingRepo := &stubSubsiteAtomicSettingRepo{values: map[string]string{}}
	cfg := &config.Config{
		Subsite: config.SubsiteConfig{
			CnameTarget: "env-cname.example.com",
		},
	}
	settingSvc := NewSettingService(settingRepo, cfg)
	svc := NewSubsiteService(repo, cfg, settingSvc, nil, nil, nil)

	// 1. Initial unset DB -> falls back to env default
	eff, dbVal, envVal := svc.ResolveCnameTarget(ctx)
	require.Equal(t, "env-cname.example.com", eff)
	require.Equal(t, "", dbVal)
	require.Equal(t, "env-cname.example.com", envVal)
	require.Equal(t, 1, settingRepo.uncachedHits)

	// Cached on second read
	eff, _, _ = svc.ResolveCnameTarget(ctx)
	require.Equal(t, "env-cname.example.com", eff)
	require.Equal(t, 1, settingRepo.uncachedHits)

	// 2. Valid DB override takes precedence over env default and invalidates cache
	require.NoError(t, settingSvc.SetRawSetting(ctx, SettingKeySubsiteCnameTarget, "db-edge.example.com"))
	svc.InvalidateCaches(ctx)

	eff, dbVal, envVal = svc.ResolveCnameTarget(ctx)
	require.Equal(t, "db-edge.example.com", eff)
	require.Equal(t, "db-edge.example.com", dbVal)
	require.Equal(t, "env-cname.example.com", envVal)
	require.Equal(t, 2, settingRepo.uncachedHits)

	// 3. Reserved domain protection blocks DB-configured CNAME target and its subdomains
	_, err := svc.AddDomain(ctx, 10, "db-edge.example.com")
	require.ErrorIs(t, err, ErrSubsiteDomainReserved)
	_, err = svc.AddDomain(ctx, 10, "sub.db-edge.example.com")
	require.ErrorIs(t, err, ErrSubsiteDomainReserved)

	// 4. Empty string clears DB override and reverts to env fallback
	require.NoError(t, settingSvc.SetRawSetting(ctx, SettingKeySubsiteCnameTarget, ""))
	svc.InvalidateCaches(ctx)
	eff, dbVal, _ = svc.ResolveCnameTarget(ctx)
	require.Equal(t, "env-cname.example.com", eff)
	require.Equal(t, "", dbVal)
}

func TestSubsiteService_VerifyDomainDNS_AutoApproveAndCWE863(t *testing.T) {
	ctx := context.Background()
	repo := newStubSubsiteRepo()
	repo.subsitesByID[10] = &Subsite{
		ID: 10, OwnerUserID: 100, Status: SubsiteStatusActive, SiteName: "AutoSub", AutoApproveDomains: true,
	}
	repo.subsitesByID[11] = &Subsite{
		ID: 11, OwnerUserID: 101, Status: SubsiteStatusActive, SiteName: "LegacyFlagFalseSub", AutoApproveDomains: false,
	}
	repo.subsitesByID[12] = &Subsite{
		ID: 12, OwnerUserID: 102, Status: SubsiteStatusPending, SiteName: "PendingSub", AutoApproveDomains: true,
	}
	repo.subsitesByID[13] = &Subsite{
		ID: 13, OwnerUserID: 103, Status: SubsiteStatusSuspended, SiteName: "SuspendedSub", AutoApproveDomains: true,
	}
	repo.domainsByName["auto.example.com"] = &SubsiteDomain{
		ID: 1, SubsiteID: 10, Domain: "auto.example.com", VerifyToken: "kv-auto", Status: SubsiteDomainStatusPendingDNS, CertStatus: SubsiteCertStatusPendingDNS,
	}
	repo.domainsByName["legacy-false.example.com"] = &SubsiteDomain{
		ID: 2, SubsiteID: 11, Domain: "legacy-false.example.com", VerifyToken: "kv-manual", Status: SubsiteDomainStatusPendingDNS, CertStatus: SubsiteCertStatusPendingDNS,
	}
	repo.domainsByName["pending-sub.example.com"] = &SubsiteDomain{
		ID: 3, SubsiteID: 12, Domain: "pending-sub.example.com", VerifyToken: "kv-pend", Status: SubsiteDomainStatusPendingDNS, CertStatus: SubsiteCertStatusPendingDNS,
	}
	repo.domainsByName["cname-only.example.com"] = &SubsiteDomain{
		ID: 4, SubsiteID: 10, Domain: "cname-only.example.com", VerifyToken: "kv-cname-only", Status: SubsiteDomainStatusPendingDNS, CertStatus: SubsiteCertStatusPendingDNS,
	}
	repo.domainsByName["disabled.example.com"] = &SubsiteDomain{
		ID: 5, SubsiteID: 10, Domain: "disabled.example.com", VerifyToken: "kv-disabled", Status: SubsiteDomainStatusDisabled, CertStatus: SubsiteCertStatusPendingCert,
	}
	repo.domainsByName["revoked.example.com"] = &SubsiteDomain{
		ID: 6, SubsiteID: 10, Domain: "revoked.example.com", VerifyToken: "kv-revoked", Status: SubsiteDomainStatusRevoked, CertStatus: SubsiteCertStatusPendingCert,
	}
	repo.domainsByName["suspended-sub.example.com"] = &SubsiteDomain{
		ID: 7, SubsiteID: 13, Domain: "suspended-sub.example.com", VerifyToken: "kv-susp", Status: SubsiteDomainStatusPendingDNS, CertStatus: SubsiteCertStatusPendingDNS,
	}
	repo.domainsByName["already-live.example.com"] = &SubsiteDomain{
		ID: 8, SubsiteID: 10, Domain: "already-live.example.com", VerifyToken: "kv-live", Status: SubsiteDomainStatusActive, CertStatus: SubsiteCertStatusActive, IsPrimary: false,
	}
	repo.domainsByName["unpointed.example.com"] = &SubsiteDomain{
		ID: 9, SubsiteID: 10, Domain: "unpointed.example.com", VerifyToken: "kv-unpointed", Status: SubsiteDomainStatusPendingDNS, CertStatus: SubsiteCertStatusPendingDNS,
	}

	dns := &stubSubsiteDNSResolver{
		txtRecords: map[string][]string{
			"_kedaya-verify.auto.example.com":          {"kv-auto"},
			"_kedaya-verify.legacy-false.example.com":  {"kv-manual"},
			"_kedaya-verify.pending-sub.example.com":   {"kv-pend"},
			"_kedaya-verify.disabled.example.com":      {"kv-disabled"},
			"_kedaya-verify.revoked.example.com":       {"kv-revoked"},
			"_kedaya-verify.suspended-sub.example.com": {"kv-susp"},
			"_kedaya-verify.already-live.example.com":  {"kv-live"},
		},
		cname: map[string]string{
			"cname-only.example.com": "edge.example.com.",
			"disabled.example.com":   "edge.example.com.",
			"revoked.example.com":    "edge.example.com.",
		},
	}
	cfg := &config.Config{Subsite: config.SubsiteConfig{CnameTarget: "edge.example.com"}}
	svc := NewSubsiteService(repo, cfg, nil, nil, nil, nil)
	svc.SetDNSResolver(dns)
	consoleSvc := NewSubsiteConsoleService(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	// CNAME pointing directly to edge auto-activates without TXT!
	updatedCname, cnameMethod, err := svc.VerifyDomainDNS(ctx, 10, 4)
	require.NoError(t, err)
	require.Equal(t, "cname", cnameMethod)
	require.Equal(t, SubsiteDomainStatusActive, updatedCname.Status)
	require.Equal(t, SubsiteCertStatusPendingCert, updatedCname.CertStatus)

	// Unpointed domain (neither CNAME nor TXT) fails VerifyDomainDNS and cannot be activated
	_, _, err = svc.VerifyDomainDNS(ctx, 10, 9)
	require.ErrorIs(t, err, ErrSubsiteDomainNotVerified)
	_, err = consoleSvc.AdminActivateDomain(ctx, 10, 9)
	require.Error(t, err)
	require.Contains(t, err.Error(), "DNS ownership must be verified")

	// Admin-disabled / revoked domains cannot self-revive even with matching CNAME + TXT
	_, _, err = svc.VerifyDomainDNS(ctx, 10, 5)
	require.ErrorIs(t, err, ErrSubsiteDomainNotVerified)
	_, _, err = svc.VerifyDomainDNS(ctx, 10, 6)
	require.ErrorIs(t, err, ErrSubsiteDomainNotVerified)

	// Active subsite with auto_approve_domains=true -> promotes to active + pending_cert (already has active domain 8)
	updatedAuto, method, err := svc.VerifyDomainDNS(ctx, 10, 1)
	require.NoError(t, err)
	require.Equal(t, "txt", method)
	require.Equal(t, SubsiteDomainStatusActive, updatedAuto.Status)
	require.Equal(t, SubsiteCertStatusPendingCert, updatedAuto.CertStatus)
	require.NotNil(t, updatedAuto.DNSVerifiedAt)

	// Active subsite with legacy auto_approve_domains=false -> ALSO auto-activates + promotes first domain to primary without manual approval
	updatedLegacy, method, err := svc.VerifyDomainDNS(ctx, 11, 2)
	require.NoError(t, err)
	require.Equal(t, "txt", method)
	require.Equal(t, SubsiteDomainStatusActive, updatedLegacy.Status)
	require.Equal(t, SubsiteCertStatusPendingCert, updatedLegacy.CertStatus)
	require.NotNil(t, updatedLegacy.DNSVerifiedAt)
	require.True(t, updatedLegacy.IsPrimary)

	// Re-verifying an already active domain preserves cert_status=active without downgrading
	updatedLive, _, err := svc.VerifyDomainDNS(ctx, 10, 8)
	require.NoError(t, err)
	require.Equal(t, SubsiteDomainStatusActive, updatedLive.Status)
	require.Equal(t, SubsiteCertStatusActive, updatedLive.CertStatus)

	// AdminDisableDomain + AdminActivateDomain workflow remains intact
	disabledDom, err := consoleSvc.AdminDisableDomain(ctx, 11, 2)
	require.NoError(t, err)
	require.Equal(t, SubsiteDomainStatusDisabled, disabledDom.Status)
	reactivatedDom, err := consoleSvc.AdminActivateDomain(ctx, 11, 2)
	require.NoError(t, err)
	require.Equal(t, SubsiteDomainStatusActive, reactivatedDom.Status)

	// Pending / suspended subsites stay dns_verified until the subsite itself is active
	updatedPendSub, _, err := svc.VerifyDomainDNS(ctx, 12, 3)
	require.NoError(t, err)
	require.Equal(t, SubsiteDomainStatusDNSVerified, updatedPendSub.Status)
	updatedSuspSub, _, err := svc.VerifyDomainDNS(ctx, 13, 7)
	require.NoError(t, err)
	require.Equal(t, SubsiteDomainStatusDNSVerified, updatedSuspSub.Status)
}

func TestSubsiteService_VerifyDomainDNS_ConcurrentAdminDisablePreventsReactivation(t *testing.T) {
	ctx := context.Background()
	repo := newStubSubsiteRepo()
	repo.subsitesByID[20] = &Subsite{ID: 20, OwnerUserID: 200, Status: SubsiteStatusActive, AutoApproveDomains: true}
	repo.domainsByName["race.example.com"] = &SubsiteDomain{
		ID: 201, SubsiteID: 20, Domain: "race.example.com",
		Status: SubsiteDomainStatusPendingDNS, CertStatus: SubsiteCertStatusPendingDNS, VerifyToken: "tok-race",
	}
	resolver := &stubSubsiteDNSResolver{
		txtRecords: map[string][]string{
			"_kedaya-verify.race.example.com": {"tok-race"},
		},
	}
	svc := NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)
	svc.SetDNSResolver(resolver)
	consoleSvc := NewSubsiteConsoleService(svc, nil, nil, nil, nil, nil, nil, nil, nil, nil)

	// Simulate an admin disabling the domain right after UpdateDomainDNSVerified succeeds
	// and before auto-activation runs (CWE-367 TOCTOU window).
	repo.onAfterDNSVerified = func(domainID int64) {
		_, disableErr := consoleSvc.AdminDisableDomain(ctx, 20, domainID)
		require.NoError(t, disableErr)
	}

	_, _, err := svc.VerifyDomainDNS(ctx, 20, 201)
	require.ErrorIs(t, err, ErrSubsiteDomainNotVerified)
	dom, getErr := repo.GetDomainByID(ctx, 201)
	require.NoError(t, getErr)
	require.Equal(t, SubsiteDomainStatusDisabled, dom.Status)
	require.False(t, dom.IsPrimary)
	require.Equal(t, 0, repo.setPrimaryCalls)
}

func TestSubsitePricing_DiscountedWholesaleFloorAndSafetyGuard(t *testing.T) {
	fPtr := func(v float64) *float64 { return &v }

	// 1. ComputeSubsiteFloorRate honors discounted wholesale floor (< base), marked-up floor (> base), and low-rate precision
	require.InDelta(t, 0.24, ComputeSubsiteFloorRate(0.30, fPtr(0.24)), 1e-9)
	require.InDelta(t, 0.016, ComputeSubsiteFloorRate(0.02, fPtr(0.016)), 1e-9)
	require.InDelta(t, 0.45, ComputeSubsiteFloorRate(0.30, fPtr(0.45)), 1e-9)
	require.InDelta(t, 0.30, ComputeSubsiteFloorRate(0.30, nil), 1e-9)
	require.InDelta(t, 0.30, ComputeSubsiteFloorRate(0.30, fPtr(0)), 1e-9)
	require.InDelta(t, 0.30, ComputeSubsiteFloorRate(0.30, fPtr(-0.1)), 1e-9)

	// 2. Active subsite with enabled distributable group enjoys discounted wholesale floor 0.24x
	activeSubID := int64(50)
	suspSubID := int64(51)
	pendingSubID := int64(52)
	discountFloor := 0.24
	distGroups := map[int64]SubsiteDistributableGroup{
		10: {ID: 10, Name: "Claude Discount", RateMultiplier: 0.30, SubsiteDistributable: true, SubsiteMinRateMultiplier: &discountFloor},
		11: {ID: 11, Name: "Closed Dist", RateMultiplier: 0.30, SubsiteDistributable: false, SubsiteMinRateMultiplier: &discountFloor},
	}
	activeSnap := &cachedSubsitePricingSnapshot{
		found: true,
		subsite: &Subsite{
			ID:                   activeSubID,
			OwnerUserID:          1,
			Status:               SubsiteStatusActive,
			MaxMarkupRatio:       3.0,
			CommissionFreezeDays: 7,
		},
		groupConfigs: map[int64]SubsiteGroupConfig{
			10: {SubsiteID: activeSubID, GroupID: 10, Enabled: true, RateMultiplier: 0.30},  // matches main-site 0.30x, earns 0.06x spread
			11: {SubsiteID: activeSubID, GroupID: 11, Enabled: false, RateMultiplier: 0.30}, // disabled in subsite
		},
		userRates: map[string]float64{
			"901:10": 0.10, // below wholesale floor 0.24 -> clamped up to 0.24
			"902:10": 0.24, // exact wholesale floor -> 0 spread
		},
	}

	// Owner sets 0.30x (same as main site) against 0.24x wholesale floor -> eligible for 0.06x spread
	resSameAsMain := evaluateSubsiteRate(activeSnap, distGroups, nil, 900, 10, 0.30)
	require.True(t, resSameAsMain.Applied)
	require.InDelta(t, 0.30, resSameAsMain.EffectiveRate, 1e-9)
	require.InDelta(t, 0.24, resSameAsMain.FloorRate, 1e-9)
	require.True(t, resSameAsMain.EligibleForSpread)

	billed, platformCost, spread := ComputeSubsiteSpreadDecimal(3.0, 10.0, resSameAsMain.EffectiveRate, resSameAsMain.FloorRate, resSameAsMain.EligibleForSpread)
	require.Equal(t, "3", billed.String())
	require.Equal(t, "2.4", platformCost.String())
	require.Equal(t, "0.6", spread.String())

	// L2 rate below wholesale floor clamps up to 0.24x
	resClamped := evaluateSubsiteRate(activeSnap, distGroups, nil, 901, 10, 0.30)
	require.InDelta(t, 0.24, resClamped.EffectiveRate, 1e-9)
	require.InDelta(t, 0.24, resClamped.FloorRate, 1e-9)
	require.False(t, resClamped.EligibleForSpread)

	// 3. Safety guard: suspended/pending subsite, non-distributable group, or disabled group NEVER gets discounted floor below main-site 0.30x
	suspSnap := &cachedSubsitePricingSnapshot{
		found:        true,
		subsite:      &Subsite{ID: suspSubID, OwnerUserID: 2, Status: SubsiteStatusSuspended, MaxMarkupRatio: 3.0},
		groupConfigs: map[int64]SubsiteGroupConfig{10: {SubsiteID: suspSubID, GroupID: 10, Enabled: true, RateMultiplier: 0.24}},
	}
	resSusp := evaluateSubsiteRate(suspSnap, distGroups, nil, 900, 10, 0.30)
	require.InDelta(t, 0.30, resSusp.EffectiveRate, 1e-9)
	require.InDelta(t, 0.30, resSusp.FloorRate, 1e-9)
	require.False(t, resSusp.EligibleForSpread)

	pendSnap := &cachedSubsitePricingSnapshot{
		found:        true,
		subsite:      &Subsite{ID: pendingSubID, OwnerUserID: 3, Status: SubsiteStatusPending, MaxMarkupRatio: 3.0},
		groupConfigs: map[int64]SubsiteGroupConfig{10: {SubsiteID: pendingSubID, GroupID: 10, Enabled: true, RateMultiplier: 0.24}},
	}
	resPend := evaluateSubsiteRate(pendSnap, distGroups, nil, 900, 10, 0.30)
	require.InDelta(t, 0.30, resPend.EffectiveRate, 1e-9)
	require.InDelta(t, 0.30, resPend.FloorRate, 1e-9)
	require.False(t, resPend.EligibleForSpread)

	// Non-distributable group on active subsite falls back to main-site 0.30x
	resNotDist := evaluateSubsiteRate(activeSnap, distGroups, nil, 900, 11, 0.30)
	require.InDelta(t, 0.30, resNotDist.EffectiveRate, 1e-9)
	require.False(t, resNotDist.EligibleForSpread)

	// Distributable group disabled by subsite owner falls back to main-site 0.30x (no wholesale leak)
	disabledGroupSnap := &cachedSubsitePricingSnapshot{
		found:        true,
		subsite:      &Subsite{ID: activeSubID, OwnerUserID: 1, Status: SubsiteStatusActive, MaxMarkupRatio: 3.0},
		groupConfigs: map[int64]SubsiteGroupConfig{10: {SubsiteID: activeSubID, GroupID: 10, Enabled: false, RateMultiplier: 0.24}},
	}
	resDisabledGroup := evaluateSubsiteRate(disabledGroupSnap, distGroups, nil, 900, 10, 0.30)
	require.InDelta(t, 0.30, resDisabledGroup.EffectiveRate, 1e-9)
	require.InDelta(t, 0.30, resDisabledGroup.FloorRate, 1e-9)
	require.False(t, resDisabledGroup.EligibleForSpread)
}

func TestSubsiteService_CheckDomainCNAME(t *testing.T) {
	ctx := context.Background()
	repo := newStubSubsiteRepo()
	repo.subsitesByID[10] = &Subsite{ID: 10, OwnerUserID: 100, Status: SubsiteStatusActive}
	repo.domainsByName["ok.example.com"] = &SubsiteDomain{
		ID: 1, SubsiteID: 10, Domain: "ok.example.com", Status: SubsiteDomainStatusPendingDNS, VerifyToken: "kv-1",
	}
	repo.domainsByName["wrong.example.com"] = &SubsiteDomain{
		ID: 2, SubsiteID: 10, Domain: "wrong.example.com", Status: SubsiteDomainStatusDNSVerified, VerifyToken: "kv-2",
	}
	repo.domainsByName["self.example.com"] = &SubsiteDomain{
		ID: 3, SubsiteID: 10, Domain: "self.example.com", Status: SubsiteDomainStatusDNSVerified, VerifyToken: "kv-3",
	}
	repo.domainsByName["disabled.example.com"] = &SubsiteDomain{
		ID: 4, SubsiteID: 10, Domain: "disabled.example.com", Status: SubsiteDomainStatusDisabled, VerifyToken: "kv-4",
	}

	dns := &stubSubsiteDNSResolver{
		cname: map[string]string{
			"ok.example.com":    "EDGE.CNAME.EXAMPLE.COM.",
			"wrong.example.com": "other-host.example.com.",
			"self.example.com":  "self.example.com.",
		},
	}

	// 1. Unconfigured CNAME target returns target_configured=false without error
	svcUnset := NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)
	svcUnset.SetDNSResolver(dns)
	resUnset, err := svcUnset.CheckDomainCNAME(ctx, 10, 1)
	require.NoError(t, err)
	require.False(t, resUnset.TargetConfigured)
	require.False(t, resUnset.Matched)
	require.Equal(t, "", resUnset.CnameTarget)

	// 2. Configured target: matched, mismatched, self-canonical, disabled, cross-subsite IDOR
	cfg := &config.Config{Subsite: config.SubsiteConfig{CnameTarget: "edge.cname.example.com"}}
	svc := NewSubsiteService(repo, cfg, nil, nil, nil, nil)
	svc.SetDNSResolver(dns)

	resOK, err := svc.CheckDomainCNAME(ctx, 10, 1)
	require.NoError(t, err)
	require.True(t, resOK.TargetConfigured)
	require.True(t, resOK.Matched)
	require.Equal(t, "edge.cname.example.com", resOK.ResolvedCname)
	// Must NOT mutate status or bypass TXT verification
	require.Equal(t, SubsiteDomainStatusPendingDNS, repo.domainsByName["ok.example.com"].Status)
	require.Nil(t, repo.domainsByName["ok.example.com"].DNSVerifiedAt)

	resWrong, err := svc.CheckDomainCNAME(ctx, 10, 2)
	require.NoError(t, err)
	require.True(t, resWrong.TargetConfigured)
	require.False(t, resWrong.Matched)
	require.Equal(t, "other-host.example.com", resWrong.ResolvedCname)

	resSelf, err := svc.CheckDomainCNAME(ctx, 10, 3)
	require.NoError(t, err)
	require.False(t, resSelf.Matched)
	require.Equal(t, "", resSelf.ResolvedCname)

	_, err = svc.CheckDomainCNAME(ctx, 10, 4)
	require.Error(t, err)
	require.Contains(t, err.Error(), "disabled")

	_, err = svc.CheckDomainCNAME(ctx, 999, 1)
	require.ErrorIs(t, err, ErrSubsiteDomainNotFound)
}

func TestSubsiteService_CheckDomainHTTPS(t *testing.T) {
	ctx := context.Background()
	verifiedAt := time.Now().UTC()
	repo := newStubSubsiteRepo()
	repo.subsitesByID[10] = &Subsite{ID: 10, OwnerUserID: 100, Status: SubsiteStatusActive}
	repo.subsitesByID[11] = &Subsite{ID: 11, OwnerUserID: 101, Status: SubsiteStatusPending}
	repo.domainsByName["live.example.com"] = &SubsiteDomain{
		ID: 1, SubsiteID: 10, Domain: "live.example.com", Status: SubsiteDomainStatusActive, CertStatus: SubsiteCertStatusPendingCert, DNSVerifiedAt: &verifiedAt,
	}
	repo.domainsByName["inactive.example.com"] = &SubsiteDomain{
		ID: 2, SubsiteID: 10, Domain: "inactive.example.com", Status: SubsiteDomainStatusDNSVerified, CertStatus: SubsiteCertStatusPendingDNS, DNSVerifiedAt: &verifiedAt,
	}
	repo.domainsByName["pend-sub.example.com"] = &SubsiteDomain{
		ID: 3, SubsiteID: 11, Domain: "pend-sub.example.com", Status: SubsiteDomainStatusActive, CertStatus: SubsiteCertStatusPendingCert, DNSVerifiedAt: &verifiedAt,
	}

	svc := NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)

	// 1. Inactive domain & pending subsite rejected
	_, err := svc.CheckDomainHTTPS(ctx, 10, 2)
	require.Error(t, err)
	require.Contains(t, err.Error(), "must be active")
	_, err = svc.CheckDomainHTTPS(ctx, 11, 3)
	require.Error(t, err)
	require.Contains(t, err.Error(), "must be active")

	// 2. Real pooled SafeHTTPClient blocks DNS rebinding to private/loopback IP without leaking IP
	ssrfCtx := urlvalidator.WithResolver(ctx, func(_ context.Context, _ string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
	})
	resSSRF, err := svc.CheckDomainHTTPS(ssrfCtx, 10, 1)
	require.NoError(t, err)
	require.False(t, resSSRF.Reachable)
	require.Equal(t, SubsiteCertStatusError, resSSRF.CertStatus)
	require.NotContains(t, resSSRF.Message, "127.0.0.1")
	require.NotContains(t, strings.ToLower(resSSRF.Message), "caddy")

	// 3. Test against local TLS server via custom dialer on client
	mode := "ok"
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch mode {
		case "downgrade":
			http.Redirect(w, r, "http://live.example.com/health", http.StatusFound)
		case "cross_origin":
			http.Redirect(w, r, "https://evil.example.com/health", http.StatusFound)
		case "502":
			w.WriteHeader(http.StatusBadGateway)
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte(`{"status":"ok"}`))
		}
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
	svc.SetHTTPSProbeClient(testClient)

	// HTTP downgrade redirect blocked
	mode = "downgrade"
	resDowngrade, err := svc.CheckDomainHTTPS(ctx, 10, 1)
	require.NoError(t, err)
	require.False(t, resDowngrade.Reachable)
	require.Equal(t, SubsiteCertStatusError, resDowngrade.CertStatus)
	require.Contains(t, resDowngrade.Message, "disallowed")

	// Cross-origin redirect blocked
	mode = "cross_origin"
	resCross, err := svc.CheckDomainHTTPS(ctx, 10, 1)
	require.NoError(t, err)
	require.False(t, resCross.Reachable)
	require.Equal(t, SubsiteCertStatusError, resCross.CertStatus)
	require.Contains(t, resCross.Message, "disallowed")

	// 502 status sets cert_status=error with safe message
	mode = "502"
	res502, err := svc.CheckDomainHTTPS(ctx, 10, 1)
	require.NoError(t, err)
	require.False(t, res502.Reachable)
	require.Equal(t, http.StatusBadGateway, res502.StatusCode)
	require.Equal(t, SubsiteCertStatusError, res502.CertStatus)
	require.NotContains(t, strings.ToLower(res502.Message), "caddy")

	// 200 OK promotes cert_status to active and clears cert_error
	mode = "ok"
	resOK, err := svc.CheckDomainHTTPS(ctx, 10, 1)
	require.NoError(t, err)
	require.True(t, resOK.Reachable)
	require.Equal(t, http.StatusOK, resOK.StatusCode)
	require.Equal(t, SubsiteCertStatusActive, resOK.CertStatus)
	require.Equal(t, SubsiteCertStatusActive, repo.domainsByName["live.example.com"].CertStatus)
	require.Equal(t, "", repo.domainsByName["live.example.com"].CertLastError)
}

func TestSubsiteService_ResolveCnameTarget_GenerationPreventsStaleCacheFill(t *testing.T) {
	ctx := context.Background()
	repo := newStubSubsiteRepo()
	settingRepo := &stubSubsiteAtomicSettingRepo{
		values: map[string]string{
			SettingKeySubsiteCnameTarget: "old-edge.example.com",
		},
	}
	cfg := &config.Config{}
	settingSvc := NewSettingService(settingRepo, cfg)
	svc := NewSubsiteService(repo, cfg, settingSvc, nil, nil, nil)

	// Simulate an admin saving a new target + invalidating cache after the reader fetched the old DB value
	// but before the reader writes to cnameTargetCache.
	var hooked bool
	settingRepo.onReadHook = func() {
		settingRepo.mu.Lock()
		already := hooked
		hooked = true
		settingRepo.mu.Unlock()
		if !already {
			require.NoError(t, settingSvc.SetRawSetting(ctx, SettingKeySubsiteCnameTarget, "new-edge.example.com"))
			svc.InvalidateCaches(ctx)
		}
	}

	// In-flight read saw old value, but MUST NOT populate stale cache because generation changed.
	eff1, _, _ := svc.ResolveCnameTarget(ctx)
	require.Equal(t, "old-edge.example.com", eff1)

	// Next read must observe the newly saved target instead of a 60s stale cache entry.
	eff2, db2, _ := svc.ResolveCnameTarget(ctx)
	require.Equal(t, "new-edge.example.com", eff2)
	require.Equal(t, "new-edge.example.com", db2)
}

func TestSubsiteService_CheckDomainCNAME_ChainedPlatformTarget(t *testing.T) {
	ctx := context.Background()
	repo := newStubSubsiteRepo()
	repo.subsitesByID[10] = &Subsite{ID: 10, OwnerUserID: 100, Status: SubsiteStatusActive}
	repo.domainsByName["chained.example.com"] = &SubsiteDomain{ID: 1, SubsiteID: 10, Domain: "chained.example.com", Status: SubsiteDomainStatusDNSVerified}
	repo.domainsByName["other.example.com"] = &SubsiteDomain{ID: 2, SubsiteID: 10, Domain: "other.example.com", Status: SubsiteDomainStatusDNSVerified}

	dns := &stubSubsiteDNSResolver{
		cname: map[string]string{
			"chained.example.com": "lb.cdn-provider.net.",
			"edge.platform.test":  "lb.cdn-provider.net.",
			"other.example.com":   "unrelated.cdn.net.",
		},
	}
	svc := NewSubsiteService(repo, &config.Config{Subsite: config.SubsiteConfig{CnameTarget: "edge.platform.test"}}, nil, nil, nil, nil)
	svc.SetDNSResolver(dns)

	resMatch, err := svc.CheckDomainCNAME(ctx, 10, 1)
	require.NoError(t, err)
	require.True(t, resMatch.Matched)
	require.Equal(t, "lb.cdn-provider.net", resMatch.ResolvedCname)

	resMismatch, err := svc.CheckDomainCNAME(ctx, 10, 2)
	require.NoError(t, err)
	require.False(t, resMismatch.Matched)
	require.Equal(t, "unrelated.cdn.net", resMismatch.ResolvedCname)
}

func TestSubsiteService_CheckDomainHTTPS_TOCTOUDoesNotReenableDisabledDomain(t *testing.T) {
	ctx := context.Background()
	verifiedAt := time.Now().UTC()
	repo := newStubSubsiteRepo()
	repo.subsitesByID[10] = &Subsite{ID: 10, OwnerUserID: 100, Status: SubsiteStatusActive}
	repo.domainsByName["race.example.com"] = &SubsiteDomain{
		ID: 1, SubsiteID: 10, Domain: "race.example.com", Status: SubsiteDomainStatusActive, CertStatus: SubsiteCertStatusPendingCert, DNSVerifiedAt: &verifiedAt,
	}

	mode := "ok"
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		// Simulate admin disabling domain while the HTTPS probe is in flight.
		repo.mu.Lock()
		repo.domainsByName["race.example.com"].Status = SubsiteDomainStatusDisabled
		repo.mu.Unlock()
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
	svc := NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)
	svc.SetHTTPSProbeClient(testClient)

	// 1. Success path must reject with conflict and NOT flip disabled domain back to active
	mode = "ok"
	_, err := svc.CheckDomainHTTPS(ctx, 10, 1)
	require.Error(t, err)
	require.Contains(t, err.Error(), "no longer active")
	require.Equal(t, SubsiteDomainStatusDisabled, repo.domainsByName["race.example.com"].Status)
	require.Equal(t, SubsiteCertStatusPendingCert, repo.domainsByName["race.example.com"].CertStatus)

	// 2. Failure path must also reject with conflict and NOT flip disabled domain back to active
	repo.domainsByName["race.example.com"].Status = SubsiteDomainStatusActive
	mode = "fail"
	_, err = svc.CheckDomainHTTPS(ctx, 10, 1)
	require.Error(t, err)
	require.Contains(t, err.Error(), "no longer active")
	require.Equal(t, SubsiteDomainStatusDisabled, repo.domainsByName["race.example.com"].Status)
	require.Equal(t, SubsiteCertStatusPendingCert, repo.domainsByName["race.example.com"].CertStatus)
}

func TestSubsiteService_ModelPlazaDescriptionSanitizeAndCache(t *testing.T) {
	ctx := context.Background()
	repo := newStubSubsiteRepo()
	repo.subsitesByID[77] = &Subsite{
		ID:                    77,
		OwnerUserID:           700,
		Status:                SubsiteStatusActive,
		SiteName:              "PlazaSub",
		ShowMainAnnouncements: true,
	}
	repo.domainsByName["plaza.example.com"] = &SubsiteDomain{
		ID:        1,
		SubsiteID: 77,
		Domain:    "plaza.example.com",
		Status:    SubsiteDomainStatusActive,
		IsPrimary: true,
	}
	svc := NewSubsiteService(repo, &config.Config{}, nil, nil, nil, nil)

	// Default empty -> fallback (ok=false)
	desc, ok := svc.GetModelPlazaDescriptionForSubsite(ctx, 77)
	require.False(t, ok)
	require.Empty(t, desc)

	// Update with Markdown + XSS payload -> preserves Markdown, strips tags & dangerous schemes
	raw := "### 分站价格说明\n- **1R=1USD**，按分组倍率折算\n- [客服](https://support.example.com)\n<script>alert(1)</script><img src=x onerror=alert(2)>javascript:evil()"
	updated, err := svc.UpdateSubsiteBranding(ctx, 77, SubsiteBrandUpdateInput{
		ModelPlazaDescription: &raw,
	})
	require.NoError(t, err)
	require.Contains(t, updated.ModelPlazaDescription, "### 分站价格说明")
	require.Contains(t, updated.ModelPlazaDescription, "**1R=1USD**")
	require.Contains(t, updated.ModelPlazaDescription, "[客服](https://support.example.com)")
	require.NotContains(t, updated.ModelPlazaDescription, "<script")
	require.NotContains(t, updated.ModelPlazaDescription, "<img")
	require.NotContains(t, strings.ToLower(updated.ModelPlazaDescription), "javascript:")

	// Cache invalidated: both GetModelPlazaDescriptionForSubsite and ResolveTenantByHost see the new value
	desc, ok = svc.GetModelPlazaDescriptionForSubsite(ctx, 77)
	require.True(t, ok)
	require.Equal(t, updated.ModelPlazaDescription, desc)

	tenant, err := svc.ResolveActiveTenantByDomain(ctx, "plaza.example.com")
	require.NoError(t, err)
	require.NotNil(t, tenant)
	require.Equal(t, updated.ModelPlazaDescription, tenant.ModelPlazaDescription)

	// Suspended subsite does not serve custom description
	_, err = svc.repo.UpdateSubsiteStatus(ctx, 77, SubsiteStatusSuspended, nil, nil)
	require.NoError(t, err)
	svc.InvalidateCaches(ctx)
	desc, ok = svc.GetModelPlazaDescriptionForSubsite(ctx, 77)
	require.False(t, ok)
	require.Empty(t, desc)

	// Re-activate and clear back to empty -> falls back cleanly
	_, err = svc.repo.UpdateSubsiteStatus(ctx, 77, SubsiteStatusActive, nil, nil)
	require.NoError(t, err)
	empty := "   "
	_, err = svc.UpdateSubsiteBranding(ctx, 77, SubsiteBrandUpdateInput{
		ModelPlazaDescription: &empty,
	})
	require.NoError(t, err)
	desc, ok = svc.GetModelPlazaDescriptionForSubsite(ctx, 77)
	require.False(t, ok)
	require.Empty(t, desc)
}
