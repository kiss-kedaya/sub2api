import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent } from 'vue'

import AccountsView from '../AccountsView.vue'
import { getViewCache, setViewCache } from '@/utils/viewCache'

const {
  listAccounts,
  listWithEtag,
  getUpstreamBillingRatesWithEtag,
  deleteAccount,
  setSchedulable,
  probeUpstreamBilling,
  getBatchTodayStats,
  getUpstreamBillingProbeSettings,
  getAllProxies,
  getAllGroups,
  confirmMock
} = vi.hoisted(() => ({
  listAccounts: vi.fn(),
  listWithEtag: vi.fn(),
  getUpstreamBillingRatesWithEtag: vi.fn(),
  deleteAccount: vi.fn(),
  setSchedulable: vi.fn(),
  probeUpstreamBilling: vi.fn(),
  getBatchTodayStats: vi.fn(),
  getUpstreamBillingProbeSettings: vi.fn(),
  getAllProxies: vi.fn(),
  getAllGroups: vi.fn(),
  confirmMock: vi.fn()
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      list: listAccounts,
      listWithEtag,
      getUpstreamBillingRatesWithEtag,
      getBatchTodayStats,
      getUpstreamBillingProbeSettings,
      delete: deleteAccount,
      setSchedulable,
      probeUpstreamBilling,
      getById: vi.fn(),
      batchClearError: vi.fn(),
      batchRefresh: vi.fn()
    },
    proxies: { getAll: getAllProxies },
    groups: { getAll: getAllGroups }
  }
}))

vi.mock('@/composables/useConfirmation', () => ({
  confirm: confirmMock
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showError: vi.fn(), showWarning: vi.fn(), showSuccess: vi.fn(), showInfo: vi.fn() })
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({ token: 'test-token', isSimpleMode: false })
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

const DataTableStub = defineComponent({
  props: { data: { type: Array, default: () => [] } },
  template: `
    <div>
      <div v-for="row in data" :key="row.id" data-test="account-row">
        <span data-test="account-name">{{ row.name }}</span>
        <slot name="cell-schedulable" :row="row" />
      </div>
    </div>
  `
})

const SwitchStub = defineComponent({
  props: { modelValue: Boolean },
  emits: ['update:modelValue'],
  template: `<button data-test="sched-switch" @click="$emit('update:modelValue', !modelValue)">{{ modelValue ? 'on' : 'off' }}</button>`
})

const ConfirmDialogStub = defineComponent({
  name: 'ConfirmDialog',
  props: { show: Boolean, title: { type: String, default: '' } },
  emits: ['confirm', 'cancel'],
  template: '<div />'
})

function mountView() {
  return mount(AccountsView, {
    attachTo: document.body,
    global: {
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        TablePageLayout: { template: '<div><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>' },
        DataTable: DataTableStub,
        USwitch: SwitchStub,
        Switch: SwitchStub,
        ConfirmDialog: ConfirmDialogStub,
        AccountTableActions: true,
        AccountTableFilters: true,
        AccountBulkActionsBar: true,
        Pagination: true,
        AccountActionMenu: true,
        ImportDataModal: true,
        ReAuthAccountModal: true,
        AccountTestModal: true,
        AccountBatchTestModal: true,
        AccountStatsModal: true,
        AccountDetailSlideover: true,
        ScheduledTestsPanel: true,
        SyncFromCrsModal: true,
        TempUnschedStatusModal: true,
        ErrorPassthroughRulesModal: true,
        TLSFingerprintProfilesModal: true,
        CreateAccountModal: true,
        EditAccountModal: true,
        BulkEditAccountModal: true,
        SchedulableTimerControl: true,
        HelpTooltip: true,
        Icon: true,
        Teleport: true
      }
    }
  })
}

const row = {
  id: 42,
  name: 'upstream relay',
  platform: 'openai',
  type: 'apikey',
  status: 'active',
  schedulable: true,
  concurrency: 2,
  priority: 1,
  group_ids: [],
  extra: {},
  credentials: {},
  updated_at: '2026-12-05T00:00:00Z'
}

function deferred<T>() {
  let resolve: (value: T) => void = () => {}
  const promise = new Promise<T>(r => { resolve = r })
  return { promise, resolve }
}

