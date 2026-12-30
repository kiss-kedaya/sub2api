package handler

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"html"
	"math"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/handler/dto"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/pkg/timezone"
	middleware2 "github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
	"golang.org/x/sync/singleflight"
)

const (
	defaultPublicSnapshotCacheTTL         = 30 * time.Second
	defaultPublicSnapshotCacheMaxEntries  = 512
	defaultPublicSnapshotBuildLoadTimeout = 10 * time.Second
)

// precompressedJSONSnapshot holds pre-serialized raw and gzip-compressed JSON
// representations of a response.Response{Code: 0, Message: "success", Data: ...}
// payload together with distinct representation-specific strong ETags (RFC 9110).
type precompressedJSONSnapshot struct {
	rawJSON  []byte
	gzipJSON []byte
	rawETag  string
	gzipETag string
}

func buildPrecompressedJSONSnapshot(data any) (*precompressedJSONSnapshot, error) {
	rawJSON, err := json.Marshal(response.Response{
		Code:    0,
		Message: "success",
		Data:    data,
	})
	if err != nil {
		return nil, err
	}
	rawETag, gzipETag := computeJSONRepresentationETags(rawJSON)

	var gzipBuf bytes.Buffer
	gz, err := gzip.NewWriterLevel(&gzipBuf, gzip.DefaultCompression)
	if err != nil {
		return nil, err
	}
	if _, err := gz.Write(rawJSON); err != nil {
		_ = gz.Close()
		return nil, err
	}
	if err := gz.Close(); err != nil {
		return nil, err
	}

	return &precompressedJSONSnapshot{
		rawJSON:  rawJSON,
		gzipJSON: gzipBuf.Bytes(),
		rawETag:  rawETag,
		gzipETag: gzipETag,
	}, nil
}

func computeJSONRepresentationETags(rawJSON []byte) (rawETag, gzipETag string) {
	sum := sha256.Sum256(rawJSON)
	hexDigest := hex.EncodeToString(sum[:16])
	return `"` + hexDigest + `"`, `"` + hexDigest + `-gzip"`
}

func requestHeaderValues(c *gin.Context, key string) []string {
	if c == nil || c.Request == nil {
		return nil
	}
	return c.Request.Header.Values(key)
}

func parseAcceptEncodingQValue(params string) (float64, bool) {
	if params == "" {
		return 1.0, true
	}
	q := 1.0
	for _, param := range strings.Split(params, ";") {
		param = strings.TrimSpace(param)
		if param == "" {
			continue
		}
		eq := strings.IndexByte(param, '=')
		if eq < 0 {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(param[:eq]), "q") {
			continue
		}
		parsed, err := strconv.ParseFloat(strings.TrimSpace(param[eq+1:]), 64)
		if err != nil || math.IsNaN(parsed) || math.IsInf(parsed, 0) || parsed < 0 || parsed > 1 {
			return 0, false
		}
		q = parsed
	}
	return q, true
}

// clientAcceptsGzip parses HTTP Accept-Encoding header lines per RFC 9110 and
// reports whether the client accepts gzip encoding. Explicit gzip/x-gzip rules
// take precedence over wildcard "*", and invalid q-values are rejected.
func clientAcceptsGzip(headerValues []string) bool {
	if len(headerValues) == 0 {
		return false
	}
	explicitFound := false
	explicitAccepted := false
	wildcardAccepted := false

	for _, header := range headerValues {
		for _, part := range strings.Split(header, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			coding := part
			params := ""
			if idx := strings.IndexByte(part, ';'); idx >= 0 {
				coding = strings.TrimSpace(part[:idx])
				params = part[idx+1:]
			}
			switch {
			case strings.EqualFold(coding, "gzip") || strings.EqualFold(coding, "x-gzip"):
				explicitFound = true
				if q, ok := parseAcceptEncodingQValue(params); ok && q > 0 {
					explicitAccepted = true
				}
			case coding == "*":
				if q, ok := parseAcceptEncodingQValue(params); ok && q > 0 {
					wildcardAccepted = true
				}
			}
		}
	}
	if explicitFound {
		return explicitAccepted
	}
	return wildcardAccepted
}

