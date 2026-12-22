import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import UpstreamMonitorView from '../UpstreamMonitorView.vue'
import * as api from '@/api/admin/upstreamMonitor'
import * as accountsApi from '@/api/admin/accounts'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key, locale: { value: 'zh' } }),
  createI18n: () => ({
    global: {
      t: (key: string) => key,
      te: () => false,
      locale: { value: 'zh' },
      setLocaleMessage: vi.fn(),
    },
  }),
}))

vi.mock('@/components/layout/AppLayout.vue', () => ({ default: { template: '<main><slot /></main>' } }))
vi.mock('@/components/admin/page/AdminPageHeader.vue', () => ({ default: { template: '<header><slot name="actions" /></header>' } }))
vi.mock('@/components/common/HelpTooltip.vue', () => ({ default: { props: ['content'], template: '<span data-test="help-tooltip" :data-content="content"><slot name="trigger" /></span>' } }))
vi.mock('@/components/common/ConfirmDialog.vue', () => ({
  default: {
    props: ['show', 'title', 'message'],
    emits: ['confirm', 'cancel'],
    template: '<div v-if="show" data-test="confirm-dialog"><p>{{ message }}</p><button data-test="confirm-ok" @click="$emit(\'confirm\')">确认</button><button data-test="confirm-cancel" @click="$emit(\'cancel\')">取消</button></div>',
  },
}))
vi.mock('@/components/admin/upstream/UpstreamTrendChart.vue', () => ({
  default: {
    props: ['mode', 'trendPoints', 'historyPoints', 'unit'],
    template: '<div data-test="trend-chart" :data-mode="mode" :data-unit="unit">{{ (mode === "history" ? historyPoints : trendPoints).length }}</div>',
  },
}))
vi.mock('@/components/common/Select.vue', () => ({
  default: {
    name: 'Select',
    props: ['modelValue', 'options', 'ariaLabel'],
    emits: ['update:modelValue'],
    template: '<select :aria-label="ariaLabel" :value="modelValue" @change="$emit(\'update:modelValue\', $event.target.value)"><option v-for="o in options" :key="String(o.value)" :value="o.value">{{ o.label }}</option></select>',
  },
}))
vi.mock('../upstream/ChannelsPanel.vue', () => ({ default: { template: '<div data-test="channels-panel" />' } }))
vi.mock('../upstream/AnnouncementsPanel.vue', () => ({ default: { template: '<div data-test="announcements-panel" />' } }))
vi.mock('../upstream/ApiKeysPanel.vue', () => ({ default: { template: '<div data-test="keys-panel" />' } }))
vi.mock('../upstream/BillingPanel.vue', () => ({ default: { template: '<div data-test="billing-panel" />' } }))

const accountsMocks = vi.hoisted(() => ({
  probeUpstreamBilling: vi.fn(),
  probeUpstreamBillingBatch: vi.fn(),
}))
vi.mock('@/api/admin/accounts', () => ({
  probeUpstreamBilling: accountsMocks.probeUpstreamBilling,
  probeUpstreamBillingBatch: accountsMocks.probeUpstreamBillingBatch,
  default: {
    probeUpstreamBilling: accountsMocks.probeUpstreamBilling,
    probeUpstreamBillingBatch: accountsMocks.probeUpstreamBillingBatch,
  },
}))

vi.mock('@/api/admin/upstreamMonitor', () => ({
  getOverview: vi.fn(),
  listAccounts: vi.fn(),
  getHistory: vi.fn(),
  listRateChanges: vi.fn(),
  sampleNow: vi.fn(),
  getTrend: vi.fn(),
  listAlerts: vi.fn(),
  ackAlert: vi.fn(),
  ackAlertsBatch: vi.fn(),
  probeUnhealthyAccounts: vi.fn(),
  listAlertRules: vi.fn(),
  saveAlertRule: vi.fn(),
  deleteAlertRule: vi.fn(),
  exportMonitorCsv: vi.fn(),
}))

