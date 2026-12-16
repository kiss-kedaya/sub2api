package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service/announcement"
	"github.com/shopspring/decimal"
)

const subsiteMaxBatchIDs = 100

// SubsiteUsageUserOption is a tenant-scoped customer option for subsite usage filter dropdowns.
type SubsiteUsageUserOption struct {
	ID        int64      `json:"id"`
	Email     string     `json:"email"`
	Username  string     `json:"username,omitempty"`
	Deleted   bool       `json:"deleted"`
	DeletedAt *time.Time `json:"deleted_at,omitempty"`
}

// SubsiteUsageAPIKeyOption is a tenant-scoped API key option for subsite usage filter dropdowns.
type SubsiteUsageAPIKeyOption struct {
	ID        int64      `json:"id"`
	UserID    int64      `json:"user_id"`
	Name      string     `json:"name"`
	KeyPrefix string     `json:"key_prefix,omitempty"`
	Status    string     `json:"status,omitempty"`
	DeletedAt *time.Time `json:"deleted_at,omitempty"`
}

// SubsiteUsageGroupOption is a tenant-scoped group option for subsite usage filter dropdowns.
type SubsiteUsageGroupOption struct {
	ID             int64  `json:"id"`
	Name           string `json:"name"`
	Platform       string `json:"platform"`
	IsSelfOperated bool   `json:"is_self_operated"`
}

// SubsiteUsageFilterRepository provides SQL-backed tenant-scoped lookup and verification
// helpers for subsite customer usage filtering.
type SubsiteUsageFilterRepository interface {
	SearchSubsiteUsageUsers(ctx context.Context, subsiteID int64, keyword string, limit int) ([]SubsiteUsageUserOption, error)
	SearchSubsiteAPIKeys(ctx context.Context, subsiteID, userID, apiKeyID int64, keyword string, limit int) ([]SubsiteUsageAPIKeyOption, error)
	VerifySubsiteUserBelongs(ctx context.Context, subsiteID, userID int64) (bool, error)
	VerifySubsiteAPIKeyBelongs(ctx context.Context, subsiteID, apiKeyID int64) (bool, error)
}

// SubsiteBonusBalanceBatchReader batch-fetches bonus wallet balances for a set of users within a subsite.
type SubsiteBonusBalanceBatchReader interface {
	ListSubsiteBonusBalances(ctx context.Context, subsiteID int64, userIDs []int64) (map[int64]float64, error)
}

// SubsiteBatchTicketRepository atomically updates ticket statuses scoped to a subsite.
type SubsiteBatchTicketRepository interface {
	BatchUpdateSubsiteTicketStatus(ctx context.Context, subsiteID, ownerUserID int64, ids []int64, status string) (*SubsiteBatchUpdateResult, error)
}

// NormalizeSubsiteBatchIDs validates, bounds (1..maxCount), and deduplicates positive IDs preserving order.
func NormalizeSubsiteBatchIDs(ids []int64, maxCount int) ([]int64, error) {
	if maxCount <= 0 {
		maxCount = subsiteMaxBatchIDs
	}
	if len(ids) == 0 {
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "ids must not be empty")
	}
	if len(ids) > maxCount {
		return nil, infraerrors.BadRequest("INVALID_REQUEST", fmt.Sprintf("at most %d ids are allowed per batch", maxCount))
	}
	seen := make(map[int64]struct{}, len(ids))
	out := make([]int64, 0, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return nil, infraerrors.BadRequest("INVALID_REQUEST", "all ids must be positive integers")
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		out = append(out, id)
	}
	if len(out) == 0 {
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "ids must not be empty")
	}
	return out, nil
}

// --- R1: Subsite Usage Filter Helpers & Scope Verification ---

func parsePositiveSubsiteSearchID(raw string) (int64, bool) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return 0, false
	}
	s = strings.TrimPrefix(s, "#")
	if s == "" {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	id, err := strconv.ParseInt(s, 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}
	return id, true
}

