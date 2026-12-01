//go:build unit

package repository

import (
	"context"
	"database/sql"
	"testing"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

type usageBillingBonusStub struct {
	expectedTx *sql.Tx
	calls      []service.SubsiteBonusDebitInput
	result     *service.SubsiteBonusMutationResult
	err        error
}

func (s *usageBillingBonusStub) GetWallet(_ context.Context, _, _ int64) (*service.SubsiteBonusWallet, error) {
	panic("unexpected GetWallet call")
}

func (s *usageBillingBonusStub) GetBalance(_ context.Context, _, _ int64) (decimal.Decimal, error) {
	panic("unexpected GetBalance call")
}

func (s *usageBillingBonusStub) CreditFromRedeemAtomic(_ context.Context, _ service.SubsiteBonusCreditInput) (*service.SubsiteBonusMutationResult, error) {
	panic("unexpected CreditFromRedeemAtomic call")
}

func (s *usageBillingBonusStub) DebitForConsumptionAtomic(ctx context.Context, input service.SubsiteBonusDebitInput) (*service.SubsiteBonusMutationResult, error) {
	if s.expectedTx != nil {
		if gotTx := bonusSQLTxFromContext(ctx); gotTx != s.expectedTx {
			return nil, sql.ErrTxDone
		}
	}
	s.calls = append(s.calls, input)
	if s.err != nil {
		return nil, s.err
	}
	return s.result, nil
}

func (s *usageBillingBonusStub) ListLedger(_ context.Context, _ service.SubsiteBonusLedgerFilter) ([]service.SubsiteBonusLedgerEntry, *pagination.PaginationResult, error) {
	panic("unexpected ListLedger call")
}

func TestApplyUsageBillingEffects_BonusOnlyDebitsSubsiteBonusAndSkipsUsersBalance(t *testing.T) {
	ctx := context.Background()
	db, mock, err := sqlmock.New()
	require.NoError(t, err)
	defer func() { _ = db.Close() }()

	mock.ExpectBegin()
	tx, err := db.BeginTx(ctx, nil)
	require.NoError(t, err)
	// Crucially: NO SQL statements expected against users.balance or billing_balance_settlements!
	mock.ExpectCommit()

	subID := int64(10)
	bonusStub := &usageBillingBonusStub{
		expectedTx: tx,
		result: &service.SubsiteBonusMutationResult{
			Applied:       true,
			Deducted:      decimal.NewFromFloat(1.25),
			BalanceBefore: decimal.NewFromFloat(1.25),
			BalanceAfter:  decimal.Zero,
			LedgerID:      77,
		},
	}

	repo := &usageBillingRepository{
		subsiteBonusRepo:       bonusStub,
		mergeBalanceSettlement: true, // Even with merge settlement enabled, bonus_only skips users.balance & settlements
	}
	result := &service.UsageBillingApplyResult{Applied: true}
	err = repo.applyUsageBillingEffects(ctx, tx, &service.UsageBillingCommand{
		RequestID:            "req-bonus-only-1",
		UserID:               101,
		APIKeyID:             11,
		SubsiteID:            &subID,
		SubsiteSelfOperated:  true,
		SubsiteFundingMode:   service.SubsiteFundingModeBonusOnly,
		SubsiteBonusCost:     3.50,
		BalanceCost:          3.50, // Defense in depth: ignored when SubsiteFundingModeBonusOnly
		BalancePreauthorized: true,
	}, result)
	require.NoError(t, err)
	require.Nil(t, result.NewBalance)
	require.False(t, result.BalanceSettlementDeferred)
	require.False(t, result.BalanceFinalizationPending)
	require.InDelta(t, 1.25, result.SubsiteBonusDeducted, 1e-9)
	require.NotNil(t, result.SubsiteBonusAfter)
	require.InDelta(t, 0.0, *result.SubsiteBonusAfter, 1e-9)

	require.Len(t, bonusStub.calls, 1)
	require.Equal(t, subID, bonusStub.calls[0].SubsiteID)
	require.Equal(t, int64(101), bonusStub.calls[0].UserID)
	require.Equal(t, "3.5", bonusStub.calls[0].Amount.String())
	require.True(t, bonusStub.calls[0].AllowPartialClamp)

	require.NoError(t, tx.Commit())
	require.NoError(t, mock.ExpectationsWereMet())
}
