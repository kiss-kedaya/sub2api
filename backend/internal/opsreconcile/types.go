package opsreconcile

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

const (
	// DefaultLockTimeout guards production queries against waiting behind
	// long-running traffic and building a lock queue on hot tables.
	DefaultLockTimeout = 5 * time.Second

	// DefaultStatementTimeout bounds individual statements during ops runs.
	DefaultStatementTimeout = 60 * time.Second

	// MaxPGIdentifierLen is PostgreSQL's NAMEDATALEN - 1 byte limit.
	MaxPGIdentifierLen = 63

	// CostPrecision is the decimal scale of usage_logs.actual_cost (DECIMAL(20,10)).
	CostPrecision int32 = 10

	// BalancePrecision is the decimal scale of users.balance, redeem_codes.value,
	// and api_keys.quota_used (DECIMAL(20,8)).
	BalancePrecision int32 = 8

	// RatePrecision is the decimal scale of rate_multiplier (DECIMAL(10,4)).
	RatePrecision int32 = 4
)

var (
	// runIDPattern strictly validates run IDs embedded into audit/backup table names.
	runIDPattern = regexp.MustCompile(`^[a-z0-9_]{1,40}$`)

	// ErrInvalidRunID indicates a run_id failing ^[a-z0-9_]{1,40}$ validation.
	ErrInvalidRunID = errors.New("invalid run_id: must match ^[a-z0-9_]{1,40}$")

	// ErrReconciliationFailed indicates one or more post-mutation assertions failed
	// and the transaction was aborted and rolled back.
	ErrReconciliationFailed = errors.New("reconciliation assertion failed")
)

// ExecutionMode controls whether a workflow executes inside a rolled-back
// dry-run transaction, commits changes, or rolls back a previously applied run.
type ExecutionMode string

const (
	ModeDryRun   ExecutionMode = "dry-run"
	ModeApply    ExecutionMode = "apply"
	ModeRollback ExecutionMode = "rollback"
)

// Validate returns an error if the mode is unrecognized.
func (m ExecutionMode) Validate() error {
	switch m {
	case ModeDryRun, ModeApply, ModeRollback:
		return nil
	default:
		return fmt.Errorf("invalid execution mode %q (expected dry-run, apply, or rollback)", m)
	}
}

// ValidateRunID strictly validates run_id against ^[a-z0-9_]{1,40}$.
func ValidateRunID(runID string) error {
	if !runIDPattern.MatchString(runID) {
		return fmt.Errorf("%w: got %q", ErrInvalidRunID, runID)
	}
	return nil
}

// buildSafeTableName constructs a validated, injection-safe PostgreSQL table
// identifier from a fixed prefix, validated runID, and fixed suffix.
func buildSafeTableName(prefix, runID, suffix string) (string, error) {
	if err := ValidateRunID(runID); err != nil {
		return "", err
	}
	name := prefix + runID + "_" + suffix
	if !isSafePGIdent(name) {
		return "", fmt.Errorf("unsafe table identifier %q", name)
	}
	if len(name) > MaxPGIdentifierLen {
		return "", fmt.Errorf("table identifier %q length %d exceeds PostgreSQL %d-byte limit; shorten --run-id", name, len(name), MaxPGIdentifierLen)
	}
	return name, nil
}

func isSafePGIdent(ident string) bool {
	if ident == "" {
		return false
	}
	for i := 0; i < len(ident); i++ {
		c := ident[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '_' {
			if i == 0 && c >= '0' && c <= '9' {
				return false
			}
			continue
		}
		return false
	}
	return true
}

// applyTxTimeouts configures transaction-local lock and statement timeouts.
func applyTxTimeouts(ctx context.Context, tx *sql.Tx, lockTimeout, stmtTimeout time.Duration) error {
	if lockTimeout <= 0 {
		lockTimeout = DefaultLockTimeout
	}
	if stmtTimeout <= 0 {
		stmtTimeout = DefaultStatementTimeout
	}
	var applied string
	if err := tx.QueryRowContext(ctx, `SELECT set_config('lock_timeout', $1, true)`, formatPGDuration(lockTimeout)).Scan(&applied); err != nil {
		return fmt.Errorf("set local lock_timeout: %w", err)
	}
	if err := tx.QueryRowContext(ctx, `SELECT set_config('statement_timeout', $1, true)`, formatPGDuration(stmtTimeout)).Scan(&applied); err != nil {
		return fmt.Errorf("set local statement_timeout: %w", err)
	}
	return nil
}

func formatPGDuration(d time.Duration) string {
	ms := d.Milliseconds()
	if ms < 1 {
		ms = 1
	}
	return fmt.Sprintf("%dms", ms)
}

func parseDecimalText(raw string) (decimal.Decimal, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return decimal.Zero, nil
	}
	return decimal.NewFromString(trimmed)
}

// ComputeRepricedCost returns ROUND(total_cost * to_rate, 10), matching PostgreSQL
// ROUND((total_cost * to_rate)::numeric, 10) (half-away-from-zero).
func ComputeRepricedCost(totalCost, toRate decimal.Decimal) decimal.Decimal {
	return totalCost.Mul(toRate).Round(CostPrecision)
}

// ComputeRowRefund returns actual_cost - new_actual_cost at 10-decimal precision.
func ComputeRowRefund(actualCost, newActualCost decimal.Decimal) decimal.Decimal {
	return actualCost.Sub(newActualCost).Round(CostPrecision)
}

// RoundBalanceAmount rounds an accumulated USD refund to 8 decimal places
// matching users.balance / redeem_codes.value / api_keys.quota_used.
func RoundBalanceAmount(amount decimal.Decimal) decimal.Decimal {
	return amount.Round(BalancePrecision)
}

// CheckTableExists verifies whether a backup table exists in the current search_path.
func checkTableExists(ctx context.Context, tx *sql.Tx, tableName string) (bool, error) {
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT to_regclass($1) IS NOT NULL`, tableName).Scan(&exists); err != nil {
		return false, fmt.Errorf("check table %s existence: %w", tableName, err)
	}
	return exists, nil
}
