package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
)

var _ service.SubsiteUserLifecycleRepository = (*subsiteRepository)(nil)

const subsiteUserDeleteAdvisoryLockSQL = `SELECT pg_advisory_xact_lock(hashtextextended('subsite_user_delete:' || $1::text || ':' || $2::text, 0))`

// subsiteUserSoftDeleteCryptoDepositJoinSQL is the canonical family-aware
// deposit-address/ledger join: deposit_addresses.chain stores the chain family
// ("evm" | solana), deposit_transactions.chain stores the concrete chain, and
// EVM addresses must compare case-insensitively. Keep in sync with
// subsite_repo_clawback.go and payment_refund_hold.go.
const subsiteUserSoftDeleteCryptoDepositJoinSQL = `((da.chain IN ('evm', dt.chain) AND dt.chain <> 'solana' AND lower(da.address) = lower(dt.to_address))
        OR (da.chain = 'solana' AND dt.chain = 'solana' AND da.address = dt.to_address))`

// subsiteUserSoftDeleteBlockersBatchSQL evaluates all remaining DB-backed
// zero-footprint invariants in ONE batched query for candidate user IDs
// (those whose already-fetched balance, total_recharged, bonus_balance, usage,
// transfer, redeem, clawback, and unsettled totals are zero).
//
// Every branch hits an indexed user_id / owner_user_id / used_by / (subsite_id, user_id)
// path and returns distinct (user_id, reason) pairs.
const subsiteUserSoftDeleteBlockersBatchSQL = `
SELECT u.id, 'non_user_role' AS reason
  FROM users u
 WHERE u.id = ANY($2) AND u.subsite_id = $1 AND u.deleted_at IS NULL
   AND u.role <> 'user'
UNION ALL
SELECT u.id, 'subsite_owner' AS reason
  FROM users u
  JOIN subsites s ON s.id = $1 AND s.owner_user_id = u.id
 WHERE u.id = ANY($2)
UNION ALL
SELECT s.owner_user_id, 'owns_subsite' AS reason
  FROM subsites s
 WHERE s.owner_user_id = ANY($2)
UNION ALL
SELECT u.id, 'non_zero_frozen_balance' AS reason
  FROM users u
 WHERE u.id = ANY($2) AND u.subsite_id = $1 AND u.deleted_at IS NULL
   AND COALESCE(u.frozen_balance, 0) <> 0
UNION ALL
SELECT d.user_id, 'has_debt' AS reason
  FROM user_debt d
 WHERE d.user_id = ANY($2) AND d.amount > 0
UNION ALL
SELECT cand.uid, 'has_pending_settlement' AS reason
  FROM unnest($2::bigint[]) AS cand(uid)
 WHERE EXISTS (
       SELECT 1
         FROM billing_balance_settlements bbs
        WHERE bbs.user_id = cand.uid
          AND bbs.user_id > 0
          AND bbs.team_id IS NULL
          AND bbs.status IN (0, 1, 2, 3)
        LIMIT 1
 )
UNION ALL
SELECT bw.user_id, 'has_bonus_wallet' AS reason
  FROM subsite_bonus_wallets bw
 WHERE bw.user_id = ANY($2)
   AND (bw.balance <> 0 OR bw.total_redeemed <> 0 OR bw.total_consumed <> 0)
UNION ALL
SELECT DISTINCT bl.user_id, 'has_bonus_ledger' AS reason
  FROM subsite_bonus_ledger bl
 WHERE bl.subsite_id = $1 AND bl.user_id = ANY($2)
UNION ALL
SELECT DISTINCT po.user_id, 'has_payment_orders' AS reason
  FROM payment_orders po
 WHERE po.user_id = ANY($2)
UNION ALL
SELECT DISTINCT da.user_id, 'has_crypto_deposits' AS reason
  FROM deposit_addresses da
  JOIN deposit_transactions dt
    ON ` + subsiteUserSoftDeleteCryptoDepositJoinSQL + `
 WHERE da.user_id = ANY($2)
UNION ALL
SELECT DISTINCT rc.used_by, 'has_redeem_codes' AS reason
  FROM redeem_codes rc
 WHERE rc.used_by = ANY($2)
UNION ALL
SELECT cand.uid, 'has_usage_logs' AS reason
  FROM unnest($2::bigint[]) AS cand(uid)
 WHERE EXISTS (SELECT 1 FROM usage_logs ul WHERE ul.user_id = cand.uid LIMIT 1)
UNION ALL
SELECT DISTINCT us.user_id, 'has_subscriptions' AS reason
  FROM user_subscriptions us
 WHERE us.user_id = ANY($2)
UNION ALL
SELECT DISTINCT t.owner_user_id, 'has_teams' AS reason
  FROM teams t
 WHERE t.owner_user_id = ANY($2)
UNION ALL
SELECT DISTINCT tm.user_id, 'has_teams' AS reason
  FROM team_members tm
 WHERE tm.user_id = ANY($2)
UNION ALL
SELECT DISTINCT scl.user_id, 'has_commission_records' AS reason
  FROM subsite_commission_ledger scl
 WHERE scl.subsite_id = $1 AND scl.user_id = ANY($2)
UNION ALL
SELECT DISTINCT soc.user_id, 'has_clawback_records' AS reason
  FROM subsite_offline_clawbacks soc
 WHERE soc.subsite_id = $1 AND soc.user_id = ANY($2)
UNION ALL
SELECT DISTINCT soc.owner_user_id, 'has_clawback_records' AS reason
  FROM subsite_offline_clawbacks soc
 WHERE soc.owner_user_id = ANY($2)
UNION ALL
SELECT DISTINCT ual.user_id, 'has_affiliate_records' AS reason
  FROM user_affiliate_ledger ual
 WHERE ual.user_id = ANY($2)
UNION ALL
SELECT DISTINCT ual.source_user_id, 'has_affiliate_records' AS reason
  FROM user_affiliate_ledger ual
 WHERE ual.source_user_id = ANY($2)
UNION ALL
SELECT DISTINCT swr.owner_user_id, 'has_withdrawals' AS reason
  FROM subsite_withdrawal_requests swr
 WHERE swr.owner_user_id = ANY($2)
UNION ALL
SELECT DISTINCT ir.user_id, 'has_invoices' AS reason
  FROM invoice_requests ir
 WHERE ir.user_id = ANY($2)
`

