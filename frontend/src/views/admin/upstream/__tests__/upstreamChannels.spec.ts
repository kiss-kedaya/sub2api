import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import zhUpstreamChannels from '@/i18n/locales/zh/upstreamChannels'
import ChannelsPanel from '../ChannelsPanel.vue'
import AnnouncementsPanel from '../AnnouncementsPanel.vue'
import ApiKeysPanel from '../ApiKeysPanel.vue'
import BillingPanel from '../BillingPanel.vue'
import * as upstreamApi from '@/api/admin/upstreamChannel'
import accountsAPI from '@/api/admin/accounts'

const router = createRouter({
  history: createMemoryHistory(),
  routes: [{ path: '/', component: { template: '<div />' } }],
})

function lookupZh(key: string, params?: Record<string, unknown>): string {
  const path = key.replace(/^upstreamChannels\./, '').split('.')
  let cur: unknown = zhUpstreamChannels
  for (const part of path) {
    if (cur && typeof cur === 'object' && part in (cur as Record<string, unknown>)) {
      cur = (cur as Record<string, unknown>)[part]
    } else {
      return key
    }
  }
  if (typeof cur !== 'string') return key
  if (!params) return cur
  return cur.replace(/\{(\w+)\}/g, (_, k: string) => String(params[k] ?? ''))
}

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) => lookupZh(key, params),
    locale: { value: 'zh' },
  }),
}))

vi.mock('@/components/layout/PageToolbar.vue', () => ({
  default: { template: '<div><slot name="left" /><slot name="right" /></div>' },
}))

vi.mock('@/components/common/BaseDialog.vue', () => ({
  default: {
    props: ['show', 'title'],
    template: '<div v-if="show" data-test="dialog"><h2>{{ title }}</h2><slot /><slot name="footer" /></div>',
  },
}))

vi.mock('@/components/common/Select.vue', () => ({
  default: {
    name: 'Select',
    props: ['modelValue', 'options', 'ariaLabel'],
    emits: ['update:modelValue'],
    template: `
      <select
        :aria-label="ariaLabel"
        :value="modelValue === null || modelValue === undefined ? '' : String(modelValue)"
        @change="onChange"
      >
        <option v-for="opt in options" :key="String(opt.value)" :value="opt.value === null ? '' : String(opt.value)">
          {{ opt.label }}
        </option>
      </select>
    `,
    methods: {
      onChange(e: Event) {
        const raw = (e.target as HTMLSelectElement).value
        const matched = (this.options as Array<{ value: unknown }>).find(
          opt => (opt.value === null ? '' : String(opt.value)) === raw
        )
        this.$emit('update:modelValue', matched ? matched.value : raw)
      },
    },
  },
}))

vi.mock('@/components/auth/TotpStepUpDialog.vue', () => ({
  default: { template: '<div />' },
}))

vi.mock('@/composables/useStepUp', () => ({
  useStepUp: () => ({ run: async <T>(fn: () => Promise<T>) => fn() }),
  isStepUpCancelled: () => false,
  isStepUpBlocked: () => false,
  stepUpBlockReason: () => '',
}))

vi.mock('@/api/admin/accounts', () => ({
  default: { create: vi.fn() },
}))

vi.mock('@/api/admin/upstreamChannel', () => ({
  listChannels: vi.fn(),
  getChannel: vi.fn(),
  createChannel: vi.fn(),
  updateChannel: vi.fn(),
  deleteChannel: vi.fn(),
  loginChannel: vi.fn(),
  channelBalance: vi.fn(),
  listChannelAnnouncements: vi.fn(),
  syncChannelAnnouncements: vi.fn(),
  listUpstreamAPIKeys: vi.fn(),
  listUpstreamAPIKeyGroups: vi.fn(),
  createUpstreamAPIKey: vi.fn(),
  updateUpstreamAPIKey: vi.fn(),
  deleteUpstreamAPIKey: vi.fn(),
  revealUpstreamAPIKey: vi.fn(),
  channelRechargeInfo: vi.fn(),
  createChannelRecharge: vi.fn(),
  redeemOnChannel: vi.fn(),
  channelSubscriptionInfo: vi.fn(),
  channelSubscriptionUsage: vi.fn(),
  createChannelSubscription: vi.fn(),
}))

