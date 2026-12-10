//go:build unit

package repository

import (
	"context"
	"database/sql"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

var (
	usageLogStaticInsertShapeRe = regexp.MustCompile(`(?s)INSERT INTO usage_logs \((.*?)\) VALUES \((.*?)\)`)
	usageLogPlaceholderRe       = regexp.MustCompile(`\$(\d+)`)
)

// newSQLCapturingMock 返回把实际下发 SQL 记录到 captured 的 sqlmock；语句一律视为匹配，
// 参数仍由 WithArgs 校验。
func newSQLCapturingMock(t *testing.T, captured *[]string) (*sql.DB, sqlmock.Sqlmock) {
	t.Helper()
	matcher := sqlmock.QueryMatcherFunc(func(_, actualSQL string) error {
		*captured = append(*captured, actualSQL)
		return nil
	})
	db, mock, err := sqlmock.New(sqlmock.QueryMatcherOption(matcher))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db, mock
}

// requireStaticInsertMatchesArgTypes 断言手写的 INSERT：列清单长度与 VALUES 占位符数量
// 都等于 usageLogInsertArgTypes，且占位符恰为 $1..$N 各出现一次。
func requireStaticInsertMatchesArgTypes(t *testing.T, query string) {
	t.Helper()
	m := usageLogStaticInsertShapeRe.FindStringSubmatch(query)
	require.Len(t, m, 3, "unrecognised INSERT shape:\n%s", query)

	want := len(usageLogInsertArgTypes)
	columns := 0
	for _, col := range strings.Split(m[1], ",") {
		if strings.TrimSpace(col) != "" {
			columns++
		}
	}
	require.Equal(t, want, columns, "INSERT column list must match usageLogInsertArgTypes")

	seen := make(map[int]struct{}, want)
	for _, ph := range usageLogPlaceholderRe.FindAllStringSubmatch(m[2], -1) {
		n, err := strconv.Atoi(ph[1])
		require.NoError(t, err)
		_, dup := seen[n]
		require.False(t, dup, "duplicate placeholder $%d", n)
		seen[n] = struct{}{}
	}
	require.Len(t, seen, want, "VALUES placeholder count must match usageLogInsertArgTypes")
	for i := 1; i <= want; i++ {
		_, ok := seen[i]
		require.True(t, ok, "missing placeholder $%d", i)
	}
}

// TestUsageLogStaticInsertShape_PlaceholdersMatchArgTypes 覆盖两条不经占位符生成器、
// 直接手写 $1..$N 的 INSERT 路径，防止加列后漏补占位符只在集成测试才暴露。
func TestUsageLogStaticInsertShape_PlaceholdersMatchArgTypes(t *testing.T) {
	upstreamRequestID := "20260902080329-oneapi"
	log := &service.UsageLog{
		UserID:            1,
		APIKeyID:          2,
		AccountID:         3,
		RequestID:         "client:insert-shape",
		UpstreamRequestID: &upstreamRequestID,
		Model:             "claude-3",
		InputTokens:       10,
		CreatedAt:         time.Date(2026, 9, 2, 12, 0, 0, 0, time.UTC),
	}
	prepared := prepareUsageLogInsert(log)
	args := anySliceToDriverValues(prepared.args)

	t.Run("createSingle", func(t *testing.T) {
		var captured []string
		db, mock := newSQLCapturingMock(t, &captured)
		repo := &usageLogRepository{sql: db}

		mock.ExpectQuery("INSERT INTO usage_logs").
			WithArgs(args...).
			WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(int64(1), log.CreatedAt))

		inserted, err := repo.Create(context.Background(), log)
		require.NoError(t, err)
		require.True(t, inserted)
		require.NoError(t, mock.ExpectationsWereMet())
		require.Len(t, captured, 1)
		requireStaticInsertMatchesArgTypes(t, captured[0])
	})

	t.Run("execUsageLogInsertNoResult", func(t *testing.T) {
		var captured []string
		db, mock := newSQLCapturingMock(t, &captured)

		mock.ExpectQuery("INSERT INTO usage_logs").
			WithArgs(args...).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(int64(42)))

		id, err := execUsageLogInsertNoResult(context.Background(), db, prepared)
		require.NoError(t, err)
		require.Equal(t, int64(42), id)
		require.NoError(t, mock.ExpectationsWereMet())
		require.Len(t, captured, 1)
		requireStaticInsertMatchesArgTypes(t, captured[0])
	})
}

// TestPrepareUsageLogInsert_UpstreamRequestIDArgWiring 把 upstream_request_id 钉在
// session_id 之前，与参数类型表保持同位；缺失时落 NULL 而不是空串。
func TestPrepareUsageLogInsert_UpstreamRequestIDArgWiring(t *testing.T) {
	upstreamRequestID := "req_upstream_123"
	prepared := prepareUsageLogInsert(&service.UsageLog{
		UserID:            1,
		APIKeyID:          2,
		RequestID:         "client:wiring",
		Model:             "gpt-5",
		UpstreamRequestID: &upstreamRequestID,
		CreatedAt:         time.Now().UTC(),
	})
	require.Len(t, prepared.args, len(usageLogInsertArgTypes))

	idx := len(prepared.args) - 12
	arg, ok := prepared.args[idx].(sql.NullString)
	require.True(t, ok, "upstream_request_id arg should be sql.NullString, got %T", prepared.args[idx])
	require.True(t, arg.Valid)
	require.Equal(t, upstreamRequestID, arg.String)
	require.Equal(t, "text", usageLogInsertArgTypes[idx])

	absent := prepareUsageLogInsert(&service.UsageLog{UserID: 1, APIKeyID: 2, RequestID: "client:absent", Model: "gpt-5", CreatedAt: time.Now().UTC()})
	nullArg, ok := absent.args[idx].(sql.NullString)
	require.True(t, ok)
	require.False(t, nullArg.Valid, "absent upstream request id must be NULL")

	require.Contains(t, usageLogSelectColumns, "upstream_request_id")
}

