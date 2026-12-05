package repository

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

const (
	defaultBalancePreauthorizationRecoveryBatch = 500
	maxBalancePreauthorizationRecoveryBatch     = 5000
)

// listRecoverableBalancePreauthorizationsSQL 硬编码了 status 字面量
// （0=Prepared, 1=Authorized, 2=FinalizationPending），编译期钉住枚举值避免漂移，
// 并用 UNION ALL 拆分 OR 条件以分别命中两个部分索引。
const (
	_ uint = uint(service.BalanceSettlementPrepared - 0)
	_ uint = uint(0 - service.BalanceSettlementPrepared)
	_ uint = uint(service.BalanceSettlementAuthorized - 1)
	_ uint = uint(1 - service.BalanceSettlementAuthorized)
	_ uint = uint(service.BalanceSettlementFinalizationPending - 2)
	_ uint = uint(2 - service.BalanceSettlementFinalizationPending)
)

const listRecoverableBalancePreauthorizationsSQL = `
	WITH auth_expired AS (
		SELECT id,
			expires_at AS sort_at,
			request_id,
			api_key_id,
			user_id,
			team_id,
			request_fingerprint,
			authorization_fingerprint,
			hold_usd,
			amount_usd,
			status,
			expires_at,
			updated_at
		FROM billing_balance_settlements
		WHERE status IN (0, 1)
			AND expires_at <= $1
		ORDER BY expires_at, id
		LIMIT $3
		FOR UPDATE SKIP LOCKED
	),
	finalization_stale AS (
		SELECT id,
			updated_at AS sort_at,
			request_id,
			api_key_id,
			user_id,
			team_id,
			request_fingerprint,
			authorization_fingerprint,
			hold_usd,
			amount_usd,
			status,
			expires_at,
			updated_at
		FROM billing_balance_settlements
		WHERE status = 2
			AND updated_at <= $2
		ORDER BY updated_at, id
		LIMIT $3
		FOR UPDATE SKIP LOCKED
	)
	SELECT request_id,
		api_key_id,
		user_id,
		team_id,
		request_fingerprint,
		authorization_fingerprint,
		hold_usd,
		amount_usd,
		status,
		expires_at,
		updated_at
	FROM (
		SELECT * FROM auth_expired
		UNION ALL
		SELECT * FROM finalization_stale
	) AS merged
	ORDER BY sort_at, id
	LIMIT $3
`

func (r *usageBillingRepository) ListRecoverableBalancePreauthorizations(
	ctx context.Context,
	authorizationExpiredBefore time.Time,
	finalizationStaleBefore time.Time,
	limit int,
) ([]service.BalancePreauthorizationRecord, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("usage billing repository db is nil")
	}
	if authorizationExpiredBefore.IsZero() {
		authorizationExpiredBefore = time.Now()
	}
	if finalizationStaleBefore.IsZero() {
		finalizationStaleBefore = time.Now()
	}
	if limit <= 0 {
		limit = defaultBalancePreauthorizationRecoveryBatch
	} else if limit > maxBalancePreauthorizationRecoveryBatch {
		limit = maxBalancePreauthorizationRecoveryBatch
	}

	rows, err := r.db.QueryContext(
		ctx,
		listRecoverableBalancePreauthorizationsSQL,
		authorizationExpiredBefore,
		finalizationStaleBefore,
		limit,
	)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()

	records := make([]service.BalancePreauthorizationRecord, 0, limit)
	for rows.Next() {
		var record service.BalancePreauthorizationRecord
		var teamID sql.NullInt64
		if err := rows.Scan(
			&record.RequestID,
			&record.APIKeyID,
			&record.UserID,
			&teamID,
			&record.RequestFingerprint,
			&record.AuthorizationFingerprint,
			&record.HoldAmount,
			&record.Amount,
			&record.Status,
			&record.ExpiresAt,
			&record.UpdatedAt,
		); err != nil {
			return nil, err
		}
		if teamID.Valid && teamID.Int64 > 0 {
			v := teamID.Int64
			record.TeamID = &v
		}
		records = append(records, record)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return records, nil
}
