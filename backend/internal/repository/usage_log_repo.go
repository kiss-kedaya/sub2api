package repository

import (
	"context"
	"database/sql"
	"fmt"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/service"
	gocache "github.com/patrickmn/go-cache"
	"github.com/redis/go-redis/v9"
)

const rawUsageLogModelColumn = "model"

// rawUsageLogModelColumn preserves the exact stored usage_logs.model semantics for direct filters.
// Historical rows may contain upstream/billing model values, while newer rows store requested_model.
// Requested/upstream/mapping analytics must use resolveModelDimensionExpression instead.

// usageLogSuccessFilterUL 用于把"失败请求 usage log"（tokens=0、cost=0、不计费的占位记录）
// 从统计性聚合中排除，避免污染 Dashboard / 用量拆分等指标。
//
// schema 中没有 success bool 列；新增列要做迁移，风险大；这里用 actual_cost > 0 作为代理：
// 任何成功落账的请求都会产生 actual_cost（包括 token 计费、纯图片 token 计费、按次/按图计费），
// 反之 failed-request usage log 的 actual_cost 为 0。
// 早期版本用 4 项 token 和 > 0 判定会把"按次/按图计费"与"image_output_tokens 独立计费"的纯图片
// 请求误判为失败，导致这部分请求从用量统计里消失，故改用 actual_cost。
// 配合 `FROM usage_logs ul` JOIN 查询使用。
const usageLogSuccessFilterUL = "ul.actual_cost > 0"

// usageLogEffectivePlatformExpr 用于按"有效平台"维度聚合 usage_logs：
// 优先取请求实际走的分组 platform，若分组未设置 platform 再 fallback 到 account.platform。
// Composite groups are a routing layer, so platform analytics must use the
// resolved concrete account platform instead of grouping spend under "composite".
// 配套要求查询里 LEFT JOIN groups g ON g.id = ul.group_id 与 LEFT JOIN accounts a ON a.id = ul.account_id。
const usageLogEffectivePlatformExpr = "CASE WHEN g.platform = 'composite' THEN a.platform ELSE COALESCE(NULLIF(g.platform,''), a.platform) END"

// dateFormatWhitelist 将 granularity 参数映射为 PostgreSQL TO_CHAR 格式字符串，防止外部输入直接拼入 SQL
var dateFormatWhitelist = map[string]string{
	"hour":  "YYYY-MM-DD HH24:00",
	"day":   "YYYY-MM-DD",
	"week":  "IYYY-IW",
	"month": "YYYY-MM",
}

// safeDateFormat 根据白名单获取 dateFormat，未匹配时返回默认值
func safeDateFormat(granularity string) string {
	if f, ok := dateFormatWhitelist[granularity]; ok {
		return f
	}
	return "YYYY-MM-DD"
}

// usageGranularityKey is the granularity as the SQL sees it: every spelling safeDateFormat does not know
// is grouped by day, so it shares the day entry instead of minting one cache key per spelling.
func usageGranularityKey(granularity string) string {
	if _, ok := dateFormatWhitelist[granularity]; ok {
		return granularity
	}
	return "day"
}

// appendRawUsageLogModelWhereCondition keeps direct model filters on the raw model column for backward
// compatibility with historical rows. Requested/upstream analytics must use
// resolveModelDimensionExpression instead.
func appendRawUsageLogModelWhereCondition(conditions []string, args []any, model string) ([]string, []any) {
	if strings.TrimSpace(model) == "" {
		return conditions, args
	}
	conditions = append(conditions, fmt.Sprintf("%s = $%d", rawUsageLogModelColumn, len(args)+1))
	args = append(args, model)
	return conditions, args
}

func appendUsageLogBillingModeWhereCondition(conditions []string, args []any, billingMode string) ([]string, []any) {
	return appendUsageLogBillingModeWhereConditionWithAlias(conditions, args, billingMode, "")
}

