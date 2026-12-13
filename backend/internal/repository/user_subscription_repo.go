package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/group"
	"github.com/Wei-Shaw/sub2api/ent/schema/mixins"
	"github.com/Wei-Shaw/sub2api/ent/user"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"golang.org/x/sync/errgroup"
)

type userSubscriptionRepository struct {
	client *dbent.Client
}

func NewUserSubscriptionRepository(client *dbent.Client) service.UserSubscriptionRepository {
	return &userSubscriptionRepository{client: client}
}

const userSubscriptionColumns = `
	id, user_id, group_id, starts_at, expires_at, status,
	daily_window_start, weekly_window_start, monthly_window_start,
	daily_usage_usd, weekly_usage_usd, monthly_usage_usd,
	assigned_by, assigned_at, notes, created_at, updated_at, deleted_at`

func scanUserSubscriptionRow(rows *sql.Rows, mapDeletedToRevoked bool) (service.UserSubscription, error) {
	var (
		sub        service.UserSubscription
		dailyWin   sql.NullTime
		weeklyWin  sql.NullTime
		monthlyWin sql.NullTime
		assignedBy sql.NullInt64
		notes      sql.NullString
		deletedAt  sql.NullTime
	)
	if err := rows.Scan(
		&sub.ID,
		&sub.UserID,
		&sub.GroupID,
		&sub.StartsAt,
		&sub.ExpiresAt,
		&sub.Status,
		&dailyWin,
		&weeklyWin,
		&monthlyWin,
		&sub.DailyUsageUSD,
		&sub.WeeklyUsageUSD,
		&sub.MonthlyUsageUSD,
		&assignedBy,
		&sub.AssignedAt,
		&notes,
		&sub.CreatedAt,
		&sub.UpdatedAt,
		&deletedAt,
	); err != nil {
		return service.UserSubscription{}, err
	}
	if dailyWin.Valid {
		t := dailyWin.Time
		sub.DailyWindowStart = &t
	}
	if weeklyWin.Valid {
		t := weeklyWin.Time
		sub.WeeklyWindowStart = &t
	}
	if monthlyWin.Valid {
		t := monthlyWin.Time
		sub.MonthlyWindowStart = &t
	}
	if assignedBy.Valid {
		v := assignedBy.Int64
		sub.AssignedBy = &v
	}
	if notes.Valid {
		sub.Notes = notes.String
	}
	if deletedAt.Valid {
		t := deletedAt.Time
		sub.DeletedAt = &t
		if mapDeletedToRevoked {
			sub.Status = service.SubscriptionStatusRevoked
		}
	}
	return sub, nil
}

