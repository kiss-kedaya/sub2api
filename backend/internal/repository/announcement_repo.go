package repository

import (
	"context"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/announcement"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"

	entsql "entgo.io/ent/dialect/sql"
)

type announcementRepository struct {
	client *dbent.Client
}

func NewAnnouncementRepository(client *dbent.Client) service.AnnouncementRepository {
	return &announcementRepository{client: client}
}

func (r *announcementRepository) Create(ctx context.Context, a *service.Announcement) error {
	client := clientFromContext(ctx, r.client)
	builder := client.Announcement.Create().
		SetTitle(a.Title).
		SetContent(a.Content).
		SetStatus(a.Status).
		SetNotifyMode(a.NotifyMode).
		SetTargeting(a.Targeting).
		SetShowOnSubsites(a.ShowOnSubsites)

	if a.SubsiteID != nil && *a.SubsiteID > 0 {
		builder.SetSubsiteID(*a.SubsiteID)
	}

	if a.StartsAt != nil {
		builder.SetStartsAt(*a.StartsAt)
	}
	if a.EndsAt != nil {
		builder.SetEndsAt(*a.EndsAt)
	}
	if a.CreatedBy != nil {
		builder.SetCreatedBy(*a.CreatedBy)
	}
	if a.UpdatedBy != nil {
		builder.SetUpdatedBy(*a.UpdatedBy)
	}

	created, err := builder.Save(ctx)
	if err != nil {
		return err
	}

	applyAnnouncementEntityToService(a, created)
	return nil
}

func (r *announcementRepository) GetByID(ctx context.Context, id int64) (*service.Announcement, error) {
	m, err := r.client.Announcement.Query().
		Where(announcement.IDEQ(id)).
		Only(ctx)
	if err != nil {
		return nil, translatePersistenceError(err, service.ErrAnnouncementNotFound, nil)
	}
	return announcementEntityToService(m), nil
}

func (r *announcementRepository) Update(ctx context.Context, a *service.Announcement) error {
	client := clientFromContext(ctx, r.client)
	builder := client.Announcement.UpdateOneID(a.ID).
		SetTitle(a.Title).
		SetContent(a.Content).
		SetStatus(a.Status).
		SetNotifyMode(a.NotifyMode).
		SetTargeting(a.Targeting).
		SetShowOnSubsites(a.ShowOnSubsites)

	if a.SubsiteID != nil && *a.SubsiteID > 0 {
		builder.SetSubsiteID(*a.SubsiteID)
	} else {
		builder.ClearSubsiteID()
	}

	if a.StartsAt != nil {
		builder.SetStartsAt(*a.StartsAt)
	} else {
		builder.ClearStartsAt()
	}
	if a.EndsAt != nil {
		builder.SetEndsAt(*a.EndsAt)
	} else {
		builder.ClearEndsAt()
	}
	if a.CreatedBy != nil {
		builder.SetCreatedBy(*a.CreatedBy)
	} else {
		builder.ClearCreatedBy()
	}
	if a.UpdatedBy != nil {
		builder.SetUpdatedBy(*a.UpdatedBy)
	} else {
		builder.ClearUpdatedBy()
	}

	updated, err := builder.Save(ctx)
	if err != nil {
		return translatePersistenceError(err, service.ErrAnnouncementNotFound, nil)
	}

	a.UpdatedAt = updated.UpdatedAt
	return nil
}

func (r *announcementRepository) Delete(ctx context.Context, id int64) error {
	client := clientFromContext(ctx, r.client)
	_, err := client.Announcement.Delete().Where(announcement.IDEQ(id)).Exec(ctx)
	return err
}

