package service

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type compositeRouteCountingRepo struct {
	routes []CompositeModelRoute
	calls  atomic.Int64
	wait   <-chan struct{}
}

func (r *compositeRouteCountingRepo) ListByGroup(_ context.Context, groupID int64, includeDisabled bool) ([]CompositeModelRoute, error) {
	r.calls.Add(1)
	if r.wait != nil {
		<-r.wait
	}
	out := make([]CompositeModelRoute, 0, len(r.routes))
	for _, route := range r.routes {
		if route.GroupID == groupID && (includeDisabled || route.Enabled) {
			out = append(out, route)
		}
	}
	return out, nil
}
func (*compositeRouteCountingRepo) Create(context.Context, *CompositeModelRoute) error { return nil }
func (*compositeRouteCountingRepo) Update(context.Context, *CompositeModelRoute) error { return nil }
func (*compositeRouteCountingRepo) Delete(context.Context, int64) error                { return nil }
func (*compositeRouteCountingRepo) DeleteByGroup(context.Context, int64) error         { return nil }

func TestCompositeRouteResolverSnapshotOnlyColdPathDoesNotQueryDB(t *testing.T) {
	release := make(chan struct{})
	repo := &compositeRouteCountingRepo{wait: release, routes: []CompositeModelRoute{{GroupID: 9, PublicModel: "custom", MatchType: CompositeRouteMatchExact, TargetPlatform: PlatformOpenAI, Enabled: true}}}
	resolver := NewCompositeRouteResolver(repo)
	ctx := withSchedulerSnapshotOnly(context.Background())
	done := make(chan struct{})
	var decision CompositeRouteDecision
	var err error
	go func() {
		decision, err = resolver.Resolve(ctx, 9, "custom", CompositeRouteEndpointAny)
		close(done)
	}()
	select {
	case <-done:
		// The resolver must return before the background DB refresh completes.
	case <-time.After(200 * time.Millisecond):
		t.Fatal("snapshot-only composite route lookup blocked on database")
	}
	require.ErrorIs(t, err, errCompositeRouteCacheNotReady)
	// A cold snapshot must not synchronously scan composite_model_routes or
	// silently ignore an explicit route.
	require.False(t, decision.Matched)
	close(release)
}

func TestCompositeRouteResolverCachesExplicitRoutes(t *testing.T) {
	repo := &compositeRouteCountingRepo{routes: []CompositeModelRoute{{GroupID: 9, PublicModel: "custom", MatchType: CompositeRouteMatchExact, TargetPlatform: PlatformOpenAI, Enabled: true}}}
	resolver := NewCompositeRouteResolver(repo)
	first, err := resolver.Resolve(context.Background(), 9, "custom", CompositeRouteEndpointAny)
	require.NoError(t, err)
	second, err := resolver.Resolve(context.Background(), 9, "custom", CompositeRouteEndpointAny)
	require.NoError(t, err)
	require.True(t, first.Matched)
	require.True(t, second.Matched)
	require.Equal(t, int64(1), repo.calls.Load())
	resolver.InvalidateGroup(9)
	_, err = resolver.Resolve(context.Background(), 9, "custom", CompositeRouteEndpointAny)
	require.NoError(t, err)
	require.Equal(t, int64(2), repo.calls.Load())
}

type compositeRouteRepoStub struct {
	routes []CompositeModelRoute
}

func (s compositeRouteRepoStub) ListByGroup(ctx context.Context, groupID int64, includeDisabled bool) ([]CompositeModelRoute, error) {
	routes := make([]CompositeModelRoute, 0, len(s.routes))
	for _, route := range s.routes {
		if route.GroupID != groupID {
			continue
		}
		if !includeDisabled && !route.Enabled {
			continue
		}
		routes = append(routes, route)
	}
	return routes, nil
}

func (s compositeRouteRepoStub) Create(ctx context.Context, route *CompositeModelRoute) error {
	return nil
}

func (s compositeRouteRepoStub) Update(ctx context.Context, route *CompositeModelRoute) error {
	return nil
}

func (s compositeRouteRepoStub) Delete(ctx context.Context, id int64) error {
	return nil
}

func (s compositeRouteRepoStub) DeleteByGroup(ctx context.Context, groupID int64) error {
	return nil
}

