package handler

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/handler/admin"
	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type subsiteSelfOperatedBoundAccountDTO struct {
	AccountID      int64   `json:"account_id"`
	Name           string  `json:"name"`
	Platform       string  `json:"platform"`
	Type           string  `json:"type"`
	Status         string  `json:"status"`
	Schedulable    bool    `json:"schedulable"`
	Priority       int     `json:"priority"`
	RateMultiplier float64 `json:"rate_multiplier"`
}

type subsiteSelfOperatedGroupDTO struct {
	*dto.Group
	SubsiteID                 *int64                                `json:"subsite_id,omitempty"`
	AccountCount              int64                                 `json:"account_count"`
	ActiveAccountCount        int64                                 `json:"active_account_count"`
	CurrentConcurrency        *int                                  `json:"current_concurrency,omitempty"`
	MaxConcurrency            *int                                  `json:"max_concurrency,omitempty"`
	QualityCheckEnabled       *bool                                 `json:"quality_check_enabled,omitempty"`
	AutoPriorityByRateEnabled bool                                  `json:"auto_priority_by_rate_enabled"`
	SortOrder                 int                                   `json:"sort_order"`
	BoundAccounts             *[]subsiteSelfOperatedBoundAccountDTO `json:"bound_accounts,omitempty"`
}

func toSubsiteSelfOperatedGroupDTO(
	g *service.Group,
	includeBound bool,
	concurrencyMap ...map[int64]service.SubsiteSelfOperatedGroupConcurrency,
) subsiteSelfOperatedGroupDTO {
	out := subsiteSelfOperatedGroupDTO{
		Group:                     dto.GroupFromService(g),
		SubsiteID:                 g.SubsiteID,
		AccountCount:              g.AccountCount,
		ActiveAccountCount:        g.ActiveAccountCount,
		AutoPriorityByRateEnabled: g.AutoPriorityByRateEnabled,
		SortOrder:                 g.SortOrder,
	}
	if len(concurrencyMap) > 0 && concurrencyMap[0] != nil && g != nil {
		if stat, ok := concurrencyMap[0][g.ID]; ok {
			curr := stat.CurrentConcurrency
			maxConc := stat.MaxConcurrency
			out.CurrentConcurrency = &curr
			out.MaxConcurrency = &maxConc
		}
	}
	if includeBound || len(g.AccountGroups) > 0 {
		bound := make([]subsiteSelfOperatedBoundAccountDTO, 0, len(g.AccountGroups))
		for _, ag := range g.AccountGroups {
			if ag.Account == nil {
				continue
			}
			bound = append(bound, subsiteSelfOperatedBoundAccountDTO{
				AccountID:      ag.Account.ID,
				Name:           ag.Account.Name,
				Platform:       ag.Account.Platform,
				Type:           ag.Account.Type,
				Status:         ag.Account.Status,
				Schedulable:    ag.Account.Schedulable,
				Priority:       ag.Priority,
				RateMultiplier: ag.Account.BillingRateMultiplier(),
			})
		}
		out.BoundAccounts = &bound
	}
	return out
}

type subsiteSelfOperatedAccountDTO struct {
	*dto.Account
	CurrentConcurrency *int `json:"current_concurrency,omitempty"`
	PoolMode           bool `json:"pool_mode"`
}

func isSubsiteAccountPoolMode(acc *service.Account) bool {
	if acc == nil || acc.Credentials == nil {
		return false
	}
	v, ok := acc.Credentials["pool_mode"].(bool)
	return ok && v
}

func toSubsiteSelfOperatedAccountDTO(acc *service.Account, concurrencyMap map[int64]int, hasConcurrency bool) subsiteSelfOperatedAccountDTO {
	accountDTO := dto.AccountFromService(acc)
	if accountDTO != nil {
		if accountDTO.ErrorMessage != "" {
			accountDTO.ErrorMessage = service.SanitizeSubsiteErrorMessage(accountDTO.ErrorMessage)
		}
		if strings.TrimSpace(accountDTO.TempUnschedulableReason) != "" {
			accountDTO.TempUnschedulableReason = service.SanitizeSubsiteErrorMessage(accountDTO.TempUnschedulableReason)
		}
		if accountDTO.Extra != nil {
			accountDTO.Extra = service.SanitizeSubsiteSelfOperatedExtra(accountDTO.Extra)
		}
	}
	out := subsiteSelfOperatedAccountDTO{
		Account:  accountDTO,
		PoolMode: isSubsiteAccountPoolMode(acc),
	}
	if hasConcurrency && acc != nil {
		v := concurrencyMap[acc.ID]
		out.CurrentConcurrency = &v
	}
	return out
}

func parseSelfOperatedAccountListFilter(c *gin.Context) (pagination.PaginationParams, service.SubsiteAccountListFilter, error) {
	page, pageSize := response.ParsePagination(c)
	search := strings.TrimSpace(c.Query("search"))
	if runes := []rune(search); len(runes) > 100 {
		search = strings.TrimSpace(string(runes[:100]))
	}
	var groupID int64
	groupRaw := strings.TrimSpace(c.Query("group_id"))
	if groupRaw == "" {
		groupRaw = strings.TrimSpace(c.Query("group"))
	}
	if groupRaw != "" {
		if strings.EqualFold(groupRaw, "ungrouped") {
			groupID = service.AccountListGroupUngrouped
		} else {
			parsedGroupID, parseErr := strconv.ParseInt(groupRaw, 10, 64)
			if parseErr != nil || parsedGroupID < 0 {
				return pagination.PaginationParams{}, service.SubsiteAccountListFilter{}, infraerrors.BadRequest("INVALID_GROUP_FILTER", "invalid group_id filter")
			}
			groupID = parsedGroupID
		}
	}
	params := pagination.PaginationParams{
		Page:      page,
		PageSize:  pageSize,
		SortBy:    strings.TrimSpace(c.Query("sort_by")),
		SortOrder: strings.TrimSpace(c.Query("sort_order")),
	}
	hasUpstreamBalance := false
	switch strings.ToLower(strings.TrimSpace(c.Query("has_upstream_balance"))) {
	case "1", "true", "yes", "on":
		hasUpstreamBalance = true
	}
	filter := service.SubsiteAccountListFilter{
		Platform:           strings.TrimSpace(c.Query("platform")),
		AccountType:        strings.TrimSpace(c.Query("type")),
		Status:             strings.TrimSpace(c.Query("status")),
		Search:             search,
		GroupID:            groupID,
		UpstreamHost:       service.NormalizeAccountUpstreamHostFilter(c.Query("upstream_host")),
		HasUpstreamBalance: hasUpstreamBalance,
	}
	return params, filter, nil
}

// --- Self-Operated Accounts CRUD ---

// ListSelfOperatedAccounts GET /api/v1/subsite-admin/self-operated/accounts
func (h *SubsiteAdminHandler) ListSelfOperatedAccounts(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	params, filter, err := parseSelfOperatedAccountListFilter(c)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	items, pageRes, err := h.consoleSvc.ListOwnerSelfOperatedAccountsWithFilters(
		c.Request.Context(),
		subsite,
		params,
		filter,
	)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	concurrencyMap, hasConcurrency := h.consoleSvc.LoadOwnerSelfOperatedAccountsConcurrency(c.Request.Context(), items)
	out := make([]subsiteSelfOperatedAccountDTO, 0, len(items))
	for i := range items {
		out = append(out, toSubsiteSelfOperatedAccountDTO(&items[i], concurrencyMap, hasConcurrency))
	}
	var total int64
	if pageRes != nil {
		total = pageRes.Total
	}
	response.Paginated(c, out, total, params.Page, params.PageSize)
}

