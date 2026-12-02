import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import RedeemView from '../RedeemView.vue'
import Select from '@/components/common/Select.vue'

const { redeem, getHistory, refreshUser, fetchActiveSubscriptions, showError, showWarning, showSuccess, authStoreState } = vi.hoisted(() => ({
  redeem: vi.fn(),
  getHistory: vi.fn(),
  refreshUser: vi.fn(),
  fetchActiveSubscriptions: vi.fn(),
  showError: vi.fn(),
  showWarning: vi.fn(),
  showSuccess: vi.fn(),
  authStoreState: { instance: null as any },
}))

vi.mock('@/api', () => ({
  redeemAPI: { redeem, getHistory },
  authAPI: { getPublicSettings: vi.fn().mockResolvedValue({}) },
}))
// The key-rotation gate is a separate concern (its own spec); page specs only
// need a stable, non-required gate so the page renders normally.
const keyRotationGateMock = vi.hoisted(() => ({ requiredRef: null as any, statusRef: null as any }))
vi.mock('@/composables/useKeyRotationGate', async () => {
  const { ref } = await import('vue')
  keyRotationGateMock.requiredRef = ref(false)
  keyRotationGateMock.statusRef = ref(null)
  return {
    useKeyRotationGate: () => ({
      required: keyRotationGateMock.requiredRef,
      status: keyRotationGateMock.statusRef,
      refresh: vi.fn(),
    }),
    resetKeyRotationGate: vi.fn(),
    markKeyRotationRequired: vi.fn(),
    ensureKeyRotationGate: vi.fn(),
  }
})
// Keep the real code/reason matching so page specs can exercise a blocked response.
vi.mock('@/api/keyRotationGate', async () => {
  const codes = await vi.importActual<typeof import('@/api/keyRotationGateCodes')>('@/api/keyRotationGateCodes')
  return {
    ...codes,
    isKeyRotationRequiredError: codes.isKeyRotationRequiredPayload,
    keyRotationGateAPI: { getStatus: vi.fn() },
  }
})
vi.mock('@/stores/auth', async () => {
  const { reactive } = await import('vue')
  const state = reactive({ user: { balance: 10, concurrency: 2 }, refreshUser })
  authStoreState.instance = state
  return { useAuthStore: () => state }
})
vi.mock('@/stores/subscriptions', () => ({
  useSubscriptionStore: () => ({ fetchActiveSubscriptions }),
}))
vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showError, showWarning, showSuccess }),
}))
vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

const mountedWrappers: VueWrapper[] = []
const mountRedeemView = () => {
  const wrapper = mount(RedeemView, {
    attachTo: document.body,
    global: {
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        Icon: true,
        // Rendered for real in KeyRotationGateNotice.spec; here only its presence matters
        // (the real UButton needs a router that this page spec does not install).
        KeyRotationGateNotice: { template: '<div data-testid="key-rotation-gate-notice"><button data-testid="key-rotation-gate-action" /></div>' },
      },
    },
  })
  mountedWrappers.push(wrapper)
  return wrapper
}

async function submitCode() {
  const wrapper = mountRedeemView()
  await flushPromises()
  await wrapper.get('input#code').setValue(' REDEEM-CODE ')
  await wrapper.get('form').trigger('submit')
  await flushPromises()
  return wrapper
}

