package handler

import (
	"context"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"
)

const defaultPlazaAnonSnapshotTTL = 30 * time.Second

type plazaAnonCacheKey struct {
	tenantKey         string
	tenantDomain      string
	tenantDesc        string
	mainDesc          string
	plazaVersion      uint64
	gqcVersion        uint64
	subsitePricingGen uint64
	subsiteTenantGen  uint64
}

func (k plazaAnonCacheKey) flightKey() string {
	return buildUnambiguousFlightKey(
		k.tenantKey,
		k.tenantDomain,
		strconv.FormatUint(k.plazaVersion, 10),
		strconv.FormatUint(k.gqcVersion, 10),
		strconv.FormatUint(k.subsitePricingGen, 10),
		strconv.FormatUint(k.subsiteTenantGen, 10),
		k.tenantDesc,
		k.mainDesc,
	)
}

type plazaAnonBuildResult struct {
	snap     *precompressedJSONSnapshot
	degraded bool
}

type cachedPlazaSnapshot struct {
	snap      *precompressedJSONSnapshot
	expiresAt time.Time
}

// ModelPlazaHandler 处理「模型广场」查询。
//
// 广场路由挂 OptionalJWT 中间件：匿名可访问（除非 require_auth 开启），带 token 则
// 识别用户。可见性规则（橱窗语义，与「可用渠道」的可绑定语义不同）：
//   - 匿名：仅非专属分组（订阅型照常展示）；
//   - 登录：非专属分组 + user_allowed_groups 授权或持有有效订阅的专属分组；
//     若该用户开启了公开分组限制，则公开分组同样需要落在授权集合内。
type ModelPlazaHandler struct {
	plazaService   *service.ModelPlazaService
	apiKeyService  *service.APIKeyService
	settingService *service.SettingService
	gqcService     *service.GroupQualityCheckService

	anonCacheMu  sync.RWMutex
	anonCache    map[plazaAnonCacheKey]*cachedPlazaSnapshot
	anonCacheSF  singleflight.Group
	anonCacheTTL time.Duration
	now          func() time.Time
}

// NewModelPlazaHandler 创建模型广场 handler。
func NewModelPlazaHandler(
	plazaService *service.ModelPlazaService,
	apiKeyService *service.APIKeyService,
	settingService *service.SettingService,
	gqcService *service.GroupQualityCheckService,
) *ModelPlazaHandler {
	return &ModelPlazaHandler{
		plazaService:   plazaService,
		apiKeyService:  apiKeyService,
		settingService: settingService,
		gqcService:     gqcService,
		anonCacheTTL:   defaultPlazaAnonSnapshotTTL,
	}
}

func (h *ModelPlazaHandler) clock() time.Time {
	if h != nil && h.now != nil {
		return h.now()
	}
	return time.Now()
}

func (h *ModelPlazaHandler) effectiveAnonCacheTTL() time.Duration {
	if h == nil || h.anonCacheTTL < 0 {
		return 0
	}
	if h.anonCacheTTL == 0 {
		return defaultPlazaAnonSnapshotTTL
	}
	return h.anonCacheTTL
}

func (h *ModelPlazaHandler) gqcStatusesVersion() uint64 {
	if h == nil || h.gqcService == nil {
		return 0
	}
	return h.gqcService.StatusesCacheVersion()
}

func (h *ModelPlazaHandler) subsitePlazaVersions() (uint64, uint64) {
	if h == nil || h.apiKeyService == nil {
		return 0, 0
	}
	return h.apiKeyService.SubsitePlazaCacheVersions()
}

func buildPlazaAnonCacheKey(
	tenant *service.SubsiteTenant,
	mainDescription string,
	plazaVersion uint64,
	gqcVersion uint64,
	subsitePricingGen uint64,
	subsiteTenantGen uint64,
) plazaAnonCacheKey {
	if tenant != nil && tenant.IsActive() {
		return plazaAnonCacheKey{
			tenantKey:         "subsite:" + strconv.FormatInt(tenant.ID, 10),
			tenantDomain:      strings.TrimSpace(tenant.Domain),
			tenantDesc:        tenant.ModelPlazaDescription,
			plazaVersion:      plazaVersion,
			gqcVersion:        gqcVersion,
			subsitePricingGen: subsitePricingGen,
			subsiteTenantGen:  subsiteTenantGen,
		}
	}
	return plazaAnonCacheKey{
		tenantKey:    "main",
		mainDesc:     mainDescription,
		plazaVersion: plazaVersion,
		gqcVersion:   gqcVersion,
	}
}