async function startPendingAutoRefresh() {
  const pending = deferred<unknown>()
  listWithEtag.mockReset().mockReturnValueOnce(pending.promise)
    .mockResolvedValue({ notModified: true, etag: 'later', data: null })
  await vi.advanceTimersByTimeAsync(6000)
  await flushPromises()
  expect(listWithEtag).toHaveBeenCalledTimes(1)
  return pending
}

describe('admin AccountsView stale auto-refresh responses', () => {
  beforeEach(() => {
    localStorage.clear()
    vi.useFakeTimers()
    vi.spyOn(document, 'hidden', 'get').mockReturnValue(false)
    localStorage.setItem('account-auto-refresh', JSON.stringify({ enabled: true, interval_seconds: 5 }))
    listAccounts.mockReset().mockResolvedValue({ items: [row], total: 1, page: 1, page_size: 20, pages: 1 })
    listWithEtag.mockReset().mockResolvedValue({ notModified: true, etag: 'etag', data: null })
    getUpstreamBillingRatesWithEtag.mockReset().mockResolvedValue({ notModified: true, etag: 'rate-etag', data: null })
    deleteAccount.mockReset().mockResolvedValue({ message: 'ok' })
    setSchedulable.mockReset()
    getBatchTodayStats.mockReset().mockResolvedValue({ stats: {} })
    getUpstreamBillingProbeSettings.mockReset().mockResolvedValue({ enabled: false })
    getAllProxies.mockReset().mockResolvedValue([])
    getAllGroups.mockReset().mockResolvedValue([])
    confirmMock.mockReset().mockResolvedValue(true)
  })

  afterEach(() => {
    vi.useRealTimers()
    vi.restoreAllMocks()
  })

  // #878: a refresh snapshot taken before the delete must not bring the row back.
  it('does not resurrect a deleted account from an in-flight auto-refresh', async () => {
    const wrapper = mountView()
    await flushPromises()
    expect(wrapper.findAll('[data-test="account-row"]')).toHaveLength(1)

    const pending = await startPendingAutoRefresh()

    listAccounts.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 0 })
    ;(wrapper.vm as unknown as { handleDelete: (a: unknown) => void }).handleDelete(row)
    await flushPromises()
    const deleteDialog = wrapper.findAllComponents(ConfirmDialogStub)
      .find(dialog => dialog.props('title') === 'admin.accounts.deleteAccount')!
    expect(deleteDialog.props('show')).toBe(true)
    deleteDialog.vm.$emit('confirm')
    await flushPromises()
    expect(deleteAccount).toHaveBeenCalledWith(42)
    expect(wrapper.findAll('[data-test="account-row"]')).toHaveLength(0)

    // The stale snapshot (still containing the deleted row) lands afterwards.
    pending.resolve({ notModified: false, etag: 'stale', data: { items: [row], total: 1, page: 1, page_size: 20, pages: 1 } })
    await flushPromises()
    expect(wrapper.findAll('[data-test="account-row"]')).toHaveLength(0)
    wrapper.unmount()
  })

  // #873: a refresh snapshot taken before a manual "off" must not flip the switch back on.
  it('keeps a manual scheduling switch off when a stale auto-refresh lands later', async () => {
    const wrapper = mountView()
    await flushPromises()
    expect(wrapper.get('[data-test="sched-switch"]').text()).toBe('on')

    const pending = await startPendingAutoRefresh()

    setSchedulable.mockResolvedValue({ ...row, schedulable: false, extra: { schedulable_manual_off: { source: 'manual' } } })
    await wrapper.get('[data-test="sched-switch"]').trigger('click')
    await flushPromises()
    expect(setSchedulable).toHaveBeenCalledWith(42, false)
    expect(wrapper.get('[data-test="sched-switch"]').text()).toBe('off')
    expect(wrapper.find('[data-testid="schedulable-manual-off"]').exists()).toBe(true)

    pending.resolve({
      notModified: false,
      etag: 'stale',
      data: { items: [{ ...row, updated_at: '2026-12-04T23:59:00Z' }], total: 1, page: 1, page_size: 20, pages: 1 }
    })
    await flushPromises()
    expect(wrapper.get('[data-test="sched-switch"]').text()).toBe('off')
    expect(wrapper.find('[data-testid="schedulable-manual-off"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('only marks operator-owned pauses as manual', async () => {
    listAccounts.mockResolvedValue({
      items: [
        { ...row, id: 1, schedulable: false, extra: { schedulable_manual_off: { source: 'manual' } } },
        { ...row, id: 2, schedulable: false, extra: {} },
        { ...row, id: 3, schedulable: true, extra: { schedulable_manual_off: { source: 'manual' } } }
      ],
      total: 3,
      page: 1,
      page_size: 20,
      pages: 1
    })
    const wrapper = mountView()
    await flushPromises()
    expect(wrapper.findAll('[data-testid="schedulable-manual-off"]')).toHaveLength(1)
    wrapper.unmount()
  })

  it('preserves newer unrelated extra fields when setSchedulable resolves', async () => {
    const wrapper = mountView()
    await flushPromises()

    let resolveToggle!: (value: unknown) => void
    setSchedulable.mockReturnValue(new Promise((resolve) => {
      resolveToggle = resolve
    }))

    await wrapper.get('[data-test="sched-switch"]').trigger('click')
    await flushPromises()

    // A concurrent upstream billing probe completes before setSchedulable returns.
    probeUpstreamBilling.mockResolvedValue({
      account_id: 42,
      snapshot: { status: 'ok', synced_rate_multiplier: 1.75 }
    })
    await (wrapper.vm as unknown as { handleProbeUpstreamBilling: (a: unknown) => Promise<void> }).handleProbeUpstreamBilling(row)
    await flushPromises()

    // Server response carries an older extra snapshot without the newer probe data.
    resolveToggle({
      ...row,
      schedulable: false,
      extra: { schedulable_manual_off: { source: 'manual', by: 7 } }
    })
    await flushPromises()

    expect(wrapper.find('[data-testid="schedulable-manual-off"]').exists()).toBe(true)
    const rows = wrapper.findComponent(DataTableStub).props('data') as Array<{
      id: number
      extra?: Record<string, unknown>
    }>
    const updatedRow = rows.find(item => item.id === 42)
    expect(updatedRow).toBeDefined()
    expect(updatedRow?.extra?.schedulable_manual_off).toEqual({ source: 'manual', by: 7 })
    expect(updatedRow?.extra?.upstream_billing_probe).toEqual({ status: 'ok', synced_rate_multiplier: 1.75 })
    wrapper.unmount()
  })

  it('shows rate-guard pause badge when paused by upstream rate guard and clears it on manual re-enable', async () => {
    const pausedRow = {
      ...row,
      id: 43,
      name: 'Rate Guarded Key',
      schedulable: false,
      extra: {
        upstream_rate_guard_pause: {
          reason: 'exceeded_selling_price',
          upstream_rate: 1.8,
          threshold: 0.9,
          group_id: 5,
          group_name: 'Standard',
          at: '2026-12-05T08:00:00Z'
        }
      }
    }
    listAccounts.mockResolvedValue({
      items: [pausedRow],
      total: 1,
      page: 1,
      page_size: 20,
      pages: 1
    })
    setSchedulable.mockResolvedValue({
      ...pausedRow,
      schedulable: true,
      extra: {}
    })

    const wrapper = mountView()
    await flushPromises()

    expect(wrapper.find('[data-testid="schedulable-rate-guard-pause"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="schedulable-manual-off"]').exists()).toBe(false)

    await wrapper.get('[data-test="sched-switch"]').trigger('click')
    await flushPromises()

    expect(setSchedulable).toHaveBeenCalledWith(43, true)
    expect(wrapper.find('[data-testid="schedulable-rate-guard-pause"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('invalidates the admin dashboard overview viewCache after deleting an account', async () => {
    setViewCache('admin:dashboard:init', { stats: { total_accounts: 20, normal_accounts: 12, error_accounts: 1 } })
    expect(getViewCache('admin:dashboard:init')).toBeDefined()

    deleteAccount.mockResolvedValue({ message: 'Account deleted successfully' })
    const wrapper = mountView()
    await flushPromises()

    const vm = wrapper.vm as unknown as {
      deletingAcc: unknown
      confirmDelete: () => Promise<void>
    }
    vm.deletingAcc = row
    await vm.confirmDelete()
    await flushPromises()

    expect(deleteAccount).toHaveBeenCalledWith(42)
    expect(getViewCache('admin:dashboard:init')).toBeUndefined()
    wrapper.unmount()
  })

  it('pauses upstream billing clock and polls while document.hidden is true and aborts stale polls on page change', async () => {
    localStorage.setItem('account-auto-refresh', JSON.stringify({ enabled: false, interval_seconds: 30 }))
    let hidden = true
    vi.spyOn(document, 'hidden', 'get').mockImplementation(() => hidden)

    const wrapper = mountView()
    await flushPromises()
    const vm = wrapper.vm as unknown as {
      upstreamBillingNow: number
      handlePageChange: (page: number) => void
    }
    const initialNow = vm.upstreamBillingNow

    // Hidden for 6 minutes: neither the 1m clock tick nor the 5m billing rate poll runs.
    await vi.advanceTimersByTimeAsync(6 * 60_000)
    await flushPromises()
    expect(vm.upstreamBillingNow).toBe(initialNow)
    expect(getUpstreamBillingRatesWithEtag).not.toHaveBeenCalled()

    // Becoming visible updates the clock immediately without triggering a burst.
    hidden = false
    document.dispatchEvent(new Event('visibilitychange'))
    expect(vm.upstreamBillingNow).toBeGreaterThan(initialNow)

    // Start a 5m poll and switch page mid-flight: the previous AbortSignal must abort.
    let capturedSignal: AbortSignal | undefined
    const pendingPoll = deferred<unknown>()
    getUpstreamBillingRatesWithEtag.mockImplementationOnce((_p, _ps, _f, opts?: { signal?: AbortSignal }) => {
      capturedSignal = opts?.signal
      return pendingPoll.promise
    })
    await vi.advanceTimersByTimeAsync(5 * 60_000)
    expect(getUpstreamBillingRatesWithEtag).toHaveBeenCalledTimes(1)
    expect(capturedSignal?.aborted).toBe(false)

    vm.handlePageChange(2)
    expect(capturedSignal?.aborted).toBe(true)

    pendingPoll.resolve({
      notModified: false,
      etag: 'late-etag',
      data: { total: 1, items: [{ account_id: 42, snapshot: { status: 'failed' } }] }
    })
    await flushPromises()
    wrapper.unmount()
  })

  it('reconciles schedulable and pause recovery after manual probe regardless of current sort column', async () => {
    const pausedRow = {
      ...row,
      id: 42,
      schedulable: false,
      extra: {
        upstream_balance_pause: { reason: 'low_balance', threshold: 10, at: '2026-12-15T00:00:00Z' },
        upstream_balance_alert_state: { alerting: true }
      }
    }
    listAccounts.mockResolvedValue({ items: [pausedRow], total: 1, page: 1, page_size: 20, pages: 1 })
    probeUpstreamBilling.mockResolvedValueOnce({
      account_id: 42,
      snapshot: { status: 'ok', last_attempt_at: '2026-12-15T01:00:00Z', next_probe_at: '2026-12-15T01:30:00Z' }
    })
    getUpstreamBillingRatesWithEtag.mockResolvedValueOnce({
      notModified: false,
      etag: '"after-probe"',
      data: {
        total: 1,
        items: [
          {
            account_id: 42,
            schedulable: true,
            snapshot: { status: 'ok', last_attempt_at: '2026-12-15T01:00:00Z', next_probe_at: '2026-12-15T01:30:00Z' },
            balance_alert_state: { alerting: false }
          }
        ]
      }
    })

    const wrapper = mountView()
    await flushPromises()

    await (wrapper.vm as unknown as { handleProbeUpstreamBilling: (a: unknown) => Promise<void> }).handleProbeUpstreamBilling(pausedRow)
    await flushPromises()

    expect(getUpstreamBillingRatesWithEtag).toHaveBeenCalledTimes(1)
    expect(getUpstreamBillingRatesWithEtag.mock.calls[0][3]?.etag).toBeNull()
    const rows = wrapper.findComponent(DataTableStub).props('data') as Array<{
      id: number
      schedulable: boolean
      extra?: Record<string, unknown>
    }>
    const updatedRow = rows.find(item => item.id === 42)
    expect(updatedRow?.schedulable).toBe(true)
    expect(updatedRow?.extra?.upstream_balance_pause).toBeUndefined()
    expect((updatedRow?.extra?.upstream_balance_alert_state as { alerting?: boolean } | undefined)?.alerting).toBe(false)
    wrapper.unmount()
  })
})
