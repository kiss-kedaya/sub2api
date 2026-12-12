package service

import (
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"golang.org/x/sync/singleflight"
)

const (
	ChannelMonitorV2OtherModel      = "__other__"
	ChannelMonitorV2TaxonomyVersion = 1
)

var (
	ErrChannelMonitorDisabled         = infraerrors.Forbidden("CHANNEL_MONITOR_DISABLED", "channel monitor feature is disabled")
	ErrChannelMonitorV2InvalidRange   = errors.New("invalid channel monitor v2 range")
	ErrChannelMonitorV2InvalidGroupBy = errors.New("invalid channel monitor v2 group_by")
	ErrChannelMonitorV2InvalidConfig  = errors.New("invalid channel monitor v2 config")
	ErrChannelMonitorV2ConfigConflict = errors.New("channel monitor v2 config was modified")
)

type channelMonitorRuntimeReader interface {
	GetChannelMonitorRuntime(ctx context.Context) ChannelMonitorRuntime
}

type ChannelMonitorV2GroupBy string

const (
	ChannelMonitorV2GroupByPlatform           ChannelMonitorV2GroupBy = "platform"
	ChannelMonitorV2GroupByPlatformGroup      ChannelMonitorV2GroupBy = "platform_group"
	ChannelMonitorV2GroupByPlatformModel      ChannelMonitorV2GroupBy = "platform_model"
	ChannelMonitorV2GroupByPlatformGroupModel ChannelMonitorV2GroupBy = "platform_group_model"
)

type ChannelMonitorV2PlatformConfig struct {
	Platform string   `json:"platform"`
	Enabled  bool     `json:"enabled"`
	Models   []string `json:"models"`
}

type ChannelMonitorV2Config struct {
	Version                int                              `json:"version"`
	Enabled                bool                             `json:"enabled"`
	RefreshIntervalSeconds int                              `json:"refresh_interval_seconds"`
	Platforms              []ChannelMonitorV2PlatformConfig `json:"platforms"`
	GroupIDs               []int64                          `json:"group_ids"`
	HealthThresholds       ChannelMonitorV2HealthThresholds `json:"health_thresholds"`
	// IgnoredErrorCategories are excluded from error_rate / health scoring.
	// They still appear in the error breakdown with ignored=true (greyed in UI).
	// Unknown categories always roll into "other" via the taxonomy classifier.
	IgnoredErrorCategories []string  `json:"ignored_error_categories"`
	UpdatedAt              time.Time `json:"updated_at"`
	UpdatedBy              *int64    `json:"updated_by,omitempty"`
}

// ChannelMonitorV2ErrorCategories is the ordered, versioned taxonomy used by the
// classifier and admin settings UI. Unmatched errors become "other".
var ChannelMonitorV2ErrorCategories = []string{
	"content_policy",
	"authentication",
	"context_limit",
	"invalid_request",
	"model_unsupported",
	"group_access",
	"quota_or_balance",
	"account_pool_unavailable",
	"rate_or_capacity",
	"timeout",
	"transport_or_stream",
	"upstream_forbidden",
	"not_found",
	"client_cancelled",
	"upstream_5xx",
	"internal",
	"other",
}

type ChannelMonitorV2Filter struct {
	Range     string
	Platforms []string
	GroupIDs  []int64
	// AllowedGroupIDs is the server-derived group scope for an ordinary viewer.
	// RestrictGroups distinguishes an explicitly restricted viewer with no
	// allowed groups from the unrestricted administrator/configuration scope
	// represented by an empty slice.
	AllowedGroupIDs []int64
	RestrictGroups  bool
	// ExtraAllowedGroupIDs carries tenant-owned self-operated groups that are
	// unioned AFTER intersecting AllowedGroupIDs with main-site cfg.GroupIDs.
	// Honored only when RestrictGroups && SubsiteID != nil && *SubsiteID > 0.
	ExtraAllowedGroupIDs []int64
	// ExtraAllowedPlatforms lists normalized platforms for ExtraAllowedGroupIDs
	// so self-operated groups remain visible even if a platform is not enabled in
	// main-site global monitor settings.
	ExtraAllowedPlatforms []string
	// SubsiteID scopes user-facing drilldowns (e.g. Users) and cache keys to a
	// specific subsite tenant.
	SubsiteID *int64
	// BypassGlobalGroupFilter ignores main-site cfg.GroupIDs so restricted
	// subsite self-operated callers are scoped solely by AllowedGroupIDs.
	BypassGlobalGroupFilter bool
	// BypassGlobalEnabled decouples tenant-scoped self-operated monitoring from the
	// main-site global enabled toggle and platform allow-list. Requires RestrictGroups,
	// BypassGlobalGroupFilter, and a positive SubsiteID.
	BypassGlobalEnabled bool
	// AllowedPlatforms overrides cfg.Platforms when BypassGlobalEnabled is set,
	// dynamically derived from the subsite's active self-operated groups.
	AllowedPlatforms []string
	Models           []string
	Start            time.Time
	End              time.Time
	Bucket           time.Duration
}

type ChannelMonitorV2Metric struct {
	SuccessRequests          int64                   `json:"success_requests"`
	ErrorRequests            int64                   `json:"error_requests"`
	RequestCount             int64                   `json:"request_count"`
	InputTokens              int64                   `json:"input_tokens"`
	OutputTokens             int64                   `json:"output_tokens"`
	CacheCreationTokens      int64                   `json:"cache_creation_tokens"`
	CacheReadTokens          int64                   `json:"cache_read_tokens"`
	TokenCount               int64                   `json:"token_count"`
	RPM                      float64                 `json:"rpm"`
	TPM                      float64                 `json:"tpm"`
	ErrorRate                float64                 `json:"error_rate"`
	SuccessRate              float64                 `json:"success_rate"`
	CacheRate                float64                 `json:"cache_rate"`
	CacheRateNumerator       int64                   `json:"cache_rate_numerator"`
	CacheRateDenominator     int64                   `json:"cache_rate_denominator"`
	TTFT                     ChannelMonitorV2Latency `json:"ttft"`
	Duration                 ChannelMonitorV2Latency `json:"duration"`
	UpstreamAffectedRequests *int64                  `json:"upstream_affected_requests,omitempty"`
	UpstreamAttemptCount     *int64                  `json:"upstream_attempt_count,omitempty"`
}

type ChannelMonitorV2Latency struct {
	SampleCount int64    `json:"sample_count"`
	P50Ms       *int64   `json:"p50_ms"`
	P90Ms       *int64   `json:"p90_ms"`
	P95Ms       *int64   `json:"p95_ms"`
	AvgMs       *float64 `json:"avg_ms"`
}

type ChannelMonitorV2Health struct {
	Overall   string `json:"overall"`
	ErrorRate string `json:"error_rate"`
	TTFT      string `json:"ttft"`
	Cache     string `json:"cache"`
	// Score is 0–100 when samples are sufficient; omitted/null when unknown.
	// Overall blends error-rate, TTFT p50, and cache rate (weights in Thresholds).
	Score          *float64                         `json:"score,omitempty"`
	ErrorRateScore *float64                         `json:"error_rate_score,omitempty"`
	TTFTScore      *float64                         `json:"ttft_score,omitempty"`
	CacheScore     *float64                         `json:"cache_score,omitempty"`
	MinimumSample  int64                            `json:"minimum_sample"`
	Thresholds     ChannelMonitorV2HealthThresholds `json:"thresholds"`
}

type ChannelMonitorV2HealthThresholds struct {
	// MinimumSample is required before scoring request/latency/cache signals.
	MinimumSample int64 `json:"minimum_sample"`
	// WarningErrorRate / CriticalErrorRate map to discrete bands for legacy UI.
	WarningErrorRate  float64 `json:"warning_error_rate"`
	CriticalErrorRate float64 `json:"critical_error_rate"`
	// TargetTTFTMs is the primary TTFT p50 budget (ms). At or below this is full TTFT score.
	TargetTTFTMs   int64 `json:"target_ttft_ms"`
	WarningTTFTMs  int64 `json:"warning_ttft_ms"`
	CriticalTTFTMs int64 `json:"critical_ttft_ms"`
	// WarningCacheRate / CriticalCacheRate: cache rate below these → warning/critical bands.
	// Higher cache rate is better; defaults 20% warning / 5% critical.
	WarningCacheRate  float64 `json:"warning_cache_rate"`
	CriticalCacheRate float64 `json:"critical_cache_rate"`
	// ErrorWeight + TTFTWeight + CacheWeight should sum to 1.0.
	ErrorWeight float64 `json:"error_weight"`
	TTFTWeight  float64 `json:"ttft_weight"`
	CacheWeight float64 `json:"cache_weight"`
}

type ChannelMonitorV2Coverage struct {
	RequestedStart time.Time `json:"requested_start"`
	// RequestedEnd is the exclusive upper bound of the UI-selected window
	// (filter.End). Charts/matrices should plot [RequestedStart, RequestedEnd)
	// even when CoverageStart is later (partial backfill).
	RequestedEnd          time.Time `json:"requested_end"`
	CoverageStart         time.Time `json:"coverage_start"`
	DataThrough           time.Time `json:"data_through"`
	ComputedAt            time.Time `json:"computed_at"`
	AggregationLagSeconds int64     `json:"aggregation_lag_seconds"`
	// CoverageComplete is true when aggregated history reaches the requested
	// window start (backfill / product coverage for this range is done).
	// Trailing lag — data_through behind filter.End because UI ends align to
	// the next bucket and may sit slightly in the future — does not make this
	// false once history is covered.
	CoverageComplete bool `json:"coverage_complete"`
	BucketSeconds    int  `json:"bucket_seconds"`
	// Bootstrap is set while the first-upgrade historical backfill toward the
	// product windows (90m / 24h / 7d / 30d) is still running. Omitted or
	// inactive once the 30d UI range is fully covered; longer retention (90d)
	// may continue silently without a progress banner.
	Bootstrap *ChannelMonitorV2Bootstrap `json:"bootstrap,omitempty"`
}

// ChannelMonitorV2Bootstrap reports first-upgrade aggregation progress for the UI.
// Progress is measured against the longest product window (30d), not full 90d retention.
type ChannelMonitorV2Bootstrap struct {
	// Active is true while historical backfill has not yet covered the 30d product window.
	Active bool `json:"active"`
	// ProgressPercent is 0–100 of history covered from now back toward TargetStart.
	ProgressPercent int `json:"progress_percent"`
	// CoveredFrom is the earliest minute already recomputed (backfill cursor).
	CoveredFrom time.Time `json:"covered_from,omitempty"`
	// TargetStart is now−30d (product bootstrap goal for 90m/24h/7d/30d).
	TargetStart time.Time `json:"target_start,omitempty"`
}

// ChannelMonitorV2AggregationWatermark is the durable aggregator cursor state.
type ChannelMonitorV2AggregationWatermark struct {
	UsageCoverageStart time.Time
	ErrorCoverageStart time.Time
	DataThrough        time.Time
	LastSuccessfulAt   time.Time
	// BackfillCursor is the earliest start already recomputed; zero when never set.
	BackfillCursor time.Time
	// HasData is true once any successful recompute wrote data_through.
	HasData bool
}

type ChannelMonitorV2TrendPoint struct {
	BucketStart time.Time              `json:"bucket_start"`
	Metrics     ChannelMonitorV2Metric `json:"metrics"`
	Health      ChannelMonitorV2Health `json:"health"`
}

