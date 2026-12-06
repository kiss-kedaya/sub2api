import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { defineComponent, h } from 'vue'
import SubsiteAutoSyncRuleBar from '../SubsiteAutoSyncRuleBar.vue'
import type {
  SubsiteGroupAutoSyncRule,
  UpdateSubsiteGroupAutoSyncRuleRequest,
} from '@/api/subsiteAdmin'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      params ? `${key}:${JSON.stringify(params)}` : key,
    locale: { value: 'zh-CN' },
  }),
}))

const SelectStub = defineComponent({
  props: {
    modelValue: String,
    options: Array,
    disabled: Boolean,
  },
  emits: ['update:modelValue'],
  setup(props, { emit, attrs }) {
    return () =>
      h(
        'select',
        {
          ...attrs,
          value: props.modelValue,
          disabled: props.disabled,
          onChange: (e: Event) =>
            emit('update:modelValue', (e.target as HTMLSelectElement).value),
        },
        ((props.options as Array<{ value: string; label: string }>) || []).map((opt) =>
          h('option', { value: opt.value }, opt.label),
        ),
      )
  },
})

const stubs = {
  Select: SelectStub,
}

const defaultRule = (overrides: Partial<SubsiteGroupAutoSyncRule> = {}): SubsiteGroupAutoSyncRule => ({
  enabled: false,
  visibility: 'show',
  pricing_mode: 'percent',
  pricing_value: 0,
  ...overrides,
})

describe('SubsiteAutoSyncRuleBar', () => {
  it('shows off status by default and reveals controls when toggled on', async () => {
    const wrapper = mount(SubsiteAutoSyncRuleBar, {
      props: {
        rule: defaultRule(),
        unconfiguredCount: 3,
      },
      global: { stubs },
    })

    expect(wrapper.find('[data-testid="auto-sync-status-badge"]').text()).toContain(
      'subsiteAdmin.pricing.autoSync.statusOff',
    )
    expect(wrapper.find('[data-testid="auto-sync-controls"]').exists()).toBe(false)

    await wrapper.find('[data-testid="auto-sync-enabled-switch"]').trigger('click')
    expect(wrapper.find('[data-testid="auto-sync-controls"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="auto-sync-apply-existing"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="auto-sync-unsaved-badge"]').exists()).toBe(true)
  })

  it('validates non-negative pricing value and emits normalized payload with apply_existing', async () => {
    const wrapper = mount(SubsiteAutoSyncRuleBar, {
      props: {
        rule: defaultRule(),
        unconfiguredCount: 2,
      },
      global: { stubs },
    })

    await wrapper.find('[data-testid="auto-sync-enabled-switch"]').trigger('click')
    await wrapper.find('[data-testid="auto-sync-pricing-value"]').setValue('-5')
    expect(wrapper.find('[data-testid="auto-sync-validation-error"]').exists()).toBe(true)
    expect(
      (wrapper.find('[data-testid="auto-sync-save-btn"]').element as HTMLButtonElement).disabled,
    ).toBe(true)

    await wrapper.find('[data-testid="auto-sync-visibility"]').setValue('hide')
    await wrapper.find('[data-testid="auto-sync-pricing-mode"]').setValue('fixed_delta')
    await wrapper.find('[data-testid="auto-sync-pricing-value"]').setValue('0.25')
    await wrapper.find('[data-testid="auto-sync-apply-existing"]').trigger('click')
    expect(wrapper.find('[data-testid="auto-sync-validation-error"]').exists()).toBe(false)

    await wrapper.find('[data-testid="auto-sync-save-btn"]').trigger('click')
    const emitted = wrapper.emitted('save')
    expect(emitted).toHaveLength(1)
    expect(emitted![0][0]).toEqual<UpdateSubsiteGroupAutoSyncRuleRequest>({
      enabled: true,
      visibility: 'hide',
      pricing_mode: 'fixed_delta',
      pricing_value: 0.25,
      apply_existing: true,
    })
  })

  it('hides numeric input in floor mode and emits pricing_value 0', async () => {
    const wrapper = mount(SubsiteAutoSyncRuleBar, {
      props: {
        rule: defaultRule({ enabled: true, pricing_mode: 'percent', pricing_value: 20 }),
        unconfiguredCount: 0,
      },
      global: { stubs },
    })

    expect(wrapper.find('[data-testid="auto-sync-apply-existing"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="auto-sync-status-badge"]').text()).toContain(
      'subsiteAdmin.pricing.autoSync.summaryPercent:{"value":"20"}',
    )

    await wrapper.find('[data-testid="auto-sync-pricing-mode"]').setValue('floor')
    expect(wrapper.find('[data-testid="auto-sync-pricing-value"]').exists()).toBe(false)

    await wrapper.find('[data-testid="auto-sync-save-btn"]').trigger('click')
    expect(wrapper.emitted('save')![0][0]).toEqual<UpdateSubsiteGroupAutoSyncRuleRequest>({
      enabled: true,
      visibility: 'show',
      pricing_mode: 'floor',
      pricing_value: 0,
      apply_existing: false,
    })
  })

  it('allows disabling an enabled rule and saving the disabled state', async () => {
    const wrapper = mount(SubsiteAutoSyncRuleBar, {
      props: {
        rule: defaultRule({ enabled: true, visibility: 'show', pricing_mode: 'percent', pricing_value: 15 }),
        unconfiguredCount: 1,
      },
      global: { stubs },
    })

    await wrapper.find('[data-testid="auto-sync-enabled-switch"]').trigger('click')
    expect(wrapper.find('[data-testid="auto-sync-controls"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="auto-sync-save-btn"]').exists()).toBe(true)

    await wrapper.find('[data-testid="auto-sync-save-btn"]').trigger('click')
    expect(wrapper.emitted('save')![0][0]).toEqual<UpdateSubsiteGroupAutoSyncRuleRequest>({
      enabled: false,
      visibility: 'show',
      pricing_mode: 'percent',
      pricing_value: 15,
      apply_existing: false,
    })
  })

  it('preserves saved pricing_mode and pricing_value pair when disabling after an uncommitted mode switch', async () => {
    const wrapper = mount(SubsiteAutoSyncRuleBar, {
      props: {
        rule: defaultRule({
          enabled: true,
          visibility: 'hide',
          pricing_mode: 'percent',
          pricing_value: 1000000,
        }),
        unconfiguredCount: 0,
      },
      global: { stubs },
    })

    // User switches to fixed_delta and clears input (invalid for fixed_delta), then turns auto-sync OFF.
    await wrapper.find('[data-testid="auto-sync-pricing-mode"]').setValue('fixed_delta')
    await wrapper.find('[data-testid="auto-sync-pricing-value"]').setValue('')
    await wrapper.find('[data-testid="auto-sync-enabled-switch"]').trigger('click')
    await wrapper.find('[data-testid="auto-sync-save-btn"]').trigger('click')

    expect(wrapper.emitted('save')![0][0]).toEqual<UpdateSubsiteGroupAutoSyncRuleRequest>({
      enabled: false,
      visibility: 'hide',
      pricing_mode: 'percent',
      pricing_value: 1000000,
      apply_existing: false,
    })
  })
})
