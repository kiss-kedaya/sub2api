package admin

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// ScheduledTestHandler handles admin scheduled-test-plan management.
type ScheduledTestHandler struct {
	scheduledTestSvc *service.ScheduledTestService
	adminSvc         service.AdminService
}

// NewScheduledTestHandler creates a new ScheduledTestHandler.
func NewScheduledTestHandler(scheduledTestSvc *service.ScheduledTestService, adminSvc service.AdminService) *ScheduledTestHandler {
	return &ScheduledTestHandler{scheduledTestSvc: scheduledTestSvc, adminSvc: adminSvc}
}

func (h *ScheduledTestHandler) authorizeAccount(c *gin.Context, id int64) bool {
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 || h.adminSvc == nil {
		response.Forbidden(c, "administrator account access required")
		return false
	}
	ctx := service.EnsureAccountOwnerScope(c.Request.Context(), subject.UserID)
	if _, err := h.adminSvc.GetAccount(ctx, id); err != nil {
		response.NotFound(c, "account not found")
		return false
	}
	c.Request = c.Request.WithContext(ctx)
	return true
}

// optionalNullableInt64 distinguishes an omitted JSON key (Set=false) from an
// explicit null or 0 (Set=true, Value=nil) and a positive group ID.
type optionalNullableInt64 struct {
	Set   bool
	Value *int64
}

func (o *optionalNullableInt64) UnmarshalJSON(data []byte) error {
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

func (h *ScheduledTestHandler) validatePolicyGroupID(c *gin.Context, groupID *int64) (*int64, bool) {
	if groupID == nil {
		return nil, true
	}
	if *groupID <= 0 {
		response.BadRequest(c, "invalid group id")
		return nil, false
	}
	if h.adminSvc == nil {
		response.Forbidden(c, "administrator account access required")
		return nil, false
	}
	grp, err := h.adminSvc.GetGroup(c.Request.Context(), *groupID)
	if err != nil || grp == nil {
		response.BadRequest(c, "group not found")
		return nil, false
	}
	id := grp.ID
	return &id, true
}

type createScheduledTestPlanRequest struct {
	AccountID           int64                   `json:"account_id" binding:"required"`
	GroupID             *int64                  `json:"group_id"`
	ModelID             string                  `json:"model_id"`
	PromptText          string                  `json:"prompt_text"`
	CronExpression      string                  `json:"cron_expression" binding:"required"`
	Enabled             *bool                   `json:"enabled"`
	MaxResults          int                     `json:"max_results"`
	AutoRecover         *bool                   `json:"auto_recover"`
	QualityCheckEnabled *bool                   `json:"quality_check_enabled"`
	QualityProvider     string                  `json:"quality_provider"`
	QualityConfig       *service.ChanshuiConfig `json:"quality_config"`
}

type updateScheduledTestPlanRequest struct {
	GroupID             optionalNullableInt64   `json:"group_id"`
	ModelID             string                  `json:"model_id"`
	PromptText          *string                 `json:"prompt_text"`
	CronExpression      *string                 `json:"cron_expression"`
	Enabled             *bool                   `json:"enabled"`
	MaxResults          *int                    `json:"max_results"`
	AutoRecover         *bool                   `json:"auto_recover"`
	QualityCheckEnabled *bool                   `json:"quality_check_enabled"`
	QualityProvider     *string                 `json:"quality_provider"`
	QualityConfig       *service.ChanshuiConfig `json:"quality_config"`
}

// ListByAccount GET /admin/accounts/:id/scheduled-test-plans
func (h *ScheduledTestHandler) ListByAccount(c *gin.Context) {
	accountID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "invalid account id")
		return
	}

	if !h.authorizeAccount(c, accountID) {
		return
	}
	plans, err := h.scheduledTestSvc.ListPlansByAccount(c.Request.Context(), accountID)
	if err != nil {
		response.InternalError(c, err.Error())
		return
	}
	c.JSON(http.StatusOK, plans)
}

