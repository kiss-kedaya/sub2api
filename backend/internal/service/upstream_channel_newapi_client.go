package service

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"
)

const (
	defaultNewAPIQuotaPerUnit = 500000.0
	newAPIAuthKindToken       = "token"
	newAPIAuthKindCookie      = "cookie"
	newAPIDefaultCookieTTL    = 24 * time.Hour
	newAPITokenListPageSize   = 100
	newAPITokenMaxScanPages   = 20
)

// NewAPISiteStatus holds public metadata from New API GET /api/status.
type NewAPISiteStatus struct {
	SystemName        string
	QuotaPerUnit      float64
	DisplayInCurrency bool
	Notice            string
	TurnstileEnabled  bool
	TurnstileSiteKey  string
	Announcements     []newAPIStatusAnnouncement
}

type newAPIStatusAnnouncement struct {
	Content     string `json:"content"`
	PublishDate string `json:"publishDate"`
	Type        string `json:"type"`
	Extra       string `json:"extra"`
}

// NewAPIUserProfile holds normalized wallet & account metadata from GET /api/user/self.
type NewAPIUserProfile struct {
	ID                int64
	Username          string
	DisplayName       string
	Group             string
	Quota             int64
	UsedQuota         int64
	QuotaPerUnit      float64
	BalanceUSD        float64
	UsedUSD           float64
	RequestCount      int64
	DisplayInCurrency bool
	SystemName        string
}

type newAPIEnvelope struct {
	Success *bool           `json:"success"`
	Message string          `json:"message"`
	Data    json.RawMessage `json:"data"`
}

func decodeNewAPIJSON(body []byte, out any) error {
	trimmed := bytesTrimSpace(body)
	if len(trimmed) == 0 {
		if out == nil {
			return nil
		}
		return errors.New("new-api response decode: empty response body")
	}
	var env newAPIEnvelope
	if err := json.Unmarshal(trimmed, &env); err != nil {
		return fmt.Errorf("new-api response decode: %w", err)
	}
	if env.Success != nil {
		if !*env.Success {
			msg := strings.TrimSpace(env.Message)
			if msg == "" {
				msg = "new-api upstream rejected the request"
			}
			return errors.New(truncateUpstreamChannelText(msg))
		}
		if out == nil || len(env.Data) == 0 || string(bytesTrimSpace(env.Data)) == "null" {
			return nil
		}
		if err := json.Unmarshal(env.Data, out); err != nil {
			return fmt.Errorf("new-api response decode: %w", err)
		}
		return nil
	}
	if out == nil {
		return errors.New("new-api response decode: missing success envelope")
	}
	if err := json.Unmarshal(trimmed, out); err != nil {
		return fmt.Errorf("new-api response decode: %w", err)
	}
	return nil
}

func bytesTrimSpace(raw []byte) []byte {
	return []byte(strings.TrimSpace(string(raw)))
}

func isLoopbackHTTPTestSite(rawURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || !strings.EqualFold(parsed.Scheme, "http") {
		return false
	}
	host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
	return host == "127.0.0.1" || host == "::1" || host == "localhost"
}

func newAPIAuthHeaders(session *UpstreamChannelSession) http.Header {
	headers := make(http.Header)
	if session == nil {
		return headers
	}
	secret := strings.TrimSpace(session.AccessToken)
	if secret != "" {
		if session.AuthKind == newAPIAuthKindCookie {
			headers.Set("Cookie", secret)
		} else {
			headers.Set("Authorization", "Bearer "+secret)
		}
	}
	if session.UserID > 0 {
		headers.Set("New-Api-User", strconv.FormatInt(session.UserID, 10))
	}
	return headers
}

func (c *UpstreamChannelClient) doNewAPI(
	ctx context.Context,
	siteURL, proxyURL, method, path string,
	session *UpstreamChannelSession,
	payload any,
) ([]byte, http.Header, error) {
	headers := newAPIAuthHeaders(session)
	carriesCredentials := len(headers) > 0 || strings.HasPrefix(path, "/api/user/login")
	body, respHeaders, _, err := c.doRawChecked(ctx, siteURL, proxyURL, method, path, headers, payload, carriesCredentials)
	if err != nil {
		return nil, respHeaders, err
	}
	return body, respHeaders, nil
}

func normalizeNewAPIQuotaPerUnit(raw float64) float64 {
	if math.IsNaN(raw) || math.IsInf(raw, 0) || raw <= 0 {
		return defaultNewAPIQuotaPerUnit
	}
	return raw
}

func roundNewAPIUSD(value float64) float64 {
	if math.IsNaN(value) || math.IsInf(value, 0) {
		return 0
	}
	return math.Round(value*1e4) / 1e4
}

func ensureNewAPITokenPrefix(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return ""
	}
	if strings.HasPrefix(trimmed, "sk-") {
		return trimmed
	}
	return "sk-" + trimmed
}

func isMaskedNewAPIToken(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	return trimmed == "" || strings.Contains(trimmed, "*") || strings.Contains(trimmed, "...")
}

func maskNewAPIToken(raw string) string {
	prefixed := ensureNewAPITokenPrefix(raw)
	if prefixed == "" {
		return ""
	}
	if isMaskedNewAPIToken(prefixed) {
		return prefixed
	}
	if len(prefixed) <= 12 {
		return "sk-****"
	}
	return prefixed[:7] + "..." + prefixed[len(prefixed)-4:]
}

func normalizeNewAPITokenStatus(code int) string {
	switch code {
	case 1:
		return "active"
	case 2:
		return "disabled"
	case 3:
		return "expired"
	case 4:
		return "quota_exhausted"
	default:
		return "disabled"
	}
}

func newAPITokenStatusCode(status string) (int, error) {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "active", "enabled", "1":
		return 1, nil
	case "disabled", "inactive", "2":
		return 2, nil
	default:
		return 0, errors.New("only active or disabled can be set")
	}
}

