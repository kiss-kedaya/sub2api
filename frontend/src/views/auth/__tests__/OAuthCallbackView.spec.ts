import { mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import OAuthCallbackView from '@/views/auth/OAuthCallbackView.vue'

const {
  routeState,
  locationState,
  routerReplaceMock,
  showErrorMock,
  showSuccessMock,
  setTokenMock,
  adoptCookieSessionMock,
  login2FAMock,
  copyToClipboardMock,
  exchangePendingOAuthCompletionMock,
  exchangeOAuthLoginCodeMock,
  login2FAPasskeyFinishMock,
  acceptLoginChallengeMock,
  passkeyIsSupportedMock,
  apiPostMock,
} = vi.hoisted(() => ({
  routeState: {
    path: '/auth/callback',
    query: {} as Record<string, unknown>,
  },
  locationState: {
    current: {
      href: 'http://localhost/auth/callback',
      hash: '',
    } as { href: string; hash: string },
  },
  routerReplaceMock: vi.fn(),
  showErrorMock: vi.fn(),
  showSuccessMock: vi.fn(),
  setTokenMock: vi.fn(),
  adoptCookieSessionMock: vi.fn(),
  login2FAMock: vi.fn(),
  copyToClipboardMock: vi.fn(),
  exchangePendingOAuthCompletionMock: vi.fn(),
  exchangeOAuthLoginCodeMock: vi.fn(),
  login2FAPasskeyFinishMock: vi.fn(),
  acceptLoginChallengeMock: vi.fn(),
  passkeyIsSupportedMock: vi.fn(() => true),
  apiPostMock: vi.fn(),
}))

vi.mock('vue-router', () => ({
  useRoute: () => routeState,
  useRouter: () => ({
    replace: (...args: any[]) => routerReplaceMock(...args),
  }),
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string) => key,
  }),
}))

vi.mock('@/stores', () => ({
  useAuthStore: () => ({
    setToken: (...args: any[]) => setTokenMock(...args),
    adoptCookieSession: (...args: any[]) => adoptCookieSessionMock(...args),
    login2FA: (...args: any[]) => login2FAMock(...args),
  }),
  useAppStore: () => ({
    showError: (...args: any[]) => showErrorMock(...args),
    showSuccess: (...args: any[]) => showSuccessMock(...args),
  }),
}))

vi.mock('@/api/client', () => ({
  apiClient: {
    post: (...args: any[]) => apiPostMock(...args),
  },
}))

vi.mock('@/api/auth', async () => {
  const actual = await vi.importActual<typeof import('@/api/auth')>('@/api/auth')
  return {
    ...actual,
    exchangePendingOAuthCompletion: (...args: any[]) => exchangePendingOAuthCompletionMock(...args),
    exchangeOAuthLoginCode: (...args: any[]) => exchangeOAuthLoginCodeMock(...args),
    login2FAPasskeyFinish: (...args: any[]) => login2FAPasskeyFinishMock(...args),
    persistOAuthTokenContext: vi.fn(),
  }
})

vi.mock('@/api/passkey', () => ({
  passkeyAPI: {
    isSupported: () => passkeyIsSupportedMock(),
    acceptLoginChallenge: (...args: any[]) => acceptLoginChallengeMock(...args),
  },
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({
    copyToClipboard: (...args: any[]) => copyToClipboardMock(...args),
  }),
}))

