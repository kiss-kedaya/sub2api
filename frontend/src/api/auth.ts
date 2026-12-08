/**
 * Authentication API endpoints
 * Handles user login, registration, and logout operations
 */

import { apiClient } from './client'
import { getAppRuntimeContext } from '@runtime/context'
import { refreshAuthTokens, type RefreshTokenResponse } from './tokenRefresh'
import { hasSubsiteHandoffTarget } from '@/utils/oauthCallback'
import { sanitizeOAuthBrokerOrigin } from '@/utils/url'
export type { RefreshTokenResponse } from './tokenRefresh'
import type {
  LoginRequest,
  RegisterRequest,
  AuthResponse,
  CurrentUserResponse,
  SendVerifyCodeRequest,
  SendVerifyCodeResponse,
  PublicSettings,
  ActionCaptchaRequestProof,
  TotpLoginResponse,
  TotpLogin2FARequest,
  TotpLogin2FAPasskeyFinishRequest
} from '@/types'

/**
 * Login response type - can be either full auth or 2FA required
 */
export type LoginResponse = AuthResponse | TotpLoginResponse

export type OAuthLoginProvider =
  | 'github'
  | 'google'
  | 'linuxdo'
  | 'dingtalk'
  | 'wechat'
  | 'oidc'

export interface OAuthLoginStart {
  provider: OAuthLoginProvider
  params: Record<string, string>
}

export interface OAuthLoginStartResponse {
  authorize_url: string
}

export interface SubsiteOAuthBrokerContext {
  tenant_isolated?: boolean
  subsite_id?: number
  subsite_domain?: string
  oauth_broker_origin?: string
  oauth_providers?: string[]
  oauth_custom_providers?: string[]
}

export function isSubsiteCustomOAuthProvider(
  provider: string | undefined,
  subsiteBroker?: SubsiteOAuthBrokerContext
): boolean {
  const providers = subsiteBroker?.oauth_providers?.length
    ? subsiteBroker.oauth_providers
    : subsiteBroker?.oauth_custom_providers
  if (!provider || !providers?.length) {
    return false
  }
  const norm = provider.trim().toLowerCase()
  return providers.some(
    (item) => typeof item === 'string' && item.trim().toLowerCase() === norm
  )
}

export function resolveSubsiteOAuthBrokerParams(
  params: Record<string, string>,
  subsiteBroker?: SubsiteOAuthBrokerContext,
  provider?: OAuthLoginProvider | string
): { brokerOrigin: string; params: Record<string, string> } {
  if (isSubsiteCustomOAuthProvider(provider, subsiteBroker)) {
    return { brokerOrigin: '', params: { ...params } }
  }
  const isTenantIsolated =
    Boolean(subsiteBroker?.tenant_isolated) || Number(subsiteBroker?.subsite_id || 0) > 0
  const brokerOrigin = isTenantIsolated
    ? sanitizeOAuthBrokerOrigin(subsiteBroker?.oauth_broker_origin)
    : ''
  if (!brokerOrigin) {
    return { brokerOrigin: '', params: { ...params } }
  }
  const domain = (
    subsiteBroker?.subsite_domain ||
    (typeof window !== 'undefined' ? window.location.hostname : '')
  )
    .trim()
    .toLowerCase()
  const merged: Record<string, string> = { ...params }
  if (domain && !merged.subsite_domain) {
    merged.subsite_domain = domain
  }
  return { brokerOrigin, params: merged }
}

export function buildOAuthLoginStartURL(
  request: OAuthLoginStart,
  subsiteBroker?: SubsiteOAuthBrokerContext
): string {
  const { brokerOrigin, params } = resolveSubsiteOAuthBrokerParams(
    request.params,
    subsiteBroker,
    request.provider
  )
  const query = new URLSearchParams(params).toString()
  if (brokerOrigin) {
    const path = `${brokerOrigin}/api/v1/auth/oauth/${request.provider}/start`
    return query ? `${path}?${query}` : path
  }
  const apiBase = (import.meta.env.VITE_API_BASE_URL as string | undefined) || '/api/v1'
  const normalized = apiBase.replace(/\/$/, '')
  const path = `${normalized}/auth/oauth/${request.provider}/start`
  return query ? `${path}?${query}` : path
}

