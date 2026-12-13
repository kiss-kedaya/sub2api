package repository

import (
	"context"
	"database/sql"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	_ "modernc.org/sqlite"
)

func TestAPIKeyRepository_BatchUpdateLastUsedUsesOnePostgresStatement(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	repo := &apiKeyRepository{sql: db}
	updates := map[int64]time.Time{
		22: time.Date(2026, 9, 3, 12, 0, 0, 0, time.UTC),
		11: time.Date(2026, 9, 3, 12, 0, 1, 0, time.UTC),
	}
	expectation := mock.ExpectExec(regexp.QuoteMeta("UPDATE api_keys AS k"))
	expectation.WithArgs(sqlmock.AnyArg(), sqlmock.AnyArg())
	expectation.WillReturnResult(sqlmock.NewResult(0, 2))
	require.NoError(t, repo.BatchUpdateLastUsed(context.Background(), updates))
	require.NoError(t, mock.ExpectationsWereMet())
}

func newAPIKeyRepoSQLite(t *testing.T) (*apiKeyRepository, *dbent.Client) {
	t.Helper()

	db, err := sql.Open("sqlite", "file:api_key_repo_last_used?mode=memory&cache=shared")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)

	drv := entsql.OpenDB(dialect.SQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })
	require.NoError(t, service.EnsureCoreHubSQLiteTables(context.Background(), db))

	// api_key_hashes 是 326 迁移新增的原生 DDL 表，enttest 只建 schema 里的表，
	// 这里用 SQLite 兼容的列类型补一份，保证创建/轮换/删除的双写路径可测。
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS api_key_hashes (
		api_key_id INTEGER PRIMARY KEY,
		key_hash   TEXT NOT NULL UNIQUE,
		key_prefix TEXT NOT NULL,
		created_at TIMESTAMP NOT NULL,
		updated_at TIMESTAMP NOT NULL
	)`)
	require.NoError(t, err)

	// api_key_secrets（迁移 335）同样是原生 DDL 表：轮换 / 删除要在同一事务里
	// 丢弃浏览器端封存的密文，SQLite 单测补一份等价表结构。
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS api_key_secrets (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		api_key_id INTEGER NOT NULL UNIQUE,
		user_id INTEGER NOT NULL,
		version INTEGER NOT NULL DEFAULT 1,
		kdf TEXT NOT NULL,
		sealed TEXT NOT NULL,
		auth_factor TEXT,
		created_at TIMESTAMP NOT NULL,
		updated_at TIMESTAMP NOT NULL
	)`)
	require.NoError(t, err)

	// usage_logs 与 user_allowed_groups 已迁移出 Ent schema，SQLite 单测补等价表结构。
	_, err = db.Exec(`CREATE TABLE IF NOT EXISTS usage_logs (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		user_id INTEGER NOT NULL,
		api_key_id INTEGER NOT NULL,
		account_id INTEGER NOT NULL,
		request_id TEXT NOT NULL,
		model TEXT NOT NULL,
		ip_address TEXT NULL,
		created_at TIMESTAMP NOT NULL
	);
	CREATE TABLE IF NOT EXISTS user_allowed_groups (
		user_id INTEGER NOT NULL,
		group_id INTEGER NOT NULL,
		created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
		PRIMARY KEY (user_id, group_id)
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
	)`)
	require.NoError(t, err)

	return &apiKeyRepository{client: client, sql: db}, client
}

func mustCreateAPIKeyRepoUser(t *testing.T, ctx context.Context, client *dbent.Client, email string) *service.User {
	t.Helper()
	u, err := client.User.Create().
		SetEmail(email).
		SetPasswordHash("test-password-hash").
		SetRole(service.RoleUser).
		SetStatus(service.StatusActive).
		Save(ctx)
	require.NoError(t, err)
	return userEntityToService(u)
}

func mustCreateAPIKeyRepoAccount(t *testing.T, ctx context.Context, client *dbent.Client, name string) int64 {
	t.Helper()
	now := time.Now().UTC()
	var id int64
	require.NoError(t, scanSingleRow(
		ctx,
		client,
		`INSERT INTO accounts (name, platform, type, status, credentials, created_at, updated_at) VALUES ($1, $2, $3, $4, $5, $6, $7) RETURNING id`,
		[]any{name, service.PlatformOpenAI, service.AccountTypeAPIKey, service.StatusActive, `{"api_key":"sk-test"}`, now, now},
		&id,
	))
	return id
}

