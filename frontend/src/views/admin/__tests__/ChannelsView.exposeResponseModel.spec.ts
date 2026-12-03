import { defineComponent } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { Channel, CreateChannelRequest, UpdateChannelRequest } from '@/api/admin/channels'
import ChannelFormDialog from '@/components/admin/channel/ChannelFormDialog.vue'
import type { ChannelsAdapter } from '@/components/admin/channel/channelAdapter'
import ChannelsView from '@/views/admin/ChannelsView.vue'

const { listChannels, createChannel, updateChannel, getGroups, showSuccess, showError } = vi.hoisted(() => ({
  listChannels: vi.fn(),
  createChannel: vi.fn(),
  updateChannel: vi.fn(),
  getGroups: vi.fn(),
  showSuccess: vi.fn(),
  showError: vi.fn()
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    channels: { list: listChannels, create: createChannel, update: updateChannel },
    groups: { getAll: getGroups },
    settings: { getWebSearchEmulationConfig: vi.fn().mockResolvedValue({ enabled: false }) }
  }
}))

vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showSuccess, showError }) }))

vi.mock('vue-router', () => ({
  useRoute: () => ({ query: {} }),
  useRouter: () => ({ replace: vi.fn() })
}))

vi.mock('vue-i18n', async () => ({
  ...(await vi.importActual<typeof import('vue-i18n')>('vue-i18n')),
  useI18n: () => ({ t: (key: string) => key })
}))

function checkboxControl(el: {
  attributes: (name: string) => string | undefined
  find: (selector: string) => { exists: () => boolean; attributes: (name: string) => string | undefined; trigger: (event: string) => Promise<unknown> }
  trigger: (event: string) => Promise<unknown>
}) {
  if (el.attributes('role') === 'checkbox') return el
  const inner = el.find('[role="checkbox"]')
  return inner.exists() ? inner : el
}

const isChecked = (el: Parameters<typeof checkboxControl>[0]) =>
  checkboxControl(el).attributes('aria-checked') === 'true'

async function setChecked(el: Parameters<typeof checkboxControl>[0], value: boolean) {
  const ctrl = checkboxControl(el)
  if ((ctrl.attributes('aria-checked') === 'true') !== value) {
    await ctrl.trigger('click')
    await flushPromises()
  }
}

const AdminRowActionStub = defineComponent({
  name: 'AdminRowAction',
  props: { label: { type: String, default: '' } },
  emits: ['click'],
  template: '<button type="button" @click="$emit(\'click\')">{{ label }}</button>'
})

function mountView() {
  return mount(ChannelsView, {
    global: {
      stubs: {
        AppLayout: defineComponent({ template: '<main><slot /></main>' }),
        TablePageLayout: defineComponent({
          template: '<section><slot name="actions" /><slot name="filters" /><slot name="table" /><slot name="pagination" /></section>'
        }),
        AdminPageHeader: defineComponent({
          template: '<header><slot name="actions" /></header>'
        }),
        PageToolbar: defineComponent({ template: '<div><slot /><slot name="right" /></div>' }),
        BaseDialog: defineComponent({
          props: ['show'],
          template: '<section v-if="show"><slot /><slot name="footer" /></section>'
        }),
        DataTable: defineComponent({
          inheritAttrs: false,
          props: ['data'],
          template: '<div><div v-for="row in data" :key="row.id"><slot name="cell-actions" :row="row" /></div></div>'
        }),
        AdminRowAction: AdminRowActionStub,
        Pagination: true,
        ConfirmDialog: true,
        EmptyState: true,
        Select: true,
        Icon: true,
        PlatformIcon: true,
        PricingEntryCard: true
      }
    }
  })
}

type View = ReturnType<typeof mountView>

async function clickButton(wrapper: View, text: string) {
  const button = wrapper.findAll('button').find(button => button.text().trim() === text)
  expect(button).toBeDefined()
  await button!.trigger('click')
  await flushPromises()
}

function checkboxByLabelText(wrapper: View, text: string) {
  const label = wrapper.findAll('label').find(l => l.text().includes(text))
  expect(label, `label containing ${text}`).toBeDefined()
  const forId = label!.attributes('for')
  if (forId) {
    return wrapper.get(`[id="${forId}"]`)
  }
  return label!.get('[role="checkbox"]')
}

function makeChannel(features: Record<string, unknown>): Channel {
  return {
    id: 1,
    name: 'Bedrock relay',
    description: '',
    status: 'active',
    billing_model_source: 'channel_mapped',
    restrict_models: false,
    features_config: features,
    group_ids: [11, 22],
    model_pricing: [],
    model_mapping: {},
    apply_pricing_to_account_stats: false,
    account_stats_pricing_rules: [],
    created_at: '2026-01-01T00:00:00Z',
    updated_at: '2026-01-01T00:00:00Z'
  }
}

function exposeCheckbox(wrapper: View) {
  return wrapper.get('[data-testid="channel-expose-response-model"]')
}

