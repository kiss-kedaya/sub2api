package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
)

const inheritUserPayoutAccountToSubsiteSQL = `
INSERT INTO subsite_payout_accounts (
	subsite_id,
	usdt_network, usdt_address, usdt_label,
	alipay_account_name, alipay_qr_data, alipay_qr_mime, alipay_qr_sha256,
	alipay_qr_size_bytes, alipay_qr_width, alipay_qr_height, alipay_qr_updated_at,
	last_verified_method, last_verified_at, created_at, updated_at
)
SELECT $1,
       upa.usdt_network, upa.usdt_address, upa.usdt_label,
       upa.alipay_account_name, upa.alipay_qr_data, upa.alipay_qr_mime, upa.alipay_qr_sha256,
       upa.alipay_qr_size_bytes, upa.alipay_qr_width, upa.alipay_qr_height, upa.alipay_qr_updated_at,
       upa.last_verified_method, upa.last_verified_at, upa.created_at, upa.updated_at
  FROM user_payout_accounts upa
 WHERE upa.user_id = $2
ON CONFLICT (subsite_id) DO NOTHING`

func scanUserPayoutAccountRow(scanner interface{ Scan(...any) error }) (*service.SubsitePayoutAccount, error) {
	var acc service.SubsitePayoutAccount
	var qrUpdatedAt, lastVerifiedAt sql.NullTime
	if err := scanner.Scan(
		&acc.UserID,
		&acc.USDTNetwork,
		&acc.USDTAddress,
		&acc.USDTLabel,
		&acc.AlipayAccountName,
		&acc.AlipayQRMIME,
		&acc.AlipayQRSHA256,
		&acc.AlipayQRSizeBytes,
		&acc.AlipayQRWidth,
		&acc.AlipayQRHeight,
		&qrUpdatedAt,
		&acc.LastVerifiedMethod,
		&lastVerifiedAt,
		&acc.CreatedAt,
		&acc.UpdatedAt,
	); err != nil {
		return nil, err
	}
	if qrUpdatedAt.Valid {
		t := qrUpdatedAt.Time
		acc.AlipayQRUpdatedAt = &t
	}
	if lastVerifiedAt.Valid {
		t := lastVerifiedAt.Time
		acc.LastVerifiedAt = &t
	}
	return &acc, nil
}

func (r *subsiteRepository) GetUserPayoutAccount(ctx context.Context, userID int64) (*service.SubsitePayoutAccount, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	acc, err := scanUserPayoutAccountRow(r.db.QueryRowContext(ctx,
		userPayoutAccountMetaSelectCols+` WHERE user_id = $1`,
		userID,
	))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return &service.SubsitePayoutAccount{UserID: userID}, nil
		}
		return nil, err
	}
	return acc, nil
}

func (r *subsiteRepository) GetUserPayoutAlipayQRBlob(ctx context.Context, userID int64) (*service.SubsitePayoutQRBlob, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	var blob service.SubsitePayoutQRBlob
	err := r.db.QueryRowContext(ctx,
		`SELECT alipay_qr_data, alipay_qr_mime, alipay_qr_sha256, alipay_qr_width, alipay_qr_height
		   FROM user_payout_accounts
		  WHERE user_id = $1`,
		userID,
	).Scan(&blob.Data, &blob.MIME, &blob.SHA256, &blob.Width, &blob.Height)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrAlipayQRNotFound
		}
		return nil, err
	}
	if len(blob.Data) == 0 || strings.TrimSpace(blob.MIME) == "" {
		return nil, service.ErrAlipayQRNotFound
	}
	return &blob, nil
}

// ensureNoNonClosedSubsiteShareTx acquires Level-1 SHARE locks on any non-closed
// subsite owned by userID and rejects standalone affiliate payout account mutations
// so subsite owners cannot bypass subsite write-freeze or dual-write parity.
func ensureNoNonClosedSubsiteShareTx(ctx context.Context, tx *sql.Tx, userID int64) error {
	rows, err := tx.QueryContext(ctx,
		`SELECT id FROM subsites WHERE owner_user_id = $1 AND status <> 'closed' ORDER BY id ASC FOR SHARE`,
		userID,
	)
	if err != nil {
		return err
	}
	hasNonClosed := rows.Next()
	if rErr := rows.Err(); rErr != nil {
		_ = rows.Close()
		return rErr
	}
	if closeErr := rows.Close(); closeErr != nil {
		return closeErr
	}
	if hasNonClosed {
		return service.ErrAffiliateWalletUnifiedToSubsite
	}
	return nil
}

func (r *subsiteRepository) UpsertUserPayoutAccount(ctx context.Context, userID int64, patch service.SubsitePayoutAccountPatch) (*service.SubsitePayoutAccount, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	if err := ensureNoNonClosedSubsiteShareTx(ctx, tx, userID); err != nil {
		return nil, err
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO user_payout_accounts (user_id) VALUES ($1) ON CONFLICT (user_id) DO NOTHING`,
		userID,
	); err != nil {
		return nil, err
	}
	cur, err := scanUserPayoutAccountRow(tx.QueryRowContext(ctx,
		userPayoutAccountMetaSelectCols+` WHERE user_id = $1 FOR UPDATE`,
		userID,
	))
	if err != nil {
		return nil, err
	}

	usdtNetwork := cur.USDTNetwork
	usdtAddress := cur.USDTAddress
	usdtLabel := cur.USDTLabel
	if patch.ClearUSDT {
		usdtNetwork = ""
		usdtAddress = ""
		usdtLabel = ""
	} else {
		if patch.SetUSDT {
			usdtNetwork = patch.USDTNetwork
			usdtAddress = patch.USDTAddress
		}
		if patch.SetUSDTLabel {
			usdtLabel = patch.USDTLabel
		}
	}

	alipayName := cur.AlipayAccountName
	if patch.SetAlipayName {
		alipayName = patch.AlipayAccountName
	}

	verifiedAt := patch.VerifiedAt
	if verifiedAt.IsZero() {
		verifiedAt = r.now().UTC()
	}

	var updated *service.SubsitePayoutAccount
	if patch.ClearAlipayQR {
		updated, err = scanUserPayoutAccountRow(tx.QueryRowContext(ctx,
			`UPDATE user_payout_accounts
			    SET usdt_network = $1,
			        usdt_address = $2,
			        usdt_label = $3,
			        alipay_account_name = $4,
			        alipay_qr_data = NULL,
			        alipay_qr_mime = '',
			        alipay_qr_sha256 = '',
			        alipay_qr_size_bytes = 0,
			        alipay_qr_width = 0,
			        alipay_qr_height = 0,
			        alipay_qr_updated_at = NULL,
			        last_verified_method = $5,
			        last_verified_at = $6,
			        updated_at = NOW()
			  WHERE user_id = $7
			  RETURNING user_id, usdt_network, usdt_address, usdt_label,
			            alipay_account_name, alipay_qr_mime, alipay_qr_sha256,
			            alipay_qr_size_bytes, alipay_qr_width, alipay_qr_height,
			            alipay_qr_updated_at, last_verified_method, last_verified_at,
			            created_at, updated_at`,
			usdtNetwork, usdtAddress, usdtLabel, alipayName, patch.VerifiedMethod, verifiedAt, userID,
		))
	} else {
		updated, err = scanUserPayoutAccountRow(tx.QueryRowContext(ctx,
			`UPDATE user_payout_accounts
			    SET usdt_network = $1,
			        usdt_address = $2,
			        usdt_label = $3,
			        alipay_account_name = $4,
			        last_verified_method = $5,
			        last_verified_at = $6,
			        updated_at = NOW()
			  WHERE user_id = $7
			  RETURNING user_id, usdt_network, usdt_address, usdt_label,
			            alipay_account_name, alipay_qr_mime, alipay_qr_sha256,
			            alipay_qr_size_bytes, alipay_qr_width, alipay_qr_height,
			            alipay_qr_updated_at, last_verified_method, last_verified_at,
			            created_at, updated_at`,
			usdtNetwork, usdtAddress, usdtLabel, alipayName, patch.VerifiedMethod, verifiedAt, userID,
		))
	}
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return updated, nil
}

func (r *subsiteRepository) UpsertUserPayoutAlipayQR(ctx context.Context, userID int64, update service.SubsitePayoutAlipayQRUpdate) (*service.SubsitePayoutAccount, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	if err := ensureNoNonClosedSubsiteShareTx(ctx, tx, userID); err != nil {
		return nil, err
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO user_payout_accounts (user_id) VALUES ($1) ON CONFLICT (user_id) DO NOTHING`,
		userID,
	); err != nil {
		return nil, err
	}
	cur, err := scanUserPayoutAccountRow(tx.QueryRowContext(ctx,
		userPayoutAccountMetaSelectCols+` WHERE user_id = $1 FOR UPDATE`,
		userID,
	))
	if err != nil {
		return nil, err
	}

	alipayName := cur.AlipayAccountName
	if update.SetAlipayName {
		alipayName = update.AlipayAccountName
	}
	verifiedAt := update.VerifiedAt
	if verifiedAt.IsZero() {
		verifiedAt = r.now().UTC()
	}

	updated, err := scanUserPayoutAccountRow(tx.QueryRowContext(ctx,
		`UPDATE user_payout_accounts
		    SET alipay_account_name = $1,
		        alipay_qr_data = $2,
		        alipay_qr_mime = $3,
		        alipay_qr_sha256 = $4,
		        alipay_qr_size_bytes = $5,
		        alipay_qr_width = $6,
		        alipay_qr_height = $7,
		        alipay_qr_updated_at = NOW(),
		        last_verified_method = $8,
		        last_verified_at = $9,
		        updated_at = NOW()
		  WHERE user_id = $10
		  RETURNING user_id, usdt_network, usdt_address, usdt_label,
		            alipay_account_name, alipay_qr_mime, alipay_qr_sha256,
		            alipay_qr_size_bytes, alipay_qr_width, alipay_qr_height,
		            alipay_qr_updated_at, last_verified_method, last_verified_at,
		            created_at, updated_at`,
		alipayName,
		update.QR.Data,
		update.QR.MIME,
		update.QR.SHA256,
		update.QR.SizeBytes,
		update.QR.Width,
		update.QR.Height,
		update.VerifiedMethod,
		verifiedAt,
		userID,
	))
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return updated, nil
}

