package vendorstatus

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Wei-Shaw/sub2api/internal/util/urlvalidator"
	"golang.org/x/sync/singleflight"
)

// VendorStatusCategory groups official vendor status sources in the UI.
type VendorStatusCategory string

const (
	VendorCategoryOverseas VendorStatusCategory = "overseas"
	VendorCategoryDomestic VendorStatusCategory = "domestic"
	VendorCategoryGateway  VendorStatusCategory = "gateway"
)

// VendorStatusProbeMode describes how the backend obtains a vendor's live status.
type VendorStatusProbeMode string

const (
	VendorProbeStatuspageV2    VendorStatusProbeMode = "statuspage_v2"
	VendorProbeGoogleIncidents VendorStatusProbeMode = "google_incidents"
	VendorProbeLinkOnly        VendorStatusProbeMode = "link_only"
)

// VendorHealthStatus is the normalized status reported for each vendor.
type VendorHealthStatus string

const (
	VendorStatusOperational VendorHealthStatus = "operational"
	VendorStatusDegraded    VendorHealthStatus = "degraded"
	VendorStatusOutage      VendorHealthStatus = "outage"
	VendorStatusMaintenance VendorHealthStatus = "maintenance"
	VendorStatusUnknown     VendorHealthStatus = "unknown"
)

const (
	vendorStatusFreshTTL             = 2 * time.Minute
	vendorStatusStaleTTL             = 15 * time.Minute
	vendorStatusLastGoodRetention    = 10 * time.Minute
	vendorStatusColdStartWait        = 1500 * time.Millisecond
	vendorStatusProbeTimeout         = 6 * time.Second
	vendorStatusRefreshJobTimeout    = 8 * time.Second
	vendorStatusForceRefreshCooldown = 30 * time.Second
	vendorStatusRedisCacheKey        = "vendor_status:snapshot:v1"
	vendorStatusRedisCacheTTL        = 3 * time.Minute
	vendorStatusMaxBodyBytes         = 512 * 1024
	vendorStatusMaxTitleRunes        = 200
	vendorStatusMaxRedirects         = 5
)

// VendorStatusSnapshotCache is an optional shared cache (e.g. Redis) for snapshots.
// Kept as an interface so internal/service obeys depguard (no direct redis import).
type VendorStatusSnapshotCache interface {
	Get(ctx context.Context, key string) ([]byte, error)
	Set(ctx context.Context, key string, value []byte, ttl time.Duration) error
}

// VendorStatusSource describes one official model vendor status source.
type VendorStatusSource struct {
	ID               string
	NameZh           string
	NameEn           string
	Category         VendorStatusCategory
	URL              string
	DescriptionZh    string
	DescriptionEn    string
	Platforms        []string
	ProbeMode        VendorStatusProbeMode
	PrimaryProbeURL  string
	FallbackProbeURL string
	ProductKeywords  []string
}

// VendorStatusItem is the API representation of one vendor's status.
type VendorStatusItem struct {
	ID                string                `json:"id"`
	NameZh            string                `json:"name_zh"`
	NameEn            string                `json:"name_en"`
	Category          VendorStatusCategory  `json:"category"`
	URL               string                `json:"url"`
	DescriptionZh     string                `json:"description_zh"`
	DescriptionEn     string                `json:"description_en"`
	Platforms         []string              `json:"platforms"`
	ProbeMode         VendorStatusProbeMode `json:"probe_mode"`
	Status            VendorHealthStatus    `json:"status"`
	StatusDescription string                `json:"status_description,omitempty"`
	IncidentTitle     string                `json:"incident_title,omitempty"`
	IncidentURL       string                `json:"incident_url,omitempty"`
	CheckedAt         string                `json:"checked_at,omitempty"`
	Stale             bool                  `json:"stale,omitempty"`
}

// VendorStatusSnapshot is the aggregated response returned by GET /api/v1/vendor-status.
type VendorStatusSnapshot struct {
	UpdatedAt           string             `json:"updated_at"`
	Stale               bool               `json:"stale"`
	Refreshing          bool               `json:"refreshing"`
	ActiveIncidentCount int                `json:"active_incident_count"`
	Vendors             []VendorStatusItem `json:"vendors"`
}

type vendorLastGood struct {
	item       VendorStatusItem
	observedAt time.Time
}

type vendorStatusRedisEnvelope struct {
	FetchedAtUnix int64                `json:"fetched_at_unix"`
	Snapshot      VendorStatusSnapshot `json:"snapshot"`
}

