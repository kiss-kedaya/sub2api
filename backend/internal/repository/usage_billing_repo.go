package repository

import (
	"context"
	"database/sql"
	"errors"
	"math"
	"strings"
	"sync/atomic"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
	"github.com/shopspring/decimal"
)

// usageBillingMergeFallbackLogInterval 限制「要求合并结算但没有消费者」日志的频率。
const usageBillingMergeFallbackLogInterval = time.Minute

type usageBillingRepository struct {
	db               *sql.DB
	subsiteBonusRepo service.SubsiteBonusRepository

	// mergeBalanceSettlement 把普通余额扣费改走持久化队列 billing_balance_settlements，
	// 由 UsageBalanceSettlementWorker 按用户合并成一次 users.balance 更新。
	// 关闭时保持逐请求同步 UPDATE（历史行为）。
	mergeBalanceSettlement bool

	lastMergeFallbackLog atomic.Int64
}

// SetSubsiteBonusRepository overrides the bonus wallet repository used inside atomic usage billing transactions.
func (r *usageBillingRepository) SetSubsiteBonusRepository(repo service.SubsiteBonusRepository) {
	if r != nil {
		r.subsiteBonusRepo = repo
	}
}

// NewUsageBillingRepository builds the billing repository with the legacy
// per-request settlement mode. Production wiring goes through
// ProvideUsageBillingRepository so the merge-settlement switch is applied;
// tests that do not care about that switch can keep using this constructor.
func NewUsageBillingRepository(_ *dbent.Client, sqlDB *sql.DB) service.UsageBillingRepository {
	return newUsageBillingRepository(sqlDB, nil)
}

// ProvideUsageBillingRepository is the wire provider that applies
// billing.balance_merge_settlement_enabled.
func ProvideUsageBillingRepository(_ *dbent.Client, sqlDB *sql.DB, cfg *config.Config) service.UsageBillingRepository {
	return newUsageBillingRepository(sqlDB, cfg)
}

func newUsageBillingRepository(sqlDB *sql.DB, cfg *config.Config) service.UsageBillingRepository {
	mergeBalanceSettlement := false
	if cfg != nil {
		mergeBalanceSettlement = cfg.Billing.BalanceMergeSettlementEnabled
	}
	var bonusRepo service.SubsiteBonusRepository
	if sqlDB != nil {
		bonusRepo = NewSubsiteBonusRepository(sqlDB)
	}
	return &usageBillingRepository{
		db:                     sqlDB,
		subsiteBonusRepo:       bonusRepo,
		mergeBalanceSettlement: mergeBalanceSettlement,
	}
}

func (r *usageBillingRepository) Apply(ctx context.Context, cmd *service.UsageBillingCommand) (_ *service.UsageBillingApplyResult, err error) {
	if cmd == nil {
		return &service.UsageBillingApplyResult{}, nil
	}
	if r == nil || r.db == nil {
		return nil, errors.New("usage billing repository db is nil")
	}

	cmd.Normalize()
	if cmd.RequestID == "" {
		return nil, service.ErrUsageBillingRequestIDRequired
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
		}
	}()

	applied, err := r.claimUsageBillingKey(ctx, tx, cmd)
	if err != nil {
		return nil, err
	}
	if !applied {
		result := &service.UsageBillingApplyResult{Applied: false}
		if cmd.BalancePreauthorized {
			pending, pendingErr := r.isBalanceFinalizationPendingTx(ctx, tx, cmd.RequestID, cmd.APIKeyID)
			if pendingErr != nil {
				return nil, pendingErr
			}
			result.BalanceFinalizationPending = pending
		} else if cmd.TeamID != nil && *cmd.TeamID > 0 && cmd.BalanceCost > 0 &&
			(!cmd.SubsiteSelfOperated || cmd.SubsiteFundingMode != service.SubsiteFundingModeBonusOnly) {
			// If the team was dissolved while the original request was in flight,
			// Attempt 1 fell back to charging the team owner's personal balance.
			// Surface the owner ID on duplicate retries so ambiguous-commit
			// recovery refreshes the actual payer instead of only the team/member.
			var ownerUserID int64
			ownerErr := tx.QueryRowContext(ctx, `
				SELECT owner_user_id
				FROM teams
				WHERE id = $1 AND deleted_at IS NOT NULL
			`, *cmd.TeamID).Scan(&ownerUserID)
			if ownerErr == nil && ownerUserID > 0 {
				result.FallbackChargedUserID = ownerUserID
			} else if ownerErr != nil && !errors.Is(ownerErr, sql.ErrNoRows) {
				return nil, ownerErr
			}
		}
		return result, nil
	}

	result := &service.UsageBillingApplyResult{Applied: true}
	if err := r.applyUsageBillingEffects(ctx, tx, cmd, result); err != nil {
		return nil, err
	}

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	tx = nil
	return result, nil
}

func (r *usageBillingRepository) claimUsageBillingKey(ctx context.Context, tx *sql.Tx, cmd *service.UsageBillingCommand) (bool, error) {
	return r.claimUsageBillingRequest(ctx, tx, cmd.RequestID, cmd.APIKeyID, cmd.RequestFingerprint)
}

