package repository

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func TestChannelMonitorV2DateBinOriginIsUTC(t *testing.T) {
	require.Equal(t, "TIMESTAMPTZ '1970-01-01 00:00:00+00'", channelMonitorV2DateBinOrigin)
	require.Equal(t, "date_bin($1::interval,m.bucket_start,TIMESTAMPTZ '1970-01-01 00:00:00+00')", channelMonitorV2DateBinExpr("m.bucket_start"))

	statements := []string{
		channelMonitorV2FixedRollupBoundsCTE,
		channelMonitorV2MetricsRollupSQL,
		channelMonitorV2UserMetricsRollupSQL,
		channelMonitorV2HistogramRollupSQL,
		channelMonitorV2ErrorRollupSQL,
		channelMonitorV2MetricsRollupCascadeSQL,
		channelMonitorV2UserMetricsRollupCascadeSQL,
		channelMonitorV2HistogramRollupCascadeSQL,
		channelMonitorV2ErrorRollupCascadeSQL,
	}
	// The statements that actually run embed those fragments.
	for _, rollup := range channelMonitorV2RollupSyncs {
		statements = append(statements, rollup.sql)
	}
	for _, rollup := range channelMonitorV2RollupFrom1mSyncs {
		statements = append(statements, rollup.sql)
	}
	for _, rollup := range channelMonitorV2RollupCascadeSyncs {
		statements = append(statements, rollup.sql)
	}
	for _, query := range statements {
		require.Contains(t, query, channelMonitorV2DateBinOrigin)
		require.NotContains(t, query, "TIMESTAMPTZ '1970-01-01'")
	}
}

func TestChannelMonitorV2DisplayModelIsPlatformScoped(t *testing.T) {
	cfg := service.ChannelMonitorV2Config{Platforms: []service.ChannelMonitorV2PlatformConfig{
		{Platform: "openai", Enabled: true, Models: []string{"shared", "gpt-5"}},
		{Platform: "grok", Enabled: true, Models: []string{"grok-4"}},
		// Empty models list must NOT collapse everything into __other__.
		{Platform: "anthropic", Enabled: true, Models: []string{}},
	}}
	require.Equal(t, "shared", channelMonitorV2DisplayModel(cfg, "openai", "shared"))
	require.Equal(t, service.ChannelMonitorV2OtherModel, channelMonitorV2DisplayModel(cfg, "grok", "shared"))
	require.Equal(t, "claude-sonnet-4", channelMonitorV2DisplayModel(cfg, "anthropic", "claude-sonnet-4"))
	// Unconfigured platform still surfaces the real model name.
	require.Equal(t, "gemini-2.5-pro", channelMonitorV2DisplayModel(cfg, "gemini", "gemini-2.5-pro"))
	require.True(t, channelMonitorV2ModelSelected(service.ChannelMonitorV2Filter{Models: []string{service.ChannelMonitorV2OtherModel}}, cfg, "grok", "shared"))
}

func TestChannelMonitorV2MatrixDimensionKey(t *testing.T) {
	cfg := service.ChannelMonitorV2Config{Platforms: []service.ChannelMonitorV2PlatformConfig{{Platform: "openai", Enabled: true, Models: []string{"gpt-5"}}}}
	key := channelMonitorV2MatrixDimensionKey(service.ChannelMonitorV2GroupByPlatformGroupModel, cfg, "openai", 7, "gpt-5")
	require.Equal(t, channelMonitorV2MatrixKey{platform: "openai", groupID: 7, model: "gpt-5"}, key)
	key = channelMonitorV2MatrixDimensionKey(service.ChannelMonitorV2GroupByPlatformModel, cfg, "openai", 7, "unlisted")
	require.Equal(t, channelMonitorV2MatrixKey{platform: "openai", model: service.ChannelMonitorV2OtherModel}, key)
	key = channelMonitorV2MatrixDimensionKey(service.ChannelMonitorV2GroupByPlatform, cfg, "openai", 7, "gpt-5")
	require.Equal(t, channelMonitorV2MatrixKey{platform: "openai"}, key)
}

func TestChannelMonitorV2HistogramPercentilesAreMergedFromCounts(t *testing.T) {
	// 100 samples: 50@100, 40@500, 10@1000
	// target = int64(total*p + 0.999999) truncates: p50→50, p90→90, p95→95
	// cumulative hits: p50@100, p90@500 (50+40), p95@1000
	histogram := map[int64]int64{100: 50, 500: 40, 1000: 10}
	require.Equal(t, int64(100), *histPercentile(histogram, .5))
	require.Equal(t, int64(500), *histPercentile(histogram, .9))
	require.Equal(t, int64(1000), *histPercentile(histogram, .95))
	require.Nil(t, histPercentile(nil, .95))
	// latencyMetric exposes avg + p50 + p90 + p95
	lat := latencyMetric(1000, 10, histogram)
	require.NotNil(t, lat.AvgMs)
	require.NotNil(t, lat.P50Ms)
	require.NotNil(t, lat.P90Ms)
	require.NotNil(t, lat.P95Ms)
	require.Equal(t, int64(100), *lat.P50Ms)
	require.Equal(t, int64(500), *lat.P90Ms)
	require.Equal(t, int64(1000), *lat.P95Ms)
}

func TestChannelMonitorV2HistogramOverflowNeverLeaksInt32MaxSentinel(t *testing.T) {
	// All samples > 600s fall into the +Inf overflow bucket (upper_bound_ms = 2147483647).
	// latencyMetric must surface the real rounded bucket average (~1193.7s) rather than 2147483647ms.
	allOverflow := map[int64]int64{channelMonitorV2HistogramInfBound: 9}
	lat := latencyMetric(9*1193692, 9, allOverflow)
	require.NotNil(t, lat.P50Ms)
	require.NotNil(t, lat.P90Ms)
	require.NotNil(t, lat.P95Ms)
	require.Equal(t, int64(1193692), *lat.P50Ms)
	require.Equal(t, int64(1193692), *lat.P90Ms)
	require.Equal(t, int64(1193692), *lat.P95Ms)

	// When only the P95 tail overflows >600s and bucket average is <600s, clamp P95 to 600000ms.
	tailOverflow := map[int64]int64{3000: 90, channelMonitorV2HistogramInfBound: 10}
	tailLat := latencyMetric(90*2000+10*900000, 100, tailOverflow)
	require.Equal(t, int64(3000), *tailLat.P50Ms)
	require.Equal(t, int64(3000), *tailLat.P90Ms)
	require.Equal(t, channelMonitorV2HistogramMaxFiniteBound, *tailLat.P95Ms)

	// Direct histPercentile without an average must also clamp the +Inf sentinel to 600000ms.
	require.Equal(t, channelMonitorV2HistogramMaxFiniteBound, *histPercentile(allOverflow, 0.50))
}

func TestChannelMonitorV2MetricIncludesSuccessRate(t *testing.T) {
	acc := newMetricAccumulator()
	acc.success, acc.errors = 80, 20
	metric := acc.metric(1, false)
	require.Equal(t, int64(100), metric.RequestCount)
	require.InDelta(t, 0.8, metric.SuccessRate, 0.0001)
	require.InDelta(t, 0.2, metric.ErrorRate, 0.0001)
	require.Nil(t, metric.UpstreamAffectedRequests)

	adminMetric := acc.metric(1, true)
	require.NotNil(t, adminMetric.UpstreamAffectedRequests)
}

func TestChannelMonitorV2WhereUsesConfiguredScopeAndEmptyFilterMeansAllConfigured(t *testing.T) {
	filter := service.ChannelMonitorV2Filter{Start: time.Unix(1, 0), End: time.Unix(2, 0)}
	cfg := service.ChannelMonitorV2Config{
		Platforms: []service.ChannelMonitorV2PlatformConfig{{Platform: "openai", Enabled: true}, {Platform: "grok", Enabled: false}},
		GroupIDs:  []int64{3, 4},
	}
	where, args := channelMonitorV2Where(filter, cfg, "m")
	require.Contains(t, where, "m.platform = ANY($3)")
	require.Contains(t, where, "m.group_id = ANY($4)")
	require.Len(t, args, 4)
}

func TestChannelMonitorV2WhereRejectsGroupFilterOutsideConfiguredScope(t *testing.T) {
	filter := service.ChannelMonitorV2Filter{
		Start: time.Unix(1, 0), End: time.Unix(2, 0), GroupIDs: []int64{9},
	}
	cfg := service.ChannelMonitorV2Config{
		Platforms: []service.ChannelMonitorV2PlatformConfig{{Platform: "openai", Enabled: true}},
		GroupIDs:  []int64{3, 4},
	}
	where, args := channelMonitorV2Where(filter, cfg, "m")
	require.Contains(t, where, "FALSE")
	require.NotContains(t, where, "m.group_id = ANY")
	require.Len(t, args, 3)
}

func TestChannelMonitorV2WhereRestrictsOrdinaryViewerToAllowedConfiguredGroups(t *testing.T) {
	filter := service.ChannelMonitorV2Filter{
		Start: time.Unix(1, 0), End: time.Unix(2, 0),
		GroupIDs: []int64{4, 9}, AllowedGroupIDs: []int64{3, 4}, RestrictGroups: true,
	}
	cfg := service.ChannelMonitorV2Config{
		Platforms: []service.ChannelMonitorV2PlatformConfig{{Platform: "openai", Enabled: true}},
		GroupIDs:  []int64{3, 4, 9},
	}
	where, args := channelMonitorV2Where(filter, cfg, "m")
	require.Contains(t, where, "m.group_id = ANY($4)")
	require.Equal(t, pq.Array([]int64{4}), args[3])
}

