package service

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
)

const (
	subsiteOverviewMaxSelfOperatedGroups   = 500
	subsiteOverviewMaxSelfOperatedAccounts = 1000
	subsiteOverviewMaxAnomaliesPerGroup    = 5
	subsiteOverviewMaxLowBalanceAccounts   = 5
)

// SubsiteSelfOperatedAccountAnomaly summarizes one anomalous self-operated account
// for the subsite overview panel with a ready-to-use filter status for 1-click drilldown.
type SubsiteSelfOperatedAccountAnomaly struct {
	ID           int64    `json:"id"`
	Name         string   `json:"name"`
	Platform     string   `json:"platform"`
	UpstreamHost string   `json:"upstream_host,omitempty"`
	Status       string   `json:"status"`
	AnomalyType  string   `json:"anomaly_type"`
	AnomalyTypes []string `json:"anomaly_types,omitempty"`
	StatusFilter string   `json:"status_filter"`
	Reason       string   `json:"reason,omitempty"`
}

// SubsiteSelfOperatedGroupOverview summarizes one self-operated group and its top anomalies.
type SubsiteSelfOperatedGroupOverview struct {
	ID                int64                               `json:"id"`
	Name              string                              `json:"name"`
	Platform          string                              `json:"platform"`
	Status            string                              `json:"status"`
	FundingMode       string                              `json:"funding_mode"`
	TotalAccounts     int                                 `json:"total_accounts"`
	ActiveAccounts    int                                 `json:"active_accounts"`
	AnomalousAccounts int                                 `json:"anomalous_accounts"`
	Anomalies         []SubsiteSelfOperatedAccountAnomaly `json:"anomalies,omitempty"`
}

// SubsiteUpstreamCurrencyBalance aggregates cached upstream balances for a single unit/currency.
// Amounts in different currencies are never summed together, and shared wallets are deduplicated.
type SubsiteUpstreamCurrencyBalance struct {
	Currency string  `json:"currency"`
	Total    float64 `json:"total"`
	Accounts int     `json:"accounts"`
}

// SubsiteUpstreamHostBalance aggregates cached upstream balances for one canonical
// upstream host in a single currency so the overview can show each upstream's balance.
// Amounts in different currencies are never summed together, and shared wallets are
// deduplicated with the same rule as SubsiteUpstreamCurrencyBalance.
type SubsiteUpstreamHostBalance struct {
	UpstreamHost string  `json:"upstream_host"`
	Currency     string  `json:"currency"`
	Total        float64 `json:"total"`
	Accounts     int     `json:"accounts"`
}

// SubsiteLowBalanceAccountItem highlights a cached low-balance/alerting/paused/probe-failed upstream account.
// Healthy high-balance accounts are never included.
type SubsiteLowBalanceAccountItem struct {
	ID           int64    `json:"id"`
	Name         string   `json:"name"`
	Platform     string   `json:"platform"`
	UpstreamHost string   `json:"upstream_host,omitempty"`
	Balance      *float64 `json:"balance,omitempty"`
	Currency     string   `json:"currency,omitempty"`
	Status       string   `json:"status"`        // "paused" | "alerting" | "failed"
	StatusFilter string   `json:"status_filter"` // "balance_paused" | "balance_alerting" | "rate_probe_failed"
}

// SubsiteUpstreamBalanceOverview summarizes cached upstream balances across self-operated API-key accounts.
// Strictly read-only from persisted accounts.extra snapshots; never triggers live upstream HTTP calls.
type SubsiteUpstreamBalanceOverview struct {
	TotalAccounts      int                              `json:"total_accounts"`
	WithBalance        int                              `json:"with_balance"`
	Healthy            int                              `json:"healthy"`
	Alerting           int                              `json:"alerting"`
	Paused             int                              `json:"paused"`
	ProbeFailed        int                              `json:"probe_failed"`
	Stale              int                              `json:"stale"`
	Currencies         []SubsiteUpstreamCurrencyBalance `json:"currencies"`
	Upstreams          []SubsiteUpstreamHostBalance     `json:"upstreams,omitempty"`
	LowBalanceAccounts []SubsiteLowBalanceAccountItem   `json:"low_balance_accounts,omitempty"`
}

