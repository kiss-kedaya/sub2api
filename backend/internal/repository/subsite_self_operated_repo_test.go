//go:build unit

package repository

import (
	"context"
	"database/sql"
	sqlmock "github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/stretchr/testify/require"
	"regexp"
	"testing"
	"time"
)

func newSelfOperatedSQLiteClient(t *testing.T, dsn string) *dbent.Client {
	t.Helper()
	db, err := sql.Open("sqlite", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)
	drv := dbent.OpenDB(dbent.DialectSQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })
	require.NoError(t, service.EnsureCoreHubSQLiteTables(context.Background(), db))
	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS account_groups (
			account_id INTEGER NOT NULL,
			group_id INTEGER NOT NULL,
			priority INTEGER NOT NULL DEFAULT 50,
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			PRIMARY KEY (account_id, group_id)
		);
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
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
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
			created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			updated_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
			deleted_at DATETIME NULL
		);
	`)
	require.NoError(t, err)
	return client
}

func TestSubsiteRepository_InviteRebateConfigAndUserRates(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewSubsiteRepository(db)
	ctx := context.Background()
	now := time.Now().UTC()

	// Reject negative rate
	_, err = repo.UpdateSubsiteInviteRebateConfig(ctx, 9, service.SubsiteInviteRebateConfigUpdateInput{
		InviteRebateRatePercent: ptrFloat64(-1),
	})
	require.ErrorIs(t, err, service.ErrSubsiteInviteRateInvalid)

	_, err = repo.UpsertSubsiteUserInviteRate(ctx, &service.SubsiteUserInviteRate{
		SubsiteID:   9,
		UserID:      21,
		RatePercent: -0.5,
	})
	require.ErrorIs(t, err, service.ErrSubsiteInviteRateInvalid)

	// Valid config update
	enabled := false
	ratePct := 12.5
	mock.ExpectExec(regexp.QuoteMeta(`UPDATE subsites SET updated_at = NOW(), invite_rebate_enabled = $1, invite_rebate_rate_percent = $2 WHERE id = $3`)).
		WithArgs(enabled, ratePct, int64(9)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(regexp.QuoteMeta(`FROM subsites s`)).
		WithArgs(int64(9)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "owner_user_id", "email", "username", "status",
			"site_name", "site_subtitle", "logo_url", "contact_url", "footer_text",
			"model_plaza_description", "show_main_announcements", "show_self_operated_monitor", "show_rate_change_hints", "usage_ranking_public_enabled",
			"api_key_platform_order", "channel_status_group_order", "default_smart_routing_enabled",
			"auto_approve_domains", "allow_online_balance_clawback",
			"rebate_mode", "main_site_aff_policy", "invite_rebate_enabled", "invite_rebate_rate_percent",
			"max_markup_ratio", "commission_freeze_days",
			"daily_transfer_limit", "group_auto_sync_rule", "admin_note",
			"approved_at", "approved_by", "suspended_at", "closed_at",
			"created_at", "updated_at",
		}).AddRow(
			int64(9), int64(42), "owner@example.test", "owner42", service.SubsiteStatusActive,
			"Site", "", "", "", "", "", true, true, true, false, []byte(`[]`), []byte(`[]`), false, false, false,
			service.SubsiteRebateModeHybrid, service.SubsiteMainSiteAffPolicyKeepMainSite, false, 12.5, 3.0, 7, 1000.0, []byte(`{}`), "",
			nil, nil, nil, nil, now, now,
		))

	updated, err := repo.UpdateSubsiteInviteRebateConfig(ctx, 9, service.SubsiteInviteRebateConfigUpdateInput{
		InviteRebateEnabled:     &enabled,
		InviteRebateRatePercent: &ratePct,
	})
	require.NoError(t, err)
	require.False(t, updated.IsInviteRebateEnabled())
	require.NotNil(t, updated.InviteRebateRatePercent)
	require.InDelta(t, 12.5, *updated.InviteRebateRatePercent, 1e-9)

	// Upsert + Get + List + Delete user invite rate
	actor := int64(42)
	mock.ExpectQuery(regexp.QuoteMeta(`INSERT INTO subsite_user_invite_rates`)).
		WithArgs(int64(9), int64(21), 15.0, &actor).
		WillReturnRows(sqlmock.NewRows([]string{"subsite_id", "user_id", "rate_percent", "updated_by", "created_at", "updated_at"}).
			AddRow(int64(9), int64(21), 15.0, int64(42), now, now))

	upserted, err := repo.UpsertSubsiteUserInviteRate(ctx, &service.SubsiteUserInviteRate{
		SubsiteID:   9,
		UserID:      21,
		RatePercent: 15.0,
		UpdatedBy:   &actor,
	})
	require.NoError(t, err)
	require.InDelta(t, 15.0, upserted.RatePercent, 1e-9)

	mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_user_invite_rates`)).
		WithArgs(int64(9), int64(999)).
		WillReturnError(sql.ErrNoRows)
	missing, err := repo.GetSubsiteUserInviteRate(ctx, 9, 999)
	require.NoError(t, err)
	require.Nil(t, missing)

	mock.ExpectQuery(regexp.QuoteMeta(`SELECT COUNT(*) FROM subsite_user_invite_rates WHERE subsite_id = $1`)).
		WithArgs(int64(9)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(1)))
	mock.ExpectQuery(regexp.QuoteMeta(`FROM subsite_user_invite_rates`)).
		WithArgs(int64(9), 20, 0).
		WillReturnRows(sqlmock.NewRows([]string{"subsite_id", "user_id", "rate_percent", "updated_by", "created_at", "updated_at"}).
			AddRow(int64(9), int64(21), 15.0, int64(42), now, now))
	listed, pageRes, err := repo.ListSubsiteUserInviteRates(ctx, 9, pagination.PaginationParams{Page: 1, PageSize: 20})
	require.NoError(t, err)
	require.Len(t, listed, 1)
	require.Equal(t, int64(1), pageRes.Total)

	mock.ExpectExec(regexp.QuoteMeta(`DELETE FROM subsite_user_invite_rates WHERE subsite_id = $1 AND user_id = $2`)).
		WithArgs(int64(9), int64(21)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	require.NoError(t, repo.DeleteSubsiteUserInviteRate(ctx, 9, 21))
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepository_DistributableGroupListsExcludeSelfOperated(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewSubsiteRepository(db)
	mock.ExpectQuery(regexp.QuoteMeta(`WHERE deleted_at IS NULL AND subsite_id IS NULL AND status = 'active' AND subsite_distributable = TRUE`)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "name", "description", "platform", "status", "subscription_type",
			"rate_multiplier", "subsite_distributable", "is_exclusive", "subsite_min_rate_multiplier",
			"allow_image_generation", "allow_batch_image_generation", "image_rate_independent", "image_rate_multiplier",
			"image_price_1k", "image_price_2k", "image_price_4k",
		}))
	_, err = repo.ListDistributableGroups(context.Background())
	require.NoError(t, err)

	mock.ExpectQuery(regexp.QuoteMeta(`AND g.subsite_id IS NULL`)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "name", "description", "platform", "status", "subscription_type",
			"rate_multiplier", "subsite_distributable", "is_exclusive", "subsite_min_rate_multiplier",
			"allow_image_generation", "allow_batch_image_generation", "image_rate_independent", "image_rate_multiplier",
			"image_price_1k", "image_price_2k", "image_price_4k", "active_subsites_count",
		}))
	_, err = repo.ListAllGroupsForSubsiteAdmin(context.Background())
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestPrepareNonTransactionalMigration_SubsiteSelfOperatedIndexes(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	for _, tc := range []struct {
		migration  string
		indexNames []string
	}{
		{migration: groupsSubsiteIDIndexMigration, indexNames: []string{groupsSubsiteIDIndex}},
		{migration: accountsSubsiteIDIndexMigration, indexNames: []string{accountsSubsiteIDIndex}},
		{migration: channelsSubsiteIDIndexesMigration, indexNames: []string{channelsMainNameUniqueIndex, channelsSubsiteNameUniqueIndex, channelsSubsiteIDIndex}},
		{migration: scheduledTestPlansSubsiteIndexesMigration, indexNames: []string{scheduledTestPlansSubsiteEnabledNextRunIndex, scheduledTestPlansSubsiteAccountQualityUniqueIndex}},
		{migration: proxiesSubsiteIDIndexMigration, indexNames: []string{proxiesSubsiteActiveIndex}},
	} {
		for _, idxName := range tc.indexNames {
			mock.ExpectQuery(regexp.QuoteMeta(`FROM pg_class idx`)).
				WithArgs(idxName).
				WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
			mock.ExpectExec(regexp.QuoteMeta(`DROP INDEX CONCURRENTLY IF EXISTS ` + idxName)).
				WillReturnResult(sqlmock.NewResult(0, 0))
		}
		require.NoError(t, prepareNonTransactionalMigration(context.Background(), db, tc.migration))
	}
	require.NoError(t, mock.ExpectationsWereMet())

	for _, tc := range []struct {
		file      string
		wantNonTx bool
	}{
		{file: "401_channels_subsite_id.sql", wantNonTx: false},
		{file: channelsSubsiteIDIndexesMigration, wantNonTx: true},
		{file: "404_channels_subsite_id_validate_fk.sql", wantNonTx: false},
		{file: "405_channels_subsite_id_reconcile.sql", wantNonTx: false},
		{file: "480_scheduled_test_plans_subsite_scope.sql", wantNonTx: false},
		{file: scheduledTestPlansSubsiteIndexesMigration, wantNonTx: true},
		{file: "482_proxies_subsite_id.sql", wantNonTx: false},
		{file: proxiesSubsiteIDIndexMigration, wantNonTx: true},
	} {
		raw, readErr := migrations.FS.ReadFile(tc.file)
		require.NoError(t, readErr, "read %s", tc.file)
		nonTx, modeErr := validateMigrationExecutionMode(tc.file, string(raw))
		require.NoError(t, modeErr, "validate execution mode for %s", tc.file)
		require.Equal(t, tc.wantNonTx, nonTx, "execution mode mismatch for %s", tc.file)
	}
}

