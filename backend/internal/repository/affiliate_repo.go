package repository

import (
	"context"
	"crypto/rand"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
	"golang.org/x/sync/errgroup"
)

const (
	affiliateCodeLength      = 12
	affiliateCodeMaxAttempts = 12
)

var affiliateCodeCharset = []byte("ABCDEFGHJKLMNPQRSTUVWXYZ23456789")

// buildAffiliateOverviewBucketNetSQL builds the reversal-aware net quota
// subquery for either matured (`frozen_until <= NOW()`) or still-locked
// (`frozen_until > NOW()`) affiliate-wallet accruals. It uses a chronological
// Lindley max-suffix bound over refund_reversal timestamps so a prior-settled
// accrual p (`frozen_until IS NULL`) can only absorb reversals created at or
// before p settled (`r.created_at <= p.updated_at`), while reversals created
// after p settled (which ReverseQuotaForOrderDetailed claws from frozen rows
// first) remain attributed to the matured/locked buckets.
func buildAffiliateOverviewBucketNetSQL(targetFilter, priorSettledFilter string) string {
	targetFilterUAL := strings.ReplaceAll(targetFilter, "frozen_until", "ual.frozen_until")
	priorSettledFilterP := strings.ReplaceAll(priorSettledFilter, "frozen_until", "p.frozen_until")
	return fmt.Sprintf(`(
                   COALESCE((
                       SELECT SUM(GREATEST(a.bucket_amount - COALESCE(rev.reversed_amount, 0), 0))
                       FROM (
                           SELECT source_order_id, SUM(amount) AS bucket_amount
                           FROM user_affiliate_ledger
                           WHERE user_id = $1 AND action = 'accrue' AND wallet_target = 'affiliate' AND %s AND source_order_id IS NOT NULL
                           GROUP BY source_order_id
                       ) a
                       LEFT JOIN (
                           SELECT source_order_id, GREATEST(MAX(suffix_debt), 0) AS reversed_amount
                           FROM (
                               SELECT r0.source_order_id,
                                      (
                                          SELECT COALESCE(SUM(ABS(r.amount)), 0)
                                          FROM user_affiliate_ledger r
                                          WHERE r.user_id = $1 AND r.action = 'refund_reversal' AND r.wallet_target = 'affiliate'
                                            AND r.source_order_id = r0.source_order_id
                                            AND r.created_at >= r0.created_at
                                      ) - (
                                          SELECT COALESCE(SUM(p.amount), 0)
                                          FROM user_affiliate_ledger p
                                          WHERE p.user_id = $1 AND p.action = 'accrue' AND p.wallet_target = 'affiliate'
                                            AND p.source_order_id = r0.source_order_id
                                            AND %s
                                            AND ((p.frozen_until IS NOT NULL AND p.frozen_until <= NOW()) OR p.updated_at >= r0.created_at)
                                      ) AS suffix_debt
                               FROM (
                                   SELECT DISTINCT source_order_id, created_at
                                   FROM user_affiliate_ledger
                                   WHERE user_id = $1 AND action = 'refund_reversal' AND wallet_target = 'affiliate' AND source_order_id IS NOT NULL
                               ) r0
                           ) order_rev_suffix
                           GROUP BY source_order_id
                       ) rev ON rev.source_order_id = a.source_order_id
                   ), 0)
                   + COALESCE((
                       SELECT SUM(GREATEST(ual.amount - COALESCE(sofr.reversed_rebate, 0), 0))
                       FROM user_affiliate_ledger ual
                       JOIN subsite_owner_funding_rebates sofr ON sofr.affiliate_ledger_id = ual.id
                       WHERE ual.user_id = $1 AND ual.action = 'accrue' AND ual.wallet_target = 'affiliate' AND %s AND ual.source_order_id IS NULL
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
                       WHERE ual.user_id = $1 AND ual.action = 'accrue' AND ual.wallet_target = 'affiliate' AND %s AND ual.source_order_id IS NULL
                         AND NOT EXISTS (
                             SELECT 1 FROM subsite_owner_funding_rebates sofr WHERE sofr.affiliate_ledger_id = ual.id
                         )
                   ), 0)
                   + GREATEST(
                       COALESCE((
                           SELECT SUM(ual.amount)
                           FROM user_affiliate_ledger ual
                           WHERE ual.user_id = $1 AND ual.action = 'accrue' AND ual.wallet_target = 'affiliate' AND %s AND ual.source_order_id IS NULL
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
                               SELECT MAX(suffix_debt)
                               FROM (
                                   SELECT (
                                       SELECT COALESCE(SUM(ABS(r.amount)), 0)
                                       FROM user_affiliate_ledger r
                                       WHERE r.user_id = $1 AND r.action = 'refund_reversal' AND r.wallet_target = 'affiliate' AND r.source_order_id IS NULL
                                         AND r.created_at >= r0.created_at
                                         AND NOT EXISTS (
                                             SELECT 1 FROM payment_audit_logs pal
                                             WHERE pal.order_id = 'aff_ledger:' || r.id::text
                                               AND pal.action = 'ADMIN_BALANCE_REBATE_REVERSAL_LEDGER'
                                         )
                                   ) - COALESCE((
                                       SELECT SUM(sofr.reversed_rebate)
                                       FROM subsite_owner_funding_rebates sofr
                                       JOIN user_affiliate_ledger ual_s ON ual_s.id = sofr.affiliate_ledger_id
                                       WHERE sofr.owner_user_id = $1 AND ual_s.wallet_target = 'affiliate'
                                   ), 0) - (
                                       SELECT COALESCE(SUM(p.amount), 0)
                                       FROM user_affiliate_ledger p
                                       WHERE p.user_id = $1 AND p.action = 'accrue' AND p.wallet_target = 'affiliate' AND p.source_order_id IS NULL
                                         AND %s
                                         AND ((p.frozen_until IS NOT NULL AND p.frozen_until <= NOW()) OR p.updated_at >= r0.created_at)
                                         AND NOT EXISTS (
                                             SELECT 1 FROM subsite_owner_funding_rebates sofr WHERE sofr.affiliate_ledger_id = p.id
                                         )
                                         AND NOT EXISTS (
                                             SELECT 1 FROM payment_audit_logs pal
                                             WHERE pal.order_id = 'aff_ledger:' || p.id::text
                                               AND pal.action = 'ADMIN_BALANCE_REBATE_LEDGER'
                                         )
                                   ) AS suffix_debt
                                   FROM (
                                       SELECT DISTINCT created_at
                                       FROM user_affiliate_ledger
                                       WHERE user_id = $1 AND action = 'refund_reversal' AND wallet_target = 'affiliate' AND source_order_id IS NULL
                                         AND NOT EXISTS (
                                             SELECT 1 FROM payment_audit_logs pal
                                             WHERE pal.order_id = 'aff_ledger:' || user_affiliate_ledger.id::text
                                               AND pal.action = 'ADMIN_BALANCE_REBATE_REVERSAL_LEDGER'
                                         )
                                   ) r0
                               ) null_rev_suffix
                           ), 0),
                           0
                       ),
                       0
                   )
               )`,
		targetFilter,
		priorSettledFilterP,
		targetFilterUAL,
		targetFilterUAL,
		targetFilterUAL,
		priorSettledFilterP,
	)
}

var affiliateUserOverviewSQL = fmt.Sprintf(`
SELECT ua.user_id,
       COALESCE(u.email, ''),
       COALESCE(u.username, ''),
       ua.aff_code,
       COALESCE(ua.aff_rebate_rate_percent, 0)::double precision,
       (ua.aff_rebate_rate_percent IS NOT NULL) AS has_custom_rate,
       ua.aff_count,
       COALESCE(rebated.rebated_invitee_count, 0),
       (ua.aff_quota + COALESCE(matured.matured_frozen_quota, 0))::double precision,
       ua.aff_history_quota::double precision
FROM user_affiliates ua
JOIN users u ON u.id = ua.user_id
LEFT JOIN (
    SELECT user_id, COUNT(DISTINCT source_user_id)::integer AS rebated_invitee_count
    FROM user_affiliate_ledger
    WHERE user_id = $1 AND action = 'accrue' AND source_user_id IS NOT NULL
    GROUP BY user_id
) rebated ON rebated.user_id = ua.user_id
LEFT JOIN (
    SELECT ua_cap.user_id,
           LEAST(
               GREATEST(ua_cap.aff_frozen_quota - COALESCE(locked.still_locked_net, 0), 0),
               COALESCE(m.matured_net, 0)
           )::double precision AS matured_frozen_quota
    FROM user_affiliates ua_cap
    LEFT JOIN (
        SELECT $1::bigint AS user_id,
               %s AS matured_net
    ) m ON m.user_id = ua_cap.user_id
    LEFT JOIN (
        SELECT $1::bigint AS user_id,
               %s AS still_locked_net
    ) locked ON locked.user_id = ua_cap.user_id
    WHERE ua_cap.user_id = $1
) matured ON matured.user_id = ua.user_id
WHERE ua.user_id = $1
LIMIT 1`,
	buildAffiliateOverviewBucketNetSQL("frozen_until IS NOT NULL AND frozen_until <= NOW()", "frozen_until IS NULL"),
	buildAffiliateOverviewBucketNetSQL("frozen_until IS NOT NULL AND frozen_until > NOW()", "(frozen_until IS NULL OR frozen_until <= NOW())"),
)

type affiliateQueryExecer interface {
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	ExecContext(ctx context.Context, query string, args ...any) (sql.Result, error)
}

type affiliateRepository struct {
	client *dbent.Client
}

func NewAffiliateRepository(client *dbent.Client, _ *sql.DB) service.AffiliateRepository {
	return &affiliateRepository{client: client}
}

func (r *affiliateRepository) EnsureUserAffiliate(ctx context.Context, userID int64) (*service.AffiliateSummary, error) {
	if userID <= 0 {
		return nil, service.ErrUserNotFound
	}
	client := clientFromContext(ctx, r.client)
	return ensureUserAffiliateWithClient(ctx, client, userID)
}

func (r *affiliateRepository) GetAffiliateByCode(ctx context.Context, code string) (*service.AffiliateSummary, error) {
	client := clientFromContext(ctx, r.client)
	return queryAffiliateByCode(ctx, client, code)
}

const affiliateMaxCycleHops = 16

func (r *affiliateRepository) BindInviter(ctx context.Context, userID, inviterID int64, code string) (bool, error) {
	if userID <= 0 || inviterID <= 0 || userID == inviterID {
		return false, service.ErrSubsiteAffiliateCycle
	}
	var bound bool
	err := r.withTx(ctx, func(txCtx context.Context, txClient *dbent.Client) error {
		if _, err := ensureUserAffiliateWithClient(txCtx, txClient, userID); err != nil {
			return err
		}
		if _, err := ensureUserAffiliateWithClient(txCtx, txClient, inviterID); err != nil {
			return err
		}

		// Lock target invitee affiliate row first to make binding atomic & idempotent.
		lockRows, err := txClient.QueryContext(txCtx,
			"SELECT inviter_id FROM user_affiliates WHERE user_id = $1 FOR UPDATE",
			userID,
		)
		if err != nil {
			return fmt.Errorf("lock invitee affiliate row: %w", err)
		}
		var existingInviter sql.NullInt64
		if lockRows.Next() {
			if scanErr := lockRows.Scan(&existingInviter); scanErr != nil {
				_ = lockRows.Close()
				return fmt.Errorf("scan invitee inviter_id: %w", scanErr)
			}
		}
		if err := lockRows.Err(); err != nil {
			_ = lockRows.Close()
			return fmt.Errorf("lock invitee affiliate row: %w", err)
		}
		if err := lockRows.Close(); err != nil {
			return fmt.Errorf("close invitee lock rows: %w", err)
		}
		if existingInviter.Valid && existingInviter.Int64 > 0 {
			bound = false
			return nil
		}

		// Enforce subsite tenant isolation on invite binding.
		if err := validateInviterSubsiteBoundaryTx(txCtx, txClient, userID, inviterID); err != nil {
			return err
		}

		// Cycle check: walk up to 16 ancestor hops starting from inviterID.
		cur := inviterID
		visited := make(map[int64]struct{}, affiliateMaxCycleHops)
		visited[cur] = struct{}{}
		for hop := 0; hop < affiliateMaxCycleHops; hop++ {
			hopRows, hErr := txClient.QueryContext(txCtx,
				"SELECT inviter_id FROM user_affiliates WHERE user_id = $1 FOR SHARE",
				cur,
			)
			if hErr != nil {
				return fmt.Errorf("walk affiliate ancestor chain: %w", hErr)
			}
			var parent sql.NullInt64
			hasRow := hopRows.Next()
			if hasRow {
				if scanErr := hopRows.Scan(&parent); scanErr != nil {
					_ = hopRows.Close()
					return fmt.Errorf("scan affiliate ancestor: %w", scanErr)
				}
			}
			if hErr := hopRows.Err(); hErr != nil {
				_ = hopRows.Close()
				return fmt.Errorf("walk affiliate ancestor chain: %w", hErr)
			}
			if closeErr := hopRows.Close(); closeErr != nil {
				return fmt.Errorf("close affiliate ancestor rows: %w", closeErr)
			}
			if !hasRow || !parent.Valid || parent.Int64 <= 0 {
				break
			}
			if parent.Int64 == userID {
				return service.ErrSubsiteAffiliateCycle
			}
			if _, seen := visited[parent.Int64]; seen {
				return service.ErrSubsiteAffiliateCycle
			}
			visited[parent.Int64] = struct{}{}
			cur = parent.Int64
		}

		res, err := txClient.ExecContext(txCtx,
			"UPDATE user_affiliates SET inviter_id = $1, invited_via_code = NULLIF($3, ''), updated_at = NOW() WHERE user_id = $2 AND inviter_id IS NULL",
			inviterID, userID, code,
		)
		if err != nil {
			return fmt.Errorf("bind inviter: %w", err)
		}
		affected, _ := res.RowsAffected()
		if affected == 0 {
			bound = false
			return nil
		}

		if _, err = txClient.ExecContext(txCtx,
			"UPDATE user_affiliates SET aff_count = aff_count + 1, updated_at = NOW() WHERE user_id = $1",
			inviterID,
		); err != nil {
			return fmt.Errorf("increment inviter aff_count: %w", err)
		}
		bound = true
		return nil
	})
	if err != nil {
		return false, err
	}
	return bound, nil
}

