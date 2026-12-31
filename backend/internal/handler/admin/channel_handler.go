package admin

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/Wei-Shaw/sub2api/internal/service"

	"github.com/gin-gonic/gin"
)

// ChannelHandler handles admin channel management
type ChannelHandler struct {
	channelService              *service.ChannelService
	billingService              *service.BillingService
	pricingService              *service.PricingService
	upstreamBillingProbeService *service.UpstreamBillingProbeService
	pricingIntegrityService     *service.PricingIntegrityService
}

// NewChannelHandler creates a new admin channel handler
func NewChannelHandler(channelService *service.ChannelService, billingService *service.BillingService, pricingService *service.PricingService) *ChannelHandler {
	return &ChannelHandler{channelService: channelService, billingService: billingService, pricingService: pricingService}
}

// SetUpstreamBillingProbeService wires UpstreamBillingProbeService for read-only
// upstream peak/valley time pricing synchronization.
func (h *ChannelHandler) SetUpstreamBillingProbeService(svc *service.UpstreamBillingProbeService) {
	if h != nil {
		h.upstreamBillingProbeService = svc
	}
}

// SetPricingIntegrityService wires PricingIntegrityService for read-only
// billing resolution preview and pricing integrity audits.
func (h *ChannelHandler) SetPricingIntegrityService(svc *service.PricingIntegrityService) {
	if h != nil {
		h.pricingIntegrityService = svc
	}
}

// --- Request / Response types ---

type OptionalNullableFloat64 struct {
	Set   bool
	Value *float64
}

func (o *OptionalNullableFloat64) UnmarshalJSON(data []byte) error {
	o.Set = true
	trimmed := strings.TrimSpace(string(data))
	if trimmed == "" || trimmed == "null" {
		o.Value = nil
		return nil
	}
	var v float64
	if err := json.Unmarshal(data, &v); err != nil {
		return err
	}
	o.Value = &v
	return nil
}

type createChannelRequest struct {
	Name                          string                           `json:"name" binding:"required,max=100"`
	Description                   string                           `json:"description"`
	GroupIDs                      []int64                          `json:"group_ids"`
	ModelPricing                  []channelModelPricingRequest     `json:"model_pricing"`
	ModelMapping                  map[string]map[string]string     `json:"model_mapping"`
	BillingModelSource            string                           `json:"billing_model_source" binding:"omitempty,oneof=requested upstream channel_mapped response_model"`
	RestrictModels                bool                             `json:"restrict_models"`
	Features                      string                           `json:"features"`
	FeaturesConfig                map[string]any                   `json:"features_config"`
	ApplyPricingToAccountStats    bool                             `json:"apply_pricing_to_account_stats"`
	AccountStatsPricingRules      []accountStatsPricingRuleRequest `json:"account_stats_pricing_rules"`
	DomesticDefaultPricingEnabled bool                             `json:"domestic_default_pricing_enabled"`
	DomesticCNYExchangeRate       *float64                         `json:"domestic_cny_exchange_rate"`
	DomesticOfficialPeakEnabled   bool                             `json:"domestic_official_peak_enabled"`
}

type updateChannelRequest struct {
	Name                          string                            `json:"name" binding:"omitempty,max=100"`
	Description                   *string                           `json:"description"`
	Status                        string                            `json:"status" binding:"omitempty,oneof=active disabled"`
	GroupIDs                      *[]int64                          `json:"group_ids"`
	ModelPricing                  *[]channelModelPricingRequest     `json:"model_pricing"`
	ModelMapping                  map[string]map[string]string      `json:"model_mapping"`
	BillingModelSource            string                            `json:"billing_model_source" binding:"omitempty,oneof=requested upstream channel_mapped response_model"`
	RestrictModels                *bool                             `json:"restrict_models"`
	Features                      *string                           `json:"features"`
	FeaturesConfig                map[string]any                    `json:"features_config"`
	ApplyPricingToAccountStats    *bool                             `json:"apply_pricing_to_account_stats"`
	AccountStatsPricingRules      *[]accountStatsPricingRuleRequest `json:"account_stats_pricing_rules"`
	DomesticDefaultPricingEnabled *bool                             `json:"domestic_default_pricing_enabled"`
	DomesticCNYExchangeRate       OptionalNullableFloat64           `json:"domestic_cny_exchange_rate"`
	DomesticOfficialPeakEnabled   *bool                             `json:"domestic_official_peak_enabled"`
}

type channelVideoDurationTierRequest struct {
	Resolution      string   `json:"resolution"`
	DurationSeconds int      `json:"duration_seconds"`
	WithAudio       *bool    `json:"with_audio"`
	Price           *float64 `json:"price" binding:"required,gte=0"`
	Unit            string   `json:"unit"`
}

type channelVideoPricingRequest struct {
	Unit                     string                            `json:"unit"`
	AudioPrice               *float64                          `json:"audio_price"`
	AudioMultiplier          *float64                          `json:"audio_multiplier"`
	DurationTiers            []channelVideoDurationTierRequest `json:"duration_tiers"`
	InputImageFreeCount      *int                              `json:"input_image_free_count"`
	InputImagePrice          *float64                          `json:"input_image_price"`
	InputVideoPrices         map[string]float64                `json:"input_video_prices"`
	InputVideoReserveSeconds *int                              `json:"input_video_reserve_seconds"`
}

