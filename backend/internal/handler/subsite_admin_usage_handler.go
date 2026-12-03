package handler

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ip"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	"github.com/Wei-Shaw/sub2api/internal/pkg/usagestats"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

const (
	subsiteMaxUsageExportDays     = 90 * 24 * time.Hour
	subsiteMaxUsageExportRows     = 50000
	subsiteUsageExportPageSize    = 500
	subsiteUsageDefaultExportDays = 7
)

// SubsiteUsageLogDTO is the subsite-scoped usage log response.
// Distributed (main-site) rows redact upstream/account/channel/cost internals;
// self-operated rows expose the subsite's own account, upstream diagnostics,
// and verified owned channel_id while never returning account_stats_cost.
type SubsiteUsageLogDTO struct {
	*dto.UsageLog
	IsSelfOperated          bool                `json:"is_self_operated"`
	AccountID               *int64              `json:"account_id,omitempty"`
	Account                 *dto.AccountSummary `json:"account,omitempty"`
	AccountRateMultiplier   *float64            `json:"account_rate_multiplier,omitempty"`
	ChannelID               *int64              `json:"channel_id,omitempty"`
	UpstreamModel           *string             `json:"upstream_model,omitempty"`
	UpstreamResponseModel   *string             `json:"upstream_response_model,omitempty"`
	UpstreamModelMismatch   *bool               `json:"upstream_model_mismatch,omitempty"`
	UpstreamRequestID       *string             `json:"upstream_request_id,omitempty"`
	UpstreamReasoningEffort *string             `json:"upstream_reasoning_effort,omitempty"`
	ModelMappingChain       *string             `json:"model_mapping_chain,omitempty"`
	BillingTier             *string             `json:"billing_tier,omitempty"`
}

// SubsiteUsageStatsDTO omits main-site account cost and upstream endpoint breakdowns.
type SubsiteUsageStatsDTO struct {
	TotalRequests            int64                     `json:"total_requests"`
	TotalInputTokens         int64                     `json:"total_input_tokens"`
	TotalOutputTokens        int64                     `json:"total_output_tokens"`
	TotalCacheTokens         int64                     `json:"total_cache_tokens"`
	TotalCacheCreationTokens int64                     `json:"total_cache_creation_tokens"`
	TotalCacheReadTokens     int64                     `json:"total_cache_read_tokens"`
	TotalTokens              int64                     `json:"total_tokens"`
	TotalCost                float64                   `json:"total_cost"`
	TotalActualCost          float64                   `json:"total_actual_cost"`
	AverageDurationMs        float64                   `json:"average_duration_ms"`
	Endpoints                []usagestats.EndpointStat `json:"endpoints,omitempty"`
}

func subsiteUpstreamReasoningEffort(l *service.UsageLog) *string {
	if l == nil || l.ReasoningEffort == nil {
		return nil
	}
	forwarded := strings.TrimSpace(*l.ReasoningEffort)
	if forwarded == "" {
		return nil
	}
	if l.RequestedReasoningEffort != nil {
		req := strings.TrimSpace(*l.RequestedReasoningEffort)
		if req != "" && service.NormalizeMaxReasoningEffort(req) == service.NormalizeMaxReasoningEffort(forwarded) {
			return nil
		}
	}
	return &forwarded
}