func validateInviterSubsiteBoundaryTx(ctx context.Context, txClient *dbent.Client, inviteeID, inviterID int64) error {
	rows, err := txClient.QueryContext(ctx,
		`SELECT id, subsite_id FROM users WHERE id IN ($1, $2)`,
		inviteeID, inviterID,
	)
	if err != nil {
		return fmt.Errorf("query users subsite boundary: %w", err)
	}
	var (
		inviteeFound bool
		inviterFound bool
		inviteeSubID sql.NullInt64
		inviterSubID sql.NullInt64
	)
	for rows.Next() {
		var uid int64
		var sid sql.NullInt64
		if scanErr := rows.Scan(&uid, &sid); scanErr != nil {
			_ = rows.Close()
			return fmt.Errorf("scan user subsite boundary: %w", scanErr)
		}
		if uid == inviteeID {
			inviteeFound = true
			inviteeSubID = sid
		}
		if uid == inviterID {
			inviterFound = true
			inviterSubID = sid
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return fmt.Errorf("query users subsite boundary: %w", err)
	}
	if err := rows.Close(); err != nil {
		return fmt.Errorf("close user subsite boundary rows: %w", err)
	}
	if !inviteeFound || !inviterFound {
		return nil
	}

	if !inviteeSubID.Valid || inviteeSubID.Int64 <= 0 {
		if inviterSubID.Valid && inviterSubID.Int64 > 0 {
			return service.ErrSubsiteUserNotMember
		}
		return nil
	}

	subRows, err := txClient.QueryContext(ctx,
		`SELECT status, owner_user_id FROM subsites WHERE id = $1`,
		inviteeSubID.Int64,
	)
	if err != nil {
		return fmt.Errorf("query invitee subsite owner: %w", err)
	}
	var status string
	var ownerID int64
	hasSub := subRows.Next()
	if hasSub {
		if scanErr := subRows.Scan(&status, &ownerID); scanErr != nil {
			_ = subRows.Close()
			return fmt.Errorf("scan invitee subsite owner: %w", scanErr)
		}
	}
	if err := subRows.Err(); err != nil {
		_ = subRows.Close()
		return fmt.Errorf("query invitee subsite owner: %w", err)
	}
	if err := subRows.Close(); err != nil {
		return fmt.Errorf("close invitee subsite owner rows: %w", err)
	}
	if !hasSub || status == service.SubsiteStatusClosed {
		return nil
	}
	sameSubsite := inviterSubID.Valid && inviterSubID.Int64 == inviteeSubID.Int64
	isOwner := inviterID == ownerID
	if !sameSubsite && !isOwner {
		return service.ErrSubsiteUserNotMember
	}
	return nil
}

func roundAffiliateQuota(v float64) float64 {
	const scale = 1e8
	return math.Round(v*scale) / scale
}

// floorAffiliateQuotaRemaining returns floor((capVal - existing), 8 decimals)
// using exact decimal arithmetic so rounding can never push accrued quota above
// the configured per-invitee cap.
func floorAffiliateQuotaRemaining(capVal, existing float64) float64 {
	if capVal <= 0 || math.IsNaN(capVal) || math.IsInf(capVal, 0) || math.IsNaN(existing) || math.IsInf(existing, 0) {
		return 0
	}
	rem := decimal.NewFromFloat(capVal).Sub(decimal.NewFromFloat(existing))
	if !rem.IsPositive() {
		return 0
	}
	v, _ := rem.Truncate(8).Float64()
	if v <= 0 {
		return 0
	}
	return v
}

func (r *affiliateRepository) AccrueQuota(ctx context.Context, inviterID, inviteeUserID int64, amount float64, freezeHours int, sourceOrderID *int64) (bool, error) {
	applied, err := r.AccrueQuotaWithCap(ctx, inviterID, inviteeUserID, amount, freezeHours, sourceOrderID, 0)
	if err != nil {
		return false, err
	}
	return applied > 0, nil
}

// AccrueQuotaWithCap accrues rebate quota inside a single transaction under the
// inviter's row lock, enforcing perInviteeCap atomically so concurrent orders
// from the same invitee cannot overshoot the configured cap.
func (r *affiliateRepository) AccrueQuotaWithCap(ctx context.Context, inviterID, inviteeUserID int64, amount float64, freezeHours int, sourceOrderID *int64, perInviteeCap float64) (float64, error) {
	if amount <= 0 || math.IsNaN(amount) || math.IsInf(amount, 0) {
		return 0, nil
	}

	var applied float64
	err := r.withTx(ctx, func(txCtx context.Context, txClient *dbent.Client) error {
		// L1: Check whether inviter owns an active/suspended subsite BEFORE L2 user_affiliates.
		ownerSubsiteID, _, routeToSubsite, err := resolveOwnerActiveSubsiteTx(txCtx, txClient, inviterID)
		if err != nil {
			return err
		}

		// L2: Lock inviter row in user_affiliates.
		lockRows, err := txClient.QueryContext(txCtx,
			`SELECT user_id FROM user_affiliates WHERE user_id = $1 FOR UPDATE`,
			inviterID)
		if err != nil {
			return fmt.Errorf("lock affiliate inviter: %w", err)
		}
		hasInviter := lockRows.Next()
		if err := lockRows.Err(); err != nil {
			_ = lockRows.Close()
			return fmt.Errorf("lock affiliate inviter: %w", err)
		}
		if err := lockRows.Close(); err != nil {
			return fmt.Errorf("close affiliate inviter lock: %w", err)
		}
		if !hasInviter {
			return nil
		}

		accrueAmount := roundAffiliateQuota(amount)
		if perInviteeCap > 0 && !math.IsNaN(perInviteeCap) && !math.IsInf(perInviteeCap, 0) {
			capRows, err := txClient.QueryContext(txCtx,
				`SELECT COALESCE(SUM(amount), 0)::double precision FROM user_affiliate_ledger WHERE user_id = $1 AND source_user_id = $2 AND action = 'accrue'`,
				inviterID, inviteeUserID)
			if err != nil {
				return fmt.Errorf("query accrued rebate under lock: %w", err)
			}
			var existing float64
			if capRows.Next() {
				if err := capRows.Scan(&existing); err != nil {
					_ = capRows.Close()
					return fmt.Errorf("scan accrued rebate under lock: %w", err)
				}
			}
			if err := capRows.Err(); err != nil {
				_ = capRows.Close()
				return fmt.Errorf("query accrued rebate under lock: %w", err)
			}
			if err := capRows.Close(); err != nil {
				return fmt.Errorf("close accrued rebate lock rows: %w", err)
			}
			if existing >= perInviteeCap {
				return nil
			}
			remaining := floorAffiliateQuotaRemaining(perInviteeCap, existing)
			if remaining <= 0 {
				return nil
			}
			if accrueAmount > remaining {
				accrueAmount = remaining
			}
		}
		if accrueAmount <= 0 {
			return nil
		}

		if routeToSubsite && ownerSubsiteID > 0 {
			// Active/suspended subsite owners settle directly into subsite_wallets;
			// user_affiliates only records aff_history_quota for consistent stats.
			res, err := txClient.ExecContext(txCtx,
				"UPDATE user_affiliates SET aff_history_quota = aff_history_quota + $1, updated_at = NOW() WHERE user_id = $2",
				accrueAmount, inviterID,
			)
			if err != nil {
				return err
			}
			if affected, _ := res.RowsAffected(); affected == 0 {
				return nil
			}

			var (
				affLedgerID int64
				frozenUntil sql.NullTime
				lRows       *sql.Rows
				lErr        error
			)
			if freezeHours > 0 {
				lRows, lErr = txClient.QueryContext(txCtx, `
INSERT INTO user_affiliate_ledger (
    user_id, action, amount, source_user_id, source_order_id, frozen_until,
    wallet_target, wallet_subsite_id, created_at, updated_at
) VALUES ($1, 'accrue', $2, $3, $4, NOW() + make_interval(hours => $5), 'subsite', $6, NOW(), NOW())
RETURNING id, frozen_until`,
					inviterID, accrueAmount, inviteeUserID, nullableInt64Arg(sourceOrderID), freezeHours, ownerSubsiteID)
			} else {
				lRows, lErr = txClient.QueryContext(txCtx, `
INSERT INTO user_affiliate_ledger (
    user_id, action, amount, source_user_id, source_order_id,
    wallet_target, wallet_subsite_id, created_at, updated_at
) VALUES ($1, 'accrue', $2, $3, $4, 'subsite', $5, NOW(), NOW())
RETURNING id, frozen_until`,
					inviterID, accrueAmount, inviteeUserID, nullableInt64Arg(sourceOrderID), ownerSubsiteID)
			}
			if lErr != nil {
				return fmt.Errorf("insert affiliate accrue ledger (subsite wallet): %w", lErr)
			}
			if lRows.Next() {
				if scanErr := lRows.Scan(&affLedgerID, &frozenUntil); scanErr != nil {
					_ = lRows.Close()
					return fmt.Errorf("scan affiliate accrue ledger (subsite wallet): %w", scanErr)
				}
			}
			if rErr := lRows.Err(); rErr != nil {
				_ = lRows.Close()
				return fmt.Errorf("insert affiliate accrue ledger (subsite wallet): %w", rErr)
			}
			if closeErr := lRows.Close(); closeErr != nil {
				return fmt.Errorf("close affiliate accrue ledger rows (subsite wallet): %w", closeErr)
			}

			note := fmt.Sprintf("main-site invite rebate for user #%d", inviteeUserID)
			if _, err := creditAffiliateRebateToWalletTx(txCtx, txClient, affiliateSubsiteCreditInput{
				SubsiteID:         ownerSubsiteID,
				InviterID:         inviterID,
				InviteeUserID:     inviteeUserID,
				SourceOrderID:     sourceOrderID,
				AffiliateLedgerID: affLedgerID,
				SourceType:        service.SubsiteLedgerSourceMainSiteInviteRebate,
				Amount:            decimal.NewFromFloat(accrueAmount).Truncate(8),
				FreezeHours:       freezeHours,
				FrozenUntil:       frozenUntil,
				Note:              note,
			}); err != nil {
				return err
			}

			applied = accrueAmount
			return nil
		}

		// freezeHours > 0: add to frozen quota; == 0: add to available quota directly
		var updateSQL string
		if freezeHours > 0 {
			updateSQL = "UPDATE user_affiliates SET aff_frozen_quota = aff_frozen_quota + $1, aff_history_quota = aff_history_quota + $1, updated_at = NOW() WHERE user_id = $2"
		} else {
			updateSQL = "UPDATE user_affiliates SET aff_quota = aff_quota + $1, aff_history_quota = aff_history_quota + $1, updated_at = NOW() WHERE user_id = $2"
		}
		res, err := txClient.ExecContext(txCtx, updateSQL, accrueAmount, inviterID)
		if err != nil {
			return err
		}
		affected, _ := res.RowsAffected()
		if affected == 0 {
			return nil
		}

		if freezeHours > 0 {
			if _, err = txClient.ExecContext(txCtx, `
INSERT INTO user_affiliate_ledger (user_id, action, amount, source_user_id, source_order_id, frozen_until, created_at, updated_at)
VALUES ($1, 'accrue', $2, $3, $4, NOW() + make_interval(hours => $5), NOW(), NOW())`,
				inviterID, accrueAmount, inviteeUserID, nullableInt64Arg(sourceOrderID), freezeHours); err != nil {
				return fmt.Errorf("insert affiliate accrue ledger: %w", err)
			}
		} else {
			if _, err = txClient.ExecContext(txCtx, `
INSERT INTO user_affiliate_ledger (user_id, action, amount, source_user_id, source_order_id, created_at, updated_at)
VALUES ($1, 'accrue', $2, $3, $4, NOW(), NOW())`, inviterID, accrueAmount, inviteeUserID, nullableInt64Arg(sourceOrderID)); err != nil {
				return fmt.Errorf("insert affiliate accrue ledger: %w", err)
			}
		}

		applied = accrueAmount
		return nil
	})
	if err != nil {
		return 0, err
	}
	return applied, nil
}

func sumUnsettledPersonalSettlementsEntTx(ctx context.Context, client *dbent.Client, userID int64) (decimal.Decimal, error) {
	rows, err := client.QueryContext(ctx, `
		SELECT COALESCE(SUM(
			CASE
				WHEN s.status IN (0, 1) AND s.expires_at > NOW() THEN s.hold_usd
				WHEN s.status = 2 AND COALESCE(s.request_fingerprint, '') NOT LIKE 'pg-direct-hold:%' THEN s.amount_usd
				WHEN s.status = 3 THEN s.amount_usd
				ELSE 0
			END
		), 0)::text
		FROM billing_balance_settlements AS s
		WHERE s.user_id = $1
		  AND s.team_id IS NULL
		  AND s.status IN (0, 1, 2, 3)
		  AND s.user_id > 0
	`, userID)
	if err != nil {
		return decimal.Zero, err
	}
	var unsettledStr string
	if rows.Next() {
		if scanErr := rows.Scan(&unsettledStr); scanErr != nil {
			_ = rows.Close()
			return decimal.Zero, scanErr
		}
	}
	if rErr := rows.Err(); rErr != nil {
		_ = rows.Close()
		return decimal.Zero, rErr
	}
	if closeErr := rows.Close(); closeErr != nil {
		return decimal.Zero, closeErr
	}
	d, _ := decimal.NewFromString(strings.TrimSpace(unsettledStr))
	d = d.Truncate(8)
	if d.IsNegative() {
		return decimal.Zero, nil
	}
	return d, nil
}

// AccrueSubsiteSplitQuotaWithCap atomically accrues a subsite invite rebate
// split between platform share (up to baseline rate) and subsite owner excess
// share (funded from subsite_wallets.available_commission first, then owner
// users.balance). Zero-overdraft is strictly enforced: if the owner lacks
// available funds or carries debt, only platformAmount is accrued and an audit
// warning is written to subsite_audit_logs so buyer recharge never fails.
func (r *affiliateRepository) AccrueSubsiteSplitQuotaWithCap(ctx context.Context, input service.AffiliateSubsiteSplitAccrualInput) (service.AffiliateSubsiteSplitAccrualResult, error) {
	platformDec := input.PlatformAmount.Truncate(8)
	if platformDec.IsNegative() {
		platformDec = decimal.Zero
	}
	excessDec := input.OwnerExcessAmount.Truncate(8)
	if excessDec.IsNegative() {
		excessDec = decimal.Zero
	}
	if platformDec.IsZero() && excessDec.IsZero() {
		return service.AffiliateSubsiteSplitAccrualResult{}, nil
	}

	var result service.AffiliateSubsiteSplitAccrualResult
	err := r.withTx(ctx, func(txCtx context.Context, txClient *dbent.Client) error {
		// Step 0 (L1): Resolve whether inviter owns an active/suspended subsite
		// BEFORE locking L2 user_affiliates.
		ownerSubsiteID, _, routeToSubsite, err := resolveOwnerActiveSubsiteTx(txCtx, txClient, input.InviterID)
		if err != nil {
			return err
		}

		// Step 1 (L2): Lock inviter user_affiliates row first (canonical lock order:
		// subsites(SHARE) -> user_affiliates -> subsite_wallets(ASC) -> users).
		lockRows, err := txClient.QueryContext(txCtx,
			`SELECT user_id FROM user_affiliates WHERE user_id = $1 FOR UPDATE`,
			input.InviterID,
		)
		if err != nil {
			return fmt.Errorf("lock affiliate inviter: %w", err)
		}
		hasInviter := lockRows.Next()
		if err := lockRows.Err(); err != nil {
			_ = lockRows.Close()
			return fmt.Errorf("lock affiliate inviter: %w", err)
		}
		if err := lockRows.Close(); err != nil {
			return fmt.Errorf("close affiliate inviter lock: %w", err)
		}
		if !hasInviter {
			return nil
		}

		// Step 2: Enforce per-invitee cap inside the lock across total accrued rebate.
		if input.PerInviteeCap > 0 && !math.IsNaN(input.PerInviteeCap) && !math.IsInf(input.PerInviteeCap, 0) {
			capRows, cErr := txClient.QueryContext(txCtx,
				`SELECT COALESCE(SUM(amount), 0)::double precision FROM user_affiliate_ledger WHERE user_id = $1 AND source_user_id = $2 AND action = 'accrue'`,
				input.InviterID, input.InviteeUserID,
			)
			if cErr != nil {
				return fmt.Errorf("query accrued rebate under lock: %w", cErr)
			}
			var existing float64
			if capRows.Next() {
				if scanErr := capRows.Scan(&existing); scanErr != nil {
					_ = capRows.Close()
					return fmt.Errorf("scan accrued rebate under lock: %w", scanErr)
				}
			}
			if cErr := capRows.Err(); cErr != nil {
				_ = capRows.Close()
				return fmt.Errorf("query accrued rebate under lock: %w", cErr)
			}
			if closeErr := capRows.Close(); closeErr != nil {
				return fmt.Errorf("close accrued rebate lock rows: %w", closeErr)
			}
			remaining := decimal.NewFromFloat(input.PerInviteeCap).Sub(decimal.NewFromFloat(existing)).Truncate(8)
			if !remaining.IsPositive() {
				return nil
			}
			if platformDec.GreaterThan(remaining) {
				platformDec = remaining
			}
			remAfterPlat := remaining.Sub(platformDec).Truncate(8)
			if remAfterPlat.IsNegative() {
				remAfterPlat = decimal.Zero
			}
			if excessDec.GreaterThan(remAfterPlat) {
				excessDec = remAfterPlat
			}
		}

		if platformDec.IsZero() && excessDec.IsZero() {
			return nil
		}

		// Step 3 (L4 -> L6): Fund owner excess share without ever causing overdraft or debt.
		// If inviter also routes to a different subsite wallet, pre-lock both wallets in
		// ascending subsite_id order BEFORE locking users to guarantee zero AB-BA deadlocks.
		commDeducted := decimal.Zero
		balDeducted := decimal.Zero
		insufficientFunds := false
		ownerWalletPrelocked := false
		if excessDec.IsPositive() {
			walletIDsToLock := []int64{input.SubsiteID}
			if routeToSubsite && ownerSubsiteID > 0 && ownerSubsiteID != input.SubsiteID {
				walletIDsToLock = uniqueSortedPositiveIDs(input.SubsiteID, ownerSubsiteID)
			}
			var availRaw, withdrawnRaw, debtRaw string
			var hasWallet bool
			for _, wid := range walletIDsToLock {
				if _, err := txClient.ExecContext(txCtx,
					`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`,
					wid,
				); err != nil {
					return fmt.Errorf("ensure subsite wallet: %w", err)
				}
				wRows, wErr := txClient.QueryContext(txCtx,
					`SELECT available_commission::text, total_withdrawn::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`,
					wid,
				)
				if wErr != nil {
					return fmt.Errorf("lock subsite wallet: %w", wErr)
				}
				var aRaw, wtRaw, dRaw string
				rowPresent := wRows.Next()
				if rowPresent {
					if scanErr := wRows.Scan(&aRaw, &wtRaw, &dRaw); scanErr != nil {
						_ = wRows.Close()
						return fmt.Errorf("scan subsite wallet: %w", scanErr)
					}
				}
				if wErr := wRows.Err(); wErr != nil {
					_ = wRows.Close()
					return fmt.Errorf("lock subsite wallet: %w", wErr)
				}
				if closeErr := wRows.Close(); closeErr != nil {
					return fmt.Errorf("close subsite wallet rows: %w", closeErr)
				}
				if wid == input.SubsiteID && rowPresent {
					hasWallet = true
					availRaw, withdrawnRaw, debtRaw = aRaw, wtRaw, dRaw
				}
				if routeToSubsite && wid == ownerSubsiteID && rowPresent {
					ownerWalletPrelocked = true
				}
			}

			uRows, uErr := txClient.QueryContext(txCtx,
				`SELECT balance::text, frozen_balance::text FROM users WHERE id = $1 AND deleted_at IS NULL FOR UPDATE`,
				input.OwnerUserID,
			)
			if uErr != nil {
				return fmt.Errorf("lock subsite owner balance: %w", uErr)
			}
			var balRaw, frozenRaw string
			hasOwner := uRows.Next()
			if hasOwner {
				if scanErr := uRows.Scan(&balRaw, &frozenRaw); scanErr != nil {
					_ = uRows.Close()
					return fmt.Errorf("scan subsite owner balance: %w", scanErr)
				}
			}
			if uErr := uRows.Err(); uErr != nil {
				_ = uRows.Close()
				return fmt.Errorf("lock subsite owner balance: %w", uErr)
			}
			if closeErr := uRows.Close(); closeErr != nil {
				return fmt.Errorf("close subsite owner balance rows: %w", closeErr)
			}

			availComm := decimal.Zero
			totalWithdrawn := decimal.Zero
			debtBal := decimal.Zero
			if hasWallet {
				availComm, _ = decimal.NewFromString(strings.TrimSpace(availRaw))
				totalWithdrawn, _ = decimal.NewFromString(strings.TrimSpace(withdrawnRaw))
				debtBal, _ = decimal.NewFromString(strings.TrimSpace(debtRaw))
			}
			ownerSpendable := decimal.Zero
			if hasOwner {
				_ = frozenRaw
				ownerBal, _ := decimal.NewFromString(strings.TrimSpace(balRaw))
				unsettledPersonal, uErr := sumUnsettledPersonalSettlementsEntTx(txCtx, txClient, input.OwnerUserID)
				if uErr != nil {
					return fmt.Errorf("sum unsettled personal settlements for subsite owner: %w", uErr)
				}
				ownerSpendable = ownerBal.Sub(unsettledPersonal).Truncate(8)
				if ownerSpendable.IsNegative() {
					ownerSpendable = decimal.Zero
				}
			}

			totalSpendable := availComm.Add(ownerSpendable)
			if !hasWallet || !hasOwner || debtBal.IsPositive() || totalSpendable.LessThan(excessDec) {
				insufficientFunds = true
				auditDetail, _ := json.Marshal(map[string]any{
					"inviter_id":           input.InviterID,
					"invitee_user_id":      input.InviteeUserID,
					"source_order_id":      nullableInt64Arg(input.SourceOrderID),
					"requested_excess":     excessDec.StringFixed(8),
					"available_commission": availComm.StringFixed(8),
					"owner_spendable":      ownerSpendable.StringFixed(8),
					"debt_balance":         debtBal.StringFixed(8),
					"effective_rate":       input.EffectiveRatePercent,
					"baseline_rate":        input.BaselineRatePercent,
					"platform_amount_kept": platformDec.StringFixed(8),
				})
				targetType := "affiliate_accrual"
				targetID := fmt.Sprintf("invitee:%d", input.InviteeUserID)
				if input.SourceOrderID != nil && *input.SourceOrderID > 0 {
					targetType = "order"
					targetID = fmt.Sprintf("%d", *input.SourceOrderID)
				}
				if _, aErr := txClient.ExecContext(txCtx,
					`INSERT INTO subsite_audit_logs (subsite_id, actor_user_id, action, target_type, target_id, detail_json, ip)
					 VALUES ($1, $2, 'invite_rebate_excess_insufficient_funds', $3, $4, $5::jsonb, '')`,
					input.SubsiteID, input.OwnerUserID, targetType, targetID, string(auditDetail),
				); aErr != nil {
					return fmt.Errorf("insert insufficient-funds invite audit: %w", aErr)
				}
				excessDec = decimal.Zero
			} else {
				commDeducted = decimal.Min(availComm, excessDec).Truncate(8)
				balDeducted = excessDec.Sub(commDeducted).Truncate(8)
				if commDeducted.IsPositive() {
					nextAvail := availComm.Sub(commDeducted).Truncate(8)
					nextWithdrawn := totalWithdrawn.Add(commDeducted).Truncate(8)
					if _, wUpdErr := txClient.ExecContext(txCtx,
						`UPDATE subsite_wallets SET available_commission = $1, total_withdrawn = $2, updated_at = NOW() WHERE subsite_id = $3`,
						nextAvail.StringFixed(8), nextWithdrawn.StringFixed(8), input.SubsiteID,
					); wUpdErr != nil {
						return fmt.Errorf("deduct subsite wallet commission for invite excess: %w", wUpdErr)
					}
				}
				if balDeducted.IsPositive() {
					uUpdRes, uUpdErr := txClient.ExecContext(txCtx,
						`UPDATE users SET balance = balance - $1, updated_at = NOW() WHERE id = $2 AND deleted_at IS NULL AND balance >= $1`,
						balDeducted.StringFixed(8), input.OwnerUserID,
					)
					if uUpdErr != nil {
						return fmt.Errorf("deduct subsite owner balance for invite excess: %w", uUpdErr)
					}
					if n, _ := uUpdRes.RowsAffected(); n != 1 {
						return fmt.Errorf("deduct subsite owner balance for invite excess: insufficient balance")
					}
				}
			}
		}

		totalDec := platformDec.Add(excessDec).Truncate(8)
		totalFloat, _ := totalDec.Float64()
		if !totalDec.IsPositive() || totalFloat <= 0 {
			result.OwnerInsufficientFunds = insufficientFunds
			return nil
		}

		var affLedgerID int64
		var frozenUntil sql.NullTime
		if routeToSubsite && ownerSubsiteID > 0 {
			res, err := txClient.ExecContext(txCtx,
				"UPDATE user_affiliates SET aff_history_quota = aff_history_quota + $1, updated_at = NOW() WHERE user_id = $2",
				totalDec.StringFixed(8), input.InviterID,
			)
			if err != nil {
				return err
			}
			if affected, _ := res.RowsAffected(); affected == 0 {
				return nil
			}
			var (
				lRows *sql.Rows
				lErr  error
			)
			if input.FreezeHours > 0 {
				lRows, lErr = txClient.QueryContext(txCtx, `
INSERT INTO user_affiliate_ledger (
    user_id, action, amount, source_user_id, source_order_id, frozen_until,
    platform_amount, subsite_owner_excess_amount, subsite_id, owner_commission_deducted, owner_balance_deducted,
    wallet_target, wallet_subsite_id, created_at, updated_at
) VALUES ($1, 'accrue', $2, $3, $4, NOW() + make_interval(hours => $5), $6, $7, $8, $9, $10, 'subsite', $11, NOW(), NOW())
RETURNING id, frozen_until`,
					input.InviterID, totalDec.StringFixed(8), input.InviteeUserID, nullableInt64Arg(input.SourceOrderID), input.FreezeHours,
					platformDec.StringFixed(8), excessDec.StringFixed(8), input.SubsiteID, commDeducted.StringFixed(8), balDeducted.StringFixed(8),
					ownerSubsiteID,
				)
			} else {
				lRows, lErr = txClient.QueryContext(txCtx, `
INSERT INTO user_affiliate_ledger (
    user_id, action, amount, source_user_id, source_order_id,
    platform_amount, subsite_owner_excess_amount, subsite_id, owner_commission_deducted, owner_balance_deducted,
    wallet_target, wallet_subsite_id, created_at, updated_at
) VALUES ($1, 'accrue', $2, $3, $4, $5, $6, $7, $8, $9, 'subsite', $10, NOW(), NOW())
RETURNING id, frozen_until`,
					input.InviterID, totalDec.StringFixed(8), input.InviteeUserID, nullableInt64Arg(input.SourceOrderID),
					platformDec.StringFixed(8), excessDec.StringFixed(8), input.SubsiteID, commDeducted.StringFixed(8), balDeducted.StringFixed(8),
					ownerSubsiteID,
				)
			}
			if lErr != nil {
				return fmt.Errorf("insert subsite affiliate accrue ledger (subsite wallet): %w", lErr)
			}
			if lRows.Next() {
				if scanErr := lRows.Scan(&affLedgerID, &frozenUntil); scanErr != nil {
					_ = lRows.Close()
					return fmt.Errorf("scan subsite affiliate accrue ledger (subsite wallet): %w", scanErr)
				}
			}
			if rErr := lRows.Err(); rErr != nil {
				_ = lRows.Close()
				return fmt.Errorf("insert subsite affiliate accrue ledger (subsite wallet): %w", rErr)
			}
			if closeErr := lRows.Close(); closeErr != nil {
				return fmt.Errorf("close subsite affiliate accrue ledger rows (subsite wallet): %w", closeErr)
			}

			note := fmt.Sprintf("subsite invite rebate for user #%d", input.InviteeUserID)
			if _, err := creditAffiliateRebateToWalletTx(txCtx, txClient, affiliateSubsiteCreditInput{
				SubsiteID:           ownerSubsiteID,
				InviterID:           input.InviterID,
				InviteeUserID:       input.InviteeUserID,
				SourceOrderID:       input.SourceOrderID,
				AffiliateLedgerID:   affLedgerID,
				SourceType:          service.SubsiteLedgerSourceSubsiteInviteRebate,
				Amount:              totalDec,
				FreezeHours:         input.FreezeHours,
				FrozenUntil:         frozenUntil,
				Note:                note,
				WalletAlreadyLocked: ownerWalletPrelocked,
			}); err != nil {
				return err
			}
		} else {
			var updateSQL string
			if input.FreezeHours > 0 {
				updateSQL = "UPDATE user_affiliates SET aff_frozen_quota = aff_frozen_quota + $1, aff_history_quota = aff_history_quota + $1, updated_at = NOW() WHERE user_id = $2"
			} else {
				updateSQL = "UPDATE user_affiliates SET aff_quota = aff_quota + $1, aff_history_quota = aff_history_quota + $1, updated_at = NOW() WHERE user_id = $2"
			}
			res, err := txClient.ExecContext(txCtx, updateSQL, totalDec.StringFixed(8), input.InviterID)
			if err != nil {
				return err
			}
			affected, _ := res.RowsAffected()
			if affected == 0 {
				return nil
			}

			if input.FreezeHours > 0 {
				lRows, lErr := txClient.QueryContext(txCtx, `
INSERT INTO user_affiliate_ledger (
    user_id, action, amount, source_user_id, source_order_id, frozen_until,
    platform_amount, subsite_owner_excess_amount, subsite_id, owner_commission_deducted, owner_balance_deducted,
    created_at, updated_at
) VALUES ($1, 'accrue', $2, $3, $4, NOW() + make_interval(hours => $5), $6, $7, $8, $9, $10, NOW(), NOW())
RETURNING id`,
					input.InviterID, totalDec.StringFixed(8), input.InviteeUserID, nullableInt64Arg(input.SourceOrderID), input.FreezeHours,
					platformDec.StringFixed(8), excessDec.StringFixed(8), input.SubsiteID, commDeducted.StringFixed(8), balDeducted.StringFixed(8),
				)
				if lErr != nil {
					return fmt.Errorf("insert subsite affiliate accrue ledger: %w", lErr)
				}
				if lRows.Next() {
					_ = lRows.Scan(&affLedgerID)
				}
				_ = lRows.Close()
			} else {
				lRows, lErr := txClient.QueryContext(txCtx, `
INSERT INTO user_affiliate_ledger (
    user_id, action, amount, source_user_id, source_order_id,
    platform_amount, subsite_owner_excess_amount, subsite_id, owner_commission_deducted, owner_balance_deducted,
    created_at, updated_at
) VALUES ($1, 'accrue', $2, $3, $4, $5, $6, $7, $8, $9, NOW(), NOW())
RETURNING id`,
					input.InviterID, totalDec.StringFixed(8), input.InviteeUserID, nullableInt64Arg(input.SourceOrderID),
					platformDec.StringFixed(8), excessDec.StringFixed(8), input.SubsiteID, commDeducted.StringFixed(8), balDeducted.StringFixed(8),
				)
				if lErr != nil {
					return fmt.Errorf("insert subsite affiliate accrue ledger: %w", lErr)
				}
				if lRows.Next() {
					_ = lRows.Scan(&affLedgerID)
				}
				_ = lRows.Close()
			}
		}

		if commDeducted.IsPositive() {
			sourceRef := fmt.Sprintf("aff:ledger:%d", affLedgerID)
			note := fmt.Sprintf("invite rebate excess for user #%d (inviter #%d)", input.InviteeUserID, input.InviterID)
			if _, cErr := txClient.ExecContext(txCtx,
				`INSERT INTO subsite_commission_ledger (
					subsite_id, source_type, source_ref_id, user_id, order_id, spread_amount, status, note
				) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
				ON CONFLICT (source_type, source_ref_id) DO NOTHING`,
				input.SubsiteID, service.SubsiteLedgerSourceInviteRebateExcess, sourceRef,
				input.InviterID, nullableInt64Arg(input.SourceOrderID),
				commDeducted.Neg().StringFixed(8), service.SubsiteLedgerStatusSettled, note,
			); cErr != nil {
				return fmt.Errorf("insert subsite commission ledger for invite excess: %w", cErr)
			}
		}

		result.TotalAccrued = totalFloat
		result.PlatformAmount, _ = platformDec.Float64()
		result.OwnerExcessAmount, _ = excessDec.Float64()
		result.OwnerCommissionDeducted, _ = commDeducted.Float64()
		result.OwnerBalanceDeducted, _ = balDeducted.Float64()
		result.OwnerInsufficientFunds = insufficientFunds
		return nil
	})
	if err != nil {
		return service.AffiliateSubsiteSplitAccrualResult{}, err
	}
	return result, nil
}

var errSubsiteOwnerOfflineRebateDuplicate = errors.New("subsite owner offline rebate already recorded")

// subsiteOwnerOfflineRebateAdvisoryLockSQL serializes per-owner Option A
// offline rebate accruals and Channel B balance clawbacks/reclaims even before
// a user_affiliates row exists for the owner.
// Canonical lock order:
//
//	advisory_lock(owner) -> user_affiliates(owner) -> subsite_wallets -> users(ORDER BY id ASC).
const subsiteOwnerOfflineRebateAdvisoryLockSQL = `SELECT pg_advisory_xact_lock(hashtextextended('subsite_owner_offline_rebate:' || $1::text, 0))`

func parseAffiliateDecimal(raw string) decimal.Decimal {
	d, err := decimal.NewFromString(strings.TrimSpace(raw))
	if err != nil {
		return decimal.Zero
	}
	return d.Truncate(8)
}

func querySingleAffiliateDecimalText(ctx context.Context, q affiliateQueryExecer, query string, args ...any) (decimal.Decimal, error) {
	rows, err := q.QueryContext(ctx, query, args...)
	if err != nil {
		return decimal.Zero, err
	}
	var raw string
	if rows.Next() {
		if scanErr := rows.Scan(&raw); scanErr != nil {
			_ = rows.Close()
			return decimal.Zero, scanErr
		}
	}
	if rErr := rows.Err(); rErr != nil {
		_ = rows.Close()
		return decimal.Zero, rErr
	}
	if closeErr := rows.Close(); closeErr != nil {
		return decimal.Zero, closeErr
	}
	return parseAffiliateDecimal(raw), nil
}

// subsiteOwnerOfflineRebateCommissionRefPrefix isolates commission-funded
// sub_user_transfer rebate rows inside subsite_owner_funding_rebates with zero DDL
// so balance external-cash headroom/cash-drop clawbacks and commission earned-spread
// headroom never mix.
const subsiteOwnerOfflineRebateCommissionRefPrefix = "comm:"

// subsiteCommissionTransferProvenanceSQL restricts settled negative
// sub_user_transfer rows in subsite_commission_ledger (alias: scl) to
// commission-funded outflows using verified funding provenance:
//   - Rows explicitly tagged funding_scope = 'commission' or carrying the
//     'subsite-xfer-comm:%' reference prefix are verified commission outflows.
//   - Rows explicitly tagged funding_scope = 'balance' (all new balance-funded
//     transfers) or matched to a balance-funded subsite_owner_funding_rebates
//     row (source_ref_id = scl.source_ref_id without 'comm:') are verified
//     balance outflows and excluded.
//   - Legacy pre-provenance rows (default funding_scope = 'personal' with no
//     balance-rebate provenance) are conservatively counted as commission
//     outflows to preserve the historical anti-loop / zombie-headroom fence.
const subsiteCommissionTransferProvenanceSQL = `
      AND (
          scl.funding_scope = 'commission'
          OR scl.source_ref_id LIKE 'subsite-xfer-comm:%'
          OR (
              scl.funding_scope <> 'balance'
              AND NOT EXISTS (
                  SELECT 1
                  FROM subsite_owner_funding_rebates bal_sofr
                  WHERE bal_sofr.subsite_id = scl.subsite_id
                    AND bal_sofr.source_type = 'sub_user_transfer'
                    AND bal_sofr.source_ref_id = scl.source_ref_id
              )
          )
      )`

// querySubsiteOwnerCommissionHeadroomTx computes the anti-loop, anti-wash-trade
// eligible principal headroom for a commission-funded sub_user_transfer rebate
// from a single atomic PostgreSQL MVCC snapshot (safe under READ COMMITTED).
//
// In addition to non-self-op thawed commission capped by platform_cost and
// subtracting all non-transfer commission outflows, it subtracts:
//   - ALL OTHER settled commission-provenance sub_user_transfer debits in
//     subsite_commission_ledger (excluding verified balance-funded transfers and
//     currentSourceRefID), so clawed-back, unrebated, and historical commission
//     transfers permanently consume headroom without penalizing balance transfers.
//   - Any legacy comm:% subsite_owner_funding_rebates principal scoped to
//     (owner_user_id, subsite_id) whose source_ref_id has no matching ledger row
//     already counted above.
const subsiteOwnerCommissionHeadroomSQL = `
WITH earned AS (
    SELECT
        COALESCE(SUM(GREATEST(scl.spread_amount - scl.reversed_amount, 0)), 0) AS net_earned,
        COALESCE(SUM(
            CASE
                WHEN scl.spread_amount > 0 THEN
                    GREATEST(scl.platform_cost, 0) * (GREATEST(scl.spread_amount - scl.reversed_amount, 0) / scl.spread_amount)
                ELSE 0
            END
        ), 0) AS platform_cost
    FROM subsite_commission_ledger scl
    INNER JOIN groups g ON g.id = scl.group_id AND g.subsite_id IS NULL
    WHERE scl.subsite_id = $1
      AND scl.source_type IN ('usage', 'media', 'batch_image', 'video', 'ws', 'tool')
      AND scl.funding_scope IN ('personal', 'team')
      AND scl.status = 'thawed'
      AND scl.spread_amount > 0
),
transfer_and_neg_adj AS (
    SELECT COALESCE(SUM(ABS(spread_amount)), 0) AS amt
    FROM subsite_commission_ledger
    WHERE subsite_id = $1
      AND (
          (source_type = 'transfer_to_balance' AND status = 'settled' AND spread_amount < 0)
          OR (source_type = 'admin_adjust' AND spread_amount < 0)
      )
),
net_invite_excess AS (
    SELECT GREATEST(
        COALESCE(SUM(CASE WHEN source_type = 'invite_rebate_excess' AND status = 'settled' AND spread_amount < 0 THEN ABS(spread_amount) ELSE 0 END), 0)
        - COALESCE(SUM(CASE WHEN source_type = 'invite_rebate_reversal' AND status = 'settled' AND spread_amount > 0 THEN spread_amount ELSE 0 END), 0),
        0
    ) AS amt
    FROM subsite_commission_ledger
    WHERE subsite_id = $1
      AND source_type IN ('invite_rebate_excess', 'invite_rebate_reversal')
),
withdrawals AS (
    SELECT COALESCE(SUM(amount), 0) AS amt
    FROM subsite_withdrawal_requests
    WHERE subsite_id = $1
      AND status IN ('pending', 'approved', 'paid')
),
comm_redeems AS (
    SELECT COALESCE(SUM(value), 0) AS amt
    FROM redeem_codes
    WHERE subsite_id = $1
      AND type = 'balance'
      AND source_ref LIKE 'subsite:' || $1::text || ':fund:commission:%'
),
other_comm_transfers AS (
    SELECT COALESCE(SUM(ABS(scl.spread_amount)), 0) AS amt
    FROM subsite_commission_ledger scl
    WHERE scl.subsite_id = $1
      AND scl.source_type = 'sub_user_transfer'
      AND scl.status = 'settled'
      AND scl.spread_amount < 0
      AND ($3 = '' OR scl.source_ref_id <> $3)` + subsiteCommissionTransferProvenanceSQL + `
),
legacy_unmatched_rebates AS (
    SELECT COALESCE(SUM(GREATEST(sofr.principal_amount - sofr.reversed_principal, 0)), 0) AS amt
    FROM subsite_owner_funding_rebates sofr
    WHERE sofr.owner_user_id = $2
      AND sofr.subsite_id = $1
      AND sofr.source_type = 'sub_user_transfer'
      AND sofr.source_ref_id LIKE 'comm:%'
      AND NOT EXISTS (
          SELECT 1
          FROM subsite_commission_ledger scl
          WHERE scl.subsite_id = sofr.subsite_id
            AND scl.source_type = 'sub_user_transfer'
            AND scl.status = 'settled'
            AND scl.spread_amount < 0
            AND 'comm:' || scl.source_ref_id = sofr.source_ref_id` + subsiteCommissionTransferProvenanceSQL + `
      )
)
SELECT earned.net_earned::text,
       earned.platform_cost::text,
       transfer_and_neg_adj.amt::text,
       net_invite_excess.amt::text,
       withdrawals.amt::text,
       comm_redeems.amt::text,
       other_comm_transfers.amt::text,
       legacy_unmatched_rebates.amt::text
FROM earned, transfer_and_neg_adj, net_invite_excess, withdrawals, comm_redeems, other_comm_transfers, legacy_unmatched_rebates`

func querySubsiteOwnerCommissionHeadroomTx(
	ctx context.Context,
	tx affiliateQueryExecer,
	subsiteID, ownerUserID int64,
	currentSourceRefID string,
) (decimal.Decimal, error) {
	rows, err := tx.QueryContext(ctx, subsiteOwnerCommissionHeadroomSQL,
		subsiteID, ownerUserID, currentSourceRefID)
	if err != nil {
		return decimal.Zero, fmt.Errorf("query subsite commission headroom snapshot: %w", err)
	}
	var (
		netEarnedRaw, platformCostRaw, transferAndNegAdjRaw, netInviteExcessRaw string
		withdrawalsRaw, commRedeemsRaw, otherCommTransfersRaw, legacyRebatesRaw string
	)
	if rows.Next() {
		if scanErr := rows.Scan(
			&netEarnedRaw, &platformCostRaw, &transferAndNegAdjRaw, &netInviteExcessRaw,
			&withdrawalsRaw, &commRedeemsRaw, &otherCommTransfersRaw, &legacyRebatesRaw,
		); scanErr != nil {
			_ = rows.Close()
			return decimal.Zero, fmt.Errorf("scan subsite commission headroom snapshot: %w", scanErr)
		}
	}
	if rErr := rows.Err(); rErr != nil {
		_ = rows.Close()
		return decimal.Zero, fmt.Errorf("query subsite commission headroom snapshot: %w", rErr)
	}
	if closeErr := rows.Close(); closeErr != nil {
		return decimal.Zero, fmt.Errorf("close subsite commission headroom snapshot rows: %w", closeErr)
	}

	netEarned := parseAffiliateDecimal(netEarnedRaw)
	if netEarned.IsNegative() {
		netEarned = decimal.Zero
	}
	platformCost := parseAffiliateDecimal(platformCostRaw)
	if platformCost.IsNegative() {
		platformCost = decimal.Zero
	}
	eligibleBase := decimal.Min(netEarned, platformCost).Truncate(8)
	if !eligibleBase.IsPositive() {
		return decimal.Zero, nil
	}
	headroom := eligibleBase.
		Sub(parseAffiliateDecimal(transferAndNegAdjRaw)).
		Sub(parseAffiliateDecimal(netInviteExcessRaw)).
		Sub(parseAffiliateDecimal(withdrawalsRaw)).
		Sub(parseAffiliateDecimal(commRedeemsRaw)).
		Sub(parseAffiliateDecimal(otherCommTransfersRaw)).
		Sub(parseAffiliateDecimal(legacyRebatesRaw)).
		Truncate(8)
	if headroom.IsNegative() {
		return decimal.Zero, nil
	}
	return headroom, nil
}

// querySubsiteOwnerCommissionBackingForActiveRebatesTx computes the remaining
// commission backing available to support currently active comm:% rows in
// subsite_owner_funding_rebates during commission-drop reconciliation from a
// single atomic PostgreSQL MVCC snapshot (safe under READ COMMITTED).
//
// For commission-provenance sub_user_transfer debits (excluding verified
// balance-funded transfers), it subtracts the non-active portion
// (ABS(scl.spread_amount) - active_sofr_principal) net of prior commission-drop
// reversals persisted in payment_audit_logs (capped at matched reversed_principal).
// Thus:
//   - Clawed-back commission transfers (whose active rebate principal is zero
//     and which were NOT reversed by a commission-drop reconciliation) count in
//     full as unrebated outflows, consistent with headroom.
//   - Multi-step partial commission-drop reconciliations stay strictly
//     path-independent and idempotent (matching an equivalent single refund).
const subsiteOwnerCommissionBackingSQL = `
WITH earned AS (
    SELECT
        COALESCE(SUM(GREATEST(scl.spread_amount - scl.reversed_amount, 0)), 0) AS net_earned,
        COALESCE(SUM(
            CASE
                WHEN scl.spread_amount > 0 THEN
                    GREATEST(scl.platform_cost, 0) * (GREATEST(scl.spread_amount - scl.reversed_amount, 0) / scl.spread_amount)
                ELSE 0
            END
        ), 0) AS platform_cost
    FROM subsite_commission_ledger scl
    INNER JOIN groups g ON g.id = scl.group_id AND g.subsite_id IS NULL
    WHERE scl.subsite_id = $1
      AND scl.source_type IN ('usage', 'media', 'batch_image', 'video', 'ws', 'tool')
      AND scl.funding_scope IN ('personal', 'team')
      AND scl.status = 'thawed'
      AND scl.spread_amount > 0
),
transfer_and_neg_adj AS (
    SELECT COALESCE(SUM(ABS(spread_amount)), 0) AS amt
    FROM subsite_commission_ledger
    WHERE subsite_id = $1
      AND (
          (source_type = 'transfer_to_balance' AND status = 'settled' AND spread_amount < 0)
          OR (source_type = 'admin_adjust' AND spread_amount < 0)
      )
),
net_invite_excess AS (
    SELECT GREATEST(
        COALESCE(SUM(CASE WHEN source_type = 'invite_rebate_excess' AND status = 'settled' AND spread_amount < 0 THEN ABS(spread_amount) ELSE 0 END), 0)
        - COALESCE(SUM(CASE WHEN source_type = 'invite_rebate_reversal' AND status = 'settled' AND spread_amount > 0 THEN spread_amount ELSE 0 END), 0),
        0
    ) AS amt
    FROM subsite_commission_ledger
    WHERE subsite_id = $1
      AND source_type IN ('invite_rebate_excess', 'invite_rebate_reversal')
),
withdrawals AS (
    SELECT COALESCE(SUM(amount), 0) AS amt
    FROM subsite_withdrawal_requests
    WHERE subsite_id = $1
      AND status IN ('pending', 'approved', 'paid')
),
comm_redeems AS (
    SELECT COALESCE(SUM(value), 0) AS amt
    FROM redeem_codes
    WHERE subsite_id = $1
      AND type = 'balance'
      AND source_ref LIKE 'subsite:' || $1::text || ':fund:commission:%'
),
prior_comm_drop_reversals AS (
    SELECT COALESCE(SUM(
        CASE
            WHEN pal.detail LIKE '{%}' THEN
                CASE
                    WHEN (pal.detail::jsonb->>'reversed_principal') ~ '^[0-9]+(\.[0-9]+)?$'
                    THEN (pal.detail::jsonb->>'reversed_principal')::numeric
                    ELSE 0
                END
            ELSE 0
        END
    ), 0) AS amt
    FROM payment_audit_logs pal
    WHERE pal.action = $2
      AND (
          pal.order_id LIKE 'subsite_comm_drop_revoke:' || $1::text || ':%'
          OR (
              pal.order_id LIKE 'comm_drop:%'
              AND pal.detail LIKE '{%}'
              AND (pal.detail::jsonb->>'subsite_id') = $1::text
          )
      )
),
unrebated_comm_transfers AS (
    SELECT GREATEST(
        COALESCE(SUM(GREATEST(
            ABS(scl.spread_amount)
            - COALESCE(GREATEST(sofr.principal_amount - sofr.reversed_principal, 0), 0),
            0
        )), 0)
        - LEAST(
            (SELECT amt FROM prior_comm_drop_reversals),
            COALESCE(SUM(COALESCE(sofr.reversed_principal, 0)), 0)
        ),
        0
    ) AS amt
    FROM subsite_commission_ledger scl
    LEFT JOIN subsite_owner_funding_rebates sofr
      ON sofr.subsite_id = scl.subsite_id
     AND sofr.source_type = 'sub_user_transfer'
     AND sofr.source_ref_id = 'comm:' || scl.source_ref_id
    WHERE scl.subsite_id = $1
      AND scl.source_type = 'sub_user_transfer'
      AND scl.status = 'settled'
      AND scl.spread_amount < 0` + subsiteCommissionTransferProvenanceSQL + `
)
SELECT earned.net_earned::text,
       earned.platform_cost::text,
       transfer_and_neg_adj.amt::text,
       net_invite_excess.amt::text,
       withdrawals.amt::text,
       comm_redeems.amt::text,
       unrebated_comm_transfers.amt::text
FROM earned, transfer_and_neg_adj, net_invite_excess, withdrawals, comm_redeems, unrebated_comm_transfers`

func querySubsiteOwnerCommissionBackingForActiveRebatesTx(
	ctx context.Context,
	tx affiliateQueryExecer,
	subsiteID int64,
) (decimal.Decimal, error) {
	rows, err := tx.QueryContext(ctx, subsiteOwnerCommissionBackingSQL,
		subsiteID, service.SubsiteCommissionDropOwnerRebateAuditActionReversed)
	if err != nil {
		return decimal.Zero, fmt.Errorf("query subsite commission active backing snapshot: %w", err)
	}
	var (
		netEarnedRaw, platformCostRaw, transferAndNegAdjRaw, netInviteExcessRaw string
		withdrawalsRaw, commRedeemsRaw, unrebatedCommTransfersRaw               string
	)
	if rows.Next() {
		if scanErr := rows.Scan(
			&netEarnedRaw, &platformCostRaw, &transferAndNegAdjRaw, &netInviteExcessRaw,
			&withdrawalsRaw, &commRedeemsRaw, &unrebatedCommTransfersRaw,
		); scanErr != nil {
			_ = rows.Close()
			return decimal.Zero, fmt.Errorf("scan subsite commission active backing snapshot: %w", scanErr)
		}
	}
	if rErr := rows.Err(); rErr != nil {
		_ = rows.Close()
		return decimal.Zero, fmt.Errorf("query subsite commission active backing snapshot: %w", rErr)
	}
	if closeErr := rows.Close(); closeErr != nil {
		return decimal.Zero, fmt.Errorf("close subsite commission active backing snapshot rows: %w", closeErr)
	}

	netEarned := parseAffiliateDecimal(netEarnedRaw)
	if netEarned.IsNegative() {
		netEarned = decimal.Zero
	}
	platformCost := parseAffiliateDecimal(platformCostRaw)
	if platformCost.IsNegative() {
		platformCost = decimal.Zero
	}
	eligibleBase := decimal.Min(netEarned, platformCost).Truncate(8)
	if !eligibleBase.IsPositive() {
		return decimal.Zero, nil
	}
	backing := eligibleBase.
		Sub(parseAffiliateDecimal(transferAndNegAdjRaw)).
		Sub(parseAffiliateDecimal(netInviteExcessRaw)).
		Sub(parseAffiliateDecimal(withdrawalsRaw)).
		Sub(parseAffiliateDecimal(commRedeemsRaw)).
		Sub(parseAffiliateDecimal(unrebatedCommTransfersRaw)).
		Truncate(8)
	if backing.IsNegative() {
		return decimal.Zero, nil
	}
	return backing, nil
}

// AccrueSubsiteOwnerOfflineRebate atomically accrues a platform-funded baseline
// invite rebate for a subsite owner's offline customer funding (balance redeem
// codes and direct balance/commission-funded sub-user transfers) under owner
// advisory + user_affiliates row locks, enforcing:
//   - Lock #1c: owner has no upstream inviter (no 3%+3% double-rebate)
//   - Idempotency: unique (source_type, source_ref_id)
//   - Lock #2 (strict origin segregation):
//   - balance: owner cumulative external cash net cap minus balance-funded rebated principal
//   - commission (sub_user_transfer only): wallet debt_balance == 0 under L4 lock +
//     LEAST(net_non_rebate_earned_commission, cumulative_platform_cost_on_non_selfop_groups)
//     minus transfer_to_balance/neg_admin_adjust, non-rejected withdrawals, and
//     commission-funded rebated principal
//   - Step 3b: target live retained owner_net_funded headroom
//   - Per-invitee lifetime rebate cap (with proportional principal scaling)
func (r *affiliateRepository) AccrueSubsiteOwnerOfflineRebate(
	ctx context.Context,
	input service.AffiliateSubsiteOwnerOfflineRebateRepoInput,
) (service.SubsiteOwnerOfflineRebateResult, error) {
	principalDec := input.Principal.Truncate(8)
	if input.SubsiteID <= 0 || input.OwnerUserID <= 0 || input.TargetUserID <= 0 || input.OwnerUserID == input.TargetUserID {
		return service.SubsiteOwnerOfflineRebateResult{}, nil
	}
	if !principalDec.IsPositive() || input.RatePercent <= 0 || math.IsNaN(input.RatePercent) || math.IsInf(input.RatePercent, 0) {
		return service.SubsiteOwnerOfflineRebateResult{}, nil
	}
	rateDec := decimal.NewFromFloat(input.RatePercent).Truncate(4)
	if !rateDec.IsPositive() || rateDec.GreaterThan(decimal.NewFromInt(100)) {
		return service.SubsiteOwnerOfflineRebateResult{}, nil
	}
	fundingSource := strings.TrimSpace(strings.ToLower(input.FundingSource))
	if fundingSource == "" {
		fundingSource = "balance"
	}
	sourceType := strings.TrimSpace(strings.ToLower(input.SourceType))
	sourceRefID := strings.TrimSpace(input.SourceRefID)
	if (sourceType != service.SubsiteOwnerRebateSourceRedeemCode && sourceType != service.SubsiteOwnerRebateSourceSubUserTransfer) || sourceRefID == "" {
		return service.SubsiteOwnerOfflineRebateResult{}, nil
	}
	if fundingSource != "balance" && (fundingSource != "commission" || sourceType != service.SubsiteOwnerRebateSourceSubUserTransfer) {
		return service.SubsiteOwnerOfflineRebateResult{}, nil
	}
	if strings.HasPrefix(strings.ToLower(sourceRefID), subsiteOwnerOfflineRebateCommissionRefPrefix) {
		return service.SubsiteOwnerOfflineRebateResult{}, nil
	}
	storedSourceRefID := sourceRefID
	if fundingSource == "commission" {
		storedSourceRefID = subsiteOwnerOfflineRebateCommissionRefPrefix + sourceRefID
	}
	if len(storedSourceRefID) > 128 {
		return service.SubsiteOwnerOfflineRebateResult{}, nil
	}

	var result service.SubsiteOwnerOfflineRebateResult
	err := r.withTx(ctx, func(txCtx context.Context, txClient *dbent.Client) error {
		// Step 0: Acquire per-owner advisory lock FIRST so concurrent clawbacks
		// and first-time-owner accruals strictly serialize even before a
		// user_affiliates row exists.
		if _, err := txClient.ExecContext(txCtx, subsiteOwnerOfflineRebateAdvisoryLockSQL, input.OwnerUserID); err != nil {
			return fmt.Errorf("lock subsite owner offline rebate scope: %w", err)
		}

		// Step 0b (L1): Lock owner's active subsite FOR SHARE BEFORE L2 user_affiliates.
		ownerSubsiteID, _, hasActiveSubsite, err := resolveOwnerActiveSubsiteTx(txCtx, txClient, input.OwnerUserID)
		if err != nil {
			return err
		}
		if !hasActiveSubsite || ownerSubsiteID != input.SubsiteID {
			return nil
		}

		// Step 1 (L2): Lock owner's user_affiliates row (canonical lock order)
		// and re-verify Lock #1c (owner has no upstream inviter).
		lockRows, err := txClient.QueryContext(txCtx,
			`SELECT inviter_id FROM user_affiliates WHERE user_id = $1 FOR UPDATE`,
			input.OwnerUserID,
		)
		if err != nil {
			return fmt.Errorf("lock subsite owner affiliate row: %w", err)
		}
		var ownerInviterID sql.NullInt64
		hasOwner := lockRows.Next()
		if hasOwner {
			if scanErr := lockRows.Scan(&ownerInviterID); scanErr != nil {
				_ = lockRows.Close()
				return fmt.Errorf("scan subsite owner inviter_id: %w", scanErr)
			}
		}
		if rErr := lockRows.Err(); rErr != nil {
			_ = lockRows.Close()
			return fmt.Errorf("lock subsite owner affiliate row: %w", rErr)
		}
		if closeErr := lockRows.Close(); closeErr != nil {
			return fmt.Errorf("close subsite owner affiliate lock: %w", closeErr)
		}
		if !hasOwner || (ownerInviterID.Valid && ownerInviterID.Int64 > 0) {
			return nil
		}

		// Step 1b (Defense-in-depth): Re-verify live subsite state (active + hybrid + owner),
		// target membership (subsite_id + non-deleted), and direct inviter binding inside the tx.
		eligRows, eligErr := txClient.QueryContext(txCtx, `
SELECT 1
FROM subsites s
JOIN users u ON u.id = $3 AND u.subsite_id = s.id AND u.deleted_at IS NULL
JOIN user_affiliates ua ON ua.user_id = u.id AND ua.inviter_id = s.owner_user_id
WHERE s.id = $1
  AND s.owner_user_id = $2
  AND s.status = 'active'
  AND s.rebate_mode = 'hybrid'
LIMIT 1`, input.SubsiteID, input.OwnerUserID, input.TargetUserID)
		if eligErr != nil {
			return fmt.Errorf("verify live subsite offline rebate eligibility: %w", eligErr)
		}
		liveEligible := eligRows.Next()
		if rErr := eligRows.Err(); rErr != nil {
			_ = eligRows.Close()
			return fmt.Errorf("verify live subsite offline rebate eligibility: %w", rErr)
		}
		if closeErr := eligRows.Close(); closeErr != nil {
			return fmt.Errorf("close live subsite offline rebate eligibility rows: %w", closeErr)
		}
		if !liveEligible {
			return nil
		}

		// Step 2: Idempotency check under owner lock.
		dupRows, dupErr := txClient.QueryContext(txCtx,
			`SELECT 1 FROM subsite_owner_funding_rebates WHERE source_type = $1 AND source_ref_id = $2 LIMIT 1`,
			sourceType, storedSourceRefID,
		)
		if dupErr != nil {
			return fmt.Errorf("check offline rebate idempotency: %w", dupErr)
		}
		alreadyRecorded := dupRows.Next()
		if rErr := dupRows.Err(); rErr != nil {
			_ = dupRows.Close()
			return fmt.Errorf("check offline rebate idempotency: %w", rErr)
		}
		if closeErr := dupRows.Close(); closeErr != nil {
			return fmt.Errorf("close offline rebate idempotency rows: %w", closeErr)
		}
		if alreadyRecorded {
			return nil
		}

		// Step 3 (Lock #2 — Strict Origin Segregation):
		var (
			headroom            decimal.Decimal
			walletAlreadyLocked bool
		)
		if fundingSource == "commission" {
			// Acquire L4 subsite_wallets FOR UPDATE (canonical DAG: L0 -> L1 -> L2 -> L4)
			// to serialize against concurrent withdrawals, transfer_to_balance, and commission
			// reversals while atomically verifying wallet.debt_balance == 0.
			wRows, wErr := txClient.QueryContext(txCtx,
				`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`,
				input.SubsiteID,
			)
			if wErr != nil {
				return fmt.Errorf("lock subsite wallet for commission offline rebate: %w", wErr)
			}
			var debtRaw string
			hasWallet := wRows.Next()
			if hasWallet {
				if scanErr := wRows.Scan(&debtRaw); scanErr != nil {
					_ = wRows.Close()
					return fmt.Errorf("scan subsite wallet debt balance: %w", scanErr)
				}
			}
			if rErr := wRows.Err(); rErr != nil {
				_ = wRows.Close()
				return fmt.Errorf("lock subsite wallet for commission offline rebate: %w", rErr)
			}
			if closeErr := wRows.Close(); closeErr != nil {
				return fmt.Errorf("close subsite wallet debt rows: %w", closeErr)
			}
			if !hasWallet || parseAffiliateDecimal(debtRaw).IsPositive() {
				return nil
			}
			walletAlreadyLocked = true

			headroom, err = querySubsiteOwnerCommissionHeadroomTx(txCtx, txClient, input.SubsiteID, input.OwnerUserID, sourceRefID)
			if err != nil {
				return err
			}
		} else {
			// Balance-funded Lock #2: Owner's cumulative external cash net inflow:
			//  (a) Completed / partially-refunded balance payment_orders (covers fiat +
			//      confirmed dedicated/shared crypto deposits; excludes subscription
			//      orders, pending/refunded orders, and any non-credited/provisional/revoked crypto deposits).
			//  (b) Main-site used balance redeem_codes (positive) + net admin_balance
			//      adjustments (+add / -subtract / -set-down), strictly excluding subsite codes,
			//      payment/crypto/invoice/subsite/billing-refund shadow rows so external cash
			//      is never double-counted.
			//  Strictly excludes subsite commission transfer_to_balance, affiliate quota
			//  transfers, offline clawback refunds, and commission-funded rebate rows.
			ownerExtCash, extErr := querySubsiteOwnerExternalCashNetTx(txCtx, txClient, input.OwnerUserID)
			if extErr != nil {
				return extErr
			}

			alreadyRebatedPrincipal, rebErr := querySingleAffiliateDecimalText(txCtx, txClient, `
SELECT COALESCE(SUM(GREATEST(principal_amount - reversed_principal, 0)), 0)::text
FROM subsite_owner_funding_rebates
WHERE owner_user_id = $1
  AND source_ref_id NOT LIKE 'comm:%'`, input.OwnerUserID)
			if rebErr != nil {
				return fmt.Errorf("query owner already-rebated offline principal: %w", rebErr)
			}

			headroom = ownerExtCash.Sub(alreadyRebatedPrincipal).Truncate(8)
		}
		if !headroom.IsPositive() {
			return nil
		}

		effectivePrincipal := principalDec
		if headroom.LessThan(effectivePrincipal) {
			effectivePrincipal = headroom
		}

		// Step 3b (Anti-race target-level retention cap under owner advisory lock):
		// Even if a concurrent balance-clawback / disable-and-reclaim committed between
		// Tx 1 (transfer/redeem) and Tx 2 (this rebate accrual), clamp against the
		// target's live unrebated owner_net_funded so clawed-back principal can NEVER
		// earn a zero-retention rebate.
		targetOwnerNetFunded, err := computeOwnerNetFundedQuery(txCtx, txClient, input.SubsiteID, input.TargetUserID)
		if err != nil {
			return fmt.Errorf("query target live owner_net_funded: %w", err)
		}
		targetAlreadyRebated, err := querySingleAffiliateDecimalText(txCtx, txClient, `
SELECT COALESCE(SUM(GREATEST(principal_amount - reversed_principal, 0)), 0)::text
FROM subsite_owner_funding_rebates
WHERE subsite_id = $1
  AND owner_user_id = $2
  AND target_user_id = $3`, input.SubsiteID, input.OwnerUserID, input.TargetUserID)
		if err != nil {
			return fmt.Errorf("query target already-rebated offline principal: %w", err)
		}
		targetHeadroom := targetOwnerNetFunded.Sub(targetAlreadyRebated).Truncate(8)
		if !targetHeadroom.IsPositive() {
			return nil
		}
		if targetHeadroom.LessThan(effectivePrincipal) {
			effectivePrincipal = targetHeadroom
		}

		hundred := decimal.NewFromInt(100)
		rebateDec := effectivePrincipal.Mul(rateDec).Div(hundred).Truncate(8)
		if !rebateDec.IsPositive() {
			return nil
		}

		// Step 4: Enforce per-invitee lifetime rebate cap atomically under lock.
		if input.PerInviteeCap > 0 && !math.IsNaN(input.PerInviteeCap) && !math.IsInf(input.PerInviteeCap, 0) {
			existingDec, capErr := querySingleAffiliateDecimalText(txCtx, txClient,
				`SELECT COALESCE(SUM(amount), 0)::text FROM user_affiliate_ledger WHERE user_id = $1 AND source_user_id = $2 AND action = 'accrue'`,
				input.OwnerUserID, input.TargetUserID,
			)
			if capErr != nil {
				return fmt.Errorf("query accrued rebate under lock: %w", capErr)
			}
			remainingCap := decimal.NewFromFloat(input.PerInviteeCap).Sub(existingDec).Truncate(8)
			if !remainingCap.IsPositive() {
				return nil
			}
			if rebateDec.GreaterThan(remainingCap) {
				rebateDec = remainingCap
				cappedPrincipal := remainingCap.Mul(hundred).Div(rateDec).Truncate(8)
				if cappedPrincipal.LessThan(effectivePrincipal) {
					effectivePrincipal = cappedPrincipal
				}
			}
		}
		if !effectivePrincipal.IsPositive() || !rebateDec.IsPositive() {
			return nil
		}

		// Step 5: Subsite owner offline rebates settle directly into subsite_wallets;
		// user_affiliates only records aff_history_quota for consistent attribution stats.
		res, err := txClient.ExecContext(txCtx,
			"UPDATE user_affiliates SET aff_history_quota = aff_history_quota + $1, updated_at = NOW() WHERE user_id = $2",
			rebateDec.StringFixed(8), input.OwnerUserID,
		)
		if err != nil {
			return fmt.Errorf("credit owner affiliate history quota: %w", err)
		}
		if affected, _ := res.RowsAffected(); affected == 0 {
			return nil
		}

		// Step 6: Record accrual in user_affiliate_ledger (source_order_id = NULL, wallet_target = 'subsite').
		var (
			affLedgerID int64
			frozenUntil sql.NullTime
			lRows       *sql.Rows
			lErr        error
		)
		if input.FreezeHours > 0 {
			lRows, lErr = txClient.QueryContext(txCtx, `
INSERT INTO user_affiliate_ledger (
    user_id, action, amount, source_user_id, source_order_id, frozen_until,
    platform_amount, subsite_owner_excess_amount, subsite_id, owner_commission_deducted, owner_balance_deducted,
    wallet_target, wallet_subsite_id, created_at, updated_at
) VALUES ($1, 'accrue', $2, $3, NULL, NOW() + make_interval(hours => $4), $2, '0.00000000', $5, '0.00000000', '0.00000000', 'subsite', $5, NOW(), NOW())
RETURNING id, frozen_until`,
				input.OwnerUserID, rebateDec.StringFixed(8), input.TargetUserID, input.FreezeHours, input.SubsiteID,
			)
		} else {
			lRows, lErr = txClient.QueryContext(txCtx, `
INSERT INTO user_affiliate_ledger (
    user_id, action, amount, source_user_id, source_order_id,
    platform_amount, subsite_owner_excess_amount, subsite_id, owner_commission_deducted, owner_balance_deducted,
    wallet_target, wallet_subsite_id, created_at, updated_at
) VALUES ($1, 'accrue', $2, $3, NULL, $2, '0.00000000', $4, '0.00000000', '0.00000000', 'subsite', $4, NOW(), NOW())
RETURNING id, frozen_until`,
				input.OwnerUserID, rebateDec.StringFixed(8), input.TargetUserID, input.SubsiteID,
			)
		}
		if lErr != nil {
			return fmt.Errorf("insert owner offline affiliate accrue ledger: %w", lErr)
		}
		if lRows.Next() {
			if scanErr := lRows.Scan(&affLedgerID, &frozenUntil); scanErr != nil {
				_ = lRows.Close()
				return fmt.Errorf("scan owner offline affiliate accrue ledger: %w", scanErr)
			}
		}
		if rErr := lRows.Err(); rErr != nil {
			_ = lRows.Close()
			return fmt.Errorf("insert owner offline affiliate accrue ledger: %w", rErr)
		}
		if closeErr := lRows.Close(); closeErr != nil {
			return fmt.Errorf("close owner offline affiliate accrue ledger rows: %w", closeErr)
		}

		// Step 7: Record ledger row in subsite_owner_funding_rebates (unique per source).
		var frozenArg any
		if frozenUntil.Valid {
			frozenArg = frozenUntil.Time
		}
		var ledgerIDArg any
		if affLedgerID > 0 {
			ledgerIDArg = affLedgerID
		}
		insRows, insErr := txClient.QueryContext(txCtx, `
INSERT INTO subsite_owner_funding_rebates (
    subsite_id, owner_user_id, target_user_id,
    source_type, source_ref_id,
    principal_amount, rebate_rate_percent, rebate_amount,
    reversed_principal, reversed_rebate,
    affiliate_ledger_id, frozen_until,
    created_at, updated_at
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, '0.00000000', '0.00000000', $9, $10, NOW(), NOW())
ON CONFLICT (source_type, source_ref_id) DO NOTHING
RETURNING id`,
			input.SubsiteID, input.OwnerUserID, input.TargetUserID,
			sourceType, storedSourceRefID,
			effectivePrincipal.StringFixed(8), rateDec.StringFixed(4), rebateDec.StringFixed(8),
			ledgerIDArg, frozenArg,
		)
		if insErr != nil {
			return fmt.Errorf("insert subsite_owner_funding_rebates: %w", insErr)
		}
		inserted := insRows.Next()
		if rErr := insRows.Err(); rErr != nil {
			_ = insRows.Close()
			return fmt.Errorf("insert subsite_owner_funding_rebates: %w", rErr)
		}
		if closeErr := insRows.Close(); closeErr != nil {
			return fmt.Errorf("close subsite_owner_funding_rebates rows: %w", closeErr)
		}
		if !inserted {
			return errSubsiteOwnerOfflineRebateDuplicate
		}

		// Step 8 (L4): Credit unified subsite_wallets + isolated funding_scope='affiliate' ledger.
		note := fmt.Sprintf("subsite offline funding invite rebate (%s) for user #%d", sourceType, input.TargetUserID)
		if _, err := creditAffiliateRebateToWalletTx(txCtx, txClient, affiliateSubsiteCreditInput{
			SubsiteID:           input.SubsiteID,
			InviterID:           input.OwnerUserID,
			InviteeUserID:       input.TargetUserID,
			AffiliateLedgerID:   affLedgerID,
			SourceType:          service.SubsiteLedgerSourceSubsiteInviteRebate,
			Amount:              rebateDec,
			FreezeHours:         input.FreezeHours,
			FrozenUntil:         frozenUntil,
			Note:                note,
			WalletAlreadyLocked: walletAlreadyLocked,
		}); err != nil {
			return err
		}

		result.Applied = true
		result.RebatedPrincipal, _ = effectivePrincipal.Float64()
		result.RebateAmount, _ = rebateDec.Float64()
		result.RatePercent, _ = rateDec.Float64()
		result.Frozen = input.FreezeHours > 0
		result.AffiliateLedgerID = affLedgerID
		return nil
	})
	if err != nil {
		if errors.Is(err, errSubsiteOwnerOfflineRebateDuplicate) {
			return service.SubsiteOwnerOfflineRebateResult{}, nil
		}
		return service.SubsiteOwnerOfflineRebateResult{}, err
	}
	return result, nil
}

type activeSubsiteOwnerFundingRebateRow struct {
	id                int64
	principalAmount   decimal.Decimal
	rebateAmount      decimal.Decimal
	reversedPrincipal decimal.Decimal
	reversedRebate    decimal.Decimal
	affiliateLedgerID int64
	isStillFrozen     bool
	walletTarget      string
	walletSubsiteID   sql.NullInt64
}

// reverseSubsiteOwnerOfflineRebatesTx atomically reverses proportional Option A
// offline funding rebates inside an existing clawback transaction when
// returnedAmount (= debt_offset + owner_refunded, NEVER Tier-2 forfeited amount) > 0.
//
// Caller MUST already hold locks in canonical order:
//
//	advisory_lock(owner) -> user_affiliates(ownerUserID) -> frozen affiliate scl(subsiteID) -> subsite_wallets(subsiteID) -> users(owner, target).
//
// Reversals for wallet_target='subsite' rows deduct via the 3-tier subsite wallet
// waterfall (own frozen scl -> available_commission -> debt_balance). Legacy
// wallet_target='affiliate' rows deduct from user_affiliates first, then overflow
// to subsite_wallets(ownerActiveSubsiteID) when the owner has an active/suspended
// subsite (or users.balance if the subsite is closed).
func reverseSubsiteOwnerOfflineRebatesTx(
	ctx context.Context,
	tx affiliateQueryExecer,
	subsiteID, ownerUserID, targetUserID int64,
	returnedAmount decimal.Decimal,
	ownerAvailQuota, ownerFrozenQuota, ownerHistoryQuota float64,
	ownerActiveSubsiteID int64,
) (rebateReversed decimal.Decimal, balanceDeducted decimal.Decimal, subsiteDebtAdded decimal.Decimal, debtSubsiteID int64, err error) {
	returned := returnedAmount.Truncate(8)
	if subsiteID <= 0 || ownerUserID <= 0 || targetUserID <= 0 || !returned.IsPositive() {
		return decimal.Zero, decimal.Zero, decimal.Zero, 0, nil
	}

	// Lock active unreversed offline rebate rows in deterministic LIFO order (id DESC)
	// so most recent accruals (and any higher-rate accruals) unwind first.
	// FOR UPDATE OF sofr avoids PostgreSQL outer-join locking error on the LEFT JOIN.
	rows, err := tx.QueryContext(ctx, `
SELECT sofr.id,
       sofr.principal_amount::text,
       sofr.rebate_amount::text,
       sofr.reversed_principal::text,
       sofr.reversed_rebate::text,
       COALESCE(sofr.affiliate_ledger_id, 0),
       COALESCE(ual.frozen_until IS NOT NULL AND ual.frozen_until > NOW(), FALSE),
       COALESCE(ual.wallet_target, 'affiliate'),
       ual.wallet_subsite_id
FROM subsite_owner_funding_rebates sofr
LEFT JOIN user_affiliate_ledger ual ON ual.id = sofr.affiliate_ledger_id
WHERE sofr.subsite_id = $1
  AND sofr.owner_user_id = $2
  AND sofr.target_user_id = $3
  AND sofr.reversed_principal < sofr.principal_amount
ORDER BY sofr.id DESC
FOR UPDATE OF sofr`, subsiteID, ownerUserID, targetUserID)
	if err != nil {
		return decimal.Zero, decimal.Zero, decimal.Zero, 0, fmt.Errorf("lock active subsite owner funding rebates: %w", err)
	}
	var active []activeSubsiteOwnerFundingRebateRow
	for rows.Next() {
		var (
			r                                      activeSubsiteOwnerFundingRebateRow
			prinStr, rebStr, revPrinStr, revRebStr string
		)
		if scanErr := rows.Scan(
			&r.id, &prinStr, &rebStr, &revPrinStr, &revRebStr,
			&r.affiliateLedgerID, &r.isStillFrozen, &r.walletTarget, &r.walletSubsiteID,
		); scanErr != nil {
			_ = rows.Close()
			return decimal.Zero, decimal.Zero, decimal.Zero, 0, fmt.Errorf("scan subsite owner funding rebate: %w", scanErr)
		}
		r.principalAmount = parseAffiliateDecimal(prinStr)
		r.rebateAmount = parseAffiliateDecimal(rebStr)
		r.reversedPrincipal = parseAffiliateDecimal(revPrinStr)
		r.reversedRebate = parseAffiliateDecimal(revRebStr)
		active = append(active, r)
	}
	if rErr := rows.Err(); rErr != nil {
		_ = rows.Close()
		return decimal.Zero, decimal.Zero, decimal.Zero, 0, fmt.Errorf("iterate subsite owner funding rebates: %w", rErr)
	}
	if closeErr := rows.Close(); closeErr != nil {
		return decimal.Zero, decimal.Zero, decimal.Zero, 0, fmt.Errorf("close subsite owner funding rebate rows: %w", closeErr)
	}
	if len(active) == 0 {
		return decimal.Zero, decimal.Zero, decimal.Zero, 0, nil
	}

	// Settle already-matured affiliate-wallet frozen accruals before reversing so
	// every remaining affiliate frozen row is strictly unmatured.
	if thawed, tErr := thawFrozenQuotaTxLocked(ctx, tx, ownerUserID, ownerFrozenQuota); tErr != nil {
		return decimal.Zero, decimal.Zero, decimal.Zero, 0, fmt.Errorf("thaw matured quota before offline rebate reversal: %w", tErr)
	} else if thawed > 0 {
		ownerAvailQuota = roundAffiliateQuota(ownerAvailQuota + thawed)
		ownerFrozenQuota = roundAffiliateQuota(math.Max(ownerFrozenQuota-thawed, 0))
	}

	remainingPrincipal := returned
	totalRebateToClawback := decimal.Zero
	affRebateToClawback := decimal.Zero
	affOwnFrozenToClawback := decimal.Zero
	subsiteRebateToClawback := decimal.Zero
	var subsiteTargetID int64
	var subsiteAccrueLedgerIDs []int64
	subsiteAccrueCaps := make(map[int64]decimal.Decimal)

	for _, row := range active {
		if !remainingPrincipal.IsPositive() {
			break
		}
		rowRemPrincipal := row.principalAmount.Sub(row.reversedPrincipal).Truncate(8)
		rowRemRebate := row.rebateAmount.Sub(row.reversedRebate).Truncate(8)
		if !rowRemPrincipal.IsPositive() || !rowRemRebate.IsPositive() {
			continue
		}

		takePrincipal := decimal.Min(remainingPrincipal, rowRemPrincipal).Truncate(8)
		var takeRebate decimal.Decimal
		if takePrincipal.GreaterThanOrEqual(rowRemPrincipal) {
			// Full reversal of remaining principal clears 100% of remaining rebate with zero dust.
			takeRebate = rowRemRebate
		} else {
			newCumPrincipal := row.reversedPrincipal.Add(takePrincipal).Truncate(8)
			targetCumRebate := row.rebateAmount.Mul(newCumPrincipal).Div(row.principalAmount).Truncate(8)
			if targetCumRebate.GreaterThan(row.rebateAmount) {
				targetCumRebate = row.rebateAmount
			}
			takeRebate = targetCumRebate.Sub(row.reversedRebate).Truncate(8)
			if takeRebate.IsNegative() {
				takeRebate = decimal.Zero
			}
			if takeRebate.GreaterThan(rowRemRebate) {
				takeRebate = rowRemRebate
			}
		}

		newReversedPrincipal := row.reversedPrincipal.Add(takePrincipal).Truncate(8)
		newReversedRebate := row.reversedRebate.Add(takeRebate).Truncate(8)
		if _, err := tx.ExecContext(ctx, `
UPDATE subsite_owner_funding_rebates
SET reversed_principal = $1,
    reversed_rebate = $2,
    updated_at = NOW()
WHERE id = $3`,
			newReversedPrincipal.StringFixed(8),
			newReversedRebate.StringFixed(8),
			row.id,
		); err != nil {
			return decimal.Zero, decimal.Zero, decimal.Zero, 0, fmt.Errorf("update subsite owner funding rebate reversal: %w", err)
		}

		// Once a row's entire rebate has been reversed, clear frozen_until immediately
		// so the ledger accrual row can never resurrect on future thaw.
		if row.affiliateLedgerID > 0 && newReversedRebate.GreaterThanOrEqual(row.rebateAmount) {
			if _, err := tx.ExecContext(ctx, `
UPDATE user_affiliate_ledger
SET frozen_until = NULL, updated_at = NOW()
WHERE id = $1 AND user_id = $2 AND action = 'accrue' AND frozen_until IS NOT NULL`,
				row.affiliateLedgerID, ownerUserID,
			); err != nil {
				return decimal.Zero, decimal.Zero, decimal.Zero, 0, fmt.Errorf("clear reversed offline frozen accrual: %w", err)
			}
		}

		if row.walletTarget == service.AffiliateWalletTargetSubsite && row.walletSubsiteID.Valid && row.walletSubsiteID.Int64 > 0 {
			subsiteTargetID = row.walletSubsiteID.Int64
			subsiteRebateToClawback = subsiteRebateToClawback.Add(takeRebate).Truncate(8)
			if row.affiliateLedgerID > 0 {
				subsiteAccrueLedgerIDs = append(subsiteAccrueLedgerIDs, row.affiliateLedgerID)
				subsiteAccrueCaps[row.affiliateLedgerID] = subsiteAccrueCaps[row.affiliateLedgerID].Add(takeRebate).Truncate(8)
			}
		} else {
			affRebateToClawback = affRebateToClawback.Add(takeRebate).Truncate(8)
			if row.isStillFrozen {
				affOwnFrozenToClawback = affOwnFrozenToClawback.Add(takeRebate).Truncate(8)
			}
		}
		totalRebateToClawback = totalRebateToClawback.Add(takeRebate).Truncate(8)
		remainingPrincipal = remainingPrincipal.Sub(takePrincipal).Truncate(8)
	}

	if !totalRebateToClawback.IsPositive() {
		return decimal.Zero, decimal.Zero, decimal.Zero, 0, nil
	}

	ownerFrozenDec := decimal.NewFromFloat(ownerFrozenQuota).Truncate(8)
	if ownerFrozenDec.IsNegative() {
		ownerFrozenDec = decimal.Zero
	}
	ownerAvailDec := decimal.NewFromFloat(ownerAvailQuota).Truncate(8)
	if ownerAvailDec.IsNegative() {
		ownerAvailDec = decimal.Zero
	}
	ownerHistoryDec := decimal.NewFromFloat(ownerHistoryQuota).Truncate(8)
	if ownerHistoryDec.IsNegative() {
		ownerHistoryDec = decimal.Zero
	}

	// Deduct affiliate-targeted legacy rows from user_affiliates first.
	affRem := affRebateToClawback
	ownFrozenTake := decimal.Min(affRem, decimal.Min(affOwnFrozenToClawback, ownerFrozenDec)).Truncate(8)
	affRem = affRem.Sub(ownFrozenTake).Truncate(8)

	availTake := decimal.Min(affRem, ownerAvailDec).Truncate(8)
	affRem = affRem.Sub(availTake).Truncate(8)

	remainingFrozen := ownerFrozenDec.Sub(ownFrozenTake).Truncate(8)
	if remainingFrozen.IsNegative() {
		remainingFrozen = decimal.Zero
	}
	otherFrozenTake := decimal.Min(affRem, remainingFrozen).Truncate(8)
	frozenTake := ownFrozenTake.Add(otherFrozenTake).Truncate(8)
	affRem = affRem.Sub(otherFrozenTake).Truncate(8)

	// If legacy affiliate-wallet rows overflowed (e.g. already merged into subsite_wallets)
	// and the owner currently has an active/suspended subsite, route overflow to subsite_wallets
	// instead of debiting users.balance.
	subsiteOverflow := decimal.Zero
	if affRem.IsPositive() && ownerActiveSubsiteID > 0 {
		subsiteOverflow = affRem
		if subsiteTargetID <= 0 {
			subsiteTargetID = ownerActiveSubsiteID
		}
		affRem = decimal.Zero
	}
	totalSubsiteReversal := subsiteRebateToClawback.Add(subsiteOverflow).Truncate(8)

	balanceTake := decimal.Zero
	var balanceAfter sql.NullFloat64
	if affRem.IsPositive() {
		uRows, uErr := tx.QueryContext(ctx, `
UPDATE users
SET balance = balance - $1, updated_at = NOW()
WHERE id = $2 AND deleted_at IS NULL
RETURNING balance::double precision`,
			affRem.StringFixed(8), ownerUserID,
		)
		if uErr != nil {
			return decimal.Zero, decimal.Zero, decimal.Zero, 0, fmt.Errorf("deduct owner balance for offline rebate reversal: %w", uErr)
		}
		if uRows.Next() {
			var nextBal float64
			if scanErr := uRows.Scan(&nextBal); scanErr != nil {
				_ = uRows.Close()
				return decimal.Zero, decimal.Zero, decimal.Zero, 0, fmt.Errorf("scan owner balance after offline rebate reversal: %w", scanErr)
			}
			balanceAfter = sql.NullFloat64{Float64: nextBal, Valid: true}
			balanceTake = affRem
		} else {
			rErr := uRows.Err()
			_ = uRows.Close()
			if rErr != nil {
				return decimal.Zero, decimal.Zero, decimal.Zero, 0, fmt.Errorf("deduct owner balance for offline rebate reversal: %w", rErr)
			}
			return decimal.Zero, decimal.Zero, decimal.Zero, 0, fmt.Errorf("deduct owner balance for offline rebate reversal: owner %d not found", ownerUserID)
		}
		if rErr := uRows.Err(); rErr != nil {
			_ = uRows.Close()
			return decimal.Zero, decimal.Zero, decimal.Zero, 0, fmt.Errorf("deduct owner balance for offline rebate reversal: %w", rErr)
		}
		if closeErr := uRows.Close(); closeErr != nil {
			return decimal.Zero, decimal.Zero, decimal.Zero, 0, fmt.Errorf("close owner balance rows after offline rebate reversal: %w", closeErr)
		}
	} else {
		balRows, bErr := tx.QueryContext(ctx,
			`SELECT balance::double precision FROM users WHERE id = $1 LIMIT 1`,
			ownerUserID,
		)
		if bErr != nil {
			return decimal.Zero, decimal.Zero, decimal.Zero, 0, fmt.Errorf("query owner balance snapshot for offline rebate reversal: %w", bErr)
		}
		if balRows.Next() {
			var curBal float64
			if scanErr := balRows.Scan(&curBal); scanErr != nil {
				_ = balRows.Close()
				return decimal.Zero, decimal.Zero, decimal.Zero, 0, fmt.Errorf("scan owner balance snapshot for offline rebate reversal: %w", scanErr)
			}
			balanceAfter = sql.NullFloat64{Float64: curBal, Valid: true}
		}
		if rErr := balRows.Err(); rErr != nil {
			_ = balRows.Close()
			return decimal.Zero, decimal.Zero, decimal.Zero, 0, fmt.Errorf("query owner balance snapshot for offline rebate reversal: %w", rErr)
		}
		if closeErr := balRows.Close(); closeErr != nil {
			return decimal.Zero, decimal.Zero, decimal.Zero, 0, fmt.Errorf("close owner balance snapshot rows: %w", closeErr)
		}
	}

	affWalletTotalReversed := frozenTake.Add(availTake).Add(balanceTake).Truncate(8)
	totalReversed := affWalletTotalReversed.Add(totalSubsiteReversal).Truncate(8)
	if !totalReversed.IsPositive() {
		return decimal.Zero, decimal.Zero, decimal.Zero, 0, nil
	}

	nextAvail := ownerAvailDec.Sub(availTake).Truncate(8)
	if nextAvail.IsNegative() {
		nextAvail = decimal.Zero
	}
	nextFrozen := ownerFrozenDec.Sub(frozenTake).Truncate(8)
	if nextFrozen.IsNegative() {
		nextFrozen = decimal.Zero
	}
	nextHistory := ownerHistoryDec.Sub(totalReversed).Truncate(8)
	if nextHistory.IsNegative() {
		nextHistory = decimal.Zero
	}

	if _, err := tx.ExecContext(ctx, `
UPDATE user_affiliates
SET aff_quota = $2,
    aff_frozen_quota = $3,
    aff_history_quota = GREATEST(aff_history_quota - $4, 0),
    updated_at = NOW()
WHERE user_id = $1`,
		ownerUserID,
		nextAvail.StringFixed(8),
		nextFrozen.StringFixed(8),
		totalReversed.StringFixed(8),
	); err != nil {
		return decimal.Zero, decimal.Zero, decimal.Zero, 0, fmt.Errorf("deduct owner affiliate quota on offline rebate reversal: %w", err)
	}

	var balanceAfterArg any
	if balanceAfter.Valid {
		balanceAfterArg = balanceAfter.Float64
	}
	if affWalletTotalReversed.IsPositive() {
		if _, err := tx.ExecContext(ctx, `
INSERT INTO user_affiliate_ledger (
    user_id,
    action,
    amount,
    source_user_id,
    source_order_id,
    balance_after,
    aff_quota_after,
    aff_frozen_quota_after,
    aff_history_quota_after,
    subsite_id,
    owner_commission_deducted,
    owner_balance_deducted,
    created_at,
    updated_at
)
VALUES ($1, 'refund_reversal', $2, $3, NULL, $4, $5, $6, $7, $8, '0.00000000', '0.00000000', NOW(), NOW())`,
			ownerUserID,
			affWalletTotalReversed.Neg().StringFixed(8),
			targetUserID,
			balanceAfterArg,
			nextAvail.StringFixed(8),
			nextFrozen.StringFixed(8),
			nextHistory.StringFixed(8),
			subsiteID,
		); err != nil {
			return decimal.Zero, decimal.Zero, decimal.Zero, 0, fmt.Errorf("insert owner offline affiliate reversal ledger: %w", err)
		}
	}

	if totalSubsiteReversal.IsPositive() && subsiteTargetID > 0 {
		var subRevLedgerID int64
		subRevRows, subRevErr := tx.QueryContext(ctx, `
INSERT INTO user_affiliate_ledger (
    user_id,
    action,
    amount,
    source_user_id,
    source_order_id,
    balance_after,
    aff_quota_after,
    aff_frozen_quota_after,
    aff_history_quota_after,
    subsite_id,
    owner_commission_deducted,
    owner_balance_deducted,
    wallet_target,
    wallet_subsite_id,
    created_at,
    updated_at
)
VALUES ($1, 'refund_reversal', $2, $3, NULL, $4, $5, $6, $7, $8, '0.00000000', '0.00000000', 'subsite', $9, NOW(), NOW())
RETURNING id`,
			ownerUserID,
			totalSubsiteReversal.Neg().StringFixed(8),
			targetUserID,
			balanceAfterArg,
			nextAvail.StringFixed(8),
			nextFrozen.StringFixed(8),
			nextHistory.StringFixed(8),
			subsiteID,
			subsiteTargetID,
		)
		if subRevErr != nil {
			return decimal.Zero, decimal.Zero, decimal.Zero, 0, fmt.Errorf("insert owner offline affiliate reversal ledger (subsite wallet): %w", subRevErr)
		}
		if subRevRows.Next() {
			if scanErr := subRevRows.Scan(&subRevLedgerID); scanErr != nil {
				_ = subRevRows.Close()
				return decimal.Zero, decimal.Zero, decimal.Zero, 0, fmt.Errorf("scan owner offline affiliate reversal ledger id: %w", scanErr)
			}
		}
		if rErr := subRevRows.Err(); rErr != nil {
			_ = subRevRows.Close()
			return decimal.Zero, decimal.Zero, decimal.Zero, 0, fmt.Errorf("insert owner offline affiliate reversal ledger (subsite wallet): %w", rErr)
		}
		if closeErr := subRevRows.Close(); closeErr != nil {
			return decimal.Zero, decimal.Zero, decimal.Zero, 0, fmt.Errorf("close owner offline affiliate reversal ledger rows: %w", closeErr)
		}

		subRevRes, revErr := reverseAffiliateRebateFromSubsiteWalletTx(ctx, tx, affiliateSubsiteReversalInput{
			SubsiteID:            subsiteTargetID,
			InviteeUserID:        targetUserID,
			Amount:               totalSubsiteReversal,
			AccrueLedgerIDs:      subsiteAccrueLedgerIDs,
			AccrueCapsByLedgerID: subsiteAccrueCaps,
			ReversalSourceRefID:  fmt.Sprintf("aff:rev:%d", subRevLedgerID),
			Note:                 fmt.Sprintf("offline funding invite rebate reversal for user #%d", targetUserID),
			WalletAlreadyLocked:  subsiteTargetID == subsiteID,
		})
		if revErr != nil {
			return decimal.Zero, decimal.Zero, decimal.Zero, 0, revErr
		}
		if subRevRes.DebtAdded.IsPositive() {
			subsiteDebtAdded = subRevRes.DebtAdded
			debtSubsiteID = subsiteTargetID
		}
	}

	return totalReversed, balanceTake, subsiteDebtAdded, debtSubsiteID, nil
}

// ReverseQuotaForOrder claws back the rebate accrued for one payment order.
// ratio is the cumulative refunded share of the order (1 for a full refund).
// Multiple partial refunds deduct only the incremental delta beyond prior
// reversals, and repeating the same cumulative ratio is idempotent (returns 0).
func (r *affiliateRepository) ReverseQuotaForOrder(ctx context.Context, sourceOrderID int64, ratio float64) (float64, error) {
	detail, err := r.ReverseQuotaForOrderDetailed(ctx, sourceOrderID, ratio)
	if err != nil {
		return 0, err
	}
	return detail.TotalReversed, nil
}

// ReverseQuotaForOrderDetailed claws back the rebate accrued for one payment
// order across (1) this order's still-frozen affiliate quota, (2) the inviter's
// available affiliate quota, (3) other orders' frozen affiliate quota, and (4)
// the inviter's main users.balance (when the rebate was already transferred to
// balance; users.balance has no >= 0 constraint so debt is recorded accurately).
func (r *affiliateRepository) ReverseQuotaForOrderDetailed(ctx context.Context, sourceOrderID int64, ratio float64) (service.AffiliateRebateReversalDetail, error) {
	if sourceOrderID <= 0 || ratio <= 0 || math.IsNaN(ratio) || math.IsInf(ratio, 0) {
		return service.AffiliateRebateReversalDetail{}, nil
	}
	if ratio > 1 {
		ratio = 1
	}
	var detail service.AffiliateRebateReversalDetail
	err := r.withTx(ctx, func(txCtx context.Context, txClient *dbent.Client) error {
		var inviterID, inviteeID int64
		rows, err := txClient.QueryContext(txCtx, `
SELECT user_id, COALESCE(source_user_id, 0)
FROM user_affiliate_ledger
WHERE source_order_id = $1 AND action = 'accrue'
ORDER BY id ASC
LIMIT 1`, sourceOrderID)
		if err != nil {
			return fmt.Errorf("load affiliate accrual owner: %w", err)
		}
		hasOwner := rows.Next()
		if hasOwner {
			if err := rows.Scan(&inviterID, &inviteeID); err != nil {
				_ = rows.Close()
				return fmt.Errorf("scan affiliate accrual owner: %w", err)
			}
		}
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return fmt.Errorf("load affiliate accrual owner: %w", err)
		}
		if err := rows.Close(); err != nil {
			return fmt.Errorf("close affiliate accrual owner rows: %w", err)
		}
		if !hasOwner || inviterID <= 0 {
			return nil
		}
		detail.InviterID = inviterID

		// L1: Resolve whether inviter currently owns an active/suspended subsite
		// BEFORE acquiring Level-2 user_affiliates lock.
		ownerActiveSubsiteID, _, _, err := resolveOwnerActiveSubsiteTx(txCtx, txClient, inviterID)
		if err != nil {
			return err
		}

		// L2: Lock the inviter row to serialize with accruals, transfers, and thaws.
		// Canonical lock order: subsites(SHARE) -> user_affiliates -> ledger -> subsite_wallets -> users.
		lockRows, err := txClient.QueryContext(txCtx,
			`SELECT aff_quota::double precision, aff_frozen_quota::double precision, aff_history_quota::double precision FROM user_affiliates WHERE user_id = $1 FOR UPDATE`,
			inviterID)
		if err != nil {
			return fmt.Errorf("lock affiliate quota: %w", err)
		}
		var available, frozenQuota, historyQuota float64
		hasAffiliate := lockRows.Next()
		if hasAffiliate {
			if err := lockRows.Scan(&available, &frozenQuota, &historyQuota); err != nil {
				_ = lockRows.Close()
				return fmt.Errorf("scan affiliate quota: %w", err)
			}
		}
		if err := lockRows.Err(); err != nil {
			_ = lockRows.Close()
			return fmt.Errorf("lock affiliate quota: %w", err)
		}
		if err := lockRows.Close(); err != nil {
			return fmt.Errorf("close affiliate quota rows: %w", err)
		}
		if !hasAffiliate {
			return nil
		}

		// Settle any already-matured affiliate-wallet frozen accruals before reversing
		// so every remaining affiliate row with frozen_until IS NOT NULL is strictly still frozen.
		if thawed, err := thawFrozenQuotaTxLocked(txCtx, txClient, inviterID, frozenQuota); err != nil {
			return fmt.Errorf("thaw matured quota before reversal: %w", err)
		} else if thawed > 0 {
			available = roundAffiliateQuota(available + thawed)
			frozenQuota = roundAffiliateQuota(math.Max(frozenQuota-thawed, 0))
		}

		// L3: Lock this order's accrual ledger rows and compute total accrued + still-frozen totals + wallet routing + subsite split deductions.
		accrueRows, err := txClient.QueryContext(txCtx, `
SELECT id,
       amount::double precision,
       (frozen_until IS NOT NULL),
       subsite_id,
       COALESCE(wallet_target, 'affiliate'),
       wallet_subsite_id,
       COALESCE(owner_commission_deducted, 0)::text,
       COALESCE(owner_balance_deducted, 0)::text
FROM user_affiliate_ledger
WHERE source_order_id = $1 AND user_id = $2 AND action = 'accrue'
ORDER BY id ASC
FOR UPDATE`, sourceOrderID, inviterID)
		if err != nil {
			return fmt.Errorf("load affiliate accrual rows: %w", err)
		}
		var (
			accrued, frozenAccrued float64
			accruedSubsiteID       sql.NullInt64
			accruedWalletTarget    = service.AffiliateWalletTargetAffiliate
			accruedWalletSubsiteID int64
			accrueLedgerIDs        []int64
			accruedOwnerCommDec    decimal.Decimal
			accruedOwnerBalDec     decimal.Decimal
		)
		for accrueRows.Next() {
			var lid int64
			var amt float64
			var isFrozen bool
			var sid, wsid sql.NullInt64
			var wTarget string
			var commRaw, balRaw string
			if err := accrueRows.Scan(&lid, &amt, &isFrozen, &sid, &wTarget, &wsid, &commRaw, &balRaw); err != nil {
				_ = accrueRows.Close()
				return fmt.Errorf("scan affiliate accrual row: %w", err)
			}
			accrueLedgerIDs = append(accrueLedgerIDs, lid)
			accrued += amt
			if isFrozen {
				frozenAccrued += amt
			}
			if sid.Valid && sid.Int64 > 0 {
				accruedSubsiteID = sid
			}
			if wTarget == service.AffiliateWalletTargetSubsite && wsid.Valid && wsid.Int64 > 0 {
				accruedWalletTarget = service.AffiliateWalletTargetSubsite
				accruedWalletSubsiteID = wsid.Int64
			}
			if cDec, cErr := decimal.NewFromString(strings.TrimSpace(commRaw)); cErr == nil {
				accruedOwnerCommDec = accruedOwnerCommDec.Add(cDec)
			}
			if bDec, bErr := decimal.NewFromString(strings.TrimSpace(balRaw)); bErr == nil {
				accruedOwnerBalDec = accruedOwnerBalDec.Add(bDec)
			}
		}
		if err := accrueRows.Err(); err != nil {
			_ = accrueRows.Close()
			return fmt.Errorf("iterate affiliate accrual rows: %w", err)
		}
		if err := accrueRows.Close(); err != nil {
			return fmt.Errorf("close affiliate accrual rows: %w", err)
		}
		accrued = roundAffiliateQuota(accrued)
		frozenAccrued = roundAffiliateQuota(frozenAccrued)
		detail.Accrued = accrued
		if accrued <= 0 {
			return nil
		}

		var alreadyReversed float64
		var alreadyCommRaw, alreadyBalRaw string
		revRows, err := txClient.QueryContext(txCtx, `
SELECT COALESCE(SUM(ABS(amount)), 0)::double precision,
       COALESCE(SUM(ABS(owner_commission_deducted)), 0)::text,
       COALESCE(SUM(ABS(owner_balance_deducted)), 0)::text
FROM user_affiliate_ledger
WHERE source_order_id = $1 AND user_id = $2 AND action = 'refund_reversal'`,
			sourceOrderID, inviterID)
		if err != nil {
			return fmt.Errorf("query prior affiliate reversals: %w", err)
		}
		if revRows.Next() {
			if err := revRows.Scan(&alreadyReversed, &alreadyCommRaw, &alreadyBalRaw); err != nil {
				_ = revRows.Close()
				return fmt.Errorf("scan prior affiliate reversals: %w", err)
			}
		}
		if err := revRows.Err(); err != nil {
			_ = revRows.Close()
			return fmt.Errorf("query prior affiliate reversals: %w", err)
		}
		if err := revRows.Close(); err != nil {
			return fmt.Errorf("close prior affiliate reversal rows: %w", err)
		}
		alreadyReversed = roundAffiliateQuota(alreadyReversed)
		detail.AlreadyReversed = alreadyReversed
		alreadyCommDec, _ := decimal.NewFromString(strings.TrimSpace(alreadyCommRaw))
		alreadyBalDec, _ := decimal.NewFromString(strings.TrimSpace(alreadyBalRaw))

		targetTotal := math.Min(accrued, roundAffiliateQuota(accrued*ratio))
		delta := roundAffiliateQuota(targetTotal - alreadyReversed)
		if delta <= 0 {
			return nil
		}

		var (
			availableTake           float64
			frozenTake              float64
			remainingForUserBalance float64
			subsiteReversalTargetID int64
			subsiteReversalAmt      decimal.Decimal
			prelockedSCLRows        []lockedSubsiteAffiliateSCLRow
		)
		if accruedWalletTarget == service.AffiliateWalletTargetSubsite && accruedWalletSubsiteID > 0 {
			// Case A: Original accrual settled into subsite_wallets (directly or via frozen merge).
			// Lock matching subsite_commission_ledger rows at L3 BEFORE L4 subsite_wallets.
			subsiteReversalTargetID = accruedWalletSubsiteID
			subsiteReversalAmt = decimal.NewFromFloat(delta).Truncate(8)
			prelockedSCLRows, err = lockSubsiteAffiliateCommissionLedgerRowsTx(txCtx, txClient, subsiteReversalTargetID, accrueLedgerIDs)
			if err != nil {
				return err
			}
		} else {
			// Deduct from this order's still-frozen affiliate quota first so other orders'
			// available quota is preserved and frozen quota stays aligned with ledger.
			orderRemainingFrozen := roundAffiliateQuota(math.Max(frozenAccrued-alreadyReversed, 0))
			orderFrozenTake := roundAffiliateQuota(math.Min(delta, math.Min(orderRemainingFrozen, math.Max(frozenQuota, 0))))
			remaining := roundAffiliateQuota(delta - orderFrozenTake)

			availableTake = roundAffiliateQuota(math.Min(remaining, math.Max(available, 0)))
			remaining = roundAffiliateQuota(remaining - availableTake)

			otherFrozenTake := roundAffiliateQuota(math.Min(remaining, math.Max(roundAffiliateQuota(frozenQuota-orderFrozenTake), 0)))
			frozenTake = roundAffiliateQuota(orderFrozenTake + otherFrozenTake)
			remaining = roundAffiliateQuota(remaining - otherFrozenTake)

			if remaining > 0 && ownerActiveSubsiteID > 0 {
				// Case B: Historical affiliate-wallet accrual already thawed & merged into
				// the owner's active/suspended subsite wallet — reverse from subsite_wallets
				// instead of debiting users.balance.
				subsiteReversalTargetID = ownerActiveSubsiteID
				subsiteReversalAmt = decimal.NewFromFloat(remaining).Truncate(8)
			} else {
				// Case C: Normal user or closed subsite — existing Tier-4 users.balance clawback.
				remainingForUserBalance = remaining
			}
		}

		commRefundDec := decimal.Zero
		balRefundDec := decimal.Zero
		var ownerUserID int64
		if accruedSubsiteID.Valid && accruedSubsiteID.Int64 > 0 && (accruedOwnerCommDec.IsPositive() || accruedOwnerBalDec.IsPositive()) {
			accruedDec := decimal.NewFromFloat(accrued)
			targetTotalDec := decimal.NewFromFloat(targetTotal)
			alreadyRevDec := decimal.NewFromFloat(alreadyReversed)
			scaleOwnerShare := func(ownerTotal, part decimal.Decimal) decimal.Decimal {
				if !ownerTotal.IsPositive() || !part.IsPositive() || !accruedDec.IsPositive() {
					return decimal.Zero
				}
				if part.GreaterThanOrEqual(accruedDec) {
					return ownerTotal
				}
				return decimal.Min(ownerTotal, ownerTotal.Mul(part).Div(accruedDec).Truncate(8))
			}
			commTarget := scaleOwnerShare(accruedOwnerCommDec, targetTotalDec)
			commBase := decimal.Max(alreadyCommDec, scaleOwnerShare(accruedOwnerCommDec, alreadyRevDec))
			if d := commTarget.Sub(commBase).Truncate(8); d.IsPositive() {
				commRefundDec = d
			}
			balTarget := scaleOwnerShare(accruedOwnerBalDec, targetTotalDec)
			balBase := decimal.Max(alreadyBalDec, scaleOwnerShare(accruedOwnerBalDec, alreadyRevDec))
			if d := balTarget.Sub(balBase).Truncate(8); d.IsPositive() {
				balRefundDec = d
			}
			if commRefundDec.IsPositive() || balRefundDec.IsPositive() {
				subRows, subErr := txClient.QueryContext(txCtx,
					`SELECT owner_user_id FROM subsites WHERE id = $1`,
					accruedSubsiteID.Int64,
				)
				if subErr != nil {
					return fmt.Errorf("query subsite owner for rebate reversal: %w", subErr)
				}
				if subRows.Next() {
					if scanErr := subRows.Scan(&ownerUserID); scanErr != nil {
						_ = subRows.Close()
						return fmt.Errorf("scan subsite owner for rebate reversal: %w", scanErr)
					}
				}
				if subErr := subRows.Err(); subErr != nil {
					_ = subRows.Close()
					return fmt.Errorf("query subsite owner for rebate reversal: %w", subErr)
				}
				if closeErr := subRows.Close(); closeErr != nil {
					return fmt.Errorf("close subsite owner rows: %w", closeErr)
				}
			}
		}

		// L4: Lock all needed subsite_wallets in ascending subsite_id order BEFORE any users rows.
		var subsiteIDsToLock []int64
		if subsiteReversalAmt.IsPositive() && subsiteReversalTargetID > 0 {
			subsiteIDsToLock = append(subsiteIDsToLock, subsiteReversalTargetID)
		}
		if accruedSubsiteID.Valid && accruedSubsiteID.Int64 > 0 && commRefundDec.IsPositive() {
			subsiteIDsToLock = append(subsiteIDsToLock, accruedSubsiteID.Int64)
		}
		subsiteIDsToLock = uniqueSortedPositiveIDs(subsiteIDsToLock...)

		var walletLocked bool
		var walletAvailDec, walletWithdrawnDec, walletDebtDec decimal.Decimal
		for _, sid := range subsiteIDsToLock {
			if _, wInsErr := txClient.ExecContext(txCtx,
				`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`,
				sid,
			); wInsErr != nil {
				return fmt.Errorf("ensure subsite wallet for rebate reversal: %w", wInsErr)
			}
			wRows, wErr := txClient.QueryContext(txCtx,
				`SELECT available_commission::text, total_withdrawn::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`,
				sid,
			)
			if wErr != nil {
				return fmt.Errorf("lock subsite wallet for rebate reversal: %w", wErr)
			}
			if wRows.Next() {
				var availRaw, withdrawnRaw, debtRaw string
				if scanErr := wRows.Scan(&availRaw, &withdrawnRaw, &debtRaw); scanErr != nil {
					_ = wRows.Close()
					return fmt.Errorf("scan subsite wallet for rebate reversal: %w", scanErr)
				}
				if accruedSubsiteID.Valid && sid == accruedSubsiteID.Int64 {
					walletLocked = true
					walletAvailDec, _ = decimal.NewFromString(strings.TrimSpace(availRaw))
					walletWithdrawnDec, _ = decimal.NewFromString(strings.TrimSpace(withdrawnRaw))
					walletDebtDec, _ = decimal.NewFromString(strings.TrimSpace(debtRaw))
				}
			}
			if wErr := wRows.Err(); wErr != nil {
				_ = wRows.Close()
				return fmt.Errorf("lock subsite wallet for rebate reversal: %w", wErr)
			}
			if closeErr := wRows.Close(); closeErr != nil {
				return fmt.Errorf("close subsite wallet rows for rebate reversal: %w", closeErr)
			}
		}

		// L6: Lock required users rows in ascending ID order to prevent AB-BA deadlocks
		// when inviterID != ownerUserID.
		var lockUserIDs []int64
		if remainingForUserBalance > 0 {
			lockUserIDs = append(lockUserIDs, inviterID)
		}
		if balRefundDec.IsPositive() && ownerUserID > 0 && (remainingForUserBalance <= 0 || ownerUserID != inviterID) {
			lockUserIDs = append(lockUserIDs, ownerUserID)
		}
		if len(lockUserIDs) == 2 && lockUserIDs[0] > lockUserIDs[1] {
			lockUserIDs[0], lockUserIDs[1] = lockUserIDs[1], lockUserIDs[0]
		}
		lockedUsers := make(map[int64]float64, len(lockUserIDs))
		for _, lockUID := range lockUserIDs {
			uRows, uErr := txClient.QueryContext(txCtx,
				`SELECT balance::double precision FROM users WHERE id = $1 FOR UPDATE`,
				lockUID,
			)
			if uErr != nil {
				return fmt.Errorf("lock user balance for affiliate reversal: %w", uErr)
			}
			if uRows.Next() {
				var curBal float64
				if scanErr := uRows.Scan(&curBal); scanErr != nil {
					_ = uRows.Close()
					return fmt.Errorf("scan user balance for affiliate reversal: %w", scanErr)
				}
				lockedUsers[lockUID] = curBal
			}
			if uErr := uRows.Err(); uErr != nil {
				_ = uRows.Close()
				return fmt.Errorf("lock user balance for affiliate reversal: %w", uErr)
			}
			if closeErr := uRows.Close(); closeErr != nil {
				return fmt.Errorf("close user balance lock rows: %w", closeErr)
			}
		}

		var subsiteRevRes affiliateSubsiteReversalResult
		if subsiteReversalAmt.IsPositive() && subsiteReversalTargetID > 0 {
			orderIDCopy := sourceOrderID
			subsiteRevRes, err = reverseAffiliateRebateFromSubsiteWalletTx(txCtx, txClient, affiliateSubsiteReversalInput{
				SubsiteID:           subsiteReversalTargetID,
				InviteeUserID:       inviteeID,
				SourceOrderID:       &orderIDCopy,
				Amount:              subsiteReversalAmt,
				AccrueLedgerIDs:     accrueLedgerIDs,
				PrelockedSCLRows:    prelockedSCLRows,
				SCLRowsPreloaded:    true,
				WalletAlreadyLocked: true,
			})
			if err != nil {
				return err
			}
		}

		balanceTake := 0.0
		cashBalanceRecovered := 0.0
		var balanceAfter sql.NullFloat64
		if remainingForUserBalance > 0 {
			if curBal, hasUser := lockedUsers[inviterID]; hasUser {
				updRows, err := txClient.QueryContext(txCtx, `
UPDATE users
SET balance = balance - $1, updated_at = NOW()
WHERE id = $2
RETURNING balance::double precision`,
					remainingForUserBalance, inviterID)
				if err != nil {
					return fmt.Errorf("deduct affiliate inviter balance: %w", err)
				}
				if updRows.Next() {
					var nextBal float64
					if err := updRows.Scan(&nextBal); err != nil {
						_ = updRows.Close()
						return fmt.Errorf("scan deducted affiliate inviter balance: %w", err)
					}
					balanceAfter = sql.NullFloat64{Float64: nextBal, Valid: true}
					balanceTake = remainingForUserBalance
					if curBal > 0 {
						cashBalanceRecovered = roundAffiliateQuota(math.Min(remainingForUserBalance, curBal))
					}
				}
				if err := updRows.Err(); err != nil {
					_ = updRows.Close()
					return fmt.Errorf("deduct affiliate inviter balance: %w", err)
				}
				if err := updRows.Close(); err != nil {
					return fmt.Errorf("close deducted affiliate inviter balance rows: %w", err)
				}
			}
		}

		affWalletReversed := roundAffiliateQuota(availableTake + frozenTake + balanceTake)
		subsiteReversedFloat, _ := subsiteRevRes.TotalReversed.Float64()
		subsiteCashRecoveredFloat, _ := subsiteRevRes.ActualCashRecovered.Float64()
		totalReversed := roundAffiliateQuota(affWalletReversed + subsiteReversedFloat)
		if totalReversed <= 0 {
			return nil
		}
		actualCashRecovered := roundAffiliateQuota(availableTake + frozenTake + cashBalanceRecovered + subsiteCashRecoveredFloat)

		// Scale subsite owner refunds strictly in proportion to actual cash
		// recovered (available/frozen quota + subsite wallet frozen/available + positive pre-deduction balance),
		// never refunding unrecovered negative debt created on the inviter.
		if actualCashRecovered < delta && delta > 0 {
			if actualCashRecovered <= 0 {
				commRefundDec = decimal.Zero
				balRefundDec = decimal.Zero
			} else {
				scale := decimal.NewFromFloat(actualCashRecovered).Div(decimal.NewFromFloat(delta))
				commRefundDec = commRefundDec.Mul(scale).Truncate(8)
				balRefundDec = balRefundDec.Mul(scale).Truncate(8)
			}
		}

		actualCommRefundDec := decimal.Zero
		actualBalRefundDec := decimal.Zero
		if accruedSubsiteID.Valid && accruedSubsiteID.Int64 > 0 && commRefundDec.IsPositive() && walletLocked {
			// If the affiliate reversal touched the exact same subsite wallet row,
			// re-read the updated uncommitted state before applying excess refund.
			if subsiteReversalAmt.IsPositive() && subsiteReversalTargetID == accruedSubsiteID.Int64 {
				rwRows, rwErr := txClient.QueryContext(txCtx,
					`SELECT available_commission::text, total_withdrawn::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = $1`,
					accruedSubsiteID.Int64,
				)
				if rwErr != nil {
					return fmt.Errorf("reread subsite wallet before excess refund: %w", rwErr)
				}
				if rwRows.Next() {
					var aRaw, wtRaw, dRaw string
					if scanErr := rwRows.Scan(&aRaw, &wtRaw, &dRaw); scanErr != nil {
						_ = rwRows.Close()
						return fmt.Errorf("scan reread subsite wallet: %w", scanErr)
					}
					walletAvailDec = parseAffiliateDecimal(aRaw)
					walletWithdrawnDec = parseAffiliateDecimal(wtRaw)
					walletDebtDec = parseAffiliateDecimal(dRaw)
				}
				if rwErr := rwRows.Err(); rwErr != nil {
					_ = rwRows.Close()
					return fmt.Errorf("reread subsite wallet before excess refund: %w", rwErr)
				}
				if closeErr := rwRows.Close(); closeErr != nil {
					return fmt.Errorf("close reread subsite wallet rows: %w", closeErr)
				}
			}
			debtOffset := decimal.Min(walletDebtDec, commRefundDec)
			newDebt := walletDebtDec.Sub(debtOffset).Truncate(8)
			newAvail := walletAvailDec.Add(commRefundDec.Sub(debtOffset)).Truncate(8)
			if newAvail.IsPositive() && newDebt.IsPositive() {
				settle := decimal.Min(newAvail, newDebt)
				newAvail = newAvail.Sub(settle).Truncate(8)
				newDebt = newDebt.Sub(settle).Truncate(8)
			}
			newWithdrawn := walletWithdrawnDec.Sub(commRefundDec).Truncate(8)
			if newWithdrawn.IsNegative() {
				newWithdrawn = decimal.Zero
			}
			if _, wUpdErr := txClient.ExecContext(txCtx, `
UPDATE subsite_wallets
SET available_commission = $1, total_withdrawn = $2, debt_balance = $3, updated_at = NOW()
WHERE subsite_id = $4`,
				newAvail.StringFixed(8), newWithdrawn.StringFixed(8), newDebt.StringFixed(8), accruedSubsiteID.Int64,
			); wUpdErr != nil {
				return fmt.Errorf("refund subsite wallet commission on rebate reversal: %w", wUpdErr)
			}
			actualCommRefundDec = commRefundDec
		}
		if balRefundDec.IsPositive() && ownerUserID > 0 {
			if _, hasOwner := lockedUsers[ownerUserID]; hasOwner {
				updOwnerRows, oErr := txClient.QueryContext(txCtx, `
UPDATE users
SET balance = balance + $1, updated_at = NOW()
WHERE id = $2 AND deleted_at IS NULL
RETURNING balance::double precision`,
					balRefundDec.StringFixed(8), ownerUserID,
				)
				if oErr != nil {
					return fmt.Errorf("refund subsite owner balance on rebate reversal: %w", oErr)
				}
				if updOwnerRows.Next() {
					var nextOwnerBal float64
					if scanErr := updOwnerRows.Scan(&nextOwnerBal); scanErr != nil {
						_ = updOwnerRows.Close()
						return fmt.Errorf("scan refunded subsite owner balance: %w", scanErr)
					}
					if ownerUserID == inviterID {
						balanceAfter = sql.NullFloat64{Float64: nextOwnerBal, Valid: true}
					}
					actualBalRefundDec = balRefundDec
				}
				if oErr := updOwnerRows.Err(); oErr != nil {
					_ = updOwnerRows.Close()
					return fmt.Errorf("refund subsite owner balance on rebate reversal: %w", oErr)
				}
				if closeErr := updOwnerRows.Close(); closeErr != nil {
					return fmt.Errorf("close refunded subsite owner balance rows: %w", closeErr)
				}
			}
		}

		if !balanceAfter.Valid {
			bal, balErr := queryUserBalance(txCtx, txClient, inviterID)
			if balErr != nil && !errors.Is(balErr, service.ErrUserNotFound) {
				return fmt.Errorf("query affiliate inviter balance snapshot: %w", balErr)
			}
			if balErr == nil {
				balanceAfter = sql.NullFloat64{Float64: bal, Valid: true}
			}
		}

		nextAvailable := roundAffiliateQuota(math.Max(available-availableTake, 0))
		nextFrozen := roundAffiliateQuota(math.Max(frozenQuota-frozenTake, 0))
		nextHistory := roundAffiliateQuota(math.Max(historyQuota-totalReversed, 0))
		if _, err := txClient.ExecContext(txCtx, `
UPDATE user_affiliates
SET aff_quota = $2, aff_frozen_quota = $3,
    aff_history_quota = GREATEST(aff_history_quota - $4, 0), updated_at = NOW()
WHERE user_id = $1`,
			inviterID, nextAvailable, nextFrozen, totalReversed); err != nil {
			return fmt.Errorf("deduct affiliate quota: %w", err)
		}

		var sourceUserArg any
		if inviteeID > 0 {
			sourceUserArg = inviteeID
		}
		var balanceAfterArg any
		if balanceAfter.Valid {
			balanceAfterArg = balanceAfter.Float64
		}
		var subsiteIDArg any
		if accruedSubsiteID.Valid && accruedSubsiteID.Int64 > 0 {
			subsiteIDArg = accruedSubsiteID.Int64
		}

		var revLedgerID int64
		if subsiteReversalAmt.IsPositive() && subsiteReversalTargetID > 0 {
			if affWalletReversed > 0 {
				if _, aErr := txClient.ExecContext(txCtx, `
INSERT INTO user_affiliate_ledger (
    user_id, action, amount, source_user_id, source_order_id,
    balance_after, aff_quota_after, aff_frozen_quota_after, aff_history_quota_after,
    subsite_id, owner_commission_deducted, owner_balance_deducted,
    created_at, updated_at
)
VALUES ($1, 'refund_reversal', $2, $3, $4, $5, $6, $7, $8, $9, '0.00000000', '0.00000000', NOW(), NOW())`,
					inviterID, -affWalletReversed, sourceUserArg, sourceOrderID, balanceAfterArg,
					nextAvailable, nextFrozen, nextHistory, subsiteIDArg); aErr != nil {
					return fmt.Errorf("insert affiliate reversal ledger (residual): %w", aErr)
				}
			}
			revInsRows, revInsErr := txClient.QueryContext(txCtx, `
INSERT INTO user_affiliate_ledger (
    user_id, action, amount, source_user_id, source_order_id,
    balance_after, aff_quota_after, aff_frozen_quota_after, aff_history_quota_after,
    subsite_id, owner_commission_deducted, owner_balance_deducted,
    wallet_target, wallet_subsite_id, created_at, updated_at
)
VALUES ($1, 'refund_reversal', $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, 'subsite', $12, NOW(), NOW())
RETURNING id`,
				inviterID, -subsiteReversedFloat, sourceUserArg, sourceOrderID, balanceAfterArg,
				nextAvailable, nextFrozen, nextHistory, subsiteIDArg,
				actualCommRefundDec.Neg().StringFixed(8), actualBalRefundDec.Neg().StringFixed(8),
				subsiteReversalTargetID)
			if revInsErr != nil {
				return fmt.Errorf("insert affiliate reversal ledger (subsite wallet): %w", revInsErr)
			}
			if revInsRows.Next() {
				_ = revInsRows.Scan(&revLedgerID)
			}
			if closeErr := revInsRows.Close(); closeErr != nil {
				return fmt.Errorf("close affiliate reversal ledger rows (subsite wallet): %w", closeErr)
			}

			orderIDCopy := sourceOrderID
			if err := insertSubsiteAffiliateReversalLedgerTx(
				txCtx, txClient,
				subsiteReversalTargetID,
				fmt.Sprintf("aff:rev:%d", revLedgerID),
				inviteeID,
				&orderIDCopy,
				subsiteRevRes.TotalReversed,
				fmt.Sprintf("invite rebate reversal for order #%d", sourceOrderID),
			); err != nil {
				return err
			}
		} else {
			revInsRows, revInsErr := txClient.QueryContext(txCtx, `
INSERT INTO user_affiliate_ledger (
    user_id,
    action,
    amount,
    source_user_id,
    source_order_id,
    balance_after,
    aff_quota_after,
    aff_frozen_quota_after,
    aff_history_quota_after,
    subsite_id,
    owner_commission_deducted,
    owner_balance_deducted,
    created_at,
    updated_at
)
VALUES ($1, 'refund_reversal', $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, NOW(), NOW())
RETURNING id`,
				inviterID, -totalReversed, sourceUserArg, sourceOrderID, balanceAfterArg,
				nextAvailable, nextFrozen, nextHistory, subsiteIDArg,
				actualCommRefundDec.Neg().StringFixed(8), actualBalRefundDec.Neg().StringFixed(8))
			if revInsErr != nil {
				return fmt.Errorf("insert affiliate reversal ledger: %w", revInsErr)
			}
			if revInsRows.Next() {
				_ = revInsRows.Scan(&revLedgerID)
			}
			if closeErr := revInsRows.Close(); closeErr != nil {
				return fmt.Errorf("close affiliate reversal ledger rows: %w", closeErr)
			}
		}

		if accruedSubsiteID.Valid && accruedSubsiteID.Int64 > 0 && actualCommRefundDec.IsPositive() {
			sourceRef := fmt.Sprintf("aff:rev:order:%d:ledger:%d", sourceOrderID, revLedgerID)
			note := fmt.Sprintf("invite rebate reversal for order #%d", sourceOrderID)
			if _, cErr := txClient.ExecContext(txCtx,
				`INSERT INTO subsite_commission_ledger (
					subsite_id, source_type, source_ref_id, user_id, order_id, spread_amount, status, note
				) VALUES ($1, $2, $3, $4, $5, $6, $7, $8)
				ON CONFLICT (source_type, source_ref_id) DO NOTHING`,
				accruedSubsiteID.Int64, service.SubsiteLedgerSourceInviteRebateReversal, sourceRef,
				inviterID, sourceOrderID, actualCommRefundDec.StringFixed(8), service.SubsiteLedgerStatusSettled, note,
			); cErr != nil {
				return fmt.Errorf("insert subsite commission reversal ledger: %w", cErr)
			}
		}

		// Once this order's entire frozen accrual has been clawed back, clear
		// frozen_until immediately so the row can never be thawed again.
		if frozenAccrued > 0 && roundAffiliateQuota(alreadyReversed+totalReversed) >= roundAffiliateQuota(frozenAccrued)-1e-9 {
			if _, err := txClient.ExecContext(txCtx, `
UPDATE user_affiliate_ledger
SET frozen_until = NULL, updated_at = NOW()
WHERE source_order_id = $1 AND user_id = $2 AND action = 'accrue' AND frozen_until IS NOT NULL`,
				sourceOrderID, inviterID); err != nil {
				return fmt.Errorf("clear reversed frozen accrual: %w", err)
			}
		}

		subsiteFrozenF, _ := subsiteRevRes.FrozenDeducted.Float64()
		subsiteAvailF, _ := subsiteRevRes.AvailDeducted.Float64()
		detail.TotalReversed = totalReversed
		detail.QuotaDeducted = roundAffiliateQuota(availableTake + subsiteAvailF)
		detail.FrozenDeducted = roundAffiliateQuota(frozenTake + subsiteFrozenF)
		detail.BalanceDeducted = balanceTake
		if accruedSubsiteID.Valid && accruedSubsiteID.Int64 > 0 {
			sid := accruedSubsiteID.Int64
			detail.SubsiteID = &sid
		}
		detail.OwnerUserID = ownerUserID
		detail.OwnerCommissionRefunded, _ = actualCommRefundDec.Float64()
		detail.OwnerBalanceRefunded, _ = actualBalRefundDec.Float64()
		return nil
	})
	if err != nil {
		return service.AffiliateRebateReversalDetail{}, err
	}
	return detail, nil
}

