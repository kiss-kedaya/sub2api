package handler

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	pkghttputil "github.com/Wei-Shaw/sub2api/internal/pkg/httputil"
	"github.com/Wei-Shaw/sub2api/internal/pkg/openaivideo"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"go.uber.org/zap"
)

func openAIFilesAPIAllowed(apiKey *service.APIKey) bool {
	if apiKey == nil {
		return false
	}
	if apiKey.Group == nil {
		return true
	}
	if apiKey.Group.Platform == service.PlatformOpenAI || apiKey.Group.Platform == service.PlatformComposite {
		return true
	}
	return len(apiKey.CandidateGroupIDs()) > 1
}

func (h *OpenAIGatewayHandler) writeOpenAIFilesUnsupportedPlatform(c *gin.Context) {
	service.MarkOpsClientBusinessLimited(c, service.OpsClientBusinessLimitedReasonLocalFeatureGate)
	h.errorResponse(c, http.StatusNotFound, "not_found_error", "Files API is not supported for this platform")
}

func (h *OpenAIGatewayHandler) writeOpenAIFileRoutingError(c *gin.Context, err error, streamStarted bool) {
	var routeErr *service.OpenAIFileRoutingError
	if errors.As(err, &routeErr) && routeErr != nil {
		if routeErr.RetryAfterSeconds > 0 && !streamStarted {
			c.Header("Retry-After", strconv.Itoa(routeErr.RetryAfterSeconds))
		}
		h.handleStreamingAwareError(c, routeErr.Status, routeErr.Code, routeErr.Message, streamStarted)
		return
	}
	switch {
	case errors.Is(err, service.ErrOpenAIFileInvalidID),
		errors.Is(err, service.ErrOpenAIFileCrossAccountConflict),
		errors.Is(err, service.ErrOpenAIFileMissingServerFileID),
		errors.Is(err, service.ErrOpenAIFileMixedStorageConflict),
		errors.Is(err, service.ErrOpenAIStagedFileUnsupportedEndpoint):
		h.handleStreamingAwareError(c, http.StatusBadRequest, "invalid_request_error", err.Error(), streamStarted)
	case errors.Is(err, service.ErrOpenAIFileNotFound):
		h.handleStreamingAwareError(c, http.StatusNotFound, "file_not_found", "File not found or not accessible", streamStarted)
	case errors.Is(err, service.ErrOpenAIFileAccountUnavailable):
		h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "service_unavailable", err.Error(), streamStarted)
	default:
		h.handleStreamingAwareError(c, http.StatusServiceUnavailable, "server_error", "File metadata store is temporarily unavailable", streamStarted)
	}
}

func (h *OpenAIGatewayHandler) prepareOpenAIFilesAuth(c *gin.Context, component string) (*service.APIKey, middleware2.AuthSubject, *zap.Logger, bool) {
	c.Request = c.Request.WithContext(h.gatewayService.PrepareSchedulerRequestContext(c.Request.Context()))
	apiKey, ok := middleware2.GetAPIKeyFromContext(c)
	if !ok || apiKey == nil {
		h.errorResponse(c, http.StatusUnauthorized, "authentication_error", "Invalid API key")
		return nil, middleware2.AuthSubject{}, nil, false
	}
	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok {
		h.errorResponse(c, http.StatusInternalServerError, "api_error", "User context not found")
		return nil, middleware2.AuthSubject{}, nil, false
	}
	reqLog := requestLogger(
		c,
		component,
		zap.Int64("user_id", subject.UserID),
		zap.Int64("api_key_id", apiKey.ID),
		zap.Any("group_id", apiKey.GroupID),
	)
	if !h.ensureResponsesDependencies(c, reqLog) {
		return nil, middleware2.AuthSubject{}, nil, false
	}
	if !openAIFilesAPIAllowed(apiKey) {
		h.writeOpenAIFilesUnsupportedPlatform(c)
		return nil, middleware2.AuthSubject{}, nil, false
	}
	return apiKey, subject, reqLog, true
}