func TestAPIKeyRepository_GetByKeyForAuth_PreservesSelfOperatedGroup_SQLite(t *testing.T) {
	repo, client := newAPIKeyRepoSQLite(t)
	ctx := context.Background()
	subsiteID := int64(77)

	u, err := service.CreateUserSQL(ctx, client, &service.User{Email: "getbykey-selfop@test.com", PasswordHash: "hash", Role: service.RoleUser, Status: service.StatusActive, Concurrency: 5, SubsiteID: service.UserPtr[int64](subsiteID)})
	require.NoError(t, err)

	groupRepo := newGroupRepositoryWithSQL(client, repo.sql)
	modeBonus := service.SubsiteFundingModeBonusOnly
	g := &service.Group{
		Name:                    "g-selfop-auth",
		Platform:                service.PlatformOpenAI,
		Status:                  service.StatusActive,
		SubscriptionType:        service.SubscriptionTypeStandard,
		RateMultiplier:          1.25,
		SubsiteID:               &subsiteID,
		SelfOperatedFundingMode: &modeBonus,
	}
	require.NoError(t, groupRepo.Create(ctx, g))

	key := &service.APIKey{
		UserID:  u.ID,
		Key:     "test-key-selfop-auth-proj",
		Name:    "Self-Operated Auth Key",
		GroupID: &g.ID,
		Status:  service.StatusActive,
	}
	require.NoError(t, repo.Create(ctx, key))

	got, err := repo.GetByKeyForAuth(ctx, key.Key)
	require.NoError(t, err)
	require.NotNil(t, got.Group)
	require.NotNil(t, got.Group.SubsiteID)
	require.Equal(t, subsiteID, *got.Group.SubsiteID)
	require.NotNil(t, got.Group.SelfOperatedFundingMode)
	require.Equal(t, service.SubsiteFundingModeBonusOnly, *got.Group.SelfOperatedFundingMode)
	require.True(t, got.Group.IsSelfOperated())
	require.Equal(t, service.SubsiteFundingModeBonusOnly, got.Group.NormalizedSelfOperatedFundingMode())
}