// SubsiteSelfOperatedOverviewSummary aggregates self-operated groups, per-group anomalous accounts,
// and cached upstream balance summaries for GET /api/v1/subsite-admin/overview.
type SubsiteSelfOperatedOverviewSummary struct {
	TotalGroups           int                                 `json:"total_groups"`
	ActiveGroups          int                                 `json:"active_groups"`
	TotalAccounts         int                                 `json:"total_accounts"`
	ActiveAccounts        int                                 `json:"active_accounts"`
	AnomalousAccounts     int                                 `json:"anomalous_accounts"`
	Groups                []SubsiteSelfOperatedGroupOverview  `json:"groups"`
	UngroupedAnomalies    []SubsiteSelfOperatedAccountAnomaly `json:"ungrouped_anomalies,omitempty"`
	UngroupedAnomalyCount int                                 `json:"ungrouped_anomaly_count,omitempty"`
	UpstreamBalance       SubsiteUpstreamBalanceOverview      `json:"upstream_balance"`
}

func (s *SubsiteConsoleService) buildOwnerSelfOperatedOverviewSummary(
	ctx context.Context,
	subsite *Subsite,
	now time.Time,
) *SubsiteSelfOperatedOverviewSummary {
	if s == nil || subsite == nil || subsite.ID <= 0 {
		return nil
	}
	scopedGroups := s.scopedGroupRepo()
	overviewAccounts, hasOverviewReader := s.accountRepo.(SubsiteOverviewAccountReader)
	scopedAccounts := s.scopedAccountRepo()
	if scopedGroups == nil && !hasOverviewReader && scopedAccounts == nil {
		return nil
	}

	var groups []Group
	if scopedGroups != nil {
		if fetched, _, err := scopedGroups.ListBySubsiteID(ctx, subsite.ID, pagination.PaginationParams{
			Page:     1,
			PageSize: subsiteOverviewMaxSelfOperatedGroups,
		}, "", "", ""); err == nil {
			groups = fetched
		}
	}

	var accounts []Account
	if hasOverviewReader && overviewAccounts != nil {
		// Preferred path: zero credentials/credentials_cipher reads, zero AES decryption, zero proxy joins.
		if fetched, err := overviewAccounts.ListOverviewProjectionBySubsiteID(ctx, subsite.ID, subsiteOverviewMaxSelfOperatedAccounts); err == nil {
			accounts = fetched
		}
	} else if scopedAccounts != nil {
		if fetched, _, err := scopedAccounts.ListBySubsiteID(ctx, subsite.ID, pagination.PaginationParams{
			Page:     1,
			PageSize: subsiteOverviewMaxSelfOperatedAccounts,
		}, "", "", "", ""); err == nil {
			accounts = fetched
		}
	}

	return aggregateSubsiteSelfOperatedOverview(subsite.ID, groups, accounts, now)
}

