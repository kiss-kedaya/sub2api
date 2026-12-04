import { ref } from 'vue'
import { usageAPI } from '@/api/usage'

const CACHE_TTL_MS = 60_000

const todayCost = ref<number | null>(null)
const todayCostUserId = ref<number | null>(null)
let cachedUserId: number | null = null
let cachedAt = 0
let inflight: Promise<number | null> | null = null

export function resetTodaySpendCache(): void {
  todayCost.value = null
  todayCostUserId.value = null
  cachedUserId = null
  cachedAt = 0
  inflight = null
}

export function useTodaySpendSummary() {
  async function refreshTodaySpend(userId: number | null | undefined, force = false): Promise<number | null> {
    if (!userId || !Number.isFinite(userId)) {
      resetTodaySpendCache()
      return null
    }
    const now = Date.now()
    if (!force && cachedUserId === userId && todayCost.value !== null && now - cachedAt < CACHE_TTL_MS) {
      return todayCost.value
    }
    if (inflight && cachedUserId === userId) {
      return inflight
    }
    if (cachedUserId !== userId) {
      // Clear any previous account's figure immediately so another user never sees stale spend.
      todayCost.value = null
      todayCostUserId.value = null
      cachedAt = 0
      inflight = null
    }
    cachedUserId = userId
    const p: Promise<number | null> = usageAPI
      .getDashboardStats()
      .then((stats) => {
        const val = Number(stats?.today_actual_cost ?? stats?.today_cost ?? 0)
        const normalized = Number.isFinite(val) && val >= 0 ? val : 0
        if (cachedUserId === userId) {
          todayCost.value = normalized
          todayCostUserId.value = userId
          cachedAt = Date.now()
          return normalized
        }
        return null
      })
      .catch(() => (cachedUserId === userId ? todayCost.value : null))
      .finally(() => {
        if (inflight === p) {
          inflight = null
        }
      })
    inflight = p
    return p
  }

  return {
    todayCost,
    todayCostUserId,
    refreshTodaySpend,
  }
}
