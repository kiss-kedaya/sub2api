package service

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/shopspring/decimal"
)

var (
	ErrRedeemCodeNotFound        = infraerrors.NotFound("REDEEM_CODE_NOT_FOUND", "redeem code not found")
	ErrRedeemCodeUsed            = infraerrors.Conflict("REDEEM_CODE_USED", "redeem code already used")
	ErrRedeemCodeExpired         = infraerrors.Conflict("REDEEM_CODE_EXPIRED", "redeem code expired")
	ErrInsufficientBalance       = infraerrors.BadRequest("INSUFFICIENT_BALANCE", "insufficient balance")
	ErrRedeemRateLimited         = infraerrors.TooManyRequests("REDEEM_RATE_LIMITED", "too many failed attempts, please try again later")
	ErrRedeemCodeLocked          = infraerrors.Conflict("REDEEM_CODE_LOCKED", "redeem code is being processed, please try again")
	ErrRedeemCodeDeleteUsed      = infraerrors.Conflict("REDEEM_CODE_DELETE_USED", "cannot delete used redeem code")
	ErrRedeemCodeSubsiteMismatch = infraerrors.Forbidden("REDEEM_CODE_SITE_MISMATCH", "this redeem code is restricted to its issuing site")
)

const (
	redeemMaxFailedAttempts = 30
	redeemLockDuration      = 10 * time.Second // 锁超时时间，防止死锁
)

type redeemRateLimitPolicy uint8

const (
	enforceRedeemRateLimit redeemRateLimitPolicy = iota
	bypassRedeemRateLimit
	paymentFulfillmentRedeem
)

type ctxKeySkipRedeemAffiliate struct{}

// ContextSkipRedeemAffiliate returns a context that suppresses the redeem-level
// affiliate rebate. Used by payment fulfillment which handles rebate separately
// via applyAffiliateRebateForOrder (with audit-log deduplication).
func ContextSkipRedeemAffiliate(ctx context.Context) context.Context {
	return context.WithValue(ctx, ctxKeySkipRedeemAffiliate{}, true)
}

// RedeemCache defines cache operations for redeem service
type RedeemCache interface {
	GetRedeemAttemptCount(ctx context.Context, userID int64) (int, error)
	IncrementRedeemAttemptCount(ctx context.Context, userID int64) error

	AcquireRedeemLock(ctx context.Context, code string, ttl time.Duration) (bool, error)
	ReleaseRedeemLock(ctx context.Context, code string) error
}

type RedeemCodeRepository interface {
	Create(ctx context.Context, code *RedeemCode) error
	CreateBatch(ctx context.Context, codes []RedeemCode) error
	GetByID(ctx context.Context, id int64) (*RedeemCode, error)
	GetByCode(ctx context.Context, code string) (*RedeemCode, error)
	Update(ctx context.Context, code *RedeemCode) error
	BatchUpdate(ctx context.Context, ids []int64, fields RedeemCodeBatchUpdateFields) (int64, error)
	Delete(ctx context.Context, id int64) error
	Use(ctx context.Context, id, userID int64) error

	List(ctx context.Context, params pagination.PaginationParams) ([]RedeemCode, *pagination.PaginationResult, error)
	ListWithFilters(ctx context.Context, params pagination.PaginationParams, codeType, status, search string) ([]RedeemCode, *pagination.PaginationResult, error)
	ListByUser(ctx context.Context, userID int64, limit int) ([]RedeemCode, error)
	// ListByUserPaginated returns paginated balance/concurrency history for a specific user.
	// codeType filter is optional - pass empty string to return all types.
	ListByUserPaginated(ctx context.Context, userID int64, params pagination.PaginationParams, codeType string) ([]RedeemCode, *pagination.PaginationResult, error)
	// SumPositiveBalanceByUser returns the total recharged amount (sum of positive balance values) for a user.
	SumPositiveBalanceByUser(ctx context.Context, userID int64) (float64, error)
}

type NullableTimeUpdate struct {
	Set   bool
	Value *time.Time
}

type NullableInt64Update struct {
	Set   bool
	Value *int64
}

type RedeemCodeBatchUpdateFields struct {
	Status    *string
	ExpiresAt NullableTimeUpdate
	Notes     *string
	GroupID   NullableInt64Update

	// Core fields are intentionally modeled only so service validation can
	// reject payloads that try to mutate redemption value semantics in bulk.
	Type  *string
	Value *float64
}

func (f RedeemCodeBatchUpdateFields) HasChanges() bool {
	return f.Status != nil ||
		f.ExpiresAt.Set ||
		f.Notes != nil ||
		f.GroupID.Set ||
		f.Type != nil ||
		f.Value != nil
}

func (f RedeemCodeBatchUpdateFields) HasCoreFieldChanges() bool {
	return f.Type != nil || f.Value != nil
}

func (f RedeemCodeBatchUpdateFields) TouchesUsedSensitiveFields() bool {
	return f.Status != nil || f.ExpiresAt.Set || f.GroupID.Set
}

type RedeemCodeBatchUpdateInput struct {
	IDs    []int64
	Fields RedeemCodeBatchUpdateFields
}