// DefaultVendorStatusSources returns the canonical 15 official model vendor status sources.
func DefaultVendorStatusSources() []VendorStatusSource {
	return []VendorStatusSource{
		// Overseas mainstream model vendors
		{
			ID:               "openai",
			NameZh:           "OpenAI (ChatGPT)",
			NameEn:           "OpenAI (ChatGPT)",
			Category:         VendorCategoryOverseas,
			URL:              "https://status.openai.com",
			DescriptionZh:    "涵盖 ChatGPT 网页端、API 接口（Chat Completions / Responses）、Codex 等",
			DescriptionEn:    "Covers ChatGPT web, API (Chat Completions / Responses), Codex, and related services",
			Platforms:        []string{"openai"},
			ProbeMode:        VendorProbeStatuspageV2,
			PrimaryProbeURL:  "https://status.openai.com/api/v2/summary.json",
			FallbackProbeURL: "https://status.openai.com/api/v2/status.json",
		},
		{
			ID:               "anthropic",
			NameZh:           "Anthropic (Claude)",
			NameEn:           "Anthropic (Claude)",
			Category:         VendorCategoryOverseas,
			URL:              "https://status.claude.com",
			DescriptionZh:    "涵盖 claude.ai、Claude API、Claude Code 及控制台状态",
			DescriptionEn:    "Covers claude.ai, Claude API, Claude Code, and Console status",
			Platforms:        []string{"anthropic"},
			ProbeMode:        VendorProbeStatuspageV2,
			PrimaryProbeURL:  "https://status.claude.com/api/v2/summary.json",
			FallbackProbeURL: "https://status.claude.com/api/v2/status.json",
		},
		{
			ID:            "google_ai_studio",
			NameZh:        "Google (AI Studio)",
			NameEn:        "Google (AI Studio)",
			Category:      VendorCategoryOverseas,
			URL:           "https://aistudio.google.com/status",
			DescriptionZh: "开发者常用的 Gemini API 与 AI Studio 服务状态",
			DescriptionEn: "Developer Gemini API and Google AI Studio service status",
			Platforms:     []string{"gemini", "antigravity"},
			ProbeMode:     VendorProbeLinkOnly,
		},
		{
			ID:              "google_vertex_ai",
			NameZh:          "Google (Vertex AI)",
			NameEn:          "Google (Vertex AI)",
			Category:        VendorCategoryOverseas,
			URL:             "https://status.cloud.google.com",
			DescriptionZh:   "企业级 Google Cloud 与 Vertex AI 各区域运行状态",
			DescriptionEn:   "Enterprise Google Cloud and regional Vertex AI service health",
			Platforms:       []string{"gemini", "antigravity"},
			ProbeMode:       VendorProbeGoogleIncidents,
			PrimaryProbeURL: "https://status.cloud.google.com/incidents.json",
			ProductKeywords: []string{"vertex", "gemini"},
		},
		{
			ID:              "google_gemini_app",
			NameZh:          "Google (Gemini 应用)",
			NameEn:          "Google (Gemini App)",
			Category:        VendorCategoryOverseas,
			URL:             "https://www.google.com/appsstatus/dashboard/",
			DescriptionZh:   "面向消费端与 Workspace 的 Gemini 网页/App 状态",
			DescriptionEn:   "Consumer and Google Workspace Gemini web/app service status",
			Platforms:       []string{"gemini", "antigravity"},
			ProbeMode:       VendorProbeGoogleIncidents,
			PrimaryProbeURL: "https://www.google.com/appsstatus/dashboard/incidents.json",
			ProductKeywords: []string{"gemini"},
		},
		{
			ID:            "xai",
			NameZh:        "xAI (Grok)",
			NameEn:        "xAI (Grok)",
			Category:      VendorCategoryOverseas,
			URL:           "https://status.x.ai",
			DescriptionZh: "涵盖 Grok 网页/移动端及 Grok API（全局与美区节点）",
			DescriptionEn: "Covers Grok web/mobile apps and Grok API (global and US nodes)",
			Platforms:     []string{"grok", "xai"},
			ProbeMode:     VendorProbeLinkOnly,
		},
		{
			ID:               "mistral",
			NameZh:           "Mistral AI",
			NameEn:           "Mistral AI",
			Category:         VendorCategoryOverseas,
			URL:              "https://status.mistral.ai",
			DescriptionZh:    "涵盖 Mistral 系列模型推理与 OCR 等 API 状态",
			DescriptionEn:    "Covers Mistral inference, OCR, and platform API status",
			Platforms:        []string{"mistral"},
			ProbeMode:        VendorProbeStatuspageV2,
			PrimaryProbeURL:  "https://status.mistral.ai/api/v2/summary.json",
			FallbackProbeURL: "https://status.mistral.ai/api/v2/status.json",
		},
		{
			ID:               "cohere",
			NameZh:           "Cohere",
			NameEn:           "Cohere",
			Category:         VendorCategoryOverseas,
			URL:              "https://status.cohere.com",
			DescriptionZh:    "涵盖 Command 对话模型、Embed 向量与 Rerank 重排接口",
			DescriptionEn:    "Covers Command chat models, Embed, and Rerank APIs",
			Platforms:        []string{"cohere"},
			ProbeMode:        VendorProbeStatuspageV2,
			PrimaryProbeURL:  "https://status.cohere.com/api/v2/summary.json",
			FallbackProbeURL: "https://status.cohere.com/api/v2/status.json",
		},
		{
			ID:               "perplexity",
			NameZh:           "Perplexity",
			NameEn:           "Perplexity",
			Category:         VendorCategoryOverseas,
			URL:              "https://status.perplexity.com",
			DescriptionZh:    "涵盖网页端、移动端 App 与 Sonar API 状态",
			DescriptionEn:    "Covers web, mobile apps, and Sonar API status",
			Platforms:        []string{"perplexity"},
			ProbeMode:        VendorProbeStatuspageV2,
			PrimaryProbeURL:  "https://status.perplexity.com/api/v2/summary.json",
			FallbackProbeURL: "https://status.perplexity.com/api/v2/status.json",
		},

		// Domestic LLM and cloud platforms
		{
			ID:            "deepseek",
			NameZh:        "DeepSeek (深度求索)",
			NameEn:        "DeepSeek",
			Category:      VendorCategoryDomestic,
			URL:           "https://status.deepseek.com",
			DescriptionZh: "涵盖网页对话服务及各版本 API 接口延迟与故障记录",
			DescriptionEn: "Covers web chat and API latency and incident history",
			Platforms:     []string{"deepseek"},
			ProbeMode:     VendorProbeLinkOnly,
		},
		{
			ID:               "moonshot",
			NameZh:           "月之暗面 (Kimi)",
			NameEn:           "Moonshot AI (Kimi)",
			Category:         VendorCategoryDomestic,
			URL:              "https://status.moonshot.cn",
			DescriptionZh:    "涵盖 Moonshot AI 开放平台 API 实时与历史性能数据",
			DescriptionEn:    "Covers Moonshot AI open platform API real-time and historical performance",
			Platforms:        []string{"kimi", "moonshot"},
			ProbeMode:        VendorProbeStatuspageV2,
			PrimaryProbeURL:  "https://status.moonshot.cn/api/v2/summary.json",
			FallbackProbeURL: "https://status.moonshot.cn/api/v2/status.json",
		},
		{
			ID:            "zhipu",
			NameZh:        "智谱 AI (BigModel)",
			NameEn:        "Zhipu AI (BigModel)",
			Category:      VendorCategoryDomestic,
			URL:           "https://bigmodel.cn/status",
			DescriptionZh: "涵盖 GLM 系列模型开放平台服务运行状态",
			DescriptionEn: "Covers GLM series open platform service health",
			Platforms:     []string{"zhipu", "glm"},
			ProbeMode:     VendorProbeLinkOnly,
		},
		{
			ID:            "aliyun",
			NameZh:        "阿里云 (通义 / 百炼)",
			NameEn:        "Alibaba Cloud (Qwen / Bailian)",
			Category:      VendorCategoryDomestic,
			URL:           "https://status.aliyun.com",
			DescriptionZh: "在「人工智能与机器学习」分类下按地域查看百炼平台状态",
			DescriptionEn: "Check Bailian / Qwen status by region under AI & Machine Learning",
			Platforms:     []string{"qwen", "dashscope"},
			ProbeMode:     VendorProbeLinkOnly,
		},
		{
			ID:            "baidu",
			NameZh:        "百度智能云 (千帆)",
			NameEn:        "Baidu AI Cloud (Qianfan)",
			Category:      VendorCategoryDomestic,
			URL:           "https://cloud.baidu.com/status.html",
			DescriptionZh: "可按产品筛选千帆大模型平台与文心接口健康状态",
			DescriptionEn: "Filter health status for Qianfan LLM platform and ERNIE APIs",
			Platforms:     []string{"qianfan", "baidu"},
			ProbeMode:     VendorProbeLinkOnly,
		},

		// Model routing gateway
		{
			ID:            "openrouter",
			NameZh:        "OpenRouter",
			NameEn:        "OpenRouter",
			Category:      VendorCategoryGateway,
			URL:           "https://status.openrouter.ai",
			DescriptionZh: "如果通过聚合网关调用多厂商模型，可在此排查路由层自身是否异常",
			DescriptionEn: "Check routing layer health when calling multi-vendor models via OpenRouter",
			Platforms:     []string{"openrouter"},
			ProbeMode:     VendorProbeLinkOnly,
		},
	}
}