type channelModelPricingRequest struct {
	Platform                     string                      `json:"platform" binding:"omitempty,max=50"`
	Models                       []string                    `json:"models" binding:"required,min=1,max=100"`
	BillingMode                  string                      `json:"billing_mode" binding:"omitempty,oneof=token per_request image video"`
	PricingCurrency              string                      `json:"pricing_currency" binding:"omitempty,oneof=USD CNY usd cny"`
	CNYExchangeRate              *float64                    `json:"cny_exchange_rate" binding:"omitempty,gt=0"`
	InputPrice                   *float64                    `json:"input_price" binding:"omitempty,min=0"`
	OutputPrice                  *float64                    `json:"output_price" binding:"omitempty,min=0"`
	CacheWritePrice              *float64                    `json:"cache_write_price" binding:"omitempty,min=0"`
	CacheWrite1hPrice            *float64                    `json:"cache_write_1h_price" binding:"omitempty,min=0"`
	CacheWrite12hPrice           *float64                    `json:"cache_write_12h_price" binding:"omitempty,min=0"`
	CacheReadPrice               *float64                    `json:"cache_read_price" binding:"omitempty,min=0"`
	FastMultiplier               *float64                    `json:"fast_multiplier" binding:"omitempty,gt=0"`
	FlexMultiplier               *float64                    `json:"flex_multiplier" binding:"omitempty,gt=0"`
	UltrafastMultiplier          *float64                    `json:"ultrafast_multiplier" binding:"omitempty,gt=0"`
	MaxReasoningEffortMultiplier *float64                    `json:"max_reasoning_effort_multiplier" binding:"omitempty,gt=0"`
	ImageInputPrice              *float64                    `json:"image_input_price" binding:"omitempty,min=0"`
	ImageOutputPrice             *float64                    `json:"image_output_price" binding:"omitempty,min=0"`
	PerRequestPrice              *float64                    `json:"per_request_price" binding:"omitempty,min=0"`
	Intervals                    []pricingIntervalRequest    `json:"intervals"`
	TimePricing                  *channelTimePricingRequest  `json:"time_pricing"`
	VideoPricing                 *channelVideoPricingRequest `json:"video_pricing"`
}

type channelTimePricingRequest struct {
	Timezone     string                            `json:"timezone"`
	WeekdaysOnly bool                              `json:"weekdays_only"`
	Periods      []channelTimePricingPeriodRequest `json:"periods"`
}

type channelTimePricingPeriodRequest struct {
	StartTime  string  `json:"start_time"`
	EndTime    string  `json:"end_time"`
	Multiplier float64 `json:"multiplier"`
}

type pricingIntervalRequest struct {
	MinTokens            int      `json:"min_tokens"`
	MaxTokens            *int     `json:"max_tokens"`
	TierLabel            string   `json:"tier_label"`
	InputPrice           *float64 `json:"input_price"`
	OutputPrice          *float64 `json:"output_price"`
	CacheWritePrice      *float64 `json:"cache_write_price"`
	CacheWrite1hPrice    *float64 `json:"cache_write_1h_price"`
	CacheWrite12hPrice   *float64 `json:"cache_write_12h_price"`
	CacheReadPrice       *float64 `json:"cache_read_price"`
	InputMultiplier      *float64 `json:"input_multiplier" binding:"omitempty,gt=0"`
	OutputMultiplier     *float64 `json:"output_multiplier" binding:"omitempty,gt=0"`
	CacheWriteMultiplier *float64 `json:"cache_write_multiplier" binding:"omitempty,gt=0"`
	CacheReadMultiplier  *float64 `json:"cache_read_multiplier" binding:"omitempty,gt=0"`
	PerRequestPrice      *float64 `json:"per_request_price"`
	SortOrder            int      `json:"sort_order"`
}

type accountStatsPricingRuleRequest struct {
	Name       string                       `json:"name"`
	GroupIDs   []int64                      `json:"group_ids"`
	AccountIDs []int64                      `json:"account_ids"`
	Pricing    []channelModelPricingRequest `json:"pricing"`
}

type channelResponse struct {
	ID                            int64                             `json:"id"`
	Name                          string                            `json:"name"`
	Description                   string                            `json:"description"`
	Status                        string                            `json:"status"`
	BillingModelSource            string                            `json:"billing_model_source"`
	RestrictModels                bool                              `json:"restrict_models"`
	Features                      string                            `json:"features"`
	FeaturesConfig                map[string]any                    `json:"features_config"`
	GroupIDs                      []int64                           `json:"group_ids"`
	ModelPricing                  []channelModelPricingResponse     `json:"model_pricing"`
	ModelMapping                  map[string]map[string]string      `json:"model_mapping"`
	ApplyPricingToAccountStats    bool                              `json:"apply_pricing_to_account_stats"`
	AccountStatsPricingRules      []accountStatsPricingRuleResponse `json:"account_stats_pricing_rules"`
	DomesticDefaultPricingEnabled bool                              `json:"domestic_default_pricing_enabled"`
	DomesticCNYExchangeRate       *float64                          `json:"domestic_cny_exchange_rate"`
	DomesticOfficialPeakEnabled   bool                              `json:"domestic_official_peak_enabled"`
	CreatedAt                     string                            `json:"created_at"`
	UpdatedAt                     string                            `json:"updated_at"`
}

type channelVideoDurationTierResponse struct {
	Resolution      string  `json:"resolution,omitempty"`
	DurationSeconds int     `json:"duration_seconds,omitempty"`
	WithAudio       *bool   `json:"with_audio,omitempty"`
	Price           float64 `json:"price"`
	Unit            string  `json:"unit,omitempty"`
}

type channelVideoPricingResponse struct {
	Unit                     string                             `json:"unit,omitempty"`
	AudioPrice               *float64                           `json:"audio_price,omitempty"`
	AudioMultiplier          *float64                           `json:"audio_multiplier,omitempty"`
	DurationTiers            []channelVideoDurationTierResponse `json:"duration_tiers,omitempty"`
	InputImageFreeCount      *int                               `json:"input_image_free_count,omitempty"`
	InputImagePrice          *float64                           `json:"input_image_price,omitempty"`
	InputVideoPrices         map[string]float64                 `json:"input_video_prices,omitempty"`
	InputVideoReserveSeconds *int                               `json:"input_video_reserve_seconds,omitempty"`
}