// ifNoneMatchMatches checks RFC 9110 weak ETag comparison across all
// If-None-Match header lines.
func ifNoneMatchMatches(headerValues []string, targetETag string) bool {
	targetETag = strings.TrimSpace(targetETag)
	if len(headerValues) == 0 || targetETag == "" {
		return false
	}
	target := stripWeakETagPrefix(targetETag)
	for _, header := range headerValues {
		header = strings.TrimSpace(header)
		if header == "" {
			continue
		}
		if header == "*" {
			return true
		}
		for _, candidate := range strings.Split(header, ",") {
			candidate = strings.TrimSpace(candidate)
			if candidate == "" {
				continue
			}
			if candidate == "*" || stripWeakETagPrefix(candidate) == target {
				return true
			}
		}
	}
	return false
}

func stripWeakETagPrefix(etag string) string {
	if strings.HasPrefix(etag, "W/") {
		return strings.TrimSpace(etag[2:])
	}
	return etag
}

func writePrecompressedJSONSnapshot(c *gin.Context, snap *precompressedJSONSnapshot) {
	useGzip := clientAcceptsGzip(requestHeaderValues(c, "Accept-Encoding")) && len(snap.gzipJSON) > 0
	etag := snap.rawETag
	if useGzip {
		etag = snap.gzipETag
	}
	c.Header("ETag", etag)
	if ifNoneMatchMatches(requestHeaderValues(c, "If-None-Match"), etag) {
		c.AbortWithStatus(http.StatusNotModified)
		return
	}
	if useGzip {
		c.Header("Content-Encoding", "gzip")
		c.Header("Content-Length", strconv.Itoa(len(snap.gzipJSON)))
		c.Data(http.StatusOK, "application/json; charset=utf-8", snap.gzipJSON)
		return
	}
	c.Header("Content-Length", strconv.Itoa(len(snap.rawJSON)))
	c.Data(http.StatusOK, "application/json; charset=utf-8", snap.rawJSON)
}

// writeDynamicJSONWithETagAndGzip marshals an uncached response once, checks
// If-None-Match before compressing, and gzips only on 200 OK when requested.
func writeDynamicJSONWithETagAndGzip(c *gin.Context, data any) {
	rawJSON, err := json.Marshal(response.Response{
		Code:    0,
		Message: "success",
		Data:    data,
	})
	if err != nil {
		response.InternalError(c, "Failed to serialize response")
		return
	}
	rawETag, gzipETag := computeJSONRepresentationETags(rawJSON)
	useGzip := clientAcceptsGzip(requestHeaderValues(c, "Accept-Encoding"))
	etag := rawETag
	if useGzip {
		etag = gzipETag
	}
	c.Header("ETag", etag)
	if ifNoneMatchMatches(requestHeaderValues(c, "If-None-Match"), etag) {
		c.AbortWithStatus(http.StatusNotModified)
		return
	}
	if useGzip {
		var gzipBuf bytes.Buffer
		gz, gzErr := gzip.NewWriterLevel(&gzipBuf, gzip.BestSpeed)
		if gzErr == nil {
			_, writeErr := gz.Write(rawJSON)
			closeErr := gz.Close()
			if writeErr == nil && closeErr == nil {
				compressed := gzipBuf.Bytes()
				c.Header("Content-Encoding", "gzip")
				c.Header("Content-Length", strconv.Itoa(len(compressed)))
				c.Data(http.StatusOK, "application/json; charset=utf-8", compressed)
				return
			}
		}
		// Gzip failed unexpectedly: restore uncompressed representation ETag before falling back.
		c.Header("ETag", rawETag)
	}
	c.Header("Content-Length", strconv.Itoa(len(rawJSON)))
	c.Data(http.StatusOK, "application/json; charset=utf-8", rawJSON)
}