// NewAPIStatus reads public metadata from New API GET /api/status without auth headers.
func (c *UpstreamChannelClient) NewAPIStatus(ctx context.Context, siteURL, proxyURL string) (*NewAPISiteStatus, error) {
	body, _, err := c.doNewAPI(ctx, siteURL, proxyURL, http.MethodGet, "/api/status", nil, nil)
	if err != nil {
		return nil, err
	}
	var raw struct {
		SystemName        string                     `json:"system_name"`
		QuotaPerUnit      float64                    `json:"quota_per_unit"`
		DisplayInCurrency bool                       `json:"display_in_currency"`
		Notice            string                     `json:"notice"`
		TurnstileCheck    bool                       `json:"turnstile_check"`
		TurnstileSiteKey  string                     `json:"turnstile_site_key"`
		Announcements     []newAPIStatusAnnouncement `json:"announcements"`
	}
	if err := decodeNewAPIJSON(body, &raw); err != nil {
		return nil, err
	}
	return &NewAPISiteStatus{
		SystemName:        strings.TrimSpace(raw.SystemName),
		QuotaPerUnit:      normalizeNewAPIQuotaPerUnit(raw.QuotaPerUnit),
		DisplayInCurrency: raw.DisplayInCurrency,
		Notice:            strings.TrimSpace(raw.Notice),
		TurnstileEnabled:  raw.TurnstileCheck,
		TurnstileSiteKey:  strings.TrimSpace(raw.TurnstileSiteKey),
		Announcements:     raw.Announcements,
	}, nil
}

// NewAPILogin authenticates via POST /api/user/login and captures the session cookie + user ID.
func (c *UpstreamChannelClient) NewAPILogin(
	ctx context.Context,
	siteURL, username, password, turnstileToken, proxyURL string,
) (*UpstreamChannelSession, error) {
	path := "/api/user/login"
	if token := strings.TrimSpace(turnstileToken); token != "" {
		path += "?turnstile=" + url.QueryEscape(token)
	}
	payload := map[string]string{
		"username": strings.TrimSpace(username),
		"password": password,
	}
	body, respHeaders, err := c.doNewAPI(ctx, siteURL, proxyURL, http.MethodPost, path, nil, payload)
	if err != nil {
		return nil, err
	}
	var env newAPIEnvelope
	if jsonErr := json.Unmarshal(body, &env); jsonErr == nil && env.Success != nil && !*env.Success {
		msg := strings.TrimSpace(env.Message)
		lower := strings.ToLower(msg)
		if strings.Contains(lower, "2fa") || strings.Contains(lower, "totp") || strings.Contains(lower, "二步") || strings.Contains(lower, "双因素") {
			return nil, ErrUpstreamChannelRequires2FA
		}
		if msg == "" {
			msg = "new-api login failed"
		}
		return nil, errors.New(truncateUpstreamChannelText(msg))
	}
	var user struct {
		ID          int64  `json:"id"`
		Username    string `json:"username"`
		Requires2FA bool   `json:"requires_2fa"`
		Require2FA  bool   `json:"require_2fa"`
	}
	if err := decodeNewAPIJSON(body, &user); err != nil {
		return nil, err
	}
	if user.Requires2FA || user.Require2FA {
		return nil, ErrUpstreamChannelRequires2FA
	}

	cookieHeader, expiresAt := extractNewAPISessionCookies(respHeaders, c.clock())
	if cookieHeader == "" {
		return nil, errors.New("new-api login did not return a session cookie")
	}
	return &UpstreamChannelSession{
		AccessToken: cookieHeader,
		ExpiresAt:   expiresAt,
		UserID:      user.ID,
		AuthKind:    newAPIAuthKindCookie,
	}, nil
}

func extractNewAPISessionCookies(headers http.Header, now time.Time) (string, time.Time) {
	if headers == nil {
		return "", time.Time{}
	}
	resp := &http.Response{Header: headers}
	cookies := resp.Cookies()
	if len(cookies) == 0 {
		return "", time.Time{}
	}
	pairs := make([]string, 0, len(cookies))
	var earliestExpiry time.Time
	for _, ck := range cookies {
		name := strings.TrimSpace(ck.Name)
		val := strings.TrimSpace(ck.Value)
		if name == "" || val == "" || ck.MaxAge < 0 {
			continue
		}
		pairs = append(pairs, name+"="+val)
		var exp time.Time
		if ck.MaxAge > 0 {
			exp = now.Add(time.Duration(ck.MaxAge) * time.Second)
		} else if !ck.Expires.IsZero() && ck.Expires.After(now) {
			exp = ck.Expires.UTC()
		}
		if !exp.IsZero() && (earliestExpiry.IsZero() || exp.Before(earliestExpiry)) {
			earliestExpiry = exp
		}
	}
	if len(pairs) == 0 {
		return "", time.Time{}
	}
	if earliestExpiry.IsZero() {
		earliestExpiry = now.Add(newAPIDefaultCookieTTL)
	}
	return strings.Join(pairs, "; "), earliestExpiry
}

// NewAPISelf fetches the authenticated user's profile & balance from GET /api/user/self.
func (c *UpstreamChannelClient) NewAPISelf(
	ctx context.Context,
	siteURL, proxyURL string,
	session *UpstreamChannelSession,
) (*NewAPIUserProfile, error) {
	body, _, err := c.doNewAPI(ctx, siteURL, proxyURL, http.MethodGet, "/api/user/self", session, nil)
	if err != nil {
		return nil, err
	}
	var raw struct {
		ID           int64  `json:"id"`
		Username     string `json:"username"`
		DisplayName  string `json:"display_name"`
		Group        string `json:"group"`
		Quota        int64  `json:"quota"`
		UsedQuota    int64  `json:"used_quota"`
		RequestCount int64  `json:"request_count"`
	}
	if err := decodeNewAPIJSON(body, &raw); err != nil {
		return nil, err
	}
	quotaPerUnit := defaultNewAPIQuotaPerUnit
	displayInCurrency := true
	systemName := ""
	if status, statusErr := c.NewAPIStatus(ctx, siteURL, proxyURL); statusErr == nil && status != nil {
		quotaPerUnit = status.QuotaPerUnit
		displayInCurrency = status.DisplayInCurrency
		systemName = status.SystemName
	}
	return &NewAPIUserProfile{
		ID:                raw.ID,
		Username:          strings.TrimSpace(raw.Username),
		DisplayName:       strings.TrimSpace(raw.DisplayName),
		Group:             strings.TrimSpace(raw.Group),
		Quota:             raw.Quota,
		UsedQuota:         raw.UsedQuota,
		QuotaPerUnit:      quotaPerUnit,
		BalanceUSD:        roundNewAPIUSD(float64(raw.Quota) / quotaPerUnit),
		UsedUSD:           roundNewAPIUSD(float64(raw.UsedQuota) / quotaPerUnit),
		RequestCount:      raw.RequestCount,
		DisplayInCurrency: displayInCurrency,
		SystemName:        systemName,
	}, nil
}