// FilesUpload handles POST /v1/files (multipart/form-data) with bounded O(1)-RAM
// disk spooling, tenant-isolated Redis binding, capability-aware failover, and
// orphan cleanup if metadata persistence fails.
func (h *OpenAIGatewayHandler) FilesUpload(c *gin.Context) {
	streamStarted := false
	defer h.recoverResponsesPanic(c, &streamStarted)

	requestStart := time.Now()
	apiKey, subject, reqLog, ok := h.prepareOpenAIFilesAuth(c, "handler.openai_gateway.files_upload")
	if !ok {
		return
	}
	setOpsRequestContext(c, "files", false)
	setOpsEndpointContext(c, "", int16(service.RequestTypeSync))

	if h.errorPassthroughService != nil {
		service.BindErrorPassthroughService(c, h.errorPassthroughService)
	}
	subscription, _ := middleware2.GetSubscriptionFromContext(c)
	service.SetOpsLatencyMs(c, service.OpsAuthLatencyMsKey, time.Since(requestStart).Milliseconds())

	// Gate balance/quota/disabled status BEFORE spooling upload bytes or hitting upstream.
	if err := h.billingCacheService.CheckBillingEligibility(c.Request.Context(), apiKey.User, apiKey, apiKey.Group, subscription, service.PlatformOpenAI); err != nil {
		reqLog.Info("openai_files.upload_billing_eligibility_failed", zap.Error(err))
		writeBillingErrorResponse(c, err, h.errorResponse)
		return
	}

	tenant := service.ResolveOpenAIFileTenant(apiKey, subject.UserID)
	if err := h.gatewayService.CheckOpenAIFilesUploadPreconditions(c.Request.Context(), tenant); err != nil {
		if errors.Is(err, service.ErrOpenAIFileTooManyFiles) {
			h.errorResponse(c, http.StatusTooManyRequests, "rate_limit_error", err.Error())
			return
		}
		reqLog.Warn("openai_files.upload_store_precheck_failed", zap.Error(err))
		h.errorResponse(c, http.StatusServiceUnavailable, "server_error", "File metadata store is temporarily unavailable")
		return
	}

	userReleaseFunc, acquired := h.acquireResponsesUserSlot(c, subject.UserID, subject.Concurrency, false, &streamStarted, reqLog)
	if !acquired {
		return
	}
	if userReleaseFunc != nil {
		defer userReleaseFunc()
	}

	spooled, err := h.gatewayService.SpoolOpenAIFileUpload(c.GetHeader("Content-Type"), c.Request.Body)
	if err != nil {
		var maxBytesErr *http.MaxBytesError
		var valErr *service.OpenAIFileValidationError
		switch {
		case errors.As(err, &maxBytesErr):
			h.errorResponse(c, http.StatusRequestEntityTooLarge, "invalid_request_error", fmt.Sprintf("File upload exceeds maximum allowed size of %d bytes", maxBytesErr.Limit))
		case errors.Is(err, service.ErrOpenAIFileSpoolBudgetExceeded):
			c.Header("Retry-After", "5")
			h.errorResponse(c, http.StatusServiceUnavailable, "service_unavailable", err.Error())
		case errors.As(err, &valErr):
			h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", valErr.Message)
		case pkghttputil.IsRequestBodyReadTimeout(err):
			h.errorResponse(c, http.StatusRequestTimeout, "invalid_request_error", "Request body read timed out")
		default:
			if failoverClientGone(c) {
				return
			}
			reqLog.Warn("openai_files.upload_spool_failed", zap.Error(err))
			h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "Failed to read multipart file upload")
		}
		return
	}
	defer func() { _ = spooled.Close() }()

	reqLog = reqLog.With(
		zap.String("purpose", spooled.Purpose),
		zap.Int64("file_bytes", spooled.FileBytes),
		zap.Bool("is_video", spooled.IsVideo),
	)

	sessionHash := h.gatewayService.GenerateExplicitSessionHash(c, nil)
	maxAccountSwitches := h.maxAccountSwitches
	if maxAccountSwitches <= 0 {
		maxAccountSwitches = 3
	}
	maxUnsupportedProbes := max(maxAccountSwitches, 16)
	switchCount := 0
	unsupportedProbeCount := 0
	profitVetoCount := 0
	failedAccountIDs := make(map[int64]struct{})
	sameAccountRetryCount := make(map[int64]int)
	budget := newFailoverBudgetForBodySize(int(min(spooled.Size, int64(2*1024*1024))))
	var lastFailoverErr *service.UpstreamFailoverError
	accountSlotBusySeen := false
	canStageVideo := spooled.IsVideo && h.gatewayService.VideoStagingAvailable()
	sawTransientUpstreamError := false
	confirmedUnsupportedIDs := make(map[int64]struct{})
	originalGroupID := int64(0)
	if apiKey.GroupID != nil {
		originalGroupID = *apiKey.GroupID
	}
	if canStageVideo && strings.EqualFold(spooled.Purpose, "user_data") && h.gatewayService.ShouldStageOpenAIVideoDirectly() {
		h.stageOpenAIVideoUploadResponse(c, apiKey, tenant, originalGroupID, spooled, reqLog)
		return
	}
	canFallbackToVideoStaging := func(selErr error) bool {
		return canStageVideo &&
			!sawTransientUpstreamError &&
			!accountSlotBusySeen &&
			!errors.Is(selErr, service.ErrSchedulerCacheNotReady) &&
			h.gatewayService.CanFallbackOpenAIVideoUploadToStaging(c.Request.Context(), apiKey, confirmedUnsupportedIDs)
	}

	for {
		if failoverClientGone(c) {
			return
		}
		selection, _, routedKey, selErr := h.gatewayService.SelectAccountForOpenAIFilesAlongKeyRoutes(
			c.Request.Context(),
			apiKey,
			sessionHash,
			spooled.IsVideo,
			failedAccountIDs,
		)
		if selErr != nil || selection == nil || selection.Account == nil {
			if failoverClientGone(c) {
				return
			}
			if canFallbackToVideoStaging(selErr) {
				h.stageOpenAIVideoUploadResponse(c, apiKey, tenant, originalGroupID, spooled, reqLog)
				return
			}
			if lastFailoverErr != nil {
				h.handleFailoverExhausted(c, lastFailoverErr, false)
				return
			}
			if accountSlotBusySeen {
				h.handleOpenAIAccountSlotBusyExhausted(c, false, reqLog)
				return
			}
			reqLog.Warn("openai_files.account_select_failed", zap.Error(selErr))
			h.errorResponse(c, http.StatusServiceUnavailable, "service_unavailable", "No available OpenAI API-key accounts support /v1/files")
			return
		}

		account := selection.Account
		effectiveKey := apiKey
		if routedKey != nil {
			effectiveKey = routedKey
		}
		setOpsSelectedAccountModel(c, account)

		accountReleaseFunc, slotResult := h.acquireResponsesAccountSlotWithFailover(c, effectiveKey.GroupID, sessionHash, selection, false, &streamStarted, reqLog, lastFailoverErr, nil)
		switch h.openAISlotLoopActionWithFailover(c, slotResult, account.ID, effectiveKey.GroupID, sessionHash, failedAccountIDs, &profitVetoCount, false, reqLog, &accountSlotBusySeen, lastFailoverErr, nil) {
		case openAISlotLoopStop:
			return
		case openAISlotLoopRotate:
			continue
		}

		service.ClearOpsUpstreamStatusCode(c)
		uploadRes, uploadErr := func() (*service.OpenAIFileUploadUpstreamResult, error) {
			defer func() {
				if accountReleaseFunc != nil {
					accountReleaseFunc()
				}
			}()
			return h.gatewayService.ForwardOpenAIFileUpload(c.Request.Context(), c, account, spooled)
		}()

		if uploadErr != nil {
			var failoverErr *service.UpstreamFailoverError
			if errors.As(uploadErr, &failoverErr) {
				isUnsupportedEndpoint := service.IsOpenAIFilesEndpointUnsupportedError(failoverErr.StatusCode, failoverErr.ResponseBody)
				if isUnsupportedEndpoint {
					confirmedUnsupportedIDs[account.ID] = struct{}{}
				} else {
					sawTransientUpstreamError = true
				}
				if failoverErr.ShouldReportAccountScheduleFailure() {
					h.gatewayService.ReportOpenAIAccountScheduleResult(account, "", false, nil, failoverErr)
				}
				if failoverClientGone(c) {
					return
				}
				if !isUnsupportedEndpoint && failoverErr.ShouldRetryNextAccount() && failoverErr.RetryableOnSameAccount {
					retryLimit := effectiveSameAccountRetryLimit(failoverErr, account)
					if !service.PreferAlternativeUpstream(c.Request.Context()) &&
						sameAccountRetryAllowed(failoverErr, sameAccountRetryCount[account.ID], retryLimit) &&
						!h.gatewayService.AccountCircuitOpen(account.ID) {
						recordLastFailoverErrForContext(c, &lastFailoverErr, failoverErr)
						sameAccountRetryCount[account.ID]++
						retryDelay := sameAccountRetryWait(failoverErr, sameAccountRetryCount[account.ID])
						select {
						case <-c.Request.Context().Done():
							return
						case <-time.After(retryDelay):
						}
						continue
					}
				}
				if isUnsupportedEndpoint {
					h.gatewayService.RecordOpenAIAccountSwitch()
					failedAccountIDs[account.ID] = struct{}{}
					recordLastFailoverErrForContext(c, &lastFailoverErr, failoverErr)
					if unsupportedProbeCount >= maxUnsupportedProbes {
						if canFallbackToVideoStaging(nil) {
							h.stageOpenAIVideoUploadResponse(c, apiKey, tenant, originalGroupID, spooled, reqLog)
							return
						}
						h.handleFailoverExhausted(c, lastFailoverErr, false)
						return
					}
					unsupportedProbeCount++
					continue
				}
				if reason := budget.spend(time.Now()); reason != "" {
					logFailoverBudgetExhausted(reqLog, reason, account.ID, failoverErr.StatusCode, &budget)
					if canFallbackToVideoStaging(nil) {
						h.stageOpenAIVideoUploadResponse(c, apiKey, tenant, originalGroupID, spooled, reqLog)
						return
					}
					recordLastFailoverErrForContext(c, &lastFailoverErr, failoverErr)
					markFailoverBudgetExhausted(lastFailoverErr)
					h.handleFailoverExhausted(c, lastFailoverErr, false)
					return
				}
				h.gatewayService.RecordOpenAIAccountSwitch()
				failedAccountIDs[account.ID] = struct{}{}
				recordLastFailoverErrForContext(c, &lastFailoverErr, failoverErr)
				if !fillSchedulingSwitchAllowed(switchCount, maxAccountSwitches) {
					if canFallbackToVideoStaging(nil) {
						h.stageOpenAIVideoUploadResponse(c, apiKey, tenant, originalGroupID, spooled, reqLog)
						return
					}
					h.handleFailoverExhausted(c, lastFailoverErr, false)
					return
				}
				switchCount++
				continue
			}
			reqLog.Warn("openai_files.upload_forward_failed", zap.Int64("account_id", account.ID), zap.Error(uploadErr))
			h.errorResponse(c, http.StatusBadGateway, "upstream_error", "Failed to upload file to upstream")
			return
		}

		// Deterministic upstream 4xx (not failover): return upstream JSON directly.
		if uploadRes.StatusCode >= 400 || uploadRes.Record == nil {
			h.gatewayService.WriteFilesUpstreamJSON(c, uploadRes.StatusCode, uploadRes.ResponseBody, uploadRes.Headers)
			return
		}

		routedGroupID := originalGroupID
		if effectiveKey.GroupID != nil && *effectiveKey.GroupID > 0 {
			routedGroupID = *effectiveKey.GroupID
		}
		record := uploadRes.Record
		record.UserID = tenant.UserID
		record.APIKeyID = apiKey.ID
		record.TeamID = tenant.TeamID
		record.GroupID = originalGroupID
		record.RoutedGroupID = routedGroupID
		record.SubsiteID = tenant.SubsiteID

		ttl := h.gatewayService.FilesBindingTTL(record.ExpiresAt, spooled.ExpiresAfterSeconds)
		if saveErr := h.gatewayService.SaveOpenAIFileBinding(c.Request.Context(), tenant, record, ttl); saveErr != nil {
			reqLog.Error("openai_files.save_binding_failed",
				zap.Int64("account_id", account.ID),
				zap.String("file_id", record.FileID),
				zap.Error(saveErr),
			)
			// Best-effort orphan cleanup so upstream doesn't retain an untracked file.
			h.gatewayService.BestEffortDeleteUpstreamOpenAIFile(c.Request.Context(), account, record.FileID)
			h.errorResponse(c, http.StatusServiceUnavailable, "server_error", "Failed to persist file metadata; upload cancelled")
			return
		}

		if sessionHash != "" {
			_ = h.gatewayService.BindStickySession(c.Request.Context(), effectiveKey.GroupID, sessionHash, account.ID)
		}
		h.gatewayService.ReportOpenAIAccountScheduleResult(account, "", true, nil)
		h.gatewayService.WriteFilesUpstreamJSON(c, uploadRes.StatusCode, uploadRes.ResponseBody, uploadRes.Headers)
		return
	}
}

