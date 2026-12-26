/**
 * User API endpoints
 * Handles user profile management and password changes
 */

import { apiClient } from './client'
import {
  resolveWeChatOAuthStartStrict,
  prepareOAuthBindAccessTokenCookie,
  type WeChatOAuthPublicSettings,
} from './auth'
import type {
  User,
  BalanceNotifyStatus,
  ChangePasswordRequest,
  UserAuthProvider,
  UserAffiliateDetail,
  UserAffiliateCode,
  UserAffiliateCodeQuota,
  AffiliateTransferResponse,
  ListUserAffiliateRecordsParams,
  UserAffiliateRecordsResponse,
  PlatformQuotasResponse,
  CreateUserPersonalApiKeyRequest,
  UpdateUserPersonalApiKeyPermissionsRequest,
  UserPersonalApiKeyStatus,
  CreateUserPersonalApiKeyResponse,
  PaginatedResponse,
} from '@/types'

/**
 * Get current user profile
 * @returns User profile data
 */
export async function getProfile(): Promise<User> {
  const { data } = await apiClient.get<User>('/user/profile')
  return data
}

/**
 * Update current user profile
 * @param profile - Profile data to update
 * @returns Updated user profile data
 */
export async function updateProfile(profile: {
  username?: string
  avatar_url?: string | null
  balance_notify_enabled?: boolean
  balance_notify_threshold?: number | null
  balance_notify_threshold_type?: 'fixed' | 'percentage'
}): Promise<User> {
  const { data } = await apiClient.put<User>('/user', profile)
  return data
}

/**
 * Get real-time balance alert & exhaustion countdown status (Redis-backed, zero usage_logs scan).
 */
export async function getBalanceNotifyStatus(): Promise<BalanceNotifyStatus> {
  const { data } = await apiClient.get<BalanceNotifyStatus>('/user/balance-notify/status')
  return data
}

/**
 * Change current user password
 * @param passwords - Old and new password
 * @returns Success message
 */
export async function changePassword(
  oldPassword: string,
  newPassword: string
): Promise<{ message: string }> {
  const payload: ChangePasswordRequest = {
    old_password: oldPassword,
    new_password: newPassword
  }

  const { data } = await apiClient.put<{ message: string }>('/user/password', payload)
  return data
}

export interface OAuthPasswordSetCodeResponse {
  email_masked: string
  expires_in_minutes: number
  cooldown_seconds: number
}

/**
 * Send a purpose-isolated email verification code to an authenticated OAuth user's
 * verified inbox so they can set or reset their local password without an old password.
 */
export async function sendPasswordEmailCode(): Promise<OAuthPasswordSetCodeResponse> {
  const { data } = await apiClient.post<OAuthPasswordSetCodeResponse>('/user/password/email-code')
  return data
}

/**
 * Set or reset the authenticated OAuth user's local password using a 6-digit email OTP.
 */
export async function setPasswordByEmail(
  verifyCode: string,
  newPassword: string
): Promise<{ message: string }> {
  const { data } = await apiClient.put<{ message: string }>('/user/password/email', {
    verify_code: verifyCode,
    new_password: newPassword,
  })
  return data
}

/**
 * Send verification code for adding a notify email
 * @param email - Email address to verify
 */
export async function sendNotifyEmailCode(email: string): Promise<void> {
  await apiClient.post('/user/notify-email/send-code', { email })
}

/**
 * Verify and add a notify email
 * @param email - Email address to add
 * @param code - Verification code
 */
export async function verifyNotifyEmail(email: string, code: string): Promise<void> {
  await apiClient.post('/user/notify-email/verify', { email, code })
}

/**
 * Remove a notify email
 * @param email - Email address to remove
 */
export async function removeNotifyEmail(email: string): Promise<void> {
  await apiClient.delete('/user/notify-email', { data: { email } })
}

/**
 * Toggle a notify email's disabled state
 * @param email - Actual email address, including the account-bound primary email
 * @param disabled - Whether to disable the email
 */
