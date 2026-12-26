import { mount } from '@vue/test-utils'
import { describe, expect, it, vi } from 'vitest'
import SubsiteOverviewSelfOperatedCard from '../SubsiteOverviewSelfOperatedCard.vue'
import type { SubsiteSelfOperatedOverviewSummary } from '@/api/subsiteAdmin'

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) =>
        params ? `${key}:${JSON.stringify(params)}` : key,
      te: () => true,
      locale: { value: 'zh' },
    }),
  }
})

const stubs = {
  UIcon: { props: ['name'], template: '<i />' },
  UBadge: { props: ['color', 'variant', 'size'], template: '<span class="u-badge"><slot /></span>' },
  UButton: {
    props: ['label', 'color', 'variant', 'size', 'icon', 'trailingIcon'],
    emits: ['click'],
    template: '<button type="button" @click="$emit(\'click\')">{{ label }}<slot /></button>',
  },
}

const sampleSummary: SubsiteSelfOperatedOverviewSummary = {
  total_groups: 2,
  active_groups: 2,
  total_accounts: 5,
  anomalous_accounts: 3,
  groups: [
    {
      id: 101,
      name: '自营 Claude 专线',
      platform: 'anthropic',
      status: 'active',
      total_accounts: 3,
      active_accounts: 1,
      anomalous_accounts: 2,
      anomalies: [
        {
          id: 501,
          name: 'Claude-Rate-Jump',
          platform: 'anthropic',
          upstream_host: 'api.vendor-a.example',
          anomaly_type: 'rate_guard_paused',
          reason: '上游倍率调整超限',
          status_filter: 'rate_guard_paused',
        },
        {
          id: 502,
          name: 'Claude-Probe-Fail',
          platform: 'anthropic',
          upstream_host: 'api.vendor-b.example',
          anomaly_type: 'rate_probe_failed',
          reason: '无法获取上游倍率',
          status_filter: 'rate_probe_failed',
        },
      ],
    },
    {
      id: 102,
      name: '自营 OpenAI 专线',
      platform: 'openai',
      status: 'active',
      total_accounts: 1,
      active_accounts: 1,
      anomalous_accounts: 0,
      anomalies: [],
    },
  ],
  ungrouped_anomalies: [
    {
      id: 509,
      name: 'Ungrouped-Low-Bal',
      platform: 'openai',
      anomaly_type: 'balance_paused',
      reason: '余额不足暂停',
      status_filter: 'balance_paused',
    },
  ],
  upstream_balance: {
    total_accounts: 5,
    with_balance: 3,
    healthy: 1,
    alerting: 1,
    paused: 1,
    probe_failed: 1,
    currencies: [
      { currency: 'USD', total: 120.5, accounts: 2 },
      { currency: 'CNY', total: 350, accounts: 1 },
    ],
    upstreams: [
      { upstream_host: 'api.vendor-a.example', currency: 'USD', total: 120.5, accounts: 2 },
      { upstream_host: 'api.vendor-b.example', currency: 'CNY', total: 350, accounts: 1 },
      { upstream_host: '', currency: 'USD', total: 0, accounts: 1 },
    ],
    low_balance_accounts: [
      {
        id: 509,
        name: 'Ungrouped-Low-Bal',
        platform: 'openai',
        upstream_host: 'api.lowbal.example',
        balance: 0.4,
        currency: 'USD',
        status: 'paused',
        status_filter: 'balance_paused',
      },
    ],
  },
}