func TestCompositeRouteResolverExplicitExactRouteRewritesModel(t *testing.T) {
	resolver := NewCompositeRouteResolver(compositeRouteRepoStub{
		routes: []CompositeModelRoute{
			{
				ID:             10,
				GroupID:        7,
				PublicModel:    "openrouter/gpt-5",
				MatchType:      CompositeRouteMatchExact,
				TargetPlatform: PlatformOpenAI,
				UpstreamModel:  "gpt-5",
				Endpoint:       CompositeRouteEndpointAny,
				Priority:       100,
				Enabled:        true,
			},
		},
	})

	decision, err := resolver.Resolve(context.Background(), 7, "openrouter/gpt-5", CompositeRouteEndpointChatCompletions)

	require.NoError(t, err)
	require.True(t, decision.Matched)
	require.Equal(t, CompositeRouteSourceExplicit, decision.Source)
	require.Equal(t, PlatformOpenAI, decision.TargetPlatform)
	require.Equal(t, "gpt-5", decision.UpstreamModel)
	require.NotNil(t, decision.Route)
	require.Equal(t, int64(10), decision.Route.ID)
}

// Scenario: 唯一平台的精确别名可路由
func TestCompositeRouteResolverUsesAccountModelOwnershipForUnprefixedAlias(t *testing.T) {
	resolver := NewCompositeRouteResolver(nil)
	resolver.SetModelOwnershipResolver(func(_ context.Context, groupID int64, model string) (CompositeModelOwnership, error) {
		require.Equal(t, int64(7), groupID)
		require.Equal(t, "reasoning-alias", model)
		return CompositeModelOwnership{TargetPlatform: PlatformDeepseek, Matched: true}, nil
	})

	decision, err := resolver.Resolve(context.Background(), 7, "reasoning-alias", CompositeRouteEndpointChatCompletions)

	require.NoError(t, err)
	require.True(t, decision.Matched)
	require.Equal(t, CompositeRouteSourceAccount, decision.Source)
	require.Equal(t, PlatformDeepseek, decision.TargetPlatform)
	require.Equal(t, "reasoning-alias", decision.UpstreamModel)
}

func TestCompositeRouteResolverAccountOwnershipOverridesBuiltInDetector(t *testing.T) {
	resolver := NewCompositeRouteResolver(nil)
	resolver.SetModelOwnershipResolver(func(context.Context, int64, string) (CompositeModelOwnership, error) {
		return CompositeModelOwnership{TargetPlatform: PlatformDeepseek, Matched: true}, nil
	})

	decision, err := resolver.Resolve(context.Background(), 7, "gpt-5", CompositeRouteEndpointResponses)

	require.NoError(t, err)
	require.True(t, decision.Matched)
	require.Equal(t, CompositeRouteSourceAccount, decision.Source)
	require.Equal(t, PlatformDeepseek, decision.TargetPlatform)
}

// Scenario: 显式路由保持最高优先级
func TestCompositeRouteResolverExplicitRouteBeatsAccountOwnership(t *testing.T) {
	resolver := NewCompositeRouteResolver(compositeRouteRepoStub{
		routes: []CompositeModelRoute{{
			ID:             10,
			GroupID:        7,
			PublicModel:    "reasoning-alias",
			MatchType:      CompositeRouteMatchExact,
			TargetPlatform: PlatformOpenAI,
			UpstreamModel:  "gpt-5",
			Endpoint:       CompositeRouteEndpointAny,
			Enabled:        true,
		}},
	})
	resolver.SetModelOwnershipResolver(func(context.Context, int64, string) (CompositeModelOwnership, error) {
		return CompositeModelOwnership{TargetPlatform: PlatformDeepseek, Matched: true}, nil
	})

	decision, err := resolver.Resolve(context.Background(), 7, "reasoning-alias", CompositeRouteEndpointChatCompletions)

	require.NoError(t, err)
	require.True(t, decision.Matched)
	require.Equal(t, CompositeRouteSourceExplicit, decision.Source)
	require.Equal(t, PlatformOpenAI, decision.TargetPlatform)
	require.Equal(t, "gpt-5", decision.UpstreamModel)
}

