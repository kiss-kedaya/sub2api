import { computed, ref } from 'vue'
import type { SubsiteApplicationStatusView } from '@/api/subsiteApplication'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'

const loaded = ref(false)
const loading = ref(false)
const statusView = ref<SubsiteApplicationStatusView | null>(null)
const cacheUserId = ref<number | null>(null)
let requestId = 0
let pendingLoad: Promise<SubsiteApplicationStatusView | null> | null = null

export function setSubsiteApplicationStatusCache(
  userId: number | null,
  view: SubsiteApplicationStatusView | null,
): void {
  requestId += 1
  loading.value = false
  pendingLoad = null
  cacheUserId.value = userId
  statusView.value = view
  loaded.value = Boolean(view)
}

async function loadSubsiteApplicationAccess(
  force = false,
): Promise<SubsiteApplicationStatusView | null> {
  const authStore = useAuthStore()
  const appStore = useAppStore()
  const user = authStore.user
  const userId = authStore.isAuthenticated ? (user?.id ?? null) : null

  if (cacheUserId.value !== userId) {
    cacheUserId.value = userId
    loaded.value = false
    loading.value = false
    statusView.value = null
    pendingLoad = null
    requestId += 1
  }

  if (
    userId === null ||
    authStore.isAdminObserver ||
    appStore.isSubsite ||
    authStore.isSubsiteUser ||
    authStore.ownsSubsite
  ) {
    loaded.value = true
    statusView.value = null
    return null
  }
  if (appStore.cachedPublicSettings?.subsite_enabled !== true) {
    return null
  }

  if (loaded.value && !force) {
    return statusView.value
  }

  if (pendingLoad && !force) {
    return pendingLoad
  }

  const loadId = ++requestId
  const isCurrentLoad = () =>
    loadId === requestId && authStore.isAuthenticated && authStore.user?.id === userId

  loading.value = true
  pendingLoad = import('@/api/subsiteApplication')
    .then(({ getMySubsiteApplication }) => getMySubsiteApplication())
    .then((view) => {
      if (!isCurrentLoad()) return null
      statusView.value = view
      loaded.value = true
      return view
    })
    .catch(() => {
      if (!isCurrentLoad()) return null
      // Fail silently in sidebar probe; do not block navigation or emit unhandled rejections.
      return null
    })
    .finally(() => {
      if (loadId !== requestId) return
      loading.value = false
      pendingLoad = null
    })

  return pendingLoad
}

export function useSubsiteApplicationAccess() {
  const authStore = useAuthStore()
  const appStore = useAppStore()
  const isSubsiteContext = computed(
    () =>
      appStore.isSubsite ||
      authStore.isSubsiteUser ||
      appStore.cachedPublicSettings?.subsite_enabled !== true,
  )
  const isCurrentUser = computed(
    () => (authStore.isAuthenticated ? (authStore.user?.id ?? null) : null) === cacheUserId.value,
  )

  const subsiteAppStatus = computed(() =>
    !isSubsiteContext.value && isCurrentUser.value ? statusView.value : null,
  )
  const subsiteAppPending = computed(
    () =>
      !isSubsiteContext.value &&
      isCurrentUser.value &&
      statusView.value?.application?.status === 'pending' &&
      !statusView.value?.owns_subsite,
  )
  const subsiteAppOwns = computed(() =>
    Boolean(!isSubsiteContext.value && isCurrentUser.value && statusView.value?.owns_subsite),
  )

  return {
    subsiteAppStatus,
    subsiteAppPending,
    subsiteAppOwns,
    refreshSubsiteApplicationAccess: loadSubsiteApplicationAccess,
  }
}
