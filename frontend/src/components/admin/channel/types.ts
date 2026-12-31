import type {
  BillingMode,
  ChannelTimePricing,
  ChannelVideoDurationTier,
  ChannelVideoPricing,
  ChannelVideoUnit,
  PricingCurrency,
  PricingInterval,
} from '@/api/admin/channels'

type TranslateFn = (key: string, params?: Record<string, unknown>) => string

export interface IntervalFormEntry {
  min_tokens: number
  max_tokens: number | null
  tier_label: string
  input_price: number | string | null
  output_price: number | string | null
  cache_write_price: number | string | null
  cache_write_1h_price?: number | string | null
  cache_write_12h_price?: number | string | null
  cache_read_price: number | string | null
  input_multiplier: number | string | null
  output_multiplier: number | string | null
  cache_write_multiplier: number | string | null
  cache_read_multiplier: number | string | null
  per_request_price: number | string | null
  sort_order: number
}

export interface VideoDurationTierFormEntry {
  resolution: string
  duration_seconds: number | string | null
  with_audio: 'any' | 'true' | 'false'
  price: number | string | null
  unit: '' | ChannelVideoUnit
}

export interface VideoPricingFormEntry {
  unit: ChannelVideoUnit
  audio_price: number | string | null
  audio_multiplier: number | string | null
  duration_tiers: VideoDurationTierFormEntry[]
  input_image_free_count?: number | string | null
  input_image_price?: number | string | null
  input_video_prices?: Record<string, number> | null
  input_video_reserve_seconds?: number | string | null
}

export interface PricingFormEntry {
  _uid?: string
  models: string[]
  billing_mode: BillingMode
  pricing_currency?: PricingCurrency
  cny_exchange_rate?: number | string | null
  input_price: number | string | null
  output_price: number | string | null
  cache_write_price: number | string | null
  cache_write_1h_price?: number | string | null
  cache_write_12h_price?: number | string | null
  cache_read_price: number | string | null
  fast_multiplier?: number | string | null
  flex_multiplier?: number | string | null
  ultrafast_multiplier?: number | string | null
  max_reasoning_effort_multiplier?: number | string | null
  image_input_price: number | string | null
  image_output_price: number | string | null
  per_request_price: number | string | null
  intervals: IntervalFormEntry[]
  time_pricing: TimePricingFormEntry
  video_pricing?: VideoPricingFormEntry
}

export interface TimePricingPeriodFormEntry {
  start_time: string
  end_time: string
  multiplier: number | string
}

export interface TimePricingFormEntry {
  timezone: string
  weekdays_only: boolean
  periods: TimePricingPeriodFormEntry[]
}

export const DEFAULT_TIME_PRICING_TIMEZONE = 'Asia/Shanghai'
export const DEFAULT_DOMESTIC_CNY_EXCHANGE_RATE = 7.14
export const NEW_DOMESTIC_CHANNEL_CNY_EXCHANGE_RATE = 1

export const DOMESTIC_CHANNEL_PLATFORMS = new Set(['deepseek', 'zhipu', 'kimi', 'minimax'])

export function isDomesticChannelPlatform(platform?: string | null): boolean {
  return Boolean(platform && DOMESTIC_CHANNEL_PLATFORMS.has(platform.toLowerCase()))
}

export function createDefaultVideoPricingForm(): VideoPricingFormEntry {
  return {
    unit: 'per_second',
    audio_price: null,
    audio_multiplier: null,
    duration_tiers: [],
  }
}

export function apiVideoPricingToForm(value: ChannelVideoPricing | null | undefined): VideoPricingFormEntry {
  if (!value) return createDefaultVideoPricingForm()
  const form: VideoPricingFormEntry = {
    unit: value.unit === 'per_request' ? 'per_request' : 'per_second',
    audio_price: value.audio_price ?? null,
    audio_multiplier: value.audio_multiplier ?? null,
    duration_tiers: (value.duration_tiers || []).map(tier => ({
      resolution: tier.resolution || '',
      duration_seconds: tier.duration_seconds && tier.duration_seconds > 0 ? tier.duration_seconds : null,
      with_audio: tier.with_audio === true ? 'true' : tier.with_audio === false ? 'false' : 'any',
      price: tier.price ?? null,
      unit: tier.unit === 'per_request' || tier.unit === 'per_second' ? tier.unit : '',
    })),
  }
  if (value.input_image_free_count != null) {
    form.input_image_free_count = value.input_image_free_count
  }
  if (value.input_image_price != null) {
    form.input_image_price = value.input_image_price
  }
  if (value.input_video_prices && Object.keys(value.input_video_prices).length > 0) {
    form.input_video_prices = { ...value.input_video_prices }
  }
  if (value.input_video_reserve_seconds != null) {
    form.input_video_reserve_seconds = value.input_video_reserve_seconds
  }
  return form
}

