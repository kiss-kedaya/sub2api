package opsreconcile

import (
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/require"
)

func TestValidateRunID(t *testing.T) {
	t.Parallel()

	valid := []string{
		"a",
		"run_01",
		"20261209_fix_rate",
		strings.Repeat("a", 38),
		strings.Repeat("b", 39),
		strings.Repeat("z", 40),
		"0123456789_abcdef",
	}
	for _, id := range valid {
		require.NoError(t, ValidateRunID(id), "expected valid run_id %q", id)
	}

	invalid := []string{
		"",
		"Run_01",
		"run-01",
		"run 01",
		"run;drop_table",
		"run'or'1=1",
		"run.01",
		"run/01",
		strings.Repeat("a", 41),
	}
	for _, id := range invalid {
		err := ValidateRunID(id)
		require.ErrorIs(t, err, ErrInvalidRunID, "expected invalid run_id %q", id)
	}
}

func TestTableNameBuildersAndPGLimit(t *testing.T) {
	t.Parallel()

	rt, err := NewRefundTableNames("fix_rate_01")
	require.NoError(t, err)
	require.Equal(t, "ops_refund_fix_rate_01_meta", rt.Meta)
	require.Equal(t, "ops_refund_fix_rate_01_usage", rt.Usage)
	require.Equal(t, "ops_refund_fix_rate_01_users", rt.Users)
	require.Equal(t, "ops_refund_fix_rate_01_keys", rt.Keys)
	require.Equal(t, "ops_refund_fix_rate_01_rate_history", rt.RateHistory)

	mt, err := NewMergeTableNames("merge_01")
	require.NoError(t, err)
	require.Equal(t, "ops_merge_merge_01_meta", mt.Meta)
	require.Equal(t, "ops_merge_merge_01_api_keys", mt.APIKeys)
	require.Equal(t, "ops_merge_merge_01_routes", mt.Routes)
	require.Equal(t, "ops_merge_merge_01_allowed", mt.Allowed)
	require.Equal(t, "ops_merge_merge_01_account_groups", mt.AccountGroups)
	require.Equal(t, "ops_merge_merge_01_group", mt.Group)

	// PG NAMEDATALEN-1 = 63 byte guard prevents silent identifier truncation.
	// ops_refund_<39>_rate_history = 11+39+13 = 63 (OK), 40 -> 64 (rejected).
	_, err = NewRefundTableNames(strings.Repeat("r", 39))
	require.NoError(t, err)
	_, err = NewRefundTableNames(strings.Repeat("r", 40))
	require.Error(t, err)
	require.Contains(t, err.Error(), "63-byte")

	// ops_merge_<38>_account_groups = 10+38+15 = 63 (OK), 39 -> 64 (rejected).
	_, err = NewMergeTableNames(strings.Repeat("m", 38))
	require.NoError(t, err)
	_, err = NewMergeTableNames(strings.Repeat("m", 39))
	require.Error(t, err)
	require.Contains(t, err.Error(), "63-byte")

	// Reject SQL injection run_ids.
	_, err = NewRefundTableNames("x;drop_table_users")
	require.ErrorIs(t, err, ErrInvalidRunID)
	_, err = NewMergeTableNames("x--comment")
	require.ErrorIs(t, err, ErrInvalidRunID)
}

func TestCostAndRefundMath(t *testing.T) {
	t.Parallel()

	totalCost := decimal.RequireFromString("0.1234567891")
	toRate := decimal.RequireFromString("0.7500")
	fromActual := decimal.RequireFromString("0.1851851837") // 1.5x

	newCost := ComputeRepricedCost(totalCost, toRate)
	require.Equal(t, "0.0925925918", newCost.StringFixed(CostPrecision))

	rowRefund := ComputeRowRefund(fromActual, newCost)
	require.Equal(t, "0.0925925919", rowRefund.StringFixed(CostPrecision))

	balRefund := RoundBalanceAmount(rowRefund)
	require.Equal(t, "0.09259259", balRefund.StringFixed(BalancePrecision))

	require.Equal(t, "refund:fix_01:run2:user42", RefundSourceRef("fix_01", 2, 42))
}

func TestOptionsValidation(t *testing.T) {
	t.Parallel()

	t0 := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	t1 := t0.Add(2 * time.Hour)

	baseRefund := RepriceRefundOptions{
		RunID:    "run_01",
		GroupID:  101,
		FromRate: decimal.RequireFromString("2.0"),
		ToRate:   decimal.RequireFromString("1.0"),
		Since:    t0,
		Until:    t1,
		Mode:     ModeDryRun,
	}
	require.NoError(t, baseRefund.Validate())

	badRate := baseRefund
	badRate.ToRate = decimal.RequireFromString("2.0")
	require.Error(t, badRate.Validate())

	badWindow := baseRefund
	badWindow.Until = t0.Add(-time.Minute)
	require.Error(t, badWindow.Validate())

	rollbackRefund := RepriceRefundOptions{
		RunID: "run_01",
		Mode:  ModeRollback,
	}
	require.NoError(t, rollbackRefund.Validate())

	baseMerge := MergeGroupOptions{
		RunID:         "merge_01",
		SourceGroupID: 101,
		TargetGroupID: 102,
		Mode:          ModeDryRun,
	}
	require.NoError(t, baseMerge.Validate())

	sameGroup := baseMerge
	sameGroup.TargetGroupID = 101
	require.Error(t, sameGroup.Validate())

	rollbackMerge := MergeGroupOptions{
		RunID: "merge_01",
		Mode:  ModeRollback,
	}
	require.NoError(t, rollbackMerge.Validate())
}
