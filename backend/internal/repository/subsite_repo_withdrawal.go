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
	"github.com/shopspring/decimal"
)

var (
	_ service.SubsiteWithdrawalRepository = (*subsiteRepository)(nil)
	_ service.PayoutWithdrawalRepository  = (*subsiteRepository)(nil)
)

const subsiteWithdrawalSelectCols = `
	SELECT w.id,
	       w.request_no,
	       COALESCE(w.source_type, 'subsite'),
	       w.subsite_id,
	       COALESCE(s.site_name, ''),
	       w.owner_user_id,
	       COALESCE(ou.email, ''),
	       COALESCE(ou.username, ''),
	       CASE
	           WHEN COALESCE(w.source_type, 'subsite') = 'affiliate' THEN
	               (GREATEST(-COALESCE(ou.balance, 0), 0) + COALESCE((
	                   SELECT SUM(cw.debt_balance)
	                     FROM subsites cs
	                     JOIN subsite_wallets cw ON cw.subsite_id = cs.id
	                    WHERE cs.owner_user_id = w.owner_user_id
	                      AND cw.debt_balance > 0
	               ), 0))::double precision
	           ELSE
	               (COALESCE(sw.debt_balance, 0) + GREATEST(-COALESCE(ou.balance, 0), 0))::double precision
	       END,
	       w.amount::double precision,
	       w.payout_method,
	       w.snapshot_usdt_network,
	       w.snapshot_usdt_address,
	       w.snapshot_usdt_label,
	       w.snapshot_alipay_account_name,
	       (w.snapshot_alipay_qr_data IS NOT NULL AND OCTET_LENGTH(w.snapshot_alipay_qr_data) > 0),
	       w.snapshot_alipay_qr_mime,
	       w.snapshot_alipay_qr_sha256,
	       w.owner_note,
	       w.status,
	       w.reviewed_by,
	       COALESCE(ru.email, ''),
	       w.reviewed_at,
	       w.paid_by,
	       COALESCE(pu.email, ''),
	       w.paid_at,
	       w.payout_reference,
	       w.admin_note,
	       w.reject_reason,
	       w.created_at,
	       w.updated_at
	  FROM subsite_withdrawal_requests w
	  LEFT JOIN subsites s ON s.id = w.subsite_id
	  LEFT JOIN subsite_wallets sw ON sw.subsite_id = w.subsite_id
	  LEFT JOIN users ou ON ou.id = w.owner_user_id
	  LEFT JOIN users ru ON ru.id = w.reviewed_by
	  LEFT JOIN users pu ON pu.id = w.paid_by`

func scanSubsiteWithdrawalRow(scanner interface{ Scan(...any) error }) (*service.SubsiteWithdrawalRequest, error) {
	var item service.SubsiteWithdrawalRequest
	var subsiteID, reviewedBy, paidBy sql.NullInt64
	var reviewedAt, paidAt sql.NullTime
	if err := scanner.Scan(
		&item.ID,
		&item.RequestNo,
		&item.SourceType,
		&subsiteID,
		&item.SubsiteName,
		&item.OwnerUserID,
		&item.OwnerEmail,
		&item.OwnerUsername,
		&item.OwnerDebtBalance,
		&item.Amount,
		&item.PayoutMethod,
		&item.SnapshotUSDTNetwork,
		&item.SnapshotUSDTAddress,
		&item.SnapshotUSDTLabel,
		&item.SnapshotAlipayAccountName,
		&item.HasSnapshotAlipayQR,
		&item.SnapshotAlipayQRMIME,
		&item.SnapshotAlipayQRSHA256,
		&item.OwnerNote,
		&item.Status,
		&reviewedBy,
		&item.ReviewedByEmail,
		&reviewedAt,
		&paidBy,
		&item.PaidByEmail,
		&paidAt,
		&item.PayoutReference,
		&item.AdminNote,
		&item.RejectReason,
		&item.CreatedAt,
		&item.UpdatedAt,
	); err != nil {
		return nil, err
	}
	if subsiteID.Valid {
		item.SubsiteID = subsiteID.Int64
	}
	if strings.TrimSpace(item.SourceType) == "" {
		item.SourceType = service.SubsiteWithdrawalSourceSubsite
	}
	if reviewedBy.Valid {
		v := reviewedBy.Int64
		item.ReviewedBy = &v
	}
	if reviewedAt.Valid {
		t := reviewedAt.Time
		item.ReviewedAt = &t
	}
	if paidBy.Valid {
		v := paidBy.Int64
		item.PaidBy = &v
	}
	if paidAt.Valid {
		t := paidAt.Time
		item.PaidAt = &t
	}
	return &item, nil
}

func scanSubsitePayoutAccountRow(scanner interface{ Scan(...any) error }) (*service.SubsitePayoutAccount, error) {
	var acc service.SubsitePayoutAccount
	var qrUpdatedAt, lastVerifiedAt sql.NullTime
	if err := scanner.Scan(
		&acc.SubsiteID,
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

const subsitePayoutAccountMetaSelectCols = `
	SELECT subsite_id,
	       usdt_network,
	       usdt_address,
	       usdt_label,
	       alipay_account_name,
	       alipay_qr_mime,
	       alipay_qr_sha256,
	       alipay_qr_size_bytes,
	       alipay_qr_width,
	       alipay_qr_height,
	       alipay_qr_updated_at,
	       last_verified_method,
	       last_verified_at,
	       created_at,
	       updated_at
	  FROM subsite_payout_accounts`

const userPayoutAccountMetaSelectCols = `
	SELECT user_id,
	       usdt_network,
	       usdt_address,
	       usdt_label,
	       alipay_account_name,
	       alipay_qr_mime,
	       alipay_qr_sha256,
	       alipay_qr_size_bytes,
	       alipay_qr_width,
	       alipay_qr_height,
	       alipay_qr_updated_at,
	       last_verified_method,
	       last_verified_at,
	       created_at,
	       updated_at
	  FROM user_payout_accounts`

const seedUserPayoutAccountFromSubsiteSQL = `
INSERT INTO user_payout_accounts (
	user_id, usdt_network, usdt_address, usdt_label,
	alipay_account_name, alipay_qr_data, alipay_qr_mime, alipay_qr_sha256,
	alipay_qr_size_bytes, alipay_qr_width, alipay_qr_height, alipay_qr_updated_at,
	last_verified_method, last_verified_at, created_at, updated_at
)
SELECT $1,
       COALESCE(spa.usdt_network, ''),
       COALESCE(spa.usdt_address, ''),
       COALESCE(spa.usdt_label, ''),
       COALESCE(spa.alipay_account_name, ''),
       spa.alipay_qr_data,
       COALESCE(spa.alipay_qr_mime, ''),
       COALESCE(spa.alipay_qr_sha256, ''),
       COALESCE(spa.alipay_qr_size_bytes, 0),
       COALESCE(spa.alipay_qr_width, 0),
       COALESCE(spa.alipay_qr_height, 0),
       spa.alipay_qr_updated_at,
       COALESCE(spa.last_verified_method, ''),
       spa.last_verified_at,
       COALESCE(spa.created_at, NOW()),
       COALESCE(spa.updated_at, NOW())
  FROM (SELECT 1) AS _seed
  LEFT JOIN subsite_payout_accounts spa ON spa.subsite_id = $2
ON CONFLICT (user_id) DO NOTHING`

func (r *subsiteRepository) GetPayoutAccount(ctx context.Context, subsiteID int64) (*service.SubsitePayoutAccount, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	// Freshness-arbitrated read across user_payout_accounts (primary) and
	// subsite_payout_accounts (legacy): picks whichever row has the newer
	// updated_at (breaking ties in favor of user_payout_accounts) so blue-green
	// canary writes on old binaries never return stale payout destinations.
	acc, err := scanSubsitePayoutAccountRow(r.db.QueryRowContext(ctx,
		`SELECT subsite_id, usdt_network, usdt_address, usdt_label,
		        alipay_account_name, alipay_qr_mime, alipay_qr_sha256,
		        alipay_qr_size_bytes, alipay_qr_width, alipay_qr_height,
		        alipay_qr_updated_at, last_verified_method, last_verified_at,
		        created_at, updated_at
		   FROM (
		        SELECT s.id AS subsite_id, upa.usdt_network, upa.usdt_address, upa.usdt_label,
		               upa.alipay_account_name, upa.alipay_qr_mime, upa.alipay_qr_sha256,
		               upa.alipay_qr_size_bytes, upa.alipay_qr_width, upa.alipay_qr_height,
		               upa.alipay_qr_updated_at, upa.last_verified_method, upa.last_verified_at,
		               upa.created_at, upa.updated_at, 0 AS source_prio
		          FROM subsites s
		          JOIN user_payout_accounts upa ON upa.user_id = s.owner_user_id
		         WHERE s.id = $1
		        UNION ALL
		        SELECT spa.subsite_id, spa.usdt_network, spa.usdt_address, spa.usdt_label,
		               spa.alipay_account_name, spa.alipay_qr_mime, spa.alipay_qr_sha256,
		               spa.alipay_qr_size_bytes, spa.alipay_qr_width, spa.alipay_qr_height,
		               spa.alipay_qr_updated_at, spa.last_verified_method, spa.last_verified_at,
		               spa.created_at, spa.updated_at, 1 AS source_prio
		          FROM subsite_payout_accounts spa
		         WHERE spa.subsite_id = $1
		   ) merged
		  ORDER BY updated_at DESC, source_prio ASC
		  LIMIT 1`,
		subsiteID,
	))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return &service.SubsitePayoutAccount{SubsiteID: subsiteID}, nil
		}
		return nil, err
	}
	return acc, nil
}

