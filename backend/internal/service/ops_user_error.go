package service

import (
	"encoding/json"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/util/clientprivacy"
)

// UserErrorRequest 是面向终端用户的"错误请求"精简脱敏视图（白名单）。
// 严禁包含 account / api_key_prefix / upstream_endpoint / user_email 等
// 敏感或内部字段。注：message（网关标准化错误描述）与 key_name
// （用户自有 API Key 名称，KeysView 中本就可见）经产品决策对该用户开放；
// client_ip / user_agent / group_name / request_type / stream 均为该用户
// 自己请求的属性，经产品决策（2026-07-03）开放，
// 与用量明细已向用户展示自身 ip_address/user_agent/分组/类型 的口径对齐；
// error_body 仅在详情接口（GetUserErrorRequestDetail）按归属校验后返回。
type UserErrorRequest struct {
	ID              int64     `json:"id"`
	CreatedAt       time.Time `json:"created_at"`
	Model           string    `json:"model"`
	InboundEndpoint string    `json:"inbound_endpoint"`
	StatusCode      int       `json:"status_code"`
	Category        string    `json:"category"`
	Platform        string    `json:"platform"`
	Message         string    `json:"message"`
	KeyName         string    `json:"key_name"`
	KeyDeleted      bool      `json:"key_deleted"`
	ClientIP        string    `json:"client_ip,omitempty"`
	GroupID         *int64    `json:"-"`
	GroupName       string    `json:"group_name,omitempty"`
	RequestType     *int16    `json:"request_type,omitempty"`
	Stream          bool      `json:"stream"`
	UserAgent       string    `json:"user_agent,omitempty"`
	RequestID       string    `json:"request_id,omitempty"`
	DurationMs      *int      `json:"duration_ms,omitempty"`
	AttemptIndex    int       `json:"attempt_index,omitempty"`
	AttemptTotal    int       `json:"attempt_total,omitempty"`
	RowKey          string    `json:"row_key,omitempty"`
}

// UserErrorRequestList 是用户错误请求分页结果。
type UserErrorRequestList struct {
	Items    []*UserErrorRequest `json:"items"`
	Total    int                 `json:"total"`
	Page     int                 `json:"page"`
	PageSize int                 `json:"page_size"`
}

// MapUserErrorCategory 把后端 error_phase + error_type 映射为用户侧粗分类码。
// 返回的是稳定的分类 code（前端做 i18n），不是展示文案。
func MapUserErrorCategory(phase, errType string) string {
	if errType == "model_not_found" {
		return "model_not_found"
	}
	switch phase {
	case "auth":
		return "auth"
	case "routing":
		return "service_unavailable"
	case "account_auth", "upstream", "network":
		return "upstream"
	case "internal":
		return "internal"
	case "request":
		switch errType {
		case "rate_limit_error":
			return "rate_limit"
		case "billing_error", "subscription_error":
			return "quota"
		case "invalid_request_error":
			return "invalid_request"
		case "cyber_policy", ContentModerationActionClaudeSafeguard:
			return "cyber"
		}
	}
	return "other"
}

// CategoryToFilter 把用户侧分类码反向映射为后端过滤条件（plain ANY）。
// 未知分类返回两个空切片（即不施加分类过滤）。
// 注意："other" 与未知分类都走 default 返回空切片——"other" 无对应的 phase/type 组合，无法精确反查，因此等价于不过滤。
func CategoryToFilter(category string) (phases []string, errorTypes []string) {
	switch category {
	case "auth":
		return []string{"auth"}, nil
	case "service_unavailable":
		return []string{"routing"}, nil
	case "upstream":
		return []string{"account_auth", "upstream", "network"}, nil
	case "internal":
		return []string{"internal"}, nil
	case "rate_limit":
		return nil, []string{"rate_limit_error"}
	case "quota":
		return nil, []string{"billing_error", "subscription_error"}
	case "invalid_request":
		return nil, []string{"invalid_request_error"}
	case "model_not_found":
		return nil, []string{"model_not_found"}
	case "cyber":
		return []string{"request"}, []string{"cyber_policy", ContentModerationActionClaudeSafeguard}
	default:
		return nil, nil
	}
}

// ToUserErrorRequest 把内部 OpsErrorLog 裁剪为用户安全视图。
func ToUserErrorRequest(e *OpsErrorLog) *UserErrorRequest {
	if e == nil {
		return nil
	}
	model := e.RequestedModel
	if model == "" {
		model = e.Model
	}
	clientIP := ""
	if e.ClientIP != nil {
		clientIP = *e.ClientIP
	}
	return &UserErrorRequest{
		ID:              e.ID,
		CreatedAt:       e.CreatedAt,
		Model:           model,
		InboundEndpoint: e.InboundEndpoint,
		StatusCode:      e.StatusCode,
		Category:        MapUserErrorCategory(e.Phase, e.Type),
		Platform:        e.Platform,
		Message:         ClientUpstreamErrorMessage(clientprivacy.Text(e.Message)),
		KeyName:         e.APIKeyName,
		KeyDeleted:      e.APIKeyDeleted,
		ClientIP:        clientIP,
		GroupID:         e.GroupID,
		GroupName:       e.GroupName,
		RequestType:     e.RequestType,
		Stream:          e.Stream,
		UserAgent:       e.UserAgent,
		RequestID:       strings.TrimSpace(e.RequestID),
		DurationMs:      copyOpsIntPtr(e.DurationMs),
		RowKey:          formatUserErrorRowKey(e.ID, 0),
	}
}

// UserErrorRequestDetail 是错误请求详情的脱敏视图(点击单行查看)。
// 在 UserErrorRequest 基础上额外暴露 error_body(上游错误响应正文)与 upstream_status_code;
// 仍严禁任何内部/敏感字段。
type UserErrorRequestDetail struct {
	UserErrorRequest
	ErrorBody          string `json:"error_body"`
	UpstreamStatusCode *int   `json:"upstream_status_code,omitempty"`
}