// subsiteUserSoftDeleteSingleCheckSQL runs inside SoftDeleteSubsiteUserAtomic
// under the advisory lock + users FOR UPDATE row lock to verify every deep
// zero-footprint invariant atomically via indexed EXISTS (... LIMIT 1) probes.
const subsiteUserSoftDeleteSingleCheckSQL = `
SELECT
    EXISTS (SELECT 1 FROM subsites WHERE owner_user_id = $2 LIMIT 1) AS owns_subsite,
    EXISTS (SELECT 1 FROM user_debt WHERE user_id = $2 AND amount > 0 LIMIT 1) AS has_debt,
    EXISTS (SELECT 1 FROM billing_balance_settlements WHERE user_id = $2 AND user_id > 0 AND team_id IS NULL AND status IN (0, 1, 2, 3) LIMIT 1) AS has_pending_settlement,
    EXISTS (SELECT 1 FROM subsite_bonus_wallets WHERE user_id = $2 AND (balance <> 0 OR total_redeemed <> 0 OR total_consumed <> 0) LIMIT 1) AS has_bonus_wallet,
    EXISTS (SELECT 1 FROM subsite_bonus_ledger WHERE subsite_id = $1 AND user_id = $2 LIMIT 1) AS has_bonus_ledger,
    EXISTS (SELECT 1 FROM payment_orders WHERE user_id = $2 LIMIT 1) AS has_payment_orders,
    EXISTS (SELECT 1 FROM deposit_addresses da JOIN deposit_transactions dt ON ` + subsiteUserSoftDeleteCryptoDepositJoinSQL + ` WHERE da.user_id = $2 LIMIT 1) AS has_crypto_deposits,
    EXISTS (SELECT 1 FROM redeem_codes WHERE used_by = $2 LIMIT 1) AS has_redeem_codes,
    EXISTS (SELECT 1 FROM usage_logs WHERE user_id = $2 LIMIT 1) AS has_usage_logs,
    EXISTS (SELECT 1 FROM user_subscriptions WHERE user_id = $2 LIMIT 1) AS has_subscriptions,
    (EXISTS (SELECT 1 FROM teams WHERE owner_user_id = $2 LIMIT 1) OR EXISTS (SELECT 1 FROM team_members WHERE user_id = $2 LIMIT 1)) AS has_teams,
    EXISTS (SELECT 1 FROM subsite_commission_ledger WHERE subsite_id = $1 AND user_id = $2 LIMIT 1) AS has_commission_records,
    (EXISTS (SELECT 1 FROM subsite_offline_clawbacks WHERE subsite_id = $1 AND user_id = $2 LIMIT 1) OR EXISTS (SELECT 1 FROM subsite_offline_clawbacks WHERE owner_user_id = $2 LIMIT 1)) AS has_clawback_records,
    (EXISTS (SELECT 1 FROM user_affiliate_ledger WHERE user_id = $2 LIMIT 1) OR EXISTS (SELECT 1 FROM user_affiliate_ledger WHERE source_user_id = $2 LIMIT 1)) AS has_affiliate_records,
    EXISTS (SELECT 1 FROM subsite_withdrawal_requests WHERE owner_user_id = $2 LIMIT 1) AS has_withdrawals,
    EXISTS (SELECT 1 FROM invoice_requests WHERE user_id = $2 LIMIT 1) AS has_invoices
`

