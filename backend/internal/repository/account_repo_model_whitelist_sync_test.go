package repository

import (
	"context"
	"regexp"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/pkg/atrest"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestUpdateAccountModelMappingCASWritesOnlyWhenUnchanged(t *testing.T) {
	atrest.Reset()
	t.Cleanup(atrest.Reset)

	db, mock := newSQLMock(t)
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { _ = client.Close() })
	repo := &accountRepository{client: client, sql: db}

	mock.ExpectBegin()
	mock.ExpectExec(`(?s)UPDATE accounts.*credentials_cipher = NULL.*`+regexp.QuoteMeta("AND NOT (COALESCE(credentials, '{}'::jsonb) ? '_sealed')")).
		WithArgs(`{"gpt-5":"gpt-5","gpt-5-mini":"gpt-5-mini"}`, int64(7), `{"gpt-5":"gpt-5"}`, `{}`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectExec("INSERT INTO scheduler_outbox").
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	applied, err := repo.UpdateAccountModelMappingCAS(
		context.Background(),
		&service.Account{ID: 7, Credentials: map[string]any{}},
		map[string]string{"gpt-5": "gpt-5"},
		map[string]string{"gpt-5": "gpt-5", "gpt-5-mini": "gpt-5-mini"},
		map[string]any{},
	)
	require.NoError(t, err)
	require.True(t, applied)
	require.NoError(t, mock.ExpectationsWereMet())
}

// Zero rows means a concurrent edit changed model_mapping (or the account is
// gone). The runner must treat that as "skipped", never as a write.
func TestUpdateAccountModelMappingCASReportsConcurrentEdit(t *testing.T) {
	atrest.Reset()
	t.Cleanup(atrest.Reset)

	db, mock := newSQLMock(t)
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { _ = client.Close() })
	repo := &accountRepository{client: client, sql: db}

	mock.ExpectBegin()
	mock.ExpectExec("UPDATE accounts").
		WithArgs(sqlmock.AnyArg(), int64(7), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT COALESCE(credentials, '{}'::jsonb) ? '_sealed'")).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"sealed"}).AddRow(false))
	mock.ExpectRollback()

	applied, err := repo.UpdateAccountModelMappingCAS(
		context.Background(),
		&service.Account{ID: 7, Credentials: map[string]any{}},
		map[string]string{"a": "a"},
		map[string]string{"b": "b"},
		map[string]any{},
	)
	require.NoError(t, err)
	require.False(t, applied)
	require.NoError(t, mock.ExpectationsWereMet())
}

// A node with SUB2API_ATREST_ENABLED=false (e.g. mixed rollout or un-restarted
// sidecar) must never clear credentials_cipher on a sealed account row: the
// UPDATE excludes `_sealed` rows and fails closed with atrest.ErrSealingDisabled.
func TestUpdateAccountModelMappingCASRefusesSealedRowWhenSealingDisabled(t *testing.T) {
	configureRepositoryAtRestSealing(t, false)

	db, mock := newSQLMock(t)
	client := dbent.NewClient(dbent.Driver(entsql.OpenDB(dialect.Postgres, db)))
	t.Cleanup(func() { _ = client.Close() })
	repo := &accountRepository{client: client, sql: db}

	mock.ExpectBegin()
	mock.ExpectExec(`(?s)UPDATE accounts.*credentials_cipher = NULL.*`+regexp.QuoteMeta("AND NOT (COALESCE(credentials, '{}'::jsonb) ? '_sealed')")).
		WithArgs(sqlmock.AnyArg(), int64(34910), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectQuery(regexp.QuoteMeta("SELECT COALESCE(credentials, '{}'::jsonb) ? '_sealed'")).
		WithArgs(int64(34910)).
		WillReturnRows(sqlmock.NewRows([]string{"sealed"}).AddRow(true))
	mock.ExpectRollback()

	applied, err := repo.UpdateAccountModelMappingCAS(
		context.Background(),
		&service.Account{ID: 34910, Credentials: map[string]any{"api_key": "test-key"}},
		map[string]string{"gpt-5": "gpt-5"},
		map[string]string{"gpt-5": "gpt-5", "gpt-5-mini": "gpt-5-mini"},
		map[string]any{},
	)
	require.ErrorIs(t, err, atrest.ErrSealingDisabled)
	require.False(t, applied)
	require.NoError(t, mock.ExpectationsWereMet())
}
