import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { defineComponent } from 'vue'
import UpstreamRateGuardCard from '../UpstreamRateGuardCard.vue'
import type { UpstreamRateGuardConfig, UpstreamRateGuardPause } from '@/types'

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

const SettingRowStub = defineComponent({
  props: ['label', 'hint', 'on', 'summary'],
  template: `
    <div data-test="setting-row" :data-on="String(Boolean(on))" :data-summary="summary ?? ''">
      <slot name="control" />
      <slot name="fields" />
    </div>
  `
})

const ToggleStub = defineComponent({
  props: { modelValue: Boolean },
  emits: ['update:modelValue'],
  template: `<button type="button" @click="$emit('update:modelValue', !modelValue)">{{ modelValue ? 'on' : 'off' }}</button>`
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

const InputStub = defineComponent({
  props: { modelValue: [String, Number] },
  emits: ['update:modelValue'],
  template: `<input :value="modelValue" @input="$emit('update:modelValue', $event.target.value)" />`
})

const AlertStub = defineComponent({
  props: { title: String, description: String },
  template: `<div data-test="alert"><strong>{{ title }}</strong><span>{{ description }}</span></div>`
})

function mountCard(props: {
  config: UpstreamRateGuardConfig
  pause?: UpstreamRateGuardPause | null
  sellingRatePreview?: { minRate: number; groupName: string } | null
}) {
  return mount(UpstreamRateGuardCard, {
    props,
    global: {
      stubs: {
        SettingRow: SettingRowStub,
        Toggle: ToggleStub,
        Select: SelectStub,
        UInput: InputStub,
        UAlert: AlertStub
      }
    }
  })
}

describe('UpstreamRateGuardCard', () => {
  it('stays collapsed by default when disabled and emits enabled=true when toggled', async () => {
    const wrapper = mountCard({
      config: { enabled: false, mode: 'selling_price', max_rate_multiplier: null, auto_resume: true }
    })

    expect(wrapper.find('[data-testid="upstream-rate-guard-mode"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="upstream-rate-guard-max-rate"]').exists()).toBe(false)

    await wrapper.get('[data-testid="upstream-rate-guard-enabled"]').trigger('click')
    const emitted = wrapper.emitted('update:config')
    expect(emitted).toHaveLength(1)
    expect(emitted?.[0]?.[0]).toMatchObject({ enabled: true, mode: 'selling_price', auto_resume: true })
  })

  it('shows selling preview in selling_price mode and custom threshold in custom/both modes', () => {
    const selling = mountCard({
      config: { enabled: true, mode: 'selling_price', max_rate_multiplier: null, auto_resume: true },
      sellingRatePreview: { minRate: 0.8, groupName: 'Standard' }
    })
    expect(selling.find('[data-testid="upstream-rate-guard-selling-preview"]').text()).toContain('Standard')
    expect(selling.find('[data-testid="upstream-rate-guard-max-rate"]').exists()).toBe(false)

    const custom = mountCard({
      config: { enabled: true, mode: 'custom', max_rate_multiplier: 1.2, auto_resume: false },
      sellingRatePreview: { minRate: 0.8, groupName: 'Standard' }
    })
    expect(custom.find('[data-testid="upstream-rate-guard-selling-preview"]').exists()).toBe(false)
    expect(custom.find('[data-testid="upstream-rate-guard-max-rate"]').exists()).toBe(true)

    const both = mountCard({
      config: { enabled: true, mode: 'both', max_rate_multiplier: 1.2, auto_resume: true },
      sellingRatePreview: { minRate: 0.8, groupName: 'Standard' }
    })
    expect(both.find('[data-testid="upstream-rate-guard-selling-preview"]').exists()).toBe(true)
    expect(both.find('[data-testid="upstream-rate-guard-max-rate"]').exists()).toBe(true)
  })

  it('renders pause alert for selling-price and custom-threshold stops', () => {
    const sellingPause = mountCard({
      config: { enabled: true, mode: 'selling_price', max_rate_multiplier: null, auto_resume: true },
      pause: {
        reason: 'exceeded_selling_price',
        upstream_rate: 1.5,
        threshold: 0.8,
        group_id: 11,
        group_name: 'Claude Standard',
        at: '2026-12-05T08:00:00Z'
      }
    })
    const alert = sellingPause.get('[data-testid="upstream-rate-guard-pause-alert"]')
    expect(alert.text()).toContain('pausedReasonSelling')
    expect(alert.text()).toContain('Claude Standard')

    const customPause = mountCard({
      config: { enabled: true, mode: 'custom', max_rate_multiplier: 1.2, auto_resume: false },
      pause: {
        reason: 'exceeded_custom_threshold',
        upstream_rate: 1.8,
        threshold: 1.2
      }
    })
    expect(customPause.get('[data-testid="upstream-rate-guard-pause-alert"]').text()).toContain('pausedReasonCustom')
  })

  it('supports 4-decimal custom threshold input (0.168 / 0.1685) with step=0.0001 and preserves min/max bounds', async () => {
    const wrapper = mountCard({
      config: { enabled: true, mode: 'custom', max_rate_multiplier: 0.168, auto_resume: true }
    })

    const input = wrapper.get('[data-testid="upstream-rate-guard-max-rate"]')
    expect(input.attributes('step')).toBe('0.0001')
    expect(input.attributes('min')).toBe('0')
    expect(input.attributes('max')).toBe('1000')
    expect((input.element as HTMLInputElement).value).toBe('0.168')
    expect(wrapper.get('[data-test="setting-row"]').attributes('data-summary')).toBe('≤ 0.168x')

    await input.setValue('0.1685')
    const emitted = wrapper.emitted('update:config')
    expect(emitted).toHaveLength(1)
    expect(emitted?.[0]?.[0]).toMatchObject({
      enabled: true,
      mode: 'custom',
      max_rate_multiplier: 0.1685
    })

    const fourDecimalSummary = mountCard({
      config: { enabled: true, mode: 'custom', max_rate_multiplier: 0.1685, auto_resume: true },
      pause: {
        reason: 'exceeded_custom_threshold',
        upstream_rate: 0.1875,
        threshold: 0.1685
      }
    })
    expect(fourDecimalSummary.get('[data-test="setting-row"]').attributes('data-summary')).toBe('≤ 0.1685x')
    const alertText = fourDecimalSummary.get('[data-testid="upstream-rate-guard-pause-alert"]').text()
    expect(alertText).toContain('"rate":"0.1875"')
    expect(alertText).toContain('"threshold":"0.1685"')
  })
})
