import { flushPromises, mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import { createPinia } from 'pinia'
import { reactive } from 'vue'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import SubsiteApplyView from '@/views/user/SubsiteApplyView.vue'

const {
  getMySubsiteApplicationMock,
  submitSubsiteApplicationMock,
  refreshSubsiteOwnerAccessMock,
  showSuccessMock,
  showErrorMock,
  refreshUserMock,
  mockAppStore,
  mockAuthStore,
} = vi.hoisted(() => ({
  getMySubsiteApplicationMock: vi.fn(),
  submitSubsiteApplicationMock: vi.fn(),
  refreshSubsiteOwnerAccessMock: vi.fn(),
  showSuccessMock: vi.fn(),
  showErrorMock: vi.fn(),
  refreshUserMock: vi.fn(),
  mockAppStore: {
    subsiteId: 0,
    isSubsite: false,
    cachedPublicSettings: {
      payment_enabled: true,
    } as Record<string, unknown>,
    showSuccess: vi.fn(),
    showError: vi.fn(),
  },
  mockAuthStore: {
    user: { id: 900001, email: 'user@example.test', username: 'DemoUser', balance: 500 },
    isSubsiteUser: false,
    refreshUser: vi.fn(),
  },
}))

vi.mock('vue-i18n', () => ({
  createI18n: () => ({
    global: {
      t: (key: string) => key,
      locale: { value: 'zh' },
    },
  }),
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      params ? `${key}:${JSON.stringify(params)}` : key,
  }),
}))

vi.mock('@/stores', () => ({
  useAppStore: () => reactive({
    ...mockAppStore,
    showSuccess: (...args: unknown[]) => showSuccessMock(...args),
    showError: (...args: unknown[]) => showErrorMock(...args),
  }),
  useAuthStore: () => reactive({
    ...mockAuthStore,
    refreshUser: (...args: unknown[]) => refreshUserMock(...args),
  }),
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => reactive(mockAppStore),
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => reactive(mockAuthStore),
}))

vi.mock('@/api/subsiteApplication', () => ({
  getMySubsiteApplication: (...args: unknown[]) => getMySubsiteApplicationMock(...args),
  submitSubsiteApplication: (...args: unknown[]) => submitSubsiteApplicationMock(...args),
}))

vi.mock('@/composables/useSubsiteOwnerAccess', () => ({
  useSubsiteOwnerAccess: () => ({
    refreshSubsiteOwnerAccess: (...args: unknown[]) => refreshSubsiteOwnerAccessMock(...args),
  }),
}))

function mountApplyView() {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/subsite-apply', component: { template: '<div />' } },
      { path: '/subsite-admin', component: { template: '<div />' } },
      { path: '/dashboard', component: { template: '<div />' } },
      { path: '/purchase', component: { template: '<div />' } },
    ],
  })
  return mount(SubsiteApplyView, {
    global: {
      plugins: [createPinia(), router],
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        UserPageHeader: {
          props: ['title', 'description'],
          template: '<header><h1>{{ title }}</h1><slot name="actions" /></header>',
        },
        Skeleton: { template: '<div class="skeleton-stub" />' },
      },
    },
  })
}

