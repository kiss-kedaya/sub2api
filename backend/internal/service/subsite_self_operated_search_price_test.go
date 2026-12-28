//go:build unit

package service

import (
	"context"
	"math"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestSubsiteSelfOperatedGroup_SearchPricePer1kValidationAndIsolation(t *testing.T) {
	subA := int64(501)
	subB := int64(502)
	groupRepo := &stubLongContextSubsiteGroupRepo{
		groups: map[int64]*Group{
			10: {ID: 10, Name: "main-group", Platform: PlatformOpenAI, Status: StatusActive},
			20: {ID: 20, Name: "other-subsite-group", Platform: PlatformOpenAI, Status: StatusActive, SubsiteID: &subB},
		},
		nextID: 100,
	}
	invalidator := &stubLongContextAuthInvalidator{}
	svc := &SubsiteConsoleService{
		groupRepo: groupRepo,
		authCache: invalidator,
	}
	subsiteA := &Subsite{ID: subA, Status: SubsiteStatusActive}

	// 1. Reject NaN, +Inf, -Inf, and > 999999 on create.
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), 1000000} {
		v := bad
		_, err := svc.CreateOwnerSelfOperatedGroup(context.Background(), subsiteA, SubsiteSelfOperatedGroupCreateInput{
			Name:             "bad-search-create",
			Platform:         PlatformOpenAI,
			SearchPricePer1k: &v,
		})
		require.Error(t, err, "create must reject %v", bad)
	}

	// 2. Create with explicit -0.0 normalizes to non-nil +0.0.
	negZero := math.Copysign(0, -1)
	created, err := svc.CreateOwnerSelfOperatedGroup(context.Background(), subsiteA, SubsiteSelfOperatedGroupCreateInput{
		Name:             "sub-search-free",
		Platform:         PlatformOpenAI,
		SearchPricePer1k: &negZero,
	})
	require.NoError(t, err)
	require.NotNil(t, created.SearchPricePer1k)
	require.Equal(t, 0.0, *created.SearchPricePer1k)
	require.False(t, math.Signbit(*created.SearchPricePer1k), "-0.0 must normalize to +0.0")

	// 3. Reject NaN, +Inf, -Inf, and > 999999 on update without mutating existing value.
	for _, bad := range []float64{math.NaN(), math.Inf(1), math.Inf(-1), 1000000} {
		v := bad
		_, err = svc.UpdateOwnerSelfOperatedGroup(context.Background(), subsiteA, created.ID, SubsiteSelfOperatedGroupUpdateInput{
			SearchPricePer1k:    &v,
			SearchPricePer1kSet: true,
		})
		require.Error(t, err, "update must reject %v", bad)
	}
	require.NotNil(t, groupRepo.groups[created.ID].SearchPricePer1k)
	require.Equal(t, 0.0, *groupRepo.groups[created.ID].SearchPricePer1k)

	// 4. Update positive value, omit preserves, nil clears, negative clears, and auth cache invalidation fires.
	invalidator.groupIDs = nil
	pos := 12.5
	updated, err := svc.UpdateOwnerSelfOperatedGroup(context.Background(), subsiteA, created.ID, SubsiteSelfOperatedGroupUpdateInput{
		SearchPricePer1k:    &pos,
		SearchPricePer1kSet: true,
	})
	require.NoError(t, err)
	require.NotNil(t, updated.SearchPricePer1k)
	require.InDelta(t, 12.5, *updated.SearchPricePer1k, 1e-9)
	require.Contains(t, invalidator.groupIDs, created.ID)

	// Omit preserves.
	desc := "untouched"
	preserved, err := svc.UpdateOwnerSelfOperatedGroup(context.Background(), subsiteA, created.ID, SubsiteSelfOperatedGroupUpdateInput{
		Description: &desc,
	})
	require.NoError(t, err)
	require.NotNil(t, preserved.SearchPricePer1k)
	require.InDelta(t, 12.5, *preserved.SearchPricePer1k, 1e-9)

	// Explicit nil clears.
	cleared, err := svc.UpdateOwnerSelfOperatedGroup(context.Background(), subsiteA, created.ID, SubsiteSelfOperatedGroupUpdateInput{
		SearchPricePer1k:    nil,
		SearchPricePer1kSet: true,
	})
	require.NoError(t, err)
	require.Nil(t, cleared.SearchPricePer1k)

	// Set positive again, then negative clears.
	_, err = svc.UpdateOwnerSelfOperatedGroup(context.Background(), subsiteA, created.ID, SubsiteSelfOperatedGroupUpdateInput{
		SearchPricePer1k:    &pos,
		SearchPricePer1kSet: true,
	})
	require.NoError(t, err)
	neg := -1.0
	clearedNeg, err := svc.UpdateOwnerSelfOperatedGroup(context.Background(), subsiteA, created.ID, SubsiteSelfOperatedGroupUpdateInput{
		SearchPricePer1k:    &neg,
		SearchPricePer1kSet: true,
	})
	require.NoError(t, err)
	require.Nil(t, clearedNeg.SearchPricePer1k)

	// 5. Tenant isolation: main-site group (10) and other subsite's group (20) are rejected.
	for _, forbiddenID := range []int64{10, 20} {
		_, err = svc.UpdateOwnerSelfOperatedGroup(context.Background(), subsiteA, forbiddenID, SubsiteSelfOperatedGroupUpdateInput{
			SearchPricePer1k:    &pos,
			SearchPricePer1kSet: true,
		})
		require.Error(t, err)
		require.Nil(t, groupRepo.groups[forbiddenID].SearchPricePer1k)
	}
}

