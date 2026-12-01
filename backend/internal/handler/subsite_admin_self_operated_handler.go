package handler

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type subsiteSelfOperatedGroupDTO struct {
	*dto.Group
	SubsiteID          *int64 `json:"subsite_id,omitempty"`
	AccountCount       int64  `json:"account_count"`
	ActiveAccountCount int64  `json:"active_account_count"`
}

func toSubsiteSelfOperatedGroupDTO(g *service.Group) subsiteSelfOperatedGroupDTO {
	return subsiteSelfOperatedGroupDTO{
		Group:              dto.GroupFromService(g),
		SubsiteID:          g.SubsiteID,
		AccountCount:       g.AccountCount,
		ActiveAccountCount: g.ActiveAccountCount,
	}
}

// --- Self-Operated Accounts CRUD ---

// ListSelfOperatedAccounts GET /api/v1/subsite-admin/self-operated/accounts
func (h *SubsiteAdminHandler) ListSelfOperatedAccounts(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	page, pageSize := response.ParsePagination(c)
	items, pageRes, err := h.consoleSvc.ListOwnerSelfOperatedAccounts(
		c.Request.Context(),
		subsite,
		pagination.PaginationParams{Page: page, PageSize: pageSize},
		strings.TrimSpace(c.Query("platform")),
		strings.TrimSpace(c.Query("type")),
		strings.TrimSpace(c.Query("status")),
		strings.TrimSpace(c.Query("search")),
	)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := make([]*dto.Account, 0, len(items))
	for i := range items {
		out = append(out, dto.AccountFromService(&items[i]))
	}
	var total int64
	if pageRes != nil {
		total = pageRes.Total
	}
	response.Paginated(c, out, total, page, pageSize)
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
	response.Success(c, dto.AccountFromService(acc))
}