// VendorStatusService aggregates official status feeds for model vendors with
// SWR caching, singleflight deduplication, zero-false-positive fallback, and safe outbound probing.
type VendorStatusService struct {
	sources              []VendorStatusSource
	httpClient           *http.Client
	sharedCache          VendorStatusSnapshotCache
	freshTTL             time.Duration
	staleTTL             time.Duration
	lastGoodRetention    time.Duration
	coldStartWait        time.Duration
	probeTimeout         time.Duration
	forceRefreshCooldown time.Duration
	redisTTL             time.Duration
	now                  func() time.Time

	lifecycleCtx    context.Context
	lifecycleCancel context.CancelFunc

	mu                 sync.RWMutex
	snapshot           *VendorStatusSnapshot
	fetchedAt          time.Time
	lastForceRefreshAt time.Time
	lastGood           map[string]vendorLastGood

	sf singleflight.Group
}

// NewVendorStatusService creates a VendorStatusService with safe outbound defaults.
func NewVendorStatusService(sharedCache VendorStatusSnapshotCache) *VendorStatusService {
	ctx, cancel := context.WithCancel(context.Background())
	return &VendorStatusService{
		sources:              DefaultVendorStatusSources(),
		httpClient:           newVendorStatusHTTPClient(),
		sharedCache:          sharedCache,
		freshTTL:             vendorStatusFreshTTL,
		staleTTL:             vendorStatusStaleTTL,
		lastGoodRetention:    vendorStatusLastGoodRetention,
		coldStartWait:        vendorStatusColdStartWait,
		probeTimeout:         vendorStatusProbeTimeout,
		forceRefreshCooldown: vendorStatusForceRefreshCooldown,
		redisTTL:             vendorStatusRedisCacheTTL,
		now:                  time.Now,
		lifecycleCtx:         ctx,
		lifecycleCancel:      cancel,
		lastGood:             make(map[string]vendorLastGood),
	}
}

