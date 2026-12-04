import { beforeEach, describe, it, expect, vi } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import OpsErrorLogTable from '../OpsErrorLogTable.vue'
import zhLocale from '@/i18n/locales/zh'
import enLocale from '@/i18n/locales/en'
import type { OpsErrorLog } from '@/api/admin/ops'

const copyToClipboardMock = vi.fn()

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({
    copied: { value: false },
    copyToClipboard: copyToClipboardMock
  })
}))

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({ t: (key: string) => key }),
  }
})

const TooltipStub = { template: '<div><slot /></div>' }
const PaginationStub = { template: '<div class="pagination-stub" />' }

function mountTable(row: Partial<OpsErrorLog>) {
  const base = {
    id: 1,
    created_at: '2026-06-05T23:59:50Z',
    phase: 'upstream',
    type: '',
    error_owner: 'provider',
    error_source: 'upstream_http',
    severity: 'error',
    status_code: 529,
    platform: 'anthropic',
    model: 'claude-opus-4-8',
    resolved: false,
    client_request_id: '',
    request_id: 'req-1',
    message: 'boom',
    user_email: '',
    account_name: '',
    group_name: '',
    ...row,
  } as OpsErrorLog

  return mount(OpsErrorLogTable, {
    props: { rows: [base], total: 1, loading: false, page: 1, pageSize: 20 },
    global: { stubs: { 'el-tooltip': TooltipStub, Pagination: PaginationStub } },
  })
}

describe('OpsErrorLogTable user/api-key/account columns', () => {
  beforeEach(() => {
    copyToClipboardMock.mockReset()
    copyToClipboardMock.mockResolvedValue(true)
  })
  // 回归:上游错误行(phase=upstream, owner=provider)以前在单一「用户」列里只显示账号、
  // 丢失用户;现在用户/API Key/账号各占独立列,三者同时可见。
  it('renders user, api key and account in separate columns for an upstream row', () => {
    const wrapper = mountTable({
      user_id: 2,
      user_email: 'alice@test.com',
      api_key_id: 5,
      api_key_name: 'my-key',
      account_id: 9,
      account_name: 'acct-A',
    })

    const text = wrapper.text()
    expect(text).toContain('alice@test.com') // 用户列(上游行也显示用户)
    expect(text).toContain('my-key') // API Key 列
    expect(text).toContain('acct-A') // 账号列
  })

  it('shows the deleted badge for a soft-deleted api key', () => {
    const wrapper = mountTable({
      api_key_id: 5,
      api_key_name: 'old-key',
      api_key_deleted: true,
    })

    expect(wrapper.text()).toContain('old-key')
    expect(wrapper.text()).toContain('admin.ops.errorLog.keyDeletedBadge')
  })

  it('formats 499 rows with user-disconnected status, category, and fallback message', () => {
    const wrapper = mountTable({
      status_code: 499,
      phase: 'upstream',
      message: 'context canceled',
    })

    const text = wrapper.text()
    expect(text).toContain('usage.errors.status499Badge')
    expect(text).toContain('usage.errors.categories.client_disconnected')
    expect(text).toContain('usage.errors.status499Label')
    expect(text).not.toContain('usage.errors.categories.upstream')
  })
  it('copies full request_id, client_request_id and upstream_request_id on click without opening error detail', async () => {
    const reqId = 'req_550e8400e29b41d4a716446655440000'
    const cliId = 'cli_990e8400e29b41d4a716446655449999'
    const upstreamId = '202612040343110636313488268d9d6hBPJEqUy'
    const wrapper = mountTable({
      request_id: reqId,
      client_request_id: cliId,
      upstream_request_id: upstreamId,
    })

    const reqBtn = wrapper.get('[data-testid="error-log-request-id"]')
    const cliBtn = wrapper.get('[data-testid="error-log-client-request-id"]')
    const upBtn = wrapper.get('[data-testid="error-log-upstream-request-id"]')

    expect(reqBtn.text()).toContain('…')
    expect(cliBtn.text()).toContain('CLI')
    expect(upBtn.text()).toBe('2026120403…hBPJEqUy')

    await reqBtn.trigger('click')
    await cliBtn.trigger('click')
    await upBtn.trigger('click')
    await flushPromises()

    expect(copyToClipboardMock).toHaveBeenNthCalledWith(1, reqId, 'admin.ops.errorLog.requestIdCopied')
    expect(copyToClipboardMock).toHaveBeenNthCalledWith(2, cliId, 'admin.ops.errorLog.requestIdCopied')
    expect(copyToClipboardMock).toHaveBeenNthCalledWith(3, upstreamId, 'admin.ops.errorLog.upstreamRequestIdCopied')
    expect(wrapper.emitted('openErrorDetail')).toBeUndefined()
    wrapper.unmount()
  })

  it('falls back to client_request_id when request_id is empty', async () => {
    const wrapper = mountTable({
      request_id: '',
      client_request_id: 'cli-only-req-01',
    })

    const cliBtn = wrapper.get('[data-testid="error-log-client-request-id"]')
    expect(cliBtn.text()).toContain('CLI')
    expect(cliBtn.text()).toContain('cli-only-req-01')

    await cliBtn.trigger('click')
    await flushPromises()

    expect(copyToClipboardMock).toHaveBeenCalledWith('cli-only-req-01', 'admin.ops.errorLog.requestIdCopied')
    wrapper.unmount()
  })
})

