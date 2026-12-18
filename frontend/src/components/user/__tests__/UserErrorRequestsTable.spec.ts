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

  it('renders expanded retry rows sharing request_id with unique keys, retry badges, duration, and attempt-aware detail opening', async () => {
    const sharedReqId = 'req_shared_retry_9001'
    const wrapper = mountTable([
      baseRow({
        id: 9001,
        row_key: '9001:2',
        request_id: sharedReqId,
        status_code: 400,
        category: 'invalid_request',
        message: 'invalid request',
        duration_ms: 1000,
        attempt_index: 2,
        attempt_total: 2,
      }),
      baseRow({
        id: 9001,
        row_key: '9001:1',
        request_id: sharedReqId,
        status_code: 429,
        category: 'rate_limit',
        message: 'Number of request tokens has exceeded your rate limit',
        duration_ms: 420,
        attempt_index: 1,
        attempt_total: 2,
      }),
      baseRow({
        id: 9002,
        row_key: '9002',
        request_id: 'req_single_9002',
        status_code: 502,
        category: 'upstream',
        message: 'upstream failed',
        duration_ms: 680,
      }),
    ])

    const rows = wrapper.findAll('tbody tr')
    expect(rows).toHaveLength(3)
    expect(rows[0]!.text()).toContain(sharedReqId)
    expect(rows[0]!.text()).toContain('400')
    expect(rows[0]!.text()).toContain('1.0s')
    expect(rows[0]!.find('[data-testid="retry-attempt-badge"]').exists()).toBe(true)

    expect(rows[1]!.text()).toContain(sharedReqId)
    expect(rows[1]!.text()).toContain('429')
    expect(rows[1]!.text()).toContain('420ms')
    expect(rows[1]!.find('[data-testid="retry-attempt-badge"]').exists()).toBe(true)

    // Single-attempt row omits retry badge.
    expect(rows[2]!.find('[data-testid="retry-attempt-badge"]').exists()).toBe(false)
    expect(rows[2]!.text()).toContain('680ms')

    // Clicking row passes exact (id, attempt) to UserErrorDetailModal.
    await rows[1]!.trigger('click')
    const modal = wrapper.findComponent({ name: 'UserErrorDetailModal' })
    expect(modal.props('show')).toBe(true)
    expect(modal.props('errorId')).toBe(9001)
    expect(modal.props('attempt')).toBe(1)

    await rows[0]!.trigger('click')
    expect(modal.props('errorId')).toBe(9001)
    expect(modal.props('attempt')).toBe(2)

    await rows[2]!.trigger('click')
    expect(modal.props('errorId')).toBe(9002)
    expect(modal.props('attempt')).toBeUndefined()
  })
})
