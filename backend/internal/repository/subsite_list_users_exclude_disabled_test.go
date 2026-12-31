//go:build unit

package repository

import (
	"context"
	"strings"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestSubsiteRepo_ListSubsiteUsers_ExcludeDisabledClause(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewSubsiteRepository(db)
	ctx := context.Background()

	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM users u WHERE u\.subsite_id = \$1 AND u\.deleted_at IS NULL AND u\.status <> \$2`).
		WithArgs(int64(88), service.StatusDisabled).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(1)))

	now := time.Now().UTC()
	mock.ExpectQuery(`(?s)SELECT u\.id, u\.email, .* FROM users u\s+LEFT JOIN subsite_user_notes n ON n\.subsite_id = \$1 AND n\.user_id = u\.id\s+WHERE u\.subsite_id = \$1 AND u\.deleted_at IS NULL AND u\.status <> \$2\s+ORDER BY u\.id DESC\s+LIMIT \$3 OFFSET \$4`).
		WithArgs(int64(88), service.StatusDisabled, 20, 0).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "email", "username", "status", "balance_disabled",
			"balance", "total_recharged", "restrict_public_groups",
			"subsite_id", "last_login_at", "last_active_at", "created_at", "note",
		}).AddRow(int64(101), "active@example.com", "active", service.StatusActive, false, 0.0, 0.0, false, int64(88), nil, nil, now, ""))

	mock.ExpectQuery(`(?s)SELECT user_id, group_id FROM user_allowed_groups`).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "group_id"}))

	// Enrichment queries return empty rows cleanly.
	mock.ExpectQuery(`(?s)FROM usage_dashboard_hourly_users`).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "spent", "requests", "last_at"}))
	mock.ExpectQuery(`(?s)FROM subsite_bonus_wallets`).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "balance"}))
	mock.ExpectQuery(`(?s)FROM api_keys`).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "cnt", "max_last_used_at"}))
	mock.ExpectQuery(`(?s)FROM subsite_user_group_rates`).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "group_id", "rate_multiplier"}))
	mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "owner_transfer_in", "owner_redeem_in", "owner_clawback_out"}))

	users, pageRes, err := repo.ListSubsiteUsers(ctx, 88, service.SubsiteUserFilter{
		ExcludeDisabled:  true,
		PaginationParams: pagination.PaginationParams{Page: 1, PageSize: 20},
	})
	require.NoError(t, err)
	require.NotNil(t, pageRes)
	require.Equal(t, int64(1), pageRes.Total)
	require.Len(t, users, 1)
	require.Equal(t, "active@example.com", users[0].Email)
}

func TestSubsiteRepo_ListSubsiteUsers_ExcludeUnrechargedClause(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewSubsiteRepository(db)
	ctx := context.Background()

	mock.ExpectQuery(`(?s)SELECT COUNT\(\*\) FROM users u\s+LEFT JOIN .* refund_agg .* LEFT JOIN .* transfer_agg .* LEFT JOIN .* redeem_agg .* WHERE u\.subsite_id = \$1 AND u\.deleted_at IS NULL AND \(GREATEST\(COALESCE\(u\.total_recharged, 0\) - COALESCE\(refund_agg\.refunded_amount, 0\), 0\) > 0 OR COALESCE\(transfer_agg\.owner_transfer_in, 0\) > 0 OR COALESCE\(redeem_agg\.owner_redeem_in, 0\) > 0\)`).
		WithArgs(int64(88)).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(1)))

	now := time.Now().UTC()
	mock.ExpectQuery(`(?s)SELECT u\.id, u\.email, .* FROM users u\s+LEFT JOIN subsite_user_notes n ON n\.subsite_id = \$1 AND n\.user_id = u\.id\s+LEFT JOIN .* refund_agg .* LEFT JOIN .* transfer_agg .* LEFT JOIN .* redeem_agg .* LEFT JOIN .* spend_agg .* WHERE u\.subsite_id = \$1 AND u\.deleted_at IS NULL AND \(GREATEST\(COALESCE\(u\.total_recharged, 0\) - COALESCE\(refund_agg\.refunded_amount, 0\), 0\) > 0 OR COALESCE\(transfer_agg\.owner_transfer_in, 0\) > 0 OR COALESCE\(redeem_agg\.owner_redeem_in, 0\) > 0\)\s+ORDER BY COALESCE\(spend_agg\.total_spent, 0\) DESC, u\.id DESC\s+LIMIT \$2 OFFSET \$3`).
		WithArgs(int64(88), 20, 0).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "email", "username", "status", "balance_disabled",
			"balance", "total_recharged", "restrict_public_groups",
			"subsite_id", "last_login_at", "last_active_at", "created_at", "note",
		}).AddRow(int64(102), "funded@example.com", "funded", service.StatusActive, false, 12.5, 50.0, false, int64(88), nil, nil, now, ""))

	mock.ExpectQuery(`(?s)SELECT user_id, group_id FROM user_allowed_groups`).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "group_id"}))

	mock.ExpectQuery(`(?s)FROM usage_dashboard_hourly_users`).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "spent", "requests", "last_at"}))
	mock.ExpectQuery(`(?s)FROM subsite_bonus_wallets`).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "balance"}))
	mock.ExpectQuery(`(?s)FROM api_keys`).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "cnt", "max_last_used_at"}))
	mock.ExpectQuery(`(?s)FROM subsite_user_group_rates`).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "group_id", "rate_multiplier"}))
	mock.ExpectQuery(`(?s)FROM subsite_commission_ledger`).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "owner_transfer_in", "owner_redeem_in", "owner_clawback_out"}))

	users, pageRes, err := repo.ListSubsiteUsers(ctx, 88, service.SubsiteUserFilter{
		ExcludeUnrecharged: true,
		PaginationParams:   pagination.PaginationParams{Page: 1, PageSize: 20, SortBy: "total_spent", SortOrder: "desc"},
	})
	require.NoError(t, err)
	require.NotNil(t, pageRes)
	require.Equal(t, int64(1), pageRes.Total)
	require.Len(t, users, 1)
	require.Equal(t, "funded@example.com", users[0].Email)
}

func TestSubsiteUserListJoinsAndOrder_ExcludeUnrechargedComposition(t *testing.T) {
	sortKeys := []string{
		"", "id", "email", "user", "username", "status", "balance", "created_at", "last_login_at", "last_active_at",
		"total_recharged", "total_funded", "funding_breakdown", "total_spent", "usage",
	}

	for _, sortBy := range sortKeys {
		t.Run("off_"+sortBy, func(t *testing.T) {
			countJoin, selectJoin, _ := subsiteUserListJoinsAndOrder(sortBy, "desc", false)
			require.Empty(t, countJoin, "COUNT(*) should stay join-free when excludeUnrecharged is false")
			for _, alias := range []string{") refund_agg", ") transfer_agg", ") redeem_agg", ") spend_agg"} {
				require.LessOrEqual(t, strings.Count(selectJoin, alias), 1, "alias %s must never be duplicated in selectJoin", alias)
			}
		})

		t.Run("on_"+sortBy, func(t *testing.T) {
			countJoin, selectJoin, _ := subsiteUserListJoinsAndOrder(sortBy, "asc", true)
			for _, alias := range []string{") refund_agg", ") transfer_agg", ") redeem_agg"} {
				require.Equal(t, 1, strings.Count(countJoin, alias), "countJoin must include %s exactly once", alias)
				require.Equal(t, 1, strings.Count(selectJoin, alias), "selectJoin must include %s exactly once", alias)
			}
			require.Equal(t, 0, strings.Count(countJoin, ") spend_agg"), "countJoin should never join spend_agg")
			wantSpend := 0
			if sortBy == "total_spent" || sortBy == "usage" {
				wantSpend = 1
			}
			require.Equal(t, wantSpend, strings.Count(selectJoin, ") spend_agg"))
		})
	}
}
