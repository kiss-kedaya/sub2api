/**
 * Admin Channels API endpoints
 * Handles channel management for administrators
 */

import { apiClient } from '../client'
import type { BillingMode, ChannelStatus, BillingModelSource } from '@/constants/channel'

export type { BillingMode } from '@/constants/channel'

export type PricingCurrency = 'USD' | 'CNY'
export type ChannelVideoUnit = 'per_second' | 'per_request'

export interface ChannelVideoDurationTier {
  resolution?: string
  duration_seconds?: number
  with_audio?: boolean | null
  price: number
  unit?: ChannelVideoUnit | ''
}

export interface ChannelVideoPricing {
  unit?: ChannelVideoUnit | ''
  audio_price?: number | null
  audio_multiplier?: number | null
  duration_tiers?: ChannelVideoDurationTier[]
  input_image_free_count?: number | null
  input_image_price?: number | null
  input_video_prices?: Record<string, number> | null
  input_video_reserve_seconds?: number | null
}

export interface PricingInterval {
  id?: number
  min_tokens: number
  max_tokens: number | null
  tier_label: string
  input_price: number | null
  output_price: number | null
  cache_write_price: number | null
  cache_write_1h_price?: number | null
  cache_write_12h_price?: number | null
  cache_read_price: number | null
  input_multiplier: number | null
  output_multiplier: number | null
  cache_write_multiplier: number | null
  cache_read_multiplier: number | null
  per_request_price: number | null
  sort_order: number
}

export interface ChannelTimePricingPeriod {
  start_time: string
  end_time: string
  multiplier: number
}

export interface ChannelTimePricing {
  timezone: string
  weekdays_only?: boolean
  periods: ChannelTimePricingPeriod[]
}

export interface ChannelModelPricing {
  id?: number
  platform: string
  models: string[]
  billing_mode: BillingMode
  pricing_currency?: PricingCurrency
  cny_exchange_rate?: number | null
  input_price: number | null
  output_price: number | null
  cache_write_price: number | null
  cache_write_1h_price?: number | null
  cache_write_12h_price?: number | null
  cache_read_price: number | null
  fast_multiplier?: number | null
  flex_multiplier?: number | null
  ultrafast_multiplier?: number | null
  max_reasoning_effort_multiplier?: number | null
  image_input_price: number | null
  image_output_price: number | null
  per_request_price: number | null
  intervals: PricingInterval[]
  time_pricing: ChannelTimePricing | null
  video_pricing?: ChannelVideoPricing | null
}

export interface AccountStatsPricingRule {
  id?: number
  name: string
  group_ids: number[]
  account_ids: number[]
  pricing: ChannelModelPricing[]
}

export interface Channel {
  id: number
  name: string
  description: string
  status: ChannelStatus
  billing_model_source: BillingModelSource
  restrict_models: boolean
  features_config?: Record<string, unknown> | null
  group_ids: number[]
  model_pricing: ChannelModelPricing[]
  model_mapping: Record<string, Record<string, string>> // platform → {src→dst}
  apply_pricing_to_account_stats: boolean
  account_stats_pricing_rules: AccountStatsPricingRule[]
  domestic_default_pricing_enabled?: boolean
  domestic_cny_exchange_rate?: number | null
  domestic_official_peak_enabled?: boolean
  created_at: string
  updated_at: string
}

export interface CreateChannelRequest {
  name: string
  description?: string
  group_ids?: number[]
  model_pricing?: ChannelModelPricing[]
  model_mapping?: Record<string, Record<string, string>>
  billing_model_source?: string
  restrict_models?: boolean
  features_config?: Record<string, unknown>
  apply_pricing_to_account_stats?: boolean
  account_stats_pricing_rules?: AccountStatsPricingRule[]
  domestic_default_pricing_enabled?: boolean
  domestic_cny_exchange_rate?: number | null
  domestic_official_peak_enabled?: boolean
}

export interface UpdateChannelRequest {
  name?: string
  description?: string
  status?: string
  group_ids?: number[]
  model_pricing?: ChannelModelPricing[]
  model_mapping?: Record<string, Record<string, string>>
  billing_model_source?: string
  restrict_models?: boolean
  features_config?: Record<string, unknown>
  apply_pricing_to_account_stats?: boolean
  account_stats_pricing_rules?: AccountStatsPricingRule[]
  domestic_default_pricing_enabled?: boolean
  domestic_cny_exchange_rate?: number | null
  domestic_official_peak_enabled?: boolean
}

interface PaginatedResponse<T> {
  items: T[]
  total: number
}