func (s *SubsiteConsoleService) SearchOwnerUsageUsers(ctx context.Context, subsite *Subsite, keyword string, limit int) ([]SubsiteUsageUserOption, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	if limit <= 0 || limit > 30 {
		limit = 30
	}
	if usageRepo, ok := repo.(SubsiteUsageFilterRepository); ok {
		items, err := usageRepo.SearchSubsiteUsageUsers(ctx, subsite.ID, keyword, limit)
		if err != nil {
			return nil, err
		}
		for i := range items {
			if !items[i].Deleted && items[i].DeletedAt != nil {
				items[i].Deleted = true
			}
		}
		return items, nil
	}
	kw := strings.TrimSpace(keyword)
	users, _, err := repo.ListSubsiteUsers(ctx, subsite.ID, SubsiteUserFilter{
		Search:           kw,
		PaginationParams: pagination.PaginationParams{Page: 1, PageSize: limit},
	})
	if err != nil {
		return nil, err
	}
	out := make([]SubsiteUsageUserOption, 0, len(users))
	seen := make(map[int64]struct{}, len(users)+1)
	if parsedID, ok := parsePositiveSubsiteSearchID(kw); ok {
		var exact *SubsiteUsageUserOption
		for _, u := range users {
			if u.ID == parsedID {
				opt := SubsiteUsageUserOption{
					ID:       u.ID,
					Email:    u.Email,
					Username: u.Username,
					Deleted:  false,
				}
				exact = &opt
				break
			}
		}
		if exact == nil {
			u, getErr := repo.GetSubsiteUserByID(ctx, subsite.ID, parsedID)
			if getErr == nil && u != nil {
				opt := SubsiteUsageUserOption{
					ID:       u.ID,
					Email:    u.Email,
					Username: u.Username,
					Deleted:  false,
				}
				exact = &opt
			} else if getErr != nil && !errors.Is(getErr, ErrSubsiteUserNotMember) && !errors.Is(getErr, ErrUserNotFound) {
				return nil, getErr
			}
		}
		if exact != nil {
			out = append(out, *exact)
			seen[exact.ID] = struct{}{}
		}
	}
	for _, u := range users {
		if len(out) >= limit {
			break
		}
		if _, dup := seen[u.ID]; dup {
			continue
		}
		seen[u.ID] = struct{}{}
		out = append(out, SubsiteUsageUserOption{
			ID:       u.ID,
			Email:    u.Email,
			Username: u.Username,
			Deleted:  false,
		})
	}
	return out, nil
}

func (s *SubsiteConsoleService) SearchOwnerUsageAPIKeys(ctx context.Context, subsite *Subsite, userID, apiKeyID int64, keyword string, limit int) ([]SubsiteUsageAPIKeyOption, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	if limit <= 0 || limit > 30 {
		limit = 30
	}
	if usageRepo, ok := repo.(SubsiteUsageFilterRepository); ok {
		return usageRepo.SearchSubsiteAPIKeys(ctx, subsite.ID, userID, apiKeyID, keyword, limit)
	}
	if userID > 0 && s.apiKeyRepo != nil {
		if _, err := repo.GetSubsiteUserByID(ctx, subsite.ID, userID); err != nil {
			if errors.Is(err, ErrSubsiteUserNotMember) {
				return []SubsiteUsageAPIKeyOption{}, nil
			}
			return nil, err
		}
		keys, _, err := s.apiKeyRepo.ListByUserID(ctx, userID, pagination.PaginationParams{Page: 1, PageSize: limit}, APIKeyListFilters{Search: strings.TrimSpace(keyword)})
		if err != nil {
			return nil, err
		}
		out := make([]SubsiteUsageAPIKeyOption, 0, len(keys))
		for _, k := range keys {
			if apiKeyID > 0 && k.ID != apiKeyID {
				continue
			}
			out = append(out, SubsiteUsageAPIKeyOption{
				ID:        k.ID,
				UserID:    k.UserID,
				Name:      k.Name,
				KeyPrefix: k.DisplayPrefix(),
				Status:    k.Status,
			})
		}
		return out, nil
	}
	return []SubsiteUsageAPIKeyOption{}, nil
}

