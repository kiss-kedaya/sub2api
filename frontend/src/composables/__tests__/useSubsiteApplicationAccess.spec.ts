import { beforeEach, describe, expect, it, vi } from 'vitest'
import { createPinia, setActivePinia } from 'pinia'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'

const getStatusMock = vi.hoisted(() => vi.fn())

vi.mock('@/api/subsiteApplication', () => ({
  getMySubsiteApplication: (...args: unknown[]) => getStatusMock(...args),
}))

describe('useSubsiteApplicationAccess', () => {
  beforeEach(() => {
    vi.resetModules()
    getStatusMock.mockReset()
    setActivePinia(createPinia())
  })

  it('hides cached application/owner flags whenever subsite context or subsite user is active', async () => {
    const authStore = useAuthStore()
    const appStore = useAppStore()
    appStore.cachedPublicSettings = { subsite_enabled: true } as never
    authStore.token = 'demo-token'
    authStore.user = {
      id: 77,
      email: 'owner@example.test',
      username: 'owner',
      role: 'user',
      balance: 0,
      concurrency: 1,
      status: 'active',
      allowed_groups: null,
      created_at: '2026-10-01T00:00:00Z',
      updated_at: '2026-10-01T00:00:00Z',
    } as never

    getStatusMock.mockResolvedValueOnce({
      owns_subsite: true,
      application: { status: 'pending' },
    })

    const { useSubsiteApplicationAccess } = await import('../useSubsiteApplicationAccess')
    const access = useSubsiteApplicationAccess()

    await access.refreshSubsiteApplicationAccess(true)
    expect(access.subsiteAppOwns.value).toBe(true)
    expect(access.subsiteAppStatus.value).not.toBeNull()

    // Entering a subsite domain immediately masks all application/owner signals
    appStore.cachedPublicSettings = { subsite_id: 101 } as never
    expect(access.subsiteAppStatus.value).toBeNull()
    expect(access.subsiteAppPending.value).toBe(false)
    expect(access.subsiteAppOwns.value).toBe(false)

    // Restoring main domain but marking the user as a subsite end-user also masks them
    appStore.cachedPublicSettings = { subsite_id: 0 } as never
    authStore.user = { ...authStore.user!, is_subsite_user: true } as never
    expect(access.subsiteAppStatus.value).toBeNull()
    expect(access.subsiteAppPending.value).toBe(false)
    expect(access.subsiteAppOwns.value).toBe(false)
  })
})
