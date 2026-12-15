import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import UpstreamBillingRateCell from '../UpstreamBillingRateCell.vue'
import HelpTooltip from '@/components/common/HelpTooltip.vue'
import type { Account } from '@/types'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) =>
        params ? `${key}:${Object.values(params).join(',')}` : key
    })
  }
})

const makeAccount = (overrides: Partial<Account> = {}): Account => ({
  id: 1,
  name: 'upstream',
  platform: 'openai',
  type: 'apikey',
  proxy_id: null,
  concurrency: 1,
  priority: 1,
  status: 'active',
  error_message: null,
  last_used_at: null,
  expires_at: null,
  auto_pause_on_expired: false,
  created_at: '2026-07-13T00:00:00Z',
  updated_at: '2026-07-13T00:00:00Z',
  schedulable: true,
  rate_limited_at: null,
  rate_limit_reset_at: null,
  overload_until: null,
  temp_unschedulable_until: null,
  temp_unschedulable_reason: null,
  session_window_start: null,
  session_window_end: null,
  session_window_status: null,
  ...overrides
})

const billingData = {
  object: 'sub2api.key_billing' as const,
  schema_version: 1 as const,
  billing_scope: 'token' as const,
  group_rate_multiplier: 0.8,
  resolved_rate_multiplier: 0.6,
  peak_rate_enabled: true,
  peak_start: '09:00',
  peak_end: '18:00',
  peak_rate_multiplier: 1.5,
  applied_peak_multiplier: 1.5,
  effective_rate_multiplier: 0.9,
  timezone: 'Asia/Shanghai',
  observed_at: '2026-07-13T00:00:00Z'
}

