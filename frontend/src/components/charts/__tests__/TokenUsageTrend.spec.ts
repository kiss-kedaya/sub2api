import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { nextTick, ref } from 'vue'
import { Line } from 'vue-chartjs'

import TokenUsageTrend from '../TokenUsageTrend.vue'

const mockLocale = ref<'en' | 'zh'>('en')

const localeMessages: Record<'en' | 'zh', Record<string, string>> = {
  en: {
    'admin.dashboard.tokenUsageTrend': 'Token Usage Trend',
    'admin.dashboard.noDataAvailable': 'No data available',
    'dashboard.totalUsage': 'Total usage',
    'usage.legendInput': 'Input',
    'usage.legendOutput': 'Output',
    'usage.legendCacheCreation': 'Cache Creation',
    'usage.legendCacheRead': 'Cache Read',
    'usage.legendCacheHitRate': 'Cache Hit Rate',
    'usage.actualCost': 'Actual',
    'usage.standardCost': 'Standard',
  },
  zh: {
    'admin.dashboard.tokenUsageTrend': 'Token 使用趋势',
    'admin.dashboard.noDataAvailable': '暂无数据',
    'dashboard.totalUsage': '总用量',
    'usage.legendInput': '输入',
    'usage.legendOutput': '输出',
    'usage.legendCacheCreation': '缓存创建',
    'usage.legendCacheRead': '缓存读取',
    'usage.legendCacheHitRate': '缓存命中率',
    'usage.actualCost': '实际',
    'usage.standardCost': '标准',
  },
}

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      locale: mockLocale,
      t: (key: string) => localeMessages[mockLocale.value][key] ?? key,
    }),
  }
})

vi.mock('vue-chartjs', () => ({
  Line: {
    props: ['data', 'options'],
    template: '<div class="chart-data">{{ JSON.stringify(data) }}</div>',
  },
}))

