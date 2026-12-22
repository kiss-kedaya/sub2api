import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { ref } from 'vue'
import { createMemoryHistory, createRouter } from 'vue-router'
import AdminTicketsView from '../admin/AdminTicketsView.vue'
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
  listUsers: vi.fn(),
  showError: vi.fn(),
  showSuccess: vi.fn(),
  subsiteEnabled: true,
}))

vi.mock('@/api/tickets', async (importOriginal) => ({
  ...await importOriginal<typeof import('@/api/tickets')>(),
  ticketsAPI: () => mocks,
}))

vi.mock('@/api/admin/subsites', () => ({
  listSubsites: mocks.listSubsites,
}))

vi.mock('@/api/admin/users', () => ({
  usersAPI: { list: mocks.listUsers },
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
  const stubs = {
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
    ConfirmDialog: {
      props: ['show'],
      emits: ['cancel', 'confirm'],
      template: '<div v-if="show" class="stub-confirm"><button data-testid="confirm-ok" @click="$emit(\'confirm\')" /></div>',
    },
    TicketTimeline: {
      template: '<div class="stub-timeline" />',
      methods: { scrollToBottom: vi.fn(), capturePosition: vi.fn(), restorePosition: vi.fn() },
    },
  }
  wrapper = admin
    ? mount(AdminTicketsView, { global: { plugins: [router], stubs } })
    : mount(TicketsView, { props: { admin: false }, global: { plugins: [router], stubs } })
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
  mocks.update.mockResolvedValue(mainDetail)
  mocks.listSubsites.mockResolvedValue({
    items: [
      { id: 12, site_name: 'Alpha Station', domains: [{ domain: 'alpha.example.test', status: 'active', is_primary: true }] },
      { id: 15, site_name: 'Beta Station', domains: [{ domain: 'beta.example.test', status: 'active', is_primary: true }] },
    ],
    total: 2,
    page: 1,
    page_size: 100,
    pages: 1,
  })
  mocks.listUsers.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 10, pages: 1 })
})

afterEach(() => {
  vi.useRealTimers()
  wrapper?.unmount()
  wrapper = undefined
})