func (r *usageBillingRepository) claimUsageBillingRequest(ctx context.Context, tx *sql.Tx, requestID string, apiKeyID int64, requestFingerprint string) (bool, error) {
	// 单条 CTE 合并归档查重、热表查重与热表认领：
	// 1. 先查 usage_billing_dedup_archive（含 local: 请求，严禁跳过）；
	// 2. 在同一语句快照下同步查 usage_billing_dedup，彻底关闭「旧记录正被 CleanupUsageBillingDedup
	//    原子迁入归档并删除热表行」期间的 READ COMMITTED 竞态窗口：
	//    - 若归档事务先提交，archived 必命中；
	//    - 若归档事务未提交，其热表 DELETE 尚未对本快照可见，existing 必命中并阻止重新 INSERT；
	// 3. 仅当两表均未命中时才执行 INSERT INTO usage_billing_dedup ... ON CONFLICT DO NOTHING，
	//    正常新请求、归档重放与常规热表重放均仅 1 次 SQL 往返且重放不造 dead tuple。
	var insertedID sql.NullInt64
	var archivedFingerprint sql.NullString
	var existingFingerprint sql.NullString
	err := tx.QueryRowContext(ctx, `
		WITH archived AS (
			SELECT request_fingerprint
			FROM usage_billing_dedup_archive
			WHERE request_id = $1 AND api_key_id = $2
		),
		existing AS (
			SELECT request_fingerprint
			FROM usage_billing_dedup
			WHERE request_id = $1 AND api_key_id = $2
		),
		inserted AS (
			INSERT INTO usage_billing_dedup (request_id, api_key_id, request_fingerprint)
			SELECT $1, $2, $3
			WHERE NOT EXISTS (SELECT 1 FROM archived)
			  AND NOT EXISTS (SELECT 1 FROM existing)
			ON CONFLICT (request_id, api_key_id) DO NOTHING
			RETURNING id
		)
		SELECT
			(SELECT id FROM inserted) AS inserted_id,
			(SELECT request_fingerprint FROM archived) AS archived_fingerprint,
			(SELECT request_fingerprint FROM existing) AS existing_fingerprint
	`, requestID, apiKeyID, requestFingerprint).Scan(&insertedID, &archivedFingerprint, &existingFingerprint)
	if err != nil {
		return false, err
	}
	if insertedID.Valid {
		return true, nil
	}
	if archivedFingerprint.Valid {
		if strings.TrimSpace(archivedFingerprint.String) != strings.TrimSpace(requestFingerprint) {
			return false, service.ErrUsageBillingRequestConflict
		}
		return false, nil
	}
	if existingFingerprint.Valid {
		if strings.TrimSpace(existingFingerprint.String) != strings.TrimSpace(requestFingerprint) {
			return false, service.ErrUsageBillingRequestConflict
		}
		return false, nil
	}

	// 并发新请求唯一冲突（两笔全新事务在彼此提交前同时进入 CTE）：
	// 另发一条 SELECT 在新 READ COMMITTED 快照下读取已提交指纹。
	var concurrentFingerprint string
	err = tx.QueryRowContext(ctx, `
		SELECT request_fingerprint
		FROM usage_billing_dedup
		WHERE request_id = $1 AND api_key_id = $2
	`, requestID, apiKeyID).Scan(&concurrentFingerprint)
	if errors.Is(err, sql.ErrNoRows) {
		// 极罕见竞态：在 CTE 冲突与此回查之间，该行刚好被归档清理任务移入归档表。
		err = tx.QueryRowContext(ctx, `
			SELECT request_fingerprint
			FROM usage_billing_dedup_archive
			WHERE request_id = $1 AND api_key_id = $2
		`, requestID, apiKeyID).Scan(&concurrentFingerprint)
	}
	if err != nil {
		return false, err
	}
	if strings.TrimSpace(concurrentFingerprint) != strings.TrimSpace(requestFingerprint) {
		return false, service.ErrUsageBillingRequestConflict
	}
	return false, nil
}

func (r *usageBillingRepository) ReserveBatchImageBalance(ctx context.Context, cmd *service.BatchImageBalanceHoldCommand) (*service.BatchImageBalanceHoldResult, error) {
	return r.applyBatchImageBalanceHold(ctx, cmd, reserveUsageBillingBatchImageBalance)
}

func (r *usageBillingRepository) CaptureBatchImageBalance(ctx context.Context, cmd *service.BatchImageBalanceHoldCommand) (*service.BatchImageBalanceHoldResult, error) {
	return r.applyBatchImageBalanceHold(ctx, cmd, captureUsageBillingBatchImageBalance)
}

func (r *usageBillingRepository) ReleaseBatchImageBalance(ctx context.Context, cmd *service.BatchImageBalanceHoldCommand) (*service.BatchImageBalanceHoldResult, error) {
	return r.applyBatchImageBalanceHold(ctx, cmd, releaseUsageBillingBatchImageBalance)
}

func (r *usageBillingRepository) applyBatchImageBalanceHold(
	ctx context.Context,
	cmd *service.BatchImageBalanceHoldCommand,
	apply func(context.Context, *sql.Tx, *service.BatchImageBalanceHoldCommand) (*service.BatchImageBalanceHoldResult, error),
) (_ *service.BatchImageBalanceHoldResult, err error) {
	if cmd == nil {
		return &service.BatchImageBalanceHoldResult{}, nil
	}
	if r == nil || r.db == nil {
		return nil, errors.New("usage billing repository db is nil")
	}
	cmd.Normalize()
	if cmd.RequestID == "" {
		return nil, service.ErrUsageBillingRequestIDRequired
	}

	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, err
	}
	defer func() {
		if tx != nil {
			_ = tx.Rollback()
		}
	}()

	applied, err := r.claimUsageBillingRequest(ctx, tx, cmd.RequestID, cmd.APIKeyID, cmd.RequestFingerprint)
	if err != nil {
		return nil, err
	}
	if !applied {
		return &service.BatchImageBalanceHoldResult{Applied: false}, nil
	}

	result, err := apply(ctx, tx, cmd)
	if err != nil {
		return nil, err
	}
	if result == nil {
		result = &service.BatchImageBalanceHoldResult{}
	}
	result.Applied = true

	if err := tx.Commit(); err != nil {
		return nil, err
	}
	tx = nil
	return result, nil
}

