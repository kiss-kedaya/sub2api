package usdtrate

import (
	"compress/gzip"
	"encoding/json"
	"io"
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

func TestProviderDualBinanceAndOKXAveragesLowest5Each(t *testing.T) {
	restore := SetAllowPrivateForTest(true)
	t.Cleanup(restore)

	// OKX unsorted valid prices: lowest 5 are 6.62, 6.62, 6.63, 6.63, 6.64 => avg 6.628 (total 7 valid).
	okxBody := okxPayload("6.80", "6.64", "6.62", "6.63", "6.70", "6.62", "6.63", "0", "-1", "1e99999999")
	// Binance unsorted ads (gzip-compressed): lowest 5 tradable are 6.60, 6.61, 6.61, 6.62, 6.62 => avg 6.612 (total 6 valid).
	// Untradable 6.10 and scientific notation 1e99999999 must be skipped.
	binanceBody := binancePayload("000000", true,
		binanceTestAd{price: "6.10", isTradable: boolValPtr(false)},
		binanceTestAd{price: "6.75", isTradable: boolValPtr(true)},
		binanceTestAd{price: "6.62"}, // omitted isTradable counts as tradable
		binanceTestAd{price: "6.60", isTradable: boolValPtr(true)},
		binanceTestAd{price: "1e99999999", isTradable: boolValPtr(true)},
		binanceTestAd{price: "6.61", isTradable: boolValPtr(true)},
		binanceTestAd{price: "6.62", isTradable: boolValPtr(true)},
		binanceTestAd{price: "6.61", isTradable: boolValPtr(true)},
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
		require.Equal(t, "BUY", decodedReq["tradeType"])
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
	// Combined = (6.628 + 6.612) / 2 = 6.62
	require.Equal(t, "6.62", q.Rate.String())
	require.Equal(t, SourceOKXC2C, q.Source)
	require.NotNil(t, q.OKXRate)
	require.Equal(t, "6.628", q.OKXRate.String())
	require.NotNil(t, q.BinanceRate)
	require.Equal(t, "6.612", q.BinanceRate.String())
	require.Equal(t, 5, q.OKXSampleCount)
	require.Equal(t, 5, q.BinanceSampleCount)
	require.Equal(t, 10, q.SampleCount)
	require.Equal(t, 13, q.TotalOrders)
	require.Equal(t, []string{"6.6", "6.61", "6.61", "6.62", "6.62", "6.62", "6.62", "6.63", "6.63", "6.64"}, q.SamplePrices)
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
	require.Equal(t, "6.628", cached.OKXRate.String())
	require.Equal(t, "6.612", cached.BinanceRate.String())
	require.Equal(t, "6.6", cached.SamplePrices[0])
	require.EqualValues(t, 1, okxHits.Load())
	require.EqualValues(t, 1, binanceHits.Load())
}

func TestProviderDualDegradesGracefullyWhenOneExchangeFails(t *testing.T) {
	restore := SetAllowPrivateForTest(true)
	t.Cleanup(restore)

	t.Run("falls back to OKX 5-tier average when Binance fails", func(t *testing.T) {
		okxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			// 7 prices; dual mode takes lowest 5: 6.61 x2, 6.62 x3 => 6.616
			_, _ = w.Write(okxPayload("6.90", "6.80", "6.62", "6.61", "6.62", "6.61", "6.62"))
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
		require.Equal(t, "6.616", q.Rate.String())
		require.NotNil(t, q.OKXRate)
		require.Equal(t, "6.616", q.OKXRate.String())
		require.Equal(t, 5, q.OKXSampleCount)
		require.Nil(t, q.BinanceRate)
		require.Equal(t, 0, q.BinanceSampleCount)
		require.Equal(t, 5, q.SampleCount)
		require.Equal(t, 7, q.TotalOrders)
	})

	t.Run("falls back to Binance 5-tier average when OKX fails", func(t *testing.T) {
		okxSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte("okx down"))
		}))
		t.Cleanup(okxSrv.Close)
		binanceSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			// Accept numeric zero code + success=true as well.
			_, _ = w.Write(binancePayload(0, true,
				binanceTestAd{price: "6.80", isTradable: boolValPtr(true)},
				binanceTestAd{price: "6.60", isTradable: boolValPtr(true)},
				binanceTestAd{price: "6.61", isTradable: boolValPtr(true)},
				binanceTestAd{price: "6.61", isTradable: boolValPtr(true)},
				binanceTestAd{price: "6.62", isTradable: boolValPtr(true)},
				binanceTestAd{price: "6.62", isTradable: boolValPtr(true)},
			))
		}))
		t.Cleanup(binanceSrv.Close)

		p := NewDual(okxSrv.URL, binanceSrv.URL, WithBackoff(time.Millisecond))
		q, err := p.Quote(t.Context())
		require.NoError(t, err)
		require.Equal(t, "6.612", q.Rate.String())
		require.Nil(t, q.OKXRate)
		require.Equal(t, 0, q.OKXSampleCount)
		require.NotNil(t, q.BinanceRate)
		require.Equal(t, "6.612", q.BinanceRate.String())
		require.Equal(t, 5, q.BinanceSampleCount)
		require.Equal(t, 5, q.SampleCount)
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
			if q.Rate.String() != "6.61" || q.OKXSampleCount != 5 || q.BinanceSampleCount != 5 {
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

func mustTestDecimal(t *testing.T, s string) decimal.Decimal {
	t.Helper()
	d, err := decimal.NewFromString(s)
	require.NoError(t, err)
	return d
}
