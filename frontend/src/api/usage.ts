/**
 * Usage tracking API endpoints
 * Handles usage logs and statistics retrieval
 */

import { apiClient } from './client'
import type {
  UsageLog,
  UsageQueryParams,
  UsageStatsResponse,
  PaginatedResponse,
  TrendDataPoint,
  ModelStat,
  GroupStat,
  UsageRequestType,
  UserErrorRequest,
  UserErrorRequestDetail,
  UserErrorListParams
} from '@/types'

// ==================== Dashboard Types ====================

export interface PlatformDashboardStats {
  platform: string
  total_requests: number
  total_tokens: number
  total_actual_cost: number
  today_requests: number
  today_tokens: number
  today_actual_cost: number
}

export interface UserDashboardStats {
  total_api_keys: number
  active_api_keys: number
  // Totals cover retained aggregates; this response does not expose their start date.
  total_requests: number
  total_input_tokens: number
  total_output_tokens: number
  total_cache_creation_tokens: number
  total_cache_read_tokens: number
  total_tokens: number
  total_cost: number // 标准计费
  total_actual_cost: number // 实际扣除
  today_requests: number
  today_input_tokens: number
  today_output_tokens: number
  today_cache_creation_tokens: number
  today_cache_read_tokens: number
  today_tokens: number
  today_cost: number // 今日标准计费
  today_actual_cost: number // 今日实际扣除
  average_duration_ms: number
  rpm: number // 近5分钟平均每分钟请求数
  tpm: number // 近5分钟平均每分钟Token数
  by_platform?: PlatformDashboardStats[]
}

export interface TrendParams {
  start_date?: string
  end_date?: string
  granularity?: 'day' | 'hour'
  api_key_id?: number
  model?: string
  group_id?: number
  request_type?: UsageRequestType
  stream?: boolean
  native_compaction_v2?: boolean | null
  billing_type?: number | null
  billing_mode?: string | null
  timezone?: string
}

export interface TrendResponse {
  trend: TrendDataPoint[]
  start_date: string
  end_date: string
  granularity: string
}

export interface ModelStatsResponse {
  models: ModelStat[]
  start_date: string
  end_date: string
}

export interface ApiKeyDailyUsagePoint {
  date: string
  requests: number
  input_tokens: number
  output_tokens: number
  cache_read_tokens: number
  cache_write_tokens: number
  total_tokens: number
  cost: number
  actual_cost: number
}

export interface ApiKeyDailyUsageResponse {
  items: ApiKeyDailyUsagePoint[]
  days: number
  start_date: string
  end_date: string
}

export interface ApiKeyUsageSummary {
  date?: string
  requests: number
  input_tokens: number
  output_tokens: number
  cache_read_tokens: number
  cache_write_tokens: number
  total_tokens: number
  cost: number
  actual_cost: number
}

export interface ApiKeyUsageResponse {
  api_key_id: number
  start_date: string
  end_date: string
  timezone: string
  today: ApiKeyUsageSummary
  range: ApiKeyUsageSummary
  items: ApiKeyDailyUsagePoint[]
}

export async function getMyApiKeyUsage(
  apiKeyId: number,
  params: { start_date?: string; end_date?: string; days?: number; timezone?: string } = {},
  config: { signal?: AbortSignal } = {}
): Promise<ApiKeyUsageResponse> {
  const { data } = await apiClient.get<ApiKeyUsageResponse>(
    `/user/api-keys/${apiKeyId}/usage`,
    { ...config, params }
  )
  return data
}
export interface UsageDashboardSnapshotV2Params extends TrendParams {
  include_trend?: boolean
  include_model_stats?: boolean
  include_group_stats?: boolean
}

export interface UsageDashboardSnapshotV2Response {
  generated_at: string
  start_date: string
  end_date: string
  granularity: string
  trend?: TrendDataPoint[]
  models?: ModelStat[]
  groups?: GroupStat[]
}