// NewAPIAnnouncements fetches site notices from GET /api/notice and GET /api/status.
func (c *UpstreamChannelClient) NewAPIAnnouncements(
	ctx context.Context,
	siteURL, proxyURL string,
	session *UpstreamChannelSession,
) ([]UpstreamAnnouncement, error) {
	var (
		noticeText string
		noticeErr  error
		statusInfo *NewAPISiteStatus
		statusErr  error
	)

	// /api/notice is public on standard New API; retry with session only on 401/403.
	authNoticeAttempted := false
	noticeBody, _, err := c.doNewAPI(ctx, siteURL, proxyURL, http.MethodGet, "/api/notice", nil, nil)
	if err != nil && session != nil && (upstreamHTTPStatus(err) == http.StatusUnauthorized || upstreamHTTPStatus(err) == http.StatusForbidden) {
		authNoticeAttempted = true
		noticeBody, _, err = c.doNewAPI(ctx, siteURL, proxyURL, http.MethodGet, "/api/notice", session, nil)
	}
	if err != nil {
		noticeErr = err
	} else {
		var text string
		if decodeErr := decodeNewAPIJSON(noticeBody, &text); decodeErr == nil {
			noticeText = strings.TrimSpace(text)
		} else {
			noticeErr = decodeErr
		}
	}

	// Preserve authenticated 401 failures from protected /api/notice so callers
	// can refresh an expired cookie session instead of silently succeeding on /api/status.
	if authNoticeAttempted && noticeErr != nil && upstreamHTTPStatus(noticeErr) == http.StatusUnauthorized {
		return nil, noticeErr
	}

	statusInfo, statusErr = c.NewAPIStatus(ctx, siteURL, proxyURL)
	if noticeErr != nil && statusErr != nil {
		return nil, noticeErr
	}

	systemName := ""
	if statusInfo != nil {
		systemName = statusInfo.SystemName
		if noticeText == "" && statusInfo.Notice != "" {
			noticeText = statusInfo.Notice
		}
	}

	out := make([]UpstreamAnnouncement, 0, 4)
	seenContent := make(map[string]struct{}, 4)

	if noticeText != "" {
		title := "站点公告"
		if systemName != "" {
			title = systemName + " 公告"
		}
		seenContent[noticeText] = struct{}{}
		out = append(out, UpstreamAnnouncement{
			SourceKey:  UpstreamAnnouncementKey("newapi:notice", noticeText, "", ""),
			Title:      title,
			Content:    noticeText,
			NotifyMode: "notice",
		})
	}

	if statusInfo != nil {
		for _, item := range statusInfo.Announcements {
			content := strings.TrimSpace(item.Content)
			if content == "" {
				continue
			}
			if _, dup := seenContent[content]; dup {
				continue
			}
			seenContent[content] = struct{}{}
			title := newAPIAnnouncementTitle(systemName, item)
			out = append(out, UpstreamAnnouncement{
				SourceKey:   UpstreamAnnouncementKey("newapi:status", content, item.PublishDate, ""),
				Title:       title,
				Content:     content,
				NotifyMode:  strings.TrimSpace(item.Type),
				PublishedAt: parseUpstreamChannelTime(item.PublishDate),
			})
		}
	}

	sort.Slice(out, func(i, j int) bool {
		left, right := out[i].PublishedAt, out[j].PublishedAt
		if left == nil {
			return false
		}
		if right == nil {
			return true
		}
		return left.After(*right)
	})
	return out, nil
}

func newAPIAnnouncementTitle(systemName string, item newAPIStatusAnnouncement) string {
	if extra := strings.TrimSpace(item.Extra); extra != "" && len([]rune(extra)) <= 60 {
		return extra
	}
	firstLine := strings.TrimSpace(strings.Split(strings.ReplaceAll(item.Content, "\r\n", "\n"), "\n")[0])
	firstLine = strings.TrimLeft(firstLine, "#*- ")
	if firstLine != "" && len([]rune(firstLine)) <= 60 {
		return firstLine
	}
	if systemName != "" {
		return systemName + " 公告"
	}
	return "站点公告"
}

