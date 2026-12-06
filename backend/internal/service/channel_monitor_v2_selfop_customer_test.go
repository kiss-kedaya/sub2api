package service

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type stubMonitorV2ConfigRepo struct {
	ChannelMonitorV2Repository
	cfg *ChannelMonitorV2Config
}

func (r *stubMonitorV2ConfigRepo) GetConfig(_ context.Context) (*ChannelMonitorV2Config, error) {
	if r.cfg == nil {
		return nil, nil
	}
	cp := cloneChannelMonitorV2Config(*r.cfg)
	return &cp, nil
}

func TestChannelMonitorV2CanonicalScopedGroups_UnionsSubsiteSelfOperatedGroups(t *testing.T) {
	sub72 := int64(72)
	cfg := ChannelMonitorV2Config{
		Enabled:  true,
		GroupIDs: []int64{10, 20},
	}

	// Main-site group 10 intersects with cfg.GroupIDs ([10,20]); self-operated group 901
	// is unioned AFTER that intersection so customer sees both [10, 901].
	filter := ChannelMonitorV2Filter{
		RestrictGroups:        true,
		SubsiteID:             &sub72,
		AllowedGroupIDs:       []int64{10, 30},
		ExtraAllowedGroupIDs:  []int64{901},
		ExtraAllowedPlatforms: []string{PlatformGrok},
	}
	scoped, empty := channelMonitorV2CanonicalScopedGroups(filter, cfg)
	require.False(t, empty)
	require.Equal(t, []int64{10, 901}, scoped)

	// Picker filter selecting only self-operated group 901 keeps [901].
	filterPicker := filter
	filterPicker.GroupIDs = []int64{901}
	scoped, empty = channelMonitorV2CanonicalScopedGroups(filterPicker, cfg)
	require.False(t, empty)
	require.Equal(t, []int64{901}, scoped)

	// Without SubsiteID, ExtraAllowedGroupIDs is ignored (fail-closed).
	noSubFilter := filter
	noSubFilter.SubsiteID = nil
	scoped, empty = channelMonitorV2CanonicalScopedGroups(noSubFilter, cfg)
	require.False(t, empty)
	require.Equal(t, []int64{10}, scoped)
}

func TestChannelMonitorV2ResolveConfigAndFilter_SubsiteSelfOperatedPlatformsAndDisabledMain(t *testing.T) {
	sub72 := int64(72)
	baseFilter := ChannelMonitorV2Filter{
		RestrictGroups:        true,
		SubsiteID:             &sub72,
		AllowedGroupIDs:       []int64{10},
		ExtraAllowedGroupIDs:  []int64{901},
		ExtraAllowedPlatforms: []string{PlatformGrok},
	}

	t.Run("preserves main-site platform and model policy when main-site monitor enabled", func(t *testing.T) {
		repo := &stubMonitorV2ConfigRepo{
			cfg: &ChannelMonitorV2Config{
				Enabled:  true,
				GroupIDs: []int64{10},
				Platforms: []ChannelMonitorV2PlatformConfig{
					{Platform: PlatformAnthropic, Enabled: true, Models: []string{"claude-sonnet-4-5"}},
					{Platform: PlatformGrok, Enabled: false, Models: []string{"grok-4"}},
				},
			},
		}
		svc := NewChannelMonitorV2Service(repo)
		cfg, effFilter, err := svc.resolveConfigAndFilter(context.Background(), baseFilter)
		require.NoError(t, err)
		require.True(t, cfg.Enabled)
		require.Equal(t, []int64{10}, effFilter.AllowedGroupIDs)
		require.Equal(t, []int64{901}, effFilter.ExtraAllowedGroupIDs)
		require.Equal(t, []string{PlatformGrok}, effFilter.ExtraAllowedPlatforms)

		// Shared cfg must keep main-site platform enablement & model allowlists intact
		// so distributed groups are never widened by self-operated overrides.
		foundGrok := false
		for _, p := range cfg.Platforms {
			if p.Platform == PlatformGrok {
				foundGrok = true
				require.False(t, p.Enabled)
				require.Equal(t, []string{"grok-4"}, p.Models)
			}
			if p.Platform == PlatformAnthropic {
				require.True(t, p.Enabled)
				require.Equal(t, []string{"claude-sonnet-4-5"}, p.Models)
			}
		}
		require.True(t, foundGrok)
	})

	t.Run("serves only self-operated groups when main-site monitor disabled", func(t *testing.T) {
		repo := &stubMonitorV2ConfigRepo{
			cfg: &ChannelMonitorV2Config{
				Enabled:  false,
				GroupIDs: []int64{10},
				Platforms: []ChannelMonitorV2PlatformConfig{
					{Platform: PlatformAnthropic, Enabled: true},
				},
			},
		}
		svc := NewChannelMonitorV2Service(repo)
		cfg, effFilter, err := svc.resolveConfigAndFilter(context.Background(), baseFilter)
		require.NoError(t, err)
		require.True(t, cfg.Enabled)
		require.Empty(t, effFilter.AllowedGroupIDs, "main-site groups must not leak when main monitor disabled")
		require.Equal(t, []int64{901}, effFilter.ExtraAllowedGroupIDs)
		require.Len(t, cfg.Platforms, 1)
		require.Equal(t, PlatformGrok, cfg.Platforms[0].Platform)
	})
}

