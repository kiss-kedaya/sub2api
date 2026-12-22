package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/google/uuid"
	"github.com/lib/pq"
)

const (
	ticketRequesterHourlySQL = `SELECT
		COALESCE(SUM(COALESCE(hourly.tokens, raw.tokens)), 0),
		COALESCE(SUM(COALESCE(hourly.cost, raw.cost)), 0)
		FROM generate_series($2::timestamptz, $3::timestamptz, interval '1 hour') AS hours(bucket_start)
		LEFT JOIN LATERAL (
			SELECT bucket_start,
				input_tokens + output_tokens + cache_creation_tokens + cache_read_tokens AS tokens,
				actual_cost AS cost
			FROM usage_dashboard_hourly_users
			WHERE user_id = $1 AND bucket_start = hours.bucket_start
				AND bucket_start + interval '1 hour' <= $3
				AND computed_at >= bucket_start + interval '1 hour' AND total_requests > 0
		) hourly ON TRUE
		LEFT JOIN LATERAL (
			SELECT COALESCE(SUM(input_tokens::bigint + output_tokens + cache_creation_tokens + cache_read_tokens), 0) AS tokens,
				COALESCE(SUM(actual_cost), 0) AS cost
			FROM usage_logs
			WHERE hourly.bucket_start IS NULL AND user_id = $1
				AND created_at >= hours.bucket_start
				AND created_at < LEAST(hours.bucket_start + interval '1 hour', $3::timestamptz)
		) raw ON TRUE
		WHERE hours.bucket_start < $3`
	ticketRequesterUsageSQL = `SELECT COALESCE(SUM(input_tokens::bigint + output_tokens + cache_creation_tokens + cache_read_tokens), 0), COALESCE(SUM(actual_cost), 0)
		FROM usage_logs
		WHERE user_id = $1 AND created_at >= $2 AND created_at < $3`
	ticketRequesterRechargeSQL = `SELECT COALESCE(SUM(amount), 0)
		FROM payment_orders
		WHERE user_id = $1 AND order_type = 'balance' AND status IN ('PAID', 'RECHARGING', 'COMPLETED')
			AND paid_at >= $2 AND paid_at < $3`
)

var ticketStatsLocation = time.FixedZone("Asia/Shanghai", 8*60*60)

type ticketRepository struct{ db *sql.DB }

func NewTicketRepository(db *sql.DB) service.TicketRepository { return &ticketRepository{db: db} }

