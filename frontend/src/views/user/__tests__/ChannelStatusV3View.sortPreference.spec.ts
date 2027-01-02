import { defineComponent, h } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import type { MonitorMatrixRow, MonitorMetric, MonitorSnapshot } from '@/api/channelMonitorV2'
import Select from '@/components/common/Select.vue'

const getMatrix = vi.fn()
const getSnapshot = vi.fn()
enableAutoUnmount(afterEach)

vi.mock('@/api/channelMonitorV2', () => ({
  getMatrix: (...args: unknown[]) => getMatrix(...args),
  getSnapshot: (...args: unknown[]) => getSnapshot(...args),
}))
vi.mock('@/api/vendorStatus', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/vendorStatus')>()
  return {
    ...actual,
    getVendorStatus: vi.fn().mockResolvedValue({ updated_at: '', vendors: [] }),
  }
})
vi.mock('@/api/groups', () => ({
  default: {
    getAvailable: vi.fn().mockResolvedValue([]),
    getUserGroupRates: vi.fn().mockResolvedValue({}),
  },
}))
vi.mock('@/api/groupWatch', () => ({
  groupWatchAPI: {
    listSubscriptions: vi.fn().mockResolvedValue([]),
    subscribe: vi.fn().mockResolvedValue({ group_id: 1, subscribed: true }),
    unsubscribe: vi.fn().mockResolvedValue({ group_id: 1, subscribed: false }),
  },
}))
vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showError: vi.fn(), showSuccess: vi.fn() }),
}))
vi.mock('@/components/layout/AppLayout.vue', () => ({
  default: { template: '<div><slot /></div>' },
}))
vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({ t: (key: string) => key, locale: { value: 'zh-CN' } }),
  }
})

import ChannelStatusV3View from '../ChannelStatusV3View.vue'

function coverage() {
  return {
    requested_start: '2026-09-11T00:00:00Z',
    coverage_start: '2026-09-11T00:00:00Z',
    data_through: '2026-09-11T12:00:00Z',
    computed_at: '2026-09-11T12:00:00Z',
    aggregation_lag_seconds: 0,
    coverage_complete: true,
    bucket_seconds: 3600,
  }
}

function makeMetrics(overrides: Partial<MonitorMetric> = {}): MonitorMetric {
  return {
    success_requests: 10,
    error_requests: 0,
    request_count: 10,
    token_count: 100,
    rpm: 1,
    tpm: 10,
    error_rate: 0,
    cache_rate: 0.5,
    cache_rate_numerator: 5,
    cache_rate_denominator: 10,
    has_samples: true,
    has_cache_samples: true,
    ttft: { sample_count: 10, p50_ms: 200, p95_ms: 300, avg_ms: 210 },
    duration: { sample_count: 10, p50_ms: 500, p95_ms: 700, avg_ms: 520 },
    ...overrides,
  }
}

function makeHealth() {
  return {
    overall: 'healthy' as const,
    error_rate: 'healthy' as const,
    ttft: 'healthy' as const,
    cache: 'healthy' as const,
    minimum_sample: 5,
  }
}

function makeRow(
  platform: string,
  groupId: number,
  groupName: string,
  displayOrder: number,
  metricOverrides: Partial<MonitorMetric> = {},
): MonitorMatrixRow {
  const m = makeMetrics(metricOverrides)
  return {
    platform,
    group_id: groupId,
    group_name: groupName,
    display_order: displayOrder,
    metrics: m,
    health: makeHealth(),
    buckets: [{ bucket_start: '2026-09-11T12:00:00Z', metrics: m, health: makeHealth() }],
  }
}

const snapshot: MonitorSnapshot = {
  config: {
    version: 1,
    enabled: true,
    refresh_interval_seconds: 60,
    platforms: [],
    group_ids: [],
    health_thresholds: {
      minimum_sample: 5,
      warning_error_rate: 0.1,
      critical_error_rate: 0.3,
      target_ttft_ms: 400,
      warning_ttft_ms: 800,
      critical_ttft_ms: 1500,
      warning_cache_rate: 0.2,
      critical_cache_rate: 0.05,
      error_weight: 0.5,
      ttft_weight: 0.3,
      cache_weight: 0.2,
    },
  },
  coverage: coverage(),
  metrics: makeMetrics(),
  health: makeHealth(),
  trend: [],
}

function mountView() {
  return mount(ChannelStatusV3View, {
    global: {
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        Icon: true,
        EmptyState: true,
        Select: defineComponent({
          name: 'SortSelectStub',
          props: ['modelValue', 'options', 'ariaLabel'],
          emits: ['update:modelValue'],
          setup: (props, { emit, attrs }) => () =>
            h(
              'select',
              {
                ...attrs,
                value: props.modelValue,
                onChange: (event: Event) => emit('update:modelValue', (event.target as HTMLSelectElement).value),
              },
              (props.options as Array<{ value: string; label: string }>).map((opt) =>
                h('option', { value: opt.value }, opt.label),
              ),
            ),
        }),
        ChannelMonitorV3Card: defineComponent({
          name: 'ChannelMonitorV3Card',
          props: ['row'],
          setup: (props) => () => h('div', { 'data-testid': `card-${props.row.group_id}` }, props.row.group_name),
        }),
      },
    },
  })
}

