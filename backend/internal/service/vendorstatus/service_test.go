//go:build unit

package vendorstatus

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

type memoryVendorStatusCache struct {
	mu     sync.Mutex
	values map[string][]byte
	getErr error
	setErr error
	gets   int
	sets   int
}

func (m *memoryVendorStatusCache) Get(_ context.Context, key string) ([]byte, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.gets++
	if m.getErr != nil {
		return nil, m.getErr
	}
	v, ok := m.values[key]
	if !ok {
		return nil, errors.New("cache miss")
	}
	return append([]byte(nil), v...), nil
}

func (m *memoryVendorStatusCache) Set(_ context.Context, key string, value []byte, _ time.Duration) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sets++
	if m.setErr != nil {
		return m.setErr
	}
	if m.values == nil {
		m.values = make(map[string][]byte)
	}
	m.values[key] = append([]byte(nil), value...)
	return nil
}

func TestVendorStatusDefaultCatalogCoversAll15OfficialSources(t *testing.T) {
	sources := DefaultVendorStatusSources()
	if len(sources) != 15 {
		t.Fatalf("expected 15 official sources, got %d", len(sources))
	}

	wantOrder := []struct {
		id       string
		category VendorStatusCategory
		mode     VendorStatusProbeMode
		url      string
	}{
		{"openai", VendorCategoryOverseas, VendorProbeStatuspageV2, "https://status.openai.com"},
		{"anthropic", VendorCategoryOverseas, VendorProbeStatuspageV2, "https://status.claude.com"},
		{"google_ai_studio", VendorCategoryOverseas, VendorProbeLinkOnly, "https://aistudio.google.com/status"},
		{"google_vertex_ai", VendorCategoryOverseas, VendorProbeGoogleIncidents, "https://status.cloud.google.com"},
		{"google_gemini_app", VendorCategoryOverseas, VendorProbeGoogleIncidents, "https://www.google.com/appsstatus/dashboard/"},
		{"xai", VendorCategoryOverseas, VendorProbeLinkOnly, "https://status.x.ai"},
		{"mistral", VendorCategoryOverseas, VendorProbeStatuspageV2, "https://status.mistral.ai"},
		{"cohere", VendorCategoryOverseas, VendorProbeStatuspageV2, "https://status.cohere.com"},
		{"perplexity", VendorCategoryOverseas, VendorProbeStatuspageV2, "https://status.perplexity.com"},
		{"deepseek", VendorCategoryDomestic, VendorProbeLinkOnly, "https://status.deepseek.com"},
		{"moonshot", VendorCategoryDomestic, VendorProbeStatuspageV2, "https://status.moonshot.cn"},
		{"zhipu", VendorCategoryDomestic, VendorProbeLinkOnly, "https://bigmodel.cn/status"},
		{"aliyun", VendorCategoryDomestic, VendorProbeLinkOnly, "https://status.aliyun.com"},
		{"baidu", VendorCategoryDomestic, VendorProbeLinkOnly, "https://cloud.baidu.com/status.html"},
		{"openrouter", VendorCategoryGateway, VendorProbeLinkOnly, "https://status.openrouter.ai"},
	}

	for i, w := range wantOrder {
		got := sources[i]
		if got.ID != w.id || got.Category != w.category || got.ProbeMode != w.mode || got.URL != w.url {
			t.Errorf("source[%d] = (%s, %s, %s, %s), want (%s, %s, %s, %s)",
				i, got.ID, got.Category, got.ProbeMode, got.URL, w.id, w.category, w.mode, w.url)
		}
		if got.NameZh == "" || got.NameEn == "" || got.DescriptionZh == "" || got.DescriptionEn == "" || len(got.Platforms) == 0 {
			t.Errorf("source %s has missing localized metadata or platforms", got.ID)
		}
	}
}

