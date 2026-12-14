//go:build unit

package repository

import (
	"context"
	"database/sql"
	"fmt"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/model"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
	"strings"
	"testing"
	"time"
)

func newEntSlice2SQLiteClient(t *testing.T, ddl string) (*dbent.Client, *sql.DB) {
	t.Helper()
	name := strings.NewReplacer("/", "_", " ", "_").Replace(t.Name())
	dsn := fmt.Sprintf("file:%s_%d?mode=memory&cache=shared&_fk=1", name, time.Now().UnixNano())
	db, err := sql.Open("sqlite", dsn)
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)

	drv := dbent.OpenDB(dbent.DialectSQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })
	require.NoError(t, service.EnsureAuthIdentitySQLiteTables(context.Background(), db))
	require.NoError(t, service.EnsureCoreHubSQLiteTables(context.Background(), db))

	if strings.TrimSpace(ddl) != "" {
		_, err = db.Exec(ddl)
		require.NoError(t, err)
	}
	return client, db
}

func TestErrorPassthroughRepository_SQL(t *testing.T) {
	client, _ := newEntSlice2SQLiteClient(t, `
		CREATE TABLE error_passthrough_rules (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			name TEXT NOT NULL,
			enabled BOOLEAN NOT NULL DEFAULT TRUE,
			priority INTEGER NOT NULL DEFAULT 0,
			error_codes TEXT NULL,
			keywords TEXT NULL,
			match_mode TEXT NOT NULL DEFAULT 'any',
			platforms TEXT NULL,
			passthrough_code BOOLEAN NOT NULL DEFAULT TRUE,
			response_code INTEGER NULL,
			passthrough_body BOOLEAN NOT NULL DEFAULT TRUE,
			custom_message TEXT NULL,
			skip_monitoring BOOLEAN NOT NULL DEFAULT FALSE,
			description TEXT NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		);
	`)
	ctx := context.Background()
	repo := NewErrorPassthroughRepository(client)

	missing, err := repo.GetByID(ctx, 999)
	require.NoError(t, err)
	require.Nil(t, missing)

	respCode := 429
	customMsg := "slow down"
	desc := "rate limit passthrough"
	created, err := repo.Create(ctx, &model.ErrorPassthroughRule{
		Name:            "rule-z",
		Enabled:         true,
		Priority:        20,
		ErrorCodes:      []int{429, 503},
		Keywords:        []string{"rate_limit", "overloaded"},
		MatchMode:       "all",
		Platforms:       []string{"anthropic", "openai"},
		PassthroughCode: false,
		ResponseCode:    &respCode,
		PassthroughBody: false,
		CustomMessage:   &customMsg,
		SkipMonitoring:  true,
		Description:     &desc,
	})
	require.NoError(t, err)
	require.NotZero(t, created.ID)
	require.Equal(t, []int{429, 503}, created.ErrorCodes)
	require.Equal(t, []string{"rate_limit", "overloaded"}, created.Keywords)
	require.Equal(t, []string{"anthropic", "openai"}, created.Platforms)
	require.NotNil(t, created.ResponseCode)
	require.Equal(t, 429, *created.ResponseCode)

	_, err = repo.Create(ctx, &model.ErrorPassthroughRule{
		Name:      "rule-a",
		Enabled:   false,
		Priority:  5,
		MatchMode: "any",
	})
	require.NoError(t, err)

	list, err := repo.List(ctx)
	require.NoError(t, err)
	require.Len(t, list, 2)
	require.Equal(t, "rule-a", list[0].Name)
	require.Equal(t, "rule-z", list[1].Name)

	created.Enabled = false
	created.ErrorCodes = nil
	created.ResponseCode = nil
	created.CustomMessage = nil
	updated, err := repo.Update(ctx, created)
	require.NoError(t, err)
	require.False(t, updated.Enabled)
	require.Empty(t, updated.ErrorCodes)
	require.Nil(t, updated.ResponseCode)
	require.Nil(t, updated.CustomMessage)

	require.NoError(t, repo.Delete(ctx, created.ID))
	require.Error(t, repo.Delete(ctx, created.ID))
}

