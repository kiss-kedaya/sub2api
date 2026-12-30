import { defineComponent } from 'vue'
import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'

let lastChartProps: { data: any; options: any; type: string } | null = null

vi.mock('vue-chartjs', () => ({
  Chart: defineComponent({
    name: 'Chart',
    props: ['type', 'data', 'options', 'ariaLabel'],
    setup(props) {
      lastChartProps = { type: props.type, data: props.data, options: props.options }
      return {}
    },
    template: '<canvas data-testid="upstream-trend-canvas" />',
  }),
}))

import UpstreamTrendChart from '../UpstreamTrendChart.vue'

describe('UpstreamTrendChart', () => {
  it('renders trend mode with solid-dot legend labels, pointRadius 0, horizontal compact X ticks, and hidden vertical gridlines', () => {
    lastChartProps = null
    const wrapper = mount(UpstreamTrendChart, {
      props: {
        mode: 'trend',
        unit: 'USD',
        isZh: true,
        trendPoints: [
          { day: '2026-12-27', unit: 'USD', spend: 12.5, balance_close: 120, accounts: 3 },
          { day: '2026-12-28', unit: 'USD', spend: 15.0, balance_close: 105, accounts: 3 },
          { day: '2026-12-29', unit: 'USD', spend: 9.25, balance_close: 95.75, accounts: 3 },
        ],
      },
      global: {
        stubs: {
          UIcon: true,
        },
      },
    })

    expect(wrapper.find('[data-testid="upstream-trend-canvas"]').exists()).toBe(true)
    expect(lastChartProps).not.toBeNull()

    const { data, options } = lastChartProps!
    expect(data.datasets).toHaveLength(2)
    expect(data.datasets[0].type).toBe('bar')
    expect(data.datasets[0].borderRadius).toEqual({ topLeft: 4, topRight: 4, bottomLeft: 0, bottomRight: 0 })
    expect(data.datasets[1].type).toBe('line')
    expect(data.datasets[1].pointRadius).toBe(0)
    expect(data.datasets[1].pointHoverRadius).toBe(4.5)
    expect(data.datasets[1].cubicInterpolationMode).toBe('monotone')

    expect(options.animation).toBe(false)
    expect(options.plugins.legend.display).toBe(true)
    expect(options.plugins.legend.position).toBe('top')
    expect(options.plugins.legend.align).toBe('end')
    expect(options.plugins.legend.labels.usePointStyle).toBe(true)
    expect(options.plugins.legend.labels.pointStyle).toBe('circle')
    expect(typeof options.plugins.legend.labels.generateLabels).toBe('function')

    expect(options.scales.x.grid.display).toBe(false)
    expect(options.scales.x.ticks.maxRotation).toBe(0)
    expect(options.scales.x.ticks.minRotation).toBe(0)
    expect(options.scales.x.ticks.callback(0, 0, [{ value: 0 }])).toBe('12-27')
    expect(options.scales.y.grid.drawTicks).toBe(false)
    wrapper.unmount()
  })

  it('renders history mode with compact day-boundary timestamps and empty state when no points exist', () => {
    lastChartProps = null
    const wrapper = mount(UpstreamTrendChart, {
      props: {
        mode: 'history',
        unit: 'USD',
        historyPoints: [
          { balance: 100, unit: 'USD', sampled_at: '2026-12-29T08:00:00' },
          { balance: 96, unit: 'USD', sampled_at: '2026-12-29T09:00:00' },
          { balance: 92, unit: 'USD', sampled_at: '2026-12-29T10:00:00' },
        ],
      },
      global: { stubs: { UIcon: true } },
    })

    const { data, options } = lastChartProps!
    expect(data.datasets).toHaveLength(1)
    expect(data.datasets[0].pointRadius).toBe(0)
    expect(options.plugins.legend.display).toBe(false)
    expect(options.scales.x.ticks.maxRotation).toBe(0)
    const tick0 = options.scales.x.ticks.callback(0, 0, [{ value: 0 }, { value: 1 }])
    const tick1 = options.scales.x.ticks.callback(1, 1, [{ value: 0 }, { value: 1 }])
    // Dates stay on every visible history tick so autoSkip cannot drop day context.
    expect(tick0).toMatch(/^\d{2}-\d{2} \d{2}:\d{2}$/)
    expect(tick1).toMatch(/^\d{2}-\d{2} \d{2}:\d{2}$/)
    expect(tick0).toBe('12-29 08:00')
    expect(tick1).toBe('12-29 09:00')
    wrapper.unmount()

    const empty = mount(UpstreamTrendChart, {
      props: { mode: 'trend', trendPoints: [], emptyText: 'No trend data' },
      global: { stubs: { UIcon: true } },
    })
    expect(empty.find('[data-testid="upstream-trend-canvas"]').exists()).toBe(false)
    expect(empty.text()).toContain('No trend data')
    empty.unmount()
  })
})