func TestGroupAndAccountRepositories_SelfOperatedIsolation_SQLite(t *testing.T) {
	client := newSelfOperatedSQLiteClient(t, "file:self_operated_iso?mode=memory&cache=shared")
	ctx := context.Background()

	groupRepo := newGroupRepositoryWithSQL(client, nil)
	var scopedGroupRepo service.SubsiteScopedGroupRepository = groupRepo
	accountRepo := newAccountRepositoryWithSQL(client, nil, nil)
	var scopedAccountRepo service.SubsiteScopedAccountRepository = accountRepo

	sub1 := int64(101)
	sub2 := int64(202)
	modeBonus := service.SubsiteFundingModeBonusOnly
	modeBal := service.SubsiteFundingModeBalanceOnly

	mainGroup := &service.Group{
		Name:             "main-openai",
		Platform:         service.PlatformOpenAI,
		Status:           service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard,
		RateMultiplier:   1.0,
	}
	require.NoError(t, groupRepo.Create(ctx, mainGroup))

	sub1Group := &service.Group{
		Name:                    "sub1-openai",
		Platform:                service.PlatformOpenAI,
		Status:                  service.StatusActive,
		SubscriptionType:        service.SubscriptionTypeStandard,
		RateMultiplier:          1.5,
		SubsiteID:               &sub1,
		SelfOperatedFundingMode: &modeBonus,
	}
	require.NoError(t, groupRepo.Create(ctx, sub1Group))

	// Update funding mode on self-operated group
	sub1Group.SelfOperatedFundingMode = &modeBal
	require.NoError(t, groupRepo.Update(ctx, sub1Group))
	reloadedGroup, err := scopedGroupRepo.GetByIDForSubsite(ctx, sub1Group.ID, sub1)
	require.NoError(t, err)
	require.NotNil(t, reloadedGroup.SubsiteID)
	require.Equal(t, sub1, *reloadedGroup.SubsiteID)
	require.NotNil(t, reloadedGroup.SelfOperatedFundingMode)
	require.Equal(t, service.SubsiteFundingModeBalanceOnly, *reloadedGroup.SelfOperatedFundingMode)

	_, err = scopedGroupRepo.GetByIDForSubsite(ctx, sub1Group.ID, sub2)
	require.ErrorIs(t, err, service.ErrGroupNotFound)

	mainOnlyGroups, _, err := groupRepo.ListWithGroupFilters(ctx, pagination.PaginationParams{Page: 1, PageSize: 20}, service.GroupListFilters{MainSiteOnly: true})
	require.NoError(t, err)
	require.Len(t, mainOnlyGroups, 1)
	require.Equal(t, mainGroup.ID, mainOnlyGroups[0].ID)

	sub1Groups, _, err := scopedGroupRepo.ListBySubsiteID(ctx, sub1, pagination.PaginationParams{Page: 1, PageSize: 20}, "", "", "")
	require.NoError(t, err)
	require.Len(t, sub1Groups, 1)
	require.Equal(t, sub1Group.ID, sub1Groups[0].ID)

	// Accounts: main, sub1, sub2
	mainAcc := &service.Account{
		Name:        "main-acc",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Concurrency: 5,
		Priority:    1,
		Status:      service.StatusActive,
		Schedulable: true,
	}
	require.NoError(t, accountRepo.Create(ctx, mainAcc))

	sub1Acc := &service.Account{
		Name:        "sub1-acc",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Concurrency: 5,
		Priority:    1,
		Status:      service.StatusActive,
		Schedulable: true,
		SubsiteID:   &sub1,
	}
	require.NoError(t, accountRepo.Create(ctx, sub1Acc))

	sub2Acc := &service.Account{
		Name:        "sub2-acc",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Concurrency: 5,
		Priority:    1,
		Status:      service.StatusActive,
		Schedulable: true,
		SubsiteID:   &sub2,
	}
	require.NoError(t, accountRepo.Create(ctx, sub2Acc))

	// Even if mis-bound in account_groups, queryAccountsByGroup (exercised via ListByGroup on SQLite) enforces subsite_id parity
	require.NoError(t, insertAccountGroups(ctx, client, []service.AccountGroup{
		{AccountID: mainAcc.ID, GroupID: mainGroup.ID, Priority: 1},
		{AccountID: sub1Acc.ID, GroupID: mainGroup.ID, Priority: 2},
		{AccountID: sub1Acc.ID, GroupID: sub1Group.ID, Priority: 1},
		{AccountID: sub2Acc.ID, GroupID: sub1Group.ID, Priority: 2},
		{AccountID: mainAcc.ID, GroupID: sub1Group.ID, Priority: 3},
	}))

	mainSched, err := accountRepo.ListByGroup(ctx, mainGroup.ID)
	require.NoError(t, err)
	require.Len(t, mainSched, 1)
	require.Equal(t, mainAcc.ID, mainSched[0].ID)

	sub1Sched, err := accountRepo.ListByGroup(ctx, sub1Group.ID)
	require.NoError(t, err)
	require.Len(t, sub1Sched, 1)
	require.Equal(t, sub1Acc.ID, sub1Sched[0].ID)

	// Verify global schedulable queries emit subsite_id IS NULL and group scheduling emits subsite parity via sqlmock
	pgCounter := &countingQueryMatcher{}
	pgMockRepo, pgMock := newModelAvailabilityCandidateRepo(t, pgCounter)
	emptyAccountRows := sqlmock.NewRows([]string{"id"})
	var capturedSQLs []string
	pgCounter.sql = new(string)
	for _, call := range []struct {
		name string
		fn   func() error
		want string
	}{
		{
			name: "ListSchedulableByPlatform",
			fn: func() error {
				pgMock.ExpectQuery("accounts").WillReturnRows(emptyAccountRows)
				_, err := pgMockRepo.ListSchedulableByPlatform(ctx, service.PlatformOpenAI)
				return err
			},
			want: `subsite_id IS NULL`,
		},
		{
			name: "ListSchedulableByPlatforms",
			fn: func() error {
				pgMock.ExpectQuery("accounts").WillReturnRows(sqlmock.NewRows([]string{"id"}))
				_, err := pgMockRepo.ListSchedulableByPlatforms(ctx, []string{service.PlatformOpenAI})
				return err
			},
			want: `subsite_id IS NULL`,
		},
		{
			name: "ListSchedulableUngroupedByPlatform",
			fn: func() error {
				pgMock.ExpectQuery("accounts").WillReturnRows(sqlmock.NewRows([]string{"id"}))
				_, err := pgMockRepo.ListSchedulableUngroupedByPlatform(ctx, service.PlatformOpenAI)
				return err
			},
			want: `subsite_id IS NULL`,
		},
		{
			name: "ListSchedulableUngroupedByPlatforms",
			fn: func() error {
				pgMock.ExpectQuery("accounts").WillReturnRows(sqlmock.NewRows([]string{"id"}))
				_, err := pgMockRepo.ListSchedulableUngroupedByPlatforms(ctx, []string{service.PlatformOpenAI})
				return err
			},
			want: `subsite_id IS NULL`,
		},
		{
			name: "ListSchedulableByGroupID",
			fn: func() error {
				pgMock.ExpectQuery("account_groups").WillReturnRows(sqlmock.NewRows([]string{"id"}))
				_, err := pgMockRepo.ListSchedulableByGroupID(ctx, sub1Group.ID)
				return err
			},
			want: `SELECT g.subsite_id FROM groups g WHERE g.id =`,
		},
	} {
		require.NoError(t, call.fn(), call.name)
		capturedSQLs = append(capturedSQLs, *pgCounter.sql)
		require.Contains(t, *pgCounter.sql, call.want, call.name)
	}
	require.Len(t, capturedSQLs, 5)
	require.NoError(t, pgMock.ExpectationsWereMet())

	// Scoped account reads
	gotSub1Acc, err := scopedAccountRepo.GetByIDForSubsite(ctx, sub1Acc.ID, sub1)
	require.NoError(t, err)
	require.NotNil(t, gotSub1Acc.SubsiteID)
	require.Equal(t, sub1, *gotSub1Acc.SubsiteID)

	_, err = scopedAccountRepo.GetByIDForSubsite(ctx, sub1Acc.ID, sub2)
	require.ErrorIs(t, err, service.ErrAccountNotFound)

	sub1AccList, _, err := scopedAccountRepo.ListBySubsiteID(ctx, sub1, pagination.PaginationParams{Page: 1, PageSize: 20}, "", "", "", "")
	require.NoError(t, err)
	require.Len(t, sub1AccList, 1)
	require.Equal(t, sub1Acc.ID, sub1AccList[0].ID)

	allSelfOpAccs, _, err := scopedAccountRepo.ListAllSelfOperated(ctx, nil, pagination.PaginationParams{Page: 1, PageSize: 20}, "", "", "", "")
	require.NoError(t, err)
	require.Len(t, allSelfOpAccs, 2)
}

