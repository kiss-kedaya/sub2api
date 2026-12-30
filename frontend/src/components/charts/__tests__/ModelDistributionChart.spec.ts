import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { nextTick } from 'vue'

import ModelDistributionChart from '../ModelDistributionChart.vue'

const messages: Record<string, string> = {
  'admin.dashboard.modelDistribution': 'Model Distribution',
  'admin.dashboard.spendingRankingTitle': 'User Spending Ranking',
  'admin.dashboard.viewModelDistribution': 'Model Distribution',
  'admin.dashboard.viewSpendingRanking': 'User Spending Ranking',
  'admin.dashboard.spendingRankingUser': 'User',
  'admin.dashboard.spendingRankingRequests': 'Requests',
  'admin.dashboard.spendingRankingTokens': 'Tokens',
  'admin.dashboard.spendingRankingSpend': 'Spend',
  'admin.dashboard.spendingRankingOther': 'Others',
  'admin.dashboard.model': 'Model',
  'admin.dashboard.requests': 'Requests',
  'admin.dashboard.tokens': 'Tokens',
  'admin.dashboard.actual': 'Actual',
  'admin.dashboard.accountCost': 'Account Cost',
  'admin.dashboard.standard': 'Standard',
  'admin.dashboard.metricTokens': 'By Tokens',
  'admin.dashboard.metricActualCost': 'By Actual Cost',
  'admin.dashboard.noDataAvailable': 'No data available',
  'admin.redeem.userPrefix': 'User #{id}',
}

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) => {
        const message = messages[key] ?? key
        return params
          ? message.replace(/\{(\w+)\}/g, (_, name: string) => String(params[name]))
          : message
      },
    }),
  }
})

vi.mock('vue-chartjs', () => ({
  Doughnut: {
    props: ['data'],
    template: '<div class="chart-data">{{ JSON.stringify(data) }}</div>',
  },
}))

