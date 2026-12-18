//go:build unit

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestListErrorLogs_IncludeUpstreamErrorsOptIn(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mock.MatchExpectationsInOrder(false)

	repo := &opsRepository{db: db}
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	uid := int64(42)

	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM \(SELECT 1 FROM ops_error_logs e WHERE .*e\.user_id = \$1.* LIMIT \$2\) _c`).
		WithArgs(uid, 10001).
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
		"upstream_errors", "client_status_code", "redact_upstream_errors",
	}
	rows := sqlmock.NewRows(cols).
		AddRow(
			int64(201), now, "upstream", "invalid_request_error", "provider", "upstream_http",
			"P2", int64(400), "anthropic", "claude-sonnet-4-5", false, nil,
			nil, "", "", "req-optin-201",
			"up-req-201", "invalid request", int64(42), "u@example.com", int64(11),
			int64(9), "acct-1", int64(3), "Claude", "198.51.100.1", "/v1/messages",
			true, "/v1/messages", "/v1/messages", "claude-sonnet-4-5", "claude-sonnet-4-5",
			"ua", int64(2), "key-1", nil, int64(1000),
			"", "", nil, nil,
			`[{"upstream_status_code":429,"message":"rate limit"},{"upstream_status_code":400,"message":"invalid request"}]`,
			int64(400), false,
		).
		AddRow(
			int64(202), now, "routing", "no_available_accounts", "platform", "gateway",
			"P2", int64(503), "openai", "gpt-5", false, nil,
			nil, "", "", "req-optin-202",
			"", "No available accounts", int64(42), "u@example.com", int64(11),
			nil, "", int64(4), "OpenAI", "198.51.100.1", "/v1/responses",
			false, "/v1/responses", "", "gpt-5", "",
			"ua", int64(1), "key-1", nil, int64(320),
			"", "", nil, nil,
			"null", int64(503), true,
		)

	mock.ExpectQuery(`COALESCE\(e\.upstream_errors::text, ''\),\s+e\.status_code,\s+g\.redact_upstream_errors`).
		WithArgs(uid, 20, 0).
		WillReturnRows(rows)

	res, err := repo.ListErrorLogs(context.Background(), &service.OpsErrorLogFilter{
		UserID:                &uid,
		View:                  "all",
		IncludeUpstreamErrors: true,
		Page:                  1,
		PageSize:              20,
	})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
	require.Len(t, res.Errors, 2)

	require.Contains(t, res.Errors[0].UpstreamErrors, `"upstream_status_code":429`)
	require.NotNil(t, res.Errors[0].ClientStatusCode)
	require.Equal(t, 400, *res.Errors[0].ClientStatusCode)
	require.NotNil(t, res.Errors[0].GroupRedactUpstreamErrors)
	require.False(t, *res.Errors[0].GroupRedactUpstreamErrors)

	// "null" normalized to "".
	require.Equal(t, "", res.Errors[1].UpstreamErrors)
	require.NotNil(t, res.Errors[1].ClientStatusCode)
	require.Equal(t, 503, *res.Errors[1].ClientStatusCode)
	require.NotNil(t, res.Errors[1].GroupRedactUpstreamErrors)
	require.True(t, *res.Errors[1].GroupRedactUpstreamErrors)
}
