package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

var ErrUsageBillingRequestIDRequired = errors.New("usage billing request_id is required")
var ErrUsageBillingRequestConflict = errors.New("usage billing request fingerprint conflict")

const (
	BalanceSettlementPrepared int16 = iota
	BalanceSettlementAuthorized
	BalanceSettlementFinalizationPending
	BalanceSettlementPending
	BalanceSettlementApplied
	BalanceSettlementRefunded
	BalanceSettlementTerminal
)

// UsageBillingCommand describes one billable request that must be applied at most once.
type UsageBillingCommand struct {
	RequestID          string
	APIKeyID           int64
	RequestFingerprint string
	RequestPayloadHash string

	UserID              int64
	TeamID              *int64 `json:"team_id,omitempty"`
	AccountID           int64
	SubscriptionID      *int64
	AccountType         string
	Model               string
	ServiceTier         string
	ReasoningEffort     string
	BillingType         int8
	InputTokens         int
	OutputTokens        int
	CacheCreationTokens int
	CacheReadTokens     int
	ImageCount          int
	MediaType           string

	BalanceCost float64
	// BalancePreauthorized means this request already reserved spendable balance
	// in the Redis live wallet. Repository.Apply must only persist the actual
	// amount as finalization_pending; it must not enqueue the database deduction
	// until the Redis reservation has been finalized.
	BalancePreauthorized bool
	SubscriptionCost     float64
	APIKeyQuotaCost      float64
	APIKeyRateLimitCost  float64
	AccountQuotaCost     float64

	// TeamUsageBucketDate/TotalCost/ActualCost carry the daily rollup delta so
	// UsageBillingRepository.Apply persists team_usage_daily in the same
	// transaction as usage_billing_dedup (exact-once, crash-recoverable).
	// Excluded from buildUsageBillingFingerprint for cross-version retry compatibility.
	TeamUsageBucketDate string  `json:"team_usage_bucket_date,omitempty"`
	TeamUsageTotalCost  float64 `json:"team_usage_total_cost,omitempty"`
	TeamUsageActualCost float64 `json:"team_usage_actual_cost,omitempty"`

	// Self-operated subsite funding isolation (R4): bonus_only debits subsite_bonus_wallets
	// inside the same dedup tx and skips users.balance / billing_balance_settlements.
	SubsiteID           *int64  `json:"subsite_id,omitempty"`
	SubsiteSelfOperated bool    `json:"subsite_self_operated,omitempty"`
	SubsiteFundingMode  string  `json:"subsite_funding_mode,omitempty"`
	SubsiteBonusCost    float64 `json:"subsite_bonus_cost,omitempty"`

	// SyncBalanceForSubsiteSpread forces synchronous users.balance deduction even when
	// balance merge settlement is enabled so subsite spread settlement always receives
	// an authoritative CollectedAmount and never credits uncapped overdraft commissions.
	// Excluded from buildUsageBillingFingerprint for cross-version retry compatibility.
	SyncBalanceForSubsiteSpread bool `json:"sync_balance_for_subsite_spread,omitempty"`
}

func (c *UsageBillingCommand) Normalize() {
	if c == nil {
		return
	}
	c.RequestID = strings.TrimSpace(c.RequestID)
	if strings.TrimSpace(c.RequestFingerprint) == "" {
		c.RequestFingerprint = buildUsageBillingFingerprint(c)
	}
	// 量化必须在指纹计算之后：指纹是请求幂等键，保持由原始金额派生可以避免
	// 升级前后同一 request_id 的重试算出不同指纹而被判为 fingerprint conflict。
	c.quantizeMonetaryFields()
}

// UsageBillingMonetaryScale 是所有计费金额的规范小数位数，
// 对齐 users.balance / api_keys.quota_used 的 NUMERIC(20,8)。
const UsageBillingMonetaryScale = 8

