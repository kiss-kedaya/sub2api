/**
 * Admin Users API endpoints
 * Handles user management for administrators
 */

import { apiClient } from '../client'
import type { AdminUser, UpdateUserRequest, PaginatedResponse, ApiKey, AccountPlatform } from '@/types'

export interface AdminBindAuthIdentityChannelRequest {
  channel: string
  channel_app_id: string
  channel_subject: string
  metadata?: Record<string, unknown> | null
}

export interface AdminBindAuthIdentityRequest {
  provider_type: string
  provider_key: string
  provider_subject: string
  issuer?: string | null
  metadata?: Record<string, unknown> | null
  channel?: AdminBindAuthIdentityChannelRequest
}

export interface AdminBoundAuthIdentityChannel {
  channel: string
  channel_app_id: string
  // channel_subject 同样已 keyed 哈希化：只回显前缀 + 掩码，不返回原文。
  channel_subject_prefix?: string
  channel_subject_masked: string
  metadata: Record<string, unknown> | null
  created_at: string
  updated_at: string
}

export interface AdminBoundAuthIdentity {
  user_id: number
  provider_type: string
  provider_key: string
  // subject 已哈希化：接口只回显前缀与掩码，不再返回完整明文。
  provider_subject_prefix?: string
  provider_subject_masked: string
  verified_at?: string | null
  issuer?: string | null
  metadata: Record<string, unknown> | null
  created_at: string
  updated_at: string
  channel?: AdminBoundAuthIdentityChannel | null
}

export interface BatchUpdateUserLimitsRequest {
  user_ids: number[]
  all?: boolean
  concurrency?: number
  rpm_limit?: number
}

export interface BatchUpdateUserLimitsResponse {
  affected: number
}

/**
 * List all users with pagination
 * @param page - Page number (default: 1)
 * @param pageSize - Items per page (default: 20)
 * @param filters - Optional filters (status, role, search, attributes)
 * @param options - Optional request options (signal)
 * @returns Paginated list of users
 */
export async function list(
  page: number = 1,
  pageSize: number = 20,
  filters?: {
    status?: 'active' | 'disabled'
    exclude_disabled?: boolean
    role?: 'admin' | 'user'
    search?: string
    group_name?: string         // fuzzy filter by allowed group name
    api_key_group_id?: number   // filter users by the group their API keys are bound to
    attributes?: Record<number, string>  // attributeId -> value
    include_subscriptions?: boolean
    include_allowed_groups?: boolean
    include_last_used_at?: boolean
    // 让后端把整页用户的平台配额一次性内联返回（1 条 IN 查询），
    // 取代逐行请求 /admin/users/:id/platform-quotas 的 N+1。
    include_platform_quotas?: boolean
    sort_by?: string
    sort_order?: 'asc' | 'desc'
  },
  options?: {
    signal?: AbortSignal
  }
): Promise<PaginatedResponse<AdminUser>> {
  // Build params with attribute filters in attr[id]=value format
  const params: Record<string, any> = {
    page,
    page_size: pageSize,
    status: filters?.status,
    ...(filters?.exclude_disabled ? { exclude_disabled: true } : {}),
    role: filters?.role,
    search: filters?.search,
    group_name: filters?.group_name,
    api_key_group_id: filters?.api_key_group_id,
    include_subscriptions: filters?.include_subscriptions,
    include_platform_quotas: filters?.include_platform_quotas,
    include_allowed_groups: filters?.include_allowed_groups,
    include_last_used_at: filters?.include_last_used_at,
    sort_by: filters?.sort_by,
    sort_order: filters?.sort_order
  }

  // Add attribute filters as attr[id]=value
  if (filters?.attributes) {
    for (const [attrId, value] of Object.entries(filters.attributes)) {
      if (value) {
        params[`attr[${attrId}]`] = value
      }
    }
  }
  const { data } = await apiClient.get<PaginatedResponse<AdminUser>>('/admin/users', {
    params,
    signal: options?.signal
  })
  return data
}

/**
 * Get user by ID
 * @param id - User ID
 * @param includeDeleted - Whether to include soft-deleted users
 * @returns User details
 */
