package repository

import (
	"context"
	"database/sql"
	"errors"
	"regexp"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

var ticketSQLTime = time.Date(2026, 9, 24, 15, 59, 59, 0, time.UTC)
var ticketSQLActor = service.TicketActor{UserID: 7}

const ticketSQLUUID = "6b7a9b04-1952-491c-ae6d-a2da990d8a8b"

func ticketSQLMock(t *testing.T) (*ticketRepository, sqlmock.Sqlmock) {
	t.Helper()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() {
		mock.ExpectClose()
		require.NoError(t, db.Close())
		require.NoError(t, mock.ExpectationsWereMet())
	})
	mock.MatchExpectationsInOrder(true)
	return &ticketRepository{db: db}, mock
}

func ticketSQLRows(status string, last int64) *sqlmock.Rows {
	return ticketSQLRowsWithSubsite(status, last, nil)
}

func ticketSQLRowsWithSubsite(status string, last int64, subsiteID *int64) *sqlmock.Rows {
	var sid any
	if subsiteID != nil {
		sid = *subsiteID
	}
	return sqlmock.NewRows([]string{"id", "user_id", "subsite_id", "subject", "contact", "category", "priority", "status", "assignee_id", "assignee_name", "user_name", "user_email", "created_at", "updated_at", "last_message_at", "last_message_preview", "unread_count", "last_message_id"}).
		AddRow(10, 7, sid, "help", "contact", "api", "normal", status, nil, "", "", "", ticketSQLTime, ticketSQLTime, ticketSQLTime, "reply", 2, last)
}

func ticketMessageRows(ids ...int64) *sqlmock.Rows {
	rows := sqlmock.NewRows([]string{"id", "ticket_id", "author_id", "author_role", "author_name", "content", "kind", "event_type", "event_data", "created_at"})
	for _, id := range ids {
		rows.AddRow(id, 10, 9, "admin", "support", "reply", "reply", "", []byte("{}"), ticketSQLTime)
	}
	return rows
}

func ticketExpectOwner(mock sqlmock.Sqlmock) {
	mock.ExpectBegin()
	mock.ExpectExec("INSERT INTO support_ticket_user_locks").WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
	mock.ExpectQuery("SELECT user_id FROM support_ticket_user_locks WHERE user_id = \\$1 FOR UPDATE").WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(7))
}

func ticketExpectLookup(mock sqlmock.Sqlmock, rows *sqlmock.Rows, lock bool, admin bool) {
	pattern := `SELECT t.id, t.user_id, (?:u\.subsite_id|NULL::bigint), t.subject, t.contact,.*FROM support_tickets t.*WHERE t.id = \$1 AND `
	if admin {
		pattern += "TRUE"
	} else {
		pattern += `t.user_id = \$2`
	}
	if lock {
		pattern += " FOR UPDATE OF t"
	}
	expect := mock.ExpectQuery(pattern)
	if admin {
		expect.WithArgs(int64(10))
	} else {
		expect.WithArgs(int64(10), int64(7))
	}
	expect.WillReturnRows(rows)
}

func ticketExpectRequesterStats(mock sqlmock.Sqlmock, userID, tokens int64, cost, recharged float64) {
	mock.ExpectQuery(`FROM usage_dashboard_hourly_users`).
		WithArgs(userID, sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"tokens", "cost"}).AddRow(tokens, cost))
	mock.ExpectQuery(`FROM payment_orders`).
		WithArgs(userID, sqlmock.AnyArg(), sqlmock.AnyArg()).
		WillReturnRows(sqlmock.NewRows([]string{"amount"}).AddRow(recharged))
}

func TestTicketRepositoryOwnerIsolation(t *testing.T) {
	for _, action := range []string{"detail", "reply", "update", "read"} {
		t.Run(action, func(t *testing.T) {
			r, mock := ticketSQLMock(t)
			if action != "detail" {
				mock.ExpectBegin()
			}
			pattern := `SELECT t.id,.*WHERE t.id = \$1 AND t.user_id = \$2`
			if action == "read" {
				pattern = `SELECT t.id FROM support_tickets t WHERE t.id = \$1 AND t.user_id = \$2 FOR UPDATE`
			}
			mock.ExpectQuery(pattern).WithArgs(int64(10), int64(7)).WillReturnError(sql.ErrNoRows)
			if action != "detail" {
				mock.ExpectRollback()
			}
			var err error
			switch action {
			case "detail":
				_, err = r.Detail(context.Background(), ticketSQLActor, 10, 0)
			case "read":
				err = r.MarkRead(context.Background(), ticketSQLActor, 10, 100)
			default:
				err = r.Mutate(context.Background(), ticketSQLActor, 10, ticketSQLUUID, "hash", func(*service.Ticket) (*service.TicketChange, error) {
					t.Fatal("unauthorized callback")
					return nil, nil
				})
			}
			require.ErrorIs(t, err, service.ErrTicketNotFound)
		})
	}
}

