import { afterEach, describe, expect, it, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import AccountGroupsCell, { type AccountGroupCellItem } from '../AccountGroupsCell.vue'

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, unknown>) => {
        if (key === 'admin.accounts.groupRateTooltip' && params) {
          return `${params.name} · ${params.rate}x`
        }
        return params?.count != null ? `${key}:${params.count}` : key
      }
    }),
  }
})

const makeGroups = (count: number): AccountGroupCellItem[] =>
  Array.from({ length: count }, (_, idx) => ({
    id: idx + 1,
    name: `GPT 通道分组 ${idx + 1}`,
    platform: 'openai',
    subscription_type: 'standard',
    rate_multiplier: 0.05,
  }))

const mountCell = (groups: AccountGroupCellItem[] | null, maxDisplay?: number) =>
  mount(AccountGroupsCell, {
    attachTo: document.body,
    props: { groups, ...(maxDisplay != null ? { maxDisplay } : {}) },
    global: {
      stubs: {
        GroupBadge: {
          props: ['name'],
          template: '<span data-testid="group-badge">{{ name }}</span>',
        },
      },
    },
  })

afterEach(() => {
  document.body.innerHTML = ''
})

describe('AccountGroupsCell', () => {
  it('renders a muted dash when there are no groups', () => {
    expect(mountCell([]).text()).toBe('-')
    expect(mountCell(null).text()).toBe('-')
  })

  it('never applies vertical max-h overflow clipping and bounds visible chips with an explicit +N trigger', () => {
    const wrapper = mountCell(makeGroups(6), 3)
    const rowContainer = wrapper.get('[data-testid="account-groups-cell"] > div')
    expect(rowContainer.classes()).not.toContain('max-h-14')
    expect(rowContainer.classes()).not.toContain('overflow-hidden')
    const trigger = wrapper.get('[data-testid="account-groups-more"]')
    expect(trigger.text().trim()).toBe('+4')
    expect(trigger.attributes('aria-label')).toBe('admin.accounts.groupCountTotal:6')
    expect(wrapper.findAll('[data-testid="account-groups-cell"] > div > [data-testid="group-badge"]')).toHaveLength(2)
  })

  it('renders all chips without a +N trigger when within maxDisplay', () => {
    const wrapper = mountCell(makeGroups(3), 3)
    expect(wrapper.find('[data-testid="account-groups-more"]').exists()).toBe(false)
    expect(wrapper.findAll('[data-testid="account-groups-cell"] > div > [data-testid="group-badge"]')).toHaveLength(3)
  })

  it('shows group rate multiplier in tooltip on cell chips and popover chips, handling zero, decimal, and missing rates', async () => {
    const groups: AccountGroupCellItem[] = [
      { id: 1, name: 'Zero Rate', platform: 'openai', subscription_type: 'standard', rate_multiplier: 0 },
      { id: 2, name: 'Half Rate', platform: 'anthropic', subscription_type: 'standard', rate_multiplier: 0.5 },
      { id: 3, name: 'Missing Rate', platform: 'gemini', subscription_type: 'standard', rate_multiplier: undefined },
      { id: 4, name: 'Tiny Decimal', platform: 'openai', subscription_type: 'standard', rate_multiplier: 0.05 },
    ]
    const wrapper = mountCell(groups, 3)

    const inlineBadges = wrapper.findAll('[data-testid="account-groups-cell"] > div > [data-testid="group-badge"]')
    expect(inlineBadges).toHaveLength(2)
    expect(inlineBadges[0].attributes('title')).toBe('Zero Rate · 0x')
    expect(inlineBadges[1].attributes('title')).toBe('Half Rate · 0.5x')

    await wrapper.get('[data-testid="account-groups-more"]').trigger('click')
    await flushPromises()

    const allBadges = Array.from(document.body.querySelectorAll<HTMLElement>('[data-testid="group-badge"]'))
    // 2 inline chips + 4 chips inside opened UPopover content
    const popoverBadges = allBadges.slice(2)
    expect(popoverBadges).toHaveLength(4)
    expect(popoverBadges[0].getAttribute('title')).toBe('Zero Rate · 0x')
    expect(popoverBadges[1].getAttribute('title')).toBe('Half Rate · 0.5x')
    expect(popoverBadges[2].getAttribute('title')).toBe('Missing Rate')
    expect(popoverBadges[3].getAttribute('title')).toBe('Tiny Decimal · 0.05x')
    wrapper.unmount()
  })
})