export async function getById(id: number, includeDeleted = false): Promise<AdminUser> {
  const url = includeDeleted ? `/admin/users/${id}?include_deleted=true` : `/admin/users/${id}`
  const { data } = await apiClient.get<AdminUser>(url)
  return data
}

/**
 * Create new user
 * @param userData - User data (email, password, etc.)
 * @returns Created user
 */
export async function create(userData: {
  email: string
  password: string
  username?: string
  notes?: string
  role?: 'admin' | 'user'
  /**
   * 建号不允许写非零余额（后端会 400）：余额调整走 updateBalance（step-up + 流水）。
   * 显式 0 仍允许，用于覆盖系统默认初始余额。
   */
  balance?: 0
  concurrency?: number
  rpm_limit?: number
  allowed_groups?: number[] | null
}): Promise<AdminUser> {
  const { data } = await apiClient.post<AdminUser>('/admin/users', userData)
  return data
}

/**
 * Update user
 * @param id - User ID
 * @param updates - Fields to update
 * @returns Updated user
 */
export async function update(id: number, updates: UpdateUserRequest): Promise<AdminUser> {
  const { data } = await apiClient.put<AdminUser>(`/admin/users/${id}`, updates)
  return data
}

/**
 * Delete user
 * @param id - User ID
 * @returns Success confirmation
 */
export async function deleteUser(id: number): Promise<{ message: string }> {
  const { data } = await apiClient.delete<{ message: string }>(`/admin/users/${id}`)
  return data
}

/**
 * Update user balance
 * @param id - User ID
 * @param balance - New balance
 * @param operation - Operation type ('set', 'add', 'subtract')
 * @param notes - Optional notes for the balance adjustment
 * @returns Updated user
 */
export async function updateBalance(
  id: number,
  balance: number,
  operation: 'set' | 'add' | 'subtract' = 'set',
  notes?: string
): Promise<AdminUser> {
  const { data } = await apiClient.post<AdminUser>(`/admin/users/${id}/balance`, {
    balance,
    operation,
    notes: notes || ''
  })
  return data
}

/**
 * Update user concurrency
 * @param id - User ID
 * @param concurrency - New concurrency limit
 * @returns Updated user
 */
export async function updateConcurrency(id: number, concurrency: number): Promise<AdminUser> {
  return update(id, { concurrency })
}

/** Overwrite concurrency and/or RPM limits for multiple users in one request. */
export async function batchUpdateLimits(
  request: BatchUpdateUserLimitsRequest
): Promise<BatchUpdateUserLimitsResponse> {
  const { data } = await apiClient.post<BatchUpdateUserLimitsResponse>(
    '/admin/users/batch-limits',
    request
  )
  return data
}

/** Active non-admin user whose inbox identity matches a blacklisted email. */
export interface BlacklistedEmailUser {
  id: number
  email: string
  username: string
}

/** Find active non-admin users whose email (or an alias of it) is in the given list. */
export async function findBlacklistedEmailUsers(
  emails: string[]
): Promise<{ items: BlacklistedEmailUser[]; total: number }> {
  const { data } = await apiClient.post<{ items: BlacklistedEmailUser[]; total: number }>(
    '/admin/users/blacklist-matches',
    { emails }
  )
  return data
}

/** Disable multiple users; admins and already-disabled users are skipped. */
export async function batchDisable(userIds: number[]): Promise<{ affected: number }> {
  const { data } = await apiClient.post<{ affected: number }>('/admin/users/batch-disable', {
    user_ids: userIds
  })
  return data
}

/**
 * Toggle user status
 * @param id - User ID
 * @param status - New status
 * @returns Updated user
 */
export async function toggleStatus(id: number, status: 'active' | 'disabled'): Promise<AdminUser> {
  return update(id, { status })
}

/**
 * Get user's API keys
 * @param id - User ID
 * @param page - Page number (defaults to 1)
 * @param pageSize - Number of keys per page (defaults to 20)
 * @returns Paginated user's API keys
 */
export async function getUserApiKeys(id: number, page = 1, pageSize = 20): Promise<PaginatedResponse<ApiKey>> {
  const { data } = await apiClient.get<PaginatedResponse<ApiKey>>(`/admin/users/${id}/api-keys`, {
    params: { page, page_size: pageSize }
  })
  return data
}

/**
 * Get user's usage statistics
 * @param id - User ID
 * @param period - Time period
 * @returns User usage statistics
 */