func (h *ModelPlazaHandler) getCachedAnonSnapshot(key plazaAnonCacheKey, now time.Time) (*precompressedJSONSnapshot, bool) {
	h.anonCacheMu.RLock()
	entry, ok := h.anonCache[key]
	h.anonCacheMu.RUnlock()
	if !ok || entry == nil || entry.snap == nil || !now.Before(entry.expiresAt) {
		return nil, false
	}
	return entry.snap, true
}

func (h *ModelPlazaHandler) setCachedAnonSnapshot(key plazaAnonCacheKey, snap *precompressedJSONSnapshot, now time.Time, ttl time.Duration) {
	if ttl <= 0 || snap == nil {
		return
	}
	h.anonCacheMu.Lock()
	defer h.anonCacheMu.Unlock()
	if h.anonCache == nil {
		h.anonCache = make(map[plazaAnonCacheKey]*cachedPlazaSnapshot, 8)
	} else if len(h.anonCache) >= defaultPublicSnapshotCacheMaxEntries {
		for existingKey, existing := range h.anonCache {
			staleSubsite := existingKey.tenantKey != "main" && key.tenantKey != "main" &&
				(existingKey.subsitePricingGen != key.subsitePricingGen || existingKey.subsiteTenantGen != key.subsiteTenantGen)
			if existing == nil || !now.Before(existing.expiresAt) ||
				existingKey.plazaVersion != key.plazaVersion ||
				existingKey.gqcVersion != key.gqcVersion ||
				staleSubsite {
				delete(h.anonCache, existingKey)
			}
		}
		if len(h.anonCache) >= defaultPublicSnapshotCacheMaxEntries {
			h.anonCache = make(map[plazaAnonCacheKey]*cachedPlazaSnapshot, 8)
		}
	}
	h.anonCache[key] = &cachedPlazaSnapshot{
		snap:      snap,
		expiresAt: now.Add(ttl),
	}
}

// modelPlazaOfficialPricing 官方参考价（USD per token，与计费目录同源）。
type modelPlazaOfficialPricing struct {
	InputPrice         *float64 `json:"input_price"`
	OutputPrice        *float64 `json:"output_price"`
	CacheWritePrice    *float64 `json:"cache_write_price"`
	CacheWrite1hPrice  *float64 `json:"cache_write_1h_price,omitempty"`
	CacheWrite12hPrice *float64 `json:"cache_write_12h_price,omitempty"`
	CacheReadPrice     *float64 `json:"cache_read_price"`
	// PerRequestPrice 非 token 模型的同单位官方参考价（如 DeepSeek 工具端点官方单价）。
	PerRequestPrice *float64 `json:"per_request_price,omitempty"`
	// Intervals 官方长上下文阶梯，仅多档模型给出。
	Intervals []userPricingIntervalDTO `json:"intervals,omitempty"`
	// Custom 为 true 表示起步价来自分组自定义价卡，而不是官方目录价。
	Custom bool `json:"custom,omitempty"`
	// PricingCurrency 参考价展示币种（"CNY" 或 "USD"）。
	PricingCurrency string `json:"pricing_currency,omitempty"`
}

// modelPlazaTimePricingPeriod 分时倍率时段（配置时区当天 [start, end)）。
type modelPlazaTimePricingPeriod struct {
	StartTime  string  `json:"start_time"`
	EndTime    string  `json:"end_time"`
	Multiplier float64 `json:"multiplier"`
}

// modelPlazaTimePricing 计费会生效的分时倍率（仅倍率 ≠ 1 的时段）。
// WeekdaysOnly 为 true 时时段仅周一至周五生效，周末整天按标准价计费。
type modelPlazaTimePricing struct {
	Timezone     string                        `json:"timezone"`
	WeekdaysOnly bool                          `json:"weekdays_only,omitempty"`
	Periods      []modelPlazaTimePricingPeriod `json:"periods"`
}

