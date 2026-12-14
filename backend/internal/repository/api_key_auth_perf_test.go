package repository

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/pkg/atrest"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/lib/pq"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func countTopLevelSQLColumns(exprs string) int {
	depth := 0
	count := 1
	for i := 0; i < len(exprs); i++ {
		switch exprs[i] {
		case '(':
			depth++
		case ')':
			depth--
		case ',':
			if depth == 0 {
				count++
			}
		}
	}
	return count
}

func TestGroupAuthLeftJoinColumnsMatchScannerDests(t *testing.T) {
	var gs groupRowScanner
	var aks apiKeyRowScanner
	require.Equal(t, countTopLevelSQLColumns(groupSQLColumns), len(gs.dests()))
	require.Equal(t, countTopLevelSQLColumns(groupAuthLeftJoinColumns), len(gs.dests()))
	require.Equal(t, countTopLevelSQLColumns(apiKeySQLColumns), len(aks.dests()))
	require.Equal(t, countTopLevelSQLColumns(apiKeySQLColumnsAliased), len(aks.dests()))
}

func makeAuthPostgresMockColumns() []string {
	var aks apiKeyRowScanner
	var gs groupRowScanner
	total := len(aks.dests()) + 21 + 1 + len(gs.dests()) + 17 + 3
	cols := make([]string, total)
	for i := range cols {
		cols[i] = "c"
	}
	return cols
}

func makeAuthPostgresMockRow(
	now time.Time,
	akID, userID int64,
	keyHash string,
	groupID any,
	teamID any,
	hasUser bool,
	hasGroup bool,
	routeIDs string,
	allowedIDs string,
	rpmOverride any,
) []any {
	vals := []any{
		// 31 api_keys columns
		akID, now, now,
		userID, nil, keyHash, "ak-test1", "my-key", groupID, teamID, service.StatusActive,
		nil, nil,
		nil, nil, false,
		100.0, 5.0, nil,
		0.0, 0.0, 0.0,
		0.0, 0.0, 0.0,
		nil, nil, nil,
		10, "inherit", true,
		// has_user + 20 user auth columns
		hasUser,
		userID, "u@example.com", "alice", service.StatusActive, service.RoleUser,
		50.0, 5,
		true, false,
		"fixed", nil,
		nil, false,
		200.0, "email", nil, nil,
		60, nil, false,
		// has_group + 85 group columns
		hasGroup,
		int64(9), now, now,
		"g-main", nil, 1.5,
		false, "", "", 1.0,
		false, service.StatusActive, nil,
		service.PlatformOpenAI, service.SubscriptionTypeStandard, service.DailyResetModeCalendar,
		nil, nil, nil, 30,
		false, false,
		false, 1.0,
		nil, nil, nil,
		1.0, 1.0,
		false, 1.0,
		nil, nil, nil, nil,
		nil,
		false, 1.0,
		nil, nil, nil,
		nil, nil,
		nil,
		nil, nil, nil,
		false, nil,
		false, nil, nil,
		nil, false, false, nil,
		0, false, true,
		false, false, true,
		false, false, false,
		nil, nil,
		false, false, "",
		nil, nil, nil,
		120, "", "", nil,
		false, 0.0, 0.0,
		false, false, nil,
		nil, nil,
		// 12 team columns
		teamID, "team-a", service.StatusActive, userID, nil,
		88.0,
		nil, 0.0, nil,
		nil, 0.0, nil,
		// 5 team_member columns
		int64(700), "owner", service.StatusActive, 50.0, 1.0,
		// 3 array/scalar subqueries
		routeIDs, allowedIDs, rpmOverride,
	}
	return vals
}

