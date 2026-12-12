import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { defineComponent } from 'vue'
import UpstreamBalanceAlertCard from '../UpstreamBalanceAlertCard.vue'
import type {
  UpstreamBalanceAlertConfig,
  UpstreamBalanceAlertState,
  UpstreamBalancePause,
} from '@/types'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) =>
        params ? `${key}:${JSON.stringify(params)}` : key,
    }),
  }
})

const SettingRowStub = defineComponent({
  props: ['label', 'hint', 'on', 'summary'],
  template: `
    <div data-test="setting-row" :data-on="String(Boolean(on))" :data-summary="summary ?? ''">
      <slot name="control" />
      <slot name="fields" />
    </div>
  `,
})

const ToggleStub = defineComponent({
  props: { modelValue: Boolean, disabled: Boolean },
  emits: ['update:modelValue'],
  template: `<button type="button" :disabled="disabled" @click="$emit('update:modelValue', !modelValue)">{{ modelValue ? 'on' : 'off' }}</button>`,
})

const SelectStub = defineComponent({
  props: { modelValue: String, options: { type: Array, default: () => [] }, disabled: Boolean },
  emits: ['update:modelValue'],
  template: `
    <select :value="modelValue" :disabled="disabled" @change="$emit('update:modelValue', $event.target.value)">
      <option v-for="opt in options" :key="opt.value" :value="opt.value">{{ opt.label }}</option>
    </select>
  `,
})

const InputStub = defineComponent({
  props: { modelValue: [String, Number], disabled: Boolean },
  emits: ['update:modelValue'],
  template: `<input :value="modelValue" :disabled="disabled" @input="$emit('update:modelValue', $event.target.value)" />`,
})

const ButtonStub = defineComponent({
  props: { label: String, disabled: Boolean },
  emits: ['click'],
  template: `<button type="button" :disabled="disabled" @click="$emit('click')">{{ label }}</button>`,
})

const BadgeStub = defineComponent({
  template: `<span data-test="badge"><slot /></span>`,
})

const IconStub = defineComponent({
  template: `<i />`,
})

const AlertStub = defineComponent({
  props: { title: String, description: String },
  template: `<div data-test="alert"><strong>{{ title }}</strong><span>{{ description }}</span></div>`,
})

function mountCard(props: {
  config: UpstreamBalanceAlertConfig
  state?: UpstreamBalanceAlertState | null
  pause?: UpstreamBalancePause | null
  unit?: string | null
  disabled?: boolean
  i18nPrefix?: string
}) {
  return mount(UpstreamBalanceAlertCard, {
    props,
    global: {
      stubs: {
        SettingRow: SettingRowStub,
        Toggle: ToggleStub,
        Select: SelectStub,
        UInput: InputStub,
        UButton: ButtonStub,
        UBadge: BadgeStub,
        UIcon: IconStub,
        UAlert: AlertStub,
      },
    },
  })
}