func (s *SubsiteConsoleService) ListOwnerUsageGroups(ctx context.Context, subsite *Subsite) ([]SubsiteUsageGroupOption, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	distGroups, err := s.listOwnerAuthorizedDistributableGroups(ctx, subsite)
	if err != nil {
		return nil, err
	}
	cfgs, err := repo.ListGroupConfigsBySubsiteID(ctx, subsite.ID)
	if err != nil {
		return nil, err
	}
	displayByGroup := make(map[int64]string, len(cfgs))
	for _, cfg := range cfgs {
		if name := strings.TrimSpace(cfg.DisplayName); name != "" {
			displayByGroup[cfg.GroupID] = name
		}
	}

	out := make([]SubsiteUsageGroupOption, 0, len(distGroups))
	seen := make(map[int64]struct{}, len(distGroups))
	for _, dg := range distGroups {
		name := dg.Name
		if custom, ok := displayByGroup[dg.ID]; ok && custom != "" {
			name = custom
		}
		seen[dg.ID] = struct{}{}
		out = append(out, SubsiteUsageGroupOption{
			ID:             dg.ID,
			Name:           name,
			Platform:       dg.Platform,
			IsSelfOperated: false,
		})
	}

	if scoped := s.scopedGroupRepo(); scoped != nil {
		selfGroups, _, err := scoped.ListBySubsiteID(ctx, subsite.ID, pagination.PaginationParams{Page: 1, PageSize: 500}, "", "", "")
		if err != nil {
			return nil, err
		}
		for _, sg := range selfGroups {
			if _, ok := seen[sg.ID]; ok {
				continue
			}
			seen[sg.ID] = struct{}{}
			out = append(out, SubsiteUsageGroupOption{
				ID:             sg.ID,
				Name:           sg.Name,
				Platform:       sg.Platform,
				IsSelfOperated: true,
			})
		}
	}
	return out, nil
}

func (s *SubsiteConsoleService) OwnerUsageGroupNameMap(ctx context.Context, subsite *Subsite) map[int64]string {
	out := make(map[int64]string)
	if s == nil || subsite == nil {
		return out
	}
	if groups, err := s.ListOwnerUsageGroups(ctx, subsite); err == nil {
		for _, g := range groups {
			if g.ID > 0 && strings.TrimSpace(g.Name) != "" {
				out[g.ID] = g.Name
			}
		}
	}
	if repo := s.repo(); repo != nil {
		if cfgs, err := repo.ListGroupConfigsBySubsiteID(ctx, subsite.ID); err == nil {
			for _, cfg := range cfgs {
				if cfg.GroupID > 0 && strings.TrimSpace(cfg.DisplayName) != "" {
					if _, exists := out[cfg.GroupID]; !exists {
						out[cfg.GroupID] = strings.TrimSpace(cfg.DisplayName)
					}
				}
			}
		}
	}
	return out
}

func (s *SubsiteConsoleService) ValidateOwnerUsageScopeFilters(ctx context.Context, subsite *Subsite, userID, apiKeyID, groupID int64) error {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return ErrServiceUnavailable
	}
	if userID > 0 {
		if usageRepo, ok := repo.(SubsiteUsageFilterRepository); ok {
			belongs, err := usageRepo.VerifySubsiteUserBelongs(ctx, subsite.ID, userID)
			if err != nil {
				return err
			}
			if !belongs {
				return ErrSubsiteUserNotMember
			}
		} else {
			if _, err := repo.GetSubsiteUserByID(ctx, subsite.ID, userID); err != nil {
				return ErrSubsiteUserNotMember
			}
		}
	}
	if apiKeyID > 0 {
		if usageRepo, ok := repo.(SubsiteUsageFilterRepository); ok {
			belongs, err := usageRepo.VerifySubsiteAPIKeyBelongs(ctx, subsite.ID, apiKeyID)
			if err != nil {
				return err
			}
			if !belongs {
				return ErrAPIKeyNotFound
			}
		} else if s.apiKeyRepo != nil {
			k, err := s.apiKeyRepo.GetByID(ctx, apiKeyID)
			if err != nil || k == nil {
				return ErrAPIKeyNotFound
			}
			if _, uErr := repo.GetSubsiteUserByID(ctx, subsite.ID, k.UserID); uErr != nil {
				return ErrAPIKeyNotFound
			}
		} else {
			return ErrAPIKeyNotFound
		}
	}
	if groupID > 0 {
		if grp, err := s.getOwnedSelfOperatedGroup(ctx, subsite.ID, groupID); err == nil && grp != nil {
			return nil
		}
		distGroups, err := s.listOwnerAuthorizedDistributableGroups(ctx, subsite)
		if err != nil {
			return err
		}
		for _, dg := range distGroups {
			if dg.ID == groupID {
				return nil
			}
		}
		if cfg, err := repo.GetGroupConfig(ctx, subsite.ID, groupID); err == nil && cfg != nil {
			return nil
		}
		return ErrGroupNotFound
	}
	return nil
}