// lockOwnedSubsiteIDsShareTx acquires Level-1 SHARE locks on all subsites owned
// by ownerUserID in ascending id order.
func lockOwnedSubsiteIDsShareTx(ctx context.Context, tx *sql.Tx, ownerUserID int64) ([]int64, error) {
	rows, err := tx.QueryContext(ctx,
		`SELECT id FROM subsites WHERE owner_user_id = $1 ORDER BY id ASC FOR SHARE`,
		ownerUserID,
	)
	if err != nil {
		return nil, err
	}
	var ids []int64
	for rows.Next() {
		var id int64
		if scanErr := rows.Scan(&id); scanErr != nil {
			_ = rows.Close()
			return nil, scanErr
		}
		if id > 0 {
			ids = append(ids, id)
		}
	}
	if rErr := rows.Err(); rErr != nil {
		_ = rows.Close()
		return nil, rErr
	}
	if closeErr := rows.Close(); closeErr != nil {
		return nil, closeErr
	}
	return ids, nil
}

// sumSubsiteWalletsDebtShareTx locks subsite_wallets rows in ascending subsite_id
// order with FOR SHARE (Level 4) and returns the summed positive debt_balance.
func sumSubsiteWalletsDebtShareTx(ctx context.Context, tx *sql.Tx, subsiteIDs []int64) (decimal.Decimal, error) {
	if len(subsiteIDs) == 0 {
		return decimal.Zero, nil
	}
	rows, err := tx.QueryContext(ctx,
		`SELECT debt_balance::text FROM subsite_wallets WHERE subsite_id = ANY($1) ORDER BY subsite_id ASC FOR SHARE`,
		pq.Array(subsiteIDs),
	)
	if err != nil {
		return decimal.Zero, err
	}
	total := decimal.Zero
	for rows.Next() {
		var raw string
		if scanErr := rows.Scan(&raw); scanErr != nil {
			_ = rows.Close()
			return decimal.Zero, scanErr
		}
		d := subsiteTrunc8(subsiteParseDecimal(raw))
		if d.IsPositive() {
			total = subsiteTrunc8(total.Add(d))
		}
	}
	if rErr := rows.Err(); rErr != nil {
		_ = rows.Close()
		return decimal.Zero, rErr
	}
	if closeErr := rows.Close(); closeErr != nil {
		return decimal.Zero, closeErr
	}
	return total, nil
}

func buildAffiliateWalletSnapshot(frozen, avail, pending, history, withdrawn, debt decimal.Decimal, updatedAt time.Time) *service.SubsiteWallet {
	w := buildWalletSnapshot(0, frozen, avail, pending, history, withdrawn, debt, updatedAt)
	w.PaidWithdrawn = w.TotalWithdrawn
	w.ClawbackDeducted = 0
	return w
}

func (r *subsiteRepository) FindAffiliateWithdrawalByIdempotencyKey(ctx context.Context, ownerUserID int64, idempotencyKey string) (*service.SubsiteWithdrawalRequest, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	key := strings.TrimSpace(idempotencyKey)
	if ownerUserID <= 0 || key == "" {
		return nil, service.ErrWithdrawalNotFound
	}
	item, err := scanSubsiteWithdrawalRow(r.db.QueryRowContext(ctx,
		subsiteWithdrawalSelectCols+` WHERE w.owner_user_id = $1 AND w.source_type = 'affiliate' AND w.idempotency_key = $2 LIMIT 1`,
		ownerUserID, key,
	))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrWithdrawalNotFound
		}
		return nil, err
	}
	return item, nil
}

func (r *subsiteRepository) GetUserLiveDebtBalance(ctx context.Context, userID int64) (float64, error) {
	if r == nil || r.db == nil {
		return 0, service.ErrServiceUnavailable
	}
	var debt float64
	err := r.db.QueryRowContext(ctx,
		`SELECT (
		     GREATEST(-COALESCE((SELECT balance FROM users WHERE id = $1), 0), 0)
		     + COALESCE((
		         SELECT SUM(cw.debt_balance)
		           FROM subsites cs
		           JOIN subsite_wallets cw ON cw.subsite_id = cs.id
		          WHERE cs.owner_user_id = $1
		            AND cs.status = 'closed'
		            AND cw.debt_balance > 0
		     ), 0)
		 )::double precision`,
		userID,
	).Scan(&debt)
	if err != nil {
		return 0, err
	}
	return debt, nil
}

func (r *subsiteRepository) PreflightAffiliateWithdrawal(ctx context.Context, ownerUserID int64) (*service.AffiliateWithdrawalPreflightState, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	state := &service.AffiliateWithdrawalPreflightState{}

	// Check non-closed subsite ownership.
	var nonClosedExists bool
	if err := r.db.QueryRowContext(ctx,
		`SELECT EXISTS(SELECT 1 FROM subsites WHERE owner_user_id = $1 AND status <> 'closed')`,
		ownerUserID,
	).Scan(&nonClosedExists); err != nil {
		return nil, err
	}
	state.HasNonClosedSubsite = nonClosedExists

	// Read live debt (negative user balance + closed subsite wallet debt).
	debtF, err := r.GetUserLiveDebtBalance(ctx, ownerUserID)
	if err != nil {
		return nil, err
	}
	state.LiveDebtBalance = subsiteTrunc8(decimal.NewFromFloat(debtF))

	// Read current available + frozen quota (upper bound for preflight; exact thaw runs in atomic tx).
	var availRaw, frozenRaw string
	if err := r.db.QueryRowContext(ctx,
		`SELECT aff_quota::text, aff_frozen_quota::text FROM user_affiliates WHERE user_id = $1`,
		ownerUserID,
	).Scan(&availRaw, &frozenRaw); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	avail := subsiteTrunc8(subsiteParseDecimal(availRaw))
	frozen := subsiteTrunc8(subsiteParseDecimal(frozenRaw))
	// Compute exact reversal-aware matured frozen quota (matching affiliate_repo.go
	// and affiliate_records_repo.go) so insufficient-balance users fail preflight
	// without burning a one-time email verification code.
	if frozen.IsPositive() {
		var maturedRaw string
		if err := r.db.QueryRowContext(ctx,
			affiliateMaturedFrozenQuotaPreflightSQL,
			ownerUserID,
		).Scan(&maturedRaw); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		matured := subsiteTrunc8(subsiteParseDecimal(maturedRaw))
		if matured.IsPositive() {
			if matured.GreaterThan(frozen) {
				matured = frozen
			}
			avail = subsiteTrunc8(avail.Add(matured))
		}
	}
	state.EffectiveAvailable = avail

	acc, err := r.GetUserPayoutAccount(ctx, ownerUserID)
	if err != nil {
		return nil, err
	}
	state.PayoutAccount = acc
	return state, nil
}

