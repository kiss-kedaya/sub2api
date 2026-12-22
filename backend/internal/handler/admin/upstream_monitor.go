package admin

import (
	"context"
	"encoding/csv"
	"errors"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// UpstreamMonitorHandler exposes the operations-center read model. Every GET is
// cheap: it reads accounts.extra plus bounded history tables and never probes an
// upstream or touches usage_logs.
type UpstreamMonitorHandler struct {
	svc *service.UpstreamMonitorService
}

func NewUpstreamMonitorHandler(svc *service.UpstreamMonitorService) *UpstreamMonitorHandler {
	return &UpstreamMonitorHandler{svc: svc}
}

func (h *UpstreamMonitorHandler) available(c *gin.Context) bool {
	if h == nil || h.svc == nil {
		response.Error(c, http.StatusServiceUnavailable, "upstream monitor unavailable")
		return false
	}
	return true
}

func upstreamMonitorDedupModeQuery(c *gin.Context) string {
	if raw := strings.TrimSpace(c.Query("dedup_mode")); raw != "" {
		return service.NormalizeUpstreamBalanceDedupMode(raw)
	}
	if raw := strings.TrimSpace(c.Query("group_by")); raw != "" {
		return service.NormalizeUpstreamBalanceDedupMode(raw)
	}
	return service.UpstreamBalanceDedupModeSite
}

// GET /api/v1/admin/upstream-monitor/overview?dedup_mode=site|wallet|account
func (h *UpstreamMonitorHandler) Overview(c *gin.Context) {
	if !h.available(c) {
		return
	}
	overview, err := h.svc.OverviewWithDedupMode(c.Request.Context(), upstreamMonitorDedupModeQuery(c))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, overview)
}

// GET /api/v1/admin/upstream-monitor/accounts
func (h *UpstreamMonitorHandler) Accounts(c *gin.Context) {
	if !h.available(c) {
		return
	}
	page, pageSize := response.ParsePagination(c)
	if pageSize > 200 {
		pageSize = 200
	}
	var accountID int64
	if raw := strings.TrimSpace(c.Query("account_id")); raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed <= 0 {
			response.BadRequest(c, "invalid account id")
			return
		}
		accountID = parsed
	}
	filter := service.UpstreamMonitorFilter{
		AccountID:     accountID,
		Platform:      c.Query("platform"),
		AccountType:   c.Query("type"),
		AccountStatus: c.Query("status"),
		Search:        c.Query("search"),
		BalanceStatus: c.DefaultQuery("balance_status", "all"),
		Sort:          c.DefaultQuery("sort", "name"),
		Page:          page,
		PageSize:      pageSize,
	}
	if accountID > 0 {
		page = 1
	}
	items, total, err := h.svc.List(c.Request.Context(), filter)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	pages := 0
	if pageSize > 0 {
		pages = int((total + int64(pageSize) - 1) / int64(pageSize))
	}
	response.Success(c, response.PaginatedData{
		Items:    items,
		Total:    total,
		Page:     page,
		PageSize: pageSize,
		Pages:    pages,
	})
}

// GET /api/v1/admin/upstream-monitor/accounts/:id/history?days=7
func (h *UpstreamMonitorHandler) AccountHistory(c *gin.Context) {
	if !h.available(c) {
		return
	}
	accountID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || accountID <= 0 {
		response.BadRequest(c, "invalid account id")
		return
	}
	days := 7
	if raw := strings.TrimSpace(c.Query("days")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 && parsed <= 30 {
			days = parsed
		}
	}
	points, err := h.svc.History(c.Request.Context(), accountID, time.Now().UTC().AddDate(0, 0, -days))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{
		"account_id": accountID,
		"days":       days,
		"points":     points,
	})
}