func TestSubsiteSelfOperatedGroup_SearchPricePer1kProjectionAndBilling(t *testing.T) {
	subID := int64(777)
	mode := SubsiteFundingModeBalanceOnly
	posPrice := 14.0
	zeroPrice := 0.0

	// 1. Auth cache snapshot round-trip preserves SearchPricePer1k (positive, explicit 0, and nil) on self-operated groups.
	apiKeySvc := &APIKeyService{}
	for _, tc := range []struct {
		name  string
		price *float64
	}{
		{name: "positive", price: &posPrice},
		{name: "explicit_zero", price: &zeroPrice},
		{name: "nil_default", price: nil},
	} {
		t.Run("auth_cache_"+tc.name, func(t *testing.T) {
			gid := int64(9001)
			srcKey := &APIKey{
				ID:      501,
				UserID:  601,
				GroupID: &gid,
				Status:  StatusActive,
				User:    &User{ID: 601, SubsiteID: &subID, Status: StatusActive},
				Group: &Group{
					ID:                      gid,
					Name:                    "subsite-self-search",
					Platform:                PlatformOpenAI,
					Status:                  StatusActive,
					RateMultiplier:          1.5,
					SubsiteID:               &subID,
					SelfOperatedFundingMode: &mode,
					SearchPricePer1k:        tc.price,
				},
			}
			snap := apiKeySvc.snapshotFromAPIKey(context.Background(), srcKey)
			require.NotNil(t, snap)
			require.NotNil(t, snap.Group)
			restored := apiKeySvc.snapshotToAPIKey("test-key-must-not-leak", snap)
			require.NotNil(t, restored.Group)
			require.Equal(t, tc.price, restored.Group.SearchPricePer1k)
			require.Equal(t, tc.price, groupSearchPricePer1kFromAPIKey(restored))
		})
	}

	// 2. Gateway CalculateSearchCost honors positive, explicit 0 (free), and nil (default $5/1k) for self-operated groups.
	bs := &BillingService{}
	posKey := &APIKey{Group: &Group{ID: 1, Platform: PlatformOpenAI, SubsiteID: &subID, RateMultiplier: 2.0, SearchPricePer1k: &posPrice}}
	posCost := bs.CalculateSearchCost(1, groupSearchPricePer1kFromAPIKey(posKey), posKey.Group.RateMultiplier)
	require.InDelta(t, 0.014, posCost.TotalCost, 1e-12)
	require.InDelta(t, 0.028, posCost.ActualCost, 1e-12)

	freeKey := &APIKey{Group: &Group{ID: 2, Platform: PlatformOpenAI, SubsiteID: &subID, RateMultiplier: 2.0, SearchPricePer1k: &zeroPrice}}
	freeCost := bs.CalculateSearchCost(3, groupSearchPricePer1kFromAPIKey(freeKey), freeKey.Group.RateMultiplier)
	require.Zero(t, freeCost.TotalCost)
	require.Zero(t, freeCost.ActualCost)

	defaultKey := &APIKey{Group: &Group{ID: 3, Platform: PlatformOpenAI, SubsiteID: &subID, RateMultiplier: 1.5, SearchPricePer1k: nil}}
	defaultCost := bs.CalculateSearchCost(1, groupSearchPricePer1kFromAPIKey(defaultKey), defaultKey.Group.RateMultiplier)
	require.InDelta(t, defaultSearchPricePer1k/1000.0, defaultCost.TotalCost, 1e-12)
	require.InDelta(t, (defaultSearchPricePer1k/1000.0)*1.5, defaultCost.ActualCost, 1e-12)

	// 3. Gemini native grounding honors positive vs explicit 0 vs nil on a self-operated Gemini group.
	geminiPos := &APIKey{Group: &Group{ID: 4, Platform: PlatformGemini, SubsiteID: &subID, SearchPricePer1k: &posPrice}}
	require.NotNil(t, configuredGeminiGroundingPrice(geminiPos))
	require.InDelta(t, 14.0, *configuredGeminiGroundingPrice(geminiPos), 1e-9)

	geminiZero := &APIKey{Group: &Group{ID: 5, Platform: PlatformGemini, SubsiteID: &subID, SearchPricePer1k: &zeroPrice}}
	require.Nil(t, configuredGeminiGroundingPrice(geminiZero))

	geminiNil := &APIKey{Group: &Group{ID: 6, Platform: PlatformGemini, SubsiteID: &subID, SearchPricePer1k: nil}}
	require.Nil(t, configuredGeminiGroundingPrice(geminiNil))

	// 4. DeepSeek tool pricing & duplicate clone preserve SearchPricePer1k on a self-operated group.
	dsGroup := &Group{ID: 7, Name: "SelfDS", Platform: PlatformDeepseek, SubsiteID: &subID, SearchPricePer1k: &posPrice}
	unitPrice, _, ok := ResolveDeepSeekToolUnitPriceWithCurrency(context.Background(), nil, dsGroup, DeepSeekToolsLabelSearch, false)
	require.True(t, ok)
	require.InDelta(t, 0.014, unitPrice, 1e-12)

	dup := cloneGroupForDuplicate(dsGroup, "")
	require.NotNil(t, dup.SearchPricePer1k)
	require.InDelta(t, 14.0, *dup.SearchPricePer1k, 1e-9)
	require.NotSame(t, dsGroup.SearchPricePer1k, dup.SearchPricePer1k)
}