// FilesList handles GET /v1/files by returning ONLY the authenticated tenant's
// own tracked files from Redis (NEVER querying upstream GET /v1/files).
func (h *OpenAIGatewayHandler) FilesList(c *gin.Context) {
	streamStarted := false
	defer h.recoverResponsesPanic(c, &streamStarted)

	apiKey, subject, reqLog, ok := h.prepareOpenAIFilesAuth(c, "handler.openai_gateway.files_list")
	if !ok {
		return
	}
	setOpsRequestContext(c, "files", false)
	setOpsEndpointContext(c, "", int16(service.RequestTypeSync))

	var opts service.OpenAIFileListOptions
	opts.Purpose = strings.TrimSpace(c.Query("purpose"))
	if order := strings.ToLower(strings.TrimSpace(c.Query("order"))); order != "" {
		if order != "asc" && order != "desc" {
			h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "order must be \"asc\" or \"desc\"")
			return
		}
		opts.Order = order
	}
	if after := strings.TrimSpace(c.Query("after")); after != "" {
		if !service.ValidateOpenAIFileID(after) {
			h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "invalid after cursor")
			return
		}
		opts.After = after
	}
	if limitStr := strings.TrimSpace(c.Query("limit")); limitStr != "" {
		parsedLimit, err := strconv.Atoi(limitStr)
		if err != nil || parsedLimit <= 0 {
			h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", "limit must be a positive integer")
			return
		}
		opts.Limit = parsedLimit
	}

	tenant := service.ResolveOpenAIFileTenant(apiKey, subject.UserID)
	listResp, err := h.gatewayService.ListOpenAIFilesForKey(c.Request.Context(), apiKey, tenant, opts)
	if err != nil {
		reqLog.Warn("openai_files.list_failed", zap.Error(err))
		h.errorResponse(c, http.StatusServiceUnavailable, "server_error", "File metadata store is temporarily unavailable")
		return
	}

	c.Header("Cache-Control", "private, no-store")
	c.Header("Vary", "Authorization, Cookie")
	c.JSON(http.StatusOK, listResp)
}

