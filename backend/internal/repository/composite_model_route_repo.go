package repository

import (
	"context"
	"database/sql"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type compositeModelRouteRepository struct {
	client *dbent.Client
}

func NewCompositeModelRouteRepository(client *dbent.Client) service.CompositeModelRouteRepository {
	return &compositeModelRouteRepository{client: client}
}

func (r *compositeModelRouteRepository) ListByGroup(ctx context.Context, groupID int64, includeDisabled bool) ([]service.CompositeModelRoute, error) {
	query := `
		SELECT id, group_id, public_model, match_type, target_platform,
		       upstream_model, endpoint, priority, enabled, notes,
		       created_at, updated_at
		FROM composite_model_routes
		WHERE group_id = $1 AND deleted_at IS NULL`
	if !includeDisabled {
		query += ` AND enabled = TRUE`
	}
	query += ` ORDER BY priority ASC, id ASC`

	rows, err := clientFromContext(ctx, r.client).QueryContext(ctx, query, groupID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make([]service.CompositeModelRoute, 0)
	for rows.Next() {
		var (
			item  service.CompositeModelRoute
			notes sql.NullString
		)
		if err := rows.Scan(
			&item.ID,
			&item.GroupID,
			&item.PublicModel,
			&item.MatchType,
			&item.TargetPlatform,
			&item.UpstreamModel,
			&item.Endpoint,
			&item.Priority,
			&item.Enabled,
			&notes,
			&item.CreatedAt,
			&item.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if notes.Valid {
			item.Notes = notes.String
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *compositeModelRouteRepository) Create(ctx context.Context, route *service.CompositeModelRoute) error {
	if route == nil {
		return service.ErrCompositeRouteNotFound
	}
	now := time.Now().UTC()
	const query = `
		INSERT INTO composite_model_routes (
			group_id, public_model, match_type, target_platform,
			upstream_model, endpoint, priority, enabled, notes,
			created_at, updated_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11)
		RETURNING id, created_at, updated_at`
	err := scanSingleRow(ctx, clientFromContext(ctx, r.client), query, []any{
		route.GroupID,
		route.PublicModel,
		route.MatchType,
		route.TargetPlatform,
		route.UpstreamModel,
		route.Endpoint,
		route.Priority,
		route.Enabled,
		route.Notes,
		now,
		now,
	}, &route.ID, &route.CreatedAt, &route.UpdatedAt)
	if err != nil {
		return translatePersistenceError(err, nil, service.ErrCompositeRouteExists)
	}
	return nil
}

func (r *compositeModelRouteRepository) Update(ctx context.Context, route *service.CompositeModelRoute) error {
	if route == nil {
		return service.ErrCompositeRouteNotFound
	}
	now := time.Now().UTC()
	const query = `
		UPDATE composite_model_routes
		SET public_model = $2,
		    match_type = $3,
		    target_platform = $4,
		    upstream_model = $5,
		    endpoint = $6,
		    priority = $7,
		    enabled = $8,
		    notes = $9,
		    updated_at = $10
		WHERE id = $1 AND deleted_at IS NULL
		RETURNING group_id, created_at, updated_at`
	err := scanSingleRow(ctx, clientFromContext(ctx, r.client), query, []any{
		route.ID,
		route.PublicModel,
		route.MatchType,
		route.TargetPlatform,
		route.UpstreamModel,
		route.Endpoint,
		route.Priority,
		route.Enabled,
		route.Notes,
		now,
	}, &route.GroupID, &route.CreatedAt, &route.UpdatedAt)
	if err != nil {
		return translatePersistenceError(err, service.ErrCompositeRouteNotFound, service.ErrCompositeRouteExists)
	}
	return nil
}

func (r *compositeModelRouteRepository) Delete(ctx context.Context, id int64) error {
	now := time.Now().UTC()
	res, err := clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`UPDATE composite_model_routes SET deleted_at = $2, updated_at = $2 WHERE id = $1 AND deleted_at IS NULL`,
		id, now,
	)
	if err != nil {
		return translatePersistenceError(err, service.ErrCompositeRouteNotFound, nil)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrCompositeRouteNotFound
	}
	return nil
}

func (r *compositeModelRouteRepository) DeleteByGroup(ctx context.Context, groupID int64) error {
	now := time.Now().UTC()
	_, err := clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`UPDATE composite_model_routes SET deleted_at = $2, updated_at = $2 WHERE group_id = $1 AND deleted_at IS NULL`,
		groupID, now,
	)
	return err
}
