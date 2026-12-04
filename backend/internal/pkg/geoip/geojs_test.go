package geoip

import (
	"context"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func newTestRedis(t *testing.T) *redis.Client {
	t.Helper()
	mr := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func TestGeoJSResolverCachesByPrefixAndFiltersInvalidIPs(t *testing.T) {
	cache := newTestRedis(t)
	r1 := NewGeoJSResolver(cache, "prefix_a:")
	r2 := NewGeoJSResolver(cache, "prefix_b:")

	var calls atomic.Int32
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			require.Equal(t, "https://get.geojs.io/v1/ip/geo/8.8.8.8.json", r.URL.String())
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"ip":"8.8.8.8","country_code":"us"}`)),
			}, nil
		}),
	}
	r1.SetHTTPClient(client)
	r2.SetHTTPClient(client)

	require.Equal(t, "US", r1.Country(context.Background(), "8.8.8.8"))
	// Second lookup with same prefix hits Redis cache.
	r1Clone := NewGeoJSResolver(cache, "prefix_a:")
	r1Clone.SetHTTPClient(client)
	require.Equal(t, "US", r1Clone.Country(context.Background(), "8.8.8.8"))
	require.Equal(t, int32(1), calls.Load())

	// Different prefix has isolated cache namespace.
	require.Equal(t, "US", r2.Country(context.Background(), "8.8.8.8"))
	require.Equal(t, int32(2), calls.Load())

	// Non-global / private / invalid inputs never call upstream.
	for _, ip := range []string{"", "not-an-ip", "127.0.0.1", "10.0.0.1", "169.254.1.1", "::1"} {
		require.Empty(t, r1.Country(context.Background(), ip))
	}
	require.Equal(t, int32(2), calls.Load())
}

func TestGeoJSResolverRejectsZZAndMismatchedIP(t *testing.T) {
	cache := newTestRedis(t)
	g := NewGeoJSResolver(cache, "test:")

	var calls atomic.Int32
	g.SetHTTPClient(&http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls.Add(1)
			if strings.Contains(r.URL.Path, "1.1.1.1") {
				return &http.Response{
					StatusCode: http.StatusOK,
					Body:       io.NopCloser(strings.NewReader(`{"ip":"1.1.1.1","country_code":"ZZ"}`)),
				}, nil
			}
			return &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(`{"ip":"9.9.9.9","country_code":"US"}`)),
			}, nil
		}),
	})

	require.Empty(t, g.Country(context.Background(), "1.1.1.1"))
	require.Empty(t, g.Country(context.Background(), "1.1.1.1"))
	require.Equal(t, int32(1), calls.Load())

	require.Empty(t, g.Country(context.Background(), "8.8.4.4"))
	require.Empty(t, g.Country(context.Background(), "8.8.4.4"))
	require.Equal(t, int32(2), calls.Load())
}

func TestValidCountryCode(t *testing.T) {
	require.True(t, ValidCountryCode("US"))
	require.True(t, ValidCountryCode("CN"))
	require.False(t, ValidCountryCode("ZZ"))
	require.False(t, ValidCountryCode("us"))
	require.False(t, ValidCountryCode("USA"))
	require.False(t, ValidCountryCode("U"))
	require.False(t, ValidCountryCode("12"))
}