func TestAccountRepository_ListBySubsiteIDWithFilters_GroupSortAndUpstreamHost(t *testing.T) {
	client := newSelfOperatedSQLiteClient(t, "file:self_operated_list_filters?mode=memory&cache=shared")
	ctx := context.Background()

	groupRepo := newGroupRepositoryWithSQL(client, nil)
	accountRepo := newAccountRepositoryWithSQL(client, nil, nil)
	var filteredRepo service.SubsiteFilteredAccountRepository = accountRepo

	sub1 := int64(101)
	sub2 := int64(202)
	modeBal := service.SubsiteFundingModeBalanceOnly

	mainGroup := &service.Group{
		Name:             "main-g-filter",
		Platform:         service.PlatformOpenAI,
		Status:           service.StatusActive,
		SubscriptionType: service.SubscriptionTypeStandard,
		RateMultiplier:   1.0,
	}
	require.NoError(t, groupRepo.Create(ctx, mainGroup))

	sub1Group := &service.Group{
		Name:                    "sub1-g-filter",
		Platform:                service.PlatformOpenAI,
		Status:                  service.StatusActive,
		SubscriptionType:        service.SubscriptionTypeStandard,
		RateMultiplier:          1.2,
		SubsiteID:               &sub1,
		SelfOperatedFundingMode: &modeBal,
	}
	require.NoError(t, groupRepo.Create(ctx, sub1Group))

	accAlpha := &service.Account{
		Name:        "alpha-bound",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Concurrency: 5,
		Priority:    10,
		Status:      service.StatusActive,
		Schedulable: true,
		SubsiteID:   &sub1,
	}
	require.NoError(t, accountRepo.Create(ctx, accAlpha))
	accBeta := &service.Account{
		Name:        "beta-ungrouped",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Concurrency: 5,
		Priority:    50,
		Status:      service.StatusActive,
		Schedulable: true,
		SubsiteID:   &sub1,
	}
	require.NoError(t, accountRepo.Create(ctx, accBeta))
	accOtherSub := &service.Account{
		Name:        "other-subsite",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Concurrency: 5,
		Priority:    99,
		Status:      service.StatusActive,
		Schedulable: true,
		SubsiteID:   &sub2,
	}
	require.NoError(t, accountRepo.Create(ctx, accOtherSub))

	// Bind accAlpha to sub1Group (and simulate a mis-bound mainGroup link to verify defense-in-depth).
	require.NoError(t, insertAccountGroups(ctx, client, []service.AccountGroup{
		{AccountID: accAlpha.ID, GroupID: sub1Group.ID, Priority: 1},
		{AccountID: accAlpha.ID, GroupID: mainGroup.ID, Priority: 2},
	}))

	// 1. Owned group filter returns only accAlpha
	boundList, boundPage, err := filteredRepo.ListBySubsiteIDWithFilters(ctx, sub1, pagination.PaginationParams{Page: 1, PageSize: 20}, service.SubsiteAccountListFilter{
		GroupID: sub1Group.ID,
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), boundPage.Total)
	require.Len(t, boundList, 1)
	require.Equal(t, accAlpha.ID, boundList[0].ID)

	// 2. Ungrouped filter returns only accBeta
	ungroupedList, ungroupedPage, err := filteredRepo.ListBySubsiteIDWithFilters(ctx, sub1, pagination.PaginationParams{Page: 1, PageSize: 20}, service.SubsiteAccountListFilter{
		GroupID: service.AccountListGroupUngrouped,
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), ungroupedPage.Total)
	require.Len(t, ungroupedList, 1)
	require.Equal(t, accBeta.ID, ungroupedList[0].ID)

	// 3. Defense-in-depth: filtering by mainGroup ID returns 0 rows even if a stale account_groups row exists
	foreignList, foreignPage, err := filteredRepo.ListBySubsiteIDWithFilters(ctx, sub1, pagination.PaginationParams{Page: 1, PageSize: 20}, service.SubsiteAccountListFilter{
		GroupID: mainGroup.ID,
	})
	require.NoError(t, err)
	require.Equal(t, int64(0), foreignPage.Total)
	require.Empty(t, foreignList)

	// 4. Sort by priority desc puts accBeta (50) before accAlpha (10)
	sortedDesc, _, err := filteredRepo.ListBySubsiteIDWithFilters(ctx, sub1, pagination.PaginationParams{
		Page:      1,
		PageSize:  20,
		SortBy:    "priority",
		SortOrder: "desc",
	}, service.SubsiteAccountListFilter{})
	require.NoError(t, err)
	require.Len(t, sortedDesc, 2)
	require.Equal(t, accBeta.ID, sortedDesc[0].ID)
	require.Equal(t, accAlpha.ID, sortedDesc[1].ID)

	// 5. Upstream host SQL predicate emits normalized host filter + subsite_id filter (Postgres dialect via sqlmock)
	var capturedCountSQL string
	pgCounter := &countingQueryMatcher{sql: &capturedCountSQL}
	pgMockRepo, pgMock := newModelAvailabilityCandidateRepo(t, pgCounter)
	pgMock.ExpectQuery("accounts").WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	pgMock.ExpectQuery("accounts").WillReturnRows(sqlmock.NewRows([]string{"id"}))
	hostItems, hostPage, err := pgMockRepo.ListBySubsiteIDWithFilters(ctx, sub1, pagination.PaginationParams{
		Page:      1,
		PageSize:  20,
		SortBy:    "priority",
		SortOrder: "desc",
	}, service.SubsiteAccountListFilter{
		UpstreamHost: "https://API.Relay.Test:443/v1",
	})
	require.NoError(t, err)
	require.Empty(t, hostItems)
	require.Equal(t, int64(0), hostPage.Total)
	require.NoError(t, pgMock.ExpectationsWereMet())
	require.Contains(t, capturedCountSQL, `subsite_id`)
	require.Contains(t, capturedCountSQL, `regexp_replace`)
	require.Contains(t, capturedCountSQL, `ORDER BY`)
}

func TestListModelAvailabilityCandidates_ProjectedSQL_EnforcesSubsiteIsolation(t *testing.T) {
	// Grouped path enforces a.subsite_id IS NOT DISTINCT FROM g.subsite_id
	{
		var captured string
		counter := &countingQueryMatcher{sql: &captured}
		repo, mock := newModelAvailabilityCandidateRepo(t, counter)
		mock.ExpectQuery("model availability candidates").
			WillReturnRows(addOAuthCandidateRow(modelAvailabilityCandidateRow()))
		gid := int64(42)
		_, err := repo.ListModelAvailabilityCandidates(context.Background(), &gid, []string{service.PlatformOpenAI}, false)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
		norm := normalizeSQLWhitespace(captured)
		require.Contains(t, norm, "JOIN groups g ON g.id = ag.group_id AND g.deleted_at IS NULL")
		require.Contains(t, norm, "a.subsite_id IS NOT DISTINCT FROM g.subsite_id")
	}

	// Ungrouped path enforces a.subsite_id IS NULL
	{
		var captured string
		counter := &countingQueryMatcher{sql: &captured}
		repo, mock := newModelAvailabilityCandidateRepo(t, counter)
		mock.ExpectQuery("model availability candidates").
			WillReturnRows(modelAvailabilityCandidateRow())
		_, err := repo.ListModelAvailabilityCandidates(context.Background(), nil, []string{service.PlatformOpenAI}, false)
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
		norm := normalizeSQLWhitespace(captured)
		require.Contains(t, norm, "a.subsite_id IS NULL")
	}
}

func TestUsageLogInsert_PreservesSubsiteSelfOperatedFields(t *testing.T) {
	subsiteID := int64(55)
	fundingMode := service.SubsiteFundingModeBonusOnly
	log := &service.UsageLog{
		UserID:               1,
		APIKeyID:             2,
		AccountID:            3,
		RequestID:            "req-selfop-1",
		Model:                "gpt-5",
		SubsiteID:            &subsiteID,
		SubsiteFundingMode:   &fundingMode,
		SubsiteBonusDeducted: 1.25,
	}
	prepared := prepareUsageLogInsert(log)
	require.Len(t, prepared.args, len(usageLogInsertArgTypes))
	require.Equal(t, "bigint", usageLogInsertArgTypes[len(usageLogInsertArgTypes)-8])
	require.Equal(t, "text", usageLogInsertArgTypes[len(usageLogInsertArgTypes)-7])
	require.Equal(t, "numeric", usageLogInsertArgTypes[len(usageLogInsertArgTypes)-6])
	require.Equal(t, &subsiteID, prepared.args[len(prepared.args)-8])
	require.Equal(t, &fundingMode, prepared.args[len(prepared.args)-7])
	require.Equal(t, 1.25, prepared.args[len(prepared.args)-6])

	key := usageLogBatchKey(prepared.requestID, log.APIKeyID)
	batchQuery, batchArgs := buildUsageLogBatchInsertQuery([]string{key}, map[string]usageLogInsertPrepared{key: prepared})
	require.Contains(t, batchQuery, "subsite_bonus_deducted")
	require.Len(t, batchArgs, len(usageLogInsertArgTypes)+1)

	bestEffortQuery, bestEffortArgs := buildUsageLogBestEffortInsertQuery([]usageLogInsertPrepared{prepared})
	require.Contains(t, bestEffortQuery, "subsite_funding_mode")
	require.Len(t, bestEffortArgs, len(usageLogInsertArgTypes))
}