func aggregateSubsiteSelfOperatedOverview(
	subsiteID int64,
	groups []Group,
	accounts []Account,
	now time.Time,
) *SubsiteSelfOperatedOverviewSummary {
	if now.IsZero() {
		now = time.Now().UTC()
	}

	summary := &SubsiteSelfOperatedOverviewSummary{
		Groups: make([]SubsiteSelfOperatedGroupOverview, 0, len(groups)),
		UpstreamBalance: SubsiteUpstreamBalanceOverview{
			Currencies: make([]SubsiteUpstreamCurrencyBalance, 0, 2),
		},
	}

	groupIdx := make(map[int64]int, len(groups))
	for i := range groups {
		g := &groups[i]
		if g.SubsiteID == nil || *g.SubsiteID != subsiteID {
			continue
		}
		summary.TotalGroups++
		if g.Status == StatusActive {
			summary.ActiveGroups++
		}
		fundingMode := ""
		if g.SelfOperatedFundingMode != nil {
			fundingMode = strings.TrimSpace(*g.SelfOperatedFundingMode)
		}
		if fundingMode == "" {
			fundingMode = SubsiteFundingModeBalanceOnly
		}
		groupIdx[g.ID] = len(summary.Groups)
		summary.Groups = append(summary.Groups, SubsiteSelfOperatedGroupOverview{
			ID:          g.ID,
			Name:        g.Name,
			Platform:    g.Platform,
			Status:      g.Status,
			FundingMode: fundingMode,
		})
	}

	type anomalyEntry struct {
		item     SubsiteSelfOperatedAccountAnomaly
		severity int
	}
	groupAnomalies := make(map[int64][]anomalyEntry, len(summary.Groups))
	ungroupedAnomalies := make([]anomalyEntry, 0)

	currencyTotals := make(map[string]*SubsiteUpstreamCurrencyBalance, 2)
	type upstreamCurrencyKey struct {
		host     string
		currency string
	}
	upstreamTotals := make(map[upstreamCurrencyKey]*SubsiteUpstreamHostBalance, 4)
	type sharedWalletEntry struct {
		unit          string
		upstreamHost  string
		amount        float64
		receivedAt    time.Time
		hasReceivedAt bool
		accountID     int64
	}
	sharedWallets := make(map[string]sharedWalletEntry)
	type lowBalanceCandidate struct {
		item     SubsiteLowBalanceAccountItem
		priority int
		amount   float64
		hasAmt   bool
	}
	lowCandidates := make([]lowBalanceCandidate, 0)

	// Sort accounts deterministically by ID so shared-wallet deduplication is order-independent.
	sortedAccounts := make([]*Account, 0, len(accounts))
	for i := range accounts {
		acc := &accounts[i]
		if acc.SubsiteID == nil || *acc.SubsiteID != subsiteID {
			continue
		}
		sortedAccounts = append(sortedAccounts, acc)
	}
	sort.Slice(sortedAccounts, func(i, j int) bool {
		return sortedAccounts[i].ID < sortedAccounts[j].ID
	})

	for _, acc := range sortedAccounts {
		summary.TotalAccounts++
		isHealthyActive := acc.Status == StatusActive &&
			acc.Schedulable &&
			(acc.RateLimitResetAt == nil || !acc.RateLimitResetAt.After(now)) &&
			(acc.OverloadUntil == nil || !acc.OverloadUntil.After(now)) &&
			(acc.TempUnschedulableUntil == nil || !acc.TempUnschedulableUntil.After(now)) &&
			(acc.ExpiresAt == nil || acc.ExpiresAt.After(now))
		if isHealthyActive {
			summary.ActiveAccounts++
		}

		// Collect bound self-operated group IDs (deduplicated).
		seenGIDs := make(map[int64]struct{}, len(acc.GroupIDs)+len(acc.AccountGroups))
		boundGIDs := make([]int64, 0, len(acc.GroupIDs))
		for _, gid := range acc.GroupIDs {
			if _, ok := groupIdx[gid]; !ok {
				continue
			}
			if _, dup := seenGIDs[gid]; dup {
				continue
			}
			seenGIDs[gid] = struct{}{}
			boundGIDs = append(boundGIDs, gid)
		}
		for _, ag := range acc.AccountGroups {
			if _, ok := groupIdx[ag.GroupID]; !ok {
				continue
			}
			if _, dup := seenGIDs[ag.GroupID]; dup {
				continue
			}
			seenGIDs[ag.GroupID] = struct{}{}
			boundGIDs = append(boundGIDs, ag.GroupID)
		}
		for _, gid := range boundGIDs {
			idx := groupIdx[gid]
			summary.Groups[idx].TotalAccounts++
			if isHealthyActive {
				summary.Groups[idx].ActiveAccounts++
			}
		}

		if anomaly, severity, ok := classifySubsiteAccountAnomaly(acc, now); ok {
			summary.AnomalousAccounts++
			entry := anomalyEntry{item: anomaly, severity: severity}
			if len(boundGIDs) == 0 {
				ungroupedAnomalies = append(ungroupedAnomalies, entry)
			} else {
				for _, gid := range boundGIDs {
					idx := groupIdx[gid]
					summary.Groups[idx].AnomalousAccounts++
					groupAnomalies[gid] = append(groupAnomalies[gid], entry)
				}
			}
		}

		// Upstream balance aggregation (non-disabled API-key accounts only, cached extra only).
		if acc.Type == AccountTypeAPIKey && acc.Status != StatusDisabled {
			summary.UpstreamBalance.TotalAccounts++
			bal := extractCachedUpstreamBalanceForOverview(acc, now)
			if bal.paused {
				summary.UpstreamBalance.Paused++
			}
			if bal.alerting {
				summary.UpstreamBalance.Alerting++
			}
			if bal.failed {
				summary.UpstreamBalance.ProbeFailed++
			}
			if bal.stale {
				summary.UpstreamBalance.Stale++
			}
			if bal.hasAmount && !bal.failed {
				summary.UpstreamBalance.WithBalance++
				if bal.healthy {
					summary.UpstreamBalance.Healthy++
				}
				unitKey := bal.unit
				bucket := currencyTotals[unitKey]
				if bucket == nil {
					bucket = &SubsiteUpstreamCurrencyBalance{Currency: unitKey}
					currencyTotals[unitKey] = bucket
				}
				bucket.Accounts++
				upstreamHostKey := overviewUpstreamHostKey(acc)
				upstreamKey := upstreamCurrencyKey{host: upstreamHostKey, currency: unitKey}
				upstreamBucket := upstreamTotals[upstreamKey]
				if upstreamBucket == nil {
					upstreamBucket = &SubsiteUpstreamHostBalance{
						UpstreamHost: upstreamHostKey,
						Currency:     unitKey,
					}
					upstreamTotals[upstreamKey] = upstreamBucket
				}
				upstreamBucket.Accounts++
				if bal.sharedWalletKey == "" {
					bucket.Total += bal.amount
					upstreamBucket.Total += bal.amount
				} else {
					dedupKey := unitKey + "|" + bal.sharedWalletKey
					existing, exists := sharedWallets[dedupKey]
					shouldReplace := !exists
					if exists {
						switch {
						case bal.hasReceivedAt && !existing.hasReceivedAt:
							shouldReplace = true
						case bal.hasReceivedAt && existing.hasReceivedAt:
							if bal.receivedAt.After(existing.receivedAt) ||
								(bal.receivedAt.Equal(existing.receivedAt) && acc.ID < existing.accountID) {
								shouldReplace = true
							}
						case !bal.hasReceivedAt && !existing.hasReceivedAt && acc.ID < existing.accountID:
							shouldReplace = true
						}
					}
					if shouldReplace {
						sharedWallets[dedupKey] = sharedWalletEntry{
							unit:          unitKey,
							upstreamHost:  upstreamHostKey,
							amount:        bal.amount,
							receivedAt:    bal.receivedAt,
							hasReceivedAt: bal.hasReceivedAt,
							accountID:     acc.ID,
						}
					}
				}
			}
			// Only include genuinely problematic accounts (paused / alerting / probe-failed);
			// never surface healthy high-balance accounts in the low-balance alerts list.
			if bal.paused || bal.alerting || bal.failed {
				var balPtr *float64
				if bal.hasAmount && !bal.failed {
					v := roundSubsiteOverviewMoney(bal.amount)
					balPtr = &v
				}
				prio := 2
				statusLabel := "failed"
				statusFilter := "rate_probe_failed"
				switch {
				case bal.paused:
					prio = 0
					statusLabel = "paused"
					statusFilter = "balance_paused"
				case bal.alerting:
					prio = 1
					statusLabel = "alerting"
					statusFilter = "balance_alerting"
				}
				lowCandidates = append(lowCandidates, lowBalanceCandidate{
					item: SubsiteLowBalanceAccountItem{
						ID:           acc.ID,
						Name:         acc.Name,
						Platform:     acc.Platform,
						UpstreamHost: ExtractAccountUpstreamHostDisplay(acc),
						Balance:      balPtr,
						Currency:     bal.unit,
						Status:       statusLabel,
						StatusFilter: statusFilter,
					},
					priority: prio,
					amount:   bal.amount,
					hasAmt:   balPtr != nil,
				})
			}
		}
	}

	sortAnomalyEntries := func(entries []anomalyEntry) []SubsiteSelfOperatedAccountAnomaly {
		if len(entries) == 0 {
			return nil
		}
		sort.Slice(entries, func(i, j int) bool {
			if entries[i].severity != entries[j].severity {
				return entries[i].severity < entries[j].severity
			}
			if entries[i].item.Name != entries[j].item.Name {
				return entries[i].item.Name < entries[j].item.Name
			}
			return entries[i].item.ID < entries[j].item.ID
		})
		limit := len(entries)
		if limit > subsiteOverviewMaxAnomaliesPerGroup {
			limit = subsiteOverviewMaxAnomaliesPerGroup
		}
		out := make([]SubsiteSelfOperatedAccountAnomaly, 0, limit)
		for i := 0; i < limit; i++ {
			out = append(out, entries[i].item)
		}
		return out
	}

	for i := range summary.Groups {
		gid := summary.Groups[i].ID
		if entries := groupAnomalies[gid]; len(entries) > 0 {
			summary.Groups[i].Anomalies = sortAnomalyEntries(entries)
		}
	}
	// Sort groups: anomalous groups first, then active, then by name/id.
	sort.Slice(summary.Groups, func(i, j int) bool {
		if (summary.Groups[i].AnomalousAccounts > 0) != (summary.Groups[j].AnomalousAccounts > 0) {
			return summary.Groups[i].AnomalousAccounts > 0
		}
		if summary.Groups[i].AnomalousAccounts != summary.Groups[j].AnomalousAccounts {
			return summary.Groups[i].AnomalousAccounts > summary.Groups[j].AnomalousAccounts
		}
		if (summary.Groups[i].Status == StatusActive) != (summary.Groups[j].Status == StatusActive) {
			return summary.Groups[i].Status == StatusActive
		}
		if summary.Groups[i].Name != summary.Groups[j].Name {
			return summary.Groups[i].Name < summary.Groups[j].Name
		}
		return summary.Groups[i].ID < summary.Groups[j].ID
	})

	if len(ungroupedAnomalies) > 0 {
		summary.UngroupedAnomalyCount = len(ungroupedAnomalies)
		summary.UngroupedAnomalies = sortAnomalyEntries(ungroupedAnomalies)
	}

	for _, entry := range sharedWallets {
		if bucket := currencyTotals[entry.unit]; bucket != nil {
			bucket.Total += entry.amount
		}
		if bucket := upstreamTotals[upstreamCurrencyKey{host: entry.upstreamHost, currency: entry.unit}]; bucket != nil {
			bucket.Total += entry.amount
		}
	}
	for _, bucket := range currencyTotals {
		bucket.Total = roundSubsiteOverviewMoney(bucket.Total)
		summary.UpstreamBalance.Currencies = append(summary.UpstreamBalance.Currencies, *bucket)
	}
	if len(upstreamTotals) > 0 {
		summary.UpstreamBalance.Upstreams = make([]SubsiteUpstreamHostBalance, 0, len(upstreamTotals))
		for _, bucket := range upstreamTotals {
			bucket.Total = roundSubsiteOverviewMoney(bucket.Total)
			summary.UpstreamBalance.Upstreams = append(summary.UpstreamBalance.Upstreams, *bucket)
		}
		sort.Slice(summary.UpstreamBalance.Upstreams, func(i, j int) bool {
			if summary.UpstreamBalance.Upstreams[i].Total != summary.UpstreamBalance.Upstreams[j].Total {
				return summary.UpstreamBalance.Upstreams[i].Total > summary.UpstreamBalance.Upstreams[j].Total
			}
			if summary.UpstreamBalance.Upstreams[i].UpstreamHost != summary.UpstreamBalance.Upstreams[j].UpstreamHost {
				return summary.UpstreamBalance.Upstreams[i].UpstreamHost < summary.UpstreamBalance.Upstreams[j].UpstreamHost
			}
			return summary.UpstreamBalance.Upstreams[i].Currency < summary.UpstreamBalance.Upstreams[j].Currency
		})
	}
	sort.Slice(summary.UpstreamBalance.Currencies, func(i, j int) bool {
		if summary.UpstreamBalance.Currencies[i].Total != summary.UpstreamBalance.Currencies[j].Total {
			return summary.UpstreamBalance.Currencies[i].Total > summary.UpstreamBalance.Currencies[j].Total
		}
		return summary.UpstreamBalance.Currencies[i].Currency < summary.UpstreamBalance.Currencies[j].Currency
	})

	if len(lowCandidates) > 0 {
		sort.Slice(lowCandidates, func(i, j int) bool {
			if lowCandidates[i].priority != lowCandidates[j].priority {
				return lowCandidates[i].priority < lowCandidates[j].priority
			}
			if lowCandidates[i].hasAmt && lowCandidates[j].hasAmt && lowCandidates[i].amount != lowCandidates[j].amount {
				return lowCandidates[i].amount < lowCandidates[j].amount
			}
			if lowCandidates[i].hasAmt != lowCandidates[j].hasAmt {
				return lowCandidates[i].hasAmt
			}
			return lowCandidates[i].item.ID < lowCandidates[j].item.ID
		})
		limit := len(lowCandidates)
		if limit > subsiteOverviewMaxLowBalanceAccounts {
			limit = subsiteOverviewMaxLowBalanceAccounts
		}
		summary.UpstreamBalance.LowBalanceAccounts = make([]SubsiteLowBalanceAccountItem, 0, limit)
		for i := 0; i < limit; i++ {
			summary.UpstreamBalance.LowBalanceAccounts = append(summary.UpstreamBalance.LowBalanceAccounts, lowCandidates[i].item)
		}
	}

	return summary
}

