package service

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	dbent "github.com/Wei-Shaw/sub2api/ent"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/shopspring/decimal"
)

func (s *adminServiceImpl) applySettledBalanceRefunds(ctx context.Context, users []User) {
	if s == nil || s.entClient == nil || len(users) == 0 {
		return
	}
	userIDs := make([]int64, 0, len(users))
	for i := range users {
		if users[i].ID > 0 {
			userIDs = append(userIDs, users[i].ID)
		}
	}
	if len(userIDs) == 0 {
		return
	}
	refundedByUser, err := QuerySettledBalanceRefundTotalsByUserIDs(ctx, s.entClient, userIDs)
	if err != nil {
		logger.LegacyPrintf("service.admin", "failed to load settled balance refunds in batch: err=%v", err)
		return
	}
	for i := range users {
		refundedDec, ok := refundedByUser[users[i].ID]
		if !ok || !refundedDec.IsPositive() {
			continue
		}
		net, refundedOut := NetRechargedAmount(users[i].TotalRecharged, refundedDec)
		users[i].TotalRecharged = net
		users[i].RefundedAmount = refundedOut
	}
}

func (s *adminServiceImpl) settledBalanceRefundForUser(ctx context.Context, userID int64) decimal.Decimal {
	if s == nil || s.entClient == nil || userID <= 0 {
		return decimal.Zero
	}
	refundedByUser, err := QuerySettledBalanceRefundTotalsByUserIDs(ctx, s.entClient, []int64{userID})
	if err != nil {
		logger.LegacyPrintf("service.admin", "failed to load settled balance refunds: user_id=%d err=%v", userID, err)
		return decimal.Zero
	}
	return refundedByUser[userID]
}

func (s *adminServiceImpl) applySettledBalanceRefundToUser(ctx context.Context, user *User) {
	if user == nil || user.ID <= 0 {
		return
	}
	if refundedDec := s.settledBalanceRefundForUser(ctx, user.ID); refundedDec.IsPositive() {
		net, refundedOut := NetRechargedAmount(user.TotalRecharged, refundedDec)
		user.TotalRecharged = net
		user.RefundedAmount = refundedOut
	}
}

// User management implementations
func (s *adminServiceImpl) ListUsers(ctx context.Context, page, pageSize int, filters UserListFilters, sortBy, sortOrder string) ([]User, int64, error) {
	params := pagination.PaginationParams{Page: page, PageSize: pageSize, SortBy: sortBy, SortOrder: sortOrder}
	users, result, err := s.userRepo.ListWithFilters(ctx, params, filters)
	if err != nil {
		return nil, 0, err
	}
	includeLastUsedAt := filters.IncludeLastUsedAt == nil || *filters.IncludeLastUsedAt
	if includeLastUsedAt && len(users) > 0 {
		userIDs := make([]int64, 0, len(users))
		for i := range users {
			userIDs = append(userIDs, users[i].ID)
		}
		lastUsedByUserID, latestErr := s.userRepo.GetLatestUsedAtByUserIDs(ctx, userIDs)
		if latestErr != nil {
			logger.LegacyPrintf("service.admin", "failed to load user last_used_at in batch: err=%v", latestErr)
		} else {
			for i := range users {
				users[i].LastUsedAt = lastUsedByUserID[users[i].ID]
			}
		}
	}
	// 批量加载用户专属分组倍率
	if s.userGroupRateRepo != nil && len(users) > 0 {
		if batchRepo, ok := s.userGroupRateRepo.(userGroupRateBatchReader); ok {
			userIDs := make([]int64, 0, len(users))
			for i := range users {
				userIDs = append(userIDs, users[i].ID)
			}
			ratesByUser, err := batchRepo.GetByUserIDs(ctx, userIDs)
			if err != nil {
				logger.LegacyPrintf("service.admin", "failed to load user group rates in batch: err=%v", err)
				s.loadUserGroupRatesOneByOne(ctx, users)
			} else {
				for i := range users {
					if rates, ok := ratesByUser[users[i].ID]; ok {
						users[i].GroupRates = rates
					}
				}
			}
		} else {
			s.loadUserGroupRatesOneByOne(ctx, users)
		}
	}
	s.applySettledBalanceRefunds(ctx, users)
	return users, result.Total, nil
}

func (s *adminServiceImpl) loadUserGroupRatesOneByOne(ctx context.Context, users []User) {
	if s.userGroupRateRepo == nil {
		return
	}
	for i := range users {
		rates, err := s.userGroupRateRepo.GetByUserID(ctx, users[i].ID)
		if err != nil {
			logger.LegacyPrintf("service.admin", "failed to load user group rates: user_id=%d err=%v", users[i].ID, err)
			continue
		}
		users[i].GroupRates = rates
	}
}

func (s *adminServiceImpl) GetUser(ctx context.Context, id int64) (*User, error) {
	user, err := s.userRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	lastUsedAt, latestErr := s.userRepo.GetLatestUsedAtByUserID(ctx, id)
	if latestErr != nil {
		logger.LegacyPrintf("service.admin", "failed to load user last_used_at: user_id=%d err=%v", id, latestErr)
	} else {
		user.LastUsedAt = lastUsedAt
	}
	// 加载用户专属分组倍率
	if s.userGroupRateRepo != nil {
		rates, err := s.userGroupRateRepo.GetByUserID(ctx, id)
		if err != nil {
			logger.LegacyPrintf("service.admin", "failed to load user group rates: user_id=%d err=%v", id, err)
		} else {
			user.GroupRates = rates
		}
	}
	s.applySettledBalanceRefundToUser(ctx, user)
	return user, nil
}

func (s *adminServiceImpl) GetUserIncludeDeleted(ctx context.Context, id int64) (*User, error) {
	user, err := s.userRepo.GetByIDIncludeDeleted(ctx, id)
	if err != nil {
		return nil, err
	}
	s.applySettledBalanceRefundToUser(ctx, user)
	return user, nil
}

// normalizeUserRole 校验并归一化角色输入。
// 空字符串返回 fallback(未提供时的默认角色);非法值返回错误。
func normalizeUserRole(role, fallback string) (string, error) {
	if role == "" {
		return fallback, nil
	}
	if role != RoleAdmin && role != RoleUser {
		return "", fmt.Errorf("invalid role: %q (must be %s or %s)", role, RoleAdmin, RoleUser)
	}
	return role, nil
}

func (s *adminServiceImpl) CreateUser(ctx context.Context, input *CreateUserInput) (*User, error) {
	if err := validateUserSchedulingLimits(&input.Concurrency, &input.RPMLimit); err != nil {
		return nil, err
	}
	// 建号不允许直接写余额：余额变更必须走 UpdateUserBalance（step-up + 余额流水），
	// 否则一个可绕过 step-up 的建号接口就能凭空增加可用余额且不留任何流水。
	// 显式 0 仍允许（用于覆盖系统默认初始余额），不产生金额。
	if input.Balance != nil && *input.Balance != 0 {
		return nil, infraerrors.BadRequest("INVALID_INPUT", "建号不写余额，请用余额调整接口")
	}
	balance := 0.0
	if input.Balance != nil {
		balance = *input.Balance
	} else if s.settingService != nil {
		balance = s.settingService.GetDefaultBalance(ctx)
	}

	// 角色可由管理员在创建时指定(admin/user);未提供时默认 user。
	role, err := normalizeUserRole(input.Role, RoleUser)
	if err != nil {
		return nil, err
	}

	username, err := sanitizeUsernameInput(input.Username, "")
	if err != nil {
		return nil, err
	}
	if username != "" {
		if err := ValidateUsername(username); err != nil {
			return nil, err
		}
	}

	user := &User{
		Email:         input.Email,
		Username:      username,
		Notes:         input.Notes,
		Role:          role,
		Balance:       balance,
		Concurrency:   input.Concurrency,
		RPMLimit:      input.RPMLimit,
		Status:        StatusActive,
		AllowedGroups: input.AllowedGroups,

		RestrictPublicGroups: input.RestrictPublicGroups,
	}
	if err := user.SetPassword(input.Password); err != nil {
		return nil, err
	}
	if err := s.userRepo.Create(ctx, user); err != nil {
		return nil, err
	}
	// 创建管理员属权限敏感操作，落审计日志（含操作者），便于事后追溯。
	if user.Role == RoleAdmin {
		logger.LegacyPrintf("service.admin", "audit: admin user created actor_admin_id=%d target_user_id=%d",
			input.ActorAdminID, user.ID)
	}
	s.assignDefaultSubscriptions(ctx, user.ID)
	s.assignDefaultPlatformQuotas(ctx, user)
	return user, nil
}

