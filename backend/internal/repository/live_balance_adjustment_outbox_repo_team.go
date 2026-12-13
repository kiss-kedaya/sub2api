package repository

import (
	"context"
	"errors"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

const liveTeamBalanceOutboxClaimLockKey int64 = 0x53554232544f5554

func (r *liveBalanceAdjustmentOutboxRepository) ClaimTeam(
	ctx context.Context,
	workerID string,
	limit int,
	lease time.Duration,
) ([]service.TeamLiveBalanceAdjustmentEvent, error) {
	if r == nil || r.db == nil {
		return nil, errors.New(teamLiveBalanceOutboxSpec.label + " outbox database is unavailable")
	}
	rows, err := r.claimOutboxRows(ctx, teamLiveBalanceOutboxSpec, &r.teamCursorID, liveTeamBalanceOutboxClaimSQL, liveTeamBalanceOutboxScanWindowSQL, workerID, limit, lease)
	if err != nil {
		return nil, err
	}
	events := make([]service.TeamLiveBalanceAdjustmentEvent, len(rows))
	for i, row := range rows {
		events[i] = service.TeamLiveBalanceAdjustmentEvent{
			ID:                row.id,
			TeamID:            row.entityID,
			PredecessorID:     row.predecessorID,
			DeltaUnits:        row.deltaUnits,
			Attempts:          row.attempts,
			CreatedAt:         row.createdAt,
			RequiresReconcile: row.requiresReconcile,
			DecodeError:       row.decodeError,
		}
	}
	return events, nil
}

func (r *liveBalanceAdjustmentOutboxRepository) MarkTeamDelivered(ctx context.Context, id int64, workerID string) error {
	return r.execClaimedSingle(ctx, teamLiveBalanceOutboxSpec, outboxSetMarkDeliveredSQL, id, workerID, "mark delivered")
}

func (r *liveBalanceAdjustmentOutboxRepository) MarkTeamDeliveredBatch(ctx context.Context, ids []int64, workerID string) (int64, error) {
	return r.execClaimedBatch(ctx, teamLiveBalanceOutboxSpec, outboxSetMarkDeliveredSQL, ids, workerID, "")
}

func (r *liveBalanceAdjustmentOutboxRepository) AbandonTeamClaimed(
	ctx context.Context,
	id int64,
	workerID string,
	reason string,
) error {
	return r.execClaimedSingle(ctx, teamLiveBalanceOutboxSpec, outboxSetAbandonSQL, id, workerID, "abandon", reason)
}

func (r *liveBalanceAdjustmentOutboxRepository) AbandonTeamClaimedBatch(
	ctx context.Context, ids []int64, workerID string, reason string,
) (int64, error) {
	return r.execClaimedBatch(ctx, teamLiveBalanceOutboxSpec, outboxSetAbandonSQL, ids, workerID, " during abandon", reason)
}

func (r *liveBalanceAdjustmentOutboxRepository) RetryTeamClaimed(
	ctx context.Context,
	id int64,
	workerID string,
	availableAt time.Time,
	lastError string,
) error {
	return r.execClaimedSingle(ctx, teamLiveBalanceOutboxSpec, outboxSetRetrySQL, id, workerID, "retry", availableAt, lastError)
}

func (r *liveBalanceAdjustmentOutboxRepository) RetryTeamClaimedBatch(
	ctx context.Context, ids []int64, workerID string, availableAt time.Time, lastError string,
) (int64, error) {
	return r.execClaimedBatch(ctx, teamLiveBalanceOutboxSpec, outboxSetRetrySQL, ids, workerID, " during retry", availableAt, lastError)
}

// ReleaseTeamClaimedBatch releases claims on unattempted successor rows without
// incrementing attempts or pushing out available_at.
func (r *liveBalanceAdjustmentOutboxRepository) ReleaseTeamClaimedBatch(
	ctx context.Context, ids []int64, workerID string,
) (int64, error) {
	return r.execClaimedBatch(ctx, teamLiveBalanceOutboxSpec, outboxSetReleaseSQL, ids, workerID, " during release")
}

func (r *liveBalanceAdjustmentOutboxRepository) DeleteTeamDelivered(
	ctx context.Context,
	before time.Time,
	limit int,
) (int64, error) {
	return r.deleteDeliveredRows(ctx, teamLiveBalanceOutboxSpec, before, limit)
}

const liveTeamBalanceOutboxStatsSQL = `
		SELECT
			COUNT(*) FILTER (WHERE delivered_at IS NULL),
			COUNT(*) FILTER (WHERE delivered_at IS NOT NULL),
			MIN(created_at) FILTER (WHERE delivered_at IS NULL),
			COALESCE(MAX(attempts) FILTER (WHERE delivered_at IS NULL), 0),
			(
				SELECT last_error
				FROM live_team_balance_adjustment_outbox
				WHERE delivered_at IS NULL AND last_error IS NOT NULL
				ORDER BY available_at DESC, id DESC
				LIMIT 1
			)
		FROM live_team_balance_adjustment_outbox
`

func (r *liveBalanceAdjustmentOutboxRepository) TeamStats(ctx context.Context) (service.LiveBalanceAdjustmentOutboxStats, error) {
	return r.queryOutboxStats(ctx, teamLiveBalanceOutboxSpec, liveTeamBalanceOutboxStatsSQL)
}