const stubs = {
  UInput: {
    props: ['modelValue', 'placeholder', 'type'],
    emits: ['update:modelValue'],
    template:
      '<input :type="type || \'text\'" :value="modelValue" :placeholder="placeholder" @input="$emit(\'update:modelValue\', $event.target.value)" />',
  },
  UButton: {
    props: ['label', 'disabled', 'loading'],
    emits: ['click'],
    template: '<button type="button" :disabled="disabled" @click="$emit(\'click\')">{{ label }}</button>',
  },
  UBadge: {
    template: '<span class="badge"><slot /></span>',
  },
  UAlert: {
    props: ['title', 'description'],
    template: '<div class="alert">{{ title }} {{ description }}<slot /></div>',
  },
  USwitch: {
    props: ['modelValue'],
    emits: ['update:modelValue'],
    template:
      '<input type="checkbox" :checked="modelValue" @change="$emit(\'update:modelValue\', $event.target.checked)" />',
  },
}

const newAPIChannel: upstreamApi.UpstreamChannel = {
  id: 2,
  name: 'Star NewAPI',
  site_kind: 'newapi',
  site_url: 'https://newapi.example.com',
  username: 'uid:88',
  auth_user_id: 88,
  has_password: false,
  has_access_token: true,
  has_session: true,
  turnstile_enabled: false,
  has_captcha_key: false,
  sync_announcements: true,
  status: 'active',
  tags: ['主力'],
  created_at: '2026-12-01T00:00:00Z',
  updated_at: '2026-12-01T00:00:00Z',
}

const sub2APIChannel: upstreamApi.UpstreamChannel = {
  id: 1,
  name: 'Main Sub2API',
  site_kind: 'sub2api',
  site_url: 'https://sub2.example.com',
  username: 'ops@example.com',
  has_password: true,
  has_access_token: false,
  has_session: true,
  turnstile_enabled: false,
  has_captcha_key: false,
  sync_announcements: true,
  status: 'active',
  tags: [],
  created_at: '2026-12-01T00:00:00Z',
  updated_at: '2026-12-01T00:00:00Z',
}

beforeEach(() => {
  vi.resetAllMocks()
})

