package usdtrate

import (
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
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
	buy := make([]order, 0, len(prices))
	for _, price := range prices {
		buy = append(buy, order{Price: price})
	}
	raw, err := json.Marshal(map[string]any{
		"code": 0,
		"msg":  "",
		"data": map[string]any{"buy": buy, "sell": []order{}},
	})
	if err != nil {
		panic(err)
	}
	return raw
}

func okxLegacySellPayload(prices ...string) []byte {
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

func TestProviderAveragesTop5TrimmedSellUSDTOrders(t *testing.T) {
	restore := SetAllowPrivateForTest(true)
	t.Cleanup(restore)

	// 10 valid unsorted prices:
	// descending: 7.10, 6.65, 6.65, 6.64, 6.64, 6.64, 6.63, 6.60, 6.50, 6.40
	// top 5: 7.10, 6.65, 6.65, 6.64, 6.64
	// drop 1 highest (7.10) & 1 lowest (6.64) => middle 3: 6.65, 6.65, 6.64 => 19.94 / 3 = 6.6467.
	payload := okxPayload(
		"6.40", "6.64", "7.10", "6.65", "6.50", "6.64",
		"6.65", "6.63", "6.60", "6.64",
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
	require.Equal(t, "6.6467", q.Rate.String())
	require.Equal(t, SourceOKXC2C, q.Source)
	require.Equal(t, 3, q.SampleCount)
	require.Equal(t, 10, q.TotalOrders)
	require.False(t, q.Cached)
	require.Equal(t, []string{"6.65", "6.65", "6.64"}, q.SamplePrices)
	require.Equal(t, now.Add(CacheTTL), q.ExpiresAt)
	require.EqualValues(t, 1, hits.Load())

	// Mutating returned SamplePrices must not corrupt provider cache.
	q.SamplePrices[0] = "9.99"

	// Within 10 minutes: cache hit, no upstream call.
	now = now.Add(9*time.Minute + 59*time.Second)
	cached, err := p.Quote(t.Context())
	require.NoError(t, err)
	require.True(t, cached.Cached)
	require.Equal(t, "6.6467", cached.Rate.String())
	require.Equal(t, "6.65", cached.SamplePrices[0])
	require.EqualValues(t, 1, hits.Load())

	// At 10 minutes: cache expires and triggers a fresh fetch.
	now = now.Add(time.Second)
	fresh, err := p.Quote(t.Context())
	require.NoError(t, err)
	require.False(t, fresh.Cached)
	require.Equal(t, "6.6467", fresh.Rate.String())
	require.EqualValues(t, 2, hits.Load())
}

func TestProviderTrimmedMeanEdgeCounts(t *testing.T) {
	restore := SetAllowPrivateForTest(true)
	t.Cleanup(restore)

	for _, tc := range []struct {
		name        string
		prices      []string
		wantRate    string
		wantCount   int
		wantTotal   int
		wantSamples []string
	}{
		{
			name:        "5 orders trims to middle 3",
			prices:      []string{"6.64", "6.65", "6.64", "6.65", "6.64"},
			wantRate:    "6.6433",
			wantCount:   3,
			wantTotal:   5,
			wantSamples: []string{"6.65", "6.64", "6.64"},
		},
		{
			name:        "4 orders trims to middle 2",
			prices:      []string{"6.50", "6.66", "7.00", "6.64"},
			wantRate:    "6.65",
			wantCount:   2,
			wantTotal:   4,
			wantSamples: []string{"6.66", "6.64"},
		},
		{
			name:        "3 orders trims to middle 1",
			prices:      []string{"6.80", "6.60", "6.70"},
			wantRate:    "6.7",
			wantCount:   1,
			wantTotal:   3,
			wantSamples: []string{"6.7"},
		},
		{
			name:        "2 orders keeps both untrimmed",
			prices:      []string{"6.70", "6.72"},
			wantRate:    "6.71",
			wantCount:   2,
			wantTotal:   2,
			wantSamples: []string{"6.72", "6.7"},
		},
		{
			name:        "1 order keeps single price",
			prices:      []string{"6.65"},
			wantRate:    "6.65",
			wantCount:   1,
			wantTotal:   1,
			wantSamples: []string{"6.65"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				_, _ = w.Write(okxPayload(tc.prices...))
			}))
			t.Cleanup(srv.Close)

			p := New(srv.URL, WithBackoff(time.Millisecond))
			q, err := p.Quote(t.Context())
			require.NoError(t, err)
			require.Equal(t, tc.wantRate, q.Rate.String())
			require.Equal(t, tc.wantCount, q.SampleCount)
			require.Equal(t, tc.wantTotal, q.TotalOrders)
			require.Equal(t, tc.wantSamples, q.SamplePrices)
		})
	}
}

