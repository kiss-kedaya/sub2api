//go:build unit

package repository

import (
	"context"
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
			"subsite_id", "last_login_at", "created_at", "note",
		}).AddRow(int64(101), "active@example.com", "active", service.StatusActive, false, 0.0, 0.0, false, int64(88), nil, now, ""))

	mock.ExpectQuery(`(?s)SELECT user_id, group_id FROM user_allowed_groups`).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "group_id"}))

	// Enrichment queries return empty rows cleanly.
	mock.ExpectQuery(`(?s)FROM usage_dashboard_hourly_users`).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "spent", "requests", "last_at"}))
	mock.ExpectQuery(`(?s)FROM subsite_bonus_wallets`).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "balance"}))
	mock.ExpectQuery(`(?s)FROM api_keys`).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "cnt"}))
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