func appendUsageLogBillingModeWhereConditionWithAlias(conditions []string, args []any, billingMode string, alias string) ([]string, []any) {
	mode := strings.TrimSpace(billingMode)
	if mode == "" {
		return conditions, args
	}
	column := func(name string) string {
		if alias == "" {
			return name
		}
		return alias + "." + name
	}
	placeholder := fmt.Sprintf("$%d", len(args)+1)
	switch service.BillingMode(mode) {
	case service.BillingModeImage:
		conditions = append(conditions, fmt.Sprintf("(%s = %s OR ((%s IS NULL OR %s = '') AND COALESCE(%s, 0) > 0))", column("billing_mode"), placeholder, column("billing_mode"), column("billing_mode"), column("image_count")))
	case service.BillingModeVideo:
		conditions = append(conditions, fmt.Sprintf("%s = %s", column("billing_mode"), placeholder))
	case service.BillingModeToken:
		conditions = append(conditions, fmt.Sprintf("(%s = %s OR ((%s IS NULL OR %s = '') AND COALESCE(%s, 0) <= 0))", column("billing_mode"), placeholder, column("billing_mode"), column("billing_mode"), column("image_count")))
	default:
		conditions = append(conditions, fmt.Sprintf("%s = %s", column("billing_mode"), placeholder))
	}
	args = append(args, mode)
	return conditions, args
}

func appendUsageLogBillingModeQueryFilter(query string, args []any, billingMode string, alias string) (string, []any) {
	conditions, args := appendUsageLogBillingModeWhereConditionWithAlias(nil, args, billingMode, alias)
	if len(conditions) == 0 {
		return query, args
	}
	return query + " AND " + conditions[0], args
}

func appendUsageLogModelWhereCondition(conditions []string, args []any, model string, source string) ([]string, []any) {
	if strings.TrimSpace(source) == "" {
		return appendRawUsageLogModelWhereCondition(conditions, args, model)
	}
	if strings.TrimSpace(model) == "" {
		return conditions, args
	}
	conditions = append(conditions, fmt.Sprintf("%s = $%d", resolveModelDimensionExpression(source), len(args)+1))
	args = append(args, model)
	return conditions, args
}

// appendRawUsageLogModelQueryFilter keeps direct model filters on the raw model column for backward
// compatibility with historical rows. Requested/upstream analytics must use
// resolveModelDimensionExpression instead.
func appendRawUsageLogModelQueryFilter(query string, args []any, model string) (string, []any) {
	if strings.TrimSpace(model) == "" {
		return query, args
	}
	query += fmt.Sprintf(" AND %s = $%d", rawUsageLogModelColumn, len(args)+1)
	args = append(args, model)
	return query, args
}

func appendUsageLogModelQueryFilter(query string, args []any, model string, source string) (string, []any) {
	if strings.TrimSpace(source) == "" {
		return appendRawUsageLogModelQueryFilter(query, args, model)
	}
	if strings.TrimSpace(model) == "" {
		return query, args
	}
	query += fmt.Sprintf(" AND %s = $%d", resolveModelDimensionExpression(source), len(args)+1)
	args = append(args, model)
	return query, args
}

type usageLogRepository struct {
	connectionOnce  sync.Once
	connectionQueue chan service.ConnectionTrace
	connectionDone  chan struct{}
	connectionStop  sync.Once
	client          *dbent.Client
	sql             sqlExecutor
	db              *sql.DB

	connectionExited     chan struct{}         // closed once the trace writer has drained and returned
	connectionQueueDrops connectionDropCounter // trace queue full
	connectionWriteDrops connectionDropCounter // trace oversize, bad value or database failure

	zeroOutputDiagOnce       sync.Once
	zeroOutputDiagStarted    atomic.Bool
	zeroOutputDiagQueue      chan service.UsageZeroOutputDiagnostic
	zeroOutputDiagDone       chan struct{}
	zeroOutputDiagStop       sync.Once
	zeroOutputDiagExited     chan struct{}
	zeroOutputDiagQueueDrops connectionDropCounter
	zeroOutputDiagWriteDrops connectionDropCounter

	createBatchOnce      sync.Once
	createBatchCh        chan usageLogCreateRequest
	bestEffortBatchOnce  sync.Once
	bestEffortBatchCh    chan usageLogBestEffortRequest
	bestEffortRecent     *gocache.Cache
	rollupReadEnabled    atomic.Bool
	rollupStalenessNanos atomic.Int64
	// statsCache is the optional short-TTL Redis cache for dashboard/usage
	// aggregates. Nil (no Redis, disabled, or a transaction-scoped repo) keeps
	// the plain database path.
	statsCache *usageStatsCache
	// accountOpsSpend aggregates 1m USD spend buckets for AccountOps ETA forecasting.
	accountOpsSpend *accountOpsSpendCache
	// clock tells keyWindowSplit what day it is. Nil means time.Now; only tests set it.
	clock func() time.Time
	// lateInvalidationTimeout overrides lateUsageRollupInvalidationTimeout in tests.
	lateInvalidationTimeout time.Duration
}