export function formVideoPricingToAPI(
  billingMode: BillingMode,
  value: VideoPricingFormEntry | null | undefined,
): ChannelVideoPricing | null {
  if (billingMode !== 'video' || !value) return null
  const audioPrice = toNullableNumber(value.audio_price)
  const audioMultiplier = toNullableNumber(value.audio_multiplier)
  const durationTiers: ChannelVideoDurationTier[] = (value.duration_tiers || [])
    .filter(tier => tier.price !== null && tier.price !== '' && Number.isFinite(Number(tier.price)))
    .map(tier => ({
      resolution: tier.resolution.trim(),
      duration_seconds: tier.duration_seconds != null && tier.duration_seconds !== '' ? Math.max(0, Math.round(Number(tier.duration_seconds))) : 0,
      with_audio: tier.with_audio === 'true' ? true : tier.with_audio === 'false' ? false : null,
      price: Number(tier.price),
      unit: (tier.unit || '') as ChannelVideoUnit | '',
    }))
  const inputImageFreeCountRaw = toNullableNumber(value.input_image_free_count)
  const inputImageFreeCount = inputImageFreeCountRaw !== null ? Math.round(inputImageFreeCountRaw) : null
  const inputImagePrice = toNullableNumber(value.input_image_price)
  const inputVideoReserveSecondsRaw = toNullableNumber(value.input_video_reserve_seconds)
  const inputVideoReserveSeconds = inputVideoReserveSecondsRaw !== null ? Math.round(inputVideoReserveSecondsRaw) : null
  const inputVideoPrices: Record<string, number> = {}
  for (const [k, raw] of Object.entries(value.input_video_prices ?? {})) {
    const key = k.trim().toLowerCase()
    const num = toNullableNumber(raw)
    if (key && num !== null) {
      inputVideoPrices[key] = num
    }
  }
  const hasInputVideoPrices = Object.keys(inputVideoPrices).length > 0
  const hasCustomUnit = value.unit === 'per_request'
  if (
    !hasCustomUnit &&
    audioPrice === null &&
    audioMultiplier === null &&
    durationTiers.length === 0 &&
    inputImageFreeCount === null &&
    inputImagePrice === null &&
    !hasInputVideoPrices &&
    inputVideoReserveSeconds === null
  ) {
    return null
  }
  const apiValue: ChannelVideoPricing = {
    unit: value.unit || 'per_second',
    audio_price: audioPrice,
    audio_multiplier: audioMultiplier,
    duration_tiers: durationTiers,
  }
  if (inputImageFreeCount !== null) {
    apiValue.input_image_free_count = inputImageFreeCount
  }
  if (inputImagePrice !== null) {
    apiValue.input_image_price = inputImagePrice
  }
  if (hasInputVideoPrices) {
    apiValue.input_video_prices = inputVideoPrices
  }
  if (inputVideoReserveSeconds !== null) {
    apiValue.input_video_reserve_seconds = inputVideoReserveSeconds
  }
  return apiValue
}

