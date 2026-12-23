import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { Bar } from 'vue-chartjs'

import UsageSpendHero from '../UsageSpendHero.vue'

const messages: Record<string, string> = {
  'usage.totalCost': 'Total Cost',
  'usage.totalTokens': 'Total Tokens',
  'usage.totalRequests': 'Total Requests',
  'usage.actualCost': 'Actual',
  'admin.dashboard.requests': 'Requests',
  'admin.dashboard.tokens': 'Tokens',
  'admin.dashboard.noDataAvailable': 'No data available',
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

vi.mock('vue-chartjs', () => ({
  Bar: {
    props: ['data', 'options'],
    template: '<div class="bar-chart-stub">{{ JSON.stringify(data) }}</div>',
  },
}))

const sampleStats = {
  total_requests: 93584,
  total_input_tokens: 699410000,
  total_output_tokens: 193600000,
  total_cache_tokens: 4650000000,
  total_cache_read_tokens: 4000000000,
  total_cache_creation_tokens: 650000000,
  total_tokens: 5541966382,
  total_cost: 4847.3116,
  total_actual_cost: 2908.39,
  average_duration_ms: 14190,
}

const sampleTrend = [
  {
    date: '2026-12-21 00:00',
    requests: 120,
    input_tokens: 1000,
    output_tokens: 500,
    cache_creation_tokens: 0,
    cache_read_tokens: 0,
    total_tokens: 1500,
    cost: 12,
    actual_cost: 8.5,
  },
  {
    date: '2026-12-21 01:00',
    requests: 240,
    input_tokens: 2000,
    output_tokens: 1000,
    cache_creation_tokens: 0,
    cache_read_tokens: 0,
    total_tokens: 3000,
    cost: 24,
    actual_cost: 16.2,
  },
]

describe('UsageSpendHero', () => {
  beforeEach(() => {
    document.documentElement.classList.remove('dark')
  })

  it('renders total spend, range label, controls slot, rounded bar chart, and sparkline cards', () => {
    const wrapper = mount(UsageSpendHero, {
      props: {
        stats: sampleStats,
        trendData: sampleTrend,
        startDate: '2026-12-21',
        endDate: '2026-12-22',
        granularity: 'hour',
      },
      slots: {
        controls: '<div data-testid="hero-controls">Range</div>',
      },
      global: {
        stubs: {
          LoadingSpinner: true,
        },
      },
    })

    expect(wrapper.get('[data-testid="usage-hero-total-cost"]').text()).toBe('$2,908.39')
    expect(wrapper.text()).toContain('2026-12-21 — 2026-12-22')
    expect(wrapper.get('[data-testid="hero-controls"]').text()).toBe('Range')
    expect(wrapper.get('[data-testid="usage-hero-total-tokens"]').text()).toContain('5,541,966,382')
    expect(wrapper.get('[data-testid="usage-hero-total-requests"]').text()).toContain('93,584')

    const bar = wrapper.getComponent(Bar)
    const dataset = bar.props('data').datasets[0]
    expect(dataset.data).toEqual([8.5, 16.2])
    expect(dataset.borderRadius).toEqual({
      topLeft: 4,
      topRight: 4,
      bottomLeft: 0,
      bottomRight: 0,
    })
    expect(dataset.borderSkipped).toBe('bottom')
    expect(dataset.maxBarThickness).toBe(10)
    expect(dataset.categoryPercentage).toBe(0.72)
    expect(dataset.barPercentage).toBe(0.78)
    const options = bar.props('options')
    expect(options.animation).toBe(false)
    expect(options.scales.x.border.display).toBe(true)
    expect(options.scales.y.border).toEqual({ display: false })
    expect(options.scales.y.ticks.maxTicksLimit).toBe(3)

    const tooltipLines = options.plugins.tooltip.callbacks.label({
      dataIndex: 1,
      raw: 16.2,
    })
    expect(tooltipLines).toEqual([
      'Actual: $16.20',
      'Tokens: 3.00K',
      'Requests: 240',
    ])

    const svgs = wrapper.findAll('svg')
    expect(svgs).toHaveLength(2)
    for (const svg of svgs) {
      const strokePath = svg.findAll('path').find((p) => p.attributes('fill') === 'none')
      expect(strokePath?.attributes('stroke-width')).toBe('1.35')
      const topStop = svg.find('stop[offset="0%"]')
      expect(topStop.attributes('stop-opacity')).toBe('0.05')
    }
    wrapper.unmount()
  })

  it('switches bar and sparkline colors reactively in dark mode', async () => {
    const wrapper = mount(UsageSpendHero, {
      props: {
        stats: sampleStats,
        trendData: sampleTrend,
      },
      global: { stubs: { LoadingSpinner: true } },
    })

    const lightBarColor = wrapper.getComponent(Bar).props('data').datasets[0].backgroundColor
    document.documentElement.classList.add('dark')
    await flushPromises()
    const darkBarColor = wrapper.getComponent(Bar).props('data').datasets[0].backgroundColor

    expect(darkBarColor).not.toBe(lightBarColor)
    document.documentElement.classList.remove('dark')
    wrapper.unmount()
  })

  it('shows skeleton placeholders when stats are loading with no data, and empty message when trend is empty', () => {
    const wrapper = mount(UsageSpendHero, {
      props: {
        stats: null,
        trendData: [],
        statsLoading: true,
        trendLoading: false,
      },
      global: { stubs: { LoadingSpinner: true } },
    })

    expect(wrapper.get('[data-testid="usage-hero-total-cost"]').text()).not.toContain('$0')
    expect(wrapper.text()).toContain('No data available')
    expect(wrapper.findComponent(Bar).exists()).toBe(false)
    wrapper.unmount()
  })
})
