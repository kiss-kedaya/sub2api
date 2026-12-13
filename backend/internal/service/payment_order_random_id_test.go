//go:build unit

package service

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/stretchr/testify/require"
)

func TestCreateOrderInTx_AssignsRandomTenDigitIDAndRechargeCode(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)

	user, err := client.User.Create().
		SetEmail("rand-order@example.invalid").
		SetPasswordHash("hash").
		SetUsername("rand-user").
		Save(ctx)
	require.NoError(t, err)

	svc := &PaymentService{entClient: client}
	cfg := &PaymentConfig{MaxPendingOrders: 10, OrderTimeoutMin: 30}
	actor := &User{ID: user.ID, Email: user.Email, Username: user.Username}
	req := CreateOrderRequest{
		UserID:      user.ID,
		PaymentType: payment.TypeAlipay,
		OrderType:   payment.OrderTypeBalance,
		ClientIP:    "127.0.0.1",
		SrcHost:     "app.example.invalid",
	}

	first, err := svc.createOrderInTx(ctx, req, actor, nil, cfg, 50, 50, 0, 50, nil)
	require.NoError(t, err)
	second, err := svc.createOrderInTx(ctx, req, actor, nil, cfg, 50, 50, 0, 50, nil)
	require.NoError(t, err)

	for _, o := range []*struct {
		id           int64
		rechargeCode string
	}{{first.ID, first.RechargeCode}, {second.ID, second.RechargeCode}} {
		require.GreaterOrEqual(t, o.id, payment.RandomOrderIDMin)
		require.LessOrEqual(t, o.id, payment.RandomOrderIDMax)
		require.True(t, strings.HasPrefix(o.rechargeCode, fmt.Sprintf("PAY-%d-", o.id)))
		require.LessOrEqual(t, len(o.rechargeCode), 32)
	}
	require.NotEqual(t, first.ID, second.ID)
	require.NotEqual(t, first.ID+1, second.ID)
}

func TestCreateOrderInTx_RetriesOnExistingRandomOrderIDCollision(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)

	user, err := client.User.Create().
		SetEmail("collide@example.invalid").
		SetPasswordHash("hash").
		SetUsername("collide-user").
		Save(ctx)
	require.NoError(t, err)

	const occupiedID int64 = 2_345_678_901
	const freshID int64 = 3_456_789_012

	_, err = CreatePaymentOrder(ctx, client, &PaymentOrder{
		ID:             occupiedID,
		UserID:         user.ID,
		UserEmail:      user.Email,
		UserName:       user.Username,
		Amount:         10,
		PayAmount:      10,
		FeeRate:        0,
		RechargeCode:   "PAY-OCCUPIED-1",
		OutTradeNo:     "sub2_occupied_1",
		PaymentType:    payment.TypeAlipay,
		PaymentTradeNo: "",
		OrderType:      payment.OrderTypeBalance,
		Status:         OrderStatusCompleted,
		ExpiresAt:      time.Now().Add(time.Hour),
		ClientIP:       "127.0.0.1",
		SrcHost:        "app.example.invalid",
	})
	require.NoError(t, err)

	var calls atomic.Int32
	svc := &PaymentService{
		entClient: client,
		orderIDGen: func() (int64, error) {
			if calls.Add(1) <= 2 {
				return occupiedID, nil
			}
			return freshID, nil
		},
	}

	order, err := svc.createOrderInTx(
		ctx,
		CreateOrderRequest{
			UserID:      user.ID,
			PaymentType: payment.TypeAlipay,
			OrderType:   payment.OrderTypeBalance,
			ClientIP:    "127.0.0.1",
			SrcHost:     "app.example.invalid",
		},
		&User{ID: user.ID, Email: user.Email, Username: user.Username},
		nil,
		&PaymentConfig{MaxPendingOrders: 5, OrderTimeoutMin: 30},
		20, 20, 0, 20, nil,
	)
	require.NoError(t, err)
	require.Equal(t, int32(3), calls.Load())
	require.Equal(t, freshID, order.ID)
	require.True(t, strings.HasPrefix(order.RechargeCode, fmt.Sprintf("PAY-%d-", freshID)))
}

func TestOrderLists_SortChronologicallyEvenWhenNewerOrderHasSmallerRandomID(t *testing.T) {
	ctx := context.Background()
	client := newPaymentConfigServiceTestClient(t)

	user, err := client.User.Create().
		SetEmail("chronological@example.invalid").
		SetPasswordHash("hash").
		SetUsername("chrono-user").
		Save(ctx)
	require.NoError(t, err)

	olderTime := time.Now().Add(-2 * time.Hour).UTC().Truncate(time.Second)
	newerTime := time.Now().Add(-1 * time.Hour).UTC().Truncate(time.Second)

	olderOrder, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		ID:             9_000_000_001,
		UserID:         user.ID,
		UserEmail:      user.Email,
		UserName:       user.Username,
		Amount:         10,
		PayAmount:      10,
		FeeRate:        0,
		RechargeCode:   "PAY-9000000001-1",
		OutTradeNo:     "sub2_chrono_old",
		PaymentType:    payment.TypeAlipay,
		PaymentTradeNo: "",
		OrderType:      payment.OrderTypeBalance,
		Status:         OrderStatusCompleted,
		ExpiresAt:      olderTime.Add(time.Hour),
		CreatedAt:      olderTime,
		ClientIP:       "127.0.0.1",
		SrcHost:        "app.example.invalid",
	})
	require.NoError(t, err)

	newerOrder, err := CreatePaymentOrder(ctx, client, &PaymentOrder{
		ID:             1_000_000_002,
		UserID:         user.ID,
		UserEmail:      user.Email,
		UserName:       user.Username,
		Amount:         20,
		PayAmount:      20,
		FeeRate:        0,
		RechargeCode:   "PAY-1000000002-1",
		OutTradeNo:     "sub2_chrono_new",
		PaymentType:    payment.TypeAlipay,
		PaymentTradeNo: "",
		OrderType:      payment.OrderTypeBalance,
		Status:         OrderStatusCompleted,
		ExpiresAt:      newerTime.Add(time.Hour),
		CreatedAt:      newerTime,
		ClientIP:       "127.0.0.1",
		SrcHost:        "app.example.invalid",
	})
	require.NoError(t, err)

	svc := &PaymentService{entClient: client}
	userOrders, total, err := svc.GetUserOrders(ctx, user.ID, OrderListParams{Page: 1, PageSize: 10})
	require.NoError(t, err)
	require.Equal(t, 2, total)
	require.Equal(t, []int64{newerOrder.ID, olderOrder.ID}, []int64{userOrders[0].ID, userOrders[1].ID})

	adminOrders, adminTotal, err := svc.AdminListOrders(ctx, user.ID, OrderListParams{Page: 1, PageSize: 10})
	require.NoError(t, err)
	require.Equal(t, 2, adminTotal)
	require.Equal(t, []int64{newerOrder.ID, olderOrder.ID}, []int64{adminOrders[0].ID, adminOrders[1].ID})
}