type publicSettingsCacheKey struct {
	tenantKey                 string
	tenantDomain              string
	tenantSiteName            string
	tenantSiteSubtitle        string
	tenantLogoURL             string
	tenantContactURL          string
	tenantFooterText          string
	tenantInviteRebate        bool
	tenantUsageRanking        bool
	tenantAPIKeyPlatformOrder string
	tenantDefaultSmartRouting bool
	repoVersion               uint64
	injectionVersion          uint64
	subsiteSecToken           string
	handlerVersion            string
	codexClientVersion        string
	tzName                    string
	tzOffsetSec               int
}

type cachedPublicSettingsSnapshot struct {
	snap      *precompressedJSONSnapshot
	expiresAt time.Time
}

type publicSettingsBuildResult struct {
	snap     *precompressedJSONSnapshot
	degraded bool
}

// SettingHandler 公开设置处理器（无需认证）
type SettingHandler struct {
	settingService           *service.SettingService
	userService              *service.UserService
	notificationEmailService *service.NotificationEmailService
	version                  string

	publicCacheMu  sync.RWMutex
	publicCache    map[publicSettingsCacheKey]*cachedPublicSettingsSnapshot
	publicCacheSF  singleflight.Group
	publicCacheTTL time.Duration
	now            func() time.Time
}

// NewSettingHandler 创建公开设置处理器
func NewSettingHandler(settingService *service.SettingService, version string) *SettingHandler {
	return &SettingHandler{
		settingService: settingService,
		version:        version,
		publicCacheTTL: defaultPublicSnapshotCacheTTL,
	}
}

func (h *SettingHandler) clock() time.Time {
	if h != nil && h.now != nil {
		return h.now()
	}
	return time.Now()
}

func (h *SettingHandler) effectivePublicCacheTTL() time.Duration {
	if h == nil || h.publicCacheTTL < 0 {
		return 0
	}
	if h.publicCacheTTL == 0 {
		return defaultPublicSnapshotCacheTTL
	}
	return h.publicCacheTTL
}

func buildPublicSettingsCacheKey(
	ctx context.Context,
	repoVersion uint64,
	injectionVersion uint64,
	subsiteSecToken string,
	handlerVersion string,
	codexClientVersion string,
	now time.Time,
) publicSettingsCacheKey {
	_, tzOffsetSec := now.In(timezone.Location()).Zone()
	key := publicSettingsCacheKey{
		tenantKey:          "main",
		repoVersion:        repoVersion,
		injectionVersion:   injectionVersion,
		subsiteSecToken:    subsiteSecToken,
		handlerVersion:     handlerVersion,
		codexClientVersion: codexClientVersion,
		tzName:             timezone.Name(),
		tzOffsetSec:        tzOffsetSec,
	}
	if tenant, ok := service.SubsiteTenantFromContext(ctx); ok && tenant != nil && tenant.IsActive() {
		key.tenantKey = "subsite:" + strconv.FormatInt(tenant.ID, 10)
		key.tenantDomain = strings.TrimSpace(tenant.Domain)
		key.tenantSiteName = strings.TrimSpace(tenant.SiteName)
		key.tenantSiteSubtitle = strings.TrimSpace(tenant.SiteSubtitle)
		key.tenantLogoURL = strings.TrimSpace(tenant.LogoURL)
		key.tenantContactURL = tenant.ContactURL
		key.tenantFooterText = tenant.FooterText
		key.tenantInviteRebate = tenant.InviteRebateEnabled
		key.tenantUsageRanking = tenant.ShouldEnableUsageRankingPublic()
		key.tenantAPIKeyPlatformOrder = strings.Join(service.NormalizeSubsiteAPIKeyPlatformOrderForRead(tenant.APIKeyPlatformOrder), ",")
		key.tenantDefaultSmartRouting = tenant.DefaultSmartRoutingEnabled
	}
	return key
}

// buildUnambiguousFlightKey encodes string components with explicit byte-length
// prefixes so distinct composite cache keys can never collide in singleflight
// even when individual fields contain delimiter characters such as "|".
func buildUnambiguousFlightKey(parts ...string) string {
	var b strings.Builder
	for _, p := range parts {
		_, _ = b.WriteString(strconv.Itoa(len(p)))
		_ = b.WriteByte(':')
		_, _ = b.WriteString(p)
		_ = b.WriteByte('|')
	}
	return b.String()
}

