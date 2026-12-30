// Package dto provides data transfer objects for HTTP handlers.
package dto

import (
	"strconv"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/Wei-Shaw/sub2api/internal/service/invoice"
)

func UserFromServiceShallow(u *service.User) *User {
	if u == nil {
		return nil
	}
	return &User{
		ID:                         u.ID,
		Email:                      u.Email,
		Username:                   u.Username,
		Role:                       u.Role,
		Balance:                    u.Balance,
		FrozenBalance:              u.FrozenBalance,
		Concurrency:                u.Concurrency,
		Status:                     u.Status,
		BalanceDisabled:            u.BalanceDisabled,
		AllowedGroups:              u.AllowedGroups,
		LastActiveAt:               u.LastActiveAt,
		CreatedAt:                  u.CreatedAt,
		UpdatedAt:                  u.UpdatedAt,
		BalanceNotifyEnabled:       u.BalanceNotifyEnabled,
		BalanceNotifyThresholdType: u.BalanceNotifyThresholdType,
		BalanceNotifyThreshold:     u.BalanceNotifyThreshold,
		BalanceNotifyExtraEmails:   NotifyEmailEntriesFromService(service.BuildNotifyEmailEntries(u)),
		TotalRecharged:             u.TotalRecharged,
		RefundedAmount:             u.RefundedAmount,
		RPMLimit:                   u.RPMLimit,
		DeletedAt:                  u.DeletedAt,
	}
}

func UserFromService(u *service.User) *User {
	if u == nil {
		return nil
	}
	out := UserFromServiceShallow(u)
	if len(u.APIKeys) > 0 {
		out.APIKeys = make([]APIKey, 0, len(u.APIKeys))
		for i := range u.APIKeys {
			k := u.APIKeys[i]
			out.APIKeys = append(out.APIKeys, *APIKeyFromService(&k))
		}
	}
	if len(u.Subscriptions) > 0 {
		out.Subscriptions = make([]UserSubscription, 0, len(u.Subscriptions))
		for i := range u.Subscriptions {
			s := u.Subscriptions[i]
			out.Subscriptions = append(out.Subscriptions, *UserSubscriptionFromService(&s))
		}
	}
	return out
}

// UserFromServiceAdmin converts a service User to DTO for admin users.
// It includes notes - user-facing endpoints must not use this.
func UserFromServiceAdmin(u *service.User) *AdminUser {
	if u == nil {
		return nil
	}
	base := UserFromService(u)
	if base == nil {
		return nil
	}
	return &AdminUser{
		User:                 *base,
		Notes:                u.Notes,
		LastUsedAt:           u.LastUsedAt,
		GroupRates:           u.GroupRates,
		RestrictPublicGroups: u.RestrictPublicGroups,
		SubsiteID:            u.SubsiteID,
	}
}

// API key 明文脱敏的固定展示规则：前 8 位 + **** + 后 4 位。
// 规则只在这里实现一次，前端禁止再自行截断拼接（避免前后端掩码不一致）。
const (
	apiKeyVisiblePrefixLen = 8
	apiKeyVisibleSuffixLen = 4
	// 短于该长度的 key 不展示任何可识别片段。自定义 key 最短 16 位，
	// 生成 key 固定 67 位，这条兜底只防历史/异常数据被整段回显。
	apiKeyMaskMinLen = apiKeyVisiblePrefixLen + apiKeyVisibleSuffixLen
)

// APIKeyPrefix 返回可展示的 key 前缀（前 8 位）；数据异常过短时返回空串。
func APIKeyPrefix(key string) string {
	if len(key) <= apiKeyMaskMinLen {
		return ""
	}
	return key[:apiKeyVisiblePrefixLen]
}

// MaskAPIKeyPrefixOnly 是「库里只剩哈希」时的展示形态：前 8 + ****。
// 明文不再落库，末 4 位已不可恢复，所以新版行展示不到后 4 位。
func MaskAPIKeyPrefixOnly(prefix string) string {
	if prefix == "" {
		return ""
	}
	return prefix + "****"
}

// MaskAPIKey 返回脱敏后的 key：前 8 + **** + 后 4；过短或空值不泄露任何字符。
func MaskAPIKey(key string) string {
	if key == "" {
		return ""
	}
	if len(key) <= apiKeyMaskMinLen {
		return "****"
	}
	return key[:apiKeyVisiblePrefixLen] + "****" + key[len(key)-apiKeyVisibleSuffixLen:]
}

func APIKeyFromService(k *service.APIKey) *APIKey {
	if k == nil {
		return nil
	}
	prefix := k.DisplayPrefix()
	masked := MaskAPIKey(k.Key)
	if masked == "" {
		// 库里不再有明文：只能用落库的 key_prefix 展示（前 8 位 + ****）。
		masked = MaskAPIKeyPrefixOnly(prefix)
	}
	out := &APIKey{
		ID:                           k.ID,
		UserID:                       k.UserID,
		TeamID:                       k.TeamID,
		KeyPrefix:                    prefix,
		KeyMasked:                    masked,
		Name:                         k.Name,
		GroupID:                      k.GroupID,
		GroupIDs:                     k.RouteGroupIDs,
		RouteMode:                    k.RouteMode(),
		RouteGroupCount:              k.RouteGroupCount(),
		IsSmartRouting:               k.IsSmartRouting(),
		Status:                       k.Status,
		IPWhitelist:                  k.IPWhitelist,
		IPBlacklist:                  k.IPBlacklist,
		LastUsedAt:                   k.LastUsedAt,
		LastUsedIP:                   k.LastUsedIP,
		Quota:                        k.Quota,
		QuotaUsed:                    k.QuotaUsed,
		ExpiresAt:                    k.ExpiresAt,
		CreatedAt:                    k.CreatedAt,
		UpdatedAt:                    k.UpdatedAt,
		CurrentConcurrency:           k.CurrentConcurrency,
		RateLimit5h:                  k.RateLimit5h,
		RateLimit1d:                  k.RateLimit1d,
		RateLimit7d:                  k.RateLimit7d,
		AnthropicCacheTTLMode:        service.NormalizeAnthropicCacheTTLMode(k.AnthropicCacheTTLMode),
		DeepSeekToolInjectionEnabled: k.IsDeepSeekToolInjectionEnabled(),
		AutoBlockDatacenterIPs:       k.AutoBlockDatacenterIPs,
		NeedsRotation:                k.NeedsRotation,
		RotationReasons:              k.RotationReasons,
		ConcurrencyLimit:             k.ConcurrencyLimit,
		Usage5h:                      k.EffectiveUsage5h(),
		Usage1d:                      k.EffectiveUsage1d(),
		Usage7d:                      k.EffectiveUsage7d(),
		Window5hStart:                k.Window5hStart,
		Window1dStart:                k.Window1dStart,
		Window7dStart:                k.Window7dStart,
		User:                         UserFromServiceShallow(k.User),
		Group:                        GroupFromServiceShallow(k.Group),
	}
	if k.KeyRotatedAt != nil {
		rotatedAt := k.KeyRotatedAt.UTC()
		out.KeyRotatedAt = &rotatedAt
	}
	if k.Window5hStart != nil && !service.IsWindowExpired(k.Window5hStart, service.RateLimitWindow5h) {
		t := k.Window5hStart.Add(service.RateLimitWindow5h)
		out.Reset5hAt = &t
	}
	if k.Window1dStart != nil && !service.IsWindowExpired(k.Window1dStart, service.RateLimitWindow1d) {
		t := k.Window1dStart.Add(service.RateLimitWindow1d)
		out.Reset1dAt = &t
	}
	if k.Window7dStart != nil && !service.IsWindowExpired(k.Window7dStart, service.RateLimitWindow7d) {
		t := k.Window7dStart.Add(service.RateLimitWindow7d)
		out.Reset7dAt = &t
	}
	// 被网关风控自动停用的 key 需要让用户看到"被盗用风险"提示和轮换入口；
	// 用户手动停用的 key 没有 marker，因此不会误报。先看状态再看 marker，
	// 避免为每一行活跃 key 都做一次存储查询。
	if k.Status == service.StatusAPIKeyInactive {
		if info, ok := service.APIKeyRiskInfoFor(k.ID); ok {
			ip := info.IP
			hitAt := info.HitAt
			out.RiskDisabled = true
			out.RiskHitIP = &ip
			out.RiskHitAt = &hitAt
		}
	}
	if k.Status == service.StatusAPIKeyDisabled {
		out.DisableReason = service.SanitizeEndUserAPIKeyDisableReason(k.DisableReason)
	}
	return out
}