func TestVendorStatusParseStatuspageV2AndFallback(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/summary-degraded":
			_, _ = w.Write([]byte(`{
				"status": {"indicator": "minor", "description": "Minor Service Outage"},
				"incidents": [
					{"name": "Old resolved", "status": "resolved", "shortlink": "https://status.openai.com/incidents/old", "updated_at": "2026-12-01T12:00:00Z"},
					{"name": "Elevated API errors", "status": "investigating", "shortlink": "https://status.openai.com/incidents/abc123", "updated_at": "2026-12-01T11:30:00Z"}
				]
			}`))
		case "/summary-bad-link":
			_, _ = w.Write([]byte(`{
				"status": {"indicator": "critical", "description": "Major Outage"},
				"incidents": [
					{"name": "API Down", "status": "identified", "shortlink": "javascript:alert(1)", "updated_at": "2026-12-01T11:45:00Z"}
				]
			}`))
		case "/summary-fail":
			w.WriteHeader(http.StatusBadGateway)
		case "/status-ok":
			_, _ = w.Write([]byte(`{"status": {"indicator": "none", "description": "All Systems Operational"}}`))
		case "/status-maint":
			_, _ = w.Write([]byte(`{"status": {"indicator": "maintenance", "description": "Scheduled Maintenance"}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	svc := NewVendorStatusService(nil)
	defer svc.Stop()
	svc.httpClient = srv.Client()
	svc.sources = []VendorStatusSource{
		{
			ID:               "openai",
			URL:              "https://status.openai.com",
			ProbeMode:        VendorProbeStatuspageV2,
			PrimaryProbeURL:  srv.URL + "/summary-degraded",
			FallbackProbeURL: srv.URL + "/status-ok",
		},
		{
			ID:              "anthropic",
			URL:             "https://status.claude.com",
			ProbeMode:       VendorProbeStatuspageV2,
			PrimaryProbeURL: srv.URL + "/summary-bad-link",
		},
		{
			ID:               "mistral",
			URL:              "https://status.mistral.ai",
			ProbeMode:        VendorProbeStatuspageV2,
			PrimaryProbeURL:  srv.URL + "/summary-fail",
			FallbackProbeURL: srv.URL + "/status-ok",
		},
		{
			ID:              "cohere",
			URL:             "https://status.cohere.com",
			ProbeMode:       VendorProbeStatuspageV2,
			PrimaryProbeURL: srv.URL + "/status-maint",
		},
	}

	snap := svc.GetSnapshot(context.Background(), false)
	if snap.ActiveIncidentCount != 2 {
		t.Fatalf("ActiveIncidentCount = %d, want 2", snap.ActiveIncidentCount)
	}
	byID := make(map[string]VendorStatusItem, len(snap.Vendors))
	for _, v := range snap.Vendors {
		byID[v.ID] = v
	}

	if got := byID["openai"]; got.Status != VendorStatusDegraded || got.IncidentTitle != "Elevated API errors" || got.IncidentURL != "https://status.openai.com/incidents/abc123" {
		t.Errorf("unexpected openai item: %+v", got)
	}
	if got := byID["anthropic"]; got.Status != VendorStatusOutage || got.IncidentTitle != "API Down" || got.IncidentURL != "" {
		t.Errorf("expected bad javascript shortlink stripped, got: %+v", got)
	}
	if got := byID["mistral"]; got.Status != VendorStatusOperational {
		t.Errorf("expected mistral fallback to status.json -> operational, got: %+v", got)
	}
	if got := byID["cohere"]; got.Status != VendorStatusMaintenance {
		t.Errorf("expected cohere maintenance, got: %+v", got)
	}
}

func TestVendorStatusParseGoogleIncidentsFiltering(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/gcp":
			_, _ = w.Write([]byte(`[
				{
					"id": "1",
					"external_desc": "Resolved Vertex outage",
					"end": "2026-12-01T10:00:00Z",
					"severity": "high",
					"status_impact": "SERVICE_OUTAGE",
					"affected_products": [{"title": "Vertex AI Prediction"}]
				},
				{
					"id": "2",
					"external_desc": "Cloud SQL disruption",
					"end": "",
					"severity": "high",
					"status_impact": "SERVICE_OUTAGE",
					"affected_products": [{"title": "Cloud SQL"}]
				},
				{
					"id": "3",
					"external_desc": "Vertex AI Gemini latency spike",
					"end": "",
					"modified": "2026-12-01T11:55:00Z",
					"uri": "incidents/vertex-123",
					"severity": "medium",
					"status_impact": "SERVICE_DISRUPTION",
					"affected_products": [{"title": "Vertex AI Online Prediction"}]
				}
			]`))
		case "/workspace":
			_, _ = w.Write([]byte(`[
				{
					"id": "w1",
					"external_desc": "Gmail issue",
					"end": "",
					"severity": "high",
					"status_impact": "SERVICE_OUTAGE",
					"affected_products": [{"title": "Gmail"}]
				}
			]`))
		case "/workspace-outage":
			_, _ = w.Write([]byte(`[
				{
					"id": "w2",
					"external_desc": "Gemini App outage",
					"end": "",
					"modified": "2026-12-01T11:59:00Z",
					"uri": "incidents/gem-999",
					"severity": "high",
					"status_impact": "SERVICE_OUTAGE",
					"affected_products": [{"title": "Gemini"}]
				}
			]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	svc := NewVendorStatusService(nil)
	defer svc.Stop()
	svc.httpClient = srv.Client()
	svc.sources = []VendorStatusSource{
		{
			ID:              "google_vertex_ai",
			URL:             "https://status.cloud.google.com",
			ProbeMode:       VendorProbeGoogleIncidents,
			PrimaryProbeURL: srv.URL + "/gcp",
			ProductKeywords: []string{"vertex", "gemini"},
		},
		{
			ID:              "google_gemini_app",
			URL:             "https://www.google.com/appsstatus/dashboard/",
			ProbeMode:       VendorProbeGoogleIncidents,
			PrimaryProbeURL: srv.URL + "/workspace",
			ProductKeywords: []string{"gemini"},
		},
		{
			ID:              "google_gemini_outage",
			URL:             "https://www.google.com/appsstatus/dashboard/",
			ProbeMode:       VendorProbeGoogleIncidents,
			PrimaryProbeURL: srv.URL + "/workspace-outage",
			ProductKeywords: []string{"gemini"},
		},
	}

	snap := svc.GetSnapshot(context.Background(), false)
	byID := make(map[string]VendorStatusItem, len(snap.Vendors))
	for _, v := range snap.Vendors {
		byID[v.ID] = v
	}

	if got := byID["google_vertex_ai"]; got.Status != VendorStatusDegraded ||
		got.IncidentTitle != "Vertex AI Gemini latency spike" ||
		got.IncidentURL != "https://status.cloud.google.com/incidents/vertex-123" {
		t.Errorf("unexpected vertex item: %+v", got)
	}
	if got := byID["google_gemini_app"]; got.Status != VendorStatusOperational || got.IncidentTitle != "" {
		t.Errorf("unrelated Gmail outage must not affect Gemini App, got: %+v", got)
	}
	if got := byID["google_gemini_outage"]; got.Status != VendorStatusOutage ||
		got.IncidentURL != "https://www.google.com/appsstatus/dashboard/incidents/gem-999" {
		t.Errorf("unexpected gemini outage item: %+v", got)
	}
}

func TestVendorStatusZeroFalsePositiveRetentionAndOversizeBody(t *testing.T) {
	var failMode atomic.Int32 // 0 = ok, 1 = 500 error, 2 = oversized > 512 KiB
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		switch failMode.Load() {
		case 0:
			_, _ = w.Write([]byte(`{"status":{"indicator":"none","description":"Operational"}}`))
		case 1:
			w.WriteHeader(http.StatusInternalServerError)
		case 2:
			_, _ = w.Write([]byte(strings.Repeat("a", vendorStatusMaxBodyBytes+64)))
		}
	}))
	defer srv.Close()

	clock := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	svc := NewVendorStatusService(nil)
	defer svc.Stop()
	svc.httpClient = srv.Client()
	svc.now = func() time.Time { return clock }
	svc.sources = []VendorStatusSource{
		{
			ID:              "openai",
			URL:             "https://status.openai.com",
			ProbeMode:       VendorProbeStatuspageV2,
			PrimaryProbeURL: srv.URL + "/summary.json",
		},
	}

	// Initial valid fetch -> operational
	snap1 := svc.GetSnapshot(context.Background(), false)
	if snap1.Vendors[0].Status != VendorStatusOperational || snap1.Vendors[0].Stale {
		t.Fatalf("expected initial operational, got %+v", snap1.Vendors[0])
	}

	// 5 minutes later, upstream returns 500 -> retain operational (stale=true), NEVER outage/degraded
	clock = clock.Add(5 * time.Minute)
	failMode.Store(1)
	snap2 := svc.GetSnapshot(context.Background(), true)
	if snap2.Vendors[0].Status != VendorStatusOperational || !snap2.Vendors[0].Stale {
		t.Fatalf("expected retained operational with stale=true within 10m, got %+v", snap2.Vendors[0])
	}

	// 11 minutes after last valid observation, oversized body fails -> degrade to unknown (NEVER outage)
	clock = clock.Add(6 * time.Minute)
	failMode.Store(2)
	snap3 := svc.GetSnapshot(context.Background(), true)
	if snap3.Vendors[0].Status != VendorStatusUnknown || snap3.ActiveIncidentCount != 0 {
		t.Fatalf("expected unknown after >10m retention expiry, got %+v", snap3.Vendors[0])
	}
}

