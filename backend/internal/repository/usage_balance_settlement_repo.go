package repository

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"io"
	"sort"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
	"go.uber.org/zap"
)

const (
	usageBalanceSettlementAdvisoryLock        int64 = 0x5355423242414c // "SUB2BAL"
	usageBalanceSettlementCleanupAdvisoryLock int64 = 0x5355423242434c // "SUB2BCL"

	// balanceSettlementStalledAttemptsThreshold 是触发长退避与运维告警的连续失败次数阈值。
	// 达到该阈值后保持 status = 3（绝不转入 status = 6，避免漏算团队未结负债或误杀同批无辜用户），
	// 仅将退避上限从 30s 提升至 300s 并输出结构化 Error 日志供排查；同时从正常 2000 行批次与
	// 降级判定 OldestAge 中隔离，改由小批单实体重试避免 1 条毒行连坐整批与锁死集群降级。
	balanceSettlementStalledAttemptsThreshold = 20
	// balanceSettlementSplitMaxSubTxs 限制单次失败批拆批隔离的最多子事务数，
	// 防止全库故障期间拆批放大事务量。
	balanceSettlementSplitMaxSubTxs = 32
	// balanceSettlementDefaultStalledLimit 是卡死行隔离重试的默认小批上限。
	balanceSettlementDefaultStalledLimit = 8
)

// 部分索引 SQL 硬编码了 status 字面量（3=Pending, 4=Applied, 5=Refunded），
// 编译期钉住枚举值避免漂移，同时确保 PostgreSQL generic plan 始终命中对应部分索引。
const (
	_ uint = uint(service.BalanceSettlementPending - 3)
	_ uint = uint(3 - service.BalanceSettlementPending)
	_ uint = uint(service.BalanceSettlementApplied - 4)
	_ uint = uint(4 - service.BalanceSettlementApplied)
	_ uint = uint(service.BalanceSettlementRefunded - 5)
	_ uint = uint(5 - service.BalanceSettlementRefunded)
)

// balanceSettlementBacklogSQL 读取队列积压，检查行数严格上界为 $1，与队列深度无关：
//
//   - 在部分索引 idx_billing_balance_settlements_pending (available_at, id)
//     WHERE status = 3 上按索引序只取有界头窗 head_sample（LIMIT $1），绝不因
//     attempts 过滤在 20 万行全活跃或全卡死分布下扫穿整张索引；
//   - 单次在 head_sample 上同时聚合 pending、active_pending（attempts < $2）、
//     stalled_count（attempts >= $2）与非卡死最老等待时长，零全表扫、零 Sort、
//     零 FOR UPDATE，且 active_pending 单独计数避免 Pending - StalledCount 双触顶归零。
//
// 这里使用字面量 status = 3（对应 service.BalanceSettlementPending）而非参数占位符，
// 确保即使在 plan_cache_mode = force_generic_plan 或未来使用 prepared statement 时，
// 规划器也始终能匹配部分索引 idx_billing_balance_settlements_pending。
const balanceSettlementBacklogSQL = `
	WITH head_sample AS (
		SELECT attempts, created_at
		FROM billing_balance_settlements
		WHERE status = 3
		ORDER BY available_at, id
		LIMIT $1
	)
	SELECT
		COUNT(*)::bigint,
		COUNT(*) FILTER (WHERE attempts < $2)::bigint,
		COUNT(*) FILTER (WHERE attempts >= $2)::bigint,
		GREATEST(
			0,
			COALESCE(
				EXTRACT(EPOCH FROM (NOW() - MIN(created_at) FILTER (WHERE attempts < $2))) * 1000,
				0
			)
		)::bigint
	FROM head_sample
`

type usageBalanceSettlementRepository struct {
	db *sql.DB
}

func NewUsageBalanceSettlementRepository(db *sql.DB) service.UsageBalanceSettlementRepository {
	return &usageBalanceSettlementRepository{db: db}
}

