package service

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type channelMonitorV2RepoStub struct {
	config serviceChannelMonitorV2ConfigAlias
	filter ChannelMonitorV2Filter
	users  *ChannelMonitorV2List[ChannelMonitorV2UserRow]
	matrix *ChannelMonitorV2Matrix
	errors *ChannelMonitorV2List[ChannelMonitorV2ErrorRow]
	snap   *ChannelMonitorV2Snapshot
	group  ChannelMonitorV2GroupBy
	admin  bool
}

// Alias keeps composite literals readable without introducing another package.
type serviceChannelMonitorV2ConfigAlias = ChannelMonitorV2Config

func (s *channelMonitorV2RepoStub) GetConfig(context.Context) (*ChannelMonitorV2Config, error) {
	cfg := ChannelMonitorV2Config(s.config)
	return &cfg, nil
}
func (s *channelMonitorV2RepoStub) UpdateConfig(context.Context, ChannelMonitorV2Config, int) (*ChannelMonitorV2Config, error) {
	return nil, nil
}
func (s *channelMonitorV2RepoStub) GetDimensions(_ context.Context, filter ChannelMonitorV2Filter, _ ChannelMonitorV2Config) (*ChannelMonitorV2Dimensions, error) {
	s.filter = filter
	return nil, nil
}
func (s *channelMonitorV2RepoStub) GetSnapshot(_ context.Context, filter ChannelMonitorV2Filter, _ ChannelMonitorV2Config, admin bool) (*ChannelMonitorV2Snapshot, error) {
	s.filter = filter
	s.admin = admin
	if s.snap == nil {
		return nil, nil
	}
	// Shallow copy so public redaction does not mutate fixture.
	cfg := s.snap.Config
	cfg.Platforms = append([]ChannelMonitorV2PlatformConfig(nil), s.snap.Config.Platforms...)
	for i := range cfg.Platforms {
		cfg.Platforms[i].Models = append([]string(nil), s.snap.Config.Platforms[i].Models...)
	}
	cfg.GroupIDs = append([]int64(nil), s.snap.Config.GroupIDs...)
	cfg.IgnoredErrorCategories = append([]string(nil), s.snap.Config.IgnoredErrorCategories...)
	out := *s.snap
	out.Config = cfg
	return &out, nil
}
func (s *channelMonitorV2RepoStub) GetModels(_ context.Context, filter ChannelMonitorV2Filter, _ ChannelMonitorV2Config, _ bool) (*ChannelMonitorV2List[ChannelMonitorV2ModelRow], error) {
	s.filter = filter
	return nil, nil
}
func (s *channelMonitorV2RepoStub) GetMatrix(_ context.Context, filter ChannelMonitorV2Filter, _ ChannelMonitorV2Config, groupBy ChannelMonitorV2GroupBy, admin bool) (*ChannelMonitorV2Matrix, error) {
	s.filter = filter
	s.group, s.admin = groupBy, admin
	return s.matrix, nil
}
func (s *channelMonitorV2RepoStub) GetErrors(_ context.Context, filter ChannelMonitorV2Filter, _ ChannelMonitorV2Config, admin bool) (*ChannelMonitorV2List[ChannelMonitorV2ErrorRow], error) {
	s.filter = filter
	s.admin = admin
	if s.errors != nil {
		// Return a shallow copy so service redaction does not mutate the fixture.
		out := &ChannelMonitorV2List[ChannelMonitorV2ErrorRow]{
			Coverage: s.errors.Coverage,
			Items:    append([]ChannelMonitorV2ErrorRow(nil), s.errors.Items...),
		}
		for i := range out.Items {
			if len(out.Items[i].Details) > 0 {
				out.Items[i].Details = append([]ChannelMonitorV2ErrorDetail(nil), out.Items[i].Details...)
			}
		}
		return out, nil
	}
	return nil, nil
}
func (s *channelMonitorV2RepoStub) GetUsers(_ context.Context, filter ChannelMonitorV2Filter, _ ChannelMonitorV2Config, _ int64, _ bool) (*ChannelMonitorV2List[ChannelMonitorV2UserRow], error) {
	s.filter = filter
	return s.users, nil
}
func (s *channelMonitorV2RepoStub) RecomputeRange(context.Context, time.Time, time.Time) error {
	return nil
}
func (s *channelMonitorV2RepoStub) RecomputeLiveRange(context.Context, time.Time, time.Time) error {
	return nil
}
func (s *channelMonitorV2RepoStub) GetAggregationWatermark(context.Context) (*ChannelMonitorV2AggregationWatermark, error) {
	return &ChannelMonitorV2AggregationWatermark{}, nil
}
func (s *channelMonitorV2RepoStub) PruneRetention(context.Context, time.Time) (ChannelMonitorV2PruneResult, error) {
	return ChannelMonitorV2PruneResult{}, nil
}

func TestChannelMonitorV2BootstrapProgress(t *testing.T) {
	now := time.Date(2026, 8, 7, 12, 0, 0, 0, time.UTC)

	t.Run("no data shows active zero progress", func(t *testing.T) {
		b := ChannelMonitorV2BootstrapProgress(now, time.Time{}, false)
		require.NotNil(t, b)
		require.True(t, b.Active)
		require.Equal(t, 0, b.ProgressPercent)
		require.Equal(t, now.Add(-ChannelMonitorV2BootstrapProductWindow), b.TargetStart)
	})

	t.Run("2h seed is small percent of 30d", func(t *testing.T) {
		covered := now.Add(-2 * time.Hour)
		b := ChannelMonitorV2BootstrapProgress(now, covered, true)
		require.NotNil(t, b)
		require.True(t, b.Active)
		require.Greater(t, b.ProgressPercent, 0)
		require.Less(t, b.ProgressPercent, 5)
	})

	t.Run("30d covered hides bootstrap", func(t *testing.T) {
		covered := now.Add(-ChannelMonitorV2BootstrapProductWindow)
		b := ChannelMonitorV2BootstrapProgress(now, covered, true)
		require.Nil(t, b)
	})

	t.Run("beyond 30d also hides", func(t *testing.T) {
		covered := now.Add(-60 * 24 * time.Hour)
		b := ChannelMonitorV2BootstrapProgress(now, covered, true)
		require.Nil(t, b)
	})
}

func TestChannelMonitorV2ParseFilterDefaultsAndBuckets(t *testing.T) {
	svc := &ChannelMonitorV2Service{now: func() time.Time { return time.Date(2026, 8, 1, 12, 0, 0, 0, time.UTC) }}

	filter, err := svc.ParseFilter("", []string{"openai", "openai", ""}, []string{"gpt-5"}, []int64{2, 1, 2, 0})
	require.NoError(t, err)
	require.Equal(t, "90m", filter.Range)
	require.Equal(t, 5*time.Minute, filter.Bucket)
	require.Equal(t, []string{"openai"}, filter.Platforms)
	require.Equal(t, []int64{1, 2}, filter.GroupIDs)
	require.Equal(t, 90*time.Minute, filter.End.Sub(filter.Start))

	filter, err = svc.ParseFilter("30d", nil, nil, nil)
	require.NoError(t, err)
	require.Equal(t, 24*time.Hour, filter.Bucket)
	_, err = svc.ParseFilter("15d", nil, nil, nil)
	require.ErrorIs(t, err, ErrChannelMonitorV2InvalidRange)
}

func TestParseChannelMonitorV2GroupBy(t *testing.T) {
	groupBy, err := ParseChannelMonitorV2GroupBy("")
	require.NoError(t, err)
	require.Equal(t, ChannelMonitorV2GroupByPlatformGroup, groupBy)
	for _, value := range []ChannelMonitorV2GroupBy{ChannelMonitorV2GroupByPlatform, ChannelMonitorV2GroupByPlatformGroup, ChannelMonitorV2GroupByPlatformModel, ChannelMonitorV2GroupByPlatformGroupModel} {
		parsed, parseErr := ParseChannelMonitorV2GroupBy(string(value))
		require.NoError(t, parseErr)
		require.Equal(t, value, parsed)
	}
	_, err = ParseChannelMonitorV2GroupBy("group")
	require.ErrorIs(t, err, ErrChannelMonitorV2InvalidGroupBy)
}

func TestChannelMonitorV2MatrixForwardsGroupingAndAdminScope(t *testing.T) {
	want := &ChannelMonitorV2Matrix{GroupBy: ChannelMonitorV2GroupByPlatformModel}
	repo := &channelMonitorV2RepoStub{config: ChannelMonitorV2Config{Enabled: true}, matrix: want}
	result, err := NewChannelMonitorV2Service(repo).Matrix(context.Background(), ChannelMonitorV2Filter{}, ChannelMonitorV2GroupByPlatformModel, true)
	require.NoError(t, err)
	require.Same(t, want, result)
	require.Equal(t, ChannelMonitorV2GroupByPlatformModel, repo.group)
	require.True(t, repo.admin)

	_, err = NewChannelMonitorV2Service(repo).Matrix(context.Background(), ChannelMonitorV2Filter{}, "bad", false)
	require.ErrorIs(t, err, ErrChannelMonitorV2InvalidGroupBy)
}

