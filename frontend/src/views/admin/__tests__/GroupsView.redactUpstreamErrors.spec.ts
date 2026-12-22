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
  showError: vi.fn(), showSuccess: vi.fn()
}))

vi.mock('@/api/admin', () => ({ adminAPI: {
  groups: { list: mocks.list, create: mocks.create, update: mocks.update, duplicate: mocks.duplicate,
    getAll: vi.fn().mockResolvedValue([]), getModelAllowlistCandidates: mocks.candidates,
    getUsageSummary: mocks.usage, getCapacitySummary: mocks.capacity, getLiveCapability: mocks.live,
    delete: vi.fn(), updateSortOrder: vi.fn() },
  accounts: { list: vi.fn().mockResolvedValue({ items: [] }), getById: vi.fn() }
} }))
vi.mock('@/stores/app', () => ({ useAppStore: () => ({ showError: mocks.showError, showSuccess: mocks.showSuccess }) }))
vi.mock('@/stores/auth', () => ({ useAuthStore: () => ({ isSimpleMode: false }) }))
vi.mock('@/stores/onboarding', () => ({ useOnboardingStore: () => ({ isCurrentStep: () => false, nextStep: vi.fn() }) }))
vi.mock('vue-i18n', async () => ({
  ...await vi.importActual<typeof import('vue-i18n')>('vue-i18n'),
  useI18n: () => ({ t: (key: string) => key, locale: ref('zh') })
}))

enableAutoUnmount(afterEach)

function group(patch: Partial<AdminGroup> = {}): AdminGroup {
  return {
    id: 42, name: 'Primary', description: null, platform: 'openai', rate_multiplier: 1,
    is_exclusive: false, status: 'active', subscription_type: 'standard',
    daily_limit_usd: null, weekly_limit_usd: null, monthly_limit_usd: null,
    long_context_pricing_enabled: true, force_openai_fast: false, free_openai_fast: false, model_pricing: [],
    allow_image_generation: false, allow_batch_image_generation: false, image_rate_independent: false,
    image_rate_multiplier: 1, batch_image_discount_multiplier: 0.5, batch_image_hold_multiplier: 0.6,
    image_price_1k: null, image_price_2k: null, image_price_4k: null,
    video_rate_independent: false, video_rate_multiplier: 1,
    video_price_480p: null, video_price_720p: null, video_price_1080p: null,
    web_search_price_per_call: null, search_price_per_1k: null, grok_moderation_refusal_price: null,
    audio_realtime_price_per_min: null, audio_tts_price_per_million_chars: null, audio_stt_price_per_hour: null,
    peak_rate_enabled: false, peak_start: '', peak_end: '', peak_rate_multiplier: 1,
    profit_control_enabled: false, profit_min_margin: 0, profit_safety_buffer: 0,
    claude_code_only: false, fallback_group_id: null, fallback_group_id_on_invalid_request: null,
    allow_live: false, require_oauth_only: false, require_privacy_set: false,
    redact_upstream_errors: true,
    model_routing: null, model_routing_enabled: false, mcp_xml_inject: true, sort_order: 0,
    created_at: '2026-10-26T00:00:00Z', updated_at: '2026-10-26T00:00:00Z', ...patch
  }
}

const SelectStub = defineComponent({
  props: { modelValue: [String, Number, Boolean], options: { type: Array as PropType<Array<{ value: string; label: string }>>, default: () => [] } },
  emits: ['update:modelValue', 'change'],
  setup(props, { emit, attrs }) {
    return () => h('select', {
      ...attrs,
      value: props.modelValue as string,
      onChange: (event: Event) => {
        const value = (event.target as HTMLSelectElement).value
        emit('update:modelValue', value)
        emit('change', value)
      }
    }, props.options.map(option => h('option', { value: option.value }, option.label)))
  }
})
const ValidatedFieldStub = defineComponent({ setup(_props, { expose }) {
  expose({ validate: () => true, resetValidation: () => undefined })
  return () => h('div')
} })