func TestTicketRepositoryMessagePaginationAndDeliveryWatermark(t *testing.T) {
	for _, before := range []int64{0, 71} {
		t.Run(string(rune('a'+before)), func(t *testing.T) {
			r, mock := ticketSQLMock(t)
			ticketExpectLookup(mock, ticketSQLRows("open", 120), false, false)
			if before != 0 {
				mock.ExpectQuery("SELECT EXISTS .*support_ticket_messages").WithArgs(int64(10), before, int64(120)).WillReturnRows(sqlmock.NewRows([]string{"valid"}).AddRow(true))
			}
			latest := int64(120)
			if before > 0 {
				latest = before - 1
			}
			ids := make([]int64, 51)
			for i := range ids {
				ids[i] = latest - int64(i)
			}
			mock.ExpectQuery(`WHERE m.ticket_id = \$1 AND m.id <= \$2 AND .*ORDER BY m.id DESC LIMIT 51`).
				WithArgs(int64(10), int64(120), before).WillReturnRows(ticketMessageRows(ids...)).RowsWillBeClosed()
			mock.ExpectExec("INSERT INTO support_ticket_views .*GREATEST").WithArgs(int64(10), int64(7), false, latest).WillReturnResult(sqlmock.NewResult(0, 1))
			detail, err := r.Detail(context.Background(), ticketSQLActor, 10, before)
			require.NoError(t, err)
			require.Len(t, detail.Messages, 50)
			require.True(t, detail.HasMore)
			require.Equal(t, latest-49, detail.Messages[0].ID)
			require.Equal(t, latest, detail.Messages[49].ID)
			require.Nil(t, detail.Requester)
			require.Equal(t, int64(120), detail.Ticket.LastMessageID)
		})
	}
}

func TestTicketRepositoryRejectsForeignPageCursor(t *testing.T) {
	r, mock := ticketSQLMock(t)
	ticketExpectLookup(mock, ticketSQLRows("open", 120), false, false)
	mock.ExpectQuery("SELECT EXISTS .*support_ticket_messages").WithArgs(int64(10), int64(300), int64(120)).WillReturnRows(sqlmock.NewRows([]string{"valid"}).AddRow(false))
	_, err := r.Detail(context.Background(), ticketSQLActor, 10, 300)
	require.Error(t, err)
}

func TestTicketRepositoryReadOnlyAcknowledgesDeliveredID(t *testing.T) {
	for _, admin := range []bool{false, true} {
		for _, seen := range []bool{false, true} {
			t.Run(service.TicketActor{Admin: admin}.Role()+"/"+map[bool]string{true: "delivered", false: "future or foreign"}[seen], func(t *testing.T) {
				r, mock := ticketSQLMock(t)
				actor := ticketSQLActor
				actor.Admin = admin
				mock.ExpectBegin()
				query := `SELECT t.id FROM support_tickets t WHERE t.id = \$1 AND `
				if admin {
					mock.ExpectQuery(query + "TRUE FOR UPDATE").WithArgs(int64(10)).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(10))
				} else {
					mock.ExpectQuery(query+`t.user_id = \$2 FOR UPDATE`).WithArgs(int64(10), int64(7)).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(10))
				}
				mock.ExpectQuery(`SELECT EXISTS .*m.id = \$4.*v.last_seen_id >= \$4`).WithArgs(int64(10), int64(7), admin, int64(100)).WillReturnRows(sqlmock.NewRows([]string{"seen"}).AddRow(seen))
				if seen {
					column := "user_read_id"
					if admin {
						column = "admin_read_id"
					}
					mock.ExpectExec(regexp.QuoteMeta("UPDATE support_tickets SET "+column+" = GREATEST("+column+", $2) WHERE id = $1")).WithArgs(int64(10), int64(100)).WillReturnResult(sqlmock.NewResult(0, 1))
					mock.ExpectCommit()
				} else {
					mock.ExpectRollback()
				}
				err := r.MarkRead(context.Background(), actor, 10, 100)
				if seen {
					require.NoError(t, err)
				} else {
					require.ErrorIs(t, err, service.ErrTicketReadCursor)
				}
			})
		}
	}
}

func TestTicketRepositoryCreateIdempotencyPrecedesDayAndRateLimits(t *testing.T) {
	for _, hash := range []string{"original", "different"} {
		t.Run(hash, func(t *testing.T) {
			r, mock := ticketSQLMock(t)
			ticketExpectOwner(mock)
			// The original ticket may have been created yesterday and closed. No day
			// filter or quota operation is allowed before returning the original ID.
			mock.ExpectQuery(regexp.QuoteMeta("SELECT id, request_hash FROM support_tickets WHERE user_id = $1 AND client_id = $2")).WithArgs(int64(7), ticketSQLUUID).WillReturnRows(sqlmock.NewRows([]string{"id", "request_hash"}).AddRow(10, "original"))
			if hash == "original" {
				mock.ExpectCommit()
			} else {
				mock.ExpectRollback()
			}
			id, err := r.Create(context.Background(), ticketSQLActor, service.CreateTicketInput{ClientID: ticketSQLUUID}, hash)
			if hash == "original" {
				require.NoError(t, err)
				require.Equal(t, int64(10), id)
			} else {
				require.ErrorIs(t, err, service.ErrTicketClientConflict)
			}
		})
	}
}

