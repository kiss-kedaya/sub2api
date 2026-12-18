package repository

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
)

var _ service.AffiliateSubsiteWalletMerger = (*affiliateRepository)(nil)

// resolveOwnerActiveSubsiteTx acquires a Level-1 SHARE lock on the owner's
// active, suspended or pending subsite (if any). Callers MUST invoke this
// BEFORE acquiring Level-2 user_affiliates or higher locks to preserve the
// global deadlock-free DAG lock order:
//
//	L0 advisory -> L1 subsites(SHARE) -> L2 user_affiliates -> L3 ledger rows -> L4 subsite_wallets -> L5 withdrawals/payout -> L6 users -> L7 debt/orders.
//
// Pending rows are locked to serialize routing decisions with approval, but
// are reported as not found so callers never route funds into an unapproved site.
func resolveOwnerActiveSubsiteTx(ctx context.Context, q affiliateQueryExecer, ownerUserID int64) (subsiteID int64, status string, found bool, err error) {
	if ownerUserID <= 0 {
		return 0, "", false, nil
	}
	rows, err := q.QueryContext(ctx, `
SELECT id, status
FROM subsites
WHERE owner_user_id = $1
  AND status IN ('active', 'suspended', 'pending')
LIMIT 1
FOR SHARE`, ownerUserID)
	if err != nil {
		return 0, "", false, fmt.Errorf("resolve owner active subsite: %w", err)
	}
	if rows.Next() {
		if scanErr := rows.Scan(&subsiteID, &status); scanErr != nil {
			_ = rows.Close()
			return 0, "", false, fmt.Errorf("scan owner active subsite: %w", scanErr)
		}
		found = subsiteID > 0 && (status == service.SubsiteStatusActive || status == service.SubsiteStatusSuspended)
		if !found {
			subsiteID = 0
		}
	}
	if rErr := rows.Err(); rErr != nil {
		_ = rows.Close()
		return 0, "", false, fmt.Errorf("resolve owner active subsite: %w", rErr)
	}
	if closeErr := rows.Close(); closeErr != nil {
		return 0, "", false, fmt.Errorf("close owner active subsite rows: %w", closeErr)
	}
	return subsiteID, status, found, nil
}

type affiliateSubsiteCreditInput struct {
	SubsiteID           int64
	InviterID           int64
	InviteeUserID       int64
	SourceOrderID       *int64
	AffiliateLedgerID   int64
	SourceType          string
	Amount              decimal.Decimal
	FreezeHours         int
	FrozenUntil         sql.NullTime
	Note                string
	WalletAlreadyLocked bool
}

type affiliateSubsiteCreditResult struct {
	Inserted   bool
	DebtOffset decimal.Decimal
}