type RedeemCodeBatchUpdateResult struct {
	Updated int64 `json:"updated"`
}

// RedeemService 兑换码服务
type RedeemService struct {
	redeemRepo           RedeemCodeRepository
	userRepo             UserRepository
	redeemUserRepo       RedeemUserAdjustmentRepository
	subscriptionService  *SubscriptionService
	cache                RedeemCache
	billingCacheService  *BillingCacheService
	entClient            *dbent.Client
	authCacheInvalidator APIKeyAuthCacheInvalidator
	affiliateService     *AffiliateService
	subsiteBonusRepo     SubsiteBonusRepository
}

// SetSubsiteBonusRepository attaches the optional SubsiteBonusRepository used for isolated subsite bonus redemptions.
func (s *RedeemService) SetSubsiteBonusRepository(repo SubsiteBonusRepository) {
	if s != nil {
		s.subsiteBonusRepo = repo
	}
}

// NewRedeemService 创建兑换码服务实例
func NewRedeemService(
	redeemRepo RedeemCodeRepository,
	userRepo UserRepository,
	subscriptionService *SubscriptionService,
	cache RedeemCache,
	billingCacheService *BillingCacheService,
	entClient *dbent.Client,
	authCacheInvalidator APIKeyAuthCacheInvalidator,
	affiliateService *AffiliateService,
) *RedeemService {
	redeemUserRepo, _ := userRepo.(RedeemUserAdjustmentRepository)
	return &RedeemService{
		redeemRepo:           redeemRepo,
		userRepo:             userRepo,
		redeemUserRepo:       redeemUserRepo,
		subscriptionService:  subscriptionService,
		cache:                cache,
		billingCacheService:  billingCacheService,
		entClient:            entClient,
		authCacheInvalidator: authCacheInvalidator,
		affiliateService:     affiliateService,
	}
}

// GenerateRandomCode 生成随机兑换码
func (s *RedeemService) GenerateRandomCode() (string, error) {
	// 生成16字节随机数据
	bytes := make([]byte, 16)
	if _, err := rand.Read(bytes); err != nil {
		return "", fmt.Errorf("generate random bytes: %w", err)
	}

	// 转换为十六进制字符串
	code := hex.EncodeToString(bytes)

	// 格式化为 XXXX-XXXX-XXXX-XXXX 格式
	parts := []string{
		strings.ToUpper(code[0:8]),
		strings.ToUpper(code[8:16]),
		strings.ToUpper(code[16:24]),
		strings.ToUpper(code[24:32]),
	}

	return strings.Join(parts, "-"), nil
}

// CreateCode creates a redeem code with caller-provided code value.
// It is primarily used by admin integrations that require an external order ID
// to be mapped to a deterministic redeem code.
func (s *RedeemService) CreateCode(ctx context.Context, code *RedeemCode) error {
	if code == nil {
		return errors.New("redeem code is required")
	}
	code.Code = strings.TrimSpace(code.Code)
	if code.Code == "" {
		return errors.New("code is required")
	}
	if code.Type == "" {
		code.Type = RedeemTypeBalance
	}
	if code.Type != RedeemTypeInvitation && code.Value == 0 {
		return errors.New("value must not be zero")
	}
	if code.Status == "" {
		code.Status = StatusUnused
	}
	if code.IsExpired() {
		return ErrRedeemCodeExpired
	}
	// 卡密本体只以哈希形式落库；明文留在入参对象里供本次流程使用（例如支付
	// 履约随后要按履约码兑换）。
	code.EnsureCodeHash()

	if err := s.redeemRepo.Create(ctx, code); err != nil {
		return fmt.Errorf("create redeem code: %w", err)
	}
	return nil
}

func (s *RedeemService) BatchUpdate(ctx context.Context, input *RedeemCodeBatchUpdateInput) (*RedeemCodeBatchUpdateResult, error) {
	if input == nil {
		return nil, infraerrors.BadRequest("REDEEM_CODE_BATCH_UPDATE_INVALID", "batch update input is required")
	}
	if len(input.IDs) == 0 {
		return nil, infraerrors.BadRequest("REDEEM_CODE_BATCH_UPDATE_IDS_REQUIRED", "ids are required")
	}
	if !input.Fields.HasChanges() {
		return nil, infraerrors.BadRequest("REDEEM_CODE_BATCH_UPDATE_EMPTY", "at least one field must be selected")
	}
	if input.Fields.HasCoreFieldChanges() {
		return nil, infraerrors.BadRequest("REDEEM_CODE_CORE_FIELDS_IMMUTABLE", "type and value cannot be batch updated")
	}

	ids := make([]int64, 0, len(input.IDs))
	seen := make(map[int64]struct{}, len(input.IDs))
	for _, id := range input.IDs {
		if id <= 0 {
			return nil, infraerrors.BadRequest("REDEEM_CODE_BATCH_UPDATE_INVALID_ID", "ids must be positive")
		}
		if _, ok := seen[id]; ok {
			continue
		}
		seen[id] = struct{}{}
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return nil, infraerrors.BadRequest("REDEEM_CODE_BATCH_UPDATE_IDS_REQUIRED", "ids are required")
	}

	if input.Fields.Status != nil {
		switch *input.Fields.Status {
		case StatusUnused, StatusDisabled:
		default:
			return nil, infraerrors.BadRequest("REDEEM_CODE_STATUS_INVALID", "status must be unused or disabled")
		}
	}
	if input.Fields.ExpiresAt.Set && input.Fields.ExpiresAt.Value != nil {
		expiresAt := input.Fields.ExpiresAt.Value.UTC()
		if !expiresAt.After(time.Now().UTC()) {
			return nil, infraerrors.BadRequest("REDEEM_CODE_EXPIRES_AT_INVALID", "expires_at must be in the future")
		}
		input.Fields.ExpiresAt.Value = &expiresAt
	}
	if input.Fields.GroupID.Set && input.Fields.GroupID.Value != nil && *input.Fields.GroupID.Value <= 0 {
		return nil, infraerrors.BadRequest("REDEEM_CODE_GROUP_ID_INVALID", "group_id must be positive")
	}

	updated, err := s.redeemRepo.BatchUpdate(ctx, ids, input.Fields)
	if err != nil {
		return nil, err
	}
	return &RedeemCodeBatchUpdateResult{Updated: updated}, nil
}