func toSubsiteUsageLogDTO(l *service.UsageLog, subsiteID int64, groupNameMap map[int64]string, ownedChannelIDs map[int64]struct{}) SubsiteUsageLogDTO {
	base := dto.UsageLogFromService(l)
	if base != nil && len(groupNameMap) > 0 {
		if base.GroupSummary != nil && base.GroupSummary.ID > 0 {
			if name, ok := groupNameMap[base.GroupSummary.ID]; ok && name != "" {
				base.GroupSummary.Name = name
			}
		}
		if base.Group != nil && base.Group.ID > 0 {
			if name, ok := groupNameMap[base.Group.ID]; ok && name != "" {
				base.Group.Name = name
			}
		}
	}

	isSelfOperated := l != nil && l.SubsiteID != nil && *l.SubsiteID == subsiteID
	out := SubsiteUsageLogDTO{
		UsageLog:       base,
		IsSelfOperated: isSelfOperated,
	}
	if !isSelfOperated {
		if base != nil {
			base.AccountSummary = nil
			base.UpstreamEndpoint = nil
		}
		return out
	}

	if base != nil {
		base.UpstreamEndpoint = l.UpstreamEndpoint
	}
	if l.AccountID > 0 {
		aid := l.AccountID
		out.AccountID = &aid
	}
	out.Account = dto.AccountSummaryFromService(l.Account)
	out.AccountRateMultiplier = l.AccountRateMultiplier
	if l.ChannelID != nil && *l.ChannelID > 0 && ownedChannelIDs != nil {
		if _, owned := ownedChannelIDs[*l.ChannelID]; owned {
			cid := *l.ChannelID
			out.ChannelID = &cid
		}
	}
	out.UpstreamModel = l.UpstreamModel
	out.UpstreamResponseModel = l.UpstreamResponseModel
	if l.UpstreamModelMismatch != nil {
		mismatch := *l.UpstreamModelMismatch
		out.UpstreamModelMismatch = &mismatch
	}
	out.UpstreamRequestID = l.UpstreamRequestID
	out.UpstreamReasoningEffort = subsiteUpstreamReasoningEffort(l)
	out.ModelMappingChain = l.ModelMappingChain
	out.BillingTier = l.BillingTier
	return out
}

func (h *SubsiteAdminHandler) resolveOwnedUsageChannelIDs(ctx context.Context, subsiteID int64, records []service.UsageLog) map[int64]struct{} {
	if h == nil || h.channelSvc == nil || subsiteID <= 0 || len(records) == 0 {
		return nil
	}
	checked := make(map[int64]bool)
	var owned map[int64]struct{}
	for i := range records {
		r := &records[i]
		if r.SubsiteID == nil || *r.SubsiteID != subsiteID || r.ChannelID == nil || *r.ChannelID <= 0 {
			continue
		}
		cid := *r.ChannelID
		if _, seen := checked[cid]; seen {
			continue
		}
		ch, err := h.channelSvc.GetByIDForSubsite(ctx, subsiteID, cid)
		isOwned := err == nil && ch != nil && ch.SubsiteID != nil && *ch.SubsiteID == subsiteID
		checked[cid] = isOwned
		if isOwned {
			if owned == nil {
				owned = make(map[int64]struct{})
			}
			owned[cid] = struct{}{}
		}
	}
	return owned
}

func parseSubsiteUsageDateBoundary(value, userTZ string, end bool) (time.Time, error) {
	value = strings.TrimSpace(value)
	if len(value) == len("2006-01-02") {
		t, err := timezone.ParseInUserLocation("2006-01-02", value, userTZ)
		if err == nil && end {
			t = t.AddDate(0, 0, 1)
		}
		return t, err
	}
	var parsed time.Time
	var err error
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02T15:04"} {
		parsed, err = timezone.ParseInUserLocation(layout, value, userTZ)
		if err == nil {
			if parsed.Nanosecond() != 0 {
				return time.Time{}, fmt.Errorf("time precision must not exceed seconds")
			}
			if end {
				parsed = parsed.Add(time.Second)
			}
			return parsed, nil
		}
	}
	return time.Time{}, fmt.Errorf("invalid date/time, use YYYY-MM-DD or YYYY-MM-DDTHH:mm:ss: %w", err)
}

func validateSubsiteUsageRequestIDSearch(input string, start, end *time.Time) error {
	if input == "" {
		return nil
	}
	exact := strings.HasPrefix(input, "=")
	if exact || strings.HasPrefix(input, "^") {
		input = strings.TrimSpace(input[1:])
	}
	if service.NormalizeUsageRequestIDKey(input) == "" {
		return fmt.Errorf("request_id must not be empty")
	}
	if exact {
		return nil
	}
	run := 0
	for _, r := range service.NormalizeUsageRequestIDKey(input) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			run++
		} else {
			run = 0
		}
		if run >= 3 {
			return nil
		}
	}
	if start == nil || end == nil || end.Sub(*start) > 24*time.Hour+time.Second {
		return fmt.Errorf("short request_id searches require a date range within 24 hours or exact =id")
	}
	return nil
}

