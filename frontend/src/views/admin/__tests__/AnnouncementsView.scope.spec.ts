import { describe, it, expect, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

import AnnouncementsView from '../AnnouncementsView.vue'

const { listAnnouncements, createAnnouncement, listSubsites, getAllGroups, routerReplace, routeQuery, appStoreState } = vi.hoisted(() => ({
  listAnnouncements: vi.fn(),
  createAnnouncement: vi.fn(),
  listSubsites: vi.fn(),
  getAllGroups: vi.fn(),
  routerReplace: vi.fn(),
  routeQuery: {} as Record<string, string>,
  appStoreState: { subsiteEnabled: true },
}))

vi.mock('vue-router', () => ({
  useRoute: () => ({ query: routeQuery }),
  useRouter: () => ({ replace: routerReplace }),
}))

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key,
    }),
  }
})

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showSuccess: vi.fn(),
    showError: vi.fn(),
    showInfo: vi.fn(),
    get subsiteEnabled() {
      return appStoreState.subsiteEnabled
    },
  }),
}))

vi.mock('@/composables/useStepUp', () => ({
  useStepUp: () => ({ run: <T>(fn: () => Promise<T>) => fn() }),
  isStepUpCancelled: () => false,
  isStepUpBlocked: () => false,
  stepUpBlockReason: () => '',
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    announcements: {
      list: listAnnouncements,
      create: createAnnouncement,
      update: vi.fn(),
      delete: vi.fn(),
      getReadStatus: vi.fn(),
    },
    groups: {
      getAll: getAllGroups,
    },
    subsites: {
      list: listSubsites,
    },
  },
}))

const DataTableStub = {
  props: ['columns', 'data'],
  template: `<div data-testid="table" :data-cols="columns.map(c => c.key).join(',')">
    <div v-for="row in data" :key="row.id" :data-testid="'row-' + row.id">
      <slot name="cell-title" :value="row.title" :row="row" />
      <slot name="cell-subsite" :value="row.subsite_id" :row="row" />
    </div>
  </div>`,
}