func (r *subsiteRepository) GetPayoutAlipayQRBlob(ctx context.Context, subsiteID int64) (*service.SubsitePayoutQRBlob, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	var blob service.SubsitePayoutQRBlob
	// Freshness-arbitrated read: selects the newest row overall BEFORE checking
	// QR presence so clearing QR on an old canary binary cannot resurrect an older QR.
	err := r.db.QueryRowContext(ctx,
		`SELECT alipay_qr_data, alipay_qr_mime, alipay_qr_sha256, alipay_qr_width, alipay_qr_height
		   FROM (
		        SELECT upa.alipay_qr_data, upa.alipay_qr_mime, upa.alipay_qr_sha256,
		               upa.alipay_qr_width, upa.alipay_qr_height, upa.updated_at, 0 AS source_prio
		          FROM subsites s
		          JOIN user_payout_accounts upa ON upa.user_id = s.owner_user_id
		         WHERE s.id = $1
		        UNION ALL
		        SELECT spa.alipay_qr_data, spa.alipay_qr_mime, spa.alipay_qr_sha256,
		               spa.alipay_qr_width, spa.alipay_qr_height, spa.updated_at, 1 AS source_prio
		          FROM subsite_payout_accounts spa
		         WHERE spa.subsite_id = $1
		   ) merged
		  ORDER BY updated_at DESC, source_prio ASC
		  LIMIT 1`,
		subsiteID,
	).Scan(&blob.Data, &blob.MIME, &blob.SHA256, &blob.Width, &blob.Height)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrSubsiteAlipayQRNotFound
		}
		return nil, err
	}
	if len(blob.Data) == 0 || strings.TrimSpace(blob.MIME) == "" {
		return nil, service.ErrSubsiteAlipayQRNotFound
	}
	return &blob, nil
}

func (r *subsiteRepository) UpsertPayoutAccount(ctx context.Context, subsiteID int64, patch service.SubsitePayoutAccountPatch) (*service.SubsitePayoutAccount, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	// L1: Resolve owner_user_id under subsites FOR SHARE before payout account locks.
	var ownerUserID int64
	if err := tx.QueryRowContext(ctx,
		`SELECT owner_user_id FROM subsites WHERE id = $1 FOR SHARE`,
		subsiteID,
	).Scan(&ownerUserID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrSubsiteNotFound
		}
		return nil, err
	}

	// L5a: Seed user_payout_accounts with ALL columns from subsite_payout_accounts
	// (prevents wiping unpatched fields/QR on first write) and lock FOR UPDATE first.
	var curUser *service.SubsitePayoutAccount
	if ownerUserID > 0 {
		if _, err := tx.ExecContext(ctx, seedUserPayoutAccountFromSubsiteSQL, ownerUserID, subsiteID); err != nil {
			return nil, err
		}
		curUser, err = scanSubsitePayoutAccountRow(tx.QueryRowContext(ctx,
			userPayoutAccountMetaSelectCols+` WHERE user_id = $1 FOR UPDATE`,
			ownerUserID,
		))
		if err != nil {
			return nil, err
		}
	}

	// L5b: Ensure & lock legacy subsite_payout_accounts for dual-write parity.
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO subsite_payout_accounts (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`,
		subsiteID,
	); err != nil {
		return nil, err
	}
	curSub, err := scanSubsitePayoutAccountRow(tx.QueryRowContext(ctx,
		subsitePayoutAccountMetaSelectCols+` WHERE subsite_id = $1 FOR UPDATE`,
		subsiteID,
	))
	if err != nil {
		return nil, err
	}

	cur := curUser
	subIsNewer := curUser == nil || curSub.UpdatedAt.After(curUser.UpdatedAt)
	if subIsNewer {
		cur = curSub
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
	if ownerUserID > 0 {
		if patch.ClearAlipayQR {
			updated, err = scanSubsitePayoutAccountRow(tx.QueryRowContext(ctx,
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
				usdtNetwork, usdtAddress, usdtLabel, alipayName, patch.VerifiedMethod, verifiedAt, ownerUserID,
			))
		} else if subIsNewer {
			// Carry over fresher Alipay QR fields written on an older canary binary.
			updated, err = scanSubsitePayoutAccountRow(tx.QueryRowContext(ctx,
				`UPDATE user_payout_accounts upa
				    SET usdt_network = $1,
				        usdt_address = $2,
				        usdt_label = $3,
				        alipay_account_name = $4,
				        alipay_qr_data = spa.alipay_qr_data,
				        alipay_qr_mime = spa.alipay_qr_mime,
				        alipay_qr_sha256 = spa.alipay_qr_sha256,
				        alipay_qr_size_bytes = spa.alipay_qr_size_bytes,
				        alipay_qr_width = spa.alipay_qr_width,
				        alipay_qr_height = spa.alipay_qr_height,
				        alipay_qr_updated_at = spa.alipay_qr_updated_at,
				        last_verified_method = $5,
				        last_verified_at = $6,
				        updated_at = NOW()
				   FROM subsite_payout_accounts spa
				  WHERE upa.user_id = $7
				    AND spa.subsite_id = $8
				  RETURNING upa.user_id, upa.usdt_network, upa.usdt_address, upa.usdt_label,
				            upa.alipay_account_name, upa.alipay_qr_mime, upa.alipay_qr_sha256,
				            upa.alipay_qr_size_bytes, upa.alipay_qr_width, upa.alipay_qr_height,
				            upa.alipay_qr_updated_at, upa.last_verified_method, upa.last_verified_at,
				            upa.created_at, upa.updated_at`,
				usdtNetwork, usdtAddress, usdtLabel, alipayName, patch.VerifiedMethod, verifiedAt, ownerUserID, subsiteID,
			))
		} else {
			updated, err = scanSubsitePayoutAccountRow(tx.QueryRowContext(ctx,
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
				usdtNetwork, usdtAddress, usdtLabel, alipayName, patch.VerifiedMethod, verifiedAt, ownerUserID,
			))
		}
		if err != nil {
			return nil, err
		}
		updated.SubsiteID = subsiteID
	}

	var updatedSub *service.SubsitePayoutAccount
	if patch.ClearAlipayQR {
		updatedSub, err = scanSubsitePayoutAccountRow(tx.QueryRowContext(ctx,
			`UPDATE subsite_payout_accounts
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
			  WHERE subsite_id = $7
			  RETURNING subsite_id, usdt_network, usdt_address, usdt_label,
			            alipay_account_name, alipay_qr_mime, alipay_qr_sha256,
			            alipay_qr_size_bytes, alipay_qr_width, alipay_qr_height,
			            alipay_qr_updated_at, last_verified_method, last_verified_at,
			            created_at, updated_at`,
			usdtNetwork, usdtAddress, usdtLabel, alipayName, patch.VerifiedMethod, verifiedAt, subsiteID,
		))
	} else {
		updatedSub, err = scanSubsitePayoutAccountRow(tx.QueryRowContext(ctx,
			`UPDATE subsite_payout_accounts
			    SET usdt_network = $1,
			        usdt_address = $2,
			        usdt_label = $3,
			        alipay_account_name = $4,
			        last_verified_method = $5,
			        last_verified_at = $6,
			        updated_at = NOW()
			  WHERE subsite_id = $7
			  RETURNING subsite_id, usdt_network, usdt_address, usdt_label,
			            alipay_account_name, alipay_qr_mime, alipay_qr_sha256,
			            alipay_qr_size_bytes, alipay_qr_width, alipay_qr_height,
			            alipay_qr_updated_at, last_verified_method, last_verified_at,
			            created_at, updated_at`,
			usdtNetwork, usdtAddress, usdtLabel, alipayName, patch.VerifiedMethod, verifiedAt, subsiteID,
		))
	}
	if err != nil {
		return nil, err
	}
	if updated == nil {
		updated = updatedSub
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return updated, nil
}

func (r *subsiteRepository) UpsertPayoutAlipayQR(ctx context.Context, subsiteID int64, update service.SubsitePayoutAlipayQRUpdate) (*service.SubsitePayoutAccount, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	// L1: subsites FOR SHARE
	var ownerUserID int64
	if err := tx.QueryRowContext(ctx,
		`SELECT owner_user_id FROM subsites WHERE id = $1 FOR SHARE`,
		subsiteID,
	).Scan(&ownerUserID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrSubsiteNotFound
		}
		return nil, err
	}

	verifiedAt := update.VerifiedAt
	if verifiedAt.IsZero() {
		verifiedAt = r.now().UTC()
	}

	// L5a: Seed user_payout_accounts with ALL columns from subsite_payout_accounts
	// before applying the QR update so existing USDT fields are never wiped on first write.
	var curUser *service.SubsitePayoutAccount
	if ownerUserID > 0 {
		if _, err := tx.ExecContext(ctx, seedUserPayoutAccountFromSubsiteSQL, ownerUserID, subsiteID); err != nil {
			return nil, err
		}
		curUser, err = scanSubsitePayoutAccountRow(tx.QueryRowContext(ctx,
			userPayoutAccountMetaSelectCols+` WHERE user_id = $1 FOR UPDATE`,
			ownerUserID,
		))
		if err != nil {
			return nil, err
		}
	}

	// L5b: Ensure & lock legacy subsite_payout_accounts in canonical L5a -> L5b order.
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO subsite_payout_accounts (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`,
		subsiteID,
	); err != nil {
		return nil, err
	}
	curSub, err := scanSubsitePayoutAccountRow(tx.QueryRowContext(ctx,
		subsitePayoutAccountMetaSelectCols+` WHERE subsite_id = $1 FOR UPDATE`,
		subsiteID,
	))
	if err != nil {
		return nil, err
	}

	cur := curUser
	if curUser == nil || curSub.UpdatedAt.After(curUser.UpdatedAt) {
		cur = curSub
	}
	alipayName := cur.AlipayAccountName
	if update.SetAlipayName {
		alipayName = update.AlipayAccountName
	}

	var userAcc *service.SubsitePayoutAccount
	if ownerUserID > 0 {
		userAcc, err = scanSubsitePayoutAccountRow(tx.QueryRowContext(ctx,
			`UPDATE user_payout_accounts
			    SET usdt_network = $1,
			        usdt_address = $2,
			        usdt_label = $3,
			        alipay_account_name = $4,
			        alipay_qr_data = $5,
			        alipay_qr_mime = $6,
			        alipay_qr_sha256 = $7,
			        alipay_qr_size_bytes = $8,
			        alipay_qr_width = $9,
			        alipay_qr_height = $10,
			        alipay_qr_updated_at = NOW(),
			        last_verified_method = $11,
			        last_verified_at = $12,
			        updated_at = NOW()
			  WHERE user_id = $13
			  RETURNING user_id, usdt_network, usdt_address, usdt_label,
			            alipay_account_name, alipay_qr_mime, alipay_qr_sha256,
			            alipay_qr_size_bytes, alipay_qr_width, alipay_qr_height,
			            alipay_qr_updated_at, last_verified_method, last_verified_at,
			            created_at, updated_at`,
			cur.USDTNetwork,
			cur.USDTAddress,
			cur.USDTLabel,
			alipayName,
			update.QR.Data,
			update.QR.MIME,
			update.QR.SHA256,
			update.QR.SizeBytes,
			update.QR.Width,
			update.QR.Height,
			update.VerifiedMethod,
			verifiedAt,
			ownerUserID,
		))
		if err != nil {
			return nil, err
		}
		userAcc.SubsiteID = subsiteID
	}

	subAcc, err := scanSubsitePayoutAccountRow(tx.QueryRowContext(ctx,
		`UPDATE subsite_payout_accounts
		    SET usdt_network = $1,
		        usdt_address = $2,
		        usdt_label = $3,
		        alipay_account_name = $4,
		        alipay_qr_data = $5,
		        alipay_qr_mime = $6,
		        alipay_qr_sha256 = $7,
		        alipay_qr_size_bytes = $8,
		        alipay_qr_width = $9,
		        alipay_qr_height = $10,
		        alipay_qr_updated_at = NOW(),
		        last_verified_method = $11,
		        last_verified_at = $12,
		        updated_at = NOW()
		  WHERE subsite_id = $13
		  RETURNING subsite_id, usdt_network, usdt_address, usdt_label,
		            alipay_account_name, alipay_qr_mime, alipay_qr_sha256,
		            alipay_qr_size_bytes, alipay_qr_width, alipay_qr_height,
		            alipay_qr_updated_at, last_verified_method, last_verified_at,
		            created_at, updated_at`,
		cur.USDTNetwork,
		cur.USDTAddress,
		cur.USDTLabel,
		alipayName,
		update.QR.Data,
		update.QR.MIME,
		update.QR.SHA256,
		update.QR.SizeBytes,
		update.QR.Width,
		update.QR.Height,
		update.VerifiedMethod,
		verifiedAt,
		subsiteID,
	))
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	if userAcc != nil {
		return userAcc, nil
	}
	return subAcc, nil
}