func (h *SubsiteAdminHandler) parseSubsiteUsageFilters(c *gin.Context, subsite *service.Subsite, statsMode, exportMode bool) (usagestats.UsageLogFilters, bool) {
	var userID, apiKeyID, groupID int64
	if raw := strings.TrimSpace(c.Query("user_id")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid user_id", "INVALID_REQUEST", nil)
			return usagestats.UsageLogFilters{}, false
		}
		userID = id
	}
	if raw := strings.TrimSpace(c.Query("api_key_id")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid api_key_id", "INVALID_REQUEST", nil)
			return usagestats.UsageLogFilters{}, false
		}
		apiKeyID = id
	}
	if raw := strings.TrimSpace(c.Query("group_id")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid group_id", "INVALID_REQUEST", nil)
			return usagestats.UsageLogFilters{}, false
		}
		groupID = id
	}

	if err := h.consoleSvc.ValidateOwnerUsageScopeFilters(c.Request.Context(), subsite, userID, apiKeyID, groupID); err != nil {
		response.ErrorFrom(c, err)
		return usagestats.UsageLogFilters{}, false
	}

	var requestType *int16
	var stream *bool
	if rtStr := strings.TrimSpace(c.Query("request_type")); rtStr != "" {
		parsed, err := service.ParseUsageRequestType(rtStr)
		if err != nil {
			response.ErrorWithDetails(c, http.StatusBadRequest, err.Error(), "INVALID_REQUEST", nil)
			return usagestats.UsageLogFilters{}, false
		}
		v := int16(parsed)
		requestType = &v
	} else if streamStr := strings.TrimSpace(c.Query("stream")); streamStr != "" {
		val, err := strconv.ParseBool(streamStr)
		if err != nil {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid stream value, use true or false", "INVALID_REQUEST", nil)
			return usagestats.UsageLogFilters{}, false
		}
		stream = &val
	}

	var billingType *int8
	if btStr := strings.TrimSpace(c.Query("billing_type")); btStr != "" {
		val, err := strconv.ParseInt(btStr, 10, 8)
		if err != nil {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid billing_type", "INVALID_REQUEST", nil)
			return usagestats.UsageLogFilters{}, false
		}
		bt := int8(val)
		billingType = &bt
	}

	var nativeCompactionV2 *bool
	if raw := strings.TrimSpace(c.Query("native_compaction_v2")); raw != "" {
		val, err := strconv.ParseBool(raw)
		if err != nil {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid native_compaction_v2 value, use true or false", "INVALID_REQUEST", nil)
			return usagestats.UsageLogFilters{}, false
		}
		nativeCompactionV2 = &val
	}

	// Subsite queries must never trigger unbounded exact COUNT(*) scans over usage_logs.
	exactTotal := false

	userTZ := strings.TrimSpace(c.Query("timezone"))
	startStr := strings.TrimSpace(c.Query("start_date"))
	if startStr == "" {
		startStr = strings.TrimSpace(c.Query("start_time"))
	}
	endStr := strings.TrimSpace(c.Query("end_date"))
	if endStr == "" {
		endStr = strings.TrimSpace(c.Query("end_time"))
	}

	var startTime, endTime *time.Time
	if startStr != "" {
		t, err := parseSubsiteUsageDateBoundary(startStr, userTZ, false)
		if err != nil {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid start_date format", "INVALID_DATE_RANGE", nil)
			return usagestats.UsageLogFilters{}, false
		}
		startTime = &t
	}
	if endStr != "" {
		t, err := parseSubsiteUsageDateBoundary(endStr, userTZ, true)
		if err != nil {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid end_date format", "INVALID_DATE_RANGE", nil)
			return usagestats.UsageLogFilters{}, false
		}
		endTime = &t
	}
	if statsMode && startTime == nil && endTime == nil {
		now := timezone.NowInUserLocation(userTZ)
		var st time.Time
		switch strings.TrimSpace(c.DefaultQuery("period", "today")) {
		case "week", "7d":
			st = now.AddDate(0, 0, -7)
		case "month", "30d":
			st = now.AddDate(0, -1, 0)
		default:
			st = timezone.StartOfDayInUserLocation(now, userTZ)
		}
		et := now
		startTime = &st
		endTime = &et
	}
	if exportMode {
		if startTime == nil && endTime == nil {
			now := timezone.NowInUserLocation(userTZ)
			st := now.AddDate(0, 0, -subsiteUsageDefaultExportDays)
			startTime = &st
			endTime = &now
		} else if startTime == nil || endTime == nil {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Both start_date and end_date are required for export", "INVALID_DATE_RANGE", nil)
			return usagestats.UsageLogFilters{}, false
		}
		if !startTime.Before(*endTime) {
			response.ErrorWithDetails(c, http.StatusBadRequest, "start_date must be before end_date", "INVALID_DATE_RANGE", nil)
			return usagestats.UsageLogFilters{}, false
		}
		if endTime.Sub(*startTime) > subsiteMaxUsageExportDays+time.Second {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Export date range cannot exceed 90 days", "INVALID_DATE_RANGE", nil)
			return usagestats.UsageLogFilters{}, false
		}
	} else if startTime != nil && endTime != nil && !startTime.Before(*endTime) {
		response.ErrorWithDetails(c, http.StatusBadRequest, "start_date must be before end_date", "INVALID_DATE_RANGE", nil)
		return usagestats.UsageLogFilters{}, false
	}

	requestID := strings.TrimSpace(c.Query("request_id"))
	if err := validateSubsiteUsageRequestIDSearch(requestID, startTime, endTime); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, err.Error(), "INVALID_REQUEST", nil)
		return usagestats.UsageLogFilters{}, false
	}

	statsScope := ""
	if statsMode {
		statsScope = usagestats.StatsScopeSummary
	}

	return usagestats.UsageLogFilters{
		UserID:                         userID,
		UserSubsiteID:                  subsite.ID,
		APIKeyID:                       apiKeyID,
		GroupID:                        groupID,
		RequestID:                      requestID,
		ExcludeUpstreamRequestIDSearch: true,
		Model:                          strings.TrimSpace(c.Query("model")),
		ModelFilterSource:              usagestats.ModelSourceRequested,
		RequestType:                    requestType,
		Stream:                         stream,
		NativeCompactionV2:             nativeCompactionV2,
		BillingType:                    billingType,
		BillingMode:                    strings.TrimSpace(c.Query("billing_mode")),
		StartTime:                      startTime,
		EndTime:                        endTime,
		ExactTotal:                     exactTotal,
		StatsScope:                     statsScope,
		OmitAccountCost:                true,
		CompactAssociations:            true,
		AccountNameOnly:                true,
	}, true
}