export async function startOAuthLogin(
  request: OAuthLoginStart,
  proof: ActionCaptchaRequestProof,
  subsiteBroker?: SubsiteOAuthBrokerContext
): Promise<OAuthLoginStartResponse> {
  const { brokerOrigin, params } = resolveSubsiteOAuthBrokerParams(
    request.params,
    subsiteBroker,
    request.provider
  )
  const isCrossOriginBroker =
    Boolean(brokerOrigin) &&
    (typeof window === 'undefined' || brokerOrigin !== window.location.origin)
  const endpoint = isCrossOriginBroker
    ? `${brokerOrigin}/api/v1/auth/oauth/${request.provider}/start`
    : `/auth/oauth/${request.provider}/start`
  const { data } = await apiClient.post<OAuthLoginStartResponse>(
    endpoint,
    proof,
    isCrossOriginBroker
      ? { params, withCredentials: true, skipAuthHeader: true }
      : { params }
  )
  return data
}

/**
 * Type guard to check if login response requires 2FA
 */
export function isTotp2FARequired(response: LoginResponse): response is TotpLoginResponse {
  return 'requires_2fa' in response && response.requires_2fa === true
}

/**
 * Store authentication token in localStorage
 */
export function setAuthToken(token: string): void {
  if (getAppRuntimeContext()?.cookieSession || typeof localStorage === 'undefined') return
  localStorage.setItem('auth_token', token)
}

/**
 * Store refresh token in localStorage
 */
export function setRefreshToken(token: string): void {
  if (getAppRuntimeContext()?.cookieSession || typeof localStorage === 'undefined') return
  localStorage.setItem('refresh_token', token)
}

/**
 * Store token expiration timestamp in localStorage
 * Converts expires_in (seconds) to absolute timestamp (milliseconds)
 */
export function setTokenExpiresAt(expiresIn: number): void {
  if (getAppRuntimeContext()?.cookieSession || typeof localStorage === 'undefined') return
  const expiresAt = Date.now() + expiresIn * 1000
  localStorage.setItem('token_expires_at', String(expiresAt))
}

/**
 * Get authentication token from localStorage
 */
export function getAuthToken(): string | null {
  if (getAppRuntimeContext()?.cookieSession || typeof localStorage === 'undefined') return null
  return localStorage.getItem('auth_token')
}

/**
 * Get refresh token from localStorage
 */
export function getRefreshToken(): string | null {
  if (getAppRuntimeContext()?.cookieSession || typeof localStorage === 'undefined') return null
  return localStorage.getItem('refresh_token')
}

/**
 * Get token expiration timestamp from localStorage
 */
export function getTokenExpiresAt(): number | null {
  if (typeof localStorage === 'undefined') return null
  const value = localStorage.getItem('token_expires_at')
  return value ? parseInt(value, 10) : null
}

/**
 * Clear authentication token from localStorage
 */
export function clearAuthToken(): void {
  if (typeof localStorage === 'undefined') return
  localStorage.removeItem('auth_token')
  localStorage.removeItem('refresh_token')
  localStorage.removeItem('auth_user')
  localStorage.removeItem('token_expires_at')
}

function persistAuthUser(user: unknown): void {
  if (getAppRuntimeContext()?.cookieSession || typeof localStorage === 'undefined') return
  localStorage.setItem('auth_user', JSON.stringify(user))
}

/**
 * User login
 * @param credentials - Email and password
 * @returns Authentication response with token and user data, or 2FA required response
 */
export async function login(credentials: LoginRequest): Promise<LoginResponse> {
  const { data } = await apiClient.post<LoginResponse>('/auth/login', credentials)

  // Only store token if 2FA is not required
  if (!isTotp2FARequired(data)) {
    setAuthToken(data.access_token)
    if (data.refresh_token) {
      setRefreshToken(data.refresh_token)
    }
    if (data.expires_in) {
      setTokenExpiresAt(data.expires_in)
    }
    persistAuthUser(data.user)
  }

  return data
}

/**
 * Complete login with 2FA code
 * @param request - Temp token and TOTP code
 * @returns Authentication response with token and user data
 */
export async function login2FA(
  request: TotpLogin2FARequest,
  options?: { skipPersist?: boolean }
): Promise<LoginResponse> {
  const { data } = await apiClient.post<LoginResponse>('/auth/login/2fa', request)
  if (!isTotp2FARequired(data) && !options?.skipPersist && !hasSubsiteHandoffTarget(data)) {
    persistAuthData(data)
  }
  return data
}