/**
 * List channels with pagination
 */
export async function list(
  page: number = 1,
  pageSize: number = 20,
  filters?: {
    status?: string
    search?: string
    sort_by?: string
    sort_order?: 'asc' | 'desc'
  },
  options?: { signal?: AbortSignal }
): Promise<PaginatedResponse<Channel>> {
  const { data } = await apiClient.get<PaginatedResponse<Channel>>('/admin/channels', {
    params: {
      page,
      page_size: pageSize,
      ...filters
    },
    signal: options?.signal
  })
  return data
}

/**
 * Get channel by ID
 */
export async function getById(id: number): Promise<Channel> {
  const { data } = await apiClient.get<Channel>(`/admin/channels/${id}`)
  return data
}

/**
 * Create a new channel
 */
export async function create(req: CreateChannelRequest): Promise<Channel> {
  const { data } = await apiClient.post<Channel>('/admin/channels', req)
  return data
}

/**
 * Update a channel
 */
export async function update(id: number, req: UpdateChannelRequest): Promise<Channel> {
  const { data } = await apiClient.put<Channel>(`/admin/channels/${id}`, req)
  return data
}

/**
 * Duplicate a channel
 */
export async function duplicate(id: number, req?: { name?: string }): Promise<Channel> {
  const { data } = await apiClient.post<Channel>(`/admin/channels/${id}/duplicate`, req ?? {})
  return data
}

/**
 * Delete a channel
 */
export async function remove(id: number): Promise<void> {
  await apiClient.delete(`/admin/channels/${id}`)
}

export interface ModelDefaultCNYPricing {
  input_price?: number | null
  output_price?: number | null
  cache_write_price?: number | null
  cache_read_price?: number | null
  image_input_price?: number | null
  image_output_price?: number | null
  per_request_price?: number | null
  intervals?: PricingInterval[]
  video_pricing?: ChannelVideoPricing | null
}

export interface ModelDefaultPricing {
  found: boolean
  input_price?: number    // per-token price
  output_price?: number
  cache_write_price?: number
  cache_write_1h_price?: number | null
  cache_write_12h_price?: number | null
  cache_read_price?: number
  image_input_price?: number
  image_output_price?: number
  max_reasoning_effort_multiplier?: number | null
  is_domestic?: boolean
  vendor?: string
  billing_mode?: BillingMode
  suggested_currency?: PricingCurrency
  cny_exchange_rate?: number
  cny_pricing?: ModelDefaultCNYPricing | null
  official_time_pricing?: ChannelTimePricing | null
}

export async function getModelDefaultPricing(model: string): Promise<ModelDefaultPricing> {
  const { data } = await apiClient.get<ModelDefaultPricing>('/admin/channels/model-pricing', {
    params: { model }
  })
  return data
}

export interface SyncPricingModelsResult {
  models: string[]
}

/**
 * Fetch the latest model names from the LiteLLM pricing catalog for the given platform
 */
export async function syncPricingModels(platform: string): Promise<SyncPricingModelsResult> {
  const { data } = await apiClient.get<SyncPricingModelsResult>('/admin/channels/pricing/sync-models', {
    params: { platform }
  })
  return data
}

export interface SyncUpstreamTimePricingRequest {
  platform?: string
  group_ids: number[]
  models?: string[]
}

export interface SyncUpstreamTimePricingResult {
  matched_models: Record<string, ChannelTimePricing>
  unscheduled_models?: string[]
  ambiguous_models?: string[]
  default_time_pricing?: ChannelTimePricing | null
  source: 'billing_probe' | 'model_plaza' | 'group_peak_rate' | 'none' | string
  upstream_host?: string
  scanned_accounts: number
  warnings?: string[]
}

/**
 * Probe bound upstream relays for peak/valley time pricing schedules (read-only preview)
 */
export async function syncUpstreamTimePricing(
  req: SyncUpstreamTimePricingRequest
): Promise<SyncUpstreamTimePricingResult> {
  const { data } = await apiClient.post<SyncUpstreamTimePricingResult>(
    '/admin/channels/pricing/sync-upstream-time-pricing',
    req
  )
  return data
}

export interface DomesticPricingBatchRequest {
  group_ids: number[]
  cny_exchange_rate?: number
}

export interface DomesticPricingBatchEntry extends ChannelModelPricing {
  source_model?: string
  matched_provider?: string
}

export interface DomesticPricingBatchResult {
  exchange_rate: number
  matched_count: number
  unmatched_models: string[]
  entries: DomesticPricingBatchEntry[]
}

