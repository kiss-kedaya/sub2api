import { defineComponent } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import SubsiteOverviewCharts from '../SubsiteOverviewCharts.vue'

const { getUsageTrendMock, getUsageModelsMock } = vi.hoisted(() => ({
  getUsageTrendMock: vi.fn(),
  getUsageModelsMock: vi.fn(),
}))

vi.mock('@/api/subsiteAdmin', () => ({
  subsiteAdminAPI: {
    getUsageTrend: getUsageTrendMock,
    getUsageModels: getUsageModelsMock,
  },
}))

vi.mock('vue-i18n', async (importOriginal) => ({
  ...(await importOriginal<typeof import('vue-i18n')>()),
  useI18n: () => ({
    t: (key: string) => key,
  }),
}))

const TokenUsageTrendStub = defineComponent({
  name: 'TokenUsageTrend',
  props: ['trendData', 'loading', 'error'],
  template:
    '<div data-testid="trend-stub" :data-count="(trendData || []).length" :data-loading="String(Boolean(loading))" :data-error="String(Boolean(error))" />',
})

const ModelDistributionChartStub = defineComponent({
  name: 'ModelDistributionChart',
  props: [
    'metric',
    'modelStats',
    'loading',
    'modelStatsError',
    'showAccountCost',
    'showSourceToggle',
    'showMetricToggle',
    'enableBreakdown',
  ],
  emits: ['update:metric'],
  template:
    '<div data-testid="models-stub" :data-count="(modelStats || []).length" :data-show-account-cost="String(showAccountCost)" :data-show-source-toggle="String(showSourceToggle)" :data-enable-breakdown="String(enableBreakdown)" :data-error="String(Boolean(modelStatsError))" />',
})

function mountCharts(period: 'today' | 'd7' | 'd30' = 'd7') {
  return mount(SubsiteOverviewCharts, {
    props: { period },
    global: {
      stubs: {
        TokenUsageTrend: TokenUsageTrendStub,
        ModelDistributionChart: ModelDistributionChartStub,
        UBadge: { template: '<span data-testid="granularity-badge"><slot /></span>' },
      },
    },
  })
}

describe('SubsiteOverviewCharts', () => {
  beforeEach(() => {
    getUsageTrendMock.mockReset()
    getUsageModelsMock.mockReset()
    getUsageTrendMock.mockResolvedValue({
      trend: [
        {
          date: '2026-12-10',
          requests: 12,
          input_tokens: 1000,
          output_tokens: 500,
          cache_creation_tokens: 0,
          cache_read_tokens: 0,
          total_tokens: 1500,
          cost: 0.1,
          actual_cost: 0.12,
        },
      ],
      start_date: '2026-12-05',
      end_date: '2026-12-11',
      granularity: 'day',
    })
    getUsageModelsMock.mockResolvedValue({
      models: [
        {
          model: 'claude-sonnet-4-5',
          requests: 12,
          input_tokens: 1000,
          output_tokens: 500,
          cache_creation_tokens: 0,
          cache_read_tokens: 0,
          total_tokens: 1500,
          cost: 0.1,
          actual_cost: 0.12,
          account_cost: 0,
        },
      ],
      start_date: '2026-12-05',
      end_date: '2026-12-11',
    })
  })

  it('fetches pre-aggregated subsite trend & models with period-linked granularity and safe chart flags', async () => {
    const wrapper = mountCharts('today')
    await flushPromises()

    expect(getUsageTrendMock).toHaveBeenCalledWith(
      expect.objectContaining({
        granularity: 'hour',
      }),
    )
    expect(getUsageModelsMock).toHaveBeenCalledTimes(1)

    const modelsStub = wrapper.get('[data-testid="models-stub"]')
    expect(modelsStub.attributes('data-show-account-cost')).toBe('false')
    expect(modelsStub.attributes('data-show-source-toggle')).toBe('false')
    expect(modelsStub.attributes('data-enable-breakdown')).toBe('false')
    expect(modelsStub.attributes('data-count')).toBe('1')
    expect(wrapper.get('[data-testid="trend-stub"]').attributes('data-count')).toBe('1')

    await wrapper.setProps({ period: 'd7' })
    await flushPromises()
    expect(getUsageTrendMock).toHaveBeenLastCalledWith(
      expect.objectContaining({
        granularity: 'day',
      }),
    )

    await wrapper.setProps({ period: 'd30' })
    await flushPromises()
    expect(getUsageTrendMock).toHaveBeenLastCalledWith(
      expect.objectContaining({
        granularity: 'day',
      }),
    )

    wrapper.unmount()
  })

  it('ignores stale responses via seq guard when period switches mid-flight', async () => {
    let resolveSlowTrend!: (val: unknown) => void
    let resolveSlowModels!: (val: unknown) => void
    const slowTrend = new Promise((r) => {
      resolveSlowTrend = r
    })
    const slowModels = new Promise((r) => {
      resolveSlowModels = r
    })

    getUsageTrendMock
      .mockReturnValueOnce(slowTrend)
      .mockResolvedValueOnce({
        trend: [
          { date: '2026-12-11 08:00', requests: 5, input_tokens: 10, output_tokens: 20, total_tokens: 30, cost: 0.01, actual_cost: 0.01 },
          { date: '2026-12-11 09:00', requests: 8, input_tokens: 15, output_tokens: 25, total_tokens: 40, cost: 0.02, actual_cost: 0.02 },
        ],
      })
    getUsageModelsMock
      .mockReturnValueOnce(slowModels)
      .mockResolvedValueOnce({
        models: [
          { model: 'gpt-5', requests: 13, input_tokens: 25, output_tokens: 45, total_tokens: 70, cost: 0.03, actual_cost: 0.03, account_cost: 0 },
        ],
      })

    const wrapper = mountCharts('d30')
    await wrapper.setProps({ period: 'today' })
    await flushPromises()

    expect(wrapper.get('[data-testid="trend-stub"]').attributes('data-count')).toBe('2')
    expect(wrapper.get('[data-testid="models-stub"]').attributes('data-count')).toBe('1')

    // Now settle the older d30 request with empty results — must NOT overwrite newer today data
    resolveSlowTrend({ trend: [] })
    resolveSlowModels({ models: [] })
    await flushPromises()

    expect(wrapper.get('[data-testid="trend-stub"]').attributes('data-count')).toBe('2')
    expect(wrapper.get('[data-testid="models-stub"]').attributes('data-count')).toBe('1')
    wrapper.unmount()
  })

  it('marks chart error states on API failure and supports exposed refresh()', async () => {
    getUsageTrendMock.mockRejectedValueOnce(new Error('network down'))
    getUsageModelsMock.mockRejectedValueOnce(new Error('network down'))

    const wrapper = mountCharts('d7')
    await flushPromises()

    expect(wrapper.get('[data-testid="trend-stub"]').attributes('data-error')).toBe('true')
    expect(wrapper.get('[data-testid="models-stub"]').attributes('data-error')).toBe('true')

    await (wrapper.vm as unknown as { refresh: () => Promise<void> }).refresh()
    await flushPromises()

    expect(wrapper.get('[data-testid="trend-stub"]').attributes('data-error')).toBe('false')
    expect(wrapper.get('[data-testid="models-stub"]').attributes('data-error')).toBe('false')
    wrapper.unmount()
  })
})