// ToUserErrorRequestDetail 把内部 OpsErrorLogDetail 裁剪为用户安全详情视图。
func ToUserErrorRequestDetail(e *OpsErrorLogDetail) *UserErrorRequestDetail {
	if e == nil {
		return nil
	}
	base := ToUserErrorRequest(&e.OpsErrorLog)
	return &UserErrorRequestDetail{
		UserErrorRequest:   *base,
		ErrorBody:          string(clientprivacy.JSON([]byte(e.ErrorBody))),
		UpstreamStatusCode: copyOpsIntPtr(e.UpstreamStatusCode),
	}
}

type userErrorAttempt struct {
	createdAt          time.Time
	statusCode         int
	upstreamStatusCode *int
	category           string
	message            string
	errorBody          string
	durationMs         *int
}

// ExpandUserErrorRequests expands a single failed OpsErrorLog into per-attempt
// user-facing rows (newest attempt first by default, matching created_at DESC).
// Single-attempt failures emit one clean item without retry attempt numbering.
func ExpandUserErrorRequests(e *OpsErrorLog, redactUpstream bool, isSubsiteUser bool) []*UserErrorRequest {
	return ExpandUserErrorRequestsOrdered(e, redactUpstream, isSubsiteUser, false)
}

// ExpandUserErrorRequestsOrdered expands a single failed OpsErrorLog into
// per-attempt user-facing rows ordered ascending (attempt 1..N) when ascending
// is true, or descending (attempt N..1) when false.
func ExpandUserErrorRequestsOrdered(e *OpsErrorLog, redactUpstream bool, isSubsiteUser bool, ascending bool) []*UserErrorRequest {
	if e == nil {
		return nil
	}
	attempts := buildUserErrorAttempts(e, "", nil, e.UpstreamErrors, redactUpstream, isSubsiteUser, false)
	if len(attempts) == 0 {
		return nil
	}
	total := len(attempts)
	template := baseUserErrorRequest(e)

	buildItem := func(idx int) *UserErrorRequest {
		att := attempts[idx]
		item := template
		item.CreatedAt = att.createdAt
		item.StatusCode = att.statusCode
		item.Category = att.category
		item.Message = att.message
		item.DurationMs = copyOpsIntPtr(att.durationMs)
		if total > 1 {
			item.AttemptIndex = idx + 1
			item.AttemptTotal = total
			item.RowKey = formatUserErrorRowKey(e.ID, idx+1)
		} else {
			item.AttemptIndex = 0
			item.AttemptTotal = 0
			item.RowKey = formatUserErrorRowKey(e.ID, 0)
		}
		return &item
	}

	out := make([]*UserErrorRequest, 0, total)
	if ascending || total == 1 {
		for i := 0; i < total; i++ {
			out = append(out, buildItem(i))
		}
		return out
	}
	for i := total - 1; i >= 0; i-- {
		out = append(out, buildItem(i))
	}
	return out
}

// ToUserErrorRequestDetailForAttempt projects an OpsErrorLogDetail to a single
// sanitized attempt detail view. When attempt == 0 it selects the final attempt
// (backward-compatible default). When attempt > totalAttempts it returns
// 404 OPS_ERROR_NOT_FOUND.
func ToUserErrorRequestDetailForAttempt(
	detail *OpsErrorLogDetail,
	attempt int,
	redactUpstream bool,
	isSubsiteUser bool,
) (*UserErrorRequestDetail, error) {
	if detail == nil {
		return nil, infraerrors.NotFound("OPS_ERROR_NOT_FOUND", "ops error log not found")
	}
	if attempt < 0 {
		return nil, infraerrors.BadRequest("OPS_ERROR_INVALID_ATTEMPT", "invalid attempt")
	}
	upstreamJSON := strings.TrimSpace(detail.UpstreamErrors)
	if upstreamJSON == "" {
		upstreamJSON = strings.TrimSpace(detail.OpsErrorLog.UpstreamErrors)
	}
	baseLog := detail.OpsErrorLog
	if detail.ClientStatusCode != nil {
		baseLog.ClientStatusCode = detail.ClientStatusCode
	}
	attempts := buildUserErrorAttempts(
		&baseLog,
		detail.ErrorBody,
		detail.UpstreamStatusCode,
		upstreamJSON,
		redactUpstream,
		isSubsiteUser,
		true,
	)
	total := len(attempts)
	if total == 0 {
		return nil, infraerrors.NotFound("OPS_ERROR_NOT_FOUND", "ops error log not found")
	}

	targetIdx := total - 1
	if attempt >= 1 {
		if attempt > total {
			return nil, infraerrors.NotFound("OPS_ERROR_NOT_FOUND", "ops error log not found")
		}
		targetIdx = attempt - 1
	}

	chosen := attempts[targetIdx]
	base := baseUserErrorRequest(&detail.OpsErrorLog)
	base.CreatedAt = chosen.createdAt
	base.StatusCode = chosen.statusCode
	base.Category = chosen.category
	base.Message = chosen.message
	base.DurationMs = copyOpsIntPtr(chosen.durationMs)
	if total > 1 {
		base.AttemptIndex = targetIdx + 1
		base.AttemptTotal = total
		base.RowKey = formatUserErrorRowKey(detail.ID, targetIdx+1)
	} else {
		base.AttemptIndex = 0
		base.AttemptTotal = 0
		base.RowKey = formatUserErrorRowKey(detail.ID, 0)
	}

	return &UserErrorRequestDetail{
		UserErrorRequest:   base,
		ErrorBody:          chosen.errorBody,
		UpstreamStatusCode: copyOpsIntPtr(chosen.upstreamStatusCode),
	}, nil
}

