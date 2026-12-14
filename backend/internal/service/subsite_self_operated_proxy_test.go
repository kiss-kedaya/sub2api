//go:build unit

package service

import (
	"context"
	"errors"
	"net/netip"
	"sync"
	"testing"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/stretchr/testify/require"
)

type memSubsiteProxyRepo struct {
	ProxyRepository
	mu              sync.Mutex
	nextID          int64
	proxies         map[int64]*Proxy
	boundCounts     map[int64]map[int64]int64 // subsiteID -> proxyID -> count
	lastUpdatedPass string
}

func newMemSubsiteProxyRepo() *memSubsiteProxyRepo {
	return &memSubsiteProxyRepo{
		nextID:      100,
		proxies:     make(map[int64]*Proxy),
		boundCounts: make(map[int64]map[int64]int64),
	}
}

func (m *memSubsiteProxyRepo) CreateForSubsite(_ context.Context, subsiteID int64, p *Proxy) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.nextID++
	cp := *p
	cp.ID = m.nextID
	sid := subsiteID
	cp.SubsiteID = &sid
	cp.CreatedAt = time.Now().UTC()
	cp.UpdatedAt = cp.CreatedAt
	m.proxies[cp.ID] = &cp
	*p = cp
	return nil
}

func (m *memSubsiteProxyRepo) GetByIDForSubsite(_ context.Context, subsiteID, id int64) (*Proxy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.proxies[id]
	if !ok || p.SubsiteID == nil || *p.SubsiteID != subsiteID {
		return nil, ErrProxyNotFound
	}
	cp := *p
	return &cp, nil
}

func (m *memSubsiteProxyRepo) UpdateForSubsite(_ context.Context, subsiteID int64, p *Proxy) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.proxies[p.ID]
	if !ok || cur.SubsiteID == nil || *cur.SubsiteID != subsiteID {
		return ErrProxyNotFound
	}
	cp := *p
	sid := subsiteID
	cp.SubsiteID = &sid
	cp.UpdatedAt = time.Now().UTC()
	m.proxies[cp.ID] = &cp
	m.lastUpdatedPass = cp.Password
	*p = cp
	return nil
}

func (m *memSubsiteProxyRepo) DeleteForSubsite(_ context.Context, subsiteID, id int64) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cur, ok := m.proxies[id]
	if !ok || cur.SubsiteID == nil || *cur.SubsiteID != subsiteID {
		return ErrProxyNotFound
	}
	delete(m.proxies, id)
	return nil
}

func (m *memSubsiteProxyRepo) ListBySubsiteWithFiltersAndAccountCount(
	_ context.Context,
	subsiteID int64,
	params pagination.PaginationParams,
	_, _, _ string,
) ([]ProxyWithAccountCount, *pagination.PaginationResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]ProxyWithAccountCount, 0)
	for _, p := range m.proxies {
		if p.SubsiteID != nil && *p.SubsiteID == subsiteID {
			out = append(out, ProxyWithAccountCount{Proxy: *p, AccountCount: m.boundCounts[subsiteID][p.ID]})
		}
	}
	return out, &pagination.PaginationResult{Total: int64(len(out)), Page: params.Page, PageSize: params.PageSize}, nil
}

func (m *memSubsiteProxyRepo) ListActiveBySubsite(_ context.Context, subsiteID int64) ([]Proxy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]Proxy, 0)
	for _, p := range m.proxies {
		if p.SubsiteID != nil && *p.SubsiteID == subsiteID && p.Status == StatusActive {
			out = append(out, *p)
		}
	}
	return out, nil
}

func (m *memSubsiteProxyRepo) ListActiveBySubsiteWithAccountCount(_ context.Context, subsiteID int64) ([]ProxyWithAccountCount, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]ProxyWithAccountCount, 0)
	for _, p := range m.proxies {
		if p.SubsiteID != nil && *p.SubsiteID == subsiteID && p.Status == StatusActive {
			out = append(out, ProxyWithAccountCount{Proxy: *p, AccountCount: m.boundCounts[subsiteID][p.ID]})
		}
	}
	return out, nil
}