// FilesGet handles GET /v1/files/:id with strict ID validation, tenant/group
// ownership verification, and exact bound-account routing.
func (h *OpenAIGatewayHandler) FilesGet(c *gin.Context) {
	streamStarted := false
	defer h.recoverResponsesPanic(c, &streamStarted)

	apiKey, subject, reqLog, ok := h.prepareOpenAIFilesAuth(c, "handler.openai_gateway.files_get")
	if !ok {
		return
	}
	setOpsRequestContext(c, "files", false)
	setOpsEndpointContext(c, "", int16(service.RequestTypeSync))

	fileID := strings.TrimSpace(c.Param("id"))
	if !service.ValidateOpenAIFileID(fileID) {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", service.ErrOpenAIFileInvalidID.Error())
		return
	}

	tenant := service.ResolveOpenAIFileTenant(apiKey, subject.UserID)
	rec, account, authErr := h.gatewayService.AuthorizeOpenAIFileAccess(c.Request.Context(), apiKey, tenant, fileID)
	if authErr != nil {
		h.writeOpenAIFileRoutingError(c, authErr, false)
		return
	}
	if rec.IsGatewayStaged() {
		c.Header("Cache-Control", "private, no-store")
		c.Header("Vary", "Authorization, Cookie")
		c.JSON(http.StatusOK, rec.ToAPIObject())
		return
	}

	setOpsSelectedAccountModel(c, account)
	statusCode, body, headers, err := h.gatewayService.ForwardOpenAIFileMetadata(c.Request.Context(), c, account, http.MethodGet, fileID)
	if err != nil {
		reqLog.Warn("openai_files.get_upstream_failed", zap.Int64("account_id", account.ID), zap.String("file_id", fileID), zap.Error(err))
		h.errorResponse(c, http.StatusBadGateway, "upstream_error", "Failed to retrieve file metadata from upstream")
		return
	}
	if statusCode == http.StatusNotFound {
		_ = h.gatewayService.DeleteOpenAIFileBinding(c.Request.Context(), tenant, fileID)
	}
	h.gatewayService.WriteFilesUpstreamJSON(c, statusCode, body, headers)
}

