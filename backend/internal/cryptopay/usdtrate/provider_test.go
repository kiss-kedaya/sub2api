package usdtrate

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func okxPayload(prices ...string) []byte {
	type order struct {
		Price string `json:"price"`
	}
	sell := make([]order, 0, len(prices))
	for _, price := range prices {
		sell = append(sell, order{Price: price})
	}
	raw, err := json.Marshal(map[string]any{
		"code": 0,
		"msg":  "",
		"data": map[string]any{"sell": sell},
	})
	if err != nil {
		panic(err)
	}
	return raw
}

func TestProviderAveragesLowest10UnsortedSellOrders(t *testing.T) {
	restore := SetAllowPrivateForTest(true)
	t.Cleanup(restore)

	// 12 unsorted prices: lowest 10 are 6.61 x3 + 6.62 x7 => sum 66.17 / 10 = 6.617.
	payload := okxPayload(
		"7.10", "6.62", "6.61", "6.62", "6.99", "6.62",
		"6.61", "6.62", "6.62", "6.62", "6.61", "6.62",
		"0", "-1", "invalid", "999999",
	)
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		require.NotEmpty(t, r.Header.Get("User-Agent"))
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(payload)
	}))
	t.Cleanup(srv.Close)

	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	p := New(srv.URL, WithClock(func() time.Time { return now }), WithBackoff(time.Millisecond))

	q, err := p.Quote(t.Context())
	require.NoError(t, err)
	require.Equal(t, "6.617", q.Rate.String())
	require.Equal(t, SourceOKXC2C, q.Source)
	require.Equal(t, 10, q.SampleCount)
	require.Equal(t, 12, q.TotalOrders)
	require.False(t, q.Cached)
	require.Equal(t, []string{"6.61", "6.61", "6.61", "6.62", "6.62", "6.62", "6.62", "6.62", "6.62", "6.62"}, q.SamplePrices)
	require.Equal(t, now.Add(CacheTTL), q.ExpiresAt)
	require.EqualValues(t, 1, hits.Load())

	// Mutating returned SamplePrices must not corrupt provider cache.
	q.SamplePrices[0] = "9.99"

	// Within 10 minutes: cache hit, no upstream call.
	now = now.Add(9*time.Minute + 59*time.Second)
	cached, err := p.Quote(t.Context())
	require.NoError(t, err)
	require.True(t, cached.Cached)
	require.Equal(t, "6.617", cached.Rate.String())
	require.Equal(t, "6.61", cached.SamplePrices[0])
	require.EqualValues(t, 1, hits.Load())

	// At 10 minutes: cache expires and triggers a fresh fetch.
	now = now.Add(time.Second)
	fresh, err := p.Quote(t.Context())
	require.NoError(t, err)
	require.False(t, fresh.Cached)
	require.Equal(t, "6.617", fresh.Rate.String())
	require.EqualValues(t, 2, hits.Load())
}

func TestProviderAveragesAvailableOrdersWhenFewerThan10(t *testing.T) {
	restore := SetAllowPrivateForTest(true)
	t.Cleanup(restore)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(okxPayload("6.80", "6.60", "6.70"))
	}))
	t.Cleanup(srv.Close)

	p := New(srv.URL, WithBackoff(time.Millisecond))
	q, err := p.Quote(t.Context())
	require.NoError(t, err)
	require.Equal(t, "6.7", q.Rate.String())
	require.Equal(t, 3, q.SampleCount)
	require.Equal(t, 3, q.TotalOrders)
	require.Equal(t, []string{"6.6", "6.7", "6.8"}, q.SamplePrices)
}