describe('OpsErrorLogTable column order', () => {
  it('puts time and response content first for ops without changing time sorting', async () => {
    const wrapper = mountTable({})
    await wrapper.setProps({ summaryFirst: true })

    const headers = wrapper.findAll('thead th')
    expect(headers.slice(0, 3).map((header) => header.text())).toEqual([
      'admin.ops.errorLog.time',
      'admin.ops.errorLog.message',
      'admin.ops.errorLog.user',
    ])
    expect(wrapper.findAll('tbody td')[1].text()).toBe('boom')

    await headers[0].trigger('click')
    expect(wrapper.emitted('sort')).toEqual([['created_at', 'asc']])
    wrapper.unmount()
  })

  it('preserves the usage column order and visibility by default', async () => {
    const wrapper = mountTable({})
    await wrapper.setProps({ visibleColumnKeys: ['created_at', 'user', 'message'] })

    expect(wrapper.findAll('thead th').map((header) => header.text())).toEqual([
      'admin.ops.errorLog.user',
      'admin.ops.errorLog.message',
      'admin.ops.errorLog.time',
    ])
    wrapper.unmount()
  })
})

// 防回归:组件用 admin.ops.errorLog.* 命名空间。若 i18n 键写错命名空间(如误放到
// errorDetail),真实 vue-i18n 会回退返回 key 本身 → 界面显示原始路径字符串。
// 这里用真实 locale 校验键确实可解析(返回译文而非 key)。
// 防回归:组件用 admin.ops.errorLog.* 命名空间。若键写错命名空间(如误放到
// errorDetail),界面会显示原始路径字符串而非译文。vitest 的 vue-i18n 为 runtime-only
// (无消息编译器,t() 对任何键都回退返回 key),故直接校验 locale 对象的命名空间含这些键。
describe('OpsErrorLogTable i18n keys exist in the errorLog namespace', () => {
  const locales: Record<string, any> = { zh: zhLocale, en: enLocale }
  for (const [name, msgs] of Object.entries(locales)) {
    it(`has apiKey, keyDeletedBadge and copy ID labels for ${name}`, () => {
      const errorLog = msgs?.admin?.ops?.errorLog
      const errorDetail = msgs?.admin?.ops?.errorDetail
      expect(errorLog?.apiKey).toBeTruthy()
      expect(errorLog?.keyDeletedBadge).toBeTruthy()
      expect(errorLog?.clientRequestId).toBeTruthy()
      expect(errorLog?.copy).toBeTruthy()
      expect(errorLog?.copied).toBeTruthy()
      expect(errorLog?.clickToCopy).toBeTruthy()
      expect(errorLog?.idCopied).toBeTruthy()
      expect(errorLog?.requestIdCopied).toBeTruthy()
      expect(errorLog?.upstreamRequestIdCopied).toBeTruthy()
      expect(errorDetail?.upstreamRequestId).toBeTruthy()
      expect(errorDetail?.upstreamEvent?.upstreamRequestId).toBeTruthy()
    })
  }
})
