//go:build unit

package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/imroc/req/v3"
	"github.com/stretchr/testify/require"
)

type memSubsiteProxyRepo struct {
	ProxyRepository
	txMu            sync.Mutex
	txCalls         atomic.Int64
	mu              sync.Mutex
	nextID          int64
	proxies         map[int64]*Proxy
	boundCounts     map[int64]map[int64]int64 // subsiteID -> proxyID -> count
	lastUpdatedPass string
}

func (m *memSubsiteProxyRepo) WithSubsiteProxyTx(ctx context.Context, _ int64, fn func(txCtx context.Context) error) error {
	m.txMu.Lock()
	defer m.txMu.Unlock()
	m.txCalls.Add(1)
	return fn(ctx)
}

func (m *memSubsiteProxyRepo) GetByID(_ context.Context, id int64) (*Proxy, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	p, ok := m.proxies[id]
	if !ok || p.SubsiteID != nil {
		return nil, ErrProxyNotFound
	}
	cp := *p
	return &cp, nil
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
	require.Equal(t, "second-password", updated.Password)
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
	require.Equal(t, "second-password", updated.Password)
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

type subsiteProxyBoundAccountRepoStub struct {
	AccountRepository
	proxyRepo *memSubsiteProxyRepo
	mu        sync.Mutex
	nextID    int64
	accounts  map[int64]*Account
}

func (r *subsiteProxyBoundAccountRepoStub) Create(_ context.Context, acc *Account) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.nextID++
	acc.ID = r.nextID
	cp := *acc
	r.accounts[acc.ID] = &cp
	if acc.SubsiteID != nil && acc.ProxyID != nil {
		r.proxyRepo.mu.Lock()
		if r.proxyRepo.boundCounts[*acc.SubsiteID] == nil {
			r.proxyRepo.boundCounts[*acc.SubsiteID] = make(map[int64]int64)
		}
		r.proxyRepo.boundCounts[*acc.SubsiteID][*acc.ProxyID]++
		r.proxyRepo.mu.Unlock()
	}
	return nil
}

func (r *subsiteProxyBoundAccountRepoStub) GetByID(_ context.Context, id int64) (*Account, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	acc, ok := r.accounts[id]
	if !ok {
		return nil, ErrAccountNotFound
	}
	cp := *acc
	return &cp, nil
}

func withPublicProxyResolver(ctx context.Context) context.Context {
	return urlvalidator.WithResolver(ctx, func(_ context.Context, host string) ([]netip.Addr, error) {
		if host == "proxy.public.example" {
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("10.254.0.10")}, nil
	})
}

func TestSubsiteSelfOperatedProxy_ConcurrentQuotaAndDeleteBindLinearizability(t *testing.T) {
	t.Run("concurrent_create_never_exceeds_20_quota", func(t *testing.T) {
		repo := newMemSubsiteProxyRepo()
		svc := NewSubsiteConsoleService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
		svc.SetSelfOperatedProxyDeps(repo, nil)
		sub := &Subsite{ID: 301, OwnerUserID: 701, Status: SubsiteStatusActive}
		ctx := withPublicProxyResolver(context.Background())

		const totalAttempts = 30
		var (
			wg        sync.WaitGroup
			succeeded atomic.Int64
			quotaErrs atomic.Int64
			otherErrs atomic.Int64
		)
		start := make(chan struct{})
		for i := 0; i < totalAttempts; i++ {
			idx := i
			wg.Add(1)
			go func() {
				defer wg.Done()
				<-start
				_, err := svc.CreateOwnerSelfOperatedProxy(ctx, sub, SubsiteSelfOperatedProxyCreateInput{
					Name:     fmt.Sprintf("concurrent-%d", idx),
					Protocol: "socks5h",
					Host:     "proxy.public.example",
					Port:     1080 + idx,
				})
				switch {
				case err == nil:
					succeeded.Add(1)
				case errors.Is(err, ErrSubsiteProxyQuotaExceeded):
					quotaErrs.Add(1)
				default:
					otherErrs.Add(1)
				}
			}()
		}
		close(start)
		wg.Wait()

		require.Zero(t, otherErrs.Load())
		require.Equal(t, int64(SubsiteMaxSelfOperatedProxies), succeeded.Load())
		require.Equal(t, int64(totalAttempts-SubsiteMaxSelfOperatedProxies), quotaErrs.Load())
		cnt, err := repo.CountBySubsite(ctx, sub.ID)
		require.NoError(t, err)
		require.Equal(t, int64(SubsiteMaxSelfOperatedProxies), cnt)
	})

	t.Run("concurrent_delete_and_account_bind_are_mutually_exclusive", func(t *testing.T) {
		t.Cleanup(SetAdminOutboundAllowPrivateForTest(true))
		for round := 0; round < 15; round++ {
			repo := newMemSubsiteProxyRepo()
			accRepo := &subsiteProxyBoundAccountRepoStub{
				proxyRepo: repo,
				accounts:  make(map[int64]*Account),
			}
			svc := NewSubsiteConsoleService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
			svc.SetSelfOperatedDeps(accRepo, nil, nil)
			svc.SetSelfOperatedProxyDeps(repo, nil)
			sub := &Subsite{ID: 302, OwnerUserID: 702, Status: SubsiteStatusActive}
			ctx := withPublicProxyResolver(context.Background())

			created, err := svc.CreateOwnerSelfOperatedProxy(ctx, sub, SubsiteSelfOperatedProxyCreateInput{
				Name:     "race-proxy",
				Protocol: "http",
				Host:     "proxy.public.example",
				Port:     8080,
			})
			require.NoError(t, err)
			pid := created.ID

			start := make(chan struct{})
			var wg sync.WaitGroup
			var delErr, bindErr error
			wg.Add(2)
			go func() {
				defer wg.Done()
				<-start
				delErr = svc.DeleteOwnerSelfOperatedProxy(ctx, sub, pid)
			}()
			go func() {
				defer wg.Done()
				<-start
				_, bindErr = svc.CreateOwnerSelfOperatedAccount(ctx, sub, sub.OwnerUserID, SubsiteSelfOperatedAccountCreateInput{
					Name:     "race-acc",
					Platform: PlatformOpenAI,
					Type:     AccountTypeAPIKey,
					Credentials: map[string]any{
						"api_key":  "test-race-key",
						"base_url": "https://api.openai.example",
					},
					ProxyID: &pid,
				})
			}()
			close(start)
			wg.Wait()

			// Mutually exclusive invariant: NEVER both succeed (would leave dangling accounts.proxy_id).
			require.False(t, delErr == nil && bindErr == nil, "round %d: delete and account bind must never both succeed", round)
			if delErr == nil {
				require.ErrorIs(t, bindErr, ErrProxyNotFound)
			} else {
				require.ErrorIs(t, delErr, ErrProxyInUse)
				require.NoError(t, bindErr)
			}
		}
	})
}

