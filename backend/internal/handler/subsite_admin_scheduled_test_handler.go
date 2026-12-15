package handler

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// --- White-Label Zero-Trace DTOs for Subsite Scheduled Probes (#1071) ---

// subsiteQualityConfigDTO omits base_url completely so sister-brand audit URLs
// never cross the subsite owner API boundary.
type subsiteQualityConfigDTO struct {
	Protocol      string                         `json:"protocol"`
	Timeout       int                            `json:"timeout"`
	Sections      []string                       `json:"sections"`
	StopCondition *service.ChanshuiStopCondition `json:"stop_condition,omitempty"`
}

type subsiteScheduledTestPlanDTO struct {
	ID                  int64                      `json:"id"`
	AccountID           int64                      `json:"account_id"`
	GroupID             *int64                     `json:"group_id,omitempty"`
	ModelID             string                     `json:"model_id"`
	CronExpression      string                     `json:"cron_expression"`
	Enabled             bool                       `json:"enabled"`
	MaxResults          int                        `json:"max_results"`
	AutoRecover         bool                       `json:"auto_recover"`
	QualityCheckEnabled bool                       `json:"quality_check_enabled"`
	QualityProvider     string                     `json:"quality_provider"`
	QualityConfig       subsiteQualityConfigDTO    `json:"quality_config"`
	ActiveAudit         *service.ChanshuiAuditView `json:"active_audit,omitempty"`
	LastRunAt           *time.Time                 `json:"last_run_at"`
	NextRunAt           *time.Time                 `json:"next_run_at"`
	CreatedAt           time.Time                  `json:"created_at"`
	UpdatedAt           time.Time                  `json:"updated_at"`
}

type subsiteScheduledTestPlanListDTO struct {
	Plans []subsiteScheduledTestPlanDTO      `json:"plans"`
	Quota *service.SubsiteScheduledTestQuota `json:"quota"`
}

type subsiteScheduledTestResultDTO struct {
	ID           int64     `json:"id"`
	PlanID       int64     `json:"plan_id"`
	Status       string    `json:"status"`
	ResponseText string    `json:"response_text"`
	ErrorMessage string    `json:"error_message"`
	LatencyMs    int64     `json:"latency_ms"`
	StartedAt    time.Time `json:"started_at"`
	FinishedAt   time.Time `json:"finished_at"`
	CreatedAt    time.Time `json:"created_at"`
}

// subsiteQualityConfigInput intentionally omits base_url so any caller-supplied
// base_url is ignored and always overwritten server-side to the platform default.
type subsiteQualityConfigInput struct {
	Protocol      string                         `json:"protocol"`
	Timeout       int                            `json:"timeout"`
	Sections      *[]string                      `json:"sections"`
	StopCondition *service.ChanshuiStopCondition `json:"stop_condition"`
}

type subsiteOptionalNullableInt64 struct {
	Set   bool
	Value *int64
}

func (o *subsiteOptionalNullableInt64) UnmarshalJSON(data []byte) error {
	o.Set = true
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		o.Value = nil
		return nil
	}
	var v int64
	if err := json.Unmarshal(trimmed, &v); err != nil {
		return err
	}
	if v < 0 {
		return fmt.Errorf("invalid group_id")
	}
	if v == 0 {
		o.Value = nil
		return nil
	}
	o.Value = &v
	return nil
}

type createSubsiteScheduledTestPlanRequest struct {
	AccountID           int64                      `json:"account_id" binding:"required"`
	GroupID             *int64                     `json:"group_id"`
	ModelID             string                     `json:"model_id" binding:"required"`
	CronExpression      string                     `json:"cron_expression" binding:"required"`
	Enabled             *bool                      `json:"enabled"`
	MaxResults          int                        `json:"max_results"`
	AutoRecover         *bool                      `json:"auto_recover"`
	QualityCheckEnabled *bool                      `json:"quality_check_enabled"`
	QualityProvider     string                     `json:"quality_provider"`
	QualityConfig       *subsiteQualityConfigInput `json:"quality_config"`
}

type updateSubsiteScheduledTestPlanRequest struct {
	GroupID             subsiteOptionalNullableInt64 `json:"group_id"`
	ModelID             *string                      `json:"model_id"`
	CronExpression      *string                      `json:"cron_expression"`
	Enabled             *bool                        `json:"enabled"`
	MaxResults          *int                         `json:"max_results"`
	AutoRecover         *bool                        `json:"auto_recover"`
	QualityCheckEnabled *bool                        `json:"quality_check_enabled"`
	QualityProvider     *string                      `json:"quality_provider"`
	QualityConfig       *subsiteQualityConfigInput   `json:"quality_config"`
}

