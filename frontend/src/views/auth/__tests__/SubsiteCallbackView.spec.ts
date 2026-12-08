import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import SubsiteCallbackView from '@/views/auth/SubsiteCallbackView.vue'

const {
  routeState,
  routerReplaceMock,
  showSuccessMock,
  setAuthFromResponseMock,
  setTokenMock,
  adoptCookieSessionMock,
  exchangeSubsiteTicketMock,
  clearAllAffiliateReferralCodesMock,
} = vi.hoisted(() => ({
  routeState: {
    path: '/auth/subsite-callback',
    query: {} as Record<string, unknown>,
  },
  routerReplaceMock: vi.fn(),
  showSuccessMock: vi.fn(),
  setAuthFromResponseMock: vi.fn(),
  setTokenMock: vi.fn(),
  adoptCookieSessionMock: vi.fn(),
  exchangeSubsiteTicketMock: vi.fn(),
  clearAllAffiliateReferralCodesMock: vi.fn(),
}))

vi.mock('vue-router', () => ({
  useRoute: () => routeState,
  useRouter: () => ({
    replace: (...args: unknown[]) => routerReplaceMock(...args),
  }),
}))

vi.mock('vue-i18n', () => ({
  createI18n: () => ({
    global: {
      t: (key: string) => key,
      locale: { value: 'zh' },
    },
  }),
  useI18n: () => ({
    t: (key: string) => key,
  }),
}))

vi.mock('@/stores', () => ({
  useAuthStore: () => ({
    setAuthFromResponse: (...args: unknown[]) => setAuthFromResponseMock(...args),
    setToken: (...args: unknown[]) => setTokenMock(...args),
    adoptCookieSession: (...args: unknown[]) => adoptCookieSessionMock(...args),
  }),
  useAppStore: () => ({
    showSuccess: (...args: unknown[]) => showSuccessMock(...args),
  }),
}))

vi.mock('@/api/auth', () => ({
  exchangeSubsiteTicket: (...args: unknown[]) => exchangeSubsiteTicketMock(...args),
  persistOAuthTokenContext: vi.fn(),
}))

vi.mock('@/utils/oauthAffiliate', () => ({
  clearAllAffiliateReferralCodes: (...args: unknown[]) => clearAllAffiliateReferralCodesMock(...args),
}))

function mountCallback() {
  return mount(SubsiteCallbackView, {
    global: {
      stubs: {
        AuthLayout: { template: '<div data-testid="auth-layout"><slot /></div>' },
        UIcon: true,
        UButton: {
          props: ['type', 'disabled'],
          template: '<button :type="type || \'button\'" :disabled="disabled" @click="$emit(\'click\')"><slot /></button>',
        },
      },
    },
  })
}

