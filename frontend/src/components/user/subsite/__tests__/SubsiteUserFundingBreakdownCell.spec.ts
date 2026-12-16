import { flushPromises, mount } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import { bodyFind, bodyGet } from '@/components/common/__tests__/overlay-helpers'
import SubsiteUserFundingBreakdownCell from '@/components/user/subsite/SubsiteUserFundingBreakdownCell.vue'
import type { SubsiteDownstreamUser } from '@/api/subsiteAdmin'

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) => {
      if (params && 'amount' in params) return `${key}:${params.amount}`
      if (params && 'email' in params) return `${key}:${params.email}`
      return key
    },
  }),
}))

function makeUser(overrides: Partial<SubsiteDownstreamUser> = {}): SubsiteDownstreamUser {
  return {
    id: 101,
    email: 'alice@sub.test',
    username: 'Alice',
    status: 'active',
    balance: 45,
    bonus_balance: 0,
    owner_net_funded: 55,
    max_refundable_clawback: 35,
    max_balance_clawback: 35,
    total_spent: 90,
    total_recharged: 100,
    funding_breakdown: {
      owner_transfer_in: 50,
      owner_redeem_in: 20,
      owner_clawback_out: 15,
      owner_net_funded: 55,
      user_recharged: 80,
      total_funded: 150,
    },
    allowed_groups: null,
    created_at: '2026-12-09T00:00:00Z',
    ...overrides,
  }
}

const mountedWrappers: Array<ReturnType<typeof mount>> = []

function mountCell(user: SubsiteDownstreamUser, variant: 'table' | 'mobile' = 'table') {
  const wrapper = mount(SubsiteUserFundingBreakdownCell, {
    attachTo: document.body,
    props: { user, variant },
  })
  mountedWrappers.push(wrapper)
  return wrapper
}

afterEach(() => {
  while (mountedWrappers.length > 0) {
    mountedWrappers.pop()?.unmount()
  }
})