type setSubsiteGroupQualityCheckRequest struct {
	Enabled bool `json:"enabled"`
}

func toSubsiteQualityConfig(input *subsiteQualityConfigInput) service.ChanshuiConfig {
	cfg := service.ChanshuiConfig{
		BaseURL: service.DefaultChanshuiBaseURL,
	}
	if input == nil {
		return cfg
	}
	cfg.Protocol = input.Protocol
	cfg.Timeout = input.Timeout
	if input.Sections != nil {
		copied := make([]string, len(*input.Sections))
		copy(copied, *input.Sections)
		cfg.Sections = copied
	}
	if input.StopCondition != nil {
		cond := *input.StopCondition
		if len(input.StopCondition.Rules) > 0 {
			cond.Rules = make([]service.ChanshuiStopRule, len(input.StopCondition.Rules))
			copy(cond.Rules, input.StopCondition.Rules)
		}
		cfg.StopCondition = &cond
	}
	return cfg
}

func toSubsiteScheduledTestPlanDTO(plan *service.ScheduledTestPlan) subsiteScheduledTestPlanDTO {
	if plan == nil {
		return subsiteScheduledTestPlanDTO{}
	}
	sections := make([]string, len(plan.QualityConfig.Sections))
	copy(sections, plan.QualityConfig.Sections)
	var stopCond *service.ChanshuiStopCondition
	if plan.QualityConfig.StopCondition != nil {
		cond := *plan.QualityConfig.StopCondition
		if len(plan.QualityConfig.StopCondition.Rules) > 0 {
			cond.Rules = make([]service.ChanshuiStopRule, len(plan.QualityConfig.StopCondition.Rules))
			copy(cond.Rules, plan.QualityConfig.StopCondition.Rules)
		}
		stopCond = &cond
	}
	return subsiteScheduledTestPlanDTO{
		ID:                  plan.ID,
		AccountID:           plan.AccountID,
		GroupID:             plan.GroupID,
		ModelID:             plan.ModelID,
		CronExpression:      plan.CronExpression,
		Enabled:             plan.Enabled,
		MaxResults:          plan.MaxResults,
		AutoRecover:         plan.AutoRecover,
		QualityCheckEnabled: plan.QualityCheckEnabled,
		QualityProvider:     service.MapSubsiteQualityProviderExternal(plan.QualityProvider),
		QualityConfig: subsiteQualityConfigDTO{
			Protocol:      plan.QualityConfig.Protocol,
			Timeout:       plan.QualityConfig.Timeout,
			Sections:      sections,
			StopCondition: stopCond,
		},
		ActiveAudit: plan.ActiveAudit,
		LastRunAt:   plan.LastRunAt,
		NextRunAt:   plan.NextRunAt,
		CreatedAt:   plan.CreatedAt,
		UpdatedAt:   plan.UpdatedAt,
	}
}

func toSubsiteScheduledTestResultDTO(res *service.ScheduledTestResult) subsiteScheduledTestResultDTO {
	if res == nil {
		return subsiteScheduledTestResultDTO{}
	}
	return subsiteScheduledTestResultDTO{
		ID:           res.ID,
		PlanID:       res.PlanID,
		Status:       res.Status,
		ResponseText: service.SanitizeSubsiteQualityResponseText(res.ResponseText),
		ErrorMessage: service.SanitizeSubsiteQualityMessage(res.ErrorMessage),
		LatencyMs:    res.LatencyMs,
		StartedAt:    res.StartedAt,
		FinishedAt:   res.FinishedAt,
		CreatedAt:    res.CreatedAt,
	}
}

func isSubsiteTenantMissingErr(err error) bool {
	return errors.Is(err, service.ErrSubsiteSelfOperatedIsolation) ||
		errors.Is(err, service.ErrAccountNotFound) ||
		errors.Is(err, service.ErrGroupNotFound) ||
		errors.Is(err, sql.ErrNoRows)
}

func (h *SubsiteAdminHandler) resolveOwnedAccountForScheduledTest(c *gin.Context, subsite *service.Subsite, accountID int64) (*service.Account, bool) {
	if h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return nil, false
	}
	acc, err := h.consoleSvc.GetOwnerSelfOperatedAccount(c.Request.Context(), subsite, accountID)
	if err != nil {
		if isSubsiteTenantMissingErr(err) {
			response.NotFound(c, "account not found")
			return nil, false
		}
		response.ErrorFrom(c, err)
		return nil, false
	}
	if acc == nil || acc.SubsiteID == nil || *acc.SubsiteID != subsite.ID {
		response.NotFound(c, "account not found")
		return nil, false
	}
	return acc, true
}