// checkRedeemRateLimit 检查用户兑换错误次数是否超限
func (s *RedeemService) checkRedeemRateLimit(ctx context.Context, userID int64) error {
	if s.cache == nil {
		return nil
	}

	count, err := s.cache.GetRedeemAttemptCount(ctx, userID)
	if err != nil {
		// Redis 出错时不阻止用户操作
		return nil
	}

	if count >= redeemMaxFailedAttempts {
		return ErrRedeemRateLimited
	}

	return nil
}

// incrementRedeemErrorCount 增加用户兑换错误计数
func (s *RedeemService) incrementRedeemErrorCount(ctx context.Context, userID int64) {
	if s.cache == nil {
		return
	}

	_ = s.cache.IncrementRedeemAttemptCount(ctx, userID)
}

// acquireRedeemLock 尝试获取兑换码的分布式锁
// 返回 true 表示获取成功，false 表示锁已被占用
func (s *RedeemService) acquireRedeemLock(ctx context.Context, code string) bool {
	if s.cache == nil {
		return true // 无 Redis 时降级为不加锁
	}

	ok, err := s.cache.AcquireRedeemLock(ctx, code, redeemLockDuration)
	if err != nil {
		// Redis 出错时不阻止操作，依赖数据库层面的状态检查
		return true
	}
	return ok
}

// releaseRedeemLock 释放兑换码的分布式锁
func (s *RedeemService) releaseRedeemLock(ctx context.Context, code string) {
	if s.cache == nil {
		return
	}

	_ = s.cache.ReleaseRedeemLock(ctx, code)
}

func unsupportedRedeemTypeError(codeType string) error {
	if codeType == RedeemTypeInvitation {
		return infraerrors.BadRequest("REDEEM_CODE_UNSUPPORTED_TYPE", "invitation codes can only be used during registration")
	}
	return infraerrors.BadRequest("REDEEM_CODE_UNSUPPORTED_TYPE", fmt.Sprintf("unsupported redeem type: %s", codeType))
}

// Redeem 使用兑换码
func (s *RedeemService) Redeem(ctx context.Context, userID int64, code string) (*RedeemCode, error) {
	return s.redeem(ctx, userID, code, enforceRedeemRateLimit)
}

// redeemForPaymentFulfillment is restricted to trusted payment fulfillment.
// Payment retries must not be blocked by, or contribute to, a user's public
// redeem failure counter. All code validation and transactional updates remain
// identical to the public redemption path.
func (s *RedeemService) redeemForPaymentFulfillment(ctx context.Context, userID int64, code string) (*RedeemCode, error) {
	return s.redeem(ContextSkipRedeemAffiliate(ctx), userID, code, paymentFulfillmentRedeem)
}

// RedeemForAdminFulfillment is restricted to trusted admin fulfillment.
// Admin retries must not be blocked by, or contribute to, a user's public
// redeem failure counter. Unlike payment fulfillment, the normal redeem-level
// affiliate rebate remains enabled.
func (s *RedeemService) RedeemForAdminFulfillment(ctx context.Context, userID int64, code string) (*RedeemCode, error) {
	return s.redeem(ctx, userID, code, bypassRedeemRateLimit)
}