describe('AnnouncementsView main/subsite separation', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    appStoreState.subsiteEnabled = true
    for (const k of Object.keys(routeQuery)) delete routeQuery[k]
    getAllGroups.mockResolvedValue([])
    listSubsites.mockResolvedValue({
      items: [{ id: 42, site_name: 'Alpha Station', domains: [{ domain: 'alpha.example.test', status: 'active', is_primary: true }] }],
      total: 1,
      page: 1,
      page_size: 100,
      pages: 1,
    })
    listAnnouncements.mockImplementation(async (_page: number, _size: number, filters: any) => {
      if (filters?.scope === 'subsite') {
        return {
          items: [
            {
              id: 73,
              title: 'Subsite Notice',
              content: 'Sub body',
              status: 'active',
              notify_mode: 'silent',
              subsite_id: 42,
              subsite_name: 'Alpha Station',
              subsite_domain: 'alpha.example.test',
              targeting: { any_of: [] },
              created_at: '2026-12-14T10:00:00Z',
              updated_at: '2026-12-14T10:00:00Z',
            },
          ],
          total: 1,
          page: 1,
          page_size: 20,
          pages: 1,
        }
      }
      return {
        items: [
          {
            id: 101,
            title: 'Main Notice',
            content: 'Main body',
            status: 'active',
            notify_mode: 'popup',
            targeting: { any_of: [] },
            created_at: '2026-12-14T10:00:00Z',
            updated_at: '2026-12-14T10:00:00Z',
          },
        ],
        total: 1,
        page: 1,
        page_size: 20,
        pages: 1,
      }
    })
  })

  it('defaults to scope=main without loading subsites, and switches cleanly to scope=subsite with subsite column', async () => {
    const wrapper = mount(AnnouncementsView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          TablePageLayout: { template: '<div><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>' },
          AdminPageHeader: { template: '<div><slot name="actions" /></div>' },
          PageToolbar: { template: '<div><slot name="left" /><slot name="right" /></div>' },
          DataTable: DataTableStub,
          Pagination: true,
          BaseDialog: true,
          ConfirmDialog: true,
          Select: { props: ['modelValue', 'options'], template: '<div data-testid="select-stub" />' },
          EmptyState: true,
          AdminRowAction: true,
          AnnouncementTargetingEditor: true,
          AnnouncementReadStatusDialog: true,
          AnnouncementPopup: true,
          TotpStepUpDialog: true,
          UButton: { props: ['label'], template: '<button @click="$emit(\'click\')">{{ label }}</button>' },
          UInput: true,
          UBadge: { template: '<span><slot /></span>' },
          UDropdownMenu: { template: '<div><slot /></div>' },
          UIcon: true,
          UAlert: true,
          UForm: true,
          UFormField: true,
          UTextarea: true,
        },
      },
    })
    await flushPromises()

    expect(listAnnouncements).toHaveBeenCalledWith(
      1,
      expect.any(Number),
      expect.objectContaining({ scope: 'main', subsite_id: undefined }),
      expect.anything()
    )
    expect(listSubsites).not.toHaveBeenCalled()
    expect(wrapper.get('[data-testid="table"]').attributes('data-cols')).not.toContain('subsite')
    expect(wrapper.find('[data-testid="row-101"]').exists()).toBe(true)

    await wrapper.get('[data-testid="announcements-scope-subsite"]').trigger('click')
    await flushPromises()

    expect(listSubsites).toHaveBeenCalledTimes(1)
    expect(listAnnouncements).toHaveBeenLastCalledWith(
      1,
      expect.any(Number),
      expect.objectContaining({ scope: 'subsite' }),
      expect.anything()
    )
    expect(wrapper.get('[data-testid="table"]').attributes('data-cols')).toContain('subsite')
    expect(wrapper.find('[data-testid="row-73"]').text()).toContain('#42 Alpha Station')
    expect(wrapper.find('[data-testid="row-73"]').text()).toContain('alpha.example.test')
    wrapper.unmount()
  })

  it('hides the subsite announcement scope bar and forces scope=main when subsiteEnabled is false', async () => {
    appStoreState.subsiteEnabled = false
    routeQuery.scope = 'subsite'
    routeQuery.subsite_id = '42'

    const wrapper = mount(AnnouncementsView, {
      global: {
        stubs: {
          AppLayout: { template: '<div><slot /></div>' },
          TablePageLayout: { template: '<div><slot name="filters" /><slot name="table" /><slot name="pagination" /></div>' },
          AdminPageHeader: { template: '<div><slot name="actions" /></div>' },
          PageToolbar: { template: '<div><slot name="left" /><slot name="right" /></div>' },
          DataTable: DataTableStub,
          Pagination: true,
          BaseDialog: true,
          ConfirmDialog: true,
          Select: { props: ['modelValue', 'options'], template: '<div data-testid="select-stub" />' },
          EmptyState: true,
          AdminRowAction: true,
          AnnouncementTargetingEditor: true,
          AnnouncementReadStatusDialog: true,
          AnnouncementPopup: true,
          TotpStepUpDialog: true,
          UButton: { props: ['label'], template: '<button @click="$emit(\'click\')">{{ label }}</button>' },
          UInput: true,
          UBadge: { template: '<span><slot /></span>' },
          UDropdownMenu: { template: '<div><slot /></div>' },
          UIcon: true,
          UAlert: true,
          UForm: true,
          UFormField: true,
          UTextarea: true,
        },
      },
    })
    await flushPromises()

    expect(wrapper.find('[data-testid="announcements-scope-subsite"]').exists()).toBe(false)
    expect(listSubsites).not.toHaveBeenCalled()
    expect(listAnnouncements).toHaveBeenCalledWith(
      1,
      expect.any(Number),
      expect.objectContaining({ scope: 'main', subsite_id: undefined }),
      expect.anything()
    )
    wrapper.unmount()
  })
})