/**
 * Resolve official pricing drafts (CNY for domestic models, exact USD for non-domestic models)
 * belonging to selected groups (read-only)
 */
export async function getDomesticPricingBatch(
  req: DomesticPricingBatchRequest
): Promise<DomesticPricingBatchResult> {
  const { data } = await apiClient.post<DomesticPricingBatchResult>(
    '/admin/channels/domestic-pricing-batch',
    req
  )
  return data
}

export type BillingPricingStatus =
  | 'ok'
  | 'explicit_free'
  | 'missing_price'
  | 'mode_mismatch'
  | 'incomplete_tier'
  | 'runtime_resolved'
  | 'config_warning'

export type BillingPreviewRequestKind =
  | 'token'
  | 'image'
  | 'video'
  | 'audio'
  | 'per_request'
  | 'search'

export interface BillingResolutionStep {
  stage: string
  model?: string
  action: string
  detail?: string
}

export interface BillingPreviewRequest {
  group_id: number
  account_id?: number | null
  requested_model: string
  channel_mapped_model?: string
  account_mapped_model?: string
  response_model?: string
  response_model_conflict?: boolean
  request_kind?: BillingPreviewRequestKind
  service_tier?: string
  reasoning_effort?: string
  image_size?: string
  video_resolution?: string
  video_duration_seconds?: number
  rate_multiplier?: number | null
}

export interface BillingPreviewEffectiveRates {
  input_price_per_token?: number | null
  output_price_per_token?: number | null
  cache_write_price_per_token?: number | null
  cache_read_price_per_token?: number | null
  per_request_price?: number | null
  rate_multiplier: number
}

export interface BillingPreviewAccountStats {
  upstream_model: string
  apply_pricing_to_account_stats: boolean
  source: string
  priced: boolean
}

export interface BillingPreviewResult {
  group_id: number
  group_name?: string
  platform?: string
  channel_id?: number
  channel_name?: string
  account_id?: number
  account_name?: string
  requested_model: string
  channel_mapped_model: string
  account_mapped_model?: string
  upstream_model: string
  response_model?: string
  billing_model_source: string
  billing_model: string
  pricing_model: string
  pricing_source: string
  billing_mode: string
  fallback_policy: string
  fallback_applied: boolean
  fallback_reason?: string
  pricing_status: BillingPricingStatus
  explicit_free: boolean
  guard_mode: string
  guard_action: string
  effective_rates?: BillingPreviewEffectiveRates | null
  account_stats_preview?: BillingPreviewAccountStats | null
  candidates?: string[]
  trace?: BillingResolutionStep[]
}

export interface PricingIntegrityFilter {
  group_id?: number
  channel_id?: number
  platform?: string
  status?: string
}

export interface PricingIntegritySummary {
  total: number
  ok: number
  explicit_free: number
  missing_price: number
  mode_mismatch: number
  incomplete_tier: number
  runtime_resolved: number
  config_warning: number
}

export interface PricingIntegrityItem {
  scope: string
  status: BillingPricingStatus
  channel_id?: number
  channel_name?: string
  group_id?: number
  group_name?: string
  account_id?: number
  account_name?: string
  platform?: string
  model: string
  mapped_model?: string
  billing_model_source?: string
  pricing_source?: string
  billing_mode?: string
  reason?: string
  detail?: string
}

export interface PricingIntegrityReport {
  catalog_degraded: boolean
  guard_mode: string
  fallback_policy: string
  summary: PricingIntegritySummary
  items: PricingIntegrityItem[]
}

/**
 * Simulate the unified billing model & pricing resolution chain (read-only)
 */
export async function previewBillingResolution(
  req: BillingPreviewRequest
): Promise<BillingPreviewResult> {
  const { data } = await apiClient.post<BillingPreviewResult>(
    '/admin/channels/billing-preview',
    req
  )
  return data
}

/**
 * Audit active groups, channels, and account mappings for pricing integrity issues (read-only)
 */
export async function getPricingIntegrity(
  filters?: PricingIntegrityFilter
): Promise<PricingIntegrityReport> {
  const { data } = await apiClient.get<PricingIntegrityReport>(
    '/admin/channels/pricing/integrity',
    { params: filters }
  )
  return data
}

const channelsAPI = {
  list,
  getById,
  create,
  update,
  duplicate,
  remove,
  getModelDefaultPricing,
  syncPricingModels,
  syncUpstreamTimePricing,
  getDomesticPricingBatch,
  previewBillingResolution,
  getPricingIntegrity
}
export default channelsAPI
