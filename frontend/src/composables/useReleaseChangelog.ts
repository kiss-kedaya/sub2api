import { ref } from 'vue'
import { fetchReleaseChangelog, type ReleaseChangelog } from '@/api/releaseChangelog'

const modalOpen = ref(false)
const loading = ref(false)
const error = ref('')
const changelog = ref<ReleaseChangelog | null>(null)
let activeRequest: Promise<ReleaseChangelog | null> | null = null
let activeRequestSeq = 0

async function loadChangelog(force = false): Promise<ReleaseChangelog | null> {
  if (!force && changelog.value) {
    return changelog.value
  }
  if (activeRequest && !force) {
    return activeRequest
  }
  const reqSeq = ++activeRequestSeq
  loading.value = true
  error.value = ''
  const task = (async () => {
    try {
      const data = await fetchReleaseChangelog({ bustCache: force })
      if (reqSeq === activeRequestSeq) {
        changelog.value = data
      }
      return data
    } catch (err) {
      if (reqSeq === activeRequestSeq) {
        error.value = err instanceof Error ? err.message : 'failed'
      }
      return null
    } finally {
      if (reqSeq === activeRequestSeq) {
        loading.value = false
        activeRequest = null
      }
    }
  })()
  activeRequest = task
  return task
}

async function openChangelog(options?: { force?: boolean }): Promise<void> {
  modalOpen.value = true
  await loadChangelog(Boolean(options?.force))
}

function closeChangelog(): void {
  modalOpen.value = false
}

export function resetReleaseChangelogStateForTest(): void {
  modalOpen.value = false
  loading.value = false
  error.value = ''
  changelog.value = null
  activeRequest = null
}

export function useReleaseChangelog() {
  return {
    modalOpen,
    loading,
    error,
    changelog,
    loadChangelog,
    openChangelog,
    closeChangelog,
  }
}
