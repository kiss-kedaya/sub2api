import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import SubsiteUserMigrationModal from '../SubsiteUserMigrationModal.vue'
import type {
  AdminSubsiteItem,
  SubsiteUserMigrationBatchDetail,
  SubsiteUserMigrationPreviewResponse,
} from '@/api/admin/subsites'

const {
  previewUserMigration,
  executeUserMigration,
  listUserMigrationBatches,
  getUserMigrationBatch,
  rollbackUserMigration,
  showError,
  showSuccess,
} = vi.hoisted(() => ({
  previewUserMigration: vi.fn(),
  executeUserMigration: vi.fn(),
  listUserMigrationBatches: vi.fn(),
  getUserMigrationBatch: vi.fn(),
  rollbackUserMigration: vi.fn(),
  showError: vi.fn(),
  showSuccess: vi.fn(),
}))

vi.mock('@/api/admin/subsites', () => ({
  subsitesAPI: {
    previewUserMigration,
    executeUserMigration,
    listUserMigrationBatches,
    getUserMigrationBatch,
    rollbackUserMigration,
  },
}))

vi.mock('@/stores', () => ({
  useAppStore: () => ({ showError, showSuccess }),
}))

vi.mock('vue-i18n', async (importOriginal) => ({
  ...(await importOriginal<typeof import('vue-i18n')>()),
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      params && typeof params.key === 'string' ? `${key}:${params.key}` : key,
    te: () => true,
  }),
}))

enableAutoUnmount(afterEach)
afterEach(() => vi.restoreAllMocks())

const demoSubsite: AdminSubsiteItem = {
  id: 7,
  owner_user_id: 900,
  owner_email: 'owner@example.test',
  status: 'active',
  site_name: 'Partner Sub',
  rebate_mode: 'spread_only',
  main_site_aff_policy: 'auto_bind_subsite',
  max_markup_ratio: 3,
  commission_freeze_days: 7,
  domains: [],
  downstream_users_count: 5,
  available_commission: 10,
  frozen_commission: 0,
  total_earned: 10,
  debt_balance: 0,
  created_at: '2026-12-01T00:00:00Z',
  updated_at: '2026-12-01T00:00:00Z',
}

const previewFixture: SubsiteUserMigrationPreviewResponse = {
  subsite_id: 7,
  subsite_name: 'Partner Sub',
  subsite_status: 'active',
  owner_user_id: 900,
  owner_email: 'owner@example.test',
  source_type: 'inviter_direct',
  custom_rate_policy: 'drop_to_subsite_l1',
  summary: {
    total_matched: 2,
    eligible_count: 1,
    excluded_count: 1,
    hard_excluded_count: 1,
    soft_skipped_count: 0,
    warning_user_count: 1,
    incompatible_key_count: 1,
    incompatible_key_user_count: 1,
    passkey_only_count: 1,
    custom_main_rate_user_count: 0,
    uninvoiced_main_orders_total: 40,
    total_pre_migration_balance: 50,
    truncated: false,
    returned_count: 2,
  },
  exclusion_buckets: { has_frozen_balance: 1 },
  incompatible_keys: [
    {
      user_id: 101,
      user_email: 'alice@example.test',
      api_key_id: 501,
      api_key_name: 'prod-key',
      group_id: 20,
      group_name: 'Private Group',
      platform: 'openai',
      reason: 'group_not_distributable',
    },
  ],
  group_rate_comparisons: [
    {
      group_id: 10,
      group_name: 'Claude Pro',
      platform: 'anthropic',
      main_rate: 1.0,
      subsite_rate: 1.8,
      floor_rate: 1.5,
      enabled_on_subsite: true,
      affected_key_count: 1,
      affected_user_count: 1,
    },
  ],
  candidates: [
    {
      user_id: 101,
      email: 'alice@example.test',
      username: 'alice',
      status: 'active',
      balance: 50,
      total_recharged: 100,
      created_at: '2026-12-01T00:00:00Z',
      eligible: true,
      warnings: ['incompatible_api_keys', 'passkey_only_no_totp'],
      passkey_only_no_totp: true,
      has_custom_main_rates: false,
      uninvoiced_main_orders_amount: 40,
    },
    {
      user_id: 102,
      email: 'bob@example.test',
      username: 'bob',
      status: 'active',
      balance: 20,
      total_recharged: 20,
      created_at: '2026-12-02T00:00:00Z',
      eligible: false,
      exclusion_reason: 'has_frozen_balance',
      is_hard_exclusion: true,
      passkey_only_no_totp: false,
      has_custom_main_rates: false,
      uninvoiced_main_orders_amount: 0,
    },
  ],
}