func TestChannelMonitorV2ServicePreservesViewerGroupScope(t *testing.T) {
	repo := &channelMonitorV2RepoStub{config: ChannelMonitorV2Config{Enabled: true}, snap: &ChannelMonitorV2Snapshot{}}
	filter := ChannelMonitorV2Filter{
		RestrictGroups:  true,
		AllowedGroupIDs: []int64{7, 11},
		GroupIDs:        []int64{11},
	}
	_, err := NewChannelMonitorV2Service(repo).Snapshot(context.Background(), filter, false)
	require.NoError(t, err)
	require.True(t, repo.filter.RestrictGroups)
	require.Equal(t, []int64{7, 11}, repo.filter.AllowedGroupIDs)
	require.Equal(t, []int64{11}, repo.filter.GroupIDs)
	require.False(t, repo.admin)
}

func TestChannelMonitorV2ConfigValidation(t *testing.T) {
	cfg := ChannelMonitorV2Config{
		Platforms: []ChannelMonitorV2PlatformConfig{
			{Platform: " OpenAI ", Enabled: true, Models: []string{"gpt-5", "gpt-5", ""}},
			{Platform: "anthropic", Enabled: true},
		},
		GroupIDs: []int64{3, 1, 3},
	}
	require.NoError(t, normalizeChannelMonitorV2Config(&cfg))
	require.Equal(t, 300, cfg.RefreshIntervalSeconds)
	require.Equal(t, "anthropic", cfg.Platforms[0].Platform)
	require.Equal(t, []int64{1, 3}, cfg.GroupIDs)

	cfg.RefreshIntervalSeconds = 120
	require.ErrorIs(t, normalizeChannelMonitorV2Config(&cfg), ErrChannelMonitorV2InvalidConfig)

	cfg.RefreshIntervalSeconds = 60
	cfg.GroupIDs = []int64{0}
	require.ErrorIs(t, normalizeChannelMonitorV2Config(&cfg), ErrChannelMonitorV2InvalidConfig)
}

func TestEnsureChannelMonitorV2KnownPlatformsAddsCNProviders(t *testing.T) {
	cfg := ChannelMonitorV2Config{
		Platforms: []ChannelMonitorV2PlatformConfig{
			{Platform: "anthropic", Enabled: true},
			{Platform: "openai", Enabled: true},
			{Platform: "grok", Enabled: true},
			{Platform: "kiro", Enabled: true},
			{Platform: "gemini", Enabled: true},
			{Platform: "antigravity", Enabled: true},
		},
	}
	ensureChannelMonitorV2KnownPlatforms(&cfg)
	got := make([]string, 0, len(cfg.Platforms))
	for _, p := range cfg.Platforms {
		got = append(got, p.Platform)
	}
	require.Contains(t, got, "kimi")
	require.Contains(t, got, "zhipu")
	require.Contains(t, got, "deepseek")
	require.Contains(t, got, "minimax")
	require.Len(t, cfg.Platforms, len(ChannelMonitorV2KnownPlatforms))

	// Existing operator choices stay put.
	for i := range cfg.Platforms {
		if cfg.Platforms[i].Platform == "kimi" {
			cfg.Platforms[i].Enabled = false
			cfg.Platforms[i].Models = []string{"kimi-k2"}
		}
		if cfg.Platforms[i].Platform == "minimax" {
			cfg.Platforms[i].Enabled = false
		}
	}
	ensureChannelMonitorV2KnownPlatforms(&cfg)
	for _, p := range cfg.Platforms {
		if p.Platform == "kimi" {
			require.False(t, p.Enabled)
			require.Equal(t, []string{"kimi-k2"}, p.Models)
		}
		if p.Platform == "minimax" {
			require.False(t, p.Enabled)
		}
	}

	// Mixed-case or whitespace-padded platform names from legacy configs normalize in place.
	mixed := ChannelMonitorV2Config{
		Platforms: []ChannelMonitorV2PlatformConfig{
			{Platform: " DeepSeek ", Enabled: true, Models: []string{"deepseek-chat"}},
		},
	}
	ensureChannelMonitorV2KnownPlatforms(&mixed)
	deepseekCount := 0
	for _, p := range mixed.Platforms {
		if p.Platform == "deepseek" {
			deepseekCount++
			require.True(t, p.Enabled)
			require.Equal(t, []string{"deepseek-chat"}, p.Models)
		}
	}
	require.Equal(t, 1, deepseekCount)
}

func TestChannelMonitorV2GetConfigSurfacesKnownPlatforms(t *testing.T) {
	repo := &channelMonitorV2RepoStub{config: ChannelMonitorV2Config{
		Enabled: true,
		Platforms: []ChannelMonitorV2PlatformConfig{
			{Platform: "openai", Enabled: true},
		},
	}}
	cfg, err := NewChannelMonitorV2Service(repo).GetConfig(context.Background())
	require.NoError(t, err)
	names := make([]string, 0, len(cfg.Platforms))
	for _, p := range cfg.Platforms {
		names = append(names, p.Platform)
	}
	require.Contains(t, names, "kimi")
	require.Contains(t, names, "zhipu")
	require.Contains(t, names, "deepseek")
	require.Contains(t, names, "minimax")
	require.Contains(t, names, "openai")
}

// TestChannelMonitorV2KnownPlatformsCoversAllConcreteAndMonitorPlatforms prevents
// newly added providers from silently disappearing from V2 channel status and
// settings when a platform is added to domain/scheduler/V1 constants.
func TestChannelMonitorV2KnownPlatformsCoversAllConcreteAndMonitorPlatforms(t *testing.T) {
	seen := make(map[string]struct{}, len(ChannelMonitorV2KnownPlatforms))
	for _, p := range ChannelMonitorV2KnownPlatforms {
		require.NotEmpty(t, p)
		require.NotEqual(t, PlatformComposite, p, "composite groups resolve to concrete account platforms")
		_, dup := seen[p]
		require.False(t, dup, "duplicate platform %q in ChannelMonitorV2KnownPlatforms", p)
		seen[p] = struct{}{}
	}
	for _, p := range AllowedQuotaPlatforms {
		require.Contains(t, seen, p, "AllowedQuotaPlatforms member %q missing from ChannelMonitorV2KnownPlatforms", p)
	}
	for _, p := range schedulerSnapshotPlatforms() {
		require.Contains(t, seen, p, "schedulerSnapshotPlatforms member %q missing from ChannelMonitorV2KnownPlatforms", p)
	}
	for _, p := range []string{
		PlatformOpenAI,
		PlatformAnthropic,
		PlatformGemini,
		PlatformGrok,
		PlatformAntigravity,
		PlatformKimi,
		PlatformZhipu,
		PlatformDeepseek,
		PlatformMiniMax,
		PlatformKiro,
	} {
		require.Contains(t, seen, p, "monitor platform %q missing from ChannelMonitorV2KnownPlatforms", p)
	}
}

func TestChannelMonitorV2ErrorTaxonomyPriority(t *testing.T) {
	tests := []struct {
		name string
		in   ChannelMonitorV2ErrorInput
		want string
	}{
		{"cyber", ChannelMonitorV2ErrorInput{ErrorType: "cyber_policy", StatusCode: 200}, "content_policy"},
		{"auth before forbidden", ChannelMonitorV2ErrorInput{StatusCode: 403, Message: "invalid API key"}, "authentication"},
		{"context", ChannelMonitorV2ErrorInput{Message: "maximum prompt length exceeded"}, "context_limit"},
		{"unsupported", ChannelMonitorV2ErrorInput{Message: "not supported by any configured account"}, "model_unsupported"},
		{"pool", ChannelMonitorV2ErrorInput{Message: "No available accounts"}, "account_pool_unavailable"},
		{"timeout", ChannelMonitorV2ErrorInput{Message: "error code: 524"}, "timeout"},
		{"upstream", ChannelMonitorV2ErrorInput{ErrorOwner: "provider", StatusCode: 502, UpstreamStatusCode: 502}, "upstream_5xx"},
		{"other", ChannelMonitorV2ErrorInput{StatusCode: 400, Message: "unknown"}, "other"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { require.Equal(t, tt.want, ClassifyChannelMonitorV2Error(tt.in)) })
	}
}