describe('ChannelStatusV3View sort and range preference memory', () => {
  beforeEach(() => {
    localStorage.clear()
    getSnapshot.mockReset()
    getMatrix.mockReset()
    getSnapshot.mockResolvedValue(snapshot)
    getMatrix.mockResolvedValue({
      coverage: coverage(),
      group_by: 'platform_group',
      items: [
        makeRow('openai', 1, 'No-Sample', 0, { has_samples: false, error_rate: 0, cache_rate: 0, has_cache_samples: false, ttft: { sample_count: 0, p50_ms: null, p95_ms: null, avg_ms: null } }),
        makeRow('openai', 2, 'Zero-Avail', 1, { error_rate: 1, cache_rate: 0.9, ttft: { sample_count: 10, p50_ms: 90, p95_ms: 120, avg_ms: 95 } }),
        makeRow('openai', 3, 'High-A', 2, { error_rate: 0.02, cache_rate: 0.3, ttft: { sample_count: 10, p50_ms: 350, p95_ms: 400, avg_ms: 360 } }),
        makeRow('openai', 4, 'High-B', 3, { error_rate: 0.02, cache_rate: 0.8, ttft: { sample_count: 10, p50_ms: 150, p95_ms: 200, avg_ms: 160 } }),
        makeRow('anthropic', 10, 'Claude-Low', 4, { error_rate: 0.2, cache_rate: 0.1, ttft: { sample_count: 10, p50_ms: 400, p95_ms: 500, avg_ms: 410 } }),
        makeRow('anthropic', 11, 'Claude-High', 5, { error_rate: 0.01, cache_rate: 0.95, ttft: { sample_count: 10, p50_ms: 110, p95_ms: 160, avg_ms: 120 } }),
      ],
    })
  })

  afterEach(() => {
    localStorage.clear()
  })

  it('preserves default display_order until user changes sort and keeps platform sections unified', async () => {
    const wrapper = mountView()
    await flushPromises()

    const openaiCards = () =>
      wrapper.get('[data-testid="channel-status-platform-openai"]').findAll('[data-testid^="card-"]').map((c) => c.text())
    const anthropicCards = () =>
      wrapper.get('[data-testid="channel-status-platform-anthropic"]').findAll('[data-testid^="card-"]').map((c) => c.text())

    // Default preserves admin/subsite display_order strictly
    expect(openaiCards()).toEqual(['No-Sample', 'Zero-Avail', 'High-A', 'High-B'])
    expect(anthropicCards()).toEqual(['Claude-Low', 'Claude-High'])

    // Sort by availability: ties preserve display_order (High-A before High-B), measured 0% ranks above no-sample
    await wrapper.findComponent(Select).vm.$emit('update:modelValue', 'availability_desc')
    await flushPromises()
    expect(openaiCards()).toEqual(['High-A', 'High-B', 'Zero-Avail', 'No-Sample'])
    expect(anthropicCards()).toEqual(['Claude-High', 'Claude-Low'])
    // Platform section headers stay unified and in earliest display_order order (openai -> anthropic)
    expect(wrapper.findAll('[data-testid^="channel-status-platform-"]').map((el) => el.attributes('data-testid'))).toEqual([
      'channel-status-platform-openai',
      'channel-status-platform-anthropic',
    ])

    // Sort by TTFT ascending: lowest p50 first, missing p50 last
    await wrapper.findComponent(Select).vm.$emit('update:modelValue', 'ttft_asc')
    await flushPromises()
    expect(openaiCards()).toEqual(['Zero-Avail', 'High-B', 'High-A', 'No-Sample'])

    // Sort by cache rate descending: highest cache first, missing cache samples last
    await wrapper.findComponent(Select).vm.$emit('update:modelValue', 'cache_desc')
    await flushPromises()
    expect(openaiCards()).toEqual(['Zero-Avail', 'High-B', 'High-A', 'No-Sample'])

    // Restore default order
    await wrapper.findComponent(Select).vm.$emit('update:modelValue', 'default')
    await flushPromises()
    expect(openaiCards()).toEqual(['No-Sample', 'Zero-Avail', 'High-A', 'High-B'])
  })

  it('persists sort mode and time range in localStorage and restores them on remount', async () => {
    const first = mountView()
    await flushPromises()
    expect(getMatrix).toHaveBeenLastCalledWith(
      expect.objectContaining({ range: '90m' }),
      'platform_group',
      false,
      expect.anything(),
    )

    // Switch to 24h range and availability sort
    const rangeButtons = first.findAll('.channel-range-switch button')
    await rangeButtons[1].trigger('click')
    await first.findComponent(Select).vm.$emit('update:modelValue', 'availability_desc')
    await flushPromises()
    expect(localStorage.getItem('channel-status-v3:range')).toBe('24h')
    expect(localStorage.getItem('channel-status-v3:sort')).toBe('availability_desc')
    first.unmount()

    getMatrix.mockClear()
    const restored = mountView()
    await flushPromises()
    expect(getMatrix).toHaveBeenCalledWith(
      expect.objectContaining({ range: '24h' }),
      'platform_group',
      false,
      expect.anything(),
    )
    expect(restored.findComponent(Select).props('modelValue')).toBe('availability_desc')
    expect(
      restored.get('[data-testid="channel-status-platform-openai"]').findAll('[data-testid^="card-"]').map((c) => c.text()),
    ).toEqual(['High-A', 'High-B', 'Zero-Avail', 'No-Sample'])
  })

  it('falls back safely when localStorage contains invalid range or sort values', async () => {
    localStorage.setItem('channel-status-v3:range', '999y')
    localStorage.setItem('channel-status-v3:sort', 'invalid_mode')

    const wrapper = mountView()
    await flushPromises()
    expect(getMatrix).toHaveBeenCalledWith(
      expect.objectContaining({ range: '90m' }),
      'platform_group',
      false,
      expect.anything(),
    )
    expect(wrapper.findComponent(Select).props('modelValue')).toBe('default')
  })
})