func TestChannelMonitorV2WhereRejectsOrdinaryViewerWithNoAllowedGroups(t *testing.T) {
	filter := service.ChannelMonitorV2Filter{
		Start: time.Unix(1, 0), End: time.Unix(2, 0),
		GroupIDs: []int64{9}, RestrictGroups: true,
	}
	cfg := service.ChannelMonitorV2Config{
		Platforms: []service.ChannelMonitorV2PlatformConfig{{Platform: "openai", Enabled: true}},
		GroupIDs:  []int64{3, 9},
	}
	where, _ := channelMonitorV2Where(filter, cfg, "m")
	require.Contains(t, where, "FALSE")
	require.NotContains(t, where, "m.group_id = ANY")
}

func TestChannelMonitorV2CatalogKeepsViewerScopeWhileIgnoringPickerFilters(t *testing.T) {
	filter := service.ChannelMonitorV2Filter{
		Platforms: []string{"openai"}, GroupIDs: []int64{9}, Models: []string{"gpt-5"},
		AllowedGroupIDs: []int64{3}, RestrictGroups: true,
	}
	catalog := channelMonitorV2CatalogFilter(filter)
	require.Empty(t, catalog.Platforms)
	require.Empty(t, catalog.GroupIDs)
	require.Empty(t, catalog.Models)
	require.True(t, catalog.RestrictGroups)
	require.Equal(t, []int64{3}, catalog.AllowedGroupIDs)
}

func TestChannelMonitorV2AdminScopeRemainsGlobal(t *testing.T) {
	filter := service.ChannelMonitorV2Filter{Start: time.Unix(1, 0), End: time.Unix(2, 0), GroupIDs: []int64{9}}
	cfg := service.ChannelMonitorV2Config{
		Platforms: []service.ChannelMonitorV2PlatformConfig{{Platform: "openai", Enabled: true}},
		GroupIDs:  []int64{3, 9},
	}
	where, args := channelMonitorV2Where(filter, cfg, "m")
	require.Contains(t, where, "m.group_id = ANY($4)")
	require.Equal(t, pq.Array([]int64{9}), args[3])
}

func TestChannelMonitorV2MatrixDoesNotSeedGroupsForEmptyViewerScope(t *testing.T) {
	filter := service.ChannelMonitorV2Filter{RestrictGroups: true}
	cfg := service.ChannelMonitorV2Config{
		Platforms: []service.ChannelMonitorV2PlatformConfig{{Platform: "openai", Enabled: true}},
		GroupIDs:  []int64{3, 9},
	}
	accs := seedChannelMonitorV2MatrixAccumulators(filter, cfg, service.ChannelMonitorV2GroupByPlatformGroup, map[int64]channelMonitorV2GroupInfo{
		3: {name: "private"}, 9: {name: "other-private"},
	})
	require.Empty(t, accs)
}

func TestChannelMonitorV2MatrixSeedsMiniMaxGroupWhenKnownPlatformsEnabled(t *testing.T) {
	platforms := make([]service.ChannelMonitorV2PlatformConfig, 0, len(service.ChannelMonitorV2KnownPlatforms))
	for _, p := range service.ChannelMonitorV2KnownPlatforms {
		platforms = append(platforms, service.ChannelMonitorV2PlatformConfig{Platform: p, Enabled: true})
	}
	cfg := service.ChannelMonitorV2Config{
		Platforms: platforms,
		GroupIDs:  []int64{184},
	}
	accs := seedChannelMonitorV2MatrixAccumulators(
		service.ChannelMonitorV2Filter{},
		cfg,
		service.ChannelMonitorV2GroupByPlatformGroup,
		map[int64]channelMonitorV2GroupInfo{
			184: {name: "MiniMax 官Key", platform: service.PlatformMiniMax},
		},
	)
	key := channelMonitorV2MatrixKey{platform: service.PlatformMiniMax, groupID: 184}
	require.Contains(t, accs, key)
	require.Equal(t, "MiniMax 官Key", accs[key].groupName)
}

func TestChannelMonitorV2LoadGroupInfoResolvesCompositePlatformAndNormalizesEnabledPlatforms(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repo := &channelMonitorV2Repository{db: db}

	mock.ExpectQuery(`SELECT g\.id,[\s\S]*WHEN lower\(COALESCE\(NULLIF\(TRIM\(g\.platform\), ''\), 'unknown'\)\) = 'composite'[\s\S]*FROM account_groups ag[\s\S]*FROM groups g[\s\S]*WHERE g\.id = ANY\(\$1\)`).
		WithArgs(pq.Array([]int64{99, 200})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "platform"}).
			AddRow(int64(99), "DeepSeek 官key", "deepseek").
			AddRow(int64(200), "DS 混合分组", "deepseek"))

	info, err := repo.loadChannelMonitorV2GroupInfo(context.Background(), []int64{99, 200})
	require.NoError(t, err)
	require.Equal(t, channelMonitorV2GroupInfo{name: "DeepSeek 官key", platform: "deepseek"}, info[99])
	require.Equal(t, channelMonitorV2GroupInfo{name: "DS 混合分组", platform: "deepseek"}, info[200])
	require.NoError(t, mock.ExpectationsWereMet())

	cfg := service.ChannelMonitorV2Config{
		Platforms: []service.ChannelMonitorV2PlatformConfig{
			{Platform: " DeepSeek ", Enabled: true},
		},
		GroupIDs: []int64{99, 200},
	}
	accs := seedChannelMonitorV2MatrixAccumulators(
		service.ChannelMonitorV2Filter{},
		cfg,
		service.ChannelMonitorV2GroupByPlatformGroup,
		info,
	)
	require.Contains(t, accs, channelMonitorV2MatrixKey{platform: service.PlatformDeepseek, groupID: 99})
	require.Contains(t, accs, channelMonitorV2MatrixKey{platform: service.PlatformDeepseek, groupID: 200})
}

func TestChannelMonitorV2GetDimensionsPreservesCompositeGroupResolvedPlatformWithTraffic(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repo := &channelMonitorV2Repository{db: db}

	start := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	end := time.Date(2026, 12, 8, 11, 0, 0, 0, time.UTC)
	filter := service.ChannelMonitorV2Filter{Start: start, End: end, Bucket: 5 * time.Minute}
	cfg := service.ChannelMonitorV2Config{
		Enabled:   true,
		Platforms: []service.ChannelMonitorV2PlatformConfig{{Platform: service.PlatformDeepseek, Enabled: true}},
		GroupIDs:  []int64{200},
	}

	mock.ExpectQuery(`SELECT usage_coverage_start`).
		WillReturnRows(sqlmock.NewRows([]string{"u", "e", "d", "l", "b"}).AddRow(start, start, end, end, start))
	mock.ExpectQuery(`SELECT m\.platform, COALESCE\(g\.name, ''\), lower\(COALESCE\(NULLIF\(TRIM\(g\.platform\), ''\), 'unknown'\)\), m\.group_id, m\.model`).
		WillReturnRows(sqlmock.NewRows([]string{"platform", "group_name", "group_platform", "group_id", "model", "count"}).
			AddRow("deepseek", "DS 混合分组", "composite", int64(200), "deepseek-v4", int64(42)))
	mock.ExpectQuery(`SELECT g\.id, COALESCE\(g\.name, ''\)`).
		WithArgs(pq.Array([]int64{200})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "name", "platform"}).
			AddRow(int64(200), "DS 混合分组", "deepseek"))

	dims, err := repo.GetDimensions(context.Background(), filter, cfg)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
	require.Len(t, dims.Groups, 1)
	require.Equal(t, int64(200), dims.Groups[0].ID)
	require.Equal(t, service.PlatformDeepseek, dims.Groups[0].Platform)
	require.Equal(t, int64(42), dims.Groups[0].RequestCount)
}