type channelModelPricingResponse struct {
	ID                           int64                        `json:"id"`
	Platform                     string                       `json:"platform"`
	Models                       []string                     `json:"models"`
	BillingMode                  string                       `json:"billing_mode"`
	PricingCurrency              string                       `json:"pricing_currency"`
	CNYExchangeRate              *float64                     `json:"cny_exchange_rate"`
	InputPrice                   *float64                     `json:"input_price"`
	OutputPrice                  *float64                     `json:"output_price"`
	CacheWritePrice              *float64                     `json:"cache_write_price"`
	CacheWrite1hPrice            *float64                     `json:"cache_write_1h_price"`
	CacheWrite12hPrice           *float64                     `json:"cache_write_12h_price"`
	CacheReadPrice               *float64                     `json:"cache_read_price"`
	FastMultiplier               *float64                     `json:"fast_multiplier"`
	FlexMultiplier               *float64                     `json:"flex_multiplier"`
	UltrafastMultiplier          *float64                     `json:"ultrafast_multiplier"`
	MaxReasoningEffortMultiplier *float64                     `json:"max_reasoning_effort_multiplier"`
	ImageInputPrice              *float64                     `json:"image_input_price"`
	ImageOutputPrice             *float64                     `json:"image_output_price"`
	PerRequestPrice              *float64                     `json:"per_request_price"`
	Intervals                    []pricingIntervalResponse    `json:"intervals"`
	TimePricing                  *channelTimePricingResponse  `json:"time_pricing"`
	VideoPricing                 *channelVideoPricingResponse `json:"video_pricing"`
}

type channelTimePricingResponse struct {
	Timezone     string                             `json:"timezone"`
	WeekdaysOnly bool                               `json:"weekdays_only"`
	Periods      []channelTimePricingPeriodResponse `json:"periods"`
}

type channelTimePricingPeriodResponse struct {
	StartTime  string  `json:"start_time"`
	EndTime    string  `json:"end_time"`
	Multiplier float64 `json:"multiplier"`
}

type pricingIntervalResponse struct {
	ID                   int64    `json:"id"`
	MinTokens            int      `json:"min_tokens"`
	MaxTokens            *int     `json:"max_tokens"`
	TierLabel            string   `json:"tier_label,omitempty"`
	InputPrice           *float64 `json:"input_price"`
	OutputPrice          *float64 `json:"output_price"`
	CacheWritePrice      *float64 `json:"cache_write_price"`
	CacheWrite1hPrice    *float64 `json:"cache_write_1h_price"`
	CacheWrite12hPrice   *float64 `json:"cache_write_12h_price"`
	CacheReadPrice       *float64 `json:"cache_read_price"`
	InputMultiplier      *float64 `json:"input_multiplier"`
	OutputMultiplier     *float64 `json:"output_multiplier"`
	CacheWriteMultiplier *float64 `json:"cache_write_multiplier"`
	CacheReadMultiplier  *float64 `json:"cache_read_multiplier"`
	PerRequestPrice      *float64 `json:"per_request_price"`
	SortOrder            int      `json:"sort_order"`
}

type accountStatsPricingRuleResponse struct {
	ID         int64                         `json:"id"`
	Name       string                        `json:"name"`
	GroupIDs   []int64                       `json:"group_ids"`
	AccountIDs []int64                       `json:"account_ids"`
	Pricing    []channelModelPricingResponse `json:"pricing"`
}

func channelToResponse(ch *service.Channel) *channelResponse {
	if ch == nil {
		return nil
	}
	resp := &channelResponse{
		ID:             ch.ID,
		Name:           ch.Name,
		Description:    ch.Description,
		Status:         ch.Status,
		RestrictModels: ch.RestrictModels,
		Features:       ch.Features,
		FeaturesConfig: ch.FeaturesConfig,
		GroupIDs:       ch.GroupIDs,
		ModelMapping:   ch.ModelMapping,
		CreatedAt:      ch.CreatedAt.Format("2006-01-02T15:04:05Z"),
		UpdatedAt:      ch.UpdatedAt.Format("2006-01-02T15:04:05Z"),
	}
	resp.BillingModelSource = ch.BillingModelSource
	if resp.GroupIDs == nil {
		resp.GroupIDs = []int64{}
	}
	if resp.ModelMapping == nil {
		resp.ModelMapping = map[string]map[string]string{}
	}

	resp.ModelPricing = make([]channelModelPricingResponse, 0, len(ch.ModelPricing))
	for _, p := range ch.ModelPricing {
		resp.ModelPricing = append(resp.ModelPricing, pricingToResponse(&p))
	}

	resp.ApplyPricingToAccountStats = ch.ApplyPricingToAccountStats
	resp.DomesticDefaultPricingEnabled = ch.DomesticDefaultPricingEnabled
	resp.DomesticCNYExchangeRate = ch.DomesticCNYExchangeRate
	resp.DomesticOfficialPeakEnabled = ch.DomesticOfficialPeakEnabled
	resp.AccountStatsPricingRules = make([]accountStatsPricingRuleResponse, 0, len(ch.AccountStatsPricingRules))
	for _, rule := range ch.AccountStatsPricingRules {
		ruleResp := accountStatsPricingRuleResponse{
			ID:         rule.ID,
			Name:       rule.Name,
			GroupIDs:   rule.GroupIDs,
			AccountIDs: rule.AccountIDs,
			Pricing:    make([]channelModelPricingResponse, 0, len(rule.Pricing)),
		}
		if ruleResp.GroupIDs == nil {
			ruleResp.GroupIDs = []int64{}
		}
		if ruleResp.AccountIDs == nil {
			ruleResp.AccountIDs = []int64{}
		}
		for i := range rule.Pricing {
			ruleResp.Pricing = append(ruleResp.Pricing, pricingToResponse(&rule.Pricing[i]))
		}
		resp.AccountStatsPricingRules = append(resp.AccountStatsPricingRules, ruleResp)
	}

	return resp
}