// creditAffiliateRebateToWalletTx credits an affiliate rebate routed to a
// subsite owner's unified subsite_wallets row and records an isolated
// funding_scope='affiliate' subsite_commission_ledger entry.
//
// When FreezeHours > 0, funds enter frozen_commission with the exact 72h
// affiliate frozen_until timestamp (never the 7-day spread freeze).
// When FreezeHours == 0, funds immediately offset debt_balance first and
// credit any remainder to available_commission.
func creditAffiliateRebateToWalletTx(
	ctx context.Context,
	tx affiliateQueryExecer,
	input affiliateSubsiteCreditInput,
) (affiliateSubsiteCreditResult, error) {
	amt := input.Amount.Truncate(8)
	if input.SubsiteID <= 0 || input.AffiliateLedgerID <= 0 || !amt.IsPositive() {
		return affiliateSubsiteCreditResult{}, nil
	}

	if !input.WalletAlreadyLocked {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`,
			input.SubsiteID,
		); err != nil {
			return affiliateSubsiteCreditResult{}, fmt.Errorf("ensure subsite wallet for affiliate credit: %w", err)
		}
	}

	walletQuery := `SELECT frozen_commission::text, available_commission::text, debt_balance::text, total_earned::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`
	if input.WalletAlreadyLocked {
		walletQuery = `SELECT frozen_commission::text, available_commission::text, debt_balance::text, total_earned::text FROM subsite_wallets WHERE subsite_id = $1`
	}
	wRows, wErr := tx.QueryContext(ctx, walletQuery, input.SubsiteID)
	if wErr != nil {
		return affiliateSubsiteCreditResult{}, fmt.Errorf("lock subsite wallet for affiliate credit: %w", wErr)
	}
	var frozenRaw, availRaw, debtRaw, earnedRaw string
	hasWallet := wRows.Next()
	if hasWallet {
		if scanErr := wRows.Scan(&frozenRaw, &availRaw, &debtRaw, &earnedRaw); scanErr != nil {
			_ = wRows.Close()
			return affiliateSubsiteCreditResult{}, fmt.Errorf("scan subsite wallet for affiliate credit: %w", scanErr)
		}
	}
	if rErr := wRows.Err(); rErr != nil {
		_ = wRows.Close()
		return affiliateSubsiteCreditResult{}, fmt.Errorf("lock subsite wallet for affiliate credit: %w", rErr)
	}
	if closeErr := wRows.Close(); closeErr != nil {
		return affiliateSubsiteCreditResult{}, fmt.Errorf("close subsite wallet rows for affiliate credit: %w", closeErr)
	}
	if !hasWallet {
		return affiliateSubsiteCreditResult{}, fmt.Errorf("subsite wallet %d not found", input.SubsiteID)
	}

	sourceType := strings.TrimSpace(input.SourceType)
	if sourceType == "" {
		sourceType = service.SubsiteLedgerSourceMainSiteInviteRebate
	}
	sourceRef := fmt.Sprintf("aff:accrue:%d", input.AffiliateLedgerID)
	var userIDArg any
	if input.InviteeUserID > 0 {
		userIDArg = input.InviteeUserID
	}

	var (
		insRows *sql.Rows
		insErr  error
	)
	if input.FreezeHours > 0 {
		if input.FrozenUntil.Valid {
			insRows, insErr = tx.QueryContext(ctx, `
INSERT INTO subsite_commission_ledger (
    subsite_id, source_type, source_ref_id, user_id, order_id,
    funding_scope, spread_amount, status, thaw_at, note
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (source_type, source_ref_id) DO NOTHING
RETURNING id`,
				input.SubsiteID, sourceType, sourceRef, userIDArg, nullableInt64Arg(input.SourceOrderID),
				service.SubsiteCommissionFundingScopeAffiliate, amt.StringFixed(8),
				service.SubsiteLedgerStatusFrozen, input.FrozenUntil.Time.UTC(), input.Note,
			)
		} else {
			insRows, insErr = tx.QueryContext(ctx, `
INSERT INTO subsite_commission_ledger (
    subsite_id, source_type, source_ref_id, user_id, order_id,
    funding_scope, spread_amount, status, thaw_at, note
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NOW() + make_interval(hours => $9), $10)
ON CONFLICT (source_type, source_ref_id) DO NOTHING
RETURNING id`,
				input.SubsiteID, sourceType, sourceRef, userIDArg, nullableInt64Arg(input.SourceOrderID),
				service.SubsiteCommissionFundingScopeAffiliate, amt.StringFixed(8),
				service.SubsiteLedgerStatusFrozen, input.FreezeHours, input.Note,
			)
		}
	} else {
		insRows, insErr = tx.QueryContext(ctx, `
INSERT INTO subsite_commission_ledger (
    subsite_id, source_type, source_ref_id, user_id, order_id,
    funding_scope, spread_amount, status, thaw_at, thawed_at, note
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, NOW(), NOW(), $9)
ON CONFLICT (source_type, source_ref_id) DO NOTHING
RETURNING id`,
			input.SubsiteID, sourceType, sourceRef, userIDArg, nullableInt64Arg(input.SourceOrderID),
			service.SubsiteCommissionFundingScopeAffiliate, amt.StringFixed(8),
			service.SubsiteLedgerStatusThawed, input.Note,
		)
	}
	if insErr != nil {
		return affiliateSubsiteCreditResult{}, fmt.Errorf("insert subsite affiliate commission ledger: %w", insErr)
	}
	inserted := insRows.Next()
	if rErr := insRows.Err(); rErr != nil {
		_ = insRows.Close()
		return affiliateSubsiteCreditResult{}, fmt.Errorf("insert subsite affiliate commission ledger: %w", rErr)
	}
	if closeErr := insRows.Close(); closeErr != nil {
		return affiliateSubsiteCreditResult{}, fmt.Errorf("close subsite affiliate commission ledger rows: %w", closeErr)
	}
	if !inserted {
		return affiliateSubsiteCreditResult{Inserted: false}, nil
	}

	curFrozen := parseAffiliateDecimal(frozenRaw)
	curAvail := parseAffiliateDecimal(availRaw)
	curDebt := parseAffiliateDecimal(debtRaw)
	curEarned := parseAffiliateDecimal(earnedRaw)

	newTotalEarned := curEarned.Add(amt).Truncate(8)
	if input.FreezeHours > 0 {
		newFrozen := curFrozen.Add(amt).Truncate(8)
		if _, err := tx.ExecContext(ctx, `
UPDATE subsite_wallets
SET frozen_commission = $1,
    total_earned = $2,
    updated_at = NOW()
WHERE subsite_id = $3`,
			newFrozen.StringFixed(8), newTotalEarned.StringFixed(8), input.SubsiteID,
		); err != nil {
			return affiliateSubsiteCreditResult{}, fmt.Errorf("credit frozen affiliate rebate to subsite wallet: %w", err)
		}
		return affiliateSubsiteCreditResult{Inserted: true}, nil
	}

	debtOffset := decimal.Min(curDebt, amt).Truncate(8)
	newDebt := curDebt.Sub(debtOffset).Truncate(8)
	newAvail := curAvail.Add(amt.Sub(debtOffset)).Truncate(8)
	if newDebt.IsPositive() && newAvail.IsPositive() {
		extra := decimal.Min(newDebt, newAvail).Truncate(8)
		newDebt = newDebt.Sub(extra).Truncate(8)
		newAvail = newAvail.Sub(extra).Truncate(8)
		debtOffset = debtOffset.Add(extra).Truncate(8)
	}
	if _, err := tx.ExecContext(ctx, `
UPDATE subsite_wallets
SET available_commission = $1,
    debt_balance = $2,
    total_earned = $3,
    updated_at = NOW()
WHERE subsite_id = $4`,
		newAvail.StringFixed(8), newDebt.StringFixed(8), newTotalEarned.StringFixed(8), input.SubsiteID,
	); err != nil {
		return affiliateSubsiteCreditResult{}, fmt.Errorf("credit available affiliate rebate to subsite wallet: %w", err)
	}
	return affiliateSubsiteCreditResult{Inserted: true, DebtOffset: debtOffset}, nil
}

type lockedSubsiteAffiliateSCLRow struct {
	id       int64
	refID    string
	spread   decimal.Decimal
	reversed decimal.Decimal
	status   string
}

func buildAffiliateSCLSourceRefs(accrueLedgerIDs []int64) []string {
	if len(accrueLedgerIDs) == 0 {
		return nil
	}
	refs := make([]string, 0, len(accrueLedgerIDs)*2)
	seen := make(map[int64]struct{}, len(accrueLedgerIDs))
	for _, id := range accrueLedgerIDs {
		if id <= 0 {
			continue
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		refs = append(refs, fmt.Sprintf("aff:accrue:%d", id), fmt.Sprintf("aff:merge:frozen:%d", id))
	}
	return refs
}

// lockSubsiteAffiliateCommissionLedgerRowsTx acquires Level-3 FOR UPDATE locks
// in ascending id order on matching affiliate rows in subsite_commission_ledger
// BEFORE locking Level-4 subsite_wallets.
func lockSubsiteAffiliateCommissionLedgerRowsTx(
	ctx context.Context,
	tx affiliateQueryExecer,
	subsiteID int64,
	accrueLedgerIDs []int64,
) ([]lockedSubsiteAffiliateSCLRow, error) {
	return lockSubsiteAffiliateCommissionLedgerRowsTxScoped(ctx, tx, subsiteID, accrueLedgerIDs, true)
}

// lockSubsiteAffiliateCommissionLedgerRowsTxScoped locks matching affiliate
// ledger rows with an optional thawed-row scope. Callers that already hold the
// L4 subsite_wallets lock must pass includeThawed=false: only still-frozen
// rows were prelocked at L3 by prelockSubsiteFrozenAffiliateLedgerRowsTx, so
// re-locking thawed rows after the wallet would invert the L3->L4 order and
// risk AB-BA deadlocks with order/admin reversals.
func lockSubsiteAffiliateCommissionLedgerRowsTxScoped(
	ctx context.Context,
	tx affiliateQueryExecer,
	subsiteID int64,
	accrueLedgerIDs []int64,
	includeThawed bool,
) ([]lockedSubsiteAffiliateSCLRow, error) {
	refs := buildAffiliateSCLSourceRefs(accrueLedgerIDs)
	if subsiteID <= 0 || len(refs) == 0 {
		return nil, nil
	}
	statusClause := "status IN ('frozen', 'thawed')"
	if !includeThawed {
		statusClause = "status = 'frozen'"
	}
	rows, err := tx.QueryContext(ctx, fmt.Sprintf(`
SELECT id, source_ref_id, spread_amount::text, reversed_amount::text, status
FROM subsite_commission_ledger
WHERE subsite_id = $1
  AND funding_scope = 'affiliate'
  AND source_ref_id = ANY($2)
  AND %s
  AND spread_amount > reversed_amount
ORDER BY id ASC
FOR UPDATE`, statusClause), subsiteID, pq.Array(refs))
	if err != nil {
		return nil, fmt.Errorf("lock subsite affiliate commission ledger rows: %w", err)
	}
	var out []lockedSubsiteAffiliateSCLRow
	for rows.Next() {
		var r lockedSubsiteAffiliateSCLRow
		var spreadRaw, revRaw string
		if scanErr := rows.Scan(&r.id, &r.refID, &spreadRaw, &revRaw, &r.status); scanErr != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan subsite affiliate commission ledger row: %w", scanErr)
		}
		r.spread = parseAffiliateDecimal(spreadRaw)
		r.reversed = parseAffiliateDecimal(revRaw)
		out = append(out, r)
	}
	if rErr := rows.Err(); rErr != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("iterate subsite affiliate commission ledger rows: %w", rErr)
	}
	if closeErr := rows.Close(); closeErr != nil {
		return nil, fmt.Errorf("close subsite affiliate commission ledger rows: %w", closeErr)
	}
	return out, nil
}

// prelockSubsiteFrozenAffiliateLedgerRowsTx pre-locks frozen affiliate rows in
// subsite_commission_ledger (Level 3) BEFORE Level-4 subsite_wallets inside
// Channel B / online clawback transactions, preventing AB-BA deadlocks with
// ThawDueCommissionsAtomic (L3 -> L4). Uses idx_scl_subsite_affiliate_frozen.
func prelockSubsiteFrozenAffiliateLedgerRowsTx(ctx context.Context, tx affiliateQueryExecer, subsiteIDs []int64) error {
	sorted := uniqueSortedPositiveIDs(subsiteIDs...)
	if len(sorted) == 0 {
		return nil
	}
	var (
		rows *sql.Rows
		err  error
	)
	if len(sorted) == 1 {
		rows, err = tx.QueryContext(ctx, `
SELECT id
FROM subsite_commission_ledger
WHERE subsite_id = $1
  AND funding_scope = 'affiliate'
  AND status = 'frozen'
ORDER BY id ASC
FOR UPDATE`, sorted[0])
	} else {
		rows, err = tx.QueryContext(ctx, `
SELECT id
FROM subsite_commission_ledger
WHERE subsite_id = ANY($1)
  AND funding_scope = 'affiliate'
  AND status = 'frozen'
ORDER BY id ASC
FOR UPDATE`, pq.Array(sorted))
	}
	if err != nil {
		return fmt.Errorf("prelock frozen affiliate commission ledger rows: %w", err)
	}
	for rows.Next() {
	}
	if rErr := rows.Err(); rErr != nil {
		_ = rows.Close()
		return fmt.Errorf("iterate prelocked frozen affiliate commission ledger rows: %w", rErr)
	}
	if closeErr := rows.Close(); closeErr != nil {
		return fmt.Errorf("close prelocked frozen affiliate commission ledger rows: %w", closeErr)
	}
	return nil
}

type affiliateSubsiteReversalInput struct {
	SubsiteID            int64
	InviteeUserID        int64
	SourceOrderID        *int64
	Amount               decimal.Decimal
	AccrueLedgerIDs      []int64
	AccrueCapsByLedgerID map[int64]decimal.Decimal
	ReversalSourceRefID  string
	Note                 string
	PrelockedSCLRows     []lockedSubsiteAffiliateSCLRow
	SCLRowsPreloaded     bool
	WalletAlreadyLocked  bool
}

func parseAffiliateSCLLedgerID(sourceRefID string) (int64, bool) {
	ref := strings.TrimSpace(sourceRefID)
	var raw string
	switch {
	case strings.HasPrefix(ref, "aff:accrue:"):
		raw = strings.TrimPrefix(ref, "aff:accrue:")
	case strings.HasPrefix(ref, "aff:merge:frozen:"):
		raw = strings.TrimPrefix(ref, "aff:merge:frozen:")
	default:
		return 0, false
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

type affiliateSubsiteReversalResult struct {
	TotalReversed       decimal.Decimal
	FrozenDeducted      decimal.Decimal
	AvailDeducted       decimal.Decimal
	DebtAdded           decimal.Decimal
	ActualCashRecovered decimal.Decimal
}

// reverseAffiliateRebateFromSubsiteWalletTx reverses an affiliate rebate from
// subsite_wallets using the strict 3-tier waterfall:
//  1. Own still-frozen subsite_commission_ledger rows (updates reversed_amount
//     and marks status='reversed' when exhausted so ThawDueCommissionsAtomic
//     can never resurrect revoked funds).
//  2. subsite_wallets.available_commission.
//  3. subsite_wallets.debt_balance (never decrements total_earned).
//
// Callers MUST ensure Level-3 subsite_commission_ledger rows are locked BEFORE
// Level-4 subsite_wallets (either via lockSubsiteAffiliateCommissionLedgerRowsTx
// + PrelockedSCLRows, or via prelockSubsiteFrozenAffiliateLedgerRowsTx).
func reverseAffiliateRebateFromSubsiteWalletTx(
	ctx context.Context,
	tx affiliateQueryExecer,
	input affiliateSubsiteReversalInput,
) (affiliateSubsiteReversalResult, error) {
	delta := input.Amount.Truncate(8)
	if input.SubsiteID <= 0 || !delta.IsPositive() {
		return affiliateSubsiteReversalResult{}, nil
	}

	sclRows := input.PrelockedSCLRows
	if !input.SCLRowsPreloaded && len(input.AccrueLedgerIDs) > 0 {
		// When the wallet is already locked (online/offline clawback paths),
		// only frozen rows were prelocked at L3. Skip thawed-row locking here
		// to preserve the L3 -> L4 lock order; thawed rows only carry
		// audit-only reversed_amount updates while the reversal ledger row
		// below still records the clawback.
		var lErr error
		sclRows, lErr = lockSubsiteAffiliateCommissionLedgerRowsTxScoped(
			ctx, tx, input.SubsiteID, input.AccrueLedgerIDs, !input.WalletAlreadyLocked,
		)
		if lErr != nil {
			return affiliateSubsiteReversalResult{}, lErr
		}
	}

	if !input.WalletAlreadyLocked {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`,
			input.SubsiteID,
		); err != nil {
			return affiliateSubsiteReversalResult{}, fmt.Errorf("ensure subsite wallet for affiliate reversal: %w", err)
		}
	}

	walletQuery := `SELECT frozen_commission::text, available_commission::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = $1 FOR UPDATE`
	if input.WalletAlreadyLocked {
		walletQuery = `SELECT frozen_commission::text, available_commission::text, debt_balance::text FROM subsite_wallets WHERE subsite_id = $1`
	}
	wRows, wErr := tx.QueryContext(ctx, walletQuery, input.SubsiteID)
	if wErr != nil {
		return affiliateSubsiteReversalResult{}, fmt.Errorf("lock subsite wallet for affiliate reversal: %w", wErr)
	}
	var frozenRaw, availRaw, debtRaw string
	hasWallet := wRows.Next()
	if hasWallet {
		if scanErr := wRows.Scan(&frozenRaw, &availRaw, &debtRaw); scanErr != nil {
			_ = wRows.Close()
			return affiliateSubsiteReversalResult{}, fmt.Errorf("scan subsite wallet for affiliate reversal: %w", scanErr)
		}
	}
	if rErr := wRows.Err(); rErr != nil {
		_ = wRows.Close()
		return affiliateSubsiteReversalResult{}, fmt.Errorf("lock subsite wallet for affiliate reversal: %w", rErr)
	}
	if closeErr := wRows.Close(); closeErr != nil {
		return affiliateSubsiteReversalResult{}, fmt.Errorf("close subsite wallet rows for affiliate reversal: %w", closeErr)
	}
	if !hasWallet {
		return affiliateSubsiteReversalResult{}, fmt.Errorf("subsite wallet %d not found", input.SubsiteID)
	}

	curFrozen := parseAffiliateDecimal(frozenRaw)
	if curFrozen.IsNegative() {
		curFrozen = decimal.Zero
	}
	curAvail := parseAffiliateDecimal(availRaw)
	if curAvail.IsNegative() {
		curAvail = decimal.Zero
	}
	curDebt := parseAffiliateDecimal(debtRaw)
	if curDebt.IsNegative() {
		curDebt = decimal.Zero
	}

	rem := delta
	ownFrozenTake := decimal.Zero
	enforcePerLedgerCap := len(input.AccrueCapsByLedgerID) > 0
	var remainingFrozenCapByLedger map[int64]decimal.Decimal
	var remainingThawedCapByLedger map[int64]decimal.Decimal
	if enforcePerLedgerCap {
		remainingFrozenCapByLedger = make(map[int64]decimal.Decimal, len(input.AccrueCapsByLedgerID))
		remainingThawedCapByLedger = make(map[int64]decimal.Decimal, len(input.AccrueCapsByLedgerID))
		for lid, capAmt := range input.AccrueCapsByLedgerID {
			if lid > 0 && capAmt.IsPositive() {
				c := capAmt.Truncate(8)
				remainingFrozenCapByLedger[lid] = c
				remainingThawedCapByLedger[lid] = c
			}
		}
	}
	// Tier 1: deduct from this accrual's own still-frozen subsite_commission_ledger rows.
	// When AccrueCapsByLedgerID is provided, strictly cap each row to its own reversal
	// share so thawed/overflow reversals cannot cannibalize another frozen row's 72h lock.
	for i := range sclRows {
		if !rem.IsPositive() {
			break
		}
		row := &sclRows[i]
		if row.status != service.SubsiteLedgerStatusFrozen {
			continue
		}
		availInRow := row.spread.Sub(row.reversed).Truncate(8)
		if !availInRow.IsPositive() {
			continue
		}
		take := decimal.Min(rem, availInRow).Truncate(8)
		var matchedLedgerID int64
		if enforcePerLedgerCap {
			lid, ok := parseAffiliateSCLLedgerID(row.refID)
			if !ok {
				continue
			}
			capLeft := remainingFrozenCapByLedger[lid]
			if !capLeft.IsPositive() {
				continue
			}
			take = decimal.Min(take, capLeft).Truncate(8)
			if !take.IsPositive() {
				continue
			}
			matchedLedgerID = lid
		}
		newRev := row.reversed.Add(take).Truncate(8)
		newStatus := service.SubsiteLedgerStatusFrozen
		if newRev.GreaterThanOrEqual(row.spread) {
			newStatus = service.SubsiteLedgerStatusReversed
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE subsite_commission_ledger SET reversed_amount = $1, status = $2 WHERE id = $3`,
			newRev.StringFixed(8), newStatus, row.id,
		); err != nil {
			return affiliateSubsiteReversalResult{}, fmt.Errorf("update frozen affiliate commission ledger reversal: %w", err)
		}
		row.reversed = newRev
		row.status = newStatus
		if enforcePerLedgerCap && matchedLedgerID > 0 {
			remainingFrozenCapByLedger[matchedLedgerID] = remainingFrozenCapByLedger[matchedLedgerID].Sub(take).Truncate(8)
			remainingThawedCapByLedger[matchedLedgerID] = remainingThawedCapByLedger[matchedLedgerID].Sub(take).Truncate(8)
		}
		ownFrozenTake = ownFrozenTake.Add(take).Truncate(8)
		rem = rem.Sub(take).Truncate(8)
	}

	// Also advance reversed_amount on already-thawed matching ledger rows for audit accuracy.
	if rem.IsPositive() {
		thawedMarkRem := rem
		for i := range sclRows {
			if !thawedMarkRem.IsPositive() {
				break
			}
			row := &sclRows[i]
			if row.status != service.SubsiteLedgerStatusThawed {
				continue
			}
			availInRow := row.spread.Sub(row.reversed).Truncate(8)
			if !availInRow.IsPositive() {
				continue
			}
			take := decimal.Min(thawedMarkRem, availInRow).Truncate(8)
			var matchedLedgerID int64
			if enforcePerLedgerCap {
				lid, ok := parseAffiliateSCLLedgerID(row.refID)
				if !ok {
					continue
				}
				capLeft := remainingThawedCapByLedger[lid]
				if !capLeft.IsPositive() {
					continue
				}
				take = decimal.Min(take, capLeft).Truncate(8)
				if !take.IsPositive() {
					continue
				}
				matchedLedgerID = lid
			}
			newRev := row.reversed.Add(take).Truncate(8)
			if _, err := tx.ExecContext(ctx,
				`UPDATE subsite_commission_ledger SET reversed_amount = $1 WHERE id = $2`,
				newRev.StringFixed(8), row.id,
			); err != nil {
				return affiliateSubsiteReversalResult{}, fmt.Errorf("update thawed affiliate commission ledger reversal: %w", err)
			}
			row.reversed = newRev
			if enforcePerLedgerCap && matchedLedgerID > 0 {
				remainingThawedCapByLedger[matchedLedgerID] = remainingThawedCapByLedger[matchedLedgerID].Sub(take).Truncate(8)
			}
			thawedMarkRem = thawedMarkRem.Sub(take).Truncate(8)
		}
	}

	// Tier 2: available_commission.
	availTake := decimal.Min(rem, curAvail).Truncate(8)
	rem = rem.Sub(availTake).Truncate(8)

	// Tier 3: debt_balance.
	debtAdd := rem

	walletFrozenDeduct := decimal.Min(ownFrozenTake, curFrozen).Truncate(8)
	newFrozen := curFrozen.Sub(walletFrozenDeduct).Truncate(8)
	if newFrozen.IsNegative() {
		newFrozen = decimal.Zero
	}
	newAvail := curAvail.Sub(availTake).Truncate(8)
	if newAvail.IsNegative() {
		newAvail = decimal.Zero
	}
	newDebt := curDebt.Add(debtAdd).Truncate(8)

	if _, err := tx.ExecContext(ctx, `
UPDATE subsite_wallets
SET frozen_commission = $1,
    available_commission = $2,
    debt_balance = $3,
    updated_at = NOW()
WHERE subsite_id = $4`,
		newFrozen.StringFixed(8), newAvail.StringFixed(8), newDebt.StringFixed(8), input.SubsiteID,
	); err != nil {
		return affiliateSubsiteReversalResult{}, fmt.Errorf("update subsite wallet on affiliate rebate reversal: %w", err)
	}

	if refID := strings.TrimSpace(input.ReversalSourceRefID); refID != "" {
		if err := insertSubsiteAffiliateReversalLedgerTx(ctx, tx, input.SubsiteID, refID, input.InviteeUserID, input.SourceOrderID, delta, input.Note); err != nil {
			return affiliateSubsiteReversalResult{}, err
		}
	}

	return affiliateSubsiteReversalResult{
		TotalReversed:       delta,
		FrozenDeducted:      walletFrozenDeduct,
		AvailDeducted:       availTake,
		DebtAdded:           debtAdd,
		ActualCashRecovered: walletFrozenDeduct.Add(availTake).Truncate(8),
	}, nil
}

func insertSubsiteAffiliateReversalLedgerTx(
	ctx context.Context,
	tx affiliateQueryExecer,
	subsiteID int64,
	sourceRefID string,
	inviteeUserID int64,
	sourceOrderID *int64,
	amount decimal.Decimal,
	note string,
) error {
	amt := amount.Truncate(8)
	if subsiteID <= 0 || strings.TrimSpace(sourceRefID) == "" || !amt.IsPositive() {
		return nil
	}
	var userIDArg any
	if inviteeUserID > 0 {
		userIDArg = inviteeUserID
	}
	if _, err := tx.ExecContext(ctx, `
INSERT INTO subsite_commission_ledger (
    subsite_id, source_type, source_ref_id, user_id, order_id,
    funding_scope, spread_amount, reversed_amount, status, note
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (source_type, source_ref_id) DO NOTHING`,
		subsiteID,
		service.SubsiteLedgerSourceAffiliateRebateReversal,
		sourceRefID,
		userIDArg,
		nullableInt64Arg(sourceOrderID),
		service.SubsiteCommissionFundingScopeAffiliate,
		amt.Neg().StringFixed(8),
		amt.StringFixed(8),
		service.SubsiteLedgerStatusReversed,
		note,
	); err != nil {
		return fmt.Errorf("insert subsite affiliate reversal ledger: %w", err)
	}
	return nil
}

type mergeableAffiliateFrozenRow struct {
	id            int64
	amount        decimal.Decimal
	sourceUserID  sql.NullInt64
	sourceOrderID sql.NullInt64
	frozenUntil   time.Time
	sofrReversed  sql.NullString
	admReversed   sql.NullString
	netAmount     decimal.Decimal
}

// MergeOwnerAffiliateWalletIntoSubsiteAtomic idempotently merges an active or
// suspended subsite owner's residual user_affiliates.aff_quota and unmatured
// aff_frozen_quota into their subsite_wallets row, preserving exact original
// 72h frozen_until timestamps and updating migrated ual rows to wallet_target='subsite'.
//
// Strictly follows global lock order:
//
//	L0 advisory_lock(owner) -> L1 subsites(SHARE) -> L2 user_affiliates -> L3 ual(ASC) -> L4 subsite_wallets.
func (r *affiliateRepository) MergeOwnerAffiliateWalletIntoSubsiteAtomic(ctx context.Context, ownerUserID int64) (*service.AffiliateWalletMergeResult, error) {
	if ownerUserID <= 0 {
		return &service.AffiliateWalletMergeResult{OwnerUserID: ownerUserID}, nil
	}
	res := &service.AffiliateWalletMergeResult{OwnerUserID: ownerUserID}

	err := r.withTx(ctx, func(txCtx context.Context, txClient *dbent.Client) error {
		// L0: per-owner advisory lock.
		if _, err := txClient.ExecContext(txCtx, subsiteOwnerOfflineRebateAdvisoryLockSQL, ownerUserID); err != nil {
			return fmt.Errorf("lock owner affiliate merge scope: %w", err)
		}

		// L1: subsites FOR SHARE.
		subsiteID, _, found, err := resolveOwnerActiveSubsiteTx(txCtx, txClient, ownerUserID)
		if err != nil {
			return err
		}
		if !found || subsiteID <= 0 {
			return nil
		}
		res.SubsiteID = subsiteID

		// L2: user_affiliates FOR UPDATE.
		lockRows, err := txClient.QueryContext(txCtx, `
SELECT aff_quota::text, aff_frozen_quota::text, aff_history_quota::text
FROM user_affiliates
WHERE user_id = $1
FOR UPDATE`, ownerUserID)
		if err != nil {
			return fmt.Errorf("lock user_affiliates for subsite merge: %w", err)
		}
		var availRaw, frozenRaw, historyRaw string
		hasAff := lockRows.Next()
		if hasAff {
			if scanErr := lockRows.Scan(&availRaw, &frozenRaw, &historyRaw); scanErr != nil {
				_ = lockRows.Close()
				return fmt.Errorf("scan user_affiliates for subsite merge: %w", scanErr)
			}
		}
		if rErr := lockRows.Err(); rErr != nil {
			_ = lockRows.Close()
			return fmt.Errorf("lock user_affiliates for subsite merge: %w", rErr)
		}
		if closeErr := lockRows.Close(); closeErr != nil {
			return fmt.Errorf("close user_affiliates lock rows: %w", closeErr)
		}
		if !hasAff {
			return nil
		}

		curAvail := parseAffiliateDecimal(availRaw)
		if curAvail.IsNegative() {
			curAvail = decimal.Zero
		}
		curFrozen := parseAffiliateDecimal(frozenRaw)
		if curFrozen.IsNegative() {
			curFrozen = decimal.Zero
		}
		curHistory := parseAffiliateDecimal(historyRaw)
		if curHistory.IsNegative() {
			curHistory = decimal.Zero
		}

		// Thaw any already-matured affiliate-targeted frozen rows first, then re-read
		// exact decimal balances from PostgreSQL (eliminating float64 rounding drift).
		curFrozenFloat, _ := curFrozen.Float64()
		if curFrozen.IsPositive() {
			thawed, tErr := thawFrozenQuotaTxLocked(txCtx, txClient, ownerUserID, curFrozenFloat)
			if tErr != nil {
				return fmt.Errorf("thaw matured quota before subsite merge: %w", tErr)
			}
			if thawed > 0 {
				reRows, reErr := txClient.QueryContext(txCtx, `
SELECT aff_quota::text, aff_frozen_quota::text
FROM user_affiliates
WHERE user_id = $1`, ownerUserID)
				if reErr != nil {
					return fmt.Errorf("reread user_affiliates decimal balances after thaw: %w", reErr)
				}
				if reRows.Next() {
					var nextAvailRaw, nextFrozenRaw string
					if scanErr := reRows.Scan(&nextAvailRaw, &nextFrozenRaw); scanErr != nil {
						_ = reRows.Close()
						return fmt.Errorf("scan user_affiliates decimal balances after thaw: %w", scanErr)
					}
					curAvail = parseAffiliateDecimal(nextAvailRaw)
					if curAvail.IsNegative() {
						curAvail = decimal.Zero
					}
					curFrozen = parseAffiliateDecimal(nextFrozenRaw)
					if curFrozen.IsNegative() {
						curFrozen = decimal.Zero
					}
				}
				if rErr := reRows.Err(); rErr != nil {
					_ = reRows.Close()
					return fmt.Errorf("reread user_affiliates decimal balances after thaw: %w", rErr)
				}
				if closeErr := reRows.Close(); closeErr != nil {
					return fmt.Errorf("close user_affiliates reread rows: %w", closeErr)
				}
			}
		}

		if !curAvail.IsPositive() && !curFrozen.IsPositive() {
			return nil
		}

		// L3: Lock unmatured frozen wallet_target='affiliate' accrue rows in ASC id order.
		var frozenList []mergeableAffiliateFrozenRow
		if curFrozen.IsPositive() {
			fRows, fErr := txClient.QueryContext(txCtx, `
SELECT ual.id,
       ual.amount::text,
       ual.source_user_id,
       ual.source_order_id,
       ual.frozen_until,
       sofr.reversed_rebate::text,
       adm.reversed_rebate::text
FROM user_affiliate_ledger ual
LEFT JOIN LATERAL (
    SELECT s.reversed_rebate
    FROM subsite_owner_funding_rebates s
    WHERE s.affiliate_ledger_id = ual.id
    ORDER BY s.id ASC
    LIMIT 1
) sofr ON TRUE
LEFT JOIN LATERAL (
    SELECT CASE
               WHEN left(btrim(pal.detail), 1) = '{'
               THEN NULLIF(pal.detail::jsonb->>'reversed_rebate', '')::numeric
               ELSE NULL
           END AS reversed_rebate
    FROM payment_audit_logs pal
    WHERE ual.source_order_id IS NULL
      AND sofr.reversed_rebate IS NULL
      AND pal.order_id = 'aff_ledger:' || ual.id::text
      AND pal.action = 'ADMIN_BALANCE_REBATE_LEDGER'
    ORDER BY pal.id DESC
    LIMIT 1
) adm ON TRUE
WHERE ual.user_id = $1
  AND ual.action = 'accrue'
  AND ual.wallet_target = 'affiliate'
  AND ual.frozen_until IS NOT NULL
  AND ual.frozen_until > NOW()
ORDER BY ual.id ASC
FOR UPDATE OF ual`, ownerUserID)
			if fErr != nil {
				return fmt.Errorf("lock unmatured affiliate frozen rows for merge: %w", fErr)
			}
			for fRows.Next() {
				var row mergeableAffiliateFrozenRow
				var amtRaw string
				if scanErr := fRows.Scan(
					&row.id, &amtRaw, &row.sourceUserID, &row.sourceOrderID,
					&row.frozenUntil, &row.sofrReversed, &row.admReversed,
				); scanErr != nil {
					_ = fRows.Close()
					return fmt.Errorf("scan unmatured affiliate frozen row for merge: %w", scanErr)
				}
				row.amount = parseAffiliateDecimal(amtRaw)
				frozenList = append(frozenList, row)
			}
			if rErr := fRows.Err(); rErr != nil {
				_ = fRows.Close()
				return fmt.Errorf("iterate unmatured affiliate frozen rows: %w", rErr)
			}
			if closeErr := fRows.Close(); closeErr != nil {
				return fmt.Errorf("close unmatured affiliate frozen rows: %w", closeErr)
			}

			// Compute exact net unreversed amount per unmatured row.
			orderIDs := make([]int64, 0)
			hasUnlinkedNull := false
			for _, row := range frozenList {
				if row.sourceOrderID.Valid && row.sourceOrderID.Int64 > 0 {
					orderIDs = append(orderIDs, row.sourceOrderID.Int64)
				} else if !row.sofrReversed.Valid && !row.admReversed.Valid {
					hasUnlinkedNull = true
				}
			}
			orderRevBudget := make(map[int64]decimal.Decimal)
			if len(orderIDs) > 0 {
				ordRevRows, oErr := txClient.QueryContext(txCtx, `
SELECT source_order_id, COALESCE(SUM(ABS(amount)), 0)::text
FROM user_affiliate_ledger
WHERE user_id = $1
  AND action = 'refund_reversal'
  AND wallet_target = 'affiliate'
  AND source_order_id = ANY($2)
GROUP BY source_order_id`, ownerUserID, pq.Array(uniqueSortedPositiveIDs(orderIDs...)))
				if oErr != nil {
					return fmt.Errorf("query order reversals for merge: %w", oErr)
				}
				for ordRevRows.Next() {
					var oid int64
					var revRaw string
					if scanErr := ordRevRows.Scan(&oid, &revRaw); scanErr != nil {
						_ = ordRevRows.Close()
						return fmt.Errorf("scan order reversal for merge: %w", scanErr)
					}
					orderRevBudget[oid] = parseAffiliateDecimal(revRaw)
				}
				if rErr := ordRevRows.Err(); rErr != nil {
					_ = ordRevRows.Close()
					return fmt.Errorf("iterate order reversals for merge: %w", rErr)
				}
				if closeErr := ordRevRows.Close(); closeErr != nil {
					return fmt.Errorf("close order reversal rows for merge: %w", closeErr)
				}
			}

			unlinkedRevBudget := decimal.Zero
			if hasUnlinkedNull {
				uRev, uErr := querySingleAffiliateDecimalText(txCtx, txClient, `
SELECT GREATEST(
    COALESCE((
        SELECT SUM(ABS(ual_r.amount))
        FROM user_affiliate_ledger ual_r
        WHERE ual_r.user_id = $1
          AND ual_r.action = 'refund_reversal'
          AND ual_r.wallet_target = 'affiliate'
          AND ual_r.source_order_id IS NULL
          AND NOT EXISTS (
              SELECT 1 FROM payment_audit_logs pal
              WHERE pal.order_id = 'aff_ledger:' || ual_r.id::text
                AND pal.action = 'ADMIN_BALANCE_REBATE_REVERSAL_LEDGER'
          )
    ), 0) - COALESCE((
        SELECT SUM(sofr.reversed_rebate)
        FROM subsite_owner_funding_rebates sofr
        JOIN user_affiliate_ledger ual_s ON ual_s.id = sofr.affiliate_ledger_id
        WHERE sofr.owner_user_id = $1
          AND ual_s.wallet_target = 'affiliate'
    ), 0),
    0
)::text`, ownerUserID)
				if uErr != nil {
					return fmt.Errorf("query unlinked null-order reversals for merge: %w", uErr)
				}
				unlinkedRevBudget = uRev
			}

			remFrozenCap := curFrozen
			for i := range frozenList {
				row := &frozenList[i]
				net := row.amount
				switch {
				case row.sourceOrderID.Valid && row.sourceOrderID.Int64 > 0:
					if b := orderRevBudget[row.sourceOrderID.Int64]; b.IsPositive() {
						takeRev := decimal.Min(net, b).Truncate(8)
						net = net.Sub(takeRev).Truncate(8)
						orderRevBudget[row.sourceOrderID.Int64] = b.Sub(takeRev).Truncate(8)
					}
				case row.sofrReversed.Valid:
					net = net.Sub(parseAffiliateDecimal(row.sofrReversed.String)).Truncate(8)
				case row.admReversed.Valid:
					net = net.Sub(parseAffiliateDecimal(row.admReversed.String)).Truncate(8)
				default:
					if unlinkedRevBudget.IsPositive() {
						takeRev := decimal.Min(net, unlinkedRevBudget).Truncate(8)
						net = net.Sub(takeRev).Truncate(8)
						unlinkedRevBudget = unlinkedRevBudget.Sub(takeRev).Truncate(8)
					}
				}
				if !net.IsPositive() || !remFrozenCap.IsPositive() {
					row.netAmount = decimal.Zero
					continue
				}
				take := decimal.Min(net, remFrozenCap).Truncate(8)
				row.netAmount = take
				remFrozenCap = remFrozenCap.Sub(take).Truncate(8)
			}
		}

		// L4: Ensure & lock subsite_wallets FOR UPDATE.
		if _, err := txClient.ExecContext(txCtx,
			`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`,
			subsiteID,
		); err != nil {
			return fmt.Errorf("ensure subsite wallet for affiliate merge: %w", err)
		}
		wRows, wErr := txClient.QueryContext(txCtx, `
SELECT frozen_commission::text, available_commission::text, debt_balance::text, total_earned::text
FROM subsite_wallets
WHERE subsite_id = $1
FOR UPDATE`, subsiteID)
		if wErr != nil {
			return fmt.Errorf("lock subsite wallet for affiliate merge: %w", wErr)
		}
		var wFrozenRaw, wAvailRaw, wDebtRaw, wEarnedRaw string
		hasWallet := wRows.Next()
		if hasWallet {
			if scanErr := wRows.Scan(&wFrozenRaw, &wAvailRaw, &wDebtRaw, &wEarnedRaw); scanErr != nil {
				_ = wRows.Close()
				return fmt.Errorf("scan subsite wallet for affiliate merge: %w", scanErr)
			}
		}
		if rErr := wRows.Err(); rErr != nil {
			_ = wRows.Close()
			return fmt.Errorf("lock subsite wallet for affiliate merge: %w", rErr)
		}
		if closeErr := wRows.Close(); closeErr != nil {
			return fmt.Errorf("close subsite wallet rows for affiliate merge: %w", closeErr)
		}
		if !hasWallet {
			return fmt.Errorf("subsite wallet %d missing after ensure", subsiteID)
		}

		// Migrate unmatured frozen rows preserving exact frozen_until -> thaw_at.
		migratedFrozen := decimal.Zero
		conflictFrozen := decimal.Zero
		migratedRowsCount := 0
		for _, row := range frozenList {
			if !row.netAmount.IsPositive() {
				if _, err := txClient.ExecContext(txCtx, `
UPDATE user_affiliate_ledger
SET wallet_target = 'subsite', wallet_subsite_id = $1, frozen_until = NULL, updated_at = NOW()
WHERE id = $2`, subsiteID, row.id); err != nil {
					return fmt.Errorf("mark zero-net frozen affiliate row migrated: %w", err)
				}
				continue
			}

			var srcUserArg, srcOrderArg any
			if row.sourceUserID.Valid && row.sourceUserID.Int64 > 0 {
				srcUserArg = row.sourceUserID.Int64
			}
			if row.sourceOrderID.Valid && row.sourceOrderID.Int64 > 0 {
				srcOrderArg = row.sourceOrderID.Int64
			}
			sclRef := fmt.Sprintf("aff:merge:frozen:%d", row.id)
			insRows, insErr := txClient.QueryContext(txCtx, `
INSERT INTO subsite_commission_ledger (
    subsite_id, source_type, source_ref_id, user_id, order_id,
    funding_scope, spread_amount, status, thaw_at, note
) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
ON CONFLICT (source_type, source_ref_id) DO NOTHING
RETURNING id`,
				subsiteID,
				service.SubsiteLedgerSourceAffiliateWalletMerge,
				sclRef,
				srcUserArg,
				srcOrderArg,
				service.SubsiteCommissionFundingScopeAffiliate,
				row.netAmount.StringFixed(8),
				service.SubsiteLedgerStatusFrozen,
				row.frozenUntil.UTC(),
				fmt.Sprintf("merged frozen affiliate rebate ledger #%d", row.id),
			)
			if insErr != nil {
				return fmt.Errorf("insert merged frozen subsite commission ledger: %w", insErr)
			}
			inserted := insRows.Next()
			if rErr := insRows.Err(); rErr != nil {
				_ = insRows.Close()
				return fmt.Errorf("insert merged frozen subsite commission ledger: %w", rErr)
			}
			if closeErr := insRows.Close(); closeErr != nil {
				return fmt.Errorf("close merged frozen subsite commission ledger rows: %w", closeErr)
			}

			if _, err := txClient.ExecContext(txCtx, `
UPDATE user_affiliate_ledger
SET wallet_target = 'subsite', wallet_subsite_id = $1, updated_at = NOW()
WHERE id = $2`, subsiteID, row.id); err != nil {
				return fmt.Errorf("update migrated affiliate ledger wallet_target: %w", err)
			}
			if inserted {
				migratedFrozen = migratedFrozen.Add(row.netAmount).Truncate(8)
				migratedRowsCount++
			} else {
				conflictFrozen = conflictFrozen.Add(row.netAmount).Truncate(8)
			}
		}

		// Strict fund conservation: any residual aff_frozen_quota not backed by
		// unmatured user_affiliate_ledger rows (and not skipped by ON CONFLICT)
		// is rolled into the thawed available merge transfer so no cent is ever
		// silently destroyed when converging user_affiliates balances.
		unmatchedFrozen := curFrozen.Sub(migratedFrozen).Sub(conflictFrozen).Truncate(8)
		if unmatchedFrozen.IsNegative() {
			unmatchedFrozen = decimal.Zero
		}
		mergeAvail := curAvail.Add(unmatchedFrozen).Truncate(8)
		deductFrozen := migratedFrozen.Add(unmatchedFrozen).Truncate(8)
		totalMerged := mergeAvail.Add(migratedFrozen).Truncate(8)
		nextAffFrozen := curFrozen.Sub(deductFrozen).Truncate(8)
		if nextAffFrozen.IsNegative() {
			nextAffFrozen = decimal.Zero
		}

		var mergeLedgerID int64
		if totalMerged.IsPositive() {
			mRows, mErr := txClient.QueryContext(txCtx, `
INSERT INTO user_affiliate_ledger (
    user_id, action, amount, source_user_id, source_order_id,
    aff_quota_after, aff_frozen_quota_after, aff_history_quota_after,
    wallet_target, wallet_subsite_id,
    created_at, updated_at
) VALUES ($1, $2, $3, NULL, NULL, '0.00000000', $4, $5, 'subsite', $6, NOW(), NOW())
RETURNING id`,
				ownerUserID,
				service.AffiliateLedgerActionMergeToSubsite,
				totalMerged.Neg().StringFixed(8),
				nextAffFrozen.StringFixed(8),
				curHistory.StringFixed(8),
				subsiteID,
			)
			if mErr != nil {
				return fmt.Errorf("insert affiliate merge_to_subsite ledger: %w", mErr)
			}
			if mRows.Next() {
				if scanErr := mRows.Scan(&mergeLedgerID); scanErr != nil {
					_ = mRows.Close()
					return fmt.Errorf("scan affiliate merge_to_subsite ledger id: %w", scanErr)
				}
			}
			if rErr := mRows.Err(); rErr != nil {
				_ = mRows.Close()
				return fmt.Errorf("insert affiliate merge_to_subsite ledger: %w", rErr)
			}
			if closeErr := mRows.Close(); closeErr != nil {
				return fmt.Errorf("close affiliate merge_to_subsite ledger rows: %w", closeErr)
			}
		}

		if mergeAvail.IsPositive() {
			availRef := fmt.Sprintf("aff:merge:avail:%d:%d:%d", ownerUserID, subsiteID, mergeLedgerID)
			if _, err := txClient.ExecContext(txCtx, `
INSERT INTO subsite_commission_ledger (
    subsite_id, source_type, source_ref_id, user_id,
    funding_scope, spread_amount, status, thaw_at, thawed_at, note
) VALUES ($1, $2, $3, $4, $5, $6, $7, NOW(), NOW(), $8)
ON CONFLICT (source_type, source_ref_id) DO NOTHING`,
				subsiteID,
				service.SubsiteLedgerSourceAffiliateWalletMerge,
				availRef,
				ownerUserID,
				service.SubsiteCommissionFundingScopeAffiliate,
				mergeAvail.StringFixed(8),
				service.SubsiteLedgerStatusThawed,
				"merged available affiliate rebate balance into subsite wallet",
			); err != nil {
				return fmt.Errorf("insert merged available subsite commission ledger: %w", err)
			}
		}

		// Apply wallet update (available offsets subsite debt_balance first, then
		// auto-offsets negative users.balance at L6 before crediting available_commission).
		wFrozen := parseAffiliateDecimal(wFrozenRaw)
		wAvail := parseAffiliateDecimal(wAvailRaw)
		wDebt := parseAffiliateDecimal(wDebtRaw)
		wEarned := parseAffiliateDecimal(wEarnedRaw)

		debtOffset := decimal.Min(wDebt, mergeAvail).Truncate(8)
		newWDebt := wDebt.Sub(debtOffset).Truncate(8)
		remainingForAvail := mergeAvail.Sub(debtOffset).Truncate(8)

		userBalOffset := decimal.Zero
		if remainingForAvail.IsPositive() {
			uRows, uErr := txClient.QueryContext(txCtx,
				`SELECT balance::text FROM users WHERE id = $1 FOR UPDATE`,
				ownerUserID,
			)
			if uErr != nil {
				return fmt.Errorf("lock owner user balance during affiliate merge: %w", uErr)
			}
			var userBalRaw string
			hasUser := uRows.Next()
			if hasUser {
				if scanErr := uRows.Scan(&userBalRaw); scanErr != nil {
					_ = uRows.Close()
					return fmt.Errorf("scan owner user balance during affiliate merge: %w", scanErr)
				}
			}
			if rErr := uRows.Err(); rErr != nil {
				_ = uRows.Close()
				return fmt.Errorf("iterate owner user balance during affiliate merge: %w", rErr)
			}
			if closeErr := uRows.Close(); closeErr != nil {
				return fmt.Errorf("close owner user balance rows during affiliate merge: %w", closeErr)
			}
			if hasUser {
				userBal := parseAffiliateDecimal(userBalRaw)
				if userBal.IsNegative() {
					userBalOffset = decimal.Min(userBal.Neg(), remainingForAvail).Truncate(8)
					if userBalOffset.IsPositive() {
						offsetF, _ := userBalOffset.Float64()
						affected, addErr := service.AddUserBalanceSQL(txCtx, txClient, ownerUserID, offsetF, false)
						if addErr != nil {
							return fmt.Errorf("offset negative user balance during affiliate merge: %w", addErr)
						}
						if affected == 0 {
							return service.ErrUserNotFound
						}
						remainingForAvail = remainingForAvail.Sub(userBalOffset).Truncate(8)
						offsetRef := fmt.Sprintf("aff:merge:debt_offset:%d:%d:%d", ownerUserID, subsiteID, mergeLedgerID)
						if _, err := txClient.ExecContext(txCtx, `
INSERT INTO subsite_commission_ledger (
    subsite_id, source_type, source_ref_id, user_id,
    funding_scope, spread_amount, status, thaw_at, thawed_at, note
) VALUES ($1, $2, $3, $4, $5, $6, $7, NOW(), NOW(), $8)
ON CONFLICT (source_type, source_ref_id) DO NOTHING`,
							subsiteID,
							service.SubsiteLedgerSourceTransferToBalance,
							offsetRef,
							ownerUserID,
							service.SubsiteCommissionFundingScopeAffiliate,
							userBalOffset.Neg().StringFixed(8),
							service.SubsiteLedgerStatusSettled,
							"auto-offset negative owner balance during affiliate wallet merge",
						); err != nil {
							return fmt.Errorf("insert negative user balance offset ledger during affiliate merge: %w", err)
						}
					}
				}
			}
		}

		newWAvail := wAvail.Add(remainingForAvail).Truncate(8)
		if newWDebt.IsPositive() && newWAvail.IsPositive() {
			extra := decimal.Min(newWDebt, newWAvail).Truncate(8)
			newWDebt = newWDebt.Sub(extra).Truncate(8)
			newWAvail = newWAvail.Sub(extra).Truncate(8)
			debtOffset = debtOffset.Add(extra).Truncate(8)
		}
		newWFrozen := wFrozen.Add(migratedFrozen).Truncate(8)
		newWEarned := wEarned.Add(totalMerged).Truncate(8)

		if totalMerged.IsPositive() {
			if _, err := txClient.ExecContext(txCtx, `
UPDATE subsite_wallets
SET frozen_commission = $1,
    available_commission = $2,
    debt_balance = $3,
    total_earned = $4,
    updated_at = NOW()
WHERE subsite_id = $5`,
				newWFrozen.StringFixed(8),
				newWAvail.StringFixed(8),
				newWDebt.StringFixed(8),
				newWEarned.StringFixed(8),
				subsiteID,
			); err != nil {
				return fmt.Errorf("update subsite wallet during affiliate merge: %w", err)
			}
		}

		// Deduct ONLY the exact merged amounts from user_affiliates (preserving aff_history_quota
		// and never destroying unmerged funds).
		if curAvail.IsPositive() || deductFrozen.IsPositive() {
			if _, err := txClient.ExecContext(txCtx, `
UPDATE user_affiliates
SET aff_quota = GREATEST(aff_quota - $2, 0),
    aff_frozen_quota = GREATEST(aff_frozen_quota - $3, 0),
    updated_at = NOW()
WHERE user_id = $1`, ownerUserID, curAvail.StringFixed(8), deductFrozen.StringFixed(8)); err != nil {
				return fmt.Errorf("deduct user_affiliates balances after subsite merge: %w", err)
			}
		}

		res.MergedAvailable, _ = mergeAvail.Float64()
		res.MergedFrozen, _ = migratedFrozen.Float64()
		res.MigratedFrozenRows = migratedRowsCount
		res.DebtOffset, _ = debtOffset.Float64()
		res.BalanceOffset, _ = userBalOffset.Float64()
		res.Merged = totalMerged.IsPositive()
		return nil
	})
	if err != nil {
		return nil, err
	}
	return res, nil
}

// MergeAllActiveSubsiteOwnerAffiliateWallets scans all active/suspended subsite
// owners carrying residual aff_quota or aff_frozen_quota and idempotently merges
// each owner in an independent short transaction.
func (r *affiliateRepository) MergeAllActiveSubsiteOwnerAffiliateWallets(ctx context.Context) (*service.AffiliateBatchWalletMergeResult, error) {
	client := clientFromContext(ctx, r.client)
	rows, err := client.QueryContext(ctx, `
SELECT s.owner_user_id
FROM subsites s
JOIN user_affiliates ua ON ua.user_id = s.owner_user_id
WHERE s.status IN ('active', 'suspended')
  AND (ua.aff_quota > 0 OR ua.aff_frozen_quota > 0)
ORDER BY s.owner_user_id ASC`)
	if err != nil {
		return nil, fmt.Errorf("list subsite owners with residual affiliate quota: %w", err)
	}
	var ownerIDs []int64
	for rows.Next() {
		var uid int64
		if scanErr := rows.Scan(&uid); scanErr != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("scan subsite owner for batch affiliate merge: %w", scanErr)
		}
		if uid > 0 {
			ownerIDs = append(ownerIDs, uid)
		}
	}
	if rErr := rows.Err(); rErr != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("iterate subsite owners for batch affiliate merge: %w", rErr)
	}
	if closeErr := rows.Close(); closeErr != nil {
		return nil, fmt.Errorf("close subsite owner batch merge rows: %w", closeErr)
	}

	batch := &service.AffiliateBatchWalletMergeResult{ScannedOwners: len(ownerIDs)}
	for _, uid := range ownerIDs {
		single, mErr := r.MergeOwnerAffiliateWalletIntoSubsiteAtomic(ctx, uid)
		if mErr != nil {
			return batch, fmt.Errorf("merge owner %d affiliate wallet: %w", uid, mErr)
		}
		if single != nil && single.Merged {
			batch.MergedOwners++
			batch.TotalMergedAvail = roundAffiliateQuota(batch.TotalMergedAvail + single.MergedAvailable)
			batch.TotalMergedFrozen = roundAffiliateQuota(batch.TotalMergedFrozen + single.MergedFrozen)
			batch.TotalMigratedRows += single.MigratedFrozenRows
			batch.TotalDebtOffset = roundAffiliateQuota(batch.TotalDebtOffset + single.DebtOffset + single.BalanceOffset)
			if single.BalanceOffset > 0 {
				if batch.BalanceOffsets == nil {
					batch.BalanceOffsets = make(map[int64]float64)
				}
				batch.BalanceOffsets[uid] = roundAffiliateQuota(batch.BalanceOffsets[uid] + single.BalanceOffset)
			}
		}
	}
	return batch, nil
}