describe('SubsiteUserFundingBreakdownCell', () => {
  it('renders total funded, compact inline hints, and full popover breakdown on click for a mixed user', async () => {
    const wrapper = mountCell(makeUser())

    expect(wrapper.get('[data-testid="user-total-funded-101"]').text()).toBe('$150.00')
    // Shows top 2 inline hints + overflow badge (+2 for redeem + clawback)
    const hints = wrapper.get('[data-testid="user-funding-hints-101"]').text()
    expect(hints).toContain('subsiteAdmin.users.funding.shortTransfer $50.00')
    expect(hints).toContain('subsiteAdmin.users.funding.shortRecharged $80.00')
    expect(hints).toContain('+2')

    // Popover closed initially
    expect(bodyFind('[data-testid="user-funding-popover-101"]')).toBeNull()

    // Click opens real teleported UPopover with all breakdown fields reconciled cleanly
    await wrapper.get('[data-testid="user-funding-trigger-101"]').trigger('click')
    await flushPromises()
    expect(bodyFind('[data-testid="user-funding-popover-101"]')).not.toBeNull()
    expect(bodyGet('[data-testid="user-funding-transfer-101"]').text()).toBe('$50.00')
    expect(bodyGet('[data-testid="user-funding-recharged-101"]').text()).toBe('$80.00')
    expect(bodyGet('[data-testid="user-funding-redeem-101"]').text()).toBe('$20.00')
    expect(bodyGet('[data-testid="user-funding-clawback-101"]').text()).toBe('-$15.00')
    expect(bodyGet('[data-testid="user-funding-total-101"]').text()).toBe('$150.00')
    expect(bodyGet('[data-testid="user-funding-balance-101"]').text()).toBe('$45.00')
    expect(bodyGet('[data-testid="user-funding-spent-101"]').text()).toBe('$90.00')
    expect(bodyGet('[data-testid="user-funding-refundable-101"]').text()).toBe('$35.00')
    // Shows owner_net_funded sub-hint when owner_net_funded (55) > max_refundable_clawback (35)
    expect(bodyGet('[data-testid="user-funding-net-hint-101"]').text()).toContain('$55.00')
    expect(bodyFind('[data-testid="user-funding-bonus-row-101"]')).toBeNull()

    // Clicking close button closes popover and restores focus to trigger button
    const triggerEl = wrapper.get('[data-testid="user-funding-trigger-101"]').element as HTMLButtonElement
    expect(triggerEl.getAttribute('aria-haspopup')).toBe('dialog')
    expect(triggerEl.getAttribute('aria-expanded')).toBe('true')
    await bodyGet('[data-testid="user-funding-close-101"]').trigger('click')
    await flushPromises()
    expect(bodyFind('[data-testid="user-funding-popover-101"]')).toBeNull()
    expect(triggerEl.getAttribute('aria-expanded')).toBe('false')
    expect(document.activeElement).toBe(triggerEl)
  })

  it('registers the funding button as trigger and restores focus on Escape', async () => {
    const wrapper = mountCell(makeUser({ id: 105 }))
    const trigger = wrapper.get('[data-testid="user-funding-trigger-105"]')
    const triggerEl = trigger.element as HTMLButtonElement
    triggerEl.focus()

    // Click opens popover once (no double toggle)
    await trigger.trigger('click')
    await flushPromises()
    expect(bodyFind('[data-testid="user-funding-popover-105"]')).not.toBeNull()
    expect(triggerEl.getAttribute('aria-expanded')).toBe('true')

    // Pressing Escape dismisses popover and returns focus to the trigger button
    document.dispatchEvent(new KeyboardEvent('keydown', { key: 'Escape', bubbles: true }))
    await flushPromises()
    expect(bodyFind('[data-testid="user-funding-popover-105"]')).toBeNull()
    expect(triggerEl.getAttribute('aria-expanded')).toBe('false')
    expect(document.activeElement).toBe(triggerEl)

    // Hover opens, mouse click pins open instead of closing, and a second click closes
    vi.useFakeTimers()
    try {
      await trigger.trigger('pointerenter', { pointerType: 'mouse' })
      vi.advanceTimersByTime(150)
      await flushPromises()
      expect(bodyFind('[data-testid="user-funding-popover-105"]')).not.toBeNull()

      await trigger.trigger('pointerdown', { pointerType: 'mouse' })
      await trigger.trigger('click')
      await flushPromises()
      expect(bodyFind('[data-testid="user-funding-popover-105"]')).not.toBeNull()

      await trigger.trigger('pointerleave', { pointerType: 'mouse' })
      vi.advanceTimersByTime(200)
      await flushPromises()
      expect(bodyFind('[data-testid="user-funding-popover-105"]')).not.toBeNull()

      await trigger.trigger('click')
      await flushPromises()
      expect(bodyFind('[data-testid="user-funding-popover-105"]')).toBeNull()
    } finally {
      vi.useRealTimers()
    }
  })

  it('does not steal or shift keyboard focus away from an active search input during hover-only previews', async () => {
    const searchInput = document.createElement('input')
    searchInput.type = 'text'
    document.body.appendChild(searchInput)
    searchInput.focus()
    expect(document.activeElement).toBe(searchInput)

    const wrapper = mountCell(makeUser({ id: 106 }))
    const trigger = wrapper.get('[data-testid="user-funding-trigger-106"]')

    vi.useFakeTimers()
    try {
      await trigger.trigger('pointerenter', { pointerType: 'mouse' })
      vi.advanceTimersByTime(150)
      await flushPromises()
      expect(bodyFind('[data-testid="user-funding-popover-106"]')).not.toBeNull()
      expect(document.activeElement).toBe(searchInput)

      await trigger.trigger('pointerleave', { pointerType: 'mouse' })
      vi.advanceTimersByTime(200)
      await flushPromises()
      expect(bodyFind('[data-testid="user-funding-popover-106"]')).toBeNull()
      expect(document.activeElement).toBe(searchInput)
    } finally {
      vi.useRealTimers()
      searchInput.remove()
    }
  })

  it('hides clawback row when owner_clawback_out is zero and displays bonus row when bonus_balance > 0', async () => {
    const wrapper = mountCell(
      makeUser({
        id: 102,
        balance: 35,
        bonus_balance: 12.5,
        owner_net_funded: 35,
        max_refundable_clawback: 35,
        total_spent: 15,
        total_recharged: 0,
        funding_breakdown: {
          owner_transfer_in: 50,
          owner_redeem_in: 0,
          owner_clawback_out: 0,
          owner_net_funded: 35,
          user_recharged: 0,
          total_funded: 50,
        },
      }),
    )

    await wrapper.get('[data-testid="user-funding-trigger-102"]').trigger('click')
    await flushPromises()
    expect(bodyFind('[data-testid="user-funding-clawback-row-102"]')).toBeNull()
    expect(bodyFind('[data-testid="user-funding-net-hint-102"]')).toBeNull()
    expect(bodyGet('[data-testid="user-funding-bonus-row-102"]').text()).toContain('$12.50')
    expect(bodyGet('[data-testid="user-funding-transfer-102"]').text()).toBe('$50.00')
    expect(bodyGet('[data-testid="user-funding-recharged-102"]').text()).toBe('$0.00')
  })

  it('falls back safely when funding_breakdown is omitted on legacy payloads', async () => {
    const wrapper = mountCell(
      makeUser({
        id: 103,
        balance: 20,
        owner_net_funded: 0,
        max_refundable_clawback: undefined,
        total_spent: 10,
        total_recharged: 30,
        funding_breakdown: undefined,
      }),
    )

    expect(wrapper.get('[data-testid="user-total-funded-103"]').text()).toBe('$30.00')
    await wrapper.get('[data-testid="user-funding-trigger-103"]').trigger('click')
    await flushPromises()
    expect(bodyGet('[data-testid="user-funding-recharged-103"]').text()).toBe('$30.00')
    expect(bodyGet('[data-testid="user-funding-transfer-103"]').text()).toBe('$0.00')
    expect(bodyGet('[data-testid="user-funding-total-103"]').text()).toBe('$30.00')
    expect(bodyGet('[data-testid="user-funding-refundable-103"]').text()).toBe('$0.00')
  })

  it('renders zero user without inline hints and supports mobile variant trigger', async () => {
    const wrapper = mountCell(
      makeUser({
        id: 104,
        balance: 0,
        owner_net_funded: 0,
        max_refundable_clawback: 0,
        total_spent: 0,
        total_recharged: 0,
        funding_breakdown: {
          owner_transfer_in: 0,
          owner_redeem_in: 0,
          owner_clawback_out: 0,
          owner_net_funded: 0,
          user_recharged: 0,
          total_funded: 0,
        },
      }),
      'mobile',
    )

    expect(wrapper.get('[data-testid="mobile-user-total-funded-104"]').text()).toBe('$0.00')
    expect(wrapper.find('[data-testid="user-funding-hints-104"]').exists()).toBe(false)
    await wrapper.get('[data-testid="mobile-user-funding-trigger-104"]').trigger('click')
    await flushPromises()
    expect(bodyFind('[data-testid="user-funding-popover-104"]')).not.toBeNull()
    expect(bodyGet('[data-testid="user-funding-total-104"]').text()).toBe('$0.00')
    expect(bodyFind('[data-testid="user-funding-refunded-row-104"]')).toBeNull()
  })

  it('displays net recharged and refunded deduction row + hint when refunded_amount > 0', async () => {
    const wrapper = mountCell(
      makeUser({
        id: 109,
        balance: 60,
        owner_net_funded: 0,
        max_refundable_clawback: 0,
        total_spent: 0,
        total_recharged: 60,
        refunded_amount: 40,
        funding_breakdown: {
          owner_transfer_in: 0,
          owner_redeem_in: 0,
          owner_clawback_out: 0,
          owner_net_funded: 0,
          user_recharged: 60,
          refunded_amount: 40,
          total_funded: 60,
        },
      }),
    )

    expect(wrapper.get('[data-testid="user-total-funded-109"]').text()).toBe('$60.00')
    const hints = wrapper.get('[data-testid="user-funding-hints-109"]').text()
    expect(hints).toContain('subsiteAdmin.users.funding.shortRecharged $60.00')
    expect(hints).toContain('subsiteAdmin.users.funding.shortRefunded -$40.00')

    await wrapper.get('[data-testid="user-funding-trigger-109"]').trigger('click')
    await flushPromises()
    expect(bodyGet('[data-testid="user-funding-recharged-109"]').text()).toBe('$60.00')
    expect(bodyGet('[data-testid="user-funding-refunded-109"]').text()).toBe('-$40.00')
    expect(bodyGet('[data-testid="user-funding-total-109"]').text()).toBe('$60.00')
  })
})