func mustCreateAPIKeyRepoUsageLog(t *testing.T, ctx context.Context, client *dbent.Client, userID, apiKeyID, accountID int64, requestID string, createdAt time.Time, ipAddress *string) {
	t.Helper()
	var ip any
	if ipAddress != nil {
		ip = *ipAddress
	}
	_, err := client.ExecContext(
		ctx,
		`INSERT INTO usage_logs (user_id, api_key_id, account_id, request_id, model, ip_address, created_at) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		userID, apiKeyID, accountID, requestID, "gpt-5", ip, createdAt,
	)
	require.NoError(t, err)
}

func TestAPIKeyRepositoryListByUserIDAttachesLastUsedIP(t *testing.T) {
	repo, client := newAPIKeyRepoSQLite(t)
	ctx := context.Background()
	user := mustCreateAPIKeyRepoUser(t, ctx, client, "list-last-used-ip@test.com")
	accountID := mustCreateAPIKeyRepoAccount(t, ctx, client, "acc-list-last-used-ip")

	withLogs := &service.APIKey{
		UserID: user.ID,
		Key:    "sk-demo-list-last-used-ip-logs",
		Name:   "With Logs",
		Status: service.StatusActive,
	}
	emptyOnly := &service.APIKey{
		UserID: user.ID,
		Key:    "sk-demo-list-last-used-ip-empty",
		Name:   "Empty Only",
		Status: service.StatusActive,
	}
	noLogs := &service.APIKey{
		UserID: user.ID,
		Key:    "sk-demo-list-last-used-ip-none",
		Name:   "No Logs",
		Status: service.StatusActive,
	}
	require.NoError(t, repo.Create(ctx, withLogs))
	require.NoError(t, repo.Create(ctx, emptyOnly))
	require.NoError(t, repo.Create(ctx, noLogs))

	olderIP := "198.51.100.10"
	newerEmptyIP := ""
	newestIP := "203.0.113.20"
	base := time.Now().UTC().Add(-3 * time.Hour).Truncate(time.Second)
	mustCreateAPIKeyRepoUsageLog(t, ctx, client, user.ID, withLogs.ID, accountID, "req-last-ip-older", base, &olderIP)
	mustCreateAPIKeyRepoUsageLog(t, ctx, client, user.ID, withLogs.ID, accountID, "req-last-ip-empty", base.Add(time.Hour), &newerEmptyIP)
	mustCreateAPIKeyRepoUsageLog(t, ctx, client, user.ID, withLogs.ID, accountID, "req-last-ip-newest", base.Add(2*time.Hour), &newestIP)
	mustCreateAPIKeyRepoUsageLog(t, ctx, client, user.ID, emptyOnly.ID, accountID, "req-empty-ip", base.Add(3*time.Hour), &newerEmptyIP)

	keys, _, err := repo.ListByUserID(ctx, user.ID, pagination.PaginationParams{Page: 1, PageSize: 10}, service.APIKeyListFilters{})
	require.NoError(t, err)

	byID := make(map[int64]service.APIKey, len(keys))
	for _, key := range keys {
		byID[key.ID] = key
	}
	require.NotNil(t, byID[withLogs.ID].LastUsedIP)
	require.Equal(t, newestIP, *byID[withLogs.ID].LastUsedIP)
	require.Nil(t, byID[emptyOnly.ID].LastUsedIP)
	require.Nil(t, byID[noLogs.ID].LastUsedIP)
}

func TestLatestUsageLogIPsQueryPostgresUsesPerKeyLateralLookup(t *testing.T) {
	query, args := latestUsageLogIPsQuery([]int64{11, 22}, dialect.Postgres)
	normalizedQuery := strings.Join(strings.Fields(query), " ")

	require.Contains(t, normalizedQuery, "FROM unnest($1::bigint[]) AS requested(api_key_id)")
	require.Contains(t, normalizedQuery, "CROSS JOIN LATERAL")
	require.Contains(t, normalizedQuery, "WHERE ul.api_key_id = requested.api_key_id")
	require.Contains(t, normalizedQuery, "AND ul.ip_address IS NOT NULL")
	require.Contains(t, normalizedQuery, "AND ul.ip_address <> ''")
	require.Contains(t, normalizedQuery, "ORDER BY ul.created_at DESC, ul.id DESC LIMIT 1")
	require.NotContains(t, normalizedQuery, "ROW_NUMBER")
	require.Len(t, args, 1)
}

func TestAPIKeyRepository_CreateWithLastUsedAt(t *testing.T) {
	repo, client := newAPIKeyRepoSQLite(t)
	ctx := context.Background()
	user := mustCreateAPIKeyRepoUser(t, ctx, client, "create-last-used@test.com")

	lastUsed := time.Now().UTC().Add(-time.Hour).Truncate(time.Second)
	key := &service.APIKey{
		UserID:     user.ID,
		Key:        "sk-create-last-used",
		Name:       "CreateWithLastUsed",
		Status:     service.StatusActive,
		LastUsedAt: &lastUsed,
	}

	require.NoError(t, repo.Create(ctx, key))
	require.NotNil(t, key.LastUsedAt)
	require.WithinDuration(t, lastUsed, *key.LastUsedAt, time.Second)

	got, err := repo.GetByID(ctx, key.ID)
	require.NoError(t, err)
	require.NotNil(t, got.LastUsedAt)
	require.WithinDuration(t, lastUsed, *got.LastUsedAt, time.Second)
}

func TestAPIKeyRepository_UpdateLastUsed(t *testing.T) {
	repo, client := newAPIKeyRepoSQLite(t)
	ctx := context.Background()
	user := mustCreateAPIKeyRepoUser(t, ctx, client, "update-last-used@test.com")

	key := &service.APIKey{
		UserID: user.ID,
		Key:    "sk-update-last-used",
		Name:   "UpdateLastUsed",
		Status: service.StatusActive,
	}
	require.NoError(t, repo.Create(ctx, key))

	before, err := repo.GetByID(ctx, key.ID)
	require.NoError(t, err)
	require.Nil(t, before.LastUsedAt)

	target := time.Now().UTC().Add(2 * time.Minute).Truncate(time.Second)
	require.NoError(t, repo.UpdateLastUsed(ctx, key.ID, target))

	after, err := repo.GetByID(ctx, key.ID)
	require.NoError(t, err)
	require.NotNil(t, after.LastUsedAt)
	require.WithinDuration(t, target, *after.LastUsedAt, time.Second)
	require.WithinDuration(t, target, after.UpdatedAt, time.Second)
}

func TestAPIKeyRepository_UpdateLastUsedDeletedKey(t *testing.T) {
	repo, client := newAPIKeyRepoSQLite(t)
	ctx := context.Background()
	user := mustCreateAPIKeyRepoUser(t, ctx, client, "deleted-last-used@test.com")

	key := &service.APIKey{
		UserID: user.ID,
		Key:    "sk-demo-update-last-used-deleted",
		Name:   "UpdateLastUsedDeleted",
		Status: service.StatusActive,
	}
	require.NoError(t, repo.Create(ctx, key))
	require.NoError(t, repo.Delete(ctx, key.ID))

	err := repo.UpdateLastUsed(ctx, key.ID, time.Now().UTC())
	require.ErrorIs(t, err, service.ErrAPIKeyNotFound)
}

func TestAPIKeyRepository_UpdateLastUsedDBError(t *testing.T) {
	repo, client := newAPIKeyRepoSQLite(t)
	ctx := context.Background()
	user := mustCreateAPIKeyRepoUser(t, ctx, client, "db-error-last-used@test.com")

	key := &service.APIKey{
		UserID: user.ID,
		Key:    "sk-demo-update-last-used-db-error",
		Name:   "UpdateLastUsedDBError",
		Status: service.StatusActive,
	}
	require.NoError(t, repo.Create(ctx, key))

	require.NoError(t, client.Close())
	err := repo.UpdateLastUsed(ctx, key.ID, time.Now().UTC())
	require.Error(t, err)
}

func TestAPIKeyRepository_CreateDuplicateKey(t *testing.T) {
	repo, client := newAPIKeyRepoSQLite(t)
	ctx := context.Background()
	user := mustCreateAPIKeyRepoUser(t, ctx, client, "duplicate-key@test.com")

	first := &service.APIKey{
		UserID: user.ID,
		Key:    "sk-duplicate",
		Name:   "first",
		Status: service.StatusActive,
	}
	second := &service.APIKey{
		UserID: user.ID,
		Key:    "sk-duplicate",
		Name:   "second",
		Status: service.StatusActive,
	}

	require.NoError(t, repo.Create(ctx, first))
	err := repo.Create(ctx, second)
	require.ErrorIs(t, err, service.ErrAPIKeyExists)
}