func TestSettingRepository_SQL(t *testing.T) {
	client, db := newEntSlice2SQLiteClient(t, `
		CREATE TABLE settings (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			key TEXT NOT NULL UNIQUE,
			value TEXT NOT NULL DEFAULT '',
			updated_at DATETIME NOT NULL
		);
	`)
	ctx := context.Background()
	repo, ok := NewSettingRepository(client).(*settingRepository)
	require.True(t, ok)

	_, err := repo.GetValue(ctx, "missing_key")
	require.ErrorIs(t, err, service.ErrSettingNotFound)

	require.NoError(t, repo.Set(ctx, "site_name", "Sub2API"))
	val, err := repo.GetValue(ctx, "site_name")
	require.NoError(t, err)
	require.Equal(t, "Sub2API", val)

	require.NoError(t, repo.SetMultiple(ctx, map[string]string{
		"site_name":     "Kedaya",
		"site_subtitle": "Fast Gateway",
	}))
	multi, err := repo.GetMultiple(ctx, []string{"site_name", "site_subtitle", "unknown"})
	require.NoError(t, err)
	require.Equal(t, map[string]string{
		"site_name":     "Kedaya",
		"site_subtitle": "Fast Gateway",
	}, multi)

	// Non-config runtime ledger prefix must be excluded from GetAll and prunable.
	prefixes := service.NonConfigSettingKeyPrefixes()
	require.NotEmpty(t, prefixes)
	ledgerPrefix := prefixes[0]
	ledgerKeyOld := ledgerPrefix + "old_entry"
	ledgerKeyNew := ledgerPrefix + "new_entry"
	require.NoError(t, repo.Set(ctx, ledgerKeyOld, "old"))
	require.NoError(t, repo.Set(ctx, ledgerKeyNew, "new"))

	all, err := repo.GetAll(ctx)
	require.NoError(t, err)
	require.Equal(t, "Kedaya", all["site_name"])
	require.NotContains(t, all, ledgerKeyOld)
	require.NotContains(t, all, ledgerKeyNew)

	// Backdate old ledger entry and verify PruneExpiredByKeyPrefix.
	oldTime := time.Now().UTC().Add(-48 * time.Hour)
	_, err = db.ExecContext(ctx, `UPDATE settings SET updated_at = $1 WHERE key = $2`, oldTime, ledgerKeyOld)
	require.NoError(t, err)
	pruned, err := repo.PruneExpiredByKeyPrefix(ctx, ledgerPrefix, time.Now().UTC().Add(-24*time.Hour), 10)
	require.NoError(t, err)
	require.Equal(t, int64(1), pruned)
	_, err = repo.GetValue(ctx, ledgerKeyOld)
	require.ErrorIs(t, err, service.ErrSettingNotFound)
	_, err = repo.GetValue(ctx, ledgerKeyNew)
	require.NoError(t, err)

	// Non-ledger prefix must be rejected by PruneExpiredByKeyPrefix.
	_, err = repo.PruneExpiredByKeyPrefix(ctx, "site_", time.Now().UTC(), 10)
	require.Error(t, err)

	// CompareAndSwapValue: create-if-absent, mismatch, and update.
	swapped, err := repo.CompareAndSwapValue(ctx, "cas_key", nil, "v1")
	require.NoError(t, err)
	require.True(t, swapped)
	swapped, err = repo.CompareAndSwapValue(ctx, "cas_key", nil, "v2")
	require.NoError(t, err)
	require.False(t, swapped)
	wrong := "wrong"
	swapped, err = repo.CompareAndSwapValue(ctx, "cas_key", &wrong, "v2")
	require.NoError(t, err)
	require.False(t, swapped)
	v1 := "v1"
	swapped, err = repo.CompareAndSwapValue(ctx, "cas_key", &v1, "v2")
	require.NoError(t, err)
	require.True(t, swapped)
	gotCAS, err := repo.GetValue(ctx, "cas_key")
	require.NoError(t, err)
	require.Equal(t, "v2", gotCAS)

	require.NoError(t, repo.Delete(ctx, "cas_key"))
	_, err = repo.GetValue(ctx, "cas_key")
	require.ErrorIs(t, err, service.ErrSettingNotFound)

	// Simple-mode admin concurrency upgrade writes marker and runs idempotently.
	adminUser, err := service.CreateUserSQL(ctx, client, &service.User{Email: "simple-admin@example.com", PasswordHash: "hash", Role: service.RoleAdmin, Concurrency: simpleModeLegacyAdminConcurrency})
	require.NoError(t, err)
	require.NoError(t, ensureSimpleModeAdminConcurrency(ctx, client))
	reloadedAdmin, err := service.GetUserByIDSQL(ctx, client, adminUser.ID)
	require.NoError(t, err)
	require.Equal(t, simpleModeTargetAdminConcurrency, reloadedAdmin.Concurrency)
	// Second run is a no-op because marker exists.
	_, err = client.ExecContext(ctx, `UPDATE users SET concurrency = $1, updated_at = $2 WHERE id = $3`, simpleModeLegacyAdminConcurrency, time.Now().UTC(), adminUser.ID)
	require.NoError(t, err)
	require.NoError(t, ensureSimpleModeAdminConcurrency(ctx, client))
	reloadedAdmin, err = service.GetUserByIDSQL(ctx, client, adminUser.ID)
	require.NoError(t, err)
	require.Equal(t, simpleModeLegacyAdminConcurrency, reloadedAdmin.Concurrency)
}