func (r *announcementRepository) List(
	ctx context.Context,
	params pagination.PaginationParams,
	filters service.AnnouncementListFilters,
) ([]service.Announcement, *pagination.PaginationResult, error) {
	buildBaseQuery := func() *dbent.AnnouncementQuery {
		q := r.client.Announcement.Query()
		if filters.Status != "" {
			q = q.Where(announcement.StatusEQ(filters.Status))
		}
		if filters.SubsiteID != nil && *filters.SubsiteID > 0 {
			q = q.Where(announcement.SubsiteIDEQ(*filters.SubsiteID))
		} else if filters.MainOnly {
			q = q.Where(announcement.SubsiteIDIsNil())
		}
		if filters.Search != "" {
			q = q.Where(
				announcement.Or(
					announcement.TitleContainsFold(filters.Search),
					announcement.ContentContainsFold(filters.Search),
				),
			)
		}
		return q
	}

	var (
		total int
		items []*dbent.Announcement
	)
	if err := runWave7Tasks(ctx, canParallelizeWave6EntClient(ctx, r.client),
		func(taskCtx context.Context) error {
			var err error
			total, err = buildBaseQuery().Count(taskCtx)
			return err
		},
		func(taskCtx context.Context) error {
			itemsQuery := buildBaseQuery().
				Offset(params.Offset()).
				Limit(params.Limit())
			for _, order := range announcementListOrders(params) {
				itemsQuery = itemsQuery.Order(order)
			}
			var err error
			items, err = itemsQuery.All(taskCtx)
			return err
		},
	); err != nil {
		return nil, nil, err
	}

	out := announcementEntitiesToService(items)
	return out, paginationResultFromTotal(int64(total), params), nil
}

func announcementListOrder(params pagination.PaginationParams) (string, string) {
	sortBy := strings.ToLower(strings.TrimSpace(params.SortBy))
	sortOrder := params.NormalizedSortOrder(pagination.SortOrderDesc)

	switch sortBy {
	case "title":
		return announcement.FieldTitle, sortOrder
	case "status":
		return announcement.FieldStatus, sortOrder
	case "notify_mode":
		return announcement.FieldNotifyMode, sortOrder
	case "starts_at":
		return announcement.FieldStartsAt, sortOrder
	case "ends_at":
		return announcement.FieldEndsAt, sortOrder
	case "id":
		return announcement.FieldID, sortOrder
	case "", "created_at":
		return announcement.FieldCreatedAt, sortOrder
	default:
		return announcement.FieldCreatedAt, pagination.SortOrderDesc
	}
}

func announcementListOrders(params pagination.PaginationParams) []func(*entsql.Selector) {
	field, sortOrder := announcementListOrder(params)

	if sortOrder == pagination.SortOrderAsc {
		if field == announcement.FieldID {
			return []func(*entsql.Selector){
				dbent.Asc(field),
			}
		}
		return []func(*entsql.Selector){
			dbent.Asc(field),
			dbent.Asc(announcement.FieldID),
		}
	}

	if field == announcement.FieldID {
		return []func(*entsql.Selector){
			dbent.Desc(field),
		}
	}
	return []func(*entsql.Selector){
		dbent.Desc(field),
		dbent.Desc(announcement.FieldID),
	}
}

func (r *announcementRepository) ListActive(ctx context.Context, now time.Time) ([]service.Announcement, error) {
	return r.ListActiveForScope(ctx, now, service.AnnouncementActiveScope{})
}

func (r *announcementRepository) ListActiveForScope(ctx context.Context, now time.Time, scope service.AnnouncementActiveScope) ([]service.Announcement, error) {
	q := r.client.Announcement.Query().
		Where(
			announcement.StatusEQ(service.AnnouncementStatusActive),
			announcement.Or(announcement.StartsAtIsNil(), announcement.StartsAtLTE(now)),
			announcement.Or(announcement.EndsAtIsNil(), announcement.EndsAtGT(now)),
		)

	if scope.SubsiteID > 0 {
		if scope.ShowMainAnnouncements {
			q = q.Where(announcement.Or(
				announcement.SubsiteIDEQ(scope.SubsiteID),
				announcement.And(
					announcement.SubsiteIDIsNil(),
					announcement.ShowOnSubsitesEQ(true),
				),
			))
		} else {
			q = q.Where(announcement.SubsiteIDEQ(scope.SubsiteID))
		}
	} else {
		q = q.Where(announcement.SubsiteIDIsNil())
	}

	items, err := q.
		Order(dbent.Desc(announcement.FieldID)).
		Limit(200).
		All(ctx)
	if err != nil {
		return nil, err
	}
	return announcementEntitiesToService(items), nil
}