// FilesDelete handles DELETE /v1/files/:id with strict ownership verification,
// bound-account deletion, and Redis index cleanup.
func (h *OpenAIGatewayHandler) FilesDelete(c *gin.Context) {
	streamStarted := false
	defer h.recoverResponsesPanic(c, &streamStarted)

	apiKey, subject, reqLog, ok := h.prepareOpenAIFilesAuth(c, "handler.openai_gateway.files_delete")
	if !ok {
		return
	}
	setOpsRequestContext(c, "files", false)
	setOpsEndpointContext(c, "", int16(service.RequestTypeSync))

	fileID := strings.TrimSpace(c.Param("id"))
	if !service.ValidateOpenAIFileID(fileID) {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", service.ErrOpenAIFileInvalidID.Error())
		return
	}

	tenant := service.ResolveOpenAIFileTenant(apiKey, subject.UserID)
	rec, account, authErr := h.gatewayService.AuthorizeOpenAIFileAccess(c.Request.Context(), apiKey, tenant, fileID)
	if authErr != nil {
		// If the owner's bound account was deleted from DB, clean up the local
		// Redis binding so the tenant's active-file quota is not permanently stuck.
		if errors.Is(authErr, service.ErrOpenAIFileAccountUnavailable) && rec != nil {
			_ = h.gatewayService.DeleteOpenAIFileBinding(c.Request.Context(), tenant, fileID)
			c.Header("Cache-Control", "private, no-store")
			c.Header("Vary", "Authorization, Cookie")
			c.JSON(http.StatusOK, gin.H{"id": fileID, "object": "file", "deleted": true})
			return
		}
		h.writeOpenAIFileRoutingError(c, authErr, false)
		return
	}
	if rec.IsGatewayStaged() {
		if delErr := h.gatewayService.DeleteOpenAIFileBinding(c.Request.Context(), tenant, fileID); delErr != nil {
			reqLog.Warn("openai_files.delete_staged_binding_failed", zap.String("file_id", fileID), zap.Error(delErr))
			h.errorResponse(c, http.StatusServiceUnavailable, "server_error", "File metadata store is temporarily unavailable")
			return
		}
		if stageDelErr := h.gatewayService.DeleteStagedOpenAIVideo(c.Request.Context(), tenant, fileID, rec.ChunkCount); stageDelErr != nil {
			reqLog.Warn("openai_files.delete_staged_chunks_failed", zap.String("file_id", fileID), zap.Error(stageDelErr))
		}
		c.Header("Cache-Control", "private, no-store")
		c.Header("Vary", "Authorization, Cookie")
		c.JSON(http.StatusOK, gin.H{"id": fileID, "object": "file", "deleted": true})
		return
	}

	setOpsSelectedAccountModel(c, account)
	statusCode, body, headers, err := h.gatewayService.ForwardOpenAIFileMetadata(c.Request.Context(), c, account, http.MethodDelete, fileID)
	if err != nil {
		reqLog.Warn("openai_files.delete_upstream_failed", zap.Int64("account_id", account.ID), zap.String("file_id", fileID), zap.Error(err))
		h.errorResponse(c, http.StatusBadGateway, "upstream_error", "Failed to delete file from upstream")
		return
	}
	if (statusCode >= 200 && statusCode < 300) || statusCode == http.StatusNotFound {
		_ = h.gatewayService.DeleteOpenAIFileBinding(c.Request.Context(), tenant, fileID)
		if statusCode == http.StatusNotFound {
			c.Header("Cache-Control", "private, no-store")
			c.Header("Vary", "Authorization, Cookie")
			c.JSON(http.StatusOK, gin.H{"id": fileID, "object": "file", "deleted": true})
			return
		}
	}
	h.gatewayService.WriteFilesUpstreamJSON(c, statusCode, body, headers)
}

