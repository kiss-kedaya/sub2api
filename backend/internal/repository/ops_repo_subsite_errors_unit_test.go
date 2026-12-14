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
	"github.com/Wei-Shaw/sub2api/migrations"
	"github.com/stretchr/testify/require"
)

func TestBuildOpsErrorLogsWhere_UserSubsiteID(t *testing.T) {
	subID := int64(88)
	where, args := buildOpsErrorLogsWhere(&service.OpsErrorLogFilter{
		UserSubsiteID: &subID,
		View:          "all",
	})
	require.Contains(t, where, "e.user_subsite_id = $1")
	require.Contains(t, where, "(COALESCE(e.status_code, 0) >= 400 OR e.error_type = 'cyber_policy')")
	require.Equal(t, []any{subID}, args)

	zero := int64(0)
	whereNil, argsNil := buildOpsErrorLogsWhere(&service.OpsErrorLogFilter{UserSubsiteID: &zero, View: "all"})
	require.NotContains(t, whereNil, "e.user_subsite_id")
	require.Empty(t, argsNil)
}

func TestOpsInsertErrorLogArgs_UserSubsiteIDColumn(t *testing.T) {
	subID := int64(51)
	argsWithSub := opsInsertErrorLogArgs(&service.OpsInsertErrorLogInput{UserSubsiteID: &subID})
	require.Len(t, argsWithSub, opsErrorLogInsertColumnCount)
	require.Equal(t, sql.NullInt64{Int64: 51, Valid: true}, argsWithSub[45])

	argsNil := opsInsertErrorLogArgs(&service.OpsInsertErrorLogInput{})
	require.Len(t, argsNil, opsErrorLogInsertColumnCount)
	require.Equal(t, sql.NullInt64{}, argsNil[45])
}

func TestListErrorLogs_ScansNullableAndPopulatedSubsiteIDsWithBoundedCount(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mock.MatchExpectationsInOrder(false)

	repo := &opsRepository{db: db}
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	subID := int64(42)

	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM \(SELECT 1 FROM ops_error_logs e WHERE .*e\.user_subsite_id = \$1.* LIMIT \$2\) _c`).
		WithArgs(subID, 10001).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))

	cols := []string{
		"id", "created_at", "error_phase", "error_type", "error_owner", "error_source",
		"severity", "status_code", "platform", "model", "resolved", "resolved_at",
		"resolved_by_user_id", "resolved_by_email", "client_request_id", "request_id",
		"upstream_request_id", "error_message", "user_id", "user_email", "api_key_id",
		"account_id", "account_name", "group_id", "group_name", "client_ip", "request_path",
		"stream", "inbound_endpoint", "upstream_endpoint", "requested_model", "upstream_model",
		"user_agent", "request_type", "api_key_name", "api_key_deleted_at", "duration_ms",
		"provider_error_code", "network_error_type", "user_subsite_id", "account_subsite_id",
	}
	rows := sqlmock.NewRows(cols).
		AddRow(
			int64(101), now, "upstream", "upstream_error", "provider", "upstream_http",
			"P2", int64(502), "anthropic", "claude-sonnet-4-5", false, nil,
			nil, "", "", "req-dist-101",
			"up-req-101", "upstream failed", int64(7), "cust@sub.example", int64(11),
			int64(900), "main-acct", int64(3), "platform-raw-group", "198.51.100.1", "/v1/messages",
			true, "/v1/messages", "/v1/messages", "claude-sonnet-4-5", "claude-sonnet-4-5",
			"ua", int64(2), "key-1", nil, int64(450),
			"overloaded", "timeout", int64(42), nil,
		).
		AddRow(
			int64(102), now, "upstream", "upstream_error", "provider", "upstream_http",
			"P2", int64(503), "openai", "gpt-5", false, nil,
			nil, "", "", "req-self-102",
			"up-req-102", "upstream busy", int64(8), "cust2@sub.example", int64(12),
			int64(901), "own-acct", int64(4), "own-group", "198.51.100.2", "/v1/responses",
			false, "/v1/responses", "/v1/responses", "gpt-5", "gpt-5-2026",
			"ua2", int64(1), "key-2", nil, int64(320),
			"rate_limit", "connect", nil, int64(42),
		)

	mock.ExpectQuery(`SELECT\s+e\.id,\s+e\.created_at,.*e\.user_subsite_id,\s+a\.subsite_id`).
		WithArgs(subID, 20, 0).
		WillReturnRows(rows)

	res, err := repo.ListErrorLogs(context.Background(), &service.OpsErrorLogFilter{
		UserSubsiteID: &subID,
		View:          "all",
		Page:          1,
		PageSize:      20,
	})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
	require.Equal(t, 2, res.Total)
	require.Len(t, res.Errors, 2)

	require.NotNil(t, res.Errors[0].UserSubsiteID)
	require.Equal(t, int64(42), *res.Errors[0].UserSubsiteID)
	require.Nil(t, res.Errors[0].AccountSubsiteID)

	// Legacy NULL user_subsite_id scans cleanly without error.
	require.Nil(t, res.Errors[1].UserSubsiteID)
	require.NotNil(t, res.Errors[1].AccountSubsiteID)
	require.Equal(t, int64(42), *res.Errors[1].AccountSubsiteID)
}

func TestPrepareNonTransactionalMigration_OpsErrorLogsUserSubsiteIndex(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	mock.ExpectQuery(regexp.QuoteMeta(`FROM pg_class idx`)).
		WithArgs(opsErrorLogsUserSubsiteTimeIndex).
		WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(true))
	mock.ExpectExec(regexp.QuoteMeta(`DROP INDEX CONCURRENTLY IF EXISTS ` + opsErrorLogsUserSubsiteTimeIndex)).
		WillReturnResult(sqlmock.NewResult(0, 0))

	require.NoError(t, prepareNonTransactionalMigration(context.Background(), db, opsErrorLogsUserSubsiteTimeIndexMigration))
	require.NoError(t, mock.ExpectationsWereMet())

	for _, tc := range []struct {
		file      string
		wantNonTx bool
	}{
		{file: "478_ops_error_logs_user_subsite_id.sql", wantNonTx: false},
		{file: opsErrorLogsUserSubsiteTimeIndexMigration, wantNonTx: true},
	} {
		raw, readErr := migrations.FS.ReadFile(tc.file)
		require.NoError(t, readErr, "read %s", tc.file)
		nonTx, modeErr := validateMigrationExecutionMode(tc.file, string(raw))
		require.NoError(t, modeErr, "validate execution mode for %s", tc.file)
		require.Equal(t, tc.wantNonTx, nonTx, "execution mode mismatch for %s", tc.file)
	}
}