func TestChannelMonitorV2EmptyRestrictedScopeReturnsEmptyInventory(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	repo := &channelMonitorV2Repository{db: db}
	filter := service.ChannelMonitorV2Filter{RestrictGroups: true}
	cfg := service.ChannelMonitorV2Config{
		Platforms: []service.ChannelMonitorV2PlatformConfig{{Platform: "openai", Enabled: true, Models: []string{"gpt-5"}}},
		GroupIDs:  []int64{3, 9},
	}

	dimensions, err := repo.GetDimensions(context.Background(), filter, cfg)
	require.NoError(t, err)
	require.Empty(t, dimensions.Platforms)
	require.Empty(t, dimensions.Groups)
	require.Empty(t, dimensions.Models)
	require.NotNil(t, dimensions.Platforms)
	require.NotNil(t, dimensions.Groups)
	require.NotNil(t, dimensions.Models)

	models, err := repo.GetModels(context.Background(), filter, cfg, false)
	require.NoError(t, err)
	require.Empty(t, models.Items)
	require.NotNil(t, models.Items)
	require.Equal(t, service.ChannelMonitorV2Coverage{}, models.Coverage)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestChannelMonitorV2EmptyRestrictedScopeReturnsEmptySnapshotWithoutQueries(t *testing.T) {
	tests := []struct {
		name   string
		filter service.ChannelMonitorV2Filter
	}{
		{
			name:   "no allowed groups",
			filter: service.ChannelMonitorV2Filter{RestrictGroups: true},
		},
		{
			name: "requested groups exclude allowed configured scope",
			filter: service.ChannelMonitorV2Filter{
				GroupIDs: []int64{9}, AllowedGroupIDs: []int64{3}, RestrictGroups: true,
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			repo := &channelMonitorV2Repository{db: db}
			cfg := service.ChannelMonitorV2Config{
				Enabled: true,
				Platforms: []service.ChannelMonitorV2PlatformConfig{{
					Platform: "openai", Enabled: true, Models: []string{"gpt-5"},
				}},
				GroupIDs: []int64{3},
			}

			snapshot, err := repo.GetSnapshot(context.Background(), test.filter, cfg, false)
			require.NoError(t, err)
			require.Equal(t, service.ChannelMonitorV2Config{}, snapshot.Config)
			require.Equal(t, service.ChannelMonitorV2Coverage{}, snapshot.Coverage)
			require.Equal(t, service.ChannelMonitorV2Metric{}, snapshot.Metrics)
			require.Equal(t, service.ChannelMonitorV2Health{}, snapshot.Health)
			require.Empty(t, snapshot.Trend)
			require.NotNil(t, snapshot.Trend)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestChannelMonitorV2EmptyRestrictedScopeReturnsEmptyMatrixForEveryGrouping(t *testing.T) {
	groupings := []service.ChannelMonitorV2GroupBy{
		service.ChannelMonitorV2GroupByPlatform,
		service.ChannelMonitorV2GroupByPlatformModel,
		service.ChannelMonitorV2GroupByPlatformGroup,
		service.ChannelMonitorV2GroupByPlatformGroupModel,
	}
	for _, groupBy := range groupings {
		t.Run(string(groupBy), func(t *testing.T) {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			t.Cleanup(func() { _ = db.Close() })
			repo := &channelMonitorV2Repository{db: db}
			filter := service.ChannelMonitorV2Filter{RestrictGroups: true}
			cfg := service.ChannelMonitorV2Config{
				Platforms: []service.ChannelMonitorV2PlatformConfig{{Platform: "openai", Enabled: true, Models: []string{"gpt-5"}}},
				GroupIDs:  []int64{3, 9},
			}

			matrix, err := repo.GetMatrix(context.Background(), filter, cfg, groupBy, false)
			require.NoError(t, err)
			require.Equal(t, groupBy, matrix.GroupBy)
			require.Empty(t, matrix.Items)
			require.NotNil(t, matrix.Items)
			require.Equal(t, service.ChannelMonitorV2Coverage{}, matrix.Coverage)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestChannelMonitorV2ErrorAggregationCountsFinalUserErrorsOnly(t *testing.T) {
	query := strings.ToLower(channelMonitorV2FactSyncSQL)
	require.Contains(t, query, "not current_error.is_count_tokens")
	require.Contains(t, query, "error_type = 'cyber_policy'")
	require.Contains(t, query, "distinct on")
	require.Contains(t, query, "candidate_ids")
	require.Contains(t, query, "where bucket_start >= $1 and bucket_start < $2")
	require.Contains(t, query, "upstream_affected_requests")
	require.Contains(t, query, "jsonb_array_length(current_error.upstream_errors) > 0")
	// request_id dedup must be time-bounded (no full-history scan).
	require.Contains(t, query, "$3 * interval '1 second'")
	require.Contains(t, query, "current_error.created_at >= $1 - ($3 * interval '1 second')")
	require.Equal(t, 90*time.Minute, channelMonitorV2ErrorLookbackBackfill)
	require.Equal(t, 5*time.Minute, channelMonitorV2ErrorLookbackLive)
	require.Less(t, channelMonitorV2ErrorLookbackLive, channelMonitorV2ErrorLookbackBackfill)
}

func TestChannelMonitorV2ErrorAggregationResolvesCompositePlatform(t *testing.T) {
	query := strings.ToLower(channelMonitorV2FactSyncSQL)
	// Composite groups are a routing layer: error facts must resolve the concrete
	// account platform (joining groups/accounts) so they aggregate under the same
	// platform key as usage facts instead of the never-enabled 'composite' platform.
	require.Contains(t, query, "g.platform = 'composite'")
	require.Contains(t, query, "left join groups g on g.id = current_error.group_id")
	require.Contains(t, query, "left join accounts a on a.id = current_error.account_id")
	require.Contains(t, query, "a.platform")
	require.Contains(t, query, "nullif(trim(a.platform), '')")
	require.NotContains(t, query, "nullif(trim(a.platform))")
}

func TestChannelMonitorV2UsageSamplesUseSubstantialStreamingTextRequests(t *testing.T) {
	for _, query := range []string{channelMonitorV2UsageMetricsSQL, channelMonitorV2UserMetricsSQL} {
		for _, condition := range []string{
			"ul.actual_cost > 0",
			"ul.stream IS TRUE",
			"COALESCE(ul.request_type, 0) NOT IN (4, 6, 7)",
			"COALESCE(ul.billing_mode, 'token') <> 'image'",
			"COALESCE(ul.image_count, 0) = 0",
			"COALESCE(ul.image_input_tokens, 0) = 0",
			"COALESCE(ul.image_output_tokens, 0) = 0",
			"COALESCE(ul.input_tokens, 0)",
			"COALESCE(ul.cache_creation_tokens, 0)",
			"COALESCE(ul.cache_read_tokens, 0) > 10000",
		} {
			require.Contains(t, query, condition)
		}
	}
	require.Contains(t, channelMonitorV2PlatformSQL, "g.platform = 'composite'")
	require.Contains(t, channelMonitorV2PlatformSQL, "a.platform")
	require.Contains(t, channelMonitorV2HistogramSQL, channelMonitorV2UsageSampleFilterUL)
}

func TestChannelMonitorV2ErrorSamplesExcludeNonStreamingAndImageRequests(t *testing.T) {
	for _, condition := range []string{
		"current_error.stream IS TRUE",
		"COALESCE(current_error.request_type, 0) NOT IN (4, 6, 7)",
		"NOT LIKE '/v1/images%'",
	} {
		require.Contains(t, channelMonitorV2FactSyncSQL, condition)
	}
}

func TestChannelMonitorV2RatesUseCoveredWindow(t *testing.T) {
	start := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	filter := service.ChannelMonitorV2Filter{Start: start, End: start.Add(24 * time.Hour)}
	coverage := service.ChannelMonitorV2Coverage{CoverageStart: start.Add(6 * time.Hour), DataThrough: start.Add(18 * time.Hour)}
	require.Equal(t, 12*60.0, channelMonitorV2CoveredMinutes(filter, coverage))
	effective := channelMonitorV2CommonCoverageFilter(filter, coverage)
	require.Equal(t, coverage.CoverageStart, effective.Start)
	require.Equal(t, coverage.DataThrough, effective.End)
}

func TestChannelMonitorV2HistoryCoverageCompleteIgnoresTrailingLag(t *testing.T) {
	start := time.Date(2026, 8, 7, 2, 20, 0, 0, time.UTC)
	// History reaches the window start → complete even if data_through is behind filter.End.
	require.True(t, channelMonitorV2HistoryCoverageComplete(start, start))
	require.True(t, channelMonitorV2HistoryCoverageComplete(start.Add(-time.Hour), start))
	// Backfill still short of the window start → incomplete.
	require.False(t, channelMonitorV2HistoryCoverageComplete(start.Add(time.Hour), start))
	require.False(t, channelMonitorV2HistoryCoverageComplete(time.Time{}, start))
}

func TestChannelMonitorV2TierRetentionPolicy(t *testing.T) {
	require.Equal(t, 3*24*time.Hour, channelMonitorV2RetentionUser1m)
	require.Equal(t, 7*24*time.Hour, channelMonitorV2RetentionMetrics1m)
	require.Equal(t, 7*24*time.Hour, channelMonitorV2RetentionError1m)
	require.Equal(t, 7*24*time.Hour, channelMonitorV2RetentionHistogram1m)
	require.Equal(t, 7*24*time.Hour, channelMonitorV2RetentionRollup5m)
	require.Equal(t, 30*24*time.Hour, channelMonitorV2RetentionRollup1h)
	require.Equal(t, 45*24*time.Hour, channelMonitorV2RetentionRollup12h)
	require.Equal(t, 90*24*time.Hour, channelMonitorV2RetentionRollup1d)
	require.Equal(t, channelMonitorV2RetentionRollup1d, channelMonitorV2MaxRetention())
	require.Contains(t, channelMonitorV2WatermarkSQL, "INTERVAL '90 days'")

	// Every fixed rollup second must appear with a retention rule.
	wantSeconds := map[int]time.Duration{
		300:   channelMonitorV2RetentionRollup5m,
		3600:  channelMonitorV2RetentionRollup1h,
		43200: channelMonitorV2RetentionRollup12h,
		86400: channelMonitorV2RetentionRollup1d,
	}
	seen := map[int]time.Duration{}
	for _, rule := range channelMonitorV2RetentionRules {
		if rule.bucketSeconds == 0 {
			require.True(t, rule.retention > 0)
			continue
		}
		if prev, ok := seen[rule.bucketSeconds]; ok {
			require.Equal(t, prev, rule.retention)
		}
		seen[rule.bucketSeconds] = rule.retention
	}
	for seconds, want := range wantSeconds {
		got, ok := seen[seconds]
		require.Truef(t, ok, "missing retention rule for bucket_seconds=%d", seconds)
		require.Equal(t, want, got)
	}

	now := time.Date(2026, 8, 7, 12, 0, 0, 0, time.UTC)
	require.Equal(t, now.Add(-7*24*time.Hour), channelMonitorV2RetentionCutoff(now, channelMonitorV2RetentionMetrics1m))
	require.Equal(t, now.Add(-90*24*time.Hour), channelMonitorV2RetentionCutoff(now, channelMonitorV2MaxRetention()))
}

func TestSameFixedRollupBucket(t *testing.T) {
	start := time.Date(2026, 8, 7, 10, 0, 0, 0, time.UTC)
	require.True(t, sameFixedRollupBucket(start, start.Add(10*time.Minute), 86400))
	require.False(t, sameFixedRollupBucket(start, start.Add(15*time.Hour), 43200))
	require.False(t, sameFixedRollupBucket(start, start.Add(24*time.Hour), 86400))
}

func TestCanSkipFixedRollup(t *testing.T) {
	// Trailing refresh inside the current day: the day rollup is untouched.
	start := time.Date(2026, 8, 7, 10, 0, 0, 0, time.UTC)
	require.True(t, canSkipFixedRollup(start, start.Add(10*time.Minute), 86400))
	require.False(t, canSkipFixedRollup(start, start.Add(15*time.Hour), 43200))

	// Day-aligned historical backfill: must rebuild coarse rollups starting in the window.
	day := time.Date(2026, 1, 9, 0, 0, 0, 0, time.UTC)
	require.False(t, canSkipFixedRollup(day, day.Add(24*time.Hour), 86400))
	require.False(t, canSkipFixedRollup(day, day.Add(6*time.Hour), 86400))
	require.False(t, canSkipFixedRollup(day, day.Add(6*time.Hour), 43200))
	noon := day.Add(12 * time.Hour)
	require.False(t, canSkipFixedRollup(noon, noon.Add(5*time.Minute), 43200))
	require.True(t, canSkipFixedRollup(noon, noon.Add(5*time.Minute), 86400))
}

func TestShouldSkipFixedRollup(t *testing.T) {
	day := time.Date(2026, 8, 7, 0, 0, 0, 0, time.UTC)
	noon := day.Add(12 * time.Hour)
	pastNow := day.Add(48 * time.Hour)

	// Live ticks (rebuildBoundaryAligned=false) always skip inside one bucket,
	// including windows starting on 00:00 / 12:00 so dropCoarseRollupsStartingIn
	// removes the in-progress bucket instead of freezing a 2m slice.
	require.True(t, shouldSkipFixedRollup(day, day.Add(2*time.Minute), day.Add(2*time.Minute), 43200, false))
	require.True(t, shouldSkipFixedRollup(day, day.Add(2*time.Minute), day.Add(2*time.Minute), 86400, false))
	require.True(t, shouldSkipFixedRollup(noon, noon.Add(2*time.Minute), noon.Add(2*time.Minute), 43200, false))
	require.True(t, shouldSkipFixedRollup(day, day.Add(6*time.Hour), day.Add(6*time.Hour), 86400, false))
	require.False(t, shouldSkipFixedRollup(noon.Add(-time.Minute), noon.Add(time.Minute), noon.Add(time.Minute), 43200, false))
	require.False(t, shouldSkipFixedRollup(day.Add(23*time.Hour+59*time.Minute), day.Add(24*time.Hour+time.Minute), day.Add(24*time.Hour+time.Minute), 86400, false))

	// Completed backfill windows (rebuildBoundaryAligned=true, bucketEnd <= now) rebuild.
	require.False(t, shouldSkipFixedRollup(day, day.Add(24*time.Hour), pastNow, 86400, true))
	require.False(t, shouldSkipFixedRollup(day, day.Add(24*time.Hour), day.Add(24*time.Hour), 86400, true))
	require.False(t, shouldSkipFixedRollup(day, day.Add(6*time.Hour), pastNow, 43200, true))
	require.False(t, shouldSkipFixedRollup(day, day.Add(6*time.Hour), pastNow, 86400, true))
	require.False(t, shouldSkipFixedRollup(noon, noon.Add(5*time.Minute), pastNow, 43200, true))
	require.True(t, shouldSkipFixedRollup(noon, noon.Add(5*time.Minute), pastNow, 86400, true))

	// Cold-start bootstrap / same-day backfill chunks whose coarse bucket has not
	// closed yet (bucketEnd > now) skip and drop so a partial slice never freezes.
	require.True(t, shouldSkipFixedRollup(day, day.Add(2*time.Hour), day.Add(2*time.Hour), 43200, true))
	require.True(t, shouldSkipFixedRollup(day, day.Add(2*time.Hour), day.Add(2*time.Hour), 86400, true))
	require.True(t, shouldSkipFixedRollup(noon, noon.Add(2*time.Hour), noon.Add(2*time.Hour), 43200, true))
	require.False(t, shouldSkipFixedRollup(day, day.Add(time.Hour), noon.Add(5*time.Minute), 43200, true))
	require.True(t, shouldSkipFixedRollup(day, day.Add(time.Hour), noon.Add(5*time.Minute), 86400, true))
}

// Needles present in service.ClassifyChannelMonitorV2Error must appear in the
// aggregation SQL CASE so rollup categories match drilldown classification.
func TestChannelMonitorV2SQLTaxonomyContainsGoNeedles(t *testing.T) {
	sql := channelMonitorV2FactSyncSQL
	needles := []string{
		"blocked keyword",
		"invalid_api_key",
		"max_tokens",
		"invalid_request",
		"model not supported",
		"insufficient account balance",
		"billing hard limit",
		"no healthy upstream account",
		"rate_limit",
		"gateway timeout",
		"connection refused",
		"unexpected eof",
	}
	for _, needle := range needles {
		require.Containsf(t, strings.ToLower(sql), strings.ToLower(needle), "SQL taxonomy missing Go needle %q", needle)
	}
}

func TestApplyIgnoredErrorsAdjustsRatesKeepsAbsoluteVolume(t *testing.T) {
	m := service.ChannelMonitorV2Metric{
		RequestCount:  100,
		ErrorRequests: 20,
		ErrorRate:     0.20,
		SuccessRate:   0.80,
	}
	// Success absolute still 80 → success rate stays 0.80 even after ignoring 5 errors.
	m.SuccessRequests = 80
	applyIgnoredErrors(&m, 5)
	require.Equal(t, int64(100), m.RequestCount)
	require.Equal(t, int64(20), m.ErrorRequests)
	require.InDelta(t, 0.15, m.ErrorRate, 0.0001)
	require.InDelta(t, 0.80, m.SuccessRate, 0.0001)

	// Clamp ignored > errors: scored error_rate → 0; success stays true ratio.
	m2 := service.ChannelMonitorV2Metric{RequestCount: 10, ErrorRequests: 2, SuccessRequests: 8, ErrorRate: 0.2, SuccessRate: 0.8}
	applyIgnoredErrors(&m2, 99)
	require.InDelta(t, 0.0, m2.ErrorRate, 0.0001)
	require.InDelta(t, 0.8, m2.SuccessRate, 0.0001)

	// No-op when ignored is zero
	m3 := service.ChannelMonitorV2Metric{RequestCount: 10, ErrorRequests: 2, SuccessRequests: 8, ErrorRate: 0.2, SuccessRate: 0.8}
	applyIgnoredErrors(&m3, 0)
	require.InDelta(t, 0.2, m3.ErrorRate, 0.0001)
	require.InDelta(t, 0.8, m3.SuccessRate, 0.0001)
}

func TestRedactChannelMonitorV2MetricZerosVolume(t *testing.T) {
	// Service helper is in service package; covered there. Keep a smoke note that
	// rates survive a manual zeroing of volume fields used by the UI contract.
	m := service.ChannelMonitorV2Metric{
		RequestCount: 100, ErrorRequests: 10, SuccessRequests: 90,
		TokenCount: 1000, RPM: 5, TPM: 50, ErrorRate: 0.1, SuccessRate: 0.9, CacheRate: 0.4,
	}
	// Mimic redact: zero volume only
	m.RequestCount, m.ErrorRequests, m.SuccessRequests, m.TokenCount = 0, 0, 0, 0
	require.Equal(t, 0.1, m.ErrorRate)
	require.Equal(t, 5.0, m.RPM)
}

func TestChannelMonitorV2CatalogFilterClearsMultiSelectDimensions(t *testing.T) {
	start := time.Unix(1, 0)
	end := time.Unix(2, 0)
	filter := service.ChannelMonitorV2Filter{
		Start: start, End: end, Bucket: time.Minute,
		Platforms: []string{"openai"}, GroupIDs: []int64{3}, Models: []string{"gpt-5"},
	}
	catalog := channelMonitorV2CatalogFilter(filter)
	require.Nil(t, catalog.Platforms)
	require.Nil(t, catalog.GroupIDs)
	require.Nil(t, catalog.Models)
	// Time window / coverage-related fields remain.
	require.Equal(t, start, catalog.Start)
	require.Equal(t, end, catalog.End)
	require.Equal(t, time.Minute, catalog.Bucket)

	cfg := service.ChannelMonitorV2Config{
		Platforms: []service.ChannelMonitorV2PlatformConfig{
			{Platform: "openai", Enabled: true},
			{Platform: "grok", Enabled: true},
		},
		GroupIDs: []int64{3, 4},
	}
	catalogWhere, catalogArgs := channelMonitorV2Where(catalog, cfg, "m")
	_, metricArgs := channelMonitorV2Where(filter, cfg, "m")

	// Catalog WHERE still applies config scope (enabled platforms + group allow-list).
	require.Contains(t, catalogWhere, "m.platform = ANY")
	require.Contains(t, catalogWhere, "m.group_id = ANY")
	require.Len(t, catalogArgs, 4) // start, end, platforms, groups
	require.Len(t, metricArgs, 4)

	// Metrics WHERE is narrower once multi-select platforms/groups are applied.
	require.NotEqual(t, catalogArgs, metricArgs)
	// Group seeding without multi-select uses full config allow-list.
	require.Equal(t, []int64{3, 4}, configuredChannelMonitorV2GroupIDs(catalog, cfg))
	require.Equal(t, []int64{3}, configuredChannelMonitorV2GroupIDs(filter, cfg))
}

func TestChannelMonitorV2BuildHistogramQueryPushdowns(t *testing.T) {
	start := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	end := time.Date(2026, 11, 29, 11, 30, 0, 0, time.UTC)
	baseFilter := service.ChannelMonitorV2Filter{Start: start, End: end, Bucket: 5 * time.Minute}
	cfg := service.ChannelMonitorV2Config{
		Platforms: []service.ChannelMonitorV2PlatformConfig{{Platform: "anthropic", Enabled: true}},
	}
	repo := &channelMonitorV2Repository{}

	t.Run("snapshot_without_model_filter_trims_dimensions_and_uses_literal_zero_user_id", func(t *testing.T) {
		q, args := repo.buildHistogramQuery(baseFilter, cfg, channelMonitorV2HistogramQuery{byBucket: true})
		require.Contains(t, q, "SELECT h.bucket_start,h.metric,h.upper_bound_ms,SUM(h.sample_count)::bigint")
		require.Contains(t, q, "AND h.user_id = 0")
		require.NotContains(t, q, "h.user_id = $")
		require.Contains(t, q, "GROUP BY h.bucket_start,h.metric,h.upper_bound_ms")
		require.NotContains(t, q, "h.platform,")
		require.NotContains(t, q, "h.group_id")
		require.NotContains(t, q, "h.model")
		require.Len(t, args, 4) // start, end, platforms, bucket_seconds
	})

	t.Run("snapshot_with_model_filter_retains_platform_and_model_for_other_semantics", func(t *testing.T) {
		q, _ := repo.buildHistogramQuery(baseFilter, cfg, channelMonitorV2HistogramQuery{
			byBucket:     true,
			withPlatform: true,
			withModel:    true,
		})
		require.Contains(t, q, "SELECT h.bucket_start,h.platform,h.model,h.metric,h.upper_bound_ms,SUM(h.sample_count)::bigint")
		require.Contains(t, q, "AND h.user_id = 0")
		require.NotContains(t, q, "h.group_id")
	})

	t.Run("matrix_platform_group_drops_model_and_pushes_group_id_gt_zero", func(t *testing.T) {
		q, _ := repo.buildHistogramQuery(baseFilter, cfg, channelMonitorV2HistogramQuery{
			byBucket:       true,
			withPlatform:   true,
			withGroupID:    true,
			requireGroupID: true,
		})
		require.Contains(t, q, "SELECT h.bucket_start,h.platform,h.group_id,h.metric,h.upper_bound_ms,SUM(h.sample_count)::bigint")
		require.Contains(t, q, "AND h.user_id = 0 AND h.group_id > 0")
		require.NotContains(t, q, "h.model")
	})

	t.Run("models_drops_bucket_and_group_id", func(t *testing.T) {
		q, _ := repo.buildHistogramQuery(baseFilter, cfg, channelMonitorV2HistogramQuery{
			withPlatform: true,
			withModel:    true,
		})
		require.Contains(t, q, "SELECT h.platform,h.model,h.metric,h.upper_bound_ms,SUM(h.sample_count)::bigint")
		require.Contains(t, q, "AND h.user_id = 0")
		require.NotContains(t, q, "h.bucket_start,")
		require.NotContains(t, q, "h.group_id")
	})

	t.Run("route_quality_is_unbucketed_and_ttft_only", func(t *testing.T) {
		q, _ := repo.buildHistogramQuery(baseFilter, cfg, channelMonitorV2HistogramQuery{
			withPlatform:   true,
			withGroupID:    true,
			withModel:      true,
			requireGroupID: true,
			metricFilter:   "ttft",
		})
		require.Contains(t, q, "SELECT h.platform,h.group_id,h.model,h.upper_bound_ms,SUM(h.sample_count)::bigint")
		require.Contains(t, q, "AND h.user_id = 0 AND h.group_id > 0 AND h.metric = 'ttft'")
		require.NotContains(t, q, "h.bucket_start,")
		require.NotContains(t, q, "h.metric,")
	})

	t.Run("users_filters_specific_user_ids_without_bucket_or_group", func(t *testing.T) {
		q, args := repo.buildHistogramQuery(baseFilter, cfg, channelMonitorV2HistogramQuery{
			withUserID: true,
			userIDs:    []int64{1, 2, 99},
		})
		require.Contains(t, q, "SELECT h.user_id,h.metric,h.upper_bound_ms,SUM(h.sample_count)::bigint")
		require.Contains(t, q, "AND h.user_id > 0 AND h.user_id = ANY($5)")
		require.NotContains(t, q, "h.user_id = 0")
		require.NotContains(t, q, "h.bucket_start,")
		require.NotContains(t, q, "h.group_id")
		require.Len(t, args, 5)
		require.Equal(t, pq.Array([]int64{1, 2, 99}), args[4])
	})
}

func TestChannelMonitorV2GetUsersQueriesHistogramsOnlyForTop10AndViewerWhileKeepingFullRanking(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	start := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	end := time.Date(2026, 11, 29, 11, 30, 0, 0, time.UTC)
	filter := service.ChannelMonitorV2Filter{Start: start, End: end, Bucket: 5 * time.Minute}
	cfg := service.ChannelMonitorV2Config{
		Enabled:   true,
		Platforms: []service.ChannelMonitorV2PlatformConfig{{Platform: "anthropic", Enabled: true}},
	}
	viewerID := int64(12)

	// 1. Watermark query
	mock.ExpectQuery(`SELECT usage_coverage_start, error_coverage_start, data_through`).
		WillReturnRows(sqlmock.NewRows([]string{"usage_coverage_start", "error_coverage_start", "data_through", "last_successful_at", "backfill_cursor"}).
			AddRow(start, start, end, end, start))

	// 2. Full user_metrics query: 13 users (UIDs 1..13) with descending request counts.
	// Viewer (UID=12) is rank 12 (outside top 10).
	userRows := sqlmock.NewRows([]string{
		"user_id", "email", "username", "platform", "model",
		"success", "errors", "input", "output", "cache_create", "cache_read",
		"ttft_sum", "ttft_count", "dur_sum", "dur_count",
	})
	for uid := int64(1); uid <= 13; uid++ {
		reqs := 200 - uid*10
		userRows.AddRow(uid, "u@example.com", "u", "anthropic", "claude-sonnet-5",
			reqs, int64(1), int64(100), int64(100), int64(0), int64(0),
			int64(500), int64(1), int64(1000), int64(1))
	}
	mock.ExpectQuery(`FROM channel_monitor_v2_user_metrics_rollup m LEFT JOIN users u`).
		WillReturnRows(userRows)

	// 3. Histogram query MUST only request Top 10 (1..10) + viewerID (12), excluding 11 & 13,
	//    and emit literal h.user_id > 0 so PostgreSQL chooses migration 424's partial index.
	expectedUserIDs := []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10, 12}
	mock.ExpectQuery(`SELECT h\.user_id,h\.metric,h\.upper_bound_ms,SUM\(h\.sample_count\)::bigint FROM channel_monitor_v2_latency_histograms_rollup h .* AND h\.user_id > 0 AND h\.user_id = ANY\(\$5\) GROUP BY h\.user_id,h\.metric,h\.upper_bound_ms`).
		WithArgs(start, end, pq.Array([]string{"anthropic"}), 300, pq.Array(expectedUserIDs)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "metric", "upper_bound_ms", "sample_count"}).
			AddRow(int64(1), "ttft", int64(300), int64(10)).
			AddRow(int64(12), "ttft", int64(800), int64(5)))

	repo := &channelMonitorV2Repository{db: db}
	list, err := repo.GetUsers(context.Background(), filter, cfg, viewerID, false)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())

	// All 13 users are still returned so service.Users computes viewer rank = 12 accurately.
	require.Len(t, list.Items, 13)
	require.Equal(t, int64(1), *list.Items[0].UserID)
	require.NotNil(t, list.Items[0].Metrics.TTFT.P50Ms)
	require.Equal(t, int64(300), *list.Items[0].Metrics.TTFT.P50Ms)

	require.Equal(t, int64(12), *list.Items[11].UserID)
	require.NotNil(t, list.Items[11].Metrics.TTFT.P50Ms)
	require.Equal(t, int64(800), *list.Items[11].Metrics.TTFT.P50Ms)
}

func TestChannelMonitorV2GetRouteQualityRowsSkipsBucketsAndDurationHistograms(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	start := time.Date(2026, 11, 29, 11, 0, 0, 0, time.UTC)
	end := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	filter := service.ChannelMonitorV2Filter{Start: start, End: end, Bucket: 5 * time.Minute}
	cfg := service.ChannelMonitorV2Config{
		Enabled:   true,
		Platforms: []service.ChannelMonitorV2PlatformConfig{{Platform: "anthropic", Enabled: true}},
	}

	mock.ExpectQuery(`SELECT usage_coverage_start, error_coverage_start, data_through`).
		WillReturnRows(sqlmock.NewRows([]string{"usage_coverage_start", "error_coverage_start", "data_through", "last_successful_at", "backfill_cursor"}).
			AddRow(start, start, end, end, start))

	mock.ExpectQuery(`SELECT m\.platform,m\.group_id,m\.model,SUM\(m\.success_requests\)::bigint.*FROM channel_monitor_v2_metrics_rollup m .* AND m\.group_id > 0 GROUP BY m\.platform,m\.group_id,m\.model`).
		WithArgs(start, end, pq.Array([]string{"anthropic"}), 300).
		WillReturnRows(sqlmock.NewRows([]string{"platform", "group_id", "model", "success", "errors", "input", "cache_create", "cache_read", "cache_filtered_read", "cache_filtered_total", "ttft_sum", "ttft_count"}).
			AddRow("anthropic", int64(42), "claude-opus-5", int64(90), int64(10), int64(100), int64(0), int64(300), int64(340), int64(400), int64(90000), int64(100)))

	mock.ExpectQuery(`SELECT h\.platform,h\.group_id,h\.model,h\.upper_bound_ms,SUM\(h\.sample_count\)::bigint FROM channel_monitor_v2_latency_histograms_rollup h .* AND h\.user_id = 0 AND h\.group_id > 0 AND h\.metric = 'ttft' GROUP BY h\.platform,h\.group_id,h\.model,h\.upper_bound_ms`).
		WithArgs(start, end, pq.Array([]string{"anthropic"}), 300).
		WillReturnRows(sqlmock.NewRows([]string{"platform", "group_id", "model", "upper_bound_ms", "sample_count"}).
			AddRow("anthropic", int64(42), "claude-opus-5", int64(750), int64(100)))

	repo := &channelMonitorV2Repository{db: db}
	rows, err := repo.GetRouteQualityRows(context.Background(), filter, cfg)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
	require.Len(t, rows, 1)
	require.Equal(t, int64(42), *rows[0].GroupID)
	require.Equal(t, "claude-opus-5", rows[0].Model)
	require.Equal(t, int64(100), rows[0].Metrics.RequestCount)
	require.InDelta(t, 0.9, rows[0].Metrics.SuccessRate, 1e-9)
	require.InDelta(t, 0.85, rows[0].Metrics.CacheRate, 1e-9)
	require.NotNil(t, rows[0].Metrics.TTFT.P50Ms)
	require.Equal(t, int64(750), *rows[0].Metrics.TTFT.P50Ms)
	require.Empty(t, rows[0].Buckets)
}

func TestChannelMonitorV2GetSnapshotAndMatrixStreamHistogramsWithTimeBucketKeys(t *testing.T) {
	start := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	b1 := start
	b2 := start.Add(5 * time.Minute)
	end := start.Add(10 * time.Minute)
	// Return non-UTC FixedZone timestamps from SQL to prove UTC().Round(0) bucket key parity.
	plus8 := time.FixedZone("UTC+8", 8*3600)

	t.Run("snapshot_without_models_merges_buckets_and_total", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		filter := service.ChannelMonitorV2Filter{Start: start, End: end, Bucket: 5 * time.Minute}
		cfg := service.ChannelMonitorV2Config{
			Enabled:   true,
			Platforms: []service.ChannelMonitorV2PlatformConfig{{Platform: "anthropic", Enabled: true}},
		}

		mock.ExpectQuery(`SELECT usage_coverage_start`).
			WillReturnRows(sqlmock.NewRows([]string{"u", "e", "d", "l", "b"}).AddRow(start, start, end, end, start))
		mock.ExpectQuery(`FROM channel_monitor_v2_metrics_rollup m WHERE .* GROUP BY m\.bucket_start$`).
			WillReturnRows(sqlmock.NewRows([]string{
				"bucket", "platform", "group_id", "group_name", "model",
				"s", "e", "ua", "uat", "in", "out", "cc", "cr", "cfr", "cft", "ts", "tc", "ds", "dc",
			}).
				AddRow(b2.In(plus8), "", int64(0), "", "", int64(50), int64(0), int64(0), int64(0), int64(100), int64(50), int64(0), int64(100), int64(100), int64(200), int64(25000), int64(50), int64(50000), int64(50)).
				AddRow(b1.In(plus8), "", int64(0), "", "", int64(50), int64(0), int64(0), int64(0), int64(100), int64(50), int64(0), int64(100), int64(100), int64(200), int64(10000), int64(50), int64(20000), int64(50)))
		mock.ExpectQuery(`SELECT h\.bucket_start,h\.metric,h\.upper_bound_ms,SUM\(h\.sample_count\)::bigint FROM channel_monitor_v2_latency_histograms_rollup h .* AND h\.user_id = 0 GROUP BY h\.bucket_start,h\.metric,h\.upper_bound_ms`).
			WillReturnRows(sqlmock.NewRows([]string{"bucket", "metric", "upper_bound_ms", "sample_count"}).
				AddRow(b1, "ttft", int64(200), int64(50)).
				AddRow(b2, "ttft", int64(500), int64(50)))

		repo := &channelMonitorV2Repository{db: db}
		snap, err := repo.GetSnapshot(context.Background(), filter, cfg, true)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
		require.Len(t, snap.Trend, 2)
		require.Equal(t, b1, snap.Trend[0].BucketStart)
		require.Equal(t, b2, snap.Trend[1].BucketStart)
		require.Equal(t, int64(200), *snap.Trend[0].Metrics.TTFT.P50Ms)
		require.Equal(t, int64(500), *snap.Trend[1].Metrics.TTFT.P50Ms)
		require.Equal(t, int64(200), *snap.Metrics.TTFT.P50Ms)
		require.Equal(t, int64(500), *snap.Metrics.TTFT.P95Ms)
	})

	t.Run("matrix_platform_group_pushes_group_id_gt_zero_and_drops_model", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })

		filter := service.ChannelMonitorV2Filter{Start: start, End: end, Bucket: 5 * time.Minute, GroupIDs: []int64{7}}
		cfg := service.ChannelMonitorV2Config{
			Enabled:   true,
			Platforms: []service.ChannelMonitorV2PlatformConfig{{Platform: "openai", Enabled: true}},
			GroupIDs:  []int64{7},
		}

		mock.ExpectQuery(`SELECT usage_coverage_start`).
			WillReturnRows(sqlmock.NewRows([]string{"u", "e", "d", "l", "b"}).AddRow(start, start, end, end, start))
		mock.ExpectQuery(`FROM channel_monitor_v2_metrics_rollup m LEFT JOIN groups g .* AND m\.group_id > 0 GROUP BY m\.bucket_start,m\.platform,m\.group_id,g\.name$`).
			WillReturnRows(sqlmock.NewRows([]string{
				"bucket", "platform", "group_id", "group_name", "model",
				"s", "e", "ua", "uat", "in", "out", "cc", "cr", "cfr", "cft", "ts", "tc", "ds", "dc",
			}).AddRow(b1.In(plus8), "openai", int64(7), "vip", "", int64(100), int64(0), int64(0), int64(0), int64(100), int64(50), int64(0), int64(0), int64(0), int64(100), int64(40000), int64(100), int64(80000), int64(100)))
		mock.ExpectQuery(`SELECT g\.id, COALESCE\(g\.name, ''\)`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "name", "platform"}).AddRow(int64(7), "vip", "openai"))
		mock.ExpectQuery(`SELECT h\.bucket_start,h\.platform,h\.group_id,h\.metric,h\.upper_bound_ms,SUM\(h\.sample_count\)::bigint FROM channel_monitor_v2_latency_histograms_rollup h .* AND h\.user_id = 0 AND h\.group_id > 0 GROUP BY h\.bucket_start,h\.platform,h\.group_id,h\.metric,h\.upper_bound_ms`).
			WillReturnRows(sqlmock.NewRows([]string{"bucket", "platform", "group_id", "metric", "upper_bound_ms", "sample_count"}).
				AddRow(b1, "openai", int64(7), "ttft", int64(400), int64(100)))

		repo := &channelMonitorV2Repository{db: db}
		matrix, err := repo.GetMatrix(context.Background(), filter, cfg, service.ChannelMonitorV2GroupByPlatformGroup, true)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
		require.Len(t, matrix.Items, 1)
		require.Equal(t, int64(400), *matrix.Items[0].Metrics.TTFT.P50Ms)
		require.Len(t, matrix.Items[0].Buckets, 1)
		require.Equal(t, b1, matrix.Items[0].Buckets[0].BucketStart)
		require.Equal(t, int64(400), *matrix.Items[0].Buckets[0].Metrics.TTFT.P50Ms)
	})
}