describe('ChannelsView expose response model', () => {
  let stored: Channel[]

  beforeEach(() => {
    vi.clearAllMocks()
    localStorage.clear()
    stored = []
    listChannels.mockImplementation(async () => ({ items: stored, total: stored.length }))
    getGroups.mockResolvedValue([
      { id: 11, name: 'Anthropic group', platform: 'anthropic', rate_multiplier: 1 },
      { id: 22, name: 'OpenAI group', platform: 'openai', rate_multiplier: 1 }
    ])
    createChannel.mockImplementation(async (request: CreateChannelRequest) => {
      const channel = makeChannel(request.features_config || {})
      channel.group_ids = request.group_ids || []
      stored = [channel]
      return channel
    })
    updateChannel.mockImplementation(async (_id: number, request: UpdateChannelRequest) => {
      stored = [{ ...stored[0], ...request } as Channel]
      return stored[0]
    })
  })

  it.each([true, false])('creates and reopens a channel with expose_response_model %s', async enabled => {
    const wrapper = mountView()
    await flushPromises()
    await clickButton(wrapper, 'admin.channels.createChannel')
    expect(isChecked(exposeCheckbox(wrapper))).toBe(false)
    await wrapper.get('#channel-form input[type="text"]').setValue('Relay')
    await setChecked(checkboxByLabelText(wrapper, 'admin.groups.platforms.anthropic'), true)
    await clickButton(wrapper, 'admin.groups.platforms.anthropic')
    await setChecked(checkboxByLabelText(wrapper, 'Anthropic group'), true)
    if (enabled) await setChecked(exposeCheckbox(wrapper), true)

    await wrapper.get('#channel-form').trigger('submit')
    await flushPromises()
    expect(showError).not.toHaveBeenCalled()
    expect(createChannel).toHaveBeenCalledOnce()
    expect(createChannel.mock.calls[0][0].features_config.expose_response_model).toBe(enabled)

    await clickButton(wrapper, 'common.edit')
    expect(isChecked(exposeCheckbox(wrapper))).toBe(enabled)
    wrapper.unmount()
  })

  it('turns the toggle off on update while preserving other features', async () => {
    stored = [makeChannel({ expose_response_model: true, future_feature: { enabled: true } })]
    const wrapper = mountView()
    await flushPromises()
    await clickButton(wrapper, 'common.edit')
    expect(isChecked(exposeCheckbox(wrapper))).toBe(true)
    await setChecked(exposeCheckbox(wrapper), false)

    await wrapper.get('#channel-form').trigger('submit')
    await flushPromises()
    expect(showError).not.toHaveBeenCalled()
    expect(updateChannel).toHaveBeenCalledOnce()
    const features = updateChannel.mock.calls[0][1].features_config
    expect(features.expose_response_model).toBe(false)
    expect(features.future_feature).toEqual({ enabled: true })
    wrapper.unmount()
  })

  it('hides expose_response_model and omits it from payload when allowPlatformFeatureToggles is false', async () => {
    const adapterUpdate = vi.fn().mockResolvedValue(makeChannel({ future_feature: { enabled: true } }))
    const adapter: ChannelsAdapter = {
      listChannels: vi.fn().mockResolvedValue({ items: [], total: 0 }),
      getChannelById: vi.fn(),
      createChannel: vi.fn(),
      updateChannel: adapterUpdate,
      deleteChannel: vi.fn(),
      getModelDefaultPricing: vi.fn().mockResolvedValue({ found: false }),
      syncPricingModels: vi.fn().mockResolvedValue({ models: [] }),
      listGroups: vi.fn().mockResolvedValue([]),
      extractError: (_err, fallback) => fallback,
      allowCompositeGroups: false,
      allowPlatformFeatureToggles: false,
      allowAccountStatsRules: true,
    }

    const wrapper = mount(ChannelFormDialog, {
      props: {
        show: true,
        channel: makeChannel({ expose_response_model: true, future_feature: { enabled: true } }),
        groups: [{ id: 11, name: 'Anthropic group', platform: 'anthropic', rate_multiplier: 1 }],
        allChannelsForConflict: [],
        adapter,
      },
      global: {
        stubs: {
          BaseDialog: defineComponent({
            props: ['show'],
            template: '<section v-if="show"><slot /><slot name="footer" /></section>',
          }),
          Select: true,
          Icon: true,
          PlatformIcon: true,
          PricingEntryCard: true,
        },
      },
    })
    await flushPromises()

    expect(wrapper.find('[data-testid="channel-expose-response-model"]').exists()).toBe(false)
    await wrapper.get('#channel-form').trigger('submit')
    await flushPromises()

    expect(showError).not.toHaveBeenCalled()
    expect(adapterUpdate).toHaveBeenCalledOnce()
    const features = adapterUpdate.mock.calls[0][1].features_config as Record<string, unknown>
    expect(features.expose_response_model).toBeUndefined()
    expect(features.future_feature).toEqual({ enabled: true })
    wrapper.unmount()
  })
})
