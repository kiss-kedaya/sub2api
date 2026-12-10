package admin

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

type adminSubsiteMigrationFilterReq struct {
	SourceType                string  `json:"source_type"`
	UserIDs                   []int64 `json:"user_ids"`
	RegisteredAfter           string  `json:"registered_after"`
	RegisteredBefore          string  `json:"registered_before"`
	IncludeNegativeBalance    bool    `json:"include_negative_balance"`
	IncludeDownstreamInviters bool    `json:"include_downstream_inviters"`
	SkipIncompatibleKeyUsers  bool    `json:"skip_incompatible_key_users"`
	CustomRatePolicy          string  `json:"custom_rate_policy"`
	Limit                     int     `json:"limit"`
}

func parseOptionalMigrationTime(raw string) (*time.Time, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, nil
	}
	for _, layout := range []string{time.RFC3339, time.RFC3339Nano, "2006-01-02"} {
		if t, err := time.Parse(layout, trimmed); err == nil {
			u := t.UTC()
			return &u, nil
		}
	}
	return nil, errors.New("invalid timestamp format")
}

func (r adminSubsiteMigrationFilterReq) toFilterInput() (service.SubsiteUserMigrationFilterInput, error) {
	after, err := parseOptionalMigrationTime(r.RegisteredAfter)
	if err != nil {
		return service.SubsiteUserMigrationFilterInput{}, err
	}
	before, err := parseOptionalMigrationTime(r.RegisteredBefore)
	if err != nil {
		return service.SubsiteUserMigrationFilterInput{}, err
	}
	return service.SubsiteUserMigrationFilterInput{
		SourceType:                r.SourceType,
		UserIDs:                   r.UserIDs,
		RegisteredAfter:           after,
		RegisteredBefore:          before,
		IncludeNegativeBalance:    r.IncludeNegativeBalance,
		IncludeDownstreamInviters: r.IncludeDownstreamInviters,
		SkipIncompatibleKeyUsers:  r.SkipIncompatibleKeyUsers,
		CustomRatePolicy:          r.CustomRatePolicy,
		Limit:                     r.Limit,
	}, nil
}

// PreviewUserMigration POST /api/v1/admin/subsites/:id/user-migrations/preview
func (h *SubsiteHandler) PreviewUserMigration(c *gin.Context) {
	middleware.SkipAudit(c)
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	subsiteID, ok := parseAdminSubsiteID(c, "id")
	if !ok {
		return
	}
	var req adminSubsiteMigrationFilterReq
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	filter, err := req.toFilterInput()
	if err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid registered_after or registered_before format", "INVALID_REQUEST", nil)
		return
	}
	res, err := h.consoleSvc.AdminPreviewSubsiteUserMigration(c.Request.Context(), subsiteID, filter)
	if response.ErrorFrom(c, err) {
		return
	}
	response.Success(c, res)
}

// ExecuteUserMigration POST /api/v1/admin/subsites/:id/user-migrations
func (h *SubsiteHandler) ExecuteUserMigration(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	subsiteID, ok := parseAdminSubsiteID(c, "id")
	if !ok {
		return
	}
	var req struct {
		adminSubsiteMigrationFilterReq
		IdempotencyKey string `json:"idempotency_key" binding:"required"`
		Note           string `json:"note"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	filter, err := req.toFilterInput()
	if err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid registered_after or registered_before format", "INVALID_REQUEST", nil)
		return
	}
	detail, err := h.consoleSvc.AdminExecuteSubsiteUserMigration(
		c.Request.Context(),
		subsiteID,
		adminActorID(c),
		service.SubsiteUserMigrationExecuteInput{
			SubsiteUserMigrationFilterInput: filter,
			IdempotencyKey:                  req.IdempotencyKey,
			Note:                            req.Note,
		},
		ip.GetClientIP(c),
	)
	if response.ErrorFrom(c, err) {
		return
	}
	response.Success(c, detail)
}

// ListUserMigrationBatches GET /api/v1/admin/subsites/:id/user-migrations
func (h *SubsiteHandler) ListUserMigrationBatches(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	subsiteID, ok := parseAdminSubsiteID(c, "id")
	if !ok {
		return
	}
	page, pageSize := response.ParsePagination(c)
	items, pg, err := h.consoleSvc.AdminListSubsiteUserMigrationBatches(
		c.Request.Context(),
		subsiteID,
		pagination.PaginationParams{Page: page, PageSize: pageSize},
	)
	if response.ErrorFrom(c, err) {
		return
	}
	var total int64
	effectivePage := page
	effectivePageSize := pageSize
	pages := 0
	if pg != nil {
		total = pg.Total
		if pg.Page > 0 {
			effectivePage = pg.Page
		}
		if pg.PageSize > 0 {
			effectivePageSize = pg.PageSize
		}
		pages = pg.Pages
	}
	response.Success(c, gin.H{
		"items":     items,
		"total":     total,
		"page":      effectivePage,
		"page_size": effectivePageSize,
		"pages":     pages,
	})
}

// GetUserMigrationBatch GET /api/v1/admin/subsites/:id/user-migrations/:batch_id
func (h *SubsiteHandler) GetUserMigrationBatch(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	subsiteID, ok := parseAdminSubsiteID(c, "id")
	if !ok {
		return
	}
	batchID, ok := parseAdminSubsiteID(c, "batch_id")
	if !ok {
		return
	}
	detail, err := h.consoleSvc.AdminGetSubsiteUserMigrationBatch(c.Request.Context(), subsiteID, batchID)
	if response.ErrorFrom(c, err) {
		return
	}
	response.Success(c, detail)
}

// RollbackUserMigration POST /api/v1/admin/subsites/:id/user-migrations/:batch_id/rollback
func (h *SubsiteHandler) RollbackUserMigration(c *gin.Context) {
	if h == nil || h.consoleSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	subsiteID, ok := parseAdminSubsiteID(c, "id")
	if !ok {
		return
	}
	batchID, ok := parseAdminSubsiteID(c, "batch_id")
	if !ok {
		return
	}
	var req struct {
		UserIDs     []int64 `json:"user_ids"`
		Reason      string  `json:"reason" binding:"required"`
		SkipBlocked bool    `json:"skip_blocked"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid request parameters", "INVALID_REQUEST", nil)
		return
	}
	res, err := h.consoleSvc.AdminRollbackSubsiteUserMigration(
		c.Request.Context(),
		subsiteID,
		batchID,
		adminActorID(c),
		service.SubsiteUserMigrationRollbackInput{
			UserIDs:     req.UserIDs,
			Reason:      req.Reason,
			SkipBlocked: req.SkipBlocked,
		},
		ip.GetClientIP(c),
	)
	if err != nil {
		var blockedErr *service.SubsiteUserMigrationRollbackBlockedError
		if errors.As(err, &blockedErr) {
			c.Set("response_error_reason", "SUBSITE_MIGRATION_ROLLBACK_BLOCKED")
			var md map[string]string
			if raw, mErr := json.Marshal(blockedErr.BlockedUsers); mErr == nil {
				md = map[string]string{"blocked_users": string(raw)}
			}
			c.JSON(http.StatusConflict, response.Response{
				Code:     http.StatusConflict,
				Message:  blockedErr.Error(),
				Reason:   "SUBSITE_MIGRATION_ROLLBACK_BLOCKED",
				Metadata: md,
				Data: gin.H{
					"blocked_users": blockedErr.BlockedUsers,
				},
			})
			return
		}
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, res)
}
