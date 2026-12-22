import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import ProfileBalanceNotifyCard from '../ProfileBalanceNotifyCard.vue'
import type { User } from '@/types'

const { sendNotifyEmailCode, verifyNotifyEmail, getProfile, updateProfile, toggleNotifyEmail, getBalanceNotifyStatus, authStoreState, showSuccessMock, showErrorMock } = vi.hoisted(() => ({
  sendNotifyEmailCode: vi.fn(),
  verifyNotifyEmail: vi.fn(),
  getProfile: vi.fn(),
  updateProfile: vi.fn(),
  toggleNotifyEmail: vi.fn(),
  getBalanceNotifyStatus: vi.fn(),
  showSuccessMock: vi.fn(),
  showErrorMock: vi.fn(),
  authStoreState: {
    user: null as User | null,
    accountDataEpoch: 0,
    mergeProfileUser(updated: Partial<User>, expectedUserId: number, expectedEpoch: number) {
      if (!this.user || this.user.id !== expectedUserId || this.accountDataEpoch !== expectedEpoch) {
        return false
      }
      if (updated.id !== undefined && updated.id !== expectedUserId) {
        return false
      }
      const definedPatch = Object.fromEntries(
        Object.entries(updated).filter(([, value]) => value !== undefined),
      ) as Partial<User>
      this.user = { ...this.user, ...definedPatch }
      return true
    },
  },
}))

vi.mock('@/api', () => ({
  userAPI: { sendNotifyEmailCode, verifyNotifyEmail, getProfile, updateProfile, toggleNotifyEmail, getBalanceNotifyStatus }
}))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => authStoreState }))
vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showSuccess: showSuccessMock, showError: showErrorMock })
}))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))

enableAutoUnmount(afterEach)

const deferred = () => {
  let resolve!: () => void
  const promise = new Promise<void>((done) => { resolve = done })
  return { promise, resolve }
}

const pendingRows = (wrapper: VueWrapper) => wrapper.findAll('.bg-yellow-50')
const pendingEmails = (wrapper: VueWrapper) => pendingRows(wrapper).map(row => row.get('span').text())

const button = (wrapper: VueWrapper, text: string) =>
  wrapper.findAll('button').find(item => item.text() === text)!