// BalanceSettlementBacklog 实现 service.UsageBalanceSettlementBacklogReader。
func (r *usageBalanceSettlementRepository) BalanceSettlementBacklog(
	ctx context.Context,
	depthCap int64,
) (service.UsageBalanceSettlementBacklog, error) {
	if r == nil || r.db == nil {
		return service.UsageBalanceSettlementBacklog{}, errors.New("balance settlement database is unavailable")
	}
	if depthCap <= 0 {
		depthCap = 20000
	}
	var pending, activePending, stalledCount, oldestMs int64
	if err := r.db.QueryRowContext(
		ctx,
		balanceSettlementBacklogSQL,
		depthCap,
		balanceSettlementStalledAttemptsThreshold,
	).Scan(&pending, &activePending, &stalledCount, &oldestMs); err != nil {
		return service.UsageBalanceSettlementBacklog{}, err
	}
	return service.UsageBalanceSettlementBacklog{
		Pending:          pending,
		PendingCapped:    pending >= depthCap,
		ActivePending:    activePending,
		HasActivePending: true,
		OldestAge:        time.Duration(oldestMs) * time.Millisecond,
		StalledCount:     stalledCount,
	}, nil
}

type pendingBalanceSettlement struct {
	id               int64
	userID           int64
	teamID           int64
	amount           decimal.Decimal
	walletPreapplied bool
}

type settlementEntityGroup struct {
	isTeam   bool
	entityID int64
	ids      []int64
}

func groupPendingBalanceSettlementsByEntity(pending []pendingBalanceSettlement) []settlementEntityGroup {
	byTeam := make(map[int64][]int64)
	byUser := make(map[int64][]int64)
	for _, item := range pending {
		if item.teamID > 0 {
			byTeam[item.teamID] = append(byTeam[item.teamID], item.id)
		} else {
			byUser[item.userID] = append(byUser[item.userID], item.id)
		}
	}
	groups := make([]settlementEntityGroup, 0, len(byTeam)+len(byUser))
	teamIDs := make([]int64, 0, len(byTeam))
	for tid := range byTeam {
		teamIDs = append(teamIDs, tid)
	}
	sort.Slice(teamIDs, func(i, j int) bool { return teamIDs[i] < teamIDs[j] })
	for _, tid := range teamIDs {
		groups = append(groups, settlementEntityGroup{isTeam: true, entityID: tid, ids: byTeam[tid]})
	}
	userIDs := make([]int64, 0, len(byUser))
	for uid := range byUser {
		userIDs = append(userIDs, uid)
	}
	sort.Slice(userIDs, func(i, j int) bool { return userIDs[i] < userIDs[j] })
	for _, uid := range userIDs {
		groups = append(groups, settlementEntityGroup{isTeam: false, entityID: uid, ids: byUser[uid]})
	}
	return groups
}

func collectSettlementGroupIDs(groups []settlementEntityGroup) []int64 {
	total := 0
	for _, g := range groups {
		total += len(g.ids)
	}
	ids := make([]int64, 0, total)
	for _, g := range groups {
		ids = append(ids, g.ids...)
	}
	return ids
}

func isSettlementInfraError(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, context.Canceled) ||
		errors.Is(err, context.DeadlineExceeded) ||
		errors.Is(err, driver.ErrBadConn) ||
		errors.Is(err, sql.ErrConnDone) ||
		errors.Is(err, io.EOF) ||
		errors.Is(err, io.ErrUnexpectedEOF) {
		return true
	}
	var pqErr *pq.Error
	if errors.As(err, &pqErr) {
		code := string(pqErr.Code)
		if strings.HasPrefix(code, "08") || code == "53300" || code == "57P01" || code == "57P02" || code == "57P03" {
			return true
		}
	}
	return false
}

func (r *usageBalanceSettlementRepository) FlushPendingBalanceSettlements(
	ctx context.Context,
	limit int,
) ([]service.UsageBalanceSettlementResult, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("balance settlement database is unavailable")
	}
	if limit <= 0 {
		limit = 1000
	}

	results, selected, err := r.flushPendingBalanceSettlementBatch(ctx, limit)
	if err == nil {
		return results, nil
	}
	if len(selected) == 0 {
		return nil, err
	}

	groups := groupPendingBalanceSettlementsByEntity(selected)
	// Single-entity failure or infra/context failure: directly record backoff
	// without spawning split transactions.
	if len(groups) <= 1 || ctx.Err() != nil || isSettlementInfraError(err) {
		r.recordBalanceSettlementFailureBestEffort(collectSettlementGroupIDs(groups), err)
		return nil, err
	}

	// Multi-entity batch failure: isolate failing entities via bounded binary split
	// so one poison row/user never backs off 1999 innocent rows or halts burst drain.
	return r.flushIsolatedSettlementGroups(ctx, groups, err)
}