func TestProviderOKXBuyPrimaryAndLegacySellFallback(t *testing.T) {
	restore := SetAllowPrivateForTest(true)
	t.Cleanup(restore)

	t.Run("prefers data.buy when both data.buy and data.sell exist", func(t *testing.T) {
		body := `{"code":0,"msg":"","data":{"buy":[{"price":"6.65"},{"price":"6.64"},{"price":"6.63"}],"sell":[{"price":"6.99"},{"price":"6.98"},{"price":"6.97"}]}}`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(srv.Close)

		p := New(srv.URL, WithBackoff(time.Millisecond))
		q, err := p.Quote(t.Context())
		require.NoError(t, err)
		require.Equal(t, "6.64", q.Rate.String())
		require.Equal(t, []string{"6.64"}, q.SamplePrices)
	})

	t.Run("falls back to data.sell when custom mock omits data.buy", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(okxLegacySellPayload("6.70", "6.65", "6.60"))
		}))
		t.Cleanup(srv.Close)

		p := New(srv.URL, WithBackoff(time.Millisecond))
		q, err := p.Quote(t.Context())
		require.NoError(t, err)
		require.Equal(t, "6.65", q.Rate.String())
	})

	t.Run("does not cross over to data.sell when data.buy is non-empty but invalid", func(t *testing.T) {
		body := `{"code":0,"msg":"","data":{"buy":[{"price":"0"}],"sell":[{"price":"6.99"}]}}`
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(body))
		}))
		t.Cleanup(srv.Close)

		p := New(srv.URL, WithBackoff(time.Millisecond))
		_, err := p.Quote(t.Context())
		require.ErrorIs(t, err, ErrUnavailable)
	})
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
		{name: "live numeric zero", body: `{"code":0,"msg":"","data":{"buy":[{"price":"6.61"},{"price":"6.63"}]}}`},
		{name: "legacy string zero", body: `{"code":"0","msg":"","data":{"buy":[{"price":"6.61"},{"price":"6.63"}]}}`},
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
	require.Contains(t, DefaultOKXC2CURL, "side=buy")
	require.NoError(t, ValidateURL(DefaultOKXC2CURL))
	require.NoError(t, ValidateURL("https://mirror.example.com/v3/c2c/tradingOrders/books?side=buy"))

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

type binanceTestAd struct {
	price      string
	isTradable *bool
}

func boolValPtr(v bool) *bool { return &v }

func binancePayload(code any, success bool, ads ...binanceTestAd) []byte {
	data := make([]map[string]any, 0, len(ads))
	for _, ad := range ads {
		adv := map[string]any{"price": ad.price}
		if ad.isTradable != nil {
			adv["isTradable"] = *ad.isTradable
		}
		data = append(data, map[string]any{"adv": adv})
	}
	raw, err := json.Marshal(map[string]any{
		"code":    code,
		"success": success,
		"message": "",
		"data":    data,
	})
	if err != nil {
		panic(err)
	}
	return raw
}

func binancePricesPayload(prices ...string) []byte {
	ads := make([]binanceTestAd, 0, len(prices))
	for _, p := range prices {
		ads = append(ads, binanceTestAd{price: p, isTradable: boolValPtr(true)})
	}
	return binancePayload("000000", true, ads...)
}