describe('SubsiteApplyView', () => {
  beforeEach(() => {
    getMySubsiteApplicationMock.mockReset()
    submitSubsiteApplicationMock.mockReset()
    refreshSubsiteOwnerAccessMock.mockReset()
    refreshSubsiteOwnerAccessMock.mockResolvedValue(true)
    showSuccessMock.mockReset()
    showErrorMock.mockReset()
    refreshUserMock.mockReset()
    refreshUserMock.mockResolvedValue({})
    mockAppStore.subsiteId = 0
    mockAppStore.isSubsite = false
    mockAppStore.cachedPublicSettings = { payment_enabled: true }
    mockAuthStore.isSubsiteUser = false
    mockAuthStore.user = { id: 900001, email: 'user@example.test', username: 'DemoUser', balance: 500 }
  })

  it('blocks access with main-only notice on subsite domain or downstream subsite user', async () => {
    mockAppStore.subsiteId = 101
    mockAppStore.isSubsite = true
    const wrapperDomain = mountApplyView()
    await flushPromises()
    expect(wrapperDomain.find('[data-testid="subsite-apply-main-only"]').exists()).toBe(true)
    expect(getMySubsiteApplicationMock).not.toHaveBeenCalled()
    wrapperDomain.unmount()

    mockAppStore.subsiteId = 0
    mockAppStore.isSubsite = false
    mockAuthStore.isSubsiteUser = true
    const wrapperUser = mountApplyView()
    await flushPromises()
    expect(wrapperUser.find('[data-testid="subsite-apply-main-only"]').exists()).toBe(true)
    expect(getMySubsiteApplicationMock).not.toHaveBeenCalled()
    wrapperUser.unmount()
  })

  it('shows owned subsite CTA linking to /subsite-admin when owns_subsite is true', async () => {
    getMySubsiteApplicationMock.mockResolvedValue({
      self_apply_enabled: true,
      min_total_recharged: 1000,
      balance_fee: 188,
      total_recharged: 1500,
      spendable_balance: 500,
      qualification_mode: 'cumulative_recharge',
      can_apply: false,
      block_reason: 'already_owns_subsite',
      owns_subsite: true,
      owned_subsite_status: 'active',
      owned_subsite_id: 101,
    })

    const wrapper = mountApplyView()
    await flushPromises()
    expect(wrapper.find('[data-testid="subsite-apply-owns-subsite"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="subsite-apply-go-console"]').attributes('href')).toBe('/subsite-admin')
    wrapper.unmount()
  })

  it('renders pending progress card when application status is pending', async () => {
    getMySubsiteApplicationMock.mockResolvedValue({
      self_apply_enabled: true,
      min_total_recharged: 1000,
      balance_fee: 188,
      total_recharged: 240,
      spendable_balance: 312,
      qualification_mode: 'balance_fee',
      can_apply: false,
      block_reason: 'pending_application',
      owns_subsite: false,
      application: {
        id: 55,
        user_id: 900001,
        site_name: 'Nebula Relay',
        apply_reason: 'Operating AI relay for team',
        status: 'pending',
        qualification_type: 'balance_fee',
        threshold_snapshot: 1000,
        total_recharged_snapshot: 240,
        fee_amount: 188,
        created_at: '2026-11-29T10:00:00Z',
        updated_at: '2026-11-29T10:00:00Z',
      },
    })

    const wrapper = mountApplyView()
    await flushPromises()
    const card = wrapper.get('[data-testid="subsite-apply-pending"]')
    expect(card.text()).toContain('Nebula Relay')
    expect(card.text()).toContain('Operating AI relay for team')
    expect(card.text()).toContain('$188.00')
    expect(wrapper.find('[data-testid="subsite-apply-form"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('displays free waiver tier when total_recharged >= 1000 and submits without fee', async () => {
    getMySubsiteApplicationMock.mockResolvedValue({
      self_apply_enabled: true,
      min_total_recharged: 1000,
      balance_fee: 188,
      total_recharged: 1280,
      spendable_balance: 50,
      qualification_mode: 'cumulative_recharge',
      can_apply: true,
      block_reason: '',
      owns_subsite: false,
    })
    submitSubsiteApplicationMock.mockResolvedValue({
      self_apply_enabled: true,
      min_total_recharged: 1000,
      balance_fee: 188,
      total_recharged: 1280,
      spendable_balance: 50,
      qualification_mode: 'cumulative_recharge',
      can_apply: false,
      block_reason: 'pending_application',
      owns_subsite: false,
      application: {
        id: 88,
        user_id: 900001,
        site_name: 'Starlight AI',
        apply_reason: 'High recharge customer launch',
        status: 'pending',
        qualification_type: 'cumulative_recharge',
        threshold_snapshot: 1000,
        total_recharged_snapshot: 1280,
        fee_amount: 0,
        created_at: '2026-11-29T12:00:00Z',
        updated_at: '2026-11-29T12:00:00Z',
      },
    })

    const wrapper = mountApplyView()
    await flushPromises()

    expect(wrapper.get('[data-testid="subsite-apply-threshold-card"]').text()).toContain('$1000.00')
    expect(wrapper.get('[data-testid="subsite-apply-threshold-card"]').text()).toContain('$1280.00')
    expect(wrapper.get('[data-testid="subsite-apply-submit"]').text()).toContain('subsiteApply.actions.submitFree')

    await wrapper.get('[data-testid="subsite-apply-site-name"]').setValue('  Starlight AI  ')
    await wrapper.get('[data-testid="subsite-apply-reason"]').setValue('  High recharge customer launch  ')
    await wrapper.get('[data-testid="subsite-apply-form"]').trigger('submit')
    await flushPromises()

    expect(submitSubsiteApplicationMock).toHaveBeenCalledWith({
      site_name: 'Starlight AI',
      apply_reason: 'High recharge customer launch',
      max_fee_amount: 0,
    })
    expect(refreshUserMock).toHaveBeenCalledWith({ force: true })
    expect(showSuccessMock).toHaveBeenCalledWith('subsiteApply.alerts.submitSuccess')
    expect(wrapper.find('[data-testid="subsite-apply-pending"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('shows rejected reason + refund badge and allows re-applying with balance fee 188', async () => {
    getMySubsiteApplicationMock.mockResolvedValue({
      self_apply_enabled: true,
      min_total_recharged: 1000,
      balance_fee: 188,
      total_recharged: 250,
      spendable_balance: 300,
      qualification_mode: 'balance_fee',
      can_apply: true,
      block_reason: '',
      owns_subsite: false,
      application: {
        id: 40,
        user_id: 900001,
        site_name: 'Old Attempt',
        apply_reason: 'Too brief',
        status: 'rejected',
        qualification_type: 'balance_fee',
        threshold_snapshot: 1000,
        total_recharged_snapshot: 250,
        fee_amount: 188,
        fee_refunded_at: '2026-11-28T10:00:00Z',
        review_note: 'Please elaborate on domain and traffic plan',
        created_at: '2026-11-28T08:00:00Z',
        updated_at: '2026-11-28T10:00:00Z',
      },
    })

    const wrapper = mountApplyView()
    await flushPromises()

    const prior = wrapper.get('[data-testid="subsite-apply-prior-result"]')
    expect(prior.text()).toContain('Please elaborate on domain and traffic plan')
    expect(wrapper.get('[data-testid="subsite-apply-refund-badge"]').text()).toContain('$188.00')
    expect(wrapper.get('[data-testid="subsite-apply-submit"]').text()).toContain('subsiteApply.actions.submitWithFee')
    expect(wrapper.get('[data-testid="subsite-apply-submit"]').text()).toContain('$188.00')
    expect(wrapper.find('[data-testid="subsite-apply-form"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('disables submit and displays warning when balance is insufficient', async () => {
    getMySubsiteApplicationMock.mockResolvedValue({
      self_apply_enabled: true,
      min_total_recharged: 1000,
      balance_fee: 188,
      total_recharged: 100,
      spendable_balance: 50,
      qualification_mode: 'balance_fee',
      can_apply: false,
      block_reason: 'insufficient_balance',
      owns_subsite: false,
    })

    const wrapper = mountApplyView()
    await flushPromises()
    expect(wrapper.find('[data-testid="subsite-apply-insufficient-alert"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="subsite-apply-submit"]').attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })

  it('ignores stale loadStatus responses after successful submission and sends confirmed max_fee_amount', async () => {
    const eligibleView = {
      self_apply_enabled: true,
      min_total_recharged: 1000,
      balance_fee: 188,
      total_recharged: 100,
      spendable_balance: 300,
      qualification_mode: 'balance_fee',
      can_apply: true,
      block_reason: '',
      owns_subsite: false,
    }
    const pendingView = {
      ...eligibleView,
      spendable_balance: 112,
      can_apply: false,
      block_reason: 'pending_application',
      application: {
        id: 99,
        user_id: 900001,
        site_name: 'RaceGuard AI',
        apply_reason: 'Long term relay',
        status: 'pending',
        qualification_type: 'balance_fee',
        threshold_snapshot: 1000,
        total_recharged_snapshot: 100,
        fee_amount: 188,
        created_at: '2026-11-29T12:00:00Z',
        updated_at: '2026-11-29T12:00:00Z',
      },
    }

    let resolveStaleRefresh!: (value: typeof eligibleView) => void
    getMySubsiteApplicationMock
      .mockResolvedValueOnce(eligibleView)
      .mockImplementationOnce(() => new Promise((resolve) => {
        resolveStaleRefresh = resolve
      }))
    submitSubsiteApplicationMock.mockResolvedValueOnce(pendingView)

    const wrapper = mountApplyView()
    await flushPromises()

    // Trigger a refresh that stays in-flight while user submits
    await wrapper.get('[data-testid="subsite-apply-refresh"]').trigger('click')
    await wrapper.get('[data-testid="subsite-apply-site-name"]').setValue('RaceGuard AI')
    await wrapper.get('[data-testid="subsite-apply-reason"]').setValue('Long term relay')
    await wrapper.get('[data-testid="subsite-apply-form"]').trigger('submit')
    await flushPromises()

    expect(submitSubsiteApplicationMock).toHaveBeenCalledWith({
      site_name: 'RaceGuard AI',
      apply_reason: 'Long term relay',
      max_fee_amount: 188,
    })
    expect(wrapper.find('[data-testid="subsite-apply-pending"]').exists()).toBe(true)

    // Now resolve the older refresh; pending state must remain intact
    resolveStaleRefresh(eligibleView)
    await flushPromises()
    expect(wrapper.find('[data-testid="subsite-apply-pending"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="subsite-apply-form"]').exists()).toBe(false)
    wrapper.unmount()
  })

  it('refreshes terms and shows localized error when SUBSITE_APPLY_TERMS_CHANGED is returned', async () => {
    const initialView = {
      self_apply_enabled: true,
      min_total_recharged: 1000,
      balance_fee: 188,
      total_recharged: 1200,
      spendable_balance: 500,
      qualification_mode: 'cumulative_recharge',
      can_apply: true,
      block_reason: '',
      owns_subsite: false,
    }
    const updatedView = {
      self_apply_enabled: true,
      min_total_recharged: 1500,
      balance_fee: 260,
      total_recharged: 1200,
      spendable_balance: 500,
      qualification_mode: 'balance_fee',
      can_apply: true,
      block_reason: '',
      owns_subsite: false,
    }
    getMySubsiteApplicationMock
      .mockResolvedValueOnce(initialView)
      .mockResolvedValueOnce(updatedView)
    submitSubsiteApplicationMock.mockRejectedValueOnce({
      response: { data: { code: 'SUBSITE_APPLY_TERMS_CHANGED', message: 'terms changed' } },
    })

    const wrapper = mountApplyView()
    await flushPromises()
    expect(wrapper.get('[data-testid="subsite-apply-submit"]').text()).toContain('subsiteApply.actions.submitFree')

    await wrapper.get('[data-testid="subsite-apply-site-name"]').setValue('Terms Race')
    await wrapper.get('[data-testid="subsite-apply-reason"]').setValue('Need dedicated relay')
    await wrapper.get('[data-testid="subsite-apply-form"]').trigger('submit')
    await flushPromises()

    expect(submitSubsiteApplicationMock).toHaveBeenCalledWith({
      site_name: 'Terms Race',
      apply_reason: 'Need dedicated relay',
      max_fee_amount: 0,
    })
    expect(showErrorMock).toHaveBeenCalledWith(
      expect.stringContaining('subsiteAdmin.errors.SUBSITE_APPLY_TERMS_CHANGED'),
    )
    expect(getMySubsiteApplicationMock).toHaveBeenCalledTimes(2)
    expect(wrapper.get('[data-testid="subsite-apply-submit"]').text()).toContain('$260.00')
    wrapper.unmount()
  })

  it('shows auto-approve instant badge and refreshes owner access on immediate activation', async () => {
    getMySubsiteApplicationMock.mockResolvedValue({
      self_apply_enabled: true,
      auto_approve: true,
      min_total_recharged: 1000,
      balance_fee: 188,
      total_recharged: 1200,
      spendable_balance: 500,
      qualification_mode: 'cumulative_recharge',
      can_apply: true,
      block_reason: '',
      owns_subsite: false,
    })
    submitSubsiteApplicationMock.mockResolvedValue({
      self_apply_enabled: true,
      auto_approve: true,
      min_total_recharged: 1000,
      balance_fee: 188,
      total_recharged: 1200,
      spendable_balance: 500,
      qualification_mode: 'cumulative_recharge',
      can_apply: false,
      block_reason: 'already_owns_subsite',
      owns_subsite: true,
      owned_subsite_status: 'active',
      owned_subsite_id: 202,
      application: {
        id: 105,
        user_id: 900001,
        site_name: 'Instant Cloud',
        apply_reason: 'Immediate launch',
        status: 'approved',
        qualification_type: 'cumulative_recharge',
        threshold_snapshot: 1000,
        total_recharged_snapshot: 1200,
        fee_amount: 0,
        created_at: '2026-12-01T12:00:00Z',
        updated_at: '2026-12-01T12:00:00Z',
      },
    })

    const wrapper = mountApplyView()
    await flushPromises()

    expect(wrapper.find('[data-testid="subsite-apply-auto-approve-badge"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="subsite-apply-submit"]').text()).toContain('subsiteApply.actions.submitFreeInstant')

    await wrapper.get('[data-testid="subsite-apply-site-name"]').setValue('Instant Cloud')
    await wrapper.get('[data-testid="subsite-apply-reason"]').setValue('Immediate launch')
    await wrapper.get('[data-testid="subsite-apply-form"]').trigger('submit')
    await flushPromises()

    expect(showSuccessMock).toHaveBeenCalledWith('subsiteApply.alerts.submitAutoApproved')
    expect(refreshSubsiteOwnerAccessMock).toHaveBeenCalledWith(true)
    expect(wrapper.find('[data-testid="subsite-apply-owns-subsite"]').exists()).toBe(true)
    wrapper.unmount()
  })
})
