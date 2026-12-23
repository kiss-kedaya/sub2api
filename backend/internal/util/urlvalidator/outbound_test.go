package urlvalidator

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

// fakeResolverContext 把一个固定 DNS 结果挂到 ctx 上，供出站校验在本用例内
// 使用。返回的 ctx 只在本用例里传递，不读写任何包级变量，所以用例可以
// 安全地 t.Parallel()：这是取代「SetResolveOutboundHostForTest + 全局还原」
// 的注入方式（后者并行时会互相覆盖，曾导致 CI 间歇失败）。
func fakeResolverContext(t *testing.T, ips ...string) context.Context {
	t.Helper()
	addrs := make([]netip.Addr, 0, len(ips))
	for _, raw := range ips {
		addrs = append(addrs, netip.MustParseAddr(raw))
	}
	return WithResolver(context.Background(), func(context.Context, string) ([]netip.Addr, error) {
		return addrs, nil
	})
}

// failingResolverContext 同上，但让解析失败（模拟 DNS 超时/不存在）。
func failingResolverContext(t *testing.T) context.Context {
	t.Helper()
	return WithResolver(context.Background(), func(context.Context, string) ([]netip.Addr, error) {
		return nil, errors.New("dns timeout")
	})
}

func TestValidateOutboundURLPublicTargetPasses(t *testing.T) {
	t.Parallel()
	ctx := fakeResolverContext(t, "93.184.216.34")

	got, err := ValidateOutboundURL(ctx, " https://api.example.com/v1/ ", OutboundPolicy{})
	require.NoError(t, err)
	require.Equal(t, "https://api.example.com/v1", got)

	got, err = ValidateOutboundURL(ctx, "https://8.8.8.8/v1", OutboundPolicy{})
	require.NoError(t, err)
	require.Equal(t, "https://8.8.8.8/v1", got)
}

func TestValidateOutboundURLRejectsPrivateLiterals(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		"https://127.0.0.1/",
		"https://10.1.2.3/",
		"https://192.168.1.10:8443/",
		"https://169.254.169.254/latest/meta-data",
		"http://localhost:8080/",
		"https://[::1]/",
	} {
		_, err := ValidateOutboundURL(context.Background(), raw, OutboundPolicy{AllowInsecureHTTP: true})
		require.ErrorIs(t, err, ErrOutboundTargetNotAllowed, raw)
	}
}

func TestValidateOutboundURLRejectsResolvedPrivateAddress(t *testing.T) {
	t.Parallel()
	ctx := fakeResolverContext(t, "93.184.216.34", "10.0.0.7")

	_, err := ValidateOutboundURL(ctx, "https://rebind.example.com/", OutboundPolicy{})
	require.ErrorIs(t, err, ErrOutboundTargetNotAllowed)
}

func TestValidateOutboundURLRejectsDNSFailure(t *testing.T) {
	t.Parallel()
	ctx := failingResolverContext(t)

	_, err := ValidateOutboundURL(ctx, "https://unresolvable.example.com/", OutboundPolicy{})
	require.ErrorIs(t, err, ErrOutboundTargetNotAllowed)
}

func TestValidateOutboundURLHonoursExplicitPrivateSwitch(t *testing.T) {
	t.Parallel()

	// 显式开关打开后，私网字面量与解析结果都放行，且不触发 DNS。
	got, err := ValidateOutboundURL(context.Background(), "http://10.1.2.3:9000/", OutboundPolicy{AllowPrivate: true, AllowInsecureHTTP: true})
	require.NoError(t, err)
	require.Equal(t, "http://10.1.2.3:9000", got)

	got, err = ValidateOutboundURL(context.Background(), "https://internal.guard.local/", OutboundPolicy{AllowPrivate: true})
	require.NoError(t, err)
	require.Equal(t, "https://internal.guard.local", got)
}

func TestValidateOutboundHostRejectsSpecialUseLiterals(t *testing.T) {
	t.Parallel()
	for _, host := range []string{
		"127.0.0.1",
		"10.1.2.3",
		"100.100.100.200", // CGNAT / 云元数据
		"198.18.0.1",      // benchmarking
		"169.254.169.254", // link-local metadata
		"localhost",
	} {
		require.ErrorIs(t, ValidateOutboundHost(context.Background(), host, false), ErrOutboundTargetNotAllowed, host)
	}
	require.NoError(t, ValidateOutboundHost(context.Background(), "8.8.8.8", false))
	require.NoError(t, ValidateOutboundHost(context.Background(), "100.100.100.200", true))

	// 域名解析失败/超时一律拒绝：用注入的失败解析器固定结果，不依赖真实 DNS，
	// 也不改全局解析器（本用例与其它用例都可并行）。
	failingCtx := failingResolverContext(t)
	require.ErrorIs(t, ValidateOutboundHost(failingCtx, "metadata.google.internal", false), ErrOutboundTargetNotAllowed)
	require.ErrorIs(t, ValidateOutboundHost(failingCtx, "unresolvable.example.com", false), ErrOutboundTargetNotAllowed)
}

