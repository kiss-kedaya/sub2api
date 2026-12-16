import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { MonitorQualityEvent } from '@/api/channelMonitorV2'
import ChannelMonitorV3QualityHistory from '../ChannelMonitorV3QualityHistory.vue'
import { getQualityArtwork, getQualityEvents } from '@/api/channelMonitorV2'
import { clearViewCache } from '@/utils/viewCache'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) =>
        params ? `${key}:${JSON.stringify(params)}` : key,
      locale: { value: 'zh-CN' },
    }),
  }
})

vi.mock('@/api/channelMonitorV2', () => ({
  getQualityEvents: vi.fn(),
  getQualityArtwork: vi.fn(),
}))

const mockedEvents = vi.mocked(getQualityEvents)
const mockedArtwork = vi.mocked(getQualityArtwork)
enableAutoUnmount(afterEach)

function event(id: number, status: 'success' | 'degraded'): MonitorQualityEvent {
  return {
    id,
    group_id: 43,
    model_id: 'claude-sonnet-5',
    status,
    error_message: status === 'degraded' ? 'feet do not plausibly contact crank pedals' : '',
    created_at: '2026-09-28T04:28:14+08:00',
  }
}

function mountHistory(props: Record<string, unknown> = {}) {
  return mount(ChannelMonitorV3QualityHistory, {
    props: { groupId: 43, enabled: true, ...props },
    global: { stubs: { teleport: true } },
  })
}

