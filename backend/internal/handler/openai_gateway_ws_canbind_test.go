//go:build unit

package handler

import (
	"context"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

type wsCanBindLookupStub struct {
	key    *service.APIKey
	groups map[int64]*service.Group
}

func (s *wsCanBindLookupStub) GetByKey(_ context.Context, _ string) (*service.APIKey, error) {
	return s.key, nil
}

func (s *wsCanBindLookupStub) GetGroupByIDLite(_ context.Context, id int64) (*service.Group, error) {
	if g, ok := s.groups[id]; ok {
		return g, nil
	}
	return nil, service.ErrGroupNotFound
}

func TestRefreshOpenAIWSTurnBillingAPIKey_ReverifiesCanBindGroupForSecondaryGroups(t *testing.T) {
	ctx := context.Background()
	primaryID := int64(10)
	secondaryExclusiveID := int64(20)
	secondaryPublicID := int64(21)
	secondarySubID := int64(22)

	primaryGroup := &service.Group{
		ID:               primaryID,
		Name:             "PrimaryPublic",
		Platform:         service.PlatformOpenAI,
		Status:           service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard,
		IsExclusive:      false,
	}
	secondaryExclusive := &service.Group{
		ID:               secondaryExclusiveID,
		Name:             "SecondaryExclusive",
		Platform:         service.PlatformOpenAI,
		Status:           service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard,
		IsExclusive:      true,
	}
	secondaryPublic := &service.Group{
		ID:               secondaryPublicID,
		Name:             "SecondaryPublic",
		Platform:         service.PlatformOpenAI,
		Status:           service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard,
		IsExclusive:      false,
	}
	secondarySubscription := &service.Group{
		ID:               secondarySubID,
		Name:             "SecondarySub",
		Platform:         service.PlatformOpenAI,
		Status:           service.StatusActive,
		SubscriptionType: service.SubscriptionTypeSubscription,
		IsExclusive:      true,
	}

	groups := map[int64]*service.Group{
		primaryID:            primaryGroup,
		secondaryExclusiveID: secondaryExclusive,
		secondaryPublicID:    secondaryPublic,
		secondarySubID:       secondarySubscription,
	}

	t.Run("secondary exclusive group revoked mid-connection is rejected", func(t *testing.T) {
		connUser := &service.User{ID: 77, Status: service.StatusActive, AllowedGroups: []int64{primaryID, secondaryExclusiveID}}
		liveUser := &service.User{ID: 77, Status: service.StatusActive, AllowedGroups: []int64{primaryID}}

		connKey := &service.APIKey{
			ID:            301,
			UserID:        77,
			Key:           "ws-multi-group-key",
			Status:        service.StatusAPIKeyActive,
			GroupID:       &secondaryExclusiveID,
			RouteGroupIDs: []int64{primaryID, secondaryExclusiveID},
			Group:         secondaryExclusive,
			User:          connUser,
		}
		latestKey := &service.APIKey{
			ID:            301,
			UserID:        77,
			Key:           "ws-multi-group-key",
			Status:        service.StatusAPIKeyActive,
			GroupID:       &primaryID,
			RouteGroupIDs: []int64{primaryID, secondaryExclusiveID},
			Group:         primaryGroup,
			User:          liveUser,
		}

		_, err := refreshOpenAIWSTurnBillingAPIKey(ctx, &wsCanBindLookupStub{key: latestKey, groups: groups}, connKey)
		require.ErrorIs(t, err, errOpenAIWSGroupUnauthorized)
	})

	t.Run("secondary exclusive group still allowed succeeds", func(t *testing.T) {
		liveUser := &service.User{ID: 77, Status: service.StatusActive, AllowedGroups: []int64{primaryID, secondaryExclusiveID}}
		connKey := &service.APIKey{
			ID:            301,
			UserID:        77,
			Key:           "ws-multi-group-key",
			Status:        service.StatusAPIKeyActive,
			GroupID:       &secondaryExclusiveID,
			RouteGroupIDs: []int64{primaryID, secondaryExclusiveID},
			Group:         secondaryExclusive,
			User:          liveUser,
		}
		latestKey := &service.APIKey{
			ID:            301,
			UserID:        77,
			Key:           "ws-multi-group-key",
			Status:        service.StatusAPIKeyActive,
			GroupID:       &primaryID,
			RouteGroupIDs: []int64{primaryID, secondaryExclusiveID},
			Group:         primaryGroup,
			User:          liveUser,
		}

		refreshed, err := refreshOpenAIWSTurnBillingAPIKey(ctx, &wsCanBindLookupStub{key: latestKey, groups: groups}, connKey)
		require.NoError(t, err)
		require.NotNil(t, refreshed)
		require.Equal(t, secondaryExclusiveID, refreshed.Group.ID)
	})

	t.Run("secondary public group rejected when user RestrictPublicGroups excludes it", func(t *testing.T) {
		liveUser := &service.User{
			ID:                   78,
			Status:               service.StatusActive,
			RestrictPublicGroups: true,
			AllowedGroups:        []int64{primaryID},
		}
		connKey := &service.APIKey{
			ID:            302,
			UserID:        78,
			Key:           "ws-restricted-key",
			Status:        service.StatusAPIKeyActive,
			GroupID:       &secondaryPublicID,
			RouteGroupIDs: []int64{primaryID, secondaryPublicID},
			Group:         secondaryPublic,
			User:          liveUser,
		}
		latestKey := &service.APIKey{
			ID:            302,
			UserID:        78,
			Key:           "ws-restricted-key",
			Status:        service.StatusAPIKeyActive,
			GroupID:       &primaryID,
			RouteGroupIDs: []int64{primaryID, secondaryPublicID},
			Group:         primaryGroup,
			User:          liveUser,
		}

		_, err := refreshOpenAIWSTurnBillingAPIKey(ctx, &wsCanBindLookupStub{key: latestKey, groups: groups}, connKey)
		require.ErrorIs(t, err, errOpenAIWSGroupUnauthorized)

		// Granting secondaryPublicID allows the turn.
		liveUser.AllowedGroups = []int64{primaryID, secondaryPublicID}
		refreshed, err := refreshOpenAIWSTurnBillingAPIKey(ctx, &wsCanBindLookupStub{key: latestKey, groups: groups}, connKey)
		require.NoError(t, err)
		require.Equal(t, secondaryPublicID, refreshed.Group.ID)
	})

	t.Run("subscription group is exempt from CanBindGroup check", func(t *testing.T) {
		liveUser := &service.User{ID: 79, Status: service.StatusActive, AllowedGroups: nil}
		connKey := &service.APIKey{
			ID:            303,
			UserID:        79,
			Key:           "ws-sub-group-key",
			Status:        service.StatusAPIKeyActive,
			GroupID:       &secondarySubID,
			RouteGroupIDs: []int64{primaryID, secondarySubID},
			Group:         secondarySubscription,
			User:          liveUser,
		}
		latestKey := &service.APIKey{
			ID:            303,
			UserID:        79,
			Key:           "ws-sub-group-key",
			Status:        service.StatusAPIKeyActive,
			GroupID:       &primaryID,
			RouteGroupIDs: []int64{primaryID, secondarySubID},
			Group:         primaryGroup,
			User:          liveUser,
		}

		refreshed, err := refreshOpenAIWSTurnBillingAPIKey(ctx, &wsCanBindLookupStub{key: latestKey, groups: groups}, connKey)
		require.NoError(t, err)
		require.Equal(t, secondarySubID, refreshed.Group.ID)
	})
}
