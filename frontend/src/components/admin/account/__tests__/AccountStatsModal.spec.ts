import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h, nextTick, ref, watch } from 'vue'
import AccountStatsModal from '../AccountStatsModal.vue'

const { getStats } = vi.hoisted(() => ({ getStats: vi.fn() }))
vi.mock('@/api/admin', () => ({ adminAPI: { accounts: { getStats } } }))
vi.mock('vue-i18n', async (importOriginal) => ({ ...await importOriginal<typeof import('vue-i18n')>(), useI18n: () => ({ t: (key: string) => key }) }))
vi.mock('vue-chartjs', () => ({ Line: { template: '<div />' } }))
enableAutoUnmount(afterEach)
const account = { id: 101, name: 'fixture', status: 'active' } as any
const stats = {
  history: [], models: [], endpoints: [], upstream_endpoints: [],
  summary: { days: 30, actual_days_used: 1, total_cost: 1, total_user_cost: 2,
    total_standard_cost: 3, total_requests: 17, total_tokens: 42,
    avg_daily_cost: 1, avg_daily_user_cost: 2, avg_daily_requests: 17,
    avg_daily_tokens: 42, avg_duration_ms: 50, today: null,
    highest_cost_day: null, highest_request_day: null }
}
const global = { stubs: { BaseDialog: { template: '<div><slot /><slot name="footer" /></div>' },
  ModelDistributionChart: true, EndpointDistributionChart: true } }
