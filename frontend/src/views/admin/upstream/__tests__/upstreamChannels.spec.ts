import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import zhUpstreamChannels from '@/i18n/locales/zh/upstreamChannels'
import ChannelsPanel from '../ChannelsPanel.vue'
import AnnouncementsPanel from '../AnnouncementsPanel.vue'
import ApiKeysPanel from '../ApiKeysPanel.vue'
import BillingPanel from '../BillingPanel.vue'
import { fromLocalDateTimeInput, toLocalDateTimeInput } from '@/composables/useUpstreamChannelsWorkspace'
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
  createI18n: () => ({
    global: {
      t: (key: string, params?: Record<string, unknown>) => lookupZh(key, params),
      te: () => false,
      locale: { value: 'zh' },
      setLocaleMessage: vi.fn(),
    },
  }),
}))

vi.mock('qrcode', () => ({
  default: { toDataURL: vi.fn(async () => 'data:image/png;base64,demo') },
}))

vi.mock('@/components/common/BaseDialog.vue', () => ({
  default: {
    props: ['show', 'title'],
    template: '<div v-if="show" data-test="dialog"><h2>{{ title }}</h2><slot /><slot name="footer" /></div>',
  },
}))

vi.mock('@/components/common/ConfirmDialog.vue', () => ({
  default: {
    props: ['show', 'title', 'message'],
    emits: ['confirm', 'cancel'],
    template: '<div v-if="show" data-test="confirm-dialog"><p>{{ message }}</p><button data-test="confirm-ok" @click="$emit(\'confirm\')">确认</button><button data-test="confirm-cancel" @click="$emit(\'cancel\')">取消</button></div>',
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

vi.mock('@/components/auth/TotpStepUpDialog.vue', () => ({ default: { template: '<div />' } }))

const stepUpMocks = vi.hoisted(() => ({ run: vi.fn(async <T>(fn: () => Promise<T>) => fn()) }))
vi.mock('@/composables/useStepUp', () => ({
  useStepUp: () => ({ run: stepUpMocks.run }),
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
    props: ['label', 'disabled', 'loading', 'href'],
    emits: ['click'],
    template: '<button type="button" :disabled="disabled" @click="$emit(\'click\')">{{ label }}</button>',
  },
  UBadge: { template: '<span class="badge"><slot /></span>' },
  UAlert: {
    props: ['title', 'description', 'role'],
    template: '<div :role="role || \'status\'" class="alert">{{ title }} {{ description }}<slot /><slot name="actions" /></div>',
  },
  USwitch: {
    props: ['modelValue', 'label'],
    emits: ['update:modelValue'],
    template:
      '<input type="checkbox" :aria-label="label" :checked="modelValue" @change="$emit(\'update:modelValue\', $event.target.checked)" />',
  },
  UCheckbox: {
    props: ['modelValue', 'label'],
    emits: ['update:modelValue'],
    template:
      '<label><input type="checkbox" :checked="modelValue" @change="$emit(\'update:modelValue\', $event.target.checked)" />{{ label }}</label>',
  },
  UFormField: {
    props: ['label', 'help'],
    template: '<div class="form-field"><label>{{ label }}</label><slot /></div>',
  },
  UPageCard: { template: '<section class="page-card"><slot /></section>' },
  UCollapsible: { template: '<div class="collapsible"><slot /><slot name="content" /></div>' },
  USkeleton: { template: '<div class="skeleton" />' },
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
  stepUpMocks.run.mockImplementation(async (fn: () => Promise<unknown>) => fn())
})

describe('datetime-local timezone round-trip', () => {
  it('preserves instant across local timezone formatting and parsing', () => {
    const original = '2026-12-21T08:30:00.000Z'
    const localInput = toLocalDateTimeInput(original)
    expect(localInput).toMatch(/^\d{4}-\d{2}-\d{2}T\d{2}:\d{2}$/)
    const roundTripped = fromLocalDateTimeInput(localInput)
    expect(new Date(roundTripped).getTime()).toBe(new Date(original).getTime())
  })
})

describe('ChannelsPanel New API support & modal error containment', () => {
  it('does not wrap listChannels/channelBalance in stepUp, caches row balance, and shows dialog error inside modal', async () => {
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

    const wrapper = mount(ChannelsPanel, { global: { plugins: [router], stubs } })
    await flushPromises()
    expect(stepUpMocks.run).not.toHaveBeenCalled()

    const badges = wrapper.findAll('[data-test="site-kind-badge"]').map(b => b.text())
    expect(badges).toContain('New API')
    expect(badges).toContain('Sub2API')

    const balanceBtn = wrapper.findAll('button').find(b => b.text() === '同步余额')
    await balanceBtn!.trigger('click')
    await flushPromises()
    expect(stepUpMocks.run).not.toHaveBeenCalled()
    expect(wrapper.find('[data-test="channel-row-balance"]').text()).toContain('$12.50')

    // Origin change validation error must render INSIDE the modal
    const editBtn = wrapper.findAll('button').find(b => b.text() === '编辑')
    await editBtn!.trigger('click')
    await flushPromises()
    const dialog = wrapper.find('[data-test="dialog"]')
    const inputs = dialog.findAll('input')
    await inputs[1].setValue('https://other-origin.example.com')
    await flushPromises()
    await dialog.findAll('button').find(b => b.text() === '保存')!.trigger('click')
    await flushPromises()

    expect(dialog.find('[data-test="channel-dialog-error"]').text()).toContain('变更站点地址后必须提供新的凭据')
    expect(upstreamApi.updateChannel).not.toHaveBeenCalled()
    wrapper.unmount()
  })
})

describe('AnnouncementsPanel sync all & search', () => {
  it('syncs all active channels when All Upstreams is selected and wraps sync in stepUp', async () => {
    vi.mocked(upstreamApi.listChannels).mockResolvedValue({
      items: [newAPIChannel, sub2APIChannel],
      total: 2,
      page: 1,
      page_size: 100,
      pages: 1,
    })
    vi.mocked(upstreamApi.listChannelAnnouncements).mockResolvedValue({
      items: [{
        id: 1,
        channel_id: 2,
        channel_name: 'Star NewAPI',
        source_key: 'n1',
        title: 'VIP discount',
        content: 'Line 1\nLine 2\nLine 3\nLine 4',
        notify_mode: 'banner',
        first_seen_at: '2026-12-01T00:00:00Z',
        pushed_at: '2026-12-01T00:01:00Z',
      }],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    vi.mocked(upstreamApi.syncChannelAnnouncements).mockResolvedValue({
      channel_id: 2,
      fetched: 1,
      added: 1,
      updated: 0,
      seeded: 0,
      pushed: 1,
      unread: 1,
    })

    const wrapper = mount(AnnouncementsPanel, { global: { plugins: [router], stubs } })
    await flushPromises()

    expect(wrapper.text()).toContain('横幅公告')
    expect(wrapper.text()).toContain('展开全文')

    await wrapper.find('[data-test="sync-announcements-btn"]').trigger('click')
    await flushPromises()
    expect(upstreamApi.syncChannelAnnouncements).toHaveBeenCalledTimes(2)
    expect(stepUpMocks.run).toHaveBeenCalledTimes(2)
    expect(wrapper.text()).toContain('未读 2')
    wrapper.unmount()
  })
})

describe('ApiKeysPanel reveal copy bar & pool import', () => {
  it('shows copyable truncated reveal bar with countdown and imports a key into account pool', async () => {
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
      items: [{
        id: 10,
        name: 'prod-token',
        key_masked: 'demo-abcd...5678',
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
      }],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    vi.mocked(upstreamApi.revealUpstreamAPIKey).mockResolvedValue({ key: 'demo-val-1234' })
    vi.mocked(accountsAPI.create).mockResolvedValue({ id: 501, name: 'Star NewAPI - prod-token' } as never)

    const wrapper = mount(ApiKeysPanel, { global: { plugins: [router], stubs } })
    await flushPromises()
    expect(stepUpMocks.run).not.toHaveBeenCalled()

    const revealBtn = wrapper.findAll('button').find(b => b.text() === '显示')
    await revealBtn!.trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-test="revealed-key-bar"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="copy-revealed-key-btn"]').exists()).toBe(true)

    await wrapper.find('[data-test="import-key-btn"]').trigger('click')
    await flushPromises()
    await wrapper.find('[data-test="confirm-import-key"]').trigger('click')
    await flushPromises()
    expect(accountsAPI.create).toHaveBeenCalledWith(expect.objectContaining({
      name: 'Star NewAPI - prod-token',
      platform: 'openai',
      type: 'apikey',
    }))
    expect(wrapper.text()).toContain('前往账号管理')
    wrapper.unmount()
  })
})

describe('BillingPanel confirmation & cross-site isolation', () => {
  it('hides redundant single tab for New API, requires summary confirmation dialog before redeem, and clears state on channel switch', async () => {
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
    vi.mocked(upstreamApi.channelRechargeInfo).mockResolvedValue({
      min_amount: 10,
      max_amount: 500,
      methods: [{ type: 'alipay', name: '支付宝', min_amount: 10, max_amount: 500 }],
      alipay_force_qrcode: false,
    })

    const wrapper = mount(BillingPanel, { global: { plugins: [router], stubs } })
    await flushPromises()
    expect(stepUpMocks.run).not.toHaveBeenCalled()

    // Single redundant tab bar hidden for New API
    expect(wrapper.find('[data-test="billing-tab-redeem"]').exists()).toBe(false)
    expect(wrapper.find('[data-test="newapi-billing-hint"]').exists()).toBe(true)

    await wrapper.find('input').setValue('NEWAPI-CODE-1')
    await wrapper.find('[data-test="submit-redeem-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-test="confirm-dialog"]').text()).toContain('newapi.example.com')
    expect(upstreamApi.redeemOnChannel).not.toHaveBeenCalled()

    await wrapper.find('[data-test="confirm-ok"]').trigger('click')
    await flushPromises()
    expect(upstreamApi.redeemOnChannel).toHaveBeenCalledWith(2, { code: 'NEWAPI-CODE-1', confirm: true })
    expect(wrapper.text()).toContain('$15.00')

    // Switch channel to Sub2API: old redeem result MUST disappear immediately
    await wrapper.find('select').setValue('1')
    await flushPromises()
    expect(wrapper.text()).not.toContain('$15.00')
    expect(wrapper.find('[data-test="billing-tab-recharge"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="billing-tab-subscription"]').exists()).toBe(true)
    wrapper.unmount()
  })
})
