import { describe, it, expect, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'
import SubsiteGroupSortModal from '../SubsiteGroupSortModal.vue'

const { mockListGroups, mockListSelfOperatedGroups, mockUpdateGroupSortOrders, mockShowSuccess, mockShowError } =
  vi.hoisted(() => ({
    mockListGroups: vi.fn(),
    mockListSelfOperatedGroups: vi.fn(),
    mockUpdateGroupSortOrders: vi.fn(),
    mockShowSuccess: vi.fn(),
    mockShowError: vi.fn(),
  }))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      params ? `${key}:${JSON.stringify(params)}` : key,
    te: () => false,
  }),
}))

vi.mock('@/stores', () => ({
  useAppStore: () => ({
    showSuccess: mockShowSuccess,
    showError: mockShowError,
  }),
}))

vi.mock('@/api/subsiteAdmin', () => ({
  subsiteAdminAPI: {
    listGroups: mockListGroups,
    listSelfOperatedGroups: mockListSelfOperatedGroups,
    updateGroupSortOrders: mockUpdateGroupSortOrders,
  },
}))

const globalStubs = {
  BaseDialog: {
    props: ['show', 'title', 'width'],
    template: '<div v-if="show" class="base-dialog"><slot /><div class="dialog-footer"><slot name="footer" /></div></div>',
  },
  VueDraggable: {
    props: ['modelValue'],
    template: '<div class="vue-draggable"><slot /></div>',
  },
  PlatformIcon: { template: '<span class="platform-icon" />' },
  EmptyState: { props: ['title', 'description'], template: '<div class="empty-state">{{ title }}</div>' },
  LoadingSpinner: { template: '<div class="loading-spinner" />' },
  UBadge: { template: '<span class="u-badge"><slot /></span>' },
  UIcon: { template: '<span class="u-icon" />' },
  UButton: {
    props: ['label', 'disabled', 'loading'],
    emits: ['click'],
    template: '<button type="button" :disabled="disabled || loading" @click="$emit(\'click\', $event)">{{ label }}<slot /></button>',
  },
}