func (r *usageBillingRepository) applyUsageBillingEffects(ctx context.Context, tx *sql.Tx, cmd *service.UsageBillingCommand, result *service.UsageBillingApplyResult) error {
	if cmd.SubsiteSelfOperated && cmd.SubsiteFundingMode == service.SubsiteFundingModeBonusOnly {
		if cmd.SubsiteBonusCost > 0 && cmd.SubsiteID != nil && *cmd.SubsiteID > 0 {
			if r.subsiteBonusRepo == nil {
				return errors.New("subsite bonus repository is unavailable")
			}
			debitRes, err := r.subsiteBonusRepo.DebitForConsumptionAtomic(withBonusSQLTx(ctx, tx), service.SubsiteBonusDebitInput{
				SubsiteID:         *cmd.SubsiteID,
				UserID:            cmd.UserID,
				Amount:            decimal.NewFromFloat(cmd.SubsiteBonusCost).Truncate(8),
				RequestID:         cmd.RequestID,
				Action:            service.SubsiteBonusActionConsume,
				Remark:            "gateway usage",
				AllowPartialClamp: true,
			})
			if err != nil {
				return err
			}
			if debitRes != nil {
				deducted, _ := debitRes.Deducted.Float64()
				after, _ := debitRes.BalanceAfter.Float64()
				result.SubsiteBonusDeducted = deducted
				result.SubsiteBonusAfter = &after
			}
		}
	} else if cmd.SubscriptionCost > 0 && cmd.SubscriptionID != nil {
		if err := incrementUsageBillingSubscription(ctx, tx, *cmd.SubscriptionID, cmd.SubscriptionCost); err != nil {
			return err
		}
	}

	if !cmd.SubsiteSelfOperated || cmd.SubsiteFundingMode != service.SubsiteFundingModeBonusOnly {
		if cmd.BalancePreauthorized {
			if err := beginUsageBillingBalanceFinalization(ctx, tx, cmd); err != nil {
				return err
			}
			result.BalanceFinalizationPending = true
			if cmd.TeamID != nil && *cmd.TeamID > 0 && cmd.BalanceCost > 0 {
				teamRes, err := deductTeamUsageBillingBalance(ctx, tx, *cmd.TeamID, cmd.UserID, cmd.BalanceCost, false)
				if err != nil {
					return err
				}
				result.TeamBudgetExhausted = teamRes.BudgetExhausted
				result.TeamMemberQuotaExhausted = teamRes.MemberQuotaExhausted
			}
		} else if cmd.BalanceCost > 0 {
			if cmd.TeamID != nil && *cmd.TeamID > 0 {
				teamRes, err := deductTeamUsageBillingBalance(ctx, tx, *cmd.TeamID, cmd.UserID, cmd.BalanceCost, true)
				if err != nil {
					return err
				}
				newBalance := teamRes.NewBalance
				collected := teamRes.CollectedAmount
				result.NewBalance = &newBalance
				result.BalanceOverdrafted = !teamRes.Sufficient
				result.CollectedAmount = &collected
				result.FallbackChargedUserID = teamRes.FallbackOwnerUserID
				result.TeamBudgetExhausted = teamRes.BudgetExhausted
				result.TeamMemberQuotaExhausted = teamRes.MemberQuotaExhausted
			} else if !cmd.SyncBalanceForSubsiteSpread && r.balanceMergeSettlementActive() {
				// 合并结算：只把扣费作为不可变事件持久化到队列（与 dedup 认领同一事务，
				// 因此和直接扣费一样精确一次）。真正的 users.balance 更新由
				// UsageBalanceSettlementWorker 按用户合并执行，同一用户的并发扣费不再
				// 争抢同一行锁。金额、最终余额和失败语义与直接扣费一致。
				if err := enqueueUsageBillingBalance(ctx, tx, cmd); err != nil {
					return err
				}
				result.BalanceSettlementDeferred = true
			} else {
				newBalance, sufficient, err := deductUsageBillingBalance(ctx, tx, cmd.UserID, cmd.BalanceCost)
				if err != nil {
					return err
				}
				collected := computeUsageBillingCollectedAmount(cmd.BalanceCost, newBalance, sufficient)
				result.NewBalance = &newBalance
				result.BalanceOverdrafted = !sufficient
				result.CollectedAmount = &collected
			}
		}
	}

	// API Key 在请求进行中被删除时，其自身的额度/限速计数已无意义，跳过即可；
	// 但用户余额、订阅与账号额度必须照常结算，不能因此回滚整个计费事务。
	// 同笔计费若同时更新额度与窗口限速，合并为单条 UPDATE api_keys，减半行锁与往返。
	switch {
	case cmd.APIKeyQuotaCost > 0 && cmd.APIKeyRateLimitCost > 0:
		exhausted, err := incrementUsageBillingAPIKeyQuotaAndRateLimit(ctx, tx, cmd.APIKeyID, cmd.APIKeyQuotaCost, cmd.APIKeyRateLimitCost)
		if err != nil && !errors.Is(err, service.ErrAPIKeyNotFound) {
			return err
		}
		result.APIKeyQuotaExhausted = exhausted
	case cmd.APIKeyQuotaCost > 0:
		exhausted, err := incrementUsageBillingAPIKeyQuota(ctx, tx, cmd.APIKeyID, cmd.APIKeyQuotaCost)
		if err != nil && !errors.Is(err, service.ErrAPIKeyNotFound) {
			return err
		}
		result.APIKeyQuotaExhausted = exhausted
	case cmd.APIKeyRateLimitCost > 0:
		if err := incrementUsageBillingAPIKeyRateLimit(ctx, tx, cmd.APIKeyID, cmd.APIKeyRateLimitCost); err != nil && !errors.Is(err, service.ErrAPIKeyNotFound) {
			return err
		}
	}

	// 账号配额计数只对支持配额的账号类型生效；账号已删除等错误仍按原语义回滚计费事务。
	if cmd.AccountQuotaCost > 0 && service.AccountTypeSupportsQuota(cmd.AccountType) {
		quotaState, err := incrementUsageBillingAccountQuota(ctx, tx, cmd.AccountID, cmd.AccountQuotaCost)
		if err != nil {
			return err
		}
		result.QuotaState = quotaState
	}

	// Persist team_usage_daily inside the same dedup-guarded transaction so daily
	// rollups are crash-recoverable and exact-once (retries observing Applied=false
	// never drop or double-count daily usage).
	if cmd.TeamID != nil && *cmd.TeamID > 0 && cmd.UserID > 0 && strings.TrimSpace(cmd.TeamUsageBucketDate) != "" {
		if err := upsertTeamUsageDailyTx(ctx, tx, cmd); err != nil {
			return err
		}
		result.TeamUsageDailyRecorded = true
	}

	return nil
}