// affiliateMaturedFrozenQuotaPreflightSQL computes exact reversal-aware matured
// frozen quota for user_id=$1, mirroring affiliateUserOverviewSQL and
// affiliate_records_repo.go so preflight neither overstates nor understates
// withdrawable funds before consuming a one-time email verify code.
const affiliateMaturedFrozenQuotaPreflightSQL = `
SELECT LEAST(
           GREATEST(ua_cap.aff_frozen_quota - COALESCE(locked.still_locked_net, 0), 0),
           COALESCE(m.matured_net, 0)
       )::text
FROM user_affiliates ua_cap
LEFT JOIN (
    SELECT $1::bigint AS user_id,
           (
               COALESCE((
                   SELECT SUM(GREATEST(a.matured_amount - COALESCE(rev.reversed_amount, 0), 0))
                   FROM (
                       SELECT source_order_id, SUM(amount) AS matured_amount
                       FROM user_affiliate_ledger
                       WHERE user_id = $1 AND action = 'accrue' AND wallet_target = 'affiliate' AND frozen_until IS NOT NULL AND frozen_until <= NOW() AND source_order_id IS NOT NULL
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
                   WHERE ual.user_id = $1 AND ual.action = 'accrue' AND ual.wallet_target = 'affiliate' AND ual.frozen_until IS NOT NULL AND ual.frozen_until <= NOW() AND ual.source_order_id IS NULL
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
                   WHERE ual.user_id = $1 AND ual.action = 'accrue' AND ual.wallet_target = 'affiliate' AND ual.frozen_until IS NOT NULL AND ual.frozen_until <= NOW() AND ual.source_order_id IS NULL
                     AND NOT EXISTS (
                         SELECT 1 FROM subsite_owner_funding_rebates sofr WHERE sofr.affiliate_ledger_id = ual.id
                     )
               ), 0)
               + GREATEST(
                   COALESCE((
                       SELECT SUM(ual.amount)
                       FROM user_affiliate_ledger ual
                       WHERE ual.user_id = $1 AND ual.action = 'accrue' AND ual.wallet_target = 'affiliate' AND ual.frozen_until IS NOT NULL AND ual.frozen_until <= NOW() AND ual.source_order_id IS NULL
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
                           WHERE sofr.owner_user_id = $1 AND ual_s.wallet_target = 'affiliate'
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
                       WHERE user_id = $1 AND action = 'accrue' AND wallet_target = 'affiliate' AND frozen_until IS NOT NULL AND frozen_until > NOW() AND source_order_id IS NOT NULL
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
                   WHERE ual.user_id = $1 AND ual.action = 'accrue' AND ual.wallet_target = 'affiliate' AND ual.frozen_until IS NOT NULL AND ual.frozen_until > NOW() AND ual.source_order_id IS NULL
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
                   WHERE ual.user_id = $1 AND ual.action = 'accrue' AND ual.wallet_target = 'affiliate' AND ual.frozen_until IS NOT NULL AND ual.frozen_until > NOW() AND ual.source_order_id IS NULL
                     AND NOT EXISTS (
                         SELECT 1 FROM subsite_owner_funding_rebates sofr WHERE sofr.affiliate_ledger_id = ual.id
                     )
               ), 0)
               + GREATEST(
                   COALESCE((
                       SELECT SUM(ual.amount)
                       FROM user_affiliate_ledger ual
                       WHERE ual.user_id = $1 AND ual.action = 'accrue' AND ual.wallet_target = 'affiliate' AND ual.frozen_until IS NOT NULL AND ual.frozen_until > NOW() AND ual.source_order_id IS NULL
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
                           WHERE sofr.owner_user_id = $1 AND ual_s.wallet_target = 'affiliate'
                       ), 0),
                       0
                   ),
                   0
               )
           ) AS still_locked_net
) locked ON locked.user_id = ua_cap.user_id
WHERE ua_cap.user_id = $1`

