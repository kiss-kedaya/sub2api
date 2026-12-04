import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createMemoryHistory, createRouter } from 'vue-router'
import UserOrdersView from '../UserOrdersView.vue'
import Pagination from '@/components/common/Pagination.vue'

const api = vi.hoisted(() => ({ getMyOrders: vi.fn(), getRefundEligibleProviders: vi.fn() }))
const redeemApi = vi.hoisted(() => ({ getHistory: vi.fn() }))
vi.mock('@/api/payment', () => ({ paymentAPI: api }))
vi.mock('@/api/redeem', () => ({ redeemAPI: redeemApi }))
vi.mock('@/api/crypto', () => ({ getDepositHistory: vi.fn().mockResolvedValue([]) }))
vi.mock('@/api/usage', () => ({ usageAPI: { getDashboardStats: vi.fn().mockResolvedValue({ today_actual_cost: 0 }) } }))
vi.mock('@/api/client', () => ({ apiClient: { get: vi.fn().mockResolvedValue({ data: { items: [], total: 0 } }) } }))
const storesMock = vi.hoisted(() => ({
  app: {
    subsiteId: 0,
    isSubsite: false,
    showError: vi.fn(),
    showSuccess: vi.fn(),
    cachedPublicSettings: { payment_enabled: true, crypto_enabled: false, invoice_enabled: false },
  },
  auth: { user: null, isSimpleMode: false, isSubsiteUser: false, refreshUser: vi.fn() },
}))
vi.mock('@/stores', () => ({
  useAppStore: () => storesMock.app,
  useAuthStore: () => storesMock.auth,
}))
vi.mock('@/stores/app', () => ({
  useAppStore: () => storesMock.app,
}))
vi.mock('@/stores/auth', () => ({
  useAuthStore: () => storesMock.auth,
}))
// UButton renders through Nuxt UI's router-aware ULink, so we mount with a real memory router.
vi.mock('vue-i18n', async (importOriginal) => ({
  ...await importOriginal<typeof import('vue-i18n')>(),
  useI18n: () => ({ t: (key: string) => key })
}))
enableAutoUnmount(afterEach)

beforeEach(() => {
  vi.clearAllMocks()
  api.getMyOrders.mockResolvedValue({ data: { items: [], total: 100 } })
  api.getRefundEligibleProviders.mockResolvedValue({ data: { provider_instance_ids: [] } })
  redeemApi.getHistory.mockResolvedValue({ items: [], total: 0 })
})

async function openOrders() {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/orders', component: UserOrdersView },
      { path: '/:pathMatch(.*)*', component: { template: '<div />' } },
    ],
  })
  await router.push('/orders')
  await router.isReady()

  const wrapper = mount(UserOrdersView, {
    global: {
      plugins: [router],
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        BaseDialog: true, Icon: true, Pagination: true, teleport: true
      }
    }
  })
  await flushPromises()
  const orderPagination = wrapper.get('[data-testid="billing-recharges-section"]').getComponent(Pagination)
  orderPagination.vm.$emit('update:page', 4)
  await flushPromises()
  return wrapper
}

describe('order status filtering', () => {
  it('loads the first page with the selected status', async () => {
    const wrapper = await openOrders()
    const rechargesSection = wrapper.get('[data-testid="billing-recharges-section"]')
    const selectBtn = rechargesSection.get('[data-testid="billing-order-status-filter"] button')
    await selectBtn.trigger('click')
    await rechargesSection.findAll('[role="option"]').find(option => option.text() === 'payment.status.pending')!.trigger('click')
    await flushPromises()
    expect(api.getMyOrders).toHaveBeenLastCalledWith({ page: 1, page_size: 20, status: 'PENDING' })
    expect(rechargesSection.getComponent(Pagination).props('page')).toBe(1)
    expect(api.getMyOrders).toHaveBeenCalledTimes(4)
    const calls = vi.mocked(api.getMyOrders).mock.calls.map(([params]) => params)
    expect(calls.filter(params => params?.status !== 'COMPLETED')).toEqual([
      { page: 1, page_size: 20, status: undefined },
      { page: 4, page_size: 20, status: undefined },
      { page: 1, page_size: 20, status: 'PENDING' },
    ])
    expect(calls.filter(params => params?.status === 'COMPLETED')).toEqual([
      { page: 1, page_size: 20, status: 'COMPLETED' },
    ])
  })

  it('keeps the current page on manual refresh', async () => {
    const wrapper = await openOrders()
    await wrapper.get('[title="common.refresh"]').trigger('click')
    await flushPromises()
    expect(api.getMyOrders).toHaveBeenLastCalledWith({ page: 4, page_size: 20, status: undefined })
  })
})