describe('OAuthCallbackView', () => {
  beforeEach(() => {
    routeState.path = '/auth/callback'
    routeState.query = {}
    locationState.current = {
      href: 'http://localhost/auth/callback',
      hash: '',
    }
    Object.defineProperty(window, 'location', {
      configurable: true,
      value: locationState.current,
    })
    routerReplaceMock.mockReset()
    showErrorMock.mockReset()
    showSuccessMock.mockReset()
    setTokenMock.mockReset()
    adoptCookieSessionMock.mockReset()
    login2FAMock.mockReset()
    copyToClipboardMock.mockReset()
    exchangePendingOAuthCompletionMock.mockReset()
    exchangeOAuthLoginCodeMock.mockReset()
    login2FAPasskeyFinishMock.mockReset()
    acceptLoginChallengeMock.mockReset()
    passkeyIsSupportedMock.mockReset()
    passkeyIsSupportedMock.mockReturnValue(true)
    apiPostMock.mockReset()
    window.sessionStorage.clear()
    vi.spyOn(window.history, 'replaceState').mockImplementation(() => {})
  })
  afterEach(() => vi.restoreAllMocks())

  it('renders localized callback copy actions', () => {
    routeState.query = {
      code: 'oauth-code',
      state: 'oauth-state',
    }

    const wrapper = mount(OAuthCallbackView)

    expect(wrapper.text()).toContain('auth.oauth.callbackTitle')
    expect(wrapper.text()).toContain('auth.oauth.callbackHint')
    expect(wrapper.text()).toContain('common.copy')
    expect(wrapper.find('input[value="oauth-code"]').exists()).toBe(true)
    expect(wrapper.find('input[value="oauth-state"]').exists()).toBe(true)
    const readonlyInputs = wrapper.findAll('input[readonly]')
    expect(readonlyInputs).toHaveLength(3)
    for (const input of readonlyInputs) {
      expect(input.classes()).toContain('min-w-0')
      expect(input.classes()).toContain('flex-1')
    }
  })

  it('shows query errors with a return to login instead of manual code fields', () => {
    routeState.query = {
      error: 'oauth failed',
    }

    const wrapper = mount(OAuthCallbackView)

    expect(wrapper.text()).toContain('oauth failed')
    expect(wrapper.text()).toContain('auth.backToLogin')
    expect(wrapper.find('input[readonly]').exists()).toBe(false)
    expect(wrapper.find('.bg-red-50').exists()).toBe(false)
  })

  it.each(['github', 'google'] as const)('shows a recoverable error for a %s state rejection without the legacy copy form', async () => {
    routeState.path = '/auth/oauth/callback'
    locationState.current.hash = '#error=invalid_state&error_message=invalid+oauth+state'
    const wrapper = mount(OAuthCallbackView)
    await vi.dynamicImportSettled()

    expect(wrapper.text()).toContain('auth.oauth.invalidCallbackTitle')
    expect(wrapper.text()).toContain('invalid oauth state')
    expect(wrapper.text()).toContain('auth.backToLogin')
    expect(wrapper.find('input[readonly]').exists()).toBe(false)
    expect(exchangePendingOAuthCompletionMock).not.toHaveBeenCalled()
  })

  it('adopts the BFF cookie session after the callback marker and strips the fragment first', async () => {
    Object.assign(locationState.current, {
      href: 'http://localhost/auth/oauth/callback?source=oauth',
      hash: '#session_managed=1&redirect=%2Fsettings',
      pathname: '/auth/oauth/callback',
      search: '?source=oauth',
    })
    adoptCookieSessionMock.mockResolvedValue({ id: 7 })

    mount(OAuthCallbackView)
    await vi.dynamicImportSettled()

    expect(window.history.replaceState).toHaveBeenCalledWith(window.history.state, '', '/auth/oauth/callback?source=oauth')
    expect(adoptCookieSessionMock).toHaveBeenCalledTimes(1)
    expect(setTokenMock).not.toHaveBeenCalled()
    expect(routerReplaceMock).toHaveBeenCalledWith('/settings')
  })

  it('does not render manual copy fields for direct email oauth callback visits', async () => {
    routeState.path = '/auth/oauth/callback'
    exchangePendingOAuthCompletionMock.mockRejectedValue(new Error('pending session not found'))

    const wrapper = mount(OAuthCallbackView)
    await vi.dynamicImportSettled()

    expect(exchangePendingOAuthCompletionMock).toHaveBeenCalledTimes(1)
    expect(wrapper.text()).toContain('auth.oauth.invalidCallbackTitle')
    expect(wrapper.text()).toContain('auth.oauth.invalidCallbackHint')
    expect(wrapper.find('input[readonly]').exists()).toBe(false)
  })

  it.each(['github', 'google'])('adopts a %s pending completion owned by the BFF', async (provider) => {
    routeState.path = '/auth/oauth/callback'
    window.sessionStorage.setItem('email_oauth_pending_provider', provider)
    exchangePendingOAuthCompletionMock.mockResolvedValue({ access_token: '', session_managed: true, redirect: '/settings' })
    adoptCookieSessionMock.mockResolvedValue({ id: 7 })
    mount(OAuthCallbackView)
    await vi.dynamicImportSettled()
    expect(adoptCookieSessionMock).toHaveBeenCalledTimes(1)
    expect(setTokenMock).not.toHaveBeenCalled()
    expect(window.sessionStorage.getItem('email_oauth_pending_provider')).toBeNull()
    expect(routerReplaceMock).toHaveBeenCalledWith('/settings')
  })

  it('completes a GitHub/Google identity binding exchange and returns to the profile page', async () => {
    routeState.path = '/auth/oauth/callback'
    exchangePendingOAuthCompletionMock.mockResolvedValue({
      binding: true,
      provider: 'google',
      redirect: '/profile',
    })

    mount(OAuthCallbackView)
    await vi.dynamicImportSettled()

    expect(exchangePendingOAuthCompletionMock).toHaveBeenCalledTimes(1)
    expect(showSuccessMock).toHaveBeenCalledWith('profile.authBindings.bindSuccess')
    expect(routerReplaceMock).toHaveBeenCalledWith('/profile')
    expect(setTokenMock).not.toHaveBeenCalled()
  })

  it('forwards frontend email oauth provider callbacks back to the backend callback endpoint', async () => {
    routeState.path = '/auth/oauth/callback'
    routeState.query = {
      code: 'provider-code',
      state: 'provider-state',
    }
    window.sessionStorage.setItem('email_oauth_pending_provider', 'google')

    mount(OAuthCallbackView)
    await vi.dynamicImportSettled()

    expect(locationState.current.href).toBe(
      '/api/v1/auth/oauth/google/callback?code=provider-code&state=provider-state'
    )
    expect(exchangePendingOAuthCompletionMock).not.toHaveBeenCalled()
  })

  it('submits stored affiliate code when completing invited email oauth registration', async () => {
    routeState.path = '/auth/oauth/callback'
    exchangePendingOAuthCompletionMock.mockResolvedValue({
      error: 'invitation_required',
      provider: 'google',
      redirect: '/dashboard',
      resolved_email: 'pending@example.com',
      invitation_required: true,
    })
    apiPostMock.mockResolvedValue({
      data: {
        access_token: 'token-1',
      },
    })
    window.sessionStorage.setItem('oauth_aff_code', 'AFF456')

    const wrapper = mount(OAuthCallbackView)
    await vi.dynamicImportSettled()
    const passwordInputs = wrapper.findAll('input[type="password"]')
    await passwordInputs[0].setValue('secret-123')
    await passwordInputs[1].setValue('secret-123')
    const invitationInput = wrapper.find('input[type="text"]')
    await invitationInput.setValue('INVITE456')
    await wrapper.findAll('button').at(0)?.trigger('click')

    expect(apiPostMock).toHaveBeenCalledWith('/auth/oauth/google/complete-registration', {
      password: 'secret-123',
      invitation_code: 'INVITE456',
      aff_code: 'AFF456',
    })
    expect(setTokenMock).toHaveBeenCalledWith('token-1')
  })

  it('completes email oauth registration with readonly email and without posting email', async () => {
    routeState.path = '/auth/oauth/callback'
    exchangePendingOAuthCompletionMock.mockResolvedValue({
      error: 'registration_completion_required',
      provider: 'github',
      redirect: '/dashboard',
      resolved_email: 'verified@example.com',
      invitation_required: false,
    })
    apiPostMock.mockResolvedValue({
      data: {
        access_token: 'token-2',
      },
    })

    const wrapper = mount(OAuthCallbackView)
    await vi.dynamicImportSettled()

    const emailInput = wrapper.find('input[type="email"]')
    expect(emailInput.exists()).toBe(true)
    expect((emailInput.element as HTMLInputElement).value).toBe('verified@example.com')
    expect(emailInput.attributes('readonly')).toBeDefined()
    expect(emailInput.attributes('disabled')).toBeDefined()

    const passwordInputs = wrapper.findAll('input[type="password"]')
    await passwordInputs[0].setValue('secret-456')
    await passwordInputs[1].setValue('secret-456')
    await wrapper.findAll('button').at(0)?.trigger('click')

    expect(apiPostMock).toHaveBeenCalledWith('/auth/oauth/github/complete-registration', {
      password: 'secret-456',
    })
    expect(apiPostMock.mock.calls[0][1]).not.toHaveProperty('email')
    expect(setTokenMock).toHaveBeenCalledWith('token-2')
  })

  it('requires a TOTP code before issuing a session for 2FA-enabled accounts', async () => {
    const hash =
      '#requires_2fa=1&temp_token=temp-abc&user_email_masked=u***%40example.com&provider=github&redirect=%2Fdashboard'
    locationState.current = {
      href: `http://localhost/auth/oauth/callback${hash}`,
      hash,
    }
    Object.defineProperty(window, 'location', {
      configurable: true,
      value: locationState.current,
    })
    routeState.path = '/auth/oauth/callback'
    login2FAMock.mockResolvedValue({ id: 1 })

    const wrapper = mount(OAuthCallbackView)
    await vi.dynamicImportSettled()

    const input = wrapper.find('[data-testid="oauth-callback-totp"]')
    expect(input.exists()).toBe(true)
    // 挑战阶段绝不能先把 token 落库/放行
    expect(setTokenMock).not.toHaveBeenCalled()
    expect(routerReplaceMock).not.toHaveBeenCalled()

    await input.setValue('123456')
    await wrapper.find('[data-testid="oauth-callback-totp-submit"]').trigger('click')
    await vi.dynamicImportSettled()

    expect(login2FAMock).toHaveBeenCalledWith('temp-abc', '123456')
    expect(routerReplaceMock).toHaveBeenCalledWith('/dashboard')
  })

  it('exchanges the single-use oauth code after stripping the fragment', async () => {
    routeState.path = '/auth/oauth/callback'
    Object.assign(locationState.current, {
      href: 'http://localhost/auth/oauth/callback?source=oauth#code=one-time-code&redirect=%2Fkeys',
      hash: '#code=one-time-code&redirect=%2Fkeys',
      pathname: '/auth/oauth/callback',
      search: '?source=oauth',
    })
    exchangeOAuthLoginCodeMock.mockResolvedValue({
      access_token: 'exchanged-access',
      refresh_token: 'exchanged-refresh',
      expires_in: 3600,
      token_type: 'Bearer',
      redirect: '/keys',
    })

    mount(OAuthCallbackView)
    await vi.dynamicImportSettled()

    // 一次性 code 先出 URL，再兑换；兑换请求里不能再带 code 以外的令牌。
    expect(window.history.replaceState).toHaveBeenCalledWith(
      window.history.state,
      '',
      '/auth/oauth/callback?source=oauth'
    )
    expect(exchangeOAuthLoginCodeMock).toHaveBeenCalledWith('one-time-code')
    expect(setTokenMock).toHaveBeenCalledWith('exchanged-access')
    expect(routerReplaceMock).toHaveBeenCalledWith('/keys')
  })

  it('shows a recoverable error when the one-time code exchange fails', async () => {
    routeState.path = '/auth/oauth/callback'
    Object.assign(locationState.current, {
      href: 'http://localhost/auth/oauth/callback#code=expired-code',
      hash: '#code=expired-code',
      pathname: '/auth/oauth/callback',
      search: '',
    })
    exchangeOAuthLoginCodeMock.mockRejectedValue(new Error('oauth login code is invalid or expired'))

    const wrapper = mount(OAuthCallbackView)
    await vi.dynamicImportSettled()

    expect(setTokenMock).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('auth.oauth.invalidCallbackTitle')
  })

  it('keeps accepting the legacy fragment token pair for one release', async () => {
    routeState.path = '/auth/oauth/callback'
    Object.assign(locationState.current, {
      href: 'http://localhost/auth/oauth/callback#access_token=legacy-access&refresh_token=legacy-refresh&expires_in=3600&redirect=%2Fdashboard',
      hash: '#access_token=legacy-access&refresh_token=legacy-refresh&expires_in=3600&redirect=%2Fdashboard',
      pathname: '/auth/oauth/callback',
      search: '',
    })

    mount(OAuthCallbackView)
    await vi.dynamicImportSettled()

    expect(exchangeOAuthLoginCodeMock).not.toHaveBeenCalled()
    expect(setTokenMock).toHaveBeenCalledWith('legacy-access')
    expect(window.history.replaceState).toHaveBeenCalledWith(
      window.history.state,
      '',
      '/auth/oauth/callback'
    )
  })

  it('completes passkey-only 2FA challenge returned by pending oauth exchange', async () => {
    routeState.path = '/auth/oauth/callback'
    const pkOptions = { publicKey: { challenge: 'pk-chal-1' } }
    exchangePendingOAuthCompletionMock.mockResolvedValue({
      requires_2fa: true,
      temp_token: 'temp-pk-only',
      user_email_masked: 'p***k@example.com',
      required_factors: ['passkey'],
      passed_factors: [],
      next_factor: 'passkey',
      passkey_session_token: 'pk-sess-1',
      passkey_options: pkOptions,
      provider: 'github',
      redirect: '/dashboard',
    })
    acceptLoginChallengeMock.mockResolvedValue({ id: 'cred-1', type: 'public-key' })
    login2FAPasskeyFinishMock.mockResolvedValue({
      access_token: 'pk-access-token',
      refresh_token: 'pk-refresh-token',
      expires_in: 3600,
      token_type: 'Bearer',
    })

    const wrapper = mount(OAuthCallbackView)
    await vi.dynamicImportSettled()
    await wrapper.vm.$nextTick()

    expect(wrapper.find('[data-testid="login-passkey-pane"]').exists()).toBe(true)
    await wrapper.get('[data-testid="passkey-login-verify"]').trigger('click')
    await vi.dynamicImportSettled()

    expect(acceptLoginChallengeMock).toHaveBeenCalledWith(pkOptions)
    expect(login2FAPasskeyFinishMock).toHaveBeenCalledWith({
      temp_token: 'temp-pk-only',
      session_token: 'pk-sess-1',
      credential: { id: 'cred-1', type: 'public-key' },
    })
    expect(setTokenMock).toHaveBeenCalledWith('pk-access-token')
    expect(routerReplaceMock).toHaveBeenCalledWith('/dashboard')
  })

  it('progresses from TOTP to passkey for dual-factor accounts', async () => {
    routeState.path = '/auth/oauth/callback'
    const pkOptions = { publicKey: { challenge: 'pk-chal-dual' } }
    exchangePendingOAuthCompletionMock.mockResolvedValue({
      requires_2fa: true,
      temp_token: 'temp-dual',
      user_email_masked: 'd***l@example.com',
      required_factors: ['totp', 'passkey'],
      passed_factors: [],
      next_factor: 'totp',
      provider: 'google',
      redirect: '/keys',
    })
    login2FAMock.mockResolvedValue({
      requires_2fa: true,
      temp_token: 'temp-dual',
      user_email_masked: 'd***l@example.com',
      required_factors: ['totp', 'passkey'],
      passed_factors: ['totp'],
      next_factor: 'passkey',
      passkey_session_token: 'pk-sess-dual',
      passkey_options: pkOptions,
    })
    acceptLoginChallengeMock.mockResolvedValue({ id: 'cred-dual', type: 'public-key' })
    login2FAPasskeyFinishMock.mockResolvedValue({
      access_token: 'dual-access-token',
      token_type: 'Bearer',
    })

    const wrapper = mount(OAuthCallbackView)
    await vi.dynamicImportSettled()
    await wrapper.vm.$nextTick()

    await wrapper.get('[data-testid="oauth-callback-totp"]').setValue('123456')
    await wrapper.get('[data-testid="oauth-callback-totp-submit"]').trigger('click')
    await vi.dynamicImportSettled()
    await wrapper.vm.$nextTick()

    expect(routerReplaceMock).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="login-passkey-pane"]').exists()).toBe(true)

    await wrapper.get('[data-testid="passkey-login-verify"]').trigger('click')
    await vi.dynamicImportSettled()

    expect(login2FAPasskeyFinishMock).toHaveBeenCalledWith({
      temp_token: 'temp-dual',
      session_token: 'pk-sess-dual',
      credential: { id: 'cred-dual', type: 'public-key' },
    })
    expect(setTokenMock).toHaveBeenCalledWith('dual-access-token')
    expect(routerReplaceMock).toHaveBeenCalledWith('/keys')
  })

  it('hands off back to subsite via /auth/subsite-ticket after dual-factor 2FA completion', async () => {
    routeState.path = '/auth/oauth/callback'
    const replaceMock = vi.fn()
    locationState.current = {
      href: 'http://localhost/auth/oauth/callback',
      hash: '',
      replace: replaceMock,
    } as unknown as { href: string; hash: string }
    Object.defineProperty(window, 'location', {
      configurable: true,
      value: locationState.current,
    })

    const pkOptions = { publicKey: { challenge: 'pk-chal-subsite' } }
    exchangePendingOAuthCompletionMock.mockResolvedValue({
      requires_2fa: true,
      temp_token: 'temp-subsite-2fa',
      user_email_masked: 's***e@example.com',
      required_factors: ['totp', 'passkey'],
      passed_factors: [],
      next_factor: 'totp',
      provider: 'github',
      redirect: '/keys',
      subsite_domain: 'partner.example.test',
    })
    login2FAMock.mockResolvedValue({
      requires_2fa: true,
      temp_token: 'temp-subsite-2fa',
      user_email_masked: 's***e@example.com',
      required_factors: ['totp', 'passkey'],
      passed_factors: ['totp'],
      next_factor: 'passkey',
      passkey_session_token: 'pk-sess-subsite',
      passkey_options: pkOptions,
    })
    acceptLoginChallengeMock.mockResolvedValue({ id: 'cred-sub', type: 'public-key' })
    login2FAPasskeyFinishMock.mockResolvedValue({
      access_token: 'test-2fa-tok',
      token_type: 'Bearer',
    })
    apiPostMock.mockResolvedValueOnce({
      data: {
        ticket: 'subsite-2fa-ticket',
        subsite_domain: 'partner.example.test',
        callback_url: 'https://partner.example.test/auth/subsite-callback#ticket=subsite-2fa-ticket&redirect=%2Fkeys',
      },
    })

    const wrapper = mount(OAuthCallbackView)
    await vi.dynamicImportSettled()
    await wrapper.vm.$nextTick()

    await wrapper.get('[data-testid="oauth-callback-totp"]').setValue('654321')
    await wrapper.get('[data-testid="oauth-callback-totp-submit"]').trigger('click')
    await vi.dynamicImportSettled()
    await wrapper.vm.$nextTick()

    await wrapper.get('[data-testid="passkey-login-verify"]').trigger('click')
    await vi.dynamicImportSettled()

    expect(apiPostMock).toHaveBeenCalledWith(
      '/auth/subsite-ticket',
      { subsite_domain: 'partner.example.test', redirect: '/keys' },
      expect.objectContaining({
        headers: { Authorization: 'Bearer test-2fa-tok' },
      }),
    )
    expect(login2FAMock).toHaveBeenCalledWith('temp-subsite-2fa', '654321', undefined, undefined, { skipPersist: true })
    expect(login2FAPasskeyFinishMock).toHaveBeenCalledWith(
      {
        temp_token: 'temp-subsite-2fa',
        session_token: 'pk-sess-subsite',
        credential: { id: 'cred-sub', type: 'public-key' },
      },
      { skipPersist: true },
    )
    expect(replaceMock).toHaveBeenCalledWith(
      'https://partner.example.test/auth/subsite-callback#ticket=subsite-2fa-ticket&redirect=%2Fkeys',
    )
    expect(setTokenMock).not.toHaveBeenCalled()
    expect(routerReplaceMock).not.toHaveBeenCalled()
  })

  it('localizes REGISTRATION_IP_LIMIT_EXCEEDED and EMAIL_SUFFIX_NOT_ALLOWED fragment errors', async () => {
    routeState.path = '/auth/oauth/callback'
    locationState.current.hash = '#error=REGISTRATION_IP_LIMIT_EXCEEDED&error_message=raw+limit+error'
    const wrapper1 = mount(OAuthCallbackView)
    await vi.dynamicImportSettled()
    expect(wrapper1.text()).toContain('auth.registrationIpLimitExceeded')

    locationState.current.hash = '#error=EMAIL_SUFFIX_NOT_ALLOWED&error_message=raw+suffix+error'
    const wrapper2 = mount(OAuthCallbackView)
    await vi.dynamicImportSettled()
    expect(wrapper2.text()).toContain('auth.errors.EMAIL_SUFFIX_NOT_ALLOWED')
  })
})
