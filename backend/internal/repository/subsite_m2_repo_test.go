//go:build unit

package repository

import (
	"context"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func TestChannelMonitorV2ScopedGroupIDs_BypassGlobalGroupFilter(t *testing.T) {
	cfg := service.ChannelMonitorV2Config{
		GroupIDs: []int64{1, 2, 3},
	}

	// Main-site/ordinary user intersects with cfg.GroupIDs.
	userFilter := service.ChannelMonitorV2Filter{
		RestrictGroups:          true,
		BypassGlobalGroupFilter: false,
		AllowedGroupIDs:         []int64{101, 102},
	}
	groups, empty := channelMonitorV2ScopedGroupIDs(userFilter, cfg)
	require.True(t, empty)
	require.Nil(t, groups)

	// Subsite self-operated bypasses main-site cfg.GroupIDs and keeps owned groups.
	subsiteFilter := service.ChannelMonitorV2Filter{
		RestrictGroups:          true,
		BypassGlobalGroupFilter: true,
		AllowedGroupIDs:         []int64{101, 102},
	}
	groups, empty = channelMonitorV2ScopedGroupIDs(subsiteFilter, cfg)
	require.False(t, empty)
	require.Equal(t, []int64{101, 102}, groups)

	// Picker selection for unowned main-site group yields empty scope.
	subsiteCrossPicker := subsiteFilter
	subsiteCrossPicker.GroupIDs = []int64{1, 2}
	groups, empty = channelMonitorV2ScopedGroupIDs(subsiteCrossPicker, cfg)
	require.True(t, empty)
	require.Nil(t, groups)

	// Empty owned self-operated group list yields empty scope.
	subsiteNoGroups := service.ChannelMonitorV2Filter{
		RestrictGroups:          true,
		BypassGlobalGroupFilter: true,
		AllowedGroupIDs:         nil,
	}
	groups, empty = channelMonitorV2ScopedGroupIDs(subsiteNoGroups, cfg)
	require.True(t, empty)
	require.Nil(t, groups)
}

func TestChannelMonitorV2ScopedConfig_ClearsMainSiteListsWithoutMutatingCaller(t *testing.T) {
	updatedBy := int64(1)
	cfg := service.ChannelMonitorV2Config{
		GroupIDs:               []int64{1, 2},
		IgnoredErrorCategories: []string{"client_cancelled"},
		UpdatedBy:              &updatedBy,
		Platforms: []service.ChannelMonitorV2PlatformConfig{
			{Platform: "openai", Enabled: true, Models: []string{"secret-main-model"}},
		},
	}
	scoped := channelMonitorV2ScopedConfig(service.ChannelMonitorV2Filter{BypassGlobalGroupFilter: true}, cfg)
	require.Nil(t, scoped.GroupIDs)
	require.Nil(t, scoped.UpdatedBy)
	require.Equal(t, []string{"client_cancelled"}, scoped.IgnoredErrorCategories)
	require.Len(t, scoped.Platforms, 1)
	require.Nil(t, scoped.Platforms[0].Models)

	// Caller's config slice must remain untouched.
	require.Equal(t, []int64{1, 2}, cfg.GroupIDs)
	require.Equal(t, []string{"secret-main-model"}, cfg.Platforms[0].Models)
}

func TestChannelMonitorV2Repo_GetUsersWithMode_SubsiteIsolation(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := &channelMonitorV2Repository{db: db}
	start := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	end := start.Add(90 * time.Minute)
	subID := int64(77)

	// 1. Empty restricted scope short-circuits without hitting DB.
	emptyRes, err := repo.getUsersWithMode(context.Background(), service.ChannelMonitorV2Filter{
		Start:                   start,
		End:                     end,
		Bucket:                  5 * time.Minute,
		RestrictGroups:          true,
		BypassGlobalGroupFilter: true,
		AllowedGroupIDs:         nil,
		SubsiteID:               &subID,
	}, service.ChannelMonitorV2Config{
		Platforms: []service.ChannelMonitorV2PlatformConfig{{Platform: "openai", Enabled: true}},
	}, 9, true, false)
	require.NoError(t, err)
	require.Empty(t, emptyRes.Items)

	// 2. Non-empty scope appends AND u.subsite_id = $N.
	mock.ExpectQuery(`SELECT usage_coverage_start, error_coverage_start, data_through, last_successful_at, backfill_cursor FROM channel_monitor_v2_watermarks WHERE id = 1`).
		WillReturnRows(sqlmock.NewRows([]string{"usage_coverage_start", "error_coverage_start", "data_through", "last_successful_at", "backfill_cursor"}).
			AddRow(start, start, end, end, start))
	mock.ExpectQuery(`SELECT m\.user_id,.* FROM channel_monitor_v2_user_metrics_.* m LEFT JOIN users u ON u\.id=m\.user_id WHERE .* AND u\.subsite_id = \$6`).
		WithArgs(start, end, pq.Array([]string{"openai"}), pq.Array([]int64{101}), 300, subID).
		WillReturnRows(sqlmock.NewRows([]string{
			"user_id", "email", "username", "platform", "model",
			"success", "errors", "input", "output", "cache_creation", "cache_read",
			"ttft_sum", "ttft_count", "duration_sum", "duration_count",
		}))

	res, err := repo.getUsersWithMode(context.Background(), service.ChannelMonitorV2Filter{
		Range:                   "90m",
		Start:                   start,
		End:                     end,
		Bucket:                  5 * time.Minute,
		RestrictGroups:          true,
		BypassGlobalGroupFilter: true,
		AllowedGroupIDs:         []int64{101},
		SubsiteID:               &subID,
	}, service.ChannelMonitorV2Config{
		Platforms: []service.ChannelMonitorV2PlatformConfig{{Platform: "openai", Enabled: true}},
	}, 9, true, false)
	require.NoError(t, err)
	require.Empty(t, res.Items)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestChannelRepository_SubsiteScopeSQL(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := &channelRepository{db: db}
	subID := int64(88)
	now := time.Now().UTC()

	// 1. ExistsByNameInScope separates main-site (subsite_id IS NULL) and subsite (subsite_id = $1).
	mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM channels WHERE subsite_id IS NULL AND name = \$1\)`).
		WithArgs("Default").
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	exists, err := repo.ExistsByNameInScope(context.Background(), nil, "Default", 0)
	require.NoError(t, err)
	require.True(t, exists)

	mock.ExpectQuery(`SELECT EXISTS\(SELECT 1 FROM channels WHERE subsite_id = \$1 AND name = \$2 AND id != \$3\)`).
		WithArgs(subID, "Default", int64(5)).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
	exists, err = repo.ExistsByNameInScope(context.Background(), &subID, "Default", 5)
	require.NoError(t, err)
	require.False(t, exists)

	// 2. GetByIDForScope enforces subsite_id filter.
	mock.ExpectQuery(`SELECT id, subsite_id, name, .* FROM channels WHERE id = \$1 AND subsite_id = \$2`).
		WithArgs(int64(12), subID).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "subsite_id", "name", "description", "status", "model_mapping",
			"billing_model_source", "restrict_models", "features", "features_config",
			"apply_pricing_to_account_stats", "domestic_default_pricing_enabled",
			"domestic_cny_exchange_rate", "domestic_official_peak_enabled", "created_at", "updated_at",
		}).AddRow(12, subID, "SubCh", "", "active", []byte("{}"), "channel_mapped", false, "", []byte("{}"), false, false, nil, false, now, now))
	mock.ExpectQuery(`(?s)SELECT cg\.group_id\s+FROM channel_groups cg\s+JOIN channels c ON c\.id = cg\.channel_id\s+JOIN groups g ON g\.id = cg\.group_id\s+AND g\.deleted_at IS NULL\s+AND c\.subsite_id IS NOT DISTINCT FROM g\.subsite_id\s+WHERE cg\.channel_id = \$1`).
		WithArgs(int64(12)).
		WillReturnRows(sqlmock.NewRows([]string{"group_id"}))
	mock.ExpectQuery(`SELECT .* FROM channel_model_pricing WHERE channel_id = \$1`).
		WithArgs(int64(12)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "channel_id", "platform", "models", "billing_mode", "input_price", "output_price", "cache_write_price", "cache_read_price", "image_output_price", "per_request_price", "time_pricing", "created_at", "updated_at"}))
	mock.ExpectQuery(`(?s)SELECT .*JOIN groups g ON g\.id = t\.gid\s+AND g\.deleted_at IS NULL\s+AND c\.subsite_id IS NOT DISTINCT FROM g\.subsite_id.*JOIN accounts a ON a\.id = t\.aid\s+AND a\.deleted_at IS NULL\s+AND c\.subsite_id IS NOT DISTINCT FROM a\.subsite_id.*FROM channel_account_stats_pricing_rules r\s+JOIN channels c ON c\.id = r\.channel_id\s+WHERE r\.channel_id = ANY\(\$1\)`).
		WithArgs(pq.Array([]int64{12})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "channel_id", "name", "group_ids", "account_ids", "sort_order", "created_at", "updated_at"}))

	ch, err := repo.getByIDWithScope(context.Background(), 12, &subID, true, false)
	require.NoError(t, err)
	require.NotNil(t, ch.SubsiteID)
	require.Equal(t, subID, *ch.SubsiteID)

	// 3. ListByScope filters main-site by subsite_id IS NULL and subsite by subsite_id = $1.
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM channels c WHERE 1=1 AND c\.subsite_id IS NULL`).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
	mock.ExpectQuery(`SELECT c\.id, c\.subsite_id, c\.name, .* FROM channels c WHERE 1=1 AND c\.subsite_id IS NULL ORDER BY`).
		WithArgs(20, 0).
		WillReturnRows(sqlmock.NewRows([]string{"id"}))
	list, pag, err := repo.listWithScope(context.Background(), true, nil, pagination.PaginationParams{Page: 1, PageSize: 20}, "", "", false)
	require.NoError(t, err)
	require.Empty(t, list)
	require.Equal(t, int64(0), pag.Total)

	// 4. UpdateStatusForScope updates ONLY status/updated_at scoped to subsite_id = $3 and returns ErrChannelNotFound on 0 rows.
	mock.ExpectExec(`UPDATE channels SET status = \$1, updated_at = NOW\(\) WHERE id = \$2 AND subsite_id = \$3`).
		WithArgs(service.StatusDisabled, int64(12), subID).
		WillReturnResult(sqlmock.NewResult(0, 1))
	err = repo.UpdateStatusForScope(context.Background(), 12, &subID, service.StatusDisabled)
	require.NoError(t, err)

	mock.ExpectExec(`UPDATE channels SET status = \$1, updated_at = NOW\(\) WHERE id = \$2 AND subsite_id = \$3`).
		WithArgs(service.StatusActive, int64(12), subID).
		WillReturnResult(sqlmock.NewResult(0, 0))
	err = repo.UpdateStatusForScope(context.Background(), 12, &subID, service.StatusActive)
	require.ErrorIs(t, err, service.ErrChannelNotFound)

	// 5. DeleteForScope enforces subsite_id = $2 and returns ErrChannelNotFound when 0 rows affected.
	mock.ExpectExec(`DELETE FROM channels WHERE id = \$1 AND subsite_id = \$2`).
		WithArgs(int64(12), subID).
		WillReturnResult(sqlmock.NewResult(0, 0))
	err = repo.DeleteForScope(context.Background(), 12, &subID)
	require.ErrorIs(t, err, service.ErrChannelNotFound)

	// 6. Group-channel lookups filter out soft-deleted AND cross-tenant groups.
	mock.ExpectQuery(`(?s)SELECT cg\.channel_id\s+FROM channel_groups cg\s+JOIN channels c ON c\.id = cg\.channel_id\s+JOIN groups g ON g\.id = cg\.group_id\s+AND g\.deleted_at IS NULL\s+AND c\.subsite_id IS NOT DISTINCT FROM g\.subsite_id\s+WHERE cg\.group_id = \$1`).
		WithArgs(int64(55)).
		WillReturnRows(sqlmock.NewRows([]string{"channel_id"}).AddRow(int64(12)))
	chID, err := repo.GetChannelIDByGroupID(context.Background(), 55)
	require.NoError(t, err)
	require.Equal(t, int64(12), chID)

	mock.ExpectQuery(`(?s)SELECT cg\.group_id\s+FROM channel_groups cg\s+JOIN channels c ON c\.id = cg\.channel_id\s+JOIN groups g ON g\.id = cg\.group_id\s+AND g\.deleted_at IS NULL\s+AND c\.subsite_id IS NOT DISTINCT FROM g\.subsite_id\s+WHERE cg\.group_id = ANY\(\$1\) AND cg\.channel_id != \$2`).
		WithArgs(pq.Array([]int64{55, 56}), int64(12)).
		WillReturnRows(sqlmock.NewRows([]string{"group_id"}).AddRow(int64(56)))
	conflicts, err := repo.GetGroupsInOtherChannels(context.Background(), 12, []int64{55, 56})
	require.NoError(t, err)
	require.Equal(t, []int64{56}, conflicts)

	require.NoError(t, mock.ExpectationsWereMet())
}

