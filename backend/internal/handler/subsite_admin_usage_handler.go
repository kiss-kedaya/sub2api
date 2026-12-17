package handler

import (
	"bytes"
	"context"
	"encoding/csv"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler/admin"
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
	// OwnerCost is what the subsite owner pays for this row: its own upstream account cost for
	// self-operated rows, or the wholesale amount charged for distributed rows. It never exposes
	// the platform's internal upstream cost of distributed rows. Omitted when the wholesale amount
	// of a distributed row could not be loaded (never guessed).
	OwnerCost *float64 `json:"owner_cost,omitempty"`
	// UserNote is the subsite owner's private note for the row's user, when the user belongs
	// to this subsite. Empty when no note exists.
	UserNote string `json:"user_note"`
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
	TotalOwnerCost           *float64                  `json:"total_owner_cost,omitempty"`
	AverageDurationMs        float64                   `json:"average_duration_ms"`
	Endpoints                []usagestats.EndpointStat `json:"endpoints,omitempty"`
}

// SubsiteUsageTrendPointDTO is the tenant-scoped trend point returned to subsite owners.
// Account-level wholesale costs and upstream/account identifiers are strictly omitted.
type SubsiteUsageTrendPointDTO struct {
	Date                string  `json:"date"`
	Requests            int64   `json:"requests"`
	InputTokens         int64   `json:"input_tokens"`
	OutputTokens        int64   `json:"output_tokens"`
	CacheCreationTokens int64   `json:"cache_creation_tokens"`
	CacheReadTokens     int64   `json:"cache_read_tokens"`
	TotalTokens         int64   `json:"total_tokens"`
	Cost                float64 `json:"cost"`
	ActualCost          float64 `json:"actual_cost"`
}