func TestVendorStatusColdStartWaitAndForceRefreshCooldown(t *testing.T) {
	var hits atomic.Int32
	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		<-block
		_, _ = w.Write([]byte(`{"status":{"indicator":"none","description":"All good"}}`))
	}))
	defer srv.Close()

	clock := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	svc := NewVendorStatusService(nil)
	defer svc.Stop()
	svc.httpClient = srv.Client()
	svc.coldStartWait = 40 * time.Millisecond
	svc.now = func() time.Time { return clock }
	svc.sources = []VendorStatusSource{
		{
			ID:              "openai",
			URL:             "https://status.openai.com",
			ProbeMode:       VendorProbeStatuspageV2,
			PrimaryProbeURL: srv.URL + "/summary.json",
		},
	}

	// Cold start times out at 40ms and returns fallback catalog immediately.
	snapCold := svc.GetSnapshot(context.Background(), false)
	if !snapCold.Refreshing || len(snapCold.Vendors) != 1 || snapCold.Vendors[0].Status != VendorStatusUnknown {
		t.Fatalf("expected cold-start fallback catalog with refreshing=true, got %+v", snapCold)
	}

	// Unblock upstream so background refresh finishes.
	close(block)
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		snap := svc.GetSnapshot(context.Background(), false)
		if !snap.Refreshing && snap.Vendors[0].Status == VendorStatusOperational {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := svc.GetSnapshot(context.Background(), false); got.Vendors[0].Status != VendorStatusOperational {
		t.Fatalf("background refresh did not populate operational status: %+v", got)
	}
	hitsAfterFirst := hits.Load()

	// Forced refresh within 30s cooldown must NOT trigger new outbound hit.
	clock = clock.Add(10 * time.Second)
	_ = svc.GetSnapshot(context.Background(), true)
	if hits.Load() != hitsAfterFirst {
		t.Fatalf("force refresh within 30s cooldown triggered outbound hit (%d -> %d)", hitsAfterFirst, hits.Load())
	}

	// After 31s cooldown passes, forced refresh triggers a fresh outbound probe.
	clock = clock.Add(25 * time.Second)
	_ = svc.GetSnapshot(context.Background(), true)
	if hits.Load() != hitsAfterFirst+1 {
		t.Fatalf("expected force refresh after 30s cooldown to probe once, hits=%d", hits.Load())
	}
}

