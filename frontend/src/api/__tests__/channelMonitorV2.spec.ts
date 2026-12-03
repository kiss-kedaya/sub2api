import { afterEach, describe, expect, it, vi } from 'vitest'
import { apiClient } from '../client'
import {
  getDimensions,
  getMatrix,
  getQualityArtwork,
  getQualityEvents,
  getSnapshot,
  repeatedArrayParamsSerializer,
} from '../channelMonitorV2'

afterEach(() => vi.restoreAllMocks())

describe('channel monitor V2 query serialization', () => {
  it('uses repeated keys without bracket suffixes for array filters', () => {
    const query = repeatedArrayParamsSerializer({
      range: '90m',
      platform: ['openai', 'grok'],
      group_id: [1, 2],
      model: undefined,
      group_by: 'platform_group_model',
    })

    expect(query).toBe('range=90m&platform=openai&platform=grok&group_id=1&group_id=2&group_by=platform_group_model')
    expect(query).not.toContain('%5B%5D')
  })

  it('sends the matrix grouping with the shared filters', async () => {
    const get = vi.spyOn(apiClient, 'get').mockResolvedValue({
      data: { coverage: {}, group_by: 'platform_group', items: [] },
    })

    await getMatrix({ range: '24h', platforms: ['openai'], groupIds: [7], models: [] }, 'platform_group', true)

    expect(get).toHaveBeenCalledWith('/admin/channel-monitor-v2/matrix', expect.objectContaining({
      params: {
        range: '24h',
        platform: ['openai'],
        group_id: [7],
        model: undefined,
        group_by: 'platform_group',
      },
    }))
  })

  it('routes subsite scope requests to /subsite-admin/self-operated/channel-monitor-v2', async () => {
    const get = vi.spyOn(apiClient, 'get').mockResolvedValue({
      data: { platforms: [], groups: [], models: [], items: [] },
    })

    await getDimensions({ range: '90m', platforms: [], groupIds: [], models: [] }, 'subsite')
    await getSnapshot({ range: '24h', platforms: ['anthropic'], groupIds: [8101], models: [] }, 'subsite')

    expect(get).toHaveBeenNthCalledWith(
      1,
      '/subsite-admin/self-operated/channel-monitor-v2/dimensions',
      expect.any(Object),
    )
    expect(get).toHaveBeenNthCalledWith(
      2,
      '/subsite-admin/self-operated/channel-monitor-v2/snapshot',
      expect.any(Object),
    )
  })

  it('routes quality events and artwork across default and subsite scopes', async () => {
    const get = vi
      .spyOn(apiClient, 'get')
      .mockResolvedValueOnce({ data: { group_id: 43, events: [] } })
      .mockResolvedValueOnce({ data: { group_id: 8101, events: [] } })
      .mockResolvedValueOnce({ data: { response_text: '<svg />' } })
      .mockResolvedValueOnce({ data: { response_text: '<svg>subsite</svg>' } })

    const controller = new AbortController()
    await getQualityEvents(43, 30, controller.signal)
    await getQualityEvents(8101, 20, controller.signal, 'subsite')
    await getQualityArtwork(43, 9, controller.signal)
    const artwork = await getQualityArtwork(8101, 12, controller.signal, 'subsite')

    expect(get).toHaveBeenNthCalledWith(1, '/channel-monitor-v2/quality-events', {
      params: { group_id: 43, limit: 30 },
      signal: controller.signal,
    })
    expect(get).toHaveBeenNthCalledWith(2, '/subsite-admin/self-operated/channel-monitor-v2/quality-events', {
      params: { group_id: 8101, limit: 20 },
      signal: controller.signal,
    })
    expect(get).toHaveBeenNthCalledWith(3, '/channel-monitor-v2/quality-events/9/artwork', {
      params: { group_id: 43 },
      signal: controller.signal,
    })
    expect(get).toHaveBeenNthCalledWith(4, '/subsite-admin/self-operated/channel-monitor-v2/quality-events/12/artwork', {
      params: { group_id: 8101 },
      signal: controller.signal,
    })
    expect(artwork).toBe('<svg>subsite</svg>')
  })
})
