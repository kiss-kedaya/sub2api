import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import type { AdminUser } from '@/types'
import UserBalanceHistoryModal from '../UserBalanceHistoryModal.vue'

const mocks = vi.hoisted(() => ({ getUserBalanceHistory: vi.fn() }))
vi.mock('@/api/admin', () => ({ adminAPI: { users: mocks } }))
vi.mock('@/utils/format', () => ({ formatDateTime: () => 'date' }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
enableAutoUnmount(afterEach)
beforeEach(() => { vi.clearAllMocks(); vi.spyOn(console, 'error').mockImplementation(() => {}) })
afterEach(() => vi.restoreAllMocks())
function result(id: number) {
  return { items: [{ id, type: 'admin_balance', value: id, notes: `History ${id}` }], total: 1, total_recharged: id }
}
function cryptoResult() {
  return { items: [{ id: 5, code: 'crypto-abc123', type: 'payment_balance', value: 6700, notes: '' }], total: 1, total_recharged: 6700 }
}
function deferred() {
  let resolve!: (value: ReturnType<typeof result>) => void
  let reject!: (reason: unknown) => void
  const promise = new Promise<ReturnType<typeof result>>((res, rej) => { resolve = res; reject = rej })
  return { promise, resolve, reject }
}
async function openDialog() {
  const wrapper = mount(UserBalanceHistoryModal, {
    props: { show: false, user: { id: 1, email: 'one@example.com', balance: 1 } as AdminUser },
    global: { stubs: { BaseDialog: { props: ['show'], template: '<div v-if="show"><slot /></div>' }, Icon: true, Select: true } }
  })
  await wrapper.setProps({ show: true })
  return wrapper
}

describe('UserBalanceHistoryModal request ordering', () => {
  it('labels deterministic chain deposit balance entries instead of unknown', async () => {
    mocks.getUserBalanceHistory.mockResolvedValueOnce(cryptoResult())
    const wrapper = await openDialog()
    await flushPromises()
    expect(wrapper.text()).toContain('redeem.balanceAddedCrypto')
    expect(wrapper.text()).not.toContain('common.unknown')
    expect(wrapper.text()).toContain('+$6700.00')
  })

  it('clears the previous user history when switching users without closing, even if the new request fails', async () => {
    mocks.getUserBalanceHistory.mockResolvedValueOnce(result(10)).mockRejectedValueOnce(new Error('Current failure'))
    const wrapper = await openDialog()
    await flushPromises()
    expect(wrapper.text()).toContain('History 10')
    await wrapper.setProps({ user: { id: 2, email: 'two@example.com', balance: 2 } as AdminUser })
    await flushPromises()
    expect(mocks.getUserBalanceHistory).toHaveBeenLastCalledWith(2, 1, 15, undefined)
    expect(wrapper.text()).not.toContain('History 10')
    expect(wrapper.text()).not.toContain('$10.00')
  })

  it('keeps the new user history when an old response finishes later', async () => {
    const old = deferred()
    mocks.getUserBalanceHistory.mockReturnValueOnce(old.promise).mockResolvedValueOnce(result(20))
    const wrapper = await openDialog()
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true, user: { id: 2, email: 'two@example.com', balance: 2 } as AdminUser })
    await flushPromises()
    old.resolve(result(10))
    await flushPromises()
    expect(wrapper.text()).toContain('History 20')
    expect(wrapper.text()).not.toContain('History 10')
    expect(wrapper.text()).toContain('$20.00')
  })

  it('does not end the current filter loading state when an old request finishes', async () => {
    const old = deferred()
    const current = deferred()
    mocks.getUserBalanceHistory.mockReturnValueOnce(old.promise).mockReturnValueOnce(current.promise)
    const wrapper = await openDialog()
    wrapper.findComponent({ name: 'Select' }).vm.$emit('change', 'balance')
    await flushPromises()
    old.resolve(result(10))
    await flushPromises()
    expect(wrapper.find('.animate-spin').exists()).toBe(true)
    expect(wrapper.text()).not.toContain('History 10')
    current.resolve(result(20))
    await flushPromises()
    expect(wrapper.find('.animate-spin').exists()).toBe(false)
    expect(wrapper.text()).toContain('History 20')
  })

  it.each(['close', 'unmount'])('ignores failures after %s', async (action) => {
    const pending = deferred()
    mocks.getUserBalanceHistory.mockReturnValueOnce(pending.promise)
    const wrapper = await openDialog()
    if (action === 'close') await wrapper.setProps({ show: false })
    else wrapper.unmount()
    pending.reject(new Error('Stale error'))
    await flushPromises()
    expect(console.error).not.toHaveBeenCalled()
  })

  it('still reports current failures and ends loading', async () => {
    const error = new Error('Current error')
    mocks.getUserBalanceHistory.mockRejectedValueOnce(error)
    const wrapper = await openDialog()
    await flushPromises()
    expect(console.error).toHaveBeenCalledWith('Failed to load balance history:', error)
    expect(wrapper.find('.animate-spin').exists()).toBe(false)
  })
})

describe('UserBalanceHistoryModal chain claw-back ledger rows', () => {
  it('labels a crypto_revoke row as a negative chain claw-back and exposes its audit source', async () => {
    mocks.getUserBalanceHistory.mockResolvedValueOnce({
      total: 1,
      total_recharged: 0,
      items: [{
        id: 7, code: '****', type: 'crypto_revoke', value: -6.7, status: 'used',
        used_at: '2026-11-22T10:05:00Z', created_at: '2026-11-22T10:05:00Z',
        notes: '链上充值未最终确认已回滚',
        source_ref: 'crypto_deposit:12:bsc:0xabc:1'
      }]
    })
    const wrapper = await openDialog()
    await flushPromises()

    const text = wrapper.text()
    expect(text).toContain('redeem.balanceRevokedCrypto')
    // Negative amounts read as -$6.70, never $-6.70.
    expect(text).toContain('-$6.70')
    expect(text).not.toContain('$-6.70')
    expect(text).toContain('链上充值未最终确认已回滚')
    expect(text).toContain('crypto_deposit:12:bsc:0xabc:1')
    expect(text).not.toContain('****')
  })

  it('displays net total_recharged and refunded deduction badge when refunded_amount > 0', async () => {
    mocks.getUserBalanceHistory.mockResolvedValueOnce({
      total: 1,
      total_recharged: 60,
      refunded_amount: 40,
      items: [{ id: 9, code: 'pay-9', type: 'payment_balance', value: 100, notes: '' }]
    })
    const wrapper = await openDialog()
    await flushPromises()

    expect(wrapper.text()).toContain('$60.00')
    expect(wrapper.find('[data-testid="balance-history-refunded-badge"]').exists()).toBe(true)
  })
})