func TestProxyRepository_SQL(t *testing.T) {
	client, db := newEntSlice2SQLiteClient(t, `
		CREATE TABLE proxies (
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
			subsite_id INTEGER NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			deleted_at DATETIME NULL
		);
	`)
	ctx := context.Background()
	repo := newProxyRepositoryWithSQL(client, db)

	// Long managed-encrypted password (139 bytes) + 100-rune CJK name round-trip.
	longEncPassword := "enc:managed:v1:" + strings.Repeat("a", 124)
	cjkName := strings.Repeat("代", 33)
	p1 := &service.Proxy{
		Name:     cjkName,
		Protocol: "socks5",
		Host:     "192.0.2.10",
		Port:     1080,
		Username: "proxy-user",
		Password: longEncPassword,
		Status:   service.StatusActive,
	}
	require.NoError(t, repo.Create(ctx, p1))
	require.NotZero(t, p1.ID)

	got, err := repo.GetByID(ctx, p1.ID)
	require.NoError(t, err)
	require.Equal(t, cjkName, got.Name)
	require.Equal(t, longEncPassword, got.Password)

	exists, err := repo.ExistsByHostPortAuth(ctx, "192.0.2.10", 1080, "proxy-user", longEncPassword)
	require.NoError(t, err)
	require.True(t, exists)
	exists, err = repo.ExistsByHostPortAuth(ctx, "192.0.2.10", 1080, "proxy-user", "wrong-pass")
	require.NoError(t, err)
	require.False(t, exists)

	// Batch lookup & search options (port / name / host).
	p2 := &service.Proxy{
		Name:     "tokyo-edge",
		Protocol: "http",
		Host:     "192.0.2.20",
		Port:     8088,
		Status:   service.StatusActive,
	}
	require.NoError(t, repo.Create(ctx, p2))

	byIDs, err := loadProxiesByIDs(ctx, client, []int64{p1.ID, p2.ID, 999999})
	require.NoError(t, err)
	require.Len(t, byIDs, 2)
	require.Equal(t, "tokyo-edge", byIDs[p2.ID].Name)

	opts, pag, err := repo.ListOptions(ctx, pagination.PaginationParams{Page: 1, PageSize: 10}, "8088")
	require.NoError(t, err)
	require.Equal(t, int64(1), pag.Total)
	require.Len(t, opts, 1)
	require.Equal(t, p2.ID, opts[0].ID)

	sampled, total, err := repo.SampleOptions(ctx, "tokyo")
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, sampled, 1)
	require.Empty(t, sampled[0].Password)

	// Soft-delete hides row from GetByID & ExistsByHostPortAuth.
	require.NoError(t, repo.Delete(ctx, p1.ID))
	_, err = repo.GetByID(ctx, p1.ID)
	require.ErrorIs(t, err, service.ErrProxyNotFound)
	exists, err = repo.ExistsByHostPortAuth(ctx, "192.0.2.10", 1080, "proxy-user", longEncPassword)
	require.NoError(t, err)
	require.False(t, exists)
}