// ValidateOwnerUsageAccountFilter verifies that accountID is a self-operated account owned by subsite.
// Fails closed with ErrAccountNotFound for any non-existent, main-site, or cross-subsite account
// to prevent cross-tenant enumeration.
func (s *SubsiteConsoleService) ValidateOwnerUsageAccountFilter(ctx context.Context, subsite *Subsite, accountID int64) error {
	if accountID <= 0 {
		return nil
	}
	if s == nil || subsite == nil || subsite.ID <= 0 {
		return ErrAccountNotFound
	}
	acc, err := s.getOwnedSelfOperatedAccount(ctx, subsite.ID, accountID)
	if err != nil || acc == nil || acc.SubsiteID == nil || *acc.SubsiteID != subsite.ID {
		return ErrAccountNotFound
	}
	return nil
}

// ListOwnerUserBonusBalances batch-reads bonus balances for a bounded set of subsite user IDs.
// Returns an empty map with zero DB queries when userIDs is empty.
func (s *SubsiteConsoleService) ListOwnerUserBonusBalances(ctx context.Context, subsite *Subsite, userIDs []int64) map[int64]float64 {
	if s == nil || subsite == nil || subsite.ID <= 0 || len(userIDs) == 0 {
		return nil
	}
	reader, ok := s.repo().(SubsiteBonusBalanceBatchReader)
	if !ok || reader == nil {
		return nil
	}
	res, err := reader.ListSubsiteBonusBalances(ctx, subsite.ID, userIDs)
	if err != nil {
		return nil
	}
	return res
}

// --- R3: Batch Operations ---

// SubsiteBatchUsersOptions carries optional parameters for BatchOwnerUsersWithOptions.
type SubsiteBatchUsersOptions struct {
	AllowedGroups  *[]int64
	Reason         string
	ReclaimMode    string
	IdempotencyKey string
	ActorUserID    int64
	ClientIP       string
}

func buildBatchUserReclaimIdempotencyKey(batchKey string, userID int64) string {
	sum := sha256.Sum256([]byte(batchKey))
	return fmt.Sprintf("bd:%s:u:%d", hex.EncodeToString(sum[:16]), userID)
}

func (s *SubsiteConsoleService) BatchOwnerUsers(
	ctx context.Context,
	subsite *Subsite,
	rawIDs []int64,
	action string,
	allowedGroups *[]int64,
	reason string,
) (*SubsiteBatchUpdateResult, error) {
	return s.BatchOwnerUsersWithOptions(ctx, subsite, rawIDs, action, SubsiteBatchUsersOptions{
		AllowedGroups: allowedGroups,
		Reason:        reason,
		ActorUserID:   subsiteOwnerIDOrZero(subsite),
	})
}

func subsiteOwnerIDOrZero(subsite *Subsite) int64 {
	if subsite == nil {
		return 0
	}
	return subsite.OwnerUserID
}

