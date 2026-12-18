package service

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strings"
	"sync"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
)

// ErrAccountOwnerScopeDenied is returned when a restricted admin (scoped && !fullPool)
// attempts to trigger or enable whole-group account priority reordering.
var ErrAccountOwnerScopeDenied = infraerrors.Forbidden(
	"ACCOUNT_OWNER_SCOPE_DENIED",
	"auto-configuring group priorities requires full account pool access",
)

// GroupAccountPriorityPlanItem describes one bound account's effective rate and
// priority transition under rate-based auto-prioritization.
type GroupAccountPriorityPlanItem struct {
	AccountID        int64   `json:"account_id"`
	AccountName      string  `json:"account_name"`
	Platform         string  `json:"platform"`
	Type             string  `json:"type"`
	Status           string  `json:"status"`
	Schedulable      bool    `json:"schedulable"`
	RateMultiplier   float64 `json:"rate_multiplier"`
	OldPriority      int     `json:"old_priority"`
	OldGroupPriority int     `json:"old_group_priority"`
	NewPriority      int     `json:"new_priority"`
	Changed          bool    `json:"changed"`
	SharedGroupCount int     `json:"shared_group_count"`
}

// GroupAutoPriorityResult is returned by both preview (read-only) and apply
// endpoints for Admin and Subsite self-operated groups.
type GroupAutoPriorityResult struct {
	GroupID                   int64                          `json:"group_id"`
	GroupName                 string                         `json:"group_name"`
	AutoPriorityByRateEnabled bool                           `json:"auto_priority_by_rate_enabled"`
	Applied                   bool                           `json:"applied"`
	TotalAccounts             int                            `json:"total_accounts"`
	ChangedCount              int                            `json:"changed_count"`
	UpdatedCount              int                            `json:"updated_count"`
	Items                     []GroupAccountPriorityPlanItem `json:"items"`
}

// AccountPriorityUpdate is a single atomic priority write for an account bound
// to a target group.
type AccountPriorityUpdate struct {
	AccountID   int64
	NewPriority int
}

// GroupAccountPriorityUpdater is implemented by the PostgreSQL AccountRepository
// to atomically update per-group account_groups.priority for a group inside one
// transaction (without overwriting shared global accounts.priority) and enqueue
// scheduler_outbox events.
type GroupAccountPriorityUpdater interface {
	ApplyGroupAccountPriorities(ctx context.Context, groupID int64, expectedSubsiteID *int64, updates []AccountPriorityUpdate) (int, error)
}

// GroupAutoPriorityByRateReconciler atomically locks the target group row
// (FOR UPDATE), optionally re-verifies auto_priority_by_rate_enabled = TRUE,
// reads current in-transaction account rates and per-group priorities, computes
// deterministic 1..N rankings, and updates ONLY account_groups.priority.
type GroupAutoPriorityByRateReconciler interface {
	ReconcileGroupAccountPrioritiesByRate(
		ctx context.Context,
		groupID int64,
		expectedSubsiteID *int64,
		requireEnabled bool,
	) (*GroupAutoPriorityResult, error)
}

// GroupAutoPriorityAdminService is an optional interface implemented by
// adminServiceImpl so admin group handlers can invoke auto-prioritization
// without modifying unrelated AdminService test stubs.
type GroupAutoPriorityAdminService interface {
	PreviewGroupAutoPriorityByRate(ctx context.Context, groupID int64) (*GroupAutoPriorityResult, error)
	AutoConfigureGroupPriorityByRate(ctx context.Context, groupID int64) (*GroupAutoPriorityResult, error)
}