// beginUsageBillingBalanceFinalization durably fixes the actual charge before
// the Redis reservation is settled. The row may enter settlement_pending only
// after FinalizeLiveBalance succeeds; otherwise a crash could make both the
// reserved amount and the later database deduction visible at the same time.
func beginUsageBillingBalanceFinalization(ctx context.Context, tx *sql.Tx, cmd *service.UsageBillingCommand) error {
	if cmd != nil && cmd.TeamID != nil && *cmd.TeamID > 0 {
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock_shared($1::bigint)`, teamBalanceWithdrawLockKey(*cmd.TeamID)); err != nil {
			return err
		}
	}
	result, err := tx.ExecContext(ctx, `
		UPDATE billing_balance_settlements
		SET status = $5,
			amount_usd = CASE WHEN status = $5 THEN amount_usd ELSE $3 END,
			request_fingerprint = CASE WHEN status = $5 THEN request_fingerprint ELSE $4 END,
			updated_at = CASE WHEN status = $5 THEN updated_at ELSE NOW() END
		WHERE request_id = $1
			AND api_key_id = $2
			AND (
				status = $6
				OR (status = $5 AND amount_usd = $3 AND request_fingerprint = $4)
			)
	`, cmd.RequestID, cmd.APIKeyID, cmd.BalanceCost, cmd.RequestFingerprint,
		service.BalanceSettlementFinalizationPending,
		service.BalanceSettlementAuthorized,
	)
	if err != nil {
		return err
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if affected != 1 {
		return service.ErrUsageBillingRequestConflict
	}
	return nil
}

func (r *usageBillingRepository) isBalanceFinalizationPendingTx(
	ctx context.Context,
	tx *sql.Tx,
	requestID string,
	apiKeyID int64,
) (bool, error) {
	var status int16
	err := tx.QueryRowContext(ctx, `
		SELECT status
		FROM billing_balance_settlements
		WHERE request_id = $1 AND api_key_id = $2
	`, requestID, apiKeyID).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return status == service.BalanceSettlementFinalizationPending, nil
}

// balanceMergeSettlementActive 判断本次扣费是否走合并结算队列。
//
// 只有当配置开启且本进程确实有结算消费者在运行时才入队：如果配置开启但后台任务
// 被关闭（如测试模式 / SUB2API_DISABLE_BACKGROUND_JOBS），队列里的扣费将永远没人
// 结算。这种情况下退回同步扣费，宁可少一次合并，也不能把已提交的扣费留在队列里。
//
// 队列积压超过阈值（待结算行数或最老一笔的等待时间，见
// billing.balance_merge_settlement_max_backlog / _max_age_seconds）时同样退回同步扣费，
// 带迟滞地恢复。这里只读一个由结算 worker 周期刷新的进程内原子变量，请求路径不查库。
// 退回后走的就是开关关闭时的那条扣费代码（同一事务语义）；队列里已有的行继续由 worker
// 结算，同一请求的重试仍由 usage_billing_dedup 保证只扣一次。
func (r *usageBillingRepository) balanceMergeSettlementActive() bool {
	if r == nil || !r.mergeBalanceSettlement {
		return false
	}
	if !service.UsageBalanceSettlementConsumerRunning() {
		now := time.Now().UnixNano()
		prev := r.lastMergeFallbackLog.Load()
		if now-prev >= int64(usageBillingMergeFallbackLogInterval) &&
			r.lastMergeFallbackLog.CompareAndSwap(prev, now) {
			logger.LegacyPrintf("repository.usage_billing",
				"ALERT: billing.balance_merge_settlement_enabled=true but no balance settlement consumer is running; falling back to synchronous balance deduction")
		}
		return false
	}
	if service.UsageBalanceSettlementBacklogFallbackActive() {
		service.RecordUsageBalanceSettlementFallbackCharge()
		return false
	}
	return true
}

// enqueueUsageBillingBalance 把一笔余额扣费写入持久化结算队列。
//
// 行与 usage_billing_dedup 的认领在同一个事务里提交：事务成功即代表这笔扣费已经被
// 持久化（进程崩溃也不会丢），事务失败则两者一起回滚。队列按 (request_id, api_key_id)
// 唯一，配合 dedup 保证一笔请求只扣一次。
func enqueueUsageBillingBalance(ctx context.Context, tx *sql.Tx, cmd *service.UsageBillingCommand) error {
	var teamID sql.NullInt64
	if cmd.TeamID != nil && *cmd.TeamID > 0 {
		teamID = sql.NullInt64{Int64: *cmd.TeamID, Valid: true}
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock_shared($1::bigint)`, teamBalanceWithdrawLockKey(*cmd.TeamID)); err != nil {
			return err
		}
		exists, existsErr := teamExistsForBilling(ctx, tx, *cmd.TeamID)
		if existsErr != nil {
			return existsErr
		}
		if !exists {
			return service.ErrTeamNotFound
		}
	}
	var status int16
	err := tx.QueryRowContext(ctx, `
		INSERT INTO billing_balance_settlements (
			request_id,
			api_key_id,
			request_fingerprint,
			user_id,
			team_id,
			amount_usd,
			status
		)
		VALUES ($1, $2, $3, $4, $5, $6, $7)
		ON CONFLICT (request_id, api_key_id) DO NOTHING
		RETURNING status
	`, cmd.RequestID, cmd.APIKeyID, cmd.RequestFingerprint, cmd.UserID, teamID, cmd.BalanceCost,
		service.BalanceSettlementPending,
	).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return service.ErrUsageBillingRequestConflict
	}
	if err != nil {
		// users(id) 外键拒绝等价于旧路径的 ErrUserNotFound：用户已被删除时，
		// 直接扣费返回 ErrUserNotFound，合并路径必须返回同样的语义。
		var pqErr *pq.Error
		if errors.As(err, &pqErr) && pqErr.Code == "23503" {
			return service.ErrUserNotFound
		}
		return err
	}
	if status != service.BalanceSettlementPending {
		return service.ErrUsageBillingRequestConflict
	}
	return nil
}

