package repository

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"fmt"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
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
			"image_input_tokens", "billing_type", "request_type", "image_count", "video_count", "diag_flags":
			vals[i] = int64(0)
		case "image_output_cost", "image_input_cost", "input_cost", "output_cost",
			"cache_creation_cost", "cache_read_cost", "total_cost", "actual_cost", "subsite_bonus_deducted":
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

	t.Run("model desc selects exact SQL effective model and uses bounded range seek", func(t *testing.T) {
		db, mock, captured := newCapturingSQLMock(t)
		repo := newUsageLogRepositoryWithSQL(nil, db)

		mock.ExpectQuery("SELECT COALESCE\\(MAX\\(id\\), 0\\) FROM usage_logs").
			WillReturnRows(sqlmock.NewRows([]string{"coalesce"}).AddRow(int64(80)))
		cols := append(usageLogSelectColumnNames(), "effective_model")
		rows := sqlmock.NewRows(cols).
			AddRow(append(usageLogMockRowValues(50, 7, "upstream-model", "  claude-opus-4  ", start), "claude-opus-4")...).
			AddRow(append(usageLogMockRowValues(40, 7, "upstream-model", "", end), "upstream-model")...)
		mock.ExpectQuery("SELECT").WithArgs(int64(7), int64(80), 2).WillReturnRows(rows)

		logs, res, err := repo.listUsageLogsWithCursor(ctx, []string{"user_id = $1"}, []any{int64(7)}, pagination.PaginationParams{
			Page: 1, PageSize: 1, SortBy: "model", SortOrder: "desc",
		}, nil, true)
		require.NoError(t, err)
		require.Len(t, logs, 1)
		require.True(t, res.HasMore)
		require.Contains(t, captured.last(), ", COALESCE(NULLIF(TRIM(requested_model), ''), model) FROM usage_logs")

		cursor, err := usagestats.ParseUsageLogCursor(res.NextCursor, "model", "desc")
		require.NoError(t, err)
		require.NotNil(t, cursor.Model)
		require.Equal(t, "claude-opus-4", *cursor.Model)
		require.Equal(t, int64(50), cursor.ID)
		require.Equal(t, int64(80), cursor.MaxID)

		mock.ExpectQuery("SELECT").WithArgs(int64(7), int64(80), "claude-opus-4", int64(50), 2).
			WillReturnRows(sqlmock.NewRows(cols))
		_, res2, err := repo.listUsageLogsWithCursor(ctx, []string{"user_id = $1"}, []any{int64(7)}, pagination.PaginationParams{
			Page: 1, PageSize: 1, SortBy: "model", SortOrder: "desc",
		}, cursor, true)
		require.NoError(t, err)
		require.False(t, res2.HasMore)
		require.Contains(t, captured.last(), "COALESCE(NULLIF(TRIM(requested_model), ''), model) <= $3 AND (COALESCE(NULLIF(TRIM(requested_model), ''), model) < $3 OR id < $4)")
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

var (
	cursorSQLiteSeq      atomic.Int64
	pgPlaceholderPattern = regexp.MustCompile(`\$(\d+)`)
)

// pgToSQLiteExecutor adapts PostgreSQL $N positional placeholders and UTC timestamps
// so listUsageLogsWithCursor's actual SQL queries run against an in-memory SQLite table.
type pgToSQLiteExecutor struct {
	db *sql.DB
}

func (e *pgToSQLiteExecutor) rewrite(query string, args []any) (string, []any) {
	rewritten := pgPlaceholderPattern.ReplaceAllString(query, "?$1")
	out := make([]any, len(args))
	for i, arg := range args {
		if ts, ok := arg.(time.Time); ok {
			out[i] = ts.UTC().Format("2006-01-02T15:04:05.000000Z")
		} else {
			out[i] = arg
		}
	}
	return rewritten, out
}

func (e *pgToSQLiteExecutor) ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error) {
	q, a := e.rewrite(query, args)
	return e.db.ExecContext(ctx, q, a...) //nolint:gosec // test-only SQLite placeholder adapter ($N -> ?N)
}

func (e *pgToSQLiteExecutor) QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error) {
	q, a := e.rewrite(query, args)
	return e.db.QueryContext(ctx, q, a...) //nolint:gosec // test-only SQLite placeholder adapter ($N -> ?N)
}

