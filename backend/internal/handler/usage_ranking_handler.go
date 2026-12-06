package handler

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"golang.org/x/sync/singleflight"
)

const (
	userUsageRankingCacheTTL        = 30 * time.Second
	userUsageRankingCacheMaxEntries = 512
	userUsageRankingMaxRangeDays    = 31
	userUsageRankingDefaultLimit    = 50
	userUsageRankingMaxLimit        = 100
	userUsageRankingQueryTimeout    = 8 * time.Second
)

type userUsageRankingCacheEntry struct {
	items     []usagestats.UserBreakdownItem
	expiresAt time.Time
}

type userUsageRankingCache struct {
	mu      sync.RWMutex
	entries map[string]userUsageRankingCacheEntry
	sf      singleflight.Group
}

func newUserUsageRankingCache() *userUsageRankingCache {
	return &userUsageRankingCache{
		entries: make(map[string]userUsageRankingCacheEntry, 32),
	}
}

func (c *userUsageRankingCache) get(key string, now time.Time) ([]usagestats.UserBreakdownItem, bool) {
	c.mu.RLock()
	entry, ok := c.entries[key]
	c.mu.RUnlock()
	if !ok || !now.Before(entry.expiresAt) {
		return nil, false
	}
	return entry.items, true
}

func (c *userUsageRankingCache) set(key string, items []usagestats.UserBreakdownItem, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]userUsageRankingCacheEntry, 32)
	}
	if len(c.entries) >= userUsageRankingCacheMaxEntries {
		if _, exists := c.entries[key]; !exists {
			for k, e := range c.entries {
				if !now.Before(e.expiresAt) {
					delete(c.entries, k)
				}
			}
			if len(c.entries) >= userUsageRankingCacheMaxEntries {
				var oldestKey string
				var oldest time.Time
				for k, e := range c.entries {
					if oldestKey == "" || e.expiresAt.Before(oldest) {
						oldestKey = k
						oldest = e.expiresAt
					}
				}
				if oldestKey != "" {
					delete(c.entries, oldestKey)
				}
			}
		}
	}
	copied := make([]usagestats.UserBreakdownItem, len(items))
	copy(copied, items)
	c.entries[key] = userUsageRankingCacheEntry{
		items:     copied,
		expiresAt: now.Add(userUsageRankingCacheTTL),
	}
}

func (h *UsageHandler) getRankingCache() *userUsageRankingCache {
	h.rankingCacheOnce.Do(func() {
		if h.rankingCache == nil {
			h.rankingCache = newUserUsageRankingCache()
		}
	})
	return h.rankingCache
}

// userUsageRankingItemDTO is the privacy-hardened public leaderboard row sent to
// end users. It NEVER contains peer user_id, raw email, username, or account_cost.
type userUsageRankingItemDTO struct {
	Rank         int     `json:"rank"`
	DisplayLabel string  `json:"display_label"`
	IsSelf       bool    `json:"is_self"`
	Requests     int64   `json:"requests"`
	InputTokens  int64   `json:"input_tokens"`
	OutputTokens int64   `json:"output_tokens"`
	CacheTokens  int64   `json:"cache_tokens"`
	TotalTokens  int64   `json:"total_tokens"`
	ActualCost   float64 `json:"actual_cost"`
}

