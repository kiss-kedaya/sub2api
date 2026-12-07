package repository

import (
	"context"
	"database/sql/driver"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/stretchr/testify/require"
)

type outboxLastUsedPayloadMatcher struct {
	want map[string]int64
}

func (m outboxLastUsedPayloadMatcher) Match(v driver.Value) bool {
	var raw []byte
	switch tv := v.(type) {
	case string:
		raw = []byte(tv)
	case []byte:
		raw = tv
	default:
		return false
	}
	var decoded struct {
		LastUsed map[string]int64 `json:"last_used"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return false
	}
	if len(decoded.LastUsed) != len(m.want) {
		return false
	}
	for k, wantVal := range m.want {
		if gotVal, ok := decoded.LastUsed[k]; !ok || gotVal != wantVal {
			return false
		}
	}
	return true
}

func TestAccountRepository_BatchUpdateLastUsed_SortedUnnestAndFixedSQL(t *testing.T) {
	ctx := context.Background()
	t1 := time.Date(2026, 11, 28, 10, 0, 1, 0, time.UTC)
	t2 := time.Date(2026, 11, 28, 10, 0, 2, 0, time.UTC)
	t3 := time.Date(2026, 11, 28, 10, 0, 3, 0, time.UTC)

	const wantUpdateSQL = `(?s)UPDATE accounts AS a\s+SET last_used_at = v\.last_used_at,\s+updated_at = NOW\(\)\s+FROM unnest\(\$1::bigint\[\], \$2::timestamptz\[\]\) AS v\(id, last_used_at\)\s+WHERE a\.id = v\.id\s+AND a\.deleted_at IS NULL\s+AND \(a\.last_used_at IS NULL OR a\.last_used_at < v\.last_used_at - INTERVAL '30 seconds'\)\s+RETURNING a\.id`

	t.Run("empty map is a noop", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		repo := &accountRepository{sql: db}
		require.NoError(t, repo.BatchUpdateLastUsed(ctx, nil))
		require.NoError(t, repo.BatchUpdateLastUsed(ctx, map[int64]time.Time{}))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("sorts ids ascending and uses fixed unnest SQL with 30s monotonic guard", func(t *testing.T) {
		updates := map[int64]time.Time{
			30: t3,
			5:  t1,
			18: t2,
		}
		wantIDs := pq.Array([]int64{5, 18, 30})
		wantTimes := pq.Array([]time.Time{t1, t2, t3})

		// 多次执行验证不受 Go map 随机遍历顺序影响，始终按 ID 升序绑定参数。
		for range 10 {
			db, mock, err := sqlmock.New()
			require.NoError(t, err)

			mock.ExpectQuery(wantUpdateSQL).
				WithArgs(wantIDs, wantTimes).
				WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(5).AddRow(18).AddRow(30))
			mock.ExpectExec(`(?s)INSERT INTO scheduler_outbox`).
				WithArgs(
					service.SchedulerOutboxEventAccountLastUsed,
					nil,
					nil,
					outboxLastUsedPayloadMatcher{want: map[string]int64{
						"5":  t1.Unix(),
						"18": t2.Unix(),
						"30": t3.Unix(),
					}},
				).
				WillReturnResult(sqlmock.NewResult(1, 1))

			repo := &accountRepository{sql: db}
			require.NoError(t, repo.BatchUpdateLastUsed(ctx, updates))
			require.NoError(t, mock.ExpectationsWereMet())
			_ = db.Close()
		}
	})

	t.Run("enqueues scheduler_outbox only for rows returned by RETURNING", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		updates := map[int64]time.Time{
			5:  t1,
			18: t2,
			30: t3,
		}
		mock.ExpectQuery(wantUpdateSQL).
			WithArgs(pq.Array([]int64{5, 18, 30}), pq.Array([]time.Time{t1, t2, t3})).
			WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(5).AddRow(30))
		mock.ExpectExec(`(?s)INSERT INTO scheduler_outbox`).
			WithArgs(
				service.SchedulerOutboxEventAccountLastUsed,
				nil,
				nil,
				outboxLastUsedPayloadMatcher{want: map[string]int64{
					"5":  t1.Unix(),
					"30": t3.Unix(),
				}},
			).
			WillReturnResult(sqlmock.NewResult(1, 1))

		repo := &accountRepository{sql: db}
		require.NoError(t, repo.BatchUpdateLastUsed(ctx, updates))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("skips scheduler_outbox when no rows pass 30s guard", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		updates := map[int64]time.Time{5: t1, 18: t2}
		mock.ExpectQuery(wantUpdateSQL).
			WithArgs(pq.Array([]int64{5, 18}), pq.Array([]time.Time{t1, t2})).
			WillReturnRows(sqlmock.NewRows([]string{"id"}))

		repo := &accountRepository{sql: db}
		require.NoError(t, repo.BatchUpdateLastUsed(ctx, updates))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("propagates update error without enqueuing outbox", func(t *testing.T) {
		db, mock, err := sqlmock.New()
		require.NoError(t, err)
		defer func() { _ = db.Close() }()

		boom := errors.New("deadlock detected")
		mock.ExpectQuery(`(?s)UPDATE accounts AS a.*FROM unnest`).
			WithArgs(pq.Array([]int64{7}), pq.Array([]time.Time{t1})).
			WillReturnError(boom)

		repo := &accountRepository{sql: db}
		err = repo.BatchUpdateLastUsed(ctx, map[int64]time.Time{7: t1})
		require.ErrorIs(t, err, boom)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