func TestProviderConstructorsBackwardCompatibility(t *testing.T) {
	pDefault := New("")
	require.Equal(t, DefaultOKXC2CURL, pDefault.Endpoint())
	require.Equal(t, DefaultBinanceC2CURL, pDefault.BinanceEndpoint())

	pDefaultExplicit := New(DefaultOKXC2CURL)
	require.Equal(t, DefaultOKXC2CURL, pDefaultExplicit.Endpoint())
	require.Equal(t, DefaultBinanceC2CURL, pDefaultExplicit.BinanceEndpoint())

	pLegacyUpgrade := New(LegacyDefaultOKXC2CURL)
	require.Equal(t, DefaultOKXC2CURL, pLegacyUpgrade.Endpoint())
	require.Equal(t, DefaultBinanceC2CURL, pLegacyUpgrade.BinanceEndpoint())

	pDualLegacyUpgrade := NewDual(LegacyDefaultOKXC2CURL, "")
	require.Equal(t, DefaultOKXC2CURL, pDualLegacyUpgrade.Endpoint())
	require.Equal(t, DefaultBinanceC2CURL, pDualLegacyUpgrade.BinanceEndpoint())

	pCustomSingle := New("https://okx-mirror.example.com/books")
	require.Equal(t, "https://okx-mirror.example.com/books", pCustomSingle.Endpoint())
	require.Equal(t, "", pCustomSingle.BinanceEndpoint())

	pCustomWithBinance := New("https://okx-mirror.example.com/books", WithBinanceEndpoint("https://binance-mirror.example.com/search"))
	require.Equal(t, "https://okx-mirror.example.com/books", pCustomWithBinance.Endpoint())
	require.Equal(t, "https://binance-mirror.example.com/search", pCustomWithBinance.BinanceEndpoint())

	pDualDefaults := NewDual("", "")
	require.Equal(t, DefaultOKXC2CURL, pDualDefaults.Endpoint())
	require.Equal(t, DefaultBinanceC2CURL, pDualDefaults.BinanceEndpoint())

	pDualCustom := NewDual("https://a.example.com/okx", "https://b.example.com/binance")
	require.Equal(t, "https://a.example.com/okx", pDualCustom.Endpoint())
	require.Equal(t, "https://b.example.com/binance", pDualCustom.BinanceEndpoint())
}

func TestProviderDualBinanceAndOKXAveragesTop5TrimmedEach(t *testing.T) {
	restore := SetAllowPrivateForTest(true)
	t.Cleanup(restore)

	// OKX live-probe sell-USDT order book (unsorted input):
	// valid descending: 6.65, 6.65, 6.64, 6.64, 6.64, 6.63, 6.62 (7 total)
	// top 5: 6.65, 6.65, 6.64, 6.64, 6.64 -> drop 6.65 & 6.64 -> middle 3: 6.65, 6.64, 6.64 => 19.93 / 3 = 6.6433.
	okxBody := okxPayload("6.62", "6.64", "6.65", "6.64", "6.65", "6.64", "6.63", "0", "-1", "1e99999999")
	// Binance live-probe sell-USDT ads (gzip-compressed):
	// lower-priced promoted ad 6.58 at index 0 MUST be sorted below the 6.66 top-5 ads.
	// untradable 6.99 and scientific notation 1e99999999 must be skipped.
	// valid tradable descending: 6.66 x5, 6.65, 6.58 (7 total) -> top 5: 6.66 x5 -> middle 3: 6.66 x3 => 6.66.
	binanceBody := binancePayload("000000", true,
		binanceTestAd{price: "6.58", isTradable: boolValPtr(true)},
		binanceTestAd{price: "6.99", isTradable: boolValPtr(false)},
		binanceTestAd{price: "6.66"}, // omitted isTradable counts as tradable
		binanceTestAd{price: "6.66", isTradable: boolValPtr(true)},
		binanceTestAd{price: "1e99999999", isTradable: boolValPtr(true)},
		binanceTestAd{price: "6.66", isTradable: boolValPtr(true)},
		binanceTestAd{price: "6.66", isTradable: boolValPtr(true)},
		binanceTestAd{price: "6.66", isTradable: boolValPtr(true)},
		binanceTestAd{price: "6.65", isTradable: boolValPtr(true)},
	)

	var okxHits, binanceHits atomic.Int32
	okxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		okxHits.Add(1)
		require.Equal(t, http.MethodGet, r.Method)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write(okxBody)
	}))
	t.Cleanup(okxSrv.Close)

	binanceSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		binanceHits.Add(1)
		require.Equal(t, http.MethodPost, r.Method)
		require.Equal(t, "application/json", r.Header.Get("Content-Type"))
		require.Equal(t, "application/json", r.Header.Get("Accept"))
		require.NotEmpty(t, r.Header.Get("User-Agent"))
		reqBody, err := io.ReadAll(r.Body)
		require.NoError(t, err)
		var decodedReq map[string]any
		require.NoError(t, json.Unmarshal(reqBody, &decodedReq))
		require.Equal(t, "CNY", decodedReq["fiat"])
		require.Equal(t, "USDT", decodedReq["asset"])
		require.Equal(t, "SELL", decodedReq["tradeType"])
		require.EqualValues(t, 20, decodedReq["rows"])

		// Return gzip-encoded response to verify automatic decompression via Go Transport.
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Content-Encoding", "gzip")
		gz := gzip.NewWriter(w)
		_, _ = gz.Write(binanceBody)
		_ = gz.Close()
	}))
	t.Cleanup(binanceSrv.Close)

	now := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
	p := NewDual(okxSrv.URL, binanceSrv.URL, WithClock(func() time.Time { return now }), WithBackoff(time.Millisecond))

	q, err := p.Quote(t.Context())
	require.NoError(t, err)
	// Combined = (6.6433 + 6.66) / 2 = 6.65165 -> .Round(4) = 6.6517
	require.Equal(t, "6.6517", q.Rate.String())
	require.Equal(t, SourceOKXC2C, q.Source)
	require.NotNil(t, q.OKXRate)
	require.Equal(t, "6.6433", q.OKXRate.String())
	require.NotNil(t, q.BinanceRate)
	require.Equal(t, "6.66", q.BinanceRate.String())
	require.Equal(t, 3, q.OKXSampleCount)
	require.Equal(t, 3, q.BinanceSampleCount)
	require.Equal(t, 6, q.SampleCount)
	require.Equal(t, 14, q.TotalOrders)
	require.Equal(t, []string{"6.66", "6.66", "6.66", "6.65", "6.64", "6.64"}, q.SamplePrices)
	require.False(t, q.Cached)
	require.EqualValues(t, 1, okxHits.Load())
	require.EqualValues(t, 1, binanceHits.Load())

	// Mutating returned pointer fields must not corrupt cached quote.
	*q.OKXRate = mustTestDecimal(t, "9.99")
	*q.BinanceRate = mustTestDecimal(t, "8.88")
	q.SamplePrices[0] = "9.99"

	cached, err := p.Quote(t.Context())
	require.NoError(t, err)
	require.True(t, cached.Cached)
	require.Equal(t, "6.6433", cached.OKXRate.String())
	require.Equal(t, "6.66", cached.BinanceRate.String())
	require.Equal(t, "6.66", cached.SamplePrices[0])
	require.EqualValues(t, 1, okxHits.Load())
	require.EqualValues(t, 1, binanceHits.Load())
}