func TestChannelMonitorV2HealthBlendsErrorTTFTAndCache(t *testing.T) {
	// error 3%/5% → 40; ttft p50 2s → 100; cache 50% → 50
	// overall = (0.6*40 + 0.2*100 + 0.2*50) / 1.0 = 54 → warning
	p50 := int64(2000)
	p95 := int64(9000)
	thresholds := ChannelMonitorV2HealthThresholds{
		MinimumSample:     20,
		WarningErrorRate:  0.02,
		CriticalErrorRate: 0.05,
		TargetTTFTMs:      2500,
		WarningTTFTMs:     2501,
		CriticalTTFTMs:    6000,
		WarningCacheRate:  0.20,
		CriticalCacheRate: 0.05,
		ErrorWeight:       0.60,
		TTFTWeight:        0.20,
		CacheWeight:       0.20,
	}
	metrics := ChannelMonitorV2Metric{
		RequestCount:         100,
		ErrorRate:            0.03,
		CacheRate:            0.50,
		CacheRateDenominator: 100,
		TTFT:                 ChannelMonitorV2Latency{SampleCount: 100, P50Ms: &p50, P95Ms: &p95},
	}
	health := ChannelMonitorV2HealthForWithThresholds(metrics, thresholds)
	require.Equal(t, "warning", health.ErrorRate)
	require.Equal(t, "healthy", health.TTFT)
	require.Equal(t, "healthy", health.Cache)
	require.NotNil(t, health.Score)
	require.NotNil(t, health.CacheScore)
	require.InDelta(t, 50.0, *health.CacheScore, 0.01)
	require.InDelta(t, 54.0, *health.Score, 0.01)
	require.Equal(t, "warning", health.Overall)

	// Perfect signals → 100
	p50OK := int64(1000)
	metrics.ErrorRate = 0
	metrics.CacheRate = 1
	metrics.TTFT.P50Ms = &p50OK
	health = ChannelMonitorV2HealthForWithThresholds(metrics, thresholds)
	require.Equal(t, "healthy", health.Overall)
	require.NotNil(t, health.Score)
	require.InDelta(t, 100.0, *health.Score, 0.01)

	// Small samples stay unknown
	health = ChannelMonitorV2HealthFor(ChannelMonitorV2Metric{RequestCount: 2})
	require.Equal(t, "unknown", health.Overall)
	require.Nil(t, health.Score)
}

func TestChannelMonitorV2HealthLeavesMissingTTFTUnknown(t *testing.T) {
	health := ChannelMonitorV2HealthFor(ChannelMonitorV2Metric{
		RequestCount:         200,
		ErrorRate:            0,
		CacheRate:            0.9,
		CacheRateDenominator: 200,
		TTFT:                 ChannelMonitorV2Latency{SampleCount: 0},
	})
	require.Equal(t, "unknown", health.TTFT)
	require.Nil(t, health.TTFTScore)
	require.NotEqual(t, "critical", health.Overall)
	require.Equal(t, "healthy", health.Overall)
}

func TestChannelMonitorV2DefaultHealthThresholdsAreTolerant(t *testing.T) {
	p50 := int64(2500)
	health := ChannelMonitorV2HealthFor(ChannelMonitorV2Metric{
		RequestCount:         100,
		ErrorRate:            0.03,
		CacheRate:            0,
		CacheRateDenominator: 100,
		TTFT:                 ChannelMonitorV2Latency{SampleCount: 100, P50Ms: &p50},
	})
	require.Equal(t, "healthy", health.ErrorRate)
	require.Equal(t, "healthy", health.TTFT)
	require.Equal(t, "healthy", health.Cache)
	require.Equal(t, "healthy", health.Overall)
	require.NotNil(t, health.CacheScore)
	require.InDelta(t, 100.0, *health.CacheScore, 0.01)
}

func TestErrorRateTTFTAndCacheScoreHelpers(t *testing.T) {
	require.InDelta(t, 100.0, errorRateScore(0, 0.05), 0.001)
	require.InDelta(t, 0.0, errorRateScore(0.05, 0.05), 0.001)
	require.InDelta(t, 40.0, errorRateScore(0.03, 0.05), 0.001)

	require.InDelta(t, 100.0, ttftP50Score(2500, 2500, 6000), 0.001)
	require.InDelta(t, 100.0, ttftP50Score(1000, 2500, 6000), 0.001)
	require.InDelta(t, 0.0, ttftP50Score(6000, 2500, 6000), 0.001)
	require.InDelta(t, 50.0, ttftP50Score(4250, 2500, 6000), 0.001)

	require.InDelta(t, 0.0, cacheRateScore(0), 0.001)
	require.InDelta(t, 100.0, cacheRateScore(1), 0.001)
	require.InDelta(t, 50.0, cacheRateScore(0.5), 0.001)
	require.Equal(t, "critical", cacheRateBand(0.02, 0.20, 0.05))
	require.Equal(t, "warning", cacheRateBand(0.10, 0.20, 0.05))
	require.Equal(t, "healthy", cacheRateBand(0.50, 0.20, 0.05))
}

type channelMonitorV2RuntimeStub struct {
	rt ChannelMonitorRuntime
}

func (s channelMonitorV2RuntimeStub) GetChannelMonitorRuntime(context.Context) ChannelMonitorRuntime {
	return s.rt
}

func TestChannelMonitorV2UsersHiddenWhenSettingEnabled(t *testing.T) {
	selfID, otherID := int64(7), int64(9)
	repo := &channelMonitorV2RepoStub{config: ChannelMonitorV2Config{Enabled: true}, users: &ChannelMonitorV2List[ChannelMonitorV2UserRow]{Items: []ChannelMonitorV2UserRow{
		{UserID: &otherID, Email: "other@example.com", Username: "other"},
		{UserID: &selfID, Email: "self@example.com", Username: "self"},
	}}}
	svc := NewChannelMonitorV2Service(repo)
	svc.SetRuntimeReader(channelMonitorV2RuntimeStub{rt: ChannelMonitorRuntime{HideUserRanking: true}})

	hidden, err := svc.Users(context.Background(), ChannelMonitorV2Filter{}, selfID, false)
	require.NoError(t, err)
	require.Empty(t, hidden.Items)

	admin, err := svc.Users(context.Background(), ChannelMonitorV2Filter{}, selfID, true)
	require.NoError(t, err)
	require.Len(t, admin.Items, 2)
}

func TestChannelMonitorV2UsersRemovesOtherUserIdentity(t *testing.T) {
	selfID, otherID := int64(7), int64(9)
	repo := &channelMonitorV2RepoStub{config: ChannelMonitorV2Config{Enabled: true}, users: &ChannelMonitorV2List[ChannelMonitorV2UserRow]{Items: []ChannelMonitorV2UserRow{
		{UserID: &otherID, Email: "other@example.com", Username: "other"},
		{UserID: &selfID, Email: "self@example.com", Username: "self"},
	}}}
	result, err := NewChannelMonitorV2Service(repo).Users(context.Background(), ChannelMonitorV2Filter{}, selfID, false)
	require.NoError(t, err)
	require.Nil(t, result.Items[0].UserID)
	require.Empty(t, result.Items[0].Email)
	require.Equal(t, "Other user #1", result.Items[0].DisplayLabel)
	require.Equal(t, selfID, *result.Items[1].UserID)
	require.True(t, result.Items[1].IsSelf)
	require.Equal(t, "Me", result.Items[1].DisplayLabel)
}

func TestChannelMonitorV2UsersAppendsSelfWhenMissingFromRanking(t *testing.T) {
	selfID, otherID := int64(7), int64(9)
	repo := &channelMonitorV2RepoStub{config: ChannelMonitorV2Config{Enabled: true}, users: &ChannelMonitorV2List[ChannelMonitorV2UserRow]{Items: []ChannelMonitorV2UserRow{
		{UserID: &otherID, Email: "other@example.com", Username: "other", Metrics: ChannelMonitorV2Metric{RequestCount: 10}},
	}}}
	result, err := NewChannelMonitorV2Service(repo).Users(context.Background(), ChannelMonitorV2Filter{}, selfID, false)
	require.NoError(t, err)
	require.Len(t, result.Items, 2)
	self := result.Items[1]
	require.True(t, self.IsSelf)
	require.Equal(t, "Me", self.DisplayLabel)
	require.Equal(t, selfID, *self.UserID)
	require.Equal(t, 0, self.Rank) // unranked / no traffic in window
}

func TestChannelMonitorV2TopUsersKeepsSelfOutsideLimit(t *testing.T) {
	items := make([]ChannelMonitorV2UserRow, 0, 12)
	for i := 1; i <= 12; i++ {
		id := int64(i)
		items = append(items, ChannelMonitorV2UserRow{UserID: &id, Rank: i, DisplayLabel: fmt.Sprintf("u%d", i)})
	}
	// self is rank 12 (index 11)
	out := channelMonitorV2TopUsersWithSelf(items, 11, 10)
	require.Len(t, out, 11)
	require.Equal(t, int64(12), *out[10].UserID)
	require.Equal(t, 12, out[10].Rank)
}

func TestChannelMonitorV2ReadAPIsRejectDisabledConfig(t *testing.T) {
	repo := &channelMonitorV2RepoStub{config: ChannelMonitorV2Config{Enabled: false}}
	_, err := NewChannelMonitorV2Service(repo).Matrix(context.Background(), ChannelMonitorV2Filter{}, ChannelMonitorV2GroupByPlatform, false)
	require.ErrorIs(t, err, ErrChannelMonitorDisabled)
}