func TestAPIKeyRepo_GetByKeyForAuthPostgres_SingleQueryPersonalAndTeam(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	repo := &apiKeyRepository{}

	t.Run("personal key loads user group routes allowed_groups and rpm_override in 1 query", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		plaintext := "ak-personal-single-join-test"
		personalHash := service.HashAPIKey(plaintext)
		teamHash := service.HashTeamAPIKey(plaintext)

		rowVals := makeAuthPostgresMockRow(
			now, 42, 7, personalHash, int64(9), nil,
			true, true, "{9,12}", "{9,15}", int64(33),
		)
		driverVals := make([]driverValue, len(rowVals))
		for i, v := range rowVals {
			driverVals[i] = v
		}
		rows := sqlmock.NewRows(makeAuthPostgresMockColumns())
		rows.AddRow(toDriverValues(rowVals)...)

		mock.ExpectQuery(`(?s)FROM api_keys ak.*LEFT JOIN users u.*LEFT JOIN groups g.*LEFT JOIN teams t.*LEFT JOIN team_members tm.*WHERE ak\.deleted_at IS NULL AND ak\.key_hash IN \(\$1, \$2\)`).
			WithArgs(personalHash, teamHash).
			WillReturnRows(rows)

		got, err := repo.getByKeyForAuthPostgres(context.Background(), db, plaintext)
		require.NoError(t, err)
		require.Equal(t, int64(42), got.ID)
		require.Equal(t, personalHash, got.KeyHash)
		require.NotNil(t, got.User)
		require.Equal(t, int64(7), got.User.ID)
		require.Equal(t, []int64{9, 15}, got.User.AllowedGroups)
		require.Equal(t, int64(9), got.User.UserGroupRPMOverrideGroupID)
		require.NotNil(t, got.User.UserGroupRPMOverride)
		require.Equal(t, 33, *got.User.UserGroupRPMOverride)
		require.NotNil(t, got.Group)
		require.Equal(t, int64(9), got.Group.ID)
		require.Equal(t, service.PlatformOpenAI, got.Group.Platform)
		require.Equal(t, []int64{9, 12}, got.RouteGroupIDs)
		require.Nil(t, got.Team)
		require.Nil(t, got.TeamMember)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("team key loads team and member context with nil group", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		plaintext := "ak-team-single-join-test"
		personalHash := service.HashAPIKey(plaintext)
		teamHash := service.HashTeamAPIKey(plaintext)

		rowVals := makeAuthPostgresMockRow(
			now, 55, 8, teamHash, nil, int64(77),
			true, false, "{}", "{}", nil,
		)
		rows := sqlmock.NewRows(makeAuthPostgresMockColumns())
		rows.AddRow(toDriverValues(rowVals)...)

		mock.ExpectQuery(`(?s)FROM api_keys ak.*WHERE ak\.deleted_at IS NULL AND ak\.key_hash IN \(\$1, \$2\)`).
			WithArgs(personalHash, teamHash).
			WillReturnRows(rows)

		got, err := repo.getByKeyForAuthPostgres(context.Background(), db, plaintext)
		require.NoError(t, err)
		require.Equal(t, int64(55), got.ID)
		require.Nil(t, got.Group)
		require.NotNil(t, got.Team)
		require.Equal(t, int64(77), got.Team.ID)
		require.Equal(t, 88.0, got.Team.Balance)
		require.NotNil(t, got.TeamMember)
		require.Equal(t, int64(700), got.TeamMember.ID)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("cross-scope hash mismatch is rejected fail-closed", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		plaintext := "ak-scope-mismatch-test"
		personalHash := service.HashAPIKey(plaintext)
		teamHash := service.HashTeamAPIKey(plaintext)

		// Malformed row: team_id set, but key_hash equals personalHash instead of teamHash.
		rowVals := makeAuthPostgresMockRow(
			now, 56, 8, personalHash, nil, int64(77),
			true, false, "{}", "{}", nil,
		)
		rows := sqlmock.NewRows(makeAuthPostgresMockColumns())
		rows.AddRow(toDriverValues(rowVals)...)

		mock.ExpectQuery(`(?s)FROM api_keys ak.*WHERE ak\.deleted_at IS NULL AND ak\.key_hash IN \(\$1, \$2\)`).
			WithArgs(personalHash, teamHash).
			WillReturnRows(rows)

		_, err = repo.getByKeyForAuthPostgres(context.Background(), db, plaintext)
		require.ErrorIs(t, err, service.ErrAPIKeyNotFound)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("legacy plaintext fallback executes when hash returns no rows", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		plaintext := "ak-legacy-fallback-test"
		personalHash := service.HashAPIKey(plaintext)
		teamHash := service.HashTeamAPIKey(plaintext)

		mock.ExpectQuery(`(?s)WHERE ak\.deleted_at IS NULL AND ak\.key_hash IN \(\$1, \$2\)`).
			WithArgs(personalHash, teamHash).
			WillReturnRows(sqlmock.NewRows(makeAuthPostgresMockColumns()))

		rowVals := makeAuthPostgresMockRow(
			now, 60, 9, "", nil, nil,
			true, false, "{}", "{}", nil,
		)
		rows := sqlmock.NewRows(makeAuthPostgresMockColumns())
		rows.AddRow(toDriverValues(rowVals)...)
		mock.ExpectQuery(`(?s)WHERE ak\.deleted_at IS NULL AND ak\.key = \$1 AND ak\.team_id IS NULL`).
			WithArgs(plaintext).
			WillReturnRows(rows)

		got, err := repo.getByKeyForAuthPostgres(context.Background(), db, plaintext)
		require.NoError(t, err)
		require.Equal(t, int64(60), got.ID)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

type driverValue = any

func toDriverValues(vals []any) []driver.Value {
	out := make([]driver.Value, len(vals))
	for i, v := range vals {
		out[i] = v
	}
	return out
}

func TestAPIKeyRepo_P2Fixes_ClearGroupTxDeleteTxAndUpdateTranslate(t *testing.T) {
	repo, client := newAPIKeyRepoSQLite(t)
	ctx := context.Background()
	user := mustCreateAPIKeyRepoUser(t, ctx, client, "p2-fixes@test.com")

	// Create api_key_group_routes, a group, and an API key with routes.
	_, err := client.ExecContext(ctx, `
		CREATE TABLE IF NOT EXISTS api_key_group_routes (
			api_key_id INTEGER NOT NULL,
			group_id INTEGER NOT NULL,
			position INTEGER NOT NULL,
			PRIMARY KEY (api_key_id, group_id)
		)
	`)
	require.NoError(t, err)
	_, err = client.ExecContext(ctx, `
		INSERT INTO groups (id, name, platform, status, rate_multiplier, subscription_type, daily_reset_mode, created_at, updated_at)
		VALUES (101, 'grp-101', 'openai', 'active', 1.0, 'standard', 'calendar', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)
	`)
	require.NoError(t, err)
	gid := int64(101)
	k1 := &service.APIKey{UserID: user.ID, GroupID: &gid, Key: "ak-test-clear-group-1", Name: "k1", Status: service.StatusActive}
	require.NoError(t, repo.Create(ctx, k1))
	require.NoError(t, repo.ReplaceGroupRoutes(ctx, k1.ID, []int64{101}))

	// ClearGroupIDByGroupID inside a rolled-back tx must roll back BOTH DELETE and UPDATE.
	tx, err := client.Tx(ctx)
	require.NoError(t, err)
	txCtx := dbent.NewTxContext(ctx, tx)
	affected, err := repo.ClearGroupIDByGroupID(txCtx, 101)
	require.NoError(t, err)
	require.Equal(t, int64(1), affected)
	require.NoError(t, tx.Rollback())

	var routeCount int
	require.NoError(t, scanSingleRow(ctx, repo.sql, `SELECT COUNT(*) FROM api_key_group_routes WHERE api_key_id = $1`, []any{k1.ID}, &routeCount))
	require.Equal(t, 1, routeCount, "DELETE api_key_group_routes must participate in caller tx and roll back")

	// Delete wraps soft-delete + hash cleanup + secret cleanup atomically.
	require.NoError(t, repo.Delete(ctx, k1.ID))
	var hashCount int
	require.NoError(t, scanSingleRow(ctx, repo.sql, `SELECT COUNT(*) FROM api_key_hashes WHERE api_key_id = $1`, []any{k1.ID}, &hashCount))
	require.Zero(t, hashCount)

	// updateFields translates unique constraint violations to ErrAPIKeyExists.
	k2 := &service.APIKey{UserID: user.ID, Key: "ak-test-dup-a", Name: "k2", Status: service.StatusActive}
	k3 := &service.APIKey{UserID: user.ID, Key: "ak-test-dup-b", Name: "k3", Status: service.StatusActive}
	require.NoError(t, repo.Create(ctx, k2))
	require.NoError(t, repo.Create(ctx, k3))
	k3.Key = k2.Key
	k3.KeyHash = service.HashAPIKey(k2.Key)
	err = repo.Update(ctx, k3, service.APIKeyUpdateFields{Key: true})
	require.ErrorIs(t, err, service.ErrAPIKeyExists)
}

func TestGroupRepository_ListSubsiteOnlyFlagsByIDs(t *testing.T) {
	_, client := newAPIKeyRepoSQLite(t)
	ctx := context.Background()

	_, err := client.ExecContext(ctx, `
		INSERT INTO groups (id, name, platform, status, rate_multiplier, subscription_type, daily_reset_mode, subsite_only, created_at, updated_at)
		VALUES
			(201, 'main-grp', 'openai', 'active', 1.0, 'standard', 'calendar', false, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP),
			(202, 'sub-grp', 'openai', 'active', 1.0, 'standard', 'calendar', true, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP),
			(203, 'del-grp', 'openai', 'active', 1.0, 'standard', 'calendar', true, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)
	`)
	require.NoError(t, err)
	_, err = client.ExecContext(ctx, `UPDATE groups SET deleted_at = CURRENT_TIMESTAMP WHERE id = 203`)
	require.NoError(t, err)

	gRepo := &groupRepository{client: client}
	flags, err := gRepo.ListSubsiteOnlyFlagsByIDs(ctx, []int64{201, 202, 203, 999, 202})
	require.NoError(t, err)
	require.Equal(t, map[int64]bool{201: false, 202: true}, flags)
}

func TestAPIKeyCache_MGetAuthCacheAndPipelineFallback(t *testing.T) {
	mini := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mini.Addr()})
	t.Cleanup(func() { _ = rdb.Close() })

	cache := &apiKeyCache{rdb: rdb}
	ctx := context.Background()

	pEntry := &service.APIKeyAuthCacheEntry{
		Snapshot: &service.APIKeyAuthSnapshot{Version: service.APIKeyAuthCacheSchemaVersion, APIKeyID: 11},
	}
	tid := int64(5)
	tEntry := &service.APIKeyAuthCacheEntry{
		Snapshot: &service.APIKeyAuthSnapshot{Version: service.APIKeyAuthCacheSchemaVersion, APIKeyID: 22, TeamID: &tid},
	}

	// Both miss
	gotP, gotT, err := cache.MGetAuthCache(ctx, "pk1", "tk1")
	require.NoError(t, err)
	require.Nil(t, gotP)
	require.Nil(t, gotT)

	// Only team hit
	require.NoError(t, cache.SetAuthCache(ctx, "tk1", tEntry, time.Minute))
	gotP, gotT, err = cache.MGetAuthCache(ctx, "pk1", "tk1")
	require.NoError(t, err)
	require.Nil(t, gotP)
	require.NotNil(t, gotT)
	require.Equal(t, int64(22), gotT.Snapshot.APIKeyID)

	// Both present (MGET & Pipeline fallback parity)
	require.NoError(t, cache.SetAuthCache(ctx, "pk1", pEntry, time.Minute))
	gotP, gotT, err = cache.MGetAuthCache(ctx, "pk1", "tk1")
	require.NoError(t, err)
	require.Equal(t, int64(11), gotP.Snapshot.APIKeyID)
	require.Equal(t, int64(22), gotT.Snapshot.APIKeyID)

	cache.disableMGet.Store(true)
	gotP2, gotT2, err := cache.MGetAuthCache(ctx, "pk1", "tk1")
	require.NoError(t, err)
	require.Equal(t, int64(11), gotP2.Snapshot.APIKeyID)
	require.Equal(t, int64(22), gotT2.Snapshot.APIKeyID)
}

func TestAccountCredentialsFromRawBytes_SealedFastPathAndPlaintextOverride(t *testing.T) {
	key, err := atrest.New(strings.Repeat("a", 64))
	require.NoError(t, err)
	atrest.Configure(key)
	atrest.SetSealingEnabled(true)
	t.Cleanup(atrest.Reset)

	secretCreds := map[string]any{"api_key": "tok-secret-val", "base_url": "https://api.example.com"}
	cipher, err := credentialsCipherForStorage(secretCreds)
	require.NoError(t, err)
	require.NotEmpty(t, cipher)

	// Sealed JSON fast path decrypts cipher directly without unmarshaling full map.
	sealedRaw, err := sealCredentialsJSON(secretCreds)
	require.NoError(t, err)
	got, err := accountCredentialsFromRawBytes(1, []byte(sealedRaw), &cipher)
	require.NoError(t, err)
	require.Equal(t, "tok-secret-val", got["api_key"])

	// Unsealed plaintext overrides cipher (2026-11-22 safety invariant).
	got, err = accountCredentialsFromRawBytes(2, []byte(`{"api_key":"plain-override"}`), &cipher)
	require.NoError(t, err)
	require.Equal(t, "plain-override", got["api_key"])

	// Non-bool _sealed marker is treated as unsealed (matches IsSealedCredentials).
	got, err = accountCredentialsFromRawBytes(3, []byte(`{"_sealed":"yes","api_key":"plain-str"}`), &cipher)
	require.NoError(t, err)
	require.Equal(t, "plain-str", got["api_key"])

	// Empty JSON falls back to cipher.
	got, err = accountCredentialsFromRawBytes(4, []byte(`{}`), &cipher)
	require.NoError(t, err)
	require.Equal(t, "tok-secret-val", got["api_key"])

	// Corrupt JSON fails closed.
	_, err = accountCredentialsFromRawBytes(5, []byte(`{"_sealed":true`), &cipher)
	require.Error(t, err)

	// Verify pq.Int64Array import / sql.NullInt32 sanity
	var arr pq.Int64Array
	require.NoError(t, arr.Scan("{1,2}"))
	require.Equal(t, pq.Int64Array{1, 2}, arr)
	require.False(t, errors.Is(sql.ErrNoRows, service.ErrAPIKeyNotFound))
}

func TestAccountRepo_SchedulerSnapshotAndOpsStatsSkipWideGroups(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = db.Close() })
	client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectSQLite, db)))
	t.Cleanup(func() { _ = client.Close() })
	ctx := context.Background()

	for _, ddl := range []string{
		`CREATE TABLE groups (
			id INTEGER PRIMARY KEY,
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			deleted_at TIMESTAMP NULL,
			name TEXT NOT NULL,
			platform TEXT NOT NULL,
			status TEXT NOT NULL DEFAULT 'active',
			rate_multiplier REAL NOT NULL DEFAULT 1.0,
			subscription_type TEXT NOT NULL DEFAULT 'standard',
			daily_reset_mode TEXT NOT NULL DEFAULT 'calendar',
			subsite_id INTEGER NULL
		)`,
		`CREATE TABLE proxies (
			id INTEGER PRIMARY KEY,
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			deleted_at TIMESTAMP NULL,
			name TEXT NOT NULL,
			protocol TEXT NOT NULL,
			host TEXT NOT NULL,
			port INTEGER NOT NULL,
			username TEXT NULL,
			password TEXT NULL,
			password_cipher TEXT NULL,
			status TEXT NOT NULL DEFAULT 'active',
			expires_at TIMESTAMP NULL,
			fallback_mode TEXT NOT NULL DEFAULT '',
			backup_proxy_id INTEGER NULL,
			expiry_warn_days INTEGER NOT NULL DEFAULT 0,
			last_probe_at TIMESTAMP NULL,
			last_probe_status TEXT NULL,
			last_probe_latency_ms INTEGER NULL,
			last_probe_error TEXT NULL,
			last_probe_exit_ip TEXT NULL,
			last_probe_country TEXT NULL,
			last_probe_country_code TEXT NULL,
			last_probe_region TEXT NULL,
			last_probe_city TEXT NULL,
			subsite_id INTEGER NULL
		)`,
		`CREATE TABLE IF NOT EXISTS accounts (
			id INTEGER PRIMARY KEY,
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			deleted_at TIMESTAMP NULL,
			name TEXT NOT NULL,
			notes TEXT NULL,
			platform TEXT NOT NULL,
			type TEXT NOT NULL,
			credentials TEXT NOT NULL DEFAULT '{}',
			credentials_cipher TEXT NULL,
			extra TEXT NOT NULL DEFAULT '{}',
			proxy_id INTEGER NULL,
			proxy_fallback_origin_id INTEGER NULL,
			concurrency INTEGER NOT NULL DEFAULT 1,
			load_factor INTEGER NULL,
			priority INTEGER NOT NULL DEFAULT 1,
			rate_multiplier REAL NOT NULL DEFAULT 1.0,
			status TEXT NOT NULL DEFAULT 'active',
			error_message TEXT NULL,
			last_used_at TIMESTAMP NULL,
			expires_at TIMESTAMP NULL,
			auto_pause_on_expired BOOLEAN NOT NULL DEFAULT true,
			schedulable BOOLEAN NOT NULL DEFAULT true,
			rate_limited_at TIMESTAMP NULL,
			rate_limit_reset_at TIMESTAMP NULL,
			overload_until TIMESTAMP NULL,
			temp_unschedulable_until TIMESTAMP NULL,
			temp_unschedulable_reason TEXT NULL,
			session_window_start TIMESTAMP NULL,
			session_window_end TIMESTAMP NULL,
			session_window_status TEXT NULL,
			quota_dimension TEXT NOT NULL DEFAULT 'none',
			subsite_id INTEGER NULL,
			parent_account_id INTEGER NULL
		)`,
		`CREATE TABLE IF NOT EXISTS account_groups (
			account_id INTEGER NOT NULL,
			group_id INTEGER NOT NULL,
			priority INTEGER NOT NULL DEFAULT 1,
			created_at TIMESTAMP NOT NULL DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (account_id, group_id)
		)`,
	} {
		_, err := client.ExecContext(ctx, ddl)
		require.NoError(t, err)
	}

	_, err = client.ExecContext(ctx, `
		INSERT INTO proxies (id, name, protocol, host, port, status, created_at, updated_at)
		VALUES (10, 'p1', 'http', '127.0.0.1', 8080, 'active', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)
	`)
	require.NoError(t, err)
	_, err = client.ExecContext(ctx, `
		INSERT INTO groups (id, name, platform, status, rate_multiplier, subscription_type, daily_reset_mode, created_at, updated_at)
		VALUES
			(301, 'live-grp', 'openai', 'active', 1.0, 'standard', 'calendar', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP),
			(302, 'dead-grp', 'openai', 'active', 1.0, 'standard', 'calendar', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)
	`)
	require.NoError(t, err)
	_, err = client.ExecContext(ctx, `UPDATE groups SET deleted_at = CURRENT_TIMESTAMP WHERE id = 302`)
	require.NoError(t, err)

	_, err = client.ExecContext(ctx, `
		INSERT INTO accounts (id, name, platform, type, credentials, extra, proxy_id, concurrency, priority, rate_multiplier, status, schedulable, auto_pause_on_expired, quota_dimension, created_at, updated_at)
		VALUES (401, 'acc-1', 'openai', 'apikey', '{"api_key":"tok-a"}', '{"k":"v"}', 10, 5, 1, 1.0, 'active', true, true, 'global', CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)
	`)
	require.NoError(t, err)
	_, err = client.ExecContext(ctx, `
		INSERT INTO account_groups (account_id, group_id, priority, created_at)
		VALUES (401, 301, 1, CURRENT_TIMESTAMP), (401, 302, 2, CURRENT_TIMESTAMP)
	`)
	require.NoError(t, err)

	accRepo := &accountRepository{client: client}

	// Scheduler snapshot pool skips 83-col Groups, keeps Proxy + Credentials + live GroupIDs only (filtering soft-deleted group 302).
	gid := int64(301)
	pool, err := accRepo.ListSchedulerSnapshotPoolAccounts(ctx, &gid, []string{service.PlatformOpenAI}, false)
	require.NoError(t, err)
	require.Len(t, pool, 1)
	require.Nil(t, pool[0].Groups)
	require.Equal(t, []int64{301}, pool[0].GroupIDs)
	require.Len(t, pool[0].AccountGroups, 1)
	require.Equal(t, int64(301), pool[0].AccountGroups[0].GroupID)
	require.NotNil(t, pool[0].Proxy)
	require.Equal(t, "p1", pool[0].Proxy.Name)
	require.Equal(t, "tok-a", pool[0].Credentials["api_key"])

	// Single/batch scheduler sync also skips 83-col Groups and keeps full Proxy + live GroupIDs.
	synced, err := accRepo.getByIDForSchedulerSync(ctx, 401)
	require.NoError(t, err)
	require.Nil(t, synced.Groups)
	require.Equal(t, []int64{301}, synced.GroupIDs)
	require.NotNil(t, synced.Proxy)

	batchSynced, err := accRepo.getByIDsForSchedulerSync(ctx, []int64{401})
	require.NoError(t, err)
	require.Len(t, batchSynced, 1)
	require.Nil(t, batchSynced[0].Groups)
	require.Equal(t, []int64{301}, batchSynced[0].GroupIDs)

	// ListOpsAccountsForStats loads slim 3-col groups (ID, Name, Platform) and skips proxies.
	opsAccs, err := accRepo.ListOpsAccountsForStats(ctx, service.PlatformOpenAI, nil)
	require.NoError(t, err)
	require.Len(t, opsAccs, 1)
	require.Nil(t, opsAccs[0].Proxy)
	require.Len(t, opsAccs[0].Groups, 1)
	require.Equal(t, int64(301), opsAccs[0].Groups[0].ID)
	require.Equal(t, "live-grp", opsAccs[0].Groups[0].Name)
	require.Equal(t, service.PlatformOpenAI, opsAccs[0].Groups[0].Platform)
}

