package nativeprice

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func requireDecimal(t *testing.T, raw string) decimal.Decimal {
	t.Helper()
	value, err := decimal.NewFromString(raw)
	require.NoError(t, err)
	return value
}

// tickerServer serves Binance-shaped ticker responses and counts hits.
func tickerServer(t *testing.T, price string, failures int32) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hit := hits.Add(1)
		if hit <= failures {
			http.Error(w, "temporarily unavailable", http.StatusBadGateway)
			return
		}
		got := r.URL.Query().Get("symbol")
		if got == "" {
			http.Error(w, "missing symbol", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"symbol":"` + got + `","price":"` + price + `"}`))
	}))
	t.Cleanup(server.Close)
	return server, &hits
}

func testProvider(t *testing.T, server *httptest.Server, clock func() time.Time) *Provider {
	t.Helper()
	return New(server.URL+"/api/v3/ticker/price",
		WithHTTPClient(server.Client()),
		WithBackoff(time.Millisecond),
		WithClock(clock),
	)
}

func TestQuoteSuccessAndCache(t *testing.T) {
	server, hits := tickerServer(t, "2450.50", 0)
	p := testProvider(t, server, time.Now)

	quote, err := p.Quote(t.Context(), "ethereum")
	require.NoError(t, err)
	require.Equal(t, "2450.5", quote.USD.String())
	require.False(t, quote.At.IsZero())
	require.Contains(t, quote.Source, "ETHUSDT")

	again, err := p.Quote(t.Context(), "ethereum")
	require.NoError(t, err)
	require.Equal(t, quote.USD.String(), again.USD.String())
	require.EqualValues(t, 1, hits.Load(), "a second call inside the 60s window must use the cache")
}

func TestQuoteRetriesBeforeGivingUp(t *testing.T) {
	server, hits := tickerServer(t, "600.25", 2)
	p := testProvider(t, server, time.Now)

	quote, err := p.Quote(t.Context(), "bsc")
	require.NoError(t, err)
	require.Equal(t, "600.25", quote.USD.String())
	require.EqualValues(t, 3, hits.Load(), "two failures must be retried, then succeed")
}

func TestQuoteFailureIsUnavailable(t *testing.T) {
	server, hits := tickerServer(t, "1", 100)
	p := testProvider(t, server, time.Now)

	_, err := p.Quote(t.Context(), "ethereum")
	require.ErrorIs(t, err, ErrUnavailable)
	require.EqualValues(t, maxAttempts, hits.Load())
}

// A quote older than MaxQuoteAge is unusable even when it is the last value we
// saw. The provider must refresh, and a failed refresh must not resurrect it.
func TestStaleQuoteIsNeverServedOnFailure(t *testing.T) {
	now := time.Now()
	server, _ := tickerServer(t, "1", 100)
	p := testProvider(t, server, func() time.Time { return now })
	p.cache["ETHUSDT"] = Quote{USD: requireDecimal(t, "2000"), At: now.Add(-MaxQuoteAge - time.Minute), Source: "stale"}

	_, err := p.Quote(t.Context(), "ethereum")
	require.ErrorIs(t, err, ErrUnavailable)
	p.mu.Lock()
	_, cached := p.cache["ETHUSDT"]
	p.mu.Unlock()
	require.False(t, cached, "an expired quote must be dropped, not kept as a fallback")
}

// A quote that is merely older than CacheTTL still must not be served while
// the refresh is failing: crediting on a price the feed no longer confirms is
// exactly the failure mode this provider exists to prevent.
func TestExpiredCacheIsNotAFallback(t *testing.T) {
	now := time.Now()
	server, _ := tickerServer(t, "1", 100)
	p := testProvider(t, server, func() time.Time { return now })
	p.cache["ETHUSDT"] = Quote{USD: requireDecimal(t, "2000"), At: now.Add(-CacheTTL - time.Second), Source: "old"}

	_, err := p.Quote(t.Context(), "ethereum")
	require.ErrorIs(t, err, ErrUnavailable)
}

func TestQuoteSymbolTemplate(t *testing.T) {
	var path string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path = r.URL.Path
		_, _ = w.Write([]byte(`{"symbol":"BNBUSDT","price":"610"}`))
	}))
	t.Cleanup(server.Close)
	p := New(server.URL+"/ticker/{symbol}", WithHTTPClient(server.Client()), WithBackoff(time.Millisecond))

	quote, err := p.Quote(t.Context(), "bsc")
	require.NoError(t, err)
	require.Equal(t, "610", quote.USD.String())
	require.Equal(t, "/ticker/BNBUSDT", path)
}

func TestQuoteRejectsNonPositivePrice(t *testing.T) {
	server, _ := tickerServer(t, "0", 0)
	p := testProvider(t, server, time.Now)

	_, err := p.Quote(t.Context(), "ethereum")
	require.ErrorIs(t, err, ErrUnavailable)
}

func TestUnsupportedChainHasNoMarket(t *testing.T) {
	p := New("http://127.0.0.1:1", WithBackoff(time.Millisecond))
	_, ok := SymbolForChain("polygon")
	require.False(t, ok)

	_, err := p.Quote(t.Context(), "polygon")
	require.ErrorIs(t, err, ErrUnavailable)
	require.False(t, errors.Is(err, ErrStale))
}

func TestDefaultProviderBlocksSSRFRedirectsAndInvalidTemplateScheme(t *testing.T) {
	server, hits := tickerServer(t, "2500", 0)

	for name, target := range map[string]string{
		"loopback httptest": server.URL + "/api/v3/ticker/price",
		"aws metadata":      "http://169.254.169.254/latest/meta-data",
		"cgnat metadata":    "http://100.100.100.200/ticker/{symbol}",
		"rfc1918":           "https://10.0.0.1/ticker",
		"ipv6 loopback":     "http://[::1]:8080/ticker",
		"decimal ip":        "http://2130706433/ticker",
		"short ip":          "http://127.1/ticker",
		"hex metadata ip":   "http://0xa9fea9fe/ticker",
		"octal ip":          "http://0177.0.0.1/ticker",
		"trailing crlf":     "https://api.binance.com/api/v3/ticker/price\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			p := New(target, WithBackoff(time.Millisecond))
			_, err := p.Quote(t.Context(), "ethereum")
			require.ErrorIs(t, err, ErrUnavailable)
		})
	}
	require.Zero(t, hits.Load(), "blocked SSRF target must never receive HTTP requests")

	t.Run("dns resolving to private ip blocked", func(t *testing.T) {
		ctx := urlvalidator.WithResolver(t.Context(), func(context.Context, string) ([]netip.Addr, error) {
			return []netip.Addr{netip.MustParseAddr("10.20.30.40")}, nil
		})
		p := New("https://rebind.example.test/ticker/{symbol}", WithBackoff(time.Millisecond))
		_, err := p.Quote(ctx, "ethereum")
		require.ErrorIs(t, err, ErrUnavailable)
	})

	t.Run("template with non-http scheme rejected", func(t *testing.T) {
		p := New("file:///etc/{symbol}", WithBackoff(time.Millisecond))
		_, err := p.Quote(t.Context(), "ethereum")
		require.ErrorIs(t, err, ErrUnavailable)
	})

	t.Run("default client does not follow redirects", func(t *testing.T) {
		p := New("https://api.binance.com/api/v3/ticker/price")
		require.NotNil(t, p.client.CheckRedirect)
		err := p.client.CheckRedirect(httptest.NewRequest(http.MethodGet, "https://evil.example.test", nil), nil)
		require.ErrorIs(t, err, http.ErrUseLastResponse)
	})

	t.Run("blocked 302 redirect fails immediately without retries or echoing html", func(t *testing.T) {
		var redirectHits atomic.Int32
		redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			redirectHits.Add(1)
			w.Header().Set("Location", "http://169.254.169.254/latest/meta-data")
			w.WriteHeader(http.StatusFound)
			_, _ = w.Write([]byte("<html>secret-internal-redirect-body</html>"))
		}))
		defer redirector.Close()

		c := redirector.Client()
		c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		p := New(redirector.URL, WithHTTPClient(c), WithBackoff(time.Millisecond))
		_, err := p.Quote(t.Context(), "ethereum")
		require.ErrorIs(t, err, ErrUnavailable)
		require.Equal(t, int32(1), redirectHits.Load(), "blocked redirect must not retry")
		require.NotContains(t, err.Error(), "secret-internal-redirect-body")
	})

	t.Run("transport error does not leak mirror query token", func(t *testing.T) {
		closed := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
		closedURL := closed.URL
		closedClient := closed.Client()
		closed.Close()

		p := New(closedURL+"?api_key=test-mirror-secret-token", WithHTTPClient(closedClient), WithBackoff(time.Millisecond))
		_, err := p.Quote(t.Context(), "ethereum")
		require.ErrorIs(t, err, ErrUnavailable)
		require.NotContains(t, err.Error(), "test-mirror-secret-token")
	})
}

func TestQuoteRejectsMismatchedSymbolAndOutOfBoundsPrice(t *testing.T) {
	t.Run("symbol mismatch rejected", func(t *testing.T) {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = w.Write([]byte(`{"symbol":"ETHUSDT","price":"180.50"}`))
		}))
		defer srv.Close()
		p := testProvider(t, srv, time.Now)
		_, err := p.Quote(t.Context(), "solana")
		require.ErrorIs(t, err, ErrUnavailable)
	})

	t.Run("out of bounds prices rejected", func(t *testing.T) {
		for _, bad := range []string{"0.00001", "5000000"} {
			srv, _ := tickerServer(t, bad, 0)
			p := testProvider(t, srv, time.Now)
			_, err := p.Quote(t.Context(), "solana")
			require.ErrorIs(t, err, ErrUnavailable, "price %s must be rejected", bad)
		}
	})
}

func TestGasSymbolForChainAndQuoteGasSeparation(t *testing.T) {
	t.Run("SymbolForChain stays restricted to native-crediting chains while GasSymbolForChain covers L2 and polygon", func(t *testing.T) {
		for _, chain := range []string{"polygon", "arbitrum", "base", "plasma", "xlayer"} {
			_, ok := SymbolForChain(chain)
			require.False(t, ok, "SymbolForChain(%q) must remain false so native deposit crediting surface does not expand", chain)
		}
		expectedGas := map[string]string{
			"ethereum": "ETHUSDT",
			"arbitrum": "ETHUSDT",
			"base":     "ETHUSDT",
			"bsc":      "BNBUSDT",
			"solana":   "SOLUSDT",
			"polygon":  "POLUSDT",
		}
		for chain, want := range expectedGas {
			got, ok := GasSymbolForChain(chain)
			require.True(t, ok, "GasSymbolForChain(%q) should resolve", chain)
			require.Equal(t, want, got)
		}
		for _, noMarket := range []string{"plasma", "xlayer", "unknown"} {
			_, ok := GasSymbolForChain(noMarket)
			require.False(t, ok, "GasSymbolForChain(%q) must return ok=false", noMarket)
		}
	})

	t.Run("QuoteGas resolves polygon and shares ETHUSDT cache across ethereum arbitrum base", func(t *testing.T) {
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			sym := r.URL.Query().Get("symbol")
			prices := map[string]string{"ETHUSDT": "3100.25", "POLUSDT": "0.42"}
			price, ok := prices[sym]
			if !ok {
				http.Error(w, "unknown symbol", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"symbol":"` + sym + `","price":"` + price + `"}`))
		}))
		defer srv.Close()
		p := testProvider(t, srv, time.Now)

		for _, ch := range []string{"ethereum", "arbitrum", "base"} {
			q, err := p.QuoteGas(t.Context(), ch)
			require.NoError(t, err)
			require.Equal(t, "3100.25", q.USD.String())
		}
		require.EqualValues(t, 1, hits.Load(), "ethereum/arbitrum/base must share one ETHUSDT quote cache entry")

		polQ, err := p.QuoteGas(t.Context(), "polygon")
		require.NoError(t, err)
		require.Equal(t, "0.42", polQ.USD.String())
		require.EqualValues(t, 2, hits.Load())

		// Native deposit Quote still refuses polygon.
		_, err = p.Quote(t.Context(), "polygon")
		require.ErrorIs(t, err, ErrUnavailable)
		require.False(t, errors.Is(err, ErrNoMarketForChain))
	})

	t.Run("QuoteGas returns distinct ErrNoMarketForChain for plasma and xlayer without HTTP requests", func(t *testing.T) {
		srv, hits := tickerServer(t, "1.00", 0)
		p := testProvider(t, srv, time.Now)
		for _, ch := range []string{"plasma", "xlayer"} {
			_, err := p.QuoteGas(t.Context(), ch)
			require.ErrorIs(t, err, ErrNoMarketForChain)
			require.False(t, errors.Is(err, ErrUnavailable), "missing market sentinel must stay distinct from transient ErrUnavailable")
		}
		require.Zero(t, hits.Load())
	})

	t.Run("QuoteGas still returns ErrUnavailable on transient failures for priced chains", func(t *testing.T) {
		srv, _ := tickerServer(t, "1.00", 100)
		p := testProvider(t, srv, time.Now)
		for _, ch := range []string{"ethereum", "bsc", "polygon", "arbitrum", "base"} {
			_, err := p.QuoteGas(t.Context(), ch)
			require.ErrorIs(t, err, ErrUnavailable)
			require.False(t, errors.Is(err, ErrNoMarketForChain))
		}
	})
}