func ticketExpectNewCreate(mock sqlmock.Sqlmock, todayCount int) {
	ticketExpectOwner(mock)
	mock.ExpectQuery("SELECT id, request_hash FROM support_tickets").WithArgs(int64(7), ticketSQLUUID).WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM support_tickets WHERE user_id = \$1 AND creation_day = \(clock_timestamp\(\) AT TIME ZONE 'Asia/Shanghai'\)::date`).WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(todayCount))
}

func TestTicketRepositoryDailyLimitIncludesClosedTickets(t *testing.T) {
	r, mock := ticketSQLMock(t)
	ticketExpectNewCreate(mock, 1)
	mock.ExpectRollback()
	_, err := r.Create(context.Background(), ticketSQLActor, service.CreateTicketInput{ClientID: ticketSQLUUID}, "hash")
	require.ErrorIs(t, err, service.ErrTicketDailyLimit)
}

func TestTicketRepositoryConfigurableDailyLimit(t *testing.T) {
	t.Run("daily_limit=3 allows 3rd and rejects 4th", func(t *testing.T) {
		limit := 3
		// 2 existing today -> allowed (3rd ticket)
		r, mock := ticketSQLMock(t)
		ticketExpectNewCreate(mock, 2)
		mock.ExpectQuery("INSERT INTO support_ticket_rate_limits.*RETURNING count").WithArgs(int64(7), "create", 3).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		mock.ExpectQuery(`INSERT INTO support_tickets \(user_id, subsite_id, subject, contact, category, priority, client_id, request_hash\)`).WithArgs(int64(7), "help", "contact", "api", "normal", ticketSQLUUID, "hash").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(11))
		mock.ExpectQuery("INSERT INTO support_ticket_messages").WithArgs(int64(11), int64(7), "user", "body", "reply", "", "{}", "", "").WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(21, ticketSQLTime))
		mock.ExpectExec("INSERT INTO settings").WithArgs("ticket_reply_email:21", `{"ticket_id":11,"message_id":21,"attempts":0}`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec("UPDATE support_tickets SET status").WithArgs(int64(11), "open", "normal", nil, int64(21), "body", ticketSQLTime).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		id, err := r.Create(context.Background(), ticketSQLActor, service.CreateTicketInput{
			Subject: "help", Contact: "contact", Content: "body", Category: "api", Priority: "normal", ClientID: ticketSQLUUID, DailyLimit: &limit,
		}, "hash")
		require.NoError(t, err)
		require.Equal(t, int64(11), id)

		// 3 existing today -> rejected (4th ticket)
		r2, mock2 := ticketSQLMock(t)
		ticketExpectNewCreate(mock2, 3)
		mock2.ExpectRollback()
		_, err = r2.Create(context.Background(), ticketSQLActor, service.CreateTicketInput{
			Subject: "help", Contact: "contact", Content: "body", Category: "api", Priority: "normal", ClientID: ticketSQLUUID, DailyLimit: &limit,
		}, "hash")
		require.ErrorIs(t, err, service.ErrTicketDailyLimit)
	})

	t.Run("daily_limit=0 skips daily count query while preserving per-minute rate limit", func(t *testing.T) {
		limit := 0
		r, mock := ticketSQLMock(t)
		ticketExpectOwner(mock)
		mock.ExpectQuery("SELECT id, request_hash FROM support_tickets").WithArgs(int64(7), ticketSQLUUID).WillReturnError(sql.ErrNoRows)
		// No SELECT COUNT(*) query expected when daily_limit == 0; per-minute rate limit still runs
		mock.ExpectQuery("INSERT INTO support_ticket_rate_limits.*RETURNING count").WithArgs(int64(7), "create", 3).WillReturnError(sql.ErrNoRows)
		mock.ExpectRollback()

		_, err := r.Create(context.Background(), ticketSQLActor, service.CreateTicketInput{
			Subject: "help", Contact: "contact", Content: "body", Category: "api", Priority: "normal", ClientID: ticketSQLUUID, DailyLimit: &limit,
		}, "hash")
		require.ErrorIs(t, err, service.ErrTicketRateLimit)
	})
}

func TestTicketRepositoryCreateAtomicAndUniqueConstraint(t *testing.T) {
	for _, failure := range []string{"", "unique", "message", "rate"} {
		t.Run(failure, func(t *testing.T) {
			r, mock := ticketSQLMock(t)
			ticketExpectNewCreate(mock, 0)
			rate := mock.ExpectQuery("INSERT INTO support_ticket_rate_limits.*RETURNING count").WithArgs(int64(7), "create", 3)
			if failure == "rate" {
				rate.WillReturnError(sql.ErrNoRows)
			} else {
				rate.WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
			}
			if failure != "rate" {
				insert := mock.ExpectQuery(`INSERT INTO support_tickets \(user_id, subsite_id, subject, contact, category, priority, client_id, request_hash\)`).WithArgs(int64(7), "help", "contact", "api", "normal", ticketSQLUUID, "hash")
				if failure == "unique" {
					insert.WillReturnError(&pq.Error{Code: "23505", Constraint: "support_tickets_user_day_unique"})
				} else {
					insert.WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(10))
					message := mock.ExpectQuery("INSERT INTO support_ticket_messages").WithArgs(int64(10), int64(7), "user", "body", "reply", "", "{}", "", "")
					if failure == "message" {
						message.WillReturnError(errors.New("disk full"))
					} else {
						message.WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(20, ticketSQLTime))
						mock.ExpectExec("INSERT INTO settings").WithArgs("ticket_reply_email:20", `{"ticket_id":10,"message_id":20,"attempts":0}`).WillReturnResult(sqlmock.NewResult(0, 1))
					}
				}
			}
			if failure == "" {
				mock.ExpectExec("UPDATE support_tickets SET status").WithArgs(int64(10), "open", "normal", nil, int64(20), "body", ticketSQLTime).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectCommit()
			} else {
				mock.ExpectRollback()
			}
			_, err := r.Create(context.Background(), ticketSQLActor, service.CreateTicketInput{Subject: "help", Contact: "contact", Content: "body", Category: "api", Priority: "normal", ClientID: ticketSQLUUID}, "hash")
			switch failure {
			case "":
				require.NoError(t, err)
			case "unique":
				require.ErrorIs(t, err, service.ErrTicketDailyLimit)
			case "rate":
				require.ErrorIs(t, err, service.ErrTicketRateLimit)
			default:
				require.EqualError(t, err, "disk full")
			}
		})
	}
}

func TestTicketRepositoryReplyReplayDoesNotOverwriteClosedState(t *testing.T) {
	r, mock := ticketSQLMock(t)
	mock.ExpectBegin()
	ticketExpectLookup(mock, ticketSQLRows("closed", 100), true, false)
	mock.ExpectQuery("SELECT request_hash FROM support_ticket_messages").WithArgs(int64(10), int64(7), "user", ticketSQLUUID).WillReturnRows(sqlmock.NewRows([]string{"request_hash"}).AddRow("hash"))
	mock.ExpectCommit()
	err := r.Mutate(context.Background(), ticketSQLActor, 10, ticketSQLUUID, "hash", func(*service.Ticket) (*service.TicketChange, error) {
		t.Fatal("replay must not recompute state")
		return nil, nil
	})
	require.NoError(t, err)
}

func TestTicketRepositoryReplyRollsBackStatusAndEvent(t *testing.T) {
	r, mock := ticketSQLMock(t)
	mock.ExpectBegin()
	ticketExpectLookup(mock, ticketSQLRows("resolved", 100), true, false)
	mock.ExpectQuery("SELECT request_hash FROM support_ticket_messages").WillReturnError(sql.ErrNoRows)
	mock.ExpectQuery("INSERT INTO support_ticket_rate_limits").WithArgs(int64(7), "write", 20).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery("INSERT INTO support_ticket_messages").WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(101, ticketSQLTime))
	mock.ExpectQuery("INSERT INTO support_ticket_messages").WillReturnError(errors.New("reply failed"))
	mock.ExpectRollback()
	err := r.Mutate(context.Background(), ticketSQLActor, 10, ticketSQLUUID, "hash", func(ticket *service.Ticket) (*service.TicketChange, error) {
		ticket.Status = "open"
		return &service.TicketChange{Ticket: ticket, Messages: []service.TicketMessage{{Kind: "event", Content: "reopened", AuthorRole: "user"}, {Kind: "reply", Content: "body", AuthorRole: "user"}}}, nil
	})
	require.EqualError(t, err, "reply failed")
}

func TestTicketRepositoryStatsUsesShanghaiDayAndUTCReset(t *testing.T) {
	for _, todayCreated := range []int{1, 0} {
		canCreate := todayCreated == 0
		r, mock := ticketSQLMock(t)
		midnight := time.Date(2026, 9, 25, 0, 0, 0, 0, time.FixedZone("CST", 8*3600))
		mock.ExpectQuery(`SELECT COUNT\(\*\),.*GREATEST\(t\.last_message_id, COALESCE\(\(SELECT MAX\(m2\.id\) FROM support_ticket_messages m2 WHERE m2\.ticket_id = t\.id\), 0\)\) > t\.user_read_id AND EXISTS .*m.author_role = 'admin'.*creation_day = \(statement_timestamp\(\) AT TIME ZONE 'Asia/Shanghai'\)::date.*FROM support_tickets t WHERE t.user_id = \$1`).
			WithArgs(int64(7)).
			WillReturnRows(sqlmock.NewRows([]string{"total", "open", "progress", "waiting", "resolved", "closed", "unread", "today_created", "next"}).
				AddRow(2, 0, 0, 0, 1, 1, 1, todayCreated, midnight))
		stats, err := r.Stats(context.Background(), ticketSQLActor)
		require.NoError(t, err)
		require.Equal(t, todayCreated, stats.TodayCreated)
		require.Equal(t, canCreate, stats.CanCreate)
		if canCreate {
			require.Nil(t, stats.NextCreateAt)
		} else {
			require.Equal(t, "2026-09-24T16:00:00Z", stats.NextCreateAt.Format(time.RFC3339))
		}
	}
}

func TestTicketRepositoryListScopedBatchedAndNoEmail(t *testing.T) {
	r, mock := ticketSQLMock(t)
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM support_tickets t WHERE t.user_id = \$1 AND t.status = \$2 AND t.subject ILIKE \$3`).WithArgs(int64(7), "open", `%literal\%%`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery(`SELECT t.id,.*'', '',.*ORDER BY t.updated_at DESC, t.id DESC LIMIT \$4 OFFSET \$5`).WithArgs(int64(7), "open", `%literal\%%`, 20, 20).WillReturnRows(ticketSQLRows("open", 20)).RowsWillBeClosed()
	items, total, err := r.List(context.Background(), ticketSQLActor, service.TicketFilter{PaginationParams: pagination.PaginationParams{Page: 2, PageSize: 20}, Status: "open", Search: "literal%"})
	require.NoError(t, err)
	require.Equal(t, int64(1), total)
	require.Len(t, items, 1)
	require.Empty(t, items[0].UserEmail)
}