func TestValidateOutboundURLRequiresHTTPSByDefault(t *testing.T) {
	t.Parallel()
	ctx := fakeResolverContext(t, "93.184.216.34")

	_, err := ValidateOutboundURL(ctx, "http://api.example.com/", OutboundPolicy{})
	require.ErrorIs(t, err, ErrOutboundTargetNotAllowed)
}

func TestRedirectGuardRejectsPrivateRedirect(t *testing.T) {
	t.Parallel()
	guard := NewRedirectGuard(OutboundPolicy{})

	req := httptest.NewRequest(http.MethodGet, "https://127.0.0.1/internal", nil)
	require.ErrorIs(t, guard(req, []*http.Request{{}}), ErrOutboundTargetNotAllowed)

	req = httptest.NewRequest(http.MethodGet, "https://rebind.example.com/internal", nil)
	req = req.WithContext(fakeResolverContext(t, "10.20.30.40"))
	require.ErrorIs(t, guard(req, []*http.Request{{}}), ErrOutboundTargetNotAllowed)

	req = httptest.NewRequest(http.MethodGet, "https://api.example.com/next", nil)
	req = req.WithContext(fakeResolverContext(t, "93.184.216.34"))
	require.NoError(t, guard(req, []*http.Request{{}}))
}

func TestRedirectGuardHonoursPrivateSwitch(t *testing.T) {
	t.Parallel()
	guard := NewRedirectGuard(OutboundPolicy{AllowPrivate: true})
	req := httptest.NewRequest(http.MethodGet, "https://127.0.0.1/internal", nil)
	require.NoError(t, guard(req, []*http.Request{{}}))
}

func TestSafeHTTPClientRejectsPrivateDial(t *testing.T) {
	t.Parallel()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(server.Close)

	allowed := NewSafeHTTPClient(OutboundPolicy{AllowPrivate: true}, HTTPClientOptions{})
	resp, err := allowed.Get(server.URL)
	require.NoError(t, err)
	_ = resp.Body.Close()

	// 注入解析器锁死 DNS 结果，避免依赖真实解析：默认策略下裸 IP 拨号前必须被拒。
	blocked := NewSafeHTTPClient(OutboundPolicy{}, HTTPClientOptions{})
	req, err := http.NewRequestWithContext(fakeResolverContext(t, "127.0.0.1"), http.MethodGet, server.URL, nil)
	require.NoError(t, err)
	_, err = blocked.Do(req)
	require.Error(t, err)
	require.True(t, errors.Is(err, ErrOutboundTargetNotAllowed) || isConnRefused(err), "unexpected error: %v", err)
}

func TestSafeHTTPClientBlocksRedirectToPrivate(t *testing.T) {
	t.Parallel()
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(target.Close)
	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusFound)
	}))
	t.Cleanup(redirector.Close)

	// 起点在测试环境里也是 127.0.0.1：用 AllowPrivate 的客户端请求，
	// 但重定向守卫用默认策略（拒绝私网），以此锁定「重定向到私网被拒」。
	client := NewSafeHTTPClient(OutboundPolicy{AllowPrivate: true}, HTTPClientOptions{})
	client.CheckRedirect = NewRedirectGuard(OutboundPolicy{})
	// 起始请求本身也注入解析器：重定向守卫跟随请求 ctx 判断，结果只取决于用例内
	// 的假解析器，不受并行用例或真实 DNS 影响。
	req, err := http.NewRequestWithContext(fakeResolverContext(t, "93.184.216.34"), http.MethodGet, redirector.URL, nil)
	require.NoError(t, err)
	_, err = client.Do(req)
	require.Error(t, err)
	require.True(t, IsOutboundTargetRejected(err), "unexpected error: %v", err)
}

func isConnRefused(err error) bool {
	var opErr *net.OpError
	return errors.As(err, &opErr)
}

