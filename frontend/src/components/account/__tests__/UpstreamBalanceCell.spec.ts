import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import UpstreamBalanceCell from '../UpstreamBalanceCell.vue'
import UpstreamKindBadge from '../UpstreamKindBadge.vue'
import { formatUpstreamAmount, upstreamBalanceView, upstreamKindOf } from '../upstreamBalance'
import type { Account, UpstreamBalanceSnapshot } from '@/types'

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      locale: { value: 'en' },
      t: (key: string, params?: Record<string, unknown>) =>
        params ? `${key}:${Object.values(params).join(',')}` : key
    })
  }
})

const NOW = Date.parse('2026-11-11T10:00:00Z')
const iso = (offsetMs: number) => new Date(NOW + offsetMs).toISOString()

const makeAccount = (probe?: Record<string, unknown>, type: Account['type'] = 'apikey'): Account => ({
  id: 1,
  name: 'upstream',
  platform: 'openai',
  type,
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
  extra: probe ? { upstream_billing_probe: { status: 'ok', last_attempt_at: iso(0), next_probe_at: iso(30 * 60_000), ...probe } as never } : {}
})

const ok = (data: Record<string, unknown>, source = 'sub2api_usage'): UpstreamBalanceSnapshot => ({
  status: 'ok', source, data, received_at: iso(-10 * 60_000), fresh_until: iso(60 * 60_000), last_attempt_at: iso(-10 * 60_000), http_status: 200
})

// The real HelpTooltip only mounts its body while open; open/close and keyboard focus are checked in a
// real browser. Here the body is rendered inline so its content can be asserted.
const HelpTooltipStub = { template: '<div><slot name="trigger" /><slot /></div>' }

const mountCell = (account: Account) => mount(UpstreamBalanceCell, {
  props: { account, now: NOW },
  global: { stubs: { UIcon: true, HelpTooltip: HelpTooltipStub, UButton: { template: '<button v-bind="$attrs" />' } } }
})

const headline = (account: Account) => mountCell(account).get('[data-testid="upstream-balance-value"]').text()
const details = (account: Account) => mountCell(account).get('[data-testid="upstream-balance-details"]')

describe('upstreamKindOf', () => {
  it.each(['sub2api', 'standard_relay', 'newapi', 'openai_compatible', 'official', 'custom'])('reads %s', kind => {
    expect(upstreamKindOf(makeAccount({ upstream_kind: kind }))).toBe(kind)
  })

  it('reports unknown when the probe has not identified the upstream, or names a kind this build does not know', () => {
    expect(upstreamKindOf(makeAccount())).toBe('unknown')
    expect(upstreamKindOf(makeAccount({ upstream_kind: 'future_kind' }))).toBe('unknown')
  })

  it('has no kind for accounts that are not API keys', () => {
    expect(upstreamKindOf(makeAccount({ upstream_kind: 'sub2api' }, 'oauth'))).toBeNull()
  })
})

describe('UpstreamKindBadge', () => {
  // A renamed icon used to render an empty <svg>: assert the glyph itself is drawn, not
  // just that a badge element exists.
  it.each(['sub2api', 'newapi', 'openai_compatible', 'official', 'custom', 'unknown'] as const)('draws the icon for %s', kind => {
    const wrapper = mount(UpstreamKindBadge, { props: { kind } })
    const icon = wrapper.get('[data-testid="upstream-kind-icon"]')
    expect(icon.findAll('path, circle').length).toBeGreaterThan(0)
  })
  it.each(['sub2api', 'newapi', 'openai_compatible', 'official', 'custom', 'unknown'] as const)('renders a text label for %s', kind => {
    const wrapper = mount(UpstreamKindBadge, { props: { kind } })
    const badge = wrapper.get('[data-testid="upstream-kind-badge"]')
    expect(badge.attributes('data-upstream-kind')).toBe(kind)
    expect(badge.text()).toBe(`admin.accounts.upstreamKind.label.${kind}`)
    expect(badge.attributes('title')).toBe(`admin.accounts.upstreamKind.hint.${kind}`)
  })
  it('uses white-label standard relay label and hint for sub2api when whiteLabel is true', () => {
    const sub2Wrapper = mount(UpstreamKindBadge, { props: { kind: 'sub2api', whiteLabel: true } })
    const sub2Badge = sub2Wrapper.get('[data-testid="upstream-kind-badge"]')
    expect(sub2Badge.text()).toBe('admin.accounts.upstreamBalance.kindStandardRelay')
    expect(sub2Badge.attributes('title')).toBe('admin.accounts.upstreamKind.hint.standardRelay')
    expect(sub2Badge.text()).not.toMatch(/sub2api/i)
    expect(sub2Badge.attributes('title')).not.toMatch(/sub2api/i)

    const newApiWrapper = mount(UpstreamKindBadge, { props: { kind: 'newapi', whiteLabel: true } })
    const newApiBadge = newApiWrapper.get('[data-testid="upstream-kind-badge"]')
    expect(newApiBadge.text()).toBe('admin.accounts.upstreamKind.label.newapi')
    expect(newApiBadge.attributes('title')).toBe('admin.accounts.upstreamKind.hint.newapi')

    const neutralWrapper = mount(UpstreamKindBadge, { props: { kind: 'standard_relay', whiteLabel: true } })
    const neutralBadge = neutralWrapper.get('[data-testid="upstream-kind-badge"]')
    expect(neutralBadge.text()).toBe('admin.accounts.upstreamBalance.kindStandardRelay')
    expect(neutralBadge.attributes('title')).toBe('admin.accounts.upstreamKind.hint.standardRelay')
    expect(neutralWrapper.get('[data-testid="upstream-kind-icon"]').findAll('path, circle').length).toBeGreaterThan(0)
  })
})

