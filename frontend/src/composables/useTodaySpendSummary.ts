import { ref } from 'vue'
import { usageAPI, type UserDashboardStats } from '@/api/usage'

// Align client-side reuse window with authStore's AUTH_REFRESH_MIN_INTERVAL (5s)
// so today's spend updates on the same cadence as balance instead of sticking for 60s.
const CACHE_TTL_MS = 5_000

export interface RefreshTodaySpendOptions {
  force?: boolean
  fresh?: boolean
}

const todayCost = ref<number | null>(null)
const todayCostUserId = ref<number | null>(null)
let cachedUserId: number | null = null
let cachedAt = 0
let requestGen = 0
let inflightStats: Promise<UserDashboardStats> | null = null
let inflightUserId: number | null = null
let inflightFresh = false
let inflightGen = 0

function normalizeTodaySpend(
  stats: Pick<UserDashboardStats, 'today_actual_cost' | 'today_cost'> | null | undefined,
): number {
  const val = Number(stats?.today_actual_cost ?? stats?.today_cost ?? 0)
  return Number.isFinite(val) && val >= 0 ? val : 0
}

export function resetTodaySpendCache(): void {
  requestGen += 1
  todayCost.value = null
  todayCostUserId.value = null
  cachedUserId = null
  cachedAt = 0
  inflightStats = null
  inflightUserId = null
  inflightFresh = false
  inflightGen = 0
}

export function syncTodaySpendFromStats(
  userId: number | null | undefined,
  stats: Pick<UserDashboardStats, 'today_actual_cost' | 'today_cost'> | null | undefined,
): number | null {
  if (!userId || !Number.isFinite(userId) || !stats) {
    return null
  }
  const normalized = normalizeTodaySpend(stats)
  if (cachedUserId !== userId) {
    requestGen += 1
    inflightStats = null
    inflightUserId = null
    inflightFresh = false
    inflightGen = 0
  }
  cachedUserId = userId
  todayCost.value = normalized
  todayCostUserId.value = userId
  cachedAt = Date.now()
  return normalized
}

export function fetchUserDashboardStats(
  userId: number | null | undefined,
  options?: { fresh?: boolean },
): Promise<UserDashboardStats> {
  const needFresh = options?.fresh === true
  const validUserId = userId && Number.isFinite(userId) ? userId : null
  if (validUserId === null) {
    return needFresh ? usageAPI.getDashboardStats({ fresh: true }) : usageAPI.getDashboardStats()
  }
  if (inflightStats && inflightUserId === validUserId && (!needFresh || inflightFresh)) {
    return inflightStats
  }
  if (cachedUserId !== validUserId) {
    // Clear any previous account's figure immediately so another user never sees stale spend.
    todayCost.value = null
    todayCostUserId.value = null
    cachedAt = 0
  }
  cachedUserId = validUserId
  const gen = ++requestGen
  const p = (needFresh ? usageAPI.getDashboardStats({ fresh: true }) : usageAPI.getDashboardStats()).then((stats) => {
    if (gen === requestGen && cachedUserId === validUserId) {
      todayCost.value = normalizeTodaySpend(stats)
      todayCostUserId.value = validUserId
      cachedAt = Date.now()
    }
    return stats
  })
  inflightStats = p
  inflightUserId = validUserId
  inflightFresh = needFresh
  inflightGen = gen
  void p
    .finally(() => {
      if (inflightGen === gen) {
        inflightStats = null
        inflightUserId = null
        inflightFresh = false
      }
    })
    .catch(() => undefined)
  return p
}

export function useTodaySpendSummary() {
  async function refreshTodaySpend(
    userId: number | null | undefined,
    options: boolean | RefreshTodaySpendOptions = false,
  ): Promise<number | null> {
    if (!userId || !Number.isFinite(userId)) {
      resetTodaySpendCache()
      return null
    }
    const force = typeof options === 'boolean' ? options : options.force === true
    const fresh = typeof options === 'boolean' ? false : options.fresh === true
    const now = Date.now()
    if (!force && cachedUserId === userId && todayCost.value !== null && now - cachedAt < CACHE_TTL_MS) {
      return todayCost.value
    }
    return fetchUserDashboardStats(userId, { fresh })
      .then(() => (cachedUserId === userId ? todayCost.value : null))
      .catch(() => (cachedUserId === userId ? todayCost.value : null))
  }

  return {
    todayCost,
    todayCostUserId,
    refreshTodaySpend,
  }
}