// Create POST /admin/scheduled-test-plans
func (h *ScheduledTestHandler) Create(c *gin.Context) {
	var req createScheduledTestPlanRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, err.Error())
		return
	}

	if !h.authorizeAccount(c, req.AccountID) {
		return
	}
	var policyGroupID *int64
	if req.GroupID != nil && *req.GroupID != 0 {
		validatedGroupID, ok := h.validatePolicyGroupID(c, req.GroupID)
		if !ok {
			return
		}
		policyGroupID = validatedGroupID
	}
	plan := &service.ScheduledTestPlan{
		AccountID:      req.AccountID,
		GroupID:        policyGroupID,
		ModelID:        req.ModelID,
		PromptText:     req.PromptText,
		CronExpression: req.CronExpression,
		Enabled:        true,
		MaxResults:     req.MaxResults,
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
	plan.QualityProvider = req.QualityProvider
	if req.QualityConfig != nil {
		plan.QualityConfig = *req.QualityConfig
	}

	created, err := h.scheduledTestSvc.CreatePlan(c.Request.Context(), plan)
	if err != nil {
		response.BadRequest(c, err.Error())
		return
	}
	c.JSON(http.StatusOK, created)
}

// Update PUT /admin/scheduled-test-plans/:id
func (h *ScheduledTestHandler) Update(c *gin.Context) {
	planID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "invalid plan id")
		return
	}

	existing, err := h.scheduledTestSvc.GetPlan(c.Request.Context(), planID)
	if err != nil {
		response.NotFound(c, "plan not found")
		return
	}

	var req updateScheduledTestPlanRequest
	if !h.authorizeAccount(c, existing.AccountID) {
		return
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, err.Error())
		return
	}

	if req.GroupID.Set {
		validatedGroupID, ok := h.validatePolicyGroupID(c, req.GroupID.Value)
		if !ok {
			return
		}
		existing.GroupID = validatedGroupID
	}
	if req.ModelID != "" {
		existing.ModelID = req.ModelID
	}
	if req.PromptText != nil {
		existing.PromptText = *req.PromptText
	}
	if req.CronExpression != nil {
		existing.CronExpression = *req.CronExpression
	}
	if req.Enabled != nil {
		existing.Enabled = *req.Enabled
	}
	if req.MaxResults != nil {
		existing.MaxResults = *req.MaxResults
	}
	if req.AutoRecover != nil {
		existing.AutoRecover = *req.AutoRecover
	}
	if req.QualityCheckEnabled != nil {
		existing.QualityCheckEnabled = *req.QualityCheckEnabled
	}
	if req.QualityProvider != nil {
		existing.QualityProvider = *req.QualityProvider
	}
	if req.QualityConfig != nil {
		existing.QualityConfig = *req.QualityConfig
	}

	updated, err := h.scheduledTestSvc.UpdatePlan(c.Request.Context(), existing)
	if err != nil {
		response.BadRequest(c, err.Error())
		return
	}
	c.JSON(http.StatusOK, updated)
}

// Delete DELETE /admin/scheduled-test-plans/:id
func (h *ScheduledTestHandler) Delete(c *gin.Context) {
	planID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "invalid plan id")
		return
	}

	existing, err := h.scheduledTestSvc.GetPlan(c.Request.Context(), planID)
	if err != nil {
		response.NotFound(c, "plan not found")
		return
	}
	if !h.authorizeAccount(c, existing.AccountID) {
		return
	}
	if err := h.scheduledTestSvc.DeletePlan(c.Request.Context(), planID); err != nil {
		response.InternalError(c, err.Error())
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "deleted"})
}

// ListResults GET /admin/scheduled-test-plans/:id/results
func (h *ScheduledTestHandler) ListResults(c *gin.Context) {
	planID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.BadRequest(c, "invalid plan id")
		return
	}

	existing, err := h.scheduledTestSvc.GetPlan(c.Request.Context(), planID)
	if err != nil {
		response.NotFound(c, "plan not found")
		return
	}
	if !h.authorizeAccount(c, existing.AccountID) {
		return
	}
	limit := 50
	if l, err := strconv.Atoi(c.Query("limit")); err == nil && l > 0 {
		limit = l
	}

	afterID := int64(0)
	if raw := c.Query("after_id"); raw != "" {
		afterID, err = strconv.ParseInt(raw, 10, 64)
		if err != nil || afterID < 0 {
			response.BadRequest(c, "invalid result cursor")
			return
		}
	}
	results, err := h.scheduledTestSvc.ListResultsAfter(c.Request.Context(), planID, limit, afterID)
	if err != nil {
		response.InternalError(c, err.Error())
		return
	}
	c.JSON(http.StatusOK, results)
}