func TestProviderDualDegradesGracefullyWhenOneExchangeFails(t *testing.T) {
	restore := SetAllowPrivateForTest(true)
	t.Cleanup(restore)

	t.Run("falls back to OKX top-5 trimmed average when Binance fails", func(t *testing.T) {
		okxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			// 7 prices; top 5 desc: 6.90, 6.80, 6.65, 6.64, 6.63 -> drop 6.90 & 6.63 -> middle 3: 6.80, 6.65, 6.64 => 6.6967
			_, _ = w.Write(okxPayload("6.50", "6.61", "6.64", "6.90", "6.63", "6.65", "6.80"))
		}))
		t.Cleanup(okxSrv.Close)
		binanceSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("binance down"))
		}))
		t.Cleanup(binanceSrv.Close)

		p := NewDual(okxSrv.URL, binanceSrv.URL, WithBackoff(time.Millisecond))
		q, err := p.Quote(t.Context())
		require.NoError(t, err)
		require.Equal(t, "6.6967", q.Rate.String())
		require.NotNil(t, q.OKXRate)
		require.Equal(t, "6.6967", q.OKXRate.String())
		require.Equal(t, 3, q.OKXSampleCount)
		require.Nil(t, q.BinanceRate)
		require.Equal(t, 0, q.BinanceSampleCount)
		require.Equal(t, 3, q.SampleCount)
		require.Equal(t, 7, q.TotalOrders)
	})

	t.Run("falls back to Binance top-5 trimmed average when OKX fails", func(t *testing.T) {
		okxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("okx down"))
		}))
		t.Cleanup(okxSrv.Close)
		binanceSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			// Accept numeric zero code + success=true as well.
			// Lower promoted 6.55 at index 0 is excluded by descending sort; top 5: 6.80, 6.66, 6.65, 6.64, 6.60 -> middle 3: 6.66, 6.65, 6.64 => 6.65.
			_, _ = w.Write(binancePayload(0, true,
				binanceTestAd{price: "6.55", isTradable: boolValPtr(true)},
				binanceTestAd{price: "6.80", isTradable: boolValPtr(true)},
				binanceTestAd{price: "6.64", isTradable: boolValPtr(true)},
				binanceTestAd{price: "6.66", isTradable: boolValPtr(true)},
				binanceTestAd{price: "6.60", isTradable: boolValPtr(true)},
				binanceTestAd{price: "6.65", isTradable: boolValPtr(true)},
			))
		}))
		t.Cleanup(binanceSrv.Close)

		p := NewDual(okxSrv.URL, binanceSrv.URL, WithBackoff(time.Millisecond))
		q, err := p.Quote(t.Context())
		require.NoError(t, err)
		require.Equal(t, "6.65", q.Rate.String())
		require.Nil(t, q.OKXRate)
		require.Equal(t, 0, q.OKXSampleCount)
		require.NotNil(t, q.BinanceRate)
		require.Equal(t, "6.65", q.BinanceRate.String())
		require.Equal(t, 3, q.BinanceSampleCount)
		require.Equal(t, 3, q.SampleCount)
		require.Equal(t, 6, q.TotalOrders)
	})

	t.Run("fails closed when both exchanges fail", func(t *testing.T) {
		okxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte("okx-secret-body"))
		}))
		t.Cleanup(okxSrv.Close)
		binanceSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(binancePayload("000002", false, binanceTestAd{price: "6.60"}))
		}))
		t.Cleanup(binanceSrv.Close)

		p := NewDual(okxSrv.URL, binanceSrv.URL, WithBackoff(time.Millisecond))
		_, err := p.Quote(t.Context())
		require.ErrorIs(t, err, ErrUnavailable)
		require.NotContains(t, err.Error(), "okx-secret-body")
	})
}