// NewAPIAPIKeyGroups fetches usable user groups from GET /api/user/self/groups.
// Older New API / One API forks without this endpoint return 404; degrade cleanly to an empty list.
func (c *UpstreamChannelClient) NewAPIAPIKeyGroups(
	ctx context.Context,
	siteURL, proxyURL string,
	session *UpstreamChannelSession,
) ([]UpstreamAPIKeyGroup, error) {
	body, _, err := c.doNewAPI(ctx, siteURL, proxyURL, http.MethodGet, "/api/user/self/groups", session, nil)
	if err != nil {
		code := upstreamHTTPStatus(err)
		if code == http.StatusNotFound || code == http.StatusMethodNotAllowed {
			return []UpstreamAPIKeyGroup{}, nil
		}
		return nil, err
	}
	var raw json.RawMessage
	if err := decodeNewAPIJSON(body, &raw); err != nil {
		return nil, err
	}
	if len(raw) == 0 || string(raw) == "null" {
		return []UpstreamAPIKeyGroup{}, nil
	}

	var groups []UpstreamAPIKeyGroup
	// Shape 1: {"default": {"desc": "默认分组", "ratio": 1}, ...}
	var objMap map[string]struct {
		Desc  string  `json:"desc"`
		Ratio float64 `json:"ratio"`
	}
	if err := json.Unmarshal(raw, &objMap); err == nil && len(objMap) > 0 {
		for name, meta := range objMap {
			trimmed := strings.TrimSpace(name)
			if trimmed == "" {
				continue
			}
			groups = append(groups, UpstreamAPIKeyGroup{
				Name:        trimmed,
				Description: strings.TrimSpace(meta.Desc),
				Ratio:       meta.Ratio,
			})
		}
	} else {
		// Shape 2: {"default": "默认分组", ...}
		var strMap map[string]string
		if err := json.Unmarshal(raw, &strMap); err == nil && len(strMap) > 0 {
			for name, desc := range strMap {
				trimmed := strings.TrimSpace(name)
				if trimmed == "" {
					continue
				}
				groups = append(groups, UpstreamAPIKeyGroup{
					Name:        trimmed,
					Description: strings.TrimSpace(desc),
					Ratio:       1,
				})
			}
		} else {
			// Shape 3: [{"name": "default", "desc": "...", "ratio": 1}]
			var list []struct {
				ID    int64   `json:"id"`
				Name  string  `json:"name"`
				Desc  string  `json:"desc"`
				Ratio float64 `json:"ratio"`
			}
			if err := json.Unmarshal(raw, &list); err == nil {
				for _, item := range list {
					trimmed := strings.TrimSpace(item.Name)
					if trimmed == "" {
						continue
					}
					groups = append(groups, UpstreamAPIKeyGroup{
						ID:          item.ID,
						Name:        trimmed,
						Description: strings.TrimSpace(item.Desc),
						Ratio:       item.Ratio,
					})
				}
			}
		}
	}

	sort.Slice(groups, func(i, j int) bool {
		if groups[i].Name == "default" {
			return true
		}
		if groups[j].Name == "default" {
			return false
		}
		return groups[i].Name < groups[j].Name
	})
	for i := range groups {
		if groups[i].ID <= 0 {
			groups[i].ID = int64(i + 1)
		}
	}
	return groups, nil
}

type newAPITokenWire struct {
	ID                 int64   `json:"id"`
	UserID             int64   `json:"user_id"`
	Key                string  `json:"key"`
	Status             int     `json:"status"`
	Name               string  `json:"name"`
	CreatedTime        int64   `json:"created_time"`
	AccessedTime       int64   `json:"accessed_time"`
	ExpiredTime        int64   `json:"expired_time"`
	RemainQuota        int64   `json:"remain_quota"`
	UnlimitedQuota     bool    `json:"unlimited_quota"`
	UsedQuota          int64   `json:"used_quota"`
	ModelLimitsEnabled bool    `json:"model_limits_enabled"`
	ModelLimits        string  `json:"model_limits"`
	AllowIPs           *string `json:"allow_ips"`
	Group              string  `json:"group"`
}

func decodeNewAPIToken(raw newAPITokenWire, quotaPerUnit float64) UpstreamAPIKey {
	ratio := normalizeNewAPIQuotaPerUnit(quotaPerUnit)
	usedUSD := roundNewAPIUSD(float64(raw.UsedQuota) / ratio)
	remainUSD := roundNewAPIUSD(float64(raw.RemainQuota) / ratio)
	if remainUSD < 0 {
		remainUSD = 0
	}
	totalUSD := 0.0
	var remainPtr *float64
	if !raw.UnlimitedQuota {
		totalUSD = roundNewAPIUSD(usedUSD + remainUSD)
		r := remainUSD
		remainPtr = &r
	}

	var expiresAt, createdAt, lastUsedAt *time.Time
	if raw.ExpiredTime > 0 {
		t := time.Unix(raw.ExpiredTime, 0).UTC()
		expiresAt = &t
	}
	if raw.CreatedTime > 0 {
		t := time.Unix(raw.CreatedTime, 0).UTC()
		createdAt = &t
	}
	if raw.AccessedTime > 0 {
		t := time.Unix(raw.AccessedTime, 0).UTC()
		lastUsedAt = &t
	}

	allowIPs := []string{}
	if raw.AllowIPs != nil && strings.TrimSpace(*raw.AllowIPs) != "" {
		normalized := strings.ReplaceAll(*raw.AllowIPs, "\r\n", "\n")
		normalized = strings.ReplaceAll(normalized, "\n", ",")
		allowIPs = safeUpstreamStrings(strings.Split(normalized, ","))
	}

	fullKey := ""
	if !isMaskedNewAPIToken(raw.Key) {
		fullKey = ensureNewAPITokenPrefix(raw.Key)
	}

	return UpstreamAPIKey{
		ID:             raw.ID,
		Key:            fullKey,
		KeyMasked:      maskNewAPIToken(raw.Key),
		Name:           strings.TrimSpace(raw.Name),
		Status:         normalizeNewAPITokenStatus(raw.Status),
		GroupName:      strings.TrimSpace(raw.Group),
		Quota:          totalUSD,
		QuotaUsed:      usedUSD,
		RemainQuota:    remainPtr,
		UnlimitedQuota: raw.UnlimitedQuota,
		ExpiresAt:      expiresAt,
		CreatedAt:      createdAt,
		LastUsedAt:     lastUsedAt,
		IPWhitelist:    allowIPs,
		IPBlacklist:    []string{},
	}
}

func decodeNewAPITokenListData(body []byte) ([]newAPITokenWire, int64, bool, error) {
	var raw json.RawMessage
	if err := decodeNewAPIJSON(body, &raw); err != nil {
		return nil, 0, false, err
	}
	if len(raw) == 0 || string(bytesTrimSpace(raw)) == "null" {
		return []newAPITokenWire{}, 0, false, nil
	}
	// Shape 1: direct array (classic One API / New API)
	var list []newAPITokenWire
	if err := json.Unmarshal(raw, &list); err == nil {
		return list, int64(len(list)), false, nil
	}
	// Shape 2: paginated object {"items": [...], "total": N}
	var paged struct {
		Items []newAPITokenWire `json:"items"`
		Total int64             `json:"total"`
	}
	if err := json.Unmarshal(raw, &paged); err == nil {
		total := paged.Total
		if total < int64(len(paged.Items)) {
			total = int64(len(paged.Items))
		}
		return paged.Items, total, true, nil
	}
	return nil, 0, false, errors.New("new-api token list decode failed")
}

