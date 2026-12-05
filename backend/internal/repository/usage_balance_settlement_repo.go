package repository

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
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

	// balanceSettlementOldestProbeRows 是读「最老一笔」时从队首看的行数。
	balanceSettlementOldestProbeRows = 256
	// balanceSettlementMaxAttempts 限制持续失败结算行的最大重试次数。
	// 退避上限 30s，20 次重试约覆盖 6.5 分钟短暂故障窗口；超限后转入
	// BalanceSettlementTerminal (status = 6) 死信态并保留 last_error，
	// 避免单条毒行永久钉住 OldestAge 迫使全集群退回同步扣费。
	balanceSettlementMaxAttempts = 20
)

// 部分索引 SQL 硬编码了 status 字面量（3=Pending, 4=Applied, 5=Refunded, 6=Terminal），
// 编译期钉住枚举值避免漂移，同时确保 PostgreSQL generic plan 始终命中对应部分索引。
const (
	_ uint = uint(service.BalanceSettlementPending - 3)
	_ uint = uint(3 - service.BalanceSettlementPending)
	_ uint = uint(service.BalanceSettlementApplied - 4)
	_ uint = uint(4 - service.BalanceSettlementApplied)
	_ uint = uint(service.BalanceSettlementRefunded - 5)
	_ uint = uint(5 - service.BalanceSettlementRefunded)
	_ uint = uint(service.BalanceSettlementTerminal - 6)
	_ uint = uint(6 - service.BalanceSettlementTerminal)
)