func TestProviderBinanceValidationSSRFAndRedirects(t *testing.T) {
	require.NoError(t, ValidateURL(DefaultBinanceC2CURL))
	require.Error(t, ValidateURL("http://p2p.binance.com/bapi/c2c/v2/friendly/c2c/adv/search"))
	require.Error(t, ValidateURL("https://127.0.0.1/bapi/c2c/v2/friendly/c2c/adv/search"))

	t.Run("rejects private loopback Binance target when private override is off", func(t *testing.T) {
		var binanceHits atomic.Int32
		binanceSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			binanceHits.Add(1)
			_, _ = w.Write(binancePricesPayload("6.61", "6.62"))
		}))
		t.Cleanup(binanceSrv.Close)
		okxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(okxPayload("6.61"))
		}))
		t.Cleanup(okxSrv.Close)

		p := NewDual(okxSrv.URL, binanceSrv.URL, WithBackoff(time.Millisecond))
		_, err := p.Quote(t.Context())
		require.ErrorIs(t, err, ErrUnavailable)
		require.Zero(t, binanceHits.Load())
	})

	t.Run("refuses Binance 3xx redirects without following", func(t *testing.T) {
		restore := SetAllowPrivateForTest(true)
		t.Cleanup(restore)

		var targetHits atomic.Int32
		redirectTarget := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			targetHits.Add(1)
			_, _ = w.Write(binancePricesPayload("6.60"))
		}))
		t.Cleanup(redirectTarget.Close)

		var binanceHits atomic.Int32
		binanceSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			binanceHits.Add(1)
			http.Redirect(w, r, redirectTarget.URL, http.StatusFound)
		}))
		t.Cleanup(binanceSrv.Close)

		okxDown := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
		}))
		t.Cleanup(okxDown.Close)

		p := NewDual(okxDown.URL, binanceSrv.URL, WithBackoff(time.Millisecond))
		_, err := p.Quote(t.Context())
		require.ErrorIs(t, err, ErrUnavailable)
		require.EqualValues(t, 1, binanceHits.Load(), "redirect must not be retried")
		require.Zero(t, targetHits.Load(), "redirect target must never be followed")
	})

	t.Run("rejects malformed Binance payloads", func(t *testing.T) {
		restore := SetAllowPrivateForTest(true)
		t.Cleanup(restore)

		okxDown := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
		}))
		t.Cleanup(okxDown.Close)

		for _, tc := range []struct {
			name string
			body string
		}{
			{name: "success false", body: `{"code":"000000","success":false,"data":[{"adv":{"price":"6.61","isTradable":true}}]}`},
			{name: "non-zero code", body: `{"code":"000002","success":true,"data":[{"adv":{"price":"6.61","isTradable":true}}]}`},
			{name: "null code", body: `{"code":null,"success":true,"data":[{"adv":{"price":"6.61","isTradable":true}}]}`},
			{name: "all untradable", body: `{"code":"000000","success":true,"data":[{"adv":{"price":"6.61","isTradable":false}}]}`},
			{name: "scientific notation only", body: `{"code":"000000","success":true,"data":[{"adv":{"price":"1e99999999","isTradable":true}}]}`},
		} {
			t.Run(tc.name, func(t *testing.T) {
				binanceSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					_, _ = w.Write([]byte(tc.body))
				}))
				t.Cleanup(binanceSrv.Close)
				p := NewDual(okxDown.URL, binanceSrv.URL, WithBackoff(time.Millisecond))
				_, err := p.Quote(t.Context())
				require.ErrorIs(t, err, ErrUnavailable)
			})
		}
	})
}

