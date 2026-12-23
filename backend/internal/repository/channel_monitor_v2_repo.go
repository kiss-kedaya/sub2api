package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

type channelMonitorV2Repository struct{ db *sql.DB }

func NewChannelMonitorV2Repository(db *sql.DB) service.ChannelMonitorV2Repository {
	return &channelMonitorV2Repository{db: db}
}

func (r *channelMonitorV2Repository) GetConfig(ctx context.Context) (*service.ChannelMonitorV2Config, error) {
	var cfg service.ChannelMonitorV2Config
	var platforms, thresholds []byte
	err := r.db.QueryRowContext(ctx, `
		SELECT version, enabled, refresh_interval_seconds, platforms, group_ids,
		       COALESCE(ignored_error_categories, '{}'),
		       COALESCE(health_thresholds, '{}'::jsonb),
		       updated_at, updated_by
		FROM channel_monitor_v2_config WHERE id = 1`).Scan(
		&cfg.Version, &cfg.Enabled, &cfg.RefreshIntervalSeconds, &platforms,
		pq.Array(&cfg.GroupIDs), pq.Array(&cfg.IgnoredErrorCategories),
		&thresholds,
		&cfg.UpdatedAt, &cfg.UpdatedBy,
	)
	if err != nil {
		return nil, fmt.Errorf("get channel monitor v2 config: %w", err)
	}
	if err := json.Unmarshal(platforms, &cfg.Platforms); err != nil {
		return nil, fmt.Errorf("decode channel monitor v2 platforms: %w", err)
	}
	if cfg.IgnoredErrorCategories == nil {
		cfg.IgnoredErrorCategories = []string{}
	}
	cfg.HealthThresholds = service.DefaultChannelMonitorV2HealthThresholds()
	if len(thresholds) > 0 {
		_ = json.Unmarshal(thresholds, &cfg.HealthThresholds)
	}
	cfg.HealthThresholds = service.NormalizeChannelMonitorV2HealthThresholds(cfg.HealthThresholds)
	return &cfg, nil
}

func (r *channelMonitorV2Repository) UpdateConfig(ctx context.Context, cfg service.ChannelMonitorV2Config, expectedVersion int) (*service.ChannelMonitorV2Config, error) {
	platforms, err := json.Marshal(cfg.Platforms)
	if err != nil {
		return nil, err
	}
	if cfg.IgnoredErrorCategories == nil {
		cfg.IgnoredErrorCategories = []string{}
	}
	cfg.HealthThresholds = service.NormalizeChannelMonitorV2HealthThresholds(cfg.HealthThresholds)
	thresholds, err := json.Marshal(cfg.HealthThresholds)
	if err != nil {
		return nil, err
	}
	var updated service.ChannelMonitorV2Config
	var raw, rawThresholds []byte
	err = r.db.QueryRowContext(ctx, `
		UPDATE channel_monitor_v2_config
		SET version = version + 1, enabled = $1, refresh_interval_seconds = $2,
		    platforms = $3, group_ids = $4, ignored_error_categories = $5,
		    health_thresholds = $6, updated_by = $7, updated_at = NOW()
		WHERE id = 1 AND version = $8
		RETURNING version, enabled, refresh_interval_seconds, platforms, group_ids,
		          COALESCE(ignored_error_categories, '{}'),
		          COALESCE(health_thresholds, '{}'::jsonb),
		          updated_at, updated_by`,
		cfg.Enabled, cfg.RefreshIntervalSeconds, platforms, pq.Array(cfg.GroupIDs),
		pq.Array(cfg.IgnoredErrorCategories), thresholds, cfg.UpdatedBy, expectedVersion,
	).Scan(&updated.Version, &updated.Enabled, &updated.RefreshIntervalSeconds, &raw,
		pq.Array(&updated.GroupIDs), pq.Array(&updated.IgnoredErrorCategories),
		&rawThresholds,
		&updated.UpdatedAt, &updated.UpdatedBy)
	if err == sql.ErrNoRows {
		return nil, service.ErrChannelMonitorV2ConfigConflict
	}
	if err != nil {
		return nil, fmt.Errorf("update channel monitor v2 config: %w", err)
	}
	if err := json.Unmarshal(raw, &updated.Platforms); err != nil {
		return nil, err
	}
	if updated.IgnoredErrorCategories == nil {
		updated.IgnoredErrorCategories = []string{}
	}
	updated.HealthThresholds = service.DefaultChannelMonitorV2HealthThresholds()
	_ = json.Unmarshal(rawThresholds, &updated.HealthThresholds)
	updated.HealthThresholds = service.NormalizeChannelMonitorV2HealthThresholds(updated.HealthThresholds)
	return &updated, nil
}

type channelMonitorV2Fact struct {
	BucketStart                                         time.Time
	Platform, GroupName, Model                          string
	GroupID                                             int64
	Success, Errors, UpstreamAffected, UpstreamAttempts int64
	Input, Output, CacheCreation, CacheRead             int64
	CacheFilteredRead, CacheFilteredTotal               int64
	TTFTSum, TTFTCount, DurationSum, DurationCount      int64
}

type channelMonitorV2HistogramRow struct {
	BucketStart             time.Time
	Platform, Model, Metric string
	GroupID, UserID         int64
	UpperBound              int64
	Count                   int64
}

type channelMonitorV2HistogramQuery struct {
	byBucket       bool
	withPlatform   bool
	withGroupID    bool
	withModel      bool
	withUserID     bool
	userIDs        []int64 // 空表示全局聚合（字面量 AND h.user_id = 0 命中迁移 355 部分索引）；非空表示 AND h.user_id > 0 AND h.user_id = ANY($n)（命中迁移 471 精简部分索引 idx_cmv2_hist_rollup_user_bucket_slim）
	requireGroupID bool    // true 时下推 AND h.group_id > 0
	metricFilter   string  // 空查全部；"ttft" 或 "duration" 时下推字面量 AND h.metric = '<metric>'
}

func channelMonitorV2ScopedConfig(filter service.ChannelMonitorV2Filter, cfg service.ChannelMonitorV2Config) service.ChannelMonitorV2Config {
	if !filter.BypassGlobalGroupFilter {
		return cfg
	}
	cfg.GroupIDs = nil
	cfg.UpdatedBy = nil
	if cfg.Platforms != nil {
		platforms := make([]service.ChannelMonitorV2PlatformConfig, len(cfg.Platforms))
		copy(platforms, cfg.Platforms)
		for i := range platforms {
			platforms[i].Models = nil
		}
		cfg.Platforms = platforms
	}
	return cfg
}

func (r *channelMonitorV2Repository) GetDimensions(ctx context.Context, filter service.ChannelMonitorV2Filter, cfg service.ChannelMonitorV2Config) (*service.ChannelMonitorV2Dimensions, error) {
	cfg = channelMonitorV2ScopedConfig(filter, cfg)
	// Evaluate catalog emptiness without the current platform picker so a stale
	// platform selection never blanks out the catalog options needed to recover.
	catalogScopeFilter := filter
	catalogScopeFilter.Platforms = nil
	if channelMonitorV2RestrictedGroupScopeEmpty(catalogScopeFilter, cfg) {
		return &service.ChannelMonitorV2Dimensions{
			Platforms: []service.ChannelMonitorV2Dimension{},
			Groups:    []service.ChannelMonitorV2GroupDimension{},
			Models:    []service.ChannelMonitorV2Dimension{},
		}, nil
	}
	coverage, err := r.loadCoverage(ctx, filter)
	if err != nil {
		return nil, err
	}
	// Catalog dimensions must stay independent of the currently selected
	// platform/group/model multi-select filters so pickers keep their full option set.
	// Time/coverage still come from the request filter; config scope (enabled platforms,
	// group allow-list, display-model collapse) still applies.
	catalogFilter := channelMonitorV2CatalogFilter(channelMonitorV2CommonCoverageFilter(filter, *coverage))
	scope := resolveChannelMonitorV2DualScope(catalogFilter, cfg)
	where, args, _ := channelMonitorV2WhereWithRollup(catalogFilter, cfg, "m")
	query := `SELECT m.platform, COALESCE(g.name, ''), lower(COALESCE(NULLIF(TRIM(g.platform), ''), 'unknown')), m.group_id, m.model,
	                 SUM(m.success_requests + m.error_requests)
	          FROM ` + channelMonitorV2MetricsTable(catalogFilter) + ` m
	          LEFT JOIN groups g ON g.id = NULLIF(m.group_id, 0) ` + where + `
	          GROUP BY m.platform, g.name, g.platform, m.group_id, m.model`
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	platformCounts := map[string]int64{}
	type modelValue struct {
		platform string
		count    int64
	}
	// Model dimensions are platform-scoped; identical names can represent
	// different upstream models and must not share counts.
	modelCounts := map[string]modelValue{}
	type groupValue struct {
		name     string
		platform string
		count    int64
	}
	groupCounts := map[int64]groupValue{}
	if !scope.hasExtra || scope.mainActive() {
		for _, platform := range channelMonitorV2EnabledPlatforms(cfg) {
			platformCounts[platform] += 0
			for _, p := range cfg.Platforms {
				if p.Platform != platform || len(p.Models) == 0 {
					continue
				}
				for _, model := range p.Models {
					modelCounts[platform+"\x00"+model] = modelValue{platform: platform, count: 0}
				}
			}
		}
	}
	if scope.hasExtra && scope.extraActive() {
		for _, platform := range scope.extraPlatforms {
			platformCounts[platform] += 0
		}
	}
	groupInfo, err := r.loadChannelMonitorV2GroupInfo(ctx, configuredChannelMonitorV2GroupIDs(catalogFilter, cfg))
	if err != nil {
		return nil, err
	}
	for groupID, info := range groupInfo {
		if scope.hasExtra {
			if scope.isExtraGroup(groupID) {
				if !scope.extraActive() || (info.platform != "" && !containsString(scope.extraPlatforms, info.platform)) {
					continue
				}
			} else {
				if !scope.mainActive() || (info.platform != "" && !containsString(scope.mainPlatforms, info.platform)) {
					continue
				}
			}
		}
		groupCounts[groupID] = groupValue{name: info.name, platform: info.platform, count: 0}
	}
	for rows.Next() {
		var platform, groupName, groupPlatform, model string
		var groupID, count int64
		if err := rows.Scan(&platform, &groupName, &groupPlatform, &groupID, &model, &count); err != nil {
			return nil, err
		}
		platformCounts[platform] += count
		displayModel := channelMonitorV2DisplayModelForGroup(catalogFilter, cfg, platform, groupID, model)
		modelKey := platform + "\x00" + displayModel
		currentModel := modelCounts[modelKey]
		currentModel.count += count
		if currentModel.platform == "" {
			currentModel.platform = platform
		}
		modelCounts[modelKey] = currentModel
		if groupID > 0 {
			current := groupCounts[groupID]
			current.name = groupName
			resolvedPlatform := strings.ToLower(strings.TrimSpace(groupPlatform))
			if resolvedPlatform == "" || resolvedPlatform == "unknown" || resolvedPlatform == service.PlatformComposite {
				if current.platform != "" && current.platform != "unknown" && current.platform != service.PlatformComposite {
					resolvedPlatform = current.platform
				} else if normMetricPlatform := strings.ToLower(strings.TrimSpace(platform)); normMetricPlatform != "" {
					resolvedPlatform = normMetricPlatform
				}
			}
			current.platform = resolvedPlatform
			current.count += count
			groupCounts[groupID] = current
		}
	}
	result := &service.ChannelMonitorV2Dimensions{
		Platforms: []service.ChannelMonitorV2Dimension{},
		Groups:    []service.ChannelMonitorV2GroupDimension{},
		Models:    []service.ChannelMonitorV2Dimension{},
	}
	for value, count := range platformCounts {
		result.Platforms = append(result.Platforms, service.ChannelMonitorV2Dimension{Value: value, Label: value, RequestCount: count})
	}
	for value, meta := range modelCounts {
		result.Models = append(result.Models, service.ChannelMonitorV2Dimension{Value: value, Label: channelMonitorV2ModelLabel(value), Platform: meta.platform, RequestCount: meta.count})
	}
	for id, value := range groupCounts {
		result.Groups = append(result.Groups, service.ChannelMonitorV2GroupDimension{ID: id, Name: value.name, Platform: value.platform, RequestCount: value.count})
	}
	sort.Slice(result.Platforms, func(i, j int) bool {
		if result.Platforms[i].RequestCount != result.Platforms[j].RequestCount {
			return result.Platforms[i].RequestCount > result.Platforms[j].RequestCount
		}
		return result.Platforms[i].Value < result.Platforms[j].Value
	})
	sort.Slice(result.Models, func(i, j int) bool {
		if result.Models[i].RequestCount != result.Models[j].RequestCount {
			return result.Models[i].RequestCount > result.Models[j].RequestCount
		}
		if result.Models[i].Platform != result.Models[j].Platform {
			return result.Models[i].Platform < result.Models[j].Platform
		}
		return result.Models[i].Value < result.Models[j].Value
	})
	sort.Slice(result.Groups, func(i, j int) bool {
		if result.Groups[i].RequestCount != result.Groups[j].RequestCount {
			return result.Groups[i].RequestCount > result.Groups[j].RequestCount
		}
		if result.Groups[i].Name != result.Groups[j].Name {
			return result.Groups[i].Name < result.Groups[j].Name
		}
		return result.Groups[i].ID < result.Groups[j].ID
	})
	return result, rows.Err()
}

func (r *channelMonitorV2Repository) GetSnapshot(ctx context.Context, filter service.ChannelMonitorV2Filter, cfg service.ChannelMonitorV2Config, admin bool) (*service.ChannelMonitorV2Snapshot, error) {
	return r.getSnapshotWithMode(ctx, filter, cfg, admin, canParallelizeWave6SQLDB(r.db))
}

