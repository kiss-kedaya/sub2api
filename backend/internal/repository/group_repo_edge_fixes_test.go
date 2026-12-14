package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func newGroupRepoSQLiteForUnitTest(t *testing.T) (*groupRepository, *dbent.Client) {
	t.Helper()

	db, err := sql.Open("sqlite", fmt.Sprintf("file:%s?mode=memory&cache=shared&_fk=1", t.Name()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(4)

	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)

	drv := dbent.OpenDB(dbent.DialectSQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })
	require.NoError(t, service.EnsureCoreHubSQLiteTables(context.Background(), db))

	// Leave r.sql nil so scheduler_outbox writes are skipped in unit SQLite fixtures.
	return &groupRepository{client: client}, client
}

func TestGroupRepositoryCreateFromSourceForSubsiteEnforcesRequireOAuthOnly(t *testing.T) {
	repo, client := newGroupRepoSQLiteForUnitTest(t)
	ctx := context.Background()
	subsiteID := int64(77)
	now := time.Now().UTC()

	sourceGroup := &service.Group{
		Name:             "subsite-source-group",
		Platform:         service.PlatformAnthropic,
		Status:           service.StatusActive,
		RateMultiplier:   1.0,
		SubscriptionType: service.SubscriptionTypeStandard,
		SubsiteID:        &subsiteID,
	}
	require.NoError(t, createGroupRecord(ctx, client, sourceGroup))

	var oauthAccID, apiKeyAccID int64
	require.NoError(t, scanSingleRow(
		ctx,
		client,
		`INSERT INTO accounts (name, platform, type, status, subsite_id, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $6) RETURNING id`,
		[]any{"sub-oauth-acc", service.PlatformAnthropic, service.AccountTypeOAuth, service.StatusActive, subsiteID, now},
		&oauthAccID,
	))
	require.NoError(t, scanSingleRow(
		ctx,
		client,
		`INSERT INTO accounts (name, platform, type, status, subsite_id, created_at, updated_at)
		 VALUES ($1, $2, $3, $4, $5, $6, $6) RETURNING id`,
		[]any{"sub-apikey-acc", service.PlatformAnthropic, service.AccountTypeAPIKey, service.StatusActive, subsiteID, now},
		&apiKeyAccID,
	))
	require.NoError(t, insertAccountGroups(ctx, client, []service.AccountGroup{
		{AccountID: oauthAccID, GroupID: sourceGroup.ID, Priority: 10},
		{AccountID: apiKeyAccID, GroupID: sourceGroup.ID, Priority: 20},
	}))

	oauthOnlyClone := &service.Group{
		Name:             "subsite-oauth-only-clone",
		Platform:         service.PlatformAnthropic,
		Status:           service.StatusActive,
		RateMultiplier:   1.0,
		SubscriptionType: service.SubscriptionTypeStandard,
		RequireOAuthOnly: true,
	}
	require.NoError(t, repo.CreateFromSourceForSubsite(ctx, oauthOnlyClone, sourceGroup.ID, subsiteID))
	require.Equal(t, int64(1), oauthOnlyClone.AccountCount)

	boundOAuthOnly, err := listAccountGroupsByGroupID(ctx, client, oauthOnlyClone.ID)
	require.NoError(t, err)
	require.Len(t, boundOAuthOnly, 1)
	require.Equal(t, oauthAccID, boundOAuthOnly[0].AccountID)

	allClone := &service.Group{
		Name:             "subsite-all-clone",
		Platform:         service.PlatformAnthropic,
		Status:           service.StatusActive,
		RateMultiplier:   1.0,
		SubscriptionType: service.SubscriptionTypeStandard,
		RequireOAuthOnly: false,
	}
	require.NoError(t, repo.CreateFromSourceForSubsite(ctx, allClone, sourceGroup.ID, subsiteID))
	require.Equal(t, int64(2), allClone.AccountCount)

	boundAll, err := listAccountGroupsByGroupID(ctx, client, allClone.ID)
	require.NoError(t, err)
	require.Len(t, boundAll, 2)
}