func TestProviderDualConcurrentRaceSafety(t *testing.T) {
	restore := SetAllowPrivateForTest(true)
	t.Cleanup(restore)

	var okxHits, binanceHits atomic.Int32
	gate := make(chan struct{})
	releaseGate := sync.OnceFunc(func() { close(gate) })
	t.Cleanup(releaseGate)

	okxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		okxHits.Add(1)
		<-gate
		_, _ = w.Write(okxPayload("6.62", "6.62", "6.62", "6.62", "6.62"))
	}))
	t.Cleanup(okxSrv.Close)

	binanceSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		binanceHits.Add(1)
		<-gate
		_, _ = w.Write(binancePricesPayload("6.60", "6.60", "6.60", "6.60", "6.60"))
	}))
	t.Cleanup(binanceSrv.Close)

	var entering atomic.Int32
	p := NewDual(okxSrv.URL, binanceSrv.URL, WithBackoff(time.Millisecond))
	p.onMissEnter = func() { entering.Add(1) }

	const callers = 12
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
			if q.Rate.String() != "6.61" || q.OKXSampleCount != 3 || q.BinanceSampleCount != 3 {
				errs <- ErrUnavailable
			}
		}()
	}
	require.Eventually(t, func() bool {
		return okxHits.Load() == 1 && binanceHits.Load() == 1 && entering.Load() >= 2
	}, 2*time.Second, 5*time.Millisecond)
	releaseGate()
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	require.EqualValues(t, 1, okxHits.Load())
	require.EqualValues(t, 1, binanceHits.Load())
}

func TestProviderDualFastDegradesWhenOnePeerHangs(t *testing.T) {
	restore := SetAllowPrivateForTest(true)
	t.Cleanup(restore)

	t.Run("cancels hanging Binance peer after grace window and degrades to OKX", func(t *testing.T) {
		peerCancelled := make(chan struct{}, 1)
		okxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(okxPayload("6.62", "6.62", "6.62", "6.62", "6.62"))
		}))
		t.Cleanup(okxSrv.Close)

		binanceRelease := make(chan struct{})
		releaseBinance := sync.OnceFunc(func() { close(binanceRelease) })
		binanceSrv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			// Drain POST body so net/http HTTP/1.1 starts backgroundRead and
			// propagates client TCP cancellation to r.Context().
			_, _ = io.Copy(io.Discard, r.Body)
			select {
			case <-r.Context().Done():
				select {
				case peerCancelled <- struct{}{}:
				default:
				}
			case <-binanceRelease:
			}
		}))
		t.Cleanup(func() {
			releaseBinance()
			binanceSrv.Close()
		})

		p := NewDual(okxSrv.URL, binanceSrv.URL,
			WithDualPeerGrace(60*time.Millisecond),
			WithBackoff(time.Millisecond),
		)
		start := time.Now()
		q, err := p.Quote(t.Context())
		elapsed := time.Since(start)
		require.NoError(t, err)
		require.Less(t, elapsed, 2*time.Second, "hanging peer must be cancelled after dualPeerGrace rather than stalling 24s")
		require.Equal(t, "6.62", q.Rate.String())
		require.NotNil(t, q.OKXRate)
		require.Equal(t, 3, q.OKXSampleCount)
		require.Nil(t, q.BinanceRate)
		require.Equal(t, 0, q.BinanceSampleCount)

		select {
		case <-peerCancelled:
		case <-time.After(time.Second):
			t.Fatal("hanging Binance peer request was not cancelled cleanly")
		}
	})

	t.Run("cancels hanging OKX peer after grace window and degrades to Binance", func(t *testing.T) {
		peerCancelled := make(chan struct{}, 1)
		okxRelease := make(chan struct{})
		releaseOKX := sync.OnceFunc(func() { close(okxRelease) })
		okxSrv := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
			select {
			case <-r.Context().Done():
				select {
				case peerCancelled <- struct{}{}:
				default:
				}
			case <-okxRelease:
			}
		}))
		t.Cleanup(func() {
			releaseOKX()
			okxSrv.Close()
		})

		binanceSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(binancePricesPayload("6.60", "6.60", "6.60", "6.60", "6.60"))
		}))
		t.Cleanup(binanceSrv.Close)

		p := NewDual(okxSrv.URL, binanceSrv.URL,
			WithDualPeerGrace(60*time.Millisecond),
			WithBackoff(time.Millisecond),
		)
		start := time.Now()
		q, err := p.Quote(t.Context())
		elapsed := time.Since(start)
		require.NoError(t, err)
		require.Less(t, elapsed, 2*time.Second)
		require.Equal(t, "6.6", q.Rate.String())
		require.Nil(t, q.OKXRate)
		require.Equal(t, 0, q.OKXSampleCount)
		require.NotNil(t, q.BinanceRate)
		require.Equal(t, 3, q.BinanceSampleCount)

		select {
		case <-peerCancelled:
		case <-time.After(time.Second):
			t.Fatal("hanging OKX peer request was not cancelled cleanly")
		}
	})
}

