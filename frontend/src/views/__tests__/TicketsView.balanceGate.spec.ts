import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount, type VueWrapper } from '@vue/test-utils'
import { createI18n } from 'vue-i18n'
import { createMemoryHistory, createRouter } from 'vue-router'
import TicketsView from '../TicketsView.vue'
import AdminTicketsView from '../admin/AdminTicketsView.vue'
import type { TicketDetail, TicketStats } from '@/api/tickets'
import zhTickets from '@/i18n/locales/zh/tickets'
import enTickets from '@/i18n/locales/en/tickets'
import zhAdminResources from '@/i18n/locales/zh/admin/resources'
import enAdminResources from '@/i18n/locales/en/admin/resources'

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
  showError: vi.fn(),
  showSuccess: vi.fn(),
  appState: {
    cachedPublicSettings: { payment_enabled: true, crypto_enabled: false } as Record<string, unknown> | null,
  },
  authState: {
    user: { id: 9, role: 'user', balance: 5 } as { id: number; role: string; balance: number } | null,
    isAdmin: false,
    isSimpleMode: false,
  },
}))

vi.mock('@/api/tickets', async (importOriginal) => ({
  ...await importOriginal<typeof import('@/api/tickets')>(),
  ticketsAPI: () => mocks,
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError: mocks.showError,
    showSuccess: mocks.showSuccess,
    get cachedPublicSettings() {
      return mocks.appState.cachedPublicSettings
    },
  }),
}))

vi.mock('@/stores/auth', () => ({
  useAuthStore: () => ({
    get user() {
      return mocks.authState.user
    },
    get isAdmin() {
      return mocks.authState.isAdmin
    },
    get isSimpleMode() {
      return mocks.authState.isSimpleMode
    },
  }),
}))

let wrapper: VueWrapper | undefined

function detailFixture(id = 1): TicketDetail {
  const ts = '2026-11-29T10:00:00Z'
  return {
    ticket: {
      id,
      user_id: 9,
      subject: 'Existing ticket',
      contact: '',
      category: 'api',
      priority: 'normal',
      status: 'open',
      assignee_id: null,
      assignee_name: '',
      user_name: 'Tester',
      created_at: ts,
      updated_at: ts,
      last_message_at: ts,
      last_message_preview: 'Hello',
      last_message_id: 10,
      unread_count: 0,
    },
    messages: [{
      id: 10,
      ticket_id: id,
      author_id: 1,
      author_role: 'admin',
      author_name: 'Support',
      content: 'Hello',
      kind: 'reply',
      created_at: ts,
    }],
    has_more: false,
  }
}

function statsFixture(overrides: Partial<TicketStats> = {}): TicketStats {
  return {
    total: 1,
    open: 1,
    in_progress: 0,
    waiting_user: 0,
    resolved: 0,
    closed: 0,
    unread: 0,
    can_create: true,
    next_create_at: null,
    ...overrides,
  }
}

