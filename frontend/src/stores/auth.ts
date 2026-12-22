/**
 * Authentication Store
 * Manages user authentication state, login/logout, token refresh, and token persistence
 */

import { defineStore, getActivePinia } from 'pinia'
import { ref, computed, readonly, getCurrentScope, onScopeDispose, watch } from 'vue'
import { getAppRuntimeContext } from '@runtime/context'
import { authAPI, isTotp2FARequired, type LoginResponse } from '@/api/auth'
import { passkeyAPI } from '@/api/passkey'
import { clearUserDialogDrafts, setDialogDraftUserIdResolver } from '@/composables/useDialogDraft'
import { resetKeyRotationGate } from '@/composables/useKeyRotationGate'
import { clearStepUpSkip } from '@/composables/useStepUpSkip'
import { resetTodaySpendCache } from '@/composables/useTodaySpendSummary'
import { resetRouteDataPrefetchCooldowns } from '@/router/routePrefetchRegistry'
import { useEphemeralKeyStore } from '@/stores/ephemeralKeys'
import { hasSubsiteHandoffTarget } from '@/utils/oauthCallback'
import { isTenantIsolatedUser } from '@/utils/tenantProfile'
import { clearViewCache, setViewCacheScope } from '@/utils/viewCache'
import type {
  User,
  LoginRequest,
  RegisterRequest,
  AuthResponse,
  ActionCaptchaRequestProof
} from '@/types'

const AUTH_TOKEN_KEY = 'auth_token'
const AUTH_USER_KEY = 'auth_user'
const REFRESH_TOKEN_KEY = 'refresh_token'
const TOKEN_EXPIRES_AT_KEY = 'token_expires_at' // 存储过期时间戳而非有效期
const PENDING_AUTH_SESSION_KEY = 'pending_auth_session'
// Background refresh of the signed-in user (balance): one request at a random moment 1-10 minutes after
// the previous one, so open tabs do not hit /auth/me in lockstep. Coming back to the page refreshes at once
// (see refreshOnReturn), so the number is current whenever someone is actually looking at it.
const AUTO_REFRESH_MIN_DELAY = 60 * 1000
const AUTO_REFRESH_MAX_DELAY = 10 * 60 * 1000
// Every localStorage key that carries auth / OAuth state. Sign-out sweeps all of
// them (plus the auth_* / oauth_* prefixes) so a shared browser never inherits a
// half-authenticated state from the previous session.
const AUTH_STORAGE_KEY_PREFIXES = ['auth_', 'oauth_', 'subsite_']
const AUTH_SESSION_STORAGE_KEYS = ['email_oauth_pending_provider', 'auth_expired', 'register_data']
// /auth/me is the busiest API call in the app (about a quarter of API traffic),
// and several views call refreshUser() on mount. One backend answer may be
// reused for this long; callers that just changed money pass force.
const AUTH_REFRESH_MIN_INTERVAL = 5 * 1000
const TOKEN_REFRESH_BUFFER = 120 * 1000 // 120 seconds before expiry to refresh token

type PendingAuthTokenField = 'pending_auth_token' | 'pending_oauth_token'

interface PendingAuthSessionSummary {
  token: string
  token_field: PendingAuthTokenField
  provider: string
  redirect?: string
  adoption_required?: boolean
  suggested_display_name?: string
  suggested_avatar_url?: string
}

function normalizePendingAuthTokenField(value: unknown): PendingAuthTokenField {
  return value === 'pending_oauth_token' ? 'pending_oauth_token' : 'pending_auth_token'
}

function getPersistedPendingAuthSession(): PendingAuthSessionSummary | null {
  if (typeof localStorage === 'undefined') return null
  const raw = localStorage.getItem(PENDING_AUTH_SESSION_KEY)
  if (!raw) {
    return null
  }

  try {
    const parsed = JSON.parse(raw) as Partial<PendingAuthSessionSummary> | null
    const provider = typeof parsed?.provider === 'string' ? parsed.provider.trim() : ''
    if (!provider) {
      localStorage.removeItem(PENDING_AUTH_SESSION_KEY)
      return null
    }
    return {
      token: typeof parsed?.token === 'string' ? parsed.token : '',
      token_field: normalizePendingAuthTokenField(parsed?.token_field),
      provider,
      redirect: typeof parsed?.redirect === 'string' ? parsed.redirect : undefined,
      adoption_required: typeof parsed?.adoption_required === 'boolean' ? parsed.adoption_required : undefined,
      suggested_display_name: typeof parsed?.suggested_display_name === 'string' ? parsed.suggested_display_name : undefined,
      suggested_avatar_url: typeof parsed?.suggested_avatar_url === 'string' ? parsed.suggested_avatar_url : undefined
    }
  } catch {
    localStorage.removeItem(PENDING_AUTH_SESSION_KEY)
    return null
  }
}

