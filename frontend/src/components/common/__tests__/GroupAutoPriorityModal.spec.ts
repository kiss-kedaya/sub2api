import { flushPromises, mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import GroupAutoPriorityModal from '../GroupAutoPriorityModal.vue'
import type { GroupAutoPriorityResult } from '@/api/admin/groups'

const showSuccess = vi.fn()
const showError = vi.fn()

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      params ? `${key}:${JSON.stringify(params)}` : key,
  }),
}))

vi.mock('@/stores', () => ({
  useAppStore: () => ({
    showSuccess,
    showError,
  }),
}))

const samplePlan = (overrides?: Partial<GroupAutoPriorityResult>): GroupAutoPriorityResult => ({
  group_id: 10,
  group_name: 'Claude Primary',
  applied: false,
  total_accounts: 2,
  changed_count: 2,
  updated_count: 0,
  items: [
    {
      account_id: 202,
      account_name: 'Low Cost Relay',
      platform: 'anthropic',
      type: 'apikey',
      status: 'active',
      schedulable: true,
      rate_multiplier: 0.4,
      old_priority: 50,
      old_group_priority: 50,
      new_priority: 1,
      changed: true,
      shared_group_count: 2,
    },
    {
      account_id: 201,
      account_name: 'Standard Relay',
      platform: 'anthropic',
      type: 'apikey',
      status: 'active',
      schedulable: true,
      rate_multiplier: 1.0,
      old_priority: 1,
      old_group_priority: 1,
      new_priority: 2,
      changed: true,
      shared_group_count: 1,
    },
  ],
  ...overrides,
})

const stubs = {
  BaseDialog: {
    props: ['show', 'title', 'help'],
    template: '<div v-if="show"><div class="title">{{ title }}</div><span v-if="help" data-testid="dialog-help" :data-help="help" /><slot /><slot name="footer" /></div>',
  },
  HelpTooltip: {
    props: ['content'],
    template: '<span class="help-tooltip" :data-content="content" />',
  },
  UAlert: {
    props: ['description'],
    template: '<div class="u-alert">{{ description }}</div>',
  },
  UBadge: {
    template: '<span class="u-badge"><slot /></span>',
  },
  UButton: {
    props: ['label', 'disabled', 'loading'],
    emits: ['click'],
    template: '<button :disabled="disabled" @click="$emit(\'click\')">{{ label }}<slot /></button>',
  },
  USwitch: {
    props: ['modelValue', 'disabled', 'loading'],
    emits: ['update:modelValue'],
    template: '<button type="button" role="switch" :aria-checked="String(Boolean(modelValue))" :disabled="disabled" @click="$emit(\'update:modelValue\', !modelValue)" />',
  },
  UIcon: true,
}