func (c *UpstreamChannelClient) fetchAllNewAPITokens(
	ctx context.Context,
	siteURL, proxyURL string,
	session *UpstreamChannelSession,
) ([]newAPITokenWire, error) {
	collected := make([]newAPITokenWire, 0, newAPITokenListPageSize)
	seen := make(map[int64]struct{}, newAPITokenListPageSize)
	for p := 0; p < newAPITokenMaxScanPages; p++ {
		body, _, err := c.doNewAPI(ctx, siteURL, proxyURL, http.MethodGet,
			fmt.Sprintf("/api/token/?p=%d&size=%d", p, newAPITokenListPageSize), session, nil)
		if err != nil {
			return nil, err
		}
		batch, upstreamTotal, hasTotal, err := decodeNewAPITokenListData(body)
		if err != nil {
			return nil, err
		}
		if len(batch) == 0 {
			break
		}
		added := 0
		for _, item := range batch {
			if item.ID > 0 {
				if _, dup := seen[item.ID]; dup {
					continue
				}
				seen[item.ID] = struct{}{}
			}
			collected = append(collected, item)
			added++
		}
		if added == 0 {
			break
		}
		if hasTotal && int64(len(collected)) >= upstreamTotal {
			break
		}
		if len(batch) < newAPITokenListPageSize {
			break
		}
	}
	return collected, nil
}

// NewAPIListAPIKeys lists New API tokens via GET /api/token/?p=<page-1>&size=<pageSize>.
// Unfiltered calls use upstream server-side pagination; filtered calls scan upstream
// pages (bounded) so tokens beyond page 1 remain searchable and reachable.
func (c *UpstreamChannelClient) NewAPIListAPIKeys(
	ctx context.Context,
	siteURL, proxyURL string,
	session *UpstreamChannelSession,
	query UpstreamAPIKeyQuery,
) (*UpstreamAPIKeyPage, error) {
	page := query.Page
	if page < 1 {
		page = 1
	}
	pageSize := query.PageSize
	if pageSize < 1 {
		pageSize = 20
	}
	if pageSize > 200 {
		pageSize = 200
	}

	searchLower := strings.ToLower(strings.TrimSpace(query.Search))
	statusFilter := strings.ToLower(strings.TrimSpace(query.Status))
	if statusFilter == "inactive" {
		statusFilter = "disabled"
	}
	groupFilter := strings.ToLower(strings.TrimSpace(query.GroupID))
	hasFilters := searchLower != "" || statusFilter != "" || groupFilter != ""

	quotaPerUnit := defaultNewAPIQuotaPerUnit
	if status, statusErr := c.NewAPIStatus(ctx, siteURL, proxyURL); statusErr == nil && status != nil {
		quotaPerUnit = status.QuotaPerUnit
	}

	if !hasFilters {
		body, _, err := c.doNewAPI(ctx, siteURL, proxyURL, http.MethodGet,
			fmt.Sprintf("/api/token/?p=%d&size=%d", page-1, pageSize), session, nil)
		if err != nil {
			return nil, err
		}
		rawTokens, upstreamTotal, hasTotal, err := decodeNewAPITokenListData(body)
		if err != nil {
			return nil, err
		}
		items := make([]UpstreamAPIKey, 0, len(rawTokens))
		for _, raw := range rawTokens {
			items = append(items, decodeNewAPIToken(raw, quotaPerUnit))
		}
		if hasTotal {
			pages := 0
			if pageSize > 0 && upstreamTotal > 0 {
				pages = int((upstreamTotal + int64(pageSize) - 1) / int64(pageSize))
			}
			return &UpstreamAPIKeyPage{
				Items:    items,
				Total:    upstreamTotal,
				Page:     page,
				PageSize: pageSize,
				Pages:    pages,
			}, nil
		}
		// Classic array response without total: if the server ignored size and returned
		// more than one page, slice locally; otherwise report offset-aware total.
		if len(items) > pageSize {
			total := int64(len(items))
			pages := int((total + int64(pageSize) - 1) / int64(pageSize))
			start := (page - 1) * pageSize
			if start > len(items) {
				start = len(items)
			}
			end := start + pageSize
			if end > len(items) {
				end = len(items)
			}
			return &UpstreamAPIKeyPage{
				Items:    items[start:end],
				Total:    total,
				Page:     page,
				PageSize: pageSize,
				Pages:    pages,
			}, nil
		}
		total := int64((page-1)*pageSize + len(items))
		pages := page
		if len(items) == 0 && page > 1 {
			pages = page - 1
		} else if len(items) == pageSize {
			// Another upstream page may exist when the full page was returned.
			pages = page + 1
		}
		return &UpstreamAPIKeyPage{
			Items:    items,
			Total:    total,
			Page:     page,
			PageSize: pageSize,
			Pages:    pages,
		}, nil
	}

	rawTokens, err := c.fetchAllNewAPITokens(ctx, siteURL, proxyURL, session)
	if err != nil {
		return nil, err
	}

	filtered := make([]UpstreamAPIKey, 0, len(rawTokens))
	for _, raw := range rawTokens {
		decoded := decodeNewAPIToken(raw, quotaPerUnit)
		if statusFilter != "" && decoded.Status != statusFilter {
			continue
		}
		if groupFilter != "" && strings.ToLower(decoded.GroupName) != groupFilter {
			continue
		}
		if searchLower != "" {
			if !strings.Contains(strings.ToLower(decoded.Name), searchLower) &&
				!strings.Contains(strings.ToLower(decoded.KeyMasked), searchLower) &&
				!strings.Contains(strings.ToLower(decoded.GroupName), searchLower) {
				continue
			}
		}
		filtered = append(filtered, decoded)
	}

	total := int64(len(filtered))
	pages := 0
	if pageSize > 0 {
		pages = int((total + int64(pageSize) - 1) / int64(pageSize))
	}
	start := (page - 1) * pageSize
	if start > len(filtered) {
		start = len(filtered)
	}
	end := start + pageSize
	if end > len(filtered) {
		end = len(filtered)
	}
	return &UpstreamAPIKeyPage{
		Items:    filtered[start:end],
		Total:    total,
		Page:     page,
		PageSize: pageSize,
		Pages:    pages,
	}, nil
}