export function validateVideoPricing(
  billingMode: BillingMode,
  value: VideoPricingFormEntry | null | undefined,
  t: TranslateFn,
): string | null {
  if (billingMode !== 'video' || !value) return null
  if (value.audio_price != null && value.audio_price !== '') {
    const n = Number(value.audio_price)
    if (!Number.isFinite(n) || n < 0) {
      return t('admin.channels.form.videoPricingInvalidAudioPrice')
    }
  }
  if (value.audio_multiplier != null && value.audio_multiplier !== '') {
    const n = Number(value.audio_multiplier)
    if (!Number.isFinite(n) || n <= 0) {
      return t('admin.channels.form.videoPricingInvalidAudioMultiplier')
    }
  }
  for (const tier of value.duration_tiers || []) {
    if (tier.price === null || tier.price === '' || !Number.isFinite(Number(tier.price)) || Number(tier.price) < 0) {
      return t('admin.channels.form.videoPricingInvalidTierPrice')
    }
    if (tier.duration_seconds != null && tier.duration_seconds !== '') {
      const d = Number(tier.duration_seconds)
      if (!Number.isFinite(d) || d < 0 || d > 600) {
        return t('admin.channels.form.videoPricingInvalidDuration')
      }
    }
  }
  return null
}

export interface DomesticMediaPreset {
  key: string
  billing_mode: 'video' | 'image'
  labelKey: string
  models: string[]
  pricing_currency: PricingCurrency
  per_request_price: number
  intervals: { tier_label: string; per_request_price: number }[]
  video_pricing?: VideoPricingFormEntry
}

export const DOMESTIC_MEDIA_PRESETS: DomesticMediaPreset[] = [
  {
    key: 'kling',
    billing_mode: 'video',
    labelKey: 'admin.channels.form.mediaPresetKling',
    models: ['kling-v2'],
    pricing_currency: 'CNY',
    per_request_price: 0.4,
    intervals: [
      { tier_label: '720p', per_request_price: 0.4 },
      { tier_label: '1080p', per_request_price: 0.7 },
    ],
    video_pricing: {
      unit: 'per_second',
      audio_price: null,
      audio_multiplier: 2,
      duration_tiers: [
        { resolution: '720p', duration_seconds: 5, with_audio: 'false', price: 2.0, unit: 'per_request' },
        { resolution: '720p', duration_seconds: 10, with_audio: 'false', price: 4.0, unit: 'per_request' },
        { resolution: '1080p', duration_seconds: 5, with_audio: 'false', price: 3.5, unit: 'per_request' },
        { resolution: '1080p', duration_seconds: 10, with_audio: 'false', price: 7.0, unit: 'per_request' },
      ],
    },
  },
  {
    key: 'hailuo',
    billing_mode: 'video',
    labelKey: 'admin.channels.form.mediaPresetHailuo',
    models: ['hailuo-02'],
    pricing_currency: 'CNY',
    per_request_price: 0.35,
    intervals: [
      { tier_label: '768p', per_request_price: 0.35 },
      { tier_label: '1080p', per_request_price: 0.6 },
    ],
    video_pricing: {
      unit: 'per_second',
      audio_price: null,
      audio_multiplier: null,
      duration_tiers: [
        { resolution: '768p', duration_seconds: 6, with_audio: 'any', price: 2.0, unit: 'per_request' },
        { resolution: '768p', duration_seconds: 10, with_audio: 'any', price: 3.5, unit: 'per_request' },
        { resolution: '1080p', duration_seconds: 6, with_audio: 'any', price: 3.5, unit: 'per_request' },
      ],
    },
  },
  {
    key: 'seedance',
    billing_mode: 'video',
    labelKey: 'admin.channels.form.mediaPresetSeedance',
    models: ['doubao-seedance-1-0-pro'],
    pricing_currency: 'CNY',
    per_request_price: 0.5,
    intervals: [
      { tier_label: '480p', per_request_price: 0.25 },
      { tier_label: '720p', per_request_price: 0.5 },
      { tier_label: '1080p', per_request_price: 0.9 },
    ],
    video_pricing: {
      unit: 'per_second',
      audio_price: null,
      audio_multiplier: 2,
      duration_tiers: [
        { resolution: '720p', duration_seconds: 5, with_audio: 'false', price: 2.5, unit: 'per_request' },
        { resolution: '720p', duration_seconds: 5, with_audio: 'true', price: 5.0, unit: 'per_request' },
        { resolution: '1080p', duration_seconds: 5, with_audio: 'false', price: 4.5, unit: 'per_request' },
        { resolution: '1080p', duration_seconds: 5, with_audio: 'true', price: 9.0, unit: 'per_request' },
      ],
    },
  },
  {
    key: 'wan',
    billing_mode: 'video',
    labelKey: 'admin.channels.form.mediaPresetWan',
    models: ['wan2.1-t2v'],
    pricing_currency: 'CNY',
    per_request_price: 0.4,
    intervals: [
      { tier_label: '480p', per_request_price: 0.24 },
      { tier_label: '720p', per_request_price: 0.4 },
      { tier_label: '1080p', per_request_price: 0.7 },
    ],
    video_pricing: {
      unit: 'per_second',
      audio_price: null,
      audio_multiplier: 1.5,
      duration_tiers: [],
    },
  },
  {
    key: 'cogvideox',
    billing_mode: 'video',
    labelKey: 'admin.channels.form.mediaPresetCogVideoX',
    models: ['cogvideox-3'],
    pricing_currency: 'CNY',
    per_request_price: 0.5,
    intervals: [
      { tier_label: '720p', per_request_price: 0.5 },
      { tier_label: '1080p', per_request_price: 1.0 },
    ],
    video_pricing: {
      unit: 'per_request',
      audio_price: null,
      audio_multiplier: 1.5,
      duration_tiers: [
        { resolution: '720p', duration_seconds: 5, with_audio: 'any', price: 0.5, unit: 'per_request' },
        { resolution: '1080p', duration_seconds: 5, with_audio: 'any', price: 1.0, unit: 'per_request' },
      ],
    },
  },
  {
    key: 'seedream',
    billing_mode: 'image',
    labelKey: 'admin.channels.form.mediaPresetSeedream',
    models: ['doubao-seedream-4-0'],
    pricing_currency: 'CNY',
    per_request_price: 0.2,
    intervals: [
      { tier_label: '1K', per_request_price: 0.2 },
      { tier_label: '2K', per_request_price: 0.25 },
      { tier_label: '4K', per_request_price: 0.4 },
    ],
  },
  {
    key: 'qwen-image',
    billing_mode: 'image',
    labelKey: 'admin.channels.form.mediaPresetQwenImage',
    models: ['qwen-image'],
    pricing_currency: 'CNY',
    per_request_price: 0.15,
    intervals: [
      { tier_label: '1K', per_request_price: 0.15 },
      { tier_label: '2K', per_request_price: 0.25 },
    ],
  },
  {
    key: 'cogview',
    billing_mode: 'image',
    labelKey: 'admin.channels.form.mediaPresetCogView',
    models: ['cogview-4'],
    pricing_currency: 'CNY',
    per_request_price: 0.06,
    intervals: [
      { tier_label: '1K', per_request_price: 0.06 },
      { tier_label: '2K', per_request_price: 0.12 },
    ],
  },
]

