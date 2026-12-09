//go:build unit

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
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
	mock.ExpectQuery(`(?s)SELECT cg\.group_id\s+FROM channel_groups cg\s+JOIN groups g ON g\.id = cg\.group_id AND g\.deleted_at IS NULL\s+WHERE cg\.channel_id = \$1`).
		WithArgs(int64(12)).
		WillReturnRows(sqlmock.NewRows([]string{"group_id"}))
	mock.ExpectQuery(`SELECT .* FROM channel_model_pricing WHERE channel_id = \$1`).
		WithArgs(int64(12)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "channel_id", "platform", "models", "billing_mode", "input_price", "output_price", "cache_write_price", "cache_read_price", "image_output_price", "per_request_price", "time_pricing", "created_at", "updated_at"}))
	mock.ExpectQuery(`(?s)SELECT .*JOIN groups g ON g\.id = t\.gid AND g\.deleted_at IS NULL.*JOIN accounts a ON a\.id = t\.aid AND a\.deleted_at IS NULL.*FROM channel_account_stats_pricing_rules r\s+WHERE r\.channel_id = ANY\(\$1\)`).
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

	// 6. Group-channel lookups filter out soft-deleted groups (deleted_at IS NULL).
	mock.ExpectQuery(`(?s)SELECT cg\.channel_id\s+FROM channel_groups cg\s+JOIN groups g ON g\.id = cg\.group_id AND g\.deleted_at IS NULL\s+WHERE cg\.group_id = \$1`).
		WithArgs(int64(55)).
		WillReturnRows(sqlmock.NewRows([]string{"channel_id"}).AddRow(int64(12)))
	chID, err := repo.GetChannelIDByGroupID(context.Background(), 55)
	require.NoError(t, err)
	require.Equal(t, int64(12), chID)

	mock.ExpectQuery(`(?s)SELECT cg\.group_id\s+FROM channel_groups cg\s+JOIN groups g ON g\.id = cg\.group_id AND g\.deleted_at IS NULL\s+WHERE cg\.group_id = ANY\(\$1\) AND cg\.channel_id != \$2`).
		WithArgs(pq.Array([]int64{55, 56}), int64(12)).
		WillReturnRows(sqlmock.NewRows([]string{"group_id"}).AddRow(int64(56)))
	conflicts, err := repo.GetGroupsInOtherChannels(context.Background(), 12, []int64{55, 56})
	require.NoError(t, err)
	require.Equal(t, []int64{56}, conflicts)

	require.NoError(t, mock.ExpectationsWereMet())
}