// CreateSelfOperatedAccount POST /api/v1/subsite-admin/self-operated/accounts
func (h *SubsiteAdminHandler) CreateSelfOperatedAccount(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		Name               string         `json:"name" binding:"required"`
		Notes              *string        `json:"notes"`
		Platform           string         `json:"platform" binding:"required"`
		Type               string         `json:"type" binding:"required"`
		Credentials        map[string]any `json:"credentials" binding:"required"`
		Extra              map[string]any `json:"extra"`
		Concurrency        int            `json:"concurrency"`
		Priority           int            `json:"priority"`
		RateMultiplier     *float64       `json:"rate_multiplier"`
		LoadFactor         *int           `json:"load_factor"`
		GroupIDs           []int64        `json:"group_ids"`
		ExpiresAt          *int64         `json:"expires_at"`
		AutoPauseOnExpired *bool          `json:"auto_pause_on_expired"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	acc, err := h.consoleSvc.CreateOwnerSelfOperatedAccount(c.Request.Context(), subsite, actorID, service.SubsiteSelfOperatedAccountCreateInput{
		Name:               req.Name,
		Notes:              req.Notes,
		Platform:           req.Platform,
		Type:               req.Type,
		Credentials:        req.Credentials,
		Extra:              req.Extra,
		Concurrency:        req.Concurrency,
		Priority:           req.Priority,
		RateMultiplier:     req.RateMultiplier,
		LoadFactor:         req.LoadFactor,
		GroupIDs:           req.GroupIDs,
		ExpiresAt:          req.ExpiresAt,
		AutoPauseOnExpired: req.AutoPauseOnExpired,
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
	response.Success(c, dto.AccountFromService(acc))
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
		Name               *string        `json:"name"`
		Notes              *string        `json:"notes"`
		Type               *string        `json:"type"`
		Credentials        map[string]any `json:"credentials"`
		Extra              map[string]any `json:"extra"`
		Concurrency        *int           `json:"concurrency"`
		Priority           *int           `json:"priority"`
		RateMultiplier     *float64       `json:"rate_multiplier"`
		LoadFactor         *int           `json:"load_factor"`
		Status             *string        `json:"status"`
		Schedulable        *bool          `json:"schedulable"`
		GroupIDs           *[]int64       `json:"group_ids"`
		ExpiresAt          *int64         `json:"expires_at"`
		AutoPauseOnExpired *bool          `json:"auto_pause_on_expired"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	acc, err := h.consoleSvc.UpdateOwnerSelfOperatedAccount(c.Request.Context(), subsite, accountID, service.SubsiteSelfOperatedAccountUpdateInput{
		Name:               req.Name,
		Notes:              req.Notes,
		Type:               req.Type,
		Credentials:        req.Credentials,
		Extra:              req.Extra,
		Concurrency:        req.Concurrency,
		Priority:           req.Priority,
		RateMultiplier:     req.RateMultiplier,
		LoadFactor:         req.LoadFactor,
		Status:             req.Status,
		Schedulable:        req.Schedulable,
		GroupIDs:           req.GroupIDs,
		ExpiresAt:          req.ExpiresAt,
		AutoPauseOnExpired: req.AutoPauseOnExpired,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.self_operated_account.update", "account", strconv.FormatInt(acc.ID, 10), map[string]any{
		"name":   acc.Name,
		"status": acc.Status,
	}, ip.GetClientIP(c))
	response.Success(c, dto.AccountFromService(acc))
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
	response.Success(c, dto.AccountFromService(acc))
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
	out := make([]subsiteSelfOperatedGroupDTO, 0, len(items))
	for i := range items {
		out = append(out, toSubsiteSelfOperatedGroupDTO(&items[i]))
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
	response.Success(c, toSubsiteSelfOperatedGroupDTO(grp))
}

// CreateSelfOperatedGroup POST /api/v1/subsite-admin/self-operated/groups
func (h *SubsiteAdminHandler) CreateSelfOperatedGroup(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var req struct {
		Name                    string   `json:"name" binding:"required"`
		Description             string   `json:"description"`
		Platform                string   `json:"platform" binding:"required"`
		RateMultiplier          float64  `json:"rate_multiplier"`
		IsExclusive             bool     `json:"is_exclusive"`
		SelfOperatedFundingMode string   `json:"self_operated_funding_mode"`
		FundingMode             string   `json:"funding_mode"`
		DailyLimitUSD           *float64 `json:"daily_limit_usd"`
		WeeklyLimitUSD          *float64 `json:"weekly_limit_usd"`
		MonthlyLimitUSD         *float64 `json:"monthly_limit_usd"`
		SupportedModelScopes    []string `json:"supported_model_scopes"`
		AccountIDs              []int64  `json:"account_ids"`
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
		Name:                    req.Name,
		Description:             req.Description,
		Platform:                req.Platform,
		RateMultiplier:          req.RateMultiplier,
		IsExclusive:             req.IsExclusive,
		SelfOperatedFundingMode: mode,
		DailyLimitUSD:           req.DailyLimitUSD,
		WeeklyLimitUSD:          req.WeeklyLimitUSD,
		MonthlyLimitUSD:         req.MonthlyLimitUSD,
		SupportedModelScopes:    req.SupportedModelScopes,
		AccountIDs:              req.AccountIDs,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.self_operated_group.create", "group", strconv.FormatInt(grp.ID, 10), map[string]any{
		"name":         grp.Name,
		"platform":     grp.Platform,
		"funding_mode": grp.SelfOperatedFundingMode,
	}, ip.GetClientIP(c))
	response.Success(c, toSubsiteSelfOperatedGroupDTO(grp))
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
		Name                        *string            `json:"name"`
		Description                 *string            `json:"description"`
		Platform                    *string            `json:"platform"`
		RateMultiplier              *float64           `json:"rate_multiplier"`
		IsExclusive                 *bool              `json:"is_exclusive"`
		Status                      *string            `json:"status"`
		SelfOperatedFundingMode     *string            `json:"self_operated_funding_mode"`
		FundingMode                 *string            `json:"funding_mode"`
		DailyLimitUSD               *float64           `json:"daily_limit_usd"`
		WeeklyLimitUSD              *float64           `json:"weekly_limit_usd"`
		MonthlyLimitUSD             *float64           `json:"monthly_limit_usd"`
		SupportedModelScopes        *[]string          `json:"supported_model_scopes"`
		FallbackGroupID             *int64             `json:"fallback_group_id"`
		FallbackGroupIDOnInvalidReq *int64             `json:"fallback_group_id_on_invalid_request"`
		ModelRouting                map[string][]int64 `json:"model_routing"`
		CopyAccountsFromGroupIDs    []int64            `json:"copy_accounts_from_group_ids"`
		SubscriptionType            *string            `json:"subscription_type"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	mode := req.SelfOperatedFundingMode
	if mode == nil {
		mode = req.FundingMode
	}
	grp, err := h.consoleSvc.UpdateOwnerSelfOperatedGroup(c.Request.Context(), subsite, groupID, service.SubsiteSelfOperatedGroupUpdateInput{
		Name:                        req.Name,
		Description:                 req.Description,
		Platform:                    req.Platform,
		RateMultiplier:              req.RateMultiplier,
		IsExclusive:                 req.IsExclusive,
		Status:                      req.Status,
		SelfOperatedFundingMode:     mode,
		DailyLimitUSD:               req.DailyLimitUSD,
		WeeklyLimitUSD:              req.WeeklyLimitUSD,
		MonthlyLimitUSD:             req.MonthlyLimitUSD,
		SupportedModelScopes:        req.SupportedModelScopes,
		FallbackGroupID:             req.FallbackGroupID,
		FallbackGroupIDOnInvalidReq: req.FallbackGroupIDOnInvalidReq,
		ModelRouting:                req.ModelRouting,
		CopyAccountsFromGroupIDs:    req.CopyAccountsFromGroupIDs,
		SubscriptionType:            req.SubscriptionType,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.self_operated_group.update", "group", strconv.FormatInt(grp.ID, 10), map[string]any{
		"name":         grp.Name,
		"status":       grp.Status,
		"funding_mode": grp.SelfOperatedFundingMode,
	}, ip.GetClientIP(c))
	response.Success(c, toSubsiteSelfOperatedGroupDTO(grp))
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
	response.Success(c, toSubsiteSelfOperatedGroupDTO(grp))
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
	response.Success(c, toSubsiteSelfOperatedGroupDTO(grp))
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
