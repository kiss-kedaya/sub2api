import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import {
  fetchUserDashboardStats,
  resetTodaySpendCache,
  syncTodaySpendFromStats,
  useTodaySpendSummary,
} from '../useTodaySpendSummary'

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

  afterEach(() => {
    vi.useRealTimers()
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

  it('refreshes after the 5s reuse window and forwards fresh=true when requested', async () => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-12-06T12:00:00Z'))

    getDashboardStatsMock
      .mockResolvedValueOnce({ today_actual_cost: 1.82 })
      .mockResolvedValueOnce({ today_actual_cost: 1.86 })
      .mockResolvedValueOnce({ today_actual_cost: 2.1 })

    const { todayCost, refreshTodaySpend } = useTodaySpendSummary()

    expect(await refreshTodaySpend(7)).toBe(1.82)
    expect(getDashboardStatsMock).toHaveBeenCalledTimes(1)
    expect(getDashboardStatsMock).toHaveBeenNthCalledWith(1)

    // Inside 5s window: reused without firing a request.
    vi.advanceTimersByTime(3_000)
    expect(await refreshTodaySpend(7)).toBe(1.82)
    expect(getDashboardStatsMock).toHaveBeenCalledTimes(1)

    // Forced fresh refresh inside 5s window: bypasses client TTL and passes { fresh: true }.
    expect(await refreshTodaySpend(7, { force: true, fresh: true })).toBe(1.86)
    expect(todayCost.value).toBe(1.86)
    expect(getDashboardStatsMock).toHaveBeenCalledTimes(2)
    expect(getDashboardStatsMock).toHaveBeenNthCalledWith(2, { fresh: true })

    // Past 5s window: non-forced call refreshes again.
    vi.advanceTimersByTime(5_100)
    expect(await refreshTodaySpend(7)).toBe(2.1)
    expect(todayCost.value).toBe(2.1)
    expect(getDashboardStatsMock).toHaveBeenCalledTimes(3)
    expect(getDashboardStatsMock).toHaveBeenNthCalledWith(3)
  })

  it('supersedes an inflight non-fresh request when a fresh refresh arrives and ignores stale settlement', async () => {
    let resolveStale!: (v: { today_actual_cost: number }) => void
    let resolveFresh!: (v: { today_actual_cost: number }) => void
    getDashboardStatsMock
      .mockImplementationOnce(() => new Promise((r) => { resolveStale = r }))
      .mockImplementationOnce(() => new Promise((r) => { resolveFresh = r }))

    const { todayCost, refreshTodaySpend } = useTodaySpendSummary()
    const pStale = refreshTodaySpend(7)
    const pFresh = refreshTodaySpend(7, { force: true, fresh: true })

    expect(getDashboardStatsMock).toHaveBeenCalledTimes(2)
    expect(getDashboardStatsMock).toHaveBeenNthCalledWith(1)
    expect(getDashboardStatsMock).toHaveBeenNthCalledWith(2, { fresh: true })

    resolveFresh({ today_actual_cost: 3.45 })
    expect(await pFresh).toBe(3.45)
    expect(todayCost.value).toBe(3.45)

    // Late settlement of older non-fresh request must NOT overwrite newer figure.
    resolveStale({ today_actual_cost: 1.0 })
    expect(await pStale).toBe(3.45)
    expect(todayCost.value).toBe(3.45)
  })

  it('shares inflight fetchUserDashboardStats with refreshTodaySpend and supports syncTodaySpendFromStats', async () => {
    let resolveStats!: (v: { today_actual_cost: number; total_requests: number }) => void
    getDashboardStatsMock.mockImplementationOnce(() => new Promise((r) => { resolveStats = r }))

    const { todayCost, todayCostUserId, refreshTodaySpend } = useTodaySpendSummary()
    const pSidebar = refreshTodaySpend(11, { fresh: true })
    const pDashboard = fetchUserDashboardStats(11)

    // Dashboard coalesces onto sidebar's inflight fresh request -> single HTTP call.
    expect(getDashboardStatsMock).toHaveBeenCalledTimes(1)
    expect(getDashboardStatsMock).toHaveBeenCalledWith({ fresh: true })

    resolveStats({ today_actual_cost: 4.2, total_requests: 9 })
    const [cost, stats] = await Promise.all([pSidebar, pDashboard])
    expect(cost).toBe(4.2)
    expect(stats.total_requests).toBe(9)
    expect(todayCost.value).toBe(4.2)
    expect(todayCostUserId.value).toBe(11)

    expect(syncTodaySpendFromStats(11, { today_actual_cost: 5.5, today_cost: 6.0 })).toBe(5.5)
    expect(todayCost.value).toBe(5.5)
    // Missing userId is a safe no-op.
    expect(syncTodaySpendFromStats(undefined, { today_actual_cost: 99, today_cost: 99 })).toBeNull()
    expect(todayCost.value).toBe(5.5)
  })
})