// GetSelfOperatedAccount GET /api/v1/subsite-admin/self-operated/accounts/:id
func (h *SubsiteAdminHandler) GetSelfOperatedAccount(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	accountID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	acc, err := h.consoleSvc.GetOwnerSelfOperatedAccount(c.Request.Context(), subsite, accountID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	concurrencyMap, hasConcurrency := h.consoleSvc.LoadOwnerSelfOperatedAccountsConcurrency(c.Request.Context(), []service.Account{*acc})
	response.Success(c, toSubsiteSelfOperatedAccountDTO(acc, concurrencyMap, hasConcurrency))
}

// CreateSelfOperatedAccount POST /api/v1/subsite-admin/self-operated/accounts
func (h *SubsiteAdminHandler) CreateSelfOperatedAccount(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		Name                        string            `json:"name" binding:"required"`
		Notes                       *string           `json:"notes"`
		Platform                    string            `json:"platform" binding:"required"`
		Type                        string            `json:"type" binding:"required"`
		Credentials                 map[string]any    `json:"credentials" binding:"required"`
		ModelMapping                map[string]string `json:"model_mapping"`
		Extra                       map[string]any    `json:"extra"`
		Concurrency                 int               `json:"concurrency"`
		Priority                    int               `json:"priority"`
		RateMultiplier              *float64          `json:"rate_multiplier"`
		LoadFactor                  *int              `json:"load_factor"`
		ProxyID                     *int64            `json:"proxy_id"`
		GroupIDs                    []int64           `json:"group_ids"`
		ExpiresAt                   *int64            `json:"expires_at"`
		AutoPauseOnExpired          *bool             `json:"auto_pause_on_expired"`
		ProbeEnabled                *bool             `json:"probe_enabled"`
		UpstreamProbeEnabled        *bool             `json:"upstream_billing_probe_enabled"`
		RateSyncEnabled             *bool             `json:"rate_sync_enabled"`
		UpstreamRateSyncEnabled     *bool             `json:"upstream_billing_rate_sync_enabled"`
		ProbeIntervalMinutes        *int              `json:"probe_interval_minutes"`
		UpstreamProbeInterval       *int              `json:"upstream_billing_probe_interval_minutes"`
		ProbeBalanceIntervalMinutes *int              `json:"probe_balance_interval_minutes"`
		UpstreamProbeBalInterval    *int              `json:"upstream_billing_probe_balance_interval_minutes"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	firstBool := func(candidates ...*bool) *bool {
		for _, v := range candidates {
			if v != nil {
				return v
			}
		}
		return nil
	}
	firstInt := func(candidates ...*int) *int {
		for _, v := range candidates {
			if v != nil {
				return v
			}
		}
		return nil
	}
	acc, err := h.consoleSvc.CreateOwnerSelfOperatedAccount(c.Request.Context(), subsite, actorID, service.SubsiteSelfOperatedAccountCreateInput{
		Name:                        req.Name,
		Notes:                       req.Notes,
		Platform:                    req.Platform,
		Type:                        req.Type,
		Credentials:                 req.Credentials,
		ModelMapping:                req.ModelMapping,
		Extra:                       req.Extra,
		Concurrency:                 req.Concurrency,
		Priority:                    req.Priority,
		RateMultiplier:              req.RateMultiplier,
		LoadFactor:                  req.LoadFactor,
		ProxyID:                     req.ProxyID,
		GroupIDs:                    req.GroupIDs,
		ExpiresAt:                   req.ExpiresAt,
		AutoPauseOnExpired:          req.AutoPauseOnExpired,
		ProbeEnabled:                firstBool(req.ProbeEnabled, req.UpstreamProbeEnabled),
		RateSyncEnabled:             firstBool(req.RateSyncEnabled, req.UpstreamRateSyncEnabled),
		ProbeIntervalMinutes:        firstInt(req.ProbeIntervalMinutes, req.UpstreamProbeInterval),
		ProbeBalanceIntervalMinutes: firstInt(req.ProbeBalanceIntervalMinutes, req.UpstreamProbeBalInterval),
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.self_operated_account.create", "account", strconv.FormatInt(acc.ID, 10), map[string]any{
		"name":     acc.Name,
		"platform": acc.Platform,
		"type":     acc.Type,
	}, ip.GetClientIP(c))
	response.Success(c, toSubsiteSelfOperatedAccountDTO(acc, nil, false))
}

// UpdateSelfOperatedAccount PUT /api/v1/subsite-admin/self-operated/accounts/:id
func (h *SubsiteAdminHandler) UpdateSelfOperatedAccount(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	accountID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	var req struct {
		Name                        *string                `json:"name"`
		Notes                       *string                `json:"notes"`
		Type                        *string                `json:"type"`
		Credentials                 map[string]any         `json:"credentials"`
		ModelMapping                *map[string]string     `json:"model_mapping"`
		Extra                       map[string]any         `json:"extra"`
		Concurrency                 *int                   `json:"concurrency"`
		Priority                    *int                   `json:"priority"`
		RateMultiplier              *float64               `json:"rate_multiplier"`
		LoadFactor                  *int                   `json:"load_factor"`
		Status                      *string                `json:"status"`
		Schedulable                 *bool                  `json:"schedulable"`
		ProxyID                     dto.NullableInt64Field `json:"proxy_id"`
		ClearProxy                  bool                   `json:"clear_proxy"`
		GroupIDs                    *[]int64               `json:"group_ids"`
		ExpiresAt                   *int64                 `json:"expires_at"`
		AutoPauseOnExpired          *bool                  `json:"auto_pause_on_expired"`
		ProbeEnabled                *bool                  `json:"probe_enabled"`
		UpstreamProbeEnabled        *bool                  `json:"upstream_billing_probe_enabled"`
		RateSyncEnabled             *bool                  `json:"rate_sync_enabled"`
		UpstreamRateSyncEnabled     *bool                  `json:"upstream_billing_rate_sync_enabled"`
		ProbeIntervalMinutes        *int                   `json:"probe_interval_minutes"`
		UpstreamProbeInterval       *int                   `json:"upstream_billing_probe_interval_minutes"`
		ProbeBalanceIntervalMinutes *int                   `json:"probe_balance_interval_minutes"`
		UpstreamProbeBalInterval    *int                   `json:"upstream_billing_probe_balance_interval_minutes"`
		SkipAutoProbe               *bool                  `json:"skip_auto_probe"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	firstBool := func(candidates ...*bool) *bool {
		for _, v := range candidates {
			if v != nil {
				return v
			}
		}
		return nil
	}
	firstInt := func(candidates ...*int) *int {
		for _, v := range candidates {
			if v != nil {
				return v
			}
		}
		return nil
	}
	acc, err := h.consoleSvc.UpdateOwnerSelfOperatedAccount(c.Request.Context(), subsite, accountID, service.SubsiteSelfOperatedAccountUpdateInput{
		Name:           req.Name,
		Notes:          req.Notes,
		Type:           req.Type,
		Credentials:    req.Credentials,
		ModelMapping:   req.ModelMapping,
		Extra:          req.Extra,
		Concurrency:    req.Concurrency,
		Priority:       req.Priority,
		RateMultiplier: req.RateMultiplier,
		LoadFactor:     req.LoadFactor,
		Status:         req.Status,
		Schedulable:    req.Schedulable,
		ProxyID: func() *int64 {
			if req.ClearProxy || (req.ProxyID.Set && (req.ProxyID.Value == nil || *req.ProxyID.Value == 0)) {
				return nil
			}
			return req.ProxyID.Value
		}(),
		ClearProxy:                  req.ClearProxy || (req.ProxyID.Set && (req.ProxyID.Value == nil || *req.ProxyID.Value == 0)),
		GroupIDs:                    req.GroupIDs,
		ExpiresAt:                   req.ExpiresAt,
		AutoPauseOnExpired:          req.AutoPauseOnExpired,
		ProbeEnabled:                firstBool(req.ProbeEnabled, req.UpstreamProbeEnabled),
		RateSyncEnabled:             firstBool(req.RateSyncEnabled, req.UpstreamRateSyncEnabled),
		ProbeIntervalMinutes:        firstInt(req.ProbeIntervalMinutes, req.UpstreamProbeInterval),
		ProbeBalanceIntervalMinutes: firstInt(req.ProbeBalanceIntervalMinutes, req.UpstreamProbeBalInterval),
		SkipAutoProbe:               req.SkipAutoProbe,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.self_operated_account.update", "account", strconv.FormatInt(acc.ID, 10), map[string]any{
		"name":   acc.Name,
		"status": acc.Status,
	}, ip.GetClientIP(c))
	response.Success(c, toSubsiteSelfOperatedAccountDTO(acc, nil, false))
}

// ToggleSelfOperatedAccountStatus PATCH /api/v1/subsite-admin/self-operated/accounts/:id/status
func (h *SubsiteAdminHandler) ToggleSelfOperatedAccountStatus(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	accountID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	var req struct {
		Status      *string `json:"status"`
		Schedulable *bool   `json:"schedulable"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	acc, err := h.consoleSvc.ToggleOwnerSelfOperatedAccountStatus(c.Request.Context(), subsite, accountID, req.Status, req.Schedulable)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.self_operated_account.status", "account", strconv.FormatInt(acc.ID, 10), map[string]any{
		"status":      acc.Status,
		"schedulable": acc.Schedulable,
	}, ip.GetClientIP(c))
	response.Success(c, toSubsiteSelfOperatedAccountDTO(acc, nil, false))
}

// DeleteSelfOperatedAccount DELETE /api/v1/subsite-admin/self-operated/accounts/:id
func (h *SubsiteAdminHandler) DeleteSelfOperatedAccount(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	accountID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	if err := h.consoleSvc.DeleteOwnerSelfOperatedAccount(c.Request.Context(), subsite, accountID); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.self_operated_account.delete", "account", strconv.FormatInt(accountID, 10), map[string]any{}, ip.GetClientIP(c))
	response.Success(c, gin.H{"message": "Self-operated account deleted"})
}

// --- Self-Operated Groups CRUD, Account Binding & Funding Mode Switch ---

// ListSelfOperatedGroups GET /api/v1/subsite-admin/self-operated/groups
func (h *SubsiteAdminHandler) ListSelfOperatedGroups(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	page, pageSize := response.ParsePagination(c)
	items, pageRes, err := h.consoleSvc.ListOwnerSelfOperatedGroups(
		c.Request.Context(),
		subsite,
		pagination.PaginationParams{Page: page, PageSize: pageSize},
		strings.TrimSpace(c.Query("platform")),
		strings.TrimSpace(c.Query("status")),
		strings.TrimSpace(c.Query("search")),
	)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	concurrencyMap, hasConcurrency := h.consoleSvc.LoadOwnerSelfOperatedGroupsConcurrency(c.Request.Context(), subsite, items)
	var qualityStatuses map[int64]*service.GroupQualityStatus
	if h.groupQualityCheckSvc != nil {
		if statuses, statusErr := h.groupQualityCheckSvc.ListGroupStatusesReadOnly(c.Request.Context()); statusErr == nil {
			qualityStatuses = statuses
		}
	}
	out := make([]subsiteSelfOperatedGroupDTO, 0, len(items))
	for i := range items {
		var row subsiteSelfOperatedGroupDTO
		if hasConcurrency {
			row = toSubsiteSelfOperatedGroupDTO(&items[i], false, concurrencyMap)
		} else {
			row = toSubsiteSelfOperatedGroupDTO(&items[i], false)
		}
		if qualityStatuses != nil {
			enabled := false
			if st, ok := qualityStatuses[items[i].ID]; ok && st != nil {
				enabled = st.Enabled
			}
			row.QualityCheckEnabled = &enabled
		}
		out = append(out, row)
	}
	var total int64
	if pageRes != nil {
		total = pageRes.Total
	}
	response.Paginated(c, out, total, page, pageSize)
}

// GetSelfOperatedGroup GET /api/v1/subsite-admin/self-operated/groups/:id
func (h *SubsiteAdminHandler) GetSelfOperatedGroup(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	groupID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	grp, err := h.consoleSvc.GetOwnerSelfOperatedGroup(c.Request.Context(), subsite, groupID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	concurrencyMap, hasConcurrency := h.consoleSvc.LoadOwnerSelfOperatedGroupsConcurrency(c.Request.Context(), subsite, []service.Group{*grp})
	var row subsiteSelfOperatedGroupDTO
	if hasConcurrency {
		row = toSubsiteSelfOperatedGroupDTO(grp, true, concurrencyMap)
	} else {
		row = toSubsiteSelfOperatedGroupDTO(grp, true)
	}
	if h.groupQualityCheckSvc != nil {
		if st, statusErr := h.groupQualityCheckSvc.GetGroupStatus(c.Request.Context(), grp.ID); statusErr == nil && st != nil {
			enabled := st.Enabled
			row.QualityCheckEnabled = &enabled
		}
	}
	response.Success(c, row)
}

// CreateSelfOperatedGroup POST /api/v1/subsite-admin/self-operated/groups
func (h *SubsiteAdminHandler) CreateSelfOperatedGroup(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		Name                           string                        `json:"name" binding:"required"`
		Description                    string                        `json:"description"`
		Platform                       string                        `json:"platform" binding:"required"`
		RateMultiplier                 float64                       `json:"rate_multiplier"`
		IsExclusive                    bool                          `json:"is_exclusive"`
		SelfOperatedFundingMode        string                        `json:"self_operated_funding_mode"`
		FundingMode                    string                        `json:"funding_mode"`
		DailyLimitUSD                  *float64                      `json:"daily_limit_usd"`
		WeeklyLimitUSD                 *float64                      `json:"weekly_limit_usd"`
		MonthlyLimitUSD                *float64                      `json:"monthly_limit_usd"`
		AllowImageGeneration           *bool                         `json:"allow_image_generation"`
		AllowBatchImageGeneration      bool                          `json:"allow_batch_image_generation"`
		ImageRateIndependent           bool                          `json:"image_rate_independent"`
		ImageRateMultiplier            *float64                      `json:"image_rate_multiplier"`
		ImagePrice1K                   *float64                      `json:"image_price_1k"`
		ImagePrice2K                   *float64                      `json:"image_price_2k"`
		ImagePrice4K                   *float64                      `json:"image_price_4k"`
		VideoPrice480P                 *float64                      `json:"video_price_480p"`
		VideoPrice720P                 *float64                      `json:"video_price_720p"`
		VideoPrice1080P                *float64                      `json:"video_price_1080p"`
		VideoModelPrices               map[string]map[string]float64 `json:"video_model_prices"`
		SearchPricePer1k               *float64                      `json:"search_price_per_1k"`
		SupportedModelScopes           []string                      `json:"supported_model_scopes"`
		LongContextPricingEnabled      *bool                         `json:"long_context_pricing_enabled"`
		AutoPriorityByRateEnabled      bool                          `json:"auto_priority_by_rate_enabled"`
		CrossProtocolConversionEnabled bool                          `json:"cross_protocol_conversion_enabled"`
		AllowMessagesDispatch          bool                          `json:"allow_messages_dispatch"`
		CCSPreferredModel              string                        `json:"ccs_preferred_model"`
		SortOrder                      *int                          `json:"sort_order"`
		AccountIDs                     []int64                       `json:"account_ids"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	mode := strings.TrimSpace(req.SelfOperatedFundingMode)
	if mode == "" {
		mode = strings.TrimSpace(req.FundingMode)
	}
	grp, err := h.consoleSvc.CreateOwnerSelfOperatedGroup(c.Request.Context(), subsite, service.SubsiteSelfOperatedGroupCreateInput{
		Name:                           req.Name,
		Description:                    req.Description,
		Platform:                       req.Platform,
		RateMultiplier:                 req.RateMultiplier,
		IsExclusive:                    req.IsExclusive,
		SelfOperatedFundingMode:        mode,
		DailyLimitUSD:                  req.DailyLimitUSD,
		WeeklyLimitUSD:                 req.WeeklyLimitUSD,
		MonthlyLimitUSD:                req.MonthlyLimitUSD,
		AllowImageGeneration:           req.AllowImageGeneration,
		AllowBatchImageGeneration:      req.AllowBatchImageGeneration,
		ImageRateIndependent:           req.ImageRateIndependent,
		ImageRateMultiplier:            req.ImageRateMultiplier,
		ImagePrice1K:                   req.ImagePrice1K,
		ImagePrice2K:                   req.ImagePrice2K,
		ImagePrice4K:                   req.ImagePrice4K,
		VideoPrice480P:                 req.VideoPrice480P,
		VideoPrice720P:                 req.VideoPrice720P,
		VideoPrice1080P:                req.VideoPrice1080P,
		VideoModelPrices:               req.VideoModelPrices,
		SearchPricePer1k:               req.SearchPricePer1k,
		SupportedModelScopes:           req.SupportedModelScopes,
		LongContextPricingEnabled:      req.LongContextPricingEnabled,
		AutoPriorityByRateEnabled:      req.AutoPriorityByRateEnabled,
		CrossProtocolConversionEnabled: req.CrossProtocolConversionEnabled,
		AllowMessagesDispatch:          req.AllowMessagesDispatch,
		CCSPreferredModel:              req.CCSPreferredModel,
		SortOrder:                      req.SortOrder,
		AccountIDs:                     req.AccountIDs,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.self_operated_group.create", "group", strconv.FormatInt(grp.ID, 10), map[string]any{
		"name":                              grp.Name,
		"platform":                          grp.Platform,
		"funding_mode":                      grp.SelfOperatedFundingMode,
		"search_price_per_1k":               grp.SearchPricePer1k,
		"cross_protocol_conversion_enabled": grp.CrossProtocolConversionEnabled,
		"allow_messages_dispatch":           grp.AllowMessagesDispatch,
	}, ip.GetClientIP(c))
	response.Success(c, toSubsiteSelfOperatedGroupDTO(grp, true))
}

// UpdateSelfOperatedGroup PUT /api/v1/subsite-admin/self-operated/groups/:id
func (h *SubsiteAdminHandler) UpdateSelfOperatedGroup(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	groupID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	var req struct {
		Name                           *string                       `json:"name"`
		Description                    optionalNullableString        `json:"description"`
		Platform                       *string                       `json:"platform"`
		RateMultiplier                 *float64                      `json:"rate_multiplier"`
		IsExclusive                    *bool                         `json:"is_exclusive"`
		Status                         *string                       `json:"status"`
		SelfOperatedFundingMode        *string                       `json:"self_operated_funding_mode"`
		FundingMode                    *string                       `json:"funding_mode"`
		DailyLimitUSD                  *float64                      `json:"daily_limit_usd"`
		WeeklyLimitUSD                 *float64                      `json:"weekly_limit_usd"`
		MonthlyLimitUSD                *float64                      `json:"monthly_limit_usd"`
		AllowImageGeneration           *bool                         `json:"allow_image_generation"`
		AllowBatchImageGeneration      *bool                         `json:"allow_batch_image_generation"`
		ImageRateIndependent           *bool                         `json:"image_rate_independent"`
		ImageRateMultiplier            *float64                      `json:"image_rate_multiplier"`
		ImagePrice1K                   optionalNullableFloat64       `json:"image_price_1k"`
		ImagePrice2K                   optionalNullableFloat64       `json:"image_price_2k"`
		ImagePrice4K                   optionalNullableFloat64       `json:"image_price_4k"`
		VideoPrice480P                 optionalNullableFloat64       `json:"video_price_480p"`
		VideoPrice720P                 optionalNullableFloat64       `json:"video_price_720p"`
		VideoPrice1080P                optionalNullableFloat64       `json:"video_price_1080p"`
		VideoModelPrices               map[string]map[string]float64 `json:"video_model_prices"`
		SearchPricePer1k               optionalNullableFloat64       `json:"search_price_per_1k"`
		SupportedModelScopes           *[]string                     `json:"supported_model_scopes"`
		LongContextPricingEnabled      *bool                         `json:"long_context_pricing_enabled"`
		AutoPriorityByRateEnabled      *bool                         `json:"auto_priority_by_rate_enabled"`
		CrossProtocolConversionEnabled *bool                         `json:"cross_protocol_conversion_enabled"`
		AllowMessagesDispatch          *bool                         `json:"allow_messages_dispatch"`
		CCSPreferredModel              optionalNullableString        `json:"ccs_preferred_model"`
		SortOrder                      *int                          `json:"sort_order"`
		FallbackGroupID                *int64                        `json:"fallback_group_id"`
		FallbackGroupIDOnInvalidReq    *int64                        `json:"fallback_group_id_on_invalid_request"`
		ModelRouting                   map[string][]int64            `json:"model_routing"`
		CopyAccountsFromGroupIDs       []int64                       `json:"copy_accounts_from_group_ids"`
		SubscriptionType               *string                       `json:"subscription_type"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	mode := req.SelfOperatedFundingMode
	if mode == nil {
		mode = req.FundingMode
	}
	var descriptionPtr *string
	if req.Description.Set {
		desc := req.Description.Value
		descriptionPtr = &desc
	}
	var ccsPreferredModelPtr *string
	if req.CCSPreferredModel.Set {
		model := req.CCSPreferredModel.Value
		ccsPreferredModelPtr = &model
	}
	grp, err := h.consoleSvc.UpdateOwnerSelfOperatedGroup(c.Request.Context(), subsite, groupID, service.SubsiteSelfOperatedGroupUpdateInput{
		Name:                           req.Name,
		Description:                    descriptionPtr,
		Platform:                       req.Platform,
		RateMultiplier:                 req.RateMultiplier,
		IsExclusive:                    req.IsExclusive,
		Status:                         req.Status,
		SelfOperatedFundingMode:        mode,
		DailyLimitUSD:                  req.DailyLimitUSD,
		WeeklyLimitUSD:                 req.WeeklyLimitUSD,
		MonthlyLimitUSD:                req.MonthlyLimitUSD,
		AllowImageGeneration:           req.AllowImageGeneration,
		AllowBatchImageGeneration:      req.AllowBatchImageGeneration,
		ImageRateIndependent:           req.ImageRateIndependent,
		ImageRateMultiplier:            req.ImageRateMultiplier,
		ImagePrice1K:                   req.ImagePrice1K.Value,
		ImagePrice1KSet:                req.ImagePrice1K.Set,
		ImagePrice2K:                   req.ImagePrice2K.Value,
		ImagePrice2KSet:                req.ImagePrice2K.Set,
		ImagePrice4K:                   req.ImagePrice4K.Value,
		ImagePrice4KSet:                req.ImagePrice4K.Set,
		VideoPrice480P:                 req.VideoPrice480P.Value,
		VideoPrice480PSet:              req.VideoPrice480P.Set,
		VideoPrice720P:                 req.VideoPrice720P.Value,
		VideoPrice720PSet:              req.VideoPrice720P.Set,
		VideoPrice1080P:                req.VideoPrice1080P.Value,
		VideoPrice1080PSet:             req.VideoPrice1080P.Set,
		VideoModelPrices:               req.VideoModelPrices,
		SearchPricePer1k:               req.SearchPricePer1k.Value,
		SearchPricePer1kSet:            req.SearchPricePer1k.Set,
		SupportedModelScopes:           req.SupportedModelScopes,
		LongContextPricingEnabled:      req.LongContextPricingEnabled,
		AutoPriorityByRateEnabled:      req.AutoPriorityByRateEnabled,
		CrossProtocolConversionEnabled: req.CrossProtocolConversionEnabled,
		AllowMessagesDispatch:          req.AllowMessagesDispatch,
		CCSPreferredModel:              ccsPreferredModelPtr,
		SortOrder:                      req.SortOrder,
		FallbackGroupID:                req.FallbackGroupID,
		FallbackGroupIDOnInvalidReq:    req.FallbackGroupIDOnInvalidReq,
		ModelRouting:                   req.ModelRouting,
		CopyAccountsFromGroupIDs:       req.CopyAccountsFromGroupIDs,
		SubscriptionType:               req.SubscriptionType,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.self_operated_group.update", "group", strconv.FormatInt(grp.ID, 10), map[string]any{
		"name":                              grp.Name,
		"status":                            grp.Status,
		"funding_mode":                      grp.SelfOperatedFundingMode,
		"search_price_per_1k":               grp.SearchPricePer1k,
		"cross_protocol_conversion_enabled": grp.CrossProtocolConversionEnabled,
		"allow_messages_dispatch":           grp.AllowMessagesDispatch,
	}, ip.GetClientIP(c))
	response.Success(c, toSubsiteSelfOperatedGroupDTO(grp, true))
}

// ToggleSelfOperatedGroupStatus PATCH /api/v1/subsite-admin/self-operated/groups/:id/status
func (h *SubsiteAdminHandler) ToggleSelfOperatedGroupStatus(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	groupID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	var req struct {
		Status string `json:"status" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	grp, err := h.consoleSvc.ToggleOwnerSelfOperatedGroupStatus(c.Request.Context(), subsite, groupID, req.Status)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.self_operated_group.status", "group", strconv.FormatInt(grp.ID, 10), map[string]any{
		"status": grp.Status,
	}, ip.GetClientIP(c))
	response.Success(c, toSubsiteSelfOperatedGroupDTO(grp, false))
}

// SwitchSelfOperatedGroupFundingMode PATCH /api/v1/subsite-admin/self-operated/groups/:id/funding-mode
func (h *SubsiteAdminHandler) SwitchSelfOperatedGroupFundingMode(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	groupID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	var req struct {
		SelfOperatedFundingMode string `json:"self_operated_funding_mode"`
		FundingMode             string `json:"funding_mode"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	mode := strings.TrimSpace(req.SelfOperatedFundingMode)
	if mode == "" {
		mode = strings.TrimSpace(req.FundingMode)
	}
	grp, err := h.consoleSvc.SwitchOwnerSelfOperatedGroupFundingMode(c.Request.Context(), subsite, groupID, mode)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.self_operated_group.funding_mode", "group", strconv.FormatInt(grp.ID, 10), map[string]any{
		"funding_mode": grp.SelfOperatedFundingMode,
	}, ip.GetClientIP(c))
	response.Success(c, toSubsiteSelfOperatedGroupDTO(grp, false))
}

// PreviewSelfOperatedGroupAutoPriority GET /api/v1/subsite-admin/self-operated/groups/:id/auto-priority/preview
func (h *SubsiteAdminHandler) PreviewSelfOperatedGroupAutoPriority(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	groupID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	result, err := h.consoleSvc.PreviewOwnerSelfOperatedGroupAutoPriorityByRate(c.Request.Context(), subsite, groupID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, result)
}

// AutoConfigureSelfOperatedGroupPriority POST /api/v1/subsite-admin/self-operated/groups/:id/auto-priority
func (h *SubsiteAdminHandler) AutoConfigureSelfOperatedGroupPriority(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	groupID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	var req struct {
		DryRun bool `json:"dry_run"`
	}
	if c.Request != nil && c.Request.Body != nil {
		if bindErr := c.ShouldBindJSON(&req); bindErr != nil && !errors.Is(bindErr, io.EOF) {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
			return
		}
	}
	if req.DryRun {
		result, err := h.consoleSvc.PreviewOwnerSelfOperatedGroupAutoPriorityByRate(c.Request.Context(), subsite, groupID)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		response.Success(c, result)
		return
	}
	result, err := h.consoleSvc.AutoConfigureOwnerSelfOperatedGroupPriorityByRate(c.Request.Context(), subsite, groupID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.self_operated_group.auto_priority", "group", strconv.FormatInt(groupID, 10), map[string]any{
		"total_accounts": result.TotalAccounts,
		"changed_count":  result.ChangedCount,
		"updated_count":  result.UpdatedCount,
	}, ip.GetClientIP(c))
	response.Success(c, result)
}

// BindSelfOperatedGroupAccounts PUT /api/v1/subsite-admin/self-operated/groups/:id/accounts
func (h *SubsiteAdminHandler) BindSelfOperatedGroupAccounts(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	groupID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	var req struct {
		AccountIDs []int64 `json:"account_ids"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	boundIDs, err := h.consoleSvc.BindOwnerSelfOperatedGroupAccounts(c.Request.Context(), subsite, groupID, req.AccountIDs)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.self_operated_group.bind_accounts", "group", strconv.FormatInt(groupID, 10), map[string]any{
		"account_ids": boundIDs,
	}, ip.GetClientIP(c))
	response.Success(c, gin.H{
		"group_id":    groupID,
		"account_ids": boundIDs,
	})
}

