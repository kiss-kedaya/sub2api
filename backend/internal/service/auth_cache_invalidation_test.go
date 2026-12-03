//go:build unit

package service

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
)

type retryListHashesAPIKeyRepoStub struct {
	APIKeyRepository
	userCalls  int
	groupCalls int
	hashes     []string
}

func (r *retryListHashesAPIKeyRepoStub) ListKeyHashesByUserID(ctx context.Context, _ int64) ([]string, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	r.userCalls++
	if r.userCalls == 1 {
		return nil, errors.New("transient db timeout")
	}
	return r.hashes, nil
}

func (r *retryListHashesAPIKeyRepoStub) ListKeyHashesByGroupID(ctx context.Context, _ int64) ([]string, error) {
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	r.groupCalls++
	if r.groupCalls == 1 {
		return nil, errors.New("transient db timeout")
	}
	return r.hashes, nil
}

func TestAPIKeyService_InvalidateAuthCacheByUserAndGroup_DetachesCancelledCtxAndRetries(t *testing.T) {
	validHash := strings.Repeat("a", 64)
	cacheStub := &authInvalidationCacheStub{}
	repoStub := &retryListHashesAPIKeyRepoStub{hashes: []string{validHash}}
	svc := &APIKeyService{apiKeyRepo: repoStub, cache: cacheStub}

	cancelledCtx, cancel := context.WithCancel(context.Background())
	cancel()

	svc.InvalidateAuthCacheByUserID(cancelledCtx, 42)
	require.Equal(t, 2, repoStub.userCalls)
	require.Equal(t, []string{validHash}, cacheStub.deleted)

	cacheStub.deleted = nil
	svc.InvalidateAuthCacheByGroupID(cancelledCtx, 9)
	require.Equal(t, 2, repoStub.groupCalls)
	require.Equal(t, []string{validHash}, cacheStub.deleted)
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