vi.mock('@/api/admin/upstreamChannel', () => ({
  listChannels: vi.fn(async () => ({ items: [], total: 0, page: 1, page_size: 20, pages: 0 })),
  channelBalance: vi.fn(),
}))

const globalStubs = {
  UDropdownMenu: {
    template: '<div data-test="dropdown"><slot /></div>',
  },
  UFormField: {
    props: ['label', 'help'],
    template: '<div class="form-field"><label>{{ label }}</label><slot /></div>',
  },
  USwitch: {
    props: ['modelValue', 'label'],
    emits: ['update:modelValue'],
    template: '<label><input type="checkbox" :checked="modelValue" @change="$emit(\'update:modelValue\', $event.target.checked)" />{{ label }}</label>',
  },
  UAlert: {
    props: ['title', 'description', 'role'],
    template: '<div :role="role || \'status\'" class="alert">{{ title }} {{ description }}</div>',
  },
  USkeleton: { template: '<div class="skeleton" />' },
}

function makeRouter() {
  return createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/', component: { template: '<div />' } }],
  })
}

const account = (overrides: Partial<api.UpstreamMonitorAccount> = {}): api.UpstreamMonitorAccount => ({
  account_id: 7,
  name: 'main-upstream',
  platform: 'anthropic',
  type: 'apikey',
  status: 'active',
  balance: 13.5,
  unlimited: false,
  unit: 'USD',
  balance_status: 'ok',
  balance_read_at: '2026-11-05T04:00:00Z',
  balance_fresh_until: '2026-11-05T05:00:00Z',
  rate: 0.8,
  rate_status: 'ok',
  rate_sync_enabled: false,
  rate_read_at: '2026-11-05T04:00:00Z',
  last_sampled_at: '2026-11-05T04:05:00Z',
  alert_enabled: false,
  ...overrides,
})

const overview = (): api.UpstreamMonitorOverview => ({
  generated_at: '2026-11-05T05:00:00Z',
  total_accounts: 4,
  with_balance: 2,
  healthy: 1,
  stale: 1,
  failed: 1,
  unsupported: 1,
  unknown: 0,
  unique_wallets: 2,
  dedup_mode: 'exact',
  rate_known: 2,
  rate_changes_24h: 1,
  currencies: [{ unit: 'USD', total: 13.5, accounts: 2, unique_wallets: 2, dedup_mode: 'exact' }],
  attention: [
    account({ account_id: 8, name: 'stale-upstream', balance_status: 'stale', balance: 4 }),
    account({ account_id: 9, name: 'failed-upstream', balance_status: 'failed', balance: 2, balance_error: 'HTTP 401' }),
    account({ account_id: 10, name: 'unsupported-upstream', balance_status: 'unsupported', balance: null }),
  ],
  retryable_ids: [8, 9],
  open_alerts_by_kind: { balance_low: 1, rate_jump: 2 },
  last_sample_at: '2026-11-05T04:05:00Z',
  spend: [{ unit: 'USD', today: 1.25, last_7_days: 6.5, last_30_days: 20 }],
  open_alerts: 3,
})

