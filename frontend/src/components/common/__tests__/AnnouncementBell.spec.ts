import { readFileSync } from 'node:fs'
import { resolve } from 'node:path'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import AnnouncementBell from '../AnnouncementBell.vue'
import { useAnnouncementStore } from '@/stores/announcements'
import { useAppStore } from '@/stores/app'
import { useAuthStore } from '@/stores/auth'
import { bodyFindAll } from './overlay-helpers'

const api = vi.hoisted(() => ({
  list: vi.fn(),
  summary: vi.fn(),
  popups: vi.fn(),
  getById: vi.fn(),
  markRead: vi.fn(),
  markAllRead: vi.fn(),
}))
const groupWatchApi = vi.hoisted(() => ({
  getNotificationSummary: vi.fn(),
  listNotifications: vi.fn(),
  markNotificationRead: vi.fn(),
  markAllNotificationsRead: vi.fn(),
}))
const listResponse = vi.hoisted(() => ({ value: [] as any[] }))
const groupWatchResponse = vi.hoisted(() => ({ value: [] as any[] }))

vi.mock('@/api', () => ({ announcementsAPI: api, groupWatchAPI: groupWatchApi }))
vi.mock('vue-router', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-router')>()
  return { ...actual, useRouter: () => ({ push: vi.fn() }) }
})

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})

// Slideover and modal are teleported to <body>: unmount first (registered last), then clear.
afterEach(() => {
  document.body.innerHTML = ''
  document.body.style.overflow = ''
})
enableAutoUnmount(afterEach)

const items = () => [
  { id: 1, title: 'Maintenance window', content: '**Gateway** restarts at 02:00', notify_mode: 'silent', read_at: null, created_at: '2026-10-31T12:00:00Z', updated_at: '2026-10-31T12:00:00Z' },
  { id: 2, title: 'New models', content: 'Read already', notify_mode: 'silent', read_at: '2026-10-30T12:00:00Z', created_at: '2026-10-30T12:00:00Z', updated_at: '2026-10-30T12:00:00Z' },
] as any

