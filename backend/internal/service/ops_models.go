package service

import (
	"strings"
	"time"
)

type OpsSystemLog struct {
	ID              int64          `json:"id"`
	CreatedAt       time.Time      `json:"created_at"`
	Host            string         `json:"host"`
	Level           string         `json:"level"`
	Component       string         `json:"component"`
	Message         string         `json:"message"`
	RequestID       string         `json:"request_id"`
	ClientRequestID string         `json:"client_request_id"`
	UserID          *int64         `json:"user_id"`
	APIKeyID        *int64         `json:"api_key_id"`
	AccountID       *int64         `json:"account_id"`
	Platform        string         `json:"platform"`
	Model           string         `json:"model"`
	Extra           map[string]any `json:"extra,omitempty"`
}

type OpsErrorLog struct {
	ID        int64     `json:"id"`
	CreatedAt time.Time `json:"created_at"`

	// Standardized classification
	// - phase: request|auth|account_auth|routing|upstream|network|internal
	// - owner: client|provider|platform
	// - source: client_request|upstream_http|gateway
	Phase string `json:"phase"`
	Type  string `json:"type"`

	Owner  string `json:"error_owner"`
	Source string `json:"error_source"`

	Severity string `json:"severity"`

	StatusCode int    `json:"status_code"`
	Platform   string `json:"platform"`
	Model      string `json:"model"`

	Resolved           bool       `json:"resolved"`
	ResolvedAt         *time.Time `json:"resolved_at"`
	ResolvedByUserID   *int64     `json:"resolved_by_user_id"`
	ResolvedByUserName string     `json:"resolved_by_user_name"`
	ResolvedStatusRaw  string     `json:"-"`

	ClientRequestID   string `json:"client_request_id"`
	RequestID         string `json:"request_id"`
	UpstreamRequestID string `json:"upstream_request_id"`
	Message           string `json:"message"`

	UserID           *int64 `json:"user_id"`
	UserEmail        string `json:"user_email"`
	UserSubsiteID    *int64 `json:"-"`
	APIKeyID         *int64 `json:"api_key_id"`
	AccountID        *int64 `json:"account_id"`
	AccountName      string `json:"account_name"`
	AccountSubsiteID *int64 `json:"-"`
	GroupID          *int64 `json:"group_id"`
	GroupName        string `json:"group_name"`

	ClientIP    *string `json:"client_ip"`
	RequestPath string  `json:"request_path"`
	Stream      bool    `json:"stream"`

	InboundEndpoint  string `json:"inbound_endpoint"`
	UpstreamEndpoint string `json:"upstream_endpoint"`
	RequestedModel   string `json:"requested_model"`
	UpstreamModel    string `json:"upstream_model"`
	RequestType      *int16 `json:"request_type"`
	UserAgent        string `json:"user_agent"`

	// 关联 api_key 名称（LEFT JOIN api_keys 取得；软删只覆盖 key 列，name 保留，故已删 key 仍有原名）。
	APIKeyName    string `json:"api_key_name,omitempty"`
	APIKeyDeleted bool   `json:"api_key_deleted,omitempty"`

	DurationMs        *int   `json:"duration_ms,omitempty"`
	ProviderErrorCode string `json:"provider_error_code,omitempty"`
	NetworkErrorType  string `json:"network_error_type,omitempty"`

	// UpstreamErrors holds the raw upstream_errors JSON array ONLY when explicitly
	// requested via OpsErrorLogFilter.IncludeUpstreamErrors (e.g. user error list).
	// Hidden from JSON so admin ListErrorLogs payload stays unchanged.
	UpstreamErrors string `json:"-"`

	// ClientStatusCode holds raw ops_error_logs.status_code (distinct from
	// COALESCE(upstream_status_code, status_code, 0) in StatusCode) when loaded
	// for detail lookups or opt-in user error expansion.
	ClientStatusCode *int `json:"-"`

	// GroupRedactUpstreamErrors carries groups.redact_upstream_errors when loaded
	// alongside opt-in user error list queries so per-attempt redaction honors
	// group policy without N+1 DB lookups.
	GroupRedactUpstreamErrors *bool `json:"-"`
}