type ChannelMonitorV2Snapshot struct {
	Config   ChannelMonitorV2Config       `json:"config"`
	Coverage ChannelMonitorV2Coverage     `json:"coverage"`
	Metrics  ChannelMonitorV2Metric       `json:"metrics"`
	Health   ChannelMonitorV2Health       `json:"health"`
	Trend    []ChannelMonitorV2TrendPoint `json:"trend"`
}

type ChannelMonitorV2Dimension struct {
	Value        string `json:"value"`
	Label        string `json:"label"`
	Platform     string `json:"platform,omitempty"`
	RequestCount int64  `json:"request_count"`
}

type ChannelMonitorV2GroupDimension struct {
	ID           int64  `json:"id"`
	Name         string `json:"name"`
	Platform     string `json:"platform,omitempty"`
	RequestCount int64  `json:"request_count"`
}

type ChannelMonitorV2Dimensions struct {
	Platforms []ChannelMonitorV2Dimension      `json:"platforms"`
	Groups    []ChannelMonitorV2GroupDimension `json:"groups"`
	Models    []ChannelMonitorV2Dimension      `json:"models"`
}

type ChannelMonitorV2ModelRow struct {
	Platform string                 `json:"platform"`
	Model    string                 `json:"model"`
	Metrics  ChannelMonitorV2Metric `json:"metrics"`
	Health   ChannelMonitorV2Health `json:"health"`
}

type ChannelMonitorV2MatrixRow struct {
	Platform  string                       `json:"platform"`
	GroupID   *int64                       `json:"group_id,omitempty"`
	GroupName string                       `json:"group_name,omitempty"`
	Model     string                       `json:"model,omitempty"`
	Metrics   ChannelMonitorV2Metric       `json:"metrics"`
	Health    ChannelMonitorV2Health       `json:"health"`
	Buckets   []ChannelMonitorV2TrendPoint `json:"buckets"`
	// QualityBuckets is the group's degradation (降智) history, aligned to the
	// same range/bucket as Buckets. Present only for groups with degradation
	// detection enabled and only on group-scoped views.
	QualityBuckets []ChannelMonitorV2QualityBucket `json:"quality_buckets,omitempty"`
	// QualityEnabled marks a group whose degradation detection is switched on
	// even when no probe has landed yet, so the UI can show an empty strip.
	QualityEnabled bool `json:"quality_enabled,omitempty"`
}

// ChannelMonitorV2QualityBucket is one time bucket of a group's degradation
// probes: how many accounts were checked and how many were degraded.
type ChannelMonitorV2QualityBucket struct {
	BucketStart time.Time `json:"bucket_start"`
	Checked     int       `json:"checked"`
	Degraded    int       `json:"degraded"`
}

type ChannelMonitorV2Matrix struct {
	GroupBy  ChannelMonitorV2GroupBy     `json:"group_by"`
	Coverage ChannelMonitorV2Coverage    `json:"coverage"`
	Items    []ChannelMonitorV2MatrixRow `json:"items"`
}

type ChannelMonitorV2ErrorRow struct {
	Category string                        `json:"category"`
	Count    int64                         `json:"count"`
	Rate     float64                       `json:"rate"`
	Details  []ChannelMonitorV2ErrorDetail `json:"details,omitempty"`
	// Ignored is true when this category is excluded from error_rate scoring
	// via config.ignored_error_categories. Still shown in breakdown (UI greys it).
	Ignored bool `json:"ignored"`
}

type ChannelMonitorV2ErrorDetail struct {
	Platform           string `json:"platform,omitempty"`
	Model              string `json:"model,omitempty"`
	ErrorType          string `json:"error_type,omitempty"`
	StatusCode         int    `json:"status_code,omitempty"`
	UpstreamStatusCode int    `json:"upstream_status_code,omitempty"`
	Message            string `json:"message,omitempty"`
	Count              int64  `json:"count"`
}

type ChannelMonitorV2UserRow struct {
	UserID       *int64                 `json:"user_id,omitempty"`
	Rank         int                    `json:"rank"`
	Email        string                 `json:"email,omitempty"`
	Username     string                 `json:"username,omitempty"`
	DisplayLabel string                 `json:"display_label"`
	IsSelf       bool                   `json:"is_self"`
	CanDrilldown bool                   `json:"can_drilldown"`
	Metrics      ChannelMonitorV2Metric `json:"metrics"`
}

type ChannelMonitorV2List[T any] struct {
	Coverage ChannelMonitorV2Coverage `json:"coverage"`
	Items    []T                      `json:"items"`
}

type ChannelMonitorV2Repository interface {
	GetConfig(ctx context.Context) (*ChannelMonitorV2Config, error)
	UpdateConfig(ctx context.Context, config ChannelMonitorV2Config, expectedVersion int) (*ChannelMonitorV2Config, error)
	GetDimensions(ctx context.Context, filter ChannelMonitorV2Filter, config ChannelMonitorV2Config) (*ChannelMonitorV2Dimensions, error)
	GetSnapshot(ctx context.Context, filter ChannelMonitorV2Filter, config ChannelMonitorV2Config, includeAdmin bool) (*ChannelMonitorV2Snapshot, error)
	GetModels(ctx context.Context, filter ChannelMonitorV2Filter, config ChannelMonitorV2Config, includeAdmin bool) (*ChannelMonitorV2List[ChannelMonitorV2ModelRow], error)
	GetMatrix(ctx context.Context, filter ChannelMonitorV2Filter, config ChannelMonitorV2Config, groupBy ChannelMonitorV2GroupBy, includeAdmin bool) (*ChannelMonitorV2Matrix, error)
	// GetErrors loads category rates. When includeAdmin is false, implementations
	// must omit error Details (no ops_error_logs sample scan) for privacy.
	GetErrors(ctx context.Context, filter ChannelMonitorV2Filter, config ChannelMonitorV2Config, includeAdmin bool) (*ChannelMonitorV2List[ChannelMonitorV2ErrorRow], error)
	GetUsers(ctx context.Context, filter ChannelMonitorV2Filter, config ChannelMonitorV2Config, viewerID int64, includeAdmin bool) (*ChannelMonitorV2List[ChannelMonitorV2UserRow], error)
	// GetAggregationWatermark loads durable backfill / coverage cursors for the
	// passive aggregator (and bootstrap progress). Missing row → zero value, nil error.
	GetAggregationWatermark(ctx context.Context) (*ChannelMonitorV2AggregationWatermark, error)
	RecomputeRange(ctx context.Context, start, end time.Time) error
	// RecomputeLiveRange refreshes the trailing live window for the 90m page.
	// Implementations must use a short error-dedup lookback and skip retention
	// prune so a busy Postgres does not stall channel status.
	RecomputeLiveRange(ctx context.Context, start, end time.Time) error
	// PruneRetention drops rows past their per-tier TTL in the steady state
	// (RecomputeLiveRange never prunes and RecomputeRange only runs while history
	// is being walked). It must be bounded: small independent batches, a cap on the
	// batches and the wall time of one call, and a per-statement timeout. Whatever
	// the budget leaves is dropped by the next call.
	PruneRetention(ctx context.Context, now time.Time) (ChannelMonitorV2PruneResult, error)
}

// ChannelMonitorV2PruneResult reports what one bounded PruneRetention call did.
type ChannelMonitorV2PruneResult struct {
	// Deleted is the number of rows removed across all tables.
	Deleted int64
	// Batches is the number of DELETE statements that completed.
	Batches int
	// Backlog is true when the budget ran out while expired rows may remain.
	Backlog bool
}

// ChannelMonitorV2BootstrapProductWindow is the longest UI range that must be
// filled on first upgrade before the bootstrap banner disappears (30d).
const ChannelMonitorV2BootstrapProductWindow = 30 * 24 * time.Hour

// ChannelMonitorV2BootstrapProgress builds the optional UI progress payload.
// now and coveredFrom should be UTC minute-truncated when possible.
// When history is complete for the 30d product window, returns nil (no banner).
func ChannelMonitorV2BootstrapProgress(now, coveredFrom time.Time, hasData bool) *ChannelMonitorV2Bootstrap {
	now = now.UTC().Truncate(time.Minute)
	targetStart := now.Add(-ChannelMonitorV2BootstrapProductWindow)
	if !hasData {
		return &ChannelMonitorV2Bootstrap{
			Active:          true,
			ProgressPercent: 0,
			TargetStart:     targetStart,
		}
	}
	if coveredFrom.IsZero() {
		// Have data_through but no cursor yet — treat as barely started.
		return &ChannelMonitorV2Bootstrap{
			Active:          true,
			ProgressPercent: 0,
			TargetStart:     targetStart,
		}
	}
	coveredFrom = coveredFrom.UTC().Truncate(time.Minute)
	if !coveredFrom.After(targetStart) {
		// 30d product windows fully covered; hide progress (90d retention may continue).
		return nil
	}
	total := now.Sub(targetStart).Seconds()
	if total <= 0 {
		return nil
	}
	done := now.Sub(coveredFrom).Seconds()
	if done < 0 {
		done = 0
	}
	if done > total {
		done = total
	}
	// Round to nearest percent; any non-zero history shows at least 1% so the
	// bar moves after the first 2h bootstrap tick (2h/30d ≈ 0.3%).
	pct := int((done/total)*100 + 0.5)
	if done > 0 && pct < 1 {
		pct = 1
	}
	if pct > 100 {
		pct = 100
	}
	if pct >= 100 {
		// Cursor still slightly after target due to rounding — keep active until
		// coveredFrom <= targetStart so the banner does not flash 100% then vanish.
		pct = 99
	}
	return &ChannelMonitorV2Bootstrap{
		Active:          true,
		ProgressPercent: pct,
		CoveredFrom:     coveredFrom,
		TargetStart:     targetStart,
	}
}

const (
	channelMonitorV2ReadCacheTTL          = 30 * time.Second
	channelMonitorV2DegradedCacheTTL      = 15 * time.Second
	channelMonitorV2QualityTimeout        = 2 * time.Second
	channelMonitorV2QualityEventsCacheTTL = 45 * time.Second
	channelMonitorV2ReadCacheMaxEntries   = 512
	channelMonitorV2ReadCacheLoadTimeout  = 4800 * time.Millisecond
)

// channelMonitorV2RouteQualityRepository 是 ChannelMonitorV2Repository 的可选轻量化扩展接口：
// 供智能路由质量缓存直接读取无分桶且仅含 ttft 的分组×模型汇总行，避免拉取分桶矩阵与 duration 直方图。
type channelMonitorV2RouteQualityRepository interface {
	GetRouteQualityRows(ctx context.Context, filter ChannelMonitorV2Filter, config ChannelMonitorV2Config) ([]ChannelMonitorV2MatrixRow, error)
}

type channelMonitorV2CacheEntry struct {
	value     any
	expiresAt time.Time
}

type channelMonitorV2ReadCache struct {
	mu      sync.RWMutex
	entries map[string]channelMonitorV2CacheEntry
	sf      singleflight.Group
}

func (c *channelMonitorV2ReadCache) get(key string, now time.Time) (any, bool) {
	c.mu.RLock()
	entry, ok := c.entries[key]
	c.mu.RUnlock()
	if !ok || !now.Before(entry.expiresAt) {
		return nil, false
	}
	return entry.value, true
}