// quantizeMonetaryFields 把命令中的金额统一量化到 NUMERIC(20,8)。
//
// 不量化时，同一笔 ActualCost 会在两条方向相反的 SQL 上被 PostgreSQL 分别舍入：
//
//	balance    = balance - $1      // 存剩余额度，舍入的是「减法结果」
//	quota_used = quota_used + $1   // 存累计用量，舍入的是「加法结果」
//
// PostgreSQL 对 NUMERIC 采用 half-away-from-zero。当金额在第 9 位出现 half 边界
// （例：10 输入 token × 0.00000125 + 5 输出 token × 0.00001000，再乘分组倍率
// 1.25 = 0.000078125）时：
//
//	balance:    10000 - 0.000078125 = 9999.999921875 → 9999.99992188（delta 0.00007812）
//	quota_used:     0 + 0.000078125 =     0.000078125 →     0.00007813（delta 0.00007813）
//
// 两个 delta 相差 1e-8，且方向相反——余额少扣、Key 配额多记，随请求量线性累积，
// 使余额、API Key 配额与用量记录无法精确对账（需要 epsilon 比较才能勉强吻合）。
//
// 在参数进入 SQL 之前量化一次，两条语句就都拿到已经落在 8 位刻度上的同一个金额，
// 存储阶段不再发生任何舍入，delta 精确相等。
func (c *UsageBillingCommand) quantizeMonetaryFields() {
	c.BalanceCost = QuantizeUsageBillingAmount(c.BalanceCost)
	c.SubsiteBonusCost = QuantizeUsageBillingAmount(c.SubsiteBonusCost)
	c.SubscriptionCost = QuantizeUsageBillingAmount(c.SubscriptionCost)
	c.APIKeyQuotaCost = QuantizeUsageBillingAmount(c.APIKeyQuotaCost)
	c.APIKeyRateLimitCost = QuantizeUsageBillingAmount(c.APIKeyRateLimitCost)
	c.AccountQuotaCost = QuantizeUsageBillingAmount(c.AccountQuotaCost)
}

// QuantizeUsageBillingAmount 把金额舍入到 UsageBillingMonetaryScale 位小数，
// 采用与 PostgreSQL NUMERIC 一致的 half-away-from-zero 规则。
//
// 走 decimal 而不是 math.Round(v*1e8)/1e8：后者在乘除过程中会引入额外的二进制
// 误差，边界值可能被推到错误的一侧。decimal.NewFromFloat 取 float64 的最短十进制
// 表示，正是 PostgreSQL 把 float8 参数转成 numeric 时所用的表示。
func QuantizeUsageBillingAmount(v float64) float64 {
	if v == 0 || math.IsNaN(v) || math.IsInf(v, 0) {
		return v
	}
	quantized, _ := decimal.NewFromFloat(v).Round(UsageBillingMonetaryScale).Float64()
	return quantized
}

// canonicalUsageActualCost returns the exact database charge scale while the
// detailed pricing components retain their higher diagnostic precision.
func canonicalUsageActualCost(cost *CostBreakdown) float64 {
	if cost == nil {
		return 0
	}
	return QuantizeUsageBillingAmount(cost.ActualCost)
}