func (r *usageBalanceSettlementRepository) flushPendingBalanceSettlementBatch(
	ctx context.Context,
	limit int,
) ([]service.UsageBalanceSettlementResult, []pendingBalanceSettlement, error) {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var leader bool
	if err := tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock($1)`, usageBalanceSettlementAdvisoryLock).Scan(&leader); err != nil {
		return nil, nil, err
	}
	if !leader {
		if err := tx.Commit(); err != nil {
			return nil, nil, err
		}
		return []service.UsageBalanceSettlementResult{}, nil, nil
	}
	if _, err := tx.ExecContext(ctx, `SET LOCAL lock_timeout = '2s'`); err != nil {
		return nil, nil, err
	}
	if _, err := tx.ExecContext(ctx, `SET LOCAL statement_timeout = '12s'`); err != nil {
		return nil, nil, err
	}

	rows, err := tx.QueryContext(ctx, `
		SELECT id, user_id, team_id, amount_usd::text, wallet_preapplied
		FROM billing_balance_settlements
		WHERE status = 3 AND attempts < $2 AND available_at <= NOW()
		ORDER BY available_at, id
		LIMIT $1
		FOR UPDATE SKIP LOCKED
	`, limit, balanceSettlementStalledAttemptsThreshold)
	if err != nil {
		return nil, nil, err
	}

	pending, err := scanPendingBalanceSettlementRows(rows, limit)
	if err != nil {
		return nil, nil, err
	}
	if len(pending) == 0 {
		if err := tx.Commit(); err != nil {
			return nil, nil, err
		}
		return []service.UsageBalanceSettlementResult{}, nil, nil
	}

	results, err := applyPendingBalanceSettlementBatchInTx(ctx, tx, pending)
	if err != nil {
		return nil, pending, err
	}
	if err := tx.Commit(); err != nil {
		return nil, pending, err
	}
	return results, nil, nil
}

func (r *usageBalanceSettlementRepository) flushIsolatedSettlementGroups(
	ctx context.Context,
	groups []settlementEntityGroup,
	cause error,
) ([]service.UsageBalanceSettlementResult, error) {
	var (
		settledResults  []service.UsageBalanceSettlementResult
		failedEntities  int
		skippedEntities int
		skippedRows     int
		budgetExhausted bool
		ctxAborted      bool
		infraAborted    bool
		lastErr         = cause
		subTxCount      int
	)
	recordSkipped := func(slice []settlementEntityGroup) {
		skippedEntities += len(slice)
		for _, g := range slice {
			skippedRows += len(g.ids)
		}
	}
	var process func(slice []settlementEntityGroup)
	process = func(slice []settlementEntityGroup) {
		if len(slice) == 0 {
			return
		}
		if ctx.Err() != nil || infraAborted || subTxCount >= balanceSettlementSplitMaxSubTxs {
			if ctx.Err() != nil {
				ctxAborted = true
			} else if subTxCount >= balanceSettlementSplitMaxSubTxs {
				budgetExhausted = true
			}
			// Never advance attempts/backoff on unvisited groups: leave them
			// untouched in status=3 so the next normal pass can settle them cleanly.
			recordSkipped(slice)
			return
		}
		ids := collectSettlementGroupIDs(slice)
		subTxCount++
		res, err := r.flushSpecificBalanceSettlementIDs(ctx, ids, false)
		if err == nil {
			settledResults = append(settledResults, res...)
			return
		}
		lastErr = err
		if ctx.Err() != nil {
			ctxAborted = true
			recordSkipped(slice)
			return
		}
		if len(slice) == 1 {
			r.recordBalanceSettlementFailureBestEffort(ids, err)
			failedEntities++
			return
		}
		if isSettlementInfraError(err) {
			r.recordBalanceSettlementFailureBestEffort(ids, err)
			failedEntities += len(slice)
			infraAborted = true
			return
		}
		mid := len(slice) / 2
		process(slice[:mid])
		process(slice[mid:])
	}

	mid := len(groups) / 2
	process(groups[:mid])
	process(groups[mid:])

	if skippedEntities > 0 {
		logger.L().Warn("billing.balance_settlement_split_aborted",
			zap.Int("settled_entities", len(settledResults)),
			zap.Int("failed_entities", failedEntities),
			zap.Int("skipped_entities", skippedEntities),
			zap.Int("skipped_rows", skippedRows),
			zap.Int("sub_txs", subTxCount),
			zap.Bool("budget_exhausted", budgetExhausted),
			zap.Bool("ctx_aborted", ctxAborted),
			zap.Bool("infra_aborted", infraAborted),
			zap.Error(lastErr),
		)
	}
	if failedEntities > 0 && len(settledResults) > 0 {
		logger.L().Warn("billing.balance_settlement_isolated_failed_entities",
			zap.Int("settled_entities", len(settledResults)),
			zap.Int("failed_entities", failedEntities),
			zap.Int("sub_txs", subTxCount),
			zap.Error(lastErr),
		)
	}
	if len(settledResults) > 0 {
		return settledResults, nil
	}
	return nil, lastErr
}

// FlushStalledBalanceSettlements 实现 service.UsageBalanceSettlementStalledFlusher：
// 单独捞取达到卡死阈值（attempts >= 20）且退避到期的结算行，按单个用户/团队隔离在独立小事务中重试，
// 既保证长故障恢复后仍可自愈，又绝不污染正常 2000 行批次或互相连坐。
func (r *usageBalanceSettlementRepository) FlushStalledBalanceSettlements(
	ctx context.Context,
	limit int,
) ([]service.UsageBalanceSettlementResult, error) {
	if r == nil || r.db == nil {
		return nil, errors.New("balance settlement database is unavailable")
	}
	if limit <= 0 {
		limit = balanceSettlementDefaultStalledLimit
	}

	rows, err := r.db.QueryContext(ctx, `
		SELECT id, user_id, team_id, amount_usd::text, wallet_preapplied
		FROM billing_balance_settlements
		WHERE status = 3 AND attempts >= $2 AND available_at <= NOW()
		ORDER BY available_at, id
		LIMIT $1
	`, limit, balanceSettlementStalledAttemptsThreshold)
	if err != nil {
		return nil, err
	}
	pending, err := scanPendingBalanceSettlementRows(rows, limit)
	if err != nil {
		return nil, err
	}
	if len(pending) == 0 {
		return []service.UsageBalanceSettlementResult{}, nil
	}

	groups := groupPendingBalanceSettlementsByEntity(pending)
	results := make([]service.UsageBalanceSettlementResult, 0, len(groups))
	var lastErr error
	for _, g := range groups {
		if ctx.Err() != nil {
			break
		}
		res, gErr := r.flushSpecificBalanceSettlementIDs(ctx, g.ids, true)
		if gErr != nil {
			lastErr = gErr
			r.recordBalanceSettlementFailureBestEffort(g.ids, gErr)
			if isSettlementInfraError(gErr) {
				break
			}
			continue
		}
		results = append(results, res...)
	}
	if len(results) == 0 && lastErr != nil {
		return nil, lastErr
	}
	return results, nil
}

func (r *usageBalanceSettlementRepository) flushSpecificBalanceSettlementIDs(
	ctx context.Context,
	ids []int64,
	stalledOnly bool,
) ([]service.UsageBalanceSettlementResult, error) {
	if len(ids) == 0 {
		return []service.UsageBalanceSettlementResult{}, nil
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()

	var leader bool
	if err := tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock($1)`, usageBalanceSettlementAdvisoryLock).Scan(&leader); err != nil {
		return nil, err
	}
	if !leader {
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return []service.UsageBalanceSettlementResult{}, nil
	}
	if _, err := tx.ExecContext(ctx, `SET LOCAL lock_timeout = '2s'`); err != nil {
		return nil, err
	}
	if _, err := tx.ExecContext(ctx, `SET LOCAL statement_timeout = '5s'`); err != nil {
		return nil, err
	}

	query := `
		SELECT id, user_id, team_id, amount_usd::text, wallet_preapplied
		FROM billing_balance_settlements
		WHERE id = ANY($1::bigint[]) AND status = 3 AND attempts < $2 AND available_at <= NOW()
		ORDER BY available_at, id
		FOR UPDATE SKIP LOCKED
	`
	if stalledOnly {
		query = `
			SELECT id, user_id, team_id, amount_usd::text, wallet_preapplied
			FROM billing_balance_settlements
			WHERE id = ANY($1::bigint[]) AND status = 3 AND attempts >= $2 AND available_at <= NOW()
			ORDER BY available_at, id
			FOR UPDATE SKIP LOCKED
		`
	}
	rows, err := tx.QueryContext(ctx, query, pq.Array(ids), balanceSettlementStalledAttemptsThreshold)
	if err != nil {
		return nil, err
	}
	pending, err := scanPendingBalanceSettlementRows(rows, len(ids))
	if err != nil {
		return nil, err
	}
	if len(pending) == 0 {
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return []service.UsageBalanceSettlementResult{}, nil
	}
	results, err := applyPendingBalanceSettlementBatchInTx(ctx, tx, pending)
	if err != nil {
		return nil, err
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	return results, nil
}