describe('ModelDistributionChart', () => {
  const modelStats = [
    {
      model: 'model-a',
      requests: 8,
      input_tokens: 100,
      output_tokens: 50,
      cache_creation_tokens: 0,
      cache_read_tokens: 0,
      total_tokens: 1000,
      cost: 1.5,
      actual_cost: 0.2,
    },
    {
      model: 'model-b',
      requests: 3,
      input_tokens: 40,
      output_tokens: 20,
      cache_creation_tokens: 0,
      cache_read_tokens: 0,
      total_tokens: 500,
      cost: 0.5,
      actual_cost: 1.4,
    },
  ]

  it('uses total_tokens and token ordering by default', () => {
    const wrapper = mount(ModelDistributionChart, {
      props: {
        modelStats,
      },
      global: {
        stubs: {
          LoadingSpinner: true,
        },
      },
    })

    const chartData = JSON.parse(wrapper.find('.chart-data').text())
    expect(chartData.labels).toEqual(['model-a', 'model-b'])
    expect(chartData.datasets[0].data).toEqual([1000, 500])

    const rows = wrapper.findAll('tbody tr')
    expect(rows[0].text()).toContain('model-a')
    expect(rows[1].text()).toContain('model-b')

    const options = (wrapper.vm as any).$?.setupState.doughnutOptions
    const label = options.plugins.tooltip.callbacks.label({
      label: 'model-a',
      raw: 1000,
      dataset: { data: [1000, 500] },
    })
    expect(label).toBe('model-a: 1.00K (66.7%)')
  })

  it('uses actual_cost and reorders rows in actual cost mode', () => {
    const wrapper = mount(ModelDistributionChart, {
      props: {
        modelStats,
        metric: 'actual_cost',
      },
      global: {
        stubs: {
          LoadingSpinner: true,
        },
      },
    })

    const chartData = JSON.parse(wrapper.find('.chart-data').text())
    expect(chartData.labels).toEqual(['model-b', 'model-a'])
    expect(chartData.datasets[0].data).toEqual([1.4, 0.2])

    const rows = wrapper.findAll('tbody tr')
    expect(rows[0].text()).toContain('model-b')
    expect(rows[1].text()).toContain('model-a')

    const options = (wrapper.vm as any).$?.setupState.doughnutOptions
    const label = options.plugins.tooltip.callbacks.label({
      label: 'model-b',
      raw: 1.4,
      dataset: { data: [1.4, 0.2] },
    })
    expect(label).toBe('model-b: $1.40 (87.5%)')
  })

  it('can hide account cost for user usage stats without account_cost', () => {
    const wrapper = mount(ModelDistributionChart, {
      props: {
        modelStats,
        showAccountCost: false,
      },
      global: {
        stubs: {
          LoadingSpinner: true,
        },
      },
    })

    expect(wrapper.text()).not.toContain('Account Cost')
    expect(wrapper.findAll('thead th')).toHaveLength(5)
    expect(wrapper.findAll('tbody tr')[0].findAll('td')).toHaveLength(5)
  })

  it('uses the dashboard user label policy and renders Others with a dedicated chart color', async () => {
    const wrapper = mount(ModelDistributionChart, {
      props: {
        modelStats: [],
        enableRankingView: true,
        rankingItems: [
          { user_id: 1, email: 'alpha@example.com', username: 'alpha', actual_cost: 12, requests: 10, tokens: 1000 },
          { user_id: 2, email: 'beta@example.com', username: '   ', actual_cost: 8, requests: 6, tokens: 600 },
          { user_id: 3, email: '   ', username: '', actual_cost: 0, requests: 0, tokens: 0 },
        ],
        rankingTotalActualCost: 30,
        rankingTotalRequests: 20,
        rankingTotalTokens: 2000,
      },
      global: {
        stubs: {
          LoadingSpinner: true,
        },
      },
    })

    const rankingButton = wrapper.findAll('button').find((button) => button.text() === 'User Spending Ranking')
    expect(rankingButton).toBeTruthy()
    // The view switch is a UTabs trigger, which activates on mousedown (left button).
    await rankingButton!.trigger('mousedown', { button: 0, ctrlKey: false })

    const chartData = JSON.parse(wrapper.find('.chart-data').text())
    expect(chartData.labels).toEqual([
      '#1 alpha',
      '#2 beta@example.com',
      '#3 User #3',
      'Others',
    ])
    expect(chartData.datasets[0].data).toEqual([12, 8, 0, 10])
    expect(chartData.datasets[0].backgroundColor[0]).toBe('#3b82f6')
    expect(chartData.datasets[0].backgroundColor[3]).toBe('#94a3b8')
    expect(chartData.datasets[0].backgroundColor[3]).not.toBe(chartData.datasets[0].backgroundColor[0])

    const rows = wrapper.findAll('tbody tr')
    expect(rows).toHaveLength(4)
    expect(rows[0].text()).toContain('alpha')
    expect(rows[0].text()).not.toContain('alpha@example.com')
    expect(rows[1].text()).toContain('beta@example.com')
    expect(rows[2].text()).toContain('User #3')
    expect(rows[3].text()).toContain('Others')
    expect(rows[3].text()).toContain('4')
    expect(rows[3].text()).toContain('400')
    expect(rows[3].text()).toContain('$10.00')
  })

  it('ignores breakdown toggling when enableBreakdown is false', async () => {
    const wrapper = mount(ModelDistributionChart, {
      props: {
        modelStats,
        enableBreakdown: false,
      },
      global: {
        stubs: {
          LoadingSpinner: true,
        },
      },
    })

    const setupState = (wrapper.vm as any).$?.setupState
    await setupState.toggleBreakdown('model', 'model-a')
    expect(setupState.expandedKey).toBeNull()
    expect(setupState.breakdownLoading).toBe(false)
  })

  it('renders a full-width table without doughnut when layout is table', () => {
    const wrapper = mount(ModelDistributionChart, {
      props: {
        modelStats,
        layout: 'table',
        showAccountCost: false,
      },
      global: {
        stubs: {
          LoadingSpinner: true,
        },
      },
    })

    expect(wrapper.find('.chart-data').exists()).toBe(false)
    const rows = wrapper.findAll('tbody tr')
    expect(rows).toHaveLength(2)
    expect(rows[0].text()).toContain('model-a')
    expect(wrapper.findAll('thead th')).toHaveLength(5)
    wrapper.unmount()
  })

  it('anchors the underline metric indicator to the bottom edge in table layout', async () => {
    const wrapper = mount(ModelDistributionChart, {
      props: {
        modelStats,
        layout: 'table',
        showMetricToggle: true,
        showAccountCost: false,
      },
      global: {
        stubs: {
          LoadingSpinner: true,
        },
      },
    })
    await nextTick()

    const list = wrapper.get('[data-slot="list"]')
    expect(list.classes()).toContain('border-b')
    expect(list.classes()).toContain('border-default')
    expect(list.classes()).not.toContain('bg-elevated')
    expect(list.classes()).not.toContain('w-full')
    expect(list.classes()).not.toContain('-mb-px')

    const trigger = wrapper.get('[data-slot="trigger"]')
    expect(trigger.classes()).toContain('py-1.5')
    expect(trigger.classes()).not.toContain('py-1')

    // jsdom has no layout resize observer; toggling the controlled metric triggers TabsIndicator's watcher to measure and mount.
    await wrapper.setProps({ metric: 'actual_cost' })
    await nextTick()

    const indicator = wrapper.get('[data-slot="indicator"]')
    expect(indicator.classes()).toContain('top-auto')
    expect(indicator.classes()).toContain('-bottom-px')
    expect(indicator.classes()).toContain('h-0.5')
    expect(indicator.classes()).not.toContain('inset-y-1')
    wrapper.unmount()
  })

  it('aggregates long-tail models into a single Others slice in the doughnut while keeping all rows in the table', () => {
    const manyModels = Array.from({ length: 12 }, (_, idx) => ({
      model: `model-${idx + 1}`,
      requests: 12 - idx,
      input_tokens: 100,
      output_tokens: 50,
      cache_creation_tokens: 0,
      cache_read_tokens: 0,
      total_tokens: (12 - idx) * 1000,
      cost: (12 - idx) * 0.5,
      actual_cost: (12 - idx) * 0.4,
    }))
    const wrapper = mount(ModelDistributionChart, {
      props: { modelStats: manyModels },
      global: { stubs: { LoadingSpinner: true } },
    })

    const chartData = JSON.parse(wrapper.find('.chart-data').text())
    // Top 7 individual models + 1 neutral Others slice = 8 clean slices total
    expect(chartData.labels).toHaveLength(8)
    expect(chartData.labels[0]).toBe('model-1')
    expect(chartData.labels[6]).toBe('model-7')
    expect(chartData.labels[7]).toBe('Others')
    expect(chartData.datasets[0].data[7]).toBe(5000 + 4000 + 3000 + 2000 + 1000)
    expect(chartData.datasets[0].backgroundColor[7]).toBe('#94a3b8')

    // The full scrollable breakdown table still lists all 12 models
    expect(wrapper.findAll('tbody tr')).toHaveLength(12)
    expect(wrapper.get('[data-testid="distribution-donut-center"]').text()).toContain('78.00K')
    wrapper.unmount()
  })
})