const CLOCK_TIME = /^(?:[01]\d|2[0-3]):[0-5]\d:[0-5]\d$/
const LEGACY_CLOCK_TIME = /^(?:[01]\d|2[0-3]):[0-5]\d$/
const TWO_DECIMAL_MULTIPLIER = /^\d+(?:\.\d{1,2})?$/

export function isValidTimePricingMultiplier(value: number | string): boolean {
  const multiplier = String(value)
  const numericValue = Number(multiplier)
  return TWO_DECIMAL_MULTIPLIER.test(multiplier) &&
    Number.isFinite(numericValue) && numericValue > 0
}

export const COMMON_TIMEZONES = [
  'UTC', 'Asia/Shanghai', 'Asia/Tokyo', 'Asia/Seoul', 'Asia/Singapore', 'Asia/Kolkata',
  'Australia/Sydney', 'Europe/London', 'Europe/Paris', 'Europe/Berlin',
  'America/New_York', 'America/Chicago', 'America/Denver', 'America/Los_Angeles',
  'America/Toronto', 'America/Sao_Paulo', 'Pacific/Auckland', 'Pacific/Honolulu',
]

export function createDefaultTimePricingForm(): TimePricingFormEntry {
  return { timezone: DEFAULT_TIME_PRICING_TIMEZONE, weekdays_only: false, periods: [] }
}