// PlanGroupAccountPrioritiesByRate deterministically ranks all accounts in a
// group by effective account rate multiplier ascending (lower rate = higher
// priority, assigned 1..N). Ties preserve existing account priority order and
// then ascending account ID.
func PlanGroupAccountPrioritiesByRate(groupID int64, groupName string, accounts []Account) *GroupAutoPriorityResult {
	res := &GroupAutoPriorityResult{
		GroupID:       groupID,
		GroupName:     strings.TrimSpace(groupName),
		Applied:       false,
		TotalAccounts: len(accounts),
		Items:         make([]GroupAccountPriorityPlanItem, 0, len(accounts)),
	}
	if len(accounts) == 0 {
		return res
	}

	seen := make(map[int64]struct{}, len(accounts))
	items := make([]GroupAccountPriorityPlanItem, 0, len(accounts))
	for i := range accounts {
		acc := &accounts[i]
		if acc.ID <= 0 {
			continue
		}
		if _, dup := seen[acc.ID]; dup {
			continue
		}
		seen[acc.ID] = struct{}{}

		oldGroupPriority := acc.Priority
		for _, ag := range acc.AccountGroups {
			if ag.GroupID == groupID {
				oldGroupPriority = ag.Priority
				break
			}
		}

		sharedCount := len(acc.GroupIDs)
		if sharedCount == 0 && len(acc.AccountGroups) > 0 {
			sharedCount = len(acc.AccountGroups)
		}

		items = append(items, GroupAccountPriorityPlanItem{
			AccountID:        acc.ID,
			AccountName:      acc.Name,
			Platform:         acc.Platform,
			Type:             acc.Type,
			Status:           acc.Status,
			Schedulable:      acc.Schedulable,
			RateMultiplier:   acc.BillingRateMultiplier(),
			OldPriority:      acc.Priority,
			OldGroupPriority: oldGroupPriority,
			SharedGroupCount: sharedCount,
		})
	}

	sort.SliceStable(items, func(i, j int) bool {
		if items[i].RateMultiplier != items[j].RateMultiplier {
			return items[i].RateMultiplier < items[j].RateMultiplier
		}
		if items[i].OldGroupPriority != items[j].OldGroupPriority {
			return items[i].OldGroupPriority < items[j].OldGroupPriority
		}
		if items[i].OldPriority != items[j].OldPriority {
			return items[i].OldPriority < items[j].OldPriority
		}
		return items[i].AccountID < items[j].AccountID
	})

	changed := 0
	for i := range items {
		newPriority := i + 1
		items[i].NewPriority = newPriority
		if items[i].OldGroupPriority != newPriority {
			items[i].Changed = true
			changed++
		}
	}

	res.TotalAccounts = len(items)
	res.ChangedCount = changed
	res.Items = items
	return res
}

func buildAccountPriorityUpdates(plan *GroupAutoPriorityResult) []AccountPriorityUpdate {
	if plan == nil || len(plan.Items) == 0 {
		return nil
	}
	updates := make([]AccountPriorityUpdate, 0, len(plan.Items))
	for _, item := range plan.Items {
		if !item.Changed {
			continue
		}
		updates = append(updates, AccountPriorityUpdate{
			AccountID:   item.AccountID,
			NewPriority: item.NewPriority,
		})
	}
	return updates
}

const autoPrioritySubsitePageLimit = 50

// groupAutoPriorityLockStripes serializes concurrent in-process priority
// reconciliations targeting the same group so a slower goroutine never
// overwrites a newer rate-change ranking with a stale snapshot.
var groupAutoPriorityLockStripes [64]sync.Mutex

func lockGroupAutoPriority(groupID int64) func() {
	idx := groupID % int64(len(groupAutoPriorityLockStripes))
	if idx < 0 {
		idx = -idx
	}
	mu := &groupAutoPriorityLockStripes[idx]
	mu.Lock()
	return mu.Unlock
}

func loadMainSiteGroupAccountsForAutoPriorityFromRepo(
	ctx context.Context,
	accountRepo AccountRepository,
	groupID int64,
) ([]Account, error) {
	if accountRepo == nil {
		return nil, ErrServiceUnavailable
	}
	allAccounts, err := accountRepo.ListAllWithFilters(ctx, "", "", "", "", groupID, "")
	if err != nil {
		return nil, fmt.Errorf("list accounts for group auto-priority: %w", err)
	}
	owned := make([]Account, 0, len(allAccounts))
	for i := range allAccounts {
		if allAccounts[i].SubsiteID != nil && *allAccounts[i].SubsiteID > 0 {
			continue
		}
		owned = append(owned, allAccounts[i])
	}
	return owned, nil
}