func newCursorSQLiteUsageDB(t *testing.T) (*sql.DB, *usageLogRepository) {
	t.Helper()
	dsn := fmt.Sprintf("file:usage_cursor_sql_%d?mode=memory&cache=shared", cursorSQLiteSeq.Add(1))
	db, err := sql.Open("sqlite", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })

	cols := usageLogSelectColumnNames()
	defs := make([]string, len(cols))
	for i, col := range cols {
		switch col {
		case "id":
			defs[i] = "id INTEGER PRIMARY KEY"
		case "user_id", "api_key_id", "account_id", "input_tokens", "output_tokens",
			"cache_creation_tokens", "cache_read_tokens", "cache_creation_5m_tokens", "cache_creation_1h_tokens",
			"image_output_tokens", "image_input_tokens", "billing_type", "request_type", "image_count", "video_count":
			defs[i] = col + " INTEGER NOT NULL DEFAULT 0"
		case "image_output_cost", "image_input_cost", "input_cost", "output_cost",
			"cache_creation_cost", "cache_read_cost", "total_cost", "actual_cost", "subsite_bonus_deducted":
			defs[i] = col + " REAL NOT NULL DEFAULT 0"
		case "rate_multiplier":
			defs[i] = col + " REAL NOT NULL DEFAULT 1"
		case "stream", "openai_ws_mode", "cache_ttl_overridden", "long_context_billing_applied", "native_compaction_v2":
			defs[i] = col + " BOOLEAN NOT NULL DEFAULT 0"
		case "model":
			defs[i] = col + " TEXT NOT NULL DEFAULT ''"
		case "created_at":
			defs[i] = col + " DATETIME NOT NULL"
		default:
			defs[i] = col + " TEXT"
		}
	}
	_, err = db.Exec("CREATE TABLE usage_logs (" + strings.Join(defs, ", ") + ")")
	require.NoError(t, err)

	repo := &usageLogRepository{sql: &pgToSQLiteExecutor{db: db}}
	return db, repo
}

func insertCursorSQLiteRow(t *testing.T, db *sql.DB, id, userID int64, teamID *int64, model string, requestedModel *string, createdAt time.Time) {
	t.Helper()
	var tid any
	if teamID != nil {
		tid = *teamID
	}
	var reqModel any
	if requestedModel != nil {
		reqModel = *requestedModel
	}
	_, err := db.Exec(
		"INSERT INTO usage_logs (id, user_id, api_key_id, account_id, team_id, model, requested_model, created_at) VALUES (?, ?, 10, 20, ?, ?, ?, ?)",
		id, userID, tid, model, reqModel, createdAt.UTC().Format("2006-01-02T15:04:05.000000Z"),
	)
	require.NoError(t, err)
}