beforeEach(() => { getStats.mockReset().mockResolvedValue(stats) })
describe('AccountStatsModal conditional mounting', () => {
  it('receives an empty old-value array on the first immediate multi-source callback', async () => {
    const visible = ref(true)
    const accountId = ref(101)
    const singleCallback = vi.fn()
    const multiCallback = vi.fn()
    const stopSingle = watch(() => visible.value, singleCallback, { immediate: true })
    const stopMulti = watch([() => visible.value, () => accountId.value], multiCallback, { immediate: true })
    try {
      // Single-source documentation does not describe the multi-source first call.
      expect(singleCallback.mock.calls[0][1]).toBeUndefined()
      expect(multiCallback.mock.calls[0][0]).toEqual([true, 101])
      expect(multiCallback.mock.calls[0][1]).toEqual([])
      const [wasVisible, previousAccountId] = multiCallback.mock.calls[0][1]
      expect(wasVisible).toBeUndefined()
      expect(previousAccountId).toBeUndefined()

      accountId.value = 102
      await nextTick()
      expect(multiCallback).toHaveBeenCalledTimes(2)
      expect(multiCallback.mock.calls[1][0]).toEqual([true, 102])
      expect(multiCallback.mock.calls[1][1]).toEqual([true, 101])
    } finally {
      stopSingle()
      stopMulti()
    }
  })
  it('loads on each v-if mount without a watcher error', async () => {
    const visible = ref(false)
    const selected = ref(account)
    const onError = vi.fn()
    const parent = defineComponent({
      setup: () => () => visible.value
        ? h(AccountStatsModal, { show: true, account: selected.value })
        : null,
    })
    const wrapper = mount(parent, { global: { ...global, config: { errorHandler: onError } } })
    await flushPromises()
    expect(getStats).not.toHaveBeenCalled()

    visible.value = true
    await flushPromises()
    expect(getStats).toHaveBeenCalledTimes(1)
    expect(getStats).toHaveBeenLastCalledWith(101, 30)
    expect(wrapper.text()).toContain('17')

    visible.value = false
    await nextTick()
    expect(wrapper.findComponent(AccountStatsModal).exists()).toBe(false)
    selected.value = { ...account, id: 102 }
    getStats.mockResolvedValueOnce({ ...stats, summary: { ...stats.summary, total_requests: 23 } })
    visible.value = true
    await flushPromises()
    expect(getStats).toHaveBeenCalledTimes(2)
    expect(getStats).toHaveBeenLastCalledWith(102, 30)
    expect(wrapper.text()).toContain('23')
    expect(onError).not.toHaveBeenCalled()
  })
  it('loads usage on its first mount already visible', async () => {
    const wrapper = mount(AccountStatsModal, { props: { show: true, account }, global })
    await flushPromises()
    expect(getStats).toHaveBeenCalledTimes(1)
    expect(getStats).toHaveBeenCalledWith(101, 30)
    expect(wrapper.text()).toContain('17')
    expect(wrapper.text()).not.toContain('admin.accounts.stats.noData')
  })
  it('ignores an older account response after switching accounts', async () => {
    let resolveOld!: (value: typeof stats) => void
    getStats.mockImplementationOnce(() => new Promise(resolve => { resolveOld = resolve }))
    const wrapper = mount(AccountStatsModal, { props: { show: true, account }, global })
    await wrapper.setProps({ account: { ...account, id: 102 } }); await flushPromises()
    resolveOld({ ...stats, summary: { ...stats.summary, total_requests: 999 } }); await flushPromises()
    expect(wrapper.text()).toContain('17')
    expect(wrapper.text()).not.toContain('999')
  })
  it('waits while hidden, reloads another account, and loads when reopened', async () => {
    const wrapper = mount(AccountStatsModal, { props: { show: false, account }, global })
    await flushPromises()
    expect(getStats).not.toHaveBeenCalled()
    await wrapper.setProps({ show: true }); await flushPromises()
    expect(getStats).toHaveBeenLastCalledWith(101, 30)
    await wrapper.setProps({ account: { ...account, id: 102 } }); await flushPromises()
    expect(getStats).toHaveBeenLastCalledWith(102, 30)
    await wrapper.setProps({ show: false }); await wrapper.setProps({ show: true }); await flushPromises()
    expect(getStats).toHaveBeenCalledTimes(3)
  })
  it('shows timeout error alert with retry and 7-day fallback instead of empty state on 503 STATS_TIMEOUT', async () => {
    const consoleErrorSpy = vi.spyOn(console, 'error').mockImplementation(() => {})
    try {
      getStats.mockRejectedValueOnce({
        status: 503,
        reason: 'STATS_TIMEOUT',
        message: 'Account usage stats for the last 30 days timed out; retry with a smaller days window'
      })
      const wrapper = mount(AccountStatsModal, {
        props: { show: true, account },
        global: {
          ...global,
          stubs: {
            ...global.stubs,
            UAlert: {
              props: ['title', 'description'],
              template: '<div role="alert">{{ title }} {{ description }}<slot name="actions" /></div>'
            },
            UButton: {
              emits: ['click'],
              template: '<button type="button" @click="$emit(\'click\')"><slot /></button>'
            }
          }
        }
      })
      await flushPromises()
      expect(wrapper.find('[data-testid="account-stats-error"]').exists()).toBe(true)
      expect(wrapper.text()).toContain('admin.accounts.stats.timeoutTitle')
      expect(wrapper.text()).not.toContain('admin.accounts.stats.noData')

      getStats.mockResolvedValueOnce({ ...stats, summary: { ...stats.summary, days: 7, total_requests: 9 } })
      await wrapper.get('[data-testid="account-stats-fallback-7d"]').trigger('click')
      await flushPromises()
      expect(getStats).toHaveBeenLastCalledWith(101, 7)
      expect(wrapper.find('[data-testid="account-stats-error"]').exists()).toBe(false)
      expect(wrapper.text()).toContain('9')
    } finally {
      consoleErrorSpy.mockRestore()
    }
  })
  it('switches days window and discards stale slower response', async () => {
    let resolveSlow!: (value: typeof stats) => void
    getStats
      .mockImplementationOnce(() => new Promise((resolve) => { resolveSlow = resolve }))
      .mockResolvedValueOnce({ ...stats, summary: { ...stats.summary, days: 7, total_requests: 44 } })

    const wrapper = mount(AccountStatsModal, {
      props: { show: true, account },
      global: {
        ...global,
        stubs: {
          ...global.stubs,
          UButton: {
            emits: ['click'],
            template: '<button type="button" @click="$emit(\'click\')"><slot /></button>'
          }
        }
      }
    })
    await nextTick()
    await wrapper.get('[data-testid="account-stats-days-7"]').trigger('click')
    await flushPromises()
    expect(getStats).toHaveBeenLastCalledWith(101, 7)
    expect(wrapper.text()).toContain('44')

    resolveSlow({ ...stats, summary: { ...stats.summary, days: 30, total_requests: 888 } })
    await flushPromises()
    expect(wrapper.text()).toContain('44')
    expect(wrapper.text()).not.toContain('888')
  })
})
