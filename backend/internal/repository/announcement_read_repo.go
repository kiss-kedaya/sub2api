package repository

import (
	"context"
	"fmt"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
)

type announcementReadRepository struct {
	client *dbent.Client
}

func NewAnnouncementReadRepository(client *dbent.Client) service.AnnouncementReadRepository {
	return &announcementReadRepository{client: client}
}

func (r *announcementReadRepository) MarkRead(ctx context.Context, announcementID, userID int64, readAt time.Time) error {
	now := time.Now().UTC()
	_, err := clientFromContext(ctx, r.client).ExecContext(
		ctx,
		`INSERT INTO announcement_reads (announcement_id, user_id, read_at, created_at)
		 VALUES ($1, $2, $3, $4)
		 ON CONFLICT (announcement_id, user_id) DO NOTHING`,
		announcementID, userID, readAt, now,
	)
	if isSQLNoRowsError(err) {
		return nil
	}
	return err
}

func (r *announcementReadRepository) MarkReadBatch(ctx context.Context, userID int64, announcementIDs []int64, readAt time.Time) error {
	if userID <= 0 || len(announcementIDs) == 0 {
		return nil
	}
	uniqueIDs := make([]int64, 0, len(announcementIDs))
	seen := make(map[int64]struct{}, len(announcementIDs))
	for _, id := range announcementIDs {
		if id <= 0 {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		uniqueIDs = append(uniqueIDs, id)
	}
	if len(uniqueIDs) == 0 {
		return nil
	}

	now := time.Now().UTC()
	const chunkSize = 200
	client := clientFromContext(ctx, r.client)
	for start := 0; start < len(uniqueIDs); start += chunkSize {
		end := start + chunkSize
		if end > len(uniqueIDs) {
			end = len(uniqueIDs)
		}
		chunk := uniqueIDs[start:end]
		valueParts := make([]string, 0, len(chunk))
		args := make([]any, 0, len(chunk)*4)
		for _, announcementID := range chunk {
			base := len(args)
			valueParts = append(valueParts, fmt.Sprintf("($%d, $%d, $%d, $%d)", base+1, base+2, base+3, base+4))
			args = append(args, announcementID, userID, readAt, now)
		}
		query := `INSERT INTO announcement_reads (announcement_id, user_id, read_at, created_at) VALUES ` +
			strings.Join(valueParts, ", ") +
			` ON CONFLICT (announcement_id, user_id) DO NOTHING`
		if _, err := client.ExecContext(ctx, query, args...); err != nil && !isSQLNoRowsError(err) {
			return err
		}
	}
	return nil
}

func (r *announcementReadRepository) GetReadMapByUser(ctx context.Context, userID int64, announcementIDs []int64) (map[int64]time.Time, error) {
	if len(announcementIDs) == 0 {
		return map[int64]time.Time{}, nil
	}

	args := make([]any, 0, len(announcementIDs)+1)
	args = append(args, userID)
	for _, id := range announcementIDs {
		args = append(args, id)
	}
	query := fmt.Sprintf(
		`SELECT announcement_id, read_at FROM announcement_reads WHERE user_id = $1 AND announcement_id IN (%s)`,
		sqlPlaceholders(2, len(announcementIDs)),
	)
	rows, err := clientFromContext(ctx, r.client).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make(map[int64]time.Time, len(announcementIDs))
	for rows.Next() {
		var (
			announcementID int64
			readAt         time.Time
		)
		if err := rows.Scan(&announcementID, &readAt); err != nil {
			return nil, err
		}
		out[announcementID] = readAt
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *announcementReadRepository) GetReadMapByUsers(ctx context.Context, announcementID int64, userIDs []int64) (map[int64]time.Time, error) {
	if len(userIDs) == 0 {
		return map[int64]time.Time{}, nil
	}

	args := make([]any, 0, len(userIDs)+1)
	args = append(args, announcementID)
	for _, id := range userIDs {
		args = append(args, id)
	}
	query := fmt.Sprintf(
		`SELECT user_id, read_at FROM announcement_reads WHERE announcement_id = $1 AND user_id IN (%s)`,
		sqlPlaceholders(2, len(userIDs)),
	)
	rows, err := clientFromContext(ctx, r.client).QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	out := make(map[int64]time.Time, len(userIDs))
	for rows.Next() {
		var (
			userID int64
			readAt time.Time
		)
		if err := rows.Scan(&userID, &readAt); err != nil {
			return nil, err
		}
		out[userID] = readAt
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return out, nil
}

func (r *announcementReadRepository) CountByAnnouncementID(ctx context.Context, announcementID int64) (int64, error) {
	var count int64
	err := scanSingleRow(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT COUNT(*) FROM announcement_reads WHERE announcement_id = $1`,
		[]any{announcementID},
		&count,
	)
	if err != nil {
		return 0, err
	}
	return count, nil
}