func TestChannelMonitorV2CacheKeys_IsolateExtraSelfOperatedScope(t *testing.T) {
	sub72 := int64(72)
	now := time.Date(2026, 12, 6, 10, 0, 0, 0, time.UTC)
	cfg := ChannelMonitorV2Config{Enabled: true, Version: 1, GroupIDs: []int64{10}}

	withSelfOp := ChannelMonitorV2Filter{
		RestrictGroups:        true,
		SubsiteID:             &sub72,
		AllowedGroupIDs:       []int64{10},
		ExtraAllowedGroupIDs:  []int64{901},
		ExtraAllowedPlatforms: []string{PlatformGrok},
		Start:                 now.Add(-time.Hour),
		End:                   now,
		Bucket:                5 * time.Minute,
	}
	withoutSelfOp := withSelfOp
	withoutSelfOp.ExtraAllowedGroupIDs = nil
	withoutSelfOp.ExtraAllowedPlatforms = nil

	require.NotEqual(t,
		buildChannelMonitorV2CacheKey("snapshot", false, withSelfOp, cfg, "", 0),
		buildChannelMonitorV2CacheKey("snapshot", false, withoutSelfOp, cfg, "", 0),
	)
	require.NotEqual(t,
		buildChannelMonitorV2DimensionsCacheKey(withSelfOp, cfg),
		buildChannelMonitorV2DimensionsCacheKey(withoutSelfOp, cfg),
	)

	// Same effective group union [10, 901] but different main-vs-extra split must produce distinct cache keys.
	cfgBoth := ChannelMonitorV2Config{Enabled: true, Version: 1, GroupIDs: []int64{10, 901}}
	swappedSplit := withSelfOp
	swappedSplit.AllowedGroupIDs = []int64{10, 901}
	swappedSplit.ExtraAllowedGroupIDs = nil
	swappedSplit.ExtraAllowedPlatforms = nil
	scopedA, emptyA := channelMonitorV2CanonicalScopedGroups(withSelfOp, cfgBoth)
	scopedB, emptyB := channelMonitorV2CanonicalScopedGroups(swappedSplit, cfgBoth)
	require.False(t, emptyA)
	require.False(t, emptyB)
	require.Equal(t, []int64{10, 901}, scopedA)
	require.Equal(t, []int64{10, 901}, scopedB)
	require.NotEqual(t,
		buildChannelMonitorV2CacheKey("models", false, withSelfOp, cfgBoth, "", 0),
		buildChannelMonitorV2CacheKey("models", false, swappedSplit, cfgBoth, "", 0),
	)
}
