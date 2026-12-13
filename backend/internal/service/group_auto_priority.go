package service

import (
	"context"
	"sort"
	"strings"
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
	GroupID       int64                          `json:"group_id"`
	GroupName     string                         `json:"group_name"`
	Applied       bool                           `json:"applied"`
	TotalAccounts int                            `json:"total_accounts"`
	ChangedCount  int                            `json:"changed_count"`
	UpdatedCount  int                            `json:"updated_count"`
	Items         []GroupAccountPriorityPlanItem `json:"items"`
}

// AccountPriorityUpdate is a single atomic priority write for an account bound
// to a target group.
type AccountPriorityUpdate struct {
	AccountID   int64
	NewPriority int
}

// GroupAccountPriorityUpdater is implemented by the PostgreSQL AccountRepository
// to atomically update both accounts.priority and account_groups.priority for a
// group inside one transaction and enqueue scheduler_outbox events.
type GroupAccountPriorityUpdater interface {
	ApplyGroupAccountPriorities(ctx context.Context, groupID int64, expectedSubsiteID *int64, updates []AccountPriorityUpdate) (int, error)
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
		if items[i].OldPriority != items[j].OldPriority {
			return items[i].OldPriority < items[j].OldPriority
		}
		return items[i].AccountID < items[j].AccountID
	})

	changed := 0
	for i := range items {
		newPriority := i + 1
		items[i].NewPriority = newPriority
		if items[i].OldPriority != newPriority || items[i].OldGroupPriority != newPriority {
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