func (m *memSubsiteProxyRepo) CountBySubsite(_ context.Context, subsiteID int64) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	var n int64
	for _, p := range m.proxies {
		if p.SubsiteID != nil && *p.SubsiteID == subsiteID {
			n++
		}
	}
	return n, nil
}

func (m *memSubsiteProxyRepo) CountAccountsByProxyIDForSubsite(_ context.Context, subsiteID, proxyID int64) (int64, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.boundCounts[subsiteID][proxyID], nil
}

type fakePublicProxyProber struct {
	ProxyExitInfoProber
	lastURL string
	info    *ProxyExitInfo
	latency int64
	err     error
}

func (f *fakePublicProxyProber) ProbeProxyPublicOnly(_ context.Context, proxyURL string) (*ProxyExitInfo, int64, error) {
	f.lastURL = proxyURL
	return f.info, f.latency, f.err
}

func publicDNSContext() context.Context {
	return urlvalidator.WithResolver(context.Background(), func(_ context.Context, host string) ([]netip.Addr, error) {
		switch host {
		case "proxy.public.example", "proxy2.public.example":
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		case "internal.corp.example":
			return []netip.Addr{netip.MustParseAddr("10.254.0.10")}, nil
		case "dual.evil.example":
			return []netip.Addr{netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("127.0.0.1")}, nil
		default:
			return nil, errors.New("nxdomain")
		}
	})
}

func TestValidateSubsiteProxyTarget_SecurityMatrix(t *testing.T) {
	ctx := publicDNSContext()

	// Valid static protocols
	for _, proto := range []string{"http", "https", "socks5", "socks5h", "HTTP", "SOCKS5H"} {
		np, nh, nu, npw, err := ValidateSubsiteProxyTarget(ctx, proto, "proxy.public.example", 1080, "alice", "s3cr3t")
		require.NoError(t, err, "proto=%s", proto)
		require.NotEmpty(t, np)
		require.Equal(t, "proxy.public.example", nh)
		require.Equal(t, "alice", nu)
		require.Equal(t, "s3cr3t", npw)
	}

	// Reject mihomo / clash / subscription schemes
	for _, badProto := range []string{"", "mihomo", "clash", "subscription", "vmess", "vless", "trojan", "ss", "http://sub.example/clash.yaml", "ftp"} {
		_, _, _, _, err := ValidateSubsiteProxyTarget(ctx, badProto, "proxy.public.example", 1080, "", "")
		require.Error(t, err, "badProto=%q", badProto)
		require.Equal(t, "PROXY_PROTOCOL_INVALID", infraerrors.Reason(err))
	}

	// Reject ALL blocked/non-canonical/private/WireGuard/metadata/malformed hosts with neutral error
	blockedHosts := []string{
		"",
		"127.0.0.1",
		"127.1",
		"0177.0.0.1",
		"2130706433",
		"0xa9fea9fe",
		"127.0.0.1.",
		"::1",
		"[::1]",
		"::ffff:127.0.0.1",
		"[::ffff:127.0.0.1]",
		"localhost",
		"sub.localhost",
		"10.254.0.10",
		"10.253.0.112",
		"192.168.1.1",
		"172.16.0.1",
		"169.254.169.254",
		"100.100.100.200",
		"0.0.0.0",
		"proxy.public.example\r\nX-Injected: 1",
		"proxy.public.example\\evil",
		"proxy.public.example ",
		"user@proxy.public.example",
		"proxy.public.example/path",
		"proxy.public.example?a=1",
		"proxy.public.example#frag",
		"proxy.public.example:8080",
		"internal.corp.example",
		"dual.evil.example",
		"nonexistent.invalid",
	}
	for _, h := range blockedHosts {
		_, _, _, _, err := ValidateSubsiteProxyTarget(ctx, "http", h, 8080, "", "")
		require.Error(t, err, "host=%q must be rejected", h)
		require.Equal(t, "PROXY_HOST_NOT_ALLOWED", infraerrors.Reason(err), "host=%q", h)
		require.NotContains(t, err.Error(), "10.254.0.10", "must never leak resolved IP")
		require.NotContains(t, err.Error(), "127.0.0.1", "must never leak resolved IP")
		require.NotContains(t, err.Error(), "nxdomain", "must never leak DNS oracle")
	}

	// Reject mh_ username prefix and enc: password prefix and control chars
	for _, badUser := range []string{"mh_node1", "MH_upper", "user\r\nname", "user\x00name"} {
		_, _, _, _, err := ValidateSubsiteProxyTarget(ctx, "socks5h", "proxy.public.example", 1080, badUser, "")
		require.Error(t, err, "badUser=%q", badUser)
		require.Equal(t, "INVALID_PROXY_USERNAME", infraerrors.Reason(err))
	}
	for _, badPass := range []string{"enc:v2:abc", "ENC:managed:v1:xyz", "pass\r\nword", "pass\nword"} {
		_, _, _, _, err := ValidateSubsiteProxyTarget(ctx, "socks5h", "proxy.public.example", 1080, "alice", badPass)
		require.Error(t, err, "badPass=%q", badPass)
		require.Equal(t, "INVALID_PROXY_PASSWORD", infraerrors.Reason(err))
	}
	for _, badPort := range []int{0, -1, 65536} {
		_, _, _, _, err := ValidateSubsiteProxyTarget(ctx, "http", "proxy.public.example", badPort, "", "")
		require.Error(t, err)
		require.Equal(t, "PROXY_PORT_INVALID", infraerrors.Reason(err))
	}
}