describe('RedeemView refresh after redemption', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    for (const request of [redeem, getHistory, refreshUser, fetchActiveSubscriptions]) request.mockReset()
    if (authStoreState.instance) authStoreState.instance.user = { balance: 10, concurrency: 2 }
    redeem.mockResolvedValue({ type: 'balance', value: 20, id: 1, code: 'REDEEM-CODE', status: 'used' })
    getHistory.mockResolvedValue({ items: [], total: 0 })
    refreshUser.mockImplementation(async () => {
      const refreshed = { ...authStoreState.instance.user, balance: 30, concurrency: 2 }
      authStoreState.instance.user = refreshed
      return refreshed
    })
    fetchActiveSubscriptions.mockResolvedValue([])
    vi.spyOn(console, 'error').mockImplementation(() => {})
  })

  afterEach(() => {
    for (const wrapper of mountedWrappers.splice(0)) wrapper.unmount()
    vi.restoreAllMocks()
  })

  it.each(['balance', 'concurrency', 'subscription'])(
    'keeps a successful %s redemption when profile refresh fails', async (type) => {
      redeem.mockResolvedValue({ type, value: 20, id: 1, code: 'REDEEM-CODE', status: 'used' })
      refreshUser.mockRejectedValue({ status: 503, message: 'Service unavailable' })
      // Backend only ever returns a mask for history rows: real plaintext is
      // shown once at generation time and never again.
      getHistory.mockResolvedValueOnce({ items: [], total: 0 }).mockResolvedValueOnce({ total: 1, items: [{
        id: 1, code: 'REDEEM****', type, value: 20, used_at: '2026-03-08T00:00:00Z',
      }] })

      const wrapper = await submitCode()

      expect(redeem).toHaveBeenCalledWith('REDEEM-CODE')
      expect(showError).not.toHaveBeenCalled()
      if (type === 'subscription') {
        expect(refreshUser).not.toHaveBeenCalled()
        expect(showWarning).not.toHaveBeenCalledWith('redeem.userRefreshFailed')
      } else {
        expect(showWarning).toHaveBeenCalledWith('redeem.userRefreshFailed')
      }
      expect(showSuccess).toHaveBeenCalledWith('redeem.codeRedeemSuccess')
      expect(document.body.textContent).toContain('redeem.redeemSuccess')
      expect(document.body.textContent).not.toContain('redeem.failedToRedeem')
      expect(document.body.textContent).not.toContain('redeem.newBalance')
      expect(document.body.textContent).not.toContain('redeem.newConcurrency')
      expect((wrapper.get('input#code').element as HTMLInputElement).value).toBe('')
      expect((wrapper.get('input#code').element as HTMLInputElement).disabled).toBe(false)
      expect(getHistory).toHaveBeenCalledTimes(2)
      expect(wrapper.text()).toContain('REDEEM****')
      if (type === 'subscription') {
        expect(fetchActiveSubscriptions).toHaveBeenCalledWith(true)
      } else {
        expect(fetchActiveSubscriptions).not.toHaveBeenCalled()
      }
      wrapper.unmount()
    }
  )

  it('submits one redemption flight for rapid duplicate submits and opens the typed result modal', async () => {
    refreshUser.mockImplementationOnce(async () => {
      const refreshed = { balance: 10, concurrency: 5 }
      authStoreState.instance.user = refreshed
      return refreshed
    })
    let resolveRedeem!: (value: unknown) => void
    redeem.mockImplementationOnce(() => new Promise((resolve) => { resolveRedeem = resolve }))
    const wrapper = mountRedeemView()
    await flushPromises()
    await wrapper.get('input#code').setValue('REDEEM-CODE')
    await wrapper.get('form').trigger('submit')
    await wrapper.get('form').trigger('submit')
    expect(redeem).toHaveBeenCalledTimes(1)
    expect((wrapper.get('input#code').element as HTMLInputElement).disabled).toBe(true)
    expect(wrapper.get('[data-testid="redeem-submit"]').attributes('disabled')).toBeDefined()

    resolveRedeem({ type: 'concurrency', value: 3, id: 1, code: 'REDEEM-CODE', status: 'used' })
    await flushPromises()

    expect(document.body.querySelector('[data-testid="redeem-result-modal-content"]')).not.toBeNull()
    expect(document.body.textContent).toContain('redeem.concurrencyChange')
    expect(document.body.textContent).toContain('+3')
    expect(document.body.textContent).toContain('redeem.newConcurrency')
    expect(authStoreState.instance.user.concurrency).toBe(5)
    expect((wrapper.get('input#code').element as HTMLInputElement).value).toBe('')
    expect(refreshUser).toHaveBeenCalledOnce()
    wrapper.unmount()
  })

  it('labels a negative concurrency result as a reduction rather than a cash credit', async () => {
    redeem.mockResolvedValue({ type: 'concurrency', value: -1, id: 1, code: 'REDEEM-CODE', status: 'used' })
    refreshUser.mockResolvedValue({ balance: 10, concurrency: 1 })
    const wrapper = await submitCode()

    expect(document.body.textContent).toContain('redeem.concurrencyReduced')
    expect(document.body.textContent).toContain('-1')
    expect(document.body.textContent).toContain('redeem.newConcurrency')
    expect(document.body.textContent).toContain('1')
    expect(document.body.textContent).not.toContain('redeem.balanceChange')
    expect(document.body.textContent).not.toContain('$20.00')
    wrapper.unmount()
  })

  it('pages on the server, changes size, and resets page and total after redeeming', async () => {
    getHistory.mockResolvedValue({ items: [], total: 101 })
    const wrapper = mountRedeemView()
    await flushPromises()
    const button = (text: string) => wrapper.findAll('button').find(b => b.text() === text)!
    expect(getHistory).toHaveBeenLastCalledWith(1, 20)
    expect(button('pagination.previous').attributes('disabled')).toBeDefined()
    await button('pagination.next').trigger('click')
    await flushPromises()
    expect(getHistory).toHaveBeenLastCalledWith(2, 20)
    await button('pagination.previous').trigger('click')
    await flushPromises()
    expect(getHistory).toHaveBeenLastCalledWith(1, 20)
    const pageSizeSelect = () => wrapper.findComponent(Select)
    expect(pageSizeSelect().props('options')).toEqual([
      { value: 20, label: '20' },
      { value: 50, label: '50' },
      { value: 100, label: '100' }
    ])
    pageSizeSelect().vm.$emit('update:modelValue', 50)
    pageSizeSelect().vm.$emit('change', 50)
    await flushPromises()
    expect(getHistory).toHaveBeenLastCalledWith(1, 50)
    pageSizeSelect().vm.$emit('update:modelValue', 100)
    pageSizeSelect().vm.$emit('change', 100)
    await flushPromises()
    await button('pagination.next').trigger('click')
    await flushPromises()
    expect(getHistory).toHaveBeenLastCalledWith(2, 100)
    expect(button('pagination.next').attributes('disabled')).toBeDefined()
    getHistory.mockResolvedValue({ items: [], total: 102 })
    await wrapper.get('input#code').setValue('NEW-CODE')
    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(getHistory).toHaveBeenLastCalledWith(1, 100)
    expect(wrapper.text()).toContain('102')
    expect(button('pagination.previous').attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })

  it('restores the loaded size and keeps rows and navigation usable after a size request fails', async () => {
    const item = { id: 1, code: 'OLD-ROWS', type: 'balance', value: 20, used_at: '2026-03-08T00:00:00Z' }
    getHistory.mockResolvedValue({ items: [item], total: 61 })
    const wrapper = mountRedeemView()
    await flushPromises()
    const button = (text: string) => wrapper.findAll('button').find(b => b.text() === text)!
    await button('pagination.next').trigger('click')
    await flushPromises()
    let rejectRequest!: (error: Error) => void
    getHistory.mockImplementationOnce(() => new Promise((_resolve, reject) => { rejectRequest = reject }))
    const pageSizeSelect = () => wrapper.findComponent(Select)
    pageSizeSelect().vm.$emit('update:modelValue', 50)
    pageSizeSelect().vm.$emit('change', 50)
    await flushPromises()
    expect(getHistory).toHaveBeenLastCalledWith(1, 50)
    expect(button('pagination.next').attributes('disabled')).toBeDefined()
    rejectRequest(new Error('Network error'))
    await flushPromises()
    expect(pageSizeSelect().props('modelValue')).toBe(20)
    expect(wrapper.text()).toContain('OLD-ROWS')
    expect(wrapper.text()).toContain('61')
    expect(button('pagination.previous').attributes('disabled')).toBeUndefined()
    expect(button('pagination.next').attributes('disabled')).toBeUndefined()
    expect(showError).toHaveBeenCalledWith('redeem.historyLoadFailed')
    await button('pagination.next').trigger('click')
    await flushPromises()
    expect(getHistory).toHaveBeenLastCalledWith(3, 20)
    pageSizeSelect().vm.$emit('update:modelValue', 50)
    pageSizeSelect().vm.$emit('change', 50)
    await flushPromises()
    expect(getHistory).toHaveBeenLastCalledWith(1, 50)
    expect(pageSizeSelect().props('modelValue')).toBe(50)
    expect(button('pagination.previous').attributes('disabled')).toBeDefined()
    wrapper.unmount()
  })

  it.each(['success', 'failure'])('ignores a stale history %s after a newer size request succeeds', async (outcome) => {
    let resolveOld!: (value: unknown) => void
    let rejectOld!: (error: Error) => void
    getHistory.mockImplementationOnce(() => new Promise((resolve, reject) => {
      resolveOld = resolve
      rejectOld = reject
    }))
    const wrapper = mountRedeemView()
    getHistory.mockResolvedValue({ items: [{
      id: 2, code: 'NEW-ROWS', type: 'balance', value: 30, used_at: '2026-03-08T00:00:00Z',
    }], total: 61 })
    // Force overlapping requests to exercise responses arriving out of order.
    const pageSizeSelect = () => wrapper.findComponent(Select)
    pageSizeSelect().vm.$emit('update:modelValue', 50)
    pageSizeSelect().vm.$emit('change', 50)
    await flushPromises()
    const button = (text: string) => wrapper.findAll('button').find(b => b.text() === text)!
    await button('pagination.next').trigger('click')
    await flushPromises()
    expect(getHistory).toHaveBeenLastCalledWith(2, 50)
    if (outcome === 'success') {
      resolveOld({ items: [], total: 0 })
    } else {
      rejectOld(new Error('Stale network error'))
    }
    await flushPromises()
    expect(pageSizeSelect().props('modelValue')).toBe(50)
    expect(wrapper.text()).toContain('NEW-ROWS')
    expect(wrapper.text()).toContain('61')
    expect(button('pagination.previous').attributes('disabled')).toBeUndefined()
    expect(button('pagination.next').attributes('disabled')).toBeDefined()
    expect(pageSizeSelect().props('disabled')).toBe(false)
    expect(showError).not.toHaveBeenCalled()
    await button('pagination.previous').trigger('click')
    await flushPromises()
    expect(getHistory).toHaveBeenLastCalledWith(1, 50)
    wrapper.unmount()
  })

  it('disables both paging buttons for empty history', async () => {
    const wrapper = await submitCode()
    for (const button of wrapper.findAll('button').filter(b => b.text().startsWith('pagination.'))) {
      expect(button.attributes('disabled')).toBeDefined()
    }
    wrapper.unmount()
  })

  it('finishes normally without a warning when profile refresh succeeds', async () => {
    const wrapper = await submitCode()

    expect(refreshUser).toHaveBeenCalledOnce()
    expect(showWarning).not.toHaveBeenCalled()
    expect(showError).not.toHaveBeenCalled()
    expect(showSuccess).toHaveBeenCalledWith('redeem.codeRedeemSuccess')
    expect(document.body.textContent).toContain('redeem.balanceChange')
    expect(document.body.textContent).toContain('+$20.00')
    expect(document.body.textContent).toContain('$30.00')
    expect(authStoreState.instance.user.balance).toBe(30)
    expect((wrapper.get('input#code').element as HTMLInputElement).value).toBe('')
    wrapper.unmount()
  })

  it('preserves the existing subscription refresh warning after successful redemption', async () => {
    redeem.mockResolvedValue({ type: 'subscription', value: 20, id: 1, code: 'REDEEM-CODE', status: 'used' })
    fetchActiveSubscriptions.mockRejectedValue(new Error('Network Error'))
    const wrapper = await submitCode()

    expect(showWarning).toHaveBeenCalledWith('redeem.subscriptionRefreshFailed')
    expect(showError).not.toHaveBeenCalled()
    expect(showSuccess).toHaveBeenCalledWith('redeem.codeRedeemSuccess')
    expect(getHistory).toHaveBeenCalledTimes(2)
    wrapper.unmount()
  })

  it('reports subscription group and duration without presenting a cash amount', async () => {
    redeem.mockResolvedValue({
      type: 'subscription', value: 14, validity_days: 14, group_id: 42,
      id: 1, code: 'REDEEM-CODE', status: 'used',
    })
    const wrapper = await submitCode()

    expect(document.body.textContent).toContain('redeem.subscriptionAssigned')
    expect(document.body.textContent).toContain('redeem.subscriptionGroup #42')
    expect(document.body.textContent).toContain('redeem.subscriptionDays')
    expect(document.body.textContent).not.toContain('redeem.balanceChange')
    expect(document.body.textContent).not.toContain('$20.00')
    expect(fetchActiveSubscriptions).toHaveBeenCalledWith(true)
    wrapper.unmount()
  })

  it('reports a negative balance redemption as a deduction and reflects its applied balance delta', async () => {
    redeem.mockResolvedValue({ type: 'balance', value: -2.5, id: 1, code: 'REDEEM-CODE', status: 'used' })
    refreshUser.mockResolvedValue({ balance: 7.5, concurrency: 2 })
    const wrapper = await submitCode()

    expect(document.body.textContent).toContain('redeem.balanceDeducted')
    expect(document.body.textContent).toContain('-$2.50')
    expect(document.body.textContent).toContain('$7.50')
    expect(document.body.textContent).not.toContain('redeem.balanceChange')
    wrapper.unmount()
  })

  it('shows the confirmed credit immediately but only publishes a balance confirmed by the server', async () => {
    let resolveRefresh!: (value: unknown) => void
    refreshUser.mockImplementationOnce(() => new Promise((resolve) => { resolveRefresh = resolve }))
    const wrapper = await submitCode()

    expect(document.body.querySelector('[data-testid="redeem-result-modal-content"]')).not.toBeNull()
    expect(document.body.textContent).toContain('+$20.00')
    expect(document.body.textContent).not.toContain('redeem.newBalance')
    expect(authStoreState.instance.user.balance).toBe(10)
    expect(wrapper.get('[data-testid="redeem-submit"]').attributes('disabled')).toBeDefined()

    // Concurrent spending means the server total need not equal cached balance + credit.
    authStoreState.instance.user = { balance: 28.5, concurrency: 2 }
    resolveRefresh({ balance: 28.5, concurrency: 2 })
    await flushPromises()
    expect(document.body.textContent).toContain('$28.50')
    expect(document.body.textContent).not.toContain('$30.00')
    expect(authStoreState.instance.user.balance).toBe(28.5)
    wrapper.unmount()
  })

  it('keeps the code and reports failure when the redemption request itself fails', async () => {
    redeem.mockRejectedValue({ status: 400, message: 'Invalid code' })
    const wrapper = await submitCode()

    expect(showError).toHaveBeenCalledWith('redeem.redeemFailed')
    expect(wrapper.text()).toContain('redeem.failedToRedeem')
    expect(wrapper.text()).not.toContain('Code applied')
    expect(document.body.querySelector('[data-testid="redeem-result-modal-content"]')).toBeNull()
    expect((wrapper.get('input#code').element as HTMLInputElement).value).toBe(' REDEEM-CODE ')
    expect(refreshUser).not.toHaveBeenCalled()
    expect(fetchActiveSubscriptions).not.toHaveBeenCalled()
    expect(getHistory).toHaveBeenCalledOnce()
    expect(showSuccess).not.toHaveBeenCalled()
    expect(showWarning).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('keeps the layout reserved and allows a retry after a failed redemption', async () => {
    redeem.mockRejectedValueOnce({ response: { data: { detail: 'Invalid code' } } })
      .mockResolvedValueOnce({ type: 'balance', value: 5, id: 1, code: 'REDEEM-CODE', status: 'used' })
    const wrapper = mountRedeemView()
    await flushPromises()
    const errorRegion = wrapper.get('[aria-live="polite"]')
    const reservedHeightClass = errorRegion.classes().find((name) => name.startsWith('min-h-'))
    await wrapper.get('input#code').setValue('REDEEM-CODE')
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(redeem).toHaveBeenCalledTimes(1)
    expect(wrapper.get('[aria-live="polite"]').classes()).toContain(reservedHeightClass)
    expect((wrapper.get('input#code').element as HTMLInputElement).value).toBe('REDEEM-CODE')
    expect(document.body.querySelector('[data-testid="redeem-result-modal-content"]')).toBeNull()

    await wrapper.get('form').trigger('submit')
    await flushPromises()
    expect(redeem).toHaveBeenCalledTimes(2)
    expect(document.body.querySelector('[data-testid="redeem-result-modal-content"]')).not.toBeNull()
    expect((wrapper.get('input#code').element as HTMLInputElement).value).toBe('')
    wrapper.unmount()
  })

  it('keeps loaded history rows visible while refreshing after a successful redemption', async () => {
    // History rows render the mask only: the backend never returns plaintext.
    const row = { id: 1, code: 'PREVIOUS****', type: 'balance', value: 4, used_at: '2026-03-08T00:00:00Z' }
    getHistory.mockResolvedValueOnce({ items: [row], total: 1 })
    let resolveHistory!: (value: unknown) => void
    getHistory.mockImplementationOnce(() => new Promise((resolve) => { resolveHistory = resolve }))
    const wrapper = await submitCode()

    expect(wrapper.get('[data-testid="redeem-history"]').attributes('aria-busy')).toBe('true')
    expect(wrapper.get('[data-testid="redeem-history"]').text()).toContain('PREVIOUS****')
    expect(document.body.querySelector('[data-testid="redeem-result-modal-content"]')).not.toBeNull()
    expect(redeem).toHaveBeenCalledTimes(1)

    resolveHistory({ items: [row], total: 2 })
    await flushPromises()
    expect(wrapper.get('[data-testid="redeem-history"]').attributes('aria-busy')).toBe('false')
    expect(wrapper.get('[data-testid="redeem-history"]').text()).toContain('PREVIOUS****')
    wrapper.unmount()
  })

  it('keeps a confirmed redemption successful when only the history refresh fails', async () => {
    getHistory.mockResolvedValueOnce({ items: [], total: 0 }).mockRejectedValueOnce(new Error('History unavailable'))
    const wrapper = await submitCode()

    expect(document.body.querySelector('[data-testid="redeem-result-modal-content"]')).not.toBeNull()
    expect((wrapper.get('input#code').element as HTMLInputElement).value).toBe('')
    expect(showSuccess).toHaveBeenCalledWith('redeem.codeRedeemSuccess')
    expect(showError).toHaveBeenCalledWith('redeem.historyLoadFailed')
    expect(showError).not.toHaveBeenCalledWith('redeem.redeemFailed')
    wrapper.unmount()
  })
})

describe('RedeemView key rotation gate', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    for (const request of [redeem, getHistory, refreshUser, fetchActiveSubscriptions]) request.mockReset()
    getHistory.mockResolvedValue({ items: [], total: 0 })
    vi.spyOn(console, 'error').mockImplementation(() => {})
  })

  afterEach(() => {
    for (const wrapper of mountedWrappers.splice(0)) wrapper.unmount()
    keyRotationGateMock.requiredRef.value = false
    keyRotationGateMock.statusRef.value = null
    vi.restoreAllMocks()
  })

  it('replaces the redeem form with the remediation card when blocked', async () => {
    keyRotationGateMock.requiredRef.value = true
    keyRotationGateMock.statusRef.value = {
      enabled: true,
      required: true,
      cutoff: '2026-11-21T00:00:00+08:00',
      active_key_count: 2,
      compliant_key_count: 0,
      pending_key_count: 2,
      reason: 'rotation_required',
      error_code: 'KEY_ROTATION_REQUIRED',
      remediation_path: '/keys',
    }
    const wrapper = mountRedeemView()
    await flushPromises()

    expect(wrapper.find('[data-testid="key-rotation-gate-notice"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="key-rotation-gate-action"]').exists()).toBe(true)
    expect(wrapper.find('form').exists()).toBe(false)
  })

  it('does not report a business failure when the redeem call is blocked by the gate', async () => {
    redeem.mockRejectedValue({
      status: 403,
      reason: 'KEY_ROTATION_REQUIRED',
      metadata: { error_code: 'KEY_ROTATION_REQUIRED' },
    })
    const wrapper = await submitCode()

    expect(redeem).toHaveBeenCalledTimes(1)
    expect(showError).not.toHaveBeenCalledWith('redeem.redeemFailed')
    expect(wrapper.text()).not.toContain('redeem.redeemFailed')
  })

  it('does not toast a history load failure when the gate blocks the history read', async () => {
    getHistory.mockRejectedValue({
      status: 403,
      reason: 'KEY_ROTATION_REQUIRED',
      metadata: { error_code: 'KEY_ROTATION_REQUIRED' },
    })
    mountRedeemView()
    await flushPromises()

    expect(showError).not.toHaveBeenCalledWith('redeem.historyLoadFailed')
  })
})

