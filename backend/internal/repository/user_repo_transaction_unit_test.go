//go:build unit

package repository

import (
	"context"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/stretchr/testify/require"
	"testing"
	"time"
)

func TestGetByIDReusesCreditTransaction(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()
	db.SetMaxOpenConns(1)
	client := dbent.NewClient(dbent.Driver(dbent.OpenDB(dbent.DialectPostgres, db)))
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	mock.ExpectBegin()
	tx, err := client.Tx(ctx)
	require.NoError(t, err)
	defer func() { _ = tx.Rollback() }()
	now := time.Now().UTC()
	userCols := []string{
		"id", "created_at", "updated_at", "deleted_at",
		"email", "password_hash", "role", "balance", "frozen_balance", "concurrency", "status",
		"username", "notes",
		"totp_secret_encrypted", "totp_enabled", "totp_enabled_at",
		"signup_source", "last_login_at", "last_active_at",
		"restrict_public_groups",
		"balance_notify_enabled", "balance_notify_threshold_type", "balance_notify_threshold",
		"balance_notify_extra_emails", "balance_notify_primary_email_disabled",
		"total_recharged", "rpm_limit",
		"subsite_id", "subsite_bound_at", "subsite_pre_migration_balance",
		"balance_disabled",
	}
	mock.ExpectQuery(`SELECT .* FROM users WHERE id = \$1 AND deleted_at IS NULL`).
		WithArgs(int64(42)).
		WillReturnRows(sqlmock.NewRows(userCols).AddRow(
			int64(42), now, now, nil,
			"fixture@example.invalid", "hash", "user", 3.5, 0.0, 5, "active",
			"", "",
			nil, false, nil,
			"email", nil, nil,
			false,
			true, "fixed", nil,
			"[]", false,
			0.0, 0,
			nil, nil, 0.0,
			false,
		))
	mock.ExpectQuery(`SELECT user_id, group_id FROM user_allowed_groups`).WillReturnRows(sqlmock.NewRows([]string{"user_id", "group_id"}).AddRow(42, 7))
	user, err := NewUserRepository(client, db).GetByID(dbent.NewTxContext(ctx, tx), 42)
	require.NoError(t, err)
	require.EqualValues(t, 42, user.ID)
	require.Equal(t, 3.5, user.Balance)
	require.Equal(t, []int64{7}, user.AllowedGroups)
	mock.ExpectRollback()
	require.NoError(t, tx.Rollback())
	require.NoError(t, mock.ExpectationsWereMet())
}
