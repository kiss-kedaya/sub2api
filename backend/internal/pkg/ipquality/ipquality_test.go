package ipquality

import (
	"container/list"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func resetForTest() {
	mu.Lock()
	defer mu.Unlock()
	cache = map[string]cacheEntry{}
	cacheLRU = list.New()
	inflight = map[string]*inflightLookup{}
	ttl = 24 * time.Hour
	negativeTTL = 5 * time.Minute
	maxCacheEntries = 65536
}

func TestClassifyDatacenterIPsUsesHostingAndProxy(t *testing.T) {
	resetForTest()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]batchResult{
			{Status: "success", Query: "1.1.1.1", Hosting: true},
			{Status: "success", Query: "2.2.2.2", Proxy: true},
			{Status: "success", Query: "3.3.3.3"},
		})
	}))
	defer server.Close()
	oldURL := lookupURL
	lookupURL = server.URL
	defer func() { lookupURL = oldURL }()

	got := ClassifyDatacenterIPs(context.Background(), []string{"1.1.1.1", "2.2.2.2", "3.3.3.3"})
	if !got["1.1.1.1"] || !got["2.2.2.2"] || got["3.3.3.3"] {
		t.Fatalf("unexpected classification: %#v", got)
	}
}

func TestClassifyDatacenterIPsCacheAndFailOpen(t *testing.T) {
	resetForTest()
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_ = json.NewEncoder(w).Encode([]batchResult{{Status: "success", Query: "4.4.4.4", Hosting: true}})
	}))
	url := server.URL
	oldURL := lookupURL
	lookupURL = url
	defer func() { lookupURL = oldURL; server.Close() }()

	ctx := context.Background()
	got := ClassifyDatacenterIPs(ctx, []string{"4.4.4.4"})
	if !got["4.4.4.4"] || calls != 1 {
		t.Fatalf("first lookup failed: %#v calls=%d", got, calls)
	}
	got = ClassifyDatacenterIPs(ctx, []string{"4.4.4.4"})
	if !got["4.4.4.4"] || calls != 1 {
		t.Fatalf("expected cache hit, calls=%d", calls)
	}
	// Expire cache and point at a dead endpoint: unknown IPs must be allowed.
	mu.Lock()
	cache["4.4.4.4"] = cacheEntry{datacenter: true, expiresAt: time.Now().Add(-time.Hour)}
	mu.Unlock()
	lookupURL = "http://127.0.0.1:1/batch"
	got = ClassifyDatacenterIPs(ctx, []string{"4.4.4.4"})
	if got["4.4.4.4"] {
		t.Fatalf("expected fail-open on failed lookup")
	}
}

func TestLookupGeoReturnsLocationAndCaches(t *testing.T) {
	resetForTest()
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_ = json.NewEncoder(w).Encode([]batchResult{
			{
				Status:     "success",
				Query:      "5.5.5.5",
				Country:    "China",
				RegionName: "Guangdong",
				City:       "Shenzhen",
				ISP:        "China Telecom",
			},
			{Status: "fail", Query: "6.6.6.6"},
		})
	}))
	defer server.Close()
	oldURL := lookupURL
	lookupURL = server.URL
	defer func() { lookupURL = oldURL }()

	got := LookupGeo(context.Background(), []string{"5.5.5.5", "6.6.6.6", "not-an-ip"})
	geo, ok := got["5.5.5.5"]
	if !ok || geo.Country != "China" || geo.Region != "Guangdong" || geo.City != "Shenzhen" || geo.ISP != "China Telecom" {
		t.Fatalf("unexpected geo: %#v", got)
	}
	if _, ok := got["6.6.6.6"]; ok {
		t.Fatalf("failed lookups must be omitted, got %#v", got["6.6.6.6"])
	}
	// A second call for the cached address must not hit ip-api again.
	got = LookupGeo(context.Background(), []string{"5.5.5.5"})
	if got["5.5.5.5"].City != "Shenzhen" || calls != 1 {
		t.Fatalf("expected cache hit, calls=%d got=%#v", calls, got)
	}
}

func TestLookupGeoDegradesOnProviderFailure(t *testing.T) {
	resetForTest()
	oldURL := lookupURL
	lookupURL = "http://127.0.0.1:1/batch"
	defer func() { lookupURL = oldURL }()

	got := LookupGeo(context.Background(), []string{"7.7.7.7"})
	if len(got) != 0 {
		t.Fatalf("expected empty geo on provider failure, got %#v", got)
	}
}

