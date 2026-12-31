package service

import (
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strings"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/shopspring/decimal"
	"github.com/tidwall/gjson"
)

const (
	// PricingCurrencyUSD stores channel prices directly in the site's balance unit (legacy default).
	PricingCurrencyUSD = "USD"
	// PricingCurrencyCNY stores channel prices in RMB (CNY) and converts to balance units using the
	// entry's or channel's CNY exchange rate (or DefaultDomesticCNYExchangeRate when unset).
	PricingCurrencyCNY = "CNY"

	// DefaultDomesticCNYExchangeRate matches billing_service.go's canonical domestic conversion
	// ratio (¥1 ≈ $0.14, i.e. 7.14 CNY per 1 USD balance unit). Preserved for existing DB rows
	// where domestic_cny_exchange_rate is NULL so legacy channels never change billing behavior.
	DefaultDomesticCNYExchangeRate = 7.14

	// NewDomesticChannelCNYExchangeRate is the default CNY exchange rate (1:1 RMB, no USD
	// conversion) persisted when creating a new domestic channel without an explicit rate.
	NewDomesticChannelCNYExchangeRate = 1.0

	// MaxCNYExchangeRate caps exchange rates to prevent accidental misconfiguration.
	MaxCNYExchangeRate = 1000.0

	// ChannelVideoUnitPerSecond bills video generation per second of output duration (default).
	ChannelVideoUnitPerSecond = "per_second"
	// ChannelVideoUnitPerRequest bills video generation as a flat price per video task.
	ChannelVideoUnitPerRequest = "per_request"

	maxChannelVideoDurationTiers   = 64
	maxChannelVideoDurationSeconds = 600
	maxChannelPriceValue           = 1_000_000.0
)

// ChannelVideoPricing configures structured video billing on a BillingModeVideo channel entry.
// When nil, BillingModeVideo preserves the legacy per-second resolution tier / default price path.
type ChannelVideoPricing struct {
	Unit                     string                     `json:"unit,omitempty"`                        // "per_second" (default) or "per_request"
	AudioPrice               *float64                   `json:"audio_price,omitempty"`                 // additive surcharge when audio is enabled (in entry currency)
	AudioMultiplier          *float64                   `json:"audio_multiplier,omitempty"`            // multiplicative factor when audio is enabled (> 0)
	DurationTiers            []ChannelVideoDurationTier `json:"duration_tiers,omitempty"`              // optional exact/wildcard (resolution, duration_seconds, with_audio) overrides
	InputImageFreeCount      *int                       `json:"input_image_free_count,omitempty"`      // free input images per task before surcharge (#1503); nil defaults to 0
	InputImagePrice          *float64                   `json:"input_image_price,omitempty"`           // per-extra-image surcharge once per task, not multiplied by time pricing (#1503)
	InputVideoPrices         map[string]float64         `json:"input_video_prices,omitempty"`          // per-second input reference video price keyed by output resolution (#1505)
	InputVideoReserveSeconds *int                       `json:"input_video_reserve_seconds,omitempty"` // conservative reserve seconds for input reference video (#1505)
}

// ChannelVideoDurationTier prices a specific (resolution, duration_seconds, with_audio) combination.
// Empty Resolution, DurationSeconds == 0, or WithAudio == nil act as wildcards.
type ChannelVideoDurationTier struct {
	Resolution      string  `json:"resolution,omitempty"`
	DurationSeconds int     `json:"duration_seconds,omitempty"`
	WithAudio       *bool   `json:"with_audio,omitempty"`
	Price           float64 `json:"price"`
	Unit            string  `json:"unit,omitempty"` // optional override: "per_second" or "per_request"
}