func (r *channelMonitorV2Repository) getSnapshotWithMode(ctx context.Context, filter service.ChannelMonitorV2Filter, cfg service.ChannelMonitorV2Config, admin, parallel bool) (*service.ChannelMonitorV2Snapshot, error) {
	cfg = channelMonitorV2ScopedConfig(filter, cfg)
	if channelMonitorV2RestrictedGroupScopeEmpty(filter, cfg) {
		return &service.ChannelMonitorV2Snapshot{Trend: []service.ChannelMonitorV2TrendPoint{}}, nil
	}
	coverage, err := r.loadCoverage(ctx, filter)
	if err != nil {
		return nil, err
	}
	effectiveFilter := channelMonitorV2CommonCoverageFilter(filter, *coverage)
	needPlatformModel := len(filter.Models) > 0
	needGroupIDForModel := needPlatformModel && channelMonitorV2HasExtraSelfOp(filter)

	var (
		facts           []channelMonitorV2Fact
		histByBucket    = map[time.Time]*metricAccumulator{}
		histTotal       = newMetricAccumulator()
		ignoredByBucket map[time.Time]int64
		ignoredTotal    int64
	)
	if err := runWave6Tasks(ctx, parallel,
		func(taskCtx context.Context) error {
			var taskErr error
			facts, taskErr = r.loadFactsWithSpec(taskCtx, effectiveFilter, cfg, channelMonitorV2FactQuery{
				byBucket:     true,
				withPlatform: needPlatformModel,
				withGroupID:  needGroupIDForModel,
				withModel:    needPlatformModel,
			})
			return taskErr
		},
		func(taskCtx context.Context) error {
			return r.scanHistograms(taskCtx, effectiveFilter, cfg, channelMonitorV2HistogramQuery{
				byBucket:     true,
				withPlatform: needPlatformModel,
				withGroupID:  needGroupIDForModel,
				withModel:    needPlatformModel,
			}, func(hist channelMonitorV2HistogramRow) {
				if needPlatformModel && !channelMonitorV2ModelSelectedForGroup(filter, cfg, hist.Platform, hist.GroupID, hist.Model) {
					return
				}
				acc := histByBucket[hist.BucketStart]
				if acc == nil {
					acc = newMetricAccumulator()
					histByBucket[hist.BucketStart] = acc
				}
				acc.addHistogramSample(hist.Metric, hist.UpperBound, hist.Count)
				histTotal.addHistogramSample(hist.Metric, hist.UpperBound, hist.Count)
			})
		},
		func(taskCtx context.Context) error {
			var taskErr error
			// Category-level ignored errors adjust error_rate without dropping volume.
			ignoredByBucket, ignoredTotal, taskErr = r.loadIgnoredErrorCounts(taskCtx, effectiveFilter, cfg)
			if taskErr != nil {
				return fmt.Errorf("load ignored error counts: %w", taskErr)
			}
			return nil
		},
	); err != nil {
		return nil, err
	}

	byBucket := map[time.Time]*metricAccumulator{}
	total := newMetricAccumulator()
	for _, fact := range facts {
		if needPlatformModel && !channelMonitorV2ModelSelectedForGroup(filter, cfg, fact.Platform, fact.GroupID, fact.Model) {
			continue
		}
		bucket := fact.BucketStart
		acc := byBucket[bucket]
		if acc == nil {
			acc = newMetricAccumulator()
			byBucket[bucket] = acc
		}
		acc.addFact(fact)
		total.addFact(fact)
	}
	for bucket, hAcc := range histByBucket {
		if acc := byBucket[bucket]; acc != nil {
			acc.mergeHistograms(hAcc)
		}
	}
	total.mergeHistograms(histTotal)

	minutes := channelMonitorV2CoveredMinutes(filter, *coverage)
	metrics := total.metric(minutes, admin)
	applyIgnoredErrors(&metrics, ignoredTotal)
	if !admin {
		cfg.UpdatedBy = nil
	}
	result := &service.ChannelMonitorV2Snapshot{Config: cfg, Coverage: *coverage, Metrics: metrics, Health: service.ChannelMonitorV2HealthForWithThresholds(metrics, cfg.HealthThresholds), Trend: []service.ChannelMonitorV2TrendPoint{}}
	keys := make([]time.Time, 0, len(byBucket))
	for key := range byBucket {
		keys = append(keys, key)
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i].Before(keys[j]) })
	for _, bucket := range keys {
		m := byBucket[bucket].metric(filter.Bucket.Minutes(), admin)
		applyIgnoredErrors(&m, ignoredByBucket[bucket])
		result.Trend = append(result.Trend, service.ChannelMonitorV2TrendPoint{BucketStart: bucket, Metrics: m, Health: service.ChannelMonitorV2HealthForWithThresholds(m, cfg.HealthThresholds)})
	}
	return result, nil
}

func (r *channelMonitorV2Repository) GetModels(ctx context.Context, filter service.ChannelMonitorV2Filter, cfg service.ChannelMonitorV2Config, admin bool) (*service.ChannelMonitorV2List[service.ChannelMonitorV2ModelRow], error) {
	return r.getModelsWithMode(ctx, filter, cfg, admin, canParallelizeWave6SQLDB(r.db))
}

func (r *channelMonitorV2Repository) getModelsWithMode(ctx context.Context, filter service.ChannelMonitorV2Filter, cfg service.ChannelMonitorV2Config, admin, parallel bool) (*service.ChannelMonitorV2List[service.ChannelMonitorV2ModelRow], error) {
	cfg = channelMonitorV2ScopedConfig(filter, cfg)
	if channelMonitorV2RestrictedGroupScopeEmpty(filter, cfg) {
		return &service.ChannelMonitorV2List[service.ChannelMonitorV2ModelRow]{Items: []service.ChannelMonitorV2ModelRow{}}, nil
	}
	coverage, err := r.loadCoverage(ctx, filter)
	if err != nil {
		return nil, err
	}
	effectiveFilter := channelMonitorV2CommonCoverageFilter(filter, *coverage)
	scope := resolveChannelMonitorV2DualScope(filter, cfg)

	var (
		facts       []channelMonitorV2Fact
		histByKey   = map[string]*metricAccumulator{}
		ignoredByPM map[string]int64
	)
	if err := runWave6Tasks(ctx, parallel,
		func(taskCtx context.Context) error {
			var taskErr error
			facts, taskErr = r.loadFactsWithSpec(taskCtx, effectiveFilter, cfg, channelMonitorV2FactQuery{
				byBucket:     false,
				withPlatform: true,
				withGroupID:  scope.hasExtra,
				withModel:    true,
			})
			return taskErr
		},
		func(taskCtx context.Context) error {
			return r.scanHistograms(taskCtx, effectiveFilter, cfg, channelMonitorV2HistogramQuery{
				withPlatform: true,
				withGroupID:  scope.hasExtra,
				withModel:    true,
			}, func(h channelMonitorV2HistogramRow) {
				if !channelMonitorV2ModelSelectedForGroup(filter, cfg, h.Platform, h.GroupID, h.Model) {
					return
				}
				key := h.Platform + "\x00" + channelMonitorV2DisplayModelForGroup(filter, cfg, h.Platform, h.GroupID, h.Model)
				acc := histByKey[key]
				if acc == nil {
					acc = newMetricAccumulator()
					histByKey[key] = acc
				}
				acc.addHistogramSample(h.Metric, h.UpperBound, h.Count)
			})
		},
		func(taskCtx context.Context) error {
			var taskErr error
			// Per platform+model ignored counts for error_rate adjustment.
			ignoredByPM, _, taskErr = r.loadIgnoredErrorCountsByPlatformModel(taskCtx, effectiveFilter, cfg)
			if taskErr != nil {
				return fmt.Errorf("load ignored error counts by platform/model: %w", taskErr)
			}
			return nil
		},
	); err != nil {
		return nil, err
	}

	accs := map[string]*metricAccumulator{}
	if !scope.hasExtra || scope.mainActive() {
		for _, platform := range channelMonitorV2EnabledPlatforms(cfg) {
			if len(filter.Platforms) > 0 && !containsString(filter.Platforms, platform) {
				continue
			}
			models := configuredChannelMonitorV2Models(cfg, platform, filter)
			for _, model := range models {
				if model == "" {
					continue
				}
				key := platform + "\x00" + model
				if accs[key] == nil {
					accs[key] = newMetricAccumulator()
				}
			}
		}
	}
	for _, fact := range facts {
		if !channelMonitorV2ModelSelectedForGroup(filter, cfg, fact.Platform, fact.GroupID, fact.Model) {
			continue
		}
		model := channelMonitorV2DisplayModelForGroup(filter, cfg, fact.Platform, fact.GroupID, fact.Model)
		key := fact.Platform + "\x00" + model
		if accs[key] == nil {
			accs[key] = newMetricAccumulator()
		}
		accs[key].addFact(fact)
	}
	for key, hAcc := range histByKey {
		if acc := accs[key]; acc != nil {
			acc.mergeHistograms(hAcc)
		}
	}
	items := make([]service.ChannelMonitorV2ModelRow, 0, len(accs))
	minutes := channelMonitorV2CoveredMinutes(filter, *coverage)
	for key, acc := range accs {
		parts := strings.SplitN(key, "\x00", 2)
		metrics := acc.metric(minutes, admin)
		applyIgnoredErrors(&metrics, ignoredByPM[key])
		items = append(items, service.ChannelMonitorV2ModelRow{Platform: parts[0], Model: parts[1], Metrics: metrics, Health: service.ChannelMonitorV2HealthForWithThresholds(metrics, cfg.HealthThresholds)})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].Metrics.RequestCount != items[j].Metrics.RequestCount {
			return items[i].Metrics.RequestCount > items[j].Metrics.RequestCount
		}
		if items[i].Platform != items[j].Platform {
			return items[i].Platform < items[j].Platform
		}
		return items[i].Model < items[j].Model
	})
	return &service.ChannelMonitorV2List[service.ChannelMonitorV2ModelRow]{Coverage: *coverage, Items: items}, nil
}

type channelMonitorV2MatrixKey struct {
	platform, model string
	groupID         int64
}

type channelMonitorV2MatrixAccumulator struct {
	groupName string
	total     *metricAccumulator
	buckets   map[time.Time]*metricAccumulator
}

func (r *channelMonitorV2Repository) GetMatrix(ctx context.Context, filter service.ChannelMonitorV2Filter, cfg service.ChannelMonitorV2Config, groupBy service.ChannelMonitorV2GroupBy, admin bool) (*service.ChannelMonitorV2Matrix, error) {
	return r.getMatrixWithMode(ctx, filter, cfg, groupBy, admin, canParallelizeWave6SQLDB(r.db))
}

func (r *channelMonitorV2Repository) getMatrixWithMode(ctx context.Context, filter service.ChannelMonitorV2Filter, cfg service.ChannelMonitorV2Config, groupBy service.ChannelMonitorV2GroupBy, admin, parallel bool) (*service.ChannelMonitorV2Matrix, error) {
	cfg = channelMonitorV2ScopedConfig(filter, cfg)
	if channelMonitorV2RestrictedGroupScopeEmpty(filter, cfg) {
		return &service.ChannelMonitorV2Matrix{GroupBy: groupBy, Items: []service.ChannelMonitorV2MatrixRow{}}, nil
	}
	coverage, err := r.loadCoverage(ctx, filter)
	if err != nil {
		return nil, err
	}
	effectiveFilter := channelMonitorV2CommonCoverageFilter(filter, *coverage)
	needsGroup := groupBy == service.ChannelMonitorV2GroupByPlatformGroup || groupBy == service.ChannelMonitorV2GroupByPlatformGroupModel
	needsModel := len(filter.Models) > 0 || groupBy == service.ChannelMonitorV2GroupByPlatformModel || groupBy == service.ChannelMonitorV2GroupByPlatformGroupModel
	needsGroupID := needsGroup || (needsModel && channelMonitorV2HasExtraSelfOp(filter))

	var (
		facts              []channelMonitorV2Fact
		groupInfo          map[int64]channelMonitorV2GroupInfo
		histTotalByKey     = map[channelMonitorV2MatrixKey]*metricAccumulator{}
		histBucketByKey    = map[channelMonitorV2MatrixKey]map[time.Time]*metricAccumulator{}
		ignoredByDimBucket map[channelMonitorV2MatrixKey]map[time.Time]int64
		ignoredByDim       map[channelMonitorV2MatrixKey]int64
	)

	if err := runWave6Tasks(ctx, parallel,
		func(taskCtx context.Context) error {
			var taskErr error
			facts, taskErr = r.loadFactsWithSpec(taskCtx, effectiveFilter, cfg, channelMonitorV2FactQuery{
				byBucket:       true,
				withPlatform:   true,
				withGroup:      needsGroup,
				withGroupID:    needsGroupID,
				withModel:      needsModel,
				requireGroupID: needsGroup,
			})
			return taskErr
		},
		func(taskCtx context.Context) error {
			seedGroupIDs := configuredChannelMonitorV2GroupIDs(filter, cfg)
			// Empty config group list means all groups — load active groups so matrix seed
			// can materialize real platform/group rows (not bare platform placeholders).
			if len(seedGroupIDs) == 0 && !filter.RestrictGroups && needsGroup {
				allIDs, loadErr := r.listActiveGroupIDs(taskCtx)
				if loadErr != nil {
					return loadErr
				}
				seedGroupIDs = allIDs
			}
			var taskErr error
			groupInfo, taskErr = r.loadChannelMonitorV2GroupInfo(taskCtx, seedGroupIDs)
			return taskErr
		},
		func(taskCtx context.Context) error {
			return r.scanHistograms(taskCtx, effectiveFilter, cfg, channelMonitorV2HistogramQuery{
				byBucket:       true,
				withPlatform:   true,
				withGroupID:    needsGroupID,
				withModel:      needsModel,
				requireGroupID: needsGroup,
			}, func(histogram channelMonitorV2HistogramRow) {
				if needsModel && !channelMonitorV2ModelSelectedForGroup(filter, cfg, histogram.Platform, histogram.GroupID, histogram.Model) {
					return
				}
				if needsGroup && histogram.GroupID <= 0 {
					return
				}
				key := channelMonitorV2MatrixDimensionKeyForGroup(groupBy, filter, cfg, histogram.Platform, histogram.GroupID, histogram.Model)
				totalAcc := histTotalByKey[key]
				if totalAcc == nil {
					totalAcc = newMetricAccumulator()
					histTotalByKey[key] = totalAcc
				}
				totalAcc.addHistogramSample(histogram.Metric, histogram.UpperBound, histogram.Count)
				buckets := histBucketByKey[key]
				if buckets == nil {
					buckets = map[time.Time]*metricAccumulator{}
					histBucketByKey[key] = buckets
				}
				bucketAcc := buckets[histogram.BucketStart]
				if bucketAcc == nil {
					bucketAcc = newMetricAccumulator()
					buckets[histogram.BucketStart] = bucketAcc
				}
				bucketAcc.addHistogramSample(histogram.Metric, histogram.UpperBound, histogram.Count)
			})
		},
		func(taskCtx context.Context) error {
			var taskErr error
			ignoredByDimBucket, ignoredByDim, taskErr = r.loadIgnoredErrorCountsByMatrixKey(taskCtx, effectiveFilter, cfg, groupBy)
			if taskErr != nil {
				return fmt.Errorf("load ignored error counts by matrix key: %w", taskErr)
			}
			return nil
		},
	); err != nil {
		return nil, err
	}

	accs := seedChannelMonitorV2MatrixAccumulators(filter, cfg, groupBy, groupInfo)
	for _, fact := range facts {
		if !channelMonitorV2ModelSelectedForGroup(filter, cfg, fact.Platform, fact.GroupID, fact.Model) {
			continue
		}
		// platform_group dimensions require a real group; skip group_id=0 traffic rows.
		if needsGroup && fact.GroupID <= 0 {
			continue
		}
		key := channelMonitorV2MatrixDimensionKeyForGroup(groupBy, filter, cfg, fact.Platform, fact.GroupID, fact.Model)
		acc := accs[key]
		if acc == nil {
			acc = &channelMonitorV2MatrixAccumulator{total: newMetricAccumulator(), buckets: make(map[time.Time]*metricAccumulator)}
			accs[key] = acc
		}
		if key.groupID > 0 {
			acc.groupName = fact.GroupName
		}
		bucket := acc.buckets[fact.BucketStart]
		if bucket == nil {
			bucket = newMetricAccumulator()
			acc.buckets[fact.BucketStart] = bucket
		}
		acc.total.addFact(fact)
		bucket.addFact(fact)
	}
	for key, hTotal := range histTotalByKey {
		acc := accs[key]
		if acc == nil {
			continue
		}
		acc.total.mergeHistograms(hTotal)
		for bucketStart, hBucket := range histBucketByKey[key] {
			if bucket := acc.buckets[bucketStart]; bucket != nil {
				bucket.mergeHistograms(hBucket)
			}
		}
	}

	result := &service.ChannelMonitorV2Matrix{GroupBy: groupBy, Coverage: *coverage, Items: make([]service.ChannelMonitorV2MatrixRow, 0, len(accs))}
	minutes := channelMonitorV2CoveredMinutes(filter, *coverage)
	for key, acc := range accs {
		// platform_group views only emit rows with a real group_id.
		if needsGroup && key.groupID <= 0 {
			continue
		}
		metrics := acc.total.metric(minutes, admin)
		applyIgnoredErrors(&metrics, ignoredByDim[key])
		row := service.ChannelMonitorV2MatrixRow{Platform: key.platform, GroupName: acc.groupName, Model: key.model, Metrics: metrics, Health: service.ChannelMonitorV2HealthForWithThresholds(metrics, cfg.HealthThresholds), Buckets: []service.ChannelMonitorV2TrendPoint{}}
		if key.groupID > 0 {
			groupID := key.groupID
			row.GroupID = &groupID
		}
		bucketKeys := make([]time.Time, 0, len(acc.buckets))
		for bucket := range acc.buckets {
			bucketKeys = append(bucketKeys, bucket)
		}
		sort.Slice(bucketKeys, func(i, j int) bool { return bucketKeys[i].Before(bucketKeys[j]) })
		for _, bucketStart := range bucketKeys {
			bucketMetrics := acc.buckets[bucketStart].metric(filter.Bucket.Minutes(), admin)
			applyIgnoredErrors(&bucketMetrics, ignoredByDimBucket[key][bucketStart])
			row.Buckets = append(row.Buckets, service.ChannelMonitorV2TrendPoint{BucketStart: bucketStart, Metrics: bucketMetrics, Health: service.ChannelMonitorV2HealthForWithThresholds(bucketMetrics, cfg.HealthThresholds)})
		}
		result.Items = append(result.Items, row)
	}
	sort.Slice(result.Items, func(i, j int) bool {
		a, b := result.Items[i], result.Items[j]
		if a.Platform != b.Platform {
			return a.Platform < b.Platform
		}
		if a.GroupName != b.GroupName {
			return a.GroupName < b.GroupName
		}
		if a.GroupID != nil && b.GroupID != nil && *a.GroupID != *b.GroupID {
			return *a.GroupID < *b.GroupID
		}
		return a.Model < b.Model
	})
	return result, nil
}

