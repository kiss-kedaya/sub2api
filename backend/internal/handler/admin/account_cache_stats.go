package admin

import (
	"context"
	"net/http"
	"sort"
	"strconv"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

const (
	accountCacheStatsBatchMaxIDs      = 200
	accountCacheStatsLowRateThreshold = 0.30
	accountCacheStatsLowRateMinReqs   = int64(5)
)

var (
	accountCacheStatsLoadSlots = make(chan struct{}, 6)
	accountCacheStats5mCache   = newAccountStatsPerIDCache[usagestats.AccountCacheStats]("acc_cache_5m", 15*time.Second, accountCacheStatsLoadSlots)
	accountCacheStats15mCache  = newAccountStatsPerIDCache[usagestats.AccountCacheStats]("acc_cache_15m", 30*time.Second, accountCacheStatsLoadSlots)
	accountCacheStats60mCache  = newAccountStatsPerIDCache[usagestats.AccountCacheStats]("acc_cache_60m", 60*time.Second, accountCacheStatsLoadSlots)
)

func cacheStatsStoreForWindow(windowMinutes int) *accountStatsPerIDCache[usagestats.AccountCacheStats] {
	switch windowMinutes {
	case 15:
		return accountCacheStats15mCache
	case 60:
		return accountCacheStats60mCache
	default:
		return accountCacheStats5mCache
	}
}

func loadAccountRecentCacheStatsPerID(
	ctx context.Context,
	accountIDs []int64,
	groupID int64,
	windowMinutes int,
	loader func(ctx context.Context, missedIDs []int64) (map[int64]*usagestats.AccountCacheStats, error),
) (map[int64]*usagestats.AccountCacheStats, bool, error) {
	windowMinutes = service.NormalizeAccountCacheWindowMinutes(windowMinutes)
	if groupID < 0 {
		groupID = 0
	}
	groupPrefix := strconv.FormatInt(groupID, 10) + ":"
	return cacheStatsStoreForWindow(windowMinutes).loadBatch(ctx, accountIDs, func(id int64) string {
		return groupPrefix + strconv.FormatInt(id, 10)
	}, loader)
}

// BatchCacheStatsRequest requests rolling-window prompt-cache stats for a page of accounts.
type BatchCacheStatsRequest struct {
	AccountIDs    []int64 `json:"account_ids" binding:"required"`
	GroupID       int64   `json:"group_id"`
	WindowMinutes int     `json:"window_minutes"`
}

// GroupCacheSummaryAccount represents one upstream account inside a group's
// rolling-window prompt-cache summary.
type GroupCacheSummaryAccount struct {
	AccountID           int64    `json:"account_id"`
	Name                string   `json:"name"`
	Platform            string   `json:"platform"`
	Type                string   `json:"type"`
	Status              string   `json:"status"`
	Schedulable         bool     `json:"schedulable"`
	Priority            int      `json:"priority"`
	Requests            int64    `json:"requests"`
	CacheHitRequests    int64    `json:"cache_hit_requests"`
	InputTokens         int64    `json:"input_tokens"`
	CacheReadTokens     int64    `json:"cache_read_tokens"`
	CacheCreationTokens int64    `json:"cache_creation_tokens"`
	CacheRate           *float64 `json:"cache_rate"`
	RequestHitRate      *float64 `json:"request_hit_rate"`
	LowCache            bool     `json:"low_cache"`
}

// GroupCacheSummaryAggregate summarizes cache health across all visible upstreams in a group.
type GroupCacheSummaryAggregate struct {
	TotalAccounts       int      `json:"total_accounts"`
	ActiveAccounts      int      `json:"active_accounts"`
	LowCacheAccounts    int      `json:"low_cache_accounts"`
	IdleAccounts        int      `json:"idle_accounts"`
	Requests            int64    `json:"requests"`
	CacheHitRequests    int64    `json:"cache_hit_requests"`
	InputTokens         int64    `json:"input_tokens"`
	CacheReadTokens     int64    `json:"cache_read_tokens"`
	CacheCreationTokens int64    `json:"cache_creation_tokens"`
	CacheRate           *float64 `json:"cache_rate"`
	RequestHitRate      *float64 `json:"request_hit_rate"`
}

// GetBatchCacheStats returns rolling-window prompt-cache hit statistics for a batch of accounts.
// POST /api/v1/admin/accounts/cache-stats/batch
func (h *AccountHandler) GetBatchCacheStats(c *gin.Context) {
	middleware.SkipAudit(c)

	var req BatchCacheStatsRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid request: "+err.Error())
		return
	}

	windowMinutes := service.NormalizeAccountCacheWindowMinutes(req.WindowMinutes)
	groupID := req.GroupID
	if groupID < 0 {
		groupID = 0
	}

	accountIDs := normalizeInt64IDList(req.AccountIDs)
	if len(accountIDs) > accountCacheStatsBatchMaxIDs {
		response.BadRequest(c, "Too many account_ids (maximum 200 per request)")
		return
	}
	if len(accountIDs) == 0 {
		response.Success(c, gin.H{
			"window_minutes": windowMinutes,
			"group_id":       groupID,
			"stats":          map[string]any{},
			"computed_at":    time.Now().UTC().Format(time.RFC3339),
		})
		return
	}

	if !h.requireAccountBatchOwnerAccess(c, accountIDs) {
		return
	}

	stats, hit, err := loadAccountRecentCacheStatsPerID(
		c.Request.Context(),
		accountIDs,
		groupID,
		windowMinutes,
		func(loadCtx context.Context, missedIDs []int64) (map[int64]*usagestats.AccountCacheStats, error) {
			if h.accountUsageService == nil {
				empty := make(map[int64]*usagestats.AccountCacheStats, len(missedIDs))
				for _, id := range missedIDs {
					empty[id] = &usagestats.AccountCacheStats{}
				}
				return empty, nil
			}
			return h.accountUsageService.GetRecentCacheStatsBatch(loadCtx, missedIDs, groupID, windowMinutes)
		},
	)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	etagPayload := gin.H{
		"window_minutes": windowMinutes,
		"group_id":       groupID,
		"stats":          stats,
	}
	etag := buildETagFromAny(etagPayload)
	if etag != "" {
		c.Header("ETag", etag)
		c.Header("Vary", "If-None-Match")
		if ifNoneMatchMatched(c.GetHeader("If-None-Match"), etag) {
			c.Status(http.StatusNotModified)
			return
		}
	}
	c.Header("X-Snapshot-Cache", cacheStatusValue(hit))
	response.Success(c, gin.H{
		"window_minutes": windowMinutes,
		"group_id":       groupID,
		"stats":          stats,
		"computed_at":    time.Now().UTC().Format(time.RFC3339),
	})
}

