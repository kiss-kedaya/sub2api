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
		got := ClassifyDatacenterIPs(context.Background(), []string{"93.184.216.34"})
		results[0] = got["93.184.216.34"]
	}()

	// Wait until the leader request is in flight, then unleash concurrent callers.
	<-started
	for i := 1; i < concurrency; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			if idx%2 == 0 {
				got := ClassifyDatacenterIPs(context.Background(), []string{"93.184.216.34"})
				results[idx] = got["93.184.216.34"]
			} else {
				geo := LookupGeo(context.Background(), []string{"93.184.216.34"})
				results[idx] = geo["93.184.216.34"].Hosting && geo["93.184.216.34"].City == "Ashburn"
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
		_ = ClassifyDatacenterIPs(ctx, []string{fmt.Sprintf("93.184.216.%d", i)})
	}
	// Touch 93.184.216.1 so 93.184.216.2 becomes the least-recently-used entry.
	_ = ClassifyDatacenterIPs(ctx, []string{"93.184.216.1"})
	if calls.Load() != 4 {
		t.Fatalf("touch should be a cache hit, got calls=%d", calls.Load())
	}

	// Insert 2 more IPs -> must evict 93.184.216.2 and 93.184.216.3 while retaining 93.184.216.1.
	_ = ClassifyDatacenterIPs(ctx, []string{"93.184.216.5"})
	_ = ClassifyDatacenterIPs(ctx, []string{"93.184.216.6"})

	mu.Lock()
	size := len(cache)
	_, has1 := cache["93.184.216.1"]
	_, has2 := cache["93.184.216.2"]
	_, has3 := cache["93.184.216.3"]
	_, has6 := cache["93.184.216.6"]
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
			{Status: "success", Query: "93.184.216.42", Hosting: true, City: "Frankfurt"},
		})
	}))
	defer server.Close()
	oldURL := lookupURL
	lookupURL = server.URL
	defer func() { lookupURL = oldURL }()

	shortCtx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	got := ClassifyDatacenterIPs(shortCtx, []string{"93.184.216.42"})
	if got["93.184.216.42"] {
		t.Fatalf("expected timed-out call to return fail-open false")
	}

	// Next live caller must NOT hit a negative cache entry from the previous caller's deadline expiry.
	got = ClassifyDatacenterIPs(context.Background(), []string{"93.184.216.42"})
	if !got["93.184.216.42"] || calls.Load() != 2 {
		t.Fatalf("expected fresh lookup after caller deadline expiry, got=%#v calls=%d", got, calls.Load())
	}
}

func TestIPNormalizationPreventsSelfPoisoningAndBackfillsCallerKeys(t *testing.T) {
	resetForTest()
	t.Cleanup(resetForTest)

	var calls atomic.Int32
	var gotPayload []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_ = json.NewDecoder(r.Body).Decode(&gotPayload)
		_ = json.NewEncoder(w).Encode([]batchResult{
			// Provider returns canonical forms (and uppercase IPv6 to verify query normalization too).
			{Status: "success", Query: "1.2.3.4", Hosting: true, Country: "US", City: "Ashburn"},
			{Status: "success", Query: "2606:4700:4700::1111", Hosting: true, Country: "DE", City: "Frankfurt"},
			// Unsolicited IP not in requested chunk must be ignored.
			{Status: "success", Query: "9.9.9.9", Hosting: true, Country: "ZZ", City: "Poison"},
		})
	}))
	defer server.Close()
	oldURL := lookupURL
	lookupURL = server.URL
	defer func() { lookupURL = oldURL }()

	rawMapped := "::ffff:1.2.3.4"
	rawV6 := "2606:4700:4700:0000::1111"
	got := ClassifyDatacenterIPs(context.Background(), []string{rawMapped, rawV6})
	if !got[rawMapped] || !got[rawV6] {
		t.Fatalf("expected caller keys backfilled: got=%#v", got)
	}
	if got["9.9.9.9"] {
		t.Fatalf("unsolicited query must not be returned: got=%#v", got)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected 1 upstream call, got %d", calls.Load())
	}
	if len(gotPayload) != 2 || gotPayload[0] != "1.2.3.4" || gotPayload[1] != "2606:4700:4700::1111" {
		t.Fatalf("expected canonical payload sent upstream, got %#v", gotPayload)
	}

	// Canonical lookups must hit cache with 0 extra upstream calls; unsolicited 9.9.9.9 must NOT be cached.
	geo := LookupGeo(context.Background(), []string{"1.2.3.4", "2606:4700:4700::1111"})
	if calls.Load() != 1 || geo["1.2.3.4"].City != "Ashburn" || geo["2606:4700:4700::1111"].City != "Frankfurt" {
		t.Fatalf("expected shared canonical cache hit, calls=%d geo=%#v", calls.Load(), geo)
	}
	mu.Lock()
	_, poisoned := cache["9.9.9.9"]
	mu.Unlock()
	if poisoned {
		t.Fatalf("unsolicited query 9.9.9.9 must not be written into cache")
	}
}

func TestMultiChunkBatchAbortsAndNegativeCachesRemainingOnStatusFailure(t *testing.T) {
	resetForTest()
	t.Cleanup(resetForTest)

	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	defer server.Close()
	oldURL := lookupURL
	lookupURL = server.URL
	defer func() { lookupURL = oldURL }()

	ips := make([]string, 0, 150)
	for i := 1; i <= 150; i++ {
		ips = append(ips, fmt.Sprintf("93.184.217.%d", i))
	}
	got := ClassifyDatacenterIPs(context.Background(), ips)
	if len(got) != 0 {
		t.Fatalf("expected empty fail-open map on 429, got=%#v", got)
	}
	if calls.Load() != 1 {
		t.Fatalf("expected batch to abort after first 429 chunk without sending chunk 2, got calls=%d", calls.Load())
	}

	// Second call for an IP from chunk 2 must hit negative cache without touching upstream.
	_ = ClassifyDatacenterIPs(context.Background(), []string{"93.184.217.145"})
	if calls.Load() != 1 {
		t.Fatalf("expected chunk 2 IP to be negative-cached after batch abort, got calls=%d", calls.Load())
	}
}