func (c *channelMonitorV2ReadCache) set(key string, value any, now time.Time, ttl time.Duration) {
	expiresAt := now.Add(ttl)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]channelMonitorV2CacheEntry, 32)
	}
	if len(c.entries) >= channelMonitorV2ReadCacheMaxEntries {
		if _, exists := c.entries[key]; !exists {
			for k, e := range c.entries {
				if !now.Before(e.expiresAt) {
					delete(c.entries, k)
				}
			}
			if len(c.entries) >= channelMonitorV2ReadCacheMaxEntries {
				var oldestKey string
				var oldestExp time.Time
				for k, e := range c.entries {
					if oldestKey == "" || e.expiresAt.Before(oldestExp) {
						oldestKey = k
						oldestExp = e.expiresAt
					}
				}
				if oldestKey != "" {
					delete(c.entries, oldestKey)
				}
			}
		}
	}
	c.entries[key] = channelMonitorV2CacheEntry{value: value, expiresAt: expiresAt}
}

func (c *channelMonitorV2ReadCache) clear() {
	c.mu.Lock()
	c.entries = nil
	c.mu.Unlock()
}

type ChannelMonitorV2Service struct {
	repo               ChannelMonitorV2Repository
	settings           channelMonitorRuntimeReader
	quality            *GroupQualityCheckService
	now                func() time.Time
	readCache          channelMonitorV2ReadCache
	userReadCache      channelMonitorV2ReadCache
	qualityEventsCache channelMonitorV2ReadCache
	readCacheTTL       time.Duration
}

func NewChannelMonitorV2Service(repo ChannelMonitorV2Repository) *ChannelMonitorV2Service {
	return &ChannelMonitorV2Service{
		repo:         repo,
		now:          func() time.Time { return time.Now().UTC() },
		readCacheTTL: channelMonitorV2ReadCacheTTL,
	}
}

func (s *ChannelMonitorV2Service) clock() time.Time {
	if s != nil && s.now != nil {
		return s.now().UTC()
	}
	return time.Now().UTC()
}

func (s *ChannelMonitorV2Service) cacheTTL() time.Duration {
	if s == nil {
		return 0
	}
	if s.readCacheTTL < 0 {
		return 0
	}
	if s.readCacheTTL == 0 {
		return channelMonitorV2ReadCacheTTL
	}
	return s.readCacheTTL
}

// SetRuntimeReader wires optional settings for privacy flags (hide throughput).
func (s *ChannelMonitorV2Service) SetRuntimeReader(r channelMonitorRuntimeReader) {
	if s == nil {
		return
	}
	s.settings = r
}

// SetGroupQualityCheckService wires the degradation (降智) status source used to
// decorate group matrix rows.
func (s *ChannelMonitorV2Service) SetGroupQualityCheckService(quality *GroupQualityCheckService) {
	if s == nil {
		return
	}
	s.quality = quality
}

func (s *ChannelMonitorV2Service) hideThroughputForViewer(ctx context.Context, admin bool) bool {
	if admin {
		return false
	}
	// Privacy is fail-closed: an absent or unavailable settings reader must not
	// expose fleet-scale rates to ordinary users.
	if s == nil || s.settings == nil {
		return true
	}
	return s.settings.GetChannelMonitorRuntime(ctx).HideThroughput
}

func (s *ChannelMonitorV2Service) hideUserRankingForViewer(ctx context.Context, admin bool) bool {
	if admin {
		return false
	}
	// Missing reader keeps the current ranking tab visible. Unlike throughput,
	// ranking is already public and must stay on until an operator turns it off.
	if s == nil || s.settings == nil {
		return false
	}
	return s.settings.GetChannelMonitorRuntime(ctx).HideUserRanking
}

func (s *ChannelMonitorV2Service) GetConfig(ctx context.Context) (*ChannelMonitorV2Config, error) {
	cfg, err := s.repo.GetConfig(ctx)
	if err != nil {
		return nil, err
	}
	ensureChannelMonitorV2KnownPlatforms(cfg)
	return cfg, nil
}

func (s *ChannelMonitorV2Service) getEnabledConfig(ctx context.Context) (*ChannelMonitorV2Config, error) {
	cfg, err := s.GetConfig(ctx)
	if err != nil {
		return nil, err
	}
	if cfg == nil || !cfg.Enabled {
		return nil, ErrChannelMonitorDisabled
	}
	return cfg, nil
}

// resolveConfigAndFilter resolves the effective monitor config and normalized filter.
// Standard platform callers require main-site cfg.Enabled=true and use global platforms,
// except that subsite end-users with ExtraAllowedGroupIDs (self-operated channels when
// show_self_operated_monitor=true) keep main-site cfg untouched for distributed groups
// (applying ExtraAllowedPlatforms & unrestricted model visibility only to ExtraAllowedGroupIDs
// in the repository layer) and remain served even when main-site cfg.Enabled=false
// (dropping main-site AllowedGroupIDs so main-site groups stay hidden).
// Tenant-scoped self-operated admin callers (BypassGlobalEnabled=true) bypass main-site
// cfg.Enabled and cfg.Platforms, computing platforms strictly from AllowedPlatforms
// while failing closed unless RestrictGroups, BypassGlobalGroupFilter, and SubsiteID are set.
func (s *ChannelMonitorV2Service) resolveConfigAndFilter(ctx context.Context, filter ChannelMonitorV2Filter) (*ChannelMonitorV2Config, ChannelMonitorV2Filter, error) {
	if !filter.BypassGlobalEnabled {
		hasExtraSelfOp := filter.RestrictGroups &&
			filter.SubsiteID != nil && *filter.SubsiteID > 0 &&
			len(filter.ExtraAllowedGroupIDs) > 0
		if !hasExtraSelfOp {
			cfg, err := s.getEnabledConfig(ctx)
			return cfg, filter, err
		}
		rawCfg, err := s.GetConfig(ctx)
		if err != nil {
			return nil, filter, err
		}
		extraPlatforms := normalizeStringSet(filter.ExtraAllowedPlatforms)
		if rawCfg == nil || !rawCfg.Enabled {
			// Main-site monitor is disabled: serve ONLY the subsite's self-operated
			// groups and platforms; never expose main-site distributed groups.
			effectiveFilter := filter
			effectiveFilter.AllowedGroupIDs = nil
			var cfg ChannelMonitorV2Config
			if rawCfg != nil {
				cfg = cloneChannelMonitorV2Config(*rawCfg)
			} else {
				cfg = ChannelMonitorV2Config{
					RefreshIntervalSeconds: 60,
					HealthThresholds:       DefaultChannelMonitorV2HealthThresholds(),
					IgnoredErrorCategories: []string{},
				}
			}
			cfg.Enabled = true
			cfg.GroupIDs = nil
			platforms := make([]ChannelMonitorV2PlatformConfig, 0, len(extraPlatforms))
			for _, p := range extraPlatforms {
				platforms = append(platforms, ChannelMonitorV2PlatformConfig{
					Platform: p,
					Enabled:  true,
					Models:   nil,
				})
			}
			cfg.Platforms = platforms
			return &cfg, effectiveFilter, nil
		}
		// Keep main-site platform enablement and model allowlists intact on cfg so
		// distributed groups retain main-site policy; the repository applies
		// ExtraAllowedPlatforms and unrestricted model display strictly to
		// ExtraAllowedGroupIDs.
		cfg := cloneChannelMonitorV2Config(*rawCfg)
		return &cfg, filter, nil
	}
	if !filter.RestrictGroups || !filter.BypassGlobalGroupFilter || filter.SubsiteID == nil || *filter.SubsiteID <= 0 {
		return nil, filter, ErrChannelMonitorDisabled
	}
	rawCfg, err := s.GetConfig(ctx)
	if err != nil {
		return nil, filter, err
	}
	var cfg ChannelMonitorV2Config
	if rawCfg != nil {
		cfg = cloneChannelMonitorV2Config(*rawCfg)
	} else {
		cfg = ChannelMonitorV2Config{
			RefreshIntervalSeconds: 60,
			HealthThresholds:       DefaultChannelMonitorV2HealthThresholds(),
			IgnoredErrorCategories: []string{},
		}
	}
	cfg.Enabled = true
	cfg.GroupIDs = nil
	allowedPlatforms := normalizeStringSet(filter.AllowedPlatforms)
	platforms := make([]ChannelMonitorV2PlatformConfig, 0, len(allowedPlatforms))
	for _, p := range allowedPlatforms {
		platforms = append(platforms, ChannelMonitorV2PlatformConfig{
			Platform: p,
			Enabled:  true,
			Models:   nil,
		})
	}
	cfg.Platforms = platforms
	return &cfg, filter, nil
}

func (s *ChannelMonitorV2Service) UpdateConfig(ctx context.Context, cfg ChannelMonitorV2Config, expectedVersion int, actorID int64) (*ChannelMonitorV2Config, error) {
	ensureChannelMonitorV2KnownPlatforms(&cfg)
	if err := normalizeChannelMonitorV2Config(&cfg); err != nil {
		return nil, err
	}
	cfg.UpdatedBy = &actorID
	updated, err := s.repo.UpdateConfig(ctx, cfg, expectedVersion)
	if err == nil {
		s.readCache.clear()
		s.userReadCache.clear()
		s.qualityEventsCache.clear()
	}
	return updated, err
}

func (s *ChannelMonitorV2Service) ParseFilter(rangeValue string, platforms, models []string, groupIDs []int64) (ChannelMonitorV2Filter, error) {
	now := s.now().UTC()
	var window, bucket time.Duration
	switch strings.TrimSpace(rangeValue) {
	case "", "90m":
		rangeValue, window, bucket = "90m", 90*time.Minute, 5*time.Minute
	case "24h":
		window, bucket = 24*time.Hour, time.Hour
	case "7d":
		window, bucket = 7*24*time.Hour, 12*time.Hour
	case "30d":
		window, bucket = 30*24*time.Hour, 24*time.Hour
	default:
		return ChannelMonitorV2Filter{}, fmt.Errorf("%w: %s", ErrChannelMonitorV2InvalidRange, rangeValue)
	}
	start, end := now.Add(-window), now
	if bucket > time.Minute {
		// Align display windows to a fixed number of whole buckets. The trailing
		// bucket may point slightly into the future; SQL simply has no future rows,
		// while the current partial bucket can still be shown and recomputed often.
		end = now.Truncate(bucket).Add(bucket)
		start = end.Add(-window)
	}
	return ChannelMonitorV2Filter{
		Range: rangeValue, Platforms: normalizeStringSet(platforms), Models: normalizeStringSet(models), GroupIDs: normalizeInt64Set(groupIDs),
		Start: start, End: end, Bucket: bucket,
	}, nil
}

func (s *ChannelMonitorV2Service) Dimensions(ctx context.Context, filter ChannelMonitorV2Filter) (*ChannelMonitorV2Dimensions, error) {
	cfg, filter, err := s.resolveConfigAndFilter(ctx, filter)
	if err != nil {
		return nil, err
	}
	key := buildChannelMonitorV2DimensionsCacheKey(filter, *cfg)
	dims, err := channelMonitorV2LoadCached(ctx, s, key, cloneChannelMonitorV2Dimensions, func(loadCtx context.Context) (*ChannelMonitorV2Dimensions, error) {
		return s.repo.GetDimensions(loadCtx, filter, *cfg)
	})
	if err != nil {
		return nil, err
	}
	// Dimension request_count is operational volume; strip for non-admin callers
	// at the API edge. Dimensions is shared by user/admin routes — redaction is
	// applied in the handler for user routes only, so keep raw here.
	return dims, nil
}