// FilesContent handles GET /v1/files/:id/content with strict ownership check,
// billing eligibility gate, concurrency slot, no-redirect streaming, and
// hardened binary attachment headers.
func (h *OpenAIGatewayHandler) FilesContent(c *gin.Context) {
	streamStarted := false
	defer h.recoverResponsesPanic(c, &streamStarted)

	apiKey, subject, reqLog, ok := h.prepareOpenAIFilesAuth(c, "handler.openai_gateway.files_content")
	if !ok {
		return
	}
	setOpsRequestContext(c, "files", false)
	setOpsEndpointContext(c, "", int16(service.RequestTypeSync))

	fileID := strings.TrimSpace(c.Param("id"))
	if !service.ValidateOpenAIFileID(fileID) {
		h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", service.ErrOpenAIFileInvalidID.Error())
		return
	}

	tenant := service.ResolveOpenAIFileTenant(apiKey, subject.UserID)
	rec, account, authErr := h.gatewayService.AuthorizeOpenAIFileAccess(c.Request.Context(), apiKey, tenant, fileID)
	if authErr != nil {
		h.writeOpenAIFileRoutingError(c, authErr, false)
		return
	}
	if rec.IsGatewayStaged() {
		h.handleStreamingAwareErrorWithCode(
			c,
			http.StatusBadRequest,
			"invalid_request_error",
			"staged_file_content_unsupported",
			"Downloading content for gateway-staged video files is not supported",
			false,
			false,
		)
		return
	}

	// Block 0-balance / quota-exhausted bandwidth abuse on binary content downloads.
	subscription, _ := middleware2.GetSubscriptionFromContext(c)
	if err := h.billingCacheService.CheckBillingEligibility(c.Request.Context(), apiKey.User, apiKey, apiKey.Group, subscription, service.PlatformOpenAI); err != nil {
		reqLog.Info("openai_files.content_billing_eligibility_failed", zap.Error(err))
		writeBillingErrorResponse(c, err, h.errorResponse)
		return
	}

	userReleaseFunc, acquired := h.acquireResponsesUserSlot(c, subject.UserID, subject.Concurrency, false, &streamStarted, reqLog)
	if !acquired {
		return
	}
	if userReleaseFunc != nil {
		defer userReleaseFunc()
	}

	setOpsSelectedAccountModel(c, account)
	if err := h.gatewayService.ForwardOpenAIFileContent(c.Request.Context(), c, account, fileID, rec.Filename); err != nil {
		reqLog.Warn("openai_files.content_upstream_failed", zap.Int64("account_id", account.ID), zap.String("file_id", fileID), zap.Error(err))
		if !c.Writer.Written() {
			h.errorResponse(c, http.StatusBadGateway, "upstream_error", "Failed to download file content from upstream")
		}
	}
}