func TestQuotaAndObservedModelServices_SubsiteProxyResolutionAndFailClosed(t *testing.T) {
	subA := int64(401)
	subB := int64(402)

	proxyRepo := newMemSubsiteProxyRepo()
	subAProxy := &Proxy{
		Name: "subA-static", Protocol: "socks5h", Host: "proxy.sub-a.example", Port: 1080,
		Username: "u", Password: "p", Status: StatusActive,
	}
	require.NoError(t, proxyRepo.CreateForSubsite(context.Background(), subA, subAProxy))
	subBProxy := &Proxy{
		Name: "subB-static", Protocol: "http", Host: "proxy.sub-b.example", Port: 8080,
		Status: StatusActive,
	}
	require.NoError(t, proxyRepo.CreateForSubsite(context.Background(), subB, subBProxy))
	missingProxyID := int64(99999)

	t.Run("grok_observed_models_resolves_subsite_proxy_and_fails_closed", func(t *testing.T) {
		okAccount := healthyGrokQuotaOAuthAccount(501)
		okAccount.SubsiteID = &subA
		okAccount.ProxyID = &subAProxy.ID

		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{},
			Body:       io.NopCloser(strings.NewReader(`{"data":[{"id":"grok-4"}]}`)),
		}}
		accRepo := &grokQuotaAccountRepo{
			mockAccountRepoForPlatform: &mockAccountRepoForPlatform{
				accountsByID: map[int64]*Account{501: okAccount},
			},
		}
		svc := NewGrokQuotaService(accRepo, proxyRepo, NewGrokTokenProvider(accRepo, nil), upstream, nil)

		require.NoError(t, svc.syncGrokObservedModels(context.Background(), okAccount))
		require.Equal(t, "socks5h://u:p@proxy.sub-a.example:1080", upstream.lastProxyURL)

		// Cross-tenant or missing proxy MUST fail closed with ZERO upstream requests (never degrade to direct IP).
		for _, badPID := range []int64{subBProxy.ID, missingProxyID} {
			pid := badPID
			badAccount := healthyGrokQuotaOAuthAccount(502)
			badAccount.SubsiteID = &subA
			badAccount.ProxyID = &pid
			upstreamFail := &httpUpstreamRecorder{}
			svcFail := NewGrokQuotaService(accRepo, proxyRepo, NewGrokTokenProvider(accRepo, nil), upstreamFail, nil)
			err := svcFail.syncGrokObservedModels(context.Background(), badAccount)
			require.Error(t, err)
			require.Nil(t, upstreamFail.lastReq, "must fail closed without making direct outbound request")
		}
	})

	t.Run("grok_quota_service_resolves_subsite_proxy_and_fails_closed", func(t *testing.T) {
		okAccount := healthyGrokQuotaOAuthAccount(601)
		okAccount.SubsiteID = &subA
		okAccount.ProxyID = &subAProxy.ID
		badAccount := healthyGrokQuotaOAuthAccount(602)
		badAccount.SubsiteID = &subA
		badAccount.ProxyID = &subBProxy.ID // cross-tenant!

		accRepo := &grokQuotaAccountRepo{
			mockAccountRepoForPlatform: &mockAccountRepoForPlatform{
				accountsByID: map[int64]*Account{601: okAccount, 602: badAccount},
			},
		}
		upstream := &httpUpstreamRecorder{resp: &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{},
			Body:       io.NopCloser(strings.NewReader(`{"id":"resp_subsite"}`)),
		}}
		svc := NewGrokQuotaService(accRepo, proxyRepo, NewGrokTokenProvider(accRepo, nil), upstream, nil)

		_, err := svc.ProbeUsage(context.Background(), 601)
		require.NoError(t, err)
		require.Equal(t, "socks5h://u:p@proxy.sub-a.example:1080", upstream.lastProxyURL)

		upstreamBad := &httpUpstreamRecorder{}
		svcBad := NewGrokQuotaService(accRepo, proxyRepo, NewGrokTokenProvider(accRepo, nil), upstreamBad, nil)
		_, err = svcBad.ProbeUsage(context.Background(), 602)
		require.Error(t, err)
		require.Equal(t, "GROK_QUOTA_PROXY_UNAVAILABLE", infraerrors.Reason(err))
		require.Nil(t, upstreamBad.lastReq, "must fail closed without falling back to direct host IP")
	})

	t.Run("openai_quota_service_resolves_subsite_proxy_and_fails_closed", func(t *testing.T) {
		expiresAt := time.Now().Add(time.Hour).Format(time.RFC3339)
		makeOAIAccount := func(id int64, subID *int64, pid *int64) *Account {
			return &Account{
				ID:        id,
				Name:      "oai-subsite",
				Platform:  PlatformOpenAI,
				Type:      AccountTypeOAuth,
				Status:    StatusActive,
				SubsiteID: subID,
				ProxyID:   pid,
				Credentials: map[string]any{
					"access_token":       "oai-test-access",
					"chatgpt_account_id": "acct-test-1",
					"expires_at":         expiresAt,
				},
			}
		}

		okAcc := makeOAIAccount(701, &subA, &subAProxy.ID)
		crossAcc := makeOAIAccount(702, &subA, &subBProxy.ID)
		missingAcc := makeOAIAccount(703, &subA, &missingProxyID)

		accRepo := &mockAccountRepoForPlatform{
			accountsByID: map[int64]*Account{701: okAcc, 702: crossAcc, 703: missingAcc},
		}
		tokProvider := NewOpenAITokenProvider(accRepo, nil, nil)
		dummyFactory := func(_ string) (*req.Client, error) { return req.C(), nil }
		svc := NewOpenAIQuotaService(accRepo, proxyRepo, tokProvider, dummyFactory)

		_, _, gotProxyURL, _, err := svc.prepareUpstreamCall(context.Background(), 701)
		require.NoError(t, err)
		require.Equal(t, "socks5h://u:p@proxy.sub-a.example:1080", gotProxyURL)

		for _, badID := range []int64{702, 703} {
			_, _, badURL, _, err := svc.prepareUpstreamCall(context.Background(), badID)
			require.Error(t, err)
			require.Equal(t, "OPENAI_QUOTA_PROXY_UNAVAILABLE", infraerrors.Reason(err))
			require.Empty(t, badURL)
		}
	})
}

