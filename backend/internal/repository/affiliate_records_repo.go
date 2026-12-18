package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"golang.org/x/sync/errgroup"
)

var _ service.AffiliateLedgerRecordReader = (*affiliateRepository)(nil)

// Shared LATERAL joins and derived SQL expressions for affiliate ledger detail
// queries (User, Subsite Admin, Admin). Both LATERAL subqueries guarantee at
// most 1 row per ledger row, eliminating duplicate-row fan-out even with
// multiple partial refund reversals or legacy non-unique ledger references.
const (
	affiliateLedgerSofrLateralJoinSQL = `
LEFT JOIN LATERAL (
    SELECT s.id,
           s.source_type,
           s.principal_amount,
           s.rebate_amount,
           s.reversed_rebate
    FROM subsite_owner_funding_rebates s
    WHERE s.affiliate_ledger_id = ual.id
    ORDER BY s.id ASC
    LIMIT 1
) sofr ON TRUE`

	// Indexed unique-(order_id, action) lookup for admin_balance accruals and
	// reversals so principal_amount and fully-reversed status render accurately
	// in User, Subsite, and Admin rebate ledgers with zero DDL and zero seq scan.
	affiliateLedgerAdminAuditLateralJoinSQL = `
LEFT JOIN LATERAL (
    SELECT pal.action,
           CASE
               WHEN left(btrim(pal.detail), 1) = '{'
               THEN NULLIF(pal.detail::jsonb->>'principal_amount', '')::numeric
               ELSE NULL
           END AS principal_amount,
           COALESCE(
               CASE
                   WHEN left(btrim(pal.detail), 1) = '{'
                   THEN NULLIF(pal.detail::jsonb->>'rebate_amount', '')::numeric
                   ELSE NULL
               END,
               0
           ) AS rebate_amount,
           COALESCE(
               CASE
                   WHEN left(btrim(pal.detail), 1) = '{'
                   THEN NULLIF(pal.detail::jsonb->>'reversed_rebate', '')::numeric
                   ELSE NULL
               END,
               0
           ) AS reversed_rebate
    FROM payment_audit_logs pal
    WHERE ual.source_order_id IS NULL
      AND sofr.id IS NULL
      AND pal.order_id = 'aff_ledger:' || ual.id::text
      AND pal.action IN ('ADMIN_BALANCE_REBATE_LEDGER', 'ADMIN_BALANCE_REBATE_REVERSAL_LEDGER')
    ORDER BY pal.id DESC
    LIMIT 1
) adm_pal ON TRUE`

	affiliateLedgerOrderReversalLateralJoinSQL = `
LEFT JOIN LATERAL (
    SELECT COALESCE(SUM(ABS(rev.amount)), 0) AS reversed_amount
    FROM user_affiliate_ledger rev
    WHERE ual.action = 'accrue'
      AND ual.source_order_id IS NOT NULL
      AND rev.source_order_id = ual.source_order_id
      AND rev.user_id = ual.user_id
      AND rev.action = 'refund_reversal'
) ord_rev ON TRUE`

	affiliateLedgerSourceTypeExpr = `CASE
    WHEN ual.action = 'transfer' THEN 'transfer'
    WHEN ual.action = 'merge_to_subsite' THEN 'merge_to_subsite'
    WHEN ual.action IN ('withdrawal_request', 'withdrawal_refund', 'withdrawal_refund_to_subsite', 'withdrawal_debt_offset') THEN ual.action
    WHEN ual.source_order_id IS NOT NULL THEN 'payment_order'
    WHEN sofr.source_type IN ('redeem_code', 'sub_user_transfer') THEN sofr.source_type
    ELSE 'adjustment'
END`

	affiliateLedgerStatusExpr = `CASE
    WHEN ual.action IN ('transfer', 'merge_to_subsite', 'withdrawal_request', 'withdrawal_debt_offset') THEN 'transferred'
    WHEN ual.action IN ('withdrawal_refund', 'withdrawal_refund_to_subsite') THEN 'available'
    WHEN ual.action = 'refund_reversal' THEN 'reversed'
    WHEN ual.action = 'accrue' AND (
        (ual.source_order_id IS NOT NULL AND ord_rev.reversed_amount > 0 AND ord_rev.reversed_amount >= GREATEST(ual.amount, 0) - 0.00000001)
        OR (sofr.id IS NOT NULL AND sofr.reversed_rebate > 0 AND sofr.reversed_rebate >= LEAST(GREATEST(ual.amount, 0), sofr.rebate_amount) - 0.00000001)
        OR (adm_pal.action = 'ADMIN_BALANCE_REBATE_LEDGER' AND adm_pal.reversed_rebate > 0 AND adm_pal.reversed_rebate >= LEAST(GREATEST(ual.amount, 0), adm_pal.rebate_amount) - 0.00000001)
    ) THEN 'reversed'
    WHEN ual.action = 'accrue' AND ual.frozen_until IS NOT NULL AND ual.frozen_until > ref.cutoff THEN 'frozen'
    ELSE 'available'
END`

	// Mirrors service.maskEmail(invitee.email) in SQL so user search can match
	// only already-visible masked characters and NEVER acts as an oracle for
	// hidden characters of invitee.email.
	affiliateMaskedInviteeEmailExpr = `CASE
    WHEN btrim(COALESCE(invitee.email, '')) = '' THEN ''
    WHEN strpos(btrim(invitee.email), '@') <= 1
      OR strpos(btrim(invitee.email), '@') >= char_length(btrim(invitee.email)) THEN '***'
    WHEN strpos(substr(btrim(invitee.email), strpos(btrim(invitee.email), '@') + 1), '.') = 0
      OR strpos(reverse(substr(btrim(invitee.email), strpos(btrim(invitee.email), '@') + 1)), '.') = 1
      OR strpos(reverse(substr(btrim(invitee.email), strpos(btrim(invitee.email), '@') + 1)), '.') = char_length(substr(btrim(invitee.email), strpos(btrim(invitee.email), '@') + 1)) THEN
        left(btrim(invitee.email), 1) || '***@' ||
        left(substr(btrim(invitee.email), strpos(btrim(invitee.email), '@') + 1), 1) || '***'
    ELSE
        left(btrim(invitee.email), 1) || '***@' ||
        left(substr(btrim(invitee.email), strpos(btrim(invitee.email), '@') + 1), 1) || '***.' ||
        reverse(split_part(reverse(substr(btrim(invitee.email), strpos(btrim(invitee.email), '@') + 1)), '.', 1))
END`

	affiliateLedgerFrozenUntilSortExpr = `CASE WHEN (` + affiliateLedgerStatusExpr + `) = 'frozen' THEN ual.frozen_until ELSE NULL END`

	// Signed ledger amount from the user's perspective:
	//   accrue: positive (+X)
	//   transfer / merge_to_subsite / withdrawal_request: negative (-ABS(X))
	//   refund_reversal: negative (-X, DB stores negative reversal amount)
	affiliateUserSignedAmountExpr = `CASE WHEN ual.action IN ('transfer', 'merge_to_subsite', 'withdrawal_request') THEN -ABS(ual.amount) ELSE ual.amount END`

	affiliateLedgerPrincipalAmountExpr = `COALESCE(po.amount, sofr.principal_amount, adm_pal.principal_amount)`

	// Effective signed owner-excess & platform splits so that
	//   platform_amount + subsite_owner_excess_amount == rebate_amount
	// holds on every accrue AND refund_reversal row, including legacy/main-site
	// accruals where raw platform_amount and subsite_owner_excess_amount are 0.
	// Note: owner_commission_deducted and owner_balance_deducted strictly record
	// owner excess-rate subsidy funding/refunds (never inviter-side offline
	// clawback balance debits, which are not persisted per ledger row).
	affiliateLedgerOwnerExcessExpr = `CASE
    WHEN ual.action = 'refund_reversal' THEN (ual.owner_commission_deducted + ual.owner_balance_deducted)
    ELSE ual.subsite_owner_excess_amount
END`

	affiliateLedgerPlatformAmountExpr = `CASE
    WHEN ual.action = 'refund_reversal' THEN (ual.amount - (ual.owner_commission_deducted + ual.owner_balance_deducted))
    WHEN ual.action = 'accrue' AND ual.platform_amount = 0 AND ual.subsite_owner_excess_amount = 0 THEN ual.amount
    ELSE ual.platform_amount
END`
)