func (r *usageBalanceSettlementRepository) recordBalanceSettlementFailureBestEffort(ids []int64, cause error) {
	if len(ids) == 0 || cause == nil {
		return
	}
	retryCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	if retryErr := r.recordBalanceSettlementFailure(retryCtx, ids, cause); retryErr != nil {
		logger.L().Warn("billing.balance_settlement_record_failure_failed",
			zap.Int("batch_size", len(ids)),
			zap.Error(retryErr),
		)
	}
}

func scanPendingBalanceSettlementRows(rows *sql.Rows, capacity int) ([]pendingBalanceSettlement, error) {
	if capacity < 0 {
		capacity = 0
	}
	pending := make([]pendingBalanceSettlement, 0, capacity)
	for rows.Next() {
		var item pendingBalanceSettlement
		var teamID sql.NullInt64
		var amountText string
		if err := rows.Scan(&item.id, &item.userID, &teamID, &amountText, &item.walletPreapplied); err != nil {
			_ = rows.Close()
			return nil, err
		}
		if teamID.Valid && teamID.Int64 > 0 {
			item.teamID = teamID.Int64
		}
		var err error
		item.amount, err = decimal.NewFromString(amountText)
		if err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("parse settlement %d amount: %w", item.id, err)
		}
		pending = append(pending, item)
	}
	if err := rows.Close(); err != nil {
		return nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return pending, nil
}