describe('formatUpstreamAmount', () => {
  it('always shows two decimals', () => {
    expect(formatUpstreamAmount(5, 'USD', 'en')).toBe('$5.00')
    expect(formatUpstreamAmount(5.1234, 'USD', 'en')).toBe('$5.12')
    expect(formatUpstreamAmount(1234567.89, 'USD', 'en')).toBe('$1,234,567.89')
    expect(formatUpstreamAmount(0, 'USD', 'en')).toBe('$0.00')
  })

  it('does not round a non-empty balance down to zero', () => {
    expect(formatUpstreamAmount(0.0001, 'USD', 'en')).toBe('< $0.01')
  })

  it('keeps the sign of a negative balance and formats known currencies cleanly', () => {
    expect(formatUpstreamAmount(-3.2, 'USD', 'en')).toBe('-$3.20')
    expect(formatUpstreamAmount(12, undefined, 'en')).toBe('12.00')
    expect(formatUpstreamAmount(12, 'CNY', 'en')).toBe('¥12.00')
    expect(formatUpstreamAmount(12, 'RMB', 'en')).toBe('¥12.00')
    expect(formatUpstreamAmount(12, 'EUR', 'en')).toBe('€12.00')
    expect(formatUpstreamAmount(12, 'PTS', 'en')).toBe('12.00 PTS')
  })
})