// userAffiliateRecordSummarySQL computes account-wide totals and reversal-aware
// live frozen/available balances for a single user without mutating state.
// Seeded via (SELECT $1::bigint AS user_id) so brand-new users without a
// user_affiliates row cleanly receive zeroed totals.
const userAffiliateRecordSummarySQL = `
SELECT COALESCE(ledger.total_accrued, 0)::double precision,
       COALESCE(ledger.total_transferred, 0)::double precision,
       COALESCE(ledger.total_reversed, 0)::double precision,
       COALESCE(GREATEST(ua.aff_frozen_quota - COALESCE(matured.matured_frozen_quota, 0), 0), 0)::double precision,
       COALESCE(ua.aff_quota + COALESCE(matured.matured_frozen_quota, 0), 0)::double precision
FROM (SELECT $1::bigint AS user_id) seed
LEFT JOIN user_affiliates ua ON ua.user_id = seed.user_id
LEFT JOIN (
    SELECT user_id,
           COALESCE(SUM(CASE WHEN action = 'accrue' THEN amount ELSE 0 END), 0) AS total_accrued,
           COALESCE(SUM(CASE WHEN action = 'transfer' THEN ABS(amount) ELSE 0 END), 0) AS total_transferred,
           COALESCE(SUM(CASE WHEN action = 'refund_reversal' THEN ABS(amount) ELSE 0 END), 0) AS total_reversed
    FROM user_affiliate_ledger
    WHERE user_id = $1
    GROUP BY user_id
) ledger ON ledger.user_id = seed.user_id
LEFT JOIN (
    SELECT ua_cap.user_id,
           LEAST(
               GREATEST(ua_cap.aff_frozen_quota - COALESCE(locked.still_locked_net, 0), 0),
               COALESCE(m.matured_net, 0)
           )::double precision AS matured_frozen_quota
    FROM user_affiliates ua_cap
    LEFT JOIN (
        SELECT $1::bigint AS user_id,
               (
                   COALESCE((
                       SELECT SUM(GREATEST(a.matured_amount - COALESCE(rev.reversed_amount, 0), 0))
                       FROM (
                           SELECT source_order_id, SUM(amount) AS matured_amount
                           FROM user_affiliate_ledger
                           WHERE user_id = $1 AND action = 'accrue' AND wallet_target = 'affiliate' AND frozen_until IS NOT NULL AND frozen_until <= $2::timestamptz AND source_order_id IS NOT NULL
                           GROUP BY source_order_id
                       ) a
                       LEFT JOIN (
                           SELECT source_order_id, SUM(ABS(amount)) AS reversed_amount
                           FROM user_affiliate_ledger
                           WHERE user_id = $1 AND action = 'refund_reversal' AND wallet_target = 'affiliate' AND source_order_id IS NOT NULL
                           GROUP BY source_order_id
                       ) rev ON rev.source_order_id = a.source_order_id
                   ), 0)
                   + COALESCE((
                       SELECT SUM(GREATEST(ual.amount - COALESCE(sofr.reversed_rebate, 0), 0))
                       FROM user_affiliate_ledger ual
                       JOIN subsite_owner_funding_rebates sofr ON sofr.affiliate_ledger_id = ual.id
                       WHERE ual.user_id = $1 AND ual.action = 'accrue' AND ual.wallet_target = 'affiliate' AND ual.frozen_until IS NOT NULL AND ual.frozen_until <= $2::timestamptz AND ual.source_order_id IS NULL
                   ), 0)
                   + COALESCE((
                       SELECT SUM(GREATEST(
                           ual.amount - COALESCE(
                               CASE
                                   WHEN left(btrim(pal.detail), 1) = '{'
                                   THEN NULLIF(pal.detail::jsonb->>'reversed_rebate', '')::numeric
                                   ELSE NULL
                               END,
                               0
                           ),
                           0
                       ))
                       FROM user_affiliate_ledger ual
                       JOIN payment_audit_logs pal
                         ON pal.order_id = 'aff_ledger:' || ual.id::text
                        AND pal.action = 'ADMIN_BALANCE_REBATE_LEDGER'
                       WHERE ual.user_id = $1 AND ual.action = 'accrue' AND ual.wallet_target = 'affiliate' AND ual.frozen_until IS NOT NULL AND ual.frozen_until <= $2::timestamptz AND ual.source_order_id IS NULL
                         AND NOT EXISTS (
                             SELECT 1 FROM subsite_owner_funding_rebates sofr WHERE sofr.affiliate_ledger_id = ual.id
                         )
                   ), 0)
                   + GREATEST(
                       COALESCE((
                           SELECT SUM(ual.amount)
                           FROM user_affiliate_ledger ual
                           WHERE ual.user_id = $1 AND ual.action = 'accrue' AND ual.wallet_target = 'affiliate' AND ual.frozen_until IS NOT NULL AND ual.frozen_until <= $2::timestamptz AND ual.source_order_id IS NULL
                             AND NOT EXISTS (
                                 SELECT 1 FROM subsite_owner_funding_rebates sofr WHERE sofr.affiliate_ledger_id = ual.id
                             )
                             AND NOT EXISTS (
                                 SELECT 1 FROM payment_audit_logs pal
                                 WHERE pal.order_id = 'aff_ledger:' || ual.id::text
                                   AND pal.action = 'ADMIN_BALANCE_REBATE_LEDGER'
                             )
                       ), 0) - GREATEST(
                           COALESCE((
                               SELECT SUM(ABS(amount))
                               FROM user_affiliate_ledger
                               WHERE user_id = $1 AND action = 'refund_reversal' AND wallet_target = 'affiliate' AND source_order_id IS NULL
                                 AND NOT EXISTS (
                                     SELECT 1 FROM payment_audit_logs pal
                                     WHERE pal.order_id = 'aff_ledger:' || user_affiliate_ledger.id::text
                                       AND pal.action = 'ADMIN_BALANCE_REBATE_REVERSAL_LEDGER'
                                 )
                           ), 0) - COALESCE((
                               SELECT SUM(sofr.reversed_rebate)
                               FROM subsite_owner_funding_rebates sofr
                               JOIN user_affiliate_ledger ual_s ON ual_s.id = sofr.affiliate_ledger_id
                               WHERE sofr.owner_user_id = $1 AND sofr.affiliate_ledger_id IS NOT NULL AND ual_s.wallet_target = 'affiliate'
                           ), 0),
                           0
                       ),
                       0
                   )
               ) AS matured_net
    ) m ON m.user_id = ua_cap.user_id
    LEFT JOIN (
        SELECT $1::bigint AS user_id,
               (
                   COALESCE((
                       SELECT SUM(GREATEST(l.locked_amount - COALESCE(rev.reversed_amount, 0), 0))
                       FROM (
                           SELECT source_order_id, SUM(amount) AS locked_amount
                           FROM user_affiliate_ledger
                           WHERE user_id = $1 AND action = 'accrue' AND wallet_target = 'affiliate' AND frozen_until IS NOT NULL AND frozen_until > $2::timestamptz AND source_order_id IS NOT NULL
                           GROUP BY source_order_id
                       ) l
                       LEFT JOIN (
                           SELECT source_order_id, SUM(ABS(amount)) AS reversed_amount
                           FROM user_affiliate_ledger
                           WHERE user_id = $1 AND action = 'refund_reversal' AND wallet_target = 'affiliate' AND source_order_id IS NOT NULL
                           GROUP BY source_order_id
                       ) rev ON rev.source_order_id = l.source_order_id
                   ), 0)
                   + COALESCE((
                       SELECT SUM(GREATEST(ual.amount - COALESCE(sofr.reversed_rebate, 0), 0))
                       FROM user_affiliate_ledger ual
                       JOIN subsite_owner_funding_rebates sofr ON sofr.affiliate_ledger_id = ual.id
                       WHERE ual.user_id = $1 AND ual.action = 'accrue' AND ual.wallet_target = 'affiliate' AND ual.frozen_until IS NOT NULL AND ual.frozen_until > $2::timestamptz AND ual.source_order_id IS NULL
                   ), 0)
                   + COALESCE((
                       SELECT SUM(GREATEST(
                           ual.amount - COALESCE(
                               CASE
                                   WHEN left(btrim(pal.detail), 1) = '{'
                                   THEN NULLIF(pal.detail::jsonb->>'reversed_rebate', '')::numeric
                                   ELSE NULL
                               END,
                               0
                           ),
                           0
                       ))
                       FROM user_affiliate_ledger ual
                       JOIN payment_audit_logs pal
                         ON pal.order_id = 'aff_ledger:' || ual.id::text
                        AND pal.action = 'ADMIN_BALANCE_REBATE_LEDGER'
                       WHERE ual.user_id = $1 AND ual.action = 'accrue' AND ual.wallet_target = 'affiliate' AND ual.frozen_until IS NOT NULL AND ual.frozen_until > $2::timestamptz AND ual.source_order_id IS NULL
                         AND NOT EXISTS (
                             SELECT 1 FROM subsite_owner_funding_rebates sofr WHERE sofr.affiliate_ledger_id = ual.id
                         )
                   ), 0)
                   + GREATEST(
                       COALESCE((
                           SELECT SUM(ual.amount)
                           FROM user_affiliate_ledger ual
                           WHERE ual.user_id = $1 AND ual.action = 'accrue' AND ual.wallet_target = 'affiliate' AND ual.frozen_until IS NOT NULL AND ual.frozen_until > $2::timestamptz AND ual.source_order_id IS NULL
                             AND NOT EXISTS (
                                 SELECT 1 FROM subsite_owner_funding_rebates sofr WHERE sofr.affiliate_ledger_id = ual.id
                             )
                             AND NOT EXISTS (
                                 SELECT 1 FROM payment_audit_logs pal
                                 WHERE pal.order_id = 'aff_ledger:' || ual.id::text
                                   AND pal.action = 'ADMIN_BALANCE_REBATE_LEDGER'
                             )
                       ), 0) - GREATEST(
                           COALESCE((
                               SELECT SUM(ABS(amount))
                               FROM user_affiliate_ledger
                               WHERE user_id = $1 AND action = 'refund_reversal' AND wallet_target = 'affiliate' AND source_order_id IS NULL
                                 AND NOT EXISTS (
                                     SELECT 1 FROM payment_audit_logs pal
                                     WHERE pal.order_id = 'aff_ledger:' || user_affiliate_ledger.id::text
                                       AND pal.action = 'ADMIN_BALANCE_REBATE_REVERSAL_LEDGER'
                                 )
                           ), 0) - COALESCE((
                               SELECT SUM(sofr.reversed_rebate)
                               FROM subsite_owner_funding_rebates sofr
                               JOIN user_affiliate_ledger ual_s ON ual_s.id = sofr.affiliate_ledger_id
                               WHERE sofr.owner_user_id = $1 AND sofr.affiliate_ledger_id IS NOT NULL AND ual_s.wallet_target = 'affiliate'
                           ), 0),
                           0
                       ),
                       0
                   )
               ) AS still_locked_net
    ) locked ON locked.user_id = ua_cap.user_id
    WHERE ua_cap.user_id = $1
) matured ON matured.user_id = seed.user_id`