func appendUniqueSoftDeleteReason(reasons []string, reason string) []string {
	for _, existing := range reasons {
		if existing == reason {
			return reasons
		}
	}
	return append(reasons, reason)
}

func (r *subsiteRepository) enrichSubsiteUsersSoftDeleteEligibility(
	ctx context.Context,
	subsiteID int64,
	users []service.SubsiteUserSummary,
	grossRechargedByID map[int64]float64,
	unsettledByID map[int64]decimal.Decimal,
) {
	if len(users) == 0 {
		return
	}

	reasonsByID := make(map[int64][]string, len(users))
	candidateIDs := make([]int64, 0, len(users))

	for i := range users {
		u := &users[i]
		uid := u.ID
		var reasons []string
		if u.Balance != 0 {
			reasons = appendUniqueSoftDeleteReason(reasons, service.SoftDeleteBlockNonZeroBalance)
		}
		if grossRechargedByID[uid] != 0 || u.TotalRecharged != 0 || u.RefundedAmount != 0 {
			reasons = appendUniqueSoftDeleteReason(reasons, service.SoftDeleteBlockHasRecharged)
		}
		if u.BonusBalance != 0 {
			reasons = appendUniqueSoftDeleteReason(reasons, service.SoftDeleteBlockHasBonusWallet)
		}
		if u.TotalSpent != 0 || u.TotalRequests > 0 {
			reasons = appendUniqueSoftDeleteReason(reasons, service.SoftDeleteBlockHasUsageLogs)
		}
		if u.FundingBreakdown.OwnerTransferIn != 0 {
			reasons = appendUniqueSoftDeleteReason(reasons, service.SoftDeleteBlockHasCommissionRecords)
		}
		if u.FundingBreakdown.OwnerRedeemIn != 0 {
			reasons = appendUniqueSoftDeleteReason(reasons, service.SoftDeleteBlockHasRedeemCodes)
		}
		if u.FundingBreakdown.OwnerClawbackOut != 0 {
			reasons = appendUniqueSoftDeleteReason(reasons, service.SoftDeleteBlockHasClawbackRecords)
		}
		if unsettledByID[uid].IsPositive() {
			reasons = appendUniqueSoftDeleteReason(reasons, service.SoftDeleteBlockHasPendingSettlement)
		}
		if len(reasons) > 0 {
			sort.Strings(reasons)
			reasonsByID[uid] = reasons
		} else {
			candidateIDs = append(candidateIDs, uid)
		}
	}

	if len(candidateIDs) > 0 {
		rows, err := r.db.QueryContext(ctx, subsiteUserSoftDeleteBlockersBatchSQL, subsiteID, pq.Array(candidateIDs))
		if err != nil {
			// Fail closed: never claim CanSoftDelete=true when deep DB verification failed.
			for _, uid := range candidateIDs {
				reasonsByID[uid] = []string{service.SoftDeleteBlockCheckUnavailable}
			}
		} else {
			scanOK := true
			for rows.Next() {
				var uid int64
				var reason string
				if scanErr := rows.Scan(&uid, &reason); scanErr != nil {
					scanOK = false
					break
				}
				reason = strings.TrimSpace(reason)
				if uid > 0 && reason != "" {
					reasonsByID[uid] = appendUniqueSoftDeleteReason(reasonsByID[uid], reason)
				}
			}
			if rows.Err() != nil {
				scanOK = false
			}
			_ = rows.Close()
			if !scanOK {
				for _, uid := range candidateIDs {
					reasonsByID[uid] = appendUniqueSoftDeleteReason(reasonsByID[uid], service.SoftDeleteBlockCheckUnavailable)
				}
			}
		}
	}

	for i := range users {
		uid := users[i].ID
		reasons := reasonsByID[uid]
		if len(reasons) == 0 {
			users[i].CanSoftDelete = true
			users[i].SoftDeleteBlockReasons = nil
		} else {
			sort.Strings(reasons)
			users[i].CanSoftDelete = false
			users[i].SoftDeleteBlockReasons = reasons
		}
	}
}