// modelPlazaModel 广场模型条目：实收口径展示定价（白名单形态）+ 官方参考价。
type modelPlazaModel struct {
	Name            string                     `json:"name"`
	Platform        string                     `json:"platform"`
	Pricing         *userSupportedModelPricing `json:"pricing"`
	OfficialPricing *modelPlazaOfficialPricing `json:"official_pricing"`
	// PricingCurrency 展示币种："CNY"（国产人民币 1:1 直扣）或 "USD"。
	PricingCurrency string `json:"pricing_currency,omitempty"`
	// LongContextBasis 多档时的计价基准："whole_request"（整单按档）| "marginal"（仅超出部分）。
	LongContextBasis string `json:"long_context_basis,omitempty"`
	// TimePricing 分时倍率时段，落在时段内的请求整单乘倍率；无分时省略。
	TimePricing *modelPlazaTimePricing `json:"time_pricing,omitempty"`

	// 描述性元数据：与 /v1/models 同源（models.dev + 首方权威覆盖）。
	// 元数据目录不可用或模型无法解析时整块省略，前端只展示定价（不报错）。
	Description      string   `json:"description,omitempty"`
	ContextWindow    int64    `json:"context_window,omitempty"`
	MaxOutputTokens  int64    `json:"max_output_tokens,omitempty"`
	InputModalities  []string `json:"input_modalities,omitempty"`
	OutputModalities []string `json:"output_modalities,omitempty"`
	Reasoning        *bool    `json:"reasoning,omitempty"`
	ToolCall         *bool    `json:"tool_call,omitempty"`
	Family           string   `json:"family,omitempty"`
	ReleaseDate      string   `json:"release_date,omitempty"`
}

// modelPlazaGroup 广场分组条目（白名单字段）。
type modelPlazaGroup struct {
	ID                 int64    `json:"id"`
	Name               string   `json:"name"`
	Description        string   `json:"description"`
	Platform           string   `json:"platform"`
	SubscriptionType   string   `json:"subscription_type"`
	RateMultiplier     float64  `json:"rate_multiplier"`
	UserRateMultiplier *float64 `json:"user_rate_multiplier,omitempty"`
	PeakRateEnabled    bool     `json:"peak_rate_enabled"`
	PeakStart          string   `json:"peak_start"`
	PeakEnd            string   `json:"peak_end"`
	PeakRateMultiplier float64  `json:"peak_rate_multiplier"`
	IsExclusive        bool     `json:"is_exclusive"`
	// 生图独立倍率：为 true 时图片计费模型的实付倍率取 ImageRateMultiplier，
	// 不取分组/用户专属倍率。
	ImageRateIndependent bool    `json:"image_rate_independent"`
	ImageRateMultiplier  float64 `json:"image_rate_multiplier"`
	// 视频独立倍率：为 true 时视频按秒计费模型的实付倍率取 VideoRateMultiplier，
	// 不取分组/用户专属倍率。
	VideoRateIndependent bool    `json:"video_rate_independent"`
	VideoRateMultiplier  float64 `json:"video_rate_multiplier"`
	// 工具端点独立倍率：为 true 时 DeepSeek 工具端点的实付倍率取 ToolRateMultiplier，
	// 不取分组/用户专属倍率。
	ToolRateIndependent bool    `json:"tool_rate_independent"`
	ToolRateMultiplier  float64 `json:"tool_rate_multiplier"`
	// 分组是否启用长上下文阶梯计费；关闭时模型实付列只展示最低档/基础价。
	LongContextPricingEnabled bool              `json:"long_context_pricing_enabled"`
	CCSPreferredModel         string            `json:"ccs_preferred_model,omitempty"`
	WalletMode                string            `json:"wallet_mode,omitempty"`
	SortOrder                 *int              `json:"sort_order,omitempty"`
	PricingCurrency           string            `json:"pricing_currency,omitempty"`
	Models                    []modelPlazaModel `json:"models"`
	// QualityStatus 分组降智检测状态：healthy（近 1h 探测正常）/ suspect（降智占比≥50%）/
	// unknown（未开启检测或无数据）；未开启检测的分组省略。
	QualityStatus string `json:"quality_status,omitempty"`
}