describe('GroupAutoPriorityModal', () => {
  it('loads preview, warns on shared-group accounts, and applies priorities on confirm', async () => {
    showSuccess.mockClear()
    showError.mockClear()
    const previewFn = vi.fn().mockResolvedValue(samplePlan())
    const applyFn = vi.fn().mockResolvedValue(samplePlan({ applied: true, updated_count: 2 }))

    const wrapper = mount(GroupAutoPriorityModal, {
      props: {
        show: true,
        groupId: 10,
        groupName: 'Claude Primary',
        previewFn,
        applyFn,
      },
      global: { stubs },
    })

    await flushPromises()
    expect(previewFn).toHaveBeenCalledWith(10)
    expect(wrapper.find('[data-testid="auto-priority-shared-warning"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="auto-priority-row-202"]').text()).toContain('Low Cost Relay')
    expect(wrapper.find('[data-testid="auto-priority-row-201"]').text()).toContain('Standard Relay')

    const confirmBtn = wrapper.get('[data-testid="auto-priority-confirm-btn"]')
    expect((confirmBtn.element as HTMLButtonElement).disabled).toBe(false)
    await confirmBtn.trigger('click')
    await flushPromises()

    expect(applyFn).toHaveBeenCalledWith(10)
    expect(showSuccess).toHaveBeenCalledTimes(1)
    expect(wrapper.emitted('applied')).toHaveLength(1)
    expect(wrapper.emitted('close')).toHaveLength(1)
    wrapper.unmount()
  })

  it('disables confirm when priorities are already optimal', async () => {
    const previewFn = vi.fn().mockResolvedValue(samplePlan({
      changed_count: 0,
      items: [
        {
          ...samplePlan().items[0],
          old_priority: 1,
          old_group_priority: 1,
          new_priority: 1,
          changed: false,
          shared_group_count: 1,
        },
      ],
      total_accounts: 1,
    }))
    const applyFn = vi.fn()

    const wrapper = mount(GroupAutoPriorityModal, {
      props: {
        show: true,
        groupId: 10,
        previewFn,
        applyFn,
      },
      global: { stubs },
    })

    await flushPromises()
    expect(wrapper.find('[data-testid="auto-priority-shared-warning"]').exists()).toBe(false)
    const confirmBtn = wrapper.get('[data-testid="auto-priority-confirm-btn"]')
    expect((confirmBtn.element as HTMLButtonElement).disabled).toBe(true)
    wrapper.unmount()
  })

  it('localizes non-active account statuses instead of echoing raw backend enum strings', async () => {
    const previewFn = vi.fn().mockResolvedValue(samplePlan({
      total_accounts: 2,
      changed_count: 1,
      items: [
        { ...samplePlan().items[0], status: 'disabled', schedulable: false },
        { ...samplePlan().items[1], status: 'error', schedulable: true },
      ],
    }))

    const wrapper = mount(GroupAutoPriorityModal, {
      props: {
        show: true,
        groupId: 10,
        previewFn,
        applyFn: vi.fn(),
      },
      global: { stubs },
    })

    await flushPromises()
    expect(wrapper.get('[data-testid="auto-priority-row-202"]').text()).toContain('admin.accounts.status.inactive')
    expect(wrapper.get('[data-testid="auto-priority-row-201"]').text()).toContain('admin.accounts.status.error')
    wrapper.unmount()
  })

  it('renders and persists the auto-reorder switch with shared-group warning and error rollback', async () => {
    showSuccess.mockClear()
    showError.mockClear()
    const previewFn = vi.fn().mockResolvedValue(samplePlan({ auto_priority_by_rate_enabled: false }))
    const updateAutoSyncFn = vi.fn().mockResolvedValueOnce(true).mockRejectedValueOnce(new Error('save failed'))

    const wrapper = mount(GroupAutoPriorityModal, {
      props: {
        show: true,
        groupId: 10,
        groupName: 'Claude Primary',
        autoSyncEnabled: false,
        previewFn,
        applyFn: vi.fn(),
        updateAutoSyncFn,
      },
      global: { stubs },
    })

    await flushPromises()
    const toggle = wrapper.get('[data-testid="auto-priority-auto-sync-switch"]')
    expect(toggle.attributes('aria-checked')).toBe('false')
    // Consolidated to a single shared-group warning instead of duplicating inside the toggle card.
    expect(wrapper.find('[data-testid="auto-priority-shared-warning"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="auto-priority-auto-sync-shared-note"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="dialog-help"]').attributes('data-help')).toBe(
      'admin.accounts.groupAutoPriority.description',
    )

    await toggle.trigger('click')
    await flushPromises()
    expect(updateAutoSyncFn).toHaveBeenNthCalledWith(1, 10, true)
    expect(toggle.attributes('aria-checked')).toBe('true')
    expect(wrapper.emitted('auto-sync-changed')?.[0]).toEqual([true])
    expect(showSuccess).toHaveBeenCalledTimes(1)

    // Roll back switch on save error
    await toggle.trigger('click')
    await flushPromises()
    expect(updateAutoSyncFn).toHaveBeenNthCalledWith(2, 10, false)
    expect(toggle.attributes('aria-checked')).toBe('true')
    expect(showError).toHaveBeenCalledTimes(1)

    wrapper.unmount()
  })
})