func (k publicSettingsCacheKey) flightKey() string {
	return buildUnambiguousFlightKey(
		k.tenantKey,
		k.tenantDomain,
		strconv.FormatUint(k.repoVersion, 10),
		strconv.FormatUint(k.injectionVersion, 10),
		k.subsiteSecToken,
		k.handlerVersion,
		k.codexClientVersion,
		k.tzName,
		strconv.Itoa(k.tzOffsetSec),
		k.tenantSiteName,
		k.tenantSiteSubtitle,
		k.tenantLogoURL,
		k.tenantContactURL,
		k.tenantFooterText,
		strconv.FormatBool(k.tenantInviteRebate),
		strconv.FormatBool(k.tenantUsageRanking),
		k.tenantAPIKeyPlatformOrder,
		strconv.FormatBool(k.tenantDefaultSmartRouting),
	)
}

func (h *SettingHandler) getCachedPublicSnapshot(key publicSettingsCacheKey, now time.Time) (*precompressedJSONSnapshot, bool) {
	h.publicCacheMu.RLock()
	entry, ok := h.publicCache[key]
	h.publicCacheMu.RUnlock()
	if !ok || entry == nil || entry.snap == nil || !now.Before(entry.expiresAt) {
		return nil, false
	}
	return entry.snap, true
}

func (h *SettingHandler) setCachedPublicSnapshot(key publicSettingsCacheKey, snap *precompressedJSONSnapshot, now time.Time, ttl time.Duration) {
	if ttl <= 0 || snap == nil {
		return
	}
	h.publicCacheMu.Lock()
	defer h.publicCacheMu.Unlock()
	if h.publicCache == nil {
		h.publicCache = make(map[publicSettingsCacheKey]*cachedPublicSettingsSnapshot, 8)
	} else if len(h.publicCache) >= defaultPublicSnapshotCacheMaxEntries {
		for existingKey, existing := range h.publicCache {
			if existing == nil || !now.Before(existing.expiresAt) || existingKey.repoVersion != key.repoVersion || existingKey.injectionVersion != key.injectionVersion {
				delete(h.publicCache, existingKey)
			}
		}
		if len(h.publicCache) >= defaultPublicSnapshotCacheMaxEntries {
			h.publicCache = make(map[publicSettingsCacheKey]*cachedPublicSettingsSnapshot, 8)
		}
	}
	h.publicCache[key] = &cachedPublicSettingsSnapshot{
		snap:      snap,
		expiresAt: now.Add(ttl),
	}
}

// SetUserService attaches the authenticated user reader used by gated settings endpoints.
func (h *SettingHandler) SetUserService(userService *service.UserService) {
	h.userService = userService
}

// SetNotificationEmailService attaches the public notification email service without
// changing the constructor signature used by existing tests.
func (h *SettingHandler) SetNotificationEmailService(notificationEmailService *service.NotificationEmailService) {
	h.notificationEmailService = notificationEmailService
}