func isUpstreamBillingProbeExplicitlyDisabled(extra map[string]any) bool {
	if extra == nil {
		return false
	}
	raw, exists := extra[UpstreamBillingProbeEnabledExtraKey]
	if !exists || raw == nil {
		return false
	}
	switch v := raw.(type) {
	case bool:
		return !v
	case string:
		return strings.EqualFold(strings.TrimSpace(v), "false")
	default:
		return false
	}
}

func classifySubsiteAccountAnomaly(acc *Account, now time.Time) (SubsiteSelfOperatedAccountAnomaly, int, bool) {
	if acc == nil || acc.Status == StatusDisabled {
		return SubsiteSelfOperatedAccountAnomaly{}, 0, false
	}
	types := make([]string, 0, 3)
	primary := ""
	reason := ""
	severity := 99

	record := func(code string, prio int, detail string) {
		types = append(types, code)
		if prio < severity {
			severity = prio
			primary = code
			reason = detail
		} else if reason == "" && detail != "" {
			reason = detail
		}
	}

	probe := decodeUpstreamBillingProbeSnapshot(acc.Extra)
	rateGuardPause := UpstreamRateGuardPauseFromExtra(acc.Extra)
	balancePause := UpstreamBalancePauseFromExtra(acc.Extra)
	balanceAlert := UpstreamBalanceAlertStateFromExtra(acc.Extra)

	// 1. Upstream rate guard pause (rate shifted above threshold)
	if !acc.Schedulable && rateGuardPause != nil {
		detail := ""
		if rateGuardPause.UpstreamRate > 0 {
			detail = fmt.Sprintf("%.4gx > %.4gx", rateGuardPause.UpstreamRate, rateGuardPause.Threshold)
		} else if rateGuardPause.Reason != "" {
			detail = SanitizeSubsiteErrorMessage(rateGuardPause.Reason)
		}
		record("rate_guard_paused", 1, detail)
	}

	// 2. Upstream rate sync anomaly / rejected
	if acc.Type == AccountTypeAPIKey && probe != nil && strings.TrimSpace(probe.RateSyncRejectedReason) != "" {
		detail := SanitizeSubsiteErrorMessage(probe.RateSyncRejectedReason)
		if probe.RateSyncRejectedValue != nil {
			detail = fmt.Sprintf("%s (%.4gx)", detail, *probe.RateSyncRejectedValue)
		}
		record("rate_sync_anomaly", 2, detail)
	}

	// 3. Unable to fetch upstream billing rate or balance (probe failed)
	if acc.Type == AccountTypeAPIKey && probe != nil && !isUpstreamBillingProbeExplicitlyDisabled(acc.Extra) {
		rateFailed := strings.EqualFold(strings.TrimSpace(probe.Status), UpstreamBillingProbeStatusFailed)
		balanceFailed := probe.Balance != nil && strings.EqualFold(strings.TrimSpace(probe.Balance.Status), UpstreamBillingProbeStatusFailed)
		if rateFailed || balanceFailed {
			detail := ""
			if rateFailed {
				detail = SanitizeSubsiteErrorMessage(probe.LastError)
				if detail == "" && strings.TrimSpace(probe.ErrorCode) != "" {
					detail = SanitizeSubsiteErrorMessage(probe.ErrorCode)
				}
			}
			if detail == "" && balanceFailed {
				detail = SanitizeSubsiteErrorMessage(probe.Balance.LastError)
			}
			record("rate_probe_failed", 3, detail)
		}
	}

	// 4. Low upstream balance auto-pause
	if !acc.Schedulable && balancePause != nil {
		detail := ""
		if balancePause.Threshold > 0 {
			detail = fmt.Sprintf("%.2f <= %.2f", balancePause.Balance, balancePause.Threshold)
		}
		record("balance_paused", 4, detail)
	}

	// 5. Account error status
	if acc.Status == StatusError {
		record("error", 5, SanitizeSubsiteErrorMessage(acc.ErrorMessage))
	}

	// 6. Low upstream balance alerting
	if acc.Type == AccountTypeAPIKey && balanceAlert != nil && balanceAlert.Alerting {
		detail := ""
		if balanceAlert.LastBalance != nil {
			detail = fmt.Sprintf("%.2f", *balanceAlert.LastBalance)
		}
		record("balance_alerting", 6, detail)
	}

	// 7. Quality pause
	if !acc.Schedulable && acc.Extra != nil {
		if rawPauses, ok := acc.Extra[ChanshuiQualityPausesExtraKey].(map[string]any); ok && len(rawPauses) > 0 {
			record("quality_paused", 7, "")
		}
	}

	// 8. Rate limited / Overloaded / Temp unschedulable / Expired
	if acc.Status == StatusActive && acc.RateLimitResetAt != nil && acc.RateLimitResetAt.After(now) {
		record("rate_limited", 8, "")
	}
	if acc.Status == StatusActive && acc.OverloadUntil != nil && acc.OverloadUntil.After(now) {
		record("overloaded", 9, "")
	}
	if acc.Status == StatusActive && acc.TempUnschedulableUntil != nil && acc.TempUnschedulableUntil.After(now) {
		record("temp_unschedulable", 10, SanitizeSubsiteErrorMessage(acc.TempUnschedulableReason))
	}
	if acc.ExpiresAt != nil && !acc.ExpiresAt.After(now) {
		record("expired", 11, "")
	}

	if len(types) == 0 {
		return SubsiteSelfOperatedAccountAnomaly{}, 0, false
	}
	return SubsiteSelfOperatedAccountAnomaly{
		ID:           acc.ID,
		Name:         acc.Name,
		Platform:     acc.Platform,
		UpstreamHost: ExtractAccountUpstreamHostDisplay(acc),
		Status:       acc.Status,
		AnomalyType:  primary,
		AnomalyTypes: types,
		StatusFilter: primary,
		Reason:       truncateSubsiteOverviewReason(SanitizeSubsiteErrorMessage(reason)),
	}, severity, true
}

