import { describe, expect, it, vi, beforeEach } from 'vitest'
import { defineComponent, h } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'

const isV2 = vi.fn(() => true)

vi.mock('@/utils/featureFlags', () => ({
  isChannelMonitorV2Mode: () => isV2(),
}))

vi.mock('../ChannelStatusV2View.vue', () => ({
  __esModule: true,
  default: defineComponent({ name: 'ChannelStatusV2View', setup: () => () => h('div', { 'data-testid': 'v2' }) }),
}))
vi.mock('../ChannelStatusV3View.vue', () => ({
  default: defineComponent({ name: 'ChannelStatusV3View', setup: () => () => h('div', { 'data-testid': 'v3' }) }),
}))

import ChannelStatusView from '../ChannelStatusView.vue'

describe('ChannelStatusView mode switch', () => {
  beforeEach(() => {
    isV2.mockReset()
    window.history.replaceState({}, '', '/channel-status')
  })

  it('renders V3 by default when V2 passive mode is active', () => {
    isV2.mockReturnValue(true)
    const wrapper = mount(ChannelStatusView, { global: { mocks: { $route: { query: {} } } } })
    expect(wrapper.find('[data-testid="v3"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="v2"]').exists()).toBe(false)
  })

  it('renders V2 diagnostic view lazily when monitor_view=v2 query param is set', async () => {
    isV2.mockReturnValue(true)
    window.history.replaceState({}, '', '/channel-status?monitor_view=v2')
    const wrapper = mount(ChannelStatusView, { global: { mocks: { $route: { query: { monitor_view: 'v2' } } } } })
    await flushPromises()
    expect(wrapper.find('[data-testid="v2"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="v3"]').exists()).toBe(false)
  })
})
