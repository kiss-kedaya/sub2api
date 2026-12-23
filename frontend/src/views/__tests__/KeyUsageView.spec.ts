import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { describe, expect, it, beforeEach, afterEach, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { nextTick } from 'vue'

import KeyUsageView from '../KeyUsageView.vue'

const { showInfo, showSuccess, showError, fetchPublicSettings, appStoreState } = vi.hoisted(() => ({
  showInfo: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn(),
  fetchPublicSettings: vi.fn(),
  appStoreState: {
    cachedPublicSettings: null as Record<string, unknown> | null,
    siteName: 'Sub2API',
    siteLogo: '',
    docUrl: '',
    subsiteId: 0,
    subsiteDomain: '',
    subsiteFooterText: '',
    subsiteContactUrl: '',
    publicSettingsLoaded: true,
  },
}))

const messages: Record<string, string> = {
  'keyUsage.title': 'API Key Usage',
  'keyUsage.subtitle': 'Usage status',
  'keyUsage.placeholder': 'sk-test',
  'keyUsage.query': 'Query',
  'keyUsage.querying': 'Querying...',
  'keyUsage.privacyNote': 'Privacy note',
  'keyUsage.dateRange': 'Date Range:',
  'keyUsage.dateRangeToday': 'Today',
  'keyUsage.dateRange7d': '7 Days',
  'keyUsage.dateRange30d': '30 Days',
  'keyUsage.dateRange90d': '90 Days',
  'keyUsage.dateRangeCustom': 'Custom',
  'keyUsage.apply': 'Apply',
  'keyUsage.used': 'Used',
  'keyUsage.detailInfo': 'Detail Information',
  'keyUsage.tokenStats': 'Token Statistics',
  'keyUsage.dailyDetail': 'Daily Detail',
  'keyUsage.date': 'Date',
  'keyUsage.requests': 'Requests',
  'keyUsage.inputTokens': 'Input Tokens',
  'keyUsage.outputTokens': 'Output Tokens',
  'keyUsage.cacheReadTokens': 'Cache Read',
  'keyUsage.cacheWriteTokens': 'Cache Write',
  'keyUsage.cost': 'Cost',
  'keyUsage.quotaMode': 'Key Quota Mode',
  'keyUsage.walletBalance': 'Wallet Balance',
  'keyUsage.totalQuota': 'Total Quota',
  'keyUsage.limit5h': '5-Hour Limit',
  'keyUsage.limitDaily': 'Daily Limit',
  'keyUsage.limit7d': '7-Day Limit',
  'keyUsage.limitWeekly': 'Weekly Limit',
  'keyUsage.limitMonthly': 'Monthly Limit',
  'keyUsage.remainingQuota': 'Remaining Quota',
  'keyUsage.usedQuota': 'Used Quota',
  'keyUsage.subscriptionType': 'Subscription Type',
  'keyUsage.todayRequests': 'Today Requests',
  'keyUsage.todayInputTokens': 'Today Input',
  'keyUsage.todayOutputTokens': 'Today Output',
  'keyUsage.todayTokens': 'Today Tokens',
  'keyUsage.todayCacheCreation': 'Today Cache Creation',
  'keyUsage.todayCacheRead': 'Today Cache Read',
  'keyUsage.todayCost': 'Today Cost',
  'keyUsage.rpmTpm': 'RPM / TPM',
  'keyUsage.totalRequests': 'Total Requests',
  'keyUsage.totalInputTokens': 'Total Input',
  'keyUsage.totalOutputTokens': 'Total Output',
  'keyUsage.totalTokensLabel': 'Total Tokens',
  'keyUsage.totalCacheCreation': 'Total Cache Creation',
  'keyUsage.totalCacheRead': 'Total Cache Read',
  'keyUsage.totalCost': 'Total Cost',
  'keyUsage.avgDuration': 'Avg Duration',
  'keyUsage.querySuccess': 'Query successful',
  'keyUsage.queryFailed': 'Query failed',
  'keyUsage.queryFailedRetry': 'Query failed, please try again later',
  'home.viewDocs': 'Docs',
  'home.switchToLight': 'Light',
  'home.switchToDark': 'Dark',
  'home.footer.allRightsReserved': 'All rights reserved.',
}

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => messages[key] ?? key,
      locale: { value: 'en' },
    }),
  }
})

