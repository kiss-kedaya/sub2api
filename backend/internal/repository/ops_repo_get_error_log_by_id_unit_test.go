//go:build unit

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestGetErrorLogByID_SelectsAndScansUpstreamRequestID(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	repo := &opsRepository{db: db}
	now := time.Date(2026, 12, 4, 12, 0, 0, 0, time.UTC)

	cols := []string{
		"id",
		"created_at",
		"error_phase",
		"error_type",
		"error_owner",
		"error_source",
		"severity",
		"status_code",
		"platform",
		"model",
		"resolved",
		"resolved_at",
		"resolved_by_user_id",
		"client_request_id",
		"request_id",
		"upstream_request_id",
		"error_message",
		"error_body",
		"upstream_status_code",
		"upstream_error_message",
		"upstream_error_detail",
		"upstream_errors",
		"is_business_limited",
		"user_id",
		"user_email",
		"api_key_id",
		"account_id",
		"account_name",
		"group_id",
		"group_name",
		"client_ip",
		"request_path",
		"stream",
		"inbound_endpoint",
		"upstream_endpoint",
		"requested_model",
		"upstream_model",
		"request_type",
		"user_agent",
		"auth_latency_ms",
		"routing_latency_ms",
		"upstream_latency_ms",
		"response_latency_ms",
		"time_to_first_token_ms",
		"api_key_prefix",
		"api_key_name",
		"api_key_deleted_at",
		"request_headers",
		"upstream_request_headers",
		"upstream_response_headers",
		"duration_ms",
		"provider_error_code",
		"network_error_type",
		"user_subsite_id",
		"account_subsite_id",
		"client_status_code",
		"is_count_tokens",
		"redact_upstream_errors",
	}

	rows := sqlmock.NewRows(cols).AddRow(
		int64(42),
		now,
		"upstream",
		"upstream_error",
		"provider",
		"upstream_http",
		"P1",
		int64(503),
		"anthropic",
		"claude-sonnet-4-5",
		false,
		nil,
		nil,
		"cli-req-42",
		"req-42",
		"202612040343110636313488268d9d6hBPJEqUy",
		"upstream overloaded",
		`{"error":{"message":"overloaded"}}`,
		int64(529),
		"upstream overloaded",
		`{"type":"error"}`,
		`[]`,
		false,
		int64(7),
		"ops@example.com",
		int64(11),
		int64(99),
		"relay-acct",
		int64(3),
		"group-a",
		"198.51.100.10",
		"/v1/messages",
		true,
		"/v1/messages",
		"/v1/messages",
		"claude-sonnet-4-5",
		"claude-sonnet-4-5",
		int64(2),
		"claude-cli/2.0",
		int64(1),
		int64(2),
		int64(850),
		int64(860),
		int64(120),
		"key-pref",
		"prod-key",
		nil,
		`{"x-request-id":"req-42"}`,
		`{"x-request-id":"gw-out-42"}`,
		`{"x-oneapi-request-id":"202612040343110636313488268d9d6hBPJEqUy"}`,
		int64(980),
		"overloaded_error",
		"timeout",
		nil,
		nil,
		int64(503),
		false,
		true,
	)

	mock.ExpectQuery(`upstream_response_headers->>'x-oneapi-request-id'.*upstream_response_headers->>'request-id'`).
		WithArgs(int64(42)).
		WillReturnRows(rows)

	detail, err := repo.GetErrorLogByID(context.Background(), 42)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
	require.Equal(t, int64(42), detail.ID)
	require.Equal(t, "req-42", detail.RequestID)
	require.Equal(t, "cli-req-42", detail.ClientRequestID)
	require.Equal(t, "202612040343110636313488268d9d6hBPJEqUy", detail.UpstreamRequestID)
	require.Equal(t, "202612040343110636313488268d9d6hBPJEqUy", detail.UpstreamResponseHeaders["x-oneapi-request-id"])
	require.NotNil(t, detail.DurationMs)
	require.Equal(t, 980, *detail.DurationMs)
	require.Equal(t, "overloaded_error", detail.ProviderErrorCode)
	require.Equal(t, "timeout", detail.NetworkErrorType)
	require.Nil(t, detail.UserSubsiteID)
	require.Nil(t, detail.AccountSubsiteID)
	require.NotNil(t, detail.ClientStatusCode)
	require.Equal(t, 503, *detail.ClientStatusCode)
	require.False(t, detail.IsCountTokens)
	require.NotNil(t, detail.GroupRedactUpstreamErrors)
	require.True(t, *detail.GroupRedactUpstreamErrors)
}