func (s *SubsiteConsoleService) BatchOwnerUsersWithOptions(
	ctx context.Context,
	subsite *Subsite,
	rawIDs []int64,
	action string,
	opts SubsiteBatchUsersOptions,
) (*SubsiteBatchUpdateResult, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	if subsite.Status != SubsiteStatusActive {
		return nil, ErrSubsiteInactive
	}
	ids, err := NormalizeSubsiteBatchIDs(rawIDs, subsiteMaxBatchIDs)
	if err != nil {
		return nil, err
	}
	act := strings.TrimSpace(strings.ToLower(action))
	switch act {
	case "enable", "disable", "disable_balance", "enable_balance", "set_allowed_groups":
	default:
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "action must be enable, disable, disable_balance, enable_balance, or set_allowed_groups")
	}

	reclaimMode := SubsiteDisableReclaimModeNone
	if act == "disable" && strings.TrimSpace(opts.ReclaimMode) != "" {
		reclaimMode, err = NormalizeSubsiteDisableReclaimMode(opts.ReclaimMode)
		if err != nil {
			return nil, err
		}
	}
	cleanReason := SanitizeSubsitePlainText(opts.Reason, 500)
	rawBatchKey := strings.TrimSpace(opts.IdempotencyKey)
	if len(rawBatchKey) > 128 {
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "idempotency_key must be at most 128 characters")
	}
	cleanBatchKey := SanitizeSubsitePlainText(rawBatchKey, 128)
	if act == "disable" && reclaimMode != SubsiteDisableReclaimModeNone {
		if cleanReason == "" {
			return nil, infraerrors.BadRequest("INVALID_REQUEST", "reason is required when reclaiming balance")
		}
		if cleanBatchKey == "" {
			return nil, infraerrors.BadRequest("INVALID_REQUEST", "idempotency_key is required when reclaiming balance")
		}
	}

	var bcRepo SubsiteUserBalanceControlRepository
	if act == "disable_balance" || act == "enable_balance" || (act == "disable" && reclaimMode != SubsiteDisableReclaimModeNone) {
		bcRepo, err = s.balanceControlRepo()
		if err != nil {
			return nil, err
		}
	}

	var validatedGroupIDs []int64
	restrictPublic := false
	if act == "set_allowed_groups" && opts.AllowedGroups != nil {
		restrictPublic = true
		assignableGroups, gErr := s.listOwnerAssignableGroups(ctx, subsite)
		if gErr != nil {
			return nil, gErr
		}
		assignableSet := make(map[int64]struct{}, len(assignableGroups))
		for _, ag := range assignableGroups {
			assignableSet[ag.ID] = struct{}{}
		}
		seen := make(map[int64]struct{}, len(*opts.AllowedGroups))
		for _, gid := range *opts.AllowedGroups {
			if _, ok := assignableSet[gid]; !ok {
				return nil, ErrSubsiteGroupNotDistributable
			}
			if _, dup := seen[gid]; dup {
				continue
			}
			seen[gid] = struct{}{}
			validatedGroupIDs = append(validatedGroupIDs, gid)
		}
	}

	actorID := opts.ActorUserID
	if actorID <= 0 {
		actorID = subsite.OwnerUserID
	}

	res := &SubsiteBatchUpdateResult{
		Total:      len(ids),
		SuccessIDs: make([]int64, 0, len(ids)),
		FailedIDs:  make([]int64, 0),
		Results:    make([]SubsiteBatchItemResult, 0, len(ids)),
	}
	var (
		totalReclaimedBal   = decimal.Zero
		totalReclaimedBonus = decimal.Zero
		totalDebtOffset     = decimal.Zero
		totalOwnerRefunded  = decimal.Zero
		totalForfeited      = decimal.Zero
	)
	for _, uid := range ids {
		if err := s.ensureNonAdminSubsiteTarget(ctx, subsite, uid); err != nil {
			res.FailedCount++
			res.FailedIDs = append(res.FailedIDs, uid)
			res.Results = append(res.Results, SubsiteBatchItemResult{ID: uid, Success: false, Error: "user does not belong to this subsite"})
			continue
		}
		var opErr error
		switch act {
		case "enable":
			opErr = repo.UpdateSubsiteUserStatus(ctx, subsite.ID, uid, StatusActive)
			if opErr == nil {
				s.invalidateAuthCache(ctx, uid)
			}
		case "disable":
			if reclaimMode != SubsiteDisableReclaimModeNone {
				itemRes, rErr := s.DisableOwnerUserAndReclaim(ctx, subsite, actorID, uid, SubsiteDisableAndReclaimInput{
					ReclaimMode:    reclaimMode,
					Reason:         cleanReason,
					IdempotencyKey: buildBatchUserReclaimIdempotencyKey(cleanBatchKey, uid),
				}, opts.ClientIP)
				opErr = rErr
				if rErr == nil && itemRes != nil {
					totalReclaimedBal = totalReclaimedBal.Add(decimal.NewFromFloat(itemRes.BalanceDeducted)).Truncate(8)
					totalReclaimedBonus = totalReclaimedBonus.Add(decimal.NewFromFloat(itemRes.BonusDeducted)).Truncate(8)
					totalDebtOffset = totalDebtOffset.Add(decimal.NewFromFloat(itemRes.DebtOffset)).Truncate(8)
					totalOwnerRefunded = totalOwnerRefunded.Add(decimal.NewFromFloat(itemRes.OwnerRefunded)).Truncate(8)
					totalForfeited = totalForfeited.Add(decimal.NewFromFloat(itemRes.ForfeitedAmount)).Truncate(8)
				}
			} else {
				opErr = repo.UpdateSubsiteUserStatus(ctx, subsite.ID, uid, StatusDisabled)
				if opErr == nil {
					revokeReason := cleanReason
					if revokeReason == "" {
						revokeReason = "subsite_owner_disable_user_batch"
					}
					s.revokeUserAccessEverywhere(ctx, uid, revokeReason)
				}
			}
		case "disable_balance", "enable_balance":
			disabled := act == "disable_balance"
			opErr = bcRepo.UpdateSubsiteUserBalanceDisabled(ctx, subsite.ID, uid, disabled)
			if opErr == nil {
				// Evict the Redis balance-freeze bit before invalidating auth cache so
				// concurrent refills cannot publish stale state; PG commit succeeded, so
				// Redis invalidation errors warn/rely on outbox without marking the user failed.
				if s.billingCache != nil {
					if invErr := s.billingCache.InvalidateUserBalanceDisabled(ctx, uid); invErr != nil {
						slog.Warn("subsite batch balance_disabled cache invalidation failed after PG commit",
							"subsite_id", subsite.ID, "user_id", uid, "balance_disabled", disabled, "error", invErr)
					}
				}
				s.invalidateAuthCache(ctx, uid)
			}
		case "set_allowed_groups":
			opErr = repo.SetSubsiteUserAllowedGroups(ctx, subsite.ID, uid, validatedGroupIDs, restrictPublic)
			if opErr == nil {
				s.invalidateAuthCache(ctx, uid)
			}
		}
		if opErr != nil {
			res.FailedCount++
			res.FailedIDs = append(res.FailedIDs, uid)
			res.Results = append(res.Results, SubsiteBatchItemResult{ID: uid, Success: false, Error: opErr.Error()})
			continue
		}
		res.SuccessCount++
		res.SuccessIDs = append(res.SuccessIDs, uid)
		res.Results = append(res.Results, SubsiteBatchItemResult{ID: uid, Success: true})
	}
	if act == "disable" && reclaimMode != SubsiteDisableReclaimModeNone {
		balF, _ := totalReclaimedBal.Float64()
		bonusF, _ := totalReclaimedBonus.Float64()
		debtF, _ := totalDebtOffset.Float64()
		refF, _ := totalOwnerRefunded.Float64()
		forfF, _ := totalForfeited.Float64()
		res.ReclaimedBalance = &balF
		res.ReclaimedBonus = &bonusF
		res.DebtOffset = &debtF
		res.OwnerRefunded = &refF
		res.ForfeitedAmount = &forfF
	}
	return res, nil
}