func baseUserErrorRequest(e *OpsErrorLog) UserErrorRequest {
	model := e.RequestedModel
	if model == "" {
		model = e.Model
	}
	clientIP := ""
	if e.ClientIP != nil {
		clientIP = *e.ClientIP
	}
	return UserErrorRequest{
		ID:              e.ID,
		CreatedAt:       e.CreatedAt,
		Model:           model,
		InboundEndpoint: e.InboundEndpoint,
		Platform:        e.Platform,
		KeyName:         e.APIKeyName,
		KeyDeleted:      e.APIKeyDeleted,
		ClientIP:        clientIP,
		GroupID:         copyOpsInt64Ptr(e.GroupID),
		GroupName:       e.GroupName,
		RequestType:     copyOpsInt16Ptr(e.RequestType),
		Stream:          e.Stream,
		UserAgent:       e.UserAgent,
		RequestID:       strings.TrimSpace(e.RequestID),
	}
}

func formatUserErrorRowKey(id int64, attemptIndex int) string {
	if id <= 0 {
		if attemptIndex > 0 {
			return fmt.Sprintf("0:%d", attemptIndex)
		}
		return ""
	}
	if attemptIndex > 0 {
		return fmt.Sprintf("%d:%d", id, attemptIndex)
	}
	return strconv.FormatInt(id, 10)
}

func parseUserErrorUpstreamEvents(raw string) []*OpsUpstreamErrorEvent {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "null" || trimmed == "[]" {
		return nil
	}
	parsed, err := ParseOpsUpstreamErrors(trimmed)
	if err != nil || len(parsed) == 0 {
		return nil
	}
	out := make([]*OpsUpstreamErrorEvent, 0, len(parsed))
	for _, ev := range parsed {
		if ev == nil {
			continue
		}
		if ev.UpstreamStatusCode <= 0 &&
			strings.TrimSpace(ev.Message) == "" &&
			strings.TrimSpace(ev.Detail) == "" &&
			strings.TrimSpace(ev.UpstreamResponseBody) == "" &&
			strings.TrimSpace(ev.Kind) == "" &&
			strings.TrimSpace(ev.Reason) == "" {
			continue
		}
		out = append(out, ev)
	}
	return out
}

func buildUserErrorAttempts(
	e *OpsErrorLog,
	finalErrorBody string,
	finalUpstreamStatus *int,
	upstreamErrorsJSON string,
	redactUpstream bool,
	isSubsiteUser bool,
	includeBody bool,
) []userErrorAttempt {
	if e == nil {
		return nil
	}
	events := parseUserErrorUpstreamEvents(upstreamErrorsJSON)
	if len(events) == 0 {
		isUpstreamPhase := isOpsUpstreamErrorPhase(e.Phase)
		forceShieldUnavailable := strings.EqualFold(strings.TrimSpace(e.Phase), string(GatewayFailureStageAccountAuth))
		status, shielded, msg, body := sanitizeUserErrorAttemptPayload(
			e.StatusCode,
			e.Message,
			finalErrorBody,
			isUpstreamPhase,
			forceShieldUnavailable,
			false,
			redactUpstream,
			isSubsiteUser,
			includeBody,
		)
		upStatus := copyOpsIntPtr(finalUpstreamStatus)
		if shielded {
			upStatus = nil
		}
		return []userErrorAttempt{{
			createdAt:          e.CreatedAt,
			statusCode:         status,
			upstreamStatusCode: upStatus,
			category:           MapUserErrorCategory(e.Phase, e.Type),
			message:            msg,
			errorBody:          body,
			durationMs:         copyOpsIntPtr(e.DurationMs),
		}}
	}

	last := events[len(events)-1]
	appendFinalGateway := isFinalErrorDistinctFromLastEvent(e, last)
	total := len(events)
	if appendFinalGateway {
		total++
	}

	attempts := make([]userErrorAttempt, 0, total)
	const maxReasonableAttemptDeltaMs int64 = 30 * 60 * 1000
	var reqStartUnixMs int64
	if e.DurationMs != nil && *e.DurationMs > 0 && !e.CreatedAt.IsZero() {
		reqStartUnixMs = e.CreatedAt.UnixMilli() - int64(*e.DurationMs)
	}

	for i, ev := range events {
		isFinalEvent := !appendFinalGateway && i == len(events)-1
		isAccountAuth := strings.EqualFold(strings.TrimSpace(ev.Stage), string(GatewayFailureStageAccountAuth))
		parentShieldedUnavailable := isFinalEvent && isParentFinalErrorShieldedUnavailable(e, ev)
		parentShieldedBudget := isFinalEvent && isParentFinalErrorShieldedBudget(e)

		rawStatus := resolveUpstreamAttemptStatus(ev, e, isFinalEvent)
		rawBody := selectAttemptRawBody(ev, finalErrorBody, isFinalEvent)
		rawMsg := selectAttemptRawMessage(ev, rawBody, rawStatus, e, isFinalEvent)

		status, shielded, msg, body := sanitizeUserErrorAttemptPayload(
			rawStatus,
			rawMsg,
			rawBody,
			true,
			isAccountAuth || parentShieldedUnavailable,
			parentShieldedBudget,
			redactUpstream,
			isSubsiteUser,
			includeBody,
		)

		createdAt := e.CreatedAt
		if ev.AtUnixMs > 0 {
			createdAt = time.UnixMilli(ev.AtUnixMs).UTC()
		}

		var upStatus *int
		if !shielded {
			if ev.UpstreamStatusCode > 0 {
				v := ev.UpstreamStatusCode
				upStatus = &v
			} else if isFinalEvent && finalUpstreamStatus != nil {
				upStatus = copyOpsIntPtr(finalUpstreamStatus)
			}
		}

		var durationMs *int
		if isFinalEvent {
			durationMs = copyOpsIntPtr(e.DurationMs)
		} else if ev.AtUnixMs > 0 {
			var delta int64
			if i > 0 && events[i-1].AtUnixMs > 0 {
				delta = ev.AtUnixMs - events[i-1].AtUnixMs
			} else if i == 0 && reqStartUnixMs > 0 && e.DurationMs != nil {
				d := ev.AtUnixMs - reqStartUnixMs
				if d > 0 && d <= int64(*e.DurationMs) {
					delta = d
				}
			}
			if delta > 0 && delta <= maxReasonableAttemptDeltaMs {
				v := int(delta)
				durationMs = &v
			}
		}

		attempts = append(attempts, userErrorAttempt{
			createdAt:          createdAt,
			statusCode:         status,
			upstreamStatusCode: upStatus,
			category:           mapUserErrorAttemptCategory(status, ev, e.Phase, e.Type),
			message:            msg,
			errorBody:          body,
			durationMs:         durationMs,
		})
	}

	if appendFinalGateway {
		finalStatus := effectiveFinalClientStatus(e)
		if finalStatus <= 0 {
			finalStatus = e.StatusCode
		}
		isUpstreamPhase := isOpsUpstreamErrorPhase(e.Phase)
		status, _, msg, body := sanitizeUserErrorAttemptPayload(
			finalStatus,
			e.Message,
			finalErrorBody,
			isUpstreamPhase,
			strings.EqualFold(strings.TrimSpace(e.Phase), string(GatewayFailureStageAccountAuth)),
			false,
			redactUpstream,
			isSubsiteUser,
			includeBody,
		)
		attempts = append(attempts, userErrorAttempt{
			createdAt:          e.CreatedAt,
			statusCode:         status,
			upstreamStatusCode: nil,
			category:           MapUserErrorCategory(e.Phase, e.Type),
			message:            msg,
			errorBody:          body,
			durationMs:         copyOpsIntPtr(e.DurationMs),
		})
	}

	return attempts
}