export function apiTimePricingToForm(value: ChannelTimePricing | null | undefined): TimePricingFormEntry {
  if (!value) return createDefaultTimePricingForm()
  return {
    timezone: value.timezone || DEFAULT_TIME_PRICING_TIMEZONE,
    weekdays_only: value.weekdays_only === true,
    periods: (value.periods || []).map(period => ({
      start_time: LEGACY_CLOCK_TIME.test(period.start_time) ? `${period.start_time}:00` : period.start_time,
      end_time: LEGACY_CLOCK_TIME.test(period.end_time) ? `${period.end_time}:00` : period.end_time,
      multiplier: Number(period.multiplier).toFixed(2),
    })),
  }
}

export function formTimePricingToAPI(value: TimePricingFormEntry | null | undefined): ChannelTimePricing | null {
  if (!value?.periods?.length) return null
  const timezone = typeof value.timezone === 'string' ? value.timezone.trim() : ''
  return {
    timezone,
    weekdays_only: value.weekdays_only === true,
    periods: value.periods.map(period => ({
      start_time: period.start_time,
      end_time: period.end_time,
      multiplier: Number(period.multiplier),
    })),
  }
}

function timeToSeconds(time: string, isEnd: boolean): number {
  if (isEnd && time === '00:00:00') return 24 * 60 * 60
  const [hours, minutes, seconds] = time.split(':').map(Number)
  return hours * 60 * 60 + minutes * 60 + seconds
}

function timePricingValidationMessage(t: TranslateFn, key: string): string {
  return t(`admin.channels.timePricingValidation.${key}`)
}

export function validateTimePricing(value: TimePricingFormEntry, t: TranslateFn): string | null {
  if (!value?.periods?.length) return null

  if (typeof value.timezone !== 'string' || value.timezone.trim() === '') {
    return timePricingValidationMessage(t, 'timezone')
  }
  const timezone = value.timezone.trim()

  try {
    new Intl.DateTimeFormat('en-US', { timeZone: timezone })
  } catch {
    return timePricingValidationMessage(t, 'timezone')
  }

  const periods = [] as { start: number, end: number }[]
  for (const period of value.periods) {
    if (!CLOCK_TIME.test(period.start_time) || !CLOCK_TIME.test(period.end_time)) {
      return timePricingValidationMessage(t, 'format')
    }
    if (period.start_time === period.end_time) {
      return timePricingValidationMessage(t, 'range')
    }

    const start = timeToSeconds(period.start_time, false)
    const end = timeToSeconds(period.end_time, true)
    if (start >= end) return timePricingValidationMessage(t, 'range')

    if (!isValidTimePricingMultiplier(period.multiplier)) {
      return timePricingValidationMessage(t, 'multiplier')
    }
    periods.push({ start, end })
  }

  const sorted = [...periods].sort((a, b) => a.start - b.start)
  for (let i = 1; i < sorted.length; i++) {
    if (sorted[i].start < sorted[i - 1].end) {
      return timePricingValidationMessage(t, 'overlap')
    }
  }
  return null
}

export function formatTimezoneOffset(timezone: string, at = new Date()): string {
  try {
    const part = new Intl.DateTimeFormat('en-US', {
      timeZone: timezone,
      timeZoneName: 'shortOffset',
    }).formatToParts(at).find(item => item.type === 'timeZoneName')?.value
    if (!part || part === 'GMT') return 'UTC+00:00'
    const match = /^GMT([+-])(\d{1,2})(?::(\d{2}))?$/.exec(part)
    if (!match) return ''
    return `UTC${match[1]}${match[2].padStart(2, '0')}:${match[3] || '00'}`
  } catch {
    return ''
  }
}

// 价格转换：后端存 per-token，前端显示 per-MTok ($/1M tokens)
const MTOK = 1_000_000

export function toNullableNumber(val: number | string | null | undefined): number | null {
  if (val === null || val === undefined || val === '') return null
  const num = Number(val)
  return isNaN(num) ? null : num
}

export function isValidPositiveMultiplier(val: number | string | null | undefined): boolean {
  if (val === null || val === undefined || val === '') return true
  const multiplier = Number(val)
  return Number.isFinite(multiplier) && multiplier > 0
}