// Scenario: 跨平台同名别名不被猜测
func TestCompositeRouteResolverDoesNotGuessAmbiguousAccountOwnership(t *testing.T) {
	resolver := NewCompositeRouteResolver(nil)
	resolver.SetModelOwnershipResolver(func(context.Context, int64, string) (CompositeModelOwnership, error) {
		return CompositeModelOwnership{Ambiguous: true}, nil
	})

	decision, err := resolver.Resolve(context.Background(), 7, "shared-alias", CompositeRouteEndpointChatCompletions)

	require.NoError(t, err)
	require.False(t, decision.Matched)
	require.Empty(t, decision.TargetPlatform)
	require.Equal(t, "model is exposed by multiple provider platforms", decision.Reason)
}

func TestCompositeRouteResolverOwnershipLookupErrorFallsBackOnlyForDetectableModels(t *testing.T) {
	lookupErr := errors.New("account catalog unavailable")
	resolver := NewCompositeRouteResolver(nil)
	resolver.SetModelOwnershipResolver(func(context.Context, int64, string) (CompositeModelOwnership, error) {
		return CompositeModelOwnership{}, lookupErr
	})

	detected, err := resolver.Resolve(context.Background(), 7, "gpt-5", CompositeRouteEndpointResponses)
	require.NoError(t, err)
	require.True(t, detected.Matched)
	require.Equal(t, CompositeRouteSourceDetector, detected.Source)
	require.Equal(t, PlatformOpenAI, detected.TargetPlatform)

	unknown, err := resolver.Resolve(context.Background(), 7, "company-model", CompositeRouteEndpointResponses)
	require.ErrorIs(t, err, lookupErr)
	require.False(t, unknown.Matched)
}

func TestCompositeRouteResolverPrefersEndpointSpecificLongestPrefix(t *testing.T) {
	resolver := NewCompositeRouteResolver(compositeRouteRepoStub{
		routes: []CompositeModelRoute{
			{
				ID:             1,
				GroupID:        7,
				PublicModel:    "router/",
				MatchType:      CompositeRouteMatchPrefix,
				TargetPlatform: PlatformAnthropic,
				Endpoint:       CompositeRouteEndpointAny,
				Priority:       10,
				Enabled:        true,
			},
			{
				ID:             2,
				GroupID:        7,
				PublicModel:    "router/gpt-",
				MatchType:      CompositeRouteMatchPrefix,
				TargetPlatform: PlatformOpenAI,
				UpstreamModel:  "gpt-family",
				Endpoint:       CompositeRouteEndpointResponses,
				Priority:       100,
				Enabled:        true,
			},
		},
	})

	decision, err := resolver.Resolve(context.Background(), 7, "router/gpt-5", CompositeRouteEndpointResponses)

	require.NoError(t, err)
	require.True(t, decision.Matched)
	require.Equal(t, CompositeRouteSourceExplicit, decision.Source)
	require.Equal(t, PlatformOpenAI, decision.TargetPlatform)
	require.Equal(t, "gpt-family", decision.UpstreamModel)
	require.NotNil(t, decision.Route)
	require.Equal(t, int64(2), decision.Route.ID)
}

// TestCompositeRouteResolverPrefixEmptyUpstreamPassesThroughRequestedModel 验证：
// 前缀匹配路由留空 upstream_model 时，转发的是具体请求模型（各自原样），而不是
// 塌缩成 public_model。这是「留空 = 透传原始模型」语义的核心场景。
func TestCompositeRouteResolverPrefixEmptyUpstreamPassesThroughRequestedModel(t *testing.T) {
	resolver := NewCompositeRouteResolver(compositeRouteRepoStub{
		routes: []CompositeModelRoute{
			{
				ID:             1,
				GroupID:        7,
				PublicModel:    "deepseek-v4",
				MatchType:      CompositeRouteMatchPrefix,
				TargetPlatform: PlatformOpenAI,
				UpstreamModel:  "", // 留空 = 透传
				Endpoint:       CompositeRouteEndpointAny,
				Priority:       100,
				Enabled:        true,
			},
		},
	})

	for _, model := range []string{"deepseek-v4-flash", "deepseek-v4-pro", "deepseek-v4"} {
		decision, err := resolver.Resolve(context.Background(), 7, model, CompositeRouteEndpointChatCompletions)
		require.NoError(t, err)
		require.True(t, decision.Matched, "model %q should match prefix route", model)
		require.Equal(t, CompositeRouteSourceExplicit, decision.Source)
		require.Equal(t, PlatformOpenAI, decision.TargetPlatform)
		require.Equal(t, model, decision.UpstreamModel, "model %q should pass through verbatim", model)
	}
}