function persistPendingAuthSession(session: PendingAuthSessionSummary): void {
  localStorage.setItem(PENDING_AUTH_SESSION_KEY, JSON.stringify(session))
}

function clearPendingAuthSessionStorage(): void {
  if (typeof localStorage === 'undefined') return
  localStorage.removeItem(PENDING_AUTH_SESSION_KEY)
}

/**
 * Remove every persisted auth artefact (tokens, user snapshot, pending OAuth
 * session, affiliate/oauth markers) and the corresponding sessionStorage keys.
 * `preservePendingAuthSession` keeps the pending OAuth session alive, which is
 * needed when a login attempt fails but the OAuth flow should continue.
 */
function clearPersistedAuthStorage(options?: { preservePendingAuthSession?: boolean }): void {
  const preservePending = options?.preservePendingAuthSession === true
  if (typeof localStorage !== 'undefined') {
    const keysToRemove: string[] = []
    for (let i = 0; i < localStorage.length; i += 1) {
      const key = localStorage.key(i)
      if (!key) continue
      if (preservePending && key === PENDING_AUTH_SESSION_KEY) continue
      if (AUTH_STORAGE_KEY_PREFIXES.some((prefix) => key.startsWith(prefix))) {
        keysToRemove.push(key)
      }
    }
    keysToRemove.forEach((key) => localStorage.removeItem(key))
    ;['auth_token', 'auth_user', 'refresh_token', 'token_expires_at'].forEach((key) =>
      localStorage.removeItem(key)
    )
    if (!preservePending) {
      localStorage.removeItem(PENDING_AUTH_SESSION_KEY)
      localStorage.removeItem('affiliate_referral_code')
    }
  }
  if (typeof sessionStorage !== 'undefined') {
    AUTH_SESSION_STORAGE_KEYS.forEach((key) => sessionStorage.removeItem(key))
  }
}

