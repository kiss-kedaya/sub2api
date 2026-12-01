import { computed, ref } from 'vue'
import {
  buildFallbackVendorStatusSnapshot,
  getVendorStatus,
  isVendorIncidentActive,
  matchVendorsForPlatform,
  type VendorStatusItem,
  type VendorStatusSnapshot,
} from '@/api/vendorStatus'

const CACHE_TTL_MS = 2 * 60 * 1000
const REFRESHING_CACHE_TTL_MS = 5 * 1000

const snapshot = ref<VendorStatusSnapshot>(buildFallbackVendorStatusSnapshot())
const loading = ref(false)
const refreshing = ref(false)
const loadFailed = ref(false)
const hasLiveData = ref(false)

let lastFetchedAt = 0
let inflight: Promise<VendorStatusSnapshot> | null = null
let inflightSeq = 0

function mergeWithCatalog(incoming: VendorStatusSnapshot | null | undefined): VendorStatusSnapshot {
  if (!incoming || !Array.isArray(incoming.vendors) || incoming.vendors.length === 0) {
    return buildFallbackVendorStatusSnapshot()
  }
  return {
    updated_at: incoming.updated_at || '',
    stale: Boolean(incoming.stale),
    refreshing: Boolean(incoming.refreshing),
    active_incident_count:
      typeof incoming.active_incident_count === 'number'
        ? incoming.active_incident_count
        : incoming.vendors.filter((v) => isVendorIncidentActive(v.status)).length,
    vendors: incoming.vendors,
  }
}

async function fetchVendorStatus(force = false): Promise<VendorStatusSnapshot> {
  const now = Date.now()
  const activeTTL = snapshot.value.refreshing ? REFRESHING_CACHE_TTL_MS : CACHE_TTL_MS
  if (!force && hasLiveData.value && now - lastFetchedAt < activeTTL) {
    return snapshot.value
  }
  if (inflight && !force) {
    return inflight
  }

  if (force) {
    refreshing.value = true
  } else if (!hasLiveData.value) {
    loading.value = true
  } else {
    refreshing.value = true
  }

  const seq = ++inflightSeq
  const request = (async () => {
    try {
      const data = await getVendorStatus({ refresh: force })
      if (seq !== inflightSeq) {
        return snapshot.value
      }
      const merged = mergeWithCatalog(data)
      snapshot.value = merged
      hasLiveData.value = true
      loadFailed.value = false
      lastFetchedAt = Date.now()
      return merged
    } catch {
      if (seq !== inflightSeq) {
        return snapshot.value
      }
      loadFailed.value = true
      return snapshot.value
    } finally {
      if (inflightSeq === seq) {
        loading.value = false
        refreshing.value = false
        inflight = null
      }
    }
  })()

  inflight = request
  return request
}

export function resetVendorStatusCacheForTest(): void {
  snapshot.value = buildFallbackVendorStatusSnapshot()
  loading.value = false
  refreshing.value = false
  loadFailed.value = false
  hasLiveData.value = false
  lastFetchedAt = 0
  inflight = null
  inflightSeq = 0
}

export function useVendorStatus() {
  const vendors = computed<VendorStatusItem[]>(() => snapshot.value.vendors)

  const activeIncidents = computed<VendorStatusItem[]>(() =>
    vendors.value
      .filter((item) => isVendorIncidentActive(item.status))
      .sort((a, b) => {
        if (a.status === b.status) return 0
        return a.status === 'outage' ? -1 : 1
      }),
  )

  const worstIncidentSeverity = computed<'outage' | 'degraded' | null>(() => {
    if (activeIncidents.value.some((item) => item.status === 'outage')) return 'outage'
    if (activeIncidents.value.length > 0) return 'degraded'
    return null
  })

  function vendorsForPlatform(platform: string): VendorStatusItem[] {
    return matchVendorsForPlatform(vendors.value, platform)
  }

  return {
    snapshot,
    vendors,
    activeIncidents,
    worstIncidentSeverity,
    loading,
    refreshing,
    loadFailed,
    hasLiveData,
    load: (force = false) => fetchVendorStatus(force),
    refresh: () => fetchVendorStatus(true),
    vendorsForPlatform,
  }
}