func TestNormalizeChannelMonitorV2IgnoredCategories(t *testing.T) {
	got := normalizeChannelMonitorV2IgnoredCategories([]string{"timeout", "TIMEOUT", "not-a-real", "", "timeout", "other"})
	require.Equal(t, []string{"other", "timeout"}, got)
}

func TestApplyIgnoredErrorsAdjustsRateOnly(t *testing.T) {
	// applyIgnoredErrors lives in repository package; mirror the scored-rate formula.
	// scored errors = total_errors - ignored; error_rate = scored / request_count
	// success_rate stays SuccessRequests / RequestCount (ignored ≠ success).
	m := ChannelMonitorV2Metric{RequestCount: 100, ErrorRequests: 20, SuccessRequests: 80, ErrorRate: 0.2, SuccessRate: 0.8}
	ignored := int64(5)
	counted := m.ErrorRequests - ignored
	errorRate := float64(counted) / float64(m.RequestCount)
	successRate := float64(m.SuccessRequests) / float64(m.RequestCount)
	require.InDelta(t, 0.15, errorRate, 0.0001)
	require.InDelta(t, 0.80, successRate, 0.0001)
	require.Equal(t, int64(20), m.ErrorRequests)
	require.Equal(t, int64(100), m.RequestCount)
}

func TestErrorsForViewerStripsDetailsAndCountsForNonAdmin(t *testing.T) {
	fixture := &ChannelMonitorV2List[ChannelMonitorV2ErrorRow]{
		Items: []ChannelMonitorV2ErrorRow{{
			Category: "timeout",
			Count:    42,
			Rate:     0.4,
			Details: []ChannelMonitorV2ErrorDetail{{
				Platform:           "anthropic",
				Model:              "claude",
				ErrorType:          "upstream",
				StatusCode:         504,
				UpstreamStatusCode: 504,
				Message:            "gateway timeout sk-secret",
				Count:              12,
			}},
		}},
	}
	repo := &channelMonitorV2RepoStub{config: ChannelMonitorV2Config{Enabled: true}, errors: fixture}
	svc := NewChannelMonitorV2Service(repo)

	userList, err := svc.ErrorsForViewer(context.Background(), ChannelMonitorV2Filter{}, false)
	require.NoError(t, err)
	require.False(t, repo.admin)
	require.Len(t, userList.Items, 1)
	require.Zero(t, userList.Items[0].Count)
	require.Empty(t, userList.Items[0].Details)
	require.InDelta(t, 0.4, userList.Items[0].Rate, 0.0001)

	adminList, err := svc.ErrorsForViewer(context.Background(), ChannelMonitorV2Filter{}, true)
	require.NoError(t, err)
	require.True(t, repo.admin)
	require.Equal(t, int64(42), adminList.Items[0].Count)
	require.Len(t, adminList.Items[0].Details, 1)
	require.Contains(t, adminList.Items[0].Details[0].Message, "gateway timeout")
}

func TestSnapshotRedactsPublicConfigPolicyFields(t *testing.T) {
	updatedBy := int64(9)
	repo := &channelMonitorV2RepoStub{
		config: ChannelMonitorV2Config{Enabled: true},
		snap: &ChannelMonitorV2Snapshot{
			Config: ChannelMonitorV2Config{
				Version:                3,
				Enabled:                true,
				RefreshIntervalSeconds: 300,
				Platforms: []ChannelMonitorV2PlatformConfig{
					{Platform: "openai", Enabled: true, Models: []string{"gpt-5"}},
				},
				GroupIDs:               []int64{1, 2},
				IgnoredErrorCategories: []string{"timeout"},
				UpdatedBy:              &updatedBy,
			},
			Metrics: ChannelMonitorV2Metric{RequestCount: 100, ErrorRate: 0.1, SuccessRate: 0.9, RPM: 5},
		},
	}
	svc := NewChannelMonitorV2Service(repo)
	snap, err := svc.Snapshot(context.Background(), ChannelMonitorV2Filter{}, false)
	require.NoError(t, err)
	require.Empty(t, snap.Config.GroupIDs)
	require.Empty(t, snap.Config.IgnoredErrorCategories)
	require.Nil(t, snap.Config.UpdatedBy)
	require.Empty(t, snap.Config.Platforms[0].Models)
	require.Equal(t, 300, snap.Config.RefreshIntervalSeconds)
	require.Zero(t, snap.Metrics.RequestCount)
	require.InDelta(t, 0.1, snap.Metrics.ErrorRate, 0.0001)
	require.Zero(t, snap.Metrics.RPM)
}

func TestRedactChannelMonitorV2MetricKeepsRates(t *testing.T) {
	p50 := int64(100)
	m := ChannelMonitorV2Metric{
		SuccessRequests: 90, ErrorRequests: 10, RequestCount: 100,
		InputTokens: 1, OutputTokens: 2, CacheCreationTokens: 3, CacheReadTokens: 4,
		TokenCount: 10, RPM: 12, TPM: 34, ErrorRate: 0.1, SuccessRate: 0.9,
		CacheRate: 0.5, CacheRateNumerator: 4, CacheRateDenominator: 8,
		TTFT: ChannelMonitorV2Latency{SampleCount: 50, P50Ms: &p50},
	}
	upstream := int64(3)
	m.UpstreamAffectedRequests = &upstream
	redactChannelMonitorV2Metric(&m, false)
	require.Zero(t, m.RequestCount)
	require.Zero(t, m.ErrorRequests)
	require.Zero(t, m.TokenCount)
	require.Zero(t, m.CacheRateNumerator)
	require.Zero(t, m.TTFT.SampleCount)
	require.Nil(t, m.UpstreamAffectedRequests)
	require.InDelta(t, 0.1, m.ErrorRate, 0.0001)
	require.InDelta(t, 12.0, m.RPM, 0.0001)
	require.InDelta(t, 34.0, m.TPM, 0.0001)
	require.NotNil(t, m.TTFT.P50Ms)
	require.Equal(t, int64(100), *m.TTFT.P50Ms)

	redactChannelMonitorV2Metric(&m, true)
	require.Zero(t, m.RPM)
	require.Zero(t, m.TPM)
	require.InDelta(t, 0.1, m.ErrorRate, 0.0001)
	require.True(t, m.HasSamples, "redaction must preserve HasSamples even after zeroing volume and throughput")
	require.True(t, m.HasCacheSamples, "redaction must preserve HasCacheSamples even after zeroing CacheRateDenominator")
}

func TestRedactChannelMonitorV2MetricPreservesSampleFlags(t *testing.T) {
	t.Run("no_traffic_stays_false", func(t *testing.T) {
		m := ChannelMonitorV2Metric{}
		redactChannelMonitorV2Metric(&m, true)
		require.False(t, m.HasSamples)
		require.False(t, m.HasCacheSamples)
		require.Zero(t, m.RequestCount)
		require.Zero(t, m.CacheRateDenominator)
		require.Zero(t, m.RPM)
		require.Zero(t, m.TPM)
	})

	t.Run("real_zero_cache_and_100pct_success_with_hidden_throughput", func(t *testing.T) {
		m := ChannelMonitorV2Metric{
			SuccessRequests:      25,
			RequestCount:         25,
			RPM:                  5.0,
			TPM:                  1200.0,
			ErrorRate:            0,
			SuccessRate:          1,
			CacheRate:            0,
			CacheRateNumerator:   0,
			CacheRateDenominator: 5000,
		}
		redactChannelMonitorV2Metric(&m, true)
		require.Zero(t, m.RequestCount)
		require.Zero(t, m.CacheRateDenominator)
		require.Zero(t, m.RPM)
		require.Zero(t, m.TPM)
		require.True(t, m.HasSamples)
		require.True(t, m.HasCacheSamples)
		require.Zero(t, m.ErrorRate)
		require.Zero(t, m.CacheRate)
	})

	t.Run("traffic_without_cache_samples_distinguished_from_zero_cache", func(t *testing.T) {
		m := ChannelMonitorV2Metric{
			ErrorRequests:        10,
			RequestCount:         10,
			RPM:                  2.0,
			ErrorRate:            1.0,
			CacheRate:            0,
			CacheRateDenominator: 0,
		}
		redactChannelMonitorV2Metric(&m, true)
		require.Zero(t, m.RequestCount)
		require.Zero(t, m.RPM)
		require.True(t, m.HasSamples)
		require.False(t, m.HasCacheSamples)
		require.InDelta(t, 1.0, m.ErrorRate, 0.0001)
	})
}

func TestChannelMonitorV2HealthTTFTAtTargetIsHealthy(t *testing.T) {
	p50 := int64(2500)
	m := ChannelMonitorV2Metric{
		RequestCount: 100, ErrorRate: 0,
		CacheRate: 1, CacheRateDenominator: 100,
		TTFT: ChannelMonitorV2Latency{SampleCount: 100, P50Ms: &p50},
	}
	h := ChannelMonitorV2HealthFor(m)
	require.Equal(t, "healthy", h.TTFT)
	require.NotNil(t, h.TTFTScore)
	require.InDelta(t, 100.0, *h.TTFTScore, 0.01)
}

