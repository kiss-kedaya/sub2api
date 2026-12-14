import { enableAutoUnmount, mount } from '@vue/test-utils'
import { afterEach, describe, expect, it, vi } from 'vitest'
import UserErrorRequestsTable from '../UserErrorRequestsTable.vue'
import type { UserErrorRequest } from '@/types'

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return { ...actual, useI18n: () => ({ t: (key: string) => key }) }
})
vi.mock('@/utils/format', () => ({ formatDateTime: (value: string) => value }))
enableAutoUnmount(afterEach)

const baseRow = (overrides: Partial<UserErrorRequest>): UserErrorRequest => ({
  id: 1,
  created_at: '2026-12-03T10:00:00Z',
  model: 'claude-opus-4-5',
  inbound_endpoint: '/v1/messages',
  status_code: 499,
  category: 'upstream',
  platform: 'anthropic',
  message: '',
  key_name: 'main-key',
  key_deleted: false,
  stream: true,
  ...overrides,
})

function mountTable(rows: UserErrorRequest[]) {
  return mount(UserErrorRequestsTable, {
    props: {
      rows,
      total: rows.length,
      loading: false,
      page: 1,
      pageSize: 20,
    },
    global: {
      stubs: {
        IpGeoBatchToolbar: true,
        IpGeoCell: true,
        Pagination: true,
        UserErrorDetailModal: true,
      },
    },
  })
}

describe('UserErrorRequestsTable 499 display', () => {
  it('renders clear user-disconnected status, category, and fallback message for 499 rows', () => {
    const wrapper = mountTable([
      baseRow({ id: 1, status_code: 499, category: 'upstream', message: '' }),
      baseRow({ id: 2, status_code: 499, category: 'other', message: 'context canceled' }),
      baseRow({ id: 3, status_code: 502, category: 'upstream', message: 'upstream overloaded' }),
    ])

    const rows = wrapper.findAll('tbody tr')
    expect(rows).toHaveLength(3)

    expect(rows[0]!.text()).toContain('usage.errors.status499Badge')
    expect(rows[0]!.text()).toContain('usage.errors.categories.client_disconnected')
    expect(rows[0]!.text()).toContain('usage.errors.status499Label')
    expect(rows[0]!.text()).not.toContain('usage.errors.categories.upstream')

    expect(rows[1]!.text()).toContain('usage.errors.status499Badge')
    expect(rows[1]!.text()).toContain('usage.errors.status499Label')
    expect(rows[1]!.text()).not.toContain('context canceled')

    expect(rows[2]!.text()).toContain('502')
    expect(rows[2]!.text()).toContain('usage.errors.categories.upstream')
    expect(rows[2]!.text()).toContain('upstream overloaded')
  })

  it('shows user column when showUserColumn is true and emits user-click', async () => {
    const wrapper = mount(UserErrorRequestsTable, {
      props: {
        rows: [baseRow({ id: 10, status_code: 502 }) as any].map((r) => ({
          ...r,
          user_id: 777,
          user_email: 'buyer@sub.example',
        })),
        total: 1,
        loading: false,
        page: 1,
        pageSize: 20,
        showUserColumn: true,
        userColumnLabel: 'Customer',
      },
      global: {
        stubs: {
          IpGeoBatchToolbar: true,
          IpGeoCell: true,
          Pagination: true,
          UserErrorDetailModal: true,
        },
      },
    })
    expect(wrapper.text()).toContain('Customer')
    expect(wrapper.text()).toContain('buyer@sub.example')
    await wrapper.get('tbody button').trigger('click')
    expect(wrapper.emitted('user-click')).toEqual([[777]])
  })
})
