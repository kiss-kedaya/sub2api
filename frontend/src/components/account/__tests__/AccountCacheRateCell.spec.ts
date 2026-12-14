import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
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
})