// modelPlazaResponse 广场页响应。
type modelPlazaResponse struct {
	Description       string            `json:"description"`
	CustomDescription bool              `json:"custom_description,omitempty"`
	Groups            []modelPlazaGroup `json:"groups"`
}

// Get 返回模型广场数据。
// GET /api/v1/model-plaza
func (h *ModelPlazaHandler) Get(c *gin.Context) {
	if h.settingService == nil {
		response.NotFound(c, "Model plaza is not enabled")
		return
	}
	rt := h.settingService.GetModelPlazaRuntime(c.Request.Context())
	if !rt.Enabled {
		response.NotFound(c, "Model plaza is not enabled")
		return
	}

	subject, authed := middleware.GetAuthSubjectFromContext(c)
	if rt.RequireAuth && !authed {
		response.Unauthorized(c, "Authentication required")
		return
	}
	if h.plazaService == nil {
		response.NotFound(c, "Model plaza is not enabled")
		return
	}

	middleware.AppendVaryHeader(c, "Host")
	middleware.AppendVaryHeader(c, "Authorization")
	middleware.AppendVaryHeader(c, "X-API-Key")
	middleware.AppendVaryHeader(c, "Accept-Encoding")

	ctx := c.Request.Context()
	tenant, _ := service.SubsiteTenantFromContext(ctx)

	// 匿名视图：按租户（main vs subsite:<id>）缓存 30s 预序列化 + 预压缩快照，
	// 支持 If-None-Match -> 304 与 Accept-Encoding: gzip，热路径 0 DB 查询。
	if !authed {
		ttl := h.effectiveAnonCacheTTL()
		if ttl > 0 && h.plazaService.CacheEnabled() {
			plazaVer := h.plazaService.CacheVersion()
			gqcVer := h.gqcStatusesVersion()
			var subsitePricingGen, subsiteTenantGen uint64
			if tenant != nil && tenant.IsActive() {
				subsitePricingGen, subsiteTenantGen = h.subsitePlazaVersions()
			}
			key := buildPlazaAnonCacheKey(tenant, rt.Description, plazaVer, gqcVer, subsitePricingGen, subsiteTenantGen)
			now := h.clock()
			if snap, ok := h.getCachedAnonSnapshot(key, now); ok {
				c.Header("Cache-Control", "public, max-age=30")
				writePrecompressedJSONSnapshot(c, snap)
				return
			}
			ch := h.anonCacheSF.DoChan(key.flightKey(), func() (any, error) {
				if snap, ok := h.getCachedAnonSnapshot(key, h.clock()); ok {
					return plazaAnonBuildResult{snap: snap}, nil
				}
				loadCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), defaultPublicSnapshotBuildLoadTimeout)
				defer cancel()
				payload, degraded, loadErr := h.buildAnonymousPlazaResponse(loadCtx, rt, tenant)
				if loadErr != nil {
					return nil, loadErr
				}
				snap, snapErr := buildPrecompressedJSONSnapshot(payload)
				if snapErr != nil {
					return nil, snapErr
				}
				subsiteVersionsUnchanged := true
				if tenant != nil && tenant.IsActive() {
					afterSubsitePricingGen, afterSubsiteTenantGen := h.subsitePlazaVersions()
					subsiteVersionsUnchanged = afterSubsitePricingGen == subsitePricingGen &&
						afterSubsiteTenantGen == subsiteTenantGen
				}
				if !degraded &&
					subsiteVersionsUnchanged &&
					h.plazaService.CacheVersion() == plazaVer &&
					h.gqcStatusesVersion() == gqcVer {
					h.setCachedAnonSnapshot(key, snap, h.clock(), ttl)
				}
				return plazaAnonBuildResult{snap: snap, degraded: degraded}, nil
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
				built, ok := res.Val.(plazaAnonBuildResult)
				if !ok || built.snap == nil {
					response.InternalError(c, "Failed to build model plaza snapshot")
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

		payload, degraded, err := h.buildAnonymousPlazaResponse(ctx, rt, tenant)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		if degraded {
			c.Header("Cache-Control", "no-store")
		} else {
			c.Header("Cache-Control", "public, max-age=30")
		}
		writeDynamicJSONWithETagAndGzip(c, payload)
		return
	}

	c.Header("Cache-Control", "private, no-cache")

	var (
		groups               []service.PlazaGroup
		allowedGroups        map[int64]struct{}
		restrictPublicGroups bool
		userRates            map[int64]float64
		qualityStatuses      map[int64]*service.GroupQualityStatus
	)
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		res, loadErr := h.plazaService.ListGroupsReadOnly(gctx)
		if loadErr != nil {
			return loadErr
		}
		groups = res
		return nil
	})
	if h.apiKeyService != nil {
		g.Go(func() error {
			// 可见性数据拿不到时不能静默降级成匿名视图（会错漏专属分组），直接报错。
			allowed, restrict, loadErr := h.apiKeyService.GetUserGroupVisibility(gctx, subject.UserID)
			if loadErr != nil {
				return loadErr
			}
			allowedGroups = allowed
			restrictPublicGroups = restrict
			return nil
		})
		g.Go(func() error {
			rates, loadErr := h.apiKeyService.GetUserGroupRates(gctx, subject.UserID)
			if loadErr != nil {
				// 专属倍率仅是展示增强，失败降级为分组默认倍率。
				slog.Warn("model_plaza_user_rates_failed", "error", loadErr, "user_id", subject.UserID)
				return nil
			}
			userRates = rates
			return nil
		})
	}
	if h.gqcService != nil {
		g.Go(func() error {
			// 降智检测状态仅是展示增强；服务未注入或查询失败时降级为不带徽章。
			statuses, loadErr := h.gqcService.ListGroupStatusesReadOnly(gctx)
			if loadErr != nil {
				slog.Warn("model_plaza_quality_statuses_failed", "error", loadErr)
				return nil
			}
			qualityStatuses = statuses
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		response.ErrorFrom(c, err)
		return
	}

	payload := h.assemblePlazaResponse(ctx, rt, tenant, subject.UserID, groups, allowedGroups, restrictPublicGroups, userRates, qualityStatuses)
	writeDynamicJSONWithETagAndGzip(c, payload)
}

func (h *ModelPlazaHandler) buildAnonymousPlazaResponse(
	ctx context.Context,
	rt service.ModelPlazaRuntime,
	tenant *service.SubsiteTenant,
) (modelPlazaResponse, bool, error) {
	var (
		groups          []service.PlazaGroup
		qualityStatuses map[int64]*service.GroupQualityStatus
		gqcDegraded     bool
	)
	g, gctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		res, loadErr := h.plazaService.ListGroupsReadOnly(gctx)
		if loadErr != nil {
			return loadErr
		}
		groups = res
		return nil
	})
	if h.gqcService != nil {
		g.Go(func() error {
			statuses, loadErr := h.gqcService.ListGroupStatusesReadOnly(gctx)
			if loadErr != nil {
				slog.Warn("model_plaza_quality_statuses_failed", "error", loadErr)
				gqcDegraded = true
				return nil
			}
			qualityStatuses = statuses
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		return modelPlazaResponse{}, false, err
	}

	var hasSelfOpForTenant, hasPlatformGroup bool
	if h.apiKeyService != nil && tenant != nil && tenant.IsActive() {
		for i := range groups {
			pg := &groups[i]
			if pg.IsExclusive || pg.SubscriptionType == service.SubscriptionTypeSubscription {
				continue
			}
			if pg.SubsiteID != nil && *pg.SubsiteID > 0 {
				if *pg.SubsiteID == tenant.ID {
					hasSelfOpForTenant = true
				}
			} else {
				hasPlatformGroup = true
			}
		}
	}
	subsitePricingOK, subsiteDistOK := true, true
	if hasSelfOpForTenant || hasPlatformGroup {
		subsitePricingOK, subsiteDistOK = h.apiKeyService.CheckSubsiteAnonymousPlazaHealth(ctx, tenant, hasPlatformGroup)
	}
	subsiteDegraded := !subsitePricingOK || !subsiteDistOK
	effectiveGroups := groups
	if !subsitePricingOK {
		// Pricing snapshot failed: OverlaySubsiteGroupForTenant would fail-closed on
		// every group; short-circuit to avoid repeating the failing DB lookup per group.
		effectiveGroups = nil
	} else if !subsiteDistOK && tenant != nil && tenant.IsActive() {
		// Distributable-groups map failed: keep only this subsite's own self-operated
		// groups without repeating the failing lookup across platform groups.
		filtered := make([]service.PlazaGroup, 0, len(groups))
		for i := range groups {
			if groups[i].SubsiteID != nil && *groups[i].SubsiteID == tenant.ID {
				filtered = append(filtered, groups[i])
			}
		}
		effectiveGroups = filtered
	}
	return h.assemblePlazaResponse(ctx, rt, tenant, 0, effectiveGroups, nil, false, nil, qualityStatuses), gqcDegraded || subsiteDegraded, nil
}

func (h *ModelPlazaHandler) assemblePlazaResponse(
	ctx context.Context,
	rt service.ModelPlazaRuntime,
	tenant *service.SubsiteTenant,
	userID int64,
	groups []service.PlazaGroup,
	allowedGroups map[int64]struct{},
	restrictPublicGroups bool,
	userRates map[int64]float64,
	qualityStatuses map[int64]*service.GroupQualityStatus,
) modelPlazaResponse {
	visible := filterPlazaVisibleGroups(groups, allowedGroups, restrictPublicGroups)
	description := rt.Description
	descriptionIsSubsite := false
	if h.apiKeyService != nil {
		visible, userRates = h.apiKeyService.FilterAndOverlaySubsitePlazaGroups(
			ctx,
			userID,
			tenant,
			visible,
			allowedGroups,
			userRates,
		)
		if customDesc, ok := h.apiKeyService.ResolveSubsitePlazaDescription(ctx, userID, tenant); ok {
			description = customDesc
			descriptionIsSubsite = true
		} else if h.apiKeyService.IsSubsiteScopedPlazaView(ctx, userID, tenant) {
			// Active subsite or subsite-attributed user with empty subsite description
			// must NEVER fall back to main-site Model Plaza copy (which may contain main brand/URLs).
			description = ""
		}
	} else if tenant != nil && tenant.IsActive() {
		if strings.TrimSpace(tenant.ModelPlazaDescription) != "" {
			description = tenant.ModelPlazaDescription
			descriptionIsSubsite = true
		} else {
			description = ""
		}
	} else {
		filtered := make([]service.PlazaGroup, 0, len(visible))
		for i := range visible {
			if (visible[i].SubsiteID != nil && *visible[i].SubsiteID > 0) || visible[i].SubsiteOnly {
				continue
			}
			filtered = append(filtered, visible[i])
		}
		visible = filtered
	}

	out := make([]modelPlazaGroup, 0, len(visible))
	for i := range visible {
		out = append(out, toModelPlazaGroupDTO(&visible[i], userRates, qualityStatuses))
	}
	return modelPlazaResponse{
		Description:       description,
		CustomDescription: descriptionIsSubsite,
		Groups:            out,
	}
}

// AdminGet 返回全部活跃分组与模型的实收定价，不做用户可见性裁剪。
// 供后台「模型比价」使用：管理员需要看到专属分组，才能比较真实的全量价格。
// GET /api/v1/admin/model-plaza
func (h *ModelPlazaHandler) AdminGet(c *gin.Context) {
	if h.plazaService == nil {
		response.NotFound(c, "Model plaza service is not available")
		return
	}
	var (
		groups          []service.PlazaGroup
		qualityStatuses map[int64]*service.GroupQualityStatus
	)
	g, gctx := errgroup.WithContext(c.Request.Context())
	g.Go(func() error {
		res, loadErr := h.plazaService.ListGroupsReadOnly(gctx)
		if loadErr != nil {
			return loadErr
		}
		groups = res
		return nil
	})
	if h.gqcService != nil {
		g.Go(func() error {
			// 降智检测状态仅是展示增强；查询失败时降级为不带徽章。
			statuses, loadErr := h.gqcService.ListGroupStatusesReadOnly(gctx)
			if loadErr != nil {
				slog.Warn("admin_model_plaza_quality_statuses_failed", "error", loadErr)
				return nil
			}
			qualityStatuses = statuses
			return nil
		})
	}
	if err := g.Wait(); err != nil {
		response.ErrorFrom(c, err)
		return
	}

	out := make([]modelPlazaGroup, 0, len(groups))
	for i := range groups {
		if groups[i].SubsiteID != nil && *groups[i].SubsiteID > 0 {
			continue
		}
		out = append(out, toModelPlazaGroupDTO(&groups[i], nil, qualityStatuses))
	}
	response.Success(c, modelPlazaResponse{Groups: out})
}

// filterPlazaVisibleGroups 按登录态裁剪分组可见性。
// allowedGroups == nil 表示匿名（仅非专属）；非 nil 包含普通授权及有效订阅分组。
// restrictPublicGroups 为 true 时，公开分组也必须落在 allowedGroups 内，否则用户会
// 在广场看到自己实际绑定不了的分组。
func filterPlazaVisibleGroups(
	groups []service.PlazaGroup,
	allowedGroups map[int64]struct{},
	restrictPublicGroups bool,
) []service.PlazaGroup {
	visible := make([]service.PlazaGroup, 0, len(groups))
	for _, g := range groups {
		if g.IsExclusive || (restrictPublicGroups && allowedGroups != nil) {
			if allowedGroups == nil {
				continue
			}
			if _, ok := allowedGroups[g.ID]; !ok {
				continue
			}
		}
		visible = append(visible, g)
	}
	return visible
}

// toModelPlazaGroupDTO 将 service 层广场分组映射为白名单 DTO,并合并用户专属倍率。
func toModelPlazaGroupDTO(g *service.PlazaGroup, userRates map[int64]float64, qualityStatuses map[int64]*service.GroupQualityStatus) modelPlazaGroup {
	models := make([]modelPlazaModel, 0, len(g.Models))
	hasPriced := false
	allModelsCNY := true
	for i := range g.Models {
		m := &g.Models[i]
		pricingDTO := toUserPricing(m.Pricing)
		modelCurrency := service.NormalizeDisplayPricingCurrency(m.PricingCurrency)
		if modelCurrency != service.PricingCurrencyCNY && m.Pricing != nil {
			modelCurrency = m.Pricing.DisplayPricingCurrency()
		}
		if pricingDTO != nil {
			pricingDTO.PricingCurrency = modelCurrency
			hasPriced = true
			if modelCurrency != service.PricingCurrencyCNY {
				allModelsCNY = false
			}
		}
		dto := modelPlazaModel{
			Name:             m.Name,
			Platform:         m.Platform,
			Pricing:          pricingDTO,
			OfficialPricing:  toModelPlazaOfficialPricing(m.OfficialPricing),
			PricingCurrency:  modelCurrency,
			LongContextBasis: string(m.LongContextBasis),
			TimePricing:      toModelPlazaTimePricing(m.TimePricing),
		}
		applyPlazaModelMetadata(&dto, m.Metadata)
		models = append(models, dto)
	}
	groupCurrency := service.PricingCurrencyUSD
	if hasPriced {
		if allModelsCNY {
			groupCurrency = service.PricingCurrencyCNY
		}
	} else if g.PricingCurrency != "" {
		groupCurrency = service.NormalizeDisplayPricingCurrency(g.PricingCurrency)
	}
	walletMode := ""
	isSelfOp := g.IsSelfOperated || (g.SubsiteID != nil && *g.SubsiteID > 0)
	if isSelfOp && g.SelfOperatedFundingMode != nil && strings.TrimSpace(*g.SelfOperatedFundingMode) == service.SubsiteFundingModeBonusOnly {
		walletMode = service.SubsiteFundingModeBonusOnly
	}
	dto := modelPlazaGroup{
		ID:                        g.ID,
		Name:                      g.Name,
		Description:               g.Description,
		Platform:                  g.Platform,
		SubscriptionType:          g.SubscriptionType,
		RateMultiplier:            g.RateMultiplier,
		PeakRateEnabled:           g.PeakRateEnabled,
		PeakStart:                 g.PeakStart,
		PeakEnd:                   g.PeakEnd,
		PeakRateMultiplier:        g.PeakRateMultiplier,
		IsExclusive:               g.IsExclusive,
		ImageRateIndependent:      g.ImageRateIndependent,
		ImageRateMultiplier:       g.ImageRateMultiplier,
		VideoRateIndependent:      g.VideoRateIndependent,
		VideoRateMultiplier:       g.VideoRateMultiplier,
		ToolRateIndependent:       g.ToolRateIndependent,
		ToolRateMultiplier:        g.ToolRateMultiplier,
		LongContextPricingEnabled: g.LongContextPricingEnabled,
		CCSPreferredModel:         g.CCSPreferredModel,
		WalletMode:                walletMode,
		PricingCurrency:           groupCurrency,
		Models:                    models,
	}
	if g.HasCustomSortOrder {
		so := g.SortOrder
		dto.SortOrder = &so
	}
	if rate, ok := userRates[g.ID]; ok {
		dto.UserRateMultiplier = &rate
	}
	if status, ok := qualityStatuses[g.ID]; ok && status != nil && status.Enabled && status.Status != "unknown" {
		dto.QualityStatus = status.Status
	}
	return dto
}

// applyPlazaModelMetadata 把目录元数据摊平到模型 DTO。nil 目录或条目保持零值，
// 由 omitempty 省略字段，调用方无需区分“没有元数据”和“解析失败”。
func applyPlazaModelMetadata(dto *modelPlazaModel, metadata *service.ModelMetadata) {
	if dto == nil || metadata == nil {
		return
	}
	dto.Description = metadata.Description
	dto.ContextWindow = metadata.ContextWindow
	dto.MaxOutputTokens = metadata.MaxOutputTokens
	dto.InputModalities = metadata.InputModalities
	dto.OutputModalities = metadata.OutputModalities
	dto.Family = metadata.Family
	dto.ReleaseDate = metadata.ReleaseDate
	if capabilities := metadata.Capabilities; capabilities != nil {
		reasoning := capabilities.Reasoning
		toolCall := capabilities.ToolCall
		dto.Reasoning = &reasoning
		dto.ToolCall = &toolCall
	}
}

// toModelPlazaTimePricing 转换分时倍率；nil 透传（JSON 省略）。
func toModelPlazaTimePricing(p *service.TimePricingSchedule) *modelPlazaTimePricing {
	if p == nil || len(p.Periods) == 0 {
		return nil
	}
	periods := make([]modelPlazaTimePricingPeriod, 0, len(p.Periods))
	for _, period := range p.Periods {
		periods = append(periods, modelPlazaTimePricingPeriod{
			StartTime:  period.StartTime,
			EndTime:    period.EndTime,
			Multiplier: period.Multiplier,
		})
	}
	return &modelPlazaTimePricing{Timezone: p.Timezone, WeekdaysOnly: p.WeekdaysOnly, Periods: periods}
}

// toModelPlazaOfficialPricing 转换官方参考价；nil 透传（前端显示 "-"）。
func toModelPlazaOfficialPricing(p *service.PlazaOfficialPricing) *modelPlazaOfficialPricing {
	if p == nil {
		return nil
	}
	return &modelPlazaOfficialPricing{
		InputPrice:         p.InputPrice,
		OutputPrice:        p.OutputPrice,
		CacheWritePrice:    p.CacheWritePrice,
		CacheWrite1hPrice:  p.CacheWrite1hPrice,
		CacheWrite12hPrice: p.CacheWrite12hPrice,
		CacheReadPrice:     p.CacheReadPrice,
		PerRequestPrice:    p.PerRequestPrice,
		Intervals:          toUserPricingIntervals(p.Intervals),
		Custom:             p.Custom,
		PricingCurrency:    service.NormalizeDisplayPricingCurrency(p.PricingCurrency),
	}
}