/**
 * Complete the Passkey factor of a two-factor password login.
 *
 * Only used when the login challenge reports next_factor=passkey（账号同时绑定
 * TOTP+Passkey，且 TOTP 已通过）。全部因子完成后服务端才签发令牌。
 */
export async function login2FAPasskeyFinish(
  request: TotpLogin2FAPasskeyFinishRequest,
  options?: { skipPersist?: boolean }
): Promise<AuthResponse> {
  const { data } = await apiClient.post<AuthResponse>('/auth/login/2fa/passkey/finish', request)
  if (!options?.skipPersist && !hasSubsiteHandoffTarget(data)) {
    persistAuthData(data)
  }
  return data
}

/** 把 AuthResponse 里的令牌/用户写进本地存储（不改变 store 状态）。 */
function persistAuthData(data: AuthResponse): void {
  setAuthToken(data.access_token)
  if (data.refresh_token) {
    setRefreshToken(data.refresh_token)
  }
  if (data.expires_in) {
    setTokenExpiresAt(data.expires_in)
  }
  persistAuthUser(data.user)
}

/**
 * User registration
 * @param userData - Registration data (username, email, password)
 * @returns Authentication response with token and user data
 */
export async function register(userData: RegisterRequest): Promise<AuthResponse> {
  const { data } = await apiClient.post<AuthResponse>('/auth/register', userData)

  // Store token and user data
  setAuthToken(data.access_token)
  if (data.refresh_token) {
    setRefreshToken(data.refresh_token)
  }
  if (data.expires_in) {
    setTokenExpiresAt(data.expires_in)
  }
  persistAuthUser(data.user)

  return data
}

/**
 * Get current authenticated user
 * @returns User profile data
 */
export async function getCurrentUser(options?: { fresh?: boolean }) {
  if (options?.fresh === true) {
    return apiClient.get<CurrentUserResponse>('/auth/me', { params: { fresh: '1' } })
  }
  return apiClient.get<CurrentUserResponse>('/auth/me')
}

export interface BffAuthSessionProbe {
  authenticated: boolean
  session_managed: boolean
  configured: boolean
  csrf_token: string | null
  expires_at: number | null
}

export async function getBffAuthSession() {
  return apiClient.get<BffAuthSessionProbe>('/auth/session')
}

/**
 * User logout
 * Clears authentication token and user data from localStorage
 * Clears server-side pending OAuth state and revokes any refresh token
 */
export async function logout(): Promise<void> {
  const refreshToken = getRefreshToken()

  // A pending OAuth session may exist even without a refresh token.
  try {
    await apiClient.post('/auth/logout', refreshToken ? { refresh_token: refreshToken } : {})
  } catch {
    // A failed server logout must not prevent local sign-out.
  } finally {
    clearAuthToken()
  }
}

/**
 * Refresh token response
 */
export interface OAuthTokenResponse {
  access_token: string
  refresh_token?: string
  expires_in?: number
  token_type?: string
  session_managed?: boolean
  subsite_handoff_url?: string
  subsite_callback_url?: string
  subsite_domain?: string
  subsite_ticket?: string
}

export interface PendingOAuthBindLoginResponse extends Partial<OAuthTokenResponse> {
  auth_result?: string
  binding?: boolean
  redirect?: string
  error?: string
  requires_2fa?: boolean
  temp_token?: string
  user_email_masked?: string
  adoption_required?: boolean
  suggested_display_name?: string
  suggested_avatar_url?: string
}

export type PendingOAuthExchangeResponse = PendingOAuthBindLoginResponse

export interface PendingOAuthCreateAccountResponse extends OAuthTokenResponse {
  auth_result?: string
}

export interface PendingOAuthSendVerifyCodeResponse extends SendVerifyCodeResponse {
  auth_result?: string
  provider?: string
  redirect?: string
}

export type OAuthCompletionKind = 'login' | 'bind'

export interface OAuthAdoptionDecision {
  adoptDisplayName?: boolean
  adoptAvatar?: boolean
}

function serializeOAuthAdoptionDecision(
  decision?: OAuthAdoptionDecision
): Record<string, boolean> {
  const payload: Record<string, boolean> = {}

  if (typeof decision?.adoptDisplayName === 'boolean') {
    payload.adopt_display_name = decision.adoptDisplayName
  }
  if (typeof decision?.adoptAvatar === 'boolean') {
    payload.adopt_avatar = decision.adoptAvatar
  }

  return payload
}

