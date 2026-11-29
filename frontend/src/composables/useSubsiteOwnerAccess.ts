import { computed, ref } from 'vue'
import { subsiteAdminAPI } from '@/api/subsiteAdmin'
import { useAuthStore } from '@/stores/auth'

const loaded = ref(false)
const loading = ref(false)
const probedOwnsSubsite = ref(false)
const cacheUserId = ref<number | null>(null)
let requestId = 0
let pendingLoad: Promise<boolean> | null = null

async function loadSubsiteOwnerAccess(force = false): Promise<boolean> {
  const authStore = useAuthStore()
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

  if (userId === null) {
    loaded.value = true
    probedOwnsSubsite.value = false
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
  pendingLoad = subsiteAdminAPI
    .getOverview({ silentStepUp: true })
    .then((overview) => {
      if (!isCurrentLoad()) return false
      const owns = Boolean(overview?.subsite?.id)
      probedOwnsSubsite.value = owns
      loaded.value = true
      return owns
    })
    .catch(() => {
      if (!isCurrentLoad()) return false
      probedOwnsSubsite.value = false
      loaded.value = true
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
  const isCurrentUser = computed(
    () => (authStore.isAuthenticated ? authStore.user?.id ?? null : null) === cacheUserId.value,
  )

  const ownsSubsite = computed(() => {
    if (!authStore.isAuthenticated) return false
    if (isCurrentUser.value && loaded.value) return probedOwnsSubsite.value
    if (authStore.ownsSubsite) return true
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