// GetPublicSettings 获取公开设置
// GET /api/v1/settings/public
func (h *SettingHandler) GetPublicSettings(c *gin.Context) {
	// The payload is public, read-only, and large (it has crossed 100 KB). A login
	// page that remounts on every redirect used to refetch it several times a
	// second per tab and amplify into a rate-limit storm, so let browsers and any
	// CDN in front of us reuse it for a short window instead.
	middleware2.AppendVaryHeader(c, "Host")
	middleware2.AppendVaryHeader(c, "Accept-Encoding")

	if c.Query("changelog") == "1" {
		// Fallback path for edge deployments whose anonymous pre-auth allowlist covers
		// /api/v1/settings/public before /api/v1/settings/release-changelog is whitelisted.
		// Prevent shared proxy_cache from caching this variant under the public settings key.
		c.Header("Cache-Control", "no-store")
		h.writeReleaseChangelog(c)
		return
	}

	ctx := c.Request.Context()
	ttl := h.effectivePublicCacheTTL()
	repoVersion, subsiteSecToken, cacheable := h.settingService.PublicSettingsCacheToken(ctx)
	injectionVersion := h.settingService.SettingsInjectionVersion()
	if cacheable && ttl > 0 {
		now := h.clock()
		codexClientVersion := service.CodexCanonicalClientVersion()
		key := buildPublicSettingsCacheKey(ctx, repoVersion, injectionVersion, subsiteSecToken, h.version, codexClientVersion, now)
		if snap, ok := h.getCachedPublicSnapshot(key, now); ok {
			c.Header("Cache-Control", "public, max-age=30")
			writePrecompressedJSONSnapshot(c, snap)
			return
		}
		ch := h.publicCacheSF.DoChan(key.flightKey(), func() (any, error) {
			if snap, ok := h.getCachedPublicSnapshot(key, h.clock()); ok {
				return publicSettingsBuildResult{snap: snap}, nil
			}
			loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultPublicSnapshotBuildLoadTimeout)
			defer cancel()
			snap, degraded, buildErr := h.buildPublicSettingsSnapshot(loadCtx)
			if buildErr != nil {
				return nil, buildErr
			}
			// Guard against concurrent setting writes, subsite security edits, or fail-closed degradation.
			if !degraded {
				afterVer, afterSec, afterCacheable := h.settingService.PublicSettingsCacheToken(loadCtx)
				afterInjVer := h.settingService.SettingsInjectionVersion()
				afterCodexVer := service.CodexCanonicalClientVersion()
				if afterCacheable && afterVer == repoVersion && afterInjVer == injectionVersion && afterSec == subsiteSecToken && afterCodexVer == codexClientVersion {
					h.setCachedPublicSnapshot(key, snap, h.clock(), ttl)
				}
			}
			return publicSettingsBuildResult{snap: snap, degraded: degraded}, nil
		})
		select {
		case <-ctx.Done():
			response.ErrorFrom(c, ctx.Err())
			return
		case res := <-ch:
			if res.Err != nil {
				response.ErrorFrom(c, res.Err)
				return
			}
			built, ok := res.Val.(publicSettingsBuildResult)
			if !ok || built.snap == nil {
				response.InternalError(c, "Failed to build public settings snapshot")
				return
			}
			if built.degraded {
				c.Header("Cache-Control", "no-store")
			} else {
				c.Header("Cache-Control", "public, max-age=30")
			}
			writePrecompressedJSONSnapshot(c, built.snap)
			return
		}
	}

	snap, degraded, err := h.buildPublicSettingsSnapshot(ctx)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if degraded {
		c.Header("Cache-Control", "no-store")
	} else {
		c.Header("Cache-Control", "public, max-age=30")
	}
	writePrecompressedJSONSnapshot(c, snap)
}

