//go:build unit

package repository

import (
	"context"
	"database/sql"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func TestSubsiteRepo_GroupAutoSyncMethods(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	t.Run("UpdateSubsiteGroupAutoSyncRule persists JSONB via UPDATE RETURNING in a single statement", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))

		ruleJSON := `{"enabled":true,"visibility":"show","pricing_mode":"percent","pricing_value":20}`
		mock.ExpectQuery(regexp.QuoteMeta(`UPDATE subsites s`)).
			WithArgs(ruleJSON, int64(7)).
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
				int64(7), int64(70), "owner@example.test", "owner70", service.SubsiteStatusActive,
				"Sub7", "", "", "", "", "", true, true, true, false, []byte(`[]`), []byte(`[]`), false, false, false,
				service.SubsiteRebateModeHybrid, service.SubsiteMainSiteAffPolicyKeepMainSite, true, nil, 3.0, 7,
				1000.0, []byte(ruleJSON), "",
				nil, nil, nil, nil, now, now,
			))

		updated, err := repo.UpdateSubsiteGroupAutoSyncRule(ctx, 7, service.SubsiteGroupAutoSyncRule{
			Enabled:      true,
			Visibility:   service.SubsiteAutoSyncVisibilityShow,
			PricingMode:  service.SubsiteAutoSyncPricingModePercent,
			PricingValue: 20,
		})
		require.NoError(t, err)
		require.True(t, updated.GroupAutoSyncRule.Enabled)
		require.Equal(t, service.SubsiteAutoSyncVisibilityShow, updated.GroupAutoSyncRule.Visibility)
		require.Equal(t, service.SubsiteAutoSyncPricingModePercent, updated.GroupAutoSyncRule.PricingMode)
		require.InDelta(t, 20.0, updated.GroupAutoSyncRule.PricingValue, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("UpdateSubsiteGroupAutoSyncRule returns ErrSubsiteNotFound when no row matches", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))

		ruleJSON := `{"enabled":false,"visibility":"show","pricing_mode":"percent","pricing_value":0}`
		mock.ExpectQuery(regexp.QuoteMeta(`UPDATE subsites s`)).
			WithArgs(ruleJSON, int64(999)).
			WillReturnError(sql.ErrNoRows)

		_, err = repo.UpdateSubsiteGroupAutoSyncRule(ctx, 999, service.DefaultSubsiteGroupAutoSyncRule())
		require.ErrorIs(t, err, service.ErrSubsiteNotFound)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("ListActiveAutoSyncSubsites queries active enabled subsites only", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))

		ruleJSON := `{"enabled":true,"visibility":"hide","pricing_mode":"fixed_delta","pricing_value":0.1}`
		mock.ExpectQuery(regexp.QuoteMeta(`WHERE s.status = $1 AND s.group_auto_sync_rule @> '{"enabled": true}'::jsonb ORDER BY s.id ASC`)).
			WithArgs(service.SubsiteStatusActive).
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
				int64(11), int64(110), "a@example.test", "a", service.SubsiteStatusActive,
				"Sub11", "", "", "", "", "", true, true, true, false, []byte(`[]`), []byte(`[]`), false, false, false,
				service.SubsiteRebateModeHybrid, service.SubsiteMainSiteAffPolicyKeepMainSite, true, nil, 3.0, 7,
				1000.0, []byte(ruleJSON), "",
				nil, nil, nil, nil, now, now,
			))

		list, err := repo.ListActiveAutoSyncSubsites(ctx)
		require.NoError(t, err)
		require.Len(t, list, 1)
		require.Equal(t, int64(11), list[0].ID)
		require.True(t, list[0].GroupAutoSyncRule.Enabled)
		require.Equal(t, service.SubsiteAutoSyncVisibilityHide, list[0].GroupAutoSyncRule.Visibility)
		require.InDelta(t, 0.1, list[0].GroupAutoSyncRule.PricingValue, 1e-9)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("InsertGroupConfigsIfAbsent deduplicates pairs, rechecks live SQL eligibility, and uses ON CONFLICT DO NOTHING", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))

		mock.ExpectBegin()
		mock.ExpectExec(regexp.QuoteMeta(
			`INSERT INTO subsite_group_configs (subsite_id, group_id, enabled, display_name, description, rate_multiplier, sort_order) SELECT v.subsite_id, v.group_id, v.enabled, v.display_name, v.description, v.rate_multiplier, v.sort_order FROM (VALUES ($1::bigint, $2::bigint, $3::boolean, $4::text, $5::text, $6::double precision, $7::integer), ($8::bigint, $9::bigint, $10::boolean, $11::text, $12::text, $13::double precision, $14::integer)) AS v(subsite_id, group_id, enabled, display_name, description, rate_multiplier, sort_order) JOIN subsites s ON s.id = v.subsite_id AND s.status = 'active' AND s.group_auto_sync_rule @> '{"enabled": true}'::jsonb JOIN groups g ON g.id = v.group_id AND g.deleted_at IS NULL AND g.status = 'active' AND g.subsite_distributable = TRUE AND COALESCE(g.subscription_type, '') <> 'subscription' AND g.subsite_id IS NULL WHERE (NOT g.is_exclusive OR EXISTS (SELECT 1 FROM user_allowed_groups uag WHERE uag.user_id = s.owner_user_id AND uag.group_id = g.id)) ON CONFLICT (subsite_id, group_id) DO NOTHING`,
		)).WithArgs(
			int64(1), int64(10), true, "", "", 1.2, 0,
			int64(1), int64(11), false, "", "", 0.9, 0,
		).WillReturnResult(sqlmock.NewResult(0, 1)) // 1 conflicted/ineligible skipped, 1 inserted
		mock.ExpectCommit()

		inserted, err := repo.InsertGroupConfigsIfAbsent(ctx, []*service.SubsiteGroupConfig{
			{SubsiteID: 1, GroupID: 10, Enabled: true, RateMultiplier: 1.2},
			{SubsiteID: 1, GroupID: 10, Enabled: false, RateMultiplier: 9.9}, // duplicate pair ignored
			{SubsiteID: 1, GroupID: 11, Enabled: false, RateMultiplier: 0.9},
		})
		require.NoError(t, err)
		require.Equal(t, 1, inserted)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("ListUsersAllowedGroupIDs batch loads owner exclusive permissions", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))

		mock.ExpectQuery(regexp.QuoteMeta(`SELECT user_id, group_id FROM user_allowed_groups WHERE user_id = ANY($1::bigint[]) ORDER BY user_id ASC, group_id ASC`)).
			WithArgs(pq.Array([]int64{101, 102})).
			WillReturnRows(sqlmock.NewRows([]string{"user_id", "group_id"}).
				AddRow(int64(101), int64(20)).
				AddRow(int64(101), int64(25)))

		got, err := repo.ListUsersAllowedGroupIDs(ctx, []int64{101, 102, 101})
		require.NoError(t, err)
		require.Equal(t, []int64{20, 25}, got[101])
		require.Empty(t, got[102])
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