// NewUsageLogRepository builds the usage log repository. rdb and cfg feed the
// short-TTL stats cache; both may be nil/unset, in which case every aggregate
// reads the database directly.
func NewUsageLogRepository(client *dbent.Client, sqlDB *sql.DB, rdb *redis.Client, cfg *config.Config) service.UsageLogRepository {
	repo := newUsageLogRepositoryWithSQL(client, sqlDB)
	repo.statsCache = newUsageStatsCache(rdb, cfg)
	repo.accountOpsSpend = newAccountOpsSpendCache(rdb)
	if client != nil && sqlDB != nil {
		// Start diagnostic retention loop on production startup so 3-day pruning
		// runs reliably even in low-write or read-heavy instances.
		repo.startConnectionWriter()
	}
	return repo
}

func newUsageLogRepositoryWithSQL(client *dbent.Client, sqlq sqlExecutor) *usageLogRepository {
	// 使用 scanSingleRow 替代 QueryRowContext，保证 ent.Tx 作为 sqlExecutor 可用。
	repo := &usageLogRepository{client: client, sql: sqlq}
	if db, ok := sqlq.(*sql.DB); ok {
		repo.db = db
	}
	repo.bestEffortRecent = gocache.New(usageLogBestEffortRecentTTL, time.Minute)
	repo.rollupStalenessNanos.Store(int64(time.Minute))
	return repo
}

func buildWhere(conditions []string) string {
	if len(conditions) == 0 {
		return ""
	}
	return "WHERE " + strings.Join(conditions, " AND ")
}

func appendRequestTypeOrStreamWhereCondition(conditions []string, args []any, requestType *int16, stream *bool) ([]string, []any) {
	if requestType != nil {
		condition, conditionArgs := buildRequestTypeFilterCondition(len(args)+1, *requestType)
		conditions = append(conditions, condition)
		args = append(args, conditionArgs...)
		return conditions, args
	}
	if stream != nil {
		conditions = append(conditions, fmt.Sprintf("stream = $%d", len(args)+1))
		args = append(args, *stream)
	}
	return conditions, args
}

func appendRequestTypeOrStreamQueryFilter(query string, args []any, requestType *int16, stream *bool) (string, []any) {
	if requestType != nil {
		condition, conditionArgs := buildRequestTypeFilterCondition(len(args)+1, *requestType)
		query += " AND " + condition
		args = append(args, conditionArgs...)
		return query, args
	}
	if stream != nil {
		query += fmt.Sprintf(" AND stream = $%d", len(args)+1)
		args = append(args, *stream)
	}
	return query, args
}

func appendNativeCompactionV2WhereCondition(conditions []string, args []any, nativeCompactionV2 *bool, alias string) ([]string, []any) {
	if nativeCompactionV2 == nil {
		return conditions, args
	}
	column := "native_compaction_v2"
	if alias != "" {
		column = alias + "." + column
	}
	conditions = append(conditions, fmt.Sprintf("%s = $%d", column, len(args)+1))
	args = append(args, *nativeCompactionV2)
	return conditions, args
}

func appendNativeCompactionV2QueryFilter(query string, args []any, nativeCompactionV2 *bool, alias string) (string, []any) {
	conditions, args := appendNativeCompactionV2WhereCondition(nil, args, nativeCompactionV2, alias)
	if len(conditions) == 0 {
		return query, args
	}
	return query + " AND " + conditions[0], args
}

// buildRequestTypeFilterCondition 在 request_type 过滤时兼容 legacy 字段，避免历史数据漏查。
func buildRequestTypeFilterCondition(startArgIndex int, requestType int16) (string, []any) {
	return buildRequestTypeFilterConditionWithAlias(startArgIndex, requestType, "")
}