type ticketQuerier interface {
	ExecContext(context.Context, string, ...any) (sql.Result, error)
	QueryContext(context.Context, string, ...any) (*sql.Rows, error)
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

type ticketScanner interface{ Scan(...any) error }

func ticketScope(actor service.TicketActor, args *[]any) string {
	if actor.Admin {
		return "TRUE"
	}
	*args = append(*args, actor.UserID)
	return fmt.Sprintf("t.user_id = $%d", len(*args))
}

func ticketUnreadCursor(actor service.TicketActor) string {
	if actor.Admin {
		return "admin_read_id"
	}
	return "user_read_id"
}

func ticketUnread(actor service.TicketActor) string {
	role := "admin"
	if actor.Admin {
		role = "user"
	}
	return "m.ticket_id = t.id AND m.kind = 'reply' AND m.author_role = '" + role + "' AND m.id > t." + ticketUnreadCursor(actor)
}

// ticketEffectiveLastMessageIDExpr guards against denormalized support_tickets.last_message_id
// lagging behind committed support_ticket_messages rows. Using support_ticket_messages_page_idx
// (ticket_id, id DESC) takes a single backward index seek while keeping Detail()'s per-request
// watermark immutable for concurrent arrivals.
const ticketEffectiveLastMessageIDExpr = `GREATEST(t.last_message_id, COALESCE((SELECT MAX(m2.id) FROM support_ticket_messages m2 WHERE m2.ticket_id = t.id), 0))`

func ticketHasUnread(actor service.TicketActor) string {
	return ticketEffectiveLastMessageIDExpr + " > t." + ticketUnreadCursor(actor) + " AND EXISTS (SELECT 1 FROM support_ticket_messages m WHERE " + ticketUnread(actor) + ")"
}

func ticketSelect(actor service.TicketActor) string {
	email, name, subsiteID := "''", "''", "NULL::bigint"
	if actor.Admin {
		email = "COALESCE(u.email, '')"
		name = "COALESCE(u.username, '')"
		// Attribute ticket ownership by requester's users.subsite_id (not t.subsite_id):
		// subsite owners (u.subsite_id IS NULL) submitting platform support tickets via
		// /subsite-admin still write t.subsite_id = subsiteID, yet belong in main-site
		// admin support inbox rather than being mistaken for subsite customer tickets.
		subsiteID = "u.subsite_id"
	}
	return `SELECT t.id, t.user_id, ` + subsiteID + `, t.subject, t.contact, t.category, t.priority, t.status,
		t.assignee_id, COALESCE(a.username, ''), ` + name + `, ` + email + `,
		t.created_at, t.updated_at, t.last_message_at, t.last_message_preview,
		CASE WHEN ` + ticketEffectiveLastMessageIDExpr + ` > t.` + ticketUnreadCursor(actor) + ` THEN (SELECT COUNT(*) FROM support_ticket_messages m WHERE ` + ticketUnread(actor) + `) ELSE 0 END, ` + ticketEffectiveLastMessageIDExpr + `
		FROM support_tickets t LEFT JOIN users u ON u.id = t.user_id
		LEFT JOIN users a ON a.id = t.assignee_id `
}

func scanTicket(row ticketScanner) (*service.Ticket, error) {
	t := &service.Ticket{}
	var subsiteID sql.NullInt64
	err := row.Scan(&t.ID, &t.UserID, &subsiteID, &t.Subject, &t.Contact, &t.Category, &t.Priority, &t.Status,
		&t.AssigneeID, &t.AssigneeName, &t.UserName, &t.UserEmail, &t.CreatedAt, &t.UpdatedAt,
		&t.LastMessageAt, &t.LastMessagePreview, &t.UnreadCount, &t.LastMessageID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, service.ErrTicketNotFound
	}
	if subsiteID.Valid && subsiteID.Int64 > 0 {
		v := subsiteID.Int64
		t.SubsiteID = &v
	}
	return t, err
}

func ticketAdminTenantClause(actor service.TicketActor, scope string, subsiteID *int64, args *[]any) (string, bool) {
	if !actor.Admin {
		return "", false
	}
	if subsiteID != nil && *subsiteID > 0 {
		*args = append(*args, *subsiteID)
		return fmt.Sprintf("u.subsite_id = $%d", len(*args)), true
	}
	switch scope {
	case "main":
		return "u.subsite_id IS NULL", true
	case "subsite":
		return "u.subsite_id IS NOT NULL", true
	default:
		return "", false
	}
}

func (r *ticketRepository) List(ctx context.Context, actor service.TicketActor, filter service.TicketFilter) ([]service.Ticket, int64, error) {
	return r.listWithMode(ctx, actor, filter, canParallelizeWave7SQLDB(r.db))
}

func (r *ticketRepository) listWithMode(ctx context.Context, actor service.TicketActor, filter service.TicketFilter, parallel bool) ([]service.Ticket, int64, error) {
	args := []any{}
	where := []string{ticketScope(actor, &args)}
	needsUserJoin := false
	if tenantClause, needsJoin := ticketAdminTenantClause(actor, filter.Scope, filter.SubsiteID, &args); tenantClause != "" {
		where = append(where, tenantClause)
		if needsJoin {
			needsUserJoin = true
		}
	}
	for _, f := range []struct{ column, value string }{{"status", filter.Status}, {"priority", filter.Priority}, {"category", filter.Category}} {
		if f.column == "status" && f.value == "active" {
			where = append(where, "t.status <> 'closed'")
			continue
		}
		if f.column == "status" && f.value == "unread" {
			where = append(where, ticketHasUnread(actor))
			continue
		}
		if f.value != "" {
			args = append(args, f.value)
			where = append(where, fmt.Sprintf("t.%s = $%d", f.column, len(args)))
		}
	}
	if filter.Search != "" {
		search := strings.TrimSpace(filter.Search)
		digits := strings.TrimPrefix(search, "#")
		isID := digits != "" && strings.IndexFunc(digits, func(r rune) bool { return r < '0' || r > '9' }) == -1
		if isID {
			id, err := strconv.ParseInt(digits, 10, 64)
			if err != nil {
				where = append(where, "FALSE")
			} else {
				args = append(args, id)
				where = append(where, fmt.Sprintf("t.id = $%d", len(args)))
			}
		} else {
			// Treat LIKE metacharacters as text; no user input is interpolated into SQL.
			escaped := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`).Replace(search)
			args = append(args, "%"+escaped+"%")
			match := fmt.Sprintf("t.subject ILIKE $%d", len(args))
			if actor.Admin {
				match = fmt.Sprintf("(t.subject ILIKE $%[1]d OR u.username ILIKE $%[1]d OR u.email ILIKE $%[1]d)", len(args))
				needsUserJoin = true
			}
			where = append(where, match)
		}
	}
	if actor.Admin && filter.AssignedTo == "mine" {
		args = append(args, actor.UserID)
		where = append(where, fmt.Sprintf("t.assignee_id = $%d", len(args)))
	} else if actor.Admin && filter.AssignedTo == "unassigned" {
		where = append(where, "t.assignee_id IS NULL")
	}
	clause := " WHERE " + strings.Join(where, " AND ")
	countFrom := "SELECT COUNT(*) FROM support_tickets t"
	if actor.Admin && needsUserJoin {
		countFrom += " LEFT JOIN users u ON u.id = t.user_id"
	}
	countArgs := append([]any(nil), args...)
	listArgs := append(append([]any(nil), args...), filter.Limit(), filter.Offset())
	listSQL := ticketSelect(actor) + clause + fmt.Sprintf(" ORDER BY t.updated_at DESC, t.id DESC LIMIT $%d OFFSET $%d", len(listArgs)-1, len(listArgs))

	var (
		total int64
		items []service.Ticket
	)
	if err := runWave7Tasks(ctx, parallel,
		func(taskCtx context.Context) error {
			return r.db.QueryRowContext(taskCtx, countFrom+clause, countArgs...).Scan(&total)
		},
		func(taskCtx context.Context) error {
			rows, err := r.db.QueryContext(taskCtx, listSQL, listArgs...)
			if err != nil {
				return err
			}
			defer func() { _ = rows.Close() }()
			local := make([]service.Ticket, 0)
			for rows.Next() {
				ticket, err := scanTicket(rows)
				if err != nil {
					return err
				}
				local = append(local, *ticket)
			}
			if err := rows.Err(); err != nil {
				return err
			}
			items = local
			return nil
		},
	); err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func (r *ticketRepository) Stats(ctx context.Context, actor service.TicketActor) (*service.TicketStats, error) {
	return r.StatsWithFilter(ctx, actor, service.TicketStatsFilter{})
}

func (r *ticketRepository) StatsWithFilter(ctx context.Context, actor service.TicketActor, filter service.TicketStatsFilter) (*service.TicketStats, error) {
	args := []any{}
	whereParts := []string{ticketScope(actor, &args)}
	fromClause := "FROM support_tickets t"
	if tenantClause, needsJoin := ticketAdminTenantClause(actor, filter.Scope, filter.SubsiteID, &args); tenantClause != "" {
		whereParts = append(whereParts, tenantClause)
		if needsJoin {
			fromClause += " LEFT JOIN users u ON u.id = t.user_id"
		}
	}
	where := strings.Join(whereParts, " AND ")
	s := &service.TicketStats{CanCreate: true}
	if actor.Admin {
		err := r.db.QueryRowContext(ctx, `SELECT COUNT(*),
			COUNT(*) FILTER (WHERE t.status = 'open'), COUNT(*) FILTER (WHERE t.status = 'in_progress'),
			COUNT(*) FILTER (WHERE t.status = 'waiting_user'), COUNT(*) FILTER (WHERE t.status = 'resolved'),
			COUNT(*) FILTER (WHERE t.status = 'closed'),
			COUNT(*) FILTER (WHERE `+ticketHasUnread(actor)+`)
			`+fromClause+` WHERE `+where, args...).Scan(&s.Total, &s.Open, &s.InProgress, &s.WaitingUser, &s.Resolved, &s.Closed, &s.Unread)
		if err != nil {
			return nil, err
		}
		return s, nil
	}

	var (
		todayCreated int
		next         time.Time
	)
	err := r.db.QueryRowContext(ctx, `SELECT COUNT(*),
		COUNT(*) FILTER (WHERE t.status = 'open'), COUNT(*) FILTER (WHERE t.status = 'in_progress'),
		COUNT(*) FILTER (WHERE t.status = 'waiting_user'), COUNT(*) FILTER (WHERE t.status = 'resolved'),
		COUNT(*) FILTER (WHERE t.status = 'closed'),
		COUNT(*) FILTER (WHERE `+ticketHasUnread(actor)+`),
		COUNT(*) FILTER (WHERE t.creation_day = (statement_timestamp() AT TIME ZONE 'Asia/Shanghai')::date),
		(((statement_timestamp() AT TIME ZONE 'Asia/Shanghai')::date + 1)::timestamp AT TIME ZONE 'Asia/Shanghai')
		FROM support_tickets t WHERE `+where, args...).Scan(&s.Total, &s.Open, &s.InProgress, &s.WaitingUser, &s.Resolved, &s.Closed, &s.Unread, &todayCreated, &next)
	if err != nil {
		return nil, err
	}
	s.TodayCreated = todayCreated
	s.CanCreate = todayCreated == 0
	if !s.CanCreate {
		next = next.UTC()
		s.NextCreateAt = &next
	}
	return s, nil
}

func getTicket(ctx context.Context, q ticketQuerier, actor service.TicketActor, id int64, lock bool) (*service.Ticket, error) {
	args := []any{id}
	where := ticketScope(actor, &args)
	query := ticketSelect(actor) + " WHERE t.id = $1 AND " + where
	if lock {
		query += " FOR UPDATE OF t"
	}
	return scanTicket(q.QueryRowContext(ctx, query, args...))
}

func (r *ticketRepository) Detail(ctx context.Context, actor service.TicketActor, id, before int64) (*service.TicketDetail, error) {
	return r.detailWithMode(ctx, actor, id, before, canParallelizeWave7SQLDB(r.db))
}

func (r *ticketRepository) detailWithMode(ctx context.Context, actor service.TicketActor, id, before int64, parallel bool) (*service.TicketDetail, error) {
	// Fix a message watermark before fetching the page; later arrivals cannot
	// become accidentally acknowledged by the read request for this response.
	ticket, err := getTicket(ctx, r.db, actor, id, false)
	if err != nil {
		return nil, err
	}
	if before > 0 {
		var valid bool
		err = r.db.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM support_ticket_messages WHERE ticket_id = $1 AND id = $2 AND id <= $3)", id, before, ticket.LastMessageID).Scan(&valid)
		if err != nil {
			return nil, err
		}
		if !valid {
			return nil, infraerrors.BadRequest("TICKET_PAGE_CURSOR_INVALID", "before_id must belong to this ticket")
		}
	}
	rows, err := r.db.QueryContext(ctx, `SELECT m.id, m.ticket_id, m.author_id, m.author_role,
		COALESCE(u.username, ''), m.content, m.kind, m.event_type, m.event_data, m.created_at
		FROM support_ticket_messages m LEFT JOIN users u ON u.id = m.author_id
		WHERE m.ticket_id = $1 AND m.id <= $2 AND ($3::bigint = 0 OR m.id < $3)
		ORDER BY m.id DESC LIMIT 51`, id, ticket.LastMessageID, before)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	messages := make([]service.TicketMessage, 0, service.TicketMessagePageSize+1)
	for rows.Next() {
		var m service.TicketMessage
		var data []byte
		if err := rows.Scan(&m.ID, &m.TicketID, &m.AuthorID, &m.AuthorRole, &m.AuthorName, &m.Content, &m.Kind, &m.EventType, &data, &m.CreatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &m.EventData); err != nil {
			return nil, fmt.Errorf("decode ticket event: %w", err)
		}
		messages = append(messages, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	hasMore := len(messages) > service.TicketMessagePageSize
	if hasMore {
		messages = messages[:service.TicketMessagePageSize]
	}
	slices.Reverse(messages)
	detail := &service.TicketDetail{Ticket: ticket, Messages: messages, HasMore: hasMore}
	if !parallel {
		if err := r.loadMessageAttachments(ctx, messages); err != nil {
			return nil, err
		}
		if actor.Admin {
			requester := &service.TicketRequester{}
			err := r.db.QueryRowContext(ctx, `SELECT id, COALESCE(username, ''), email, balance, status, created_at
				FROM users WHERE id = $1`, ticket.UserID).Scan(&requester.ID, &requester.Username, &requester.Email, &requester.Balance, &requester.Status, &requester.CreatedAt)
			if err != nil {
				return nil, err
			}
			detail.Requester = requester
		}
		if len(messages) > 0 {
			_, err = r.db.ExecContext(ctx, `INSERT INTO support_ticket_views (ticket_id, viewer_id, admin_view, last_seen_id)
				VALUES ($1, $2, $3, $4) ON CONFLICT (ticket_id, viewer_id, admin_view)
				DO UPDATE SET last_seen_id = GREATEST(support_ticket_views.last_seen_id, EXCLUDED.last_seen_id)`, id, actor.UserID, actor.Admin, messages[len(messages)-1].ID)
			if err != nil {
				return nil, err
			}
		}
		r.fillRequesterStats(ctx, detail.Requester)
		return detail, nil
	}

	var (
		requester *service.TicketRequester
		reqStats  ticketRequesterStatsResult
	)
	tasks := make([]func(context.Context) error, 0, 3)
	tasks = append(tasks, func(taskCtx context.Context) error {
		return r.loadMessageAttachments(taskCtx, messages)
	})
	if actor.Admin {
		tasks = append(tasks, func(taskCtx context.Context) error {
			local := &service.TicketRequester{}
			if qErr := r.db.QueryRowContext(taskCtx, `SELECT id, COALESCE(username, ''), email, balance, status, created_at
				FROM users WHERE id = $1`, ticket.UserID).Scan(&local.ID, &local.Username, &local.Email, &local.Balance, &local.Status, &local.CreatedAt); qErr != nil {
				return qErr
			}
			requester = local
			return nil
		})
		if ticket.UserID > 0 {
			now := time.Now()
			tasks = append(tasks, func(taskCtx context.Context) error {
				reqStats = r.loadRequesterStatsWithMode(taskCtx, ticket.UserID, now, true)
				return nil
			})
		}
	}
	if err := runWave7Tasks(ctx, true, tasks...); err != nil {
		return nil, err
	}
	// Record last_seen_id only after all read queries succeed so failed reads
	// never mark messages as seen.
	if len(messages) > 0 {
		if _, err := r.db.ExecContext(ctx, `INSERT INTO support_ticket_views (ticket_id, viewer_id, admin_view, last_seen_id)
			VALUES ($1, $2, $3, $4) ON CONFLICT (ticket_id, viewer_id, admin_view)
			DO UPDATE SET last_seen_id = GREATEST(support_ticket_views.last_seen_id, EXCLUDED.last_seen_id)`, id, actor.UserID, actor.Admin, messages[len(messages)-1].ID); err != nil {
			return nil, err
		}
	}
	if requester != nil {
		applyRequesterStats(requester, reqStats)
		detail.Requester = requester
	}
	return detail, nil
}

func (r *ticketRepository) fillRequesterStats(ctx context.Context, requester *service.TicketRequester) {
	r.fillRequesterStatsAt(ctx, requester, time.Now())
}

func (r *ticketRepository) EmailConversation(ctx context.Context, id, throughMessageID int64) (*service.TicketDetail, error) {
	ticket, err := getTicket(ctx, r.db, service.TicketActor{Admin: true}, id, false)
	if err != nil {
		return nil, err
	}
	rows, err := r.db.QueryContext(ctx, `SELECT m.id, m.ticket_id, m.author_id, m.author_role,
		COALESCE(u.username, ''), m.content, m.kind, m.event_type, m.event_data, m.created_at
		FROM support_ticket_messages m LEFT JOIN users u ON u.id = m.author_id
		WHERE m.ticket_id = $1 AND m.id <= $2 ORDER BY m.id ASC`, id, throughMessageID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	detail := &service.TicketDetail{Ticket: ticket}
	for rows.Next() {
		var message service.TicketMessage
		var data []byte
		if err := rows.Scan(&message.ID, &message.TicketID, &message.AuthorID, &message.AuthorRole, &message.AuthorName, &message.Content, &message.Kind, &message.EventType, &data, &message.CreatedAt); err != nil {
			return nil, err
		}
		if err := json.Unmarshal(data, &message.EventData); err != nil {
			return nil, fmt.Errorf("decode ticket event: %w", err)
		}
		detail.Messages = append(detail.Messages, message)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(detail.Messages) == 0 {
		return nil, service.ErrTicketNotFound
	}
	latest := detail.Messages[len(detail.Messages)-1]
	if latest.ID != throughMessageID || latest.AuthorRole != "admin" || latest.Kind != "reply" {
		return nil, service.ErrTicketNotFound
	}
	if err := r.loadMessageAttachments(ctx, detail.Messages); err != nil {
		return nil, err
	}
	return detail, nil
}

type ticketRequesterStatsResult struct {
	todayTokens            int64
	todayCost              float64
	usageStatsAvailable    bool
	recharged14d           float64
	rechargeStatsAvailable bool
}

func applyRequesterStats(requester *service.TicketRequester, res ticketRequesterStatsResult) {
	if requester == nil {
		return
	}
	requester.TodayTokens = res.todayTokens
	requester.TodayCost = res.todayCost
	requester.UsageStatsAvailable = res.usageStatsAvailable
	requester.Recharged14d = res.recharged14d
	requester.RechargeStatsAvailable = res.rechargeStatsAvailable
}

func (r *ticketRepository) fillRequesterStatsAt(ctx context.Context, requester *service.TicketRequester, now time.Time) {
	if r == nil || r.db == nil || requester == nil || requester.ID <= 0 {
		return
	}
	applyRequesterStats(requester, r.loadRequesterStatsWithMode(ctx, requester.ID, now, canParallelizeWave7SQLDB(r.db)))
}

func (r *ticketRepository) loadRequesterStatsWithMode(ctx context.Context, userID int64, now time.Time, parallel bool) ticketRequesterStatsResult {
	var res ticketRequesterStatsResult
	if r == nil || r.db == nil || userID <= 0 {
		return res
	}
	now = now.In(ticketStatsLocation)
	today := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, ticketStatsLocation)
	_ = runWave7Tasks(ctx, parallel,
		func(taskCtx context.Context) error {
			usageCtx, cancelUsage := context.WithTimeout(taskCtx, 750*time.Millisecond)
			defer cancelUsage()
			var tokens int64
			var cost float64
			err := r.db.QueryRowContext(usageCtx, ticketRequesterHourlySQL, userID, today, now).Scan(&tokens, &cost)
			var pgErr *pq.Error
			if isMissingRelationError(err) || errors.Is(err, sql.ErrNoRows) || (errors.As(err, &pgErr) && pgErr.Code == "42703") {
				err = r.db.QueryRowContext(usageCtx, ticketRequesterUsageSQL, userID, today, now).Scan(&tokens, &cost)
			}
			if err == nil {
				res.todayTokens = tokens
				res.todayCost = cost
				res.usageStatsAvailable = true
			}
			return nil
		},
		func(taskCtx context.Context) error {
			rechargeCtx, cancelRecharge := context.WithTimeout(taskCtx, 750*time.Millisecond)
			defer cancelRecharge()
			var recharged float64
			if err := r.db.QueryRowContext(rechargeCtx, ticketRequesterRechargeSQL, userID, today.AddDate(0, 0, -13), now).Scan(&recharged); err == nil {
				res.recharged14d = recharged
				res.rechargeStatsAvailable = true
			}
			return nil
		},
	)
	return res
}

func (r *ticketRepository) transaction(ctx context.Context, fn func(*sql.Tx) error) error {
	tx, err := r.db.BeginTx(ctx, &sql.TxOptions{Isolation: sql.LevelReadCommitted})
	if err != nil {
		return err
	}
	// Rollback also covers a canceled request or callback panic; after Commit it is a no-op.
	defer func() { _ = tx.Rollback() }()
	if err := fn(tx); err != nil {
		return err
	}
	return tx.Commit()
}

func ticketLockOwner(ctx context.Context, tx *sql.Tx, userID int64) error {
	if _, err := tx.ExecContext(ctx, "INSERT INTO support_ticket_user_locks (user_id) VALUES ($1) ON CONFLICT DO NOTHING", userID); err != nil {
		return err
	}
	var id int64
	return tx.QueryRowContext(ctx, "SELECT user_id FROM support_ticket_user_locks WHERE user_id = $1 FOR UPDATE", userID).Scan(&id)
}

func ticketTakeRate(ctx context.Context, tx *sql.Tx, actor service.TicketActor, action string) error {
	limit := 20
	if actor.Admin {
		limit = 60
	}
	if action == "create" {
		limit = 3
	}
	var count int
	err := tx.QueryRowContext(ctx, `INSERT INTO support_ticket_rate_limits (user_id, action) VALUES ($1, $2)
		ON CONFLICT (user_id, action) DO UPDATE SET
		count = CASE WHEN support_ticket_rate_limits.window_start <= clock_timestamp() - INTERVAL '1 minute' THEN 1 ELSE support_ticket_rate_limits.count + 1 END,
		window_start = CASE WHEN support_ticket_rate_limits.window_start <= clock_timestamp() - INTERVAL '1 minute' THEN clock_timestamp() ELSE support_ticket_rate_limits.window_start END
		WHERE support_ticket_rate_limits.window_start <= clock_timestamp() - INTERVAL '1 minute' OR support_ticket_rate_limits.count < $3
		RETURNING count`, actor.UserID, action, limit).Scan(&count)
	if errors.Is(err, sql.ErrNoRows) {
		return service.ErrTicketRateLimit
	}
	return err
}

func (r *ticketRepository) Create(ctx context.Context, actor service.TicketActor, in service.CreateTicketInput, hash string) (int64, error) {
	var id int64
	err := r.transaction(ctx, func(tx *sql.Tx) error {
		if err := ticketLockOwner(ctx, tx, actor.UserID); err != nil {
			return err
		}
		var originalHash string
		err := tx.QueryRowContext(ctx, "SELECT id, request_hash FROM support_tickets WHERE user_id = $1 AND client_id = $2", actor.UserID, in.ClientID).Scan(&id, &originalHash)
		if err == nil {
			if hash != originalHash {
				return service.ErrTicketClientConflict
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		dailyLimit := service.DefaultTicketDailyLimit
		if in.DailyLimit != nil {
			dailyLimit = *in.DailyLimit
		}
		if dailyLimit > 0 {
			var todayCount int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM support_tickets WHERE user_id = $1
				AND creation_day = (clock_timestamp() AT TIME ZONE 'Asia/Shanghai')::date`, actor.UserID).Scan(&todayCount); err != nil {
				return err
			}
			if todayCount >= dailyLimit {
				return service.TicketDailyLimitError(dailyLimit, todayCount)
			}
		}
		if err := ticketTakeRate(ctx, tx, actor, "create"); err != nil {
			return err
		}
		err = tx.QueryRowContext(ctx, `INSERT INTO support_tickets (user_id, subsite_id, subject, contact, category, priority, client_id, request_hash)
			VALUES ($1, (SELECT subsite_id FROM users WHERE id = $1), $2, $3, $4, $5, $6, $7) RETURNING id`, actor.UserID, in.Subject, in.Contact, in.Category, in.Priority, in.ClientID, hash).Scan(&id)
		if err != nil {
			var conflict *pq.Error
			if errors.As(err, &conflict) && conflict.Code == "23505" && conflict.Constraint == "support_tickets_user_day_unique" {
				return service.TicketDailyLimitError(dailyLimit, dailyLimit)
			}
			return err
		}
		t := &service.Ticket{ID: id, Status: "open", Priority: in.Priority}
		message := &service.TicketMessage{
			AuthorID:      &actor.UserID,
			AuthorRole:    "user",
			Kind:          "reply",
			Content:       in.Content,
			EventData:     ticketRepoAttachmentEventData(len(in.AttachmentIDs) > 0, in.ImageOnly),
			AttachmentIDs: in.AttachmentIDs,
		}
		if err := ticketInsertMessage(ctx, tx, t, message, "", ""); err != nil {
			return err
		}
		return ticketSave(ctx, tx, t)
	})
	return id, err
}

