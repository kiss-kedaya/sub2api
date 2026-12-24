import { defineComponent } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import type { Channel } from '@/api/admin/channels'
import ChannelManagementPanel from '../ChannelManagementPanel.vue'
import type { ChannelsAdapter } from '../channelAdapter'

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

vi.mock('vue-router', () => ({
  useRoute: () => ({ query: {} }),
  useRouter: () => ({ replace: vi.fn() }),
}))

vi.mock('vue-i18n', async (importOriginal) => ({
  ...(await importOriginal<typeof import('vue-i18n')>()),
  useI18n: () => ({
    t: (key: string, fallback?: string) => (typeof fallback === 'string' ? fallback : key),
  }),
}))

const sampleChannel: Channel = {
  id: 1,
  name: 'Primary Channel',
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
}

function mountPanel(adapter: ChannelsAdapter) {
  return mount(ChannelManagementPanel, {
    props: {
      adapter,
      embedded: true,
    },
    global: {
      stubs: {
        DataTable: defineComponent({
          props: ['data', 'selectable', 'selectedKeys'],
          emits: ['update:selectedKeys'],
          template: `
            <div data-testid="table-stub">
              <div v-for="row in data" :key="row.id" :data-testid="'channel-row-' + row.id">
                <input
                  v-if="selectable"
                  type="checkbox"
                  :data-testid="'channel-select-' + row.id"
                  :checked="(selectedKeys || []).includes(row.id)"
                  @change="$emit('update:selectedKeys', ($event.target.checked ? [...(selectedKeys || []), row.id] : (selectedKeys || []).filter((id) => id !== row.id)))"
                />
                <slot name="cell-pricing_count" :row="row" />
                <slot name="cell-actions" :row="row" />
              </div>
            </div>
          `,
        }),
        AdminRowAction: defineComponent({
          props: ['label', 'icon', 'disabled'],
          emits: ['click'],
          template: '<button :data-testid="\'row-action-\' + icon" :disabled="disabled" @click="$emit(\'click\')">{{ label }}</button>',
        }),
        ChannelFormDialog: defineComponent({
          name: 'ChannelFormDialog',
          props: ['show', 'channel', 'groups'],
          emits: ['close', 'saved'],
          template: '<div v-if="show" data-testid="channel-form-dialog-stub" :data-channel-id="channel?.id ?? \'new\'" :data-group-count="groups?.length ?? 0" />',
        }),
        ConfirmDialog: defineComponent({
          props: ['show', 'title', 'message'],
          emits: ['confirm', 'cancel'],
          template: '<div v-if="show" data-testid="confirm-dialog"><button data-testid="confirm-yes" @click="$emit(\'confirm\')">yes</button></div>',
        }),
        SubsiteBatchBar: defineComponent({
          props: ['count'],
          emits: ['clear'],
          template: '<div v-if="count > 0" data-testid="subsite-batch-bar"><slot /></div>',
        }),
        Pagination: true,
        EmptyState: true,
        Select: true,
        UInput: true,
        UDropdownMenu: true,
        UButton: defineComponent({
          props: ['label', 'disabled'],
          emits: ['click'],
          template: '<button :disabled="disabled" @click="$emit(\'click\')">{{ label }}</button>',
        }),
      },
    },
  })
}

