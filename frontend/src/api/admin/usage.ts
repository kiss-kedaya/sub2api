/**
 * Admin Usage API endpoints
 * Handles admin-level usage logs and statistics retrieval
 */

import { apiClient } from '../client'
import type { AdminUsageLog, UsageQueryParams, PaginatedResponse, UsageRequestType } from '@/types'
import type { EndpointStat } from '@/types'
import type { UsageExportFormat, UsageExportJob } from '../usage'

// ==================== Types ====================

export interface AdminUsageStatsResponse {
  total_requests: number
  total_input_tokens: number
  total_output_tokens: number
  total_cache_tokens: number
  total_cache_creation_tokens: number
  total_cache_read_tokens: number
  total_tokens: number
  total_cost: number
  total_actual_cost: number
  total_account_cost: number
  // Subsite console only: what the subsite owner pays for the selected rows.
  total_owner_cost?: number
  average_duration_ms: number
  endpoints?: EndpointStat[]
  upstream_endpoints?: EndpointStat[]
  endpoint_paths?: EndpointStat[]
}

export interface SimpleUser {
  id: number
  email: string
  username?: string
  deleted: boolean
}

export interface SimpleApiKey {
  id: number
  name: string
  user_id: number
}

export interface UsageCleanupFilters {
  start_time: string
  end_time: string
  user_id?: number
  api_key_id?: number
  account_id?: number
  group_id?: number
  model?: string | null
  request_id?: string | null
  request_type?: UsageRequestType | null
  stream?: boolean | null
  native_compaction_v2?: boolean | null
  billing_type?: number | null
  billing_mode?: string | null
  upstream_model_mismatch?: boolean | null
}

export interface UsageCleanupPreview {
  matched_rows: number
  truncated: boolean
  max_range_days: number
  start_time: string
  end_time: string
}

export interface UsageCleanupTask {
  id: number
  status: string
  filters: UsageCleanupFilters
  created_by: number
  deleted_rows: number
  error_message?: string | null
  canceled_by?: number | null
  canceled_at?: string | null
  started_at?: string | null
  finished_at?: string | null
  created_at: string
  updated_at: string
}

export interface CreateUsageCleanupTaskRequest {
  start_date: string
  end_date: string
  user_id?: number
  api_key_id?: number
  account_id?: number
  group_id?: number
  model?: string | null
  request_id?: string | null
  request_type?: UsageRequestType | null
  stream?: boolean | null
  native_compaction_v2?: boolean | null
  billing_type?: number | null
  billing_mode?: string | null
  upstream_model_mismatch?: boolean | null
  timezone?: string
}

export interface AdminUsageQueryParams extends UsageQueryParams {
  user_id?: number
  exact_total?: boolean
  billing_mode?: string
  upstream_model_mismatch?: boolean
  sort_by?: string
  sort_order?: 'asc' | 'desc'
  // 错误请求 tab 专属筛选(仅传给错误列表接口;共用同一 filters 对象)
  error_phase?: string | null
  error_category?: string | null
  status_code?: number | null
}

export type ZeroOutputDiagnosticPhase =
  | 'pre_header_client_cancel'
  | 'post_header_client_cancel'
  | 'upstream_zero_output'
  | 'stream_truncated'
  | 'policy_refusal'
  | string

export interface UsageZeroOutputDiagnostic {
  id: number
  usage_log_id: number
  request_id: string
  client_request_id: string
  account_id: number
  group_id: number
  model: string
  platform: string
  phase: ZeroOutputDiagnosticPhase
  request_written: boolean
  upstream_status: number
  upstream_request_id: string
  upstream_headers?: Record<string, string> | null
  upstream_body_snippet: string
  body_bytes_total: number
  body_truncated: boolean
  sse_event_count: number
  last_sse_event_type: string
  response_bytes: number
  downstream_bytes: number
  duration_ms: number
  error_summary: string
  upstream_progress?: 'none' | 'accepted' | 'delivered' | string
  vendor_fingerprint?: string
  waive_reason?: string
  pre_waive_cost?: number | null
  stop_reason?: string
  delivered_content_bytes?: number
  raw_usage_json?: Record<string, unknown> | string | null
  created_at: string
}

export interface UsageZeroOutputDiagnosticResponse {
  found: boolean
  diagnostic: UsageZeroOutputDiagnostic | null
}

// ==================== API Functions ====================

/**
 * List all usage logs with optional filters (admin only)
 * @param params - Query parameters for filtering and pagination
 * @returns Paginated list of usage logs
 */
export async function list(
  params: AdminUsageQueryParams,
  options?: { signal?: AbortSignal }
): Promise<PaginatedResponse<AdminUsageLog>> {
  const { data } = await apiClient.get<PaginatedResponse<AdminUsageLog>>('/admin/usage', {
    params,
    signal: options?.signal
  })
  return data
}

/**
 * Get usage statistics with optional filters (admin only)
 * @param params - Query parameters for filtering
 * @returns Usage statistics
 */
export async function getStats(params: {
  user_id?: number
  api_key_id?: number
  account_id?: number
  group_id?: number
  model?: string
  request_type?: UsageRequestType
  stream?: boolean
  native_compaction_v2?: boolean | null
  upstream_model_mismatch?: boolean
  period?: string
  start_date?: string
  end_date?: string
  timezone?: string
  nocache?: number
}): Promise<AdminUsageStatsResponse> {
  const { data } = await apiClient.get<AdminUsageStatsResponse>('/admin/usage/stats', {
    params
  })
  return data
}