func TestTicketRepositoryActiveListPreservesScopeAndPagination(t *testing.T) {
	for _, admin := range []bool{false, true} {
		t.Run(service.TicketActor{Admin: admin}.Role(), func(t *testing.T) {
			r, mock := ticketSQLMock(t)
			actor := service.TicketActor{UserID: 7, Admin: admin}
			scope := `t.user_id = \$1`
			args := []any{int64(7)}
			if admin {
				scope = "TRUE"
				args = nil
			}
			count := mock.ExpectQuery(`SELECT COUNT\(\*\).*WHERE ` + scope + ` AND t.status <> 'closed'`)
			list := mock.ExpectQuery(`SELECT t.id,.*WHERE ` + scope + ` AND t.status <> 'closed'.*ORDER BY t.updated_at DESC, t.id DESC LIMIT .* OFFSET`)
			if len(args) == 0 {
				count.WithArgs()
				list.WithArgs(20, 20)
			} else {
				count.WithArgs(int64(7))
				list.WithArgs(int64(7), 20, 20)
			}
			count.WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
			list.WillReturnRows(ticketSQLRows("resolved", 20)).RowsWillBeClosed()
			items, total, err := r.List(context.Background(), actor, service.TicketFilter{PaginationParams: pagination.PaginationParams{Page: 2, PageSize: 20}, Status: "active"})
			require.NoError(t, err)
			require.Equal(t, int64(1), total)
			require.Len(t, items, 1)
			require.Equal(t, "resolved", items[0].Status)
		})
	}
}