export const useAuthStore = defineStore('auth', () => {
  // ==================== State ====================

  const user = ref<User | null>(null)
  const token = ref<string | null>(null)
  // Public authentication marker only. Session credentials stay inside Nitro.
  const cookieSession = ref(false)
  const refreshTokenValue = ref<string | null>(null)
  const tokenExpiresAt = ref<number | null>(null) // 过期时间戳（毫秒）
  const runMode = ref<'standard' | 'simple'>('standard')
  const pendingAuthSession = ref<PendingAuthSessionSummary | null>(null)
  let autoRefreshTimeoutId: ReturnType<typeof setTimeout> | null = null
  let autoRefreshActive = false
  // What the header's balance chip shows: a request in flight, or the last one failed (the number may be
  // stale), otherwise fresh. Set only where a request is really sent, so a reused answer never flashes.
  const userRefreshing = ref(false)
  const userRefreshFailed = ref(false)
  // Monotonic tick incremented only when refreshUser() finishes a real server fetch
  // (not when returning from the 5s reuse window), paired with whether any wallet field changed.
  const userSyncSeq = ref(0)
  // Opaque invalidation signal for component-local state, never a credential.
  const accountDataEpoch = ref(0)
  const signingOut = ref(false)
  const lastUserSyncWalletChanged = ref(false)
  let lastRefreshAt = 0
  let inflightRefresh: Promise<User> | null = null
  let inflightRefreshForced = false
  let refreshGeneration = 0
  let sessionGeneration = 0
  let scopeDisposed = false
  let tokenRefreshTimeoutId: ReturnType<typeof setTimeout> | null = null

  // Dialog drafts are keyed by user id so one account never reads another's half-typed
  // form. The composable cannot import this store (that would drag the API client into
  // every dialog spec), so the resolver is pushed into it here instead.
  setDialogDraftUserIdResolver(() => user.value?.id ?? null)

  function computeViewCacheScope(currentUser: User | null): string {
    if (!currentUser || typeof currentUser !== 'object' || currentUser.id == null) return ''
    const origin = typeof window !== 'undefined' && window.location ? window.location.origin : 'ssr'
    const tenantState = isTenantIsolatedUser(currentUser) ? 't1' : 't0'
    const siteId = currentUser.subsite_id ?? 0
    const revision = currentUser.tenant_profile?.profile_revision?.trim() || ''
    return `${currentUser.id}:${currentUser.role ?? 'user'}:${origin}:${tenantState}:${siteId}:${revision}`
  }

  function clearLoadedStore(id: string): void {
    // Clear any already-instantiated Pinia store without statically importing it
    // into public boot / creating circular dependencies.
    const pinia = getActivePinia() as unknown as
      | { _s?: Map<string, { clear?: () => void }> }
      | undefined
    const store = pinia?._s?.get(id)
    if (typeof store?.clear === 'function') {
      store.clear()
    }
  }

  function clearLoadedTeamsStore(): void {
    clearLoadedStore('teams')
    if (typeof localStorage !== 'undefined') {
      try {
        localStorage.removeItem('app.active_team_id')
      } catch {
        // Ignore storage errors in restricted browsing modes
      }
    }
  }

  // A scope transition already invalidates viewCache via setViewCacheScope.
  // Explicit session replacement also clears it when the user has not changed.
  function clearAccountData(): void {
    // A key-rotation block belongs to one account; never carry it to the next user.
    resetKeyRotationGate()
    clearStepUpSkip()
    useEphemeralKeyStore().clear()
    resetTodaySpendCache()
    clearLoadedTeamsStore()
    clearLoadedStore('payment')
    resetRouteDataPrefetchCooldowns()
    accountDataEpoch.value += 1
  }

  /**
   * Merge a partial profile update (PUT /user, notify-email toggles, identity bind/unbind)
   * onto `user.value` while preserving `/auth/me`-only fields such as tenant scope,
   * subsite ownership, and wallet balances. Rejects stale responses from an earlier
   * session epoch or another user.
   */
  function mergeProfileUser(
    updated: Partial<User>,
    expectedUserId: number,
    expectedEpoch: number,
  ): boolean {
    const current = user.value
    if (!current || current.id !== expectedUserId || accountDataEpoch.value !== expectedEpoch) {
      return false
    }
    if (updated.id !== undefined && updated.id !== expectedUserId) {
      return false
    }

    const definedPatch: Record<string, unknown> = {}
    for (const [key, value] of Object.entries(updated)) {
      if (value !== undefined) {
        definedPatch[key] = value
      }
    }

    const merged: User = {
      ...current,
      ...(definedPatch as Partial<User>),
    }
    user.value = merged
    if (token.value && !cookieSession.value && typeof localStorage !== 'undefined') {
      try {
        localStorage.setItem(AUTH_USER_KEY, JSON.stringify(merged))
      } catch {
        // Ignore storage errors in restricted browsing modes
      }
    }
    return true
  }

  function syncViewCacheScope(currentUser: User | null): void {
    const scope = computeViewCacheScope(currentUser)
    setViewCacheScope(scope)
    if (!scope) {
      clearViewCache()
    }
  }

  // A regular profile refresh keeps warm data; a change of identity does not.
  watch(
    () => computeViewCacheScope(user.value),
    (nextScope, prevScope) => {
      setViewCacheScope(nextScope)
      // Only bump sessionGeneration when the user ID itself changes; same-user
      // profile_revision/role/tenant updates must not kill the scheduled token refresh timer.
      if (prevScope && nextScope && prevScope.split(':')[0] !== nextScope.split(':')[0]) {
        sessionGeneration += 1
      }
      if (!nextScope || (prevScope && nextScope !== prevScope)) {
        clearAccountData()
      }
      if (!nextScope) {
        clearViewCache()
      }
    },
    { flush: 'sync' }
  )

  // ==================== Computed ====================

  const isAuthenticated = computed(() => {
    return (!!token.value || cookieSession.value) && !!user.value
  })

  const isAdmin = computed(() => {
    return user.value?.role === 'admin'
  })

  const isAdminObserver = computed(() => isAdmin.value && user.value?.id !== 1)

  const isSubsiteUser = computed(() =>
    Boolean(
      user.value?.tenant_isolated ||
      user.value?.is_subsite_user ||
      (user.value?.subsite_id && user.value.subsite_id > 0)
    )
  )

  const ownsSubsite = computed(
    () => Boolean(user.value?.owns_subsite || (user.value?.owned_subsite_id && user.value.owned_subsite_id > 0))
  )

  const isSimpleMode = computed(() => runMode.value === 'simple')
  const hasPendingAuthSession = computed(() => pendingAuthSession.value !== null)
  const userSyncState = computed<'loading' | 'failed' | 'fresh'>(() =>
    userRefreshing.value ? 'loading' : userRefreshFailed.value ? 'failed' : 'fresh'
  )

  // ==================== Actions ====================

  /**
   * Initialize auth state from localStorage
   * Call this on app startup to restore session
   * Also starts auto-refresh and immediately fetches latest user data
   */
  function checkAuth(): void {
    if (getAppRuntimeContext()?.cookieSession) {
      if (user.value) syncViewCacheScope(user.value)
      if (cookieSession.value && typeof window !== 'undefined') startAutoRefresh()
      return
    }
    if (typeof localStorage === 'undefined') return
    const savedToken = localStorage.getItem(AUTH_TOKEN_KEY)
    const savedUser = localStorage.getItem(AUTH_USER_KEY)
    const savedRefreshToken = localStorage.getItem(REFRESH_TOKEN_KEY)
    const savedExpiresAt = localStorage.getItem(TOKEN_EXPIRES_AT_KEY)
    pendingAuthSession.value = getPersistedPendingAuthSession()

    if (savedToken && savedUser) {
      try {
        const parsedUser = JSON.parse(savedUser)
        signingOut.value = false
        stopTokenRefresh()
        sessionGeneration += 1
        token.value = savedToken
        user.value = parsedUser
        syncViewCacheScope(user.value)
        refreshTokenValue.value = savedRefreshToken
        tokenExpiresAt.value = savedExpiresAt ? parseInt(savedExpiresAt, 10) : null

        // Immediately refresh user data from backend (async, don't block)
        refreshUser().catch((error) => {
          console.error('Failed to refresh user on init:', error)
        })

        // Start auto-refresh interval for user data
        startAutoRefresh()

        // Start proactive token refresh if we have refresh token and expiry info
        // Note: use !== null to handle case when tokenExpiresAt.value is 0 (expired)
        if (savedRefreshToken && tokenExpiresAt.value !== null) {
          scheduleTokenRefreshAt(tokenExpiresAt.value)
        }
      } catch (error) {
        console.error('Failed to parse saved user data:', error)
        clearAuth({ preservePendingAuthSession: true })
      }
    }
  }

  /** A random delay in [1 min, 10 min]. */
  function nextAutoRefreshDelay(): number {
    return AUTO_REFRESH_MIN_DELAY + Math.floor(Math.random() * (AUTO_REFRESH_MAX_DELAY - AUTO_REFRESH_MIN_DELAY + 1))
  }

  /** (Re)start the countdown to the next background refresh; any earlier countdown is dropped. */
  function armAutoRefresh(): void {
    if (autoRefreshTimeoutId) clearTimeout(autoRefreshTimeoutId)
    autoRefreshTimeoutId = setTimeout(() => {
      autoRefreshTimeoutId = null
      // Keep the chain going first: a hidden tab or a failed request must not end the polling.
      armAutoRefresh()
      // A hidden tab has no one looking at the balance; refreshOnReturn catches up when it is shown again.
      if (typeof document !== 'undefined' && document.hidden) return
      if (token.value || cookieSession.value) {
        refreshUser().catch((error) => {
          console.error('Auto-refresh user failed:', error)
        })
      }
    }, nextAutoRefreshDelay())
  }

  /**
   * The user came back to the page (tab shown, window focused): refresh once so the balance is current.
   * refreshUser's own short reuse window collapses the burst of events one tab switch produces
   * (visibilitychange and focus fire together) into a single request.
   */
  function refreshOnReturn(): void {
    if (typeof document !== 'undefined' && document.visibilityState === 'hidden') return
    if (!token.value && !cookieSession.value) return
    refreshUser({ fresh: true }).catch((error) => {
      console.error('Refresh user on focus failed:', error)
    })
  }

  /**
   * Keep the signed-in user (balance) fresh: refresh when the user comes back to the page, and in the
   * background at a random moment 1-10 minutes after the last refresh.
   */
  function startAutoRefresh(): void {
    if (typeof window === 'undefined') return
    // Clear existing timer and listeners if any
    stopAutoRefresh()

    autoRefreshActive = true
    armAutoRefresh()
    window.addEventListener('focus', refreshOnReturn)
    document.addEventListener('visibilitychange', refreshOnReturn)
  }

  /**
   * Stop auto-refresh
   */
  function stopAutoRefresh(): void {
    autoRefreshActive = false
    if (autoRefreshTimeoutId) {
      clearTimeout(autoRefreshTimeoutId)
      autoRefreshTimeoutId = null
    }
    if (typeof window !== 'undefined') {
      window.removeEventListener('focus', refreshOnReturn)
      document.removeEventListener('visibilitychange', refreshOnReturn)
    }
  }
  // The listeners and refresh timers live outside component state: a disposed store
  // (hot reload, a test) must not leave listeners or proactive refresh timers behind.
  if (getCurrentScope()) {
    onScopeDispose(() => {
      scopeDisposed = true
      sessionGeneration += 1
      refreshGeneration += 1
      stopAutoRefresh()
      stopTokenRefresh()
    })
  }

  /**
   * Schedule proactive token refresh before expiry (based on expiry timestamp)
   * @param expiresAtMs - Token expiry timestamp in milliseconds
   */
  function scheduleTokenRefreshAt(expiresAtMs: number): void {
    // Clear any existing timeout
    if (tokenRefreshTimeoutId) {
      clearTimeout(tokenRefreshTimeoutId)
      tokenRefreshTimeoutId = null
    }

    if (scopeDisposed || signingOut.value || !refreshTokenValue.value) {
      return
    }

    // Calculate remaining time until refresh (buffer time before expiry)
    const now = Date.now()
    const refreshInMs = Math.max(0, expiresAtMs - now - TOKEN_REFRESH_BUFFER)

    if (refreshInMs <= 0) {
      // Token is about to expire or already expired, refresh immediately
      void performTokenRefresh()
      return
    }

    const scheduledGen = sessionGeneration
    tokenRefreshTimeoutId = setTimeout(() => {
      tokenRefreshTimeoutId = null
      if (scopeDisposed || signingOut.value || scheduledGen !== sessionGeneration || !refreshTokenValue.value) {
        return
      }
      void performTokenRefresh()
    }, refreshInMs)
  }

  /**
   * Schedule proactive token refresh before expiry (based on expires_in seconds)
   * @param expiresInSeconds - Token expiry time in seconds from now
   */
  function scheduleTokenRefresh(expiresInSeconds: number): void {
    if (scopeDisposed || signingOut.value || !refreshTokenValue.value) {
      return
    }
    const expiresAtMs = Date.now() + expiresInSeconds * 1000
    tokenExpiresAt.value = expiresAtMs
    if (typeof localStorage !== 'undefined') {
      localStorage.setItem(TOKEN_EXPIRES_AT_KEY, String(expiresAtMs))
    }
    scheduleTokenRefreshAt(expiresAtMs)
  }

  /**
   * Perform the actual token refresh
   */
  async function performTokenRefresh(): Promise<void> {
    if (scopeDisposed || signingOut.value || !refreshTokenValue.value) {
      return
    }

    const gen = sessionGeneration
    const expectedUserId = user.value?.id ?? null

    try {
      const response = await authAPI.refreshToken()

      // Guard every post-await write (including cross-tab peerResult adoption)
      // against scope disposal, logout, clearAuth, user switch, or session
      // replacement while the refresh request was in flight.
      if (
        scopeDisposed ||
        signingOut.value ||
        gen !== sessionGeneration ||
        !refreshTokenValue.value ||
        (expectedUserId !== null && user.value?.id !== expectedUserId)
      ) {
        return
      }

      // Also refuse to re-authenticate if another tab cleared or replaced localStorage
      // with a different user while our refresh / peerResult lookup was in flight.
      if (typeof localStorage !== 'undefined') {
        const storedRefresh = localStorage.getItem(REFRESH_TOKEN_KEY)
        if (!storedRefresh) {
          return
        }
        if (expectedUserId !== null) {
          const rawStoredUser = localStorage.getItem(AUTH_USER_KEY)
          if (rawStoredUser) {
            try {
              const parsed = JSON.parse(rawStoredUser) as { id?: unknown }
              if (Number(parsed?.id) !== expectedUserId) {
                return
              }
            } catch {
              return
            }
          }
        }
      }

      // Update state
      token.value = response.access_token
      refreshTokenValue.value = response.refresh_token

      // Schedule next refresh (this also updates tokenExpiresAt and localStorage)
      scheduleTokenRefresh(response.expires_in)
    } catch (error) {
      if (scopeDisposed || signingOut.value || gen !== sessionGeneration) {
        return
      }
      console.error('Token refresh failed:', error)
      // Don't clear auth here - the interceptor will handle 401 errors
    }
  }

  /**
   * Stop token refresh timeout
   */
  function stopTokenRefresh(): void {
    if (tokenRefreshTimeoutId) {
      clearTimeout(tokenRefreshTimeoutId)
      tokenRefreshTimeoutId = null
    }
  }

  /**
   * User login
   * @param credentials - Login credentials (email and password)
   * @returns Promise resolving to the login response (may require 2FA)
   * @throws Error if login fails
   */
  async function login(credentials: LoginRequest): Promise<LoginResponse> {
    try {
      const response = await authAPI.login(credentials)

      // If 2FA is required, return the response without setting auth state
      if (isTotp2FARequired(response)) {
        return response
      }

      // Set auth state from the response
      setAuthFromResponse(response)

      return response
    } catch (error) {
      // Clear any partial state on error
      clearAuth({ preservePendingAuthSession: pendingAuthSession.value !== null })
      throw error
    }
  }

  /**
   * Complete login with 2FA code
   * @param tempToken - Temporary token from initial login
   * @param totpCode - 6-digit TOTP code
   * @param email - Email of the account (unified two-step login protocol)
   * @param password - Password of the account, re-checked server-side in step 2
   * @returns Promise resolving to the authenticated user
   * @throws Error if 2FA verification fails
   */
  async function login2FA(
    tempToken: string,
    totpCode: string,
    email?: string,
    password?: string,
    options?: { skipPersist?: boolean }
  ): Promise<LoginResponse> {
    try {
      const payload = {
        temp_token: tempToken,
        totp_code: totpCode,
        ...(email ? { email } : {}),
        ...(password ? { password } : {})
      }
      const response =
        options !== undefined
          ? await authAPI.login2FA(payload, options)
          : await authAPI.login2FA(payload)
      // 双因子：TOTP 通过后若还要求 Passkey，服务端继续返回挑战、不签发令牌。
      if (isTotp2FARequired(response)) {
        return response
      }
      if (!options?.skipPersist && !hasSubsiteHandoffTarget(response)) {
        setAuthFromResponse(response)
      }
      return response
    } catch (error) {
      clearAuth({ preservePendingAuthSession: pendingAuthSession.value !== null })
      throw error
    }
  }

  /**
   * 双因子登录第二步（Passkey 因子）：账号同时绑定 TOTP+Passkey 时，
   * TOTP 通过后由本方法完成 Passkey assertion，服务端签发令牌。
   */
  async function login2FAPasskeyFinish(
    tempToken: string,
    passkeySessionToken: string,
    credential: Record<string, unknown>,
    options?: { skipPersist?: boolean }
  ): Promise<User> {
    try {
      const payload = {
        temp_token: tempToken,
        session_token: passkeySessionToken,
        credential
      }
      const response =
        options !== undefined
          ? await authAPI.login2FAPasskeyFinish(payload, options)
          : await authAPI.login2FAPasskeyFinish(payload)
      if (!options?.skipPersist && !hasSubsiteHandoffTarget(response)) {
        setAuthFromResponse(response)
      }
      return user.value ?? response.user
    } catch (error) {
      clearAuth({ preservePendingAuthSession: pendingAuthSession.value !== null })
      throw error
    }
  }

  async function loginWithPasskey(proof?: ActionCaptchaRequestProof): Promise<User> {
    try {
      const response = await passkeyAPI.login(proof)
      setAuthFromResponse(response)
      return user.value!
    } catch (error) {
      clearAuth({ preservePendingAuthSession: pendingAuthSession.value !== null })
      throw error
    }
  }

  function resetSessionRefreshState(): number {
    lastRefreshAt = 0
    inflightRefresh = null
    inflightRefreshForced = false
    userRefreshing.value = false
    userRefreshFailed.value = false
    lastUserSyncWalletChanged.value = false
    refreshGeneration += 1
    sessionGeneration += 1
    return sessionGeneration
  }

  function hasUserWalletChanged(prev: User | null, next: User): boolean {
    if (!prev || prev.id !== next.id) return false
    return (
      Number(prev.balance ?? 0) !== Number(next.balance ?? 0) ||
      Number(prev.frozen_balance ?? 0) !== Number(next.frozen_balance ?? 0) ||
      Number(prev.bonus_balance ?? 0) !== Number(next.bonus_balance ?? 0) ||
      Number(prev.subsite_bonus_balance ?? 0) !== Number(next.subsite_bonus_balance ?? 0)
    )
  }

  /**
   * Set auth state from an AuthResponse
   * Internal helper function
   */
  function setAuthFromResponse(response: AuthResponse): void {
    signingOut.value = false
    // Clear in-memory key plaintexts, today-spend cache, and view SWR cache before
    // adopting a fresh session payload (including the cookieSession early return below).
    clearAccountData()
    clearViewCache()
    stopTokenRefresh()
    // A fresh login payload is authoritative; never answer from a window that
    // belonged to the previous session.
    resetSessionRefreshState()
    if (getAppRuntimeContext()?.cookieSession) {
      cookieSession.value = true
      token.value = null
      refreshTokenValue.value = null
      tokenExpiresAt.value = null
      if (response.user.run_mode) runMode.value = response.user.run_mode
      user.value = response.user
      syncViewCacheScope(user.value)
      clearPendingAuthSession()
      startAutoRefresh()
      return
    }
    // Store token and user
    token.value = response.access_token

    // Store refresh token if present
    if (response.refresh_token) {
      refreshTokenValue.value = response.refresh_token
      localStorage.setItem(REFRESH_TOKEN_KEY, response.refresh_token)
    }

    // Extract run_mode if present
    if (response.user.run_mode) {
      runMode.value = response.user.run_mode
    }
    const { run_mode: _run_mode, ...userData } = response.user
    user.value = userData
    syncViewCacheScope(user.value)

    // Persist to localStorage
    localStorage.setItem(AUTH_TOKEN_KEY, response.access_token)
    localStorage.setItem(AUTH_USER_KEY, JSON.stringify(userData))
    clearPendingAuthSession()

    // Start auto-refresh interval for user data
    startAutoRefresh()

    // Start proactive token refresh if we have refresh token and expiry info
    // scheduleTokenRefresh will also store the expiry timestamp
    if (response.refresh_token && response.expires_in) {
      scheduleTokenRefresh(response.expires_in)
    }
  }

  /**
   * User registration
   * @param userData - Registration data (username, email, password)
   * @returns Promise resolving to the newly registered and authenticated user
   * @throws Error if registration fails
   */
  async function register(userData: RegisterRequest): Promise<User> {
    try {
      const response = await authAPI.register(userData)

      // Use the common helper to set auth state
      setAuthFromResponse(response)

      return user.value!
    } catch (error) {
      // Clear any partial state on error
      clearAuth({ preservePendingAuthSession: pendingAuthSession.value !== null })
      throw error
    }
  }

  /**
   * 直接设置 token（用于 OAuth/SSO 回调），并加载当前用户信息。
   * 会自动读取 localStorage 中已设置的 refresh_token 和 token_expires_in
   * @param newToken - 后端签发的 JWT access token
   */
  async function setToken(newToken: string): Promise<User> {
    if (getAppRuntimeContext()?.cookieSession) return adoptCookieSession()
    signingOut.value = false
    clearAccountData()
    setViewCacheScope('')
    clearViewCache()

    // Clear any previous state first (avoid mixing sessions)
    // Note: Don't clear localStorage here as OAuth callback may have set refresh_token
    stopAutoRefresh()
    stopTokenRefresh()
    const adoptionGen = resetSessionRefreshState()
    token.value = null
    cookieSession.value = false
    user.value = null

    token.value = newToken
    localStorage.setItem(AUTH_TOKEN_KEY, newToken)

    // Read refresh token and expires_at from localStorage if set by OAuth callback
    const savedRefreshToken = localStorage.getItem(REFRESH_TOKEN_KEY)
    const savedExpiresAt = localStorage.getItem(TOKEN_EXPIRES_AT_KEY)

    if (savedRefreshToken) {
      refreshTokenValue.value = savedRefreshToken
    }
    if (savedExpiresAt) {
      tokenExpiresAt.value = parseInt(savedExpiresAt, 10)
    }

    try {
      const userData = await refreshUser({ force: true, bypassInflight: true })
      if (adoptionGen !== sessionGeneration) {
        return user.value ?? userData
      }
      startAutoRefresh()

      // Start proactive token refresh if we have refresh token and expiry info
      // Note: use !== null to handle case when tokenExpiresAt.value is 0 (expired)
      if (savedRefreshToken && tokenExpiresAt.value !== null) {
        scheduleTokenRefreshAt(tokenExpiresAt.value)
      }

      clearPendingAuthSession()
      return userData
    } catch (error) {
      if (adoptionGen === sessionGeneration) {
        clearAuth({ preservePendingAuthSession: pendingAuthSession.value !== null })
      }
      throw error
    }
  }

  async function adoptCookieSession(): Promise<User> {
    signingOut.value = false
    clearAccountData()
    setViewCacheScope('')
    clearViewCache()
    stopAutoRefresh()
    stopTokenRefresh()
    const adoptionGen = resetSessionRefreshState()
    token.value = null
    cookieSession.value = true
    refreshTokenValue.value = null
    tokenExpiresAt.value = null
    user.value = null
    if (typeof localStorage !== 'undefined') {
      localStorage.removeItem(AUTH_TOKEN_KEY)
      localStorage.removeItem(REFRESH_TOKEN_KEY)
      localStorage.removeItem(TOKEN_EXPIRES_AT_KEY)
    }
    try {
      const probe = await authAPI.getBffAuthSession()
      if (adoptionGen !== sessionGeneration) {
        if (user.value) return user.value
        throw new Error('Session adoption superseded')
      }
      if (!probe.data.authenticated || !probe.data.session_managed) {
        throw new Error('OAuth session was not established by the server')
      }
      const userData = await refreshUser({ force: true, bypassInflight: true })
      if (adoptionGen !== sessionGeneration) {
        return user.value ?? userData
      }
      clearPendingAuthSession()
      startAutoRefresh()
      return userData
    } catch (error) {
      if (adoptionGen === sessionGeneration) {
        clearAuth({ preservePendingAuthSession: pendingAuthSession.value !== null })
      }
      throw error
    }
  }

  function setPendingAuthSession(session: PendingAuthSessionSummary | null): void {
    pendingAuthSession.value = session

    if (session) {
      persistPendingAuthSession(session)
      return
    }

    clearPendingAuthSessionStorage()
  }

  function clearPendingAuthSession(): void {
    setPendingAuthSession(null)
  }

  /**
   * User logout.
   *
   * Default: revoke every session of this account before clearing the local
   * state. That is the only way a leaked/planted refresh token (for example
   * from an XSS that ran once) stops working immediately instead of surviving
   * the sign-out on another device. The per-session logout endpoint is still
   * called afterwards to clear server-side OAuth / crypto-grant state.
   */
  async function logout(options?: { revokeAllDevices?: boolean }): Promise<void> {
    // Clear local account data before waiting for remote revocation. Keep
    // the session itself intact until the existing sign-out flow finishes.
    signingOut.value = true
    sessionGeneration += 1
    const logoutGen = sessionGeneration
    refreshGeneration += 1
    const signingOutUserId = user.value?.id ?? null
    try {
      stopAutoRefresh()
      stopTokenRefresh()
      clearAccountData()
      clearViewCache()
      const revokeAllDevices = options?.revokeAllDevices !== false
      if (revokeAllDevices) {
        try {
          // Server-side this also records an access-token revocation cutoff, so the
          // current JWT stops working before it expires (60 minutes by default).
          await authAPI.revokeAllSessions()
        } catch (err) {
          // 撤销全部会话失败（网络/5xx/未登录）不应阻止本地登出。
          console.warn('Revoke-all-sessions failed, continuing local sign-out', err)
        }
      }
      try {
        // Call API logout (revokes this refresh token on server)
        await authAPI.logout()
      } catch (err) {
        // 服务端吊销失败（网络/5xx/超时）不应阻止本地登出，否则用户点了退出仍处于登录态。
        console.warn('Logout API call failed, clearing local session anyway', err)
      }
    } finally {
      if (logoutGen === sessionGeneration) {
        try {
          // Always clear local state (tokens, user data, refresh timers)
          clearAuth()
        } finally {
          signingOut.value = false
        }
      }
      clearUserDialogDrafts(signingOutUserId)
    }
  }

  /**
   * Refresh current user data
   * Fetches latest user info from the server
   * @returns Promise resolving to the updated user
   * @throws Error if not authenticated or request fails
   */
  async function refreshUser(options?: { force?: boolean; bypassInflight?: boolean; fresh?: boolean }): Promise<User> {
    if (signingOut.value || (!token.value && !cookieSession.value)) {
      throw new Error('Not authenticated')
    }

    const bypassInflight = options?.bypassInflight === true
    const force = options?.force === true || bypassInflight
    const fresh = force || options?.fresh === true
    if (!force && lastRefreshAt > 0 && Date.now() - lastRefreshAt < AUTH_REFRESH_MIN_INTERVAL && user.value) {
      return user.value
    }
    if (inflightRefresh && !bypassInflight && (!force || inflightRefreshForced)) {
      return inflightRefresh
    }

    const gen = ++refreshGeneration
    inflightRefreshForced = force
    const request = (async () => {
      userRefreshing.value = true
      try {
        const response = fresh
          ? await authAPI.getCurrentUser({ fresh: true })
          : await authAPI.getCurrentUser()
        if (signingOut.value || gen !== refreshGeneration || (!token.value && !cookieSession.value)) {
          return user.value ?? response.data
        }
        if (response.data.run_mode) {
          runMode.value = response.data.run_mode
        }
        const prevUser = user.value
        const { run_mode: _run_mode, ...userData } = response.data
        const walletChanged = hasUserWalletChanged(prevUser, userData)
        user.value = userData
        syncViewCacheScope(userData)
        lastRefreshAt = Date.now()
        userRefreshFailed.value = false
        lastUserSyncWalletChanged.value = walletChanged
        userSyncSeq.value += 1
        // The next background refresh is measured from this one, whoever asked for it.
        if (autoRefreshActive) armAutoRefresh()

        // Update localStorage
        if (!cookieSession.value && typeof localStorage !== 'undefined') localStorage.setItem(AUTH_USER_KEY, JSON.stringify(userData))

        return userData
      } catch (error) {
        if (gen === refreshGeneration) {
          // If refresh fails with 401, clear auth state
          if ((error as { status?: number }).status === 401) {
            clearAuth({ preservePendingAuthSession: pendingAuthSession.value !== null })
          } else {
            userRefreshFailed.value = true
          }
        }
        throw error
      } finally {
        if (gen === refreshGeneration) {
          userRefreshing.value = false
          inflightRefresh = null
          inflightRefreshForced = false
        }
      }
    })()

    inflightRefresh = request
    return request
  }

  /**
   * Clear all authentication state
   * Internal helper function
   */
  function clearAuth(options?: { preservePendingAuthSession?: boolean }): void {
    resetSessionRefreshState()
    // Created / rotated key plaintexts and key-rotation gate live in memory only; signing out drops them.
    clearAccountData()
    setViewCacheScope('')
    clearViewCache()
    // Stop auto-refresh
    stopAutoRefresh()
    // Stop token refresh
    stopTokenRefresh()

    token.value = null
    cookieSession.value = false
    refreshTokenValue.value = null
    tokenExpiresAt.value = null
    user.value = null
    clearPersistedAuthStorage(options)

    if (options?.preservePendingAuthSession) {
      pendingAuthSession.value = getPersistedPendingAuthSession()
      return
    }

    pendingAuthSession.value = null
  }

  // ==================== Return Store API ====================

  return {
    // State
    user,
    token,
    cookieSession,
    runMode: readonly(runMode),
    pendingAuthSession: readonly(pendingAuthSession),

    // Computed
    isAuthenticated,
    isAdmin,
    isAdminObserver,
    isSubsiteUser,
    ownsSubsite,
    isSimpleMode,
    hasPendingAuthSession,
    userSyncState,
    userSyncSeq: readonly(userSyncSeq),
    accountDataEpoch: readonly(accountDataEpoch),
    signingOut: readonly(signingOut),
    lastUserSyncWalletChanged: readonly(lastUserSyncWalletChanged),

    // Actions
    login,
    loginWithPasskey,
    login2FA,
    login2FAPasskeyFinish,
    register,
    setToken,
    setAuthFromResponse,
    adoptCookieSession,
    clearAuth,
    logout,
    checkAuth,
    refreshUser,
    mergeProfileUser,
    setPendingAuthSession,
    clearPendingAuthSession
  }
})