func TestUserRepository_ListActiveUserConcurrencyBriefs(t *testing.T) {
	_, client := newAPIKeyRepoSQLite(t)
	ctx := context.Background()

	uActive := mustCreateAPIKeyRepoUser(t, ctx, client, "active@test.com")
	uDisabled := mustCreateAPIKeyRepoUser(t, ctx, client, "disabled@test.com")
	uDeleted := mustCreateAPIKeyRepoUser(t, ctx, client, "deleted@test.com")
	_, err := client.ExecContext(ctx, `UPDATE users SET concurrency = 12, username = 'alice' WHERE id = $1`, uActive.ID)
	require.NoError(t, err)
	_, err = client.ExecContext(ctx, `UPDATE users SET status = 'disabled' WHERE id = $1`, uDisabled.ID)
	require.NoError(t, err)
	_, err = client.ExecContext(ctx, `UPDATE users SET deleted_at = CURRENT_TIMESTAMP WHERE id = $1`, uDeleted.ID)
	require.NoError(t, err)

	uRepo := &userRepository{client: client}
	briefs, err := uRepo.ListActiveUserConcurrencyBriefs(ctx)
	require.NoError(t, err)
	require.Len(t, briefs, 1)
	require.Equal(t, uActive.ID, briefs[0].ID)
	require.Equal(t, "active@test.com", briefs[0].Email)
	require.Equal(t, "alice", briefs[0].Username)
	require.Equal(t, 12, briefs[0].Concurrency)
}