func TestSubsiteSelfOperatedProxy_UpdateRunsInsideWithSubsiteProxyTx(t *testing.T) {
	ctx := publicDNSContext()
	repo := newMemSubsiteProxyRepo()
	svc := NewSubsiteConsoleService(nil, nil, nil, nil, nil, nil, nil, nil, nil, nil)
	svc.SetSelfOperatedProxyDeps(repo, nil)

	subA := &Subsite{ID: 10, OwnerUserID: 1001, Status: SubsiteStatusActive}
	p1, err := svc.CreateOwnerSelfOperatedProxy(ctx, subA, SubsiteSelfOperatedProxyCreateInput{
		Name:     "A-primary",
		Protocol: "socks5h",
		Host:     "proxy.public.example",
		Port:     1080,
		Username: "alice",
		Password: "secret",
	})
	require.NoError(t, err)
	p2, err := svc.CreateOwnerSelfOperatedProxy(ctx, subA, SubsiteSelfOperatedProxyCreateInput{
		Name:     "A-backup",
		Protocol: "socks5h",
		Host:     "proxy2.public.example",
		Port:     1080,
	})
	require.NoError(t, err)

	txBefore := repo.txCalls.Load()
	newName := "A-primary-updated"
	modeProxy := FallbackModeProxy
	updated, err := svc.UpdateOwnerSelfOperatedProxy(ctx, subA, p1.ID, SubsiteSelfOperatedProxyUpdateInput{
		Name:          &newName,
		FallbackMode:  &modeProxy,
		BackupProxyID: &p2.ID,
	})
	require.NoError(t, err)
	require.Equal(t, "A-primary-updated", updated.Name)
	require.NotNil(t, updated.BackupProxyID)
	require.Equal(t, p2.ID, *updated.BackupProxyID)
	require.Equal(t, txBefore+1, repo.txCalls.Load(), "UpdateOwnerSelfOperatedProxy must execute inside withSubsiteProxyTx")
}