/** 前端显示值($/MTok) → 后端存储值(per-token) */
export function mTokToPerToken(val: number | string | null | undefined): number | null {
  const num = toNullableNumber(val)
  return num === null ? null : parseFloat((num / MTOK).toPrecision(10))
}

/** 后端存储值(per-token) → 前端显示值($/MTok) */
export function perTokenToMTok(val: number | null | undefined): number | null {
  if (val === null || val === undefined) return null
  // toPrecision(10) 消除 IEEE 754 浮点乘法精度误差，如 5e-8 * 1e6 = 0.04999...96 → 0.05
  return parseFloat((val * MTOK).toPrecision(10))
}

export function apiIntervalsToForm(intervals: PricingInterval[]): IntervalFormEntry[] {
  return (intervals || []).map(iv => ({
    min_tokens: iv.min_tokens,
    max_tokens: iv.max_tokens,
    tier_label: iv.tier_label || '',
    input_price: perTokenToMTok(iv.input_price),
    output_price: perTokenToMTok(iv.output_price),
    cache_write_price: perTokenToMTok(iv.cache_write_price),
    cache_write_1h_price: perTokenToMTok(iv.cache_write_1h_price),
    cache_write_12h_price: perTokenToMTok(iv.cache_write_12h_price),
    cache_read_price: perTokenToMTok(iv.cache_read_price),
    input_multiplier: iv.input_multiplier,
    output_multiplier: iv.output_multiplier,
    cache_write_multiplier: iv.cache_write_multiplier,
    cache_read_multiplier: iv.cache_read_multiplier,
    per_request_price: iv.per_request_price,
    sort_order: iv.sort_order
  }))
}

export function formIntervalsToAPI(intervals: IntervalFormEntry[]): PricingInterval[] {
  return (intervals || []).map(iv => ({
    min_tokens: iv.min_tokens,
    max_tokens: iv.max_tokens,
    tier_label: iv.tier_label,
    input_price: mTokToPerToken(iv.input_price),
    output_price: mTokToPerToken(iv.output_price),
    cache_write_price: mTokToPerToken(iv.cache_write_price),
    cache_write_1h_price: mTokToPerToken(iv.cache_write_1h_price),
    cache_write_12h_price: mTokToPerToken(iv.cache_write_12h_price),
    cache_read_price: mTokToPerToken(iv.cache_read_price),
    input_multiplier: toNullableNumber(iv.input_multiplier),
    output_multiplier: toNullableNumber(iv.output_multiplier),
    cache_write_multiplier: toNullableNumber(iv.cache_write_multiplier),
    cache_read_multiplier: toNullableNumber(iv.cache_read_multiplier),
    per_request_price: toNullableNumber(iv.per_request_price),
    sort_order: iv.sort_order
  }))
}

// ── 模型模式冲突检测 ──────────────────────────────────────

interface ModelPattern {
  pattern: string
  prefix: string  // lowercase, 通配符去掉尾部 *
  wildcard: boolean
}

function toModelPattern(model: string): ModelPattern {
  const lower = model.toLowerCase()
  const wildcard = lower.endsWith('*')
  return {
    pattern: model,
    prefix: wildcard ? lower.slice(0, -1) : lower,
    wildcard,
  }
}

function patternsConflict(a: ModelPattern, b: ModelPattern): boolean {
  if (!a.wildcard && !b.wildcard) return a.prefix === b.prefix
  if (a.wildcard && !b.wildcard) return b.prefix.startsWith(a.prefix)
  if (!a.wildcard && b.wildcard) return a.prefix.startsWith(b.prefix)
  // 双通配符：任一前缀是另一前缀的前缀即冲突
  return a.prefix.startsWith(b.prefix) || b.prefix.startsWith(a.prefix)
}

/** 检测模型模式列表中的冲突，返回冲突的两个模式名；无冲突返回 null */
export function findModelConflict(models: string[]): [string, string] | null {
  const patterns = models.map(toModelPattern)
  for (let i = 0; i < patterns.length; i++) {
    for (let j = i + 1; j < patterns.length; j++) {
      if (patternsConflict(patterns[i], patterns[j])) {
        return [patterns[i].pattern, patterns[j].pattern]
      }
    }
  }
  return null
}

