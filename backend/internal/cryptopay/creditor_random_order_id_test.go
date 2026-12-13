package cryptopay

import (
	"math/big"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestCreditDeposit_GeneratesRandomOrderID(t *testing.T) {
	c, host, req := newCreditTest(t)
	require.NoError(t, c.CreditDeposit(t.Context(), req))

	orders := host.allOrders()
	require.Len(t, orders, 1)
	require.GreaterOrEqual(t, orders[0].ID, testRandomOrderIDMin)
	require.LessOrEqual(t, orders[0].ID, testRandomOrderIDMax)

	var linked int64
	require.NoError(t, c.db.QueryRow(`SELECT order_id FROM deposit_transactions WHERE log_index = $1`, req.LogIndex).Scan(&linked))
	require.Equal(t, orders[0].ID, linked)
}

func TestCreditDeposit_RetriesOnRandomOrderIDCollision(t *testing.T) {
	c, host, req := newCreditTest(t)
	ctx := t.Context()

	const collidingID int64 = 5_555_555_555
	const fallbackID int64 = 6_666_666_666

	// Seed an unrelated order occupying collidingID.
	host.seedOrder(&BalanceOrder{
		ID:          collidingID,
		UserID:      req.UserID,
		PaymentType: "alipay",
		OrderType:   BalanceOrderTypeBalance,
		Status:      BalanceOrderStatusCompleted,
	}, "sub2_existing_collision")

	var calls atomic.Int32
	c.orderIDGen = func() (int64, error) {
		if calls.Add(1) == 1 {
			return collidingID, nil
		}
		return fallbackID, nil
	}

	require.NoError(t, c.CreditDeposit(ctx, req))
	require.Equal(t, int32(2), calls.Load())

	created, err := host.GetBalanceOrder(ctx, fallbackID)
	require.NoError(t, err)
	require.Equal(t, BalanceOrderStatusCompleted, created.Status)
	require.Equal(t, 67.0, host.user(req.UserID).Balance)

	var linked int64
	require.NoError(t, c.db.QueryRow(`SELECT order_id FROM deposit_transactions WHERE log_index = $1`, req.LogIndex).Scan(&linked))
	require.Equal(t, fallbackID, linked)
}

func TestCreditDeposit_FailsAfterExhaustingCollidingOrderIDs(t *testing.T) {
	c, host, req := newCreditTest(t)
	ctx := t.Context()

	const collidingID int64 = 7_777_777_777
	host.seedOrder(&BalanceOrder{
		ID:          collidingID,
		UserID:      req.UserID,
		PaymentType: "alipay",
		OrderType:   BalanceOrderTypeBalance,
		Status:      BalanceOrderStatusCompleted,
	}, "sub2_existing_exhaust")

	var calls atomic.Int32
	c.orderIDGen = func() (int64, error) {
		calls.Add(1)
		return collidingID, nil
	}

	err := c.CreditDeposit(ctx, req)
	require.ErrorContains(t, err, "create order")
	require.Equal(t, int32(MaxOrderIDAllocationAttempts), calls.Load())

	// Second distinct deposit with a clean generator still succeeds.
	c.orderIDGen = nil
	req.LogIndex++
	req.Amount = big.NewInt(15_000_000)
	_, err = c.db.ExecContext(ctx, `INSERT INTO deposit_transactions
		(chain,tx_hash,log_index,from_address,to_address,token,amount,status,block_hash)
		VALUES($1,$2,$3,$4,$5,$6,$7,'pending',$8)`, req.Chain, req.TxHash, req.LogIndex,
		req.FromAddr, req.ToAddr, req.Token, "15", req.BlockHash)
	require.NoError(t, err)
	require.NoError(t, c.CreditDeposit(ctx, req))
}

func TestCreditDeposit_ConcurrentOutTradeNoStillResumesOnConstraint(t *testing.T) {
	c, host, req := newCreditTest(t)
	ctx := t.Context()

	// Seed the exact deposit order before CreditDeposit runs to confirm
	// idempotent resume works with a 10-digit random order ID.
	const existingID int64 = 8_888_888_888
	c.orderIDGen = func() (int64, error) { return existingID, nil }
	require.NoError(t, c.CreditDeposit(ctx, req))

	// A second call must resume the same order without minting a second balance.
	c.orderIDGen = func() (int64, error) { return 9_999_999_999, nil }
	require.NoError(t, c.CreditDeposit(ctx, req))
	require.Equal(t, 1, host.orderCount())
	require.Equal(t, 67.0, host.user(req.UserID).Balance)
	o := host.onlyOrder(t)
	require.Equal(t, existingID, o.ID)
}