async function mountTickets(options: {
  admin?: boolean
  path?: string
  locale?: 'zh' | 'en'
} = {}) {
  const admin = options.admin ?? false
  const path = options.path ?? (admin ? '/admin/tickets' : '/tickets')
  const locale = options.locale ?? 'zh'
  const i18n = createI18n({
    legacy: false,
    locale,
    messages: {
      zh: { ...zhTickets, admin: { tickets: zhAdminResources.tickets }, common: { email: '邮箱' } },
      en: { ...enTickets, admin: { tickets: enAdminResources.tickets }, common: { email: 'Email' } },
    },
  })
  const router = createRouter({
    history: createMemoryHistory(),
    routes: [
      { path: '/:scope(admin/)?tickets/:id?', component: { template: '<div />' } },
      { path: '/purchase', component: { template: '<div />' } },
      { path: '/deposit', component: { template: '<div />' } },
    ],
  })
  await router.push(path)
  await router.isReady()
  const component = admin ? AdminTicketsView : TicketsView
  wrapper = mount(component, {
    props: admin ? undefined : { admin: false },
    global: {
      plugins: [router, i18n],
      stubs: {
        AppLayout: { template: '<div><slot /></div>' },
        Select: { props: ['options', 'modelValue', 'size', 'disabled'], template: '<div class="stub-select" />' },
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
  return wrapper
}

beforeEach(() => {
  vi.resetAllMocks()
  const detail = detailFixture()
  mocks.list.mockResolvedValue({ items: [detail.ticket], total: 1, page: 1, page_size: 20, pages: 1 })
  mocks.stats.mockResolvedValue(statsFixture())
  mocks.detail.mockResolvedValue(detail)
  mocks.read.mockResolvedValue(undefined)
  mocks.reply.mockResolvedValue(detail)
  mocks.create.mockResolvedValue(detail)
  mocks.proactiveCreate.mockResolvedValue(detail)
  mocks.deletePendingAttachment.mockResolvedValue(undefined)
  mocks.appState.cachedPublicSettings = { payment_enabled: true, crypto_enabled: false }
  mocks.authState.user = { id: 9, role: 'user', balance: 5 }
  mocks.authState.isAdmin = false
  mocks.authState.isSimpleMode = false
})

afterEach(() => {
  wrapper?.unmount()
  wrapper = undefined
})

describe('TicketsView minimum balance gate', () => {
  it.each([
    ['zh', '账户余额满 20 元才可发起工单，请先充值后再提交', '当前余额 5 元', '前往充值'],
    ['en', 'A minimum balance of ¥20 is required to create a support ticket. Please top up first.', 'Current balance: ¥5', 'Top up now'],
  ] as const)('blocks ticket creation and shows localized %s banner with recharge link when balance_insufficient is true', async (locale, expectedBanner, expectedCurrent, expectedCta) => {
    mocks.stats.mockResolvedValue(statsFixture({
      can_create: false,
      balance_insufficient: true,
      min_create_balance: 20,
      current_balance: 5,
      next_create_at: null,
    }))

    const view = await mountTickets({ locale })

    const newBtn = view.get('[data-testid="tickets-new-button"]')
    expect(newBtn.attributes('disabled')).toBeDefined()

    const banner = view.get('[data-testid="tickets-balance-notice"]')
    expect(banner.text()).toContain(expectedBanner)
    expect(banner.text()).toContain(expectedCurrent)
    expect(view.find('[data-testid="tickets-daily-quota"]').exists()).toBe(false)

    const rechargeLink = view.get('[data-testid="tickets-recharge-link"]')
    expect(rechargeLink.text()).toContain(expectedCta)
    expect(rechargeLink.attributes('href')).toBe('/purchase')
  })

  it('hides the recharge link when payment and crypto are disabled, and falls back to /deposit when only crypto is enabled', async () => {
    mocks.stats.mockResolvedValue(statsFixture({
      can_create: false,
      balance_insufficient: true,
      min_create_balance: 20,
      current_balance: 3,
    }))
    mocks.appState.cachedPublicSettings = { payment_enabled: false, crypto_enabled: false }

    const viewNoPayment = await mountTickets()
    expect(viewNoPayment.get('[data-testid="tickets-balance-notice"]').exists()).toBe(true)
    expect(viewNoPayment.find('[data-testid="tickets-recharge-link"]').exists()).toBe(false)
    viewNoPayment.unmount()

    mocks.appState.cachedPublicSettings = { payment_enabled: false, crypto_enabled: true }
    const viewCryptoOnly = await mountTickets()
    expect(viewCryptoOnly.get('[data-testid="tickets-recharge-link"]').attributes('href')).toBe('/deposit')
  })

  it('uses clean fallback text when balance_insufficient is true without min_create_balance', async () => {
    mocks.stats.mockResolvedValue(statsFixture({
      can_create: false,
      balance_insufficient: true,
    }))

    const view = await mountTickets({ locale: 'zh' })
    const banner = view.get('[data-testid="tickets-balance-notice"]')
    expect(banner.text()).toContain(zhTickets.tickets.errors.TICKET_MIN_BALANCE_REQUIRED_FALLBACK)
    expect(banner.text()).not.toContain('{amount}')
  })

  it('clearly distinguishes daily-limit reached from balance-insufficient', async () => {
    mocks.stats.mockResolvedValue(statsFixture({
      can_create: false,
      balance_insufficient: false,
      min_create_balance: 20,
      current_balance: 50,
      next_create_at: '2026-11-30T00:00:00+08:00',
    }))

    const view = await mountTickets({ locale: 'zh' })
    expect(view.get('[data-testid="tickets-new-button"]').attributes('disabled')).toBeDefined()
    expect(view.find('[data-testid="tickets-balance-notice"]').exists()).toBe(false)

    const dailyQuota = view.get('[data-testid="tickets-daily-quota"]')
    expect(dailyQuota.classes()).toContain('tickets-quota-used')
    expect(dailyQuota.text()).toContain(zhTickets.tickets.dailyUsed)
    expect(dailyQuota.find('time').exists()).toBe(true)
  })

  it('applies client-side fallback when balance_insufficient is omitted, while respecting boundary and admin exemption', async () => {
    // Non-admin user below threshold -> blocked
    mocks.authState.user = { id: 9, role: 'user', balance: 19.99 }
    mocks.authState.isAdmin = false
    mocks.stats.mockResolvedValue(statsFixture({ can_create: true, min_create_balance: 20 }))
    const lowView = await mountTickets()
    expect(lowView.get('[data-testid="tickets-new-button"]').attributes('disabled')).toBeDefined()
    expect(lowView.find('[data-testid="tickets-balance-notice"]').exists()).toBe(true)
    lowView.unmount()

    // Non-admin user at exact boundary (20 === 20) -> allowed
    mocks.authState.user = { id: 9, role: 'user', balance: 20 }
    const exactView = await mountTickets()
    expect(exactView.get('[data-testid="tickets-new-button"]').attributes('disabled')).toBeUndefined()
    expect(exactView.find('[data-testid="tickets-balance-notice"]').exists()).toBe(false)
    exactView.unmount()

    // Admin user with low balance on user route -> NOT blocked
    mocks.authState.user = { id: 1, role: 'admin', balance: 0 }
    mocks.authState.isAdmin = true
    const adminUserView = await mountTickets()
    expect(adminUserView.get('[data-testid="tickets-new-button"]').attributes('disabled')).toBeUndefined()
    expect(adminUserView.find('[data-testid="tickets-balance-notice"]').exists()).toBe(false)
    adminUserView.unmount()

    // Backend authoritative balance_insufficient=false overrides stale low store balance -> allowed
    mocks.authState.user = { id: 9, role: 'user', balance: 5 }
    mocks.authState.isAdmin = false
    mocks.stats.mockResolvedValue(statsFixture({
      can_create: true,
      balance_insufficient: false,
      min_create_balance: 20,
      current_balance: 50,
    }))
    const freshView = await mountTickets()
    expect(freshView.get('[data-testid="tickets-new-button"]').attributes('disabled')).toBeUndefined()
    expect(freshView.find('[data-testid="tickets-balance-notice"]').exists()).toBe(false)
  })

  it('does not block replying to existing tickets when balance is insufficient', async () => {
    mocks.stats.mockResolvedValue(statsFixture({
      can_create: false,
      balance_insufficient: true,
      min_create_balance: 20,
      current_balance: 2,
    }))

    const view = await mountTickets({ path: '/tickets/1' })
    expect(view.get('[data-testid="tickets-new-button"]').attributes('disabled')).toBeDefined()

    const replyBox = view.get('#ticket-reply')
    await replyBox.setValue('Follow-up on existing ticket')
    const sendBtn = view.get('.ticket-composer button[type="submit"]')
    expect(sendBtn.attributes('disabled')).toBeUndefined()

    await view.get('.ticket-composer').trigger('submit')
    await flushPromises()
    expect(mocks.reply).toHaveBeenCalledWith(1, expect.objectContaining({
      content: 'Follow-up on existing ticket',
    }))
  })

  it('never blocks admin tickets view or proactive ticket creation', async () => {
    mocks.stats.mockResolvedValue(statsFixture({
      can_create: false,
      balance_insufficient: true,
      min_create_balance: 20,
      current_balance: 0,
    }))

    const view = await mountTickets({ admin: true, path: '/admin/tickets' })
    expect(view.find('[data-testid="tickets-balance-notice"]').exists()).toBe(false)
    expect(view.find('[data-testid="tickets-new-button"]').exists()).toBe(false)
    const proactiveBtn = view.get('.tickets-heading-actions .ticket-button-primary')
    expect(proactiveBtn.attributes('disabled')).toBeUndefined()
    await proactiveBtn.trigger('click')
    await flushPromises()
    expect(view.find('#proactive-ticket-form').exists()).toBe(true)
  })

  it('localizes 403 TICKET_MIN_BALANCE_REQUIRED on create and attachment upload and flips UI state immediately', async () => {
    mocks.authState.user = { id: 9, role: 'user', balance: 25 }
    mocks.stats.mockResolvedValue(statsFixture({
      can_create: true,
      balance_insufficient: false,
      min_create_balance: 20,
      current_balance: 25,
    }))

    const view = await mountTickets({ locale: 'zh' })
    await view.get('[data-testid="tickets-new-button"]').trigger('click')
    await flushPromises()

    // Simulate race: balance dropped below 20 before submitting
    mocks.stats.mockResolvedValue(statsFixture({
      can_create: false,
      balance_insufficient: true,
      min_create_balance: 20,
      current_balance: 8.5,
    }))
    mocks.create.mockRejectedValueOnce({
      status: 403,
      code: 403,
      reason: 'TICKET_MIN_BALANCE_REQUIRED',
      message: 'raw english backend error',
      metadata: { min_balance: '20.00', current_balance: '8.50' },
    })

    await view.get('#ticket-subject').setValue('Need help')
    await view.get('#ticket-content').setValue('Details here')
    await view.get('#new-ticket-form').trigger('submit')
    await flushPromises()

    expect(mocks.showError).toHaveBeenCalledWith('账户余额满 20 元才可发起工单，请先充值后再提交')
    expect(view.get('[data-testid="tickets-modal-balance-notice"]').text()).toContain('账户余额满 20 元才可发起工单，请先充值后再提交')
    expect(view.get('[data-testid="tickets-new-button"]').attributes('disabled')).toBeDefined()
    expect(view.get('[data-testid="tickets-balance-notice"]').text()).toContain('当前余额 8.5 元')
  })

  it('localizes 403 TICKET_MIN_BALANCE_REQUIRED on modal attachment upload in English', async () => {
    mocks.authState.user = { id: 9, role: 'user', balance: 25 }
    mocks.stats.mockResolvedValue(statsFixture({
      total: 0,
      open: 0,
      can_create: true,
      balance_insufficient: false,
      min_create_balance: 20,
      current_balance: 25,
    }))
    mocks.list.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 1 })

    const view = await mountTickets({ locale: 'en' })
    await view.get('[data-testid="tickets-new-button"]').trigger('click')
    await flushPromises()

    mocks.stats.mockResolvedValue(statsFixture({
      total: 0,
      open: 0,
      can_create: false,
      balance_insufficient: true,
      min_create_balance: 20,
      current_balance: 10,
    }))
    mocks.uploadAttachment.mockRejectedValueOnce({
      status: 403,
      code: 403,
      reason: 'TICKET_MIN_BALANCE_REQUIRED',
      message: 'raw english backend error',
      metadata: { min_balance: '20', current_balance: '10' },
    })

    const file = new File(['png'], 'shot.png', { type: 'image/png' })
    const input = view.get('#new-ticket-form input[type="file"]')
    Object.defineProperty(input.element, 'files', { value: [file], configurable: true })
    await input.trigger('change')
    await flushPromises()

    expect(mocks.showError).toHaveBeenCalledWith(
      'A minimum balance of ¥20 is required to create a support ticket. Please top up first.'
    )
    expect(view.get('[data-testid="tickets-balance-notice"]').exists()).toBe(true)
  })

  it('truncates sub-cent balance 19.999 to 19.99 instead of rounding up to 20, and formats negative balances cleanly in zh and en', async () => {
    mocks.stats.mockResolvedValue(statsFixture({
      can_create: false,
      balance_insufficient: true,
      min_create_balance: 20,
      current_balance: 19.999,
    }))
    const subCentZh = await mountTickets({ locale: 'zh' })
    const subCentText = subCentZh.get('[data-testid="tickets-balance-notice"]').text()
    expect(subCentText).toContain('账户余额满 20 元才可发起工单，请先充值后再提交')
    expect(subCentText).toContain('当前余额 19.99 元')
    expect(subCentText).not.toContain('当前余额 20 元')
    subCentZh.unmount()

    mocks.stats.mockResolvedValue(statsFixture({
      can_create: false,
      balance_insufficient: true,
      min_create_balance: 20,
      current_balance: -5.25,
    }))
    const negEn = await mountTickets({ locale: 'en' })
    const negEnText = negEn.get('[data-testid="tickets-balance-notice"]').text()
    expect(negEnText).toContain('Current balance: -¥5.25')
    expect(negEnText).not.toContain('¥-5.25')
    negEn.unmount()

    const negZh = await mountTickets({ locale: 'zh' })
    expect(negZh.get('[data-testid="tickets-balance-notice"]').text()).toContain('当前余额 -5.25 元')
  })

  it('deduplicates concurrent 403 TICKET_MIN_BALANCE_REQUIRED modal uploads, locks further uploads while allowing pending removal, and shows empty-state recharge link', async () => {
    mocks.authState.user = { id: 9, role: 'user', balance: 25 }
    mocks.stats.mockResolvedValue(statsFixture({
      total: 0,
      open: 0,
      can_create: true,
      balance_insufficient: false,
      min_create_balance: 20,
      current_balance: 25,
    }))
    mocks.list.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 1 })

    const view = await mountTickets({ locale: 'zh' })
    await view.get('[data-testid="tickets-new-button"]').trigger('click')
    await flushPromises()

    const statsCallsBefore = mocks.stats.mock.calls.length
    mocks.stats.mockResolvedValue(statsFixture({
      total: 0,
      open: 0,
      can_create: false,
      balance_insufficient: true,
      min_create_balance: 20,
      current_balance: 4.5,
    }))
    mocks.uploadAttachment.mockRejectedValue({
      status: 403,
      code: 403,
      reason: 'TICKET_MIN_BALANCE_REQUIRED',
      message: 'raw backend error',
      metadata: { min_balance: '20', current_balance: '4.5' },
    })

    const f1 = new File(['png1'], 'a.png', { type: 'image/png' })
    const f2 = new File(['png2'], 'b.png', { type: 'image/png' })
    const input = view.get('#new-ticket-form input[type="file"]')
    Object.defineProperty(input.element, 'files', { value: [f1, f2], configurable: true })
    await input.trigger('change')
    await flushPromises()

    // Concurrent batch rejections must fire toast and stats refresh only once.
    expect(mocks.showError).toHaveBeenCalledTimes(1)
    expect(mocks.showError).toHaveBeenCalledWith('账户余额满 20 元才可发起工单，请先充值后再提交')
    expect(mocks.stats.mock.calls.length - statsCallsBefore).toBe(1)

    // Picker upload controls are locked, while remove buttons stay enabled.
    expect(view.get('#new-ticket-form input[type="file"]').attributes('disabled')).toBeDefined()
    expect(view.get('#new-ticket-form .ticket-picker-button').attributes('disabled')).toBeDefined()
    const removeButtons = view.findAll('#new-ticket-form .ticket-pending-remove')
    expect(removeButtons).toHaveLength(2)
    expect(removeButtons[0].attributes('disabled')).toBeUndefined()

    // Dropping another file into the modal while blocked must not fire uploadAttachment again.
    const uploadsBeforeDrop = mocks.uploadAttachment.mock.calls.length
    const dropEvent = new Event('drop', { cancelable: true })
    Object.defineProperty(dropEvent, 'dataTransfer', {
      value: { types: ['Files'], files: [new File(['png3'], 'c.png', { type: 'image/png' })] },
    })
    view.get('#new-ticket-form').element.dispatchEvent(dropEvent)
    await flushPromises()
    expect(mocks.uploadAttachment.mock.calls.length).toBe(uploadsBeforeDrop)

    // Empty state hides "New ticket" and surfaces the recharge CTA link.
    const emptyEl = view.get('.tickets-empty')
    expect(emptyEl.text()).toContain('前往充值')
    expect(emptyEl.text()).not.toContain('新建工单')
  })

  it('hides daily quota banner when daily_limit=0 and renders custom daily_limit progress (#1231)', async () => {
    mocks.authState.user = { id: 9, role: 'user', balance: 50 }
    mocks.stats.mockResolvedValue(statsFixture({
      can_create: true,
      daily_limit: 0,
      today_created: 5,
      min_create_balance: 0,
      balance_insufficient: false,
    }))
    const unlimitedView = await mountTickets({ locale: 'zh' })
    expect(unlimitedView.find('[data-testid="tickets-daily-quota"]').exists()).toBe(false)
    expect(unlimitedView.get('[data-testid="tickets-new-button"]').attributes('disabled')).toBeUndefined()
    unlimitedView.unmount()

    mocks.stats.mockResolvedValue(statsFixture({
      can_create: true,
      daily_limit: 3,
      today_created: 1,
      min_create_balance: 0,
      balance_insufficient: false,
    }))
    const progressView = await mountTickets({ locale: 'zh' })
    expect(progressView.get('[data-testid="tickets-daily-quota"]').text()).toContain('今日已新建 1/3 条工单')
    expect(progressView.get('[data-testid="tickets-new-button"]').attributes('disabled')).toBeUndefined()
    progressView.unmount()

    mocks.stats.mockResolvedValue(statsFixture({
      can_create: false,
      daily_limit: 3,
      today_created: 3,
      next_create_at: '2026-12-18T16:00:00Z',
      min_create_balance: 0,
      balance_insufficient: false,
    }))
    const reachedView = await mountTickets({ locale: 'zh' })
    expect(reachedView.get('[data-testid="tickets-daily-quota"]').text()).toContain('3/3')
    expect(reachedView.get('[data-testid="tickets-new-button"]').attributes('disabled')).toBeDefined()
  })
})
