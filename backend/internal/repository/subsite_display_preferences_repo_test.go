//go:build unit

package repository

import (
	"context"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestSubsiteRepo_DisplayPreferences_UpdateAndTenantResolution(t *testing.T) {
	ctx := context.Background()
	now := time.Now().UTC()

	t.Run("UpdateSubsiteDisplayPreferences persists JSONB arrays and bool then returns reloaded row", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))

		platformOrder := []string{"cn", "openai", "anthropic", "other"}
		groupOrder := []int64{30, 10, 20}
		smartOn := true

		mock.ExpectExec(regexp.QuoteMeta(
			`UPDATE subsites SET updated_at = NOW(), api_key_platform_order = $1::jsonb, channel_status_group_order = $2::jsonb, default_smart_routing_enabled = $3 WHERE id = $4`,
		)).
			WithArgs(`["cn","openai","anthropic","other"]`, `[30,10,20]`, true, int64(15)).
			WillReturnResult(sqlmock.NewResult(0, 1))

		mock.ExpectQuery(regexp.QuoteMeta(`FROM subsites s`)).
			WithArgs(int64(15)).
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
				int64(15), int64(150), "owner15@example.test", "owner15", service.SubsiteStatusActive,
				"Sub15", "", "", "", "", "",
				false, true, true, false,
				[]byte(`["cn","openai","anthropic","other"]`), []byte(`[30,10,20]`), true,
				false, false,
				service.SubsiteRebateModeHybrid, service.SubsiteMainSiteAffPolicyKeepMainSite, true, nil, 3.0, 7,
				1000.0, []byte(`{}`), "",
				nil, nil, nil, nil, now, now,
			))

		updated, err := repo.UpdateSubsiteDisplayPreferences(ctx, 15, service.SubsiteDisplayPreferencesUpdateInput{
			APIKeyPlatformOrder:        &platformOrder,
			ChannelStatusGroupOrder:    &groupOrder,
			DefaultSmartRoutingEnabled: &smartOn,
		})
		require.NoError(t, err)
		require.Equal(t, []string{"cn", "openai", "anthropic", "other"}, updated.APIKeyPlatformOrder)
		require.Equal(t, []int64{30, 10, 20}, updated.ChannelStatusGroupOrder)
		require.True(t, updated.DefaultSmartRoutingEnabled)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("UpdateSubsiteDisplayPreferences returns ErrSubsiteNotFound when no row updated", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))

		smartOff := false
		mock.ExpectExec(regexp.QuoteMeta(
			`UPDATE subsites SET updated_at = NOW(), default_smart_routing_enabled = $1 WHERE id = $2`,
		)).
			WithArgs(false, int64(999)).
			WillReturnResult(sqlmock.NewResult(0, 0))

		_, err = repo.UpdateSubsiteDisplayPreferences(ctx, 999, service.SubsiteDisplayPreferencesUpdateInput{
			DefaultSmartRoutingEnabled: &smartOff,
		})
		require.ErrorIs(t, err, service.ErrSubsiteNotFound)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("GetTenantByDomain hydrates display preference columns safely", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()
		repo := repoMustType[*subsiteRepository](t, NewSubsiteRepository(db))

		tenantCols := []string{
			"id", "owner_user_id", "status", "domain", "domain_status",
			"domain_type", "wildcard_base_domain",
			"site_name", "site_subtitle", "logo_url", "contact_url", "footer_text",
			"model_plaza_description", "show_main_announcements", "show_self_operated_monitor", "show_rate_change_hints", "usage_ranking_public_enabled",
			"api_key_platform_order", "channel_status_group_order", "default_smart_routing_enabled",
			"rebate_mode", "invite_rebate_enabled", "invite_rebate_rate_percent",
			"max_markup_ratio", "commission_freeze_days", "daily_transfer_limit",
		}
		mock.ExpectQuery(`(?s)FROM subsite_domains d`).
			WithArgs("brand15.example.test").
			WillReturnRows(sqlmock.NewRows(tenantCols).AddRow(
				int64(15), int64(150), service.SubsiteStatusActive, "brand15.example.test", service.SubsiteDomainStatusActive,
				service.SubsiteDomainTypeCustom, "",
				"Sub15", "", "", "", "",
				"", false, true, true, false,
				[]byte(`["openai","invalid_ignored","cn"]`), []byte(`[25,-1,12,25]`), true,
				"hybrid", true, nil,
				3.0, 7, 1000.0,
			))

		tenant, err := repo.GetTenantByDomain(ctx, "brand15.example.test")
		require.NoError(t, err)
		require.Equal(t, []string{"openai", "cn"}, tenant.APIKeyPlatformOrder)
		require.Equal(t, []int64{25, 12}, tenant.ChannelStatusGroupOrder)
		require.True(t, tenant.DefaultSmartRoutingEnabled)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