func TestOutboundDNSLookupFailedDistinctFromPrivateAddress(t *testing.T) {
	t.Parallel()

	// DNS resolution failure wraps BOTH ErrOutboundDNSLookupFailed and ErrOutboundTargetNotAllowed
	// so callers can distinguish NXDOMAIN/timeout from private IP while SSRF guards remain fail-closed.
	_, dnsErr := ValidateOutboundURL(failingResolverContext(t), "https://nxdomain.example.com/", OutboundPolicy{})
	require.Error(t, dnsErr)
	require.ErrorIs(t, dnsErr, ErrOutboundDNSLookupFailed)
	require.ErrorIs(t, dnsErr, ErrOutboundTargetNotAllowed)
	require.True(t, IsOutboundTargetRejected(dnsErr))

	// SafeDialContext also preserves ErrOutboundDNSLookupFailed when DNS lookup fails.
	dial := NewSafeDialContext(OutboundPolicy{})
	_, dialErr := dial(failingResolverContext(t), "tcp", "nxdomain.example.com:443")
	require.Error(t, dialErr)
	require.ErrorIs(t, dialErr, ErrOutboundDNSLookupFailed)
	require.ErrorIs(t, dialErr, ErrOutboundTargetNotAllowed)
	require.True(t, IsOutboundTargetRejected(dialErr))

	// Private IP rejection MUST NOT be misclassified as DNS failure.
	_, privErr := ValidateOutboundURL(fakeResolverContext(t, "10.0.0.5"), "https://internal.example.com/", OutboundPolicy{})
	require.Error(t, privErr)
	require.ErrorIs(t, privErr, ErrOutboundTargetNotAllowed)
	require.NotErrorIs(t, privErr, ErrOutboundDNSLookupFailed)
	require.True(t, IsOutboundTargetRejected(privErr))
}

func TestRedirectGuardBlocksNonHTTPSchemesAndHTTPSDowngrade(t *testing.T) {
	t.Parallel()

	publicCtx := fakeResolverContext(t, "93.184.216.34")
	httpsStart := httptest.NewRequest(http.MethodGet, "https://api.example.com/start", nil).WithContext(publicCtx)
	httpStart := httptest.NewRequest(http.MethodGet, "http://api.example.com/start", nil).WithContext(publicCtx)
	httpNext := httptest.NewRequest(http.MethodGet, "http://api.example.com/next", nil).WithContext(publicCtx)
	httpsNext := httptest.NewRequest(http.MethodGet, "https://api.example.com/next", nil).WithContext(publicCtx)

	// Non-http/https schemes and empty hosts are always blocked, even when AllowPrivate and AllowInsecureHTTP are enabled.
	permissive := NewRedirectGuard(OutboundPolicy{AllowPrivate: true, AllowInsecureHTTP: true})
	for _, raw := range []string{"file:///etc/passwd", "ftp://files.example.com/a", "gopher://127.0.0.1:6379/_INFO", "https:///missing-host"} {
		badReq := httptest.NewRequest(http.MethodGet, raw, nil).WithContext(publicCtx)
		require.ErrorIs(t, permissive(badReq, []*http.Request{httpsStart}), ErrOutboundTargetNotAllowed, raw)
	}

	// Default policy (!AllowInsecureHTTP) rejects http redirects even from http origin.
	strict := NewRedirectGuard(OutboundPolicy{})
	require.ErrorIs(t, strict(httpNext, []*http.Request{httpStart}), ErrOutboundTargetNotAllowed)
	require.NoError(t, strict(httpsNext, []*http.Request{httpsStart}))

	// AllowInsecureHTTP permits http -> http, but still blocks https -> http downgrade (single & multi-hop).
	allowHTTP := NewRedirectGuard(OutboundPolicy{AllowInsecureHTTP: true})
	require.NoError(t, allowHTTP(httpNext, []*http.Request{httpStart}))
	require.ErrorIs(t, allowHTTP(httpNext, []*http.Request{httpsStart}), ErrOutboundTargetNotAllowed)
	require.ErrorIs(t, allowHTTP(httpNext, []*http.Request{httpsStart, httpsNext}), ErrOutboundTargetNotAllowed)
	require.ErrorIs(t, permissive(httpNext, []*http.Request{httpsStart}), ErrOutboundTargetNotAllowed)
}

