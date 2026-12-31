import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'

const { apiMock, showSuccessMock, showErrorMock, fetchPublicSettingsMock } = vi.hoisted(() => ({
  apiMock: {
    getDisplayPreferences: vi.fn(),
    updateDisplayPreferences: vi.fn(),
    listGroups: vi.fn(),
    listSelfOperatedGroups: vi.fn(),
    softDeleteUser: vi.fn(),
  },
  showSuccessMock: vi.fn(),
  showErrorMock: vi.fn(),
  fetchPublicSettingsMock: vi.fn(),
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      params ? `${key}:${JSON.stringify(params)}` : key,
    te: () => true,
  }),
}))

vi.mock('@/stores', () => ({
  useAppStore: () => ({
    showSuccess: showSuccessMock,
    showError: showErrorMock,
    fetchPublicSettings: fetchPublicSettingsMock,
  }),
}))

vi.mock('@/api/subsiteAdmin', () => ({
  subsiteAdminAPI: apiMock,
  default: apiMock,
}))

vi.mock('vue-draggable-plus', () => ({
  VueDraggable: {
    name: 'VueDraggable',
    props: ['modelValue'],
    template: '<div><slot /></div>',
  },
}))

import SubsiteProfitTrendCard from '../SubsiteProfitTrendCard.vue'
import SubsiteDisableKeyDialog from '../SubsiteDisableKeyDialog.vue'
import SubsiteDisplayPreferencesCard from '../SubsiteDisplayPreferencesCard.vue'
import SubsiteChannelStatusSortModal from '../SubsiteChannelStatusSortModal.vue'
import SubsiteDeleteUserDialog from '../SubsiteDeleteUserDialog.vue'

enableAutoUnmount(afterEach)

const commonStubs = {
  BaseDialog: {
    props: ['show', 'title'],
    template: '<div v-if="show" data-testid="base-dialog"><slot /><slot name="footer" /></div>',
  },
  HelpTooltip: { template: '<span />' },
  PlatformIcon: { template: '<span />' },
  LoadingSpinner: { template: '<span />' },
  EmptyState: { props: ['title'], template: '<div>{{ title }}</div>' },
}