export async function toggleNotifyEmail(email: string, disabled: boolean): Promise<User> {
  const { data } = await apiClient.put<User>('/user/notify-email/toggle', { email, disabled })
  return data
}

export async function sendEmailBindingCode(email: string): Promise<void> {
  await apiClient.post('/user/account-bindings/email/send-code', { email })
}

export async function bindEmailIdentity(payload: {
  email: string
  verify_code: string
  password: string
}): Promise<User> {
  const { data } = await apiClient.post<User>('/user/account-bindings/email', payload)
  return data
}

export async function unbindAuthIdentity(provider: BindableOAuthProvider): Promise<User> {
  const { data } = await apiClient.delete<User>(`/user/account-bindings/${provider}`)
  return data
}

export type BindableOAuthProvider = Exclude<UserAuthProvider, 'email'>

interface BuildOAuthBindingStartURLOptions {
  redirectTo?: string
  wechatOAuthSettings?: WeChatOAuthPublicSettings | null
}

export function resolveWeChatOAuthMode(): 'open' | 'mp' {
  if (typeof navigator === 'undefined') {
    return 'open'
  }
  return /MicroMessenger/i.test(navigator.userAgent) ? 'mp' : 'open'
}

function resolveWeChatOAuthBindingMode(
  settings?: WeChatOAuthPublicSettings | null
): 'open' | 'mp' | null {
  if (settings) {
    return resolveWeChatOAuthStartStrict(settings).mode
  }
  return resolveWeChatOAuthMode()
}

export function buildOAuthBindingStartURL(
  provider: BindableOAuthProvider,
  options: BuildOAuthBindingStartURLOptions = {}
): string | null {
  const redirectTo = options.redirectTo?.trim() || '/profile'
  const apiBase = (import.meta.env.VITE_API_BASE_URL as string | undefined) || '/api/v1'
  const normalized = apiBase.replace(/\/$/, '')
  const params = new URLSearchParams({
    redirect: redirectTo,
    intent: 'bind_current_user'
  })

  if (provider === 'wechat') {
    const mode = resolveWeChatOAuthBindingMode(options.wechatOAuthSettings)
    if (!mode) {
      return null
    }
    params.set('mode', mode)
  }

  return `${normalized}/auth/oauth/${provider}/bind/start?${params.toString()}`
}

export async function startOAuthBinding(
  provider: BindableOAuthProvider,
  options: BuildOAuthBindingStartURLOptions = {}
): Promise<boolean> {
  if (typeof window === 'undefined') {
    return false
  }
  const startURL = buildOAuthBindingStartURL(provider, options)
  if (!startURL) {
    return false
  }
  await prepareOAuthBindAccessTokenCookie()
  window.location.href = startURL
  return true
}

export async function getAffiliateDetail(): Promise<UserAffiliateDetail> {
  const { data } = await apiClient.get<UserAffiliateDetail>('/user/aff')
  return data
}

export async function getAffiliateRecords(
  params: ListUserAffiliateRecordsParams = {},
): Promise<UserAffiliateRecordsResponse> {
  const { data } = await apiClient.get<UserAffiliateRecordsResponse>('/user/aff/records', {
    params: {
      page: params.page ?? 1,
      page_size: params.page_size ?? 20,
      action: params.action || undefined,
      source_type: params.source_type || undefined,
      status: params.status || undefined,
      source_user_id: params.source_user_id !== undefined ? params.source_user_id : undefined,
      search: params.search?.trim() || undefined,
      start_at: params.start_at || undefined,
      end_at: params.end_at || undefined,
      timezone: params.timezone || undefined,
      sort_by: params.sort_by || undefined,
      sort_order: params.sort_order || undefined,
    },
  })
  return data
}

export async function transferAffiliateQuota(): Promise<AffiliateTransferResponse> {
  const { data } = await apiClient.post<AffiliateTransferResponse>('/user/aff/transfer')
  return data
}