// APIKeySecretFromService 只用于创建/轮换密钥的当次响应：这是明文 key
// 唯一一次离开服务端的机会，其它调用点必须用 APIKeyFromService。
func APIKeySecretFromService(k *service.APIKey) *APIKeySecret {
	if k == nil {
		return nil
	}
	return &APIKeySecret{
		APIKey: *APIKeyFromService(k),
		Key:    k.Key,
	}
}

func GroupFromServiceShallow(g *service.Group) *Group {
	if g == nil {
		return nil
	}
	out := groupFromServiceBase(g)
	return &out
}

// GroupFromServiceForUser converts a service Group to a white-label clean user-facing DTO
// (never emitting internal is_self_operated / self_operated_funding_mode fields).
func GroupFromServiceForUser(g *service.Group) *Group {
	return GroupFromServiceShallow(g)
}

func GroupFromService(g *service.Group) *Group {
	if g == nil {
		return nil
	}
	out := GroupFromServiceShallow(g)
	if g.SubsiteID != nil && *g.SubsiteID > 0 {
		out.IsSelfOperated = true
		out.SelfOperatedFundingMode = g.SelfOperatedFundingMode
	}
	return out
}

// ApplyGroupSignals copies the viewer-specific display hints onto a group DTO.
// A zero GroupSignals leaves the DTO untouched, so the JSON stays unchanged.
func ApplyGroupSignals(out *Group, signals service.GroupSignals) {
	if out == nil {
		return
	}
	if change := signals.RecentRateChange; change != nil {
		out.RecentRateChange = &GroupRecentRateChange{
			Direction:    string(change.Direction),
			Delta:        change.Delta,
			PreviousRate: change.PreviousRate,
			ChangedAt:    change.ChangedAt.UTC(),
		}
	}
	if signals.IsNew {
		out.IsNew = true
		launchedAt := signals.LaunchedAt.UTC()
		out.LaunchedAt = &launchedAt
		if signals.LaunchRate != nil {
			rate := *signals.LaunchRate
			out.LaunchRate = &rate
		}
	}
}

// GroupFromServiceAdmin converts a service Group to DTO for admin users.
// It includes internal fields like model_routing and account_count.
func GroupFromServiceAdmin(g *service.Group) *AdminGroup {
	if g == nil {
		return nil
	}
	out := &AdminGroup{
		Group:                           groupFromServiceBase(g),
		SubsiteOnly:                     g.SubsiteOnly,
		FallbackGroupID:                 g.FallbackGroupID,
		FallbackGroupIDOnInvalidRequest: g.FallbackGroupIDOnInvalidRequest,
		RequireOAuthOnly:                g.RequireOAuthOnly,
		RequirePrivacySet:               g.RequirePrivacySet,
		ReasoningEffortMappings:         g.ReasoningEffortMappings,
		ReturnRequestedModel:            g.ReturnRequestedModel,
		SaveResponseMsgID:               g.SaveResponseMsgID,
		RedactUpstreamErrors:            g.RedactUpstreamErrors,
		AutoPriorityByRateEnabled:       g.AutoPriorityByRateEnabled,
		StrictMessagesValidation:        g.StrictMessagesValidation,
		SearchProviderBaseURL:           g.SearchProviderBaseURL,
		SearchProviderAPIKeySet:         g.SearchProviderAPIKey != nil && *g.SearchProviderAPIKey != "",
		ForceOpenAIFast:                 g.ForceOpenAIFast,
		FreeOpenAIFast:                  g.FreeOpenAIFast,
		OpenAIFastMultiplier:            g.OpenAIFastMultiplier,
		OpenAIUltrafastMultiplier:       g.OpenAIUltrafastMultiplier,
		ProfitControlEnabled:            g.ProfitControlEnabled,
		ProfitMinMargin:                 g.ProfitMinMargin,
		ProfitSafetyBuffer:              g.ProfitSafetyBuffer,
		ModelPricing:                    g.ModelPricing,
		ModelRouting:                    g.ModelRouting,
		ModelRoutingEnabled:             g.ModelRoutingEnabled,
		MCPXMLInject:                    g.MCPXMLInject,
		DefaultMappedModel:              g.DefaultMappedModel,
		MessagesDispatchModelConfig:     g.MessagesDispatchModelConfig,
		ModelAllowlist:                  g.ModelAllowlist,
		CodexModelsManifestConfig:       g.CodexModelsManifestConfig,
		SupportedModelScopes:            g.SupportedModelScopes,
		AccountCount:                    g.AccountCount,
		ActiveAccountCount:              g.ActiveAccountCount,
		RateLimitedAccountCount:         g.RateLimitedAccountCount,
		SortOrder:                       g.SortOrder,
	}
	if g.SubsiteID != nil && *g.SubsiteID > 0 {
		out.IsSelfOperated = true
		out.SelfOperatedFundingMode = g.SelfOperatedFundingMode
	}
	if len(g.AccountGroups) > 0 {
		out.AccountGroups = make([]AccountGroup, 0, len(g.AccountGroups))
		for i := range g.AccountGroups {
			ag := g.AccountGroups[i]
			out.AccountGroups = append(out.AccountGroups, *AccountGroupFromService(&ag))
		}
	}
	return out
}

