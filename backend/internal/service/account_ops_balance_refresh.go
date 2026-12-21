package service

import (
	"context"
	"sort"
	"time"
)

// thresholdBalanceMemberIDs includes group peers so a proven shared wallet can
// supply a readable balance even when the rule was saved on only one key.
func thresholdBalanceMemberIDs(c AccountOpsConfig) []int64 {
	ids := thresholdRuleIDs(c, "balance_threshold")
	seen := make(map[int64]bool, len(ids))
	for _, id := range ids {
		seen[id] = true
	}
	for _, group := range c.Groups {
		matched := false
		for _, id := range group.AccountIDs {
			matched = matched || seen[id]
		}
		if !matched {
			continue
		}
		for _, id := range group.AccountIDs {
			if !seen[id] {
				ids = append(ids, id)
				seen[id] = true
			}
		}
	}
	return ids
}

// opsRefreshNativeBalances runs only in the minute scanner, never on page reads.
// An enabled rule is itself an opt-in, independently of the rate-probe switch.
// Shortest ETA groups are prioritized and accelerated (ETA<=30m -> 2m, 30<ETA<=90m -> 5m)
// while still honoring 401/403/429 backoff and per-cycle caps.
func (s *AccountOpsService) opsRefreshNativeBalances(ctx context.Context, members map[int64]accountOpsThresholdMember, c AccountOpsConfig) {
	s.opsRefreshNativeBalancesWithEta(ctx, members, c, nil)
}

func (s *AccountOpsService) opsRefreshNativeBalancesWithEta(ctx context.Context, members map[int64]accountOpsThresholdMember, c AccountOpsConfig, etaByGroup map[string]float64) {
	if s.balanceProbe == nil {
		return
	}
	// A slow upstream must not hold the shared notification worker indefinitely.
	ctx, cancel := context.WithTimeout(ctx, accountOpsCustomUsageTimeout)
	defer cancel()
	attempts := 0
	enabledGroups := make(map[string]bool)
	for _, rule := range c.BalanceThresholds {
		if rule.Enabled {
			enabledGroups[thresholdAccountGroup(members[rule.AccountID].account, rule.AccountID, c).ID] = true
		}
	}
	ids := thresholdBalanceMemberIDs(c)
	etaForID := func(id int64) (float64, bool) {
		if len(etaByGroup) == 0 {
			return 0, false
		}
		gid := thresholdAccountGroup(members[id].account, id, c).ID
		eta, ok := etaByGroup[gid]
		return eta, ok
	}
	// Shortest ETA <= 90m goes first; tie-break by oldest attempt so a failing key cannot starve peers.
	sort.SliceStable(ids, func(i, j int) bool {
		ei, oki := etaForID(ids[i])
		ej, okj := etaForID(ids[j])
		urgentI := oki && ei <= 90
		urgentJ := okj && ej <= 90
		if urgentI != urgentJ {
			return urgentI
		}
		if urgentI && urgentJ && ei != ej {
			return ei < ej
		}
		attempt := func(id int64) time.Time {
			if a := members[id].account; a != nil {
				if snap := decodeUpstreamBillingProbeSnapshot(a.Extra); snap != nil && snap.Balance != nil {
					return snap.Balance.LastAttemptAt
				}
			}
			return time.Time{}
		}
		return attempt(ids[i]).Before(attempt(ids[j]))
	})
	seen := make(map[string]bool)
	for _, id := range ids {
		if ctx.Err() != nil || attempts >= upstreamBillingProbeMaxPerCycle {
			break
		}
		member := members[id]
		a := member.account
		if a == nil || member.lookupErr != nil || a.Type != AccountTypeAPIKey || !a.IsActive() || !a.Schedulable || opsConfiguredCustomUsage(a) {
			continue
		}
		group := accountOpsGroupAssignment(a, c)
		if seen[group.ID] || !enabledGroups[group.ID] {
			continue
		}
		now := s.balanceProbe.currentTime()
		item := opsBalanceAccount(a, now)
		snap := decodeUpstreamBillingProbeSnapshot(a.Extra)
		acceleratedInterval := time.Duration(0)
		if eta, ok := etaByGroup[group.ID]; ok && (snap == nil || snap.Balance == nil || snap.Balance.LastError == "") {
			switch {
			case eta <= 30:
				acceleratedInterval = 2 * time.Minute
			case eta <= 90:
				acceleratedInterval = 5 * time.Minute
			}
		}
		if item.BalanceStatus == "ok" || item.BalanceStatus == "unlimited" || item.BalanceStatus == "forbidden" {
			if snap != nil && (upstreamBillingProbeNotDueYet(snap, now) || upstreamBalanceSnapshotNotDueYet(snap.Balance, now)) {
				// Allow accelerated probes only for healthy balance snapshots with no backoff error.
				if acceleratedInterval == 0 || item.BalanceStatus != "ok" || snap.Balance == nil || now.Sub(snap.Balance.LastAttemptAt) < acceleratedInterval {
					seen[group.ID] = true
					continue
				}
			}
		}
		if snap != nil {
			if snap.Balance != nil && now.Sub(snap.Balance.LastAttemptAt) < time.Minute {
				continue
			}
			if (upstreamBillingProbeNotDueYet(snap, now) || upstreamBalanceSnapshotNotDueYet(snap.Balance, now)) && snap.Balance != nil &&
				(snap.Balance.LastError != "" ||
					snap.Balance.Status == UpstreamBillingProbeStatusPending ||
					(snap.Balance.Status == UpstreamBillingProbeStatusOK && (acceleratedInterval == 0 || now.Sub(snap.Balance.LastAttemptAt) < acceleratedInterval))) {
				continue
			}
		}
		seen[group.ID] = true
		attempts++
		query, cancel := context.WithTimeout(ctx, accountOpsCustomUsageTimeout)
		var snapshot *UpstreamBillingProbeSnapshot
		var err error
		if acceleratedInterval > 0 {
			snapshot, err = s.balanceProbe.probeAutomatedAccountForceBalance(query, id)
		} else {
			snapshot, err = s.balanceProbe.probeAutomatedAccount(query, id)
		}
		cancel()
		if err != nil || snapshot == nil {
			continue
		}
		// The repository returns detached values. Evaluate the new snapshot in
		// this scan rather than waiting for the next database read.
		copyAccount := *a
		copyAccount.Extra = make(map[string]any, len(a.Extra)+1)
		for key, value := range a.Extra {
			copyAccount.Extra[key] = value
		}
		copyAccount.Extra[UpstreamBillingProbeExtraKey] = snapshot
		member.account = &copyAccount
		members[id] = member
	}
}