func (h *SubsiteAdminHandler) resolveOwnedGroupForQualityCheck(c *gin.Context, subsite *service.Subsite, groupID int64) (*service.Group, bool) {
	if h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return nil, false
	}
	grp, err := h.consoleSvc.GetOwnerSelfOperatedGroup(c.Request.Context(), subsite, groupID)
	if err != nil {
		if isSubsiteTenantMissingErr(err) {
			response.NotFound(c, "group not found")
			return nil, false
		}
		response.ErrorFrom(c, err)
		return nil, false
	}
	if grp == nil || grp.SubsiteID == nil || *grp.SubsiteID != subsite.ID {
		response.NotFound(c, "group not found")
		return nil, false
	}
	return grp, true
}

func (h *SubsiteAdminHandler) resolveOwnedScheduledTestPlan(c *gin.Context, subsite *service.Subsite, planID int64) (*service.ScheduledTestPlan, *service.Account, bool) {
	if h.scheduledTestSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return nil, nil, false
	}
	plan, err := h.scheduledTestSvc.GetPlan(c.Request.Context(), planID)
	if err != nil || plan == nil || plan.SubsiteID == nil || *plan.SubsiteID != subsite.ID {
		response.NotFound(c, "plan not found")
		return nil, nil, false
	}
	acc, err := h.consoleSvc.GetOwnerSelfOperatedAccount(c.Request.Context(), subsite, plan.AccountID)
	if err != nil || acc == nil || acc.SubsiteID == nil || *acc.SubsiteID != subsite.ID {
		response.NotFound(c, "plan not found")
		return nil, nil, false
	}
	return plan, acc, true
}

// ListSelfOperatedScheduledTestPlans GET /api/v1/subsite-admin/self-operated/accounts/:id/scheduled-test-plans
func (h *SubsiteAdminHandler) ListSelfOperatedScheduledTestPlans(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	if h.scheduledTestSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	accountID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	if _, ok := h.resolveOwnedAccountForScheduledTest(c, subsite, accountID); !ok {
		return
	}
	plans, err := h.scheduledTestSvc.ListPlansByAccount(c.Request.Context(), accountID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	quota, err := h.scheduledTestSvc.GetSubsiteQuota(c.Request.Context(), subsite.ID, accountID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := make([]subsiteScheduledTestPlanDTO, 0, len(plans))
	for _, plan := range plans {
		if plan == nil || plan.SubsiteID == nil || *plan.SubsiteID != subsite.ID {
			continue
		}
		out = append(out, toSubsiteScheduledTestPlanDTO(plan))
	}
	response.Success(c, subsiteScheduledTestPlanListDTO{
		Plans: out,
		Quota: quota,
	})
}

// CreateSelfOperatedScheduledTestPlan POST /api/v1/subsite-admin/self-operated/scheduled-test-plans
func (h *SubsiteAdminHandler) CreateSelfOperatedScheduledTestPlan(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	if h.scheduledTestSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	var req createSubsiteScheduledTestPlanRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "invalid scheduled test plan payload")
		return
	}
	acc, ok := h.resolveOwnedAccountForScheduledTest(c, subsite, req.AccountID)
	if !ok {
		return
	}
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
	plan := &service.ScheduledTestPlan{
		AccountID:       acc.ID,
		GroupID:         policyGroupID,
		ModelID:         req.ModelID,
		CronExpression:  req.CronExpression,
		Enabled:         true,
		MaxResults:      req.MaxResults,
		QualityProvider: req.QualityProvider,
		QualityConfig:   toSubsiteQualityConfig(req.QualityConfig),
	}
	if req.Enabled != nil {
		plan.Enabled = *req.Enabled
	}
	if req.AutoRecover != nil {
		plan.AutoRecover = *req.AutoRecover
	}
	if req.QualityCheckEnabled != nil {
		plan.QualityCheckEnabled = *req.QualityCheckEnabled
	}

	created, err := h.scheduledTestSvc.CreateSubsitePlan(c.Request.Context(), subsite.ID, acc, plan)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, toSubsiteScheduledTestPlanDTO(created))
}

