package opsreconcile

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

const (
	// DefaultSchema pins all table references when no custom schema is configured.
	DefaultSchema = "public"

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
	// and api_keys.quota_used (DECIMAL(20,8)), matching service.UsageBillingMonetaryScale.
	BalancePrecision int32 = 8

	// RatePrecision is the decimal scale of rate_multiplier (DECIMAL(10,4)).
	RatePrecision int32 = 4
)

var (
	// runIDPattern strictly validates run IDs embedded into audit/backup table names.
	runIDPattern = regexp.MustCompile(`^[a-z0-9_]{1,40}$`)

	// schemaNamePattern strictly validates PostgreSQL schema identifiers.
	schemaNamePattern = regexp.MustCompile(`^[a-z_][a-z0-9_]{0,62}$`)

	// sha256HexPattern validates 64-char lowercase SHA-256 hex digests.
	sha256HexPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

	// ErrInvalidRunID indicates a run_id failing ^[a-z0-9_]{1,40}$ validation.
	ErrInvalidRunID = errors.New("invalid run_id: must match ^[a-z0-9_]{1,40}$")

	// ErrInvalidSchema indicates an invalid PostgreSQL schema name.
	ErrInvalidSchema = errors.New("invalid schema: must match ^[a-z_][a-z0-9_]{0,62}$")

	// ErrReconciliationFailed indicates one or more post-mutation assertions failed
	// and the transaction was aborted and rolled back.
	ErrReconciliationFailed = errors.New("reconciliation assertion failed")

	// ErrRollbackDrift indicates post-run edits modified rows managed by this run,
	// so rollback aborted rather than overwriting newer changes.
	ErrRollbackDrift = errors.New("post-run drift detected; rollback aborted")
)

// ExecutionMode controls how a workflow executes.
type ExecutionMode string

const (
	ModeDryRun        ExecutionMode = "dry-run"
	ModeApply         ExecutionMode = "apply"
	ModeRollback      ExecutionMode = "rollback"
	ModeSyncRedisOnly ExecutionMode = "sync-redis-only"
)

// Validate returns an error if the mode is unrecognized.
func (m ExecutionMode) Validate() error {
	switch m {
	case ModeDryRun, ModeApply, ModeRollback, ModeSyncRedisOnly:
		return nil
	default:
		return fmt.Errorf("invalid execution mode %q (expected dry-run, apply, rollback, or sync-redis-only)", m)
	}
}

// ValidateRunID strictly validates run_id against ^[a-z0-9_]{1,40}$.
func ValidateRunID(runID string) error {
	if !runIDPattern.MatchString(runID) {
		return fmt.Errorf("%w: got %q", ErrInvalidRunID, runID)
	}
	return nil
}

// ResolveSchema validates schema (defaulting empty to "public") and returns the
// normalized lowercase schema name.
func ResolveSchema(schema string) (string, error) {
	trimmed := strings.TrimSpace(schema)
	if trimmed == "" {
		return DefaultSchema, nil
	}
	if !schemaNamePattern.MatchString(trimmed) {
		return "", fmt.Errorf("%w: got %q", ErrInvalidSchema, schema)
	}
	return trimmed, nil
}

// quotePGIdent quotes an already-validated safe PostgreSQL identifier.
func quotePGIdent(ident string) string {
	return `"` + ident + `"`
}

// mustQualifyAppTable returns `"schema"."table"` for a static application table
// name using an already-validated schema.
func mustQualifyAppTable(schema, table string) string {
	return quotePGIdent(schema) + "." + quotePGIdent(table)
}