func isOpsUpstreamErrorPhase(phase string) bool {
	switch strings.ToLower(strings.TrimSpace(phase)) {
	case "upstream", "network", "account_auth":
		return true
	default:
		return false
	}
}

func effectiveFinalClientStatus(e *OpsErrorLog) int {
	if e == nil {
		return 0
	}
	if e.ClientStatusCode != nil && *e.ClientStatusCode > 0 {
		return *e.ClientStatusCode
	}
	return e.StatusCode
}

func isFinalErrorDistinctFromLastEvent(e *OpsErrorLog, last *OpsUpstreamErrorEvent) bool {
	if e == nil || last == nil {
		return false
	}
	finalStatus := effectiveFinalClientStatus(e)
	// Client disconnect (499) after an earlier upstream retry is always distinct.
	if finalStatus == 499 && last.UpstreamStatusCode != 499 {
		return true
	}
	switch strings.ToLower(strings.TrimSpace(e.Phase)) {
	case "upstream", "network", "account_auth":
		return false
	case "routing", "internal", "auth":
		if strings.EqualFold(strings.TrimSpace(last.Kind), "retry_exhausted") &&
			last.UpstreamStatusCode > 0 &&
			last.UpstreamStatusCode == finalStatus &&
			strings.EqualFold(strings.TrimSpace(last.Message), strings.TrimSpace(e.Message)) {
			return false
		}
		return true
	case "request":
		if e.Type == "cyber_policy" {
			return true
		}
		if last.UpstreamStatusCode > 0 && finalStatus == last.UpstreamStatusCode {
			return false
		}
		return finalStatus >= 400
	default:
		return last.UpstreamStatusCode > 0 && finalStatus >= 400 && finalStatus != last.UpstreamStatusCode
	}
}

func isParentFinalErrorShieldedUnavailable(e *OpsErrorLog, ev *OpsUpstreamErrorEvent) bool {
	if e == nil {
		return false
	}
	parentMsg := strings.TrimSpace(e.Message)
	if IsUpstreamFinancialError(effectiveFinalClientStatus(e), []byte(parentMsg)) {
		return true
	}
	if !strings.EqualFold(parentMsg, UpstreamUnavailableMessage) {
		return false
	}
	// Parent already carries the gateway's shielded UpstreamUnavailableMessage.
	// Keep list and detail consistent when the event body/detail is absent or the
	// parent client status was rewritten to 502 from a non-502 upstream error.
	if effectiveFinalClientStatus(e) == http.StatusBadGateway || e.StatusCode == http.StatusBadGateway {
		return true
	}
	return ev != nil && strings.TrimSpace(ev.UpstreamResponseBody) == "" && strings.TrimSpace(ev.Detail) == ""
}

func isParentFinalErrorShieldedBudget(e *OpsErrorLog) bool {
	if e == nil {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(e.Message), UpstreamRequestBodyBudgetClientMessage)
}

func resolveUpstreamAttemptStatus(ev *OpsUpstreamErrorEvent, e *OpsErrorLog, isFinalEvent bool) int {
	if ev != nil && strings.EqualFold(strings.TrimSpace(ev.Stage), string(GatewayFailureStageAccountAuth)) {
		return http.StatusBadGateway
	}
	if ev != nil && ev.UpstreamStatusCode > 0 {
		return ev.UpstreamStatusCode
	}
	if isFinalEvent && e != nil && e.StatusCode >= 400 {
		return e.StatusCode
	}
	if ev != nil {
		kind := strings.ToLower(strings.TrimSpace(ev.Kind))
		reason := strings.ToLower(strings.TrimSpace(ev.Reason))
		if kind == "request_error" ||
			strings.Contains(kind, "network") ||
			strings.Contains(reason, "timeout") {
			return http.StatusBadGateway
		}
	}
	if e != nil && e.StatusCode >= 400 {
		return e.StatusCode
	}
	return http.StatusBadGateway
}

func selectAttemptRawBody(ev *OpsUpstreamErrorEvent, finalErrorBody string, isFinalEvent bool) string {
	if ev != nil {
		if body := strings.TrimSpace(ev.UpstreamResponseBody); body != "" {
			return body
		}
		if detail := strings.TrimSpace(ev.Detail); detail != "" {
			return detail
		}
	}
	if isFinalEvent {
		return strings.TrimSpace(finalErrorBody)
	}
	return ""
}