func TestGroupAndAccountRepositories_SoftDeletedGroupDoesNotLeakIntoSubsiteAccountBindings_SQLite(t *testing.T) {
	client := newSelfOperatedSQLiteClient(t, "file:self_operated_soft_del_group?mode=memory&cache=shared")
	ctx := context.Background()

	groupRepo := newGroupRepositoryWithSQL(client, nil)
	accountRepo := newAccountRepositoryWithSQL(client, nil, nil)

	sub1 := int64(301)
	sub2 := int64(302)
	modeBal := service.SubsiteFundingModeBalanceOnly

	gDeleteForSubsite := &service.Group{
		Name:                    "sub301-to-delete",
		Platform:                service.PlatformOpenAI,
		Status:                  service.StatusActive,
		SubscriptionType:        service.SubscriptionTypeStandard,
		RateMultiplier:          1.0,
		SubsiteID:               &sub1,
		SelfOperatedFundingMode: &modeBal,
	}
	gLive := &service.Group{
		Name:                    "sub301-live",
		Platform:                service.PlatformOpenAI,
		Status:                  service.StatusActive,
		SubscriptionType:        service.SubscriptionTypeStandard,
		RateMultiplier:          1.0,
		SubsiteID:               &sub1,
		SelfOperatedFundingMode: &modeBal,
	}
	gLegacyOrphan := &service.Group{
		Name:                    "sub301-legacy-orphan",
		Platform:                service.PlatformOpenAI,
		Status:                  service.StatusActive,
		SubscriptionType:        service.SubscriptionTypeStandard,
		RateMultiplier:          1.0,
		SubsiteID:               &sub1,
		SelfOperatedFundingMode: &modeBal,
	}
	gForeign := &service.Group{
		Name:                    "sub302-foreign",
		Platform:                service.PlatformOpenAI,
		Status:                  service.StatusActive,
		SubscriptionType:        service.SubscriptionTypeStandard,
		RateMultiplier:          1.0,
		SubsiteID:               &sub2,
		SelfOperatedFundingMode: &modeBal,
	}
	for _, g := range []*service.Group{gDeleteForSubsite, gLive, gLegacyOrphan, gForeign} {
		require.NoError(t, groupRepo.Create(ctx, g))
	}

	acc1 := &service.Account{
		Name:        "sub301-acc-1",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 5,
		Priority:    10,
		SubsiteID:   &sub1,
		Credentials: map[string]any{"api_key": "test-key-must-not-leak-1"},
	}
	acc2 := &service.Account{
		Name:        "sub301-acc-orphan-only",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 5,
		Priority:    10,
		SubsiteID:   &sub1,
		Credentials: map[string]any{"api_key": "test-key-must-not-leak-2"},
	}
	require.NoError(t, accountRepo.Create(ctx, acc1))
	require.NoError(t, accountRepo.Create(ctx, acc2))
	require.NoError(t, insertAccountGroups(ctx, client, []service.AccountGroup{
		{AccountID: acc1.ID, GroupID: gDeleteForSubsite.ID, Priority: 1},
		{AccountID: acc1.ID, GroupID: gLive.ID, Priority: 2},
		{AccountID: acc1.ID, GroupID: gLegacyOrphan.ID, Priority: 3},
		{AccountID: acc1.ID, GroupID: gForeign.ID, Priority: 4},
		{AccountID: acc2.ID, GroupID: gLegacyOrphan.ID, Priority: 1},
	}))

	// 1. DeleteForSubsite rejects wrong subsite and cleans account_groups atomically for the owner.
	require.ErrorIs(t, groupRepo.DeleteForSubsite(ctx, gDeleteForSubsite.ID, sub2), service.ErrGroupNotFound)
	require.NoError(t, groupRepo.DeleteForSubsite(ctx, gDeleteForSubsite.ID, sub1))

	// 2. Simulate pre-existing production orphan data: soft-delete gLegacyOrphan via raw SQL
	// without deleting its account_groups rows.
	_, err := client.ExecContext(ctx, "UPDATE groups SET deleted_at = CURRENT_TIMESTAMP WHERE id = $1", gLegacyOrphan.ID)
	require.NoError(t, err)

	// 3. ListBySubsiteIDWithFilters must omit deleted AND foreign group IDs and return only live owned group IDs.
	listed, pageRes, err := accountRepo.ListBySubsiteIDWithFilters(ctx, sub1, pagination.PaginationParams{Page: 1, PageSize: 20}, service.SubsiteAccountListFilter{})
	require.NoError(t, err)
	require.Equal(t, int64(2), pageRes.Total)
	byID := make(map[int64]service.Account, len(listed))
	for _, item := range listed {
		byID[item.ID] = item
	}
	require.Equal(t, []int64{gLive.ID}, byID[acc1.ID].GroupIDs)
	require.Len(t, byID[acc1.ID].AccountGroups, 1)
	require.Empty(t, byID[acc2.ID].GroupIDs, "account whose only binding is a soft-deleted group must report empty group_ids")
	require.Empty(t, byID[acc2.ID].AccountGroups)

	// 4. Ungrouped filter must include acc2 even when an orphaned account_groups row points to a soft-deleted group.
	ungrouped, ungroupedPage, err := accountRepo.ListBySubsiteIDWithFilters(ctx, sub1, pagination.PaginationParams{Page: 1, PageSize: 20}, service.SubsiteAccountListFilter{
		GroupID: service.AccountListGroupUngrouped,
	})
	require.NoError(t, err)
	require.Equal(t, int64(1), ungroupedPage.Total)
	require.Len(t, ungrouped, 1)
	require.Equal(t, acc2.ID, ungrouped[0].ID)

	// 5. GroupRepo.Delete also cleans account_groups so acc1 becomes ungrouped for sub1 cleanly.
	require.NoError(t, groupRepo.Delete(ctx, gLive.ID))
	ungroupedAfter, _, err := accountRepo.ListBySubsiteIDWithFilters(ctx, sub1, pagination.PaginationParams{Page: 1, PageSize: 20}, service.SubsiteAccountListFilter{
		GroupID: service.AccountListGroupUngrouped,
	})
	require.NoError(t, err)
	require.Len(t, ungroupedAfter, 2)

	// 6. GetByIDForSubsite also omits deleted and cross-subsite groups.
	gotAcc1, err := accountRepo.GetByIDForSubsite(ctx, acc1.ID, sub1)
	require.NoError(t, err)
	require.Empty(t, gotAcc1.GroupIDs)

	// 7. GetOwnershipIncludingDeleted distinguishes live, soft-deleted, cross-tenant, and missing rows.
	ownerSub, deleted, exists, err := groupRepo.GetOwnershipIncludingDeleted(ctx, gLegacyOrphan.ID)
	require.NoError(t, err)
	require.True(t, exists)
	require.True(t, deleted)
	require.NotNil(t, ownerSub)
	require.Equal(t, sub1, *ownerSub)

	ownerSub, deleted, exists, err = groupRepo.GetOwnershipIncludingDeleted(ctx, gForeign.ID)
	require.NoError(t, err)
	require.True(t, exists)
	require.False(t, deleted)
	require.NotNil(t, ownerSub)
	require.Equal(t, sub2, *ownerSub)

	_, _, exists, err = groupRepo.GetOwnershipIncludingDeleted(ctx, 999999)
	require.NoError(t, err)
	require.False(t, exists)

	batchDelRes, err := accountRepo.BatchUpdateForSubsite(ctx, sub1, []int64{acc2.ID}, "delete", nil)
	require.NoError(t, err)
	require.Equal(t, []int64{acc2.ID}, batchDelRes.SuccessIDs)
	accOwnerSub, accDeleted, accExists, err := accountRepo.GetOwnershipIncludingDeleted(ctx, acc2.ID)
	require.NoError(t, err)
	require.True(t, accExists)
	require.True(t, accDeleted)
	require.NotNil(t, accOwnerSub)
	require.Equal(t, sub1, *accOwnerSub)
}