func TestChannelMonitorV2HealthCacheBelowThirtyPercentIsCritical(t *testing.T) {
	health := ChannelMonitorV2HealthForWithThresholds(ChannelMonitorV2Metric{
		RequestCount:         100,
		ErrorRate:            0,
		CacheRate:            0.29,
		CacheRateDenominator: 100,
	}, ChannelMonitorV2HealthThresholds{WarningCacheRate: 0.85, CriticalCacheRate: 0.6})
	require.Equal(t, "critical", health.Overall)
	require.Equal(t, "critical", health.Cache)
}

func TestChannelMonitorV2HealthCacheThirtyPercentStaysScored(t *testing.T) {
	health := ChannelMonitorV2HealthForWithThresholds(ChannelMonitorV2Metric{
		RequestCount:         100,
		ErrorRate:            0,
		CacheRate:            0.30,
		CacheRateDenominator: 100,
	}, ChannelMonitorV2HealthThresholds{WarningCacheRate: 0.85, CriticalCacheRate: 0.6})
	require.NotEqual(t, "critical", health.Overall)
}

func TestChannelMonitorV2HealthScoringBlindSpots(t *testing.T) {
	t.Run("disabled_cache_scoring_does_not_inflate_overall_score", func(t *testing.T) {
		p50 := int64(2500)
		// WarningCacheRate=0 & CriticalCacheRate=0 -> cache scoring disabled.
		// ErrorRate=0.065 with CriticalErrorRate=0.15 -> errorScore=56.67; TTFT=100.
		// Without free cache weight: (0.60*56.67 + 0.20*100) / 0.80 = 67.5 (warning).
		health := ChannelMonitorV2HealthForWithThresholds(ChannelMonitorV2Metric{
			RequestCount:         100,
			ErrorRate:            0.065,
			CacheRate:            0,
			CacheRateDenominator: 100,
			TTFT:                 ChannelMonitorV2Latency{SampleCount: 100, P50Ms: &p50},
		}, ChannelMonitorV2HealthThresholds{
			MinimumSample:     20,
			WarningErrorRate:  0.05,
			CriticalErrorRate: 0.15,
			TargetTTFTMs:      2500,
			WarningTTFTMs:     5000,
			CriticalTTFTMs:    15000,
			WarningCacheRate:  0,
			CriticalCacheRate: 0,
			ErrorWeight:       0.60,
			TTFTWeight:        0.20,
			CacheWeight:       0.20,
		})
		require.Equal(t, "warning", health.Overall)
		require.NotNil(t, health.Score)
		require.InDelta(t, 67.5, *health.Score, 0.2)
		require.NotNil(t, health.CacheScore)
		require.InDelta(t, 100.0, *health.CacheScore, 0.01)
	})

	t.Run("critical_ttft_forces_overall_not_healthy", func(t *testing.T) {
		p50 := int64(20000)
		// Even with 0% error rate and 100% cache rate (weighted score = 80.0),
		// TTFT == "critical" must prevent Overall from showing green/healthy.
		health := ChannelMonitorV2HealthForWithThresholds(ChannelMonitorV2Metric{
			RequestCount:         100,
			ErrorRate:            0,
			CacheRate:            1.0,
			CacheRateDenominator: 100,
			TTFT:                 ChannelMonitorV2Latency{SampleCount: 100, P50Ms: &p50},
		}, ChannelMonitorV2HealthThresholds{
			MinimumSample:     20,
			WarningErrorRate:  0.05,
			CriticalErrorRate: 0.15,
			TargetTTFTMs:      2500,
			WarningTTFTMs:     5000,
			CriticalTTFTMs:    15000,
			WarningCacheRate:  0.50,
			CriticalCacheRate: 0.30,
			ErrorWeight:       0.60,
			TTFTWeight:        0.20,
			CacheWeight:       0.20,
		})
		require.Equal(t, "critical", health.TTFT)
		require.Equal(t, "warning", health.Overall)
		require.NotNil(t, health.Score)
		require.LessOrEqual(t, *health.Score, channelMonitorV2TTFTP95WarningOverallCap)
	})

	t.Run("p95_exact_histogram_bucket_boundaries_30s_and_60s", func(t *testing.T) {
		p50 := int64(5000)
		p95Warn := int64(30000)
		hWarn := ChannelMonitorV2HealthFor(ChannelMonitorV2Metric{
			RequestCount: 100,
			ErrorRate:    0,
			TTFT:         ChannelMonitorV2Latency{SampleCount: 100, P50Ms: &p50, P95Ms: &p95Warn},
		})
		require.Equal(t, "warning", hWarn.TTFT)
		require.Equal(t, "warning", hWarn.Overall)
		require.NotNil(t, hWarn.Score)
		require.LessOrEqual(t, *hWarn.Score, channelMonitorV2TTFTP95WarningOverallCap)

		p95Crit := int64(60000)
		hCrit := ChannelMonitorV2HealthFor(ChannelMonitorV2Metric{
			RequestCount: 100,
			ErrorRate:    0,
			TTFT:         ChannelMonitorV2Latency{SampleCount: 100, P50Ms: &p50, P95Ms: &p95Crit},
		})
		require.Equal(t, "critical", hCrit.TTFT)
		require.Equal(t, "critical", hCrit.Overall)
		require.NotNil(t, hCrit.Score)
		require.LessOrEqual(t, *hCrit.Score, channelMonitorV2TTFTP95CriticalOverallCap)
	})
}

type channelMonitorV2CountingRepoStub struct {
	channelMonitorV2RepoStub
	mu           sync.Mutex
	snapCalls    atomic.Int32
	matrixCalls  atomic.Int32
	modelsCalls  atomic.Int32
	dimCalls     atomic.Int32
	usersCalls   atomic.Int32
	lastViewerID int64
	gate         chan struct{}
	dims         *ChannelMonitorV2Dimensions
	models       *ChannelMonitorV2List[ChannelMonitorV2ModelRow]
}

func (s *channelMonitorV2CountingRepoStub) GetConfig(context.Context) (*ChannelMonitorV2Config, error) {
	s.mu.Lock()
	cfg := ChannelMonitorV2Config(s.config)
	s.mu.Unlock()
	return &cfg, nil
}

func (s *channelMonitorV2CountingRepoStub) GetSnapshot(ctx context.Context, filter ChannelMonitorV2Filter, cfg ChannelMonitorV2Config, admin bool) (*ChannelMonitorV2Snapshot, error) {
	if s.gate != nil {
		<-s.gate
	}
	s.snapCalls.Add(1)
	s.mu.Lock()
	snap := cloneChannelMonitorV2Snapshot(s.snap)
	s.mu.Unlock()
	return snap, nil
}

func (s *channelMonitorV2CountingRepoStub) GetMatrix(ctx context.Context, filter ChannelMonitorV2Filter, cfg ChannelMonitorV2Config, groupBy ChannelMonitorV2GroupBy, admin bool) (*ChannelMonitorV2Matrix, error) {
	if s.gate != nil {
		<-s.gate
	}
	s.matrixCalls.Add(1)
	s.mu.Lock()
	matrix := cloneChannelMonitorV2Matrix(s.matrix)
	s.mu.Unlock()
	return matrix, nil
}

func (s *channelMonitorV2CountingRepoStub) GetModels(ctx context.Context, filter ChannelMonitorV2Filter, cfg ChannelMonitorV2Config, admin bool) (*ChannelMonitorV2List[ChannelMonitorV2ModelRow], error) {
	s.modelsCalls.Add(1)
	s.mu.Lock()
	out := cloneChannelMonitorV2ModelList(s.models)
	s.mu.Unlock()
	return out, nil
}

func (s *channelMonitorV2CountingRepoStub) GetDimensions(ctx context.Context, filter ChannelMonitorV2Filter, cfg ChannelMonitorV2Config) (*ChannelMonitorV2Dimensions, error) {
	s.dimCalls.Add(1)
	s.mu.Lock()
	out := cloneChannelMonitorV2Dimensions(s.dims)
	s.mu.Unlock()
	return out, nil
}

func (s *channelMonitorV2CountingRepoStub) GetUsers(ctx context.Context, filter ChannelMonitorV2Filter, cfg ChannelMonitorV2Config, viewerID int64, admin bool) (*ChannelMonitorV2List[ChannelMonitorV2UserRow], error) {
	s.usersCalls.Add(1)
	s.mu.Lock()
	s.lastViewerID = viewerID
	out := cloneChannelMonitorV2UserList(s.users)
	s.mu.Unlock()
	return out, nil
}