func applyAnnouncementEntityToService(dst *service.Announcement, src *dbent.Announcement) {
	if dst == nil || src == nil {
		return
	}
	dst.ID = src.ID
	dst.CreatedAt = src.CreatedAt
	dst.UpdatedAt = src.UpdatedAt
}

func announcementEntityToService(m *dbent.Announcement) *service.Announcement {
	if m == nil {
		return nil
	}
	return &service.Announcement{
		ID:             m.ID,
		Title:          m.Title,
		Content:        m.Content,
		Status:         m.Status,
		NotifyMode:     m.NotifyMode,
		Targeting:      m.Targeting,
		StartsAt:       m.StartsAt,
		EndsAt:         m.EndsAt,
		CreatedBy:      m.CreatedBy,
		UpdatedBy:      m.UpdatedBy,
		SubsiteID:      m.SubsiteID,
		ShowOnSubsites: m.ShowOnSubsites,
		CreatedAt:      m.CreatedAt,
		UpdatedAt:      m.UpdatedAt,
	}
}

func announcementEntitiesToService(models []*dbent.Announcement) []service.Announcement {
	out := make([]service.Announcement, 0, len(models))
	for i := range models {
		if s := announcementEntityToService(models[i]); s != nil {
			out = append(out, *s)
		}
	}
	return out
}

func (r *announcementRepository) BatchUpdateStatusForSubsite(ctx context.Context, subsiteID, actorID int64, ids []int64, status string) ([]int64, error) {
	if subsiteID <= 0 || len(ids) == 0 {
		return []int64{}, nil
	}
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	txClient := tx.Client()

	owned, err := txClient.Announcement.Query().
		Where(announcement.IDIn(ids...), announcement.SubsiteIDEQ(subsiteID)).
		Select(announcement.FieldID).
		All(ctx)
	if err != nil {
		return nil, err
	}
	if len(owned) == 0 {
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return []int64{}, nil
	}
	ownedIDs := make([]int64, 0, len(owned))
	for _, a := range owned {
		ownedIDs = append(ownedIDs, a.ID)
	}
	builder := txClient.Announcement.Update().
		Where(announcement.IDIn(ownedIDs...), announcement.SubsiteIDEQ(subsiteID)).
		SetStatus(status)
	if actorID > 0 {
		builder.SetUpdatedBy(actorID)
	}
	if _, err := builder.Save(ctx); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return ownedIDs, nil
}

func (r *announcementRepository) BatchDeleteForSubsite(ctx context.Context, subsiteID int64, ids []int64) ([]int64, error) {
	if subsiteID <= 0 || len(ids) == 0 {
		return []int64{}, nil
	}
	tx, err := r.client.Tx(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	txClient := tx.Client()

	owned, err := txClient.Announcement.Query().
		Where(announcement.IDIn(ids...), announcement.SubsiteIDEQ(subsiteID)).
		Select(announcement.FieldID).
		All(ctx)
	if err != nil {
		return nil, err
	}
	if len(owned) == 0 {
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return []int64{}, nil
	}
	ownedIDs := make([]int64, 0, len(owned))
	for _, a := range owned {
		ownedIDs = append(ownedIDs, a.ID)
	}
	if _, err := txClient.Announcement.Delete().
		Where(announcement.IDIn(ownedIDs...), announcement.SubsiteIDEQ(subsiteID)).
		Exec(ctx); err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return ownedIDs, nil
}