func TestLookupGeoSharesDatacenterCache(t *testing.T) {
	resetForTest()
	calls := 0
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		_ = json.NewEncoder(w).Encode([]batchResult{
			{Status: "success", Query: "8.8.8.8", Hosting: true, Country: "United States", City: "Ashburn"},
		})
	}))
	defer server.Close()
	oldURL := lookupURL
	lookupURL = server.URL
	defer func() { lookupURL = oldURL }()

	datacenter := ClassifyDatacenterIPs(context.Background(), []string{"8.8.8.8"})
	if !datacenter["8.8.8.8"] {
		t.Fatalf("expected hosting classification")
	}
	geo := LookupGeo(context.Background(), []string{"8.8.8.8"})
	if !geo["8.8.8.8"].Hosting || geo["8.8.8.8"].City != "Ashburn" || calls != 1 {
		t.Fatalf("expected shared cache, calls=%d geo=%#v", calls, geo)
	}
}

func TestLookupGeoClampsProviderControlledFields(t *testing.T) {
	resetForTest()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]batchResult{
			{
				Status:     "success",
				Query:      "9.9.9.9",
				Country:    strings.Repeat("地", 500),
				RegionName: "  " + strings.Repeat("r", 200) + "  ",
				City:       "Shenzhen",
				ISP:        strings.Repeat("i", 300),
			},
		})
	}))
	defer server.Close()
	oldURL := lookupURL
	lookupURL = server.URL
	defer func() { lookupURL = oldURL }()

	geo := LookupGeo(context.Background(), []string{"9.9.9.9"})["9.9.9.9"]
	if got := len([]rune(geo.Country)); got != geoFieldMaxRunes {
		t.Fatalf("country runes = %d, want %d", got, geoFieldMaxRunes)
	}
	if got := len([]rune(geo.Region)); got != geoFieldMaxRunes {
		t.Fatalf("region runes = %d, want %d", got, geoFieldMaxRunes)
	}
	if got := len([]rune(geo.ISP)); got != geoFieldMaxRunes {
		t.Fatalf("isp runes = %d, want %d", got, geoFieldMaxRunes)
	}
	if geo.City != "Shenzhen" {
		t.Fatalf("short field must pass through, got %q", geo.City)
	}
}

func TestSingleflightDeduplicatesConcurrentLookups(t *testing.T) {
	resetForTest()
	t.Cleanup(resetForTest)

	var calls atomic.Int32
	started := make(chan struct{}, 1)
	release := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		select {
		case started <- struct{}{}:
		default:
		}
		<-release
		var reqIPs []string
		_ = json.NewDecoder(r.Body).Decode(&reqIPs)
		res := make([]batchResult, 0, len(reqIPs))
		for _, ip := range reqIPs {
			res = append(res, batchResult{
				Status:  "success",
				Query:   ip,
				Hosting: true,
				Country: "United States",
				City:    "Ashburn",
			})
		}
		_ = json.NewEncoder(w).Encode(res)
	}))
	defer server.Close()
	oldURL := lookupURL
	lookupURL = server.URL
	defer func() { lookupURL = oldURL }()

	const concurrency = 24
	var wg sync.WaitGroup
	results := make([]bool, concurrency)
	wg.Add(1)
	go func() {
		defer wg.Done()
		got := ClassifyDatacenterIPs(context.Background(), []string{"10.20.30.40"})
		results[0] = got["10.20.30.40"]
	}()

	// Wait until the leader request is in flight, then unleash concurrent callers.
	<-started
	for i := 1; i < concurrency; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if idx%2 == 0 {
				got := ClassifyDatacenterIPs(context.Background(), []string{"10.20.30.40"})
				results[idx] = got["10.20.30.40"]
			} else {
				geo := LookupGeo(context.Background(), []string{"10.20.30.40"})
				results[idx] = geo["10.20.30.40"].Hosting && geo["10.20.30.40"].City == "Ashburn"
			}
		}(i)
	}
	// Give waiters a moment to queue on the inflight call before releasing the server.
	time.Sleep(30 * time.Millisecond)
	close(release)
	wg.Wait()

	if got := calls.Load(); got != 1 {
		t.Fatalf("expected exactly 1 upstream lookup across %d concurrent callers, got %d", concurrency, got)
	}
	for i, ok := range results {
		if !ok {
			t.Fatalf("caller %d did not receive singleflight result", i)
		}
	}
}

