//go:build unit

package repository

import (
	"context"
	"database/sql"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/pkg/atrest"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func setupSubsiteProxySQLiteDB(t *testing.T) (*proxyRepository, *sql.DB) {
	t.Helper()
	client, db := newEntSlice2SQLiteClient(t, `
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
			subsite_id INTEGER NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL,
			deleted_at DATETIME NULL
		);
		CREATE TABLE IF NOT EXISTS scheduler_outbox (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			event_type TEXT NOT NULL,
			account_id INTEGER NULL,
			group_id INTEGER NULL,
			payload TEXT NOT NULL,
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP
		);
	`)
	return newProxyRepositoryWithSQL(client, db), db
}

func TestProxyRepository_SubsiteTenantIsolation_AtRest_And_FallbackSweep(t *testing.T) {
	repo, db := setupSubsiteProxySQLiteDB(t)
	ctx := context.Background()

	subA := int64(101)
	subB := int64(202)

	// Enable at-rest encryption for this test to verify enc:v2: sealing + origin-change wipe.
	configureRepositoryAtRest(t)

	// Create 1 main-site proxy, 1 Subsite A proxy (with password), and 1 Subsite B proxy.
	mainProxy := &service.Proxy{
		Name: "main-p1", Protocol: "http", Host: "203.0.113.10", Port: 8080,
		Username: "mainuser", Password: "main-secret-password", Status: service.StatusActive,
		FallbackMode: service.FallbackModeNone, ExpiryWarnDays: 7,
	}
	require.NoError(t, repo.Create(ctx, mainProxy))

	subAProxy := &service.Proxy{
		Name: "subA-p1", Protocol: "socks5h", Host: "203.0.113.20", Port: 1080,
		Username: "alice", Password: "subA-secret-password", Status: service.StatusActive,
		FallbackMode: service.FallbackModeNone, ExpiryWarnDays: 7,
	}
	require.NoError(t, repo.CreateForSubsite(ctx, subA, subAProxy))
	require.NotNil(t, subAProxy.SubsiteID)
	require.Equal(t, subA, *subAProxy.SubsiteID)

	subBProxy := &service.Proxy{
		Name: "subB-p1", Protocol: "https", Host: "203.0.113.30", Port: 8443,
		Username: "bob", Password: "subB-secret-password", Status: service.StatusActive,
		FallbackMode: service.FallbackModeNone, ExpiryWarnDays: 7,
	}
	require.NoError(t, repo.CreateForSubsite(ctx, subB, subBProxy))

	// 1. Verify at-rest enc:v2: storage: plaintext column is empty, password_cipher has enc:v2:.
	var rawPass, rawCipher sql.NullString
	require.NoError(t, db.QueryRow(`SELECT password, password_cipher FROM proxies WHERE id = ?`, subAProxy.ID).Scan(&rawPass, &rawCipher))
	require.Empty(t, rawPass.String, "plaintext password must be sealed empty when SUB2API_ATREST_ENABLED=true")
	require.True(t, rawCipher.Valid && len(rawCipher.String) > 7 && rawCipher.String[:7] == "enc:v2:", "expected enc:v2: cipher, got %q", rawCipher.String)

	// Decrypted read works for Subsite A.
	gotA, err := repo.GetByIDForSubsite(ctx, subA, subAProxy.ID)
	require.NoError(t, err)
	require.Equal(t, "subA-secret-password", gotA.Password)

	// 2. Main-site admin queries MUST exclude subsite proxies!
	mainList, mainPage, err := repo.ListWithFilters(ctx, pagination.PaginationParams{Page: 1, PageSize: 20}, "", "", "")
	require.NoError(t, err)
	require.Equal(t, int64(1), mainPage.Total)
	require.Len(t, mainList, 1)
	require.Equal(t, mainProxy.ID, mainList[0].ID)

	mainActive, err := repo.ListActive(ctx)
	require.NoError(t, err)
	require.Len(t, mainActive, 1)
	require.Equal(t, mainProxy.ID, mainActive[0].ID)

	_, err = repo.GetByID(ctx, subAProxy.ID)
	require.ErrorIs(t, err, service.ErrProxyNotFound, "main-site GetByID must reject subsite proxy")

	byMainIDs, err := repo.ListByIDs(ctx, []int64{mainProxy.ID, subAProxy.ID})
	require.NoError(t, err)
	require.Len(t, byMainIDs, 1)
	require.Equal(t, mainProxy.ID, byMainIDs[0].ID)

	exists, err := repo.ExistsByHostPortAuth(ctx, "203.0.113.20", 1080, "alice", "subA-secret-password")
	require.NoError(t, err)
	require.False(t, exists, "main-site ExistsByHostPortAuth must ignore subsite proxies")

	// Runtime gateway eager-loader loadProxiesByIDs MUST resolve BOTH main-site and subsite proxies by PK!
	eagerMap, err := loadProxiesByIDs(ctx, clientFromContext(ctx, repo.client), []int64{mainProxy.ID, subAProxy.ID, subBProxy.ID})
	require.NoError(t, err)
	require.Len(t, eagerMap, 3)
	require.Equal(t, "subA-secret-password", eagerMap[subAProxy.ID].Password)

	// 3. Cross-tenant IDOR blocked at SQL layer.
	_, err = repo.GetByIDForSubsite(ctx, subA, subBProxy.ID)
	require.ErrorIs(t, err, service.ErrProxyNotFound)
	_, err = repo.GetByIDForSubsite(ctx, subA, mainProxy.ID)
	require.ErrorIs(t, err, service.ErrProxyNotFound)
	require.ErrorIs(t, repo.DeleteForSubsite(ctx, subA, subBProxy.ID), service.ErrProxyNotFound)
	require.ErrorIs(t, repo.DeleteForSubsite(ctx, subA, mainProxy.ID), service.ErrProxyNotFound)

	subAList, subAPage, err := repo.ListBySubsiteWithFiltersAndAccountCount(ctx, subA, pagination.PaginationParams{Page: 1, PageSize: 20}, "", "", "")
	require.NoError(t, err)
	require.Equal(t, int64(1), subAPage.Total)
	require.Len(t, subAList, 1)
	require.Equal(t, subAProxy.ID, subAList[0].ID)

	// 4. Clearing password on UpdateForSubsite wipes BOTH password and password_cipher to NULL.
	subAProxy.Password = ""
	require.NoError(t, repo.UpdateForSubsite(ctx, subA, subAProxy))
	require.NoError(t, db.QueryRow(`SELECT password, password_cipher FROM proxies WHERE id = ?`, subAProxy.ID).Scan(&rawPass, &rawCipher))
	require.False(t, rawPass.Valid, "cleared password must be NULL")
	require.False(t, rawCipher.Valid, "cleared password_cipher must be NULL")

	// Re-adding a password seals it immediately (empty plaintext, enc:v2: cipher).
	subAProxy.Password = "rotated-secret-password"
	require.NoError(t, repo.UpdateForSubsite(ctx, subA, subAProxy))
	require.NoError(t, db.QueryRow(`SELECT password, password_cipher FROM proxies WHERE id = ?`, subAProxy.ID).Scan(&rawPass, &rawCipher))
	require.Empty(t, rawPass.String)
	require.True(t, rawCipher.Valid && rawCipher.String[:7] == "enc:v2:")

	// 5. SweepExpiredProxies enforces strict same-tenant isolation (never crosses tenants).
	past := time.Now().UTC().Add(-time.Hour)
	subAExpired := &service.Proxy{
		Name: "subA-expired", Protocol: "http", Host: "203.0.113.40", Port: 8080,
		Status: service.StatusActive, ExpiresAt: &past,
		FallbackMode: service.FallbackModeProxy, BackupProxyID: &subBProxy.ID, // malicious cross-tenant backup!
		ExpiryWarnDays: 7,
	}
	require.NoError(t, repo.CreateForSubsite(ctx, subA, subAExpired))

	subAExpiredDirect := &service.Proxy{
		Name: "subA-expired-direct", Protocol: "http", Host: "203.0.113.41", Port: 8080,
		Status: service.StatusActive, ExpiresAt: &past,
		FallbackMode: service.FallbackModeDirect, ExpiryWarnDays: 7,
	}
	require.NoError(t, repo.CreateForSubsite(ctx, subA, subAExpiredDirect))

	// Insert Subsite A account bound to subAExpired (cross-tenant backup must NOT redirect to subBProxy)
	// and Subsite B account hypothetically pointing to subAExpiredDirect (must NOT be touched by Subsite A sweep).
	_, err = db.Exec(`INSERT INTO accounts (id, name, platform, type, proxy_id, subsite_id) VALUES (10, 'acc-a-cross', 'openai', 'apikey', ?, ?), (11, 'acc-a-direct', 'openai', 'apikey', ?, ?), (20, 'acc-b-rogue', 'openai', 'apikey', ?, ?)`,
		subAExpired.ID, subA, subAExpiredDirect.ID, subA, subAExpiredDirect.ID, subB)
	require.NoError(t, err)

	// Manually invoke ResolveProxyFallbackTarget + verify SQL tenant filter on sweepOneExpiredProxyOnExec
	all, err := repo.ListAllForFallback(ctx)
	require.NoError(t, err)
	byID := make(map[int64]service.Proxy, len(all))
	for _, p := range all {
		byID[p.ID] = p
	}
	targetCross, changeCross := service.ResolveProxyFallbackTarget(*subAExpired, byID, time.Now().UTC())
	require.False(t, changeCross, "cross-tenant backup proxy must NEVER be resolved")
	require.Nil(t, targetCross)

	targetDirect, changeDirect := service.ResolveProxyFallbackTarget(*subAExpiredDirect, byID, time.Now().UTC())
	require.True(t, changeDirect)
	require.Nil(t, targetDirect)

	// Main-site CountExpired ignores subsite expired proxies.
	_, err = db.Exec(`UPDATE proxies SET status = ? WHERE id = ?`, service.StatusExpired, subAExpired.ID)
	require.NoError(t, err)
	expiredMain, err := repo.CountExpired(ctx)
	require.NoError(t, err)
	require.Zero(t, expiredMain, "main-site CountExpired must exclude subsite proxies")

	// CountAccountsByProxyIDForSubsite only counts accounts belonging to subsiteID.
	cntA, err := repo.CountAccountsByProxyIDForSubsite(ctx, subA, subAExpiredDirect.ID)
	require.NoError(t, err)
	require.Equal(t, int64(1), cntA)
	cntB, err := repo.CountAccountsByProxyIDForSubsite(ctx, subB, subAExpiredDirect.ID)
	require.NoError(t, err)
	require.Equal(t, int64(1), cntB)

	// 6. Main-site admin isolation on Delete / CountAccountsByProxyID / ListAccountSummariesByProxyID / GetAccountCountsForProxies.
	require.ErrorIs(t, repo.Delete(ctx, subAProxy.ID), service.ErrProxyNotFound, "main-site Delete must return ErrProxyNotFound for subsite proxy")
	stillThere, err := repo.GetByIDForSubsite(ctx, subA, subAProxy.ID)
	require.NoError(t, err)
	require.Equal(t, subAProxy.ID, stillThere.ID)

	mainAccCnt, err := repo.CountAccountsByProxyID(ctx, subAExpiredDirect.ID)
	require.NoError(t, err)
	require.Zero(t, mainAccCnt, "main-site CountAccountsByProxyID must exclude subsite accounts")

	mainSummaries, err := repo.ListAccountSummariesByProxyID(ctx, subAExpiredDirect.ID)
	require.NoError(t, err)
	require.Empty(t, mainSummaries, "main-site ListAccountSummariesByProxyID must exclude subsite accounts")

	mainCountsMap, err := repo.GetAccountCountsForProxies(ctx)
	require.NoError(t, err)
	require.Zero(t, mainCountsMap[subAExpiredDirect.ID], "main-site GetAccountCountsForProxies must exclude subsite accounts")
}