// subsiteCSVSafe neutralizes spreadsheet formula injection on all CSV string cells.
func subsiteCSVSafe(value string) string {
	if value == "" {
		return ""
	}
	switch value[0] {
	case '\t', '\r', '\n', '=', '+', '-', '@':
		return "'" + value
	}
	trimmed := strings.TrimLeft(value, " \t\r\n")
	if trimmed != "" {
		switch trimmed[0] {
		case '=', '+', '-', '@':
			return "'" + value
		}
	}
	return value
}

// ListUsage GET /api/v1/subsite-admin/usage
func (h *SubsiteAdminHandler) ListUsage(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	if h.usageSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	filters, valid := h.parseSubsiteUsageFilters(c, subsite, false, false)
	if !valid {
		return
	}
	page, pageSize := response.ParsePagination(c)
	params := pagination.PaginationParams{
		Page:      page,
		PageSize:  pageSize,
		SortBy:    c.DefaultQuery("sort_by", "created_at"),
		SortOrder: c.DefaultQuery("sort_order", "desc"),
	}
	records, pageRes, err := h.usageSvc.ListWithFilters(c.Request.Context(), params, filters)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	groupNameMap := h.consoleSvc.OwnerUsageGroupNameMap(c.Request.Context(), subsite)
	ownedChannelIDs := h.resolveOwnedUsageChannelIDs(c.Request.Context(), subsite.ID, records)
	out := make([]SubsiteUsageLogDTO, 0, len(records))
	for i := range records {
		out = append(out, toSubsiteUsageLogDTO(&records[i], subsite.ID, groupNameMap, ownedChannelIDs))
	}
	var total int64
	if pageRes != nil {
		total = pageRes.Total
	}
	response.Paginated(c, out, total, page, pageSize)
}

