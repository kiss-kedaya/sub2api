//go:build unit

package repository

import (
	"context"
	"database/sql"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func TestSubsiteRepo_GetSubsiteUserByEmail(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := NewSubsiteRepository(db)
	resolver, ok := repo.(service.SubsiteUserEmailResolver)
	require.True(t, ok)

	ctx := context.Background()
	now := time.Now().UTC()

	// Not found / cross-subsite returns ErrSubsiteUserNotMember
	mock.ExpectQuery(`(?s)SELECT id\s+FROM users\s+WHERE subsite_id = \$1\s+AND LOWER\(email\) = LOWER\(\$2\)\s+AND deleted_at IS NULL\s+LIMIT 1`).
		WithArgs(int64(7), "foreign@other.test").
		WillReturnError(sql.ErrNoRows)
	_, err = resolver.GetSubsiteUserByEmail(ctx, 7, "foreign@other.test")
	require.ErrorIs(t, err, service.ErrSubsiteUserNotMember)

	// Found in subsite resolves full summary
	mock.ExpectQuery(`(?s)SELECT id\s+FROM users\s+WHERE subsite_id = \$1\s+AND LOWER\(email\) = LOWER\(\$2\)\s+AND deleted_at IS NULL\s+LIMIT 1`).
		WithArgs(int64(7), "Alice@Sub.Test").
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(101)))

	mock.ExpectQuery(`(?s)SELECT u\.id, u\.email, .* FROM users u\s+LEFT JOIN subsite_user_notes n ON n\.subsite_id = \$2 AND n\.user_id = u\.id\s+WHERE u\.id = \$1 AND u\.subsite_id = \$2 AND u\.deleted_at IS NULL`).
		WithArgs(int64(101), int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "email", "username", "status", "balance_disabled",
			"balance", "total_recharged", "restrict_public_groups",
			"subsite_id", "last_login_at", "last_active_at", "created_at", "note",
		}).AddRow(int64(101), "alice@sub.test", "alice", service.StatusActive, false, 12.5, 20.0, false, int64(7), nil, nil, now, ""))

	mock.ExpectQuery(`SELECT user_id, group_id FROM user_allowed_groups WHERE user_id = ANY\(\$1\)`).
		WithArgs(pq.Array([]int64{101})).
		WillReturnRows(sqlmock.NewRows([]string{"user_id", "group_id"}))

	got, err := resolver.GetSubsiteUserByEmail(ctx, 7, "  Alice@Sub.Test ")
	require.NoError(t, err)
	require.NotNil(t, got)
	require.Equal(t, int64(101), got.ID)
	require.Equal(t, "alice@sub.test", got.Email)
}