func TestUserSubscriptionRepository_SQL(t *testing.T) {
	client, _ := newEntSlice2SQLiteClient(t, `
		CREATE TABLE user_subscriptions (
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
		);
	`)
	ctx := context.Background()
	repo, ok := NewUserSubscriptionRepository(client).(*userSubscriptionRepository)
	require.True(t, ok)

	groupRepo := newGroupRepositoryWithSQL(client, nil)
	u, err := service.CreateUserSQL(ctx, client, &service.User{Email: "sub-slice2@example.com", PasswordHash: "hash"})
	require.NoError(t, err)
	g1 := &service.Group{Name: "sub-g1", Platform: service.PlatformAnthropic, Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard, RateMultiplier: 1.0}
	require.NoError(t, groupRepo.Create(ctx, g1))
	g2 := &service.Group{Name: "sub-g2", Platform: service.PlatformOpenAI, Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard, RateMultiplier: 1.0}
	require.NoError(t, groupRepo.Create(ctx, g2))

	now := time.Now().UTC().Truncate(time.Second)
	activeSub := &service.UserSubscription{
		UserID:    u.ID,
		GroupID:   g1.ID,
		StartsAt:  now.Add(-time.Hour),
		ExpiresAt: now.Add(24 * time.Hour),
		Status:    service.SubscriptionStatusActive,
		Notes:     "active-sub",
	}
	require.NoError(t, repo.Create(ctx, activeSub))
	require.NotZero(t, activeSub.ID)

	expiredSub := &service.UserSubscription{
		UserID:    u.ID,
		GroupID:   g2.ID,
		StartsAt:  now.Add(-48 * time.Hour),
		ExpiresAt: now.Add(-time.Hour),
		Status:    service.SubscriptionStatusActive,
		Notes:     "expired-sub",
	}
	require.NoError(t, repo.Create(ctx, expiredSub))

	// IncrementUsage + ActivateWindows + CAS ResetDailyUsage.
	require.NoError(t, repo.IncrementUsage(ctx, activeSub.ID, 2.5))
	dailyStart := now.Add(-2 * time.Hour)
	require.NoError(t, repo.ActivateWindows(ctx, activeSub.ID, dailyStart, now))
	got, err := repo.GetByID(ctx, activeSub.ID)
	require.NoError(t, err)
	require.InDelta(t, 2.5, got.DailyUsageUSD, 1e-6)
	require.NotNil(t, got.DailyWindowStart)

	nextReset := now.Add(time.Hour)
	require.NoError(t, repo.ResetDailyUsage(ctx, activeSub.ID, got.DailyWindowStart, nextReset))
	got, err = repo.GetByID(ctx, activeSub.ID)
	require.NoError(t, err)
	require.InDelta(t, 0.0, got.DailyUsageUSD, 1e-6)

	// ListActiveGroupIDsByUserIDs excludes past-expiry subscriptions.
	activeGroups, err := repo.ListActiveGroupIDsByUserIDs(ctx, []int64{u.ID})
	require.NoError(t, err)
	require.Equal(t, map[int64]struct{}{g1.ID: {}}, activeGroups[u.ID])

	// BatchUpdateExpiredStatus marks expiredSub as expired.
	affected, err := repo.BatchUpdateExpiredStatus(ctx)
	require.NoError(t, err)
	require.Equal(t, int64(1), affected)

	// Soft-delete, GetByIDIncludeDeleted, List(revoked), and Restore.
	require.NoError(t, repo.Delete(ctx, activeSub.ID))
	_, err = repo.GetByID(ctx, activeSub.ID)
	require.ErrorIs(t, err, service.ErrSubscriptionNotFound)

	inclDel, err := repo.GetByIDIncludeDeleted(ctx, activeSub.ID)
	require.NoError(t, err)
	require.NotNil(t, inclDel.DeletedAt)
	require.Equal(t, service.SubscriptionStatusActive, inclDel.Status)

	revokedList, pag, err := repo.List(ctx, pagination.PaginationParams{Page: 1, PageSize: 10}, nil, nil, service.SubscriptionStatusRevoked, "", "", "")
	require.NoError(t, err)
	require.Equal(t, int64(1), pag.Total)
	require.Len(t, revokedList, 1)
	require.Equal(t, service.SubscriptionStatusRevoked, revokedList[0].Status)

	restored, err := repo.Restore(ctx, activeSub.ID, service.SubscriptionStatusActive)
	require.NoError(t, err)
	require.Nil(t, restored.DeletedAt)
	require.Equal(t, service.SubscriptionStatusActive, restored.Status)
}

