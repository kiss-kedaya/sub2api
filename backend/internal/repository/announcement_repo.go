package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type announcementRepository struct {
	client *dbent.Client
}

func NewAnnouncementRepository(client *dbent.Client) service.AnnouncementRepository {
	return &announcementRepository{client: client}
}

const announcementColumns = `
	id, title, content, status, notify_mode, targeting,
	starts_at, ends_at, created_by, updated_by, subsite_id,
	show_on_subsites, created_at, updated_at`

func (r *announcementRepository) Create(ctx context.Context, a *service.Announcement) error {
	targetingRaw, err := json.Marshal(a.Targeting)
	if err != nil {
		return err
	}
	var subsiteID any
	if a.SubsiteID != nil && *a.SubsiteID > 0 {
		subsiteID = *a.SubsiteID
	}
	now := time.Now().UTC()
	const query = `
		INSERT INTO announcements (
			title, content, status, notify_mode, targeting,
			starts_at, ends_at, created_by, updated_by, subsite_id,
			show_on_subsites, created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
		RETURNING id, created_at, updated_at`

	return scanSingleRow(ctx, clientFromContext(ctx, r.client), query, []any{
		a.Title,
		a.Content,
		a.Status,
		a.NotifyMode,
		string(targetingRaw),
		a.StartsAt,
		a.EndsAt,
		a.CreatedBy,
		a.UpdatedBy,
		subsiteID,
		a.ShowOnSubsites,
		now,
		now,
	}, &a.ID, &a.CreatedAt, &a.UpdatedAt)
}

func (r *announcementRepository) GetByID(ctx context.Context, id int64) (*service.Announcement, error) {
	rows, err := clientFromContext(ctx, r.client).QueryContext(
		ctx,
		`SELECT `+announcementColumns+` FROM announcements WHERE id = $1`,
		id,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, translatePersistenceError(sql.ErrNoRows, service.ErrAnnouncementNotFound, nil)
	}
	item, err := scanAnnouncementRow(rows)
	if err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return &item, nil
}

func (r *announcementRepository) Update(ctx context.Context, a *service.Announcement) error {
	targetingRaw, err := json.Marshal(a.Targeting)
	if err != nil {
		return err
	}
	var subsiteID any
	if a.SubsiteID != nil && *a.SubsiteID > 0 {
		subsiteID = *a.SubsiteID
	}
	now := time.Now().UTC()
	const query = `
		UPDATE announcements
		SET title = $2,
		    content = $3,
		    status = $4,
		    notify_mode = $5,
		    targeting = $6,
		    starts_at = $7,
		    ends_at = $8,
		    created_by = $9,
		    updated_by = $10,
		    subsite_id = $11,
		    show_on_subsites = $12,
		    updated_at = $13
		WHERE id = $1
		RETURNING updated_at`

	err = scanSingleRow(ctx, clientFromContext(ctx, r.client), query, []any{
		a.ID,
		a.Title,
		a.Content,
		a.Status,
		a.NotifyMode,
		string(targetingRaw),
		a.StartsAt,
		a.EndsAt,
		a.CreatedBy,
		a.UpdatedBy,
		subsiteID,
		a.ShowOnSubsites,
		now,
	}, &a.UpdatedAt)
	if err != nil {
		return translatePersistenceError(err, service.ErrAnnouncementNotFound, nil)
	}
	return nil
}

func (r *announcementRepository) Delete(ctx context.Context, id int64) error {
	_, err := clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`DELETE FROM announcements WHERE id = $1`,
		id,
	)
	return err
}