func TestTicketRepositoryAdminDetailRefreshesRequester(t *testing.T) {
	r, mock := ticketSQLMock(t)
	actor := service.TicketActor{UserID: 9, Admin: true}
	for _, balance := range []float64{12.5, 9.25} {
		ticketExpectLookup(mock, ticketSQLRows("open", 100), false, true)
		mock.ExpectQuery("SELECT m.id, m.ticket_id").WillReturnRows(ticketMessageRows(100)).RowsWillBeClosed()
		mock.ExpectQuery("SELECT id, COALESCE\\(username, ''\\), email, balance, status, created_at FROM users WHERE id = \\$1").WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"id", "username", "email", "balance", "status", "created_at"}).AddRow(7, "requester", "requester@example.test", balance, "active", ticketSQLTime))
		mock.ExpectExec("INSERT INTO support_ticket_views").WithArgs(int64(10), int64(9), true, int64(100)).WillReturnResult(sqlmock.NewResult(0, 1))
		ticketExpectRequesterStats(mock, 7, 128000, 3.25, 80)
		detail, err := r.Detail(context.Background(), actor, 10, 0)
		require.NoError(t, err)
		require.Equal(t, balance, detail.Requester.Balance)
		require.Equal(t, "requester", detail.Requester.Username)
		require.Equal(t, int64(128000), detail.Requester.TodayTokens)
		require.Equal(t, 3.25, detail.Requester.TodayCost)
		require.Equal(t, 80.0, detail.Requester.Recharged14d)
		require.True(t, detail.Requester.UsageStatsAvailable)
		require.True(t, detail.Requester.RechargeStatsAvailable)
	}
}

func TestTicketRepositoryUnreadListFilterMatchesActorRole(t *testing.T) {
	for _, admin := range []bool{false, true} {
		t.Run(service.TicketActor{Admin: admin}.Role(), func(t *testing.T) {
			r, mock := ticketSQLMock(t)
			actor := service.TicketActor{UserID: 7, Admin: admin}
			scope := `t.user_id = \$1`
			effectiveLast := regexp.QuoteMeta(ticketEffectiveLastMessageIDExpr)
			unread := effectiveLast + ` > t\.user_read_id AND EXISTS \(SELECT 1 FROM support_ticket_messages m WHERE m.ticket_id = t.id AND m.kind = 'reply' AND m.author_role = 'admin' AND m.id > t.user_read_id\)`
			if admin {
				scope = "TRUE"
				unread = effectiveLast + ` > t\.admin_read_id AND EXISTS \(SELECT 1 FROM support_ticket_messages m WHERE m.ticket_id = t.id AND m.kind = 'reply' AND m.author_role = 'user' AND m.id > t.admin_read_id\)`
			}
			count := mock.ExpectQuery(`SELECT COUNT\(\*\).*WHERE ` + scope + ` AND ` + unread)
			list := mock.ExpectQuery(`SELECT t.id,.*WHERE ` + scope + ` AND ` + unread + `.*ORDER BY t.updated_at DESC, t.id DESC LIMIT .* OFFSET`)
			if admin {
				count.WithArgs()
				list.WithArgs(20, 0)
			} else {
				count.WithArgs(int64(7))
				list.WithArgs(int64(7), 20, 0)
			}
			count.WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
			list.WillReturnRows(ticketSQLRows("open", 20)).RowsWillBeClosed()
			items, total, err := r.List(context.Background(), actor, service.TicketFilter{PaginationParams: pagination.PaginationParams{Page: 1, PageSize: 20}, Status: "unread"})
			require.NoError(t, err)
			require.Equal(t, int64(1), total)
			require.Len(t, items, 1)
		})
	}
}