// DeleteSelfOperatedGroup DELETE /api/v1/subsite-admin/self-operated/groups/:id
func (h *SubsiteAdminHandler) DeleteSelfOperatedGroup(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	groupID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	if err := h.consoleSvc.DeleteOwnerSelfOperatedGroup(c.Request.Context(), subsite, groupID); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.self_operated_group.delete", "group", strconv.FormatInt(groupID, 10), map[string]any{}, ip.GetClientIP(c))
	response.Success(c, gin.H{"message": "Self-operated group deleted"})
}

// DuplicateSelfOperatedAccount POST /api/v1/subsite-admin/self-operated/accounts/:id/duplicate
func (h *SubsiteAdminHandler) DuplicateSelfOperatedAccount(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	accountID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if c.Request != nil && c.Request.Body != nil {
		if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
			return
		}
	}
	idempotencyKey := c.GetHeader("Idempotency-Key")
	execute := func(ctx context.Context) (any, error) {
		dup, err := h.consoleSvc.DuplicateOwnerSelfOperatedAccount(ctx, subsite, actorID, accountID, req.Name, idempotencyKey)
		if err != nil {
			return nil, err
		}
		h.consoleSvc.RecordAuditLog(ctx, subsite.ID, actorID, "subsite.self_operated_account.duplicate", "account", strconv.FormatInt(dup.ID, 10), map[string]any{
			"source_id": accountID,
			"new_id":    dup.ID,
			"name":      dup.Name,
		}, ip.GetClientIP(c))
		return toSubsiteSelfOperatedAccountDTO(dup, nil, false), nil
	}

	if coordinator := service.DefaultIdempotencyCoordinator(); coordinator != nil {
		actorScope := "subsite:" + strconv.FormatInt(subsite.ID, 10) + ":user:" + strconv.FormatInt(actorID, 10)
		result, err := coordinator.Execute(c.Request.Context(), service.IdempotencyExecuteOptions{
			Scope:          "subsite." + strconv.FormatInt(subsite.ID, 10) + ".self_operated_accounts.duplicate",
			ActorScope:     actorScope,
			Method:         c.Request.Method,
			Route:          c.FullPath(),
			IdempotencyKey: idempotencyKey,
			Payload: struct {
				SubsiteID int64  `json:"subsite_id"`
				AccountID int64  `json:"account_id"`
				Name      string `json:"name,omitempty"`
			}{
				SubsiteID: subsite.ID,
				AccountID: accountID,
				Name:      strings.TrimSpace(req.Name),
			},
			RequireKey: false,
			TTL:        service.DefaultWriteIdempotencyTTL(),
		}, execute)
		if err != nil {
			reason := infraerrors.Reason(err)
			if reason == infraerrors.Reason(service.ErrIdempotencyInProgress) || reason == infraerrors.Reason(service.ErrIdempotencyStoreUnavail) {
				recovered, recoverErr := h.consoleSvc.RecoverDuplicateOwnerSelfOperatedAccount(c.Request.Context(), subsite, accountID, idempotencyKey)
				if recoverErr != nil {
					slog.Warn("subsite_account_duplicate_recovery_failed", "subsite_id", subsite.ID, "account_id", accountID, "reason", reason, "error", recoverErr)
				} else if recovered != nil {
					c.Header("X-Idempotency-Recovered", "true")
					response.Success(c, toSubsiteSelfOperatedAccountDTO(recovered, nil, false))
					return
				}
			}
			if retryAfter := service.RetryAfterSecondsFromError(err); retryAfter > 0 {
				c.Header("Retry-After", strconv.Itoa(retryAfter))
			}
			response.ErrorFrom(c, err)
			return
		}
		if result != nil && result.Replayed {
			c.Header("X-Idempotency-Replayed", "true")
		}
		response.Success(c, result.Data)
		return
	}

	data, err := execute(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, data)
}