func loadSubsiteGroupAccountsForAutoPriorityFromRepo(
	ctx context.Context,
	accountRepo AccountRepository,
	subsiteID int64,
	groupID int64,
) ([]Account, error) {
	if accountRepo == nil || subsiteID <= 0 {
		return nil, ErrServiceUnavailable
	}
	if scoped, ok := accountRepo.(SubsiteFilteredAccountRepository); ok && scoped != nil {
		const pageSize = 200
		page := 1
		collected := make([]Account, 0)
		for {
			items, pageRes, err := scoped.ListBySubsiteIDWithFilters(
				ctx,
				subsiteID,
				pagination.PaginationParams{Page: page, PageSize: pageSize, SortBy: "id", SortOrder: "asc"},
				SubsiteAccountListFilter{GroupID: groupID},
			)
			if err != nil {
				return nil, err
			}
			for i := range items {
				if items[i].SubsiteID == nil || *items[i].SubsiteID != subsiteID {
					continue
				}
				collected = append(collected, items[i])
			}
			if len(items) == 0 || pageRes == nil || int64(len(collected)) >= pageRes.Total || len(items) < pageSize {
				break
			}
			page++
			if page > autoPrioritySubsitePageLimit {
				break
			}
		}
		return collected, nil
	}
	allAccounts, err := accountRepo.ListAllWithFilters(ctx, "", "", "", "", groupID, "")
	if err != nil {
		return nil, err
	}
	collected := make([]Account, 0, len(allAccounts))
	for i := range allAccounts {
		if allAccounts[i].SubsiteID == nil || *allAccounts[i].SubsiteID != subsiteID {
			continue
		}
		collected = append(collected, allAccounts[i])
	}
	return collected, nil
}

// applyGroupAutoPriorityByRate computes the deterministic 1..N rate-based
// per-group priority plan for a verified tenant-scoped group and persists ONLY
// changed account_groups.priority rows via GroupAutoPriorityByRateReconciler
// (preferred, atomic in-tx lock + live rate read) or GroupAccountPriorityUpdater.
// Shared global accounts.priority is NEVER overwritten.
// When changed == 0, it performs zero DB writes and returns UpdatedCount = 0.
func applyGroupAutoPriorityByRate(
	ctx context.Context,
	accountRepo AccountRepository,
	group *Group,
	accounts []Account,
	expectedSubsiteID *int64,
) (*GroupAutoPriorityResult, error) {
	return applyGroupAutoPriorityByRateWithOptions(ctx, accountRepo, group, accounts, expectedSubsiteID, false)
}