func getWithdrawalByIDTx(ctx context.Context, tx *sql.Tx, withdrawalID int64) (*service.SubsiteWithdrawalRequest, error) {
	item, err := scanSubsiteWithdrawalRow(tx.QueryRowContext(ctx,
		subsiteWithdrawalSelectCols+` WHERE w.id = $1`,
		withdrawalID,
	))
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrSubsiteWithdrawalNotFound
		}
		return nil, err
	}
	return item, nil
}

func buildWalletSnapshot(subsiteID int64, frozen, avail, pending, totalEarned, totalWithdrawn, debt decimal.Decimal, updatedAt time.Time) *service.SubsiteWallet {
	frozenF, _ := frozen.Float64()
	availF, _ := avail.Float64()
	pendingF, _ := pending.Float64()
	earnedF, _ := totalEarned.Float64()
	withdrawnF, _ := totalWithdrawn.Float64()
	debtF, _ := debt.Float64()
	return &service.SubsiteWallet{
		SubsiteID:           subsiteID,
		FrozenCommission:    frozenF,
		AvailableCommission: availF,
		PendingWithdrawal:   pendingF,
		TotalEarned:         earnedF,
		TotalWithdrawn:      withdrawnF,
		DebtBalance:         debtF,
		UpdatedAt:           updatedAt,
	}
}