vi.mock('@/stores', () => ({
  useAppStore: () => ({
    get cachedPublicSettings() { return appStoreState.cachedPublicSettings },
    get siteName() { return appStoreState.siteName },
    get siteLogo() { return appStoreState.siteLogo },
    get docUrl() { return appStoreState.docUrl },
    get subsiteId() { return appStoreState.subsiteId },
    get isSubsite() { return appStoreState.subsiteId > 0 },
    get subsiteDomain() { return appStoreState.subsiteDomain },
    get subsiteFooterText() { return appStoreState.subsiteFooterText },
    get subsiteContactUrl() { return appStoreState.subsiteContactUrl },
    get publicSettingsLoaded() { return appStoreState.publicSettingsLoaded },
    fetchPublicSettings,
    showInfo,
    showSuccess,
    showError,
  }),
}))

describe('KeyUsageView daily detail', () => {
  beforeEach(() => {
    showInfo.mockReset()
    showSuccess.mockReset()
    showError.mockReset()
    fetchPublicSettings.mockReset()
    localStorage.clear()

    Object.defineProperty(window, 'matchMedia', {
      configurable: true,
      value: vi.fn().mockReturnValue({ matches: false }),
    })
    vi.stubGlobal('requestAnimationFrame', (cb: FrameRequestCallback) => window.setTimeout(() => cb(0), 0))
    vi.stubGlobal('fetch', vi.fn().mockResolvedValue({
      ok: true,
      json: async () => ({
        mode: 'quota_limited',
        isValid: true,
        status: 'active',
        quota: {
          limit: 10,
          used: 1,
          remaining: 9,
          unit: 'USD',
        },
        usage: {
          today: {
            requests: 1,
            input_tokens: 10,
            output_tokens: 20,
            cache_creation_tokens: 0,
            cache_read_tokens: 0,
            total_tokens: 30,
            actual_cost: 0.01,
          },
          total: {
            requests: 12,
            input_tokens: 100,
            output_tokens: 200,
            cache_creation_tokens: 10,
            cache_read_tokens: 30,
            total_tokens: 340,
            actual_cost: 0.12,
          },
          rpm: 0,
          tpm: 0,
        },
        daily_usage: [
          {
            date: '2026-05-19',
            requests: 12,
            input_tokens: 100,
            output_tokens: 200,
            cache_read_tokens: 30,
            cache_write_tokens: 10,
            total_tokens: 340,
            cost: 0.15,
            actual_cost: 0.12,
          },
        ],
      }),
    }))
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.unstubAllGlobals()
  })

  it('renders daily usage detail rows after a successful query', async () => {
    const wrapper = mount(KeyUsageView, {
      global: {
        stubs: {
          RouterLink: { template: '<a><slot /></a>' },
          LocaleSwitcher: true,
          Icon: true,
        },
      },
    })

    await wrapper.find('input').setValue('sk-test-key')
    await wrapper.find('input').trigger('keydown.enter')
    await flushPromises()
    await nextTick()

    const fetchMock = vi.mocked(fetch)
    expect(fetchMock).toHaveBeenCalledWith(
      expect.stringContaining('/v1/usage?'),
      expect.objectContaining({
        headers: { Authorization: 'Bearer sk-test-key' },
      })
    )
    expect(String(fetchMock.mock.calls[0][0])).toContain('days=30')

    const text = wrapper.text()
    expect(text).toContain('Daily Detail')
    expect(text).toContain('Date')
    expect(text).toContain('Cache Read')
    expect(text).toContain('Cache Write')
    expect(text).toContain('2026-05-19')
    expect(text).toContain('12')
    expect(text).toContain('100')
    expect(text).toContain('200')
    expect(text).toContain('30')
    expect(text).toContain('10')
    expect(text).toContain('$0.12')

    wrapper.unmount()
  })

  it('queries the current local calendar date near midnight', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date(2026, 6, 13, 0, 30))

    const wrapper = mount(KeyUsageView, {
      global: {
        stubs: {
          RouterLink: { template: '<a><slot /></a>' },
          LocaleSwitcher: true,
          Icon: true,
        },
      },
    })

    await wrapper.find('input').setValue('sk-test-key')
    await wrapper.find('input').trigger('keydown.enter')
    await flushPromises()

    const requestUrl = String(vi.mocked(fetch).mock.calls[0][0])
    expect(requestUrl).toContain('start_date=2026-07-13')
    expect(requestUrl).toContain('end_date=2026-07-13')

    wrapper.unmount()
  })

  it('uses Studio Blue + Obsidian Graphite tokens, linear reduced-motion skeleton, and 16px mobile inputs without backdrop blur', () => {
    const source = readFileSync(resolve(__dirname, '../KeyUsageView.vue'), 'utf8')
    expect(source).toContain('min-h-dvh')
    expect(source).not.toContain('min-h-screen')
    expect(source).not.toContain('backdrop-blur-xs')
    expect(source).not.toContain('transition-shadow')
    expect(source).not.toMatch(/transition\s*:[^;]*box-shadow/)
    expect(source).toContain('min-h-11 min-w-11')
    expect(source).toContain('min-w-0 flex-1')
    expect(source).not.toContain('#14b8a6')
    expect(source).not.toContain('#e5e7eb')
    expect(source).not.toContain('#334155')
    expect(source).not.toMatch(/\b(?:text|bg|border|divide)-(?:gray|dark)-/)
    expect(source).toContain('shimmer-kv 1.8s linear infinite')
    expect(source).toContain('@media (prefers-reduced-motion: reduce)')
    expect(source).toContain('<LoadingSpinner')
    const spinnerSource = readFileSync(resolve(__dirname, '../../components/common/LoadingSpinner.vue'), 'utf8')
    expect(spinnerSource).toContain('motion-reduce:animate-none')
    expect(source).toContain('text-base sm:text-sm')
    expect(source).toContain('text-base sm:text-xs')
    expect(source).not.toMatch(/\.skeleton\s*\{[^}]*border-radius\s*:/)
    expect(source).not.toMatch(/\.tabular-nums\s*\{[^}]*letter-spacing\s*:/)
    expect(source).not.toMatch(/outline\s*:\s*none/)
  })

  it('hides main-site GitHub link and renders sanitized subsite footer/contact link on subsites', async () => {
    try {
      appStoreState.subsiteId = 101
      appStoreState.subsiteDomain = 'partner.example.test'
      appStoreState.siteName = 'Sub2API'
      appStoreState.docUrl = 'https://docs.main-platform.test'
      appStoreState.subsiteFooterText = 'Subsite Legal Footer'
      appStoreState.subsiteContactUrl = 'https://help.partner.test'

      const wrapper = mount(KeyUsageView, {
        global: {
          stubs: {
            RouterLink: { props: ['to'], template: '<a :href="typeof to === \'string\' ? to : \'\'"><slot /></a>' },
            LocaleSwitcher: true,
            Icon: true,
          },
        },
      })
      await flushPromises()

      const hrefs = wrapper.findAll('a').map((a) => a.attributes('href') ?? '')
      expect(hrefs.some((h) => h.includes('github.com'))).toBe(false)
      expect(hrefs.some((h) => h.includes('docs.main-platform.test'))).toBe(false)
      expect(hrefs).toContain('/docs?page=quick-start')
      expect(wrapper.text()).toContain('partner.example.test')
      expect(wrapper.text()).not.toContain('Sub2API')
      expect(wrapper.get('[data-testid="key-usage-subsite-footer"]').text()).toBe('Subsite Legal Footer')
      expect(wrapper.get('[data-testid="key-usage-subsite-contact"]').attributes('href')).toBe('https://help.partner.test/')
      wrapper.unmount()

      // Plain-text contact renders as non-link text.
      appStoreState.subsiteContactUrl = '微信：partner_support'
      const plainWrapper = mount(KeyUsageView, {
        global: {
          stubs: {
            RouterLink: { props: ['to'], template: '<a :href="typeof to === \'string\' ? to : \'\'"><slot /></a>' },
            LocaleSwitcher: true,
            Icon: true,
          },
        },
      })
      await flushPromises()
      expect(plainWrapper.find('[data-testid="key-usage-subsite-contact"]').exists()).toBe(false)
      expect(plainWrapper.get('[data-testid="key-usage-subsite-contact-text"]').text()).toContain('微信：partner_support')
      plainWrapper.unmount()
    } finally {
      appStoreState.subsiteId = 0
      appStoreState.subsiteDomain = ''
      appStoreState.siteName = 'Sub2API'
      appStoreState.docUrl = ''
      appStoreState.subsiteFooterText = ''
      appStoreState.subsiteContactUrl = ''
    }
  })
})
