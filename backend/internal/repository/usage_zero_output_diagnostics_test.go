//go:build unit

package repository

import (
	"context"
	"encoding/json"
	"regexp"
	"testing"
	"time"

	sqlmock "github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

var zeroOutputDiagColumns = []string{
	"id", "usage_log_id", "request_id", "client_request_id", "account_id", "group_id",
	"model", "platform", "phase", "request_written", "upstream_status", "upstream_request_id",
	"upstream_headers", "upstream_body_snippet", "body_bytes_total", "body_truncated",
	"sse_event_count", "last_sse_event_type", "response_bytes", "downstream_bytes",
	"duration_ms", "error_summary", "created_at",
	"upstream_progress", "vendor_fingerprint", "waive_reason", "pre_waive_cost",
	"stop_reason", "delivered_content_bytes", "raw_usage_json",
}

func TestZeroOutputDiagLookupByIDAndFallbacks(t *testing.T) {
	now := time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC)

	t.Run("direct match by usage_log_id", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectQuery(`FROM usage_zero_output_diagnostics WHERE usage_log_id = \$1 AND created_at >= NOW\(\) - \(\$2 \* INTERVAL '1 day'\)`).
			WithArgs(int64(613074372), zeroOutputDiagRetentionDays).
			WillReturnRows(sqlmock.NewRows(zeroOutputDiagColumns).AddRow(
				int64(1), int64(613074372), "req-1", "cli-1", int64(34787), int64(119),
				"gpt-6.2-sol", "openai", "pre_header_client_cancel", true, 0, "",
				nil, "", int64(0), false, 0, "", int64(0), int64(26), 59979, "context canceled", now,
				"none", "new-api", "client_cancel_before_accepted", 0.025, "", int64(0), nil,
			))

		repo := newUsageLogRepositoryWithSQL(nil, db)
		got, err := repo.GetZeroOutputDiagnosticByUsageLogID(context.Background(), 613074372)
		require.NoError(t, err)
		require.NotNil(t, got)
		require.Equal(t, int64(613074372), got.UsageLogID)
		require.Equal(t, "pre_header_client_cancel", got.Phase)
		require.Equal(t, int64(26), got.DownstreamBytes)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("fallback to usage_logs.request_id when usage_log_id was 0 at async capture time", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectQuery(`FROM usage_zero_output_diagnostics WHERE usage_log_id = \$1 AND created_at >= NOW\(\) - \(\$2 \* INTERVAL '1 day'\)`).
			WithArgs(int64(613074197), zeroOutputDiagRetentionDays).
			WillReturnRows(sqlmock.NewRows(zeroOutputDiagColumns))
		mock.ExpectQuery(`FROM usage_logs WHERE id = \$1`).
			WithArgs(int64(613074197)).
			WillReturnRows(sqlmock.NewRows([]string{"request_id", "client_request_id", "created_at", "request_type", "openai_ws_mode"}).
				AddRow("client:abc-123", "abc-123", now, int16(service.RequestTypeStream), false))
		mock.ExpectQuery(`FROM usage_zero_output_diagnostics WHERE request_id = \$1 AND created_at >= \$2 AND created_at <= \$3 AND created_at >= NOW\(\) - \(\$4 \* INTERVAL '1 day'\)`).
			WithArgs("client:abc-123", now.Add(-zeroOutputDiagFallbackWindow), now.Add(zeroOutputDiagFallbackWindow), zeroOutputDiagRetentionDays).
			WillReturnRows(sqlmock.NewRows(zeroOutputDiagColumns).AddRow(
				int64(2), int64(0), "client:abc-123", "abc-123", int64(34787), int64(119),
				"gpt-6.2-sol", "openai", "upstream_zero_output", true, 200, "up-id-7",
				[]byte(`{"Content-Type":"text/event-stream"}`), "event: response.completed\n", int64(26), false, 1, "response.completed", int64(26), int64(26), 10063, "", now,
				"accepted", "sub2api", "upstream_zero_output", 0.012, "response.completed", int64(0), []byte(`{"input_tokens":100,"output_tokens":0}`),
			))

		repo := newUsageLogRepositoryWithSQL(nil, db)
		got, err := repo.GetZeroOutputDiagnosticByUsageLogID(context.Background(), 613074197)
		require.NoError(t, err)
		require.NotNil(t, got)
		require.Equal(t, "upstream_zero_output", got.Phase)
		require.Equal(t, "up-id-7", got.UpstreamRequestID)
		require.JSONEq(t, `{"Content-Type":"text/event-stream"}`, string(got.UpstreamHeaders))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("fallback to client_request_id when request_id did not match", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectQuery(`FROM usage_zero_output_diagnostics WHERE usage_log_id = \$1 AND created_at >= NOW\(\) - \(\$2 \* INTERVAL '1 day'\)`).
			WithArgs(int64(700), zeroOutputDiagRetentionDays).
			WillReturnRows(sqlmock.NewRows(zeroOutputDiagColumns))
		mock.ExpectQuery(`FROM usage_logs WHERE id = \$1`).
			WithArgs(int64(700)).
			WillReturnRows(sqlmock.NewRows([]string{"request_id", "client_request_id", "created_at", "request_type", "openai_ws_mode"}).
				AddRow("req-700", "cli-700", now, int16(service.RequestTypeStream), false))
		mock.ExpectQuery(`FROM usage_zero_output_diagnostics WHERE request_id = \$1 AND created_at >= \$2 AND created_at <= \$3 AND created_at >= NOW\(\) - \(\$4 \* INTERVAL '1 day'\)`).
			WithArgs("req-700", now.Add(-zeroOutputDiagFallbackWindow), now.Add(zeroOutputDiagFallbackWindow), zeroOutputDiagRetentionDays).
			WillReturnRows(sqlmock.NewRows(zeroOutputDiagColumns))
		mock.ExpectQuery(`FROM usage_zero_output_diagnostics WHERE client_request_id = \$1 AND created_at >= \$2 AND created_at <= \$3 AND created_at >= NOW\(\) - \(\$4 \* INTERVAL '1 day'\)`).
			WithArgs("cli-700", now.Add(-zeroOutputDiagFallbackWindow), now.Add(zeroOutputDiagFallbackWindow), zeroOutputDiagRetentionDays).
			WillReturnRows(sqlmock.NewRows(zeroOutputDiagColumns).AddRow(
				int64(3), int64(0), "other-req", "cli-700", int64(1), int64(2),
				"gpt-6.2-sol", "openai", "post_header_client_cancel", true, 200, "up-700",
				nil, "data: {}\n", int64(9), false, 1, "", int64(9), int64(9), 1500, "context canceled", now,
				"none", "", "client_cancel_before_accepted", 0.004, "", int64(0), nil,
			))

		repo := newUsageLogRepositoryWithSQL(nil, db)
		got, err := repo.GetZeroOutputDiagnosticByUsageLogID(context.Background(), 700)
		require.NoError(t, err)
		require.NotNil(t, got)
		require.Equal(t, "post_header_client_cancel", got.Phase)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("multi-turn WebSocket rows skip client_request_id fallback and return nil", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		mock.ExpectQuery(`FROM usage_zero_output_diagnostics WHERE usage_log_id = \$1 AND created_at >= NOW\(\) - \(\$2 \* INTERVAL '1 day'\)`).
			WithArgs(int64(801), zeroOutputDiagRetentionDays).
			WillReturnRows(sqlmock.NewRows(zeroOutputDiagColumns))
		mock.ExpectQuery(`FROM usage_logs WHERE id = \$1`).
			WithArgs(int64(801)).
			WillReturnRows(sqlmock.NewRows([]string{"request_id", "client_request_id", "created_at", "request_type", "openai_ws_mode"}).
				AddRow("ws-turn-2", "shared-ws-client-id", now, int16(service.RequestTypeWSV2), true))
		mock.ExpectQuery(`FROM usage_zero_output_diagnostics WHERE request_id = \$1 AND created_at >= \$2 AND created_at <= \$3 AND created_at >= NOW\(\) - \(\$4 \* INTERVAL '1 day'\)`).
			WithArgs("ws-turn-2", now.Add(-zeroOutputDiagFallbackWindow), now.Add(zeroOutputDiagFallbackWindow), zeroOutputDiagRetentionDays).
			WillReturnRows(sqlmock.NewRows(zeroOutputDiagColumns))
		// No client_request_id query may be issued for WebSocket rows.

		repo := newUsageLogRepositoryWithSQL(nil, db)
		got, err := repo.GetZeroOutputDiagnosticByUsageLogID(context.Background(), 801)
		require.NoError(t, err)
		require.Nil(t, got)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestZeroOutputDiagBatchFlushUsesAsyncCommitAndSanitizesNUL(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	now := time.Date(2026, 12, 9, 15, 0, 0, 0, time.UTC)
	mock.ExpectBegin()
	mock.ExpectExec(regexp.QuoteMeta("SET LOCAL synchronous_commit = off")).
		WillReturnResult(sqlmock.NewResult(0, 0))
	mock.ExpectExec(`(?s)INSERT INTO usage_zero_output_diagnostics.*VALUES \(\$1,\$2.*\$12::jsonb.*\$29::jsonb\)`).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectCommit()

	repo := newUsageLogRepositoryWithSQL(nil, db)
	repo.flushZeroOutputDiagBatch(context.Background(), []service.UsageZeroOutputDiagnostic{{
		UsageLogID:            10,
		RequestID:             "req-nul\x00-1",
		Model:                 "gpt-6.2-sol",
		Platform:              "openai",
		Phase:                 service.ZeroOutputPhaseUpstreamZeroOutput,
		RequestWritten:        true,
		UpstreamStatus:        200,
		UpstreamHeaders:       json.RawMessage(`{"X-Request-Id":"ok"}`),
		UpstreamBodySnippet:   "body\x00with\xffnul",
		UpstreamProgress:      "accepted",
		VendorFingerprint:     "sub2api",
		WaiveReason:           "upstream_zero_output",
		PreWaiveCost:          0.015,
		StopReason:            "response.incomplete",
		DeliveredContentBytes: 0,
		RawUsageJSON:          json.RawMessage(`{"input_tokens":120,"output_tokens":0}`),
		CreatedAt:             now,
	}})
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestZeroOutputDiagAccountProfileAggregates(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	since := time.Date(2026, 12, 9, 0, 0, 0, 0, time.UTC)
	mock.ExpectQuery(`(?s)FROM usage_zero_output_diagnostics\s+WHERE account_id = \$1 AND created_at >= \$2\s+GROUP BY 1, 2`).
		WithArgs(int64(34787), since).
		WillReturnRows(sqlmock.NewRows([]string{
			"progress", "phase", "cnt", "total_pre_waive_cost", "sample_ids_json", "latest_vendor_fp",
		}).
			AddRow("accepted", "post_header_client_cancel", int64(8), 0.24, `["up-1","up-2","up-3"]`, "sub2api").
			AddRow("none", "pre_header_client_cancel", int64(3), 0.05, `["up-4"]`, ""))

	repo := newUsageLogRepositoryWithSQL(nil, db)
	agg, err := repo.GetAccountZeroOutputProfileAggregates(context.Background(), 34787, since)
	require.NoError(t, err)
	require.NotNil(t, agg)
	require.Equal(t, "sub2api", agg.DetectedVendorFingerprint)
	require.Len(t, agg.Buckets, 2)
	require.Equal(t, "accepted", agg.Buckets[0].Progress)
	require.Equal(t, int64(8), agg.Buckets[0].Count)
	require.InDelta(t, 0.24, agg.Buckets[0].TotalPreWaiveCost, 1e-12)
	require.Equal(t, []string{"up-1", "up-2", "up-3"}, agg.Buckets[0].SampleUpstreamRequestIDs)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestZeroOutputDiagRetentionSQL(t *testing.T) {
	require.Equal(t, 3, zeroOutputDiagRetentionDays)
	q := zeroOutputDiagPruneSQL()
	require.Contains(t, q, "WHERE ctid IN (SELECT ctid FROM usage_zero_output_diagnostics WHERE created_at < NOW() - INTERVAL '3 days' LIMIT 5000)")
}