type affiliateLedgerWhereOpts struct {
	Action                  string
	SourceType              string
	Status                  string
	SourceUserID            *int64
	StartAt                 *time.Time
	EndAt                   *time.Time
	EndExclusive            bool
	Search                  string
	SearchColumns           []string
	ExactEmailSearchColumns []string
}

func appendAffiliateLedgerConditions(clauses []string, args []any, opts affiliateLedgerWhereOpts) ([]string, []any) {
	if opts.Action != "" {
		args = append(args, opts.Action)
		clauses = append(clauses, fmt.Sprintf("ual.action = $%d", len(args)))
	}
	if opts.SourceType != "" {
		args = append(args, opts.SourceType)
		clauses = append(clauses, fmt.Sprintf("(%s) = $%d", affiliateLedgerSourceTypeExpr, len(args)))
	}
	if opts.Status != "" {
		args = append(args, opts.Status)
		clauses = append(clauses, fmt.Sprintf("(%s) = $%d", affiliateLedgerStatusExpr, len(args)))
	}
	if opts.SourceUserID != nil && *opts.SourceUserID > 0 {
		args = append(args, *opts.SourceUserID)
		clauses = append(clauses, fmt.Sprintf("ual.source_user_id = $%d", len(args)))
	}
	if opts.StartAt != nil {
		args = append(args, *opts.StartAt)
		clauses = append(clauses, fmt.Sprintf("ual.created_at >= $%d", len(args)))
	}
	if opts.EndAt != nil {
		args = append(args, *opts.EndAt)
		op := "<="
		if opts.EndExclusive {
			op = "<"
		}
		clauses = append(clauses, fmt.Sprintf("ual.created_at %s $%d", op, len(args)))
	}
	search := strings.TrimSpace(opts.Search)
	if search != "" {
		normalizedSearch := strings.ToLower(search)
		includeExactEmail := len(opts.ExactEmailSearchColumns) > 0 && strings.Contains(normalizedSearch, "@")
		if len(opts.SearchColumns) > 0 || includeExactEmail {
			parts := make([]string, 0, len(opts.SearchColumns)+len(opts.ExactEmailSearchColumns))
			if len(opts.SearchColumns) > 0 {
				args = append(args, "%"+escapeLikePattern(normalizedSearch)+"%")
				argIdx := len(args)
				for _, col := range opts.SearchColumns {
					parts = append(parts, fmt.Sprintf(`LOWER(COALESCE(%s, '')) LIKE $%d ESCAPE '\'`, col, argIdx))
				}
			}
			if includeExactEmail {
				args = append(args, normalizedSearch)
				exactArgIdx := len(args)
				for _, col := range opts.ExactEmailSearchColumns {
					parts = append(parts, fmt.Sprintf(`LOWER(BTRIM(COALESCE(%s, ''))) = $%d`, col, exactArgIdx))
				}
			}
			clauses = append(clauses, "("+strings.Join(parts, " OR ")+")")
		}
	}
	return clauses, args
}