func (s *RedeemService) redeem(ctx context.Context, userID int64, code string, rateLimitPolicy redeemRateLimitPolicy) (*RedeemCode, error) {
	if rateLimitPolicy == enforceRedeemRateLimit {
		if err := s.checkRedeemRateLimit(ctx, userID); err != nil {
			return nil, err
		}
	}

	// 获取分布式锁，防止同一兑换码并发使用
	if !s.acquireRedeemLock(ctx, code) {
		return nil, ErrRedeemCodeLocked
	}
	defer s.releaseRedeemLock(ctx, code)

	// 查找兑换码
	redeemCode, err := s.redeemRepo.GetByCode(ctx, code)
	if err != nil {
		if errors.Is(err, ErrRedeemCodeNotFound) {
			if rateLimitPolicy == enforceRedeemRateLimit {
				s.incrementRedeemErrorCount(ctx, userID)
			}
			return nil, ErrRedeemCodeNotFound
		}
		return nil, fmt.Errorf("get redeem code: %w", err)
	}

	// 双向租户硬隔离（在暴露过期/已用状态前执行，零 status oracle 与跨站探测泄露）：
	//  1. 分站域名请求上下文（reqSubsiteID > 0）下，严禁核销主站码或其它分站码（即使操作人是分站长/主站账号）；
	//  2. 分站码（redeemCode.SubsiteID != nil）仅限所属分站下级用户核销；
	//  3. 主站公开兑换码（redeemCode.SubsiteID == nil，排除在线支付履约与超管代发）严禁分站用户核销，
	//     阻断主站码跨分站核销及借道刷取邀请返利的边缘漏洞。
	reqTenant, hasReqTenant := SubsiteTenantFromContext(ctx)
	var reqSubsiteID int64
	if hasReqTenant && reqTenant != nil && reqTenant.ID > 0 {
		reqSubsiteID = reqTenant.ID
	}
	if reqSubsiteID > 0 && rateLimitPolicy != paymentFulfillmentRedeem {
		if redeemCode.SubsiteID == nil || *redeemCode.SubsiteID != reqSubsiteID {
			if rateLimitPolicy == enforceRedeemRateLimit {
				s.incrementRedeemErrorCount(ctx, userID)
			}
			return nil, ErrRedeemCodeSubsiteMismatch
		}
	}
	var user *User
	if redeemCode.SubsiteID != nil {
		if s.userRepo == nil {
			return nil, ErrRedeemCodeSubsiteMismatch
		}
		var userErr error
		user, userErr = s.userRepo.GetByID(ctx, userID)
		if userErr != nil {
			return nil, fmt.Errorf("get user: %w", userErr)
		}
		if user == nil || user.SubsiteID == nil || *user.SubsiteID != *redeemCode.SubsiteID {
			if rateLimitPolicy == enforceRedeemRateLimit {
				s.incrementRedeemErrorCount(ctx, userID)
			}
			return nil, ErrRedeemCodeSubsiteMismatch
		}
	} else if rateLimitPolicy == enforceRedeemRateLimit && s.userRepo != nil {
		fetchedUser, userErr := s.userRepo.GetByID(ctx, userID)
		if userErr != nil {
			if !errors.Is(userErr, ErrUserNotFound) {
				return nil, fmt.Errorf("get user: %w", userErr)
			}
		} else {
			user = fetchedUser
			if user != nil && user.SubsiteID != nil && *user.SubsiteID > 0 {
				s.incrementRedeemErrorCount(ctx, userID)
				return nil, ErrRedeemCodeSubsiteMismatch
			}
		}
	}

	// 检查兑换码状态和码本身的过期时间
	if redeemCode.IsExpired() {
		if rateLimitPolicy == enforceRedeemRateLimit {
			s.incrementRedeemErrorCount(ctx, userID)
		}
		return nil, ErrRedeemCodeExpired
	}
	if !redeemCode.CanUse() {
		if rateLimitPolicy == enforceRedeemRateLimit {
			s.incrementRedeemErrorCount(ctx, userID)
		}
		return nil, ErrRedeemCodeUsed
	}
	// Crypto payment codes created by earlier builds had the ordinary balance
	// type. Keep the public endpoint from exposing those legacy deterministic
	// identities after the new dedicated payment type is introduced.
	//
	// 迁移 328 之后库里没有明文，这里只能看「调用方输入的卡密」：命中同一条
	// 兑换记录的输入必然是同一个字符串，语义不变，也不会再读明文列。
	if rateLimitPolicy != paymentFulfillmentRedeem &&
		strings.HasPrefix(strings.ToLower(NormalizeRedeemCode(code)), "crypto-") {
		return nil, ErrRedeemCodeUsed
	}

	// 验证兑换码类型的前置条件。邀请码属于注册流程，不能通过普通兑换接口使用。
	switch redeemCode.Type {
	case RedeemTypeBalance, RedeemTypeConcurrency:
	case RedeemTypePaymentBalance:
		if rateLimitPolicy != paymentFulfillmentRedeem {
			return nil, ErrRedeemCodeUsed
		}
	case RedeemTypeSubscription:
		if redeemCode.GroupID == nil {
			return nil, infraerrors.BadRequest("REDEEM_CODE_INVALID", "invalid subscription redeem code: missing group_id")
		}
	case RedeemTypeSubsiteBonus:
		if redeemCode.SubsiteID == nil || *redeemCode.SubsiteID <= 0 {
			return nil, ErrRedeemCodeSubsiteMismatch
		}
		if redeemCode.Value <= 0 {
			return nil, infraerrors.BadRequest("REDEEM_CODE_INVALID", "invalid bonus redeem code: value must be positive")
		}
		if s.subsiteBonusRepo == nil {
			return nil, ErrServiceUnavailable
		}
	default:
		return nil, unsupportedRedeemTypeError(redeemCode.Type)
	}

	// 使用数据库事务保证兑换码标记与权益发放的原子性
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin transaction: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// 将事务放入 context，使 repository 方法能够使用同一事务
	txCtx := dbent.NewTxContext(ctx, tx)

	// 卡密兑换前在事务内加用户行 FOR NO KEY UPDATE 复核实时 subsite_id，
	// 既与超管批量迁移/回滚（users FOR UPDATE）严格串行，又避免并发兑换同用户两张余额码时
	// 从 FOR SHARE 升级 UPDATE users 触发 PG 死锁。
	if redeemCode.SubsiteID != nil && *redeemCode.SubsiteID > 0 {
		liveSubsiteID, subErr := loadLiveUserSubsiteIDForRedeemTx(ctx, s.entClient, tx, userID, user)
		if subErr != nil {
			return nil, fmt.Errorf("verify live subsite membership for redeem: %w", subErr)
		}
		if liveSubsiteID == nil || *liveSubsiteID != *redeemCode.SubsiteID {
			return nil, ErrRedeemCodeSubsiteMismatch
		}
	} else if rateLimitPolicy == enforceRedeemRateLimit {
		liveSubsiteID, subErr := loadLiveUserSubsiteIDForRedeemTx(ctx, s.entClient, tx, userID, user)
		if subErr != nil {
			return nil, fmt.Errorf("verify live subsite membership for redeem: %w", subErr)
		}
		if liveSubsiteID != nil && *liveSubsiteID > 0 {
			return nil, ErrRedeemCodeSubsiteMismatch
		}
	}

	// 【关键】先标记兑换码为已使用，确保并发安全
	// 利用数据库乐观锁（WHERE status = 'unused'）保证原子性
	if err := s.redeemRepo.Use(txCtx, redeemCode.ID, userID); err != nil {
		if errors.Is(err, ErrRedeemCodeNotFound) || errors.Is(err, ErrRedeemCodeUsed) {
			return nil, ErrRedeemCodeUsed
		}
		return nil, fmt.Errorf("mark code as used: %w", err)
	}

	// 执行兑换逻辑（兑换码已被锁定，此时可安全操作）
	// debtApplied 记录本次到账里被用来抵扣历史欠款的部分：这部分不进可用余额，
	// 也不产生实时余额增量。
	var debtApplied float64
	var newSubsiteBonusBalance *float64
	switch redeemCode.Type {
	case RedeemTypeBalance, RedeemTypePaymentBalance:
		amount := redeemCode.Value
		if amount < 0 {
			if s.redeemUserRepo == nil {
				return nil, errors.New("user repository does not support atomic redeem balance adjustments")
			}
			if err := s.redeemUserRepo.ApplyRedeemBalanceAdjustment(txCtx, userID, amount); err != nil {
				return nil, fmt.Errorf("update user balance: %w", err)
			}
		} else {
			// 充值到账先抵扣历史欠款（清零前的负余额），与入账同一事务：
			// 抵扣失败则整笔回滚，不会出现「到账了但欠款没扣」。
			// 欠款台账只落掩码：库里没有明文之后，source_id 不能再是卡密本体，
			// 否则「卡密哈希化」被这张财务表整体绕过。
			applied, err := payDownUserDebt(txCtx, s.entClient, userID, amount, DebtClawbackSourceRedeemCode, redeemCode.MaskedCode())
			if err != nil {
				return nil, fmt.Errorf("collect user debt: %w", err)
			}
			debtApplied = applied
			if credited := amount - applied; credited > 0 {
				if err := s.userRepo.UpdateBalance(txCtx, userID, credited); err != nil {
					return nil, fmt.Errorf("update user balance: %w", err)
				}
			}
		}

	case RedeemTypeConcurrency:
		delta := int(redeemCode.Value)
		if delta < 0 {
			if s.redeemUserRepo == nil {
				return nil, errors.New("user repository does not support atomic redeem concurrency adjustments")
			}
			if err := s.redeemUserRepo.ApplyRedeemConcurrencyAdjustment(txCtx, userID, delta); err != nil {
				return nil, fmt.Errorf("update user concurrency: %w", err)
			}
		} else if err := s.userRepo.UpdateConcurrency(txCtx, userID, delta); err != nil {
			return nil, fmt.Errorf("update user concurrency: %w", err)
		}

	case RedeemTypeSubscription:
		validityDays := redeemCode.ValidityDays
		if validityDays < 0 {
			// 负数天数：缩短订阅，减到 0 则取消订阅
			// 订阅备注同样只写掩码，避免明文卡密被抄进订阅表。
			if err := s.reduceOrCancelSubscription(txCtx, userID, *redeemCode.GroupID, -validityDays, redeemCode.MaskedCode()); err != nil {
				return nil, fmt.Errorf("reduce or cancel subscription: %w", err)
			}
		} else {
			if validityDays == 0 {
				validityDays = 30
			}
			_, _, err := s.subscriptionService.AssignOrExtendSubscription(txCtx, &AssignSubscriptionInput{
				UserID:       userID,
				GroupID:      *redeemCode.GroupID,
				ValidityDays: validityDays,
				AssignedBy:   0, // 系统分配
				Notes:        fmt.Sprintf("通过兑换码 %s 兑换", redeemCode.MaskedCode()),
			})
			if err != nil {
				return nil, fmt.Errorf("assign or extend subscription: %w", err)
			}
		}

	case RedeemTypeSubsiteBonus:
		bonusAmt := decimal.NewFromFloat(redeemCode.Value).Truncate(8)
		creditRes, creditErr := s.subsiteBonusRepo.CreditFromRedeemAtomic(txCtx, SubsiteBonusCreditInput{
			SubsiteID:    *redeemCode.SubsiteID,
			UserID:       userID,
			Amount:       bonusAmt,
			RedeemCodeID: redeemCode.ID,
			Remark:       redeemCode.Notes,
		})
		if creditErr != nil {
			return nil, fmt.Errorf("credit subsite bonus wallet: %w", creditErr)
		}
		if creditRes != nil {
			bal, _ := creditRes.BalanceAfter.Float64()
			newSubsiteBonusBalance = &bal
		}

	default:
		return nil, unsupportedRedeemTypeError(redeemCode.Type)
	}

	// 提交事务
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit transaction: %w", err)
	}
	if isBalanceRedeemType(redeemCode.Type) && redeemCode.Value != 0 {
		syncCommittedLiveBalanceAdjustment(
			s.billingCacheService,
			userID,
			fmt.Sprintf("redeem:%d:user:%d", redeemCode.ID, userID),
			redeemCode.Value-debtApplied,
		)
	}

	// 事务提交成功后失效缓存
	s.invalidateRedeemCaches(ctx, userID, redeemCode)

	// 余额类正数兑换码触发邀请返利（best-effort，失败不影响兑换结果）。
	// 严禁分站自发卡密（subsite_id != nil）、分站用户（user.SubsiteID != nil）或分站域名上下文
	// 经由兑换码触发邀请返利，避免分站之间或站长与下级互相使用兑换码套利刷返利。
	isSubsiteUser := user != nil && user.SubsiteID != nil && *user.SubsiteID > 0
	membershipUnknown := false
	if !isSubsiteUser && user == nil && s.userRepo != nil &&
		redeemCode.Type == RedeemTypeBalance && redeemCode.Value > 0 && redeemCode.SubsiteID == nil && reqSubsiteID == 0 {
		fetchedUser, fetchErr := s.userRepo.GetByID(ctx, userID)
		if fetchErr != nil || fetchedUser == nil {
			membershipUnknown = true
		} else if fetchedUser.SubsiteID != nil && *fetchedUser.SubsiteID > 0 {
			isSubsiteUser = true
		}
	}
	if redeemCode.Type == RedeemTypeBalance && redeemCode.Value > 0 && redeemCode.SubsiteID == nil && reqSubsiteID == 0 && !isSubsiteUser && !membershipUnknown {
		s.tryAccrueAffiliateRebateForRedeem(ctx, userID, redeemCode.Value)
	} else if redeemCode.Type == RedeemTypeBalance && redeemCode.Value > 0 && redeemCode.SubsiteID != nil && *redeemCode.SubsiteID > 0 {
		// Option A: Balance-funded subsite balance redeem codes in hybrid mode accrue
		// pure platform-funded baseline invite rebate to the subsite owner subject to
		// all 3 anti-arbitrage locks (funding_source == 'balance', no upstream inviter,
		// owner external cash net cap, and Channel B clawback reversal).
		s.tryAccrueSubsiteOwnerOfflineRebateForRedeem(ctx, *redeemCode.SubsiteID, userID, redeemCode)
	}

	// 重新获取更新后的兑换码
	redeemCode, err = s.redeemRepo.GetByID(ctx, redeemCode.ID)
	if err != nil {
		return nil, fmt.Errorf("get updated redeem code: %w", err)
	}

	// 回填本次兑换提交后的权威余额/并发，避免前端紧接着轮询 /auth/me 命中 5s 进程缓存而展示旧值。
	if redeemCode.Type == RedeemTypeSubsiteBonus {
		redeemCode.NewSubsiteBonusBalance = newSubsiteBonusBalance
		redeemCode.NewBalance = nil
	} else if s.userRepo != nil && (isBalanceRedeemType(redeemCode.Type) || redeemCode.Type == RedeemTypeConcurrency) {
		if refreshedUser, uErr := s.userRepo.GetByID(ctx, userID); uErr == nil && refreshedUser != nil {
			if isBalanceRedeemType(redeemCode.Type) {
				bal := refreshedUser.Balance
				redeemCode.NewBalance = &bal
			} else if redeemCode.Type == RedeemTypeConcurrency {
				conc := refreshedUser.Concurrency
				redeemCode.NewConcurrency = &conc
			}
		}
	}

	return redeemCode, nil
}

