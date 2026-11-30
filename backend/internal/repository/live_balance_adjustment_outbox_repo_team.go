package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
)

const liveTeamBalanceOutboxClaimLockKey int64 = 0x53554232544f5554

func (r *liveBalanceAdjustmentOutboxRepository) ClaimTeam(
	ctx context.Context,
	workerID string,
	limit int,
	lease time.Duration,
) ([]service.TeamLiveBalanceAdjustmentEvent, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("team live balance adjustment outbox database is unavailable")
	}
	if limit <= 0 || limit > service.LiveBalanceOutboxMaxBatchSize {
		limit = service.LiveBalanceOutboxMaxBatchSize
	}
	leaseSeconds := int64(lease / time.Second)
	if leaseSeconds < 1 {
		leaseSeconds = 30
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	rollback := func() { _ = tx.Rollback() }
	var acquired bool
	if err := tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock($1::bigint)`, liveTeamBalanceOutboxClaimLockKey).Scan(&acquired); err != nil {
		rollback()
		return nil, err
	}
	if !acquired {
		rollback()
		return []service.TeamLiveBalanceAdjustmentEvent{}, nil
	}

	if _, err := tx.ExecContext(ctx, liveBalanceOutboxClaimPlannerSQL); err != nil {
		rollback()
		return nil, fmt.Errorf("configure team live balance adjustment claim planner: %w", err)
	}

	startCursor := r.teamCursorID.Load()
	if startCursor < 0 {
		startCursor = 0
	}

	var (
		nextCursor        int64
		cursorReady       bool
		activeStartCursor = startCursor
	)
	events, err := queryTeamLiveBalanceOutboxClaim(ctx, tx, workerID, limit, leaseSeconds, activeStartCursor)
	if err != nil {
		rollback()
		return nil, err
	}
	if len(events) == 0 {
		scannedCount, scannedMaxTeamID, scanErr := queryTeamLiveBalanceOutboxScanWindow(ctx, tx, activeStartCursor)
		if scanErr != nil {
			rollback()
			return nil, scanErr
		}
		if scannedCount >= liveBalanceOutboxScanWindowLimit && scannedMaxTeamID > activeStartCursor {
			nextCursor = scannedMaxTeamID
			cursorReady = true
		} else if activeStartCursor > 0 {
			activeStartCursor = 0
			events, err = queryTeamLiveBalanceOutboxClaim(ctx, tx, workerID, limit, leaseSeconds, 0)
			if err != nil {
				rollback()
				return nil, err
			}
			if len(events) == 0 {
				wrapCount, wrapMaxTeamID, wrapErr := queryTeamLiveBalanceOutboxScanWindow(ctx, tx, 0)
				if wrapErr != nil {
					rollback()
					return nil, wrapErr
				}
				if wrapCount >= liveBalanceOutboxScanWindowLimit && wrapMaxTeamID > 0 {
					nextCursor = wrapMaxTeamID
					cursorReady = true
				}
			}
		}
	}
	if !cursorReady && len(events) > 0 {
		expectedFullTeamBatch := liveBalanceOutboxActiveUserLimit
		if limit < expectedFullTeamBatch {
			expectedFullTeamBatch = limit
		}
		seenTeams := make(map[int64]struct{}, expectedFullTeamBatch)
		var maxTeamID int64
		for i := range events {
			tid := events[i].TeamID
			seenTeams[tid] = struct{}{}
			if tid > maxTeamID {
				maxTeamID = tid
			}
		}
		if len(seenTeams) >= expectedFullTeamBatch {
			nextCursor = maxTeamID
			cursorReady = true
		} else {
			scannedCount, scannedMaxTeamID, scanErr := queryTeamLiveBalanceOutboxScanWindow(ctx, tx, activeStartCursor)
			if scanErr != nil {
				rollback()
				return nil, scanErr
			}
			if scannedCount >= liveBalanceOutboxScanWindowLimit && scannedMaxTeamID > activeStartCursor {
				nextCursor = scannedMaxTeamID
				cursorReady = true
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}

	if cursorReady {
		r.teamCursorID.Store(nextCursor)
	} else {
		r.teamCursorID.Store(0)
	}

	sort.Slice(events, func(i, j int) bool { return events[i].ID < events[j].ID })
	return events, nil
}

func queryTeamLiveBalanceOutboxScanWindow(
	ctx context.Context,
	tx *sql.Tx,
	startTeamID int64,
) (int, int64, error) {
	var count int
	var maxTeamID int64
	if err := tx.QueryRowContext(ctx, liveTeamBalanceOutboxScanWindowSQL, startTeamID).Scan(&count, &maxTeamID); err != nil {
		return 0, 0, err
	}
	return count, maxTeamID, nil
}

const liveTeamBalanceOutboxScanWindowSQL = `
	WITH RECURSIVE pending_teams (team_id, depth) AS (
		(
			SELECT o.team_id, 1
			FROM live_team_balance_adjustment_outbox AS o
			WHERE o.delivered_at IS NULL AND o.team_id > $1
			ORDER BY o.team_id, o.id
			LIMIT 1
		)
		UNION ALL
		SELECT (
			SELECT o.team_id
			FROM live_team_balance_adjustment_outbox AS o
			WHERE o.delivered_at IS NULL AND o.team_id > p.team_id
			ORDER BY o.team_id, o.id
			LIMIT 1
		), p.depth + 1
		FROM pending_teams AS p
		WHERE p.team_id IS NOT NULL AND p.depth < 512
	)
	SELECT COUNT(team_id), COALESCE(MAX(team_id), 0)
	FROM pending_teams
	WHERE team_id IS NOT NULL
`

func queryTeamLiveBalanceOutboxClaim(
	ctx context.Context,
	tx *sql.Tx,
	workerID string,
	limit int,
	leaseSeconds int64,
	startTeamID int64,
) ([]service.TeamLiveBalanceAdjustmentEvent, error) {
	rows, err := tx.QueryContext(ctx, liveTeamBalanceOutboxClaimSQL,
		workerID, limit, leaseSeconds, service.LiveBalanceOutboxPerUserMaxBatchSize, startTeamID)
	if err != nil {
		return nil, err
	}

	events := make([]service.TeamLiveBalanceAdjustmentEvent, 0, limit)
	minReconcileIDByTeam := make(map[int64]int64)
	for rows.Next() {
		var event service.TeamLiveBalanceAdjustmentEvent
		var deltaText string
		if err := rows.Scan(
			&event.ID,
			&event.TeamID,
			&event.PredecessorID,
			&deltaText,
			&event.Attempts,
			&event.CreatedAt,
		); err != nil {
			_ = rows.Close()
			return nil, err
		}
		delta, err := decimal.NewFromString(deltaText)
		if err != nil {
			event.RequiresReconcile = true
			event.DecodeError = fmt.Sprintf("parse team live balance adjustment %d: %v", event.ID, err)
			if cur, exists := minReconcileIDByTeam[event.TeamID]; !exists || event.ID < cur {
				minReconcileIDByTeam[event.TeamID] = event.ID
			}
			events = append(events, event)
			continue
		}
		deltaUnits := delta.Shift(liveBalanceMoneyScale)
		if !deltaUnits.Equal(deltaUnits.Truncate(0)) || deltaUnits.IsZero() ||
			deltaUnits.GreaterThan(decimal.NewFromInt(maxExactLuaInteger)) ||
			deltaUnits.LessThan(decimal.NewFromInt(-maxExactLuaInteger)) {
			event.RequiresReconcile = true
			event.DecodeError = fmt.Sprintf("team live balance adjustment %d exceeds exact Redis money range", event.ID)
			if cur, exists := minReconcileIDByTeam[event.TeamID]; !exists || event.ID < cur {
				minReconcileIDByTeam[event.TeamID] = event.ID
			}
			events = append(events, event)
			continue
		}
		event.DeltaUnits = deltaUnits.IntPart()
		events = append(events, event)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Never discard undecodable/out-of-range deltas by setting delivered_at here:
	// keep the first undecodable event claimed as a durable team-scoped reconciliation
	// task and release only later events for that same team without altering their
	// attempts/available_at so they wait behind reconciliation.
	if len(minReconcileIDByTeam) > 0 {
		var releaseIDs []int64
		filtered := make([]service.TeamLiveBalanceAdjustmentEvent, 0, len(events))
		for _, ev := range events {
			if minBadID, hasBad := minReconcileIDByTeam[ev.TeamID]; hasBad && ev.ID > minBadID {
				releaseIDs = append(releaseIDs, ev.ID)
				continue
			}
			filtered = append(filtered, ev)
		}
		if len(releaseIDs) > 0 {
			if _, relErr := tx.ExecContext(ctx, `
				UPDATE live_team_balance_adjustment_outbox
				SET claimed_at = NULL,
					claimed_by = NULL,
					updated_at = NOW()
				WHERE id = ANY($1::bigint[]) AND claimed_by = $2 AND delivered_at IS NULL
			`, pq.Array(releaseIDs), workerID); relErr != nil {
				return nil, relErr
			}
		}
		events = filtered
	}
	return events, nil
}

const liveTeamBalanceOutboxClaimSQL = `
	WITH RECURSIVE pending_teams (team_id, depth) AS (
		(
			SELECT o.team_id, 1
			FROM live_team_balance_adjustment_outbox AS o
			WHERE o.delivered_at IS NULL AND o.team_id > $5
			ORDER BY o.team_id, o.id
			LIMIT 1
		)
		UNION ALL
		SELECT (
			SELECT o.team_id
			FROM live_team_balance_adjustment_outbox AS o
			WHERE o.delivered_at IS NULL AND o.team_id > p.team_id
			ORDER BY o.team_id, o.id
			LIMIT 1
		), p.depth + 1
		FROM pending_teams AS p
		WHERE p.team_id IS NOT NULL AND p.depth < 512
	), active_teams AS (
		SELECT p.team_id, first_event.id AS first_id, first_event.available_at, first_event.predecessor_id
		FROM pending_teams AS p
		CROSS JOIN LATERAL (
			SELECT o.id, o.predecessor_id, o.available_at, o.claimed_at
			FROM live_team_balance_adjustment_outbox AS o
			WHERE o.team_id = p.team_id AND o.delivered_at IS NULL
			ORDER BY o.id
			LIMIT 1
		) AS first_event
		WHERE p.team_id IS NOT NULL
			AND first_event.available_at <= NOW()
			AND (first_event.claimed_at IS NULL OR first_event.claimed_at < NOW() - ($3 * INTERVAL '1 second'))
			AND (first_event.predecessor_id = 0 OR COALESCE((
				SELECT predecessor.delivered_at IS NOT NULL
				FROM live_team_balance_adjustment_outbox AS predecessor
				WHERE predecessor.id = first_event.predecessor_id
			), TRUE))
		LIMIT 8
	), team_pages AS (
		SELECT active.team_id, page.id, page.predecessor_id, page.available_at, page.claimed_at,
			row_number() OVER (PARTITION BY active.team_id ORDER BY page.id) AS seq,
			lag(page.id) OVER (PARTITION BY active.team_id ORDER BY page.id) AS previous_id
		FROM active_teams AS active
		CROSS JOIN LATERAL (
			SELECT o.id, o.predecessor_id, o.available_at, o.claimed_at
			FROM live_team_balance_adjustment_outbox AS o
			WHERE o.team_id = active.team_id AND o.delivered_at IS NULL
			ORDER BY o.id
			LIMIT $4
		) AS page
	), ready_pages AS (
		SELECT page.team_id, page.id, page.seq,
			BOOL_AND(
				(page.seq = 1 OR page.predecessor_id = page.previous_id)
				AND page.available_at <= NOW()
				AND (page.claimed_at IS NULL OR page.claimed_at < NOW() - ($3 * INTERVAL '1 second'))
			) OVER (PARTITION BY page.team_id ORDER BY page.id ROWS UNBOUNDED PRECEDING) AS ready
		FROM team_pages AS page
	), candidates AS MATERIALIZED (
		SELECT page.team_id, page.id, page.seq FROM ready_pages AS page
		WHERE page.ready
		ORDER BY page.seq, page.id
		LIMIT $2
	), locked AS MATERIALIZED (
		SELECT o.id, c.team_id, c.seq
		FROM live_team_balance_adjustment_outbox AS o
		JOIN candidates AS c ON c.id = o.id
		WHERE o.delivered_at IS NULL
			AND o.available_at <= NOW()
			AND (o.claimed_at IS NULL OR o.claimed_at < NOW() - ($3 * INTERVAL '1 second'))
		FOR UPDATE OF o SKIP LOCKED
	), claimed AS (
		SELECT l.id
		FROM locked AS l
		WHERE NOT EXISTS (
			SELECT 1
			FROM candidates AS missing
			WHERE missing.team_id = l.team_id
				AND missing.seq < l.seq
				AND NOT EXISTS (
					SELECT 1
					FROM locked AS present
					WHERE present.id = missing.id
				)
		)
	)
	UPDATE live_team_balance_adjustment_outbox AS o
	SET claimed_at = NOW(),
		claimed_by = $1,
		updated_at = NOW()
	FROM claimed AS c
	WHERE o.id = c.id
	RETURNING o.id, o.team_id, o.predecessor_id, o.delta::text, o.attempts, o.created_at
`

func (r *liveBalanceAdjustmentOutboxRepository) MarkTeamDelivered(ctx context.Context, id int64, workerID string) error {
	if r == nil || r.db == nil {
		return errors.New("team live balance adjustment outbox database is unavailable")
	}
	result, err := r.db.ExecContext(ctx, `
		UPDATE live_team_balance_adjustment_outbox
		SET delivered_at = NOW(),
			claimed_at = NULL,
			claimed_by = NULL,
			last_error = NULL,
			updated_at = NOW()
		WHERE id = $1 AND claimed_by = $2 AND delivered_at IS NULL
	`, id, workerID)
	if err != nil {
		return err
	}
	return requireTeamLiveBalanceOutboxClaim(result, id, workerID, "mark delivered")
}

func (r *liveBalanceAdjustmentOutboxRepository) MarkTeamDeliveredBatch(ctx context.Context, ids []int64, workerID string) (int64, error) {
	if r == nil || r.db == nil {
		return 0, errors.New("team live balance adjustment outbox database is unavailable")
	}
	if len(ids) == 0 {
		return 0, nil
	}
	result, err := r.db.ExecContext(ctx, `
		UPDATE live_team_balance_adjustment_outbox
		SET delivered_at = NOW(), claimed_at = NULL, claimed_by = NULL,
			last_error = NULL, updated_at = NOW()
		WHERE id = ANY($1::bigint[]) AND claimed_by = $2 AND delivered_at IS NULL
	`, pq.Array(ids), workerID)
	if err != nil {
		return 0, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if affected != int64(len(ids)) {
		return affected, fmt.Errorf("team live balance adjustment batch claim changed: updated %d of %d", affected, len(ids))
	}
	return affected, nil
}

func (r *liveBalanceAdjustmentOutboxRepository) AbandonTeamClaimed(
	ctx context.Context,
	id int64,
	workerID string,
	reason string,
) error {
	if r == nil || r.db == nil {
		return errors.New("team live balance adjustment outbox database is unavailable")
	}
	result, err := r.db.ExecContext(ctx, `
		UPDATE live_team_balance_adjustment_outbox
		SET delivered_at = NOW(),
			claimed_at = NULL,
			claimed_by = NULL,
			last_error = $3,
			updated_at = NOW()
		WHERE id = $1 AND claimed_by = $2 AND delivered_at IS NULL
	`, id, workerID, reason)
	if err != nil {
		return err
	}
	return requireTeamLiveBalanceOutboxClaim(result, id, workerID, "abandon")
}

func (r *liveBalanceAdjustmentOutboxRepository) AbandonTeamClaimedBatch(
	ctx context.Context, ids []int64, workerID string, reason string,
) (int64, error) {
	if r == nil || r.db == nil {
		return 0, errors.New("team live balance adjustment outbox database is unavailable")
	}
	if len(ids) == 0 {
		return 0, nil
	}
	result, err := r.db.ExecContext(ctx, `
		UPDATE live_team_balance_adjustment_outbox
		SET delivered_at = NOW(),
			claimed_at = NULL,
			claimed_by = NULL,
			last_error = $3,
			updated_at = NOW()
		WHERE id = ANY($1::bigint[]) AND claimed_by = $2 AND delivered_at IS NULL
	`, pq.Array(ids), workerID, reason)
	if err != nil {
		return 0, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if affected != int64(len(ids)) {
		return affected, fmt.Errorf("team live balance adjustment batch claim changed during abandon: updated %d of %d", affected, len(ids))
	}
	return affected, nil
}

func (r *liveBalanceAdjustmentOutboxRepository) RetryTeamClaimed(
	ctx context.Context,
	id int64,
	workerID string,
	availableAt time.Time,
	lastError string,
) error {
	if r == nil || r.db == nil {
		return errors.New("team live balance adjustment outbox database is unavailable")
	}
	result, err := r.db.ExecContext(ctx, `
		UPDATE live_team_balance_adjustment_outbox
		SET attempts = attempts + 1,
			available_at = $3,
			last_error = $4,
			claimed_at = NULL,
			claimed_by = NULL,
			updated_at = NOW()
		WHERE id = $1 AND claimed_by = $2 AND delivered_at IS NULL
	`, id, workerID, availableAt, lastError)
	if err != nil {
		return err
	}
	return requireTeamLiveBalanceOutboxClaim(result, id, workerID, "retry")
}

func (r *liveBalanceAdjustmentOutboxRepository) RetryTeamClaimedBatch(
	ctx context.Context, ids []int64, workerID string, availableAt time.Time, lastError string,
) (int64, error) {
	if r == nil || r.db == nil {
		return 0, errors.New("team live balance adjustment outbox database is unavailable")
	}
	if len(ids) == 0 {
		return 0, nil
	}
	result, err := r.db.ExecContext(ctx, `
		UPDATE live_team_balance_adjustment_outbox
		SET attempts = attempts + 1, available_at = $3, last_error = $4,
			claimed_at = NULL, claimed_by = NULL, updated_at = NOW()
		WHERE id = ANY($1::bigint[]) AND claimed_by = $2 AND delivered_at IS NULL
	`, pq.Array(ids), workerID, availableAt, lastError)
	if err != nil {
		return 0, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if affected != int64(len(ids)) {
		return affected, fmt.Errorf("team live balance adjustment batch claim changed during retry: updated %d of %d", affected, len(ids))
	}
	return affected, nil
}

// ReleaseTeamClaimedBatch releases claims on unattempted successor rows without
// incrementing attempts or pushing out available_at.
func (r *liveBalanceAdjustmentOutboxRepository) ReleaseTeamClaimedBatch(
	ctx context.Context, ids []int64, workerID string,
) (int64, error) {
	if r == nil || r.db == nil {
		return 0, errors.New("team live balance adjustment outbox database is unavailable")
	}
	if len(ids) == 0 {
		return 0, nil
	}
	result, err := r.db.ExecContext(ctx, `
		UPDATE live_team_balance_adjustment_outbox
		SET claimed_at = NULL,
			claimed_by = NULL,
			updated_at = NOW()
		WHERE id = ANY($1::bigint[]) AND claimed_by = $2 AND delivered_at IS NULL
	`, pq.Array(ids), workerID)
	if err != nil {
		return 0, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if affected != int64(len(ids)) {
		return affected, fmt.Errorf("team live balance adjustment batch claim changed during release: updated %d of %d", affected, len(ids))
	}
	return affected, nil
}

func requireTeamLiveBalanceOutboxClaim(result sql.Result, id int64, workerID, operation string) error {
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return fmt.Errorf("team live balance adjustment %d is no longer claimed by %s during %s", id, workerID, operation)
	}
	return nil
}

func (r *liveBalanceAdjustmentOutboxRepository) DeleteTeamDelivered(
	ctx context.Context,
	before time.Time,
	limit int,
) (int64, error) {
	if r == nil || r.db == nil {
		return 0, errors.New("team live balance adjustment outbox database is unavailable")
	}
	if limit <= 0 {
		limit = 10000
	}
	result, err := r.db.ExecContext(ctx, `
		WITH doomed AS (
			SELECT id
			FROM live_team_balance_adjustment_outbox
			WHERE delivered_at IS NOT NULL AND delivered_at < $1
			ORDER BY delivered_at, id
			LIMIT $2
			FOR UPDATE SKIP LOCKED
		)
		DELETE FROM live_team_balance_adjustment_outbox AS o
		USING doomed
		WHERE o.id = doomed.id
	`, before, limit)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func (r *liveBalanceAdjustmentOutboxRepository) TeamStats(ctx context.Context) (service.LiveBalanceAdjustmentOutboxStats, error) {
	var (
		stats     service.LiveBalanceAdjustmentOutboxStats
		oldest    sql.NullTime
		lastError sql.NullString
	)
	if r == nil || r.db == nil {
		return stats, errors.New("team live balance adjustment outbox database is unavailable")
	}
	err := r.db.QueryRowContext(ctx, `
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
	`).Scan(&stats.Pending, &stats.Delivered, &oldest, &stats.MaxAttempts, &lastError)
	if err != nil {
		return stats, err
	}
	if oldest.Valid {
		value := oldest.Time
		stats.OldestCreatedAt = &value
	}
	if lastError.Valid {
		stats.LastError = lastError.String
	}
	return stats, nil
}
