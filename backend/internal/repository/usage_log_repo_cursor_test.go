package repository

import (
	"context"
	"database/sql/driver"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func usageLogSelectColumnNames() []string {
	parts := strings.Split(usageLogSelectColumns, ",")
	for i := range parts {
		parts[i] = strings.TrimSpace(parts[i])
	}
	return parts
}

func usageLogMockRowValues(id, userID int64, model, requestedModel string, createdAt time.Time) []driver.Value {
	cols := usageLogSelectColumnNames()
	vals := make([]driver.Value, len(cols))
	for i, col := range cols {
		switch col {
		case "id":
			vals[i] = id
		case "user_id":
			vals[i] = userID
		case "api_key_id":
			vals[i] = int64(10)
		case "account_id":
			vals[i] = int64(20)
		case "model":
			vals[i] = model
		case "requested_model":
			if requestedModel != "" {
				vals[i] = requestedModel
			}
		case "input_tokens", "output_tokens", "cache_creation_tokens", "cache_read_tokens",
			"cache_creation_5m_tokens", "cache_creation_1h_tokens", "image_output_tokens",
			"image_input_tokens", "billing_type", "request_type", "image_count", "video_count":
			vals[i] = int64(0)
		case "image_output_cost", "image_input_cost", "input_cost", "output_cost",
			"cache_creation_cost", "cache_read_cost", "total_cost", "actual_cost":
			vals[i] = float64(0)
		case "rate_multiplier":
			vals[i] = float64(1)
		case "stream", "openai_ws_mode", "cache_ttl_overridden", "long_context_billing_applied", "native_compaction_v2":
			vals[i] = false
		case "created_at":
			vals[i] = createdAt
		default:
			vals[i] = nil
		}
	}
	return vals
}

func TestListWithFiltersCursorMode_CreatedAtDescAndSnapshotMaxID(t *testing.T) {
	ctx := context.Background()
	db, mock, captured := newCapturingSQLMock(t)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	start, end := usagePageWindow()

	t1 := start.Add(3 * time.Hour).UTC()
	t2 := start.Add(2 * time.Hour).UTC()
	t3 := start.Add(1 * time.Hour).UTC()

	// Page 1: anchors MAX(id) = 500, fetches LIMIT 3 (pageSize 2 + 1), skips COUNT(*) and OFFSET.
	mock.ExpectQuery("SELECT COALESCE\\(MAX\\(id\\), 0\\) FROM usage_logs").
		WillReturnRows(sqlmock.NewRows([]string{"coalesce"}).AddRow(int64(500)))
	page1Rows := sqlmock.NewRows(usageLogSelectColumnNames()).
		AddRow(usageLogMockRowValues(103, 7, "gpt-5.4", "gpt-5.4", t1)...).
		AddRow(usageLogMockRowValues(102, 7, "gpt-5.4", "gpt-5.4", t2)...).
		AddRow(usageLogMockRowValues(101, 7, "gpt-5.4", "gpt-5.4", t3)...)
	mock.ExpectQuery("SELECT").WithArgs(int64(7), start, end, int64(500), 3).WillReturnRows(page1Rows)

	filters := usagestats.UsageLogFilters{
		UserID:     7,
		StartTime:  &start,
		EndTime:    &end,
		CursorMode: true,
	}
	logs1, res1, err := repo.listUsageLogsWithCursor(ctx, []string{"user_id = $1", "created_at >= $2", "created_at < $3"}, []any{int64(7), start, end}, pagination.PaginationParams{
		Page:      1,
		PageSize:  2,
		SortBy:    "created_at",
		SortOrder: "desc",
	}, filters.Cursor, true)
	require.NoError(t, err)
	require.Len(t, logs1, 2)
	require.Equal(t, int64(103), logs1[0].ID)
	require.Equal(t, int64(102), logs1[1].ID)
	require.True(t, res1.HasMore)
	require.Equal(t, 2, res1.PageSize)
	require.NotEmpty(t, res1.NextCursor)
	require.NotContains(t, captured.last(), "OFFSET")
	require.NotContains(t, captured.last(), "COUNT(")
	require.Contains(t, captured.last(), "id <= $4")
	require.Contains(t, captured.last(), "ORDER BY created_at DESC, id DESC LIMIT $5")

	parsedCursor, err := usagestats.ParseUsageLogCursor(res1.NextCursor, "created_at", "desc")
	require.NoError(t, err)
	require.Equal(t, int64(102), parsedCursor.ID)
	require.Equal(t, int64(500), parsedCursor.MaxID)
	require.True(t, parsedCursor.CreatedAt.Equal(t2))

	// Page 2: reuses MaxID=500 from cursor without querying MAX(id), seeks strictly past (t2, 102).
	page2Rows := sqlmock.NewRows(usageLogSelectColumnNames()).
		AddRow(usageLogMockRowValues(101, 7, "gpt-5.4", "gpt-5.4", t3)...)
	mock.ExpectQuery("SELECT").WithArgs(int64(7), start, end, int64(500), t2, int64(102), 3).WillReturnRows(page2Rows)

	logs2, res2, err := repo.listUsageLogsWithCursor(ctx, []string{"user_id = $1", "created_at >= $2", "created_at < $3"}, []any{int64(7), start, end}, pagination.PaginationParams{
		Page:      1,
		PageSize:  2,
		SortBy:    "created_at",
		SortOrder: "desc",
	}, parsedCursor, true)
	require.NoError(t, err)
	require.Len(t, logs2, 1)
	require.Equal(t, int64(101), logs2[0].ID)
	require.False(t, res2.HasMore)
	require.Empty(t, res2.NextCursor)
	require.Contains(t, captured.last(), "created_at <= $5 AND (created_at < $5 OR id < $6)")
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestListWithFiltersCursorMode_CreatedAtAscAndModelSorts(t *testing.T) {
	ctx := context.Background()
	start, end := usagePageWindow()

	t.Run("created_at asc uses >= and > seek predicates", func(t *testing.T) {
		db, mock, captured := newCapturingSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)
		cursorTime := start.Add(time.Minute).UTC()
		cursor := &usagestats.UsageLogCursor{
			SortBy:    "created_at",
			SortOrder: "asc",
			ID:        10,
			CreatedAt: &cursorTime,
			MaxID:     99,
		}
		mock.ExpectQuery("SELECT").WithArgs(int64(7), int64(99), cursorTime, int64(10), 3).
			WillReturnRows(sqlmock.NewRows(usageLogSelectColumnNames()))

		logs, res, err := repo.listUsageLogsWithCursor(ctx, []string{"user_id = $1"}, []any{int64(7)}, pagination.PaginationParams{
			Page: 1, PageSize: 2, SortBy: "created_at", SortOrder: "asc",
		}, cursor, true)
		require.NoError(t, err)
		require.Empty(t, logs)
		require.False(t, res.HasMore)
		require.Empty(t, res.NextCursor)
		require.Contains(t, captured.last(), "created_at >= $3 AND (created_at > $3 OR id > $4)")
		require.Contains(t, captured.last(), "ORDER BY created_at ASC, id ASC LIMIT $5")
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("model desc encodes trimmed effective requested_model and uses effective model seek", func(t *testing.T) {
		db, mock, captured := newCapturingSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)

		mock.ExpectQuery("SELECT COALESCE\\(MAX\\(id\\), 0\\) FROM usage_logs").
			WillReturnRows(sqlmock.NewRows([]string{"coalesce"}).AddRow(int64(80)))
		rows := sqlmock.NewRows(usageLogSelectColumnNames()).
			AddRow(usageLogMockRowValues(50, 7, "upstream-model", "  claude-opus-4  ", start)...).
			AddRow(usageLogMockRowValues(40, 7, "upstream-model", "", end)...)
		mock.ExpectQuery("SELECT").WithArgs(int64(7), int64(80), 2).WillReturnRows(rows)

		logs, res, err := repo.listUsageLogsWithCursor(ctx, []string{"user_id = $1"}, []any{int64(7)}, pagination.PaginationParams{
			Page: 1, PageSize: 1, SortBy: "model", SortOrder: "desc",
		}, nil, true)
		require.NoError(t, err)
		require.Len(t, logs, 1)
		require.True(t, res.HasMore)

		cursor, err := usagestats.ParseUsageLogCursor(res.NextCursor, "model", "desc")
		require.NoError(t, err)
		require.NotNil(t, cursor.Model)
		require.Equal(t, "claude-opus-4", *cursor.Model)
		require.Equal(t, int64(50), cursor.ID)
		require.Equal(t, int64(80), cursor.MaxID)

		mock.ExpectQuery("SELECT").WithArgs(int64(7), int64(80), "claude-opus-4", int64(50), 2).
			WillReturnRows(sqlmock.NewRows(usageLogSelectColumnNames()))
		_, res2, err := repo.listUsageLogsWithCursor(ctx, []string{"user_id = $1"}, []any{int64(7)}, pagination.PaginationParams{
			Page: 1, PageSize: 1, SortBy: "model", SortOrder: "desc",
		}, cursor, true)
		require.NoError(t, err)
		require.False(t, res2.HasMore)
		require.Contains(t, captured.last(), "(COALESCE(NULLIF(TRIM(requested_model), ''), model) < $3 OR (COALESCE(NULLIF(TRIM(requested_model), ''), model) = $3 AND id < $4))")
		require.Contains(t, captured.last(), "ORDER BY COALESCE(NULLIF(TRIM(requested_model), ''), model) DESC, id DESC LIMIT $5")
		require.NoError(t, mock.ExpectationsWereMet())
	})
}

func TestListWithFiltersCursorMode_EmptyTableAndGateBypass(t *testing.T) {
	ctx := context.Background()
	repo, mock, cache := newCachedUsageRepo(t)
	cache.gate = newUsageStatsGate(1, 30*time.Millisecond)
	holdUsageStatsSlot(t, cache, 999)
	start, end := usagePageWindow()

	// Even when the user stats concurrency gate is saturated, cursor mode does not run the cached COUNT(*).
	mock.ExpectQuery("SELECT COALESCE\\(MAX\\(id\\), 0\\) FROM usage_logs").
		WillReturnRows(sqlmock.NewRows([]string{"coalesce"}).AddRow(int64(0)))

	filters := userPageFilters(7, start, end)
	filters.CursorMode = true
	logs, res, err := repo.ListWithFilters(ctx, pagination.PaginationParams{Page: 1, PageSize: 100, SortBy: "created_at", SortOrder: "desc"}, filters)
	require.NoError(t, err)
	require.Empty(t, logs)
	require.False(t, res.HasMore)
	require.Empty(t, res.NextCursor)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestListWithFiltersCursorMode_RejectsMismatchedCursorDefensively(t *testing.T) {
	ctx := context.Background()
	db, mock, _ := newCapturingSQLMock(t)
	repo := newUsageLogRepositoryWithSQL(nil, db)
	now := time.Now().UTC()

	_, _, err := repo.listUsageLogsWithCursor(ctx, []string{"user_id = $1"}, []any{int64(7)}, pagination.PaginationParams{
		Page: 1, PageSize: 10, SortBy: "model", SortOrder: "asc",
	}, &usagestats.UsageLogCursor{
		SortBy:    "created_at",
		SortOrder: "desc",
		ID:        5,
		CreatedAt: &now,
		MaxID:     10,
	}, true)
	require.ErrorIs(t, err, usagestats.ErrInvalidUsageLogCursor)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestUsageLogEffectiveModelForCursor(t *testing.T) {
	require.Equal(t, "gpt-5.4", usageLogEffectiveModelForCursor(service.UsageLog{Model: "upstream", RequestedModel: " gpt-5.4 "}))
	require.Equal(t, "gpt-5.4", usageLogEffectiveModelForCursor(service.UsageLog{Model: "gpt-5.4", RequestedModel: "gpt-5.4"}))
	require.Equal(t, " legacy ", usageLogEffectiveModelForCursor(service.UsageLog{Model: " legacy ", RequestedModel: " legacy "}))
	require.Equal(t, "gpt-5.4", usageLogEffectiveModelForCursor(service.UsageLog{Model: "gpt-5.4", RequestedModel: ""}))
}