describe('TokenUsageTrend', () => {
  beforeEach(() => {
    mockLocale.value = 'en'
  })

  const sampleTrend = [{
    date: '2026-09-17', requests: 1, input_tokens: 100, output_tokens: 50,
    total_tokens: 470,
    cache_creation_tokens: 20, cache_read_tokens: 300, cost: 0.02, actual_cost: 0.01,
  }]

  it('uses backend total_tokens in total mode and preserves all detailed series', async () => {
    const wrapper = mount(TokenUsageTrend, { props: { trendData: sampleTrend, mode: 'total' } })
    const chart = wrapper.getComponent(Line)
    expect(chart.props('data').datasets).toHaveLength(1)
    expect(chart.props('data').datasets[0].data).toEqual([470])
    expect(chart.props('options').plugins.legend.display).toBe(false)
    expect(chart.props('options').scales.yPercent.display).toBe(false)
    await wrapper.setProps({ mode: 'breakdown' })
    expect(chart.props('data').datasets).toHaveLength(5)
    expect(chart.props('options').scales.yPercent.display).toBe(true)
    wrapper.unmount()
  })

  it('updates chart label colors when the existing theme toggle changes the root class', async () => {
    const wasDark = document.documentElement.classList.contains('dark')
    document.documentElement.classList.remove('dark')
    const wrapper = mount(TokenUsageTrend, { props: { trendData: sampleTrend } })
    try {
      const lightColor = wrapper.getComponent(Line).props('options').scales.x.ticks.color
      document.documentElement.classList.add('dark')
      await flushPromises()
      expect(wrapper.getComponent(Line).props('options').scales.x.ticks.color).not.toBe(lightColor)
      document.documentElement.classList.remove('dark')
      await flushPromises()
      expect(wrapper.getComponent(Line).props('options').scales.x.ticks.color).toBe(lightColor)
    } finally {
      wrapper.unmount()
      document.documentElement.classList.toggle('dark', wasDark)
    }
  })

  it('paints the total series with an explicit color and keeps the default otherwise', async () => {
    const wrapper = mount(TokenUsageTrend, { props: { trendData: sampleTrend, mode: 'total' } })
    const series = () => wrapper.getComponent(Line).props('data').datasets[0]
    const textColor = wrapper.getComponent(Line).props('options').scales.x.ticks.color
    expect(series().borderColor).toBe(textColor)
    await wrapper.setProps({ color: '#e89ab3' })
    expect(series().borderColor).toBe('#e89ab3')
    expect(series().pointBackgroundColor).toBe('#e89ab3')
    await wrapper.setProps({ mode: 'breakdown' })
    expect(wrapper.getComponent(Line).props('data').datasets.map((d: { borderColor: string }) => d.borderColor)).not.toContain('#e89ab3')
    wrapper.unmount()
  })

  it('disables chart animation by default unless animationDuration is explicitly provided', async () => {
    const wrapper = mount(TokenUsageTrend, { props: { trendData: sampleTrend } })
    expect(wrapper.getComponent(Line).props('options').animation).toBe(false)
    await wrapper.setProps({ animationDuration: 180 })
    expect(wrapper.getComponent(Line).props('options').animation.duration).toBe(180)
    await wrapper.setProps({ animationDuration: 0 })
    expect(wrapper.getComponent(Line).props('options').animation.duration).toBe(0)
    wrapper.unmount()
  })

  it('calculates cache hit rate against all prompt tokens', () => {
    const wrapper = mount(TokenUsageTrend, {
      props: {
        trendData: [
          {
            date: '2026-05-08',
            requests: 1,
            input_tokens: 500,
            output_tokens: 100,
            cache_creation_tokens: 0,
            cache_read_tokens: 1500,
            cost: 0.01,
            actual_cost: 0.005,
          },
        ],
      },
      global: {
        stubs: {
          LoadingSpinner: true,
        },
      },
    })

    const chartData = JSON.parse(wrapper.find('.chart-data').text())
    const hitRateDataset = chartData.datasets.find(
      (ds: any) => ds.label === 'Cache Hit Rate'
    )
    // Hit rate = 1500 / (500 + 1500 + 0) * 100 = 75%
    expect(hitRateDataset.data[0]).toBe(75)
  })

  it('returns 0 hit rate when all prompt tokens are zero', () => {
    const wrapper = mount(TokenUsageTrend, {
      props: {
        trendData: [
          {
            date: '2026-05-08',
            requests: 0,
            input_tokens: 0,
            output_tokens: 0,
            cache_creation_tokens: 0,
            cache_read_tokens: 0,
            cost: 0,
            actual_cost: 0,
          },
        ],
      },
      global: {
        stubs: {
          LoadingSpinner: true,
        },
      },
    })

    const chartData = JSON.parse(wrapper.find('.chart-data').text())
    const hitRateDataset = chartData.datasets.find(
      (ds: any) => ds.label === 'Cache Hit Rate'
    )
    expect(hitRateDataset.data[0]).toBe(0)
  })

  it('includes cache_creation_tokens in denominator for Anthropic models', () => {
    const wrapper = mount(TokenUsageTrend, {
      props: {
        trendData: [
          {
            date: '2026-05-08',
            requests: 1,
            input_tokens: 200,
            output_tokens: 50,
            cache_creation_tokens: 300,
            cache_read_tokens: 500,
            cost: 0.02,
            actual_cost: 0.01,
          },
        ],
      },
      global: {
        stubs: {
          LoadingSpinner: true,
        },
      },
    })

    const chartData = JSON.parse(wrapper.find('.chart-data').text())
    const hitRateDataset = chartData.datasets.find(
      (ds: any) => ds.label === 'Cache Hit Rate'
    )
    // Hit rate = 500 / (200 + 500 + 300) * 100 = 50%
    expect(hitRateDataset.data[0]).toBe(50)
  })

  it('omits the outer card and duplicate heading when bare is true', () => {
    const wrapped = mount(TokenUsageTrend, { props: { trendData: sampleTrend } })
    expect(wrapped.find('h3').exists()).toBe(true)
    wrapped.unmount()

    const bare = mount(TokenUsageTrend, { props: { trendData: sampleTrend, bare: true } })
    expect(bare.find('h3').exists()).toBe(false)
    expect(bare.findComponent(Line).exists()).toBe(true)
    bare.unmount()
  })

  it('localizes dataset labels, tooltip footer, and heading casing reactively on locale change', async () => {
    const wrapper = mount(TokenUsageTrend, { props: { trendData: sampleTrend } })

    const labels = () => wrapper.getComponent(Line).props('data').datasets.map((d: { label: string }) => d.label)
    const footer = () => wrapper.getComponent(Line).props('options').plugins.tooltip.callbacks.footer([{ dataIndex: 0 }])

    expect(labels()).toEqual(['Input', 'Output', 'Cache Creation', 'Cache Read', 'Cache Hit Rate'])
    expect(footer()).toBe('Actual: $0.010 | Standard: $0.020')
    expect(wrapper.find('h3').classes()).toContain('uppercase')

    mockLocale.value = 'zh'
    await nextTick()

    expect(labels()).toEqual(['输入', '输出', '缓存创建', '缓存读取', '缓存命中率'])
    expect(footer()).toBe('实际: $0.010 | 标准: $0.020')
    expect(wrapper.find('h3').text()).toBe('Token 使用趋势')
    expect(wrapper.find('h3').classes()).not.toContain('uppercase')

    wrapper.unmount()
  })

  it('uses clean pointRadius: 0 curves and horizontal compact X-axis labels on multi-point hourly series', () => {
    const hourlyTrend = [
      { date: '2026-12-30 00:00', requests: 10, input_tokens: 100, output_tokens: 50, cache_creation_tokens: 10, cache_read_tokens: 20, total_tokens: 180, cost: 0.1, actual_cost: 0.08 },
      { date: '2026-12-30 01:00', requests: 12, input_tokens: 120, output_tokens: 60, cache_creation_tokens: 15, cache_read_tokens: 30, total_tokens: 225, cost: 0.12, actual_cost: 0.1 },
      { date: '2026-12-30 02:00', requests: 8, input_tokens: 90, output_tokens: 40, cache_creation_tokens: 5, cache_read_tokens: 15, total_tokens: 150, cost: 0.08, actual_cost: 0.06 },
    ]
    const wrapper = mount(TokenUsageTrend, { props: { trendData: hourlyTrend, mode: 'breakdown' } })
    const chart = wrapper.getComponent(Line)
    const datasets = chart.props('data').datasets
    for (const ds of datasets) {
      expect(ds.pointRadius).toBe(0)
      expect(ds.pointHoverRadius).toBeGreaterThanOrEqual(4)
    }
    const xScale = chart.props('options').scales.x
    expect(xScale.grid.display).toBe(false)
    expect(xScale.ticks.maxRotation).toBe(0)
    expect(xScale.ticks.autoSkip).toBe(true)
    const tickCb = xScale.ticks.callback
    const ticks = [{ value: 0 }, { value: 1 }, { value: 2 }]
    expect(tickCb(0, 0, ticks)).toBe('12-30 00:00')
    expect(tickCb(1, 1, ticks)).toBe('01:00')
    wrapper.unmount()
  })
})
