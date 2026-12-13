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
	require.NoError(t, service.EnsureCoreHubSQLiteTables(context.Background(), db))

	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS proxies (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL,
			protocol TEXT NOT NULL,
			host TEXT NOT NULL,
			port INTEGER NOT NULL,
			username TEXT NULL,
			password TEXT NULL,
			password_cipher TEXT NULL,
			status TEXT NOT NULL DEFAULT 'active',
			expires_at DATETIME NULL,
			fallback_mode TEXT NOT NULL DEFAULT 'none',
			backup_proxy_id INTEGER NULL,
			expiry_warn_days INTEGER NOT NULL DEFAULT 7,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			deleted_at DATETIME NULL
		);
		CREATE TABLE IF NOT EXISTS user_subscriptions (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			user_id INTEGER NOT NULL,
			group_id INTEGER NOT NULL,
			starts_at DATETIME NOT NULL,
			expires_at DATETIME NOT NULL,
			status TEXT NOT NULL DEFAULT 'active',
			daily_window_start DATETIME NULL,
			weekly_window_start DATETIME NULL,
			monthly_window_start DATETIME NULL,
			daily_usage_usd REAL NOT NULL DEFAULT 0,
			weekly_usage_usd REAL NOT NULL DEFAULT 0,
			monthly_usage_usd REAL NOT NULL DEFAULT 0,
			assigned_by INTEGER NULL,
			assigned_at DATETIME NOT NULL,
			notes TEXT NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			deleted_at DATETIME NULL
		);` + slice2RedeemCodesTestDDL)
	require.NoError(t, err)

	ctx := context.Background()

	proxyRepo := newProxyRepositoryWithSQL(client, db)
	p1 := &service.Proxy{
		Name: "proxy-alpha", Protocol: "http", Host: "198.51.100.1", Port: 8080, Status: service.StatusActive,
	}
	require.NoError(t, proxyRepo.Create(ctx, p1))
	p2 := &service.Proxy{
		Name: "proxy-beta", Protocol: "http", Host: "198.51.100.2", Port: 8080, Status: service.StatusActive,
	}
	require.NoError(t, proxyRepo.Create(ctx, p2))

	accountRepo := newAccountRepositoryWithSQL(client, db, nil)
	require.NoError(t, accountRepo.Create(ctx, &service.Account{
		Name:        "acc-1",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeOAuth,
		Credentials: map[string]any{},
		Extra:       map[string]any{},
		ProxyID:     &p2.ID,
		Status:      service.StatusActive,
		Schedulable: true,
	}))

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
	groupRepo := newGroupRepositoryWithSQL(client, db)
	g := &service.Group{
		Name:             "wave4-group",
		Platform:         service.PlatformOpenAI,
		Status:           service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard,
		RateMultiplier:   1.0,
	}
	require.NoError(t, groupRepo.Create(ctx, g))

	redeemRepo := NewRedeemCodeRepository(client)
	require.NoError(t, redeemRepo.Create(ctx, &service.RedeemCode{
		Type:       service.RedeemTypeBalance,
		Value:      10,
		Status:     service.StatusUnused,
		CodeHash:   "hash-wave4-1",
		CodePrefix: "W4-1",
	}))

	codes, codePage, err := redeemRepo.ListWithFilters(ctx, pagination.PaginationParams{Page: 1, PageSize: 10}, service.RedeemTypeBalance, service.StatusUnused, "")
	require.NoError(t, err)
	require.Equal(t, int64(1), codePage.Total)
	require.Len(t, codes, 1)

	subRepo := NewUserSubscriptionRepository(client)
	require.NoError(t, subRepo.Create(ctx, &service.UserSubscription{
		UserID:    u.ID,
		GroupID:   g.ID,
		Status:    service.SubscriptionStatusActive,
		StartsAt:  time.Now().Add(-time.Hour),
		ExpiresAt: time.Now().Add(24 * time.Hour),
	}))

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