// GetRouteQualityRows 供智能路由质量缓存使用：跳过时间分桶、groups 表连接、降智探针与 duration 直方图，
// 仅按 (platform, group_id, model) 汇总非零分组的请求量/成功率/缓存率及 ttft 分位数。
func (r *channelMonitorV2Repository) GetRouteQualityRows(ctx context.Context, filter service.ChannelMonitorV2Filter, cfg service.ChannelMonitorV2Config) ([]service.ChannelMonitorV2MatrixRow, error) {
	if channelMonitorV2RestrictedGroupScopeEmpty(filter, cfg) {
		return []service.ChannelMonitorV2MatrixRow{}, nil
	}
	coverage, err := r.loadCoverage(ctx, filter)
	if err != nil {
		return nil, err
	}
	effectiveFilter := channelMonitorV2CommonCoverageFilter(filter, *coverage)
	where, args, bucketSeconds := channelMonitorV2WhereWithRollup(effectiveFilter, cfg, "m")
	cacheFilteredExpr := "0::bigint,0::bigint"
	if bucketSeconds > 0 {
		cacheFilteredExpr = "SUM(COALESCE(m.cache_filtered_read_tokens,m.cache_read_tokens))::bigint,SUM(COALESCE(m.cache_filtered_total_tokens,m.input_tokens+m.cache_creation_tokens+m.cache_read_tokens))::bigint"
	}
	factQuery := `SELECT m.platform,m.group_id,m.model,` +
		`SUM(m.success_requests)::bigint,SUM(m.error_requests)::bigint,` +
		`SUM(m.input_tokens)::bigint,SUM(m.cache_creation_tokens)::bigint,SUM(m.cache_read_tokens)::bigint,` +
		cacheFilteredExpr + `,` +
		`SUM(m.ttft_sum_ms)::bigint,SUM(m.ttft_count)::bigint ` +
		`FROM ` + channelMonitorV2MetricsTable(effectiveFilter) + ` m ` + where + ` AND m.group_id > 0 ` +
		`GROUP BY m.platform,m.group_id,m.model`

	accs := map[channelMonitorV2MatrixKey]*metricAccumulator{}
	loadFacts := func(taskCtx context.Context) error {
		rows, queryErr := r.db.QueryContext(taskCtx, factQuery, args...)
		if queryErr != nil {
			return queryErr
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var f channelMonitorV2Fact
			if scanErr := rows.Scan(&f.Platform, &f.GroupID, &f.Model, &f.Success, &f.Errors, &f.Input, &f.CacheCreation, &f.CacheRead, &f.CacheFilteredRead, &f.CacheFilteredTotal, &f.TTFTSum, &f.TTFTCount); scanErr != nil {
				return scanErr
			}
			if f.GroupID <= 0 || !channelMonitorV2ModelSelected(filter, cfg, f.Platform, f.Model) {
				continue
			}
			key := channelMonitorV2MatrixDimensionKey(service.ChannelMonitorV2GroupByPlatformGroupModel, cfg, f.Platform, f.GroupID, f.Model)
			acc := accs[key]
			if acc == nil {
				acc = newMetricAccumulator()
				accs[key] = acc
			}
			acc.addFact(f)
		}
		return rows.Err()
	}

	histByKey := map[channelMonitorV2MatrixKey]*metricAccumulator{}
	loadHist := func(taskCtx context.Context) error {
		return r.scanHistograms(taskCtx, effectiveFilter, cfg, channelMonitorV2HistogramQuery{
			withPlatform:   true,
			withGroupID:    true,
			withModel:      true,
			requireGroupID: true,
			metricFilter:   "ttft",
		}, func(h channelMonitorV2HistogramRow) {
			if h.GroupID <= 0 || !channelMonitorV2ModelSelected(filter, cfg, h.Platform, h.Model) {
				return
			}
			key := channelMonitorV2MatrixDimensionKey(service.ChannelMonitorV2GroupByPlatformGroupModel, cfg, h.Platform, h.GroupID, h.Model)
			acc := histByKey[key]
			if acc == nil {
				acc = newMetricAccumulator()
				histByKey[key] = acc
			}
			acc.addHistogramSample(h.Metric, h.UpperBound, h.Count)
		})
	}

	if err := loadFacts(ctx); err != nil {
		return nil, err
	}
	if len(accs) == 0 {
		return []service.ChannelMonitorV2MatrixRow{}, nil
	}
	if err := loadHist(ctx); err != nil {
		return nil, err
	}
	for key, hAcc := range histByKey {
		if acc := accs[key]; acc != nil {
			acc.mergeHistograms(hAcc)
		}
	}

	minutes := channelMonitorV2CoveredMinutes(filter, *coverage)
	out := make([]service.ChannelMonitorV2MatrixRow, 0, len(accs))
	for key, acc := range accs {
		groupID := key.groupID
		out = append(out, service.ChannelMonitorV2MatrixRow{
			Platform: key.platform,
			GroupID:  &groupID,
			Model:    key.model,
			Metrics:  acc.metric(minutes, false),
		})
	}
	// Preserve deterministic (Platform, GroupID, Model) ordering matching GetMatrix so
	// downstream equal-sample tie-breaking in aggregateRouteQualityRows is stable.
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.Platform != b.Platform {
			return a.Platform < b.Platform
		}
		if a.GroupID != nil && b.GroupID != nil && *a.GroupID != *b.GroupID {
			return *a.GroupID < *b.GroupID
		}
		return a.Model < b.Model
	})
	return out, nil
}

func channelMonitorV2MatrixDimensionKey(groupBy service.ChannelMonitorV2GroupBy, cfg service.ChannelMonitorV2Config, platform string, groupID int64, model string) channelMonitorV2MatrixKey {
	key := channelMonitorV2MatrixKey{platform: platform}
	if groupBy == service.ChannelMonitorV2GroupByPlatformGroup || groupBy == service.ChannelMonitorV2GroupByPlatformGroupModel {
		key.groupID = groupID
	}
	if groupBy == service.ChannelMonitorV2GroupByPlatformModel || groupBy == service.ChannelMonitorV2GroupByPlatformGroupModel {
		key.model = channelMonitorV2DisplayModel(cfg, platform, model)
	}
	return key
}

func channelMonitorV2MatrixDimensionKeyForGroup(groupBy service.ChannelMonitorV2GroupBy, filter service.ChannelMonitorV2Filter, cfg service.ChannelMonitorV2Config, platform string, groupID int64, model string) channelMonitorV2MatrixKey {
	key := channelMonitorV2MatrixKey{platform: platform}
	if groupBy == service.ChannelMonitorV2GroupByPlatformGroup || groupBy == service.ChannelMonitorV2GroupByPlatformGroupModel {
		key.groupID = groupID
	}
	if groupBy == service.ChannelMonitorV2GroupByPlatformModel || groupBy == service.ChannelMonitorV2GroupByPlatformGroupModel {
		key.model = channelMonitorV2DisplayModelForGroup(filter, cfg, platform, groupID, model)
	}
	return key
}

func seedChannelMonitorV2MatrixAccumulators(filter service.ChannelMonitorV2Filter, cfg service.ChannelMonitorV2Config, groupBy service.ChannelMonitorV2GroupBy, groupInfo map[int64]channelMonitorV2GroupInfo) map[channelMonitorV2MatrixKey]*channelMonitorV2MatrixAccumulator {
	accs := map[channelMonitorV2MatrixKey]*channelMonitorV2MatrixAccumulator{}
	needsGroup := groupBy == service.ChannelMonitorV2GroupByPlatformGroup || groupBy == service.ChannelMonitorV2GroupByPlatformGroupModel
	scope := resolveChannelMonitorV2DualScope(filter, cfg)
	if scope.hasExtra {
		seedRow := func(platform string, groupID int64, groupName string, models []string) {
			for _, model := range models {
				key := channelMonitorV2MatrixKey{platform: platform}
				if needsGroup {
					key.groupID = groupID
				}
				if groupBy == service.ChannelMonitorV2GroupByPlatformModel || groupBy == service.ChannelMonitorV2GroupByPlatformGroupModel {
					key.model = model
				}
				if accs[key] == nil {
					accs[key] = &channelMonitorV2MatrixAccumulator{groupName: groupName, total: newMetricAccumulator(), buckets: make(map[time.Time]*metricAccumulator)}
				}
			}
		}
		if !needsGroup {
			if scope.mainActive() {
				for _, platform := range scope.mainPlatforms {
					models := []string{""}
					if groupBy == service.ChannelMonitorV2GroupByPlatformModel {
						models = configuredChannelMonitorV2Models(cfg, platform, filter)
						if len(models) == 0 {
							models = []string{""}
						}
					}
					seedRow(platform, 0, "", models)
				}
			}
			if scope.extraActive() && groupBy == service.ChannelMonitorV2GroupByPlatform {
				for _, platform := range scope.extraPlatforms {
					seedRow(platform, 0, "", []string{""})
				}
			}
			return accs
		}
		if scope.mainActive() {
			for _, groupID := range scope.mainGroups {
				if groupID <= 0 {
					continue
				}
				info := groupInfo[groupID]
				if info.platform == "" || !containsString(scope.mainPlatforms, info.platform) {
					continue
				}
				models := []string{""}
				if groupBy == service.ChannelMonitorV2GroupByPlatformGroupModel {
					models = configuredChannelMonitorV2Models(cfg, info.platform, filter)
					if len(models) == 0 {
						models = []string{""}
					}
				}
				seedRow(info.platform, groupID, info.name, models)
			}
		}
		if scope.extraActive() {
			for _, groupID := range scope.extraGroups {
				if groupID <= 0 {
					continue
				}
				info := groupInfo[groupID]
				if info.platform == "" || !containsString(scope.extraPlatforms, info.platform) {
					continue
				}
				models := []string{""}
				if groupBy == service.ChannelMonitorV2GroupByPlatformGroupModel && len(filter.Models) > 0 {
					models = channelMonitorV2SelectedModelsForPlatform(filter.Models, info.platform)
					if len(models) == 0 {
						continue
					}
				}
				seedRow(info.platform, groupID, info.name, models)
			}
		}
		return accs
	}

	platforms := channelMonitorV2EnabledPlatforms(cfg)
	if len(filter.Platforms) > 0 {
		platforms = intersectStrings(platforms, filter.Platforms)
	}
	// Platform-only groupBy seeds groupID=0. When group is part of the dimension
	// (platform_group / platform_group_model), never seed a bare platform row —
	// only real group IDs (from config or discovered groupInfo).
	groupIDs := []int64{0}
	if needsGroup {
		groupIDs = configuredChannelMonitorV2GroupIDs(filter, cfg)
		if len(groupIDs) == 0 && !filter.RestrictGroups {
			// Empty config group list means "all groups": use discovered active groups.
			for id := range groupInfo {
				groupIDs = append(groupIDs, id)
			}
			sort.Slice(groupIDs, func(i, j int) bool { return groupIDs[i] < groupIDs[j] })
		}
		// Still empty → seed nothing; rows come only from fact traffic.
		if len(groupIDs) == 0 {
			return accs
		}
	}
	for _, platform := range platforms {
		models := []string{""}
		if groupBy == service.ChannelMonitorV2GroupByPlatformModel || groupBy == service.ChannelMonitorV2GroupByPlatformGroupModel {
			models = configuredChannelMonitorV2Models(cfg, platform, filter)
			if len(models) == 0 {
				models = []string{""}
			}
		}
		for _, groupID := range groupIDs {
			info := groupInfo[groupID]
			if needsGroup {
				if groupID <= 0 {
					continue
				}
				if info.platform == "" || info.platform != platform {
					continue
				}
			}
			for _, model := range models {
				key := channelMonitorV2MatrixKey{platform: platform}
				if needsGroup {
					key.groupID = groupID
				}
				if groupBy == service.ChannelMonitorV2GroupByPlatformModel || groupBy == service.ChannelMonitorV2GroupByPlatformGroupModel {
					key.model = model
				}
				if accs[key] == nil {
					accs[key] = &channelMonitorV2MatrixAccumulator{groupName: info.name, total: newMetricAccumulator(), buckets: make(map[time.Time]*metricAccumulator)}
				}
			}
		}
	}
	return accs
}