type parsedOverviewUpstreamBalance struct {
	hasAmount       bool
	amount          float64
	unit            string
	healthy         bool
	stale           bool
	failed          bool
	alerting        bool
	paused          bool
	sharedWalletKey string
	receivedAt      time.Time
	hasReceivedAt   bool
}

func extractCachedUpstreamBalanceForOverview(acc *Account, now time.Time) parsedOverviewUpstreamBalance {
	var out parsedOverviewUpstreamBalance
	if acc == nil || acc.Extra == nil {
		return out
	}
	if !acc.Schedulable && UpstreamBalancePauseFromExtra(acc.Extra) != nil {
		out.paused = true
	}
	if alert := UpstreamBalanceAlertStateFromExtra(acc.Extra); alert != nil && alert.Alerting {
		out.alerting = true
	}
	probe := decodeUpstreamBillingProbeSnapshot(acc.Extra)
	if probe == nil || probe.Balance == nil {
		return out
	}
	bal := probe.Balance
	if bal.ReceivedAt != nil && !bal.ReceivedAt.IsZero() {
		out.receivedAt = bal.ReceivedAt.UTC()
		out.hasReceivedAt = true
	}
	status := strings.ToLower(strings.TrimSpace(bal.Status))
	switch status {
	case UpstreamBillingProbeStatusFailed:
		if !isUpstreamBillingProbeExplicitlyDisabled(acc.Extra) {
			out.failed = true
		}
	case "stale":
		out.stale = true
	case UpstreamBillingProbeStatusOK:
		if bal.FreshUntil != nil && bal.FreshUntil.Before(now) {
			out.stale = true
		} else {
			out.healthy = true
		}
	}

	if status == "" || status == UpstreamBillingProbeStatusFailed || status == UpstreamBillingProbeStatusUnsupported || status == UpstreamBillingProbeStatusPending {
		return out
	}
	if bal.Data == nil {
		return out
	}
	// Prefer remaining quota, fallback to wallet_balance (matching upstream_monitor.go & UpstreamBalanceCell.vue).
	remVal, hasRem := parseOverviewFiniteFloat(bal.Data["remaining"])
	walletVal, hasWallet := parseOverviewFiniteFloat(bal.Data["wallet_balance"])
	isWalletBacked := false
	if hasRem {
		out.hasAmount = true
		out.amount = remVal
		out.unit = normalizeOverviewCurrencyUnit(bal.Data["unit"], bal.Data["currency"], bal.Data["wallet_unit"])
		mode, _ := bal.Data["mode"].(string)
		if strings.EqualFold(strings.TrimSpace(mode), "unrestricted") || (hasWallet && math.Abs(remVal-walletVal) <= 1e-6) {
			isWalletBacked = true
		}
	} else if hasWallet {
		out.hasAmount = true
		out.amount = walletVal
		out.unit = normalizeOverviewCurrencyUnit(bal.Data["wallet_unit"], bal.Data["unit"], bal.Data["currency"])
		isWalletBacked = true
	}
	if out.hasAmount && isWalletBacked {
		out.sharedWalletKey = extractOverviewSharedWalletKey(acc, bal.Data)
	}
	return out
}