func selectAttemptRawMessage(ev *OpsUpstreamErrorEvent, rawBody string, status int, e *OpsErrorLog, isFinalEvent bool) string {
	if ev != nil {
		if msg := strings.TrimSpace(ev.Message); msg != "" {
			return msg
		}
	}
	if rawBody != "" {
		if extracted := strings.TrimSpace(extractUpstreamErrorMessage([]byte(rawBody))); extracted != "" {
			return extracted
		}
		if !bodyHasSSEFraming([]byte(rawBody)) &&
			!strings.HasPrefix(rawBody, "data:") &&
			!strings.HasPrefix(rawBody, "event:") &&
			!strings.HasPrefix(rawBody, "{") &&
			!strings.HasPrefix(rawBody, "[") &&
			!strings.HasPrefix(rawBody, "<") {
			return rawBody
		}
	}
	if isFinalEvent && e != nil {
		if msg := strings.TrimSpace(e.Message); msg != "" {
			return msg
		}
	}
	if ev != nil {
		if reason := strings.TrimSpace(ev.Reason); reason != "" {
			return reason
		}
	}
	if status > 0 {
		if text := http.StatusText(status); text != "" {
			return text
		}
	}
	return "Upstream request failed"
}

func mapUserErrorAttemptCategory(status int, ev *OpsUpstreamErrorEvent, fallbackPhase, fallbackType string) string {
	if ev != nil && ev.Stage == string(GatewayFailureStageAccountAuth) {
		return "upstream"
	}
	switch status {
	case http.StatusTooManyRequests:
		return "rate_limit"
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return "invalid_request"
	case http.StatusNotFound:
		return "model_not_found"
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusPaymentRequired:
		return "upstream"
	default:
		if status >= 500 {
			return "upstream"
		}
		if ev != nil && strings.EqualFold(strings.TrimSpace(ev.Kind), "request_error") {
			return "upstream"
		}
		return MapUserErrorCategory(fallbackPhase, fallbackType)
	}
}

func sanitizeUserErrorAttemptPayload(
	status int,
	rawMsg string,
	rawBody string,
	isUpstreamAttempt bool,
	forceShieldUnavailable bool,
	forceShieldBudget bool,
	redactUpstream bool,
	isSubsiteUser bool,
	includeBody bool,
) (outStatus int, shielded bool, outMsg string, outBody string) {
	outStatus = status
	trimmedMsg := strings.TrimSpace(rawMsg)
	trimmedBody := strings.TrimSpace(rawBody)

	if isUpstreamAttempt {
		// Always shield account-auth failures and supplier billing/credit/quota
		// diagnostics regardless of group toggle.
		if forceShieldUnavailable || IsUpstreamFinancialError(status, []byte(trimmedBody)) || IsUpstreamFinancialError(status, []byte(trimmedMsg)) {
			outStatus = http.StatusBadGateway
			shielded = true
			outMsg = UpstreamUnavailableMessage
			if includeBody && (trimmedBody != "" || trimmedMsg != "") {
				outBody = buildRedactedJSONErrorBody(outStatus, outMsg)
			}
			if isSubsiteUser {
				outMsg = SanitizeSubsiteErrorMessage(outMsg)
				if outBody != "" {
					outBody = subsiteMainBrandTokenRe.ReplaceAllString(outBody, "[redacted]")
				}
			}
			return outStatus, shielded, outMsg, outBody
		}
		if forceShieldBudget || IsUpstreamRequestBodyBudgetExhausted([]byte(trimmedBody)) || IsUpstreamRequestBodyBudgetExhausted([]byte(trimmedMsg)) {
			outStatus = http.StatusServiceUnavailable
			shielded = true
			outMsg = UpstreamRequestBodyBudgetClientMessage
			if includeBody && (trimmedBody != "" || trimmedMsg != "") {
				outBody = buildRedactedJSONErrorBody(outStatus, outMsg)
			}
			if isSubsiteUser {
				outMsg = SanitizeSubsiteErrorMessage(outMsg)
				if outBody != "" {
					outBody = subsiteMainBrandTokenRe.ReplaceAllString(outBody, "[redacted]")
				}
			}
			return outStatus, shielded, outMsg, outBody
		}
		if redactUpstream {
			safeMsg := safeRedactedUpstreamMessage(outStatus)
			outMsg = safeMsg
			if includeBody && outStatus != 499 && (trimmedBody != "" || trimmedMsg != "") {
				outBody = buildRedactedJSONErrorBody(outStatus, safeMsg)
			}
			if isSubsiteUser {
				outMsg = SanitizeSubsiteErrorMessage(outMsg)
				if outBody != "" {
					outBody = subsiteMainBrandTokenRe.ReplaceAllString(outBody, "[redacted]")
				}
			}
			return outStatus, false, outMsg, outBody
		}
	}

	if trimmedMsg != "" {
		if isSubsiteUser {
			outMsg = SanitizeSubsiteErrorMessage(trimmedMsg)
		} else {
			outMsg = ClientUpstreamErrorMessage(clientprivacy.Text(trimmedMsg))
		}
	}
	if includeBody && trimmedBody != "" {
		bodyBytes := []byte(trimmedBody)
		if stripped, changed := stripOpenAISafetyReviewMisalignmentDetails(bodyBytes); changed {
			bodyBytes = stripped
		}
		if isSubsiteUser {
			// Distributed forbidden keys are a strict superset of user forbidden keys;
			// strip once before clientprivacy so SSE data: JSON frames remain parseable.
			bodyBytes = stripDistributedErrorBodyJSONFields(bodyBytes)
		} else {
			bodyBytes = stripUserForbiddenErrorBodyJSONFields(bodyBytes)
		}
		// Unconditionally redact JSON and SSE frames regardless of outStatus
		// (e.g. HTTP 200 cyber_policy error bodies must still be scrubbed).
		if bodyHasSSEFraming(bodyBytes) {
			outBody = clientprivacy.ErrorSSEWithStatus(string(bodyBytes), outStatus)
		} else {
			outBody = string(clientprivacy.JSONWithStatus(bodyBytes, outStatus))
		}
		if isSubsiteUser {
			outBody = subsiteMainBrandTokenRe.ReplaceAllString(outBody, "[redacted]")
		}
	}
	return outStatus, false, outMsg, outBody
}

