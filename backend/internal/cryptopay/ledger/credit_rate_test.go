package ledger

import (
	"context"
	"errors"
	"math/big"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/cryptopay/scanner"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type stubCreditRateProvider struct {
	quote CreditRateQuote
	err   error
	calls int
}

func (s *stubCreditRateProvider) Quote(context.Context) (CreditRateQuote, error) {
	s.calls++
	if s.err != nil {
		return CreditRateQuote{}, s.err
	}
	return s.quote, nil
}

func TestStablecoinCreditUsesDynamicRateAndKeepsPendingOnFailure(t *testing.T) {
	db := nativeDepositDB(t)
	creditor := &countingCreditor{}
	l := New(db, creditor, fixedResolver{userID: 42, ours: true}, 0.001, 10000, 6.7)
	rateErr := errors.New("okx c2c unreachable")
	provider := &stubCreditRateProvider{err: rateErr}
	l.SetCreditRateProvider(provider)

	transfer := scanner.Transfer{
		Chain: "bsc", TxHash: "0xokxtoken", LogIndex: 1,
		From: "0xsender", To: "0xdeposit",
		Token:  "0x55d398326f99059ff775485246999027b3197955",
		Amount: big.NewInt(10_000_000), BlockNumber: 100, BlockHash: "0xblock",
	}

	// Outage fails closed and records pending so the deposit is never lost.
	credited, err := l.Process(t.Context(), transfer, 6)
	require.ErrorIs(t, err, rateErr)
	require.False(t, credited)
	require.Zero(t, creditor.calls)

	var status string
	require.NoError(t, db.QueryRow(`SELECT status FROM deposit_transactions WHERE tx_hash = '0xokxtoken'`).Scan(&status))
	require.Equal(t, "pending", status)

	// Next pass recovers with OKX C2C lowest-10 average 6.617 => 10 * 6.617 = 66.17.
	observedAt := time.Date(2026, 12, 2, 12, 0, 0, 0, time.UTC)
	provider.err = nil
	provider.quote = CreditRateQuote{
		Rate:   decimal.RequireFromString("6.617"),
		At:     observedAt,
		Source: "okx_c2c",
	}
	credited, err = l.Process(t.Context(), transfer, 6)
	require.NoError(t, err)
	require.True(t, credited)
	require.Equal(t, 1, creditor.calls)
	require.InDelta(t, 66.17, creditor.requests[0].CreditUSDT, 1e-9)
	require.Equal(t, "6.617", creditor.requests[0].CreditRate)
	require.Equal(t, "okx_c2c", creditor.requests[0].CreditRateSource)
	require.Equal(t, observedAt, creditor.requests[0].CreditRateAt)
}

func TestNativeCreditUsesDynamicRateAndFailsClosedOnRateError(t *testing.T) {
	db := nativeDepositDB(t)
	creditor := &countingCreditor{}
	l := New(db, creditor, fixedResolver{userID: 42, ours: true}, 0.001, 10000, 6.7)
	l.SetNativePricer(&stubPricer{price: decimal.NewFromInt(2000)})
	rateErr := errors.New("okx c2c unreachable")
	provider := &stubCreditRateProvider{err: rateErr}
	l.SetCreditRateProvider(provider)

	transfer := nativeLedgerTransfer(big.NewInt(1_000_000_000_000_000_000))
	credited, err := l.Process(t.Context(), transfer, 18)
	require.ErrorIs(t, err, rateErr)
	require.False(t, credited)
	require.Zero(t, creditor.calls)

	observedAt := time.Date(2026, 12, 2, 12, 5, 0, 0, time.UTC)
	provider.err = nil
	provider.quote = CreditRateQuote{
		Rate:   decimal.RequireFromString("6.617"),
		At:     observedAt,
		Source: "okx_c2c",
	}
	credited, err = l.Process(t.Context(), transfer, 18)
	require.NoError(t, err)
	require.True(t, credited)
	require.Equal(t, 1, creditor.calls)
	require.InDelta(t, 13234, creditor.requests[0].CreditUSDT, 1e-9)
	require.Equal(t, "6.617", creditor.requests[0].CreditRate)
	require.Equal(t, "okx_c2c", creditor.requests[0].CreditRateSource)
	require.Equal(t, observedAt, creditor.requests[0].CreditRateAt)
}

func TestStablecoinAndNativeCreditApplyDepositBonusRateAndAuditMetadata(t *testing.T) {
	db := nativeDepositDB(t)
	creditor := &countingCreditor{}
	l := New(db, creditor, fixedResolver{userID: 42, ours: true}, 0.001, 10000, 6.7)
	l.SetNativePricer(&stubPricer{price: decimal.NewFromInt(2000)})

	observedAt := time.Date(2026, 12, 3, 2, 22, 34, 0, time.UTC)
	// Base OKX C2C rate 6.606 with +1% bonus => exact 6.67206
	provider := &stubCreditRateProvider{
		quote: CreditRateQuote{
			Rate:         decimal.RequireFromString("6.67206"),
			BaseRate:     decimal.RequireFromString("6.606"),
			BonusPercent: 1,
			At:           observedAt,
			Source:       "okx_c2c",
		},
	}
	l.SetCreditRateProvider(provider)

	// 100 USDT * 6.67206 = 667.206 balance units (+6.606 bonus over 660.600 base).
	stable := scanner.Transfer{
		Chain: "bsc", TxHash: "0xbonusstable", LogIndex: 1,
		From: "0xsender", To: "0xdeposit",
		Token:  "0x55d398326f99059ff775485246999027b3197955",
		Amount: big.NewInt(100_000_000), BlockNumber: 101, BlockHash: "0xblock1",
	}
	credited, err := l.Process(t.Context(), stable, 6)
	require.NoError(t, err)
	require.True(t, credited)
	require.Len(t, creditor.requests, 1)
	require.InDelta(t, 667.206, creditor.requests[0].CreditUSDT, 1e-9)
	require.Equal(t, "6.67206", creditor.requests[0].CreditRate)
	require.Equal(t, "6.606", creditor.requests[0].CreditBaseRate)
	require.Equal(t, 1.0, creditor.requests[0].CreditBonusPercent)

	// 1 ETH ($2000 notional) * 6.67206 = 13344.12 balance units.
	native := nativeLedgerTransfer(big.NewInt(1_000_000_000_000_000_000))
	native.TxHash = "0xbonusnative"
	credited, err = l.Process(t.Context(), native, 18)
	require.NoError(t, err)
	require.True(t, credited)
	require.Len(t, creditor.requests, 2)
	require.InDelta(t, 13344.12, creditor.requests[1].CreditUSDT, 1e-9)
	require.Equal(t, "6.67206", creditor.requests[1].CreditRate)
	require.Equal(t, "6.606", creditor.requests[1].CreditBaseRate)
	require.Equal(t, 1.0, creditor.requests[1].CreditBonusPercent)
}