func configuredChannelMonitorV2Models(cfg service.ChannelMonitorV2Config, platform string, filter service.ChannelMonitorV2Filter) []string {
	models := []string{}
	for _, p := range cfg.Platforms {
		if p.Platform != platform {
			continue
		}
		models = append(models, p.Models...)
		break
	}
	if len(filter.Models) > 0 {
		selectedForPlatform := channelMonitorV2SelectedModelsForPlatform(filter.Models, platform)
		if len(models) == 0 {
			models = append(models, selectedForPlatform...)
		} else {
			models = intersectStrings(models, selectedForPlatform)
		}
	}
	return models
}

// channelMonitorV2CatalogFilter clears multi-select dimensions so catalog endpoints
// return the full configured option set for the time window. Metrics queries must
// keep using the original filter.
func channelMonitorV2CatalogFilter(filter service.ChannelMonitorV2Filter) service.ChannelMonitorV2Filter {
	catalog := filter
	catalog.Platforms = nil
	catalog.GroupIDs = nil
	catalog.Models = nil
	return catalog
}

func configuredChannelMonitorV2GroupIDs(filter service.ChannelMonitorV2Filter, cfg service.ChannelMonitorV2Config) []int64 {
	groups, empty := channelMonitorV2ScopedGroupIDs(filter, cfg)
	if empty {
		return []int64{}
	}
	return groups
}

// channelMonitorV2ScopedGroupIDs intersects the operator's configured scope,
// the authenticated viewer's scope, and the request picker. The bool result
// distinguishes an intentionally empty restricted scope from "all groups"
// (an empty configured list for administrators).
func channelMonitorV2ScopedGroupIDs(filter service.ChannelMonitorV2Filter, cfg service.ChannelMonitorV2Config) ([]int64, bool) {
	var groups []int64
	if !filter.BypassGlobalGroupFilter {
		groups = append([]int64(nil), cfg.GroupIDs...)
	}
	if filter.RestrictGroups {
		if len(groups) > 0 {
			groups = intersectInt64(groups, filter.AllowedGroupIDs)
		} else {
			groups = append([]int64(nil), filter.AllowedGroupIDs...)
		}
		if filter.SubsiteID != nil && *filter.SubsiteID > 0 && len(filter.ExtraAllowedGroupIDs) > 0 {
			groups = unionChannelMonitorV2Int64(groups, filter.ExtraAllowedGroupIDs)
		}
		if len(groups) == 0 {
			return nil, true
		}
	}
	if len(filter.GroupIDs) > 0 {
		if len(groups) > 0 {
			groups = intersectInt64(groups, filter.GroupIDs)
		} else {
			groups = append([]int64(nil), filter.GroupIDs...)
		}
		if len(groups) == 0 {
			return nil, true
		}
	}
	return groups, false
}