// UpdateSelfOperatedScheduledTestPlan PUT /api/v1/subsite-admin/self-operated/scheduled-test-plans/:id
func (h *SubsiteAdminHandler) UpdateSelfOperatedScheduledTestPlan(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	planID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	existing, acc, ok := h.resolveOwnedScheduledTestPlan(c, subsite, planID)
	if !ok {
		return
	}
	var req updateSubsiteScheduledTestPlanRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "invalid scheduled test plan update payload")
		return
	}
	updated := *existing
	if req.GroupID.Set {
		if req.GroupID.Value == nil {
			updated.GroupID = nil
		} else {
			grp, grpOK := h.resolveOwnedGroupForQualityCheck(c, subsite, *req.GroupID.Value)
			if !grpOK {
				return
			}
			gid := grp.ID
			updated.GroupID = &gid
		}
	}
	if req.ModelID != nil && strings.TrimSpace(*req.ModelID) != "" {
		updated.ModelID = *req.ModelID
	}
	if req.CronExpression != nil {
		updated.CronExpression = *req.CronExpression
	}
	if req.Enabled != nil {
		updated.Enabled = *req.Enabled
	}
	if req.MaxResults != nil {
		updated.MaxResults = *req.MaxResults
	}
	if req.AutoRecover != nil {
		updated.AutoRecover = *req.AutoRecover
	}
	if req.QualityCheckEnabled != nil {
		updated.QualityCheckEnabled = *req.QualityCheckEnabled
	}
	if req.QualityProvider != nil {
		updated.QualityProvider = *req.QualityProvider
	}
	if req.QualityConfig != nil {
		updated.QualityConfig = toSubsiteQualityConfig(req.QualityConfig)
	}

	saved, err := h.scheduledTestSvc.UpdateSubsitePlan(c.Request.Context(), subsite.ID, acc, existing, &updated)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, toSubsiteScheduledTestPlanDTO(saved))
}

// DeleteSelfOperatedScheduledTestPlan DELETE /api/v1/subsite-admin/self-operated/scheduled-test-plans/:id
func (h *SubsiteAdminHandler) DeleteSelfOperatedScheduledTestPlan(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	planID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	existing, _, ok := h.resolveOwnedScheduledTestPlan(c, subsite, planID)
	if !ok {
		return
	}
	if err := h.scheduledTestSvc.DeleteSubsitePlan(c.Request.Context(), subsite.ID, existing); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"deleted": true})
}

// ListSelfOperatedScheduledTestResults GET /api/v1/subsite-admin/self-operated/scheduled-test-plans/:id/results
func (h *SubsiteAdminHandler) ListSelfOperatedScheduledTestResults(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	planID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	existing, _, ok := h.resolveOwnedScheduledTestPlan(c, subsite, planID)
	if !ok {
		return
	}
	limit := service.SubsiteScheduledTestDefaultMaxResults
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed <= 0 {
			response.BadRequest(c, "invalid limit")
			return
		}
		if parsed > service.SubsiteScheduledTestMaxMaxResults {
			parsed = service.SubsiteScheduledTestMaxMaxResults
		}
		limit = parsed
	}
	var afterID int64
	if raw := strings.TrimSpace(c.Query("after_id")); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed < 0 {
			response.BadRequest(c, "invalid after_id")
			return
		}
		afterID = parsed
	}
	results, err := h.scheduledTestSvc.ListSubsiteResults(c.Request.Context(), existing.ID, limit, afterID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := make([]subsiteScheduledTestResultDTO, 0, len(results))
	for _, r := range results {
		if r == nil {
			continue
		}
		out = append(out, toSubsiteScheduledTestResultDTO(r))
	}
	response.Success(c, out)
}

// GetSelfOperatedGroupQualityCheck GET /api/v1/subsite-admin/self-operated/groups/:id/quality-check
func (h *SubsiteAdminHandler) GetSelfOperatedGroupQualityCheck(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	if h.groupQualityCheckSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	groupID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	if _, ok := h.resolveOwnedGroupForQualityCheck(c, subsite, groupID); !ok {
		return
	}
	status, err := h.groupQualityCheckSvc.GetGroupStatus(c.Request.Context(), groupID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, status)
}

// SetSelfOperatedGroupQualityCheck PUT /api/v1/subsite-admin/self-operated/groups/:id/quality-check
func (h *SubsiteAdminHandler) SetSelfOperatedGroupQualityCheck(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	if h.groupQualityCheckSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	groupID, valid := parsePositiveInt64Param(c, "id")
	if !valid {
		return
	}
	if _, ok := h.resolveOwnedGroupForQualityCheck(c, subsite, groupID); !ok {
		return
	}
	var req setSubsiteGroupQualityCheckRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "invalid quality check request payload")
		return
	}
	settings, err := h.groupQualityCheckSvc.SetSubsiteGroupEnabled(c.Request.Context(), subsite.ID, groupID, req.Enabled)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, settings)
}