func TestListUsageLogsWithCursor_RealSQLExecution(t *testing.T) {
	ctx := context.Background()
	strPtr := func(s string) *string { return &s }
	int64Ptr := func(v int64) *int64 { return &v }
	base := time.Date(2026, 12, 1, 11, 0, 0, 123456000, time.UTC)

	t.Run("created_at ties and live inserts across desc and asc", func(t *testing.T) {
		for _, order := range []string{"desc", "asc"} {
			t.Run(order, func(t *testing.T) {
				db, repo := newCursorSQLiteUsageDB(t)
				// Multiple rows share the exact same microsecond timestamp to exercise tie-breaking by id.
				insertCursorSQLiteRow(t, db, 1, 42, nil, "m1", strPtr("m1"), base)
				insertCursorSQLiteRow(t, db, 2, 42, nil, "m2", strPtr("m2"), base.Add(time.Second))
				insertCursorSQLiteRow(t, db, 3, 42, nil, "m3", strPtr("m3"), base.Add(time.Second))
				insertCursorSQLiteRow(t, db, 4, 42, nil, "m4", strPtr("m4"), base.Add(time.Second))
				insertCursorSQLiteRow(t, db, 5, 42, nil, "m5", strPtr("m5"), base.Add(2*time.Second))
				// Team row & another user's row must be excluded from personal scope.
				insertCursorSQLiteRow(t, db, 6, 42, int64Ptr(9), "m6", strPtr("m6"), base.Add(2*time.Second))
				insertCursorSQLiteRow(t, db, 7, 99, nil, "m7", strPtr("m7"), base.Add(2*time.Second))

				var gotIDs []int64
				var cursor *usagestats.UsageLogCursor
				for page := 1; page <= 10; page++ {
					logs, res, err := repo.listUsageLogsWithCursor(
						ctx,
						[]string{"user_id = $1", "team_id IS NULL"},
						[]any{int64(42)},
						pagination.PaginationParams{Page: 1, PageSize: 2, SortBy: "created_at", SortOrder: order},
						cursor,
						true,
					)
					require.NoError(t, err)
					for _, row := range logs {
						gotIDs = append(gotIDs, row.ID)
					}
					// Simulate continuous live inserts with id > maxID after page 1.
					if page == 1 {
						insertCursorSQLiteRow(t, db, 100, 42, nil, "live", strPtr("live"), base.Add(3*time.Second))
						insertCursorSQLiteRow(t, db, 101, 42, nil, "live-tie", strPtr("live-tie"), base.Add(time.Second))
					}
					if !res.HasMore {
						require.Empty(t, res.NextCursor)
						break
					}
					cursor, err = usagestats.ParseUsageLogCursor(res.NextCursor, "created_at", order)
					require.NoError(t, err)
				}

				if order == "desc" {
					require.Equal(t, []int64{5, 4, 3, 2, 1}, gotIDs)
				} else {
					require.Equal(t, []int64{1, 2, 3, 4, 5}, gotIDs)
				}
			})
		}
	})

	t.Run("model sort handles identical-whitespace requested_model, tabs, NULL fallback, and 100-rune UTF-8", func(t *testing.T) {
		longCJK := strings.Repeat("模", 100)
		for _, order := range []string{"desc", "asc"} {
			t.Run(order, func(t *testing.T) {
				db, repo := newCursorSQLiteUsageDB(t)
				// Regression cases that broke Go-side effective model recomputation:
				// - id=10: requested_model == model with leading/trailing ASCII spaces (SQL TRIM strips to "gpt-5")
				// - id=11: requested_model == "\t" (SQL TRIM only strips ASCII space, keeps "\t")
				// - id=12: requested_model IS NULL, model == "  legacy  " (keeps "  legacy  ")
				// - id=13: requested_model == "   " (spaces only -> NULLIF -> fallback to model "gpt-5")
				// - id=14: requested_model == " claude-4 " != model "upstream" (SQL TRIM strips to "claude-4")
				// - id=15: 100-rune multi-byte UTF-8 model name (300 bytes)
				insertCursorSQLiteRow(t, db, 10, 42, nil, "  gpt-5  ", strPtr("  gpt-5  "), base)
				insertCursorSQLiteRow(t, db, 11, 42, nil, "gpt-5", strPtr("\t"), base.Add(time.Second))
				insertCursorSQLiteRow(t, db, 12, 42, nil, "  legacy  ", nil, base.Add(2*time.Second))
				insertCursorSQLiteRow(t, db, 13, 42, nil, "gpt-5", strPtr("   "), base.Add(3*time.Second))
				insertCursorSQLiteRow(t, db, 14, 42, nil, "upstream", strPtr(" claude-4 "), base.Add(4*time.Second))
				insertCursorSQLiteRow(t, db, 15, 42, nil, longCJK, strPtr(longCJK), base.Add(5*time.Second))

				var gotIDs []int64
				seen := make(map[int64]bool)
				var cursor *usagestats.UsageLogCursor
				// PageSize=1 forces cursor seek on every single tricky boundary row!
				for step := 0; step < 20; step++ {
					logs, res, err := repo.listUsageLogsWithCursor(
						ctx,
						[]string{"user_id = $1", "team_id IS NULL"},
						[]any{int64(42)},
						pagination.PaginationParams{Page: 1, PageSize: 1, SortBy: "model", SortOrder: order},
						cursor,
						true,
					)
					require.NoError(t, err)
					for _, row := range logs {
						require.False(t, seen[row.ID], "duplicate row id=%d under model %s", row.ID, order)
						seen[row.ID] = true
						gotIDs = append(gotIDs, row.ID)
					}
					if step == 0 {
						// Live insert with smaller/larger model name must not leak into snapshot.
						insertCursorSQLiteRow(t, db, 200, 42, nil, "\x01live", strPtr("\x01live"), base.Add(6*time.Second))
					}
					if !res.HasMore {
						require.Empty(t, res.NextCursor)
						break
					}
					cursor, err = usagestats.ParseUsageLogCursor(res.NextCursor, "model", order)
					require.NoError(t, err)
				}

				// Binary UTF-8 order of SQL effective models:
				// "\t" (11) < "  legacy  " (12) < "claude-4" (14) < "gpt-5" (10, 13) < "模*100" (15)
				if order == "asc" {
					require.Equal(t, []int64{11, 12, 14, 10, 13, 15}, gotIDs)
				} else {
					require.Equal(t, []int64{15, 13, 10, 14, 12, 11}, gotIDs)
				}
			})
		}
	})

	t.Run("trailing row deletion mid-export and team scope isolation", func(t *testing.T) {
		db, repo := newCursorSQLiteUsageDB(t)
		teamID := int64Ptr(5)
		insertCursorSQLiteRow(t, db, 1, 10, teamID, "gpt-5", strPtr("gpt-5"), base)
		insertCursorSQLiteRow(t, db, 2, 20, teamID, "gpt-5", strPtr("gpt-5"), base.Add(time.Second))
		insertCursorSQLiteRow(t, db, 3, 10, teamID, "gpt-5", strPtr("gpt-5"), base.Add(2*time.Second))
		insertCursorSQLiteRow(t, db, 4, 10, nil, "gpt-5", strPtr("gpt-5"), base.Add(3*time.Second))

		// Team owner (UserID == 0, team_id = 5) sees all team members' rows.
		logs1, res1, err := repo.listUsageLogsWithCursor(
			ctx,
			[]string{"team_id = $1"},
			[]any{int64(5)},
			pagination.PaginationParams{Page: 1, PageSize: 2, SortBy: "created_at", SortOrder: "desc"},
			nil,
			true,
		)
		require.NoError(t, err)
		require.Len(t, logs1, 2)
		require.Equal(t, []int64{3, 2}, []int64{logs1[0].ID, logs1[1].ID})
		require.True(t, res1.HasMore)

		// Delete trailing row id=1 before page 2 (simulates retention cleanup).
		_, err = db.Exec("DELETE FROM usage_logs WHERE id = 1")
		require.NoError(t, err)

		cursor, err := usagestats.ParseUsageLogCursor(res1.NextCursor, "created_at", "desc")
		require.NoError(t, err)
		logs2, res2, err := repo.listUsageLogsWithCursor(
			ctx,
			[]string{"team_id = $1"},
			[]any{int64(5)},
			pagination.PaginationParams{Page: 1, PageSize: 2, SortBy: "created_at", SortOrder: "desc"},
			cursor,
			true,
		)
		require.NoError(t, err)
		require.Empty(t, logs2)
		require.False(t, res2.HasMore)
		require.Empty(t, res2.NextCursor)
	})
}