describe('ChannelManagementPanel group loading guard', () => {
  beforeEach(() => {
    vi.clearAllMocks()
    localStorage.clear()
  })

  it('refuses to open edit or create dialog when listGroups fails, then opens after retry succeeds', async () => {
    const listGroups = vi
      .fn()
      // Initial mount failure
      .mockRejectedValueOnce(new Error('groups backend unavailable'))
      // Edit click retry failure
      .mockRejectedValueOnce(new Error('groups backend unavailable'))
      // Create click failure
      .mockRejectedValueOnce(new Error('groups backend unavailable'))
      // Edit click retry success
      .mockResolvedValueOnce([
        { id: 11, name: 'Anthropic Main', platform: 'anthropic', rate_multiplier: 1 },
      ])

    const adapter: ChannelsAdapter = {
      listChannels: vi.fn().mockResolvedValue({ items: [sampleChannel], total: 1 }),
      getChannelById: vi.fn().mockResolvedValue(sampleChannel),
      createChannel: vi.fn(),
      updateChannel: vi.fn(),
      deleteChannel: vi.fn(),
      getModelDefaultPricing: vi.fn(),
      syncPricingModels: vi.fn(),
      listGroups,
    }

    const wrapper = mountPanel(adapter)
    await flushPromises()

    // Click Edit while groups load fails -> must NOT open dialog and must show error toast
    await wrapper.get('[data-testid="row-action-edit"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="channel-form-dialog-stub"]').exists()).toBe(false)
    expect(showError).toHaveBeenCalledTimes(1)

    // Click Create while groups load fails -> also must NOT open dialog
    await wrapper.get('[data-testid="channel-create-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="channel-form-dialog-stub"]').exists()).toBe(false)
    expect(showError).toHaveBeenCalledTimes(2)

    // Retry Edit once groups load succeeds -> opens dialog with populated groups
    await wrapper.get('[data-testid="row-action-edit"]').trigger('click')
    await flushPromises()
    const dialog = wrapper.find('[data-testid="channel-form-dialog-stub"]')
    expect(dialog.exists()).toBe(true)
    expect(dialog.attributes('data-channel-id')).toBe('1')
    expect(dialog.attributes('data-group-count')).toBe('1')
    wrapper.unmount()
  })

  it('duplicates a channel and executes batch operations when adapter supports them', async () => {
    const duplicateChannel = vi.fn().mockResolvedValue({ ...sampleChannel, id: 2, name: 'Primary Channel (Copy)', status: 'disabled' })
    const batchChannels = vi.fn().mockResolvedValue({
      total: 1,
      success_count: 1,
      failed_count: 0,
      success_ids: [1],
      failed_ids: [],
    })
    const adapter: ChannelsAdapter = {
      listChannels: vi.fn().mockResolvedValue({ items: [sampleChannel], total: 1 }),
      getChannelById: vi.fn().mockResolvedValue(sampleChannel),
      createChannel: vi.fn(),
      updateChannel: vi.fn(),
      duplicateChannel,
      batchChannels,
      deleteChannel: vi.fn(),
      getModelDefaultPricing: vi.fn(),
      syncPricingModels: vi.fn(),
      listGroups: vi.fn().mockResolvedValue([]),
    }

    const wrapper = mountPanel(adapter)
    await flushPromises()

    await wrapper.get('[data-testid="channel-duplicate-1"]').trigger('click')
    await flushPromises()
    expect(duplicateChannel).toHaveBeenCalledWith(1)
    expect(showSuccess).toHaveBeenCalled()

    await wrapper.get('[data-testid="channel-select-1"]').setValue(true)
    await flushPromises()
    expect(wrapper.find('[data-testid="subsite-batch-bar"]').exists()).toBe(true)

    await wrapper.get('[data-testid="channels-batch-disable"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    await flushPromises()
    expect(batchChannels).toHaveBeenCalledWith([1], 'disable')
    wrapper.unmount()
  })

  it('renders domestic default active badge and restrict-empty warning badge in pricing column', async () => {
    const channels: Channel[] = [
      {
        ...sampleChannel,
        id: 10,
        name: 'DeepSeek Default',
        domestic_default_pricing_enabled: true,
        restrict_models: true,
        model_pricing: [],
      },
      {
        ...sampleChannel,
        id: 11,
        name: 'Misconfigured Restricted',
        domestic_default_pricing_enabled: false,
        restrict_models: true,
        model_pricing: [],
      },
    ]
    const adapter: ChannelsAdapter = {
      listChannels: vi.fn().mockResolvedValue({ items: channels, total: 2 }),
      getChannelById: vi.fn(),
      createChannel: vi.fn(),
      updateChannel: vi.fn(),
      deleteChannel: vi.fn(),
      getModelDefaultPricing: vi.fn(),
      syncPricingModels: vi.fn(),
      listGroups: vi.fn().mockResolvedValue([]),
    }

    const wrapper = mountPanel(adapter)
    await flushPromises()

    const row10 = wrapper.get('[data-testid="channel-row-10"]')
    expect(row10.find('[data-testid="channel-pricing-domestic-default-badge"]').exists()).toBe(true)
    expect(row10.find('[data-testid="channel-pricing-restrict-empty-badge"]').exists()).toBe(false)

    const row11 = wrapper.get('[data-testid="channel-row-11"]')
    expect(row11.find('[data-testid="channel-pricing-domestic-default-badge"]').exists()).toBe(false)
    expect(row11.find('[data-testid="channel-pricing-restrict-empty-badge"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('resets pagination.page to 1 when status filter changes on page 2+', async () => {
    const listChannels = vi.fn().mockResolvedValue({ items: [sampleChannel], total: 40 })
    const adapter: ChannelsAdapter = {
      listChannels,
      getChannelById: vi.fn(),
      createChannel: vi.fn(),
      updateChannel: vi.fn(),
      deleteChannel: vi.fn(),
      getModelDefaultPricing: vi.fn(),
      syncPricingModels: vi.fn(),
      listGroups: vi.fn().mockResolvedValue([]),
    }

    const wrapper = mount(ChannelManagementPanel, {
      props: { adapter, embedded: true },
      global: {
        stubs: {
          DataTable: true,
          ChannelFormDialog: true,
          ConfirmDialog: true,
          SubsiteBatchBar: true,
          EmptyState: true,
          SearchInput: true,
          UDropdownMenu: true,
          UButton: true,
          Pagination: defineComponent({
            emits: ['update:page'],
            template: '<button data-testid="goto-page-2" @click="$emit(\'update:page\', 2)">p2</button>',
          }),
          Select: defineComponent({
            props: ['modelValue'],
            emits: ['update:modelValue', 'change'],
            template:
              '<button data-testid="status-filter-active" @click="$emit(\'update:modelValue\', \'active\'); $emit(\'change\', \'active\')">active</button>',
          }),
        },
      },
    })
    await flushPromises()
    expect(listChannels).toHaveBeenLastCalledWith(1, 20, expect.any(Object), expect.any(Object))

    await wrapper.get('[data-testid="goto-page-2"]').trigger('click')
    await flushPromises()
    expect(listChannels).toHaveBeenLastCalledWith(2, 20, expect.any(Object), expect.any(Object))

    await wrapper.get('[data-testid="status-filter-active"]').trigger('click')
    await flushPromises()
    expect(listChannels).toHaveBeenLastCalledWith(
      1,
      20,
      expect.objectContaining({ status: 'active' }),
      expect.any(Object),
    )
    wrapper.unmount()
  })
})
