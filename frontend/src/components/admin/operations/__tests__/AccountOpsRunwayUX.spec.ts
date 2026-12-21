import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import AccountOpsRuleList from '../AccountOpsRuleList.vue'
import AccountOpsBatchRuleDialog from '../AccountOpsBatchRuleDialog.vue'
import AccountOpsGlobalSettings from '../AccountOpsGlobalSettings.vue'
import { saveAccountOpsNotificationSettings, saveAccountOpsRulesBatch } from '@/api/admin/accountOps'
import type { AccountOpsConfig, AccountOpsGroup, AccountOpsThresholdAccount } from '@/api/admin/accountOps'

vi.mock('@/api/admin/accountOps', () => ({
  saveAccountOpsRulesBatch: vi.fn(),
  saveAccountOpsRuleGroups: vi.fn(),
  saveAccountOpsNotificationSettings: vi.fn(),
}))
vi.mock('vue-i18n', () => ({
  useI18n: () => ({ t: (key: string, params?: Record<string, unknown>) => params ? `${key}:${JSON.stringify(params)}` : key }),
}))

const baseConfig: AccountOpsConfig = {
  enabled: true,
  recipient: '',
  balance_low: true,
  weekly_quota: true,
  cooldown_minutes: 30,
  eta_enabled: true,
  eta_tiers: [60, 30, 20, 10, 5],
  balance_thresholds: [
    { account_id: 2, enabled: true, threshold: 20, unit: 'USD', repeat_minutes: 60, eta_enabled: true, eta_tiers: [20, 10, 5] },
    { account_id: 3, enabled: true, threshold: 50, unit: 'USD', repeat_minutes: 30, eta_enabled: true, eta_tiers: [60, 30, 20, 10, 5] },
  ],
  quota_thresholds: [],
}

const groups: AccountOpsGroup[] = [
  { id: 'manual-safe', name: 'Safe Pool', default_name: 'Safe Pool', provider: 'openai', site: 'https://safe.test', mode: 'manual', account_ids: [3] },
  { id: 'manual-urgent', name: 'Urgent Pool', default_name: 'Urgent Pool', provider: 'openai', site: 'https://urgent.test', mode: 'manual', account_ids: [1, 2] },
]

const accounts: AccountOpsThresholdAccount[] = [
  { account_id: 1, account_name: 'Peer No Rule', group_id: 'manual-urgent', group_name: 'Urgent Pool', group_mode: 'manual', platform: 'openai', type: 'apikey', balance: 40, unit: 'USD', balance_status: 'ok', received_at: null, usage_windows: [] },
  {
    account_id: 2, account_name: 'Rule Owner', group_id: 'manual-urgent', group_name: 'Urgent Pool', group_mode: 'manual', platform: 'openai', type: 'apikey',
    balance: 24, estimated_balance: 22, unit: 'USD', balance_status: 'ok', received_at: null, usage_windows: [],
    burn_rate_per_min: 2.5, burn_rate_5m: 2.8, burn_rate_15m: 2.4, burn_rate_probe: 2.6,
    eta_minutes: 9, eta_confidence: 'calibrated', eta_unit_factor: 1.05, lowest_tier_notified: 10, upstream_alert_enabled: true,
  },
  {
    account_id: 3, account_name: 'Safe Key', group_id: 'manual-safe', group_name: 'Safe Pool', group_mode: 'manual', platform: 'openai', type: 'apikey',
    balance: 200, estimated_balance: 200, unit: 'USD', balance_status: 'ok', received_at: null, usage_windows: [],
    eta_minutes: 300, eta_confidence: 'gateway_only',
  },
]

beforeEach(() => {
  vi.mocked(saveAccountOpsRulesBatch).mockReset().mockResolvedValue(baseConfig)
  vi.mocked(saveAccountOpsNotificationSettings).mockReset().mockResolvedValue(baseConfig)
})