/**
 * List usage logs with optional filters
 * @param page - Page number (default: 1)
 * @param pageSize - Items per page (default: 20)
 * @param apiKeyId - Filter by API key ID
 * @returns Paginated list of usage logs
 */
export async function list(
  page: number = 1,
  pageSize: number = 20,
  apiKeyId?: number
): Promise<PaginatedResponse<UsageLog>> {
  const params: UsageQueryParams = {
    page,
    page_size: pageSize
  }

  if (apiKeyId !== undefined) {
    params.api_key_id = apiKeyId
  }

  const { data } = await apiClient.get<PaginatedResponse<UsageLog>>('/usage', {
    params
  })
  return data
}

export type UsageQueryResponse = PaginatedResponse<UsageLog> & {
  has_more?: boolean
  next_cursor?: string
}

/**
 * Get usage logs with advanced query parameters
 * @param params - Query parameters for filtering and pagination
 * @returns Paginated list of usage logs
 */
export async function query(
  params: UsageQueryParams & { sort_by?: string; sort_order?: 'asc' | 'desc' },
  config: { signal?: AbortSignal } = {}
): Promise<UsageQueryResponse> {
  const { data } = await apiClient.get<UsageQueryResponse>('/usage', {
    ...config,
    params
  })
  return data
}

/**
 * Which half of the stats to compute. The totals ('summary') come back quickly; the endpoint breakdown
 * ('endpoints') has to read every row, so the usage page asks for them separately. No scope returns both.
 */
export type UsageStatsScope = 'summary' | 'endpoints'

/**
 * Get usage statistics for a specific period
 * @param period - Supported period ('today', 'week', 'month'); use start_date/end_date for a custom range
 * @param apiKeyId - Optional API key ID filter
 * @returns Usage statistics
 */
export async function getStats(
  paramsOrPeriod: (UsageQueryParams & { period?: string; timezone?: string; scope?: UsageStatsScope }) | string = 'today',
  apiKeyId?: number
): Promise<UsageStatsResponse> {
  const params: Record<string, unknown> = typeof paramsOrPeriod === 'string'
    ? { period: paramsOrPeriod }
    : { ...paramsOrPeriod }

  if (apiKeyId !== undefined) {
    params.api_key_id = apiKeyId
  }

  const { data } = await apiClient.get<UsageStatsResponse>('/usage/stats', {
    params
  })
  return data
}

/**
 * Get usage statistics for a date range
 * @param startDate - Start date (YYYY-MM-DD format)
 * @param endDate - End date (YYYY-MM-DD format)
 * @param apiKeyId - Optional API key ID filter
 * @returns Usage statistics
 */
export async function getStatsByDateRange(
  startDate: string,
  endDate: string,
  apiKeyId?: number
): Promise<UsageStatsResponse> {
  const params: Record<string, unknown> = {
    start_date: startDate,
    end_date: endDate
  }

  if (apiKeyId !== undefined) {
    params.api_key_id = apiKeyId
  }

  const { data } = await apiClient.get<UsageStatsResponse>('/usage/stats', {
    params
  })
  return data
}

/**
 * Get usage by date range
 * @param startDate - Start date (YYYY-MM-DD format)
 * @param endDate - End date (YYYY-MM-DD format)
 * @param apiKeyId - Optional API key ID filter
 * @returns Usage logs within date range
 */
export async function getByDateRange(
  startDate: string,
  endDate: string,
  apiKeyId?: number
): Promise<PaginatedResponse<UsageLog>> {
  const params: UsageQueryParams = {
    start_date: startDate,
    end_date: endDate,
    page: 1,
    page_size: 100
  }

  if (apiKeyId !== undefined) {
    params.api_key_id = apiKeyId
  }

  const { data } = await apiClient.get<PaginatedResponse<UsageLog>>('/usage', {
    params
  })
  return data
}

/**
 * Get detailed usage log by ID
 * @param id - Usage log ID
 * @returns Usage log details
 */
export async function getById(id: number): Promise<UsageLog> {
  const { data } = await apiClient.get<UsageLog>(`/usage/${id}`)
  return data
}