func pricingToResponse(p *service.ChannelModelPricing) channelModelPricingResponse {
	models := p.Models
	if models == nil {
		models = []string{}
	}
	billingMode := string(p.BillingMode)
	if billingMode == "" {
		billingMode = string(service.BillingModeToken)
	}
	platform := p.Platform
	if platform == "" {
		platform = service.PlatformAnthropic
	}
	intervals := make([]pricingIntervalResponse, 0, len(p.Intervals))
	for _, iv := range p.Intervals {
		intervals = append(intervals, intervalToResponse(iv))
	}
	currency := strings.ToUpper(strings.TrimSpace(p.PricingCurrency))
	if currency == "" {
		currency = service.PricingCurrencyUSD
	}
	return channelModelPricingResponse{
		ID:                           p.ID,
		Platform:                     platform,
		Models:                       models,
		BillingMode:                  billingMode,
		PricingCurrency:              currency,
		CNYExchangeRate:              p.CNYExchangeRate,
		InputPrice:                   p.InputPrice,
		OutputPrice:                  p.OutputPrice,
		CacheWritePrice:              p.CacheWritePrice,
		CacheWrite1hPrice:            p.CacheWrite1hPrice,
		CacheWrite12hPrice:           p.CacheWrite12hPrice,
		CacheReadPrice:               p.CacheReadPrice,
		FastMultiplier:               p.FastMultiplier,
		FlexMultiplier:               p.FlexMultiplier,
		UltrafastMultiplier:          p.UltrafastMultiplier,
		MaxReasoningEffortMultiplier: p.MaxReasoningEffortMultiplier,
		ImageInputPrice:              p.ImageInputPrice,
		ImageOutputPrice:             p.ImageOutputPrice,
		PerRequestPrice:              p.PerRequestPrice,
		Intervals:                    intervals,
		TimePricing:                  timePricingToResponse(p.TimePricing),
		VideoPricing:                 videoPricingToResponse(p.VideoPricing),
	}
}

func videoPricingToResponse(value *service.ChannelVideoPricing) *channelVideoPricingResponse {
	if value == nil || value.IsEmpty() {
		return nil
	}
	tiers := make([]channelVideoDurationTierResponse, 0, len(value.DurationTiers))
	for _, tier := range value.DurationTiers {
		tiers = append(tiers, channelVideoDurationTierResponse{
			Resolution:      tier.Resolution,
			DurationSeconds: tier.DurationSeconds,
			WithAudio:       tier.WithAudio,
			Price:           tier.Price,
			Unit:            tier.Unit,
		})
	}
	var inputVideoPrices map[string]float64
	if len(value.InputVideoPrices) > 0 {
		inputVideoPrices = make(map[string]float64, len(value.InputVideoPrices))
		for k, v := range value.InputVideoPrices {
			inputVideoPrices[k] = v
		}
	}
	return &channelVideoPricingResponse{
		Unit:                     value.Unit,
		AudioPrice:               value.AudioPrice,
		AudioMultiplier:          value.AudioMultiplier,
		DurationTiers:            tiers,
		InputImageFreeCount:      value.InputImageFreeCount,
		InputImagePrice:          value.InputImagePrice,
		InputVideoPrices:         inputVideoPrices,
		InputVideoReserveSeconds: value.InputVideoReserveSeconds,
	}
}

func timePricingToResponse(value *service.ChannelTimePricing) *channelTimePricingResponse {
	if value == nil {
		return nil
	}
	periods := make([]channelTimePricingPeriodResponse, 0, len(value.Periods))
	for _, period := range value.Periods {
		periods = append(periods, channelTimePricingPeriodResponse{
			StartTime:  period.StartTime,
			EndTime:    period.EndTime,
			Multiplier: period.Multiplier,
		})
	}
	return &channelTimePricingResponse{
		Timezone:     value.Timezone,
		WeekdaysOnly: value.WeekdaysOnly,
		Periods:      periods,
	}
}

func intervalToResponse(iv service.PricingInterval) pricingIntervalResponse {
	return pricingIntervalResponse{
		ID:                   iv.ID,
		MinTokens:            iv.MinTokens,
		MaxTokens:            iv.MaxTokens,
		TierLabel:            iv.TierLabel,
		InputPrice:           iv.InputPrice,
		OutputPrice:          iv.OutputPrice,
		CacheWritePrice:      iv.CacheWritePrice,
		CacheWrite1hPrice:    iv.CacheWrite1hPrice,
		CacheWrite12hPrice:   iv.CacheWrite12hPrice,
		CacheReadPrice:       iv.CacheReadPrice,
		InputMultiplier:      iv.InputMultiplier,
		OutputMultiplier:     iv.OutputMultiplier,
		CacheWriteMultiplier: iv.CacheWriteMultiplier,
		CacheReadMultiplier:  iv.CacheReadMultiplier,
		PerRequestPrice:      iv.PerRequestPrice,
		SortOrder:            iv.SortOrder,
	}
}

