package service

import (
	"context"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type batchSubsiteFlagGroupRepo struct {
	stubGroupRepoForRouteFilter
	batchCalls atomic.Int32
	liteCalls  atomic.Int32
	flags      map[int64]bool
	batchErr   error
}

func (r *batchSubsiteFlagGroupRepo) ListSubsiteOnlyFlagsByIDs(_ context.Context, ids []int64) (map[int64]bool, error) {
	r.batchCalls.Add(1)
	if r.batchErr != nil {
		return nil, r.batchErr
	}
	out := make(map[int64]bool, len(ids))
	for _, id := range ids {
		if v, ok := r.flags[id]; ok {
			out[id] = v
		}
	}
	return out, nil
}

func (r *batchSubsiteFlagGroupRepo) GetByIDLite(ctx context.Context, id int64) (*Group, error) {
	r.liteCalls.Add(1)
	return r.stubGroupRepoForRouteFilter.GetByIDLite(ctx, id)
}

type stubGroupRepoForRouteFilter struct {
	GroupRepository
	groups map[int64]*Group
}

func (r *stubGroupRepoForRouteFilter) GetByIDLite(_ context.Context, id int64) (*Group, error) {
	if g, ok := r.groups[id]; ok {
		return g, nil
	}
	return nil, ErrGroupNotFound
}

type mgetAuthCacheStub struct {
	APIKeyCache
	mgetCalls  atomic.Int32
	getCalls   atomic.Int32
	entries    map[string]*APIKeyAuthCacheEntry
	userEpochs map[int64]int64
	teamEpochs map[int64]int64
	epochErr   error
}

func (c *mgetAuthCacheStub) GetAuthCache(_ context.Context, key string) (*APIKeyAuthCacheEntry, error) {
	c.getCalls.Add(1)
	if e, ok := c.entries[key]; ok {
		return e, nil
	}
	return nil, errors.New("miss")
}

func (c *mgetAuthCacheStub) MGetAuthCache(_ context.Context, personalKey, teamKey string) (*APIKeyAuthCacheEntry, *APIKeyAuthCacheEntry, error) {
	c.mgetCalls.Add(1)
	return c.entries[personalKey], c.entries[teamKey], nil
}

func (c *mgetAuthCacheStub) GetUserAuthEpoch(_ context.Context, userID int64) (int64, error) {
	if c.epochErr != nil {
		return 0, c.epochErr
	}
	return c.userEpochs[userID], nil
}

func (c *mgetAuthCacheStub) BumpUserAuthEpoch(_ context.Context, _ int64) (int64, error) {
	return 0, nil
}

func (c *mgetAuthCacheStub) GetTeamAuthEpoch(_ context.Context, teamID int64) (int64, error) {
	if c.epochErr != nil {
		return 0, c.epochErr
	}
	return c.teamEpochs[teamID], nil
}

func (c *mgetAuthCacheStub) BumpTeamAuthEpoch(_ context.Context, _ int64) (int64, error) {
	return 0, nil
}

func TestFilterMainSiteSubsiteOnlyRoutes_UsesBatchFlagsAndFailClosed(t *testing.T) {
	g1 := &Group{ID: 1, Status: StatusActive, Platform: PlatformOpenAI}
	g2 := &Group{ID: 2, Status: StatusActive, Platform: PlatformOpenAI, SubsiteOnly: true}
	g3 := &Group{ID: 3, Status: StatusActive, Platform: PlatformOpenAI}

	t.Run("secondary subsite_only pruned via single batch query with zero GetByIDLite", func(t *testing.T) {
		repo := &batchSubsiteFlagGroupRepo{
			stubGroupRepoForRouteFilter: stubGroupRepoForRouteFilter{
				groups: map[int64]*Group{1: g1, 2: g2, 3: g3},
			},
			flags: map[int64]bool{2: true, 3: false},
		}
		svc := &APIKeyService{groupRepo: repo}
		gid := int64(1)
		key := &APIKey{ID: 10, UserID: 7, GroupID: &gid, Group: g1, RouteGroupIDs: []int64{1, 2, 3}}

		require.NoError(t, svc.filterMainSiteSubsiteOnlyRoutes(context.Background(), key))
		require.Equal(t, int32(1), repo.batchCalls.Load())
		require.Equal(t, int32(0), repo.liteCalls.Load())
		require.Equal(t, []int64{1, 3}, key.RouteGroupIDs)
	})

	t.Run("transient batch error fails closed", func(t *testing.T) {
		repo := &batchSubsiteFlagGroupRepo{
			batchErr: errors.New("pg down"),
		}
		svc := &APIKeyService{groupRepo: repo}
		gid := int64(1)
		key := &APIKey{ID: 10, UserID: 7, GroupID: &gid, Group: g1, RouteGroupIDs: []int64{1, 2, 3}}

		err := svc.filterMainSiteSubsiteOnlyRoutes(context.Background(), key)
		require.Error(t, err)
		require.Equal(t, int32(1), repo.batchCalls.Load())
	})

	t.Run("primary subsite_only promotes first active allowed group via GetByIDLite", func(t *testing.T) {
		repo := &batchSubsiteFlagGroupRepo{
			stubGroupRepoForRouteFilter: stubGroupRepoForRouteFilter{
				groups: map[int64]*Group{2: g2, 3: g3},
			},
			flags: map[int64]bool{3: false},
		}
		svc := &APIKeyService{groupRepo: repo}
		gid := int64(2)
		key := &APIKey{
			ID: 10, UserID: 7, GroupID: &gid, Group: g2,
			User:          &User{ID: 7},
			RouteGroupIDs: []int64{2, 3},
		}

		require.NoError(t, svc.filterMainSiteSubsiteOnlyRoutes(context.Background(), key))
		require.Equal(t, int32(1), repo.batchCalls.Load())
		require.Equal(t, int32(1), repo.liteCalls.Load())
		require.NotNil(t, key.GroupID)
		require.Equal(t, int64(3), *key.GroupID)
		require.Equal(t, g3, key.Group)
		require.Nil(t, key.RouteGroupIDs) // single remaining route clears RouteGroupIDs
	})
}

func TestGetAuthCacheEntryL2ForPlaintext_UsesMGetWithPrecedenceAndFailClosed(t *testing.T) {
	plaintext := "ak-mget-auth-test-key"
	pKey := HashAPIKey(plaintext)
	tKey := HashTeamAPIKey(plaintext)
	tid := int64(88)

	t.Run("team hit uses single MGetAuthCache RTT", func(t *testing.T) {
		cache := &mgetAuthCacheStub{
			entries: map[string]*APIKeyAuthCacheEntry{
				tKey: {Snapshot: &APIKeyAuthSnapshot{Version: apiKeyAuthSnapshotVersion, APIKeyID: 9, TeamID: &tid, TeamAuthEpoch: 2}},
			},
			teamEpochs: map[int64]int64{88: 2},
		}
		svc := &APIKeyService{
			cache:   cache,
			authCfg: apiKeyAuthCacheConfig{l2TTL: time.Minute},
		}
		entry, resolved, ok := svc.getAuthCacheEntryL2ForPlaintext(context.Background(), plaintext, pKey)
		require.True(t, ok)
		require.Equal(t, tKey, resolved)
		require.Equal(t, int64(9), entry.Snapshot.APIKeyID)
		require.Equal(t, int32(1), cache.mgetCalls.Load())
		require.Equal(t, int32(0), cache.getCalls.Load())
	})

	t.Run("stale personal entry rejects without falling through to team entry", func(t *testing.T) {
		cache := &mgetAuthCacheStub{
			entries: map[string]*APIKeyAuthCacheEntry{
				pKey: {Snapshot: &APIKeyAuthSnapshot{Version: apiKeyAuthSnapshotVersion, APIKeyID: 1, UserID: 7, UserAuthEpoch: 1}},
				tKey: {Snapshot: &APIKeyAuthSnapshot{Version: apiKeyAuthSnapshotVersion, APIKeyID: 9, TeamID: &tid, TeamAuthEpoch: 2}},
			},
			userEpochs: map[int64]int64{7: 5},
			teamEpochs: map[int64]int64{88: 2},
		}
		svc := &APIKeyService{
			cache:   cache,
			authCfg: apiKeyAuthCacheConfig{l2TTL: time.Minute},
		}
		_, _, ok := svc.getAuthCacheEntryL2ForPlaintext(context.Background(), plaintext, pKey)
		require.False(t, ok)
		require.Equal(t, int32(1), cache.mgetCalls.Load())
	})

	t.Run("epoch error fails closed", func(t *testing.T) {
		cache := &mgetAuthCacheStub{
			entries: map[string]*APIKeyAuthCacheEntry{
				tKey: {Snapshot: &APIKeyAuthSnapshot{Version: apiKeyAuthSnapshotVersion, APIKeyID: 9, TeamID: &tid, TeamAuthEpoch: 2}},
			},
			epochErr: errors.New("redis down"),
		}
		svc := &APIKeyService{
			cache:   cache,
			authCfg: apiKeyAuthCacheConfig{l2TTL: time.Minute},
		}
		_, _, ok := svc.getAuthCacheEntryL2ForPlaintext(context.Background(), plaintext, pKey)
		require.False(t, ok)
	})
}