func TestGroupRepositorySubsiteTxMethodsReuseTxFromContext(t *testing.T) {
	repo, client := newGroupRepoSQLiteForUnitTest(t)
	ctx := context.Background()
	subsiteID := int64(88)

	sourceGroup := &service.Group{
		Name:             "tx-reuse-source",
		Platform:         service.PlatformAnthropic,
		Status:           service.StatusActive,
		RateMultiplier:   1.0,
		SubscriptionType: service.SubscriptionTypeStandard,
		SubsiteID:        &subsiteID,
	}
	require.NoError(t, createGroupRecord(ctx, client, sourceGroup))

	// CreateFromSourceForSubsite inside outer tx must roll back cleanly.
	tx, err := client.Tx(ctx)
	require.NoError(t, err)
	txCtx := dbent.NewTxContext(ctx, tx)

	cloned := &service.Group{
		Name:             "tx-reuse-cloned",
		Platform:         service.PlatformAnthropic,
		Status:           service.StatusActive,
		RateMultiplier:   1.0,
		SubscriptionType: service.SubscriptionTypeStandard,
	}
	require.NoError(t, repo.CreateFromSourceForSubsite(txCtx, cloned, sourceGroup.ID, subsiteID))
	require.NotZero(t, cloned.ID)
	require.NoError(t, tx.Rollback())

	existsAfterRollback, err := sqlQueryExists(ctx, client, `SELECT 1 FROM groups WHERE name = $1`, "tx-reuse-cloned")
	require.NoError(t, err)
	require.False(t, existsAfterRollback, "CreateFromSourceForSubsite must participate in outer tx and roll back")

	// BatchUpdateForSubsite inside outer tx must also roll back cleanly.
	tx2, err := client.Tx(ctx)
	require.NoError(t, err)
	txCtx2 := dbent.NewTxContext(ctx, tx2)

	res, err := repo.BatchUpdateForSubsite(txCtx2, subsiteID, []int64{sourceGroup.ID}, "disable", "")
	require.NoError(t, err)
	require.Equal(t, 1, res.SuccessCount)
	require.NoError(t, tx2.Rollback())

	var statusAfterRollback string
	require.NoError(t, scanSingleRow(ctx, client, `SELECT status FROM groups WHERE id = $1`, []any{sourceGroup.ID}, &statusAfterRollback))
	require.Equal(t, service.StatusActive, statusAfterRollback, "BatchUpdateForSubsite must participate in outer tx and roll back")
}

func TestGroupRepositoryUpdateSortOrdersForSubsiteReusesTxFromContext(t *testing.T) {
	ctx := context.Background()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
	// Deliberately pass nil r.sql so any fallback to r.sql would panic/fail.
	repo := &groupRepository{client: client, sql: nil}

	const subsiteID int64 = 55
	mock.ExpectBegin()
	tx, err := client.Tx(ctx)
	require.NoError(t, err)
	txCtx := dbent.NewTxContext(ctx, tx)

	// No second ExpectBegin() is allowed: UpdateSortOrdersForSubsite MUST reuse tx from ctx.
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT COUNT(*) FROM groups WHERE deleted_at IS NULL AND subsite_id = $1 AND id = ANY($2)`)).
		WithArgs(subsiteID, pq.Array([]int64{101, 102})).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE groups`)).
		WithArgs(int64(101), 1, int64(102), 2, subsiteID, pq.Array([]int64{101, 102})).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO scheduler_outbox`)).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO scheduler_outbox`)).
		WillReturnResult(sqlmock.NewResult(2, 1))
	mock.ExpectRollback()

	err = repo.UpdateSortOrdersForSubsite(txCtx, subsiteID, []service.GroupSortOrderUpdate{
		{ID: 101, SortOrder: 1},
		{ID: 102, SortOrder: 2},
	})
	require.NoError(t, err)
	require.NoError(t, tx.Rollback())
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestGroupRepositoryBindAccountsToGroupPropagatesOutboxErrorInsideCallerTx(t *testing.T) {
	ctx := context.Background()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
	repo := newGroupRepositoryWithSQL(client, db)

	outboxErr := errors.New("simulated outbox failure")
	mock.ExpectBegin()
	tx, err := client.Tx(ctx)
	require.NoError(t, err)
	txCtx := dbent.NewTxContext(ctx, tx)

	mock.ExpectQuery(regexp.QuoteMeta(`/* account_group_live_group_lock */ SELECT id FROM groups WHERE id = ANY($1) AND deleted_at IS NULL ORDER BY id FOR SHARE`)).
		WithArgs(pq.Array([]int64{10})).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(10)))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, subsite_id FROM groups WHERE id = $1 AND deleted_at IS NULL`)).
		WithArgs(int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_id"}).AddRow(int64(10), nil))
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT id, subsite_id FROM accounts WHERE id IN ($1) AND deleted_at IS NULL`)).
		WithArgs(int64(20)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_id"}).AddRow(int64(20), nil))
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO account_groups`)).
		WithArgs(pq.Array([]int64{20}), int64(10)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(regexp.QuoteMeta(`INSERT INTO scheduler_outbox`)).
		WillReturnError(outboxErr)
	mock.ExpectRollback()

	err = repo.BindAccountsToGroup(txCtx, 10, []int64{20})
	require.ErrorIs(t, err, outboxErr, "outbox failure inside caller-owned tx must be returned instead of swallowed")
	require.NoError(t, tx.Rollback())
	require.NoError(t, mock.ExpectationsWereMet())
}