func TestUserAllowedGroupsAndAccountGroups_SQL(t *testing.T) {
	client, db := newEntSlice2SQLiteClient(t, `
		CREATE TABLE IF NOT EXISTS user_allowed_groups (
			user_id INTEGER NOT NULL,
			group_id INTEGER NOT NULL,
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (user_id, group_id)
		);
		CREATE TABLE IF NOT EXISTS account_groups (
			account_id INTEGER NOT NULL,
			group_id INTEGER NOT NULL,
			priority INTEGER NOT NULL DEFAULT 50,
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (account_id, group_id)
		);
		CREATE TABLE api_key_hashes (
			api_key_id INTEGER PRIMARY KEY,
			key_hash TEXT NOT NULL UNIQUE,
			key_prefix TEXT NOT NULL,
			created_at TIMESTAMP NOT NULL,
			updated_at TIMESTAMP NOT NULL
		);
		CREATE TABLE proxies (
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
			subsite_id INTEGER NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			deleted_at DATETIME NULL
		);
		CREATE TABLE user_subscriptions (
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
		);
	`)
	ctx := context.Background()
	userRepo := newUserRepositoryWithSQL(client, db)
	apiKeyRepo := &apiKeyRepository{client: client, sql: db}
	accountRepo := newAccountRepositoryWithSQL(client, db, nil)
	groupRepo := newGroupRepositoryWithSQL(client, db)

	g1 := &service.Group{Name: "ag-1", Platform: service.PlatformOpenAI, Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard, RateMultiplier: 1.0}
	require.NoError(t, groupRepo.Create(ctx, g1))
	g2 := &service.Group{Name: "ag-2", Platform: service.PlatformOpenAI, Status: service.StatusActive, SubscriptionType: service.SubscriptionTypeStandard, RateMultiplier: 1.0}
	require.NoError(t, groupRepo.Create(ctx, g2))

	// User allowed_groups CRUD + API key auth hydration excluding soft-deleted group.
	u := &service.User{
		Email:         "uag-slice2@example.com",
		Username:      "uag_user",
		PasswordHash:  "hash",
		Role:          service.RoleUser,
		Status:        service.StatusActive,
		AllowedGroups: []int64{g1.ID},
	}
	require.NoError(t, userRepo.Create(ctx, u))
	require.NoError(t, userRepo.AddGroupToAllowedGroups(ctx, u.ID, g2.ID))

	keyPlain := "tok-slice2-auth-check"
	apiKey := &service.APIKey{
		UserID: u.ID,
		Key:    keyPlain,
		Name:   "slice2-key",
		Status: service.StatusActive,
	}
	require.NoError(t, apiKeyRepo.Create(ctx, apiKey))

	// Soft-delete g2 and confirm GetByKeyForAuth returns only non-deleted g1.
	_, err := softDeleteGroups(ctx, client, "id = $1", g2.ID)
	require.NoError(t, err)
	authKey, err := apiKeyRepo.GetByKeyForAuth(ctx, keyPlain)
	require.NoError(t, err)
	require.NotNil(t, authKey.User)
	require.Equal(t, []int64{g1.ID}, authKey.User.AllowedGroups)

	require.NoError(t, userRepo.RemoveGroupFromUserAllowedGroups(ctx, u.ID, g1.ID))
	removed, err := userRepo.RemoveGroupFromAllowedGroups(ctx, g2.ID)
	require.NoError(t, err)
	require.Equal(t, int64(1), removed)
	reloadedUser, err := userRepo.GetByID(ctx, u.ID)
	require.NoError(t, err)
	require.Empty(t, reloadedUser.AllowedGroups)

	// Account-group bindings + priority ordering + group account count.
	acc1 := &service.Account{
		Name:        "acc-slice2-1",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
	}
	require.NoError(t, accountRepo.Create(ctx, acc1))
	acc2 := &service.Account{
		Name:        "acc-slice2-2",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
	}
	require.NoError(t, accountRepo.Create(ctx, acc2))

	require.NoError(t, insertAccountGroups(ctx, db, []service.AccountGroup{
		{AccountID: acc1.ID, GroupID: g1.ID, Priority: 50},
		{AccountID: acc2.ID, GroupID: g1.ID, Priority: 5},
	}))

	byGroup, err := listAccountGroupsByGroupID(ctx, db, g1.ID)
	require.NoError(t, err)
	require.Len(t, byGroup, 2)
	require.Equal(t, acc2.ID, byGroup[0].AccountID, "lower priority sorts first")
	require.Equal(t, acc1.ID, byGroup[1].AccountID)

	byAccs, err := listAccountGroupsByAccountIDs(ctx, db, []int64{acc1.ID, acc2.ID})
	require.NoError(t, err)
	require.Len(t, byAccs, 2)

	groups, err := accountRepo.GetGroups(ctx, acc1.ID)
	require.NoError(t, err)
	require.Len(t, groups, 1)
	require.Equal(t, g1.ID, groups[0].ID)

	require.NoError(t, accountRepo.RemoveFromGroup(ctx, acc2.ID, g1.ID))
	byGroup, err = listAccountGroupsByGroupID(ctx, db, g1.ID)
	require.NoError(t, err)
	require.Len(t, byGroup, 1)
	require.Equal(t, acc1.ID, byGroup[0].AccountID)

	require.NoError(t, deleteAccountGroupsByGroupID(ctx, db, g1.ID))
	byGroup, err = listAccountGroupsByGroupID(ctx, db, g1.ID)
	require.NoError(t, err)
	require.Empty(t, byGroup)
}