func TestAccountRepository_SubsiteOperationalStatusFiltersAndProxyLoad_SQLite(t *testing.T) {
	client := newSelfOperatedSQLiteClient(t, "file:self_operated_status_filters?mode=memory&cache=shared")
	ctx := context.Background()

	accountRepo := newAccountRepositoryWithSQL(client, nil, nil)
	proxyRepo := newProxyRepositoryWithSQL(client, nil)

	sub1 := int64(401)
	sub2 := int64(402)
	now := time.Now().UTC()
	future := now.Add(15 * time.Minute)
	past := now.Add(-15 * time.Minute)

	ownedProxy := &service.Proxy{
		Name:      "Sub401 Egress",
		Protocol:  "http",
		Host:      "203.0.113.10",
		Port:      8080,
		Status:    service.StatusActive,
		SubsiteID: &sub1,
	}
	require.NoError(t, proxyRepo.Create(ctx, ownedProxy))

	foreignProxy := &service.Proxy{
		Name:      "Sub402 Foreign",
		Protocol:  "http",
		Host:      "203.0.113.20",
		Port:      8080,
		Status:    service.StatusActive,
		SubsiteID: &sub2,
	}
	require.NoError(t, proxyRepo.Create(ctx, foreignProxy))

	accRateSync := &service.Account{
		Name:        "acc-rate-sync-pool",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 10,
		Priority:    50,
		SubsiteID:   &sub1,
		ProxyID:     &ownedProxy.ID,
		Credentials: map[string]any{"api_key": "local-test-val-1", "pool_mode": true},
		Extra: map[string]any{
			service.UpstreamBillingProbeEnabledExtraKey:    true,
			service.UpstreamBillingRateSyncEnabledExtraKey: true,
			service.UpstreamBillingProbeExtraKey: map[string]any{
				"status":                    "ok",
				"rate_sync_rejected_reason": "spike_blocked",
			},
			service.UpstreamBalanceAlertStateExtraKey: map[string]any{
				"alerting": true,
			},
		},
	}
	accOverloaded := &service.Account{
		Name:          "acc-overloaded-expired",
		Platform:      service.PlatformAnthropic,
		Type:          service.AccountTypeAPIKey,
		Status:        service.StatusActive,
		Schedulable:   true,
		OverloadUntil: &future,
		ExpiresAt:     &past,
		Concurrency:   10,
		Priority:      50,
		SubsiteID:     &sub1,
		ProxyID:       &foreignProxy.ID, // cross-tenant proxy must never hydrate on GetByIDForSubsite
		Credentials:   map[string]any{"api_key": "local-test-val-2"},
	}
	accPaused := &service.Account{
		Name:        "acc-paused-guards",
		Platform:    service.PlatformAnthropic,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: false,
		Concurrency: 10,
		Priority:    50,
		SubsiteID:   &sub1,
		Credentials: map[string]any{"api_key": "local-test-val-3"},
		Extra: map[string]any{
			service.UpstreamRateGuardPauseExtraKey: map[string]any{"reason": "exceeded_custom_threshold"},
			service.UpstreamBalancePauseExtraKey:   map[string]any{"threshold": 5.0},
			service.ChanshuiQualityPausesExtraKey:  map[string]any{"plan_1": map[string]any{"reason": "degraded"}},
		},
	}
	for _, acc := range []*service.Account{accRateSync, accOverloaded, accPaused} {
		require.NoError(t, accountRepo.Create(ctx, acc))
	}

	assertFilterMatches := func(status string, expectedID int64) {
		t.Helper()
		items, pageRes, err := accountRepo.ListBySubsiteIDWithFilters(
			ctx,
			sub1,
			pagination.PaginationParams{Page: 1, PageSize: 20},
			service.SubsiteAccountListFilter{Status: status},
		)
		require.NoError(t, err, "status=%s", status)
		require.Equal(t, int64(1), pageRes.Total, "status=%s", status)
		require.Len(t, items, 1, "status=%s", status)
		require.Equal(t, expectedID, items[0].ID, "status=%s", status)
	}

	assertFilterMatches("rate_sync_enabled", accRateSync.ID)
	assertFilterMatches("probe_enabled", accRateSync.ID)
	assertFilterMatches("rate_sync_anomaly", accRateSync.ID)
	assertFilterMatches("balance_alerting", accRateSync.ID)
	assertFilterMatches("pool_mode", accRateSync.ID)
	assertFilterMatches("overloaded", accOverloaded.ID)
	assertFilterMatches("expired", accOverloaded.ID)
	assertFilterMatches("rate_guard_paused", accPaused.ID)
	assertFilterMatches("balance_paused", accPaused.ID)
	assertFilterMatches("quality_paused", accPaused.ID)

	// #1236: rate_probe_failed & anomalous status filters
	accProbeFailed := &service.Account{
		Name:        "sub1-probe-failed",
		Platform:    service.PlatformAnthropic,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 5,
		Priority:    50,
		SubsiteID:   &sub1,
		Credentials: map[string]any{"api_key": "local-test-val-4"},
		Extra: map[string]any{
			service.UpstreamBillingProbeExtraKey: map[string]any{
				"status":     service.UpstreamBillingProbeStatusFailed,
				"last_error": "timeout",
			},
		},
	}
	accHealthy := &service.Account{
		Name:        "sub1-healthy",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 5,
		Priority:    50,
		SubsiteID:   &sub1,
		Credentials: map[string]any{"api_key": "local-test-val-5"},
		Extra:       map[string]any{},
	}
	require.NoError(t, accountRepo.Create(ctx, accProbeFailed))
	require.NoError(t, accountRepo.Create(ctx, accHealthy))

	assertFilterMatches("rate_probe_failed", accProbeFailed.ID)

	anomalousItems, anomalousPage, err := accountRepo.ListBySubsiteIDWithFilters(
		ctx,
		sub1,
		pagination.PaginationParams{Page: 1, PageSize: 20},
		service.SubsiteAccountListFilter{Status: "anomalous"},
	)
	require.NoError(t, err)
	require.Equal(t, int64(4), anomalousPage.Total)
	require.Len(t, anomalousItems, 4)
	anomalousIDs := make(map[int64]bool, len(anomalousItems))
	for _, it := range anomalousItems {
		anomalousIDs[it.ID] = true
	}
	require.True(t, anomalousIDs[accRateSync.ID])
	require.True(t, anomalousIDs[accOverloaded.ID])
	require.True(t, anomalousIDs[accPaused.ID])
	require.True(t, anomalousIDs[accProbeFailed.ID])
	require.False(t, anomalousIDs[accHealthy.ID])

	// GetByIDForSubsite loads owned Proxy and rejects hydrating cross-tenant Proxy.
	gotOwned, err := accountRepo.GetByIDForSubsite(ctx, accRateSync.ID, sub1)
	require.NoError(t, err)
	require.NotNil(t, gotOwned.Proxy)
	require.Equal(t, ownedProxy.Name, gotOwned.Proxy.Name)

	gotForeignProxy, err := accountRepo.GetByIDForSubsite(ctx, accOverloaded.ID, sub1)
	require.NoError(t, err)
	require.Nil(t, gotForeignProxy.Proxy, "cross-tenant proxy must never hydrate on GetByIDForSubsite")
}