// ==================== Dashboard API ====================

/**
 * Get user dashboard statistics
 * @param options - Pass `{ fresh: true }` to bypass the 60s backend cache for today's slice
 * @returns Dashboard statistics for current user
 */
export async function getDashboardStats(options?: { fresh?: boolean }): Promise<UserDashboardStats> {
  const { data } = options?.fresh
    ? await apiClient.get<UserDashboardStats>('/usage/dashboard/stats', { params: { fresh: '1' } })
    : await apiClient.get<UserDashboardStats>('/usage/dashboard/stats')
  return data
}

/**
 * Get user usage trend data
 * @param params - Query parameters for filtering
 * @returns Usage trend data for current user
 */
export async function getDashboardTrend(params?: TrendParams): Promise<TrendResponse> {
  const { data } = await apiClient.get<TrendResponse>('/usage/dashboard/trend', { params })
  return data
}

/**
 * Get user model usage statistics
 * @param params - Query parameters for filtering
 * @returns Model usage statistics for current user
 */
export async function getDashboardModels(params?: {
  start_date?: string
  end_date?: string
  api_key_id?: number
  model?: string
  model_source?: 'requested'
  group_id?: number
  request_type?: UsageRequestType
  stream?: boolean
  native_compaction_v2?: boolean | null
  billing_type?: number | null
  billing_mode?: string | null
  timezone?: string
}): Promise<ModelStatsResponse> {
  const { data } = await apiClient.get<ModelStatsResponse>('/usage/dashboard/models', { params })
  return data
}

/**
 * Get daily usage details for one API key owned by the current user.
 * @param apiKeyId - API key ID
 * @param days - Number of days to include (1-90)
 * @returns Daily usage detail rows
 */
export async function getMyApiKeyDailyUsage(
  apiKeyId: number,
  days: number = 30
): Promise<ApiKeyDailyUsageResponse> {
  const { data } = await apiClient.get<ApiKeyDailyUsageResponse>(
    `/user/api-keys/${apiKeyId}/usage/daily`,
    { params: { days } }
  )
  return data
}

export async function getDashboardSnapshotV2(
  params?: UsageDashboardSnapshotV2Params,
  config: { signal?: AbortSignal } = {}
): Promise<UsageDashboardSnapshotV2Response> {
  const { data } = await apiClient.get<UsageDashboardSnapshotV2Response>(
    '/usage/dashboard/snapshot-v2',
    { ...config, params }
  )
  return data
}

export interface BatchApiKeyUsageStats {
  api_key_id: number
  today_actual_cost: number
  total_actual_cost: number
}

export interface BatchApiKeysUsageResponse {
  stats: Record<string, BatchApiKeyUsageStats>
}

/**
 * Get batch usage stats for user's own API keys
 * @param apiKeyIds - Array of API key IDs
 * @param options - Optional request options
 * @returns Usage stats map keyed by API key ID
 */
export async function getDashboardApiKeysUsage(
  apiKeyIds: number[],
  options?: {
    signal?: AbortSignal
  }
): Promise<BatchApiKeysUsageResponse> {
  const ids = [...new Set(apiKeyIds)]
  const stats: BatchApiKeysUsageResponse['stats'] = {}
  // The server caps each request at 100 IDs, independently of table pagination.
  // Fetch sequentially to keep larger page sizes from causing a request burst.
  for (let offset = 0; offset < ids.length; offset += 100) {
    options?.signal?.throwIfAborted()
    const { data } = await apiClient.post<BatchApiKeysUsageResponse>(
      '/usage/dashboard/api-keys-usage',
      { api_key_ids: ids.slice(offset, offset + 100) },
      { signal: options?.signal }
    )
    Object.assign(stats, data.stats)
  }
  return { stats }
}

export async function listMyErrorRequests(
  params: UserErrorListParams
): Promise<PaginatedResponse<UserErrorRequest>> {
  const { data } = await apiClient.get<PaginatedResponse<UserErrorRequest>>('/usage/errors', {
    params
  })
  return data
}