func TestSubsiteSelfOperatedProxy_OriginBinding_Quota_IDOR_And_Delete409(t *testing.T) {
	ctx := publicDNSContext()
	repo := newMemSubsiteProxyRepo()
	prober := &fakePublicProxyProber{
		info:    &ProxyExitInfo{IP: "93.184.216.34", CountryCode: "US"},
		latency: 42,
	}
	svc := NewSubsiteConsoleService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	svc.SetSelfOperatedProxyDeps(repo, prober)

	subA := &Subsite{ID: 10, OwnerUserID: 1001, Status: SubsiteStatusActive}
	subB := &Subsite{ID: 20, OwnerUserID: 2002, Status: SubsiteStatusActive}

	// Seed a main-site proxy directly in repo to verify cross-tenant isolation.
	repo.proxies[1] = &Proxy{ID: 1, Name: "main-only", Protocol: "http", Host: "proxy.public.example", Port: 8080, Status: StatusActive}

	// Create proxy for Subsite A with password.
	created, err := svc.CreateOwnerSelfOperatedProxy(ctx, subA, SubsiteSelfOperatedProxyCreateInput{
		Name:     "A-1",
		Protocol: "socks5h",
		Host:     "proxy.public.example",
		Port:     1080,
		Username: "alice",
		Password: "initial-password",
	})
	require.NoError(t, err)
	require.Equal(t, "initial-password", created.Password)

	// 1. Update name only -> preserves password.
	renamed := "A-1-renamed"
	updated, err := svc.UpdateOwnerSelfOperatedProxy(ctx, subA, created.ID, SubsiteSelfOperatedProxyUpdateInput{
		Name: &renamed,
	})
	require.NoError(t, err)
	require.Equal(t, "initial-password", updated.Password)

	// 2. Credential-Origin Binding: changing host without password wipes password!
	newHost := "proxy2.public.example"
	updated, err = svc.UpdateOwnerSelfOperatedProxy(ctx, subA, created.ID, SubsiteSelfOperatedProxyUpdateInput{
		Host: &newHost,
	})
	require.NoError(t, err)
	require.Empty(t, updated.Password, "changing host without password must wipe stored password")

	// Set a new password, then change port without password -> must wipe again!
	newPass := "second-password"
	updated, err = svc.UpdateOwnerSelfOperatedProxy(ctx, subA, created.ID, SubsiteSelfOperatedProxyUpdateInput{
		Password: &newPass,
	})
	require.NoError(t, err)
	require.Equal(t, "second-password", updated.Password)

	newPort := 2080
	updated, err = svc.UpdateOwnerSelfOperatedProxy(ctx, subA, created.ID, SubsiteSelfOperatedProxyUpdateInput{
		Port: &newPort,
	})
	require.NoError(t, err)
	require.Empty(t, updated.Password, "changing port without password must wipe stored password")

	// Set password, then change protocol without password -> must wipe again!
	updated, err = svc.UpdateOwnerSelfOperatedProxy(ctx, subA, created.ID, SubsiteSelfOperatedProxyUpdateInput{
		Password: &newPass,
	})
	require.NoError(t, err)
	newProto := "http"
	updated, err = svc.UpdateOwnerSelfOperatedProxy(ctx, subA, created.ID, SubsiteSelfOperatedProxyUpdateInput{
		Protocol: &newProto,
	})
	require.NoError(t, err)
	require.Empty(t, updated.Password, "changing protocol without password must wipe stored password")

	// Explicit clear_password wipes password even when origin unchanged.
	updated, err = svc.UpdateOwnerSelfOperatedProxy(ctx, subA, created.ID, SubsiteSelfOperatedProxyUpdateInput{
		Password: &newPass,
	})
	require.NoError(t, err)
	updated, err = svc.UpdateOwnerSelfOperatedProxy(ctx, subA, created.ID, SubsiteSelfOperatedProxyUpdateInput{
		ClearPassword: true,
	})
	require.NoError(t, err)
	require.Empty(t, updated.Password)

	// 3. Cross-tenant IDOR: Subsite B cannot update, delete, test, or reference Subsite A's proxy or main-site proxy.
	_, err = svc.UpdateOwnerSelfOperatedProxy(ctx, subB, created.ID, SubsiteSelfOperatedProxyUpdateInput{Name: &renamed})
	require.ErrorIs(t, err, ErrProxyNotFound)
	require.ErrorIs(t, svc.DeleteOwnerSelfOperatedProxy(ctx, subB, created.ID), ErrProxyNotFound)
	_, err = svc.TestOwnerSelfOperatedProxy(ctx, subB, created.ID)
	require.ErrorIs(t, err, ErrProxyNotFound)
	_, err = svc.TestOwnerSelfOperatedProxy(ctx, subB, 1) // main-site proxy
	require.ErrorIs(t, err, ErrProxyNotFound)

	// Backup proxy cross-tenant rejected.
	_, err = svc.CreateOwnerSelfOperatedProxy(ctx, subB, SubsiteSelfOperatedProxyCreateInput{
		Name:          "B-cross-backup",
		Protocol:      "http",
		Host:          "proxy.public.example",
		Port:          8080,
		FallbackMode:  FallbackModeProxy,
		BackupProxyID: &created.ID,
	})
	require.ErrorIs(t, err, ErrProxyNotFound)

	// 4. Delete blocked with 409 PROXY_IN_USE when bound accounts > 0.
	repo.boundCounts[subA.ID] = map[int64]int64{created.ID: 2}
	err = svc.DeleteOwnerSelfOperatedProxy(ctx, subA, created.ID)
	require.ErrorIs(t, err, ErrProxyInUse)
	require.Equal(t, "PROXY_IN_USE", infraerrors.Reason(err))

	// 5. Quota: 20 proxies allowed, 21st rejected.
	for i := 2; i <= SubsiteMaxSelfOperatedProxies; i++ {
		_, cErr := svc.CreateOwnerSelfOperatedProxy(ctx, subA, SubsiteSelfOperatedProxyCreateInput{
			Name:     "A-fill",
			Protocol: "http",
			Host:     "proxy.public.example",
			Port:     8000 + i,
		})
		require.NoError(t, cErr)
	}
	_, err = svc.CreateOwnerSelfOperatedProxy(ctx, subA, SubsiteSelfOperatedProxyCreateInput{
		Name:     "A-overflow",
		Protocol: "http",
		Host:     "proxy.public.example",
		Port:     9000,
	})
	require.ErrorIs(t, err, ErrSubsiteProxyQuotaExceeded)

	// 6. Test proxy uses hardened PublicProxyExitInfoProber.
	res, err := svc.TestOwnerSelfOperatedProxy(ctx, subA, created.ID)
	require.NoError(t, err)
	require.True(t, res.Success)
	require.Equal(t, int64(42), res.LatencyMs)
	require.Equal(t, "93.184.216.34", res.IPAddress)
}