// DashboardRanking returns a privacy-masked, tenant-scoped usage leaderboard for
// authenticated end users when explicitly enabled by the main site or subsite.
// GET /api/v1/usage/dashboard/ranking
func (h *UsageHandler) DashboardRanking(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	if h.usageService == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}

	ctx := c.Request.Context()
	// 1. Resolve viewer tenant and enforce fail-closed feature gate.
	tenantSubsiteID, allowed, gateErr := h.resolveViewerUsageRankingScope(ctx, subject.UserID)
	if gateErr != nil {
		response.ErrorFrom(c, gateErr)
		return
	}
	if !allowed {
		response.ErrorFrom(c, infraerrors.Forbidden("USAGE_RANKING_DISABLED", "Usage ranking is not enabled"))
		return
	}

	// 2. Parse & bound date range (max 31 days).
	startTime, endTime, rangeErr := parseUserRankingDateRange(c)
	if rangeErr != nil {
		response.BadRequest(c, rangeErr.Error())
		return
	}

	// 3. Validate optional group_id strictly against viewer's available groups.
	var groupID int64
	if rawGroupID := strings.TrimSpace(c.Query("group_id")); rawGroupID != "" {
		gid, err := strconv.ParseInt(rawGroupID, 10, 64)
		if err != nil || gid <= 0 {
			response.BadRequest(c, "Invalid group_id")
			return
		}
		if h.apiKeyService == nil {
			response.ErrorFrom(c, service.ErrServiceUnavailable)
			return
		}
		groups, err := h.apiKeyService.GetAvailableGroups(ctx, subject.UserID)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		authorized := false
		for i := range groups {
			if groups[i].ID == gid {
				authorized = true
				break
			}
		}
		if !authorized {
			response.Forbidden(c, "Group not available")
			return
		}
		groupID = gid
	}

	model := strings.TrimSpace(c.Query("model"))
	if len(model) > 128 {
		response.BadRequest(c, "Invalid model parameter")
		return
	}

	sortBy := normalizeUserRankingSortBy(c.Query("sort_by"))
	limit := userUsageRankingDefaultLimit
	if rawLimit := strings.TrimSpace(c.Query("limit")); rawLimit != "" {
		n, err := strconv.Atoi(rawLimit)
		if err != nil || n <= 0 || n > userUsageRankingMaxLimit {
			response.BadRequest(c, fmt.Sprintf("Invalid limit (1-%d)", userUsageRankingMaxLimit))
			return
		}
		limit = n
	}

	dim := usagestats.UserBreakdownDimension{
		GroupID:   groupID,
		Model:     model,
		ModelType: usagestats.ModelSourceRequested,
		SortBy:    sortBy,
	}
	tenantKey := "main"
	if tenantSubsiteID != nil && *tenantSubsiteID > 0 {
		subID := *tenantSubsiteID
		dim.UserSubsiteID = &subID
		tenantKey = fmt.Sprintf("sub:%d", subID)
	} else {
		dim.MainSiteOnly = true
	}

	cacheKey := fmt.Sprintf(
		"%s|%d|%d|%d|%s|%s|%d",
		tenantKey,
		startTime.UTC().Unix(),
		endTime.UTC().Unix(),
		groupID,
		model,
		sortBy,
		limit,
	)

	cache := h.getRankingCache()
	now := time.Now()
	rawItems, hit := cache.get(cacheKey, now)
	if !hit {
		val, err, _ := cache.sf.Do(cacheKey, func() (any, error) {
			if cached, ok := cache.get(cacheKey, time.Now()); ok {
				return cached, nil
			}
			queryCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), userUsageRankingQueryTimeout)
			defer cancel()
			loaded, loadErr := h.usageService.GetUserBreakdownStats(queryCtx, startTime, endTime, dim, limit)
			if loadErr != nil {
				return nil, loadErr
			}
			cache.set(cacheKey, loaded, time.Now())
			return loaded, nil
		})
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		rawItems, _ = val.([]usagestats.UserBreakdownItem)
	}

	// 4. Personalize masked output AFTER cache retrieval so viewer identity never pollutes cache.
	out := make([]userUsageRankingItemDTO, 0, len(rawItems))
	var selfRank *int
	for idx, item := range rawItems {
		rank := idx + 1
		isSelf := item.UserID > 0 && item.UserID == subject.UserID
		if isSelf {
			r := rank
			selfRank = &r
		}
		out = append(out, userUsageRankingItemDTO{
			Rank:         rank,
			DisplayLabel: maskEmailForPublicRanking(item.Email, rank),
			IsSelf:       isSelf,
			Requests:     item.Requests,
			InputTokens:  item.InputTokens,
			OutputTokens: item.OutputTokens,
			CacheTokens:  item.CacheTokens,
			TotalTokens:  item.TotalTokens,
			ActualCost:   item.ActualCost,
		})
	}

	response.Success(c, gin.H{
		"users":      out,
		"self_rank":  selfRank,
		"start_date": startTime.Format("2006-01-02"),
		"end_date":   endTime.Add(-time.Second).Format("2006-01-02"),
	})
}

func (h *UsageHandler) resolveViewerUsageRankingScope(ctx context.Context, userID int64) (*int64, bool, error) {
	var subsiteSvc *service.SubsiteService
	if h.apiKeyService != nil {
		subsiteSvc = h.apiKeyService.SubsiteService()
	}

	// Check active subsite host context first.
	if tenant, ok := service.SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		tid := tenant.ID
		// Also verify user is not attributed to a DIFFERENT subsite (fail-closed).
		if subsiteSvc != nil {
			userSubID, err := subsiteSvc.GetUserSubsiteIDCached(ctx, userID)
			if err != nil {
				return nil, false, err
			}
			if userSubID != nil && *userSubID > 0 && *userSubID != tid {
				return nil, false, nil
			}
			if tenant.UsageRankingPublicEnabled != nil {
				return &tid, *tenant.UsageRankingPublicEnabled, nil
			}
			return &tid, subsiteSvc.IsUsageRankingPublicEnabledForSubsite(ctx, tid), nil
		}
		return &tid, tenant.ShouldEnableUsageRankingPublic(), nil
	}

	// Main-site host: still check whether viewer belongs to a subsite so a subsite
	// user cannot query main-site rankings via the main domain.
	if subsiteSvc != nil {
		userSubID, err := subsiteSvc.GetUserSubsiteIDCached(ctx, userID)
		if err != nil {
			return nil, false, err
		}
		if userSubID != nil && *userSubID > 0 {
			sid := *userSubID
			return &sid, subsiteSvc.IsUsageRankingPublicEnabledForSubsite(ctx, sid), nil
		}
	}

	if h.settingService == nil {
		return nil, false, nil
	}
	return nil, h.settingService.IsUsageUserRankingEnabled(ctx), nil
}