// BatchSelfOperatedAccounts POST /api/v1/subsite-admin/self-operated/accounts/batch
func (h *SubsiteAdminHandler) BatchSelfOperatedAccounts(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var raw map[string]json.RawMessage
	if err := c.ShouldBindJSON(&raw); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	var req struct {
		IDs                         []int64                    `json:"ids"`
		Action                      string                     `json:"action"`
		Schedulable                 *bool                      `json:"schedulable"`
		RateMultiplier              *float64                   `json:"rate_multiplier"`
		Concurrency                 *int                       `json:"concurrency"`
		Priority                    *int                       `json:"priority"`
		GroupIDs                    *[]int64                   `json:"group_ids"`
		ProxyID                     dto.NullableInt64Field     `json:"proxy_id"`
		ClearProxy                  bool                       `json:"clear_proxy"`
		ProbeEnabled                *bool                      `json:"probe_enabled"`
		UpstreamProbeEnabled        *bool                      `json:"upstream_billing_probe_enabled"`
		RateSyncEnabled             *bool                      `json:"rate_sync_enabled"`
		UpstreamRateSyncEnable      *bool                      `json:"upstream_billing_rate_sync_enabled"`
		ProbeIntervalMinutes        *int                       `json:"probe_interval_minutes"`
		UpstreamProbeInterval       *int                       `json:"upstream_billing_probe_interval_minutes"`
		ProbeBalanceIntervalMinutes *int                       `json:"probe_balance_interval_minutes"`
		UpstreamProbeBalInterval    *int                       `json:"upstream_billing_probe_balance_interval_minutes"`
		Updates                     map[string]json.RawMessage `json:"updates"`
	}
	rawBytes, err := json.Marshal(raw)
	if err != nil || json.Unmarshal(rawBytes, &req) != nil || len(req.IDs) == 0 || strings.TrimSpace(req.Action) == "" {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}

	act := strings.TrimSpace(strings.ToLower(req.Action))
	var res *service.SubsiteBatchUpdateResult
	if act == "batch_update" {
		for k := range raw {
			switch k {
			case "ids", "action", "updates", "rate_multiplier", "concurrency", "priority", "group_ids", "schedulable", "proxy_id", "clear_proxy",
				"probe_enabled", "upstream_billing_probe_enabled", "rate_sync_enabled", "upstream_billing_rate_sync_enabled",
				"probe_interval_minutes", "upstream_billing_probe_interval_minutes", "probe_balance_interval_minutes", "upstream_billing_probe_balance_interval_minutes":
			default:
				response.ErrorFrom(c, infraerrors.BadRequest("FORBIDDEN_BATCH_UPDATE_FIELD", "field "+k+" is not allowed in batch_update"))
				return
			}
		}
		var nested struct {
			RateMultiplier              *float64               `json:"rate_multiplier"`
			Concurrency                 *int                   `json:"concurrency"`
			Priority                    *int                   `json:"priority"`
			GroupIDs                    *[]int64               `json:"group_ids"`
			Schedulable                 *bool                  `json:"schedulable"`
			ProxyID                     dto.NullableInt64Field `json:"proxy_id"`
			ClearProxy                  bool                   `json:"clear_proxy"`
			ProbeEnabled                *bool                  `json:"probe_enabled"`
			UpstreamProbeEnabled        *bool                  `json:"upstream_billing_probe_enabled"`
			RateSyncEnabled             *bool                  `json:"rate_sync_enabled"`
			UpstreamRateSyncEnable      *bool                  `json:"upstream_billing_rate_sync_enabled"`
			ProbeIntervalMinutes        *int                   `json:"probe_interval_minutes"`
			UpstreamProbeInterval       *int                   `json:"upstream_billing_probe_interval_minutes"`
			ProbeBalanceIntervalMinutes *int                   `json:"probe_balance_interval_minutes"`
			UpstreamProbeBalInterval    *int                   `json:"upstream_billing_probe_balance_interval_minutes"`
		}
		if len(req.Updates) > 0 {
			for k := range req.Updates {
				switch k {
				case "rate_multiplier", "concurrency", "priority", "group_ids", "schedulable", "proxy_id", "clear_proxy",
					"probe_enabled", "upstream_billing_probe_enabled", "rate_sync_enabled", "upstream_billing_rate_sync_enabled",
					"probe_interval_minutes", "upstream_billing_probe_interval_minutes", "probe_balance_interval_minutes", "upstream_billing_probe_balance_interval_minutes":
				default:
					response.ErrorFrom(c, infraerrors.BadRequest("FORBIDDEN_BATCH_UPDATE_FIELD", "field "+k+" is not allowed in batch_update"))
					return
				}
			}
			updBytes, mErr := json.Marshal(req.Updates)
			if mErr != nil || json.Unmarshal(updBytes, &nested) != nil {
				response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
				return
			}
		}
		resolveBool := func(candidates ...*bool) *bool {
			for _, candidate := range candidates {
				if candidate != nil {
					return candidate
				}
			}
			return nil
		}
		resolveInt := func(candidates ...*int) *int {
			for _, candidate := range candidates {
				if candidate != nil {
					return candidate
				}
			}
			return nil
		}
		fields := service.SubsiteSelfOperatedAccountBatchUpdateFields{
			RateMultiplier:              nested.RateMultiplier,
			Concurrency:                 nested.Concurrency,
			Priority:                    nested.Priority,
			GroupIDs:                    nested.GroupIDs,
			Schedulable:                 nested.Schedulable,
			ProbeEnabled:                resolveBool(nested.ProbeEnabled, nested.UpstreamProbeEnabled, req.ProbeEnabled, req.UpstreamProbeEnabled),
			RateSyncEnabled:             resolveBool(nested.RateSyncEnabled, nested.UpstreamRateSyncEnable, req.RateSyncEnabled, req.UpstreamRateSyncEnable),
			ProbeIntervalMinutes:        resolveInt(nested.ProbeIntervalMinutes, nested.UpstreamProbeInterval, req.ProbeIntervalMinutes, req.UpstreamProbeInterval),
			ProbeBalanceIntervalMinutes: resolveInt(nested.ProbeBalanceIntervalMinutes, nested.UpstreamProbeBalInterval, req.ProbeBalanceIntervalMinutes, req.UpstreamProbeBalInterval),
			ProxyID: func() *int64 {
				if nested.ClearProxy || (nested.ProxyID.Set && (nested.ProxyID.Value == nil || *nested.ProxyID.Value == 0)) {
					return nil
				}
				return nested.ProxyID.Value
			}(),
			ClearProxy: nested.ClearProxy || (nested.ProxyID.Set && (nested.ProxyID.Value == nil || *nested.ProxyID.Value == 0)),
		}
		if fields.RateMultiplier == nil {
			fields.RateMultiplier = req.RateMultiplier
		}
		if fields.Concurrency == nil {
			fields.Concurrency = req.Concurrency
		}
		if fields.Priority == nil {
			fields.Priority = req.Priority
		}
		if fields.GroupIDs == nil {
			fields.GroupIDs = req.GroupIDs
		}
		if fields.Schedulable == nil {
			fields.Schedulable = req.Schedulable
		}
		if !fields.ClearProxy && fields.ProxyID == nil {
			if req.ClearProxy || (req.ProxyID.Set && (req.ProxyID.Value == nil || *req.ProxyID.Value == 0)) {
				fields.ClearProxy = true
			} else if req.ProxyID.Value != nil {
				fields.ProxyID = req.ProxyID.Value
			}
		}
		res, err = h.consoleSvc.BatchUpdateOwnerSelfOperatedAccounts(c.Request.Context(), subsite, req.IDs, fields)
	} else {
		res, err = h.consoleSvc.BatchOwnerSelfOperatedAccounts(c.Request.Context(), subsite, req.IDs, req.Action, req.Schedulable)
	}
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.self_operated_account.batch", "account", "batch", map[string]any{
		"action":        act,
		"total":         res.Total,
		"success_count": res.SuccessCount,
		"failed_count":  res.FailedCount,
		"success_ids":   res.SuccessIDs,
	}, ip.GetClientIP(c))
	response.Success(c, toSubsiteBatchActionResponse(res))
}