// Stop cancels any in-flight background probe and closes idle outbound connections.
func (s *VendorStatusService) Stop() {
	if s == nil {
		return
	}
	if s.lifecycleCancel != nil {
		s.lifecycleCancel()
	}
	if s.httpClient != nil {
		s.httpClient.CloseIdleConnections()
	}
}

func newVendorStatusHTTPClient() *http.Client {
	policy := urlvalidator.OutboundPolicy{
		AllowPrivate:      false,
		AllowInsecureHTTP: false,
	}
	transport := &http.Transport{
		Proxy:                 nil,
		DialContext:           urlvalidator.NewSafeDialContext(policy),
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          32,
		MaxIdleConnsPerHost:   4,
		IdleConnTimeout:       60 * time.Second,
		TLSHandshakeTimeout:   4 * time.Second,
		ResponseHeaderTimeout: 5 * time.Second,
		TLSClientConfig:       &tls.Config{MinVersion: tls.VersionTLS12},
	}
	return &http.Client{
		Transport:     transport,
		Timeout:       vendorStatusProbeTimeout,
		CheckRedirect: vendorStatusRedirectGuard,
	}
}

func vendorStatusRedirectGuard(req *http.Request, via []*http.Request) error {
	if len(via) >= vendorStatusMaxRedirects {
		return urlvalidator.ErrOutboundTargetNotAllowed
	}
	if req == nil || req.URL == nil {
		return urlvalidator.ErrOutboundTargetNotAllowed
	}
	// Strictly forbid HTTPS -> HTTP downgrade or any non-HTTPS redirect.
	if !strings.EqualFold(req.URL.Scheme, "https") {
		return urlvalidator.ErrOutboundTargetNotAllowed
	}
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(req.URL.Hostname())), ".")
	if urlvalidator.IsNonCanonicalIPv4Host(host) {
		return urlvalidator.ErrOutboundTargetNotAllowed
	}
	return urlvalidator.ValidateOutboundHost(req.Context(), host, false)
}

// GetSnapshot returns the current vendor status snapshot.
// When forceRefresh is true, a live refresh is triggered unless throttled by the 30s cooldown.
func (s *VendorStatusService) GetSnapshot(ctx context.Context, forceRefresh bool) VendorStatusSnapshot {
	if ctx == nil {
		ctx = context.Background()
	}
	now := s.now().UTC()

	if forceRefresh {
		return s.getForcedSnapshot(ctx, now)
	}

	// 1. Check in-memory cache first.
	s.mu.RLock()
	cached := s.snapshot
	fetchedAt := s.fetchedAt
	s.mu.RUnlock()

	if cached != nil {
		age := now.Sub(fetchedAt)
		if age < s.freshTTL {
			snap := enforceRetentionWindow(cloneVendorStatusSnapshot(*cached), fetchedAt, now, s.lastGoodRetention)
			snap.Stale = false
			snap.Refreshing = false
			return snap
		}
		if age < s.staleTTL {
			s.triggerAsyncRefresh()
			snap := enforceRetentionWindow(cloneVendorStatusSnapshot(*cached), fetchedAt, now, s.lastGoodRetention)
			snap.Stale = true
			snap.Refreshing = true
			return snap
		}
	}

	// 2. Try optional shared Redis cache on in-memory miss / expiry.
	if redisSnap, redisFetchedAt, ok := s.loadFromSharedCache(ctx); ok {
		age := now.Sub(redisFetchedAt)
		if age < s.staleTTL && !redisFetchedAt.After(now.Add(time.Minute)) {
			s.storeSnapshot(redisSnap, redisFetchedAt)
			if age < s.freshTTL {
				snap := enforceRetentionWindow(cloneVendorStatusSnapshot(redisSnap), redisFetchedAt, now, s.lastGoodRetention)
				snap.Stale = false
				snap.Refreshing = false
				return snap
			}
			s.triggerAsyncRefresh()
			snap := enforceRetentionWindow(cloneVendorStatusSnapshot(redisSnap), redisFetchedAt, now, s.lastGoodRetention)
			snap.Stale = true
			snap.Refreshing = true
			return snap
		}
	}

	// 3. Cold cache: launch singleflight refresh and wait up to coldStartWait (1.5s).
	ch := s.startRefreshChan()
	wait := s.coldStartWait
	if wait <= 0 {
		wait = vendorStatusColdStartWait
	}
	timer := time.NewTimer(wait)
	defer timer.Stop()

	select {
	case res := <-ch:
		if snap, ok := res.Val.(VendorStatusSnapshot); ok && res.Err == nil {
			return cloneVendorStatusSnapshot(snap)
		}
	case <-timer.C:
	case <-ctx.Done():
	}

	// Return best available snapshot or immediate static catalog while background refresh finishes.
	s.mu.RLock()
	fallback := s.snapshot
	fallbackFetchedAt := s.fetchedAt
	s.mu.RUnlock()
	if fallback != nil {
		snap := enforceRetentionWindow(cloneVendorStatusSnapshot(*fallback), fallbackFetchedAt, now, s.lastGoodRetention)
		snap.Stale = true
		snap.Refreshing = true
		return snap
	}
	return s.catalogFallbackSnapshot(now, true)
}