export interface CreateUserAffiliateCodeResponse {
  code: UserAffiliateCode
  quota: UserAffiliateCodeQuota
}

export interface DeleteUserAffiliateCodeResponse {
  quota: UserAffiliateCodeQuota
}

export async function createUserAffiliateCode(
  code: string,
): Promise<CreateUserAffiliateCodeResponse> {
  const { data } = await apiClient.post<CreateUserAffiliateCodeResponse>('/user/aff/codes', { code })
  return data
}

export async function deleteUserAffiliateCode(
  id: number,
): Promise<DeleteUserAffiliateCodeResponse> {
  const { data } = await apiClient.delete<DeleteUserAffiliateCodeResponse>(`/user/aff/codes/${id}`)
  return data
}

/**
 * 获取当前用户的平台限额 + 用量。
 */
export async function getMyPlatformQuotas(): Promise<PlatformQuotasResponse> {
  const { data } = await apiClient.get<PlatformQuotasResponse>('/user/platform-quotas')
  return data
}

export interface BarkSettings {
  configured: boolean
  enabled: boolean
}

/**
 * Read the Bark push settings. The device key itself is never returned.
 */
export async function getBarkSettings(): Promise<BarkSettings> {
  const { data } = await apiClient.get<{ data: BarkSettings }>('/user/bark')
  return data.data
}

/**
 * Omit the key to retain the existing ciphertext; an empty key clears it.
 */
export async function updateBarkSettings(deviceKey: string | undefined, enabled: boolean): Promise<void> {
  // No TOTP header: the server intentionally keeps this endpoint step-up free
  // (the key only routes this user's own notifications, is encrypted at rest and
  // the original device is notified before the change applies).
  const request = {
    headers: { 'Cache-Control': 'no-store', Pragma: 'no-cache' },
    _retry: true
  }
  await apiClient.put('/user/bark', { ...(deviceKey === undefined ? {} : { device_key: deviceKey }), enabled }, request)
}

export type UserNotifyChannelType = 'feishu' | 'wecom'

export interface UserNotifyChannelStatus {
  channel_type: UserNotifyChannelType
  configured: boolean
  secret_configured: boolean
  enabled: boolean
}

export interface UpdateUserNotifyChannelRequest {
  webhook_url?: string
  secret?: string
  clear_secret?: boolean
  enabled: boolean
}

const noStoreRequestConfig = {
  headers: { 'Cache-Control': 'no-store', Pragma: 'no-cache' },
}

/**
 * Read personal webhook notification channel statuses (Feishu / WeCom).
 * Webhook URLs and signing secrets are never returned by the server.
 */
export async function getNotifyChannels(): Promise<UserNotifyChannelStatus[]> {
  const { data } = await apiClient.get<{ data: { channels: UserNotifyChannelStatus[] } }>('/user/notify-channels', noStoreRequestConfig)
  return data.data?.channels ?? []
}

/**
 * Save or update one personal webhook notification channel.
 */
export async function updateNotifyChannel(
  channel: UserNotifyChannelType,
  payload: UpdateUserNotifyChannelRequest,
): Promise<UserNotifyChannelStatus> {
  const request = {
    ...noStoreRequestConfig,
    _retry: true,
  }
  const { data } = await apiClient.put<{ data: UserNotifyChannelStatus }>(
    `/user/notify-channels/${encodeURIComponent(channel)}`,
    payload,
    request,
  )
  return data.data
}

/**
 * Clear and remove one personal webhook notification channel.
 */
export async function deleteNotifyChannel(channel: UserNotifyChannelType): Promise<UserNotifyChannelStatus> {
  const { data } = await apiClient.delete<{ data: UserNotifyChannelStatus }>(
    `/user/notify-channels/${encodeURIComponent(channel)}`,
    noStoreRequestConfig,
  )
  return data.data
}

/**
 * Trigger a test notification to the user's saved webhook channel.
 */
