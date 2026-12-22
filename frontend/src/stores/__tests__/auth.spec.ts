import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import { setActivePinia, createPinia, defineStore } from 'pinia'
import { useAuthStore } from '@/stores/auth'
import { useEphemeralKeyStore } from '@/stores/ephemeralKeys'
import { useTeamsStore } from '@/stores/teams'
import { keyRotationGateState, markKeyRotationRequired } from '@/composables/useKeyRotationGate'
import { recordStepUpSkip, resetStepUpSkipForTests, stepUpSkipRemainingSeconds, stepUpSkipVisible } from '@/composables/useStepUpSkip'
import { resetTodaySpendCache, useTodaySpendSummary } from '@/composables/useTodaySpendSummary'
import { clearViewCache, getViewCache, setViewCache } from '@/utils/viewCache'

let runtimeCookieSession = false

vi.mock('@runtime/context', () => ({
  getAppRuntimeContext: () => (runtimeCookieSession ? { cookieSession: true } : undefined),
}))

const mockGetDashboardStats = vi.fn()
vi.mock('@/api/usage', () => ({
  usageAPI: {
    getDashboardStats: (...args: any[]) => mockGetDashboardStats(...args),
  },
}))

// Mock authAPI
const mockLogin = vi.fn()
const mockLogin2FA = vi.fn()
const mockLogout = vi.fn()
const mockGetCurrentUser = vi.fn()
const mockGetBffAuthSession = vi.fn()
const mockRegister = vi.fn()
const mockRefreshToken = vi.fn()
const mockRevokeAllSessions = vi.fn()

vi.mock('@/api/auth', () => ({
  authAPI: {
    login: (...args: any[]) => mockLogin(...args),
    login2FA: (...args: any[]) => mockLogin2FA(...args),
    logout: (...args: any[]) => mockLogout(...args),
    getCurrentUser: (...args: any[]) => mockGetCurrentUser(...args),
    getBffAuthSession: (...args: any[]) => mockGetBffAuthSession(...args),
    register: (...args: any[]) => mockRegister(...args),
    refreshToken: (...args: any[]) => mockRefreshToken(...args),
    revokeAllSessions: (...args: any[]) => mockRevokeAllSessions(...args),
  },
  isTotp2FARequired: (response: any) => response?.requires_2fa === true,
}))

const fakeUser = {
  id: 1,
  username: 'testuser',
  email: 'test@example.com',
  role: 'user' as const,
  balance: 100,
  concurrency: 5,
  status: 'active' as const,
  allowed_groups: null,
  created_at: '2024-01-01',
  updated_at: '2024-01-01',
}

const fakeAdminUser = {
  ...fakeUser,
  id: 2,
  username: 'admin',
  email: 'admin@example.com',
  role: 'admin' as const,
}

const fakeAuthResponse = {
  access_token: 'test-token-123',
  refresh_token: 'refresh-token-456',
  expires_in: 3600,
  token_type: 'Bearer',
  user: { ...fakeUser },
}

describe('administrator observer access', () => {
  it.each([[1, 'admin', false], [2, 'admin', true], [3, 'admin', true], [2, 'user', false]] as const)('classifies user %s with role %s', (id, role, observer) => {
    setActivePinia(createPinia())
    const store = useAuthStore()
    store.user = { ...fakeUser, id, role }
    expect(store.isAdmin).toBe(role === 'admin')
    expect(store.isAdminObserver).toBe(observer)
  })
})