beforeEach(async () => {
  vi.resetAllMocks()
  const { clearViewCache } = await import('@/utils/viewCache')
  clearViewCache()
  vi.mocked(api.getOverview).mockResolvedValue(overview())
  vi.mocked(api.listAccounts).mockResolvedValue({
    items: [account(), account({ account_id: 8, name: 'stale-upstream', balance_status: 'stale', balance: 4 })],
    total: 2,
    page: 1,
    page_size: 20,
    pages: 1,
  })
  vi.mocked(api.listRateChanges).mockResolvedValue({
    items: [{ id: 1, account_id: 7, name: 'main-upstream', old_rate: 1, new_rate: 0.8, change_pct: -20, changed_at: '2026-11-05T03:00:00Z' }],
    total: 1,
    page: 1,
    page_size: 10,
    pages: 1,
  })
  vi.mocked(api.getTrend).mockResolvedValue({
    days: 7,
    points: [
      { day: '2026-11-04', unit: 'USD', spend: 2, balance_close: 15, accounts: 2 },
      { day: '2026-11-05', unit: 'USD', spend: 1.5, balance_close: 13.5, accounts: 2 },
    ],
  })
  vi.mocked(api.listAlerts).mockResolvedValue({
    items: [
      {
        id: 11,
        account_id: 7,
        name: 'main-upstream',
        kind: 'balance_low',
        level: 'warning',
        balance: 4,
        threshold: 5,
        unit: 'USD',
        message: '余额 4 USD 低于阈值 5 USD',
        created_at: '2026-11-05T04:10:00Z',
        acked_at: null,
      },
    ],
    total: 1,
    page: 1,
    page_size: 10,
    pages: 1,
  })
  vi.mocked(api.listAlertRules).mockResolvedValue({ items: [] })
  vi.mocked(api.ackAlert).mockResolvedValue({ id: 11, acked: true })
  vi.mocked(api.ackAlertsBatch).mockResolvedValue({ acked_count: 2 })
  vi.mocked(api.probeUnhealthyAccounts).mockResolvedValue({ probed: 2, succeeded: 2, failed: 0 })
  vi.mocked(api.getHistory).mockResolvedValue({
    account_id: 7,
    days: 7,
    points: [
      { balance: 10, unit: 'USD', sampled_at: '2026-11-04T00:00:00Z' },
      { balance: 13.5, unit: 'USD', sampled_at: '2026-11-05T00:00:00Z' },
    ],
  })
})

