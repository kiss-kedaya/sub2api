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
          props: ['data'],
          template: `
            <div data-testid="table-stub">
              <div v-for="row in data" :key="row.id" :data-testid="'channel-row-' + row.id">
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
        ConfirmDialog: true,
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
})