// GetUsageStats GET /api/v1/subsite-admin/usage/stats
func (h *SubsiteAdminHandler) GetUsageStats(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	if h.usageSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	filters, valid := h.parseSubsiteUsageFilters(c, subsite, true, false)
	if !valid {
		return
	}
	stats, err := h.usageSvc.GetStatsWithFilters(c.Request.Context(), filters)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if stats == nil {
		stats = &usagestats.UsageStats{}
	}
	response.Success(c, SubsiteUsageStatsDTO{
		TotalRequests:            stats.TotalRequests,
		TotalInputTokens:         stats.TotalInputTokens,
		TotalOutputTokens:        stats.TotalOutputTokens,
		TotalCacheTokens:         stats.TotalCacheTokens,
		TotalCacheCreationTokens: stats.TotalCacheCreationTokens,
		TotalCacheReadTokens:     stats.TotalCacheReadTokens,
		TotalTokens:              stats.TotalTokens,
		TotalCost:                stats.TotalCost,
		TotalActualCost:          stats.TotalActualCost,
		AverageDurationMs:        stats.AverageDurationMs,
		Endpoints:                stats.Endpoints,
	})
}

// ExportUsage GET /api/v1/subsite-admin/usage/export
func (h *SubsiteAdminHandler) ExportUsage(c *gin.Context) {
	subsite, actorID, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	if h.usageSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	filters, valid := h.parseSubsiteUsageFilters(c, subsite, false, true)
	if !valid {
		return
	}
	filters.CursorMode = true

	groupNameMap := h.consoleSvc.OwnerUsageGroupNameMap(c.Request.Context(), subsite)

	var buf bytes.Buffer
	// Write UTF-8 BOM so Excel/WPS opens multi-byte text cleanly without mojibake.
	_, _ = buf.Write([]byte{0xEF, 0xBB, 0xBF})
	w := csv.NewWriter(&buf)
	if err := w.Write([]string{
		"id", "created_at", "user_id", "user_email", "api_key_id", "api_key_name",
		"group_id", "group_name", "traffic_source", "account_name", "model",
		"request_type", "stream", "billing_type", "input_tokens", "output_tokens",
		"cache_creation_tokens", "cache_read_tokens", "total_cost", "actual_cost",
		"rate_multiplier", "duration_ms", "first_token_ms", "request_id",
	}); err != nil {
		response.ErrorFrom(c, err)
		return
	}

	rowsWritten := 0
	truncated := false
	var cursor *usagestats.UsageLogCursor
	for {
		if err := c.Request.Context().Err(); err != nil {
			response.ErrorFrom(c, err)
			return
		}
		filters.Cursor = cursor
		records, pageRes, err := h.usageSvc.ListWithFilters(c.Request.Context(), pagination.PaginationParams{
			Page:      1,
			PageSize:  subsiteUsageExportPageSize,
			SortBy:    "created_at",
			SortOrder: "desc",
		}, filters)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}

		for i := range records {
			if rowsWritten >= subsiteMaxUsageExportRows {
				truncated = true
				break
			}
			rowDTO := toSubsiteUsageLogDTO(&records[i], subsite.ID, groupNameMap, nil)
			var userEmail, apiKeyName, groupIDStr, groupName, accountName string
			if rowDTO.UserSummary != nil {
				userEmail = rowDTO.UserSummary.Email
			} else if rowDTO.User != nil {
				userEmail = rowDTO.User.Email
			}
			if rowDTO.APIKeySummary != nil {
				apiKeyName = rowDTO.APIKeySummary.Name
			} else if rowDTO.APIKey != nil {
				apiKeyName = rowDTO.APIKey.Name
			}
			if rowDTO.GroupID != nil && *rowDTO.GroupID > 0 {
				groupIDStr = strconv.FormatInt(*rowDTO.GroupID, 10)
			}
			if rowDTO.GroupSummary != nil {
				groupName = rowDTO.GroupSummary.Name
			} else if rowDTO.Group != nil {
				groupName = rowDTO.Group.Name
			}
			trafficSource := "distributed"
			if rowDTO.IsSelfOperated {
				trafficSource = "self_operated"
				if rowDTO.Account != nil {
					accountName = rowDTO.Account.Name
				} else if rowDTO.AccountSummary != nil {
					accountName = rowDTO.AccountSummary.Name
				}
			}
			var durationMs, firstTokenMs string
			if rowDTO.DurationMs != nil {
				durationMs = strconv.Itoa(*rowDTO.DurationMs)
			}
			if rowDTO.FirstTokenMs != nil {
				firstTokenMs = strconv.Itoa(*rowDTO.FirstTokenMs)
			}
			if err := w.Write([]string{
				strconv.FormatInt(rowDTO.ID, 10),
				subsiteCSVSafe(rowDTO.CreatedAt.UTC().Format(time.RFC3339)),
				strconv.FormatInt(rowDTO.UserID, 10),
				subsiteCSVSafe(userEmail),
				strconv.FormatInt(rowDTO.APIKeyID, 10),
				subsiteCSVSafe(apiKeyName),
				groupIDStr,
				subsiteCSVSafe(groupName),
				subsiteCSVSafe(trafficSource),
				subsiteCSVSafe(accountName),
				subsiteCSVSafe(rowDTO.Model),
				subsiteCSVSafe(rowDTO.RequestType),
				strconv.FormatBool(rowDTO.Stream),
				strconv.Itoa(int(rowDTO.BillingType)),
				strconv.Itoa(rowDTO.InputTokens),
				strconv.Itoa(rowDTO.OutputTokens),
				strconv.Itoa(rowDTO.CacheCreationTokens),
				strconv.Itoa(rowDTO.CacheReadTokens),
				strconv.FormatFloat(rowDTO.TotalCost, 'f', 6, 64),
				strconv.FormatFloat(rowDTO.ActualCost, 'f', 6, 64),
				strconv.FormatFloat(rowDTO.RateMultiplier, 'f', 6, 64),
				durationMs,
				firstTokenMs,
				subsiteCSVSafe(rowDTO.RequestID),
			}); err != nil {
				response.ErrorFrom(c, err)
				return
			}
			rowsWritten++
		}
		if truncated {
			break
		}
		if pageRes == nil || !pageRes.HasMore || strings.TrimSpace(pageRes.NextCursor) == "" || len(records) == 0 {
			break
		}
		if rowsWritten >= subsiteMaxUsageExportRows {
			truncated = true
			break
		}
		nextCursor, err := usagestats.ParseUsageLogCursor(pageRes.NextCursor, "created_at", "desc")
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		cursor = nextCursor
	}
	w.Flush()
	if err := w.Error(); err != nil {
		response.ErrorFrom(c, err)
		return
	}

	filename := fmt.Sprintf("subsite-usage-%s.csv", time.Now().UTC().Format("20060102-150405"))
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, filename))
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	if truncated {
		c.Header("X-Export-Truncated", "true")
	}
	h.consoleSvc.RecordAuditLog(c.Request.Context(), subsite.ID, actorID, "subsite.usage.export", "usage", "csv", map[string]any{
		"rows":      rowsWritten,
		"truncated": truncated,
	}, ip.GetClientIP(c))
	c.Data(http.StatusOK, "text/csv; charset=utf-8", buf.Bytes())
}