func (s *VendorStatusService) getForcedSnapshot(ctx context.Context, now time.Time) VendorStatusSnapshot {
	s.mu.Lock()
	cached := s.snapshot
	fetchedAt := s.fetchedAt
	lastForce := s.lastForceRefreshAt
	withinCooldown := (!lastForce.IsZero() && now.Sub(lastForce) < s.forceRefreshCooldown) ||
		(cached != nil && now.Sub(fetchedAt) < s.forceRefreshCooldown)
	if !withinCooldown {
		s.lastForceRefreshAt = now
	}
	s.mu.Unlock()

	if withinCooldown && cached != nil {
		snap := enforceRetentionWindow(cloneVendorStatusSnapshot(*cached), fetchedAt, now, s.lastGoodRetention)
		snap.Stale = now.Sub(fetchedAt) >= s.freshTTL
		snap.Refreshing = false
		return snap
	}

	ch := s.startRefreshChan()
	waitTimeout := s.probeTimeout + 500*time.Millisecond
	if waitTimeout <= 0 {
		waitTimeout = vendorStatusProbeTimeout + 500*time.Millisecond
	}
	timer := time.NewTimer(waitTimeout)
	defer timer.Stop()

	select {
	case res := <-ch:
		if snap, ok := res.Val.(VendorStatusSnapshot); ok && res.Err == nil {
			return cloneVendorStatusSnapshot(snap)
		}
	case <-timer.C:
	case <-ctx.Done():
	}

	s.mu.RLock()
	fallback := s.snapshot
	fallbackFetchedAt := s.fetchedAt
	s.mu.RUnlock()
	if fallback != nil {
		snap := enforceRetentionWindow(cloneVendorStatusSnapshot(*fallback), fallbackFetchedAt, now, s.lastGoodRetention)
		snap.Stale = now.Sub(fallbackFetchedAt) >= s.freshTTL
		snap.Refreshing = true
		return snap
	}
	return s.catalogFallbackSnapshot(now, true)
}

func (s *VendorStatusService) triggerAsyncRefresh() {
	_ = s.startRefreshChan()
}

func (s *VendorStatusService) startRefreshChan() <-chan singleflight.Result {
	return s.sf.DoChan("refresh", func() (any, error) {
		timeout := s.probeTimeout + 2*time.Second
		if timeout < vendorStatusRefreshJobTimeout {
			timeout = vendorStatusRefreshJobTimeout
		}
		refreshCtx, cancel := context.WithTimeout(s.lifecycleCtx, timeout)
		defer cancel()

		snap, fetchedAt := s.refreshAll(refreshCtx)
		s.storeSnapshot(snap, fetchedAt)
		s.saveToSharedCache(refreshCtx, snap, fetchedAt)
		return snap, nil
	})
}

func (s *VendorStatusService) storeSnapshot(snap VendorStatusSnapshot, fetchedAt time.Time) {
	cloned := cloneVendorStatusSnapshot(snap)
	s.mu.Lock()
	if s.snapshot == nil || !fetchedAt.Before(s.fetchedAt) {
		s.snapshot = &cloned
		s.fetchedAt = fetchedAt
	}
	for _, item := range cloned.Vendors {
		if item.ProbeMode == VendorProbeLinkOnly || item.Status == VendorStatusUnknown || item.Stale {
			continue
		}
		observedAt := parseFlexibleRFC3339(item.CheckedAt)
		if observedAt.IsZero() {
			observedAt = fetchedAt
		}
		if prev, exists := s.lastGood[item.ID]; exists && observedAt.Before(prev.observedAt) {
			continue
		}
		s.lastGood[item.ID] = vendorLastGood{
			item:       cloneVendorStatusItem(item),
			observedAt: observedAt,
		}
	}
	s.mu.Unlock()
}

// enforceRetentionWindow enforces the zero-false-positive 10m retention cap on any
// cached, SWR, or timeout-fallback snapshot before returning it to callers.
func enforceRetentionWindow(snap VendorStatusSnapshot, fetchedAt, now time.Time, retention time.Duration) VendorStatusSnapshot {
	if retention <= 0 {
		return snap
	}
	activeIncidents := 0
	for i := range snap.Vendors {
		item := &snap.Vendors[i]
		if item.ProbeMode != VendorProbeLinkOnly && item.Status != VendorStatusUnknown {
			observedAt := parseFlexibleRFC3339(item.CheckedAt)
			if observedAt.IsZero() {
				observedAt = fetchedAt
			}
			if !observedAt.IsZero() && now.Sub(observedAt) > retention {
				item.Status = VendorStatusUnknown
				item.StatusDescription = ""
				item.IncidentTitle = ""
				item.IncidentURL = ""
				item.Stale = false
			}
		}
		if item.Status == VendorStatusDegraded || item.Status == VendorStatusOutage {
			activeIncidents++
		}
	}
	snap.ActiveIncidentCount = activeIncidents
	return snap
}