/**
 * Search users by email keyword (admin only)
 * @param keyword - Email keyword to search
 * @returns List of matching users (max 30)
 */
export async function searchUsers(keyword: string): Promise<SimpleUser[]> {
  const { data } = await apiClient.get<SimpleUser[]>('/admin/usage/search-users', {
    params: { q: keyword }
  })
  return data
}

/**
 * Search API keys by user ID, keyword, or exact API key ID (admin only)
 * @param userId - Optional user ID to filter by
 * @param keyword - Optional keyword to search in key name
 * @param apiKeyId - Optional exact API key ID to resolve directly
 * @returns List of matching API keys (max 30)
 */
export async function searchApiKeys(
  userId?: number,
  keyword?: string,
  apiKeyId?: number
): Promise<SimpleApiKey[]> {
  const params: Record<string, unknown> = {}
  if (userId !== undefined) {
    params.user_id = userId
  }
  if (keyword) {
    params.q = keyword
  }
  if (apiKeyId !== undefined && apiKeyId > 0) {
    params.api_key_id = apiKeyId
  }
  const { data } = await apiClient.get<SimpleApiKey[]>('/admin/usage/search-api-keys', {
    params
  })
  return data
}

/**
 * List usage cleanup tasks (admin only)
 * @param params - Query parameters for pagination
 * @returns Paginated list of cleanup tasks
 */
export async function listCleanupTasks(
  params: { page?: number; page_size?: number },
  options?: { signal?: AbortSignal }
): Promise<PaginatedResponse<UsageCleanupTask>> {
  const { data } = await apiClient.get<PaginatedResponse<UsageCleanupTask>>('/admin/usage/cleanup-tasks', {
    params,
    signal: options?.signal
  })
  return data
}

/**
 * Preview how many usage records match the cleanup filters (admin only)
 * @param payload - Cleanup filter parameters
 * @returns Matched row count and resolved window
 */
export async function previewCleanupTask(
  payload: CreateUsageCleanupTaskRequest,
  options?: { signal?: AbortSignal }
): Promise<UsageCleanupPreview> {
  const { data } = await apiClient.post<UsageCleanupPreview>('/admin/usage/cleanup-tasks/preview', payload, {
    signal: options?.signal
  })
  return data
}

/**
 * Create a usage cleanup task (admin only)
 * @param payload - Cleanup task parameters
 * @returns Created cleanup task
 */
export async function createCleanupTask(payload: CreateUsageCleanupTaskRequest): Promise<UsageCleanupTask> {
  const { data } = await apiClient.post<UsageCleanupTask>('/admin/usage/cleanup-tasks', payload)
  return data
}

/**
 * Cancel a usage cleanup task (admin only)
 * @param taskId - Task ID to cancel
 */
export async function cancelCleanupTask(taskId: number): Promise<{ id: number; status: string }> {
  const { data } = await apiClient.post<{ id: number; status: string }>(
    `/admin/usage/cleanup-tasks/${taskId}/cancel`
  )
  return data
}

/**
 * Fetch bounded, redacted raw upstream response diagnostic for a billed
 * zero-output LLM usage log row (super-admin step-up only).
 */
export async function getZeroOutputDiagnostic(
  usageLogId: number
): Promise<UsageZeroOutputDiagnosticResponse> {
  const { data } = await apiClient.get<UsageZeroOutputDiagnosticResponse>(
    `/admin/usage/${usageLogId}/zero-output-diagnostic`
  )
  return data
}

export interface CreateAdminUsageExportRequest {
  format: UsageExportFormat
  locale?: string
  user_id?: number
  team_id?: number
  api_key_id?: number
  account_id?: number
  group_id?: number
  model?: string
  request_id?: string
  request_type?: UsageRequestType
  stream?: boolean
  native_compaction_v2?: boolean
  billing_type?: number
  billing_mode?: string
  upstream_model_mismatch?: boolean
  start_date?: string
  end_date?: string
  timezone?: string
  sort_by?: string
  sort_order?: 'asc' | 'desc'
}

export async function createExportJob(payload: CreateAdminUsageExportRequest): Promise<UsageExportJob> {
  const { data } = await apiClient.post<UsageExportJob>('/admin/usage/exports', payload)
  return data
}

export async function listExportJobs(limit: number = 20): Promise<UsageExportJob[]> {
  const { data } = await apiClient.get<{ items: UsageExportJob[] }>('/admin/usage/exports', {
    params: { limit }
  })
  return Array.isArray(data?.items) ? data.items : []
}

export async function cancelExportJob(jobId: number): Promise<UsageExportJob> {
  const { data } = await apiClient.post<UsageExportJob>(`/admin/usage/exports/${jobId}/cancel`)
  return data
}

export async function downloadExportJob(jobId: number): Promise<Blob> {
  const { data } = await apiClient.get<Blob>(`/admin/usage/exports/${jobId}/download`, {
    responseType: 'blob'
  })
  return data
}

export const adminUsageAPI = {
  list,
  getStats,
  searchUsers,
  searchApiKeys,
  listCleanupTasks,
  previewCleanupTask,
  createCleanupTask,
  cancelCleanupTask,
  getZeroOutputDiagnostic,
  createExportJob,
  listExportJobs,
  cancelExportJob,
  downloadExportJob
}

export default adminUsageAPI