func applyGroupAutoPriorityByRateWithOptions(
	ctx context.Context,
	accountRepo AccountRepository,
	group *Group,
	accounts []Account,
	expectedSubsiteID *int64,
	requireEnabled bool,
) (*GroupAutoPriorityResult, error) {
	if accountRepo == nil || group == nil {
		return nil, ErrServiceUnavailable
	}
	if reconciler, ok := accountRepo.(GroupAutoPriorityByRateReconciler); ok && reconciler != nil {
		return reconciler.ReconcileGroupAccountPrioritiesByRate(ctx, group.ID, expectedSubsiteID, requireEnabled)
	}
	if requireEnabled && (!group.IsActive() || !group.AutoPriorityByRateEnabled || group.Platform == PlatformComposite) {
		return &GroupAutoPriorityResult{
			GroupID:                   group.ID,
			GroupName:                 strings.TrimSpace(group.Name),
			AutoPriorityByRateEnabled: group.AutoPriorityByRateEnabled,
			Applied:                   false,
			UpdatedCount:              0,
			Items:                     []GroupAccountPriorityPlanItem{},
		}, nil
	}
	plan := PlanGroupAccountPrioritiesByRate(group.ID, group.Name, accounts)
	plan.AutoPriorityByRateEnabled = group.AutoPriorityByRateEnabled
	updates := buildAccountPriorityUpdates(plan)
	if len(updates) == 0 {
		plan.Applied = true
		plan.UpdatedCount = 0
		return plan, nil
	}
	if updater, ok := accountRepo.(GroupAccountPriorityUpdater); ok && updater != nil {
		updatedCount, err := updater.ApplyGroupAccountPriorities(ctx, group.ID, expectedSubsiteID, updates)
		if err != nil {
			return nil, fmt.Errorf("apply group account priorities: %w", err)
		}
		plan.Applied = true
		plan.UpdatedCount = updatedCount
		return plan, nil
	}
	byID := make(map[int64]*Account, len(accounts))
	for i := range accounts {
		byID[accounts[i].ID] = &accounts[i]
	}
	updatedCount := 0
	for _, u := range updates {
		acc := byID[u.AccountID]
		if acc == nil {
			continue
		}
		cp := *acc
		cp.AccountGroups = append([]AccountGroup(nil), acc.AccountGroups...)
		updatedGroup := false
		for i := range cp.AccountGroups {
			if cp.AccountGroups[i].GroupID == group.ID {
				cp.AccountGroups[i].Priority = u.NewPriority
				updatedGroup = true
				break
			}
		}
		if !updatedGroup {
			cp.AccountGroups = append(cp.AccountGroups, AccountGroup{
				AccountID: cp.ID,
				GroupID:   group.ID,
				Priority:  u.NewPriority,
			})
		}
		if err := accountRepo.Update(ctx, &cp); err != nil {
			return nil, fmt.Errorf("update account %d group priority: %w", u.AccountID, err)
		}
		updatedCount++
	}
	plan.Applied = true
	plan.UpdatedCount = updatedCount
	return plan, nil
}

type autoPriorityRateChangeTarget struct {
	AccountID int64
	SubsiteID *int64
	GroupIDs  []int64
}

func autoPriorityTargetFromAccount(acc *Account, overrideGroupIDs ...int64) autoPriorityRateChangeTarget {
	if acc == nil {
		return autoPriorityRateChangeTarget{}
	}
	var subsiteID *int64
	if acc.SubsiteID != nil && *acc.SubsiteID > 0 {
		v := *acc.SubsiteID
		subsiteID = &v
	}
	var groupIDs []int64
	if len(overrideGroupIDs) > 0 {
		groupIDs = append([]int64(nil), overrideGroupIDs...)
	} else if len(acc.GroupIDs) > 0 {
		groupIDs = append([]int64(nil), acc.GroupIDs...)
	} else if len(acc.AccountGroups) > 0 {
		groupIDs = make([]int64, 0, len(acc.AccountGroups))
		for _, ag := range acc.AccountGroups {
			if ag.GroupID > 0 {
				groupIDs = append(groupIDs, ag.GroupID)
			}
		}
	}
	return autoPriorityRateChangeTarget{
		AccountID: acc.ID,
		SubsiteID: subsiteID,
		GroupIDs:  groupIDs,
	}
}

type autoPriorityRateChangeCollectorKey struct{}

type autoPriorityRateChangeCollector struct {
	mu      sync.Mutex
	targets []autoPriorityRateChangeTarget
}

func newAutoPriorityRateChangeCollector() *autoPriorityRateChangeCollector {
	return &autoPriorityRateChangeCollector{}
}

func (c *autoPriorityRateChangeCollector) Record(target autoPriorityRateChangeTarget) {
	if c == nil || (target.AccountID <= 0 && len(target.GroupIDs) == 0) {
		return
	}
	c.mu.Lock()
	c.targets = append(c.targets, target)
	c.mu.Unlock()
}