func pricingRequestToService(reqs []channelModelPricingRequest, allowChannelMultipliers bool) []service.ChannelModelPricing {
	result := make([]service.ChannelModelPricing, 0, len(reqs))
	for _, r := range reqs {
		billingMode := service.BillingMode(r.BillingMode)
		if billingMode == "" {
			billingMode = service.BillingModeToken
		}
		platform := r.Platform
		intervals := make([]service.PricingInterval, 0, len(r.Intervals))
		for _, iv := range r.Intervals {
			var inputMultiplier, outputMultiplier, cacheWriteMultiplier, cacheReadMultiplier *float64
			if allowChannelMultipliers {
				inputMultiplier = iv.InputMultiplier
				outputMultiplier = iv.OutputMultiplier
				cacheWriteMultiplier = iv.CacheWriteMultiplier
				cacheReadMultiplier = iv.CacheReadMultiplier
			}
			intervals = append(intervals, service.PricingInterval{
				MinTokens:            iv.MinTokens,
				MaxTokens:            iv.MaxTokens,
				TierLabel:            iv.TierLabel,
				InputPrice:           iv.InputPrice,
				OutputPrice:          iv.OutputPrice,
				CacheWritePrice:      iv.CacheWritePrice,
				CacheWrite1hPrice:    iv.CacheWrite1hPrice,
				CacheWrite12hPrice:   iv.CacheWrite12hPrice,
				CacheReadPrice:       iv.CacheReadPrice,
				InputMultiplier:      inputMultiplier,
				OutputMultiplier:     outputMultiplier,
				CacheWriteMultiplier: cacheWriteMultiplier,
				CacheReadMultiplier:  cacheReadMultiplier,
				PerRequestPrice:      iv.PerRequestPrice,
				SortOrder:            iv.SortOrder,
			})
		}
		var fastMultiplier, flexMultiplier, ultrafastMultiplier, maxReasoningEffortMultiplier *float64
		if allowChannelMultipliers {
			fastMultiplier = r.FastMultiplier
			flexMultiplier = r.FlexMultiplier
			ultrafastMultiplier = r.UltrafastMultiplier
			maxReasoningEffortMultiplier = r.MaxReasoningEffortMultiplier
		}
		models := make([]string, len(r.Models))
		for i, m := range r.Models {
			models[i] = service.NormalizeModelNameDashes(m)
		}
		result = append(result, service.ChannelModelPricing{
			Platform:                     platform,
			Models:                       models,
			BillingMode:                  billingMode,
			PricingCurrency:              r.PricingCurrency,
			CNYExchangeRate:              r.CNYExchangeRate,
			InputPrice:                   r.InputPrice,
			OutputPrice:                  r.OutputPrice,
			CacheWritePrice:              r.CacheWritePrice,
			CacheWrite1hPrice:            r.CacheWrite1hPrice,
			CacheWrite12hPrice:           r.CacheWrite12hPrice,
			CacheReadPrice:               r.CacheReadPrice,
			FastMultiplier:               fastMultiplier,
			FlexMultiplier:               flexMultiplier,
			UltrafastMultiplier:          ultrafastMultiplier,
			MaxReasoningEffortMultiplier: maxReasoningEffortMultiplier,
			ImageInputPrice:              r.ImageInputPrice,
			ImageOutputPrice:             r.ImageOutputPrice,
			PerRequestPrice:              r.PerRequestPrice,
			Intervals:                    intervals,
			TimePricing:                  timePricingRequestToService(r.TimePricing),
			VideoPricing:                 videoPricingRequestToService(r.VideoPricing),
		})
	}
	return result
}

func videoPricingRequestToService(value *channelVideoPricingRequest) *service.ChannelVideoPricing {
	if value == nil {
		return nil
	}
	tiers := make([]service.ChannelVideoDurationTier, 0, len(value.DurationTiers))
	for _, tier := range value.DurationTiers {
		price := -1.0
		if tier.Price != nil {
			price = *tier.Price
		}
		tiers = append(tiers, service.ChannelVideoDurationTier{
			Resolution:      strings.TrimSpace(tier.Resolution),
			DurationSeconds: tier.DurationSeconds,
			WithAudio:       tier.WithAudio,
			Price:           price,
			Unit:            strings.ToLower(strings.TrimSpace(tier.Unit)),
		})
	}
	var inputVideoPrices map[string]float64
	if len(value.InputVideoPrices) > 0 {
		// Preserve raw keys here so ValidateChannelVideoPricing can reject duplicate
		// keys after trim/lowercase normalization (e.g. "768P" and "768p").
		inputVideoPrices = make(map[string]float64, len(value.InputVideoPrices))
		for k, v := range value.InputVideoPrices {
			inputVideoPrices[k] = v
		}
	}
	vp := &service.ChannelVideoPricing{
		Unit:                     strings.ToLower(strings.TrimSpace(value.Unit)),
		AudioPrice:               value.AudioPrice,
		AudioMultiplier:          value.AudioMultiplier,
		DurationTiers:            tiers,
		InputImageFreeCount:      value.InputImageFreeCount,
		InputImagePrice:          value.InputImagePrice,
		InputVideoPrices:         inputVideoPrices,
		InputVideoReserveSeconds: value.InputVideoReserveSeconds,
	}
	if vp.IsEmpty() {
		return nil
	}
	return vp
}

func timePricingRequestToService(value *channelTimePricingRequest) *service.ChannelTimePricing {
	if value == nil {
		return nil
	}
	periods := make([]service.ChannelTimePricingPeriod, 0, len(value.Periods))
	for _, period := range value.Periods {
		periods = append(periods, service.ChannelTimePricingPeriod{
			StartTime:  period.StartTime,
			EndTime:    period.EndTime,
			Multiplier: period.Multiplier,
		})
	}
	return &service.ChannelTimePricing{
		Timezone:     value.Timezone,
		WeekdaysOnly: value.WeekdaysOnly,
		Periods:      periods,
	}
}

func accountStatsPricingRuleRequestToService(r accountStatsPricingRuleRequest) service.AccountStatsPricingRule {
	return service.AccountStatsPricingRule{
		Name:       r.Name,
		GroupIDs:   r.GroupIDs,
		AccountIDs: r.AccountIDs,
		Pricing:    pricingRequestToService(r.Pricing, false),
	}
}

// --- Handlers ---

// List handles listing channels with pagination
// GET /api/v1/admin/channels
func (h *ChannelHandler) List(c *gin.Context) {
	page, pageSize := response.ParsePagination(c)
	status := c.Query("status")
	search := strings.TrimSpace(c.Query("search"))
	if len(search) > 100 {
		search = search[:100]
	}

	channels, pag, err := h.channelService.List(c.Request.Context(), pagination.PaginationParams{
		Page:      page,
		PageSize:  pageSize,
		SortBy:    c.DefaultQuery("sort_by", "created_at"),
		SortOrder: c.DefaultQuery("sort_order", "desc"),
	}, status, search)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	out := make([]*channelResponse, 0, len(channels))
	for i := range channels {
		out = append(out, channelToResponse(&channels[i]))
	}
	response.Paginated(c, out, pag.Total, page, pageSize)
}

// GetByID handles getting a channel by ID
// GET /api/v1/admin/channels/:id
func (h *ChannelHandler) GetByID(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.ErrorFrom(c, infraerrors.BadRequest("INVALID_CHANNEL_ID", "Invalid channel ID"))
		return
	}

	channel, err := h.channelService.GetByID(c.Request.Context(), id)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, channelToResponse(channel))
}