func queryUserSubscriptionRows(ctx context.Context, q sqlQueryer, mapDeletedToRevoked bool, query string, args ...any) (out []service.UserSubscription, err error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	out = make([]service.UserSubscription, 0)
	for rows.Next() {
		sub, scanErr := scanUserSubscriptionRow(rows, mapDeletedToRevoked)
		if scanErr != nil {
			return nil, scanErr
		}
		out = append(out, sub)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func querySingleUserSubscription(ctx context.Context, q sqlQueryer, mapDeletedToRevoked bool, query string, args ...any) (out *service.UserSubscription, err error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, sql.ErrNoRows
	}
	sub, err := scanUserSubscriptionRow(rows, mapDeletedToRevoked)
	if err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &sub, nil
}

// queryUserSubscriptionsByIDs loads non-deleted user subscriptions by ID.
func queryUserSubscriptionsByIDs(ctx context.Context, q sqlQueryer, ids []int64) (map[int64]*service.UserSubscription, error) {
	out := make(map[int64]*service.UserSubscription)
	uniqueIDs := uniqueInt64s(ids)
	if len(uniqueIDs) == 0 {
		return out, nil
	}
	args := make([]any, len(uniqueIDs))
	for i, id := range uniqueIDs {
		args[i] = id
	}
	subs, err := queryUserSubscriptionRows(
		ctx,
		q,
		true,
		`SELECT `+userSubscriptionColumns+` FROM user_subscriptions WHERE deleted_at IS NULL AND id IN (`+sqlPlaceholders(1, len(uniqueIDs))+`)`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	for i := range subs {
		s := subs[i]
		out[s.ID] = &s
	}
	return out, nil
}

// queryActiveUserSubscriptionsByUserIDs batch-loads non-deleted active subscriptions with groups for user listing.
func queryActiveUserSubscriptionsByUserIDs(ctx context.Context, client *dbent.Client, userIDs []int64) ([]service.UserSubscription, error) {
	if len(userIDs) == 0 {
		return []service.UserSubscription{}, nil
	}
	args := make([]any, 0, len(userIDs)+1)
	for _, id := range userIDs {
		args = append(args, id)
	}
	args = append(args, service.SubscriptionStatusActive)
	subs, err := queryUserSubscriptionRows(
		ctx,
		clientFromContext(ctx, client),
		true,
		fmt.Sprintf(
			`SELECT %s FROM user_subscriptions WHERE deleted_at IS NULL AND user_id IN (%s) AND status = $%d`,
			userSubscriptionColumns, sqlPlaceholders(1, len(userIDs)), len(args),
		),
		args...,
	)
	if err != nil {
		return nil, err
	}
	if err := attachSubscriptionGroups(ctx, clientFromContext(ctx, client), subs, false); err != nil {
		return nil, err
	}
	return subs, nil
}

func (r *userSubscriptionRepository) Create(ctx context.Context, sub *service.UserSubscription) error {
	if sub == nil {
		return service.ErrSubscriptionNilInput
	}

	now := time.Now().UTC()
	startsAt := sub.StartsAt
	if startsAt.IsZero() {
		startsAt = now
	}
	status := sub.Status
	if status == "" {
		status = service.SubscriptionStatusActive
	}
	assignedAt := sub.AssignedAt
	if assignedAt.IsZero() {
		assignedAt = now
	}
	var dailyWin, weeklyWin, monthlyWin, assignedBy any
	if sub.DailyWindowStart != nil {
		dailyWin = *sub.DailyWindowStart
	}
	if sub.WeeklyWindowStart != nil {
		weeklyWin = *sub.WeeklyWindowStart
	}
	if sub.MonthlyWindowStart != nil {
		monthlyWin = *sub.MonthlyWindowStart
	}
	if sub.AssignedBy != nil {
		assignedBy = *sub.AssignedBy
	}

	const query = `
		INSERT INTO user_subscriptions (
			user_id, group_id, starts_at, expires_at, status,
			daily_window_start, weekly_window_start, monthly_window_start,
			daily_usage_usd, weekly_usage_usd, monthly_usage_usd,
			assigned_by, assigned_at, notes, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16)
		RETURNING id, created_at, updated_at`
	err := scanSingleRow(
		ctx,
		clientFromContext(ctx, r.client),
		query,
		[]any{
			sub.UserID,
			sub.GroupID,
			startsAt,
			sub.ExpiresAt,
			status,
			dailyWin,
			weeklyWin,
			monthlyWin,
			sub.DailyUsageUSD,
			sub.WeeklyUsageUSD,
			sub.MonthlyUsageUSD,
			assignedBy,
			assignedAt,
			sub.Notes,
			now,
			now,
		},
		&sub.ID, &sub.CreatedAt, &sub.UpdatedAt,
	)
	return translatePersistenceError(err, nil, service.ErrSubscriptionAlreadyExists)
}

func (r *userSubscriptionRepository) GetByID(ctx context.Context, id int64) (*service.UserSubscription, error) {
	client := clientFromContext(ctx, r.client)
	sub, err := querySingleUserSubscription(
		ctx,
		client,
		true,
		`SELECT `+userSubscriptionColumns+` FROM user_subscriptions WHERE id = $1 AND deleted_at IS NULL`,
		id,
	)
	if err != nil {
		return nil, translatePersistenceError(err, service.ErrSubscriptionNotFound, nil)
	}
	items := []service.UserSubscription{*sub}
	if err := r.attachSubscriptionRelationsWithOptions(ctx, client, items, true, true, true, false); err != nil {
		return nil, err
	}
	return &items[0], nil
}

func (r *userSubscriptionRepository) GetByIDForUpdate(ctx context.Context, id int64) (*service.UserSubscription, error) {
	client := clientFromContext(ctx, r.client)
	query := `SELECT ` + userSubscriptionColumns + ` FROM user_subscriptions WHERE id = $1 AND deleted_at IS NULL`
	if !isSQLiteClient(client) {
		query += ` FOR UPDATE`
	}
	sub, err := querySingleUserSubscription(ctx, client, true, query, id)
	if err != nil {
		return nil, translatePersistenceError(err, service.ErrSubscriptionNotFound, nil)
	}
	return sub, nil
}

func (r *userSubscriptionRepository) GetByIDIncludeDeleted(ctx context.Context, id int64) (*service.UserSubscription, error) {
	client := clientFromContext(ctx, r.client)
	sub, err := querySingleUserSubscription(
		ctx,
		client,
		false,
		`SELECT `+userSubscriptionColumns+` FROM user_subscriptions WHERE id = $1`,
		id,
	)
	if err != nil {
		return nil, translatePersistenceError(err, service.ErrSubscriptionNotFound, nil)
	}
	items := []service.UserSubscription{*sub}
	if err := r.attachSubscriptionRelationsWithOptions(mixins.SkipSoftDelete(ctx), client, items, true, true, true, true); err != nil {
		return nil, err
	}
	return &items[0], nil
}

func (r *userSubscriptionRepository) GetByUserIDAndGroupID(ctx context.Context, userID, groupID int64) (*service.UserSubscription, error) {
	client := clientFromContext(ctx, r.client)
	sub, err := querySingleUserSubscription(
		ctx,
		client,
		true,
		`SELECT `+userSubscriptionColumns+` FROM user_subscriptions WHERE user_id = $1 AND group_id = $2 AND deleted_at IS NULL`,
		userID, groupID,
	)
	if err != nil {
		return nil, translatePersistenceError(err, service.ErrSubscriptionNotFound, nil)
	}
	items := []service.UserSubscription{*sub}
	if err := attachSubscriptionGroups(ctx, client, items, false); err != nil {
		return nil, err
	}
	return &items[0], nil
}

func (r *userSubscriptionRepository) GetActiveByUserIDAndGroupID(ctx context.Context, userID, groupID int64) (*service.UserSubscription, error) {
	client := clientFromContext(ctx, r.client)
	sub, err := querySingleUserSubscription(
		ctx,
		client,
		true,
		`SELECT `+userSubscriptionColumns+` FROM user_subscriptions WHERE user_id = $1 AND group_id = $2 AND status = $3 AND expires_at > $4 AND deleted_at IS NULL`,
		userID, groupID, service.SubscriptionStatusActive, time.Now().UTC(),
	)
	if err != nil {
		return nil, translatePersistenceError(err, service.ErrSubscriptionNotFound, nil)
	}
	items := []service.UserSubscription{*sub}
	if err := attachSubscriptionGroups(ctx, client, items, false); err != nil {
		return nil, err
	}
	return &items[0], nil
}

func (r *userSubscriptionRepository) Update(ctx context.Context, sub *service.UserSubscription) error {
	if sub == nil {
		return service.ErrSubscriptionNilInput
	}
	var dailyWin, weeklyWin, monthlyWin, assignedBy any
	if sub.DailyWindowStart != nil {
		dailyWin = *sub.DailyWindowStart
	}
	if sub.WeeklyWindowStart != nil {
		weeklyWin = *sub.WeeklyWindowStart
	}
	if sub.MonthlyWindowStart != nil {
		monthlyWin = *sub.MonthlyWindowStart
	}
	if sub.AssignedBy != nil {
		assignedBy = *sub.AssignedBy
	}
	now := time.Now().UTC()
	const query = `
		UPDATE user_subscriptions
		SET user_id = $2,
		    group_id = $3,
		    starts_at = $4,
		    expires_at = $5,
		    status = $6,
		    daily_window_start = $7,
		    weekly_window_start = $8,
		    monthly_window_start = $9,
		    daily_usage_usd = $10,
		    weekly_usage_usd = $11,
		    monthly_usage_usd = $12,
		    assigned_by = $13,
		    assigned_at = $14,
		    notes = $15,
		    updated_at = $16
		WHERE id = $1 AND deleted_at IS NULL
		RETURNING created_at, updated_at`
	err := scanSingleRow(
		ctx,
		clientFromContext(ctx, r.client),
		query,
		[]any{
			sub.ID,
			sub.UserID,
			sub.GroupID,
			sub.StartsAt,
			sub.ExpiresAt,
			sub.Status,
			dailyWin,
			weeklyWin,
			monthlyWin,
			sub.DailyUsageUSD,
			sub.WeeklyUsageUSD,
			sub.MonthlyUsageUSD,
			assignedBy,
			sub.AssignedAt,
			sub.Notes,
			now,
		},
		&sub.CreatedAt, &sub.UpdatedAt,
	)
	return translatePersistenceError(err, service.ErrSubscriptionNotFound, service.ErrSubscriptionAlreadyExists)
}

func (r *userSubscriptionRepository) Delete(ctx context.Context, id int64) error {
	// Match GORM/SoftDelete semantics: deleting a missing row is not an error.
	_, err := clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`UPDATE user_subscriptions SET deleted_at = $1 WHERE id = $2 AND deleted_at IS NULL`,
		time.Now().UTC(), id,
	)
	return err
}

func (r *userSubscriptionRepository) Restore(ctx context.Context, subscriptionID int64, restoredStatus string) (*service.UserSubscription, error) {
	client := clientFromContext(ctx, r.client)
	var restoredID int64
	err := scanSingleRow(
		ctx,
		client,
		`UPDATE user_subscriptions SET status = $2, deleted_at = NULL, updated_at = $3 WHERE id = $1 RETURNING id`,
		[]any{subscriptionID, restoredStatus, time.Now().UTC()},
		&restoredID,
	)
	if err != nil {
		return nil, translatePersistenceError(err, service.ErrSubscriptionNotFound, service.ErrSubscriptionRestoreConflict)
	}
	return r.GetByID(ctx, subscriptionID)
}

func (r *userSubscriptionRepository) ListByUserID(ctx context.Context, userID int64) ([]service.UserSubscription, error) {
	client := clientFromContext(ctx, r.client)
	subs, err := queryUserSubscriptionRows(
		ctx,
		client,
		true,
		`SELECT `+userSubscriptionColumns+` FROM user_subscriptions WHERE user_id = $1 AND deleted_at IS NULL ORDER BY created_at DESC, id DESC`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	if err := attachSubscriptionGroups(ctx, client, subs, false); err != nil {
		return nil, err
	}
	return subs, nil
}

func (r *userSubscriptionRepository) ListActiveByUserID(ctx context.Context, userID int64) ([]service.UserSubscription, error) {
	client := clientFromContext(ctx, r.client)
	subs, err := queryUserSubscriptionRows(
		ctx,
		client,
		true,
		`SELECT `+userSubscriptionColumns+` FROM user_subscriptions WHERE user_id = $1 AND status = $2 AND expires_at > $3 AND deleted_at IS NULL ORDER BY created_at DESC, id DESC`,
		userID, service.SubscriptionStatusActive, time.Now().UTC(),
	)
	if err != nil {
		return nil, err
	}
	if err := attachSubscriptionGroups(ctx, client, subs, false); err != nil {
		return nil, err
	}
	return subs, nil
}

// ListActiveGroupIDsByUserIDs batch-loads active subscription group IDs for a
// slice of users in one lightweight query without joining groups.
func (r *userSubscriptionRepository) ListActiveGroupIDsByUserIDs(ctx context.Context, userIDs []int64) (out map[int64]map[int64]struct{}, err error) {
	out = make(map[int64]map[int64]struct{}, len(userIDs))
	if len(userIDs) == 0 {
		return out, nil
	}
	args := make([]any, 0, len(userIDs)+2)
	for _, id := range userIDs {
		args = append(args, id)
	}
	args = append(args, service.SubscriptionStatusActive, time.Now().UTC())
	query := fmt.Sprintf(
		`SELECT user_id, group_id FROM user_subscriptions WHERE user_id IN (%s) AND status = $%d AND expires_at > $%d AND deleted_at IS NULL`,
		sqlPlaceholders(1, len(userIDs)), len(userIDs)+1, len(userIDs)+2,
	)
	rows, err := clientFromContext(ctx, r.client).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()
	for rows.Next() {
		var uid, gid int64
		if scanErr := rows.Scan(&uid, &gid); scanErr != nil {
			return nil, scanErr
		}
		set := out[uid]
		if set == nil {
			set = make(map[int64]struct{})
			out[uid] = set
		}
		set[gid] = struct{}{}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *userSubscriptionRepository) ListByGroupID(ctx context.Context, groupID int64, params pagination.PaginationParams) ([]service.UserSubscription, *pagination.PaginationResult, error) {
	client := clientFromContext(ctx, r.client)
	if client == nil {
		return nil, nil, errors.New("user subscription repository is not initialized")
	}
	countQuery := `SELECT COUNT(*) FROM user_subscriptions WHERE group_id = $1 AND deleted_at IS NULL`
	listQuery := `SELECT ` + userSubscriptionColumns + ` FROM user_subscriptions WHERE group_id = $1 AND deleted_at IS NULL ORDER BY created_at DESC, id DESC LIMIT $2 OFFSET $3`

	var (
		total int64
		subs  []service.UserSubscription
		err   error
	)
	if !canParallelizeEntClient(ctx, client) {
		if err = scanSingleRow(ctx, client, countQuery, []any{groupID}, &total); err != nil {
			return nil, nil, err
		}
		subs, err = queryUserSubscriptionRows(ctx, client, true, listQuery, groupID, params.Limit(), params.Offset())
		if err != nil {
			return nil, nil, err
		}
	} else {
		g, gctx := errgroup.WithContext(ctx)
		g.Go(func() error {
			return scanSingleRow(gctx, client, countQuery, []any{groupID}, &total)
		})
		g.Go(func() error {
			var listErr error
			subs, listErr = queryUserSubscriptionRows(gctx, client, true, listQuery, groupID, params.Limit(), params.Offset())
			return listErr
		})
		if err = g.Wait(); err != nil {
			return nil, nil, err
		}
	}

	if err := r.attachSubscriptionRelationsWithOptions(ctx, client, subs, true, true, false, false); err != nil {
		return nil, nil, err
	}
	return subs, paginationResultFromTotal(total, params), nil
}

func (r *userSubscriptionRepository) List(ctx context.Context, params pagination.PaginationParams, userID, groupID *int64, status, platform, sortBy, sortOrder string) ([]service.UserSubscription, *pagination.PaginationResult, error) {
	client := clientFromContext(ctx, r.client)
	if client == nil {
		return nil, nil, errors.New("user subscription repository is not initialized")
	}

	includeSoftDeleted := status == "" || status == service.SubscriptionStatusRevoked
	whereParts := make([]string, 0, 6)
	baseArgs := make([]any, 0, 6)
	if !includeSoftDeleted {
		whereParts = append(whereParts, `us.deleted_at IS NULL`)
	}
	if userID != nil {
		baseArgs = append(baseArgs, *userID)
		whereParts = append(whereParts, fmt.Sprintf(`us.user_id = $%d`, len(baseArgs)))
	}
	if groupID != nil {
		baseArgs = append(baseArgs, *groupID)
		whereParts = append(whereParts, fmt.Sprintf(`us.group_id = $%d`, len(baseArgs)))
	}
	if platform != "" {
		baseArgs = append(baseArgs, platform)
		whereParts = append(whereParts, fmt.Sprintf(
			`EXISTS (SELECT 1 FROM groups g WHERE g.id = us.group_id AND g.platform = $%d AND g.deleted_at IS NULL)`,
			len(baseArgs),
		))
	}

	// Status filtering with real-time expiration check
	now := time.Now().UTC()
	switch status {
	case service.SubscriptionStatusActive:
		baseArgs = append(baseArgs, service.SubscriptionStatusActive, now)
		whereParts = append(whereParts, fmt.Sprintf(`us.status = $%d AND us.expires_at > $%d`, len(baseArgs)-1, len(baseArgs)))
	case service.SubscriptionStatusExpired:
		baseArgs = append(baseArgs, service.SubscriptionStatusExpired, service.SubscriptionStatusActive, now)
		whereParts = append(whereParts, fmt.Sprintf(
			`(us.status = $%d OR (us.status = $%d AND us.expires_at <= $%d))`,
			len(baseArgs)-2, len(baseArgs)-1, len(baseArgs),
		))
	case service.SubscriptionStatusRevoked:
		// Revoked is a DTO/API display state backed by user_subscriptions.deleted_at.
		whereParts = append(whereParts, `us.deleted_at IS NOT NULL`)
	case "":
		// No filter; admin "all status" includes revoked history.
	default:
		baseArgs = append(baseArgs, status)
		whereParts = append(whereParts, fmt.Sprintf(`us.status = $%d`, len(baseArgs)))
	}

	whereClause := ""
	if len(whereParts) > 0 {
		whereClause = " WHERE " + strings.Join(whereParts, " AND ")
	}

	var field string
	switch sortBy {
	case "expires_at":
		field = "us.expires_at"
	case "status":
		field = "us.status"
	default:
		field = "us.created_at"
	}
	dir := "DESC"
	if sortOrder == "asc" && sortBy != "" {
		dir = "ASC"
	}
	orderClause := fmt.Sprintf(` ORDER BY %s %s, us.id %s`, field, dir, dir)

	countQuery := `SELECT COUNT(*) FROM user_subscriptions us` + whereClause
	listArgs := append(append([]any(nil), baseArgs...), params.Limit(), params.Offset())
	listQuery := fmt.Sprintf(
		`SELECT %s FROM user_subscriptions us%s%s LIMIT $%d OFFSET $%d`,
		prefixedUserSubscriptionColumns, whereClause, orderClause, len(baseArgs)+1, len(baseArgs)+2,
	)

	var (
		total int64
		subs  []service.UserSubscription
		err   error
	)
	if !canParallelizeEntClient(ctx, client) {
		if err = scanSingleRow(ctx, client, countQuery, baseArgs, &total); err != nil {
			return nil, nil, err
		}
		subs, err = queryUserSubscriptionRows(ctx, client, true, listQuery, listArgs...)
		if err != nil {
			return nil, nil, err
		}
	} else {
		g, gctx := errgroup.WithContext(ctx)
		g.Go(func() error {
			return scanSingleRow(gctx, client, countQuery, baseArgs, &total)
		})
		g.Go(func() error {
			var listErr error
			subs, listErr = queryUserSubscriptionRows(gctx, client, true, listQuery, listArgs...)
			return listErr
		})
		if err = g.Wait(); err != nil {
			return nil, nil, err
		}
	}

	if err := r.attachSubscriptionRelationsWithOptions(ctx, client, subs, true, true, true, true); err != nil {
		return nil, nil, err
	}

	return subs, paginationResultFromTotal(total, params), nil
}

const prefixedUserSubscriptionColumns = `
	us.id, us.user_id, us.group_id, us.starts_at, us.expires_at, us.status,
	us.daily_window_start, us.weekly_window_start, us.monthly_window_start,
	us.daily_usage_usd, us.weekly_usage_usd, us.monthly_usage_usd,
	us.assigned_by, us.assigned_at, us.notes, us.created_at, us.updated_at, us.deleted_at`

func (r *userSubscriptionRepository) ExistsByUserIDAndGroupID(ctx context.Context, userID, groupID int64) (bool, error) {
	var marker int
	err := scanSingleRow(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT 1 FROM user_subscriptions WHERE user_id = $1 AND group_id = $2 AND deleted_at IS NULL LIMIT 1`,
		[]any{userID, groupID},
		&marker,
	)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return false, err
}

func (r *userSubscriptionRepository) ExistsActiveByUserIDAndGroupID(ctx context.Context, userID, groupID int64) (bool, error) {
	return r.ExistsByUserIDAndGroupID(ctx, userID, groupID)
}

func (r *userSubscriptionRepository) ExtendExpiry(ctx context.Context, subscriptionID int64, newExpiresAt time.Time) error {
	return r.execSingleSubscriptionUpdate(
		ctx,
		`UPDATE user_subscriptions SET expires_at = $2, updated_at = $3 WHERE id = $1 AND deleted_at IS NULL`,
		subscriptionID, newExpiresAt, time.Now().UTC(),
	)
}

func (r *userSubscriptionRepository) UpdateStatus(ctx context.Context, subscriptionID int64, status string) error {
	return r.execSingleSubscriptionUpdate(
		ctx,
		`UPDATE user_subscriptions SET status = $2, updated_at = $3 WHERE id = $1 AND deleted_at IS NULL`,
		subscriptionID, status, time.Now().UTC(),
	)
}

func (r *userSubscriptionRepository) UpdateNotes(ctx context.Context, subscriptionID int64, notes string) error {
	return r.execSingleSubscriptionUpdate(
		ctx,
		`UPDATE user_subscriptions SET notes = $2, updated_at = $3 WHERE id = $1 AND deleted_at IS NULL`,
		subscriptionID, notes, time.Now().UTC(),
	)
}

func (r *userSubscriptionRepository) execSingleSubscriptionUpdate(ctx context.Context, query string, args ...any) error {
	res, err := clientFromContext(ctx, r.client).ExecContext(ctx, query, args...)
	if err != nil {
		return translatePersistenceError(err, service.ErrSubscriptionNotFound, nil)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrSubscriptionNotFound
	}
	return nil
}

func (r *userSubscriptionRepository) ActivateWindows(ctx context.Context, id int64, dailyStart, periodicStart time.Time) error {
	client := clientFromContext(ctx, r.client)
	res, err := client.ExecContext(
		ctx,
		`UPDATE user_subscriptions
		 SET daily_window_start = $2, weekly_window_start = $3, monthly_window_start = $4, updated_at = $5
		 WHERE id = $1 AND deleted_at IS NULL
		   AND daily_window_start IS NULL AND weekly_window_start IS NULL AND monthly_window_start IS NULL`,
		id, dailyStart, periodicStart, periodicStart, time.Now().UTC(),
	)
	var affected int64
	if err == nil {
		affected, err = res.RowsAffected()
	}
	return r.translateConditionalWindowReset(ctx, client, id, int(affected), err)
}

func (r *userSubscriptionRepository) ResetUsageWindows(ctx context.Context, id int64, resetDaily, resetWeekly, resetMonthly bool, dailyStart, periodicStart time.Time) error {
	setClauses := make([]string, 0, 7)
	args := []any{id}
	if resetDaily {
		args = append(args, dailyStart)
		setClauses = append(setClauses, fmt.Sprintf(`daily_usage_usd = 0, daily_window_start = $%d`, len(args)))
	}
	if resetWeekly {
		args = append(args, periodicStart)
		setClauses = append(setClauses, fmt.Sprintf(`weekly_usage_usd = 0, weekly_window_start = $%d`, len(args)))
	}
	if resetMonthly {
		args = append(args, periodicStart)
		setClauses = append(setClauses, fmt.Sprintf(`monthly_usage_usd = 0, monthly_window_start = $%d`, len(args)))
	}
	args = append(args, time.Now().UTC())
	setClauses = append(setClauses, fmt.Sprintf(`updated_at = $%d`, len(args)))
	return r.execSingleSubscriptionUpdate(
		ctx,
		`UPDATE user_subscriptions SET `+strings.Join(setClauses, ", ")+` WHERE id = $1 AND deleted_at IS NULL`,
		args...,
	)
}

func (r *userSubscriptionRepository) ResetDailyUsage(ctx context.Context, id int64, expectedWindowStart *time.Time, newWindowStart time.Time) error {
	return r.resetWindowUsage(ctx, id, "daily_usage_usd", "daily_window_start", expectedWindowStart, newWindowStart)
}

func (r *userSubscriptionRepository) ResetWeeklyUsage(ctx context.Context, id int64, expectedWindowStart *time.Time, newWindowStart time.Time) error {
	return r.resetWindowUsage(ctx, id, "weekly_usage_usd", "weekly_window_start", expectedWindowStart, newWindowStart)
}

func (r *userSubscriptionRepository) ResetMonthlyUsage(ctx context.Context, id int64, expectedWindowStart *time.Time, newWindowStart time.Time) error {
	return r.resetWindowUsage(ctx, id, "monthly_usage_usd", "monthly_window_start", expectedWindowStart, newWindowStart)
}

func (r *userSubscriptionRepository) resetWindowUsage(ctx context.Context, id int64, usageCol, windowCol string, expectedWindowStart *time.Time, newWindowStart time.Time) error {
	client := clientFromContext(ctx, r.client)
	now := time.Now().UTC()
	var (
		res sql.Result
		err error
	)
	if expectedWindowStart == nil {
		res, err = client.ExecContext(
			ctx,
			fmt.Sprintf(
				`UPDATE user_subscriptions SET %s = 0, %s = $2, updated_at = $3 WHERE id = $1 AND deleted_at IS NULL AND %s IS NULL`,
				usageCol, windowCol, windowCol,
			),
			id, newWindowStart, now,
		)
	} else {
		res, err = client.ExecContext(
			ctx,
			fmt.Sprintf(
				`UPDATE user_subscriptions SET %s = 0, %s = $2, updated_at = $3 WHERE id = $1 AND deleted_at IS NULL AND %s = $4`,
				usageCol, windowCol, windowCol,
			),
			id, newWindowStart, now, *expectedWindowStart,
		)
	}
	var affected int64
	if err == nil {
		affected, err = res.RowsAffected()
	}
	return r.translateConditionalWindowReset(ctx, client, id, int(affected), err)
}

func (r *userSubscriptionRepository) translateConditionalWindowReset(ctx context.Context, client *dbent.Client, id int64, affected int, err error) error {
	if err != nil {
		return translatePersistenceError(err, service.ErrSubscriptionNotFound, nil)
	}
	if affected > 0 {
		return nil
	}

	// A stale reset is an expected no-op: another request already advanced the
	// window. Preserve not-found semantics for callers that target a missing row.
	var marker int
	existErr := scanSingleRow(
		ctx,
		client,
		`SELECT 1 FROM user_subscriptions WHERE id = $1 AND deleted_at IS NULL LIMIT 1`,
		[]any{id},
		&marker,
	)
	if existErr != nil {
		if errors.Is(existErr, sql.ErrNoRows) {
			return service.ErrSubscriptionNotFound
		}
		return translatePersistenceError(existErr, service.ErrSubscriptionNotFound, nil)
	}
	return nil
}

// IncrementUsage 原子性地累加订阅用量。
// 限额检查已在请求前由 BillingCacheService.CheckBillingEligibility 完成，
// 此处仅负责记录实际消费，确保消费数据的完整性。
func (r *userSubscriptionRepository) IncrementUsage(ctx context.Context, id int64, costUSD float64) error {
	const updateSQL = `
		UPDATE user_subscriptions
		SET
			daily_usage_usd = daily_usage_usd + $1,
			weekly_usage_usd = weekly_usage_usd + $1,
			monthly_usage_usd = monthly_usage_usd + $1,
			updated_at = $2
		WHERE id = $3
			AND deleted_at IS NULL
			AND EXISTS (
				SELECT 1 FROM groups g
				WHERE g.id = user_subscriptions.group_id
					AND g.deleted_at IS NULL
			)
	`

	client := clientFromContext(ctx, r.client)
	result, err := client.ExecContext(ctx, updateSQL, costUSD, time.Now().UTC(), id)
	if err != nil {
		return err
	}

	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}

	if affected > 0 {
		return nil
	}

	// affected == 0：订阅不存在或已删除
	return service.ErrSubscriptionNotFound
}

func (r *userSubscriptionRepository) BatchUpdateExpiredStatus(ctx context.Context) (int64, error) {
	now := time.Now().UTC()
	res, err := clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`UPDATE user_subscriptions SET status = $1, updated_at = $2 WHERE status = $3 AND expires_at <= $4 AND deleted_at IS NULL`,
		service.SubscriptionStatusExpired, now, service.SubscriptionStatusActive, now,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

// Extra repository helpers (currently used only by integration tests).

func (r *userSubscriptionRepository) ListExpired(ctx context.Context) ([]service.UserSubscription, error) {
	return queryUserSubscriptionRows(
		ctx,
		clientFromContext(ctx, r.client),
		true,
		`SELECT `+userSubscriptionColumns+` FROM user_subscriptions WHERE status = $1 AND expires_at <= $2 AND deleted_at IS NULL`,
		service.SubscriptionStatusActive, time.Now().UTC(),
	)
}

func (r *userSubscriptionRepository) CountByGroupID(ctx context.Context, groupID int64) (int64, error) {
	var count int64
	err := scanSingleRow(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT COUNT(*) FROM user_subscriptions WHERE group_id = $1 AND deleted_at IS NULL`,
		[]any{groupID},
		&count,
	)
	return count, err
}

func (r *userSubscriptionRepository) CountActiveByGroupID(ctx context.Context, groupID int64) (int64, error) {
	var count int64
	err := scanSingleRow(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT COUNT(*) FROM user_subscriptions WHERE group_id = $1 AND status = $2 AND expires_at > $3 AND deleted_at IS NULL`,
		[]any{groupID, service.SubscriptionStatusActive, time.Now().UTC()},
		&count,
	)
	return count, err
}

func (r *userSubscriptionRepository) DeleteByGroupID(ctx context.Context, groupID int64) (int64, error) {
	res, err := clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`UPDATE user_subscriptions SET deleted_at = $1 WHERE group_id = $2 AND deleted_at IS NULL`,
		time.Now().UTC(), groupID,
	)
	if err != nil {
		return 0, err
	}
	return res.RowsAffected()
}

func attachSubscriptionGroups(ctx context.Context, client *dbent.Client, subs []service.UserSubscription, includeDeletedGroups bool) error {
	if len(subs) == 0 {
		return nil
	}
	groupIDs := make([]int64, 0, len(subs))
	for i := range subs {
		groupIDs = append(groupIDs, subs[i].GroupID)
	}
	groupCtx := ctx
	if includeDeletedGroups {
		groupCtx = mixins.SkipSoftDelete(ctx)
	}
	groups, err := client.Group.Query().Where(group.IDIn(uniqueInt64s(groupIDs)...)).All(groupCtx)
	if err != nil {
		return err
	}
	groupByID := make(map[int64]*service.Group, len(groups))
	for _, g := range groups {
		groupByID[g.ID] = groupEntityToService(g)
	}
	for i := range subs {
		subs[i].Group = groupByID[subs[i].GroupID]
	}
	return nil
}

func (r *userSubscriptionRepository) attachSubscriptionRelationsWithOptions(
	ctx context.Context,
	client *dbent.Client,
	subs []service.UserSubscription,
	withUsers, withGroups, withAssignedBy, includeDeletedGroups bool,
) error {
	if len(subs) == 0 {
		return nil
	}

	if withUsers || withAssignedBy {
		userIDs := make([]int64, 0, len(subs)*2)
		for i := range subs {
			if withUsers {
				userIDs = append(userIDs, subs[i].UserID)
			}
			if withAssignedBy && subs[i].AssignedBy != nil {
				userIDs = append(userIDs, *subs[i].AssignedBy)
			}
		}
		userIDs = uniqueInt64s(userIDs)
		if len(userIDs) > 0 {
			users, err := client.User.Query().Where(user.IDIn(userIDs...)).All(ctx)
			if err != nil {
				return err
			}
			userByID := make(map[int64]*service.User, len(users))
			for _, u := range users {
				userByID[u.ID] = userEntityToService(u)
			}
			for i := range subs {
				if withUsers {
					subs[i].User = userByID[subs[i].UserID]
				}
				if withAssignedBy && subs[i].AssignedBy != nil {
					subs[i].AssignedByUser = userByID[*subs[i].AssignedBy]
				}
			}
		}
	}

	if withGroups {
		if err := attachSubscriptionGroups(ctx, client, subs, includeDeletedGroups); err != nil {
			return err
		}
	}
	return nil
}

func uniqueInt64s(values []int64) []int64 {
	seen := make(map[int64]struct{}, len(values))
	out := make([]int64, 0, len(values))
	for _, v := range values {
		if _, ok := seen[v]; ok {
			continue
		}
		seen[v] = struct{}{}
		out = append(out, v)
	}
	return out
}
