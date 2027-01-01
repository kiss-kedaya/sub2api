import { ref } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { MonitorHealth, MonitorMatrixRow, MonitorMetric } from '@/api/channelMonitorV2'
import { getQualityEvents } from '@/api/channelMonitorV2'
import type { GroupSignalSource } from '@/utils/groupRateSignals'
import { clearViewCache } from '@/utils/viewCache'
import { CHANNEL_MONITOR_COUNTDOWN_KEY } from '../channelMonitorCountdown'
import ChannelMonitorV3Card from '../ChannelMonitorV3Card.vue'

vi.mock('@/api/channelMonitorV2', () => ({
  getQualityEvents: vi.fn().mockResolvedValue([]),
  getQualityArtwork: vi.fn().mockResolvedValue(''),
}))

const mockedGetQualityEvents = vi.mocked(getQualityEvents)

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({ t: (key: string) => key, te: () => true, locale: { value: 'zh-CN' } }),
  }
})

function metrics(): MonitorMetric {
  return {
    success_requests: 80,
    error_requests: 20,
    request_count: 100,
    token_count: 1000,
    rpm: 1,
    tpm: 10,
    error_rate: 0.2,
    cache_rate: 0.5,
    cache_rate_numerator: 50,
    cache_rate_denominator: 100,
    ttft: { sample_count: 100, p50_ms: 200, p95_ms: 400, avg_ms: 250 },
    duration: { sample_count: 100, p50_ms: 800, p95_ms: 1200, avg_ms: 900 },
  }
}

function health(overall: MonitorHealth['overall']): MonitorHealth {
  return {
    overall,
    error_rate: overall,
    ttft: overall,
    cache: overall,
    minimum_sample: 50,
  }
}

function row(overall: MonitorHealth['overall'], overrides: Partial<MonitorMatrixRow> = {}): MonitorMatrixRow {
  return {
    platform: 'openai',
    group_id: 1,
    group_name: 'Codex',
    metrics: metrics(),
    health: health(overall),
    buckets: [
      {
        bucket_start: '2026-09-09T12:00:00Z',
        metrics: metrics(),
        health: health(overall),
      },
    ],
    ...overrides,
  }
}

function mountCard(options: {
  overall?: MonitorHealth['overall']
  signals?: GroupSignalSource | null
} = {}) {
  return mount(ChannelMonitorV3Card, {
    attachTo: document.body,
    props: {
      row: row(options.overall ?? 'healthy'),
      timelineLength: 12,
      userRateMultiplier: 0.08,
      signals: options.signals ?? null,
    },
    global: {
      stubs: {
        ProviderIcon: true,
        ChannelMonitorV3Timeline: true,
      },
    },
  })
}

const rateUp: GroupSignalSource = {
  recent_rate_change: { direction: 'up', delta: 0.03, previous_rate: 0.06, changed_at: '2026-11-01T12:00:00Z' },
}
const rateDown: GroupSignalSource = {
  recent_rate_change: { direction: 'down', delta: 0.02, previous_rate: 0.11, changed_at: '2026-11-01T12:00:00Z' },
}
const newGroup: GroupSignalSource = { is_new: true, launched_at: '2026-11-05T01:00:00Z', launch_rate: 0.06 }

beforeEach(() => {
  vi.clearAllMocks()
  clearViewCache()
})

afterEach(() => {
  document.body.innerHTML = ''
})