// CreateWithdrawalRequestAtomic locks in canonical order:
// subsites FOR SHARE -> subsite_wallets FOR UPDATE -> subsite_withdrawal_requests / subsite_payout_accounts FOR SHARE.
func (r *subsiteRepository) CreateWithdrawalRequestAtomic(
	ctx context.Context,
	input service.CreateSubsiteWithdrawalAtomicInput,
) (*service.CreateSubsiteWithdrawalAtomicResult, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	amount := subsiteTrunc8(input.Amount)
	minAmount := subsiteTrunc8(input.MinAmount)
	if !amount.IsPositive() {
		return nil, service.ErrSubsiteWithdrawalAmountInvalid
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	// Lock 1: subsites FOR SHARE
	var subStatus string
	var ownerUserID int64
	if err := tx.QueryRowContext(ctx,
		`SELECT status, owner_user_id FROM subsites WHERE id = $1 FOR SHARE`,
		input.SubsiteID,
	).Scan(&subStatus, &ownerUserID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrSubsiteNotFound
		}
		return nil, err
	}
	if subStatus != service.SubsiteStatusActive {
		return nil, service.ErrSubsiteInactive
	}
	if ownerUserID != input.OwnerUserID {
		return nil, service.ErrSubsiteNotFound
	}

	// Lock 2: subsite_wallets FOR UPDATE (also serializes concurrent idempotency-key submits for this subsite)
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`,
		input.SubsiteID,
	); err != nil {
		return nil, err
	}
	var frozenRaw, availRaw, pendingRaw, earnedRaw, withdrawnRaw, debtRaw string
	var walletUpdatedAt time.Time
	if err := tx.QueryRowContext(ctx,
		`SELECT frozen_commission::text, available_commission::text, pending_withdrawal::text,
		        total_earned::text, total_withdrawn::text, debt_balance::text, updated_at
		   FROM subsite_wallets
		  WHERE subsite_id = $1
		    FOR UPDATE`,
		input.SubsiteID,
	).Scan(&frozenRaw, &availRaw, &pendingRaw, &earnedRaw, &withdrawnRaw, &debtRaw, &walletUpdatedAt); err != nil {
		return nil, err
	}

	frozen := subsiteTrunc8(subsiteParseDecimal(frozenRaw))
	avail := subsiteTrunc8(subsiteParseDecimal(availRaw))
	pending := subsiteTrunc8(subsiteParseDecimal(pendingRaw))
	earned := subsiteTrunc8(subsiteParseDecimal(earnedRaw))
	withdrawn := subsiteTrunc8(subsiteParseDecimal(withdrawnRaw))
	debt := subsiteTrunc8(subsiteParseDecimal(debtRaw))

	// Lock 3a: idempotency deduplication under wallet lock
	if input.IdempotencyKey != "" {
		var existingID int64
		var existingAmtRaw, existingMethod string
		idemErr := tx.QueryRowContext(ctx,
			`SELECT id, amount::text, payout_method
			   FROM subsite_withdrawal_requests
			  WHERE subsite_id = $1 AND idempotency_key = $2
			    FOR UPDATE`,
			input.SubsiteID, input.IdempotencyKey,
		).Scan(&existingID, &existingAmtRaw, &existingMethod)
		if idemErr == nil {
			if !subsiteTrunc8(subsiteParseDecimal(existingAmtRaw)).Equal(amount) || existingMethod != input.PayoutMethod {
				return nil, service.ErrSubsiteWithdrawalIdempotencyConflict
			}
			existing, getErr := getWithdrawalByIDTx(ctx, tx, existingID)
			if getErr != nil {
				return nil, getErr
			}
			if commitErr := tx.Commit(); commitErr != nil {
				return nil, commitErr
			}
			return &service.CreateSubsiteWithdrawalAtomicResult{
				Withdrawal:       existing,
				Wallet:           buildWalletSnapshot(input.SubsiteID, frozen, avail, pending, earned, withdrawn, debt, walletUpdatedAt),
				IdempotentReplay: true,
			}, nil
		}
		if !errors.Is(idemErr, sql.ErrNoRows) {
			return nil, idemErr
		}
	}

	if !amount.Equal(amount.Truncate(0)) {
		return nil, service.ErrSubsiteWithdrawalAmountPrecision
	}
	if minAmount.IsPositive() && amount.LessThan(minAmount) {
		return nil, service.ErrSubsiteWithdrawalAmountTooLow
	}
	if debt.IsPositive() {
		return nil, service.ErrSubsiteWithdrawalDebtExists
	}
	if avail.LessThan(amount) {
		return nil, service.ErrSubsiteInsufficientBalance
	}

	// Lock 3b (L5a -> L5b): Lock user_payout_accounts FOR SHARE then subsite_payout_accounts
	// FOR SHARE and pick whichever row has the newer updated_at (blue-green canary safety
	// against stale payout destination if an old binary updated subsite_payout_accounts).
	type payoutSnapshotRow struct {
		usdtNet, usdtAddr, usdtLabel string
		alipayName, alipayMIME       string
		alipaySHA                    string
		alipayQRData                 []byte
		alipayQRSize                 int
		alipayQRW, alipayQRH         int
		updatedAt                    time.Time
		found                        bool
	}
	var userSnap, subSnap payoutSnapshotRow
	userPayoutErr := tx.QueryRowContext(ctx,
		`SELECT usdt_network, usdt_address, usdt_label,
		        alipay_account_name, alipay_qr_data, alipay_qr_mime, alipay_qr_sha256,
		        alipay_qr_size_bytes, alipay_qr_width, alipay_qr_height, updated_at
		   FROM user_payout_accounts
		  WHERE user_id = $1
		    FOR SHARE`,
		ownerUserID,
	).Scan(
		&userSnap.usdtNet, &userSnap.usdtAddr, &userSnap.usdtLabel,
		&userSnap.alipayName, &userSnap.alipayQRData, &userSnap.alipayMIME, &userSnap.alipaySHA,
		&userSnap.alipayQRSize, &userSnap.alipayQRW, &userSnap.alipayQRH, &userSnap.updatedAt,
	)
	if userPayoutErr == nil {
		userSnap.found = true
	} else if !errors.Is(userPayoutErr, sql.ErrNoRows) {
		return nil, userPayoutErr
	}

	subPayoutErr := tx.QueryRowContext(ctx,
		`SELECT usdt_network, usdt_address, usdt_label,
		        alipay_account_name, alipay_qr_data, alipay_qr_mime, alipay_qr_sha256,
		        alipay_qr_size_bytes, alipay_qr_width, alipay_qr_height, updated_at
		   FROM subsite_payout_accounts
		  WHERE subsite_id = $1
		    FOR SHARE`,
		input.SubsiteID,
	).Scan(
		&subSnap.usdtNet, &subSnap.usdtAddr, &subSnap.usdtLabel,
		&subSnap.alipayName, &subSnap.alipayQRData, &subSnap.alipayMIME, &subSnap.alipaySHA,
		&subSnap.alipayQRSize, &subSnap.alipayQRW, &subSnap.alipayQRH, &subSnap.updatedAt,
	)
	if subPayoutErr == nil {
		subSnap.found = true
	} else if !errors.Is(subPayoutErr, sql.ErrNoRows) {
		return nil, subPayoutErr
	}

	// Lock 4 (L6): Lock users FOR SHARE to ensure negative user balance cannot
	// bypass Gate A on subsite commission withdrawals.
	var ownerBalRaw string
	if err := tx.QueryRowContext(ctx,
		`SELECT balance::text FROM users WHERE id = $1 FOR SHARE`,
		ownerUserID,
	).Scan(&ownerBalRaw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrUserNotFound
		}
		return nil, err
	}
	if subsiteTrunc8(subsiteParseDecimal(ownerBalRaw)).IsNegative() {
		return nil, service.ErrSubsiteWithdrawalDebtExists
	}

	if !userSnap.found && !subSnap.found {
		return nil, service.ErrSubsitePayoutMethodNotConfigured
	}
	chosen := userSnap
	if !userSnap.found || (subSnap.found && subSnap.updatedAt.After(userSnap.updatedAt)) {
		chosen = subSnap
	}
	usdtNet, usdtAddr, usdtLabel := chosen.usdtNet, chosen.usdtAddr, chosen.usdtLabel
	alipayName, alipayQRData, alipayMIME, alipaySHA := chosen.alipayName, chosen.alipayQRData, chosen.alipayMIME, chosen.alipaySHA
	alipayQRSize, alipayQRW, alipayQRH := chosen.alipayQRSize, chosen.alipayQRW, chosen.alipayQRH

	var snapUSDTNet, snapUSDTAddr, snapUSDTLabel string
	var snapAlipayName, snapAlipayMIME, snapAlipaySHA string
	var snapAlipayData []byte
	var snapAlipayW, snapAlipayH int

	switch input.PayoutMethod {
	case service.SubsitePayoutMethodUSDT:
		if strings.TrimSpace(usdtNet) == "" || strings.TrimSpace(usdtAddr) == "" {
			return nil, service.ErrSubsitePayoutMethodNotConfigured
		}
		if input.ExpectedPayoutVersion != "" {
			liveVersion := service.ComputeSubsitePayoutVersion(service.SubsitePayoutMethodUSDT, usdtNet, usdtAddr, usdtLabel, "", "")
			if liveVersion != input.ExpectedPayoutVersion {
				return nil, service.ErrSubsitePayoutAccountChanged
			}
		}
		snapUSDTNet = usdtNet
		snapUSDTAddr = usdtAddr
		snapUSDTLabel = usdtLabel
	case service.SubsitePayoutMethodAlipay:
		if len(alipayQRData) == 0 || alipayQRSize <= 0 || strings.TrimSpace(alipayMIME) == "" || strings.TrimSpace(alipaySHA) == "" {
			return nil, service.ErrSubsitePayoutMethodNotConfigured
		}
		if input.ExpectedPayoutVersion != "" {
			liveVersion := service.ComputeSubsitePayoutVersion(service.SubsitePayoutMethodAlipay, "", "", "", alipayName, alipaySHA)
			if liveVersion != input.ExpectedPayoutVersion {
				return nil, service.ErrSubsitePayoutAccountChanged
			}
		}
		snapAlipayName = alipayName
		snapAlipayData = alipayQRData
		snapAlipayMIME = alipayMIME
		snapAlipaySHA = alipaySHA
		snapAlipayW = alipayQRW
		snapAlipayH = alipayQRH
	default:
		return nil, service.ErrSubsitePayoutMethodInvalid
	}

	var snapAlipayDataArg any
	if len(snapAlipayData) > 0 {
		snapAlipayDataArg = snapAlipayData
	}

	insertSQL := `INSERT INTO subsite_withdrawal_requests (
			request_no, subsite_id, owner_user_id, idempotency_key, amount, payout_method,
			snapshot_usdt_network, snapshot_usdt_address, snapshot_usdt_label,
			snapshot_alipay_account_name, snapshot_alipay_qr_data, snapshot_alipay_qr_mime,
			snapshot_alipay_qr_sha256, snapshot_alipay_qr_width, snapshot_alipay_qr_height,
			owner_note, status
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, 'pending')
		RETURNING id`
	if input.AutoApprove {
		insertSQL = `INSERT INTO subsite_withdrawal_requests (
			request_no, subsite_id, owner_user_id, idempotency_key, amount, payout_method,
			snapshot_usdt_network, snapshot_usdt_address, snapshot_usdt_label,
			snapshot_alipay_account_name, snapshot_alipay_qr_data, snapshot_alipay_qr_mime,
			snapshot_alipay_qr_sha256, snapshot_alipay_qr_width, snapshot_alipay_qr_height,
			owner_note, status, reviewed_by, reviewed_at
		) VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, $16, 'approved', NULL, NOW())
		RETURNING id`
	}

	var withdrawalID int64
	if err := tx.QueryRowContext(ctx,
		insertSQL,
		input.RequestNo,
		input.SubsiteID,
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
		`UPDATE subsite_wallets
		    SET available_commission = $1,
		        pending_withdrawal = $2,
		        updated_at = NOW()
		  WHERE subsite_id = $3
		  RETURNING updated_at`,
		newAvail.StringFixed(8),
		newPending.StringFixed(8),
		input.SubsiteID,
	).Scan(&walletUpdatedAt); err != nil {
		return nil, err
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO subsite_commission_ledger (
			subsite_id, source_type, source_ref_id, user_id, spread_amount, status, note
		) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		input.SubsiteID,
		service.SubsiteLedgerSourceWithdrawalRequest,
		input.RequestNo,
		input.OwnerUserID,
		amount.Neg().StringFixed(8),
		service.SubsiteLedgerStatusSettled,
		fmt.Sprintf("commission withdrawal request (%s)", input.PayoutMethod),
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
	return &service.CreateSubsiteWithdrawalAtomicResult{
		Withdrawal: created,
		Wallet:     buildWalletSnapshot(input.SubsiteID, frozen, newAvail, newPending, earned, withdrawn, debt, walletUpdatedAt),
	}, nil
}

// CancelWithdrawalRequestAtomic locks in canonical order:
// subsites FOR SHARE -> subsite_wallets FOR UPDATE -> subsite_withdrawal_requests FOR UPDATE.
func (r *subsiteRepository) CancelWithdrawalRequestAtomic(
	ctx context.Context,
	subsiteID, ownerUserID, withdrawalID int64,
) (*service.CancelSubsiteWithdrawalAtomicResult, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	// Lock 1: subsites FOR SHARE
	var subStatus string
	if err := tx.QueryRowContext(ctx,
		`SELECT status FROM subsites WHERE id = $1 FOR SHARE`,
		subsiteID,
	).Scan(&subStatus); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrSubsiteNotFound
		}
		return nil, err
	}

	// Lock 2: subsite_wallets FOR UPDATE
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`,
		subsiteID,
	); err != nil {
		return nil, err
	}
	var frozenRaw, availRaw, pendingRaw, earnedRaw, withdrawnRaw, debtRaw string
	if err := tx.QueryRowContext(ctx,
		`SELECT frozen_commission::text, available_commission::text, pending_withdrawal::text,
		        total_earned::text, total_withdrawn::text, debt_balance::text
		   FROM subsite_wallets
		  WHERE subsite_id = $1
		    FOR UPDATE`,
		subsiteID,
	).Scan(&frozenRaw, &availRaw, &pendingRaw, &earnedRaw, &withdrawnRaw, &debtRaw); err != nil {
		return nil, err
	}

	// Lock 3: subsite_withdrawal_requests FOR UPDATE (scoped to subsite_id)
	var requestNo, amtRaw, status string
	var reqOwnerID int64
	if err := tx.QueryRowContext(ctx,
		`SELECT request_no, owner_user_id, amount::text, status
		   FROM subsite_withdrawal_requests
		  WHERE id = $1 AND subsite_id = $2
		    FOR UPDATE`,
		withdrawalID, subsiteID,
	).Scan(&requestNo, &reqOwnerID, &amtRaw, &status); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrSubsiteWithdrawalNotFound
		}
		return nil, err
	}
	if status != service.SubsiteWithdrawalStatusPending {
		return nil, service.ErrSubsiteWithdrawalStatusConflict
	}

	// Lock 4 (L6): Lock users FOR UPDATE so any negative owner balance is
	// auto-offset after subsite_wallets.debt_balance before crediting available_commission.
	ledgerUserID := reqOwnerID
	if ledgerUserID <= 0 {
		ledgerUserID = ownerUserID
	}
	var userBalRaw string
	if err := tx.QueryRowContext(ctx,
		`SELECT balance::text FROM users WHERE id = $1 FOR UPDATE`,
		ledgerUserID,
	).Scan(&userBalRaw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrUserNotFound
		}
		return nil, err
	}

	amount := subsiteTrunc8(subsiteParseDecimal(amtRaw))
	frozen := subsiteTrunc8(subsiteParseDecimal(frozenRaw))
	avail := subsiteTrunc8(subsiteParseDecimal(availRaw))
	pending := subsiteTrunc8(subsiteParseDecimal(pendingRaw))
	earned := subsiteTrunc8(subsiteParseDecimal(earnedRaw))
	withdrawn := subsiteTrunc8(subsiteParseDecimal(withdrawnRaw))
	debt := subsiteTrunc8(subsiteParseDecimal(debtRaw))
	userBal := subsiteTrunc8(subsiteParseDecimal(userBalRaw))

	newPending := subsiteTrunc8(pending.Sub(amount))
	if newPending.IsNegative() {
		return nil, errors.New("pending_withdrawal underflow on withdrawal refund")
	}
	subDebtOffset := subsiteTrunc8(decimal.Min(debt, amount))
	newDebt := subsiteTrunc8(debt.Sub(subDebtOffset))
	remaining := subsiteTrunc8(amount.Sub(subDebtOffset))

	balanceOffset := decimal.Zero
	newUserBal := userBal
	if userBal.IsNegative() && remaining.IsPositive() {
		balanceOffset = subsiteTrunc8(decimal.Min(userBal.Neg(), remaining))
		if balanceOffset.IsPositive() {
			affected, addErr := service.AddUserBalanceDecimalSQL(ctx, tx, ledgerUserID, balanceOffset, false)
			if addErr != nil {
				return nil, fmt.Errorf("offset negative user balance on subsite withdrawal cancel: %w", addErr)
			}
			if affected == 0 {
				return nil, service.ErrUserNotFound
			}
			newUserBal = subsiteTrunc8(userBal.Add(balanceOffset))
			remaining = subsiteTrunc8(remaining.Sub(balanceOffset))
		}
	}

	newAvail := subsiteTrunc8(avail.Add(remaining))
	if newDebt.IsPositive() && newAvail.IsPositive() {
		settle := subsiteTrunc8(decimal.Min(newDebt, newAvail))
		newAvail = subsiteTrunc8(newAvail.Sub(settle))
		newDebt = subsiteTrunc8(newDebt.Sub(settle))
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE subsite_withdrawal_requests
		    SET status = 'cancelled',
		        updated_at = NOW()
		  WHERE id = $1`,
		withdrawalID,
	); err != nil {
		return nil, err
	}

	var walletUpdatedAt time.Time
	if err := tx.QueryRowContext(ctx,
		`UPDATE subsite_wallets
		    SET available_commission = $1,
		        pending_withdrawal = $2,
		        debt_balance = $3,
		        updated_at = NOW()
		  WHERE subsite_id = $4
		  RETURNING updated_at`,
		newAvail.StringFixed(8),
		newPending.StringFixed(8),
		newDebt.StringFixed(8),
		subsiteID,
	).Scan(&walletUpdatedAt); err != nil {
		return nil, err
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO subsite_commission_ledger (
			subsite_id, source_type, source_ref_id, user_id, spread_amount, status, note
		) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		subsiteID,
		service.SubsiteLedgerSourceWithdrawalRefund,
		requestNo+":cancel",
		ledgerUserID,
		amount.StringFixed(8),
		service.SubsiteLedgerStatusSettled,
		"commission withdrawal cancelled by owner",
	); err != nil {
		return nil, err
	}

	if balanceOffset.IsPositive() {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO subsite_commission_ledger (
				subsite_id, source_type, source_ref_id, user_id, spread_amount, status, note
			) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			subsiteID,
			service.SubsiteLedgerSourceTransferToBalance,
			requestNo+":cancel:debt_offset",
			ledgerUserID,
			balanceOffset.Neg().StringFixed(8),
			service.SubsiteLedgerStatusSettled,
			"auto-offset negative owner balance on withdrawal cancel",
		); err != nil {
			return nil, err
		}
	}

	updated, err := getWithdrawalByIDTx(ctx, tx, withdrawalID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	newUserBalF, _ := newUserBal.Float64()
	offsetF, _ := balanceOffset.Float64()
	return &service.CancelSubsiteWithdrawalAtomicResult{
		Withdrawal:    updated,
		Wallet:        buildWalletSnapshot(subsiteID, frozen, newAvail, newPending, earned, withdrawn, newDebt, walletUpdatedAt),
		OwnerBalance:  newUserBalF,
		BalanceOffset: offsetF,
	}, nil
}

// ApproveWithdrawalRequestAtomic exclusively claims and locks a pending withdrawal
// (pending -> approved) before finance transfers funds externally. Direct pending -> paid
// shortcuts are forbidden so an owner cannot cancel while a manual payout is underway.
//
// Gate B (Anti-Arbitrage): locks the live wallet BEFORE locking subsite_withdrawal_requests
// and rejects with 409 WITHDRAWAL_DEBT_EXISTS whenever outstanding debt exists:
//   - source_type='subsite':   subsite_wallets.debt_balance > 0
//   - source_type='affiliate': users.balance < 0 OR any owned subsite's subsite_wallets.debt_balance > 0
func (r *subsiteRepository) ApproveWithdrawalRequestAtomic(
	ctx context.Context,
	withdrawalID, adminUserID int64,
	markPaid bool,
	payoutReference, adminNote string,
) (*service.SubsiteWithdrawalRequest, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	if markPaid {
		return nil, service.ErrSubsiteWithdrawalApproveFirstRequired
	}
	if adminUserID <= 0 {
		return nil, service.ErrSubsiteWithdrawalClaimedByOther
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	// Non-locking lookup of immutable routing fields so wallets are locked BEFORE the withdrawal row.
	var sourceType string
	var subsiteIDNull sql.NullInt64
	var ownerUserID int64
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(source_type, 'subsite'), subsite_id, owner_user_id
		   FROM subsite_withdrawal_requests
		  WHERE id = $1`,
		withdrawalID,
	).Scan(&sourceType, &subsiteIDNull, &ownerUserID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrSubsiteWithdrawalNotFound
		}
		return nil, err
	}

	switch strings.ToLower(strings.TrimSpace(sourceType)) {
	case service.SubsiteWithdrawalSourceAffiliate:
		if subsiteIDNull.Valid {
			return nil, service.ErrSubsiteWithdrawalNotFound
		}
		// Canonical lock order: L1 subsites(SHARE) -> L2 user_affiliates(UPDATE) ->
		// L4 subsite_wallets(SHARE, if any) -> L5 subsite_withdrawal_requests(UPDATE) -> L6 users(SHARE).
		ownedSubsiteIDs, err := lockOwnedSubsiteIDsShareTx(ctx, tx, ownerUserID)
		if err != nil {
			return nil, err
		}
		var affPendingRaw string
		if err := tx.QueryRowContext(ctx,
			`SELECT aff_pending_withdrawal::text
			   FROM user_affiliates
			  WHERE user_id = $1
			    FOR UPDATE`,
			ownerUserID,
		).Scan(&affPendingRaw); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		ownedSubsiteDebt, err := sumSubsiteWalletsDebtShareTx(ctx, tx, ownedSubsiteIDs)
		if err != nil {
			return nil, err
		}

		var status string
		if err := tx.QueryRowContext(ctx,
			`SELECT status
			   FROM subsite_withdrawal_requests
			  WHERE id = $1
			    AND source_type = 'affiliate'
			    AND subsite_id IS NULL
			    FOR UPDATE`,
			withdrawalID,
		).Scan(&status); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, service.ErrSubsiteWithdrawalNotFound
			}
			return nil, err
		}

		var userBalRaw string
		if err := tx.QueryRowContext(ctx,
			`SELECT balance::text FROM users WHERE id = $1 FOR SHARE`,
			ownerUserID,
		).Scan(&userBalRaw); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, service.ErrUserNotFound
			}
			return nil, err
		}
		if status != service.SubsiteWithdrawalStatusPending {
			return nil, service.ErrSubsiteWithdrawalStatusConflict
		}
		userBal := subsiteTrunc8(subsiteParseDecimal(userBalRaw))
		if userBal.IsNegative() || ownedSubsiteDebt.IsPositive() {
			return nil, service.ErrWithdrawalApproveDebtExists
		}

	default:
		if !subsiteIDNull.Valid || subsiteIDNull.Int64 <= 0 {
			return nil, service.ErrSubsiteWithdrawalNotFound
		}
		subsiteID := subsiteIDNull.Int64
		// L4: lock subsite_wallets BEFORE L5 subsite_withdrawal_requests.
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`,
			subsiteID,
		); err != nil {
			return nil, err
		}
		var debtRaw string
		if err := tx.QueryRowContext(ctx,
			`SELECT debt_balance::text
			   FROM subsite_wallets
			  WHERE subsite_id = $1
			    FOR UPDATE`,
			subsiteID,
		).Scan(&debtRaw); err != nil {
			return nil, err
		}

		var status string
		if err := tx.QueryRowContext(ctx,
			`SELECT status
			   FROM subsite_withdrawal_requests
			  WHERE id = $1
			    AND source_type = 'subsite'
			    AND subsite_id = $2
			    FOR UPDATE`,
			withdrawalID, subsiteID,
		).Scan(&status); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, service.ErrSubsiteWithdrawalNotFound
			}
			return nil, err
		}
		if status != service.SubsiteWithdrawalStatusPending {
			return nil, service.ErrSubsiteWithdrawalStatusConflict
		}
		var ownerBalRaw string
		if err := tx.QueryRowContext(ctx,
			`SELECT balance::text FROM users WHERE id = $1 FOR SHARE`,
			ownerUserID,
		).Scan(&ownerBalRaw); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, service.ErrUserNotFound
			}
			return nil, err
		}
		if subsiteTrunc8(subsiteParseDecimal(debtRaw)).IsPositive() || subsiteTrunc8(subsiteParseDecimal(ownerBalRaw)).IsNegative() {
			return nil, service.ErrWithdrawalApproveDebtExists
		}
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE subsite_withdrawal_requests
		    SET status = 'approved',
		        reviewed_by = $1,
		        reviewed_at = NOW(),
		        admin_note = CASE WHEN $2 <> '' THEN $2 ELSE admin_note END,
		        updated_at = NOW()
		  WHERE id = $3`,
		adminUserID, adminNote, withdrawalID,
	); err != nil {
		return nil, err
	}
	updated, err := getWithdrawalByIDTx(ctx, tx, withdrawalID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return updated, nil
}