func (s *ChannelMonitorV2Service) Snapshot(ctx context.Context, filter ChannelMonitorV2Filter, admin bool) (*ChannelMonitorV2Snapshot, error) {
	cfg, filter, err := s.resolveConfigAndFilter(ctx, filter)
	if err != nil {
		return nil, err
	}
	key := buildChannelMonitorV2CacheKey("snapshot", admin, filter, *cfg, "", 0)
	snap, err := channelMonitorV2LoadCached(ctx, s, key, cloneChannelMonitorV2Snapshot, func(loadCtx context.Context) (*ChannelMonitorV2Snapshot, error) {
		return s.repo.GetSnapshot(loadCtx, filter, *cfg, admin)
	})
	if err != nil {
		return nil, err
	}
	if !admin && snap != nil {
		redactChannelMonitorV2Snapshot(snap, s.hideThroughputForViewer(ctx, admin))
	}
	return snap, nil
}

func (s *ChannelMonitorV2Service) Models(ctx context.Context, filter ChannelMonitorV2Filter, admin bool) (*ChannelMonitorV2List[ChannelMonitorV2ModelRow], error) {
	cfg, filter, err := s.resolveConfigAndFilter(ctx, filter)
	if err != nil {
		return nil, err
	}
	key := buildChannelMonitorV2CacheKey("models", admin, filter, *cfg, "", 0)
	list, err := channelMonitorV2LoadCached(ctx, s, key, cloneChannelMonitorV2ModelList, func(loadCtx context.Context) (*ChannelMonitorV2List[ChannelMonitorV2ModelRow], error) {
		return s.repo.GetModels(loadCtx, filter, *cfg, admin)
	})
	if err != nil {
		return nil, err
	}
	if !admin && list != nil {
		hideTP := s.hideThroughputForViewer(ctx, admin)
		for i := range list.Items {
			redactChannelMonitorV2Metric(&list.Items[i].Metrics, hideTP)
		}
	}
	return list, nil
}

func (s *ChannelMonitorV2Service) Matrix(ctx context.Context, filter ChannelMonitorV2Filter, groupBy ChannelMonitorV2GroupBy, admin bool) (*ChannelMonitorV2Matrix, error) {
	if !groupBy.Valid() {
		return nil, fmt.Errorf("%w: %s", ErrChannelMonitorV2InvalidGroupBy, groupBy)
	}
	cfg, filter, err := s.resolveConfigAndFilter(ctx, filter)
	if err != nil {
		return nil, err
	}
	key := buildChannelMonitorV2CacheKey("matrix", admin, filter, *cfg, groupBy, 0)
	matrix, err := channelMonitorV2LoadCachedWithTTL(ctx, s, &s.readCache, key, cloneChannelMonitorV2Matrix, func(loadCtx context.Context) (*ChannelMonitorV2Matrix, time.Duration, error) {
		wantQuality := s.quality != nil && filter.Bucket > 0 &&
			(groupBy == ChannelMonitorV2GroupByPlatformGroup || groupBy == ChannelMonitorV2GroupByPlatformGroupModel)
		scopedGroups, emptyScope := channelMonitorV2CanonicalScopedGroups(filter, *cfg)
		if emptyScope {
			wantQuality = false
		}

		type qualityResult struct {
			series map[int64]*GroupQualitySeries
			err    error
		}
		var (
			qualityDone chan qualityResult
			qCtx        context.Context
			qCancel     context.CancelFunc
		)
		if wantQuality {
			qCtx, qCancel = context.WithTimeout(loadCtx, channelMonitorV2QualityTimeout)
			defer qCancel()
			qualityDone = make(chan qualityResult, 1)
			bucketSeconds := int64(filter.Bucket.Seconds())
			go func() {
				var (
					series map[int64]*GroupQualitySeries
					qErr   error
				)
				if len(scopedGroups) > 0 {
					series, qErr = s.quality.ListGroupSeries(qCtx, scopedGroups, filter.Start, bucketSeconds)
				} else {
					series, qErr = s.quality.ListAllEnabledGroupSeries(qCtx, filter.Start, bucketSeconds)
				}
				qualityDone <- qualityResult{series: series, err: qErr}
			}()
		}

		loaded, loadErr := s.repo.GetMatrix(loadCtx, filter, *cfg, groupBy, admin)
		if loadErr != nil {
			return nil, 0, loadErr
		}
		cacheTTL := s.cacheTTL()
		if wantQuality && loaded != nil && len(loaded.Items) > 0 {
			hasGroupItem := false
			for i := range loaded.Items {
				if id := loaded.Items[i].GroupID; id != nil && *id > 0 {
					hasGroupItem = true
					break
				}
			}
			if hasGroupItem {
				select {
				case qRes := <-qualityDone:
					if qRes.err != nil {
						logger.LegacyPrintf("service.channel_monitor_v2", "[ChannelMonitorV2] quality buckets load failed: %v", qRes.err)
						if cacheTTL > channelMonitorV2DegradedCacheTTL {
							cacheTTL = channelMonitorV2DegradedCacheTTL
						}
					} else {
						applyQualitySeriesToMatrix(loaded, qRes.series)
					}
				case <-qCtx.Done():
					logger.LegacyPrintf("service.channel_monitor_v2", "[ChannelMonitorV2] quality buckets load timed out")
					if cacheTTL > channelMonitorV2DegradedCacheTTL {
						cacheTTL = channelMonitorV2DegradedCacheTTL
					}
				}
			}
		}
		return loaded, cacheTTL, nil
	})
	if err != nil {
		return nil, err
	}
	if !admin && matrix != nil {
		hideTP := s.hideThroughputForViewer(ctx, admin)
		for i := range matrix.Items {
			redactChannelMonitorV2Metric(&matrix.Items[i].Metrics, hideTP)
			for j := range matrix.Items[i].Buckets {
				redactChannelMonitorV2Metric(&matrix.Items[i].Buckets[j].Metrics, hideTP)
			}
		}
	}
	return matrix, nil
}

// RouteQualityRows loads unbucketed group x model quality metrics (TTFT-only)
// for smart-routing snapshots, avoiding per-bucket matrix + duration histogram work.
func (s *ChannelMonitorV2Service) RouteQualityRows(ctx context.Context, filter ChannelMonitorV2Filter) ([]ChannelMonitorV2MatrixRow, error) {
	cfg, err := s.getEnabledConfig(ctx)
	if err != nil {
		return nil, err
	}
	if lightRepo, ok := s.repo.(channelMonitorV2RouteQualityRepository); ok {
		return lightRepo.GetRouteQualityRows(ctx, filter, *cfg)
	}
	matrix, err := s.Matrix(ctx, filter, ChannelMonitorV2GroupByPlatformGroupModel, true)
	if err != nil {
		return nil, err
	}
	if matrix == nil {
		return []ChannelMonitorV2MatrixRow{}, nil
	}
	return matrix.Items, nil
}

func applyQualitySeriesToMatrix(matrix *ChannelMonitorV2Matrix, series map[int64]*GroupQualitySeries) {
	if matrix == nil || len(series) == 0 {
		return
	}
	for i := range matrix.Items {
		id := matrix.Items[i].GroupID
		if id == nil {
			continue
		}
		group, ok := series[*id]
		if !ok || group == nil {
			continue
		}
		matrix.Items[i].QualityEnabled = true
		if len(group.Buckets) == 0 {
			continue
		}
		buckets := make([]ChannelMonitorV2QualityBucket, 0, len(group.Buckets))
		for _, bucket := range group.Buckets {
			buckets = append(buckets, ChannelMonitorV2QualityBucket(bucket))
		}
		matrix.Items[i].QualityBuckets = buckets
	}
}

func ParseChannelMonitorV2GroupBy(value string) (ChannelMonitorV2GroupBy, error) {
	groupBy := ChannelMonitorV2GroupBy(strings.TrimSpace(value))
	if groupBy == "" {
		// Default presentation: platform / group (matches operator mental model).
		groupBy = ChannelMonitorV2GroupByPlatformGroup
	}
	if !groupBy.Valid() {
		return "", fmt.Errorf("%w: %s", ErrChannelMonitorV2InvalidGroupBy, value)
	}
	return groupBy, nil
}

func (g ChannelMonitorV2GroupBy) Valid() bool {
	switch g {
	case ChannelMonitorV2GroupByPlatform, ChannelMonitorV2GroupByPlatformGroup, ChannelMonitorV2GroupByPlatformModel, ChannelMonitorV2GroupByPlatformGroupModel:
		return true
	default:
		return false
	}
}

func (s *ChannelMonitorV2Service) Errors(ctx context.Context, filter ChannelMonitorV2Filter) (*ChannelMonitorV2List[ChannelMonitorV2ErrorRow], error) {
	return s.ErrorsForViewer(ctx, filter, false)
}

// ErrorsForViewer returns the error breakdown.
// Non-admin callers receive category rates + ignored flags only: absolute Count
// is zeroed and Details (upstream messages / status codes / volume) are omitted.
func (s *ChannelMonitorV2Service) ErrorsForViewer(ctx context.Context, filter ChannelMonitorV2Filter, admin bool) (*ChannelMonitorV2List[ChannelMonitorV2ErrorRow], error) {
	cfg, filter, err := s.resolveConfigAndFilter(ctx, filter)
	if err != nil {
		return nil, err
	}
	key := buildChannelMonitorV2CacheKey("errors", admin, filter, *cfg, "", 0)
	list, err := channelMonitorV2LoadCached(ctx, s, key, cloneChannelMonitorV2ErrorList, func(loadCtx context.Context) (*ChannelMonitorV2List[ChannelMonitorV2ErrorRow], error) {
		return s.repo.GetErrors(loadCtx, filter, *cfg, admin)
	})
	if err != nil {
		return nil, err
	}
	if !admin && list != nil {
		for i := range list.Items {
			list.Items[i].Count = 0
			list.Items[i].Details = nil
		}
	}
	return list, nil
}

// RedactChannelMonitorV2Dimensions clears absolute request counts on filter chips.
func RedactChannelMonitorV2Dimensions(dims *ChannelMonitorV2Dimensions) {
	if dims == nil {
		return
	}
	for i := range dims.Platforms {
		dims.Platforms[i].RequestCount = 0
	}
	for i := range dims.Models {
		dims.Models[i].RequestCount = 0
	}
	for i := range dims.Groups {
		dims.Groups[i].RequestCount = 0
	}
}

func redactChannelMonitorV2Snapshot(snap *ChannelMonitorV2Snapshot, hideThroughput bool) {
	if snap == nil {
		return
	}
	redactChannelMonitorV2Metric(&snap.Metrics, hideThroughput)
	for i := range snap.Trend {
		redactChannelMonitorV2Metric(&snap.Trend[i].Metrics, hideThroughput)
	}
	// Public snapshot only needs display thresholds + refresh cadence, not
	// operational allow-lists (group_ids, model inventories, ignored categories).
	redactChannelMonitorV2PublicConfig(&snap.Config)
}

// RedactChannelMonitorV2SubsiteConfig strips main-site policy fields from config
// embedded in subsite self-operated monitor snapshots.
func RedactChannelMonitorV2SubsiteConfig(cfg *ChannelMonitorV2Config) {
	redactChannelMonitorV2PublicConfig(cfg)
}

// redactChannelMonitorV2PublicConfig strips operator-policy fields from config
// embedded in user-facing snapshots. Full config remains on admin /config.
func redactChannelMonitorV2PublicConfig(cfg *ChannelMonitorV2Config) {
	if cfg == nil {
		return
	}
	cfg.GroupIDs = nil
	cfg.IgnoredErrorCategories = nil
	cfg.UpdatedBy = nil
	for i := range cfg.Platforms {
		cfg.Platforms[i].Models = nil
	}
}

