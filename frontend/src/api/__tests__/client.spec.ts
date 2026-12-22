import { describe, it, expect, vi, beforeEach, afterEach } from 'vitest'
import axios from 'axios'
import type { AxiosInstance } from 'axios'
import { getAppRuntimeContext } from '@runtime/context'

// 需要在导入 client 之前设置 mock
vi.mock('@/i18n', () => ({
  getLocale: () => 'zh-CN',
}))
vi.mock('@runtime/context', () => ({ getAppRuntimeContext: vi.fn() }))

describe('API Client', () => {
  let apiClient: AxiosInstance

  beforeEach(async () => {
    localStorage.clear()
    vi.mocked(getAppRuntimeContext).mockReset()
    sessionStorage.clear()
    window.history.replaceState({}, '', '/')
    // 每次测试重新导入以获取干净的模块状态
    vi.resetModules()
    const mod = await import('@/api/client')
    apiClient = mod.apiClient
  })

  afterEach(() => {
    vi.restoreAllMocks()
    vi.unstubAllEnvs()
  })

  // --- 请求拦截器 ---

  describe('请求拦截器', () => {
    it('规范化相对 API base，避免在回调页拼出相对 v1 路径', async () => {
      vi.resetModules()
      vi.stubEnv('VITE_API_BASE_URL', 'api/v1')

      const mod = await import('@/api/client')

      expect(mod.apiClient.defaults.baseURL).toBe('/api/v1')
      expect(mod.buildApiUrl('/auth/oauth/github/callback?code=abc')).toBe(
        '/api/v1/auth/oauth/github/callback?code=abc'
      )
    })

    it('自动附加 Authorization 头', async () => {
      localStorage.setItem('auth_token', 'my-jwt-token')

      // 拦截实际请求
      const adapter = vi.fn().mockResolvedValue({
        status: 200,
        data: { code: 0, data: {} },
        headers: {},
        config: {},
        statusText: 'OK',
      })
      apiClient.defaults.adapter = adapter

      await apiClient.get('/test')

      const config = adapter.mock.calls[0][0]
      expect(config.headers.get('Authorization')).toBe('Bearer my-jwt-token')
    })

    it('无 token 时不附加 Authorization 头', async () => {
      const adapter = vi.fn().mockResolvedValue({
        status: 200,
        data: { code: 0, data: {} },
        headers: {},
        config: {},
        statusText: 'OK',
      })
      apiClient.defaults.adapter = adapter

      await apiClient.get('/test')

      const config = adapter.mock.calls[0][0]
      expect(config.headers.get('Authorization')).toBeFalsy()
    })

    it('GET 请求自动附加 timezone 参数', async () => {
      const adapter = vi.fn().mockResolvedValue({
        status: 200,
        data: { code: 0, data: {} },
        headers: {},
        config: {},
        statusText: 'OK',
      })
      apiClient.defaults.adapter = adapter

      await apiClient.get('/test')

      const config = adapter.mock.calls[0][0]
      expect(config.params).toHaveProperty('timezone')
    })

    it('GET 大小写不敏感附加 timezone，保留调用方显式值且不原地修改 params', async () => {
      const adapter = vi.fn().mockResolvedValue({
        status: 200,
        data: { code: 0, data: {} },
        headers: {},
        config: {},
        statusText: 'OK',
      })
      apiClient.defaults.adapter = adapter

      await apiClient.request({ method: 'GET', url: '/test-upper' })
      expect(adapter.mock.calls[0][0].params.timezone).toBeTruthy()

      const explicitParams = { page: 1, timezone: 'Asia/Tokyo' }
      await apiClient.get('/test-explicit', { params: explicitParams })
      expect(adapter.mock.calls[1][0].params).toEqual({ page: 1, timezone: 'Asia/Tokyo' })
      expect(adapter.mock.calls[1][0].params).not.toBe(explicitParams)

      const blankParams = { page: 2, timezone: '   ' }
      await apiClient.get('/test-blank', { params: blankParams })
      expect(adapter.mock.calls[2][0].params.timezone).toBeTruthy()
      expect(adapter.mock.calls[2][0].params.timezone.trim()).not.toBe('')
      expect(blankParams.timezone).toBe('   ')

      const uspMissing = new URLSearchParams({ page: '3' })
      await apiClient.get('/test-usp-missing', { params: uspMissing })
      expect(adapter.mock.calls[3][0].params).toBeInstanceOf(URLSearchParams)
      expect(adapter.mock.calls[3][0].params.get('timezone')).toBeTruthy()
      expect(uspMissing.has('timezone')).toBe(false)

      const uspExplicit = new URLSearchParams({ timezone: 'Europe/London' })
      await apiClient.get('/test-usp-explicit', { params: uspExplicit })
      expect(adapter.mock.calls[4][0].params.get('timezone')).toBe('Europe/London')
      expect(adapter.mock.calls[4][0].params).not.toBe(uspExplicit)

      await apiClient.get('/test-url-tz?timezone=America/New_York')
      expect(adapter.mock.calls[5][0].params?.timezone).toBeUndefined()

      vi.spyOn(Intl, 'DateTimeFormat').mockImplementation(() => ({
        resolvedOptions: () => ({ timeZone: '' }),
      }) as unknown as Intl.DateTimeFormat)
      await apiClient.get('/test-empty-tz-fallback')
      expect(adapter.mock.calls[6][0].params.timezone).toBe('UTC')
    })

    it('报表类 GET 请求统一使用 180s 超时预算', async () => {
      const adapter = vi.fn().mockResolvedValue({
        status: 200,
        data: { code: 0, data: {} },
        headers: {},
        config: {},
        statusText: 'OK',
      })
      apiClient.defaults.adapter = adapter

      await apiClient.get('/admin/usage/stats')
      await apiClient.get('/admin/accounts/28659/stats')
      await apiClient.get('/admin/ops/errors')

      expect(adapter.mock.calls[0][0].timeout).toBe(180000)
      expect(adapter.mock.calls[1][0].timeout).toBe(180000)
      expect(adapter.mock.calls[2][0].timeout).toBe(180000)
    })

    it('POST 请求不附加 timezone 参数', async () => {
      const adapter = vi.fn().mockResolvedValue({
        status: 200,
        data: { code: 0, data: {} },
        headers: {},
        config: {},
        statusText: 'OK',
      })
      apiClient.defaults.adapter = adapter

      await apiClient.post('/test', { foo: 'bar' })

      const config = adapter.mock.calls[0][0]
      expect(config.params?.timezone).toBeUndefined()
    })

    it('请求默认带 withCredentials 以支持跨域 cookie', async () => {
      const adapter = vi.fn().mockResolvedValue({
        status: 200,
        data: { code: 0, data: {} },
        headers: {},
        config: {},
        statusText: 'OK',
      })
      apiClient.defaults.adapter = adapter

      await apiClient.post('/auth/oauth/bind-token')

      const config = adapter.mock.calls[0][0]
      expect(config.withCredentials).toBe(true)
    })

    it('Admin API 在进入管理页面前也带 Admin UI 标记', async () => {
      const adapter = vi.fn().mockResolvedValue({
        status: 200,
        data: { code: 0, data: {} },
        headers: {},
        config: {},
        statusText: 'OK',
      })
      apiClient.defaults.adapter = adapter

      await apiClient.get('/admin/users')

      const config = adapter.mock.calls[0][0]
      expect(config.headers.get('X-Admin-UI-Request')).toBe('1')
    })

    it('管理页面调用共享 API 时带 Admin UI 标记', async () => {
      window.history.replaceState({}, '', '/admin/dashboard')
      const adapter = vi.fn().mockResolvedValue({
        status: 200,
        data: { code: 0, data: {} },
        headers: {},
        config: {},
        statusText: 'OK',
      })
      apiClient.defaults.adapter = adapter

      await apiClient.get('/groups/available')

      const config = adapter.mock.calls[0][0]
      expect(config.headers.get('X-Admin-UI-Request')).toBe('1')
    })

    it('普通用户页面调用共享 API 时不带 Admin UI 标记', async () => {
      const adapter = vi.fn().mockResolvedValue({
        status: 200,
        data: { code: 0, data: {} },
        headers: {},
        config: {},
        statusText: 'OK',
      })
      apiClient.defaults.adapter = adapter

      await apiClient.get('/groups/available')

      const config = adapter.mock.calls[0][0]
      expect(config.headers.get('X-Admin-UI-Request')).toBeFalsy()
    })

    it('用户侧 timing API 自动带 User UI 标记', async () => {
      const adapter = vi.fn().mockResolvedValue({
        status: 200,
        data: { code: 0, data: {} },
        headers: {},
        config: {},
        statusText: 'OK',
      })
      apiClient.defaults.adapter = adapter

      await apiClient.get('/auth/me')

      const config = adapter.mock.calls[0][0]
      expect(config.headers.get('X-User-UI-Request')).toBe('1')
      expect(config.headers.get('X-Admin-UI-Request')).toBeFalsy()
    })

    it('支付用户 API 带 User UI 标记，公开支付 API 不带', async () => {
      const adapter = vi.fn().mockResolvedValue({
        status: 200,
        data: { code: 0, data: {} },
        headers: {},
        config: {},
        statusText: 'OK',
      })
      apiClient.defaults.adapter = adapter

      await apiClient.get('/payment/plans')
      expect(adapter.mock.calls[0][0].headers.get('X-User-UI-Request')).toBe('1')

      await apiClient.post('/payment/public/orders/verify', {})
      expect(adapter.mock.calls[1][0].headers.get('X-User-UI-Request')).toBeFalsy()
    })

    it('管理页调用共享 API 时同时带 Admin 与 User UI 标记', async () => {
      window.history.replaceState({}, '', '/admin/dashboard')
      const adapter = vi.fn().mockResolvedValue({
        status: 200,
        data: { code: 0, data: {} },
        headers: {},
        config: {},
        statusText: 'OK',
      })
      apiClient.defaults.adapter = adapter

      await apiClient.get('/keys')

      const config = adapter.mock.calls[0][0]
      expect(config.headers.get('X-Admin-UI-Request')).toBe('1')
      expect(config.headers.get('X-User-UI-Request')).toBe('1')
    })
  })

  // --- 响应拦截器 ---

  describe('响应拦截器', () => {
    it('code=0 时解包 data 字段', async () => {
      const adapter = vi.fn().mockResolvedValue({
        status: 200,
        data: { code: 0, data: { name: 'test' }, message: 'ok' },
        headers: {},
        config: {},
        statusText: 'OK',
      })
      apiClient.defaults.adapter = adapter

      const response = await apiClient.get('/test')
      expect(response.data).toEqual({ name: 'test' })
    })

    it('preserves Retry-After when a table request is rate limited', async () => {
      apiClient.defaults.adapter = vi.fn().mockRejectedValue({
        response: {
          status: 429,
          data: { code: 'RATE_LIMITED', message: 'Too many requests' },
          headers: new axios.AxiosHeaders({ 'Retry-After': '12' }),
        },
        config: { url: '/usage' },
      })
      await expect(apiClient.get('/usage')).rejects.toMatchObject({
        status: 429,
        code: 'RATE_LIMITED',
        retryAfter: '12',
      })
    })

    it('preserves Retry-After through the cookieSession early return', async () => {
      vi.mocked(getAppRuntimeContext).mockReturnValue({ cookieSession: true } as NonNullable<ReturnType<typeof getAppRuntimeContext>>)
      apiClient.defaults.adapter = vi.fn().mockRejectedValue({
        response: {
          status: 429,
          data: { code: 'RATE_LIMITED', message: 'Too many requests' },
          headers: new axios.AxiosHeaders({ 'Retry-After': '12' }),
        },
        config: { url: '/usage' },
      })
      await expect(apiClient.get('/usage')).rejects.toMatchObject({
        status: 429,
        code: 'RATE_LIMITED',
        retryAfter: '12',
      })
      vi.mocked(getAppRuntimeContext).mockReset()
    })


    it('code!=0 时拒绝并返回结构化错误', async () => {
      const adapter = vi.fn().mockResolvedValue({
        status: 200,
        data: { code: 1001, message: '参数错误', data: null },
        headers: {},
        config: {},
        statusText: 'OK',
      })
      apiClient.defaults.adapter = adapter

      await expect(apiClient.get('/test')).rejects.toEqual(
        expect.objectContaining({
          code: 1001,
          message: '参数错误',
        })
      )
    })

    it('部署与运营合规未确认时广播事件且保留登录态', async () => {
      localStorage.setItem('auth_token', 'admin-token')
      const listener = vi.fn()
      window.addEventListener('admin-compliance-required', listener)

      const adapter = vi.fn().mockRejectedValue({
        response: {
          status: 423,
          data: {
            code: 'ADMIN_COMPLIANCE_ACK_REQUIRED',
            message: 'administrator compliance acknowledgement is required',
            metadata: {
              version: 'v2026.06.10',
              document_path_zh: 'docs/legal/admin-compliance.zh.md',
              document_path_en: 'docs/legal/admin-compliance.en.md',
            },
          },
        },
        config: {
          url: '/admin/users',
          headers: { Authorization: 'Bearer admin-token' },
        },
        code: 'ERR_BAD_REQUEST',
      })
      apiClient.defaults.adapter = adapter

      await expect(apiClient.get('/admin/users')).rejects.toEqual(
        expect.objectContaining({
          status: 423,
          code: 'ADMIN_COMPLIANCE_ACK_REQUIRED',
          metadata: expect.objectContaining({
            version: 'v2026.06.10',
          }),
        })
      )

      expect(listener).toHaveBeenCalledTimes(1)
      expect((listener.mock.calls[0][0] as CustomEvent).detail).toEqual(
        expect.objectContaining({
          version: 'v2026.06.10',
        })
      )
      expect(localStorage.getItem('auth_token')).toBe('admin-token')

      window.removeEventListener('admin-compliance-required', listener)
    })
  })

  // --- 401 Token 刷新 ---

  describe('401 Token 刷新', () => {
    it('无 refresh_token 时 401 清除 localStorage', async () => {
      localStorage.setItem('auth_token', 'expired-token')
      // 不设置 refresh_token

      // Mock window.location
      const originalLocation = window.location
      Object.defineProperty(window, 'location', {
        value: { ...originalLocation, pathname: '/dashboard', href: '/dashboard' },
        writable: true,
      })

      const adapter = vi.fn().mockRejectedValue({
        response: {
          status: 401,
          data: { code: 'TOKEN_EXPIRED', message: 'Token expired' },
        },
        config: {
          url: '/test',
          headers: { Authorization: 'Bearer expired-token' },
        },
        code: 'ERR_BAD_REQUEST',
      })
      apiClient.defaults.adapter = adapter

      await expect(apiClient.get('/test')).rejects.toBeDefined()

      expect(localStorage.getItem('auth_token')).toBeNull()

      // 恢复 location
      Object.defineProperty(window, 'location', {
        value: originalLocation,
        writable: true,
      })
    })

    it('有 refresh_token 时刷新并重试原请求', async () => {
      localStorage.setItem('auth_token', 'expired-token')
      localStorage.setItem('refresh_token', 'refresh-token')
      localStorage.setItem('token_expires_at', String(Date.now() - 1))
      localStorage.setItem('auth_user', JSON.stringify({ id: 7 }))

      const adapter = vi.fn()
        .mockRejectedValueOnce({
          response: {
            status: 401,
            data: { code: 'TOKEN_EXPIRED', message: 'Token expired' },
          },
          config: {
            url: '/test',
            headers: { Authorization: 'Bearer expired-token' },
          },
          code: 'ERR_BAD_REQUEST',
        })
        .mockResolvedValueOnce({
          status: 200,
          data: { code: 0, data: { ok: true } },
          headers: {},
          config: {},
          statusText: 'OK',
        })
      apiClient.defaults.adapter = adapter
      vi.spyOn(axios, 'post').mockResolvedValueOnce({
        data: {
          code: 0,
          message: 'ok',
          data: {
            access_token: 'new-token',
            refresh_token: 'new-refresh-token',
            expires_in: 3600,
            token_type: 'Bearer',
          },
        },
      })

      await expect(apiClient.get('/test')).resolves.toMatchObject({ data: { ok: true } })

      expect(adapter).toHaveBeenCalledTimes(2)
      expect(localStorage.getItem('auth_token')).toBe('new-token')
      expect(localStorage.getItem('refresh_token')).toBe('new-refresh-token')
      expect(adapter.mock.calls[1][0].headers.get('Authorization')).toBe('Bearer new-token')
    })

    it.each([429, 500, 503, 0])('刷新暂时失败（%s）时保留会话并返回实际状态', async (status) => {
      localStorage.setItem('auth_token', 'expired-token')
      localStorage.setItem('refresh_token', 'refresh-token')
      localStorage.setItem('auth_user', JSON.stringify({ id: 7 }))
      localStorage.setItem('token_expires_at', '123')
      const refreshError = new axios.AxiosError('Refresh unavailable', 'ERR_NETWORK')
      if (status) {
        refreshError.response = {
          status, data: { message: 'Please try again later' }, statusText: '',
          headers: {}, config: { headers: new axios.AxiosHeaders() },
        }
      }
      const refresh = await import('@/api/tokenRefresh')
      vi.spyOn(refresh, 'refreshAuthTokens').mockRejectedValueOnce(refreshError)
      const adapter = vi.fn().mockRejectedValueOnce({
        response: { status: 401, data: { code: 'TOKEN_EXPIRED' } },
        config: { url: '/test', headers: { Authorization: 'Bearer expired-token' } },
      })
      apiClient.defaults.adapter = adapter

      await expect(apiClient.get('/test')).rejects.toMatchObject({
        status, code: 'TOKEN_REFRESH_UNAVAILABLE',
        message: status ? 'Please try again later' : 'Refresh unavailable',
      })
      expect(adapter).toHaveBeenCalledTimes(1)
      expect(localStorage.getItem('auth_token')).toBe('expired-token')
      expect(localStorage.getItem('refresh_token')).toBe('refresh-token')
      expect(localStorage.getItem('auth_user')).toBe(JSON.stringify({ id: 7 }))
      expect(localStorage.getItem('token_expires_at')).toBe('123')
      expect(sessionStorage.getItem('auth_expired')).toBeNull()
      expect(window.location.pathname).toBe('/')
    })

    it.each([
      [401, 'REFRESH_TOKEN_INVALID'],
      [401, 'REFRESH_TOKEN_EXPIRED'],
      [401, 'REFRESH_TOKEN_REUSE'],
      [401, 'REFRESH_TOKEN_SESSION_EXPIRED'],
      [401, 'SESSION_BINDING_MISMATCH'],
      [401, 'TOKEN_REVOKED'],
      [403, 'USER_NOT_ACTIVE'],
      [403, 'BACKEND_MODE_ADMIN_ONLY']
    ])('服务端明确拒绝这枚刷新令牌（%s %s）时清除失效会话', async (status, reason) => {
      window.history.replaceState({}, '', '/login')
      localStorage.setItem('auth_token', 'expired-token')
      localStorage.setItem('refresh_token', 'refresh-token')
      localStorage.setItem('auth_user', JSON.stringify({ id: 7 }))
      localStorage.setItem('token_expires_at', '123')
      const refreshError = Object.assign(new axios.AxiosError('Refresh rejected'), {
        response: { status, data: { code: status, message: 'rejected', reason } }
      })
      const refresh = await import('@/api/tokenRefresh')
      vi.spyOn(refresh, 'refreshAuthTokens').mockRejectedValueOnce(refreshError)
      apiClient.defaults.adapter = vi.fn().mockRejectedValueOnce({
        response: { status: 401, data: { code: 'TOKEN_EXPIRED' } },
        config: { url: '/test', headers: { Authorization: 'Bearer expired-token' } },
      })

      await expect(apiClient.get('/test')).rejects.toMatchObject({ status: 401, code: 'TOKEN_REFRESH_FAILED' })
      for (const key of ['auth_token', 'refresh_token', 'auth_user', 'token_expires_at']) {
        expect(localStorage.getItem(key)).toBeNull()
      }
      expect(sessionStorage.getItem('auth_expired')).toBe('1')
    })

    // 评审：Cloudflare / 雷池的 403 / 468 / 408、没有业务码的 4xx、200 返回 HTML，都不是令牌被拒——
    // 不能因此清掉用户的登录态。
    it.each([
      ['403 from the edge (HTML body)', Object.assign(new axios.AxiosError('Forbidden'), { response: { status: 403, data: '<html>blocked</html>' } })],
      ['468 from the WAF', Object.assign(new axios.AxiosError('Blocked'), { response: { status: 468, data: '<html>challenge</html>' } })],
      ['408 from a gateway', Object.assign(new axios.AxiosError('Timeout'), { response: { status: 408, data: '' } })],
      ['400', Object.assign(new axios.AxiosError('Bad request'), { response: { status: 400, data: { message: 'bad' } } })],
      ['401 without a business code', Object.assign(new axios.AxiosError('Unauthorized'), { response: { status: 401, data: { code: 401, message: 'Unauthorized' } } })],
      ['200 that is not the expected JSON', Object.assign(new Error('Token refresh failed'), { code: 'ERR_BAD_REFRESH_RESPONSE' })],
      ['a plain Error', new Error('Invalid refresh response')]
    ])('刷新失败但不是令牌被拒（%s）时保留会话', async (_name, refreshError) => {
      localStorage.setItem('auth_token', 'expired-token')
      localStorage.setItem('refresh_token', 'refresh-token')
      localStorage.setItem('auth_user', JSON.stringify({ id: 7 }))
      localStorage.setItem('token_expires_at', '123')
      const refresh = await import('@/api/tokenRefresh')
      vi.spyOn(refresh, 'refreshAuthTokens').mockRejectedValueOnce(refreshError)
      apiClient.defaults.adapter = vi.fn().mockRejectedValueOnce({
        response: { status: 401, data: { code: 'TOKEN_EXPIRED' } },
        config: { url: '/test', headers: { Authorization: 'Bearer expired-token' } },
      })

      await expect(apiClient.get('/test')).rejects.toMatchObject({ code: 'TOKEN_REFRESH_UNAVAILABLE' })
      expect(localStorage.getItem('auth_token')).toBe('expired-token')
      expect(localStorage.getItem('refresh_token')).toBe('refresh-token')
      expect(localStorage.getItem('auth_user')).toBe(JSON.stringify({ id: 7 }))
      expect(localStorage.getItem('token_expires_at')).toBe('123')
      expect(sessionStorage.getItem('auth_expired')).toBeNull()
      expect(window.location.pathname).toBe('/')
    })

    it('刷新期间换号时旧请求不会清除新会话', async () => {
      localStorage.setItem('auth_token', 'user-a-access')
      localStorage.setItem('refresh_token', 'user-a-refresh')
      localStorage.setItem('token_expires_at', String(Date.now() - 1))
      localStorage.setItem('auth_user', JSON.stringify({ id: 7 }))

      apiClient.defaults.adapter = vi.fn().mockRejectedValueOnce({
        response: {
          status: 401,
          data: { code: 'TOKEN_EXPIRED', message: 'Token expired' },
        },
        config: {
          url: '/test',
          headers: { Authorization: 'Bearer user-a-access' },
        },
        code: 'ERR_BAD_REQUEST',
      })

      let rejectRefresh!: (reason: Error) => void
      vi.spyOn(axios, 'post').mockImplementationOnce(
        () => new Promise((_resolve, reject) => {
          rejectRefresh = reject
        })
      )

      const staleRequest = apiClient.get('/test')
      await vi.waitFor(() => expect(axios.post).toHaveBeenCalledTimes(1))

      localStorage.setItem('auth_token', 'user-b-access')
      localStorage.setItem('refresh_token', 'user-b-refresh')
      localStorage.setItem('token_expires_at', String(Date.now() + 3600_000))
      localStorage.setItem('auth_user', JSON.stringify({ id: 8 }))
      rejectRefresh(new Error('stale refresh failed'))

      await expect(staleRequest).rejects.toMatchObject({ code: 'AUTH_SESSION_CHANGED' })
      expect(localStorage.getItem('auth_token')).toBe('user-b-access')
      expect(localStorage.getItem('refresh_token')).toBe('user-b-refresh')
      expect(localStorage.getItem('auth_user')).toBe(JSON.stringify({ id: 8 }))
      expect(window.location.pathname).toBe('/')
    })
  })

  // --- 网络错误 ---

  describe('网络错误', () => {
    it('网络错误返回 status 0 的错误', async () => {
      const adapter = vi.fn().mockRejectedValue({
        code: 'ERR_NETWORK',
        message: 'Network Error',
        config: { url: '/test' },
        // 没有 response
      })
      apiClient.defaults.adapter = adapter

      await expect(apiClient.get('/test')).rejects.toEqual(
        expect.objectContaining({
          status: 0,
          message: 'Network error. Please check your connection.',
        })
      )
    })
  })

  // --- 领域错误本地化 ---

  describe('领域错误本地化', () => {
    it('403 TICKET_MIN_BALANCE_REQUIRED 在拦截器中返回本地化文案并保留 reason 与 metadata', async () => {
      const { registerGlobalErrorTranslator } = await import('@/utils/apiError')
      registerGlobalErrorTranslator((key, params) => {
        if (key === 'tickets.errors.TICKET_MIN_BALANCE_REQUIRED') {
          return `账户余额满 ${params?.min_balance} 元才可发起工单，请先充值后再提交`
        }
        return undefined
      })
      try {
        const adapter = vi.fn().mockRejectedValue({
          response: {
            status: 403,
            data: {
              code: 403,
              reason: 'TICKET_MIN_BALANCE_REQUIRED',
              message: 'raw english backend error',
              metadata: { min_balance: '20.00', current_balance: '5.50' },
            },
            headers: {},
          },
          config: { url: '/tickets' },
        })
        apiClient.defaults.adapter = adapter

        await expect(apiClient.post('/tickets', {})).rejects.toEqual(
          expect.objectContaining({
            status: 403,
            reason: 'TICKET_MIN_BALANCE_REQUIRED',
            message: '账户余额满 20 元才可发起工单，请先充值后再提交',
            metadata: { min_balance: '20.00', current_balance: '5.50' },
          }),
        )
      } finally {
        registerGlobalErrorTranslator(null)
      }
    })
  })

  // --- 请求取消 ---

  describe('请求取消', () => {
    it('取消的请求保持原始取消错误', async () => {
      const source = axios.CancelToken.source()

      const adapter = vi.fn().mockRejectedValue(
        new axios.Cancel('Operation canceled')
      )
      apiClient.defaults.adapter = adapter

      await expect(
        apiClient.get('/test', { cancelToken: source.token })
      ).rejects.toBeDefined()
    })
  })
})