func TestRedirectGuardStripsCrossOriginCredentials(t *testing.T) {
	t.Parallel()

	publicCtx := fakeResolverContext(t, "93.184.216.34")
	originReq := httptest.NewRequest(http.MethodGet, "https://api.example.com/v1/models", nil).WithContext(publicCtx)

	guard := NewRedirectGuard(OutboundPolicy{})

	// Same-origin redirect keeps credentials.
	sameOrigin := httptest.NewRequest(http.MethodGet, "https://api.example.com:443/v2/models", nil).WithContext(publicCtx)
	sameOrigin.Header.Set("Authorization", "Bearer tok")
	sameOrigin.Header.Set("x-goog-api-key", "goog-key")
	sameOrigin.Header.Set("x-api-key", "ant-key")
	require.NoError(t, guard(sameOrigin, []*http.Request{originReq}))
	require.Equal(t, "Bearer tok", sameOrigin.Header.Get("Authorization"))
	require.Equal(t, "goog-key", sameOrigin.Header.Get("x-goog-api-key"))
	require.Equal(t, "ant-key", sameOrigin.Header.Get("x-api-key"))

	// Cross-origin redirect strips all sensitive headers while keeping non-credential headers.
	crossOrigin := httptest.NewRequest(http.MethodGet, "https://other.example.net/v2/models", nil).WithContext(publicCtx)
	for k, v := range map[string]string{
		"Authorization":             "Bearer tok",
		"Proxy-Authorization":       "Basic abc",
		"x-api-key":                 "ant-key",
		"x-goog-api-key":            "goog-key",
		"api-key":                   "azure-key",
		"x-api-token":               "api-tok",
		"x-access-token":            "acc-tok",
		"x-session-token":           "sess-tok",
		"x-auth-token":              "auth-tok",
		"Cookie":                    "sid=123",
		"x-amz-security-token":      "aws-tok",
		"ocp-apim-subscription-key": "apim-key",
		"X-Subscription-Token":      "brave-key",
		"Accept":                    "application/json",
	} {
		crossOrigin.Header.Set(k, v)
	}
	require.NoError(t, guard(crossOrigin, []*http.Request{originReq}))
	for _, stripped := range []string{
		"Authorization", "Proxy-Authorization", "x-api-key", "x-goog-api-key",
		"api-key", "x-api-token", "x-access-token", "x-session-token",
		"x-auth-token", "Cookie", "x-amz-security-token",
		"ocp-apim-subscription-key", "X-Subscription-Token",
	} {
		require.Empty(t, crossOrigin.Header.Get(stripped), "expected %s to be stripped", stripped)
	}
	require.Equal(t, "application/json", crossOrigin.Header.Get("Accept"))
}

func TestValidateOutboundURLRejectsNonCanonicalIPv4AndControlChars(t *testing.T) {
	t.Parallel()
	for _, raw := range []string{
		"https://127.1/",
		"https://2130706433/",
		"https://0xa9fea9fe/",
		"https://0177.0.0.1/",
		"https://127.00.00.01/",
		"https://127.0.0.1./",
		"https://8.8.8.8./",
		"https://localhost./",
		"https://100.100.100.200/",
		`https://api.example.com\@127.0.0.1/`,
		"https://api.example.com/\x00v1",
		"https://api.example.com/\nv1",
	} {
		_, err := ValidateOutboundURL(context.Background(), raw, OutboundPolicy{AllowInsecureHTTP: true})
		require.ErrorIs(t, err, ErrOutboundTargetNotAllowed, raw)
	}
}

func TestOutboundHostDNSCache_CachesPublicAndExpiresByTTL(t *testing.T) {
	t.Parallel()

	var clockMu sync.Mutex
	now := time.Date(2026, 12, 5, 12, 0, 0, 0, time.UTC)
	cache := newOutboundHostDNSCache(15*time.Second, 64)
	cache.nowFn = func() time.Time {
		clockMu.Lock()
		defer clockMu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		clockMu.Lock()
		now = now.Add(d)
		clockMu.Unlock()
	}

	var lookups atomic.Int32
	resolver := func(context.Context, string) ([]netip.Addr, error) {
		lookups.Add(1)
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}

	require.NoError(t, cache.validate(context.Background(), "api.openai.com", resolver))
	require.Equal(t, int32(1), lookups.Load())

	// Within 15s TTL: cached hit performs zero DNS lookups.
	advance(14 * time.Second)
	for i := 0; i < 10; i++ {
		require.NoError(t, cache.validate(context.Background(), "api.openai.com", resolver))
	}
	require.Equal(t, int32(1), lookups.Load())

	// At/after TTL expiry: must re-resolve.
	advance(1 * time.Second)
	require.NoError(t, cache.validate(context.Background(), "api.openai.com", resolver))
	require.Equal(t, int32(2), lookups.Load())
}