func (h *SettingHandler) buildPublicSettingsSnapshot(ctx context.Context) (*precompressedJSONSnapshot, bool, error) {
	settings, degraded, err := h.settingService.GetPublicSettingsWithMeta(ctx)
	if err != nil {
		return nil, false, err
	}

	version := h.version
	var subsiteEnabled *bool
	var subsiteSelfApply *bool
	if settings.TenantIsolated {
		version = ""
	} else {
		e := settings.SubsiteEnabled
		subsiteEnabled = &e
		v := settings.SubsiteSelfApplyEnabled
		subsiteSelfApply = &v
	}

	payload := dto.PublicSettings{
		RegistrationEnabled:                 settings.RegistrationEnabled,
		EmailVerifyEnabled:                  settings.EmailVerifyEnabled,
		ForceEmailOnThirdPartySignup:        settings.ForceEmailOnThirdPartySignup,
		RegistrationEmailSuffixWhitelist:    settings.RegistrationEmailSuffixWhitelist,
		RegistrationEmailDomainQuotaEnabled: settings.RegistrationEmailDomainQuotaEnabled,
		RegistrationEmailAliasBlockEnabled:  settings.RegistrationEmailAliasBlockEnabled,
		PromoCodeEnabled:                    settings.PromoCodeEnabled,
		PasswordResetEnabled:                settings.PasswordResetEnabled,
		InvitationCodeEnabled:               settings.InvitationCodeEnabled,
		TotpEnabled:                         settings.TotpEnabled,
		PasskeyEnabled:                      settings.PasskeyEnabled,
		LoginAgreementEnabled:               settings.LoginAgreementEnabled,
		LoginAgreementMode:                  settings.LoginAgreementMode,
		LoginAgreementUpdatedAt:             settings.LoginAgreementUpdatedAt,
		LoginAgreementRevision:              settings.LoginAgreementRevision,
		LoginAgreementDocuments:             publicLoginAgreementDocumentsToDTO(settings.LoginAgreementDocuments),
		TurnstileEnabled:                    settings.TurnstileEnabled,
		TurnstileSiteKey:                    settings.TurnstileSiteKey,
		TencentCaptchaEnabled:               settings.TencentCaptchaEnabled,
		TencentCaptchaAppID:                 settings.TencentCaptchaAppID,
		TencentCaptchaRegion:                settings.TencentCaptchaRegion,
		AliyunCaptchaEnabled:                settings.AliyunCaptchaEnabled,
		AliyunCaptchaSceneID:                settings.AliyunCaptchaSceneID,
		AliyunCaptchaPrefix:                 settings.AliyunCaptchaPrefix,
		AliyunCaptchaRegion:                 settings.AliyunCaptchaRegion,
		SiteName:                            settings.SiteName,
		SiteLogo:                            settings.SiteLogo,
		SiteSubtitle:                        settings.SiteSubtitle,
		APIBaseURL:                          settings.APIBaseURL,
		ContactInfo:                         settings.ContactInfo,
		DocURL:                              settings.DocURL,
		HomeContent:                         settings.HomeContent,
		CompactHomeEnabled:                  settings.CompactHomeEnabled,
		HideCcsImportButton:                 settings.HideCcsImportButton,
		PurchaseSubscriptionEnabled:         settings.PurchaseSubscriptionEnabled,
		PurchaseSubscriptionURL:             settings.PurchaseSubscriptionURL,
		TableDefaultPageSize:                settings.TableDefaultPageSize,
		TablePageSizeOptions:                settings.TablePageSizeOptions,
		CustomMenuItems:                     dto.ParseUserVisibleMenuItems(settings.CustomMenuItems),
		CustomEndpoints:                     dto.ParseCustomEndpoints(settings.CustomEndpoints),
		DingTalkOAuthEnabled:                settings.DingTalkOAuthEnabled,
		LinuxDoOAuthEnabled:                 settings.LinuxDoOAuthEnabled,
		WeChatOAuthEnabled:                  settings.WeChatOAuthEnabled,
		WeChatOAuthOpenEnabled:              settings.WeChatOAuthOpenEnabled,
		WeChatOAuthMPEnabled:                settings.WeChatOAuthMPEnabled,
		WeChatOAuthMobileEnabled:            settings.WeChatOAuthMobileEnabled,
		OIDCOAuthEnabled:                    settings.OIDCOAuthEnabled,
		OIDCOAuthProviderName:               settings.OIDCOAuthProviderName,
		GitHubOAuthEnabled:                  settings.GitHubOAuthEnabled,
		GoogleOAuthEnabled:                  settings.GoogleOAuthEnabled,
		BackendModeEnabled:                  settings.BackendModeEnabled,
		PaymentEnabled:                      settings.PaymentEnabled,
		InvoiceEnabled:                      settings.InvoiceEnabled,
		CryptoEnabled:                       settings.CryptoEnabled,
		Version:                             version,
		CodexClientVersion:                  service.CodexCanonicalClientVersion(),
		ServerTimezone:                      timezone.Name(),
		ServerUTCOffset:                     timezone.UTCOffset(),
		BalanceLowNotifyEnabled:             settings.BalanceLowNotifyEnabled,
		AccountQuotaNotifyEnabled:           settings.AccountQuotaNotifyEnabled,
		BalanceLowNotifyThreshold:           settings.BalanceLowNotifyThreshold,
		BalanceLowNotifyRechargeURL:         settings.BalanceLowNotifyRechargeURL,
		BalanceLowNotifyCooldownMinutes:     settings.BalanceLowNotifyCooldownMinutes,
		BalanceLowNotifyRunwayEnabled:       settings.BalanceLowNotifyRunwayEnabled,
		BalanceLowNotifyRunwayTiers:         settings.BalanceLowNotifyRunwayTiers,

		ChannelMonitorEnabled:         settings.ChannelMonitorEnabled,
		ChannelMonitorHideThroughput:  settings.ChannelMonitorHideThroughput,
		ChannelMonitorHideUserRanking: settings.ChannelMonitorHideUserRanking,

		AvailableChannelsEnabled: settings.AvailableChannelsEnabled,

		ModelPlazaEnabled:     settings.ModelPlazaEnabled,
		ModelPlazaRequireAuth: settings.ModelPlazaRequireAuth,

		AffiliateEnabled:           settings.AffiliateEnabled,
		AffiliateWithdrawalEnabled: settings.AffiliateWithdrawalEnabled,

		RiskControlEnabled: settings.RiskControlEnabled,

		AllowUserViewErrorRequests: settings.AllowUserViewErrorRequests,
		UsageUserRankingEnabled:    settings.UsageUserRankingEnabled,

		TeamsEnabled:                    settings.TeamsEnabled,
		AIToolsEnabled:                  settings.AIToolsEnabled,
		PersonalAPIKeyEnabled:           settings.PersonalAPIKeyEnabled,
		APIKeyCreateVerificationEnabled: settings.APIKeyCreateVerificationEnabled,
		APIKeyPlatformOrder:             service.NormalizeSubsiteAPIKeyPlatformOrderForRead(settings.APIKeyPlatformOrder),
		DefaultSmartRoutingEnabled:      settings.DefaultSmartRoutingEnabled,
		BarkNotifyEnabled:               settings.BarkNotifyEnabled,
		FeishuNotifyEnabled:             settings.FeishuNotifyEnabled,
		WeComNotifyEnabled:              settings.WeComNotifyEnabled,

		ThemePrimary:     settings.SiteTheme.Primary,
		ThemeNeutral:     settings.SiteTheme.Neutral,
		ThemeRadius:      settings.SiteTheme.Radius,
		ThemeFont:        settings.SiteTheme.Font,
		ThemeDefaultMode: settings.SiteTheme.DefaultMode,

		TenantIsolated:          settings.TenantIsolated,
		SiteFooterText:          settings.SiteFooterText,
		SiteContactURL:          settings.SiteContactURL,
		OAuthProviders:          append([]string(nil), settings.OAuthProviders...),
		OAuthBrokerOrigin:       settings.OAuthBrokerOrigin,
		SubsiteEnabled:          subsiteEnabled,
		SubsiteSelfApplyEnabled: subsiteSelfApply,
	}
	if !settings.TenantIsolated {
		payload.SubsiteID = settings.SubsiteID
		payload.SubsiteDomain = settings.SubsiteDomain
		payload.OAuthCustomProviders = append([]string(nil), settings.OAuthCustomProviders...)
		payload.SubsiteFooterText = settings.SubsiteFooterText
		payload.SubsiteContactURL = settings.SubsiteContactURL
	}
	snap, err := buildPrecompressedJSONSnapshot(payload)
	if err != nil {
		return nil, degraded, err
	}
	return snap, degraded, nil
}

