import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent } from 'vue'
import ModelWhitelistAutoSyncPanel from '../ModelWhitelistAutoSyncPanel.vue'

const {
  getModelWhitelistAutoSync,
  getModelWhitelistAutoSyncSettings,
  runModelWhitelistAutoSync,
  showSuccess,
  showWarning,
  showError
} = vi.hoisted(() => ({
  getModelWhitelistAutoSync: vi.fn(),
  getModelWhitelistAutoSyncSettings: vi.fn(),
  runModelWhitelistAutoSync: vi.fn(),
  showSuccess: vi.fn(),
  showWarning: vi.fn(),
  showError: vi.fn()
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      getModelWhitelistAutoSync,
      getModelWhitelistAutoSyncSettings,
      runModelWhitelistAutoSync
    }
  }
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({ showSuccess, showWarning, showError })
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) =>
        params ? `${key}:${JSON.stringify(params)}` : key
    })
  }
})

const CheckboxStub = defineComponent({
  props: { modelValue: Boolean, label: String },
  emits: ['update:modelValue'],
  template: `<label><input type="checkbox" :checked="modelValue" @change="$emit('update:modelValue', $event.target.checked)" />{{ label }}</label>`
})

const SelectStub = defineComponent({
  props: { modelValue: String, options: { type: Array, default: () => [] } },
  emits: ['update:modelValue'],
  template: `
    <select :value="modelValue" @change="$emit('update:modelValue', $event.target.value)">
      <option v-for="opt in options" :key="opt.value" :value="opt.value">{{ opt.label }}</option>
    </select>
  `
})

const ButtonStub = defineComponent({
  props: { disabled: Boolean, loading: Boolean },
  emits: ['click'],
  template: `<button type="button" :disabled="disabled" @click="$emit('click')"><slot /></button>`
})

const InputStub = defineComponent({
  props: { modelValue: [String, Number] },
  emits: ['update:modelValue'],
  template: `<input :value="modelValue" @input="$emit('update:modelValue', $event.target.value)" />`
})

function mountPanel(props: Record<string, unknown>) {
  return mount(ModelWhitelistAutoSyncPanel, {
    props: {
      enabled: true,
      intervalHours: 6,
      accountId: 42,
      accountType: 'apikey',
      persistedEnabled: true,
      ...props
    },
    global: {
      stubs: {
        UCheckbox: CheckboxStub,
        Select: SelectStub,
        UButton: ButtonStub,
        UInput: InputStub,
        UBadge: { template: '<span><slot /></span>' },
        UIcon: true,
        HelpTooltip: true
      }
    }
  })
}