// CreateAffiliateWithdrawalRequestAtomic enforces Gate A in canonical lock order:
// L1 subsites(FOR SHARE) -> L2 user_affiliates(FOR UPDATE) -> L3 thawFrozenQuotaTxLocked ->
// L4 closed subsite_wallets(FOR SHARE, if any) -> L5a subsite_withdrawal_requests(FOR UPDATE) ->
// L5b user_payout_accounts(FOR SHARE) -> L6 users(FOR SHARE).
func (r *subsiteRepository) CreateAffiliateWithdrawalRequestAtomic(
	ctx context.Context,
	input service.CreateAffiliateWithdrawalAtomicInput,
) (*service.CreateAffiliateWithdrawalAtomicResult, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	amount := subsiteTrunc8(input.Amount)
	minAmount := subsiteTrunc8(input.MinAmount)
	if !amount.IsPositive() {
		return nil, service.ErrWithdrawalAmountInvalid
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	// L1: subsites FOR SHARE — block any non-closed subsite owner (active/pending/suspended)
	// and collect any closed subsites to verify zero closed-subsite debt.
	subRows, err := tx.QueryContext(ctx,
		`SELECT id, status FROM subsites WHERE owner_user_id = $1 ORDER BY id ASC FOR SHARE`,
		input.OwnerUserID,
	)
	if err != nil {
		return nil, err
	}
	var closedSubsiteIDs []int64
	hasNonClosed := false
	for subRows.Next() {
		var sid int64
		var st string
		if scanErr := subRows.Scan(&sid, &st); scanErr != nil {
			_ = subRows.Close()
			return nil, scanErr
		}
		if st != service.SubsiteStatusClosed {
			hasNonClosed = true
		} else if sid > 0 {
			closedSubsiteIDs = append(closedSubsiteIDs, sid)
		}
	}
	if rErr := subRows.Err(); rErr != nil {
		_ = subRows.Close()
		return nil, rErr
	}
	if closeErr := subRows.Close(); closeErr != nil {
		return nil, closeErr
	}
	if hasNonClosed {
		return nil, service.ErrAffiliateWalletUnifiedToSubsite
	}

	// L2: user_affiliates FOR UPDATE (serializes concurrent affiliate transfers & withdrawals).
	var availRaw, frozenRaw, historyRaw, pendingRaw, withdrawnRaw string
	var affUpdatedAt time.Time
	if err := tx.QueryRowContext(ctx,
		`SELECT aff_quota::text, aff_frozen_quota::text, aff_history_quota::text,
		        aff_pending_withdrawal::text, aff_total_withdrawn::text, updated_at
		   FROM user_affiliates
		  WHERE user_id = $1
		    FOR UPDATE`,
		input.OwnerUserID,
	).Scan(&availRaw, &frozenRaw, &historyRaw, &pendingRaw, &withdrawnRaw, &affUpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrWithdrawalInsufficientBalance
		}
		return nil, err
	}

	frozenBefore := subsiteTrunc8(subsiteParseDecimal(frozenRaw))
	if frozenBefore.IsPositive() {
		frozenF, _ := frozenBefore.Float64()
		if thawed, tErr := thawFrozenQuotaTxLocked(ctx, tx, input.OwnerUserID, frozenF); tErr != nil {
			return nil, fmt.Errorf("thaw before affiliate withdrawal: %w", tErr)
		} else if thawed > 0 {
			if err := tx.QueryRowContext(ctx,
				`SELECT aff_quota::text, aff_frozen_quota::text, aff_history_quota::text,
				        aff_pending_withdrawal::text, aff_total_withdrawn::text, updated_at
				   FROM user_affiliates
				  WHERE user_id = $1`,
				input.OwnerUserID,
			).Scan(&availRaw, &frozenRaw, &historyRaw, &pendingRaw, &withdrawnRaw, &affUpdatedAt); err != nil {
				return nil, err
			}
		}
	}

	avail := subsiteTrunc8(subsiteParseDecimal(availRaw))
	frozen := subsiteTrunc8(subsiteParseDecimal(frozenRaw))
	history := subsiteTrunc8(subsiteParseDecimal(historyRaw))
	pending := subsiteTrunc8(subsiteParseDecimal(pendingRaw))
	withdrawn := subsiteTrunc8(subsiteParseDecimal(withdrawnRaw))

	// L4: Check closed subsites' wallet debt under FOR SHARE.
	closedDebt, err := sumSubsiteWalletsDebtShareTx(ctx, tx, closedSubsiteIDs)
	if err != nil {
		return nil, err
	}

	// L5a: Idempotency deduplication under user_affiliates lock.
	if input.IdempotencyKey != "" {
		var existingID int64
		var existingAmtRaw, existingMethod string
		idemErr := tx.QueryRowContext(ctx,
			`SELECT id, amount::text, payout_method
			   FROM subsite_withdrawal_requests
			  WHERE owner_user_id = $1
			    AND source_type = 'affiliate'
			    AND idempotency_key = $2
			    FOR UPDATE`,
			input.OwnerUserID, input.IdempotencyKey,
		).Scan(&existingID, &existingAmtRaw, &existingMethod)
		if idemErr == nil {
			if !subsiteTrunc8(subsiteParseDecimal(existingAmtRaw)).Equal(amount) || existingMethod != input.PayoutMethod {
				return nil, service.ErrWithdrawalIdempotencyConflict
			}
			existing, getErr := getWithdrawalByIDTx(ctx, tx, existingID)
			if getErr != nil {
				return nil, getErr
			}
			var balRaw string
			if balErr := tx.QueryRowContext(ctx, `SELECT balance::text FROM users WHERE id = $1 FOR SHARE`, input.OwnerUserID).Scan(&balRaw); balErr != nil {
				return nil, balErr
			}
			ownerBal := subsiteTrunc8(subsiteParseDecimal(balRaw))
			liveDebt := closedDebt
			if ownerBal.IsNegative() {
				liveDebt = subsiteTrunc8(liveDebt.Add(ownerBal.Neg()))
			}
			ownerBalF, _ := ownerBal.Float64()
			if commitErr := tx.Commit(); commitErr != nil {
				return nil, commitErr
			}
			return &service.CreateAffiliateWithdrawalAtomicResult{
				Withdrawal:       existing,
				Wallet:           buildAffiliateWalletSnapshot(frozen, avail, pending, history, withdrawn, liveDebt, affUpdatedAt),
				OwnerBalance:     ownerBalF,
				IdempotentReplay: true,
			}, nil
		}
		if !errors.Is(idemErr, sql.ErrNoRows) {
			return nil, idemErr
		}
	}

	if !amount.Equal(amount.Truncate(0)) {
		return nil, service.ErrWithdrawalAmountPrecision
	}

	// L5b: Lock user_payout_accounts FOR SHARE to bind destination snapshot.
	var usdtNet, usdtAddr, usdtLabel string
	var alipayName, alipayMIME, alipaySHA string
	var alipayQRData []byte
	var alipayQRSize, alipayQRW, alipayQRH int
	payoutErr := tx.QueryRowContext(ctx,
		`SELECT usdt_network, usdt_address, usdt_label,
		        alipay_account_name, alipay_qr_data, alipay_qr_mime, alipay_qr_sha256,
		        alipay_qr_size_bytes, alipay_qr_width, alipay_qr_height
		   FROM user_payout_accounts
		  WHERE user_id = $1
		    FOR SHARE`,
		input.OwnerUserID,
	).Scan(
		&usdtNet, &usdtAddr, &usdtLabel,
		&alipayName, &alipayQRData, &alipayMIME, &alipaySHA,
		&alipayQRSize, &alipayQRW, &alipayQRH,
	)
	if payoutErr != nil && !errors.Is(payoutErr, sql.ErrNoRows) {
		return nil, payoutErr
	}
	payoutFound := payoutErr == nil

	// L6: Lock users FOR SHARE to verify non-negative balance (Gate A).
	var userBalRaw string
	if err := tx.QueryRowContext(ctx,
		`SELECT balance::text FROM users WHERE id = $1 FOR SHARE`,
		input.OwnerUserID,
	).Scan(&userBalRaw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrUserNotFound
		}
		return nil, err
	}
	userBal := subsiteTrunc8(subsiteParseDecimal(userBalRaw))
	if userBal.IsNegative() || closedDebt.IsPositive() {
		return nil, service.ErrWithdrawalDebtExists
	}

	if minAmount.IsPositive() && amount.LessThan(minAmount) {
		return nil, service.ErrWithdrawalAmountBelowMin
	}
	if avail.LessThan(amount) {
		return nil, service.ErrWithdrawalInsufficientBalance
	}
	if !payoutFound {
		return nil, service.ErrPayoutMethodNotConfigured
	}

	var snapUSDTNet, snapUSDTAddr, snapUSDTLabel string
	var snapAlipayName, snapAlipayMIME, snapAlipaySHA string
	var snapAlipayData []byte
	var snapAlipayW, snapAlipayH int

	switch input.PayoutMethod {
	case service.PayoutMethodUSDT:
		if strings.TrimSpace(usdtNet) == "" || strings.TrimSpace(usdtAddr) == "" {
			return nil, service.ErrPayoutMethodNotConfigured
		}
		if input.ExpectedPayoutVersion != "" {
			liveVersion := service.ComputePayoutVersion(service.PayoutMethodUSDT, usdtNet, usdtAddr, usdtLabel, "", "")
			if liveVersion != input.ExpectedPayoutVersion {
				return nil, service.ErrPayoutAccountChanged
			}
		}
		snapUSDTNet = usdtNet
		snapUSDTAddr = usdtAddr
		snapUSDTLabel = usdtLabel
	case service.PayoutMethodAlipay:
		if len(alipayQRData) == 0 || alipayQRSize <= 0 || strings.TrimSpace(alipayMIME) == "" || strings.TrimSpace(alipaySHA) == "" {
			return nil, service.ErrPayoutMethodNotConfigured
		}
		if input.ExpectedPayoutVersion != "" {
			liveVersion := service.ComputePayoutVersion(service.PayoutMethodAlipay, "", "", "", alipayName, alipaySHA)
			if liveVersion != input.ExpectedPayoutVersion {
				return nil, service.ErrPayoutAccountChanged
			}
		}
		snapAlipayName = alipayName
		snapAlipayData = alipayQRData
		snapAlipayMIME = alipayMIME
		snapAlipaySHA = alipaySHA
		snapAlipayW = alipayQRW
		snapAlipayH = alipayQRH
	default:
		return nil, service.ErrPayoutMethodInvalid
	}

	var snapAlipayDataArg any
	if len(snapAlipayData) > 0 {
		snapAlipayDataArg = snapAlipayData
	}

	insertSQL := `INSERT INTO subsite_withdrawal_requests (
			request_no, source_type, subsite_id, owner_user_id, idempotency_key, amount, payout_method,
			snapshot_usdt_network, snapshot_usdt_address, snapshot_usdt_label,
			snapshot_alipay_account_name, snapshot_alipay_qr_data, snapshot_alipay_qr_mime,
			snapshot_alipay_qr_sha256, snapshot_alipay_qr_width, snapshot_alipay_qr_height,
			owner_note, status
		) VALUES ($1, 'affiliate', NULL, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, 'pending')
		RETURNING id`
	if input.AutoApprove {
		insertSQL = `INSERT INTO subsite_withdrawal_requests (
			request_no, source_type, subsite_id, owner_user_id, idempotency_key, amount, payout_method,
			snapshot_usdt_network, snapshot_usdt_address, snapshot_usdt_label,
			snapshot_alipay_account_name, snapshot_alipay_qr_data, snapshot_alipay_qr_mime,
			snapshot_alipay_qr_sha256, snapshot_alipay_qr_width, snapshot_alipay_qr_height,
			owner_note, status, reviewed_by, reviewed_at
		) VALUES ($1, 'affiliate', NULL, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, 'approved', NULL, NOW())
		RETURNING id`
	}

	var withdrawalID int64
	if err := tx.QueryRowContext(ctx,
		insertSQL,
		input.RequestNo,
		input.OwnerUserID,
		input.IdempotencyKey,
		amount.StringFixed(8),
		input.PayoutMethod,
		snapUSDTNet,
		snapUSDTAddr,
		snapUSDTLabel,
		snapAlipayName,
		snapAlipayDataArg,
		snapAlipayMIME,
		snapAlipaySHA,
		snapAlipayW,
		snapAlipayH,
		input.OwnerNote,
	).Scan(&withdrawalID); err != nil {
		return nil, err
	}

	newAvail := subsiteTrunc8(avail.Sub(amount))
	newPending := subsiteTrunc8(pending.Add(amount))
	if err := tx.QueryRowContext(ctx,
		`UPDATE user_affiliates
		    SET aff_quota = $1,
		        aff_pending_withdrawal = $2,
		        updated_at = NOW()
		  WHERE user_id = $3
		  RETURNING updated_at`,
		newAvail.StringFixed(8),
		newPending.StringFixed(8),
		input.OwnerUserID,
	).Scan(&affUpdatedAt); err != nil {
		return nil, err
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO user_affiliate_ledger (
			user_id, action, amount, source_user_id, source_order_id,
			balance_after, aff_quota_after, aff_frozen_quota_after, aff_history_quota_after,
			wallet_target, wallet_subsite_id,
			created_at, updated_at
		) VALUES ($1, $2, $3, NULL, NULL, $4, $5, $6, $7, 'affiliate', NULL, NOW(), NOW())`,
		input.OwnerUserID,
		service.AffiliateLedgerActionWithdrawalRequest,
		amount.StringFixed(8),
		userBal.StringFixed(8),
		newAvail.StringFixed(8),
		frozen.StringFixed(8),
		history.StringFixed(8),
	); err != nil {
		return nil, err
	}

	created, err := getWithdrawalByIDTx(ctx, tx, withdrawalID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	ownerBalF, _ := userBal.Float64()
	return &service.CreateAffiliateWithdrawalAtomicResult{
		Withdrawal:   created,
		Wallet:       buildAffiliateWalletSnapshot(frozen, newAvail, newPending, history, withdrawn, decimal.Zero, affUpdatedAt),
		OwnerBalance: ownerBalF,
	}, nil
}

type affiliateWithdrawalRefundParams struct {
	withdrawalID int64
	ownerUserID  int64
	adminUserID  int64
	isAdmin      bool
	rejectReason string
	adminNote    string
}

// refundAffiliateWithdrawalTx implements Gate C for both user cancellation and
// super-admin rejection of an affiliate withdrawal inside an open transaction.
//
// Canonical lock order:
//
//	L1 subsites(FOR SHARE, all owned subsites ASC) -> L2 user_affiliates(FOR UPDATE) ->
//	L4 subsite_wallets(FOR UPDATE, active/suspended wallet OR closed wallets ASC) ->
//	L5 subsite_withdrawal_requests(FOR UPDATE) -> L6 users(FOR UPDATE).
func (r *subsiteRepository) refundAffiliateWithdrawalTx(
	ctx context.Context,
	tx *sql.Tx,
	params affiliateWithdrawalRefundParams,
) (*service.CancelAffiliateWithdrawalAtomicResult, error) {
	if params.isAdmin && params.adminUserID <= 0 {
		return nil, service.ErrSubsiteWithdrawalClaimedByOther
	}

	// L1: Lock ALL subsites owned by ownerUserID in ascending id order to find
	// both an active/suspended subsite (if any) and all closed subsites.
	subRows, err := tx.QueryContext(ctx,
		`SELECT id, status FROM subsites WHERE owner_user_id = $1 ORDER BY id ASC FOR SHARE`,
		params.ownerUserID,
	)
	if err != nil {
		return nil, err
	}
	var (
		activeSubsiteID  int64
		hasActiveSubsite bool
		closedSubsiteIDs []int64
	)
	for subRows.Next() {
		var sid int64
		var st string
		if scanErr := subRows.Scan(&sid, &st); scanErr != nil {
			_ = subRows.Close()
			return nil, scanErr
		}
		switch st {
		case service.SubsiteStatusActive, service.SubsiteStatusSuspended:
			if !hasActiveSubsite && sid > 0 {
				activeSubsiteID = sid
				hasActiveSubsite = true
			}
		case service.SubsiteStatusClosed:
			if sid > 0 {
				closedSubsiteIDs = append(closedSubsiteIDs, sid)
			}
		}
	}
	if rErr := subRows.Err(); rErr != nil {
		_ = subRows.Close()
		return nil, rErr
	}
	if closeErr := subRows.Close(); closeErr != nil {
		return nil, closeErr
	}

	// L2: Lock user_affiliates FOR UPDATE.
	var availRaw, frozenRaw, historyRaw, pendingRaw, withdrawnRaw string
	var affUpdatedAt time.Time
	if err := tx.QueryRowContext(ctx,
		`SELECT aff_quota::text, aff_frozen_quota::text, aff_history_quota::text,
		        aff_pending_withdrawal::text, aff_total_withdrawn::text, updated_at
		   FROM user_affiliates
		  WHERE user_id = $1
		    FOR UPDATE`,
		params.ownerUserID,
	).Scan(&availRaw, &frozenRaw, &historyRaw, &pendingRaw, &withdrawnRaw, &affUpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrWithdrawalNotFound
		}
		return nil, err
	}

	// L4: Lock active/suspended subsite wallet (with updated_at) OR closed subsite wallets ASC.
	type closedWalletRow struct {
		subsiteID int64
		debt      decimal.Decimal
	}
	var (
		wFrozen, wAvail, wPending, wEarned, wWithdrawn, wDebt decimal.Decimal
		wUpdatedAt                                            time.Time
		closedWallets                                         []closedWalletRow
	)
	if hasActiveSubsite && activeSubsiteID > 0 {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`,
			activeSubsiteID,
		); err != nil {
			return nil, err
		}
		var wfRaw, waRaw, wpRaw, weRaw, wwRaw, wdRaw string
		if err := tx.QueryRowContext(ctx,
			`SELECT frozen_commission::text, available_commission::text, pending_withdrawal::text,
			        total_earned::text, total_withdrawn::text, debt_balance::text, updated_at
			   FROM subsite_wallets
			  WHERE subsite_id = $1
			    FOR UPDATE`,
			activeSubsiteID,
		).Scan(&wfRaw, &waRaw, &wpRaw, &weRaw, &wwRaw, &wdRaw, &wUpdatedAt); err != nil {
			return nil, err
		}
		wFrozen = subsiteTrunc8(subsiteParseDecimal(wfRaw))
		wAvail = subsiteTrunc8(subsiteParseDecimal(waRaw))
		wPending = subsiteTrunc8(subsiteParseDecimal(wpRaw))
		wEarned = subsiteTrunc8(subsiteParseDecimal(weRaw))
		wWithdrawn = subsiteTrunc8(subsiteParseDecimal(wwRaw))
		wDebt = subsiteTrunc8(subsiteParseDecimal(wdRaw))
	} else if len(closedSubsiteIDs) > 0 {
		cwRows, cwErr := tx.QueryContext(ctx,
			`SELECT subsite_id, debt_balance::text FROM subsite_wallets WHERE subsite_id = ANY($1) ORDER BY subsite_id ASC FOR UPDATE`,
			pq.Array(closedSubsiteIDs),
		)
		if cwErr != nil {
			return nil, cwErr
		}
		for cwRows.Next() {
			var cw closedWalletRow
			var dRaw string
			if scanErr := cwRows.Scan(&cw.subsiteID, &dRaw); scanErr != nil {
				_ = cwRows.Close()
				return nil, scanErr
			}
			cw.debt = subsiteTrunc8(subsiteParseDecimal(dRaw))
			closedWallets = append(closedWallets, cw)
		}
		if rErr := cwRows.Err(); rErr != nil {
			_ = cwRows.Close()
			return nil, rErr
		}
		if closeErr := cwRows.Close(); closeErr != nil {
			return nil, closeErr
		}
	}

	// L5: Lock subsite_withdrawal_requests FOR UPDATE.
	var requestNo, amtRaw, status string
	var reqOwnerUserID int64
	var reviewedBy sql.NullInt64
	if err := tx.QueryRowContext(ctx,
		`SELECT request_no, owner_user_id, amount::text, status, reviewed_by
		   FROM subsite_withdrawal_requests
		  WHERE id = $1
		    AND source_type = 'affiliate'
		    AND subsite_id IS NULL
		    FOR UPDATE`,
		params.withdrawalID,
	).Scan(&requestNo, &reqOwnerUserID, &amtRaw, &status, &reviewedBy); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrWithdrawalNotFound
		}
		return nil, err
	}
	if !params.isAdmin && reqOwnerUserID != params.ownerUserID {
		return nil, service.ErrWithdrawalNotFound
	}
	if params.isAdmin {
		switch status {
		case service.SubsiteWithdrawalStatusPending:
		case service.SubsiteWithdrawalStatusApproved:
			// Allow any valid super-admin when reviewed_by IS NULL (system auto-approved
			// or original reviewer deleted via ON DELETE SET NULL); keep 409 lock when
			// explicitly claimed by another admin.
			if reviewedBy.Valid && reviewedBy.Int64 != params.adminUserID {
				return nil, service.ErrSubsiteWithdrawalClaimedByOther
			}
		default:
			return nil, service.ErrSubsiteWithdrawalStatusConflict
		}
	} else {
		if status != service.SubsiteWithdrawalStatusPending {
			return nil, service.ErrWithdrawalStatusConflict
		}
	}

	// L6: Lock users FOR UPDATE to auto-offset negative user balance first.
	var userBalRaw string
	if err := tx.QueryRowContext(ctx,
		`SELECT balance::text FROM users WHERE id = $1 FOR UPDATE`,
		params.ownerUserID,
	).Scan(&userBalRaw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrUserNotFound
		}
		return nil, err
	}

	amount := subsiteTrunc8(subsiteParseDecimal(amtRaw))
	avail := subsiteTrunc8(subsiteParseDecimal(availRaw))
	frozen := subsiteTrunc8(subsiteParseDecimal(frozenRaw))
	history := subsiteTrunc8(subsiteParseDecimal(historyRaw))
	pending := subsiteTrunc8(subsiteParseDecimal(pendingRaw))
	withdrawn := subsiteTrunc8(subsiteParseDecimal(withdrawnRaw))
	userBal := subsiteTrunc8(subsiteParseDecimal(userBalRaw))

	newPending := subsiteTrunc8(pending.Sub(amount))
	if newPending.IsNegative() {
		return nil, errors.New("aff_pending_withdrawal underflow on affiliate withdrawal refund")
	}

	// Gate C Step 1: auto-offset negative users.balance first.
	remaining := amount
	balanceOffset := decimal.Zero
	newUserBal := userBal
	if userBal.IsNegative() && remaining.IsPositive() {
		deficit := userBal.Neg()
		balanceOffset = subsiteTrunc8(decimal.Min(deficit, remaining))
		if balanceOffset.IsPositive() {
			affected, err := service.AddUserBalanceDecimalSQL(ctx, tx, params.ownerUserID, balanceOffset, false)
			if err != nil {
				return nil, fmt.Errorf("offset negative user balance on affiliate withdrawal refund: %w", err)
			}
			if affected == 0 {
				return nil, service.ErrUserNotFound
			}
			newUserBal = subsiteTrunc8(userBal.Add(balanceOffset))
			remaining = subsiteTrunc8(remaining.Sub(balanceOffset))
		}
	}

	// Update withdrawal status.
	actionTag := "cancel"
	if params.isAdmin {
		actionTag = "reject"
		if _, err := tx.ExecContext(ctx,
			`UPDATE subsite_withdrawal_requests
			    SET status = 'rejected',
			        reviewed_by = $1,
			        reviewed_at = NOW(),
			        reject_reason = $2,
			        admin_note = CASE WHEN $3 <> '' THEN $3 ELSE admin_note END,
			        updated_at = NOW()
			  WHERE id = $4`,
			params.adminUserID, params.rejectReason, params.adminNote, params.withdrawalID,
		); err != nil {
			return nil, err
		}
	} else {
		if _, err := tx.ExecContext(ctx,
			`UPDATE subsite_withdrawal_requests
			    SET status = 'cancelled',
			        updated_at = NOW()
			  WHERE id = $1`,
			params.withdrawalID,
		); err != nil {
			return nil, err
		}
	}

	// Gate C Step 2: route remainder to unified subsite wallet (if active/suspended owner)
	// or offset closed-subsite debt first before refunding to user_affiliates.aff_quota.
	var (
		outWallet         *service.SubsiteWallet
		routedToSubsiteID int64
	)
	if hasActiveSubsite && activeSubsiteID > 0 {
		if err := tx.QueryRowContext(ctx,
			`UPDATE user_affiliates
			    SET aff_pending_withdrawal = $1,
			        updated_at = NOW()
			  WHERE user_id = $2
			  RETURNING updated_at`,
			newPending.StringFixed(8),
			params.ownerUserID,
		).Scan(&affUpdatedAt); err != nil {
			return nil, err
		}

		if balanceOffset.IsPositive() {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO user_affiliate_ledger (
					user_id, action, amount, source_user_id, source_order_id,
					balance_after, aff_quota_after, aff_frozen_quota_after, aff_history_quota_after,
					wallet_target, wallet_subsite_id,
					created_at, updated_at
				) VALUES ($1, $2, $3, NULL, NULL, $4, $5, $6, $7, 'affiliate', NULL, NOW(), NOW())`,
				params.ownerUserID,
				service.AffiliateLedgerActionWithdrawalDebtOffset,
				balanceOffset.StringFixed(8),
				newUserBal.StringFixed(8),
				avail.StringFixed(8),
				frozen.StringFixed(8),
				history.StringFixed(8),
			); err != nil {
				return nil, err
			}
		}

		newWAvail := wAvail
		newWDebt := wDebt
		newWEarned := wEarned
		walletUpdatedAt := wUpdatedAt
		if remaining.IsPositive() {
			routedToSubsiteID = activeSubsiteID
			debtOffset := subsiteTrunc8(decimal.Min(wDebt, remaining))
			newWDebt = subsiteTrunc8(wDebt.Sub(debtOffset))
			newWAvail = subsiteTrunc8(wAvail.Add(remaining.Sub(debtOffset)))
			if newWDebt.IsPositive() && newWAvail.IsPositive() {
				extra := subsiteTrunc8(decimal.Min(newWDebt, newWAvail))
				newWDebt = subsiteTrunc8(newWDebt.Sub(extra))
				newWAvail = subsiteTrunc8(newWAvail.Sub(extra))
			}
			newWEarned = subsiteTrunc8(wEarned.Add(remaining))

			if err := tx.QueryRowContext(ctx,
				`UPDATE subsite_wallets
				    SET available_commission = $1,
				        debt_balance = $2,
				        total_earned = $3,
				        updated_at = NOW()
				  WHERE subsite_id = $4
				  RETURNING updated_at`,
				newWAvail.StringFixed(8),
				newWDebt.StringFixed(8),
				newWEarned.StringFixed(8),
				activeSubsiteID,
			).Scan(&walletUpdatedAt); err != nil {
				return nil, err
			}

			note := "affiliate withdrawal cancelled and merged into subsite wallet"
			if params.isAdmin {
				note = "affiliate withdrawal rejected and merged into subsite wallet: " + params.rejectReason
			}
			sourceRef := fmt.Sprintf("aff:withdrawal:%s:%s", requestNo, actionTag)
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO subsite_commission_ledger (
					subsite_id, source_type, source_ref_id, user_id,
					funding_scope, spread_amount, status, thaw_at, thawed_at, note
				) VALUES ($1, $2, $3, $4, $5, $6, $7, NOW(), NOW(), $8)
				ON CONFLICT (source_type, source_ref_id) DO NOTHING`,
				activeSubsiteID,
				service.SubsiteLedgerSourceAffiliateWalletMerge,
				sourceRef,
				params.ownerUserID,
				service.SubsiteCommissionFundingScopeAffiliate,
				remaining.StringFixed(8),
				service.SubsiteLedgerStatusThawed,
				note,
			); err != nil {
				return nil, err
			}

			if _, err := tx.ExecContext(ctx,
				`INSERT INTO user_affiliate_ledger (
					user_id, action, amount, source_user_id, source_order_id,
					balance_after, aff_quota_after, aff_frozen_quota_after, aff_history_quota_after,
					wallet_target, wallet_subsite_id,
					created_at, updated_at
				) VALUES ($1, $2, $3, NULL, NULL, $4, $5, $6, $7, 'subsite', $8, NOW(), NOW())`,
				params.ownerUserID,
				service.AffiliateLedgerActionWithdrawalRefundToSubsite,
				remaining.StringFixed(8),
				newUserBal.StringFixed(8),
				avail.StringFixed(8),
				frozen.StringFixed(8),
				history.StringFixed(8),
				activeSubsiteID,
			); err != nil {
				return nil, err
			}
		}

		outWallet = buildWalletSnapshot(activeSubsiteID, wFrozen, newWAvail, wPending, newWEarned, wWithdrawn, newWDebt, walletUpdatedAt)
	} else {
		// Offset any closed-subsite wallet debt_balance > 0 in ascending subsite_id order
		// before refunding remainder back to user_affiliates.aff_quota.
		closedDebtOffset := decimal.Zero
		for i := range closedWallets {
			if !remaining.IsPositive() {
				break
			}
			if !closedWallets[i].debt.IsPositive() {
				continue
			}
			off := subsiteTrunc8(decimal.Min(closedWallets[i].debt, remaining))
			if !off.IsPositive() {
				continue
			}
			newClosedDebt := subsiteTrunc8(closedWallets[i].debt.Sub(off))
			if _, err := tx.ExecContext(ctx,
				`UPDATE subsite_wallets
				    SET debt_balance = $1,
				        updated_at = NOW()
				  WHERE subsite_id = $2`,
				newClosedDebt.StringFixed(8),
				closedWallets[i].subsiteID,
			); err != nil {
				return nil, err
			}
			note := "affiliate withdrawal cancelled and auto-offset closed subsite debt"
			if params.isAdmin {
				note = "affiliate withdrawal rejected and auto-offset closed subsite debt: " + params.rejectReason
			}
			sourceRef := fmt.Sprintf("aff:withdrawal:%s:%s:closed_debt:%d", requestNo, actionTag, closedWallets[i].subsiteID)
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO subsite_commission_ledger (
					subsite_id, source_type, source_ref_id, user_id,
					funding_scope, spread_amount, status, thaw_at, thawed_at, note
				) VALUES ($1, $2, $3, $4, $5, $6, $7, NOW(), NOW(), $8)
				ON CONFLICT (source_type, source_ref_id) DO NOTHING`,
				closedWallets[i].subsiteID,
				service.SubsiteLedgerSourceAffiliateWalletMerge,
				sourceRef,
				params.ownerUserID,
				service.SubsiteCommissionFundingScopeAffiliate,
				off.StringFixed(8),
				service.SubsiteLedgerStatusSettled,
				note,
			); err != nil {
				return nil, err
			}
			closedWallets[i].debt = newClosedDebt
			closedDebtOffset = subsiteTrunc8(closedDebtOffset.Add(off))
			remaining = subsiteTrunc8(remaining.Sub(off))
		}

		remainingClosedDebt := decimal.Zero
		for i := range closedWallets {
			if closedWallets[i].debt.IsPositive() {
				remainingClosedDebt = subsiteTrunc8(remainingClosedDebt.Add(closedWallets[i].debt))
			}
		}

		newAvail := subsiteTrunc8(avail.Add(remaining))
		if err := tx.QueryRowContext(ctx,
			`UPDATE user_affiliates
			    SET aff_quota = $1,
			        aff_pending_withdrawal = $2,
			        updated_at = NOW()
			  WHERE user_id = $3
			  RETURNING updated_at`,
			newAvail.StringFixed(8),
			newPending.StringFixed(8),
			params.ownerUserID,
		).Scan(&affUpdatedAt); err != nil {
			return nil, err
		}

		if balanceOffset.IsPositive() {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO user_affiliate_ledger (
					user_id, action, amount, source_user_id, source_order_id,
					balance_after, aff_quota_after, aff_frozen_quota_after, aff_history_quota_after,
					wallet_target, wallet_subsite_id,
					created_at, updated_at
				) VALUES ($1, $2, $3, NULL, NULL, $4, $5, $6, $7, 'affiliate', NULL, NOW(), NOW())`,
				params.ownerUserID,
				service.AffiliateLedgerActionWithdrawalDebtOffset,
				balanceOffset.StringFixed(8),
				newUserBal.StringFixed(8),
				avail.StringFixed(8),
				frozen.StringFixed(8),
				history.StringFixed(8),
			); err != nil {
				return nil, err
			}
		}

		if closedDebtOffset.IsPositive() {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO user_affiliate_ledger (
					user_id, action, amount, source_user_id, source_order_id,
					balance_after, aff_quota_after, aff_frozen_quota_after, aff_history_quota_after,
					wallet_target, wallet_subsite_id,
					created_at, updated_at
				) VALUES ($1, $2, $3, NULL, NULL, $4, $5, $6, $7, 'affiliate', NULL, NOW(), NOW())`,
				params.ownerUserID,
				service.AffiliateLedgerActionWithdrawalDebtOffset,
				closedDebtOffset.StringFixed(8),
				newUserBal.StringFixed(8),
				avail.StringFixed(8),
				frozen.StringFixed(8),
				history.StringFixed(8),
			); err != nil {
				return nil, err
			}
		}

		if remaining.IsPositive() {
			if _, err := tx.ExecContext(ctx,
				`INSERT INTO user_affiliate_ledger (
					user_id, action, amount, source_user_id, source_order_id,
					balance_after, aff_quota_after, aff_frozen_quota_after, aff_history_quota_after,
					wallet_target, wallet_subsite_id,
					created_at, updated_at
				) VALUES ($1, $2, $3, NULL, NULL, $4, $5, $6, $7, 'affiliate', NULL, NOW(), NOW())`,
				params.ownerUserID,
				service.AffiliateLedgerActionWithdrawalRefund,
				remaining.StringFixed(8),
				newUserBal.StringFixed(8),
				newAvail.StringFixed(8),
				frozen.StringFixed(8),
				history.StringFixed(8),
			); err != nil {
				return nil, err
			}
		}

		totalRemainingDebt := remainingClosedDebt
		if newUserBal.IsNegative() {
			totalRemainingDebt = subsiteTrunc8(totalRemainingDebt.Add(newUserBal.Neg()))
		}
		outWallet = buildAffiliateWalletSnapshot(frozen, newAvail, newPending, history, withdrawn, totalRemainingDebt, affUpdatedAt)
	}

	updated, err := getWithdrawalByIDTx(ctx, tx, params.withdrawalID)
	if err != nil {
		return nil, err
	}
	ownerBalF, _ := newUserBal.Float64()
	offsetF, _ := balanceOffset.Float64()
	return &service.CancelAffiliateWithdrawalAtomicResult{
		Withdrawal:        updated,
		Wallet:            outWallet,
		OwnerBalance:      ownerBalF,
		BalanceOffset:     offsetF,
		RoutedToSubsiteID: routedToSubsiteID,
	}, nil
}

func (r *subsiteRepository) CancelAffiliateWithdrawalRequestAtomic(
	ctx context.Context,
	ownerUserID, withdrawalID int64,
) (*service.CancelAffiliateWithdrawalAtomicResult, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	res, err := r.refundAffiliateWithdrawalTx(ctx, tx, affiliateWithdrawalRefundParams{
		withdrawalID: withdrawalID,
		ownerUserID:  ownerUserID,
		isAdmin:      false,
	})
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return res, nil
}

func (r *subsiteRepository) ListAffiliateWithdrawals(
	ctx context.Context,
	ownerUserID int64,
	filter service.SubsiteWithdrawalFilter,
) ([]service.SubsiteWithdrawalRequest, *pagination.PaginationResult, error) {
	uid := ownerUserID
	filter.SourceType = service.WithdrawalSourceAffiliate
	filter.SubsiteID = nil
	filter.UserID = &uid
	return r.ListWithdrawalRequests(ctx, nil, filter)
}

func (r *subsiteRepository) GetAffiliateWithdrawalAlipayQRBlob(
	ctx context.Context,
	withdrawalID, ownerUserID int64,
) (*service.SubsitePayoutQRBlob, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	var blob service.SubsitePayoutQRBlob
	err := r.db.QueryRowContext(ctx,
		`SELECT snapshot_alipay_qr_data, snapshot_alipay_qr_mime, snapshot_alipay_qr_sha256,
		        snapshot_alipay_qr_width, snapshot_alipay_qr_height
		   FROM subsite_withdrawal_requests
		  WHERE id = $1
		    AND owner_user_id = $2
		    AND source_type = 'affiliate'
		    AND subsite_id IS NULL`,
		withdrawalID, ownerUserID,
	).Scan(&blob.Data, &blob.MIME, &blob.SHA256, &blob.Width, &blob.Height)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrAlipayQRNotFound
		}
		return nil, err
	}
	if len(blob.Data) == 0 || strings.TrimSpace(blob.MIME) == "" {
		return nil, service.ErrAlipayQRNotFound
	}
	return &blob, nil
}

func (r *subsiteRepository) GetAffiliateWithdrawalSummary(
	ctx context.Context,
	ownerUserID int64,
	minAmount float64,
) (*service.SubsiteOwnerWithdrawalSummary, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	out := &service.SubsiteOwnerWithdrawalSummary{
		MinWithdrawalAmount: minAmount,
	}
	if err := r.db.QueryRowContext(ctx,
		`SELECT COALESCE(ua.aff_quota, 0)::double precision,
		        COALESCE(ua.aff_frozen_quota, 0)::double precision,
		        COALESCE(ua.aff_pending_withdrawal, 0)::double precision,
		        COALESCE(ua.aff_total_withdrawn, 0)::double precision,
		        COALESCE((
		            SELECT SUM(amount)
		              FROM subsite_withdrawal_requests
		             WHERE owner_user_id = $1
		               AND source_type = 'affiliate'
		               AND status = 'paid'
		        ), 0)::double precision,
		        (
		            GREATEST(-COALESCE(u.balance, 0), 0)
		            + COALESCE((
		                SELECT SUM(cw.debt_balance)
		                  FROM subsites cs
		                  JOIN subsite_wallets cw ON cw.subsite_id = cs.id
		                 WHERE cs.owner_user_id = $1
		                   AND cs.status = 'closed'
		                   AND cw.debt_balance > 0
		            ), 0)
		        )::double precision,
		        COALESCE((
		            SELECT COUNT(*)
		              FROM subsite_withdrawal_requests
		             WHERE owner_user_id = $1
		               AND source_type = 'affiliate'
		               AND status IN ('pending', 'approved')
		        ), 0)
		   FROM (SELECT $1::bigint AS user_id) seed
		   LEFT JOIN user_affiliates ua ON ua.user_id = seed.user_id
		   LEFT JOIN users u ON u.id = seed.user_id`,
		ownerUserID,
	).Scan(
		&out.AvailableCommission,
		&out.FrozenCommission,
		&out.PendingWithdrawal,
		&out.TotalWithdrawn,
		&out.PaidWithdrawn,
		&out.DebtBalance,
		&out.PendingCount,
	); err != nil {
		return nil, err
	}
	out.ClawbackDeducted = 0
	return out, nil
}

func (r *subsiteRepository) GetAffiliateWithdrawalSnapshot(
	ctx context.Context,
	ownerUserID, unifiedSubsiteID int64,
) (*service.AffiliateWithdrawalUserSnapshot, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	snap := &service.AffiliateWithdrawalUserSnapshot{}
	if err := r.db.QueryRowContext(ctx,
		`SELECT EXISTS(
		            SELECT 1
		              FROM subsite_withdrawal_requests
		             WHERE owner_user_id = $1
		               AND source_type = 'affiliate'
		        ),
		        COALESCE((
		            SELECT COUNT(*)
		              FROM subsite_withdrawal_requests
		             WHERE owner_user_id = $1
		               AND source_type = 'affiliate'
		               AND status IN ('pending', 'approved')
		        ), 0),
		        COALESCE((
		            SELECT SUM(amount)
		              FROM subsite_withdrawal_requests
		             WHERE owner_user_id = $1
		               AND source_type = 'affiliate'
		               AND status = 'paid'
		        ), 0)::double precision,
		        (
		            GREATEST(-COALESCE((SELECT balance FROM users WHERE id = $1), 0), 0)
		            + COALESCE((
		                SELECT SUM(cw.debt_balance)
		                  FROM subsites cs
		                  JOIN subsite_wallets cw ON cw.subsite_id = cs.id
		                 WHERE cs.owner_user_id = $1
		                   AND cs.status = 'closed'
		                   AND cw.debt_balance > 0
		            ), 0)
		        )::double precision`,
		ownerUserID,
	).Scan(
		&snap.HasWithdrawalHistory,
		&snap.LegacyPendingWithdrawalCount,
		&snap.PaidWithdrawn,
		&snap.DebtBalance,
	); err != nil {
		return nil, err
	}
	snap.ClawbackDeducted = 0

	if unifiedSubsiteID > 0 {
		w, err := r.GetWalletBySubsiteID(ctx, unifiedSubsiteID)
		if err != nil {
			return nil, err
		}
		if w == nil {
			w = &service.SubsiteWallet{SubsiteID: unifiedSubsiteID}
		}
		snap.UnifiedWalletSummary = &service.AffiliateUnifiedWalletSummary{
			AvailableCommission: w.AvailableCommission,
			FrozenCommission:    w.FrozenCommission,
			PendingWithdrawal:   w.PendingWithdrawal,
			TotalWithdrawn:      w.TotalWithdrawn,
			PaidWithdrawn:       w.PaidWithdrawn,
			ClawbackDeducted:    w.ClawbackDeducted,
			DebtBalance:         w.DebtBalance,
		}
	}
	return snap, nil
}

func (r *subsiteRepository) GetAdminWithdrawalSummaryWithFilter(
	ctx context.Context,
	filter service.SubsiteWithdrawalFilter,
) (*service.SubsiteAdminWithdrawalSummary, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	baseWhere := []string{"TRUE"}
	args := []any{}
	if filter.SubsiteID != nil && *filter.SubsiteID > 0 {
		args = append(args, *filter.SubsiteID)
		baseWhere = append(baseWhere, fmt.Sprintf("subsite_id = $%d", len(args)))
	}
	if filter.UserID != nil && *filter.UserID > 0 {
		args = append(args, *filter.UserID)
		baseWhere = append(baseWhere, fmt.Sprintf("owner_user_id = $%d", len(args)))
	}

	sourceType := strings.ToLower(strings.TrimSpace(filter.SourceType))
	sourceCond := "TRUE"
	if sourceType == service.WithdrawalSourceSubsite || sourceType == service.WithdrawalSourceAffiliate {
		args = append(args, sourceType)
		sourceCond = fmt.Sprintf("COALESCE(source_type, 'subsite') = $%d", len(args))
	}

	query := fmt.Sprintf(
		`SELECT COUNT(*) FILTER (WHERE status = 'pending' AND %s),
		        COUNT(*) FILTER (WHERE status = 'approved' AND %s),
		        COALESCE(SUM(amount) FILTER (WHERE status = 'pending' AND %s), 0)::double precision,
		        COALESCE(SUM(amount) FILTER (WHERE status = 'approved' AND %s), 0)::double precision,
		        COALESCE(SUM(amount) FILTER (WHERE status = 'paid' AND %s), 0)::double precision,
		        COUNT(*) FILTER (WHERE status = 'pending' AND COALESCE(source_type, 'subsite') = 'subsite'),
		        COUNT(*) FILTER (WHERE status = 'pending' AND COALESCE(source_type, 'subsite') = 'affiliate')
		   FROM subsite_withdrawal_requests
		  WHERE %s`,
		sourceCond, sourceCond, sourceCond, sourceCond, sourceCond,
		strings.Join(baseWhere, " AND "),
	)

	var out service.SubsiteAdminWithdrawalSummary
	if err := r.db.QueryRowContext(ctx, query, args...).Scan(
		&out.PendingCount,
		&out.ApprovedCount,
		&out.PendingAmount,
		&out.ApprovedAmount,
		&out.PaidTotalAmount,
		&out.SubsitePendingCount,
		&out.AffiliatePendingCount,
	); err != nil {
		return nil, err
	}
	return &out, nil
}