func groupFromServiceBase(g *service.Group) Group {
	out := Group{
		ID:                             g.ID,
		Name:                           g.Name,
		Description:                    g.Description,
		Platform:                       g.Platform,
		RateMultiplier:                 g.RateMultiplier,
		IsExclusive:                    g.IsExclusive,
		Status:                         g.Status,
		SubscriptionType:               g.SubscriptionType,
		DailyResetMode:                 g.EffectiveDailyResetMode(),
		DailyLimitUSD:                  g.DailyLimitUSD,
		WeeklyLimitUSD:                 g.WeeklyLimitUSD,
		MonthlyLimitUSD:                g.MonthlyLimitUSD,
		LongContextPricingEnabled:      g.LongContextPricingEnabled,
		AllowImageGeneration:           g.AllowImageGeneration,
		AllowBatchImageGeneration:      g.AllowBatchImageGeneration,
		ImageRateIndependent:           g.ImageRateIndependent,
		ImageRateMultiplier:            g.ImageRateMultiplier,
		BatchImageDiscountMultiplier:   g.BatchImageDiscountMultiplier,
		BatchImageHoldMultiplier:       g.BatchImageHoldMultiplier,
		VideoRateIndependent:           g.VideoRateIndependent,
		VideoRateMultiplier:            g.VideoRateMultiplier,
		PeakRateEnabled:                g.PeakRateEnabled,
		PeakStart:                      g.PeakStart,
		PeakEnd:                        g.PeakEnd,
		PeakRateMultiplier:             g.PeakRateMultiplier,
		ImagePrice1K:                   g.ImagePrice1K,
		ImagePrice2K:                   g.ImagePrice2K,
		ImagePrice4K:                   g.ImagePrice4K,
		VideoPrice480P:                 g.VideoPrice480P,
		VideoPrice720P:                 g.VideoPrice720P,
		VideoPrice1080P:                g.VideoPrice1080P,
		VideoModelPrices:               g.VideoModelPrices,
		WebSearchPricePerCall:          g.WebSearchPricePerCall,
		ToolRateIndependent:            g.ToolRateIndependent,
		ToolRateMultiplier:             g.ToolRateMultiplier,
		SearchPricePer1k:               g.SearchPricePer1k,
		FetchPricePer1k:                g.FetchPricePer1k,
		OCRPricePer1kPages:             g.OCRPricePer1kPages,
		GrokModerationRefusalPrice:     g.GrokModerationRefusalPrice,
		AudioRealtimePricePerMin:       g.AudioRealtimePricePerMin,
		AudioTtsPricePerMillionChars:   g.AudioTTSPricePerMillionChars,
		AudioSttPricePerHour:           g.AudioSTTPricePerHour,
		ClaudeCodeOnly:                 g.ClaudeCodeOnly,
		AllowMessagesDispatch:          g.AllowMessagesDispatch,
		CrossProtocolConversionEnabled: g.CrossProtocolConversionEnabled,
		AllowLive:                      g.AllowLive,
		RPMLimit:                       g.RPMLimit,
		MaxReasoningEffort:             g.MaxReasoningEffort,
		MaxReasoningEffortOverLimit:    g.MaxReasoningEffortOverLimit,
		CCSPreferredModel:              g.CCSPreferredModel,
		CreatedAt:                      g.CreatedAt,
		UpdatedAt:                      g.UpdatedAt,
	}
	if g.IsSelfOperated() && g.NormalizedSelfOperatedFundingMode() == service.SubsiteFundingModeBonusOnly {
		out.WalletMode = service.SubsiteFundingModeBonusOnly
	}
	return out
}