func TestLookupResponseBodyIsSizeCapped(t *testing.T) {
	resetForTest()
	t.Cleanup(resetForTest)

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`[{"status":"success","query":"93.184.216.99","hosting":true,"isp":"`))
		_, _ = w.Write([]byte(strings.Repeat("x", (1<<20)+1024)))
		_, _ = w.Write([]byte(`"}]`))
	}))
	defer server.Close()
	oldURL := lookupURL
	lookupURL = server.URL
	defer func() { lookupURL = oldURL }()

	got := ClassifyDatacenterIPs(context.Background(), []string{"93.184.216.99"})
	if got["93.184.216.99"] {
		t.Fatalf("expected oversized >1MiB response to fail decode and fail-open, got=%#v", got)
	}
}

func TestClassifyIPQualityReturnsCountryCodeAndRespectsEnvOverride(t *testing.T) {
	resetForTest()
	t.Cleanup(resetForTest)

	if !strings.Contains(defaultLookupURL, "countryCode") {
		t.Fatalf("defaultLookupURL must request countryCode field: %s", defaultLookupURL)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode([]batchResult{
			{Status: "success", Query: "93.184.216.10", Hosting: true, Country: "United States", CountryCode: "us"},
			{Status: "success", Query: "93.184.216.11", Hosting: true, Country: "China", CountryCode: "CN"},
		})
	}))
	defer server.Close()

	// Exercise SECURITY_IPQUALITY_URL override while lookupURL stays at defaultLookupURL.
	t.Setenv("SECURITY_IPQUALITY_URL", server.URL)

	got := ClassifyIPQuality(context.Background(), []string{"93.184.216.10", "93.184.216.11"})
	if !got["93.184.216.10"].Resolved || !got["93.184.216.10"].Datacenter || got["93.184.216.10"].CountryCode != "US" {
		t.Fatalf("unexpected US quality: %#v", got["93.184.216.10"])
	}
	if !got["93.184.216.11"].Resolved || !got["93.184.216.11"].Datacenter || got["93.184.216.11"].CountryCode != "CN" {
		t.Fatalf("unexpected CN quality: %#v", got["93.184.216.11"])
	}
	geo := LookupGeo(context.Background(), []string{"93.184.216.10"})
	if geo["93.184.216.10"].CountryCode != "US" {
		t.Fatalf("expected LookupGeo to expose normalized CountryCode, got %#v", geo["93.184.216.10"])
	}
}

func TestPrivateLoopbackLinkLocalReservedIPsAreNeverSentOutbound(t *testing.T) {
	resetForTest()
	t.Cleanup(resetForTest)

	var calls atomic.Int32
	var received []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		_ = json.NewDecoder(r.Body).Decode(&received)
		res := make([]batchResult, 0, len(received))
		for _, ip := range received {
			res = append(res, batchResult{Status: "success", Query: ip, Hosting: true, CountryCode: "US"})
		}
		_ = json.NewEncoder(w).Encode(res)
	}))
	defer server.Close()
	oldURL := lookupURL
	lookupURL = server.URL
	defer func() { lookupURL = oldURL }()

	nonPublic := []string{
		"127.0.0.1",
		"10.0.0.1",
		"172.16.0.1",
		"192.168.1.1",
		"169.254.169.254",
		"100.64.0.1",
		"0.0.0.0",
		"224.0.0.1",
		"240.0.0.1",
		"192.0.2.1",
		"198.51.100.1",
		"203.0.113.1",
		"::1",
		"fe80::1",
		"fc00::1",
		"2001:db8::1",
		"::ffff:127.0.0.1",
		"::ffff:10.0.0.5",
	}
	if got := ClassifyDatacenterIPs(context.Background(), nonPublic); len(got) != 0 {
		t.Fatalf("non-public IPs must not be classified: %#v", got)
	}
	if calls.Load() != 0 {
		t.Fatalf("expected 0 outbound calls for non-public IPs, got %d", calls.Load())
	}

	// Mixed list: only the public IP may leave the process.
	mixed := append([]string{"1.1.1.1"}, nonPublic...)
	got := ClassifyDatacenterIPs(context.Background(), mixed)
	if !got["1.1.1.1"] || len(got) != 1 {
		t.Fatalf("expected only 1.1.1.1 classified, got %#v", got)
	}
	if calls.Load() != 1 || len(received) != 1 || received[0] != "1.1.1.1" {
		t.Fatalf("non-public IP leaked in outbound batch: calls=%d received=%#v", calls.Load(), received)
	}
}

func TestRedirectsAreDisabled(t *testing.T) {
	resetForTest()
	t.Cleanup(resetForTest)

	var targetHits atomic.Int32
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		_ = json.NewEncoder(w).Encode([]batchResult{{Status: "success", Query: "1.1.1.1", Hosting: true}})
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer redirector.Close()

	oldURL := lookupURL
	lookupURL = redirector.URL
	defer func() { lookupURL = oldURL }()

	got := ClassifyDatacenterIPs(context.Background(), []string{"1.1.1.1"})
	if got["1.1.1.1"] {
		t.Fatalf("redirected response must not be accepted, got %#v", got)
	}
	if targetHits.Load() != 0 {
		t.Fatalf("redirect target must never be contacted, got %d hits", targetHits.Load())
	}
}