// GetGroupCacheSummary returns a complete rolling-window prompt-cache breakdown
// across all owner-visible upstream accounts belonging to a single group.
// GET /api/v1/admin/accounts/group-cache-summary?group_id=109&window_minutes=5
func (h *AccountHandler) GetGroupCacheSummary(c *gin.Context) {
	groupID, err := strconv.ParseInt(c.Query("group_id"), 10, 64)
	if err != nil || groupID <= 0 {
		response.BadRequest(c, "Invalid group_id")
		return
	}

	windowMinutes := 5
	if rawWin := c.Query("window_minutes"); rawWin != "" {
		parsed, parseErr := strconv.Atoi(rawWin)
		if parseErr != nil {
			response.BadRequest(c, "Invalid window_minutes")
			return
		}
		windowMinutes = service.NormalizeAccountCacheWindowMinutes(parsed)
	}

	ctx := c.Request.Context()
	group, err := h.adminService.GetGroup(ctx, groupID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	accounts, err := h.adminService.ListAccountsForSchedulerScoreFilter(ctx, "", "", "", "", groupID, "")
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	adminID, allOwners, scoped := service.AccountOwnerScopeDetail(ctx)
	visibleAccounts := make([]service.Account, 0, len(accounts))
	accountIDs := make([]int64, 0, len(accounts))
	for _, acc := range accounts {
		if scoped && !service.AccountVisibleToOwner(acc.CreatedBy, adminID, allOwners) {
			continue
		}
		visibleAccounts = append(visibleAccounts, acc)
		accountIDs = append(accountIDs, acc.ID)
	}

	var (
		statsByID map[int64]*usagestats.AccountCacheStats
		hit       = true
	)
	if len(accountIDs) > 0 {
		statsByID, hit, err = loadAccountRecentCacheStatsPerID(
			ctx,
			accountIDs,
			groupID,
			windowMinutes,
			func(loadCtx context.Context, missedIDs []int64) (map[int64]*usagestats.AccountCacheStats, error) {
				if h.accountUsageService == nil {
					empty := make(map[int64]*usagestats.AccountCacheStats, len(missedIDs))
					for _, id := range missedIDs {
						empty[id] = &usagestats.AccountCacheStats{}
					}
					return empty, nil
				}
				return h.accountUsageService.GetRecentCacheStatsBatch(loadCtx, missedIDs, groupID, windowMinutes)
			},
		)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
	}

	summary := GroupCacheSummaryAggregate{
		TotalAccounts: len(visibleAccounts),
	}
	items := make([]GroupCacheSummaryAccount, 0, len(visibleAccounts))
	for _, acc := range visibleAccounts {
		st := statsByID[acc.ID]
		if st == nil {
			st = &usagestats.AccountCacheStats{}
		}
		lowCache := st.Requests >= accountCacheStatsLowRateMinReqs &&
			st.CacheRate != nil &&
			*st.CacheRate < accountCacheStatsLowRateThreshold

		if st.Requests > 0 {
			summary.ActiveAccounts++
			summary.Requests += st.Requests
			summary.CacheHitRequests += st.CacheHitRequests
			summary.InputTokens += st.InputTokens
			summary.CacheReadTokens += st.CacheReadTokens
			summary.CacheCreationTokens += st.CacheCreationTokens
			if lowCache {
				summary.LowCacheAccounts++
			}
		} else {
			summary.IdleAccounts++
		}

		items = append(items, GroupCacheSummaryAccount{
			AccountID:           acc.ID,
			Name:                acc.Name,
			Platform:            acc.Platform,
			Type:                acc.Type,
			Status:              acc.Status,
			Schedulable:         acc.Schedulable,
			Priority:            acc.Priority,
			Requests:            st.Requests,
			CacheHitRequests:    st.CacheHitRequests,
			InputTokens:         st.InputTokens,
			CacheReadTokens:     st.CacheReadTokens,
			CacheCreationTokens: st.CacheCreationTokens,
			CacheRate:           st.CacheRate,
			RequestHitRate:      st.RequestHitRate,
			LowCache:            lowCache,
		})
	}
	summary.CacheRate = usagestats.ComputeCacheRate(
		summary.InputTokens,
		summary.CacheCreationTokens,
		summary.CacheReadTokens,
	)
	summary.RequestHitRate = usagestats.ComputeRequestHitRate(
		summary.CacheHitRequests,
		summary.Requests,
	)

	// Deterministic default order: active accounts by request volume desc, then idle accounts by ID asc.
	sort.SliceStable(items, func(i, j int) bool {
		if items[i].Requests != items[j].Requests {
			return items[i].Requests > items[j].Requests
		}
		return items[i].AccountID < items[j].AccountID
	})

	groupMeta := gin.H{
		"id":       group.ID,
		"name":     group.Name,
		"platform": group.Platform,
	}
	etagPayload := gin.H{
		"window_minutes": windowMinutes,
		"group":          groupMeta,
		"summary":        summary,
		"accounts":       items,
	}
	etag := buildETagFromAny(etagPayload)
	if etag != "" {
		c.Header("ETag", etag)
		c.Header("Vary", "If-None-Match")
		if ifNoneMatchMatched(c.GetHeader("If-None-Match"), etag) {
			c.Status(http.StatusNotModified)
			return
		}
	}
	c.Header("X-Snapshot-Cache", cacheStatusValue(hit))
	response.Success(c, gin.H{
		"window_minutes": windowMinutes,
		"group":          groupMeta,
		"summary":        summary,
		"accounts":       items,
		"computed_at":    time.Now().UTC().Format(time.RFC3339),
	})
}