// Create handles creating a new channel
// POST /api/v1/admin/channels
func (h *ChannelHandler) Create(c *gin.Context) {
	var req createChannelRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorFrom(c, infraerrors.BadRequest("VALIDATION_ERROR", err.Error()))
		return
	}

	pricing := NormalizeChannelPricingPlatforms(pricingRequestToService(req.ModelPricing, true))

	statsRules, err := ParseAccountStatsPricingRules(req.AccountStatsPricingRules, nil)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	channel, err := h.channelService.Create(c.Request.Context(), &service.CreateChannelInput{
		Name:                          req.Name,
		Description:                   req.Description,
		GroupIDs:                      req.GroupIDs,
		ModelPricing:                  pricing,
		ModelMapping:                  req.ModelMapping,
		BillingModelSource:            req.BillingModelSource,
		RestrictModels:                req.RestrictModels,
		Features:                      req.Features,
		FeaturesConfig:                req.FeaturesConfig,
		ApplyPricingToAccountStats:    req.ApplyPricingToAccountStats,
		AccountStatsPricingRules:      statsRules,
		DomesticDefaultPricingEnabled: req.DomesticDefaultPricingEnabled,
		DomesticCNYExchangeRate:       req.DomesticCNYExchangeRate,
		DomesticOfficialPeakEnabled:   req.DomesticOfficialPeakEnabled,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, channelToResponse(channel))
}

// Update handles updating a channel
// PUT /api/v1/admin/channels/:id
func (h *ChannelHandler) Update(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.ErrorFrom(c, infraerrors.BadRequest("INVALID_CHANNEL_ID", "Invalid channel ID"))
		return
	}

	var req updateChannelRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorFrom(c, infraerrors.BadRequest("VALIDATION_ERROR", err.Error()))
		return
	}

	input := &service.UpdateChannelInput{
		Name:                          req.Name,
		Description:                   req.Description,
		Status:                        req.Status,
		GroupIDs:                      req.GroupIDs,
		ModelMapping:                  req.ModelMapping,
		BillingModelSource:            req.BillingModelSource,
		RestrictModels:                req.RestrictModels,
		Features:                      req.Features,
		FeaturesConfig:                req.FeaturesConfig,
		ApplyPricingToAccountStats:    req.ApplyPricingToAccountStats,
		DomesticDefaultPricingEnabled: req.DomesticDefaultPricingEnabled,
		DomesticCNYExchangeRate:       req.DomesticCNYExchangeRate.Value,
		DomesticCNYExchangeRateSet:    req.DomesticCNYExchangeRate.Set,
		DomesticOfficialPeakEnabled:   req.DomesticOfficialPeakEnabled,
	}
	if req.ModelPricing != nil {
		pricing := NormalizeChannelPricingPlatforms(pricingRequestToService(*req.ModelPricing, true))
		input.ModelPricing = &pricing
	}
	if req.AccountStatsPricingRules != nil {
		statsRules, err := ParseAccountStatsPricingRules(*req.AccountStatsPricingRules, nil)
		if err != nil {
			response.ErrorFrom(c, err)
			return
		}
		input.AccountStatsPricingRules = &statsRules
	}

	channel, err := h.channelService.Update(c.Request.Context(), id, input)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, channelToResponse(channel))
}

// Delete handles deleting a channel
// DELETE /api/v1/admin/channels/:id
func (h *ChannelHandler) Delete(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil {
		response.ErrorFrom(c, infraerrors.BadRequest("INVALID_CHANNEL_ID", "Invalid channel ID"))
		return
	}

	if err := h.channelService.Delete(c.Request.Context(), id); err != nil {
		response.ErrorFrom(c, err)
		return
	}

	response.Success(c, gin.H{"message": "Channel deleted successfully"})
}

// Duplicate handles duplicating an existing channel (starts disabled with empty groups)
// POST /api/v1/admin/channels/:id/duplicate
func (h *ChannelHandler) Duplicate(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		response.ErrorFrom(c, infraerrors.BadRequest("INVALID_CHANNEL_ID", "Invalid channel ID"))
		return
	}
	dupName, bindErr := BindOptionalDuplicateName(c)
	if bindErr != nil {
		response.ErrorFrom(c, infraerrors.BadRequest("VALIDATION_ERROR", bindErr.Error()))
		return
	}
	dup, err := h.channelService.DuplicateChannel(c.Request.Context(), id, nil, dupName)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, channelToResponse(dup))
}

type CreateChannelRequest = createChannelRequest
type UpdateChannelRequest = updateChannelRequest
type ChannelResponse = channelResponse
type AccountStatsPricingRuleRequest = accountStatsPricingRuleRequest

func ChannelToResponse(ch *service.Channel) *ChannelResponse {
	return channelToResponse(ch)
}

func PricingRequestToService(reqs []channelModelPricingRequest, allowChannelMultipliers bool) []service.ChannelModelPricing {
	return pricingRequestToService(reqs, allowChannelMultipliers)
}

func AccountStatsPricingRuleRequestToService(r AccountStatsPricingRuleRequest) service.AccountStatsPricingRule {
	return accountStatsPricingRuleRequestToService(r)
}

// NormalizeChannelPricingPlatforms ensures every channel model-pricing row has
// a platform set, defaulting blank entries to Anthropic for backward compatibility.
func NormalizeChannelPricingPlatforms(pricing []service.ChannelModelPricing) []service.ChannelModelPricing {
	for i := range pricing {
		if pricing[i].Platform == "" {
			pricing[i].Platform = service.PlatformAnthropic
		}
	}
	return pricing
}

// ParseAccountStatsPricingRules validates and converts channel account-stats
// pricing rules for both main-site admin and subsite self-operated channels.
func ParseAccountStatsPricingRules(
	reqs []AccountStatsPricingRuleRequest,
	sanitizeName func(string) string,
) ([]service.AccountStatsPricingRule, error) {
	if len(reqs) == 0 {
		return []service.AccountStatsPricingRule{}, nil
	}
	rules := make([]service.AccountStatsPricingRule, 0, len(reqs))
	for i, r := range reqs {
		if len(r.GroupIDs) == 0 && len(r.AccountIDs) == 0 {
			return nil, infraerrors.BadRequest("PRICING_RULE_EMPTY_SCOPE",
				fmt.Sprintf("pricing rule #%d must have at least one group or account", i+1))
		}
		if len(r.Pricing) == 0 {
			return nil, infraerrors.BadRequest("PRICING_RULE_EMPTY_PRICING",
				fmt.Sprintf("pricing rule #%d must have at least one pricing entry", i+1))
		}
		rule := accountStatsPricingRuleRequestToService(r)
		if sanitizeName != nil {
			rule.Name = sanitizeName(rule.Name)
		}
		rule.SortOrder = i
		rules = append(rules, rule)
	}
	return rules, nil
}