// NewAPICreateAPIKey creates a token via POST /api/token/.
func (c *UpstreamChannelClient) NewAPICreateAPIKey(
	ctx context.Context,
	siteURL, proxyURL string,
	session *UpstreamChannelSession,
	req UpstreamAPIKeyCreateRequest,
) (*UpstreamAPIKey, error) {
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return nil, errors.New("api key name is required")
	}
	quotaPerUnit := defaultNewAPIQuotaPerUnit
	if status, statusErr := c.NewAPIStatus(ctx, siteURL, proxyURL); statusErr == nil && status != nil {
		quotaPerUnit = status.QuotaPerUnit
	}

	unlimited := true
	var remainQuota int64
	if req.UnlimitedQuota != nil {
		unlimited = *req.UnlimitedQuota
		if !unlimited && req.Quota != nil && *req.Quota > 0 {
			remainQuota = int64(math.Round(*req.Quota * quotaPerUnit))
		}
	} else if req.Quota != nil && *req.Quota > 0 {
		unlimited = false
		remainQuota = int64(math.Round(*req.Quota * quotaPerUnit))
	}

	expiredTime := int64(-1)
	if req.ExpiresInDays != nil && *req.ExpiresInDays > 0 {
		expiredTime = c.clock().Add(time.Duration(*req.ExpiresInDays) * 24 * time.Hour).Unix()
	}

	payload := map[string]any{
		"name":                 name,
		"remain_quota":         remainQuota,
		"expired_time":         expiredTime,
		"unlimited_quota":      unlimited,
		"model_limits_enabled": false,
		"model_limits":         "",
		"allow_ips":            strings.Join(safeUpstreamStrings(req.IPWhitelist), "\n"),
		"group":                strings.TrimSpace(req.GroupName),
	}

	body, _, err := c.doNewAPI(ctx, siteURL, proxyURL, http.MethodPost, "/api/token/", session, payload)
	if err != nil {
		return nil, err
	}
	var created newAPITokenWire
	if err := decodeNewAPIJSON(body, &created); err != nil {
		return nil, err
	}
	if created.ID > 0 {
		decoded := decodeNewAPIToken(created, quotaPerUnit)
		return &decoded, nil
	}

	// Standard New API POST /api/token/ returns {"success":true,"message":""} without data.
	// Do not guess an ID by scanning token names, which can race with concurrent creates.
	out := &UpstreamAPIKey{
		Name:           name,
		Status:         "active",
		GroupName:      strings.TrimSpace(req.GroupName),
		UnlimitedQuota: unlimited,
		IPWhitelist:    safeUpstreamStrings(req.IPWhitelist),
		IPBlacklist:    []string{},
	}
	if !unlimited {
		r := roundNewAPIUSD(float64(remainQuota) / quotaPerUnit)
		out.RemainQuota = &r
		out.Quota = r
	}
	return out, nil
}

func (c *UpstreamChannelClient) fetchNewAPITokenByID(
	ctx context.Context,
	siteURL, proxyURL string,
	session *UpstreamChannelSession,
	id int64,
) (*newAPITokenWire, error) {
	body, _, err := c.doNewAPI(ctx, siteURL, proxyURL, http.MethodGet, "/api/token/"+strconv.FormatInt(id, 10), session, nil)
	if err == nil {
		var raw newAPITokenWire
		if decErr := decodeNewAPIJSON(body, &raw); decErr == nil && raw.ID > 0 {
			return &raw, nil
		}
	}
	// Fallback: scan token list pages when GET /api/token/:id is unavailable.
	items, listErr := c.fetchAllNewAPITokens(ctx, siteURL, proxyURL, session)
	if listErr != nil {
		if err != nil {
			return nil, err
		}
		return nil, listErr
	}
	for i := range items {
		if items[i].ID == id {
			found := items[i]
			return &found, nil
		}
	}
	return nil, errors.New("upstream api key not found")
}