// DuplicateSelfOperatedGroup POST /api/v1/subsite-admin/self-operated/groups/:id/duplicate
func (h *SubsiteAdminHandler) DuplicateSelfOperatedGroup(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	groupID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	var req struct {
		Name string `json:"name"`
	}
	if c.Request != nil && c.Request.Body != nil {
		if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
			return
		}
	}
	idempotencyKey := c.GetHeader("Idempotency-Key")
	execute := func(ctx context.Context) (any, error) {
		dup, err := h.consoleSvc.DuplicateOwnerSelfOperatedGroup(ctx, subsite, groupID, req.Name, idempotencyKey)
		if err != nil {
			return nil, err
		}
		h.consoleSvc.RecordAuditLog(ctx, subsite.ID, actorID, "subsite.self_operated_group.duplicate", "group", strconv.FormatInt(dup.ID, 10), map[string]any{
			"source_id": groupID,
			"new_id":    dup.ID,
			"name":      dup.Name,
		}, ip.GetClientIP(c))
		return toSubsiteSelfOperatedGroupDTO(dup, true), nil
	}

	if coordinator := service.DefaultIdempotencyCoordinator(); coordinator != nil {
		actorScope := "subsite:" + strconv.FormatInt(subsite.ID, 10) + ":user:" + strconv.FormatInt(actorID, 10)
		result, err := coordinator.Execute(c.Request.Context(), service.IdempotencyExecuteOptions{
			Scope:          "subsite." + strconv.FormatInt(subsite.ID, 10) + ".self_operated_groups.duplicate",
			ActorScope:     actorScope,
			Method:         c.Request.Method,
			Route:          c.FullPath(),
			IdempotencyKey: idempotencyKey,
			Payload: struct {
				SubsiteID int64  `json:"subsite_id"`
				GroupID   int64  `json:"group_id"`
				Name      string `json:"name,omitempty"`
			}{
				SubsiteID: subsite.ID,
				GroupID:   groupID,
				Name:      strings.TrimSpace(req.Name),
			},
			RequireKey: false,
			TTL:        service.DefaultWriteIdempotencyTTL(),
		}, execute)
		if err != nil {
			reason := infraerrors.Reason(err)
			if reason == infraerrors.Reason(service.ErrIdempotencyInProgress) || reason == infraerrors.Reason(service.ErrIdempotencyStoreUnavail) {
				recovered, recoverErr := h.consoleSvc.RecoverDuplicateOwnerSelfOperatedGroup(c.Request.Context(), subsite, groupID, idempotencyKey)
				if recoverErr != nil {
					slog.Warn("subsite_group_duplicate_recovery_failed", "subsite_id", subsite.ID, "group_id", groupID, "reason", reason, "error", recoverErr)
				} else if recovered != nil {
					c.Header("X-Idempotency-Recovered", "true")
					response.Success(c, toSubsiteSelfOperatedGroupDTO(recovered, true))
					return
				}
			}
			if retryAfter := service.RetryAfterSecondsFromError(err); retryAfter > 0 {
				c.Header("Retry-After", strconv.Itoa(retryAfter))
			}
			response.ErrorFrom(c, err)
			return
		}
		if result != nil && result.Replayed {
			c.Header("X-Idempotency-Replayed", "true")
		}
		response.Success(c, result.Data)
		return
	}

	data, err := execute(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, data)
}

