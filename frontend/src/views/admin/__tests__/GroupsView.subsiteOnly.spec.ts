import { defineComponent, h, ref, type PropType } from 'vue'
import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import type { AdminGroup } from '@/types'
import GroupsView from '../GroupsView.vue'
import zh from '@/i18n/locales/zh/admin/overview'
import en from '@/i18n/locales/en/admin/overview'

const mocks = vi.hoisted(() => ({
  list: vi.fn(), create: vi.fn(), update: vi.fn(), duplicate: vi.fn(),
  candidates: vi.fn(), usage: vi.fn(), capacity: vi.fn(), live: vi.fn(),
  showError: vi.fn(), showSuccess: vi.fn(),
  subsiteEnabled: true,
}))

vi.mock('@/api/admin', () => ({ adminAPI: {
  groups: {
    list: mocks.list,
    create: mocks.create,
    update: mocks.update,
    duplicate: mocks.duplicate,
    getAll: vi.fn().mockResolvedValue([]),
    getModelAllowlistCandidates: mocks.candidates,
    getUsageSummary: mocks.usage,
    getCapacitySummary: mocks.capacity,
    getLiveCapability: mocks.live,
    delete: vi.fn(),
    updateSortOrder: vi.fn()
  },
  accounts: { list: vi.fn().mockResolvedValue({ items: [] }), getById: vi.fn() }
} }))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showError: mocks.showError, showSuccess: mocks.showSuccess, get subsiteEnabled() { return mocks.subsiteEnabled } }) }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ isSimpleMode: false }) }))
vi.mock('@/stores/onboarding', () => ({ useOnboardingStore: () => ({ isCurrentStep: () => false, nextStep: vi.fn() }) }))
vi.mock('vue-i18n', async () => ({
  ...await vi.importActual<typeof import('vue-i18n')>('vue-i18n'),
  useI18n: () => ({ t: (key: string) => key, locale: ref('zh') })
}))

enableAutoUnmount(afterEach)

function makeGroup(patch: Partial<AdminGroup> = {}): AdminGroup {
  return {
    id: 116,
    name: 'DeepSeek Special',
    description: null,
    platform: 'deepseek',
    rate_multiplier: 1,
    is_exclusive: false,
    subsite_only: false,
    status: 'active',
    subscription_type: 'standard',
    daily_limit_usd: null,
    weekly_limit_usd: null,
    monthly_limit_usd: null,
    long_context_pricing_enabled: true,
    force_openai_fast: false,
    free_openai_fast: false,
    model_pricing: [],
    allow_image_generation: false,
    allow_batch_image_generation: false,
    image_rate_independent: false,
    image_rate_multiplier: 1,
    batch_image_discount_multiplier: 0.5,
    batch_image_hold_multiplier: 0.6,
    image_price_1k: null,
    image_price_2k: null,
    image_price_4k: null,
    video_rate_independent: false,
    video_rate_multiplier: 1,
    video_price_480p: null,
    video_price_720p: null,
    video_price_1080p: null,
    web_search_price_per_call: null,
    search_price_per_1k: null,
    grok_moderation_refusal_price: null,
    audio_realtime_price_per_min: null,
    audio_tts_price_per_million_chars: null,
    audio_stt_price_per_hour: null,
    peak_rate_enabled: false,
    peak_start: '',
    peak_end: '',
    peak_rate_multiplier: 1,
    profit_control_enabled: false,
    profit_min_margin: 0,
    profit_safety_buffer: 0,
    claude_code_only: false,
    fallback_group_id: null,
    fallback_group_id_on_invalid_request: null,
    allow_live: false,
    require_oauth_only: false,
    require_privacy_set: false,
    redact_upstream_errors: false,
    model_routing: null,
    model_routing_enabled: false,
    mcp_xml_inject: true,
    sort_order: 0,
    created_at: '2026-12-10T00:00:00Z',
    updated_at: '2026-12-10T00:00:00Z',
    ...patch
  }
}

const SelectStub = defineComponent({
  props: {
    modelValue: [String, Number, Boolean],
    options: { type: Array as PropType<Array<{ value: string; label: string }>>, default: () => [] }
  },
  emits: ['update:modelValue', 'change'],
  setup(props, { emit, attrs }) {
    return () => h(
      'select',
      {
        ...attrs,
        value: props.modelValue as string,
        onChange: (event: Event) => {
          const value = (event.target as HTMLSelectElement).value
          emit('update:modelValue', value)
          emit('change', value)
        }
      },
      props.options.map(option => h('option', { value: option.value }, option.label))
    )
  }
})

const ValidatedFieldStub = defineComponent({
  setup(_props, { expose }) {
    expose({ validate: () => true, resetValidation: () => undefined })
    return () => h('div')
  }
})

async function render() {
  const wrapper = mount(GroupsView, {
    global: {
      stubs: {
        AppLayout: { template: '<main><slot /></main>' },
        TablePageLayout: { template: '<section><slot name="filters" /><slot name="table" /><slot name="pagination" /></section>' },
        DataTable: {
          props: ['data'],
          template: '<div><div v-for="row in data" :key="row.id" :data-row="row.id"><slot name="cell-name" :value="row.name" :row="row" /><slot name="cell-actions" :row="row" /></div></div>'
        },
        BaseDialog: { props: ['show'], template: '<div v-if="show"><slot /><slot name="footer" /></div>' },
        Select: SelectStub,
        ReasoningEffortPolicyFields: ValidatedFieldStub,
        CodexManifestAccountsField: ValidatedFieldStub,
        ConfirmDialog: true,
        Pagination: true,
        EmptyState: true,
        PlatformIcon: true,
        Icon: true,
        GroupCapacityBadge: true,
        GroupRateMultipliersModal: true,
        GroupRPMOverridesModal: true,
        PricingEntryCard: true,
        VueDraggable: true
      }
    }
  })
  await flushPromises()
  return wrapper
}

