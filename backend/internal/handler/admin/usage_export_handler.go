package admin

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/adminaccess"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// SetExportService attaches the shared UsageExportService to the admin UsageHandler.
func (h *UsageHandler) SetExportService(exportService *service.UsageExportService) {
	if h != nil {
		h.exportService = exportService
	}
}

type createAdminUsageExportRequest struct {
	Format                string `json:"format"`
	Locale                string `json:"locale"`
	UserID                *int64 `json:"user_id"`
	TeamID                *int64 `json:"team_id"`
	APIKeyID              *int64 `json:"api_key_id"`
	AccountID             *int64 `json:"account_id"`
	GroupID               *int64 `json:"group_id"`
	Model                 string `json:"model"`
	RequestID             string `json:"request_id"`
	RequestType           string `json:"request_type"`
	Stream                *bool  `json:"stream"`
	NativeCompactionV2    *bool  `json:"native_compaction_v2"`
	BillingType           *int8  `json:"billing_type"`
	BillingMode           string `json:"billing_mode"`
	UpstreamModelMismatch *bool  `json:"upstream_model_mismatch"`
	StartDate             string `json:"start_date"`
	EndDate               string `json:"end_date"`
	Timezone              string `json:"timezone"`
	SortBy                string `json:"sort_by"`
	SortOrder             string `json:"sort_order"`
}

func requireAdminExportActor(c *gin.Context) (int64, bool) {
	if middleware.IsAdminObserver(c) {
		response.Forbidden(c, "Usage export is unavailable for observers")
		return 0, false
	}
	if adminaccess.FromContext(c.Request.Context()) != nil {
		response.Forbidden(c, "Usage export is unavailable for scoped admin API keys")
		return 0, false
	}
	subject, ok := middleware.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "Admin not authenticated")
		return 0, false
	}
	return subject.UserID, true
}

// CreateExportJob POST /api/v1/admin/usage/exports
func (h *UsageHandler) CreateExportJob(c *gin.Context) {
	if h.exportService == nil {
		response.ErrorFrom(c, service.ErrUsageExportServiceUnavailable)
		return
	}
	actorID, ok := requireAdminExportActor(c)
	if !ok {
		return
	}

	var req createAdminUsageExportRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid export request: "+err.Error())
		return
	}

	var userID, apiKeyID, accountID, groupID int64
	if req.UserID != nil && *req.UserID > 0 {
		userID = *req.UserID
	}
	if req.APIKeyID != nil && *req.APIKeyID > 0 {
		apiKeyID = *req.APIKeyID
	}
	if req.AccountID != nil && *req.AccountID > 0 {
		accountID = *req.AccountID
	}
	if req.GroupID != nil && *req.GroupID > 0 {
		groupID = *req.GroupID
	}
	var teamID *int64
	if req.TeamID != nil && *req.TeamID > 0 {
		tid := *req.TeamID
		teamID = &tid
	}

	var requestType *int16
	stream := req.Stream
	if rtStr := strings.TrimSpace(req.RequestType); rtStr != "" {
		parsed, err := service.ParseUsageRequestType(rtStr)
		if err != nil {
			response.BadRequest(c, err.Error())
			return
		}
		v := int16(parsed)
		requestType = &v
		stream = nil
	}

	billingMode := strings.TrimSpace(req.BillingMode)
	if billingMode != "" && !service.BillingMode(billingMode).IsValidUsageFilter() {
		response.BadRequest(c, "Invalid billing_mode")
		return
	}

	userTZ := strings.TrimSpace(req.Timezone)
	var startPtr, endPtr *time.Time
	startDateStr := strings.TrimSpace(req.StartDate)
	endDateStr := strings.TrimSpace(req.EndDate)
	if startDateStr != "" {
		t, err := parseUsageDateBoundary(startDateStr, userTZ, false)
		if err != nil {
			response.BadRequest(c, "Invalid start_date format, use YYYY-MM-DD or YYYY-MM-DDTHH:mm:ss")
			return
		}
		startPtr = &t
	}
	if endDateStr != "" {
		t, err := parseUsageDateBoundary(endDateStr, userTZ, true)
		if err != nil {
			response.BadRequest(c, "Invalid end_date format, use YYYY-MM-DD or YYYY-MM-DDTHH:mm:ss")
			return
		}
		endPtr = &t
	}
	if startPtr != nil && endPtr != nil && !startPtr.Before(*endPtr) {
		response.BadRequest(c, "start_date must not be after end_date")
		return
	}

	requestID := strings.TrimSpace(req.RequestID)
	if err := validateAdminUsageRequestIDSearch(requestID, startPtr, endPtr); err != nil {
		response.BadRequest(c, err.Error())
		return
	}

	job, err := h.exportService.CreateJob(c.Request.Context(), service.CreateUsageExportJobInput{
		Scope:       service.UsageExportScopeAdmin,
		ActorUserID: actorID,
		Format:      req.Format,
		Locale:      req.Locale,
		Filters: service.UsageExportFilters{
			UserID:                userID,
			TeamID:                teamID,
			APIKeyID:              apiKeyID,
			AccountID:             accountID,
			GroupID:               groupID,
			RequestID:             requestID,
			Model:                 strings.TrimSpace(req.Model),
			RequestType:           requestType,
			Stream:                stream,
			NativeCompactionV2:    req.NativeCompactionV2,
			BillingType:           req.BillingType,
			BillingMode:           billingMode,
			UpstreamModelMismatch: req.UpstreamModelMismatch,
			StartTime:             startPtr,
			EndTime:               endPtr,
			StartDateLabel:        startDateStr,
			EndDateLabel:          endDateStr,
			Timezone:              userTZ,
			SortBy:                strings.TrimSpace(req.SortBy),
			SortOrder:             strings.TrimSpace(req.SortOrder),
		},
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, job)
}