func (s *adminServiceImpl) assignDefaultPlatformQuotas(ctx context.Context, user *User) {
	if user == nil || user.Role != RoleUser || s.settingService == nil || s.userPlatformQuotaRepo == nil {
		return
	}
	quotas, err := s.settingService.GetDefaultPlatformQuotas(ctx)
	if err != nil {
		logger.LegacyPrintf("service.admin", "failed to load default platform quotas: user_id=%d err=%v", user.ID, err)
		return
	}
	if err := snapshotUserPlatformQuotaDefaults(ctx, s.userPlatformQuotaRepo, user.ID, quotas); err != nil {
		logger.LegacyPrintf("service.admin", "failed to snapshot default platform quotas: user_id=%d err=%v (fail-open)", user.ID, err)
	}
}

// ensureNotLastAdmin 降级管理员前确认系统中仍存在其他管理员，防止零 admin 锁死。
// 注：读取与写入之间存在竞态窗口，极端并发下仍可能双双降级；作为后台低频操作
// 的兜底保护足够，彻底防护需依赖数据库层约束。
func (s *adminServiceImpl) ensureNotLastAdmin(ctx context.Context) error {
	noExtra := false
	_, result, err := s.userRepo.ListWithFilters(ctx,
		pagination.PaginationParams{Page: 1, PageSize: 1},
		UserListFilters{
			Role:                 RoleAdmin,
			IncludeSubscriptions: &noExtra,
			IncludeAllowedGroups: &noExtra,
			IncludeLastUsedAt:    &noExtra,
		},
	)
	if err != nil {
		return fmt.Errorf("count admin users: %w", err)
	}
	if result == nil || result.Total <= 1 {
		return errors.New("cannot demote the last admin user")
	}
	return nil
}

func (s *adminServiceImpl) assignDefaultSubscriptions(ctx context.Context, userID int64) {
	if s.settingService == nil || s.defaultSubAssigner == nil || userID <= 0 {
		return
	}
	items := s.settingService.GetDefaultSubscriptions(ctx)
	for _, item := range items {
		if _, _, err := s.defaultSubAssigner.AssignOrExtendSubscription(ctx, &AssignSubscriptionInput{
			UserID:       userID,
			GroupID:      item.GroupID,
			ValidityDays: item.ValidityDays,
			Notes:        "auto assigned by default user subscriptions setting",
		}); err != nil {
			logger.LegacyPrintf("service.admin", "failed to assign default subscription: user_id=%d group_id=%d err=%v", userID, item.GroupID, err)
		}
	}
}

func (s *adminServiceImpl) UpdateUser(ctx context.Context, id int64, input *UpdateUserInput) (*User, error) {
	if err := RequireConfiguredPoolOwner(ctx, id); err != nil {
		return nil, err
	}
	if err := validateUserSchedulingLimits(input.Concurrency, input.RPMLimit); err != nil {
		return nil, err
	}
	// 校验用户专属分组倍率：必须 > 0（nil 合法，表示清除专属倍率）
	if input.GroupRates != nil {
		for groupID, rate := range input.GroupRates {
			if rate != nil && *rate <= 0 {
				return nil, fmt.Errorf("rate_multiplier must be > 0 (group_id=%d)", groupID)
			}
		}
	}

	user, err := s.userRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}

	// Protect admin users: cannot disable admin accounts
	if user.Role == "admin" && input.Status == "disabled" {
		return nil, errors.New("cannot disable admin user")
	}

	oldConcurrency := user.Concurrency
	oldStatus := user.Status
	oldRole := user.Role
	oldRPMLimit := user.RPMLimit
	oldAllowedGroups := append([]int64(nil), user.AllowedGroups...)

	// fields 与下面的 input.X 判空条件一一对应：管理员没提交的列不写回，
	// 避免这份快照回滚并发的扣费、状态变更或批量限额调整。
	var fields UserUpdateFields

	if input.Email != "" {
		user.Email = input.Email
		fields.Email = true
	}
	if input.Password != "" {
		if err := user.SetPassword(input.Password); err != nil {
			return nil, err
		}
		fields.PasswordHash = true
	}

	if input.Username != nil {
		// 与用户侧同口径：管理员也不能写入标记字符或超长用户名，入库前先统一清洗。
		username, err := sanitizeUsernameInput(*input.Username, user.Username)
		if err != nil {
			return nil, err
		}
		if username != "" {
			if err := ValidateUsername(username); err != nil {
				return nil, err
			}
		}
		user.Username = username
		fields.Username = true
	}
	if input.Notes != nil {
		user.Notes = *input.Notes
		fields.Notes = true
	}

	if input.Status != "" {
		user.Status = input.Status
		fields.Status = true
	}

	// 角色变更(admin/user);空字符串表示不修改。
	if input.Role != "" {
		role, err := normalizeUserRole(input.Role, user.Role)
		if err != nil {
			return nil, err
		}
		// 防锁死保护：不允许降级系统中最后一个管理员（自我降级已在 handler 层拦截，
		// 此处兜底覆盖跨管理员互降导致零 admin 的场景）。
		if user.Role == RoleAdmin && role == RoleUser {
			if !input.TotpDemotionApproved {
				return nil, infraerrors.Forbidden("STEP_UP_REQUIRED", "This operation requires recent two-factor verification")
			}
			if err := s.ensureNotLastAdmin(ctx); err != nil {
				return nil, err
			}
		}
		user.Role = role
		fields.Role = true
		fields.ExpectedRole = oldRole
	}

	if input.Concurrency != nil {
		user.Concurrency = *input.Concurrency
		fields.Concurrency = true
	}

	if input.RPMLimit != nil {
		user.RPMLimit = *input.RPMLimit
		fields.RPMLimit = true
	}

	if input.AllowedGroups != nil {
		user.AllowedGroups = *input.AllowedGroups
		fields.AllowedGroups = true
	}

	oldRestrictPublicGroups := user.RestrictPublicGroups
	if input.RestrictPublicGroups != nil {
		user.RestrictPublicGroups = *input.RestrictPublicGroups
		fields.RestrictPublicGroups = true
	}

	if err := s.userRepo.Update(ctx, user, fields); err != nil {
		return nil, err
	}

	// 角色变更属权限敏感操作，落审计日志（含操作者），便于事后追溯。
	if user.Role != oldRole {
		logger.LegacyPrintf("service.admin", "audit: user role changed actor_admin_id=%d target_user_id=%d old_role=%s new_role=%s",
			input.ActorAdminID, user.ID, oldRole, user.Role)
	}

	// 同步用户专属分组倍率
	if input.GroupRates != nil && s.userGroupRateRepo != nil {
		if err := s.userGroupRateRepo.SyncUserGroupRates(ctx, user.ID, input.GroupRates); err != nil {
			logger.LegacyPrintf("service.admin", "failed to sync user group rates: user_id=%d err=%v", user.ID, err)
		} else if s.subsiteService != nil {
			// Owner personal discounted rates act as subsite wholesale floor; broadcast invalidation cluster-wide.
			s.subsiteService.InvalidateCaches(ctx)
		}
	}

	allowedGroupsChanged := !sameInt64Set(user.AllowedGroups, oldAllowedGroups)
	if s.authCacheInvalidator != nil {
		// RPMLimit 直接参与 billing_cache_service.checkRPM 的三级级联，
		// allowed_groups 参与 API Key 专属分组授权判断；不失效缓存会让修改在一个 L2 TTL 内失去效果。
		if user.Concurrency != oldConcurrency || user.Status != oldStatus || user.Role != oldRole || user.RPMLimit != oldRPMLimit || user.RestrictPublicGroups != oldRestrictPublicGroups || allowedGroupsChanged {
			s.authCacheInvalidator.InvalidateAuthCacheByUserID(ctx, user.ID)
		}
	}
	if fields.AllowedGroups && s.subsiteService != nil {
		// Reconcile every distributable exclusive group the owner no longer holds
		// directly against persisted user_allowed_groups rather than diffing the
		// pre-write snapshot, preventing concurrent updates from escaping revocation.
		revokedUsers, revokeErr := s.subsiteService.RevokeUnauthorizedExclusiveGroupsForOwner(ctx, user.ID, nil)
		if revokeErr != nil {
			logger.LegacyPrintf("service.admin", "failed to sync subsite exclusive groups for owner: owner_user_id=%d err=%v", user.ID, revokeErr)
		} else if s.authCacheInvalidator != nil {
			for _, uid := range revokedUsers {
				s.authCacheInvalidator.InvalidateAuthCacheByUserID(ctx, uid)
			}
		}
		if addedGroupIDs := addedInt64IDs(oldAllowedGroups, user.AllowedGroups); len(addedGroupIDs) > 0 {
			s.subsiteService.TriggerAutoSyncForOwnerExclusiveGrant(ctx, user.ID, addedGroupIDs, "UpdateUser")
		}
	}

	s.applySettledBalanceRefundToUser(ctx, user)

	concurrencyDiff := user.Concurrency - oldConcurrency
	if concurrencyDiff != 0 {
		code, err := GenerateRedeemCode()
		if err != nil {
			logger.LegacyPrintf("service.admin", "failed to generate adjustment redeem code: %v", err)
			return user, nil
		}
		adjustmentRecord := &RedeemCode{
			Code:   code,
			Type:   AdjustmentTypeAdminConcurrency,
			Value:  float64(concurrencyDiff),
			Status: StatusUsed,
			UsedBy: &user.ID,
		}
		now := time.Now()
		adjustmentRecord.UsedAt = &now
		if err := s.redeemCodeRepo.Create(ctx, adjustmentRecord); err != nil {
			logger.LegacyPrintf("service.admin", "failed to create concurrency adjustment redeem code: %v", err)
		}
	}

	return user, nil
}