beforeEach(() => {
  vi.clearAllMocks()
  localStorage.clear()
  mocks.list.mockResolvedValue({ items: [makeGroup()], total: 1, page: 1, page_size: 20, pages: 1 })
  mocks.create.mockResolvedValue(makeGroup({ id: 117, subsite_only: true }))
  mocks.update.mockResolvedValue(makeGroup({ subsite_only: false }))
  mocks.candidates.mockResolvedValue([])
  mocks.usage.mockResolvedValue([])
  mocks.capacity.mockResolvedValue([])
  mocks.live.mockResolvedValue({ supported: false })
})

describe('GroupsView subsite_only toggle and table badge', () => {
  it('renders subsite-only badge only when row.subsite_only is true', async () => {
    mocks.list.mockResolvedValue({
      items: [
        makeGroup({ id: 116, name: 'Special #116', subsite_only: true }),
        makeGroup({ id: 200, name: 'Public #200', subsite_only: false })
      ],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1
    })
    const wrapper = await render()
    expect(wrapper.get('[data-row="116"]').find('[data-testid="group-subsite-only-badge"]').exists()).toBe(true)
    expect(wrapper.get('[data-row="200"]').find('[data-testid="group-subsite-only-badge"]').exists()).toBe(false)
  })

  it('creates a subsite_only group and hides/resets toggle when subscription_type is subscription', async () => {
    const wrapper = await render()
    await wrapper.get('[data-tour="groups-create-btn"]').trigger('click')
    await flushPromises()
    await wrapper.get('#create-group-form input[type="text"]').setValue('Subsite DeepSeek')

    const toggle = wrapper.get('[data-testid="create-subsite-only-toggle"]')
    expect(toggle.attributes('aria-checked')).toBe('false')
    await toggle.trigger('click')
    await flushPromises()
    expect(toggle.attributes('aria-checked')).toBe('true')

    // Switching to subscription hides and resets subsite_only
    await wrapper.get('[data-testid="create-subscription-type"]').setValue('subscription')
    await flushPromises()
    expect(wrapper.find('[data-testid="create-subsite-only-toggle"]').exists()).toBe(false)

    // Switching back to standard keeps it cleanly reset to false
    await wrapper.get('[data-testid="create-subscription-type"]').setValue('standard')
    await flushPromises()
    const restoredToggle = wrapper.get('[data-testid="create-subsite-only-toggle"]')
    expect(restoredToggle.attributes('aria-checked')).toBe('false')
    await restoredToggle.trigger('click')
    await flushPromises()

    await wrapper.get('#create-group-form').trigger('submit')
    await flushPromises()
    expect(mocks.create).toHaveBeenCalledOnce()
    expect(mocks.create.mock.calls[0][0]).toMatchObject({
      name: 'Subsite DeepSeek',
      subsite_only: true
    })
  })

  it('loads and updates subsite_only on edit modal and hides toggle for subscription/self-operated groups', async () => {
    mocks.list.mockResolvedValue({
      items: [
        makeGroup({ id: 116, subsite_only: true }),
        makeGroup({ id: 117, subscription_type: 'subscription', subsite_only: false }),
        makeGroup({ id: 118, is_self_operated: true, subsite_only: false })
      ],
      total: 3,
      page: 1,
      page_size: 20,
      pages: 1
    })
    const wrapper = await render()

    const editBtn116 = wrapper.get('[data-row="116"]').findAll('button').find(b => b.text() === 'common.edit')!
    await editBtn116.trigger('click')
    await flushPromises()
    const editToggle = wrapper.get('[data-testid="edit-subsite-only-toggle"]')
    expect(editToggle.attributes('aria-checked')).toBe('true')
    await editToggle.trigger('click')
    await flushPromises()
    expect(editToggle.attributes('aria-checked')).toBe('false')

    await wrapper.get('#edit-group-form').trigger('submit')
    await flushPromises()
    expect(mocks.update).toHaveBeenCalledOnce()
    expect(mocks.update.mock.calls[0][1]).toMatchObject({ subsite_only: false })

    // Subscription group hides toggle
    const editBtn117 = wrapper.get('[data-row="117"]').findAll('button').find(b => b.text() === 'common.edit')!
    await editBtn117.trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="edit-subsite-only-toggle"]').exists()).toBe(false)

    // Self-operated group hides toggle
    const editBtn118 = wrapper.get('[data-row="118"]').findAll('button').find(b => b.text() === 'common.edit')!
    await editBtn118.trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="edit-subsite-only-toggle"]').exists()).toBe(false)
  })

  it('provides non-empty zh and en admin locale keys for subsite_only', () => {
    expect(zh.groups.subsiteOnly).toBeTruthy()
    expect(en.groups.subsiteOnly).toBeTruthy()
    expect(zh.groups.form.subsiteOnly).toBeTruthy()
    expect(en.groups.form.subsiteOnly).toBeTruthy()
    expect(zh.groups.form.subsiteOnlyHint).toBeTruthy()
    expect(en.groups.form.subsiteOnlyHint).toBeTruthy()
  })

  it('hides create subsite_only toggle when subsiteEnabled is false', async () => {
    mocks.subsiteEnabled = false
    try {
      mocks.list.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 0 })
      const wrapper = await render()
      const createBtn = wrapper.findAll('button').find(b => b.text() === 'admin.groups.createGroup')!
      await createBtn.trigger('click')
      await flushPromises()
      expect(wrapper.find('[data-testid="create-subsite-only-toggle"]').exists()).toBe(false)
    } finally {
      mocks.subsiteEnabled = true
    }
  })
})