// MarkWithdrawalRequestPaidAtomic transitions approved -> paid (requiring exclusive
// settlement claim ownership when reviewed_by is non-null, while allowing any valid
// super-admin to complete system auto-approved or deleted-admin reviewed_by IS NULL
// requests), re-checks Gate B real-time debt inside the transaction lock, and moves
// pending_withdrawal -> total_withdrawn under canonical lock order for both subsite
// and affiliate withdrawals.
func (r *subsiteRepository) MarkWithdrawalRequestPaidAtomic(
	ctx context.Context,
	withdrawalID, adminUserID int64,
	payoutReference, adminNote string,
) (*service.SubsiteWithdrawalRequest, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	if adminUserID <= 0 {
		return nil, service.ErrSubsiteWithdrawalClaimedByOther
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	// Non-locking lookup of immutable routing fields so wallet/affiliate row is locked first.
	var sourceType string
	var subsiteIDNull sql.NullInt64
	var ownerUserID int64
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(source_type, 'subsite'), subsite_id, owner_user_id
		   FROM subsite_withdrawal_requests
		  WHERE id = $1`,
		withdrawalID,
	).Scan(&sourceType, &subsiteIDNull, &ownerUserID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrSubsiteWithdrawalNotFound
		}
		return nil, err
	}

	if strings.EqualFold(strings.TrimSpace(sourceType), service.SubsiteWithdrawalSourceAffiliate) {
		if subsiteIDNull.Valid {
			return nil, service.ErrSubsiteWithdrawalNotFound
		}
		// Canonical lock order: L1 subsites(SHARE) -> L2 user_affiliates(UPDATE) ->
		// L4 subsite_wallets(SHARE, if any) -> L5 subsite_withdrawal_requests(UPDATE) -> L6 users(SHARE).
		ownedSubsiteIDs, err := lockOwnedSubsiteIDsShareTx(ctx, tx, ownerUserID)
		if err != nil {
			return nil, err
		}
		var pendingRaw, withdrawnRaw string
		if err := tx.QueryRowContext(ctx,
			`SELECT aff_pending_withdrawal::text, aff_total_withdrawn::text
			   FROM user_affiliates
			  WHERE user_id = $1
			    FOR UPDATE`,
			ownerUserID,
		).Scan(&pendingRaw, &withdrawnRaw); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, service.ErrSubsiteWithdrawalNotFound
			}
			return nil, err
		}
		ownedSubsiteDebt, err := sumSubsiteWalletsDebtShareTx(ctx, tx, ownedSubsiteIDs)
		if err != nil {
			return nil, err
		}

		var amtRaw, status string
		var reviewedBy sql.NullInt64
		if err := tx.QueryRowContext(ctx,
			`SELECT amount::text, status, reviewed_by
			   FROM subsite_withdrawal_requests
			  WHERE id = $1
			    AND source_type = 'affiliate'
			    AND subsite_id IS NULL
			    FOR UPDATE`,
			withdrawalID,
		).Scan(&amtRaw, &status, &reviewedBy); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, service.ErrSubsiteWithdrawalNotFound
			}
			return nil, err
		}
		if status == service.SubsiteWithdrawalStatusPending {
			return nil, service.ErrSubsiteWithdrawalApproveFirstRequired
		}
		if status != service.SubsiteWithdrawalStatusApproved {
			return nil, service.ErrSubsiteWithdrawalStatusConflict
		}
		if reviewedBy.Valid && reviewedBy.Int64 != adminUserID {
			return nil, service.ErrSubsiteWithdrawalClaimedByOther
		}

		// L6 + Gate B: re-check live negative balance & owned subsite debt before confirming payout.
		var userBalRaw string
		if err := tx.QueryRowContext(ctx,
			`SELECT balance::text FROM users WHERE id = $1 FOR SHARE`,
			ownerUserID,
		).Scan(&userBalRaw); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, service.ErrUserNotFound
			}
			return nil, err
		}
		userBal := subsiteTrunc8(subsiteParseDecimal(userBalRaw))
		if userBal.IsNegative() || ownedSubsiteDebt.IsPositive() {
			return nil, service.ErrWithdrawalApproveDebtExists
		}

		amount := subsiteTrunc8(subsiteParseDecimal(amtRaw))
		pending := subsiteTrunc8(subsiteParseDecimal(pendingRaw))
		withdrawn := subsiteTrunc8(subsiteParseDecimal(withdrawnRaw))
		newPending := subsiteTrunc8(pending.Sub(amount))
		if newPending.IsNegative() {
			return nil, errors.New("aff_pending_withdrawal underflow on affiliate withdrawal payout")
		}
		newWithdrawn := subsiteTrunc8(withdrawn.Add(amount))

		if _, err := tx.ExecContext(ctx,
			`UPDATE subsite_withdrawal_requests
			    SET status = 'paid',
			        reviewed_by = COALESCE(reviewed_by, $1),
			        reviewed_at = COALESCE(reviewed_at, NOW()),
			        paid_by = $1,
			        paid_at = NOW(),
			        payout_reference = CASE WHEN $2 <> '' THEN $2 ELSE payout_reference END,
			        admin_note = CASE WHEN $3 <> '' THEN $3 ELSE admin_note END,
			        updated_at = NOW()
			  WHERE id = $4`,
			adminUserID, payoutReference, adminNote, withdrawalID,
		); err != nil {
			return nil, err
		}

		if _, err := tx.ExecContext(ctx,
			`UPDATE user_affiliates
			    SET aff_pending_withdrawal = $1,
			        aff_total_withdrawn = $2,
			        updated_at = NOW()
			  WHERE user_id = $3`,
			newPending.StringFixed(8),
			newWithdrawn.StringFixed(8),
			ownerUserID,
		); err != nil {
			return nil, err
		}

		updated, err := getWithdrawalByIDTx(ctx, tx, withdrawalID)
		if err != nil {
			return nil, err
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return updated, nil
	}

	if !subsiteIDNull.Valid || subsiteIDNull.Int64 <= 0 {
		return nil, service.ErrSubsiteWithdrawalNotFound
	}
	subsiteID := subsiteIDNull.Int64

	// Canonical lock order: L4 subsite_wallets(UPDATE) -> L5 subsite_withdrawal_requests(UPDATE) -> L6 users(SHARE).
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`,
		subsiteID,
	); err != nil {
		return nil, err
	}
	var pendingRaw, withdrawnRaw, debtRaw string
	if err := tx.QueryRowContext(ctx,
		`SELECT pending_withdrawal::text, total_withdrawn::text, debt_balance::text
		   FROM subsite_wallets
		  WHERE subsite_id = $1
		    FOR UPDATE`,
		subsiteID,
	).Scan(&pendingRaw, &withdrawnRaw, &debtRaw); err != nil {
		return nil, err
	}

	var amtRaw, status string
	var reviewedBy sql.NullInt64
	if err := tx.QueryRowContext(ctx,
		`SELECT amount::text, status, reviewed_by
		   FROM subsite_withdrawal_requests
		  WHERE id = $1 AND subsite_id = $2
		    FOR UPDATE`,
		withdrawalID, subsiteID,
	).Scan(&amtRaw, &status, &reviewedBy); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrSubsiteWithdrawalNotFound
		}
		return nil, err
	}
	if status == service.SubsiteWithdrawalStatusPending {
		return nil, service.ErrSubsiteWithdrawalApproveFirstRequired
	}
	if status != service.SubsiteWithdrawalStatusApproved {
		return nil, service.ErrSubsiteWithdrawalStatusConflict
	}
	if reviewedBy.Valid && reviewedBy.Int64 != adminUserID {
		return nil, service.ErrSubsiteWithdrawalClaimedByOther
	}

	// L6 + Gate B: re-check subsite debt_balance and owner users.balance before confirming payout.
	var ownerBalRaw string
	if err := tx.QueryRowContext(ctx,
		`SELECT balance::text FROM users WHERE id = $1 FOR SHARE`,
		ownerUserID,
	).Scan(&ownerBalRaw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrUserNotFound
		}
		return nil, err
	}
	if subsiteTrunc8(subsiteParseDecimal(debtRaw)).IsPositive() || subsiteTrunc8(subsiteParseDecimal(ownerBalRaw)).IsNegative() {
		return nil, service.ErrWithdrawalApproveDebtExists
	}

	amount := subsiteTrunc8(subsiteParseDecimal(amtRaw))
	pending := subsiteTrunc8(subsiteParseDecimal(pendingRaw))
	withdrawn := subsiteTrunc8(subsiteParseDecimal(withdrawnRaw))
	newPending := subsiteTrunc8(pending.Sub(amount))
	if newPending.IsNegative() {
		return nil, errors.New("pending_withdrawal underflow on withdrawal payout")
	}
	newWithdrawn := subsiteTrunc8(withdrawn.Add(amount))

	if _, err := tx.ExecContext(ctx,
		`UPDATE subsite_withdrawal_requests
		    SET status = 'paid',
		        reviewed_by = COALESCE(reviewed_by, $1),
		        reviewed_at = COALESCE(reviewed_at, NOW()),
		        paid_by = $1,
		        paid_at = NOW(),
		        payout_reference = CASE WHEN $2 <> '' THEN $2 ELSE payout_reference END,
		        admin_note = CASE WHEN $3 <> '' THEN $3 ELSE admin_note END,
		        updated_at = NOW()
		  WHERE id = $4`,
		adminUserID, payoutReference, adminNote, withdrawalID,
	); err != nil {
		return nil, err
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE subsite_wallets
		    SET pending_withdrawal = $1,
		        total_withdrawn = $2,
		        updated_at = NOW()
		  WHERE subsite_id = $3`,
		newPending.StringFixed(8),
		newWithdrawn.StringFixed(8),
		subsiteID,
	); err != nil {
		return nil, err
	}

	updated, err := getWithdrawalByIDTx(ctx, tx, withdrawalID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return updated, nil
}

// RejectWithdrawalRequestAtomic transitions pending|approved -> rejected and
// executes Gate C refund accounting for both subsite and affiliate withdrawals.
func (r *subsiteRepository) RejectWithdrawalRequestAtomic(
	ctx context.Context,
	withdrawalID, adminUserID int64,
	rejectReason, adminNote string,
) (*service.SubsiteWithdrawalRequest, error) {
	res, err := r.RejectWithdrawalRequestAtomicWithEffect(ctx, withdrawalID, adminUserID, rejectReason, adminNote)
	if err != nil {
		return nil, err
	}
	if res == nil {
		return nil, service.ErrSubsiteWithdrawalNotFound
	}
	return res.Withdrawal, nil
}

// RejectWithdrawalRequestAtomicWithEffect performs atomic rejection under Gate C
// and returns any committed negative-balance offset so callers can synchronize
// Redis live balance and invalidate auth caches via a detached context.
func (r *subsiteRepository) RejectWithdrawalRequestAtomicWithEffect(
	ctx context.Context,
	withdrawalID, adminUserID int64,
	rejectReason, adminNote string,
) (*service.RejectWithdrawalAtomicResult, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	if strings.TrimSpace(rejectReason) == "" {
		return nil, service.ErrSubsiteWithdrawalRejectReasonRequired
	}
	if adminUserID <= 0 {
		return nil, service.ErrSubsiteWithdrawalClaimedByOther
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var sourceType string
	var subsiteIDNull sql.NullInt64
	var ownerUserID int64
	if err := tx.QueryRowContext(ctx,
		`SELECT COALESCE(source_type, 'subsite'), subsite_id, owner_user_id
		   FROM subsite_withdrawal_requests
		  WHERE id = $1`,
		withdrawalID,
	).Scan(&sourceType, &subsiteIDNull, &ownerUserID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrSubsiteWithdrawalNotFound
		}
		return nil, err
	}

	if strings.EqualFold(strings.TrimSpace(sourceType), service.SubsiteWithdrawalSourceAffiliate) {
		if subsiteIDNull.Valid {
			return nil, service.ErrSubsiteWithdrawalNotFound
		}
		refundRes, err := r.refundAffiliateWithdrawalTx(ctx, tx, affiliateWithdrawalRefundParams{
			withdrawalID: withdrawalID,
			ownerUserID:  ownerUserID,
			adminUserID:  adminUserID,
			isAdmin:      true,
			rejectReason: rejectReason,
			adminNote:    adminNote,
		})
		if err != nil {
			return nil, err
		}
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return &service.RejectWithdrawalAtomicResult{
			Withdrawal:        refundRes.Withdrawal,
			BalanceOffset:     refundRes.BalanceOffset,
			RoutedToSubsiteID: refundRes.RoutedToSubsiteID,
		}, nil
	}

	if !subsiteIDNull.Valid || subsiteIDNull.Int64 <= 0 {
		return nil, service.ErrSubsiteWithdrawalNotFound
	}
	subsiteID := subsiteIDNull.Int64

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO subsite_wallets (subsite_id) VALUES ($1) ON CONFLICT (subsite_id) DO NOTHING`,
		subsiteID,
	); err != nil {
		return nil, err
	}
	var availRaw, pendingRaw, debtRaw string
	if err := tx.QueryRowContext(ctx,
		`SELECT available_commission::text, pending_withdrawal::text, debt_balance::text
		   FROM subsite_wallets
		  WHERE subsite_id = $1
		    FOR UPDATE`,
		subsiteID,
	).Scan(&availRaw, &pendingRaw, &debtRaw); err != nil {
		return nil, err
	}

	var requestNo, amtRaw, status string
	var reqOwnerUserID int64
	var reviewedBy sql.NullInt64
	if err := tx.QueryRowContext(ctx,
		`SELECT request_no, owner_user_id, amount::text, status, reviewed_by
		   FROM subsite_withdrawal_requests
		  WHERE id = $1 AND subsite_id = $2
		    FOR UPDATE`,
		withdrawalID, subsiteID,
	).Scan(&requestNo, &reqOwnerUserID, &amtRaw, &status, &reviewedBy); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrSubsiteWithdrawalNotFound
		}
		return nil, err
	}
	switch status {
	case service.SubsiteWithdrawalStatusPending:
	case service.SubsiteWithdrawalStatusApproved:
		// Allow any valid super-admin when reviewed_by IS NULL (system auto-approved
		// or original reviewer deleted via ON DELETE SET NULL); keep 409 lock when
		// explicitly claimed by another admin.
		if reviewedBy.Valid && reviewedBy.Int64 != adminUserID {
			return nil, service.ErrSubsiteWithdrawalClaimedByOther
		}
	default:
		return nil, service.ErrSubsiteWithdrawalStatusConflict
	}

	// L6: Lock owner users row FOR UPDATE to auto-offset negative balance after subsite debt_balance.
	targetOwnerID := reqOwnerUserID
	if targetOwnerID <= 0 {
		targetOwnerID = ownerUserID
	}
	var userBalRaw string
	if err := tx.QueryRowContext(ctx,
		`SELECT balance::text FROM users WHERE id = $1 FOR UPDATE`,
		targetOwnerID,
	).Scan(&userBalRaw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrUserNotFound
		}
		return nil, err
	}

	amount := subsiteTrunc8(subsiteParseDecimal(amtRaw))
	avail := subsiteTrunc8(subsiteParseDecimal(availRaw))
	pending := subsiteTrunc8(subsiteParseDecimal(pendingRaw))
	debt := subsiteTrunc8(subsiteParseDecimal(debtRaw))
	userBal := subsiteTrunc8(subsiteParseDecimal(userBalRaw))

	newPending := subsiteTrunc8(pending.Sub(amount))
	if newPending.IsNegative() {
		return nil, errors.New("pending_withdrawal underflow on withdrawal refund")
	}
	subDebtOffset := subsiteTrunc8(decimal.Min(debt, amount))
	newDebt := subsiteTrunc8(debt.Sub(subDebtOffset))
	remaining := subsiteTrunc8(amount.Sub(subDebtOffset))

	balanceOffset := decimal.Zero
	if userBal.IsNegative() && remaining.IsPositive() {
		balanceOffset = subsiteTrunc8(decimal.Min(userBal.Neg(), remaining))
		if balanceOffset.IsPositive() {
			affected, addErr := service.AddUserBalanceDecimalSQL(ctx, tx, targetOwnerID, balanceOffset, false)
			if addErr != nil {
				return nil, fmt.Errorf("offset negative user balance on subsite withdrawal reject: %w", addErr)
			}
			if affected == 0 {
				return nil, service.ErrUserNotFound
			}
			remaining = subsiteTrunc8(remaining.Sub(balanceOffset))
		}
	}

	newAvail := subsiteTrunc8(avail.Add(remaining))
	if newDebt.IsPositive() && newAvail.IsPositive() {
		settle := subsiteTrunc8(decimal.Min(newDebt, newAvail))
		newAvail = subsiteTrunc8(newAvail.Sub(settle))
		newDebt = subsiteTrunc8(newDebt.Sub(settle))
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE subsite_withdrawal_requests
		    SET status = 'rejected',
		        reviewed_by = $1,
		        reviewed_at = NOW(),
		        reject_reason = $2,
		        admin_note = CASE WHEN $3 <> '' THEN $3 ELSE admin_note END,
		        updated_at = NOW()
		  WHERE id = $4`,
		adminUserID, rejectReason, adminNote, withdrawalID,
	); err != nil {
		return nil, err
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE subsite_wallets
		    SET available_commission = $1,
		        pending_withdrawal = $2,
		        debt_balance = $3,
		        updated_at = NOW()
		  WHERE subsite_id = $4`,
		newAvail.StringFixed(8),
		newPending.StringFixed(8),
		newDebt.StringFixed(8),
		subsiteID,
	); err != nil {
		return nil, err
	}

	ledgerNote := "commission withdrawal rejected: " + rejectReason
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO subsite_commission_ledger (
			subsite_id, source_type, source_ref_id, user_id, spread_amount, status, note
		) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		subsiteID,
		service.SubsiteLedgerSourceWithdrawalRefund,
		requestNo+":reject",
		targetOwnerID,
		amount.StringFixed(8),
		service.SubsiteLedgerStatusSettled,
		ledgerNote,
	); err != nil {
		return nil, err
	}

	if balanceOffset.IsPositive() {
		if _, err := tx.ExecContext(ctx,
			`INSERT INTO subsite_commission_ledger (
				subsite_id, source_type, source_ref_id, user_id, spread_amount, status, note
			) VALUES ($1, $2, $3, $4, $5, $6, $7)`,
			subsiteID,
			service.SubsiteLedgerSourceTransferToBalance,
			requestNo+":reject:debt_offset",
			targetOwnerID,
			balanceOffset.Neg().StringFixed(8),
			service.SubsiteLedgerStatusSettled,
			"auto-offset negative owner balance on withdrawal reject",
		); err != nil {
			return nil, err
		}
	}

	updated, err := getWithdrawalByIDTx(ctx, tx, withdrawalID)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	offsetF, _ := balanceOffset.Float64()
	return &service.RejectWithdrawalAtomicResult{
		Withdrawal:    updated,
		BalanceOffset: offsetF,
	}, nil
}

