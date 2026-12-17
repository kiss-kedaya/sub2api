import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import SubsiteGroupToggleHistoryModal from '../SubsiteGroupToggleHistoryModal.vue'

const { mockListGroupToggleHistory } = vi.hoisted(() => ({
  mockListGroupToggleHistory: vi.fn(),
}))

vi.mock('@/api/subsiteAdmin', () => ({
  subsiteAdminAPI: {
    listGroupToggleHistory: mockListGroupToggleHistory,
  },
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      params ? `${key}:${JSON.stringify(params)}` : key,
  }),
}))

const globalStubs = {
  BaseDialog: {
    props: ['show', 'title', 'width'],
    emits: ['close'],
    template: '<div v-if="show" class="base-dialog"><h3>{{ title }}</h3><slot /><slot name="footer" /></div>',
  },
  EmptyState: { props: ['title', 'description'], template: '<div class="empty-state">{{ title }}</div>' },
  LoadingSpinner: { template: '<div class="loading-spinner" />' },
  Pagination: {
    props: ['page', 'total', 'pageSize'],
    emits: ['update:page', 'update:pageSize'],
    template: '<button type="button" data-testid="stub-next-page" @click="$emit(\'update:page\', page + 1)">next</button>',
  },
  UBadge: { template: '<span class="u-badge"><slot /></span>' },
  UIcon: { template: '<span class="u-icon" />' },
  UButton: {
    props: ['label', 'disabled', 'loading'],
    emits: ['click'],
    template: '<button type="button" :disabled="disabled || loading" @click="$emit(\'click\', $event)">{{ label }}<slot /></button>',
  },
  UInput: {
    props: ['modelValue', 'placeholder', 'size', 'icon'],
    emits: ['update:modelValue'],
    template:
      '<input :value="modelValue" :placeholder="placeholder" @input="$emit(\'update:modelValue\', $event.target.value)" />',
  },
}

const sampleEntries = [
  {
    id: 21,
    subsite_id: 55,
    group_id: 12,
    group_name: 'Claude Core',
    display_name: '主力 Claude',
    old_enabled: false,
    new_enabled: true,
    changed_at: '2026-12-16T08:30:00Z',
  },
  {
    id: 22,
    subsite_id: 55,
    group_id: 13,
    group_name: 'DeepSeek',
    display_name: '',
    old_enabled: true,
    new_enabled: false,
    changed_at: '2026-12-15T08:30:00Z',
  },
]

describe('SubsiteGroupToggleHistoryModal', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('loads history rows newest first and renders group labels and actions', async () => {
    mockListGroupToggleHistory.mockResolvedValue({
      items: sampleEntries,
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    const wrapper = mount(SubsiteGroupToggleHistoryModal, {
      props: { show: true },
      global: { stubs: globalStubs },
    })
    await flushPromises()

    expect(mockListGroupToggleHistory).toHaveBeenCalledWith({
      page: 1,
      page_size: 20,
      action: undefined,
      search: undefined,
    })
    expect(wrapper.findAll('[data-testid^="toggle-history-row-"]')).toHaveLength(2)
    expect(wrapper.get('[data-testid="toggle-history-row-21"]').text()).toContain('主力 Claude')
    expect(wrapper.get('[data-testid="toggle-history-row-21"]').text()).toContain('#12')
    expect(wrapper.get('[data-testid="toggle-history-action-21"]').text()).toContain(
      'subsiteAdmin.pricing.toggleHistory.actions.listed',
    )
    expect(wrapper.get('[data-testid="toggle-history-action-22"]').text()).toContain(
      'subsiteAdmin.pricing.toggleHistory.actions.unlisted',
    )
  })

  it('filters by action, searches with debounce, and paginates', async () => {
    vi.useFakeTimers()
    mockListGroupToggleHistory.mockResolvedValue({
      items: sampleEntries,
      total: 45,
      page: 1,
      page_size: 20,
      pages: 3,
    })

    const wrapper = mount(SubsiteGroupToggleHistoryModal, {
      props: { show: true },
      global: { stubs: globalStubs },
    })
    await flushPromises()
    mockListGroupToggleHistory.mockClear()

    await wrapper.get('[data-testid="toggle-history-filter-unlisted"]').trigger('click')
    await flushPromises()
    expect(mockListGroupToggleHistory).toHaveBeenLastCalledWith({
      page: 1,
      page_size: 20,
      action: 'unlisted',
      search: undefined,
    })

    const search = wrapper.get('[data-testid="toggle-history-search"]')
    await search.setValue('Claude')
    expect(mockListGroupToggleHistory).toHaveBeenCalledTimes(1)
    vi.advanceTimersByTime(250)
    await flushPromises()
    expect(mockListGroupToggleHistory).toHaveBeenLastCalledWith({
      page: 1,
      page_size: 20,
      action: 'unlisted',
      search: 'Claude',
    })

    mockListGroupToggleHistory.mockClear()
    await wrapper.get('[data-testid="stub-next-page"]').trigger('click')
    await flushPromises()
    expect(mockListGroupToggleHistory).toHaveBeenLastCalledWith({
      page: 2,
      page_size: 20,
      action: 'unlisted',
      search: 'Claude',
    })
    vi.useRealTimers()
  })

  it('shows empty state with active filter hint and retries on load failure', async () => {
    mockListGroupToggleHistory.mockRejectedValueOnce(new Error('network down'))

    const wrapper = mount(SubsiteGroupToggleHistoryModal, {
      props: { show: true },
      global: { stubs: globalStubs },
    })
    await flushPromises()

    expect(wrapper.find('[data-testid="toggle-history-error"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="toggle-history-error"]').text()).toContain('network down')

    mockListGroupToggleHistory.mockResolvedValueOnce({
      items: [],
      total: 0,
      page: 1,
      page_size: 20,
      pages: 1,
    })
    await wrapper.get('[data-testid="toggle-history-retry"]').trigger('click')
    await flushPromises()

    expect(mockListGroupToggleHistory).toHaveBeenCalledTimes(2)
    expect(wrapper.find('[data-testid="toggle-history-empty"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="toggle-history-empty"]').text()).toContain(
      'subsiteAdmin.pricing.toggleHistory.empty',
    )
  })

  it('does not load while closed and reloads when reopened', async () => {
    mockListGroupToggleHistory.mockResolvedValue({
      items: [],
      total: 0,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    const wrapper = mount(SubsiteGroupToggleHistoryModal, {
      props: { show: false },
      global: { stubs: globalStubs },
    })
    await flushPromises()
    expect(mockListGroupToggleHistory).not.toHaveBeenCalled()

    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(mockListGroupToggleHistory).toHaveBeenCalledTimes(1)
  })
})
