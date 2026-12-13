//go:build unit

package repository

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	"github.com/DATA-DOG/go-sqlmock"
	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func TestOpsRepositoryListIngressRejects_ParallelCountAndRows(t *testing.T) {
	t.Parallel()

	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	mock.MatchExpectationsInOrder(false)

	now := time.Date(2026, 11, 30, 6, 0, 0, 0, time.UTC)
	mock.ExpectQuery(`SELECT COUNT\(\*\) FROM ops_ingress_reject_aggregates WHERE 1=1 AND reject_reason = \$1`).
		WithArgs("invalid_key").
		WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(1))
	mock.ExpectQuery(`(?s)SELECT id,bucket_start,reject_reason,route_family,protocol,host\(client_ip\),user_id,api_key_id,request_count,first_seen,last_seen\s+FROM ops_ingress_reject_aggregates WHERE 1=1 AND reject_reason = \$1 ORDER BY bucket_start DESC,id DESC LIMIT \$2 OFFSET \$3`).
		WithArgs("invalid_key", 20, 0).
		WillReturnRows(sqlmock.NewRows([]string{
			"id", "bucket_start", "reject_reason", "route_family", "protocol", "client_ip",
			"user_id", "api_key_id", "request_count", "first_seen", "last_seen",
		}).AddRow(int64(7), now, "invalid_key", "gateway", "http", "198.51.100.10", int64(0), int64(0), int64(42), now, now))

	repo := &opsRepository{db: db}
	res, err := repo.ListIngressRejects(context.Background(), &service.OpsIngressRejectFilter{
		RejectReason: "invalid_key",
		Page:         1,
		PageSize:     20,
	})
	require.NoError(t, err)
	require.NoError(t, mock.ExpectationsWereMet())
	require.Equal(t, 1, res.Total)
	require.Len(t, res.Items, 1)
	require.Equal(t, int64(42), res.Items[0].RequestCount)
}

func TestPromoCodeRepo_ParallelCountAndRows(t *testing.T) {
	t.Parallel()

	db, err := sql.Open("sqlite", "file:wave5_promo_perf?mode=memory&cache=shared&_fk=1")
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	_, err = db.Exec("PRAGMA foreign_keys = ON")
	require.NoError(t, err)

	drv := entsql.OpenDB(dialect.SQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })

	_, err = db.Exec(`
		CREATE TABLE promo_codes (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			code TEXT NOT NULL UNIQUE,
			bonus_amount REAL NOT NULL DEFAULT 0,
			max_uses INTEGER NOT NULL DEFAULT 0,
			used_count INTEGER NOT NULL DEFAULT 0,
			status TEXT NOT NULL DEFAULT 'active',
			expires_at DATETIME NULL,
			notes TEXT NULL,
			created_at DATETIME NOT NULL,
			updated_at DATETIME NOT NULL
		);
		CREATE TABLE promo_code_usages (
			id INTEGER PRIMARY KEY AUTOINCREMENT,
			promo_code_id INTEGER NOT NULL,
			user_id INTEGER NOT NULL,
			bonus_amount REAL NOT NULL,
			used_at DATETIME NOT NULL,
			UNIQUE(promo_code_id, user_id)
		);
	`)
	require.NoError(t, err)

	ctx := context.Background()
	u, err := client.User.Create().
		SetEmail("promo-wave5@example.com").
		SetPasswordHash("hash").
		Save(ctx)
	require.NoError(t, err)

	repo := NewPromoCodeRepository(client)
	pc := &service.PromoCode{
		Code:        "WAVE5PROMO",
		BonusAmount: 10,
		MaxUses:     100,
		UsedCount:   1,
		Status:      service.StatusActive,
	}
	require.NoError(t, repo.Create(ctx, pc))

	usage := &service.PromoCodeUsage{
		PromoCodeID: pc.ID,
		UserID:      u.ID,
		BonusAmount: 10,
		UsedAt:      time.Now().UTC(),
	}
	require.NoError(t, repo.CreateUsage(ctx, usage))

	codes, codePage, err := repo.ListWithFilters(ctx, pagination.PaginationParams{Page: 1, PageSize: 10}, service.StatusActive, "WAVE5")
	require.NoError(t, err)
	require.Equal(t, int64(1), codePage.Total)
	require.Len(t, codes, 1)

	usages, usagePage, err := repo.ListUsagesByPromoCode(ctx, pc.ID, pagination.PaginationParams{Page: 1, PageSize: 10})
	require.NoError(t, err)
	require.Equal(t, int64(1), usagePage.Total)
	require.Len(t, usages, 1)
	require.NotNil(t, usages[0].User)
	require.Equal(t, u.Email, usages[0].User.Email)
}
