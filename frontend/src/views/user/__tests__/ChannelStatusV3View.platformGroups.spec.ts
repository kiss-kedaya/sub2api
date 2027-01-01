import { defineComponent, h } from 'vue'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { MonitorMatrixRow, MonitorSnapshot } from '@/api/channelMonitorV2'
import { getViewCache, setViewCache } from '@/utils/viewCache'

const getMatrix = vi.fn()
const getSnapshot = vi.fn()
const listSubscriptions = vi.fn()
enableAutoUnmount(afterEach)

vi.mock('@/api/channelMonitorV2', () => ({
  getMatrix: (...args: unknown[]) => getMatrix(...args),
  getSnapshot: (...args: unknown[]) => getSnapshot(...args),
}))
vi.mock('@/api/groups', () => ({
  default: {
    getAvailable: vi.fn().mockResolvedValue([]),
    getUserGroupRates: vi.fn().mockResolvedValue({}),
  },
}))
vi.mock('@/api/groupWatch', () => ({
  groupWatchAPI: {
    listSubscriptions: (...args: unknown[]) => listSubscriptions(...args),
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
    bucket_seconds: 300,
  }
}

function metrics() {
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

function health() {
  return {
    overall: 'healthy' as const,
    error_rate: 'healthy' as const,
    ttft: 'healthy' as const,
    cache: 'healthy' as const,
    minimum_sample: 5,
  }
}

function row(platform: string, groupId: number, groupName: string): MonitorMatrixRow {
  return {
    platform,
    group_id: groupId,
    group_name: groupName,
    metrics: metrics(),
    health: health(),
    buckets: [{ bucket_start: '2026-09-11T12:00:00Z', metrics: metrics(), health: health() }],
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
  metrics: metrics(),
  health: health(),
  trend: [],
}

describe('ChannelStatusV3View platform grouping', () => {
  beforeEach(() => {
    listSubscriptions.mockReset()
    listSubscriptions.mockResolvedValue([])
    getSnapshot.mockResolvedValue(snapshot)
    getMatrix.mockResolvedValue({
      coverage: coverage(),
      group_by: 'platform_group',
      items: [
        row('openai', 2, 'Codex'),
        row('gemini', 9, 'Gemini'),
        row('openai', 1, 'GPT'),
      ],
    })
  })

  it('renders one section per platform instead of a flat card grid', async () => {
    const wrapper = mount(ChannelStatusV3View, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          Icon: true,
          EmptyState: true,
          ChannelMonitorV3Card: defineComponent({
            name: 'ChannelMonitorV3Card',
            props: ['row', 'anchorBucketStart', 'bucketSeconds'],
            setup: (props) => () => h('div', { 'data-testid': `card-${props.row.group_id}` }, props.row.group_name),
          }),
        },
      },
    })
    await flushPromises()
    expect(wrapper.find('[data-testid="channel-status-platform-openai"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="channel-status-platform-gemini"]').exists()).toBe(true)
    const openaiCards = wrapper.get('[data-testid="channel-status-platform-openai"]').findAll('[data-testid^="card-"]')
    expect(openaiCards.map((card) => card.text())).toEqual(['GPT', 'Codex'])
  })

  function mountView() {
    return mount(ChannelStatusV3View, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          Icon: true,
          EmptyState: true,
          ChannelMonitorV3Card: defineComponent({
            name: 'ChannelMonitorV3Card',
            props: ['row', 'anchorBucketStart', 'bucketSeconds'],
            setup: (props) => () => h('div', { 'data-testid': `card-${props.row.group_id}` }, props.row.group_name),
          }),
        },
      },
    })
  }

  it('shares the latest valid bucket and matrix step across clustered and compact cards', async () => {
    const older = row('openai', 1, 'GPT')
    const newest = row('openai', 2, 'Codex')
    const compact = row('gemini', 9, 'Gemini')
    newest.buckets[0].bucket_start = '2026-09-11T12:05:00Z'
    compact.buckets.push({ ...compact.buckets[0], bucket_start: 'invalid' })
    getMatrix.mockResolvedValue({
      coverage: { ...coverage(), bucket_seconds: 600 },
      group_by: 'platform_group',
      items: [compact, newest, older],
    })
    const wrapper = mountView()
    await flushPromises()
    const cards = wrapper.findAllComponents({ name: 'ChannelMonitorV3Card' })
    expect(cards).toHaveLength(3)
    for (const card of cards) {
      expect(card.props('anchorBucketStart')).toBe('2026-09-11T12:05:00.000Z')
      expect(card.props('bucketSeconds')).toBe(600)
    }
  })

  it('packs all single-group platforms into one compact grid with their own headings even when separated by clusters', async () => {
    getMatrix.mockResolvedValue({
      coverage: coverage(),
      group_by: 'platform_group',
      items: [
        row('openai', 1, 'GPT'),
        row('openai', 2, 'Codex'),
        row('grok', 5, 'Grok'),
        row('kimi', 6, 'Kimi'),
        row('deepseek', 9, 'DeepSeek A'),
        row('deepseek', 10, 'DeepSeek B'),
        row('gemini', 11, 'Gemini'),
        row('zhipu', 12, 'GLM'),
        row('minimax', 13, 'MiniMax'),
      ],
    })
    const wrapper = mountView()
    await flushPromises()
    const compactSections = wrapper.findAll('[data-testid="channel-status-compact-platforms"]')
    expect(compactSections).toHaveLength(1)
    const compact = compactSections[0]!
    expect(compact.findAll('[data-testid^="channel-status-platform-"]').map(el => el.attributes('data-testid'))).toEqual([
      'channel-status-platform-grok',
      'channel-status-platform-kimi',
      'channel-status-platform-gemini',
      'channel-status-platform-zhipu',
      'channel-status-platform-minimax',
    ])
    for (const platform of ['grok', 'kimi', 'gemini', 'zhipu', 'minimax']) {
      expect(compact.get(`[data-testid="channel-status-platform-${platform}"]`).find('h2').exists()).toBe(true)
    }
    expect(compact.find('[data-testid="card-5"]').text()).toBe('Grok')
    expect(compact.find('[data-testid="card-13"]').text()).toBe('MiniMax')
  })

  it('does not let a later singleton fill a previous multi-group row', async () => {
    getMatrix.mockResolvedValue({
      coverage: coverage(),
      group_by: 'platform_group',
      items: [
        row('kimi', 11, 'Kimi'),
        row('kimi', 12, 'Kimi B300'),
        row('zhipu', 13, 'GLM'),
      ],
    })
    const wrapper = mountView()
    await flushPromises()
    const kimiCards = wrapper.get('[data-testid="channel-status-platform-kimi"]').findAll('[data-testid^="card-"]')
    expect(kimiCards.map((card) => card.text())).toEqual(['Kimi', 'Kimi B300'])
    expect(wrapper.get('[data-testid="channel-status-platform-kimi"]').find('[data-testid="card-13"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="channel-status-platform-zhipu"]').find('[data-testid="card-13"]').text()).toBe('GLM')
  })

  it('isolates the 1s countdown timer to the header without passing ticking countdown props to cards', async () => {
    vi.useFakeTimers()
    let cardRenderCount = 0
    const wrapper = mount(ChannelStatusV3View, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          Icon: true,
          EmptyState: true,
          ChannelMonitorV3Card: defineComponent({
            name: 'ChannelMonitorV3Card',
            props: ['row', 'anchorBucketStart', 'bucketSeconds', 'countdownSeconds'],
            setup: (props) => () => {
              cardRenderCount += 1
              return h('div', { 'data-testid': `card-${props.row.group_id}` }, props.row.group_name)
            },
          }),
        },
      },
    })
    try {
      await flushPromises()
      const cards = wrapper.findAllComponents({ name: 'ChannelMonitorV3Card' })
      expect(cards).toHaveLength(3)
      for (const card of cards) {
        expect(card.props('countdownSeconds')).toBeUndefined()
      }
      expect(wrapper.get('[data-testid="channel-status-countdown"]').attributes('data-seconds')).toBe('60')

      const rendersBeforeTick = cardRenderCount
      await vi.advanceTimersByTimeAsync(3000)
      await flushPromises()

      expect(wrapper.get('[data-testid="channel-status-countdown"]').attributes('data-seconds')).toBe('57')
      expect(cardRenderCount).toBe(rendersBeforeTick)
    } finally {
      wrapper.unmount()
      vi.useRealTimers()
    }
  })

  it('does not pollute watch subscription viewCache when an older load resolves late', async () => {
    let resolveStale!: (ids: number[]) => void
    let resolveFresh!: (ids: number[]) => void
    listSubscriptions
      .mockImplementationOnce(() => new Promise<number[]>((resolve) => { resolveStale = resolve }))
      .mockImplementationOnce(() => new Promise<number[]>((resolve) => { resolveFresh = resolve }))

    setViewCache('user:monitor:watchSubs', [99])
    const wrapper = mountView()
    await flushPromises()

    const vm = wrapper.vm as unknown as { loadWatchSubscriptions: () => Promise<void> }
    void vm.loadWatchSubscriptions()

    resolveFresh([2])
    await flushPromises()
    expect(getViewCache<number[]>('user:monitor:watchSubs')).toEqual([2])

    resolveStale([1])
    await flushPromises()
    expect(getViewCache<number[]>('user:monitor:watchSubs')).toEqual([2])
  })

  it('orders cards and platform sections by backend display_order when provided', async () => {
    getMatrix.mockResolvedValue({
      coverage: coverage(),
      group_by: 'platform_group',
      items: [
        { ...row('anthropic', 1, 'Claude A'), display_order: 2 },
        { ...row('anthropic', 2, 'Claude B'), display_order: 3 },
        { ...row('openai', 10, 'GPT B'), display_order: 1 },
        { ...row('openai', 11, 'GPT A'), display_order: 0 },
      ],
    })
    const wrapper = mountView()
    await flushPromises()

    const sections = wrapper.findAll('[data-testid^="channel-status-platform-"]')
    expect(sections.map((el) => el.attributes('data-testid'))).toEqual([
      'channel-status-platform-openai',
      'channel-status-platform-anthropic',
    ])
    const openaiCards = sections[0].findAll('[data-testid^="card-"]')
    expect(openaiCards.map((c) => c.text())).toEqual(['GPT A', 'GPT B'])
    const anthropicCards = sections[1].findAll('[data-testid^="card-"]')
    expect(anthropicCards.map((c) => c.text())).toEqual(['Claude A', 'Claude B'])
  })

  it('preserves singleton-first and interleaved custom display_order ranks through final layout', async () => {
    getMatrix.mockResolvedValue({
      coverage: coverage(),
      group_by: 'platform_group',
      items: [
        { ...row('openai', 30, 'GPT Tail'), display_order: 3 },
        { ...row('anthropic', 20, 'Claude A'), display_order: 1 },
        { ...row('gemini', 10, 'Gemini Top'), display_order: 0 },
        { ...row('anthropic', 21, 'Claude B'), display_order: 2 },
      ],
    })
    const wrapper = mountView()
    await flushPromises()

    // Final DOM card order strictly follows display_order 0 -> 1 -> 2 -> 3
    const allCards = wrapper.findAll('[data-testid^="card-"]')
    expect(allCards.map((c) => c.text())).toEqual(['Gemini Top', 'Claude A', 'Claude B', 'GPT Tail'])

    // Singleton gemini (rank 0) stays rendered before multi-group anthropic cluster (ranks 1, 2)
    const blocks = wrapper.findAll('[data-testid="channel-status-board"] > section')
    expect(blocks.map((b) => b.attributes('data-layout'))).toEqual(['compact', 'cluster', 'compact'])
  })

  it('merges same-platform groups into one section even when display_order interleaves other platforms', async () => {
    getMatrix.mockResolvedValue({
      coverage: coverage(),
      group_by: 'platform_group',
      items: [
        { ...row('deepseek', 99, 'DeepSeek 官key'), display_order: 0 },
        { ...row('openai', 109, 'GPT 不降智「推荐使用」'), display_order: 1 },
        { ...row('anthropic', 127, 'quick'), display_order: 2 },
        { ...row('openai', 119, 'Codex Ultra Fast'), display_order: 3 },
        { ...row('openai', 92, 'GPT 官key「仿」'), display_order: 4 },
        { ...row('anthropic', 53, 'Claude「特价」'), display_order: 5 },
      ],
    })
    const wrapper = mountView()
    await flushPromises()

    const openaiSections = wrapper.findAll('[data-testid="channel-status-platform-openai"]')
    expect(openaiSections).toHaveLength(1)
    expect(openaiSections[0].findAll('[data-testid^="card-"]').map((c) => c.text())).toEqual([
      'GPT 不降智「推荐使用」',
      'Codex Ultra Fast',
      'GPT 官key「仿」',
    ])

    const anthropicSections = wrapper.findAll('[data-testid="channel-status-platform-anthropic"]')
    expect(anthropicSections).toHaveLength(1)
    expect(anthropicSections[0].findAll('[data-testid^="card-"]').map((c) => c.text())).toEqual([
      'quick',
      'Claude「特价」',
    ])

    // Platform section order follows each platform's earliest display_order:
    // deepseek (0) -> openai (1) -> anthropic (2)
    const allPlatformSections = wrapper.findAll('[data-testid^="channel-status-platform-"]')
    expect(allPlatformSections.map((el) => el.attributes('data-testid'))).toEqual([
      'channel-status-platform-deepseek',
      'channel-status-platform-openai',
      'channel-status-platform-anthropic',
    ])
  })
})