func (s *VendorStatusService) refreshAll(ctx context.Context) (VendorStatusSnapshot, time.Time) {
	now := s.now().UTC()
	nowRFC3339 := now.Format(time.RFC3339)

	// Snapshot previous valid entries for zero-false-positive fallback.
	s.mu.RLock()
	prevGood := make(map[string]vendorLastGood, len(s.lastGood))
	for k, v := range s.lastGood {
		prevGood[k] = vendorLastGood{
			item:       cloneVendorStatusItem(v.item),
			observedAt: v.observedAt,
		}
	}
	s.mu.RUnlock()

	items := make([]VendorStatusItem, len(s.sources))
	var wg sync.WaitGroup

	for i, src := range s.sources {
		baseItem := baseItemFromSource(src)
		if src.ProbeMode == VendorProbeLinkOnly {
			items[i] = baseItem
			continue
		}
		wg.Add(1)
		go func(idx int, source VendorStatusSource, item VendorStatusItem) {
			defer wg.Done()
			probed, err := s.probeSource(ctx, source, nowRFC3339)
			if err == nil {
				items[idx] = probed
				return
			}
			// Zero-false-positive rule: never mark outage/degraded on fetch failure.
			// Keep last valid state for up to 10m; afterwards degrade to unknown.
			if prev, ok := prevGood[source.ID]; ok && now.Sub(prev.observedAt) <= s.lastGoodRetention {
				retained := cloneVendorStatusItem(prev.item)
				retained.Stale = true
				items[idx] = retained
				return
			}
			item.Status = VendorStatusUnknown
			item.Stale = false
			items[idx] = item
		}(i, src, baseItem)
	}
	wg.Wait()

	activeIncidents := 0
	for _, item := range items {
		if item.Status == VendorStatusDegraded || item.Status == VendorStatusOutage {
			activeIncidents++
		}
	}

	snap := VendorStatusSnapshot{
		UpdatedAt:           nowRFC3339,
		Stale:               false,
		Refreshing:          false,
		ActiveIncidentCount: activeIncidents,
		Vendors:             items,
	}
	return snap, now
}

func (s *VendorStatusService) probeSource(ctx context.Context, src VendorStatusSource, checkedAt string) (VendorStatusItem, error) {
	switch src.ProbeMode {
	case VendorProbeStatuspageV2:
		return s.probeStatuspageV2(ctx, src, checkedAt)
	case VendorProbeGoogleIncidents:
		return s.probeGoogleIncidents(ctx, src, checkedAt)
	default:
		item := baseItemFromSource(src)
		return item, nil
	}
}

func (s *VendorStatusService) probeStatuspageV2(ctx context.Context, src VendorStatusSource, checkedAt string) (VendorStatusItem, error) {
	body, err := s.fetchJSONBody(ctx, src.PrimaryProbeURL)
	if err == nil {
		item, parseErr := parseStatuspageV2(src, body, checkedAt)
		if parseErr == nil {
			return item, nil
		}
		err = parseErr
	}
	if src.FallbackProbeURL != "" {
		fallbackBody, fbErr := s.fetchJSONBody(ctx, src.FallbackProbeURL)
		if fbErr == nil {
			item, parseErr := parseStatuspageV2(src, fallbackBody, checkedAt)
			if parseErr == nil {
				return item, nil
			}
			err = parseErr
		}
	}
	return VendorStatusItem{}, err
}

func (s *VendorStatusService) probeGoogleIncidents(ctx context.Context, src VendorStatusSource, checkedAt string) (VendorStatusItem, error) {
	body, err := s.fetchJSONBody(ctx, src.PrimaryProbeURL)
	if err != nil {
		return VendorStatusItem{}, err
	}
	return parseGoogleIncidents(src, body, checkedAt)
}