const batchDetailFixture: SubsiteUserMigrationBatchDetail = {
  batch: {
    id: 42,
    subsite_id: 7,
    owner_user_id: 900,
    actor_user_id: 1,
    actor_email: 'admin@example.test',
    source_type: 'inviter_direct',
    status: 'completed',
    options: {},
    matched_count: 2,
    migrated_count: 1,
    skipped_count: 1,
    rolled_back_count: 0,
    idempotency_key: 'idem-test-1',
    note: 'wave 1',
    created_at: '2026-12-10T10:00:00Z',
  },
  items: [
    {
      id: 1,
      batch_id: 42,
      subsite_id: 7,
      user_id: 101,
      user_email: 'alice@example.test',
      username: 'alice',
      status: 'migrated',
      pre_balance_snapshot: 50,
      pre_total_recharged_snapshot: 100,
      pre_user_group_rates: {},
      applied_subsite_group_rates: {},
      incompatible_keys: [],
      created_at: '2026-12-10T10:00:00Z',
      migrated_at: '2026-12-10T10:00:00Z',
    },
  ],
}

function mountModal(show = true) {
  return mount(SubsiteUserMigrationModal, {
    props: { show, subsite: demoSubsite },
    global: {
      stubs: {
        BaseDialog: {
          props: ['show'],
          template: '<div v-if="show"><slot /><slot name="footer" /></div>',
        },
        ConfirmDialog: {
          props: ['show'],
          emits: ['confirm', 'cancel'],
          template:
            '<div v-if="show" data-testid="confirm-dialog"><button data-testid="confirm-dialog-ok" @click="$emit(\'confirm\')">OK</button></div>',
        },
        UTabs: { template: '<div />' },
        UAlert: { props: ['title', 'description'], template: '<div>{{ title }} {{ description }}</div>' },
        UButton: {
          props: ['label', 'disabled'],
          emits: ['click'],
          template: '<button :disabled="disabled" @click="$emit(\'click\', $event)">{{ label }}</button>',
        },
        UBadge: { template: '<span><slot /></span>' },
        UFormField: { template: '<div><slot /></div>' },
        UInput: {
          props: ['modelValue'],
          emits: ['update:modelValue'],
          template: '<input :value="modelValue" @input="$emit(\'update:modelValue\', $event.target.value)" />',
        },
        UTextarea: {
          props: ['modelValue'],
          emits: ['update:modelValue'],
          template: '<textarea :value="modelValue" @input="$emit(\'update:modelValue\', $event.target.value)" />',
        },
        UCheckbox: {
          props: ['modelValue', 'label'],
          emits: ['update:modelValue'],
          template:
            '<label><input type="checkbox" :checked="modelValue" @change="$emit(\'update:modelValue\', $event.target.checked)" />{{ label }}</label>',
        },
        Select: { template: '<div />' },
        EmptyState: { template: '<div />' },
        LoadingSpinner: { template: '<div />' },
      },
    },
  })
}

beforeEach(() => {
  previewUserMigration.mockReset().mockResolvedValue(previewFixture)
  executeUserMigration.mockReset().mockResolvedValue(batchDetailFixture)
  listUserMigrationBatches.mockReset().mockResolvedValue({
    items: [batchDetailFixture.batch],
    total: 1,
    page: 1,
    page_size: 20,
    pages: 1,
  })
  getUserMigrationBatch.mockReset().mockResolvedValue(batchDetailFixture)
  rollbackUserMigration.mockReset()
  showError.mockReset()
  showSuccess.mockReset()
})

