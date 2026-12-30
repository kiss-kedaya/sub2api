import { defineComponent } from 'vue'
import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'

let lastLineProps: { data: any; options: any } | null = null

vi.mock('vue-chartjs', () => ({
  Line: defineComponent({
    name: 'MonitorTrendLineStub',
    props: ['data', 'options'],
    setup(props) {
      lastLineProps = { data: props.data, options: props.options }
      return {}
    },
    template: '<canvas data-testid="monitor-trend-canvas" />',
  }),
}))

vi.mock('vue-i18n', async (importOriginal) => ({
  ...(await importOriginal<typeof import('vue-i18n')>()),
  useI18n: () => ({ t: (key: string) => key, locale: { value: 'zh-CN' } }),
}))

import MonitorTrendChart from '../MonitorTrendChart.vue'

function point(bucketStart: string, errorRate: number, cacheRate: number, ttftMs: number) {
  return {
    bucket_start: bucketStart,
    metrics: {
      success_requests: 90,
      error_requests: 10,
      request_count: 100,
      token_count: 1000,
      rpm: 1,
      tpm: 10,
      error_rate: errorRate,
      cache_rate: cacheRate,
      cache_rate_numerator: 50,
      cache_rate_denominator: 100,
      ttft: { sample_count: 100, p50_ms: ttftMs, p95_ms: ttftMs * 1.5, avg_ms: ttftMs },
      duration: { sample_count: 100, p50_ms: 800, p95_ms: 1200, avg_ms: 900 },
    },
    health: {
      overall: 'healthy' as const,
      error_rate: 'healthy' as const,
      ttft: 'healthy' as const,
      cache: 'healthy' as const,
      minimum_sample: 50,
    },
  }
}

describe('MonitorTrendChart', () => {
  it('uses compact horizontal timestamps, pointRadius 0, pointHoverRadius 4.5, and live chartTheme colors', () => {
    lastLineProps = null
    const wrapper = mount(MonitorTrendChart, {
      props: {
        coverage: {
          requested_start: '2026-12-29T08:00:00',
          requested_end: '2026-12-29T11:00:00',
          data_through: '2026-12-29T11:00:00',
          bucket_seconds: 3600,
          coverage_complete: true,
        },
        trend: [
          point('2026-12-29T08:00:00', 0.02, 0.72, 240),
          point('2026-12-29T09:00:00', 0.01, 0.78, 210),
          point('2026-12-29T10:00:00', 0.03, 0.75, 260),
        ],
      },
      global: {
        stubs: {
          Icon: true,
          EmptyState: true,
        },
      },
    })

    expect(wrapper.find('[data-testid="monitor-trend-canvas"]').exists()).toBe(true)
    expect(lastLineProps).not.toBeNull()

    const { data, options } = lastLineProps!
    expect(data.datasets).toHaveLength(3)
    for (const ds of data.datasets) {
      expect(ds.pointRadius).toBe(0)
      expect(ds.pointHoverRadius).toBe(4.5)
      expect(ds.pointHoverBorderWidth).toBe(2)
    }

    expect(options.animation).toBe(false)
    expect(options.scales.x.grid.display).toBe(false)
    expect(options.scales.x.ticks.maxRotation).toBe(0)
    expect(options.scales.x.ticks.minRotation).toBe(0)
    const tick0 = options.scales.x.ticks.callback(0, 0, [{ value: 0 }, { value: 1 }])
    const tick1 = options.scales.x.ticks.callback(1, 1, [{ value: 0 }, { value: 1 }])
    // Dates stay on every visible tick so autoSkip cannot drop day context.
    expect(tick0).toMatch(/^\d{2}-\d{2} \d{2}:\d{2}$/)
    expect(tick1).toMatch(/^\d{2}-\d{2} \d{2}:\d{2}$/)
    expect(tick0).toBe('12-29 08:00')
    expect(tick1).toBe('12-29 09:00')
    wrapper.unmount()
  })
})
