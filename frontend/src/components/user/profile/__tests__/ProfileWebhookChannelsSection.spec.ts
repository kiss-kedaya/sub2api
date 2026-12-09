import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import ProfileWebhookChannelsSection from '../ProfileWebhookChannelsSection.vue'

const mocks = vi.hoisted(() => ({
  get: vi.fn(),
  put: vi.fn(),
  delete: vi.fn(),
  post: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn(),
}))

vi.mock('@/api/client', () => ({ apiClient: mocks }))
vi.mock('@/stores/app', () => ({ useAppStore: () => mocks }))
vi.mock('@/stores', () => ({ useAppStore: () => mocks }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
enableAutoUnmount(afterEach)

function render(props: { feishuEnabled?: boolean; wecomEnabled?: boolean } = {}) {
  return mount(ProfileWebhookChannelsSection, {
    props,
    global: { stubs: { teleport: true } },
  })
}

beforeEach(() => {
  vi.resetAllMocks()
  mocks.get.mockResolvedValue({
    data: {
      data: {
        channels: [
          { channel_type: 'feishu', configured: true, secret_configured: true, enabled: true },
          { channel_type: 'wecom', configured: false, secret_configured: false, enabled: false },
        ],
      },
    },
  })
  mocks.put.mockImplementation(async (url: string, body: Record<string, unknown>) => {
    const channel = url.endsWith('/feishu') ? 'feishu' : 'wecom'
    return {
      data: {
        data: {
          channel_type: channel,
          configured: body.webhook_url !== '',
          secret_configured: channel === 'feishu' && !body.clear_secret && (Boolean(body.secret) || !body.webhook_url),
          enabled: Boolean(body.enabled),
        },
      },
    }
  })
  mocks.delete.mockImplementation(async (url: string) => ({
    data: {
      data: {
        channel_type: url.endsWith('/feishu') ? 'feishu' : 'wecom',
        configured: false,
        secret_configured: false,
        enabled: false,
      },
    },
  }))
  mocks.post.mockResolvedValue({ data: { data: { sent: true } } })
})

describe('ProfileWebhookChannelsSection', () => {
  it('renders both Feishu and WeCom cards with password-masked credential inputs', async () => {
    const wrapper = render()
    await flushPromises()

    expect(mocks.get).toHaveBeenCalledWith('/user/notify-channels', {
      headers: { 'Cache-Control': 'no-store', Pragma: 'no-cache' },
    })
    expect(wrapper.find('[data-testid="profile-webhook-card-feishu"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="profile-webhook-card-wecom"]').exists()).toBe(true)
    expect(wrapper.get('#webhook-url-feishu').attributes('type')).toBe('password')
    expect(wrapper.get('#webhook-secret-feishu').attributes('type')).toBe('password')
    expect(wrapper.get('#webhook-url-wecom').attributes('type')).toBe('password')
    expect(wrapper.find('#webhook-secret-wecom').exists()).toBe(false)
  })

  it('respects feature flags and hides disabled channel cards', async () => {
    const wrapper = render({ feishuEnabled: false, wecomEnabled: true })
    await flushPromises()

    expect(wrapper.find('[data-testid="profile-webhook-card-feishu"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="profile-webhook-card-wecom"]').exists()).toBe(true)
  })

  it('saves WeCom webhook URL and clears input afterward', async () => {
    const wrapper = render()
    await flushPromises()

    await wrapper.get('#webhook-url-wecom').setValue('https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=synthetic-demo')
    await wrapper.get('[data-test="webhook-enabled-wecom"]').trigger('click')
    await wrapper.get('[data-test="webhook-save-wecom"]').trigger('click')
    await flushPromises()

    expect(mocks.put).toHaveBeenCalledWith(
      '/user/notify-channels/wecom',
      {
        webhook_url: 'https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=synthetic-demo',
        enabled: true,
      },
      { headers: { 'Cache-Control': 'no-store', Pragma: 'no-cache' }, _retry: true },
    )
    expect((wrapper.get('#webhook-url-wecom').element as HTMLInputElement).value).toBe('')
    expect(mocks.showSuccess).toHaveBeenCalledWith('profile.webhookChannels.saved')
  })

  it('sends test notification for a saved channel and blocks test when unsaved URL edits exist', async () => {
    const wrapper = render()
    await flushPromises()

    const testBtn = wrapper.get('[data-test="webhook-test-feishu"]')
    expect(testBtn.attributes('disabled')).toBeUndefined()
    await testBtn.trigger('click')
    await flushPromises()

    expect(mocks.post).toHaveBeenCalledWith(
      '/user/notify-channels/feishu/test',
      {},
      { headers: { 'Cache-Control': 'no-store', Pragma: 'no-cache' } },
    )
    expect(mocks.showSuccess).toHaveBeenCalledWith('profile.webhookChannels.testSent')

    // Typing a new URL disables test until saved
    await wrapper.get('#webhook-url-feishu').setValue('https://open.feishu.cn/open-apis/bot/v2/hook/new-hook')
    expect(wrapper.get('[data-test="webhook-test-feishu"]').attributes('disabled')).toBeDefined()
  })

  it('deletes a configured channel through explicit clear action', async () => {
    const wrapper = render()
    await flushPromises()

    await wrapper.get('[data-test="webhook-clear-feishu"]').trigger('click')
    await flushPromises()

    expect(mocks.delete).toHaveBeenCalledWith('/user/notify-channels/feishu', {
      headers: { 'Cache-Control': 'no-store', Pragma: 'no-cache' },
    })
    expect(mocks.showSuccess).toHaveBeenCalledWith('profile.webhookChannels.cleared')
  })

  it('blocks editing after load failure until refresh succeeds', async () => {
    mocks.get.mockRejectedValueOnce(new Error('network error'))
    const wrapper = render()
    await flushPromises()

    expect(wrapper.text()).toContain('profile.webhookChannels.loadFailed')
    expect(wrapper.get('#webhook-url-feishu').attributes('disabled')).toBeDefined()

    mocks.get.mockResolvedValueOnce({
      data: {
        data: {
          channels: [
            { channel_type: 'feishu', configured: true, secret_configured: false, enabled: true },
            { channel_type: 'wecom', configured: false, secret_configured: false, enabled: false },
          ],
        },
      },
    })
    await wrapper.get('[data-test="webhook-refresh-feishu"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('#webhook-url-feishu').attributes('disabled')).toBeUndefined()
  })
})