// BatchSelfOperatedGroups POST /api/v1/subsite-admin/self-operated/groups/batch
func (h *SubsiteAdminHandler) BatchSelfOperatedGroups(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		IDs                     []int64 `json:"ids" binding:"required"`
		Action                  string  `json:"action" binding:"required"`
		SelfOperatedFundingMode string  `json:"self_operated_funding_mode"`
		FundingMode             string  `json:"funding_mode"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	mode := strings.TrimSpace(req.SelfOperatedFundingMode)
	if mode == "" {
		mode = strings.TrimSpace(req.FundingMode)
	}
	res, err := h.consoleSvc.BatchOwnerSelfOperatedGroups(c.Request.Context(), subsite, req.IDs, req.Action, mode)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.self_operated_group.batch", "group", "batch", map[string]any{
		"action":        strings.TrimSpace(strings.ToLower(req.Action)),
		"total":         res.Total,
		"success_count": res.SuccessCount,
		"failed_count":  res.FailedCount,
		"success_ids":   res.SuccessIDs,
	}, ip.GetClientIP(c))
	response.Success(c, toSubsiteBatchActionResponse(res))
}

// --- R4: Self-Operated Account Test, Model Fetch/Sync & Safe Billing Probe ---

// TestSelfOperatedAccount POST /api/v1/subsite-admin/self-operated/accounts/:id/test
func (h *SubsiteAdminHandler) TestSelfOperatedAccount(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	accountID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	var req admin.TestAccountRequest
	_ = c.ShouldBindJSON(&req)
	var policyGroupID *int64
	if req.GroupID != nil && *req.GroupID != 0 {
		if *req.GroupID < 0 {
			response.BadRequest(c, "invalid group id")
			return
		}
		grp, grpOK := h.resolveOwnedGroupForQualityCheck(c, subsite, *req.GroupID)
		if !grpOK {
			return
		}
		gid := grp.ID
		policyGroupID = &gid
	}
	opts := service.AccountTestOptions{
		GroupID:      policyGroupID,
		ImageDataURL: req.ImageDataURL,
		AudioDataURL: req.AudioDataURL,
	}
	if err := h.consoleSvc.TestOwnerSelfOperatedAccount(c, subsite, accountID, req.ModelID, req.Prompt, req.Mode, opts); err != nil {
		if !c.Writer.Written() && !strings.HasPrefix(c.Writer.Header().Get("Content-Type"), "text/event-stream") {
			response.ErrorFrom(c, err)
		}
		return
	}
}

// GetSelfOperatedAccountModels GET /api/v1/subsite-admin/self-operated/accounts/:id/models
func (h *SubsiteAdminHandler) GetSelfOperatedAccountModels(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	accountID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	acc, err := h.consoleSvc.GetOwnerSelfOperatedAccount(c.Request.Context(), subsite, accountID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	admin.RespondAvailableModels(c, h.consoleSvc.AccountTestService(), acc)
}

func respondSubsiteUpstreamModelSyncError(c *gin.Context, logTag string, subsiteID, accountID int64, platform string, err error) {
	var syncErr *service.UpstreamModelSyncError
	if errors.As(err, &syncErr) {
		switch syncErr.Kind {
		case service.UpstreamModelSyncErrorConfiguration, service.UpstreamModelSyncErrorUnsupported:
			response.BadRequest(c, syncErr.SafeMessage())
		case service.UpstreamModelSyncErrorInternal:
			response.InternalError(c, syncErr.SafeMessage())
		default:
			slog.Warn(logTag, "subsite_id", subsiteID, "account_id", accountID, "platform", platform, "kind", syncErr.Kind)
			response.Error(c, http.StatusBadGateway, syncErr.SafeMessage())
		}
		return
	}
	var appErr *infraerrors.ApplicationError
	if errors.As(err, &appErr) {
		response.ErrorFrom(c, err)
		return
	}
	slog.Warn(logTag, "subsite_id", subsiteID, "account_id", accountID, "platform", platform)
	response.Error(c, http.StatusBadGateway, "Failed to sync upstream models from upstream")
}

// SyncSelfOperatedAccountUpstreamModels POST /api/v1/subsite-admin/self-operated/accounts/:id/models/sync-upstream
func (h *SubsiteAdminHandler) SyncSelfOperatedAccountUpstreamModels(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	accountID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	catalog, err := h.consoleSvc.SyncOwnerSelfOperatedAccountUpstreamModels(c.Request.Context(), subsite, accountID)
	if err != nil {
		respondSubsiteUpstreamModelSyncError(c, "subsite_sync_upstream_models_failed", subsite.ID, accountID, "", err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.self_operated_account.sync_models", "account", strconv.FormatInt(accountID, 10), map[string]any{
		"models_count": len(catalog.Models),
	}, ip.GetClientIP(c))
	response.Success(c, catalog)
}

// SyncSelfOperatedAccountUpstreamModelsPreview POST /api/v1/subsite-admin/self-operated/accounts/models/sync-upstream-preview
func (h *SubsiteAdminHandler) SyncSelfOperatedAccountUpstreamModelsPreview(c *gin.Context) {
	middleware2.SkipAudit(c)
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		Platform     string            `json:"platform" binding:"required"`
		Type         string            `json:"type" binding:"required"`
		BaseURL      string            `json:"base_url"`
		AccountID    string            `json:"account_id"`
		APIKey       string            `json:"api_key" binding:"required"`
		APIProtocol  string            `json:"api_protocol"`
		APIBaseURLs  map[string]string `json:"api_base_urls"`
		ModelMapping map[string]string `json:"model_mapping"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	catalog, err := h.consoleSvc.PreviewOwnerSelfOperatedAccountUpstreamModels(c.Request.Context(), subsite, service.SubsiteUpstreamModelPreviewInput{
		Platform:     req.Platform,
		Type:         req.Type,
		BaseURL:      req.BaseURL,
		AccountID:    req.AccountID,
		APIKey:       req.APIKey,
		APIProtocol:  req.APIProtocol,
		APIBaseURLs:  req.APIBaseURLs,
		ModelMapping: req.ModelMapping,
	})
	if err != nil {
		respondSubsiteUpstreamModelSyncError(c, "subsite_sync_upstream_models_preview_failed", subsite.ID, 0, req.Platform, err)
		return
	}
	response.Success(c, catalog)
}