func TestProviderRefreshBypassesCacheAndKeepsValidCacheOnFailure(t *testing.T) {
	restore := SetAllowPrivateForTest(true)
	t.Cleanup(restore)

	var mode atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		switch mode.Load() {
		case 0:
			_, _ = w.Write(okxPayload("6.60", "6.60"))
		case 1:
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("upstream down"))
		default:
			_, _ = w.Write(okxPayload("6.75", "6.75"))
		}
	}))
	t.Cleanup(srv.Close)

	now := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	p := New(srv.URL, WithClock(func() time.Time { return now }), WithBackoff(time.Millisecond))

	q1, err := p.Quote(t.Context())
	require.NoError(t, err)
	require.Equal(t, "6.6", q1.Rate.String())

	// Failed manual refresh must return ErrUnavailable without clobbering the still-valid cache.
	mode.Store(1)
	_, err = p.Refresh(t.Context())
	require.ErrorIs(t, err, ErrUnavailable)

	stillCached, err := p.Quote(t.Context())
	require.NoError(t, err)
	require.True(t, stillCached.Cached)
	require.Equal(t, "6.6", stillCached.Rate.String())

	// Successful manual refresh updates cache immediately.
	mode.Store(2)
	q2, err := p.Refresh(t.Context())
	require.NoError(t, err)
	require.False(t, q2.Cached)
	require.Equal(t, "6.75", q2.Rate.String())

	afterRefresh, err := p.Quote(t.Context())
	require.NoError(t, err)
	require.True(t, afterRefresh.Cached)
	require.Equal(t, "6.75", afterRefresh.Rate.String())
}

func TestProviderCoalescesConcurrentCacheMisses(t *testing.T) {
	restore := SetAllowPrivateForTest(true)
	t.Cleanup(restore)

	var hits atomic.Int32
	gate := make(chan struct{})
	releaseGate := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(releaseGate)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		<-gate
		_, _ = w.Write(okxPayload("6.65", "6.65"))
	}))
	t.Cleanup(srv.Close)

	var entering atomic.Int32
	p := New(srv.URL, WithBackoff(time.Millisecond))
	p.onMissEnter = func() { entering.Add(1) }
	const callers = 8
	var wg sync.WaitGroup
	errs := make(chan error, callers)
	for range callers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			q, err := p.Quote(t.Context())
			if err != nil {
				errs <- err
				return
			}
			if q.Rate.String() != "6.65" {
				errs <- ErrUnavailable
			}
		}()
	}
	require.Eventually(t, func() bool {
		return hits.Load() == 1 && entering.Load() >= 2
	}, time.Second, 5*time.Millisecond)
	releaseGate()
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	require.EqualValues(t, 1, hits.Load(), "concurrent callers must share one upstream request")
}