describe('ModelWhitelistAutoSyncPanel', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    getModelWhitelistAutoSync.mockResolvedValue({
      account_id: 42,
      supported: true,
      config: { enabled: true, interval_hours: 6, mode: 'whitelist' },
      has_config: true,
      runner_available: true,
      global_settings: { enabled: true, default_interval_hours: 1 },
      state: {
        last_success_at: '2026-12-05T07:00:00Z',
        next_run_at: '2026-12-05T13:00:00Z',
        last_applied_models: 18
      }
    })
  })

  it('loads status, shows global-disabled warning when global off, and runs Sync now', async () => {
    getModelWhitelistAutoSync.mockResolvedValueOnce({
      account_id: 42,
      supported: true,
      config: { enabled: true, interval_hours: 6, mode: 'whitelist' },
      has_config: true,
      runner_available: true,
      global_settings: { enabled: false, default_interval_hours: 1 },
      state: {
        last_success_at: '2026-12-05T07:00:00Z',
        last_applied_models: 18
      }
    })
    runModelWhitelistAutoSync.mockResolvedValueOnce({
      account_id: 42,
      applied: true,
      models: ['gpt-5', 'claude-sonnet-4-5'],
      model_count: 2,
      state: {
        last_success_at: '2026-12-05T08:00:00Z',
        last_applied_models: 2
      }
    })

    const wrapper = mountPanel({})
    await flushPromises()

    expect(wrapper.find('[data-testid="model-auto-sync-global-disabled"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="model-auto-sync-status"]').text()).toContain('18')

    await wrapper.get('[data-testid="model-auto-sync-run-now"]').trigger('click')
    await flushPromises()

    expect(runModelWhitelistAutoSync).toHaveBeenCalledWith(42)
    expect(showSuccess).toHaveBeenCalledOnce()
    expect(wrapper.emitted('synced')?.[0]?.[0]).toMatchObject({ applied: true, model_count: 2 })
  })

  it('warns when user clicks Sync now before saving enabled toggle', async () => {
    const wrapper = mountPanel({ persistedEnabled: false })
    await flushPromises()

    await wrapper.get('[data-testid="model-auto-sync-run-now"]').trigger('click')
    await flushPromises()

    expect(runModelWhitelistAutoSync).not.toHaveBeenCalled()
    expect(showWarning).toHaveBeenCalledWith('admin.accounts.modelAutoSync.saveBeforeRunHint')
  })

  it('shows skipped reason warning when backend skips sync for custom mapping', async () => {
    runModelWhitelistAutoSync.mockResolvedValueOnce({
      account_id: 42,
      applied: false,
      skipped_reason: 'custom_mapping',
      model_count: 0,
      state: { last_skipped_reason: 'custom_mapping' }
    })

    const wrapper = mountPanel({})
    await flushPromises()

    await wrapper.get('[data-testid="model-auto-sync-run-now"]').trigger('click')
    await flushPromises()

    expect(showWarning).toHaveBeenCalledOnce()
    expect(wrapper.find('[data-testid="model-auto-sync-skipped-badge"]').exists()).toBe(true)
  })

  it('displays hydrated global default_interval_hours when account inherits default', async () => {
    getModelWhitelistAutoSync.mockResolvedValueOnce({
      account_id: 42,
      supported: true,
      config: { enabled: true, interval_hours: 12, mode: 'whitelist' },
      has_config: false,
      runner_available: true,
      global_settings: { enabled: true, default_interval_hours: 12 },
      state: null
    })

    const wrapper = mountPanel({ intervalHours: null })
    await flushPromises()

    const select = wrapper.get('[data-testid="model-auto-sync-interval"]')
    expect((select.element as HTMLSelectElement).value).toBe('default')
    expect(select.text()).toContain('intervalDefault:{"hours":12}')

    await select.setValue('24')
    expect(wrapper.emitted('update:intervalHours')?.[0]).toEqual([24])
    await select.setValue('default')
    expect(wrapper.emitted('update:intervalHours')?.[1]).toEqual([null])
    wrapper.unmount()
  })

  it('ignores stale Sync now completion after switching to another account', async () => {
    let resolveRun!: (value: unknown) => void
    runModelWhitelistAutoSync.mockReturnValueOnce(
      new Promise((resolve) => {
        resolveRun = resolve
      })
    )

    const wrapper = mountPanel({ accountId: 42 })
    await flushPromises()

    await wrapper.get('[data-testid="model-auto-sync-run-now"]').trigger('click')
    await wrapper.setProps({ accountId: 99 })
    await flushPromises()

    resolveRun({
      account_id: 42,
      applied: true,
      models: ['old-account-model'],
      model_count: 1,
      state: { last_success_at: '2026-12-05T08:00:00Z', last_applied_models: 1 }
    })
    await flushPromises()

    expect(wrapper.emitted('synced')).toBeUndefined()
    expect(showSuccess).not.toHaveBeenCalled()
    wrapper.unmount()
  })

  it('supports custom interval hours input and hydrates global default settings in create mode', async () => {
    getModelWhitelistAutoSyncSettings.mockResolvedValueOnce({
      enabled: true,
      default_enabled: true,
      default_interval_hours: 12
    })

    const wrapper = mountPanel({ accountId: null, intervalHours: null })
    await flushPromises()

    expect(getModelWhitelistAutoSyncSettings).toHaveBeenCalledTimes(1)
    const select = wrapper.get('[data-testid="model-auto-sync-interval"]')
    expect(select.text()).toContain('intervalDefault:{"hours":12}')

    await select.setValue('custom')
    await flushPromises()
    const customInput = wrapper.get('[data-testid="model-auto-sync-custom-interval"]')
    await customInput.setValue('8')
    await flushPromises()

    const emittedIntervals = wrapper.emitted('update:intervalHours') ?? []
    expect(emittedIntervals[emittedIntervals.length - 1]).toEqual([8])
    wrapper.unmount()
  })
})
