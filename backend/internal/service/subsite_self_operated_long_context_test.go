//go:build unit

package service

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

type stubLongContextSubsiteGroupRepo struct {
	GroupRepository
	groups map[int64]*Group
	nextID int64
}

func (r *stubLongContextSubsiteGroupRepo) Create(_ context.Context, g *Group) error {
	r.nextID++
	g.ID = r.nextID
	cp := *g
	r.groups[g.ID] = &cp
	return nil
}

func (r *stubLongContextSubsiteGroupRepo) Update(_ context.Context, g *Group) error {
	cp := *g
	r.groups[g.ID] = &cp
	return nil
}

func (r *stubLongContextSubsiteGroupRepo) GetByID(_ context.Context, id int64) (*Group, error) {
	g, ok := r.groups[id]
	if !ok {
		return nil, ErrGroupNotFound
	}
	cp := *g
	return &cp, nil
}

type stubLongContextAuthInvalidator struct {
	APIKeyAuthCacheInvalidator
	groupIDs []int64
}

func (s *stubLongContextAuthInvalidator) InvalidateAuthCacheByGroupID(_ context.Context, id int64) {
	s.groupIDs = append(s.groupIDs, id)
}

func TestSubsiteSelfOperatedGroup_LongContextPricingEnabled(t *testing.T) {
	subA := int64(501)
	subB := int64(502)
	groupRepo := &stubLongContextSubsiteGroupRepo{
		groups: map[int64]*Group{
			10: {ID: 10, Name: "main-group", Platform: PlatformAnthropic, Status: StatusActive},
			20: {ID: 20, Name: "other-subsite-group", Platform: PlatformAnthropic, Status: StatusActive, SubsiteID: &subB},
		},
		nextID: 100,
	}
	invalidator := &stubLongContextAuthInvalidator{}
	svc := &SubsiteConsoleService{
		groupRepo: groupRepo,
		authCache: invalidator,
	}
	subsiteA := &Subsite{ID: subA, Status: SubsiteStatusActive}

	// Default omitted -> false (backward compatible).
	createdDefault, err := svc.CreateOwnerSelfOperatedGroup(context.Background(), subsiteA, SubsiteSelfOperatedGroupCreateInput{
		Name:     "sub-default",
		Platform: PlatformAnthropic,
	})
	require.NoError(t, err)
	require.False(t, createdDefault.LongContextPricingEnabled)

	// Explicit true on create.
	trueVal := true
	createdEnabled, err := svc.CreateOwnerSelfOperatedGroup(context.Background(), subsiteA, SubsiteSelfOperatedGroupCreateInput{
		Name:                      "sub-long-ctx",
		Platform:                  PlatformAnthropic,
		LongContextPricingEnabled: &trueVal,
	})
	require.NoError(t, err)
	require.True(t, createdEnabled.LongContextPricingEnabled)

	// Update toggles false -> true and fires notifySelfOperatedGroupChanged.
	invalidator.groupIDs = nil
	updated, err := svc.UpdateOwnerSelfOperatedGroup(context.Background(), subsiteA, createdDefault.ID, SubsiteSelfOperatedGroupUpdateInput{
		LongContextPricingEnabled: &trueVal,
	})
	require.NoError(t, err)
	require.True(t, updated.LongContextPricingEnabled)
	require.Contains(t, invalidator.groupIDs, createdDefault.ID)

	// Update rejects main-site group and other subsite's group.
	_, err = svc.UpdateOwnerSelfOperatedGroup(context.Background(), subsiteA, 10, SubsiteSelfOperatedGroupUpdateInput{
		LongContextPricingEnabled: &trueVal,
	})
	require.Error(t, err)

	_, err = svc.UpdateOwnerSelfOperatedGroup(context.Background(), subsiteA, 20, SubsiteSelfOperatedGroupUpdateInput{
		LongContextPricingEnabled: &trueVal,
	})
	require.Error(t, err)
}