func safeRedactedUpstreamMessage(status int) string {
	switch status {
	case 499:
		return ""
	case http.StatusBadRequest, http.StatusUnprocessableEntity:
		return "Invalid request"
	case http.StatusNotFound:
		return "Requested model or resource not found"
	case http.StatusTooManyRequests:
		return "Upstream rate limit exceeded"
	case http.StatusRequestTimeout, http.StatusGatewayTimeout:
		return "Upstream request timed out"
	case http.StatusServiceUnavailable, 529:
		return "Upstream service temporarily overloaded"
	default:
		return UpstreamUnavailableMessage
	}
}

func buildRedactedJSONErrorBody(status int, message string) string {
	if status == 499 {
		return ""
	}
	if strings.TrimSpace(message) == "" {
		message = UpstreamUnavailableMessage
	}
	var payload struct {
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	payload.Error.Type = clientprivacy.ErrorTypeForStatus(status)
	payload.Error.Message = message
	encoded, err := json.Marshal(payload)
	if err != nil {
		return `{"error":{"type":"upstream_error","message":"Upstream error details redacted"}}`
	}
	return string(encoded)
}

func isUserForbiddenErrorBodyKey(key string) bool {
	norm := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(key), "-", "_"))
	switch norm {
	case "account_id",
		"account_name",
		"proxy_id",
		"proxy_name",
		"upstream_url",
		"upstream_endpoint",
		"upstream_model",
		"upstream_errors",
		"upstream_error_message",
		"upstream_error_detail",
		"reported_headers",
		"api_key_prefix",
		"provider_error_code",
		"network_error_type":
		return true
	default:
		return false
	}
}

func stripUserForbiddenErrorBodyJSONFields(raw []byte) []byte {
	return stripErrorBodyJSONFieldsByKey(raw, isUserForbiddenErrorBodyKey)
}

// subsiteMainBrandTokenRe catches bare main-site / sister-site brand and domain
// tokens that do not look like full URLs so distributed subsite owner views
// remain strictly white-label even after clientprivacy redaction.
var subsiteMainBrandTokenRe = regexp.MustCompile(`(?i)(?:[a-z0-9-]+\.)*kedaya\.[a-z]{2,16}|\bkedaya(?:[_-][a-z0-9]+)*\b|可达鸭|\bsub2api\b|(?:[a-z0-9-]+\.)*chanshui\.[a-z]{2,16}|\bchanshui\b|掺水`)

// SanitizeSubsiteErrorMessage scrubs upstream private diagnostics, relay
// correlation suffixes, and main-site brand/domain tokens from error messages.
func SanitizeSubsiteErrorMessage(message string) string {
	if strings.TrimSpace(message) == "" {
		return ""
	}
	cleaned := ClientUpstreamErrorMessage(clientprivacy.Text(message))
	return subsiteMainBrandTokenRe.ReplaceAllString(cleaned, "[redacted]")
}

// SanitizeSubsiteErrorBody scrubs upstream error response bodies via
// clientprivacy.JSON and removes main-site brand/domain tokens.
// For distributed (non-self-operated) rows, upstream diagnostic fields such as
// upstream_request_id and provider_error_code are also recursively stripped.
func SanitizeSubsiteErrorBody(body string) string {
	return SanitizeSubsiteErrorBodyForTenantWithStatus(body, false, 0)
}

// SanitizeSubsiteErrorBodyForTenant scrubs upstream error response bodies for
// subsite owners. Distributed rows additionally strip upstream diagnostic JSON
// keys that clientprivacy intentionally retains for general clients.
func SanitizeSubsiteErrorBodyForTenant(body string, isSelfOperated bool) string {
	return SanitizeSubsiteErrorBodyForTenantWithStatus(body, isSelfOperated, 0)
}

// SanitizeSubsiteErrorBodyForTenantWithStatus scrubs upstream error response
// bodies for subsite owners using status-aware SSE or JSON redaction in a
// single clientprivacy pass.
func SanitizeSubsiteErrorBodyForTenantWithStatus(body string, isSelfOperated bool, status int) string {
	if strings.TrimSpace(body) == "" {
		return ""
	}
	raw := []byte(body)
	if !isSelfOperated {
		// Strip forbidden JSON keys BEFORE clientprivacy passes so SSE "data:" JSON
		// frames remain parseable even when clientprivacy.Text would otherwise
		// replace non-string assignment values (e.g. "account_id":99 -> [redacted]).
		raw = stripDistributedErrorBodyJSONFields(raw)
	}
	var cleaned string
	if bodyHasSSEFraming(raw) {
		cleaned = clientprivacy.ErrorSSEWithStatus(string(raw), status)
	} else {
		cleaned = string(clientprivacy.JSONWithStatus(raw, status))
	}
	return subsiteMainBrandTokenRe.ReplaceAllString(cleaned, "[redacted]")
}

func isDistributedForbiddenErrorBodyKey(key string) bool {
	norm := strings.ToLower(strings.ReplaceAll(strings.TrimSpace(key), "-", "_"))
	switch norm {
	case "upstream_request_id",
		"upstream_req_id",
		"provider_error_code",
		"upstream_model",
		"network_error_type",
		"upstream_endpoint",
		"upstream_url",
		"upstream_error_message",
		"upstream_error_detail",
		"upstream_errors",
		"account_id",
		"account_name",
		"proxy_id",
		"proxy_name",
		"reported_headers",
		"api_key_prefix":
		return true
	default:
		return false
	}
}