// SoftDeleteSubsiteUserAtomic serializes per-(subsite, user) soft-deletion via
// pg_advisory_xact_lock + SELECT ... FROM users ... FOR UPDATE, enforces every
// zero-balance/zero-activity invariant inside the same transaction, tombstones
// and soft-deletes all user API keys, cleans auth identities, and soft-deletes
// the user record cleanly.
func (r *subsiteRepository) SoftDeleteSubsiteUserAtomic(
	ctx context.Context,
	subsiteID, ownerUserID, targetUserID int64,
) (*service.SubsiteUserSoftDeleteResult, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	if subsiteID <= 0 || targetUserID <= 0 {
		return nil, service.ErrSubsiteUserNotMember
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin subsite user soft-delete tx: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Step 1: Acquire per-(subsite, user) advisory lock FIRST to serialize concurrent
	// delete, recharge, transfer, redeem, and key-creation races.
	if _, err := tx.ExecContext(ctx, subsiteUserDeleteAdvisoryLockSQL, subsiteID, targetUserID); err != nil {
		return nil, fmt.Errorf("acquire subsite user delete advisory lock: %w", err)
	}

	// Step 2: Lock target user row FOR UPDATE strictly scoped to this subsite.
	var (
		uid               int64
		email             string
		role              string
		balanceRaw        string
		frozenBalanceRaw  string
		totalRechargedRaw string
		userSubsiteID     sql.NullInt64
	)
	err = tx.QueryRowContext(ctx, `
		SELECT id, email, role,
		       COALESCE(balance, 0)::text,
		       COALESCE(frozen_balance, 0)::text,
		       COALESCE(total_recharged, 0)::text,
		       subsite_id
		  FROM users
		 WHERE id = $1
		   AND subsite_id = $2
		   AND deleted_at IS NULL
		 FOR UPDATE
	`, targetUserID, subsiteID).Scan(
		&uid, &email, &role,
		&balanceRaw, &frozenBalanceRaw, &totalRechargedRaw,
		&userSubsiteID,
	)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrSubsiteUserNotMember
		}
		return nil, fmt.Errorf("lock subsite user for soft-delete: %w", err)
	}

	// Step 3: Verify user-row invariants inside the transaction.
	var reasons []string
	if !userSubsiteID.Valid || userSubsiteID.Int64 != subsiteID {
		return nil, service.ErrSubsiteUserNotMember
	}
	if role != service.RoleUser {
		reasons = appendUniqueSoftDeleteReason(reasons, service.SoftDeleteBlockNonUserRole)
	}
	if ownerUserID > 0 && uid == ownerUserID {
		reasons = appendUniqueSoftDeleteReason(reasons, service.SoftDeleteBlockSubsiteOwner)
	}
	if bal, parseErr := decimal.NewFromString(strings.TrimSpace(balanceRaw)); parseErr != nil || !bal.IsZero() {
		reasons = appendUniqueSoftDeleteReason(reasons, service.SoftDeleteBlockNonZeroBalance)
	}
	if frozen, parseErr := decimal.NewFromString(strings.TrimSpace(frozenBalanceRaw)); parseErr != nil || !frozen.IsZero() {
		reasons = appendUniqueSoftDeleteReason(reasons, service.SoftDeleteBlockNonZeroFrozenBalance)
	}
	if rech, parseErr := decimal.NewFromString(strings.TrimSpace(totalRechargedRaw)); parseErr != nil || !rech.IsZero() {
		reasons = appendUniqueSoftDeleteReason(reasons, service.SoftDeleteBlockHasRecharged)
	}

	// Step 4: Verify ALL cross-table zero-footprint invariants inside the same transaction.
	var (
		ownsSubsite          bool
		hasDebt              bool
		hasPendingSettlement bool
		hasBonusWallet       bool
		hasBonusLedger       bool
		hasPaymentOrders     bool
		hasCryptoDeposits    bool
		hasRedeemCodes       bool
		hasUsageLogs         bool
		hasSubscriptions     bool
		hasTeams             bool
		hasCommissionRecords bool
		hasClawbackRecords   bool
		hasAffiliateRecords  bool
		hasWithdrawals       bool
		hasInvoices          bool
	)
	if err := tx.QueryRowContext(ctx, subsiteUserSoftDeleteSingleCheckSQL, subsiteID, uid).Scan(
		&ownsSubsite,
		&hasDebt,
		&hasPendingSettlement,
		&hasBonusWallet,
		&hasBonusLedger,
		&hasPaymentOrders,
		&hasCryptoDeposits,
		&hasRedeemCodes,
		&hasUsageLogs,
		&hasSubscriptions,
		&hasTeams,
		&hasCommissionRecords,
		&hasClawbackRecords,
		&hasAffiliateRecords,
		&hasWithdrawals,
		&hasInvoices,
	); err != nil {
		return nil, fmt.Errorf("check subsite user soft-delete invariants: %w", err)
	}

	if ownsSubsite {
		reasons = appendUniqueSoftDeleteReason(reasons, service.SoftDeleteBlockOwnsSubsite)
	}
	if hasDebt {
		reasons = appendUniqueSoftDeleteReason(reasons, service.SoftDeleteBlockHasDebt)
	}
	if hasPendingSettlement {
		reasons = appendUniqueSoftDeleteReason(reasons, service.SoftDeleteBlockHasPendingSettlement)
	}
	if hasBonusWallet {
		reasons = appendUniqueSoftDeleteReason(reasons, service.SoftDeleteBlockHasBonusWallet)
	}
	if hasBonusLedger {
		reasons = appendUniqueSoftDeleteReason(reasons, service.SoftDeleteBlockHasBonusLedger)
	}
	if hasPaymentOrders {
		reasons = appendUniqueSoftDeleteReason(reasons, service.SoftDeleteBlockHasPaymentOrders)
	}
	if hasCryptoDeposits {
		reasons = appendUniqueSoftDeleteReason(reasons, service.SoftDeleteBlockHasCryptoDeposits)
	}
	if hasRedeemCodes {
		reasons = appendUniqueSoftDeleteReason(reasons, service.SoftDeleteBlockHasRedeemCodes)
	}
	if hasUsageLogs {
		reasons = appendUniqueSoftDeleteReason(reasons, service.SoftDeleteBlockHasUsageLogs)
	}
	if hasSubscriptions {
		reasons = appendUniqueSoftDeleteReason(reasons, service.SoftDeleteBlockHasSubscriptions)
	}
	if hasTeams {
		reasons = appendUniqueSoftDeleteReason(reasons, service.SoftDeleteBlockHasTeams)
	}
	if hasCommissionRecords {
		reasons = appendUniqueSoftDeleteReason(reasons, service.SoftDeleteBlockHasCommissionRecords)
	}
	if hasClawbackRecords {
		reasons = appendUniqueSoftDeleteReason(reasons, service.SoftDeleteBlockHasClawbackRecords)
	}
	if hasAffiliateRecords {
		reasons = appendUniqueSoftDeleteReason(reasons, service.SoftDeleteBlockHasAffiliateRecords)
	}
	if hasWithdrawals {
		reasons = appendUniqueSoftDeleteReason(reasons, service.SoftDeleteBlockHasWithdrawals)
	}
	if hasInvoices {
		reasons = appendUniqueSoftDeleteReason(reasons, service.SoftDeleteBlockHasInvoices)
	}

	if len(reasons) > 0 {
		sort.Strings(reasons)
		return nil, &service.SubsiteUserNotDeletableError{Reasons: reasons}
	}

	// Step 5: Lock, collect hashes, tombstone, and soft-delete all user API keys atomically.
	keyRows, err := tx.QueryContext(ctx, `
		SELECT id, COALESCE(key_hash, ''), COALESCE(key, '')
		  FROM api_keys
		 WHERE user_id = $1 AND deleted_at IS NULL
		 ORDER BY id ASC
		 FOR UPDATE
	`, uid)
	if err != nil {
		return nil, fmt.Errorf("lock user api keys for soft-delete: %w", err)
	}
	keyIDs := make([]int64, 0)
	keyHashes := make([]string, 0)
	keyStrings := make([]string, 0)
	for keyRows.Next() {
		var kid int64
		var kh, kp string
		if scanErr := keyRows.Scan(&kid, &kh, &kp); scanErr != nil {
			_ = keyRows.Close()
			return nil, fmt.Errorf("scan user api key for soft-delete: %w", scanErr)
		}
		keyIDs = append(keyIDs, kid)
		if kh != "" {
			keyHashes = append(keyHashes, kh)
		}
		if kp != "" {
			keyStrings = append(keyStrings, kp)
		}
	}
	if rErr := keyRows.Err(); rErr != nil {
		_ = keyRows.Close()
		return nil, fmt.Errorf("iterate user api keys for soft-delete: %w", rErr)
	}
	if closeErr := keyRows.Close(); closeErr != nil {
		return nil, fmt.Errorf("close user api keys for soft-delete: %w", closeErr)
	}

	now := time.Now().UTC()
	if len(keyIDs) > 0 {
		if _, err := tx.ExecContext(ctx, `
			UPDATE api_keys
			   SET key = NULL, key_hash = NULL, deleted_at = $1, updated_at = $1
			 WHERE id = ANY($2) AND deleted_at IS NULL
		`, now, pq.Array(keyIDs)); err != nil {
			return nil, fmt.Errorf("tombstone user api keys for soft-delete: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM api_key_hashes WHERE api_key_id = ANY($1)`, pq.Array(keyIDs)); err != nil && !isMissingRelationError(err) {
			return nil, fmt.Errorf("delete api_key_hashes for soft-delete: %w", err)
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM api_key_secrets WHERE api_key_id = ANY($1)`, pq.Array(keyIDs)); err != nil && !isMissingRelationError(err) {
			return nil, fmt.Errorf("delete api_key_secrets for soft-delete: %w", err)
		}
	}

	// Step 6: Clean auth identities & soft-delete user row (matching user_repo.go:deleteUser).
	identityIDs, err := service.ListAuthIdentityIDsByUserID(ctx, tx, uid)
	if err != nil {
		return nil, fmt.Errorf("list auth identities for subsite user soft-delete: %w", err)
	}
	if len(identityIDs) > 0 {
		if _, err := service.ClearIdentityAdoptionDecisionIdentityIDByIdentityIDs(ctx, tx, identityIDs); err != nil {
			return nil, fmt.Errorf("clear identity adoption decisions for subsite user soft-delete: %w", err)
		}
		if _, err := service.DeleteAuthIdentityChannelsByIdentityIDs(ctx, tx, identityIDs); err != nil {
			return nil, fmt.Errorf("delete auth identity channels for subsite user soft-delete: %w", err)
		}
		if _, err := service.DeleteAuthIdentitiesByUserID(ctx, tx, uid); err != nil {
			return nil, fmt.Errorf("delete auth identities for subsite user soft-delete: %w", err)
		}
	}

	affected, err := service.SoftDeleteUserByIDSQL(ctx, tx, uid)
	if err != nil {
		return nil, fmt.Errorf("soft-delete subsite user: %w", err)
	}
	if affected == 0 {
		return nil, service.ErrSubsiteUserNotMember
	}

	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit subsite user soft-delete tx: %w", err)
	}

	return &service.SubsiteUserSoftDeleteResult{
		UserID:            uid,
		Email:             email,
		RevokedKeyHashes:  keyHashes,
		RevokedKeyStrings: keyStrings,
		RevokedKeysCount:  len(keyIDs),
	}, nil
}