func (r *affiliateRepository) GetAccruedRebateFromInvitee(ctx context.Context, inviterID, inviteeUserID int64) (float64, error) {
	client := clientFromContext(ctx, r.client)
	rows, err := client.QueryContext(ctx,
		`SELECT COALESCE(SUM(amount), 0)::double precision FROM user_affiliate_ledger WHERE user_id = $1 AND source_user_id = $2 AND action = 'accrue'`,
		inviterID, inviteeUserID)
	if err != nil {
		return 0, fmt.Errorf("query accrued rebate from invitee: %w", err)
	}
	defer func() { _ = rows.Close() }()
	var total float64
	if rows.Next() {
		if err := rows.Scan(&total); err != nil {
			return 0, err
		}
	}
	return total, rows.Close()
}

func (r *affiliateRepository) ThawFrozenQuota(ctx context.Context, userID int64) (float64, error) {
	var thawed float64
	err := r.withTx(ctx, func(txCtx context.Context, txClient *dbent.Client) error {
		var err error
		thawed, err = thawFrozenQuotaTx(txCtx, txClient, userID)
		return err
	})
	return thawed, err
}

// thawFrozenQuotaTx moves matured frozen quota to available quota within an existing tx.
func thawFrozenQuotaTx(txCtx context.Context, txClient *dbent.Client, userID int64) (float64, error) {
	lockRows, err := txClient.QueryContext(txCtx,
		`SELECT aff_frozen_quota::double precision FROM user_affiliates WHERE user_id = $1 FOR UPDATE`,
		userID)
	if err != nil {
		return 0, fmt.Errorf("lock affiliate frozen quota: %w", err)
	}
	var currentFrozenQuota float64
	hasAffiliate := lockRows.Next()
	if hasAffiliate {
		if err := lockRows.Scan(&currentFrozenQuota); err != nil {
			_ = lockRows.Close()
			return 0, fmt.Errorf("scan affiliate frozen quota: %w", err)
		}
	}
	if err := lockRows.Err(); err != nil {
		_ = lockRows.Close()
		return 0, fmt.Errorf("lock affiliate frozen quota: %w", err)
	}
	if err := lockRows.Close(); err != nil {
		return 0, fmt.Errorf("close affiliate frozen quota rows: %w", err)
	}
	if !hasAffiliate {
		return 0, nil
	}
	return thawFrozenQuotaTxLocked(txCtx, txClient, userID, currentFrozenQuota)
}