func stripDistributedErrorBodyJSONFields(raw []byte) []byte {
	return stripErrorBodyJSONFieldsByKey(raw, isDistributedForbiddenErrorBodyKey)
}

func stripJSONBytesByKey(raw []byte, isForbidden func(string) bool) ([]byte, bool) {
	var decoded any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return raw, false
	}
	if !stripJSONValueByKey(decoded, isForbidden) {
		return raw, false
	}
	encoded, err := json.Marshal(decoded)
	if err != nil {
		return raw, false
	}
	return encoded, true
}

func stripErrorBodyJSONFieldsByKey(raw []byte, isForbidden func(string) bool) []byte {
	if stripped, ok := stripJSONBytesByKey(raw, isForbidden); ok {
		return stripped
	}
	// Handle SSE error bodies whose JSON payload lives in "data: ..." frames
	// (single-line frames or multi-line "data:" continuations within an event).
	text := string(raw)
	if !strings.Contains(text, "data:") {
		return raw
	}
	lines := strings.Split(text, "\n")
	out := make([]string, 0, len(lines))
	changed := false
	for i := 0; i < len(lines); {
		trimmed := strings.TrimSuffix(lines[i], "\r")
		if trimmed == "" {
			out = append(out, lines[i])
			i++
			continue
		}
		// Collect all lines in the current SSE event up to the blank-line boundary
		// (preserving SSE comments ":..." and fields like "event:", "id:", "retry:").
		j := i
		for j < len(lines) && strings.TrimSuffix(lines[j], "\r") != "" {
			j++
		}
		eventLines := lines[i:j]
		eventOut, eventChanged := stripSSEEventLinesByKey(eventLines, isForbidden)
		if eventChanged {
			out = append(out, eventOut...)
			changed = true
		} else {
			out = append(out, eventLines...)
		}
		i = j
	}
	if !changed {
		return raw
	}
	return []byte(strings.Join(out, "\n"))
}

func stripSSEEventLinesByKey(eventLines []string, isForbidden func(string) bool) ([]string, bool) {
	dataIndices := make([]int, 0, 1)
	payloads := make([]string, 0, 1)
	hasCR := false
	for idx, line := range eventLines {
		cr := strings.HasSuffix(line, "\r")
		trimmed := strings.TrimSuffix(line, "\r")
		if !strings.HasPrefix(trimmed, "data:") {
			continue
		}
		if cr {
			hasCR = true
		}
		p := strings.TrimPrefix(trimmed, "data:")
		p = strings.TrimPrefix(p, " ")
		dataIndices = append(dataIndices, idx)
		payloads = append(payloads, p)
	}
	if len(dataIndices) == 0 {
		return eventLines, false
	}

	// Single data: line in this SSE event.
	if len(dataIndices) == 1 {
		stripped, ok := stripJSONBytesByKey([]byte(payloads[0]), isForbidden)
		if !ok {
			return eventLines, false
		}
		out := append([]string(nil), eventLines...)
		suffix := ""
		if hasCR {
			suffix = "\r"
		}
		out[dataIndices[0]] = "data: " + string(stripped) + suffix
		return out, true
	}

	// Multiple data: lines in one event: try parsing the joined multiline SSE
	// payload as a single JSON document FIRST so intermediate JSON-valid scalar
	// lines (e.g. `data: "req-multi-99"`) never prevent joined JSON parsing.
	joined := strings.Join(payloads, "\n")
	var joinedDoc any
	if json.Unmarshal([]byte(joined), &joinedDoc) == nil {
		if !stripJSONValueByKey(joinedDoc, isForbidden) {
			return eventLines, false
		}
		enc, err := json.Marshal(joinedDoc)
		if err != nil {
			return eventLines, false
		}
		suffix := ""
		if hasCR {
			suffix = "\r"
		}
		firstDataIdx := dataIndices[0]
		isDataIdx := make(map[int]bool, len(dataIndices))
		for _, idx := range dataIndices {
			isDataIdx[idx] = true
		}
		out := make([]string, 0, len(eventLines)-len(dataIndices)+1)
		for idx, line := range eventLines {
			if idx == firstDataIdx {
				out = append(out, "data: "+string(enc)+suffix)
				continue
			}
			if isDataIdx[idx] {
				continue
			}
			out = append(out, line)
		}
		return out, true
	}

	// Fallback when joined payload is not a single JSON document (for example,
	// adjacent single-line JSON frames sent without a blank separator): strip
	// each individually parseable data: line.
	out := append([]string(nil), eventLines...)
	anyChanged := false
	for k, idx := range dataIndices {
		stripped, ok := stripJSONBytesByKey([]byte(payloads[k]), isForbidden)
		if !ok {
			continue
		}
		suffix := ""
		if strings.HasSuffix(eventLines[idx], "\r") {
			suffix = "\r"
		}
		out[idx] = "data: " + string(stripped) + suffix
		anyChanged = true
	}
	return out, anyChanged
}

func stripJSONValueByKey(v any, isForbidden func(string) bool) bool {
	changed := false
	switch typed := v.(type) {
	case map[string]any:
		for k, child := range typed {
			if isForbidden(k) {
				delete(typed, k)
				changed = true
				continue
			}
			if stripJSONValueByKey(child, isForbidden) {
				changed = true
			}
		}
	case []any:
		for _, child := range typed {
			if stripJSONValueByKey(child, isForbidden) {
				changed = true
			}
		}
	}
	return changed
}