func AccountFromServiceShallow(a *service.Account) *Account {
	if a == nil {
		return nil
	}
	redactedCreds, credsStatus := RedactCredentials(a.Credentials)
	extra := redactAccountManagedExtra(a.Extra)
	var ollamaCloudUsage *service.OllamaCloudUsageState
	if state := service.OllamaCloudUsageStateFromAccount(a); state.Eligible {
		ollamaCloudUsage = state
	}
	out := &Account{
		ID:                      a.ID,
		Name:                    a.Name,
		Notes:                   a.Notes,
		Platform:                a.Platform,
		Type:                    a.Type,
		Credentials:             redactedCreds,
		CredentialsStatus:       credsStatus,
		Extra:                   extra,
		OllamaCloudUsage:        ollamaCloudUsage,
		ProxyID:                 a.ProxyID,
		ProxyFallbackOriginID:   a.ProxyFallbackOriginID,
		ProxyFallbackOriginName: a.ProxyFallbackOriginName,
		Concurrency:             a.Concurrency,
		LoadFactor:              normalizePositiveIntPtr(a.LoadFactor),
		Priority:                a.Priority,
		RateMultiplier:          a.BillingRateMultiplier(),
		Status:                  a.Status,
		ErrorMessage:            a.ErrorMessage,
		LastUsedAt:              a.LastUsedAt,
		ExpiresAt:               timeToUnixSeconds(a.ExpiresAt),
		AutoPauseOnExpired:      a.AutoPauseOnExpired,
		CreatedAt:               a.CreatedAt,
		UpdatedAt:               a.UpdatedAt,
		Schedulable:             a.Schedulable,
		RateLimitedAt:           a.RateLimitedAt,
		RateLimitResetAt:        a.RateLimitResetAt,
		OverloadUntil:           a.OverloadUntil,
		TempUnschedulableUntil:  a.TempUnschedulableUntil,
		TempUnschedulableReason: a.TempUnschedulableReason,
		SessionWindowStart:      a.SessionWindowStart,
		SessionWindowEnd:        a.SessionWindowEnd,
		SessionWindowStatus:     a.SessionWindowStatus,
		GroupIDs:                a.GroupIDs,
		ParentAccountID:         a.ParentAccountID,
		QuotaDimension:          a.QuotaDimension,
	}

	// 提取 5h 窗口费用控制和会话数量控制配置（仅 Anthropic OAuth/SetupToken 账号有效）
	if a.IsAnthropicOAuthOrSetupToken() {
		if limit := a.GetWindowCostLimit(); limit > 0 {
			out.WindowCostLimit = &limit
		}
		if reserve := a.GetWindowCostStickyReserve(); reserve > 0 {
			out.WindowCostStickyReserve = &reserve
		}
		if maxSessions := a.GetMaxSessions(); maxSessions > 0 {
			out.MaxSessions = &maxSessions
		}
		if idleTimeout := a.GetSessionIdleTimeoutMinutes(); idleTimeout > 0 {
			out.SessionIdleTimeoutMin = &idleTimeout
		}
		if rpm := a.GetBaseRPM(); rpm > 0 {
			out.BaseRPM = &rpm
			strategy := a.GetRPMStrategy()
			out.RPMStrategy = &strategy
			buffer := a.GetRPMStickyBuffer()
			out.RPMStickyBuffer = &buffer
		}
		// 用户消息队列模式
		if mode := a.GetUserMsgQueueMode(); mode != "" {
			out.UserMsgQueueMode = &mode
		}
		// TLS指纹伪装开关
		if a.IsTLSFingerprintEnabled() {
			enabled := true
			out.EnableTLSFingerprint = &enabled
		}
		// TLS指纹模板ID
		if profileID := a.GetTLSFingerprintProfileID(); profileID > 0 {
			out.TLSFingerprintProfileID = &profileID
		}
		// 会话ID伪装开关
		if a.IsSessionIDMaskingEnabled() {
			enabled := true
			out.EnableSessionIDMasking = &enabled
		}
		// 缓存 TTL 强制替换
		if a.IsCacheTTLOverrideEnabled() {
			enabled := true
			out.CacheTTLOverrideEnabled = &enabled
			target := a.GetCacheTTLOverrideTarget()
			out.CacheTTLOverrideTarget = &target
		}
		// 自定义 Base URL 中继转发
		if a.IsCustomBaseURLEnabled() {
			enabled := true
			out.CustomBaseURLEnabled = &enabled
			if customURL := a.GetCustomBaseURL(); customURL != "" {
				out.CustomBaseURL = &customURL
			}
		}
	}

	// 提取账号配额限制（apikey / bedrock / service_account 类型有效）
	if a.SupportsAccountQuota() {
		if limit := a.GetQuotaLimit(); limit > 0 {
			out.QuotaLimit = &limit
			used := a.GetQuotaUsed()
			out.QuotaUsed = &used
		}
		if limit := a.GetQuotaDailyLimit(); limit > 0 {
			out.QuotaDailyLimit = &limit
			used := a.GetQuotaDailyUsed()
			if a.IsDailyQuotaPeriodExpired() {
				used = 0
			}
			out.QuotaDailyUsed = &used
		}
		if limit := a.GetQuotaWeeklyLimit(); limit > 0 {
			out.QuotaWeeklyLimit = &limit
			used := a.GetQuotaWeeklyUsed()
			if a.IsWeeklyQuotaPeriodExpired() {
				used = 0
			}
			out.QuotaWeeklyUsed = &used
		}
		// 固定时间重置配置
		if mode := a.GetQuotaDailyResetMode(); mode == "fixed" {
			out.QuotaDailyResetMode = &mode
			hour := a.GetQuotaDailyResetHour()
			out.QuotaDailyResetHour = &hour
		}
		if mode := a.GetQuotaWeeklyResetMode(); mode == "fixed" {
			out.QuotaWeeklyResetMode = &mode
			day := a.GetQuotaWeeklyResetDay()
			out.QuotaWeeklyResetDay = &day
			hour := a.GetQuotaWeeklyResetHour()
			out.QuotaWeeklyResetHour = &hour
		}
		if a.GetQuotaDailyResetMode() == "fixed" || a.GetQuotaWeeklyResetMode() == "fixed" {
			tz := a.GetQuotaResetTimezone()
			out.QuotaResetTimezone = &tz
		}
		if a.Extra != nil {
			if v, ok := a.Extra["quota_daily_reset_at"].(string); ok && v != "" {
				out.QuotaDailyResetAt = &v
			}
			if v, ok := a.Extra["quota_weekly_reset_at"].(string); ok && v != "" {
				out.QuotaWeeklyResetAt = &v
			}
		}

		// 配额通知配置
		if enabled := a.GetQuotaNotifyDailyEnabled(); enabled {
			out.QuotaNotifyDailyEnabled = &enabled
		}
		if threshold := a.GetQuotaNotifyDailyThreshold(); threshold > 0 {
			out.QuotaNotifyDailyThreshold = &threshold
		}
		if enabled := a.GetQuotaNotifyWeeklyEnabled(); enabled {
			out.QuotaNotifyWeeklyEnabled = &enabled
		}
		if threshold := a.GetQuotaNotifyWeeklyThreshold(); threshold > 0 {
			out.QuotaNotifyWeeklyThreshold = &threshold
		}
		if enabled := a.GetQuotaNotifyTotalEnabled(); enabled {
			out.QuotaNotifyTotalEnabled = &enabled
		}
		if threshold := a.GetQuotaNotifyTotalThreshold(); threshold > 0 {
			out.QuotaNotifyTotalThreshold = &threshold
		}
	}

	return out
}

func redactAccountManagedExtra(extra map[string]any) map[string]any {
	if extra == nil {
		return nil
	}
	redacted := make(map[string]any, len(extra))
	for key, value := range extra {
		switch {
		case key == service.CustomUsageExtraKey,
			key == service.OllamaCloudUsageSessionExtraKey,
			key == service.OllamaCloudUsageAutoRefreshExtraKey,
			key == service.OllamaCloudUsageSnapshotExtraKey:
			continue
		case service.IsOpenAICodexTicketPrivateExtraKey(key):
			continue
		default:
			redacted[key] = value
		}
	}
	return redacted
}

func normalizePositiveIntPtr(v *int) *int {
	if v == nil || *v <= 0 {
		return nil
	}
	cp := *v
	return &cp
}

func AccountFromService(a *service.Account) *Account {
	if a == nil {
		return nil
	}
	out := AccountFromServiceShallow(a)
	out.Proxy = ProxyFromService(a.Proxy)
	if len(a.AccountGroups) > 0 {
		out.AccountGroups = make([]AccountGroup, 0, len(a.AccountGroups))
		for i := range a.AccountGroups {
			ag := a.AccountGroups[i]
			out.AccountGroups = append(out.AccountGroups, *AccountGroupFromService(&ag))
		}
	}
	if len(a.Groups) > 0 {
		out.Groups = make([]*Group, 0, len(a.Groups))
		for _, g := range a.Groups {
			out.Groups = append(out.Groups, GroupFromServiceShallow(g))
		}
	}
	return out
}