describe('SubsiteCallbackView', () => {
  let replaceStateSpy: ReturnType<typeof vi.spyOn>

  beforeEach(() => {
    routeState.query = {}
    routerReplaceMock.mockReset()
    showSuccessMock.mockReset()
    setAuthFromResponseMock.mockReset()
    setTokenMock.mockReset()
    adoptCookieSessionMock.mockReset()
    exchangeSubsiteTicketMock.mockReset()
    clearAllAffiliateReferralCodesMock.mockReset()
    window.history.replaceState({}, '', '/auth/subsite-callback')
    replaceStateSpy = vi.spyOn(window.history, 'replaceState')
  })

  afterEach(() => {
    replaceStateSpy.mockRestore()
  })

  it('scrubs #ticket from URL hash immediately, exchanges ticket, stores session, and redirects safely', async () => {
    window.history.replaceState({}, '', '/auth/subsite-callback#ticket=opaque-tk-1&redirect=%2Fkeys%3Ftab%3Dactive')
    replaceStateSpy.mockClear()

    let resolveExchange!: (value: unknown) => void
    exchangeSubsiteTicketMock.mockImplementation(
      () => new Promise((resolve) => { resolveExchange = resolve }),
    )

    const wrapper = mountCallback()
    // Hash must already be scrubbed before the exchange promise even resolves
    expect(replaceStateSpy).toHaveBeenCalledWith(expect.anything(), '', '/auth/subsite-callback')
    expect(window.location.hash).toBe('')
    expect(exchangeSubsiteTicketMock).toHaveBeenCalledWith('opaque-tk-1')

    const authResponse = {
      access_token: 'subsite-access-token',
      refresh_token: 'subsite-refresh-token',
      expires_in: 3600,
      token_type: 'Bearer',
      user: { id: 42, email: 'sub@example.test', username: 'sub', role: 'user' },
    }
    resolveExchange(authResponse)
    await flushPromises()

    expect(setAuthFromResponseMock).toHaveBeenCalledWith(authResponse)
    expect(clearAllAffiliateReferralCodesMock).toHaveBeenCalled()
    expect(showSuccessMock).toHaveBeenCalledWith('auth.loginSuccess')
    expect(routerReplaceMock).toHaveBeenCalledWith('/keys?tab=active')
    wrapper.unmount()
  })

  it('prefers sanitized server redirect from exchange response when provided', async () => {
    window.history.replaceState({}, '', '/auth/subsite-callback#ticket=opaque-tk-srv&redirect=%2Fdashboard')
    exchangeSubsiteTicketMock.mockResolvedValue({
      access_token: 'subsite-access-token',
      token_type: 'Bearer',
      user: { id: 42, email: 'sub@example.test', username: 'sub', role: 'user' },
      redirect: '/usage?range=7d',
      provider: 'github',
    })

    const wrapper = mountCallback()
    await flushPromises()

    expect(routerReplaceMock).toHaveBeenCalledWith('/usage?range=7d')
    wrapper.unmount()
  })

  it.each([
    '//evil.example/phish',
    'https://evil.example/steal',
    '/\\evil.example',
    '/dashboard\r\nX-Inject:1',
  ])('blocks unsafe redirect payload %s and falls back to /dashboard', async (unsafeRedirect) => {
    window.history.replaceState(
      {},
      '',
      `/auth/subsite-callback#ticket=opaque-tk-2&redirect=${encodeURIComponent(unsafeRedirect)}`,
    )
    exchangeSubsiteTicketMock.mockResolvedValue({
      access_token: 'subsite-access-token',
      token_type: 'Bearer',
      user: { id: 42, email: 'sub@example.test', username: 'sub', role: 'user' },
    })

    const wrapper = mountCallback()
    await flushPromises()

    expect(routerReplaceMock).toHaveBeenCalledWith('/dashboard')
    wrapper.unmount()
  })

  it('shows a clean error state without calling API when ticket is missing', async () => {
    const wrapper = mountCallback()
    await flushPromises()

    expect(exchangeSubsiteTicketMock).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="subsite-callback-error"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="subsite-callback-error-message"]').text()).toBe('auth.handoffCallback.missingTicket')

    await wrapper.get('[data-testid="subsite-callback-back-login"]').trigger('click')
    expect(routerReplaceMock).toHaveBeenCalledWith('/login')
    wrapper.unmount()
  })

  it('shows error state without retry on 401 expired ticket and allows retry on transient 503 failure', async () => {
    window.history.replaceState({}, '', '/auth/subsite-callback#ticket=expired-tk')
    exchangeSubsiteTicketMock.mockRejectedValueOnce({ status: 401, message: 'Ticket expired' })

    const wrapper401 = mountCallback()
    await flushPromises()
    expect(wrapper401.find('[data-testid="subsite-callback-error"]').exists()).toBe(true)
    expect(wrapper401.find('[data-testid="subsite-callback-retry"]').exists()).toBe(false)
    wrapper401.unmount()

    window.history.replaceState({}, '', '/auth/subsite-callback#ticket=transient-tk')
    exchangeSubsiteTicketMock
      .mockRejectedValueOnce({ status: 503, message: 'Temporary error' })
      .mockResolvedValueOnce({
        access_token: 'recovered-token',
        token_type: 'Bearer',
        user: { id: 42, email: 'sub@example.test', username: 'sub', role: 'user' },
      })

    const wrapper503 = mountCallback()
    await flushPromises()
    expect(wrapper503.find('[data-testid="subsite-callback-retry"]').exists()).toBe(true)

    await wrapper503.get('[data-testid="subsite-callback-retry"]').trigger('click')
    await flushPromises()
    expect(setAuthFromResponseMock).toHaveBeenCalledTimes(1)
    expect(routerReplaceMock).toHaveBeenCalledWith('/dashboard')
    wrapper503.unmount()
  })

  it('adopts cookie session when BFF returns session_managed without access_token', async () => {
    window.history.replaceState({}, '', '/auth/subsite-callback#ticket=bff-tk-1&redirect=%2Fkeys')
    exchangeSubsiteTicketMock.mockResolvedValue({
      session_managed: true,
      token_type: 'Bearer',
      user: { id: 42, email: 'sub@example.test', username: 'sub', role: 'user' },
    })

    const wrapper = mountCallback()
    await flushPromises()

    expect(adoptCookieSessionMock).toHaveBeenCalledTimes(1)
    expect(setAuthFromResponseMock).not.toHaveBeenCalled()
    expect(routerReplaceMock).toHaveBeenCalledWith('/keys')
    wrapper.unmount()
  })

  it('never renders untrusted #fragment error_description text and maps only allowlisted error codes', async () => {
    window.history.replaceState(
      {},
      '',
      '/auth/subsite-callback#error=custom_evil&error_description=Phishing%20Call%20Support%20Now',
    )
    const wrapperUnknown = mountCallback()
    await flushPromises()

    expect(exchangeSubsiteTicketMock).not.toHaveBeenCalled()
    expect(wrapperUnknown.text()).not.toContain('Phishing')
    expect(wrapperUnknown.text()).not.toContain('custom_evil')
    expect(wrapperUnknown.get('[data-testid="subsite-callback-error-message"]').text()).toBe(
      'auth.handoffCallback.invalidTicketHint',
    )
    wrapperUnknown.unmount()

    window.history.replaceState(
      {},
      '',
      '/auth/subsite-callback#error=subsite_domain_mismatch&error_description=Raw%20Spoofed%20Text',
    )
    const wrapperKnown = mountCallback()
    await flushPromises()

    expect(wrapperKnown.text()).not.toContain('Raw Spoofed Text')
    expect(wrapperKnown.get('[data-testid="subsite-callback-error-message"]').text()).toBe(
      'auth.handoffCallback.errors.handoffFailed',
    )
    wrapperKnown.unmount()

    window.history.replaceState(
      {},
      '',
      '/auth/subsite-callback#error=expired_ticket&error_description=Ignored',
    )
    const wrapperExpired = mountCallback()
    await flushPromises()
    expect(wrapperExpired.text()).not.toContain('Ignored')
    expect(wrapperExpired.get('[data-testid="subsite-callback-error-message"]').text()).toBe(
      'auth.handoffCallback.errors.expiredTicket',
    )
    wrapperExpired.unmount()

    window.history.replaceState(
      {},
      '',
      '/auth/handoff-callback#error=login_blocked&error_description=SUBSITE_CROSS_TENANT_LOGIN_FORBIDDEN',
    )
    const wrapperForbidden = mountCallback()
    await flushPromises()
    expect(wrapperForbidden.get('[data-testid="subsite-callback-error-message"]').text()).toBe(
      'auth.errors.INVALID_CREDENTIALS',
    )
    wrapperForbidden.unmount()
  })
})