func incrementUsageBillingSubscription(ctx context.Context, tx *sql.Tx, subscriptionID int64, costUSD float64) error {
	const updateSQL = `
		UPDATE user_subscriptions us
		SET
			daily_usage_usd = us.daily_usage_usd + $1,
			weekly_usage_usd = us.weekly_usage_usd + $1,
			monthly_usage_usd = us.monthly_usage_usd + $1,
			updated_at = NOW()
		FROM groups g
		WHERE us.id = $2
			AND us.deleted_at IS NULL
			AND us.group_id = g.id
			AND g.deleted_at IS NULL
	`
	res, err := tx.ExecContext(ctx, updateSQL, costUSD, subscriptionID)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected > 0 {
		return nil
	}
	return service.ErrSubscriptionNotFound
}

// computeUsageBillingCollectedAmount returns max(0, min(amount, max(0, balanceBefore)))
// where balanceBefore = newBalance + amount.
func computeUsageBillingCollectedAmount(amount, newBalance float64, sufficient bool) float64 {
	if amount <= 0 || math.IsNaN(amount) || math.IsInf(amount, 0) {
		return 0
	}
	amtDec := decimal.NewFromFloat(amount).Round(service.UsageBillingMonetaryScale)
	if sufficient {
		v, _ := amtDec.Float64()
		return v
	}
	if math.IsNaN(newBalance) || math.IsInf(newBalance, 0) {
		return 0
	}
	balBefore := decimal.NewFromFloat(newBalance).Add(amtDec)
	if !balBefore.IsPositive() {
		return 0
	}
	if balBefore.GreaterThan(amtDec) {
		balBefore = amtDec
	}
	v, _ := balBefore.Round(service.UsageBillingMonetaryScale).Float64()
	return v
}

func deductUsageBillingBalance(ctx context.Context, tx *sql.Tx, userID int64, amount float64) (float64, bool, error) {
	var newBalance float64
	err := tx.QueryRowContext(ctx, `
		UPDATE users
		SET balance = balance - $1,
			updated_at = NOW()
		WHERE id = $2 AND deleted_at IS NULL AND balance >= $1
		RETURNING balance
	`, amount, userID).Scan(&newBalance)
	if err == nil {
		return newBalance, true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return 0, false, err
	}

	err = tx.QueryRowContext(ctx, `
		UPDATE users
		SET balance = balance - $1,
			updated_at = NOW()
		WHERE id = $2 AND deleted_at IS NULL
		RETURNING balance
	`, amount, userID).Scan(&newBalance)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, service.ErrUserNotFound
	}
	if err != nil {
		return 0, false, err
	}
	return newBalance, false, nil
}

func reserveUsageBillingBatchImageBalance(ctx context.Context, tx *sql.Tx, cmd *service.BatchImageBalanceHoldCommand) (*service.BatchImageBalanceHoldResult, error) {
	return reserveUsageBillingBatchImageBalanceWithOptions(ctx, tx, cmd, false)
}

// reserveUsageBillingBatchImageBalanceForSettlementTopUp reserves additional
// funds required to settle an already-started media job whose actual cost
// exceeded its initial hold. Unlike new reservations, it allows settling
// delivered usage even if the user's balance was frozen after job creation so
// the worker does not retry indefinitely with the original hold still frozen.
func reserveUsageBillingBatchImageBalanceForSettlementTopUp(ctx context.Context, tx *sql.Tx, cmd *service.BatchImageBalanceHoldCommand) (*service.BatchImageBalanceHoldResult, error) {
	return reserveUsageBillingBatchImageBalanceWithOptions(ctx, tx, cmd, true)
}