func (r *announcementRepository) List(
	ctx context.Context,
	params pagination.PaginationParams,
	filters service.AnnouncementListFilters,
) ([]service.Announcement, *pagination.PaginationResult, error) {
	whereParts := make([]string, 0, 4)
	baseArgs := make([]any, 0, 4)
	if filters.Status != "" {
		baseArgs = append(baseArgs, filters.Status)
		whereParts = append(whereParts, fmt.Sprintf("status = $%d", len(baseArgs)))
	}
	if filters.SubsiteID != nil && *filters.SubsiteID > 0 {
		baseArgs = append(baseArgs, *filters.SubsiteID)
		whereParts = append(whereParts, fmt.Sprintf("subsite_id = $%d", len(baseArgs)))
	} else if filters.MainOnly {
		whereParts = append(whereParts, "subsite_id IS NULL")
	}
	if filters.Search != "" {
		pattern := "%" + escapeLikePattern(filters.Search) + "%"
		baseArgs = append(baseArgs, pattern)
		idx := len(baseArgs)
		whereParts = append(whereParts, fmt.Sprintf(`(LOWER(title) LIKE LOWER($%d) ESCAPE '\' OR LOWER(content) LIKE LOWER($%d) ESCAPE '\')`, idx, idx))
	}
	whereSQL := ""
	if len(whereParts) > 0 {
		whereSQL = " WHERE " + strings.Join(whereParts, " AND ")
	}

	var (
		total int64
		items []service.Announcement
	)
	if err := runWave7Tasks(ctx, canParallelizeWave6EntClient(ctx, r.client),
		func(taskCtx context.Context) error {
			return scanSingleRow(taskCtx, clientFromContext(taskCtx, r.client), "SELECT COUNT(*) FROM announcements"+whereSQL, baseArgs, &total)
		},
		func(taskCtx context.Context) error {
			listArgs := append(append([]any(nil), baseArgs...), params.Limit(), params.Offset())
			listQuery := fmt.Sprintf(
				"SELECT %s FROM announcements%s ORDER BY %s LIMIT $%d OFFSET $%d",
				announcementColumns,
				whereSQL,
				announcementListOrderSQL(params),
				len(baseArgs)+1,
				len(baseArgs)+2,
			)
			rows, err := clientFromContext(taskCtx, r.client).QueryContext(taskCtx, listQuery, listArgs...)
			if err != nil {
				return err
			}
			defer func() { _ = rows.Close() }()

			loaded := make([]service.Announcement, 0)
			for rows.Next() {
				item, err := scanAnnouncementRow(rows)
				if err != nil {
					return err
				}
				loaded = append(loaded, item)
			}
			if err := rows.Err(); err != nil {
				return err
			}
			items = loaded
			return nil
		},
	); err != nil {
		return nil, nil, err
	}

	return items, paginationResultFromTotal(total, params), nil
}

func announcementListOrder(params pagination.PaginationParams) (string, string) {
	sortBy := strings.ToLower(strings.TrimSpace(params.SortBy))
	sortOrder := params.NormalizedSortOrder(pagination.SortOrderDesc)

	switch sortBy {
	case "title":
		return "title", sortOrder
	case "status":
		return "status", sortOrder
	case "notify_mode":
		return "notify_mode", sortOrder
	case "starts_at":
		return "starts_at", sortOrder
	case "ends_at":
		return "ends_at", sortOrder
	case "id":
		return "id", sortOrder
	case "", "created_at":
		return "created_at", sortOrder
	default:
		return "created_at", pagination.SortOrderDesc
	}
}

func announcementListOrderSQL(params pagination.PaginationParams) string {
	field, sortOrder := announcementListOrder(params)
	dir := "DESC"
	if sortOrder == pagination.SortOrderAsc {
		dir = "ASC"
	}
	if field == "id" {
		return "id " + dir
	}
	return fmt.Sprintf("%s %s, id %s", field, dir, dir)
}

func (r *announcementRepository) ListActive(ctx context.Context, now time.Time) ([]service.Announcement, error) {
	return r.ListActiveForScope(ctx, now, service.AnnouncementActiveScope{})
}