// redactChannelMonitorV2Metric zeros absolute volume counters while keeping rates
// (error_rate, success_rate, cache_rate) and latency percentiles.
// When hideThroughput is true, also zeros RPM/TPM so users cannot reverse-estimate
// fleet scale from rate × window length.
func redactChannelMonitorV2Metric(m *ChannelMonitorV2Metric, hideThroughput bool) {
	if m == nil {
		return
	}
	m.SuccessRequests = 0
	m.ErrorRequests = 0
	m.RequestCount = 0
	m.InputTokens = 0
	m.OutputTokens = 0
	m.CacheCreationTokens = 0
	m.CacheReadTokens = 0
	m.TokenCount = 0
	m.CacheRateNumerator = 0
	m.CacheRateDenominator = 0
	// Latency sample_count is also a volume signal.
	m.TTFT.SampleCount = 0
	m.Duration.SampleCount = 0
	m.UpstreamAffectedRequests = nil
	m.UpstreamAttemptCount = nil
	if hideThroughput {
		m.RPM = 0
		m.TPM = 0
	}
}

func (s *ChannelMonitorV2Service) Users(ctx context.Context, filter ChannelMonitorV2Filter, viewerID int64, admin bool) (*ChannelMonitorV2List[ChannelMonitorV2UserRow], error) {
	cfg, filter, err := s.resolveConfigAndFilter(ctx, filter)
	if err != nil {
		return nil, err
	}
	if s.hideUserRankingForViewer(ctx, admin) {
		return &ChannelMonitorV2List[ChannelMonitorV2UserRow]{Items: []ChannelMonitorV2UserRow{}}, nil
	}
	key := buildChannelMonitorV2CacheKey("users", admin, filter, *cfg, "", viewerID)
	result, err := channelMonitorV2LoadCachedFrom(ctx, s, &s.userReadCache, key, cloneChannelMonitorV2UserList, func(loadCtx context.Context) (*ChannelMonitorV2List[ChannelMonitorV2UserRow], bool, error) {
		loaded, loadErr := s.repo.GetUsers(loadCtx, filter, *cfg, viewerID, admin)
		if loadErr != nil {
			return nil, false, loadErr
		}
		// Compute global ranks, append missing viewer row, and trim to Top 10 + self
		// BEFORE storing in the per-viewer cache so cached entries stay bounded (<=11 rows)
		// and preserve true global rank on cache hits.
		return trimChannelMonitorV2UsersForViewer(loaded, viewerID), true, nil
	})
	if err != nil {
		return nil, err
	}
	if result == nil {
		result = &ChannelMonitorV2List[ChannelMonitorV2UserRow]{}
	}
	hideTP := s.hideThroughputForViewer(ctx, admin)
	if admin {
		// Keep identity for admin; still mark self for UI highlight.
		for i := range result.Items {
			if result.Items[i].UserID != nil && *result.Items[i].UserID == viewerID {
				result.Items[i].IsSelf = true
				if result.Items[i].DisplayLabel == "" || result.Items[i].DisplayLabel == "Me" {
					// Prefer real label when available from repo.
					if result.Items[i].Username != "" {
						result.Items[i].DisplayLabel = result.Items[i].Username
					} else if result.Items[i].Email != "" {
						result.Items[i].DisplayLabel = result.Items[i].Email
					} else {
						result.Items[i].DisplayLabel = "Me"
					}
				}
			}
		}
		return result, nil
	}
	for i := range result.Items {
		redactChannelMonitorV2Metric(&result.Items[i].Metrics, hideTP)
	}
	for i := range result.Items {
		row := &result.Items[i]
		if row.UserID != nil && *row.UserID == viewerID {
			row.IsSelf, row.CanDrilldown, row.DisplayLabel = true, true, "Me"
			continue
		}
		row.UserID, row.Email, row.Username, row.CanDrilldown = nil, "", "", false
		row.DisplayLabel = fmt.Sprintf("Other user #%d", i+1)
	}
	return result, nil
}

func trimChannelMonitorV2UsersForViewer(raw *ChannelMonitorV2List[ChannelMonitorV2UserRow], viewerID int64) *ChannelMonitorV2List[ChannelMonitorV2UserRow] {
	if raw == nil {
		raw = &ChannelMonitorV2List[ChannelMonitorV2UserRow]{}
	}
	const topLimit = 10
	selfIndex := -1
	for i := range raw.Items {
		if raw.Items[i].UserID != nil && *raw.Items[i].UserID == viewerID {
			selfIndex = i
			break
		}
	}
	selected := channelMonitorV2TopUsersWithSelf(raw.Items, selfIndex, topLimit)
	items := make([]ChannelMonitorV2UserRow, 0, len(selected)+1)
	for i := range selected {
		row := cloneChannelMonitorV2UserRow(selected[i])
		if i < topLimit {
			row.Rank = i + 1
		} else {
			row.Rank = selfIndex + 1
		}
		if row.UserID != nil && *row.UserID == viewerID {
			row.IsSelf = true
		}
		items = append(items, row)
	}
	if selfIndex < 0 && viewerID > 0 {
		// Viewer with no traffic in this window is still shown (and highlighted) so
		// ranking always answers "where am I?" — not only when already in the top list.
		id := viewerID
		items = append(items, ChannelMonitorV2UserRow{
			UserID:       &id,
			Rank:         0, // unranked / no traffic in window
			IsSelf:       true,
			CanDrilldown: true,
			DisplayLabel: "Me",
			Metrics:      ChannelMonitorV2Metric{},
		})
	}
	return &ChannelMonitorV2List[ChannelMonitorV2UserRow]{
		Coverage: cloneChannelMonitorV2Coverage(raw.Coverage),
		Items:    items,
	}
}

func channelMonitorV2TopUsersWithSelf(items []ChannelMonitorV2UserRow, selfIndex int, limit int) []ChannelMonitorV2UserRow {
	if limit <= 0 {
		return items
	}
	if len(items) <= limit {
		return items
	}
	out := append([]ChannelMonitorV2UserRow(nil), items[:limit]...)
	if selfIndex >= limit && selfIndex < len(items) {
		out = append(out, items[selfIndex])
	}
	return out
}

func normalizeChannelMonitorV2Config(cfg *ChannelMonitorV2Config) error {
	if cfg.RefreshIntervalSeconds == 0 {
		cfg.RefreshIntervalSeconds = 300
	}
	if cfg.RefreshIntervalSeconds != 60 && cfg.RefreshIntervalSeconds != 300 {
		return fmt.Errorf("%w: refresh_interval_seconds must be 60 or 300", ErrChannelMonitorV2InvalidConfig)
	}
	var err error
	cfg.GroupIDs, err = normalizeChannelMonitorV2GroupIDs(cfg.GroupIDs)
	if err != nil {
		return err
	}
	cfg.IgnoredErrorCategories = normalizeChannelMonitorV2IgnoredCategories(cfg.IgnoredErrorCategories)
	cfg.HealthThresholds = NormalizeChannelMonitorV2HealthThresholds(cfg.HealthThresholds)
	seen := make(map[string]struct{}, len(cfg.Platforms))
	for i := range cfg.Platforms {
		p := &cfg.Platforms[i]
		p.Platform = strings.ToLower(strings.TrimSpace(p.Platform))
		if p.Platform == "" {
			return fmt.Errorf("%w: empty platform", ErrChannelMonitorV2InvalidConfig)
		}
		if _, ok := seen[p.Platform]; ok {
			return fmt.Errorf("%w: duplicate platform %s", ErrChannelMonitorV2InvalidConfig, p.Platform)
		}
		seen[p.Platform] = struct{}{}
		p.Models = normalizeStringSet(p.Models)
	}
	sort.Slice(cfg.Platforms, func(i, j int) bool { return cfg.Platforms[i].Platform < cfg.Platforms[j].Platform })
	return nil
}

// ChannelMonitorV2KnownPlatforms is the complete V2 settings catalog.
// It is derived from AllowedQuotaPlatforms (all concrete account/group platforms)
// plus the legacy kiro display partition so newly added providers (such as minimax)
// automatically appear in V2 settings and channel status without maintaining a
// second hand-edited platform list.
var ChannelMonitorV2KnownPlatforms = buildChannelMonitorV2KnownPlatforms()