// buildAffiliateThawNetSQL generates the shared CTE used by thawFrozenQuotaTxLocked
// for both matured rows (clearing frozen_until at L3) and remaining locked rows.
// It chronologically bounds prior-settled reversal absorption via Lindley's
// max-suffix equation: a prior-settled accrual p (`frozen_until IS NULL`) can
// only absorb reversals with `r.created_at <= p.updated_at`, while later
// reversals (clawed from frozen quota first by ReverseQuotaForOrderDetailed)
// remain in the unconsumed reversal pool for matured/locked buckets.
func buildAffiliateThawNetSQL(bucket, rowAlias, baseRowsCTE, priorSettledFilter string) string {
	rowsCTE := bucket + "_rows"
	priorSettledFilterUAL := strings.ReplaceAll(priorSettledFilter, "frozen_until", "ual.frozen_until")
	excludeCurrentOrderClause := ""
	excludeCurrentNullClause := ""
	if bucket == "matured" {
		excludeCurrentOrderClause = fmt.Sprintf("\n      AND NOT EXISTS (SELECT 1 FROM %s cur WHERE cur.id = user_affiliate_ledger.id)", rowsCTE)
		excludeCurrentNullClause = fmt.Sprintf("\n      AND NOT EXISTS (SELECT 1 FROM %s cur WHERE cur.id = ual.id)", rowsCTE)
	}
	return fmt.Sprintf(`
WITH %s AS (
%s
),
order_%s AS (
    SELECT source_order_id, SUM(amount) AS bucket_amount
    FROM %s
    WHERE source_order_id IS NOT NULL
    GROUP BY source_order_id
),
order_prior_settled AS (
    SELECT source_order_id, amount, frozen_until, updated_at
    FROM user_affiliate_ledger
    WHERE user_id = $1
      AND action = 'accrue'
      AND wallet_target = 'affiliate'
      AND source_order_id IS NOT NULL
      AND %s%s
),
order_reversals_raw AS (
    SELECT source_order_id, ABS(amount) AS abs_amount, created_at
    FROM user_affiliate_ledger
    WHERE user_id = $1
      AND action = 'refund_reversal'
      AND wallet_target = 'affiliate'
      AND source_order_id IS NOT NULL
),
order_reversals AS (
    SELECT source_order_id, GREATEST(MAX(suffix_debt), 0) AS reversed_amount
    FROM (
        SELECT r0.source_order_id,
               (
                   SELECT COALESCE(SUM(r.abs_amount), 0)
                   FROM order_reversals_raw r
                   WHERE r.source_order_id = r0.source_order_id
                     AND r.created_at >= r0.created_at
               ) - (
                   SELECT COALESCE(SUM(p.amount), 0)
                   FROM order_prior_settled p
                   WHERE p.source_order_id = r0.source_order_id
                     AND ((p.frozen_until IS NOT NULL AND p.frozen_until <= NOW()) OR p.updated_at >= r0.created_at)
               ) AS suffix_debt
        FROM (
            SELECT DISTINCT source_order_id, created_at
            FROM order_reversals_raw
        ) r0
    ) order_rev_suffix
    GROUP BY source_order_id
),
order_net AS (
    SELECT COALESCE(SUM(GREATEST(b.bucket_amount - COALESCE(r.reversed_amount, 0), 0)), 0) AS amt
    FROM order_%s b
    LEFT JOIN order_reversals r ON r.source_order_id = b.source_order_id
),
sofr_%s AS (
    SELECT COALESCE(SUM(GREATEST(%s.amount - COALESCE(sofr.reversed_rebate, 0), 0)), 0) AS amt
    FROM %s %s
    JOIN subsite_owner_funding_rebates sofr ON sofr.affiliate_ledger_id = %s.id
    WHERE %s.source_order_id IS NULL
),
adm_%s AS (
    SELECT COALESCE(SUM(GREATEST(
        %s.amount - COALESCE(
            CASE
                WHEN left(btrim(pal.detail), 1) = '{'
                THEN NULLIF(pal.detail::jsonb->>'reversed_rebate', '')::numeric
                ELSE NULL
            END,
            0
        ),
        0
    )), 0) AS amt
    FROM %s %s
    JOIN payment_audit_logs pal
      ON pal.order_id = 'aff_ledger:' || %s.id::text
     AND pal.action = 'ADMIN_BALANCE_REBATE_LEDGER'
    WHERE %s.source_order_id IS NULL
      AND NOT EXISTS (
          SELECT 1 FROM subsite_owner_funding_rebates sofr WHERE sofr.affiliate_ledger_id = %s.id
      )
),
unlinked_null_%s AS (
    SELECT COALESCE(SUM(%s.amount), 0) AS amt
    FROM %s %s
    WHERE %s.source_order_id IS NULL
      AND NOT EXISTS (
          SELECT 1 FROM subsite_owner_funding_rebates sofr WHERE sofr.affiliate_ledger_id = %s.id
      )
      AND NOT EXISTS (
          SELECT 1 FROM payment_audit_logs pal
          WHERE pal.order_id = 'aff_ledger:' || %s.id::text
            AND pal.action = 'ADMIN_BALANCE_REBATE_LEDGER'
      )
),
unlinked_null_prior_settled AS (
    SELECT ual.amount, ual.frozen_until, ual.updated_at
    FROM user_affiliate_ledger ual
    WHERE ual.user_id = $1
      AND ual.action = 'accrue'
      AND ual.wallet_target = 'affiliate'
      AND ual.source_order_id IS NULL
      AND %s%s
      AND NOT EXISTS (
          SELECT 1 FROM subsite_owner_funding_rebates sofr WHERE sofr.affiliate_ledger_id = ual.id
      )
      AND NOT EXISTS (
          SELECT 1 FROM payment_audit_logs pal
          WHERE pal.order_id = 'aff_ledger:' || ual.id::text
            AND pal.action = 'ADMIN_BALANCE_REBATE_LEDGER'
      )
),
unattributed_null_reversals_raw AS (
    SELECT ABS(amount) AS abs_amount, created_at
    FROM user_affiliate_ledger
    WHERE user_id = $1 AND action = 'refund_reversal' AND wallet_target = 'affiliate' AND source_order_id IS NULL
      AND NOT EXISTS (
          SELECT 1 FROM payment_audit_logs pal
          WHERE pal.order_id = 'aff_ledger:' || user_affiliate_ledger.id::text
            AND pal.action = 'ADMIN_BALANCE_REBATE_REVERSAL_LEDGER'
      )
),
unattributed_null_sofr_reversals AS (
    SELECT COALESCE((
        SELECT SUM(sofr.reversed_rebate)
        FROM subsite_owner_funding_rebates sofr
        JOIN user_affiliate_ledger ual_s ON ual_s.id = sofr.affiliate_ledger_id
        WHERE sofr.owner_user_id = $1 AND ual_s.wallet_target = 'affiliate'
    ), 0) AS amt
),
unattributed_null_reversals AS (
    SELECT GREATEST(
        COALESCE((
            SELECT MAX(suffix_debt)
            FROM (
                SELECT (
                    SELECT COALESCE(SUM(r.abs_amount), 0)
                    FROM unattributed_null_reversals_raw r
                    WHERE r.created_at >= r0.created_at
                ) - (SELECT amt FROM unattributed_null_sofr_reversals) - (
                    SELECT COALESCE(SUM(p.amount), 0)
                    FROM unlinked_null_prior_settled p
                    WHERE (p.frozen_until IS NOT NULL AND p.frozen_until <= NOW()) OR p.updated_at >= r0.created_at
                ) AS suffix_debt
                FROM (SELECT DISTINCT created_at FROM unattributed_null_reversals_raw) r0
            ) null_rev_suffix
        ), 0),
        0
    ) AS amt
)
SELECT (
    (SELECT amt FROM order_net)
    + (SELECT amt FROM sofr_%s)
    + (SELECT amt FROM adm_%s)
    + GREATEST((SELECT amt FROM unlinked_null_%s) - (SELECT amt FROM unattributed_null_reversals), 0)
)::double precision`,
		rowsCTE, baseRowsCTE,
		bucket, rowsCTE,
		priorSettledFilter, excludeCurrentOrderClause,
		bucket,
		bucket, rowAlias, rowsCTE, rowAlias, rowAlias, rowAlias,
		bucket, rowAlias, rowsCTE, rowAlias, rowAlias, rowAlias, rowAlias,
		bucket, rowAlias, rowsCTE, rowAlias, rowAlias, rowAlias, rowAlias,
		priorSettledFilterUAL, excludeCurrentNullClause,
		bucket, bucket, bucket,
	)
}