func (s *VendorStatusService) fetchJSONBody(ctx context.Context, targetURL string) ([]byte, error) {
	if strings.TrimSpace(targetURL) == "" {
		return nil, errors.New("empty probe url")
	}
	reqCtx, cancel := context.WithTimeout(ctx, s.probeTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "sub2api-vendor-status-probe/1.0")

	resp, err := s.httpClient.Do(req) //nolint:gosec // Probe URLs come strictly from the static vendor catalog and are protected by safe DialContext + HTTPS-only CheckRedirect.
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("unexpected status code %d", resp.StatusCode)
	}

	data, err := io.ReadAll(io.LimitReader(resp.Body, vendorStatusMaxBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if len(data) > vendorStatusMaxBodyBytes {
		return nil, errors.New("vendor status response exceeded 512 KiB limit")
	}
	return data, nil
}

type statuspageV2Response struct {
	Page struct {
		UpdatedAt string `json:"updated_at"`
	} `json:"page"`
	Status struct {
		Indicator   string `json:"indicator"`
		Description string `json:"description"`
	} `json:"status"`
	Incidents []statuspageV2Incident `json:"incidents"`
}

type statuspageV2Incident struct {
	Name      string `json:"name"`
	Status    string `json:"status"`
	Impact    string `json:"impact"`
	Shortlink string `json:"shortlink"`
	UpdatedAt string `json:"updated_at"`
	CreatedAt string `json:"created_at"`
}

func parseStatuspageV2(src VendorStatusSource, body []byte, checkedAt string) (VendorStatusItem, error) {
	var payload statuspageV2Response
	if err := json.Unmarshal(body, &payload); err != nil {
		return VendorStatusItem{}, err
	}

	status, ok := mapStatuspageIndicator(payload.Status.Indicator)
	if !ok {
		return VendorStatusItem{}, fmt.Errorf("unknown statuspage indicator: %q", payload.Status.Indicator)
	}

	item := baseItemFromSource(src)
	item.Status = status
	item.StatusDescription = truncateText(strings.TrimSpace(payload.Status.Description), vendorStatusMaxTitleRunes)
	item.CheckedAt = checkedAt
	item.Stale = false

	if status != VendorStatusOperational {
		if latest, found := pickLatestUnresolvedStatuspageIncident(payload.Incidents); found {
			item.IncidentTitle = truncateText(strings.TrimSpace(latest.Name), vendorStatusMaxTitleRunes)
			item.IncidentURL = sanitizeIncidentURL(latest.Shortlink, src.URL)
		}
	}

	return item, nil
}

func mapStatuspageIndicator(indicator string) (VendorHealthStatus, bool) {
	switch strings.ToLower(strings.TrimSpace(indicator)) {
	case "none":
		return VendorStatusOperational, true
	case "minor":
		return VendorStatusDegraded, true
	case "major", "critical":
		return VendorStatusOutage, true
	case "maintenance":
		return VendorStatusMaintenance, true
	default:
		return VendorStatusUnknown, false
	}
}

func pickLatestUnresolvedStatuspageIncident(incidents []statuspageV2Incident) (statuspageV2Incident, bool) {
	var best statuspageV2Incident
	var bestTime time.Time
	found := false

	for _, inc := range incidents {
		st := strings.ToLower(strings.TrimSpace(inc.Status))
		if st == "resolved" || st == "postmortem" || st == "completed" {
			continue
		}
		if strings.TrimSpace(inc.Name) == "" {
			continue
		}
		ts := parseFlexibleRFC3339(inc.UpdatedAt, inc.CreatedAt)
		if !found || ts.After(bestTime) {
			best = inc
			bestTime = ts
			found = true
		}
	}
	return best, found
}

type googleIncidentEntry struct {
	ID               string `json:"id"`
	ExternalDesc     string `json:"external_desc"`
	Begin            string `json:"begin"`
	End              string `json:"end"`
	Modified         string `json:"modified"`
	URI              string `json:"uri"`
	Severity         string `json:"severity"`
	StatusImpact     string `json:"status_impact"`
	AffectedProducts []struct {
		Title string `json:"title"`
		ID    string `json:"id"`
	} `json:"affected_products"`
	MostRecentUpdate struct {
		Status string `json:"status"`
		Text   string `json:"text"`
		When   string `json:"when"`
	} `json:"most_recent_update"`
}

func parseGoogleIncidents(src VendorStatusSource, body []byte, checkedAt string) (VendorStatusItem, error) {
	var entries []googleIncidentEntry
	if err := json.Unmarshal(body, &entries); err != nil {
		return VendorStatusItem{}, err
	}

	item := baseItemFromSource(src)
	item.Status = VendorStatusOperational
	item.CheckedAt = checkedAt
	item.Stale = false

	worstRank := 0
	var chosen *googleIncidentEntry
	var chosenTime time.Time

	for i := range entries {
		inc := &entries[i]
		// Only ongoing incidents (end == "") count.
		if strings.TrimSpace(inc.End) != "" {
			continue
		}
		if !googleIncidentMatchesKeywords(inc, src.ProductKeywords) {
			continue
		}

		incStatus, rank := mapGoogleIncidentSeverity(inc)
		ts := parseFlexibleRFC3339(inc.Modified, inc.MostRecentUpdate.When, inc.Begin)
		if rank > worstRank || (rank == worstRank && (chosen == nil || ts.After(chosenTime))) {
			worstRank = rank
			chosen = inc
			chosenTime = ts
			item.Status = incStatus
		}
	}

	if chosen != nil {
		title := extractGoogleIncidentTitle(chosen.ExternalDesc)
		if title == "" {
			title = extractGoogleIncidentTitle(chosen.MostRecentUpdate.Text)
		}
		item.IncidentTitle = truncateText(title, vendorStatusMaxTitleRunes)
		item.IncidentURL = sanitizeIncidentURL(chosen.URI, src.URL)
	}

	return item, nil
}

func googleIncidentMatchesKeywords(inc *googleIncidentEntry, keywords []string) bool {
	if len(keywords) == 0 {
		return true
	}
	for _, prod := range inc.AffectedProducts {
		titleLower := strings.ToLower(strings.TrimSpace(prod.Title))
		if titleLower == "" {
			continue
		}
		for _, kw := range keywords {
			if kw != "" && strings.Contains(titleLower, strings.ToLower(kw)) {
				return true
			}
		}
	}
	return false
}

func mapGoogleIncidentSeverity(inc *googleIncidentEntry) (VendorHealthStatus, int) {
	impact := strings.ToUpper(strings.TrimSpace(inc.StatusImpact))
	recentStatus := strings.ToUpper(strings.TrimSpace(inc.MostRecentUpdate.Status))
	severity := strings.ToLower(strings.TrimSpace(inc.Severity))

	if impact == "SERVICE_OUTAGE" || recentStatus == "SERVICE_OUTAGE" || severity == "high" {
		return VendorStatusOutage, 2
	}
	if impact == "SERVICE_DISRUPTION" || recentStatus == "SERVICE_DISRUPTION" || severity == "medium" {
		return VendorStatusDegraded, 1
	}
	return VendorStatusDegraded, 1
}

// sanitizeIncidentURL ensures extracted incident links are valid public https:// URLs
// (supporting relative paths resolved against the vendor's official base URL).
func sanitizeIncidentURL(raw string, baseURL string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.HasPrefix(trimmed, "//") {
		return ""
	}
	for i := 0; i < len(trimmed); i++ {
		b := trimmed[i]
		if b < 0x20 || b == 0x7f || b == '\\' {
			return ""
		}
	}

	parsed, err := url.Parse(trimmed)
	if err != nil {
		return ""
	}
	if !parsed.IsAbs() {
		if parsed.Host != "" {
			return ""
		}
		base, baseErr := url.Parse(baseURL)
		if baseErr != nil || !strings.EqualFold(base.Scheme, "https") {
			return ""
		}
		if !strings.HasSuffix(base.Path, "/") {
			base.Path += "/"
		}
		parsed = base.ResolveReference(parsed)
	}

	if !strings.EqualFold(parsed.Scheme, "https") {
		return ""
	}
	if parsed.User != nil {
		return ""
	}
	if port := parsed.Port(); port != "" {
		num, portErr := strconv.Atoi(port)
		if portErr != nil || num <= 0 || num > 65535 {
			return ""
		}
	}
	host := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(parsed.Hostname())), ".")
	if host == "" || strings.Contains(host, "%") || urlvalidator.IsBlockedHost(host) ||
		strings.HasSuffix(host, ".local") || strings.HasSuffix(host, ".internal") {
		return ""
	}
	if ip, ipErr := netip.ParseAddr(host); ipErr == nil {
		if !urlvalidator.IsPublicResolvedIP(ip) {
			return ""
		}
		return parsed.String()
	}
	if urlvalidator.IsNonCanonicalIPv4Host(host) || !strings.Contains(host, ".") {
		return ""
	}
	return parsed.String()
}

