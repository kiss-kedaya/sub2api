import { ref } from 'vue'
import { usageAPI } from '@/api/usage'

const CACHE_TTL_MS = 60_000

const todayCost = ref<number | null>(null)
let cachedUserId: number | null = null
let cachedAt = 0
let inflight: Promise<number | null> | null = null

export function resetTodaySpendCache(): void {
  todayCost.value = null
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
    cachedUserId = userId
    inflight = usageAPI
      .getDashboardStats()
      .then((stats) => {
        const val = Number(stats?.today_actual_cost ?? stats?.today_cost ?? 0)
        const normalized = Number.isFinite(val) && val >= 0 ? val : 0
        if (cachedUserId === userId) {
          todayCost.value = normalized
          cachedAt = Date.now()
        }
        return normalized
      })
      .catch(() => todayCost.value)
      .finally(() => {
        inflight = null
      })
    return inflight
  }

  return {
    todayCost,
    refreshTodaySpend,
  }
}