// UnmarshalJSON requires an explicit non-null price on every duration tier so
// payloads like `duration_tiers: [{}]` cannot silently decode as a free wildcard tier.
// Explicit `"price": 0` remains valid for intentionally free tiers.
func (t *ChannelVideoDurationTier) UnmarshalJSON(data []byte) error {
	var raw struct {
		Resolution      string   `json:"resolution"`
		DurationSeconds int      `json:"duration_seconds"`
		WithAudio       *bool    `json:"with_audio"`
		Price           *float64 `json:"price"`
		Unit            string   `json:"unit"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	if raw.Price == nil {
		return fmt.Errorf("video duration tier price is required")
	}
	t.Resolution = raw.Resolution
	t.DurationSeconds = raw.DurationSeconds
	t.WithAudio = raw.WithAudio
	t.Price = *raw.Price
	t.Unit = raw.Unit
	return nil
}

// Clone deep-copies ChannelVideoPricing so cached snapshots cannot be mutated.
func (v *ChannelVideoPricing) Clone() *ChannelVideoPricing {
	if v == nil {
		return nil
	}
	cp := &ChannelVideoPricing{
		Unit:                     v.Unit,
		AudioPrice:               clonePricingFloat64(v.AudioPrice),
		AudioMultiplier:          clonePricingFloat64(v.AudioMultiplier),
		InputImageFreeCount:      clonePricingInt(v.InputImageFreeCount),
		InputImagePrice:          clonePricingFloat64(v.InputImagePrice),
		InputVideoReserveSeconds: clonePricingInt(v.InputVideoReserveSeconds),
	}
	if v.InputVideoPrices != nil {
		cp.InputVideoPrices = make(map[string]float64, len(v.InputVideoPrices))
		for k, p := range v.InputVideoPrices {
			cp.InputVideoPrices[k] = p
		}
	}
	if v.DurationTiers != nil {
		cp.DurationTiers = make([]ChannelVideoDurationTier, len(v.DurationTiers))
		for i, tier := range v.DurationTiers {
			tierCopy := tier
			if tier.WithAudio != nil {
				b := *tier.WithAudio
				tierCopy.WithAudio = &b
			}
			cp.DurationTiers[i] = tierCopy
		}
	}
	return cp
}

// IsEmpty reports whether the video pricing config carries no meaningful override.
func (v *ChannelVideoPricing) IsEmpty() bool {
	if v == nil {
		return true
	}
	return strings.TrimSpace(v.Unit) == "" &&
		v.AudioPrice == nil &&
		v.AudioMultiplier == nil &&
		len(v.DurationTiers) == 0 &&
		v.InputImageFreeCount == nil &&
		v.InputImagePrice == nil &&
		len(v.InputVideoPrices) == 0 &&
		v.InputVideoReserveSeconds == nil
}

// NormalizePricingCurrency validates and canonicalizes a pricing currency string ("USD" / "CNY").
// Blank defaults to "USD" so existing configs remain 100% unchanged.
func NormalizePricingCurrency(raw string) (string, error) {
	trimmed := strings.ToUpper(strings.TrimSpace(raw))
	if trimmed == "" {
		return PricingCurrencyUSD, nil
	}
	switch trimmed {
	case PricingCurrencyUSD, PricingCurrencyCNY:
		return trimmed, nil
	default:
		return "", infraerrors.BadRequest("INVALID_PRICING_CURRENCY",
			fmt.Sprintf("pricing_currency must be USD or CNY, got %q", raw))
	}
}

// ValidateCNYExchangeRate ensures an optional CNY exchange rate is finite and in (0, MaxCNYExchangeRate].
func ValidateCNYExchangeRate(field string, rate *float64) error {
	if rate == nil {
		return nil
	}
	v := *rate
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 || v > MaxCNYExchangeRate {
		return infraerrors.BadRequest("INVALID_CNY_EXCHANGE_RATE",
			fmt.Sprintf("%s must be > 0 and <= %.0f", field, MaxCNYExchangeRate))
	}
	return nil
}

// ValidateChannelVideoPricing validates structured video pricing settings on a channel model pricing row.
func ValidateChannelVideoPricing(vp *ChannelVideoPricing) error {
	if vp == nil || vp.IsEmpty() {
		return nil
	}
	unit := strings.ToLower(strings.TrimSpace(vp.Unit))
	if unit != "" && unit != ChannelVideoUnitPerSecond && unit != ChannelVideoUnitPerRequest {
		return infraerrors.BadRequest("INVALID_VIDEO_PRICING",
			fmt.Sprintf("video_pricing.unit must be %q or %q", ChannelVideoUnitPerSecond, ChannelVideoUnitPerRequest))
	}
	if vp.AudioPrice != nil {
		if math.IsNaN(*vp.AudioPrice) || math.IsInf(*vp.AudioPrice, 0) || *vp.AudioPrice < 0 || *vp.AudioPrice > maxChannelPriceValue {
			return infraerrors.BadRequest("INVALID_VIDEO_PRICING", "video_pricing.audio_price must be between 0 and 1000000")
		}
	}
	if vp.AudioMultiplier != nil {
		if math.IsNaN(*vp.AudioMultiplier) || math.IsInf(*vp.AudioMultiplier, 0) || *vp.AudioMultiplier <= 0 || *vp.AudioMultiplier > 100 {
			return infraerrors.BadRequest("INVALID_VIDEO_PRICING", "video_pricing.audio_multiplier must be > 0 and <= 100")
		}
	}
	if len(vp.DurationTiers) > maxChannelVideoDurationTiers {
		return infraerrors.BadRequest("INVALID_VIDEO_PRICING",
			fmt.Sprintf("video_pricing.duration_tiers cannot exceed %d entries", maxChannelVideoDurationTiers))
	}
	for i, tier := range vp.DurationTiers {
		if tier.DurationSeconds < 0 || tier.DurationSeconds > maxChannelVideoDurationSeconds {
			return infraerrors.BadRequest("INVALID_VIDEO_PRICING",
				fmt.Sprintf("video_pricing.duration_tiers[%d].duration_seconds must be between 0 and %d", i, maxChannelVideoDurationSeconds))
		}
		if math.IsNaN(tier.Price) || math.IsInf(tier.Price, 0) || tier.Price < 0 || tier.Price > maxChannelPriceValue {
			return infraerrors.BadRequest("INVALID_VIDEO_PRICING",
				fmt.Sprintf("video_pricing.duration_tiers[%d].price must be between 0 and 1000000", i))
		}
		tierUnit := strings.ToLower(strings.TrimSpace(tier.Unit))
		if tierUnit != "" && tierUnit != ChannelVideoUnitPerSecond && tierUnit != ChannelVideoUnitPerRequest {
			return infraerrors.BadRequest("INVALID_VIDEO_PRICING",
				fmt.Sprintf("video_pricing.duration_tiers[%d].unit must be %q or %q", i, ChannelVideoUnitPerSecond, ChannelVideoUnitPerRequest))
		}
	}
	if vp.InputImageFreeCount != nil && *vp.InputImageFreeCount < 0 {
		return infraerrors.BadRequest("INVALID_VIDEO_PRICING", "video_pricing.input_image_free_count must be >= 0")
	}
	if vp.InputImagePrice != nil {
		if math.IsNaN(*vp.InputImagePrice) || math.IsInf(*vp.InputImagePrice, 0) || *vp.InputImagePrice < 0 || *vp.InputImagePrice > maxChannelPriceValue {
			return infraerrors.BadRequest("INVALID_VIDEO_PRICING", "video_pricing.input_image_price must be between 0 and 1000000")
		}
	}
	if vp.InputVideoReserveSeconds != nil {
		if *vp.InputVideoReserveSeconds < 0 || *vp.InputVideoReserveSeconds > maxChannelVideoDurationSeconds {
			return infraerrors.BadRequest("INVALID_VIDEO_PRICING",
				fmt.Sprintf("video_pricing.input_video_reserve_seconds must be between 0 and %d", maxChannelVideoDurationSeconds))
		}
	}
	if len(vp.InputVideoPrices) > 0 {
		if len(vp.InputVideoPrices) > 32 {
			return infraerrors.BadRequest("INVALID_VIDEO_PRICING", "video_pricing.input_video_prices cannot exceed 32 resolution entries")
		}
		rawKeys := make([]string, 0, len(vp.InputVideoPrices))
		for k := range vp.InputVideoPrices {
			rawKeys = append(rawKeys, k)
		}
		sort.Strings(rawKeys)
		normalized := make(map[string]float64, len(vp.InputVideoPrices))
		hasPositive := false
		for _, rawKey := range rawKeys {
			normKey := strings.ToLower(strings.TrimSpace(rawKey))
			if normKey == "" || len(normKey) > 64 {
				return infraerrors.BadRequest("INVALID_VIDEO_PRICING",
					fmt.Sprintf("video_pricing.input_video_prices key %q is invalid", rawKey))
			}
			if _, dup := normalized[normKey]; dup {
				return infraerrors.BadRequest("INVALID_VIDEO_PRICING",
					fmt.Sprintf("video_pricing.input_video_prices has duplicate key %q after normalization to %q", rawKey, normKey))
			}
			price := vp.InputVideoPrices[rawKey]
			if math.IsNaN(price) || math.IsInf(price, 0) || price < 0 || price > maxChannelPriceValue {
				return infraerrors.BadRequest("INVALID_VIDEO_PRICING",
					fmt.Sprintf("video_pricing.input_video_prices[%q] must be between 0 and 1000000", rawKey))
			}
			if price > 0 {
				hasPositive = true
			}
			normalized[normKey] = price
		}
		if hasPositive && (vp.InputVideoReserveSeconds == nil || *vp.InputVideoReserveSeconds <= 0) {
			return infraerrors.BadRequest("INVALID_VIDEO_PRICING",
				"video_pricing.input_video_reserve_seconds must be > 0 when input_video_prices has positive rates")
		}
		vp.InputVideoPrices = normalized
	}
	return nil
}

// EffectiveCNYExchangeRate resolves the exchange rate (CNY per 1 balance unit) with precedence:
// entry override -> channel default -> DefaultDomesticCNYExchangeRate (7.14).
func EffectiveCNYExchangeRate(entryRate, channelRate *float64) float64 {
	if entryRate != nil && !math.IsNaN(*entryRate) && !math.IsInf(*entryRate, 0) && *entryRate > 0 {
		return *entryRate
	}
	if channelRate != nil && !math.IsNaN(*channelRate) && !math.IsInf(*channelRate, 0) && *channelRate > 0 {
		return *channelRate
	}
	return DefaultDomesticCNYExchangeRate
}

// ConvertCNYAmountToBalance converts a CNY-denominated amount into site balance units using
// exact shopspring/decimal division.
func ConvertCNYAmountToBalance(cnyAmount, exchangeRate float64) float64 {
	if cnyAmount == 0 || math.IsNaN(cnyAmount) || math.IsInf(cnyAmount, 0) {
		return 0
	}
	if exchangeRate <= 0 || math.IsNaN(exchangeRate) || math.IsInf(exchangeRate, 0) {
		exchangeRate = DefaultDomesticCNYExchangeRate
	}
	if exchangeRate == 1 {
		return cnyAmount
	}
	return decimal.NewFromFloat(cnyAmount).Div(decimal.NewFromFloat(exchangeRate)).InexactFloat64()
}

func convertOptionalCNYPrice(price *float64, rate float64) *float64 {
	if price == nil {
		return nil
	}
	converted := ConvertCNYAmountToBalance(*price, rate)
	return &converted
}

// isCNYDirectExchangeRate reports whether rate represents 1:1 RMB billing (no USD conversion).
func isCNYDirectExchangeRate(rate float64) bool {
	return !math.IsNaN(rate) && !math.IsInf(rate, 0) && math.Abs(rate-1.0) <= 1e-9
}

// NormalizeDisplayPricingCurrency canonicalizes a display pricing currency to "CNY" or "USD".
func NormalizeDisplayPricingCurrency(raw string) string {
	if strings.EqualFold(strings.TrimSpace(raw), PricingCurrencyCNY) {
		return PricingCurrencyCNY
	}
	return PricingCurrencyUSD
}

// hasConfiguredChannelPricingValues reports whether a pricing entry carries at least one
// explicit price or tier (including structured video pricing), distinguishing real price
// entries from allowlist-only pass-through rows that fall back to the USD catalog.
func hasConfiguredChannelPricingValues(p *ChannelModelPricing) bool {
	if p == nil {
		return false
	}
	if !pricingNeedsFallback(p) {
		return true
	}
	if p.VideoPricing != nil {
		if p.VideoPricing.AudioPrice != nil ||
			len(p.VideoPricing.DurationTiers) > 0 ||
			p.VideoPricing.InputImagePrice != nil ||
			len(p.VideoPricing.InputVideoPrices) > 0 {
			return true
		}
	}
	return false
}

// DisplayPricingCurrency returns "CNY" when this pricing entry represents direct 1:1 RMB
// pricing (not converted to USD), and "USD" otherwise.
func (p *ChannelModelPricing) DisplayPricingCurrency() string {
	if p == nil {
		return PricingCurrencyUSD
	}
	if strings.EqualFold(strings.TrimSpace(p.displayCurrency), PricingCurrencyCNY) {
		return PricingCurrencyCNY
	}
	if strings.EqualFold(strings.TrimSpace(p.PricingCurrency), PricingCurrencyCNY) &&
		hasConfiguredChannelPricingValues(p) &&
		p.CNYExchangeRate != nil && isCNYDirectExchangeRate(*p.CNYExchangeRate) {
		return PricingCurrencyCNY
	}
	return PricingCurrencyUSD
}

// ConvertChannelPricingToBalanceUnits converts a CNY-denominated ChannelModelPricing into
// balance-unit prices while leaving USD entries completely untouched.
// The converted clone has PricingCurrency set to USD so repeated calls are idempotent, while
// displayCurrency records "CNY" iff prices were directly denominated in 1:1 RMB (rate == 1).
func ConvertChannelPricingToBalanceUnits(entry *ChannelModelPricing, channelRate *float64) *ChannelModelPricing {
	if entry == nil {
		return nil
	}
	if !strings.EqualFold(strings.TrimSpace(entry.PricingCurrency), PricingCurrencyCNY) {
		return entry
	}
	rate := EffectiveCNYExchangeRate(entry.CNYExchangeRate, channelRate)
	cp := entry.Clone()
	cp.PricingCurrency = PricingCurrencyUSD
	cp.CNYExchangeRate = nil
	if isCNYDirectExchangeRate(rate) && hasConfiguredChannelPricingValues(&cp) {
		cp.displayCurrency = PricingCurrencyCNY
	} else {
		cp.displayCurrency = PricingCurrencyUSD
	}
	cp.InputPrice = convertOptionalCNYPrice(cp.InputPrice, rate)
	cp.OutputPrice = convertOptionalCNYPrice(cp.OutputPrice, rate)
	cp.CacheWritePrice = convertOptionalCNYPrice(cp.CacheWritePrice, rate)
	cp.CacheWrite1hPrice = convertOptionalCNYPrice(cp.CacheWrite1hPrice, rate)
	cp.CacheWrite12hPrice = convertOptionalCNYPrice(cp.CacheWrite12hPrice, rate)
	cp.CacheReadPrice = convertOptionalCNYPrice(cp.CacheReadPrice, rate)
	cp.ImageInputPrice = convertOptionalCNYPrice(cp.ImageInputPrice, rate)
	cp.ImageOutputPrice = convertOptionalCNYPrice(cp.ImageOutputPrice, rate)
	cp.PerRequestPrice = convertOptionalCNYPrice(cp.PerRequestPrice, rate)
	for i := range cp.Intervals {
		iv := &cp.Intervals[i]
		iv.InputPrice = convertOptionalCNYPrice(iv.InputPrice, rate)
		iv.OutputPrice = convertOptionalCNYPrice(iv.OutputPrice, rate)
		iv.CacheWritePrice = convertOptionalCNYPrice(iv.CacheWritePrice, rate)
		iv.CacheWrite1hPrice = convertOptionalCNYPrice(iv.CacheWrite1hPrice, rate)
		iv.CacheWrite12hPrice = convertOptionalCNYPrice(iv.CacheWrite12hPrice, rate)
		iv.CacheReadPrice = convertOptionalCNYPrice(iv.CacheReadPrice, rate)
		iv.PerRequestPrice = convertOptionalCNYPrice(iv.PerRequestPrice, rate)
	}
	if cp.VideoPricing != nil {
		cp.VideoPricing.AudioPrice = convertOptionalCNYPrice(cp.VideoPricing.AudioPrice, rate)
		cp.VideoPricing.InputImagePrice = convertOptionalCNYPrice(cp.VideoPricing.InputImagePrice, rate)
		if len(cp.VideoPricing.InputVideoPrices) > 0 {
			converted := make(map[string]float64, len(cp.VideoPricing.InputVideoPrices))
			for k, v := range cp.VideoPricing.InputVideoPrices {
				converted[k] = ConvertCNYAmountToBalance(v, rate)
			}
			cp.VideoPricing.InputVideoPrices = converted
		}
		for i := range cp.VideoPricing.DurationTiers {
			cp.VideoPricing.DurationTiers[i].Price = ConvertCNYAmountToBalance(cp.VideoPricing.DurationTiers[i].Price, rate)
		}
	}
	return &cp
}

// --- Official Domestic CNY Pricing & Peak/Valley Catalog (#848 & #849) ---

// DomesticOfficialPricingSpec describes canonical CNY official pricing & vendor peak/valley
// rules for a mainstream domestic AI model (text, image, or video).
type DomesticOfficialPricingSpec struct {
	Vendor              string
	BillingMode         BillingMode
	Currency            string // always PricingCurrencyCNY
	InputPrice          *float64
	OutputPrice         *float64
	CacheWritePrice     *float64
	CacheReadPrice      *float64
	ImageInputPrice     *float64
	ImageOutputPrice    *float64
	PerRequestPrice     *float64
	Intervals           []PricingInterval
	VideoPricing        *ChannelVideoPricing
	OfficialTimePricing *ChannelTimePricing
}

func domesticFloatPtr(v float64) *float64 { return &v }
func domesticBoolPtr(v bool) *bool        { return &v }

func officialDeepSeekTimePricing() *ChannelTimePricing {
	// Matches DeepSeek official peak schedule (billing_service.go:419):
	// 01:00–04:00 & 06:00–10:00 UTC weekdays = 09:00–12:00 & 14:00–18:00 Asia/Shanghai weekdays (2.0x).
	return &ChannelTimePricing{
		Timezone:     "Asia/Shanghai",
		WeekdaysOnly: true,
		Periods: []ChannelTimePricingPeriod{
			{StartTime: "09:00:00", EndTime: "12:00:00", Multiplier: 2.0},
			{StartTime: "14:00:00", EndTime: "18:00:00", Multiplier: 2.0},
		},
	}
}

func officialZhipuTimePricing() *ChannelTimePricing {
	return &ChannelTimePricing{
		Timezone:     "Asia/Shanghai",
		WeekdaysOnly: false,
		Periods: []ChannelTimePricingPeriod{
			{StartTime: "00:00:00", EndTime: "08:00:00", Multiplier: 0.5},
			{StartTime: "14:00:00", EndTime: "18:00:00", Multiplier: 1.2},
		},
	}
}

func officialQwenTimePricing() *ChannelTimePricing {
	return &ChannelTimePricing{
		Timezone:     "Asia/Shanghai",
		WeekdaysOnly: false,
		Periods: []ChannelTimePricingPeriod{
			{StartTime: "00:00:00", EndTime: "08:00:00", Multiplier: 0.5},
		},
	}
}

func cloneChannelTimePricing(src *ChannelTimePricing) *ChannelTimePricing {
	if src == nil {
		return nil
	}
	cp := &ChannelTimePricing{
		Timezone:     src.Timezone,
		WeekdaysOnly: src.WeekdaysOnly,
	}
	if src.Periods != nil {
		cp.Periods = append([]ChannelTimePricingPeriod(nil), src.Periods...)
	}
	return cp
}

// IsDomesticPlatform reports whether platform is a purely domestic China provider.
func IsDomesticPlatform(platform string) bool {
	switch strings.ToLower(strings.TrimSpace(platform)) {
	case PlatformDeepseek, PlatformZhipu, PlatformKimi, PlatformMiniMax:
		return true
	default:
		return false
	}
}

// domesticVendorMatchesPlatform reports whether a domestic catalog vendor is valid
// for a group's platform. Concrete domestic platforms only match their own vendor;
// generic/aggregator platforms (openai, anthropic, composite, empty) allow any
// domestic vendor; unrelated concrete platforms (gemini, antigravity, grok) do not.
func domesticVendorMatchesPlatform(vendor, platform string) bool {
	v := strings.ToLower(strings.TrimSpace(vendor))
	p := strings.ToLower(strings.TrimSpace(platform))
	if v == "" {
		return false
	}
	switch p {
	case PlatformDeepseek:
		return v == PlatformDeepseek
	case PlatformZhipu:
		return v == PlatformZhipu
	case PlatformKimi:
		return v == PlatformKimi
	case PlatformMiniMax:
		return v == PlatformMiniMax
	case PlatformOpenAI, PlatformAnthropic, PlatformComposite, "":
		return true
	default:
		return false
	}
}

func normalizeDomesticModelName(model string) string {
	m := strings.ToLower(NormalizeModelNameDashes(strings.TrimSpace(model)))
	if m == "" {
		return ""
	}
	// Strip common provider prefixes (e.g. "deepseek/", "zhipu/", "moonshot/", "minimax/", "dashscope/", "volcengine/").
	for _, prefix := range []string{"deepseek/", "zhipu/", "bigmodel/", "moonshot/", "kimi/", "minimax/", "qwen/", "dashscope/", "aliyun/", "doubao/", "volcengine/", "ark/", "kling/", "vidu/"} {
		if strings.HasPrefix(m, prefix) {
			m = strings.TrimPrefix(m, prefix)
			break
		}
	}
	return m
}

// LookupDomesticOfficialTimePricing returns the vendor's official peak/valley time-pricing
// schedule for a domestic model/platform, or nil if the vendor uses flat all-day pricing.
func LookupDomesticOfficialTimePricing(model, platform string) *ChannelTimePricing {
	m := normalizeDomesticModelName(model)
	p := strings.ToLower(strings.TrimSpace(platform))

	switch {
	case strings.HasPrefix(m, "deepseek-") || strings.Contains(m, "/deepseek-") || (m == "" && p == PlatformDeepseek):
		return officialDeepSeekTimePricing()
	case strings.HasPrefix(m, "glm-") || strings.HasPrefix(m, "chatglm") || (m == "" && p == PlatformZhipu):
		return officialZhipuTimePricing()
	case strings.HasPrefix(m, "qwen") || strings.HasPrefix(m, "qwq"):
		return officialQwenTimePricing()
	default:
		return nil
	}
}

func isDomesticDeepSeekFlashModel(m string) bool {
	seg := m
	if idx := strings.LastIndex(seg, "/"); idx >= 0 {
		seg = seg[idx+1:]
	}
	for _, prefix := range []string{
		"deepseek-v4.1-flash",
		"deepseek-v4-1-flash",
		"deepseek-v4-flash",
		"deepseek-flash",
	} {
		if seg == prefix ||
			strings.HasPrefix(seg, prefix+"-") ||
			strings.HasPrefix(seg, prefix+":") ||
			strings.HasPrefix(seg, prefix+"_") {
			return true
		}
	}
	return false
}

// LookupDomesticOfficialPricing returns canonical CNY pricing and official peak/valley rules
// for mainstream domestic models (text, image, and video).
// Returns (nil, false) for non-domestic or unrecognized models.
func LookupDomesticOfficialPricing(model string) (*DomesticOfficialPricingSpec, bool) {
	m := normalizeDomesticModelName(model)
	if m == "" {
		return nil, false
	}

	switch {
	// ---- DeepSeek ----
	case isDomesticDeepSeekFlashModel(m):
		return &DomesticOfficialPricingSpec{
			Vendor:              "deepseek",
			BillingMode:         BillingModeToken,
			Currency:            PricingCurrencyCNY,
			InputPrice:          domesticFloatPtr(1.0e-6),  // ¥1.0 / MTok (off-peak base; 2x peak = ¥2.0)
			OutputPrice:         domesticFloatPtr(4.0e-6),  // ¥4.0 / MTok (off-peak base; 2x peak = ¥8.0)
			CacheReadPrice:      domesticFloatPtr(0.02e-6), // ¥0.02 / MTok (off-peak base; 2x peak = ¥0.04)
			OfficialTimePricing: officialDeepSeekTimePricing(),
		}, true
	case strings.Contains(m, "deepseek-v4-pro"):
		return &DomesticOfficialPricingSpec{
			Vendor:              "deepseek",
			BillingMode:         BillingModeToken,
			Currency:            PricingCurrencyCNY,
			InputPrice:          domesticFloatPtr(4.5e-6),  // ¥4.5 / MTok (off-peak base)
			OutputPrice:         domesticFloatPtr(13.5e-6), // ¥13.5 / MTok
			CacheReadPrice:      domesticFloatPtr(0.15e-6), // ¥0.15 / MTok
			OfficialTimePricing: officialDeepSeekTimePricing(),
		}, true
	case strings.HasPrefix(m, "deepseek-reasoner") || strings.Contains(m, "deepseek-r1"):
		return &DomesticOfficialPricingSpec{
			Vendor:              "deepseek",
			BillingMode:         BillingModeToken,
			Currency:            PricingCurrencyCNY,
			InputPrice:          domesticFloatPtr(4.0e-6),  // ¥4 / MTok
			OutputPrice:         domesticFloatPtr(16.0e-6), // ¥16 / MTok
			CacheReadPrice:      domesticFloatPtr(1.0e-6),  // ¥1 / MTok
			OfficialTimePricing: officialDeepSeekTimePricing(),
		}, true
	case strings.HasPrefix(m, "deepseek-chat") || strings.Contains(m, "deepseek-v3"):
		return &DomesticOfficialPricingSpec{
			Vendor:              "deepseek",
			BillingMode:         BillingModeToken,
			Currency:            PricingCurrencyCNY,
			InputPrice:          domesticFloatPtr(2.0e-6), // ¥2 / MTok
			OutputPrice:         domesticFloatPtr(8.0e-6), // ¥8 / MTok
			CacheReadPrice:      domesticFloatPtr(0.2e-6), // ¥0.2 / MTok
			OfficialTimePricing: officialDeepSeekTimePricing(),
		}, true
	case strings.HasPrefix(m, "deepseek-") || strings.Contains(m, "/deepseek-"):
		// Remaining deepseek-* variants
		return &DomesticOfficialPricingSpec{
			Vendor:              "deepseek",
			BillingMode:         BillingModeToken,
			Currency:            PricingCurrencyCNY,
			InputPrice:          domesticFloatPtr(1.5e-6),  // ¥1.5 / MTok (off-peak base)
			OutputPrice:         domesticFloatPtr(4.5e-6),  // ¥4.5 / MTok
			CacheReadPrice:      domesticFloatPtr(0.05e-6), // ¥0.05 / MTok
			OfficialTimePricing: officialDeepSeekTimePricing(),
		}, true

	// ---- Zhipu (智谱 GLM / CogView / CogVideoX) ----
	case strings.HasPrefix(m, "cogvideox"):
		return &DomesticOfficialPricingSpec{
			Vendor:          "zhipu",
			BillingMode:     BillingModeVideo,
			Currency:        PricingCurrencyCNY,
			PerRequestPrice: domesticFloatPtr(0.50), // ¥0.50 / 5s default
			Intervals: []PricingInterval{
				{TierLabel: "720p", PerRequestPrice: domesticFloatPtr(0.50), SortOrder: 0},
				{TierLabel: "1080p", PerRequestPrice: domesticFloatPtr(1.00), SortOrder: 1},
			},
			VideoPricing: &ChannelVideoPricing{
				Unit:            ChannelVideoUnitPerRequest,
				AudioMultiplier: domesticFloatPtr(1.5),
				DurationTiers: []ChannelVideoDurationTier{
					{Resolution: "720p", DurationSeconds: 5, Price: 0.50, Unit: ChannelVideoUnitPerRequest},
					{Resolution: "720p", DurationSeconds: 10, Price: 1.00, Unit: ChannelVideoUnitPerRequest},
					{Resolution: "1080p", DurationSeconds: 5, Price: 1.00, Unit: ChannelVideoUnitPerRequest},
					{Resolution: "1080p", DurationSeconds: 10, Price: 2.00, Unit: ChannelVideoUnitPerRequest},
				},
			},
		}, true
	case strings.HasPrefix(m, "cogview"):
		return &DomesticOfficialPricingSpec{
			Vendor:          "zhipu",
			BillingMode:     BillingModeImage,
			Currency:        PricingCurrencyCNY,
			PerRequestPrice: domesticFloatPtr(0.06), // ¥0.06 / image
			Intervals: []PricingInterval{
				{TierLabel: "1K", PerRequestPrice: domesticFloatPtr(0.06), SortOrder: 0},
				{TierLabel: "2K", PerRequestPrice: domesticFloatPtr(0.12), SortOrder: 1},
			},
		}, true
	case strings.HasPrefix(m, "glm-5.3-flashx"):
		return &DomesticOfficialPricingSpec{
			Vendor:              "zhipu",
			BillingMode:         BillingModeToken,
			Currency:            PricingCurrencyCNY,
			InputPrice:          domesticFloatPtr(2.0e-6), // ¥2.0 / MTok
			OutputPrice:         domesticFloatPtr(7.0e-6), // ¥7.0 / MTok
			CacheReadPrice:      domesticFloatPtr(0.5e-6), // ¥0.5 / MTok
			OfficialTimePricing: officialZhipuTimePricing(),
		}, true
	case strings.HasPrefix(m, "glm-5.3-flash"):
		return &DomesticOfficialPricingSpec{
			Vendor:              "zhipu",
			BillingMode:         BillingModeToken,
			Currency:            PricingCurrencyCNY,
			InputPrice:          domesticFloatPtr(0.8e-6),  // ¥0.8 / MTok
			OutputPrice:         domesticFloatPtr(2.8e-6),  // ¥2.8 / MTok
			CacheReadPrice:      domesticFloatPtr(0.23e-6), // ¥0.23 / MTok
			OfficialTimePricing: officialZhipuTimePricing(),
		}, true
	case strings.HasPrefix(m, "glm-5.1") ||
		strings.HasPrefix(m, "glm-5.2") ||
		strings.HasPrefix(m, "glm-5.3") ||
		strings.HasPrefix(m, "glm-5.4"):
		return &DomesticOfficialPricingSpec{
			Vendor:              "zhipu",
			BillingMode:         BillingModeToken,
			Currency:            PricingCurrencyCNY,
			InputPrice:          domesticFloatPtr(8.0e-6),  // ¥8.0 / MTok
			OutputPrice:         domesticFloatPtr(28.0e-6), // ¥28.0 / MTok
			CacheReadPrice:      domesticFloatPtr(2.0e-6),  // ¥2.0 / MTok
			OfficialTimePricing: officialZhipuTimePricing(),
		}, true
	case strings.HasPrefix(m, "glm-5"):
		return &DomesticOfficialPricingSpec{
			Vendor:              "zhipu",
			BillingMode:         BillingModeToken,
			Currency:            PricingCurrencyCNY,
			InputPrice:          domesticFloatPtr(4.0e-6),  // ¥4.0 / MTok
			OutputPrice:         domesticFloatPtr(18.0e-6), // ¥18.0 / MTok
			CacheReadPrice:      domesticFloatPtr(1.0e-6),  // ¥1.0 / MTok
			OfficialTimePricing: officialZhipuTimePricing(),
		}, true
	case strings.Contains(m, "glm-4-flash") || strings.Contains(m, "glm-4.5-air") || strings.Contains(m, "glm-4-air"):
		return &DomesticOfficialPricingSpec{
			Vendor:              "zhipu",
			BillingMode:         BillingModeToken,
			Currency:            PricingCurrencyCNY,
			InputPrice:          domesticFloatPtr(0.5e-6), // ¥0.5 / MTok
			OutputPrice:         domesticFloatPtr(2.0e-6), // ¥2 / MTok
			CacheReadPrice:      domesticFloatPtr(0.1e-6), // ¥0.1 / MTok
			OfficialTimePricing: officialZhipuTimePricing(),
		}, true
	case strings.HasPrefix(m, "glm-"):
		return &DomesticOfficialPricingSpec{
			Vendor:              "zhipu",
			BillingMode:         BillingModeToken,
			Currency:            PricingCurrencyCNY,
			InputPrice:          domesticFloatPtr(2.0e-6), // ¥2 / MTok
			OutputPrice:         domesticFloatPtr(8.0e-6), // ¥8 / MTok
			CacheReadPrice:      domesticFloatPtr(0.4e-6), // ¥0.4 / MTok
			OfficialTimePricing: officialZhipuTimePricing(),
		}, true

	// ---- Kimi / Moonshot (月之暗面) ----
	// Note: k3.1-pro* is USD-priced and intentionally omitted from the CNY catalog.
	case strings.HasPrefix(m, "kimi-k3"):
		return &DomesticOfficialPricingSpec{
			Vendor:         "kimi",
			BillingMode:    BillingModeToken,
			Currency:       PricingCurrencyCNY,
			InputPrice:     domesticFloatPtr(20.0e-6),  // ¥20.0 / MTok
			OutputPrice:    domesticFloatPtr(100.0e-6), // ¥100.0 / MTok
			CacheReadPrice: domesticFloatPtr(2.0e-6),   // ¥2.0 / MTok
		}, true
	case strings.HasPrefix(m, "kimi-k2.7-code"):
		return &DomesticOfficialPricingSpec{
			Vendor:         "kimi",
			BillingMode:    BillingModeToken,
			Currency:       PricingCurrencyCNY,
			InputPrice:     domesticFloatPtr(6.5e-6),  // ¥6.5 / MTok
			OutputPrice:    domesticFloatPtr(27.0e-6), // ¥27.0 / MTok
			CacheReadPrice: domesticFloatPtr(1.3e-6),  // ¥1.3 / MTok
		}, true
	case strings.HasPrefix(m, "kimi-k2.6") || strings.HasPrefix(m, "kimi-for-coding"):
		return &DomesticOfficialPricingSpec{
			Vendor:         "kimi",
			BillingMode:    BillingModeToken,
			Currency:       PricingCurrencyCNY,
			InputPrice:     domesticFloatPtr(6.5e-6),  // ¥6.5 / MTok
			OutputPrice:    domesticFloatPtr(27.0e-6), // ¥27.0 / MTok
			CacheReadPrice: domesticFloatPtr(1.1e-6),  // ¥1.1 / MTok
		}, true
	case strings.HasPrefix(m, "kimi-k2.5"):
		return &DomesticOfficialPricingSpec{
			Vendor:         "kimi",
			BillingMode:    BillingModeToken,
			Currency:       PricingCurrencyCNY,
			InputPrice:     domesticFloatPtr(4.0e-6),  // ¥4.0 / MTok
			OutputPrice:    domesticFloatPtr(21.0e-6), // ¥21.0 / MTok
			CacheReadPrice: domesticFloatPtr(0.7e-6),  // ¥0.7 / MTok
		}, true
	case strings.HasPrefix(m, "kimi-"):
		return &DomesticOfficialPricingSpec{
			Vendor:         "kimi",
			BillingMode:    BillingModeToken,
			Currency:       PricingCurrencyCNY,
			InputPrice:     domesticFloatPtr(4.0e-6),  // ¥4.0 / MTok
			OutputPrice:    domesticFloatPtr(16.0e-6), // ¥16.0 / MTok
			CacheReadPrice: domesticFloatPtr(1.0e-6),  // ¥1.0 / MTok
		}, true
	case strings.HasPrefix(m, "moonshot-v1"):
		return &DomesticOfficialPricingSpec{
			Vendor:         "kimi",
			BillingMode:    BillingModeToken,
			Currency:       PricingCurrencyCNY,
			InputPrice:     domesticFloatPtr(12.0e-6), // ¥12 / MTok
			OutputPrice:    domesticFloatPtr(12.0e-6), // ¥12 / MTok
			CacheReadPrice: domesticFloatPtr(2.0e-6),
		}, true

	// ---- MiniMax (海螺视频 / M2 / M3) ----
	// Native minimax-h3 uses group-level MiniMaxH3BaseCost exclusively, so never return a channel preset.
	case strings.HasPrefix(m, "minimax-h3"):
		return nil, false
	case strings.HasPrefix(m, "hailuo") || strings.HasPrefix(m, "minimax-hailuo") || strings.HasPrefix(m, "video-01"):
		return &DomesticOfficialPricingSpec{
			Vendor:          "minimax",
			BillingMode:     BillingModeVideo,
			Currency:        PricingCurrencyCNY,
			PerRequestPrice: domesticFloatPtr(0.35), // ¥0.35 / s fallback
			Intervals: []PricingInterval{
				{TierLabel: "768p", PerRequestPrice: domesticFloatPtr(0.35), SortOrder: 0},
				{TierLabel: "1080p", PerRequestPrice: domesticFloatPtr(0.60), SortOrder: 1},
			},
			VideoPricing: &ChannelVideoPricing{
				Unit: ChannelVideoUnitPerSecond,
				DurationTiers: []ChannelVideoDurationTier{
					{Resolution: "768p", DurationSeconds: 6, Price: 2.00, Unit: ChannelVideoUnitPerRequest},
					{Resolution: "768p", DurationSeconds: 10, Price: 3.50, Unit: ChannelVideoUnitPerRequest},
					{Resolution: "1080p", DurationSeconds: 6, Price: 3.50, Unit: ChannelVideoUnitPerRequest},
				},
			},
		}, true
	case strings.HasPrefix(m, "minimax-m4"):
		return &DomesticOfficialPricingSpec{
			Vendor:         "minimax",
			BillingMode:    BillingModeToken,
			Currency:       PricingCurrencyCNY,
			InputPrice:     domesticFloatPtr(5.0e-6),  // ¥5.0 / MTok
			OutputPrice:    domesticFloatPtr(20.0e-6), // ¥20.0 / MTok
			CacheReadPrice: domesticFloatPtr(0.30e-6), // ¥0.30 / MTok
		}, true
	case strings.HasPrefix(m, "minimax-m3.1-flash"):
		return &DomesticOfficialPricingSpec{
			Vendor:         "minimax",
			BillingMode:    BillingModeToken,
			Currency:       PricingCurrencyCNY,
			InputPrice:     domesticFloatPtr(1.0e-6),  // ¥1.0 / MTok
			OutputPrice:    domesticFloatPtr(4.0e-6),  // ¥4.0 / MTok
			CacheReadPrice: domesticFloatPtr(0.10e-6), // ¥0.10 / MTok
		}, true
	case strings.HasPrefix(m, "minimax-m3"):
		return &DomesticOfficialPricingSpec{
			Vendor:         "minimax",
			BillingMode:    BillingModeToken,
			Currency:       PricingCurrencyCNY,
			InputPrice:     domesticFloatPtr(4.2e-6),  // ¥4.2 / MTok
			OutputPrice:    domesticFloatPtr(16.8e-6), // ¥16.8 / MTok
			CacheReadPrice: domesticFloatPtr(0.84e-6), // ¥0.84 / MTok
		}, true
	case strings.HasPrefix(m, "minimax-m2.7-highspeed"):
		return &DomesticOfficialPricingSpec{
			Vendor:         "minimax",
			BillingMode:    BillingModeToken,
			Currency:       PricingCurrencyCNY,
			InputPrice:     domesticFloatPtr(4.2e-6),  // ¥4.2 / MTok
			OutputPrice:    domesticFloatPtr(16.8e-6), // ¥16.8 / MTok
			CacheReadPrice: domesticFloatPtr(0.84e-6), // ¥0.84 / MTok
		}, true
	case strings.HasPrefix(m, "minimax-"):
		return &DomesticOfficialPricingSpec{
			Vendor:         "minimax",
			BillingMode:    BillingModeToken,
			Currency:       PricingCurrencyCNY,
			InputPrice:     domesticFloatPtr(2.1e-6),  // ¥2.1 / MTok
			OutputPrice:    domesticFloatPtr(8.4e-6),  // ¥8.4 / MTok
			CacheReadPrice: domesticFloatPtr(0.42e-6), // ¥0.42 / MTok
		}, true

	// ---- Qwen / Wan (通义千问 / 通义万相) ----
	case strings.HasPrefix(m, "wan2") || strings.HasPrefix(m, "wanx") || strings.HasPrefix(m, "wan-"):
		return &DomesticOfficialPricingSpec{
			Vendor:          "qwen",
			BillingMode:     BillingModeVideo,
			Currency:        PricingCurrencyCNY,
			PerRequestPrice: domesticFloatPtr(0.40), // ¥0.40 / s
			Intervals: []PricingInterval{
				{TierLabel: "480p", PerRequestPrice: domesticFloatPtr(0.24), SortOrder: 0},
				{TierLabel: "720p", PerRequestPrice: domesticFloatPtr(0.40), SortOrder: 1},
				{TierLabel: "1080p", PerRequestPrice: domesticFloatPtr(0.70), SortOrder: 2},
			},
			VideoPricing: &ChannelVideoPricing{
				Unit:            ChannelVideoUnitPerSecond,
				AudioMultiplier: domesticFloatPtr(1.5),
			},
		}, true
	case strings.HasPrefix(m, "qwen-image"):
		return &DomesticOfficialPricingSpec{
			Vendor:          "qwen",
			BillingMode:     BillingModeImage,
			Currency:        PricingCurrencyCNY,
			PerRequestPrice: domesticFloatPtr(0.15), // ¥0.15 / image
			Intervals: []PricingInterval{
				{TierLabel: "1K", PerRequestPrice: domesticFloatPtr(0.15), SortOrder: 0},
				{TierLabel: "2K", PerRequestPrice: domesticFloatPtr(0.25), SortOrder: 1},
			},
		}, true
	case strings.Contains(m, "qwen3-max") || strings.Contains(m, "qwen-max"):
		return &DomesticOfficialPricingSpec{
			Vendor:              "qwen",
			BillingMode:         BillingModeToken,
			Currency:            PricingCurrencyCNY,
			InputPrice:          domesticFloatPtr(2.4e-6),  // ¥2.4 / MTok
			OutputPrice:         domesticFloatPtr(9.6e-6),  // ¥9.6 / MTok
			CacheReadPrice:      domesticFloatPtr(0.48e-6), // ¥0.48 / MTok
			OfficialTimePricing: officialQwenTimePricing(),
		}, true
	case strings.Contains(m, "qwen3-turbo") || strings.Contains(m, "qwen-turbo") || strings.Contains(m, "qwen-flash"):
		return &DomesticOfficialPricingSpec{
			Vendor:              "qwen",
			BillingMode:         BillingModeToken,
			Currency:            PricingCurrencyCNY,
			InputPrice:          domesticFloatPtr(0.3e-6),  // ¥0.3 / MTok
			OutputPrice:         domesticFloatPtr(0.6e-6),  // ¥0.6 / MTok
			CacheReadPrice:      domesticFloatPtr(0.06e-6), // ¥0.06 / MTok
			OfficialTimePricing: officialQwenTimePricing(),
		}, true
	case strings.HasPrefix(m, "qwen") || strings.HasPrefix(m, "qwq"):
		return &DomesticOfficialPricingSpec{
			Vendor:              "qwen",
			BillingMode:         BillingModeToken,
			Currency:            PricingCurrencyCNY,
			InputPrice:          domesticFloatPtr(0.8e-6),  // ¥0.8 / MTok
			OutputPrice:         domesticFloatPtr(2.0e-6),  // ¥2.0 / MTok
			CacheReadPrice:      domesticFloatPtr(0.16e-6), // ¥0.16 / MTok
			OfficialTimePricing: officialQwenTimePricing(),
		}, true

	// ---- Doubao / Volcengine Ark (豆包 / Seedance / Seedream) ----
	case strings.Contains(m, "seedance"):
		return &DomesticOfficialPricingSpec{
			Vendor:          "doubao",
			BillingMode:     BillingModeVideo,
			Currency:        PricingCurrencyCNY,
			PerRequestPrice: domesticFloatPtr(0.50), // ¥0.50 / s
			Intervals: []PricingInterval{
				{TierLabel: "480p", PerRequestPrice: domesticFloatPtr(0.25), SortOrder: 0},
				{TierLabel: "720p", PerRequestPrice: domesticFloatPtr(0.50), SortOrder: 1},
				{TierLabel: "1080p", PerRequestPrice: domesticFloatPtr(0.90), SortOrder: 2},
			},
			VideoPricing: &ChannelVideoPricing{
				Unit:            ChannelVideoUnitPerSecond,
				AudioMultiplier: domesticFloatPtr(2.0),
				DurationTiers: []ChannelVideoDurationTier{
					{Resolution: "720p", DurationSeconds: 5, WithAudio: domesticBoolPtr(false), Price: 2.50, Unit: ChannelVideoUnitPerRequest},
					{Resolution: "720p", DurationSeconds: 5, WithAudio: domesticBoolPtr(true), Price: 5.00, Unit: ChannelVideoUnitPerRequest},
					{Resolution: "1080p", DurationSeconds: 5, WithAudio: domesticBoolPtr(false), Price: 4.50, Unit: ChannelVideoUnitPerRequest},
					{Resolution: "1080p", DurationSeconds: 5, WithAudio: domesticBoolPtr(true), Price: 9.00, Unit: ChannelVideoUnitPerRequest},
				},
			},
		}, true
	case strings.Contains(m, "seedream"):
		return &DomesticOfficialPricingSpec{
			Vendor:          "doubao",
			BillingMode:     BillingModeImage,
			Currency:        PricingCurrencyCNY,
			PerRequestPrice: domesticFloatPtr(0.20), // ¥0.20 / image
			Intervals: []PricingInterval{
				{TierLabel: "1K", PerRequestPrice: domesticFloatPtr(0.20), SortOrder: 0},
				{TierLabel: "2K", PerRequestPrice: domesticFloatPtr(0.25), SortOrder: 1},
				{TierLabel: "4K", PerRequestPrice: domesticFloatPtr(0.40), SortOrder: 2},
			},
		}, true
	case strings.HasPrefix(m, "doubao-embedding-vision"):
		return &DomesticOfficialPricingSpec{
			Vendor:          "doubao",
			BillingMode:     BillingModeToken,
			Currency:        PricingCurrencyCNY,
			InputPrice:      domesticFloatPtr(0.7e-6), // ¥0.7 / MTok
			ImageInputPrice: domesticFloatPtr(1.8e-6), // ¥1.8 / MTok
			OutputPrice:     domesticFloatPtr(0),
		}, true
	case strings.Contains(m, "doubao") && strings.Contains(m, "lite"):
		return &DomesticOfficialPricingSpec{
			Vendor:         "doubao",
			BillingMode:    BillingModeToken,
			Currency:       PricingCurrencyCNY,
			InputPrice:     domesticFloatPtr(0.3e-6),
			OutputPrice:    domesticFloatPtr(0.6e-6),
			CacheReadPrice: domesticFloatPtr(0.06e-6),
		}, true
	case strings.HasPrefix(m, "doubao-"):
		return &DomesticOfficialPricingSpec{
			Vendor:         "doubao",
			BillingMode:    BillingModeToken,
			Currency:       PricingCurrencyCNY,
			InputPrice:     domesticFloatPtr(0.8e-6),
			OutputPrice:    domesticFloatPtr(2.0e-6),
			CacheReadPrice: domesticFloatPtr(0.16e-6),
		}, true

	// ---- Kling (可灵) ----
	case strings.HasPrefix(m, "kling-image") || strings.HasPrefix(m, "kolors"):
		return &DomesticOfficialPricingSpec{
			Vendor:          "kling",
			BillingMode:     BillingModeImage,
			Currency:        PricingCurrencyCNY,
			PerRequestPrice: domesticFloatPtr(0.14),
			Intervals: []PricingInterval{
				{TierLabel: "1K", PerRequestPrice: domesticFloatPtr(0.14), SortOrder: 0},
				{TierLabel: "2K", PerRequestPrice: domesticFloatPtr(0.28), SortOrder: 1},
			},
		}, true
	case strings.HasPrefix(m, "kling"):
		return &DomesticOfficialPricingSpec{
			Vendor:          "kling",
			BillingMode:     BillingModeVideo,
			Currency:        PricingCurrencyCNY,
			PerRequestPrice: domesticFloatPtr(0.40), // ¥0.40 / s
			Intervals: []PricingInterval{
				{TierLabel: "720p", PerRequestPrice: domesticFloatPtr(0.40), SortOrder: 0},
				{TierLabel: "1080p", PerRequestPrice: domesticFloatPtr(0.70), SortOrder: 1},
			},
			VideoPricing: &ChannelVideoPricing{
				Unit:            ChannelVideoUnitPerSecond,
				AudioMultiplier: domesticFloatPtr(2.0),
				DurationTiers: []ChannelVideoDurationTier{
					{Resolution: "720p", DurationSeconds: 5, WithAudio: domesticBoolPtr(false), Price: 2.00, Unit: ChannelVideoUnitPerRequest},
					{Resolution: "720p", DurationSeconds: 10, WithAudio: domesticBoolPtr(false), Price: 4.00, Unit: ChannelVideoUnitPerRequest},
					{Resolution: "1080p", DurationSeconds: 5, WithAudio: domesticBoolPtr(false), Price: 3.50, Unit: ChannelVideoUnitPerRequest},
					{Resolution: "1080p", DurationSeconds: 10, WithAudio: domesticBoolPtr(false), Price: 7.00, Unit: ChannelVideoUnitPerRequest},
				},
			},
		}, true

	// ---- Vidu ----
	case strings.HasPrefix(m, "vidu"):
		return &DomesticOfficialPricingSpec{
			Vendor:          "vidu",
			BillingMode:     BillingModeVideo,
			Currency:        PricingCurrencyCNY,
			PerRequestPrice: domesticFloatPtr(0.35),
			Intervals: []PricingInterval{
				{TierLabel: "720p", PerRequestPrice: domesticFloatPtr(0.35), SortOrder: 0},
				{TierLabel: "1080p", PerRequestPrice: domesticFloatPtr(0.65), SortOrder: 1},
			},
			VideoPricing: &ChannelVideoPricing{
				Unit:            ChannelVideoUnitPerSecond,
				AudioMultiplier: domesticFloatPtr(1.5),
			},
		}, true
	}

	return nil, false
}

// BuildChannelModelPricingFromDomesticDefault synthesizes a balance-denominated ChannelModelPricing
// from the canonical domestic CNY catalog when ch.DomesticDefaultPricingEnabled is enabled and no
// explicit channel pricing entry exists for model.
func BuildChannelModelPricingFromDomesticDefault(ch *Channel, platform, model string) *ChannelModelPricing {
	if ch == nil || !ch.DomesticDefaultPricingEnabled {
		return nil
	}
	spec, ok := LookupDomesticOfficialPricing(model)
	if !ok || spec == nil || !domesticVendorMatchesPlatform(spec.Vendor, platform) {
		return nil
	}
	entry := &ChannelModelPricing{
		ChannelID:        ch.ID,
		Platform:         platform,
		Models:           []string{model},
		BillingMode:      spec.BillingMode,
		PricingCurrency:  PricingCurrencyCNY,
		CNYExchangeRate:  clonePricingFloat64(ch.DomesticCNYExchangeRate),
		InputPrice:       clonePricingFloat64(spec.InputPrice),
		OutputPrice:      clonePricingFloat64(spec.OutputPrice),
		CacheWritePrice:  clonePricingFloat64(spec.CacheWritePrice),
		CacheReadPrice:   clonePricingFloat64(spec.CacheReadPrice),
		ImageInputPrice:  clonePricingFloat64(spec.ImageInputPrice),
		ImageOutputPrice: clonePricingFloat64(spec.ImageOutputPrice),
		PerRequestPrice:  clonePricingFloat64(spec.PerRequestPrice),
		VideoPricing:     spec.VideoPricing.Clone(),
	}
	if len(spec.Intervals) > 0 {
		entry.Intervals = make([]PricingInterval, len(spec.Intervals))
		for i := range spec.Intervals {
			entry.Intervals[i] = clonePricingInterval(spec.Intervals[i])
		}
	}
	if ch.DomesticOfficialPeakEnabled && spec.OfficialTimePricing != nil &&
		(spec.BillingMode == "" || spec.BillingMode == BillingModeToken) {
		entry.TimePricing = cloneChannelTimePricing(spec.OfficialTimePricing)
	}
	return ConvertChannelPricingToBalanceUnits(entry, ch.DomesticCNYExchangeRate)
}

// --- Structured Channel Video Cost Engine (#849 Part a) ---

// matchVideoDurationTier picks the most specific matching tier from tiers.
// Specificity score: exact resolution (+4) + exact duration (+2) + exact audio (+1).
func matchVideoDurationTier(tiers []ChannelVideoDurationTier, resolution string, durationSeconds int, withAudio bool) *ChannelVideoDurationTier {
	resLower := strings.ToLower(strings.TrimSpace(resolution))
	var best *ChannelVideoDurationTier
	bestScore := -1
	for i := range tiers {
		tier := &tiers[i]
		score := 0
		tierRes := strings.ToLower(strings.TrimSpace(tier.Resolution))
		if tierRes != "" {
			if tierRes != resLower {
				continue
			}
			score += 4
		}
		if tier.DurationSeconds > 0 {
			if tier.DurationSeconds != durationSeconds {
				continue
			}
			score += 2
		}
		if tier.WithAudio != nil {
			if *tier.WithAudio != withAudio {
				continue
			}
			score++
		}
		if score > bestScore {
			bestScore = score
			best = tier
		}
	}
	return best
}

// calculateChannelVideoCost computes exact decimal cost for BillingModeVideo entries carrying
// structured VideoPricing (per_second / per_request, duration+resolution tiers, audio pricing).
func (s *BillingService) calculateChannelVideoCost(resolved *ResolvedPricing, input CostInput) (*CostBreakdown, error) {
	vp := resolved.channelPricing.VideoPricing
	videoCount := input.RequestCount
	if videoCount <= 0 {
		videoCount = 1
	}
	durationSeconds := input.VideoDurationSeconds
	if durationSeconds <= 0 {
		if input.UsageUnits > 0 {
			durationSeconds = int(math.Round(input.UsageUnits / float64(videoCount)))
		}
		if durationSeconds <= 0 {
			durationSeconds = 1
		}
	}
	resolution := strings.TrimSpace(input.SizeTier)

	defaultUnit := strings.ToLower(strings.TrimSpace(vp.Unit))
	if defaultUnit == "" {
		defaultUnit = ChannelVideoUnitPerSecond
	}

	var unitPriceDec decimal.Decimal
	effectiveUnit := defaultUnit
	audioAlreadyPriced := false

	if tier := matchVideoDurationTier(vp.DurationTiers, resolution, durationSeconds, input.VideoWithAudio); tier != nil {
		unitPriceDec = decimal.NewFromFloat(tier.Price)
		if tierUnit := strings.ToLower(strings.TrimSpace(tier.Unit)); tierUnit != "" {
			effectiveUnit = tierUnit
		}
		if tier.WithAudio != nil {
			audioAlreadyPriced = true
		}
	} else {
		var unitPrice float64
		matchedTier := false
		if resolution != "" && input.Resolver != nil {
			unitPrice, matchedTier = input.Resolver.LookupRequestTierPrice(resolved, resolution)
		}
		if !matchedTier {
			unitPrice = resolved.DefaultPerRequestPrice
		}
		unitPriceDec = decimal.NewFromFloat(unitPrice)
	}

	if input.VideoWithAudio && !audioAlreadyPriced {
		if vp.AudioMultiplier != nil && *vp.AudioMultiplier > 0 {
			unitPriceDec = unitPriceDec.Mul(decimal.NewFromFloat(*vp.AudioMultiplier))
		}
		if vp.AudioPrice != nil && *vp.AudioPrice > 0 {
			unitPriceDec = unitPriceDec.Add(decimal.NewFromFloat(*vp.AudioPrice))
		}
	}

	var quantity decimal.Decimal
	if effectiveUnit == ChannelVideoUnitPerRequest {
		quantity = decimal.NewFromInt(int64(videoCount))
	} else {
		quantity = decimal.NewFromInt(int64(videoCount) * int64(durationSeconds))
	}

	rateMult := input.RateMultiplier
	if rateMult < 0 {
		rateMult = 0
	}
	timeMult := resolvedChannelTimeMultiplier(resolved, input.PricingAt)
	if timeMult <= 0 {
		timeMult = 1
	}

	totalCostDec := unitPriceDec.Mul(quantity)
	if input.VideoHasInputVideo {
		if inputUnitPrice, configured, matched := LookupInputVideoUnitPrice(vp, input.VideoProvider, input.Model, resolution); configured && matched && inputUnitPrice > 0 {
			var inputSecs float64
			if input.VideoInputSeconds != nil && !math.IsNaN(*input.VideoInputSeconds) && !math.IsInf(*input.VideoInputSeconds, 0) && *input.VideoInputSeconds >= 0 {
				inputSecs = *input.VideoInputSeconds
			} else if vp.InputVideoReserveSeconds != nil && *vp.InputVideoReserveSeconds > 0 {
				inputSecs = float64(*vp.InputVideoReserveSeconds)
			}
			if inputSecs > 0 {
				totalCostDec = totalCostDec.Add(decimal.NewFromFloat(inputUnitPrice).Mul(decimal.NewFromFloat(inputSecs)))
			}
		}
	}
	if timeMult != 1 {
		totalCostDec = totalCostDec.Mul(decimal.NewFromFloat(timeMult))
	}
	if imgSurcharge := CalculateVideoInputImageSurcharge(vp, input.VideoInputImageCount); imgSurcharge.IsPositive() {
		totalCostDec = totalCostDec.Add(imgSurcharge)
	}
	actualCostDec := totalCostDec.Mul(decimal.NewFromFloat(rateMult))

	return &CostBreakdown{
		TotalCost:   totalCostDec.InexactFloat64(),
		ActualCost:  actualCostDec.InexactFloat64(),
		BillingMode: string(BillingModeVideo),
	}, nil
}

// CalculateVideoInputImageSurcharge returns the per-task input-image surcharge
// max(0, inputImageCount - freeCount) * inputImagePrice in balance units (#1503).
// It is charged once per task and is NOT multiplied by output seconds or time-of-day pricing.
func CalculateVideoInputImageSurcharge(vp *ChannelVideoPricing, inputImageCount int) decimal.Decimal {
	if vp == nil || vp.InputImagePrice == nil || *vp.InputImagePrice <= 0 || math.IsNaN(*vp.InputImagePrice) || math.IsInf(*vp.InputImagePrice, 0) {
		return decimal.Zero
	}
	if inputImageCount <= 0 {
		return decimal.Zero
	}
	freeCount := 0
	if vp.InputImageFreeCount != nil && *vp.InputImageFreeCount > 0 {
		freeCount = *vp.InputImageFreeCount
	}
	billable := inputImageCount - freeCount
	if billable <= 0 {
		return decimal.Zero
	}
	return decimal.NewFromInt(int64(billable)).Mul(decimal.NewFromFloat(*vp.InputImagePrice))
}

// LookupInputVideoUnitPrice resolves the per-second reference-video unit price
// for the task's output resolution (#1505).
// Returns (price, configured, matched):
//   - configured == false when input_video_prices is empty (legacy behavior, no charge).
//   - configured == true && matched == false when the output resolution has no price entry
//     (caller must reject before upstream when the request includes an input video).
//   - configured == true && matched == true && price == 0 means explicitly free.
func LookupInputVideoUnitPrice(vp *ChannelVideoPricing, provider, model, resolution string) (price float64, configured bool, matched bool) {
	if vp == nil || len(vp.InputVideoPrices) == 0 {
		return 0, false, false
	}
	lookupKey := func(target string) (float64, bool) {
		if target == "" {
			return 0, false
		}
		if p, ok := vp.InputVideoPrices[target]; ok {
			return p, true
		}
		for k, p := range vp.InputVideoPrices {
			if strings.ToLower(strings.TrimSpace(k)) == target {
				return p, true
			}
		}
		return 0, false
	}

	rawRes := strings.ToLower(strings.TrimSpace(resolution))
	if rawRes != "" {
		if p, ok := lookupKey(rawRes); ok {
			return p, true, true
		}
	}
	normRes := NormalizeVideoBillingResolutionForProvider(provider, model, resolution)
	if p, ok := lookupKey(normRes); ok {
		return p, true, true
	}
	return 0, true, false
}

// parseVideoUsageInputSeconds extracts top-level usage.input_seconds from a
// completed video task status body (#1505). Returns nil when absent, null,
// non-numeric, negative, or non-finite; explicit 0 returns pointer to 0.
func parseVideoUsageInputSeconds(body []byte) *float64 {
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return nil
	}
	val := gjson.GetBytes(body, "usage.input_seconds")
	if !val.Exists() || val.Type != gjson.Number {
		return nil
	}
	f := val.Float()
	if math.IsNaN(f) || math.IsInf(f, 0) || f < 0 {
		return nil
	}
	return &f
}

// parseVideoWithAudioFlag extracts whether a video generation request requested audio output.
// Recognizes common domestic & international parameter names: generate_audio, with_audio, audio, sound.
func parseVideoWithAudioFlag(body []byte) bool {
	val, _ := parseVideoWithAudioFlagExplicit(body)
	return val
}

// parseVideoWithAudioFlagExplicit parses explicit audio flags and also reports
// whether any recognized audio parameter was present in the JSON payload.
func parseVideoWithAudioFlagExplicit(body []byte) (value bool, present bool) {
	if len(body) == 0 || !gjson.ValidBytes(body) {
		return false, false
	}
	for _, key := range []string{"generate_audio", "with_audio", "audio", "sound"} {
		res := gjson.GetBytes(body, key)
		if !res.Exists() {
			continue
		}
		return parseVideoAudioJSONField(body, key), true
	}
	return false, false
}

func parseVideoAudioJSONField(body []byte, key string) bool {
	res := gjson.GetBytes(body, key)
	if !res.Exists() {
		return false
	}
	switch res.Type {
	case gjson.True:
		return true
	case gjson.Number:
		return res.Float() > 0
	case gjson.String:
		return parseVideoAudioString(res.String())
	default:
		return false
	}
}

func parseVideoAudioString(raw string) bool {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "true", "on", "enable", "enabled", "yes", "1":
		return true
	default:
		return false
	}
}