async function render() {
  const wrapper = mount(GroupsView, { global: { stubs: {
    AppLayout: { template: '<main><slot /></main>' },
    TablePageLayout: { template: '<section><slot name="filters" /><slot name="table" /><slot name="pagination" /></section>' },
    DataTable: { props: ['data'], template: '<div><div v-for="row in data" :key="row.id" :data-row="row.id"><slot name="cell-actions" :row="row" /></div></div>' },
    BaseDialog: { props: ['show'], template: '<div v-if="show"><slot /><slot name="footer" /></div>' },
    Select: SelectStub, ReasoningEffortPolicyFields: ValidatedFieldStub, CodexManifestAccountsField: ValidatedFieldStub,
    ConfirmDialog: true, Pagination: true, EmptyState: true, PlatformIcon: true, Icon: true,
    GroupCapacityBadge: true, GroupRateMultipliersModal: true, GroupRPMOverridesModal: true,
    PricingEntryCard: true, VueDraggable: true
  } } })
  await flushPromises()
  return wrapper
}

beforeEach(() => {
  vi.clearAllMocks()
  localStorage.clear()
  mocks.list.mockResolvedValue({ items: [group()], total: 1, page: 1, page_size: 20, pages: 1 })
  mocks.create.mockResolvedValue(group({ id: 43 }))
  mocks.update.mockResolvedValue(group())
  mocks.candidates.mockResolvedValue([])
  mocks.usage.mockResolvedValue([])
  mocks.capacity.mockResolvedValue([])
  mocks.live.mockResolvedValue({ supported: false })
})