// BindOptionalDuplicateName binds an optional JSON payload containing {"name": "..."}
// on duplicate endpoints, treating an empty request body (io.EOF) as no override.
func BindOptionalDuplicateName(c *gin.Context) (string, error) {
	var req struct {
		Name string `json:"name"`
	}
	if c == nil || c.Request == nil || c.Request.Body == nil {
		return "", nil
	}
	if err := c.ShouldBindJSON(&req); err != nil && !errors.Is(err, io.EOF) {
		return "", err
	}
	return req.Name, nil
}

func RespondChannelModelDefaultPricing(c *gin.Context, billingService *service.BillingService) {
	if billingService == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	model := strings.TrimSpace(c.Query("model"))
	if model == "" {
		response.ErrorFrom(c, infraerrors.BadRequest("MISSING_PARAMETER", "model parameter is required").
			WithMetadata(map[string]string{"param": "model"}))
		return
	}

	pricing, err := billingService.GetModelPricing(model)
	domesticSpec, isDomestic := service.LookupDomesticOfficialPricing(model)
	if err != nil && !isDomestic {
		response.Success(c, gin.H{"found": false})
		return
	}

	payload := gin.H{
		"found": true,
	}
	if err == nil && pricing != nil {
		cacheWritePrice := pricing.CacheCreationPricePerToken
		var cacheWrite1hPrice *float64
		if pricing.SupportsCacheBreakdown {
			if pricing.CacheCreation5mPrice > 0 {
				cacheWritePrice = pricing.CacheCreation5mPrice
			}
			cacheWrite1hPrice = &pricing.CacheCreation1hPrice
		}
		cacheWrite12hPrice := pricing.CacheCreation12hPricePerToken

		var maxEffortMultiplier *float64
		if v, ok := pricing.ReasoningEffortMultipliers["max"]; ok && v > 0 {
			maxEffortMultiplier = &v
		}
		payload["input_price"] = pricing.InputPricePerToken
		payload["output_price"] = pricing.OutputPricePerToken
		payload["cache_write_price"] = cacheWritePrice
		payload["cache_write_1h_price"] = cacheWrite1hPrice
		payload["cache_write_12h_price"] = cacheWrite12hPrice
		payload["cache_read_price"] = pricing.CacheReadPricePerToken
		payload["max_reasoning_effort_multiplier"] = maxEffortMultiplier
		payload["image_input_price"] = pricing.ImageInputPricePerToken
		payload["image_output_price"] = pricing.ImageOutputPricePerToken
	}

	if isDomestic && domesticSpec != nil {
		intervals := make([]pricingIntervalResponse, 0, len(domesticSpec.Intervals))
		for _, iv := range domesticSpec.Intervals {
			intervals = append(intervals, intervalToResponse(iv))
		}
		payload["is_domestic"] = true
		payload["vendor"] = domesticSpec.Vendor
		payload["billing_mode"] = string(domesticSpec.BillingMode)
		payload["suggested_currency"] = service.PricingCurrencyCNY
		payload["cny_exchange_rate"] = service.DefaultDomesticCNYExchangeRate
		payload["cny_pricing"] = gin.H{
			"input_price":        domesticSpec.InputPrice,
			"output_price":       domesticSpec.OutputPrice,
			"cache_write_price":  domesticSpec.CacheWritePrice,
			"cache_read_price":   domesticSpec.CacheReadPrice,
			"image_input_price":  domesticSpec.ImageInputPrice,
			"image_output_price": domesticSpec.ImageOutputPrice,
			"per_request_price":  domesticSpec.PerRequestPrice,
			"intervals":          intervals,
			"video_pricing":      videoPricingToResponse(domesticSpec.VideoPricing),
		}
		if domesticSpec.OfficialTimePricing != nil {
			payload["official_time_pricing"] = timePricingToResponse(domesticSpec.OfficialTimePricing)
		}
	}

	response.Success(c, payload)
}

func RespondChannelSyncPricingModels(c *gin.Context, pricingService *service.PricingService) {
	if pricingService == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	platform := strings.ToLower(strings.TrimSpace(c.Query("platform")))
	if platform == "" {
		response.ErrorFrom(c, infraerrors.BadRequest("MISSING_PARAMETER", "platform parameter is required").
			WithMetadata(map[string]string{"param": "platform"}))
		return
	}

	provider, ok := platformToLiteLLMProvider[platform]
	if !ok {
		response.ErrorFrom(c, infraerrors.BadRequest("UNSUPPORTED_PLATFORM",
			fmt.Sprintf("unsupported platform: %s", platform)).
			WithMetadata(map[string]string{"param": "platform"}))
		return
	}

	models := pricingService.ListModelNamesForPlatform(platform, provider)
	response.Success(c, gin.H{"models": models})
}

// GetModelDefaultPricing 获取模型的默认定价（用于前端自动填充）
// GET /api/v1/admin/channels/model-pricing?model=claude-sonnet-4
func (h *ChannelHandler) GetModelDefaultPricing(c *gin.Context) {
	RespondChannelModelDefaultPricing(c, h.billingService)
}

// platformToLiteLLMProvider maps a channel platform name to the corresponding
// LiteLLM provider string used as the key in the pricing catalog.
var platformToLiteLLMProvider = map[string]string{
	service.PlatformAnthropic:   "anthropic",
	service.PlatformOpenAI:      "openai",
	service.PlatformGemini:      "gemini",
	service.PlatformAntigravity: "anthropic",
	service.PlatformGrok:        "xai",
	service.PlatformKimi:        "moonshot",
	service.PlatformZhipu:       "zhipu",
	service.PlatformDeepseek:    "deepseek",
	service.PlatformMiniMax:     "minimax",
	service.PlatformTypeSafe:    "typesafe",
}