describe('AnnouncementBell', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.resetAllMocks()
    listResponse.value = items()
    groupWatchResponse.value = []
    api.list.mockImplementation(() => Promise.resolve(listResponse.value))
    api.summary.mockResolvedValue({ total: 2, unread: 1 })
    api.popups.mockResolvedValue([])
    api.markRead.mockResolvedValue({ message: 'ok' })
    groupWatchApi.getNotificationSummary.mockResolvedValue({ total: 0, unread: 0 })
    groupWatchApi.listNotifications.mockImplementation(() => Promise.resolve(groupWatchResponse.value))
    groupWatchApi.markNotificationRead.mockResolvedValue({ message: 'ok' })
    groupWatchApi.markAllNotificationsRead.mockResolvedValue({ message: 'ok' })
  })

  async function open() {
    const store = useAnnouncementStore()
    store.unreadCount = 1
    const wrapper = mount(AnnouncementBell, { attachTo: document.body })
    await wrapper.get('button[aria-label="announcements.title"]').trigger('click')
    await flushPromises()
    return { wrapper, store }
  }

  it('shows an unread dot on the bell only while something is unread', async () => {
    const store = useAnnouncementStore()
    store.unreadCount = 2
    const wrapper = mount(AnnouncementBell, { attachTo: document.body })
    expect(wrapper.find('span[data-slot="base"]').exists()).toBe(true)
    store.unreadCount = 0
    await flushPromises()
    expect(wrapper.find('span[data-slot="base"]').exists()).toBe(false)
  })

  it('only fetches the timeline when the panel is opened', async () => {
    const store = useAnnouncementStore()
    store.unreadCount = 1
    const wrapper = mount(AnnouncementBell, { attachTo: document.body })
    await flushPromises()
    expect(api.list).not.toHaveBeenCalled()

    await wrapper.get('button[aria-label="announcements.title"]').trigger('click')
    await flushPromises()
    expect(api.list).toHaveBeenCalledTimes(1)
  })

  it('lists announcements with a plain-text excerpt and marks one read when opened', async () => {
    const { store } = await open()
    const markAsRead = vi.spyOn(store, 'markAsRead').mockResolvedValue()
    const rows = bodyFindAll('[data-test="announcement-row"]')
    expect(rows).toHaveLength(2)
    expect(rows[0].text()).toContain('Maintenance window')
    expect(rows[0].text()).toContain('Gateway restarts at 02:00')

    await rows[0].trigger('click')
    await flushPromises()
    expect(markAsRead).toHaveBeenCalledWith(1)
    await vi.waitFor(() => {
      expect(document.body.querySelector('.markdown-body strong')?.textContent).toBe('Gateway')
    })

    // A read announcement opens without another request.
    markAsRead.mockClear()
    await rows[1].trigger('click')
    await flushPromises()
    expect(markAsRead).not.toHaveBeenCalled()
  })

  it('fetches the body when a timeline row arrives without one', async () => {
    listResponse.value = [
      { id: 9, title: 'Heavy notice', excerpt: 'Summary only', notify_mode: 'silent', read_at: '2026-10-31T12:00:00Z', created_at: '2026-10-31T12:00:00Z', updated_at: '2026-10-31T12:00:00Z' },
    ]
    api.getById.mockResolvedValue({
      id: 9, title: 'Heavy notice', content: '**Full** body', notify_mode: 'silent',
      read_at: '2026-10-31T12:00:00Z', created_at: '2026-10-31T12:00:00Z', updated_at: '2026-10-31T12:00:00Z',
    })
    await open()

    const rows = bodyFindAll('[data-test="announcement-row"]')
    expect(rows[0].text()).toContain('Summary only')
    await rows[0].trigger('click')
    await flushPromises()

    expect(api.getById).toHaveBeenCalledWith(9, expect.objectContaining({ signal: expect.any(AbortSignal) }))
    await vi.waitFor(() => {
      expect(document.body.querySelector('.markdown-body strong')?.textContent).toBe('Full')
    })
  })

  it('keeps a failed detail visible instead of showing an empty body', async () => {
    listResponse.value = [
      { id: 10, title: 'Broken notice', excerpt: 'Summary only', notify_mode: 'silent', read_at: null, created_at: '2026-10-31T12:00:00Z', updated_at: '2026-10-31T12:00:00Z' },
    ]
    api.getById.mockRejectedValue(new Error('gone'))
    await open()

    await bodyFindAll('[data-test="announcement-row"]')[0].trigger('click')
    await flushPromises()

    expect(document.body.textContent).toContain('announcements.loadFailed')
  })

  it('marks everything read from the panel header', async () => {
    const { store } = await open()
    const markAllAsRead = vi.spyOn(store, 'markAllAsRead').mockResolvedValue()
    const showSuccess = vi.spyOn(useAppStore(), 'showSuccess')
    const button = bodyFindAll('button').find((node) => node.text() === 'announcements.markAllRead')!
    await button.trigger('click')
    await flushPromises()
    expect(markAllAsRead).toHaveBeenCalledTimes(1)
    expect(showSuccess).toHaveBeenCalledWith('announcements.allMarkedAsRead')
  })

  it('shows the empty state when there are no announcements', async () => {
    listResponse.value = []
    const store = useAnnouncementStore()
    store.unreadCount = 0
    const wrapper = mount(AnnouncementBell, { attachTo: document.body })
    await wrapper.get('button[aria-label="announcements.title"]').trigger('click')
    await flushPromises()
    expect(document.body.textContent).toContain('announcements.empty')
  })

  it('shows unread dot and lists group watch alerts on the group alerts tab', async () => {
    groupWatchResponse.value = [
      {
        id: 101,
        group_id: 12,
        event_type: 'price_changed',
        title: '分组改价：Claude 混合号池',
        content: '基础倍率 0.80x → 0.90x',
        read_at: null,
        created_at: '2026-11-28T09:00:00Z',
      },
    ]
    const store = useAnnouncementStore()
    store.unreadCount = 0
    store.groupWatchUnreadCount = 1
    const wrapper = mount(AnnouncementBell, { attachTo: document.body })
    expect(wrapper.find('span[data-slot="base"]').exists()).toBe(true)

    await wrapper.get('button[aria-label="announcements.title"]').trigger('click')
    await flushPromises()
    const rows = bodyFindAll('[data-test="group-watch-row"]')
    expect(rows).toHaveLength(1)
    expect(rows[0].text()).toContain('分组改价：Claude 混合号池')

    await rows[0].trigger('click')
    await flushPromises()
    expect(groupWatchApi.markNotificationRead).toHaveBeenCalledWith(101)
    expect(store.groupWatchUnreadCount).toBe(0)
  })

  it('hardens subsite announcement detail HTML against forms, javascript links, and external images', async () => {
    listResponse.value = [
      {
        id: 77,
        subsite_id: 101,
        title: 'Partner update',
        content:
          '<form><input type="text"></form><a href="https://partner.example.test/docs">Docs</a><a href="javascript:alert(1)">Bad</a><img src="https://evil.example/track.png">',
        notify_mode: 'silent',
        read_at: '2026-10-31T12:00:00Z',
        created_at: '2026-10-31T12:00:00Z',
        updated_at: '2026-10-31T12:00:00Z',
      },
    ]
    await open()

    await bodyFindAll('[data-test="announcement-row"]')[0].trigger('click')
    await flushPromises()

    await vi.waitFor(() => {
      expect(document.body.querySelector('.markdown-body')).not.toBeNull()
    })
    const body = document.body.querySelector('.markdown-body')
    expect(body?.querySelector('form')).toBeNull()
    expect(body?.querySelector('input')).toBeNull()
    expect(body?.querySelector('img')).toBeNull()
    const links = [...(body?.querySelectorAll('a') ?? [])]
    expect(links[0]?.getAttribute('href')).toBe('https://partner.example.test/docs')
    expect(links[0]?.getAttribute('rel')).toBe('noopener noreferrer')
    expect(links[1]?.getAttribute('href')).toBeNull()
  })

  it('strips external tracking images on main host when logged-in user is tenant-isolated and subsite_id is stripped', async () => {
    const appStore = useAppStore()
    const authStore = useAuthStore()
    appStore.cachedPublicSettings = { tenant_isolated: false } as any
    authStore.user = { id: 77, role: 'user', tenant_isolated: true } as any
    listResponse.value = [
      {
        id: 78,
        // subsite_id intentionally omitted (stripped by white-label backend projection)
        title: 'Tenant notice on main host',
        content: '<p>Hello</p><img src="https://evil.example/beacon.png">',
        notify_mode: 'silent',
        read_at: '2026-10-31T12:00:00Z',
        created_at: '2026-10-31T12:00:00Z',
        updated_at: '2026-10-31T12:00:00Z',
      },
    ]
    await open()

    await bodyFindAll('[data-test="announcement-row"]')[0].trigger('click')
    await flushPromises()

    await vi.waitFor(() => {
      expect(document.body.querySelector('.markdown-body')).not.toBeNull()
    })
    const body = document.body.querySelector('.markdown-body')
    expect(body?.textContent).toContain('Hello')
    expect(body?.querySelector('img')).toBeNull()
  })

  it('reserves header trailing space for the close button with exactly one close trigger in slideover and detail modal', async () => {
    await open()
    const slideoverHeader = document.body.querySelector('[data-slot="header"]')
    expect(slideoverHeader?.className).toContain('pe-14')
    expect(document.body.querySelectorAll('[data-slot="close"]')).toHaveLength(1)

    await bodyFindAll('[data-test="announcement-row"]')[0].trigger('click')
    await flushPromises()
    const headers = Array.from(document.body.querySelectorAll('[data-slot="header"]'))
    expect(headers.length).toBeGreaterThanOrEqual(2)
    expect(headers.every((el) => el.className.includes('pe-14'))).toBe(true)
  })

  it('renders Nuxt UI UTabs triggers, USkeleton loading placeholders, and UAlert retry states', async () => {
    let resolveList!: (rows: any[]) => void
    api.list.mockReturnValueOnce(new Promise((resolve) => { resolveList = resolve }))
    const store = useAnnouncementStore()
    store.unreadCount = 1
    const wrapper = mount(AnnouncementBell, { attachTo: document.body })

    await wrapper.get('button[aria-label="announcements.title"]').trigger('click')
    await flushPromises()
    expect(document.body.querySelector('[data-test="bell-tabs"]')).not.toBeNull()
    expect(document.body.querySelectorAll('[role="tab"]')).toHaveLength(2)
    expect(document.body.querySelector('[data-test="announcements-skeleton"]')).not.toBeNull()

    resolveList([])
    await flushPromises()
    expect(document.body.querySelector('[data-test="announcements-skeleton"]')).toBeNull()

    // Error state renders UAlert with working retry button
    api.list.mockRejectedValueOnce(new Error('network'))
    await store.ensureList(true)
    await flushPromises()
    const alertEl = document.body.querySelector('[data-test="announcements-error"]')
    expect(alertEl).not.toBeNull()
    expect(alertEl?.textContent).toContain('announcements.loadFailed')

    api.list.mockResolvedValueOnce(items())
    const retryBtn = Array.from(alertEl!.querySelectorAll('button')).find((b) => b.textContent?.includes('common.tryAgain'))
    expect(retryBtn).toBeTruthy()
    retryBtn!.click()
    await flushPromises()
    expect(bodyFindAll('[data-test="announcement-row"]')).toHaveLength(2)
  })

  it('uses elevated segmented-control indicator instead of bg-inverted so unread badges retain contrast', async () => {
    await open()
    const trigger = document.body.querySelector('[data-test="bell-tabs"] [role="tab"]')
    expect(trigger).not.toBeNull()
    expect(trigger!.className).toContain('data-[state=active]:text-highlighted')
    expect(trigger!.className).not.toContain('data-[state=active]:text-inverted')

    const source = readFileSync(resolve(__dirname, '../AnnouncementBell.vue'), 'utf8')
    expect(source).toContain("indicator: 'rounded-lg bg-default shadow-xs ring-1 ring-default'")
  })
})
