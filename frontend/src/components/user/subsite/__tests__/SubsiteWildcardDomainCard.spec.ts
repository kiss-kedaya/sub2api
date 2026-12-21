import { describe, expect, it, vi } from 'vitest'
import { defineComponent } from 'vue'
import { mount } from '@vue/test-utils'
import SubsiteWildcardDomainCard from '../SubsiteWildcardDomainCard.vue'
import { validateSubsiteWildcardPrefix } from '@/utils/subsiteFormat'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      params ? `${key}:${JSON.stringify(params)}` : key,
  }),
}))

const UIconStub = defineComponent({ name: 'UIcon', template: '<span />' })
const UBadgeStub = defineComponent({ name: 'UBadge', template: '<span v-bind="$attrs"><slot /></span>' })
const UAlertStub = defineComponent({
  name: 'UAlert',
  props: { title: { type: String, default: '' } },
  template: '<div v-bind="$attrs">{{ title }}</div>',
})
const UFormFieldStub = defineComponent({
  name: 'UFormField',
  props: { label: { type: String, default: '' } },
  template: '<div><label>{{ label }}</label><slot /></div>',
})
const UInputStub = defineComponent({
  name: 'UInput',
  props: {
    modelValue: { type: String, default: '' },
    size: { type: String, default: '' },
    icon: { type: String, default: '' },
  },
  emits: ['update:modelValue'],
  template: `<input v-bind="$attrs" :value="modelValue" @input="$emit('update:modelValue', $event.target.value)" />`,
})
const USelectStub = defineComponent({
  name: 'USelect',
  props: {
    modelValue: { type: String, default: '' },
    items: { type: Array, default: () => [] },
  },
  emits: ['update:modelValue'],
  template: `
    <select v-bind="$attrs" :value="modelValue" @change="$emit('update:modelValue', $event.target.value)">
      <option v-for="item in items" :key="item.value" :value="item.value">{{ item.label }}</option>
    </select>
  `,
})
const USwitchStub = defineComponent({
  name: 'USwitch',
  props: { modelValue: { type: Boolean, default: false } },
  emits: ['update:modelValue'],
  template: `<input type="checkbox" v-bind="$attrs" :checked="modelValue" @change="$emit('update:modelValue', $event.target.checked)" />`,
})
const UButtonStub = defineComponent({
  name: 'UButton',
  props: { label: { type: String, default: '' }, disabled: { type: Boolean, default: false } },
  template: `<button v-bind="$attrs" :disabled="disabled">{{ label }}</button>`,
})

const globalStubs = {
  Icon: UIconStub,
  UIcon: UIconStub,
  Badge: UBadgeStub,
  UBadge: UBadgeStub,
  Alert: UAlertStub,
  UAlert: UAlertStub,
  FormField: UFormFieldStub,
  UFormField: UFormFieldStub,
  Input: UInputStub,
  UInput: UInputStub,
  Select: USelectStub,
  USelect: USelectStub,
  Switch: USwitchStub,
  USwitch: USwitchStub,
  Button: UButtonStub,
  UButton: UButtonStub,
}

describe('validateSubsiteWildcardPrefix', () => {
  it('accepts valid prefixes and rejects invalid or reserved labels', () => {
    expect(validateSubsiteWildcardPrefix('Nova-01')).toEqual({ valid: true, normalized: 'nova-01' })
    expect(validateSubsiteWildcardPrefix('ab')).toMatchObject({ valid: false, reason: 'invalid' })
    expect(validateSubsiteWildcardPrefix('-abc')).toMatchObject({ valid: false, reason: 'invalid' })
    expect(validateSubsiteWildcardPrefix('abc-')).toMatchObject({ valid: false, reason: 'invalid' })
    expect(validateSubsiteWildcardPrefix('admin')).toMatchObject({ valid: false, reason: 'reserved' })
    expect(validateSubsiteWildcardPrefix('www')).toMatchObject({ valid: false, reason: 'reserved' })
    expect(validateSubsiteWildcardPrefix('cf')).toMatchObject({ valid: false, reason: 'reserved' })
    expect(validateSubsiteWildcardPrefix('xn--test')).toMatchObject({ valid: false, reason: 'reserved' })
  })
})

describe('SubsiteWildcardDomainCard (#1034)', () => {
  it('validates prefix in real time, shows live preview, and emits normalized claim payload', async () => {
    const wrapper = mount(SubsiteWildcardDomainCard, {
      props: {
        baseDomains: ['sites.neutral-hub.net', 'app.neutral-two.org'],
        maxPerSubsite: 2,
        usedCount: 0,
      },
      global: { stubs: globalStubs },
    })

    const input = wrapper.find('[data-testid="wildcard-prefix-input"]')
    await input.setValue('admin')
    expect(wrapper.find('[data-testid="wildcard-prefix-error"]').text()).toContain('reservedPrefix')
    expect(wrapper.find('[data-testid="wildcard-claim-submit"]').attributes('disabled')).toBeDefined()

    await input.setValue('My-Studio')
    expect(wrapper.find('[data-testid="wildcard-prefix-error"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="wildcard-domain-preview"]').text()).toContain(
      'https://my-studio.sites.neutral-hub.net',
    )

    await wrapper.find('[data-testid="wildcard-base-domain-select"]').setValue('app.neutral-two.org')
    expect(wrapper.find('[data-testid="wildcard-domain-preview"]').text()).toContain(
      'https://my-studio.app.neutral-two.org',
    )

    await wrapper.find('form').trigger('submit.prevent')
    expect(wrapper.emitted('claim')).toEqual([
      [{ prefix: 'my-studio', base_domain: 'app.neutral-two.org', is_primary: true }],
    ])
  })

  it('displays quota-reached notice when usedCount reaches maxPerSubsite', () => {
    const wrapper = mount(SubsiteWildcardDomainCard, {
      props: {
        baseDomains: ['sites.neutral-hub.net'],
        maxPerSubsite: 1,
        usedCount: 1,
      },
      global: { stubs: globalStubs },
    })

    expect(wrapper.find('[data-testid="wildcard-quota-reached-alert"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="wildcard-prefix-input"]').exists()).toBe(false)
  })

  it('shows serverError inline and emits clear-error when input changes', async () => {
    const wrapper = mount(SubsiteWildcardDomainCard, {
      props: {
        baseDomains: ['sites.neutral-hub.net'],
        maxPerSubsite: 2,
        usedCount: 0,
        serverError: '此前缀由平台保留，请更换',
      },
      global: { stubs: globalStubs },
    })

    const input = wrapper.find('[data-testid="wildcard-prefix-input"]')
    await input.setValue('shop')
    expect(wrapper.find('[data-testid="wildcard-prefix-error"]').text()).toBe('此前缀由平台保留，请更换')
    expect(wrapper.emitted('clear-error')).toBeTruthy()
  })
})