// buildSafeTableName constructs a validated, injection-safe qualified PostgreSQL
// table identifier (`"schema"."<prefix><runID>_<suffix>"`) while enforcing
// PostgreSQL's 63-byte NAMEDATALEN - 1 identifier limit.
func buildSafeTableName(schema, prefix, runID, suffix string) (string, error) {
	if err := ValidateRunID(runID); err != nil {
		return "", err
	}
	resolvedSchema, err := ResolveSchema(schema)
	if err != nil {
		return "", err
	}
	name := prefix + runID + "_" + suffix
	if !isSafePGIdent(name) {
		return "", fmt.Errorf("unsafe table identifier %q", name)
	}
	if len(name) > MaxPGIdentifierLen {
		return "", fmt.Errorf("table identifier %q length %d exceeds PostgreSQL %d-byte limit; shorten --run-id", name, len(name), MaxPGIdentifierLen)
	}
	return quotePGIdent(resolvedSchema) + "." + quotePGIdent(name), nil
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

// ValidateRateScale ensures a rate_multiplier fits DECIMAL(10,4) without truncation.
func ValidateRateScale(name string, rate decimal.Decimal) error {
	if !rate.Equal(rate.Round(RatePrecision)) {
		return fmt.Errorf("%s (%s) exceeds %d decimal places", name, rate.String(), RatePrecision)
	}
	return nil
}

// ResolveValidKeyHash returns a validated 64-char lowercase SHA-256 hex digest
// from storedHash (if valid), falling back to SHA-256(plaintextKey) if storedHash
// is empty or malformed. Returns ok=false if neither yields a valid hash.
func ResolveValidKeyHash(storedHash, plaintextKey string) (string, bool) {
	normalized := strings.ToLower(strings.TrimSpace(storedHash))
	if sha256HexPattern.MatchString(normalized) {
		return normalized, true
	}
	if plaintextKey != "" {
		sum := sha256.Sum256([]byte(plaintextKey))
		return hex.EncodeToString(sum[:]), true
	}
	return "", false
}

// applyTxSessionSettings pins transaction-local search_path to the validated
// schema (so PostgreSQL triggers such as enqueue_api_key_auth_cache_invalidation
// and enqueue_live_balance_adjustment stay scoped to --schema) and configures
// transaction-local lock and statement timeouts.
func applyTxSessionSettings(ctx context.Context, tx *sql.Tx, schema string, lockTimeout, stmtTimeout time.Duration) error {
	resolvedSchema, err := ResolveSchema(schema)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, fmt.Sprintf(`SET LOCAL search_path = %s, pg_catalog`, quotePGIdent(resolvedSchema))); err != nil {
		return fmt.Errorf("set local search_path: %w", err)
	}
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

// ComputeRowRefund returns the raw 10-decimal usage_logs cost difference
// (actual_cost - new_actual_cost).
func ComputeRowRefund(actualCost, newActualCost decimal.Decimal) decimal.Decimal {
	return actualCost.Sub(newActualCost).Round(CostPrecision)
}

// ComputeRowBillingRefund computes the exact 8-decimal balance/quota refund for
// one usage row by subtracting the 8-decimal quantized corrected debit from the
// 8-decimal quantized original debit (matching service.UsageBillingMonetaryScale),
// clamped at 0. Summing per-row quantized deltas prevents multi-row sub-8-decimal
// rounding drift.
func ComputeRowBillingRefund(oldActualCost, newActualCost decimal.Decimal) decimal.Decimal {
	diff := oldActualCost.Round(BalancePrecision).Sub(newActualCost.Round(BalancePrecision))
	if diff.IsNegative() {
		return decimal.Zero
	}
	return diff.Round(BalancePrecision)
}

// RoundBalanceAmount rounds an accumulated USD refund to 8 decimal places
// matching users.balance / redeem_codes.value / api_keys.quota_used.
func RoundBalanceAmount(amount decimal.Decimal) decimal.Decimal {
	return amount.Round(BalancePrecision)
}

// checkTableExists verifies whether a schema-qualified table (`"schema"."table"`)
// exists via to_regclass without relying on search_path.
func checkTableExists(ctx context.Context, tx *sql.Tx, qualifiedTable string) (bool, error) {
	var exists bool
	if err := tx.QueryRowContext(ctx, `SELECT to_regclass($1) IS NOT NULL`, qualifiedTable).Scan(&exists); err != nil {
		return false, fmt.Errorf("check table %s existence: %w", qualifiedTable, err)
	}
	return exists, nil
}