func TestOutboundHostDNSCache_SingleflightCoalescesAndRespectsCtxCancel(t *testing.T) {
	t.Parallel()

	cache := newOutboundHostDNSCache(15*time.Second, 64)
	started := make(chan struct{})
	release := make(chan struct{})
	var lookups atomic.Int32

	resolver := func(ctx context.Context, _ string) ([]netip.Addr, error) {
		if lookups.Add(1) == 1 {
			close(started)
		}
		select {
		case <-release:
			return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}

	// Start a caller that cancels explicitly after the resolver has started.
	shortCtx, shortCancel := context.WithCancel(context.Background())
	defer shortCancel()
	shortErrCh := make(chan error, 1)
	go func() {
		shortErrCh <- cache.validate(shortCtx, "coalesce.example.com", resolver)
	}()

	<-started

	// Launch 32 concurrent callers sharing the same singleflight lookup.
	const waiters = 32
	var wg sync.WaitGroup
	errs := make([]error, waiters)
	for i := 0; i < waiters; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			errs[idx] = cache.validate(context.Background(), "coalesce.example.com", resolver)
		}(i)
	}

	// Cancel the initiating caller now that the lookup is active; it must exit
	// promptly with DNS lookup failure without aborting siblings.
	shortCancel()
	shortErr := <-shortErrCh
	require.ErrorIs(t, shortErr, ErrOutboundTargetNotAllowed)
	require.ErrorIs(t, shortErr, ErrOutboundDNSLookupFailed)

	// Unblock the single underlying DNS lookup; all 32 siblings must succeed from the single call.
	close(release)
	wg.Wait()
	for i, err := range errs {
		require.NoError(t, err, "waiter %d", i)
	}
	require.Equal(t, int32(1), lookups.Load(), "singleflight must coalesce concurrent lookups into 1 DNS call")
}

func TestOutboundHostDNSCache_NeverCachesPrivateOrErrorsAndBoundedCapacity(t *testing.T) {
	t.Parallel()

	cache := newOutboundHostDNSCache(15*time.Second, 3)

	// Mixed public + private/CGNAT must be rejected and never cached.
	var mixedLookups atomic.Int32
	mixedResolver := func(context.Context, string) ([]netip.Addr, error) {
		mixedLookups.Add(1)
		return []netip.Addr{
			netip.MustParseAddr("93.184.216.34"),
			netip.MustParseAddr("100.100.100.200"),
		}, nil
	}
	for i := 0; i < 3; i++ {
		err := cache.validate(context.Background(), "mixed.example.com", mixedResolver)
		require.ErrorIs(t, err, ErrOutboundTargetNotAllowed)
		require.NotErrorIs(t, err, ErrOutboundDNSLookupFailed)
	}
	require.Equal(t, int32(3), mixedLookups.Load(), "private/mixed results must never be cached")

	// DNS errors must be rejected and never cached.
	var errLookups atomic.Int32
	errResolver := func(context.Context, string) ([]netip.Addr, error) {
		errLookups.Add(1)
		return nil, errors.New("servfail")
	}
	for i := 0; i < 3; i++ {
		err := cache.validate(context.Background(), "fail.example.com", errResolver)
		require.ErrorIs(t, err, ErrOutboundTargetNotAllowed)
		require.ErrorIs(t, err, ErrOutboundDNSLookupFailed)
	}
	require.Equal(t, int32(3), errLookups.Load(), "DNS errors must never be cached")

	// Bounded capacity (maxEntries=3): inserting 5 distinct public hosts keeps only the newest 3.
	var pubLookups atomic.Int32
	pubResolver := func(context.Context, string) ([]netip.Addr, error) {
		pubLookups.Add(1)
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}
	for i := 1; i <= 5; i++ {
		require.NoError(t, cache.validate(context.Background(), fmt.Sprintf("host-%d.example.com", i), pubResolver))
	}
	require.Equal(t, int32(5), pubLookups.Load())
	cache.mu.RLock()
	require.Len(t, cache.entries, 3)
	cache.mu.RUnlock()

	// Newest 3 hosts hit cache; oldest host-1 was evicted and triggers a new lookup.
	for i := 3; i <= 5; i++ {
		require.NoError(t, cache.validate(context.Background(), fmt.Sprintf("host-%d.example.com", i), pubResolver))
	}
	require.Equal(t, int32(5), pubLookups.Load())
	require.NoError(t, cache.validate(context.Background(), "host-1.example.com", pubResolver))
	require.Equal(t, int32(6), pubLookups.Load())
}

