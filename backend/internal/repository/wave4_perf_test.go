//go:build unit

package repository

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func TestWave4AdminListRepos_ParallelCountAndRows(t *testing.T) {
	t.Parallel()

	db, err := sql.Open("sqlite", "file:wave4_repo_perf?mode=memory&cache=shared&_fk=1")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)

	drv := entsql.OpenDB(dialect.SQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })

	ctx := context.Background()

	p1, err := client.Proxy.Create().
		SetName("proxy-alpha").
		SetProtocol("http").
		SetHost("198.51.100.1").
		SetPort(8080).
		SetStatus(service.StatusActive).
		Save(ctx)
	require.NoError(t, err)
	p2, err := client.Proxy.Create().
		SetName("proxy-beta").
		SetProtocol("http").
		SetHost("198.51.100.2").
		SetPort(8080).
		SetStatus(service.StatusActive).
		Save(ctx)
	require.NoError(t, err)

	_, err = client.Account.Create().
		SetName("acc-1").
		SetPlatform(service.PlatformOpenAI).
		SetType(service.AccountTypeOAuth).
		SetCredentials(map[string]any{}).
		SetExtra(map[string]any{}).
		SetProxyID(p2.ID).
		Save(ctx)
	require.NoError(t, err)

	proxyRepo := newProxyRepositoryWithSQL(client, db)
	plainProxies, plainPage, err := proxyRepo.ListWithFilters(ctx, pagination.PaginationParams{Page: 1, PageSize: 10}, "http", service.StatusActive, "")
	require.NoError(t, err)
	require.Equal(t, int64(2), plainPage.Total)
	require.Len(t, plainProxies, 2)

	countedProxies, countedPage, err := proxyRepo.ListWithFiltersAndAccountCount(ctx, pagination.PaginationParams{Page: 1, PageSize: 10}, "http", service.StatusActive, "")
	require.NoError(t, err)
	require.Equal(t, int64(2), countedPage.Total)
	require.Len(t, countedProxies, 2)

	sortedProxies, sortedPage, err := proxyRepo.ListWithFiltersAndAccountCount(ctx, pagination.PaginationParams{
		Page: 1, PageSize: 10, SortBy: "account_count", SortOrder: "desc",
	}, "http", service.StatusActive, "")
	require.NoError(t, err)
	require.Equal(t, int64(2), sortedPage.Total)
	require.Len(t, sortedProxies, 2)
	require.Equal(t, p2.ID, sortedProxies[0].ID)
	require.Equal(t, int64(1), sortedProxies[0].AccountCount)
	require.Equal(t, p1.ID, sortedProxies[1].ID)
	require.Equal(t, int64(0), sortedProxies[1].AccountCount)

	u, err := client.User.Create().
		SetEmail("wave4@example.com").
		SetPasswordHash("hash").
		Save(ctx)
	require.NoError(t, err)
	g, err := client.Group.Create().
		SetName("wave4-group").
		SetPlatform(service.PlatformOpenAI).
		Save(ctx)
	require.NoError(t, err)

	_, err = client.RedeemCode.Create().
		SetType(service.RedeemTypeBalance).
		SetValue(10).
		SetStatus(service.StatusUnused).
		SetCodeHash("hash-wave4-1").
		SetCodePrefix("W4-1").
		Save(ctx)
	require.NoError(t, err)

	redeemRepo := NewRedeemCodeRepository(client)
	codes, codePage, err := redeemRepo.ListWithFilters(ctx, pagination.PaginationParams{Page: 1, PageSize: 10}, service.RedeemTypeBalance, service.StatusUnused, "")
	require.NoError(t, err)
	require.Equal(t, int64(1), codePage.Total)
	require.Len(t, codes, 1)

	_, err = client.UserSubscription.Create().
		SetUserID(u.ID).
		SetGroupID(g.ID).
		SetStatus(service.SubscriptionStatusActive).
		SetStartsAt(time.Now().Add(-time.Hour)).
		SetExpiresAt(time.Now().Add(24 * time.Hour)).
		Save(ctx)
	require.NoError(t, err)

	subRepo := NewUserSubscriptionRepository(client)
	byGroup, byGroupPage, err := subRepo.ListByGroupID(ctx, g.ID, pagination.PaginationParams{Page: 1, PageSize: 10})
	require.NoError(t, err)
	require.Equal(t, int64(1), byGroupPage.Total)
	require.Len(t, byGroup, 1)

	allSubs, allSubsPage, err := subRepo.List(ctx, pagination.PaginationParams{Page: 1, PageSize: 10}, &u.ID, &g.ID, service.SubscriptionStatusActive, service.PlatformOpenAI, "expires_at", "desc")
	require.NoError(t, err)
	require.Equal(t, int64(1), allSubsPage.Total)
	require.Len(t, allSubs, 1)

	require.True(t, canParallelizeEntClient(ctx, client))
	tx, err := client.Tx(ctx)
	require.NoError(t, err)
	t.Cleanup(func() { _ = tx.Rollback() })
	require.False(t, canParallelizeEntClient(ctx, tx.Client()))
	require.False(t, canParallelizeEntClient(dbent.NewTxContext(ctx, tx), client))

	txProxyRepo := newProxyRepositoryWithSQL(tx.Client(), tx)
	txProxies, txPage, err := txProxyRepo.ListWithFiltersAndAccountCount(ctx, pagination.PaginationParams{Page: 1, PageSize: 10}, "http", service.StatusActive, "")
	require.NoError(t, err)
	require.Equal(t, int64(2), txPage.Total)
	require.Len(t, txProxies, 2)
}
