import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'

import OpsSystemMetricsTrendChart from '../OpsSystemMetricsTrendChart.vue'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key,
    }),
  }
})

vi.mock('vue-chartjs', () => ({
  Line: {
    name: 'Line',
    props: ['data', 'options', 'plugins'],
    template: '<div class="line-chart" />',
  },
}))

const samplePoints = [
  {
    bucket_start: '2026-12-15T10:00:00Z',
    cpu_usage_percent: 32.5,
    cpu_usage_peak_percent: 48.0,
    memory_usage_percent: 61.2,
    memory_usage_peak_percent: 62.0,
    memory_used_mb: 8192,
    memory_total_mb: 16384,
    goroutine_count: 420,
    db_conn_active: 12,
    db_conn_idle: 8,
    db_conn_waiting: 0,
    redis_conn_total: 18,
    redis_conn_idle: 14,
    concurrency_queue_depth: 1,
    sample_count: 5,
  },
  {
    bucket_start: '2026-12-15T10:05:00Z',
    cpu_usage_percent: null,
    memory_usage_percent: null,
    goroutine_count: null,
    db_conn_active: null,
    db_conn_waiting: null,
    redis_conn_total: null,
    concurrency_queue_depth: null,
    sample_count: 0,
  },
  {
    bucket_start: '2026-12-15T10:10:00Z',
    cpu_usage_percent: 44.1,
    cpu_usage_peak_percent: 44.3,
    memory_usage_percent: 63.0,
    memory_usage_peak_percent: 63.2,
    memory_used_mb: 8400,
    memory_total_mb: 16384,
    goroutine_count: 510,
    db_conn_active: 15,
    db_conn_idle: 5,
    db_conn_waiting: 2,
    redis_conn_total: 22,
    redis_conn_idle: 15,
    concurrency_queue_depth: 3,
    sample_count: 5,
  },
]

describe('OpsSystemMetricsTrendChart', () => {
  it('renders CPU & Memory datasets and preserves null collection gaps instead of zero', () => {
    const wrapper = mount(OpsSystemMetricsTrendChart, {
      props: {
        points: samplePoints,
        loading: false,
        timeRange: '1h',
      },
      global: {
        stubs: {
          EmptyState: true,
          HelpTooltip: true,
        },
      },
    })

    const line = wrapper.findComponent({ name: 'Line' })
    expect(line.exists()).toBe(true)
    const chartData = line.props('data')
    expect(chartData.datasets).toHaveLength(2)
    expect(chartData.datasets[0].data).toEqual([32.5, null, 44.1])
    expect(chartData.datasets[0].spanGaps).toBe(false)
    expect(chartData.datasets[1].data).toEqual([61.2, null, 63.0])
    expect(chartData.datasets[1].spanGaps).toBe(false)

    // Tooltip renders peak and memory MB/GB detail cleanly.
    const options = line.props('options')
    const cpuLabel = options.plugins.tooltip.callbacks.label({
      dataset: chartData.datasets[0],
      datasetIndex: 0,
      dataIndex: 0,
      raw: 32.5,
      parsed: { y: 32.5 },
    })
    expect(cpuLabel).toContain('32.5%')
    expect(cpuLabel).toContain('48.0%')

    const memLabel = options.plugins.tooltip.callbacks.label({
      dataset: chartData.datasets[1],
      datasetIndex: 1,
      dataIndex: 0,
      raw: 61.2,
      parsed: { y: 61.2 },
    })
    expect(memLabel).toContain('61.2%')
    expect(memLabel).toContain('8 GB / 16 GB')
  })

  it('switches to Runtime & Pools view with dual axes', async () => {
    const wrapper = mount(OpsSystemMetricsTrendChart, {
      props: {
        points: samplePoints,
        loading: false,
        timeRange: '1h',
      },
      global: {
        stubs: {
          EmptyState: true,
          HelpTooltip: true,
        },
      },
    })

    await wrapper.get('[data-testid="system-metrics-tab-runtime"]').trigger('click')
    const line = wrapper.findComponent({ name: 'Line' })
    const chartData = line.props('data')
    expect(chartData.datasets).toHaveLength(5)
    expect(chartData.datasets[0].data).toEqual([420, null, 510])
    expect(chartData.datasets[1].data).toEqual([12, null, 15])
    expect(chartData.datasets[2].data).toEqual([0, null, 2])
    expect(chartData.datasets[3].data).toEqual([18, null, 22])
    expect(chartData.datasets[4].data).toEqual([1, null, 3])
  })

  it('allows header controls to wrap cleanly on narrow screens and renders empty state when no samples', () => {
    const wrapper = mount(OpsSystemMetricsTrendChart, {
      props: {
        points: [],
        loading: false,
        timeRange: '1h',
      },
      global: {
        stubs: {
          EmptyState: true,
          HelpTooltip: true,
        },
      },
    })

    const header = wrapper.get('[data-testid="system-metrics-chart-header"]')
    expect(header.classes()).toEqual(expect.arrayContaining(['flex-col', 'sm:flex-row']))

    const toolbar = wrapper.get('[data-testid="system-metrics-chart-toolbar"]')
    expect(toolbar.classes()).toEqual(expect.arrayContaining(['w-full', 'flex-wrap', 'sm:w-auto']))
    expect(wrapper.find('.line-chart').exists()).toBe(false)
  })
})
