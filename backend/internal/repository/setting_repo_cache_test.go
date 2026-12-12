package repository

import (
	"context"
	"database/sql/driver"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/stretchr/testify/require"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
)

func newSettingRepositorySQLMock(t *testing.T) (*settingRepository, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { _ = client.Close() })
	repo, ok := NewSettingRepository(client).(*settingRepository)
	require.True(t, ok)
	return repo, mock
}

func settingRows(id int64, key, value string) *sqlmock.Rows {
	return sqlmock.NewRows([]string{"id", "key", "value", "updated_at"}).
		AddRow(id, key, value, time.Unix(10, 0))
}

func TestSettingRepositoryGetCachesValue(t *testing.T) {
	repo, mock := newSettingRepositorySQLMock(t)
	mock.ExpectQuery(`SELECT .* FROM "settings"`).
		WithArgs("cached").
		WillReturnRows(settingRows(1, "cached", "value"))

	first, err := repo.Get(context.Background(), "cached")
	require.NoError(t, err)
	require.Equal(t, "value", first.Value)
	second, err := repo.Get(context.Background(), "cached")
	require.NoError(t, err)
	require.Equal(t, "value", second.Value)
	// Callers receive independent values and cannot mutate the cached pointer.
	first.Value = "mutated"
	third, err := repo.Get(context.Background(), "cached")
	require.NoError(t, err)
	require.Equal(t, "value", third.Value)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSettingRepositoryGetCachesMissingKey(t *testing.T) {
	repo, mock := newSettingRepositorySQLMock(t)
	mock.ExpectQuery(`SELECT .* FROM "settings"`).
		WithArgs("missing").
		WillReturnRows(sqlmock.NewRows([]string{"id", "key", "value", "updated_at"}))

	_, err := repo.Get(context.Background(), "missing")
	require.ErrorIs(t, err, service.ErrSettingNotFound)
	_, err = repo.Get(context.Background(), "missing")
	require.ErrorIs(t, err, service.ErrSettingNotFound)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSettingRepositoryGetSeesAcknowledgementWrittenByAnotherProcess(t *testing.T) {
	for _, key := range []string{"admin_compliance_acknowledgement", "admin_compliance_acknowledgement:42"} {
		t.Run(key, func(t *testing.T) {
			repo, mock := newSettingRepositorySQLMock(t)
			mock.ExpectQuery(`SELECT .* FROM "settings"`).
				WithArgs(key).
				WillReturnRows(sqlmock.NewRows([]string{"id", "key", "value", "updated_at"}))
			mock.ExpectQuery(`SELECT .* FROM "settings"`).
				WithArgs(key).
				WillReturnRows(settingRows(1, key, "confirmed in another process"))

			ctx := context.Background()
			_, err := repo.GetValue(ctx, key)
			require.ErrorIs(t, err, service.ErrSettingNotFound)

			value, err := repo.GetValue(ctx, key)
			require.NoError(t, err)
			require.Equal(t, "confirmed in another process", value)

			// Positive results still use the process-local cache.
			cached, err := repo.GetValue(ctx, key)
			require.NoError(t, err)
			require.Equal(t, value, cached)
			require.NoError(t, mock.ExpectationsWereMet())
		})
	}
}

func TestSettingRepositoryGetSingleflight(t *testing.T) {
	repo, mock := newSettingRepositorySQLMock(t)
	mock.ExpectQuery(`SELECT .* FROM "settings"`).
		WithArgs("shared").
		WillDelayFor(40 * time.Millisecond).
		WillReturnRows(settingRows(2, "shared", "value"))

	const callers = 12
	start := make(chan struct{})
	errs := make(chan error, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			value, err := repo.Get(context.Background(), "shared")
			if err == nil && value.Value != "value" {
				errs <- &unexpectedSettingValue{got: value.Value}
				return
			}
			errs <- err
		}()
	}
	close(start)
	wg.Wait()
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSettingRepositoryGetSingleflightDoesNotShareCallerCancellation(t *testing.T) {
	repo, mock := newSettingRepositorySQLMock(t)
	mock.ExpectQuery(`SELECT .* FROM "settings"`).
		WithArgs("shared-after-cancel").
		WillDelayFor(60 * time.Millisecond).
		WillReturnRows(settingRows(3, "shared-after-cancel", "value"))

	leaderCtx, cancelLeader := context.WithTimeout(context.Background(), 15*time.Millisecond)
	defer cancelLeader()
	leaderErr := make(chan error, 1)
	go func() {
		_, err := repo.Get(leaderCtx, "shared-after-cancel")
		leaderErr <- err
	}()

	// Join the existing flight before the leader's request deadline expires.
	time.Sleep(5 * time.Millisecond)
	waiterValue, waiterErr := repo.Get(context.Background(), "shared-after-cancel")
	require.NoError(t, waiterErr)
	require.Equal(t, "value", waiterValue.Value)
	require.ErrorIs(t, <-leaderErr, context.DeadlineExceeded)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSettingRepositoryGetInvalidationStartsNewSingleflightGeneration(t *testing.T) {
	repo, mock := newSettingRepositorySQLMock(t)
	mock.MatchExpectationsInOrder(true)
	mock.ExpectQuery(`SELECT .* FROM "settings"`).
		WithArgs("changed-during-load").
		WillDelayFor(80 * time.Millisecond).
		WillReturnRows(settingRows(4, "changed-during-load", "old"))
	mock.ExpectQuery(`SELECT .* FROM "settings"`).
		WithArgs("changed-during-load").
		WillReturnRows(settingRows(4, "changed-during-load", "new"))

	oldRead := make(chan *service.Setting, 1)
	oldErr := make(chan error, 1)
	go func() {
		value, err := repo.Get(context.Background(), "changed-during-load")
		oldRead <- value
		oldErr <- err
	}()

	// Allow the old generation to enter the database query, then model the
	// invalidation performed after a successful Set/Delete. A read that starts
	// after this point must not join the old in-flight query.
	time.Sleep(15 * time.Millisecond)
	repo.invalidateKeyCache("changed-during-load")

	newValue, err := repo.Get(context.Background(), "changed-during-load")
	require.NoError(t, err)
	require.Equal(t, "new", newValue.Value)
	require.NoError(t, <-oldErr)
	require.Equal(t, "old", (<-oldRead).Value)
	require.NoError(t, mock.ExpectationsWereMet())
}

type unexpectedSettingValue struct{ got string }

func (e *unexpectedSettingValue) Error() string { return "unexpected setting value: " + e.got }

func TestSettingRepositoryGetAllReturnsCopyAndCaches(t *testing.T) {
	repo, mock := newSettingRepositorySQLMock(t)
	mock.ExpectQuery(`SELECT .* FROM "settings"`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "key", "value", "updated_at"}).
			AddRow(1, "a", "one", time.Unix(10, 0)).
			AddRow(2, "b", "two", time.Unix(11, 0)))

	first, err := repo.GetAll(context.Background())
	require.NoError(t, err)
	first["a"] = "mutated"
	second, err := repo.GetAll(context.Background())
	require.NoError(t, err)
	require.Equal(t, "one", second["a"])
	require.Equal(t, "two", second["b"])
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSettingRepositoryGetMultipleBatchesRLockAndBumpsCacheVersion(t *testing.T) {
	repo, mock := newSettingRepositorySQLMock(t)
	v0 := repo.CacheVersion()

	keys := []string{"site_name", "site_subtitle", "missing_key"}
	mock.ExpectQuery(`SELECT .* FROM "settings"`).
		WithArgs("site_name", "site_subtitle", "missing_key").
		WillReturnRows(sqlmock.NewRows([]string{"id", "key", "value", "updated_at"}).
			AddRow(1, "site_name", "Main Site", time.Unix(10, 0)).
			AddRow(2, "site_subtitle", "Fast API", time.Unix(10, 0)))

	// First GetMultiple populates positive and negative cache entries in one batch.
	got, err := repo.GetMultiple(context.Background(), keys)
	require.NoError(t, err)
	require.Equal(t, map[string]string{
		"site_name":     "Main Site",
		"site_subtitle": "Fast API",
	}, got)
	require.Equal(t, v0, repo.CacheVersion(), "read-only cache fills must not bump CacheVersion")

	// Concurrent reads hit the RWMutex cache with zero additional DB queries.
	const readers = 16
	var wg sync.WaitGroup
	errs := make(chan error, readers)
	for i := 0; i < readers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, readErr := repo.GetMultiple(context.Background(), keys)
			if readErr != nil {
				errs <- readErr
				return
			}
			if res["site_name"] != "Main Site" || res["site_subtitle"] != "Fast API" {
				errs <- &unexpectedSettingValue{got: res["site_name"]}
				return
			}
			if _, exists := res["missing_key"]; exists {
				errs <- &unexpectedSettingValue{got: "unexpected missing_key"}
				return
			}
			errs <- nil
		}()
	}
	wg.Wait()
	close(errs)
	for readErr := range errs {
		require.NoError(t, readErr)
	}

	// Write path via InvalidateKeys bumps CacheVersion monotonically and clears cached values.
	repo.InvalidateKeys("site_name")
	v1 := repo.CacheVersion()
	require.Greater(t, v1, v0)

	mock.ExpectQuery(`SELECT .* FROM "settings"`).
		WithArgs("site_name").
		WillReturnRows(settingRows(1, "site_name", "Renamed Site"))

	gotAfter, err := repo.GetMultiple(context.Background(), keys)
	require.NoError(t, err)
	require.Equal(t, "Renamed Site", gotAfter["site_name"])
	require.Equal(t, "Fast API", gotAfter["site_subtitle"])
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSettingRepositoryInvalidateAllClearsKeyAndAllCacheAndBumpsVersion(t *testing.T) {
	repo, mock := newSettingRepositorySQLMock(t)
	ctx := context.Background()

	// Warm both keyCache and allCache.
	mock.ExpectQuery(`SELECT .* FROM "settings"`).
		WithArgs("site_name").
		WillReturnRows(settingRows(1, "site_name", "Old Name"))
	mock.ExpectQuery(`SELECT .* FROM "settings"`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "key", "value", "updated_at"}).
			AddRow(1, "site_name", "Old Name", time.Unix(10, 0)))

	val, err := repo.GetValue(ctx, "site_name")
	require.NoError(t, err)
	require.Equal(t, "Old Name", val)

	all, err := repo.GetAll(ctx)
	require.NoError(t, err)
	require.Equal(t, "Old Name", all["site_name"])

	vBefore := repo.CacheVersion()

	// InvalidateAll must clear both caches and bump CacheVersion atomically.
	repo.InvalidateAll()
	require.Greater(t, repo.CacheVersion(), vBefore)

	// Subsequent reads must hit the database rather than returning stale cached values.
	mock.ExpectQuery(`SELECT .* FROM "settings"`).
		WithArgs("site_name").
		WillReturnRows(settingRows(1, "site_name", "Remote Updated Name"))
	mock.ExpectQuery(`SELECT .* FROM "settings"`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "key", "value", "updated_at"}).
			AddRow(1, "site_name", "Remote Updated Name", time.Unix(20, 0)))

	valAfter, err := repo.GetValue(ctx, "site_name")
	require.NoError(t, err)
	require.Equal(t, "Remote Updated Name", valAfter)

	allAfter, err := repo.GetAll(ctx)
	require.NoError(t, err)
	require.Equal(t, "Remote Updated Name", allAfter["site_name"])
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSettingRepositoryGetAllExcludesAllNonConfigRuntimePrefixes(t *testing.T) {
	repo, mock := newSettingRepositorySQLMock(t)
	prefixes := service.NonConfigSettingKeyPrefixes()
	expectedArgs := make([]driver.Value, 0, len(prefixes))
	for _, prefix := range prefixes {
		escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(prefix) + "%"
		expectedArgs = append(expectedArgs, escaped)
	}
	mock.ExpectQuery(`SELECT .* FROM "settings" WHERE NOT \(`).
		WithArgs(expectedArgs...).
		WillReturnRows(sqlmock.NewRows([]string{"id", "key", "value", "updated_at"}).
			AddRow(1, "site_name", "Sub2API", time.Unix(10, 0)))

	got, err := repo.GetAll(context.Background())
	require.NoError(t, err)
	require.Equal(t, map[string]string{"site_name": "Sub2API"}, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSettingRepositoryNonConfigWritesDoNotThrashAllCacheOrVersion(t *testing.T) {
	repo, mock := newSettingRepositorySQLMock(t)
	ctx := context.Background()

	// Warm GetAll cache and one non-config runtime key in keyCache.
	mock.ExpectQuery(`SELECT .* FROM "settings" WHERE NOT \(`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "key", "value", "updated_at"}).
			AddRow(1, "site_name", "Main Site", time.Unix(10, 0)))
	allBefore, err := repo.GetAll(ctx)
	require.NoError(t, err)
	require.Equal(t, "Main Site", allBefore["site_name"])
	vBefore := repo.CacheVersion()

	deliveryKey := "notification_email_delivery:v2:abc123"
	mock.ExpectQuery(`SELECT .* FROM "settings"`).
		WithArgs(deliveryKey).
		WillReturnRows(settingRows(2, deliveryKey, "2026-12-01T00:00:00Z"))
	gotBefore, err := repo.GetValue(ctx, deliveryKey)
	require.NoError(t, err)
	require.Equal(t, "2026-12-01T00:00:00Z", gotBefore)

	// Writing a runtime ledger key must NOT invalidate allCache or bump CacheVersion.
	mock.ExpectQuery(`INSERT INTO "settings"`).
		WithArgs(deliveryKey, "2026-12-12T00:00:00Z", sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(2))
	require.NoError(t, repo.Set(ctx, deliveryKey, "2026-12-12T00:00:00Z"))
	require.Equal(t, vBefore, repo.CacheVersion(), "non-config Set must not bump CacheVersion")

	// GetAll must still serve from allCache (no second SELECT expected).
	allCached, err := repo.GetAll(ctx)
	require.NoError(t, err)
	require.Equal(t, "Main Site", allCached["site_name"])

	// Reading the updated runtime key must see the invalidated keyCache and hit DB.
	mock.ExpectQuery(`SELECT .* FROM "settings"`).
		WithArgs(deliveryKey).
		WillReturnRows(settingRows(2, deliveryKey, "2026-12-12T00:00:00Z"))
	gotAfter, err := repo.GetValue(ctx, deliveryKey)
	require.NoError(t, err)
	require.Equal(t, "2026-12-12T00:00:00Z", gotAfter)

	// Deleting a runtime ledger key also keeps allCache and CacheVersion intact.
	mock.ExpectExec(`DELETE FROM "settings"`).
		WithArgs(deliveryKey).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, repo.Delete(ctx, deliveryKey))
	require.Equal(t, vBefore, repo.CacheVersion(), "non-config Delete must not bump CacheVersion")

	// InvalidateKeys with only runtime ledger keys keeps allCache and CacheVersion intact.
	repo.InvalidateKeys(deliveryKey, "notification_email_locale:user:42", "crypto.sweep.alert.v1.deadbeef")
	require.Equal(t, vBefore, repo.CacheVersion())

	// Writing a real config key MUST invalidate allCache and bump CacheVersion.
	mock.ExpectQuery(`INSERT INTO "settings"`).
		WithArgs("site_name", "Updated Site", sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))
	require.NoError(t, repo.Set(ctx, "site_name", "Updated Site"))
	require.Greater(t, repo.CacheVersion(), vBefore)

	mock.ExpectQuery(`SELECT .* FROM "settings" WHERE NOT \(`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "key", "value", "updated_at"}).
			AddRow(1, "site_name", "Updated Site", time.Unix(20, 0)))
	allAfter, err := repo.GetAll(ctx)
	require.NoError(t, err)
	require.Equal(t, "Updated Site", allAfter["site_name"])
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSettingRepositoryPruneExpiredByKeyPrefix(t *testing.T) {
	ctx := context.Background()

	t.Run("rejects config prefixes", func(t *testing.T) {
		repo, mock := newSettingRepositorySQLMock(t)
		deleted, err := repo.PruneExpiredByKeyPrefix(ctx, "smtp_", time.Now(), 100)
		require.Error(t, err)
		require.Zero(t, deleted)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("deletes bounded expired ledger rows without invalidating allCache", func(t *testing.T) {
		repo, mock := newSettingRepositorySQLMock(t)
		cutoff := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)

		// Warm allCache first.
		mock.ExpectQuery(`SELECT .* FROM "settings" WHERE NOT \(`).
			WillReturnRows(sqlmock.NewRows([]string{"id", "key", "value", "updated_at"}).
				AddRow(1, "site_name", "Main Site", time.Unix(10, 0)))
		_, err := repo.GetAll(ctx)
		require.NoError(t, err)
		vBefore := repo.CacheVersion()

		// Seed a cached delivery entry to verify it gets evicted on prune.
		k1 := "notification_email_delivery:v2:old1"
		k2 := "notification_email_delivery:v2:old2"
		repo.storeKeyCacheIfVersion(k1, settingCacheEntry{
			setting:   &service.Setting{ID: 10, Key: k1, Value: "2026-08-01T00:00:00Z"},
			found:     true,
			expiresAt: time.Now().Add(time.Minute).UnixNano(),
		}, repo.keyCacheVersion())

		mock.ExpectQuery(`SELECT "settings"\."id", "settings"\."key" FROM "settings" WHERE "settings"\."key" LIKE \$1 AND "settings"\."updated_at" < \$2 ORDER BY "settings"\."updated_at" ASC, "settings"\."id" ASC LIMIT 250`).
			WithArgs(`notification\_email\_delivery:%`, cutoff).
			WillReturnRows(sqlmock.NewRows([]string{"id", "key"}).
				AddRow(10, k1).
				AddRow(11, k2))
		mock.ExpectExec(`DELETE FROM "settings" WHERE "settings"\."id" IN \(\$1, \$2\) AND "settings"\."updated_at" < \$3`).
			WithArgs(int64(10), int64(11), cutoff).
			WillReturnResult(sqlmock.NewResult(0, 2))

		deleted, err := repo.PruneExpiredByKeyPrefix(ctx, "notification_email_delivery:", cutoff, 250)
		require.NoError(t, err)
		require.Equal(t, int64(2), deleted)
		require.Equal(t, vBefore, repo.CacheVersion(), "ledger pruning must not bump config CacheVersion")

		// Cached delivery entry must have been evicted while allCache stays warm.
		_, hit := repo.peekKeyCache(k1)
		require.False(t, hit)
		allStillCached, err := repo.GetAll(ctx)
		require.NoError(t, err)
		require.Equal(t, "Main Site", allStillCached["site_name"])
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestSettingRepositoryKeyCacheBoundsHighCardinalityEntries(t *testing.T) {
	repo, _ := newSettingRepositorySQLMock(t)
	now := time.Now()
	future := now.Add(time.Minute).UnixNano()
	past := now.Add(-time.Minute).UnixNano()

	repo.mu.Lock()
	repo.keyCache["site_name"] = settingCacheEntry{
		setting:   &service.Setting{Key: "site_name", Value: "KeepMe"},
		found:     true,
		expiresAt: future,
	}
	repo.keyCache["expired_key"] = settingCacheEntry{
		setting:   &service.Setting{Key: "expired_key", Value: "Old"},
		found:     true,
		expiresAt: past,
	}
	for i := 0; i < settingKeyCacheMaxEntries; i++ {
		k := fmt.Sprintf("notification_email_delivery:v2:%d", i)
		repo.keyCache[k] = settingCacheEntry{
			setting:   &service.Setting{Key: k, Value: "ts"},
			found:     true,
			expiresAt: future,
		}
	}
	repo.mu.Unlock()

	repo.storeKeyCacheIfVersion("smtp_host", settingCacheEntry{
		setting:   &service.Setting{Key: "smtp_host", Value: "mail.example.com"},
		found:     true,
		expiresAt: future,
	}, repo.keyCacheVersion())

	repo.mu.RLock()
	defer repo.mu.RUnlock()
	require.Less(t, len(repo.keyCache), settingKeyCacheMaxEntries)
	require.Contains(t, repo.keyCache, "site_name")
	require.Contains(t, repo.keyCache, "smtp_host")
	require.NotContains(t, repo.keyCache, "expired_key")
}

func TestMigrations468And469PassRunnerValidation(t *testing.T) {
	cases := []struct {
		file  string
		stmts []string
	}{
		{
			file: "468_drop_dead_and_redundant_usage_logs_indexes_notx.sql",
			stmts: []string{
				"DROP INDEX CONCURRENTLY IF EXISTS idx_usage_logs_upstream_model_mismatch_created_at",
				"DROP INDEX CONCURRENTLY IF EXISTS idx_usage_logs_account_id",
			},
		},
		{
			file: "469_drop_unused_user_traffic_client_request_id_index_notx.sql",
			stmts: []string{
				"DROP INDEX CONCURRENTLY IF EXISTS idx_user_traffic_events_client_request_id",
			},
		},
	}

	for _, tc := range cases {
		t.Run(tc.file, func(t *testing.T) {
			raw, err := migrations.FS.ReadFile(tc.file)
			require.NoError(t, err)
			nonTx, err := validateMigrationExecutionMode(tc.file, string(raw))
			require.NoError(t, err)
			require.True(t, nonTx)

			var got []string
			for _, stmt := range splitSQLStatements(string(raw)) {
				if cleaned := strings.TrimSpace(stripSQLLineComment(stmt)); cleaned != "" {
					got = append(got, cleaned)
				}
			}
			require.Equal(t, tc.stmts, got)
		})
	}
}