func buildAffiliateSortOrderBy(sortBy string, sortDesc bool, sortColumns map[string]string, fallbackColumn, tieBreakerColumn string) string {
	column := sortColumns[sortBy]
	if column == "" {
		column = fallbackColumn
	}
	direction := "DESC"
	if !sortDesc {
		direction = "ASC"
	}
	orderBy := "ORDER BY " + column + " " + direction + " NULLS LAST"
	if tieBreakerColumn != "" && tieBreakerColumn != column {
		orderBy += ", " + tieBreakerColumn + " " + direction
	}
	return orderBy
}

func nullableInt64Ptr(v sql.NullInt64) *int64 {
	if !v.Valid || v.Int64 <= 0 {
		return nil
	}
	val := v.Int64
	return &val
}

func activeFrozenUntilPtr(status string, v sql.NullTime) *time.Time {
	if status != service.AffiliateRecordStatusFrozen || !v.Valid {
		return nil
	}
	t := v.Time
	return &t
}

func (r *affiliateRepository) ListUserAffiliateRecords(
	ctx context.Context,
	userID int64,
	filter service.UserAffiliateRecordFilter,
) ([]service.UserAffiliateRecord, int64, *service.UserAffiliateRecordSummary, error) {
	client := clientFromContext(ctx, r.client)
	if client == nil {
		return nil, 0, nil, errors.New("affiliate repository is not initialized")
	}

	cutoff := time.Now().UTC()
	clauses := []string{"ual.user_id = $1"}
	args := []any{userID, cutoff}
	clauses, args = appendAffiliateLedgerConditions(clauses, args, affiliateLedgerWhereOpts{
		Action:       filter.Action,
		SourceType:   filter.SourceType,
		Status:       filter.Status,
		SourceUserID: filter.SourceUserID,
		StartAt:      filter.StartAt,
		EndAt:        filter.EndAt,
		EndExclusive: filter.EndExclusive,
		Search:       filter.Search,
		// Match invitee.username and the masked email representation via LIKE,
		// and allow strict case-insensitive exact equality on raw invitee.email
		// ONLY when the normalized search contains '@' (NEVER LIKE/ILIKE on raw
		// invitee.email) to prevent email character-oracle leaks.
		SearchColumns:           []string{"invitee.username", affiliateMaskedInviteeEmailExpr},
		ExactEmailSearchColumns: []string{"invitee.email"},
	})

	baseFrom := `
FROM user_affiliate_ledger ual
CROSS JOIN (SELECT $2::timestamptz AS cutoff) ref
LEFT JOIN payment_orders po ON po.id = ual.source_order_id
LEFT JOIN users invitee ON invitee.id = ual.source_user_id` +
		affiliateLedgerSofrLateralJoinSQL +
		affiliateLedgerAdminAuditLateralJoinSQL +
		affiliateLedgerOrderReversalLateralJoinSQL + `
WHERE ` + strings.Join(clauses, " AND ")

	countSQL := "SELECT COUNT(*) " + baseFrom
	countArgs := append([]any(nil), args...)

	orderBy := buildAffiliateSortOrderBy(filter.SortBy, filter.SortDesc, map[string]string{
		"created_at":   "ual.created_at",
		"amount":       affiliateUserSignedAmountExpr,
		"order_amount": affiliateLedgerPrincipalAmountExpr,
		"frozen_until": affiliateLedgerFrozenUntilSortExpr,
	}, "ual.created_at", "ual.id")

	listArgs := append(append([]any(nil), args...), filter.PageSize, (filter.Page-1)*filter.PageSize)
	listSQL := `
SELECT ual.id,
       ual.action,
       (` + affiliateLedgerSourceTypeExpr + `) AS source_type,
       (` + affiliateLedgerStatusExpr + `) AS status,
       (` + affiliateUserSignedAmountExpr + `)::double precision AS signed_amount,
       ` + affiliateLedgerPrincipalAmountExpr + `::double precision AS order_amount,
       ual.source_user_id,
       COALESCE(invitee.email, ''),
       COALESCE(invitee.username, ''),
       ual.frozen_until,
       ual.balance_after::double precision,
       ual.aff_quota_after::double precision,
       ual.aff_frozen_quota_after::double precision,
       ual.aff_history_quota_after::double precision,
       ual.created_at
` + baseFrom + `
` + orderBy + `
LIMIT $` + fmt.Sprint(len(listArgs)-1) + ` OFFSET $` + fmt.Sprint(len(listArgs))

	fetchRows := func(qctx context.Context) ([]service.UserAffiliateRecord, error) {
		rows, err := client.QueryContext(qctx, listSQL, listArgs...)
		if err != nil {
			return nil, err
		}
		defer func() { _ = rows.Close() }()

		items := make([]service.UserAffiliateRecord, 0)
		for rows.Next() {
			var (
				item                service.UserAffiliateRecord
				orderAmount         sql.NullFloat64
				sourceUserID        sql.NullInt64
				frozenUntil         sql.NullTime
				balanceAfter        sql.NullFloat64
				availableQuotaAfter sql.NullFloat64
				frozenQuotaAfter    sql.NullFloat64
				historyQuotaAfter   sql.NullFloat64
			)
			if err := rows.Scan(
				&item.ID,
				&item.Action,
				&item.SourceType,
				&item.Status,
				&item.Amount,
				&orderAmount,
				&sourceUserID,
				&item.InviteeEmail,
				&item.InviteeUsername,
				&frozenUntil,
				&balanceAfter,
				&availableQuotaAfter,
				&frozenQuotaAfter,
				&historyQuotaAfter,
				&item.CreatedAt,
			); err != nil {
				return nil, err
			}
			item.Amount = roundAffiliateQuota(item.Amount)
			if orderAmount.Valid {
				v := roundAffiliateQuota(orderAmount.Float64)
				item.OrderAmount = &v
			}
			item.SourceUserID = nullableInt64Ptr(sourceUserID)
			item.FrozenUntil = activeFrozenUntilPtr(item.Status, frozenUntil)
			item.BalanceAfter = nullableFloat64Ptr(balanceAfter)
			item.AvailableQuotaAfter = nullableFloat64Ptr(availableQuotaAfter)
			item.FrozenQuotaAfter = nullableFloat64Ptr(frozenQuotaAfter)
			item.HistoryQuotaAfter = nullableFloat64Ptr(historyQuotaAfter)
			item.SnapshotAvailable = balanceAfter.Valid && availableQuotaAfter.Valid && frozenQuotaAfter.Valid && historyQuotaAfter.Valid
			items = append(items, item)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return items, nil
	}

	fetchSummary := func(qctx context.Context) (*service.UserAffiliateRecordSummary, error) {
		rows, err := client.QueryContext(qctx, userAffiliateRecordSummarySQL, userID, cutoff)
		if err != nil {
			return nil, err
		}
		defer func() { _ = rows.Close() }()
		summary := &service.UserAffiliateRecordSummary{}
		if rows.Next() {
			if err := rows.Scan(
				&summary.TotalAccrued,
				&summary.TotalTransferred,
				&summary.TotalReversed,
				&summary.FrozenAmount,
				&summary.AvailableAmount,
			); err != nil {
				return nil, err
			}
			summary.TotalAccrued = roundAffiliateQuota(summary.TotalAccrued)
			summary.TotalTransferred = roundAffiliateQuota(summary.TotalTransferred)
			summary.TotalReversed = roundAffiliateQuota(summary.TotalReversed)
			summary.FrozenAmount = roundAffiliateQuota(summary.FrozenAmount)
			summary.AvailableAmount = roundAffiliateQuota(summary.AvailableAmount)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return summary, nil
	}

	var (
		total   int64
		items   []service.UserAffiliateRecord
		summary *service.UserAffiliateRecordSummary
		err     error
	)
	if !canParallelizeEntQueryClient(ctx, client) {
		total, err = queryAffiliateRecordCount(ctx, client, countSQL, countArgs...)
		if err != nil {
			return nil, 0, nil, err
		}
		items, err = fetchRows(ctx)
		if err != nil {
			return nil, 0, nil, err
		}
		summary, err = fetchSummary(ctx)
		if err != nil {
			return nil, 0, nil, err
		}
	} else {
		g, gctx := errgroup.WithContext(ctx)
		g.Go(func() error {
			var countErr error
			total, countErr = queryAffiliateRecordCount(gctx, client, countSQL, countArgs...)
			return countErr
		})
		g.Go(func() error {
			var listErr error
			items, listErr = fetchRows(gctx)
			return listErr
		})
		g.Go(func() error {
			var sumErr error
			summary, sumErr = fetchSummary(gctx)
			return sumErr
		})
		if err = g.Wait(); err != nil {
			return nil, 0, nil, err
		}
	}
	return items, total, summary, nil
}

func (r *affiliateRepository) ListSubsiteAffiliateRecords(
	ctx context.Context,
	subsiteID int64,
	filter service.SubsiteAffiliateRecordFilter,
) ([]service.SubsiteAffiliateRecord, int64, *service.SubsiteAffiliateRecordSummary, error) {
	client := clientFromContext(ctx, r.client)
	if client == nil {
		return nil, 0, nil, errors.New("affiliate repository is not initialized")
	}

	cutoff := time.Now().UTC()
	clauses := []string{"ual.subsite_id = $1"}
	args := []any{subsiteID, cutoff}
	if filter.Action == "" {
		clauses = append(clauses, "ual.action IN ('accrue', 'refund_reversal')")
	}
	clauses, args = appendAffiliateLedgerConditions(clauses, args, affiliateLedgerWhereOpts{
		Action:        filter.Action,
		SourceType:    filter.SourceType,
		Status:        filter.Status,
		StartAt:       filter.StartAt,
		EndAt:         filter.EndAt,
		EndExclusive:  filter.EndExclusive,
		Search:        filter.Search,
		SearchColumns: []string{"inviter.email", "inviter.username", "invitee.email", "invitee.username"},
	})

	baseFrom := `
FROM user_affiliate_ledger ual
CROSS JOIN (SELECT $2::timestamptz AS cutoff) ref
LEFT JOIN payment_orders po ON po.id = ual.source_order_id
LEFT JOIN users inviter ON inviter.id = ual.user_id
LEFT JOIN users invitee ON invitee.id = ual.source_user_id` +
		affiliateLedgerSofrLateralJoinSQL +
		affiliateLedgerAdminAuditLateralJoinSQL +
		affiliateLedgerOrderReversalLateralJoinSQL + `
WHERE ` + strings.Join(clauses, " AND ")

	aggSQL := `
SELECT COUNT(*),
       COALESCE(SUM(CASE WHEN ual.action = 'accrue' THEN ual.amount ELSE 0 END), 0)::double precision,
       COALESCE(SUM(CASE WHEN ual.action = 'refund_reversal' THEN ABS(ual.amount) ELSE 0 END), 0)::double precision,
       COALESCE(SUM(` + affiliateLedgerPlatformAmountExpr + `), 0)::double precision,
       COALESCE(SUM(` + affiliateLedgerOwnerExcessExpr + `), 0)::double precision,
       COALESCE(SUM(ual.owner_commission_deducted), 0)::double precision,
       COALESCE(SUM(ual.owner_balance_deducted), 0)::double precision
` + baseFrom
	aggArgs := append([]any(nil), args...)

	orderBy := buildAffiliateSortOrderBy(filter.SortBy, filter.SortDesc, map[string]string{
		"created_at":                  "ual.created_at",
		"rebate_amount":               "ual.amount",
		"principal_amount":            affiliateLedgerPrincipalAmountExpr,
		"platform_amount":             affiliateLedgerPlatformAmountExpr,
		"subsite_owner_excess_amount": affiliateLedgerOwnerExcessExpr,
		"frozen_until":                affiliateLedgerFrozenUntilSortExpr,
	}, "ual.created_at", "ual.id")

	listArgs := append(append([]any(nil), args...), filter.PageSize, (filter.Page-1)*filter.PageSize)
	listSQL := `
SELECT ual.id,
       ual.action,
       (` + affiliateLedgerSourceTypeExpr + `) AS source_type,
       (` + affiliateLedgerStatusExpr + `) AS status,
       ual.user_id,
       COALESCE(inviter.email, ''),
       COALESCE(inviter.username, ''),
       COALESCE(ual.source_user_id, 0),
       COALESCE(invitee.email, ''),
       COALESCE(invitee.username, ''),
       ` + affiliateLedgerPrincipalAmountExpr + `::double precision AS principal_amount,
       ual.amount::double precision,
       (` + affiliateLedgerPlatformAmountExpr + `)::double precision AS platform_amount,
       (` + affiliateLedgerOwnerExcessExpr + `)::double precision AS subsite_owner_excess_amount,
       ual.owner_commission_deducted::double precision,
       ual.owner_balance_deducted::double precision,
       ual.frozen_until,
       ual.created_at
` + baseFrom + `
` + orderBy + `
LIMIT $` + fmt.Sprint(len(listArgs)-1) + ` OFFSET $` + fmt.Sprint(len(listArgs))

	fetchAgg := func(qctx context.Context) (int64, *service.SubsiteAffiliateRecordSummary, error) {
		rows, err := client.QueryContext(qctx, aggSQL, aggArgs...)
		if err != nil {
			return 0, nil, err
		}
		defer func() { _ = rows.Close() }()
		var total int64
		summary := &service.SubsiteAffiliateRecordSummary{}
		if rows.Next() {
			if err := rows.Scan(
				&total,
				&summary.TotalAccrued,
				&summary.TotalReversed,
				&summary.PlatformAmount,
				&summary.SubsiteOwnerExcessAmount,
				&summary.OwnerCommissionDeducted,
				&summary.OwnerBalanceDeducted,
			); err != nil {
				return 0, nil, err
			}
			summary.TotalAccrued = roundAffiliateQuota(summary.TotalAccrued)
			summary.TotalReversed = roundAffiliateQuota(summary.TotalReversed)
			summary.PlatformAmount = roundAffiliateQuota(summary.PlatformAmount)
			summary.SubsiteOwnerExcessAmount = roundAffiliateQuota(summary.SubsiteOwnerExcessAmount)
			summary.OwnerCommissionDeducted = roundAffiliateQuota(summary.OwnerCommissionDeducted)
			summary.OwnerBalanceDeducted = roundAffiliateQuota(summary.OwnerBalanceDeducted)
		}
		if err := rows.Err(); err != nil {
			return 0, nil, err
		}
		return total, summary, nil
	}

	fetchRows := func(qctx context.Context) ([]service.SubsiteAffiliateRecord, error) {
		rows, err := client.QueryContext(qctx, listSQL, listArgs...)
		if err != nil {
			return nil, err
		}
		defer func() { _ = rows.Close() }()

		items := make([]service.SubsiteAffiliateRecord, 0)
		for rows.Next() {
			var (
				item            service.SubsiteAffiliateRecord
				principalAmount sql.NullFloat64
				frozenUntil     sql.NullTime
			)
			if err := rows.Scan(
				&item.ID,
				&item.Action,
				&item.SourceType,
				&item.Status,
				&item.InviterID,
				&item.InviterEmail,
				&item.InviterUsername,
				&item.InviteeID,
				&item.InviteeEmail,
				&item.InviteeUsername,
				&principalAmount,
				&item.RebateAmount,
				&item.PlatformAmount,
				&item.SubsiteOwnerExcessAmount,
				&item.OwnerCommissionDeducted,
				&item.OwnerBalanceDeducted,
				&frozenUntil,
				&item.CreatedAt,
			); err != nil {
				return nil, err
			}
			if principalAmount.Valid {
				v := roundAffiliateQuota(principalAmount.Float64)
				item.PrincipalAmount = &v
			}
			item.RebateAmount = roundAffiliateQuota(item.RebateAmount)
			item.PlatformAmount = roundAffiliateQuota(item.PlatformAmount)
			item.SubsiteOwnerExcessAmount = roundAffiliateQuota(item.SubsiteOwnerExcessAmount)
			item.OwnerCommissionDeducted = roundAffiliateQuota(item.OwnerCommissionDeducted)
			item.OwnerBalanceDeducted = roundAffiliateQuota(item.OwnerBalanceDeducted)
			item.FrozenUntil = activeFrozenUntilPtr(item.Status, frozenUntil)
			items = append(items, item)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return items, nil
	}

	var (
		total   int64
		summary *service.SubsiteAffiliateRecordSummary
		items   []service.SubsiteAffiliateRecord
		err     error
	)
	if !canParallelizeEntQueryClient(ctx, client) {
		total, summary, err = fetchAgg(ctx)
		if err != nil {
			return nil, 0, nil, err
		}
		items, err = fetchRows(ctx)
		if err != nil {
			return nil, 0, nil, err
		}
	} else {
		g, gctx := errgroup.WithContext(ctx)
		g.Go(func() error {
			var aggErr error
			total, summary, aggErr = fetchAgg(gctx)
			return aggErr
		})
		g.Go(func() error {
			var listErr error
			items, listErr = fetchRows(gctx)
			return listErr
		})
		if err = g.Wait(); err != nil {
			return nil, 0, nil, err
		}
	}
	return items, total, summary, nil
}