func buildRequestTypeFilterConditionWithAlias(startArgIndex int, requestType int16, alias string) (string, []any) {
	normalized := service.RequestTypeFromInt16(requestType)
	requestTypeArg := int16(normalized)
	prefix := ""
	if alias != "" {
		prefix = alias + "."
	}
	switch normalized {
	case service.RequestTypeSync:
		return fmt.Sprintf("(%srequest_type = $%d OR (%srequest_type = %d AND %sstream = FALSE AND %sopenai_ws_mode = FALSE))", prefix, startArgIndex, prefix, int16(service.RequestTypeUnknown), prefix, prefix), []any{requestTypeArg}
	case service.RequestTypeStream:
		return fmt.Sprintf("(%srequest_type = $%d OR (%srequest_type = %d AND %sstream = TRUE AND %sopenai_ws_mode = FALSE))", prefix, startArgIndex, prefix, int16(service.RequestTypeUnknown), prefix, prefix), []any{requestTypeArg}
	case service.RequestTypeWSV2:
		return fmt.Sprintf("(%srequest_type = $%d OR (%srequest_type = %d AND %sopenai_ws_mode = TRUE))", prefix, startArgIndex, prefix, int16(service.RequestTypeUnknown), prefix), []any{requestTypeArg}
	default:
		return fmt.Sprintf("%srequest_type = $%d", prefix, startArgIndex), []any{requestTypeArg}
	}
}

const (
	lateUsageRollupInvalidationThreshold = 2 * time.Minute
	lateUsageRollupInvalidationTimeout   = 3 * time.Second
)

func (r *usageLogRepository) isLateMinuteUsageTimestamp(now, createdAt time.Time) bool {
	if createdAt.IsZero() {
		return false
	}
	return now.Sub(createdAt) > lateUsageRollupInvalidationThreshold
}

func (r *usageLogRepository) isClosedHourUsageTimestamp(currentHourStart, createdAt time.Time) bool {
	if createdAt.IsZero() {
		return false
	}
	return createdAt.UTC().Before(currentHourStart)
}

func (r *usageLogRepository) isLateUsageTimestamp(now, createdAt time.Time) bool {
	if createdAt.IsZero() {
		return false
	}
	// Rows older than 2m invalidate 1m ops metrics; any row timestamped in an
	// already-closed local hour must also invalidate hourly dimension coverage
	// even if it committed less than 2m after created_at (e.g., 09:59:55
	// committed at 10:00:30 after the 09:00 rollup already finished at 10:00:10).
	return r.isLateMinuteUsageTimestamp(now, createdAt) || r.isClosedHourUsageTimestamp(floorLocalHour(now), createdAt)
}

func (r *usageLogRepository) invalidateLateUsageRollups(ctx context.Context, createdAt time.Time) {
	if r == nil || r.db == nil || createdAt.IsZero() {
		return
	}
	r.invalidateLateUsageRollupsBatch(ctx, r.db, []time.Time{createdAt})
}

// scheduleLateUsageInvalidationAfterTx defers late-row rollup invalidation until
// after the enclosing ent.Tx commits, executing on r.db so missing rollup tables
// (42P01) can never abort a billing transaction and concurrent aggregators always
// see the committed late row when rebuilding. Checking timestamps inside OnCommit
// also catches transactions that started just before an hour boundary and
// committed after the hour closed.
func (r *usageLogRepository) scheduleLateUsageInvalidationAfterTx(tx *dbent.Tx, createdAt time.Time) {
	if r == nil || r.db == nil || tx == nil || createdAt.IsZero() {
		return
	}
	ts := createdAt
	tx.OnCommit(func(next dbent.Committer) dbent.Committer {
		return dbent.CommitFunc(func(commitCtx context.Context, committedTx *dbent.Tx) error {
			if err := next.Commit(commitCtx, committedTx); err != nil {
				return err
			}
			r.invalidateLateUsageRollupsBatch(commitCtx, r.db, []time.Time{ts})
			return nil
		})
	})
}

