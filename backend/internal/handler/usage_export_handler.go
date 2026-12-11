package handler

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// SetExportService attaches the shared UsageExportService to the user UsageHandler.
func (h *UsageHandler) SetExportService(exportService *service.UsageExportService) {
	if h != nil {
		h.exportService = exportService
	}
}

type createUserUsageExportRequest struct {
	Format             string `json:"format"`
	Locale             string `json:"locale"`
	TeamID             *int64 `json:"team_id"`
	UserID             *int64 `json:"user_id"`
	APIKeyID           *int64 `json:"api_key_id"`
	GroupID            *int64 `json:"group_id"`
	Model              string `json:"model"`
	RequestType        string `json:"request_type"`
	Stream             *bool  `json:"stream"`
	NativeCompactionV2 *bool  `json:"native_compaction_v2"`
	BillingType        *int8  `json:"billing_type"`
	BillingMode        string `json:"billing_mode"`
	RequestID          string `json:"request_id"`
	StartDate          string `json:"start_date"`
	EndDate            string `json:"end_date"`
	Timezone           string `json:"timezone"`
	SortBy             string `json:"sort_by"`
	SortOrder          string `json:"sort_order"`
}

// CreateExportJob POST /api/v1/usage/exports
func (h *UsageHandler) CreateExportJob(c *gin.Context) {
	if h.exportService == nil {
		response.ErrorFrom(c, service.ErrUsageExportServiceUnavailable)
		return
	}
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}

	var req createUserUsageExportRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "Invalid export request: "+err.Error())
		return
	}

	personalAPIKeyAuth := isPersonalAPIKeyAuth(c)
	var teamIDPtr *int64
	var teamOnlyUserID *int64
	filterUserID := subject.UserID
	if req.TeamID != nil && *req.TeamID > 0 {
		if personalAPIKeyAuth {
			response.ErrorFrom(c, infraerrors.Forbidden(
				"PERSONAL_API_KEY_FORBIDDEN",
				"Personal API key cannot access team usage",
			))
			return
		}
		if h.teamService == nil {
			response.InternalError(c, "Team service not available")
			return
		}
		tid := *req.TeamID
		onlyUID, err := h.teamService.ResolveTeamUsageScope(c.Request.Context(), tid, subject.UserID)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		teamIDPtr = &tid
		teamOnlyUserID = onlyUID
		if onlyUID != nil {
			filterUserID = *onlyUID
		} else {
			filterUserID = 0
			if req.UserID != nil && *req.UserID > 0 {
				if err := h.teamService.EnsureTeamMember(c.Request.Context(), tid, *req.UserID); err != nil {
					response.ErrorFrom(c, err)
					return
				}
				filterUserID = *req.UserID
			}
		}
	}

	var apiKeyID int64
	if req.APIKeyID != nil && *req.APIKeyID > 0 {
		if h.apiKeyService == nil {
			response.InternalError(c, "API key service not available")
			return
		}
		apiKey, err := h.apiKeyService.GetByID(c.Request.Context(), *req.APIKeyID)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		if teamIDPtr != nil {
			if apiKey.TeamID == nil || *apiKey.TeamID != *teamIDPtr {
				response.Forbidden(c, "API key does not belong to the requested team")
				return
			}
			if teamOnlyUserID != nil && apiKey.UserID != subject.UserID {
				response.Forbidden(c, "Not authorized to access this API key's usage records")
				return
			}
		} else if apiKey.UserID != subject.UserID {
			response.Forbidden(c, "Not authorized to access this API key's usage records")
			return
		} else if personalAPIKeyAuth && apiKey.TeamID != nil {
			response.ErrorFrom(c, infraerrors.Forbidden(
				"PERSONAL_API_KEY_FORBIDDEN",
				"Personal API key cannot access team API key usage",
			))
			return
		}
		apiKeyID = *req.APIKeyID
	}

	var groupID int64
	if req.GroupID != nil && *req.GroupID > 0 {
		groupID = *req.GroupID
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
		t, err := timezone.ParseInUserLocation("2006-01-02", startDateStr, userTZ)
		if err != nil {
			response.BadRequest(c, "Invalid start_date format, use YYYY-MM-DD")
			return
		}
		startPtr = &t
	}
	if endDateStr != "" {
		t, err := timezone.ParseInUserLocation("2006-01-02", endDateStr, userTZ)
		if err != nil {
			response.BadRequest(c, "Invalid end_date format, use YYYY-MM-DD")
			return
		}
		endExclusive := t.AddDate(0, 0, 1)
		endPtr = &endExclusive
	}
	if startPtr != nil && endPtr != nil && !startPtr.Before(*endPtr) {
		response.BadRequest(c, "start_date must not be after end_date")
		return
	}

	requestID := strings.TrimSpace(req.RequestID)
	if err := validateUserUsageRequestIDSearch(requestID, startPtr, endPtr); err != nil {
		response.BadRequest(c, err.Error())
		return
	}

	var subsiteID *int64
	if h.apiKeyService != nil && h.apiKeyService.SubsiteService() != nil {
		if sid, err := h.apiKeyService.SubsiteService().GetUserSubsiteIDCached(c.Request.Context(), subject.UserID); err == nil && sid != nil && *sid > 0 {
			subsiteID = sid
		}
	}

	job, err := h.exportService.CreateJob(c.Request.Context(), service.CreateUsageExportJobInput{
		Scope:       service.UsageExportScopeUser,
		ActorUserID: subject.UserID,
		SubsiteID:   subsiteID,
		Format:      req.Format,
		Locale:      req.Locale,
		Filters: service.UsageExportFilters{
			UserID:                         filterUserID,
			TeamID:                         teamIDPtr,
			PersonalOnly:                   teamIDPtr == nil,
			APIKeyID:                       apiKeyID,
			GroupID:                        groupID,
			RequestID:                      requestID,
			ExcludeUpstreamRequestIDSearch: true,
			Model:                          strings.TrimSpace(req.Model),
			RequestType:                    requestType,
			Stream:                         stream,
			NativeCompactionV2:             req.NativeCompactionV2,
			BillingType:                    req.BillingType,
			BillingMode:                    billingMode,
			StartTime:                      startPtr,
			EndTime:                        endPtr,
			StartDateLabel:                 startDateStr,
			EndDateLabel:                   endDateStr,
			Timezone:                       userTZ,
			SortBy:                         strings.TrimSpace(req.SortBy),
			SortOrder:                      strings.TrimSpace(req.SortOrder),
		},
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, job)
}