func sameInt64Set(a, b []int64) bool {
	if len(a) != len(b) {
		return false
	}
	if len(a) == 0 {
		return true
	}
	counts := make(map[int64]int, len(a))
	for _, v := range a {
		counts[v]++
	}
	for _, v := range b {
		if counts[v] == 0 {
			return false
		}
		counts[v]--
	}
	return true
}

func addedInt64IDs(before, after []int64) []int64 {
	if len(after) == 0 {
		return nil
	}
	existing := make(map[int64]struct{}, len(before))
	for _, id := range before {
		if id > 0 {
			existing[id] = struct{}{}
		}
	}
	seen := make(map[int64]struct{}, len(after))
	added := make([]int64, 0)
	for _, id := range after {
		if id <= 0 {
			continue
		}
		if _, had := existing[id]; had {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		added = append(added, id)
	}
	return added
}

func (s *adminServiceImpl) DeleteUser(ctx context.Context, id int64) error {
	if err := RequireConfiguredPoolOwner(ctx, id); err != nil {
		return err
	}
	// Protect admin users: cannot delete admin accounts
	user, err := s.userRepo.GetByID(ctx, id)
	if err != nil {
		return err
	}
	if user.Role == "admin" {
		return errors.New("cannot delete admin user")
	}

	if s.teamRepo != nil {
		if checker, ok := s.teamRepo.(interface {
			HasActiveOrFundedOwnedTeams(context.Context, int64) (bool, error)
		}); ok {
			ownsTeam, checkErr := checker.HasActiveOrFundedOwnedTeams(ctx, id)
			if checkErr != nil {
				return checkErr
			}
			if ownsTeam {
				return infraerrors.Conflict("USER_OWNS_TEAMS", "cannot delete user while they still own active teams; dissolve or transfer ownership first")
			}
		}
	}

	apiKeys, err := s.listUserAPIKeysForDeletion(ctx, id)
	if err != nil {
		return err
	}

	if s.entClient != nil {
		tx, err := s.entClient.Tx(ctx)
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()

		opCtx := dbent.NewTxContext(ctx, tx)
		if err := s.deleteUserWithAPIKeys(opCtx, id, apiKeys); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	} else {
		if err := s.deleteUserWithAPIKeys(ctx, id, apiKeys); err != nil {
			return err
		}
	}

	if s.authCacheInvalidator != nil {
		// 这里拿到的行已经没有明文，必须按 KeyHash 失效；随后再按用户兜底批量清。
		for i := range apiKeys {
			s.authCacheInvalidator.InvalidateAuthCacheForAPIKey(ctx, &apiKeys[i])
		}
		s.authCacheInvalidator.InvalidateAuthCacheByUserID(ctx, id)
	}
	return nil
}

func (s *adminServiceImpl) listUserAPIKeysForDeletion(ctx context.Context, userID int64) ([]APIKey, error) {
	if s.apiKeyRepo == nil {
		return nil, nil
	}

	if allLister, ok := s.apiKeyRepo.(interface {
		ListAllOwnedKeysForDeletion(context.Context, int64) ([]APIKey, error)
	}); ok {
		keys, err := allLister.ListAllOwnedKeysForDeletion(ctx, userID)
		if err != nil {
			return nil, fmt.Errorf("list user api keys for deletion: %w", err)
		}
		return keys, nil
	}

	const pageSize = 1000
	keys := make([]APIKey, 0)
	for page := 1; ; page++ {
		batch, result, err := s.apiKeyRepo.ListByUserID(ctx, userID, pagination.PaginationParams{
			Page:      page,
			PageSize:  pageSize,
			SortBy:    "id",
			SortOrder: pagination.SortOrderAsc,
		}, APIKeyListFilters{})
		if err != nil {
			return nil, fmt.Errorf("list user api keys: %w", err)
		}
		keys = append(keys, batch...)
		if len(batch) == 0 || len(batch) < pageSize || result == nil || int64(len(keys)) >= result.Total {
			break
		}
	}
	return keys, nil
}

func (s *adminServiceImpl) deleteUserWithAPIKeys(ctx context.Context, userID int64, apiKeys []APIKey) error {
	if s.apiKeyRepo != nil {
		for _, key := range apiKeys {
			if key.ID <= 0 {
				continue
			}
			if err := s.apiKeyRepo.DeleteWithAudit(ctx, key.ID); err != nil {
				logger.LegacyPrintf("service.admin", "delete user api key failed: user_id=%d api_key_id=%d err=%v", userID, key.ID, err)
				return fmt.Errorf("delete user api key %d: %w", key.ID, err)
			}
		}
	}

	if err := s.userRepo.Delete(ctx, userID); err != nil {
		logger.LegacyPrintf("service.admin", "delete user failed: user_id=%d err=%v", userID, err)
		return err
	}
	return nil
}

func (s *adminServiceImpl) BatchUpdateConcurrency(ctx context.Context, userIDs []int64, value int, mode string) (int, error) {
	// Negative deltas remain valid in add mode; absolute limits must be non-negative.
	if mode == "set" {
		if err := validateUserSchedulingLimits(&value, nil); err != nil {
			return 0, err
		}
	}
	cleaned := make([]int64, 0, len(userIDs))
	for _, uid := range userIDs {
		if uid > 0 {
			cleaned = append(cleaned, uid)
		}
	}
	if len(cleaned) == 0 {
		return 0, nil
	}

	var affected int
	var err error
	switch mode {
	case "set":
		affected, err = s.userRepo.BatchSetConcurrency(ctx, cleaned, value)
	case "add":
		affected, err = s.userRepo.BatchAddConcurrency(ctx, cleaned, value)
	default:
		return 0, errors.New("invalid mode: must be 'set' or 'add'")
	}
	if err != nil {
		return 0, err
	}

	if s.authCacheInvalidator != nil {
		for _, uid := range cleaned {
			s.authCacheInvalidator.InvalidateAuthCacheByUserID(ctx, uid)
		}
	}
	return affected, nil
}

func (s *adminServiceImpl) BatchUpdateLimits(ctx context.Context, userIDs []int64, concurrency, rpmLimit *int) (int, error) {
	if err := validateUserSchedulingLimits(concurrency, rpmLimit); err != nil {
		return 0, err
	}
	if concurrency == nil && rpmLimit == nil {
		return 0, fmt.Errorf("at least one of concurrency or rpm_limit is required")
	}

	cleaned := make([]int64, 0, len(userIDs))
	seen := make(map[int64]struct{}, len(userIDs))
	for _, userID := range userIDs {
		if userID <= 0 {
			continue
		}
		if _, ok := seen[userID]; ok {
			continue
		}
		seen[userID] = struct{}{}
		cleaned = append(cleaned, userID)
	}
	if len(cleaned) == 0 {
		return 0, nil
	}

	affected, err := s.userRepo.BatchUpdateLimits(ctx, cleaned, concurrency, rpmLimit)
	if err != nil {
		return 0, err
	}
	if s.authCacheInvalidator != nil {
		for _, userID := range cleaned {
			s.authCacheInvalidator.InvalidateAuthCacheByUserID(ctx, userID)
		}
	}
	return affected, nil
}

func (s *adminServiceImpl) UpdateUserBalance(ctx context.Context, userID int64, balance float64, operation string, notes string) (result *User, retErr error) {
	if operation != "set" && operation != "add" && operation != "subtract" {
		return nil, fmt.Errorf("unsupported balance operation: %q", operation)
	}
	if s.entClient == nil {
		return nil, errors.New("balance adjustment transaction is unavailable")
	}
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return nil, fmt.Errorf("begin balance adjustment transaction: %w", err)
	}
	committed := false
	defer func() {
		if committed {
			return
		}
		if rollbackErr := tx.Rollback(); rollbackErr != nil && !errors.Is(rollbackErr, sql.ErrTxDone) {
			retErr = errors.Join(retErr, fmt.Errorf("rollback balance adjustment: %w", rollbackErr))
		}
	}()
	txCtx := dbent.NewTxContext(ctx, tx)
	user, err := s.userRepo.GetByID(txCtx, userID)
	if err != nil {
		return nil, err
	}

	// 管理员「加余额」视同充值：同一事务里先抵扣历史欠款，只有剩余部分进可用余额。
	// set/subtract 不是充值，不触发抵扣。
	var debtApplied float64
	if operation == "add" && balance > 0 {
		applied, clawbackErr := payDownUserDebt(txCtx, s.entClient, userID, balance, DebtClawbackSourceAdminAdjust, notes)
		if clawbackErr != nil {
			return nil, fmt.Errorf("collect user debt: %w", clawbackErr)
		}
		debtApplied = applied
	}

	// 余额调整必须走原子接口：先读后整行写回会把并发的计费扣款覆盖掉。
	var (
		change    BalanceChange
		adjustErr error
	)
	switch operation {
	case "set":
		change, adjustErr = s.userRepo.SetBalance(txCtx, userID, balance)
	case "add":
		if credited := balance - debtApplied; credited == 0 {
			// 全额抵扣欠款，余额不变；AdjustBalance(0) 在负余额用户上会误报，直接跳过。
			change = BalanceChange{Old: user.Balance, New: user.Balance}
		} else {
			change, adjustErr = s.userRepo.AdjustBalance(txCtx, userID, credited)
		}
	case "subtract":
		change, adjustErr = s.userRepo.AdjustBalance(txCtx, userID, -balance)
	}
	if errors.Is(adjustErr, ErrBalanceNegative) {
		return nil, fmt.Errorf("balance cannot be negative, current balance: %.2f, requested operation would result in: %.2f", change.Old, change.New)
	}
	if adjustErr != nil {
		return nil, adjustErr
	}
	balanceDiff := roundTo(change.New-change.Old, 8)
	user.Balance = change.New

	var adjustmentRecord *RedeemCode
	if balanceDiff != 0 {
		code, err := GenerateRedeemCode()
		if err != nil {
			return nil, fmt.Errorf("generate balance adjustment source record: %w", err)
		}

		adjustmentRecord = &RedeemCode{
			Code:   code,
			Type:   AdjustmentTypeAdminBalance,
			Value:  balanceDiff,
			Status: StatusUsed,
			UsedBy: &user.ID,
			Notes:  notes,
		}
		now := time.Now()
		adjustmentRecord.UsedAt = &now

		if s.redeemCodeRepo == nil {
			return nil, errors.New("balance adjustment source repository is unavailable")
		}
		if err := s.redeemCodeRepo.Create(txCtx, adjustmentRecord); err != nil {
			return nil, fmt.Errorf("create balance adjustment source record: %w", err)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit balance adjustment and source record: %w", err)
	}
	committed = true

	var adjustmentID int64
	if adjustmentRecord != nil {
		adjustmentID = adjustmentRecord.ID
	}

	postCtx, cancelPost := detachPaymentMoneyContext(ctx, paymentMoneyContextTimeout)
	defer cancelPost()

	if balanceDiff != 0 {
		syncCommittedLiveBalanceAdjustment(
			s.billingCacheService,
			userID,
			newLiveBalanceAdjustmentEventID("admin-balance"),
			balanceDiff,
		)
		if s.authCacheInvalidator != nil {
			s.authCacheInvalidator.InvalidateAuthCacheByUserID(postCtx, userID)
		}
	}
	// 账实一致口径：仅对实际净增加余额 balanceDiff > 0（含 add 与 set 上调，自动排除 100% 抵债
	// balanceDiff == 0 与抵债部分）计提返利；任何 balanceDiff < 0（subtract、set 下调、负 add）
	// 均在独立 detached money context 下执行 Path 1 邀请返利回扣与 Path 2 分站长超限离线返利回扣。
	if (operation == "add" || operation == "set") && balanceDiff > 0 {
		s.tryAccrueAffiliateRebateForAdminRecharge(postCtx, userID, operation, balanceDiff, adjustmentID)
	} else if balanceDiff < 0 {
		s.tryReverseAffiliateRebateForAdminBalance(postCtx, userID, -balanceDiff, adjustmentID)
		if ownerBalDeducted := s.tryReconcileSubsiteOwnerOfflineRebateForAdminBalance(postCtx, userID, adjustmentID); ownerBalDeducted > 0 {
			preReconcileBalance := change.New
			if s.userRepo != nil {
				if refreshed, refreshErr := s.userRepo.GetByID(postCtx, userID); refreshErr == nil && refreshed != nil && refreshed.Balance != preReconcileBalance {
					user.Balance = refreshed.Balance
				} else {
					user.Balance = roundTo(preReconcileBalance-ownerBalDeducted, 8)
				}
			} else {
				user.Balance = roundTo(preReconcileBalance-ownerBalDeducted, 8)
			}
		}
	}
	s.applySettledBalanceRefundToUser(postCtx, user)

	return user, nil
}

func (s *adminServiceImpl) recordAdminBalanceAffiliateFailureAudit(ctx context.Context, orderID, action string, detail map[string]any) {
	if s == nil || s.entClient == nil || strings.TrimSpace(orderID) == "" || strings.TrimSpace(action) == "" {
		return
	}
	auditCtx, cancel := detachPaymentMoneyContext(ctx, liveBalanceAdjustmentTimeout)
	defer cancel()
	detailBytes, _ := json.Marshal(detail)
	nowExpr := paymentAuditCurrentTimestampExpr(s.entClient)
	query := fmt.Sprintf(`
INSERT INTO payment_audit_logs (order_id, action, detail, operator, created_at)
VALUES ($1, $2, $3, 'system', %s)
ON CONFLICT (order_id, action) DO UPDATE SET detail = EXCLUDED.detail`, nowExpr)
	if _, err := s.entClient.ExecContext(auditCtx, query, orderID, action, string(detailBytes)); err != nil {
		logger.LegacyPrintf("service.admin", "failed to write admin balance affiliate failure audit: order_id=%s action=%s err=%v", orderID, action, err)
	}
}

func (s *adminServiceImpl) tryAccrueAffiliateRebateForAdminRecharge(ctx context.Context, userID int64, operation string, amount float64, adjustmentID int64) {
	if (operation != "add" && operation != "set") || amount <= 0 || s.settingService == nil || s.affiliateService == nil {
		return
	}
	if !s.settingService.IsAffiliateAdminRechargeEnabled(ctx) {
		return
	}

	if adminAccruer, ok := s.affiliateService.(adminBalanceAffiliateAccruer); ok {
		detail, err := adminAccruer.AccrueInviteRebateForAdminBalance(ctx, userID, amount, adjustmentID)
		if err != nil {
			logger.LegacyPrintf("service.admin", "affiliate rebate failed for admin recharge: user_id=%d adjustment_id=%d amount=%.8f err=%v", userID, adjustmentID, amount, err)
			orderID := FormatAdminBalanceRebateSourceRef(adjustmentID)
			if orderID == "" {
				orderID = fmt.Sprintf("admin_balance:user:%d", userID)
			}
			s.recordAdminBalanceAffiliateFailureAudit(ctx, orderID, AdminBalanceRebateAuditActionFailed, map[string]any{
				"user_id":       userID,
				"adjustment_id": adjustmentID,
				"operation":     operation,
				"amount":        amount,
				"error":         err.Error(),
			})
			return
		}
		if detail.TotalAccrued > 0 {
			logger.LegacyPrintf("service.admin", "affiliate rebate accrued for admin recharge: user_id=%d adjustment_id=%d amount=%.8f rebate=%.8f", userID, adjustmentID, amount, detail.TotalAccrued)
		}
		return
	}

	rebate, err := s.affiliateService.AccrueInviteRebate(ctx, userID, amount)
	if err != nil {
		logger.LegacyPrintf("service.admin", "affiliate rebate failed for admin recharge: user_id=%d amount=%.8f err=%v", userID, amount, err)
		return
	}
	if rebate > 0 {
		logger.LegacyPrintf("service.admin", "affiliate rebate accrued for admin recharge: user_id=%d amount=%.8f rebate=%.8f", userID, amount, rebate)
	}
}

func (s *adminServiceImpl) tryReverseAffiliateRebateForAdminBalance(ctx context.Context, userID int64, clawbackPrincipal float64, adjustmentID int64) {
	if clawbackPrincipal <= 0 || s.affiliateService == nil {
		return
	}
	reverser, ok := s.affiliateService.(adminBalanceAffiliateReverser)
	if !ok {
		return
	}
	detail, err := reverser.ReverseInviteRebateForAdminBalance(ctx, userID, clawbackPrincipal, adjustmentID)
	if err != nil {
		logger.LegacyPrintf("service.admin", "affiliate rebate reversal failed for admin balance deduction: user_id=%d adjustment_id=%d principal=%.8f err=%v", userID, adjustmentID, clawbackPrincipal, err)
		orderID := FormatAdminBalanceRebateRevokeRef(adjustmentID)
		if orderID == "" {
			orderID = fmt.Sprintf("admin_balance_revoke:user:%d", userID)
		}
		s.recordAdminBalanceAffiliateFailureAudit(ctx, orderID, AdminBalanceRebateAuditActionReversalFailed, map[string]any{
			"user_id":            userID,
			"adjustment_id":      adjustmentID,
			"clawback_principal": clawbackPrincipal,
			"error":              err.Error(),
		})
		return
	}
	if detail.TotalReversed > 0 {
		logger.LegacyPrintf("service.admin", "affiliate rebate reversed for admin balance deduction: user_id=%d inviter_id=%d adjustment_id=%d principal=%.8f reversed=%.8f balance_deducted=%.8f", userID, detail.InviterID, adjustmentID, clawbackPrincipal, detail.TotalReversed, detail.BalanceDeducted)
	}
}

func (s *adminServiceImpl) tryReconcileSubsiteOwnerOfflineRebateForAdminBalance(ctx context.Context, ownerUserID int64, adjustmentID int64) float64 {
	if ownerUserID <= 0 || s.affiliateService == nil {
		return 0
	}
	reconciler, ok := s.affiliateService.(adminBalanceOwnerOfflineRebateReconciler)
	if !ok {
		return 0
	}
	detail, err := reconciler.ReconcileSubsiteOwnerOfflineRebateForAdminBalance(ctx, ownerUserID, adjustmentID)
	if err != nil {
		logger.LegacyPrintf("service.admin", "subsite owner offline rebate reconciliation failed for admin balance deduction: owner_user_id=%d adjustment_id=%d err=%v", ownerUserID, adjustmentID, err)
		orderID := FormatAdminBalanceOwnerRebateRevokeRef(adjustmentID)
		if orderID == "" {
			orderID = fmt.Sprintf("admin_balance_owner_revoke:user:%d", ownerUserID)
		}
		s.recordAdminBalanceAffiliateFailureAudit(ctx, orderID, AdminBalanceOwnerRebateAuditActionReversalFailed, map[string]any{
			"owner_user_id": ownerUserID,
			"adjustment_id": adjustmentID,
			"error":         err.Error(),
		})
		return 0
	}
	if detail.TotalReversed > 0 {
		logger.LegacyPrintf("service.admin", "subsite owner offline rebate reversed for admin balance deduction: owner_user_id=%d adjustment_id=%d excess_principal=%.8f reversed=%.8f balance_deducted=%.8f", ownerUserID, adjustmentID, detail.ExcessPrincipal, detail.TotalReversed, detail.BalanceDeducted)
	}
	return detail.BalanceDeducted
}

func (s *adminServiceImpl) GetUserAPIKeys(ctx context.Context, userID int64, page, pageSize int, sortBy, sortOrder string) ([]APIKey, int64, error) {
	params := pagination.PaginationParams{Page: page, PageSize: pageSize, SortBy: sortBy, SortOrder: sortOrder}
	keys, result, err := s.apiKeyRepo.ListByUserID(ctx, userID, params, APIKeyListFilters{})
	if err != nil {
		return nil, 0, err
	}
	return keys, result.Total, nil
}

func (s *adminServiceImpl) GetUserRPMStatus(ctx context.Context, userID int64) (*UserRPMStatus, error) {
	if s.userRPMCache == nil {
		return nil, ErrRPMStatusUnavailable
	}

	user, err := s.userRepo.GetByID(ctx, userID)
	if err != nil {
		return nil, err
	}

	userRPMUsed, err := s.userRPMCache.GetUserRPM(ctx, userID)
	if err != nil {
		logger.LegacyPrintf("service.admin", "failed to get user rpm: user_id=%d err=%v", userID, err)
	}

	keys, _, err := s.GetUserAPIKeys(ctx, userID, 1, 1000, "", "")
	if err != nil {
		return nil, err
	}

	groupIDSet := make(map[int64]struct{})
	for _, key := range keys {
		if key.GroupID != nil && *key.GroupID > 0 {
			groupIDSet[*key.GroupID] = struct{}{}
		}
	}

	groupIDs := make([]int64, 0, len(groupIDSet))
	for groupID := range groupIDSet {
		groupIDs = append(groupIDs, groupID)
	}
	sort.Slice(groupIDs, func(i, j int) bool { return groupIDs[i] < groupIDs[j] })

	var perGroup []UserGroupRPMStatus
	for _, groupID := range groupIDs {
		used, getErr := s.userRPMCache.GetUserGroupRPM(ctx, userID, groupID)
		if getErr != nil {
			logger.LegacyPrintf("service.admin", "failed to get user group rpm: user_id=%d group_id=%d err=%v", userID, groupID, getErr)
		}

		entry := UserGroupRPMStatus{
			GroupID: groupID,
			Used:    used,
		}

		if s.groupRepo != nil {
			if group, groupErr := s.groupRepo.GetByIDLite(ctx, groupID); groupErr == nil && group != nil {
				entry.GroupName = group.Name
				entry.Limit = group.RPMLimit
				entry.Source = "group"
			} else if groupErr != nil {
				logger.LegacyPrintf("service.admin", "failed to get group rpm status metadata: group_id=%d err=%v", groupID, groupErr)
			}
		}

		if s.userGroupRateRepo != nil {
			override, overrideErr := s.userGroupRateRepo.GetRPMOverrideByUserAndGroup(ctx, userID, groupID)
			if overrideErr != nil {
				logger.LegacyPrintf("service.admin", "failed to get rpm override: user_id=%d group_id=%d err=%v", userID, groupID, overrideErr)
			} else if override != nil {
				entry.Limit = *override
				entry.Source = "override"
			}
		}

		perGroup = append(perGroup, entry)
	}

	return &UserRPMStatus{
		UserRPMUsed:  userRPMUsed,
		UserRPMLimit: user.RPMLimit,
		PerGroup:     perGroup,
	}, nil
}

func (s *adminServiceImpl) GetUserUsageStats(ctx context.Context, userID int64, period string) (any, error) {
	// Return mock data for now
	return map[string]any{
		"period":          period,
		"total_requests":  0,
		"total_cost":      0.0,
		"total_tokens":    0,
		"avg_duration_ms": 0,
	}, nil
}

// GetUserBalanceHistory returns paginated balance/concurrency change records for a user
// along with net total recharged after deducting settled balance-order refunds.
func (s *adminServiceImpl) GetUserBalanceHistory(ctx context.Context, userID int64, page, pageSize int, codeType string) ([]RedeemCode, int64, float64, error) {
	codes, total, totalRecharged, _, err := s.GetUserBalanceHistoryWithRefund(ctx, userID, page, pageSize, codeType)
	return codes, total, totalRecharged, err
}

// GetUserBalanceHistoryWithRefund returns paginated balance/concurrency change records
// alongside both net total recharged and settled refunded amount for balance orders.
func (s *adminServiceImpl) GetUserBalanceHistoryWithRefund(ctx context.Context, userID int64, page, pageSize int, codeType string) ([]RedeemCode, int64, float64, float64, error) {
	params := pagination.PaginationParams{Page: page, PageSize: pageSize}
	var (
		codes               []RedeemCode
		total               int64
		grossTotalRecharged float64
		err                 error
	)
	switch codeType {
	case RedeemTypeAffiliateBalance:
		codes, total, err = s.listAffiliateBalanceHistory(ctx, userID, params)
		if err != nil {
			return nil, 0, 0, 0, err
		}
		grossTotalRecharged, err = s.redeemCodeRepo.SumPositiveBalanceByUser(ctx, userID)
		if err != nil {
			return nil, 0, 0, 0, err
		}
	case "":
		codes, total, grossTotalRecharged, err = s.getAllUserBalanceHistory(ctx, userID, params)
		if err != nil {
			return nil, 0, 0, 0, err
		}
	default:
		var result *pagination.PaginationResult
		codes, result, err = s.redeemCodeRepo.ListByUserPaginated(ctx, userID, params, codeType)
		if err != nil {
			return nil, 0, 0, 0, err
		}
		total = result.Total
		// Aggregate total recharged amount (only once, regardless of type filter)
		grossTotalRecharged, err = s.redeemCodeRepo.SumPositiveBalanceByUser(ctx, userID)
		if err != nil {
			return nil, 0, 0, 0, err
		}
	}

	refundedDec := s.settledBalanceRefundForUser(ctx, userID)
	netTotalRecharged, refundedAmount := NetRechargedAmount(grossTotalRecharged, refundedDec)
	return codes, total, netTotalRecharged, refundedAmount, nil
}

func (s *adminServiceImpl) getAllUserBalanceHistory(ctx context.Context, userID int64, params pagination.PaginationParams) ([]RedeemCode, int64, float64, error) {
	needed := params.Offset() + params.Limit()
	if needed < params.Limit() {
		needed = params.Limit()
	}

	redeemCodes, redeemTotal, err := s.listRedeemBalanceHistoryForMerge(ctx, userID, needed)
	if err != nil {
		return nil, 0, 0, err
	}
	affiliateCodes, affiliateTotal, err := s.listAffiliateBalanceHistoryForMerge(ctx, userID, needed)
	if err != nil {
		return nil, 0, 0, err
	}
	codes := mergeBalanceHistoryCodes(redeemCodes, affiliateCodes, params)

	totalRecharged, err := s.redeemCodeRepo.SumPositiveBalanceByUser(ctx, userID)
	if err != nil {
		return nil, 0, 0, err
	}
	return codes, redeemTotal + affiliateTotal, totalRecharged, nil
}

func (s *adminServiceImpl) listRedeemBalanceHistoryForMerge(ctx context.Context, userID int64, needed int) ([]RedeemCode, int64, error) {
	if needed <= 0 {
		return nil, 0, nil
	}

	var (
		out   []RedeemCode
		total int64
	)
	for page := 1; len(out) < needed; page++ {
		params := pagination.PaginationParams{Page: page, PageSize: 1000}
		codes, result, err := s.redeemCodeRepo.ListByUserPaginated(ctx, userID, params, "")
		if err != nil {
			return nil, 0, err
		}
		if result != nil {
			total = result.Total
		}
		out = append(out, codes...)
		if len(codes) < params.Limit() || int64(len(out)) >= total {
			break
		}
	}
	if len(out) > needed {
		out = out[:needed]
	}
	return out, total, nil
}

func (s *adminServiceImpl) listAffiliateBalanceHistoryForMerge(ctx context.Context, userID int64, needed int) ([]RedeemCode, int64, error) {
	if needed <= 0 {
		return nil, 0, nil
	}

	var (
		out   []RedeemCode
		total int64
	)
	for page := 1; len(out) < needed; page++ {
		params := pagination.PaginationParams{Page: page, PageSize: 1000}
		codes, currentTotal, err := s.listAffiliateBalanceHistory(ctx, userID, params)
		if err != nil {
			return nil, 0, err
		}
		total = currentTotal
		out = append(out, codes...)
		if len(codes) < params.Limit() || int64(len(out)) >= total {
			break
		}
	}
	if len(out) > needed {
		out = out[:needed]
	}
	return out, total, nil
}

func (s *adminServiceImpl) listAffiliateBalanceHistory(ctx context.Context, userID int64, params pagination.PaginationParams) ([]RedeemCode, int64, error) {
	if s == nil || s.entClient == nil || userID <= 0 {
		return nil, 0, nil
	}

	rows, err := s.entClient.QueryContext(ctx, `
SELECT id,
       amount::double precision,
       created_at
FROM user_affiliate_ledger
WHERE user_id = $1
  AND action = 'transfer'
ORDER BY created_at DESC, id DESC
OFFSET $2
LIMIT $3`, userID, params.Offset(), params.Limit())
	if err != nil {
		return nil, 0, err
	}
	defer func() { _ = rows.Close() }()

	codes := make([]RedeemCode, 0, params.Limit())
	for rows.Next() {
		var id int64
		var amount float64
		var createdAt time.Time
		if err := rows.Scan(&id, &amount, &createdAt); err != nil {
			return nil, 0, err
		}
		usedBy := userID
		usedAt := createdAt
		codes = append(codes, RedeemCode{
			ID:   -id,
			Code: fmt.Sprintf("AFF-%d", id),
			// 合成展示行：AFF-<id> 不是卡密凭据，只是让「余额历史」有一列可读
			// 标识，因此不参与掩码（掩码会把 AFF-123 变成 AFF-**** 反而更糊）。
			SyntheticCode: true,
			Type:          RedeemTypeAffiliateBalance,
			Value:         amount,
			Status:        StatusUsed,
			UsedBy:        &usedBy,
			UsedAt:        &usedAt,
			CreatedAt:     createdAt,
		})
	}
	if err := rows.Err(); err != nil {
		return nil, 0, err
	}

	total, err := countAffiliateBalanceHistory(ctx, s.entClient, userID)
	if err != nil {
		return nil, 0, err
	}
	return codes, total, nil
}

func countAffiliateBalanceHistory(ctx context.Context, client *dbent.Client, userID int64) (int64, error) {
	rows, err := client.QueryContext(ctx, `
SELECT COUNT(*)
FROM user_affiliate_ledger
WHERE user_id = $1
  AND action = 'transfer'`, userID)
	if err != nil {
		return 0, err
	}
	defer func() { _ = rows.Close() }()

	var total sql.NullInt64
	if rows.Next() {
		if err := rows.Scan(&total); err != nil {
			return 0, err
		}
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if !total.Valid {
		return 0, nil
	}
	return total.Int64, nil
}

func mergeBalanceHistoryCodes(redeemCodes, affiliateCodes []RedeemCode, params pagination.PaginationParams) []RedeemCode {
	combined := append(append([]RedeemCode{}, redeemCodes...), affiliateCodes...)
	sort.SliceStable(combined, func(i, j int) bool {
		return redeemCodeHistoryTime(combined[i]).After(redeemCodeHistoryTime(combined[j]))
	})
	offset := params.Offset()
	if offset >= len(combined) {
		return []RedeemCode{}
	}
	end := offset + params.Limit()
	if end > len(combined) {
		end = len(combined)
	}
	return combined[offset:end]
}

func redeemCodeHistoryTime(code RedeemCode) time.Time {
	if code.UsedAt != nil {
		return *code.UsedAt
	}
	return code.CreatedAt
}

func (s *adminServiceImpl) BindUserAuthIdentity(ctx context.Context, userID int64, input AdminBindAuthIdentityInput) (*AdminBoundAuthIdentity, error) {
	if err := RequireConfiguredPoolOwner(ctx, userID); err != nil {
		return nil, err
	}
	if userID <= 0 {
		return nil, infraerrors.BadRequest("INVALID_INPUT", "user_id must be greater than 0")
	}
	if s == nil || s.entClient == nil || s.userRepo == nil {
		return nil, infraerrors.InternalServer("ADMIN_AUTH_IDENTITY_BIND_UNAVAILABLE", "auth identity binding service is unavailable")
	}
	if _, err := s.userRepo.GetByID(ctx, userID); err != nil {
		return nil, err
	}

	providerType := normalizeAdminAuthIdentityProviderType(input.ProviderType)
	providerKey := strings.TrimSpace(input.ProviderKey)
	providerSubject := strings.TrimSpace(input.ProviderSubject)
	if providerType == "" {
		return nil, infraerrors.BadRequest("INVALID_INPUT", "provider_type must be one of email, linuxdo, oidc, wechat, or dingtalk")
	}
	if providerKey == "" || providerSubject == "" {
		return nil, infraerrors.BadRequest("INVALID_INPUT", "provider_type, provider_key, and provider_subject are required")
	}
	canonicalProviderKey := canonicalAdminAuthIdentityProviderKey(providerType, "", providerKey)
	compatibleProviderKeys := compatibleAdminAuthIdentityProviderKeys(providerType, providerKey)

	var issuer *string
	if input.Issuer != nil {
		trimmed := strings.TrimSpace(*input.Issuer)
		if trimmed != "" {
			issuer = &trimmed
		}
	}

	channelInput := normalizeAdminBindChannelInput(input.Channel)
	if input.Channel != nil && channelInput == nil {
		return nil, infraerrors.BadRequest("INVALID_INPUT", "channel, channel_app_id, and channel_subject are required when channel binding is provided")
	}

	verifiedAt := time.Now().UTC()
	tx, err := s.entClient.Tx(ctx)
	if err != nil {
		return nil, infraerrors.InternalServer("ADMIN_AUTH_IDENTITY_BIND_TX_FAILED", "failed to start auth identity bind transaction").WithCause(err)
	}
	defer func() { _ = tx.Rollback() }()

	txClient := tx.Client()
	identityRecords, err := ListAuthIdentitiesByProviderKeysAndSubject(
		ctx,
		txClient,
		providerType,
		compatibleProviderKeys,
		NewAuthIdentitySubjectMatch(providerType, providerSubject),
	)
	if err != nil {
		return nil, infraerrors.InternalServer("ADMIN_AUTH_IDENTITY_BIND_LOOKUP_FAILED", "failed to inspect auth identity ownership").WithCause(err)
	}
	if hasAdminAuthIdentityOwnershipConflict(identityRecords, userID) {
		return nil, infraerrors.Conflict("AUTH_IDENTITY_OWNERSHIP_CONFLICT", "auth identity already belongs to another user")
	}
	identity := selectOwnedAdminAuthIdentity(identityRecords, userID)

	if identity == nil {
		record := &AuthIdentity{
			UserID:       userID,
			ProviderType: providerType,
			ProviderKey:  canonicalProviderKey,
			VerifiedAt:   &verifiedAt,
			Issuer:       issuer,
		}
		ApplyAuthIdentitySubject(record, providerType, providerSubject)
		if input.Metadata != nil {
			record.Metadata = cloneAdminAuthIdentityMetadata(input.Metadata)
		}
		identity, err = CreateAuthIdentity(ctx, txClient, record)
		if err != nil {
			return nil, infraerrors.InternalServer("ADMIN_AUTH_IDENTITY_BIND_SAVE_FAILED", "failed to save auth identity").WithCause(err)
		}
	} else {
		keyCopy := canonicalProviderKey
		patch := AuthIdentityUpdate{
			VerifiedAt:  &verifiedAt,
			ProviderKey: &keyCopy,
			Issuer:      issuer,
		}
		if input.Metadata != nil {
			patch.SetMetadata = true
			patch.Metadata = cloneAdminAuthIdentityMetadata(input.Metadata)
		}
		identity, err = UpdateAuthIdentity(ctx, txClient, identity.ID, patch)
		if err != nil {
			return nil, infraerrors.InternalServer("ADMIN_AUTH_IDENTITY_BIND_SAVE_FAILED", "failed to save auth identity").WithCause(err)
		}
	}

	var channel *AuthIdentityChannel
	if channelInput != nil {
		channelRecords, err := ListAuthIdentityChannelsWithIdentity(
			ctx,
			txClient,
			providerType,
			compatibleProviderKeys,
			channelInput.Channel,
			channelInput.ChannelAppID,
			NewAuthChannelSubjectMatch(providerType, channelInput.ChannelSubject),
		)
		if err != nil {
			return nil, infraerrors.InternalServer("ADMIN_AUTH_IDENTITY_CHANNEL_LOOKUP_FAILED", "failed to inspect auth identity channel ownership").WithCause(err)
		}
		if hasAdminAuthIdentityChannelOwnershipConflict(channelRecords, userID) {
			return nil, infraerrors.Conflict("AUTH_IDENTITY_CHANNEL_OWNERSHIP_CONFLICT", "auth identity channel already belongs to another user")
		}
		channel = selectOwnedAdminAuthIdentityChannel(channelRecords, userID)
		if channel == nil {
			rec := &AuthIdentityChannel{
				IdentityID:   identity.ID,
				ProviderType: providerType,
				ProviderKey:  canonicalProviderKey,
				Channel:      channelInput.Channel,
				ChannelAppID: channelInput.ChannelAppID,
			}
			ApplyAuthChannelSubject(rec, providerType, channelInput.ChannelSubject)
			if channelInput.Metadata != nil {
				rec.Metadata = cloneAdminAuthIdentityMetadata(channelInput.Metadata)
			}
			channel, err = CreateAuthIdentityChannel(ctx, txClient, rec)
			if err != nil {
				return nil, infraerrors.InternalServer("ADMIN_AUTH_IDENTITY_CHANNEL_SAVE_FAILED", "failed to save auth identity channel").WithCause(err)
			}
		} else {
			identIDCopy := identity.ID
			keyCopy := canonicalProviderKey
			patch := AuthIdentityChannelUpdate{
				IdentityID:  &identIDCopy,
				ProviderKey: &keyCopy,
			}
			if channelInput.Metadata != nil {
				patch.SetMetadata = true
				patch.Metadata = cloneAdminAuthIdentityMetadata(channelInput.Metadata)
			}
			channel, err = UpdateAuthIdentityChannel(ctx, txClient, channel.ID, patch)
			if err != nil {
				return nil, infraerrors.InternalServer("ADMIN_AUTH_IDENTITY_CHANNEL_SAVE_FAILED", "failed to save auth identity channel").WithCause(err)
			}
		}
	}

	if err := tx.Commit(); err != nil {
		return nil, infraerrors.InternalServer("ADMIN_AUTH_IDENTITY_BIND_COMMIT_FAILED", "failed to commit auth identity bind").WithCause(err)
	}
	return buildAdminBoundAuthIdentity(identity, channel), nil
}

func compatibleAdminAuthIdentityProviderKeys(providerType, providerKey string) []string {
	providerType = strings.TrimSpace(strings.ToLower(providerType))
	providerKey = strings.TrimSpace(providerKey)
	if providerKey == "" {
		return []string{providerKey}
	}
	if providerType != "wechat" {
		return []string{providerKey}
	}

	keys := []string{providerKey}
	if !strings.EqualFold(providerKey, "wechat-main") {
		keys = append(keys, "wechat-main")
	}
	if !strings.EqualFold(providerKey, "wechat") {
		keys = append(keys, "wechat")
	}
	return keys
}

func canonicalAdminAuthIdentityProviderKey(providerType, existingKey, requestedKey string) string {
	providerType = strings.TrimSpace(strings.ToLower(providerType))
	existingKey = strings.TrimSpace(existingKey)
	requestedKey = strings.TrimSpace(requestedKey)
	if providerType != "wechat" {
		if requestedKey != "" {
			return requestedKey
		}
		return existingKey
	}
	if strings.EqualFold(existingKey, "wechat") || strings.EqualFold(existingKey, "wechat-main") || strings.EqualFold(requestedKey, "wechat-main") {
		return "wechat-main"
	}
	if requestedKey != "" {
		return requestedKey
	}
	return existingKey
}

func adminAuthIdentityProviderKeyRank(providerType, providerKey string) int {
	providerType = strings.TrimSpace(strings.ToLower(providerType))
	providerKey = strings.TrimSpace(providerKey)
	if providerType != "wechat" {
		return 0
	}
	switch {
	case strings.EqualFold(providerKey, "wechat-main"):
		return 0
	case strings.EqualFold(providerKey, "wechat"):
		return 2
	default:
		return 1
	}
}

func selectOwnedAdminAuthIdentity(records []*AuthIdentity, userID int64) *AuthIdentity {
	var selected *AuthIdentity
	for _, record := range records {
		if record.UserID != userID {
			continue
		}
		if selected == nil || adminAuthIdentityProviderKeyRank(record.ProviderType, record.ProviderKey) < adminAuthIdentityProviderKeyRank(selected.ProviderType, selected.ProviderKey) {
			selected = record
		}
	}
	return selected
}

func hasAdminAuthIdentityOwnershipConflict(records []*AuthIdentity, userID int64) bool {
	for _, record := range records {
		if record.UserID != userID {
			return true
		}
	}
	return false
}

func selectOwnedAdminAuthIdentityChannel(records []*AuthIdentityChannel, userID int64) *AuthIdentityChannel {
	var selected *AuthIdentityChannel
	for _, record := range records {
		if record.Identity == nil || record.Identity.UserID != userID {
			continue
		}
		if selected == nil || adminAuthIdentityProviderKeyRank(record.ProviderType, record.ProviderKey) < adminAuthIdentityProviderKeyRank(selected.ProviderType, selected.ProviderKey) {
			selected = record
		}
	}
	return selected
}

func hasAdminAuthIdentityChannelOwnershipConflict(records []*AuthIdentityChannel, userID int64) bool {
	for _, record := range records {
		if record.Identity != nil && record.Identity.UserID != userID {
			return true
		}
	}
	return false
}

func normalizeAdminBindChannelInput(input *AdminBindAuthIdentityChannelInput) *AdminBindAuthIdentityChannelInput {
	if input == nil {
		return nil
	}
	channel := &AdminBindAuthIdentityChannelInput{
		Channel:        strings.TrimSpace(input.Channel),
		ChannelAppID:   strings.TrimSpace(input.ChannelAppID),
		ChannelSubject: strings.TrimSpace(input.ChannelSubject),
		Metadata:       cloneAdminAuthIdentityMetadata(input.Metadata),
	}
	if channel.Channel == "" || channel.ChannelAppID == "" || channel.ChannelSubject == "" {
		return nil
	}
	return channel
}

func normalizeAdminAuthIdentityProviderType(input string) string {
	switch strings.ToLower(strings.TrimSpace(input)) {
	case "email":
		return "email"
	case "linuxdo":
		return "linuxdo"
	case "oidc":
		return "oidc"
	case "wechat":
		return "wechat"
	case "dingtalk":
		return "dingtalk"
	default:
		return ""
	}
}

func buildAdminBoundAuthIdentity(identity *AuthIdentity, channel *AuthIdentityChannel) *AdminBoundAuthIdentity {
	if identity == nil {
		return nil
	}
	result := &AdminBoundAuthIdentity{
		UserID:                identity.UserID,
		ProviderType:          strings.TrimSpace(identity.ProviderType),
		ProviderKey:           strings.TrimSpace(identity.ProviderKey),
		ProviderSubjectPrefix: strings.TrimSpace(derefString(identity.ProviderSubjectPrefix)),
		VerifiedAt:            identity.VerifiedAt,
		Issuer:                identity.Issuer,
		Metadata:              cloneAdminAuthIdentityMetadata(identity.Metadata),
		CreatedAt:             identity.CreatedAt,
		UpdatedAt:             identity.UpdatedAt,
	}
	// 只回显掩码：优先用落库前缀；过渡期未回填的行用明文现算前缀后再脱敏，
	// 完整 subject 永不出现在管理端响应里。
	if result.ProviderSubjectPrefix != "" {
		result.ProviderSubjectMasked = MaskAuthSubjectPrefix(result.ProviderSubjectPrefix)
	} else if plaintext := AuthSubjectPlaintext(identity.ProviderSubject); plaintext != "" {
		hashValue := HashAuthIdentitySubject(strings.TrimSpace(identity.ProviderType), plaintext)
		result.ProviderSubjectPrefix = AuthSubjectPrefixFromHash(hashValue)
		result.ProviderSubjectMasked = MaskAuthSubjectHash(hashValue)
	} else {
		result.ProviderSubjectMasked = MaskAuthSubjectPrefix("")
	}
	if channel != nil {
		channelResult := &AdminBoundAuthIdentityChannel{
			Channel:      strings.TrimSpace(channel.Channel),
			ChannelAppID: strings.TrimSpace(channel.ChannelAppID),
			Metadata:     cloneAdminAuthIdentityMetadata(channel.Metadata),
			CreatedAt:    channel.CreatedAt,
			UpdatedAt:    channel.UpdatedAt,
		}
		// channel_subject 同样已 keyed 哈希化：只回显前缀 + 掩码，完整值不出管理端。
		channelResult.ChannelSubjectPrefix = strings.TrimSpace(derefString(channel.ChannelSubjectPrefix))
		if channelResult.ChannelSubjectPrefix == "" {
			if plaintext := AuthSubjectPlaintext(channel.ChannelSubject); plaintext != "" {
				channelResult.ChannelSubjectPrefix = AuthSubjectPrefixFromHash(
					HashAuthChannelSubject(strings.TrimSpace(channel.ProviderType), plaintext))
			}
		}
		channelResult.ChannelSubjectMasked = MaskAuthSubjectPrefix(channelResult.ChannelSubjectPrefix)
		result.Channel = channelResult
	}
	return result
}

func cloneAdminAuthIdentityMetadata(input map[string]any) map[string]any {
	if input == nil {
		return nil
	}
	if len(input) == 0 {
		return map[string]any{}
	}
	// 管理端 DTO / 写库都只保留安全 metadata：subject 派生字段一律不落库、不回显。
	data, err := json.Marshal(SanitizeAuthIdentityMetadata(input))
	if err != nil {
		out := make(map[string]any, len(input))
		for key, value := range input {
			out[key] = value
		}
		return out
	}
	var out map[string]any
	if err := json.Unmarshal(data, &out); err != nil {
		out = make(map[string]any, len(input))
		for key, value := range input {
			out[key] = value
		}
	}
	return out
}

// Redeem code management implementations
func (s *adminServiceImpl) ListRedeemCodes(ctx context.Context, page, pageSize int, codeType, status, search string, sortBy, sortOrder string) ([]RedeemCode, int64, error) {
	params := pagination.PaginationParams{Page: page, PageSize: pageSize, SortBy: sortBy, SortOrder: sortOrder}
	codes, result, err := s.redeemCodeRepo.ListWithFilters(ctx, params, codeType, status, search)
	if err != nil {
		return nil, 0, err
	}
	return codes, result.Total, nil
}

func (s *adminServiceImpl) GetRedeemCode(ctx context.Context, id int64) (*RedeemCode, error) {
	return s.redeemCodeRepo.GetByID(ctx, id)
}

func (s *adminServiceImpl) GenerateRedeemCodes(ctx context.Context, input *GenerateRedeemCodesInput) ([]RedeemCode, error) {
	if input == nil || input.Count < 1 {
		return nil, errors.New("count must be greater than 0")
	}
	if input.Count > MaxRedeemCodesPerBatch {
		return nil, fmt.Errorf("cannot generate more than %d codes at once", MaxRedeemCodesPerBatch)
	}
	if input.ExpiresAt != nil && !input.ExpiresAt.After(time.Now()) {
		return nil, ErrRedeemCodeExpired
	}

	// 如果是订阅类型，验证必须有 GroupID
	if input.Type == RedeemTypeSubscription {
		if input.GroupID == nil {
			return nil, errors.New("group_id is required for subscription type")
		}
		// 验证分组存在且为订阅类型
		group, err := s.groupRepo.GetByID(ctx, *input.GroupID)
		if err != nil {
			return nil, fmt.Errorf("group not found: %w", err)
		}
		if !group.IsSubscriptionType() {
			return nil, errors.New("group must be subscription type")
		}
	}

	codes := make([]RedeemCode, 0, input.Count)
	for i := 0; i < input.Count; i++ {
		codeValue, err := GenerateRedeemCode()
		if err != nil {
			return nil, err
		}
		code := RedeemCode{
			Code:      codeValue,
			Type:      input.Type,
			Value:     input.Value,
			Status:    StatusUnused,
			ExpiresAt: input.ExpiresAt,
		}
		// 哈希在这里就补齐，而不是留给仓储：生成回执要带 code_prefix，且
		// 「库里只落哈希」这条不变量应当由服务层显式保证（仓储再兜一层）。
		code.EnsureCodeHash()
		// 订阅类型专用字段
		if input.Type == RedeemTypeSubscription {
			code.GroupID = input.GroupID
			code.ValidityDays = input.ValidityDays
			if code.ValidityDays <= 0 {
				code.ValidityDays = 30 // 默认30天
			}
		}
		codes = append(codes, code)
	}
	if err := s.redeemCodeRepo.CreateBatch(ctx, codes); err != nil {
		return nil, fmt.Errorf("create batch redeem codes: %w", err)
	}
	return codes, nil
}

func (s *adminServiceImpl) DeleteRedeemCode(ctx context.Context, id int64) error {
	// redeemCodeRepo.Delete atomically guards against deleting status='used' rows
	// (returning ErrRedeemCodeDeleteUsed) to preserve funding/redemption history.
	return s.redeemCodeRepo.Delete(ctx, id)
}

func (s *adminServiceImpl) BatchDeleteRedeemCodes(ctx context.Context, ids []int64) (int64, error) {
	var deleted int64
	for _, id := range ids {
		if err := s.DeleteRedeemCode(ctx, id); err == nil {
			deleted++
		}
	}
	return deleted, nil
}

func (s *adminServiceImpl) ExpireRedeemCode(ctx context.Context, id int64) (*RedeemCode, error) {
	code, err := s.redeemCodeRepo.GetByID(ctx, id)
	if err != nil {
		return nil, err
	}
	if code.IsUsed() || code.UsedBy != nil || code.UsedAt != nil {
		return nil, ErrRedeemCodeUsed
	}
	code.Status = StatusExpired
	if err := s.redeemCodeRepo.Update(ctx, code); err != nil {
		return nil, err
	}
	return code, nil
}