// GetReleaseChangelog 获取脱敏版版本更新日志（分站域名下严格零痕迹过滤且省略平台版本号）
// GET /api/v1/settings/release-changelog
func (h *SettingHandler) GetReleaseChangelog(c *gin.Context) {
	middleware2.AppendVaryHeader(c, "Host")
	middleware2.AppendVaryHeader(c, "Accept-Encoding")
	c.Header("Cache-Control", "public, max-age=30")
	h.writeReleaseChangelog(c)
}

func (h *SettingHandler) writeReleaseChangelog(c *gin.Context) {
	var changelog *service.ReleaseChangelog
	if h != nil {
		changelog = h.settingService.GetReleaseChangelog(c.Request.Context(), h.version)
	} else {
		var nilSvc *service.SettingService
		changelog = nilSvc.GetReleaseChangelog(c.Request.Context(), "")
	}
	writeDynamicJSONWithETagAndGzip(c, changelog)
}

// GetCustomEndpoints returns admin-configured extra API endpoints only to users
// whose cumulative successful recharge has reached the configured threshold.
// Subsite domains and subsite-attributed users never receive main-site custom endpoints.
// GET /api/v1/user/custom-endpoints
func (h *SettingHandler) GetCustomEndpoints(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	middleware2.AppendVaryHeader(c, "Host")

	subject, ok := middleware2.GetAuthSubjectFromContext(c)
	if !ok || subject.UserID <= 0 {
		response.Unauthorized(c, "User not authenticated")
		return
	}
	if tenant, ok := service.SubsiteTenantFromContext(c.Request.Context()); ok && tenant != nil && tenant.IsActive() {
		response.Success(c, []dto.CustomEndpoint{})
		return
	}
	if h.userService == nil {
		response.Error(c, http.StatusInternalServerError, "User service unavailable")
		return
	}

	user, err := h.userService.GetByID(c.Request.Context(), subject.UserID)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	if user != nil && user.SubsiteID != nil && *user.SubsiteID > 0 {
		response.Success(c, []dto.CustomEndpoint{})
		return
	}
	raw, err := h.settingService.GetConfiguredCustomEndpoints(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, filterCustomEndpointsByRecharge(dto.ParseCustomEndpoints(raw), user.TotalRecharged))
}