func (s *SubsiteConsoleService) BatchRevokeOwnerRedeemCodes(ctx context.Context, subsite *Subsite, rawIDs []int64) (*SubsiteBatchUpdateResult, error) {
	if s == nil || s.repo() == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	ids, err := NormalizeSubsiteBatchIDs(rawIDs, subsiteMaxBatchIDs)
	if err != nil {
		return nil, err
	}
	totalRefunded := decimal.Zero
	res := &SubsiteBatchUpdateResult{
		Total:      len(ids),
		SuccessIDs: make([]int64, 0, len(ids)),
		FailedIDs:  make([]int64, 0),
		Results:    make([]SubsiteBatchItemResult, 0, len(ids)),
	}
	for _, codeID := range ids {
		refunded, _, revErr := s.RevokeOwnerRedeemCode(ctx, subsite, codeID)
		if revErr != nil {
			res.FailedCount++
			res.FailedIDs = append(res.FailedIDs, codeID)
			res.Results = append(res.Results, SubsiteBatchItemResult{ID: codeID, Success: false, Error: revErr.Error()})
			continue
		}
		totalRefunded = totalRefunded.Add(decimal.NewFromFloat(refunded)).Truncate(8)
		res.SuccessCount++
		res.SuccessIDs = append(res.SuccessIDs, codeID)
		res.Results = append(res.Results, SubsiteBatchItemResult{ID: codeID, Success: true})
	}
	refundFloat, _ := totalRefunded.Float64()
	res.RefundedAmount = &refundFloat
	return res, nil
}