export async function testNotifyChannel(channel: UserNotifyChannelType): Promise<void> {
  await apiClient.post(`/user/notify-channels/${encodeURIComponent(channel)}/test`, {}, noStoreRequestConfig)
}

/**
 * Get current user's personal management API key status (masked prefix and metadata only; never plaintext).
 */
export async function getPersonalApiKey(): Promise<UserPersonalApiKeyStatus> {
  const { data } = await apiClient.get<UserPersonalApiKeyStatus>('/user/personal-api-key', {
    headers: { 'Cache-Control': 'no-store', Pragma: 'no-cache' },
  })
  return data
}

/**
 * Create or regenerate current user's personal management API key.
 * Plaintext key is returned once in the response and never stored or shown again.
 */
export async function createOrRegeneratePersonalApiKey(
  options?: CreateUserPersonalApiKeyRequest,
): Promise<CreateUserPersonalApiKeyResponse> {
  const payload: Record<string, unknown> = {}
  if (options?.verification) {
    payload.verification = options.verification
  }
  if (typeof options?.allow_api_key_write === 'boolean') {
    payload.allow_api_key_write = options.allow_api_key_write
  }
  const { data } = await apiClient.post<CreateUserPersonalApiKeyResponse>('/user/personal-api-key', payload, {
    headers: { 'Cache-Control': 'no-store', Pragma: 'no-cache' },
  })
  return data
}

/**
 * Update permission scope on the current personal API key in place (no key rotation).
 * Enabling write access requires strict identity verification; reverting to read-only applies immediately.
 */
export async function updatePersonalApiKeyPermissions(
  payload: UpdateUserPersonalApiKeyPermissionsRequest,
): Promise<UserPersonalApiKeyStatus> {
  const { data } = await apiClient.put<UserPersonalApiKeyStatus>('/user/personal-api-key', payload, {
    headers: { 'Cache-Control': 'no-store', Pragma: 'no-cache' },
  })
  return data
}

/**
 * Revoke and delete current user's personal management API key immediately.
 */
export async function deletePersonalApiKey(): Promise<{ deleted: boolean; message: string }> {
  const { data } = await apiClient.delete<{ deleted: boolean; message: string }>('/user/personal-api-key')
  return data
}

export interface SubsiteBonusLedgerItem {
  id: number
  subsite_id?: number
  user_id: number
  action: string
  amount: number
  balance_before: number
  balance_after: number
  redeem_code_id?: number | null
  request_id?: string | null
  remark?: string | null
  created_at: string
}

export interface SubsiteBonusWalletSummary {
  subsite_id?: number
  balance: number
  total_redeemed: number
  total_consumed: number
  ledger: PaginatedResponse<SubsiteBonusLedgerItem>
}

export async function getSubsiteBonusSummary(params?: {
  page?: number
  page_size?: number
}): Promise<SubsiteBonusWalletSummary> {
  const { data } = await apiClient.get<SubsiteBonusWalletSummary>('/user/bonus-wallet', { params })
  return data
}

export const userAPI = {
  getProfile,
  updateProfile,
  getBalanceNotifyStatus,
  changePassword,
  sendPasswordEmailCode,
  setPasswordByEmail,
  sendNotifyEmailCode,
  verifyNotifyEmail,
  removeNotifyEmail,
  toggleNotifyEmail,
  getBarkSettings,
  updateBarkSettings,
  getNotifyChannels,
  updateNotifyChannel,
  deleteNotifyChannel,
  testNotifyChannel,
  sendEmailBindingCode,
  bindEmailIdentity,
  unbindAuthIdentity,
  buildOAuthBindingStartURL,
  startOAuthBinding,
  getAffiliateDetail,
  getAffiliateRecords,
  transferAffiliateQuota,
  createUserAffiliateCode,
  deleteUserAffiliateCode,
  getMyPlatformQuotas,
  getPersonalApiKey,
  createOrRegeneratePersonalApiKey,
  updatePersonalApiKeyPermissions,
  deletePersonalApiKey,
  getSubsiteBonusSummary,
}

export default userAPI