// AccountListItemFromAccount projects a full account response into the
// compact shape used by the paginated admin account list. Keeping this
// projection separate from Account preserves the existing detail API.
func AccountListItemFromAccount(a *Account) *AccountListItem {
	if a == nil {
		return nil
	}
	return &AccountListItem{
		ID: a.ID, Name: a.Name, Notes: a.Notes, Platform: a.Platform, Type: a.Type,
		Credentials: a.Credentials, CredentialsStatus: a.CredentialsStatus, Extra: a.Extra,
		OllamaCloudUsage: a.OllamaCloudUsage, CodexTurnTickets: a.CodexTurnTickets,
		ProxyID: a.ProxyID, ProxyFallbackOriginID: a.ProxyFallbackOriginID, ProxyFallbackOriginName: a.ProxyFallbackOriginName,
		Concurrency: a.Concurrency, LoadFactor: a.LoadFactor, Priority: a.Priority, RateMultiplier: a.RateMultiplier,
		Status: a.Status, ErrorMessage: a.ErrorMessage, LastUsedAt: a.LastUsedAt, ExpiresAt: a.ExpiresAt,
		AutoPauseOnExpired: a.AutoPauseOnExpired, CreatedAt: a.CreatedAt, UpdatedAt: a.UpdatedAt,
		Schedulable: a.Schedulable, RateLimitedAt: a.RateLimitedAt, RateLimitResetAt: a.RateLimitResetAt,
		OverloadUntil: a.OverloadUntil, TempUnschedulableUntil: a.TempUnschedulableUntil,
		TempUnschedulableReason: a.TempUnschedulableReason, SessionWindowStart: a.SessionWindowStart,
		SessionWindowEnd: a.SessionWindowEnd, SessionWindowStatus: a.SessionWindowStatus,
		WindowCostLimit: a.WindowCostLimit, WindowCostStickyReserve: a.WindowCostStickyReserve,
		MaxSessions: a.MaxSessions, SessionIdleTimeoutMin: a.SessionIdleTimeoutMin, BaseRPM: a.BaseRPM,
		RPMStrategy: a.RPMStrategy, RPMStickyBuffer: a.RPMStickyBuffer, UserMsgQueueMode: a.UserMsgQueueMode,
		EnableTLSFingerprint: a.EnableTLSFingerprint, TLSFingerprintProfileID: a.TLSFingerprintProfileID,
		EnableSessionIDMasking: a.EnableSessionIDMasking, CacheTTLOverrideEnabled: a.CacheTTLOverrideEnabled,
		CacheTTLOverrideTarget: a.CacheTTLOverrideTarget, CustomBaseURLEnabled: a.CustomBaseURLEnabled,
		CustomBaseURL: a.CustomBaseURL, QuotaLimit: a.QuotaLimit, QuotaUsed: a.QuotaUsed,
		QuotaDailyLimit: a.QuotaDailyLimit, QuotaDailyUsed: a.QuotaDailyUsed, QuotaWeeklyLimit: a.QuotaWeeklyLimit,
		QuotaWeeklyUsed: a.QuotaWeeklyUsed, QuotaDailyResetMode: a.QuotaDailyResetMode,
		QuotaDailyResetHour: a.QuotaDailyResetHour, QuotaWeeklyResetMode: a.QuotaWeeklyResetMode,
		QuotaWeeklyResetDay: a.QuotaWeeklyResetDay, QuotaWeeklyResetHour: a.QuotaWeeklyResetHour,
		QuotaResetTimezone: a.QuotaResetTimezone, QuotaDailyResetAt: a.QuotaDailyResetAt,
		QuotaWeeklyResetAt: a.QuotaWeeklyResetAt, QuotaNotifyDailyEnabled: a.QuotaNotifyDailyEnabled,
		QuotaNotifyDailyThreshold: a.QuotaNotifyDailyThreshold, QuotaNotifyWeeklyEnabled: a.QuotaNotifyWeeklyEnabled,
		QuotaNotifyWeeklyThreshold: a.QuotaNotifyWeeklyThreshold, QuotaNotifyTotalEnabled: a.QuotaNotifyTotalEnabled,
		QuotaNotifyTotalThreshold: a.QuotaNotifyTotalThreshold, ParentAccountID: a.ParentAccountID,
		QuotaDimension: a.QuotaDimension, ParentEmail: a.ParentEmail, ParentPlanType: a.ParentPlanType,
		ParentPrivacyMode: a.ParentPrivacyMode, ParentSubscriptionExpiresAt: a.ParentSubscriptionExpiresAt,
		ParentChatGPTAccountID: a.ParentChatGPTAccountID, Proxy: a.Proxy, GroupIDs: a.GroupIDs,
	}
}

func timeToUnixSeconds(value *time.Time) *int64 {
	if value == nil {
		return nil
	}
	ts := value.Unix()
	return &ts
}

func AccountGroupFromService(ag *service.AccountGroup) *AccountGroup {
	if ag == nil {
		return nil
	}
	return &AccountGroup{
		AccountID: ag.AccountID,
		GroupID:   ag.GroupID,
		Priority:  ag.Priority,
		CreatedAt: ag.CreatedAt,
		Account:   AccountFromServiceShallow(ag.Account),
		Group:     GroupFromServiceShallow(ag.Group),
	}
}

func ProxyFromService(p *service.Proxy) *Proxy {
	if p == nil {
		return nil
	}
	return &Proxy{
		ID:             p.ID,
		Name:           p.Name,
		Protocol:       p.Protocol,
		Host:           p.Host,
		Port:           p.Port,
		Username:       p.Username,
		Status:         p.Status,
		CreatedAt:      p.CreatedAt,
		UpdatedAt:      p.UpdatedAt,
		ExpiresAt:      p.ExpiresAt,
		FallbackMode:   p.FallbackMode,
		BackupProxyID:  p.BackupProxyID,
		ExpiryWarnDays: p.ExpiryWarnDays,
	}
}

func ProxyWithAccountCountFromService(p *service.ProxyWithAccountCount) *ProxyWithAccountCount {
	if p == nil {
		return nil
	}
	return &ProxyWithAccountCount{
		Proxy:          *ProxyFromService(&p.Proxy),
		AccountCount:   p.AccountCount,
		LatencyMs:      p.LatencyMs,
		LatencyStatus:  p.LatencyStatus,
		LatencyMessage: p.LatencyMessage,
		IPAddress:      p.IPAddress,
		Country:        p.Country,
		CountryCode:    p.CountryCode,
		Region:         p.Region,
		City:           p.City,
		QualityStatus:  p.QualityStatus,
		QualityScore:   p.QualityScore,
		QualityGrade:   p.QualityGrade,
		QualitySummary: p.QualitySummary,
		QualityChecked: p.QualityChecked,
		LatencyChecked: p.LatencyChecked,
	}
}

// ProxyFromServiceAdmin converts a service Proxy to AdminProxy DTO for admin users.
// It includes the password field - user-facing endpoints must not use this.
func ProxyFromServiceAdmin(p *service.Proxy) *AdminProxy {
	if p == nil {
		return nil
	}
	base := ProxyFromService(p)
	if base == nil {
		return nil
	}
	return &AdminProxy{
		Proxy:    *base,
		Password: p.Password,
	}
}

// ProxyWithAccountCountFromServiceAdmin converts a service ProxyWithAccountCount to AdminProxyWithAccountCount DTO.
// It includes the password field - user-facing endpoints must not use this.
func ProxyWithAccountCountFromServiceAdmin(p *service.ProxyWithAccountCount) *AdminProxyWithAccountCount {
	if p == nil {
		return nil
	}
	admin := ProxyFromServiceAdmin(&p.Proxy)
	if admin == nil {
		return nil
	}
	return &AdminProxyWithAccountCount{
		AdminProxy:     *admin,
		AccountCount:   p.AccountCount,
		LatencyMs:      p.LatencyMs,
		LatencyStatus:  p.LatencyStatus,
		LatencyMessage: p.LatencyMessage,
		IPAddress:      p.IPAddress,
		Country:        p.Country,
		CountryCode:    p.CountryCode,
		Region:         p.Region,
		City:           p.City,
		QualityStatus:  p.QualityStatus,
		QualityScore:   p.QualityScore,
		QualityGrade:   p.QualityGrade,
		QualitySummary: p.QualitySummary,
		QualityChecked: p.QualityChecked,
		LatencyChecked: p.LatencyChecked,
	}
}