func TestProviderAcceptsStringAndNumericZeroCode(t *testing.T) {
	restore := SetAllowPrivateForTest(true)
	t.Cleanup(restore)

	for _, tc := range []struct {
		name string
		body string
	}{
		{name: "live numeric zero", body: `{"code":0,"msg":"","data":{"sell":[{"price":"6.61"},{"price":"6.63"}]}}`},
		{name: "legacy string zero", body: `{"code":"0","msg":"","data":{"sell":[{"price":"6.61"},{"price":"6.63"}]}}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(tc.body))
			}))
			t.Cleanup(srv.Close)
			p := New(srv.URL, WithBackoff(time.Millisecond))
			q, err := p.Quote(t.Context())
			require.NoError(t, err)
			require.Equal(t, "6.62", q.Rate.String())
		})
	}
}

func TestProviderFailsClosedOnBadPayloadsAndRedirects(t *testing.T) {
	restore := SetAllowPrivateForTest(true)
	t.Cleanup(restore)

	for _, tc := range []struct {
		name      string
		handler   http.HandlerFunc
		forbidStr string
	}{
		{
			name: "non-zero okx string code",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"code":"50001","msg":"busy","data":{"sell":[{"price":"6.65"}]}}`))
			},
		},
		{
			name: "non-zero okx numeric code",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"code":50001,"msg":"busy","data":{"sell":[{"price":"6.65"}]}}`))
			},
		},
		{
			name: "null okx code",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"code":null,"msg":"","data":{"sell":[{"price":"6.65"}]}}`))
			},
		},
		{
			name: "boolean okx code",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"code":true,"msg":"","data":{"sell":[{"price":"6.65"}]}}`))
			},
		},
		{
			name: "non-200 error omits raw body",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				w.WriteHeader(http.StatusBadGateway)
				_, _ = w.Write([]byte("mirror-secret-token-should-not-leak"))
			},
			forbidStr: "mirror-secret-token-should-not-leak",
		},
		{
			name: "empty sell list",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write([]byte(`{"code":0,"msg":"","data":{"sell":[]}}`))
			},
		},
		{
			name: "invalid prices and extreme exponents only",
			handler: func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write(okxPayload("0", "-6.5", "abc", "10000", "1e99999999", "1e-99999999", "6.1234567890123456789012345"))
			},
		},
		{
			name: "redirect refused",
			handler: func(w http.ResponseWriter, r *http.Request) {
				http.Redirect(w, r, "https://example.com/other", http.StatusFound)
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(tc.handler)
			t.Cleanup(srv.Close)
			p := New(srv.URL, WithBackoff(time.Millisecond))
			_, err := p.Quote(t.Context())
			require.ErrorIs(t, err, ErrUnavailable)
			if tc.forbidStr != "" {
				require.NotContains(t, err.Error(), tc.forbidStr)
			}
		})
	}
}

func TestValidateURLRejectsPrivateAndInsecureTargets(t *testing.T) {
	require.NoError(t, ValidateURL(DefaultOKXC2CURL))
	require.NoError(t, ValidateURL("https://mirror.example.com/v3/c2c/tradingOrders/books?side=sell"))

	for _, bad := range []string{
		"",
		"not-a-url",
		"http://www.okx.com/v3/c2c/tradingOrders/books",
		"ftp://www.okx.com/v3/c2c/tradingOrders/books",
		"https://127.0.0.1/books",
		"https://localhost/books",
		"https://169.254.169.254/latest/meta-data",
		"https://10.0.0.1/books",
		"https://[::1]/books",
		"https://metadata.google.internal/books",
		"https://2130706433/books",
		"https://127.1/books",
		"https://0xa9fea9fe/books",
		"https://0177.0.0.1/books",
		"https://www.okx.com/books\r\n",
		`https://www.okx.com/\books`,
	} {
		err := ValidateURL(bad)
		require.Error(t, err, "unsafe url %q must be rejected", bad)
	}

	// Ensure private loopback fetch fails closed when test override is off.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write(okxPayload("6.65"))
	}))
	t.Cleanup(srv.Close)
	p := New(srv.URL, WithBackoff(time.Millisecond))
	_, err := p.Quote(t.Context())
	require.ErrorIs(t, err, ErrUnavailable)
	_ = urlvalidator.ErrOutboundTargetNotAllowed
}

func TestProviderBoundedDecimalMonotonicStoreAndURLNormalization(t *testing.T) {
	restore := SetAllowPrivateForTest(true)
	t.Cleanup(restore)

	// Mixed valid and scientific-notation adversarial prices must ignore extreme exponents instantaneously.
	t.Run("ignores extreme exponent alongside valid prices", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(okxPayload("1e99999999", "1e-99999999", "6.61", "6.63"))
		}))
		t.Cleanup(srv.Close)
		p := New(srv.URL, WithBackoff(time.Millisecond))
		q, err := p.Quote(t.Context())
		require.NoError(t, err)
		require.Equal(t, "6.62", q.Rate.String())
		require.Equal(t, 2, q.SampleCount)
	})

	// Monotonic store must not let an older observation overwrite a newer cached quote.
	t.Run("store ignores older observation", func(t *testing.T) {
		p := New(DefaultOKXC2CURL)
		t1 := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
		t2 := t1.Add(time.Minute)
		p.store(Quote{Rate: mustTestDecimal(t, "6.70"), At: t2, ExpiresAt: t2.Add(CacheTTL)})
		p.store(Quote{Rate: mustTestDecimal(t, "6.50"), At: t1, ExpiresAt: t1.Add(CacheTTL)})
		got, ok := p.cached(t2.Add(time.Second))
		require.True(t, ok)
		require.Equal(t, "6.7", got.Rate.String())
	})

	// NormalizeURL trims surrounding Unicode whitespace (NBSP) consistently.
	t.Run("NormalizeURL trims unicode whitespace", func(t *testing.T) {
		got, err := NormalizeURL("\u00a0https://mirror.example.com/books?a=1%202\u00a0")
		require.NoError(t, err)
		require.Equal(t, "https://mirror.example.com/books?a=1%202", got)
	})
}

func mustTestDecimal(t *testing.T, s string) decimal.Decimal {
	t.Helper()
	d, err := decimal.NewFromString(s)
	require.NoError(t, err)
	return d
}
