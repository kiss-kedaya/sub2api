import { defineComponent, h } from 'vue'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { buildFallbackVendorStatusSnapshot, type VendorStatusSnapshot } from '@/api/vendorStatusCatalog'

const getMatrix = vi.fn()
const getSnapshot = vi.fn()
const getVendorStatusMock = vi.fn()

enableAutoUnmount(afterEach)

vi.mock('@/api/channelMonitorV2', () => ({
  getMatrix: (...args: unknown[]) => getMatrix(...args),
  getSnapshot: (...args: unknown[]) => getSnapshot(...args),
}))
vi.mock('@/api/vendorStatus', async (importOriginal) => {
  const actual = await importOriginal<typeof import('@/api/vendorStatus')>()
  return {
    ...actual,
    getVendorStatus: (...args: unknown[]) => getVendorStatusMock(...args),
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

import { resetVendorStatusCacheForTest } from '@/composables/useVendorStatus'
import ChannelStatusV3View from '../ChannelStatusV3View.vue'

function makeCoverage() {
  return {
    requested_start: '2026-12-01T00:00:00Z',
    coverage_start: '2026-12-01T00:00:00Z',
    data_through: '2026-12-01T12:00:00Z',
    computed_at: '2026-12-01T12:00:00Z',
    aggregation_lag_seconds: 0,
    coverage_complete: true,
    bucket_seconds: 300,
  }
}

function makeMetrics() {
  return {
    success_requests: 10,
    error_requests: 0,
    request_count: 10,
    token_count: 100,
    rpm: 1,
    tpm: 10,
    error_rate: 0,
    cache_rate: 0.2,
    cache_rate_numerator: 2,
    cache_rate_denominator: 10,
    ttft: { sample_count: 10, p50_ms: 100, p95_ms: 200, avg_ms: 120 },
    duration: { sample_count: 10, p50_ms: 300, p95_ms: 400, avg_ms: 320 },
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

function makeRow(platform: string, groupId: number, groupName: string) {
  return {
    platform,
    group_id: groupId,
    group_name: groupName,
    metrics: makeMetrics(),
    health: makeHealth(),
    buckets: [{ bucket_start: '2026-12-01T12:00:00Z', metrics: makeMetrics(), health: makeHealth() }],
  }
}

describe('ChannelStatusV3View vendor status integration', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    resetVendorStatusCacheForTest()

    getSnapshot.mockResolvedValue({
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
      coverage: makeCoverage(),
      metrics: makeMetrics(),
      health: makeHealth(),
      trend: [],
    })

    getMatrix.mockResolvedValue({
      coverage: makeCoverage(),
      group_by: 'platform_group',
      items: [
        makeRow('openai', 1, 'GPT'),
        makeRow('openai', 2, 'Codex'),
        makeRow('gemini', 3, 'Gemini'),
      ],
    })

    const snap: VendorStatusSnapshot = buildFallbackVendorStatusSnapshot()
    snap.updated_at = '2026-12-01T12:00:00Z'
    snap.vendors = snap.vendors.map((v) =>
      v.id === 'openai'
        ? { ...v, status: 'degraded', incident_title: 'OpenAI elevated latency' }
        : v,
    )
    snap.active_incident_count = 1
    getVendorStatusMock.mockResolvedValue(snap)
  })

  it('shows header alert dot, top banner, cluster & compact platform badges, and opens drawer', async () => {
    const wrapper = mount(ChannelStatusV3View, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          EmptyState: true,
          BaseDialog: {
            props: ['show'],
            template: '<div v-if="show" data-testid="stub-vendor-dialog"><slot /></div>',
          },
          UButton: {
            props: ['label', 'disabled'],
            emits: ['click'],
            template: '<button type="button" :disabled="disabled" @click="$emit(\'click\')">{{ label }}<slot /></button>',
          },
          UIcon: true,
          UBadge: { template: '<span><slot /></span>' },
          ChannelMonitorV3Card: defineComponent({
            name: 'ChannelMonitorV3Card',
            props: ['row'],
            setup: (props) => () => h('div', { 'data-testid': `card-${props.row.group_id}` }, props.row.group_name),
          }),
        },
      },
    })
    await flushPromises()

    // Header button shows incident alert dot
    expect(wrapper.find('[data-testid="channel-status-vendor-alert-dot"]').exists()).toBe(true)

    // Top banner renders active incident
    expect(wrapper.get('[data-testid="vendor-status-banner"]').text()).toContain('OpenAI elevated latency')

    // Cluster platform (openai) and compact platform (gemini) both show badges
    expect(wrapper.find('[data-testid="vendor-platform-badge-openai"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="vendor-platform-badge-gemini"]').exists()).toBe(true)

    // Clicking header button opens VendorStatusDrawer
    expect(wrapper.find('[data-testid="stub-vendor-dialog"]').exists()).toBe(false)
    await wrapper.get('[data-testid="channel-status-vendor-btn"]').trigger('click')
    expect(wrapper.find('[data-testid="stub-vendor-dialog"]').exists()).toBe(true)
  })
})