// GET /api/v1/admin/upstream-monitor/rate-changes?days=7&account_id=&page=1
func (h *UpstreamMonitorHandler) RateChanges(c *gin.Context) {
	if !h.available(c) {
		return
	}
	page, pageSize := response.ParsePagination(c)
	if pageSize > 200 {
		pageSize = 200
	}
	days := 7
	if raw := strings.TrimSpace(c.Query("days")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 && parsed <= 90 {
			days = parsed
		}
	}
	var accountID int64
	if raw := strings.TrimSpace(c.Query("account_id")); raw != "" {
		if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil && parsed > 0 {
			accountID = parsed
		}
	}
	minPct := 0.0
	if raw := strings.TrimSpace(c.Query("min_pct")); raw != "" {
		if parsed, err := strconv.ParseFloat(raw, 64); err == nil && parsed > 0 && parsed <= 100 {
			minPct = parsed
		}
	}
	items, total, err := h.svc.RateChanges(c.Request.Context(), service.UpstreamRateFilter{
		AccountID: accountID,
		From:      time.Now().UTC().AddDate(0, 0, -days),
		MinPct:    minPct,
		Page:      page,
		PageSize:  pageSize,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	pages := 0
	if pageSize > 0 {
		pages = int((total + int64(pageSize) - 1) / int64(pageSize))
	}
	response.Success(c, response.PaginatedData{
		Items:    items,
		Total:    total,
		Page:     page,
		PageSize: pageSize,
		Pages:    pages,
	})
}

// POST /api/v1/admin/upstream-monitor/sample
// Re-reads the stored snapshots immediately, so a manual probe is reflected in
// the history before the next five-minute cycle. This never calls an upstream.
func (h *UpstreamMonitorHandler) Sample(c *gin.Context) {
	if !h.available(c) {
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 90*time.Second)
	defer cancel()
	result, err := h.svc.SampleNow(ctx)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, result)
}

// GET /api/v1/admin/upstream-monitor/trend?days=7|14|30&dedup_mode=site|wallet|account
func (h *UpstreamMonitorHandler) Trend(c *gin.Context) {
	if !h.available(c) {
		return
	}
	days := 7
	if raw := strings.TrimSpace(c.Query("days")); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 && parsed <= 30 {
			days = parsed
		}
	}
	mode := upstreamMonitorDedupModeQuery(c)
	points, err := h.svc.TrendWithDedupMode(c.Request.Context(), days, mode)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"days": days, "dedup_mode": mode, "points": points})
}

// GET /api/v1/admin/upstream-monitor/alerts?days=90&status=open|acked&kind=&page=1
func (h *UpstreamMonitorHandler) Alerts(c *gin.Context) {
	if !h.available(c) {
		return
	}
	page, pageSize := response.ParsePagination(c)
	if pageSize > 200 {
		pageSize = 200
	}
	status := strings.TrimSpace(c.DefaultQuery("status", "all"))
	days := 7
	if status == "open" {
		days = 90
	}
	if raw := strings.TrimSpace(c.Query("days")); raw != "" && raw != "0" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 && parsed <= 90 {
			days = parsed
		}
	}
	var accountID int64
	if raw := strings.TrimSpace(c.Query("account_id")); raw != "" {
		if parsed, err := strconv.ParseInt(raw, 10, 64); err == nil && parsed > 0 {
			accountID = parsed
		}
	}
	items, total, err := h.svc.Alerts(c.Request.Context(), service.UpstreamAlertFilter{
		AccountID: accountID,
		Kind:      c.Query("kind"),
		Acked:     status,
		From:      time.Now().UTC().AddDate(0, 0, -days),
		Page:      page,
		PageSize:  pageSize,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	pages := 0
	if pageSize > 0 {
		pages = int((total + int64(pageSize) - 1) / int64(pageSize))
	}
	response.Success(c, response.PaginatedData{
		Items:    items,
		Total:    total,
		Page:     page,
		PageSize: pageSize,
		Pages:    pages,
	})
}

// POST /api/v1/admin/upstream-monitor/alerts/:id/ack
func (h *UpstreamMonitorHandler) AckAlert(c *gin.Context) {
	if !h.available(c) {
		return
	}
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.BadRequest(c, "invalid alert id")
		return
	}
	if err := h.svc.AckAlert(c.Request.Context(), id); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"id": id, "acked": true})
}