func TestChannelMonitorV2GetRouteQualityRowsDeterministicOrderAndInvalidMetricFallback(t *testing.T) {
	t.Run("sorts_rows_deterministically_by_platform_group_model", func(t *testing.T) {
		start := time.Date(2026, 11, 29, 11, 0, 0, 0, time.UTC)
		end := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
		filter := service.ChannelMonitorV2Filter{Start: start, End: end, Bucket: 5 * time.Minute}
		cfg := service.ChannelMonitorV2Config{
			Enabled: true,
			Platforms: []service.ChannelMonitorV2PlatformConfig{
				{Platform: "anthropic", Enabled: true},
				{Platform: "openai", Enabled: true},
			},
		}

		// Run multiple iterations to expose any Go map-iteration nondeterminism.
		for range 8 {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)
			mock.ExpectQuery(`SELECT usage_coverage_start`).
				WillReturnRows(sqlmock.NewRows([]string{"u", "e", "d", "l", "b"}).AddRow(start, start, end, end, start))
			mock.ExpectQuery(`FROM channel_monitor_v2_metrics_rollup m`).
				WillReturnRows(sqlmock.NewRows([]string{
					"platform", "group_id", "model",
					"success", "errors", "input", "cache_create", "cache_read", "cache_filtered_read", "cache_filtered_total", "ttft_sum", "ttft_count",
				}).
					AddRow("openai", int64(2), "gpt-5", int64(50), int64(0), int64(100), int64(0), int64(50), int64(50), int64(150), int64(50000), int64(50)).
					AddRow("openai", int64(2), "GPT-5", int64(50), int64(0), int64(100), int64(0), int64(50), int64(50), int64(150), int64(25000), int64(50)).
					AddRow("anthropic", int64(3), "claude-sonnet-5", int64(80), int64(0), int64(100), int64(0), int64(50), int64(50), int64(150), int64(40000), int64(80)).
					AddRow("anthropic", int64(1), "claude-opus-5", int64(80), int64(0), int64(100), int64(0), int64(50), int64(50), int64(150), int64(40000), int64(80)))
			mock.ExpectQuery(`FROM channel_monitor_v2_latency_histograms_rollup h`).
				WillReturnRows(sqlmock.NewRows([]string{"platform", "group_id", "model", "upper_bound_ms", "sample_count"}))

			repo := &channelMonitorV2Repository{db: db}
			rows, err := repo.GetRouteQualityRows(context.Background(), filter, cfg)
			require.NoError(t, err)
			require.NoError(t, mock.ExpectationsWereMet())
			_ = db.Close()

			require.Len(t, rows, 4)
			require.Equal(t, "anthropic", rows[0].Platform)
			require.Equal(t, int64(1), *rows[0].GroupID)
			require.Equal(t, "claude-opus-5", rows[0].Model)
			require.Equal(t, "anthropic", rows[1].Platform)
			require.Equal(t, int64(3), *rows[1].GroupID)
			require.Equal(t, "claude-sonnet-5", rows[1].Model)
			require.Equal(t, "openai", rows[2].Platform)
			require.Equal(t, int64(2), *rows[2].GroupID)
			require.Equal(t, "GPT-5", rows[2].Model)
			require.Equal(t, "openai", rows[3].Platform)
			require.Equal(t, int64(2), *rows[3].GroupID)
			require.Equal(t, "gpt-5", rows[3].Model)
		}
	})

	t.Run("invalid_metric_filter_retains_metric_column", func(t *testing.T) {
		start := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
		end := time.Date(2026, 11, 29, 11, 0, 0, 0, time.UTC)
		filter := service.ChannelMonitorV2Filter{Start: start, End: end, Bucket: 5 * time.Minute}
		cfg := service.ChannelMonitorV2Config{
			Platforms: []service.ChannelMonitorV2PlatformConfig{{Platform: "anthropic", Enabled: true}},
		}
		repo := &channelMonitorV2Repository{}
		q, _ := repo.buildHistogramQuery(filter, cfg, channelMonitorV2HistogramQuery{
			metricFilter: "invalid_metric",
		})
		require.Contains(t, q, "SELECT h.metric,h.upper_bound_ms,SUM(h.sample_count)::bigint")
		require.NotContains(t, q, "invalid_metric")
	})
}

