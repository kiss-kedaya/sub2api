import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { apiClient } from '@/api/client'
import {
  buildOAuthLoginStartURL,
  startOAuthLogin,
  type OAuthLoginProvider,
} from '@/api/auth'
import { useAuthStore } from '@/stores/auth'
import {
  sanitizeHttpsUrl,
  sanitizeInternalRedirectPath,
  sanitizeOAuthBrokerOrigin,
  sanitizeSubsiteHandoffUrl,
} from '@/utils/url'
import {
  isForbiddenSvgUrl,
  normalizeAndValidateSubsiteDomain,
  sanitizeSubsiteLogoUrl,
} from '@/utils/subsiteFormat'
import {
  clearLocalAuthTokensForHandoff,
  completeSubsiteHandoffIfNeeded,
  maybePerformSubsiteHandoff,
} from '@/utils/oauthCallback'

describe('Subsite OAuth Broker URL & Handoff Security', () => {
  beforeEach(() => {
    vi.restoreAllMocks()
    localStorage.clear()
  })

  const providers: OAuthLoginProvider[] = [
    'linuxdo',
    'wechat',
    'dingtalk',
    'oidc',
    'github',
    'google',
  ]

  it.each(providers)(
    'routes %s OAuth start through main-site oauth_broker_origin with subsite_domain when subsite_id > 0',
    (provider) => {
      const url = buildOAuthLoginStartURL(
        { provider, params: { redirect: '/keys?tab=all' } },
        {
          subsite_id: 101,
          subsite_domain: 'Partner.Example.Test',
          oauth_broker_origin: 'https://broker.example.test/ignored/path',
        },
      )
      expect(url).toBe(
        `https://broker.example.test/api/v1/auth/oauth/${provider}/start?redirect=%2Fkeys%3Ftab%3Dall&subsite_domain=partner.example.test`,
      )
    },
  )

  it('keeps local relative OAuth start URL when subsite_id is 0 or broker origin is unsafe', () => {
    expect(
      buildOAuthLoginStartURL(
        { provider: 'github', params: { redirect: '/dashboard' } },
        { subsite_id: 0, subsite_domain: 'partner.example.test', oauth_broker_origin: 'https://broker.example.test' },
      ),
    ).toBe('/api/v1/auth/oauth/github/start?redirect=%2Fdashboard')

    expect(
      buildOAuthLoginStartURL(
        { provider: 'github', params: { redirect: '/dashboard' } },
        { subsite_id: 101, subsite_domain: 'partner.example.test', oauth_broker_origin: 'javascript:alert(1)' },
      ),
    ).toBe('/api/v1/auth/oauth/github/start?redirect=%2Fdashboard')
  })

  it('POSTs action-captcha OAuth start to cross-origin oauth_broker_origin with credentials and without auth header', async () => {
    const postSpy = vi.spyOn(apiClient, 'post').mockResolvedValue({
      data: { authorize_url: 'https://accounts.example.test/oauth/authorize?state=1' },
    })
    const originalLocation = window.location
    Object.defineProperty(window, 'location', {
      configurable: true,
      value: { ...originalLocation, origin: 'https://partner.example.test' },
    })
    try {
      const result = await startOAuthLogin(
        {
          provider: 'google',
          params: { redirect: '/keys' },
        },
        { turnstile_token: 'tok-123' },
        {
          subsite_id: 101,
          subsite_domain: 'partner.example.test',
          oauth_broker_origin: 'https://broker.example.test',
        },
      )

      expect(postSpy).toHaveBeenCalledWith(
        'https://broker.example.test/api/v1/auth/oauth/google/start',
        { turnstile_token: 'tok-123' },
        expect.objectContaining({
          params: expect.objectContaining({
            redirect: '/keys',
            subsite_domain: 'partner.example.test',
          }),
          withCredentials: true,
          skipAuthHeader: true,
        }),
      )
      expect(result).toEqual({
        authorize_url: 'https://accounts.example.test/oauth/authorize?state=1',
      })
    } finally {
      Object.defineProperty(window, 'location', {
        configurable: true,
        value: originalLocation,
      })
    }
  })

  it('rejects malicious oauth_broker_origin, redirects, domains, SVG/HTTP logos, and https URLs', () => {
    expect(sanitizeOAuthBrokerOrigin('http://evil.example')).toBe('')
    expect(sanitizeOAuthBrokerOrigin('https://user:pass@broker.example.test')).toBe('')
    expect(sanitizeOAuthBrokerOrigin('https://broker.example.test\r\n')).toBe('')
    expect(sanitizeOAuthBrokerOrigin('https://broker.example.test\\evil')).toBe('')
    expect(sanitizeOAuthBrokerOrigin('http://127.0.0.1:8080')).toBe('http://127.0.0.1:8080')
    expect(sanitizeHttpsUrl('javascript:alert(1)')).toBe('')
    expect(sanitizeHttpsUrl('http://insecure.example.test')).toBe('')
    expect(sanitizeHttpsUrl('https://support.example.test/help')).toBe('https://support.example.test/help')

    // Leading control chars must be rejected before .trim(), while space trimming remains intact
    expect(sanitizeInternalRedirectPath('\r\n/keys', '/dashboard')).toBe('/dashboard')
    expect(sanitizeInternalRedirectPath('\t/keys', '/dashboard')).toBe('/dashboard')
    expect(sanitizeInternalRedirectPath('/keys\x00', '/dashboard')).toBe('/dashboard')
    expect(sanitizeInternalRedirectPath(' /purchase?plan_id=7 ', '/dashboard')).toBe('/purchase?plan_id=7')

    // Non-canonical IPv4 literals, internal TLDs, and control chars must be blocked
    expect(normalizeAndValidateSubsiteDomain('127.1')).toBeNull()
    expect(normalizeAndValidateSubsiteDomain('0177.0.0.1')).toBeNull()
    expect(normalizeAndValidateSubsiteDomain('0x7f.0.0.1')).toBeNull()
    expect(normalizeAndValidateSubsiteDomain('2130706433.0')).toBeNull()
    expect(normalizeAndValidateSubsiteDomain('sub.local')).toBeNull()
    expect(normalizeAndValidateSubsiteDomain('sub.internal')).toBeNull()
    expect(normalizeAndValidateSubsiteDomain('sub.example.test\n')).toBeNull()
    expect(normalizeAndValidateSubsiteDomain('Sub.Partner.Example.Test')).toBe('sub.partner.example.test')

    // Logo URLs must forbid SVG (including percent-encoded), relative paths, http:// downgrade, and embedded credentials
    expect(isForbiddenSvgUrl('https://cdn.example.test/logo.%73vg')).toBe(true)
    expect(isForbiddenSvgUrl('https://cdn.example.test/logo.svg%00.png')).toBe(true)
    expect(sanitizeSubsiteLogoUrl('http://cdn.example.test/logo.png')).toBe('')
    expect(sanitizeSubsiteLogoUrl('https://user:pass@cdn.example.test/logo.png')).toBe('')
    expect(sanitizeSubsiteLogoUrl('https://cdn.example.test/logo.%73vg')).toBe('')
    expect(sanitizeSubsiteLogoUrl('https://cdn.example.test/logo.png')).toBe('https://cdn.example.test/logo.png')
    expect(sanitizeSubsiteLogoUrl('/assets/brand.webp')).toBe('')
  })

  it('strictly validates subsite_handoff_url (including #ticket & required expectedDomain) and handles post-2FA subsite-ticket handoff fail-closed', async () => {
    setActivePinia(createPinia())
    const authStore = useAuthStore()
    authStore.token = 'stale-pinia-token'

    expect(sanitizeSubsiteHandoffUrl('https://evil.example/dashboard#ticket=1', 'evil.example')).toBe('')
    expect(sanitizeSubsiteHandoffUrl('https://partner.example.test/auth/subsite-callback', 'partner.example.test')).toBe('')
    expect(sanitizeSubsiteHandoffUrl('https://partner.example.test/auth/subsite-callback#redirect=%2Fkeys', 'partner.example.test')).toBe('')
    expect(sanitizeSubsiteHandoffUrl('http://evil.example/auth/subsite-callback#ticket=1', 'evil.example')).toBe('')
    expect(sanitizeSubsiteHandoffUrl('javascript:alert(1)', 'partner.example.test')).toBe('')
    expect(sanitizeSubsiteHandoffUrl('https://user:pass@sub.example.test/auth/subsite-callback#ticket=1', 'sub.example.test')).toBe('')
    expect(sanitizeSubsiteHandoffUrl('https://sub.example.test/auth/subsite-callback\n#ticket=1', 'sub.example.test')).toBe('')

    const valid = 'https://partner.example.test/auth/subsite-callback#ticket=once-123&redirect=%2Fdashboard'
    // Missing expectedDomain must fail closed
    expect(sanitizeSubsiteHandoffUrl(valid)).toBe('')
    expect(sanitizeSubsiteHandoffUrl(valid, 'partner.example.test')).toBe(valid)
    expect(sanitizeSubsiteHandoffUrl(valid, 'other.example.test')).toBe('')

    const replaceMock = vi.fn()
    const originalLocation = window.location
    Object.defineProperty(window, 'location', {
      configurable: true,
      value: { ...originalLocation, replace: replaceMock },
    })
    try {
      expect(maybePerformSubsiteHandoff({ subsite_handoff_url: 'https://evil.example/phish', subsite_domain: 'partner.example.test' })).toBe(false)
      expect(replaceMock).not.toHaveBeenCalled()

      // Missing subsite_domain fails closed even for well-formed callback URL
      expect(maybePerformSubsiteHandoff({ subsite_handoff_url: valid })).toBe(false)
      expect(replaceMock).not.toHaveBeenCalled()

      expect(maybePerformSubsiteHandoff({ subsite_handoff_url: valid, subsite_domain: 'partner.example.test' })).toBe(true)
      expect(replaceMock).toHaveBeenCalledWith(valid)

      replaceMock.mockClear()
      expect(maybePerformSubsiteHandoff({ subsite_callback_url: valid, subsite_domain: 'partner.example.test' })).toBe(true)
      expect(replaceMock).toHaveBeenCalledWith(valid)

      replaceMock.mockClear()
      expect(maybePerformSubsiteHandoff({ subsite_callback_url: 'https://evil.example/evil', subsite_domain: 'partner.example.test' })).toBe(false)
      expect(replaceMock).not.toHaveBeenCalled()

      // clearLocalAuthTokensForHandoff resets both localStorage and active Pinia auth store
      localStorage.setItem('auth_token', 'stale-storage-token')
      authStore.token = 'stale-pinia-token'
      clearLocalAuthTokensForHandoff()
      expect(localStorage.getItem('auth_token')).toBeNull()
      expect(authStore.token).toBeNull()

      // Post-2FA session on main site: mints one-time ticket via POST /auth/subsite-ticket and scrubs local tokens
      replaceMock.mockClear()
      localStorage.setItem('auth_token', 'stale-main-token')
      const ticketSpy = vi.spyOn(apiClient, 'post').mockResolvedValueOnce({
        data: {
          ticket: 'once-2fa-ticket',
          subsite_domain: 'partner.example.test',
          callback_url: 'https://partner.example.test/auth/subsite-callback#ticket=once-2fa-ticket&redirect=%2Fkeys',
        },
      })
      const handedOff = await completeSubsiteHandoffIfNeeded(
        { access_token: 'test-2fa-tok' },
        { fallbackSubsiteDomain: 'partner.example.test', redirect: '/keys' },
      )
      expect(handedOff).toBe(true)
      expect(ticketSpy).toHaveBeenCalledWith(
        '/auth/subsite-ticket',
        { subsite_domain: 'partner.example.test', redirect: '/keys' },
        expect.objectContaining({
          headers: { Authorization: 'Bearer test-2fa-tok' },
        }),
      )
      expect(localStorage.getItem('auth_token')).toBeNull()
      expect(replaceMock).toHaveBeenCalledWith(
        'https://partner.example.test/auth/subsite-callback#ticket=once-2fa-ticket&redirect=%2Fkeys',
      )

      // Fail-closed: if backend ticket minting returns tampered domain or errors, throw and never leave main token
      replaceMock.mockClear()
      localStorage.setItem('auth_token', 'must-be-cleared')
      vi.spyOn(apiClient, 'post').mockResolvedValueOnce({
        data: {
          ticket: 'bad-domain-ticket',
          subsite_domain: 'evil.example',
          callback_url: 'https://evil.example/auth/subsite-callback#ticket=bad-domain-ticket',
        },
      })
      await expect(
        completeSubsiteHandoffIfNeeded(
          { access_token: 'post-2fa-access-token' },
          { fallbackSubsiteDomain: 'partner.example.test', redirect: '/dashboard' },
        ),
      ).rejects.toThrow()
      expect(localStorage.getItem('auth_token')).toBeNull()
      expect(replaceMock).not.toHaveBeenCalled()
    } finally {
      Object.defineProperty(window, 'location', {
        configurable: true,
        value: originalLocation,
      })
    }
  })

  it('routes oauth_custom_providers same-origin without broker origin or subsite_domain while keeping inherit_platform on broker', async () => {
    const brokerContext = {
      subsite_id: 101,
      subsite_domain: 'partner.example.test',
      oauth_broker_origin: 'https://broker.example.test',
      oauth_custom_providers: ['GitHub', 'oidc'],
    }

    // Custom providers stay same-origin and omit subsite_domain
    expect(
      buildOAuthLoginStartURL({ provider: 'github', params: { redirect: '/keys' } }, brokerContext),
    ).toBe('/api/v1/auth/oauth/github/start?redirect=%2Fkeys')

    expect(
      buildOAuthLoginStartURL({ provider: 'oidc', params: { redirect: '/dashboard' } }, brokerContext),
    ).toBe('/api/v1/auth/oauth/oidc/start?redirect=%2Fdashboard')

    // Inherited providers still route through oauth_broker_origin with ?subsite_domain=
    expect(
      buildOAuthLoginStartURL({ provider: 'google', params: { redirect: '/keys' } }, brokerContext),
    ).toBe(
      'https://broker.example.test/api/v1/auth/oauth/google/start?redirect=%2Fkeys&subsite_domain=partner.example.test',
    )

    // Action-captcha POST for custom provider targets same-origin /auth/oauth/:provider/start without skipAuthHeader/subsite_domain
    const postSpy = vi.spyOn(apiClient, 'post').mockResolvedValue({
      data: { authorize_url: 'https://github.example.test/login/oauth/authorize' },
    })
    const originalLocation = window.location
    Object.defineProperty(window, 'location', {
      configurable: true,
      value: { ...originalLocation, origin: 'https://partner.example.test' },
    })
    try {
      await startOAuthLogin(
        { provider: 'github', params: { redirect: '/keys' } },
        { turnstile_token: 'tok-custom' },
        brokerContext,
      )
      expect(postSpy).toHaveBeenCalledWith(
        '/auth/oauth/github/start',
        { turnstile_token: 'tok-custom' },
        { params: { redirect: '/keys' } },
      )
    } finally {
      Object.defineProperty(window, 'location', {
        configurable: true,
        value: originalLocation,
      })
    }
  })
})
