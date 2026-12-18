import { describe, expect, it, vi } from 'vitest'
import { mount } from '@vue/test-utils'
import AccountTableSection from '../AccountTableSection.vue'
import type { AccountRow } from '../accountAdapter'

vi.mock('vue-i18n', async (importOriginal) => ({
  ...(await importOriginal<typeof import('vue-i18n')>()),
  useI18n: () => ({ t: (key: string) => key }),
}))

const DataTableStub = {
  props: ['data', 'columns'],
  template: `
    <div>
      <div v-for="row in data" :key="row.id" :data-testid="'row-' + row.id">
        <slot name="cell-name" :row="row" />
      </div>
    </div>
  `,
}

function makeAccount(overrides: Partial<AccountRow> = {}): AccountRow {
  return {
    id: 1,
    name: 'Test Account',
    platform: 'openai',
    type: 'apikey',
    status: 'active',
    schedulable: true,
    priority: 1,
    concurrency: 5,
    current_concurrency: 0,
    rate_multiplier: 1,
    created_at: '2026-12-01T00:00:00Z',
    updated_at: '2026-12-01T00:00:00Z',
    ...overrides,
  } as AccountRow
}

function mountSection(accounts: AccountRow[], mode: 'admin' | 'subsite' = 'subsite') {
  return mount(AccountTableSection, {
    props: {
      accounts,
      columns: [{ key: 'name', label: 'Name' }],
      mode,
    },
    global: {
      stubs: {
        DataTable: DataTableStub,
        Icon: true,
        UBadge: true,
        UButton: true,
        UCheckbox: true,
        UDropdownMenu: true,
        USwitch: true,
        PlatformTypeBadge: true,
        UpstreamKindBadge: true,
        AccountCapacityCell: true,
        AccountStatusIndicator: true,
        AccountTodayStatsCell: true,
        AccountGroupsCell: true,
        AccountUsageCell: true,
        UpstreamBillingRateCell: true,
        UpstreamBalanceCell: true,
        AdminRowAction: true,
        EmptyState: true,
      },
    },
  })
}

describe('AccountTableSection error_message display guard (#1255)', () => {
  it('renders error_message only when row.status is error and inline status toggle is allowed', () => {
    const wrapper = mountSection(
      [
        makeAccount({ id: 1, status: 'active', error_message: 'stale historical error' }),
        makeAccount({ id: 2, status: 'inactive', error_message: 'stale disabled error' }),
        makeAccount({ id: 3, status: 'error', error_message: 'active upstream failure' }),
      ],
      'subsite',
    )

    expect(wrapper.get('[data-testid="row-1"]').text()).not.toContain('stale historical error')
    expect(wrapper.get('[data-testid="row-2"]').text()).not.toContain('stale disabled error')
    expect(wrapper.get('[data-testid="row-3"]').text()).toContain('active upstream failure')
    wrapper.unmount()
  })

  it('never renders inline error_message in admin mode where allowInlineStatusToggle is false', () => {
    const wrapper = mountSection(
      [makeAccount({ id: 3, status: 'error', error_message: 'active upstream failure' })],
      'admin',
    )

    expect(wrapper.get('[data-testid="row-3"]').text()).not.toContain('active upstream failure')
    wrapper.unmount()
  })
})
