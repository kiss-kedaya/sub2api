package cryptopay

import (
	"math/big"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/payment"
	"github.com/stretchr/testify/require"
)

func TestCreditDeposit_GeneratesRandomOrderID(t *testing.T) {
	c, req := newCreditTest(t)
	require.NoError(t, c.CreditDeposit(t.Context(), req))

	orders, err := c.entClient.PaymentOrder.Query().All(t.Context())
	require.NoError(t, err)
	require.Len(t, orders, 1)
	require.GreaterOrEqual(t, orders[0].ID, payment.RandomOrderIDMin)
	require.LessOrEqual(t, orders[0].ID, payment.RandomOrderIDMax)

	var linked int64
	require.NoError(t, c.db.QueryRow(`SELECT order_id FROM deposit_transactions WHERE log_index = $1`, req.LogIndex).Scan(&linked))
	require.Equal(t, orders[0].ID, linked)
}

func TestCreditDeposit_RetriesOnRandomOrderIDCollision(t *testing.T) {
	c, req := newCreditTest(t)
	ctx := t.Context()

	const collidingID int64 = 5_555_555_555
	const fallbackID int64 = 6_666_666_666

	// Seed an unrelated order occupying collidingID.
	_, err := c.entClient.PaymentOrder.Create().
		SetID(collidingID).
		SetUserID(req.UserID).
		SetUserEmail("other@example.invalid").
		SetUserName("other").
		SetAmount(10).
		SetPayAmount(10).
		SetFeeRate(0).
		SetRechargeCode("EXISTING-COLLISION").
		SetOutTradeNo("sub2_existing_collision").
		SetPaymentType(payment.TypeAlipay).
		SetPaymentTradeNo("").
		SetOrderType(payment.OrderTypeBalance).
		SetStatus(payment.OrderStatusCompleted).
		SetExpiresAt(time.Now().Add(time.Hour)).
		SetClientIP("127.0.0.1").
		SetSrcHost("example.invalid").
		Save(ctx)
	require.NoError(t, err)

	var calls atomic.Int32
	c.orderIDGen = func() (int64, error) {
		if calls.Add(1) == 1 {
			return collidingID, nil
		}
		return fallbackID, nil
	}

	require.NoError(t, c.CreditDeposit(ctx, req))
	require.Equal(t, int32(2), calls.Load())

	created, err := c.entClient.PaymentOrder.Get(ctx, fallbackID)
	require.NoError(t, err)
	require.Equal(t, payment.OrderStatusCompleted, created.Status)
	require.Equal(t, 67.0, c.entClient.User.GetX(ctx, req.UserID).Balance)

	var linked int64
	require.NoError(t, c.db.QueryRow(`SELECT order_id FROM deposit_transactions WHERE log_index = $1`, req.LogIndex).Scan(&linked))
	require.Equal(t, fallbackID, linked)
}

func TestCreditDeposit_FailsAfterExhaustingCollidingOrderIDs(t *testing.T) {
	c, req := newCreditTest(t)
	ctx := t.Context()

	const collidingID int64 = 7_777_777_777
	_, err := c.entClient.PaymentOrder.Create().
		SetID(collidingID).
		SetUserID(req.UserID).
		SetUserEmail("other@example.invalid").
		SetUserName("other").
		SetAmount(10).
		SetPayAmount(10).
		SetFeeRate(0).
		SetRechargeCode("EXISTING-EXHAUST").
		SetOutTradeNo("sub2_existing_exhaust").
		SetPaymentType(payment.TypeAlipay).
		SetPaymentTradeNo("").
		SetOrderType(payment.OrderTypeBalance).
		SetStatus(payment.OrderStatusCompleted).
		SetExpiresAt(time.Now().Add(time.Hour)).
		SetClientIP("127.0.0.1").
		SetSrcHost("example.invalid").
		Save(ctx)
	require.NoError(t, err)

	var calls atomic.Int32
	c.orderIDGen = func() (int64, error) {
		calls.Add(1)
		return collidingID, nil
	}

	err = c.CreditDeposit(ctx, req)
	require.ErrorContains(t, err, "create order")
	require.Equal(t, int32(payment.MaxOrderIDAllocationAttempts), calls.Load())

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
	c, req := newCreditTest(t)
	ctx := t.Context()

	// Seed the exact deposit order before CreditDeposit runs to confirm
	// idempotent resume works with a 10-digit random order ID.
	const existingID int64 = 8_888_888_888
	c.orderIDGen = func() (int64, error) { return existingID, nil }
	require.NoError(t, c.CreditDeposit(ctx, req))

	// A second call must resume the same order without minting a second balance.
	c.orderIDGen = func() (int64, error) { return 9_999_999_999, nil }
	require.NoError(t, c.CreditDeposit(ctx, req))
	require.Equal(t, 1, c.entClient.PaymentOrder.Query().CountX(ctx))
	require.Equal(t, 67.0, c.entClient.User.GetX(ctx, req.UserID).Balance)
	o := c.entClient.PaymentOrder.Query().OnlyX(ctx)
	require.Equal(t, existingID, o.ID)
}