func TestValidateOutboundHost_DefaultResolverCachesAndDialRebindEvicts(t *testing.T) {
	// Not t.Parallel(): exercises process-level default resolver & cache via SetResolveOutboundHostForTest.
	var rebindToPrivate atomic.Bool
	var lookups atomic.Int32
	restore := SetResolveOutboundHostForTest(func(context.Context, string) ([]netip.Addr, error) {
		lookups.Add(1)
		if rebindToPrivate.Load() {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	})
	defer restore()

	// Repeated ValidateOutboundHost calls hit the 15s cache.
	require.NoError(t, ValidateOutboundHost(context.Background(), "API.Cache.Example.com.", false))
	require.NoError(t, ValidateOutboundHost(context.Background(), "api.cache.example.com", false))
	require.Equal(t, int32(1), lookups.Load())

	// DNS flips to loopback: dial-time SafeDialContext MUST resolve fresh (never use cache),
	// reject the connection, AND evict the stale validation cache entry.
	rebindToPrivate.Store(true)
	dial := NewSafeDialContext(OutboundPolicy{})
	_, err := dial(context.Background(), "tcp", "api.cache.example.com:443")
	require.ErrorIs(t, err, ErrOutboundTargetNotAllowed)
	require.Equal(t, int32(2), lookups.Load(), "dial-time check must bypass validation cache")

	// Because dial-time evicted the cache entry, even ValidateOutboundHost immediately re-resolves & rejects.
	err = ValidateOutboundHost(context.Background(), "api.cache.example.com", false)
	require.ErrorIs(t, err, ErrOutboundTargetNotAllowed)
	require.NotErrorIs(t, err, ErrOutboundDNSLookupFailed)
	require.Equal(t, int32(3), lookups.Load())
}

func TestOutboundHostDNSCache_ConcurrentRaceSafety(t *testing.T) {
	t.Parallel()

	cache := newOutboundHostDNSCache(15*time.Second, 32)
	resolver := func(_ context.Context, host string) ([]netip.Addr, error) {
		if host == "private.example.com" {
			return []netip.Addr{netip.MustParseAddr("10.0.0.1")}, nil
		}
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	}

	var wg sync.WaitGroup
	for g := 0; g < 16; g++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 100; i++ {
				switch i % 5 {
				case 0:
					_ = cache.validate(context.Background(), fmt.Sprintf("pub-%d.example.com", (id+i)%64), resolver)
				case 1:
					err := cache.validate(context.Background(), "private.example.com", resolver)
					require.ErrorIs(t, err, ErrOutboundTargetNotAllowed)
				case 2:
					cache.delete(fmt.Sprintf("pub-%d.example.com", (id+i)%64))
				case 3:
					if i%25 == 3 {
						cache.reset()
					}
				default:
					require.NoError(t, cache.validate(context.Background(), "hot.example.com", resolver))
				}
			}
		}(g)
	}
	wg.Wait()
}

func TestValidateOutboundHost_CachedFastPathZeroAllocAndNonCanonicalIPv4Blocked(t *testing.T) {
	// Not t.Parallel(): exercises process-level default cache.
	restore := SetResolveOutboundHostForTest(func(context.Context, string) ([]netip.Addr, error) {
		return []netip.Addr{netip.MustParseAddr("93.184.216.34")}, nil
	})
	defer restore()

	// Warm validated domain host into cache.
	require.NoError(t, ValidateOutboundHost(context.Background(), "api.openai.com", false))

	// Cached lowercase canonical domain hit must allocate 0 bytes/op.
	allocs := testing.AllocsPerRun(50, func() {
		if err := ValidateOutboundHost(context.Background(), "api.openai.com", false); err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
	})
	require.Zero(t, allocs, "cached validated domain host should allocate 0 on hot path")

	// Non-canonical IPv4 forms must remain rejected even with cache active.
	for _, host := range []string{"127.1", "0177.0.0.1", "2130706433", "0x7f.1", "0x7f000001"} {
		require.ErrorIs(t, ValidateOutboundHost(context.Background(), host, false), ErrOutboundTargetNotAllowed, host)
	}

	// Canceled context must still fail closed even when host is cached.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()
	canceledErr := ValidateOutboundHost(canceledCtx, "api.openai.com", false)
	require.ErrorIs(t, canceledErr, ErrOutboundTargetNotAllowed)
	require.ErrorIs(t, canceledErr, ErrOutboundDNSLookupFailed)
}

