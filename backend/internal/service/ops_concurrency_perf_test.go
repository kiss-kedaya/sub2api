package service

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

type briefOnlyUserRepoStub struct {
	UserRepository
	briefCalls atomic.Int32
	listCalls  atomic.Int32
	briefs     []UserConcurrencyBrief
}

func (r *briefOnlyUserRepoStub) ListActiveUserConcurrencyBriefs(_ context.Context) ([]UserConcurrencyBrief, error) {
	r.briefCalls.Add(1)
	return r.briefs, nil
}

func (r *briefOnlyUserRepoStub) ListWithFilters(_ context.Context, _ pagination.PaginationParams, _ UserListFilters) ([]User, *pagination.PaginationResult, error) {
	r.listCalls.Add(1)
	return nil, nil, nil
}

func TestOpsService_ListAllActiveUsersForOps_UsesSlimBriefFastPath(t *testing.T) {
	repo := &briefOnlyUserRepoStub{
		briefs: []UserConcurrencyBrief{
			{ID: 1, Email: "a@example.com", Username: "a", Concurrency: 10},
			{ID: 2, Email: "b@example.com", Username: "b", Concurrency: 20},
		},
	}
	svc := &OpsService{userRepo: repo}

	users, err := svc.listAllActiveUsersForOps(context.Background())
	require.NoError(t, err)
	require.Equal(t, int32(1), repo.briefCalls.Load())
	require.Equal(t, int32(0), repo.listCalls.Load())
	require.Len(t, users, 2)
	require.Equal(t, int64(1), users[0].ID)
	require.Equal(t, "a@example.com", users[0].Email)
	require.Equal(t, 10, users[0].Concurrency)
}