export async function getUserUsageStats(
  id: number,
  period: string = 'month'
): Promise<{
  total_requests: number
  total_cost: number
  total_tokens: number
}> {
  const { data } = await apiClient.get<{
    total_requests: number
    total_cost: number
    total_tokens: number
  }>(`/admin/users/${id}/usage`, {
    params: { period }
  })
  return data
}

/**
 * Balance history item returned from the API
 */
export interface BalanceHistoryItem {
  id: number
  code: string
  type: string
  value: number
  status: string
  used_by: number | null
  used_at: string | null
  created_at: string
  group_id: number | null
  validity_days: number
  notes: string
  // Synthetic ledger rows only (crypto_revoke): structured pointer back to the
  // chain deposit, e.g. crypto_deposit:<deposit_id>:<chain>:<tx_hash>:<log_index>.
  source_ref?: string
  user?: { id: number; email: string } | null
  group?: { id: number; name: string } | null
}

// Balance history response extends pagination with total_recharged (net of settled refunds) summary
export interface BalanceHistoryResponse extends PaginatedResponse<BalanceHistoryItem> {
  total_recharged: number
  refunded_amount?: number
}

/**
 * Get user's balance/concurrency change history
 * @param id - User ID
 * @param page - Page number
 * @param pageSize - Items per page
 * @param type - Optional type filter (balance, affiliate_balance, admin_balance, concurrency, admin_concurrency, subscription)
 * @returns Paginated balance history with total_recharged
 */
export async function getUserBalanceHistory(
  id: number,
  page: number = 1,
  pageSize: number = 20,
  type?: string
): Promise<BalanceHistoryResponse> {
  const params: Record<string, any> = { page, page_size: pageSize }
  if (type) params.type = type
  const { data } = await apiClient.get<BalanceHistoryResponse>(
    `/admin/users/${id}/balance-history`,
    { params }
  )
  return data
}

/**
 * Replace user's exclusive group
 * @param userId - User ID
 * @param oldGroupId - Current group ID to replace
 * @param newGroupId - New group ID to replace with
 * @returns Number of migrated keys
 */
export async function replaceGroup(
  userId: number,
  oldGroupId: number,
  newGroupId: number
): Promise<{ migrated_keys: number }> {
  const { data } = await apiClient.post<{ migrated_keys: number }>(
    `/admin/users/${userId}/replace-group`,
    { old_group_id: oldGroupId, new_group_id: newGroupId }
  )
  return data
}

export async function bindUserAuthIdentity(
  userId: number,
  input: AdminBindAuthIdentityRequest
): Promise<AdminBoundAuthIdentity> {
  const { data } = await apiClient.post<AdminBoundAuthIdentity>(
    `/admin/users/${userId}/auth-identities`,
    input
  )
  return data
}

/**
 * Platform quota types
 */
export type PlatformQuotaPlatform = AccountPlatform
export type PlatformQuotaWindow = 'daily' | 'weekly' | 'monthly'

export interface PlatformQuotaItem {
  platform: PlatformQuotaPlatform
  daily_limit_usd: number | null
  weekly_limit_usd: number | null
  monthly_limit_usd: number | null
  daily_usage_usd: number
  weekly_usage_usd: number
  monthly_usage_usd: number
  daily_window_start?: string | null
  weekly_window_start?: string | null
  monthly_window_start?: string | null
  daily_window_resets_at?: string | null
  weekly_window_resets_at?: string | null
  monthly_window_resets_at?: string | null
}

export interface PlatformQuotaUpdateItem {
  platform: PlatformQuotaPlatform
  daily_limit_usd: number | null
  weekly_limit_usd: number | null
  monthly_limit_usd: number | null
}

export interface PlatformQuotasResponse {
  platform_quotas: PlatformQuotaItem[]
}

/**
 * Get user's platform quotas
 */
export async function getPlatformQuotas(
  id: number,
  options?: { signal?: AbortSignal }
): Promise<PlatformQuotasResponse> {
  const { data } = await apiClient.get<PlatformQuotasResponse>(
    `/admin/users/${id}/platform-quotas`,
    { signal: options?.signal }
  )
  return data
}

/**
 * Replace user's platform quotas (全量替换)
 */
