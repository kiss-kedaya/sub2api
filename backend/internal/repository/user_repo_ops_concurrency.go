package repository

import (
	"context"
	"errors"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// ListActiveUserConcurrencyBriefs returns only (id, email, username, concurrency)
// for all non-deleted active users in a single slim query, replacing O(N^2) OFFSET
// pagination in OpsService.GetUserConcurrencyStats.
func (r *userRepository) ListActiveUserConcurrencyBriefs(ctx context.Context) (out []service.UserConcurrencyBrief, err error) {
	if r == nil || r.client == nil {
		return []service.UserConcurrencyBrief{}, nil
	}
	wb := &sqlCondBuilder{}
	wb.add(softDeleteClause(ctx, ""))
	wb.eq("status", service.StatusActive)
	rows, err := clientFromContext(ctx, r.client).QueryContext(
		ctx,
		`SELECT id, email, username, concurrency FROM users`+wb.whereSQL(),
		wb.args...,
	)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()

	out = make([]service.UserConcurrencyBrief, 0, 128)
	for rows.Next() {
		var item service.UserConcurrencyBrief
		if scanErr := rows.Scan(&item.ID, &item.Email, &item.Username, &item.Concurrency); scanErr != nil {
			return nil, scanErr
		}
		out = append(out, item)
	}
	if err = rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}