describe('UpstreamBillingRateCell', () => {
  beforeEach(() => {
    vi.useFakeTimers()
    vi.setSystemTime(new Date('2026-07-13T00:30:00Z'))
  })

  afterEach(() => {
    vi.useRealTimers()
  })

  it('recomputes the current effective rate and keeps the icon-only probe action', async () => {
    const wrapper = mount(UpstreamBillingRateCell, {
      props: {
        account: makeAccount({
          extra: {
            upstream_billing_probe_enabled: true,
            upstream_billing_probe: {
              status: 'ok',
              data: billingData,
              received_at: '2026-07-13T00:00:00Z',
              fresh_until: '2026-07-14T00:00:00Z',
              last_attempt_at: '2026-07-13T00:00:00Z',
              next_probe_at: '2026-07-13T00:30:00Z'
            }
          }
        }),
        now: Date.now()
      }
    })

    expect(wrapper.text()).toContain('0.60x')
    await wrapper.setProps({ now: Date.parse('2026-07-13T01:00:00Z') })
    expect(wrapper.text()).toContain('0.90x')
    await wrapper.setProps({ now: Date.parse('2026-07-13T10:00:00Z') })
    expect(wrapper.text()).toContain('0.60x')
    expect(wrapper.text()).not.toContain('admin.accounts.upstreamBilling.latest')
    expect(wrapper.get('[data-testid="upstream-billing-probe"]').text()).toBe('')
    expect(wrapper.get('[data-testid="upstream-billing-probe"]').attributes('aria-label')).toBe(
      'admin.accounts.upstreamBilling.manualProbe'
    )
  })

  it('retains the last valid rate with explicit stale/failed states once fresh_until expires', async () => {
    const account = makeAccount({
      extra: {
        upstream_billing_probe: {
          status: 'ok',
          data: billingData,
          received_at: '2026-07-12T22:00:00Z',
          fresh_until: '2026-07-12T23:00:00Z',
          last_attempt_at: '2026-07-12T22:00:00Z',
          next_probe_at: '2026-07-12T22:30:00Z'
        }
      }
    })
    const wrapper = mount(UpstreamBillingRateCell, { props: { account, now: Date.now() } })
    expect(wrapper.get('[data-testid="upstream-billing-cell"]').attributes('data-rate-freshness')).toBe('stale')
    expect(wrapper.get('[data-testid="upstream-billing-rate"]').text()).toBe('0.90x')
    expect(wrapper.get('[data-testid="upstream-billing-status"]').text()).toContain('admin.accounts.upstreamBalance.staleShort')

    await wrapper.setProps({
      account: makeAccount({
        extra: {
          upstream_billing_probe: {
            status: 'failed',
            data: billingData,
            received_at: '2026-07-13T00:00:00Z',
            fresh_until: '2026-07-13T01:00:00Z',
            last_attempt_at: '2026-07-13T00:00:00Z',
            next_probe_at: '2026-07-13T01:00:00Z',
            last_error: 'http_error'
          }
        }
      })
    })
    expect(wrapper.get('[data-testid="upstream-billing-cell"]').attributes('data-rate-freshness')).toBe('failed_retained')
    expect(wrapper.text()).toContain('0.60x')
    expect(wrapper.text()).toContain('admin.accounts.upstreamBilling.failed')

    await wrapper.setProps({ now: Date.parse('2026-07-13T01:00:00Z') })
    expect(wrapper.text()).toContain('0.90x')
    expect(wrapper.text()).not.toContain('admin.accounts.upstreamBalance.staleShort')

    await wrapper.setProps({ now: Date.parse('2026-07-13T01:00:00.001Z') })
    expect(wrapper.get('[data-testid="upstream-billing-rate"]').text()).toBe('0.90x')
    expect(wrapper.get('[data-testid="upstream-billing-status"]').text()).toContain('admin.accounts.upstreamBalance.failedAgeShort')

    await wrapper.setProps({
      now: Date.now(),
      account: makeAccount({
        extra: {
          upstream_billing_probe: {
            status: 'failed',
            data: billingData,
            received_at: '2026-07-12T22:00:00Z',
            fresh_until: '2026-07-12T23:00:00Z',
            last_attempt_at: '2026-07-13T00:00:00Z',
            next_probe_at: '2026-07-13T01:00:00Z',
            last_error: 'http_error'
          }
        }
      })
    })
    expect(wrapper.get('[data-testid="upstream-billing-cell"]').attributes('data-rate-freshness')).toBe('failed_retained')
    expect(wrapper.get('[data-testid="upstream-billing-rate"]').text()).toBe('0.90x')
    expect(wrapper.get('[data-testid="upstream-billing-status"]').text()).toContain('admin.accounts.upstreamBalance.failedAgeShort')
  })

  it('shows stale snapshot details, local next probe time, and the account probe state', async () => {
    const wrapper = mount(UpstreamBillingRateCell, {
      attachTo: document.body,
      props: {
        account: makeAccount({
          extra: {
            upstream_billing_probe_enabled: true,
            upstream_billing_probe: {
              status: 'ok',
              data: billingData,
              received_at: '2026-07-12T22:00:00Z',
              fresh_until: '2026-07-12T23:00:00Z',
              last_attempt_at: '2026-07-12T22:00:00Z',
              next_probe_at: '2026-07-13T01:00:00Z'
            }
          }
        }),
        now: Date.now()
      }
    })

    expect(wrapper.getComponent(HelpTooltip).props('widthClass')).toBe('w-80 max-w-[calc(100vw-1.5rem)]')
    expect(wrapper.getComponent(HelpTooltip).props('trigger')).toBe('auto')
    await wrapper.get('[data-testid="upstream-billing-details"]').trigger('mouseenter')
    await flushPromises()

    const tooltips = document.body.querySelectorAll('[role="tooltip"]')
    const tooltip = tooltips[tooltips.length - 1] as HTMLElement
    expect(tooltip.textContent).toContain('admin.accounts.upstreamBilling.lastDetectedRate:0.9')
    expect(tooltip.textContent).toContain('admin.accounts.upstreamBilling.lastDetectedAt:')
    expect(tooltip.textContent).toContain('admin.accounts.upstreamBilling.elapsedSince:admin.accounts.upstreamBilling.hoursAgo:2')
    expect(tooltip.textContent).toContain('admin.accounts.upstreamBilling.nextProbeAt:')
    expect(tooltip.textContent).not.toContain('admin.accounts.upstreamBilling.stale')
    expect(tooltip.querySelector('[data-testid="upstream-billing-probe-state"] span')?.className).toContain('text-success')

    await wrapper.setProps({
      account: makeAccount({
        extra: {
          upstream_billing_probe_enabled: false,
          upstream_billing_probe: {
            status: 'unsupported',
            last_attempt_at: '2026-07-13T00:00:00Z',
            next_probe_at: '2026-07-13T01:00:00Z'
          }
        }
      })
    })
    expect(tooltip.querySelector('[data-testid="upstream-billing-next-probe"]')).toBeNull()
    expect(tooltip.querySelector('[data-testid="upstream-billing-probe-state"] span')?.className).toContain('text-error')
    wrapper.unmount()
  })

  it('stacks the global-off state below the account state and hides it when globally enabled', async () => {
    const wrapper = mount(UpstreamBillingRateCell, {
      attachTo: document.body,
      props: {
        account: makeAccount({
          extra: {
            upstream_billing_probe_enabled: true,
            upstream_billing_probe: {
              status: 'unsupported',
              last_attempt_at: '2026-07-13T00:00:00Z',
              next_probe_at: '2026-07-13T01:00:00Z'
            }
          }
        }),
        globalProbeEnabled: false,
        now: Date.now()
      }
    })

    await wrapper.get('[data-testid="upstream-billing-details"]').trigger('mouseenter')
    await flushPromises()

    const tooltips = document.body.querySelectorAll('[role="tooltip"]')
    const tooltip = tooltips[tooltips.length - 1] as HTMLElement
    const accountState = tooltip.querySelector('[data-testid="upstream-billing-probe-state"]')
    const globalState = tooltip.querySelector('[data-testid="upstream-billing-global-probe-state"]')
    expect(accountState?.querySelector('span')?.className).toContain('text-success')
    expect(globalState?.textContent).toContain('admin.accounts.upstreamBilling.globalProbeState')
    expect(globalState?.querySelector('span')?.className).toContain('text-error')
    expect(tooltip.querySelector('[data-testid="upstream-billing-next-probe"]')).toBeNull()

    await wrapper.setProps({ globalProbeEnabled: true })
    expect(tooltip.querySelector('[data-testid="upstream-billing-global-probe-state"]')).toBeNull()
    expect(tooltip.querySelector('[data-testid="upstream-billing-next-probe"]')).not.toBeNull()

    await wrapper.setProps({
      globalProbeEnabled: false,
      account: makeAccount({
        extra: { upstream_billing_probe_enabled: false }
      })
    })
    expect(accountState?.querySelector('span')?.className).toContain('text-error')
    expect(tooltip.querySelector('[data-testid="upstream-billing-global-probe-state"]')).not.toBeNull()
    expect(tooltip.querySelector('[data-testid="upstream-billing-next-probe"]')).toBeNull()
    wrapper.unmount()
  })

  it('emits manual probe commands only for eligible accounts', async () => {
    const wrapper = mount(UpstreamBillingRateCell, {
      props: { account: makeAccount(), now: Date.now() }
    })
    await wrapper.get('[data-testid="upstream-billing-probe"]').trigger('click')
    expect(wrapper.emitted('probe')).toHaveLength(1)

    // 探测已放宽到全部 API-key 平台：grok API-key 账号同样可探测。
    await wrapper.setProps({ account: makeAccount({ platform: 'grok' }) })
    await wrapper.get('[data-testid="upstream-billing-probe"]').trigger('click')
    expect(wrapper.emitted('probe')).toHaveLength(2)

    await wrapper.setProps({ account: makeAccount({ type: 'oauth' }) })
    expect(wrapper.findAll('button')).toHaveLength(0)
    expect(wrapper.text()).toBe('-')
  })

  it('fails neutral for malformed data and timestamps', async () => {
    const malformedAccount = (
      dataOverrides: Partial<typeof billingData> = {},
      snapshotOverrides: Record<string, unknown> = {}
    ) => makeAccount({
      extra: {
        upstream_billing_probe: {
          status: 'ok',
          data: { ...billingData, ...dataOverrides },
          received_at: '2026-07-13T00:00:00Z',
          fresh_until: '2026-07-13T01:00:00Z',
          last_attempt_at: '2026-07-13T00:00:00Z',
          next_probe_at: '2026-07-13T01:00:00Z',
          ...snapshotOverrides
        }
      }
    })
    const wrapper = mount(UpstreamBillingRateCell, {
      props: {
        account: malformedAccount({
          resolved_rate_multiplier: -1,
          peak_rate_enabled: false,
          effective_rate_multiplier: -1
        }),
        now: Date.now()
      }
    })

    expect(wrapper.get('[data-testid="upstream-billing-rate"]').text()).toBe('-')
    await wrapper.setProps({ account: malformedAccount({ billing_scope: 'request' as 'token' }) })
    expect(wrapper.get('[data-testid="upstream-billing-rate"]').text()).toBe('-')
    await wrapper.setProps({ account: malformedAccount({}, { received_at: 'not-a-time' }) })
    expect(wrapper.get('[data-testid="upstream-billing-rate"]').text()).toBe('admin.accounts.upstreamBilling.stale')
    await wrapper.setProps({ account: malformedAccount({}, { received_at: '2026-07-13T00:31:00Z' }) })
    expect(wrapper.get('[data-testid="upstream-billing-rate"]').text()).toBe('0.60x')
    await wrapper.setProps({ account: malformedAccount({}, { received_at: '2026-07-13T00:36:00Z' }) })
    expect(wrapper.get('[data-testid="upstream-billing-rate"]').text()).toBe('admin.accounts.upstreamBilling.stale')
    await wrapper.setProps({ account: malformedAccount({}, { fresh_until: '2026-07-12T23:59:00Z' }) })
    expect(wrapper.get('[data-testid="upstream-billing-rate"]').text()).toBe('admin.accounts.upstreamBilling.stale')

    await wrapper.setProps({
      account: makeAccount({
        extra: {
          upstream_billing_probe: {
            status: 'failed',
            last_attempt_at: '2026-07-13T00:00:00Z',
            next_probe_at: '2026-07-13T01:00:00Z',
            last_error: 'network_error'
          }
        }
      })
    })
    expect(wrapper.get('[data-testid="upstream-billing-rate"]').text()).toBe('admin.accounts.upstreamBilling.failed')
    expect(wrapper.text()).toContain('admin.accounts.upstreamBilling.failed')
    expect(wrapper.text()).not.toContain('admin.accounts.upstreamBilling.stale')
  })

  it('uses unsupported as the primary tooltip trigger without a dash', () => {
    const wrapper = mount(UpstreamBillingRateCell, {
      props: {
        account: makeAccount({
          extra: {
            upstream_billing_probe: {
              status: 'unsupported',
              last_attempt_at: '2026-07-13T00:00:00Z',
              next_probe_at: '2026-07-13T00:30:00Z',
              last_error: 'unsupported'
            }
          }
        }),
        now: Date.now()
      }
    })

    expect(wrapper.get('[data-testid="upstream-billing-rate"]').text()).toBe(
      'admin.accounts.upstreamBilling.unsupported'
    )
    expect(wrapper.text()).not.toContain('-admin.accounts.upstreamBilling.unsupported')
  })

  describe('with rate sync on', () => {
    const synced = (sync: boolean) => makeAccount({
      rate_multiplier: 0.6,
      extra: {
        upstream_billing_rate_sync_enabled: sync,
        upstream_billing_probe_enabled: true,
        upstream_billing_probe: {
          status: 'ok',
          data: billingData,
          received_at: '2026-07-13T00:00:00Z',
          fresh_until: '2026-07-14T00:00:00Z',
          last_attempt_at: '2026-07-13T00:00:00Z',
          next_probe_at: '2026-07-13T00:30:00Z'
        }
      }
    })

    it('repeats the number off peak instead of labelling it', () => {
      const wrapper = mount(UpstreamBillingRateCell, { props: { account: synced(true), now: Date.now() } })
      expect(wrapper.get('[data-testid="upstream-billing-rate"]').text()).toBe('0.60x')
      expect(wrapper.text()).not.toContain('sameAsAccount')
      expect(wrapper.find('[data-testid="upstream-billing-probe"]').exists()).toBe(true)
    })

    it('shows the number again once peak pricing makes it differ from the account rate', () => {
      const wrapper = mount(UpstreamBillingRateCell, { props: { account: synced(true), now: Date.parse('2026-07-13T01:00:00Z') } })
      expect(wrapper.get('[data-testid="upstream-billing-rate"]').text()).toBe('0.90x')
    })

    it('keeps the number when the account rate is not synced from upstream', () => {
      const wrapper = mount(UpstreamBillingRateCell, { props: { account: synced(false), now: Date.now() } })
      expect(wrapper.get('[data-testid="upstream-billing-rate"]').text()).toBe('0.60x')
    })
  })

  describe('rate drift, model time pricing, and popover actions', () => {
    it('flags upside inverted-margin risk and exposes adjust-rate + per-model pricing in popover', async () => {
      const account = makeAccount({
        rate_multiplier: 0.15,
        extra: {
          upstream_billing_probe_enabled: true,
          upstream_billing_probe: {
            status: 'ok',
            data: {
              ...billingData,
              peak_rate_enabled: false,
              group_rate_multiplier: 0.25,
              resolved_rate_multiplier: 0.25,
              effective_rate_multiplier: 0.25,
              model_time_pricing: {
                'gpt-5': { timezone: 'Asia/Shanghai', periods: [{ start_time: '09:00', end_time: '23:00', multiplier: 1.2 }] }
              }
            } as never,
            received_at: '2026-07-13T00:00:00Z',
            fresh_until: '2026-07-14T00:00:00Z',
            last_attempt_at: '2026-07-13T00:00:00Z',
            next_probe_at: '2026-07-13T00:30:00Z'
          }
        }
      })
      const wrapper = mount(UpstreamBillingRateCell, {
        attachTo: document.body,
        props: { account, now: Date.now(), canEditAccount: true }
      })
      expect(wrapper.get('[data-testid="upstream-billing-cell"]').attributes('data-rate-drift')).toBe('higher_risk')
      expect(wrapper.get('[data-testid="upstream-billing-drift"]').text()).toContain('admin.accounts.upstreamBilling.driftHigherShort:67')

      await wrapper.get('[data-testid="upstream-billing-details"]').trigger('mouseenter')
      await flushPromises()
      const tooltips = document.body.querySelectorAll('[role="tooltip"]')
      const tooltip = tooltips[tooltips.length - 1] as HTMLElement
      expect(tooltip.querySelector('[data-testid="upstream-billing-drift-card"]')?.textContent).toContain('admin.accounts.upstreamBilling.driftLossRisk')
      expect(tooltip.querySelector('[data-testid="upstream-billing-model-pricing"]')?.textContent).toContain('gpt-5')

      tooltip.querySelector<HTMLButtonElement>('[data-testid="upstream-billing-popover-edit"]')?.click()
      expect(wrapper.emitted('edit-account')).toHaveLength(1)
      tooltip.querySelector<HTMLButtonElement>('[data-testid="upstream-billing-popover-probe"]')?.click()
      expect(wrapper.emitted('probe')).toHaveLength(1)
      wrapper.unmount()
    })

    it('surfaces downward drift calmly and uses snapshot error_code for failure diagnostics', async () => {
      const lowerAccount = makeAccount({
        rate_multiplier: 0.2,
        extra: {
          upstream_billing_probe: {
            status: 'ok',
            data: { ...billingData, peak_rate_enabled: false, resolved_rate_multiplier: 0.13, effective_rate_multiplier: 0.13 },
            received_at: '2026-07-13T00:00:00Z',
            fresh_until: '2026-07-14T00:00:00Z',
            last_attempt_at: '2026-07-13T00:00:00Z',
            next_probe_at: '2026-07-13T00:30:00Z'
          }
        }
      })
      const lowerWrapper = mount(UpstreamBillingRateCell, { props: { account: lowerAccount, now: Date.now() } })
      expect(lowerWrapper.get('[data-testid="upstream-billing-cell"]').attributes('data-rate-drift')).toBe('lower_drift')
      expect(lowerWrapper.get('[data-testid="upstream-billing-drift"]').text()).toContain('admin.accounts.upstreamBilling.driftLowerShort:35')
      lowerWrapper.unmount()

      const failedAccount = makeAccount({
        extra: {
          upstream_billing_probe: {
            status: 'failed',
            last_attempt_at: '2026-07-13T00:00:00Z',
            next_probe_at: '2026-07-13T00:30:00Z',
            http_status: 504,
            error_code: 'timeout',
            last_error: 'http_error'
          } as never
        }
      })
      const failWrapper = mount(UpstreamBillingRateCell, {
        attachTo: document.body,
        props: { account: failedAccount, now: Date.now() }
      })
      await failWrapper.get('[data-testid="upstream-billing-details"]').trigger('mouseenter')
      await flushPromises()
      const tooltips = document.body.querySelectorAll('[role="tooltip"]')
      const tooltip = tooltips[tooltips.length - 1] as HTMLElement
      expect(tooltip.querySelector('[data-testid="upstream-billing-diagnostic"]')?.textContent).toContain('admin.accounts.upstreamBalance.failure.timeout')
      failWrapper.unmount()
    })
  })
})