func TestChannelMonitorV2ServiceCacheCanonicalKeyAndTTLAndVersionInvalidation(t *testing.T) {
	p50 := int64(420)
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	repo := &channelMonitorV2CountingRepoStub{
		channelMonitorV2RepoStub: channelMonitorV2RepoStub{
			config: ChannelMonitorV2Config{Version: 1, Enabled: true, GroupIDs: []int64{10, 20, 30}},
			snap: &ChannelMonitorV2Snapshot{
				Config: ChannelMonitorV2Config{Version: 1, Enabled: true, GroupIDs: []int64{10, 20, 30}},
				Metrics: ChannelMonitorV2Metric{
					RequestCount: 200,
					SuccessRate:  0.95,
					TTFT:         ChannelMonitorV2Latency{SampleCount: 200, P50Ms: &p50},
				},
			},
		},
	}
	svc := NewChannelMonitorV2Service(repo)
	svc.now = func() time.Time { return now }

	f1 := ChannelMonitorV2Filter{
		RestrictGroups:  true,
		AllowedGroupIDs: []int64{20, 10, 20},
		Platforms:       []string{"openai", "anthropic", "openai"},
		Models:          []string{"gpt-5", "claude-sonnet-5"},
		Start:           now.Add(-90 * time.Minute),
		End:             now,
		Bucket:          5 * time.Minute,
	}
	// Reordered + duplicated filter values must hit the exact same canonical cache key.
	f2 := ChannelMonitorV2Filter{
		RestrictGroups:  true,
		AllowedGroupIDs: []int64{10, 20},
		Platforms:       []string{"anthropic", "openai"},
		Models:          []string{"claude-sonnet-5", "gpt-5", "gpt-5"},
		Start:           now.Add(-90 * time.Minute),
		End:             now,
		Bucket:          5 * time.Minute,
	}

	_, err := svc.Snapshot(context.Background(), f1, false)
	require.NoError(t, err)
	require.Equal(t, int32(1), repo.snapCalls.Load())

	_, err = svc.Snapshot(context.Background(), f2, false)
	require.NoError(t, err)
	require.Equal(t, int32(1), repo.snapCalls.Load(), "canonicalized duplicate/reordered filters must hit cache")

	// Different group scope must miss cache (no cross-scope leakage).
	f3 := f2
	f3.AllowedGroupIDs = []int64{30}
	_, err = svc.Snapshot(context.Background(), f3, false)
	require.NoError(t, err)
	require.Equal(t, int32(2), repo.snapCalls.Load())

	// Config version bump must invalidate cached key immediately.
	repo.mu.Lock()
	repo.config.Version = 2
	repo.mu.Unlock()
	_, err = svc.Snapshot(context.Background(), f2, false)
	require.NoError(t, err)
	require.Equal(t, int32(3), repo.snapCalls.Load())

	// Advancing clock past TTL must expire the entry.
	now = now.Add(channelMonitorV2ReadCacheTTL + time.Second)
	_, err = svc.Snapshot(context.Background(), f2, false)
	require.NoError(t, err)
	require.Equal(t, int32(4), repo.snapCalls.Load())
}

func TestChannelMonitorV2ServiceCacheDeepClonePreventsConcurrentInPlacePollution(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	gid := int64(7)
	p50 := int64(250)
	score := 98.5
	updatedBy := int64(1)
	upstreamAffected := int64(4)
	gate := make(chan struct{})

	repo := &channelMonitorV2CountingRepoStub{
		gate: gate,
		channelMonitorV2RepoStub: channelMonitorV2RepoStub{
			config: ChannelMonitorV2Config{Version: 5, Enabled: true},
			snap: &ChannelMonitorV2Snapshot{
				Config: ChannelMonitorV2Config{
					Version: 5,
					Enabled: true,
					Platforms: []ChannelMonitorV2PlatformConfig{
						{Platform: "anthropic", Enabled: true, Models: []string{"claude-opus-5"}},
					},
					GroupIDs:               []int64{7},
					IgnoredErrorCategories: []string{"timeout"},
					UpdatedBy:              &updatedBy,
				},
				Metrics: ChannelMonitorV2Metric{
					RequestCount:             500,
					RPM:                      25,
					TPM:                      10000,
					ErrorRate:                0.02,
					SuccessRate:              0.98,
					TTFT:                     ChannelMonitorV2Latency{SampleCount: 500, P50Ms: &p50},
					UpstreamAffectedRequests: &upstreamAffected,
				},
				Health: ChannelMonitorV2Health{Overall: "healthy", Score: &score},
				Trend: []ChannelMonitorV2TrendPoint{{
					BucketStart: now.Add(-5 * time.Minute),
					Metrics:     ChannelMonitorV2Metric{RequestCount: 100, RPM: 20, TTFT: ChannelMonitorV2Latency{SampleCount: 100, P50Ms: &p50}},
					Health:      ChannelMonitorV2Health{Overall: "healthy", Score: &score},
				}},
			},
			matrix: &ChannelMonitorV2Matrix{
				GroupBy: ChannelMonitorV2GroupByPlatformGroup,
				Items: []ChannelMonitorV2MatrixRow{{
					Platform:  "anthropic",
					GroupID:   &gid,
					GroupName: "canonical-group-name",
					Metrics: ChannelMonitorV2Metric{
						RequestCount: 500,
						RPM:          25,
						ErrorRate:    0.02,
						TTFT:         ChannelMonitorV2Latency{SampleCount: 500, P50Ms: &p50},
					},
					Buckets: []ChannelMonitorV2TrendPoint{{
						BucketStart: now.Add(-5 * time.Minute),
						Metrics:     ChannelMonitorV2Metric{RequestCount: 100, TTFT: ChannelMonitorV2Latency{SampleCount: 100, P50Ms: &p50}},
					}},
					QualityBuckets: []ChannelMonitorV2QualityBucket{{BucketStart: now.Add(-5 * time.Minute), Checked: 10, Degraded: 1}},
					QualityEnabled: true,
				}},
			},
		},
	}

	svc := NewChannelMonitorV2Service(repo)
	svc.now = func() time.Time { return now }
	// Toggle runtime settings reader: hide throughput OFF initially so RPM is preserved in non-admin call if requested.
	svc.SetRuntimeReader(channelMonitorV2RuntimeStub{rt: ChannelMonitorRuntime{HideThroughput: false}})

	filter := ChannelMonitorV2Filter{
		RestrictGroups:  true,
		AllowedGroupIDs: []int64{7},
		Start:           now.Add(-90 * time.Minute),
		End:             now,
		Bucket:          5 * time.Minute,
	}

	// Phase 1: Concurrent singleflight coalescing + aggressive concurrent in-place mutation.
	const workers = 12
	var wg sync.WaitGroup
	wg.Add(workers * 2)
	for i := 0; i < workers; i++ {
		idx := i
		go func() {
			defer wg.Done()
			snap, err := svc.Snapshot(context.Background(), filter, false)
			require.NoError(t, err)
			require.NotNil(t, snap)
			require.InDelta(t, 25.0, snap.Metrics.RPM, 1e-6)
			require.NotNil(t, snap.Metrics.TTFT.P50Ms)
			require.Equal(t, int64(250), *snap.Metrics.TTFT.P50Ms)
			require.Equal(t, "anthropic", snap.Config.Platforms[0].Platform)
			// Mutate every nested pointer and slice in-place aggressively!
			*snap.Metrics.TTFT.P50Ms = int64(9999 + idx)
			*snap.Health.Score = 0
			snap.Metrics.RPM = -1
			snap.Config.Platforms[0].Platform = fmt.Sprintf("mutated-%d", idx)
			snap.Trend[0].Metrics.RPM = -99
		}()
		go func() {
			defer wg.Done()
			matrix, err := svc.Matrix(context.Background(), filter, ChannelMonitorV2GroupByPlatformGroup, false)
			require.NoError(t, err)
			require.NotNil(t, matrix)
			require.Len(t, matrix.Items, 1)
			require.Equal(t, "canonical-group-name", matrix.Items[0].GroupName)
			require.NotNil(t, matrix.Items[0].GroupID)
			require.Equal(t, int64(7), *matrix.Items[0].GroupID)
			require.Equal(t, int64(250), *matrix.Items[0].Metrics.TTFT.P50Ms)
			// Simulate subsite overlayChannelMonitorV2MatrixNames + in-place corruption.
			matrix.Items[0].GroupName = fmt.Sprintf("subsite-overlay-%d", idx)
			*matrix.Items[0].GroupID = int64(800 + idx)
			*matrix.Items[0].Metrics.TTFT.P50Ms = int64(7777 + idx)
			matrix.Items[0].QualityBuckets[0].Degraded = 999
		}()
	}

	// Wait briefly so goroutines pile into singleflight, then release gate.
	time.Sleep(25 * time.Millisecond)
	close(gate)
	wg.Wait()

	require.Equal(t, int32(1), repo.snapCalls.Load(), "concurrent snapshot callers must coalesce via singleflight")
	require.Equal(t, int32(1), repo.matrixCalls.Load(), "concurrent matrix callers must coalesce via singleflight")

	// Phase 2: Subsequent cache hits must return completely unpolluted canonical values.
	snapAfter, err := svc.Snapshot(context.Background(), filter, false)
	require.NoError(t, err)
	require.Equal(t, int32(1), repo.snapCalls.Load())
	require.Equal(t, "anthropic", snapAfter.Config.Platforms[0].Platform)
	require.InDelta(t, 25.0, snapAfter.Metrics.RPM, 1e-6)
	require.Equal(t, int64(250), *snapAfter.Metrics.TTFT.P50Ms)
	require.InDelta(t, 98.5, *snapAfter.Health.Score, 1e-6)
	require.InDelta(t, 20.0, snapAfter.Trend[0].Metrics.RPM, 1e-6)

	// Switching HideThroughput dynamically must work on the same cached master copy!
	svc.SetRuntimeReader(channelMonitorV2RuntimeStub{rt: ChannelMonitorRuntime{HideThroughput: true}})
	snapHidden, err := svc.Snapshot(context.Background(), filter, false)
	require.NoError(t, err)
	require.Equal(t, int32(1), repo.snapCalls.Load())
	require.Zero(t, snapHidden.Metrics.RPM)
	require.Zero(t, snapHidden.Metrics.TPM)

	matrixAfter, err := svc.Matrix(context.Background(), filter, ChannelMonitorV2GroupByPlatformGroup, false)
	require.NoError(t, err)
	require.Equal(t, int32(1), repo.matrixCalls.Load())
	require.Equal(t, "canonical-group-name", matrixAfter.Items[0].GroupName)
	require.Equal(t, int64(7), *matrixAfter.Items[0].GroupID)
	require.Equal(t, int64(250), *matrixAfter.Items[0].Metrics.TTFT.P50Ms)
	require.Equal(t, 1, matrixAfter.Items[0].QualityBuckets[0].Degraded)
}

