import { beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { defineComponent, ref } from 'vue'
import ZeroOutputBillingPolicySection from '../ZeroOutputBillingPolicySection.vue'
import type { AccountZeroOutputProfile, ZeroOutputClientCancelPolicy } from '@/types'

const copyToClipboardMock = vi.fn().mockResolvedValue(true)

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({
    copyToClipboard: copyToClipboardMock,
  }),
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      params ? `${key}:${JSON.stringify(params)}` : key,
  }),
}))

const SelectStub = defineComponent({
  props: {
    modelValue: { type: [String, Number, Boolean, null], default: '' },
    options: { type: Array, default: () => [] },
  },
  emits: ['update:modelValue'],
  template: `
    <div data-testid="select-stub">
      <button
        v-for="opt in options"
        :key="String(opt.value)"
        type="button"
        :data-option-value="String(opt.value)"
        @click="$emit('update:modelValue', opt.value)"
      >
        {{ opt.label }}
      </button>
    </div>
  `,
})

const UInputStub = defineComponent({
  props: {
    modelValue: { type: String, default: '' },
    placeholder: { type: String, default: '' },
  },
  emits: ['update:modelValue'],
  template: `
    <input
      v-bind="$attrs"
      :value="modelValue"
      :placeholder="placeholder"
      @input="$emit('update:modelValue', $event.target.value)"
    />
  `,
})

const UButtonStub = defineComponent({
  props: {
    label: { type: String, default: '' },
    loading: { type: Boolean, default: false },
  },
  emits: ['click'],
  template: '<button v-bind="$attrs" type="button" @click="$emit(\'click\', $event)">{{ label }}</button>',
})

const HelpTooltipStub = { template: '<div><slot /></div>' }
const IconStub = { template: '<span />' }

const sampleProfile: AccountZeroOutputProfile = {
  account_id: 920001,
  effective_policy: 'bill_after_accepted',
  configured_policy: '',
  default_policy: 'bill_after_accepted',
  vendor_fingerprint: 'new-api',
  relay_keepalive_events: ['response.relay_ready'],
  buckets: [
    {
      progress: 'none',
      phase: 'pre_header_client_cancel',
      count: 12,
      total_pre_waive_cost: 0.045123,
      sample_upstream_request_ids: ['demo-upstream-alpha-001', 'demo-upstream-alpha-002'],
    },
    {
      progress: 'accepted',
      phase: 'post_header_client_cancel',
      count: 3,
      total_pre_waive_cost: 0.0215,
      sample_upstream_request_ids: ['demo-upstream-beta-003'],
    },
  ],
  recommendation: 'waive_always',
  recommendation_reason: 'Demo upstream new-api does not charge for 0-output client cancels.',
}

describe('ZeroOutputBillingPolicySection', () => {
  beforeEach(() => {
    copyToClipboardMock.mockClear()
  })

  it('uses Select.vue with zero native <select> elements and updates policy, keepalive tags, and vendor fingerprint', async () => {
    const Host = defineComponent({
      components: { ZeroOutputBillingPolicySection },
      setup() {
        const policy = ref<ZeroOutputClientCancelPolicy>('')
        const keepaliveEvents = ref<string[]>([])
        const vendorFingerprint = ref('')
        return { policy, keepaliveEvents, vendorFingerprint }
      },
      template: `
        <ZeroOutputBillingPolicySection
          v-model:policy="policy"
          v-model:keepalive-events="keepaliveEvents"
          v-model:vendor-fingerprint="vendorFingerprint"
        />
      `,
    })

    const wrapper = mount(Host, {
      global: {
        stubs: {
          Select: SelectStub,
          UInput: UInputStub,
          UButton: UButtonStub,
          HelpTooltip: HelpTooltipStub,
          Icon: IconStub,
        },
      },
    })

    expect(wrapper.findAll('select')).toHaveLength(0)

    await wrapper.get('[data-option-value="waive_always"]').trigger('click')
    expect(wrapper.vm.policy).toBe('waive_always')
    expect(wrapper.get('[data-testid="zero-output-policy-description"]').text()).toContain(
      'admin.accounts.zeroOutputBilling.policyDescriptions.waive_always',
    )

    const input = wrapper.get('[data-testid="relay-keepalive-events-input"]')
    await input.setValue('Response.Relay_Ready')
    await input.trigger('keydown', { key: 'Enter' })
    expect(wrapper.vm.keepaliveEvents).toEqual(['response.relay_ready'])

    await wrapper.get('[data-testid="relay-keepalive-preset-codex.client.keepalive"]').trigger('click')
    expect(wrapper.vm.keepaliveEvents).toEqual(['response.relay_ready', 'codex.client.keepalive'])

    await wrapper.get('[data-testid="vendor-fingerprint-preset-sub2api"]').trigger('click')
    expect(wrapper.vm.vendorFingerprint).toBe('sub2api')
    expect(wrapper.get('[data-testid="zero-output-vendor-preview-badge"]').text()).toBe('sub2api')

    wrapper.unmount()
  })

  it('loads 24h/72h profile, copies sample upstream IDs, and applies recommended policy in 1 click', async () => {
    const loadProfileFn = vi.fn().mockResolvedValue(sampleProfile)
    const Host = defineComponent({
      components: { ZeroOutputBillingPolicySection },
      setup() {
        const policy = ref<ZeroOutputClientCancelPolicy>('')
        const keepaliveEvents = ref<string[]>([])
        const vendorFingerprint = ref('')
        return { policy, keepaliveEvents, vendorFingerprint, loadProfileFn }
      },
      template: `
        <ZeroOutputBillingPolicySection
          v-model:policy="policy"
          v-model:keepalive-events="keepaliveEvents"
          v-model:vendor-fingerprint="vendorFingerprint"
          :account-id="920001"
          :load-profile-fn="loadProfileFn"
        />
      `,
    })

    const wrapper = mount(Host, {
      global: {
        stubs: {
          Select: SelectStub,
          UInput: UInputStub,
          UButton: UButtonStub,
          HelpTooltip: HelpTooltipStub,
          Icon: IconStub,
        },
      },
    })

    await wrapper.get('[data-testid="zero-output-profile-load-btn"]').trigger('click')
    await flushPromises()

    expect(loadProfileFn).toHaveBeenCalledWith(920001, 24)
    expect(wrapper.get('[data-testid="zero-output-profile-vendor"]').text()).toBe('new-api')
    expect(wrapper.findAll('[data-testid="zero-output-profile-bucket"]')).toHaveLength(2)

    const sampleChip = wrapper.findAll('[data-testid="zero-output-profile-sample-id"]')[0]
    await sampleChip.trigger('click')
    await flushPromises()
    expect(copyToClipboardMock).toHaveBeenCalledWith(
      'demo-upstream-alpha-001',
      'admin.accounts.zeroOutputBilling.profile.idCopied',
    )

    await wrapper.get('[data-testid="zero-output-apply-recommendation"]').trigger('click')
    expect(wrapper.vm.policy).toBe('waive_always')
    expect(wrapper.vm.vendorFingerprint).toBe('new-api')
    expect(wrapper.get('[data-testid="zero-output-profile-applied-hint"]').exists()).toBe(true)

    await wrapper.get('[data-testid="zero-output-profile-hours-72"]').trigger('click')
    await flushPromises()
    expect(loadProfileFn).toHaveBeenLastCalledWith(920001, 72)

    wrapper.unmount()
  })
})