func reserveUsageBillingBatchImageBalanceWithOptions(ctx context.Context, tx *sql.Tx, cmd *service.BatchImageBalanceHoldCommand, allowBalanceDisabled bool) (*service.BatchImageBalanceHoldResult, error) {
	if cmd.TeamID != nil && *cmd.TeamID > 0 {
		return reserveTeamBatchImageBalance(ctx, tx, cmd)
	}
	if cmd.HoldAmount <= 0 {
		return &service.BatchImageBalanceHoldResult{}, nil
	}
	if preauthID := strings.TrimSpace(cmd.PreauthRequestID); preauthID != "" {
		if err := advanceDirectPGHoldToFinalizationPending(ctx, tx, preauthID, cmd.APIKeyID, cmd.HoldAmount); err != nil {
			return nil, err
		}
	}
	query := `
		UPDATE users
		SET balance = balance - $1,
			frozen_balance = COALESCE(frozen_balance, 0) + $1,
			updated_at = NOW()
		WHERE id = $2 AND deleted_at IS NULL AND balance_disabled = FALSE AND balance >= $1
		RETURNING balance, frozen_balance
	`
	if allowBalanceDisabled {
		query = `
		UPDATE users
		SET balance = balance - $1,
			frozen_balance = COALESCE(frozen_balance, 0) + $1,
			updated_at = NOW()
		WHERE id = $2 AND deleted_at IS NULL AND balance >= $1
		RETURNING balance, frozen_balance
	`
	}
	var balance, frozen float64
	err := tx.QueryRowContext(ctx, query, cmd.HoldAmount, cmd.UserID).Scan(&balance, &frozen)
	if err == nil {
		return &service.BatchImageBalanceHoldResult{NewBalance: &balance, FrozenBalance: &frozen}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if allowBalanceDisabled {
		if exists, existsErr := userExistsForBilling(ctx, tx, cmd.UserID); existsErr != nil {
			return nil, existsErr
		} else if !exists {
			return nil, service.ErrUserNotFound
		}
		return nil, service.ErrBatchImageInsufficientBalance
	}
	exists, balanceDisabled, stateErr := userBillingHoldState(ctx, tx, cmd.UserID)
	if stateErr != nil {
		return nil, stateErr
	}
	if !exists {
		return nil, service.ErrUserNotFound
	}
	if balanceDisabled {
		return nil, service.ErrBalanceDisabled
	}
	return nil, service.ErrBatchImageInsufficientBalance
}

func captureUsageBillingBatchImageBalance(ctx context.Context, tx *sql.Tx, cmd *service.BatchImageBalanceHoldCommand) (*service.BatchImageBalanceHoldResult, error) {
	if cmd.TeamID != nil && *cmd.TeamID > 0 {
		return captureTeamBatchImageBalance(ctx, tx, cmd)
	}
	if cmd.HoldAmount <= 0 && cmd.ActualAmount <= 0 {
		return &service.BatchImageBalanceHoldResult{}, nil
	}
	if cmd.ActualAmount-cmd.HoldAmount > 0.00000001 {
		return nil, service.ErrBatchImageSettlementCostExceedsHold
	}
	var balance, frozen float64
	err := tx.QueryRowContext(ctx, `
		UPDATE users
		SET balance = balance
				+ CASE WHEN $1 > $2 THEN $1 - $2 ELSE 0 END
				- CASE WHEN $2 > $1 THEN $2 - $1 ELSE 0 END,
			frozen_balance = COALESCE(frozen_balance, 0) - $1,
			updated_at = NOW()
		WHERE id = $3 AND deleted_at IS NULL AND COALESCE(frozen_balance, 0) >= $1
		RETURNING balance, frozen_balance
	`, cmd.HoldAmount, cmd.ActualAmount, cmd.UserID).Scan(&balance, &frozen)
	if err == nil {
		return &service.BatchImageBalanceHoldResult{NewBalance: &balance, FrozenBalance: &frozen}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if exists, existsErr := userExistsForBilling(ctx, tx, cmd.UserID); existsErr != nil {
		return nil, existsErr
	} else if !exists {
		return nil, service.ErrUserNotFound
	}
	return nil, errors.New("batch image frozen balance is insufficient")
}

func releaseUsageBillingBatchImageBalance(ctx context.Context, tx *sql.Tx, cmd *service.BatchImageBalanceHoldCommand) (*service.BatchImageBalanceHoldResult, error) {
	if cmd.TeamID != nil && *cmd.TeamID > 0 {
		return releaseTeamBatchImageBalance(ctx, tx, cmd)
	}
	if cmd.HoldAmount <= 0 {
		return &service.BatchImageBalanceHoldResult{}, nil
	}
	// 释放前校验该 job 确实预留过 hold（hold request id 已被 claim），
	// 防止从未成功冻结的 job 触发"幻影释放"，从其他用户的冻结资金池中凭空生成余额。
	held, heldErr := batchImageHoldClaimExists(ctx, tx, service.BatchImageHoldRequestID(cmd.BatchID), cmd.APIKeyID)
	if heldErr != nil {
		return nil, heldErr
	}
	if !held {
		logger.LegacyPrintf("repository.usage_billing", "[BatchImage] release skipped, hold was never reserved: batch=%s", cmd.BatchID)
		return &service.BatchImageBalanceHoldResult{}, nil
	}
	var balance, frozen float64
	err := tx.QueryRowContext(ctx, `
		UPDATE users
		SET balance = balance + $1,
			frozen_balance = COALESCE(frozen_balance, 0) - $1,
			updated_at = NOW()
		WHERE id = $2 AND deleted_at IS NULL AND COALESCE(frozen_balance, 0) >= $1
		RETURNING balance, frozen_balance
	`, cmd.HoldAmount, cmd.UserID).Scan(&balance, &frozen)
	if err == nil {
		return &service.BatchImageBalanceHoldResult{NewBalance: &balance, FrozenBalance: &frozen}, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if exists, existsErr := userExistsForBilling(ctx, tx, cmd.UserID); existsErr != nil {
		return nil, existsErr
	} else if !exists {
		return nil, service.ErrUserNotFound
	}
	return nil, errors.New("batch image frozen balance is insufficient")
}

// batchImageHoldClaimExists 检查 hold request id 是否已在 dedup（或归档）表中被 claim，
// 即该 batch 的冻结操作确实成功提交过。
func batchImageHoldClaimExists(ctx context.Context, tx *sql.Tx, holdRequestID string, apiKeyID int64) (bool, error) {
	var exists int
	err := tx.QueryRowContext(ctx, `
		SELECT 1
		FROM usage_billing_dedup
		WHERE request_id = $1 AND api_key_id = $2
	`, holdRequestID, apiKeyID).Scan(&exists)
	if err == nil {
		return true, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	err = tx.QueryRowContext(ctx, `
		SELECT 1
		FROM usage_billing_dedup_archive
		WHERE request_id = $1 AND api_key_id = $2
	`, holdRequestID, apiKeyID).Scan(&exists)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	return false, err
}

func userBillingHoldState(ctx context.Context, tx *sql.Tx, userID int64) (exists bool, balanceDisabled bool, err error) {
	err = tx.QueryRowContext(ctx, `
		SELECT balance_disabled
		FROM users
		WHERE id = $1 AND deleted_at IS NULL
	`, userID).Scan(&balanceDisabled)
	if errors.Is(err, sql.ErrNoRows) {
		return false, false, nil
	}
	if err != nil {
		return false, false, err
	}
	return true, balanceDisabled, nil
}

func userExistsForBilling(ctx context.Context, tx *sql.Tx, userID int64) (bool, error) {
	var exists int
	err := tx.QueryRowContext(ctx, `
		SELECT 1
		FROM users
		WHERE id = $1 AND deleted_at IS NULL
	`, userID).Scan(&exists)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func incrementUsageBillingAPIKeyQuotaAndRateLimit(ctx context.Context, tx *sql.Tx, apiKeyID int64, quotaAmount, rateLimitCost float64) (bool, error) {
	var exhausted bool
	err := tx.QueryRowContext(ctx, `
		UPDATE api_keys
		SET quota_used = quota_used + $1,
			status = CASE
				WHEN quota > 0
					AND status = $4
					AND quota_used < quota
					AND quota_used + $1 >= quota
				THEN $5
				ELSE status
			END,
			usage_5h = CASE WHEN window_5h_start IS NOT NULL AND window_5h_start + INTERVAL '5 hours' <= NOW() THEN $2 ELSE usage_5h + $2 END,
			usage_1d = CASE WHEN window_1d_start IS NOT NULL AND window_1d_start + INTERVAL '24 hours' <= NOW() THEN $2 ELSE usage_1d + $2 END,
			usage_7d = CASE WHEN window_7d_start IS NOT NULL AND window_7d_start + INTERVAL '7 days' <= NOW() THEN $2 ELSE usage_7d + $2 END,
			window_5h_start = CASE WHEN window_5h_start IS NULL OR window_5h_start + INTERVAL '5 hours' <= NOW() THEN NOW() ELSE window_5h_start END,
			window_1d_start = CASE WHEN window_1d_start IS NULL OR window_1d_start + INTERVAL '24 hours' <= NOW() THEN date_trunc('day', NOW()) ELSE window_1d_start END,
			window_7d_start = CASE WHEN window_7d_start IS NULL OR window_7d_start + INTERVAL '7 days' <= NOW() THEN date_trunc('day', NOW()) ELSE window_7d_start END,
			updated_at = NOW()
		WHERE id = $3 AND deleted_at IS NULL
		RETURNING quota > 0 AND quota_used >= quota AND quota_used - $1 < quota
	`, quotaAmount, rateLimitCost, apiKeyID, service.StatusAPIKeyActive, service.StatusAPIKeyQuotaExhausted).Scan(&exhausted)
	if errors.Is(err, sql.ErrNoRows) {
		return false, service.ErrAPIKeyNotFound
	}
	if err != nil {
		return false, err
	}
	return exhausted, nil
}

func incrementUsageBillingAPIKeyQuota(ctx context.Context, tx *sql.Tx, apiKeyID int64, amount float64) (bool, error) {
	var exhausted bool
	err := tx.QueryRowContext(ctx, `
		UPDATE api_keys
		SET quota_used = quota_used + $1,
			status = CASE
				WHEN quota > 0
					AND status = $3
					AND quota_used < quota
					AND quota_used + $1 >= quota
				THEN $4
				ELSE status
			END,
			updated_at = NOW()
		WHERE id = $2 AND deleted_at IS NULL
		RETURNING quota > 0 AND quota_used >= quota AND quota_used - $1 < quota
	`, amount, apiKeyID, service.StatusAPIKeyActive, service.StatusAPIKeyQuotaExhausted).Scan(&exhausted)
	if errors.Is(err, sql.ErrNoRows) {
		return false, service.ErrAPIKeyNotFound
	}
	if err != nil {
		return false, err
	}
	return exhausted, nil
}

func incrementUsageBillingAPIKeyRateLimit(ctx context.Context, tx *sql.Tx, apiKeyID int64, cost float64) error {
	res, err := tx.ExecContext(ctx, `
		UPDATE api_keys SET
			usage_5h = CASE WHEN window_5h_start IS NOT NULL AND window_5h_start + INTERVAL '5 hours' <= NOW() THEN $1 ELSE usage_5h + $1 END,
			usage_1d = CASE WHEN window_1d_start IS NOT NULL AND window_1d_start + INTERVAL '24 hours' <= NOW() THEN $1 ELSE usage_1d + $1 END,
			usage_7d = CASE WHEN window_7d_start IS NOT NULL AND window_7d_start + INTERVAL '7 days' <= NOW() THEN $1 ELSE usage_7d + $1 END,
			window_5h_start = CASE WHEN window_5h_start IS NULL OR window_5h_start + INTERVAL '5 hours' <= NOW() THEN NOW() ELSE window_5h_start END,
			window_1d_start = CASE WHEN window_1d_start IS NULL OR window_1d_start + INTERVAL '24 hours' <= NOW() THEN date_trunc('day', NOW()) ELSE window_1d_start END,
			window_7d_start = CASE WHEN window_7d_start IS NULL OR window_7d_start + INTERVAL '7 days' <= NOW() THEN date_trunc('day', NOW()) ELSE window_7d_start END,
			updated_at = NOW()
		WHERE id = $2 AND deleted_at IS NULL
	`, cost, apiKeyID)
	if err != nil {
		return err
	}
	affected, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if affected == 0 {
		return service.ErrAPIKeyNotFound
	}
	return nil
}

func incrementUsageBillingAccountQuota(ctx context.Context, tx *sql.Tx, accountID int64, amount float64) (*service.AccountQuotaState, error) {
	rows, err := tx.QueryContext(ctx,
		`UPDATE accounts SET extra = (
			COALESCE(extra, '{}'::jsonb)
			|| jsonb_build_object('quota_used', COALESCE((extra->>'quota_used')::numeric, 0) + $1)
			|| CASE WHEN COALESCE((extra->>'quota_daily_limit')::numeric, 0) > 0 THEN
				jsonb_build_object(
					'quota_daily_used',
					CASE WHEN `+dailyExpiredExpr+`
					THEN $1
					ELSE COALESCE((extra->>'quota_daily_used')::numeric, 0) + $1 END,
					'quota_daily_start',
					CASE WHEN `+dailyExpiredExpr+`
					THEN `+nowUTC+`
					ELSE COALESCE(extra->>'quota_daily_start', `+nowUTC+`) END
				)
				|| CASE WHEN `+dailyExpiredExpr+` AND `+nextDailyResetAtExpr+` IS NOT NULL
				   THEN jsonb_build_object('quota_daily_reset_at', `+nextDailyResetAtExpr+`)
				   ELSE '{}'::jsonb END
			ELSE '{}'::jsonb END
			|| CASE WHEN COALESCE((extra->>'quota_weekly_limit')::numeric, 0) > 0 THEN
				jsonb_build_object(
					'quota_weekly_used',
					CASE WHEN `+weeklyExpiredExpr+`
					THEN $1
					ELSE COALESCE((extra->>'quota_weekly_used')::numeric, 0) + $1 END,
					'quota_weekly_start',
					CASE WHEN `+weeklyExpiredExpr+`
					THEN `+nowUTC+`
					ELSE COALESCE(extra->>'quota_weekly_start', `+nowUTC+`) END
				)
				|| CASE WHEN `+weeklyExpiredExpr+` AND `+nextWeeklyResetAtExpr+` IS NOT NULL
				   THEN jsonb_build_object('quota_weekly_reset_at', `+nextWeeklyResetAtExpr+`)
				   ELSE '{}'::jsonb END
			ELSE '{}'::jsonb END
		), updated_at = NOW()
		WHERE id = $2 AND deleted_at IS NULL
		RETURNING
			COALESCE((extra->>'quota_used')::numeric, 0),
			COALESCE((extra->>'quota_limit')::numeric, 0),
			COALESCE((extra->>'quota_daily_used')::numeric, 0),
			COALESCE((extra->>'quota_daily_limit')::numeric, 0),
			COALESCE((extra->>'quota_weekly_used')::numeric, 0),
			COALESCE((extra->>'quota_weekly_limit')::numeric, 0)`,
		amount, accountID)
	if err != nil {
		return nil, err
	}

	var state service.AccountQuotaState
	if rows.Next() {
		if err := rows.Scan(
			&state.TotalUsed, &state.TotalLimit,
			&state.DailyUsed, &state.DailyLimit,
			&state.WeeklyUsed, &state.WeeklyLimit,
		); err != nil {
			_ = rows.Close()
			return nil, err
		}
	} else {
		if err := rows.Err(); err != nil {
			_ = rows.Close()
			return nil, err
		}
		_ = rows.Close()
		return nil, service.ErrAccountNotFound
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	// 必须在执行下一条 SQL 前显式关闭 rows：pq 驱动在同一连接上
	// 不允许前一条查询的结果集未耗尽时启动新查询，否则会返回
	// "unexpected Parse response" 错误。
	if err := rows.Close(); err != nil {
		return nil, err
	}
	// 任意维度额度在本次递增中从"未超"跨越到"已超"时，必须刷新调度快照，
	// 否则 Redis 中缓存的 Account 仍显示旧的 used 值，后续请求会继续选中本账号，
	// 最终观察到 daily_used / weekly_used 大幅超过配置的 limit。
	// 对于日/周额度，即使本次触发了周期重置（pre=0、post=amount），
	// 判定式 (post-amount) < limit 同样成立，逻辑与总额度保持一致。
	crossedTotal := state.TotalLimit > 0 && state.TotalUsed >= state.TotalLimit && (state.TotalUsed-amount) < state.TotalLimit
	crossedDaily := state.DailyLimit > 0 && state.DailyUsed >= state.DailyLimit && (state.DailyUsed-amount) < state.DailyLimit
	crossedWeekly := state.WeeklyLimit > 0 && state.WeeklyUsed >= state.WeeklyLimit && (state.WeeklyUsed-amount) < state.WeeklyLimit
	if crossedTotal || crossedDaily || crossedWeekly {
		if err := enqueueSchedulerOutbox(ctx, tx, service.SchedulerOutboxEventAccountChanged, &accountID, nil, nil); err != nil {
			logger.LegacyPrintf("repository.usage_billing", "[SchedulerOutbox] enqueue quota exceeded failed: account=%d err=%v", accountID, err)
			return nil, err
		}
	}
	return &state, nil
}
