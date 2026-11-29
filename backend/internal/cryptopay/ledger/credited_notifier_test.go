package ledger

import (
	"context"
	"sync"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/cryptopay/scanner"
	"github.com/stretchr/testify/require"
)

func TestLedgerSetCreditedNotifierFiresOncePerDeposit(t *testing.T) {
	l, mock, _ := newProvisionalLedger(t, 0)
	var mu sync.Mutex
	var events []bool
	l.SetCreditedNotifier(func(_ context.Context, _ scanner.Transfer, decimals int, userID int64, creditUSDT float64, provisional bool) {
		mu.Lock()
		defer mu.Unlock()
		require.Equal(t, 6, decimals)
		require.Equal(t, int64(42), userID)
		require.Equal(t, 10.0, creditUSDT)
		events = append(events, provisional)
	})

	// 1) Provisional credit fires once (provisional=true), and final Process
	// replay after provisional credit does NOT fire a second time.
	tr := depositTransfer(10_000_000)
	expectDepositState(mock, tr, stateRows())
	mock.ExpectExec(`INSERT INTO deposit_transactions`).
		WithArgs(tr.Chain, tr.TxHash, tr.LogIndex, tr.From, tr.To, tr.Token, "10", tr.BlockNumber, tr.BlockHash).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec(`(?s)UPDATE deposit_transactions\s+SET status = 'credited'.*AND status = 'pending'`).
		WithArgs(tr.Chain, tr.TxHash, tr.LogIndex, true).
		WillReturnResult(sqlmock.NewResult(0, 1))

	credited, err := l.ProcessProvisional(t.Context(), tr, 6)
	require.NoError(t, err)
	require.True(t, credited)

	expectDepositState(mock, tr, stateRows().AddRow("credited", 88, 42, 10.0, "", nil, ""))
	credited, err = l.Process(t.Context(), tr, 6)
	require.NoError(t, err)
	require.False(t, credited)

	// 2) Final-only credit (instant credit disabled) fires once (provisional=false).
	l.SetInstantCredit(false, 0)
	tr2 := depositTransfer(10_000_000)
	tr2.LogIndex = 9
	expectDepositState(mock, tr2, stateRows())
	mock.ExpectExec(`INSERT INTO deposit_transactions`).
		WithArgs(tr2.Chain, tr2.TxHash, tr2.LogIndex, tr2.From, tr2.To, tr2.Token, "10", tr2.BlockNumber, tr2.BlockHash).
		WillReturnResult(sqlmock.NewResult(1, 1))
	mock.ExpectExec(`(?s)UPDATE deposit_transactions\s+SET status = 'credited'.*AND status = 'pending'`).
		WithArgs(tr2.Chain, tr2.TxHash, tr2.LogIndex, false).
		WillReturnResult(sqlmock.NewResult(0, 1))

	credited, err = l.Process(t.Context(), tr2, 6)
	require.NoError(t, err)
	require.True(t, credited)

	mu.Lock()
	require.Equal(t, []bool{true, false}, events)
	mu.Unlock()
	require.NoError(t, mock.ExpectationsWereMet())
}