describe('RedeemView balance history and negative balance', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    for (const request of [redeem, getHistory, refreshUser, fetchActiveSubscriptions]) request.mockReset()
    if (authStoreState.instance) authStoreState.instance.user = { balance: 10, concurrency: 2 }
    redeem.mockResolvedValue({ type: 'balance', value: 20, id: 1, code: 'REDEEM-CODE', status: 'used' })
    getHistory.mockResolvedValue({ items: [], total: 0 })
    refreshUser.mockImplementation(async () => authStoreState.instance.user)
    fetchActiveSubscriptions.mockResolvedValue([])
    vi.spyOn(console, 'error').mockImplementation(() => {})
  })

  afterEach(() => {
    for (const wrapper of mountedWrappers.splice(0)) wrapper.unmount()
    vi.restoreAllMocks()
  })

  it('explains a negative balance instead of leaving a bare minus sign', async () => {
    authStoreState.instance.user = { balance: -4.7, concurrency: 2 }

    const wrapper = mountRedeemView()
    await flushPromises()

    const notice = wrapper.get('[data-testid="negative-balance-notice"]')
    expect(notice.text()).toContain('redeem.negativeBalanceTitle')
    expect(notice.text()).toContain('redeem.negativeBalanceNotice')
  })

  it('does not show the negative-balance notice for a normal balance', async () => {
    const wrapper = mountRedeemView()
    await flushPromises()

    expect(wrapper.find('[data-testid="negative-balance-notice"]').exists()).toBe(false)
  })

  it('shows a chain claw-back as a negative balance row with its reason, not as a redeem code', async () => {
    getHistory.mockResolvedValueOnce({
      total: 1,
      items: [{
        id: 9, code: '****', type: 'crypto_revoke', value: -6.7, status: 'used',
        used_at: '2026-11-22T10:00:30Z', created_at: '2026-11-22T10:00:30Z',
        notes: '链上充值未最终确认已回滚'
      }]
    })

    const wrapper = mountRedeemView()
    await flushPromises()

    const history = wrapper.get('[data-testid="redeem-history"]')
    expect(history.text()).toContain('redeem.balanceRevokedCrypto')
    expect(history.text()).toContain('-$6.70')
    expect(history.text()).toContain('链上充值未最终确认已回滚')
    // The synthetic ledger row has no redeem code; never render a bare mask.
    expect(history.text()).not.toContain('****')
  })

  it('localizes REDEEM_CODE_SUBSITE_MISMATCH from API interceptor error reason', async () => {
    redeem.mockRejectedValueOnce({
      status: 400,
      code: 400,
      reason: 'REDEEM_CODE_SUBSITE_MISMATCH',
      message: 'Redeem code belongs to another subsite',
    })
    const wrapper = await submitCode()

    expect(wrapper.text()).toContain('redeem.errors.REDEEM_CODE_SUBSITE_MISMATCH')
    expect(wrapper.text()).not.toContain('Redeem code belongs to another subsite')
    expect(showError).toHaveBeenCalledWith('redeem.errors.REDEEM_CODE_SUBSITE_MISMATCH')
    wrapper.unmount()
  })

  it('displays authoritative new_balance from POST /redeem immediately even if /auth/me refresh fails', async () => {
    authStoreState.instance.user = { balance: 0, concurrency: 2 }
    redeem.mockResolvedValueOnce({
      type: 'balance',
      value: 10,
      new_balance: 10,
      id: 72128,
      code: 'REDE****',
      status: 'used',
    })
    refreshUser.mockRejectedValueOnce(new Error('temporary refresh timeout'))

    const wrapper = await submitCode()
    const modal = document.body.querySelector('[data-testid="redeem-result-modal-content"]')
    expect(modal).not.toBeNull()
    expect(modal?.textContent).toContain('+$10.00')
    expect(modal?.textContent).toContain('$10.00')
    expect(modal?.textContent).not.toContain('$0.00')
    expect(refreshUser).toHaveBeenCalledWith({ force: true, bypassInflight: true })
    wrapper.unmount()
  })

  it('displays authoritative new_concurrency from POST /redeem immediately', async () => {
    authStoreState.instance.user = { balance: 0, concurrency: 2 }
    redeem.mockResolvedValueOnce({
      type: 'concurrency',
      value: 5,
      new_concurrency: 7,
      id: 72129,
      code: 'CONC****',
      status: 'used',
    })
    refreshUser.mockResolvedValueOnce({ balance: 0, concurrency: 7 })

    const wrapper = await submitCode()
    const modal = document.body.querySelector('[data-testid="redeem-result-modal-content"]')
    expect(modal).not.toBeNull()
    expect(modal?.textContent).toContain('+5')
    expect(modal?.textContent).toContain('7')
    wrapper.unmount()
  })

  it('redeems subsite_bonus code, shows subsite bonus wallet & isolation banner, and refreshes user', async () => {
    authStoreState.instance.user = { balance: 10, concurrency: 2, is_subsite_user: true, subsite_bonus_balance: 5 }
    redeem.mockResolvedValueOnce({
      type: 'subsite_bonus',
      value: 15,
      new_subsite_bonus_balance: 20,
      subsite_id: 101,
      id: 72130,
      code: 'BONUS-15',
      status: 'used',
    })
    getHistory.mockResolvedValue({
      items: [{ id: 88, code: 'BONUS-15', type: 'subsite_bonus', value: 15, used_at: '2026-03-08T00:00:00Z' }],
      total: 1,
    })
    refreshUser.mockResolvedValueOnce({ balance: 10, concurrency: 2, is_subsite_user: true, subsite_bonus_balance: 20 })

    const wrapper = await submitCode()
    expect(wrapper.find('[data-testid="redeem-subsite-bonus-balance"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="redeem-subsite-bonus-banner"]').exists()).toBe(true)
    const modal = document.body.querySelector('[data-testid="redeem-result-modal-content"]')
    expect(modal?.textContent).toContain('redeem.subsiteBonusAdded')
    expect(modal?.textContent).toContain('+$15.00')
    expect(modal?.textContent).toContain('$20.00')
    expect(wrapper.get('[data-testid="redeem-history"]').text()).toContain('redeem.subsiteBonusAdded')
    wrapper.unmount()
  })

  it('hides bonus wallet card and isolation banner for zero-bonus subsite users without bonus history', async () => {
    authStoreState.instance.user = { balance: 10, concurrency: 2, is_subsite_user: true, subsite_bonus_balance: 0 }
    getHistory.mockResolvedValue({ items: [], total: 0 })

    const wrapper = mountRedeemView()
    await flushPromises()

    expect(wrapper.find('[data-testid="redeem-subsite-bonus-balance"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="redeem-subsite-bonus-banner"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('redeem.codeRuleSubsiteBonus')
    wrapper.unmount()
  })
})
