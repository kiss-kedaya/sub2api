//go:build unit

package service

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

type retryListHashesAPIKeyRepoStub struct {
	APIKeyRepository
	userCalls        int
	groupCalls       int
	hashes           []string
	userDeadlines    []time.Time
	groupDeadlines   []time.Time
	firstAttemptWait time.Duration
}

func (r *retryListHashesAPIKeyRepoStub) ListKeyHashesByUserID(ctx context.Context, _ int64) ([]string, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if dl, ok := ctx.Deadline(); ok {
		r.userDeadlines = append(r.userDeadlines, dl)
	}
	r.userCalls++
	if r.firstAttemptWait > 0 {
		time.Sleep(r.firstAttemptWait)
	}
	if r.userCalls == 1 {
		return nil, errors.New("transient db timeout")
	}
	return r.hashes, nil
}

func (r *retryListHashesAPIKeyRepoStub) ListKeyHashesByGroupID(ctx context.Context, _ int64) ([]string, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if dl, ok := ctx.Deadline(); ok {
		r.groupDeadlines = append(r.groupDeadlines, dl)
	}
	r.groupCalls++
	if r.firstAttemptWait > 0 {
		time.Sleep(r.firstAttemptWait)
	}
	if r.groupCalls == 1 {
		return nil, errors.New("transient db timeout")
	}
	return r.hashes, nil
}

func TestAPIKeyService_InvalidateAuthCacheByUserAndGroup_DetachesCancelledCtxAndRetries(t *testing.T) {
	hash1 := strings.Repeat("a", 64)
	hash2 := strings.Repeat("b", 64)
	var deleteDeadlines []time.Time
	cacheStub := &authInvalidationCacheStub{
		deleteFn: func(ctx context.Context, _ string) error {
			require.NoError(t, ctx.Err())
			dl, ok := ctx.Deadline()
			require.True(t, ok)
			deleteDeadlines = append(deleteDeadlines, dl)
			time.Sleep(20 * time.Millisecond)
			return nil
		},
	}
	repoStub := &retryListHashesAPIKeyRepoStub{
		hashes:           []string{hash1, hash2},
		firstAttemptWait: 20 * time.Millisecond,
	}
	svc := &APIKeyService{apiKeyRepo: repoStub, cache: cacheStub}

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	svc.InvalidateAuthCacheByUserID(cancelledCtx, 42)
	require.Equal(t, 2, repoStub.userCalls)
	require.Equal(t, []string{hash1, hash2}, cacheStub.deleted)
	require.Len(t, repoStub.userDeadlines, 2)
	require.True(t, repoStub.userDeadlines[1].After(repoStub.userDeadlines[0]), "retry lookup must receive a fresh deadline")
	require.Len(t, deleteDeadlines, 2)
	require.True(t, deleteDeadlines[0].After(repoStub.userDeadlines[1]), "deletion phase must not share the lookup deadline")
	require.True(t, deleteDeadlines[1].After(deleteDeadlines[0]), "each key deletion must get its own fresh deadline")

	cacheStub.deleted = nil
	deleteDeadlines = nil
	svc.InvalidateAuthCacheByGroupID(cancelledCtx, 9)
	require.Equal(t, 2, repoStub.groupCalls)
	require.Equal(t, []string{hash1, hash2}, cacheStub.deleted)
	require.Len(t, repoStub.groupDeadlines, 2)
	require.True(t, repoStub.groupDeadlines[1].After(repoStub.groupDeadlines[0]), "retry lookup must receive a fresh deadline")
	require.Len(t, deleteDeadlines, 2)
	require.True(t, deleteDeadlines[0].After(repoStub.groupDeadlines[1]), "deletion phase must not share the lookup deadline")
	require.True(t, deleteDeadlines[1].After(deleteDeadlines[0]), "each key deletion must get its own fresh deadline")
}

func TestUsageService_InvalidateUsageCaches(t *testing.T) {
	invalidator := &authCacheInvalidatorStub{}
	svc := &UsageService{authCacheInvalidator: invalidator}

	svc.invalidateUsageCaches(context.Background(), 7, false)
	require.Empty(t, invalidator.userIDs)

	svc.invalidateUsageCaches(context.Background(), 7, true)
	require.Equal(t, []int64{7}, invalidator.userIDs)
}

func TestRedeemService_InvalidateRedeemCaches_AuthCache(t *testing.T) {
	invalidator := &authCacheInvalidatorStub{}
	svc := &RedeemService{authCacheInvalidator: invalidator}

	svc.invalidateRedeemCaches(context.Background(), 11, &RedeemCode{Type: RedeemTypeBalance})
	svc.invalidateRedeemCaches(context.Background(), 11, &RedeemCode{Type: RedeemTypeConcurrency})
	groupID := int64(3)
	svc.invalidateRedeemCaches(context.Background(), 11, &RedeemCode{Type: RedeemTypeSubscription, GroupID: &groupID})

	require.Equal(t, []int64{11, 11, 11}, invalidator.userIDs)
}
