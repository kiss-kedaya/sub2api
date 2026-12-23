import { defineComponent } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { Channel, CreateChannelRequest, ModelDefaultPricing, UpdateChannelRequest } from '@/api/admin/channels'
import ChannelFormDialog from '../ChannelFormDialog.vue'
import PricingEntryCard from '../PricingEntryCard.vue'
import type { ChannelsAdapter, ChannelGroupOption } from '../channelAdapter'

const { showSuccess, showError } = vi.hoisted(() => ({
  showSuccess: vi.fn(),
  showError: vi.fn(),
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showSuccess,
    showError,
  }),
}))

vi.mock('vue-i18n', async (importOriginal) => ({
  ...(await importOriginal<typeof import('vue-i18n')>()),
  useI18n: () => ({
    t: (key: string, fallbackOrParams?: unknown) =>
      typeof fallbackOrParams === 'string' ? fallbackOrParams : key,
  }),
}))

const sampleGroups: ChannelGroupOption[] = [
  { id: 11, name: 'Anthropic Main', platform: 'anthropic', rate_multiplier: 1, account_count: 2 },
  { id: 22, name: 'OpenAI Main', platform: 'openai', rate_multiplier: 1, account_count: 3 },
]

function makeChannel(overrides: Partial<Channel> = {}): Channel {
  return {
    id: 1,
    name: 'Channel Alpha',
    description: '',
    status: 'active',
    billing_model_source: 'channel_mapped',
    restrict_models: false,
    features_config: {},
    group_ids: [11],
    model_pricing: [],
    model_mapping: {},
    apply_pricing_to_account_stats: false,
    account_stats_pricing_rules: [],
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z',
    ...overrides,
  }
}

function createAdapter(overrides: Partial<ChannelsAdapter> = {}): ChannelsAdapter {
  return {
    listChannels: vi.fn().mockResolvedValue({ items: [], total: 0 }),
    getChannelById: vi.fn(),
    createChannel: vi.fn().mockResolvedValue(makeChannel({ id: 99 })),
    updateChannel: vi.fn().mockResolvedValue(makeChannel()),
    deleteChannel: vi.fn().mockResolvedValue(undefined),
    getModelDefaultPricing: vi.fn().mockResolvedValue({ found: false } satisfies ModelDefaultPricing),
    syncPricingModels: vi.fn().mockResolvedValue({ models: [] }),
    listGroups: vi.fn().mockResolvedValue(sampleGroups),
    allowCompositeGroups: true,
    allowPlatformFeatureToggles: true,
    allowAccountStatsRules: true,
    ...overrides,
  }
}

const BaseDialogStub = defineComponent({
  props: ['show', 'title'],
  emits: ['close'],
  template: '<section v-if="show" data-testid="channel-dialog"><slot /><slot name="footer" /></section>',
})

const UCollapsibleStub = defineComponent({
  props: ['open'],
  emits: ['update:open'],
  template: '<div data-testid="pricing-collapsible"><slot /><slot name="content" /></div>',
})

const ModelTagInputStub = defineComponent({
  name: 'ModelTagInput',
  props: ['models', 'platform', 'placeholder'],
  emits: ['update:models'],
  template: '<div data-testid="model-tag-input-stub" :data-models="(models || []).join(\',\')" />',
})

function mountDialog(options: {
  show?: boolean
  channel?: Channel | null
  adapter?: ChannelsAdapter
  groups?: ChannelGroupOption[]
  realPricingCard?: boolean
} = {}) {
  const adapter = options.adapter ?? createAdapter()
  return {
    adapter,
    wrapper: mount(ChannelFormDialog, {
      props: {
        show: options.show ?? true,
        channel: options.channel ?? null,
        adapter,
        groups: options.groups ?? sampleGroups,
        allChannelsForConflict: [],
      },
      global: {
        stubs: {
          BaseDialog: BaseDialogStub,
          Select: true,
          Icon: true,
          PlatformIcon: true,
          ...(options.realPricingCard
            ? {
                UCollapsible: UCollapsibleStub,
                ModelTagInput: ModelTagInputStub,
                TimePricingSection: true,
              }
            : {
                PricingEntryCard: true,
              }),
        },
      },
    }),
  }
}