func extractOverviewSharedWalletKey(acc *Account, data map[string]any) string {
	userID := ""
	if acc != nil && acc.Extra != nil {
		if rawUID, ok := acc.Extra["upstream_billing_user_id"]; ok && rawUID != nil {
			switch v := rawUID.(type) {
			case string:
				trimmed := strings.TrimSpace(v)
				if trimmed != "" && trimmed != "0" {
					if n, err := strconv.ParseInt(trimmed, 10, 64); err != nil || n > 0 {
						userID = trimmed
					}
				}
			case float64:
				if !math.IsNaN(v) && !math.IsInf(v, 0) && v > 0 {
					userID = strconv.FormatInt(int64(v), 10)
				}
			case int64:
				if v > 0 {
					userID = strconv.FormatInt(v, 10)
				}
			case int:
				if v > 0 {
					userID = strconv.Itoa(v)
				}
			}
		}
	}
	if userID != "" {
		site := ExtractAccountUpstreamHostDisplay(acc)
		if site == "" && acc != nil && acc.Extra != nil {
			if rawSite, ok := acc.Extra["upstream_billing_site"].(string); ok {
				site = NormalizeAccountUpstreamHostDisplay(rawSite)
			}
		}
		if site == "" {
			return ""
		}
		return "site:" + site + "|uid:" + userID
	}
	if data != nil {
		if proof, ok := data["wallet_route_identity"].(string); ok && strings.TrimSpace(proof) != "" {
			return "proof:" + strings.TrimSpace(proof)
		}
	}
	return ""
}