func (r *announcementRepository) ListActiveForScope(ctx context.Context, now time.Time, scope service.AnnouncementActiveScope) ([]service.Announcement, error) {
	args := []any{service.AnnouncementStatusActive, now}
	where := "status = $1 AND (starts_at IS NULL OR starts_at <= $2) AND (ends_at IS NULL OR ends_at > $2)"

	if scope.SubsiteID > 0 {
		args = append(args, scope.SubsiteID)
		if scope.ShowMainAnnouncements {
			where += " AND (subsite_id = $3 OR (subsite_id IS NULL AND show_on_subsites = TRUE))"
		} else {
			where += " AND subsite_id = $3"
		}
	} else {
		where += " AND subsite_id IS NULL"
	}

	query := "SELECT " + announcementColumns + " FROM announcements WHERE " + where + " ORDER BY id DESC LIMIT 200"
	rows, err := clientFromContext(ctx, r.client).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]service.Announcement, 0)
	for rows.Next() {
		item, err := scanAnnouncementRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *announcementRepository) BatchUpdateStatusForSubsite(ctx context.Context, subsiteID, actorID int64, ids []int64, status string) ([]int64, error) {
	if subsiteID <= 0 || len(ids) == 0 {
		return []int64{}, nil
	}
	now := time.Now().UTC()
	args := make([]any, 0, len(ids)+4)
	args = append(args, status, now)
	setSQL := "status = $1, updated_at = $2"
	if actorID > 0 {
		args = append(args, actorID)
		setSQL += fmt.Sprintf(", updated_by = $%d", len(args))
	}
	args = append(args, subsiteID)
	subsiteIdx := len(args)
	idStart := len(args) + 1
	for _, id := range ids {
		args = append(args, id)
	}
	query := fmt.Sprintf(
		"UPDATE announcements SET %s WHERE subsite_id = $%d AND id IN (%s) RETURNING id",
		setSQL, subsiteIdx, sqlPlaceholders(idStart, len(ids)),
	)
	rows, err := clientFromContext(ctx, r.client).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	ownedIDs := make([]int64, 0, len(ids))
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ownedIDs = append(ownedIDs, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ownedIDs, nil
}

func (r *announcementRepository) BatchDeleteForSubsite(ctx context.Context, subsiteID int64, ids []int64) ([]int64, error) {
	if subsiteID <= 0 || len(ids) == 0 {
		return []int64{}, nil
	}
	args := make([]any, 0, len(ids)+1)
	args = append(args, subsiteID)
	for _, id := range ids {
		args = append(args, id)
	}
	query := fmt.Sprintf(
		"DELETE FROM announcements WHERE subsite_id = $1 AND id IN (%s) RETURNING id",
		sqlPlaceholders(2, len(ids)),
	)
	rows, err := clientFromContext(ctx, r.client).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	ownedIDs := make([]int64, 0, len(ids))
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ownedIDs = append(ownedIDs, id)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return ownedIDs, nil
}

func scanAnnouncementRow(rows *sql.Rows) (service.Announcement, error) {
	var (
		a            service.Announcement
		targetingRaw []byte
		startsAt     sql.NullTime
		endsAt       sql.NullTime
		createdBy    sql.NullInt64
		updatedBy    sql.NullInt64
		subsiteID    sql.NullInt64
	)
	if err := rows.Scan(
		&a.ID,
		&a.Title,
		&a.Content,
		&a.Status,
		&a.NotifyMode,
		&targetingRaw,
		&startsAt,
		&endsAt,
		&createdBy,
		&updatedBy,
		&subsiteID,
		&a.ShowOnSubsites,
		&a.CreatedAt,
		&a.UpdatedAt,
	); err != nil {
		return service.Announcement{}, err
	}
	if len(targetingRaw) > 0 && string(targetingRaw) != "null" {
		if err := json.Unmarshal(targetingRaw, &a.Targeting); err != nil {
			return service.Announcement{}, err
		}
	}
	if startsAt.Valid {
		v := startsAt.Time
		a.StartsAt = &v
	}
	if endsAt.Valid {
		v := endsAt.Time
		a.EndsAt = &v
	}
	if createdBy.Valid {
		v := createdBy.Int64
		a.CreatedBy = &v
	}
	if updatedBy.Valid {
		v := updatedBy.Int64
		a.UpdatedBy = &v
	}
	if subsiteID.Valid {
		v := subsiteID.Int64
		a.SubsiteID = &v
	}
	return a, nil
}
