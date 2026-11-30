package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/shopspring/decimal"
)

var _ service.TeamLiveBalanceSnapshotReader = (*usageBillingRepository)(nil)

// LoadLiveTeamBalanceInitializationSnapshot reads the authoritative PostgreSQL
// team balance and whether any unsettled preauthorization/settlement row exists for the team.
func (r *usageBillingRepository) LoadLiveTeamBalanceInitializationSnapshot(
	ctx context.Context,
	teamID int64,
) (service.LiveBalanceInitializationSnapshot, error) {
	var snapshot service.LiveBalanceInitializationSnapshot
	if r == nil || r.db == nil {
		return snapshot, errors.New("usage billing repository db is nil")
	}
	if teamID <= 0 {
		return snapshot, service.ErrTeamNotFound
	}

	var balanceText string
	err := r.db.QueryRowContext(ctx, `
		SELECT t.balance::text,
			COALESCE(h.last_event_id, 0),
			EXISTS (
				SELECT 1
				FROM billing_balance_settlements AS pending
				WHERE pending.team_id = t.id
					AND (pending.status IN (1, 2, 3) OR (pending.status = 0 AND pending.expires_at > NOW()))
			)
		FROM teams AS t
		LEFT JOIN live_team_balance_adjustment_heads AS h ON h.team_id = t.id
		WHERE t.id = $1 AND t.deleted_at IS NULL
	`, teamID).Scan(&balanceText, &snapshot.Watermark, &snapshot.HasUnsettled)
	if errors.Is(err, sql.ErrNoRows) {
		return snapshot, service.ErrTeamNotFound
	}
	if err != nil {
		return snapshot, err
	}
	balance, err := decimal.NewFromString(balanceText)
	if err != nil {
		return snapshot, fmt.Errorf("parse live team balance initialization snapshot: %w", err)
	}
	snapshot.Balance, _ = balance.Float64()
	return snapshot, nil
}