func applyPendingBalanceSettlementBatchInTx(
	ctx context.Context,
	tx *sql.Tx,
	pending []pendingBalanceSettlement,
) ([]service.UsageBalanceSettlementResult, error) {
	totals := make(map[int64]decimal.Decimal)
	preappliedTotals := make(map[int64]decimal.Decimal)
	unappliedTotals := make(map[int64]decimal.Decimal)
	counts := make(map[int64]int)

	teamTotals := make(map[int64]decimal.Decimal)
	teamPreappliedTotals := make(map[int64]decimal.Decimal)
	teamUnappliedTotals := make(map[int64]decimal.Decimal)
	teamCounts := make(map[int64]int)
	for _, item := range pending {
		if item.teamID > 0 {
			teamTotals[item.teamID] = teamTotals[item.teamID].Add(item.amount)
			teamCounts[item.teamID]++
			if item.walletPreapplied {
				teamPreappliedTotals[item.teamID] = teamPreappliedTotals[item.teamID].Add(item.amount)
			} else {
				teamUnappliedTotals[item.teamID] = teamUnappliedTotals[item.teamID].Add(item.amount)
			}
			continue
		}
		totals[item.userID] = totals[item.userID].Add(item.amount)
		counts[item.userID]++
		if item.walletPreapplied {
			preappliedTotals[item.userID] = preappliedTotals[item.userID].Add(item.amount)
		} else {
			unappliedTotals[item.userID] = unappliedTotals[item.userID].Add(item.amount)
		}
	}

	// Acquire row locks in strict teams -> users order to avoid AB-BA deadlocks
	// with team/user billing paths, while scoping sub2api.skip_live_balance_outbox
	// strictly to preapplied updates so unapplied updates still enqueue outbox deltas.
	newTeamBalances, err := applyTeamUsageBalanceSettlementTotals(ctx, tx, teamUnappliedTotals)
	if err != nil {
		return nil, err
	}
	outboxSkipped := false
	if len(teamPreappliedTotals) > 0 {
		if err := skipLiveBalanceAdjustmentOutbox(ctx, tx); err != nil {
			return nil, err
		}
		outboxSkipped = true
		preappliedTeamBalances, err := applyTeamUsageBalanceSettlementTotals(ctx, tx, teamPreappliedTotals)
		if err != nil {
			return nil, err
		}
		for teamID, settled := range preappliedTeamBalances {
			newTeamBalances[teamID] = settled
		}
	}

	if outboxSkipped && len(unappliedTotals) > 0 {
		if _, err := tx.ExecContext(ctx, `RESET sub2api.skip_live_balance_outbox`); err != nil {
			return nil, err
		}
		outboxSkipped = false
	}
	newBalances, err := applyUsageBalanceSettlementTotals(ctx, tx, unappliedTotals)
	if err != nil {
		return nil, err
	}
	if len(preappliedTotals) > 0 {
		if !outboxSkipped {
			if err := skipLiveBalanceAdjustmentOutbox(ctx, tx); err != nil {
				return nil, err
			}
		}
		preappliedBalances, err := applyUsageBalanceSettlementTotals(ctx, tx, preappliedTotals)
		if err != nil {
			return nil, err
		}
		for userID, settled := range preappliedBalances {
			newBalances[userID] = settled
		}
	}
	validIDs := make([]int64, 0, len(pending))
	invalidIDs := make([]int64, 0)
	for _, item := range pending {
		if item.teamID > 0 {
			if _, ok := newTeamBalances[item.teamID]; ok {
				validIDs = append(validIDs, item.id)
			} else {
				invalidIDs = append(invalidIDs, item.id)
			}
			continue
		}
		if _, ok := newBalances[item.userID]; ok {
			validIDs = append(validIDs, item.id)
		} else {
			invalidIDs = append(invalidIDs, item.id)
		}
	}

	if len(validIDs) > 0 {
		markResult, err := tx.ExecContext(ctx, `
			UPDATE billing_balance_settlements
			SET status = $2,
				attempts = attempts + 1,
				applied_at = NOW(),
				last_error = NULL,
				updated_at = NOW()
			WHERE id = ANY($1::bigint[]) AND status = $3
		`, pq.Array(validIDs), service.BalanceSettlementApplied, service.BalanceSettlementPending)
		if err != nil {
			return nil, err
		}
		marked, err := markResult.RowsAffected()
		if err != nil {
			return nil, err
		}
		if marked != int64(len(validIDs)) {
			return nil, fmt.Errorf("balance settlement marked %d of %d valid events", marked, len(validIDs))
		}
	}
	if len(invalidIDs) > 0 {
		terminalResult, err := tx.ExecContext(ctx, `
			UPDATE billing_balance_settlements
			SET status = $2,
				attempts = attempts + 1,
				last_error = 'user or team is missing or deleted',
				updated_at = NOW()
			WHERE id = ANY($1::bigint[]) AND status = $3
		`, pq.Array(invalidIDs), service.BalanceSettlementTerminal, service.BalanceSettlementPending)
		if err != nil {
			return nil, err
		}
		marked, err := terminalResult.RowsAffected()
		if err != nil {
			return nil, err
		}
		if marked != int64(len(invalidIDs)) {
			return nil, fmt.Errorf("balance settlement marked %d of %d terminal events", marked, len(invalidIDs))
		}
	}

	userIDs := sortedBalanceSettlementUserIDs(totals)
	results := make([]service.UsageBalanceSettlementResult, 0, len(newBalances)+len(newTeamBalances))
	for _, userID := range userIDs {
		settled, ok := newBalances[userID]
		if !ok {
			continue
		}
		amount, _ := totals[userID].Float64()
		result := service.UsageBalanceSettlementResult{
			UserID:               userID,
			EventCount:           counts[userID],
			Amount:               amount,
			NewBalance:           settled.balance,
			NotifyEnabled:        settled.notifyEnabled,
			NotifyThresholdType:  settled.notifyThresholdType,
			TotalRecharged:       settled.totalRecharged,
			BarkNotifyEnabled:    settled.barkNotifyEnabled,
			WebhookNotifyEnabled: settled.webhookNotifyEnabled,
		}
		if settled.notifyThreshold.Valid {
			threshold := settled.notifyThreshold.Float64
			result.NotifyThreshold = &threshold
		}
		results = append(results, result)
	}
	for _, teamID := range sortedBalanceSettlementUserIDs(teamTotals) {
		newBal, ok := newTeamBalances[teamID]
		if !ok {
			continue
		}
		tid := teamID
		amount, _ := teamTotals[teamID].Float64()
		results = append(results, service.UsageBalanceSettlementResult{
			TeamID:     &tid,
			EventCount: teamCounts[teamID],
			Amount:     amount,
			NewBalance: newBal,
		})
	}
	return results, nil
}