describe('UpstreamBalanceCell', () => {
  it('shows the key remaining quota as the headline with tabular figures', () => {
    const wrapper = mountCell(makeAccount({ upstream_kind: 'sub2api', balance: ok({ unit: 'USD', remaining: 128.4, quota_limit: 200, quota_used: 71.6 }) }))
    const value = wrapper.get('[data-testid="upstream-balance-value"]')
    expect(value.text()).toBe('$128.40')
    expect(value.classes()).toContain('tabular-nums')
    expect(wrapper.get('[data-testid="upstream-balance-subline"]').text()).toBe('admin.accounts.upstreamBalance.usedPercent:36')
    expect(wrapper.get('[data-testid="upstream-balance-cell"]').attributes('data-balance-state')).toBe('value')
  })

  it('never shows an unlimited key as zero', () => {
    const account = makeAccount({ upstream_kind: 'newapi', balance: ok({ unit: 'USD', unit_assumed: true, unlimited: true, quota_used: 3 }, 'newapi_token_usage') })
    expect(upstreamBalanceView(account, NOW).state).toBe('unlimited')
    const text = headline(account)
    expect(text).toBe('admin.accounts.upstreamBalance.unlimited')
    expect(text).not.toMatch(/0\.00/)
  })

  it('shows the spend and says the balance was not provided when only used is known', () => {
    const account = makeAccount({
      upstream_kind: 'newapi',
      balance: {
        status: 'unsupported',
        data: { is_valid: true, unit: 'USD', quota_used: 53035.92, balance_unavailable: true },
        last_attempt_at: iso(0),
        http_status: 404,
        last_error: 'unsupported'
      }
    })
    const view = upstreamBalanceView(account, NOW)
    expect(view.state).toBe('used_only')
    expect(view.used).toBe(53035.92)
    const wrapper = mountCell(account)
    expect(wrapper.get('[data-testid="upstream-balance-value"]').text()).toBe('admin.accounts.upstreamBalance.notProvided')
    expect(wrapper.get('[data-testid="upstream-balance-subline"]').text()).toBe('admin.accounts.upstreamBalance.usedShort:$53,035.92')
    // The 1e8 sentinel must never reappear as an "unlimited" headline.
    expect(wrapper.text()).not.toContain('admin.accounts.upstreamBalance.unlimited')
    expect(wrapper.get('[data-testid="upstream-balance-note"]').text()).toBe('admin.accounts.upstreamBalance.notProvidedNote')
  })

  it('keeps the account wallet and the key quota as two separate numbers', () => {
    const account = makeAccount({ upstream_kind: 'newapi', balance: ok({ unit: 'USD', unit_assumed: true, remaining: 37.5, wallet_balance: 412.09 }, 'newapi_token_usage') })
    const wrapper = mountCell(account)
    expect(wrapper.get('[data-testid="upstream-balance-value"]').text()).toBe('$37.50')
    expect(wrapper.get('[data-testid="upstream-balance-wallet-state"]').text()).toBe('admin.accounts.upstreamBalance.walletShort:$412.09')
    const detail = wrapper.get('[data-testid="upstream-balance-details"]')
    expect(detail.get('[data-detail="remaining"]').text()).toContain('$37.50')
    expect(detail.get('[data-detail="wallet"]').text()).toContain('$412.09')
    expect(wrapper.find('[data-testid="upstream-balance-wallet-note"]').exists()).toBe(true)
  })

  it('labels a wallet-only balance as the account balance', () => {
    const wrapper = mountCell(makeAccount({ upstream_kind: 'newapi', balance: ok({ unit: 'USD', unit_assumed: true, wallet_balance: 9.87 }, 'newapi_token_usage') }))
    expect(wrapper.get('[data-testid="upstream-balance-value"]').text()).toBe('$9.87')
    expect(wrapper.get('[data-testid="upstream-balance-subline"]').text()).toBe('admin.accounts.upstreamBalance.walletOnlyShort')
  })

  it('explains amounts converted with the default new-api ratio', () => {
    const wrapper = mountCell(makeAccount({ upstream_kind: 'newapi', balance: ok({ unit: 'USD', unit_assumed: true, remaining: 1 }, 'newapi_token_usage') }))
    expect(wrapper.get('[data-testid="upstream-balance-unit-assumed"]').text()).toBe('admin.accounts.upstreamBalance.unitAssumed')
    const plain = mountCell(makeAccount({ upstream_kind: 'sub2api', balance: ok({ unit: 'USD', remaining: 1 }) }))
    expect(plain.find('[data-testid="upstream-balance-unit-assumed"]').exists()).toBe(false)
  })

  it('marks a value past fresh_until as stale with diagnostic guidance and retry action', async () => {
    const account = makeAccount({ upstream_kind: 'sub2api', balance: { ...ok({ unit: 'USD', remaining: 5 }), received_at: iso(-3 * 3_600_000), fresh_until: iso(-60_000) } })
    const view = upstreamBalanceView(account, NOW)
    expect(view.stale).toBe(true)
    expect(view.lastReadFailed).toBe(false)
    expect(view.freshness).toBe('stale')
    const wrapper = mountCell(account)
    expect(wrapper.get('[data-testid="upstream-balance-cell"]').attributes('data-balance-freshness')).toBe('stale')
    expect(wrapper.get('[data-testid="upstream-balance-subline"]').text()).toBe('admin.accounts.upstreamBalance.staleShort:admin.accounts.upstreamBilling.hoursAgo:3')
    expect(wrapper.get('[data-testid="upstream-balance-diagnostic"]').text()).toContain('admin.accounts.upstreamBalance.staleNote')
    await wrapper.get('[data-testid="upstream-balance-popover-probe"]').trigger('click')
    expect(wrapper.emitted('probe')).toHaveLength(1)
  })

  it('keeps the last value when the latest read failed, and shows why with age and retry CTA', async () => {
    const account = makeAccount({
      upstream_kind: 'sub2api',
      status: 'failed',
      balance: { status: 'failed', data: { unit: 'USD', remaining: 5.1234 }, received_at: iso(-3_600_000), fresh_until: iso(3_600_000), last_attempt_at: iso(-60_000), http_status: 502, last_error: 'http_error', source: 'sub2api_usage' }
    })
    const wrapper = mountCell(account)
    expect(wrapper.get('[data-testid="upstream-balance-cell"]').attributes('data-balance-freshness')).toBe('failed_retained')
    expect(wrapper.get('[data-testid="upstream-balance-value"]').text()).toBe('$5.12')
    expect(wrapper.get('[data-testid="upstream-balance-subline"]').text()).toContain('admin.accounts.upstreamBalance.lastReadFailedShort')
    const detail = wrapper.get('[data-testid="upstream-balance-details"]')
    expect(detail.get('[data-detail="reason"]').text()).toContain('admin.accounts.upstreamBalance.failure.http_error')
    expect(detail.get('[data-detail="httpStatus"]').text()).toContain('502')
    expect(detail.get('[data-detail="source"]').text()).toContain('admin.accounts.upstreamBalance.source.sub2api_usage')
    expect(wrapper.get('[data-testid="upstream-balance-diagnostic"]').text()).toContain('admin.accounts.upstreamBalance.keptLastValueNote')
    await wrapper.get('[data-testid="upstream-balance-popover-probe"]').trigger('click')
    expect(wrapper.emitted('probe')).toHaveLength(1)
  })

  it('deduplicates identical Sub2API unrestricted wallet mirror values into a single clean line', () => {
    const legacyMirror = makeAccount({
      upstream_kind: 'sub2api',
      balance: ok({ is_valid: true, mode: 'unrestricted', unit: 'USD', remaining: 4780.34, wallet_balance: 4780.34 })
    })
    const view = upstreamBalanceView(legacyMirror, NOW)
    expect(view.walletSameAsRemaining).toBe(true)
    expect(view.walletBalance).toBeUndefined()
    const wrapper = mountCell(legacyMirror)
    expect(wrapper.get('[data-testid="upstream-balance-value"]').text()).toBe('$4,780.34')
    expect(wrapper.find('[data-testid="upstream-balance-wallet-state"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="upstream-balance-subline"]').exists()).toBe(false)
    expect(wrapper.find('[data-testid="upstream-balance-wallet-note"]').exists()).toBe(false)
    // Popover details show one single wallet row, never duplicating remaining + wallet with identical value.
    const detail = wrapper.get('[data-testid="upstream-balance-details"]')
    expect(detail.find('[data-detail="remaining"]').exists()).toBe(false)
    expect(detail.get('[data-detail="wallet"]').text()).toContain('$4,780.34')
  })

  it('keeps quota breakdown details when a quota_limited key coincidentally equals the account wallet balance', () => {
    const quotaCoincide = makeAccount({
      upstream_kind: 'sub2api',
      balance: ok({
        is_valid: true,
        mode: 'quota_limited',
        balance_scope: 'key_quota',
        unit: 'USD',
        remaining: 50,
        quota_limit: 50,
        quota_used: 0,
        wallet_balance: 50
      })
    })
    const view = upstreamBalanceView(quotaCoincide, NOW)
    expect(view.amountScope).toBe('key')
    expect(view.walletSameAsRemaining).toBe(true)
    expect(view.walletBalance).toBeUndefined()
    const wrapper = mountCell(quotaCoincide)
    // Main table cell stays clean without repeating "$50.00" twice.
    expect(wrapper.get('[data-testid="upstream-balance-value"]').text()).toBe('$50.00')
    expect(wrapper.find('[data-testid="upstream-balance-wallet-state"]').exists()).toBe(false)
    // Popover preserves the full key quota breakdown (remaining / limit / used / usedPercent / wallet).
    const detail = wrapper.get('[data-testid="upstream-balance-details"]')
    expect(detail.get('[data-detail="remaining"]').text()).toContain('$50.00')
    expect(detail.get('[data-detail="limit"]').text()).toContain('$50.00')
    expect(detail.get('[data-detail="used"]').text()).toContain('$0.00')
    expect(detail.get('[data-detail="usedPercent"]').text()).toContain('0%')
    expect(detail.get('[data-detail="wallet"]').text()).toContain('$50.00')
  })

  it('surfaces wallet balance cleanly as single headline when balance_scope is wallet on unlimited keys', () => {
    const account = makeAccount({
      upstream_kind: 'newapi',
      balance: ok({ unit: 'USD', unlimited: true, balance_scope: 'wallet', wallet_balance: 209.88, wallet_status: 'available' }, 'newapi_token_usage')
    })
    const view = upstreamBalanceView(account, NOW)
    expect(view.state).toBe('wallet')
    expect(view.keyUnlimited).toBe(true)
    const wrapper = mountCell(account)
    expect(wrapper.get('[data-testid="upstream-balance-value"]').text()).toBe('$209.88')
    expect(wrapper.find('[data-testid="upstream-balance-wallet-state"]').exists()).toBe(false)
    expect(wrapper.get('[data-testid="upstream-balance-subline"]').text()).toContain('admin.accounts.upstreamBalance.keyUnlimitedWalletShort')
  })

  it('promotes transition ok-with-error snapshots past fresh_until to failed_retained and surfaces failure details', () => {
    const account = makeAccount({
      upstream_kind: 'sub2api',
      balance: {
        status: 'ok',
        source: 'sub2api_usage',
        data: { is_valid: true, mode: 'unrestricted', unit: 'USD', remaining: 4110.88, wallet_balance: 4110.88 },
        received_at: iso(-50 * 3_600_000),
        fresh_until: iso(-48 * 3_600_000),
        last_attempt_at: iso(-5 * 60_000),
        http_status: 502,
        last_error: 'timeout',
        retry_count: 14
      } as UpstreamBalanceSnapshot
    })
    const view = upstreamBalanceView(account, NOW)
    expect(view.freshness).toBe('failed_retained')
    expect(view.lastReadFailed).toBe(true)
    expect(view.retryCount).toBe(14)
    const wrapper = mountCell(account)
    expect(wrapper.get('[data-testid="upstream-balance-value"]').text()).toBe('$4,110.88')
    expect(wrapper.get('[data-testid="upstream-balance-subline"]').text()).toContain('admin.accounts.upstreamBalance.failure.timeout')
    const detail = wrapper.get('[data-testid="upstream-balance-details"]')
    expect(detail.get('[data-detail="lastAttempt"]').exists()).toBe(true)
    expect(detail.get('[data-detail="reason"]').text()).toContain('admin.accounts.upstreamBalance.failure.timeout')
    expect(wrapper.get('[data-testid="upstream-balance-diagnostic"]').text()).toContain('admin.accounts.upstreamBalance.retryCountNote:14')
  })

  it('shows retrying_retained when a fresh ok snapshot hit a transient retry error', () => {
    const account = makeAccount({
      upstream_kind: 'sub2api',
      balance: {
        status: 'ok',
        source: 'sub2api_usage',
        data: { is_valid: true, mode: 'unrestricted', unit: 'CNY', remaining: 845.2, wallet_balance: 845.2 },
        received_at: iso(-10 * 60_000),
        fresh_until: iso(60 * 60_000),
        last_attempt_at: iso(-60_000),
        http_status: 429,
        last_error: 'rate_limited',
        retry_count: 1
      } as UpstreamBalanceSnapshot
    })
    const view = upstreamBalanceView(account, NOW)
    expect(view.freshness).toBe('retrying_retained')
    expect(view.retryingWithError).toBe(true)
    const wrapper = mountCell(account)
    expect(wrapper.get('[data-testid="upstream-balance-value"]').text()).toBe('¥845.20')
    expect(wrapper.get('[data-testid="upstream-balance-subline"]').text()).toContain('admin.accounts.upstreamBalance.retryingShort')
    expect(wrapper.get('[data-testid="upstream-balance-details"]').get('[data-detail="reason"]').text()).toContain('admin.accounts.upstreamBalance.failure.rate_limited')
  })

  it('formats distinct wallet_unit independently and keeps white-label mode free of Sub2API source strings', () => {
    const account = makeAccount({
      upstream_kind: 'sub2api',
      balance: ok({ is_valid: true, unit: 'USD', remaining: 50, wallet_balance: 500, wallet_unit: 'CNY' })
    })
    const wrapper = mount(UpstreamBalanceCell, {
      props: { account, now: NOW, whiteLabel: true },
      global: { stubs: { UIcon: true, HelpTooltip: HelpTooltipStub } }
    })
    expect(wrapper.get('[data-testid="upstream-balance-value"]').text()).toBe('$50.00')
    expect(wrapper.get('[data-testid="upstream-balance-wallet-state"]').text()).toContain('¥500.00')
    expect(wrapper.get('[data-testid="upstream-balance-details"]').get('[data-detail="source"]').text()).toContain('admin.accounts.upstreamBalance.source.standard_usage')
    expect(wrapper.get('[data-testid="upstream-balance-details"]').get('[data-detail="kind"]').text()).toContain('admin.accounts.upstreamBalance.kindStandardRelay')
  })

  it('shows a failure without an earlier value as a failure, not a blank', () => {
    const account = makeAccount({ status: 'failed', balance: { status: 'failed', last_attempt_at: iso(-60_000), last_error: 'request_failed' } })
    expect(headline(account)).toBe('admin.accounts.upstreamBalance.failed')
    expect(details(account).get('[data-detail="reason"]').text()).toContain('admin.accounts.upstreamBalance.failure.request_failed')
  })

  it('distinguishes unsupported, official and not-read', () => {
    expect(headline(makeAccount({ upstream_kind: 'custom', balance: { status: 'unsupported', last_attempt_at: iso(0), http_status: 404, last_error: 'unsupported' } })))
      .toBe('admin.accounts.upstreamBalance.unsupported')
    expect(headline(makeAccount({ upstream_kind: 'official', status: 'unsupported' }))).toBe('admin.accounts.upstreamBalance.official')
    expect(headline(makeAccount())).toBe('admin.accounts.upstreamBalance.notRead')
    expect(headline(makeAccount({ upstream_kind: 'sub2api' }))).toBe('admin.accounts.upstreamBalance.notRead')
  })

  it('renders zero, tiny and negative balances without hiding them', () => {
    expect(headline(makeAccount({ upstream_kind: 'sub2api', balance: ok({ unit: 'USD', remaining: 0 }) }))).toBe('$0.00')
    expect(headline(makeAccount({ upstream_kind: 'sub2api', balance: ok({ unit: 'USD', remaining: 0.0001 }) }))).toBe('< $0.01')
    const negative = mountCell(makeAccount({ upstream_kind: 'sub2api', balance: ok({ unit: 'USD', remaining: -3.2 }) }))
    expect(negative.get('[data-testid="upstream-balance-value"]').text()).toBe('-$3.20')
  })

  it('shows nothing interactive for accounts that are not API keys', () => {
    const wrapper = mountCell(makeAccount(undefined, 'oauth'))
    expect(wrapper.find('[data-testid="upstream-balance-na"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="upstream-balance-trigger"]').exists()).toBe(false)
  })

  it('emits probe from the refresh button', async () => {
    const wrapper = mountCell(makeAccount())
    await wrapper.get('[data-testid="upstream-balance-probe"]').trigger('click')
    expect(wrapper.emitted('probe')).toHaveLength(1)
  })

  it('hides the manual refresh button in readOnly mode while keeping the balance visible', () => {
    const wrapper = mount(UpstreamBalanceCell, {
      props: {
        account: makeAccount({ upstream_kind: 'sub2api', balance: ok({ unit: 'USD', remaining: 42.5 }) }),
        now: NOW,
        readOnly: true
      },
      global: { stubs: { UIcon: true, HelpTooltip: HelpTooltipStub, UButton: { template: '<button v-bind="$attrs" />' } } }
    })
    expect(wrapper.get('[data-testid="upstream-balance-value"]').text()).toBe('$42.50')
    expect(wrapper.find('[data-testid="upstream-balance-probe"]').exists()).toBe(false)
  })

  // The refresh button used to be a plain <button> with no type, so inside any
  // surrounding form it defaulted to type=submit and reloaded the page. It must
  // stay a non-submitting button and swallow the default action.
  it('does not submit a surrounding form or navigate when refresh is clicked', () => {
    const form = document.createElement('form')
    const onSubmit = vi.fn((event: Event) => event.preventDefault())
    form.addEventListener('submit', onSubmit)
    document.body.appendChild(form)
    const wrapper = mount(UpstreamBalanceCell, {
      props: { account: makeAccount(), now: NOW },
      attachTo: form,
      global: { stubs: { UIcon: true, HelpTooltip: HelpTooltipStub, UButton: { template: '<button v-bind="$attrs" />' } } }
    })
    try {
      const button = wrapper.get('[data-testid="upstream-balance-probe"]')
      expect(button.attributes('type')).toBe('button')
      const click = new MouseEvent('click', { bubbles: true, cancelable: true })
      button.element.dispatchEvent(click)
      expect(click.defaultPrevented).toBe(true)
      expect(wrapper.emitted('probe')).toHaveLength(1)
      expect(onSubmit).not.toHaveBeenCalled()
    } finally {
      wrapper.unmount()
      form.remove()
    }
  })
})