func buildUsageBillingFingerprint(c *UsageBillingCommand) string {
	if c == nil {
		return ""
	}
	raw := fmt.Sprintf(
		"%d|%d|%d|%s|%s|%s|%s|%d|%d|%d|%d|%d|%d|%s|%d|%0.10f|%0.10f|%0.10f|%0.10f|%0.10f",
		c.UserID,
		c.AccountID,
		c.APIKeyID,
		strings.TrimSpace(c.AccountType),
		strings.TrimSpace(c.Model),
		strings.TrimSpace(c.ServiceTier),
		strings.TrimSpace(c.ReasoningEffort),
		c.BillingType,
		c.InputTokens,
		c.OutputTokens,
		c.CacheCreationTokens,
		c.CacheReadTokens,
		c.ImageCount,
		strings.TrimSpace(c.MediaType),
		valueOrZero(c.SubscriptionID),
		c.BalanceCost,
		c.SubscriptionCost,
		c.APIKeyQuotaCost,
		c.APIKeyRateLimitCost,
		c.AccountQuotaCost,
	)
	if payloadHash := strings.TrimSpace(c.RequestPayloadHash); payloadHash != "" {
		raw += "|" + payloadHash
	}
	if c.TeamID != nil && *c.TeamID > 0 {
		raw += fmt.Sprintf("|team:%d", *c.TeamID)
	}
	if c.SubsiteSelfOperated && c.SubsiteFundingMode == SubsiteFundingModeBonusOnly {
		raw += fmt.Sprintf("|subsite_bonus:%d:%0.10f", valueOrZero(c.SubsiteID), c.SubsiteBonusCost)
	}
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

func HashUsageRequestPayload(payload []byte) string {
	if len(payload) == 0 {
		return ""
	}
	sum := sha256.Sum256(payload)
	return hex.EncodeToString(sum[:])
}

func valueOrZero(v *int64) int64 {
	if v == nil {
		return 0
	}
	return *v
}

// AccountQuotaState holds the post-increment quota state returned by the DB transaction.
// All values are post-update (i.e., already include the increment).
type AccountQuotaState struct {
	TotalUsed   float64
	TotalLimit  float64
	DailyUsed   float64
	DailyLimit  float64
	WeeklyUsed  float64
	WeeklyLimit float64
}

type UsageBillingApplyResult struct {
	Applied                    bool
	BalanceFinalizationPending bool
	// BalanceSettlementDeferred is true when the balance charge was committed to
	// the durable billing_balance_settlements queue (balance merge settlement)
	// instead of being deducted by this transaction. The charge is already
	// persisted and will be applied by the settlement worker; NewBalance is nil.
	BalanceSettlementDeferred bool
	APIKeyQuotaExhausted      bool
	TeamBudgetExhausted       bool
	TeamMemberQuotaExhausted  bool
	TeamUsageDailyRecorded    bool
	NewBalance                *float64           // post-deduction balance (nil = no balance deduction)
	BalanceOverdrafted        bool               // true when the sufficient-balance guard missed and debt was still recorded
	CollectedAmount           *float64           // portion of BalanceCost collected from non-negative balance (nil = unknown/not applicable)
	FallbackChargedUserID     int64              // owner user ID charged when a dissolved team fell back to owner balance
	QuotaState                *AccountQuotaState // post-increment quota state (nil = no quota increment)
	SubsiteBonusDeducted      float64            // actual deducted bonus amount (clamped if AllowPartialClamp)
	SubsiteBonusAfter         *float64           // post-deduction bonus wallet balance
}

type BalancePreauthorizationCommand struct {
	RequestID                string
	APIKeyID                 int64
	UserID                   int64
	TeamID                   *int64
	AuthorizationFingerprint string
	HoldAmount               float64
	ExpiresAt                time.Time
}

type BalancePreauthorizationRecord struct {
	RequestID                string
	APIKeyID                 int64
	UserID                   int64
	TeamID                   *int64
	RequestFingerprint       string
	AuthorizationFingerprint string
	HoldAmount               float64
	Amount                   float64
	Status                   int16
	ExpiresAt                time.Time
	UpdatedAt                time.Time
}

// BatchImageBalanceHoldCommand describes an idempotent balance hold operation.
type BatchImageBalanceHoldCommand struct {
	RequestID          string
	APIKeyID           int64
	RequestFingerprint string
	RequestPayloadHash string
	UserID             int64
	TeamID             *int64
	BatchID            string
	HoldAmount         float64
	ActualAmount       float64
	// PreauthRequestID optionally binds a Redis live_wallet direct-PG hold row
	// (billing_balance_settlements.request_id = "pg-hold:...") into the same PG
	// balance-freeze transaction, skipping the PG outbox trigger and moving the
	// settlement row atomically from Authorized -> FinalizationPending.
	PreauthRequestID string
}

func (c *BatchImageBalanceHoldCommand) Normalize() {
	if c == nil {
		return
	}
	c.RequestID = strings.TrimSpace(c.RequestID)
	c.BatchID = strings.TrimSpace(c.BatchID)
	if strings.TrimSpace(c.RequestFingerprint) == "" {
		c.RequestFingerprint = buildBatchImageBalanceHoldFingerprint(c)
	}
}

func buildBatchImageBalanceHoldFingerprint(c *BatchImageBalanceHoldCommand) string {
	if c == nil {
		return ""
	}
	raw := fmt.Sprintf(
		"%d|%d|%s|%0.10f|%0.10f",
		c.UserID,
		c.APIKeyID,
		strings.TrimSpace(c.BatchID),
		c.HoldAmount,
		c.ActualAmount,
	)
	if payloadHash := strings.TrimSpace(c.RequestPayloadHash); payloadHash != "" {
		raw += "|" + payloadHash
	}
	if c.TeamID != nil && *c.TeamID > 0 {
		raw += fmt.Sprintf("|team:%d", *c.TeamID)
	}
	sum := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(sum[:])
}

type BatchImageBalanceHoldResult struct {
	Applied       bool
	NewBalance    *float64
	FrozenBalance *float64
}

type UsageBillingRepository interface {
	Apply(ctx context.Context, cmd *UsageBillingCommand) (*UsageBillingApplyResult, error)
	// PrepareBalancePreauthorization is idempotent for the same request,
	// API key, user, fingerprint, and quantized hold. It returns the existing
	// state instead of reopening a completed state.
	PrepareBalancePreauthorization(ctx context.Context, cmd *BalancePreauthorizationCommand) (*BalancePreauthorizationRecord, error)
	// MarkBalancePreauthorizationAuthorized transitions prepared -> authorized;
	// repeating an already-authorized transition succeeds without regression.
	MarkBalancePreauthorizationAuthorized(ctx context.Context, requestID string, apiKeyID int64) error
	// BeginBalancePreauthorizationFinalization persists the actual charge before
	// Redis settlement. An identical retry in finalization_pending is a no-op.
	BeginBalancePreauthorizationFinalization(ctx context.Context, requestID string, apiKeyID int64, amount float64, requestFingerprint string) error
	// CompleteBalancePreauthorizationSettlement transitions a positive finalized
	// charge to settlement_pending. Repeating it in pending/applied is a no-op.
	CompleteBalancePreauthorizationSettlement(ctx context.Context, requestID string, apiKeyID int64) error
	// BeginBalancePreauthorizationRefund transitions prepared/authorized ->
	// finalization_pending with zero actual charge. Repeating it in zero-amount
	// finalization_pending/refunded is a no-op.
	BeginBalancePreauthorizationRefund(ctx context.Context, requestID string, apiKeyID int64) error
	// CompleteBalancePreauthorizationRefund accepts only a zero-amount finalized
	// record. Repeating it after refunded is a no-op.
	CompleteBalancePreauthorizationRefund(ctx context.Context, requestID string, apiKeyID int64) error
	// ListRecoverableBalancePreauthorizations returns expired prepared/authorized
	// holds and stale finalizations. Callers supply distinct cutoffs so active
	// finalization is not raced by recovery.
	ListRecoverableBalancePreauthorizations(ctx context.Context, authorizationExpiredBefore, finalizationStaleBefore time.Time, limit int) ([]BalancePreauthorizationRecord, error)
	ReserveBatchImageBalance(ctx context.Context, cmd *BatchImageBalanceHoldCommand) (*BatchImageBalanceHoldResult, error)
	CaptureBatchImageBalance(ctx context.Context, cmd *BatchImageBalanceHoldCommand) (*BatchImageBalanceHoldResult, error)
	ReleaseBatchImageBalance(ctx context.Context, cmd *BatchImageBalanceHoldCommand) (*BatchImageBalanceHoldResult, error)
}

// UsageBalanceSettlementResult describes one user-level database update after
// multiple immutable request charges have been coalesced.
type UsageBalanceSettlementResult struct {
	UserID     int64
	TeamID     *int64
	EventCount int
	Amount     float64
	// NewBalance is the user's balance right after the settlement UPDATE (read via
	// RETURNING); the balance right before it is exactly NewBalance + Amount.
	NewBalance float64

	// Low-balance alert preferences read from the same row by the same UPDATE ...
	// RETURNING, so the settlement observer can tell whether this flush moved the
	// balance across the alert threshold without any additional query.
	NotifyEnabled       bool
	NotifyThreshold     *float64
	NotifyThresholdType string
	TotalRecharged      float64
	// BarkNotifyEnabled reports whether the user has Bark push notifications
	// enabled with a non-empty encrypted device key, read from the same
	// UPDATE ... RETURNING row so repeat low-balance pushes need no extra DB read.
	BarkNotifyEnabled bool
	// WebhookNotifyEnabled reports whether the user has at least one enabled
	// personal webhook channel (Feishu/WeCom) with a non-empty encrypted URL.
	// Kept separate from BarkNotifyEnabled so webhook delivery always validates
	// fresh user eligibility and live balance instead of firing stale fallbacks.
	WebhookNotifyEnabled bool
}

// UsageBalanceSettlementRepository is the durable consumer side of balance
// billing. Implementations must apply a selected batch and mark its events in
// the same database transaction so a crash can neither lose nor double-charge.
type UsageBalanceSettlementRepository interface {
	FlushPendingBalanceSettlements(ctx context.Context, limit int) ([]UsageBalanceSettlementResult, error)
	DeleteAppliedBalanceSettlements(ctx context.Context, before time.Time, limit int) (int64, error)
}