// ── 区间校验 ──────────────────────────────────────────────

/** 校验区间列表的合法性，返回错误消息；通过则返回 null
 *
 * mode 决定区间语义：
 * - token：区间是上下文 token 数分段 (min, max]，不能重叠，无上限段必须放最后
 * - per_request / image：区间是按 tier_label 分层（1K/2K/4K 等），后端按 label
 *   匹配，不依赖 min/max，因此跳过重叠 / last-unlimited 校验
 */
export function validateIntervals(
  intervals: IntervalFormEntry[],
  mode: BillingMode,
  t: TranslateFn,
): string | null {
  if (!intervals || intervals.length === 0) return null

  // 按 min_tokens 排序（不修改原数组）
  const sorted = [...intervals].sort((a, b) => a.min_tokens - b.min_tokens)

  for (let i = 0; i < sorted.length; i++) {
    const err = validateSingleInterval(sorted[i], i, t)
    if (err) return err
  }

  // per_request / image 模式按 tier_label 匹配，不做 token 区间重叠校验
  if (mode !== 'token') return null
  return checkIntervalOverlap(sorted, t)
}

function intervalValidationMessage(
  t: TranslateFn,
  key: string,
  params: Record<string, unknown>,
): string {
  return t(`admin.channels.intervalValidation.${key}`, params)
}

function intervalPriceLabel(t: TranslateFn, key: string): string {
  return t(`admin.channels.intervalValidation.price.${key}`)
}

function validateSingleInterval(iv: IntervalFormEntry, idx: number, t: TranslateFn): string | null {
  const index = idx + 1
  if (iv.min_tokens < 0) {
    return intervalValidationMessage(
      t,
      'negativeMin',
      { index, value: iv.min_tokens },
    )
  }
  if (iv.max_tokens != null) {
    if (iv.max_tokens <= 0) {
      return intervalValidationMessage(
        t,
        'maxPositive',
        { index, value: iv.max_tokens },
      )
    }
    if (iv.max_tokens <= iv.min_tokens) {
      return intervalValidationMessage(
        t,
        'maxGreaterThanMin',
        { index, max: iv.max_tokens, min: iv.min_tokens },
      )
    }
  }
  return validateIntervalPrices(iv, idx, t)
}

function validateIntervalPrices(iv: IntervalFormEntry, idx: number, t: TranslateFn): string | null {
  const index = idx + 1
  const prices: [string, number | string | null][] = [
    ['inputPrice', iv.input_price],
    ['outputPrice', iv.output_price],
    ['cacheWritePrice', iv.cache_write_price],
    ['cacheWrite1hPrice', iv.cache_write_1h_price ?? null],
    ['cacheWrite12hPrice', iv.cache_write_12h_price ?? null],
    ['cacheReadPrice', iv.cache_read_price],
    ['perRequestPrice', iv.per_request_price],
  ]
  for (const [key, val] of prices) {
    if (val != null && val !== '' && Number(val) < 0) {
      const field = intervalPriceLabel(t, key)
      return intervalValidationMessage(
        t,
        'negativePrice',
        { index, field },
      )
    }
  }
  const multipliers: [string, number | string | null][] = [
    ['inputMultiplier', iv.input_multiplier],
    ['outputMultiplier', iv.output_multiplier],
    ['cacheWriteMultiplier', iv.cache_write_multiplier],
    ['cacheReadMultiplier', iv.cache_read_multiplier],
  ]
  for (const [key, val] of multipliers) {
    if (!isValidPositiveMultiplier(val)) {
      return intervalValidationMessage(t, 'multiplierPositive', {
        index,
        field: intervalPriceLabel(t, key),
      })
    }
  }
  return null
}

function checkIntervalOverlap(sorted: IntervalFormEntry[], t: TranslateFn): string | null {
  for (let i = 0; i < sorted.length; i++) {
    // 无上限区间必须是最后一个
    if (sorted[i].max_tokens == null && i < sorted.length - 1) {
      return intervalValidationMessage(
        t,
        'unboundedLast',
        { index: i + 1 },
      )
    }
    if (i === 0) continue
    const prev = sorted[i - 1]
    // (min, max] 语义：前一个区间上界 > 当前区间下界则重叠
    if (prev.max_tokens == null || prev.max_tokens > sorted[i].min_tokens) {
      const prevMax = prev.max_tokens == null ? '∞' : String(prev.max_tokens)
      return intervalValidationMessage(
        t,
        'overlap',
        { previousIndex: i, currentIndex: i + 1, previousMax: prevMax, currentMin: sorted[i].min_tokens },
      )
    }
  }
  return null
}

