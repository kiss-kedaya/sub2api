import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { ref } from 'vue'
import { createMemoryHistory, createRouter } from 'vue-router'
import TicketsView from '../TicketsView.vue'
import type { TicketDetail } from '@/api/tickets'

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
  listSubsites: vi.fn(),
  showError: vi.fn(),
  showSuccess: vi.fn(),
}))

vi.mock('@/api/tickets', async (importOriginal) => ({
  ...await importOriginal<typeof import('@/api/tickets')>(),
  ticketsAPI: () => mocks,
}))

vi.mock('@/api/admin/subsites', () => ({
  listSubsites: mocks.listSubsites,
}))

vi.mock('@/stores/app', () => ({ useAppStore: () => mocks }))

vi.mock('vue-i18n', async (importOriginal) => ({
  ...await importOriginal<typeof import('vue-i18n')>(),
  useI18n: () => ({ t: (key: string) => key, locale: ref('zh') }),
}))

let wrapper: VueWrapper | undefined

function makeDetail(overrides: Partial<TicketDetail['ticket']> = {}): TicketDetail {
  const ts = '2026-12-18T06:00:00Z'
  const id = overrides.id ?? 100
  return {
    ticket: {
      id,
      user_id: 9,
      subject: 'Test ticket',
      contact: '',
      category: 'api',
      priority: 'normal',
      status: 'open',
      assignee_id: null,
      assignee_name: '',
      user_name: 'Tester',
      user_email: 'tester@example.test',
      created_at: ts,
      updated_at: ts,
      last_message_at: ts,
      last_message_preview: 'Hello',
      last_message_id: 10,
      unread_count: 0,
      ...overrides,
    },
    messages: [
      {
        id: 10,
        ticket_id: id,
        author_id: 9,
        author_role: 'user',
        author_name: 'Tester',
        content: 'How do I contact support?',
        kind: 'reply',
        created_at: ts,
      },
    ],
    has_more: false,
    requester: {
      id: 9,
      username: 'Tester',
      email: 'tester@example.test',
      balance: 50,
      status: 'active',
      created_at: ts,
      usage_stats_available: true,
      recharge_stats_available: true,
      today_tokens: 1000,
      today_cost: 0.25,
      recharged_14d: 100,
    },
  }
}

async function mountView(admin: boolean, path = admin ? '/admin/tickets' : '/tickets') {
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [{ path: '/:scope(admin/)?tickets/:id?', component: { template: '<div />' } }],
  })
  await router.push(path)
  await router.isReady()
  wrapper = mount(TicketsView, {
    props: { admin },
    global: {
      plugins: [router],
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        Select: {
          props: ['options', 'modelValue', 'size', 'disabled', 'searchable'],
          emits: ['update:modelValue'],
          template: '<div class="stub-select" />',
        },
        BaseDialog: {
          props: ['show'],
          template: '<div v-if="show" class="stub-dialog"><slot /><slot name="footer" /></div>',
        },
        ConfirmDialog: { template: '<div />' },
        TicketTimeline: {
          template: '<div class="stub-timeline" />',
          methods: { scrollToBottom: vi.fn(), capturePosition: vi.fn(), restorePosition: vi.fn() },
        },
      },
    },
  })
  await flushPromises()
  return { wrapper, router }
}

beforeEach(() => {
  vi.resetAllMocks()
  const mainDetail = makeDetail({ id: 101, subject: 'Main site question' })
  mocks.list.mockResolvedValue({ items: [mainDetail.ticket], total: 1, page: 1, page_size: 20, pages: 1 })
  mocks.stats.mockResolvedValue({ total: 1, open: 1, in_progress: 0, waiting_user: 0, resolved: 0, closed: 0, unread: 0, can_create: true })
  mocks.detail.mockResolvedValue(mainDetail)
  mocks.read.mockResolvedValue(undefined)
  mocks.reply.mockResolvedValue(mainDetail)
  mocks.listSubsites.mockResolvedValue({
    items: [{ id: 12, site_name: 'Alpha Station', domains: [{ domain: 'alpha.example.test', status: 'active', is_primary: true }] }],
    total: 1,
    page: 1,
    page_size: 100,
    pages: 1,
  })
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
})