func (r *subsiteRepository) ListWithdrawalRequests(
	ctx context.Context,
	subsiteID *int64,
	filter service.SubsiteWithdrawalFilter,
) ([]service.SubsiteWithdrawalRequest, *pagination.PaginationResult, error) {
	if r == nil || r.db == nil {
		return nil, nil, service.ErrServiceUnavailable
	}
	where := []string{"TRUE"}
	args := []any{}

	if subsiteID != nil && *subsiteID > 0 {
		args = append(args, *subsiteID)
		where = append(where, fmt.Sprintf("w.subsite_id = $%d", len(args)))
	} else if filter.SubsiteID != nil && *filter.SubsiteID > 0 {
		args = append(args, *filter.SubsiteID)
		where = append(where, fmt.Sprintf("w.subsite_id = $%d", len(args)))
	}

	if filter.UserID != nil && *filter.UserID > 0 {
		args = append(args, *filter.UserID)
		where = append(where, fmt.Sprintf("w.owner_user_id = $%d", len(args)))
	}

	if sourceType := strings.ToLower(strings.TrimSpace(filter.SourceType)); sourceType != "" && sourceType != "all" {
		args = append(args, sourceType)
		where = append(where, fmt.Sprintf("COALESCE(w.source_type, 'subsite') = $%d", len(args)))
	}

	if status := strings.ToLower(strings.TrimSpace(filter.Status)); status != "" {
		args = append(args, status)
		where = append(where, fmt.Sprintf("w.status = $%d", len(args)))
	}
	if method := strings.ToLower(strings.TrimSpace(filter.PayoutMethod)); method != "" {
		args = append(args, method)
		where = append(where, fmt.Sprintf("w.payout_method = $%d", len(args)))
	}
	if search := strings.TrimSpace(filter.Search); search != "" {
		pattern := "%" + escapeSQLLike(search) + "%"
		args = append(args, pattern)
		p := len(args)
		where = append(where, fmt.Sprintf(
			`(w.request_no ILIKE $%d ESCAPE '\' OR w.snapshot_usdt_address ILIKE $%d ESCAPE '\' OR w.snapshot_usdt_label ILIKE $%d ESCAPE '\' OR w.snapshot_alipay_account_name ILIKE $%d ESCAPE '\' OR w.payout_reference ILIKE $%d ESCAPE '\' OR COALESCE(s.site_name, '') ILIKE $%d ESCAPE '\' OR COALESCE(ou.email, '') ILIKE $%d ESCAPE '\' OR COALESCE(ou.username, '') ILIKE $%d ESCAPE '\')`,
			p, p, p, p, p, p, p, p,
		))
	}

	whereClause := " WHERE " + strings.Join(where, " AND ")
	var total int64
	countQuery := `SELECT COUNT(*)
		FROM subsite_withdrawal_requests w
		LEFT JOIN subsites s ON s.id = w.subsite_id
		LEFT JOIN users ou ON ou.id = w.owner_user_id` + whereClause
	if err := r.db.QueryRowContext(ctx, countQuery, args...).Scan(&total); err != nil {
		return nil, nil, err
	}

	page := filter.Page
	if page <= 0 {
		page = 1
	}
	pageSize := filter.PageSize
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	offset := (page - 1) * pageSize
	pages := 0
	if total > 0 {
		pages = int((total + int64(pageSize) - 1) / int64(pageSize))
	}
	pageRes := &pagination.PaginationResult{
		Total:    total,
		Page:     page,
		PageSize: pageSize,
		Pages:    pages,
	}
	if total == 0 {
		return []service.SubsiteWithdrawalRequest{}, pageRes, nil
	}

	listArgs := append(append([]any{}, args...), pageSize, offset)
	limitIdx := len(args) + 1
	offsetIdx := len(args) + 2
	listQuery := subsiteWithdrawalSelectCols + whereClause +
		fmt.Sprintf(" ORDER BY w.created_at DESC, w.id DESC LIMIT $%d OFFSET $%d", limitIdx, offsetIdx)

	rows, err := r.db.QueryContext(ctx, listQuery, listArgs...)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = rows.Close() }()

	items := make([]service.SubsiteWithdrawalRequest, 0, pageSize)
	for rows.Next() {
		item, scanErr := scanSubsiteWithdrawalRow(rows)
		if scanErr != nil {
			return nil, nil, scanErr
		}
		items = append(items, *item)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return items, pageRes, nil
}