export function isOAuthLoginCompletion(
  completion: Partial<OAuthTokenResponse>
): completion is OAuthTokenResponse {
  return (typeof completion.access_token === 'string' && completion.access_token.trim().length > 0) || completion.session_managed === true
}

export function getOAuthCompletionKind(
  completion: Partial<OAuthTokenResponse>
): OAuthCompletionKind {
  return isOAuthLoginCompletion(completion) ? 'login' : 'bind'
}

export function getPendingOAuthBindLoginKind(
  completion: PendingOAuthBindLoginResponse
): OAuthCompletionKind {
  return getOAuthCompletionKind(completion)
}

export function isPendingOAuthCreateAccountRequired(
  completion: Pick<PendingOAuthBindLoginResponse, 'error'>
): boolean {
  return completion.error === 'invitation_required'
}

export function hasPendingOAuthSuggestedProfile(
  completion: Pick<
    PendingOAuthBindLoginResponse,
    'suggested_display_name' | 'suggested_avatar_url'
  >
): boolean {
  return Boolean(completion.suggested_display_name || completion.suggested_avatar_url)
}

export function persistOAuthTokenContext(tokens: Partial<OAuthTokenResponse>): void {
  if (getAppRuntimeContext()?.cookieSession) return
  if (tokens.refresh_token) {
    setRefreshToken(tokens.refresh_token)
  }
  if (tokens.expires_in) {
    setTokenExpiresAt(tokens.expires_in)
  }
}

export async function prepareOAuthBindAccessTokenCookie(): Promise<void> {
  if (!getAuthToken() && !getAppRuntimeContext()?.cookieSession) {
    return
  }
  await apiClient.post('/auth/oauth/bind-token')
}

/**
 * Refresh the access token using the refresh token
 * @returns New token pair
 */
export async function refreshToken(): Promise<RefreshTokenResponse> {
  return refreshAuthTokens()
}

/**
 * Revoke all sessions for the current user
 * @returns Response with message
 */
export async function revokeAllSessions(): Promise<{ message: string }> {
  const { data } = await apiClient.post<{ message: string }>('/auth/revoke-all-sessions')
  return data
}

/**
 * Exchange the single-use OAuth login code for a token pair.
 *
 * GitHub / Google callbacks redirect with `#code=...` instead of putting
 * access/refresh tokens in the URL fragment. The code is valid for 60 seconds
 * and can be consumed exactly once, so the callback view must exchange it
 * immediately and clear the fragment first.
 */
export interface OAuthCodeExchangeResponse extends OAuthTokenResponse {
  provider?: string
  redirect?: string
}

export async function exchangeOAuthLoginCode(code: string): Promise<OAuthCodeExchangeResponse> {
  const { data } = await apiClient.post<OAuthCodeExchangeResponse>('/auth/oauth/exchange', { code })
  return data
}

export interface SubsiteOAuthTicketResponse {
  ticket: string
  subsite_domain: string
  callback_url: string
  redirect: string
  expires_in: number
}

/**
 * Issue a 30s single-use cross-domain login ticket on the main broker domain
 * after interactive login / 2FA completion so the browser can hand off cleanly
 * back to the originating active subsite custom domain.
 */
export async function issueSubsiteOAuthTicket(
  payload: { subsite_domain: string; redirect?: string },
  accessToken?: string
): Promise<SubsiteOAuthTicketResponse> {
  const { data } = await apiClient.post<SubsiteOAuthTicketResponse>(
    '/auth/subsite-ticket',
    payload,
    accessToken ? { headers: { Authorization: `Bearer ${accessToken}` } } : undefined
  )
  return data
}

export interface SubsiteExchangeResponse extends AuthResponse {
  redirect?: string
  provider?: string
  session_managed?: boolean
}

/**
 * Exchange a single-use short-lived subsite broker ticket for a full subsite auth session.
 */
export async function exchangeSubsiteTicket(ticket: string): Promise<SubsiteExchangeResponse> {
  const { data } = await apiClient.post<SubsiteExchangeResponse>('/auth/handoff-exchange', { ticket })
  if (data?.access_token) {
    persistAuthData(data)
  }
  return data
}

