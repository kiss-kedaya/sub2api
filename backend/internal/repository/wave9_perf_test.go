//go:build unit

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestWave9TicketList_AdminOmitsUsersJoinWithoutSearchAndRunsParallel(t *testing.T) {
	t.Parallel()

	db, mock := newSQLMock(t)
	mock.MatchExpectationsInOrder(false)
	repo := &ticketRepository{db: db}
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

	// Without text search, admin COUNT(*) must NOT join users.
	mock.ExpectQuery(`^SELECT COUNT\(\*\) FROM support_tickets t WHERE TRUE AND t\.status = \$1$`).
		WithArgs("open").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(1)))
	mock.ExpectQuery(`(?s)FROM support_tickets t LEFT JOIN users u.*WHERE TRUE AND t\.status = \$1 ORDER BY t\.updated_at DESC, t\.id DESC LIMIT \$2 OFFSET \$3`).
		WithArgs("open", 20, 0).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "user_id", "subsite_id", "subject", "contact", "category", "priority", "status",
			"assignee_id", "assignee_name", "user_name", "user_email",
			"created_at", "updated_at", "last_message_at", "last_message_preview", "unread", "last_message_id",
		}).AddRow(int64(10), int64(7), nil, "help", "", "api", "normal", "open", nil, "", "alice", "a@example.com", now, now, now, "hi", 1, int64(100)))

	items, total, err := repo.listWithMode(context.Background(), service.TicketActor{Admin: true, UserID: 1}, service.TicketFilter{
		PaginationParams: pagination.PaginationParams{Page: 1, PageSize: 20},
		Status:           "open",
	}, true)
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, items, 1)
	require.Equal(t, int64(10), items[0].ID)
	require.NoError(t, mock.ExpectationsWereMet())

	// With non-ID text search, admin COUNT(*) MUST join users.
	mock.ExpectQuery(`^SELECT COUNT\(\*\) FROM support_tickets t LEFT JOIN users u ON u\.id = t\.user_id WHERE TRUE AND \(t\.subject ILIKE \$1 OR u\.username ILIKE \$1 OR u\.email ILIKE \$1\)$`).
		WithArgs("%alice%").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(int64(0)))
	mock.ExpectQuery(`(?s)FROM support_tickets t LEFT JOIN users u.*ORDER BY t\.updated_at DESC, t\.id DESC LIMIT \$2 OFFSET \$3`).
		WithArgs("%alice%", 20, 0).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "user_id", "subsite_id", "subject", "contact", "category", "priority", "status",
			"assignee_id", "assignee_name", "user_name", "user_email",
			"created_at", "updated_at", "last_message_at", "last_message_preview", "unread", "last_message_id",
		}))

	items, total, err = repo.listWithMode(context.Background(), service.TicketActor{Admin: true, UserID: 1}, service.TicketFilter{
		PaginationParams: pagination.PaginationParams{Page: 1, PageSize: 20},
		Search:           "alice",
	}, true)
	require.NoError(t, err)
	require.Equal(t, int64(0), total)
	require.Empty(t, items)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestWave9TicketDetail_ParallelAdminEnrichmentAndRequesterStats(t *testing.T) {
	t.Parallel()

	db, mock := newSQLMock(t)
	mock.MatchExpectationsInOrder(false)
	repo := &ticketRepository{db: db}
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

	mock.ExpectQuery(`(?s)FROM support_tickets t LEFT JOIN users u.*WHERE t\.id = \$1 AND TRUE`).
		WithArgs(int64(10)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "user_id", "subsite_id", "subject", "contact", "category", "priority", "status",
			"assignee_id", "assignee_name", "user_name", "user_email",
			"created_at", "updated_at", "last_message_at", "last_message_preview", "unread", "last_message_id",
		}).AddRow(int64(10), int64(7), nil, "help", "", "api", "normal", "open", nil, "", "alice", "a@example.com", now, now, now, "hi", 1, int64(100)))

	mock.ExpectQuery(`(?s)FROM support_ticket_messages m LEFT JOIN users u`).
		WithArgs(int64(10), int64(100), int64(0)).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "ticket_id", "author_id", "author_role", "author_name", "content", "kind", "event_type", "event_data", "created_at",
		}).AddRow(int64(100), int64(10), int64(7), "user", "alice", "hello", "reply", "", []byte(`{"has_attachments":true}`), now))

	mock.ExpectQuery(`(?s)FROM support_ticket_attachments`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "ticket_id", "message_id", "file_name", "content_type", "size_bytes", "width", "height", "created_at"}).
			AddRow(int64(501), int64(10), int64(100), "shot.png", "image/png", int64(1024), 800, 600, now))
	mock.ExpectExec(`INSERT INTO support_ticket_views`).
		WithArgs(int64(10), int64(1), true, int64(100)).
		WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery(`(?s)SELECT id, COALESCE\(username, ''\), email, balance, status, created_at\s+FROM users WHERE id = \$1`).
		WithArgs(int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"id", "username", "email", "balance", "status", "created_at"}).
			AddRow(int64(7), "alice", "a@example.com", 88.5, "active", now))
	mock.ExpectQuery(`(?s)FROM generate_series`).
		WithArgs(int64(7), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"tokens", "cost"}).AddRow(int64(5000), 1.25))
	mock.ExpectQuery(`(?s)FROM payment_orders`).
		WithArgs(int64(7), sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"recharged"}).AddRow(200.0))

	detail, err := repo.detailWithMode(context.Background(), service.TicketActor{Admin: true, UserID: 1}, 10, 0, true)
	require.NoError(t, err)
	require.NotNil(t, detail.Requester)
	require.Len(t, detail.Messages, 1)
	require.Len(t, detail.Messages[0].Attachments, 1)
	require.Equal(t, int64(501), detail.Messages[0].Attachments[0].ID)
	require.Equal(t, int64(7), detail.Requester.ID)
	require.True(t, detail.Requester.UsageStatsAvailable)
	require.Equal(t, int64(5000), detail.Requester.TodayTokens)
	require.InDelta(t, 1.25, detail.Requester.TodayCost, 1e-9)
	require.True(t, detail.Requester.RechargeStatsAvailable)
	require.InDelta(t, 200.0, detail.Requester.Recharged14d, 1e-9)
	require.NoError(t, mock.ExpectationsWereMet())
}

func TestWave9OpsListSystemLogs_ParallelCountAndSelect(t *testing.T) {
	t.Parallel()

	db, mock := newSQLMock(t)
	mock.MatchExpectationsInOrder(false)
	repo := &opsRepository{db: db}
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)

	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM \(SELECT 1 FROM ops_system_logs l\s+WHERE 1=1\s+LIMIT \$1\) _c`).
		WithArgs(10001).
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery(`(?s)FROM ops_system_logs l.*ORDER BY l\.created_at DESC, l\.id DESC\s+LIMIT \$1 OFFSET \$2`).
		WithArgs(50, 0).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "created_at", "host", "level", "component", "message", "request_id", "client_request_id",
			"user_id", "api_key_id", "account_id", "platform", "model", "extra",
		}).AddRow(int64(1), now, "node-1", "info", "gateway", "ok", "req-1", "", nil, nil, nil, "openai", "gpt-5", `{"k":"v"}`))

	res, err := repo.listSystemLogsWithMode(context.Background(), &service.OpsSystemLogFilter{Page: 1, PageSize: 50}, true)
	require.NoError(t, err)
	require.Equal(t, 1, res.Total)
	require.Len(t, res.Logs, 1)
	require.Equal(t, "v", res.Logs[0].Extra["k"])
	require.NoError(t, mock.ExpectationsWereMet())
}
