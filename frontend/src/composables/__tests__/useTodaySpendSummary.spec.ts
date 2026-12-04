import { beforeEach, describe, expect, it, vi } from 'vitest'
import { resetTodaySpendCache, useTodaySpendSummary } from '../useTodaySpendSummary'

const { getDashboardStatsMock } = vi.hoisted(() => ({
  getDashboardStatsMock: vi.fn(),
}))

vi.mock('@/api/usage', () => ({
  usageAPI: {
    getDashboardStats: (...args: unknown[]) => getDashboardStatsMock(...args),
  },
}))

describe('useTodaySpendSummary', () => {
  beforeEach(() => {
    resetTodaySpendCache()
    getDashboardStatsMock.mockReset()
  })

  it('clears previous account spend immediately on account switch and ignores stale settlement', async () => {
    let resolveA!: (v: { today_actual_cost: number }) => void
    let rejectB!: (err: Error) => void

    getDashboardStatsMock
      .mockImplementationOnce(() => new Promise((r) => { resolveA = r }))
      .mockImplementationOnce(() => new Promise((_, rej) => { rejectB = rej }))

    const { todayCost, todayCostUserId, refreshTodaySpend } = useTodaySpendSummary()

    const pA = refreshTodaySpend(1)
    resolveA({ today_actual_cost: 9.5 })
    await pA
    expect(todayCost.value).toBe(9.5)
    expect(todayCostUserId.value).toBe(1)

    // Switch to account 2: previous account value must clear immediately before settlement
    const pB = refreshTodaySpend(2, true)
    expect(todayCost.value).toBeNull()
    expect(todayCostUserId.value).toBeNull()

    rejectB(new Error('network fail'))
    expect(await pB).toBeNull()
    expect(todayCost.value).toBeNull()
    expect(todayCostUserId.value).toBeNull()
  })

  it('does not let a late-settling older account request clear the newer account inflight promise', async () => {
    let rejectA!: (err: Error) => void
    let resolveB!: (v: { today_actual_cost: number }) => void

    getDashboardStatsMock
      .mockImplementationOnce(() => new Promise((_, rej) => { rejectA = rej }))
      .mockImplementationOnce(() => new Promise((r) => { resolveB = r }))

    const { todayCost, todayCostUserId, refreshTodaySpend } = useTodaySpendSummary()

    const pA = refreshTodaySpend(1)
    const pB1 = refreshTodaySpend(2)
    rejectA(new Error('stale A failed'))
    expect(await pA).toBeNull()

    // Concurrent call for B must still deduplicate onto pB1 (not fire a 3rd API call)
    const pB2 = refreshTodaySpend(2)
    expect(getDashboardStatsMock).toHaveBeenCalledTimes(2)

    resolveB({ today_actual_cost: 1.25 })
    expect(await pB1).toBe(1.25)
    expect(await pB2).toBe(1.25)
    expect(todayCost.value).toBe(1.25)
    expect(todayCostUserId.value).toBe(2)
  })
})