func TestNegativeCacheSuppressesRepeatedUpstreamFailures(t *testing.T) {
	resetForTest()
	t.Cleanup(resetForTest)

	var calls atomic.Int32
	var shouldFail atomic.Bool
	shouldFail.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if shouldFail.Load() {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		_ = json.NewEncoder(w).Encode([]batchResult{
			{Status: "success", Query: "11.11.11.11", Hosting: true, City: "Tokyo"},
		})
	}))
	defer server.Close()
	oldURL := lookupURL
	lookupURL = server.URL
	defer func() { lookupURL = oldURL }()

	mu.Lock()
	negativeTTL = 100 * time.Millisecond
	mu.Unlock()

	// First call hits HTTP 429 -> fail-open + negative-cached.
	got := ClassifyDatacenterIPs(context.Background(), []string{"11.11.11.11"})
	if got["11.11.11.11"] || calls.Load() != 1 {
		t.Fatalf("expected fail-open with 1 call, got=%#v calls=%d", got, calls.Load())
	}
	// Subsequent calls within negativeTTL must hit negative cache (0 upstream calls)
	// and LookupGeo must omit negative-cached entries.
	got = ClassifyDatacenterIPs(context.Background(), []string{"11.11.11.11"})
	if got["11.11.11.11"] || calls.Load() != 1 {
		t.Fatalf("expected negative cache hit, got=%#v calls=%d", got, calls.Load())
	}
	geo := LookupGeo(context.Background(), []string{"11.11.11.11"})
	if len(geo) != 0 || calls.Load() != 1 {
		t.Fatalf("negative-cached IP must be omitted from LookupGeo without upstream call: geo=%#v calls=%d", geo, calls.Load())
	}

	// After negativeTTL expires, recovery succeeds.
	shouldFail.Store(false)
	time.Sleep(120 * time.Millisecond)
	got = ClassifyDatacenterIPs(context.Background(), []string{"11.11.11.11"})
	if !got["11.11.11.11"] || calls.Load() != 2 {
		t.Fatalf("expected recovery after negativeTTL expiry, got=%#v calls=%d", got, calls.Load())
	}
}

func TestCacheBoundedLRUEviction(t *testing.T) {
	resetForTest()
	t.Cleanup(resetForTest)

	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		var reqIPs []string
		_ = json.NewDecoder(r.Body).Decode(&reqIPs)
		res := make([]batchResult, 0, len(reqIPs))
		for _, ip := range reqIPs {
			res = append(res, batchResult{Status: "success", Query: ip, Hosting: true})
		}
		_ = json.NewEncoder(w).Encode(res)
	}))
	defer server.Close()
	oldURL := lookupURL
	lookupURL = server.URL
	defer func() { lookupURL = oldURL }()

	mu.Lock()
	maxCacheEntries = 4
	mu.Unlock()

	ctx := context.Background()
	for i := 1; i <= 4; i++ {
		_ = ClassifyDatacenterIPs(ctx, []string{fmt.Sprintf("203.0.113.%d", i)})
	}
	// Touch 203.0.113.1 so 203.0.113.2 becomes the least-recently-used entry.
	_ = ClassifyDatacenterIPs(ctx, []string{"203.0.113.1"})
	if calls.Load() != 4 {
		t.Fatalf("touch should be a cache hit, got calls=%d", calls.Load())
	}

	// Insert 2 more IPs -> must evict 203.0.113.2 and 203.0.113.3 while retaining 203.0.113.1.
	_ = ClassifyDatacenterIPs(ctx, []string{"203.0.113.5"})
	_ = ClassifyDatacenterIPs(ctx, []string{"203.0.113.6"})

	mu.Lock()
	size := len(cache)
	_, has1 := cache["203.0.113.1"]
	_, has2 := cache["203.0.113.2"]
	_, has3 := cache["203.0.113.3"]
	_, has6 := cache["203.0.113.6"]
	mu.Unlock()

	if size != 4 {
		t.Fatalf("cache size exceeded cap: got %d want 4", size)
	}
	if !has1 || has2 || has3 || !has6 {
		t.Fatalf("unexpected LRU eviction state: has1=%v has2=%v has3=%v has6=%v", has1, has2, has3, has6)
	}
}

func TestCallerDeadlineExpiryDoesNotNegativeCache(t *testing.T) {
	resetForTest()
	t.Cleanup(resetForTest)

	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := calls.Add(1)
		if n == 1 {
			select {
			case <-r.Context().Done():
				return
			case <-time.After(300 * time.Millisecond):
			}
		}
		_ = json.NewEncoder(w).Encode([]batchResult{
			{Status: "success", Query: "198.51.100.42", Hosting: true, City: "Frankfurt"},
		})
	}))
	defer server.Close()
	oldURL := lookupURL
	lookupURL = server.URL
	defer func() { lookupURL = oldURL }()

	shortCtx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	got := ClassifyDatacenterIPs(shortCtx, []string{"198.51.100.42"})
	if got["198.51.100.42"] {
		t.Fatalf("expected timed-out call to return fail-open false")
	}

	// Next live caller must NOT hit a negative cache entry from the previous caller's deadline expiry.
	got = ClassifyDatacenterIPs(context.Background(), []string{"198.51.100.42"})
	if !got["198.51.100.42"] || calls.Load() != 2 {
		t.Fatalf("expected fresh lookup after caller deadline expiry, got=%#v calls=%d", got, calls.Load())
	}
}