describe('AdminTicketsView main-site vs subsite isolation & mutation guard', () => {
  it('defaults admin view to scope=main without fetching subsites and keeps main-site composer & close button unlocked', async () => {
    const { wrapper: view } = await mountView(true, '/admin/tickets/101')

    expect(view.find('[data-testid="tickets-scope-bar"]').exists()).toBe(true)
    expect(view.get('[data-testid="tickets-scope-main"]').attributes('aria-selected')).toBe('true')
    expect(view.get('[data-testid="tickets-scope-subsite"]').attributes('aria-selected')).toBe('false')
    expect(mocks.list).toHaveBeenCalledWith(
      expect.objectContaining({ scope: 'main' }),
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
    expect(view.find('button[aria-label="tickets.close"]').exists()).toBe(true)
  })

  it('switches to subsite tab, displays badges & warning banner, hides close button while locked, and supports unlock/reply/re-lock', async () => {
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
    expect(view.find('button[aria-label="tickets.close"]').exists()).toBe(false)

    // Unlocking opens the composer, restores close button, and allows replying.
    await view.get('[data-testid="ticket-subsite-unlock-btn"]').trigger('click')
    await flushPromises()

    expect(view.find('[data-testid="ticket-subsite-reply-lock"]').exists()).toBe(false)
    expect(view.find('[data-testid="ticket-subsite-unlocked-bar"]').exists()).toBe(true)
    expect(view.find('.ticket-composer').exists()).toBe(true)
    expect(view.find('button[aria-label="tickets.close"]').exists()).toBe(true)

    await view.get('#ticket-reply').setValue('Platform admin intervention')
    await view.get('.ticket-composer').trigger('submit')
    await flushPromises()
    expect(mocks.reply).toHaveBeenCalledWith(484, expect.objectContaining({ content: 'Platform admin intervention' }))

    // Manual re-lock immediately restores the reply lock bar and hides close button.
    await view.get('[data-testid="ticket-subsite-relock-btn"]').trigger('click')
    await flushPromises()
    expect(view.find('[data-testid="ticket-subsite-reply-lock"]').exists()).toBe(true)
    expect(view.find('.ticket-composer').exists()).toBe(false)
    expect(view.find('button[aria-label="tickets.close"]').exists()).toBe(false)
  })

  it('locks closed subsite tickets by default, allows reopen only after unlock, and re-locks after close/reopen mutations', async () => {
    const closedSub = makeDetail({
      id: 486,
      status: 'closed',
      subsite_id: 12,
      subsite_name: 'Alpha Station',
    })
    const reopenedSub = makeDetail({
      id: 486,
      status: 'open',
      subsite_id: 12,
      subsite_name: 'Alpha Station',
    })
    mocks.detail.mockResolvedValue(closedSub)
    mocks.update.mockResolvedValueOnce(reopenedSub).mockResolvedValueOnce(closedSub)

    const { wrapper: view } = await mountView(true, '/admin/tickets/486')

    // Closed subsite ticket starts locked: neither reopen bar nor composer is rendered.
    expect(view.find('[data-testid="ticket-subsite-reply-lock"]').exists()).toBe(true)
    expect(view.find('.ticket-closed-bar').exists()).toBe(false)

    // Unlock reveals the closed bar with Reopen action.
    await view.get('[data-testid="ticket-subsite-unlock-btn"]').trigger('click')
    await flushPromises()
    expect(view.find('.ticket-closed-bar').exists()).toBe(true)

    // Clicking Reopen mutates the ticket and immediately re-locks the newly opened subsite ticket.
    await view.get('.ticket-closed-bar button').trigger('click')
    await flushPromises()
    expect(mocks.update).toHaveBeenCalledWith(486, { status: 'open' })
    expect(view.find('[data-testid="ticket-subsite-reply-lock"]').exists()).toBe(true)
    expect(view.find('.ticket-composer').exists()).toBe(false)

    // Unlock again and close via ConfirmDialog -> re-locks after close too.
    await view.get('[data-testid="ticket-subsite-unlock-btn"]').trigger('click')
    await flushPromises()
    await view.get('button[aria-label="tickets.close"]').trigger('click')
    await flushPromises()
    await view.get('[data-testid="confirm-ok"]').trigger('click')
    await flushPromises()
    expect(mocks.update).toHaveBeenCalledWith(486, { status: 'closed' })
    expect(view.find('[data-testid="ticket-subsite-reply-lock"]').exists()).toBe(true)
    expect(view.find('.ticket-closed-bar').exists()).toBe(false)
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

  it('warns in proactive contact dialog for subsite candidates and aligns scope/subsite filter without double-fetching', async () => {
    vi.useFakeTimers()
    const createdSub = makeDetail({
      id: 490,
      user_id: 77,
      subject: 'Notice',
      subsite_id: 15,
      subsite_name: 'Beta Station',
      subsite_domain: 'beta.example.test',
    })
    mocks.listUsers.mockResolvedValue({
      items: [
        {
          id: 77,
          username: 'SubCustomer',
          email: 'sub77@example.test',
          subsite_id: 15,
        },
      ],
      total: 1,
      page: 1,
      page_size: 10,
      pages: 1,
    })
    mocks.proactiveCreate.mockResolvedValue(createdSub)
    mocks.detail.mockResolvedValue(createdSub)

    const { wrapper: view } = await mountView(true, '/admin/tickets')

    // Switch to subsite tab and set filter to subsite #12 first.
    await view.get('[data-testid="tickets-scope-subsite"]').trigger('click')
    await flushPromises()
    view.findComponent('[data-testid="tickets-subsite-filter"]').vm.$emit('update:modelValue', '12')
    await flushPromises()

    // Open proactive dialog and search for user #77 belonging to subsite #15.
    await view.get('.tickets-heading-actions .ticket-button-primary').trigger('click')
    await flushPromises()
    const searchInput = view.get('#proactive-user')
    await searchInput.setValue('sub77')
    await searchInput.trigger('input')
    vi.advanceTimersByTime(350)
    await flushPromises()

    expect(view.find('[data-testid="proactive-candidate-subsite-badge"]').exists()).toBe(true)
    await view.get('.stub-dialog button[type="button"]').trigger('click')
    await flushPromises()
    expect(view.find('[data-testid="proactive-subsite-warning"]').exists()).toBe(true)

    const listCallsBeforeSubmit = mocks.list.mock.calls.length
    await view.get('#proactive-content').setValue('Important notice')
    await view.get('#proactive-ticket-form').trigger('submit')
    await flushPromises()

    expect(mocks.proactiveCreate).toHaveBeenCalledWith(expect.objectContaining({ user_id: 77, content: 'Important notice' }))
    // Filter aligned from subsite #12 -> #15 with a single reloadList call (no extra refresh double-fetch).
    expect(mocks.list.mock.calls.length).toBe(listCallsBeforeSubmit + 1)
    expect(mocks.list).toHaveBeenLastCalledWith(
      expect.objectContaining({ scope: 'subsite', subsite_id: 15 }),
      expect.any(AbortSignal),
    )
  })

  it('does not dismiss a pending direct-link ticket before detail loads when switching scope', async () => {
    let resolveDetail!: (value: TicketDetail) => void
    mocks.detail.mockImplementation(
      () => new Promise<TicketDetail>((resolve) => { resolveDetail = resolve }),
    )
    const { wrapper: view, router } = await mountView(true, '/admin/tickets/484')

    await view.get('[data-testid="tickets-scope-subsite"]').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.fullPath).toBe('/admin/tickets/484')

    resolveDetail(makeDetail({ id: 484, subsite_id: 12, subsite_name: 'Alpha Station' }))
    await flushPromises()
    expect(view.find('[data-testid="ticket-subsite-reply-lock"]').exists()).toBe(true)
  })

  it('never renders admin scope controls or subsite parameters in user mode', async () => {
    const { wrapper: view } = await mountView(false, '/tickets')

    expect(view.find('[data-testid="tickets-scope-bar"]').exists()).toBe(false)
    expect(view.find('[data-testid="tickets-subsite-filter"]').exists()).toBe(false)
    expect(mocks.listSubsites).not.toHaveBeenCalled()
    expect(mocks.list).toHaveBeenCalledTimes(1)
    const [listParams, listSignal] = mocks.list.mock.calls[0]
    expect(listParams).not.toHaveProperty('scope')
    expect(listParams).not.toHaveProperty('subsite_id')
    expect(listSignal).toBeInstanceOf(AbortSignal)
    expect(mocks.stats).toHaveBeenCalledWith(expect.any(AbortSignal))
  })

  it('skips automatic markRead while a subsite ticket is locked and marks read for unlocked main-site tickets', async () => {
    const mainDetail = makeDetail({ id: 101, unread_count: 2 })
    mocks.detail.mockResolvedValue(mainDetail)
    const { wrapper: mainView } = await mountView(true, '/admin/tickets/101')
    expect(mocks.read).toHaveBeenCalledWith(101, 10)
    mainView.unmount()

    mocks.read.mockClear()
    const subDetail = makeDetail({
      id: 484,
      subsite_id: 12,
      subsite_name: 'Alpha Station',
      unread_count: 3,
    })
    mocks.detail.mockResolvedValue(subDetail)
    const { wrapper: subView } = await mountView(true, '/admin/tickets/484')
    expect(subView.find('[data-testid="ticket-subsite-reply-lock"]').exists()).toBe(true)
    expect(mocks.read).not.toHaveBeenCalled()
  })

  it('calls back() when selectedSubsiteID changes and currentDetail belongs to another subsite', async () => {
    const sub12 = makeDetail({ id: 484, subsite_id: 12, subsite_name: 'Alpha Station' })
    mocks.list.mockResolvedValue({ items: [sub12.ticket], total: 1, page: 1, page_size: 20, pages: 1 })
    mocks.detail.mockResolvedValue(sub12)

    const { wrapper: view, router } = await mountView(true, '/admin/tickets/484')
    await view.get('[data-testid="tickets-scope-subsite"]').trigger('click')
    await flushPromises()
    expect(router.currentRoute.value.fullPath).toBe('/admin/tickets/484')

    // Selecting matching subsite #12 keeps the detail open
    view.findComponent('[data-testid="tickets-subsite-filter"]').vm.$emit('update:modelValue', '12')
    await flushPromises()
    expect(router.currentRoute.value.fullPath).toBe('/admin/tickets/484')

    // Selecting a different subsite #15 dismisses the mismatched detail via back()
    view.findComponent('[data-testid="tickets-subsite-filter"]').vm.$emit('update:modelValue', '15')
    await flushPromises()
    expect(router.currentRoute.value.fullPath).toBe('/admin/tickets')
  })

  it('ignores out-of-order searchProactiveUsers responses with a monotonic sequence guard', async () => {
    vi.useFakeTimers()
    let resolveSlow!: (val: unknown) => void
    let resolveFast!: (val: unknown) => void
    mocks.listUsers
      .mockImplementationOnce(() => new Promise((r) => { resolveSlow = r }))
      .mockImplementationOnce(() => new Promise((r) => { resolveFast = r }))

    const { wrapper: view } = await mountView(true, '/admin/tickets')
    await view.get('.tickets-heading-actions .ticket-button-primary').trigger('click')
    await flushPromises()

    const searchInput = view.get('#proactive-user')
    await searchInput.setValue('alice')
    await searchInput.trigger('input')
    vi.advanceTimersByTime(350)

    await searchInput.setValue('bob')
    await searchInput.trigger('input')
    vi.advanceTimersByTime(350)

    resolveFast({
      items: [{ id: 2, username: 'BobFresh', email: 'bob@example.test' }],
      total: 1,
      page: 1,
      page_size: 10,
      pages: 1,
    })
    await flushPromises()
    expect(view.text()).toContain('BobFresh')

    resolveSlow({
      items: [{ id: 1, username: 'AliceStale', email: 'alice@example.test' }],
      total: 1,
      page: 1,
      page_size: 10,
      pages: 1,
    })
    await flushPromises()
    expect(view.text()).toContain('BobFresh')
    expect(view.text()).not.toContain('AliceStale')
  })

  it('hides the subsite ticket scope tab and skips listSubsites when subsiteEnabled is false', async () => {
    mocks.subsiteEnabled = false
    try {
      mocks.list.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 0 })
      const { wrapper: view } = await mountView(true, '/admin/tickets')
      expect(view.find('[data-testid="tickets-scope-bar"]').exists()).toBe(false)
      expect(view.find('[data-testid="tickets-scope-subsite"]').exists()).toBe(false)
      expect(mocks.listSubsites).not.toHaveBeenCalled()
    } finally {
      mocks.subsiteEnabled = true
    }
  })
})