describe('ChannelFormDialog regressions', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('round-trips ultrafast_multiplier, validates positive numbers, and keeps unset values omitted', async () => {
    const updateChannel = vi.fn().mockResolvedValue(makeChannel())
    const adapter = createAdapter({ updateChannel })

    const { wrapper } = mountDialog({
      channel: makeChannel({
        model_pricing: [
          {
            platform: 'anthropic',
            models: ['claude-sonnet-4-5'],
            billing_mode: 'token',
            input_price: 3e-6,
            output_price: 15e-6,
            cache_write_price: null,
            cache_read_price: null,
            fast_multiplier: 2,
            flex_multiplier: 0.5,
            ultrafast_multiplier: 4.5,
            max_reasoning_effort_multiplier: null,
            image_input_price: null,
            image_output_price: null,
            per_request_price: null,
            intervals: [],
            time_pricing: null,
          },
          {
            platform: 'anthropic',
            models: ['claude-haiku-4-5'],
            billing_mode: 'token',
            input_price: 1e-6,
            output_price: 5e-6,
            cache_write_price: null,
            cache_read_price: null,
            fast_multiplier: null,
            flex_multiplier: null,
            max_reasoning_effort_multiplier: null,
            image_input_price: null,
            image_output_price: null,
            per_request_price: null,
            intervals: [],
            time_pricing: null,
          },
        ],
      }),
      adapter,
      realPricingCard: true,
    })
    await flushPromises()

    const cards = wrapper.findAllComponents(PricingEntryCard)
    expect(cards).toHaveLength(2)
    expect(cards[0].props('entry').ultrafast_multiplier).toBe(4.5)
    expect(cards[1].props('entry').ultrafast_multiplier).toBeUndefined()

    // Invalid non-positive ultrafast_multiplier must be rejected before submission
    cards[0].vm.$emit('update', {
      ...cards[0].props('entry'),
      ultrafast_multiplier: '0',
    })
    await flushPromises()
    await wrapper.get('#channel-form').trigger('submit')
    await flushPromises()
    expect(showError).toHaveBeenCalled()
    expect(updateChannel).not.toHaveBeenCalled()

    // Valid edit round-trips as number, while unset entry stays omitted and _uid is stripped
    showError.mockClear()
    cards[0].vm.$emit('update', {
      ...cards[0].props('entry'),
      ultrafast_multiplier: '6.25',
    })
    await flushPromises()
    await wrapper.get('#channel-form').trigger('submit')
    await flushPromises()

    expect(showError).not.toHaveBeenCalled()
    expect(updateChannel).toHaveBeenCalledOnce()
    const payload = updateChannel.mock.calls[0][1] as UpdateChannelRequest
    expect(payload.model_pricing?.[0].ultrafast_multiplier).toBe(6.25)
    expect(payload.model_pricing?.[1].ultrafast_multiplier).toBeUndefined()
    expect('ultrafast_multiplier' in (payload.model_pricing?.[1] ?? {})).toBe(false)
    expect('_uid' in (payload.model_pricing?.[0] ?? {})).toBe(false)
    wrapper.unmount()
  })

  it('discards stale model sync results after dialog switches channels or closes', async () => {
    let resolveSyncA!: (value: { models: string[] }) => void
    const syncPricingModels = vi.fn().mockImplementation(
      () =>
        new Promise<{ models: string[] }>((resolve) => {
          resolveSyncA = resolve
        }),
    )
    const adapter = createAdapter({ syncPricingModels })
    const channelA = makeChannel({ id: 1, name: 'Channel A', group_ids: [11] })
    const channelB = makeChannel({ id: 2, name: 'Channel B', group_ids: [11] })

    const { wrapper } = mountDialog({ channel: channelA, adapter })
    await flushPromises()

    const syncBtn = wrapper
      .findAll('button')
      .find((btn) => btn.text().includes('admin.channels.form.syncLatestModels'))
    expect(syncBtn).toBeDefined()
    await syncBtn!.trigger('click')
    expect(syncPricingModels).toHaveBeenCalledWith('anthropic')

    // Switch dialog to Channel B before Channel A sync resolves
    await wrapper.setProps({ show: false, channel: null })
    await wrapper.setProps({ show: true, channel: channelB })
    await flushPromises()

    resolveSyncA({ models: ['claude-from-channel-a'] })
    await flushPromises()

    // Channel B must remain untouched and no stale toast should appear
    expect(showSuccess).not.toHaveBeenCalled()
    expect(wrapper.findAllComponents({ name: 'PricingEntryCard' })).toHaveLength(0)

    await wrapper.get('#channel-form').trigger('submit')
    await flushPromises()
    const req = (adapter.updateChannel as ReturnType<typeof vi.fn>).mock.calls[0][1] as UpdateChannelRequest
    expect(req.model_pricing).toEqual([])
    wrapper.unmount()
  })

  it('does not close a newly opened channel dialog when an earlier save finishes', async () => {
    let resolveSaveA!: (value: Channel) => void
    const updateChannel = vi.fn().mockImplementation(
      () =>
        new Promise<Channel>((resolve) => {
          resolveSaveA = resolve
        }),
    )
    const adapter = createAdapter({ updateChannel })
    const channelA = makeChannel({ id: 1, name: 'Channel A', group_ids: [11] })
    const channelB = makeChannel({ id: 2, name: 'Channel B', group_ids: [11] })

    const { wrapper } = mountDialog({ channel: channelA, adapter })
    await flushPromises()

    await wrapper.get('#channel-form').trigger('submit')
    expect(updateChannel).toHaveBeenCalledWith(1, expect.objectContaining({ name: 'Channel A' }))

    // Close Channel A and open Channel B while Channel A's save is still in-flight
    await wrapper.setProps({ show: false, channel: null })
    await wrapper.setProps({ show: true, channel: channelB })
    await flushPromises()

    const submitBtn = wrapper.find('button[type="submit"]')
    expect((submitBtn.element as HTMLButtonElement).disabled).toBe(false)

    resolveSaveA(channelA)
    await flushPromises()

    expect(wrapper.emitted('saved')).toHaveLength(1)
    expect(wrapper.emitted('close')).toBeUndefined()
    wrapper.unmount()
  })

  it('keys pricing rows by stable _uid and discards pending default-price lookups for removed rows', async () => {
    let resolveDefaultPricing!: (value: ModelDefaultPricing) => void
    const getModelDefaultPricing = vi.fn().mockImplementation(
      () =>
        new Promise<ModelDefaultPricing>((resolve) => {
          resolveDefaultPricing = resolve
        }),
    )
    const updateChannel = vi.fn().mockResolvedValue(makeChannel())
    const adapter = createAdapter({ getModelDefaultPricing, updateChannel })

    const { wrapper } = mountDialog({
      channel: makeChannel({
        model_pricing: [
          {
            platform: 'anthropic',
            models: [],
            billing_mode: 'token',
            input_price: null,
            output_price: null,
            cache_write_price: null,
            cache_read_price: null,
            image_input_price: null,
            image_output_price: null,
            per_request_price: null,
            intervals: [],
            time_pricing: null,
          },
          {
            platform: 'anthropic',
            models: ['claude-row-b'],
            billing_mode: 'token',
            input_price: 9e-6,
            output_price: 27e-6,
            cache_write_price: null,
            cache_read_price: null,
            image_input_price: null,
            image_output_price: null,
            per_request_price: null,
            intervals: [],
            time_pricing: null,
          },
        ],
      }),
      adapter,
      realPricingCard: true,
    })
    await flushPromises()

    const cardsBefore = wrapper.findAllComponents(PricingEntryCard)
    expect(cardsBefore).toHaveLength(2)
    expect(cardsBefore[0].props('entry')._uid).toBeTruthy()
    expect(cardsBefore[1].props('entry')._uid).toBeTruthy()
    expect(cardsBefore[0].props('entry')._uid).not.toBe(cardsBefore[1].props('entry')._uid)

    // Trigger pending default pricing lookup on Row A
    const rowAModelInput = cardsBefore[0].findComponent(ModelTagInputStub)
    rowAModelInput.vm.$emit('update:models', ['claude-row-a'])
    await flushPromises()
    expect(getModelDefaultPricing).toHaveBeenCalledWith('claude-row-a')

    // Remove Row A while its lookup is still pending
    cardsBefore[0].vm.$emit('remove')
    await flushPromises()
    expect(wrapper.findAllComponents(PricingEntryCard)).toHaveLength(1)

    // Resolve Row A's pending lookup: Row B must stay intact
    resolveDefaultPricing({
      found: true,
      input_price: 1e-6,
      output_price: 2e-6,
    })
    await flushPromises()

    const remainingCard = wrapper.findAllComponents(PricingEntryCard)[0]
    expect(remainingCard.props('entry').models).toEqual(['claude-row-b'])
    expect(remainingCard.props('entry').input_price).toBe(9)
    expect(remainingCard.props('entry').output_price).toBe(27)

    // Submit and verify serialized payload strips _uid and keeps Row B intact
    await wrapper.get('#channel-form').trigger('submit')
    await flushPromises()
    const payload = updateChannel.mock.calls[0][1] as UpdateChannelRequest
    expect(payload.model_pricing).toHaveLength(1)
    expect(payload.model_pricing?.[0].models).toEqual(['claude-row-b'])
    expect(payload.model_pricing?.[0].input_price).toBe(9e-6)
    expect('_uid' in (payload.model_pricing?.[0] ?? {})).toBe(false)
    wrapper.unmount()
  })

  it('serializes bedrock_cc_compat as channel-level boolean true and deletes it when disabled', async () => {
    const updateChannel = vi.fn().mockResolvedValue(makeChannel())
    const createChannel = vi.fn().mockResolvedValue(makeChannel({ id: 2 }))
    const adapter = createAdapter({ updateChannel, createChannel })

    // 1. Load channel with bedrock_cc_compat: true and save -> stays boolean true (never { anthropic: true })
    const { wrapper } = mountDialog({
      channel: makeChannel({
        group_ids: [11],
        features_config: { bedrock_cc_compat: true },
      }),
      adapter,
    })
    await flushPromises()

    await wrapper.get('#channel-form').trigger('submit')
    await flushPromises()
    expect(updateChannel).toHaveBeenCalledTimes(1)
    const firstPayload = updateChannel.mock.calls[0][1] as UpdateChannelRequest
    expect(firstPayload.features_config?.bedrock_cc_compat).toBe(true)
    expect(typeof firstPayload.features_config?.bedrock_cc_compat).toBe('boolean')

    // 2. Toggle bedrock_cc_compat OFF -> deletes features_config.bedrock_cc_compat
    const switches = wrapper.findAll('[role="switch"]')
    expect(switches.length).toBeGreaterThan(0)
    const bedrockSwitch = switches[switches.length - 1]
    expect(bedrockSwitch.attributes('aria-checked')).toBe('true')
    await bedrockSwitch.trigger('click')
    await flushPromises()

    await wrapper.get('#channel-form').trigger('submit')
    await flushPromises()
    expect(updateChannel).toHaveBeenCalledTimes(2)
    const secondPayload = updateChannel.mock.calls[1][1] as UpdateChannelRequest
    expect(secondPayload.features_config?.bedrock_cc_compat).toBeUndefined()
    expect('bedrock_cc_compat' in (secondPayload.features_config ?? {})).toBe(false)

    // 3. Channel without bedrock_cc_compat enabled omits key on create/update
    await wrapper.setProps({
      channel: makeChannel({ group_ids: [11], features_config: {} }),
    })
    await flushPromises()
    await wrapper.get('#channel-form').trigger('submit')
    await flushPromises()
    const thirdPayload = updateChannel.mock.calls[2][1] as CreateChannelRequest
    expect(thirdPayload.features_config?.bedrock_cc_compat).toBeUndefined()
    wrapper.unmount()
  })

  it('syncs upstream peak/valley time pricing, splits mixed entries, and preserves base prices', async () => {
    const updateChannel = vi.fn().mockResolvedValue(makeChannel())
    const syncUpstreamTimePricing = vi.fn().mockResolvedValue({
      matched_models: {
        'claude-sonnet-4-5': {
          timezone: 'Asia/Shanghai',
          weekdays_only: true,
          periods: [
            { start_time: '00:30:00', end_time: '08:30:00', multiplier: 0.5 },
          ],
        },
      },
      source: 'model_plaza',
      upstream_host: 'relay.example.com',
      scanned_accounts: 1,
    })
    const adapter = createAdapter({ updateChannel, syncUpstreamTimePricing })

    const { wrapper } = mountDialog({
      channel: makeChannel({
        group_ids: [11],
        model_pricing: [
          {
            platform: 'anthropic',
            models: ['claude-sonnet-4.5', 'claude-haiku-4.5'],
            billing_mode: 'token',
            input_price: 3e-6,
            output_price: 15e-6,
            cache_write_price: null,
            cache_read_price: null,
            image_input_price: null,
            image_output_price: null,
            per_request_price: null,
            intervals: [],
            time_pricing: null,
          },
        ],
      }),
      adapter,
    })
    await flushPromises()

    await wrapper.get('[data-testid="sync-upstream-time-pricing-btn"]').trigger('click')
    await flushPromises()

    expect(syncUpstreamTimePricing).toHaveBeenCalledWith({
      platform: 'anthropic',
      group_ids: [11],
      models: ['claude-sonnet-4.5', 'claude-haiku-4.5'],
    })
    expect(showSuccess).toHaveBeenCalled()

    await wrapper.get('#channel-form').trigger('submit')
    await flushPromises()
    const payload = updateChannel.mock.calls[0][1] as UpdateChannelRequest
    expect(payload.model_pricing).toHaveLength(2)
    expect(payload.model_pricing?.[0].models).toEqual(['claude-haiku-4.5'])
    expect(payload.model_pricing?.[0].input_price).toBe(3e-6)
    expect(payload.model_pricing?.[0].output_price).toBe(15e-6)
    expect(payload.model_pricing?.[0].time_pricing).toBeNull()
    expect(payload.model_pricing?.[1].models).toEqual(['claude-sonnet-4.5'])
    expect(payload.model_pricing?.[1].input_price).toBe(3e-6)
    expect(payload.model_pricing?.[1].output_price).toBe(15e-6)
    expect(payload.model_pricing?.[1].time_pricing).toEqual({
      timezone: 'Asia/Shanghai',
      weekdays_only: true,
      periods: [{ start_time: '00:30:00', end_time: '08:30:00', multiplier: 0.5 }],
    })
    wrapper.unmount()
  })

  it('leaves ambiguous models untouched during default fallback and refuses concrete-to-wildcard promotion', async () => {
    const updateChannel = vi.fn().mockResolvedValue(makeChannel())
    const syncUpstreamTimePricing = vi.fn().mockResolvedValue({
      matched_models: {
        'claude-opus-4-1': {
          timezone: 'Asia/Shanghai',
          weekdays_only: false,
          periods: [{ start_time: '01:00:00', end_time: '07:00:00', multiplier: 0.6 }],
        },
      },
      ambiguous_models: ['claude-sonnet-4-5'],
      default_time_pricing: {
        timezone: 'Asia/Shanghai',
        weekdays_only: false,
        periods: [{ start_time: '09:00:00', end_time: '18:00:00', multiplier: 1.2 }],
      },
      source: 'model_plaza',
      upstream_host: 'relay.example.com',
      scanned_accounts: 1,
      warnings: ['ambiguous_upstream_schedule'],
    })
    const adapter = createAdapter({ updateChannel, syncUpstreamTimePricing })

    const { wrapper } = mountDialog({
      channel: makeChannel({
        group_ids: [11],
        model_pricing: [
          {
            platform: 'anthropic',
            models: ['claude-sonnet-4.5', 'claude-haiku-4.5'],
            billing_mode: 'token',
            input_price: 3e-6,
            output_price: 15e-6,
            cache_write_price: null,
            cache_read_price: null,
            image_input_price: null,
            image_output_price: null,
            per_request_price: null,
            intervals: [],
            time_pricing: null,
          },
          {
            platform: 'anthropic',
            models: ['claude-opus-*'],
            billing_mode: 'token',
            input_price: 15e-6,
            output_price: 75e-6,
            cache_write_price: null,
            cache_read_price: null,
            image_input_price: null,
            image_output_price: null,
            per_request_price: null,
            intervals: [],
            time_pricing: null,
          },
        ],
      }),
      adapter,
    })
    await flushPromises()

    await wrapper.get('[data-testid="sync-upstream-time-pricing-btn"]').trigger('click')
    await flushPromises()

    await wrapper.get('#channel-form').trigger('submit')
    await flushPromises()
    const payload = updateChannel.mock.calls[0][1] as UpdateChannelRequest
    // Entry 1 split: ambiguous claude-sonnet-4.5 stays null; unspecified claude-haiku-4.5 gets defaultTP.
    // Entry 2: claude-opus-* has narrower upstream claude-opus-4-1 (0.6x) differing from defaultTP (1.2x),
    // so it stays unchanged (null) instead of overwriting the narrower upstream schedule.
    const byModel = new Map<string, unknown>()
    for (const row of payload.model_pricing || []) {
      for (const m of row.models) {
        byModel.set(m, row.time_pricing)
      }
    }
    expect(byModel.get('claude-sonnet-4.5')).toBeNull()
    expect(byModel.get('claude-haiku-4.5')).toEqual({
      timezone: 'Asia/Shanghai',
      weekdays_only: false,
      periods: [{ start_time: '09:00:00', end_time: '18:00:00', multiplier: 1.2 }],
    })
    expect(byModel.get('claude-opus-*')).toBeNull()
    wrapper.unmount()
  })

  it('blocks concrete/wildcard default fallback on ambiguous wildcards and protects narrower upstream schedules', async () => {
    const updateChannel = vi.fn().mockResolvedValue(makeChannel())
    const syncUpstreamTimePricing = vi.fn().mockResolvedValue({
      matched_models: {
        'gpt-*': {
          timezone: 'Asia/Shanghai',
          weekdays_only: false,
          periods: [{ start_time: '01:00:00', end_time: '08:00:00', multiplier: 0.5 }],
        },
        'gpt-5-mini': {
          timezone: 'Asia/Shanghai',
          weekdays_only: false,
          periods: [{ start_time: '02:00:00', end_time: '06:00:00', multiplier: 0.4 }],
        },
        'deepseek-*': {
          timezone: 'Asia/Shanghai',
          weekdays_only: false,
          periods: [{ start_time: '00:30:00', end_time: '08:30:00', multiplier: 0.5 }],
        },
      },
      ambiguous_models: ['claude-*'],
      default_time_pricing: {
        timezone: 'Asia/Shanghai',
        weekdays_only: false,
        periods: [{ start_time: '09:00:00', end_time: '18:00:00', multiplier: 1.2 }],
      },
      source: 'model_plaza',
      upstream_host: 'relay.example.com',
      scanned_accounts: 1,
    })
    const adapter = createAdapter({ updateChannel, syncUpstreamTimePricing })

    const { wrapper } = mountDialog({
      channel: makeChannel({
        group_ids: [11],
        model_pricing: [
          {
            platform: 'anthropic',
            models: ['claude-haiku-4-5', 'claude-sonnet-*', 'gpt-5-*', 'deepseek-chat-*'],
            billing_mode: 'token',
            input_price: 3e-6,
            output_price: 15e-6,
            cache_write_price: null,
            cache_read_price: null,
            image_input_price: null,
            image_output_price: null,
            per_request_price: null,
            intervals: [],
            time_pricing: null,
          },
        ],
      }),
      adapter,
    })
    await flushPromises()

    await wrapper.get('[data-testid="sync-upstream-time-pricing-btn"]').trigger('click')
    await flushPromises()
    await wrapper.get('#channel-form').trigger('submit')
    await flushPromises()

    const payload = updateChannel.mock.calls[0][1] as UpdateChannelRequest
    const byModel = new Map<string, unknown>()
    for (const row of payload.model_pricing || []) {
      for (const m of row.models) {
        byModel.set(m, row.time_pricing)
      }
    }
    // Concrete model & narrower wildcard under ambiguous 'claude-*' stay untouched.
    expect(byModel.get('claude-haiku-4-5')).toBeNull()
    expect(byModel.get('claude-sonnet-*')).toBeNull()
    // 'gpt-5-*' covered by 'gpt-*' (0.5x) but narrower 'gpt-5-mini' (0.4x) differs -> stays null.
    expect(byModel.get('gpt-5-*')).toBeNull()
    // 'deepseek-chat-*' covered by 'deepseek-*' with no conflicting narrower rule -> inherits 0.5x.
    expect(byModel.get('deepseek-chat-*')).toEqual({
      timezone: 'Asia/Shanghai',
      weekdays_only: false,
      periods: [{ start_time: '00:30:00', end_time: '08:30:00', multiplier: 0.5 }],
    })
    wrapper.unmount()
  })

  it('sanitizes invalid/duplicate pricing-rule IDs while preserving valid positive group_ids when options lag', async () => {
    const updateChannel = vi.fn().mockResolvedValue(makeChannel())
    const adapter = createAdapter({ updateChannel, allowAccountStatsRules: true })

    const { wrapper } = mountDialog({
      channel: makeChannel({
        group_ids: [11],
        apply_pricing_to_account_stats: true,
        account_stats_pricing_rules: [
          {
            id: 1,
            channel_id: 1,
            name: 'Rule with lagging group option and invalid IDs',
            group_ids: [11, 0, -3, 11, 77777],
            account_ids: [0, -1, 501, 501],
            sort_order: 0,
            pricing: [
              {
                platform: 'anthropic',
                models: ['claude-sonnet-4'],
                billing_mode: 'token',
                input_price: 3e-6,
                output_price: 15e-6,
                cache_write_price: null,
                cache_read_price: null,
                image_input_price: null,
                image_output_price: null,
                per_request_price: null,
                intervals: [],
                time_pricing: null,
              },
            ],
          },
        ],
      }),
      adapter,
    })
    await flushPromises()

    await wrapper.get('#channel-form').trigger('submit')
    await flushPromises()

    expect(updateChannel).toHaveBeenCalledTimes(1)
    const payload = updateChannel.mock.calls[0][1] as UpdateChannelRequest
    expect(payload.group_ids).toEqual([11])
    expect(payload.account_stats_pricing_rules).toHaveLength(1)
    // Invalid/non-positive/duplicate IDs are stripped; valid positive ID 77777 not yet in props.groups is preserved.
    expect(payload.account_stats_pricing_rules?.[0].group_ids).toEqual([11, 77777])
    expect(payload.account_stats_pricing_rules?.[0].account_ids).toEqual([501])
    wrapper.unmount()
  })

  it('normalizes Unicode dashes in time-pricing sync lookup and marks conflicting normalized schedules ambiguous', async () => {
    const updateChannel = vi.fn().mockResolvedValue(makeChannel())
    const syncUpstreamTimePricing = vi.fn().mockResolvedValue({
      matched_models: {
        'qwen3.8-2.4t-a95b': {
          timezone: 'Asia/Shanghai',
          weekdays_only: false,
          periods: [{ start_time: '00:00:00', end_time: '08:00:00', multiplier: 0.5 }],
        },
        'qwen-conflict-1': {
          timezone: 'Asia/Shanghai',
          weekdays_only: false,
          periods: [{ start_time: '00:00:00', end_time: '08:00:00', multiplier: 0.5 }],
        },
        'qwen\u2011conflict\u20111': {
          timezone: 'Asia/Shanghai',
          weekdays_only: false,
          periods: [{ start_time: '00:00:00', end_time: '08:00:00', multiplier: 0.8 }],
        },
      },
      ambiguous_models: [],
      default_time_pricing: null,
      source: 'model_plaza',
      upstream_host: 'relay.example.com',
      scanned_accounts: 1,
    })
    const adapter = createAdapter({ updateChannel, syncUpstreamTimePricing })

    const { wrapper } = mountDialog({
      channel: makeChannel({
        group_ids: [11],
        model_pricing: [
          {
            platform: 'anthropic',
            models: ['qwen3.8\u20112.4t\u2011a95b', 'qwen-conflict-1'],
            billing_mode: 'token',
            input_price: 3e-6,
            output_price: 15e-6,
            cache_write_price: null,
            cache_read_price: null,
            image_input_price: null,
            image_output_price: null,
            per_request_price: null,
            intervals: [],
            time_pricing: null,
          },
        ],
      }),
      adapter,
    })
    await flushPromises()

    await wrapper.get('[data-testid="sync-upstream-time-pricing-btn"]').trigger('click')
    await flushPromises()
    await wrapper.get('#channel-form').trigger('submit')
    await flushPromises()

    const payload = updateChannel.mock.calls[0][1] as UpdateChannelRequest
    const byModel = new Map<string, unknown>()
    for (const row of payload.model_pricing || []) {
      for (const m of row.models) {
        byModel.set(m, row.time_pricing)
      }
    }
    expect(byModel.get('qwen3.8\u20112.4t\u2011a95b')).toEqual({
      timezone: 'Asia/Shanghai',
      weekdays_only: false,
      periods: [{ start_time: '00:00:00', end_time: '08:00:00', multiplier: 0.5 }],
    })
    expect(byModel.get('qwen-conflict-1')).toBeNull()
    wrapper.unmount()
  })

  it('fills domestic official CNY pricing append-only without overwriting exact or wildcard rules', async () => {
    const updateChannel = vi.fn().mockResolvedValue(makeChannel())
    const getDomesticPricingBatch = vi.fn().mockResolvedValue({
      exchange_rate: 7.2,
      matched_count: 3,
      unmatched_models: ['custom-local-model'],
      entries: [
        {
          platform: 'anthropic',
          models: ['deepseek-chat'],
          source_model: 'deepseek-chat',
          matched_provider: 'deepseek',
          billing_mode: 'token',
          pricing_currency: 'CNY',
          cny_exchange_rate: 7.2,
          input_price: 2e-6,
          output_price: 8e-6,
          cache_write_price: null,
          cache_read_price: 0.2e-6,
          image_input_price: null,
          image_output_price: null,
          per_request_price: null,
          intervals: [],
          time_pricing: null,
        },
        {
          platform: 'anthropic',
          models: ['qwen3-max'],
          source_model: 'qwen3-max',
          matched_provider: 'qwen',
          billing_mode: 'token',
          pricing_currency: 'CNY',
          cny_exchange_rate: 7.2,
          input_price: 4e-6,
          output_price: 16e-6,
          cache_write_price: null,
          cache_read_price: null,
          image_input_price: null,
          image_output_price: null,
          per_request_price: null,
          intervals: [],
          time_pricing: null,
        },
        {
          platform: 'anthropic',
          models: ['glm-4.5'],
          source_model: 'glm-4.5',
          matched_provider: 'zhipu',
          billing_mode: 'token',
          pricing_currency: 'CNY',
          cny_exchange_rate: 7.2,
          input_price: 3e-6,
          output_price: 12e-6,
          cache_write_price: null,
          cache_read_price: null,
          image_input_price: null,
          image_output_price: null,
          per_request_price: null,
          intervals: [],
          time_pricing: null,
        },
      ],
    })
    const adapter = createAdapter({ updateChannel, getDomesticPricingBatch })

    const { wrapper } = mountDialog({
      channel: makeChannel({
        group_ids: [11],
        model_pricing: [
          {
            platform: 'anthropic',
            models: ['deepseek-*', 'glm-4.5'],
            billing_mode: 'token',
            pricing_currency: 'USD',
            cny_exchange_rate: null,
            input_price: 1e-6,
            output_price: 5e-6,
            cache_write_price: null,
            cache_read_price: null,
            image_input_price: null,
            image_output_price: null,
            per_request_price: null,
            intervals: [],
            time_pricing: null,
          },
        ],
      }),
      adapter,
    })
    await flushPromises()

    await wrapper.get('[data-testid="fill-domestic-cny-pricing-btn"]').trigger('click')
    await flushPromises()

    expect(getDomesticPricingBatch).toHaveBeenCalledWith({ group_ids: [11] })
    expect(showSuccess).toHaveBeenCalledWith('admin.channels.form.fillDomesticPricingSummary')

    // Manual submit should keep existing USD wildcard/exact entry untouched and append only qwen3-max as CNY
    await wrapper.get('#channel-form').trigger('submit')
    await flushPromises()

    expect(updateChannel).toHaveBeenCalledTimes(1)
    const payload = updateChannel.mock.calls[0][1] as UpdateChannelRequest
    expect(payload.model_pricing).toHaveLength(2)
    expect(payload.model_pricing?.[0]).toMatchObject({
      models: ['deepseek-*', 'glm-4.5'],
      pricing_currency: 'USD',
      input_price: 1e-6,
      output_price: 5e-6,
    })
    expect(payload.model_pricing?.[1]).toMatchObject({
      models: ['qwen3-max'],
      pricing_currency: 'CNY',
      cny_exchange_rate: 7.2,
      input_price: 4e-6,
      output_price: 16e-6,
    })
    wrapper.unmount()
  })

  it('requires at least one selected group before filling domestic official CNY pricing', async () => {
    const getDomesticPricingBatch = vi.fn()
    const adapter = createAdapter({ getDomesticPricingBatch })
    const { wrapper } = mountDialog({
      channel: makeChannel({ group_ids: [], model_pricing: [], model_mapping: { anthropic: {} } }),
      adapter,
    })
    await flushPromises()

    await wrapper.get('[data-testid="fill-domestic-cny-pricing-btn"]').trigger('click')
    await flushPromises()

    expect(getDomesticPricingBatch).not.toHaveBeenCalled()
    expect(showError).toHaveBeenCalledWith('admin.channels.form.fillDomesticPricingNeedGroup')
    wrapper.unmount()
  })

  it('preserves null cny_exchange_rate for CNY inheritance and supports mixed CNY + USD official batch entries', async () => {
    const updateChannel = vi.fn().mockResolvedValue(makeChannel())
    const getDomesticPricingBatch = vi.fn().mockResolvedValue({
      exchange_rate: 7.14,
      matched_count: 2,
      unmatched_models: [],
      entries: [
        {
          platform: 'anthropic',
          models: ['glm-5.3'],
          source_model: 'glm-5.3',
          matched_provider: 'zhipu',
          billing_mode: 'token',
          pricing_currency: 'CNY',
          cny_exchange_rate: null,
          input_price: 8e-6,
          output_price: 28e-6,
          cache_write_price: null,
          cache_read_price: 2e-6,
          image_input_price: null,
          image_output_price: null,
          per_request_price: null,
          intervals: [],
          time_pricing: null,
        },
        {
          platform: 'anthropic',
          models: ['claude-opus-4-6'],
          source_model: 'claude-opus-4-6',
          matched_provider: 'anthropic',
          billing_mode: 'token',
          pricing_currency: 'USD',
          cny_exchange_rate: null,
          input_price: 5e-6,
          output_price: 25e-6,
          cache_write_price: 6.25e-6,
          cache_write_1h_price: 10e-6,
          cache_read_price: 0.5e-6,
          max_reasoning_effort_multiplier: 1.5,
          image_input_price: null,
          image_output_price: null,
          per_request_price: null,
          intervals: [],
          time_pricing: null,
        },
      ],
    })
    const adapter = createAdapter({ updateChannel, getDomesticPricingBatch })

    const { wrapper } = mountDialog({
      channel: makeChannel({
        group_ids: [11],
        domestic_cny_exchange_rate: null,
        model_pricing: [],
      }),
      adapter,
    })
    await flushPromises()

    await wrapper.get('[data-testid="fill-domestic-cny-pricing-btn"]').trigger('click')
    await flushPromises()

    expect(getDomesticPricingBatch).toHaveBeenCalledWith({ group_ids: [11] })

    await wrapper.get('#channel-form').trigger('submit')
    await flushPromises()

    expect(updateChannel).toHaveBeenCalledTimes(1)
    const payload = updateChannel.mock.calls[0][1] as UpdateChannelRequest
    expect(payload.model_pricing).toHaveLength(2)
    expect(payload.model_pricing?.[0]).toMatchObject({
      models: ['glm-5.3'],
      pricing_currency: 'CNY',
      cny_exchange_rate: null,
      input_price: 8e-6,
      output_price: 28e-6,
      cache_read_price: 2e-6,
    })
    expect(payload.model_pricing?.[1]).toMatchObject({
      models: ['claude-opus-4-6'],
      pricing_currency: 'USD',
      cny_exchange_rate: null,
      input_price: 5e-6,
      output_price: 25e-6,
      cache_write_price: 6.25e-6,
      cache_write_1h_price: 10e-6,
      cache_read_price: 0.5e-6,
      max_reasoning_effort_multiplier: 1.5,
    })
    wrapper.unmount()
  })

  it('filters batch official pricing entries by current section platform on composite channels', async () => {
    const updateChannel = vi.fn().mockResolvedValue(makeChannel())
    const getDomesticPricingBatch = vi.fn().mockResolvedValue({
      exchange_rate: 7.14,
      matched_count: 3,
      unmatched_models: [],
      entries: [
        {
          platform: 'openai',
          models: ['gpt-6.3-astra'],
          source_model: 'gpt-6.3-astra',
          matched_provider: 'openai',
          billing_mode: 'token',
          pricing_currency: 'USD',
          cny_exchange_rate: null,
          input_price: 2.5e-6,
          output_price: 15e-6,
          cache_write_price: null,
          cache_read_price: 0.25e-6,
          image_input_price: null,
          image_output_price: null,
          per_request_price: null,
          intervals: [],
          time_pricing: null,
        },
        {
          platform: 'anthropic',
          models: ['claude-sonnet-4-6'],
          source_model: 'claude-sonnet-4-6',
          matched_provider: 'anthropic',
          billing_mode: 'token',
          pricing_currency: 'USD',
          cny_exchange_rate: null,
          input_price: 3e-6,
          output_price: 15e-6,
          cache_write_price: null,
          cache_read_price: null,
          image_input_price: null,
          image_output_price: null,
          per_request_price: null,
          intervals: [],
          time_pricing: null,
        },
        {
          platform: 'deepseek',
          models: ['deepseek-v4-pro'],
          source_model: 'deepseek-v4-pro',
          matched_provider: 'deepseek',
          billing_mode: 'token',
          pricing_currency: 'CNY',
          cny_exchange_rate: null,
          input_price: 4.5e-6,
          output_price: 13.5e-6,
          cache_write_price: null,
          cache_read_price: null,
          image_input_price: null,
          image_output_price: null,
          per_request_price: null,
          intervals: [],
          time_pricing: null,
        },
      ],
    })
    const compositeGroups: ChannelGroupOption[] = [
      { id: 33, name: 'Composite Pool', platform: 'composite', rate_multiplier: 1, account_count: 5 },
    ]
    const adapter = createAdapter({ updateChannel, getDomesticPricingBatch, allowCompositeGroups: true })

    const { wrapper } = mountDialog({
      channel: makeChannel({
        group_ids: [33],
        model_pricing: [],
      }),
      groups: compositeGroups,
      adapter,
    })
    await flushPromises()

    // Composite group hydrates platform sections in platformOrder: ['anthropic', 'openai', ...]
    // Index 1 corresponds to the 'openai' platform tab's batch fill button.
    const fillButtons = wrapper.findAll('[data-testid="fill-domestic-cny-pricing-btn"]')
    expect(fillButtons.length).toBeGreaterThanOrEqual(2)
    await fillButtons[1].trigger('click')
    await flushPromises()

    await wrapper.get('#channel-form').trigger('submit')
    await flushPromises()

    expect(updateChannel).toHaveBeenCalledTimes(1)
    const payload = updateChannel.mock.calls[0][1] as UpdateChannelRequest
    expect(payload.model_pricing).toHaveLength(1)
    expect(payload.model_pricing?.[0]).toMatchObject({
      platform: 'openai',
      models: ['gpt-6.3-astra'],
      pricing_currency: 'USD',
      cny_exchange_rate: null,
    })
    wrapper.unmount()
  })

  it('defaults auto_sync_group_models_pricing to false and round-trips on main and subsite channels without clobbering other features_config keys', async () => {
    const updateChannel = vi.fn().mockResolvedValue(makeChannel())

    // 1. Main site: defaults false, toggles ON, preserves existing features_config keys
    const mainAdapter = createAdapter({ updateChannel, allowPlatformFeatureToggles: true })
    const { wrapper: mainWrapper } = mountDialog({
      channel: makeChannel({
        group_ids: [11],
        features_config: { custom_flag: 'keep-me' },
      }),
      adapter: mainAdapter,
    })
    await flushPromises()

    const mainToggle = mainWrapper.get('[data-testid="channel-auto-sync-group-models-pricing-toggle"]')
    expect(mainToggle.attributes('aria-checked')).toBe('false')

    await mainWrapper.get('#channel-form').trigger('submit')
    await flushPromises()
    let payload = updateChannel.mock.calls[0][1] as UpdateChannelRequest
    expect(payload.features_config?.auto_sync_group_models_pricing).toBe(false)
    expect(payload.features_config?.custom_flag).toBe('keep-me')

    await mainToggle.trigger('click')
    await flushPromises()
    expect(mainToggle.attributes('aria-checked')).toBe('true')

    await mainWrapper.get('#channel-form').trigger('submit')
    await flushPromises()
    payload = updateChannel.mock.calls[1][1] as UpdateChannelRequest
    expect(payload.features_config?.auto_sync_group_models_pricing).toBe(true)
    expect(payload.features_config?.custom_flag).toBe('keep-me')
    mainWrapper.unmount()

    // 2. Subsite self-operated (allowPlatformFeatureToggles: false): handles null features_config and toggles ON/OFF
    updateChannel.mockClear()
    const subsiteAdapter = createAdapter({
      updateChannel,
      allowCompositeGroups: false,
      allowPlatformFeatureToggles: false,
    })
    const { wrapper: subsiteWrapper } = mountDialog({
      channel: makeChannel({
        group_ids: [11],
        features_config: null,
      }),
      adapter: subsiteAdapter,
    })
    await flushPromises()

    const subsiteToggle = subsiteWrapper.get('[data-testid="channel-auto-sync-group-models-pricing-toggle"]')
    expect(subsiteToggle.attributes('aria-checked')).toBe('false')

    await subsiteToggle.trigger('click')
    await flushPromises()
    expect(subsiteToggle.attributes('aria-checked')).toBe('true')

    await subsiteWrapper.get('#channel-form').trigger('submit')
    await flushPromises()
    payload = updateChannel.mock.calls[0][1] as UpdateChannelRequest
    expect(payload.features_config).toEqual({ auto_sync_group_models_pricing: true })
    expect('expose_response_model' in (payload.features_config ?? {})).toBe(false)

    // Reopen hydrated with true, then toggle OFF -> explicitly persists false
    await subsiteWrapper.setProps({
      channel: makeChannel({
        group_ids: [11],
        features_config: { auto_sync_group_models_pricing: true },
      }),
    })
    await flushPromises()
    expect(subsiteWrapper.get('[data-testid="channel-auto-sync-group-models-pricing-toggle"]').attributes('aria-checked')).toBe('true')

    await subsiteWrapper.get('[data-testid="channel-auto-sync-group-models-pricing-toggle"]').trigger('click')
    await flushPromises()
    await subsiteWrapper.get('#channel-form').trigger('submit')
    await flushPromises()
    payload = updateChannel.mock.calls[1][1] as UpdateChannelRequest
    expect(payload.features_config).toEqual({ auto_sync_group_models_pricing: false })
    subsiteWrapper.unmount()
  })

  it('guards against saving active restrict_models with empty pricing when domestic default is off, and guides domestic default channels', async () => {
    const updateChannel = vi.fn().mockResolvedValue(makeChannel())
    const getDomesticPricingBatch = vi.fn().mockResolvedValue({
      exchange_rate: 7.14,
      matched_count: 1,
      unmatched_models: [],
      entries: [
        {
          platform: 'deepseek',
          models: ['deepseek-v4.1-flash'],
          source_model: 'deepseek-v4.1-flash',
          matched_provider: 'deepseek',
          billing_mode: 'token',
          pricing_currency: 'CNY',
          cny_exchange_rate: null,
          input_price: 2e-6,
          output_price: 8e-6,
          cache_write_price: null,
          cache_read_price: 4e-8,
          image_input_price: null,
          image_output_price: null,
          per_request_price: null,
          intervals: [],
          time_pricing: null,
        },
      ],
    })
    const dsGroups: ChannelGroupOption[] = [
      { id: 41, name: 'DeepSeek Self', platform: 'deepseek', rate_multiplier: 0.15, account_count: 1 },
    ]
    const adapter = createAdapter({ updateChannel, getDomesticPricingBatch })

    // 1. Active channel with restrict_models=true, domestic_default_pricing_enabled=false, model_pricing=[]
    // must show warning and block submit until fixed or restrict_models turned off.
    const { wrapper } = mountDialog({
      channel: makeChannel({
        id: 50,
        name: 'DS Broken',
        status: 'active',
        group_ids: [41],
        restrict_models: true,
        domestic_default_pricing_enabled: false,
        model_pricing: [],
      }),
      groups: dsGroups,
      adapter,
    })
    await flushPromises()

    expect(wrapper.find('[data-testid="channel-restrict-models-warning"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="channel-restrict-models-domestic-info"]').exists()).toBe(false)

    await wrapper.get('#channel-form').trigger('submit')
    await flushPromises()
    expect(showError).toHaveBeenCalledWith('admin.channels.form.restrictModelsEmptyPricingError')
    expect(updateChannel).not.toHaveBeenCalled()

    // Turning off restrict_models via quick action clears warning and allows save.
    showError.mockClear()
    await wrapper.get('[data-testid="channel-disable-restrict-models-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="channel-restrict-models-warning"]').exists()).toBe(false)

    await wrapper.get('#channel-form').trigger('submit')
    await flushPromises()
    expect(updateChannel).toHaveBeenCalledTimes(1)
    expect((updateChannel.mock.calls[0][1] as UpdateChannelRequest).restrict_models).toBe(false)
    wrapper.unmount()

    // 2. Active DeepSeek channel with domestic_default_pricing_enabled=true + restrict_models=true + empty pricing
    // shows calm domestic info banner, guided empty-state card, and allows saving without blocking.
    updateChannel.mockClear()
    showError.mockClear()
    const { wrapper: domesticWrapper } = mountDialog({
      channel: makeChannel({
        id: 51,
        name: 'DS Default OK',
        status: 'active',
        group_ids: [41],
        restrict_models: true,
        domestic_default_pricing_enabled: true,
        model_pricing: [],
      }),
      groups: dsGroups,
      adapter,
    })
    await flushPromises()

    expect(domesticWrapper.find('[data-testid="channel-restrict-models-warning"]').exists()).toBe(false)
    expect(domesticWrapper.find('[data-testid="channel-restrict-models-domestic-info"]').exists()).toBe(true)
    expect(domesticWrapper.find('[data-testid="channel-pricing-empty-card"]').exists()).toBe(true)
    expect(domesticWrapper.find('[data-testid="empty-fill-domestic-pricing-btn"]').exists()).toBe(true)

    await domesticWrapper.get('#channel-form').trigger('submit')
    await flushPromises()
    expect(showError).not.toHaveBeenCalled()
    expect(updateChannel).toHaveBeenCalledTimes(1)
    expect((updateChannel.mock.calls[0][1] as UpdateChannelRequest).domestic_default_pricing_enabled).toBe(true)
    domesticWrapper.unmount()
  })

  it('defaults domestic_cny_exchange_rate to 1 for brand-new domestic channels while preserving null on existing legacy channels', async () => {
    const createChannel = vi.fn().mockResolvedValue(makeChannel({ id: 101 }))
    const updateChannel = vi.fn().mockResolvedValue(makeChannel({ id: 52 }))
    const dsGroups: ChannelGroupOption[] = [
      { id: 61, name: 'DeepSeek Direct', platform: 'deepseek', rate_multiplier: 1, account_count: 1 },
    ]

    // 1. Brand-new channel: toggling domestic_default_pricing_enabled ON auto-fills rate = '1' and submits 1.
    const { wrapper: createWrapper } = mountDialog({
      channel: null,
      groups: dsGroups,
      adapter: createAdapter({ createChannel }),
    })
    await flushPromises()

    await createWrapper.get('input[placeholder="Enter channel name"]').setValue('New Domestic 1:1')
    await createWrapper.get('[data-testid="channel-domestic-default-pricing-toggle"]').trigger('click')
    await flushPromises()

    const rateInput = createWrapper.get('[data-testid="channel-domestic-cny-rate-input"]')
    expect((rateInput.element as HTMLInputElement).value).toBe('1')

    await createWrapper.get('#channel-form').trigger('submit')
    await flushPromises()
    expect(createChannel).toHaveBeenCalledTimes(1)
    const createdPayload = createChannel.mock.calls[0][0] as CreateChannelRequest
    expect(createdPayload.domestic_default_pricing_enabled).toBe(true)
    expect(createdPayload.domestic_cny_exchange_rate).toBe(1)

    // Manual override (e.g. 7.14) on new channel is respected verbatim.
    createChannel.mockClear()
    await rateInput.setValue('7.14')
    await flushPromises()
    await createWrapper.get('#channel-form').trigger('submit')
    await flushPromises()
    expect(createChannel).toHaveBeenCalledTimes(1)
    expect((createChannel.mock.calls[0][0] as CreateChannelRequest).domestic_cny_exchange_rate).toBe(7.14)
    createWrapper.unmount()

    // 1b. Brand-new channel: picking a domestic platform (deepseek) auto-enables domestic defaults AND sets rate to '1'.
    createChannel.mockClear()
    const { wrapper: platformWrapper } = mountDialog({
      channel: null,
      groups: dsGroups,
      adapter: createAdapter({ createChannel }),
    })
    await flushPromises()
    await platformWrapper.get('input[placeholder="Enter channel name"]').setValue('New DeepSeek Platform')
    const dsCheckbox = platformWrapper
      .findAll('button[role="checkbox"]')
      .find((btn) => btn.element.closest('[data-slot="root"]')?.textContent?.includes('deepseek'))
    expect(dsCheckbox).toBeTruthy()
    await dsCheckbox!.trigger('click')
    await flushPromises()
    expect(platformWrapper.get('[data-testid="channel-domestic-default-pricing-toggle"]').attributes('aria-checked')).toBe('true')
    expect((platformWrapper.get('[data-testid="channel-domestic-cny-rate-input"]').element as HTMLInputElement).value).toBe('1')
    platformWrapper.unmount()

    // 2. Existing legacy channel with domestic_cny_exchange_rate: null MUST keep blank input & submit null (never 1).
    const { wrapper: legacyWrapper } = mountDialog({
      channel: makeChannel({
        id: 52,
        name: 'Legacy DS Null FX',
        group_ids: [61],
        domestic_default_pricing_enabled: true,
        domestic_cny_exchange_rate: null,
      }),
      groups: dsGroups,
      adapter: createAdapter({ updateChannel }),
    })
    await flushPromises()

    const legacyRateInput = legacyWrapper.get('[data-testid="channel-domestic-cny-rate-input"]')
    expect((legacyRateInput.element as HTMLInputElement).value).toBe('')
    await legacyWrapper.get('#channel-form').trigger('submit')
    await flushPromises()
    expect(updateChannel).toHaveBeenCalledTimes(1)
    expect((updateChannel.mock.calls[0][1] as UpdateChannelRequest).domestic_cny_exchange_rate).toBeNull()
    legacyWrapper.unmount()
  })

  it('keeps batch-imported CNY rule cny_exchange_rate null so changing channel rate from 1 to 7.14 does not leave stale per-rule 1 override', async () => {
    const createChannel = vi.fn().mockResolvedValue(makeChannel({ id: 102 }))
    const getDomesticPricingBatch = vi.fn().mockResolvedValue({
      exchange_rate: 1,
      matched_count: 1,
      unmatched_models: [],
      entries: [
        {
          platform: 'deepseek',
          models: ['deepseek-v4.1-flash'],
          source_model: 'deepseek-v4.1-flash',
          matched_provider: 'deepseek',
          billing_mode: 'token',
          pricing_currency: 'CNY',
          cny_exchange_rate: 1,
          input_price: 2e-6,
          output_price: 8e-6,
          cache_write_price: null,
          cache_read_price: 4e-8,
          image_input_price: null,
          image_output_price: null,
          per_request_price: null,
          intervals: [],
          time_pricing: null,
        },
      ],
    })
    const dsGroups: ChannelGroupOption[] = [
      { id: 62, name: 'DeepSeek Batch', platform: 'deepseek', rate_multiplier: 1, account_count: 1 },
    ]
    const { wrapper } = mountDialog({
      channel: null,
      groups: dsGroups,
      adapter: createAdapter({ createChannel, getDomesticPricingBatch }),
      realPricingCard: true,
    })
    await flushPromises()

    await wrapper.get('input[placeholder="Enter channel name"]').setValue('New DS Batch Re-rate')
    const dsCheckbox = wrapper
      .findAll('button[role="checkbox"]')
      .find((btn) => btn.element.closest('[data-slot="root"]')?.textContent?.includes('deepseek'))
    expect(dsCheckbox).toBeTruthy()
    await dsCheckbox!.trigger('click')
    await flushPromises()

    const channelRateInput = wrapper.get('[data-testid="channel-domestic-cny-rate-input"]')
    expect((channelRateInput.element as HTMLInputElement).value).toBe('1')

    // Select group 62 inside the deepseek platform section
    const groupCheckbox = wrapper
      .findAll('button[role="checkbox"]')
      .find((btn) => btn.element.closest('[data-slot="root"]')?.textContent?.includes('DeepSeek Batch'))
    expect(groupCheckbox).toBeTruthy()
    await groupCheckbox!.trigger('click')
    await flushPromises()

    // Click one-click official pricing fill while channel rate is 1
    await wrapper.get('[data-testid="fill-domestic-cny-pricing-btn"]').trigger('click')
    await flushPromises()
    expect(getDomesticPricingBatch).toHaveBeenCalledWith({ group_ids: [62], cny_exchange_rate: 1 })

    const cardRateInput = wrapper.get('[data-testid="pricing-entry-cny-rate"]')
    expect((cardRateInput.element as HTMLInputElement).value).toBe('')
    expect(cardRateInput.attributes('placeholder')).toBe('1')

    // Operator then changes channel-level rate from 1 back to 7.14 before saving
    await channelRateInput.setValue('7.14')
    await flushPromises()
    expect(cardRateInput.attributes('placeholder')).toBe('7.14')

    await wrapper.get('#channel-form').trigger('submit')
    await flushPromises()

    expect(createChannel).toHaveBeenCalledTimes(1)
    const payload = createChannel.mock.calls[0][0] as CreateChannelRequest
    expect(payload.domestic_cny_exchange_rate).toBe(7.14)
    expect(payload.model_pricing).toHaveLength(1)
    expect(payload.model_pricing?.[0]).toMatchObject({
      platform: 'deepseek',
      models: ['deepseek-v4.1-flash'],
      pricing_currency: 'CNY',
      cny_exchange_rate: null,
    })

    // Manual per-card override still persists when explicitly entered on the card
    createChannel.mockClear()
    await cardRateInput.setValue('6.8')
    await flushPromises()

    await wrapper.get('#channel-form').trigger('submit')
    await flushPromises()
    expect(createChannel).toHaveBeenCalledTimes(1)
    const overriddenPayload = createChannel.mock.calls[0][0] as CreateChannelRequest
    expect(overriddenPayload.domestic_cny_exchange_rate).toBe(7.14)
    expect(overriddenPayload.model_pricing?.[0].cny_exchange_rate).toBe(6.8)
    wrapper.unmount()
  })

  it.each(['', '   '])('sends empty string when clearing description on edit (%j)', async (value) => {
    const updateChannel = vi.fn().mockResolvedValue(makeChannel({ description: '' }))
    const adapter = createAdapter({ updateChannel })
    const { wrapper } = mountDialog({
      channel: makeChannel({ description: 'Old description' }),
      adapter,
    })
    await flushPromises()

    const textarea = wrapper.get('textarea[placeholder="Optional description"]')
    expect((textarea.element as HTMLTextAreaElement).value).toBe('Old description')
    await textarea.setValue(value)
    await wrapper.get('#channel-form').trigger('submit')
    await flushPromises()

    expect(showError).not.toHaveBeenCalled()
    expect(updateChannel).toHaveBeenCalledOnce()
    const payload = updateChannel.mock.calls[0][1] as UpdateChannelRequest
    expect(payload).toHaveProperty('description', '')
    wrapper.unmount()
  })

  it('sends trimmed description when updating on edit', async () => {
    const updateChannel = vi.fn().mockResolvedValue(makeChannel({ description: 'New description' }))
    const adapter = createAdapter({ updateChannel })
    const { wrapper } = mountDialog({
      channel: makeChannel({ description: 'Old description' }),
      adapter,
    })
    await flushPromises()

    await wrapper.get('textarea[placeholder="Optional description"]').setValue('  New description  ')
    await wrapper.get('#channel-form').trigger('submit')
    await flushPromises()

    expect(showError).not.toHaveBeenCalled()
    expect(updateChannel).toHaveBeenCalledOnce()
    const payload = updateChannel.mock.calls[0][1] as UpdateChannelRequest
    expect(payload.description).toBe('New description')
    wrapper.unmount()
  })

  it.each(['', '   '])('keeps description undefined when blank on create (%j)', async (value) => {
    const createChannel = vi.fn().mockResolvedValue(makeChannel({ id: 99 }))
    const adapter = createAdapter({ createChannel })
    const { wrapper } = mountDialog({ channel: null, adapter })
    await flushPromises()

    await wrapper.get('input[placeholder="Enter channel name"]').setValue('New Channel')
    await wrapper.get('textarea[placeholder="Optional description"]').setValue(value)
    await wrapper.get('#channel-form').trigger('submit')
    await flushPromises()

    expect(showError).not.toHaveBeenCalled()
    expect(createChannel).toHaveBeenCalledOnce()
    const payload = createChannel.mock.calls[0][0] as CreateChannelRequest
    expect(payload.description).toBeUndefined()
    wrapper.unmount()
  })

  it('shows accurate account stats empty-rules hint depending on apply_pricing_to_account_stats toggle', async () => {
    const adapter = createAdapter({ allowAccountStatsRules: true })
    const offMount = mountDialog({
      channel: makeChannel({
        apply_pricing_to_account_stats: false,
        account_stats_pricing_rules: [],
      }),
      adapter,
    })
    await flushPromises()
    expect(offMount.wrapper.get('[data-testid="account-stats-no-rules-hint"]').text()).toBe(
      'admin.channels.form.noRulesConfiguredFallback'
    )
    offMount.wrapper.unmount()

    const onMount = mountDialog({
      channel: makeChannel({
        apply_pricing_to_account_stats: true,
        account_stats_pricing_rules: [],
      }),
      adapter,
    })
    await flushPromises()
    expect(onMount.wrapper.get('[data-testid="account-stats-no-rules-hint"]').text()).toBe(
      'admin.channels.form.noRulesConfigured'
    )
    onMount.wrapper.unmount()
  })
})