// TestCompositeRouteResolverPrefixExplicitUpstreamStillFixed 验证：前缀匹配路由显式
// 填写 upstream_model 时，所有命中请求仍转发同一个固定上游模型（行为不变）。
func TestCompositeRouteResolverPrefixExplicitUpstreamStillFixed(t *testing.T) {
	resolver := NewCompositeRouteResolver(compositeRouteRepoStub{
		routes: []CompositeModelRoute{
			{
				ID:             1,
				GroupID:        7,
				PublicModel:    "deepseek-v4",
				MatchType:      CompositeRouteMatchPrefix,
				TargetPlatform: PlatformOpenAI,
				UpstreamModel:  "deepseek-chat",
				Endpoint:       CompositeRouteEndpointAny,
				Priority:       100,
				Enabled:        true,
			},
		},
	})

	for _, model := range []string{"deepseek-v4-flash", "deepseek-v4-pro"} {
		decision, err := resolver.Resolve(context.Background(), 7, model, CompositeRouteEndpointChatCompletions)
		require.NoError(t, err)
		require.True(t, decision.Matched)
		require.Equal(t, "deepseek-chat", decision.UpstreamModel)
	}
}

func TestCompositeRouteResolverIgnoresDisabledRoutesAndFallsBackToDetector(t *testing.T) {
	resolver := NewCompositeRouteResolver(compositeRouteRepoStub{
		routes: []CompositeModelRoute{
			{
				ID:             1,
				GroupID:        7,
				PublicModel:    "gpt-5",
				MatchType:      CompositeRouteMatchExact,
				TargetPlatform: PlatformAnthropic,
				UpstreamModel:  "claude-sonnet-4-6",
				Endpoint:       CompositeRouteEndpointAny,
				Priority:       100,
				Enabled:        false,
			},
		},
	})

	decision, err := resolver.Resolve(context.Background(), 7, "gpt-5", CompositeRouteEndpointAny)

	require.NoError(t, err)
	require.True(t, decision.Matched)
	require.Equal(t, CompositeRouteSourceDetector, decision.Source)
	require.Equal(t, PlatformOpenAI, decision.TargetPlatform)
	require.Equal(t, "gpt-5", decision.UpstreamModel)
	require.Nil(t, decision.Route)
}

func TestCompositeRouteResolverDetectsKimiCodeBareModels(t *testing.T) {
	resolver := NewCompositeRouteResolver(nil)

	for _, model := range []string{"k3", "k3-256k", "kimi-code/k3"} {
		t.Run(model, func(t *testing.T) {
			decision, err := resolver.Resolve(context.Background(), 7, model, CompositeRouteEndpointMessages)

			require.NoError(t, err)
			require.True(t, decision.Matched)
			require.Equal(t, CompositeRouteSourceDetector, decision.Source)
			require.Equal(t, PlatformKimi, decision.TargetPlatform)
			require.Equal(t, model, decision.UpstreamModel)
		})
	}
}