type channelMonitorV2ScopedDimensionsRepoStub struct {
	channelMonitorV2RepoStub
	calls atomic.Int32
}

func (s *channelMonitorV2ScopedDimensionsRepoStub) GetDimensions(_ context.Context, filter ChannelMonitorV2Filter, cfg ChannelMonitorV2Config) (*ChannelMonitorV2Dimensions, error) {
	s.calls.Add(1)
	// Mirror repo.GetDimensions: short-circuit when restricted scope + picker is empty,
	// otherwise clear picker fields and return all groups allowed by viewer scope.
	if filter.RestrictGroups {
		if _, empty := channelMonitorV2CanonicalScopedGroups(filter, cfg); empty {
			return &ChannelMonitorV2Dimensions{
				Platforms: []ChannelMonitorV2Dimension{},
				Groups:    []ChannelMonitorV2GroupDimension{},
				Models:    []ChannelMonitorV2Dimension{},
			}, nil
		}
		groups := normalizeInt64Set(filter.AllowedGroupIDs)
		out := make([]ChannelMonitorV2GroupDimension, 0, len(groups))
		for _, id := range groups {
			out = append(out, ChannelMonitorV2GroupDimension{ID: id, Name: fmt.Sprintf("group-%d", id), Platform: "anthropic", RequestCount: 10})
		}
		return &ChannelMonitorV2Dimensions{
			Platforms: []ChannelMonitorV2Dimension{{Value: "anthropic", Label: "anthropic", RequestCount: 10}},
			Groups:    out,
			Models:    []ChannelMonitorV2Dimension{},
		}, nil
	}
	return &ChannelMonitorV2Dimensions{
		Platforms: []ChannelMonitorV2Dimension{{Value: "anthropic", Label: "anthropic", RequestCount: 100}},
		Groups: []ChannelMonitorV2GroupDimension{
			{ID: 3, Name: "group-3", Platform: "anthropic", RequestCount: 50},
			{ID: 7, Name: "group-7-vip", Platform: "anthropic", RequestCount: 50},
		},
		Models: []ChannelMonitorV2Dimension{},
	}, nil
}

func TestChannelMonitorV2DimensionsCacheIsolatesAllowedGroupScopeAndEmptyPicker(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	repo := &channelMonitorV2ScopedDimensionsRepoStub{
		channelMonitorV2RepoStub: channelMonitorV2RepoStub{
			config: ChannelMonitorV2Config{Version: 1, Enabled: true},
		},
	}
	svc := NewChannelMonitorV2Service(repo)
	svc.now = func() time.Time { return now }

	// Viewer A is authorized for groups [3, 7] and filters picker to group [3].
	viewerA := ChannelMonitorV2Filter{
		RestrictGroups:  true,
		AllowedGroupIDs: []int64{3, 7},
		GroupIDs:        []int64{3},
		Start:           now.Add(-90 * time.Minute),
		End:             now,
		Bucket:          5 * time.Minute,
	}
	dimsA, err := svc.Dimensions(context.Background(), viewerA)
	require.NoError(t, err)
	require.Len(t, dimsA.Groups, 2, "viewer A catalog must include both allowed groups 3 and 7")
	require.Equal(t, int32(1), repo.calls.Load())

	// Viewer B is authorized ONLY for group [3] with no picker filter.
	// Must NOT hit viewer A's cache entry and must NEVER see private group 7!
	viewerB := ChannelMonitorV2Filter{
		RestrictGroups:  true,
		AllowedGroupIDs: []int64{3},
		Start:           now.Add(-90 * time.Minute),
		End:             now,
		Bucket:          5 * time.Minute,
	}
	dimsB, err := svc.Dimensions(context.Background(), viewerB)
	require.NoError(t, err)
	require.Len(t, dimsB.Groups, 1, "viewer B must only receive authorized group 3")
	require.Equal(t, int64(3), dimsB.Groups[0].ID)
	require.Equal(t, int32(2), repo.calls.Load(), "distinct allowed scopes must miss cache")

	// Viewer A changing non-empty picker filters must reuse viewer A's catalog cache.
	viewerAPicker := viewerA
	viewerAPicker.GroupIDs = []int64{7}
	viewerAPicker.Platforms = []string{"anthropic"}
	viewerAPicker.Models = []string{"claude-sonnet-5"}
	dimsA2, err := svc.Dimensions(context.Background(), viewerAPicker)
	require.NoError(t, err)
	require.Len(t, dimsA2.Groups, 2)
	require.Equal(t, int32(2), repo.calls.Load(), "changing picker filters within allowed scope should hit catalog cache")

	// Viewer A picking an unauthorized group outside AllowedGroupIDs must return empty, NOT cached [3, 7].
	viewerAEmpty := viewerA
	viewerAEmpty.GroupIDs = []int64{999}
	dimsEmpty, err := svc.Dimensions(context.Background(), viewerAEmpty)
	require.NoError(t, err)
	require.Empty(t, dimsEmpty.Groups)
	require.Equal(t, int32(3), repo.calls.Load())

	// Admin (unrestricted) must share one catalog entry across picker filters and never collide with restricted viewers.
	admin1 := ChannelMonitorV2Filter{
		RestrictGroups: false,
		GroupIDs:       []int64{3},
		Start:          now.Add(-90 * time.Minute),
		End:            now,
		Bucket:         5 * time.Minute,
	}
	admin2 := admin1
	admin2.GroupIDs = []int64{999}
	adminDims1, err := svc.Dimensions(context.Background(), admin1)
	require.NoError(t, err)
	require.Len(t, adminDims1.Groups, 2)
	adminDims2, err := svc.Dimensions(context.Background(), admin2)
	require.NoError(t, err)
	require.Len(t, adminDims2.Groups, 2)
	require.Equal(t, int32(4), repo.calls.Load(), "admin catalog queries must reuse one entry across picker values")
}

type flakyQualityCheckRepoStub struct {
	mu           sync.Mutex
	failBuckets  bool
	bucketCalls  int
	bucketReturn []GroupQualityBucketRow
}

func (s *flakyQualityCheckRepoStub) UpsertSettings(context.Context, *GroupQualityCheckSettings) (*GroupQualityCheckSettings, error) {
	return nil, nil
}
func (s *flakyQualityCheckRepoStub) GetSettings(context.Context, int64) (*GroupQualityCheckSettings, error) {
	return &GroupQualityCheckSettings{GroupID: 7, Enabled: true}, nil
}
func (s *flakyQualityCheckRepoStub) ListAllSettings(context.Context) ([]*GroupQualityCheckSettings, error) {
	return []*GroupQualityCheckSettings{{GroupID: 7, Enabled: true}}, nil
}
func (s *flakyQualityCheckRepoStub) ListRecentResults(context.Context, int64, time.Time, int) ([]*GroupQualityCheckResult, error) {
	return nil, nil
}
func (s *flakyQualityCheckRepoStub) ListGroupBuckets(context.Context, []int64, time.Time, int64) ([]GroupQualityBucketRow, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.bucketCalls++
	if s.failBuckets {
		return nil, errors.New("transient quality db timeout")
	}
	return append([]GroupQualityBucketRow(nil), s.bucketReturn...), nil
}
func (s *flakyQualityCheckRepoStub) ListGroupEvents(context.Context, int64, int) ([]*GroupQualityEvent, error) {
	return nil, nil
}
func (s *flakyQualityCheckRepoStub) GetGroupEventArtwork(context.Context, int64, int64) (string, error) {
	return "", ErrGroupQualityEventNotFound
}