// ListExportJobs GET /api/v1/admin/usage/exports
func (h *UsageHandler) ListExportJobs(c *gin.Context) {
	if h.exportService == nil {
		response.ErrorFrom(c, service.ErrUsageExportServiceUnavailable)
		return
	}
	actorID, ok := requireAdminExportActor(c)
	if !ok {
		return
	}
	limit := 20
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	jobs, err := h.exportService.ListJobs(c.Request.Context(), service.UsageExportScopeAdmin, actorID, limit)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"items": jobs})
}

// CancelExportJob POST /api/v1/admin/usage/exports/:id/cancel
func (h *UsageHandler) CancelExportJob(c *gin.Context) {
	if h.exportService == nil {
		response.ErrorFrom(c, service.ErrUsageExportServiceUnavailable)
		return
	}
	actorID, ok := requireAdminExportActor(c)
	if !ok {
		return
	}
	jobID, err := service.ParseUsageExportJobID(c.Param("id"))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	job, err := h.exportService.CancelJob(c.Request.Context(), jobID, service.UsageExportScopeAdmin, actorID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, job)
}

// DownloadExportJob GET /api/v1/admin/usage/exports/:id/download
func (h *UsageHandler) DownloadExportJob(c *gin.Context) {
	if h.exportService == nil {
		response.ErrorFrom(c, service.ErrUsageExportServiceUnavailable)
		return
	}
	actorID, ok := requireAdminExportActor(c)
	if !ok {
		return
	}
	jobID, err := service.ParseUsageExportJobID(c.Param("id"))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	file, err := h.exportService.GetDownloadFile(c.Request.Context(), jobID, service.UsageExportScopeAdmin, actorID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	writeAdminUsageExportDownload(c, file)
}

func writeAdminUsageExportDownload(c *gin.Context, file *service.UsageExportJobFile) {
	fileName := file.Job.FileName
	if fileName == "" {
		fileName = fmt.Sprintf("usage_export_%d.%s", file.Job.ID, file.Job.Format)
	}
	contentType := file.Job.ContentType
	if contentType == "" {
		contentType = "application/octet-stream"
	}

	if file.Compressed {
		gz, err := gzip.NewReader(bytes.NewReader(file.Data))
		if err != nil {
			response.InternalError(c, "Failed to decompress export file")
			return
		}
		defer func() { _ = gz.Close() }()
		c.Header("Cache-Control", "private, no-store")
		c.Header("Vary", "Authorization, Cookie")
		c.Header("X-Content-Type-Options", "nosniff")
		c.Header("Content-Type", contentType)
		c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, fileName))
		if file.RawSize > 0 {
			c.Header("Content-Length", strconv.FormatInt(file.RawSize, 10))
		}
		c.Status(http.StatusOK)
		_, _ = io.Copy(c.Writer, gz)
		return
	}

	c.Header("Cache-Control", "private, no-store")
	c.Header("Vary", "Authorization, Cookie")
	c.Header("X-Content-Type-Options", "nosniff")
	c.Header("Content-Type", contentType)
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, fileName))
	c.Header("Content-Length", strconv.Itoa(len(file.Data)))
	c.Data(http.StatusOK, contentType, file.Data)
}