// invalidateRedeemCaches 失效兑换相关的缓存
func (s *RedeemService) invalidateRedeemCaches(ctx context.Context, userID int64, redeemCode *RedeemCode) {
	switch redeemCode.Type {
	case RedeemTypeBalance, RedeemTypePaymentBalance:
		if s.authCacheInvalidator != nil {
			s.authCacheInvalidator.InvalidateAuthCacheByUserID(ctx, userID)
		}
	case RedeemTypeConcurrency:
		if s.authCacheInvalidator != nil {
			s.authCacheInvalidator.InvalidateAuthCacheByUserID(ctx, userID)
		}
		if s.billingCacheService == nil {
			return
		}
	case RedeemTypeSubsiteBonus:
		if s.authCacheInvalidator != nil {
			s.authCacheInvalidator.InvalidateAuthCacheByUserID(ctx, userID)
		}
		if s.billingCacheService != nil && redeemCode.SubsiteID != nil && *redeemCode.SubsiteID > 0 {
			_ = s.billingCacheService.InvalidateSubsiteBonusBalance(ctx, *redeemCode.SubsiteID, userID)
		}
	case RedeemTypeSubscription:
		if s.authCacheInvalidator != nil {
			s.authCacheInvalidator.InvalidateAuthCacheByUserID(ctx, userID)
		}
		if s.billingCacheService == nil {
			return
		}
		if redeemCode.GroupID != nil {
			groupID := *redeemCode.GroupID
			go func() {
				cacheCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
				defer cancel()
				_ = s.billingCacheService.InvalidateSubscription(cacheCtx, userID, groupID)
			}()
		}
	}
}

