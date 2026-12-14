import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import AccountCacheRateCell from '../AccountCacheRateCell.vue'

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) =>
        params ? `${key}:${JSON.stringify(params)}` : key
    })
  }
})

describe('AccountCacheRateCell', () => {
  afterEach(() => {
    document.body.innerHTML = ''
  })

  it('renders idle state when account has zero requests in window', () => {
    const wrapper = mount(AccountCacheRateCell, {
      props: {
        stats: {
          requests: 0,
          cache_hit_requests: 0,
          input_tokens: 0,
          cache_read_tokens: 0,
          cache_creation_tokens: 0,
          cache_rate: null,
          request_hit_rate: null
        },
        windowMinutes: 5
      }
    })
    expect(wrapper.find('[data-testid="cache-rate-idle"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="cache-rate-active"]').exists()).toBe(false)
  })

  it('renders healthy emerald tier for >= 60% cache rate', () => {
    const wrapper = mount(AccountCacheRateCell, {
      props: {
        stats: {
          requests: 5144,
          cache_hit_requests: 4139,
          input_tokens: 153_177_463,
          cache_read_tokens: 438_619_663,
          cache_creation_tokens: 0,
          cache_rate: 0.741,
          request_hit_rate: 0.805
        },
        windowMinutes: 5,
        groupLabel: '#109 GPT'
      }
    })
    const valueEl = wrapper.get('[data-testid="cache-rate-value"]')
    expect(valueEl.text()).toContain('74.1%')
    expect(valueEl.classes().join(' ')).toContain('text-emerald-600')
  })

  it('highlights low-cache alert (< 30% with >= 5 samples) in rose', () => {
    const wrapper = mount(AccountCacheRateCell, {
      props: {
        stats: {
          requests: 1017,
          cache_hit_requests: 570,
          input_tokens: 58_829_763,
          cache_read_tokens: 21_751_109,
          cache_creation_tokens: 0,
          cache_rate: 0.27,
          request_hit_rate: 0.56
        },
        windowMinutes: 5
      }
    })
    const valueEl = wrapper.get('[data-testid="cache-rate-value"]')
    expect(valueEl.text()).toContain('27.0%')
    expect(valueEl.classes().join(' ')).toContain('text-rose-600')
  })

  it('suppresses red alert on low-sample (< 5 requests) accounts', () => {
    const wrapper = mount(AccountCacheRateCell, {
      props: {
        stats: {
          requests: 3,
          cache_hit_requests: 0,
          input_tokens: 12000,
          cache_read_tokens: 0,
          cache_creation_tokens: 0,
          cache_rate: 0,
          request_hit_rate: 0
        },
        windowMinutes: 5
      }
    })
    const valueEl = wrapper.get('[data-testid="cache-rate-value"]')
    expect(valueEl.text()).toContain('0.0%')
    expect(valueEl.classes().join(' ')).not.toContain('text-rose-600')
    expect(wrapper.text()).toContain('admin.accounts.cacheRate.lowSampleTag')
  })

  it('renders non-empty readable breakdown inside HelpTooltip when triggered', async () => {
    const wrapper = mount(AccountCacheRateCell, {
      attachTo: document.body,
      props: {
        stats: {
          requests: 89,
          cache_hit_requests: 43,
          input_tokens: 18_400_000,
          cache_read_tokens: 5_900_000,
          cache_creation_tokens: 480_000,
          cache_rate: 0.238,
          request_hit_rate: 0.483
        },
        windowMinutes: 5,
        groupLabel: '#109 GPT'
      }
    })

    const trigger = wrapper.get('.group')
    await trigger.trigger('mouseenter')
    await flushPromises()

    const tooltip = document.body.querySelector<HTMLElement>('[role="tooltip"]')
    expect(tooltip).not.toBeNull()
    const text = tooltip?.textContent?.trim() ?? ''
    expect(text.length).toBeGreaterThan(0)
    expect(text).toContain('admin.accounts.cacheRate.detailTitle:{"window":"5m"}')
    expect(text).toContain('admin.accounts.cacheRate.scopeGroup:{"group":"#109 GPT"}')
    expect(text).toContain('23.8%')
    expect(text).toContain('48.3%')
    expect(text).toContain('(43/89)')
    expect(text).toContain('admin.accounts.cacheRate.cacheReadTokens')
    expect(text).toContain('admin.accounts.cacheRate.uncachedInputTokens')
    expect(text).toContain('admin.accounts.cacheRate.cacheCreationTokens')
    expect(text).toContain('admin.accounts.cacheRate.formulaHint')

    // Uses theme-aware foreground classes instead of invisible text on bg-default popover surface
    expect(tooltip?.className).toContain('text-default')
    expect(tooltip?.querySelector('.text-highlighted')?.textContent).toContain('detailTitle')

    wrapper.unmount()
  })

  it('shows low-sample hint inside tooltip when requests < 5', async () => {
    const wrapper = mount(AccountCacheRateCell, {
      attachTo: document.body,
      props: {
        stats: {
          requests: 3,
          cache_hit_requests: 1,
          input_tokens: 12_000,
          cache_read_tokens: 2_000,
          cache_creation_tokens: 0,
          cache_rate: 0.143,
          request_hit_rate: 0.333
        },
        windowMinutes: 15
      }
    })

    await wrapper.get('button[data-hint-trigger]').trigger('click')
    await flushPromises()

    const tooltip = document.body.querySelector<HTMLElement>('[role="tooltip"]')
    expect(tooltip).not.toBeNull()
    expect(tooltip?.textContent).toContain('admin.accounts.cacheRate.scopeAll')
    expect(tooltip?.textContent).toContain('admin.accounts.cacheRate.lowSampleHint:{"count":3}')
    expect(tooltip?.textContent).not.toContain('admin.accounts.cacheRate.cacheCreationTokens')

    wrapper.unmount()
  })
})