func ProxyAccountSummaryFromService(a *service.ProxyAccountSummary) *ProxyAccountSummary {
	if a == nil {
		return nil
	}
	return &ProxyAccountSummary{
		ID:       a.ID,
		Name:     a.Name,
		Platform: a.Platform,
		Type:     a.Type,
		Notes:    a.Notes,
	}
}

func RedeemCodeFromService(rc *service.RedeemCode) *RedeemCode {
	if rc == nil {
		return nil
	}
	out := redeemCodeFromServiceBase(rc)
	return &out
}

// ApplyRedeemInvoiceEnrichment attaches main-site invoice eligibility, CNY face value,
// and active invoice summary onto a user-facing RedeemCode DTO.
func ApplyRedeemInvoiceEnrichment(out *RedeemCode, enrichment invoice.RedeemInvoiceEnrichment) {
	if out == nil {
		return
	}
	if enrichment.Invoice != nil {
		copied := *enrichment.Invoice
		out.Invoice = &copied
	} else {
		out.Invoice = nil
	}
	out.InvoiceEligible = enrichment.InvoiceEligible
	if enrichment.InvoiceAmountCNY != nil {
		amt := *enrichment.InvoiceAmountCNY
		out.InvoiceAmountCNY = &amt
	} else {
		out.InvoiceAmountCNY = nil
	}
}

// RedeemCodeFromServiceAdmin converts a service RedeemCode to DTO for admin users.
// It includes notes - user-facing endpoints must not use this.
func RedeemCodeFromServiceAdmin(rc *service.RedeemCode) *AdminRedeemCode {
	if rc == nil {
		return nil
	}
	return &AdminRedeemCode{
		RedeemCode: redeemCodeFromServiceBase(rc),
		Notes:      rc.Notes,
		SourceRef:  rc.SourceRef,
	}
}

// SanitizeAdminRedeemCodes 是幂等重放路径的兜底：本版本之前的 journal 里可能
// 存过完整明文 code（生成接口当时把明文写进了重放存储）。重放一律重新掩码，
// 绝不因为「那是历史数据」就把明文转发出去。
func SanitizeAdminRedeemCodes(codes []AdminRedeemCode) []AdminRedeemCode {
	if len(codes) == 0 {
		return codes
	}
	out := make([]AdminRedeemCode, 0, len(codes))
	for i := range codes {
		row := codes[i]
		maskSource := row.CodePrefix
		if maskSource == "" {
			maskSource = row.Code
		}
		row.Code = service.MaskRedeemCodePrefix(maskSource)
		out = append(out, row)
	}
	return out
}

// SanitizeAdminRedeemCode 是单条的同一兜底（create-and-redeem 重放用）。
func SanitizeAdminRedeemCode(row *AdminRedeemCode) *AdminRedeemCode {
	if row == nil {
		return nil
	}
	sanitized := SanitizeAdminRedeemCodes([]AdminRedeemCode{*row})
	return &sanitized[0]
}

func redeemCodeFromServiceBase(rc *service.RedeemCode) RedeemCode {
	out := RedeemCode{
		ID:   rc.ID,
		Code: rc.DisplayCode(),
		// 前缀只对「真实卡密」有意义；合成展示行（返利流水）没有凭据前缀。
		CodePrefix:             displayPrefixForDTO(rc),
		Type:                   rc.Type,
		Value:                  rc.Value,
		Status:                 rc.Status,
		UsedBy:                 rc.UsedBy,
		UsedAt:                 rc.UsedAt,
		CreatedAt:              rc.CreatedAt,
		ExpiresAt:              rc.ExpiresAt,
		GroupID:                rc.GroupID,
		ValidityDays:           rc.ValidityDays,
		User:                   UserFromServiceShallow(rc.User),
		Group:                  GroupFromServiceShallow(rc.Group),
		SubsiteID:              rc.SubsiteID,
		NewBalance:             rc.NewBalance,
		NewSubsiteBonusBalance: rc.NewSubsiteBonusBalance,
		NewConcurrency:         rc.NewConcurrency,
	}
	if rc.Type == service.RedeemTypeSubsiteBonus && rc.NewSubsiteBonusBalance != nil {
		out.Message = "Bonus balance redeemed successfully"
	}
	if rc.IsExpired() {
		out.Status = service.StatusExpired
	}

	// For admin_balance/admin_concurrency types, include notes so users can see
	// why they were charged or credited by admin. crypto_revoke and invoice fee rows
	// use notes as the human-readable reason in the user's own balance history.
	if (rc.Type == service.RedeemTypeCryptoRevoke ||
		rc.Type == service.RedeemTypeInvoiceFee ||
		rc.Type == service.RedeemTypeInvoiceFeeRefund ||
		rc.Type == "admin_balance" ||
		rc.Type == "admin_concurrency") && rc.Notes != "" {
		out.Notes = &rc.Notes
	}

	return out
}

// displayPrefixForDTO 只在真实卡密上返回前缀；合成展示行（SyntheticCode）的
// code 是 AFF-<id> 这类非凭据标签，不需要也不应该再带一个「前缀」。
func displayPrefixForDTO(rc *service.RedeemCode) string {
	if rc == nil || rc.SyntheticCode {
		return ""
	}
	return rc.DisplayPrefix()
}

// GeneratedRedeemCodeFromService 把「刚生成的卡密」转成一次性响应 DTO。
//
// 只允许 Generate handler 在首次执行（非幂等重放）时调用；它会把明文写进响应。
func GeneratedRedeemCodeFromService(rc *service.RedeemCode) *GeneratedRedeemCode {
	if rc == nil {
		return nil
	}
	return &GeneratedRedeemCode{
		ID:           rc.ID,
		Code:         rc.Code,
		CodePrefix:   rc.DisplayPrefix(),
		Type:         rc.Type,
		Value:        rc.Value,
		Status:       rc.Status,
		CreatedAt:    rc.CreatedAt,
		ExpiresAt:    rc.ExpiresAt,
		GroupID:      rc.GroupID,
		ValidityDays: rc.ValidityDays,
	}
}

// AccountSummaryFromService returns a minimal AccountSummary for usage log display.
// Only includes ID, Name, and canonicalized non-sensitive UpstreamHost - never Credentials or Proxy.
func AccountSummaryFromService(a *service.Account) *AccountSummary {
	if a == nil {
		return nil
	}
	return &AccountSummary{
		ID:           a.ID,
		Name:         a.Name,
		UpstreamHost: service.ExtractAccountUpstreamHostDisplay(a),
	}
}