describe('ProfileBalanceNotifyCard', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.resetAllMocks()
    authStoreState.accountDataEpoch = 0
    authStoreState.user = {
      id: 42,
      username: 'alice',
      email: 'alice@example.com',
      role: 'user',
      balance: 20,
      bonus_balance: 8,
      frozen_balance: 2,
      concurrency: 2,
      status: 'active',
      allowed_groups: null,
      balance_notify_enabled: true,
      balance_notify_threshold: null,
      balance_notify_extra_emails: [],
      tenant_isolated: true,
      is_subsite_user: true,
      subsite_id: 19,
      owns_subsite: true,
      owned_subsite_id: 19,
      created_at: '2026-04-20T00:00:00Z',
      updated_at: '2026-04-20T00:00:00Z',
    }
    sendNotifyEmailCode.mockResolvedValue({})
    getProfile.mockResolvedValue({ id: 42, balance_notify_extra_emails: [] })
    updateProfile.mockResolvedValue({ id: 42, balance_notify_enabled: false })
    getBalanceNotifyStatus.mockResolvedValue({
      enabled: true,
      global_enabled: true,
      balance: 20,
      total_recharged: 200,
      threshold_type: 'fixed',
      custom_threshold: null,
      system_default_threshold: 5,
      effective_threshold: 5,
      cooldown_minutes: 30,
      cooldown_remaining_seconds: 0,
      runway_enabled: true,
      runway_tiers: [60, 30, 20, 10, 5],
      burn_rate_per_hour: 12.5,
      spend_10m: 2.1,
      spend_60m: 12.0,
      active_buckets_60m: 25,
      eta_minutes: 96,
      status: 'tracking',
      active_tiers: [60, 30, 20, 10, 5].map(tier => ({ tier_minutes: tier, status: 'pending' })),
      channels: {
        email: { global_enabled: true, configured: true, enabled: true, ready: true },
        bark: { global_enabled: true, configured: false, enabled: false, ready: false },
        feishu: { global_enabled: true, configured: false, enabled: false, ready: false },
        wecom: { global_enabled: true, configured: false, enabled: false, ready: false },
      },
      updated_at: '2026-12-21T12:00:00Z',
    })
  })

  afterEach(() => {
    vi.clearAllTimers()
    vi.useRealTimers()
  })

  it('renders both switch surfaces as Nuxt UI switches, not hand-rolled checkboxes', async () => {
    const wrapper = mount(ProfileBalanceNotifyCard, {
      props: { enabled: true, threshold: null, extraEmails: [{ email: 'a@example.com', disabled: false, verified: true, primary: false }], systemDefaultThreshold: 5, userEmail: '' }
    })
    const switches = wrapper.findAll('[role="switch"]')
    expect(switches).toHaveLength(2)
    expect(switches.map(item => item.attributes('aria-checked'))).toEqual(['true', 'true'])
    expect(wrapper.find('input[type="checkbox"]').exists()).toBe(false)
    expect(switches[0]!.classes().join(' ')).toContain('data-[state=checked]:bg-primary')
  })

  it('persists the enable switch through updateProfile and reverts the switch on failure', async () => {
    updateProfile.mockRejectedValueOnce(new Error('boom'))
    const wrapper = mount(ProfileBalanceNotifyCard, {
      props: { enabled: true, threshold: null, extraEmails: [], systemDefaultThreshold: 5, userEmail: '' }
    })
    await wrapper.findAll('[role="switch"]')[0]!.trigger('click')
    await flushPromises()
    expect(updateProfile).toHaveBeenCalledWith({ balance_notify_enabled: false })
    expect(wrapper.findAll('[role="switch"]')[0]!.attributes('aria-checked')).toBe('true')
  })

  it('disables an extra email through the switch model and stores the returned list', async () => {
    toggleNotifyEmail.mockResolvedValue({ balance_notify_extra_emails: [{ email: 'a@example.com', disabled: true, verified: true, primary: false }] })
    const wrapper = mount(ProfileBalanceNotifyCard, {
      props: { enabled: true, threshold: null, extraEmails: [{ email: 'a@example.com', disabled: false, verified: true, primary: false }], systemDefaultThreshold: 5, userEmail: '' }
    })
    expect(wrapper.text()).toContain('a@example.com')
    await wrapper.findAll('[role="switch"]')[1]!.trigger('click')
    await flushPromises()
    expect(toggleNotifyEmail).toHaveBeenCalledWith('a@example.com', true)
  })

  it.each([0, 1])('removes only verified emails when request %i finishes first', async (first) => {
    const emails = ['first@example.com', 'second@example.com', 'third@example.com']
    const requests = [deferred(), deferred()]
    verifyNotifyEmail.mockImplementation((email: string) => requests[emails.indexOf(email)]!.promise)
    const wrapper = mount(ProfileBalanceNotifyCard, {
      props: { enabled: true, threshold: null, extraEmails: [], systemDefaultThreshold: 5, userEmail: '' }
    })

    for (const email of emails) {
      await wrapper.get('input[type="email"]').setValue(email)
      await button(wrapper, 'common.add').trigger('click')
    }
    for (const row of pendingRows(wrapper)) {
      await row.findAll('button').find(item => item.text() === 'profile.balanceNotify.sendCode')!.trigger('click')
    }
    await flushPromises()
    for (const row of pendingRows(wrapper)) {
      await row.get('input').setValue('123456')
    }
    for (const row of pendingRows(wrapper).slice(0, 2)) {
      await row.findAll('button').find(item => item.text() === 'profile.balanceNotify.verify')!.trigger('click')
    }
    expect(verifyNotifyEmail.mock.calls).toEqual(emails.slice(0, 2).map(email => [email, '123456']))

    requests[first]!.resolve()
    await flushPromises()
    expect(pendingEmails(wrapper)).toEqual(emails.filter((_, index) => index !== first))

    requests[1 - first]!.resolve()
    await flushPromises()
    expect(pendingEmails(wrapper)).toEqual([emails[2]])
    expect((pendingRows(wrapper)[0]!.get('input').element as HTMLInputElement).value).toBe('123456')
    expect(getProfile).toHaveBeenCalledTimes(2)
  })

  it('preserves /auth/me-only fields and drops stale responses after an epoch change', async () => {
    let resolveToggle!: (user: Partial<User>) => void
    updateProfile.mockReturnValueOnce(new Promise<Partial<User>>((resolve) => { resolveToggle = resolve }))
    const wrapper = mount(ProfileBalanceNotifyCard, {
      props: { enabled: true, threshold: null, extraEmails: [], systemDefaultThreshold: 5, userEmail: '' }
    })

    await wrapper.findAll('[role="switch"]')[0]!.trigger('click')
    resolveToggle({ id: 42, balance_notify_enabled: false })
    await flushPromises()
    expect(authStoreState.user?.balance_notify_enabled).toBe(false)
    expect(authStoreState.user?.subsite_id).toBe(19)
    expect(authStoreState.user?.owns_subsite).toBe(true)
    expect(authStoreState.user?.bonus_balance).toBe(8)
    expect(authStoreState.user?.frozen_balance).toBe(2)

    let resolveLate!: (user: Partial<User>) => void
    updateProfile.mockReturnValueOnce(new Promise<Partial<User>>((resolve) => { resolveLate = resolve }))
    await wrapper.findAll('[role="switch"]')[0]!.trigger('click')
    authStoreState.accountDataEpoch += 1
    authStoreState.user = { ...authStoreState.user!, id: 99, balance_notify_enabled: false }
    resolveLate({ id: 42, balance_notify_enabled: true })
    await flushPromises()
    expect(authStoreState.user?.id).toBe(99)
    expect(authStoreState.user?.balance_notify_enabled).toBe(false)
  })

  it('renders live runway telemetry, supports percentage mode preview, protects drafts, and rejects invalid emails', async () => {
    getBalanceNotifyStatus.mockResolvedValueOnce({
      enabled: true,
      global_enabled: true,
      balance: 3.5,
      total_recharged: 250,
      threshold_type: 'fixed',
      custom_threshold: null,
      system_default_threshold: 5,
      effective_threshold: 5,
      cooldown_minutes: 30,
      cooldown_remaining_seconds: 125,
      runway_enabled: true,
      runway_tiers: [60, 30, 20, 10, 5],
      burn_rate_per_hour: 24.0,
      spend_10m: 4.0,
      spend_60m: 22.0,
      active_buckets_60m: 32,
      eta_minutes: 8.8,
      status: 'critical',
      active_tiers: [
        { tier_minutes: 60, status: 'superseded' },
        { tier_minutes: 30, status: 'superseded' },
        { tier_minutes: 20, status: 'superseded' },
        { tier_minutes: 10, status: 'sent' },
        { tier_minutes: 5, status: 'pending' },
      ],
      channels: {
        email: { global_enabled: true, configured: true, enabled: true, ready: true },
        bark: { global_enabled: true, configured: true, enabled: true, ready: true },
        feishu: { global_enabled: true, configured: false, enabled: false, ready: false },
        wecom: { global_enabled: true, configured: false, enabled: false, ready: false },
      },
      updated_at: '2026-12-21T12:00:00Z',
    })

    const wrapper = mount(ProfileBalanceNotifyCard, {
      props: {
        enabled: true,
        threshold: 10,
        thresholdType: 'fixed',
        totalRecharged: 250,
        balance: 3.5,
        extraEmails: [],
        systemDefaultThreshold: 5,
        userEmail: '',
      },
    })
    await flushPromises()

    expect(wrapper.find('[data-test="balance-notify-urgent-banner"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="balance-notify-tiers"]').exists()).toBe(true)
    expect(wrapper.find('[data-test="balance-notify-antispam-badge"]').exists()).toBe(true)

    // Switch to percentage mode and edit threshold draft.
    await wrapper.get('[data-test="balance-notify-mode-percentage"]').trigger('click')
    const input = wrapper.get('[data-test="balance-notify-threshold-input"]')
    await input.setValue('12')

    // Prop refresh must NOT overwrite the active unsaved draft.
    await wrapper.setProps({ threshold: 99, thresholdType: 'fixed' })
    expect((input.element as HTMLInputElement).value).toBe('12')

    updateProfile.mockResolvedValueOnce({
      id: 42,
      balance_notify_threshold: 12,
      balance_notify_threshold_type: 'percentage',
    })
    await wrapper.get('[data-test="balance-notify-save-threshold"]').trigger('click')
    await flushPromises()
    expect(updateProfile).toHaveBeenCalledWith({
      balance_notify_threshold: 12,
      balance_notify_threshold_type: 'percentage',
    })

    // Invalid email format rejected before adding to pending list.
    await wrapper.get('input[type="email"]').setValue('not-an-email')
    await button(wrapper, 'common.add').trigger('click')
    expect(pendingRows(wrapper)).toHaveLength(0)
    expect(showErrorMock).toHaveBeenCalledWith('profile.balanceNotify.invalidEmail')
  })

  it('ignores sendCodeFor and sendCodeForSaved settlements after unmount without creating orphan timers', async () => {
    const pendingReq = deferred()
    const savedReq = deferred()
    sendNotifyEmailCode
      .mockReturnValueOnce(pendingReq.promise)
      .mockReturnValueOnce(savedReq.promise)

    const wrapper = mount(ProfileBalanceNotifyCard, {
      props: { enabled: true, threshold: null, extraEmails: [], systemDefaultThreshold: 5, userEmail: '' }
    })

    await wrapper.get('input[type="email"]').setValue('pending@example.com')
    await button(wrapper, 'common.add').trigger('click')
    await pendingRows(wrapper)[0]!
      .findAll('button')
      .find(item => item.text() === 'profile.balanceNotify.sendCode')!
      .trigger('click')
    void (wrapper.vm as unknown as { sendCodeForSaved: (email: string) => Promise<void> }).sendCodeForSaved('saved@example.com')

    wrapper.unmount()

    pendingReq.resolve()
    savedReq.resolve()
    await flushPromises()

    expect(showSuccessMock).not.toHaveBeenCalled()
    expect(showErrorMock).not.toHaveBeenCalled()
    expect(vi.getTimerCount()).toBe(0)
  })
})
