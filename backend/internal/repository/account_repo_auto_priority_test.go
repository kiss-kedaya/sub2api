//go:build unit

package repository

import (
	"context"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestReconcileGroupAccountPrioritiesByRate_UpdatesOnlyPerGroupPriorityAndRespectsToggle(t *testing.T) {
	ctx := context.Background()
	client := newSelfOperatedSQLiteClient(t, "file:account_repo_auto_priority?mode=memory&cache=shared")
	accountRepo := newAccountRepositoryWithSQL(client, nil, nil)
	groupRepo := newGroupRepositoryWithSQL(client, nil)

	g1 := &service.Group{
		Name:                      "AutoPrio-G1",
		Platform:                  service.PlatformOpenAI,
		Status:                    service.StatusActive,
		SubscriptionType:          service.SubscriptionTypeStandard,
		RateMultiplier:            1.0,
		AutoPriorityByRateEnabled: true,
	}
	g2 := &service.Group{
		Name:                      "Manual-G2",
		Platform:                  service.PlatformOpenAI,
		Status:                    service.StatusActive,
		SubscriptionType:          service.SubscriptionTypeStandard,
		RateMultiplier:            1.0,
		AutoPriorityByRateEnabled: false,
	}
	require.NoError(t, groupRepo.Create(ctx, g1))
	require.NoError(t, groupRepo.Create(ctx, g2))

	rExpensive := 2.5
	rCheap := 0.4
	accA := &service.Account{
		Name:           "shared-expensive",
		Platform:       service.PlatformOpenAI,
		Type:           service.AccountTypeAPIKey,
		Status:         service.StatusActive,
		Schedulable:    true,
		Concurrency:    5,
		Priority:       10, // Global priority MUST remain 10!
		RateMultiplier: &rExpensive,
		Credentials:    map[string]any{"api_key": "local-test-val-ap1"},
	}
	accB := &service.Account{
		Name:           "shared-cheap",
		Platform:       service.PlatformOpenAI,
		Type:           service.AccountTypeAPIKey,
		Status:         service.StatusActive,
		Schedulable:    true,
		Concurrency:    5,
		Priority:       50, // Global priority MUST remain 50!
		RateMultiplier: &rCheap,
		Credentials:    map[string]any{"api_key": "local-test-val-ap2"},
	}
	require.NoError(t, accountRepo.Create(ctx, accA))
	require.NoError(t, accountRepo.Create(ctx, accB))
	require.NoError(t, insertAccountGroups(ctx, client, []service.AccountGroup{
		{AccountID: accA.ID, GroupID: g1.ID, Priority: 1},
		{AccountID: accB.ID, GroupID: g1.ID, Priority: 2},
		{AccountID: accA.ID, GroupID: g2.ID, Priority: 7},
		{AccountID: accB.ID, GroupID: g2.ID, Priority: 8},
	}))

	// 1. Reconcile g1 with requireEnabled=true -> updates ONLY g1's account_groups.priority.
	plan, err := accountRepo.ReconcileGroupAccountPrioritiesByRate(ctx, g1.ID, nil, true)
	require.NoError(t, err)
	require.True(t, plan.Applied)
	require.Equal(t, 2, plan.UpdatedCount)
	require.Len(t, plan.Items, 2)
	require.Equal(t, accB.ID, plan.Items[0].AccountID)
	require.Equal(t, 1, plan.Items[0].NewPriority)
	require.Equal(t, 2, plan.Items[0].SharedGroupCount)
	require.Equal(t, accA.ID, plan.Items[1].AccountID)
	require.Equal(t, 2, plan.Items[1].NewPriority)

	reloadedA, err := accountRepo.GetByID(ctx, accA.ID)
	require.NoError(t, err)
	reloadedB, err := accountRepo.GetByID(ctx, accB.ID)
	require.NoError(t, err)
	// Shared global accounts.priority is NEVER clobbered!
	require.Equal(t, 10, reloadedA.Priority)
	require.Equal(t, 50, reloadedB.Priority)

	agPrio := func(acc *service.Account, gid int64) int {
		for _, ag := range acc.AccountGroups {
			if ag.GroupID == gid {
				return ag.Priority
			}
		}
		return -1
	}
	require.Equal(t, 2, agPrio(reloadedA, g1.ID))
	require.Equal(t, 1, agPrio(reloadedB, g1.ID))
	// Unrelated group g2's per-group priorities are completely untouched!
	require.Equal(t, 7, agPrio(reloadedA, g2.ID))
	require.Equal(t, 8, agPrio(reloadedB, g2.ID))

	// 2. Re-running with unchanged rates is an idempotent zero-write no-op even though global Priority != ag.Priority.
	planNoop, err := accountRepo.ReconcileGroupAccountPrioritiesByRate(ctx, g1.ID, nil, true)
	require.NoError(t, err)
	require.True(t, planNoop.Applied)
	require.Equal(t, 0, planNoop.ChangedCount)
	require.Equal(t, 0, planNoop.UpdatedCount)

	// 3. Toggle race: when auto_priority_by_rate_enabled is FALSE in DB and requireEnabled=true,
	// ReconcileGroupAccountPrioritiesByRate MUST abort with zero writes!
	planDisabled, err := accountRepo.ReconcileGroupAccountPrioritiesByRate(ctx, g2.ID, nil, true)
	require.NoError(t, err)
	require.False(t, planDisabled.Applied)
	require.Equal(t, 0, planDisabled.UpdatedCount)
	reloadedAAfter, err := accountRepo.GetByID(ctx, accA.ID)
	require.NoError(t, err)
	require.Equal(t, 7, agPrio(reloadedAAfter, g2.ID))

	// 4. Direct ApplyGroupAccountPriorities also updates ONLY account_groups.priority (never accounts.priority).
	updatedCount, err := accountRepo.ApplyGroupAccountPriorities(ctx, g2.ID, nil, []service.AccountPriorityUpdate{
		{AccountID: accB.ID, NewPriority: 1},
		{AccountID: accA.ID, NewPriority: 2},
	})
	require.NoError(t, err)
	require.Equal(t, 2, updatedCount)
	reloadedA2, err := accountRepo.GetByID(ctx, accA.ID)
	require.NoError(t, err)
	reloadedB2, err := accountRepo.GetByID(ctx, accB.ID)
	require.NoError(t, err)
	require.Equal(t, 10, reloadedA2.Priority, "ApplyGroupAccountPriorities must not overwrite global accounts.priority")
	require.Equal(t, 50, reloadedB2.Priority, "ApplyGroupAccountPriorities must not overwrite global accounts.priority")
	require.Equal(t, 2, agPrio(reloadedA2, g2.ID))
	require.Equal(t, 1, agPrio(reloadedB2, g2.ID))
}

func TestReconcileGroupAccountPrioritiesByRate_PostgresLockOrderAndTxScope(t *testing.T) {
	ctx := context.Background()

	t.Run("advisory lock + FOR SHARE on group aborts cleanly when toggled off before lock acquired", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
		t.Cleanup(func() { _ = client.Close() })
		repo := newAccountRepositoryWithSQL(client, db, nil)

		mock.ExpectBegin()
		mock.ExpectExec(`SELECT pg_advisory_xact_lock\(hashtextextended\('group_auto_priority:' \|\| \$1::text, 0\)\)`).
			WithArgs(int64(77)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`(?s)SELECT id, name, status, platform, subsite_id, auto_priority_by_rate_enabled FROM groups.*FOR SHARE`).
			WithArgs(int64(77)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "name", "status", "platform", "subsite_id", "auto_priority_by_rate_enabled"}).
				AddRow(int64(77), "OptOutNow", service.StatusActive, service.PlatformOpenAI, nil, false))
		mock.ExpectRollback()

		plan, err := repo.ReconcileGroupAccountPrioritiesByRate(ctx, 77, nil, true)
		require.NoError(t, err)
		require.False(t, plan.Applied)
		require.Equal(t, 0, plan.UpdatedCount)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("locks advisory -> groups FOR SHARE -> accounts FOR SHARE BEFORE account_groups FOR UPDATE, and updates ONLY account_groups", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
		t.Cleanup(func() { _ = client.Close() })
		repo := newAccountRepositoryWithSQL(client, db, nil)

		mock.ExpectBegin()
		mock.ExpectExec(`SELECT pg_advisory_xact_lock\(hashtextextended\('group_auto_priority:' \|\| \$1::text, 0\)\)`).
			WithArgs(int64(88)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`(?s)SELECT id, name, status, platform, subsite_id, auto_priority_by_rate_enabled FROM groups.*FOR SHARE`).
			WithArgs(int64(88)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "name", "status", "platform", "subsite_id", "auto_priority_by_rate_enabled"}).
				AddRow(int64(88), "AutoOn", service.StatusActive, service.PlatformOpenAI, nil, true))
		mock.ExpectQuery(`(?s)SELECT a\.id, a\.name,.*FROM accounts a\s+JOIN account_groups ag ON ag\.account_id = a\.id.*ORDER BY a\.id ASC FOR SHARE OF a FOR UPDATE OF ag`).
			WithArgs(int64(88)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "name", "platform", "type", "status", "schedulable", "priority", "rate_multiplier", "priority"}).
				AddRow(int64(10), "exp", service.PlatformOpenAI, service.AccountTypeAPIKey, service.StatusActive, true, 5, 2.0, 1).
				AddRow(int64(11), "cheap", service.PlatformOpenAI, service.AccountTypeAPIKey, service.StatusActive, true, 50, 0.5, 2))
		mock.ExpectQuery(`(?s)SELECT ag\.account_id, COUNT\(\*\) FROM account_groups ag`).
			WithArgs(int64(10), int64(11)).
			WillReturnRows(sqlmock.NewRows([]string{"account_id", "count"}).AddRow(int64(10), 2).AddRow(int64(11), 1))
		// Updates ONLY account_groups — NO UPDATE accounts!
		mock.ExpectExec(`UPDATE account_groups SET priority = \$1 WHERE group_id = \$2 AND account_id = \$3`).
			WithArgs(1, int64(88), int64(11)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE account_groups SET priority = \$1 WHERE group_id = \$2 AND account_id = \$3`).
			WithArgs(2, int64(88), int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`INSERT INTO scheduler_outbox`).
			WithArgs(service.SchedulerOutboxEventGroupChanged, nil, int64(88), nil, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec(`INSERT INTO scheduler_outbox`).
			WithArgs(service.SchedulerOutboxEventAccountChanged, int64(11), nil, nil, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec(`INSERT INTO scheduler_outbox`).
			WithArgs(service.SchedulerOutboxEventAccountChanged, int64(10), nil, nil, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectCommit()

		plan, err := repo.ReconcileGroupAccountPrioritiesByRate(ctx, 88, nil, true)
		require.NoError(t, err)
		require.True(t, plan.Applied)
		require.Equal(t, 2, plan.UpdatedCount)
		require.Equal(t, int64(11), plan.Items[0].AccountID)
		require.Equal(t, 1, plan.Items[0].NewPriority)
		require.Equal(t, int64(10), plan.Items[1].AccountID)
		require.Equal(t, 2, plan.Items[1].NewPriority)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("outer tx via accountTransactionScope reuses tx and skips nested commit and post-commit Redis sync", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		t.Cleanup(func() { _ = db.Close() })
		client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
		t.Cleanup(func() { _ = client.Close() })
		repo := newAccountRepositoryWithSQL(client, db, nil)

		// Begin an outer transaction and put it in context.
		mock.ExpectBegin()
		outerTx, err := client.Tx(ctx)
		require.NoError(t, err)
		txCtx := dbent.NewTxContext(ctx, outerTx)

		// ApplyGroupAccountPriorities executes inside outerTx without nested Begin/Commit.
		mock.ExpectExec(`SELECT pg_advisory_xact_lock\(hashtextextended\('group_auto_priority:' \|\| \$1::text, 0\)\)`).
			WithArgs(int64(99)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`(?s)SELECT id, subsite_id FROM groups.*FOR SHARE`).
			WithArgs(int64(99)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_id"}).AddRow(int64(99), nil))
		mock.ExpectQuery(`(?s)SELECT a\.id FROM accounts a JOIN account_groups ag ON ag\.account_id = a\.id.*ORDER BY a\.id ASC FOR SHARE OF a FOR UPDATE OF ag`).
			WithArgs(int64(99), int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(10)))
		mock.ExpectExec(`UPDATE account_groups SET priority = \$1 WHERE group_id = \$2 AND account_id = \$3`).
			WithArgs(3, int64(99), int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`INSERT INTO scheduler_outbox`).
			WithArgs(service.SchedulerOutboxEventGroupChanged, nil, int64(99), nil, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec(`INSERT INTO scheduler_outbox`).
			WithArgs(service.SchedulerOutboxEventAccountChanged, int64(10), nil, nil, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(1, 1))
		// No ExpectCommit here until outerTx.Commit()!
		updated, err := repo.ApplyGroupAccountPriorities(txCtx, 99, nil, []service.AccountPriorityUpdate{
			{AccountID: 10, NewPriority: 3},
		})
		require.NoError(t, err)
		require.Equal(t, 1, updated)

		// ReconcileGroupAccountPrioritiesByRate also executes inside outerTx without nested Begin/Commit.
		mock.ExpectExec(`SELECT pg_advisory_xact_lock\(hashtextextended\('group_auto_priority:' \|\| \$1::text, 0\)\)`).
			WithArgs(int64(99)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectQuery(`(?s)SELECT id, name, status, platform, subsite_id, auto_priority_by_rate_enabled FROM groups.*FOR SHARE`).
			WithArgs(int64(99)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "name", "status", "platform", "subsite_id", "auto_priority_by_rate_enabled"}).
				AddRow(int64(99), "OuterAuto", service.StatusActive, service.PlatformOpenAI, nil, true))
		mock.ExpectQuery(`(?s)SELECT a\.id, a\.name,.*FROM accounts a\s+JOIN account_groups ag ON ag\.account_id = a\.id.*ORDER BY a\.id ASC FOR SHARE OF a FOR UPDATE OF ag`).
			WithArgs(int64(99)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "name", "platform", "type", "status", "schedulable", "priority", "rate_multiplier", "priority"}).
				AddRow(int64(10), "only", service.PlatformOpenAI, service.AccountTypeAPIKey, service.StatusActive, true, 50, 0.5, 3))
		mock.ExpectQuery(`(?s)SELECT ag\.account_id, COUNT\(\*\) FROM account_groups ag`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"account_id", "count"}).AddRow(int64(10), 1))
		mock.ExpectExec(`UPDATE account_groups SET priority = \$1 WHERE group_id = \$2 AND account_id = \$3`).
			WithArgs(1, int64(99), int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`INSERT INTO scheduler_outbox`).
			WithArgs(service.SchedulerOutboxEventGroupChanged, nil, int64(99), nil, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(1, 1))
		mock.ExpectExec(`INSERT INTO scheduler_outbox`).
			WithArgs(service.SchedulerOutboxEventAccountChanged, int64(10), nil, nil, sqlmock.AnyArg()).
			WillReturnResult(sqlmock.NewResult(1, 1))
		plan, err := repo.ReconcileGroupAccountPrioritiesByRate(txCtx, 99, nil, true)
		require.NoError(t, err)
		require.True(t, plan.Applied)
		require.Equal(t, 1, plan.UpdatedCount)

		mock.ExpectCommit()
		require.NoError(t, outerTx.Commit())
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