func TestLockAndMergeAccountProbeExtra_PreservesChanshuiQualityPauses(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
	t.Cleanup(func() { _ = client.Close() })

	mock.ExpectQuery(`(?s)SELECT.*FOR NO KEY UPDATE`).
		WithArgs(int64(77), service.PlatformOpenAI, service.AccountTypeAPIKey, mustCredentialsCASParam(t, map[string]any{"api_key": "local-test-val"}), nil).
		WillReturnRows(sqlmock.NewRows([]string{
			"identity_unchanged", "ollama_group_unchanged", "ollama_proxy_unchanged",
			"enabled", "rate_sync_enabled", "snapshot",
			"ollama_session", "ollama_auto", "ollama_snapshot",
			"current_extra", "custom_usage_secrets", "sealed", "credentials_cipher",
		}).AddRow(
			true, false, true,
			nil, nil, nil,
			nil, nil, nil,
			[]byte(`{"chanshui_quality_pauses":{"plan_7":{"reason":"degraded"}}}`),
			nil, false, "",
		))

	account := &service.Account{
		ID:          77,
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Credentials: map[string]any{"api_key": "local-test-val"},
		Extra:       map[string]any{},
	}
	merged, err := lockAndMergeAccountProbeExtra(context.Background(), client, account, nil, nil)
	require.NoError(t, err)
	require.Equal(t, map[string]any{"plan_7": map[string]any{"reason": "degraded"}}, merged[service.ChanshuiQualityPausesExtraKey])
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestSubsiteRepository_ListSubsiteBonusBalances_EmptyZeroQueryAndBatch(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	repo, ok := NewSubsiteRepository(db).(*subsiteRepository)
	require.True(t, ok)
	ctx := context.Background()

	// Empty userIDs must perform ZERO DB queries.
	emptyRes, err := repo.ListSubsiteBonusBalances(ctx, 77, nil)
	require.NoError(t, err)
	require.Empty(t, emptyRes)
	require.NoError(t, mock.ExpectationsWereMet())

	// Non-empty userIDs executes a single batched query and omits <=0 balances.
	mock.ExpectQuery(regexp.QuoteMeta(`SELECT user_id, COALESCE(balance, 0)::text FROM subsite_bonus_wallets WHERE subsite_id = $1 AND user_id = ANY($2)`)).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "balance"}).
			AddRow(int64(10), "12.50000000").
			AddRow(int64(11), "0"))
	got, err := repo.ListSubsiteBonusBalances(ctx, 77, []int64{10, 11, 10})
	require.NoError(t, err)
	require.Equal(t, map[int64]float64{10: 12.5}, got)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestAccountRepository_ListOverviewProjectionBySubsiteID_ZeroCredentialDecryption(t *testing.T) {
	ctx := context.Background()
	client := newSelfOperatedSQLiteClient(t, "file:self_operated_overview_proj?mode=memory&cache=shared")
	groupRepo := newGroupRepositoryWithSQL(client, nil)
	accountRepo := newAccountRepositoryWithSQL(client, nil, nil)

	sub1 := int64(77)
	sub2 := int64(88)
	modeBal := service.SubsiteFundingModeBalanceOnly

	gOwned := &service.Group{
		Name:                    "Self Group",
		Platform:                service.PlatformOpenAI,
		Status:                  service.StatusActive,
		SubscriptionType:        service.SubscriptionTypeStandard,
		RateMultiplier:          1.0,
		SubsiteID:               &sub1,
		SelfOperatedFundingMode: &modeBal,
	}
	gForeign := &service.Group{
		Name:                    "Foreign Group",
		Platform:                service.PlatformOpenAI,
		Status:                  service.StatusActive,
		SubscriptionType:        service.SubscriptionTypeStandard,
		RateMultiplier:          1.0,
		SubsiteID:               &sub2,
		SelfOperatedFundingMode: &modeBal,
	}
	require.NoError(t, groupRepo.Create(ctx, gOwned))
	require.NoError(t, groupRepo.Create(ctx, gForeign))

	accOwned := &service.Account{
		Name:        "Self-APIKey",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 5,
		Priority:    10,
		SubsiteID:   &sub1,
		Credentials: map[string]any{
			"base_url": "https://user:secret@Relay.Partner.Test:8443/v1",
			"api_key":  "never-selected-value",
		},
		Extra: map[string]any{
			service.UpstreamBillingProbeExtraKey: map[string]any{
				"status":     "failed",
				"last_error": "timeout",
			},
		},
	}
	accForeign := &service.Account{
		Name:        "Other-Subsite",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 5,
		Priority:    10,
		SubsiteID:   &sub2,
		Credentials: map[string]any{"base_url": "https://other.test"},
	}
	require.NoError(t, accountRepo.Create(ctx, accOwned))
	require.NoError(t, accountRepo.Create(ctx, accForeign))
	require.NoError(t, insertAccountGroups(ctx, client, []service.AccountGroup{
		{AccountID: accOwned.ID, GroupID: gOwned.ID, Priority: 1},
		{AccountID: accOwned.ID, GroupID: gForeign.ID, Priority: 2},
	}))

	reader, ok := service.AccountRepository(accountRepo).(service.SubsiteOverviewAccountReader)
	require.True(t, ok, "accountRepository must implement SubsiteOverviewAccountReader")

	got, err := reader.ListOverviewProjectionBySubsiteID(ctx, sub1, 100)
	require.NoError(t, err)
	require.Len(t, got, 1)
	require.Equal(t, accOwned.ID, got[0].ID)
	require.Equal(t, "Self-APIKey", got[0].Name)
	require.Equal(t, "relay.partner.test:8443", got[0].UpstreamHost)
	require.Nil(t, got[0].Credentials, "overview projection must never populate credentials")
	require.Nil(t, got[0].Proxy, "overview projection must never load proxies")
	require.Equal(t, []int64{gOwned.ID}, got[0].GroupIDs, "must only include groups owned by subsite 77")
	require.NotNil(t, got[0].Extra)
}

