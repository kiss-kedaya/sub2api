/**
 * Model Plaza API（公开端点，可匿名访问）
 * 以分组为中心的模型价目：分组信息 + 模型渠道定价 + LiteLLM 官方参考价。
 * 带 token 请求时后端会额外返回专属分组与用户专属倍率。
 */

import { apiClient } from './client'
import type { UserPricingInterval, UserSupportedModelPricing } from './channels'

/** 官方参考价（USD per token，与计费目录同源；字段缺失 = 目录未覆盖）。 */
export interface PlazaOfficialPricing {
  input_price: number | null
  output_price: number | null
  /** 5m 缓存写入（= LiteLLM cache_creation）。 */
  cache_write_price: number | null
  /** 1h 缓存写入（LiteLLM cache_creation_above_1hr），多数模型缺失。 */
  cache_write_1h_price?: number | null
  /** OpenAI 12h 缓存写入（管理员配置或 GPT-5.6/GPT-6 目录兜底），未配置时缺失。 */
  cache_write_12h_price?: number | null
  cache_read_price: number | null
  /** 非 token 模型的同单位官方参考价（如 DeepSeek 工具端点官方单价）。 */
  per_request_price?: number | null
  /** 官方长上下文阶梯（多档模型才有），不受分组开关影响。 */
  intervals?: UserPricingInterval[]
  /** true 表示起步价来自该分组的自定义价卡，而不是官方目录价。 */
  custom?: boolean
  /** 参考价展示币种（'CNY' 表示人民币 1:1 直扣，其余为 'USD'）。 */
  pricing_currency?: 'USD' | 'CNY'
}

/**
 * 多档时的计价基准：
 * - whole_request：整单按所在档单价计价（目录阶梯、渠道区间）；
 * - marginal：仅超出阈值的部分按该档单价计价（平台旧规则）。
 */
export type PlazaLongContextBasis = 'whole_request' | 'marginal'

/** 分时倍率时段：配置时区当天 [start_time, end_time) 内整单实付乘 multiplier。 */
export interface PlazaTimePricingPeriod {
  start_time: string
  end_time: string
  multiplier: number
}

/** 计费会生效的分时倍率（仅倍率 ≠ 1 的时段，已按开始时间升序）。 */
export interface PlazaTimePricing {
  /** IANA 时区名，如 Asia/Shanghai。 */
  timezone: string
  /** true 时时段仅周一至周五生效，周末整天按标准价计费。 */
  weekdays_only?: boolean
  periods: PlazaTimePricingPeriod[]
}

export interface PlazaModel {
  name: string
  platform: string
  /** 实收口径的展示定价：档位可提供绝对单价或相对基础价倍率；均为标准时段价。 */
  pricing: UserSupportedModelPricing | null
  official_pricing: PlazaOfficialPricing | null
  /** 展示币种：'CNY'（国产人民币 1:1 直扣）或 'USD'。 */
  pricing_currency?: 'USD' | 'CNY'
  /** 仅多档模型返回。 */
  long_context_basis?: PlazaLongContextBasis
  /** 仅配置了分时倍率的模型返回。 */
  time_pricing?: PlazaTimePricing

  /**
   * 描述性元数据（与 /v1/models 同源：models.dev + 首方权威覆盖）。
   * 元数据目录不可用时整块缺失，页面只展示定价。
   */
  description?: string
  /** 上下文窗口（token）。 */
  context_window?: number
  /** 单次回复最大输出（token）。 */
  max_output_tokens?: number
  /** 输入模态，如 ['text', 'image', 'video']。 */
  input_modalities?: string[]
  output_modalities?: string[]
  reasoning?: boolean
  tool_call?: boolean
  /** 模型家族，如 deepseek-v4.1。 */
  family?: string
  /** 官方发布日期（YYYY-MM-DD），有则给。 */
  release_date?: string
}

export interface ModelPlazaGroup {
  id: number
  name: string
  description: string
  platform: string
  /** 'standard' | 'subscription' */
  subscription_type: string
  rate_multiplier: number
  /** 登录且管理员为该用户配了专属倍率时返回；生效倍率 = user_rate ?? rate_multiplier。 */
  user_rate_multiplier?: number
  peak_rate_enabled: boolean
  peak_start: string
  peak_end: string
  peak_rate_multiplier: number
  is_exclusive: boolean
  /** 生图独立倍率：true 时图片计费模型的实付倍率取 image_rate_multiplier，不取分组/专属倍率。 */
  image_rate_independent: boolean
  image_rate_multiplier: number
  /** 视频独立倍率：true 时视频按秒计费模型的实付倍率取 video_rate_multiplier，不取分组/专属倍率。 */
  video_rate_independent?: boolean
  video_rate_multiplier?: number
  /** 工具端点独立倍率：true 时 DeepSeek 工具端点的实付倍率取 tool_rate_multiplier，不取分组/专属倍率。 */
  tool_rate_independent?: boolean
  tool_rate_multiplier?: number
  /** 分组是否启用长上下文阶梯计费；false 时实付列只展示最低档，官方阶梯仅供参考。 */
  long_context_pricing_enabled: boolean
  wallet_mode?: 'bonus_only' | null
  sort_order?: number
  /** 分组统一展示币种：全组模型均按人民币 1:1 直扣时为 'CNY'，否则为 'USD'。 */
  pricing_currency?: 'USD' | 'CNY'
  models: PlazaModel[]
  /** 降智检测状态；未开启检测的分组省略。'healthy' | 'suspect' */
  quality_status?: 'healthy' | 'suspect'
}

export interface ModelPlazaResponse {
  /** 管理员配置的全局价格说明或自定义价格说明（Markdown）。 */
  description: string
  /** 为 true 时表示当前价格说明来自站点自定义内容，前端渲染需禁用外链图片。 */
  custom_description?: boolean
  /** 兼容字段 */
  description_is_subsite?: boolean
  groups: ModelPlazaGroup[]
}

/** 获取模型广场数据。开关未启用时后端返回 404。 */
export async function getModelPlaza(options?: { signal?: AbortSignal }): Promise<ModelPlazaResponse> {
  const { data } = await apiClient.get<ModelPlazaResponse>('/model-plaza', {
    signal: options?.signal
  })
  return data
}

/** 管理员：全量模型广场数据（包含专属分组，不做可见性裁剪）。 */
export async function getAdminModelPlaza(options?: { signal?: AbortSignal }): Promise<ModelPlazaResponse> {
  const { data } = await apiClient.get<ModelPlazaResponse>('/admin/model-plaza', {
    signal: options?.signal
  })
  return data
}

export const modelPlazaAPI = { getModelPlaza, getAdminModelPlaza }

export default modelPlazaAPI