func TestTicketRepositoryAttachmentsLifecycleAndIsolation(t *testing.T) {
	// UploadAttachment enforces rate limit, cleans expired orphans, checks pending quota, and inserts.
	t.Run("upload", func(t *testing.T) {
		r, mock := ticketSQLMock(t)
		mock.ExpectExec("DELETE FROM support_ticket_attachments.*FOR UPDATE SKIP LOCKED").WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectBegin()
		mock.ExpectQuery("INSERT INTO support_ticket_rate_limits.*RETURNING count").WithArgs(int64(7), "write", 20).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		mock.ExpectQuery("SELECT COUNT\\(\\*\\) FROM support_ticket_attachments.*created_at >= clock_timestamp\\(\\) - INTERVAL '24 hours'").WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
		mock.ExpectQuery("INSERT INTO support_ticket_attachments").
			WithArgs(int64(7), "shot.png", "image/png", 4, 2, 2, "abc", []byte{1, 2, 3, 4}).
			WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(55, ticketSQLTime))
		mock.ExpectCommit()

		att, err := r.UploadAttachment(context.Background(), ticketSQLActor, service.TicketAttachmentRecord{
			FileName: "shot.png", ContentType: "image/png", SizeBytes: 4, Width: 2, Height: 2, SHA256: "abc", Data: []byte{1, 2, 3, 4},
		})
		require.NoError(t, err)
		require.Equal(t, int64(55), att.ID)
	})

	// UploadAttachment rejects when uploader exceeds pending unattached cap.
	t.Run("pending_cap", func(t *testing.T) {
		r, mock := ticketSQLMock(t)
		mock.ExpectExec("DELETE FROM support_ticket_attachments.*FOR UPDATE SKIP LOCKED").WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectBegin()
		mock.ExpectQuery("INSERT INTO support_ticket_rate_limits.*RETURNING count").WithArgs(int64(7), "write", 20).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		mock.ExpectQuery("SELECT COUNT\\(\\*\\) FROM support_ticket_attachments.*created_at >= clock_timestamp\\(\\) - INTERVAL '24 hours'").WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(service.TicketMaxPendingAttachmentsPerUser))
		mock.ExpectRollback()

		_, err := r.UploadAttachment(context.Background(), ticketSQLActor, service.TicketAttachmentRecord{FileName: "shot.png", ContentType: "image/png", SizeBytes: 4, Width: 2, Height: 2, SHA256: "abc", Data: []byte{1, 2, 3, 4}})
		require.ErrorIs(t, err, service.ErrTicketRateLimit)
	})

	// Detail batches attachment metadata query when a message marks has_attachments=true.
	t.Run("detail_loads_attachments", func(t *testing.T) {
		r, mock := ticketSQLMock(t)
		ticketExpectLookup(mock, ticketSQLRows("open", 101), false, false)
		msgRows := sqlmock.NewRows([]string{"id", "ticket_id", "author_id", "author_role", "author_name", "content", "kind", "event_type", "event_data", "created_at"}).
			AddRow(101, 10, 7, "user", "owner", "[图片]", "reply", "", []byte(`{"has_attachments":true,"image_only":true}`), ticketSQLTime)
		mock.ExpectQuery(`WHERE m.ticket_id = \$1 AND m.id <= \$2`).WithArgs(int64(10), int64(101), int64(0)).WillReturnRows(msgRows).RowsWillBeClosed()
		attRows := sqlmock.NewRows([]string{"id", "ticket_id", "message_id", "file_name", "content_type", "size_bytes", "width", "height", "created_at"}).
			AddRow(55, 10, 101, "shot.png", "image/png", 1234, 800, 600, ticketSQLTime)
		mock.ExpectQuery(`SELECT id, ticket_id, message_id, file_name, content_type, size_bytes, width, height, created_at FROM support_ticket_attachments WHERE message_id = ANY\(\$1\) ORDER BY id ASC`).
			WithArgs(pq.Array([]int64{101})).WillReturnRows(attRows).RowsWillBeClosed()
		mock.ExpectExec("INSERT INTO support_ticket_views").WithArgs(int64(10), int64(7), false, int64(101)).WillReturnResult(sqlmock.NewResult(0, 1))

		detail, err := r.Detail(context.Background(), ticketSQLActor, 10, 0)
		require.NoError(t, err)
		require.Len(t, detail.Messages, 1)
		require.Len(t, detail.Messages[0].Attachments, 1)
		require.Equal(t, int64(55), detail.Messages[0].Attachments[0].ID)
		require.Equal(t, "shot.png", detail.Messages[0].Attachments[0].FileName)
	})

	// Mutate rolls back if any attachment ID is missing, owned by another user, or already attached.
	t.Run("mutate_rejects_unowned_or_reused_attachment", func(t *testing.T) {
		r, mock := ticketSQLMock(t)
		mock.ExpectBegin()
		ticketExpectLookup(mock, ticketSQLRows("open", 100), true, false)
		mock.ExpectQuery("SELECT request_hash FROM support_ticket_messages").WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery("INSERT INTO support_ticket_rate_limits").WithArgs(int64(7), "write", 20).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		mock.ExpectQuery("INSERT INTO support_ticket_messages").WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(101, ticketSQLTime))
		mock.ExpectExec("UPDATE support_ticket_attachments SET ticket_id = \\$1, message_id = \\$2 WHERE id = ANY\\(\\$3\\) AND uploader_id = \\$4 AND message_id IS NULL AND ticket_id IS NULL").
			WithArgs(int64(10), int64(101), pq.Array([]int64{55, 56}), int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectRollback()

		authorID := int64(7)
		err := r.Mutate(context.Background(), ticketSQLActor, 10, ticketSQLUUID, "hash", func(ticket *service.Ticket) (*service.TicketChange, error) {
			return &service.TicketChange{
				Ticket: ticket,
				Messages: []service.TicketMessage{{
					AuthorID:      &authorID,
					AuthorRole:    "user",
					Kind:          "reply",
					Content:       "check",
					EventData:     map[string]any{"has_attachments": true},
					AttachmentIDs: []int64{55, 56},
				}},
			}, nil
		})
		require.ErrorIs(t, err, service.ErrTicketAttachmentInvalid)
	})

	// GetAttachment enforces owner scoping for users and allows admin access.
	t.Run("get_attachment_isolation", func(t *testing.T) {
		r, mock := ticketSQLMock(t)
		mock.ExpectQuery(`FROM support_ticket_attachments a JOIN support_tickets t ON t.id = a.ticket_id WHERE a.id = \$1 AND a.ticket_id = \$2 AND a.message_id IS NOT NULL AND t.user_id = \$3`).
			WithArgs(int64(55), int64(10), int64(7)).WillReturnError(sql.ErrNoRows)
		_, err := r.GetAttachment(context.Background(), ticketSQLActor, 10, 55)
		require.ErrorIs(t, err, service.ErrTicketAttachmentNotFound)

		mock.ExpectQuery(`FROM support_ticket_attachments a JOIN support_tickets t ON t.id = a.ticket_id WHERE a.id = \$1 AND a.ticket_id = \$2 AND a.message_id IS NOT NULL AND TRUE`).
			WithArgs(int64(55), int64(10)).WillReturnRows(
			sqlmock.NewRows([]string{"id", "ticket_id", "message_id", "file_name", "content_type", "size_bytes", "width", "height", "created_at", "data"}).
				AddRow(55, 10, 101, "shot.png", "image/png", 4, 2, 2, ticketSQLTime, []byte{1, 2, 3, 4}),
		)
		att, err := r.GetAttachment(context.Background(), service.TicketActor{UserID: 9, Admin: true}, 10, 55)
		require.NoError(t, err)
		require.Equal(t, []byte{1, 2, 3, 4}, att.Data)
		require.Equal(t, "image/png", att.ContentType)
	})

	// DeletePendingAttachment strictly scopes to uploader_id and unattached rows.
	t.Run("delete_pending_attachment", func(t *testing.T) {
		r, mock := ticketSQLMock(t)
		mock.ExpectExec(`DELETE FROM support_ticket_attachments WHERE id = \$1 AND uploader_id = \$2 AND message_id IS NULL AND ticket_id IS NULL`).
			WithArgs(int64(55), int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		require.NoError(t, r.DeletePendingAttachment(context.Background(), ticketSQLActor, 55))
	})

	// CreateForUser links admin-uploaded attachments and prefixes preview for text+image replies.
	t.Run("proactive_create_attaches_and_prefixes_preview", func(t *testing.T) {
		r, mock := ticketSQLMock(t)
		adminActor := service.TicketActor{UserID: 9, Admin: true}
		mock.ExpectBegin()
		mock.ExpectExec("INSERT INTO support_ticket_user_locks").WithArgs(int64(7)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery("SELECT user_id FROM support_ticket_user_locks WHERE user_id = \\$1 FOR UPDATE").WithArgs(int64(7)).WillReturnRows(sqlmock.NewRows([]string{"user_id"}).AddRow(7))
		mock.ExpectQuery("INSERT INTO support_ticket_rate_limits.*RETURNING count").WithArgs(int64(9), "write", 60).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		mock.ExpectQuery("SELECT id FROM support_tickets").WithArgs(int64(7)).WillReturnError(sql.ErrNoRows)
		mock.ExpectQuery("INSERT INTO support_tickets").WithArgs(int64(7), "客服消息", sqlmock.AnyArg()).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(10))
		mock.ExpectQuery("INSERT INTO support_ticket_messages").
			WithArgs(int64(10), int64(9), "admin", "请核对账单", "reply", "", `{"has_attachments":true}`, "", "").
			WillReturnRows(sqlmock.NewRows([]string{"id", "created_at"}).AddRow(20, ticketSQLTime))
		mock.ExpectExec("UPDATE support_ticket_attachments SET ticket_id = \\$1, message_id = \\$2 WHERE id = ANY\\(\\$3\\) AND uploader_id = \\$4 AND message_id IS NULL AND ticket_id IS NULL").
			WithArgs(int64(10), int64(20), pq.Array([]int64{55}), int64(9)).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec("INSERT INTO settings").WithArgs("ticket_reply_email:20", `{"ticket_id":10,"message_id":20,"attempts":0}`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec("UPDATE support_tickets SET status").
			WithArgs(int64(10), "waiting_user", "normal", nil, int64(20), "[图片] 请核对账单", ticketSQLTime).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		id, err := r.CreateForUser(context.Background(), adminActor, service.AdminCreateTicketInput{
			UserID:        7,
			Subject:       "客服消息",
			Content:       "请核对账单",
			AttachmentIDs: []int64{55},
		})
		require.NoError(t, err)
		require.Equal(t, int64(10), id)
	})
}

func TestTicketRepositoryAdminScopeFilteringAndStats(t *testing.T) {
	adminActor := service.TicketActor{UserID: 9, Admin: true}
	subID := int64(42)

	t.Run("list_main_only_adds_user_subsite_id_is_null", func(t *testing.T) {
		r, mock := ticketSQLMock(t)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM support_tickets t LEFT JOIN users u ON u\.id = t\.user_id WHERE TRUE AND u\.subsite_id IS NULL`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		mock.ExpectQuery(`SELECT t\.id, t\.user_id, u\.subsite_id,.*WHERE TRUE AND u\.subsite_id IS NULL ORDER BY t\.updated_at DESC, t\.id DESC LIMIT \$1 OFFSET \$2`).
			WithArgs(20, 0).
			WillReturnRows(ticketSQLRows("open", 20)).RowsWillBeClosed()

		items, total, err := r.List(context.Background(), adminActor, service.TicketFilter{
			PaginationParams: pagination.PaginationParams{Page: 1, PageSize: 20},
			Scope:            "main",
		})
		require.NoError(t, err)
		require.Equal(t, int64(1), total)
		require.Len(t, items, 1)
		require.Nil(t, items[0].SubsiteID)
	})

	t.Run("list_subsite_all_and_specific_subsite", func(t *testing.T) {
		r, mock := ticketSQLMock(t)
		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM support_tickets t LEFT JOIN users u ON u\.id = t\.user_id WHERE TRUE AND u\.subsite_id IS NOT NULL`).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		mock.ExpectQuery(`SELECT t\.id, t\.user_id, u\.subsite_id,.*WHERE TRUE AND u\.subsite_id IS NOT NULL ORDER BY t\.updated_at DESC, t\.id DESC LIMIT \$1 OFFSET \$2`).
			WithArgs(20, 0).
			WillReturnRows(ticketSQLRowsWithSubsite("open", 20, &subID)).RowsWillBeClosed()

		items, total, err := r.List(context.Background(), adminActor, service.TicketFilter{
			PaginationParams: pagination.PaginationParams{Page: 1, PageSize: 20},
			Scope:            "subsite",
		})
		require.NoError(t, err)
		require.Equal(t, int64(1), total)
		require.Len(t, items, 1)
		require.NotNil(t, items[0].SubsiteID)
		require.Equal(t, subID, *items[0].SubsiteID)

		mock.ExpectQuery(`SELECT COUNT\(\*\) FROM support_tickets t LEFT JOIN users u ON u\.id = t\.user_id WHERE TRUE AND u\.subsite_id = \$1`).
			WithArgs(subID).
			WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
		mock.ExpectQuery(`SELECT t\.id, t\.user_id, u\.subsite_id,.*WHERE TRUE AND u\.subsite_id = \$1 ORDER BY t\.updated_at DESC, t\.id DESC LIMIT \$2 OFFSET \$3`).
			WithArgs(subID, 20, 0).
			WillReturnRows(ticketSQLRowsWithSubsite("open", 20, &subID)).RowsWillBeClosed()

		items, total, err = r.List(context.Background(), adminActor, service.TicketFilter{
			PaginationParams: pagination.PaginationParams{Page: 1, PageSize: 20},
			Scope:            "subsite",
			SubsiteID:        &subID,
		})
		require.NoError(t, err)
		require.Equal(t, int64(1), total)
		require.Len(t, items, 1)
		require.Equal(t, subID, *items[0].SubsiteID)
	})

	t.Run("stats_with_filter_applies_main_subsite_and_subsite_id", func(t *testing.T) {
		r, mock := ticketSQLMock(t)
		mock.ExpectQuery(`SELECT COUNT\(\*\),.*FROM support_tickets t LEFT JOIN users u ON u\.id = t\.user_id WHERE TRUE AND u\.subsite_id IS NULL`).
			WillReturnRows(sqlmock.NewRows([]string{"total", "open", "progress", "waiting", "resolved", "closed", "unread"}).
				AddRow(12, 3, 1, 2, 4, 2, 1))
		st, err := r.StatsWithFilter(context.Background(), adminActor, service.TicketStatsFilter{Scope: "main"})
		require.NoError(t, err)
		require.Equal(t, int64(12), st.Total)
		require.Equal(t, int64(1), st.Unread)

		mock.ExpectQuery(`SELECT COUNT\(\*\),.*FROM support_tickets t LEFT JOIN users u ON u\.id = t\.user_id WHERE TRUE AND u\.subsite_id IS NOT NULL`).
			WillReturnRows(sqlmock.NewRows([]string{"total", "open", "progress", "waiting", "resolved", "closed", "unread"}).
				AddRow(5, 2, 0, 1, 1, 1, 2))
		st, err = r.StatsWithFilter(context.Background(), adminActor, service.TicketStatsFilter{Scope: "subsite"})
		require.NoError(t, err)
		require.Equal(t, int64(5), st.Total)
		require.Equal(t, int64(2), st.Unread)

		mock.ExpectQuery(`SELECT COUNT\(\*\),.*FROM support_tickets t LEFT JOIN users u ON u\.id = t\.user_id WHERE TRUE AND u\.subsite_id = \$1`).
			WithArgs(subID).
			WillReturnRows(sqlmock.NewRows([]string{"total", "open", "progress", "waiting", "resolved", "closed", "unread"}).
				AddRow(2, 1, 0, 0, 1, 0, 1))
		st, err = r.StatsWithFilter(context.Background(), adminActor, service.TicketStatsFilter{Scope: "subsite", SubsiteID: &subID})
		require.NoError(t, err)
		require.Equal(t, int64(2), st.Total)
	})
}