describe('useAuthStore', () => {
  beforeEach(() => {
    runtimeCookieSession = false
    setActivePinia(createPinia())
    resetTodaySpendCache()
    localStorage.clear()
    vi.useFakeTimers()
    vi.clearAllMocks()
    mockRevokeAllSessions.mockReset()
    mockGetDashboardStats.mockReset()
  })

  afterEach(() => {
    // Auto refresh listens on window: drop this test's store so its listeners and timers do not leak into the next test.
    useAuthStore().$dispose()
    resetStepUpSkipForTests()
    vi.useRealTimers()
  })

  it('adopts the BFF OAuth session from the probe and loads /auth/me without persisting tokens', async () => {
    mockGetBffAuthSession.mockResolvedValue({ data: { authenticated: true, session_managed: true } })
    mockGetCurrentUser.mockResolvedValue({ data: { ...fakeUser } })
    const store = useAuthStore()
    localStorage.setItem('auth_token', 'old-token')
    localStorage.setItem('refresh_token', 'old-refresh')
    localStorage.setItem('token_expires_at', '123')

    const user = await store.adoptCookieSession()

    expect(mockGetBffAuthSession).toHaveBeenCalledTimes(1)
    expect(mockGetCurrentUser).toHaveBeenCalledTimes(1)
    expect(user).toEqual(fakeUser)
    expect(store.cookieSession).toBe(true)
    expect(store.token).toBeNull()
    expect(localStorage.getItem('auth_token')).toBeNull()
    expect(localStorage.getItem('refresh_token')).toBeNull()
    expect(localStorage.getItem('token_expires_at')).toBeNull()
  })

  // --- login ---
  it.each(['unauthenticated', 'probe failure', 'me failure'])('clears stale OAuth identity on %s', async (failure) => {
    const store = useAuthStore()
    store.token = 'old-token'
    store.user = { ...fakeUser }
    localStorage.setItem('auth_token', 'old-token')
    mockGetBffAuthSession.mockResolvedValue({ data: { authenticated: failure !== 'unauthenticated', session_managed: true } })
    if (failure === 'probe failure') mockGetBffAuthSession.mockRejectedValue(new Error('probe failed'))
    mockGetCurrentUser.mockRejectedValue(new Error('me failed'))
    await expect(store.adoptCookieSession()).rejects.toThrow()
    expect(store.isAuthenticated).toBe(false)
    expect(store.user).toBeNull()
    expect(store.cookieSession).toBe(false)
    expect(localStorage.getItem('auth_token')).toBeNull()
  })

  describe('login', () => {
    it('成功登录后设置 token 和 user', async () => {
      mockLogin.mockResolvedValue(fakeAuthResponse)
      const store = useAuthStore()

      await store.login({ email: 'test@example.com', password: '123456' })

      expect(store.token).toBe('test-token-123')
      expect(store.user).toEqual(fakeUser)
      expect(store.isAuthenticated).toBe(true)
      expect(localStorage.getItem('auth_token')).toBe('test-token-123')
      expect(localStorage.getItem('auth_user')).toBe(JSON.stringify(fakeUser))
    })

    it('登录失败时清除状态并抛出错误', async () => {
      mockLogin.mockRejectedValue(new Error('Invalid credentials'))
      const store = useAuthStore()

      await expect(store.login({ email: 'test@example.com', password: 'wrong' })).rejects.toThrow(
        'Invalid credentials'
      )

      expect(store.token).toBeNull()
      expect(store.user).toBeNull()
      expect(store.isAuthenticated).toBe(false)
    })

    it('需要 2FA 时返回响应但不设置认证状态', async () => {
      const twoFAResponse = { requires_2fa: true, temp_token: 'temp-123' }
      mockLogin.mockResolvedValue(twoFAResponse)
      const store = useAuthStore()

      const result = await store.login({ email: 'test@example.com', password: '123456' })

      expect(result).toEqual(twoFAResponse)
      expect(store.token).toBeNull()
      expect(store.isAuthenticated).toBe(false)
    })
  })

  // --- login2FA ---

  describe('login2FA', () => {
    it('2FA 验证成功后设置认证状态', async () => {
      mockLogin2FA.mockResolvedValue(fakeAuthResponse)
      const store = useAuthStore()

      const response = await store.login2FA('temp-123', '654321')

      expect(store.token).toBe('test-token-123')
      expect(store.user).toEqual(fakeUser)
      expect(response).toEqual(fakeAuthResponse)
      expect(mockLogin2FA).toHaveBeenCalledWith({
        temp_token: 'temp-123',
        totp_code: '654321',
      })
    })

    it('统一登录协议：第二步同时提交邮箱+密码，服务端重新校验凭据', async () => {
      mockLogin2FA.mockResolvedValue(fakeAuthResponse)
      const store = useAuthStore()

      await store.login2FA('temp-123', '654321', 'test@example.com', 'correct-horse')

      expect(mockLogin2FA).toHaveBeenCalledWith({
        temp_token: 'temp-123',
        totp_code: '654321',
        email: 'test@example.com',
        password: 'correct-horse',
      })
    })

    it('2FA 验证失败时清除状态并抛出错误', async () => {
      mockLogin2FA.mockRejectedValue(new Error('Invalid TOTP'))
      const store = useAuthStore()

      await expect(store.login2FA('temp-123', '000000')).rejects.toThrow('Invalid TOTP')
      expect(store.token).toBeNull()
      expect(store.isAuthenticated).toBe(false)
    })
  })

  // --- logout ---

  describe('logout', () => {
    it('注销后清除所有状态和 localStorage', async () => {
      mockLogin.mockResolvedValue(fakeAuthResponse)
      mockLogout.mockResolvedValue(undefined)
      const store = useAuthStore()

      // 先登录
      await store.login({ email: 'test@example.com', password: '123456' })
      expect(store.isAuthenticated).toBe(true)

      // 注销
      await store.logout()

      expect(store.token).toBeNull()
      expect(store.user).toBeNull()
      expect(store.isAuthenticated).toBe(false)
      expect(localStorage.getItem('auth_token')).toBeNull()
      expect(localStorage.getItem('auth_user')).toBeNull()
      expect(localStorage.getItem('refresh_token')).toBeNull()
      expect(localStorage.getItem('token_expires_at')).toBeNull()
    })

    it('默认先撤销所有设备会话，再清本地凭据', async () => {
      mockLogin.mockResolvedValue(fakeAuthResponse)
      mockLogout.mockResolvedValue(undefined)
      const store = useAuthStore()
      await store.login({ email: 'test@example.com', password: '123456' })

      await store.logout()

      expect(mockRevokeAllSessions).toHaveBeenCalledTimes(1)
      expect(mockLogout).toHaveBeenCalledTimes(1)
      // 先撤销（让 access token 立即失效），再调用单会话登出。
      expect(mockRevokeAllSessions.mock.invocationCallOrder[0]).toBeLessThan(
        mockLogout.mock.invocationCallOrder[0]
      )
    })

    it('清空全部 auth/oauth localStorage 与会话标记，避免共享浏览器残留', async () => {
      mockLogin.mockResolvedValue(fakeAuthResponse)
      mockLogout.mockResolvedValue(undefined)
      localStorage.setItem('oauth_aff_code', 'AFF123')
      localStorage.setItem('pending_auth_session', '{"provider":"github"}')
      sessionStorage.setItem('email_oauth_pending_provider', 'github')
      sessionStorage.setItem('auth_expired', '1')

      const store = useAuthStore()
      await store.login({ email: 'test@example.com', password: '123456' })
      await store.logout()

      expect(localStorage.getItem('oauth_aff_code')).toBeNull()
      expect(localStorage.getItem('pending_auth_session')).toBeNull()
      expect(sessionStorage.getItem('email_oauth_pending_provider')).toBeNull()
      expect(sessionStorage.getItem('auth_expired')).toBeNull()
    })

    it('撤销全部会话失败时仍然完成本地登出', async () => {
      mockLogin.mockResolvedValue(fakeAuthResponse)
      mockLogout.mockResolvedValue(undefined)
      mockRevokeAllSessions.mockRejectedValue(new Error('network down'))
      const store = useAuthStore()
      await store.login({ email: 'test@example.com', password: '123456' })

      await store.logout()

      expect(store.isAuthenticated).toBe(false)
      expect(localStorage.getItem('auth_token')).toBeNull()
    })
  })

  // --- checkAuth ---

  describe('checkAuth', () => {
    it('从 localStorage 恢复持久化状态', () => {
      localStorage.setItem('auth_token', 'saved-token')
      localStorage.setItem('auth_user', JSON.stringify(fakeUser))

      // Mock refreshUser (getCurrentUser) 防止后台刷新报错
      mockGetCurrentUser.mockResolvedValue({ data: fakeUser })

      const store = useAuthStore()
      store.checkAuth()

      expect(store.token).toBe('saved-token')
      expect(store.user).toEqual(fakeUser)
      expect(store.isAuthenticated).toBe(true)
    })

    it('localStorage 无数据时保持未认证状态', () => {
      const store = useAuthStore()
      store.checkAuth()

      expect(store.token).toBeNull()
      expect(store.user).toBeNull()
      expect(store.isAuthenticated).toBe(false)
    })

    it('localStorage 中用户数据损坏时清除状态', () => {
      localStorage.setItem('auth_token', 'saved-token')
      localStorage.setItem('auth_user', 'invalid-json{{{')

      const store = useAuthStore()
      store.checkAuth()

      expect(store.token).toBeNull()
      expect(store.user).toBeNull()
      expect(localStorage.getItem('auth_token')).toBeNull()
    })

    it('恢复 refresh token 和过期时间', () => {
      const futureTs = String(Date.now() + 3600_000)
      localStorage.setItem('auth_token', 'saved-token')
      localStorage.setItem('auth_user', JSON.stringify(fakeUser))
      localStorage.setItem('refresh_token', 'saved-refresh')
      localStorage.setItem('token_expires_at', futureTs)

      mockGetCurrentUser.mockResolvedValue({ data: fakeUser })

      const store = useAuthStore()
      store.checkAuth()

      expect(store.isAuthenticated).toBe(true)
    })

    it('恢复持久化 pending auth session', () => {
      localStorage.setItem(
        'pending_auth_session',
        JSON.stringify({
          token: 'pending-token',
          token_field: 'pending_auth_token',
          provider: 'wechat',
          redirect: '/profile',
        })
      )

      const store = useAuthStore()
      store.checkAuth()

      expect(store.hasPendingAuthSession).toBe(true)
      expect(store.pendingAuthSession).toEqual({
        token: 'pending-token',
        token_field: 'pending_auth_token',
        provider: 'wechat',
        redirect: '/profile',
      })
    })
  })

  describe('pending auth session', () => {
    it('persists and clears pending auth session state', () => {
      const store = useAuthStore()

      store.setPendingAuthSession({
        token: 'pending-token',
        token_field: 'pending_auth_token',
        provider: 'wechat',
        redirect: '/profile',
      })

      expect(store.hasPendingAuthSession).toBe(true)
      expect(JSON.parse(localStorage.getItem('pending_auth_session') || 'null')).toEqual({
        token: 'pending-token',
        token_field: 'pending_auth_token',
        provider: 'wechat',
        redirect: '/profile',
      })

      store.clearPendingAuthSession()

      expect(store.hasPendingAuthSession).toBe(false)
      expect(localStorage.getItem('pending_auth_session')).toBeNull()
    })

    it('restores a persisted pending oauth session without requiring a token value', () => {
      const firstStore = useAuthStore()

      firstStore.setPendingAuthSession({
        token: '',
        token_field: 'pending_oauth_token',
        provider: 'oidc',
        redirect: '/welcome',
        adoption_required: true,
        suggested_display_name: 'OIDC Nick'
      })

      setActivePinia(createPinia())
      const restoredStore = useAuthStore()
      restoredStore.checkAuth()

      expect(restoredStore.isAuthenticated).toBe(false)
      expect(restoredStore.hasPendingAuthSession).toBe(true)
      expect(restoredStore.pendingAuthSession).toEqual({
        token: '',
        token_field: 'pending_oauth_token',
        provider: 'oidc',
        redirect: '/welcome',
        adoption_required: true,
        suggested_display_name: 'OIDC Nick',
        suggested_avatar_url: undefined
      })
    })

    it('preserves pending auth session when registration fails', async () => {
      const store = useAuthStore()
      store.setPendingAuthSession({
        token: 'pending-token',
        token_field: 'pending_auth_token',
        provider: 'oidc',
        redirect: '/register',
      })
      mockRegister.mockRejectedValue(new Error('Register failed'))

      await expect(
        store.register({ email: 'user@example.com', password: 'secret-123' })
      ).rejects.toThrow('Register failed')

      expect(store.hasPendingAuthSession).toBe(true)
      expect(store.pendingAuthSession).toEqual({
        token: 'pending-token',
        token_field: 'pending_auth_token',
        provider: 'oidc',
        redirect: '/register',
      })
    })
  })

  // --- isAdmin ---

  describe('isAdmin', () => {
    it('管理员用户返回 true', async () => {
      const adminResponse = { ...fakeAuthResponse, user: { ...fakeAdminUser } }
      mockLogin.mockResolvedValue(adminResponse)
      const store = useAuthStore()

      await store.login({ email: 'admin@example.com', password: '123456' })

      expect(store.isAdmin).toBe(true)
    })

    it('普通用户返回 false', async () => {
      mockLogin.mockResolvedValue(fakeAuthResponse)
      const store = useAuthStore()

      await store.login({ email: 'test@example.com', password: '123456' })

      expect(store.isAdmin).toBe(false)
    })

    it('未登录时返回 false', () => {
      const store = useAuthStore()
      expect(store.isAdmin).toBe(false)
    })
  })

  // --- refreshUser ---

  describe('refreshUser', () => {
    it('刷新用户数据并更新 localStorage', async () => {
      mockLogin.mockResolvedValue(fakeAuthResponse)
      const store = useAuthStore()
      await store.login({ email: 'test@example.com', password: '123456' })

      const updatedUser = { ...fakeUser, username: 'updated-name' }
      mockGetCurrentUser.mockResolvedValue({ data: updatedUser })

      const result = await store.refreshUser()

      expect(result).toEqual(updatedUser)
      expect(store.user).toEqual(updatedUser)
      expect(JSON.parse(localStorage.getItem('auth_user')!)).toEqual(updatedUser)
    })

    it('未认证时抛出错误', async () => {
      const store = useAuthStore()
      await expect(store.refreshUser()).rejects.toThrow('Not authenticated')
    })

    // /auth/me is the busiest API route: a navigation burst must reuse one
    // backend answer instead of firing a request per mounted view.
    it('5 秒内复用同一份数据', async () => {
      mockLogin.mockResolvedValue(fakeAuthResponse)
      const store = useAuthStore()
      await store.login({ email: 'test@example.com', password: '123456' })

      mockGetCurrentUser.mockClear()
      mockGetCurrentUser.mockResolvedValue({ data: { ...fakeUser, username: 'reused' } })

      await store.refreshUser()
      const second = await store.refreshUser()

      expect(mockGetCurrentUser).toHaveBeenCalledTimes(1)
      expect(second.username).toBe('reused')
    })

    it('force 绕过复用窗口', async () => {
      mockLogin.mockResolvedValue(fakeAuthResponse)
      const store = useAuthStore()
      await store.login({ email: 'test@example.com', password: '123456' })

      mockGetCurrentUser.mockClear()
      mockGetCurrentUser.mockResolvedValue({ data: { ...fakeUser } })

      await store.refreshUser()
      await store.refreshUser({ force: true })

      expect(mockGetCurrentUser).toHaveBeenCalledTimes(2)
    })

    it('并发调用只发一次请求', async () => {
      mockLogin.mockResolvedValue(fakeAuthResponse)
      const store = useAuthStore()
      await store.login({ email: 'test@example.com', password: '123456' })

      mockGetCurrentUser.mockClear()
      mockGetCurrentUser.mockResolvedValue({ data: { ...fakeUser } })

      await Promise.all([store.refreshUser({ force: true }), store.refreshUser({ force: true })])

      expect(mockGetCurrentUser).toHaveBeenCalledTimes(1)
    })
  })

  // --- balance refresh: on focus, at a random 1-10 minute moment, and the sync state the header shows ---

  describe('balance refresh', () => {
    let random: ReturnType<typeof vi.spyOn> | null = null

    const setVisibility = (state: 'visible' | 'hidden') => {
      Object.defineProperty(document, 'visibilityState', { configurable: true, get: () => state })
      Object.defineProperty(document, 'hidden', { configurable: true, get: () => state === 'hidden' })
    }

    const signIn = async () => {
      mockLogin.mockResolvedValue(fakeAuthResponse)
      mockLogout.mockResolvedValue(undefined)
      mockRevokeAllSessions.mockResolvedValue(undefined)
      const store = useAuthStore()
      await store.login({ email: 'test@example.com', password: '123456' })
      mockGetCurrentUser.mockReset()
      mockGetCurrentUser.mockResolvedValue({ data: { ...fakeUser, balance: 55 } })
      return store
    }

    const focusWindow = () => window.dispatchEvent(new Event('focus'))
    const showTab = () => document.dispatchEvent(new Event('visibilitychange'))

    afterEach(() => {
      random?.mockRestore()
      random = null
      Reflect.deleteProperty(document, 'visibilityState')
      Reflect.deleteProperty(document, 'hidden')
    })

    describe('when the user comes back to the page', () => {
      it('refreshes once as soon as the window is focused again', async () => {
        const store = await signIn()

        focusWindow()
        await vi.advanceTimersByTimeAsync(0)

        expect(mockGetCurrentUser).toHaveBeenCalledTimes(1)
        expect(mockGetCurrentUser).toHaveBeenCalledWith({ fresh: true })
        expect(store.user?.balance).toBe(55)
      })

      it('also refreshes when a hidden tab is shown', async () => {
        const store = await signIn()

        setVisibility('visible')
        showTab()
        await vi.advanceTimersByTimeAsync(0)

        expect(mockGetCurrentUser).toHaveBeenCalledTimes(1)
        expect(mockGetCurrentUser).toHaveBeenCalledWith({ fresh: true })
        expect(store.user?.balance).toBe(55)
      })

      it('turns the burst of events one tab switch produces into a single request', async () => {
        await signIn()

        showTab()
        focusWindow()
        showTab()
        await vi.advanceTimersByTimeAsync(0)
        expect(mockGetCurrentUser).toHaveBeenCalledTimes(1)

        // Still inside the short reuse window: switching back and forth does not hammer /auth/me.
        await vi.advanceTimersByTimeAsync(3_000)
        focusWindow()
        await vi.advanceTimersByTimeAsync(0)
        expect(mockGetCurrentUser).toHaveBeenCalledTimes(1)

        // Once the window has passed, coming back refreshes again.
        await vi.advanceTimersByTimeAsync(3_000)
        focusWindow()
        await vi.advanceTimersByTimeAsync(0)
        expect(mockGetCurrentUser).toHaveBeenCalledTimes(2)
      })

      it('does not refresh while the tab is hidden', async () => {
        await signIn()

        setVisibility('hidden')
        showTab()
        focusWindow()
        await vi.advanceTimersByTimeAsync(0)

        expect(mockGetCurrentUser).not.toHaveBeenCalled()
      })

      it('stops listening once the user signs out', async () => {
        const store = await signIn()

        await store.logout()
        focusWindow()
        showTab()
        await vi.advanceTimersByTimeAsync(0)

        expect(mockGetCurrentUser).not.toHaveBeenCalled()
      })

      it('stops listening and polling when the store itself is disposed', async () => {
        random = vi.spyOn(Math, 'random').mockReturnValue(0)
        const store = await signIn()

        store.$dispose()
        focusWindow()
        await vi.advanceTimersByTimeAsync(11 * 60_000)

        expect(mockGetCurrentUser).not.toHaveBeenCalled()
      })

      it('stays quiet when the session is already gone but a focus event still arrives', async () => {
        const errors = vi.spyOn(console, 'error').mockImplementation(() => undefined)
        const store = await signIn()

        store.token = null
        focusWindow()
        await vi.advanceTimersByTimeAsync(0)

        expect(mockGetCurrentUser).not.toHaveBeenCalled()
        expect(errors).not.toHaveBeenCalled()
      })
    })

    describe('background refresh at a random 1-10 minute moment', () => {
      it('waits at least a minute', async () => {
        random = vi.spyOn(Math, 'random').mockReturnValue(0)
        await signIn()

        await vi.advanceTimersByTimeAsync(59_999)
        expect(mockGetCurrentUser).not.toHaveBeenCalled()

        await vi.advanceTimersByTimeAsync(1)
        expect(mockGetCurrentUser).toHaveBeenCalledTimes(1)
      })

      it('waits at most ten minutes', async () => {
        random = vi.spyOn(Math, 'random').mockReturnValue(0.9999999999)
        await signIn()

        await vi.advanceTimersByTimeAsync(599_999)
        expect(mockGetCurrentUser).not.toHaveBeenCalled()

        await vi.advanceTimersByTimeAsync(1)
        expect(mockGetCurrentUser).toHaveBeenCalledTimes(1)
      })

      it('picks a fresh random delay every round', async () => {
        random = vi.spyOn(Math, 'random').mockReturnValue(0)
        await signIn()

        // Every draw after this point is the longest wait, so the second round shows the delay was drawn again.
        random.mockReturnValue(0.9999999999)
        await vi.advanceTimersByTimeAsync(60_000)
        expect(mockGetCurrentUser).toHaveBeenCalledTimes(1)

        await vi.advanceTimersByTimeAsync(599_999)
        expect(mockGetCurrentUser).toHaveBeenCalledTimes(1)
        await vi.advanceTimersByTimeAsync(1)
        expect(mockGetCurrentUser).toHaveBeenCalledTimes(2)
      })

      it('skips the request while the tab is hidden and carries on once it is shown', async () => {
        random = vi.spyOn(Math, 'random').mockReturnValue(0)
        await signIn()

        setVisibility('hidden')
        await vi.advanceTimersByTimeAsync(60_000)
        expect(mockGetCurrentUser).not.toHaveBeenCalled()

        setVisibility('visible')
        await vi.advanceTimersByTimeAsync(60_000)
        expect(mockGetCurrentUser).toHaveBeenCalledTimes(1)
      })

      it('keeps going after a failed round', async () => {
        random = vi.spyOn(Math, 'random').mockReturnValue(0)
        vi.spyOn(console, 'error').mockImplementation(() => undefined)
        await signIn()
        mockGetCurrentUser.mockRejectedValueOnce(new Error('network down'))

        await vi.advanceTimersByTimeAsync(60_000)
        expect(mockGetCurrentUser).toHaveBeenCalledTimes(1)

        await vi.advanceTimersByTimeAsync(60_000)
        expect(mockGetCurrentUser).toHaveBeenCalledTimes(2)
      })

      it('measures the wait from the last refresh, whoever asked for it', async () => {
        random = vi.spyOn(Math, 'random').mockReturnValue(0)
        await signIn()

        await vi.advanceTimersByTimeAsync(30_000)
        focusWindow()
        await vi.advanceTimersByTimeAsync(0)
        expect(mockGetCurrentUser).toHaveBeenCalledTimes(1)

        // The countdown restarted at the focus refresh: the original 60 s mark passes quietly...
        await vi.advanceTimersByTimeAsync(30_000)
        expect(mockGetCurrentUser).toHaveBeenCalledTimes(1)
        // ...and the next round comes a minute after the focus refresh.
        await vi.advanceTimersByTimeAsync(30_000)
        expect(mockGetCurrentUser).toHaveBeenCalledTimes(2)
      })

      it('stops once the user signs out', async () => {
        random = vi.spyOn(Math, 'random').mockReturnValue(0)
        const store = await signIn()

        await store.logout()
        await vi.advanceTimersByTimeAsync(11 * 60_000)

        expect(mockGetCurrentUser).not.toHaveBeenCalled()
      })
    })

    describe('userSyncState (what the balance chip shows)', () => {
      it('is fresh by default', async () => {
        const store = await signIn()
        expect(store.userSyncState).toBe('fresh')
      })

      it('is loading while /auth/me is in flight and fresh once it answers', async () => {
        const store = await signIn()
        let answer!: (value: unknown) => void
        mockGetCurrentUser.mockReturnValue(new Promise((resolve) => { answer = resolve }))

        const pending = store.refreshUser({ force: true })
        expect(store.userSyncState).toBe('loading')

        answer({ data: { ...fakeUser, balance: 70 } })
        await pending
        expect(store.userSyncState).toBe('fresh')
        expect(store.user?.balance).toBe(70)
      })

      it('is failed after a failed refresh and recovers on the next good one', async () => {
        const store = await signIn()
        mockGetCurrentUser.mockRejectedValueOnce(new Error('503'))

        await expect(store.refreshUser({ force: true })).rejects.toThrow('503')
        expect(store.userSyncState).toBe('failed')

        await store.refreshUser({ force: true })
        expect(store.userSyncState).toBe('fresh')
      })

      it('never shows loading for an answer that is reused instead of fetched', async () => {
        const store = await signIn()
        await store.refreshUser()
        mockGetCurrentUser.mockClear()

        const reused = store.refreshUser()
        expect(store.userSyncState).toBe('fresh')
        await reused
        expect(mockGetCurrentUser).not.toHaveBeenCalled()
      })

      it('goes back to fresh on a 401 (the session is gone, so the chip disappears with it)', async () => {
        const store = await signIn()
        mockGetCurrentUser.mockRejectedValueOnce(Object.assign(new Error('unauthorized'), { status: 401 }))

        await expect(store.refreshUser({ force: true })).rejects.toThrow('unauthorized')

        expect(store.isAuthenticated).toBe(false)
        expect(store.userSyncState).toBe('fresh')
      })

      it('is reset by signing out even while a request is still in flight', async () => {
        const store = await signIn()
        mockGetCurrentUser.mockReturnValue(new Promise(() => undefined))

        void store.refreshUser({ force: true })
        expect(store.userSyncState).toBe('loading')

        await store.logout()
        expect(store.userSyncState).toBe('fresh')
      })

      it('is reset by signing out', async () => {
        const store = await signIn()
        mockGetCurrentUser.mockRejectedValueOnce(new Error('503'))
        await expect(store.refreshUser({ force: true })).rejects.toThrow('503')
        expect(store.userSyncState).toBe('failed')

        await store.logout()

        expect(store.userSyncState).toBe('fresh')
      })

      it('passes fresh=true on force refresh and does not coalesce onto a stale non-forced inflight request', async () => {
        const store = await signIn()
        let resolveStale!: (value: unknown) => void
        let resolveFresh!: (value: unknown) => void
        mockGetCurrentUser
          .mockReturnValueOnce(new Promise((resolve) => { resolveStale = resolve }))
          .mockReturnValueOnce(new Promise((resolve) => { resolveFresh = resolve }))

        const staleReq = store.refreshUser()
        const freshReq = store.refreshUser({ force: true })

        expect(mockGetCurrentUser).toHaveBeenCalledTimes(2)
        expect(mockGetCurrentUser).toHaveBeenNthCalledWith(1)
        expect(mockGetCurrentUser).toHaveBeenNthCalledWith(2, { fresh: true })

        // Fresh response completes first with new balance=10, then stale response resolves later with 0
        resolveFresh({ data: { ...fakeUser, balance: 10 } })
        const freshUser = await freshReq
        expect(freshUser.balance).toBe(10)
        expect(store.user?.balance).toBe(10)

        resolveStale({ data: { ...fakeUser, balance: 0 } })
        await staleReq
        expect(store.user?.balance).toBe(10)
      })

      it('resets userRefreshing when setAuthFromResponse replaces auth while a refresh is pending', async () => {
        const store = await signIn()
        let resolvePending!: (value: unknown) => void
        mockGetCurrentUser.mockReturnValueOnce(new Promise((resolve) => { resolvePending = resolve }))

        const pendingReq = store.refreshUser({ force: true })
        expect(store.userSyncState).toBe('loading')

        mockLogin.mockResolvedValueOnce(fakeAuthResponse)
        await store.login({ email: 'test@example.com', password: 'secret' })
        expect(store.userSyncState).toBe('fresh')

        resolvePending({ data: { ...fakeUser, balance: 999 } })
        await pendingReq
        expect(store.user?.balance).toBe(fakeUser.balance)
        expect(store.userSyncState).toBe('fresh')
      })

      it('bypassInflight does not coalesce onto a pre-mutation forced refresh and prevents stale overwrite', async () => {
        const store = await signIn()
        let resolvePreCommit!: (value: unknown) => void
        let resolvePostCommit!: (value: unknown) => void
        mockGetCurrentUser
          .mockReturnValueOnce(new Promise((resolve) => { resolvePreCommit = resolve }))
          .mockReturnValueOnce(new Promise((resolve) => { resolvePostCommit = resolve }))

        const preCommitForced = store.refreshUser({ force: true })
        const postCommitFresh = store.refreshUser({ force: true, bypassInflight: true })

        expect(mockGetCurrentUser).toHaveBeenCalledTimes(2)
        expect(mockGetCurrentUser).toHaveBeenNthCalledWith(1, { fresh: true })
        expect(mockGetCurrentUser).toHaveBeenNthCalledWith(2, { fresh: true })

        resolvePostCommit({ data: { ...fakeUser, balance: 25 } })
        const postUser = await postCommitFresh
        expect(postUser.balance).toBe(25)
        expect(store.user?.balance).toBe(25)

        // Pre-commit forced response finishes later with stale balance=0 -> must NOT overwrite
        resolvePreCommit({ data: { ...fakeUser, balance: 0 } })
        await preCommitForced
        expect(store.user?.balance).toBe(25)
      })

      it('tracks userSyncSeq and lastUserSyncWalletChanged only on real server refreshes', async () => {
        const store = await signIn()
        const initialSeq = store.userSyncSeq

        mockGetCurrentUser.mockResolvedValueOnce({ data: { ...fakeUser, balance: fakeUser.balance } })
        await store.refreshUser({ force: true })
        expect(store.userSyncSeq).toBe(initialSeq + 1)
        expect(store.lastUserSyncWalletChanged).toBe(false)

        // Inside 5s reuse window: no server request -> userSyncSeq must not advance.
        await store.refreshUser()
        expect(store.userSyncSeq).toBe(initialSeq + 1)

        // Wallet balance changes -> advances userSyncSeq and flags wallet change.
        mockGetCurrentUser.mockResolvedValueOnce({ data: { ...fakeUser, balance: fakeUser.balance - 0.14 } })
        await store.refreshUser({ force: true })
        expect(store.userSyncSeq).toBe(initialSeq + 2)
        expect(store.lastUserSyncWalletChanged).toBe(true)

        // Subsite bonus balance change also sets lastUserSyncWalletChanged.
        mockGetCurrentUser.mockResolvedValueOnce({
          data: { ...fakeUser, balance: fakeUser.balance - 0.14, bonus_balance: 8.5 },
        })
        await store.refreshUser({ force: true })
        expect(store.userSyncSeq).toBe(initialSeq + 3)
        expect(store.lastUserSyncWalletChanged).toBe(true)
      })
    })
  })

  // --- isSimpleMode ---

  describe('isSimpleMode', () => {
    it('run_mode 为 simple 时返回 true', async () => {
      const simpleResponse = {
        ...fakeAuthResponse,
        user: { ...fakeUser, run_mode: 'simple' as const },
      }
      mockLogin.mockResolvedValue(simpleResponse)
      const store = useAuthStore()

      await store.login({ email: 'test@example.com', password: '123456' })

      expect(store.isSimpleMode).toBe(true)
    })

    it('默认为 standard 模式', () => {
      const store = useAuthStore()
      expect(store.isSimpleMode).toBe(false)
    })
  })

  describe('cross-session ephemeral key & today spend isolation (SEC-6)', () => {
    async function seedPreviousAccountCaches() {
      const ephemeral = useEphemeralKeyStore()
      ephemeral.remember(101, 'test-key-must-not-leak')
      ephemeral.setPastedPlaintext('test-key-must-not-leak')
      ephemeral.suppressAutoFill(true)

      mockGetDashboardStats.mockResolvedValueOnce({ today_actual_cost: 42.5 })
      const spend = useTodaySpendSummary()
      await spend.refreshTodaySpend(1, true)
      expect(spend.todayCost.value).toBe(42.5)
      expect(spend.todayCostUserId.value).toBe(1)
      return { ephemeral, spend }
    }

    it('clears local account data before waiting for sign-out, including late spend responses', async () => {
      const store = useAuthStore()
      store.user = { ...fakeUser }
      const { ephemeral, spend } = await seedPreviousAccountCaches()
      setViewCache('user:dashboard:init', 'previous')
      let finishRevoke!: () => void
      let finishStats!: (stats: { today_actual_cost: number }) => void
      mockRevokeAllSessions.mockImplementationOnce(() => new Promise<void>(resolve => { finishRevoke = resolve }))
      mockLogout.mockResolvedValueOnce(undefined)
      mockGetDashboardStats.mockImplementationOnce(() => new Promise(resolve => { finishStats = resolve }))
      const pending = spend.refreshTodaySpend(fakeUser.id, true)
      const signingOut = store.logout()

      expect(mockRevokeAllSessions).toHaveBeenCalledTimes(1)
      expect(mockLogout).not.toHaveBeenCalled()
      expect(ephemeral.has(101)).toBe(false)
      expect(ephemeral.pastedPlaintext).toBe('')
      expect(spend.todayCost.value).toBeNull()
      expect(getViewCache('user:dashboard:init')).toBeUndefined()
      finishStats({ today_actual_cost: 77 })
      expect(await pending).toBeNull()
      expect(spend.todayCostUserId.value).toBeNull()
      finishRevoke()
      await signingOut
      expect(mockLogout).toHaveBeenCalledTimes(1)
      expect(store.user).toBeNull()
    })

    it('keeps account state warm on ordinary refresh but resets it on a same-user site change', async () => {
      const store = useAuthStore()
      const member = { ...fakeUser, tenant_isolated: true, subsite_id: 11 }
      store.user = member
      const { ephemeral, spend } = await seedPreviousAccountCaches()
      const teams = useTeamsStore()
      teams.setActiveTeamId(17)
      setViewCache('user:dashboard:init', 'same-site')
      const epoch = store.accountDataEpoch

      store.user = { ...member, balance: 110 }
      expect(store.accountDataEpoch).toBe(epoch)
      expect(getViewCache('user:dashboard:init')).toBe('same-site')
      expect(ephemeral.has(101)).toBe(true)
      expect(spend.todayCost.value).toBe(42.5)
      expect(teams.activeTeamId).toBe(17)

      store.user = { ...member, subsite_id: 22 }
      expect(store.accountDataEpoch).toBeGreaterThan(epoch)
      expect(getViewCache('user:dashboard:init')).toBeUndefined()
      expect(ephemeral.has(101)).toBe(false)
      expect(ephemeral.activeKeyId).toBeNull()
      expect(ephemeral.pastedPlaintext).toBe('')
      expect(spend.todayCost.value).toBeNull()
      expect(teams.activeTeamId).toBeNull()
      expect(localStorage.getItem('app.active_team_id')).toBeNull()
    })

    it('clears ephemeral keys and today spend cache on setAuthFromResponse (token mode)', async () => {
      const { ephemeral, spend } = await seedPreviousAccountCaches()
      const store = useAuthStore()

      store.setAuthFromResponse({
        ...fakeAuthResponse,
        user: { ...fakeUser, id: 2, username: 'account-two' },
      })

      expect(ephemeral.recall(101)).toBeUndefined()
      expect(ephemeral.activeKeyId).toBeNull()
      expect(ephemeral.pastedPlaintext).toBe('')
      expect(ephemeral.autoFillSuppressed).toBe(false)
      expect(spend.todayCost.value).toBeNull()
      expect(spend.todayCostUserId.value).toBeNull()
    })

    it('clears ephemeral keys and today spend cache before cookieSession early return in setAuthFromResponse', async () => {
      runtimeCookieSession = true
      const { ephemeral, spend } = await seedPreviousAccountCaches()
      const store = useAuthStore()

      store.setAuthFromResponse({
        ...fakeAuthResponse,
        access_token: '',
        user: { ...fakeUser, id: 2, username: 'cookie-two' },
      })

      expect(store.cookieSession).toBe(true)
      expect(ephemeral.recall(101)).toBeUndefined()
      expect(ephemeral.activeKeyId).toBeNull()
      expect(ephemeral.pastedPlaintext).toBe('')
      expect(spend.todayCost.value).toBeNull()
      expect(spend.todayCostUserId.value).toBeNull()
    })

    it('clears ephemeral keys and today spend cache on setToken', async () => {
      const { ephemeral, spend } = await seedPreviousAccountCaches()
      mockGetCurrentUser.mockResolvedValueOnce({ data: { ...fakeUser, id: 2 } })
      const store = useAuthStore()

      await store.setToken('oauth-new-token')

      expect(ephemeral.recall(101)).toBeUndefined()
      expect(ephemeral.activeKeyId).toBeNull()
      expect(ephemeral.pastedPlaintext).toBe('')
      expect(spend.todayCost.value).toBeNull()
      expect(spend.todayCostUserId.value).toBeNull()
    })

    it('clears ephemeral keys and today spend cache on adoptCookieSession', async () => {
      const { ephemeral, spend } = await seedPreviousAccountCaches()
      mockGetBffAuthSession.mockResolvedValueOnce({ data: { authenticated: true, session_managed: true } })
      mockGetCurrentUser.mockResolvedValueOnce({ data: { ...fakeUser, id: 2 } })
      const store = useAuthStore()

      await store.adoptCookieSession()

      expect(ephemeral.recall(101)).toBeUndefined()
      expect(ephemeral.activeKeyId).toBeNull()
      expect(ephemeral.pastedPlaintext).toBe('')
      expect(spend.todayCost.value).toBeNull()
      expect(spend.todayCostUserId.value).toBeNull()
    })

    it('clears today spend cache on clearAuth / logout', async () => {
      const { ephemeral, spend } = await seedPreviousAccountCaches()
      mockLogout.mockResolvedValueOnce(undefined)
      mockRevokeAllSessions.mockResolvedValueOnce(undefined)
      const store = useAuthStore()
      store.token = 'tok'
      store.user = { ...fakeUser }

      await store.logout()

      expect(ephemeral.recall(101)).toBeUndefined()
      expect(spend.todayCost.value).toBeNull()
      expect(spend.todayCostUserId.value).toBeNull()
    })

    it('adoptCookieSession within 5s of User A refreshUser fetches fresh /auth/me and returns User B', async () => {
      const userB = { ...fakeUser, id: 2, username: 'user-b', email: 'b@example.com' }
      mockGetCurrentUser
        .mockResolvedValueOnce({ data: { ...fakeUser, id: 1, username: 'user-a' } })
        .mockResolvedValueOnce({ data: userB })
      mockGetBffAuthSession.mockResolvedValueOnce({ data: { authenticated: true, session_managed: true } })

      const store = useAuthStore()
      store.token = 'tok-a'
      store.user = { ...fakeUser, id: 1, username: 'user-a' }

      const first = await store.refreshUser()
      expect(first.id).toBe(1)

      // Advance only 1s (< AUTH_REFRESH_MIN_INTERVAL 5s): adoptCookieSession must still fetch User B.
      await vi.advanceTimersByTimeAsync(1_000)
      const adopted = await store.adoptCookieSession()

      expect(adopted.id).toBe(2)
      expect(store.user?.id).toBe(2)
      expect(mockGetCurrentUser).toHaveBeenCalledTimes(2)
    })

    it('setToken and adoptCookieSession bypass and invalidate an in-flight User A refreshUser', async () => {
      const userA = { ...fakeUser, id: 1, username: 'user-a' }
      const userB = { ...fakeUser, id: 2, username: 'user-b' }
      const userC = { ...fakeUser, id: 3, username: 'user-c' }

      let resolveA!: (value: unknown) => void
      let resolveB!: (value: unknown) => void
      let resolveA2!: (value: unknown) => void
      let resolveC!: (value: unknown) => void

      mockGetCurrentUser
        .mockReturnValueOnce(new Promise((resolve) => { resolveA = resolve }))
        .mockReturnValueOnce(new Promise((resolve) => { resolveB = resolve }))
        .mockReturnValueOnce(new Promise((resolve) => { resolveA2 = resolve }))
        .mockReturnValueOnce(new Promise((resolve) => { resolveC = resolve }))

      const store = useAuthStore()
      store.token = 'tok-a'
      store.user = userA

      // Start User A's in-flight refresh, then swap session via setToken('tok-b').
      const inflightA = store.refreshUser()
      const setTokenPromise = store.setToken('tok-b')

      expect(mockGetCurrentUser).toHaveBeenCalledTimes(2)
      resolveB({ data: userB })
      const resolvedB = await setTokenPromise
      expect(resolvedB.id).toBe(2)
      expect(store.user?.id).toBe(2)

      // Late User A response must NOT overwrite User B.
      resolveA({ data: userA })
      await inflightA
      expect(store.user?.id).toBe(2)

      // Now test adoptCookieSession() while User B's refresh is in flight.
      const inflightB = store.refreshUser({ force: true })
      mockGetBffAuthSession.mockResolvedValueOnce({ data: { authenticated: true, session_managed: true } })
      const adoptPromise = store.adoptCookieSession()
      await vi.advanceTimersByTimeAsync(0)

      expect(mockGetCurrentUser).toHaveBeenCalledTimes(4)
      resolveC({ data: userC })
      const resolvedC = await adoptPromise
      expect(resolvedC.id).toBe(3)
      expect(store.user?.id).toBe(3)

      resolveA2({ data: userB })
      await inflightB
      expect(store.user?.id).toBe(3)
    })

    it('overlapping setToken and adoptCookieSession failures do not clear a newer adopted session', async () => {
      const userB = { ...fakeUser, id: 2, username: 'user-b' }
      const userD = { ...fakeUser, id: 4, username: 'user-d' }

      let rejectFirstSetToken!: (err: Error) => void
      let resolveSecondSetToken!: (val: unknown) => void
      let rejectFirstAdopt!: (err: Error) => void
      let resolveSecondAdopt!: (val: unknown) => void

      mockGetCurrentUser
        .mockReturnValueOnce(new Promise((_, reject) => { rejectFirstSetToken = reject }))
        .mockReturnValueOnce(new Promise((resolve) => { resolveSecondSetToken = resolve }))
        .mockReturnValueOnce(new Promise((_, reject) => { rejectFirstAdopt = reject }))
        .mockReturnValueOnce(new Promise((resolve) => { resolveSecondAdopt = resolve }))

      const store = useAuthStore()
      const firstSet = store.setToken('tok-stale')
      const secondSet = store.setToken('tok-fresh')

      resolveSecondSetToken({ data: userB })
      await expect(secondSet).resolves.toMatchObject({ id: 2 })
      expect(store.user?.id).toBe(2)
      expect(store.token).toBe('tok-fresh')

      rejectFirstSetToken(new Error('stale token failed'))
      await expect(firstSet).rejects.toThrow('stale token failed')
      // Newer session must stay authenticated
      expect(store.user?.id).toBe(2)
      expect(store.token).toBe('tok-fresh')
      expect(store.isAuthenticated).toBe(true)

      mockGetBffAuthSession
        .mockResolvedValueOnce({ data: { authenticated: true, session_managed: true } })
        .mockResolvedValueOnce({ data: { authenticated: true, session_managed: true } })

      const firstAdopt = store.adoptCookieSession()
      await vi.advanceTimersByTimeAsync(0)
      const secondAdopt = store.adoptCookieSession()
      await vi.advanceTimersByTimeAsync(0)

      resolveSecondAdopt({ data: userD })
      await expect(secondAdopt).resolves.toMatchObject({ id: 4 })
      expect(store.user?.id).toBe(4)

      rejectFirstAdopt(new Error('stale cookie failed'))
      await expect(firstAdopt).rejects.toThrow('stale cookie failed')
      expect(store.user?.id).toBe(4)
      expect(store.cookieSession).toBe(true)
      expect(store.isAuthenticated).toBe(true)
    })

    it('syncs viewCache scope across login, refresh, role change, user switch, and clears on logout/clearAuth', async () => {
      clearViewCache()
      mockLogin.mockResolvedValueOnce(fakeAuthResponse)
      mockLogout.mockResolvedValueOnce(undefined)
      mockRevokeAllSessions.mockResolvedValueOnce(undefined)

      const store = useAuthStore()
      await store.login({ email: 'test@example.com', password: '123456' })
      setViewCache('user:purchase:init', { plans: ['pro'] })
      expect(getViewCache('user:purchase:init')).toEqual({ plans: ['pro'] })

      // Same user & role refresh preserves warm viewCache entries.
      mockGetCurrentUser.mockResolvedValueOnce({ data: { ...fakeUser, balance: 150 } })
      await store.refreshUser({ force: true })
      expect(getViewCache('user:purchase:init')).toEqual({ plans: ['pro'] })

      // Role change during refresh immediately wipes viewCache.
      mockGetCurrentUser.mockResolvedValueOnce({ data: { ...fakeUser, role: 'admin' } })
      await store.refreshUser({ force: true })
      expect(getViewCache('user:purchase:init')).toBeUndefined()

      // Logout clears viewCache immediately.
      setViewCache('admin:dashboard:init', { active: 12 })
      expect(getViewCache('admin:dashboard:init')).toEqual({ active: 12 })
      await store.logout()
      expect(getViewCache('admin:dashboard:init')).toBeUndefined()

      // Switching directly to another user via setAuthFromResponse wipes prior cache.
      setViewCache('user:keys:init', ['stale'])
      store.setAuthFromResponse({
        ...fakeAuthResponse,
        user: { ...fakeUser, id: 99, username: 'other' },
      })
      expect(getViewCache('user:keys:init')).toBeUndefined()

      // clearAuth wipes viewCache immediately.
      setViewCache('user:keys:init', ['active'])
      store.clearAuth()
      expect(getViewCache('user:keys:init')).toBeUndefined()
    })

    it('clears loaded teamsStore and persisted active team id on logout, clearAuth, and session switches', async () => {
      mockLogin.mockResolvedValueOnce(fakeAuthResponse)
      mockLogout.mockResolvedValueOnce(undefined)
      mockRevokeAllSessions.mockResolvedValueOnce(undefined)

      const store = useAuthStore()
      const teamsStore = useTeamsStore()
      await store.login({ email: 'test@example.com', password: '123456' })

      const seedTeams = () => {
        teamsStore.myTeams = [{ id: 42, name: 'Account A Secret Team' } as never]
        teamsStore.pendingInvites = [{ id: 7, status: 'pending' } as never]
        teamsStore.loaded = true
        teamsStore.setActiveTeamId(42)
      }

      // 1. Logout clears teamsStore and persisted active team id.
      seedTeams()
      expect(localStorage.getItem('app.active_team_id')).toBe('42')
      await store.logout()
      expect(teamsStore.myTeams).toEqual([])
      expect(teamsStore.pendingInvites).toEqual([])
      expect(teamsStore.loaded).toBe(false)
      expect(teamsStore.activeTeamId).toBeNull()
      expect(localStorage.getItem('app.active_team_id')).toBeNull()

      // 2. Direct session switch via setAuthFromResponse wipes prior teams state.
      seedTeams()
      store.setAuthFromResponse({
        ...fakeAuthResponse,
        user: { ...fakeUser, id: 88, username: 'account-b' },
      })
      expect(teamsStore.myTeams).toEqual([])
      expect(teamsStore.loaded).toBe(false)
      expect(teamsStore.activeTeamId).toBeNull()

      // 3. setToken wipes prior teams state before loading the next user.
      seedTeams()
      mockGetCurrentUser.mockResolvedValueOnce({ data: { ...fakeUser, id: 89 } })
      await store.setToken('oauth-account-c')
      expect(teamsStore.myTeams).toEqual([])
      expect(teamsStore.loaded).toBe(false)

      // 4. clearAuth wipes teams state immediately.
      seedTeams()
      store.clearAuth()
      expect(teamsStore.myTeams).toEqual([])
      expect(teamsStore.loaded).toBe(false)
      expect(teamsStore.activeTeamId).toBeNull()
    })

    it('invalidates viewCache and teamsStore synchronously when an online user flips tenant isolation or profile_revision', async () => {
      mockLogin.mockResolvedValueOnce(fakeAuthResponse)
      const store = useAuthStore()
      const teamsStore = useTeamsStore()
      await store.login({ email: 'test@example.com', password: '123456' })

      setViewCache('user:purchase:checkout', { from: 'main-site' })
      teamsStore.myTeams = [{ id: 11, name: 'Main Team' } as never]
      teamsStore.loaded = true
      teamsStore.setActiveTeamId(11)

      // Online migration: same user.id/role/origin, tenant_isolated flips false -> true
      mockGetCurrentUser.mockResolvedValueOnce({
        data: {
          ...fakeUser,
          tenant_isolated: true,
          tenant_profile: {
            site_name: 'Partner',
            site_subtitle: '',
            site_logo: '',
            contact_url: '',
            footer_text: '',
            affiliate_enabled: false,
            usage_user_ranking_enabled: false,
            tenant_active: true,
            profile_revision: 'rev-1',
          },
        },
      })
      await store.refreshUser({ force: true })

      expect(getViewCache('user:purchase:checkout')).toBeUndefined()
      expect(teamsStore.myTeams).toEqual([])
      expect(teamsStore.loaded).toBe(false)
      expect(teamsStore.activeTeamId).toBeNull()

      // A profile revision is a boundary even without a change to user or site.
      const { ephemeral, spend } = await seedPreviousAccountCaches()
      setViewCache('user:dashboard:stats', { rev: 1 })
      mockGetCurrentUser.mockResolvedValueOnce({
        data: {
          ...fakeUser,
          tenant_isolated: true,
          tenant_profile: {
            site_name: 'Partner v2',
            site_subtitle: '',
            site_logo: '',
            contact_url: '',
            footer_text: '',
            affiliate_enabled: true,
            usage_user_ranking_enabled: true,
            tenant_active: true,
            profile_revision: 'rev-2',
          },
        },
      })
      await store.refreshUser({ force: true })
      expect(getViewCache('user:dashboard:stats')).toBeUndefined()
      expect(ephemeral.has(101)).toBe(false)
      expect(spend.todayCost.value).toBeNull()
    })

    it('resets keyRotationGate immediately inside clearAccountData on logout-start, session switch, and same-uid subsite switch', async () => {
      const store = useAuthStore()
      store.user = { ...fakeUser, tenant_isolated: true, subsite_id: 11 } as any

      // 1. Logout start resets key-rotation gate before remote revocation settles
      markKeyRotationRequired()
      expect(keyRotationGateState().required).toBe(true)
      let finishRevoke!: () => void
      mockRevokeAllSessions.mockImplementationOnce(() => new Promise<void>((resolve) => { finishRevoke = resolve }))
      mockLogout.mockResolvedValueOnce(undefined)
      const signingOut = store.logout()
      expect(store.signingOut).toBe(true)
      expect(keyRotationGateState().required).toBe(false)
      finishRevoke()
      await signingOut
      expect(store.signingOut).toBe(false)

      // 2. Direct session replacement resets key-rotation gate
      markKeyRotationRequired()
      expect(keyRotationGateState().required).toBe(true)
      store.setAuthFromResponse({
        ...fakeAuthResponse,
        user: { ...fakeUser, id: 2, tenant_isolated: true, subsite_id: 11 },
      })
      expect(keyRotationGateState().required).toBe(false)

      // 3. Same-uid subsite switch resets key-rotation gate via sync scope watcher -> clearAccountData
      markKeyRotationRequired()
      expect(keyRotationGateState().required).toBe(true)
      store.user = { ...store.user!, subsite_id: 22 }
      expect(keyRotationGateState().required).toBe(false)
    })

    it('mergeProfileUser preserves /auth/me-only fields, ignores undefined values, and rejects stale user/epoch', () => {
      const store = useAuthStore()
      const base = {
        ...fakeUser,
        id: 7,
        username: 'alice',
        avatar_url: 'https://cdn.example.test/old.png',
        tenant_isolated: true,
        is_subsite_user: true,
        subsite_id: 15,
        owns_subsite: true,
        owned_subsite_id: 15,
        bonus_balance: 30,
        frozen_balance: 4.5,
        tenant_profile: {
          site_name: 'Alpha',
          site_subtitle: '',
          site_logo: '',
          contact_url: '',
          footer_text: '',
          affiliate_enabled: false,
          usage_user_ranking_enabled: false,
          tenant_active: true,
          profile_revision: 'rev-1',
        },
      }
      store.user = base as any
      const epoch = store.accountDataEpoch

      // Normal partial merge preserves /auth/me-only fields and ignores explicit undefined keys
      const ok = store.mergeProfileUser(
        {
          id: 7,
          username: 'alice-renamed',
          avatar_url: '',
          subsite_id: undefined,
          owns_subsite: undefined,
          bonus_balance: undefined,
          frozen_balance: undefined,
        },
        7,
        epoch,
      )
      expect(ok).toBe(true)
      expect(store.user?.username).toBe('alice-renamed')
      expect(store.user?.avatar_url).toBe('')
      expect(store.user?.tenant_isolated).toBe(true)
      expect(store.user?.is_subsite_user).toBe(true)
      expect(store.user?.subsite_id).toBe(15)
      expect(store.user?.owns_subsite).toBe(true)
      expect(store.user?.owned_subsite_id).toBe(15)
      expect(store.user?.bonus_balance).toBe(30)
      expect(store.user?.frozen_balance).toBe(4.5)
      expect(store.user?.tenant_profile?.profile_revision).toBe('rev-1')

      // Rejects wrong user id in payload or expectation
      expect(store.mergeProfileUser({ id: 8, username: 'intruder' }, 7, epoch)).toBe(false)
      expect(store.mergeProfileUser({ id: 7, username: 'intruder' }, 99, epoch)).toBe(false)
      // Rejects stale epoch
      expect(store.mergeProfileUser({ id: 7, username: 'stale' }, 7, epoch - 1)).toBe(false)
      expect(store.user?.username).toBe('alice-renamed')
    })

    it('clears step-up skip notice and instantiated payment store on logout, clearAuth, and setAuthFromResponse', async () => {
      const clearPayment = vi.fn()
      const useStubPaymentStore = defineStore('payment', () => ({ clear: clearPayment }))
      useStubPaymentStore()
      const store = useAuthStore()
      store.token = 'tok-admin'
      store.user = { ...fakeAdminUser }

      // logout()
      recordStepUpSkip(120)
      expect(stepUpSkipVisible.value).toBe(true)
      mockRevokeAllSessions.mockResolvedValueOnce(undefined)
      mockLogout.mockResolvedValueOnce(undefined)
      await store.logout()
      expect(stepUpSkipVisible.value).toBe(false)
      expect(stepUpSkipRemainingSeconds.value).toBe(0)
      expect(clearPayment).toHaveBeenCalled()

      // clearAuth()
      clearPayment.mockClear()
      recordStepUpSkip(90)
      expect(stepUpSkipVisible.value).toBe(true)
      store.clearAuth()
      expect(stepUpSkipVisible.value).toBe(false)
      expect(stepUpSkipRemainingSeconds.value).toBe(0)
      expect(clearPayment).toHaveBeenCalledTimes(1)

      // setAuthFromResponse()
      clearPayment.mockClear()
      recordStepUpSkip(60)
      expect(stepUpSkipVisible.value).toBe(true)
      store.setAuthFromResponse({
        ...fakeAuthResponse,
        user: { ...fakeUser, id: 9, username: 'switched-user' },
      })
      expect(stepUpSkipVisible.value).toBe(false)
      expect(stepUpSkipRemainingSeconds.value).toBe(0)
      expect(clearPayment).toHaveBeenCalledTimes(1)
    })
  })

  describe('proactive token refresh race & scope disposal (FECORE-01)', () => {
    function deferred<T>() {
      let resolve!: (value: T) => void
      let reject!: (reason?: unknown) => void
      const promise = new Promise<T>((res, rej) => {
        resolve = res
        reject = rej
      })
      return { promise, resolve, reject }
    }

    it('drops stale token refresh resolving during or after logout without re-authenticating', async () => {
      // Case A: refresh resolves mid-logout while revokeAllSessions is still pending
      const refreshReqA = deferred<{ access_token: string; refresh_token: string; expires_in: number; token_type: string }>()
      const revokeReqA = deferred<void>()
      mockLogin.mockResolvedValueOnce({ ...fakeAuthResponse, expires_in: 180 })
      mockRefreshToken.mockReturnValueOnce(refreshReqA.promise)
      mockRevokeAllSessions.mockReturnValueOnce(revokeReqA.promise)
      mockLogout.mockResolvedValueOnce(undefined)

      const store = useAuthStore()
      await store.login({ email: 'test@example.com', password: '123456' })

      // 180s - 120s buffer = 60s -> triggers performTokenRefresh()
      await vi.advanceTimersByTimeAsync(60_000)
      expect(mockRefreshToken).toHaveBeenCalledTimes(1)

      const logoutPromiseA = store.logout()
      expect(store.signingOut).toBe(true)

      refreshReqA.resolve({
        access_token: 'stale-mid-logout-access',
        refresh_token: 'stale-mid-logout-refresh',
        expires_in: 3600,
        token_type: 'Bearer',
      })
      await Promise.resolve()
      await Promise.resolve()

      // Must NOT overwrite in-memory token while signing out
      expect(store.token).toBe('test-token-123')

      revokeReqA.resolve()
      await logoutPromiseA

      expect(store.token).toBeNull()
      expect(store.user).toBeNull()
      expect(store.isAuthenticated).toBe(false)
      expect(localStorage.getItem('auth_token')).toBeNull()
      expect(localStorage.getItem('refresh_token')).toBeNull()
      expect(localStorage.getItem('token_expires_at')).toBeNull()

      // No refresh timer was re-armed
      await vi.advanceTimersByTimeAsync(3600_000)
      expect(mockRefreshToken).toHaveBeenCalledTimes(1)

      // Case B: refresh resolves AFTER logout() already completed (signingOut back to false)
      const refreshReqB = deferred<{ access_token: string; refresh_token: string; expires_in: number; token_type: string }>()
      mockLogin.mockResolvedValueOnce({ ...fakeAuthResponse, expires_in: 180 })
      mockRefreshToken.mockReturnValueOnce(refreshReqB.promise)
      mockRevokeAllSessions.mockResolvedValueOnce(undefined)
      mockLogout.mockResolvedValueOnce(undefined)

      await store.login({ email: 'test@example.com', password: '123456' })
      await vi.advanceTimersByTimeAsync(60_000)
      expect(mockRefreshToken).toHaveBeenCalledTimes(2)

      await store.logout()
      expect(store.signingOut).toBe(false)
      expect(store.isAuthenticated).toBe(false)

      refreshReqB.resolve({
        access_token: 'stale-post-logout-access',
        refresh_token: 'stale-post-logout-refresh',
        expires_in: 3600,
        token_type: 'Bearer',
      })
      await Promise.resolve()
      await Promise.resolve()

      expect(store.token).toBeNull()
      expect(store.isAuthenticated).toBe(false)
      expect(localStorage.getItem('token_expires_at')).toBeNull()
      await vi.advanceTimersByTimeAsync(3600_000)
      expect(mockRefreshToken).toHaveBeenCalledTimes(2)
    })

    it('refuses cross-tab peerResult adoption during and after logout', async () => {
      const peerRefresh = deferred<{ access_token: string; refresh_token: string; expires_in: number; token_type: string }>()
      const revokeReq = deferred<void>()
      mockLogin.mockResolvedValueOnce({ ...fakeAuthResponse, expires_in: 180 })
      mockRefreshToken.mockReturnValueOnce(peerRefresh.promise)
      mockRevokeAllSessions.mockReturnValueOnce(revokeReq.promise)
      mockLogout.mockResolvedValueOnce(undefined)

      const store = useAuthStore()
      await store.login({ email: 'test@example.com', password: '123456' })

      await vi.advanceTimersByTimeAsync(60_000)
      expect(mockRefreshToken).toHaveBeenCalledTimes(1)

      // Another tab rotates tokens in localStorage while this tab starts signing out
      localStorage.setItem('auth_token', 'peer-rotated-access')
      localStorage.setItem('refresh_token', 'peer-rotated-refresh')
      localStorage.setItem('token_expires_at', String(Date.now() + 3600_000))

      const logoutPromise = store.logout()
      expect(store.signingOut).toBe(true)

      // authAPI.refreshToken() adopts peerResult from localStorage and resolves
      peerRefresh.resolve({
        access_token: 'peer-rotated-access',
        refresh_token: 'peer-rotated-refresh',
        expires_in: 3600,
        token_type: 'Bearer',
      })
      await Promise.resolve()
      await Promise.resolve()

      expect(store.token).not.toBe('peer-rotated-access')

      revokeReq.resolve()
      await logoutPromise

      expect(store.token).toBeNull()
      expect(store.user).toBeNull()
      expect(store.isAuthenticated).toBe(false)
      expect(localStorage.getItem('auth_token')).toBeNull()
      expect(localStorage.getItem('refresh_token')).toBeNull()
      expect(localStorage.getItem('token_expires_at')).toBeNull()

      await vi.advanceTimersByTimeAsync(3600_000)
      expect(mockRefreshToken).toHaveBeenCalledTimes(1)
    })

    it('refuses to re-authenticate if another tab cleared localStorage during refresh', async () => {
      const refreshReq = deferred<{ access_token: string; refresh_token: string; expires_in: number; token_type: string }>()
      mockLogin.mockResolvedValueOnce({ ...fakeAuthResponse, expires_in: 180 })
      mockRefreshToken.mockReturnValueOnce(refreshReq.promise)

      const store = useAuthStore()
      await store.login({ email: 'test@example.com', password: '123456' })
      await vi.advanceTimersByTimeAsync(60_000)
      expect(mockRefreshToken).toHaveBeenCalledTimes(1)

      // Peer tab signed out and wiped localStorage
      localStorage.removeItem('auth_token')
      localStorage.removeItem('refresh_token')
      localStorage.removeItem('token_expires_at')

      refreshReq.resolve({
        access_token: 'resurrected-access',
        refresh_token: 'resurrected-refresh',
        expires_in: 3600,
        token_type: 'Bearer',
      })
      await Promise.resolve()
      await Promise.resolve()

      expect(store.token).toBe('test-token-123')
      expect(localStorage.getItem('token_expires_at')).toBeNull()
      await vi.advanceTimersByTimeAsync(3600_000)
      expect(mockRefreshToken).toHaveBeenCalledTimes(1)
    })

    it('discards stale refresh when user switches session while refresh is in flight', async () => {
      const staleRefresh = deferred<{ access_token: string; refresh_token: string; expires_in: number; token_type: string }>()
      mockLogin.mockResolvedValueOnce({ ...fakeAuthResponse, expires_in: 180 })
      mockRefreshToken.mockReturnValueOnce(staleRefresh.promise)

      const store = useAuthStore()
      await store.login({ email: 'test@example.com', password: '123456' })
      await vi.advanceTimersByTimeAsync(60_000)
      expect(mockRefreshToken).toHaveBeenCalledTimes(1)

      // Switch to User 2 via setAuthFromResponse while User 1's refresh is in flight
      store.setAuthFromResponse({
        access_token: 'user2-access-token',
        refresh_token: 'user2-refresh-token',
        expires_in: 7200,
        token_type: 'Bearer',
        user: { ...fakeAdminUser, id: 2 },
      })
      const user2ExpiresAt = localStorage.getItem('token_expires_at')

      // User 1's stale refresh settles -> must NOT overwrite User 2
      staleRefresh.resolve({
        access_token: 'user1-stale-access',
        refresh_token: 'user1-stale-refresh',
        expires_in: 180,
        token_type: 'Bearer',
      })
      await Promise.resolve()
      await Promise.resolve()

      expect(store.user?.id).toBe(2)
      expect(store.token).toBe('user2-access-token')
      expect(localStorage.getItem('refresh_token')).toBe('user2-refresh-token')
      expect(localStorage.getItem('token_expires_at')).toBe(user2ExpiresAt)

      // Advancing past User 1's 60s refresh window must NOT trigger a refresh (User 2 has 7080s left)
      await vi.advanceTimersByTimeAsync(120_000)
      expect(mockRefreshToken).toHaveBeenCalledTimes(1)
    })

    it('stops proactive token refresh timer when store scope is disposed', async () => {
      mockLogin.mockResolvedValueOnce({ ...fakeAuthResponse, expires_in: 300 })
      const store = useAuthStore()
      await store.login({ email: 'test@example.com', password: '123456' })

      // Dispose before the 180s proactive refresh fires
      store.$dispose()
      await vi.advanceTimersByTimeAsync(600_000)

      expect(mockRefreshToken).not.toHaveBeenCalled()
    })

    it('keeps scheduled proactive token refresh alive across same-user profile_revision and role updates', async () => {
      const expiresAt = Date.now() + 300_000
      localStorage.setItem('auth_token', 'saved-token')
      localStorage.setItem('refresh_token', 'saved-refresh')
      localStorage.setItem('token_expires_at', String(expiresAt))
      localStorage.setItem(
        'auth_user',
        JSON.stringify({
          ...fakeUser,
          tenant_isolated: true,
          tenant_profile: {
            site_name: 'Partner',
            site_subtitle: '',
            site_logo: '',
            contact_url: '',
            footer_text: '',
            affiliate_enabled: false,
            usage_user_ranking_enabled: false,
            tenant_active: true,
            profile_revision: 'rev-1',
          },
        }),
      )

      // checkAuth() triggers refreshUser(), which returns a newer profile_revision and role for the SAME user id.
      mockGetCurrentUser.mockResolvedValueOnce({
        data: {
          ...fakeUser,
          role: 'admin',
          tenant_isolated: true,
          tenant_profile: {
            site_name: 'Partner v2',
            site_subtitle: '',
            site_logo: '',
            contact_url: '',
            footer_text: '',
            affiliate_enabled: true,
            usage_user_ranking_enabled: true,
            tenant_active: true,
            profile_revision: 'rev-2',
          },
        },
      })
      mockRefreshToken.mockResolvedValueOnce({
        access_token: 'proactive-refreshed-token',
        refresh_token: 'proactive-refreshed-refresh',
        expires_in: 3600,
        token_type: 'Bearer',
      })

      const store = useAuthStore()
      store.checkAuth()
      await Promise.resolve()
      await Promise.resolve()

      expect(store.user?.tenant_profile?.profile_revision).toBe('rev-2')
      expect(store.user?.role).toBe('admin')

      // 300s - 120s buffer = 180s -> scheduled proactive refresh must still fire!
      await vi.advanceTimersByTimeAsync(180_000)
      await Promise.resolve()
      await Promise.resolve()

      expect(mockRefreshToken).toHaveBeenCalledTimes(1)
      expect(store.token).toBe('proactive-refreshed-token')
    })

    it('drops an in-flight token refresh that resolves after store $dispose() without writing localStorage or leaking a timer', async () => {
      const pendingRefresh = deferred<{ access_token: string; refresh_token: string; expires_in: number; token_type: string }>()
      mockLogin.mockResolvedValueOnce({ ...fakeAuthResponse, expires_in: 180 })
      mockRefreshToken.mockReturnValueOnce(pendingRefresh.promise)

      const store = useAuthStore()
      await store.login({ email: 'test@example.com', password: '123456' })
      const expiresBefore = localStorage.getItem('token_expires_at')

      await vi.advanceTimersByTimeAsync(60_000)
      expect(mockRefreshToken).toHaveBeenCalledTimes(1)

      // Dispose store while performTokenRefresh is awaiting authAPI.refreshToken()
      store.$dispose()

      pendingRefresh.resolve({
        access_token: 'post-dispose-access',
        refresh_token: 'post-dispose-refresh',
        expires_in: 180,
        token_type: 'Bearer',
      })
      await Promise.resolve()
      await Promise.resolve()

      expect(store.token).toBe('test-token-123')
      expect(localStorage.getItem('token_expires_at')).toBe(expiresBefore)

      // No leaked follow-up timer was scheduled
      await vi.advanceTimersByTimeAsync(300_000)
      expect(mockRefreshToken).toHaveBeenCalledTimes(1)
    })

    it('does not clobber a concurrent login when an earlier logout settles and clears signingOut safely', async () => {
      const revokeReq = deferred<void>()
      mockLogin.mockResolvedValueOnce(fakeAuthResponse)
      mockRevokeAllSessions.mockReturnValueOnce(revokeReq.promise)
      mockLogout.mockResolvedValueOnce(undefined)

      const store = useAuthStore()
      await store.login({ email: 'test@example.com', password: '123456' })

      const logoutPromise = store.logout()
      expect(store.signingOut).toBe(true)

      // New login arrives while prior logout is still awaiting server revocation
      store.setAuthFromResponse({
        access_token: 'new-session-token',
        refresh_token: 'new-session-refresh',
        expires_in: 3600,
        token_type: 'Bearer',
        user: { ...fakeAdminUser, id: 2 },
      })
      expect(store.signingOut).toBe(false)

      revokeReq.resolve()
      await logoutPromise

      // Prior logout must NOT wipe the newer login session
      expect(store.isAuthenticated).toBe(true)
      expect(store.user?.id).toBe(2)
      expect(store.token).toBe('new-session-token')
      expect(store.signingOut).toBe(false)
    })
  })
})
