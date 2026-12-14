import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import GroupUpstreamCacheStrip from '../GroupUpstreamCacheStrip.vue'
import type { GroupCacheSummaryResponse } from '@/types'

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

const sampleSummary: GroupCacheSummaryResponse = {
  window_minutes: 5,
  group: { id: 109, name: 'GPT Pool', platform: 'openai' },
  summary: {
    total_accounts: 3,
    active_accounts: 2,
    low_cache_accounts: 1,
    idle_accounts: 1,
    requests: 6161,
    cache_hit_requests: 4709,
    input_tokens: 212_007_226,
    cache_read_tokens: 460_370_772,
    cache_creation_tokens: 0,
    cache_rate: 0.6847,
    request_hit_rate: 0.7643
  },
  accounts: [
    {
      account_id: 34763,
      name: 'upstream-a',
      platform: 'openai',
      type: 'apikey',
      status: 'active',
      schedulable: true,
      priority: 1,
      requests: 5144,
      cache_hit_requests: 4139,
      input_tokens: 153_177_463,
      cache_read_tokens: 438_619_663,
      cache_creation_tokens: 0,
      cache_rate: 0.741,
      request_hit_rate: 0.805,
      low_cache: false
    },
    {
      account_id: 34764,
      name: 'upstream-low',
      platform: 'openai',
      type: 'apikey',
      status: 'active',
      schedulable: true,
      priority: 2,
      requests: 1017,
      cache_hit_requests: 570,
      input_tokens: 58_829_763,
      cache_read_tokens: 21_751_109,
      cache_creation_tokens: 0,
      cache_rate: 0.27,
      request_hit_rate: 0.56,
      low_cache: true
    },
    {
      account_id: 34799,
      name: 'upstream-idle',
      platform: 'openai',
      type: 'apikey',
      status: 'active',
      schedulable: false,
      priority: 3,
      requests: 0,
      cache_hit_requests: 0,
      input_tokens: 0,
      cache_read_tokens: 0,
      cache_creation_tokens: 0,
      cache_rate: null,
      request_hit_rate: null,
      low_cache: false
    }
  ],
  computed_at: '2026-12-14T11:30:00Z'
}

describe('GroupUpstreamCacheStrip', () => {
  it('renders weighted cache rate, surfaces low-cache anomaly first, and emits window & select events', async () => {
    localStorage.removeItem('admin-accounts-group-cache-strip-collapsed')
    const wrapper = mount(GroupUpstreamCacheStrip, {
      props: {
        data: sampleSummary,
        windowMinutes: 5
      }
    })

    expect(wrapper.get('[data-testid="group-cache-weighted-rate"]').text()).toBe('68.5%')
    expect(wrapper.find('[data-testid="group-cache-anomaly-badge"]').exists()).toBe(true)

    // With 1 low-cache anomaly, default sort automatically puts the broken upstream first.
    const tiles = wrapper.findAll('[data-testid^="group-cache-tile-"]:not([data-testid^="group-cache-tile-rate-"])')
    expect(tiles).toHaveLength(3)
    expect(tiles[0].attributes('data-testid')).toBe('group-cache-tile-34764')
    expect(tiles[1].attributes('data-testid')).toBe('group-cache-tile-34763')
    expect(tiles[2].attributes('data-testid')).toBe('group-cache-tile-34799')

    await wrapper.get('[data-testid="cache-window-15"]').trigger('click')
    expect(wrapper.emitted('update:windowMinutes')).toEqual([[15]])

    await tiles[0].trigger('click')
    expect(wrapper.emitted('select-account')).toEqual([[34764]])

    await wrapper.get('[data-testid="group-cache-sort-toggle"]').trigger('click')
    const reordered = wrapper.findAll('[data-testid^="group-cache-tile-"]:not([data-testid^="group-cache-tile-rate-"])')
    expect(reordered[0].attributes('data-testid')).toBe('group-cache-tile-34763')
  })
})