// settledUserBalance is what one settlement UPDATE ... RETURNING reports for a
// user: the balance after the update plus the low-balance alert preferences of the
// same row, so the observer needs no additional query.
type settledUserBalance struct {
	balance              float64
	notifyEnabled        bool
	notifyThreshold      sql.NullFloat64
	notifyThresholdType  string
	totalRecharged       float64
	barkNotifyEnabled    bool
	webhookNotifyEnabled bool
}

func applyUsageBalanceSettlementTotals(
	ctx context.Context,
	tx *sql.Tx,
	totals map[int64]decimal.Decimal,
) (map[int64]settledUserBalance, error) {
	balances := make(map[int64]settledUserBalance, len(totals))
	if len(totals) == 0 {
		return balances, nil
	}
	userIDs := sortedBalanceSettlementUserIDs(totals)
	amounts := make([]string, len(userIDs))
	for index, userID := range userIDs {
		amounts[index] = totals[userID].StringFixed(service.UsageBillingMonetaryScale)
	}

	rows, err := tx.QueryContext(ctx, `
		WITH deltas(user_id, amount_usd) AS (
			SELECT * FROM unnest($1::bigint[], $2::numeric[])
		)
		UPDATE users AS u
		SET balance = u.balance - d.amount_usd,
			updated_at = NOW()
		FROM deltas AS d
		WHERE u.id = d.user_id AND u.deleted_at IS NULL
		RETURNING u.id, u.balance,
			(u.balance_notify_enabled AND u.status = 'active' AND NOT u.balance_disabled),
			u.balance_notify_threshold,
			u.balance_notify_threshold_type, u.total_recharged,
			(u.bark_notify_enabled AND u.bark_device_key_encrypted <> ''),
			EXISTS (
				SELECT 1 FROM user_notification_channels unc
				WHERE unc.user_id = u.id
					AND unc.enabled = TRUE
					AND unc.webhook_url_encrypted <> ''
			)
	`, pq.Array(userIDs), pq.Array(amounts))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var userID int64
		var settled settledUserBalance
		if err := rows.Scan(
			&userID,
			&settled.balance,
			&settled.notifyEnabled,
			&settled.notifyThreshold,
			&settled.notifyThresholdType,
			&settled.totalRecharged,
			&settled.barkNotifyEnabled,
			&settled.webhookNotifyEnabled,
		); err != nil {
			return nil, err
		}
		balances[userID] = settled
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return balances, nil
}