var (
	thawMaturedFrozenQuotaSQL = buildAffiliateThawNetSQL(
		"matured",
		"mr",
		`    UPDATE user_affiliate_ledger
    SET frozen_until = NULL, updated_at = NOW()
    WHERE user_id = $1
      AND action = 'accrue'
      AND wallet_target = 'affiliate'
      AND frozen_until IS NOT NULL
      AND frozen_until <= NOW()
    RETURNING id, source_order_id, amount`,
		"frozen_until IS NULL",
	)
	thawLockedFrozenQuotaSQL = buildAffiliateThawNetSQL(
		"locked",
		"lr",
		`    SELECT id, source_order_id, amount
    FROM user_affiliate_ledger
    WHERE user_id = $1
      AND action = 'accrue'
      AND wallet_target = 'affiliate'
      AND frozen_until IS NOT NULL
      AND frozen_until > NOW()`,
		"(frozen_until IS NULL OR frozen_until <= NOW())",
	)
)

// thawFrozenQuotaTxLocked assumes the caller holds FOR UPDATE on user_affiliates
// (L2) for userID and preserves L1 -> L2 -> L3 lock ordering (touching only L3
// user_affiliate_ledger rows before updating the already-locked L2 row). It
// subtracts only unconsumed refund_reversals per source_order_id and per
// unlinked null-order pool (plus 1:1 sofr/admin-balance row reversals) and caps
// the thawed amount against the inviter's remaining unencumbered aff_frozen_quota
// so refunded/clawed-back rebates can never resurrect nor double-deduct across
// periods.
func thawFrozenQuotaTxLocked(txCtx context.Context, txClient affiliateQueryExecer, userID int64, currentFrozenQuota float64) (float64, error) {
	rows, err := txClient.QueryContext(txCtx, thawMaturedFrozenQuotaSQL, userID)
	if err != nil {
		return 0, fmt.Errorf("thaw frozen quota: %w", err)
	}

	var netMatured float64
	if rows.Next() {
		if err := rows.Scan(&netMatured); err != nil {
			_ = rows.Close()
			return 0, err
		}
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return 0, err
	}
	if err := rows.Close(); err != nil {
		return 0, err
	}
	netMatured = roundAffiliateQuota(netMatured)
	if netMatured <= 0 || currentFrozenQuota <= 0 {
		return 0, nil
	}

	lockedRows, err := txClient.QueryContext(txCtx, thawLockedFrozenQuotaSQL, userID)
	if err != nil {
		return 0, fmt.Errorf("query remaining locked frozen quota: %w", err)
	}
	var stillLockedNet float64
	if lockedRows.Next() {
		if err := lockedRows.Scan(&stillLockedNet); err != nil {
			_ = lockedRows.Close()
			return 0, err
		}
	}
	if err := lockedRows.Err(); err != nil {
		_ = lockedRows.Close()
		return 0, err
	}
	if err := lockedRows.Close(); err != nil {
		return 0, err
	}

	releasableCap := roundAffiliateQuota(math.Max(currentFrozenQuota-roundAffiliateQuota(stillLockedNet), 0))
	thawed := roundAffiliateQuota(math.Min(netMatured, releasableCap))
	if thawed <= 0 {
		return 0, nil
	}

	_, err = txClient.ExecContext(txCtx, `
UPDATE user_affiliates
SET aff_quota = aff_quota + $1,
    aff_frozen_quota = GREATEST(aff_frozen_quota - $1, 0),
    updated_at = NOW()
WHERE user_id = $2`, thawed, userID)
	if err != nil {
		return 0, fmt.Errorf("move thawed quota: %w", err)
	}
	return thawed, nil
}