describe('TicketsView admin main-site vs subsite isolation & reply guard', () => {
  it('defaults admin view to scope=main without fetching subsites and keeps main-site composer unlocked', async () => {
    const { wrapper: view } = await mountView(true, '/admin/tickets/101')

    expect(view.find('[data-testid="tickets-scope-bar"]').exists()).toBe(true)
    expect(view.get('[data-testid="tickets-scope-main"]').attributes('aria-selected')).toBe('true')
    expect(view.get('[data-testid="tickets-scope-subsite"]').attributes('aria-selected')).toBe('false')
    expect(mocks.list).toHaveBeenCalledWith(
      expect.objectContaining({ scope: 'main', subsite_id: undefined }),
      expect.any(AbortSignal),
    )
    expect(mocks.stats).toHaveBeenCalledWith(
      expect.any(AbortSignal),
      expect.objectContaining({ scope: 'main' }),
    )
    expect(mocks.listSubsites).not.toHaveBeenCalled()
    expect(view.find('[data-testid="ticket-subsite-warning"]').exists()).toBe(false)
    expect(view.find('[data-testid="ticket-subsite-reply-lock"]').exists()).toBe(false)
    expect(view.find('.ticket-composer').exists()).toBe(true)
  })

  it('switches to subsite tab, displays badges and warning banner, locks reply by default, and supports unlock/re-lock', async () => {
    const subDetail = makeDetail({
      id: 484,
      subject: '如何联系站长',
      subsite_id: 12,
      subsite_name: 'Alpha Station',
      subsite_domain: 'alpha.example.test',
    })
    const { wrapper: view } = await mountView(true, '/admin/tickets')

    mocks.list.mockResolvedValueOnce({ items: [subDetail.ticket], total: 1, page: 1, page_size: 20, pages: 1 })
    mocks.stats.mockResolvedValueOnce({ total: 1, open: 1, in_progress: 0, waiting_user: 0, resolved: 0, closed: 0, unread: 1 })
    mocks.detail.mockResolvedValue(subDetail)
    mocks.reply.mockResolvedValue(subDetail)

    await view.get('[data-testid="tickets-scope-subsite"]').trigger('click')
    await flushPromises()

    expect(mocks.list).toHaveBeenLastCalledWith(
      expect.objectContaining({ scope: 'subsite' }),
      expect.any(AbortSignal),
    )
    expect(mocks.stats).toHaveBeenLastCalledWith(
      expect.any(AbortSignal),
      expect.objectContaining({ scope: 'subsite' }),
    )
    expect(mocks.listSubsites).toHaveBeenCalledTimes(1)
    expect(view.find('[data-testid="tickets-subsite-filter"]').exists()).toBe(true)
    expect(view.find('[data-testid="ticket-list-subsite-badge"]').text()).toContain('#12 Alpha Station')

    await view.get('.ticket-list-item').trigger('click')
    await flushPromises()

    expect(view.find('[data-testid="ticket-detail-subsite-badge"]').exists()).toBe(true)
    expect(view.find('[data-testid="ticket-subsite-warning"]').exists()).toBe(true)
    expect(view.find('[data-testid="ticket-subsite-reply-lock"]').exists()).toBe(true)
    expect(view.find('.ticket-composer').exists()).toBe(false)

    // Unlocking opens the composer with an explicit warning strip and allows replying.
    await view.get('[data-testid="ticket-subsite-unlock-btn"]').trigger('click')
    await flushPromises()

    expect(view.find('[data-testid="ticket-subsite-reply-lock"]').exists()).toBe(false)
    expect(view.find('[data-testid="ticket-subsite-unlocked-bar"]').exists()).toBe(true)
    expect(view.find('.ticket-composer').exists()).toBe(true)

    await view.get('#ticket-reply').setValue('Platform admin intervention')
    await view.get('.ticket-composer').trigger('submit')
    await flushPromises()
    expect(mocks.reply).toHaveBeenCalledWith(484, expect.objectContaining({ content: 'Platform admin intervention' }))

    // Manual re-lock immediately restores the reply lock bar.
    await view.get('[data-testid="ticket-subsite-relock-btn"]').trigger('click')
    await flushPromises()
    expect(view.find('[data-testid="ticket-subsite-reply-lock"]').exists()).toBe(true)
    expect(view.find('.ticket-composer').exists()).toBe(false)
  })

  it('re-locks subsite reply guard when switching between subsite tickets', async () => {
    const subA = makeDetail({ id: 484, subsite_id: 12, subsite_name: 'Alpha Station' })
    const subB = makeDetail({ id: 485, subsite_id: 12, subsite_name: 'Alpha Station' })
    mocks.detail.mockImplementation(async (id: number) => (id === 485 ? subB : subA))
    const { wrapper: view, router } = await mountView(true, '/admin/tickets/484')

    expect(view.find('[data-testid="ticket-subsite-reply-lock"]').exists()).toBe(true)
    await view.get('[data-testid="ticket-subsite-unlock-btn"]').trigger('click')
    await flushPromises()
    expect(view.find('.ticket-composer').exists()).toBe(true)

    await router.push('/admin/tickets/485')
    await flushPromises()
    expect(view.find('[data-testid="ticket-subsite-reply-lock"]').exists()).toBe(true)
    expect(view.find('.ticket-composer').exists()).toBe(false)
  })

  it('never renders admin scope controls or subsite parameters in user mode', async () => {
    const { wrapper: view } = await mountView(false, '/tickets')

    expect(view.find('[data-testid="tickets-scope-bar"]').exists()).toBe(false)
    expect(view.find('[data-testid="tickets-subsite-filter"]').exists()).toBe(false)
    expect(mocks.listSubsites).not.toHaveBeenCalled()
    expect(mocks.list).toHaveBeenCalledWith(
      expect.objectContaining({ scope: undefined, subsite_id: undefined }),
      expect.any(AbortSignal),
    )
    expect(mocks.stats).toHaveBeenCalledWith(expect.any(AbortSignal))
  })
})
