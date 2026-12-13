package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"sync/atomic"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
)

const liveBalanceOutboxClaimLockKey int64 = 0x535542324f555442

const (
	liveBalanceOutboxActiveUserLimit = 8
	liveBalanceOutboxScanWindowLimit = 512
)

const liveBalanceOutboxClaimPlannerSQL = `SET LOCAL enable_sort = off; SET LOCAL jit = off`

type liveBalanceAdjustmentOutboxRepository struct {
	db           *sql.DB
	cursorUserID atomic.Int64
	teamCursorID atomic.Int64
}

func NewLiveBalanceAdjustmentOutboxRepository(db *sql.DB) service.LiveBalanceAdjustmentOutboxRepository {
	return &liveBalanceAdjustmentOutboxRepository{db: db}
}

type liveBalanceOutboxSpec struct {
	tableName          string
	entityCol          string
	pendingCTE         string
	activeCTE          string
	pagesCTE           string
	label              string
	claimLockKey       int64
	unbrokenPrefixLock bool
	isolateDecodeError bool
}

var (
	userLiveBalanceOutboxSpec = liveBalanceOutboxSpec{
		tableName:    "live_balance_adjustment_outbox",
		entityCol:    "user_id",
		pendingCTE:   "pending_users",
		activeCTE:    "active_users",
		pagesCTE:     "user_pages",
		label:        "live balance adjustment",
		claimLockKey: liveBalanceOutboxClaimLockKey,
	}
	teamLiveBalanceOutboxSpec = liveBalanceOutboxSpec{
		tableName:          "live_team_balance_adjustment_outbox",
		entityCol:          "team_id",
		pendingCTE:         "pending_teams",
		activeCTE:          "active_teams",
		pagesCTE:           "team_pages",
		label:              "team live balance adjustment",
		claimLockKey:       liveTeamBalanceOutboxClaimLockKey,
		unbrokenPrefixLock: true,
		isolateDecodeError: true,
	}
)

var (
	liveBalanceOutboxScanWindowSQL     = buildLiveBalanceOutboxScanWindowSQL(userLiveBalanceOutboxSpec)
	liveTeamBalanceOutboxScanWindowSQL = buildLiveBalanceOutboxScanWindowSQL(teamLiveBalanceOutboxSpec)
	liveBalanceOutboxClaimSQL          = buildLiveBalanceOutboxClaimSQL(userLiveBalanceOutboxSpec)
	liveTeamBalanceOutboxClaimSQL      = buildLiveBalanceOutboxClaimSQL(teamLiveBalanceOutboxSpec)
)

func buildLiveBalanceOutboxScanWindowSQL(spec liveBalanceOutboxSpec) string {
	return fmt.Sprintf(`
	WITH RECURSIVE %[1]s (%[2]s, depth) AS (
		(
			SELECT o.%[2]s, 1
			FROM %[3]s AS o
			WHERE o.delivered_at IS NULL AND o.%[2]s > $1
			ORDER BY o.%[2]s, o.id
			LIMIT 1
		)
		UNION ALL
		SELECT (
			SELECT o.%[2]s
			FROM %[3]s AS o
			WHERE o.delivered_at IS NULL AND o.%[2]s > p.%[2]s
			ORDER BY o.%[2]s, o.id
			LIMIT 1
		), p.depth + 1
		FROM %[1]s AS p
		WHERE p.%[2]s IS NOT NULL AND p.depth < 512
	)
	SELECT COUNT(%[2]s), COALESCE(MAX(%[2]s), 0)
	FROM %[1]s
	WHERE %[2]s IS NOT NULL
`, spec.pendingCTE, spec.entityCol, spec.tableName)
}