func (r *subsiteRepository) GetWithdrawalAlipayQRBlob(
	ctx context.Context,
	withdrawalID int64,
	expectedSubsiteID *int64,
) (*service.SubsitePayoutQRBlob, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	var blob service.SubsitePayoutQRBlob
	var err error
	if expectedSubsiteID != nil {
		err = r.db.QueryRowContext(ctx,
			`SELECT snapshot_alipay_qr_data, snapshot_alipay_qr_mime, snapshot_alipay_qr_sha256,
			        snapshot_alipay_qr_width, snapshot_alipay_qr_height
			   FROM subsite_withdrawal_requests
			  WHERE id = $1 AND subsite_id = $2`,
			withdrawalID, *expectedSubsiteID,
		).Scan(&blob.Data, &blob.MIME, &blob.SHA256, &blob.Width, &blob.Height)
	} else {
		err = r.db.QueryRowContext(ctx,
			`SELECT snapshot_alipay_qr_data, snapshot_alipay_qr_mime, snapshot_alipay_qr_sha256,
			        snapshot_alipay_qr_width, snapshot_alipay_qr_height
			   FROM subsite_withdrawal_requests
			  WHERE id = $1`,
			withdrawalID,
		).Scan(&blob.Data, &blob.MIME, &blob.SHA256, &blob.Width, &blob.Height)
	}
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, service.ErrSubsiteAlipayQRNotFound
		}
		return nil, err
	}
	if len(blob.Data) == 0 || strings.TrimSpace(blob.MIME) == "" {
		return nil, service.ErrSubsiteAlipayQRNotFound
	}
	return &blob, nil
}