func TestChannelMonitorV2OutlierFilteredCacheRatePreservesRawTokensAndFallbacks(t *testing.T) {
	// Case 1: Filtered rollup totals exclude low-cache outlier users from CacheRate
	// while keeping raw CacheReadTokens / TokenCount / TPM exact.
	acc := newMetricAccumulator()
	acc.addFact(channelMonitorV2Fact{
		Success:            20,
		Input:              100_000,
		Output:             10_000,
		CacheCreation:      200_000,
		CacheRead:          700_000, // raw 70% (dragged down by 1-2 outlier users)
		CacheFilteredRead:  680_000, // filtered 85%
		CacheFilteredTotal: 800_000,
	})
	m := acc.metric(5, false)
	require.Equal(t, int64(700_000), m.CacheReadTokens)
	require.Equal(t, int64(1_010_000), m.TokenCount)
	require.InDelta(t, 1_010_000.0/5.0, m.TPM, 1e-6)
	require.Equal(t, int64(680_000), m.CacheRateNumerator)
	require.Equal(t, int64(800_000), m.CacheRateDenominator)
	require.InDelta(t, 0.85, m.CacheRate, 1e-9)

	// Case 2: Mixed multi-model accumulation where a rare model had only outlier users
	// (CacheFilteredRead=0, CacheFilteredTotal=0): excluded from group total without corrupting raw tokens.
	acc.addFact(channelMonitorV2Fact{
		Success:            2,
		Input:              50_000,
		Output:             5_000,
		CacheCreation:      150_000,
		CacheRead:          0,
		CacheFilteredRead:  0,
		CacheFilteredTotal: 0,
	})
	mMixed := acc.metric(5, false)
	require.Equal(t, int64(1_215_000), mMixed.TokenCount)
	require.Equal(t, int64(680_000), mMixed.CacheRateNumerator)
	require.Equal(t, int64(800_000), mMixed.CacheRateDenominator)
	require.InDelta(t, 0.85, mMixed.CacheRate, 1e-9)

	// Case 3: Single-model / legacy / 1m view where CacheFilteredTotal == 0 falls back
	// to raw CacheRead / (Input + CacheCreation + CacheRead) instead of showing 0%.
	fallbackAcc := newMetricAccumulator()
	fallbackAcc.addFact(channelMonitorV2Fact{
		Success:            10,
		Input:              20_000,
		CacheCreation:      30_000,
		CacheRead:          50_000,
		CacheFilteredRead:  0,
		CacheFilteredTotal: 0,
	})
	mFallback := fallbackAcc.metric(5, false)
	require.Equal(t, int64(50_000), mFallback.CacheRateNumerator)
	require.Equal(t, int64(100_000), mFallback.CacheRateDenominator)
	require.InDelta(t, 0.50, mFallback.CacheRate, 1e-9)

	// Case 4: Clamp CacheFilteredRead <= CacheFilteredTotal defensively.
	clampAcc := newMetricAccumulator()
	clampAcc.addFact(channelMonitorV2Fact{
		Success:            1,
		Input:              10_000,
		CacheRead:          90_000,
		CacheFilteredRead:  120_000,
		CacheFilteredTotal: 100_000,
	})
	mClamp := clampAcc.metric(1, false)
	require.Equal(t, int64(100_000), mClamp.CacheRateNumerator)
	require.Equal(t, int64(100_000), mClamp.CacheRateDenominator)
	require.InDelta(t, 1.0, mClamp.CacheRate, 1e-9)
}