describe('GroupsView upstream error redaction setting & filter', () => {
  it('defaults redact_upstream_errors to true only when platform is openai and honors manual override', async () => {
    const wrapper = await render()
    await wrapper.get('[data-tour="groups-create-btn"]').trigger('click')
    await flushPromises()
    await wrapper.get('#create-group-form input[type="text"]').setValue('Test Group')

    const toggle = wrapper.get('[data-testid="create-redact-upstream-errors"]')
    // Initial createForm.platform is anthropic -> default false
    expect(toggle.attributes('aria-checked')).toBe('false')

    // Switch platform to openai -> automatically becomes true
    const platformSelect = wrapper.get('#create-group-form select')
    await platformSelect.setValue('openai')
    await flushPromises()
    expect(toggle.attributes('aria-checked')).toBe('true')

    // Switch platform to gemini -> automatically returns to false
    await platformSelect.setValue('gemini')
    await flushPromises()
    expect(toggle.attributes('aria-checked')).toBe('false')

    // Switch back to openai, then manually disable -> stays disabled even if platform switches
    await platformSelect.setValue('openai')
    await flushPromises()
    expect(toggle.attributes('aria-checked')).toBe('true')
    await toggle.trigger('click')
    await flushPromises()
    expect(toggle.attributes('aria-checked')).toBe('false')

    await wrapper.get('#create-group-form').trigger('submit')
    await flushPromises()
    expect(mocks.create).toHaveBeenCalledOnce()
    expect(mocks.create.mock.calls[0][0]).toMatchObject({
      platform: 'openai',
      redact_upstream_errors: false
    })
  })

  it('loads and updates redact_upstream_errors on edit modal', async () => {
    mocks.list.mockResolvedValue({
      items: [group({ id: 55, platform: 'anthropic', redact_upstream_errors: false })],
      total: 1, page: 1, page_size: 20, pages: 1
    })
    const wrapper = await render()
    const editBtn = wrapper.get('[data-row="55"]').findAll('button').find(b => b.text() === 'common.edit')!
    await editBtn.trigger('click')
    await flushPromises()

    const toggle = wrapper.get('[data-testid="edit-redact-upstream-errors"]')
    expect(toggle.attributes('aria-checked')).toBe('false')
    await toggle.trigger('click')
    await flushPromises()
    expect(toggle.attributes('aria-checked')).toBe('true')

    await wrapper.get('#edit-group-form').trigger('submit')
    await flushPromises()
    expect(mocks.update).toHaveBeenCalledOnce()
    expect(mocks.update.mock.calls[0][1]).toMatchObject({ redact_upstream_errors: true })
  })

  it('filters group list by redact_upstream_errors from toolbar select and resets pagination', async () => {
    mocks.list.mockResolvedValue({ items: [group()], total: 60, page: 1, page_size: 20, pages: 3 })
    const wrapper = await render()
    // Simulate navigating to page 3 before changing the filter
    ;(wrapper.vm as any).handlePageChange(3)
    await flushPromises()
    expect(mocks.list).toHaveBeenLastCalledWith(3, 20, expect.any(Object), expect.any(Object))

    const filterSelect = wrapper.get('[data-testid="groups-filter-redact-upstream-errors"]')

    await filterSelect.setValue('true')
    await flushPromises()
    expect(mocks.list).toHaveBeenLastCalledWith(
      1, 20,
      expect.objectContaining({ redact_upstream_errors: true }),
      expect.any(Object)
    )

    await filterSelect.setValue('false')
    await flushPromises()
    expect(mocks.list).toHaveBeenLastCalledWith(
      1, 20,
      expect.objectContaining({ redact_upstream_errors: false }),
      expect.any(Object)
    )

    await filterSelect.setValue('')
    await flushPromises()
    expect(mocks.list).toHaveBeenLastCalledWith(
      1, 20,
      expect.objectContaining({ redact_upstream_errors: undefined }),
      expect.any(Object)
    )
  })

  it('resets pagination to page 1 when platform, status, or exclusive filters change', async () => {
    mocks.list.mockResolvedValue({ items: [group()], total: 60, page: 1, page_size: 20, pages: 3 })
    const wrapper = await render()
    const selects = wrapper.findAll('select')
    // platform, status, is_exclusive precede redact_upstream_errors
    for (let i = 0; i < 3; i++) {
      (wrapper.vm as any).handlePageChange(3)
      await flushPromises()
      expect(mocks.list).toHaveBeenLastCalledWith(3, 20, expect.any(Object), expect.any(Object))

      const optValues = selects[i].findAll('option').map(o => o.attributes('value')).filter(Boolean)
      await selects[i].setValue(optValues[0] ?? '')
      await flushPromises()
      expect(mocks.list).toHaveBeenLastCalledWith(1, 20, expect.any(Object), expect.any(Object))
    }
  })

  it('reloads filtered list when editing a group removes it from active redact filter', async () => {
    mocks.list.mockResolvedValue({
      items: [group({ id: 77, platform: 'openai', redact_upstream_errors: true })],
      total: 1, page: 1, page_size: 20, pages: 1
    })
    mocks.update.mockResolvedValue(group({ id: 77, platform: 'openai', redact_upstream_errors: false }))
    const wrapper = await render()

    const filterSelect = wrapper.get('[data-testid="groups-filter-redact-upstream-errors"]')
    await filterSelect.setValue('true')
    await flushPromises()
    const callsBeforeEdit = mocks.list.mock.calls.length

    const editBtn = wrapper.get('[data-row="77"]').findAll('button').find(b => b.text() === 'common.edit')!
    await editBtn.trigger('click')
    await flushPromises()

    await wrapper.get('[data-testid="edit-redact-upstream-errors"]').trigger('click')
    await flushPromises()
    await wrapper.get('#edit-group-form').trigger('submit')
    await flushPromises()

    expect(mocks.update).toHaveBeenCalledOnce()
    expect(mocks.list.mock.calls.length).toBeGreaterThan(callsBeforeEdit)
  })

  it('defines zh and en i18n keys for redactUpstreamErrors', () => {
    expect(zh.groups.redactUpstreamErrors.label).toBeTruthy()
    expect(zh.groups.redactUpstreamErrors.hint).toBeTruthy()
    expect(zh.groups.redactUpstreamErrors.filterAll).toBeTruthy()
    expect(zh.groups.redactUpstreamErrors.filterEnabled).toBeTruthy()
    expect(zh.groups.redactUpstreamErrors.filterDisabled).toBeTruthy()
    expect(en.groups.redactUpstreamErrors.label).toBeTruthy()
    expect(en.groups.redactUpstreamErrors.hint).toBeTruthy()
    expect(en.groups.redactUpstreamErrors.filterAll).toBeTruthy()
    expect(en.groups.redactUpstreamErrors.filterEnabled).toBeTruthy()
    expect(en.groups.redactUpstreamErrors.filterDisabled).toBeTruthy()
  })
})