/**
 * Check if user is authenticated
 * @returns True if user has valid token
 */
export function isAuthenticated(): boolean {
  return getAuthToken() !== null
}

/**
 * Get public settings (no auth required)
 * @returns Public settings including registration and Turnstile config
 */
export async function getPublicSettings(): Promise<PublicSettings> {
  const { data } = await apiClient.get<PublicSettings>('/settings/public')
  return data
}

export type WeChatOAuthMode = 'open' | 'mp'
export type WeChatOAuthUnavailableReason =
  | 'not_configured'
  | 'capability_unknown'
  | 'external_browser_required'
  | 'wechat_browser_required'
  | 'native_app_required'

export interface ResolvedWeChatOAuthStart {
  mode: WeChatOAuthMode | null
  openEnabled: boolean
  mpEnabled: boolean
  mobileEnabled: boolean
  isWeChatBrowser: boolean
  unavailableReason: WeChatOAuthUnavailableReason | null
}

export type WeChatOAuthPublicSettings = {
  wechat_oauth_enabled?: boolean
  wechat_oauth_open_enabled?: boolean
  wechat_oauth_mp_enabled?: boolean
  wechat_oauth_mobile_enabled?: boolean
}

export function isWeChatWebOAuthEnabled(
  settings: WeChatOAuthPublicSettings | null | undefined,
): boolean {
  const legacyEnabled = settings?.wechat_oauth_enabled ?? false
  const hasExplicitCapabilities =
    typeof settings?.wechat_oauth_open_enabled === 'boolean' ||
    typeof settings?.wechat_oauth_mp_enabled === 'boolean'

  if (!hasExplicitCapabilities) {
    return legacyEnabled
  }

  return settings?.wechat_oauth_open_enabled === true || settings?.wechat_oauth_mp_enabled === true
}

export function hasExplicitWeChatOAuthCapabilities(
  settings: WeChatOAuthPublicSettings | null | undefined,
): settings is WeChatOAuthPublicSettings & {
  wechat_oauth_open_enabled: boolean
  wechat_oauth_mp_enabled: boolean
} {
  return typeof settings?.wechat_oauth_open_enabled === 'boolean'
    && typeof settings?.wechat_oauth_mp_enabled === 'boolean'
}

export function resolveWeChatOAuthStart(
  settings: WeChatOAuthPublicSettings | null | undefined,
  userAgent?: string
): ResolvedWeChatOAuthStart {
  const normalizedUserAgent = (userAgent
    ?? (typeof navigator !== 'undefined' ? navigator.userAgent : '')
    ?? '').trim()
  const isWeChatBrowser = /MicroMessenger/i.test(normalizedUserAgent)
  const legacyEnabled = settings?.wechat_oauth_enabled ?? false
  const openEnabled = typeof settings?.wechat_oauth_open_enabled === 'boolean'
    ? settings.wechat_oauth_open_enabled
    : legacyEnabled
  const mpEnabled = typeof settings?.wechat_oauth_mp_enabled === 'boolean'
    ? settings.wechat_oauth_mp_enabled
    : legacyEnabled
  const mobileEnabled = typeof settings?.wechat_oauth_mobile_enabled === 'boolean'
    ? settings.wechat_oauth_mobile_enabled
    : false

  if (isWeChatBrowser) {
    if (mpEnabled) {
      return { mode: 'mp', openEnabled, mpEnabled, mobileEnabled, isWeChatBrowser, unavailableReason: null }
    }
    if (openEnabled) {
      return { mode: null, openEnabled, mpEnabled, mobileEnabled, isWeChatBrowser, unavailableReason: 'external_browser_required' }
    }
    return { mode: null, openEnabled, mpEnabled, mobileEnabled, isWeChatBrowser, unavailableReason: 'not_configured' }
  }

  if (openEnabled) {
    return { mode: 'open', openEnabled, mpEnabled, mobileEnabled, isWeChatBrowser, unavailableReason: null }
  }
  if (mpEnabled) {
    return { mode: null, openEnabled, mpEnabled, mobileEnabled, isWeChatBrowser, unavailableReason: 'wechat_browser_required' }
  }
  return { mode: null, openEnabled, mpEnabled, mobileEnabled, isWeChatBrowser, unavailableReason: 'not_configured' }
}

