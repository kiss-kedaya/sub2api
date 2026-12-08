import { computed, ref } from 'vue'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { extractApiErrorCode } from '@/utils/apiError'

const loaded = ref(false)
const loading = ref(false)
const probedOwnsSubsite = ref(false)
const cacheUserId = ref<number | null>(null)
let requestId = 0
let pendingLoad: Promise<boolean> | null = null

function isDefinitiveNonOwnerError(error: unknown): boolean {
  const code = extractApiErrorCode(error)
  if (code === 'SUBSITE_NOT_OWNER') return true
  if (
    code &&
    (code.startsWith('STEP_UP_') ||
      code === 'KEY_ROTATION_REQUIRED' ||
      code === 'SUBSITE_UNAVAILABLE')
  ) {
    return false
  }
  const status = (error as { status?: number; response?: { status?: number } } | null)?.status ??
    (error as { response?: { status?: number } } | null)?.response?.status
  return status === 403 || status === 404
}

async function loadSubsiteOwnerAccess(force = false): Promise<boolean> {
  const authStore = useAuthStore()
  const appStore = useAppStore()
  const user = authStore.user
  const userId = authStore.isAuthenticated ? user?.id ?? null : null

  if (cacheUserId.value !== userId) {
    cacheUserId.value = userId
    loaded.value = false
    loading.value = false
    probedOwnsSubsite.value = false
    pendingLoad = null
    requestId += 1
  }

  if (userId === null || appStore.isSubsite || authStore.isSubsiteUser) {
    loaded.value = true
    probedOwnsSubsite.value = false
    return false
  }
  if (appStore.cachedPublicSettings?.subsite_enabled !== true) {
    return false
  }

  // Prefer authoritative profile flag when backend provides it.
  if (typeof user?.owns_subsite === 'boolean' && !force) {
    probedOwnsSubsite.value = user.owns_subsite
    loaded.value = true
    return user.owns_subsite
  }
  if ((user?.owned_subsite_id ?? 0) > 0 && !force) {
    probedOwnsSubsite.value = true
    loaded.value = true
    return true
  }

  if (loaded.value && !force) {
    return probedOwnsSubsite.value
  }

  if (pendingLoad && !force) {
    return pendingLoad
  }

  const loadId = ++requestId
  const isCurrentLoad = () =>
    loadId === requestId && authStore.isAuthenticated && authStore.user?.id === userId

  loading.value = true
  pendingLoad = import('@/api/subsiteAdmin')
    .then(({ subsiteAdminAPI }) => subsiteAdminAPI.getOverview({ silentStepUp: true }))
    .then((overview) => {
      if (!isCurrentLoad()) return false
      const owns = Boolean(overview?.subsite?.id)
      probedOwnsSubsite.value = owns
      loaded.value = true
      return owns
    })
    .catch((error: unknown) => {
      if (!isCurrentLoad()) return false
      probedOwnsSubsite.value = false
      // Only cache negative ownership on definitive 403/404/SUBSITE_NOT_OWNER responses;
      // transient network / 5xx errors stay unloaded so subsequent navigations can retry.
      loaded.value = isDefinitiveNonOwnerError(error)
      return false
    })
    .finally(() => {
      if (loadId !== requestId) return
      loading.value = false
      pendingLoad = null
    })

  return pendingLoad
}

export function useSubsiteOwnerAccess() {
  const authStore = useAuthStore()
  const appStore = useAppStore()
  const isCurrentUser = computed(
    () => (authStore.isAuthenticated ? authStore.user?.id ?? null : null) === cacheUserId.value,
  )

  const ownsSubsite = computed(() => {
    if (!authStore.isAuthenticated) return false
    if (appStore.isSubsite || authStore.isSubsiteUser) return false
    if (appStore.cachedPublicSettings?.subsite_enabled !== true) return false
    if (authStore.ownsSubsite) return true
    if (isCurrentUser.value && loaded.value) return probedOwnsSubsite.value
    if (authStore.user?.owns_subsite === false) return false
    return false
  })

  return {
    ownsSubsite,
    subsiteOwnerAccessLoaded: computed(() => isCurrentUser.value && loaded.value),
    subsiteOwnerAccessLoading: computed(() => isCurrentUser.value && loading.value),
    refreshSubsiteOwnerAccess: loadSubsiteOwnerAccess,
  }
}