// DetectSelfOperatedAccountUpstreamRequestIDHeader POST /api/v1/subsite-admin/self-operated/accounts/:id/upstream-request-id-header/detect
func (h *SubsiteAdminHandler) DetectSelfOperatedAccountUpstreamRequestIDHeader(c *gin.Context) {
	middleware2.SkipAudit(c)
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	accountID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	result, err := h.consoleSvc.DetectOwnerSelfOperatedAccountUpstreamRequestIDHeader(c.Request.Context(), subsite, accountID)
	if err != nil {
		respondSubsiteUpstreamModelSyncError(c, "subsite_detect_upstream_request_id_header_failed", subsite.ID, accountID, "", err)
		return
	}
	response.Success(c, result)
}

// DetectSelfOperatedAccountUpstreamRequestIDHeaderPreview POST /api/v1/subsite-admin/self-operated/accounts/upstream-request-id-header/detect-preview
func (h *SubsiteAdminHandler) DetectSelfOperatedAccountUpstreamRequestIDHeaderPreview(c *gin.Context) {
	middleware2.SkipAudit(c)
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		Platform                  string            `json:"platform" binding:"required"`
		Type                      string            `json:"type" binding:"required"`
		BaseURL                   string            `json:"base_url"`
		AccountID                 string            `json:"account_id"`
		APIKey                    string            `json:"api_key"`
		APIProtocol               string            `json:"api_protocol"`
		APIBaseURLs               map[string]string `json:"api_base_urls"`
		AccountMode               string            `json:"account_mode"`
		AnthropicAPIKeyAuthScheme string            `json:"anthropic_apikey_auth_scheme"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	result, err := h.consoleSvc.PreviewOwnerSelfOperatedAccountUpstreamRequestIDHeader(c.Request.Context(), subsite, service.SubsiteUpstreamModelPreviewInput{
		Platform:                  req.Platform,
		Type:                      req.Type,
		BaseURL:                   req.BaseURL,
		AccountID:                 req.AccountID,
		APIKey:                    req.APIKey,
		APIProtocol:               req.APIProtocol,
		APIBaseURLs:               req.APIBaseURLs,
		AccountMode:               req.AccountMode,
		AnthropicAPIKeyAuthScheme: req.AnthropicAPIKeyAuthScheme,
	})
	if err != nil {
		respondSubsiteUpstreamModelSyncError(c, "subsite_detect_upstream_request_id_header_preview_failed", subsite.ID, 0, req.Platform, err)
		return
	}
	response.Success(c, result)
}

// ProbeSelfOperatedAccountUpstreamBilling POST /api/v1/subsite-admin/self-operated/accounts/:id/upstream-billing-probe
func (h *SubsiteAdminHandler) ProbeSelfOperatedAccountUpstreamBilling(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	accountID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	var req struct {
		ConfirmRateAnomaly     bool     `json:"confirm_rate_anomaly"`
		ExpectedRateMultiplier *float64 `json:"expected_rate_multiplier,omitempty"`
	}
	if c.Request != nil && c.Request.Body != nil {
		if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
			return
		}
	}
	if req.ConfirmRateAnomaly {
		// confirm_rate_anomaly=true bypasses the anomaly guard and writes the probed
		// upstream multiplier directly to accounts.rate_multiplier; require mandatory
		// subsite owner step-up 2FA (matching SubsiteOwnerStepUpMiddleware).
		if h.totpSvc == nil || h.userSvc == nil {
			middleware2.AbortWithError(c, http.StatusServiceUnavailable, "STEP_UP_UNAVAILABLE", "Step-up verification service unavailable")
			return
		}
		if !middleware2.EnforceStepUpAlways(c, h.totpSvc, h.userSvc) {
			return
		}
	}
	snapshot, err := h.consoleSvc.ProbeOwnerSelfOperatedAccountBilling(
		c.Request.Context(),
		subsite,
		actorID,
		accountID,
		req.ConfirmRateAnomaly,
		req.ExpectedRateMultiplier,
		ip.GetClientIP(c),
	)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, service.UpstreamBillingProbeResult{
		AccountID: accountID,
		Snapshot:  service.SanitizeSubsiteBillingProbeSnapshot(snapshot),
	})
}

// ProbeSelfOperatedAccountsUpstreamBillingBatch POST /api/v1/subsite-admin/self-operated/accounts/upstream-billing-probe/batch
func (h *SubsiteAdminHandler) ProbeSelfOperatedAccountsUpstreamBillingBatch(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		AccountIDs []int64 `json:"account_ids" binding:"required"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	results, err := h.consoleSvc.ProbeOwnerSelfOperatedAccountsBillingBatch(
		c.Request.Context(),
		subsite,
		actorID,
		req.AccountIDs,
		ip.GetClientIP(c),
	)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	sanitizedResults := make([]service.UpstreamBillingProbeResult, len(results))
	for i, res := range results {
		cp := res
		cp.Snapshot = service.SanitizeSubsiteBillingProbeSnapshot(res.Snapshot)
		if cp.Error != "" {
			cp.Error = service.SanitizeSubsiteErrorMessage(cp.Error)
		}
		sanitizedResults[i] = cp
	}
	response.Success(c, gin.H{"results": sanitizedResults})
}

