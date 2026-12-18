import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import { routeLocationKey, START_LOCATION } from 'vue-router'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import ProfileEditForm from '@/components/user/profile/ProfileEditForm.vue'
import { resetTodaySpendCache, syncTodaySpendFromStats, useTodaySpendSummary } from '@/composables/useTodaySpendSummary'
import { useAuthStore } from '@/stores/auth'
import type { User } from '@/types'

const { updateProfileMock, showErrorMock, showSuccessMock } = vi.hoisted(() => ({
  updateProfileMock: vi.fn(),
  showErrorMock: vi.fn(),
  showSuccessMock: vi.fn(),
}))

vi.mock('@/api', () => ({
  userAPI: { updateProfile: updateProfileMock },
}))
vi.mock('@/api/client', () => ({ apiClient: {} }))
vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showError: showErrorMock, showSuccess: showSuccessMock }),
}))
vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string) => key }),
}))

const scope = {
  tenant_isolated: true,
  is_subsite_user: true,
  subsite_id: 11,
  tenant_profile: { profile_revision: 'v1' },
  owns_subsite: true,
  owned_subsite_id: 11,
  bonus_balance: 12,
  frozen_balance: 4,
}
const profile = { id: 7, username: 'new-name', role: 'user' }

async function submit() {
  const wrapper = mount(ProfileEditForm, {
    props: { initialUsername: 'alice' },
    global: { provide: { [routeLocationKey as symbol]: START_LOCATION } },
  })
  await wrapper.get('#username').setValue('new-name')
  await wrapper.get('form').trigger('submit.prevent')
  return wrapper
}

describe('ProfileEditForm', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    setActivePinia(createPinia())
    useAuthStore().user = { ...profile, username: 'alice', ...scope, email_bound: true } as User
    syncTodaySpendFromStats(profile.id, { today_cost: 5, today_actual_cost: 3 })
  })

  afterEach(() => {
    useAuthStore().$dispose()
    localStorage.clear()
    resetTodaySpendCache()
  })

  it('preserves omitted /auth/me fields and today spend on a normal profile edit', async () => {
    const auth = useAuthStore()
    const epoch = auth.accountDataEpoch
    updateProfileMock.mockResolvedValueOnce(profile)
    await submit()

    expect(auth.user).toEqual({ ...profile, ...scope, email_bound: true })
    expect(auth.accountDataEpoch).toBe(epoch)
    expect(useTodaySpendSummary().todayCost.value).toBe(3)
    expect(showSuccessMock).toHaveBeenCalledWith('profile.updateSuccess')
  })

  it.each([0, null])('honors explicit tenant resets (site %s) and the returned role', async subsite_id => {
    const response = {
      ...profile, role: 'admin', tenant_isolated: false, is_subsite_user: false, subsite_id, tenant_profile: null,
    }
    updateProfileMock.mockResolvedValueOnce(response)
    await submit()

    expect(useAuthStore().user).toMatchObject(response)
    expect(useAuthStore().user?.owns_subsite).toBe(true)
    expect(useAuthStore().user?.bonus_balance).toBe(12)
    expect(useTodaySpendSummary().todayCost.value).toBeNull()
  })

  it('preserves omitted fields without replacing an explicit tenant profile', async () => {
    const tenant_profile = { profile_revision: 'v2' }
    updateProfileMock.mockResolvedValueOnce({ ...profile, tenant_profile })
    await submit()

    expect(useAuthStore().user).toEqual({ ...profile, ...scope, email_bound: true, tenant_profile })
    expect(useTodaySpendSummary().todayCost.value).toBeNull()
  })

  it.each([7, 8])('ignores a late save after session replacement with user %s', async id => {
    const auth = useAuthStore()
    let finish!: (response: typeof profile) => void
    updateProfileMock.mockReturnValueOnce(new Promise<typeof profile>(resolve => { finish = resolve }))
    await submit()
    auth.setAuthFromResponse({
      user: { ...auth.user!, id, username: 'new-session' }, token_type: 'Bearer', access_token: '',
    })
    finish(profile)
    await flushPromises()

    expect(auth.user).toMatchObject({ id, username: 'new-session' })
    expect(showSuccessMock).not.toHaveBeenCalled()
  })

  it('ignores a response for another user', async () => {
    const auth = useAuthStore()
    const previous = auth.user
    updateProfileMock.mockResolvedValueOnce({ ...profile, id: 8 })
    await submit()

    expect(auth.user).toBe(previous)
    expect(showSuccessMock).not.toHaveBeenCalled()
  })

  it.each([
    [{ status: 400, code: 'VALIDATION_ERROR', message: 'username is too long' }, 'username is too long'],
    [{ response: { data: { detail: 'backend failure' } } }, 'backend failure'],
    [{}, 'profile.updateFailed'],
  ])('shows API failure %j without changing the saved profile', async (error, expectedMessage) => {
    updateProfileMock.mockRejectedValueOnce(error)
    const wrapper = await submit()

    expect(updateProfileMock).toHaveBeenCalledWith({ username: 'new-name' })
    expect(showErrorMock).toHaveBeenLastCalledWith(expectedMessage)
    expect(useAuthStore().user?.username).toBe('alice')
    expect(wrapper.get('button[type="submit"]').attributes('disabled')).toBeUndefined()
  })
})