func TestVendorStatusSharedCacheAndGracefulDegradation(t *testing.T) {
	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		hits.Add(1)
		_, _ = w.Write([]byte(`{"status":{"indicator":"none","description":"Operational"}}`))
	}))
	defer srv.Close()

	shared := &memoryVendorStatusCache{}
	clock := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)

	svcA := NewVendorStatusService(shared)
	defer svcA.Stop()
	svcA.httpClient = srv.Client()
	svcA.now = func() time.Time { return clock }
	svcA.sources = []VendorStatusSource{
		{ID: "openai", URL: "https://status.openai.com", ProbeMode: VendorProbeStatuspageV2, PrimaryProbeURL: srv.URL + "/summary.json"},
	}

	_ = svcA.GetSnapshot(context.Background(), false)
	if hits.Load() != 1 {
		t.Fatalf("expected 1 probe from svcA, got %d", hits.Load())
	}

	// Second instance reads warm snapshot from shared cache without hitting upstream.
	svcB := NewVendorStatusService(shared)
	defer svcB.Stop()
	svcB.httpClient = srv.Client()
	svcB.now = func() time.Time { return clock.Add(30 * time.Second) }
	svcB.sources = svcA.sources

	snapB := svcB.GetSnapshot(context.Background(), false)
	if snapB.Vendors[0].Status != VendorStatusOperational || hits.Load() != 1 {
		t.Fatalf("expected shared cache hit with 0 extra probes, status=%s hits=%d", snapB.Vendors[0].Status, hits.Load())
	}

	// Broken Redis degrades silently to in-process probing.
	brokenCache := &memoryVendorStatusCache{getErr: errors.New("redis down"), setErr: errors.New("redis down")}
	svcC := NewVendorStatusService(brokenCache)
	defer svcC.Stop()
	svcC.httpClient = srv.Client()
	svcC.now = func() time.Time { return clock }
	svcC.sources = svcA.sources

	snapC := svcC.GetSnapshot(context.Background(), false)
	if snapC.Vendors[0].Status != VendorStatusOperational {
		t.Fatalf("expected silent fallback when Redis fails, got %+v", snapC.Vendors[0])
	}
}