func isBalanceRedeemType(codeType string) bool {
	return codeType == RedeemTypeBalance || codeType == RedeemTypePaymentBalance
}

func (s *RedeemService) tryAccrueAffiliateRebateForRedeem(ctx context.Context, userID int64, amount float64) {
	if ctx.Value(ctxKeySkipRedeemAffiliate{}) != nil {
		return
	}
	if s.affiliateService == nil {
		return
	}
	if !s.affiliateService.IsEnabled(ctx) {
		return
	}
	rebate, err := s.affiliateService.AccrueInviteRebate(ctx, userID, amount)
	if err != nil {
		logger.LegacyPrintf("service.redeem", "[Redeem] affiliate rebate failed for user %d amount %.2f: %v", userID, amount, err)
		return
	}
	if rebate > 0 {
		logger.LegacyPrintf("service.redeem", "[Redeem] affiliate rebate accrued %.8f for inviter of user %d", rebate, userID)
	}
}

// ParseSubsiteRedeemCodeFundingSource parses the structured funding source tag
// written by IssueSubsiteRedeemCodesAtomic ("subsite:<id>:fund:<balance|commission>:<ref>").
// Returns ("", false) fail-closed for missing, mismatched, or legacy unrecognized tags.
func ParseSubsiteRedeemCodeFundingSource(subsiteID int64, sourceRef string) (string, bool) {
	if subsiteID <= 0 {
		return "", false
	}
	ref := strings.TrimSpace(sourceRef)
	balPrefix := fmt.Sprintf("subsite:%d:fund:balance:", subsiteID)
	if strings.HasPrefix(ref, balPrefix) && strings.TrimSpace(strings.TrimPrefix(ref, balPrefix)) != "" {
		return "balance", true
	}
	commPrefix := fmt.Sprintf("subsite:%d:fund:commission:", subsiteID)
	if strings.HasPrefix(ref, commPrefix) && strings.TrimSpace(strings.TrimPrefix(ref, commPrefix)) != "" {
		return "commission", true
	}
	return "", false
}