func TestCompositeRouteResolverExplicitRoutesCoverBucketTwoProviders(t *testing.T) {
	resolver := NewCompositeRouteResolver(compositeRouteRepoStub{
		routes: []CompositeModelRoute{
			{
				ID:             1,
				GroupID:        7,
				PublicModel:    "all/gpt-5",
				MatchType:      CompositeRouteMatchExact,
				TargetPlatform: PlatformOpenAI,
				UpstreamModel:  "gpt-5",
				Endpoint:       CompositeRouteEndpointResponses,
				Priority:       100,
				Enabled:        true,
			},
			{
				ID:             2,
				GroupID:        7,
				PublicModel:    "all/claude-sonnet",
				MatchType:      CompositeRouteMatchExact,
				TargetPlatform: PlatformAnthropic,
				UpstreamModel:  "claude-sonnet-4-6",
				Endpoint:       CompositeRouteEndpointMessages,
				Priority:       100,
				Enabled:        true,
			},
			{
				ID:             3,
				GroupID:        7,
				PublicModel:    "all/gemini-pro",
				MatchType:      CompositeRouteMatchExact,
				TargetPlatform: PlatformGemini,
				UpstreamModel:  "gemini-2.5-pro",
				Endpoint:       CompositeRouteEndpointGemini,
				Priority:       100,
				Enabled:        true,
			},
			{
				ID:             4,
				GroupID:        7,
				PublicModel:    "all/grok",
				MatchType:      CompositeRouteMatchExact,
				TargetPlatform: PlatformGrok,
				UpstreamModel:  "grok-4.3",
				Endpoint:       CompositeRouteEndpointResponses,
				Priority:       100,
				Enabled:        true,
			},
		},
	})

	tests := []struct {
		model        string
		endpoint     string
		wantPlatform string
		wantUpstream string
	}{
		{"all/gpt-5", CompositeRouteEndpointResponses, PlatformOpenAI, "gpt-5"},
		{"all/claude-sonnet", CompositeRouteEndpointMessages, PlatformAnthropic, "claude-sonnet-4-6"},
		{"all/gemini-pro", CompositeRouteEndpointGemini, PlatformGemini, "gemini-2.5-pro"},
		{"all/grok", CompositeRouteEndpointResponses, PlatformGrok, "grok-4.3"},
	}

	for _, tt := range tests {
		t.Run(tt.model, func(t *testing.T) {
			decision, err := resolver.Resolve(context.Background(), 7, tt.model, tt.endpoint)

			require.NoError(t, err)
			require.True(t, decision.Matched)
			require.Equal(t, CompositeRouteSourceExplicit, decision.Source)
			require.Equal(t, tt.wantPlatform, decision.TargetPlatform)
			require.Equal(t, tt.wantUpstream, decision.UpstreamModel)
		})
	}
}

type compositeRouteErroringRepo struct {
	routesByGroup map[int64][]CompositeModelRoute
	errByGroup    map[int64]error
	onList        func(ctx context.Context, groupID int64) error
	calls         atomic.Int64
}

func (r *compositeRouteErroringRepo) ListByGroup(ctx context.Context, groupID int64, includeDisabled bool) ([]CompositeModelRoute, error) {
	r.calls.Add(1)
	if r.onList != nil {
		if err := r.onList(ctx, groupID); err != nil {
			return nil, err
		}
	}
	if err := r.errByGroup[groupID]; err != nil {
		return nil, err
	}
	routes := r.routesByGroup[groupID]
	out := make([]CompositeModelRoute, 0, len(routes))
	for _, route := range routes {
		if includeDisabled || route.Enabled {
			out = append(out, route)
		}
	}
	return out, nil
}
func (*compositeRouteErroringRepo) Create(context.Context, *CompositeModelRoute) error { return nil }
func (*compositeRouteErroringRepo) Update(context.Context, *CompositeModelRoute) error { return nil }
func (*compositeRouteErroringRepo) Delete(context.Context, int64) error                { return nil }
func (*compositeRouteErroringRepo) DeleteByGroup(context.Context, int64) error         { return nil }

type compositeWarmupGroupRepoStub struct {
	GroupRepository
	groups []Group
	err    error
}

func (s *compositeWarmupGroupRepoStub) ListActiveByPlatform(_ context.Context, platform string) ([]Group, error) {
	if s.err != nil {
		return nil, s.err
	}
	var out []Group
	for _, g := range s.groups {
		if g.Platform == platform {
			out = append(out, g)
		}
	}
	return out, nil
}