export function resolveWeChatOAuthStartStrict(
  settings: WeChatOAuthPublicSettings | null | undefined,
  userAgent?: string,
): ResolvedWeChatOAuthStart {
  const normalizedUserAgent = (userAgent
    ?? (typeof navigator !== 'undefined' ? navigator.userAgent : '')
    ?? '').trim()
  const isWeChatBrowser = /MicroMessenger/i.test(normalizedUserAgent)

  if (!hasExplicitWeChatOAuthCapabilities(settings)) {
    return {
      mode: null,
      openEnabled: false,
      mpEnabled: false,
      mobileEnabled: false,
      isWeChatBrowser,
      unavailableReason: 'capability_unknown',
    }
  }

  return resolveWeChatOAuthStart(settings, normalizedUserAgent)
}

/**
 * Send verification code to email
 * @param request - Email and optional Turnstile token
 * @returns Response with countdown seconds
 */
export async function sendVerifyCode(
  request: SendVerifyCodeRequest
): Promise<SendVerifyCodeResponse> {
  const { data } = await apiClient.post<SendVerifyCodeResponse>('/auth/send-verify-code', request)
  return data
}

export async function sendPendingOAuthVerifyCode(
  request: SendVerifyCodeRequest
): Promise<PendingOAuthSendVerifyCodeResponse> {
  const { data } = await apiClient.post<PendingOAuthSendVerifyCodeResponse>(
    '/auth/oauth/pending/send-verify-code',
    request
  )
  return data
}

/**
 * Validate promo code response
 */
export interface ValidatePromoCodeResponse {
  valid: boolean
  bonus_amount?: number
  error_code?: string
  message?: string
}

/**
 * Validate promo code (public endpoint, no auth required)
 * @param code - Promo code to validate
 * @returns Validation result with bonus amount if valid
 */
export async function validatePromoCode(code: string): Promise<ValidatePromoCodeResponse> {
  const { data } = await apiClient.post<ValidatePromoCodeResponse>('/auth/validate-promo-code', { code })
  return data
}

/**
 * Validate invitation code response
 */
export interface ValidateInvitationCodeResponse {
  valid: boolean
  error_code?: string
}

/**
 * Validate invitation code (public endpoint, no auth required)
 * @param code - Invitation code to validate
 * @returns Validation result
 */
export async function validateInvitationCode(code: string): Promise<ValidateInvitationCodeResponse> {
  const { data } = await apiClient.post<ValidateInvitationCodeResponse>('/auth/validate-invitation-code', { code })
  return data
}

/**
 * Forgot password request
 */
export interface ForgotPasswordRequest {
  email: string
  turnstile_token?: string
  tencent_captcha_ticket?: string
  tencent_captcha_randstr?: string
}

/**
 * Forgot password response
 */
export interface ForgotPasswordResponse {
  message: string
}

/**
 * Request password reset link
 * @param request - Email and optional Turnstile token
 * @returns Response with message
 */
export async function forgotPassword(request: ForgotPasswordRequest): Promise<ForgotPasswordResponse> {
  const { data } = await apiClient.post<ForgotPasswordResponse>('/auth/forgot-password', request)
  return data
}

/**
 * Reset password request
 */
export interface ResetPasswordRequest {
  email: string
  token: string
  new_password: string
}

/**
 * Reset password response
 */
export interface ResetPasswordResponse {
  message: string
}

/**
 * Reset password with token
 * @param request - Email, token, and new password
 * @returns Response with message
 */
export async function resetPassword(request: ResetPasswordRequest): Promise<ResetPasswordResponse> {
  const { data } = await apiClient.post<ResetPasswordResponse>('/auth/reset-password', request)
  return data
}

/**
 * Complete LinuxDo OAuth registration by supplying an invitation code
 * @param invitationCode - Invitation code entered by the user
 * @returns Token pair on success
 */
export async function completeLinuxDoOAuthRegistration(
  invitationCode: string,
  decision?: OAuthAdoptionDecision,
  affiliateCode?: string
): Promise<OAuthTokenResponse> {
  return createPendingLinuxDoOAuthAccount(invitationCode, decision, affiliateCode)
}

/**
 * Complete OIDC OAuth registration by supplying an invitation code
 * @param invitationCode - Invitation code entered by the user
 * @returns Token pair on success
 */
