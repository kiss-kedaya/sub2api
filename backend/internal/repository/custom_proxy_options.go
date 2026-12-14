package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

// ListOptions 为受限管理密钥在数据库内分页并只投影公开字段。
func (r *proxyRepository) ListOptions(ctx context.Context, params pagination.PaginationParams, search string) ([]service.Proxy, *pagination.PaginationResult, error) {
	whereParts := []string{`deleted_at IS NULL`, `subsite_id IS NULL`, `status = $1`}
	args := []any{service.StatusActive}
	if search = strings.TrimSpace(search); search != "" {
		cond, searchArgs := proxyOptionSearchCondition(search, len(args)+1)
		whereParts = append(whereParts, cond)
		args = append(args, searchArgs...)
	}
	whereSQL := strings.Join(whereParts, " AND ")
	client := clientFromContext(ctx, r.client)

	var total int64
	if err := scanSingleRow(ctx, client, `SELECT COUNT(*) FROM proxies WHERE `+whereSQL, args, &total); err != nil {
		return nil, nil, err
	}

	queryArgs := append(append([]any(nil), args...), params.Limit(), params.Offset())
	query := fmt.Sprintf(
		`SELECT id, name, protocol, host, port, status, expires_at FROM proxies WHERE %s ORDER BY id DESC LIMIT $%d OFFSET $%d`,
		whereSQL, len(args)+1, len(args)+2,
	)
	items, err := queryProxyOptionRows(ctx, client, query, queryArgs...)
	if err != nil {
		return nil, nil, err
	}
	return items, paginationResultFromTotal(total, params), nil
}

// SampleOptions 先过滤全池，再由数据库随机排序取 50 条，禁止先固定分页再洗牌。
func (r *proxyRepository) SampleOptions(ctx context.Context, search string) ([]service.Proxy, int64, error) {
	now := time.Now().UTC()
	whereParts := []string{
		`deleted_at IS NULL`,
		`subsite_id IS NULL`,
		`status = $1`,
		`(expires_at IS NULL OR expires_at > $2)`,
	}
	args := []any{service.StatusActive, now}
	if search = strings.TrimSpace(search); search != "" {
		cond, searchArgs := proxyOptionSearchCondition(search, len(args)+1)
		whereParts = append(whereParts, cond)
		args = append(args, searchArgs...)
	}
	whereSQL := strings.Join(whereParts, " AND ")
	client := clientFromContext(ctx, r.client)

	var total int64
	if err := scanSingleRow(ctx, client, `SELECT COUNT(*) FROM proxies WHERE `+whereSQL, args, &total); err != nil {
		return nil, 0, err
	}

	query := fmt.Sprintf(
		`SELECT id, name, protocol, host, port, status, expires_at FROM proxies WHERE %s ORDER BY RANDOM() LIMIT 50`,
		whereSQL,
	)
	items, err := queryProxyOptionRows(ctx, client, query, args...)
	if err != nil {
		return nil, 0, err
	}
	return items, total, nil
}

func queryProxyOptionRows(ctx context.Context, q sqlQueryer, query string, args ...any) (items []service.Proxy, err error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() {
		if closeErr := rows.Close(); closeErr != nil {
			err = errors.Join(err, closeErr)
		}
	}()

	items = make([]service.Proxy, 0)
	for rows.Next() {
		var (
			p         service.Proxy
			expiresAt sql.NullTime
		)
		if scanErr := rows.Scan(&p.ID, &p.Name, &p.Protocol, &p.Host, &p.Port, &p.Status, &expiresAt); scanErr != nil {
			return nil, scanErr
		}
		if expiresAt.Valid {
			t := expiresAt.Time
			p.ExpiresAt = &t
		}
		items = append(items, p)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return items, nil
}