func (s *SubsiteConsoleService) BatchRevokeOwnerBonusRedeemCodes(ctx context.Context, subsite *Subsite, rawIDs []int64) (*SubsiteBatchUpdateResult, error) {
	if s == nil || s.repo() == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	ids, err := NormalizeSubsiteBatchIDs(rawIDs, subsiteMaxBatchIDs)
	if err != nil {
		return nil, err
	}
	res := &SubsiteBatchUpdateResult{
		Total:      len(ids),
		SuccessIDs: make([]int64, 0, len(ids)),
		FailedIDs:  make([]int64, 0),
		Results:    make([]SubsiteBatchItemResult, 0, len(ids)),
	}
	for _, codeID := range ids {
		if _, revErr := s.RevokeOwnerBonusRedeemCode(ctx, subsite, codeID); revErr != nil {
			res.FailedCount++
			res.FailedIDs = append(res.FailedIDs, codeID)
			res.Results = append(res.Results, SubsiteBatchItemResult{ID: codeID, Success: false, Error: revErr.Error()})
			continue
		}
		res.SuccessCount++
		res.SuccessIDs = append(res.SuccessIDs, codeID)
		res.Results = append(res.Results, SubsiteBatchItemResult{ID: codeID, Success: true})
	}
	return res, nil
}

func (s *SubsiteConsoleService) BatchOwnerTickets(ctx context.Context, subsite *Subsite, rawIDs []int64, action, status string) (*SubsiteBatchUpdateResult, error) {
	repo := s.repo()
	if repo == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	ids, err := NormalizeSubsiteBatchIDs(rawIDs, subsiteMaxBatchIDs)
	if err != nil {
		return nil, err
	}
	act := strings.TrimSpace(strings.ToLower(action))
	var targetStatus string
	switch act {
	case "resolve":
		targetStatus = "resolved"
	case "close":
		targetStatus = "closed"
	case "set_status":
		st, ok := normalizeSubsiteTicketStatus(status)
		if !ok {
			return nil, infraerrors.BadRequest("INVALID_TICKET_STATUS", "unsupported ticket status")
		}
		targetStatus = st
	default:
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "action must be set_status, resolve, or close")
	}

	if batchRepo, ok := repo.(SubsiteBatchTicketRepository); ok {
		return batchRepo.BatchUpdateSubsiteTicketStatus(ctx, subsite.ID, subsite.OwnerUserID, ids, targetStatus)
	}
	res := &SubsiteBatchUpdateResult{
		Total:      len(ids),
		SuccessIDs: make([]int64, 0, len(ids)),
		FailedIDs:  make([]int64, 0),
		Results:    make([]SubsiteBatchItemResult, 0, len(ids)),
	}
	for _, tid := range ids {
		if _, uErr := repo.UpdateSubsiteTicketStatus(ctx, subsite.ID, subsite.OwnerUserID, tid, targetStatus); uErr != nil {
			res.FailedCount++
			res.FailedIDs = append(res.FailedIDs, tid)
			res.Results = append(res.Results, SubsiteBatchItemResult{ID: tid, Success: false, Error: uErr.Error()})
			continue
		}
		res.SuccessCount++
		res.SuccessIDs = append(res.SuccessIDs, tid)
		res.Results = append(res.Results, SubsiteBatchItemResult{ID: tid, Success: true})
	}
	return res, nil
}