func TestProviderQuoteAtTracksPerExchangeObservationTime(t *testing.T) {
	restore := SetAllowPrivateForTest(true)
	t.Cleanup(restore)

	t.Run("dual quote uses earliest per-exchange observation timestamp", func(t *testing.T) {
		t1 := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
		t2 := t1.Add(5 * time.Second)
		var clockMu sync.Mutex
		now := t1
		clock := func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		}
		setClock := func(v time.Time) {
			clockMu.Lock()
			now = v
			clockMu.Unlock()
		}

		okxResponded := make(chan struct{})
		releaseBinance := make(chan struct{})
		releaseOnce := sync.OnceFunc(func() { close(releaseBinance) })
		t.Cleanup(releaseOnce)

		okxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write(okxPayload("6.62", "6.62", "6.62", "6.62", "6.62"))
			if f, ok := w.(http.Flusher); ok {
				f.Flush()
			}
			close(okxResponded)
		}))
		t.Cleanup(okxSrv.Close)

		binanceSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			<-releaseBinance
			_, _ = w.Write(binancePricesPayload("6.60", "6.60", "6.60", "6.60", "6.60"))
		}))
		t.Cleanup(binanceSrv.Close)

		p := NewDual(okxSrv.URL, binanceSrv.URL,
			WithClock(clock),
			WithDualPeerGrace(2*time.Second),
			WithBackoff(time.Millisecond),
		)

		done := make(chan Quote, 1)
		errCh := make(chan error, 1)
		go func() {
			q, err := p.Quote(t.Context())
			if err != nil {
				errCh <- err
				return
			}
			done <- q
		}()

		<-okxResponded
		// Give OKX client goroutine a moment to finish decoding and stamp t1 before advancing clock to t2.
		time.Sleep(30 * time.Millisecond)
		setClock(t2)
		releaseOnce()

		select {
		case err := <-errCh:
			require.NoError(t, err)
		case q := <-done:
			require.Equal(t, "6.61", q.Rate.String())
			require.Equal(t, t1, q.At, "dual quote At must be min(okxAt, binanceAt)")
			require.Equal(t, t1.Add(CacheTTL), q.ExpiresAt)
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for dual quote")
		}
	})

	t.Run("slow degraded Quote cannot overwrite a newer concurrent Refresh", func(t *testing.T) {
		t1 := time.Date(2026, 12, 23, 12, 0, 0, 0, time.UTC)
		t2 := t1.Add(2 * time.Second)
		t3 := t1.Add(4 * time.Second)
		var clockMu sync.Mutex
		now := t1
		clock := func() time.Time {
			clockMu.Lock()
			defer clockMu.Unlock()
			return now
		}
		setClock := func(v time.Time) {
			clockMu.Lock()
			now = v
			clockMu.Unlock()
		}

		var phase atomic.Int32 // 0: slow Quote (OKX=6.60, Binance hangs); 1: fast Refresh (both=6.75)
		okxFirstDone := make(chan struct{})
		okxFirstOnce := sync.OnceFunc(func() { close(okxFirstDone) })

		okxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			if phase.Load() == 0 {
				_, _ = w.Write(okxPayload("6.60", "6.60", "6.60", "6.60", "6.60"))
				if f, ok := w.(http.Flusher); ok {
					f.Flush()
				}
				okxFirstOnce()
				return
			}
			_, _ = w.Write(okxPayload("6.75", "6.75", "6.75", "6.75", "6.75"))
		}))
		t.Cleanup(okxSrv.Close)

		binanceHangRelease := make(chan struct{})
		releaseBinanceHang := sync.OnceFunc(func() { close(binanceHangRelease) })
		binanceSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.Copy(io.Discard, r.Body)
			if phase.Load() == 0 {
				select {
				case <-r.Context().Done():
				case <-binanceHangRelease:
				}
				return
			}
			_, _ = w.Write(binancePricesPayload("6.75", "6.75", "6.75", "6.75", "6.75"))
		}))
		t.Cleanup(func() {
			releaseBinanceHang()
			binanceSrv.Close()
		})

		p := NewDual(okxSrv.URL, binanceSrv.URL,
			WithClock(clock),
			WithDualPeerGrace(250*time.Millisecond),
			WithBackoff(time.Millisecond),
		)

		slowDone := make(chan Quote, 1)
		slowErr := make(chan error, 1)
		go func() {
			q, err := p.Quote(t.Context())
			if err != nil {
				slowErr <- err
				return
			}
			slowDone <- q
		}()

		<-okxFirstDone
		time.Sleep(30 * time.Millisecond)

		// Advance clock to t2 and complete a fresh Refresh with 6.75 while slow Quote is still in peer grace wait.
		phase.Store(1)
		setClock(t2)
		refreshed, err := p.Refresh(t.Context())
		require.NoError(t, err)
		require.Equal(t, "6.75", refreshed.Rate.String())
		require.Equal(t, t2, refreshed.At)

		// Advance clock to t3 before slow Quote finishes peer grace cancellation.
		setClock(t3)
		select {
		case err := <-slowErr:
			require.NoError(t, err)
		case slowQuote := <-slowDone:
			require.Equal(t, "6.6", slowQuote.Rate.String())
			require.Equal(t, t1, slowQuote.At, "degraded quote must carry the exchange observation timestamp t1, not post-grace t3")
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for slow degraded quote")
		}

		// Cache must retain the newer Refresh quote (6.75 @ t2), not the older degraded quote (6.6 @ t1).
		cached, err := p.Quote(t.Context())
		require.NoError(t, err)
		require.True(t, cached.Cached)
		require.Equal(t, "6.75", cached.Rate.String())
		require.Equal(t, t2, cached.At)
	})
}