describe('ChannelMonitorV3QualityHistory', () => {
  it('pauses periodic history requests when the page is hidden', async () => {
    vi.useFakeTimers()
    const visibility = vi.spyOn(document, 'visibilityState', 'get').mockReturnValue('hidden')
    mockedEvents.mockResolvedValue([])
    const wrapper = mountHistory()
    try {
      await flushPromises()
      expect(mockedEvents).toHaveBeenCalledTimes(1)
      await vi.advanceTimersByTimeAsync(120000)
      expect(mockedEvents).toHaveBeenCalledTimes(1)
      visibility.mockReturnValue('visible')
      await vi.advanceTimersByTimeAsync(60000); await flushPromises()
      expect(mockedEvents).toHaveBeenCalledTimes(2)
    } finally { wrapper.unmount(); visibility.mockRestore(); vi.useRealTimers() }
  })
  it('shows tested and actual models without a duplicate fingerprint row or chip provider label', async () => {
    mockedEvents.mockResolvedValue([{ ...event(9, 'degraded'), model_id: 'gpt-6-astra', quality_provider: 'chanshui',
      audit_summary: { score: 0, candidate_model: 'gpt-5.6-luna', sections: [{ name: 'fingerprint', status: '', score: null }] } }])
    const wrapper = mountHistory(); await flushPromises()
    await wrapper.get('[data-testid="quality-history-chip-9"]').trigger('mouseenter'); await flushPromises()
    expect(wrapper.get('[data-testid="quality-tested-model"]').text()).toContain('gpt-6-astra')
    expect(wrapper.get('[data-testid="quality-actual-model"]').text()).toContain('gpt-5.6-luna')
    expect(wrapper.get('[data-testid="quality-audit-summary"]').text()).not.toContain('monitorCommon.qualitySections.fingerprint')
    expect(wrapper.get('[data-testid="quality-history-chip-9"]').text()).not.toContain('monitorCommon.qualityDeepAudit')
    expect(wrapper.get('[data-testid="quality-history-popover"]').text()).toContain('monitorCommon.qualityDeepAudit')
    expect(wrapper.get('[data-testid="quality-history-popover"]').text()).not.toContain('qualityChanshui')
    expect(mockedArtwork).not.toHaveBeenCalled()
  })
  it('shows a safe Chanshui summary without requesting artwork', async () => {
    mockedEvents.mockResolvedValue([{ ...event(9, 'success'), quality_provider: 'chanshui',
      audit_summary: { score: 100, candidate_model: 'gpt-6-astra', sections: [{ name: 'fingerprint', status: '', score: null }] } }])
    const wrapper = mountHistory(); await flushPromises()
    await wrapper.get('[data-testid="quality-history-chip-9"]').trigger('mouseenter'); await flushPromises()
    expect(mockedArtwork).not.toHaveBeenCalled()
    expect(wrapper.find('iframe').exists()).toBe(false)
    expect(wrapper.get('[data-testid="quality-audit-summary"]').text()).toContain('gpt-6-astra')
    expect(wrapper.text()).toContain('100')
    wrapper.unmount()
  })
  beforeEach(() => {
    vi.clearAllMocks()
    clearViewCache()
  })

  it('does not fetch or render when detection is disabled', async () => {
    const wrapper = mountHistory({ enabled: false })
    await flushPromises()
    expect(mockedEvents).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="channel-quality-history"]').exists()).toBe(false)
  })

  it('left-aligns completed checks from newest to oldest and marks degraded ones', async () => {
    mockedEvents.mockResolvedValue([
      { ...event(1, 'success'), created_at: '2026-11-17T11:55:00Z' },
      { ...event(2, 'degraded'), created_at: '2026-11-17T12:00:00Z' },
    ])
    const wrapper = mountHistory()
    await flushPromises()
    expect(mockedEvents).toHaveBeenCalledWith(43, 30)
    expect(wrapper.get('.quality-history-strip').classes()).toContain('justify-start')
    const chips = wrapper.findAll('.quality-history-chip')
    expect(chips).toHaveLength(2)
    expect(chips.map(chip => chip.attributes('data-testid'))).toEqual(['quality-history-chip-2', 'quality-history-chip-1'])
    expect(chips[0].classes()).toContain('is-degraded')
    expect(chips[1].classes()).toContain('is-pass')
  })

  it('sorts invalid timestamps after valid checks and renders MM-DD HH:mm across multiple days', async () => {
    mockedEvents.mockResolvedValue([
      { ...event(10, 'success'), created_at: 'not-a-date' },
      { ...event(11, 'success'), created_at: '2026-11-15T12:00:00Z' },
      { ...event(12, 'degraded'), created_at: '2026-11-17T12:05:00Z' },
    ])
    const wrapper = mountHistory()
    await flushPromises()
    const chips = wrapper.findAll('.quality-history-chip')
    expect(chips.map(chip => chip.attributes('data-testid'))).toEqual([
      'quality-history-chip-12',
      'quality-history-chip-11',
      'quality-history-chip-10',
    ])
    expect(chips[0].find('.quality-history-chip__time').text()).toMatch(/^\d{2}-\d{2} \d{2}:\d{2}$/)
    expect(chips[1].find('.quality-history-chip__time').text()).toMatch(/^\d{2}-\d{2} \d{2}:\d{2}$/)
    expect(chips[2].find('.quality-history-chip__time').text()).toBe('--:--')
  })

  it('shows the empty state when no completed checks exist', async () => {
    mockedEvents.mockResolvedValue([])
    const wrapper = mountHistory()
    await flushPromises()
    expect(wrapper.text()).toContain('monitorCommon.qualityHistoryEmpty')
  })

  it('lazily loads the artwork on hover and renders a sandboxed frame', async () => {
    mockedEvents.mockResolvedValue([event(2, 'degraded')])
    mockedArtwork.mockResolvedValue('<html><svg></svg></html>')
    const wrapper = mountHistory()
    await flushPromises()
    expect(mockedArtwork).not.toHaveBeenCalled()

    await wrapper.find('[data-testid="quality-history-chip-2"]').trigger('mouseenter')
    expect(mockedArtwork).toHaveBeenCalledWith(43, 2, expect.anything())
    await flushPromises()

    const frame = wrapper.find('[data-testid="quality-history-artwork"]')
    expect(frame.exists()).toBe(true)
    expect(frame.attributes('sandbox')).toBe('')
    expect(frame.attributes('referrerpolicy')).toBe('no-referrer')
    expect(frame.attributes('srcdoc')).toContain('<svg>')
    expect(wrapper.text()).toContain('feet do not plausibly contact crank pedals')
    expect(wrapper.get('[data-testid="quality-history-event-id"]').text()).toBe('#2')
  })

  it('reuses the cached artwork on a second hover', async () => {
    mockedEvents.mockResolvedValue([event(2, 'success')])
    mockedArtwork.mockResolvedValue('<html></html>')
    const wrapper = mountHistory()
    await flushPromises()
    const chip = wrapper.find('[data-testid="quality-history-chip-2"]')
    await chip.trigger('mouseenter')
    await flushPromises()
    await wrapper.find('.quality-history-strip').trigger('mouseleave')
    await chip.trigger('mouseenter')
    await flushPromises()
    expect(mockedArtwork).toHaveBeenCalledTimes(1)
  })

  it('keeps existing chips mounted without flashing loading on 60s silent background polls', async () => {
    vi.useFakeTimers()
    let resolveRefresh!: (value: MonitorQualityEvent[]) => void
    mockedEvents
      .mockResolvedValueOnce([event(1, 'success')])
      .mockImplementationOnce(() => new Promise<MonitorQualityEvent[]>((resolve) => { resolveRefresh = resolve }))
    const wrapper = mountHistory()
    try {
      await flushPromises()
      const initialChip = wrapper.get('[data-testid="quality-history-chip-1"]').element
      await vi.advanceTimersByTimeAsync(60000)
      expect(mockedEvents).toHaveBeenCalledTimes(2)
      expect(wrapper.text()).not.toContain('monitorCommon.qualityHistoryLoading')
      expect(wrapper.get('[data-testid="quality-history-chip-1"]').element).toBe(initialChip)
      resolveRefresh([event(1, 'success'), event(2, 'degraded')])
      await flushPromises()
      expect(wrapper.findAll('.quality-history-chip')).toHaveLength(2)
    } finally {
      wrapper.unmount()
      vi.useRealTimers()
    }
  })

  it('keeps empty state displayed without flashing loading on 60s silent background polls when events is empty', async () => {
    vi.useFakeTimers()
    let resolveRefresh!: (value: MonitorQualityEvent[]) => void
    mockedEvents
      .mockResolvedValueOnce([])
      .mockImplementationOnce(() => new Promise<MonitorQualityEvent[]>((resolve) => { resolveRefresh = resolve }))
    const wrapper = mountHistory()
    try {
      await flushPromises()
      expect(wrapper.text()).toContain('monitorCommon.qualityHistoryEmpty')
      await vi.advanceTimersByTimeAsync(60000)
      expect(mockedEvents).toHaveBeenCalledTimes(2)
      expect(wrapper.text()).not.toContain('monitorCommon.qualityHistoryLoading')
      expect(wrapper.text()).toContain('monitorCommon.qualityHistoryEmpty')
      resolveRefresh([])
      await flushPromises()
      expect(wrapper.text()).toContain('monitorCommon.qualityHistoryEmpty')
    } finally {
      wrapper.unmount()
      vi.useRealTimers()
    }
  })

  it('preserves existing chips when a 60s silent background poll fails', async () => {
    vi.useFakeTimers()
    mockedEvents
      .mockResolvedValueOnce([event(1, 'success'), event(2, 'degraded')])
      .mockRejectedValueOnce(new Error('network blip'))
    const wrapper = mountHistory()
    try {
      await flushPromises()
      expect(wrapper.findAll('.quality-history-chip')).toHaveLength(2)
      await vi.advanceTimersByTimeAsync(60000)
      await flushPromises()
      expect(mockedEvents).toHaveBeenCalledTimes(2)
      expect(wrapper.findAll('.quality-history-chip')).toHaveLength(2)
      expect(wrapper.text()).not.toContain('monitorCommon.qualityHistoryFailed')
    } finally {
      wrapper.unmount()
      vi.useRealTimers()
    }
  })

  it('reports a failed artwork load without breaking the popover', async () => {
    mockedEvents.mockResolvedValue([event(3, 'success')])
    mockedArtwork.mockRejectedValue(new Error('boom'))
    const wrapper = mountHistory()
    await flushPromises()
    await wrapper.find('[data-testid="quality-history-chip-3"]').trigger('mouseenter')
    await flushPromises()
    expect(wrapper.text()).toContain('monitorCommon.qualityArtworkFailed')
    expect(wrapper.find('[data-testid="quality-history-artwork"]').exists()).toBe(false)
  })

  it('reuses fresh viewCache entries across remounts and dedupes concurrent in-flight fetches', async () => {
    let resolveInflight!: (value: MonitorQualityEvent[]) => void
    mockedEvents.mockImplementationOnce(
      () => new Promise<MonitorQualityEvent[]>((resolve) => { resolveInflight = resolve }),
    )

    const w1 = mountHistory({ groupId: 99 })
    const w2 = mountHistory({ groupId: 99 })
    expect(mockedEvents).toHaveBeenCalledTimes(1)

    resolveInflight([event(7, 'success')])
    await flushPromises()
    expect(w1.find('[data-testid="quality-history-chip-7"]').exists()).toBe(true)
    expect(w2.find('[data-testid="quality-history-chip-7"]').exists()).toBe(true)
    w1.unmount()
    w2.unmount()

    const w3 = mountHistory({ groupId: 99 })
    await flushPromises()
    expect(mockedEvents).toHaveBeenCalledTimes(1)
    expect(w3.find('[data-testid="quality-history-chip-7"]').exists()).toBe(true)
    w3.unmount()
  })
})