func (s *RedeemService) tryAccrueSubsiteOwnerOfflineRebateForRedeem(ctx context.Context, subsiteID, userID int64, redeemCode *RedeemCode) {
	if ctx.Value(ctxKeySkipRedeemAffiliate{}) != nil || redeemCode == nil || redeemCode.ID <= 0 {
		return
	}
	if s.affiliateService == nil || !s.affiliateService.IsEnabled(ctx) {
		return
	}
	fundingSource, ok := ParseSubsiteRedeemCodeFundingSource(subsiteID, redeemCode.SourceRef)
	if !ok || fundingSource != "balance" {
		return
	}
	res, err := s.affiliateService.AccrueSubsiteOwnerOfflineRebate(ctx, SubsiteOwnerOfflineRebateInput{
		SubsiteID:     subsiteID,
		TargetUserID:  userID,
		FundingSource: fundingSource,
		SourceType:    SubsiteOwnerRebateSourceRedeemCode,
		SourceRefID:   strconv.FormatInt(redeemCode.ID, 10),
		Principal:     decimal.NewFromFloat(redeemCode.Value).Truncate(8),
	})
	if err != nil {
		logger.LegacyPrintf("service.redeem", "[Redeem] subsite owner offline rebate failed for subsite %d user %d code %d: %v", subsiteID, userID, redeemCode.ID, err)
		return
	}
	if res.Applied && res.RebateAmount > 0 {
		logger.LegacyPrintf("service.redeem", "[Redeem] subsite owner offline rebate accrued %.8f (principal %.8f) for subsite %d user %d code %d", res.RebateAmount, res.RebatedPrincipal, subsiteID, userID, redeemCode.ID)
	}
}

