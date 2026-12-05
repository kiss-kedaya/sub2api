import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'

import UsageStatsCards from '../UsageStatsCards.vue'

const messages: Record<string, string> = {
  'usage.totalRequests': 'Total Requests',
  'usage.inSelectedRange': 'in selected range',
  'usage.totalTokens': 'Total Tokens',
  'usage.in': 'In',
  'usage.out': 'Out',
  'usage.cacheTotal': 'Cache',
  'usage.cacheBreakdown': 'Cache Token Breakdown',
  'usage.cacheCreationTokensLabel': 'Cache Creation',
  'usage.cacheReadTokensLabel': 'Cache Read',
  'usage.totalCost': 'Total Cost',
  'usage.accountCost': 'Cost',
  'usage.standardCost': 'Standard',
  'usage.avgDuration': 'Avg Duration',
}

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => messages[key] ?? key,
    }),
  }
})

const stats = {
  total_requests: 1,
  total_input_tokens: 100,
  total_output_tokens: 50,
  total_cache_tokens: 34,
  total_cache_creation_tokens: 12,
  total_cache_read_tokens: 22,
  total_tokens: 184,
  total_cost: 0.001,
  total_actual_cost: 0.001,
  total_account_cost: 0.001,
  average_duration_ms: 250,
}

describe('UsageStatsCards', () => {
  it('shows cache token breakdown values', () => {
    const wrapper = mount(UsageStatsCards, {
      props: {
        stats,
      },
      global: {
        stubs: {
          Icon: true,
        },
      },
    })

    const text = wrapper.text()
    expect(text).toContain('Cache: 34')
    expect(text).toContain('Cache Token Breakdown')
    expect(text).toContain('Cache Creation')
    expect(text).toContain('12')
    expect(text).toContain('Cache Read')
    expect(text).toContain('22')
  })

  it('keeps the cache tooltip out of the layout while it is hidden', () => {
    const wrapper = mount(UsageStatsCards, {
      props: {
        stats,
      },
      global: {
        stubs: {
          Icon: true,
        },
      },
    })

    const tooltip = wrapper.findAll('span').find((el) => el.classes().includes('group-hover:block'))

    expect(tooltip).toBeDefined()
    // `opacity-0` hides the tooltip visually but keeps it in the layout, so its
    // fixed width still widens the document and causes horizontal scrolling on
    // narrow screens. `hidden` (display: none) takes it out of the flow.
    expect(tooltip?.classes()).toContain('hidden')
    expect(tooltip?.classes()).not.toContain('opacity-0')
  })

  it('anchors the cache tooltip to the trigger right edge', () => {
    const wrapper = mount(UsageStatsCards, {
      props: {
        stats,
      },
      global: {
        stubs: {
          Icon: true,
        },
      },
    })

    const tooltip = wrapper.findAll('span').find((el) => el.classes().includes('group-hover:block'))

    // Centring a fixed 14rem panel on a trigger that sits at the end of the meta line pushed it
    // past the stats strip's right edge (768px: 18.7px, 390px: 15.1px), which is what forced the
    // layout to clip it in the first place. The trigger's right edge can never pass the cell edge.
    expect(tooltip?.classes()).toContain('right-0')
    expect(tooltip?.classes()).not.toContain('left-1/2')
    expect(tooltip?.classes()).not.toContain('-translate-x-1/2')
  })
})


describe('UsageStatsCards loading', () => {
  const mountCards = (props: Record<string, unknown>) =>
    mount(UsageStatsCards, { props: props as never, global: { stubs: { Icon: true } } })

  it('shows placeholders, not zeros, while the first totals are on their way', () => {
    const wrapper = mountCards({ stats: null, loading: true })

    expect(wrapper.attributes('aria-busy')).toBe('true')
    expect(wrapper.findAll('[aria-hidden="true"]').length).toBe(6)
    const text = wrapper.text()
    expect(text).not.toContain('$0.0000')
    expect(text).not.toContain('0ms')
    expect(text).not.toMatch(/\b0\b/)
    // The labels stay, so the strip keeps its shape.
    expect(text).toContain('Total Requests')
    expect(text).toContain('Avg Duration')
  })

  it('keeps the numbers and dims them while a refresh is running', () => {
    const wrapper = mountCards({ stats, loading: true })

    expect(wrapper.attributes('aria-busy')).toBe('true')
    expect(wrapper.classes()).toEqual(expect.arrayContaining(['relative', 'z-10', 'opacity-60']))
    expect(wrapper.findAll('[aria-hidden="true"]').length).toBe(0)
    expect(wrapper.text()).toContain('250ms')
  })

  it('is unchanged when nothing is loading, including the admin page that has no loading state', () => {
    const idle = mountCards({ stats })
    expect(idle.attributes('aria-busy')).toBeUndefined()
    expect(idle.classes()).not.toContain('opacity-60')
    expect(idle.text()).toContain('250ms')

    const empty = mountCards({ stats: null })
    expect(empty.attributes('aria-busy')).toBeUndefined()
    expect(empty.findAll('[aria-hidden="true"]').length).toBe(0)
    expect(empty.text()).toContain('$0.0000')
  })

  it('shows the subsite owner cost total only with a label and a finite value', () => {
    const plain = mountCards({ stats: { ...stats, total_owner_cost: 1.23456 }, showAccountCost: false })
    expect(plain.find('[data-testid="usage-stats-owner-cost"]').exists()).toBe(false)

    const labelled = mountCards({ stats: { ...stats, total_owner_cost: 1.23456 }, showAccountCost: false, ownerCostLabel: 'Cost' })
    expect(labelled.get('[data-testid="usage-stats-owner-cost"]').text()).toBe('Cost $1.2346')

    const unavailable = mountCards({ stats, showAccountCost: false, ownerCostLabel: 'Cost' })
    expect(unavailable.find('[data-testid="usage-stats-owner-cost"]').exists()).toBe(false)
  })
})