// NewAPIUpdateAPIKey updates or toggles a New API token via PUT /api/token/.
func (c *UpstreamChannelClient) NewAPIUpdateAPIKey(
	ctx context.Context,
	siteURL, proxyURL string,
	session *UpstreamChannelSession,
	id int64,
	req UpstreamAPIKeyUpdateRequest,
) (*UpstreamAPIKey, error) {
	if id <= 0 {
		return nil, errors.New("api key id is invalid")
	}

	var (
		hasStatus  bool
		statusCode int
	)
	if req.Status != nil {
		code, err := newAPITokenStatusCode(*req.Status)
		if err != nil {
			return nil, err
		}
		hasStatus = true
		statusCode = code
	}

	hasMetadataOrQuota := req.Name != nil ||
		req.GroupName != nil ||
		req.Quota != nil ||
		req.RemainQuota != nil ||
		req.UnlimitedQuota != nil ||
		req.ExpiresAt != nil ||
		req.IPWhitelist != nil

	quotaPerUnit := defaultNewAPIQuotaPerUnit
	if status, statusErr := c.NewAPIStatus(ctx, siteURL, proxyURL); statusErr == nil && status != nil {
		quotaPerUnit = status.QuotaPerUnit
	}

	if hasStatus && !hasMetadataOrQuota {
		body, _, err := c.doNewAPI(ctx, siteURL, proxyURL, http.MethodPut, "/api/token/?status_only=true", session, map[string]any{
			"id":     id,
			"status": statusCode,
		})
		if err != nil {
			return nil, err
		}
		var updated newAPITokenWire
		if err := decodeNewAPIJSON(body, &updated); err != nil {
			return nil, err
		}
		if updated.ID > 0 {
			decoded := decodeNewAPIToken(updated, quotaPerUnit)
			return &decoded, nil
		}
		return &UpstreamAPIKey{
			ID:          id,
			Status:      normalizeNewAPITokenStatus(statusCode),
			IPWhitelist: []string{},
			IPBlacklist: []string{},
		}, nil
	}

	if !hasMetadataOrQuota {
		return nil, errors.New("no fields to update")
	}

	if req.RemainQuota != nil && *req.RemainQuota < 0 {
		return nil, errors.New("remain_quota must be non-negative")
	}
	if req.Quota != nil && *req.Quota < 0 {
		return nil, errors.New("quota must be non-negative")
	}

	// When disabling along with metadata edits, disable first via ?status_only=true
	// so live traffic stops consuming quota before we read remain_quota for PUT /api/token/.
	disabledFirst := false
	if hasStatus && statusCode == 2 {
		body, _, err := c.doNewAPI(ctx, siteURL, proxyURL, http.MethodPut, "/api/token/?status_only=true", session, map[string]any{
			"id":     id,
			"status": statusCode,
		})
		if err != nil {
			return nil, err
		}
		if err := decodeNewAPIJSON(body, nil); err != nil {
			return nil, err
		}
		disabledFirst = true
	}

	existing, err := c.fetchNewAPITokenByID(ctx, siteURL, proxyURL, session, id)
	if err != nil {
		if disabledFirst {
			return nil, fmt.Errorf("key status disabled, but failed to load key for metadata update: %w", err)
		}
		return nil, err
	}

	explicitQuota := req.RemainQuota != nil || req.Quota != nil || req.UnlimitedQuota != nil
	// New API PUT /api/token/ unconditionally overwrites remain_quota with no CAS or
	// partial-update API; refuse metadata-only read-merge-write on an active finite key
	// so concurrent usage cannot be overwritten with a stale remain_quota snapshot.
	if !explicitQuota && !disabledFirst && existing.Status == 1 && !existing.UnlimitedQuota {
		return nil, errInvalidUpstreamChannel("cannot safely edit metadata on an active finite-quota New API key without risking quota overwrite; disable the key first or explicitly set remain_quota")
	}

	merged := *existing
	merged.ID = id
	if disabledFirst {
		merged.Status = 2
	}
	if req.Name != nil {
		trimmed := strings.TrimSpace(*req.Name)
		if trimmed == "" {
			return nil, errors.New("api key name is required")
		}
		merged.Name = trimmed
	}
	if req.GroupName != nil {
		merged.Group = strings.TrimSpace(*req.GroupName)
	}
	if req.UnlimitedQuota != nil {
		merged.UnlimitedQuota = *req.UnlimitedQuota
		if merged.UnlimitedQuota {
			merged.RemainQuota = 0
		}
	}
	if req.RemainQuota != nil {
		if req.UnlimitedQuota == nil && *req.RemainQuota > 0 {
			merged.UnlimitedQuota = false
		}
		if !merged.UnlimitedQuota {
			merged.RemainQuota = int64(math.Round(*req.RemainQuota * quotaPerUnit))
		}
	} else if req.Quota != nil {
		if req.UnlimitedQuota == nil && *req.Quota > 0 {
			merged.UnlimitedQuota = false
		}
		if !merged.UnlimitedQuota {
			// Preserve used quota if total quota exceeds used quota; otherwise treat as remaining USD.
			usedUSD := float64(merged.UsedQuota) / quotaPerUnit
			remainUSD := *req.Quota
			if usedUSD > 0 && *req.Quota >= usedUSD {
				remainUSD = *req.Quota - usedUSD
			}
			if remainUSD < 0 {
				remainUSD = 0
			}
			merged.RemainQuota = int64(math.Round(remainUSD * quotaPerUnit))
		}
	}
	if req.ExpiresAt != nil {
		rawExp := strings.TrimSpace(*req.ExpiresAt)
		if rawExp == "" {
			merged.ExpiredTime = -1
		} else {
			parsed := parseUpstreamChannelTime(rawExp)
			if parsed == nil {
				return nil, errors.New("invalid expires_at timestamp")
			}
			merged.ExpiredTime = parsed.Unix()
		}
	}
	allowIPs := ""
	if merged.AllowIPs != nil {
		allowIPs = *merged.AllowIPs
	}
	if req.IPWhitelist != nil {
		allowIPs = strings.Join(safeUpstreamStrings(*req.IPWhitelist), "\n")
	}

	payload := map[string]any{
		"id":                   merged.ID,
		"name":                 merged.Name,
		"status":               merged.Status,
		"remain_quota":         merged.RemainQuota,
		"expired_time":         merged.ExpiredTime,
		"unlimited_quota":      merged.UnlimitedQuota,
		"model_limits_enabled": merged.ModelLimitsEnabled,
		"model_limits":         merged.ModelLimits,
		"allow_ips":            allowIPs,
		"group":                merged.Group,
	}
	body, _, err := c.doNewAPI(ctx, siteURL, proxyURL, http.MethodPut, "/api/token/", session, payload)
	if err != nil {
		if disabledFirst {
			return nil, fmt.Errorf("key status disabled, but metadata update failed: %w", err)
		}
		return nil, err
	}
	var updated newAPITokenWire
	if err := decodeNewAPIJSON(body, &updated); err != nil {
		if disabledFirst {
			return nil, fmt.Errorf("key status disabled, but metadata response decode failed: %w", err)
		}
		return nil, err
	}

	// Regular PUT /api/token/ on New API v0.9+ ignores status changes unless ?status_only=true is called.
	if hasStatus && !disabledFirst && statusCode != existing.Status {
		statusBody, _, statusErr := c.doNewAPI(ctx, siteURL, proxyURL, http.MethodPut, "/api/token/?status_only=true", session, map[string]any{
			"id":     id,
			"status": statusCode,
		})
		if statusErr != nil {
			return nil, fmt.Errorf("key metadata updated, but status change failed: %w", statusErr)
		}
		var statusUpdated newAPITokenWire
		if decErr := decodeNewAPIJSON(statusBody, &statusUpdated); decErr != nil {
			return nil, fmt.Errorf("key metadata updated, but status response decode failed: %w", decErr)
		}
		if statusUpdated.ID > 0 {
			updated = statusUpdated
		} else {
			merged.Status = statusCode
			if updated.ID > 0 {
				updated.Status = statusCode
			}
		}
	}

	if updated.ID > 0 {
		decoded := decodeNewAPIToken(updated, quotaPerUnit)
		return &decoded, nil
	}
	merged.AllowIPs = &allowIPs
	decoded := decodeNewAPIToken(merged, quotaPerUnit)
	return &decoded, nil
}

