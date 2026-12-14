package repository

import (
	"context"
	"errors"

	"github.com/lib/pq"
)

// ListSubsiteOnlyFlagsByIDs batch-fetches only (id, subsite_only) for the given
// non-deleted group IDs so auth cache misses avoid N+1 83-column group loads
// when pruning subsite_only routes on main-site multi-group keys.
func (r *groupRepository) ListSubsiteOnlyFlagsByIDs(ctx context.Context, ids []int64) (out map[int64]bool, err error) {
	out = make(map[int64]bool, len(ids))
	uniqueIDs := uniquePositiveInt64s(ids)
	if len(uniqueIDs) == 0 {
		return out, nil
	}
	client := clientFromContext(ctx, r.client)
	sd := softDeleteClause(ctx, "")

	if isEntPostgresClient(client) {
		query := `SELECT id, subsite_only FROM groups WHERE id = ANY($1)`
		if sd != "" {
			query += ` AND ` + sd
		}
		rows, qErr := client.QueryContext(ctx, query, pq.Array(uniqueIDs))
		if qErr != nil {
			return nil, qErr
		}
		defer func() {
			if closeErr := rows.Close(); closeErr != nil {
				err = errors.Join(err, closeErr)
			}
		}()
		for rows.Next() {
			var (
				id          int64
				subsiteOnly bool
			)
			if scanErr := rows.Scan(&id, &subsiteOnly); scanErr != nil {
				return nil, scanErr
			}
			out[id] = subsiteOnly
		}
		if rowsErr := rows.Err(); rowsErr != nil {
			return nil, rowsErr
		}
		return out, nil
	}

	for start := 0; start < len(uniqueIDs); start += postgresParameterBatchSize {
		end := start + postgresParameterBatchSize
		if end > len(uniqueIDs) {
			end = len(uniqueIDs)
		}
		chunk := uniqueIDs[start:end]
		wb := &sqlCondBuilder{}
		wb.inInt64("id", chunk)
		wb.add(sd)
		rows, qErr := client.QueryContext(ctx, `SELECT id, subsite_only FROM groups`+wb.whereSQL(), wb.args...)
		if qErr != nil {
			return nil, qErr
		}
		for rows.Next() {
			var (
				id          int64
				subsiteOnly bool
			)
			if scanErr := rows.Scan(&id, &subsiteOnly); scanErr != nil {
				_ = rows.Close()
				return nil, scanErr
			}
			out[id] = subsiteOnly
		}
		if rowsErr := rows.Err(); rowsErr != nil {
			_ = rows.Close()
			return nil, rowsErr
		}
		if closeErr := rows.Close(); closeErr != nil {
			return nil, closeErr
		}
	}
	return out, nil
}