// ListExportJobs GET /api/v1/usage/exports
func (h *UsageHandler) ListExportJobs(c *gin.Context) {
	if h.exportService == nil {
		response.ErrorFrom(c, service.ErrUsageExportServiceUnavailable)
		return
	}
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	limit := 20
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 {
			limit = n
		}
	}
	jobs, err := h.exportService.ListJobsWithOptions(
		c.Request.Context(),
		service.UsageExportScopeUser,
		subject.UserID,
		limit,
		service.UsageExportAccessOptions{ForbidTeamJobs: isPersonalAPIKeyAuth(c)},
	)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"items": jobs})
}

// CancelExportJob POST /api/v1/usage/exports/:id/cancel
func (h *UsageHandler) CancelExportJob(c *gin.Context) {
	if h.exportService == nil {
		response.ErrorFrom(c, service.ErrUsageExportServiceUnavailable)
		return
	}
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	jobID, err := service.ParseUsageExportJobID(c.Param("id"))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	job, err := h.exportService.CancelJobWithOptions(
		c.Request.Context(),
		jobID,
		service.UsageExportScopeUser,
		subject.UserID,
		service.UsageExportAccessOptions{ForbidTeamJobs: isPersonalAPIKeyAuth(c)},
	)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, job)
}

// DownloadExportJob GET /api/v1/usage/exports/:id/download
func (h *UsageHandler) DownloadExportJob(c *gin.Context) {
	if h.exportService == nil {
		response.ErrorFrom(c, service.ErrUsageExportServiceUnavailable)
		return
	}
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	jobID, err := service.ParseUsageExportJobID(c.Param("id"))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	file, err := h.exportService.GetDownloadFileWithOptions(
		c.Request.Context(),
		jobID,
		service.UsageExportScopeUser,
		subject.UserID,
		service.UsageExportAccessOptions{ForbidTeamJobs: isPersonalAPIKeyAuth(c)},
	)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	writeUsageExportDownload(c, file)
}

func writeUsageExportDownload(c *gin.Context, file *service.UsageExportJobFile) {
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
