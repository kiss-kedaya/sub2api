package handler

import (
	"log/slog"
	"strings"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
	"golang.org/x/sync/errgroup"
)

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
	WalletMode                string            `json:"wallet_mode,omitempty"`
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

	var (
		groups               []service.PlazaGroup
		allowedGroups        map[int64]struct{}
		restrictPublicGroups bool
		userRates            map[int64]float64
		qualityStatuses      map[int64]*service.GroupQualityStatus
	)
	g, gctx := errgroup.WithContext(c.Request.Context())
	g.Go(func() error {
		res, loadErr := h.plazaService.ListGroups(gctx)
		if loadErr != nil {
			return loadErr
		}
		groups = res
		return nil
	})
	if authed && h.apiKeyService != nil {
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
			statuses, loadErr := h.gqcService.ListGroupStatuses(gctx)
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

	visible := filterPlazaVisibleGroups(groups, allowedGroups, restrictPublicGroups)
	description := rt.Description
	descriptionIsSubsite := false
	tenant, _ := service.SubsiteTenantFromContext(c.Request.Context())
	if h.apiKeyService != nil {
		var userID int64
		if authed {
			userID = subject.UserID
		}
		visible, userRates = h.apiKeyService.FilterAndOverlaySubsitePlazaGroups(
			c.Request.Context(),
			userID,
			tenant,
			visible,
			allowedGroups,
			userRates,
		)
		if customDesc, ok := h.apiKeyService.ResolveSubsitePlazaDescription(c.Request.Context(), userID, tenant); ok {
			description = customDesc
			descriptionIsSubsite = true
		} else if h.apiKeyService.IsSubsiteScopedPlazaView(c.Request.Context(), userID, tenant) {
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
	}

	out := make([]modelPlazaGroup, 0, len(visible))
	for i := range visible {
		out = append(out, toModelPlazaGroupDTO(&visible[i], userRates, qualityStatuses))
	}
	response.Success(c, modelPlazaResponse{
		Description:       description,
		CustomDescription: descriptionIsSubsite,
		Groups:            out,
	})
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
		res, loadErr := h.plazaService.ListGroups(gctx)
		if loadErr != nil {
			return loadErr
		}
		groups = res
		return nil
	})
	if h.gqcService != nil {
		g.Go(func() error {
			// 降智检测状态仅是展示增强；查询失败时降级为不带徽章。
			statuses, loadErr := h.gqcService.ListGroupStatuses(gctx)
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
	for i := range g.Models {
		m := &g.Models[i]
		dto := modelPlazaModel{
			Name:             m.Name,
			Platform:         m.Platform,
			Pricing:          toUserPricing(m.Pricing),
			OfficialPricing:  toModelPlazaOfficialPricing(m.OfficialPricing),
			LongContextBasis: string(m.LongContextBasis),
			TimePricing:      toModelPlazaTimePricing(m.TimePricing),
		}
		applyPlazaModelMetadata(&dto, m.Metadata)
		models = append(models, dto)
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
		WalletMode:                walletMode,
		Models:                    models,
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
	}
}