func TestProviderRejectsOversizedAPICode(t *testing.T) {
	restore := SetAllowPrivateForTest(true)
	t.Cleanup(restore)

	longStrCode := strings.Repeat("X", maxAPICodeLen+16)
	longNumCode := strings.Repeat("9", maxAPICodeLen+16)

	t.Run("rejects oversized string and numeric OKX apiCode without leaking payload", func(t *testing.T) {
		for _, tc := range []struct {
			name   string
			body   string
			forbid string
		}{
			{
				name:   "oversized string code",
				body:   `{"code":"` + longStrCode + `","msg":"","data":{"sell":[{"price":"6.65"}]}}`,
				forbid: longStrCode,
			},
			{
				name:   "oversized numeric code",
				body:   `{"code":` + longNumCode + `,"msg":"","data":{"sell":[{"price":"6.65"}]}}`,
				forbid: longNumCode,
			},
		} {
			t.Run(tc.name, func(t *testing.T) {
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					_, _ = w.Write([]byte(tc.body))
				}))
				t.Cleanup(srv.Close)
				p := New(srv.URL, WithBackoff(time.Millisecond))
				_, err := p.Quote(t.Context())
				require.ErrorIs(t, err, ErrUnavailable)
				require.NotContains(t, err.Error(), tc.forbid)
			})
		}
	})

	t.Run("rejects oversized Binance apiCode without leaking payload and accepts padded valid code", func(t *testing.T) {
		okxDown := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
		}))
		t.Cleanup(okxDown.Close)

		badBinance := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"code":"` + longStrCode + `","success":true,"data":[{"adv":{"price":"6.65","isTradable":true}}]}`))
		}))
		t.Cleanup(badBinance.Close)

		pBad := NewDual(okxDown.URL, badBinance.URL, WithBackoff(time.Millisecond))
		_, err := pBad.Quote(t.Context())
		require.ErrorIs(t, err, ErrUnavailable)
		require.NotContains(t, err.Error(), longStrCode)

		paddedBinance := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			_, _ = w.Write([]byte(`{"code":"   000000   ","success":true,"data":[{"adv":{"price":"6.65","isTradable":true}}]}`))
		}))
		t.Cleanup(paddedBinance.Close)

		pGood := NewDual(okxDown.URL, paddedBinance.URL, WithBackoff(time.Millisecond))
		q, err := pGood.Quote(t.Context())
		require.NoError(t, err)
		require.Equal(t, "6.65", q.Rate.String())
	})
}

func mustTestDecimal(t *testing.T, s string) decimal.Decimal {
	t.Helper()
	d, err := decimal.NewFromString(s)
	require.NoError(t, err)
	return d
}