export async function completeOIDCOAuthRegistration(
  invitationCode: string,
  decision?: OAuthAdoptionDecision,
  affiliateCode?: string
): Promise<OAuthTokenResponse> {
  return createPendingOIDCOAuthAccount(invitationCode, decision, affiliateCode)
}

export async function completeWeChatOAuthRegistration(
  invitationCode: string,
  decision?: OAuthAdoptionDecision,
  affiliateCode?: string
): Promise<OAuthTokenResponse> {
  return createPendingWeChatOAuthAccount(invitationCode, decision, affiliateCode)
}

async function createPendingOAuthAccount(
  provider: 'linuxdo' | 'oidc' | 'wechat' | 'dingtalk',
  invitationCode: string,
  decision?: OAuthAdoptionDecision,
  affiliateCode?: string
): Promise<PendingOAuthCreateAccountResponse> {
  const normalizedAffiliateCode = affiliateCode?.trim()
  const { data } = await apiClient.post<PendingOAuthCreateAccountResponse>(
    `/auth/oauth/${provider}/complete-registration`,
    {
      invitation_code: invitationCode,
      ...(normalizedAffiliateCode ? { aff_code: normalizedAffiliateCode } : {}),
      ...serializeOAuthAdoptionDecision(decision)
    }
  )
  return data
}

export async function createPendingLinuxDoOAuthAccount(
  invitationCode: string,
  decision?: OAuthAdoptionDecision,
  affiliateCode?: string
): Promise<PendingOAuthCreateAccountResponse> {
  return createPendingOAuthAccount('linuxdo', invitationCode, decision, affiliateCode)
}

export async function createPendingOIDCOAuthAccount(
  invitationCode: string,
  decision?: OAuthAdoptionDecision,
  affiliateCode?: string
): Promise<PendingOAuthCreateAccountResponse> {
  return createPendingOAuthAccount('oidc', invitationCode, decision, affiliateCode)
}

export async function createPendingWeChatOAuthAccount(
  invitationCode: string,
  decision?: OAuthAdoptionDecision,
  affiliateCode?: string
): Promise<PendingOAuthCreateAccountResponse> {
  return createPendingOAuthAccount('wechat', invitationCode, decision, affiliateCode)
}

export async function createPendingDingTalkOAuthAccount(
  invitationCode: string,
  decision?: OAuthAdoptionDecision,
  affiliateCode?: string
): Promise<PendingOAuthCreateAccountResponse> {
  return createPendingOAuthAccount('dingtalk', invitationCode, decision, affiliateCode)
}

export async function completePendingOAuthBindLogin(
  decision?: OAuthAdoptionDecision
): Promise<PendingOAuthBindLoginResponse> {
  const { data } = await apiClient.post<PendingOAuthBindLoginResponse>(
    '/auth/oauth/pending/exchange',
    serializeOAuthAdoptionDecision(decision)
  )
  return data
}

export async function exchangePendingOAuthCompletion(
  decision?: OAuthAdoptionDecision
): Promise<PendingOAuthExchangeResponse> {
  return completePendingOAuthBindLogin(decision)
}

export const authAPI = {
  login,
  login2FA,
  login2FAPasskeyFinish,
  isTotp2FARequired,
  register,
  getCurrentUser,
  getBffAuthSession,
  logout,
  isAuthenticated,
  setAuthToken,
  setRefreshToken,
  setTokenExpiresAt,
  getAuthToken,
  getRefreshToken,
  getTokenExpiresAt,
  clearAuthToken,
  getPublicSettings,
  sendVerifyCode,
  sendPendingOAuthVerifyCode,
  validatePromoCode,
  validateInvitationCode,
  forgotPassword,
  resetPassword,
  refreshToken,
  revokeAllSessions,
  exchangeOAuthLoginCode,
  issueSubsiteOAuthTicket,
  exchangeSubsiteTicket,
  getPendingOAuthBindLoginKind,
  isPendingOAuthCreateAccountRequired,
  hasPendingOAuthSuggestedProfile,
  completePendingOAuthBindLogin,
  createPendingLinuxDoOAuthAccount,
  createPendingOIDCOAuthAccount,
  createPendingWeChatOAuthAccount,
  exchangePendingOAuthCompletion,
  completeLinuxDoOAuthRegistration,
  completeOIDCOAuthRegistration,
  completeWeChatOAuthRegistration,
  createPendingDingTalkOAuthAccount
}

export default authAPI