// balanceSettlementBacklogSQL 读取队列积压，成本与队列深度无关：
//
//   - 深度：在部分索引 idx_billing_balance_settlements_pending (available_at, id)
//     WHERE status = 3 上最多数 $1 行，到达上限即停（调用方把它当「至少这么多」）；
//     status = 6 死信行天然被排除在外。
//   - 最老一笔：按索引序 (available_at, id) 只取就绪队首（available_at <= NOW()）
//     前 $2 行，优先取尚未失败过（attempts = 0）的正常待结算行最小 created_at；
//     仅当就绪队首全部处于重试态时，再回退到未达死信上限（attempts < $3）的行。
//     这样单个毒行在退避期或偶发唤醒窗口内不会卡死全集群的 OldestAge 保护，
//     而整条结算链路停摆或全批持续失败时仍会及时触发同步退回。
//
// 这里使用字面量 status = 3（对应 service.BalanceSettlementPending）而非参数占位符，
// 确保即使在 plan_cache_mode = force_generic_plan 或未来使用 prepared statement 时，
// 规划器也始终能匹配部分索引 idx_billing_balance_settlements_pending。
// 没有任何一处是无界扫描，也没有 FOR UPDATE，不会和结算 worker 争锁。
const balanceSettlementBacklogSQL = `
	SELECT
		(
			SELECT COUNT(*) FROM (
				SELECT 1 FROM billing_balance_settlements WHERE status = 3 LIMIT $1
			) AS counted
		),
		COALESCE((
			SELECT GREATEST(
				0,
				EXTRACT(EPOCH FROM (
					NOW() - COALESCE(
						MIN(head.created_at) FILTER (WHERE head.attempts = 0),
						MIN(head.created_at) FILTER (WHERE head.attempts < $3)
					)
				)) * 1000
			)::bigint
			FROM (
				SELECT created_at, attempts
				FROM billing_balance_settlements
				WHERE status = 3 AND available_at <= NOW()
				ORDER BY available_at, id
				LIMIT $2
			) AS head
		), 0)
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
	var pending, oldestMs int64
	if err := r.db.QueryRowContext(ctx, balanceSettlementBacklogSQL,
		depthCap, balanceSettlementOldestProbeRows, balanceSettlementMaxAttempts,
	).Scan(&pending, &oldestMs); err != nil {
		return service.UsageBalanceSettlementBacklog{}, err
	}
	return service.UsageBalanceSettlementBacklog{
		Pending:       pending,
		PendingCapped: pending >= depthCap,
		OldestAge:     time.Duration(oldestMs) * time.Millisecond,
	}, nil
}

type pendingBalanceSettlement struct {
	id               int64
	userID           int64
	teamID           int64
	amount           decimal.Decimal
	walletPreapplied bool
}

func (r *usageBalanceSettlementRepository) FlushPendingBalanceSettlements(
	ctx context.Context,
	limit int,
) (_ []service.UsageBalanceSettlementResult, err error) {
	if r == nil || r.db == nil {
		return nil, errors.New("balance settlement database is unavailable")
	}
	if limit <= 0 {
		limit = 1000
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	var retryIDs []int64
	defer func() {
		_ = tx.Rollback()
		if err == nil || len(retryIDs) == 0 {
			return
		}
		retryCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		if retryErr := r.recordBalanceSettlementFailure(retryCtx, retryIDs, err); retryErr != nil {
			logger.L().Warn("billing.balance_settlement_record_failure_failed",
				zap.Int("batch_size", len(retryIDs)),
				zap.Error(retryErr),
			)
		}
	}()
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
	if _, err := tx.ExecContext(ctx, `SET LOCAL statement_timeout = '12s'`); err != nil {
		return nil, err
	}

	rows, err := tx.QueryContext(ctx, `
		SELECT id, user_id, team_id, amount_usd::text, wallet_preapplied
		FROM billing_balance_settlements
		WHERE status = 3 AND available_at <= NOW()
		ORDER BY available_at, id
		LIMIT $1
		FOR UPDATE SKIP LOCKED
	`, limit)
	if err != nil {
		return nil, err
	}

	pending := make([]pendingBalanceSettlement, 0, limit)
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
	if len(pending) == 0 {
		if err := tx.Commit(); err != nil {
			return nil, err
		}
		return []service.UsageBalanceSettlementResult{}, nil
	}
	retryIDs = make([]int64, 0, len(pending))
	for _, item := range pending {
		retryIDs = append(retryIDs, item.id)
	}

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

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	retryIDs = nil

	userIDs := sortedBalanceSettlementUserIDs(totals)
	results := make([]service.UsageBalanceSettlementResult, 0, len(newBalances)+len(newTeamBalances))
	for _, userID := range userIDs {
		settled, ok := newBalances[userID]
		if !ok {
			continue
		}
		amount, _ := totals[userID].Float64()
		result := service.UsageBalanceSettlementResult{
			UserID:              userID,
			EventCount:          counts[userID],
			Amount:              amount,
			NewBalance:          settled.balance,
			NotifyEnabled:       settled.notifyEnabled,
			NotifyThresholdType: settled.notifyThresholdType,
			TotalRecharged:      settled.totalRecharged,
			BarkNotifyEnabled:   settled.barkNotifyEnabled,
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
	balance             float64
	notifyEnabled       bool
	notifyThreshold     sql.NullFloat64
	notifyThresholdType string
	totalRecharged      float64
	barkNotifyEnabled   bool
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
		RETURNING u.id, u.balance, u.balance_notify_enabled, u.balance_notify_threshold,
			u.balance_notify_threshold_type, u.total_recharged,
			(u.bark_notify_enabled AND u.bark_device_key_encrypted <> '')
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
	var deadLettered int64
	err := r.db.QueryRowContext(ctx, `
		WITH updated AS (
			UPDATE billing_balance_settlements
			SET status = CASE
					WHEN attempts + 1 >= $3 THEN 6
					ELSE status
				END,
				attempts = attempts + 1,
				available_at = CASE
					WHEN attempts + 1 >= $3 THEN available_at
					ELSE NOW() + (
						LEAST(30::double precision, POWER(2::double precision, LEAST(attempts, 7)) * 0.25)
						* INTERVAL '1 second'
					)
				END,
				last_error = $2,
				updated_at = NOW()
			WHERE id = ANY($1::bigint[]) AND status = 3
			RETURNING status
		)
		SELECT COUNT(*) FILTER (WHERE status = 6) FROM updated
	`, pq.Array(ids), message, balanceSettlementMaxAttempts).Scan(&deadLettered)
	if err != nil {
		return err
	}
	if deadLettered > 0 {
		logger.L().Error("billing.balance_settlement_dead_lettered",
			zap.Int64("dead_lettered_rows", deadLettered),
			zap.Int("batch_size", len(ids)),
			zap.Int("max_attempts", balanceSettlementMaxAttempts),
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