// SearchUsageUsers GET /api/v1/subsite-admin/usage/users
func (h *SubsiteAdminHandler) SearchUsageUsers(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	limit := 30
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 && parsed <= 30 {
			limit = parsed
		}
	}
	kw := strings.TrimSpace(c.Query("q"))
	if kw == "" {
		kw = strings.TrimSpace(c.Query("search"))
	}
	items, err := h.consoleSvc.SearchOwnerUsageUsers(c.Request.Context(), subsite, kw, limit)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, items)
}

// SearchUsageAPIKeys GET /api/v1/subsite-admin/usage/api-keys
func (h *SubsiteAdminHandler) SearchUsageAPIKeys(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	var userID, apiKeyID int64
	if raw := strings.TrimSpace(c.Query("user_id")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid user_id", "INVALID_REQUEST", nil)
			return
		}
		userID = id
	}
	if raw := strings.TrimSpace(c.Query("api_key_id")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid api_key_id", "INVALID_REQUEST", nil)
			return
		}
		apiKeyID = id
	}
	limit := 30
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 && parsed <= 30 {
			limit = parsed
		}
	}
	kw := strings.TrimSpace(c.Query("q"))
	if kw == "" {
		kw = strings.TrimSpace(c.Query("search"))
	}
	items, err := h.consoleSvc.SearchOwnerUsageAPIKeys(c.Request.Context(), subsite, userID, apiKeyID, kw, limit)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, items)
}

// ListUsageGroups GET /api/v1/subsite-admin/usage/groups
func (h *SubsiteAdminHandler) ListUsageGroups(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	items, err := h.consoleSvc.ListOwnerUsageGroups(c.Request.Context(), subsite)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, items)
}