func (s *VendorStatusService) loadFromSharedCache(ctx context.Context) (VendorStatusSnapshot, time.Time, bool) {
	if s.sharedCache == nil {
		return VendorStatusSnapshot{}, time.Time{}, false
	}
	raw, err := s.sharedCache.Get(ctx, vendorStatusRedisCacheKey)
	if err != nil || len(raw) == 0 {
		return VendorStatusSnapshot{}, time.Time{}, false
	}
	var env vendorStatusRedisEnvelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return VendorStatusSnapshot{}, time.Time{}, false
	}
	if env.FetchedAtUnix <= 0 || len(env.Snapshot.Vendors) == 0 {
		return VendorStatusSnapshot{}, time.Time{}, false
	}
	return env.Snapshot, time.Unix(env.FetchedAtUnix, 0).UTC(), true
}

func (s *VendorStatusService) saveToSharedCache(ctx context.Context, snap VendorStatusSnapshot, fetchedAt time.Time) {
	if s.sharedCache == nil {
		return
	}
	env := vendorStatusRedisEnvelope{
		FetchedAtUnix: fetchedAt.Unix(),
		Snapshot:      snap,
	}
	raw, err := json.Marshal(env)
	if err != nil {
		return
	}
	_ = s.sharedCache.Set(ctx, vendorStatusRedisCacheKey, raw, s.redisTTL)
}

func (s *VendorStatusService) catalogFallbackSnapshot(now time.Time, refreshing bool) VendorStatusSnapshot {
	items := make([]VendorStatusItem, 0, len(s.sources))
	for _, src := range s.sources {
		items = append(items, baseItemFromSource(src))
	}
	return VendorStatusSnapshot{
		UpdatedAt:           now.Format(time.RFC3339),
		Stale:               false,
		Refreshing:          refreshing,
		ActiveIncidentCount: 0,
		Vendors:             items,
	}
}

func baseItemFromSource(src VendorStatusSource) VendorStatusItem {
	return VendorStatusItem{
		ID:            src.ID,
		NameZh:        src.NameZh,
		NameEn:        src.NameEn,
		Category:      src.Category,
		URL:           src.URL,
		DescriptionZh: src.DescriptionZh,
		DescriptionEn: src.DescriptionEn,
		Platforms:     slices.Clone(src.Platforms),
		ProbeMode:     src.ProbeMode,
		Status:        VendorStatusUnknown,
	}
}

func cloneVendorStatusItem(item VendorStatusItem) VendorStatusItem {
	cloned := item
	cloned.Platforms = slices.Clone(item.Platforms)
	return cloned
}

func cloneVendorStatusSnapshot(snap VendorStatusSnapshot) VendorStatusSnapshot {
	cloned := snap
	if len(snap.Vendors) > 0 {
		cloned.Vendors = make([]VendorStatusItem, len(snap.Vendors))
		for i := range snap.Vendors {
			cloned.Vendors[i] = cloneVendorStatusItem(snap.Vendors[i])
		}
	}
	return cloned
}

func parseFlexibleRFC3339(candidates ...string) time.Time {
	for _, raw := range candidates {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
			return t
		}
		if t, err := time.Parse(time.RFC3339, s); err == nil {
			return t
		}
	}
	return time.Time{}
}

func extractGoogleIncidentTitle(raw string) string {
	for _, line := range strings.Split(raw, "\n") {
		cleaned := strings.TrimSpace(line)
		cleaned = strings.TrimLeft(cleaned, "#*- ")
		cleaned = strings.TrimSpace(cleaned)
		cleaned = strings.ReplaceAll(cleaned, "**", "")
		cleaned = strings.TrimSpace(cleaned)
		if cleaned == "" {
			continue
		}
		lower := strings.ToLower(cleaned)
		if lower == "summary:" || lower == "title:" || lower == "description:" {
			continue
		}
		for _, prefix := range []string{"summary:", "title:"} {
			if strings.HasPrefix(lower, prefix) {
				cleaned = strings.TrimSpace(cleaned[len(prefix):])
				break
			}
		}
		if cleaned != "" {
			return cleaned
		}
	}
	return ""
}

func truncateText(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	return string(runes[:maxRunes])
}