describe('UpstreamMonitorView overhaul', () => {
  it('renders 4 KPI cards, excludes unsupported from health denominator and actionable queue, and skips rate-changes on initial mount', async () => {
    const wrapper = mount(UpstreamMonitorView, { global: { plugins: [makeRouter()], stubs: globalStubs } })
    await flushPromises()

    expect(wrapper.find('[data-test="kpi-balance"]').text()).toContain('$13.50')
    expect(wrapper.find('[data-test="kpi-spend"]').text()).toContain('$1.25')
    // Testable accounts = healthy(1) + stale(1) + failed(1) = 3; rate = 33% (unsupported excluded!)
    expect(wrapper.find('[data-test="kpi-health"]').text()).toContain('33%')
    expect(wrapper.find('[data-test="kpi-health"]').text()).toContain('1 / 3')
    expect(wrapper.find('[data-test="kpi-alerts"]').text()).toContain('3')

    const attentionText = wrapper.find('[data-test="attention-workbench"]').text()
    expect(attentionText).toContain('failed-upstream')
    expect(attentionText).toContain('stale-upstream')
    expect(attentionText).not.toContain('unsupported-upstream')

    expect(api.listAlerts).toHaveBeenCalledWith(expect.objectContaining({ days: 90, status: 'open' }), expect.anything())
    expect(api.listRateChanges).not.toHaveBeenCalled()
    expect(wrapper.find('[data-test="trend-chart"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('batch probes unhealthy accounts and batch clears rate jumps with confirmation', async () => {
    const wrapper = mount(UpstreamMonitorView, { global: { plugins: [makeRouter()], stubs: globalStubs } })
    await flushPromises()

    await wrapper.find('[data-test="probe-unhealthy-btn"]').trigger('click')
    await flushPromises()
    expect(api.probeUnhealthyAccounts).toHaveBeenCalledWith({ statuses: ['failed', 'stale', 'unknown'], limit: 20 })

    await wrapper.find('[data-test="clear-rate-jumps-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-test="confirm-dialog"]').exists()).toBe(true)
    await wrapper.find('[data-test="confirm-ok"]').trigger('click')
    await flushPromises()
    expect(api.ackAlertsBatch).toHaveBeenCalledWith({ kind: 'rate_jump' })
    wrapper.unmount()
  })

  it('dismisses an alert and locates an off-page account into the detail slideover', async () => {
    const offPageAccount = account({ account_id: 99, name: 'offpage-node', balance: 55 })
    vi.mocked(api.listAlerts).mockResolvedValue({
      items: [{
        id: 22,
        account_id: 99,
        name: 'offpage-node',
        kind: 'balance_low',
        level: 'warning',
        unit: 'USD',
        message: 'offpage alert',
        created_at: '2026-11-05T04:10:00Z',
        acked_at: null,
      }],
      total: 1,
      page: 1,
      page_size: 10,
      pages: 1,
    })
    vi.mocked(api.listAccounts).mockImplementation(async (q) => {
      if (q.accountId === 99) {
        return { items: [offPageAccount], total: 1, page: 1, page_size: 5, pages: 1 }
      }
      return { items: [account()], total: 1, page: 1, page_size: 20, pages: 1 }
    })

    const wrapper = mount(UpstreamMonitorView, { global: { plugins: [makeRouter()], stubs: globalStubs } })
    await flushPromises()

    await wrapper.find('[data-test="locate-alert-account"]').trigger('click')
    await flushPromises()

    expect(api.listAccounts).toHaveBeenCalledWith(expect.objectContaining({ accountId: 99 }))
    const drawer = document.body.querySelector('[data-test="detail-drawer"]')
    expect(drawer).not.toBeNull()
    expect(document.body.textContent).toContain('offpage-node')
    expect(drawer!.querySelector('[data-test="drawer-tab-rules"]')?.getAttribute('aria-selected')).toBe('true')
    wrapper.unmount()
  })

  it('probes one account without triggering global sampleNow and supports all 6 workspace tabs', async () => {
    vi.mocked(accountsApi.probeUpstreamBilling).mockResolvedValue({ account_id: 7, snapshot: null } as never)
    const wrapper = mount(UpstreamMonitorView, { global: { plugins: [makeRouter()], stubs: globalStubs } })
    await flushPromises()

    // Switch to accounts tab and click single-account probe
    await wrapper.find('[data-test="workspace-tab-accounts"]').trigger('click')
    await flushPromises()
    await wrapper.findAll('button[aria-label="立即读取"]')[0].trigger('click')
    await flushPromises()

    expect(accountsApi.probeUpstreamBilling).toHaveBeenCalledWith(7)
    expect(api.sampleNow).not.toHaveBeenCalled()

    // All 6 workspace tabs render
    for (const tab of ['overview', 'accounts', 'channels', 'announcements', 'keys', 'billing']) {
      expect(wrapper.find(`[data-test="workspace-tab-${tab}"]`).exists()).toBe(true)
    }

    await wrapper.find('[data-test="workspace-tab-channels"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-test="channels-panel"]').exists()).toBe(true)

    await wrapper.find('[data-test="workspace-tab-billing"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-test="billing-panel"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('opens the detail slideover directly on rules tab and saves alert rule', async () => {
    vi.mocked(api.saveAlertRule).mockResolvedValue({
      account_id: 7,
      threshold: 2.7,
      unit: 'USD',
      rate_min_pct: 10,
      usage_min_pct: 20,
      expire_days: 7,
      enabled: false,
      updated_at: '2026-11-05T05:10:00Z',
    })
    const wrapper = mount(UpstreamMonitorView, { global: { plugins: [makeRouter()], stubs: globalStubs } })
    await flushPromises()

    await wrapper.find('[data-test="workspace-tab-accounts"]').trigger('click')
    await flushPromises()
    const alertBtns = wrapper.findAll('button[aria-label="告警设置"]')
    expect(alertBtns.length).toBeGreaterThan(0)
    await alertBtns[0].trigger('click')
    await flushPromises()
    const drawer = document.body.querySelector('[data-test="detail-drawer"]')
    expect(drawer).not.toBeNull()
    expect(drawer!.querySelector('[data-test="drawer-tab-rules"]')?.getAttribute('aria-selected')).toBe('true')
    const saveBtn = Array.from(drawer!.querySelectorAll('button')).find(b => (b.textContent || '').includes('保存规则'))
    expect(saveBtn).toBeTruthy()
    saveBtn!.click()
    await flushPromises()
    expect(api.saveAlertRule).toHaveBeenCalledWith(expect.objectContaining({ account_id: 7, unit: 'USD' }))
    wrapper.unmount()
  })

  it('defaults to site dedup mode, renders collapsed upstream counts, and switches dedup_mode without leaving overview tab (#1368)', async () => {
    try {
      localStorage.removeItem('sub2api:upstream-monitor:dedup-mode')
    } catch {
      // ignore
    }
    vi.mocked(api.getOverview).mockImplementation(async (mode) => {
      if (mode === 'account') {
        return {
          ...overview(),
          total_accounts: 80,
          with_balance: 80,
          unique_wallets: 80,
          unique_sites: 6,
          dedup_mode: 'account',
          currencies: [{ unit: 'USD', total: 42000, accounts: 80, unique_wallets: 80, unique_sites: 6, collapsed_accounts: 0, dedup_mode: 'account' }],
        }
      }
      if (mode === 'wallet') {
        return {
          ...overview(),
          total_accounts: 80,
          with_balance: 80,
          unique_wallets: 67,
          unique_sites: 6,
          dedup_mode: 'wallet',
          currencies: [{ unit: 'USD', total: 35000, accounts: 80, unique_wallets: 67, unique_sites: 6, collapsed_accounts: 13, dedup_mode: 'partial' }],
        }
      }
      return {
        ...overview(),
        total_accounts: 80,
        with_balance: 80,
        unique_wallets: 6,
        unique_sites: 6,
        dedup_mode: 'site',
        currencies: [{ unit: 'USD', total: 2850, accounts: 80, unique_wallets: 6, unique_sites: 6, collapsed_accounts: 74, dedup_mode: 'site' }],
      }
    })

    const wrapper = mount(UpstreamMonitorView, { global: { plugins: [makeRouter()], stubs: globalStubs } })
    await flushPromises()

    expect(api.getOverview).toHaveBeenCalledWith('site')
    expect(api.getTrend).toHaveBeenCalledWith(7, 'site')
    expect(wrapper.find('[data-test="kpi-balance"]').text()).toContain('$2,850.00')
    expect(wrapper.find('[data-test="kpi-balance"]').text()).toContain('6 个上游 · 合并 74 个同源账号（80/80）')

    // Toggle to wallet mode -> stays on overview tab, refetches overview + trend with 'wallet'
    await wrapper.find('[data-test="dedup-mode-wallet"]').trigger('click')
    await flushPromises()
    expect(api.getOverview).toHaveBeenCalledWith('wallet')
    expect(api.getTrend).toHaveBeenCalledWith(7, 'wallet')
    expect(wrapper.find('[data-test="workspace-tab-overview"]').attributes('aria-selected')).toBe('true')
    expect(wrapper.find('[data-test="kpi-balance"]').text()).toContain('$35,000.00')

    // Toggle to account mode -> shows raw sum without switching tabs
    await wrapper.find('[data-test="dedup-mode-account"]').trigger('click')
    await flushPromises()
    expect(api.getOverview).toHaveBeenCalledWith('account')
    expect(api.getTrend).toHaveBeenCalledWith(7, 'account')
    expect(wrapper.find('[data-test="workspace-tab-overview"]').attributes('aria-selected')).toBe('true')
    expect(wrapper.find('[data-test="kpi-balance"]').text()).toContain('$42,000.00')

    wrapper.unmount()
  })
})