// GetByID 根据ID获取兑换码
func (s *RedeemService) GetByID(ctx context.Context, id int64) (*RedeemCode, error) {
	code, err := s.redeemRepo.GetByID(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("get redeem code: %w", err)
	}
	return code, nil
}

// GetByCode 根据Code获取兑换码
func (s *RedeemService) GetByCode(ctx context.Context, code string) (*RedeemCode, error) {
	redeemCode, err := s.redeemRepo.GetByCode(ctx, code)
	if err != nil {
		return nil, fmt.Errorf("get redeem code: %w", err)
	}
	return redeemCode, nil
}

// List 获取兑换码列表（管理员功能）
func (s *RedeemService) List(ctx context.Context, params pagination.PaginationParams) ([]RedeemCode, *pagination.PaginationResult, error) {
	codes, pagination, err := s.redeemRepo.List(ctx, params)
	if err != nil {
		return nil, nil, fmt.Errorf("list redeem codes: %w", err)
	}
	return codes, pagination, nil
}

// Delete 删除兑换码（管理员功能）
func (s *RedeemService) Delete(ctx context.Context, id int64) error {
	// 检查兑换码是否存在
	code, err := s.redeemRepo.GetByID(ctx, id)
	if err != nil {
		return fmt.Errorf("get redeem code: %w", err)
	}

	// 不允许删除已使用的兑换码
	if code.IsUsed() {
		return ErrRedeemCodeDeleteUsed
	}

	if err := s.redeemRepo.Delete(ctx, id); err != nil {
		return fmt.Errorf("delete redeem code: %w", err)
	}

	return nil
}

// GetStats 获取兑换码统计信息
func (s *RedeemService) GetStats(ctx context.Context) (map[string]any, error) {
	// TODO: 实现统计逻辑
	// 统计未使用、已使用的兑换码数量
	// 统计总面值等

	stats := map[string]any{
		"total_codes":  0,
		"unused_codes": 0,
		"used_codes":   0,
		"total_value":  0.0,
	}

	return stats, nil
}

// GetUserHistory 获取用户的兑换历史
func (s *RedeemService) GetUserHistory(ctx context.Context, userID int64, limit int) ([]RedeemCode, error) {
	codes, err := s.redeemRepo.ListByUser(ctx, userID, limit)
	if err != nil {
		return nil, fmt.Errorf("get user redeem history: %w", err)
	}
	return codes, nil
}

// reduceOrCancelSubscription 缩短订阅天数，剩余天数 <= 0 时取消订阅
func (s *RedeemService) reduceOrCancelSubscription(ctx context.Context, userID, groupID int64, reduceDays int, code string) error {
	sub, err := s.subscriptionService.userSubRepo.GetByUserIDAndGroupID(ctx, userID, groupID)
	if err != nil {
		return ErrSubscriptionNotFound
	}

	now := time.Now()
	remaining := int(sub.ExpiresAt.Sub(now).Hours() / 24)
	if remaining < 0 {
		remaining = 0
	}

	notes := fmt.Sprintf("通过兑换码 %s 退款扣减 %d 天", code, reduceDays)

	if remaining <= reduceDays {
		// 剩余天数不足，直接取消订阅
		if err := s.subscriptionService.userSubRepo.UpdateStatus(ctx, sub.ID, SubscriptionStatusExpired); err != nil {
			return fmt.Errorf("cancel subscription: %w", err)
		}
		// 设置过期时间为当前时间
		if err := s.subscriptionService.userSubRepo.ExtendExpiry(ctx, sub.ID, now); err != nil {
			return fmt.Errorf("set subscription expiry: %w", err)
		}
	} else {
		// 缩短天数
		newExpiresAt := sub.ExpiresAt.AddDate(0, 0, -reduceDays)
		if err := s.subscriptionService.userSubRepo.ExtendExpiry(ctx, sub.ID, newExpiresAt); err != nil {
			return fmt.Errorf("reduce subscription: %w", err)
		}
	}

	// 追加备注
	newNotes := sub.Notes
	if newNotes != "" {
		newNotes += "\n"
	}
	newNotes += notes
	if err := s.subscriptionService.userSubRepo.UpdateNotes(ctx, sub.ID, newNotes); err != nil {
		return fmt.Errorf("update subscription notes: %w", err)
	}

	// 失效缓存
	s.subscriptionService.InvalidateSubCache(userID, groupID)

	return nil
}

// GetUserHistoryPaginated returns all redemption types for the authenticated user.
func (s *RedeemService) GetUserHistoryPaginated(ctx context.Context, userID int64, params pagination.PaginationParams) ([]RedeemCode, *pagination.PaginationResult, error) {
	return s.GetUserHistoryPaginatedWithType(ctx, userID, params, "")
}

// GetUserHistoryPaginatedWithType returns paginated redemption history for the authenticated user,
// optionally filtered by a validated codeType.
func (s *RedeemService) GetUserHistoryPaginatedWithType(ctx context.Context, userID int64, params pagination.PaginationParams, codeType string) ([]RedeemCode, *pagination.PaginationResult, error) {
	return s.redeemRepo.ListByUserPaginated(ctx, userID, params, strings.TrimSpace(codeType))
}