describe('SubsiteUserMigrationModal', () => {
  it('runs dry-run preview and executes migration with generated idempotency_key', async () => {
    const wrapper = mountModal(true)
    await flushPromises()

    await wrapper.get('[data-testid="migration-run-preview-btn"]').trigger('click')
    await flushPromises()

    expect(previewUserMigration).toHaveBeenCalledTimes(1)
    expect(wrapper.find('[data-testid="migration-preview-results"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="migration-incompat-keys-section"]').text()).toContain('prod-key')
    expect(wrapper.find('[data-testid="migration-rate-comparisons-section"]').text()).toContain('Claude Pro')

    await wrapper.get('[data-testid="migration-execute-btn"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="confirm-dialog-ok"]').trigger('click')
    await flushPromises()

    expect(executeUserMigration).toHaveBeenCalledTimes(1)
    const [, execPayload] = executeUserMigration.mock.calls[0]
    expect(execPayload.idempotency_key).toMatch(/^subsite-mig-7-/)
    // Confirmed preview had 1 eligible user while batch limit was 100 -> must submit limit: 1
    expect(execPayload.limit).toBe(1)
    expect(wrapper.find('[data-testid="migration-execute-receipt"]').exists()).toBe(true)
    expect(wrapper.emitted('migrated')).toBeTruthy()
  })

  it('displays blocked_users details on HTTP 409 rollback conflict', async () => {
    rollbackUserMigration.mockRejectedValueOnce({
      status: 409,
      reason: 'SUBSITE_MIGRATION_ROLLBACK_BLOCKED',
      message: 'migration rollback blocked for 1 user(s)',
      data: {
        blocked_users: [
          {
            user_id: 101,
            user_email: 'alice@example.test',
            reasons: ['has_subsite_bonus_balance'],
          },
        ],
      },
    })

    const wrapper = mountModal(false)
    await wrapper.setProps({ show: true })
    await flushPromises()

    expect(listUserMigrationBatches).toHaveBeenCalledTimes(1)
    await wrapper.get('[data-testid="migration-batch-rollback-42"]').trigger('click')
    await flushPromises()

    await wrapper.get('[data-testid="migration-rollback-reason-input"]').setValue('wrong batch')
    await wrapper.get('[data-testid="migration-rollback-confirm-btn"]').trigger('click')
    await flushPromises()

    expect(rollbackUserMigration).toHaveBeenCalledWith(7, 42, {
      reason: 'wrong batch',
      skip_blocked: false,
    })
    const blockedPanel = wrapper.find('[data-testid="migration-rollback-blocked-list"]')
    expect(blockedPanel.exists()).toBe(true)
    expect(blockedPanel.text()).toContain('alice@example.test')
    expect(blockedPanel.text()).toContain('has_subsite_bonus_balance')
  })

  it('persists pending attempt across preview refresh and modal close/reopen, reuses idempotency_key on retry, and allows explicit discard', async () => {
    executeUserMigration
      .mockRejectedValueOnce({ status: 504, message: 'Gateway Timeout' })
      .mockResolvedValueOnce(batchDetailFixture)

    const wrapper = mountModal(true)
    await flushPromises()

    await wrapper.get('[data-testid="migration-run-preview-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="migration-execute-btn"]').exists()).toBe(true)

    // Changing a filter immediately invalidates the old preview
    await wrapper.get('[data-testid="migration-filter-limit"]').setValue('50')
    await flushPromises()
    expect(wrapper.find('[data-testid="migration-preview-results"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="migration-execute-btn"]').exists()).toBe(false)

    // Re-preview under new filters
    await wrapper.get('[data-testid="migration-run-preview-btn"]').trigger('click')
    await flushPromises()

    // First execute fails with ambiguous 504 -> pending recovery banner appears
    await wrapper.get('[data-testid="migration-execute-btn"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="confirm-dialog-ok"]').trigger('click')
    await flushPromises()
    expect(executeUserMigration).toHaveBeenCalledTimes(1)
    const firstPayload = executeUserMigration.mock.calls[0][1]
    expect(firstPayload.limit).toBe(1)
    expect(wrapper.find('[data-testid="migration-pending-attempt-banner"]').exists()).toBe(true)

    // Re-running preview AND closing/reopening the modal MUST NOT clear the pending attempt
    await wrapper.get('[data-testid="migration-run-preview-btn"]').trigger('click')
    await flushPromises()
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(wrapper.find('[data-testid="migration-pending-attempt-banner"]').exists()).toBe(true)

    // Clicking "Retry & Recover Original Batch" reuses the EXACT same idempotency_key & payload
    await wrapper.get('[data-testid="migration-retry-pending-btn"]').trigger('click')
    await flushPromises()
    expect(executeUserMigration).toHaveBeenCalledTimes(2)
    expect(executeUserMigration.mock.calls[1][1]).toEqual(firstPayload)
    expect(wrapper.find('[data-testid="migration-pending-attempt-banner"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="migration-execute-receipt"]').exists()).toBe(true)
  })

  it('discards stale in-flight preview response after closing modal and supports history pagination', async () => {
    let resolvePreview!: (v: SubsiteUserMigrationPreviewResponse) => void
    previewUserMigration.mockReturnValueOnce(
      new Promise<SubsiteUserMigrationPreviewResponse>((resolve) => {
        resolvePreview = resolve
      }),
    )
    listUserMigrationBatches
      .mockResolvedValueOnce({
        items: [batchDetailFixture.batch],
        total: 25,
        page: 1,
        page_size: 20,
        pages: 2,
      })
      .mockResolvedValueOnce({
        items: [{ ...batchDetailFixture.batch, id: 41 }],
        total: 25,
        page: 2,
        page_size: 20,
        pages: 2,
      })

    const wrapper = mountModal(false)
    await wrapper.setProps({ show: true })
    await flushPromises()

    // Verify history pagination renders and advances to page 2
    expect(wrapper.find('[data-testid="migration-history-pagination"]').exists()).toBe(true)
    await wrapper.get('[data-testid="migration-history-next-btn"]').trigger('click')
    await flushPromises()
    expect(listUserMigrationBatches).toHaveBeenLastCalledWith(7, { page: 2, page_size: 20 })

    // Trigger preview, close modal before it settles, then resolve -> stale result must be ignored
    await wrapper.get('[data-testid="migration-run-preview-btn"]').trigger('click')
    await wrapper.setProps({ show: false })
    resolvePreview(previewFixture)
    await flushPromises()
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(wrapper.find('[data-testid="migration-preview-results"]').exists()).toBe(false)
  })

  it('ignores stale retry failure after the same idempotency key already succeeded and a new batch started', async () => {
    let rejectStaleRetry!: (err: unknown) => void
    executeUserMigration
      // 1. Initial attempt K fails ambiguously -> stored in pendingMigrationAttempts
      .mockRejectedValueOnce({ status: 504, message: 'Gateway Timeout' })
      // 2. First retry of K hangs in-flight while modal is closed and reopened
      .mockReturnValueOnce(
        new Promise<SubsiteUserMigrationBatchDetail>((_resolve, reject) => {
          rejectStaleRetry = reject
        }),
      )
      // 3. Second retry of K succeeds -> K is marked resolved and cleared from pending
      .mockResolvedValueOnce(batchDetailFixture)
      // 4. New batch J fails ambiguously -> J becomes the active pending attempt
      .mockRejectedValueOnce({ status: 502, message: 'Bad Gateway' })

    const wrapper = mountModal(true)
    await flushPromises()

    await wrapper.get('[data-testid="migration-run-preview-btn"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="migration-execute-btn"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="confirm-dialog-ok"]').trigger('click')
    await flushPromises()

    const keyK = executeUserMigration.mock.calls[0][1].idempotency_key
    expect(wrapper.find('[data-testid="migration-pending-attempt-banner"]').text()).toContain(keyK)

    // Start first retry of K (hangs), then close & reopen modal to unlock executing flag
    await wrapper.get('[data-testid="migration-retry-pending-btn"]').trigger('click')
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true })
    await flushPromises()

    // Second retry of K succeeds
    await wrapper.get('[data-testid="migration-retry-pending-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="migration-pending-attempt-banner"]').exists()).toBe(false)

    // Start brand-new batch J (fails 502 -> banner shows J)
    await wrapper.get('[data-testid="migration-run-preview-btn"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="migration-execute-btn"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="confirm-dialog-ok"]').trigger('click')
    await flushPromises()

    const keyJ = executeUserMigration.mock.calls[3][1].idempotency_key
    expect(keyJ).not.toBe(keyK)
    expect(wrapper.find('[data-testid="migration-pending-attempt-banner"]').text()).toContain(keyJ)

    // Now the stale first retry of K rejects with 504 -> MUST NOT resurrect K or clobber J
    rejectStaleRetry({ status: 504, message: 'Late Timeout for K' })
    await flushPromises()
    expect(wrapper.find('[data-testid="migration-pending-attempt-banner"]').text()).toContain(keyJ)
    expect(wrapper.find('[data-testid="migration-pending-attempt-banner"]').text()).not.toContain(keyK)

    // Retrying now must send J (not K) and clear the banner cleanly
    executeUserMigration.mockResolvedValueOnce(batchDetailFixture)
    await wrapper.get('[data-testid="migration-retry-pending-btn"]').trigger('click')
    await flushPromises()
    expect(executeUserMigration).toHaveBeenCalledTimes(5)
    expect(executeUserMigration.mock.calls[4][1].idempotency_key).toBe(keyJ)
    expect(wrapper.find('[data-testid="migration-pending-attempt-banner"]').exists()).toBe(false)
  })

  it('preserves pending recovery attempt when retry hits STEP_UP_CANCELLED or a client 4xx error', async () => {
    executeUserMigration
      .mockRejectedValueOnce({ status: 504, message: 'Gateway Timeout' })
      .mockRejectedValueOnce({ code: 'STEP_UP_CANCELLED' })
      .mockRejectedValueOnce({ status: 403, message: 'Forbidden' })
      .mockResolvedValueOnce(batchDetailFixture)

    const wrapper = mountModal(true)
    await flushPromises()

    await wrapper.get('[data-testid="migration-run-preview-btn"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="migration-execute-btn"]').trigger('click')
    await flushPromises()
    await wrapper.get('[data-testid="confirm-dialog-ok"]').trigger('click')
    await flushPromises()

    const originalPayload = executeUserMigration.mock.calls[0][1]
    expect(wrapper.find('[data-testid="migration-pending-attempt-banner"]').exists()).toBe(true)

    // Retry 1: Step-Up dialog dismissed -> pending entry MUST remain intact and no error toast
    await wrapper.get('[data-testid="migration-retry-pending-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="migration-pending-attempt-banner"]').exists()).toBe(true)
    expect(showError).toHaveBeenCalledTimes(1) // only from initial 504

    // Retry 2: client/auth 403 error -> pending entry MUST STILL remain intact
    await wrapper.get('[data-testid="migration-retry-pending-btn"]').trigger('click')
    await flushPromises()
    expect(wrapper.find('[data-testid="migration-pending-attempt-banner"]').exists()).toBe(true)
    expect(showError).toHaveBeenCalledTimes(2)

    // Retry 3: succeeds with the exact original idempotency_key
    await wrapper.get('[data-testid="migration-retry-pending-btn"]').trigger('click')
    await flushPromises()
    expect(executeUserMigration).toHaveBeenCalledTimes(4)
    expect(executeUserMigration.mock.calls[3][1]).toEqual(originalPayload)
    expect(wrapper.find('[data-testid="migration-pending-attempt-banner"]').exists()).toBe(false)
  })
})