// SubsiteUsageError is the subsite-owner-scoped customer error request view.
// Distributed rows hard-strip upstream/account diagnostics and raw platform
// group names; self-operated rows additionally expose the owner's own account
// and safe upstream diagnostic identifiers (never raw headers or secrets).
type SubsiteUsageError struct {
	ID              int64     `json:"id"`
	CreatedAt       time.Time `json:"created_at"`
	UserID          *int64    `json:"user_id,omitempty"`
	UserEmail       string    `json:"user_email,omitempty"`
	APIKeyID        *int64    `json:"api_key_id,omitempty"`
	KeyName         string    `json:"key_name"`
	KeyDeleted      bool      `json:"key_deleted"`
	Model           string    `json:"model"`
	InboundEndpoint string    `json:"inbound_endpoint"`
	StatusCode      int       `json:"status_code"`
	Category        string    `json:"category"`
	Platform        string    `json:"platform"`
	Message         string    `json:"message"`
	ClientIP        string    `json:"client_ip,omitempty"`
	GroupID         *int64    `json:"group_id,omitempty"`
	GroupName       string    `json:"group_name,omitempty"`
	RequestType     *int16    `json:"request_type,omitempty"`
	Stream          bool      `json:"stream"`
	UserAgent       string    `json:"user_agent,omitempty"`
	RequestID       string    `json:"request_id,omitempty"`
	DurationMs      *int      `json:"duration_ms,omitempty"`
	IsSelfOperated  bool      `json:"is_self_operated"`

	// Self-operated diagnostics (strictly omitted for distributed rows).
	AccountID         *int64 `json:"account_id,omitempty"`
	AccountName       string `json:"account_name,omitempty"`
	UpstreamModel     string `json:"upstream_model,omitempty"`
	UpstreamRequestID string `json:"upstream_request_id,omitempty"`
	ProviderErrorCode string `json:"provider_error_code,omitempty"`
	NetworkErrorType  string `json:"network_error_type,omitempty"`
}

// SubsiteUsageErrorList is the paginated subsite customer error request list.
type SubsiteUsageErrorList struct {
	Items    []*SubsiteUsageError `json:"items"`
	Total    int                  `json:"total"`
	Page     int                  `json:"page"`
	PageSize int                  `json:"page_size"`
}

// SubsiteUsageErrorDetail extends SubsiteUsageError with a sanitized response
// body and safe upstream HTTP status code integer for single-row inspection.
type SubsiteUsageErrorDetail struct {
	SubsiteUsageError
	ErrorBody          string `json:"error_body"`
	UpstreamStatusCode *int   `json:"upstream_status_code,omitempty"`
}

// ToSubsiteUsageError projects an internal OpsErrorLog into the allowlisted
// white-label subsite owner view. Raw platform group names are never exposed
// when a group is absent from groupNameMap.
func ToSubsiteUsageError(e *OpsErrorLog, subsiteID int64, groupNameMap map[int64]string) *SubsiteUsageError {
	if e == nil {
		return nil
	}
	model := e.RequestedModel
	if model == "" {
		model = e.Model
	}
	clientIP := ""
	if e.ClientIP != nil {
		clientIP = *e.ClientIP
	}
	groupName := ""
	if e.GroupID != nil && *e.GroupID > 0 && len(groupNameMap) > 0 {
		if mapped, ok := groupNameMap[*e.GroupID]; ok {
			groupName = strings.TrimSpace(mapped)
		}
	}

	isSelfOperated := subsiteID > 0 && e.AccountSubsiteID != nil && *e.AccountSubsiteID == subsiteID

	out := &SubsiteUsageError{
		ID:              e.ID,
		CreatedAt:       e.CreatedAt,
		UserID:          copyOpsInt64Ptr(e.UserID),
		UserEmail:       e.UserEmail,
		APIKeyID:        copyOpsInt64Ptr(e.APIKeyID),
		KeyName:         e.APIKeyName,
		KeyDeleted:      e.APIKeyDeleted,
		Model:           model,
		InboundEndpoint: e.InboundEndpoint,
		StatusCode:      e.StatusCode,
		Category:        MapUserErrorCategory(e.Phase, e.Type),
		Platform:        e.Platform,
		Message:         SanitizeSubsiteErrorMessage(e.Message),
		ClientIP:        clientIP,
		GroupID:         copyOpsInt64Ptr(e.GroupID),
		GroupName:       groupName,
		RequestType:     copyOpsInt16Ptr(e.RequestType),
		Stream:          e.Stream,
		UserAgent:       e.UserAgent,
		RequestID:       strings.TrimSpace(e.RequestID),
		DurationMs:      copyOpsIntPtr(e.DurationMs),
		IsSelfOperated:  isSelfOperated,
	}

	if isSelfOperated {
		out.AccountID = copyOpsInt64Ptr(e.AccountID)
		out.AccountName = strings.TrimSpace(e.AccountName)
		out.UpstreamModel = strings.TrimSpace(e.UpstreamModel)
		out.UpstreamRequestID = strings.TrimSpace(e.UpstreamRequestID)
		out.ProviderErrorCode = strings.TrimSpace(e.ProviderErrorCode)
		out.NetworkErrorType = strings.TrimSpace(e.NetworkErrorType)
	}
	return out
}

// ToSubsiteUsageErrorDetail projects an internal OpsErrorLogDetail into the
// allowlisted subsite owner detail view with strict white-label sanitization.
func ToSubsiteUsageErrorDetail(e *OpsErrorLogDetail, subsiteID int64, groupNameMap map[int64]string) *SubsiteUsageErrorDetail {
	if e == nil {
		return nil
	}
	base := ToSubsiteUsageError(&e.OpsErrorLog, subsiteID, groupNameMap)
	return &SubsiteUsageErrorDetail{
		SubsiteUsageError:  *base,
		ErrorBody:          SanitizeSubsiteErrorBodyForTenantWithStatus(e.ErrorBody, base.IsSelfOperated, base.StatusCode),
		UpstreamStatusCode: copyOpsIntPtr(e.UpstreamStatusCode),
	}
}

func copyOpsInt64Ptr(v *int64) *int64 {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func copyOpsInt16Ptr(v *int16) *int16 {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}

func copyOpsIntPtr(v *int) *int {
	if v == nil {
		return nil
	}
	c := *v
	return &c
}