describe('Subsite 7-feature modular components', () => {
  beforeEach(() => {
    vi.clearAllMocks()
  })

  it('Item 1: SubsiteProfitTrendCard toggles wallet vs est. net profit, renders negative bars, and updates breakdown', async () => {
    const wrapper = mount(SubsiteProfitTrendCard, {
      props: {
        period: 'd7',
        stats: {
          total_users: 10,
          active_users: 8,
          today_new_users: 1,
          today_requests: 100,
          today_tokens: 10000,
          today_billed: 20,
          today_spread: 8,
          today_self_operated_upstream_cost: 3,
          today_estimated_net_profit: 5,
          today_recharge: 30,
          d7_requests: 700,
          d7_billed: 140,
          d7_spread: 50,
          d7_self_operated_upstream_cost: 22,
          d7_estimated_net_profit: 28,
          d7_recharge: 200,
          d30_requests: 2000,
          d30_billed: 400,
          d30_spread: 120,
          d30_self_operated_upstream_cost: 40,
          d30_estimated_net_profit: 80,
          d30_recharge: 600,
        },
        dailyTrend: [
          {
            date: '2026-12-28',
            requests: 120,
            tokens: 10000,
            billed_amount: 30,
            spread_amount: 10,
            self_operated_upstream_cost: 4,
            estimated_net_profit: 6,
            recharge_amount: 0,
          },
          {
            date: '2026-12-29',
            requests: 150,
            tokens: 12000,
            billed_amount: 40,
            spread_amount: 5,
            self_operated_upstream_cost: 8.5,
            estimated_net_profit: -3.5,
            recharge_amount: 50,
          },
        ],
      },
      global: { stubs: commonStubs },
    })

    // Default wallet mode shows $50.0000, aria-pressed=true, and standard non-negative bars
    expect(wrapper.get('[data-testid="profit-mode-wallet"]').attributes('aria-pressed')).toBe('true')
    expect(wrapper.get('[data-testid="profit-mode-net"]').attributes('aria-pressed')).toBe('false')
    expect(wrapper.get('[data-testid="profit-trend-kpi-value"]').text()).toBe('$50.0000')
    expect(wrapper.find('[data-testid="profit-trend-kpi-delta"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="profit-trend-bars"]').exists()).toBe(true)

    // Switch to estimated net profit mode -> aria-pressed updates, shows $28.0000 and negative diverging bars
    await wrapper.get('[data-testid="profit-mode-net"]').trigger('click')
    expect(wrapper.get('[data-testid="profit-mode-wallet"]').attributes('aria-pressed')).toBe('false')
    expect(wrapper.get('[data-testid="profit-mode-net"]').attributes('aria-pressed')).toBe('true')
    expect(wrapper.get('[data-testid="profit-trend-kpi-value"]').text()).toBe('$28.0000')
    expect(wrapper.find('[data-testid="profit-trend-bars-diverging"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="profit-bar-negative-2026-12-29"]').exists()).toBe(true)

    // Click earlier day updates interactive breakdown strip and keeps column buttons box-free
    const barBtn = wrapper.get('[data-testid="profit-bar-2026-12-28"]')
    await barBtn.trigger('click')
    expect(barBtn.classes()).toContain('bg-transparent')
    expect(barBtn.classes()).not.toContain('ring-1')
    expect(wrapper.get('[data-testid="profit-breakdown-date"]').text()).toBe('2026-12-28')
    expect(wrapper.get('[data-testid="profit-breakdown-wallet"]').text()).toBe('$10.0000')
    expect(wrapper.get('[data-testid="profit-breakdown-cost"]').text()).toBe('$4.0000')
    expect(wrapper.get('[data-testid="profit-breakdown-net"]').text()).toBe('$6.0000')
  })

  it('Item 1: SubsiteProfitTrendCard shows inline unavailable state when self_operated_upstream_cost_available is false', async () => {
    const wrapper = mount(SubsiteProfitTrendCard, {
      props: {
        period: 'd7',
        stats: {
          total_users: 10,
          active_users: 8,
          today_new_users: 1,
          today_requests: 100,
          today_tokens: 10000,
          today_billed: 20,
          today_spread: 8,
          today_recharge: 30,
          d7_requests: 700,
          d7_billed: 140,
          d7_spread: 50,
          d7_self_operated_upstream_cost: 0,
          d7_estimated_net_profit: 50,
          d7_recharge: 200,
          d30_requests: 2000,
          d30_billed: 400,
          d30_spread: 120,
          d30_recharge: 600,
          self_operated_upstream_cost_available: false,
        },
        dailyTrend: [
          {
            date: '2026-12-29',
            requests: 150,
            tokens: 12000,
            billed_amount: 40,
            spread_amount: 12,
            self_operated_upstream_cost: 0,
            estimated_net_profit: 12,
            recharge_amount: 50,
          },
        ],
      },
      global: { stubs: commonStubs },
    })

    // Wallet view still displays actual wallet credited figure while noting unavailable cost
    expect(wrapper.get('[data-testid="profit-trend-kpi-value"]').text()).toBe('$50.0000')
    expect(wrapper.find('[data-testid="profit-trend-kpi-unavailable"]').exists()).toBe(true)
    expect(wrapper.get('[data-testid="profit-breakdown-cost"]').text()).toBe('—')
    expect(wrapper.get('[data-testid="profit-breakdown-net"]').text()).toBe('—')

    // Net view shows calm unavailable banner and suppresses misleading net KPI/bars
    await wrapper.get('[data-testid="profit-mode-net"]').trigger('click')
    expect(wrapper.get('[data-testid="profit-trend-kpi-value"]').text()).toBe('—')
    expect(wrapper.find('[data-testid="profit-trend-cost-unavailable"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="profit-trend-bars"]').exists()).toBe(false)

    // Quick switch button returns to wallet credited mode
    await wrapper.get('[data-testid="profit-unavailable-switch-wallet"]').trigger('click')
    expect(wrapper.get('[data-testid="profit-mode-wallet"]').attributes('aria-pressed')).toBe('true')
    expect(wrapper.find('[data-testid="profit-trend-bars"]').exists()).toBe(true)
  })

  it('Item 2: SubsiteDisableKeyDialog emits trimmed disable reason on confirm', async () => {
    const wrapper = mount(SubsiteDisableKeyDialog, {
      props: {
        show: true,
        apiKey: {
          id: 401,
          name: 'Prod Key',
          key_prefix: 'demo-key-',
          key_masked: 'demo-key-****1001',
          status: 'active',
          created_at: '2026-12-01T00:00:00Z',
        },
      },
      global: { stubs: commonStubs },
    })

    await wrapper.get('[data-testid="disable-key-reason-input"]').setValue('  Key leaked in public repo  ')
    await wrapper.get('[data-testid="confirm-yes"]').trigger('click')
    expect(wrapper.emitted('confirm')).toEqual([['Key leaked in public repo']])
  })

  it('Items 3 & 5: SubsiteDisplayPreferencesCard reorders platform tabs, toggles smart routing, and saves', async () => {
    apiMock.getDisplayPreferences.mockResolvedValue({
      api_key_platform_order: [],
      channel_status_group_order: [10, 20],
      default_smart_routing_enabled: false,
    })
    apiMock.updateDisplayPreferences.mockResolvedValue({
      api_key_platform_order: ['openai', 'anthropic', 'cn', 'other'],
      channel_status_group_order: [10, 20],
      default_smart_routing_enabled: true,
    })

    const wrapper = mount(SubsiteDisplayPreferencesCard, {
      global: { stubs: commonStubs },
    })
    await flushPromises()

    expect(wrapper.get('[data-testid="channel-status-order-status-badge"]').text()).toContain('2')

    // Move 'openai' up to rank 1
    await wrapper.get('[data-testid="platform-order-up-openai"]').trigger('click')
    expect(wrapper.get('[data-testid="platform-order-rank-openai"]').text()).toBe('1')
    expect(wrapper.get('[data-testid="platform-order-rank-anthropic"]').text()).toBe('2')

    // Toggle smart routing default ON
    await wrapper.get('[data-testid="default-smart-routing-switch"]').trigger('click')
    await flushPromises()

    await wrapper.get('[data-testid="display-preferences-save-btn"]').trigger('click')
    await flushPromises()

    expect(apiMock.updateDisplayPreferences).toHaveBeenCalledWith({
      api_key_platform_order: ['openai', 'anthropic', 'cn', 'other'],
      default_smart_routing_enabled: true,
    })
    expect(showSuccessMock).toHaveBeenCalledWith('subsiteAdmin.displayPreferences.saveSuccess')

    await wrapper.get('[data-testid="open-channel-status-sort-from-settings-btn"]').trigger('click')
    expect(wrapper.emitted('open-channel-status-sort')).toHaveLength(1)
  })

  it('Item 4: SubsiteChannelStatusSortModal pins group to top, saves custom order, and resets to default', async () => {
    apiMock.listGroups.mockResolvedValue({
      items: [
        { group_id: 1, group_name: 'Claude', display_name: 'Claude', platform: 'anthropic', rate_multiplier: 1.5, enabled: true, configured: true, sort_order: 10 },
        { group_id: 2, group_name: 'GPT', display_name: 'GPT', platform: 'openai', rate_multiplier: 1.2, enabled: true, configured: true, sort_order: 20 },
      ],
    })
    apiMock.listSelfOperatedGroups.mockResolvedValue({
      items: [{ id: 8101, name: 'Self DeepSeek', platform: 'deepseek', rate_multiplier: 1.0, status: 'active', sort_order: 30 }],
      total: 1,
      page: 1,
      page_size: 100,
    })
    apiMock.getDisplayPreferences.mockResolvedValue({
      api_key_platform_order: [],
      channel_status_group_order: [2, 1],
      default_smart_routing_enabled: false,
    })
    apiMock.updateDisplayPreferences.mockResolvedValue({
      api_key_platform_order: [],
      channel_status_group_order: [8101, 2, 1],
      default_smart_routing_enabled: false,
    })

    const wrapper = mount(SubsiteChannelStatusSortModal, {
      props: { show: true },
      global: { stubs: commonStubs },
    })
    await flushPromises()

    // Initial order obeys saved [2, 1] then remaining 8101
    expect(wrapper.get('[data-testid="channel-status-sort-rank-2"]').text()).toBe('1')
    expect(wrapper.get('[data-testid="channel-status-sort-rank-1"]').text()).toBe('2')
    expect(wrapper.get('[data-testid="channel-status-sort-rank-8101"]').text()).toBe('3')

    // Pin 8101 to top
    await wrapper.get('[data-testid="channel-status-sort-top-8101"]').trigger('click')
    expect(wrapper.get('[data-testid="channel-status-sort-rank-8101"]').text()).toBe('1')

    await wrapper.get('[data-testid="channel-status-sort-save-btn"]').trigger('click')
    await flushPromises()

    expect(apiMock.updateDisplayPreferences).toHaveBeenCalledWith({
      channel_status_group_order: [8101, 2, 1],
    })
    expect(wrapper.emitted('saved')).toHaveLength(1)
  })

  it('Item 4: SubsiteChannelStatusSortModal blocks Save on preference fetch failure and caps submitted IDs at 200', async () => {
    apiMock.listGroups.mockResolvedValue({
      items: [{ group_id: 1, group_name: 'Claude', display_name: 'Claude', platform: 'anthropic', rate_multiplier: 1.5, enabled: true, configured: true, sort_order: 10 }],
    })
    apiMock.listSelfOperatedGroups.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 100 })
    apiMock.getDisplayPreferences.mockRejectedValueOnce(new Error('Preferences unavailable'))

    const errWrapper = mount(SubsiteChannelStatusSortModal, {
      props: { show: true },
      global: { stubs: commonStubs },
    })
    await flushPromises()

    expect(errWrapper.find('[data-testid="channel-status-sort-error"]').exists()).toBe(true)
    expect(errWrapper.get('[data-testid="channel-status-sort-save-btn"]').attributes('disabled')).toBeDefined()
    errWrapper.unmount()

    // >200 groups shows cap warning and slices payload cleanly to 200 IDs
    const hosted205 = Array.from({ length: 205 }, (_, i) => ({
      group_id: i + 1,
      group_name: `Group ${i + 1}`,
      display_name: `Group ${i + 1}`,
      platform: 'openai',
      rate_multiplier: 1.2,
      enabled: true,
      configured: true,
      sort_order: i,
    }))
    apiMock.listGroups.mockResolvedValue({ items: hosted205 })
    apiMock.getDisplayPreferences.mockResolvedValue({
      api_key_platform_order: [],
      channel_status_group_order: [],
      default_smart_routing_enabled: false,
    })
    apiMock.updateDisplayPreferences.mockResolvedValue({
      api_key_platform_order: [],
      channel_status_group_order: hosted205.slice(0, 200).map((g) => g.group_id),
      default_smart_routing_enabled: false,
    })

    const capWrapper = mount(SubsiteChannelStatusSortModal, {
      props: { show: true },
      global: { stubs: commonStubs },
    })
    await flushPromises()

    expect(capWrapper.find('[data-testid="channel-status-sort-cap-notice"]').exists()).toBe(true)
    await capWrapper.get('[data-testid="channel-status-sort-save-btn"]').trigger('click')
    await flushPromises()
    const savedCall = apiMock.updateDisplayPreferences.mock.calls.at(-1)?.[0] as { channel_status_group_order: number[] }
    expect(savedCall.channel_status_group_order).toHaveLength(200)
    expect(savedCall.channel_status_group_order[0]).toBe(1)
    expect(savedCall.channel_status_group_order[199]).toBe(200)
  })

  it('Item 7: SubsiteDeleteUserDialog verifies exact be-core blocker codes, parses comma-joined metadata.reasons, and deletes eligible zombie user', async () => {
    apiMock.softDeleteUser.mockResolvedValue({ id: 910004, deleted: true })

    const ineligibleWrapper = mount(SubsiteDeleteUserDialog, {
      props: {
        show: true,
        user: {
          id: 910001,
          email: 'paid@example.test',
          username: 'Paid',
          status: 'active',
          balance: 0,
          bonus_balance: 0,
          total_spent: 0,
          total_recharged: 0,
          total_requests: 0,
          allowed_groups: null,
          can_soft_delete: false,
          soft_delete_block_reasons: [
            'non_zero_frozen_balance',
            'has_bonus_wallet',
            'has_recharged',
            'has_commission_records',
          ],
          created_at: '2026-12-01T00:00:00Z',
        },
      },
      global: { stubs: commonStubs },
    })
    expect(ineligibleWrapper.get('[data-testid="confirm-soft-delete-user-btn"]').attributes('disabled')).toBeDefined()
    expect(ineligibleWrapper.get('[data-testid="soft-delete-check-balance"]').html()).toContain('text-error')
    expect(ineligibleWrapper.get('[data-testid="soft-delete-check-bonus"]').html()).toContain('text-error')
    expect(ineligibleWrapper.get('[data-testid="soft-delete-check-recharge"]').html()).toContain('text-error')
    expect(ineligibleWrapper.get('[data-testid="soft-delete-check-usage"]').html()).toContain('text-error')
    ineligibleWrapper.unmount()

    // Comma-joined metadata.reasons from 409 conflict parses cleanly into localized reasons
    apiMock.softDeleteUser.mockRejectedValueOnce({
      response: {
        data: {
          code: 'SUBSITE_USER_NOT_DELETABLE',
          metadata: { reasons: 'non_zero_frozen_balance, has_commission_records' },
        },
      },
    })

    const eligibleWrapper = mount(SubsiteDeleteUserDialog, {
      props: {
        show: true,
        user: {
          id: 910004,
          email: 'zombie@example.test',
          username: 'Zombie',
          status: 'active',
          balance: 0,
          bonus_balance: 0,
          total_spent: 0,
          total_recharged: 0,
          total_requests: 0,
          allowed_groups: null,
          last_login_at: null,
          can_soft_delete: true,
          created_at: '2026-12-20T00:00:00Z',
        },
      },
      global: { stubs: commonStubs },
    })
    expect(eligibleWrapper.get('[data-testid="confirm-soft-delete-user-btn"]').attributes('disabled')).toBeUndefined()
    await eligibleWrapper.get('[data-testid="confirm-soft-delete-user-btn"]').trigger('click')
    await flushPromises()
    expect(eligibleWrapper.get('[data-testid="soft-delete-error-alert"]').text()).toContain(
      'subsiteAdmin.users.softDelete.reasons.non_zero_frozen_balance',
    )
    expect(eligibleWrapper.get('[data-testid="soft-delete-error-alert"]').text()).toContain(
      'subsiteAdmin.users.softDelete.reasons.has_commission_records',
    )

    // Retry succeeds cleanly
    await eligibleWrapper.get('[data-testid="confirm-soft-delete-user-btn"]').trigger('click')
    await flushPromises()
    expect(apiMock.softDeleteUser).toHaveBeenCalledWith(910004)
    expect(eligibleWrapper.emitted('deleted')).toEqual([[910004]])

    // Batch mode filters out ineligible users automatically and deletes eligible accounts sequentially
    apiMock.softDeleteUser.mockReset()
    apiMock.softDeleteUser.mockResolvedValue({ deleted: true })
    const batchWrapper = mount(SubsiteDeleteUserDialog, {
      props: {
        show: true,
        user: null,
        users: [
          {
            id: 910001,
            email: 'paid@example.test',
            username: 'Paid',
            status: 'active',
            balance: 10,
            bonus_balance: 0,
            total_spent: 5,
            total_recharged: 15,
            total_requests: 20,
            allowed_groups: null,
            last_login_at: null,
            can_soft_delete: false,
            soft_delete_block_reasons: ['non_zero_balance'],
            created_at: '2026-12-20T00:00:00Z',
          },
          {
            id: 910005,
            email: 'zombie-a@example.test',
            username: 'ZombieA',
            status: 'active',
            balance: 0,
            bonus_balance: 0,
            total_spent: 0,
            total_recharged: 0,
            total_requests: 0,
            allowed_groups: null,
            last_login_at: null,
            can_soft_delete: true,
            created_at: '2026-12-21T00:00:00Z',
          },
          {
            id: 910006,
            email: 'zombie-b@example.test',
            username: 'ZombieB',
            status: 'active',
            balance: 0,
            bonus_balance: 0,
            total_spent: 0,
            total_recharged: 0,
            total_requests: 0,
            allowed_groups: null,
            last_login_at: null,
            can_soft_delete: true,
            created_at: '2026-12-22T00:00:00Z',
          },
        ],
      },
      global: { stubs: commonStubs },
    })
    expect(batchWrapper.find('[data-testid="soft-delete-batch-skipped-note"]').exists()).toBe(true)
    expect(batchWrapper.find('[data-testid="soft-delete-batch-item-910001"]').exists()).toBe(false)
    expect(batchWrapper.find('[data-testid="soft-delete-batch-item-910005"]').exists()).toBe(true)
    expect(batchWrapper.find('[data-testid="soft-delete-batch-item-910006"]').exists()).toBe(true)
    await batchWrapper.get('[data-testid="confirm-soft-delete-user-btn"]').trigger('click')
    await flushPromises()
    expect(apiMock.softDeleteUser).toHaveBeenCalledTimes(2)
    expect(apiMock.softDeleteUser).toHaveBeenNthCalledWith(1, 910005)
    expect(apiMock.softDeleteUser).toHaveBeenNthCalledWith(2, 910006)
    expect(batchWrapper.emitted('batch-deleted')).toEqual([[[910005, 910006]]])
  })
})