func TestCompositeRouteResolverWarmActiveCompositeGroupsServesSnapshotOnlyWithout503(t *testing.T) {
	routeRepo := &compositeRouteErroringRepo{
		routesByGroup: map[int64][]CompositeModelRoute{
			57: {{
				ID:             1,
				GroupID:        57,
				PublicModel:    "h3-video",
				MatchType:      CompositeRouteMatchExact,
				TargetPlatform: PlatformMiniMax,
				UpstreamModel:  "h3-video",
				Endpoint:       CompositeRouteEndpointAny,
				Priority:       100,
				Enabled:        true,
			}},
		},
	}
	groupRepo := &compositeWarmupGroupRepoStub{
		groups: []Group{
			{ID: 57, Name: "MiniMax H3", Platform: PlatformComposite, Status: StatusActive},
			{ID: 58, Name: "Empty Composite", Platform: PlatformComposite, Status: StatusActive},
			{ID: 59, Name: "OpenAI Only", Platform: PlatformOpenAI, Status: StatusActive},
		},
	}

	resolver := NewCompositeRouteResolver(routeRepo)
	require.NoError(t, resolver.WarmActiveCompositeGroups(context.Background(), groupRepo))
	require.Equal(t, int64(2), routeRepo.calls.Load())

	snapshotCtx := withSchedulerSnapshotOnly(context.Background())

	decision, err := resolver.Resolve(snapshotCtx, 57, "h3-video", CompositeRouteEndpointAny)
	require.NoError(t, err)
	require.True(t, decision.Matched)
	require.Equal(t, CompositeRouteSourceExplicit, decision.Source)
	require.Equal(t, PlatformMiniMax, decision.TargetPlatform)
	require.Equal(t, "h3-video", decision.UpstreamModel)

	emptyDecision, err := resolver.Resolve(snapshotCtx, 58, "gpt-5", CompositeRouteEndpointResponses)
	require.NoError(t, err)
	require.True(t, emptyDecision.Matched)
	require.Equal(t, CompositeRouteSourceDetector, emptyDecision.Source)
	require.Equal(t, PlatformOpenAI, emptyDecision.TargetPlatform)

	require.Equal(t, int64(2), routeRepo.calls.Load(), "warm snapshot-only lookups must not hit DB")
}