func TestChannelRepository_TransactionalBindingLockAndTenantVerification(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := &channelRepository{db: db}
	ctx := context.Background()
	subA := int64(77)
	subB := int64(88)
	now := time.Now().UTC()

	// 1. Create locks groups then accounts in ascending ID order FOR KEY SHARE before INSERT;
	// concurrently soft-deleted group fails closed with ErrSubsiteSelfOperatedIsolation and rolls back.
	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)SELECT id, subsite_id\s+FROM groups\s+WHERE id = ANY\(\$1\) AND deleted_at IS NULL\s+ORDER BY id\s+FOR KEY SHARE`).
		WithArgs(pq.Array([]int64{101, 205})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_id"}).AddRow(int64(101), subA))
	mock.ExpectRollback()

	err = repo.Create(ctx, &service.Channel{
		Name:      "SubACh",
		Status:    service.StatusActive,
		SubsiteID: &subA,
		GroupIDs:  []int64{205, 101},
	})
	require.ErrorIs(t, err, service.ErrSubsiteSelfOperatedIsolation)

	// 2. Cross-tenant account row locked inside tx fails closed before channel write.
	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)SELECT id, subsite_id\s+FROM groups\s+WHERE id = ANY\(\$1\) AND deleted_at IS NULL\s+ORDER BY id\s+FOR KEY SHARE`).
		WithArgs(pq.Array([]int64{101})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_id"}).AddRow(int64(101), subA))
	mock.ExpectQuery(`(?s)SELECT id, subsite_id\s+FROM accounts\s+WHERE id = ANY\(\$1\) AND deleted_at IS NULL\s+ORDER BY id\s+FOR KEY SHARE`).
		WithArgs(pq.Array([]int64{301, 401})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_id"}).
			AddRow(int64(301), subA).
			AddRow(int64(401), subB))
	mock.ExpectRollback()

	err = repo.Create(ctx, &service.Channel{
		Name:      "SubAChCrossAcc",
		Status:    service.StatusActive,
		SubsiteID: &subA,
		GroupIDs:  []int64{101},
		AccountStatsPricingRules: []service.AccountStatsPricingRule{{
			Name:       "Rule",
			AccountIDs: []int64{401, 301},
		}},
	})
	require.ErrorIs(t, err, service.ErrSubsiteSelfOperatedIsolation)

	// 3. Update locks groups in ascending order, scopes UPDATE by subsite_id IS NOT DISTINCT FROM, and commits cleanly.
	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)SELECT id, subsite_id\s+FROM groups\s+WHERE id = ANY\(\$1\) AND deleted_at IS NULL\s+ORDER BY id\s+FOR KEY SHARE`).
		WithArgs(pq.Array([]int64{101, 102})).
		WillReturnRows(sqlmock.NewRows([]string{"id", "subsite_id"}).
			AddRow(int64(101), subA).
			AddRow(int64(102), subA))
	mock.ExpectExec(`(?s)UPDATE channels SET .* WHERE id = \$13 AND subsite_id IS NOT DISTINCT FROM \$14`).
		WithArgs("SubACh", "", service.StatusActive, []byte("{}"), "", false, "", []byte("{}"), false, false, nil, false, int64(9), &subA).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`DELETE FROM channel_groups WHERE channel_id = \$1`).
		WithArgs(int64(9)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec(`INSERT INTO channel_groups \(channel_id, group_id\)`).
		WithArgs(int64(9), pq.Array([]int64{102, 101})).
		WillReturnResult(sqlmock.NewResult(0, 2))
	mock.ExpectCommit()

	err = repo.Update(ctx, &service.Channel{
		ID:        9,
		Name:      "SubACh",
		Status:    service.StatusActive,
		SubsiteID: &subA,
		GroupIDs:  []int64{102, 101},
		CreatedAt: now,
	})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestGroupAndAccountRepositories_BatchLockOrderAndTenantScopedChannelCleanup(t *testing.T) {
	ctx := context.Background()
	subA := int64(77)

	t.Run("group batch delete prelocks ascending, scopes channel cleanup to subsite, and preserves response order", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
		repo := newGroupRepositoryWithSQL(client, nil)

		mock.ExpectBegin()
		// Must pre-lock in deterministic ascending order [10, 20, 30] even though caller passed [30, 10, 20].
		mock.ExpectQuery(`(?s)SELECT id\s+FROM groups\s+WHERE id = ANY\(\$1\) AND subsite_id = \$2 AND deleted_at IS NULL\s+ORDER BY id\s+FOR UPDATE`).
			WithArgs(pq.Array([]int64{10, 20, 30}), subA).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(10)).AddRow(int64(30)))

		for _, gid := range []int64{30, 10} {
			// UserSubscription Exist check
			mock.ExpectQuery(`SELECT 1 FROM user_subscriptions WHERE group_id = \$1 AND deleted_at IS NULL LIMIT 1`).
				WithArgs(gid).
				WillReturnRows(sqlmock.NewRows([]string{"1"}))
			// api_key_group_routes & user_allowed_groups
			mock.ExpectQuery(`SELECT to_regclass\(\$1::text\) IS NOT NULL`).WithArgs("api_key_group_routes").WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
			mock.ExpectQuery(`SELECT to_regclass\(\$1::text\) IS NOT NULL`).WithArgs("user_allowed_groups").WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(false))
			// account_groups delete
			mock.ExpectExec(`DELETE FROM account_groups WHERE group_id = \$1`).WithArgs(gid).WillReturnResult(sqlmock.NewResult(0, 0))
			// tenant-scoped channel cleanup
			mock.ExpectQuery(`SELECT to_regclass\(\$1::text\) IS NOT NULL`).WithArgs("channels").WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
			mock.ExpectQuery(`SELECT to_regclass\(\$1::text\) IS NOT NULL`).WithArgs("channel_groups").WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
			mock.ExpectExec(`(?s)DELETE FROM channel_groups cg\s+USING channels c\s+WHERE cg\.channel_id = c\.id\s+AND cg\.group_id = \$1\s+AND c\.subsite_id = \$2`).
				WithArgs(gid, subA).
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectQuery(`SELECT to_regclass\(\$1::text\) IS NOT NULL`).WithArgs("channel_account_stats_pricing_rules").WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
			mock.ExpectExec(`(?s)UPDATE channel_account_stats_pricing_rules r\s+SET group_ids = array_remove\(r\.group_ids, \$1\), updated_at = NOW\(\)\s+FROM channels c\s+WHERE r\.channel_id = c\.id\s+AND c\.subsite_id = \$2\s+AND \$1 = ANY\(r\.group_ids\)`).
				WithArgs(gid, subA).
				WillReturnResult(sqlmock.NewResult(0, 1))
			// soft-delete group
			mock.ExpectExec(`UPDATE groups SET deleted_at = \$3, updated_at = \$3 WHERE deleted_at IS NULL AND \(id = \$1 AND subsite_id = \$2\)`).
				WithArgs(gid, subA, sqlmock.AnyArg()).
				WillReturnResult(sqlmock.NewResult(0, 1))
		}
		mock.ExpectCommit()

		res, err := repo.BatchUpdateForSubsite(ctx, subA, []int64{30, 10, 20}, "delete", "")
		require.NoError(t, err)
		require.Equal(t, []int64{30, 10}, res.SuccessIDs)
		require.Equal(t, []int64{20}, res.FailedIDs)
		require.Len(t, res.Results, 3)
		require.Equal(t, int64(30), res.Results[0].ID)
		require.True(t, res.Results[0].Success)
		require.Equal(t, int64(10), res.Results[1].ID)
		require.True(t, res.Results[1].Success)
		require.Equal(t, int64(20), res.Results[2].ID)
		require.False(t, res.Results[2].Success)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("account batch delete prelocks ascending, scopes channel cleanup to subsite, and preserves response order", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
		repo := newAccountRepositoryWithSQL(client, nil, nil)

		mock.ExpectBegin()
		mock.ExpectQuery(`(?s)SELECT id\s+FROM accounts\s+WHERE id = ANY\(\$1\) AND subsite_id = \$2 AND deleted_at IS NULL\s+ORDER BY id\s+FOR UPDATE`).
			WithArgs(pq.Array([]int64{50, 90}), subA).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(50)).AddRow(int64(90)))

		for _, aid := range []int64{90, 50} {
			mock.ExpectExec(`DELETE FROM account_groups WHERE account_id = \$1`).WithArgs(aid).WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectExec(`DELETE FROM scheduled_test_plans WHERE account_id = \$1`).WithArgs(aid).WillReturnResult(sqlmock.NewResult(0, 0))
			mock.ExpectQuery(`SELECT to_regclass\(\$1::text\) IS NOT NULL`).WithArgs("channels").WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
			mock.ExpectQuery(`SELECT to_regclass\(\$1::text\) IS NOT NULL`).WithArgs("channel_account_stats_pricing_rules").WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
			mock.ExpectExec(`(?s)UPDATE channel_account_stats_pricing_rules r\s+SET account_ids = array_remove\(r\.account_ids, \$1\), updated_at = NOW\(\)\s+FROM channels c\s+WHERE r\.channel_id = c\.id\s+AND c\.subsite_id = \$2\s+AND \$1 = ANY\(r\.account_ids\)`).
				WithArgs(aid, subA).
				WillReturnResult(sqlmock.NewResult(0, 1))
			mock.ExpectExec(`UPDATE accounts SET deleted_at = \$3, updated_at = \$3 WHERE deleted_at IS NULL AND \(id = \$1 AND subsite_id = \$2\)`).
				WithArgs(aid, subA, sqlmock.AnyArg()).
				WillReturnResult(sqlmock.NewResult(0, 1))
		}
		mock.ExpectCommit()

		res, err := repo.BatchUpdateForSubsite(ctx, subA, []int64{90, 50}, "delete", nil)
		require.NoError(t, err)
		require.Equal(t, []int64{90, 50}, res.SuccessIDs)
		require.Empty(t, res.FailedIDs)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