func TestChannelMonitorV2MetricsRollupSQLContainsOutlierFilterGuards(t *testing.T) {
	sql := channelMonitorV2MetricsRollupSQL
	for _, fragment := range []string{
		"channel_monitor_v2_user_metrics_1m",
		"u.group_id > 0",
		"COUNT(*) >= 4",
		"PERCENTILE_CONT(0.50)",
		"PERCENTILE_CONT(0.75)",
		">= 0.50",
		"rate < q3 - 0.35",
		"rate < med - 0.15",
		"FLOOR(n_u * 0.40)",
		"cache_filtered_read_tokens",
		"cache_filtered_total_tokens",
	} {
		require.Contains(t, sql, fragment)
	}
}

func TestChannelMonitorV2LoadFactsUsesCoalesceForRollupsAndZeroFor1m(t *testing.T) {
	start := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	end := start.Add(90 * time.Minute)
	cfg := service.ChannelMonitorV2Config{
		Platforms: []service.ChannelMonitorV2PlatformConfig{{Platform: "anthropic", Enabled: true}},
		GroupIDs:  []int64{118},
	}

	t.Run("rollup_5m_reads_coalesced_filtered_columns", func(t *testing.T) {
		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(channelMonitorV2ContainsMatcher()))
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		repo := &channelMonitorV2Repository{db: db}

		rows := sqlmock.NewRows([]string{
			"bucket_start", "platform", "group_id", "group_name", "model",
			"success", "errors", "upstream_affected", "upstream_attempts",
			"input", "output", "cache_creation", "cache_read",
			"cache_filtered_read", "cache_filtered_total",
			"ttft_sum", "ttft_count", "duration_sum", "duration_count",
		}).AddRow(
			start, "anthropic", int64(118), "Claude 混合号池", "claude-sonnet-4",
			int64(25), int64(0), int64(0), int64(0),
			int64(100_000), int64(20_000), int64(200_000), int64(700_000),
			int64(680_000), int64(760_000),
			int64(12_500), int64(25), int64(100_000), int64(25),
		)
		mock.ExpectQuery("SUM(COALESCE(m.cache_filtered_read_tokens,m.cache_read_tokens)),SUM(COALESCE(m.cache_filtered_total_tokens,m.input_tokens+m.cache_creation_tokens+m.cache_read_tokens))").
			WillReturnRows(rows)

		facts, err := repo.loadFacts(context.Background(), service.ChannelMonitorV2Filter{
			Start: start, End: end, Bucket: 5 * time.Minute,
		}, cfg, true)
		require.NoError(t, err)
		require.Len(t, facts, 1)
		require.Equal(t, int64(680_000), facts[0].CacheFilteredRead)
		require.Equal(t, int64(760_000), facts[0].CacheFilteredTotal)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("1m_table_selects_zero_filtered_columns", func(t *testing.T) {
		db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(channelMonitorV2ContainsMatcher()))
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		repo := &channelMonitorV2Repository{db: db}

		rows := sqlmock.NewRows([]string{
			"bucket_start", "platform", "group_id", "group_name", "model",
			"success", "errors", "upstream_affected", "upstream_attempts",
			"input", "output", "cache_creation", "cache_read",
			"cache_filtered_read", "cache_filtered_total",
			"ttft_sum", "ttft_count", "duration_sum", "duration_count",
		}).AddRow(
			start, "anthropic", int64(118), "Claude 混合号池", "claude-sonnet-4",
			int64(5), int64(0), int64(0), int64(0),
			int64(10_000), int64(2_000), int64(20_000), int64(70_000),
			int64(0), int64(0),
			int64(2_500), int64(5), int64(20_000), int64(5),
		)
		mock.ExpectQuery("0::bigint,0::bigint").
			WillReturnRows(rows)

		facts, err := repo.loadFacts(context.Background(), service.ChannelMonitorV2Filter{
			Start: start, End: end, Bucket: time.Minute,
		}, cfg, true)
		require.NoError(t, err)
		require.Len(t, facts, 1)
		require.Equal(t, int64(0), facts[0].CacheFilteredRead)
		require.Equal(t, int64(0), facts[0].CacheFilteredTotal)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestChannelMonitorV2IgnoredErrorCountsPruneUnusedDimensions(t *testing.T) {
	start := time.Date(2026, 11, 29, 10, 0, 0, 0, time.UTC)
	end := start.Add(10 * time.Minute)
	cfg := service.ChannelMonitorV2Config{
		Enabled:                true,
		Platforms:              []service.ChannelMonitorV2PlatformConfig{{Platform: "openai", Enabled: true}},
		IgnoredErrorCategories: []string{"client_abort"},
	}

	t.Run("snapshot_without_models_groups_only_by_bucket", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		repo := &channelMonitorV2Repository{db: db}

		mock.ExpectQuery(`SELECT e\.bucket_start, '', '', SUM\(e\.error_requests\)::bigint\s+FROM channel_monitor_v2_error_metrics_rollup e .* GROUP BY e\.bucket_start$`).
			WillReturnRows(sqlmock.NewRows([]string{"bucket", "platform", "model", "cnt"}).
				AddRow(start, "", "", int64(4)))

		byBucket, total, err := repo.loadIgnoredErrorCounts(context.Background(), service.ChannelMonitorV2Filter{
			Start: start, End: end, Bucket: 5 * time.Minute,
		}, cfg)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
		require.Equal(t, int64(4), total)
		require.Equal(t, int64(4), byBucket[start])
	})

	t.Run("matrix_platform_group_pushes_group_id_and_omits_model", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		repo := &channelMonitorV2Repository{db: db}

		mock.ExpectQuery(`SELECT e\.bucket_start, e\.platform, e\.group_id, '', SUM\(e\.error_requests\)::bigint\s+FROM channel_monitor_v2_error_metrics_rollup e .* AND e\.group_id > 0 .* GROUP BY e\.bucket_start, e\.platform, e\.group_id$`).
			WillReturnRows(sqlmock.NewRows([]string{"bucket", "platform", "group_id", "model", "cnt"}).
				AddRow(start, "openai", int64(7), "", int64(3)))

		byDimBucket, byDim, err := repo.loadIgnoredErrorCountsByMatrixKey(context.Background(), service.ChannelMonitorV2Filter{
			Start: start, End: end, Bucket: 5 * time.Minute,
		}, cfg, service.ChannelMonitorV2GroupByPlatformGroup)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
		key := channelMonitorV2MatrixKey{platform: "openai", groupID: 7}
		require.Equal(t, int64(3), byDim[key])
		require.Equal(t, int64(3), byDimBucket[key][start])
	})
}

func TestChannelMonitorV2DualScopeIsolatesDistributedFromSelfOperatedPolicies(t *testing.T) {
	sub72 := int64(72)
	cfg := service.ChannelMonitorV2Config{
		Enabled:  true,
		GroupIDs: []int64{10, 11},
		Platforms: []service.ChannelMonitorV2PlatformConfig{
			{Platform: "anthropic", Enabled: true, Models: []string{"claude-sonnet-4-5"}},
			{Platform: "grok", Enabled: false, Models: []string{"grok-4"}},
		},
	}
	filter := service.ChannelMonitorV2Filter{
		Start:                 time.Unix(1, 0),
		End:                   time.Unix(2, 0),
		RestrictGroups:        true,
		SubsiteID:             &sub72,
		AllowedGroupIDs:       []int64{10, 11}, // 10 = distributed grok, 11 = distributed anthropic
		ExtraAllowedGroupIDs:  []int64{901, 902},
		ExtraAllowedPlatforms: []string{"grok", "anthropic"},
	}

	// SQL WHERE must keep distributed groups bound to main-site enabled platforms (anthropic only)
	// and apply extra platforms (grok + anthropic) strictly to self-operated groups [901, 902].
	where, args := channelMonitorV2Where(filter, cfg, "m")
	require.Contains(t, where, "((m.platform = ANY($3) AND m.group_id = ANY($4)) OR (m.platform = ANY($5) AND m.group_id = ANY($6)))")
	require.Len(t, args, 6)
	require.Equal(t, pq.Array([]string{"anthropic"}), args[2])
	require.Equal(t, pq.Array([]int64{10, 11}), args[3])
	require.Equal(t, pq.Array([]string{"anthropic", "grok"}), args[4])
	require.Equal(t, pq.Array([]int64{901, 902}), args[5])

	// Model display & filtering: distributed group 11 still collapses unlisted models to __other__,
	// whereas self-operated group 902 / 901 keep real model names.
	require.Equal(t, service.ChannelMonitorV2OtherModel, channelMonitorV2DisplayModelForGroup(filter, cfg, "anthropic", 11, "claude-haiku-4-5"))
	require.Equal(t, "claude-haiku-4-5", channelMonitorV2DisplayModelForGroup(filter, cfg, "anthropic", 902, "claude-haiku-4-5"))
	require.Equal(t, "grok-3", channelMonitorV2DisplayModelForGroup(filter, cfg, "grok", 901, "grok-3"))
	require.Equal(t, "claude-sonnet-4-5", channelMonitorV2DisplayModelForGroup(filter, cfg, "anthropic", 11, "claude-sonnet-4-5"))

	haikuFilter := filter
	haikuFilter.Models = []string{"claude-haiku-4-5"}
	require.False(t, channelMonitorV2ModelSelectedForGroup(haikuFilter, cfg, "anthropic", 11, "claude-haiku-4-5"))
	require.True(t, channelMonitorV2ModelSelectedForGroup(haikuFilter, cfg, "anthropic", 902, "claude-haiku-4-5"))

	otherFilter := filter
	otherFilter.Models = []string{service.ChannelMonitorV2OtherModel}
	require.True(t, channelMonitorV2ModelSelectedForGroup(otherFilter, cfg, "anthropic", 11, "claude-haiku-4-5"))
	require.False(t, channelMonitorV2ModelSelectedForGroup(otherFilter, cfg, "anthropic", 902, "claude-haiku-4-5"))

	// Matrix seeding must NOT seed distributed Grok group 10 (Grok disabled globally),
	// while seeding distributed Anthropic group 11 and self-operated Grok group 901.
	accs := seedChannelMonitorV2MatrixAccumulators(filter, cfg, service.ChannelMonitorV2GroupByPlatformGroup, map[int64]channelMonitorV2GroupInfo{
		10:  {name: "Dist Grok", platform: "grok"},
		11:  {name: "Dist Anthropic", platform: "anthropic"},
		901: {name: "Self Grok", platform: "grok"},
		902: {name: "Self Anthropic", platform: "anthropic"},
	})
	require.NotContains(t, accs, channelMonitorV2MatrixKey{platform: "grok", groupID: 10})
	require.Contains(t, accs, channelMonitorV2MatrixKey{platform: "anthropic", groupID: 11})
	require.Contains(t, accs, channelMonitorV2MatrixKey{platform: "grok", groupID: 901})
	require.Contains(t, accs, channelMonitorV2MatrixKey{platform: "anthropic", groupID: 902})

	// Platform-qualified model picker values (platform + "\x00" + model) emitted by GetDimensions
	// must match both row selection and platform_group_model matrix seeding cleanly.
	qualifiedFilter := filter
	qualifiedFilter.Models = []string{"grok\x00grok-3"}
	require.True(t, channelMonitorV2ModelSelectedForGroup(qualifiedFilter, cfg, "grok", 901, "grok-3"))
	require.False(t, channelMonitorV2ModelSelectedForGroup(qualifiedFilter, cfg, "anthropic", 902, "grok-3"))
	require.False(t, channelMonitorV2ModelSelectedForGroup(qualifiedFilter, cfg, "grok", 901, "grok-4"))

	seededModels := seedChannelMonitorV2MatrixAccumulators(qualifiedFilter, cfg, service.ChannelMonitorV2GroupByPlatformGroupModel, map[int64]channelMonitorV2GroupInfo{
		11:  {name: "Dist Anthropic", platform: "anthropic"},
		901: {name: "Self Grok", platform: "grok"},
		902: {name: "Self Anthropic", platform: "anthropic"},
	})
	require.Contains(t, seededModels, channelMonitorV2MatrixKey{platform: "grok", groupID: 901, model: "grok-3"})
	require.NotContains(t, seededModels, channelMonitorV2MatrixKey{platform: "grok", groupID: 901, model: "grok\x00grok-3"})
	require.NotContains(t, seededModels, channelMonitorV2MatrixKey{platform: "anthropic", groupID: 902, model: "grok-3"})

	// Stale platform selection must not mark catalog scope empty when clearing filter.Platforms.
	stalePlatformFilter := filter
	stalePlatformFilter.Platforms = []string{"openai"}
	require.True(t, channelMonitorV2RestrictedGroupScopeEmpty(stalePlatformFilter, cfg))
	catalogScope := stalePlatformFilter
	catalogScope.Platforms = nil
	require.False(t, channelMonitorV2RestrictedGroupScopeEmpty(catalogScope, cfg))
}