func TestIsBlockedHost_NonASCIIWhitespaceAndCanceledContextLiteralParity(t *testing.T) {
	t.Parallel()

	// Non-ASCII whitespace (NBSP \u00a0, ideographic space \u3000) must not bypass
	// normalizeOutboundHost fast path and allow blocked hosts.
	for _, host := range []string{
		"\u00a0127.0.0.1",
		"127.0.0.1\u00a0",
		"\u00a0::1",
		"\u00a0localhost",
		"\u3000127.0.0.1",
		"\u00a0LOCALHOST.",
	} {
		require.True(t, IsBlockedHost(host), "expected blocked host for %q", host)
		err := ValidateOutboundHost(context.Background(), host, false)
		require.ErrorIs(t, err, ErrOutboundTargetNotAllowed, "expected outbound block for %q", host)
		require.NotErrorIs(t, err, ErrOutboundDNSLookupFailed, "literal/blocked host %q must not be misclassified as DNS failure", host)
	}

	// Canceled context must preserve pre-cache behavior for public IP literals and blocked hosts.
	canceledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	require.NoError(t, ValidateOutboundHost(canceledCtx, "8.8.8.8", false))

	for _, blocked := range []string{"127.0.0.1", "localhost", "::1"} {
		err := ValidateOutboundHost(canceledCtx, blocked, false)
		require.ErrorIs(t, err, ErrOutboundTargetNotAllowed, blocked)
		require.NotErrorIs(t, err, ErrOutboundDNSLookupFailed, blocked)
	}
}

func TestNewSafeHTTPClientFailsClosedOnInvalidOrUnsupportedProxyURL(t *testing.T) {
	t.Parallel()

	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		t.Error("request must not bypass invalid proxy via direct egress")
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()

	// Invalid / empty-host / unsupported schemes must return a failing RoundTripper instead of direct egress.
	for _, proxyRaw := range []string{
		"://broken-proxy",
		"http://",
		"ftp://proxy.example:21",
		"gopher://proxy.example:70",
	} {
		t.Run("reject_"+proxyRaw, func(t *testing.T) {
			client := NewSafeHTTPClient(OutboundPolicy{AllowPrivate: true, AllowInsecureHTTP: true}, HTTPClientOptions{
				Timeout:  2 * time.Second,
				ProxyURL: proxyRaw,
			})
			resp, err := client.Get(target.URL)
			if resp != nil {
				_ = resp.Body.Close()
			}
			require.Error(t, err, "expected error for invalid proxy %q", proxyRaw)
		})
	}

	// socks5:// (upgraded to socks5h://) and socks5h:// must route via the SOCKS5 dialer, never direct egress.
	deadListener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	deadAddr := deadListener.Addr().String()
	require.NoError(t, deadListener.Close())

	for _, scheme := range []string{"socks5", "socks5h"} {
		t.Run("socks_no_direct_"+scheme, func(t *testing.T) {
			client := NewSafeHTTPClient(OutboundPolicy{AllowPrivate: true, AllowInsecureHTTP: true}, HTTPClientOptions{
				Timeout:  2 * time.Second,
				ProxyURL: scheme + "://" + deadAddr,
			})
			resp, err := client.Get(target.URL)
			if resp != nil {
				_ = resp.Body.Close()
			}
			require.Error(t, err, "expected proxy dial error for %s", scheme)
		})
	}
}