/**
 * Mirrors backend channelVideoModelHasSeparateGroupTariff: allows add-on-only
 * video pricing cards (input_image_price / input_video_prices without output
 * base price) only for platforms/models whose output tariff lives on the group
 * video_model_prices table (MiniMax-H3 and Grok Imagine Video).
 */
export function hasInputMediaVideoPricingWithoutOutputBase(
  platform: string,
  entry: PricingFormEntry,
): boolean {
  if (entry.billing_mode !== 'video') return false
  const hasAddons =
    (entry.video_pricing?.input_image_price != null && entry.video_pricing.input_image_price !== '') ||
    Object.keys(entry.video_pricing?.input_video_prices ?? {}).length > 0
  if (!hasAddons) return false
  const normPlatform = (platform || '').trim().toLowerCase()
  if (normPlatform === 'minimax' || normPlatform === 'grok') return true
  if (!entry.models || entry.models.length === 0) return false
  return entry.models.every((raw) => {
    let m = raw.trim().toLowerCase()
    if (m === 'minimax-h3' || m.startsWith('minimax-h3-')) return true
    for (const prefix of ['xai/', 'x-ai/', 'grok/']) {
      if (m.startsWith(prefix)) {
        m = m.slice(prefix.length)
        break
      }
    }
    return (
      m === 'grok-imagine-video' ||
      m === 'grok-imagine-video-preview' ||
      m.startsWith('grok-imagine-video-') ||
      m === 'grok-video' ||
      m === 'grok-video-latest' ||
      m === 'grok-video-1.5' ||
      m.includes('video-1.5')
    )
  })
}

/** 平台对应的模型 tag 样式（背景+文字） */
export function getPlatformTagClass(platform: string): string {
  switch (platform) {
    case 'anthropic': return 'bg-orange-100 text-orange-700 dark:bg-orange-900/30 dark:text-orange-400'
    case 'openai': return 'bg-emerald-100 text-emerald-700 dark:bg-emerald-900/30 dark:text-emerald-400'
    case 'gemini': return 'bg-blue-100 text-blue-700 dark:bg-blue-900/30 dark:text-blue-400'
    case 'antigravity': return 'bg-purple-100 text-purple-700 dark:bg-purple-900/30 dark:text-purple-400'
    case 'grok': return 'bg-slate-100 text-slate-700 dark:bg-slate-800 dark:text-slate-300'
    case 'kimi': return 'bg-pink-100 text-pink-700 dark:bg-pink-900/30 dark:text-pink-400'
    case 'zhipu': return 'bg-indigo-100 text-indigo-700 dark:bg-indigo-900/30 dark:text-indigo-400'
    case 'deepseek': return 'bg-teal-100 text-teal-700 dark:bg-teal-900/30 dark:text-teal-400'
    default: return 'bg-gray-100 text-gray-700 dark:bg-gray-900/30 dark:text-gray-400'
  }
}

/** 平台对应的模型文字色（仅 text-*，用于 input/text 场景）— 与 getPlatformTagClass 同色系 */
export function getPlatformTextClass(platform: string): string {
  switch (platform) {
    case 'anthropic': return 'text-orange-700 dark:text-orange-400'
    case 'openai': return 'text-emerald-700 dark:text-emerald-400'
    case 'gemini': return 'text-blue-700 dark:text-blue-400'
    case 'antigravity': return 'text-purple-700 dark:text-purple-400'
    case 'grok': return 'text-slate-700 dark:text-slate-300'
    case 'kimi': return 'text-pink-700 dark:text-pink-400'
    case 'zhipu': return 'text-indigo-700 dark:text-indigo-400'
    case 'deepseek': return 'text-teal-700 dark:text-teal-400'
    default: return ''
  }
}
