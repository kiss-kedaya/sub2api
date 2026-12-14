//go:build unit

package repository

import (
	"context"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
)

func TestGetAccountRecentCacheStatsBatch_GroupScoped(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := &usageLogRepository{sql: db}
	start := time.Date(2026, 12, 14, 11, 20, 0, 0, time.UTC)

	rows := sqlmock.NewRows([]string{
		"account_id", "requests", "cache_hit_requests", "input_tokens", "cache_read_tokens", "cache_creation_tokens",
	}).
		AddRow(int64(34763), int64(5144), int64(4139), int64(153177463), int64(438619663), int64(0)).
		AddRow(int64(34764), int64(1017), int64(570), int64(58829763), int64(21751109), int64(0))

	mock.ExpectQuery(`FROM usage_logs\s+WHERE group_id = \$1\s+AND account_id = ANY\(\$2\)\s+AND created_at >= \$3\s+GROUP BY account_id`).
		WithArgs(int64(109), sqlmock.AnyArg(), start).
		WillReturnRows(rows)

	got, err := repo.GetAccountRecentCacheStatsBatch(context.Background(), []int64{34763, 34764, 34749}, 109, start)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())

	s1 := got[34763]
	require.NotNil(t, s1)
	require.Equal(t, int64(5144), s1.Requests)
	require.Equal(t, int64(4139), s1.CacheHitRequests)
	require.NotNil(t, s1.CacheRate)
	require.InDelta(t, 0.74116, *s1.CacheRate, 1e-4)
	require.NotNil(t, s1.RequestHitRate)
	require.InDelta(t, 0.80462, *s1.RequestHitRate, 1e-4)

	s2 := got[34764]
	require.NotNil(t, s2)
	require.NotNil(t, s2.CacheRate)
	require.InDelta(t, 0.26993, *s2.CacheRate, 1e-4)

	// Account with zero rows in window returns nil rates (idle, not 0% failure).
	s3 := got[34749]
	require.NotNil(t, s3)
	require.Equal(t, int64(0), s3.Requests)
	require.Nil(t, s3.CacheRate)
	require.Nil(t, s3.RequestHitRate)
}

func TestGetAccountRecentCacheStatsBatch_GlobalUnscoped(t *testing.T) {
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	repo := &usageLogRepository{sql: db}
	start := time.Date(2026, 12, 14, 11, 20, 0, 0, time.UTC)

	rows := sqlmock.NewRows([]string{
		"account_id", "requests", "cache_hit_requests", "input_tokens", "cache_read_tokens", "cache_creation_tokens",
	}).
		AddRow(int64(30802), int64(6354), int64(5800), int64(54497643), int64(702449999), int64(64135650))

	mock.ExpectQuery(`FROM usage_logs\s+WHERE account_id = ANY\(\$1\)\s+AND created_at >= \$2\s+GROUP BY account_id`).
		WithArgs(sqlmock.AnyArg(), start).
		WillReturnRows(rows)

	got, err := repo.GetAccountRecentCacheStatsBatch(context.Background(), []int64{30802}, 0, start)
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())

	s := got[30802]
	require.NotNil(t, s)
	require.NotNil(t, s.CacheRate)
	// 702449999 / (54497643 + 64135650 + 702449999) = 0.85551...
	require.InDelta(t, 0.85551, *s.CacheRate, 1e-4)
}

func TestGetAccountRecentCacheStatsBatch_EmptyIDs(t *testing.T) {
	repo := &usageLogRepository{}
	got, err := repo.GetAccountRecentCacheStatsBatch(context.Background(), nil, 109, time.Now())
	require.NoError(t, err)
	require.Empty(t, got)
}