export async function getMyErrorDetail(
  id: number,
  attempt?: number
): Promise<UserErrorRequestDetail> {
  const { data } = await apiClient.get<UserErrorRequestDetail>(`/usage/errors/${id}`, {
    params: attempt && attempt > 0 ? { attempt } : undefined
  })
  return data
}

export interface UserUsageRankingItem {
  rank: number
  display_label: string
  is_self: boolean
  requests: number
  input_tokens: number
  output_tokens: number
  cache_tokens: number
  total_tokens: number
  actual_cost: number
}

export interface UserUsageRankingParams {
  start_date?: string
  end_date?: string
  group_id?: number
  model?: string
  sort_by?: 'total_tokens' | 'input_tokens' | 'output_tokens' | 'cache_tokens' | 'requests' | 'actual_cost'
  limit?: number
}

export interface UserUsageRankingResponse {
  users: UserUsageRankingItem[]
  self_rank: number | null
  start_date: string
  end_date: string
}

export async function getDashboardRanking(
  params: UserUsageRankingParams = {}
): Promise<UserUsageRankingResponse> {
  const { data } = await apiClient.get<UserUsageRankingResponse>('/usage/dashboard/ranking', {
    params
  })
  return data
}

export type UsageExportFormat = 'csv' | 'xlsx'

export type UsageExportStatus =
  | 'pending'
  | 'running'
  | 'completed'
  | 'failed'
  | 'canceled'
  | 'expired'

export interface UsageExportJob {
  id: number
  scope: 'user' | 'admin'
  actor_user_id: number
  format: UsageExportFormat
  locale: string
  status: UsageExportStatus
  total_rows: number
  processed_rows: number
  truncated: boolean
  file_name: string
  content_type: string
  file_size_bytes: number
  error_message?: string
  started_at?: string | null
  finished_at?: string | null
  expires_at?: string | null
  created_at: string
  updated_at: string
}

export interface CreateUsageExportRequest {
  format: UsageExportFormat
  locale?: string
  team_id?: number
  user_id?: number
  api_key_id?: number
  group_id?: number
  model?: string
  request_type?: UsageRequestType
  stream?: boolean
  native_compaction_v2?: boolean
  billing_type?: number
  billing_mode?: string
  request_id?: string
  start_date?: string
  end_date?: string
  timezone?: string
  sort_by?: string
  sort_order?: 'asc' | 'desc'
}

export async function createExportJob(payload: CreateUsageExportRequest): Promise<UsageExportJob> {
  const { data } = await apiClient.post<UsageExportJob>('/usage/exports', payload)
  return data
}

export async function listExportJobs(limit: number = 20): Promise<UsageExportJob[]> {
  const { data } = await apiClient.get<{ items: UsageExportJob[] }>('/usage/exports', {
    params: { limit }
  })
  return Array.isArray(data?.items) ? data.items : []
}

export async function cancelExportJob(jobId: number): Promise<UsageExportJob> {
  const { data } = await apiClient.post<UsageExportJob>(`/usage/exports/${jobId}/cancel`)
  return data
}

export async function downloadExportJob(jobId: number): Promise<Blob> {
  const { data } = await apiClient.get<Blob>(`/usage/exports/${jobId}/download`, {
    responseType: 'blob'
  })
  return data
}

export const usageAPI = {
  list,
  query,
  getStats,
  getStatsByDateRange,
  getByDateRange,
  getById,
  // Dashboard
  getDashboardStats,
  getDashboardTrend,
  getDashboardModels,
  getDashboardRanking,
  getMyApiKeyDailyUsage,
  getMyApiKeyUsage,
  getDashboardSnapshotV2,
  getDashboardApiKeysUsage,
  // Error requests
  listMyErrorRequests,
  getMyErrorDetail,
  // Async exports
  createExportJob,
  listExportJobs,
  cancelExportJob,
  downloadExportJob
}

export default usageAPI