func TestTicketRepositoryDeleteAdminMessage(t *testing.T) {
	adminActor := service.TicketActor{UserID: 9, Admin: true}

	t.Run("non_admin_denied", func(t *testing.T) {
		r, _ := ticketSQLMock(t)
		_, err := r.DeleteAdminMessage(context.Background(), ticketSQLActor, 10, 22)
		require.ErrorIs(t, err, service.ErrTicketNotFound)
	})

	t.Run("deletes_admin_reply_cancels_email_and_recomputes_cursor", func(t *testing.T) {
		r, mock := ticketSQLMock(t)
		mock.ExpectBegin()
		mock.ExpectQuery(`SELECT t\.created_at FROM support_tickets t LEFT JOIN users u ON u\.id = t\.user_id WHERE t\.id = \$1 AND u\.subsite_id IS NULL FOR UPDATE OF t`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"created_at"}).AddRow(ticketSQLTime))
		mock.ExpectExec(`DELETE FROM support_ticket_messages WHERE id = \$1 AND ticket_id = \$2 AND author_role = 'admin' AND kind = 'reply'`).
			WithArgs(int64(22), int64(10)).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`DELETE FROM support_ticket_attachments WHERE ticket_id = \$1 AND message_id = \$2`).
			WithArgs(int64(10), int64(22)).
			WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectExec(`DELETE FROM settings WHERE key = \$1`).
			WithArgs("ticket_reply_email:22").
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT id, content, created_at FROM support_ticket_messages WHERE ticket_id = \$1 ORDER BY id DESC LIMIT 1`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"id", "content", "created_at"}).AddRow(18, "status", ticketSQLTime))
		mock.ExpectQuery(`SELECT content FROM support_ticket_messages WHERE ticket_id = \$1 AND kind = 'reply' ORDER BY id DESC LIMIT 1`).
			WithArgs(int64(10)).
			WillReturnRows(sqlmock.NewRows([]string{"content"}).AddRow("original user question"))
		mock.ExpectExec(`UPDATE support_tickets SET last_message_id = \$2`).
			WithArgs(int64(10), int64(18), "original user question", ticketSQLTime).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		cancelled, err := r.DeleteAdminMessage(context.Background(), adminActor, 10, 22)
		require.NoError(t, err)
		require.True(t, cancelled)
	})
}