func (r *affiliateRepository) TransferQuotaToBalance(ctx context.Context, userID int64) (float64, float64, error) {
	var transferred float64
	var newBalance float64

	err := r.withTx(ctx, func(txCtx context.Context, txClient *dbent.Client) error {
		// L1: Lock ALL subsites owned by userID in ascending id order.
		// Block any non-closed subsite owner (active/pending/suspended) from
		// standalone affiliate transfers, and collect closed subsite IDs so
		// closed-subsite wallet debt is auto-offset before any balance credit.
		subRows, err := txClient.QueryContext(txCtx, `
SELECT id, status
FROM subsites
WHERE owner_user_id = $1
ORDER BY id ASC
FOR SHARE`, userID)
		if err != nil {
			return fmt.Errorf("resolve owner subsites before transfer: %w", err)
		}
		var closedSubsiteIDs []int64
		hasNonClosed := false
		for subRows.Next() {
			var sid int64
			var st string
			if scanErr := subRows.Scan(&sid, &st); scanErr != nil {
				_ = subRows.Close()
				return fmt.Errorf("scan owner subsite before transfer: %w", scanErr)
			}
			if st != service.SubsiteStatusClosed {
				hasNonClosed = true
			} else if sid > 0 {
				closedSubsiteIDs = append(closedSubsiteIDs, sid)
			}
		}
		if rErr := subRows.Err(); rErr != nil {
			_ = subRows.Close()
			return fmt.Errorf("iterate owner subsites before transfer: %w", rErr)
		}
		if closeErr := subRows.Close(); closeErr != nil {
			return fmt.Errorf("close owner subsites before transfer: %w", closeErr)
		}
		if hasNonClosed {
			return service.ErrAffiliateWalletUnifiedToSubsite
		}

		if _, err := ensureUserAffiliateWithClient(txCtx, txClient, userID); err != nil {
			return err
		}

		// Thaw any matured frozen quota before transfer.
		if _, err := thawFrozenQuotaTx(txCtx, txClient, userID); err != nil {
			return fmt.Errorf("thaw before transfer: %w", err)
		}

		rows, err := txClient.QueryContext(txCtx, `
WITH claimed AS (
	SELECT aff_quota::double precision AS amount
	FROM user_affiliates
	WHERE user_id = $1
	  AND aff_quota > 0
	FOR UPDATE
),
cleared AS (
	UPDATE user_affiliates ua
	SET aff_quota = 0,
	    updated_at = NOW()
	FROM claimed c
	WHERE ua.user_id = $1
	RETURNING c.amount
)
SELECT amount
FROM cleared`, userID)
		if err != nil {
			return fmt.Errorf("claim affiliate quota: %w", err)
		}

		var claimedAmount float64
		if !rows.Next() {
			_ = rows.Close()
			if err := rows.Err(); err != nil {
				return err
			}
			return service.ErrAffiliateQuotaEmpty
		}
		if err := rows.Scan(&claimedAmount); err != nil {
			_ = rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if claimedAmount <= 0 {
			return service.ErrAffiliateQuotaEmpty
		}

		// L4 (strictly L1 -> L2 -> L4 -> L6): If the user has closed subsites with
		// outstanding debt_balance > 0, auto-offset that debt first so closed-subsite
		// debt can never escape into consumable users.balance.
		remainingDec := decimal.NewFromFloat(claimedAmount).Truncate(8)
		closedDebtOffset := decimal.Zero
		if len(closedSubsiteIDs) > 0 && remainingDec.IsPositive() {
			cwRows, cwErr := txClient.QueryContext(txCtx, `
SELECT subsite_id, debt_balance::text
FROM subsite_wallets
WHERE subsite_id = ANY($1)
ORDER BY subsite_id ASC
FOR UPDATE`, pq.Array(closedSubsiteIDs))
			if cwErr != nil {
				return fmt.Errorf("lock closed subsite wallets before affiliate transfer: %w", cwErr)
			}
			type closedWalletDebt struct {
				subsiteID int64
				debt      decimal.Decimal
			}
			var closedWallets []closedWalletDebt
			for cwRows.Next() {
				var cw closedWalletDebt
				var debtRaw string
				if scanErr := cwRows.Scan(&cw.subsiteID, &debtRaw); scanErr != nil {
					_ = cwRows.Close()
					return fmt.Errorf("scan closed subsite wallet debt before transfer: %w", scanErr)
				}
				cw.debt = parseAffiliateDecimal(debtRaw)
				if cw.debt.IsPositive() {
					closedWallets = append(closedWallets, cw)
				}
			}
			if rErr := cwRows.Err(); rErr != nil {
				_ = cwRows.Close()
				return fmt.Errorf("iterate closed subsite wallets before transfer: %w", rErr)
			}
			if closeErr := cwRows.Close(); closeErr != nil {
				return fmt.Errorf("close closed subsite wallets before transfer: %w", closeErr)
			}

			for _, cw := range closedWallets {
				if !remainingDec.IsPositive() {
					break
				}
				off := decimal.Min(cw.debt, remainingDec).Truncate(8)
				if !off.IsPositive() {
					continue
				}
				newDebt := cw.debt.Sub(off).Truncate(8)
				if _, err := txClient.ExecContext(txCtx, `
UPDATE subsite_wallets
SET debt_balance = $1,
    updated_at = NOW()
WHERE subsite_id = $2`,
					newDebt.StringFixed(8), cw.subsiteID,
				); err != nil {
					return fmt.Errorf("offset closed subsite debt during affiliate transfer: %w", err)
				}
				if _, err := txClient.ExecContext(txCtx, `
INSERT INTO subsite_commission_ledger (
    subsite_id, source_type, source_ref_id, user_id,
    funding_scope, spread_amount, status, thaw_at, thawed_at, note
) VALUES ($1, $2, $3, $4, $5, $6, $7, NOW(), NOW(), $8)`,
					cw.subsiteID,
					service.SubsiteLedgerSourceAffiliateWalletMerge,
					fmt.Sprintf("aff:transfer:closed_debt:%d:%d:%d", userID, cw.subsiteID, time.Now().UTC().UnixNano()),
					userID,
					service.SubsiteCommissionFundingScopeAffiliate,
					off.StringFixed(8),
					service.SubsiteLedgerStatusSettled,
					"affiliate transfer auto-offset closed subsite debt",
				); err != nil {
					return fmt.Errorf("record closed subsite debt offset ledger during affiliate transfer: %w", err)
				}
				closedDebtOffset = closedDebtOffset.Add(off).Truncate(8)
				remainingDec = remainingDec.Sub(off).Truncate(8)
			}
		}

		transferred, _ = remainingDec.Float64()
		if transferred > 0 {
			affected, err := service.AddUserBalanceSQL(txCtx, txClient, userID, transferred, true)
			if err != nil {
				return fmt.Errorf("credit user balance by affiliate quota: %w", err)
			}
			if affected == 0 {
				return service.ErrUserNotFound
			}
		}

		newBalance, err = queryUserBalance(txCtx, txClient, userID)
		if err != nil {
			return err
		}

		snapshot, err := queryAffiliateTransferSnapshot(txCtx, txClient, userID)
		if err != nil {
			return err
		}

		if closedDebtOffset.IsPositive() {
			if _, err = txClient.ExecContext(txCtx, `
INSERT INTO user_affiliate_ledger (
    user_id,
    action,
    amount,
    source_user_id,
    balance_after,
    aff_quota_after,
    aff_frozen_quota_after,
    aff_history_quota_after,
    wallet_target,
    wallet_subsite_id,
    created_at,
    updated_at
)
VALUES ($1, $2, $3, NULL, $4, $5, $6, $7, 'affiliate', NULL, NOW(), NOW())`,
				userID,
				service.AffiliateLedgerActionWithdrawalDebtOffset,
				closedDebtOffset.StringFixed(8),
				snapshot.BalanceAfter,
				snapshot.AvailableQuotaAfter,
				snapshot.FrozenQuotaAfter,
				snapshot.HistoryQuotaAfter,
			); err != nil {
				return fmt.Errorf("insert affiliate closed-debt offset ledger: %w", err)
			}
		}

		if transferred > 0 {
			if _, err = txClient.ExecContext(txCtx, `
INSERT INTO user_affiliate_ledger (
    user_id,
    action,
    amount,
    source_user_id,
    balance_after,
    aff_quota_after,
    aff_frozen_quota_after,
    aff_history_quota_after,
    created_at,
    updated_at
)
VALUES ($1, 'transfer', $2, NULL, $3, $4, $5, $6, NOW(), NOW())`,
				userID,
				transferred,
				snapshot.BalanceAfter,
				snapshot.AvailableQuotaAfter,
				snapshot.FrozenQuotaAfter,
				snapshot.HistoryQuotaAfter,
			); err != nil {
				return fmt.Errorf("insert affiliate transfer ledger: %w", err)
			}
		}

		return nil
	})
	if err != nil {
		return 0, 0, err
	}

	return transferred, newBalance, nil
}

func (r *affiliateRepository) ListInvitees(ctx context.Context, inviterID int64, limit int) ([]service.AffiliateInvitee, error) {
	if limit <= 0 {
		limit = 100
	}
	client := clientFromContext(ctx, r.client)
	rows, err := client.QueryContext(ctx, `
SELECT ua.user_id,
       COALESCE(u.email, ''),
       COALESCE(u.username, ''),
       ua.created_at,
       COALESCE(SUM(ual.amount), 0)::double precision AS total_rebate
FROM user_affiliates ua
LEFT JOIN users u ON u.id = ua.user_id
LEFT JOIN user_affiliate_ledger ual
       ON ual.user_id = $1
      AND ual.source_user_id = ua.user_id
      AND ual.action = 'accrue'
WHERE ua.inviter_id = $1
GROUP BY ua.user_id, u.email, u.username, ua.created_at
ORDER BY ua.created_at DESC, ua.user_id DESC
LIMIT $2`, inviterID, limit)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	invitees := make([]service.AffiliateInvitee, 0)
	for rows.Next() {
		var item service.AffiliateInvitee
		var createdAt time.Time
		if err := rows.Scan(&item.UserID, &item.Email, &item.Username, &createdAt, &item.TotalRebate); err != nil {
			return nil, err
		}
		item.CreatedAt = &createdAt
		invitees = append(invitees, item)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return invitees, nil
}

func (r *affiliateRepository) ListAffiliateInviteRecords(ctx context.Context, filter service.AffiliateRecordFilter) ([]service.AffiliateInviteRecord, int64, error) {
	client := clientFromContext(ctx, r.client)
	if client == nil {
		return nil, 0, errors.New("affiliate repository is not initialized")
	}
	where, args := buildAffiliateRecordWhere(filter, "ua.created_at", []string{
		"inviter.email", "inviter.username", "invitee.email", "invitee.username",
		"ua.inviter_id::text", "ua.user_id::text", "inviter_aff.aff_code", "ua.invited_via_code",
	})

	countSQL := `
SELECT COUNT(*)
FROM user_affiliates ua
JOIN users invitee ON invitee.id = ua.user_id
JOIN users inviter ON inviter.id = ua.inviter_id
JOIN user_affiliates inviter_aff ON inviter_aff.user_id = ua.inviter_id
` + where
	countArgs := append([]any(nil), args...)

	orderBy := buildAffiliateRecordOrderBy(filter, map[string]string{
		"inviter":      "inviter.email",
		"invitee":      "invitee.email",
		"aff_code":     "COALESCE(NULLIF(ua.invited_via_code, ''), inviter_aff.aff_code)",
		"total_rebate": "total_rebate",
		"created_at":   "ua.created_at",
	}, "ua.created_at", "ua.user_id")
	listArgs := append(append([]any(nil), args...), filter.PageSize, (filter.Page-1)*filter.PageSize)
	listSQL := `
SELECT ua.inviter_id,
       COALESCE(inviter.email, ''),
       COALESCE(inviter.username, ''),
       ua.user_id,
       COALESCE(invitee.email, ''),
       COALESCE(invitee.username, ''),
       COALESCE(NULLIF(ua.invited_via_code, ''), inviter_aff.aff_code, ''),
       COALESCE(SUM(ual.amount), 0)::double precision AS total_rebate,
       ua.created_at
FROM user_affiliates ua
JOIN users invitee ON invitee.id = ua.user_id
JOIN users inviter ON inviter.id = ua.inviter_id
JOIN user_affiliates inviter_aff ON inviter_aff.user_id = ua.inviter_id
LEFT JOIN user_affiliate_ledger ual
       ON ual.user_id = ua.inviter_id
      AND ual.source_user_id = ua.user_id
      AND ual.action = 'accrue'
` + where + `
GROUP BY ua.inviter_id, inviter.email, inviter.username, ua.user_id, invitee.email, invitee.username, ua.invited_via_code, inviter_aff.aff_code, ua.created_at
` + orderBy + `
LIMIT $` + fmt.Sprint(len(listArgs)-1) + ` OFFSET $` + fmt.Sprint(len(listArgs))

	fetchRows := func(qctx context.Context) ([]service.AffiliateInviteRecord, error) {
		rows, err := client.QueryContext(qctx, listSQL, listArgs...)
		if err != nil {
			return nil, err
		}
		defer func() { _ = rows.Close() }()

		items := make([]service.AffiliateInviteRecord, 0)
		for rows.Next() {
			var item service.AffiliateInviteRecord
			if err := rows.Scan(
				&item.InviterID,
				&item.InviterEmail,
				&item.InviterUsername,
				&item.InviteeID,
				&item.InviteeEmail,
				&item.InviteeUsername,
				&item.AffCode,
				&item.TotalRebate,
				&item.CreatedAt,
			); err != nil {
				return nil, err
			}
			items = append(items, item)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return items, nil
	}

	var (
		total int64
		items []service.AffiliateInviteRecord
		err   error
	)
	if !canParallelizeEntQueryClient(ctx, client) {
		total, err = queryAffiliateRecordCount(ctx, client, countSQL, countArgs...)
		if err != nil {
			return nil, 0, err
		}
		items, err = fetchRows(ctx)
		if err != nil {
			return nil, 0, err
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
		if err = g.Wait(); err != nil {
			return nil, 0, err
		}
	}
	return items, total, nil
}

func (r *affiliateRepository) ListAffiliateRebateRecords(ctx context.Context, filter service.AffiliateRecordFilter) ([]service.AffiliateRebateRecord, int64, error) {
	client := clientFromContext(ctx, r.client)
	if client == nil {
		return nil, 0, errors.New("affiliate repository is not initialized")
	}

	cutoff := time.Now().UTC()
	clauses := make([]string, 0, 8)
	args := []any{cutoff}
	if filter.Action == "" {
		clauses = append(clauses, "ual.action IN ('accrue', 'refund_reversal')")
	}
	clauses, args = appendAffiliateLedgerConditions(clauses, args, affiliateLedgerWhereOpts{
		Action:       filter.Action,
		SourceType:   filter.SourceType,
		Status:       filter.Status,
		StartAt:      filter.StartAt,
		EndAt:        filter.EndAt,
		EndExclusive: filter.EndExclusive,
		Search:       filter.Search,
		SearchColumns: []string{
			"inviter.email", "inviter.username", "invitee.email", "invitee.username",
			"po.id::text", "po.out_trade_no", "po.payment_type", "po.status",
		},
	})

	baseJoin := `
FROM user_affiliate_ledger ual
CROSS JOIN (SELECT $1::timestamptz AS cutoff) ref
LEFT JOIN payment_orders po ON po.id = ual.source_order_id
LEFT JOIN users invitee ON invitee.id = ual.source_user_id
LEFT JOIN users inviter ON inviter.id = ual.user_id` +
		affiliateLedgerSofrLateralJoinSQL +
		affiliateLedgerAdminAuditLateralJoinSQL +
		affiliateLedgerOrderReversalLateralJoinSQL + `
WHERE ` + strings.Join(clauses, " AND ")

	countSQL := "SELECT COUNT(*) " + baseJoin
	countArgs := append([]any(nil), args...)

	orderBy := buildAffiliateSortOrderBy(filter.SortBy, filter.SortDesc, map[string]string{
		"order":                       "po.id",
		"inviter":                     "inviter.email",
		"invitee":                     "invitee.email",
		"order_amount":                "COALESCE(po.amount, sofr.principal_amount, adm_pal.principal_amount, 0)",
		"pay_amount":                  "COALESCE(po.pay_amount, 0)",
		"rebate_amount":               "ual.amount",
		"payment_type":                "po.payment_type",
		"order_status":                "po.status",
		"created_at":                  "ual.created_at",
		"frozen_until":                affiliateLedgerFrozenUntilSortExpr,
		"platform_amount":             affiliateLedgerPlatformAmountExpr,
		"subsite_owner_excess_amount": affiliateLedgerOwnerExcessExpr,
	}, "ual.created_at", "ual.id")
	listArgs := append(append([]any(nil), args...), filter.PageSize, (filter.Page-1)*filter.PageSize)
	listSQL := `
SELECT ual.id,
       ual.action,
       (` + affiliateLedgerSourceTypeExpr + `) AS source_type,
       (` + affiliateLedgerStatusExpr + `) AS status,
       ual.frozen_until,
       ual.subsite_id,
       (` + affiliateLedgerPlatformAmountExpr + `)::double precision AS platform_amount,
       (` + affiliateLedgerOwnerExcessExpr + `)::double precision AS subsite_owner_excess_amount,
       COALESCE(po.id, 0),
       COALESCE(po.out_trade_no, ''),
       ual.user_id,
       COALESCE(inviter.email, ''),
       COALESCE(inviter.username, ''),
       COALESCE(ual.source_user_id, 0),
       COALESCE(invitee.email, ''),
       COALESCE(invitee.username, ''),
       COALESCE(po.amount, sofr.principal_amount, adm_pal.principal_amount, 0)::double precision,
       COALESCE(po.pay_amount, 0)::double precision,
       ual.amount::double precision,
       COALESCE(po.payment_type, ''),
       COALESCE(po.status, ''),
       ual.created_at
` + baseJoin + `
` + orderBy + `
LIMIT $` + fmt.Sprint(len(listArgs)-1) + ` OFFSET $` + fmt.Sprint(len(listArgs))

	fetchRows := func(qctx context.Context) ([]service.AffiliateRebateRecord, error) {
		rows, err := client.QueryContext(qctx, listSQL, listArgs...)
		if err != nil {
			return nil, err
		}
		defer func() { _ = rows.Close() }()

		items := make([]service.AffiliateRebateRecord, 0)
		for rows.Next() {
			var (
				item        service.AffiliateRebateRecord
				frozenUntil sql.NullTime
				subsiteID   sql.NullInt64
			)
			if err := rows.Scan(
				&item.ID,
				&item.Action,
				&item.SourceType,
				&item.Status,
				&frozenUntil,
				&subsiteID,
				&item.PlatformAmount,
				&item.SubsiteOwnerExcessAmount,
				&item.OrderID,
				&item.OutTradeNo,
				&item.InviterID,
				&item.InviterEmail,
				&item.InviterUsername,
				&item.InviteeID,
				&item.InviteeEmail,
				&item.InviteeUsername,
				&item.OrderAmount,
				&item.PayAmount,
				&item.RebateAmount,
				&item.PaymentType,
				&item.OrderStatus,
				&item.CreatedAt,
			); err != nil {
				return nil, err
			}
			item.FrozenUntil = activeFrozenUntilPtr(item.Status, frozenUntil)
			item.SubsiteID = nullableInt64Ptr(subsiteID)
			item.PlatformAmount = roundAffiliateQuota(item.PlatformAmount)
			item.SubsiteOwnerExcessAmount = roundAffiliateQuota(item.SubsiteOwnerExcessAmount)
			item.OrderAmount = roundAffiliateQuota(item.OrderAmount)
			item.PayAmount = roundAffiliateQuota(item.PayAmount)
			item.RebateAmount = roundAffiliateQuota(item.RebateAmount)
			items = append(items, item)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return items, nil
	}

	var (
		total int64
		items []service.AffiliateRebateRecord
		err   error
	)
	if !canParallelizeEntQueryClient(ctx, client) {
		total, err = queryAffiliateRecordCount(ctx, client, countSQL, countArgs...)
		if err != nil {
			return nil, 0, err
		}
		items, err = fetchRows(ctx)
		if err != nil {
			return nil, 0, err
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
		if err = g.Wait(); err != nil {
			return nil, 0, err
		}
	}
	return items, total, nil
}

func (r *affiliateRepository) ListAffiliateTransferRecords(ctx context.Context, filter service.AffiliateRecordFilter) ([]service.AffiliateTransferRecord, int64, error) {
	client := clientFromContext(ctx, r.client)
	if client == nil {
		return nil, 0, errors.New("affiliate repository is not initialized")
	}
	where, args := buildAffiliateRecordWhere(filter, "ual.created_at", []string{
		"u.email", "u.username", "u.id::text",
	})
	baseJoin := `
FROM user_affiliate_ledger ual
JOIN users u ON u.id = ual.user_id
WHERE ual.action = 'transfer'`
	if where != "" {
		where = strings.Replace(where, "WHERE ", " AND ", 1)
	}

	countSQL := "SELECT COUNT(*) " + baseJoin + where
	countArgs := append([]any(nil), args...)

	orderBy := buildAffiliateRecordOrderBy(filter, map[string]string{
		"user":                  "u.email",
		"amount":                "ual.amount",
		"balance_after":         "ual.balance_after",
		"available_quota_after": "ual.aff_quota_after",
		"frozen_quota_after":    "ual.aff_frozen_quota_after",
		"history_quota_after":   "ual.aff_history_quota_after",
		"created_at":            "ual.created_at",
	}, "ual.created_at", "ual.id")
	listArgs := append(append([]any(nil), args...), filter.PageSize, (filter.Page-1)*filter.PageSize)
	listSQL := `
SELECT ual.id,
       ual.user_id,
       COALESCE(u.email, ''),
       COALESCE(u.username, ''),
       ual.amount::double precision,
       ual.balance_after::double precision,
       ual.aff_quota_after::double precision,
       ual.aff_frozen_quota_after::double precision,
       ual.aff_history_quota_after::double precision,
       ual.created_at
` + baseJoin + where + `
` + orderBy + `
LIMIT $` + fmt.Sprint(len(listArgs)-1) + ` OFFSET $` + fmt.Sprint(len(listArgs))

	fetchRows := func(qctx context.Context) ([]service.AffiliateTransferRecord, error) {
		rows, err := client.QueryContext(qctx, listSQL, listArgs...)
		if err != nil {
			return nil, err
		}
		defer func() { _ = rows.Close() }()

		items := make([]service.AffiliateTransferRecord, 0)
		for rows.Next() {
			var item service.AffiliateTransferRecord
			var balanceAfter sql.NullFloat64
			var availableQuotaAfter sql.NullFloat64
			var frozenQuotaAfter sql.NullFloat64
			var historyQuotaAfter sql.NullFloat64
			if err := rows.Scan(
				&item.LedgerID,
				&item.UserID,
				&item.UserEmail,
				&item.Username,
				&item.Amount,
				&balanceAfter,
				&availableQuotaAfter,
				&frozenQuotaAfter,
				&historyQuotaAfter,
				&item.CreatedAt,
			); err != nil {
				return nil, err
			}
			item.BalanceAfter = nullableFloat64Ptr(balanceAfter)
			item.AvailableQuotaAfter = nullableFloat64Ptr(availableQuotaAfter)
			item.FrozenQuotaAfter = nullableFloat64Ptr(frozenQuotaAfter)
			item.HistoryQuotaAfter = nullableFloat64Ptr(historyQuotaAfter)
			item.SnapshotAvailable = balanceAfter.Valid &&
				availableQuotaAfter.Valid &&
				frozenQuotaAfter.Valid &&
				historyQuotaAfter.Valid
			items = append(items, item)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return items, nil
	}

	var (
		total int64
		items []service.AffiliateTransferRecord
		err   error
	)
	if !canParallelizeEntQueryClient(ctx, client) {
		total, err = queryAffiliateRecordCount(ctx, client, countSQL, countArgs...)
		if err != nil {
			return nil, 0, err
		}
		items, err = fetchRows(ctx)
		if err != nil {
			return nil, 0, err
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
		if err = g.Wait(); err != nil {
			return nil, 0, err
		}
	}
	return items, total, nil
}

func (r *affiliateRepository) GetAffiliateUserOverview(ctx context.Context, userID int64) (*service.AffiliateUserOverview, error) {
	if userID <= 0 {
		return nil, service.ErrUserNotFound
	}
	client := clientFromContext(ctx, r.client)
	rows, err := client.QueryContext(ctx, affiliateUserOverviewSQL, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, service.ErrUserNotFound
	}

	var overview service.AffiliateUserOverview
	var customRate float64
	var hasCustomRate bool
	if err := rows.Scan(
		&overview.UserID,
		&overview.Email,
		&overview.Username,
		&overview.AffCode,
		&customRate,
		&hasCustomRate,
		&overview.InvitedCount,
		&overview.RebatedInviteeCount,
		&overview.AvailableQuota,
		&overview.HistoryQuota,
	); err != nil {
		return nil, err
	}
	if hasCustomRate {
		overview.RebateRatePercent = customRate
		overview.RebateRateCustom = true
	}
	return &overview, rows.Err()
}

func buildAffiliateRecordWhere(filter service.AffiliateRecordFilter, timeColumn string, searchColumns []string) (string, []any) {
	clauses := make([]string, 0, 3)
	args := make([]any, 0, 3)
	if filter.StartAt != nil {
		args = append(args, *filter.StartAt)
		clauses = append(clauses, fmt.Sprintf("%s >= $%d", timeColumn, len(args)))
	}
	if filter.EndAt != nil {
		args = append(args, *filter.EndAt)
		op := "<="
		if filter.EndExclusive {
			op = "<"
		}
		clauses = append(clauses, fmt.Sprintf("%s %s $%d", timeColumn, op, len(args)))
	}
	search := strings.TrimSpace(filter.Search)
	if search != "" && len(searchColumns) > 0 {
		args = append(args, "%"+strings.ToLower(search)+"%")
		parts := make([]string, 0, len(searchColumns))
		for _, col := range searchColumns {
			parts = append(parts, fmt.Sprintf("LOWER(%s) LIKE $%d", col, len(args)))
		}
		clauses = append(clauses, "("+strings.Join(parts, " OR ")+")")
	}
	if len(clauses) == 0 {
		return "", args
	}
	return "WHERE " + strings.Join(clauses, " AND "), args
}

func buildAffiliateRecordOrderBy(filter service.AffiliateRecordFilter, sortColumns map[string]string, fallbackColumn, tieBreakerColumn string) string {
	return buildAffiliateSortOrderBy(filter.SortBy, filter.SortDesc, sortColumns, fallbackColumn, tieBreakerColumn)
}

func queryAffiliateRecordCount(ctx context.Context, client affiliateQueryExecer, query string, args ...any) (int64, error) {
	rows, err := client.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return 0, rows.Err()
	}
	var total int64
	if err := rows.Scan(&total); err != nil {
		return 0, err
	}
	return total, rows.Err()
}

func (r *affiliateRepository) withTx(ctx context.Context, fn func(txCtx context.Context, txClient *dbent.Client) error) error {
	if tx := dbent.TxFromContext(ctx); tx != nil {
		return fn(ctx, tx.Client())
	}

	tx, err := r.client.Tx(ctx)
	if err != nil {
		return fmt.Errorf("begin affiliate transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	txCtx := dbent.NewTxContext(ctx, tx)
	if err := fn(txCtx, tx.Client()); err != nil {
		return err
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("commit affiliate transaction: %w", err)
	}
	return nil
}

func ensureUserAffiliateWithClient(ctx context.Context, client affiliateQueryExecer, userID int64) (*service.AffiliateSummary, error) {
	summary, err := queryAffiliateByUserID(ctx, client, userID)
	if err == nil {
		return summary, nil
	}
	if !errors.Is(err, service.ErrAffiliateProfileNotFound) {
		return nil, err
	}

	for i := 0; i < affiliateCodeMaxAttempts; i++ {
		code, codeErr := generateAffiliateCode()
		if codeErr != nil {
			return nil, codeErr
		}
		if err := lockAffiliateCode(ctx, client, code); err != nil {
			return nil, err
		}
		taken, takenErr := affiliateCodeTaken(ctx, client, code)
		if takenErr != nil {
			return nil, takenErr
		}
		if taken {
			continue
		}
		_, insertErr := client.ExecContext(ctx, `
INSERT INTO user_affiliates (user_id, aff_code, created_at, updated_at)
VALUES ($1, $2, NOW(), NOW())
ON CONFLICT (user_id) DO NOTHING`, userID, code)
		if insertErr == nil {
			break
		}
		if isAffiliateUniqueViolation(insertErr) {
			continue
		}
		return nil, insertErr
	}

	return queryAffiliateByUserID(ctx, client, userID)
}

func queryAffiliateByUserID(ctx context.Context, client affiliateQueryExecer, userID int64) (*service.AffiliateSummary, error) {
	rows, err := client.QueryContext(ctx, `
SELECT user_id,
       aff_code,
       aff_code_custom,
       aff_rebate_rate_percent,
       inviter_id,
       aff_count,
       aff_quota::double precision,
       aff_frozen_quota::double precision,
       aff_history_quota::double precision,
       COALESCE(aff_pending_withdrawal, 0)::double precision,
       COALESCE(aff_total_withdrawn, 0)::double precision,
       created_at,
       updated_at
FROM user_affiliates
WHERE user_id = $1`, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, service.ErrAffiliateProfileNotFound
	}

	var out service.AffiliateSummary
	var inviterID sql.NullInt64
	var rebateRate sql.NullFloat64
	if err := rows.Scan(
		&out.UserID,
		&out.AffCode,
		&out.AffCodeCustom,
		&rebateRate,
		&inviterID,
		&out.AffCount,
		&out.AffQuota,
		&out.AffFrozenQuota,
		&out.AffHistoryQuota,
		&out.AffPendingWithdrawal,
		&out.AffTotalWithdrawn,
		&out.CreatedAt,
		&out.UpdatedAt,
	); err != nil {
		return nil, err
	}
	if inviterID.Valid {
		out.InviterID = &inviterID.Int64
	}
	if rebateRate.Valid {
		v := rebateRate.Float64
		out.AffRebateRatePercent = &v
	}
	return &out, nil
}

func queryAffiliateByCode(ctx context.Context, client affiliateQueryExecer, code string) (*service.AffiliateSummary, error) {
	// 邀请码有两个来源：user_affiliates.aff_code（默认码）与
	// user_affiliate_codes.code（用户/管理员额外创建的自定义码）。
	// 两者共用一个命名空间，因此这里一次 UNION 查询，命中任意一个都算有效邀请。
	// 自定义码归因到 user_affiliate_codes.user_id，返佣仍落在该用户的 inviter_id 上。
	rows, err := client.QueryContext(ctx, `
SELECT user_id,
       aff_code,
       aff_code_custom,
       aff_rebate_rate_percent,
       inviter_id,
       aff_count,
       aff_quota::double precision,
       aff_frozen_quota::double precision,
       aff_history_quota::double precision,
       COALESCE(aff_pending_withdrawal, 0)::double precision,
       COALESCE(aff_total_withdrawn, 0)::double precision,
       created_at,
       updated_at
FROM (
    SELECT user_id, aff_code, aff_code_custom, aff_rebate_rate_percent, inviter_id,
           aff_count, aff_quota, aff_frozen_quota, aff_history_quota,
           aff_pending_withdrawal, aff_total_withdrawn, created_at, updated_at,
           1 AS source_rank
    FROM user_affiliates
    WHERE aff_code = $1
    UNION ALL
    SELECT ua.user_id, $1 AS aff_code, TRUE AS aff_code_custom, ua.aff_rebate_rate_percent, ua.inviter_id,
           ua.aff_count, ua.aff_quota, ua.aff_frozen_quota, ua.aff_history_quota,
           ua.aff_pending_withdrawal, ua.aff_total_withdrawn, ua.created_at, ua.updated_at,
           2 AS source_rank
    FROM user_affiliate_codes uac
    JOIN user_affiliates ua ON ua.user_id = uac.user_id
    WHERE uac.code = $1
) AS matched
ORDER BY source_rank ASC
LIMIT 1`, service.NormalizeAffiliateCode(code))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, service.ErrAffiliateProfileNotFound
	}

	var out service.AffiliateSummary
	var inviterID sql.NullInt64
	var rebateRate sql.NullFloat64
	if err := rows.Scan(
		&out.UserID,
		&out.AffCode,
		&out.AffCodeCustom,
		&rebateRate,
		&inviterID,
		&out.AffCount,
		&out.AffQuota,
		&out.AffFrozenQuota,
		&out.AffHistoryQuota,
		&out.AffPendingWithdrawal,
		&out.AffTotalWithdrawn,
		&out.CreatedAt,
		&out.UpdatedAt,
	); err != nil {
		return nil, err
	}
	if inviterID.Valid {
		out.InviterID = &inviterID.Int64
	}
	if rebateRate.Valid {
		v := rebateRate.Float64
		out.AffRebateRatePercent = &v
	}
	return &out, nil
}

func queryUserBalance(ctx context.Context, client affiliateQueryExecer, userID int64) (float64, error) {
	rows, err := client.QueryContext(ctx,
		"SELECT balance::double precision FROM users WHERE id = $1 LIMIT 1",
		userID,
	)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return 0, err
		}
		return 0, service.ErrUserNotFound
	}
	var balance float64
	if err := rows.Scan(&balance); err != nil {
		return 0, err
	}
	return balance, nil
}

type affiliateTransferSnapshot struct {
	BalanceAfter        float64
	AvailableQuotaAfter float64
	FrozenQuotaAfter    float64
	HistoryQuotaAfter   float64
}

func queryAffiliateTransferSnapshot(ctx context.Context, client affiliateQueryExecer, userID int64) (*affiliateTransferSnapshot, error) {
	rows, err := client.QueryContext(ctx, `
SELECT u.balance::double precision,
       ua.aff_quota::double precision,
       ua.aff_frozen_quota::double precision,
       ua.aff_history_quota::double precision
FROM users u
JOIN user_affiliates ua ON ua.user_id = u.id
WHERE u.id = $1
LIMIT 1`, userID)
	if err != nil {
		return nil, fmt.Errorf("query affiliate transfer snapshot: %w", err)
	}
	defer func() { _ = rows.Close() }()

	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return nil, service.ErrUserNotFound
	}

	var snapshot affiliateTransferSnapshot
	if err := rows.Scan(
		&snapshot.BalanceAfter,
		&snapshot.AvailableQuotaAfter,
		&snapshot.FrozenQuotaAfter,
		&snapshot.HistoryQuotaAfter,
	); err != nil {
		return nil, err
	}
	return &snapshot, rows.Err()
}

func nullableFloat64Ptr(v sql.NullFloat64) *float64 {
	if !v.Valid {
		return nil
	}
	return &v.Float64
}

func generateAffiliateCode() (string, error) {
	buf := make([]byte, affiliateCodeLength)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate affiliate code: %w", err)
	}
	for i := range buf {
		buf[i] = affiliateCodeCharset[int(buf[i])%len(affiliateCodeCharset)]
	}
	return string(buf), nil
}

func isAffiliateUniqueViolation(err error) bool {
	var pqErr *pq.Error
	if errors.As(err, &pqErr) {
		return string(pqErr.Code) == "23505"
	}
	return false
}

// UpdateUserAffCode 改写用户的邀请码（自定义专属邀请码）。
// 唯一性冲突返回 ErrAffiliateCodeTaken。
func (r *affiliateRepository) UpdateUserAffCode(ctx context.Context, userID int64, newCode string) error {
	if userID <= 0 {
		return service.ErrUserNotFound
	}
	code := strings.ToUpper(strings.TrimSpace(newCode))
	if code == "" {
		return service.ErrAffiliateCodeInvalid
	}

	return r.withTx(ctx, func(txCtx context.Context, txClient *dbent.Client) error {
		if _, err := ensureUserAffiliateWithClient(txCtx, txClient, userID); err != nil {
			return err
		}
		if err := lockAffiliateUser(txCtx, txClient, userID); err != nil {
			return err
		}
		if err := lockAffiliateCode(txCtx, txClient, code); err != nil {
			return err
		}
		taken, err := affiliateCodeTakenByOther(txCtx, txClient, userID, code)
		if err != nil {
			return err
		}
		if taken {
			return service.ErrAffiliateCodeTaken
		}
		res, err := txClient.ExecContext(txCtx, `
UPDATE user_affiliates
SET aff_code = $1,
    aff_code_custom = true,
    updated_at = NOW()
WHERE user_id = $2`, code, userID)
		if err != nil {
			if isAffiliateUniqueViolation(err) {
				return service.ErrAffiliateCodeTaken
			}
			return fmt.Errorf("update aff_code: %w", err)
		}
		affected, _ := res.RowsAffected()
		if affected == 0 {
			return service.ErrUserNotFound
		}
		return nil
	})
}

// UpdateUserSettings applies the optional code/rate changes in one database
// transaction. Validation is performed by the service before this method.
func (r *affiliateRepository) UpdateUserSettings(ctx context.Context, userID int64, affCode *string, ratePercent *float64, clearRate bool) error {
	if userID <= 0 {
		return service.ErrUserNotFound
	}
	return r.withTx(ctx, func(txCtx context.Context, txClient *dbent.Client) error {
		if _, err := ensureUserAffiliateWithClient(txCtx, txClient, userID); err != nil {
			return err
		}
		if affCode != nil {
			if err := lockAffiliateUser(txCtx, txClient, userID); err != nil {
				return err
			}
			if err := lockAffiliateCode(txCtx, txClient, *affCode); err != nil {
				return err
			}
			taken, err := affiliateCodeTakenByOther(txCtx, txClient, userID, *affCode)
			if err != nil {
				return err
			}
			if taken {
				return service.ErrAffiliateCodeTaken
			}
			res, err := txClient.ExecContext(txCtx, `
UPDATE user_affiliates
SET aff_code = $1,
    aff_code_custom = true,
    updated_at = NOW()
WHERE user_id = $2`, *affCode, userID)
			if err != nil {
				if isAffiliateUniqueViolation(err) {
					return service.ErrAffiliateCodeTaken
				}
				return fmt.Errorf("update aff_code: %w", err)
			}
			if affected, _ := res.RowsAffected(); affected == 0 {
				return service.ErrUserNotFound
			}
		}
		if clearRate || ratePercent != nil {
			res, err := txClient.ExecContext(txCtx, `
UPDATE user_affiliates
SET aff_rebate_rate_percent = $1,
    updated_at = NOW()
WHERE user_id = $2`, nullableArg(ratePercent), userID)
			if err != nil {
				return fmt.Errorf("set aff_rebate_rate_percent: %w", err)
			}
			if affected, _ := res.RowsAffected(); affected == 0 {
				return service.ErrUserNotFound
			}
		}
		return nil
	})
}

// regenerateAffiliateCode replaces aff_code with a fresh system code inside an
// existing transaction, retrying on unique collisions. clearRate also drops the
// exclusive rebate rate. op labels any returned error.
func regenerateAffiliateCode(ctx context.Context, txClient *dbent.Client, userID int64, clearRate bool, op string) (string, error) {
	query := `
UPDATE user_affiliates
SET aff_code = $1,
    aff_code_custom = false,
    updated_at = NOW()
WHERE user_id = $2`
	if clearRate {
		query = `
UPDATE user_affiliates
SET aff_code = $1,
    aff_code_custom = false,
    aff_rebate_rate_percent = NULL,
    updated_at = NOW()
WHERE user_id = $2`
	}
	if err := lockAffiliateUser(ctx, txClient, userID); err != nil {
		return "", err
	}
	for i := 0; i < affiliateCodeMaxAttempts; i++ {
		candidate, err := generateAffiliateCode()
		if err != nil {
			return "", err
		}
		if err := lockAffiliateCode(ctx, txClient, candidate); err != nil {
			return "", err
		}
		taken, err := affiliateCodeTaken(ctx, txClient, candidate)
		if err != nil {
			return "", err
		}
		if taken {
			continue
		}
		res, err := txClient.ExecContext(ctx, query, candidate, userID)
		if err != nil {
			if isAffiliateUniqueViolation(err) {
				continue
			}
			return "", fmt.Errorf("%s: %w", op, err)
		}
		if affected, _ := res.RowsAffected(); affected == 0 {
			return "", service.ErrUserNotFound
		}
		return candidate, nil
	}
	return "", fmt.Errorf("%s: exhausted attempts", op)
}

// ClearUserSettings clears both admin overrides in one transaction.
func (r *affiliateRepository) ClearUserSettings(ctx context.Context, userID int64) error {
	if userID <= 0 {
		return service.ErrUserNotFound
	}
	return r.withTx(ctx, func(txCtx context.Context, txClient *dbent.Client) error {
		if _, err := ensureUserAffiliateWithClient(txCtx, txClient, userID); err != nil {
			return err
		}
		_, err := regenerateAffiliateCode(txCtx, txClient, userID, true, "clear affiliate settings")
		return err
	})
}

// ResetUserAffCode 把 aff_code 还原为系统随机码，并清除 aff_code_custom 标记。
func (r *affiliateRepository) ResetUserAffCode(ctx context.Context, userID int64) (string, error) {
	if userID <= 0 {
		return "", service.ErrUserNotFound
	}
	var newCode string
	err := r.withTx(ctx, func(txCtx context.Context, txClient *dbent.Client) error {
		if _, err := ensureUserAffiliateWithClient(txCtx, txClient, userID); err != nil {
			return err
		}
		code, err := regenerateAffiliateCode(txCtx, txClient, userID, false, "reset aff_code")
		if err != nil {
			return err
		}
		newCode = code
		return nil
	})
	if err != nil {
		return "", err
	}
	return newCode, nil
}

// SetUserRebateRate 设置或清除用户专属返利比例。ratePercent==nil 表示清除（沿用全局）。
func (r *affiliateRepository) SetUserRebateRate(ctx context.Context, userID int64, ratePercent *float64) error {
	if userID <= 0 {
		return service.ErrUserNotFound
	}
	return r.withTx(ctx, func(txCtx context.Context, txClient *dbent.Client) error {
		if _, err := ensureUserAffiliateWithClient(txCtx, txClient, userID); err != nil {
			return err
		}
		// nullableArg lets us use a single UPDATE for both "set value" and
		// "clear" cases — database/sql converts nil interface{} to SQL NULL.
		res, err := txClient.ExecContext(txCtx, `
UPDATE user_affiliates
SET aff_rebate_rate_percent = $1,
    updated_at = NOW()
WHERE user_id = $2`, nullableArg(ratePercent), userID)
		if err != nil {
			return fmt.Errorf("set aff_rebate_rate_percent: %w", err)
		}
		affected, _ := res.RowsAffected()
		if affected == 0 {
			return service.ErrUserNotFound
		}
		return nil
	})
}

// BatchSetUserRebateRate 批量为多个用户设置专属比例（nil 清除）。
func (r *affiliateRepository) BatchSetUserRebateRate(ctx context.Context, userIDs []int64, ratePercent *float64) error {
	_, err := r.BatchSetUserRebateRateCount(ctx, userIDs, ratePercent)
	return err
}

// BatchSetUserRebateRateCount returns the number of rows updated by the
// database, rather than the number of IDs supplied by the caller.
func (r *affiliateRepository) BatchSetUserRebateRateCount(ctx context.Context, userIDs []int64, ratePercent *float64) (int, error) {
	if len(userIDs) == 0 {
		return 0, nil
	}
	seen := make(map[int64]struct{}, len(userIDs))
	cleaned := make([]int64, 0, len(userIDs))
	for _, uid := range userIDs {
		if uid <= 0 {
			continue
		}
		if _, ok := seen[uid]; ok {
			continue
		}
		seen[uid] = struct{}{}
		cleaned = append(cleaned, uid)
	}
	if len(cleaned) == 0 {
		return 0, nil
	}
	updated := 0
	err := r.withTx(ctx, func(txCtx context.Context, txClient *dbent.Client) error {
		for _, uid := range cleaned {
			if _, err := ensureUserAffiliateWithClient(txCtx, txClient, uid); err != nil {
				return err
			}
		}
		res, err := txClient.ExecContext(txCtx, `
UPDATE user_affiliates
SET aff_rebate_rate_percent = $1,
    updated_at = NOW()
WHERE user_id = ANY($2)`, nullableArg(ratePercent), pq.Array(cleaned))
		if err != nil {
			return fmt.Errorf("batch set aff_rebate_rate_percent: %w", err)
		}
		if affected, err := res.RowsAffected(); err == nil {
			updated = int(affected)
		}
		return nil
	})
	return updated, err
}

// nullableArg unwraps a *float64 into an interface{} suitable for SQL parameter
// binding: nil pointer → SQL NULL, non-nil → the float value.
func nullableArg(v *float64) any {
	if v == nil {
		return nil
	}
	return *v
}

func nullableInt64Arg(v *int64) any {
	if v == nil {
		return nil
	}
	return *v
}

// ListUsersWithCustomSettings 列出有专属配置（自定义码或专属比例）的用户。
//
// 单一查询同时处理"无搜索"与"按邮箱/用户名模糊搜索"：
// 空 search 时拼接出的 LIKE 模式为 "%%"，匹配所有行；非空时按 ILIKE 子串匹配。
// 这避免了为两种情况维护两份 SQL 模板。
func (r *affiliateRepository) ListUsersWithCustomSettings(ctx context.Context, filter service.AffiliateAdminFilter) ([]service.AffiliateAdminEntry, int64, error) {
	page := filter.Page
	if page < 1 {
		page = 1
	}
	pageSize := filter.PageSize
	if pageSize <= 0 || pageSize > 200 {
		pageSize = 20
	}
	offset := (page - 1) * pageSize
	search := strings.TrimSpace(filter.Search)

	baseFrom := `
FROM user_affiliates ua
JOIN users u ON u.id = ua.user_id
WHERE (ua.aff_code_custom = true OR ua.aff_rebate_rate_percent IS NOT NULL)`
	var countArgs []any
	orderBy := "ua.updated_at DESC, ua.user_id DESC"
	if search != "" {
		if parsedID, ok := parsePositiveSearchID(search); ok {
			baseFrom += `
  AND (u.id = $2 OR u.email ILIKE $1 OR u.username ILIKE $1)`
			countArgs = []any{"%" + search + "%", parsedID}
			orderBy = "(u.id = $2) DESC, ua.updated_at DESC, ua.user_id DESC"
		} else {
			baseFrom += `
  AND (u.email ILIKE $1 OR u.username ILIKE $1)`
			countArgs = []any{"%" + search + "%"}
		}
	}

	client := clientFromContext(ctx, r.client)
	if client == nil {
		return nil, 0, errors.New("affiliate repository is not initialized")
	}

	listArgs := append(append([]any(nil), countArgs...), pageSize, offset)
	listQuery := `
SELECT ua.user_id,
       COALESCE(u.email, ''),
       COALESCE(u.username, ''),
       ua.aff_code,
       ua.aff_code_custom,
       ua.aff_rebate_rate_percent,
       ua.aff_count` + baseFrom + fmt.Sprintf(`
ORDER BY %s
LIMIT $%d OFFSET $%d`, orderBy, len(listArgs)-1, len(listArgs))

	fetchRows := func(qctx context.Context) ([]service.AffiliateAdminEntry, error) {
		rows, err := client.QueryContext(qctx, listQuery, listArgs...)
		if err != nil {
			return nil, fmt.Errorf("list affiliate admin entries: %w", err)
		}
		defer func() { _ = rows.Close() }()

		entries := make([]service.AffiliateAdminEntry, 0)
		for rows.Next() {
			var e service.AffiliateAdminEntry
			var rebate sql.NullFloat64
			if err := rows.Scan(&e.UserID, &e.Email, &e.Username, &e.AffCode,
				&e.AffCodeCustom, &rebate, &e.AffCount); err != nil {
				return nil, err
			}
			if rebate.Valid {
				v := rebate.Float64
				e.AffRebateRatePercent = &v
			}
			entries = append(entries, e)
		}
		if err := rows.Err(); err != nil {
			return nil, err
		}
		return entries, nil
	}

	var (
		total   int64
		entries []service.AffiliateAdminEntry
		err     error
	)
	if !canParallelizeEntQueryClient(ctx, client) {
		total, err = scanInt64(ctx, client, "SELECT COUNT(*)"+baseFrom, countArgs...)
		if err != nil {
			return nil, 0, fmt.Errorf("count affiliate admin entries: %w", err)
		}
		entries, err = fetchRows(ctx)
		if err != nil {
			return nil, 0, err
		}
	} else {
		g, gctx := errgroup.WithContext(ctx)
		g.Go(func() error {
			var countErr error
			total, countErr = scanInt64(gctx, client, "SELECT COUNT(*)"+baseFrom, countArgs...)
			if countErr != nil {
				return fmt.Errorf("count affiliate admin entries: %w", countErr)
			}
			return nil
		})
		g.Go(func() error {
			var listErr error
			entries, listErr = fetchRows(gctx)
			return listErr
		})
		if err = g.Wait(); err != nil {
			return nil, 0, err
		}
	}
	return entries, total, nil
}

// scanInt64 runs a query expected to return a single int64 column (e.g. COUNT).
func scanInt64(ctx context.Context, client affiliateQueryExecer, query string, args ...any) (int64, error) {
	rows, err := client.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return 0, err
		}
		return 0, nil
	}
	var v int64
	if err := rows.Scan(&v); err != nil {
		return 0, err
	}
	return v, nil
}

// ---------------------------------------------------------------------------
// 用户自定义邀请码（user_affiliate_codes）
//
// 约定：
//   * 每个用户最多 MaxUserAffiliateCodes 个自定义码（默认码在 user_affiliates 里，不占额度）；
//   * code 在「user_affiliates.aff_code ∪ user_affiliate_codes.code」并集内全局唯一；
//   * 所有 SQL 一律参数化（$1/$2...），不拼字符串，杜绝注入。
// ---------------------------------------------------------------------------

// lockAffiliateUser 锁住该用户的默认码行，串行化这个用户的写码。
func lockAffiliateUser(ctx context.Context, client affiliateQueryExecer, userID int64) error {
	rows, err := client.QueryContext(ctx, `SELECT user_id FROM user_affiliates WHERE user_id = $1 FOR UPDATE`, userID)
	if err != nil {
		return fmt.Errorf("lock affiliate user: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return err
		}
		return service.ErrAffiliateProfileNotFound
	}
	return rows.Err()
}

// lockAffiliateCode 用事务级咨询锁挡住「同一个码同时写进两张表」。
func lockAffiliateCode(ctx context.Context, client affiliateQueryExecer, code string) error {
	rows, err := client.QueryContext(ctx, `SELECT pg_advisory_xact_lock(hashtext($1)::bigint)`, code)
	if err != nil {
		return fmt.Errorf("lock affiliate code: %w", err)
	}
	return rows.Close()
}

// affiliateCodeTaken 检查 code 是否已被占用（默认码表 + 自定义码表）。
func affiliateCodeTaken(ctx context.Context, client affiliateQueryExecer, code string) (bool, error) {
	rows, err := client.QueryContext(ctx, `
SELECT 1 FROM user_affiliates WHERE aff_code = $1
UNION ALL
SELECT 1 FROM user_affiliate_codes WHERE code = $1
LIMIT 1`, code)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	if rows.Next() {
		return true, rows.Err()
	}
	return false, rows.Err()
}

// affiliateCodeTakenByOther 改默认码时用：自己当前的默认码不算占用，自定义码表里有就算占用。
func affiliateCodeTakenByOther(ctx context.Context, client affiliateQueryExecer, userID int64, code string) (bool, error) {
	rows, err := client.QueryContext(ctx, `
SELECT 1 FROM user_affiliates WHERE aff_code = $1 AND user_id <> $2
UNION ALL
SELECT 1 FROM user_affiliate_codes WHERE code = $1
LIMIT 1`, code, userID)
	if err != nil {
		return false, err
	}
	defer func() { _ = rows.Close() }()
	if rows.Next() {
		return true, rows.Err()
	}
	return false, rows.Err()
}

// queryCountInt 读取单列计数。
func queryCountInt(ctx context.Context, client affiliateQueryExecer, query string, args ...any) (int, error) {
	rows, err := client.QueryContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		return 0, rows.Err()
	}
	var n int
	if err := rows.Scan(&n); err != nil {
		return 0, err
	}
	return n, rows.Err()
}

// ListUserAffiliateCodes 列出某用户的自定义邀请码（按创建时间排序）。
func (r *affiliateRepository) ListAffiliateCodeStats(ctx context.Context, userID int64) (map[string]service.AffiliateCodeStat, error) {
	client := clientFromContext(ctx, r.client)
	rows, err := client.QueryContext(ctx, `
SELECT code,
       COUNT(*)::int,
       COALESCE(SUM(rebate), 0)::double precision
FROM (
    SELECT COALESCE(NULLIF(BTRIM(invitee.invited_via_code), ''), inviter.aff_code) AS code,
           COALESCE(reb.amount, 0) AS rebate
    FROM user_affiliates invitee
    JOIN user_affiliates inviter ON inviter.user_id = invitee.inviter_id
    LEFT JOIN (
        SELECT source_user_id, SUM(amount) AS amount
        FROM user_affiliate_ledger
        WHERE user_id = $1
          AND action = 'accrue'
          AND source_user_id IS NOT NULL
        GROUP BY source_user_id
    ) reb ON reb.source_user_id = invitee.user_id
    WHERE invitee.inviter_id = $1
) grouped
GROUP BY code`, userID)
	if err != nil {
		return nil, fmt.Errorf("list affiliate code stats: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make(map[string]service.AffiliateCodeStat)
	for rows.Next() {
		var code sql.NullString
		var stat service.AffiliateCodeStat
		if err := rows.Scan(&code, &stat.InviteCount, &stat.RebateAmount); err != nil {
			return nil, fmt.Errorf("scan affiliate code stats: %w", err)
		}
		normalized := strings.ToUpper(strings.TrimSpace(code.String))
		if normalized == "" {
			continue
		}
		prev := out[normalized]
		prev.InviteCount += stat.InviteCount
		prev.RebateAmount += stat.RebateAmount
		out[normalized] = prev
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate affiliate code stats: %w", err)
	}
	return out, nil
}

func (r *affiliateRepository) ListUserAffiliateCodes(ctx context.Context, userID int64) ([]service.UserAffiliateCode, error) {
	client := clientFromContext(ctx, r.client)
	rows, err := client.QueryContext(ctx, `
SELECT id, user_id, code, is_custom, created_by_admin, created_at, updated_at
FROM user_affiliate_codes
WHERE user_id = $1
ORDER BY created_at ASC, id ASC`, userID)
	if err != nil {
		return nil, fmt.Errorf("list user affiliate codes: %w", err)
	}
	defer func() { _ = rows.Close() }()
	out := make([]service.UserAffiliateCode, 0, 4)
	for rows.Next() {
		var item service.UserAffiliateCode
		if err := rows.Scan(&item.ID, &item.UserID, &item.Code, &item.IsCustom, &item.CreatedByAdmin, &item.CreatedAt, &item.UpdatedAt); err != nil {
			return nil, fmt.Errorf("scan user affiliate code: %w", err)
		}
		out = append(out, item)
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("iterate user affiliate codes: %w", err)
	}
	return out, nil
}

// CountUserAffiliateCodes 返回某用户已拥有的自定义邀请码数量。
func (r *affiliateRepository) CountUserAffiliateCodes(ctx context.Context, userID int64) (int, error) {
	client := clientFromContext(ctx, r.client)
	return queryCountInt(ctx, client, `SELECT COUNT(*)::int FROM user_affiliate_codes WHERE user_id = $1`, userID)
}

// CreateUserAffiliateCode 新增一个自定义邀请码。
// 冲突（并集内已存在）返回 service.ErrAffiliateCodeTaken。
func (r *affiliateRepository) CreateUserAffiliateCode(ctx context.Context, userID int64, code string, isCustom, byAdmin bool) (*service.UserAffiliateCode, error) {
	var created *service.UserAffiliateCode
	err := r.withTx(ctx, func(txCtx context.Context, txClient *dbent.Client) error {
		if _, err := ensureUserAffiliateWithClient(txCtx, txClient, userID); err != nil {
			return err
		}
		// 先锁用户行，再锁码。所有写码路径都按这个顺序，避免互相死锁，
		// 也避免并发时同一个码写进两张表，或自定义码超过上限。
		if err := lockAffiliateUser(txCtx, txClient, userID); err != nil {
			return err
		}
		if err := lockAffiliateCode(txCtx, txClient, code); err != nil {
			return err
		}
		taken, err := affiliateCodeTaken(txCtx, txClient, code)
		if err != nil {
			return fmt.Errorf("check affiliate code: %w", err)
		}
		if taken {
			return service.ErrAffiliateCodeTaken
		}
		used, err := queryCountInt(txCtx, txClient, `SELECT COUNT(*)::int FROM user_affiliate_codes WHERE user_id = $1`, userID)
		if err != nil {
			return err
		}
		if used >= service.MaxUserAffiliateCodes {
			return service.ErrAffiliateCodeLimit
		}
		item, err := insertUserAffiliateCode(txCtx, txClient, userID, code, isCustom, byAdmin)
		if err != nil {
			return err
		}
		created = item
		return nil
	})
	return created, err
}

func insertUserAffiliateCode(ctx context.Context, client affiliateQueryExecer, userID int64, code string, isCustom, byAdmin bool) (*service.UserAffiliateCode, error) {
	rows, err := client.QueryContext(ctx, `
INSERT INTO user_affiliate_codes (user_id, code, is_custom, created_by_admin)
VALUES ($1, $2, $3, $4)
RETURNING id, user_id, code, is_custom, created_by_admin, created_at, updated_at`,
		userID, code, isCustom, byAdmin)
	if err != nil {
		if isAffiliateCodeUniqueViolation(err) {
			return nil, service.ErrAffiliateCodeTaken
		}
		return nil, fmt.Errorf("create user affiliate code: %w", err)
	}
	defer func() { _ = rows.Close() }()
	if !rows.Next() {
		if err := rows.Err(); err != nil {
			return nil, fmt.Errorf("create user affiliate code: %w", err)
		}
		return nil, service.ErrAffiliateProfileNotFound
	}
	var out service.UserAffiliateCode
	if err := rows.Scan(&out.ID, &out.UserID, &out.Code, &out.IsCustom, &out.CreatedByAdmin, &out.CreatedAt, &out.UpdatedAt); err != nil {
		return nil, fmt.Errorf("scan created user affiliate code: %w", err)
	}
	return &out, nil
}

// DeleteUserAffiliateCode 删除某个自定义邀请码。仅允许删除属于该用户的记录。
// 返回是否真的删掉了一行（false = 不存在或不属于该用户）。
func (r *affiliateRepository) DeleteUserAffiliateCode(ctx context.Context, userID, codeID int64) (bool, error) {
	client := clientFromContext(ctx, r.client)
	res, err := client.ExecContext(ctx, `DELETE FROM user_affiliate_codes WHERE id = $1 AND user_id = $2`, codeID, userID)
	if err != nil {
		return false, fmt.Errorf("delete user affiliate code: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("delete user affiliate code rows: %w", err)
	}
	return affected > 0, nil
}

// DeleteUserAffiliateCodeByCode 管理端按 code 删除某个用户的自定义邀请码。
func (r *affiliateRepository) DeleteUserAffiliateCodeByCode(ctx context.Context, userID int64, code string) (bool, error) {
	client := clientFromContext(ctx, r.client)
	res, err := client.ExecContext(ctx, `DELETE FROM user_affiliate_codes WHERE code = $1 AND user_id = $2`, code, userID)
	if err != nil {
		return false, fmt.Errorf("delete user affiliate code by code: %w", err)
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("delete user affiliate code by code rows: %w", err)
	}
	return affected > 0, nil
}

// isAffiliateCodeUniqueViolation 报告错误是否来自唯一约束冲突。
func isAffiliateCodeUniqueViolation(err error) bool {
	if err == nil {
		return false
	}
	var pqErr *pq.Error
	if errors.As(err, &pqErr) {
		return string(pqErr.Code) == "23505"
	}
	return false
}