func (h *OpenAIGatewayHandler) stageOpenAIVideoUploadResponse(
	c *gin.Context,
	apiKey *service.APIKey,
	tenant service.OpenAIFileTenant,
	originalGroupID int64,
	spooled *service.SpooledOpenAIFileUpload,
	reqLog *zap.Logger,
) {
	record, err := h.gatewayService.StageOpenAIVideoUpload(c.Request.Context(), apiKey, tenant, originalGroupID, spooled)
	if err != nil {
		var maxBytesErr *http.MaxBytesError
		var valErr *service.OpenAIFileValidationError
		switch {
		case errors.As(err, &maxBytesErr):
			h.errorResponse(c, http.StatusRequestEntityTooLarge, "invalid_request_error", fmt.Sprintf("Staged video upload exceeds maximum allowed size of %d bytes", maxBytesErr.Limit))
		case errors.Is(err, openaivideo.ErrInvalidMP4):
			h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", err.Error())
		case errors.As(err, &valErr):
			h.errorResponse(c, http.StatusBadRequest, "invalid_request_error", valErr.Message)
		case errors.Is(err, service.ErrOpenAIVideoStorageQuotaExceeded):
			h.handleStreamingAwareErrorWithCode(c, http.StatusTooManyRequests, "rate_limit_error", "video_storage_quota_exceeded", err.Error(), false, false)
		case errors.Is(err, service.ErrOpenAIVideoStageRateLimited):
			h.handleStreamingAwareErrorWithCode(c, http.StatusTooManyRequests, "rate_limit_error", "video_upload_rate_limit_exceeded", err.Error(), false, false)
		case errors.Is(err, service.ErrOpenAIVideoStorageFull):
			c.Header("Retry-After", "5")
			h.handleStreamingAwareErrorWithCode(c, http.StatusServiceUnavailable, "service_unavailable", "video_storage_full", err.Error(), false, false)
		default:
			reqLog.Warn("openai_files.video_stage_failed", zap.Error(err))
			h.handleStreamingAwareErrorWithCode(c, http.StatusServiceUnavailable, "service_unavailable", "video_storage_unavailable", "Video staging storage is temporarily unavailable", false, false)
		}
		return
	}
	c.Header("Cache-Control", "private, no-store")
	c.Header("Vary", "Authorization, Cookie")
	c.JSON(http.StatusOK, record.ToAPIObject())
}
