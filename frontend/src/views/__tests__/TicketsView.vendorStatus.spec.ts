import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import zhTickets from '@/i18n/locales/zh/tickets'
import zhVendorStatus from '@/i18n/locales/zh/vendorStatus'
import { buildFallbackVendorStatusSnapshot, type VendorStatusSnapshot } from '@/api/vendorStatusCatalog'

const mocks = vi.hoisted(() => ({
  list: vi.fn(),
  stats: vi.fn(),
  detail: vi.fn(),
  read: vi.fn(),
  reply: vi.fn(),
  update: vi.fn(),
  create: vi.fn(),
  proactiveCreate: vi.fn(),
  uploadAttachment: vi.fn(),
  deletePendingAttachment: vi.fn(),
  fetchAttachmentBlob: vi.fn(),
  getVendorStatus: vi.fn(),
  showError: vi.fn(),
  showSuccess: vi.fn(),
}))

vi.mock('@/api/tickets', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/api/tickets')>()),
  ticketsAPI: () => mocks,
}))

vi.mock('@/api/vendorStatus', async (importOriginal) => ({
  ...(await importOriginal<typeof import('@/api/vendorStatus')>()),
  getVendorStatus: (...args: unknown[]) => mocks.getVendorStatus(...args),
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError: mocks.showError,
    showSuccess: mocks.showSuccess,
    cachedPublicSettings: { payment_enabled: true, crypto_enabled: false },
  }),
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({
    user: { id: 9, role: 'user', balance: 50 },
    isAdmin: false,
    isSimpleMode: false,
  }),
}))

import { resetVendorStatusCacheForTest } from '@/composables/useVendorStatus'
import TicketsView from '../TicketsView.vue'

let wrapper: VueWrapper | undefined

describe('TicketsView vendor status guidance', () => {
  beforeEach(() => {
    vi.resetAllMocks()
    resetVendorStatusCacheForTest()

    mocks.list.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 1 })
    mocks.stats.mockResolvedValue({
      total: 0,
      open: 0,
      in_progress: 0,
      waiting_user: 0,
      resolved: 0,
      closed: 0,
      unread: 0,
      can_create: true,
      next_create_at: null,
    })

    const snap: VendorStatusSnapshot = buildFallbackVendorStatusSnapshot()
    snap.updated_at = '2026-12-01T12:00:00Z'
    snap.vendors = snap.vendors.map((v) =>
      v.id === 'anthropic' ? { ...v, status: 'outage', incident_title: 'Claude API outage' } : v,
    )
    snap.active_incident_count = 1
    mocks.getVendorStatus.mockResolvedValue(snap)
  })

  afterEach(() => {
    wrapper?.unmount()
    wrapper = undefined
  })

  it('shows active incident hint inside new ticket modal and opens vendor drawer without losing draft', async () => {
    const i18n = createI18n({
      legacy: false,
      locale: 'zh',
      messages: {
        zh: { ...zhTickets, ...zhVendorStatus, common: { email: '邮箱' } },
      },
    })
    const router = createRouter({
      history: createMemoryHistory(),
      routes: [{ path: '/tickets/:id?', component: { template: '<div />' } }],
    })
    await router.push('/tickets')
    await router.isReady()

    wrapper = mount(TicketsView, {
      props: { admin: false },
      global: {
        plugins: [router, i18n],
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          Select: { props: ['options', 'modelValue'], template: '<div class="stub-select" />' },
          BaseDialog: {
            props: ['show', 'title'],
            template: '<div v-if="show" class="stub-dialog" :data-dialog-title="title"><slot /><slot name="footer" /></div>',
          },
          ConfirmDialog: { template: '<div />' },
          TicketTimeline: { template: '<div />' },
          UButton: {
            props: ['label'],
            emits: ['click'],
            template: '<button type="button" @click="$emit(\'click\')">{{ label }}<slot /></button>',
          },
          UIcon: true,
        },
      },
    })
    await flushPromises()

    // Open New Ticket modal
    await wrapper.get('[data-testid="tickets-new-button"]').trigger('click')
    await flushPromises()

    // Type draft subject & content
    await wrapper.get('#ticket-subject').setValue('Claude API 500 timeout')
    await wrapper.get('#ticket-content').setValue('Request failed at 20:00')

    // Guidance strip mentions active Anthropic outage
    const hint = wrapper.get('[data-testid="tickets-vendor-status-hint"]')
    expect(hint.text()).toContain('Anthropic (Claude)')

    // Click to open VendorStatusDrawer
    await wrapper.get('[data-testid="tickets-open-vendor-status"]').trigger('click')
    await flushPromises()

    // VendorStatusDrawer is open AND New Ticket modal draft is still intact!
    expect(wrapper.find('[data-testid="vendor-status-drawer"]').exists()).toBe(true)
    expect((wrapper.get('#ticket-subject').element as HTMLInputElement).value).toBe('Claude API 500 timeout')
    expect((wrapper.get('#ticket-content').element as HTMLTextAreaElement).value).toBe('Request failed at 20:00')
  })
})
