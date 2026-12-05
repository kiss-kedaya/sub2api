import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { defineComponent, h } from 'vue'
import SubsiteGroupMediaPricingSection, {
  type SubsiteGroupMediaPricingForm,
} from '../SubsiteGroupMediaPricingSection.vue'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string) => key,
    locale: { value: 'zh-CN' },
  }),
}))

const UCollapsibleStub = defineComponent({
  props: { open: Boolean },
  emits: ['update:open'],
  setup(_props, { slots }) {
    return () => h('div', [slots.default?.(), slots.content?.()])
  },
})

const UFormFieldStub = defineComponent({
  props: { label: String },
  setup(props, { slots }) {
    return () => h('label', [h('span', props.label), slots.default?.()])
  },
})

const UInputStub = defineComponent({
  props: { modelValue: [String, Number], placeholder: String, type: String },
  emits: ['update:modelValue'],
  setup(props, { emit, attrs }) {
    return () =>
      h('input', {
        ...attrs,
        type: props.type || 'text',
        value: props.modelValue ?? '',
        placeholder: props.placeholder,
        onInput: (e: Event) => emit('update:modelValue', (e.target as HTMLInputElement).value),
      })
  },
})

const UButtonStub = defineComponent({
  props: { label: String, disabled: Boolean },
  emits: ['click'],
  setup(props, { emit, attrs }) {
    return () =>
      h('button', { ...attrs, type: 'button', disabled: props.disabled, onClick: (e: MouseEvent) => emit('click', e) }, props.label)
  },
})

const emptyForm = (): SubsiteGroupMediaPricingForm => ({
  image_price_1k: '',
  image_price_2k: '',
  image_price_4k: '',
  video_price_480p: '',
  video_price_720p: '',
  video_price_1080p: '',
  video_model_prices: {},
})

const stubs = {
  UCollapsible: UCollapsibleStub,
  UFormField: UFormFieldStub,
  UInput: UInputStub,
  UButton: UButtonStub,
  UBadge: true,
  UIcon: true,
  MiniMaxH3PricingFields: defineComponent({
    name: 'MiniMaxH3PricingFields',
    props: { modelValue: Object },
    emits: ['update:modelValue'],
    setup(props, { emit }) {
      return () =>
        h('div', { 'data-testid': 'minimax-h3-stub', 'data-has-h3': String(Boolean(props.modelValue && 'minimax-h3' in props.modelValue)) }, [
          h('button', {
            type: 'button',
            'data-testid': 'enable-minimax-h3-empty',
            onClick: () => emit('update:modelValue', { 'minimax-h3': { per_second: null } }),
          }, 'enable'),
        ])
    },
  }),
}

describe('SubsiteGroupMediaPricingSection', () => {
  it('updates image and video resolution prices and adds domestic video model presets', async () => {
    const wrapper = mount(SubsiteGroupMediaPricingSection, {
      props: {
        platform: 'openai',
        modelValue: emptyForm(),
      },
      global: { stubs },
    })

    await wrapper.find('[data-testid="self-operated-group-image-1k"]').setValue('0.03')
    let emitted = wrapper.emitted('update:modelValue')!
    expect((emitted[emitted.length - 1][0] as SubsiteGroupMediaPricingForm).image_price_1k).toBe('0.03')

    await wrapper.find('[data-testid="self-operated-video-preset-kling-v2"]').trigger('click')
    emitted = wrapper.emitted('update:modelValue')!
    const afterPreset = emitted[emitted.length - 1][0] as SubsiteGroupMediaPricingForm
    expect(afterPreset.video_model_prices['kling-v2']).toEqual({ '720p': '0.056', '1080p': '0.098' })

    // MiniMax-H3 section is hidden for non-minimax platforms.
    expect(wrapper.find('[data-testid="minimax-h3-stub"]').exists()).toBe(false)
  })

  it('adds custom video model and shows MiniMax-H3 fields when platform is minimax', async () => {
    const wrapper = mount(SubsiteGroupMediaPricingSection, {
      props: {
        platform: 'minimax',
        modelValue: emptyForm(),
      },
      global: { stubs },
    })

    expect(wrapper.find('[data-testid="minimax-h3-stub"]').exists()).toBe(true)

    await wrapper.find('[data-testid="self-operated-video-custom-model-input"]').setValue('Vidu-2.0')
    await wrapper.find('[data-testid="self-operated-video-custom-model-add"]').trigger('click')
    const emitted = wrapper.emitted('update:modelValue')!
    const updated = emitted[emitted.length - 1][0] as SubsiteGroupMediaPricingForm
    expect(updated.video_model_prices['vidu-2.0']).toEqual({ '480p': '', '720p': '', '1080p': '' })
  })

  it('preserves incomplete MiniMax-H3 draft values so the toggle does not snap back to disabled', async () => {
    const wrapper = mount(SubsiteGroupMediaPricingSection, {
      props: {
        platform: 'minimax',
        modelValue: emptyForm(),
      },
      global: { stubs },
    })

    await wrapper.find('[data-testid="enable-minimax-h3-empty"]').trigger('click')
    const emitted = wrapper.emitted('update:modelValue')!
    const draft = emitted[emitted.length - 1][0] as SubsiteGroupMediaPricingForm
    expect(draft.video_model_prices['minimax-h3']).toEqual({ per_second: '' })

    await wrapper.setProps({ modelValue: draft })
    expect(wrapper.find('[data-testid="minimax-h3-stub"]').attributes('data-has-h3')).toBe('true')
  })
})