// TestPrepareUsageLogInsert_ServiceTierMultiplierArgWiring pins service_tier_multiplier
// right before created_at (which stays last), numeric, and NULL when it was not recorded.
func TestPrepareUsageLogInsert_ServiceTierMultiplierArgWiring(t *testing.T) {
	multiplier := 1.5
	prepared := prepareUsageLogInsert(&service.UsageLog{
		UserID: 1, APIKeyID: 2, RequestID: "client:tier-multiplier", Model: "gpt-5",
		ServiceTierMultiplier: &multiplier, CreatedAt: time.Now().UTC(),
	})
	require.Len(t, prepared.args, len(usageLogInsertArgTypes))

	idx := len(prepared.args) - 9
	require.Equal(t, "numeric", usageLogInsertArgTypes[idx])
	require.Equal(t, "timestamptz", usageLogInsertArgTypes[len(usageLogInsertArgTypes)-1], "created_at stays last")
	got, ok := prepared.args[idx].(*float64)
	require.True(t, ok, "service_tier_multiplier arg should be a *float64, got %T", prepared.args[idx])
	require.NotNil(t, got)
	require.Equal(t, multiplier, *got)

	absent := prepareUsageLogInsert(&service.UsageLog{UserID: 1, APIKeyID: 2, RequestID: "client:no-tier", Model: "gpt-5", CreatedAt: time.Now().UTC()})
	none, ok := absent.args[idx].(*float64)
	require.True(t, ok)
	require.Nil(t, none, "a request without a premium tier stores NULL")
}

// TestPrepareUsageLogInsert_ResponseIDsArgWiring pins response_request_id,
// client_request_id, and response_msg_id right before upstream_request_id.
func TestPrepareUsageLogInsert_ResponseIDsArgWiring(t *testing.T) {
	respID := "4276cee5-69e9-497a-9318-f99c84625bac"
	clientID := "564966d3-8995-44d3-bc78-b5730b19a922"
	msgID := "msg_011ChSwsWaLgTDX3Ay9jabZw"
	prepared := prepareUsageLogInsert(&service.UsageLog{
		UserID:            1,
		APIKeyID:          2,
		RequestID:         "client:" + clientID,
		ResponseRequestID: &respID,
		ClientRequestID:   &clientID,
		ResponseMsgID:     &msgID,
		Model:             "claude-opus-5-5",
		CreatedAt:         time.Now().UTC(),
	})
	require.Len(t, prepared.args, len(usageLogInsertArgTypes))

	checks := []struct {
		name string
		idx  int
		want string
	}{
		{"response_request_id", len(prepared.args) - 15, respID},
		{"client_request_id", len(prepared.args) - 14, clientID},
		{"response_msg_id", len(prepared.args) - 13, msgID},
	}
	for _, tc := range checks {
		require.Equal(t, "text", usageLogInsertArgTypes[tc.idx], tc.name)
		arg, ok := prepared.args[tc.idx].(sql.NullString)
		require.True(t, ok, "%s should be sql.NullString", tc.name)
		require.True(t, arg.Valid, tc.name)
		require.Equal(t, tc.want, arg.String, tc.name)
		require.Contains(t, usageLogSelectColumns, tc.name)
	}

	absent := prepareUsageLogInsert(&service.UsageLog{UserID: 1, APIKeyID: 2, RequestID: "client:absent-ids", Model: "claude-opus-5-5", CreatedAt: time.Now().UTC()})
	for _, tc := range checks {
		nullArg, ok := absent.args[tc.idx].(sql.NullString)
		require.True(t, ok, tc.name)
		require.False(t, nullArg.Valid, "absent %s must be NULL", tc.name)
	}
}

func TestPrepareUsageLogInsert_DiagnosticMetadataArgWiring(t *testing.T) {
	statusCode := int16(200)
	failover := int16(2)
	stopReason := "response.incomplete"
	prepared := prepareUsageLogInsert(&service.UsageLog{
		UserID:             1,
		APIKeyID:           2,
		RequestID:          "client:diag-meta",
		Model:              "gpt-5.4",
		DiagFlags:          service.DiagFlagClientDisconnect | service.DiagFlagZeroOutputWaived | service.DiagFlagHadFailover,
		UpstreamStatusCode: &statusCode,
		FailoverAttempts:   &failover,
		StopReason:         &stopReason,
		CreatedAt:          time.Now().UTC(),
	})
	require.Len(t, prepared.args, len(usageLogInsertArgTypes))
	n := len(prepared.args)
	require.Equal(t, "smallint", usageLogInsertArgTypes[n-5])
	require.Equal(t, "smallint", usageLogInsertArgTypes[n-4])
	require.Equal(t, "smallint", usageLogInsertArgTypes[n-3])
	require.Equal(t, "text", usageLogInsertArgTypes[n-2])
	require.Equal(t, "timestamptz", usageLogInsertArgTypes[n-1])

	require.Equal(t, service.DiagFlagClientDisconnect|service.DiagFlagZeroOutputWaived|service.DiagFlagHadFailover, prepared.args[n-5])
	require.Equal(t, sql.NullInt16{Int16: 200, Valid: true}, prepared.args[n-4])
	require.Equal(t, sql.NullInt16{Int16: 2, Valid: true}, prepared.args[n-3])
	require.Equal(t, sql.NullString{String: "response.incomplete", Valid: true}, prepared.args[n-2])

	for _, col := range []string{"diag_flags", "upstream_status_code", "failover_attempts", "stop_reason"} {
		require.Contains(t, usageLogSelectColumns, col)
	}
}