func TestVendorStatusRedirectGuardAndIncidentURLSanitizer(t *testing.T) {
	// HTTPS -> HTTP downgrade must be blocked.
	httpReq := &http.Request{URL: &url.URL{Scheme: "http", Host: "status.openai.com", Path: "/api/v2/summary.json"}}
	if err := vendorStatusRedirectGuard(httpReq, []*http.Request{{}}); err == nil {
		t.Fatal("expected HTTP downgrade redirect to be rejected")
	}

	// Private / loopback redirect must be blocked.
	loopbackReq := &http.Request{URL: &url.URL{Scheme: "https", Host: "127.0.0.1", Path: "/"}}
	if err := vendorStatusRedirectGuard(loopbackReq, []*http.Request{{}}); err == nil {
		t.Fatal("expected loopback redirect to be rejected")
	}

	// Exceeding max redirects must be blocked.
	publicReq := &http.Request{URL: &url.URL{Scheme: "https", Host: "status.openai.com", Path: "/"}}
	if err := vendorStatusRedirectGuard(publicReq, make([]*http.Request, vendorStatusMaxRedirects)); err == nil {
		t.Fatal("expected redirect beyond limit to be rejected")
	}

	// Sanitizer rejects dangerous / non-HTTPS / private / non-canonical IPv4 / protocol-relative incident links.
	for _, bad := range []string{
		"http://status.openai.com/incidents/1",
		"javascript:alert(1)",
		"//evil.com/phish",
		"https://127.0.0.1/incidents/1",
		"https://127.1/incidents/1",
		"https://2130706433/incidents/1",
		"https://0xa9fea9fe/latest/meta-data",
		"https://0177.0.0.1/incidents/1",
		"https://localhost/incidents/1",
		"https://localhost./incidents/1",
		"https://meta.internal/incidents/1",
		"https://printer.local/incidents/1",
		"https://intranet/incidents/1",
		"https://user:pass@status.openai.com/incidents/1",
		"https://status.openai.com/inc\nid",
		"https://status.openai.com\\evil",
	} {
		if got := sanitizeIncidentURL(bad, "https://status.openai.com"); got != "" {
			t.Errorf("sanitizeIncidentURL(%q) = %q, want empty", bad, got)
		}
	}
	if got := sanitizeIncidentURL("https://stspg.io/abc", "https://status.openai.com"); got != "https://stspg.io/abc" {
		t.Errorf("expected valid https shortlink preserved, got %q", got)
	}
}

func TestVendorStatusSWRAndTimeoutFallbackRespect10mRetentionCap(t *testing.T) {
	block := make(chan struct{})
	var phase atomic.Int32 // 0 = outage, 1 = hang
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		if phase.Load() == 1 {
			<-block
		}
		_, _ = w.Write([]byte(`{
			"status": {"indicator": "major", "description": "Major Outage"},
			"incidents": [{"name": "API Down", "status": "investigating", "shortlink": "https://status.openai.com/incidents/1", "updated_at": "2026-12-01T12:00:00Z"}]
		}`))
	}))
	defer srv.Close()
	defer close(block)

	clock := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	svc := NewVendorStatusService(nil)
	defer svc.Stop()
	svc.httpClient = srv.Client()
	svc.coldStartWait = 30 * time.Millisecond
	svc.now = func() time.Time { return clock }
	svc.sources = []VendorStatusSource{
		{ID: "openai", URL: "https://status.openai.com", ProbeMode: VendorProbeStatuspageV2, PrimaryProbeURL: srv.URL + "/summary.json"},
	}

	// t=0: live outage recorded
	snap0 := svc.GetSnapshot(context.Background(), false)
	if snap0.Vendors[0].Status != VendorStatusOutage || snap0.ActiveIncidentCount != 1 {
		t.Fatalf("expected initial outage, got %+v", snap0)
	}

	// Switch upstream to hang so async SWR / cold fallback cannot update immediately.
	phase.Store(1)

	// t=12m: still within staleTTL (15m) but past 10m lastGoodRetention -> MUST degrade to unknown!
	clock = clock.Add(12 * time.Minute)
	snap12 := svc.GetSnapshot(context.Background(), false)
	if snap12.Vendors[0].Status != VendorStatusUnknown || snap12.ActiveIncidentCount != 0 || snap12.Vendors[0].IncidentTitle != "" {
		t.Fatalf("SWR snapshot past 10m retention leaked stale outage: %+v", snap12)
	}

	// t=20m: past staleTTL (15m), cold-start wait times out -> fallback MUST ALSO degrade to unknown!
	clock = clock.Add(8 * time.Minute)
	snap20 := svc.GetSnapshot(context.Background(), false)
	if snap20.Vendors[0].Status != VendorStatusUnknown || snap20.ActiveIncidentCount != 0 {
		t.Fatalf("expired timeout fallback leaked stale outage: %+v", snap20)
	}
}