func applyTeamUsageBalanceSettlementTotals(
	ctx context.Context,
	tx *sql.Tx,
	totals map[int64]decimal.Decimal,
) (map[int64]float64, error) {
	balances := make(map[int64]float64, len(totals))
	if len(totals) == 0 {
		return balances, nil
	}
	teamIDs := sortedBalanceSettlementUserIDs(totals)
	amounts := make([]string, len(teamIDs))
	for index, teamID := range teamIDs {
		amounts[index] = totals[teamID].StringFixed(service.UsageBillingMonetaryScale)
	}

	rows, err := tx.QueryContext(ctx, `
		WITH deltas(team_id, amount_usd) AS (
			SELECT * FROM unnest($1::bigint[], $2::numeric[])
		)
		UPDATE teams AS t
		SET balance = t.balance - d.amount_usd,
			updated_at = NOW()
		FROM deltas AS d
		WHERE t.id = d.team_id AND t.deleted_at IS NULL
		RETURNING t.id, t.balance
	`, pq.Array(teamIDs), pq.Array(amounts))
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		var teamID int64
		var bal float64
		if err := rows.Scan(&teamID, &bal); err != nil {
			return nil, err
		}
		balances[teamID] = bal
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return balances, nil
}

func sortedBalanceSettlementUserIDs(totals map[int64]decimal.Decimal) []int64 {
	userIDs := make([]int64, 0, len(totals))
	for userID := range totals {
		userIDs = append(userIDs, userID)
	}
	sort.Slice(userIDs, func(i, j int) bool { return userIDs[i] < userIDs[j] })
	return userIDs
}