func TestProxyRepository_WithSubsiteProxyTx_AdvisoryLock_And_SealedClearPasswordInvalidation(t *testing.T) {
	configureRepositoryAtRest(t)

	t.Run("advisory_xact_lock_and_tx_count", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
		t.Cleanup(func() { _ = client.Close() })
		repo := newProxyRepositoryWithSQL(client, db)

		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(subsiteProxyPoolAdvisoryLockSQL)).
			WithArgs(int64(101)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(regexp.QuoteMeta(`SELECT COUNT(*) FROM proxies WHERE subsite_id = $1 AND deleted_at IS NULL`)).
			WithArgs(int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(3)))
		mock.ExpectCommit()

		var got int64
		err = repo.WithSubsiteProxyTx(context.Background(), 101, func(txCtx context.Context) error {
			var cErr error
			got, cErr = repo.CountBySubsite(txCtx, 101)
			return cErr
		})
		require.NoError(t, err)
		require.Equal(t, int64(3), got)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("sealed_clear_password_invalidates_probe_snapshots", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
		t.Cleanup(func() { _ = client.Close() })
		repo := newProxyRepositoryWithSQL(client, db)

		// Even if ciphertext decrypts to empty or matches empty password, clearing a sealed row
		// (sealed=true -> proxyIn.Password=="") MUST invalidate bound probe snapshots.
		emptyCipher, encErr := atrest.EncryptString("")
		require.NoError(t, encErr)
		now := time.Now().UTC()

		mock.ExpectBegin()
		mock.ExpectQuery(`(?s)SELECT protocol, host, port.*WHERE id = \$1 AND subsite_id = \$2 AND deleted_at IS NULL FOR NO KEY UPDATE`).
			WithArgs(int64(77), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"protocol", "host", "port", "username", "password", "password_cipher", "status"}).
				AddRow("http", "203.0.113.20", 8080, "alice", "", emptyCipher, service.StatusActive))
		mock.ExpectQuery(`(?s)UPDATE proxies.*WHERE id = \$1 AND subsite_id = \$15 AND deleted_at IS NULL.*RETURNING created_at, updated_at`).
			WillReturnRows(sqlmock.NewRows([]string{"created_at", "updated_at"}).AddRow(now, now))
		mock.ExpectQuery(`(?s)UPDATE accounts.*WHERE proxy_id = \$1.*AND subsite_id = \$2.*RETURNING id`).
			WithArgs(int64(77), int64(101)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(501)))
		mock.ExpectExec(regexp.QuoteMeta("INSERT INTO scheduler_outbox (event_type, account_id, group_id, payload)")).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		subID := int64(101)
		err = repo.UpdateForSubsite(context.Background(), subID, &service.Proxy{
			ID: 77, Name: "p", Protocol: "http", Host: "203.0.113.20", Port: 8080,
			Username: "alice", Password: "", Status: service.StatusActive, SubsiteID: &subID,
		})
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestProxyRepository_SweepExpiredProxy_TenantSQLScope(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
	t.Cleanup(func() { _ = client.Close() })
	repo := newProxyRepositoryWithSQL(client, db)

	subID := int64(101)
	backupID := int64(55)
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE proxies SET status=$1, updated_at=NOW() WHERE id=$2 AND subsite_id IS NOT DISTINCT FROM $3 AND deleted_at IS NULL`)).
		WithArgs(service.StatusExpired, int64(44), sql.NullInt64{Int64: subID, Valid: true}).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`(?s)UPDATE accounts SET proxy_id=\$2.*WHERE proxy_id=\$1 AND subsite_id IS NOT DISTINCT FROM \$3 AND deleted_at IS NULL.*RETURNING id`).
		WithArgs(int64(44), backupID, sql.NullInt64{Int64: subID, Valid: true}).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(777)))

	ids, err := repo.sweepOneExpiredProxyOnExec(context.Background(), db, 44, &subID, &backupID, true)
	require.NoError(t, err)
	require.Equal(t, []int64{777}, ids)
	require.NoError(t, mock.ExpectationsWereMet())
}