func TestVendorStatusGoogleWorkspaceMarkdownTitleCleaned(t *testing.T) {
	body := []byte(`[{
		"id": "gem1",
		"external_desc": "**Summary:**\nMitigated intermittent elevated error rates with Gemini 3.1 Pro models on Gemini App.\n**Description:**\nThe issue started at 10:00 UTC.",
		"end": "",
		"modified": "2026-12-01T12:00:00Z",
		"uri": "incidents/gem1",
		"severity": "medium",
		"status_impact": "SERVICE_DISRUPTION",
		"affected_products": [{"title": "Gemini"}]
	}]`)
	src := VendorStatusSource{
		ID:              "google_gemini_app",
		URL:             "https://www.google.com/appsstatus/dashboard/",
		ProbeMode:       VendorProbeGoogleIncidents,
		ProductKeywords: []string{"gemini"},
	}
	got, err := parseGoogleIncidents(src, body, "2026-12-01T12:05:00Z")
	if err != nil {
		t.Fatalf("parseGoogleIncidents error: %v", err)
	}
	wantTitle := "Mitigated intermittent elevated error rates with Gemini 3.1 Pro models on Gemini App."
	if got.IncidentTitle != wantTitle {
		t.Fatalf("IncidentTitle = %q, want %q", got.IncidentTitle, wantTitle)
	}
	if got.IncidentURL != "https://www.google.com/appsstatus/dashboard/incidents/gem1" {
		t.Fatalf("IncidentURL = %q", got.IncidentURL)
	}
}

func TestVendorStatusOperationalOmitsStaleIncidentTitle(t *testing.T) {
	body := []byte(`{
		"status": {"indicator": "none", "description": "All Systems Operational"},
		"incidents": [{"name": "Informational notice", "status": "monitoring", "shortlink": "https://status.openai.com/incidents/1"}]
	}`)
	src := VendorStatusSource{
		ID:        "openai",
		URL:       "https://status.openai.com",
		ProbeMode: VendorProbeStatuspageV2,
	}
	got, err := parseStatuspageV2(src, body, "2026-12-01T12:05:00Z")
	if err != nil {
		t.Fatalf("parseStatuspageV2 error: %v", err)
	}
	if got.Status != VendorStatusOperational || got.IncidentTitle != "" || got.IncidentURL != "" {
		t.Fatalf("expected operational status with empty incident fields, got %+v", got)
	}
}

func TestVendorStatusOlderRedisSnapshotDoesNotOverwriteNewerMemory(t *testing.T) {
	clock := time.Date(2026, 12, 1, 12, 20, 0, 0, time.UTC)
	svc := NewVendorStatusService(nil)
	defer svc.Stop()
	svc.now = func() time.Time { return clock }

	newerTime := clock.Add(-1 * time.Minute)
	olderTime := clock.Add(-10 * time.Minute)

	svc.storeSnapshot(VendorStatusSnapshot{
		UpdatedAt: newerTime.Format(time.RFC3339),
		Vendors: []VendorStatusItem{{
			ID:        "openai",
			ProbeMode: VendorProbeStatuspageV2,
			Status:    VendorStatusOperational,
			CheckedAt: newerTime.Format(time.RFC3339),
		}},
	}, newerTime)

	// Attempt to store an older snapshot (e.g. stale Redis replica)
	svc.storeSnapshot(VendorStatusSnapshot{
		UpdatedAt: olderTime.Format(time.RFC3339),
		Vendors: []VendorStatusItem{{
			ID:        "openai",
			ProbeMode: VendorProbeStatuspageV2,
			Status:    VendorStatusOutage,
			CheckedAt: olderTime.Format(time.RFC3339),
		}},
	}, olderTime)

	snap := svc.GetSnapshot(context.Background(), false)
	if snap.Vendors[0].Status != VendorStatusOperational {
		t.Fatalf("older snapshot regressed newer in-memory state: %+v", snap)
	}
}