func buildChannelMonitorV2KnownPlatforms() []string {
	out := make([]string, 0, len(AllowedQuotaPlatforms)+1)
	seen := make(map[string]struct{}, len(AllowedQuotaPlatforms)+1)
	for _, platform := range AllowedQuotaPlatforms {
		name := strings.ToLower(strings.TrimSpace(platform))
		if name == "" {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	if _, ok := seen[PlatformKiro]; !ok {
		out = append(out, PlatformKiro)
	}
	return out
}

func ensureChannelMonitorV2KnownPlatforms(cfg *ChannelMonitorV2Config) {
	if cfg == nil {
		return
	}
	seen := make(map[string]struct{}, len(cfg.Platforms))
	for i := range cfg.Platforms {
		name := strings.ToLower(strings.TrimSpace(cfg.Platforms[i].Platform))
		if name != "" {
			cfg.Platforms[i].Platform = name
			seen[name] = struct{}{}
		}
	}
	for _, name := range ChannelMonitorV2KnownPlatforms {
		if _, ok := seen[name]; ok {
			continue
		}
		cfg.Platforms = append(cfg.Platforms, ChannelMonitorV2PlatformConfig{
			Platform: name,
			Enabled:  true,
			Models:   []string{},
		})
	}
}

// DefaultChannelMonitorV2IgnoredErrorCategories are factory defaults for
// ignored_error_categories: excluded from error_rate / health scoring only.
// Operators can clear or extend via admin config.
var DefaultChannelMonitorV2IgnoredErrorCategories = []string{
	"authentication",
	"client_cancelled",
	"content_policy",
	"context_limit",
	"group_access",
	"model_unsupported",
	"not_found",
	"quota_or_balance",
}

func DefaultChannelMonitorV2HealthThresholds() ChannelMonitorV2HealthThresholds {
	return ChannelMonitorV2HealthThresholds{
		MinimumSample:     50,
		WarningErrorRate:  0.05,
		CriticalErrorRate: 0.20,
		TargetTTFTMs:      3000,
		WarningTTFTMs:     3000,
		CriticalTTFTMs:    10000,
		// A zero/zero cache threshold means cache misses do not affect health
		// until an operator explicitly configures cache scoring.
		WarningCacheRate:  0,
		CriticalCacheRate: 0,
		ErrorWeight:       0.60,
		TTFTWeight:        0.20,
		CacheWeight:       0.20,
	}
}

func NormalizeChannelMonitorV2HealthThresholds(in ChannelMonitorV2HealthThresholds) ChannelMonitorV2HealthThresholds {
	def := DefaultChannelMonitorV2HealthThresholds()
	if in.MinimumSample <= 0 {
		in.MinimumSample = def.MinimumSample
	}
	if in.MinimumSample < 1 {
		in.MinimumSample = 1
	}
	if in.MinimumSample > 10000 {
		in.MinimumSample = 10000
	}
	if in.WarningErrorRate <= 0 {
		in.WarningErrorRate = def.WarningErrorRate
	}
	if in.CriticalErrorRate <= 0 {
		in.CriticalErrorRate = def.CriticalErrorRate
	}
	if in.CriticalErrorRate < in.WarningErrorRate {
		in.CriticalErrorRate = in.WarningErrorRate
	}
	if in.TargetTTFTMs <= 0 {
		in.TargetTTFTMs = def.TargetTTFTMs
	}
	if in.WarningTTFTMs <= 0 {
		in.WarningTTFTMs = def.WarningTTFTMs
	}
	if in.WarningTTFTMs < in.TargetTTFTMs {
		in.WarningTTFTMs = in.TargetTTFTMs + 1
	}
	if in.CriticalTTFTMs <= 0 {
		in.CriticalTTFTMs = def.CriticalTTFTMs
	}
	if in.CriticalTTFTMs < in.WarningTTFTMs {
		in.CriticalTTFTMs = in.WarningTTFTMs
	}
	if in.WarningCacheRate < 0 {
		in.WarningCacheRate = 0
	}
	if in.CriticalCacheRate < 0 {
		in.CriticalCacheRate = 0
	}
	if in.WarningCacheRate > 1 {
		in.WarningCacheRate = 1
	}
	if in.CriticalCacheRate > 1 {
		in.CriticalCacheRate = 1
	}
	if in.CriticalCacheRate > in.WarningCacheRate {
		in.CriticalCacheRate = in.WarningCacheRate
	}
	if in.ErrorWeight <= 0 && in.TTFTWeight <= 0 && in.CacheWeight <= 0 {
		in.ErrorWeight, in.TTFTWeight, in.CacheWeight = def.ErrorWeight, def.TTFTWeight, def.CacheWeight
	}
	return in
}

func normalizeChannelMonitorV2IgnoredCategories(values []string) []string {
	allowed := make(map[string]struct{}, len(ChannelMonitorV2ErrorCategories))
	for _, c := range ChannelMonitorV2ErrorCategories {
		allowed[c] = struct{}{}
	}
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.ToLower(strings.TrimSpace(value))
		if value == "" {
			continue
		}
		if _, ok := allowed[value]; !ok {
			// Unknown labels are dropped so a typo cannot silently create a new category.
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

// ChannelMonitorV2IgnoredCategorySet returns a set for O(1) membership checks.
func ChannelMonitorV2IgnoredCategorySet(cfg ChannelMonitorV2Config) map[string]struct{} {
	set := make(map[string]struct{}, len(cfg.IgnoredErrorCategories))
	for _, c := range cfg.IgnoredErrorCategories {
		set[c] = struct{}{}
	}
	return set
}

func normalizeStringSet(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	sort.Strings(out)
	return out
}

func normalizeInt64Set(values []int64) []int64 {
	seen := make(map[int64]struct{}, len(values))
	out := make([]int64, 0, len(values))
	for _, value := range values {
		if value <= 0 {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func normalizeChannelMonitorV2GroupIDs(values []int64) ([]int64, error) {
	seen := make(map[int64]struct{}, len(values))
	out := make([]int64, 0, len(values))
	for _, value := range values {
		if value <= 0 {
			return nil, fmt.Errorf("%w: group_ids must be positive", ErrChannelMonitorV2InvalidConfig)
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		out = append(out, value)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out, nil
}

func ChannelMonitorV2HealthFor(metrics ChannelMonitorV2Metric) ChannelMonitorV2Health {
	return ChannelMonitorV2HealthForWithThresholds(metrics, DefaultChannelMonitorV2HealthThresholds())
}

func ChannelMonitorV2HealthForWithThresholds(metrics ChannelMonitorV2Metric, thresholds ChannelMonitorV2HealthThresholds) ChannelMonitorV2Health {
	thresholds = NormalizeChannelMonitorV2HealthThresholds(thresholds)
	result := ChannelMonitorV2Health{
		Overall: "unknown", ErrorRate: "unknown", TTFT: "unknown", Cache: "unknown",
		MinimumSample: thresholds.MinimumSample, Thresholds: thresholds,
	}
	// 没有请求样本时不拿延迟或缓存把渠道标成健康。
	if metrics.RequestCount < result.MinimumSample {
		return result
	}

	type scored struct {
		score  float64
		weight float64
		band   string
	}
	parts := make([]scored, 0, 3)

	if metrics.RequestCount >= result.MinimumSample {
		s := errorRateScore(metrics.ErrorRate, thresholds.CriticalErrorRate)
		result.ErrorRateScore = &s
		result.ErrorRate = healthBand(metrics.ErrorRate, thresholds.WarningErrorRate, thresholds.CriticalErrorRate)
		parts = append(parts, scored{score: s, weight: thresholds.ErrorWeight, band: result.ErrorRate})
	}
	// Blend P50 and P95 TTFT scores when both are present so tail-latency
	// explosions (P95 > 30s / > 60s) cannot hide behind an acceptable P50.
	if metrics.TTFT.SampleCount >= result.MinimumSample {
		p50 := metrics.TTFT.P50Ms
		p95 := metrics.TTFT.P95Ms
		if p50 != nil || p95 != nil {
			var s float64
			var band string
			if p50 != nil && p95 != nil {
				s50 := ttftP50Score(float64(*p50), float64(thresholds.TargetTTFTMs), float64(thresholds.CriticalTTFTMs))
				s95 := ttftP95Score(float64(*p95), float64(thresholds.TargetTTFTMs), float64(thresholds.CriticalTTFTMs))
				s = 0.5*s50 + 0.5*s95
				band = healthBand(float64(*p50), float64(thresholds.WarningTTFTMs), float64(thresholds.CriticalTTFTMs))
			} else if p50 != nil {
				s = ttftP50Score(float64(*p50), float64(thresholds.TargetTTFTMs), float64(thresholds.CriticalTTFTMs))
				band = healthBand(float64(*p50), float64(thresholds.WarningTTFTMs), float64(thresholds.CriticalTTFTMs))
			} else {
				s = ttftP95Score(float64(*p95), float64(thresholds.TargetTTFTMs), float64(thresholds.CriticalTTFTMs))
				band = healthBand(float64(*p95), float64(thresholds.WarningTTFTMs), float64(thresholds.CriticalTTFTMs))
			}
			if p95 != nil {
				if *p95 >= channelMonitorV2TTFTP95CriticalMs {
					if s > channelMonitorV2TTFTP95CriticalTTFTScoreCap {
						s = channelMonitorV2TTFTP95CriticalTTFTScoreCap
					}
					band = "critical"
				} else if *p95 >= channelMonitorV2TTFTP95WarningMs {
					if s > channelMonitorV2TTFTP95WarningTTFTScoreCap {
						s = channelMonitorV2TTFTP95WarningTTFTScoreCap
					}
					if band == "healthy" {
						band = "warning"
					}
				}
			}
			result.TTFTScore = &s
			result.TTFT = band
			parts = append(parts, scored{score: s, weight: thresholds.TTFTWeight, band: result.TTFT})
		}
	}
	cacheScoringEnabled := thresholds.WarningCacheRate > 0 || thresholds.CriticalCacheRate > 0
	// Cache: need a meaningful denominator; higher rate is better.
	if metrics.CacheRateDenominator >= result.MinimumSample {
		s := cacheRateScore(metrics.CacheRate)
		if !cacheScoringEnabled {
			// A zero/zero cache threshold means "do not score cache": keep display
			// fields neutral without inflating the weighted denominator with a free 100.
			s = 100
		}
		result.CacheScore = &s
		// Invert for healthBand (lower is worse): use (1 - rate) against warning/critical floors.
		result.Cache = cacheRateBand(metrics.CacheRate, thresholds.WarningCacheRate, thresholds.CriticalCacheRate)
		if cacheScoringEnabled {
			parts = append(parts, scored{score: s, weight: thresholds.CacheWeight, band: result.Cache})
		}
	}

	if len(parts) == 0 {
		return result
	}
	var weightSum, scoreSum float64
	for _, p := range parts {
		weightSum += p.weight
		scoreSum += p.weight * p.score
	}
	if weightSum <= 0 {
		return result
	}
	overall := scoreSum / weightSum
	result.Score = &overall
	result.Overall = scoreBand(overall)
	// Hard P95 TTFT degradation caps: prevent routes with severe tail latency
	// (>=30s warning, >=60s critical, matching histogram upper bounds) from
	// appearing green/healthy despite low P50.
	if metrics.TTFT.SampleCount >= result.MinimumSample && metrics.TTFT.P95Ms != nil {
		if *metrics.TTFT.P95Ms >= channelMonitorV2TTFTP95CriticalMs {
			if overall > channelMonitorV2TTFTP95CriticalOverallCap {
				overall = channelMonitorV2TTFTP95CriticalOverallCap
			}
			result.Overall = "critical"
		} else if *metrics.TTFT.P95Ms >= channelMonitorV2TTFTP95WarningMs {
			if overall > channelMonitorV2TTFTP95WarningOverallCap {
				overall = channelMonitorV2TTFTP95WarningOverallCap
			}
			if result.Overall == "healthy" {
				result.Overall = "warning"
			}
		}
	}
	if result.TTFT == "critical" && result.Overall == "healthy" {
		if overall > channelMonitorV2TTFTP95WarningOverallCap {
			overall = channelMonitorV2TTFTP95WarningOverallCap
		}
		result.Overall = "warning"
	}
	// 缓存率低于 30% 时，这个分组实际已经不可用：即使请求都成功，
	// 也把整体状态压成 critical，让卡片直接显示红色。
	if cacheScoringEnabled && metrics.CacheRateDenominator >= result.MinimumSample && metrics.CacheRate < 0.30 {
		result.Overall = "critical"
		result.Cache = "critical"
	}
	return result
}

// errorRateScore maps error rate to 0–100. 0% → 100; at/above critical → 0 (linear).
func errorRateScore(errorRate, critical float64) float64 {
	if critical <= 0 {
		critical = 0.05
	}
	if errorRate <= 0 {
		return 100
	}
	if errorRate >= critical {
		return 0
	}
	return 100 * (1 - errorRate/critical)
}

const (
	channelMonitorV2TTFTP95WarningMs            = 30000
	channelMonitorV2TTFTP95CriticalMs           = 60000
	channelMonitorV2TTFTP95WarningTTFTScoreCap  = 50.0
	channelMonitorV2TTFTP95CriticalTTFTScoreCap = 15.0
	channelMonitorV2TTFTP95WarningOverallCap    = 75.0
	channelMonitorV2TTFTP95CriticalOverallCap   = 45.0
)

// ttftP95Score maps TTFT p95 ms to 0–100.
// Target scales with p50 target (at least 10s so normal p95<=10s scores 100);
// reaches 0 at/above the 60s severe cap.
func ttftP95Score(p95Ms, targetMs, criticalMs float64) float64 {
	if targetMs <= 0 {
		targetMs = 2500
	}
	p95Target := targetMs * 4
	if p95Target < 10000 {
		p95Target = 10000
	}
	p95Critical := float64(channelMonitorV2TTFTP95CriticalMs)
	if criticalMs > 0 && criticalMs*5 > p95Critical {
		p95Critical = criticalMs * 5
	}
	if p95Critical <= p95Target {
		p95Critical = p95Target * 2
	}
	if p95Ms <= p95Target {
		return 100
	}
	if p95Ms >= p95Critical {
		return 0
	}
	return 100 * (1 - (p95Ms-p95Target)/(p95Critical-p95Target))
}

// ttftP50Score maps TTFT p50 ms to 0–100.
// At/below target → 100; at/above critical → 0; linear in between.
func ttftP50Score(p50Ms, targetMs, criticalMs float64) float64 {
	if targetMs <= 0 {
		targetMs = 2500
	}
	if criticalMs <= targetMs {
		criticalMs = targetMs * 2.4
	}
	if p50Ms <= targetMs {
		return 100
	}
	if p50Ms >= criticalMs {
		return 0
	}
	return 100 * (1 - (p50Ms-targetMs)/(criticalMs-targetMs))
}

// cacheRateScore maps cache hit rate to 0–100 (higher is better, linear).
func cacheRateScore(cacheRate float64) float64 {
	if cacheRate <= 0 {
		return 0
	}
	if cacheRate >= 1 {
		return 100
	}
	return 100 * cacheRate
}

// cacheRateBand: below critical → critical; below warning → warning; else healthy.
func cacheRateBand(cacheRate, warning, critical float64) string {
	if cacheRate < critical {
		return "critical"
	}
	if cacheRate < warning {
		return "warning"
	}
	return "healthy"
}

// scoreBand maps continuous 0–100 scores to coarse labels for legacy consumers.
func scoreBand(score float64) string {
	switch {
	case score >= 80:
		return "healthy"
	case score >= 50:
		return "warning"
	default:
		return "critical"
	}
}

func healthBand(value, warning, critical float64) string {
	if value >= critical {
		return "critical"
	}
	if value >= warning {
		return "warning"
	}
	return "healthy"
}

// QualityEvents returns one group's verdict-bearing degradation history for
// the user-facing channel page. The caller has already restricted the group to
// what the viewer may see; only success/degraded runs are ever exposed.
func (s *ChannelMonitorV2Service) QualityEvents(ctx context.Context, groupID int64, limit int) ([]*GroupQualityEvent, error) {
	if s == nil || s.quality == nil {
		return nil, errors.New("quality check service unavailable")
	}
	normalizedLimit := limit
	if normalizedLimit <= 0 {
		normalizedLimit = 30
	} else if normalizedLimit > 100 {
		normalizedLimit = 100
	}
	key := strconv.FormatInt(groupID, 10) + "|" + strconv.Itoa(normalizedLimit)
	return channelMonitorV2LoadCachedWithTTL(ctx, s, &s.qualityEventsCache, key, cloneGroupQualityEvents, func(loadCtx context.Context) ([]*GroupQualityEvent, time.Duration, error) {
		events, err := s.quality.ListGroupEvents(loadCtx, groupID, normalizedLimit)
		if err != nil {
			return nil, 0, err
		}
		return events, channelMonitorV2QualityEventsCacheTTL, nil
	})
}

func cloneGroupQualityEvents(in []*GroupQualityEvent) []*GroupQualityEvent {
	if in == nil {
		return nil
	}
	out := make([]*GroupQualityEvent, len(in))
	for i, ev := range in {
		if ev == nil {
			continue
		}
		cp := *ev
		if ev.AuditSummary != nil {
			sum := *ev.AuditSummary
			sum.Score = cloneFloat64Ptr(ev.AuditSummary.Score)
			if ev.AuditSummary.Sections != nil {
				sections := make([]ChanshuiPublicSection, len(ev.AuditSummary.Sections))
				for j, sec := range ev.AuditSummary.Sections {
					sec.Score = cloneFloat64Ptr(sec.Score)
					sections[j] = sec
				}
				sum.Sections = sections
			}
			cp.AuditSummary = &sum
		}
		out[i] = &cp
	}
	return out
}

// QualityArtwork returns one probe's stored artwork, scoped to its group.
func (s *ChannelMonitorV2Service) QualityArtwork(ctx context.Context, groupID, resultID int64) (string, error) {
	if s == nil || s.quality == nil {
		return "", errors.New("quality check service unavailable")
	}
	return s.quality.GetGroupEventArtwork(ctx, groupID, resultID)
}

func channelMonitorV2LoadCached[T any](
	ctx context.Context,
	s *ChannelMonitorV2Service,
	key string,
	cloneFn func(T) T,
	loadFn func(context.Context) (T, error),
) (T, error) {
	return channelMonitorV2LoadCachedFrom(ctx, s, &s.readCache, key, cloneFn, func(loadCtx context.Context) (T, bool, error) {
		val, err := loadFn(loadCtx)
		return val, err == nil, err
	})
}

func channelMonitorV2LoadCachedFrom[T any](
	ctx context.Context,
	s *ChannelMonitorV2Service,
	cache *channelMonitorV2ReadCache,
	key string,
	cloneFn func(T) T,
	loadFn func(context.Context) (T, bool, error),
) (T, error) {
	return channelMonitorV2LoadCachedWithTTL(ctx, s, cache, key, cloneFn, func(loadCtx context.Context) (T, time.Duration, error) {
		val, cacheable, err := loadFn(loadCtx)
		if err != nil || !cacheable {
			return val, 0, err
		}
		return val, s.cacheTTL(), nil
	})
}

func channelMonitorV2LoadCachedWithTTL[T any](
	ctx context.Context,
	s *ChannelMonitorV2Service,
	cache *channelMonitorV2ReadCache,
	key string,
	cloneFn func(T) T,
	loadFn func(context.Context) (T, time.Duration, error),
) (T, error) {
	var zero T
	if err := ctx.Err(); err != nil {
		return zero, err
	}
	if s.cacheTTL() <= 0 || cache == nil {
		val, _, err := loadFn(ctx)
		return val, err
	}
	if cached, ok := cache.get(key, s.clock()); ok {
		if val, ok := cached.(T); ok {
			return cloneFn(val), nil
		}
	}
	ch := cache.sf.DoChan(key, func() (any, error) {
		if cached, ok := cache.get(key, s.clock()); ok {
			if val, ok := cached.(T); ok {
				return cloneFn(val), nil
			}
		}
		loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), channelMonitorV2ReadCacheLoadTimeout)
		defer cancel()
		val, entryTTL, err := loadFn(loadCtx)
		if err != nil {
			return nil, err
		}
		if entryTTL > 0 {
			// 缓存内始终存放深拷贝副本，确保后续原地脱敏/分站改名绝不污染缓存。
			cache.set(key, cloneFn(val), s.clock(), entryTTL)
		}
		return val, nil
	})
	select {
	case <-ctx.Done():
		return zero, ctx.Err()
	case res := <-ch:
		if res.Err != nil {
			return zero, res.Err
		}
		val, ok := res.Val.(T)
		if !ok {
			return zero, nil
		}
		if res.Shared {
			return cloneFn(val), nil
		}
		return val, nil
	}
}

// buildChannelMonitorV2DimensionsCacheKey mirrors repo.GetDimensions scope semantics:
//  1. When RestrictGroups is set and the full picker intersection is empty, GetDimensions
//     short-circuits to an empty catalog -> keep a dedicated empty-scope key.
//  2. Otherwise GetDimensions clears multi-select picker filters (Platforms/GroupIDs/Models)
//     and queries by (RestrictGroups, AllowedGroupIDs ∩ cfg.GroupIDs), so the cache key MUST
//     reflect the viewer's allowed scope rather than the picker intersection (preventing
//     cross-viewer private group leakage when two restricted viewers share a picker selection).
func buildChannelMonitorV2DimensionsCacheKey(filter ChannelMonitorV2Filter, cfg ChannelMonitorV2Config) string {
	if filter.RestrictGroups {
		if _, restrictedEmpty := channelMonitorV2CanonicalScopedGroups(filter, cfg); restrictedEmpty {
			emptyFilter := ChannelMonitorV2Filter{
				RestrictGroups:          true,
				SubsiteID:               filter.SubsiteID,
				BypassGlobalGroupFilter: filter.BypassGlobalGroupFilter,
				BypassGlobalEnabled:     filter.BypassGlobalEnabled,
				AllowedPlatforms:        filter.AllowedPlatforms,
				ExtraAllowedPlatforms:   filter.ExtraAllowedPlatforms,
				Start:                   filter.Start,
				End:                     filter.End,
				Bucket:                  filter.Bucket,
			}
			return buildChannelMonitorV2CacheKey("dimensions", false, emptyFilter, cfg, "", 0)
		}
	}
	catalogFilter := ChannelMonitorV2Filter{
		RestrictGroups:          filter.RestrictGroups,
		AllowedGroupIDs:         filter.AllowedGroupIDs,
		ExtraAllowedGroupIDs:    filter.ExtraAllowedGroupIDs,
		ExtraAllowedPlatforms:   filter.ExtraAllowedPlatforms,
		SubsiteID:               filter.SubsiteID,
		BypassGlobalGroupFilter: filter.BypassGlobalGroupFilter,
		BypassGlobalEnabled:     filter.BypassGlobalEnabled,
		AllowedPlatforms:        filter.AllowedPlatforms,
		Start:                   filter.Start,
		End:                     filter.End,
		Bucket:                  filter.Bucket,
	}
	return buildChannelMonitorV2CacheKey("dimensions", false, catalogFilter, cfg, "", 0)
}

func intersectSortedInt64(a, b []int64) []int64 {
	if len(a) == 0 || len(b) == 0 {
		return nil
	}
	out := make([]int64, 0, min(len(a), len(b)))
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		switch {
		case a[i] < b[j]:
			i++
		case a[i] > b[j]:
			j++
		default:
			out = append(out, a[i])
			i++
			j++
		}
	}
	return out
}

func unionSortedInt64(a, b []int64) []int64 {
	if len(a) == 0 {
		return b
	}
	if len(b) == 0 {
		return a
	}
	merged := make([]int64, 0, len(a)+len(b))
	merged = append(merged, a...)
	merged = append(merged, b...)
	return normalizeInt64Set(merged)
}

func channelMonitorV2CanonicalScopedGroups(filter ChannelMonitorV2Filter, cfg ChannelMonitorV2Config) ([]int64, bool) {
	var groups []int64
	if !filter.BypassGlobalGroupFilter {
		groups = normalizeInt64Set(cfg.GroupIDs)
	}
	if filter.RestrictGroups {
		allowed := normalizeInt64Set(filter.AllowedGroupIDs)
		if len(groups) > 0 {
			groups = intersectSortedInt64(groups, allowed)
		} else {
			groups = allowed
		}
		if filter.SubsiteID != nil && *filter.SubsiteID > 0 && len(filter.ExtraAllowedGroupIDs) > 0 {
			groups = unionSortedInt64(groups, normalizeInt64Set(filter.ExtraAllowedGroupIDs))
		}
		if len(groups) == 0 {
			return nil, true
		}
	}
	if len(filter.GroupIDs) > 0 {
		requested := normalizeInt64Set(filter.GroupIDs)
		if len(groups) > 0 {
			groups = intersectSortedInt64(groups, requested)
		} else {
			groups = requested
		}
		if len(groups) == 0 {
			return nil, true
		}
	}
	return groups, false
}

func buildChannelMonitorV2CacheKey(
	method string,
	admin bool,
	filter ChannelMonitorV2Filter,
	cfg ChannelMonitorV2Config,
	groupBy ChannelMonitorV2GroupBy,
	viewerID int64,
) string {
	scopedGroups, emptyScope := channelMonitorV2CanonicalScopedGroups(filter, cfg)
	platforms := normalizeStringSet(filter.Platforms)
	models := normalizeStringSet(filter.Models)
	buf := make([]byte, 0, 144)
	buf = append(buf, method...)
	buf = append(buf, '|')
	if admin {
		buf = append(buf, '1')
	} else {
		buf = append(buf, '0')
	}
	buf = append(buf, '|')
	if filter.RestrictGroups {
		buf = append(buf, '1')
	} else {
		buf = append(buf, '0')
	}
	buf = append(buf, '|')
	if emptyScope {
		buf = append(buf, '1')
	} else {
		buf = append(buf, '0')
	}
	buf = append(buf, "|bg:"...)
	if filter.BypassGlobalGroupFilter {
		buf = append(buf, '1')
	} else {
		buf = append(buf, '0')
	}
	buf = append(buf, "|be:"...)
	if filter.BypassGlobalEnabled {
		buf = append(buf, '1')
	} else {
		buf = append(buf, '0')
	}
	buf = append(buf, "|sub:"...)
	if filter.SubsiteID != nil && *filter.SubsiteID > 0 {
		buf = strconv.AppendInt(buf, *filter.SubsiteID, 10)
	} else {
		buf = append(buf, '0')
	}
	buf = append(buf, "|ap:"...)
	if filter.BypassGlobalEnabled {
		for _, p := range normalizeStringSet(filter.AllowedPlatforms) {
			buf = strconv.AppendInt(buf, int64(len(p)), 10)
			buf = append(buf, ':')
			buf = append(buf, p...)
			buf = append(buf, ';')
		}
	}
	if len(filter.ExtraAllowedGroupIDs) > 0 && filter.SubsiteID != nil && *filter.SubsiteID > 0 {
		buf = append(buf, "|eg:"...)
		for _, id := range normalizeInt64Set(filter.ExtraAllowedGroupIDs) {
			buf = strconv.AppendInt(buf, id, 10)
			buf = append(buf, ',')
		}
	}
	if len(filter.ExtraAllowedPlatforms) > 0 && filter.SubsiteID != nil && *filter.SubsiteID > 0 {
		buf = append(buf, "|ep:"...)
		for _, p := range normalizeStringSet(filter.ExtraAllowedPlatforms) {
			buf = strconv.AppendInt(buf, int64(len(p)), 10)
			buf = append(buf, ':')
			buf = append(buf, p...)
			buf = append(buf, ';')
		}
	}
	buf = append(buf, '|')
	buf = strconv.AppendInt(buf, int64(cfg.Version), 10)
	buf = append(buf, '|')
	buf = strconv.AppendInt(buf, filter.Start.UTC().UnixNano(), 10)
	buf = append(buf, '|')
	buf = strconv.AppendInt(buf, filter.End.UTC().UnixNano(), 10)
	buf = append(buf, '|')
	buf = strconv.AppendInt(buf, int64(filter.Bucket), 10)
	buf = append(buf, '|')
	buf = append(buf, groupBy...)
	buf = append(buf, '|')
	buf = strconv.AppendInt(buf, viewerID, 10)
	buf = append(buf, "|g:"...)
	for i, id := range scopedGroups {
		if i > 0 {
			buf = append(buf, ',')
		}
		buf = strconv.AppendInt(buf, id, 10)
	}
	buf = append(buf, "|p:"...)
	for _, p := range platforms {
		buf = strconv.AppendInt(buf, int64(len(p)), 10)
		buf = append(buf, ':')
		buf = append(buf, p...)
		buf = append(buf, ';')
	}
	buf = append(buf, "|m:"...)
	for _, m := range models {
		buf = strconv.AppendInt(buf, int64(len(m)), 10)
		buf = append(buf, ':')
		buf = append(buf, m...)
		buf = append(buf, ';')
	}
	return string(buf)
}

func cloneChannelMonitorV2StringSlice(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func cloneChannelMonitorV2Int64Slice(in []int64) []int64 {
	if in == nil {
		return nil
	}
	out := make([]int64, len(in))
	copy(out, in)
	return out
}

func cloneChannelMonitorV2Latency(in ChannelMonitorV2Latency) ChannelMonitorV2Latency {
	in.P50Ms = cloneInt64Ptr(in.P50Ms)
	in.P90Ms = cloneInt64Ptr(in.P90Ms)
	in.P95Ms = cloneInt64Ptr(in.P95Ms)
	in.AvgMs = cloneFloat64Ptr(in.AvgMs)
	return in
}

func cloneChannelMonitorV2Metric(in ChannelMonitorV2Metric) ChannelMonitorV2Metric {
	in.TTFT = cloneChannelMonitorV2Latency(in.TTFT)
	in.Duration = cloneChannelMonitorV2Latency(in.Duration)
	in.UpstreamAffectedRequests = cloneInt64Ptr(in.UpstreamAffectedRequests)
	in.UpstreamAttemptCount = cloneInt64Ptr(in.UpstreamAttemptCount)
	return in
}

func cloneChannelMonitorV2Health(in ChannelMonitorV2Health) ChannelMonitorV2Health {
	in.Score = cloneFloat64Ptr(in.Score)
	in.ErrorRateScore = cloneFloat64Ptr(in.ErrorRateScore)
	in.TTFTScore = cloneFloat64Ptr(in.TTFTScore)
	in.CacheScore = cloneFloat64Ptr(in.CacheScore)
	return in
}

func cloneChannelMonitorV2Coverage(in ChannelMonitorV2Coverage) ChannelMonitorV2Coverage {
	if in.Bootstrap != nil {
		cp := *in.Bootstrap
		in.Bootstrap = &cp
	}
	return in
}

func cloneChannelMonitorV2Config(in ChannelMonitorV2Config) ChannelMonitorV2Config {
	if in.Platforms != nil {
		platforms := make([]ChannelMonitorV2PlatformConfig, len(in.Platforms))
		for i := range in.Platforms {
			platforms[i] = in.Platforms[i]
			platforms[i].Models = cloneChannelMonitorV2StringSlice(in.Platforms[i].Models)
		}
		in.Platforms = platforms
	}
	in.GroupIDs = cloneChannelMonitorV2Int64Slice(in.GroupIDs)
	in.IgnoredErrorCategories = cloneChannelMonitorV2StringSlice(in.IgnoredErrorCategories)
	in.UpdatedBy = cloneInt64Ptr(in.UpdatedBy)
	return in
}

func cloneChannelMonitorV2TrendPoints(in []ChannelMonitorV2TrendPoint) []ChannelMonitorV2TrendPoint {
	if in == nil {
		return nil
	}
	out := make([]ChannelMonitorV2TrendPoint, len(in))
	for i := range in {
		out[i] = ChannelMonitorV2TrendPoint{
			BucketStart: in[i].BucketStart,
			Metrics:     cloneChannelMonitorV2Metric(in[i].Metrics),
			Health:      cloneChannelMonitorV2Health(in[i].Health),
		}
	}
	return out
}

func cloneChannelMonitorV2Snapshot(in *ChannelMonitorV2Snapshot) *ChannelMonitorV2Snapshot {
	if in == nil {
		return nil
	}
	return &ChannelMonitorV2Snapshot{
		Config:   cloneChannelMonitorV2Config(in.Config),
		Coverage: cloneChannelMonitorV2Coverage(in.Coverage),
		Metrics:  cloneChannelMonitorV2Metric(in.Metrics),
		Health:   cloneChannelMonitorV2Health(in.Health),
		Trend:    cloneChannelMonitorV2TrendPoints(in.Trend),
	}
}

func cloneChannelMonitorV2Dimensions(in *ChannelMonitorV2Dimensions) *ChannelMonitorV2Dimensions {
	if in == nil {
		return nil
	}
	out := &ChannelMonitorV2Dimensions{}
	if in.Platforms != nil {
		out.Platforms = make([]ChannelMonitorV2Dimension, len(in.Platforms))
		copy(out.Platforms, in.Platforms)
	}
	if in.Groups != nil {
		out.Groups = make([]ChannelMonitorV2GroupDimension, len(in.Groups))
		copy(out.Groups, in.Groups)
	}
	if in.Models != nil {
		out.Models = make([]ChannelMonitorV2Dimension, len(in.Models))
		copy(out.Models, in.Models)
	}
	return out
}

func cloneChannelMonitorV2ModelList(in *ChannelMonitorV2List[ChannelMonitorV2ModelRow]) *ChannelMonitorV2List[ChannelMonitorV2ModelRow] {
	if in == nil {
		return nil
	}
	out := &ChannelMonitorV2List[ChannelMonitorV2ModelRow]{
		Coverage: cloneChannelMonitorV2Coverage(in.Coverage),
	}
	if in.Items != nil {
		out.Items = make([]ChannelMonitorV2ModelRow, len(in.Items))
		for i := range in.Items {
			out.Items[i] = ChannelMonitorV2ModelRow{
				Platform: in.Items[i].Platform,
				Model:    in.Items[i].Model,
				Metrics:  cloneChannelMonitorV2Metric(in.Items[i].Metrics),
				Health:   cloneChannelMonitorV2Health(in.Items[i].Health),
			}
		}
	}
	return out
}

func cloneChannelMonitorV2Matrix(in *ChannelMonitorV2Matrix) *ChannelMonitorV2Matrix {
	if in == nil {
		return nil
	}
	out := &ChannelMonitorV2Matrix{
		GroupBy:  in.GroupBy,
		Coverage: cloneChannelMonitorV2Coverage(in.Coverage),
	}
	if in.Items != nil {
		out.Items = make([]ChannelMonitorV2MatrixRow, len(in.Items))
		for i := range in.Items {
			row := in.Items[i]
			var qualityBuckets []ChannelMonitorV2QualityBucket
			if row.QualityBuckets != nil {
				qualityBuckets = make([]ChannelMonitorV2QualityBucket, len(row.QualityBuckets))
				copy(qualityBuckets, row.QualityBuckets)
			}
			out.Items[i] = ChannelMonitorV2MatrixRow{
				Platform:       row.Platform,
				GroupID:        cloneInt64Ptr(row.GroupID),
				GroupName:      row.GroupName,
				Model:          row.Model,
				Metrics:        cloneChannelMonitorV2Metric(row.Metrics),
				Health:         cloneChannelMonitorV2Health(row.Health),
				Buckets:        cloneChannelMonitorV2TrendPoints(row.Buckets),
				QualityBuckets: qualityBuckets,
				QualityEnabled: row.QualityEnabled,
			}
		}
	}
	return out
}

func cloneChannelMonitorV2ErrorList(in *ChannelMonitorV2List[ChannelMonitorV2ErrorRow]) *ChannelMonitorV2List[ChannelMonitorV2ErrorRow] {
	if in == nil {
		return nil
	}
	out := &ChannelMonitorV2List[ChannelMonitorV2ErrorRow]{
		Coverage: cloneChannelMonitorV2Coverage(in.Coverage),
	}
	if in.Items != nil {
		out.Items = make([]ChannelMonitorV2ErrorRow, len(in.Items))
		for i := range in.Items {
			row := in.Items[i]
			if row.Details != nil {
				details := make([]ChannelMonitorV2ErrorDetail, len(row.Details))
				copy(details, row.Details)
				row.Details = details
			}
			out.Items[i] = row
		}
	}
	return out
}

func cloneChannelMonitorV2UserRow(row ChannelMonitorV2UserRow) ChannelMonitorV2UserRow {
	row.UserID = cloneInt64Ptr(row.UserID)
	row.Metrics = cloneChannelMonitorV2Metric(row.Metrics)
	return row
}

func cloneChannelMonitorV2UserList(in *ChannelMonitorV2List[ChannelMonitorV2UserRow]) *ChannelMonitorV2List[ChannelMonitorV2UserRow] {
	if in == nil {
		return nil
	}
	out := &ChannelMonitorV2List[ChannelMonitorV2UserRow]{
		Coverage: cloneChannelMonitorV2Coverage(in.Coverage),
	}
	if in.Items != nil {
		out.Items = make([]ChannelMonitorV2UserRow, len(in.Items))
		for i := range in.Items {
			out.Items[i] = cloneChannelMonitorV2UserRow(in.Items[i])
		}
	}
	return out
}