// SubsiteUsageModelStatDTO is the tenant-scoped requested-model breakdown returned to
// subsite owners. AccountStatsCost / AccountCost and upstream mapping fields are omitted.
type SubsiteUsageModelStatDTO struct {
	Model               string  `json:"model"`
	Requests            int64   `json:"requests"`
	InputTokens         int64   `json:"input_tokens"`
	OutputTokens        int64   `json:"output_tokens"`
	CacheCreationTokens int64   `json:"cache_creation_tokens"`
	CacheReadTokens     int64   `json:"cache_read_tokens"`
	TotalTokens         int64   `json:"total_tokens"`
	Cost                float64 `json:"cost"`
	ActualCost          float64 `json:"actual_cost"`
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

func toSubsiteUsageLogDTO(
	l *service.UsageLog,
	subsiteID int64,
	groupNameMap map[int64]string,
	ownedChannelIDs map[int64]struct{},
	platformCosts map[string]float64,
	bonusBalances map[int64]float64,
) SubsiteUsageLogDTO {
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
	// Populate current remaining balance on UserSummary only when the user is verified
	// to belong to this subsite (defense-in-depth tenant isolation).
	if base != nil && base.UserSummary != nil && l != nil && l.User != nil && l.User.SubsiteID != nil && *l.User.SubsiteID == subsiteID {
		bal := l.User.Balance
		base.UserSummary.Balance = &bal
		if bonusBalances != nil {
			if bonus, ok := bonusBalances[l.User.ID]; ok && bonus > 0 {
				b := bonus
				base.UserSummary.BonusBalance = &b
			}
		}
	}

	isSelfOperated := l != nil && l.SubsiteID != nil && *l.SubsiteID == subsiteID
	out := SubsiteUsageLogDTO{
		UsageLog:       base,
		IsSelfOperated: isSelfOperated,
	}
	if l != nil {
		if isSelfOperated {
			cost := service.SubsiteOwnerUsageCost(l, subsiteID, nil)
			out.OwnerCost = &cost
		} else if platformCosts != nil {
			// A nil map means the ledger lookup failed: leave the cost unset instead of
			// falling back to actual_cost, which would overstate the owner's cost.
			var ledgerCost *float64
			if v, ok := platformCosts[l.RequestID]; ok {
				ledgerCost = &v
			}
			cost := service.SubsiteOwnerUsageCost(l, subsiteID, ledgerCost)
			out.OwnerCost = &cost
		}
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
	// Defense-in-depth: never expose an account that does not belong to this subsite
	// (including accounts reclaimed/moved back to main site with SubsiteID == nil).
	accountOwnedBySubsite := l.Account == nil || (l.Account.SubsiteID != nil && *l.Account.SubsiteID == subsiteID)
	if accountOwnedBySubsite {
		if l.AccountID > 0 {
			aid := l.AccountID
			out.AccountID = &aid
		}
		out.Account = dto.AccountSummaryFromService(l.Account)
	}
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

// loadSubsiteUsagePlatformCosts returns the ledger wholesale costs for the distributed rows of
// records, or nil when they cannot be loaded (distributed owner costs are then left unset).
func (h *SubsiteAdminHandler) loadSubsiteUsagePlatformCosts(ctx context.Context, subsiteID int64, records []service.UsageLog) map[string]float64 {
	if h == nil || h.usageSvc == nil {
		return nil
	}
	costs, err := h.usageSvc.SubsiteUsagePlatformCosts(ctx, subsiteID, records)
	if err != nil {
		slog.Warn("subsite_usage_owner_cost_unavailable", "subsite_id", subsiteID, "error", err)
		return nil
	}
	return costs
}

func formatSubsiteOwnerCostCSV(cost *float64) string {
	if cost == nil {
		return ""
	}
	return strconv.FormatFloat(*cost, 'f', 8, 64)
}

func (h *SubsiteAdminHandler) resolveOwnedUsageChannelIDs(ctx context.Context, subsiteID int64, records []service.UsageLog) map[int64]struct{} {
	if h == nil || h.channelSvc == nil || subsiteID <= 0 || len(records) == 0 {
		return nil
	}
	needed := make(map[int64]struct{})
	for i := range records {
		r := &records[i]
		if r.SubsiteID == nil || *r.SubsiteID != subsiteID || r.ChannelID == nil || *r.ChannelID <= 0 {
			continue
		}
		needed[*r.ChannelID] = struct{}{}
	}
	if len(needed) == 0 {
		return nil
	}

	var owned map[int64]struct{}
	// Load all channels owned by this subsite in one query instead of N+1 GetByIDForSubsite calls.
	const subsiteChannelBatchLimit = 500
	channels, pageRes, err := h.channelSvc.ListForSubsite(ctx, subsiteID, pagination.PaginationParams{
		Page:     1,
		PageSize: subsiteChannelBatchLimit,
	}, "", "")
	if err == nil {
		for i := range channels {
			ch := &channels[i]
			if ch.SubsiteID == nil || *ch.SubsiteID != subsiteID {
				continue
			}
			if _, want := needed[ch.ID]; want {
				if owned == nil {
					owned = make(map[int64]struct{}, len(needed))
				}
				owned[ch.ID] = struct{}{}
			}
		}
		// If the single batch returned all channels of this subsite (99.9% of subsites), we are done.
		if pageRes == nil || pageRes.Total <= int64(len(channels)) {
			return owned
		}
	}

	// Fallback for either ListForSubsite error or >500 owned channels: verify remaining candidate IDs.
	for cid := range needed {
		if owned != nil {
			if _, already := owned[cid]; already {
				continue
			}
		}
		ch, getErr := h.channelSvc.GetByIDForSubsite(ctx, subsiteID, cid)
		if getErr == nil && ch != nil && ch.SubsiteID != nil && *ch.SubsiteID == subsiteID {
			if owned == nil {
				owned = make(map[int64]struct{})
			}
			owned[cid] = struct{}{}
		}
	}
	return owned
}

func parseSubsiteUsageDateBoundary(value, userTZ string, end bool) (time.Time, error) {
	return admin.ParseUsageDateBoundary(value, userTZ, end)
}

func validateSubsiteUsageRequestIDSearch(input string, start, end *time.Time) error {
	return admin.ValidateUsageRequestIDSearch(input, start, end)
}

func (h *SubsiteAdminHandler) parseSubsiteUsageFilters(c *gin.Context, subsite *service.Subsite, statsMode, exportMode bool) (usagestats.UsageLogFilters, bool) {
	var userID, apiKeyID, groupID, accountID int64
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
	if raw := strings.TrimSpace(c.Query("account_id")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid account_id", "INVALID_REQUEST", nil)
			return usagestats.UsageLogFilters{}, false
		}
		accountID = id
	}

	if err := h.consoleSvc.ValidateOwnerUsageScopeFilters(c.Request.Context(), subsite, userID, apiKeyID, groupID); err != nil {
		response.ErrorFrom(c, err)
		return usagestats.UsageLogFilters{}, false
	}
	// Fail-closed anti-enumeration check: any account_id not owned by this subsite
	// (including non-existent, main-site, or other-subsite accounts) uniformly returns 404.
	if accountID > 0 {
		if err := h.consoleSvc.ValidateOwnerUsageAccountFilter(c.Request.Context(), subsite, accountID); err != nil {
			response.ErrorWithDetails(c, http.StatusNotFound, "Account not found", "ACCOUNT_NOT_FOUND", nil)
			return usagestats.UsageLogFilters{}, false
		}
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
			now = now.Truncate(5 * time.Minute)
			st = now.AddDate(0, 0, -7)
		case "month", "30d":
			now = now.Truncate(5 * time.Minute)
			st = now.AddDate(0, -1, 0)
		default:
			now = now.Truncate(time.Minute)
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

	var selfOperatedSubsiteID int64
	if accountID > 0 {
		selfOperatedSubsiteID = subsite.ID
	}

	return usagestats.UsageLogFilters{
		UserID:                         userID,
		UserSubsiteID:                  subsite.ID,
		SelfOperatedSubsiteID:          selfOperatedSubsiteID,
		APIKeyID:                       apiKeyID,
		AccountID:                      accountID,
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
	return admin.SanitizeCSVCell(value)
}

// resolveSubsiteUsageChartWindow ensures chart queries always run inside a
// bounded [start, end) window with mandatory UserSubsiteID and OmitAccountCost.
func (h *SubsiteAdminHandler) resolveSubsiteUsageChartFilters(
	c *gin.Context,
	subsite *service.Subsite,
) (usagestats.UsageLogFilters, time.Time, time.Time, bool) {
	// Defense-in-depth: if ActorScope is attached by auth middleware, confirm it allows this subsite.
	if scope, hasScope := service.ActorScopeFromContext(c.Request.Context()); hasScope {
		if !scope.AllowsSubsite(subsite.ID) {
			response.ErrorWithDetails(c, http.StatusForbidden, "Subsite scope mismatch", "FORBIDDEN", nil)
			return usagestats.UsageLogFilters{}, time.Time{}, time.Time{}, false
		}
	}
	if strings.TrimSpace(c.Query("request_id")) != "" {
		response.ErrorWithDetails(c, http.StatusBadRequest, "request_id filter is not supported on usage chart endpoints", "INVALID_REQUEST", nil)
		return usagestats.UsageLogFilters{}, time.Time{}, time.Time{}, false
	}
	filters, valid := h.parseSubsiteUsageFilters(c, subsite, false, false)
	if !valid {
		return usagestats.UsageLogFilters{}, time.Time{}, time.Time{}, false
	}

	userTZ := strings.TrimSpace(c.Query("timezone"))
	now := timezone.NowInUserLocation(userTZ).Truncate(time.Minute)
	var startTime, endTime time.Time
	if filters.StartTime != nil {
		startTime = *filters.StartTime
	} else {
		switch strings.TrimSpace(c.Query("period")) {
		case "today":
			startTime = timezone.StartOfDayInUserLocation(now, userTZ)
		case "month", "30d":
			now = now.Truncate(5 * time.Minute)
			startTime = now.AddDate(0, -1, 0)
		default:
			startTime = timezone.StartOfDayInUserLocation(now.AddDate(0, 0, -7), userTZ)
		}
	}
	if filters.EndTime != nil {
		endTime = *filters.EndTime
	} else {
		endTime = timezone.StartOfDayInUserLocation(now.AddDate(0, 0, 1), userTZ)
	}
	if !startTime.Before(endTime) {
		response.ErrorWithDetails(c, http.StatusBadRequest, "start_date must be before end_date", "INVALID_DATE_RANGE", nil)
		return usagestats.UsageLogFilters{}, time.Time{}, time.Time{}, false
	}
	if endTime.Sub(startTime) > subsiteMaxUsageExportDays+time.Second {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Date range cannot exceed 90 days", "INVALID_DATE_RANGE", nil)
		return usagestats.UsageLogFilters{}, time.Time{}, time.Time{}, false
	}

	// Enforce strict tenant isolation and zero wholesale/account cost leakage.
	// AccountID was already verified fail-closed to belong to this subsite's self-operated pool.
	filters.UserSubsiteID = subsite.ID
	if filters.AccountID > 0 {
		filters.SelfOperatedSubsiteID = subsite.ID
	} else {
		filters.SelfOperatedSubsiteID = 0
	}
	filters.OmitAccountCost = true
	filters.ModelFilterSource = usagestats.ModelSourceRequested
	filters.ExcludeUpstreamRequestIDSearch = true
	filters.StartTime = &startTime
	filters.EndTime = &endTime
	return filters, startTime, endTime, true
}

// GetUsageTrend GET /api/v1/subsite-admin/usage/dashboard/trend
func (h *SubsiteAdminHandler) GetUsageTrend(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	if h.usageSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	granularity := strings.TrimSpace(c.DefaultQuery("granularity", "day"))
	if granularity != "day" && granularity != "hour" {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid granularity, use day or hour", "INVALID_REQUEST", nil)
		return
	}
	filters, startTime, endTime, valid := h.resolveSubsiteUsageChartFilters(c, subsite)
	if !valid {
		return
	}
	points, err := h.usageSvc.GetUsageTrendWithFilters(c.Request.Context(), startTime, endTime, granularity, filters)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := make([]SubsiteUsageTrendPointDTO, 0, len(points))
	for _, p := range points {
		out = append(out, SubsiteUsageTrendPointDTO{
			Date:                p.Date,
			Requests:            p.Requests,
			InputTokens:         p.InputTokens,
			OutputTokens:        p.OutputTokens,
			CacheCreationTokens: p.CacheCreationTokens,
			CacheReadTokens:     p.CacheReadTokens,
			TotalTokens:         p.TotalTokens,
			Cost:                p.Cost,
			ActualCost:          p.ActualCost,
		})
	}
	response.Success(c, gin.H{
		"trend":       out,
		"start_date":  startTime.Format("2006-01-02"),
		"end_date":    endTime.Add(-time.Second).Format("2006-01-02"),
		"granularity": granularity,
	})
}

// GetUsageModels GET /api/v1/subsite-admin/usage/dashboard/models
func (h *SubsiteAdminHandler) GetUsageModels(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	if h.usageSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	filters, startTime, endTime, valid := h.resolveSubsiteUsageChartFilters(c, subsite)
	if !valid {
		return
	}
	// Subsite owners always query requested models only (never upstream/mapping internals).
	stats, err := h.usageSvc.GetModelStatsWithFiltersBySource(
		c.Request.Context(),
		startTime,
		endTime,
		filters,
		usagestats.ModelSourceRequested,
	)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := make([]SubsiteUsageModelStatDTO, 0, len(stats))
	for _, m := range stats {
		out = append(out, SubsiteUsageModelStatDTO{
			Model:               m.Model,
			Requests:            m.Requests,
			InputTokens:         m.InputTokens,
			OutputTokens:        m.OutputTokens,
			CacheCreationTokens: m.CacheCreationTokens,
			CacheReadTokens:     m.CacheReadTokens,
			TotalTokens:         m.TotalTokens,
			Cost:                m.Cost,
			ActualCost:          m.ActualCost,
		})
	}
	response.Success(c, gin.H{
		"models":     out,
		"start_date": startTime.Format("2006-01-02"),
		"end_date":   endTime.Add(-time.Second).Format("2006-01-02"),
	})
}

// SubsiteUserBreakdownItemDTO mirrors admin user breakdown without exposing
// upstream wholesale account_cost to subsite owners.
type SubsiteUserBreakdownItemDTO struct {
	UserID       int64   `json:"user_id"`
	Email        string  `json:"email"`
	Requests     int64   `json:"requests"`
	InputTokens  int64   `json:"input_tokens"`
	OutputTokens int64   `json:"output_tokens"`
	CacheTokens  int64   `json:"cache_tokens"`
	TotalTokens  int64   `json:"total_tokens"`
	Cost         float64 `json:"cost"`
	ActualCost   float64 `json:"actual_cost"`
}

// GetUsageUserBreakdown GET /api/v1/subsite-admin/usage/dashboard/user-breakdown
func (h *SubsiteAdminHandler) GetUsageUserBreakdown(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	if h.usageSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	filters, startTime, endTime, valid := h.resolveSubsiteUsageChartFilters(c, subsite)
	if !valid {
		return
	}
	subID := subsite.ID
	sortBy := strings.TrimSpace(c.Query("sort_by"))
	if sortBy == "" {
		sortBy = "total_tokens"
	}
	limit := 50
	if raw := strings.TrimSpace(c.Query("limit")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil && n > 0 && n <= 200 {
			limit = n
		}
	}

	dim := usagestats.UserBreakdownDimension{
		GroupID:            filters.GroupID,
		Model:              filters.Model,
		ModelType:          usagestats.ModelSourceRequested,
		UserID:             filters.UserID,
		APIKeyID:           filters.APIKeyID,
		AccountID:          0,
		RequestType:        filters.RequestType,
		Stream:             filters.Stream,
		NativeCompactionV2: filters.NativeCompactionV2,
		BillingType:        filters.BillingType,
		SortBy:             sortBy,
		UserSubsiteID:      &subID,
	}

	stats, err := h.usageSvc.GetUserBreakdownStats(c.Request.Context(), startTime, endTime, dim, limit)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	out := make([]SubsiteUserBreakdownItemDTO, 0, len(stats))
	for _, item := range stats {
		out = append(out, SubsiteUserBreakdownItemDTO{
			UserID:       item.UserID,
			Email:        item.Email,
			Requests:     item.Requests,
			InputTokens:  item.InputTokens,
			OutputTokens: item.OutputTokens,
			CacheTokens:  item.CacheTokens,
			TotalTokens:  item.TotalTokens,
			Cost:         item.Cost,
			ActualCost:   item.ActualCost,
		})
	}
	response.Success(c, gin.H{
		"users":      out,
		"start_date": startTime.Format("2006-01-02"),
		"end_date":   endTime.Add(-time.Second).Format("2006-01-02"),
	})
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
	platformCosts := h.loadSubsiteUsagePlatformCosts(c.Request.Context(), subsite.ID, records)
	var bonusBalances map[int64]float64
	var userNotes map[int64]string
	if len(records) > 0 {
		userIDs := make([]int64, 0, len(records))
		for i := range records {
			if records[i].User != nil && records[i].User.SubsiteID != nil && *records[i].User.SubsiteID == subsite.ID {
				userIDs = append(userIDs, records[i].User.ID)
			}
		}
		if len(userIDs) > 0 {
			bonusBalances = h.consoleSvc.ListOwnerUserBonusBalances(c.Request.Context(), subsite, userIDs)
			userNotes = h.consoleSvc.ListOwnerUserNotes(c.Request.Context(), subsite, userIDs)
		}
	}
	out := make([]SubsiteUsageLogDTO, 0, len(records))
	for i := range records {
		rowDTO := toSubsiteUsageLogDTO(&records[i], subsite.ID, groupNameMap, ownedChannelIDs, platformCosts, bonusBalances)
		if records[i].User != nil && records[i].User.SubsiteID != nil && *records[i].User.SubsiteID == subsite.ID {
			rowDTO.UserNote = userNotes[records[i].User.ID]
		}
		out = append(out, rowDTO)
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
	// Owner cost totals are best effort: a failure must not hide the regular usage totals, so the
	// field is simply omitted and the console shows it as unavailable.
	var totalOwnerCost *float64
	if ownerCost, costErr := h.usageSvc.SumSubsiteOwnerUsageCost(c.Request.Context(), subsite.ID, filters); costErr == nil {
		totalOwnerCost = &ownerCost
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
		TotalOwnerCost:           totalOwnerCost,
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
		"rate_multiplier", "duration_ms", "first_token_ms", "request_id", "owner_cost",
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

		platformCosts := h.loadSubsiteUsagePlatformCosts(c.Request.Context(), subsite.ID, records)
		for i := range records {
			if rowsWritten >= subsiteMaxUsageExportRows {
				truncated = true
				break
			}
			rowDTO := toSubsiteUsageLogDTO(&records[i], subsite.ID, groupNameMap, nil, platformCosts, nil)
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
				formatSubsiteOwnerCostCSV(rowDTO.OwnerCost),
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

// ListUsageErrors GET /api/v1/subsite-admin/usage/errors
func (h *SubsiteAdminHandler) ListUsageErrors(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	if scope, hasScope := service.ActorScopeFromContext(c.Request.Context()); hasScope {
		if !scope.AllowsSubsite(subsite.ID) {
			response.ErrorWithDetails(c, http.StatusForbidden, "Subsite scope mismatch", "FORBIDDEN", nil)
			return
		}
	}
	if h.opsSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}

	var userID, apiKeyID, groupID int64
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
	if raw := strings.TrimSpace(c.Query("group_id")); raw != "" {
		id, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || id <= 0 {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid group_id", "INVALID_REQUEST", nil)
			return
		}
		groupID = id
	}

	if err := h.consoleSvc.ValidateOwnerUsageScopeFilters(c.Request.Context(), subsite, userID, apiKeyID, groupID); err != nil {
		response.ErrorFrom(c, err)
		return
	}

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
		if err != nil || t.IsZero() {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid start_date format", "INVALID_DATE_RANGE", nil)
			return
		}
		startTime = &t
	}
	if endStr != "" {
		t, err := parseSubsiteUsageDateBoundary(endStr, userTZ, true)
		if err != nil || t.IsZero() {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid end_date format", "INVALID_DATE_RANGE", nil)
			return
		}
		endTime = &t
	}

	now := timezone.NowInUserLocation(userTZ)
	if startTime == nil && endTime == nil {
		st := now.Add(-service.SubsiteUsageErrorsDefaultWindow)
		et := now
		startTime = &st
		endTime = &et
	} else if startTime == nil {
		st := endTime.Add(-service.SubsiteUsageErrorsDefaultWindow)
		startTime = &st
	} else if endTime == nil {
		et := now
		if !startTime.Before(et) {
			et = startTime.Add(service.SubsiteUsageErrorsDefaultWindow)
		}
		endTime = &et
	}
	if !startTime.Before(*endTime) {
		response.ErrorWithDetails(c, http.StatusBadRequest, "start_date must be before end_date", "INVALID_DATE_RANGE", nil)
		return
	}
	if endTime.Sub(*startTime) > service.SubsiteUsageErrorsMaxWindow+time.Second {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Date range cannot exceed 30 days", "INVALID_DATE_RANGE", nil)
		return
	}

	requestID := strings.TrimSpace(c.Query("request_id"))
	if strings.HasPrefix(requestID, "*") {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Wildcard substring request_id search is not supported", "INVALID_REQUEST", nil)
		return
	}
	if err := validateSubsiteUsageRequestIDSearch(requestID, startTime, endTime); err != nil {
		response.ErrorWithDetails(c, http.StatusBadRequest, err.Error(), "INVALID_REQUEST", nil)
		return
	}

	page, pageSize := response.ParsePagination(c)
	if page > service.SubsiteUsageErrorsMaxPage {
		response.ErrorWithDetails(c, http.StatusBadRequest, "page cannot exceed 500", "INVALID_REQUEST", nil)
		return
	}
	if pageSize > service.SubsiteUsageErrorsMaxPageSize {
		pageSize = service.SubsiteUsageErrorsMaxPageSize
	}

	filter := &service.OpsErrorLogFilter{
		Page:      page,
		PageSize:  pageSize,
		StartTime: startTime,
		EndTime:   endTime,
		RequestID: requestID,
		Model:     strings.TrimSpace(c.Query("model")),
		Platform:  strings.TrimSpace(c.Query("platform")),
	}
	if userID > 0 {
		uid := userID
		filter.UserID = &uid
	}
	if apiKeyID > 0 {
		kid := apiKeyID
		filter.APIKeyID = &kid
	}
	if groupID > 0 {
		gid := groupID
		filter.GroupID = &gid
	}
	if sc := strings.TrimSpace(c.Query("status_code")); sc != "" {
		n, err := strconv.Atoi(sc)
		if err != nil || n < 0 {
			response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid status_code", "INVALID_REQUEST", nil)
			return
		}
		filter.StatusCodes = []int{n}
	}
	if cat := strings.TrimSpace(c.Query("category")); cat != "" {
		phases, types := service.CategoryToFilter(cat)
		filter.ErrorPhasesAny = phases
		filter.ErrorTypesAny = types
	}
	filter.SetSort(c.Query("sort_by"), c.Query("sort_order"))

	groupNameMap := h.consoleSvc.OwnerUsageGroupNameMap(c.Request.Context(), subsite)
	result, err := h.opsSvc.ListSubsiteErrorLogs(c.Request.Context(), subsite.ID, filter, groupNameMap)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Paginated(c, result.Items, int64(result.Total), result.Page, result.PageSize)
}

// GetUsageErrorDetail GET /api/v1/subsite-admin/usage/errors/:id
func (h *SubsiteAdminHandler) GetUsageErrorDetail(c *gin.Context) {
	subsite, _, ok := h.requireSubsite(c)
	if !ok {
		return
	}
	if scope, hasScope := service.ActorScopeFromContext(c.Request.Context()); hasScope {
		if !scope.AllowsSubsite(subsite.ID) {
			response.ErrorWithDetails(c, http.StatusForbidden, "Subsite scope mismatch", "FORBIDDEN", nil)
			return
		}
	}
	if h.opsSvc == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	id, err := strconv.ParseInt(strings.TrimSpace(c.Param("id")), 10, 64)
	if err != nil || id <= 0 {
		response.ErrorWithDetails(c, http.StatusBadRequest, "Invalid error id", "INVALID_REQUEST", nil)
		return
	}
	groupNameMap := h.consoleSvc.OwnerUsageGroupNameMap(c.Request.Context(), subsite)
	detail, err := h.opsSvc.GetSubsiteErrorLogDetail(c.Request.Context(), subsite.ID, id, groupNameMap)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, detail)
}