// filterCustomEndpointsByRecharge keeps only the endpoints whose per-endpoint
// minimum recharge is satisfied by the user's lifetime recharge. Endpoints
// without an explicit value keep the historical global threshold, while an
// explicit 0 makes the endpoint visible to every user.
func filterCustomEndpointsByRecharge(endpoints []dto.CustomEndpoint, totalRecharged float64) []dto.CustomEndpoint {
	visible := make([]dto.CustomEndpoint, 0, len(endpoints))
	for _, endpoint := range endpoints {
		threshold := service.CustomEndpointRechargeThreshold
		if endpoint.MinRecharge != nil {
			threshold = *endpoint.MinRecharge
		}
		if totalRecharged >= threshold {
			visible = append(visible, endpoint)
		}
	}
	return visible
}

// UnsubscribeNotificationEmail handles optional notification email opt-outs.
// GET /api/v1/settings/email-unsubscribe?token=...
func (h *SettingHandler) UnsubscribeNotificationEmail(c *gin.Context) {
	if h.notificationEmailService == nil {
		response.InternalError(c, "notification email service is not configured")
		return
	}
	token := strings.TrimSpace(c.Query("token"))
	if token == "" {
		response.BadRequest(c, "token is required")
		return
	}
	result, err := h.notificationEmailService.Unsubscribe(c.Request.Context(), token)
	if err != nil {
		response.BadRequest(c, err.Error())
		return
	}
	body := "<!doctype html><html><head><meta charset=\"utf-8\"><title>Unsubscribed</title></head><body style=\"font-family:-apple-system,BlinkMacSystemFont,Segoe UI,sans-serif;padding:32px;\"><h1>Unsubscribed</h1><p>You have unsubscribed <strong>" + html.EscapeString(result.Email) + "</strong> from <strong>" + html.EscapeString(result.Event) + "</strong> emails.</p></body></html>"
	c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(body))
}

func publicLoginAgreementDocumentsToDTO(items []service.LoginAgreementDocument) []dto.LoginAgreementDocument {
	result := make([]dto.LoginAgreementDocument, 0, len(items))
	for _, item := range items {
		result = append(result, dto.LoginAgreementDocument{
			ID:        item.ID,
			Title:     item.Title,
			ContentMD: item.ContentMD,
		})
	}
	return result
}