func TestSubsiteSelfOperatedFilters_BalanceProbeFailedAndDisabledExclusion(t *testing.T) {
	ctx := context.Background()
	client := newSelfOperatedSQLiteClient(t, "file:subsite_balance_probe_failed?mode=memory&cache=shared")
	accountRepo := newAccountRepositoryWithSQL(client, nil, nil)
	sub1 := int64(88)

	// 1. Rate probe OK, balance probe failed -> MUST match rate_probe_failed AND anomalous.
	accBalanceFailed := &service.Account{
		Name:        "sub88-balance-failed",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 5,
		Priority:    50,
		SubsiteID:   &sub1,
		Credentials: map[string]any{"api_key": "local-test-val-bf1"},
		Extra: map[string]any{
			service.UpstreamBillingProbeEnabledExtraKey: true,
			service.UpstreamBillingProbeExtraKey: map[string]any{
				"status": "ok",
				"balance": map[string]any{
					"status":     "failed",
					"last_error": "balance timeout",
				},
			},
		},
	}
	// 2. Stale probe failure when probe is explicitly disabled -> MUST NOT match rate_probe_failed or anomalous.
	accProbeDisabled := &service.Account{
		Name:        "sub88-probe-disabled-stale",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusActive,
		Schedulable: true,
		Concurrency: 5,
		Priority:    50,
		SubsiteID:   &sub1,
		Credentials: map[string]any{"api_key": "local-test-val-bf2"},
		Extra: map[string]any{
			service.UpstreamBillingProbeEnabledExtraKey: false,
			service.UpstreamBillingProbeExtraKey: map[string]any{
				"status": "failed",
				"balance": map[string]any{
					"status": "failed",
				},
			},
		},
	}
	// 3. Disabled account with failed probe -> MUST NOT match rate_probe_failed or anomalous.
	accDisabled := &service.Account{
		Name:        "sub88-disabled",
		Platform:    service.PlatformOpenAI,
		Type:        service.AccountTypeAPIKey,
		Status:      service.StatusDisabled,
		Schedulable: false,
		Concurrency: 5,
		Priority:    50,
		SubsiteID:   &sub1,
		Credentials: map[string]any{"api_key": "local-test-val-bf3"},
		Extra: map[string]any{
			service.UpstreamBillingProbeEnabledExtraKey: true,
			service.UpstreamBillingProbeExtraKey: map[string]any{
				"status": "failed",
				"balance": map[string]any{
					"status": "failed",
				},
			},
		},
	}
	require.NoError(t, accountRepo.Create(ctx, accBalanceFailed))
	require.NoError(t, accountRepo.Create(ctx, accProbeDisabled))
	require.NoError(t, accountRepo.Create(ctx, accDisabled))

	for _, filterStatus := range []string{"rate_probe_failed", "anomalous"} {
		items, pageRes, err := accountRepo.ListBySubsiteIDWithFilters(
			ctx,
			sub1,
			pagination.PaginationParams{Page: 1, PageSize: 20},
			service.SubsiteAccountListFilter{Status: filterStatus},
		)
		require.NoError(t, err, "filter=%s", filterStatus)
		require.Equal(t, int64(1), pageRes.Total, "filter=%s", filterStatus)
		require.Len(t, items, 1, "filter=%s", filterStatus)
		require.Equal(t, accBalanceFailed.ID, items[0].ID, "filter=%s", filterStatus)
	}

	// Verify PostgreSQL SQL clause generation covers balance status, probe_enabled guard, and disabled exclusion.
	pgDB, _, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pgDB.Close() })
	pgClient := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, pgDB)))
	t.Cleanup(func() { _ = pgClient.Close() })
	pgRepo := newAccountRepositoryWithSQL(pgClient, pgDB, nil)

	wbProbe := pgRepo.accountListFilteredBuilder(ctx, "", "", "rate_probe_failed", "", 0, "")
	sqlProbe := wbProbe.whereSQL()
	require.Contains(t, sqlProbe, "status <> 'disabled'")
	require.Contains(t, sqlProbe, "COALESCE(extra ->> 'upstream_billing_probe_enabled', '') <> 'false'")
	require.Contains(t, sqlProbe, "extra -> 'upstream_billing_probe' -> 'balance' ->> 'status'")

	wbAnom := pgRepo.accountListFilteredBuilder(ctx, "", "", "anomalous", "", 0, "")
	sqlAnom := wbAnom.whereSQL()
	require.Contains(t, sqlAnom, "status <> 'disabled'")
	require.Contains(t, sqlAnom, "COALESCE(extra ->> 'upstream_billing_probe_enabled', '') <> 'false'")
	require.Contains(t, sqlAnom, "extra -> 'upstream_billing_probe' -> 'balance' ->> 'status'")
}

func TestBatchUpdateForSubsite_ClearsErrorMessageOnEnableAndDisableFromError(t *testing.T) {
	ctx := context.Background()
	client := newSelfOperatedSQLiteClient(t, "file:subsite_batch_clear_error?mode=memory&cache=shared")
	accountRepo := newAccountRepositoryWithSQL(client, nil, nil)
	sub1 := int64(89)

	accErrEnable := &service.Account{
		Name:         "err-enable",
		Platform:     service.PlatformOpenAI,
		Type:         service.AccountTypeAPIKey,
		Status:       service.StatusError,
		ErrorMessage: "401 invalid key",
		Schedulable:  false,
		Concurrency:  5,
		Priority:     50,
		SubsiteID:    &sub1,
		Credentials:  map[string]any{"api_key": "local-test-val-e1"},
	}
	accErrDisable := &service.Account{
		Name:         "err-disable",
		Platform:     service.PlatformOpenAI,
		Type:         service.AccountTypeAPIKey,
		Status:       service.StatusError,
		ErrorMessage: "403 forbidden",
		Schedulable:  false,
		Concurrency:  5,
		Priority:     50,
		SubsiteID:    &sub1,
		Credentials:  map[string]any{"api_key": "local-test-val-e2"},
	}
	require.NoError(t, accountRepo.Create(ctx, accErrEnable))
	require.NoError(t, accountRepo.Create(ctx, accErrDisable))

	resEnable, err := accountRepo.BatchUpdateForSubsite(ctx, sub1, []int64{accErrEnable.ID}, "enable", nil)
	require.NoError(t, err)
	require.Equal(t, 1, resEnable.SuccessCount)
	reloaded1, err := accountRepo.GetByIDForSubsite(ctx, accErrEnable.ID, sub1)
	require.NoError(t, err)
	require.Equal(t, service.StatusActive, reloaded1.Status)
	require.Empty(t, reloaded1.ErrorMessage)

	resDisable, err := accountRepo.BatchUpdateForSubsite(ctx, sub1, []int64{accErrDisable.ID}, "disable", nil)
	require.NoError(t, err)
	require.Equal(t, 1, resDisable.SuccessCount)
	reloaded2, err := accountRepo.GetByIDForSubsite(ctx, accErrDisable.ID, sub1)
	require.NoError(t, err)
	require.Equal(t, service.StatusDisabled, reloaded2.Status)
	require.Empty(t, reloaded2.ErrorMessage)

	// Verify BulkUpdate SQL clears error_message when setting active or leaving error.
	execActive := &recordingSQLExecutor{result: rowsAffectedResult(1)}
	active := service.StatusActive
	_, err = newAccountRepositoryWithSQL(nil, execActive, nil).BulkUpdate(ctx, []int64{10}, service.AccountBulkUpdate{Status: &active})
	require.NoError(t, err)
	require.Contains(t, normalizeSQLWhitespace(execActive.execQueries[0]), "error_message = ''")

	execDisable := &recordingSQLExecutor{result: rowsAffectedResult(1)}
	disabled := service.StatusDisabled
	_, err = newAccountRepositoryWithSQL(nil, execDisable, nil).BulkUpdate(ctx, []int64{10}, service.AccountBulkUpdate{Status: &disabled})
	require.NoError(t, err)
	require.Contains(t, normalizeSQLWhitespace(execDisable.execQueries[0]), "error_message = CASE WHEN status = 'error' THEN '' ELSE error_message END")
}