func (r *usageBalanceSettlementRepository) recordBalanceSettlementFailure(
	ctx context.Context,
	ids []int64,
	cause error,
) error {
	if len(ids) == 0 {
		return nil
	}
	message := ""
	if cause != nil {
		message = cause.Error()
	}
	if len(message) > 2000 {
		message = message[:2000]
	}
	var stalled int64
	err := r.db.QueryRowContext(ctx, `
		WITH updated AS (
			UPDATE billing_balance_settlements
			SET attempts = attempts + 1,
				available_at = CASE
					WHEN attempts + 1 >= $3 THEN NOW() + INTERVAL '300 seconds'
					ELSE NOW() + (
						LEAST(30::double precision, POWER(2::double precision, LEAST(attempts, 7)) * 0.25)
						* INTERVAL '1 second'
					)
				END,
				last_error = $2,
				updated_at = NOW()
			WHERE id = ANY($1::bigint[]) AND status = 3
			RETURNING attempts
		)
		SELECT COUNT(*) FILTER (WHERE attempts >= $3) FROM updated
	`, pq.Array(ids), message, balanceSettlementStalledAttemptsThreshold).Scan(&stalled)
	if err != nil {
		return err
	}
	if stalled > 0 {
		logger.L().Error("billing.balance_settlement_retry_stalled",
			zap.Int64("stalled_rows", stalled),
			zap.Int("batch_size", len(ids)),
			zap.Int("stalled_threshold", balanceSettlementStalledAttemptsThreshold),
			zap.String("last_error", message),
		)
	}
	return nil
}

func (r *usageBalanceSettlementRepository) DeleteAppliedBalanceSettlements(
	ctx context.Context,
	before time.Time,
	limit int,
) (int64, error) {
	if r == nil || r.db == nil {
		return 0, errors.New("balance settlement database is unavailable")
	}
	if limit <= 0 {
		limit = 5000
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, err
	}
	defer func() {
		_ = tx.Rollback()
	}()

	var leader bool
	if err := tx.QueryRowContext(ctx, `SELECT pg_try_advisory_xact_lock($1)`, usageBalanceSettlementCleanupAdvisoryLock).Scan(&leader); err != nil {
		return 0, err
	}
	if !leader {
		if err := tx.Commit(); err != nil {
			return 0, err
		}
		return 0, nil
	}
	if _, err := tx.ExecContext(ctx, `SET LOCAL lock_timeout = '2s'`); err != nil {
		return 0, err
	}
	if _, err := tx.ExecContext(ctx, `SET LOCAL statement_timeout = '8s'`); err != nil {
		return 0, err
	}

	result, err := tx.ExecContext(ctx, `
		DELETE FROM billing_balance_settlements
		WHERE ctid = ANY(ARRAY(
			SELECT ctid
			FROM billing_balance_settlements
			WHERE status IN (4, 5) AND applied_at < $1
			ORDER BY applied_at, id
			LIMIT $2
		))
		AND status IN (4, 5)
	`, before, limit)
	if err != nil {
		return 0, err
	}
	deleted, err := result.RowsAffected()
	if err != nil {
		return 0, err
	}
	if err := tx.Commit(); err != nil {
		return 0, err
	}
	return deleted, nil
}