// NewAPIDeleteAPIKey removes a New API token via DELETE /api/token/:id.
func (c *UpstreamChannelClient) NewAPIDeleteAPIKey(
	ctx context.Context,
	siteURL, proxyURL string,
	session *UpstreamChannelSession,
	id int64,
) error {
	if id <= 0 {
		return errors.New("api key id is invalid")
	}
	body, _, err := c.doNewAPI(ctx, siteURL, proxyURL, http.MethodDelete, "/api/token/"+strconv.FormatInt(id, 10), session, nil)
	if err != nil {
		return err
	}
	return decodeNewAPIJSON(body, nil)
}

func extractNewAPIKeyString(body []byte) string {
	var raw json.RawMessage
	if err := decodeNewAPIJSON(body, &raw); err != nil || len(raw) == 0 || string(raw) == "null" {
		return ""
	}
	var obj struct {
		Key string `json:"key"`
	}
	if err := json.Unmarshal(raw, &obj); err == nil && strings.TrimSpace(obj.Key) != "" {
		return strings.TrimSpace(obj.Key)
	}
	var plain string
	if err := json.Unmarshal(raw, &plain); err == nil && strings.TrimSpace(plain) != "" {
		return strings.TrimSpace(plain)
	}
	return ""
}

// NewAPIRevealAPIKey retrieves the full sk-prefixed token value for one New API token.
func (c *UpstreamChannelClient) NewAPIRevealAPIKey(
	ctx context.Context,
	siteURL, proxyURL string,
	session *UpstreamChannelSession,
	id int64,
) (string, error) {
	if id <= 0 {
		return "", errors.New("api key id is invalid")
	}
	idStr := strconv.FormatInt(id, 10)
	var authErr error
	recordAuthErr := func(err error) {
		if err != nil {
			code := upstreamHTTPStatus(err)
			if code == http.StatusUnauthorized || code == http.StatusForbidden {
				authErr = err
			}
		}
	}

	// 1. Standard GET /api/token/:id
	if body, _, err := c.doNewAPI(ctx, siteURL, proxyURL, http.MethodGet, "/api/token/"+idStr, session, nil); err == nil {
		if key := extractNewAPIKeyString(body); !isMaskedNewAPIToken(key) {
			return ensureNewAPITokenPrefix(key), nil
		}
	} else {
		recordAuthErr(err)
	}

	// 2. Newer New API POST /api/token/:id/key reveal endpoint
	if body, _, err := c.doNewAPI(ctx, siteURL, proxyURL, http.MethodPost, "/api/token/"+idStr+"/key", session, nil); err == nil {
		if key := extractNewAPIKeyString(body); !isMaskedNewAPIToken(key) {
			return ensureNewAPITokenPrefix(key), nil
		}
	} else {
		recordAuthErr(err)
	}

	// 3. Fallback: token list when keys are unmasked in /api/token/
	if items, err := c.fetchAllNewAPITokens(ctx, siteURL, proxyURL, session); err == nil {
		for _, item := range items {
			if item.ID == id && !isMaskedNewAPIToken(item.Key) {
				return ensureNewAPITokenPrefix(item.Key), nil
			}
		}
	} else {
		recordAuthErr(err)
	}

	if authErr != nil {
		return "", authErr
	}
	return "", errors.New("upstream did not return a full api key")
}

// NewAPIRedeem applies a redemption code via POST /api/user/topup.
func (c *UpstreamChannelClient) NewAPIRedeem(
	ctx context.Context,
	siteURL, proxyURL string,
	session *UpstreamChannelSession,
	code string,
) (*UpstreamRedeemResult, error) {
	trimmed := strings.TrimSpace(code)
	if trimmed == "" {
		return nil, errors.New("redeem code is required")
	}
	body, _, err := c.doNewAPI(ctx, siteURL, proxyURL, http.MethodPost, "/api/user/topup", session, map[string]string{
		"key": trimmed,
	})
	if err != nil {
		return nil, err
	}
	var env newAPIEnvelope
	if err := json.Unmarshal(bytesTrimSpace(body), &env); err != nil {
		return nil, fmt.Errorf("upstream redeem response unreadable (refresh channel balance before retrying): %w", err)
	}
	if env.Success == nil {
		return nil, errors.New("upstream redeem response missing success status (refresh channel balance before retrying)")
	}
	if !*env.Success {
		msg := strings.TrimSpace(env.Message)
		if msg == "" {
			msg = "new-api redeem rejected"
		}
		return nil, errors.New(truncateUpstreamChannelText(msg))
	}

	var rawQuota float64
	dataBytes := bytesTrimSpace(env.Data)
	if len(dataBytes) == 0 || string(dataBytes) == "null" {
		return nil, errors.New("upstream redeem succeeded without a credited amount; refresh channel balance before retrying")
	}
	if err := json.Unmarshal(dataBytes, &rawQuota); err != nil || math.IsNaN(rawQuota) || math.IsInf(rawQuota, 0) || rawQuota < 0 {
		return nil, errors.New("upstream redeem returned an invalid credited amount; refresh channel balance before retrying")
	}

	quotaPerUnit := defaultNewAPIQuotaPerUnit
	if status, statusErr := c.NewAPIStatus(ctx, siteURL, proxyURL); statusErr == nil && status != nil {
		quotaPerUnit = status.QuotaPerUnit
	}
	valueUSD := roundNewAPIUSD(rawQuota / quotaPerUnit)

	var newBalance *float64
	if self, selfErr := c.NewAPISelf(ctx, siteURL, proxyURL, session); selfErr == nil && self != nil {
		bal := self.BalanceUSD
		newBalance = &bal
	}
	msg := strings.TrimSpace(env.Message)
	if msg == "" {
		msg = "redeem succeeded"
	}
	return &UpstreamRedeemResult{
		Message:    msg,
		Type:       "balance",
		Value:      valueUSD,
		NewBalance: newBalance,
	}, nil
}