describe('SubsiteGroupSortModal', () => {
  beforeEach(() => {
    setActivePinia(createPinia())
    vi.clearAllMocks()
  })

  it('merges configured hosted + self-operated groups, filters by platform without scrambling other platforms, and saves sort_order', async () => {
    // Reproduces Issue #1117: OpenAI groups displayed as 1, 3, 4, 2 alongside an Anthropic group.
    mockListGroups.mockResolvedValue({
      items: [
        { group_id: 101, group_name: 'Main-1', display_name: '1', platform: 'openai', rate_multiplier: 1.5, enabled: true, configured: true, sort_order: 0 },
        { group_id: 201, group_name: 'Main-C', display_name: 'Claude-A', platform: 'anthropic', rate_multiplier: 1.2, enabled: true, configured: true, sort_order: 10 },
        { group_id: 103, group_name: 'Main-3', display_name: '3', platform: 'openai', rate_multiplier: 1.5, enabled: true, configured: true, sort_order: 20 },
        { group_id: 104, group_name: 'Main-4', display_name: '4', platform: 'openai', rate_multiplier: 1.5, enabled: true, configured: true, sort_order: 30 },
        { group_id: 102, group_name: 'Main-2', display_name: '2', platform: 'openai', rate_multiplier: 1.5, enabled: true, configured: true, sort_order: 40 },
        // Unconfigured hidden platform group must NOT be included in sort modal.
        { group_id: 999, group_name: 'Unconfigured', display_name: 'Unconfigured', platform: 'openai', rate_multiplier: 1.0, enabled: false, configured: false, sort_order: 0 },
      ],
    })
    mockListSelfOperatedGroups.mockResolvedValue({
      items: [
        { id: 501, name: 'SelfOp-Claude', platform: 'anthropic', rate_multiplier: 1.1, status: 'active', sort_order: 50 },
      ],
      total: 1,
      page: 1,
      page_size: 100,
      pages: 1,
    })
    mockUpdateGroupSortOrders.mockResolvedValue({ updated_count: 6 })

    const wrapper = mount(SubsiteGroupSortModal, {
      props: { show: true },
      global: { stubs: globalStubs },
    })
    await flushPromises()

    // Unconfigured group 999 is excluded; 6 sortable rows rendered.
    expect(wrapper.find('[data-testid="subsite-sort-row-999"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid^="subsite-sort-row-"]')).toHaveLength(6)

    // Filter to OpenAI: shows [101("1"), 103("3"), 104("4"), 102("2")].
    await wrapper.get('[data-testid="subsite-group-sort-platform-openai"]').trigger('click')
    expect(wrapper.findAll('[data-testid^="subsite-sort-row-"]')).toHaveLength(4)

    // Move group 102 ("2") up twice so OpenAI order becomes 1, 2, 3, 4.
    await wrapper.get('[data-testid="subsite-sort-up-102"]').trigger('click')
    await wrapper.get('[data-testid="subsite-sort-up-102"]').trigger('click')

    // Click Save -> OpenAI slots updated to [101, 102, 103, 104] while Anthropic groups stay at slots 1 & 5!
    await wrapper.get('[data-testid="subsite-group-sort-save-btn"]').trigger('click')
    await flushPromises()

    expect(mockUpdateGroupSortOrders).toHaveBeenCalledTimes(1)
    expect(mockUpdateGroupSortOrders).toHaveBeenCalledWith([
      { group_id: 101, sort_order: 0 },
      { group_id: 201, sort_order: 10 },
      { group_id: 102, sort_order: 20 },
      { group_id: 103, sort_order: 30 },
      { group_id: 104, sort_order: 40 },
      { group_id: 501, sort_order: 50 },
    ])
    expect(wrapper.emitted('saved')).toBeTruthy()
    expect(wrapper.emitted('close')).toBeTruthy()
    expect(mockShowSuccess).toHaveBeenCalledTimes(1)
  })

  it('shows empty state when no hosted groups are configured and no self-operated groups exist', async () => {
    mockListGroups.mockResolvedValue({
      items: [
        { group_id: 999, group_name: 'Unconfigured', display_name: 'Unconfigured', platform: 'openai', rate_multiplier: 1.0, enabled: false, configured: false, sort_order: 0 },
      ],
    })
    mockListSelfOperatedGroups.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 100, pages: 1 })

    const wrapper = mount(SubsiteGroupSortModal, {
      props: { show: true },
      global: { stubs: globalStubs },
    })
    await flushPromises()

    expect(wrapper.find('[data-testid="subsite-group-sort-empty"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="subsite-group-sort-save-btn"]').attributes('disabled')).toBeDefined()
  })

  it('groups domestic composite and deepseek under cn provider filter so owners can control Create-Key order', async () => {
    mockListGroups.mockResolvedValue({
      items: [
        { group_id: 101, group_name: 'GPT', display_name: 'GPT', platform: 'openai', rate_multiplier: 1.0, enabled: true, configured: true, sort_order: 0 },
        { group_id: 99, group_name: 'DeepSeek 官key', display_name: 'DeepSeek 官key', platform: 'deepseek', rate_multiplier: 0.35, enabled: true, configured: true, sort_order: 10 },
        { group_id: 201, group_name: 'Claude', display_name: 'Claude', platform: 'anthropic', rate_multiplier: 1.2, enabled: true, configured: true, sort_order: 20 },
        { group_id: 294, group_name: '国模全家桶低缓存', display_name: '国模全家桶低缓存', platform: 'composite', rate_multiplier: 0.055, enabled: true, configured: true, sort_order: 30 },
      ],
    })
    mockListSelfOperatedGroups.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 100, pages: 1 })
    mockUpdateGroupSortOrders.mockResolvedValue({ updated_count: 4 })

    // Opening from raw 'composite' filter auto-selects the unified 'cn' provider pill.
    const wrapper = mount(SubsiteGroupSortModal, {
      props: { show: true, initialPlatform: 'composite' },
      global: { stubs: globalStubs },
    })
    await flushPromises()

    const cnPill = wrapper.get('[data-testid="subsite-group-sort-platform-cn"]')
    expect(cnPill.attributes('aria-pressed')).toBe('true')
    // Both DeepSeek (99) and Chinese composite (294) appear together under 'cn'
    const visibleRows = wrapper.findAll('[data-testid^="subsite-sort-row-"]')
    expect(visibleRows).toHaveLength(2)
    expect(visibleRows[0].attributes('data-testid')).toBe('subsite-sort-row-99')
    expect(visibleRows[1].attributes('data-testid')).toBe('subsite-sort-row-294')

    // Move 国模全家桶低缓存 (294) ahead of DeepSeek 官key (99) and save
    await wrapper.get('[data-testid="subsite-sort-up-294"]').trigger('click')
    await wrapper.get('[data-testid="subsite-group-sort-save-btn"]').trigger('click')
    await flushPromises()

    expect(mockUpdateGroupSortOrders).toHaveBeenCalledWith([
      { group_id: 101, sort_order: 0 },
      { group_id: 294, sort_order: 10 },
      { group_id: 201, sort_order: 20 },
      { group_id: 99, sort_order: 30 },
    ])
  })
})
