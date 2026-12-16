package repository

import (
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func TestGatewayCacheOpenAIFilesTenantIsolationAndNoClobber(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })

	store, ok := NewGatewayCache(client).(service.OpenAIFilesCache)
	require.True(t, ok)

	ctx := context.Background()
	require.NoError(t, store.PingOpenAIFilesStore(ctx))

	// Identical file_id across distinct user, team, and subsite tenants must not collide.
	tMainU1 := service.OpenAIFileTenant{SubsiteID: 0, TeamID: 0, UserID: 10}
	tMainU2 := service.OpenAIFileTenant{SubsiteID: 0, TeamID: 0, UserID: 11}
	tTeam5U1 := service.OpenAIFileTenant{SubsiteID: 0, TeamID: 5, UserID: 10}
	tSub2U1 := service.OpenAIFileTenant{SubsiteID: 2, TeamID: 0, UserID: 10}

	now := time.Now().Unix()
	require.NoError(t, store.SaveOpenAIFile(ctx, tMainU1, &service.OpenAIFileRecord{
		FileID: "file-shared-id", AccountID: 101, UserID: 10, GroupID: 1, RoutedGroupID: 1, Filename: "u1.mp4", Purpose: "user_data", CreatedAt: now,
	}, time.Hour))
	require.NoError(t, store.SaveOpenAIFile(ctx, tMainU2, &service.OpenAIFileRecord{
		FileID: "file-shared-id", AccountID: 202, UserID: 11, GroupID: 1, RoutedGroupID: 1, Filename: "u2.mp4", Purpose: "user_data", CreatedAt: now,
	}, time.Hour))
	require.NoError(t, store.SaveOpenAIFile(ctx, tTeam5U1, &service.OpenAIFileRecord{
		FileID: "file-shared-id", AccountID: 303, UserID: 10, TeamID: 5, GroupID: 1, RoutedGroupID: 1, Filename: "team5.mp4", Purpose: "user_data", CreatedAt: now,
	}, time.Hour))
	require.NoError(t, store.SaveOpenAIFile(ctx, tSub2U1, &service.OpenAIFileRecord{
		FileID: "file-shared-id", AccountID: 404, UserID: 10, SubsiteID: 2, GroupID: 1, RoutedGroupID: 1, Filename: "sub2.mp4", Purpose: "user_data", CreatedAt: now,
	}, time.Hour))

	r1, err := store.GetOpenAIFile(ctx, tMainU1, "file-shared-id")
	require.NoError(t, err)
	require.Equal(t, int64(101), r1.AccountID)
	require.Equal(t, "u1.mp4", r1.Filename)

	r2, err := store.GetOpenAIFile(ctx, tMainU2, "file-shared-id")
	require.NoError(t, err)
	require.Equal(t, int64(202), r2.AccountID)

	r3, err := store.GetOpenAIFile(ctx, tTeam5U1, "file-shared-id")
	require.NoError(t, err)
	require.Equal(t, int64(303), r3.AccountID)

	r4, err := store.GetOpenAIFile(ctx, tSub2U1, "file-shared-id")
	require.NoError(t, err)
	require.Equal(t, int64(404), r4.AccountID)

	// Deleting one tenant's file does not affect other tenants.
	require.NoError(t, store.DeleteOpenAIFile(ctx, tMainU1, "file-shared-id"))
	_, err = store.GetOpenAIFile(ctx, tMainU1, "file-shared-id")
	require.ErrorIs(t, err, service.ErrOpenAIFileNotFound)
	r2After, err := store.GetOpenAIFile(ctx, tMainU2, "file-shared-id")
	require.NoError(t, err)
	require.Equal(t, int64(202), r2After.AccountID)
}

func TestGatewayCacheOpenAIFilesBoundedMGetAndExpiryPruning(t *testing.T) {
	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	t.Cleanup(func() { _ = client.Close() })
	hook := &cyberRedisCommandHook{}
	client.AddHook(hook)

	store, ok := NewGatewayCache(client).(service.OpenAIFilesCache)
	require.True(t, ok)

	ctx := context.Background()
	tenant := service.OpenAIFileTenant{SubsiteID: 0, TeamID: 0, UserID: 42}
	now := time.Now().Unix()

	const total = 235
	for i := 0; i < total; i++ {
		rec := &service.OpenAIFileRecord{
			FileID:        fmt.Sprintf("file-%03d", i),
			AccountID:     7,
			UserID:        42,
			GroupID:       3,
			RoutedGroupID: 3,
			Filename:      "clip.mp4",
			Purpose:       "user_data",
			CreatedAt:     now + int64(i),
		}
		require.NoError(t, store.SaveOpenAIFile(ctx, tenant, rec, 2*time.Hour))
	}

	// Add one already-expired record to verify lazy pruning.
	require.NoError(t, store.SaveOpenAIFile(ctx, tenant, &service.OpenAIFileRecord{
		FileID:        "file-expired",
		AccountID:     7,
		UserID:        42,
		GroupID:       3,
		RoutedGroupID: 3,
		Filename:      "old.mp4",
		Purpose:       "user_data",
		CreatedAt:     now - 10,
		ExpiresAt:     now - 1,
	}, 2*time.Minute))

	// Monotonic owner ZSET TTL: saving a 2m file must not shorten the >=30d owner index TTL.
	ownerTTL := server.TTL(buildOpenAIFileOwnerKey(tenant))
	require.GreaterOrEqual(t, ownerTTL, 29*24*time.Hour)

	list, err := store.ListOpenAIFiles(ctx, tenant)
	require.NoError(t, err)
	require.Len(t, list, total)

	// Verify MGET calls were strictly bounded to openAIFileMGetBatchSize (100).
	require.Equal(t, []int{100, 100, 36}, hook.mgetKeyCounts)

	// Verify expired member was pruned from ZSET.
	count, err := store.CountActiveOpenAIFiles(ctx, tenant)
	require.NoError(t, err)
	require.Equal(t, total, count)
}

func TestGatewayCacheOpenAIFilesFailsClosedWithoutRedis(t *testing.T) {
	store, ok := NewGatewayCache(nil).(service.OpenAIFilesCache)
	require.True(t, ok)
	ctx := context.Background()
	tenant := service.OpenAIFileTenant{UserID: 1}
	require.ErrorIs(t, store.PingOpenAIFilesStore(ctx), service.ErrOpenAIFilesStoreUnavailable)
	_, err := store.GetOpenAIFile(ctx, tenant, "file-1")
	require.ErrorIs(t, err, service.ErrOpenAIFilesStoreUnavailable)
	_, err = store.ListOpenAIFiles(ctx, tenant)
	require.ErrorIs(t, err, service.ErrOpenAIFilesStoreUnavailable)
}