// SyncPricingModels 返回 LiteLLM 定价目录中指定平台的最新模型列表
// GET /api/v1/admin/channels/pricing/sync-models?platform=anthropic
func (h *ChannelHandler) SyncPricingModels(c *gin.Context) {
	RespondChannelSyncPricingModels(c, h.pricingService)
}

type syncUpstreamTimePricingRequest struct {
	Platform string   `json:"platform" binding:"omitempty,max=50"`
	GroupIDs []int64  `json:"group_ids" binding:"required,min=1,max=50"`
	Models   []string `json:"models" binding:"omitempty,max=500"`
}

type syncUpstreamTimePricingResponse struct {
	MatchedModels      map[string]*channelTimePricingResponse `json:"matched_models"`
	UnscheduledModels  []string                               `json:"unscheduled_models,omitempty"`
	AmbiguousModels    []string                               `json:"ambiguous_models,omitempty"`
	DefaultTimePricing *channelTimePricingResponse            `json:"default_time_pricing,omitempty"`
	Source             string                                 `json:"source"`
	UpstreamHost       string                                 `json:"upstream_host,omitempty"`
	ScannedAccounts    int                                    `json:"scanned_accounts"`
	Warnings           []string                               `json:"warnings,omitempty"`
}

// RespondChannelSyncUpstreamTimePricing handles read-only upstream peak/valley
// time pricing sync for both main-site admin and subsite self-operated channels.
func RespondChannelSyncUpstreamTimePricing(
	c *gin.Context,
	probeService *service.UpstreamBillingProbeService,
	subsiteID *int64,
) {
	middleware.SkipAudit(c)
	if probeService == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	var req syncUpstreamTimePricingRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorFrom(c, infraerrors.BadRequest("INVALID_REQUEST", "group_ids is required (1-50)"))
		return
	}
	res, err := probeService.SyncChannelUpstreamTimePricing(c.Request.Context(), service.SyncChannelUpstreamTimePricingInput{
		SubsiteID: subsiteID,
		Platform:  req.Platform,
		GroupIDs:  req.GroupIDs,
		Models:    req.Models,
	})
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	matched := make(map[string]*channelTimePricingResponse, len(res.MatchedModels))
	for model, tp := range res.MatchedModels {
		if dto := timePricingToResponse(tp); dto != nil {
			matched[model] = dto
		}
	}
	response.Success(c, syncUpstreamTimePricingResponse{
		MatchedModels:      matched,
		UnscheduledModels:  res.UnscheduledModels,
		AmbiguousModels:    res.AmbiguousModels,
		DefaultTimePricing: timePricingToResponse(res.DefaultTimePricing),
		Source:             res.Source,
		UpstreamHost:       res.UpstreamHost,
		ScannedAccounts:    res.ScannedAccounts,
		Warnings:           res.Warnings,
	})
}

// SyncUpstreamTimePricing 从关联分组的上游节点同步峰谷分时定价预览（只读不落库）
// POST /api/v1/admin/channels/pricing/sync-upstream-time-pricing
func (h *ChannelHandler) SyncUpstreamTimePricing(c *gin.Context) {
	RespondChannelSyncUpstreamTimePricing(c, h.upstreamBillingProbeService, nil)
}

type domesticPricingBatchRequest struct {
	GroupIDs        []int64  `json:"group_ids" binding:"required,min=1,max=50"`
	CNYExchangeRate *float64 `json:"cny_exchange_rate"`
}

type domesticPricingBatchEntryResponse struct {
	channelModelPricingResponse
	SourceModel     string `json:"source_model"`
	MatchedProvider string `json:"matched_provider"`
}

type domesticPricingBatchResponse struct {
	ExchangeRate    float64                             `json:"exchange_rate"`
	MatchedCount    int                                 `json:"matched_count"`
	UnmatchedModels []string                            `json:"unmatched_models"`
	Entries         []domesticPricingBatchEntryResponse `json:"entries"`
}

// RespondChannelDomesticPricingBatch handles read-only batch domestic CNY pricing
// draft generation for both main-site admin and subsite self-operated channels.
func RespondChannelDomesticPricingBatch(
	c *gin.Context,
	channelService *service.ChannelService,
	subsiteID *int64,
) {
	middleware.SkipAudit(c)
	if channelService == nil {
		response.ErrorFrom(c, service.ErrServiceUnavailable)
		return
	}
	var req domesticPricingBatchRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		response.ErrorFrom(c, infraerrors.BadRequest("INVALID_REQUEST", "group_ids is required (1-50)"))
		return
	}
	res, err := channelService.PreviewDomesticOfficialPricingBatch(
		c.Request.Context(),
		subsiteID,
		req.GroupIDs,
		req.CNYExchangeRate,
	)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	entries := make([]domesticPricingBatchEntryResponse, 0, len(res.Entries))
	for i := range res.Entries {
		item := res.Entries[i]
		entries = append(entries, domesticPricingBatchEntryResponse{
			channelModelPricingResponse: pricingToResponse(&item.Pricing),
			SourceModel:                 item.SourceModel,
			MatchedProvider:             item.MatchedProvider,
		})
	}
	unmatched := res.UnmatchedModels
	if unmatched == nil {
		unmatched = []string{}
	}
	response.Success(c, domesticPricingBatchResponse{
		ExchangeRate:    res.ExchangeRate,
		MatchedCount:    res.MatchedCount,
		UnmatchedModels: unmatched,
		Entries:         entries,
	})
}

// DomesticPricingBatch 一键按官方人民币定价批量生成关联分组国产模型定价草稿（只读不落库）
// POST /api/v1/admin/channels/domestic-pricing-batch
func (h *ChannelHandler) DomesticPricingBatch(c *gin.Context) {
	RespondChannelDomesticPricingBatch(c, h.channelService, nil)
}