func TestAdminProxyUpdate_CredentialOriginBinding(t *testing.T) {
	baseProxy := func() *Proxy {
		return &Proxy{
			ID:           9,
			Name:         "orig",
			Protocol:     "http",
			Host:         "proxy.a.example",
			Port:         8080,
			Username:     "u",
			Password:     "existing-secret",
			Status:       StatusActive,
			FallbackMode: FallbackModeNone,
		}
	}

	t.Run("preserves_password_when_origin_unchanged", func(t *testing.T) {
		repo := &updatingProxyRepoStub{proxyRepoStub: &proxyRepoStub{}, proxy: baseProxy()}
		svc := &adminServiceImpl{proxyRepo: repo}
		got, err := svc.UpdateProxy(context.Background(), 9, &UpdateProxyInput{Name: "renamed"})
		require.NoError(t, err)
		require.Equal(t, "existing-secret", got.Password)
	})

	t.Run("wipes_password_when_host_port_or_protocol_changes_without_new_password", func(t *testing.T) {
		for _, tc := range []struct {
			name  string
			input UpdateProxyInput
		}{
			{name: "host_changed", input: UpdateProxyInput{Host: "proxy.b.example"}},
			{name: "port_changed", input: UpdateProxyInput{Port: 9090}},
			{name: "protocol_changed", input: UpdateProxyInput{Protocol: "socks5h"}},
			{name: "clear_password", input: UpdateProxyInput{ClearPassword: true}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				repo := &updatingProxyRepoStub{proxyRepoStub: &proxyRepoStub{}, proxy: baseProxy()}
				svc := &adminServiceImpl{proxyRepo: repo}
				got, err := svc.UpdateProxy(context.Background(), 9, &tc.input)
				require.NoError(t, err)
				require.Empty(t, got.Password)
			})
		}
	})

	t.Run("sets_new_password_when_explicitly_supplied_on_origin_change", func(t *testing.T) {
		repo := &updatingProxyRepoStub{proxyRepoStub: &proxyRepoStub{}, proxy: baseProxy()}
		svc := &adminServiceImpl{proxyRepo: repo}
		got, err := svc.UpdateProxy(context.Background(), 9, &UpdateProxyInput{
			Host:     "proxy.b.example",
			Password: "new-target-secret",
		})
		require.NoError(t, err)
		require.Equal(t, "new-target-secret", got.Password)
	})

	t.Run("rejects_subsite_owned_proxy_in_admin_service", func(t *testing.T) {
		subID := int64(77)
		p := baseProxy()
		p.SubsiteID = &subID
		repo := &updatingProxyRepoStub{proxyRepoStub: &proxyRepoStub{}, proxy: p}
		svc := &adminServiceImpl{proxyRepo: repo}
		_, err := svc.GetProxy(context.Background(), 9)
		require.ErrorIs(t, err, ErrProxyNotFound)
		_, err = svc.UpdateProxy(context.Background(), 9, &UpdateProxyInput{Name: "hijack"})
		require.ErrorIs(t, err, ErrProxyNotFound)
	})
}

func TestOpenAIWSDialer_PublicHostsOnlyBlocksPrivateProxyHop(t *testing.T) {
	dialer := newOpenAIWSClientDialer(nil)
	ctx := WithHTTPUpstreamPublicHostsOnly(urlvalidator.WithResolver(context.Background(), func(_ context.Context, host string) ([]netip.Addr, error) {
		if host == "api.openai.com" {
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("10.254.0.10")}, nil
	}))
	_, _, _, err := dialer.Dial(ctx, "wss://api.openai.com/v1/realtime", nil, "http://127.0.0.1:8080")
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)

	_, _, _, err = dialer.Dial(ctx, "wss://api.openai.com/v1/realtime", nil, "socks5h://rebind-ws.example.com:1080")
	require.ErrorIs(t, err, urlvalidator.ErrOutboundTargetNotAllowed)
}
