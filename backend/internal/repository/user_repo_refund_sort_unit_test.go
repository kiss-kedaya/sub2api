//go:build unit

package repository

import (
	"context"
	"database/sql"
	"fmt"
	"testing"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/ent/enttest"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
	_ "modernc.org/sqlite"
)

func TestUserRepositoryListWithFilters_SortByNetTotalRecharged(t *testing.T) {
	db, err := sql.Open("sqlite", fmt.Sprintf("file:%s?mode=memory&cache=shared&_fk=1&_pragma=foreign_keys(1)", t.Name()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	db.SetMaxOpenConns(4)

	drv := dbent.OpenDB(dbent.DialectSQLite, db)
	client := enttest.NewClient(t, enttest.WithOptions(dbent.Driver(drv)))
	t.Cleanup(func() { _ = client.Close() })

	ctx := context.Background()
	require.NoError(t, service.EnsureCoreHubSQLiteTables(ctx, db))
	require.NoError(t, service.EnsurePaymentSQLiteTables(ctx, db))

	uFullRefund, err := service.CreateUserSQL(ctx, client, &service.User{Email: "full-refund@example.com", PasswordHash: "h", TotalRecharged: 200})
	require.NoError(t, err)
	uPartialRefund, err := service.CreateUserSQL(ctx, client, &service.User{Email: "partial-refund@example.com", PasswordHash: "h", TotalRecharged: 100})
	require.NoError(t, err)
	uNoRefund, err := service.CreateUserSQL(ctx, client, &service.User{Email: "no-refund@example.com", PasswordHash: "h", TotalRecharged: 80})
	require.NoError(t, err)
	uSubRefund, err := service.CreateUserSQL(ctx, client, &service.User{Email: "sub-refund@example.com", PasswordHash: "h", TotalRecharged: 150})
	require.NoError(t, err)

	now := time.Now().UTC()
	insertOrder := func(uid int64, orderType, status string, amount, refundAmount float64, idx int) {
		_, execErr := db.Exec(
			`INSERT INTO payment_orders (
				user_id, user_email, user_name, amount, pay_amount, fee_rate,
				recharge_code, out_trade_no, payment_type, payment_trade_no,
				order_type, status, refund_amount, expires_at, created_at, updated_at
			) VALUES ($1, $2, $3, $4, $4, 0, $5, $6, 'alipay', '', $7, $8, $9, $10, $11, $11)`,
			uid, fmt.Sprintf("u%d@example.com", uid), fmt.Sprintf("u%d", uid),
			amount, fmt.Sprintf("RC-%d-%d", uid, idx), fmt.Sprintf("ord_%d_%d", uid, idx),
			orderType, status, refundAmount, now.Add(time.Hour), now,
		)
		require.NoError(t, execErr)
	}

	// uFullRefund: gross 200 - refunded 200 = net 0
	insertOrder(uFullRefund.ID, "balance", service.OrderStatusRefunded, 200, 200, 1)
	// uPartialRefund: gross 100 - partial 30 = net 70
	insertOrder(uPartialRefund.ID, "balance", service.OrderStatusPartiallyRefunded, 100, 30, 2)
	// uNoRefund: gross 80 - completed (0 refunded) = net 80
	insertOrder(uNoRefund.ID, "balance", service.OrderStatusCompleted, 80, 0, 3)
	// uSubRefund: gross 150 - subscription refund (ignored for balance recharge) = net 150
	insertOrder(uSubRefund.ID, "subscription", service.OrderStatusRefunded, 150, 150, 4)

	repo := NewUserRepository(client, nil)
	includeFalse := false
	filters := service.UserListFilters{
		IncludeSubscriptions: &includeFalse,
		IncludeAllowedGroups: &includeFalse,
	}

	descUsers, pageRes, err := repo.ListWithFilters(ctx, pagination.PaginationParams{
		Page:      1,
		PageSize:  20,
		SortBy:    "total_recharged",
		SortOrder: "desc",
	}, filters)
	require.NoError(t, err)
	require.Equal(t, int64(4), pageRes.Total)
	require.Len(t, descUsers, 4)
	require.Equal(t, []int64{uSubRefund.ID, uNoRefund.ID, uPartialRefund.ID, uFullRefund.ID}, []int64{
		descUsers[0].ID, descUsers[1].ID, descUsers[2].ID, descUsers[3].ID,
	})

	ascUsers, _, err := repo.ListWithFilters(ctx, pagination.PaginationParams{
		Page:      1,
		PageSize:  20,
		SortBy:    "total_recharged",
		SortOrder: "asc",
	}, filters)
	require.NoError(t, err)
	require.Len(t, ascUsers, 4)
	require.Equal(t, []int64{uFullRefund.ID, uPartialRefund.ID, uNoRefund.ID, uSubRefund.ID}, []int64{
		ascUsers[0].ID, ascUsers[1].ID, ascUsers[2].ID, ascUsers[3].ID,
	})
}
