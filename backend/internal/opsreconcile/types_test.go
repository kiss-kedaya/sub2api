package opsreconcile

import (
	"crypto/sha256"
	"encoding/hex"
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

func TestResolveSchemaAndTableNameBuilders(t *testing.T) {
	t.Parallel()

	s, err := ResolveSchema("")
	require.NoError(t, err)
	require.Equal(t, DefaultSchema, s)

	s, err = ResolveSchema("app_tenant_1")
	require.NoError(t, err)
	require.Equal(t, "app_tenant_1", s)

	for _, bad := range []string{"1abc", "Public", "a-b", `public"; DROP SCHEMA x;--`, strings.Repeat("a", 64)} {
		_, err = ResolveSchema(bad)
		require.ErrorIs(t, err, ErrInvalidSchema, "expected invalid schema %q", bad)
	}

	rt, err := NewRefundTableNames("fix_rate_01")
	require.NoError(t, err)
	require.Equal(t, "public", rt.Schema)
	require.Equal(t, `"public"."ops_refund_fix_rate_01_meta"`, rt.Meta)
	require.Equal(t, `"public"."ops_refund_fix_rate_01_usage"`, rt.Usage)
	require.Equal(t, `"public"."ops_refund_fix_rate_01_users"`, rt.Users)
	require.Equal(t, `"public"."ops_refund_fix_rate_01_keys"`, rt.Keys)
	require.Equal(t, `"public"."ops_refund_fix_rate_01_rate_history"`, rt.RateHistory)

	mt, err := NewMergeTableNames("merge_01", "custom_ops")
	require.NoError(t, err)
	require.Equal(t, "custom_ops", mt.Schema)
	require.Equal(t, `"custom_ops"."ops_merge_merge_01_meta"`, mt.Meta)
	require.Equal(t, `"custom_ops"."ops_merge_merge_01_api_keys"`, mt.APIKeys)
	require.Equal(t, `"custom_ops"."ops_merge_merge_01_routes"`, mt.Routes)
	require.Equal(t, `"custom_ops"."ops_merge_merge_01_allowed"`, mt.Allowed)
	require.Equal(t, `"custom_ops"."ops_merge_merge_01_account_groups"`, mt.AccountGroups)
	require.Equal(t, `"custom_ops"."ops_merge_merge_01_group"`, mt.Group)

	// PG NAMEDATALEN-1 = 63 byte guard prevents silent identifier truncation.
	_, err = NewRefundTableNames(strings.Repeat("r", 39))
	require.NoError(t, err)
	_, err = NewRefundTableNames(strings.Repeat("r", 40))
	require.Error(t, err)
	require.Contains(t, err.Error(), "63-byte")

	_, err = NewMergeTableNames(strings.Repeat("m", 38))
	require.NoError(t, err)
	_, err = NewMergeTableNames(strings.Repeat("m", 39))
	require.Error(t, err)
	require.Contains(t, err.Error(), "63-byte")

	// Reject SQL injection run_ids and schemas.
	_, err = NewRefundTableNames("x;drop_table_users")
	require.ErrorIs(t, err, ErrInvalidRunID)
	_, err = NewMergeTableNames("ok_run", "public;drop")
	require.ErrorIs(t, err, ErrInvalidSchema)
}

func TestCostAndPerRowBillingRefundParity(t *testing.T) {
	t.Parallel()

	// Verify 10-decimal usage_logs cost vs 8-decimal quantized billing refund parity.
	// Suppose 10 rows each had old_actual_cost=0.0000000140 (billed 0.00000001 at 8 decimals)
	// and new_actual_cost=0.0000000070 (billed 0.00000001 at 8 decimals).
	// Raw 10-decimal sum would over-refund 10 * 0.0000000070 = 0.00000007 USD,
	// even though every row was billed 0.00000001 before and 0.00000001 after (0 overcharge!).
	oldCost := decimal.RequireFromString("0.0000000140")
	newCost := decimal.RequireFromString("0.0000000070")
	require.Equal(t, "0.0000000070", ComputeRowRefund(oldCost, newCost).StringFixed(CostPrecision))
	require.Equal(t, "0.00000000", ComputeRowBillingRefund(oldCost, newCost).StringFixed(BalancePrecision))

	// Normal case: old=0.1851851837 (billed 0.18518518), new=0.0925925918 (billed 0.09259259)
	totalCost := decimal.RequireFromString("0.1234567891")
	toRate := decimal.RequireFromString("0.7500")
	fromActual := decimal.RequireFromString("0.1851851837")
	recomputed := ComputeRepricedCost(totalCost, toRate)
	require.Equal(t, "0.0925925918", recomputed.StringFixed(CostPrecision))
	require.Equal(t, "0.09259259", ComputeRowBillingRefund(fromActual, recomputed).StringFixed(BalancePrecision))

	require.Equal(t, "refund:fix_01:run2:user42", RefundSourceRef("fix_01", 2, 42))
}

func TestResolveValidKeyHash(t *testing.T) {
	t.Parallel()

	validHex := strings.Repeat("a", 64)
	got, ok := ResolveValidKeyHash("  "+strings.ToUpper(validHex)+"  ", "")
	require.True(t, ok)
	require.Equal(t, validHex, got)

	// Malformed stored hash falls back to sha256(plaintext)
	plain := "sample-legacy-key"
	expectedSum := sha256.Sum256([]byte(plain))
	got, ok = ResolveValidKeyHash("not-a-valid-hash", plain)
	require.True(t, ok)
	require.Equal(t, hex.EncodeToString(expectedSum[:]), got)

	// Neither valid hash nor plaintext -> ok=false
	_, ok = ResolveValidKeyHash("malformed-short", "")
	require.False(t, ok)
	_, ok = ResolveValidKeyHash("", "")
	require.False(t, ok)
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

	// Reject >4 decimal places on from_rate / to_rate
	tooPreciseFrom := baseRefund
	tooPreciseFrom.FromRate = decimal.RequireFromString("2.12345")
	require.Error(t, tooPreciseFrom.Validate())
	require.Contains(t, tooPreciseFrom.Validate().Error(), "4 decimal")

	tooPreciseTo := baseRefund
	tooPreciseTo.ToRate = decimal.RequireFromString("1.00001")
	require.Error(t, tooPreciseTo.Validate())
	require.Contains(t, tooPreciseTo.Validate().Error(), "4 decimal")

	// Half-open [since, until) requires until > since (reject equal timestamps)
	equalWindow := baseRefund
	equalWindow.Until = t0
	require.Error(t, equalWindow.Validate())
	require.Contains(t, equalWindow.Validate().Error(), "strictly after")

	badRate := baseRefund
	badRate.ToRate = decimal.RequireFromString("2.0")
	require.Error(t, badRate.Validate())

	rollbackRefund := RepriceRefundOptions{RunID: "run_01", Mode: ModeRollback}
	require.NoError(t, rollbackRefund.Validate())

	syncOnlyRefund := RepriceRefundOptions{RunID: "run_01", Mode: ModeSyncRedisOnly}
	require.NoError(t, syncOnlyRefund.Validate())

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

	syncOnlyMerge := MergeGroupOptions{RunID: "merge_01", Mode: ModeSyncRedisOnly}
	require.NoError(t, syncOnlyMerge.Validate())
}