func parseOverviewFiniteFloat(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		if math.IsNaN(n) || math.IsInf(n, 0) {
			return 0, false
		}
		return n, true
	case float32:
		f := float64(n)
		if math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case string:
		trimmed := strings.TrimSpace(n)
		if trimmed == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(trimmed, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return 0, false
		}
		return f, true
	default:
		return 0, false
	}
}

func normalizeOverviewCurrencyUnit(candidates ...any) string {
	for _, c := range candidates {
		s, ok := c.(string)
		if !ok {
			continue
		}
		code := strings.ToUpper(strings.TrimSpace(s))
		if code == "" {
			continue
		}
		if code == "RMB" {
			return "CNY"
		}
		return code
	}
	return "USD"
}

func roundSubsiteOverviewMoney(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return math.Round(v*10000) / 10000
}

// overviewUpstreamHostKey returns the canonical upstream host used to group cached
// balances per upstream. Accounts without a canonical host (for example official
// APIs reached through the platform default URL) fall back to an empty host key so
// they stay in a single "default upstream" bucket instead of being dropped.
func overviewUpstreamHostKey(acc *Account) string {
	if host := ExtractAccountUpstreamHostDisplay(acc); host != "" {
		return host
	}
	return ""
}

func truncateSubsiteOverviewReason(s string) string {
	trimmed := strings.TrimSpace(s)
	runes := []rune(trimmed)
	if len(runes) <= 120 {
		return trimmed
	}
	return string(runes[:117]) + "..."
}