export async function updatePlatformQuotas(
  id: number,
  quotas: PlatformQuotaUpdateItem[]
): Promise<PlatformQuotasResponse> {
  const { data } = await apiClient.put<PlatformQuotasResponse>(
    `/admin/users/${id}/platform-quotas`,
    { quotas }
  )
  return data
}

/**
 * Reset a single (platform, window) usage immediately
 */
export async function resetPlatformQuotaWindow(
  id: number,
  platform: PlatformQuotaPlatform,
  window: PlatformQuotaWindow
): Promise<PlatformQuotasResponse> {
  const { data } = await apiClient.post<PlatformQuotasResponse>(
    `/admin/users/${id}/platform-quotas/reset`,
    { platform, window }
  )
  return data
}

export interface UserGroupLoad {
  group_id: number
  group_name?: string
  inflight: number
  models?: string[]
}

/**
 * 管理员「破玻璃」重置用户 2FA 的结果（POST /admin/users/:id/reset-2fa）。
 *
 * 只重置 TOTP：`passkey_bound` 为 true 时该用户的 Passkey 仍然有效，登录仍需
 * Passkey；`remaining_factors` 是重置后仍需验证的因子清单。
 */
export interface ResetUser2FAResponse {
  user_id: number
  email: string
  target_role: string
  target_is_admin: boolean
  reason: string
  totp_previously_enabled: boolean
  totp_enabled_at?: string
  totp_enabled: boolean
  passkey_bound: boolean
  notification_queued: boolean
  remaining_factors: string[]
  revoked_step_up_grants: boolean
  /**
   * 重置已提交、但没能完成的善后步骤（session_revocation / notification / audit）；
   * 空数组表示全部完成。旧后端不返回该字段，所以是可选的。
   */
  incomplete_steps?: string[]
  reset_at: string
}

/**
 * 管理员破玻璃重置用户的双因素认证（TOTP）。
 *
 * 后端要求：reason 必填 1~500 字（入库前清洗成纯文本）、调用者必须在 60 秒内刚完成 step-up 2FA
 * （共享的 5 分钟窗口不够新鲜）、不能重置自己、机器凭据一律 403、每个管理员每分钟 3 次 / 每小时 20 次。
 * 成功后该用户的 TOTP 被清空、全部会话与因子的 step-up 授权被撤销，并发邮件通知用户。
 */
export async function resetUser2FA(id: number, reason: string): Promise<ResetUser2FAResponse> {
  const { data } = await apiClient.post<ResetUser2FAResponse>(`/admin/users/${id}/reset-2fa`, { reason })
  return data
}

export interface SendUserPasswordResetLinkResponse {
  user_id: number
  email_masked: string
  expires_in_minutes: number
}

/**
 * 管理员向目标用户的真实邮箱发送一次性密码重置链接（不暴露明文链接或令牌，需 step-up 2FA）。
 */
export async function sendUserPasswordResetLink(id: number): Promise<SendUserPasswordResetLinkResponse> {
  const { data } = await apiClient.post<SendUserPasswordResetLinkResponse>(`/admin/users/${id}/send-password-reset`)
  return data
}

export interface UserLoadResponse {
  user_id: number
  current_concurrency: number
  waiting_count: number
  load_rate: number
  max_concurrency: number
  groups: UserGroupLoad[]
}

/**
 * Live concurrency + per-group in-flight split for one user.
 * Fetched lazily when the admin opens the capacity hover.
 */
export async function getLoad(id: number): Promise<UserLoadResponse> {
  const { data } = await apiClient.get<UserLoadResponse>(`/admin/users/${id}/load`)
  return data
}
export const usersAPI = {
  list,
  getById,
  create,
  update,
  delete: deleteUser,
  updateBalance,
  updateConcurrency,
  batchUpdateLimits,
  findBlacklistedEmailUsers,
  batchDisable,
  toggleStatus,
  getUserApiKeys,
  getUserUsageStats,
  getLoad,
  getUserBalanceHistory,
  replaceGroup,
  bindUserAuthIdentity,
  getPlatformQuotas,
  updatePlatformQuotas,
  resetPlatformQuotaWindow,
  resetUser2FA,
  sendUserPasswordResetLink,
}

export default usersAPI
