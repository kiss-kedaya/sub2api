package repository

import (
	"context"
	"fmt"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

// ListCodexQuotaOverdraftCandidates is intentionally separate from the normal
// scheduler projection. Threshold-paused accounts are included only for an
// explicit overdraft request and the result is never written to the shared
// scheduler snapshot.
func (r *accountRepository) ListCodexQuotaOverdraftCandidates(
	ctx context.Context,
	groupID *int64,
	includeUngrouped bool,
) ([]service.Account, error) {
	if r == nil || r.client == nil {
		return nil, nil
	}
	now := time.Now()
	wb := &sqlCondBuilder{}
	wb.add("deleted_at IS NULL")
	wb.eq("platform", service.PlatformOpenAI)
	wb.eq("type", service.AccountTypeOAuth)
	wb.add("parent_account_id IS NULL")
	wb.eq("status", service.StatusActive)
	wb.eq("schedulable", true)
	pNowTemp := wb.arg(now)
	wb.add("(temp_unschedulable_until IS NULL OR temp_unschedulable_until <= " + pNowTemp + " OR " + codexOverdraftThresholdPauseSQL(wb) + ")")
	pNowExp := wb.arg(now)
	wb.add("(expires_at IS NULL OR expires_at > " + pNowExp + " OR auto_pause_on_expired = FALSE)")
	pNowOver := wb.arg(now)
	wb.add("(overload_until IS NULL OR overload_until <= " + pNowOver + ")")
	wb.add(codexOverdraftRateLimitSQL())
	if groupID != nil && *groupID > 0 {
		wb.add(accountHasGroupInSQL(wb, "accounts.id", *groupID))
	} else if includeUngrouped {
		wb.add("NOT " + accountHasAnyGroupSQL("accounts.id"))
	}

	accounts, err := queryAccountsList(
		ctx,
		clientFromContext(ctx, r.client),
		`SELECT `+accountSQLColumns+` FROM accounts`+wb.whereSQL()+` ORDER BY priority ASC LIMIT 256`,
		wb.args...,
	)
	if err != nil {
		return nil, err
	}
	converted, err := r.accountsToService(ctx, accounts)
	if err != nil {
		return nil, err
	}
	filtered := converted[:0]
	for i := range converted {
		if converted[i].TempUnschedulableUntil != nil && converted[i].TempUnschedulableUntil.After(now) &&
			!service.IsAccountSchedulingThresholdReason(converted[i].TempUnschedulableReason) {
			continue
		}
		filtered = append(filtered, converted[i])
	}
	return filtered, nil
}

// codexOverdraftRateLimitSQL keeps the normal rate-limit exclusion for
// ordinary 429s, while admitting an account whose server-persisted Codex
// 5-hour/7-day snapshot is already in the overdraft pre-arm window. The JSON
// values are written as numbers by the quota parser; the service-level filter
// performs the same check defensively for legacy/string snapshots.
func codexOverdraftRateLimitSQL() string {
	const rateReset = `"accounts"."rate_limit_reset_at"`
	const extra = `"accounts"."extra"`
	quotaWindow := func(usedKey, resetAfterKey, resetAtKey string) string {
		// pg_input_is_valid keeps malformed legacy/string snapshots from
		// turning candidate discovery into a 500 via an unsafe cast. CASE is
		// intentional: PostgreSQL may reorder boolean predicates, but it will
		// not evaluate the cast in the false CASE branch.
		numeric := func(key string, max string) string {
			value := fmt.Sprintf("%s->>'%s'", extra, key)
			return fmt.Sprintf("(CASE WHEN pg_input_is_valid(%s, 'double precision') THEN (CASE WHEN %s ~ '^[0-9]+(\\.[0-9]+)?$' THEN (CASE WHEN (%s)::double precision BETWEEN 0 AND %s THEN (%s)::double precision ELSE NULL END) ELSE NULL END) ELSE NULL END)", value, value, value, max, value)
		}
		timestampValue := fmt.Sprintf("%s->>'%s'", extra, resetAtKey)
		timestamp := fmt.Sprintf("(CASE WHEN pg_input_is_valid(%s, 'timestamptz') THEN (CASE WHEN isfinite((%s)::timestamptz) THEN (%s)::timestamptz ELSE NULL END) ELSE NULL END)", timestampValue, timestampValue, timestampValue)
		updatedValue := fmt.Sprintf("%s->>'codex_usage_updated_at'", extra)
		updatedAt := fmt.Sprintf("(CASE WHEN pg_input_is_valid(%s, 'timestamptz') THEN (CASE WHEN isfinite((%s)::timestamptz) THEN (%s)::timestamptz ELSE NULL END) ELSE NULL END)", updatedValue, updatedValue, updatedValue)
		after := numeric(resetAfterKey, "315576000")
		futureAfter := fmt.Sprintf("(%s IS NOT NULL AND %s + make_interval(secs => %s) > NOW())", updatedAt, updatedAt, after)
		return fmt.Sprintf("(%s >= 95 AND ((%s IS NOT NULL AND %s > NOW()) OR (%s IS NULL AND %s)))", numeric(usedKey, "1000"), timestamp, timestamp, timestamp, futureAfter)
	}
	return fmt.Sprintf(
		"(%s IS NULL OR %s <= NOW() OR (%s > NOW() AND (%s OR %s)))",
		rateReset,
		rateReset,
		rateReset,
		quotaWindow("codex_5h_used_percent", "codex_5h_reset_after_seconds", "codex_5h_reset_at"),
		quotaWindow("codex_7d_used_percent", "codex_7d_reset_after_seconds", "codex_7d_reset_at"),
	)
}

func codexOverdraftThresholdPauseSQL(wb *sqlCondBuilder) string {
	pReason := wb.arg(sqlLikeContainsPattern(service.AccountSchedulingThresholdReasonSource))
	return `(temp_unschedulable_until IS NOT NULL AND temp_unschedulable_until > NOW() AND temp_unschedulable_reason LIKE ` + pReason + ` ESCAPE '\')`
}