func buildLiveBalanceOutboxClaimSQL(spec liveBalanceOutboxSpec) string {
	readySelect := "page.id, page.seq"
	tailCTEs := fmt.Sprintf(`), candidates AS (
		SELECT page.id FROM ready_pages AS page
		WHERE page.ready
		-- Round-robin across selected entities, always retaining each entity's prefix.
		ORDER BY page.seq, page.id
		LIMIT $2
	), claimed AS (
		SELECT o.id
		FROM %[1]s AS o
		JOIN candidates AS c ON c.id = o.id
		FOR UPDATE OF o SKIP LOCKED
	)`, spec.tableName)
	if spec.unbrokenPrefixLock {
		readySelect = fmt.Sprintf("page.%s, page.id, page.seq", spec.entityCol)
		tailCTEs = fmt.Sprintf(`), candidates AS MATERIALIZED (
		SELECT page.%[2]s, page.id, page.seq FROM ready_pages AS page
		WHERE page.ready
		ORDER BY page.seq, page.id
		LIMIT $2
	), locked AS MATERIALIZED (
		SELECT o.id, c.%[2]s, c.seq
		FROM %[1]s AS o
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
			WHERE missing.%[2]s = l.%[2]s
				AND missing.seq < l.seq
				AND NOT EXISTS (
					SELECT 1
					FROM locked AS present
					WHERE present.id = missing.id
				)
		)
	)`, spec.tableName, spec.entityCol)
	}

	return fmt.Sprintf(`
	WITH RECURSIVE %[1]s (%[2]s, depth) AS (
		-- Loose index scan over partial pending index (entity_id, id) WHERE delivered_at IS NULL,
		-- starting past the rotating cursor ($5). p.depth < 512 bounds worst-case scans.
		(
			SELECT o.%[2]s, 1
			FROM %[3]s AS o
			WHERE o.delivered_at IS NULL AND o.%[2]s > $5
			ORDER BY o.%[2]s, o.id
			LIMIT 1
		)
		UNION ALL
		SELECT (
			SELECT o.%[2]s
			FROM %[3]s AS o
			WHERE o.delivered_at IS NULL AND o.%[2]s > p.%[2]s
			ORDER BY o.%[2]s, o.id
			LIMIT 1
		), p.depth + 1
		FROM %[1]s AS p
		WHERE p.%[2]s IS NOT NULL AND p.depth < 512
	), %[4]s AS (
		SELECT p.%[2]s, first_event.id AS first_id, first_event.available_at, first_event.predecessor_id
		FROM %[1]s AS p
		CROSS JOIN LATERAL (
			SELECT o.id, o.predecessor_id, o.available_at, o.claimed_at
			FROM %[3]s AS o
			WHERE o.%[2]s = p.%[2]s AND o.delivered_at IS NULL
			ORDER BY o.id
			LIMIT 1
		) AS first_event
		WHERE p.%[2]s IS NOT NULL
			AND first_event.available_at <= NOW()
			AND (first_event.claimed_at IS NULL OR first_event.claimed_at < NOW() - ($3 * INTERVAL '1 second'))
			AND (first_event.predecessor_id = 0 OR COALESCE((
				SELECT predecessor.delivered_at IS NOT NULL
				FROM %[3]s AS predecessor
				WHERE predecessor.id = first_event.predecessor_id
			), TRUE))
		LIMIT 8
	), %[5]s AS (
		SELECT active.%[2]s, page.id, page.predecessor_id, page.available_at, page.claimed_at,
			row_number() OVER (PARTITION BY active.%[2]s ORDER BY page.id) AS seq,
			lag(page.id) OVER (PARTITION BY active.%[2]s ORDER BY page.id) AS previous_id
		FROM %[4]s AS active
		CROSS JOIN LATERAL (
			SELECT o.id, o.predecessor_id, o.available_at, o.claimed_at
			FROM %[3]s AS o
			WHERE o.%[2]s = active.%[2]s AND o.delivered_at IS NULL
			ORDER BY o.id
			LIMIT $4
		) AS page
	), ready_pages AS (
		SELECT %[6]s,
			BOOL_AND(
				(page.seq = 1 OR page.predecessor_id = page.previous_id)
				AND page.available_at <= NOW()
				AND (page.claimed_at IS NULL OR page.claimed_at < NOW() - ($3 * INTERVAL '1 second'))
			) OVER (PARTITION BY page.%[2]s ORDER BY page.id ROWS UNBOUNDED PRECEDING) AS ready
		FROM %[5]s AS page
	%[7]s
	UPDATE %[3]s AS o
	SET claimed_at = NOW(),
		claimed_by = $1,
		updated_at = NOW()
	FROM claimed AS c
	WHERE o.id = c.id
	RETURNING o.id, o.%[2]s, o.predecessor_id, o.delta::text, o.attempts, o.created_at
`, spec.pendingCTE, spec.entityCol, spec.tableName, spec.activeCTE, spec.pagesCTE, readySelect, tailCTEs)
}

type liveBalanceOutboxClaimedRow struct {
	id                int64
	entityID          int64
	predecessorID     int64
	deltaUnits        int64
	attempts          int
	createdAt         time.Time
	requiresReconcile bool
	decodeError       string
}