// POST /api/v1/admin/upstream-monitor/alerts/ack-batch
func (h *UpstreamMonitorHandler) AckAlertsBatch(c *gin.Context) {
	if !h.available(c) {
		return
	}
	var req service.UpstreamAlertAckBatchRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "invalid ack batch payload")
		return
	}
	acked, err := h.svc.AckAlertsBatch(c.Request.Context(), req)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"acked_count": acked})
}

// POST /api/v1/admin/upstream-monitor/probe-unhealthy
func (h *UpstreamMonitorHandler) ProbeUnhealthy(c *gin.Context) {
	if !h.available(c) {
		return
	}
	var req service.UpstreamProbeUnhealthyRequest
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		response.BadRequest(c, "invalid probe payload")
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Minute)
	defer cancel()
	result, err := h.svc.ProbeUnhealthy(ctx, req)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, result)
}

// GET /api/v1/admin/upstream-monitor/alert-rules
func (h *UpstreamMonitorHandler) ListAlertRules(c *gin.Context) {
	if !h.available(c) {
		return
	}
	rules, err := h.svc.AlertRules(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	items := make([]service.UpstreamAlertRule, 0, len(rules))
	for _, rule := range rules {
		items = append(items, rule)
	}
	sort.Slice(items, func(i, j int) bool { return items[i].AccountID < items[j].AccountID })
	response.Success(c, gin.H{"items": items})
}

type upstreamAlertRuleRequest struct {
	AccountID   int64   `json:"account_id"`
	Threshold   float64 `json:"threshold"`
	Unit        string  `json:"unit"`
	RateMinPct  float64 `json:"rate_min_pct"`
	UsageMinPct float64 `json:"usage_min_pct"`
	ExpireDays  int     `json:"expire_days"`
	Enabled     bool    `json:"enabled"`
}

// PUT /api/v1/admin/upstream-monitor/alert-rules
func (h *UpstreamMonitorHandler) SaveAlertRule(c *gin.Context) {
	if !h.available(c) {
		return
	}
	var req upstreamAlertRuleRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.BadRequest(c, "invalid alert rule payload")
		return
	}
	if req.AccountID <= 0 {
		response.BadRequest(c, "invalid account id")
		return
	}
	rule, err := h.svc.SaveAlertRule(c.Request.Context(), service.UpstreamAlertRule{
		AccountID:   req.AccountID,
		Threshold:   req.Threshold,
		Unit:        req.Unit,
		RateMinPct:  req.RateMinPct,
		UsageMinPct: req.UsageMinPct,
		ExpireDays:  req.ExpireDays,
		Enabled:     req.Enabled,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, rule)
}

// DELETE /api/v1/admin/upstream-monitor/alert-rules/:id
func (h *UpstreamMonitorHandler) DeleteAlertRule(c *gin.Context) {
	if !h.available(c) {
		return
	}
	accountID, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || accountID <= 0 {
		response.BadRequest(c, "invalid account id")
		return
	}
	if err := h.svc.DeleteAlertRule(c.Request.Context(), accountID); err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, gin.H{"account_id": accountID, "deleted": true})
}

