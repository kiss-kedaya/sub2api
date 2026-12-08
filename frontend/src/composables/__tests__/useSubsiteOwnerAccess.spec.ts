import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'

const getOverviewMock = vi.hoisted(() => vi.fn())

vi.mock('@/api/subsiteAdmin', () => ({
  subsiteAdminAPI: {
    getOverview: (...args: unknown[]) => getOverviewMock(...args),
  },
}))

describe('useSubsiteOwnerAccess', () => {
  beforeEach(() => {
    vi.resetModules()
    getOverviewMock.mockReset()
    setActivePinia(createPinia())
    useAppStore().cachedPublicSettings = { subsite_enabled: true } as any
  })

  it('does not cache negative ownership on transient 500/network errors and succeeds on retry', async () => {
    const authStore = useAuthStore()
    authStore.token = 'demo-token'
    authStore.user = {
      id: 42,
      email: 'owner@example.test',
      username: 'owner',
      role: 'user',
      balance: 0,
      concurrency: 1,
      status: 'active',
      allowed_groups: null,
      created_at: '2026-10-01T00:00:00Z',
      updated_at: '2026-10-01T00:00:00Z',
    } as any

    const { useSubsiteOwnerAccess } = await import('../useSubsiteOwnerAccess')
    const access = useSubsiteOwnerAccess()

    getOverviewMock.mockRejectedValueOnce({ status: 503, message: 'Service Unavailable' })
    const first = await access.refreshSubsiteOwnerAccess()
    expect(first).toBe(false)
    expect(access.subsiteOwnerAccessLoaded.value).toBe(false)
    expect(access.ownsSubsite.value).toBe(false)

    // Subsequent non-forced refresh must retry and pick up ownership
    getOverviewMock.mockResolvedValueOnce({ subsite: { id: 101 } })
    const second = await access.refreshSubsiteOwnerAccess()
    expect(second).toBe(true)
    expect(access.subsiteOwnerAccessLoaded.value).toBe(true)
    expect(access.ownsSubsite.value).toBe(true)
    expect(getOverviewMock).toHaveBeenCalledTimes(2)
  })

  it('caches negative ownership on definitive 403 SUBSITE_NOT_OWNER but honors reactive user.owns_subsite updates', async () => {
    const authStore = useAuthStore()
    authStore.token = 'demo-token'
    authStore.user = {
      id: 99,
      email: 'member@example.test',
      username: 'member',
      role: 'user',
      balance: 0,
      concurrency: 1,
      status: 'active',
      allowed_groups: null,
      created_at: '2026-10-01T00:00:00Z',
      updated_at: '2026-10-01T00:00:00Z',
    } as any

    const { useSubsiteOwnerAccess } = await import('../useSubsiteOwnerAccess')
    const access = useSubsiteOwnerAccess()

    getOverviewMock.mockRejectedValueOnce({ status: 403, reason: 'SUBSITE_NOT_OWNER' })
    expect(await access.refreshSubsiteOwnerAccess()).toBe(false)
    expect(access.subsiteOwnerAccessLoaded.value).toBe(true)
    expect(access.ownsSubsite.value).toBe(false)

    // Non-forced second call uses cached result
    expect(await access.refreshSubsiteOwnerAccess()).toBe(false)
    expect(getOverviewMock).toHaveBeenCalledTimes(1)

    // Reactive authStore.user.owns_subsite = true immediately overrides stale cached false
    authStore.user = { ...authStore.user!, owns_subsite: true }
    expect(access.ownsSubsite.value).toBe(true)
  })

  it('does not cache negative ownership on 403 STEP_UP_REQUIRED', async () => {
    const authStore = useAuthStore()
    authStore.token = 'demo-token'
    authStore.user = {
      id: 108,
      email: 'stepup@example.test',
      username: 'stepup',
      role: 'user',
      balance: 0,
      concurrency: 1,
      status: 'active',
      allowed_groups: null,
      created_at: '2026-10-01T00:00:00Z',
      updated_at: '2026-10-01T00:00:00Z',
    } as any

    const { useSubsiteOwnerAccess } = await import('../useSubsiteOwnerAccess')
    const access = useSubsiteOwnerAccess()

    getOverviewMock.mockRejectedValueOnce({ status: 403, reason: 'STEP_UP_REQUIRED' })
    expect(await access.refreshSubsiteOwnerAccess()).toBe(false)
    expect(access.subsiteOwnerAccessLoaded.value).toBe(false)
  })

  it('never probes /subsite-admin/overview for subsite end-users', async () => {
    const authStore = useAuthStore()
    authStore.token = 'demo-token'
    authStore.user = {
      id: 205,
      email: 'enduser@partner.test',
      username: 'enduser',
      role: 'user',
      is_subsite_user: true,
      balance: 0,
      concurrency: 1,
      status: 'active',
      allowed_groups: null,
      created_at: '2026-10-01T00:00:00Z',
      updated_at: '2026-10-01T00:00:00Z',
    } as any

    const { useSubsiteOwnerAccess } = await import('../useSubsiteOwnerAccess')
    const access = useSubsiteOwnerAccess()

    expect(await access.refreshSubsiteOwnerAccess()).toBe(false)
    expect(access.ownsSubsite.value).toBe(false)
    expect(getOverviewMock).not.toHaveBeenCalled()

    // Even if owns_subsite is somehow flagged on a subsite user, subsite console entry stays hidden.
    authStore.user = { ...authStore.user!, owns_subsite: true } as any
    expect(access.ownsSubsite.value).toBe(false)
  })
})