func parseUserRankingDateRange(c *gin.Context) (time.Time, time.Time, error) {
	userTZ := strings.TrimSpace(c.Query("timezone"))
	now := timezone.NowInUserLocation(userTZ)
	defaultEnd := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).AddDate(0, 0, 1)
	defaultStart := defaultEnd.AddDate(0, 0, -7)

	startStr := strings.TrimSpace(c.Query("start_date"))
	endStr := strings.TrimSpace(c.Query("end_date"))
	if startStr == "" && endStr == "" {
		return defaultStart, defaultEnd, nil
	}

	var (
		startTime = defaultStart
		endTime   = defaultEnd
		err       error
	)
	if startStr != "" {
		startTime, err = parseRankingBoundaryTime(startStr, false, userTZ)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("invalid start_date")
		}
	}
	if endStr != "" {
		endTime, err = parseRankingBoundaryTime(endStr, true, userTZ)
		if err != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("invalid end_date")
		}
	}
	if !endTime.After(startTime) {
		return time.Time{}, time.Time{}, fmt.Errorf("end_date must be after start_date")
	}
	if endTime.Sub(startTime) > time.Duration(userUsageRankingMaxRangeDays+1)*24*time.Hour {
		return time.Time{}, time.Time{}, fmt.Errorf("date range cannot exceed %d days", userUsageRankingMaxRangeDays)
	}
	return startTime, endTime, nil
}

func parseRankingBoundaryTime(raw string, isEnd bool, userTZ string) (time.Time, error) {
	if len(raw) == len("2006-01-02") {
		parsed, err := timezone.ParseInUserLocation("2006-01-02", raw, userTZ)
		if err != nil {
			return time.Time{}, err
		}
		if isEnd {
			return parsed.AddDate(0, 0, 1), nil
		}
		return parsed, nil
	}
	if parsed, err := time.Parse(time.RFC3339, raw); err == nil {
		return parsed, nil
	}
	if parsed, err := timezone.ParseInUserLocation("2006-01-02T15:04:05", raw, userTZ); err == nil {
		if isEnd {
			return parsed.Add(time.Second), nil
		}
		return parsed, nil
	}
	return time.Time{}, fmt.Errorf("unsupported date format")
}

func normalizeUserRankingSortBy(raw string) string {
	switch strings.TrimSpace(raw) {
	case "requests", "input_tokens", "output_tokens", "cache_tokens", "total_tokens", "actual_cost":
		return strings.TrimSpace(raw)
	default:
		return "total_tokens"
	}
}

// maskEmailForPublicRanking irreversibly masks an email address for public
// leaderboard display so neither full local-part nor full domain is revealed.
func maskEmailForPublicRanking(email string, rank int) string {
	trimmed := strings.TrimSpace(email)
	at := strings.IndexByte(trimmed, '@')
	if at <= 0 || at >= len(trimmed)-1 {
		return fmt.Sprintf("#%d ***", rank)
	}
	localRunes := []rune(trimmed[:at])
	domain := trimmed[at+1:]

	var maskedLocal string
	switch len(localRunes) {
	case 1:
		maskedLocal = string(localRunes[0]) + "***"
	case 2:
		maskedLocal = string(localRunes[0]) + "***"
	default:
		maskedLocal = string(localRunes[0]) + "***" + string(localRunes[len(localRunes)-1])
	}

	dot := strings.LastIndexByte(domain, '.')
	var maskedDomain string
	if dot > 0 && dot < len(domain)-1 {
		hostRunes := []rune(domain[:dot])
		tld := domain[dot:]
		maskedDomain = string(hostRunes[0]) + "***" + tld
	} else {
		domainRunes := []rune(domain)
		maskedDomain = string(domainRunes[0]) + "***"
	}
	return maskedLocal + "@" + maskedDomain
}