func (s *SubsiteConsoleService) BatchOwnerAffiliateUserRates(
	ctx context.Context,
	subsite *Subsite,
	actorUserID int64,
	rawUserIDs []int64,
	action string,
	ratePercent *float64,
) (*SubsiteBatchUpdateResult, error) {
	if s == nil || s.repo() == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	userIDs, err := NormalizeSubsiteBatchIDs(rawUserIDs, subsiteMaxBatchIDs)
	if err != nil {
		return nil, err
	}
	act := strings.TrimSpace(strings.ToLower(action))
	switch act {
	case "set":
		if ratePercent == nil {
			return nil, infraerrors.BadRequest("INVALID_REQUEST", "rate_percent is required for set action")
		}
		if err := validateSubsiteInviteRatePercent(*ratePercent); err != nil {
			return nil, err
		}
	case "clear":
	default:
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "action must be set or clear")
	}

	res := &SubsiteBatchUpdateResult{
		Total:      len(userIDs),
		SuccessIDs: make([]int64, 0, len(userIDs)),
		FailedIDs:  make([]int64, 0),
		Results:    make([]SubsiteBatchItemResult, 0, len(userIDs)),
	}
	for _, uid := range userIDs {
		var opErr error
		if act == "set" {
			_, opErr = s.SetOwnerUserAffiliateRate(ctx, subsite, actorUserID, uid, *ratePercent)
		} else {
			opErr = s.DeleteOwnerUserAffiliateRate(ctx, subsite, uid)
		}
		if opErr != nil {
			res.FailedCount++
			res.FailedIDs = append(res.FailedIDs, uid)
			res.Results = append(res.Results, SubsiteBatchItemResult{ID: uid, Success: false, Error: opErr.Error()})
			continue
		}
		res.SuccessCount++
		res.SuccessIDs = append(res.SuccessIDs, uid)
		res.Results = append(res.Results, SubsiteBatchItemResult{ID: uid, Success: true})
	}
	return res, nil
}

func (s *SubsiteConsoleService) BatchOwnerAnnouncements(
	ctx context.Context,
	subsite *Subsite,
	actorUserID int64,
	rawIDs []int64,
	action, status string,
) (*SubsiteBatchUpdateResult, error) {
	if s == nil || s.announcementSvc == nil || subsite == nil {
		return nil, ErrServiceUnavailable
	}
	ids, err := NormalizeSubsiteBatchIDs(rawIDs, subsiteMaxBatchIDs)
	if err != nil {
		return nil, err
	}
	act := strings.TrimSpace(strings.ToLower(action))
	var affectedIDs []int64
	switch act {
	case "enable":
		affectedIDs, err = s.announcementSvc.BatchUpdateStatusForSubsite(ctx, subsite.ID, actorUserID, ids, announcement.AnnouncementStatusActive)
	case "disable":
		affectedIDs, err = s.announcementSvc.BatchUpdateStatusForSubsite(ctx, subsite.ID, actorUserID, ids, announcement.AnnouncementStatusDraft)
	case "status":
		st := strings.TrimSpace(status)
		if !announcement.IsValidStatus(st) {
			return nil, announcement.ErrAnnouncementInvalidStatus
		}
		affectedIDs, err = s.announcementSvc.BatchUpdateStatusForSubsite(ctx, subsite.ID, actorUserID, ids, st)
	case "delete":
		affectedIDs, err = s.announcementSvc.BatchDeleteForSubsite(ctx, subsite.ID, ids)
	default:
		return nil, infraerrors.BadRequest("INVALID_REQUEST", "action must be enable, disable, status, or delete")
	}
	if err != nil {
		return nil, err
	}

	okSet := make(map[int64]bool, len(affectedIDs))
	for _, id := range affectedIDs {
		okSet[id] = true
	}
	res := &SubsiteBatchUpdateResult{
		Total:      len(ids),
		SuccessIDs: make([]int64, 0, len(affectedIDs)),
		FailedIDs:  make([]int64, 0),
		Results:    make([]SubsiteBatchItemResult, 0, len(ids)),
	}
	for _, id := range ids {
		if okSet[id] {
			res.SuccessCount++
			res.SuccessIDs = append(res.SuccessIDs, id)
			res.Results = append(res.Results, SubsiteBatchItemResult{ID: id, Success: true})
		} else {
			res.FailedCount++
			res.FailedIDs = append(res.FailedIDs, id)
			res.Results = append(res.Results, SubsiteBatchItemResult{ID: id, Success: false, Error: "announcement not found"})
		}
	}
	return res, nil
}