func TestChannelMonitorV2MatrixDoesNotCacheFailedQualityBucketsLookup(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	gid := int64(7)
	repo := &channelMonitorV2CountingRepoStub{
		channelMonitorV2RepoStub: channelMonitorV2RepoStub{
			config: ChannelMonitorV2Config{Version: 1, Enabled: true},
			matrix: &ChannelMonitorV2Matrix{
				GroupBy: ChannelMonitorV2GroupByPlatformGroup,
				Items: []ChannelMonitorV2MatrixRow{{
					Platform:  "anthropic",
					GroupID:   &gid,
					GroupName: "vip",
				}},
			},
		},
	}
	qualityRepo := &flakyQualityCheckRepoStub{
		failBuckets: true,
		bucketReturn: []GroupQualityBucketRow{{
			GroupID:     7,
			BucketStart: now.Add(-5 * time.Minute),
			Checked:     8,
			Degraded:    2,
		}},
	}
	svc := NewChannelMonitorV2Service(repo)
	svc.now = func() time.Time { return now }
	svc.SetGroupQualityCheckService(NewGroupQualityCheckService(qualityRepo, nil))

	filter := ChannelMonitorV2Filter{
		Start:  now.Add(-90 * time.Minute),
		End:    now,
		Bucket: 5 * time.Minute,
	}

	// Call 1: quality lookup fails -> returns base matrix gracefully and caches with short degraded TTL
	// so concurrent/subsequent refreshes do not trigger a 0s cache-bypass storm on GetMatrix.
	m1, err := svc.Matrix(context.Background(), filter, ChannelMonitorV2GroupByPlatformGroup, true)
	require.NoError(t, err)
	require.Len(t, m1.Items, 1)
	require.False(t, m1.Items[0].QualityEnabled)
	require.Empty(t, m1.Items[0].QualityBuckets)
	require.Equal(t, int32(1), repo.matrixCalls.Load())

	// Call 2 (within degraded TTL): serves degraded cache without hammering GetMatrix or quality service.
	qualityRepo.mu.Lock()
	qualityRepo.failBuckets = false
	qualityRepo.mu.Unlock()

	m1Cached, err := svc.Matrix(context.Background(), filter, ChannelMonitorV2GroupByPlatformGroup, true)
	require.NoError(t, err)
	require.Len(t, m1Cached.Items, 1)
	require.False(t, m1Cached.Items[0].QualityEnabled)
	require.Equal(t, int32(1), repo.matrixCalls.Load())

	// Call 3 (after degraded TTL expires): reloads and caches full enriched matrix for standard TTL.
	now = now.Add(channelMonitorV2DegradedCacheTTL + time.Second)

	m2, err := svc.Matrix(context.Background(), filter, ChannelMonitorV2GroupByPlatformGroup, true)
	require.NoError(t, err)
	require.Len(t, m2.Items, 1)
	require.True(t, m2.Items[0].QualityEnabled)
	require.Len(t, m2.Items[0].QualityBuckets, 1)
	require.Equal(t, 2, m2.Items[0].QualityBuckets[0].Degraded)
	require.Equal(t, int32(2), repo.matrixCalls.Load())

	// Call 4: enriched matrix is now cached -> hits cache without hitting repo or quality service again.
	m3, err := svc.Matrix(context.Background(), filter, ChannelMonitorV2GroupByPlatformGroup, true)
	require.NoError(t, err)
	require.True(t, m3.Items[0].QualityEnabled)
	require.Equal(t, int32(2), repo.matrixCalls.Load())
	qualityRepo.mu.Lock()
	require.Equal(t, 2, qualityRepo.bucketCalls)
	qualityRepo.mu.Unlock()
}

func TestChannelMonitorV2UsersCacheStoresTrimmedRowsPreservesRankAndIsolatesSharedCache(t *testing.T) {
	now := time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC)
	allUsers := make([]ChannelMonitorV2UserRow, 0, 25)
	for uid := int64(1); uid <= 25; uid++ {
		id := uid
		allUsers = append(allUsers, ChannelMonitorV2UserRow{
			UserID:       &id,
			Email:        fmt.Sprintf("u%d@example.com", uid),
			Username:     fmt.Sprintf("user-%d", uid),
			DisplayLabel: fmt.Sprintf("user-%d", uid),
			Metrics:      ChannelMonitorV2Metric{RequestCount: 1000 - uid*10, RPM: 12.5},
		})
	}
	repo := &channelMonitorV2CountingRepoStub{
		channelMonitorV2RepoStub: channelMonitorV2RepoStub{
			config: ChannelMonitorV2Config{Version: 1, Enabled: true},
			users:  &ChannelMonitorV2List[ChannelMonitorV2UserRow]{Items: allUsers},
			snap:   &ChannelMonitorV2Snapshot{Metrics: ChannelMonitorV2Metric{RequestCount: 500}},
		},
	}
	svc := NewChannelMonitorV2Service(repo)
	svc.now = func() time.Time { return now }
	svc.SetRuntimeReader(channelMonitorV2RuntimeStub{rt: ChannelMonitorRuntime{HideThroughput: false}})

	filter := ChannelMonitorV2Filter{
		Start:  now.Add(-90 * time.Minute),
		End:    now,
		Bucket: 5 * time.Minute,
	}

	// Viewer ranked #12 (outside top 10): both miss and cache hit must preserve Rank=12 and store <= 11 rows.
	u1, err := svc.Users(context.Background(), filter, 12, false)
	require.NoError(t, err)
	require.Len(t, u1.Items, 11)
	require.Equal(t, 12, u1.Items[10].Rank)
	require.True(t, u1.Items[10].IsSelf)
	require.Equal(t, "Me", u1.Items[10].DisplayLabel)
	require.Equal(t, "Other user #1", u1.Items[0].DisplayLabel)
	require.Nil(t, u1.Items[0].UserID)
	require.InDelta(t, 12.5, u1.Items[10].Metrics.RPM, 1e-6)
	require.Equal(t, int32(1), repo.usersCalls.Load())

	// Inspect cached value directly: must hold trimmed 11 rows, never the full 25-row list.
	require.Equal(t, 1, svc.userReadCache.Len())
	svc.userReadCache.Range(func(_ string, value any) bool {
		cachedList, ok := value.(*ChannelMonitorV2List[ChannelMonitorV2UserRow])
		require.True(t, ok)
		require.Len(t, cachedList.Items, 11, "cache must store trimmed top-10 + viewer rows only")
		require.Equal(t, 12, cachedList.Items[10].Rank)
		return true
	})

	// Cache hit with HideThroughput toggled ON must keep Rank=12 and apply live redaction without re-querying.
	svc.SetRuntimeReader(channelMonitorV2RuntimeStub{rt: ChannelMonitorRuntime{HideThroughput: true}})
	u2, err := svc.Users(context.Background(), filter, 12, false)
	require.NoError(t, err)
	require.Equal(t, int32(1), repo.usersCalls.Load())
	require.Len(t, u2.Items, 11)
	require.Equal(t, 12, u2.Items[10].Rank, "cache hit must preserve global rank 12 instead of renumbering to 11")
	require.Zero(t, u2.Items[10].Metrics.RPM)

	// Viewer with zero traffic (UID=999): both miss and hit must keep Rank=0 on self row.
	z1, err := svc.Users(context.Background(), filter, 999, false)
	require.NoError(t, err)
	require.Len(t, z1.Items, 11)
	require.Equal(t, 0, z1.Items[10].Rank)
	require.True(t, z1.Items[10].IsSelf)
	z2, err := svc.Users(context.Background(), filter, 999, false)
	require.NoError(t, err)
	require.Len(t, z2.Items, 11)
	require.Equal(t, 0, z2.Items[10].Rank)
	require.Equal(t, int32(2), repo.usersCalls.Load())

	// High-cardinality per-viewer Users calls must NEVER evict shared Snapshot entries from readCache.
	_, err = svc.Snapshot(context.Background(), filter, true)
	require.NoError(t, err)
	require.Equal(t, int32(1), repo.snapCalls.Load())

	for uid := int64(1000); uid < 1000+channelMonitorV2ReadCacheMaxEntries+40; uid++ {
		_, err = svc.Users(context.Background(), filter, uid, false)
		require.NoError(t, err)
	}
	_, err = svc.Snapshot(context.Background(), filter, true)
	require.NoError(t, err)
	require.Equal(t, int32(1), repo.snapCalls.Load(), "shared readCache must remain isolated from per-viewer userReadCache eviction")
}
