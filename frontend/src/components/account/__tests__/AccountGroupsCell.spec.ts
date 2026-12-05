import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import AccountGroupsCell, { type AccountGroupCellItem } from '../AccountGroupsCell.vue'

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({ t: (key: string, params?: Record<string, unknown>) => (params?.count != null ? `${key}:${params.count}` : key) }),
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
    props: { groups, ...(maxDisplay != null ? { maxDisplay } : {}) },
    global: {
      stubs: {
        GroupBadge: {
          props: ['name'],
          template: '<span data-testid="group-badge">{{ name }}</span>',
        },
        UPopover: {
          template: '<div data-testid="groups-popover"><slot /><slot name="content" :close="() => {}" /></div>',
        },
        UButton: {
          template: '<button type="button"><slot /></button>',
        },
      },
    },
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
})