type OpsErrorLogDetail struct {
	OpsErrorLog

	ErrorBody string `json:"error_body"`

	// Upstream context (optional)
	UpstreamStatusCode   *int   `json:"upstream_status_code,omitempty"`
	UpstreamErrorMessage string `json:"upstream_error_message,omitempty"`
	UpstreamErrorDetail  string `json:"upstream_error_detail,omitempty"`
	UpstreamErrors       string `json:"upstream_errors,omitempty"` // JSON array (string) for display/parsing

	// Timings (optional)
	AuthLatencyMs      *int64 `json:"auth_latency_ms"`
	RoutingLatencyMs   *int64 `json:"routing_latency_ms"`
	UpstreamLatencyMs  *int64 `json:"upstream_latency_ms"`
	ResponseLatencyMs  *int64 `json:"response_latency_ms"`
	TimeToFirstTokenMs *int64 `json:"time_to_first_token_ms"`

	// vNext metric semantics
	IsBusinessLimited bool `json:"is_business_limited"`
	IsCountTokens     bool `json:"-"`
	ClientStatusCode  *int `json:"-"`

	// Bound (non-deleted) key prefix, snapshotted at error time.
	APIKeyPrefix string `json:"api_key_prefix,omitempty"`

	// 三份头快照（已脱敏 + 截断）：
	//   RequestHeaders          客户端 -> 网关
	//   UpstreamRequestHeaders  网关   -> 上游（最后一次尝试）
	//   UpstreamResponseHeaders 上游   -> 网关（最后一次尝试）
	RequestHeaders          OpsHeaderSnapshot `json:"request_headers,omitempty"`
	UpstreamRequestHeaders  OpsHeaderSnapshot `json:"upstream_request_headers,omitempty"`
	UpstreamResponseHeaders OpsHeaderSnapshot `json:"upstream_response_headers,omitempty"`
}

type OpsErrorLogFilter struct {
	StartTime *time.Time
	EndTime   *time.Time

	Platform  string
	GroupID   *int64
	AccountID *int64

	StatusCodes      []int
	StatusCodesOther bool
	Phase            string // Recovered provider rows bypass status>=400 only with the explicit opt-in below.
	Owner            string
	Source           string
	Resolved         *bool
	Query            string
	UserQuery        string // Search by user email

	// Optional correlation keys for exact matching.
	RequestID         string
	ClientRequestID   string
	UpstreamRequestID string

	// User-scoped filters (used by the user-facing error requests endpoint,
	// subsite owner usage errors, and admin drill-down from the usage page).
	UserID        *int64
	UserSubsiteID *int64
	APIKeyID      *int64

	// Model matches against requested_model first, then model.
	Model string
	// ModelFuzzy 为 true 时 Model 走 ILIKE 模糊匹配（仅用户端启用）；false（默认）保持精确 =，管理端语义不变。
	ModelFuzzy bool

	// ExcludeCountTokens drops count_tokens probe errors (is_count_tokens=true).
	ExcludeCountTokens bool

	// ExcludeTeamKeys restricts user-facing queries to non-team API keys (e.g. for uak_).
	ExcludeTeamKeys bool

	// IncludeUpstreamErrors opts into selecting e.upstream_errors, e.status_code,
	// and g.redact_upstream_errors during ListErrorLogs. Default false so admin
	// list queries stay lightweight; enabled only by ListUserErrorRequests.
	IncludeUpstreamErrors bool

	// IncludeRecoveredUpstream explicitly exempts provider-health phases
	// (upstream and account_auth) from the status>=400 guard. Ops provider
	// health lists need status<400 recovered rows; request-error endpoints do
	// not set this flag and retain client-error semantics.
	IncludeRecoveredUpstream bool

	// ErrorPhasesAny / ErrorTypesAny add plain ANY() filters WITHOUT touching the
	// special-cased single `Phase` field. With IncludeRecoveredUpstream, an ANY
	// list containing only upstream/account_auth also bypasses status>=400.
	// NOTE: these ANY filters do NOT bypass status>=400; records with error_phase='upstream'
	// but status_code<400 (recovered upstream errors) remain excluded.
	// Used to map user-facing coarse categories to backend conditions.
	ErrorPhasesAny []string
	ErrorTypesAny  []string

	// View controls error categorization for list endpoints.
	// - errors: show actionable errors (exclude business-limited / 429 / 529)
	// - excluded: only show excluded errors
	// - all: show everything
	View string

	Page     int
	PageSize int

	// SortBy/SortOrder: server-side sorting aligned with the usage-log list.
	// Repo whitelists columns (created_at/model/status_code); anything else
	// falls back to created_at. SortOrder is "asc"/"desc" (default desc).
	SortBy    string
	SortOrder string
}

// SetSort normalizes raw sort_by/sort_order query values into the filter.
// Shared by the admin and user-facing error list handlers.
func (f *OpsErrorLogFilter) SetSort(sortBy, sortOrder string) {
	f.SortBy = strings.TrimSpace(sortBy)
	f.SortOrder = strings.TrimSpace(sortOrder)
}

type OpsErrorLogList struct {
	Errors   []*OpsErrorLog `json:"errors"`
	Total    int            `json:"total"`
	Page     int            `json:"page"`
	PageSize int            `json:"page_size"`
}
