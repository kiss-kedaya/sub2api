import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import { defineComponent, h } from 'vue'
import PricingEntryCard from '../PricingEntryCard.vue'
import {
  apiVideoPricingToForm,
  createDefaultTimePricingForm,
  createDefaultVideoPricingForm,
  formVideoPricingToAPI,
  type PricingFormEntry,
} from '../types'

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string) => key,
    }),
  }
})

const UCollapsibleStub = defineComponent({
  props: { open: Boolean },
  emits: ['update:open'],
  setup(_props, { slots }) {
    return () => h('div', [slots.default?.(), slots.content?.()])
  },
})

const UFormFieldStub = defineComponent({
  props: { label: String, hint: String },
  setup(props, { slots }) {
    return () => h('label', [h('span', props.label), props.hint ? h('span', { class: 'hint' }, props.hint) : null, slots.default?.()])
  },
})

const UInputStub = defineComponent({
  props: { modelValue: [String, Number], placeholder: String, type: String },
  emits: ['update:modelValue', 'input'],
  setup(props, { emit, attrs }) {
    return () =>
      h('input', {
        ...attrs,
        type: props.type || 'text',
        value: props.modelValue ?? '',
        placeholder: props.placeholder,
        onInput: (e: Event) => {
          emit('input', e)
          emit('update:modelValue', (e.target as HTMLInputElement).value)
        },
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

const SelectStub = defineComponent({
  props: { modelValue: [String, Number, Boolean], options: Array },
  emits: ['update:modelValue'],
  setup(props, { emit, attrs }) {
    return () =>
      h(
        'select',
        {
          ...attrs,
          value: String(props.modelValue ?? ''),
          onChange: (e: Event) => emit('update:modelValue', (e.target as HTMLSelectElement).value),
        },
        ((props.options as { value: string; label: string }[]) || []).map(opt =>
          h('option', { value: String(opt.value) }, opt.label),
        ),
      )
  },
})

const ModelTagInputStub = defineComponent({
  props: { models: Array },
  emits: ['update:models'],
  setup(_props, { emit }) {
    return () =>
      h('button', {
        type: 'button',
        'data-testid': 'add-deepseek-model',
        onClick: () => emit('update:models', ['deepseek-v4-pro']),
      }, 'add-model')
  },
})

const baseEntry = (overrides: Partial<PricingFormEntry> = {}): PricingFormEntry => ({
  _uid: 'p1',
  models: [],
  billing_mode: 'token',
  pricing_currency: 'USD',
  cny_exchange_rate: null,
  input_price: null,
  output_price: null,
  cache_write_price: null,
  cache_write_1h_price: null,
  cache_write_12h_price: null,
  cache_read_price: null,
  image_input_price: null,
  image_output_price: null,
  per_request_price: null,
  intervals: [],
  time_pricing: createDefaultTimePricingForm(),
  video_pricing: createDefaultVideoPricingForm(),
  ...overrides,
})

const globalStubs = {
  UCollapsible: UCollapsibleStub,
  UFormField: UFormFieldStub,
  UInput: UInputStub,
  UButton: UButtonStub,
  UBadge: true,
  UIcon: true,
  Select: SelectStub,
  ModelTagInput: ModelTagInputStub,
  TimePricingSection: true,
}

describe('PricingEntryCard domestic CNY & video pricing', () => {
  it('switches to CNY currency, renders ¥/MTok labels, and displays CNY exchange rate input', async () => {
    const wrapper = mount(PricingEntryCard, {
      props: {
        entry: baseEntry({ pricing_currency: 'CNY' }),
        platform: 'deepseek',
        channelCnyExchangeRate: 7.14,
      },
      global: { stubs: globalStubs },
    })

    expect(wrapper.text()).toContain('¥/MTok')
    const rateInput = wrapper.find('[data-testid="pricing-entry-cny-rate"]')
    expect(rateInput.exists()).toBe(true)
    expect(rateInput.attributes('placeholder')).toBe('7.14')
  })

  it('auto-fills CNY official pricing and official peak schedule for domestic models', async () => {
    const fetchDefault = vi.fn().mockResolvedValue({
      found: true,
      is_domestic: true,
      vendor: 'deepseek',
      billing_mode: 'token',
      suggested_currency: 'CNY',
      cny_exchange_rate: 7.14,
      cny_pricing: {
        input_price: 4.5e-6,
        output_price: 13.5e-6,
        cache_read_price: 0.15e-6,
      },
      official_time_pricing: {
        timezone: 'Asia/Shanghai',
        weekdays_only: true,
        periods: [
          { start_time: '09:00:00', end_time: '12:00:00', multiplier: 2.0 },
          { start_time: '14:00:00', end_time: '18:00:00', multiplier: 2.0 },
        ],
      },
    })

    const wrapper = mount(PricingEntryCard, {
      props: {
        entry: baseEntry(),
        platform: 'deepseek',
        enableTimePricing: true,
        fetchModelDefaultPricing: fetchDefault,
      },
      global: { stubs: globalStubs },
    })

    await wrapper.find('[data-testid="add-deepseek-model"]').trigger('click')
    await Promise.resolve()
    await Promise.resolve()

    const emitted = wrapper.emitted('update')
    expect(emitted).toBeTruthy()
    const latest = emitted![emitted!.length - 1][0] as PricingFormEntry
    expect(latest.pricing_currency).toBe('CNY')
    expect(latest.input_price).toBe(4.5)
    expect(latest.output_price).toBe(13.5)
    expect(latest.cache_read_price).toBe(0.15)
    expect(latest.time_pricing.weekdays_only).toBe(true)
    expect(latest.time_pricing.periods).toHaveLength(2)
  })

  it('applies Kling domestic video preset with CNY currency, audio multiplier, and duration tiers', async () => {
    const wrapper = mount(PricingEntryCard, {
      props: {
        entry: baseEntry({ billing_mode: 'video' }),
        platform: 'openai',
      },
      global: { stubs: globalStubs },
    })

    const klingBtn = wrapper.find('[data-testid="media-preset-kling"]')
    expect(klingBtn.exists()).toBe(true)
    await klingBtn.trigger('click')

    const emitted = wrapper.emitted('update')
    expect(emitted).toBeTruthy()
    const updated = emitted![emitted!.length - 1][0] as PricingFormEntry
    expect(updated.models).toEqual(['kling-v2'])
    expect(updated.billing_mode).toBe('video')
    expect(updated.pricing_currency).toBe('CNY')
    expect(updated.video_pricing?.audio_multiplier).toBe(2)
    expect(updated.video_pricing?.duration_tiers).toHaveLength(4)
    expect(updated.intervals.map(iv => iv.tier_label)).toEqual(['720p', '1080p'])
  })

  it('adds a video duration tier in video billing mode', async () => {
    const wrapper = mount(PricingEntryCard, {
      props: {
        entry: baseEntry({ billing_mode: 'video', pricing_currency: 'CNY' }),
        platform: 'openai',
      },
      global: { stubs: globalStubs },
    })

    await wrapper.find('[data-testid="add-video-duration-tier"]').trigger('click')
    const emitted = wrapper.emitted('update')
    expect(emitted).toBeTruthy()
    const updated = emitted![emitted!.length - 1][0] as PricingFormEntry
    expect(updated.video_pricing?.duration_tiers).toHaveLength(1)
    expect(updated.video_pricing?.duration_tiers[0].resolution).toBe('720p')
    expect(updated.video_pricing?.duration_tiers[0].duration_seconds).toBe(5)
  })

  it('hides currency and video controls and falls back to USD auto-fill when disabled (account-stats rules)', async () => {
    const fetchMock = vi.fn().mockResolvedValue({
      found: true,
      is_domestic: true,
      billing_mode: 'token',
      input_price: 4.5 / 7.14 / 1_000_000,
      output_price: 13.5 / 7.14 / 1_000_000,
      cny_pricing: {
        input_price: 4.5 / 1_000_000,
        output_price: 13.5 / 1_000_000,
      },
    })

    const wrapper = mount(PricingEntryCard, {
      props: {
        entry: baseEntry({ pricing_currency: 'USD' }),
        platform: 'deepseek',
        enableCurrencyPricing: false,
        enableVideoPricing: false,
        fetchModelDefaultPricing: fetchMock,
      },
      global: { stubs: globalStubs },
    })

    expect(wrapper.find('[data-testid="pricing-entry-currency"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="pricing-entry-cny-rate"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="media-pricing-presets"]').exists()).toBe(false)
    expect(wrapper.text()).toContain('$/MTok')
    expect(wrapper.text()).not.toContain('¥/MTok')

    await wrapper.find('[data-testid="add-deepseek-model"]').trigger('click')
    await Promise.resolve()
    await Promise.resolve()

    const emitted = wrapper.emitted('update')
    expect(emitted).toBeTruthy()
    const latest = emitted![emitted!.length - 1][0] as PricingFormEntry
    expect(latest.pricing_currency).toBe('USD')
    expect(latest.input_price).toBeCloseTo(4.5 / 7.14, 4)
  })

  it('resets currency to USD on generic non-domestic auto-fill and honors enableOfficialPeakAutoFill=false', async () => {
    const fetchUsdMock = vi.fn().mockResolvedValue({
      found: true,
      is_domestic: false,
      input_price: 2.5 / 1_000_000,
      output_price: 10 / 1_000_000,
    })

    const usdWrapper = mount(PricingEntryCard, {
      props: {
        entry: baseEntry({ pricing_currency: 'CNY', cny_exchange_rate: 7.2 }),
        platform: 'openai',
        fetchModelDefaultPricing: fetchUsdMock,
      },
      global: { stubs: globalStubs },
    })

    await usdWrapper.find('[data-testid="add-deepseek-model"]').trigger('click')
    await Promise.resolve()
    await Promise.resolve()
    const usdLatest = usdWrapper.emitted('update')!.at(-1)![0] as PricingFormEntry
    expect(usdLatest.pricing_currency).toBe('USD')
    expect(usdLatest.cny_exchange_rate).toBeNull()
    expect(usdLatest.input_price).toBe(2.5)

    // When channel official-peak option is off, auto-fill skips installing official periods.
    const fetchDomesticMock = vi.fn().mockResolvedValue({
      found: true,
      is_domestic: true,
      billing_mode: 'token',
      cny_pricing: { input_price: 4.5 / 1_000_000, output_price: 13.5 / 1_000_000 },
      official_time_pricing: {
        timezone: 'Asia/Shanghai',
        weekdays_only: true,
        periods: [{ start_time: '09:00', end_time: '12:00', multiplier: 2 }],
      },
    })
    const peakOffWrapper = mount(PricingEntryCard, {
      props: {
        entry: baseEntry({ pricing_currency: 'CNY' }),
        platform: 'deepseek',
        enableTimePricing: true,
        enableOfficialPeakAutoFill: false,
        fetchModelDefaultPricing: fetchDomesticMock,
      },
      global: { stubs: globalStubs },
    })
    await peakOffWrapper.find('[data-testid="add-deepseek-model"]').trigger('click')
    await Promise.resolve()
    await Promise.resolve()
    const peakOffLatest = peakOffWrapper.emitted('update')!.at(-1)![0] as PricingFormEntry
    expect(peakOffLatest.pricing_currency).toBe('CNY')
    expect(peakOffLatest.time_pricing.periods).toHaveLength(0)

    // Configured video duration tiers block auto-fill lookup so existing tiers are never overwritten.
    const tierFetchMock = vi.fn()
    const tierWrapper = mount(PricingEntryCard, {
      props: {
        entry: baseEntry({
          billing_mode: 'video',
          video_pricing: {
            unit: 'per_request',
            audio_price: null,
            audio_multiplier: null,
            duration_tiers: [{ resolution: '720p', duration_seconds: 5, with_audio: 'any', price: 2, unit: 'per_request' }],
          },
        }),
        platform: 'openai',
        fetchModelDefaultPricing: tierFetchMock,
      },
      global: { stubs: globalStubs },
    })
    await tierWrapper.find('[data-testid="add-deepseek-model"]').trigger('click')
    await Promise.resolve()
    expect(tierFetchMock).not.toHaveBeenCalled()
  })

  it('preserves input_image_* (#1503) and input_video_* (#1505) fields across apiVideoPricingToForm and formVideoPricingToAPI round-trips', () => {
    const apiPricing = {
      unit: 'per_second' as const,
      audio_price: null,
      audio_multiplier: null,
      duration_tiers: [],
      input_image_free_count: 1,
      input_image_price: 0.05,
      input_video_prices: { '480p': 0.02, '768p': 0.04, '1080p': 0.08 },
      input_video_reserve_seconds: 10,
    }

    const form = apiVideoPricingToForm(apiPricing)
    expect(form.input_image_free_count).toBe(1)
    expect(form.input_image_price).toBe(0.05)
    expect(form.input_video_prices).toEqual({ '480p': 0.02, '768p': 0.04, '1080p': 0.08 })
    expect(form.input_video_reserve_seconds).toBe(10)

    // Editing unrelated fields and serializing back must NOT collapse to null or drop the fields.
    const serialized = formVideoPricingToAPI('video', form)
    expect(serialized).toEqual(apiPricing)

    // Explicit 0 values are preserved too (free count 0, explicit free price 0).
    const zeroOnly = apiVideoPricingToForm({
      input_image_free_count: 0,
      input_image_price: 0,
      input_video_prices: { '768p': 0 },
      input_video_reserve_seconds: 0,
    })
    expect(formVideoPricingToAPI('video', zeroOnly)).toEqual({
      unit: 'per_second',
      audio_price: null,
      audio_multiplier: null,
      duration_tiers: [],
      input_image_free_count: 0,
      input_image_price: 0,
      input_video_prices: { '768p': 0 },
      input_video_reserve_seconds: 0,
    })
  })
})