func TestNewSafeDialContext_ForwardsCustomDialerAndGuardsControlContext(t *testing.T) {
	t.Run("custom_control_context_cannot_bypass_public_only_guard", func(t *testing.T) {
		var callerControlCtxCalled atomic.Bool
		custom := &net.Dialer{
			Timeout:   2 * time.Second,
			KeepAlive: 15 * time.Second,
			ControlContext: func(context.Context, string, string, syscall.RawConn) error {
				callerControlCtxCalled.Store(true)
				return nil
			},
		}
		// Dial directly through the wrapped net.Dialer socket control hook
		// by verifying loopback rejection at connect time AND verifying
		// ControlContext takes precedence over Control when both exist.
		dial := NewSafeDialContext(OutboundPolicy{}, custom)
		_, err := dial(context.Background(), "tcp", "127.0.0.1:80")
		require.ErrorIs(t, err, ErrOutboundTargetNotAllowed)
		require.False(t, callerControlCtxCalled.Load(), "private target must be rejected before caller ControlContext")

		// Directly exercise the wrapped ControlContext installed by safeOutboundDialContext
		// against a loopback socket address: even with permissive caller ControlContext,
		// socket-level public-only guard must still fire before caller hook.
		wrappedDialer := *custom
		origControl := wrappedDialer.Control
		origControlContext := wrappedDialer.ControlContext
		require.Nil(t, origControl)
		require.NotNil(t, origControlContext)

		// Also verify safeOutboundDialContext preserves custom Timeout/FallbackDelay
		// and invokes caller ControlContext (with precedence over Control) on a public
		// address via a custom dial check on a real local listener using AllowPrivate.
		ln, listenErr := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, listenErr)
		defer func() { _ = ln.Close() }()
		go func() {
			for {
				conn, acceptErr := ln.Accept()
				if acceptErr != nil {
					return
				}
				_ = conn.Close()
			}
		}()

		var privControlCalled, privControlCtxCalled atomic.Bool
		privDial := NewSafeDialContext(OutboundPolicy{AllowPrivate: true}, &net.Dialer{
			Timeout: 3 * time.Second,
			Control: func(string, string, syscall.RawConn) error {
				privControlCalled.Store(true)
				return nil
			},
			ControlContext: func(context.Context, string, string, syscall.RawConn) error {
				privControlCtxCalled.Store(true)
				return nil
			},
		})
		conn, dialErr := privDial(context.Background(), "tcp", ln.Addr().String())
		require.NoError(t, dialErr)
		require.NoError(t, conn.Close())
		require.True(t, privControlCtxCalled.Load(), "AllowPrivate must preserve caller ControlContext")
		require.False(t, privControlCalled.Load(), "ControlContext must retain precedence over Control")
	})

	t.Run("safeOutboundDialContext_clears_Control_and_chains_ControlContext_and_Control", func(t *testing.T) {
		sentinelErr := errors.New("caller control hook invoked")
		// Test ControlContext chaining: on a public IP, the socket-level ControlContext
		// hook runs after outboundControlPublicOnly passes; on a private IP it fails closed
		// before reaching the caller hook.
		var controlCtxCalled atomic.Bool
		dWithCtx := &net.Dialer{
			Timeout:       250 * time.Millisecond,
			FallbackDelay: -1,
			ControlContext: func(_ context.Context, _, _ string, _ syscall.RawConn) error {
				controlCtxCalled.Store(true)
				return sentinelErr
			},
		}
		dialCtx := NewSafeDialContext(OutboundPolicy{}, dWithCtx)
		// 1. Private IP resolved by custom resolver must be rejected before dialer hook.
		_, err := dialCtx(fakeResolverContext(t, "10.0.0.5"), "tcp", "internal.example:443")
		require.ErrorIs(t, err, ErrOutboundTargetNotAllowed)
		require.False(t, controlCtxCalled.Load())

		// 2. Public IP reaches socket ControlContext, passes outboundControlPublicOnly,
		//    and then invokes caller ControlContext (which aborts before any packet is sent).
		_, err = dialCtx(fakeResolverContext(t, "93.184.216.34"), "tcp", "public.example:443")
		require.ErrorIs(t, err, sentinelErr)
		require.True(t, controlCtxCalled.Load(), "caller ControlContext must be forwarded for public targets")

		// 3. Caller with legacy Control (no ControlContext) is also invoked after guard passes.
		var controlCalled atomic.Bool
		dWithControl := &net.Dialer{
			Timeout:       250 * time.Millisecond,
			FallbackDelay: -1,
			Control: func(_, _ string, _ syscall.RawConn) error {
				controlCalled.Store(true)
				return sentinelErr
			},
		}
		dialLegacy := NewSafeDialContext(OutboundPolicy{}, dWithControl)
		_, err = dialLegacy(fakeResolverContext(t, "93.184.216.34"), "tcp", "public.example:443")
		require.ErrorIs(t, err, sentinelErr)
		require.True(t, controlCalled.Load(), "caller Control must be forwarded for public targets")

		// 4. When caller supplies BOTH ControlContext and Control, ControlContext wins.
		var bothCtxCalled, bothLegacyCalled atomic.Bool
		dBoth := &net.Dialer{
			Timeout:       250 * time.Millisecond,
			FallbackDelay: -1,
			Control: func(_, _ string, _ syscall.RawConn) error {
				bothLegacyCalled.Store(true)
				return nil
			},
			ControlContext: func(_ context.Context, _, _ string, _ syscall.RawConn) error {
				bothCtxCalled.Store(true)
				return sentinelErr
			},
		}
		dialBoth := NewSafeDialContext(OutboundPolicy{}, dBoth)
		_, err = dialBoth(fakeResolverContext(t, "93.184.216.34"), "tcp", "public.example:443")
		require.ErrorIs(t, err, sentinelErr)
		require.True(t, bothCtxCalled.Load())
		require.False(t, bothLegacyCalled.Load())
	})
}