func (c *autoPriorityRateChangeCollector) Targets() []autoPriorityRateChangeTarget {
	if c == nil {
		return nil
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.targets) == 0 {
		return nil
	}
	out := make([]autoPriorityRateChangeTarget, len(c.targets))
	copy(out, c.targets)
	return out
}

func withAutoPriorityRateChangeCollector(ctx context.Context, collector *autoPriorityRateChangeCollector) context.Context {
	if ctx == nil {
		ctx = context.Background()
	}
	if collector == nil {
		return ctx
	}
	return context.WithValue(ctx, autoPriorityRateChangeCollectorKey{}, collector)
}

func autoPriorityRateChangeCollectorFromContext(ctx context.Context) *autoPriorityRateChangeCollector {
	if ctx == nil {
		return nil
	}
	collector, _ := ctx.Value(autoPriorityRateChangeCollectorKey{}).(*autoPriorityRateChangeCollector)
	return collector
}

// ReconcileAutoPriorityGroupsForRateChangedAccounts deduplicates all bound
// active groups with AutoPriorityByRateEnabled=true across rate-changed
// accounts, enforces strict tenant isolation (main-site vs subsite), and
// serially reorders each affected group via applyGroupAutoPriorityByRate.
// Groups whose order is already optimal (changed == 0) are no-ops.
func ReconcileAutoPriorityGroupsForRateChangedAccounts(
	ctx context.Context,
	accountRepo AccountRepository,
	groupRepo GroupRepository,
	targets []autoPriorityRateChangeTarget,
	source string,
	onGroupUpdated func(ctx context.Context, groupID int64),
) {
	if accountRepo == nil || groupRepo == nil || len(targets) == 0 {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return
	}
	reconcileCtx := WithoutAccountOwnerScope(ctx)

	type candidateGroup struct {
		tenants           map[int64]struct{}
		triggerAccountIDs []int64
		seenAccounts      map[int64]struct{}
	}
	candidates := make(map[int64]*candidateGroup)
	for _, target := range targets {
		if len(target.GroupIDs) == 0 {
			continue
		}
		tenant := int64(0)
		if target.SubsiteID != nil && *target.SubsiteID > 0 {
			tenant = *target.SubsiteID
		}
		for _, gid := range target.GroupIDs {
			if gid <= 0 {
				continue
			}
			entry := candidates[gid]
			if entry == nil {
				entry = &candidateGroup{
					tenants:      make(map[int64]struct{}, 1),
					seenAccounts: make(map[int64]struct{}, 2),
				}
				candidates[gid] = entry
			}
			entry.tenants[tenant] = struct{}{}
			if target.AccountID > 0 {
				if _, exists := entry.seenAccounts[target.AccountID]; !exists {
					entry.seenAccounts[target.AccountID] = struct{}{}
					entry.triggerAccountIDs = append(entry.triggerAccountIDs, target.AccountID)
				}
			}
		}
	}
	if len(candidates) == 0 {
		return
	}

	groupIDs := make([]int64, 0, len(candidates))
	for gid := range candidates {
		groupIDs = append(groupIDs, gid)
	}
	sort.Slice(groupIDs, func(i, j int) bool { return groupIDs[i] < groupIDs[j] })

	for _, gid := range groupIDs {
		if reconcileCtx.Err() != nil {
			return
		}
		entry := candidates[gid]
		group, err := groupRepo.GetByID(reconcileCtx, gid)
		if err != nil {
			if !errors.Is(err, ErrGroupNotFound) {
				slog.Warn("group_auto_priority_by_rate_group_load_failed",
					"source", source,
					"group_id", gid,
					"error", err,
				)
			}
			continue
		}
		if group == nil || !group.IsActive() || !group.AutoPriorityByRateEnabled || group.Platform == PlatformComposite {
			continue
		}

		groupTenant := int64(0)
		var expectedSubsiteID *int64
		if group.SubsiteID != nil && *group.SubsiteID > 0 {
			subID := *group.SubsiteID
			groupTenant = subID
			expectedSubsiteID = &subID
		}
		// Strict tenant isolation: never let a main-site account trigger a
		// subsite group or a subsite account trigger a main-site/foreign group.
		if _, allowed := entry.tenants[groupTenant]; !allowed {
			continue
		}

		func() {
			unlock := lockGroupAutoPriority(group.ID)
			defer unlock()

			if reconciler, ok := accountRepo.(GroupAutoPriorityByRateReconciler); ok && reconciler != nil {
				plan, applyErr := reconciler.ReconcileGroupAccountPrioritiesByRate(reconcileCtx, group.ID, expectedSubsiteID, true)
				if applyErr != nil {
					slog.Warn("group_auto_priority_by_rate_apply_failed",
						"source", source,
						"group_id", group.ID,
						"subsite_id", groupTenant,
						"error", applyErr,
					)
					return
				}
				if plan == nil || !plan.Applied || plan.UpdatedCount == 0 {
					return
				}
				if onGroupUpdated != nil {
					onGroupUpdated(reconcileCtx, group.ID)
				}
				sort.Slice(entry.triggerAccountIDs, func(i, j int) bool { return entry.triggerAccountIDs[i] < entry.triggerAccountIDs[j] })
				slog.Info("group_auto_priority_by_rate_applied",
					"source", source,
					"group_id", group.ID,
					"group_name", plan.GroupName,
					"subsite_id", groupTenant,
					"total_accounts", plan.TotalAccounts,
					"changed_count", plan.ChangedCount,
					"updated_count", plan.UpdatedCount,
					"trigger_account_ids", entry.triggerAccountIDs,
				)
				return
			}

			// Fallback for non-transactional test doubles: re-verify group flag under lock.
			latestGroup, latestErr := groupRepo.GetByID(reconcileCtx, group.ID)
			if latestErr != nil || latestGroup == nil || !latestGroup.IsActive() || !latestGroup.AutoPriorityByRateEnabled || latestGroup.Platform == PlatformComposite {
				return
			}
			var (
				accounts []Account
				loadErr  error
			)
			if expectedSubsiteID != nil {
				accounts, loadErr = loadSubsiteGroupAccountsForAutoPriorityFromRepo(reconcileCtx, accountRepo, *expectedSubsiteID, latestGroup.ID)
			} else {
				accounts, loadErr = loadMainSiteGroupAccountsForAutoPriorityFromRepo(reconcileCtx, accountRepo, latestGroup.ID)
			}
			if loadErr != nil {
				slog.Warn("group_auto_priority_by_rate_accounts_load_failed",
					"source", source,
					"group_id", latestGroup.ID,
					"subsite_id", groupTenant,
					"error", loadErr,
				)
				return
			}

			plan, applyErr := applyGroupAutoPriorityByRateWithOptions(reconcileCtx, accountRepo, latestGroup, accounts, expectedSubsiteID, true)
			if applyErr != nil {
				slog.Warn("group_auto_priority_by_rate_apply_failed",
					"source", source,
					"group_id", latestGroup.ID,
					"subsite_id", groupTenant,
					"error", applyErr,
				)
				return
			}
			if plan == nil || !plan.Applied || plan.UpdatedCount == 0 {
				return
			}
			if onGroupUpdated != nil {
				onGroupUpdated(reconcileCtx, latestGroup.ID)
			}
			sort.Slice(entry.triggerAccountIDs, func(i, j int) bool { return entry.triggerAccountIDs[i] < entry.triggerAccountIDs[j] })
			slog.Info("group_auto_priority_by_rate_applied",
				"source", source,
				"group_id", latestGroup.ID,
				"group_name", latestGroup.Name,
				"subsite_id", groupTenant,
				"total_accounts", plan.TotalAccounts,
				"changed_count", plan.ChangedCount,
				"updated_count", plan.UpdatedCount,
				"trigger_account_ids", entry.triggerAccountIDs,
			)
		}()
	}
}