// CreateForUser starts or continues today's ticket for a target user. The daily
// uniqueness rule means an admin cannot open a second ticket on the same day,
// so an existing ticket is reopened and receives the new admin message.
func (r *ticketRepository) CreateForUser(ctx context.Context, actor service.TicketActor, in service.AdminCreateTicketInput) (int64, error) {
	var id int64
	err := r.transaction(ctx, func(tx *sql.Tx) error {
		if err := ticketLockOwner(ctx, tx, in.UserID); err != nil {
			return err
		}
		if err := ticketTakeRate(ctx, tx, actor, "write"); err != nil {
			return err
		}
		err := tx.QueryRowContext(ctx, `SELECT id FROM support_tickets
			WHERE user_id = $1 AND creation_day = (clock_timestamp() AT TIME ZONE 'Asia/Shanghai')::date
			ORDER BY id DESC LIMIT 1 FOR UPDATE`, in.UserID).Scan(&id)
		if err == nil {
			ticket, err := getTicket(ctx, tx, actor, id, true)
			if err != nil {
				return err
			}
			messages := make([]service.TicketMessage, 0, 2)
			if ticket.Status == "closed" {
				messages = append(messages, service.TicketMessage{
					AuthorID: &actor.UserID, AuthorRole: "admin", Kind: "event",
					Content: "状态：已关闭 → 等待用户", EventType: "status_changed",
					EventData: map[string]any{"from": "closed", "to": "waiting_user"},
				})
				ticket.Status = "waiting_user"
			}
			messages = append(messages, service.TicketMessage{
				AuthorID:      &actor.UserID,
				AuthorRole:    "admin",
				Kind:          "reply",
				Content:       in.Content,
				EventData:     ticketRepoAttachmentEventData(len(in.AttachmentIDs) > 0, in.ImageOnly),
				AttachmentIDs: in.AttachmentIDs,
			})
			for i := range messages {
				if err := ticketInsertMessage(ctx, tx, ticket, &messages[i], "", ""); err != nil {
					return err
				}
			}
			return ticketSave(ctx, tx, ticket)
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		err = tx.QueryRowContext(ctx, `INSERT INTO support_tickets
			(user_id, subsite_id, subject, contact, category, priority, status, client_id, request_hash)
			VALUES ($1, (SELECT subsite_id FROM users WHERE id = $1), $2, '', 'other', 'normal', 'waiting_user', $3, '') RETURNING id`,
			in.UserID, in.Subject, uuid.New().String()).Scan(&id)
		if err != nil {
			return err
		}
		ticket := &service.Ticket{ID: id, Status: "waiting_user", Priority: "normal"}
		message := &service.TicketMessage{
			AuthorID:      &actor.UserID,
			AuthorRole:    "admin",
			Kind:          "reply",
			Content:       in.Content,
			EventData:     ticketRepoAttachmentEventData(len(in.AttachmentIDs) > 0, in.ImageOnly),
			AttachmentIDs: in.AttachmentIDs,
		}
		if err := ticketInsertMessage(ctx, tx, ticket, message, "", ""); err != nil {
			return err
		}
		return ticketSave(ctx, tx, ticket)
	})
	return id, err
}

func (r *ticketRepository) Mutate(ctx context.Context, actor service.TicketActor, id int64, clientID, hash string, change func(*service.Ticket) (*service.TicketChange, error)) error {
	return r.transaction(ctx, func(tx *sql.Tx) error {
		ticket, err := getTicket(ctx, tx, actor, id, true)
		if err != nil {
			return err
		}
		if clientID != "" {
			var originalHash string
			err = tx.QueryRowContext(ctx, `SELECT request_hash FROM support_ticket_messages
				WHERE ticket_id = $1 AND author_id = $2 AND author_role = $3 AND client_id = $4`, id, actor.UserID, actor.Role(), clientID).Scan(&originalHash)
			if err == nil {
				if originalHash != hash {
					return service.ErrTicketClientConflict
				}
				return nil
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		plan, err := change(ticket)
		if err != nil {
			return err
		}
		if len(plan.Messages) == 0 {
			return nil
		}
		if err := ticketTakeRate(ctx, tx, actor, "write"); err != nil {
			return err
		}
		for i := range plan.Messages {
			key, fingerprint := "", ""
			if plan.Messages[i].Kind == "reply" {
				key, fingerprint = clientID, hash
			}
			if err := ticketInsertMessage(ctx, tx, plan.Ticket, &plan.Messages[i], key, fingerprint); err != nil {
				return err
			}
		}
		return ticketSave(ctx, tx, plan.Ticket)
	})
}

func ticketInsertMessage(ctx context.Context, tx *sql.Tx, ticket *service.Ticket, m *service.TicketMessage, clientID, hash string) error {
	data := []byte("{}")
	if m.EventData != nil {
		var err error
		data, err = json.Marshal(m.EventData)
		if err != nil {
			return err
		}
	}
	err := tx.QueryRowContext(ctx, `INSERT INTO support_ticket_messages
		(ticket_id, author_id, author_role, content, kind, event_type, event_data, client_id, request_hash)
		VALUES ($1, $2, $3, $4, $5, $6, $7::jsonb, NULLIF($8, '')::uuid, $9) RETURNING id, created_at`,
		ticket.ID, m.AuthorID, m.AuthorRole, m.Content, m.Kind, m.EventType, string(data), clientID, hash).Scan(&m.ID, &m.CreatedAt)
	if err != nil {
		return err
	}
	if len(m.AttachmentIDs) > 0 {
		if m.AuthorID == nil || *m.AuthorID <= 0 {
			return service.ErrTicketAttachmentInvalid
		}
		res, err := tx.ExecContext(ctx, `UPDATE support_ticket_attachments
			SET ticket_id = $1, message_id = $2
			WHERE id = ANY($3) AND uploader_id = $4 AND message_id IS NULL AND ticket_id IS NULL`,
			ticket.ID, m.ID, pq.Array(m.AttachmentIDs), *m.AuthorID)
		if err != nil {
			return err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if affected != int64(len(m.AttachmentIDs)) {
			return service.ErrTicketAttachmentInvalid
		}
	}
	if m.Kind == "reply" {
		if err := queueTicketReplyEmail(ctx, tx, ticket.ID, m.ID); err != nil {
			return err
		}
	}
	ticket.LastMessageID, ticket.LastMessageAt = m.ID, m.CreatedAt
	previewText := m.Content
	if len(m.AttachmentIDs) > 0 {
		imageOnly, _ := m.EventData["image_only"].(bool)
		if !imageOnly {
			previewText = service.TicketImageOnlyContent + " " + previewText
		}
	}
	preview := []rune(previewText)
	if len(preview) > 200 {
		preview = preview[:200]
	}
	ticket.LastMessagePreview = string(preview)
	return nil
}

func ticketRepoAttachmentEventData(hasAttachments, imageOnly bool) map[string]any {
	if !hasAttachments {
		return nil
	}
	data := map[string]any{"has_attachments": true}
	if imageOnly {
		data["image_only"] = true
	}
	return data
}

func ticketMessageHasAttachments(m service.TicketMessage) bool {
	if m.Kind != "reply" || m.EventData == nil {
		return false
	}
	v, _ := m.EventData["has_attachments"].(bool)
	return v
}

func (r *ticketRepository) loadMessageAttachments(ctx context.Context, messages []service.TicketMessage) error {
	messageIDs := make([]int64, 0)
	indexByID := make(map[int64]int)
	for i := range messages {
		if ticketMessageHasAttachments(messages[i]) {
			messageIDs = append(messageIDs, messages[i].ID)
			indexByID[messages[i].ID] = i
		}
	}
	if len(messageIDs) == 0 {
		return nil
	}
	rows, err := r.db.QueryContext(ctx, `SELECT id, ticket_id, message_id, file_name, content_type, size_bytes, width, height, created_at
		FROM support_ticket_attachments
		WHERE message_id = ANY($1)
		ORDER BY id ASC`, pq.Array(messageIDs))
	if err != nil {
		return err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var att service.TicketAttachment
		var ticketID, messageID int64
		if err := rows.Scan(&att.ID, &ticketID, &messageID, &att.FileName, &att.ContentType, &att.SizeBytes, &att.Width, &att.Height, &att.CreatedAt); err != nil {
			return err
		}
		att.TicketID = &ticketID
		att.MessageID = &messageID
		if idx, ok := indexByID[messageID]; ok {
			messages[idx].Attachments = append(messages[idx].Attachments, att)
		}
	}
	return rows.Err()
}

func (r *ticketRepository) UploadAttachment(ctx context.Context, actor service.TicketActor, record service.TicketAttachmentRecord) (*service.TicketAttachment, error) {
	// Run expired-orphan cleanup outside the upload transaction so a pending-cap
	// rollback cannot undo cleanup progress.
	if _, err := r.db.ExecContext(ctx, `DELETE FROM support_ticket_attachments
		WHERE id IN (
			SELECT id FROM support_ticket_attachments
			WHERE message_id IS NULL AND created_at < clock_timestamp() - INTERVAL '24 hours'
			ORDER BY created_at ASC
			LIMIT 50
			FOR UPDATE SKIP LOCKED
		)`); err != nil {
		return nil, err
	}
	var att *service.TicketAttachment
	err := r.transaction(ctx, func(tx *sql.Tx) error {
		if err := ticketTakeRate(ctx, tx, actor, "write"); err != nil {
			return err
		}
		var pending int
		if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM support_ticket_attachments
			WHERE uploader_id = $1 AND message_id IS NULL AND created_at >= clock_timestamp() - INTERVAL '24 hours'`, actor.UserID).Scan(&pending); err != nil {
			return err
		}
		if pending >= service.TicketMaxPendingAttachmentsPerUser {
			return service.ErrTicketRateLimit
		}
		var id int64
		var createdAt time.Time
		if err := tx.QueryRowContext(ctx, `INSERT INTO support_ticket_attachments
			(uploader_id, file_name, content_type, size_bytes, width, height, sha256, data)
			VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
			RETURNING id, created_at`,
			actor.UserID, record.FileName, record.ContentType, record.SizeBytes, record.Width, record.Height, record.SHA256, record.Data).Scan(&id, &createdAt); err != nil {
			return err
		}
		att = &service.TicketAttachment{
			ID:          id,
			FileName:    record.FileName,
			ContentType: record.ContentType,
			SizeBytes:   record.SizeBytes,
			Width:       record.Width,
			Height:      record.Height,
			CreatedAt:   createdAt,
		}
		return nil
	})
	return att, err
}

func (r *ticketRepository) GetAttachment(ctx context.Context, actor service.TicketActor, ticketID, attachmentID int64) (*service.TicketAttachmentContent, error) {
	args := []any{attachmentID, ticketID}
	where := ticketScope(actor, &args)
	var out service.TicketAttachmentContent
	var tid, mid int64
	err := r.db.QueryRowContext(ctx, `SELECT a.id, a.ticket_id, a.message_id, a.file_name, a.content_type, a.size_bytes, a.width, a.height, a.created_at, a.data
		FROM support_ticket_attachments a
		JOIN support_tickets t ON t.id = a.ticket_id
		WHERE a.id = $1 AND a.ticket_id = $2 AND a.message_id IS NOT NULL AND `+where, args...).
		Scan(&out.ID, &tid, &mid, &out.FileName, &out.ContentType, &out.SizeBytes, &out.Width, &out.Height, &out.CreatedAt, &out.Data)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, service.ErrTicketAttachmentNotFound
	}
	if err != nil {
		return nil, err
	}
	out.TicketID = &tid
	out.MessageID = &mid
	return &out, nil
}

func (r *ticketRepository) DeletePendingAttachment(ctx context.Context, actor service.TicketActor, attachmentID int64) error {
	_, err := r.db.ExecContext(ctx, `DELETE FROM support_ticket_attachments
		WHERE id = $1 AND uploader_id = $2 AND message_id IS NULL AND ticket_id IS NULL`,
		attachmentID, actor.UserID)
	return err
}

func ticketSave(ctx context.Context, tx *sql.Tx, t *service.Ticket) error {
	_, err := tx.ExecContext(ctx, `UPDATE support_tickets SET status = $2, priority = $3, assignee_id = $4,
		last_message_id = GREATEST(last_message_id, $5), last_message_preview = $6, last_message_at = GREATEST(last_message_at, $7), updated_at = clock_timestamp() WHERE id = $1`,
		t.ID, t.Status, t.Priority, t.AssigneeID, t.LastMessageID, t.LastMessagePreview, t.LastMessageAt)
	return err
}

func (r *ticketRepository) DeleteAdminMessage(ctx context.Context, actor service.TicketActor, ticketID, messageID int64) (bool, error) {
	if !actor.Admin {
		return false, service.ErrTicketNotFound
	}
	emailCancelled := false
	err := r.transaction(ctx, func(tx *sql.Tx) error {
		var createdAt time.Time
		// Match main-site admin inbox ownership (u.subsite_id IS NULL, not t.subsite_id)
		// so subsite owners' platform tickets can also have admin replies recalled while
		// subsite customer tickets remain strictly isolated.
		if err := tx.QueryRowContext(ctx, `SELECT t.created_at FROM support_tickets t
			LEFT JOIN users u ON u.id = t.user_id
			WHERE t.id = $1 AND u.subsite_id IS NULL FOR UPDATE OF t`, ticketID).Scan(&createdAt); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return service.ErrTicketNotFound
			}
			return err
		}
		res, err := tx.ExecContext(ctx, `DELETE FROM support_ticket_messages
			WHERE id = $1 AND ticket_id = $2 AND author_role = 'admin' AND kind = 'reply'`, messageID, ticketID)
		if err != nil {
			return err
		}
		affected, err := res.RowsAffected()
		if err != nil {
			return err
		}
		if affected == 0 {
			return service.ErrTicketMessageNotFound
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM support_ticket_attachments WHERE ticket_id = $1 AND message_id = $2`, ticketID, messageID); err != nil {
			return err
		}
		outboxRes, err := tx.ExecContext(ctx, `DELETE FROM settings WHERE key = $1`, ticketEmailOutboxPrefix+strconv.FormatInt(messageID, 10))
		if err != nil {
			return err
		}
		if n, _ := outboxRes.RowsAffected(); n > 0 {
			emailCancelled = true
		}

		var lastID int64
		var lastContent string
		var lastAt time.Time
		err = tx.QueryRowContext(ctx, `SELECT id, content, created_at FROM support_ticket_messages
			WHERE ticket_id = $1 ORDER BY id DESC LIMIT 1`, ticketID).Scan(&lastID, &lastContent, &lastAt)
		if errors.Is(err, sql.ErrNoRows) {
			lastID = 0
			lastContent = ""
			lastAt = createdAt
		} else if err != nil {
			return err
		} else {
			var latestReply string
			if replyErr := tx.QueryRowContext(ctx, `SELECT content FROM support_ticket_messages
				WHERE ticket_id = $1 AND kind = 'reply' ORDER BY id DESC LIMIT 1`, ticketID).Scan(&latestReply); replyErr == nil {
				lastContent = latestReply
			} else if !errors.Is(replyErr, sql.ErrNoRows) {
				return replyErr
			}
		}
		runes := []rune(lastContent)
		if len(runes) > 120 {
			lastContent = string(runes[:120])
		}
		_, err = tx.ExecContext(ctx, `UPDATE support_tickets
			SET last_message_id = $2,
				last_message_preview = $3,
				last_message_at = $4,
				admin_read_id = LEAST(admin_read_id, $2),
				user_read_id = LEAST(user_read_id, $2),
				updated_at = clock_timestamp()
			WHERE id = $1`, ticketID, lastID, lastContent, lastAt)
		return err
	})
	if err != nil {
		return false, err
	}
	return emailCancelled, nil
}

func (r *ticketRepository) MarkRead(ctx context.Context, actor service.TicketActor, id, lastID int64) error {
	return r.transaction(ctx, func(tx *sql.Tx) error {
		args := []any{id}
		where := ticketScope(actor, &args)
		var ticketID int64
		err := tx.QueryRowContext(ctx, "SELECT t.id FROM support_tickets t WHERE t.id = $1 AND "+where+" FOR UPDATE", args...).Scan(&ticketID)
		if errors.Is(err, sql.ErrNoRows) {
			return service.ErrTicketNotFound
		}
		if err != nil {
			return err
		}
		var seen bool
		err = tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM support_ticket_views v
			JOIN support_ticket_messages m ON m.ticket_id = v.ticket_id AND m.id = $4
			WHERE v.ticket_id = $1 AND v.viewer_id = $2 AND v.admin_view = $3 AND v.last_seen_id >= $4)`, id, actor.UserID, actor.Admin, lastID).Scan(&seen)
		if err != nil {
			return err
		}
		if !seen {
			return service.ErrTicketReadCursor
		}
		column := "user_read_id"
		if actor.Admin {
			column = "admin_read_id"
		}
		_, err = tx.ExecContext(ctx, "UPDATE support_tickets SET "+column+" = GREATEST("+column+", $2) WHERE id = $1", id, lastID)
		return err
	})
}