describe('ChannelsPanel New API support', () => {
  it('renders Sub2API & New API badges, syncs New API balance, and creates New API channel', async () => {
    vi.mocked(upstreamApi.listChannels).mockResolvedValue({
      items: [newAPIChannel, sub2APIChannel],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    vi.mocked(upstreamApi.channelBalance).mockResolvedValue({
      channel_id: 2,
      site_kind: 'newapi',
      balance: 12.5,
      used_balance: 3.25,
      request_count: 40,
      group: 'vip',
      unit: 'USD',
    })
    vi.mocked(upstreamApi.createChannel).mockResolvedValue(newAPIChannel)

    const wrapper = mount(ChannelsPanel, { global: { plugins: [router], stubs } })
    await flushPromises()

    const badges = wrapper.findAll('[data-test="site-kind-badge"]').map(b => b.text())
    expect(badges).toContain('New API')
    expect(badges).toContain('Sub2API')
    expect(wrapper.text()).toContain('UID #88')
    expect(wrapper.text()).toContain('已存 Access Token')

    // Sync New API balance
    const balanceBtn = wrapper.findAll('button').find(b => b.text() === '同步余额')
    expect(balanceBtn).toBeTruthy()
    await balanceBtn!.trigger('click')
    await flushPromises()
    expect(upstreamApi.channelBalance).toHaveBeenCalledWith(2)
    expect(wrapper.text()).toContain('$12.5000')
    expect(wrapper.text()).toContain('vip')

    // Open create dialog and switch site_kind to newapi
    const addBtn = wrapper.findAll('button').find(b => b.text() === '新增上游')
    await addBtn!.trigger('click')
    await flushPromises()

    const siteKindSelect = wrapper.find('[data-test="site-kind-select"]')
    await siteKindSelect.setValue('newapi')
    await flushPromises()

    const dialog = wrapper.find('[data-test="dialog"]')
    expect(dialog.text()).toContain('用户 ID (New-Api-User)')
    expect(dialog.text()).toContain('系统访问令牌 (Access Token)')

    const inputs = dialog.findAll('input')
    await inputs[0].setValue('Fresh NewAPI')
    await inputs[1].setValue('https://fresh.example.com')
    await inputs[2].setValue('105')
    await inputs[3].setValue('test-newapi-token-01')

    const createBtn = dialog.findAll('button').find(b => b.text() === '创建')
    await createBtn!.trigger('click')
    await flushPromises()

    expect(upstreamApi.createChannel).toHaveBeenCalledWith(
      expect.objectContaining({
        name: 'Fresh NewAPI',
        site_kind: 'newapi',
        site_url: 'https://fresh.example.com',
        auth_user_id: 105,
        access_token: 'test-newapi-token-01',
      })
    )
    wrapper.unmount()
  })

  it('blocks saving an origin change without supplying new credentials', async () => {
    vi.mocked(upstreamApi.listChannels).mockResolvedValue({
      items: [newAPIChannel],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    const wrapper = mount(ChannelsPanel, { global: { plugins: [router], stubs } })
    await flushPromises()

    const editBtn = wrapper.findAll('button').find(b => b.text() === '编辑')
    await editBtn!.trigger('click')
    await flushPromises()

    const dialog = wrapper.find('[data-test="dialog"]')
    const siteUrlInput = dialog.findAll('input')[1]
    await siteUrlInput.setValue('https://other-origin.example.com')
    await flushPromises()

    expect(dialog.text()).toContain('不会复用旧站点的密文')
    const saveBtn = dialog.findAll('button').find(b => b.text() === '保存')
    await saveBtn!.trigger('click')
    await flushPromises()

    expect(upstreamApi.updateChannel).not.toHaveBeenCalled()
    expect(wrapper.text()).toContain('变更站点地址后必须提供新的凭据')
    wrapper.unmount()
  })
})

describe('AnnouncementsPanel New API support', () => {
  it('shows New API notice hint and syncs notices', async () => {
    vi.mocked(upstreamApi.listChannels).mockResolvedValue({
      items: [newAPIChannel],
      total: 1,
      page: 1,
      page_size: 100,
      pages: 1,
    })
    vi.mocked(upstreamApi.listChannelAnnouncements).mockResolvedValue({
      items: [],
      total: 0,
      page: 1,
      page_size: 20,
      pages: 0,
    })
    vi.mocked(upstreamApi.syncChannelAnnouncements).mockResolvedValue({
      channel_id: 2,
      fetched: 1,
      added: 1,
      updated: 0,
      seeded: 1,
      pushed: 0,
      unread: 0,
    })

    const wrapper = mount(AnnouncementsPanel, { global: { plugins: [router], stubs } })
    await flushPromises()

    const select = wrapper.find('select')
    await select.setValue('2')
    await flushPromises()
    expect(wrapper.text()).toContain('/api/notice')

    const syncBtn = wrapper.findAll('button').find(b => b.text() === '立即同步')
    await syncBtn!.trigger('click')
    await flushPromises()
    expect(upstreamApi.syncChannelAnnouncements).toHaveBeenCalledWith(2)
    wrapper.unmount()
  })
})

describe('ApiKeysPanel New API tokens & pool import', () => {
  it('toggles token status and imports a New API token into the account pool', async () => {
    vi.mocked(upstreamApi.listChannels).mockResolvedValue({
      items: [newAPIChannel],
      total: 1,
      page: 1,
      page_size: 100,
      pages: 1,
    })
    vi.mocked(upstreamApi.listUpstreamAPIKeyGroups).mockResolvedValue({
      items: [{ id: 1, name: 'vip', description: 'VIP', ratio: 0.8 }],
    })
    vi.mocked(upstreamApi.listUpstreamAPIKeys).mockResolvedValue({
      items: [
        {
          id: 10,
          name: 'prod-token',
          key_masked: 'sk-abcd...5678',
          status: 'active',
          group_id: null,
          group_name: 'vip',
          quota: 10,
          quota_used: 2,
          remain_quota: 8,
          unlimited_quota: false,
          ip_whitelist: [],
          ip_blacklist: [],
          rate_limit_5h: 0,
          rate_limit_1d: 0,
          rate_limit_7d: 0,
          usage_5h: 0,
          usage_1d: 0,
          usage_7d: 0,
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    vi.mocked(upstreamApi.updateUpstreamAPIKey).mockResolvedValue({
      id: 10,
      name: 'prod-token',
      status: 'disabled',
      group_id: null,
      quota: 10,
      quota_used: 2,
      ip_whitelist: [],
      ip_blacklist: [],
      rate_limit_5h: 0,
      rate_limit_1d: 0,
      rate_limit_7d: 0,
      usage_5h: 0,
      usage_1d: 0,
      usage_7d: 0,
    })
    vi.mocked(upstreamApi.revealUpstreamAPIKey).mockResolvedValue({ key: 'sk-demo1234' })
    vi.mocked(accountsAPI.create).mockResolvedValue({ id: 501, name: 'Star NewAPI - prod-token' } as never)

    const wrapper = mount(ApiKeysPanel, { global: { plugins: [router], stubs } })
    await flushPromises()

    expect(wrapper.text()).toContain('sk-abcd...5678')
    expect(wrapper.text()).toContain('$8.00')

    // Quick toggle active -> disabled
    await wrapper.find('[data-test="toggle-key-status"]').trigger('click')
    await flushPromises()
    expect(upstreamApi.updateUpstreamAPIKey).toHaveBeenCalledWith(2, 10, { status: 'disabled' })

    // One-click import into account pool
    await wrapper.find('[data-test="import-key-btn"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-test="confirm-import-key"]').trigger('click')
    await flushPromises()

    expect(upstreamApi.revealUpstreamAPIKey).toHaveBeenCalledWith(2, 10)
    expect(accountsAPI.create).toHaveBeenCalledWith(
      expect.objectContaining({
        name: 'Star NewAPI - prod-token',
        platform: 'openai',
        type: 'apikey',
        credentials: {
          api_key: 'sk-demo1234',
          base_url: 'https://newapi.example.com',
          pool_mode: true,
          pool_mode_retry_count: 3,
        },
        upstream_billing_probe_enabled: true,
        upstream_billing_rate_sync_enabled: true,
        extra: {
          upstream_balance_alert: expect.objectContaining({
            enabled: true,
            threshold: 10,
            cooldown_minutes: 60,
            notify_email: true,
            notify_bark: true,
            auto_pause_enabled: false,
            auto_resume_enabled: false,
          }),
        },
      })
    )
    const createArg = vi.mocked(accountsAPI.create).mock.calls[0]?.[0]
    expect(createArg?.extra?.upstream_rate_guard).toBeUndefined()
    wrapper.unmount()
  })

  it('keeps 0-quota finite New API key finite, omits remain_quota on rename-only save, and discards cancelled import', async () => {
    vi.mocked(upstreamApi.listChannels).mockResolvedValue({
      items: [newAPIChannel],
      total: 1,
      page: 1,
      page_size: 100,
      pages: 1,
    })
    vi.mocked(upstreamApi.listUpstreamAPIKeyGroups).mockResolvedValue({
      items: [{ id: 1, name: 'vip', description: 'VIP', ratio: 0.8 }],
    })
    vi.mocked(upstreamApi.listUpstreamAPIKeys).mockResolvedValue({
      items: [
        {
          id: 21,
          name: 'zero-finite-key',
          key_masked: 'sk-zero...0000',
          status: 'disabled',
          group_id: null,
          group_name: 'vip',
          quota: 0,
          quota_used: 0,
          remain_quota: 0,
          unlimited_quota: false,
          ip_whitelist: [],
          ip_blacklist: [],
          rate_limit_5h: 0,
          rate_limit_1d: 0,
          rate_limit_7d: 0,
          usage_5h: 0,
          usage_1d: 0,
          usage_7d: 0,
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    vi.mocked(upstreamApi.updateUpstreamAPIKey).mockResolvedValue({
      id: 21,
      name: 'zero-finite-renamed',
      status: 'disabled',
      group_id: null,
      quota: 0,
      quota_used: 0,
      remain_quota: 0,
      unlimited_quota: false,
      ip_whitelist: [],
      ip_blacklist: [],
      rate_limit_5h: 0,
      rate_limit_1d: 0,
      rate_limit_7d: 0,
      usage_5h: 0,
      usage_1d: 0,
      usage_7d: 0,
    })

    let resolveReveal!: (value: { key: string }) => void
    vi.mocked(upstreamApi.revealUpstreamAPIKey).mockImplementation(
      () => new Promise(resolve => { resolveReveal = resolve })
    )

    const wrapper = mount(ApiKeysPanel, { global: { plugins: [router], stubs } })
    await flushPromises()

    // Finite zero-quota New API key must NOT display as unlimited
    expect(wrapper.text()).toContain('$0.00 / $0.00')

    // Edit name only: must NOT send remain_quota or unlimited_quota
    const editBtn = wrapper.findAll('button').find(b => b.text() === '编辑')
    expect(editBtn).toBeTruthy()
    await editBtn!.trigger('click')
    await flushPromises()
    const dialog = wrapper.find('[data-test="dialog"]')
    const nameInput = dialog.find('input')
    await nameInput.setValue('zero-finite-renamed')
    const saveBtn = dialog.findAll('button').find(b => b.text() === '保存')
    await saveBtn!.trigger('click')
    await flushPromises()

    expect(upstreamApi.updateUpstreamAPIKey).toHaveBeenCalledTimes(1)
    const [callChannelID, callKeyID, callPayload] = vi.mocked(upstreamApi.updateUpstreamAPIKey).mock.calls[0]
    expect(callChannelID).toBe(2)
    expect(callKeyID).toBe(21)
    expect(callPayload).not.toHaveProperty('remain_quota')
    expect(callPayload).not.toHaveProperty('unlimited_quota')

    // Start import, cancel before reveal resolves -> accountsAPI.create must NOT run
    await wrapper.find('[data-test="import-key-btn"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-test="confirm-import-key"]').trigger('click')
    const cancelBtn = wrapper.find('[data-test="dialog"]').findAll('button').find(b => b.text() === '取消')
    expect(cancelBtn).toBeTruthy()
    await cancelBtn!.trigger('click')
    resolveReveal({ key: 'sk-cancelled-reveal' })
    await flushPromises()

    expect(accountsAPI.create).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('allows manually opting out of pool mode, probe, rate sync, and balance alert during one-click import', async () => {
    vi.mocked(upstreamApi.listChannels).mockResolvedValue({
      items: [newAPIChannel],
      total: 1,
      page: 1,
      page_size: 100,
      pages: 1,
    })
    vi.mocked(upstreamApi.listUpstreamAPIKeyGroups).mockResolvedValue({
      items: [{ id: 1, name: 'vip', description: 'VIP', ratio: 0.8 }],
    })
    vi.mocked(upstreamApi.listUpstreamAPIKeys).mockResolvedValue({
      items: [
        {
          id: 22,
          name: 'optout-key',
          key_masked: 'sk-opt...2222',
          status: 'active',
          group_id: null,
          group_name: 'vip',
          quota: 10,
          quota_used: 0,
          remain_quota: 10,
          unlimited_quota: false,
          ip_whitelist: [],
          ip_blacklist: [],
          rate_limit_5h: 0,
          rate_limit_1d: 0,
          rate_limit_7d: 0,
          usage_5h: 0,
          usage_1d: 0,
          usage_7d: 0,
        },
      ],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    vi.mocked(upstreamApi.revealUpstreamAPIKey).mockResolvedValue({ key: 'local-test-val' })
    vi.mocked(accountsAPI.create).mockResolvedValue({ id: 502, name: 'Star NewAPI - optout-key' } as never)

    const wrapper = mount(ApiKeysPanel, { global: { plugins: [router], stubs } })
    await flushPromises()

    await wrapper.find('[data-test="import-key-btn"]').trigger('click')
    await flushPromises()

    await wrapper.find('[data-test="import-pool-mode-switch"]').trigger('click')
    await wrapper.find('[data-test="import-probe-switch"]').trigger('click')
    await wrapper.find('[data-test="import-balance-alert-switch"]').trigger('click')
    await flushPromises()

    // Turning probe off automatically unchecks rate sync
    const rateSyncEl = wrapper.find('[data-test="import-rate-sync-switch"]')
    expect(
      rateSyncEl.attributes('aria-checked') === 'false' ||
        (rateSyncEl.element as HTMLInputElement).checked === false
    ).toBe(true)

    await wrapper.find('[data-test="confirm-import-key"]').trigger('click')
    await flushPromises()

    expect(accountsAPI.create).toHaveBeenCalledWith(
      expect.objectContaining({
        credentials: {
          api_key: 'local-test-val',
          base_url: 'https://newapi.example.com',
          pool_mode: false,
        },
        upstream_billing_probe_enabled: false,
        upstream_billing_rate_sync_enabled: false,
        extra: {
          upstream_balance_alert: expect.objectContaining({
            enabled: false,
            auto_pause_enabled: false,
          }),
        },
      })
    )
    wrapper.unmount()
  })
})

describe('BillingPanel New API vs Sub2API adaptation', () => {
  it('hides Sub2API recharge/subscription tabs for New API and supports redeem only', async () => {
    vi.mocked(upstreamApi.listChannels).mockResolvedValue({
      items: [newAPIChannel, sub2APIChannel],
      total: 2,
      page: 1,
      page_size: 100,
      pages: 1,
    })
    vi.mocked(upstreamApi.redeemOnChannel).mockResolvedValue({
      message: '兑换成功',
      type: 'balance',
      value: 5,
      new_balance: 15,
    })

    const wrapper = mount(BillingPanel, { global: { plugins: [router], stubs } })
    await flushPromises()

    expect(wrapper.find('[data-test="billing-tab-redeem"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="billing-tab-recharge"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="billing-tab-subscription"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="newapi-billing-hint"]').exists()).toBe(true)
    expect(upstreamApi.channelRechargeInfo).not.toHaveBeenCalled()
    expect(upstreamApi.channelSubscriptionInfo).not.toHaveBeenCalled()

    await wrapper.find('input').setValue('NEWAPI-CODE-1')
    await wrapper.find('[role="switch"]').trigger('click')
    await flushPromises()
    const redeemBtn = wrapper.findAll('button').find(b => b.text() === '立即兑换')
    await redeemBtn!.trigger('click')
    await flushPromises()

    expect(upstreamApi.redeemOnChannel).toHaveBeenCalledWith(2, { code: 'NEWAPI-CODE-1', confirm: true })
    expect(wrapper.text()).toContain('$15.00')
    wrapper.unmount()
  })

  it('keeps recharge and subscription tabs for Sub2API channels', async () => {
    vi.mocked(upstreamApi.listChannels).mockResolvedValue({
      items: [sub2APIChannel],
      total: 1,
      page: 1,
      page_size: 100,
      pages: 1,
    })
    vi.mocked(upstreamApi.channelRechargeInfo).mockResolvedValue({
      min_amount: 10,
      max_amount: 500,
      methods: [{ type: 'alipay', name: '支付宝', min_amount: 10, max_amount: 500 }],
      alipay_force_qrcode: false,
    })

    const wrapper = mount(BillingPanel, { global: { plugins: [router], stubs } })
    await flushPromises()

    expect(wrapper.find('[data-test="billing-tab-recharge"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="billing-tab-redeem"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="billing-tab-subscription"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="newapi-billing-hint"]').exists()).toBe(false)
    expect(upstreamApi.channelRechargeInfo).toHaveBeenCalledWith(1)
    wrapper.unmount()
  })
})