// GET /api/v1/admin/upstream-monitor/export
// Streams the filtered list as CSV so operations can reconcile upstream
// balances offline. It reads the same bounded query as the list endpoint.
func (h *UpstreamMonitorHandler) Export(c *gin.Context) {
	if !h.available(c) {
		return
	}
	filter := service.UpstreamMonitorFilter{
		Platform:      c.Query("platform"),
		AccountType:   c.Query("type"),
		AccountStatus: c.Query("status"),
		Search:        c.Query("search"),
		BalanceStatus: c.DefaultQuery("balance_status", "all"),
		Sort:          c.DefaultQuery("sort", "name"),
	}
	rows, err := h.svc.ExportAccounts(c.Request.Context(), filter, 5000)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	c.Header("Content-Type", "text/csv; charset=utf-8")
	c.Header("Content-Disposition", `attachment; filename="upstream-monitor.csv"`)
	c.Status(http.StatusOK)
	_, _ = c.Writer.Write([]byte{0xEF, 0xBB, 0xBF})
	writer := csv.NewWriter(c.Writer)
	_ = writer.Write([]string{
		"account_id", "name", "notes", "platform", "type", "status", "upstream_kind",
		"balance", "wallet_balance", "wallet_status", "unit", "unit_assumed", "unlimited",
		"balance_status", "balance_read_at", "rate", "rate_synced", "rate_sync_enabled",
		"alert_threshold", "alert_enabled", "last_sampled_at", "balance_error",
		"plan_name", "usage_mode", "key_status", "min_remaining_pct", "expires_at",
	})
	for _, item := range rows {
		balance := ""
		if item.Unlimited {
			balance = "unlimited"
		} else if item.Balance != nil {
			balance = strconv.FormatFloat(*item.Balance, 'f', -1, 64)
		}
		walletBalance := ""
		if item.WalletBalance != nil {
			walletBalance = strconv.FormatFloat(*item.WalletBalance, 'f', -1, 64)
		}
		rate := ""
		if item.Rate != nil {
			rate = strconv.FormatFloat(*item.Rate, 'f', 4, 64)
		}
		synced := ""
		if item.RateSynced != nil {
			synced = strconv.FormatFloat(*item.RateSynced, 'f', 4, 64)
		}
		threshold := ""
		if item.AlertThreshold != nil {
			threshold = strconv.FormatFloat(*item.AlertThreshold, 'f', -1, 64)
		}
		readAt := ""
		if item.BalanceReadAt != nil {
			readAt = item.BalanceReadAt.Format(time.RFC3339)
		}
		sampledAt := ""
		if item.LastSampledAt != nil {
			sampledAt = item.LastSampledAt.Format(time.RFC3339)
		}
		planName, usageMode, keyStatus, minPct, expiresAt := "", "", "", "", ""
		if item.Usage != nil {
			planName = csvSafe(item.Usage.PlanName)
			usageMode = csvSafe(item.Usage.Mode)
			keyStatus = csvSafe(item.Usage.KeyStatus)
			if item.Usage.MinRemainingPct != nil {
				minPct = strconv.FormatFloat(*item.Usage.MinRemainingPct, 'f', 2, 64)
			}
			if item.Usage.ExpiresAt != nil {
				expiresAt = item.Usage.ExpiresAt.Format(time.RFC3339)
			}
		}
		_ = writer.Write([]string{
			strconv.FormatInt(item.AccountID, 10), csvSafe(item.Name), csvSafe(item.Notes), csvSafe(item.Platform), csvSafe(item.Type), csvSafe(item.Status), csvSafe(item.UpstreamKind),
			balance, walletBalance, csvSafe(item.WalletStatus), csvSafe(item.Unit), strconv.FormatBool(item.UnitAssumed), strconv.FormatBool(item.Unlimited),
			csvSafe(item.BalanceStatus), readAt, rate, synced, strconv.FormatBool(item.RateSyncEnabled),
			threshold, strconv.FormatBool(item.AlertEnabled), sampledAt, csvSafe(item.BalanceError),
			planName, usageMode, keyStatus, minPct, expiresAt,
		})
	}
	writer.Flush()
}

// csvSafe neutralizes spreadsheet formula injection without changing the value
// for anything that is not a comma, quote or formula trigger.
func csvSafe(value string) string {
	return SanitizeCSVCell(value)
}