describe('ChannelMonitorV3Card freshness and rate signals', () => {
  it('passes the shared bucket anchor and step to its timeline', () => {
    const wrapper = mount(ChannelMonitorV3Card, {
      props: {
        row: row('healthy'), timelineLength: 18,
        anchorBucketStart: '2026-11-17T12:00:00Z', bucketSeconds: 300,
      },
      global: { stubs: { ProviderIcon: true, ChannelMonitorV3Timeline: true } },
    })
    const timeline = wrapper.getComponent({ name: 'ChannelMonitorV3Timeline' })
    expect(timeline.props('anchorBucketStart')).toBe('2026-11-17T12:00:00Z')
    expect(timeline.props('bucketSeconds')).toBe(300)
    wrapper.unmount()
  })

  it('never renders the retired 样本不足 copy', () => {
    for (const overall of ['healthy', 'warning', 'critical', 'unknown'] as const) {
      const wrapper = mountCard({ overall })
      expect(wrapper.text()).not.toContain('channelMonitorV3.unknown')
      expect(wrapper.text()).not.toContain('样本不足')
      expect(wrapper.find('[data-testid="channel-status-sample-badge"]').exists()).toBe(false)
      wrapper.unmount()
    }
  })

  it('shows the NEW marker beside the rate only for a group the backend flags as new', () => {
    const fresh = mountCard({ signals: newGroup })
    expect(fresh.get('[data-testid="group-rate-signal-new"]').exists()).toBe(true)
    expect(fresh.get('[data-testid="group-rate-signal-new"]').text()).toBe('groupSignals.newBadge')
    fresh.unmount()

    const old = mountCard({ signals: { is_new: false } })
    expect(old.find('[data-testid="group-rate-signal-new"]').exists()).toBe(false)
    old.unmount()
  })

  it('keeps the signals in the meta row, right after the user rate chip', () => {
    const wrapper = mountCard({ signals: rateUp })
    const meta = wrapper.get('.channel-signal-card__meta')
    const kids = Array.from(meta.element.children)
    const rateChip = kids.findIndex((el) => el.textContent?.includes('channelMonitorV3.userRate'))
    const signals = kids.findIndex((el) => el.getAttribute('data-testid') === 'group-rate-signals')
    expect(rateChip).toBeGreaterThanOrEqual(0)
    expect(signals).toBe(rateChip + 1)
    expect(wrapper.find('.channel-signal-card__header > [data-testid="group-rate-signals"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('renders an up arrow in the warning tone for a rate increase', () => {
    const wrapper = mountCard({ signals: rateUp })
    const chip = wrapper.get('[data-testid="group-rate-signal-rate"]')
    expect(chip.attributes('data-direction')).toBe('up')
    expect(chip.text()).toContain('0.03')
    expect(chip.classes()).toContain('text-warning-700')
    expect(chip.classes()).not.toContain('text-success-700')
    wrapper.unmount()
  })

  it('renders a down arrow in the success tone for a rate decrease', () => {
    const wrapper = mountCard({ signals: rateDown })
    const chip = wrapper.get('[data-testid="group-rate-signal-rate"]')
    expect(chip.attributes('data-direction')).toBe('down')
    expect(chip.text()).toContain('0.02')
    expect(chip.classes()).toContain('text-success-700')
    wrapper.unmount()
  })

  it('hides every signal when the backend sends none', () => {
    const wrapper = mountCard()
    expect(wrapper.find('[data-testid="group-rate-signals"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="group-rate-signal-rate"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="group-rate-signal-new"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('shows both markers when a new group was also repriced', () => {
    const wrapper = mountCard({ signals: { ...newGroup, ...rateUp } })
    expect(wrapper.find('[data-testid="group-rate-signal-rate"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="group-rate-signal-new"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('preserves 3-decimal user rate multipliers without truncating 0.045x to 0.04x', () => {
    for (const [rate, expected] of [
      [0.045, '0.045x'],
      [0.065, '0.065x'],
      [0.05, '0.05x'],
      [1, '1.00x'],
    ] as const) {
      const wrapper = mount(ChannelMonitorV3Card, {
        props: { row: row('healthy'), timelineLength: 12, userRateMultiplier: rate },
        global: { stubs: { ProviderIcon: true, ChannelMonitorV3Timeline: true } },
      })
      expect(wrapper.get('.channel-signal-card__meta').text()).toContain(expected)
      wrapper.unmount()
    }
  })
})

describe('ChannelMonitorV3Card low cache rate', () => {
  function mountWithCache(cacheRate: number) {
    const base = row('healthy')
    const cacheMetrics = { ...base.metrics, cache_rate: cacheRate }
    base.metrics = cacheMetrics
    base.buckets = [{ bucket_start: '2026-09-09T12:00:00Z', metrics: cacheMetrics, health: health('healthy') }]
    return mount(ChannelMonitorV3Card, {
      props: { row: base, timelineLength: 12 },
      global: { stubs: { ProviderIcon: true, ChannelMonitorV3Timeline: true } },
    })
  }

  function cacheCell(wrapper: ReturnType<typeof mountWithCache>) {
    return wrapper.get('.channel-signal-card__metrics .channel-signal-card__metric')
  }

  // The cache number is the second child (label first, then the value).
  function cacheValue(wrapper: ReturnType<typeof mountWithCache>) {
    return cacheCell(wrapper).findAll('div')[1]
  }

  it('paints the cache-rate number black at 0%', () => {
    const wrapper = mountWithCache(0)
    expect(cacheCell(wrapper).text()).toContain('0.00%')
    expect(cacheValue(wrapper).classes()).toContain('text-black')
    wrapper.unmount()
  })

  it('paints the cache-rate number black at 29.9%', () => {
    const wrapper = mountWithCache(0.299)
    expect(cacheValue(wrapper).classes()).toContain('text-black')
    wrapper.unmount()
  })

  it('paints the cache-rate number black at 5%', () => {
    const wrapper = mountWithCache(0.05)
    expect(cacheValue(wrapper).classes()).toContain('text-black')
    wrapper.unmount()
  })

  it('keeps the neutral colour at exactly 30%', () => {
    const wrapper = mountWithCache(0.3)
    const classes = cacheValue(wrapper).classes()
    expect(classes).toContain('text-gray-900')
    expect(classes).not.toContain('text-black')
    wrapper.unmount()
  })

  it('keeps the neutral colour above the threshold', () => {
    const wrapper = mountWithCache(0.301)
    const classes = cacheValue(wrapper).classes()
    expect(classes).toContain('text-gray-900')
    expect(classes).not.toContain('text-black')
    wrapper.unmount()
  })
})

describe('ChannelMonitorV3Card health status pill removal', () => {
  it.each(['healthy', 'warning', 'critical', 'unknown'] as const)(
    'never renders a status text pill when latest health is %s',
    (overall) => {
      const wrapper = mountCard({ overall })
      expect(wrapper.find('[data-testid="channel-status-health-pill"]').exists()).toBe(false)
      expect(wrapper.find('[data-testid="channel-status-sample-badge"]').exists()).toBe(false)
      expect(wrapper.text()).not.toContain('channelMonitorV3.statusNormal')
      expect(wrapper.text()).not.toContain('channelMonitorV3.warning')
      expect(wrapper.text()).not.toContain('channelMonitorV3.critical')
      expect(wrapper.text()).not.toContain('channelMonitorV3.unknown')
      expect(wrapper.text()).not.toContain('正常')
      expect(wrapper.text()).not.toContain('需关注')
      expect(wrapper.text()).not.toContain('样本不足')
      wrapper.unmount()
    },
  )
})

describe('ChannelMonitorV3Card collapsible quality history and shared countdown', () => {
  function mountLiveCard(options: {
    qualityEnabled?: boolean
    countdownRef?: ReturnType<typeof ref<number | null>>
  } = {}) {
    return mount(ChannelMonitorV3Card, {
      attachTo: document.body,
      props: {
        row: row('healthy', { group_id: 42, quality_enabled: options.qualityEnabled ?? true }),
        timelineLength: 18,
        userRateMultiplier: 0.14,
      },
      global: {
        provide: options.countdownRef ? { [CHANNEL_MONITOR_COUNTDOWN_KEY as symbol]: options.countdownRef } : {},
        stubs: {
          ProviderIcon: true,
          teleport: true,
          transition: { inheritAttrs: false, template: '<slot />' },
        },
      },
    })
  }

  it('starts collapsed by default without mounting quality history or fetching quality events', async () => {
    const wrapper = mountLiveCard({ qualityEnabled: true })
    await flushPromises()
    const toggle = wrapper.get('[data-testid="quality-history-toggle"]')
    expect(toggle.attributes('aria-expanded')).toBe('false')
    expect(toggle.text()).toContain('channelMonitorV3.qualityCheckToggle')
    expect(wrapper.find('[data-testid="quality-history-panel"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="channel-quality-history"]').exists()).toBe(false)
    expect(mockedGetQualityEvents).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('expands on click to fetch and show quality history, and collapses on second click', async () => {
    mockedGetQualityEvents.mockResolvedValue([
      {
        id: 101,
        group_id: 42,
        model_id: 'gpt-6-astra',
        status: 'success',
        error_message: '',
        created_at: '2026-12-13T12:00:00Z',
      },
    ])
    const wrapper = mountLiveCard({ qualityEnabled: true })
    await flushPromises()

    const toggle = wrapper.get('[data-testid="quality-history-toggle"]')
    await toggle.trigger('click')
    await flushPromises()

    expect(toggle.attributes('aria-expanded')).toBe('true')
    expect(wrapper.find('[data-testid="quality-history-panel"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="channel-quality-history"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="quality-history-chip-101"]').exists()).toBe(true)
    expect(mockedGetQualityEvents).toHaveBeenCalledTimes(1)
    expect(mockedGetQualityEvents).toHaveBeenCalledWith(42, 30)

    await toggle.trigger('click')
    await flushPromises()
    expect(toggle.attributes('aria-expanded')).toBe('false')
    expect(wrapper.find('[data-testid="quality-history-panel"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="channel-quality-history"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('hides the quality toggle when quality_enabled is false', async () => {
    const wrapper = mountLiveCard({ qualityEnabled: false })
    await flushPromises()
    expect(wrapper.find('[data-testid="quality-history-toggle"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="quality-history-panel"]').exists()).toBe(false)
    expect(mockedGetQualityEvents).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('displays the provided page-level countdown in the timeline legend right slot', async () => {
    const countdownRef = ref<number | null>(50)
    const wrapper = mountLiveCard({ qualityEnabled: true, countdownRef })
    await flushPromises()
    expect(wrapper.get('[data-testid="channel-card-countdown"]').attributes('data-seconds')).toBe('50')

    countdownRef.value = 49
    await flushPromises()
    expect(wrapper.get('[data-testid="channel-card-countdown"]').attributes('data-seconds')).toBe('49')

    countdownRef.value = null
    await flushPromises()
    expect(wrapper.find('[data-testid="channel-card-countdown"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('distinguishes redacted no-traffic card from real 100% success / 0% cache card', () => {
    const noTrafficMetrics: MonitorMetric = {
      ...metrics(),
      request_count: 0,
      rpm: 0,
      tpm: 0,
      error_rate: 0,
      cache_rate: 0,
      cache_rate_denominator: 0,
      has_samples: false,
      has_cache_samples: false,
    }
    const noTrafficWrapper = mount(ChannelMonitorV3Card, {
      props: {
        row: row('unknown', {
          metrics: noTrafficMetrics,
          buckets: [{ bucket_start: '2026-09-09T12:00:00Z', metrics: noTrafficMetrics, health: health('unknown') }],
        }),
        timelineLength: 12,
      },
      global: { stubs: { ProviderIcon: true, ChannelMonitorV3Timeline: true } },
    })
    const metricVals = noTrafficWrapper.findAll('.channel-signal-card__metric .font-mono').map(n => n.text())
    expect(metricVals[0]).toBe('-')
    expect(metricVals[1]).toBe('-')
    noTrafficWrapper.unmount()

    const realZeroCacheMetrics: MonitorMetric = {
      ...noTrafficMetrics,
      has_samples: true,
      has_cache_samples: true,
    }
    const realWrapper = mount(ChannelMonitorV3Card, {
      props: {
        row: row('healthy', {
          metrics: realZeroCacheMetrics,
          buckets: [{ bucket_start: '2026-09-09T12:00:00Z', metrics: realZeroCacheMetrics, health: health('healthy') }],
        }),
        timelineLength: 12,
      },
      global: { stubs: { ProviderIcon: true, ChannelMonitorV3Timeline: true } },
    })
    const realVals = realWrapper.findAll('.channel-signal-card__metric .font-mono').map(n => n.text())
    expect(realVals[0]).toBe('0.00%')
    expect(realVals[1]).toBe('100.0%')
    realWrapper.unmount()
  })
})