func usageLogFromServiceUser(l *service.UsageLog) UsageLog {
	// 普通用户 DTO：严禁包含管理员字段（例如 account_rate_multiplier、account、upstream_model）。
	requestType := l.EffectiveRequestType()
	stream, openAIWSMode := service.ApplyLegacyRequestFields(requestType, l.Stream, l.OpenAIWSMode)
	requestedModel := l.RequestedModel
	if requestedModel == "" {
		requestedModel = l.Model
	}
	out := UsageLog{
		ID:                        l.ID,
		UserID:                    l.UserID,
		APIKeyID:                  l.APIKeyID,
		RequestID:                 l.RequestID,
		ResponseRequestID:         l.ResponseRequestID,
		ClientRequestID:           l.ClientRequestID,
		ResponseMsgID:             l.ResponseMsgID,
		Model:                     requestedModel,
		ServiceTier:               l.ServiceTier,
		ServiceTierMultiplier:     l.ServiceTierMultiplier,
		ReasoningEffort:           userFacingReasoningEffort(l),
		InboundEndpoint:           l.InboundEndpoint,
		GroupID:                   l.GroupID,
		SubscriptionID:            l.SubscriptionID,
		TeamID:                    l.TeamID,
		InputTokens:               l.InputTokens,
		OutputTokens:              l.OutputTokens,
		CacheCreationTokens:       l.CacheCreationTokens,
		CacheReadTokens:           l.CacheReadTokens,
		CacheCreation5mTokens:     l.CacheCreation5mTokens,
		CacheCreation1hTokens:     l.CacheCreation1hTokens,
		InputCost:                 l.InputCost,
		OutputCost:                l.OutputCost,
		CacheCreationCost:         l.CacheCreationCost,
		CacheReadCost:             l.CacheReadCost,
		TotalCost:                 l.TotalCost,
		ActualCost:                l.ActualCost,
		RateMultiplier:            l.RateMultiplier,
		LongContextBillingApplied: l.LongContextBillingApplied,
		BillingType:               l.BillingType,
		RequestType:               requestType.String(),
		Stream:                    stream,
		OpenAIWSMode:              openAIWSMode,
		NativeCompactionV2:        l.NativeCompactionV2,
		DurationMs:                l.DurationMs,
		FirstTokenMs:              l.FirstTokenMs,
		ImageCount:                l.ImageCount,
		ImageSize:                 l.ImageSize,
		ImageInputSize:            l.ImageInputSize,
		ImageOutputSize:           l.ImageOutputSize,
		ImageInputTokens:          l.ImageInputTokens,
		ImageInputCost:            l.ImageInputCost,
		ImageOutputTokens:         l.ImageOutputTokens,
		ImageOutputCost:           l.ImageOutputCost,
		ImageSizeSource:           l.ImageSizeSource,
		ImageSizeBreakdown:        l.ImageSizeBreakdown,
		MediaType:                 l.MediaType,
		UserAgent:                 l.UserAgent,
		IPAddress:                 l.IPAddress,
		SessionID:                 l.SessionID,
		CacheTTLOverridden:        l.CacheTTLOverridden,
		BillingMode:               l.BillingMode,
		CreatedAt:                 l.CreatedAt,
	}
	applyUsageLogAssociations(&out, l)
	return out
}

// applyUsageLogAssociations fills either the full association objects (user
// endpoints, single-row admin reads) or the compact summaries used by large
// list pages. Compact mode keeps full Group pricing maps, API key secrets and
// subscription objects out of every row.
func applyUsageLogAssociations(out *UsageLog, l *service.UsageLog) {
	if out == nil || l == nil {
		return
	}
	if l.AssociationsCompact {
		if l.User != nil {
			out.UserSummary = &UsageUserSummary{
				ID:        l.User.ID,
				Email:     l.User.Email,
				Username:  l.User.Username,
				DeletedAt: l.User.DeletedAt,
			}
		}
		if l.APIKey != nil {
			out.APIKeySummary = &UsageAPIKeySummary{ID: l.APIKey.ID, Name: l.APIKey.Name}
		}
		if l.Group != nil {
			out.GroupSummary = &UsageGroupSummary{ID: l.Group.ID, Name: l.Group.Name}
		}
		if l.AccountNameOnly && l.Account != nil {
			out.AccountSummary = AccountSummaryFromService(l.Account)
		}
		if l.Subscription != nil {
			out.SubscriptionSummary = &UsageSubscriptionSummary{
				ID:      l.Subscription.ID,
				UserID:  l.Subscription.UserID,
				GroupID: l.Subscription.GroupID,
				Status:  l.Subscription.Status,
			}
		}
		return
	}
	out.User = UserFromServiceShallow(l.User)
	out.APIKey = APIKeyFromService(l.APIKey)
	out.Group = GroupFromServiceShallow(l.Group)
	out.Subscription = UserSubscriptionFromService(l.Subscription)
}

// UsageLogFromService converts a service UsageLog to DTO for regular users.
// It excludes admin-only account/upstream internals while keeping user billing and request metadata.
func UsageLogFromService(l *service.UsageLog) *UsageLog {
	if l == nil {
		return nil
	}
	u := usageLogFromServiceUser(l)
	// Defense in depth: regular user DTO must never expose upstream account metadata or other users' balances.
	u.AccountSummary = nil
	if u.UserSummary != nil {
		u.UserSummary.Balance = nil
		u.UserSummary.BonusBalance = nil
	}
	return &u
}

// ApplyResponseModel fills ResponseModel with the final response model of l
// (upstream_response_model → upstream_model → model). It is left empty when the
// final model equals the client-facing requested model, so users only ever see
// "requested model" and "final response model", never the mapping chain.
func (u *UsageLog) ApplyResponseModel(l *service.UsageLog) {
	if u == nil || l == nil {
		return
	}
	var final string
	if l.UpstreamResponseModel != nil {
		final = strings.TrimSpace(*l.UpstreamResponseModel)
	}
	if final == "" && l.UpstreamModel != nil {
		final = strings.TrimSpace(*l.UpstreamModel)
	}
	if final == "" {
		final = strings.TrimSpace(l.Model)
	}
	if final == "" || final == u.Model {
		u.ResponseModel = nil
		return
	}
	u.ResponseModel = &final
}

// UsageLogFromServiceAdmin converts a service UsageLog to DTO for admin users.
// It includes minimal Account info (ID, Name only) and IP address.
func UsageLogFromServiceAdmin(l *service.UsageLog) *AdminUsageLog {
	if l == nil {
		return nil
	}
	usageLog := usageLogFromServiceUser(l)
	usageLog.UpstreamEndpoint = l.UpstreamEndpoint
	if usageLog.UserSummary != nil && l.User != nil {
		bal := l.User.Balance
		usageLog.UserSummary.Balance = &bal
	}
	return &AdminUsageLog{
		UsageLog:                usageLog,
		AccountID:               l.AccountID,
		UpstreamModel:           l.UpstreamModel,
		UpstreamReasoningEffort: adminUpstreamReasoningEffort(l),
		UpstreamResponseModel:   l.UpstreamResponseModel,
		UpstreamModelMismatch:   l.UpstreamModelMismatch,
		ChannelID:               l.ChannelID,
		ModelMappingChain:       l.ModelMappingChain,
		UpstreamRequestID:       l.UpstreamRequestID,
		BillingTier:             l.BillingTier,
		AccountRateMultiplier:   l.AccountRateMultiplier,
		AccountStatsCost:        l.AccountStatsCost,
		DiagFlags:               l.DiagFlags,
		UpstreamStatusCode:      l.UpstreamStatusCode,
		FailoverAttempts:        l.FailoverAttempts,
		StopReason:              l.StopReason,
		IPAddress:               l.IPAddress,
		Account:                 AccountSummaryFromService(l.Account),
	}
}