func (r *usageLogRepository) invalidateLateUsageRollupsBatch(ctx context.Context, db *sql.DB, timestamps []time.Time) {
	if r == nil || db == nil || len(timestamps) == 0 {
		return
	}
	now := r.dashboardNow().UTC()
	currentHourStart := floorLocalHour(now)

	var (
		minuteSeen    map[time.Time]struct{}
		minuteBuckets []time.Time
		hourSeen      map[time.Time]struct{}
		hourList      []time.Time
	)
	for _, ts := range timestamps {
		if ts.IsZero() {
			continue
		}
		tsUTC := ts.UTC()
		isLateMinute := r.isLateMinuteUsageTimestamp(now, tsUTC)
		isClosedHour := r.isClosedHourUsageTimestamp(currentHourStart, tsUTC)
		if !isLateMinute && !isClosedHour {
			continue
		}
		if isLateMinute {
			minBucket := utcFloorToMinute(tsUTC)
			if minuteSeen == nil {
				minuteSeen = make(map[time.Time]struct{}, 2)
			}
			if _, ok := minuteSeen[minBucket]; !ok {
				minuteSeen[minBucket] = struct{}{}
				minuteBuckets = append(minuteBuckets, minBucket)
			}
		}
		if isClosedHour {
			hourBucket := floorLocalHour(tsUTC)
			if hourSeen == nil {
				hourSeen = make(map[time.Time]struct{}, 2)
			}
			if _, ok := hourSeen[hourBucket]; !ok {
				hourSeen[hourBucket] = struct{}{}
				hourList = append(hourList, tsUTC)
			}
		}
	}
	if len(minuteBuckets) == 0 && len(hourList) == 0 {
		return
	}

	baseCtx := context.Background()
	if ctx != nil {
		baseCtx = context.WithoutCancel(ctx)
	}
	invTimeout := r.lateInvalidationTimeout
	if invTimeout <= 0 {
		invTimeout = lateUsageRollupInvalidationTimeout
	}

	if len(minuteBuckets) > 0 {
		sort.Slice(minuteBuckets, func(i, j int) bool {
			return minuteBuckets[i].Before(minuteBuckets[j])
		})
		opsCtx, cancelOps := context.WithTimeout(baseCtx, invTimeout)
		err := invalidateOpsTraffic1mBuckets(opsCtx, db, minuteBuckets)
		cancelOps()
		if err != nil {
			logger.LegacyPrintf("repository.usage_log", "late usage ops_traffic_metrics_1m invalidation failed: count=%d first=%s err=%v", len(minuteBuckets), minuteBuckets[0].Format(time.RFC3339), err)
		}
	}

	if len(hourList) > 0 {
		tzName := timezone.Name()
		for _, tsUTC := range hourList {
			// 1. Immediately invalidate the affected closed hour's read coverage so no
			// reader serves stale rollup totals before the 1m dirty healer runs.
			// Hole-tolerant readers patch only this single missing hour from raw
			// usage_logs instead of discarding the entire multi-day rollup window.
			covCtx, cancelCov := context.WithTimeout(baseCtx, invTimeout)
			_, covErr := db.ExecContext(covCtx, `
				DELETE FROM usage_dashboard_hourly_dimension_coverage
				WHERE bucket_start = date_trunc('hour', $1::timestamptz AT TIME ZONE $2) AT TIME ZONE $2
			`, tsUTC, tzName)
			cancelCov()
			if covErr != nil && !isMissingRelationError(covErr) {
				logger.LegacyPrintf("repository.usage_log", "late usage dimension coverage invalidation failed: ts=%s tz=%s err=%v", tsUTC.Format(time.RFC3339), tzName, covErr)
			}

			// 2. Independently enqueue the closed hour in usage_dashboard_hourly_dirty_buckets
			// so the 1m dirty healer rebuilds it even when it falls outside the 3h self-heal window.
			dirtyCtx, cancelDirty := context.WithTimeout(baseCtx, invTimeout)
			_, dirtyErr := db.ExecContext(dirtyCtx, `
				INSERT INTO usage_dashboard_hourly_dirty_buckets (bucket_start, dirty_at, reason)
				VALUES (date_trunc('hour', $1::timestamptz AT TIME ZONE $2) AT TIME ZONE $2, clock_timestamp(), 'late_usage_log')
				ON CONFLICT (bucket_start)
				DO UPDATE SET
					dirty_at = GREATEST(usage_dashboard_hourly_dirty_buckets.dirty_at, EXCLUDED.dirty_at),
					reason = EXCLUDED.reason
			`, tsUTC, tzName)
			cancelDirty()
			if dirtyErr != nil && !isMissingRelationError(dirtyErr) {
				logger.LegacyPrintf("repository.usage_log", "late usage dirty bucket mark failed: ts=%s tz=%s err=%v", tsUTC.Format(time.RFC3339), tzName, dirtyErr)
			}
		}
	}
}

func invalidateOpsTraffic1mBuckets(ctx context.Context, db *sql.DB, buckets []time.Time) error {
	if db == nil || len(buckets) == 0 {
		return nil
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if err := invalidateOpsTraffic1mBucketsInTx(ctx, tx, buckets); err != nil {
		return err
	}
	return tx.Commit()
}
