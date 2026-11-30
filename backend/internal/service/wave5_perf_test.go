//go:build unit

package service

import (
	"context"
	"sync/atomic"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/stretchr/testify/require"
)

type wave5AvatarCountingUserRepo struct {
	*mockUserRepo
	avatarCalls atomic.Int32
	lastFilters UserListFilters
}

func (r *wave5AvatarCountingUserRepo) GetUserAvatar(ctx context.Context, userID int64) (*UserAvatar, error) {
	r.avatarCalls.Add(1)
	return r.mockUserRepo.GetUserAvatar(ctx, userID)
}

func (r *wave5AvatarCountingUserRepo) ListWithFilters(_ context.Context, params pagination.PaginationParams, filters UserListFilters) ([]User, *pagination.PaginationResult, error) {
	r.lastFilters = filters
	return []User{{ID: 1, Email: "a@example.com", Role: RoleAdmin, Status: StatusActive, Concurrency: 5}, {ID: 2, Email: "b@example.com", Role: RoleAdmin, Status: StatusActive, Concurrency: 5}},
		&pagination.PaginationResult{Total: 2, Page: params.Page, PageSize: params.PageSize, Pages: 1},
		nil
}

func TestUserServiceGetByIDForAuth_SkipsAvatarLookup(t *testing.T) {
	t.Parallel()

	base := &mockUserRepo{
		getByIDUser: &User{
			ID:           42,
			Email:        "auth@example.com",
			PasswordHash: "hashed",
			Role:         RoleUser,
			Status:       StatusActive,
		},
	}
	repo := &wave5AvatarCountingUserRepo{mockUserRepo: base}
	svc := NewUserService(repo, nil, nil, nil)

	authUser, err := svc.GetByIDForAuth(context.Background(), 42)
	require.NoError(t, err)
	require.NotNil(t, authUser)
	require.True(t, authUser.TokenVersionResolved)
	require.Equal(t, int32(0), repo.avatarCalls.Load(), "auth lookup must not hit user_avatars")

	fullUser, err := svc.GetByID(context.Background(), 42)
	require.NoError(t, err)
	require.NotNil(t, fullUser)
	require.Equal(t, int32(1), repo.avatarCalls.Load(), "GetByID must continue hydrating user_avatars")
}

func TestWave5LightweightUserListFilters_DisableHeavyAssociations(t *testing.T) {
	t.Parallel()

	repo := &wave5AvatarCountingUserRepo{mockUserRepo: &mockUserRepo{}}

	opsSvc := &OpsService{userRepo: repo}
	users, err := opsSvc.listAllActiveUsersForOps(context.Background())
	require.NoError(t, err)
	require.Len(t, users, 2)
	require.NotNil(t, repo.lastFilters.IncludeSubscriptions)
	require.False(t, *repo.lastFilters.IncludeSubscriptions)
	require.NotNil(t, repo.lastFilters.IncludeAllowedGroups)
	require.False(t, *repo.lastFilters.IncludeAllowedGroups)
	require.NotNil(t, repo.lastFilters.IncludeLastUsedAt)
	require.False(t, *repo.lastFilters.IncludeLastUsedAt)

	adminSvc := &adminServiceImpl{userRepo: repo}
	require.NoError(t, adminSvc.ensureNotLastAdmin(context.Background()))
	require.NotNil(t, repo.lastFilters.IncludeSubscriptions)
	require.False(t, *repo.lastFilters.IncludeSubscriptions)
	require.NotNil(t, repo.lastFilters.IncludeAllowedGroups)
	require.False(t, *repo.lastFilters.IncludeAllowedGroups)
	require.NotNil(t, repo.lastFilters.IncludeLastUsedAt)
	require.False(t, *repo.lastFilters.IncludeLastUsedAt)
}
