//go:build unit

package repository

import (
	"context"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

func TestUserRepository_BatchDisableUsers_DoesNotQueryDeadMCPOAuthTable(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	repo := &userRepository{client: client, sql: db}

	mock.ExpectBegin()
	mock.ExpectQuery(`(?s)UPDATE users SET status = \$1, updated_at = NOW\(\)\s+WHERE id = ANY\(\$2\) AND deleted_at IS NULL AND role <> \$3 AND status <> \$1\s+RETURNING id`).
		WithArgs(service.StatusDisabled, pq.Array([]int64{42, 7}), service.RoleAdmin).
		WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(42)).AddRow(int64(7)))
	mock.ExpectCommit()

	disabled, err := repo.BatchDisableUsers(context.Background(), []int64{42, 7})
	require.NoError(t, err)
	require.Equal(t, []int64{7, 42}, disabled)
	require.NoError(t, mock.ExpectationsWereMet())
}