describe('AccountOps Runway UX', () => {
  it('sorts urgent groups first, filters <=1h ETA, shows dual-alert badge, and opens breakdown popover', async () => {
    const wrapper = mount(AccountOpsRuleList, {
      props: { accounts, groups, config: baseConfig, loading: false, ready: true, error: '' },
      attachTo: document.body,
    })

    const rows = wrapper.findAll('[data-testid^="rule-row-"]')
    expect(rows[0]!.attributes('data-testid')).toBe('rule-row-manual-urgent')
    expect(wrapper.find('[data-testid="dual-alert-badge"]').exists()).toBe(true)

    await wrapper.get('[data-testid="quick-filter-eta_1h"]').trigger('click')
    expect(wrapper.findAll('[data-testid^="rule-row-"]')).toHaveLength(1)

    await wrapper.get('[data-testid="eta-chip-manual-urgent"]').trigger('click')
    await flushPromises()
    expect(document.body.querySelector('[data-testid="eta-breakdown-popover"]')?.textContent).toContain('1.05×')

    wrapper.unmount()
  })

  it('reuses group rule lookup when owner is not accounts[0] and submits repeat/eta overrides', async () => {
    const wrapper = mount(AccountOpsBatchRuleDialog, {
      props: { show: true, accounts: accounts.slice(0, 2), config: baseConfig },
      global: { stubs: { BaseDialog: { template: '<div><slot /><slot name="footer" /></div>' } } },
    })

    // Rule belongs to account_id=2 (NOT accounts[0] which is account_id=1).
    expect((wrapper.get('[data-testid="batch-rule-threshold"]').element as HTMLInputElement).value).toBe('20')
    expect((wrapper.get('[data-testid="batch-rule-repeat-input"]').element as HTMLInputElement).value).toBe('60')

    await wrapper.get('[data-testid="batch-rule-repeat-30"]').trigger('click')
    await wrapper.get('[data-testid="batch-rule-eta-preset-critical"]').trigger('click')
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(saveAccountOpsRulesBatch).toHaveBeenCalledWith([1, 2], {
      metric: 'balance', enabled: true, notify_alert: true, notify_recovery: true,
      threshold: 20, unit: 'USD', repeat_minutes: 30, eta_enabled: true, eta_tiers: [10, 5],
    })
    wrapper.unmount()
  })

  it('shows clamped hint for legacy sub-30m cooldown and saves eta_enabled toggle', async () => {
    const legacyConfig: AccountOpsConfig = { ...baseConfig, cooldown_minutes: 30, cooldown_clamped: true, eta_enabled: true }
    const wrapper = mount(AccountOpsGlobalSettings, {
      props: { config: legacyConfig },
    })

    expect(wrapper.find('[data-testid="global-cooldown-clamped"]').exists()).toBe(true)
    expect((wrapper.get('[data-testid="global-cooldown"]').element as HTMLInputElement).value).toBe('30')

    await wrapper.get('[data-testid="global-eta-enabled"]').trigger('click')
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(saveAccountOpsNotificationSettings).toHaveBeenCalledWith({
      balance_low: true, weekly_quota: true, cooldown_minutes: 30, eta_enabled: false,
    })
    wrapper.unmount()
  })

  it('rejects empty repeat interval instead of coercing to 0', async () => {
    const wrapper = mount(AccountOpsBatchRuleDialog, {
      props: { show: true, accounts: accounts.slice(0, 2), config: baseConfig },
      global: { stubs: { BaseDialog: { template: '<div><slot /><slot name="footer" /></div>' } } },
    })

    await wrapper.get('[data-testid="batch-rule-repeat-input"]').setValue('')
    await wrapper.get('form').trigger('submit')
    await flushPromises()

    expect(saveAccountOpsRulesBatch).not.toHaveBeenCalled()
    expect(wrapper.emitted('error')).toEqual([['accountOps.repeatIntervalInvalid']])
    wrapper.unmount()
  })
})