describe('SubsiteOverviewSelfOperatedCard (#1236 & #1237)', () => {
  it('renders currency-split upstream balances without mixing currencies and emits direct jump presets', async () => {
    const wrapper = mount(SubsiteOverviewSelfOperatedCard, {
      props: { summary: sampleSummary },
      global: { stubs },
    })

    const currenciesEl = wrapper.get('[data-testid="subsite-overview-balance-currencies"]')
    expect(currenciesEl.text()).toContain('$120.50')
    expect(currenciesEl.text()).toContain('¥350.00')

    // #1237 direct jump to upstream balance accounts
    await wrapper.get('[data-testid="subsite-overview-jump-upstream-balance"]').trigger('click')
    expect(wrapper.emitted('inspect-accounts')?.[0]).toEqual([{ has_upstream_balance: true }])

    // Low-balance account click jumps directly to that account with paused status filter
    await wrapper.get('[data-testid="subsite-overview-low-balance-account-509"]').trigger('click')
    expect(wrapper.emitted('inspect-accounts')?.[1]).toEqual([
      { search: '509', status: 'balance_paused' },
    ])

    // Probe failed badge click jumps directly to rate_probe_failed filter
    await wrapper.get('[data-testid="subsite-overview-probe-failed-btn"]').trigger('click')
    expect(wrapper.emitted('inspect-accounts')?.[2]).toEqual([{ status: 'rate_probe_failed' }])

    // Per-upstream balances are rendered per currency and deep-link to that upstream's accounts
    const upstreamsEl = wrapper.get('[data-testid="subsite-overview-balance-upstreams"]')
    expect(upstreamsEl.text()).toContain('api.vendor-a.example')
    expect(upstreamsEl.text()).toContain('$120.50')
    expect(upstreamsEl.text()).toContain('api.vendor-b.example')
    expect(upstreamsEl.text()).toContain('¥350.00')
    await wrapper.get('[data-testid="subsite-overview-upstream-balance-api.vendor-a.example|USD"]').trigger('click')
    expect(wrapper.emitted('inspect-accounts')?.[3]).toEqual([
      { upstream_host: 'api.vendor-a.example', has_upstream_balance: true },
    ])
    await wrapper.get('[data-testid="subsite-overview-upstream-balance-__default__|USD"]').trigger('click')
    expect(wrapper.emitted('inspect-accounts')?.[4]).toEqual([
      { upstream_host: '__default__', has_upstream_balance: true },
    ])

    wrapper.unmount()
  })

  it('renders self-operated groups, per-group anomalies, ungrouped anomalies, and deep-links directly to filtered inspection', async () => {
    const wrapper = mount(SubsiteOverviewSelfOperatedCard, {
      props: { summary: sampleSummary },
      global: { stubs },
    })

    expect(wrapper.get('[data-testid="subsite-overview-group-101"]').text()).toContain('自营 Claude 专线')
    expect(wrapper.get('[data-testid="subsite-overview-group-101"]').text()).toContain('Claude-Rate-Jump')
    expect(wrapper.get('[data-testid="subsite-overview-group-101"]').text()).toContain('Claude-Probe-Fail')
    expect(wrapper.get('[data-testid="subsite-overview-ungrouped-anomalies"]').text()).toContain('Ungrouped-Low-Bal')

    // Click specific anomalous account -> jumps with group + status_filter + search=id
    await wrapper.get('[data-testid="subsite-overview-inspect-account-502"]').trigger('click')
    expect(wrapper.emitted('inspect-accounts')?.[0]).toEqual([
      { group: '101', status: 'rate_probe_failed', search: '502' },
    ])

    // Click group anomaly summary button -> jumps with group + anomalous status
    await wrapper.get('[data-testid="subsite-overview-group-anomalies-btn-101"]').trigger('click')
    expect(wrapper.emitted('inspect-accounts')?.[1]).toEqual([
      { group: '101', status: 'anomalous' },
    ])

    // Click manage groups
    await wrapper.get('[data-testid="subsite-overview-manage-groups"]').trigger('click')
    expect(wrapper.emitted('manage-groups')).toHaveLength(1)

    wrapper.unmount()
  })

  it('consumes exact backend Go JSON wire payload without undefined labels or broken jumps (contract test)', async () => {
    // Verbatim wire payload matching json.Marshal(service.SubsiteSelfOperatedOverviewSummary)
    const rawBackendJson = JSON.stringify({
      total_groups: 2,
      active_groups: 2,
      total_accounts: 5,
      active_accounts: 3,
      anomalous_accounts: 4,
      groups: [
        {
          id: 10,
          name: 'Claude Pro Self',
          platform: 'anthropic',
          status: 'active',
          funding_mode: 'balance_only',
          total_accounts: 2,
          active_accounts: 0,
          anomalous_accounts: 2,
          anomalies: [
            {
              id: 101,
              name: 'upstream-rate-spike',
              platform: 'anthropic',
              upstream_host: 'api.partner-a.test',
              status: 'active',
              anomaly_type: 'rate_guard_paused',
              anomaly_types: ['rate_guard_paused'],
              status_filter: 'rate_guard_paused',
              reason: '1.8x > 1.2x',
            },
            {
              id: 102,
              name: 'upstream-probe-err',
              platform: 'anthropic',
              status: 'active',
              anomaly_type: 'rate_probe_failed',
              anomaly_types: ['rate_probe_failed'],
              status_filter: 'rate_probe_failed',
              reason: 'upstream error',
            },
          ],
        },
        {
          id: 11,
          name: 'OpenAI Bonus',
          platform: 'openai',
          status: 'active',
          funding_mode: 'bonus_only',
          total_accounts: 2,
          active_accounts: 2,
          anomalous_accounts: 1,
          anomalies: [
            {
              id: 103,
              name: 'openai-cny-alert',
              platform: 'openai',
              status: 'active',
              anomaly_type: 'balance_alerting',
              anomaly_types: ['balance_alerting'],
              status_filter: 'balance_alerting',
              reason: '200.00',
            },
          ],
        },
      ],
      ungrouped_anomalies: [
        {
          id: 105,
          name: 'ungrouped-paused',
          platform: 'openai',
          status: 'active',
          anomaly_type: 'rate_sync_anomaly',
          anomaly_types: ['rate_sync_anomaly', 'balance_paused', 'expired'],
          status_filter: 'rate_sync_anomaly',
          reason: 'spike_too_high (4.5x)',
        },
      ],
      ungrouped_anomaly_count: 1,
      upstream_balance: {
        total_accounts: 5,
        with_balance: 4,
        healthy: 3,
        alerting: 1,
        paused: 1,
        probe_failed: 1,
        stale: 1,
        currencies: [
          { currency: 'CNY', total: 200, accounts: 1 },
          { currency: 'USD', total: 101.5, accounts: 3 },
        ],
        upstreams: [
          { upstream_host: 'api.partner-a.test', currency: 'USD', total: 101.5, accounts: 2 },
          { upstream_host: 'api.partner-b.test', currency: 'CNY', total: 200, accounts: 1 },
          { upstream_host: '', currency: 'USD', total: 0, accounts: 1 },
        ],
        low_balance_accounts: [
          {
            id: 105,
            name: 'ungrouped-paused',
            platform: 'openai',
            balance: 1.5,
            currency: 'USD',
            status: 'paused',
            status_filter: 'balance_paused',
          },
          {
            id: 102,
            name: 'upstream-probe-err',
            platform: 'anthropic',
            status: 'failed',
            status_filter: 'rate_probe_failed',
          },
        ],
      },
    })

    const parsed = JSON.parse(rawBackendJson) as SubsiteSelfOperatedOverviewSummary
    const wrapper = mount(SubsiteOverviewSelfOperatedCard, {
      props: { summary: parsed },
      global: { stubs },
    })

    // Zero "undefined" anywhere in rendered text
    expect(wrapper.text()).not.toContain('undefined')
    expect(wrapper.get('[data-testid="subsite-overview-balance-currencies"]').text()).toContain('¥200.00')
    expect(wrapper.get('[data-testid="subsite-overview-balance-currencies"]').text()).toContain('$101.50')
    expect(wrapper.get('[data-testid="subsite-overview-group-10"]').text()).toContain('{"active":0,"total":2}')
    expect(wrapper.get('[data-testid="subsite-overview-group-10"]').text()).toContain('upstream-rate-spike')
    expect(wrapper.get('[data-testid="subsite-overview-group-10"]').text()).toContain('api.partner-a.test')
    expect(wrapper.get('[data-testid="subsite-overview-probe-failed-btn"]').exists()).toBe(true)

    // Clicking probe-failed entry in low-balance list emits exact rate_probe_failed filter
    await wrapper.get('[data-testid="subsite-overview-low-balance-account-102"]').trigger('click')
    expect(wrapper.emitted('inspect-accounts')?.[0]).toEqual([
      { search: '102', status: 'rate_probe_failed' },
    ])

    // Clicking group anomaly item emits exact group + status_filter + search=id
    await wrapper.get('[data-testid="subsite-overview-inspect-account-101"]').trigger('click')
    expect(wrapper.emitted('inspect-accounts')?.[1]).toEqual([
      { group: '10', status: 'rate_guard_paused', search: '101' },
    ])

    wrapper.unmount()
  })
})