// SetSelfOperatedAccountUpstreamBillingProbeEnabled PUT /api/v1/subsite-admin/self-operated/accounts/:id/upstream-billing-probe
func (h *SubsiteAdminHandler) SetSelfOperatedAccountUpstreamBillingProbeEnabled(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	accountID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	var req struct {
		Enabled                *bool `json:"enabled" binding:"required"`
		RateSyncEnabled        *bool `json:"rate_sync_enabled"`
		IntervalMinutes        *int  `json:"interval_minutes"`
		BalanceIntervalMinutes *int  `json:"balance_interval_minutes"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	if err := h.consoleSvc.SetOwnerSelfOperatedAccountBillingProbeSettingsWithIntervals(
		c.Request.Context(),
		subsite,
		accountID,
		*req.Enabled,
		req.RateSyncEnabled,
		req.IntervalMinutes,
		req.BalanceIntervalMinutes,
	); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	effectiveRateSync := req.RateSyncEnabled
	if !*req.Enabled {
		disabled := false
		effectiveRateSync = &disabled
	}
	auditDetail := map[string]any{
		"enabled":           *req.Enabled,
		"rate_sync_enabled": effectiveRateSync,
	}
	if req.IntervalMinutes != nil {
		auditDetail["interval_minutes"] = *req.IntervalMinutes
	}
	if req.BalanceIntervalMinutes != nil {
		auditDetail["balance_interval_minutes"] = *req.BalanceIntervalMinutes
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.self_operated_account.probe_settings", "account", strconv.FormatInt(accountID, 10), auditDetail, ip.GetClientIP(c))
	out := gin.H{
		"account_id": accountID,
		"enabled":    *req.Enabled,
	}
	if effectiveRateSync != nil {
		out["rate_sync_enabled"] = *effectiveRateSync
	}
	if req.IntervalMinutes != nil {
		out["interval_minutes"] = *req.IntervalMinutes
	}
	if req.BalanceIntervalMinutes != nil {
		out["balance_interval_minutes"] = *req.BalanceIntervalMinutes
	}
	response.Success(c, out)
}

// GetSelfOperatedAccountUpstreamBillingRates GET /api/v1/subsite-admin/self-operated/accounts/upstream-billing-rates
func (h *SubsiteAdminHandler) GetSelfOperatedAccountUpstreamBillingRates(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	params, filter, err := parseSelfOperatedAccountListFilter(c)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	items, total, err := h.consoleSvc.ListOwnerSelfOperatedAccountBillingRatesWithFilters(
		c.Request.Context(),
		subsite,
		params,
		filter,
	)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	payload := admin.UpstreamBillingRatesResponse{
		Items:    service.SanitizeSubsiteBillingRateSnapshotItems(items),
		Total:    total,
		Page:     params.Page,
		PageSize: params.PageSize,
	}
	c.Header("Cache-Control", "private, no-cache")
	etag := admin.BuildUpstreamBillingRatesETag(payload)
	if etag != "" {
		c.Header("ETag", etag)
		if admin.IfNoneMatchMatched(c.GetHeader("If-None-Match"), etag) {
			c.Status(http.StatusNotModified)
			return
		}
	}
	response.Success(c, payload)
}