func (r *subsiteRepository) CountPendingWithdrawalsBySubsiteID(ctx context.Context, subsiteID int64) (int64, error) {
	if r == nil || r.db == nil {
		return 0, service.ErrServiceUnavailable
	}
	var count int64
	if err := r.db.QueryRowContext(ctx,
		`SELECT COUNT(*) FROM subsite_withdrawal_requests WHERE subsite_id = $1 AND status IN ('pending', 'approved')`,
		subsiteID,
	).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

func (r *subsiteRepository) GetAdminWithdrawalSummary(ctx context.Context, subsiteID *int64) (*service.SubsiteAdminWithdrawalSummary, error) {
	if r == nil || r.db == nil {
		return nil, service.ErrServiceUnavailable
	}
	var out service.SubsiteAdminWithdrawalSummary
	var err error
	if subsiteID != nil && *subsiteID > 0 {
		err = r.db.QueryRowContext(ctx,
			`SELECT COUNT(*) FILTER (WHERE status = 'pending'),
			        COUNT(*) FILTER (WHERE status = 'approved'),
			        COALESCE(SUM(amount) FILTER (WHERE status = 'pending'), 0)::double precision,
			        COALESCE(SUM(amount) FILTER (WHERE status = 'approved'), 0)::double precision,
			        COALESCE(SUM(amount) FILTER (WHERE status = 'paid'), 0)::double precision
			   FROM subsite_withdrawal_requests
			  WHERE subsite_id = $1
			    AND source_type = 'subsite'`,
			*subsiteID,
		).Scan(&out.PendingCount, &out.ApprovedCount, &out.PendingAmount, &out.ApprovedAmount, &out.PaidTotalAmount)
	} else {
		err = r.db.QueryRowContext(ctx,
			`SELECT COUNT(*) FILTER (WHERE status = 'pending'),
			        COUNT(*) FILTER (WHERE status = 'approved'),
			        COALESCE(SUM(amount) FILTER (WHERE status = 'pending'), 0)::double precision,
			        COALESCE(SUM(amount) FILTER (WHERE status = 'approved'), 0)::double precision,
			        COALESCE(SUM(amount) FILTER (WHERE status = 'paid'), 0)::double precision
			   FROM subsite_withdrawal_requests
			  WHERE source_type = 'subsite'
			    AND subsite_id IS NOT NULL`,
		).Scan(&out.PendingCount, &out.ApprovedCount, &out.PendingAmount, &out.ApprovedAmount, &out.PaidTotalAmount)
	}
	if err != nil {
		return nil, err
	}
	return &out, nil
}