func userFacingReasoningEffort(l *service.UsageLog) *string {
	if l == nil {
		return nil
	}
	if requested := strings.TrimSpace(derefString(l.RequestedReasoningEffort)); requested != "" {
		return &requested
	}
	return l.ReasoningEffort
}

func adminUpstreamReasoningEffort(l *service.UsageLog) *string {
	if l == nil {
		return nil
	}
	forwarded := strings.TrimSpace(derefString(l.ReasoningEffort))
	if forwarded == "" {
		return nil
	}
	requested := userFacingReasoningEffort(l)
	if requested != nil && service.NormalizeMaxReasoningEffort(*requested) == service.NormalizeMaxReasoningEffort(forwarded) {
		return nil
	}
	return &forwarded
}

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func UsageCleanupTaskFromService(task *service.UsageCleanupTask) *UsageCleanupTask {
	if task == nil {
		return nil
	}
	return &UsageCleanupTask{
		ID:     task.ID,
		Status: task.Status,
		Filters: UsageCleanupFilters{
			StartTime:             task.Filters.StartTime,
			EndTime:               task.Filters.EndTime,
			UserID:                task.Filters.UserID,
			APIKeyID:              task.Filters.APIKeyID,
			AccountID:             task.Filters.AccountID,
			GroupID:               task.Filters.GroupID,
			Model:                 task.Filters.Model,
			RequestID:             task.Filters.RequestID,
			RequestType:           requestTypeStringPtr(task.Filters.RequestType),
			Stream:                task.Filters.Stream,
			NativeCompactionV2:    task.Filters.NativeCompactionV2,
			BillingType:           task.Filters.BillingType,
			BillingMode:           task.Filters.BillingMode,
			UpstreamModelMismatch: task.Filters.UpstreamModelMismatch,
		},
		CreatedBy:    task.CreatedBy,
		DeletedRows:  task.DeletedRows,
		ErrorMessage: task.ErrorMsg,
		CanceledBy:   task.CanceledBy,
		CanceledAt:   task.CanceledAt,
		StartedAt:    task.StartedAt,
		FinishedAt:   task.FinishedAt,
		CreatedAt:    task.CreatedAt,
		UpdatedAt:    task.UpdatedAt,
	}
}

func UsageCleanupPreviewFromService(preview *service.UsageCleanupPreview) *UsageCleanupPreview {
	if preview == nil {
		return nil
	}
	return &UsageCleanupPreview{
		MatchedRows:  preview.MatchedRows,
		Truncated:    preview.Truncated,
		MaxRangeDays: preview.MaxRangeDays,
		StartTime:    preview.StartTime,
		EndTime:      preview.EndTime,
	}
}

func requestTypeStringPtr(requestType *int16) *string {
	if requestType == nil {
		return nil
	}
	value := service.RequestTypeFromInt16(*requestType).String()
	return &value
}

func SettingFromService(s *service.Setting) *Setting {
	if s == nil {
		return nil
	}
	return &Setting{
		ID:        s.ID,
		Key:       s.Key,
		Value:     s.Value,
		UpdatedAt: s.UpdatedAt,
	}
}

func UserSubscriptionFromService(sub *service.UserSubscription) *UserSubscription {
	if sub == nil {
		return nil
	}
	out := userSubscriptionFromServiceBase(sub)
	return &out
}

// UserSubscriptionFromServiceAdmin converts a service UserSubscription to DTO for admin users.
// It includes assignment metadata and notes.
func UserSubscriptionFromServiceAdmin(sub *service.UserSubscription) *AdminUserSubscription {
	if sub == nil {
		return nil
	}
	return &AdminUserSubscription{
		UserSubscription: userSubscriptionFromServiceBase(sub),
		AssignedBy:       sub.AssignedBy,
		AssignedAt:       sub.AssignedAt,
		Notes:            sub.Notes,
		AssignedByUser:   UserFromServiceShallow(sub.AssignedByUser),
	}
}

func userSubscriptionFromServiceBase(sub *service.UserSubscription) UserSubscription {
	return UserSubscription{
		ID:                 sub.ID,
		UserID:             sub.UserID,
		GroupID:            sub.GroupID,
		StartsAt:           sub.StartsAt,
		ExpiresAt:          sub.ExpiresAt,
		Status:             sub.Status,
		DailyWindowStart:   sub.DailyWindowStart,
		NextDailyResetAt:   sub.NextDailyResetAtAt(time.Now()),
		WeeklyWindowStart:  sub.WeeklyWindowStart,
		MonthlyWindowStart: sub.MonthlyWindowStart,
		DailyUsageUSD:      sub.DailyUsageUSD,
		WeeklyUsageUSD:     sub.WeeklyUsageUSD,
		MonthlyUsageUSD:    sub.MonthlyUsageUSD,
		CreatedAt:          sub.CreatedAt,
		UpdatedAt:          sub.UpdatedAt,
		RevokedAt:          sub.DeletedAt,
		User:               UserFromServiceShallow(sub.User),
		Group:              GroupFromServiceShallow(sub.Group),
	}
}

func BulkAssignResultFromService(r *service.BulkAssignResult) *BulkAssignResult {
	if r == nil {
		return nil
	}
	subs := make([]AdminUserSubscription, 0, len(r.Subscriptions))
	for i := range r.Subscriptions {
		subs = append(subs, *UserSubscriptionFromServiceAdmin(&r.Subscriptions[i]))
	}
	statuses := make(map[string]string, len(r.Statuses))
	for userID, status := range r.Statuses {
		statuses[strconv.FormatInt(userID, 10)] = status
	}
	return &BulkAssignResult{
		SuccessCount:  r.SuccessCount,
		CreatedCount:  r.CreatedCount,
		ReusedCount:   r.ReusedCount,
		FailedCount:   r.FailedCount,
		Subscriptions: subs,
		Errors:        r.Errors,
		Statuses:      statuses,
	}
}

func PromoCodeFromService(pc *service.PromoCode) *PromoCode {
	if pc == nil {
		return nil
	}
	return &PromoCode{
		ID:          pc.ID,
		Code:        pc.Code,
		BonusAmount: pc.BonusAmount,
		MaxUses:     pc.MaxUses,
		UsedCount:   pc.UsedCount,
		Status:      pc.Status,
		ExpiresAt:   pc.ExpiresAt,
		Notes:       pc.Notes,
		CreatedAt:   pc.CreatedAt,
		UpdatedAt:   pc.UpdatedAt,
	}
}

func PromoCodeUsageFromService(u *service.PromoCodeUsage) *PromoCodeUsage {
	if u == nil {
		return nil
	}
	return &PromoCodeUsage{
		ID:          u.ID,
		PromoCodeID: u.PromoCodeID,
		UserID:      u.UserID,
		BonusAmount: u.BonusAmount,
		UsedAt:      u.UsedAt,
		User:        UserFromServiceShallow(u.User),
	}
}