func TestCompositeRouteResolverRefreshGroupReplacesProjectionWithoutColdWindow(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	routeRepo := &compositeRouteErroringRepo{
		routesByGroup: map[int64][]CompositeModelRoute{
			57: {{
				ID:             1,
				GroupID:        57,
				PublicModel:    "h3-video",
				MatchType:      CompositeRouteMatchExact,
				TargetPlatform: PlatformOpenAI,
				UpstreamModel:  "old-model",
				Endpoint:       CompositeRouteEndpointAny,
				Priority:       100,
				Enabled:        true,
			}},
		},
	}
	resolver := NewCompositeRouteResolver(routeRepo)
	require.NoError(t, resolver.RefreshGroup(context.Background(), 57))

	routeRepo.routesByGroup[57] = []CompositeModelRoute{{
		ID:             1,
		GroupID:        57,
		PublicModel:    "h3-video",
		MatchType:      CompositeRouteMatchExact,
		TargetPlatform: PlatformMiniMax,
		UpstreamModel:  "h3-video-v2",
		Endpoint:       CompositeRouteEndpointAny,
		Priority:       100,
		Enabled:        true,
	}}
	routeRepo.onList = func(ctx context.Context, _ int64) error {
		close(started)
		select {
		case <-release:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	done := make(chan error, 1)
	go func() {
		done <- resolver.RefreshGroup(context.Background(), 57)
	}()

	<-started
	// While DB reload is in flight, snapshot-only traffic must still hit the warm cache (no 503 gap).
	midDecision, midErr := resolver.Resolve(withSchedulerSnapshotOnly(context.Background()), 57, "h3-video", CompositeRouteEndpointAny)
	require.NoError(t, midErr)
	require.True(t, midDecision.Matched)
	require.Equal(t, "old-model", midDecision.UpstreamModel)

	close(release)
	require.NoError(t, <-done)

	decision, err := resolver.Resolve(withSchedulerSnapshotOnly(context.Background()), 57, "h3-video", CompositeRouteEndpointAny)
	require.NoError(t, err)
	require.True(t, decision.Matched)
	require.Equal(t, PlatformMiniMax, decision.TargetPlatform)
	require.Equal(t, "h3-video-v2", decision.UpstreamModel)
}

func TestCompositeRouteResolverRefreshGroupFailureClearsStaleProjection(t *testing.T) {
	routeRepo := &compositeRouteErroringRepo{
		routesByGroup: map[int64][]CompositeModelRoute{
			57: {{
				ID:             1,
				GroupID:        57,
				PublicModel:    "h3-video",
				MatchType:      CompositeRouteMatchExact,
				TargetPlatform: PlatformMiniMax,
				UpstreamModel:  "h3-video",
				Endpoint:       CompositeRouteEndpointAny,
				Priority:       100,
				Enabled:        true,
			}},
		},
		errByGroup: map[int64]error{},
	}
	resolver := NewCompositeRouteResolver(routeRepo)
	require.NoError(t, resolver.RefreshGroup(context.Background(), 57))

	routeRepo.errByGroup[57] = errors.New("db unavailable")
	err := resolver.RefreshGroup(context.Background(), 57)
	require.Error(t, err)

	// Fail closed: stale projection must not be served after a failed refresh.
	_, resolveErr := resolver.Resolve(withSchedulerSnapshotOnly(context.Background()), 57, "h3-video", CompositeRouteEndpointAny)
	require.ErrorIs(t, resolveErr, ErrCompositeRouteCacheNotReady)
}

func TestCompositeRouteResolverWarmGroupsRespectsParentDeadline(t *testing.T) {
	routeRepo := &compositeRouteErroringRepo{
		onList: func(ctx context.Context, _ int64) error {
			<-ctx.Done()
			return ctx.Err()
		},
	}
	resolver := NewCompositeRouteResolver(routeRepo)

	ctx, cancel := context.WithTimeout(context.Background(), 120*time.Millisecond)
	defer cancel()

	start := time.Now()
	err := resolver.WarmGroups(ctx, []int64{1, 2, 3, 4, 5, 6, 7, 8, 9, 10})
	elapsed := time.Since(start)

	require.ErrorIs(t, err, context.DeadlineExceeded)
	require.Less(t, elapsed, time.Second, "WarmGroups must honor parent startup deadline instead of running N x 5s")
	require.Equal(t, int64(1), routeRepo.calls.Load(), "must stop iterating once startup deadline expires")
}

func TestCompositeRouteResolverWarmGroupsContinuesAfterSingleGroupError(t *testing.T) {
	routeRepo := &compositeRouteErroringRepo{
		routesByGroup: map[int64][]CompositeModelRoute{
			57: {{
				ID:             1,
				GroupID:        57,
				PublicModel:    "h3-video",
				MatchType:      CompositeRouteMatchExact,
				TargetPlatform: PlatformMiniMax,
				UpstreamModel:  "h3-video",
				Endpoint:       CompositeRouteEndpointAny,
				Priority:       100,
				Enabled:        true,
			}},
		},
		errByGroup: map[int64]error{
			10: errors.New("temporary db error"),
		},
	}
	resolver := NewCompositeRouteResolver(routeRepo)
	err := resolver.WarmGroups(context.Background(), []int64{10, 57, 57, 0})
	require.Error(t, err)

	require.Equal(t, int64(2), routeRepo.calls.Load())
	decision, resolveErr := resolver.Resolve(withSchedulerSnapshotOnly(context.Background()), 57, "h3-video", CompositeRouteEndpointAny)
	require.NoError(t, resolveErr)
	require.True(t, decision.Matched)
	require.Equal(t, PlatformMiniMax, decision.TargetPlatform)
}

func TestCompositeRouteResolverStaleGenerationFailureDoesNotPoisonCurrentBackoff(t *testing.T) {
	resolver := NewCompositeRouteResolver(nil)
	gen1 := resolver.advanceGeneration(57)
	gen2 := resolver.advanceGeneration(57)
	require.Greater(t, gen2, gen1)

	resolver.recordRefreshFailure(57, gen1)
	require.True(t, resolver.refreshRetryAllowed(57, time.Now()), "stale generation failure must not trigger backoff for current generation")

	resolver.recordRefreshFailure(57, gen2)
	require.False(t, resolver.refreshRetryAllowed(57, time.Now()), "current generation failure must trigger backoff")

	gen3 := resolver.advanceGeneration(57)
	require.Greater(t, gen3, gen2)
	require.True(t, resolver.refreshRetryAllowed(57, time.Now()), "advancing generation must clear previous backoff")
}

func TestProvideCompositeRouteResolverWarmsActiveCompositeGroups(t *testing.T) {
	routeRepo := &compositeRouteErroringRepo{
		routesByGroup: map[int64][]CompositeModelRoute{
			57: {{
				ID:             1,
				GroupID:        57,
				PublicModel:    "h3-video",
				MatchType:      CompositeRouteMatchExact,
				TargetPlatform: PlatformMiniMax,
				UpstreamModel:  "h3-video",
				Endpoint:       CompositeRouteEndpointAny,
				Priority:       100,
				Enabled:        true,
			}},
		},
	}
	groupRepo := &compositeWarmupGroupRepoStub{
		groups: []Group{
			{ID: 57, Name: "MiniMax H3", Platform: PlatformComposite, Status: StatusActive},
		},
	}

	resolver := ProvideCompositeRouteResolver(routeRepo, groupRepo)
	decision, err := resolver.Resolve(withSchedulerSnapshotOnly(context.Background()), 57, "h3-video", CompositeRouteEndpointAny)
	require.NoError(t, err)
	require.True(t, decision.Matched)
	require.Equal(t, PlatformMiniMax, decision.TargetPlatform)
	require.Equal(t, "h3-video", decision.UpstreamModel)
}

func TestCompositeRouteResolverMatches1MLongContextSuffix(t *testing.T) {
	resolver := NewCompositeRouteResolver(compositeRouteRepoStub{
		routes: []CompositeModelRoute{
			{
				ID:             21,
				GroupID:        7,
				PublicModel:    "deepseek-flash",
				MatchType:      CompositeRouteMatchExact,
				TargetPlatform: PlatformDeepseek,
				UpstreamModel:  "deepseek-v4.1-flash",
				Endpoint:       CompositeRouteEndpointAny,
				Priority:       100,
				Enabled:        true,
			},
			{
				ID:             22,
				GroupID:        7,
				PublicModel:    "ds-pass",
				MatchType:      CompositeRouteMatchExact,
				TargetPlatform: PlatformDeepseek,
				UpstreamModel:  "",
				Endpoint:       CompositeRouteEndpointAny,
				Priority:       100,
				Enabled:        true,
			},
		},
	})
	resolver.SetModelOwnershipResolver(func(_ context.Context, _ int64, model string) (CompositeModelOwnership, error) {
		if model == "custom-ds-alias" {
			return CompositeModelOwnership{TargetPlatform: PlatformDeepseek, Matched: true}, nil
		}
		return CompositeModelOwnership{}, nil
	})

	// Explicit route for deepseek-flash matches deepseek-flash[1m] & [1M].
	for _, reqModel := range []string{"deepseek-flash[1m]", "deepseek-flash[1M]"} {
		decision, err := resolver.Resolve(context.Background(), 7, reqModel, CompositeRouteEndpointMessages)
		require.NoError(t, err)
		require.True(t, decision.Matched)
		require.Equal(t, CompositeRouteSourceExplicit, decision.Source)
		require.Equal(t, PlatformDeepseek, decision.TargetPlatform)
		require.Equal(t, "deepseek-v4.1-flash", decision.UpstreamModel)
		require.Equal(t, reqModel, decision.PublicModel)
	}

	// Explicit route without UpstreamModel preserves original model (no premature [1m] rewrite).
	passDecision, err := resolver.Resolve(context.Background(), 7, "ds-pass[1m]", CompositeRouteEndpointResponses)
	require.NoError(t, err)
	require.True(t, passDecision.Matched)
	require.Equal(t, CompositeRouteSourceExplicit, passDecision.Source)
	require.Equal(t, "ds-pass[1m]", passDecision.UpstreamModel)

	// Account ownership matches alias[1m] by falling back to normalized alias.
	ownerDecision, err := resolver.Resolve(context.Background(), 7, "custom-ds-alias[1m]", CompositeRouteEndpointMessages)
	require.NoError(t, err)
	require.True(t, ownerDecision.Matched)
	require.Equal(t, CompositeRouteSourceAccount, ownerDecision.Source)
	require.Equal(t, PlatformDeepseek, ownerDecision.TargetPlatform)
	require.Equal(t, "custom-ds-alias[1m]", ownerDecision.UpstreamModel)
}