describe('UpstreamBalanceAlertCard', () => {
  it('stays collapsed when disabled and emits enabled=true with defaults on toggle', async () => {
    const wrapper = mountCard({
      config: {
        enabled: false,
        threshold: null,
        cooldown_minutes: 60,
        notify_email: true,
        notify_bark: true,
        custom_emails: [],
      },
    })

    expect(wrapper.find('[data-testid="upstream-balance-alert-threshold"]').exists()).toBe(false)
    await wrapper.get('[data-testid="upstream-balance-alert-enabled"]').trigger('click')
    const emitted = wrapper.emitted('update:config')
    expect(emitted).toHaveLength(1)
    expect(emitted?.[0]?.[0]).toMatchObject({
      enabled: true,
      cooldown_minutes: 60,
      notify_email: true,
      notify_bark: true,
    })
  })

  it('edits threshold, cooldown, channel toggles, and custom emails with validation', async () => {
    const wrapper = mountCard({
      config: {
        enabled: true,
        threshold: 10,
        cooldown_minutes: 60,
        notify_email: true,
        notify_bark: true,
        custom_emails: ['ops@example.com'],
      },
    })

    expect(wrapper.get('[data-test="setting-row"]').attributes('data-summary')).toContain('< $10')

    await wrapper.get('[data-testid="upstream-balance-alert-threshold"]').setValue('25.5')
    expect(wrapper.emitted('update:config')?.[0]?.[0]).toMatchObject({ threshold: 25.5 })

    await wrapper.get('[data-testid="upstream-balance-alert-cooldown"]').setValue('180')
    expect(wrapper.emitted('update:config')?.[1]?.[0]).toMatchObject({ cooldown_minutes: 180 })

    // Invalid email shows error and does not emit
    await wrapper.get('[data-testid="upstream-balance-alert-email-input"]').setValue('not-an-email')
    await wrapper.get('[data-testid="upstream-balance-alert-email-add"]').trigger('click')
    expect(wrapper.find('[data-testid="upstream-balance-alert-email-error"]').exists()).toBe(true)
    expect(wrapper.emitted('update:config')).toHaveLength(2)

    // Valid email adds lowercased address
    await wrapper.get('[data-testid="upstream-balance-alert-email-input"]').setValue('Alert@Example.ORG')
    await wrapper.get('[data-testid="upstream-balance-alert-email-add"]').trigger('click')
    expect(wrapper.emitted('update:config')?.[2]?.[0]).toMatchObject({
      custom_emails: ['ops@example.com', 'alert@example.org'],
    })

    // Removing an existing email emits updated list
    await wrapper.get('[data-testid="upstream-balance-alert-email-remove-ops@example.com"]').trigger('click')
    expect(wrapper.emitted('update:config')?.[3]?.[0]).toMatchObject({
      custom_emails: [],
    })
  })

  it('shows channel warning when both channels are off and renders alerting & error banners', () => {
    const wrapper = mountCard({
      config: {
        enabled: true,
        threshold: 20,
        cooldown_minutes: 30,
        notify_email: false,
        notify_bark: false,
        custom_emails: [],
      },
      state: {
        alerting: true,
        last_balance: 4.25,
        unit: 'USD',
        last_notified_at: '2026-12-06T10:00:00Z',
        last_error: 'smtp timeout',
      },
      i18nPrefix: 'subsiteAdmin.selfOperated.accounts.balanceAlert',
    })

    expect(wrapper.find('[data-testid="upstream-balance-alert-channel-error"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="upstream-balance-alert-email-input"]').exists()).toBe(false)
    const activeBanner = wrapper.get('[data-testid="upstream-balance-alert-active-banner"]')
    expect(activeBanner.text()).toContain('subsiteAdmin.selfOperated.accounts.balanceAlert.alertingBannerTitle')
    expect(activeBanner.text()).toContain('$4.25')
    expect(activeBanner.text()).toContain('$20')
    expect(wrapper.get('[data-testid="upstream-balance-alert-error-banner"]').text()).toContain('smtp timeout')
  })

  it('uses step="any" for 4-decimal thresholds and falls back to live probe unit when state is absent', async () => {
    const wrapper = mountCard({
      config: {
        enabled: true,
        threshold: 20,
        cooldown_minutes: 60,
        notify_email: true,
        notify_bark: true,
        custom_emails: [],
      },
      unit: 'CNY',
    })

    const thresholdEl = wrapper.get('[data-testid="upstream-balance-alert-threshold"]')
    expect(thresholdEl.attributes('step')).toBe('any')
    expect(wrapper.get('[data-test="setting-row"]').attributes('data-summary')).toContain('< ¥20')

    await thresholdEl.setValue('0.001')
    expect(wrapper.emitted('update:config')?.[0]?.[0]).toMatchObject({ threshold: 0.001 })
  })

  it('configures low-balance auto-pause scheduling fields, clears auto_pause_enabled on top-level disable, and bases banner on live pause prop', async () => {
    const wrapper = mountCard({
      config: {
        enabled: true,
        threshold: 10,
        cooldown_minutes: 60,
        notify_email: true,
        notify_bark: true,
        custom_emails: [],
        auto_pause_enabled: false,
        auto_pause_threshold: null,
        auto_pause_confirm_count: 2,
        auto_resume_enabled: false,
      },
      state: {
        alerting: true,
        last_balance: 0.5,
        unit: 'USD',
        auto_paused_at: '2026-12-11T08:00:00Z',
      },
      pause: null,
    })

    // Historical state.auto_paused_at alone must NOT show auto-paused banner once live pause marker is cleared
    expect(wrapper.find('[data-testid="upstream-balance-alert-auto-pause-threshold"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="upstream-balance-alert-auto-paused-banner"]').exists()).toBe(false)

    // Live pause prop drives the auto-paused banner with pause.threshold and pause.at
    await wrapper.setProps({
      pause: {
        at: '2026-12-11T08:05:00Z',
        reason: 'low_balance',
        balance: 0.5,
        unit: 'USD',
        threshold: 2.5,
        consecutive_low_count: 2,
        observed_at: '2026-12-11T08:04:00Z',
      },
    })
    const pausedBanner = wrapper.get('[data-testid="upstream-balance-alert-auto-paused-banner"]')
    expect(pausedBanner.text()).toContain('$2.5')

    await wrapper.get('[data-testid="upstream-balance-alert-auto-pause-enabled"]').trigger('click')
    expect(wrapper.emitted('update:config')?.[0]?.[0]).toMatchObject({
      auto_pause_enabled: true,
      auto_pause_threshold: 10,
      auto_pause_confirm_count: 2,
      auto_resume_enabled: false,
    })

    await wrapper.setProps({
      config: {
        enabled: true,
        threshold: 10,
        cooldown_minutes: 60,
        notify_email: true,
        notify_bark: true,
        custom_emails: [],
        auto_pause_enabled: true,
        auto_pause_threshold: 5,
        auto_pause_confirm_count: 2,
        auto_resume_enabled: false,
      },
    })

    expect(wrapper.get('[data-test="setting-row"]').attributes('data-summary')).toContain(
      'admin.accounts.upstreamBalanceAlert.autoPauseSummaryBadge',
    )

    await wrapper.get('[data-testid="upstream-balance-alert-auto-pause-threshold"]').setValue('0')
    expect(wrapper.emitted('update:config')?.[1]?.[0]).toMatchObject({
      auto_pause_threshold: 0,
    })

    await wrapper.get('[data-testid="upstream-balance-alert-auto-pause-confirm-count"]').setValue('4')
    expect(wrapper.emitted('update:config')?.[2]?.[0]).toMatchObject({
      auto_pause_confirm_count: 4,
    })

    await wrapper.get('[data-testid="upstream-balance-alert-auto-resume-enabled"]').trigger('click')
    expect(wrapper.emitted('update:config')?.[3]?.[0]).toMatchObject({
      auto_resume_enabled: true,
    })

    // Turning off top-level alert toggle must force auto_pause_enabled=false
    await wrapper.get('[data-testid="upstream-balance-alert-enabled"]').trigger('click')
    expect(wrapper.emitted('update:config')?.[4]?.[0]).toMatchObject({
      enabled: false,
      auto_pause_enabled: false,
    })
  })
})