func (r *liveBalanceAdjustmentOutboxRepository) Claim(
	ctx context.Context,
	workerID string,
	limit int,
	lease time.Duration,
) ([]service.LiveBalanceAdjustmentEvent, error) {
	if r == nil || r.db == nil {
		return nil, errors.New(userLiveBalanceOutboxSpec.label + " outbox database is unavailable")
	}
	rows, err := r.claimOutboxRows(ctx, userLiveBalanceOutboxSpec, &r.cursorUserID, liveBalanceOutboxClaimSQL, liveBalanceOutboxScanWindowSQL, workerID, limit, lease)
	if err != nil {
		return nil, err
	}
	events := make([]service.LiveBalanceAdjustmentEvent, len(rows))
	for i, row := range rows {
		events[i] = service.LiveBalanceAdjustmentEvent{
			ID:            row.id,
			UserID:        row.entityID,
			PredecessorID: row.predecessorID,
			DeltaUnits:    row.deltaUnits,
			Attempts:      row.attempts,
			CreatedAt:     row.createdAt,
		}
	}
	return events, nil
}

func (r *liveBalanceAdjustmentOutboxRepository) claimOutboxRows(
	ctx context.Context,
	spec liveBalanceOutboxSpec,
	cursor *atomic.Int64,
	claimSQL string,
	scanWindowSQL string,
	workerID string,
	limit int,
	lease time.Duration,
) ([]liveBalanceOutboxClaimedRow, error) {
	if r == nil || r.db == nil {
		return nil, errors.New(spec.label + " outbox database is unavailable")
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
	if err := tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock($1::bigint)`, spec.claimLockKey).Scan(&acquired); err != nil {
		rollback()
		return nil, err
	}
	if !acquired {
		rollback()
		return []liveBalanceOutboxClaimedRow{}, nil
	}

	// ponytail: transaction-local planner hint, not an index hint. Discourage
	// extra Sort on the loose index scan / LATERAL probes and keep JIT off.
	if _, err := tx.ExecContext(ctx, liveBalanceOutboxClaimPlannerSQL); err != nil {
		rollback()
		return nil, fmt.Errorf("configure %s claim planner: %w", spec.label, err)
	}

	startCursor := cursor.Load()
	if startCursor < 0 {
		startCursor = 0
	}

	var (
		nextCursor        int64
		cursorReady       bool
		activeStartCursor = startCursor
	)
	events, err := queryLiveBalanceOutboxClaimRows(ctx, tx, spec, claimSQL, workerID, limit, leaseSeconds, activeStartCursor)
	if err != nil {
		rollback()
		return nil, err
	}
	if len(events) == 0 {
		scannedCount, scannedMaxID, scanErr := queryLiveBalanceOutboxScanWindowSQL(ctx, tx, scanWindowSQL, activeStartCursor)
		if scanErr != nil {
			rollback()
			return nil, scanErr
		}
		if scannedCount >= liveBalanceOutboxScanWindowLimit && scannedMaxID > activeStartCursor {
			nextCursor = scannedMaxID
			cursorReady = true
		} else if activeStartCursor > 0 {
			activeStartCursor = 0
			events, err = queryLiveBalanceOutboxClaimRows(ctx, tx, spec, claimSQL, workerID, limit, leaseSeconds, 0)
			if err != nil {
				rollback()
				return nil, err
			}
			if len(events) == 0 {
				wrapCount, wrapMaxID, wrapErr := queryLiveBalanceOutboxScanWindowSQL(ctx, tx, scanWindowSQL, 0)
				if wrapErr != nil {
					rollback()
					return nil, wrapErr
				}
				if wrapCount >= liveBalanceOutboxScanWindowLimit && wrapMaxID > 0 {
					nextCursor = wrapMaxID
					cursorReady = true
				}
			}
		}
	}
	if !cursorReady && len(events) > 0 {
		expectedFullBatch := liveBalanceOutboxActiveUserLimit
		if limit < expectedFullBatch {
			expectedFullBatch = limit
		}
		seenEntities := make(map[int64]struct{}, expectedFullBatch)
		var maxEntityID int64
		for i := range events {
			eid := events[i].entityID
			seenEntities[eid] = struct{}{}
			if eid > maxEntityID {
				maxEntityID = eid
			}
		}
		if len(seenEntities) >= expectedFullBatch {
			nextCursor = maxEntityID
			cursorReady = true
		} else {
			scannedCount, scannedMaxID, scanErr := queryLiveBalanceOutboxScanWindowSQL(ctx, tx, scanWindowSQL, activeStartCursor)
			if scanErr != nil {
				rollback()
				return nil, scanErr
			}
			if scannedCount >= liveBalanceOutboxScanWindowLimit && scannedMaxID > activeStartCursor {
				nextCursor = scannedMaxID
				cursorReady = true
			}
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}

	if cursorReady {
		cursor.Store(nextCursor)
	} else {
		cursor.Store(0)
	}

	sort.Slice(events, func(i, j int) bool { return events[i].id < events[j].id })
	return events, nil
}

func queryLiveBalanceOutboxScanWindowSQL(
	ctx context.Context,
	tx *sql.Tx,
	scanWindowSQL string,
	startEntityID int64,
) (int, int64, error) {
	var count int
	var maxEntityID int64
	if err := tx.QueryRowContext(ctx, scanWindowSQL, startEntityID).Scan(&count, &maxEntityID); err != nil {
		return 0, 0, err
	}
	return count, maxEntityID, nil
}

func queryLiveBalanceOutboxClaimRows(
	ctx context.Context,
	tx *sql.Tx,
	spec liveBalanceOutboxSpec,
	claimSQL string,
	workerID string,
	limit int,
	leaseSeconds int64,
	startEntityID int64,
) ([]liveBalanceOutboxClaimedRow, error) {
	rows, err := tx.QueryContext(ctx, claimSQL,
		workerID, limit, leaseSeconds, service.LiveBalanceOutboxPerUserMaxBatchSize, startEntityID)
	if err != nil {
		return nil, err
	}

	events := make([]liveBalanceOutboxClaimedRow, 0, limit)
	var minReconcileIDByEntity map[int64]int64
	if spec.isolateDecodeError {
		minReconcileIDByEntity = make(map[int64]int64)
	}
	for rows.Next() {
		var event liveBalanceOutboxClaimedRow
		var deltaText string
		if err := rows.Scan(
			&event.id,
			&event.entityID,
			&event.predecessorID,
			&deltaText,
			&event.attempts,
			&event.createdAt,
		); err != nil {
			_ = rows.Close()
			return nil, err
		}
		delta, err := decimal.NewFromString(deltaText)
		if err != nil {
			if !spec.isolateDecodeError {
				_ = rows.Close()
				return nil, fmt.Errorf("parse %s %d: %w", spec.label, event.id, err)
			}
			event.requiresReconcile = true
			event.decodeError = fmt.Sprintf("parse %s %d: %v", spec.label, event.id, err)
			if cur, exists := minReconcileIDByEntity[event.entityID]; !exists || event.id < cur {
				minReconcileIDByEntity[event.entityID] = event.id
			}
			events = append(events, event)
			continue
		}
		deltaUnits := delta.Shift(liveBalanceMoneyScale)
		if !deltaUnits.Equal(deltaUnits.Truncate(0)) || deltaUnits.IsZero() ||
			deltaUnits.GreaterThan(decimal.NewFromInt(maxExactLuaInteger)) ||
			deltaUnits.LessThan(decimal.NewFromInt(-maxExactLuaInteger)) {
			if !spec.isolateDecodeError {
				_ = rows.Close()
				return nil, fmt.Errorf("%s %d exceeds exact Redis money range", spec.label, event.id)
			}
			event.requiresReconcile = true
			event.decodeError = fmt.Sprintf("%s %d exceeds exact Redis money range", spec.label, event.id)
			if cur, exists := minReconcileIDByEntity[event.entityID]; !exists || event.id < cur {
				minReconcileIDByEntity[event.entityID] = event.id
			}
			events = append(events, event)
			continue
		}
		event.deltaUnits = deltaUnits.IntPart()
		events = append(events, event)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	// Never discard undecodable/out-of-range deltas by setting delivered_at here:
	// keep the first undecodable event claimed as a durable reconciliation task
	// and release only later events for that same entity without altering their
	// attempts/available_at so they wait behind reconciliation.
	if len(minReconcileIDByEntity) > 0 {
		var releaseIDs []int64
		filtered := make([]liveBalanceOutboxClaimedRow, 0, len(events))
		for _, ev := range events {
			if minBadID, hasBad := minReconcileIDByEntity[ev.entityID]; hasBad && ev.id > minBadID {
				releaseIDs = append(releaseIDs, ev.id)
				continue
			}
			filtered = append(filtered, ev)
		}
		if len(releaseIDs) > 0 {
			releaseSQL := fmt.Sprintf(`
				UPDATE %s
				SET claimed_at = NULL,
					claimed_by = NULL,
					updated_at = NOW()
				WHERE id = ANY($1::bigint[]) AND claimed_by = $2 AND delivered_at IS NULL
			`, spec.tableName)
			if _, relErr := tx.ExecContext(ctx, releaseSQL, pq.Array(releaseIDs), workerID); relErr != nil {
				return nil, relErr
			}
		}
		events = filtered
	}
	return events, nil
}

const (
	outboxSetMarkDeliveredSQL = `delivered_at = NOW(), claimed_at = NULL, claimed_by = NULL, last_error = NULL, updated_at = NOW()`
	outboxSetAbandonSQL       = `delivered_at = NOW(), claimed_at = NULL, claimed_by = NULL, last_error = $3, updated_at = NOW()`
	outboxSetRetrySQL         = `attempts = attempts + 1, available_at = $3, last_error = $4, claimed_at = NULL, claimed_by = NULL, updated_at = NOW()`
	outboxSetReleaseSQL       = `claimed_at = NULL, claimed_by = NULL, updated_at = NOW()`
)

func (r *liveBalanceAdjustmentOutboxRepository) execClaimedSingle(
	ctx context.Context,
	spec liveBalanceOutboxSpec,
	setClause string,
	id int64,
	workerID string,
	operation string,
	extraArgs ...any,
) error {
	if r == nil || r.db == nil {
		return errors.New(spec.label + " outbox database is unavailable")
	}
	args := make([]any, 0, 2+len(extraArgs))
	args = append(args, id, workerID)
	args = append(args, extraArgs...)
	query := fmt.Sprintf(`UPDATE %s SET %s WHERE id = $1 AND claimed_by = $2 AND delivered_at IS NULL`, spec.tableName, setClause)
	result, err := r.db.ExecContext(ctx, query, args...)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return fmt.Errorf("%s %d is no longer claimed by %s during %s", spec.label, id, workerID, operation)
	}
	return nil
}

func (r *liveBalanceAdjustmentOutboxRepository) execClaimedBatch(
	ctx context.Context,
	spec liveBalanceOutboxSpec,
	setClause string,
	ids []int64,
	workerID string,
	duringSuffix string,
	extraArgs ...any,
) (int64, error) {
	if r == nil || r.db == nil {
		return 0, errors.New(spec.label + " outbox database is unavailable")
	}
	if len(ids) == 0 {
		return 0, nil
	}
	args := make([]any, 0, 2+len(extraArgs))
	args = append(args, pq.Array(ids), workerID)
	args = append(args, extraArgs...)
	query := fmt.Sprintf(`UPDATE %s SET %s WHERE id = ANY($1::bigint[]) AND claimed_by = $2 AND delivered_at IS NULL`, spec.tableName, setClause)
	result, err := r.db.ExecContext(ctx, query, args...)
	if err != nil {
		return 0, err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if affected != int64(len(ids)) {
		return affected, fmt.Errorf("%s batch claim changed%s: updated %d of %d", spec.label, duringSuffix, affected, len(ids))
	}
	return affected, nil
}

func (r *liveBalanceAdjustmentOutboxRepository) deleteDeliveredRows(
	ctx context.Context,
	spec liveBalanceOutboxSpec,
	before time.Time,
	limit int,
) (int64, error) {
	if r == nil || r.db == nil {
		return 0, errors.New(spec.label + " outbox database is unavailable")
	}
	if limit <= 0 {
		limit = 10000
	}
	query := fmt.Sprintf(`
		WITH doomed AS (
			SELECT id
			FROM %[1]s
			WHERE delivered_at IS NOT NULL AND delivered_at < $1
			ORDER BY delivered_at, id
			LIMIT $2
			FOR UPDATE SKIP LOCKED
		)
		DELETE FROM %[1]s AS o
		USING doomed
		WHERE o.id = doomed.id
	`, spec.tableName)
	result, err := r.db.ExecContext(ctx, query, before, limit)
	if err != nil {
		return 0, err
	}
	return result.RowsAffected()
}

func (r *liveBalanceAdjustmentOutboxRepository) queryOutboxStats(
	ctx context.Context,
	spec liveBalanceOutboxSpec,
	statsSQL string,
) (service.LiveBalanceAdjustmentOutboxStats, error) {
	var (
		stats     service.LiveBalanceAdjustmentOutboxStats
		oldest    sql.NullTime
		lastError sql.NullString
	)
	if r == nil || r.db == nil {
		return stats, errors.New(spec.label + " outbox database is unavailable")
	}
	err := r.db.QueryRowContext(ctx, statsSQL).Scan(&stats.Pending, &stats.Delivered, &oldest, &stats.MaxAttempts, &lastError)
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

func (r *liveBalanceAdjustmentOutboxRepository) MarkDelivered(ctx context.Context, id int64, workerID string) error {
	return r.execClaimedSingle(ctx, userLiveBalanceOutboxSpec, outboxSetMarkDeliveredSQL, id, workerID, "mark delivered")
}

func (r *liveBalanceAdjustmentOutboxRepository) MarkDeliveredBatch(ctx context.Context, ids []int64, workerID string) error {
	_, err := r.execClaimedBatch(ctx, userLiveBalanceOutboxSpec, outboxSetMarkDeliveredSQL, ids, workerID, "")
	return err
}

// AbandonClaimed marks a poison row as delivered without projecting it to Redis
// and records why. The database balance stays authoritative; the next successful
// repair (or the next event for that user) re-anchors the Redis projection, so
// this only stops the row from blocking the user's chain forever.
func (r *liveBalanceAdjustmentOutboxRepository) AbandonClaimed(
	ctx context.Context,
	id int64,
	workerID string,
	reason string,
) error {
	return r.execClaimedSingle(ctx, userLiveBalanceOutboxSpec, outboxSetAbandonSQL, id, workerID, "abandon", reason)
}

func (r *liveBalanceAdjustmentOutboxRepository) AbandonClaimedBatch(
	ctx context.Context, ids []int64, workerID string, reason string,
) error {
	_, err := r.execClaimedBatch(ctx, userLiveBalanceOutboxSpec, outboxSetAbandonSQL, ids, workerID, " during abandon", reason)
	return err
}

func (r *liveBalanceAdjustmentOutboxRepository) RetryClaimed(ctx context.Context,
	id int64,
	workerID string,
	availableAt time.Time,
	lastError string,
) error {
	return r.execClaimedSingle(ctx, userLiveBalanceOutboxSpec, outboxSetRetrySQL, id, workerID, "retry", availableAt, lastError)
}

func (r *liveBalanceAdjustmentOutboxRepository) RetryClaimedBatch(
	ctx context.Context, ids []int64, workerID string, availableAt time.Time, lastError string,
) error {
	_, err := r.execClaimedBatch(ctx, userLiveBalanceOutboxSpec, outboxSetRetrySQL, ids, workerID, " during retry", availableAt, lastError)
	return err
}

func (r *liveBalanceAdjustmentOutboxRepository) DeleteDelivered(
	ctx context.Context,
	before time.Time,
	limit int,
) (int64, error) {
	return r.deleteDeliveredRows(ctx, userLiveBalanceOutboxSpec, before, limit)
}

// liveBalanceOutboxStatsSQL splits pending and delivered predicates so PG uses
// idx_live_balance_adjustment_outbox_pending (WHERE delivered_at IS NULL) and
// idx_live_balance_adjustment_outbox_delivered (WHERE delivered_at IS NOT NULL,
// index-only scan) instead of a full-table scan with FILTER clauses.
const liveBalanceOutboxStatsSQL = `
		SELECT
			pending.pending_count,
			(
				SELECT COUNT(*)
				FROM live_balance_adjustment_outbox
				WHERE delivered_at IS NOT NULL
			),
			pending.oldest_created_at,
			pending.max_attempts,
			(
				SELECT last_error
				FROM live_balance_adjustment_outbox
				WHERE delivered_at IS NULL AND last_error IS NOT NULL
				ORDER BY available_at DESC, id DESC
				LIMIT 1
			)
		FROM (
			SELECT
				COUNT(*) AS pending_count,
				MIN(created_at) AS oldest_created_at,
				COALESCE(MAX(attempts), 0) AS max_attempts
			FROM live_balance_adjustment_outbox
			WHERE delivered_at IS NULL
		) AS pending
`

func (r *liveBalanceAdjustmentOutboxRepository) Stats(ctx context.Context) (service.LiveBalanceAdjustmentOutboxStats, error) {
	return r.queryOutboxStats(ctx, userLiveBalanceOutboxSpec, liveBalanceOutboxStatsSQL)
}