func unionChannelMonitorV2Int64(a, b []int64) []int64 {
	seen := make(map[int64]struct{}, len(a)+len(b))
	out := make([]int64, 0, len(a)+len(b))
	for _, id := range a {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	for _, id := range b {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func channelMonitorV2RestrictedGroupScopeEmpty(filter service.ChannelMonitorV2Filter, cfg service.ChannelMonitorV2Config) bool {
	if !filter.RestrictGroups {
		return false
	}
	scope := resolveChannelMonitorV2DualScope(filter, cfg)
	if scope.hasExtra {
		return !scope.mainActive() && !scope.extraActive()
	}
	_, empty := channelMonitorV2ScopedGroupIDs(filter, cfg)
	return empty
}

type channelMonitorV2DualScope struct {
	hasExtra       bool
	mainGroups     []int64
	mainPlatforms  []string
	extraGroups    []int64
	extraPlatforms []string
	extraGroupSet  map[int64]struct{}
}

func (s channelMonitorV2DualScope) mainActive() bool {
	return len(s.mainGroups) > 0 && len(s.mainPlatforms) > 0
}

func (s channelMonitorV2DualScope) extraActive() bool {
	return len(s.extraGroups) > 0 && len(s.extraPlatforms) > 0
}

func (s channelMonitorV2DualScope) isExtraGroup(groupID int64) bool {
	if !s.hasExtra || groupID <= 0 {
		return false
	}
	_, ok := s.extraGroupSet[groupID]
	return ok
}

func channelMonitorV2HasExtraSelfOp(filter service.ChannelMonitorV2Filter) bool {
	return !filter.BypassGlobalGroupFilter &&
		filter.RestrictGroups &&
		filter.SubsiteID != nil && *filter.SubsiteID > 0 &&
		len(filter.ExtraAllowedGroupIDs) > 0
}

func channelMonitorV2IsExtraGroup(filter service.ChannelMonitorV2Filter, groupID int64) bool {
	if groupID <= 0 || !channelMonitorV2HasExtraSelfOp(filter) {
		return false
	}
	for _, id := range filter.ExtraAllowedGroupIDs {
		if id == groupID {
			return true
		}
	}
	return false
}

func normalizeExtraMonitorPlatforms(platforms []string) []string {
	if len(platforms) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(platforms))
	out := make([]string, 0, len(platforms))
	for _, p := range platforms {
		norm := strings.ToLower(strings.TrimSpace(p))
		if norm == "" || norm == service.PlatformComposite {
			continue
		}
		if _, exists := seen[norm]; exists {
			continue
		}
		seen[norm] = struct{}{}
		out = append(out, norm)
	}
	sort.Strings(out)
	return out
}

func resolveChannelMonitorV2DualScope(filter service.ChannelMonitorV2Filter, cfg service.ChannelMonitorV2Config) channelMonitorV2DualScope {
	if !channelMonitorV2HasExtraSelfOp(filter) {
		return channelMonitorV2DualScope{}
	}
	extraGroupsAll := unionChannelMonitorV2Int64(nil, filter.ExtraAllowedGroupIDs)
	extraSet := make(map[int64]struct{}, len(extraGroupsAll))
	for _, id := range extraGroupsAll {
		extraSet[id] = struct{}{}
	}
	extraGroups := extraGroupsAll
	if len(filter.GroupIDs) > 0 {
		extraGroups = intersectInt64(extraGroups, filter.GroupIDs)
	}
	extraPlatforms := normalizeExtraMonitorPlatforms(filter.ExtraAllowedPlatforms)
	if len(filter.Platforms) > 0 {
		extraPlatforms = intersectStrings(extraPlatforms, filter.Platforms)
	}

	mainGroups := unionChannelMonitorV2Int64(nil, filter.AllowedGroupIDs)
	if len(cfg.GroupIDs) > 0 {
		mainGroups = intersectInt64(cfg.GroupIDs, mainGroups)
	}
	if len(mainGroups) > 0 {
		filteredMain := make([]int64, 0, len(mainGroups))
		for _, id := range mainGroups {
			if _, isExtra := extraSet[id]; isExtra {
				continue
			}
			filteredMain = append(filteredMain, id)
		}
		mainGroups = filteredMain
	}
	if len(filter.GroupIDs) > 0 {
		mainGroups = intersectInt64(mainGroups, filter.GroupIDs)
	}
	mainPlatforms := channelMonitorV2EnabledPlatforms(cfg)
	if len(filter.Platforms) > 0 {
		mainPlatforms = intersectStrings(mainPlatforms, filter.Platforms)
	}

	return channelMonitorV2DualScope{
		hasExtra:       true,
		mainGroups:     mainGroups,
		mainPlatforms:  mainPlatforms,
		extraGroups:    extraGroups,
		extraPlatforms: extraPlatforms,
		extraGroupSet:  extraSet,
	}
}

type channelMonitorV2GroupInfo struct {
	name     string
	platform string
}

func (r *channelMonitorV2Repository) listActiveGroupIDs(ctx context.Context) ([]int64, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id FROM groups WHERE deleted_at IS NULL AND status = 'active' ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	ids := []int64{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}

func (r *channelMonitorV2Repository) loadChannelMonitorV2GroupInfo(ctx context.Context, groupIDs []int64) (map[int64]channelMonitorV2GroupInfo, error) {
	out := map[int64]channelMonitorV2GroupInfo{}
	if len(groupIDs) == 0 {
		return out, nil
	}
	// Resolve composite groups to their primary bound account's concrete platform
	// so explicitly monitored composite groups (e.g. multi-upstream DeepSeek) still
	// appear in the matrix when they have zero traffic in the active time window,
	// matching usageLogEffectivePlatformExpr once traffic arrives.
	rows, err := r.db.QueryContext(ctx, `
		SELECT g.id,
		       COALESCE(g.name, ''),
		       CASE
		         WHEN lower(COALESCE(NULLIF(TRIM(g.platform), ''), 'unknown')) = 'composite' THEN
		           COALESCE(
		             (
		               SELECT lower(NULLIF(TRIM(a.platform), ''))
		               FROM account_groups ag
		               JOIN accounts a ON a.id = ag.account_id
		               WHERE ag.group_id = g.id AND a.deleted_at IS NULL
		               ORDER BY CASE WHEN a.status = 'active' THEN 0 ELSE 1 END, ag.priority ASC, a.id ASC
		               LIMIT 1
		             ),
		             'composite'
		           )
		         ELSE lower(COALESCE(NULLIF(TRIM(g.platform), ''), 'unknown'))
		       END
		FROM groups g
		WHERE g.id = ANY($1) AND g.deleted_at IS NULL AND g.status = 'active'`, pq.Array(groupIDs))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var id int64
		var name, platform string
		if err := rows.Scan(&id, &name, &platform); err != nil {
			return nil, err
		}
		out[id] = channelMonitorV2GroupInfo{name: name, platform: platform}
	}
	return out, rows.Err()
}

func (r *channelMonitorV2Repository) GetErrors(ctx context.Context, filter service.ChannelMonitorV2Filter, cfg service.ChannelMonitorV2Config, includeAdmin bool) (*service.ChannelMonitorV2List[service.ChannelMonitorV2ErrorRow], error) {
	return r.getErrorsWithMode(ctx, filter, cfg, includeAdmin, canParallelizeWave6SQLDB(r.db))
}

func (r *channelMonitorV2Repository) getErrorsWithMode(ctx context.Context, filter service.ChannelMonitorV2Filter, cfg service.ChannelMonitorV2Config, includeAdmin, parallel bool) (*service.ChannelMonitorV2List[service.ChannelMonitorV2ErrorRow], error) {
	cfg = channelMonitorV2ScopedConfig(filter, cfg)
	if channelMonitorV2RestrictedGroupScopeEmpty(filter, cfg) {
		return &service.ChannelMonitorV2List[service.ChannelMonitorV2ErrorRow]{
			Coverage: service.ChannelMonitorV2Coverage{
				RequestedStart: filter.Start,
				RequestedEnd:   filter.End,
				BucketSeconds:  int(filter.Bucket.Seconds()),
			},
			Items: []service.ChannelMonitorV2ErrorRow{},
		}, nil
	}
	coverage, err := r.loadCoverage(ctx, filter)
	if err != nil {
		return nil, err
	}
	filter = channelMonitorV2CommonCoverageFilter(filter, *coverage)
	where, args, _ := channelMonitorV2WhereWithRollup(filter, cfg, "e")

	counts := map[string]int64{}
	var (
		total   int64
		details map[string][]service.ChannelMonitorV2ErrorDetail
	)
	tasks := []func(context.Context) error{
		func(taskCtx context.Context) error {
			needModelGroupID := len(filter.Models) > 0 && channelMonitorV2HasExtraSelfOp(filter)
			query := `SELECT e.platform,e.model,e.error_category,SUM(e.error_requests) FROM ` + channelMonitorV2ErrorMetricsTable(filter) + ` e ` + where + ` AND e.taxonomy_version = ` + fmt.Sprint(service.ChannelMonitorV2TaxonomyVersion) + ` GROUP BY e.platform,e.model,e.error_category`
			if needModelGroupID {
				query = `SELECT e.platform,e.group_id,e.model,e.error_category,SUM(e.error_requests) FROM ` + channelMonitorV2ErrorMetricsTable(filter) + ` e ` + where + ` AND e.taxonomy_version = ` + fmt.Sprint(service.ChannelMonitorV2TaxonomyVersion) + ` GROUP BY e.platform,e.group_id,e.model,e.error_category`
			}
			rows, queryErr := r.db.QueryContext(taskCtx, query, args...)
			if queryErr != nil {
				return queryErr
			}
			defer func() { _ = rows.Close() }()
			for rows.Next() {
				var platform, model, category string
				var groupID, count int64
				var scanErr error
				if needModelGroupID {
					scanErr = rows.Scan(&platform, &groupID, &model, &category, &count)
				} else {
					scanErr = rows.Scan(&platform, &model, &category, &count)
				}
				if scanErr != nil {
					return scanErr
				}
				if !channelMonitorV2ModelSelectedForGroup(filter, cfg, platform, groupID, model) {
					continue
				}
				if category == "" {
					category = "other"
				}
				counts[category] += count
				total += count
			}
			return rows.Err()
		},
	}
	// Upstream message samples are admin-only: skip the raw ops_error_logs scan
	// for user-facing callers (privacy + avoids multi-million-row online scans).
	if includeAdmin {
		tasks = append(tasks, func(taskCtx context.Context) error {
			loaded, detailErr := r.loadErrorDetails(taskCtx, filter, cfg)
			if detailErr != nil {
				return detailErr
			}
			details = loaded
			return nil
		})
	}
	if err := runWave6Tasks(ctx, parallel, tasks...); err != nil {
		return nil, err
	}

	items := make([]service.ChannelMonitorV2ErrorRow, 0, len(counts))
	ignoredSet := service.ChannelMonitorV2IgnoredCategorySet(cfg)
	for category, count := range counts {
		rate := 0.0
		if total > 0 {
			rate = float64(count) / float64(total)
		}
		_, ignored := ignoredSet[category]
		row := service.ChannelMonitorV2ErrorRow{Category: category, Count: count, Rate: rate, Ignored: ignored}
		if includeAdmin {
			row.Details = details[category]
		}
		items = append(items, row)
	}
	// Stable: counted categories first (by count), then ignored (grey in UI).
	sort.Slice(items, func(i, j int) bool {
		if items[i].Ignored != items[j].Ignored {
			return !items[i].Ignored && items[j].Ignored
		}
		if items[i].Count != items[j].Count {
			return items[i].Count > items[j].Count
		}
		return items[i].Category < items[j].Category
	})
	return &service.ChannelMonitorV2List[service.ChannelMonitorV2ErrorRow]{Coverage: *coverage, Items: items}, nil
}

func (r *channelMonitorV2Repository) loadErrorDetails(ctx context.Context, filter service.ChannelMonitorV2Filter, cfg service.ChannelMonitorV2Config) (map[string][]service.ChannelMonitorV2ErrorDetail, error) {
	conditions := []string{
		"current_error.created_at >= $1",
		"current_error.created_at < $2",
		"NOT current_error.is_count_tokens",
		"(COALESCE(current_error.status_code, 0) >= 400 OR current_error.error_type = 'cyber_policy')",
		`(NULLIF(current_error.request_id, '') IS NULL OR NOT EXISTS (
				SELECT 1 FROM ops_error_logs newer
				WHERE newer.request_id = current_error.request_id
				  AND NOT newer.is_count_tokens
				  AND (COALESCE(newer.status_code, 0) >= 400 OR newer.error_type = 'cyber_policy')
				  AND (newer.created_at, newer.id) > (current_error.created_at, current_error.id)
		))`,
	}
	args := []any{filter.Start, filter.End}
	platformExpr := "lower(COALESCE(NULLIF(TRIM(current_error.platform), ''), 'unknown'))"
	groupExpr := "COALESCE(current_error.group_id, 0)"
	if scope := resolveChannelMonitorV2DualScope(filter, cfg); scope.hasExtra {
		var branches []string
		if scope.mainActive() {
			args = append(args, pq.Array(scope.mainPlatforms), pq.Array(scope.mainGroups))
			branches = append(branches, fmt.Sprintf("(%s = ANY($%d) AND %s = ANY($%d))", platformExpr, len(args)-1, groupExpr, len(args)))
		}
		if scope.extraActive() {
			args = append(args, pq.Array(scope.extraPlatforms), pq.Array(scope.extraGroups))
			branches = append(branches, fmt.Sprintf("(%s = ANY($%d) AND %s = ANY($%d))", platformExpr, len(args)-1, groupExpr, len(args)))
		}
		if len(branches) == 0 {
			conditions = append(conditions, "FALSE")
		} else if len(branches) == 1 {
			conditions = append(conditions, branches[0])
		} else {
			conditions = append(conditions, "("+strings.Join(branches, " OR ")+")")
		}
	} else {
		platforms := channelMonitorV2EnabledPlatforms(cfg)
		if len(filter.Platforms) > 0 {
			platforms = intersectStrings(platforms, filter.Platforms)
		}
		if len(platforms) > 0 {
			args = append(args, pq.Array(platforms))
			conditions = append(conditions, fmt.Sprintf("%s = ANY($%d)", platformExpr, len(args)))
		} else {
			conditions = append(conditions, "FALSE")
		}
		groups, groupScopeEmpty := channelMonitorV2ScopedGroupIDs(filter, cfg)
		if groupScopeEmpty {
			conditions = append(conditions, "FALSE")
		} else if len(groups) > 0 {
			args = append(args, pq.Array(groups))
			conditions = append(conditions, fmt.Sprintf("%s = ANY($%d)", groupExpr, len(args)))
		}
	}
	query := `SELECT
			lower(COALESCE(NULLIF(TRIM(current_error.platform), ''), 'unknown')) AS platform,
			COALESCE(current_error.group_id, 0) AS group_id,
			COALESCE(NULLIF(TRIM(current_error.requested_model), ''), NULLIF(TRIM(current_error.model), ''), 'unknown') AS model,
			COALESCE(current_error.error_type, '') AS error_type,
			COALESCE(current_error.error_owner, '') AS error_owner,
			COALESCE(current_error.error_source, '') AS error_source,
			COALESCE(current_error.status_code, 0) AS status_code,
			COALESCE(current_error.upstream_status_code, 0) AS upstream_status_code,
			LEFT(CASE WHEN current_error.error_message LIKE '` + service.OpsMinimumInputPolicyMessagePrefix + `%' THEN current_error.error_message
			  WHEN current_error.status_code = 400 AND COALESCE(current_error.upstream_status_code, 400) = 400
			    AND CONCAT_WS(' ', current_error.upstream_error_detail, current_error.error_body) ~ '"code"[[:space:]]*:[[:space:]]*"input_too_small"'
			    THEN '` + service.OpsMinimumInputPolicyMessagePrefix + `' || COALESCE(NULLIF(current_error.upstream_error_message, ''), current_error.error_message, '')
			  ELSE COALESCE(NULLIF(current_error.upstream_error_message, ''), NULLIF(current_error.error_message, ''), NULLIF(current_error.upstream_error_detail, ''), NULLIF(current_error.error_body, ''), current_error.error_type, '') END, 600) AS message,
			COUNT(*) AS count
		FROM ops_error_logs current_error
		WHERE ` + strings.Join(conditions, " AND ") + `
		GROUP BY 1,2,3,4,5,6,7,8,9
		ORDER BY count DESC, platform ASC, model ASC, status_code ASC, message ASC
		LIMIT 400`
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := map[string][]service.ChannelMonitorV2ErrorDetail{}
	for rows.Next() {
		var platform, model, errorType, owner, source, message string
		var groupID int64
		var statusCode, upstreamStatusCode int
		var count int64
		if err := rows.Scan(&platform, &groupID, &model, &errorType, &owner, &source, &statusCode, &upstreamStatusCode, &message, &count); err != nil {
			return nil, err
		}
		if !channelMonitorV2ModelSelectedForGroup(filter, cfg, platform, groupID, model) {
			continue
		}
		category := service.ClassifyChannelMonitorV2Error(service.ChannelMonitorV2ErrorInput{
			ErrorType:          errorType,
			ErrorOwner:         owner,
			ErrorSource:        source,
			StatusCode:         statusCode,
			UpstreamStatusCode: upstreamStatusCode,
			Message:            message,
		})
		if len(out[category]) >= 5 {
			continue
		}
		out[category] = append(out[category], service.ChannelMonitorV2ErrorDetail{
			Platform:           platform,
			Model:              channelMonitorV2DisplayModelForGroup(filter, cfg, platform, groupID, model),
			ErrorType:          errorType,
			StatusCode:         statusCode,
			UpstreamStatusCode: upstreamStatusCode,
			Message:            sanitizeChannelMonitorV2ErrorDetail(message),
			Count:              count,
		})
	}
	return out, rows.Err()
}

func sanitizeChannelMonitorV2ErrorDetail(message string) string {
	message = strings.Join(strings.Fields(message), " ")
	replacements := []string{"Bearer ", "bearer ", "sk-", "sk-proj-"}
	for _, marker := range replacements {
		if idx := strings.Index(message, marker); idx >= 0 {
			end := idx + len(marker)
			for end < len(message) && message[end] != ' ' && message[end] != ',' && message[end] != '"' {
				end++
			}
			message = message[:idx] + marker + "****" + message[end:]
		}
	}
	if len(message) > 240 {
		message = message[:240] + "…"
	}
	return message
}

func (r *channelMonitorV2Repository) GetUsers(ctx context.Context, filter service.ChannelMonitorV2Filter, cfg service.ChannelMonitorV2Config, viewerID int64, admin bool) (*service.ChannelMonitorV2List[service.ChannelMonitorV2UserRow], error) {
	return r.getUsersWithMode(ctx, filter, cfg, viewerID, admin, canParallelizeWave6SQLDB(r.db))
}

func (r *channelMonitorV2Repository) getUsersWithMode(ctx context.Context, filter service.ChannelMonitorV2Filter, cfg service.ChannelMonitorV2Config, viewerID int64, admin, parallel bool) (*service.ChannelMonitorV2List[service.ChannelMonitorV2UserRow], error) {
	cfg = channelMonitorV2ScopedConfig(filter, cfg)
	if channelMonitorV2RestrictedGroupScopeEmpty(filter, cfg) {
		return &service.ChannelMonitorV2List[service.ChannelMonitorV2UserRow]{
			Coverage: service.ChannelMonitorV2Coverage{
				RequestedStart: filter.Start,
				RequestedEnd:   filter.End,
				BucketSeconds:  int(filter.Bucket.Seconds()),
			},
			Items: []service.ChannelMonitorV2UserRow{},
		}, nil
	}
	coverage, err := r.loadCoverage(ctx, filter)
	if err != nil {
		return nil, err
	}
	effectiveFilter := channelMonitorV2CommonCoverageFilter(filter, *coverage)
	filter = effectiveFilter
	where, args, _ := channelMonitorV2WhereWithRollup(filter, cfg, "m")
	if filter.SubsiteID != nil && *filter.SubsiteID > 0 {
		args = append(args, *filter.SubsiteID)
		where += fmt.Sprintf(" AND u.subsite_id = $%d", len(args))
	}
	needModelGroupID := len(filter.Models) > 0 && channelMonitorV2HasExtraSelfOp(filter)
	query := `SELECT m.user_id,COALESCE(u.email,''),COALESCE(u.username,''),m.platform,m.model,
	SUM(m.success_requests),SUM(m.error_requests),SUM(m.input_tokens),SUM(m.output_tokens),SUM(m.cache_creation_tokens),SUM(m.cache_read_tokens),SUM(m.ttft_sum_ms),SUM(m.ttft_count),SUM(m.duration_sum_ms),SUM(m.duration_count)
	FROM ` + channelMonitorV2UserMetricsTable(filter) + ` m LEFT JOIN users u ON u.id=m.user_id ` + where + ` GROUP BY m.user_id,u.email,u.username,m.platform,m.model`
	if needModelGroupID {
		query = `SELECT m.user_id,COALESCE(u.email,''),COALESCE(u.username,''),m.platform,m.group_id,m.model,
	SUM(m.success_requests),SUM(m.error_requests),SUM(m.input_tokens),SUM(m.output_tokens),SUM(m.cache_creation_tokens),SUM(m.cache_read_tokens),SUM(m.ttft_sum_ms),SUM(m.ttft_count),SUM(m.duration_sum_ms),SUM(m.duration_count)
	FROM ` + channelMonitorV2UserMetricsTable(filter) + ` m LEFT JOIN users u ON u.id=m.user_id ` + where + ` GROUP BY m.user_id,u.email,u.username,m.platform,m.group_id,m.model`
	}
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	type userMeta struct{ email, username string }
	meta := map[int64]userMeta{}
	accs := map[int64]*metricAccumulator{}
	for rows.Next() {
		var uid int64
		var email, username string
		var f channelMonitorV2Fact
		var scanErr error
		if needModelGroupID {
			scanErr = rows.Scan(&uid, &email, &username, &f.Platform, &f.GroupID, &f.Model, &f.Success, &f.Errors, &f.Input, &f.Output, &f.CacheCreation, &f.CacheRead, &f.TTFTSum, &f.TTFTCount, &f.DurationSum, &f.DurationCount)
		} else {
			scanErr = rows.Scan(&uid, &email, &username, &f.Platform, &f.Model, &f.Success, &f.Errors, &f.Input, &f.Output, &f.CacheCreation, &f.CacheRead, &f.TTFTSum, &f.TTFTCount, &f.DurationSum, &f.DurationCount)
		}
		if scanErr != nil {
			return nil, scanErr
		}
		if !channelMonitorV2ModelSelectedForGroup(filter, cfg, f.Platform, f.GroupID, f.Model) {
			continue
		}
		if accs[uid] == nil {
			accs[uid] = newMetricAccumulator()
		}
		accs[uid].addFact(f)
		meta[uid] = userMeta{email, username}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	// 保留全量用户请求/错误汇总以计算精确 windowErrors、ignoreRatio 与完整排名，
	// 仅对 Top10 + viewerID 拉取延迟直方图（Users 接口最终仅展示 Top10 + 当前用户）。
	rankedUIDs := make([]int64, 0, len(accs))
	var windowErrors int64
	for uid, acc := range accs {
		rankedUIDs = append(rankedUIDs, uid)
		windowErrors += acc.errors
	}
	sort.Slice(rankedUIDs, func(i, j int) bool {
		ai, aj := accs[rankedUIDs[i]], accs[rankedUIDs[j]]
		ri, rj := ai.success+ai.errors, aj.success+aj.errors
		if ri != rj {
			return ri > rj
		}
		return rankedUIDs[i] < rankedUIDs[j]
	})

	const userRankHistogramTopN = 10
	targetUserIDs := make([]int64, 0, userRankHistogramTopN+1)
	viewerIncluded := false
	for i := 0; i < len(rankedUIDs) && i < userRankHistogramTopN; i++ {
		uid := rankedUIDs[i]
		if uid <= 0 {
			continue
		}
		targetUserIDs = append(targetUserIDs, uid)
		if uid == viewerID {
			viewerIncluded = true
		}
	}
	if viewerID > 0 && !viewerIncluded && accs[viewerID] != nil {
		targetUserIDs = append(targetUserIDs, viewerID)
	}

	histByUID := map[int64]*metricAccumulator{}
	var ignoredTotal int64
	tasks := make([]func(context.Context) error, 0, 2)
	if len(targetUserIDs) > 0 {
		needPlatformModel := len(filter.Models) > 0
		needHistGroupID := needPlatformModel && channelMonitorV2HasExtraSelfOp(filter)
		tasks = append(tasks, func(taskCtx context.Context) error {
			return r.scanHistograms(taskCtx, filter, cfg, channelMonitorV2HistogramQuery{
				withPlatform: needPlatformModel,
				withGroupID:  needHistGroupID,
				withModel:    needPlatformModel,
				withUserID:   true,
				userIDs:      targetUserIDs,
			}, func(histogram channelMonitorV2HistogramRow) {
				if needPlatformModel && !channelMonitorV2ModelSelectedForGroup(filter, cfg, histogram.Platform, histogram.GroupID, histogram.Model) {
					return
				}
				acc := histByUID[histogram.UserID]
				if acc == nil {
					acc = newMetricAccumulator()
					histByUID[histogram.UserID] = acc
				}
				acc.addHistogramSample(histogram.Metric, histogram.UpperBound, histogram.Count)
			})
		})
	}
	// Error category facts are not per-user. Approximate ignored-error impact by
	// applying the window-level ignored/error ratio to each user's error count so
	// user-rank rates stay consistent with overview scoring.
	if windowErrors > 0 && len(cfg.IgnoredErrorCategories) > 0 {
		tasks = append(tasks, func(taskCtx context.Context) error {
			var taskErr error
			_, ignoredTotal, taskErr = r.loadIgnoredErrorCounts(taskCtx, effectiveFilter, cfg)
			if taskErr != nil {
				return fmt.Errorf("load ignored error counts for users: %w", taskErr)
			}
			return nil
		})
	}
	if err := runWave6Tasks(ctx, parallel, tasks...); err != nil {
		return nil, err
	}
	for uid, hAcc := range histByUID {
		if acc := accs[uid]; acc != nil {
			acc.mergeHistograms(hAcc)
		}
	}
	ignoreRatio := 0.0
	if windowErrors > 0 && ignoredTotal > 0 {
		ignoreRatio = float64(ignoredTotal) / float64(windowErrors)
		if ignoreRatio > 1 {
			ignoreRatio = 1
		}
	}

	items := make([]service.ChannelMonitorV2UserRow, 0, len(rankedUIDs))
	minutes := channelMonitorV2CoveredMinutes(filter, *coverage)
	for _, uid := range rankedUIDs {
		acc := accs[uid]
		id := uid
		m := meta[uid]
		label := m.username
		if label == "" {
			label = m.email
		}
		metrics := acc.metric(minutes, false)
		if ignoreRatio > 0 && metrics.ErrorRequests > 0 {
			approxIgnored := int64(float64(metrics.ErrorRequests)*ignoreRatio + 0.5)
			applyIgnoredErrors(&metrics, approxIgnored)
		}
		// Recompute health after rate adjustment.
		// (metric() does not attach health; callers that need it recompute.)
		items = append(items, service.ChannelMonitorV2UserRow{UserID: &id, Email: m.email, Username: m.username, DisplayLabel: label, CanDrilldown: admin, Metrics: metrics})
	}
	return &service.ChannelMonitorV2List[service.ChannelMonitorV2UserRow]{Coverage: *coverage, Items: items}, nil
}

type channelMonitorV2FactQuery struct {
	byBucket       bool
	withPlatform   bool
	withGroup      bool
	withGroupID    bool
	withModel      bool
	requireGroupID bool
}

func (r *channelMonitorV2Repository) loadFacts(ctx context.Context, filter service.ChannelMonitorV2Filter, cfg service.ChannelMonitorV2Config, byBucket bool) ([]channelMonitorV2Fact, error) {
	return r.loadFactsWithSpec(ctx, filter, cfg, channelMonitorV2FactQuery{
		byBucket:     byBucket,
		withPlatform: true,
		withGroup:    true,
		withModel:    true,
	})
}

func (r *channelMonitorV2Repository) loadFactsWithSpec(ctx context.Context, filter service.ChannelMonitorV2Filter, cfg service.ChannelMonitorV2Config, spec channelMonitorV2FactQuery) ([]channelMonitorV2Fact, error) {
	where, args, bucketSeconds := channelMonitorV2WhereWithRollup(filter, cfg, "m")
	if spec.requireGroupID {
		where += " AND m.group_id > 0"
	}
	bucketExpr := "MIN(m.bucket_start)"
	groupCols := make([]string, 0, 5)
	if spec.byBucket {
		if bucketSeconds > 0 || filter.Bucket <= 0 {
			bucketExpr = "m.bucket_start"
		} else {
			args = append([]any{fmt.Sprintf("%d seconds", int(filter.Bucket.Seconds()))}, args...)
			where = shiftSQLPlaceholders(where, 1)
			bucketExpr = channelMonitorV2DateBinExpr("m.bucket_start")
		}
		groupCols = append(groupCols, bucketExpr)
	}
	platformExpr := "''"
	if spec.withPlatform {
		platformExpr = "m.platform"
		groupCols = append(groupCols, "m.platform")
	}
	groupIDExpr, groupNameExpr, joinClause := "0::bigint", "''", ""
	if spec.withGroup {
		groupIDExpr = "m.group_id"
		groupNameExpr = "COALESCE(g.name,'')"
		joinClause = " LEFT JOIN groups g ON g.id=NULLIF(m.group_id,0)"
		groupCols = append(groupCols, "m.group_id", "g.name")
	} else if spec.withGroupID {
		groupIDExpr = "m.group_id"
		groupCols = append(groupCols, "m.group_id")
	}
	modelExpr := "''"
	if spec.withModel {
		modelExpr = "m.model"
		groupCols = append(groupCols, "m.model")
	}
	cacheFilteredExpr := "0::bigint,0::bigint"
	if bucketSeconds > 0 {
		cacheFilteredExpr = "SUM(COALESCE(m.cache_filtered_read_tokens,m.cache_read_tokens)),SUM(COALESCE(m.cache_filtered_total_tokens,m.input_tokens+m.cache_creation_tokens+m.cache_read_tokens))"
	}
	groupClause := ""
	if len(groupCols) > 0 {
		groupClause = " GROUP BY " + strings.Join(groupCols, ",")
	}
	query := `SELECT ` + bucketExpr + `,` + platformExpr + `,` + groupIDExpr + `,` + groupNameExpr + `,` + modelExpr + `,SUM(m.success_requests)::bigint,SUM(m.error_requests)::bigint,SUM(m.upstream_affected_requests)::bigint,SUM(m.upstream_attempt_count)::bigint,SUM(m.input_tokens)::bigint,SUM(m.output_tokens)::bigint,SUM(m.cache_creation_tokens)::bigint,SUM(m.cache_read_tokens)::bigint,` + cacheFilteredExpr + `,SUM(m.ttft_sum_ms)::bigint,SUM(m.ttft_count)::bigint,SUM(m.duration_sum_ms)::bigint,SUM(m.duration_count)::bigint FROM ` + channelMonitorV2MetricsTable(filter) + ` m` + joinClause + ` ` + where + groupClause
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	facts := []channelMonitorV2Fact{}
	for rows.Next() {
		var bucket time.Time
		var f channelMonitorV2Fact
		if err := rows.Scan(&bucket, &f.Platform, &f.GroupID, &f.GroupName, &f.Model, &f.Success, &f.Errors, &f.UpstreamAffected, &f.UpstreamAttempts, &f.Input, &f.Output, &f.CacheCreation, &f.CacheRead, &f.CacheFilteredRead, &f.CacheFilteredTotal, &f.TTFTSum, &f.TTFTCount, &f.DurationSum, &f.DurationCount); err != nil {
			return nil, err
		}
		f.BucketStart = bucket.UTC().Round(0)
		facts = append(facts, f)
	}
	return facts, rows.Err()
}

func (r *channelMonitorV2Repository) buildHistogramQuery(
	filter service.ChannelMonitorV2Filter,
	cfg service.ChannelMonitorV2Config,
	spec channelMonitorV2HistogramQuery,
) (string, []any) {
	where, args, bucketSeconds := channelMonitorV2WhereWithRollup(filter, cfg, "h")
	if len(spec.userIDs) > 0 {
		args = append(args, pq.Array(spec.userIDs))
		// 显式附加字面量 h.user_id > 0，使 PostgreSQL 规划器能够证明查询条件蕴含迁移 471
		// 精简部分索引 idx_cmv2_hist_rollup_user_bucket_slim 的 WHERE user_id > 0 谓词；
		// 仅写 h.user_id = ANY($N) 时规划期无法推断参数数组元素均为正数，会错过该部分索引。
		where += fmt.Sprintf(" AND h.user_id > 0 AND h.user_id = ANY($%d)", len(args))
	} else {
		// 使用字面量 user_id = 0，保证 PostgreSQL 泛型执行计划必然命中迁移 355 部分覆盖索引。
		where += " AND h.user_id = 0"
	}
	if spec.requireGroupID {
		where += " AND h.group_id > 0"
	}
	hasMetricFilter := spec.metricFilter == "ttft" || spec.metricFilter == "duration"
	if hasMetricFilter {
		where += " AND h.metric = '" + spec.metricFilter + "'"
	}

	cols := make([]string, 0, 8)
	if spec.byBucket {
		var bucketExpr string
		if bucketSeconds > 0 || filter.Bucket <= 0 {
			bucketExpr = "h.bucket_start"
		} else {
			oldArgs := args
			args = make([]any, 0, len(oldArgs)+1)
			args = append(args, fmt.Sprintf("%d seconds", int(filter.Bucket.Seconds())))
			args = append(args, oldArgs...)
			where = shiftSQLPlaceholders(where, 1)
			bucketExpr = channelMonitorV2DateBinExpr("h.bucket_start")
		}
		cols = append(cols, bucketExpr)
	}
	if spec.withPlatform {
		cols = append(cols, "h.platform")
	}
	if spec.withGroupID {
		cols = append(cols, "h.group_id")
	}
	if spec.withModel {
		cols = append(cols, "h.model")
	}
	if spec.withUserID {
		cols = append(cols, "h.user_id")
	}
	if !hasMetricFilter {
		cols = append(cols, "h.metric")
	}
	cols = append(cols, "h.upper_bound_ms")

	groupBy := strings.Join(cols, ",")
	query := "SELECT " + groupBy + ",SUM(h.sample_count)::bigint FROM " + channelMonitorV2HistogramTable(filter) + " h " + where + " GROUP BY " + groupBy
	return query, args
}

func (r *channelMonitorV2Repository) scanHistograms(
	ctx context.Context,
	filter service.ChannelMonitorV2Filter,
	cfg service.ChannelMonitorV2Config,
	spec channelMonitorV2HistogramQuery,
	visit func(channelMonitorV2HistogramRow),
) error {
	query, args := r.buildHistogramQuery(filter, cfg, spec)
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()

	var row channelMonitorV2HistogramRow
	dest := make([]any, 0, 8)
	if spec.byBucket {
		dest = append(dest, &row.BucketStart)
	}
	if spec.withPlatform {
		dest = append(dest, &row.Platform)
	}
	if spec.withGroupID {
		dest = append(dest, &row.GroupID)
	}
	if spec.withModel {
		dest = append(dest, &row.Model)
	}
	if spec.withUserID {
		dest = append(dest, &row.UserID)
	}
	hasMetricFilter := spec.metricFilter == "ttft" || spec.metricFilter == "duration"
	if !hasMetricFilter {
		dest = append(dest, &row.Metric)
	} else {
		row.Metric = spec.metricFilter
	}
	dest = append(dest, &row.UpperBound, &row.Count)

	for rows.Next() {
		if err := rows.Scan(dest...); err != nil {
			return err
		}
		if spec.byBucket {
			row.BucketStart = row.BucketStart.UTC().Round(0)
		}
		visit(row)
	}
	return rows.Err()
}

func (r *channelMonitorV2Repository) GetAggregationWatermark(ctx context.Context) (*service.ChannelMonitorV2AggregationWatermark, error) {
	var usageStart, errorStart, dataThrough, computed, backfill sql.NullTime
	err := r.db.QueryRowContext(ctx, `
		SELECT usage_coverage_start, error_coverage_start, data_through, last_successful_at, backfill_cursor
		FROM channel_monitor_v2_watermarks WHERE id = 1`).Scan(&usageStart, &errorStart, &dataThrough, &computed, &backfill)
	if err == sql.ErrNoRows {
		return &service.ChannelMonitorV2AggregationWatermark{}, nil
	}
	if err != nil {
		return nil, err
	}
	out := &service.ChannelMonitorV2AggregationWatermark{HasData: dataThrough.Valid}
	if usageStart.Valid {
		out.UsageCoverageStart = usageStart.Time.UTC()
	}
	if errorStart.Valid {
		out.ErrorCoverageStart = errorStart.Time.UTC()
	}
	if dataThrough.Valid {
		out.DataThrough = dataThrough.Time.UTC()
	}
	if computed.Valid {
		out.LastSuccessfulAt = computed.Time.UTC()
	}
	if backfill.Valid {
		out.BackfillCursor = backfill.Time.UTC()
	}
	return out, nil
}

func (r *channelMonitorV2Repository) loadCoverage(ctx context.Context, filter service.ChannelMonitorV2Filter) (*service.ChannelMonitorV2Coverage, error) {
	wm, err := r.GetAggregationWatermark(ctx)
	if err != nil {
		return nil, err
	}
	if wm == nil {
		wm = &service.ChannelMonitorV2AggregationWatermark{}
	}
	bootstrap := service.ChannelMonitorV2BootstrapProgress(time.Now().UTC(), wm.BackfillCursor, wm.HasData)
	if !wm.HasData || wm.DataThrough.IsZero() || wm.LastSuccessfulAt.IsZero() {
		return &service.ChannelMonitorV2Coverage{
			RequestedStart:        filter.Start,
			RequestedEnd:          filter.End,
			CoverageStart:         filter.End,
			DataThrough:           filter.Start,
			ComputedAt:            time.Time{},
			AggregationLagSeconds: 0,
			CoverageComplete:      false,
			BucketSeconds:         int(filter.Bucket.Seconds()),
			Bootstrap:             bootstrap,
		}, nil
	}
	coverageStart := filter.Start
	if !wm.UsageCoverageStart.IsZero() && wm.UsageCoverageStart.After(coverageStart) {
		coverageStart = wm.UsageCoverageStart
	}
	if !wm.ErrorCoverageStart.IsZero() && wm.ErrorCoverageStart.After(coverageStart) {
		coverageStart = wm.ErrorCoverageStart
	}
	through := filter.End
	if !wm.DataThrough.IsZero() && wm.DataThrough.Before(through) {
		through = wm.DataThrough
	}
	computedAt := wm.LastSuccessfulAt
	lag := int64(0)
	if !through.IsZero() {
		lag = int64(time.Since(through).Seconds())
		if lag < 0 {
			lag = 0
		}
	}
	// Complete = history depth for this range is filled (backfill reached
	// filter.Start). Do not require data_through >= filter.End: ParseFilter
	// aligns End to the next whole bucket (often in the future), so a healthy
	// minute-level lag would otherwise always show "partial historical coverage".
	return &service.ChannelMonitorV2Coverage{
		RequestedStart:        filter.Start,
		RequestedEnd:          filter.End,
		CoverageStart:         coverageStart,
		DataThrough:           through,
		ComputedAt:            computedAt,
		AggregationLagSeconds: lag,
		CoverageComplete:      channelMonitorV2HistoryCoverageComplete(coverageStart, filter.Start),
		BucketSeconds:         int(filter.Bucket.Seconds()),
		Bootstrap:             bootstrap,
	}, nil
}

// channelMonitorV2HistoryCoverageComplete is true when aggregated history
// reaches the requested window start. Trailing freshness is reported via
// data_through / aggregation_lag_seconds, not coverage_complete.
func channelMonitorV2HistoryCoverageComplete(coverageStart, filterStart time.Time) bool {
	if coverageStart.IsZero() || filterStart.IsZero() {
		return false
	}
	return !coverageStart.After(filterStart)
}

func channelMonitorV2FixedBucketSeconds(filter service.ChannelMonitorV2Filter) int {
	seconds := int(filter.Bucket.Seconds())
	switch seconds {
	case 300, 3600, 43200, 86400:
		return seconds
	default:
		return 0
	}
}

func channelMonitorV2MetricsTable(filter service.ChannelMonitorV2Filter) string {
	if channelMonitorV2FixedBucketSeconds(filter) > 0 {
		return "channel_monitor_v2_metrics_rollup"
	}
	return "channel_monitor_v2_metrics_1m"
}

func channelMonitorV2UserMetricsTable(filter service.ChannelMonitorV2Filter) string {
	if channelMonitorV2FixedBucketSeconds(filter) > 0 {
		return "channel_monitor_v2_user_metrics_rollup"
	}
	return "channel_monitor_v2_user_metrics_1m"
}

func channelMonitorV2ErrorMetricsTable(filter service.ChannelMonitorV2Filter) string {
	if channelMonitorV2FixedBucketSeconds(filter) > 0 {
		return "channel_monitor_v2_error_metrics_rollup"
	}
	return "channel_monitor_v2_error_metrics_1m"
}

func channelMonitorV2HistogramTable(filter service.ChannelMonitorV2Filter) string {
	if channelMonitorV2FixedBucketSeconds(filter) > 0 {
		return "channel_monitor_v2_latency_histograms_rollup"
	}
	return "channel_monitor_v2_latency_histograms_1m"
}

func channelMonitorV2WhereWithRollup(filter service.ChannelMonitorV2Filter, cfg service.ChannelMonitorV2Config, alias string) (string, []any, int) {
	where, args := channelMonitorV2Where(filter, cfg, alias)
	bucketSeconds := channelMonitorV2FixedBucketSeconds(filter)
	if bucketSeconds > 0 {
		args = append(args, bucketSeconds)
		where += fmt.Sprintf(" AND %s.bucket_seconds = $%d", alias, len(args))
	}
	return where, args, bucketSeconds
}

func channelMonitorV2Where(filter service.ChannelMonitorV2Filter, cfg service.ChannelMonitorV2Config, alias string) (string, []any) {
	conditions := []string{alias + ".bucket_start >= $1", alias + ".bucket_start < $2"}
	args := []any{filter.Start, filter.End}
	if scope := resolveChannelMonitorV2DualScope(filter, cfg); scope.hasExtra {
		var branches []string
		if scope.mainActive() {
			args = append(args, pq.Array(scope.mainPlatforms), pq.Array(scope.mainGroups))
			branches = append(branches, fmt.Sprintf("(%s.platform = ANY($%d) AND %s.group_id = ANY($%d))", alias, len(args)-1, alias, len(args)))
		}
		if scope.extraActive() {
			args = append(args, pq.Array(scope.extraPlatforms), pq.Array(scope.extraGroups))
			branches = append(branches, fmt.Sprintf("(%s.platform = ANY($%d) AND %s.group_id = ANY($%d))", alias, len(args)-1, alias, len(args)))
		}
		if len(branches) == 0 {
			conditions = append(conditions, "FALSE")
		} else if len(branches) == 1 {
			conditions = append(conditions, branches[0])
		} else {
			conditions = append(conditions, "("+strings.Join(branches, " OR ")+")")
		}
		return "WHERE " + strings.Join(conditions, " AND "), args
	}
	platforms := channelMonitorV2EnabledPlatforms(cfg)
	if len(filter.Platforms) > 0 {
		platforms = intersectStrings(platforms, filter.Platforms)
	}
	if len(platforms) > 0 {
		args = append(args, pq.Array(platforms))
		conditions = append(conditions, fmt.Sprintf("%s.platform = ANY($%d)", alias, len(args)))
	} else {
		conditions = append(conditions, "FALSE")
	}
	groups, groupScopeEmpty := channelMonitorV2ScopedGroupIDs(filter, cfg)
	if groupScopeEmpty {
		conditions = append(conditions, "FALSE")
	} else if len(groups) > 0 {
		args = append(args, pq.Array(groups))
		conditions = append(conditions, fmt.Sprintf("%s.group_id = ANY($%d)", alias, len(args)))
	}
	return "WHERE " + strings.Join(conditions, " AND "), args
}

func channelMonitorV2EnabledPlatforms(cfg service.ChannelMonitorV2Config) []string {
	out := make([]string, 0, len(cfg.Platforms))
	seen := make(map[string]struct{}, len(cfg.Platforms))
	for _, p := range cfg.Platforms {
		if !p.Enabled {
			continue
		}
		name := strings.ToLower(strings.TrimSpace(p.Platform))
		if name == "" {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		out = append(out, name)
	}
	return out
}

// channelMonitorV2DisplayModel maps a raw model name for presentation.
// Semantics (parallel to empty group_ids = all groups):
//   - platform not in config / disabled → keep raw model (still collected)
//   - models list empty → show the real model name (no collapsing)
//   - models list non-empty → selected keep identity; everything else → __other__
func channelMonitorV2DisplayModel(cfg service.ChannelMonitorV2Config, platform, model string) string {
	model = strings.TrimSpace(model)
	if model == "" {
		return service.ChannelMonitorV2OtherModel
	}
	for _, p := range cfg.Platforms {
		if p.Platform != platform {
			continue
		}
		// Empty allow-list: surface every real model instead of dumping into __other__.
		// Operators opt into the named + __other__ split only by listing models.
		if len(p.Models) == 0 {
			return model
		}
		for _, selected := range p.Models {
			if selected == model {
				return model
			}
		}
		return service.ChannelMonitorV2OtherModel
	}
	// Platform not configured: still show the real model so traffic is visible.
	return model
}
func channelMonitorV2DisplayModelForGroup(filter service.ChannelMonitorV2Filter, cfg service.ChannelMonitorV2Config, platform string, groupID int64, model string) string {
	if channelMonitorV2IsExtraGroup(filter, groupID) {
		model = strings.TrimSpace(model)
		if model == "" {
			return service.ChannelMonitorV2OtherModel
		}
		return model
	}
	return channelMonitorV2DisplayModel(cfg, platform, model)
}

func channelMonitorV2ModelOptionMatches(selected, platform, display string) bool {
	if selected == display {
		return true
	}
	if p, m, ok := strings.Cut(selected, "\x00"); ok {
		return p == platform && m == display
	}
	return false
}

func channelMonitorV2SelectedModelsForPlatform(filterModels []string, platform string) []string {
	if len(filterModels) == 0 {
		return nil
	}
	seen := make(map[string]struct{}, len(filterModels))
	out := make([]string, 0, len(filterModels))
	for _, raw := range filterModels {
		model := raw
		if p, m, ok := strings.Cut(raw, "\x00"); ok {
			if p != platform {
				continue
			}
			model = m
		}
		if model == "" {
			continue
		}
		if _, dup := seen[model]; dup {
			continue
		}
		seen[model] = struct{}{}
		out = append(out, model)
	}
	return out
}

func channelMonitorV2ModelSelected(filter service.ChannelMonitorV2Filter, cfg service.ChannelMonitorV2Config, platform, model string) bool {
	if len(filter.Models) == 0 {
		return true
	}
	display := channelMonitorV2DisplayModel(cfg, platform, model)
	for _, selected := range filter.Models {
		if channelMonitorV2ModelOptionMatches(selected, platform, display) {
			return true
		}
	}
	return false
}

func channelMonitorV2ModelSelectedForGroup(filter service.ChannelMonitorV2Filter, cfg service.ChannelMonitorV2Config, platform string, groupID int64, model string) bool {
	if len(filter.Models) == 0 {
		return true
	}
	display := channelMonitorV2DisplayModelForGroup(filter, cfg, platform, groupID, model)
	for _, selected := range filter.Models {
		if channelMonitorV2ModelOptionMatches(selected, platform, display) {
			return true
		}
	}
	return false
}
func channelMonitorV2ModelLabel(model string) string {
	if model == service.ChannelMonitorV2OtherModel {
		return "Other models"
	}
	return model
}

func channelMonitorV2CoveredMinutes(filter service.ChannelMonitorV2Filter, coverage service.ChannelMonitorV2Coverage) float64 {
	start := filter.Start
	if coverage.CoverageStart.After(start) {
		start = coverage.CoverageStart
	}
	end := filter.End
	if !coverage.DataThrough.IsZero() && coverage.DataThrough.Before(end) {
		end = coverage.DataThrough
	}
	if !start.Before(end) {
		return 1
	}
	return end.Sub(start).Minutes()
}

// Usage and error sources can have different retention windows. Composite
// health metrics must use their common interval; otherwise error rates mix
// unlike periods and RPM/TPM use a denominator shorter than their numerator.
func channelMonitorV2CommonCoverageFilter(filter service.ChannelMonitorV2Filter, coverage service.ChannelMonitorV2Coverage) service.ChannelMonitorV2Filter {
	if coverage.CoverageStart.After(filter.Start) {
		filter.Start = coverage.CoverageStart
	}
	if !coverage.DataThrough.IsZero() && coverage.DataThrough.Before(filter.End) {
		filter.End = coverage.DataThrough
	}
	return filter
}
func intersectStrings(a, b []string) []string {
	set := map[string]struct{}{}
	for _, v := range b {
		set[v] = struct{}{}
	}
	out := []string{}
	for _, v := range a {
		if _, ok := set[v]; ok {
			out = append(out, v)
		}
	}
	return out
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func intersectInt64(a, b []int64) []int64 {
	set := map[int64]struct{}{}
	for _, v := range b {
		set[v] = struct{}{}
	}
	out := []int64{}
	for _, v := range a {
		if _, ok := set[v]; ok {
			out = append(out, v)
		}
	}
	return out
}

// shiftSQLPlaceholders shifts existing positional placeholders by offset.
func shiftSQLPlaceholders(query string, offset int) string {
	for i := 64; i >= 1; i-- {
		query = strings.ReplaceAll(query, fmt.Sprintf("$%d", i), fmt.Sprintf("$%d", i+offset))
	}
	return query
}

type metricAccumulator struct {
	success, errors, upstreamAffected, upstreamAttempts, input, output, cacheCreation, cacheRead, cacheFilteredRead, cacheFilteredTotal, ttftSum, ttftCount, durationSum, durationCount int64
	hist                                                                                                                                                                                map[string]map[int64]int64
}

func newMetricAccumulator() *metricAccumulator {
	return &metricAccumulator{hist: map[string]map[int64]int64{"ttft": {}, "duration": {}}}
}
func (a *metricAccumulator) addFact(f channelMonitorV2Fact) {
	a.success += f.Success
	a.errors += f.Errors
	a.upstreamAffected += f.UpstreamAffected
	a.upstreamAttempts += f.UpstreamAttempts
	a.input += f.Input
	a.output += f.Output
	a.cacheCreation += f.CacheCreation
	a.cacheRead += f.CacheRead
	a.cacheFilteredRead += f.CacheFilteredRead
	a.cacheFilteredTotal += f.CacheFilteredTotal
	a.ttftSum += f.TTFTSum
	a.ttftCount += f.TTFTCount
	a.durationSum += f.DurationSum
	a.durationCount += f.DurationCount
}
func (a *metricAccumulator) addHistogramSample(metric string, upperBound, count int64) {
	if a.hist[metric] == nil {
		a.hist[metric] = map[int64]int64{}
	}
	a.hist[metric][upperBound] += count
}
func (a *metricAccumulator) mergeHistograms(other *metricAccumulator) {
	if a == nil || other == nil {
		return
	}
	for metric, bounds := range other.hist {
		for bound, count := range bounds {
			a.addHistogramSample(metric, bound, count)
		}
	}
}
func (a *metricAccumulator) metric(minutes float64, admin bool) service.ChannelMonitorV2Metric {
	requests := a.success + a.errors
	tokens := a.input + a.output + a.cacheCreation + a.cacheRead
	denom := a.input + a.cacheCreation + a.cacheRead
	cacheNum, cacheDenom := a.cacheRead, denom
	if a.cacheFilteredTotal > 0 {
		cacheNum = a.cacheFilteredRead
		if cacheNum < 0 {
			cacheNum = 0
		}
		if cacheNum > a.cacheFilteredTotal {
			cacheNum = a.cacheFilteredTotal
		}
		cacheDenom = a.cacheFilteredTotal
	}
	if minutes <= 0 {
		minutes = 1
	}
	m := service.ChannelMonitorV2Metric{SuccessRequests: a.success, ErrorRequests: a.errors, RequestCount: requests, InputTokens: a.input, OutputTokens: a.output, CacheCreationTokens: a.cacheCreation, CacheReadTokens: a.cacheRead, TokenCount: tokens, RPM: float64(requests) / minutes, TPM: float64(tokens) / minutes, CacheRateNumerator: cacheNum, CacheRateDenominator: cacheDenom, HasSamples: requests > 0, HasCacheSamples: cacheDenom > 0, TTFT: latencyMetric(a.ttftSum, a.ttftCount, a.hist["ttft"]), Duration: latencyMetric(a.durationSum, a.durationCount, a.hist["duration"])}
	if requests > 0 {
		m.ErrorRate = float64(a.errors) / float64(requests)
		m.SuccessRate = float64(a.success) / float64(requests)
	}
	if cacheDenom > 0 {
		m.CacheRate = float64(cacheNum) / float64(cacheDenom)
	}
	if admin {
		affected, attempts := a.upstreamAffected, a.upstreamAttempts
		m.UpstreamAffectedRequests = &affected
		m.UpstreamAttemptCount = &attempts
	}
	return m
}

const (
	// channelMonitorV2HistogramInfBound matches the ELSE 2147483647 (+Inf) bucket in
	// channelMonitorV2HistogramBoundSQL for samples exceeding the largest finite bucket (600s).
	channelMonitorV2HistogramInfBound       int64 = 2147483647
	channelMonitorV2HistogramMaxFiniteBound int64 = 600000
)

func latencyMetric(sum, count int64, hist map[int64]int64) service.ChannelMonitorV2Latency {
	result := service.ChannelMonitorV2Latency{SampleCount: count}
	if count > 0 {
		avg := float64(sum) / float64(count)
		result.AvgMs = &avg
	}
	result.P50Ms = resolveHistogramPercentile(hist, 0.50, result.AvgMs)
	result.P90Ms = resolveHistogramPercentile(hist, 0.90, result.AvgMs)
	result.P95Ms = resolveHistogramPercentile(hist, 0.95, result.AvgMs)
	return result
}

func resolveHistogramPercentile(hist map[int64]int64, p float64, avgMs *float64) *int64 {
	raw := rawHistPercentile(hist, p)
	if raw == nil {
		return nil
	}
	if *raw < channelMonitorV2HistogramInfBound {
		return raw
	}
	// Never expose the INT32_MAX (+Inf) overflow bucket sentinel (2147483647ms = 2147483.6s)
	// as a literal latency. When the bucket average also exceeds the last finite bound (600s),
	// surface the real rounded average; otherwise clamp to 600s so tail percentiles stay >= 600s.
	fallback := channelMonitorV2HistogramMaxFiniteBound
	if avgMs != nil && *avgMs > float64(fallback) {
		rounded := int64(math.Round(*avgMs))
		if rounded > fallback && rounded < channelMonitorV2HistogramInfBound {
			fallback = rounded
		}
	}
	return &fallback
}

func histPercentile(hist map[int64]int64, p float64) *int64 {
	return resolveHistogramPercentile(hist, p, nil)
}

func rawHistPercentile(hist map[int64]int64, p float64) *int64 {
	var total int64
	keys := make([]int64, 0, len(hist))
	for bound, count := range hist {
		keys = append(keys, bound)
		total += count
	}
	if total == 0 {
		return nil
	}
	sort.Slice(keys, func(i, j int) bool { return keys[i] < keys[j] })
	target := int64(float64(total)*p + 0.999999)
	var cumulative int64
	for _, bound := range keys {
		cumulative += hist[bound]
		if cumulative >= target {
			v := bound
			return &v
		}
	}
	v := keys[len(keys)-1]
	return &v
}

// applyIgnoredErrors rewrites ErrorRate so ignored categories do not inflate the
// scored error rate used by health. Absolute ErrorRequests / RequestCount stay
// for volume/RPM. SuccessRate remains true success/request (ignored errors are
// not treated as successes).
func applyIgnoredErrors(m *service.ChannelMonitorV2Metric, ignoredCount int64) {
	if m == nil || ignoredCount <= 0 || m.RequestCount <= 0 {
		return
	}
	if ignoredCount > m.ErrorRequests {
		ignoredCount = m.ErrorRequests
	}
	countedErrors := m.ErrorRequests - ignoredCount
	if countedErrors < 0 {
		countedErrors = 0
	}
	m.ErrorRate = float64(countedErrors) / float64(m.RequestCount)
	// Keep SuccessRate = SuccessRequests / RequestCount when absolute success is
	// known; fall back to residual only if SuccessRequests was never populated.
	if m.SuccessRequests > 0 || m.ErrorRequests >= m.RequestCount {
		m.SuccessRate = float64(m.SuccessRequests) / float64(m.RequestCount)
	}
	if m.SuccessRate < 0 {
		m.SuccessRate = 0
	}
	if m.SuccessRate > 1 {
		m.SuccessRate = 1
	}
}

// loadIgnoredErrorCounts returns per-bucket and total ignored error request counts
// for categories listed in cfg.IgnoredErrorCategories. Buckets use the same
// date_bin alignment as loadFacts when filter.Bucket is set.
func (r *channelMonitorV2Repository) loadIgnoredErrorCounts(
	ctx context.Context,
	filter service.ChannelMonitorV2Filter,
	cfg service.ChannelMonitorV2Config,
) (byBucket map[time.Time]int64, total int64, err error) {
	byBucket = map[time.Time]int64{}
	if len(cfg.IgnoredErrorCategories) == 0 {
		return byBucket, 0, nil
	}
	where, args, bucketSeconds := channelMonitorV2WhereWithRollup(filter, cfg, "e")
	needModel := len(filter.Models) > 0
	needModelGroupID := needModel && channelMonitorV2HasExtraSelfOp(filter)
	bucketExpr := "e.bucket_start"
	if filter.Bucket > 0 && bucketSeconds == 0 {
		args = append([]any{fmt.Sprintf("%d seconds", int(filter.Bucket.Seconds()))}, args...)
		where = shiftSQLPlaceholders(where, 1)
		bucketExpr = channelMonitorV2DateBinExpr("e.bucket_start")
	}
	platformExpr, modelExpr, groupBy := "''", "''", bucketExpr
	if needModel {
		platformExpr, modelExpr = "e.platform", "e.model"
		groupBy = bucketExpr + ", e.platform, e.model"
		if needModelGroupID {
			groupBy = bucketExpr + ", e.platform, e.group_id, e.model"
		}
	}
	args = append(args, pq.Array(cfg.IgnoredErrorCategories), service.ChannelMonitorV2TaxonomyVersion)
	catIdx := len(args) - 1
	taxIdx := len(args)
	var query string
	if needModelGroupID {
		query = fmt.Sprintf(
			`SELECT %s, %s, e.group_id, %s, SUM(e.error_requests)::bigint
		 FROM `+channelMonitorV2ErrorMetricsTable(filter)+` e %s
		 AND e.error_category = ANY($%d) AND e.taxonomy_version = $%d
		 GROUP BY %s`,
			bucketExpr, platformExpr, modelExpr, where, catIdx, taxIdx, groupBy,
		)
	} else {
		query = fmt.Sprintf(
			`SELECT %s, %s, %s, SUM(e.error_requests)::bigint
		 FROM `+channelMonitorV2ErrorMetricsTable(filter)+` e %s
		 AND e.error_category = ANY($%d) AND e.taxonomy_version = $%d
		 GROUP BY %s`,
			bucketExpr, platformExpr, modelExpr, where, catIdx, taxIdx, groupBy,
		)
	}
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return byBucket, 0, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var bucket time.Time
		var platform, model string
		var groupID, count int64
		var scanErr error
		if needModelGroupID {
			scanErr = rows.Scan(&bucket, &platform, &groupID, &model, &count)
		} else {
			scanErr = rows.Scan(&bucket, &platform, &model, &count)
		}
		if scanErr != nil {
			return byBucket, 0, scanErr
		}
		if needModel && !channelMonitorV2ModelSelectedForGroup(filter, cfg, platform, groupID, model) {
			continue
		}
		key := bucket.UTC().Round(0)
		byBucket[key] += count
		total += count
	}
	return byBucket, total, rows.Err()
}

// loadIgnoredErrorCountsByPlatformModel keys are platform + "\x00" + display model.
func (r *channelMonitorV2Repository) loadIgnoredErrorCountsByPlatformModel(
	ctx context.Context,
	filter service.ChannelMonitorV2Filter,
	cfg service.ChannelMonitorV2Config,
) (byPM map[string]int64, total int64, err error) {
	byPM = map[string]int64{}
	if len(cfg.IgnoredErrorCategories) == 0 {
		return byPM, 0, nil
	}
	where, args, _ := channelMonitorV2WhereWithRollup(filter, cfg, "e")
	needGroupID := channelMonitorV2HasExtraSelfOp(filter)
	args = append(args, pq.Array(cfg.IgnoredErrorCategories), service.ChannelMonitorV2TaxonomyVersion)
	catIdx := len(args) - 1
	taxIdx := len(args)
	var query string
	if needGroupID {
		query = fmt.Sprintf(
			`SELECT e.platform, e.group_id, e.model, SUM(e.error_requests)
		 FROM `+channelMonitorV2ErrorMetricsTable(filter)+` e %s
		 AND e.error_category = ANY($%d) AND e.taxonomy_version = $%d
		 GROUP BY e.platform, e.group_id, e.model`,
			where, catIdx, taxIdx,
		)
	} else {
		query = fmt.Sprintf(
			`SELECT e.platform, e.model, SUM(e.error_requests)
		 FROM `+channelMonitorV2ErrorMetricsTable(filter)+` e %s
		 AND e.error_category = ANY($%d) AND e.taxonomy_version = $%d
		 GROUP BY e.platform, e.model`,
			where, catIdx, taxIdx,
		)
	}
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return byPM, 0, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var platform, model string
		var groupID, count int64
		var scanErr error
		if needGroupID {
			scanErr = rows.Scan(&platform, &groupID, &model, &count)
		} else {
			scanErr = rows.Scan(&platform, &model, &count)
		}
		if scanErr != nil {
			return byPM, 0, scanErr
		}
		if !channelMonitorV2ModelSelectedForGroup(filter, cfg, platform, groupID, model) {
			continue
		}
		display := channelMonitorV2DisplayModelForGroup(filter, cfg, platform, groupID, model)
		byPM[platform+"\x00"+display] += count
		total += count
	}
	return byPM, total, rows.Err()
}

// loadIgnoredErrorCountsByMatrixKey returns ignored counts keyed by matrix dimension
// and by (dimension, bucket). Uses the same date_bin alignment as GetMatrix facts.
func (r *channelMonitorV2Repository) loadIgnoredErrorCountsByMatrixKey(
	ctx context.Context,
	filter service.ChannelMonitorV2Filter,
	cfg service.ChannelMonitorV2Config,
	groupBy service.ChannelMonitorV2GroupBy,
) (byDimBucket map[channelMonitorV2MatrixKey]map[time.Time]int64, byDim map[channelMonitorV2MatrixKey]int64, err error) {
	byDimBucket = map[channelMonitorV2MatrixKey]map[time.Time]int64{}
	byDim = map[channelMonitorV2MatrixKey]int64{}
	if len(cfg.IgnoredErrorCategories) == 0 {
		return byDimBucket, byDim, nil
	}
	where, args, bucketSeconds := channelMonitorV2WhereWithRollup(filter, cfg, "e")
	needsGroup := groupBy == service.ChannelMonitorV2GroupByPlatformGroup || groupBy == service.ChannelMonitorV2GroupByPlatformGroupModel
	needsModel := len(filter.Models) > 0 || groupBy == service.ChannelMonitorV2GroupByPlatformModel || groupBy == service.ChannelMonitorV2GroupByPlatformGroupModel
	needsGroupID := needsGroup || (needsModel && channelMonitorV2HasExtraSelfOp(filter))
	if needsGroup {
		where += " AND e.group_id > 0"
	}
	bucketExpr := "e.bucket_start"
	if filter.Bucket > 0 && bucketSeconds == 0 {
		args = append([]any{fmt.Sprintf("%d seconds", int(filter.Bucket.Seconds()))}, args...)
		where = shiftSQLPlaceholders(where, 1)
		bucketExpr = channelMonitorV2DateBinExpr("e.bucket_start")
	}
	groupCols := []string{bucketExpr, "e.platform"}
	groupIDExpr := "0::bigint"
	if needsGroupID {
		groupIDExpr = "e.group_id"
		groupCols = append(groupCols, "e.group_id")
	}
	modelExpr := "''"
	if needsModel {
		modelExpr = "e.model"
		groupCols = append(groupCols, "e.model")
	}
	groupSQL := strings.Join(groupCols, ", ")
	args = append(args, pq.Array(cfg.IgnoredErrorCategories), service.ChannelMonitorV2TaxonomyVersion)
	catIdx := len(args) - 1
	taxIdx := len(args)
	query := fmt.Sprintf(
		`SELECT %s, e.platform, %s, %s, SUM(e.error_requests)::bigint
		 FROM `+channelMonitorV2ErrorMetricsTable(filter)+` e %s
		 AND e.error_category = ANY($%d) AND e.taxonomy_version = $%d
		 GROUP BY %s`,
		bucketExpr, groupIDExpr, modelExpr, where, catIdx, taxIdx, groupSQL,
	)
	rows, err := r.db.QueryContext(ctx, query, args...)
	if err != nil {
		return byDimBucket, byDim, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var bucket time.Time
		var platform, model string
		var groupID, count int64
		if err := rows.Scan(&bucket, &platform, &groupID, &model, &count); err != nil {
			return byDimBucket, byDim, err
		}
		if needsModel && !channelMonitorV2ModelSelectedForGroup(filter, cfg, platform, groupID, model) {
			continue
		}
		bucketKey := bucket.UTC().Round(0)
		key := channelMonitorV2MatrixDimensionKeyForGroup(groupBy, filter, cfg, platform, groupID, model)
		byDim[key] += count
		if byDimBucket[key] == nil {
			byDimBucket[key] = map[time.Time]int64{}
		}
		byDimBucket[key][bucketKey] += count
	}
	return byDimBucket, byDim, rows.Err()
}
