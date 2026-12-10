import { flushPromises, shallowMount } from '@vue/test-utils'
import { beforeEach, describe, expect, it, vi } from 'vitest'
import OpsErrorDetailModal from '../OpsErrorDetailModal.vue'

const mocks = vi.hoisted(() => ({
  copyToClipboard: vi.fn(),
  getRequestErrorDetail: vi.fn(),
  getUpstreamErrorDetail: vi.fn(),
  listRequestErrorUpstreamErrors: vi.fn()
}))

vi.mock('@/api/admin/ops', () => ({
  opsAPI: {
    getRequestErrorDetail: mocks.getRequestErrorDetail,
    getUpstreamErrorDetail: mocks.getUpstreamErrorDetail,
    listRequestErrorUpstreamErrors: mocks.listRequestErrorUpstreamErrors
  }
}))

vi.mock('@/stores', () => ({
  useAppStore: () => ({ showError: vi.fn() })
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => ({ copyToClipboard: mocks.copyToClipboard })
}))

vi.mock('vue-i18n', async (importOriginal) => {
  const actual = await importOriginal<typeof import('vue-i18n')>()
  return {
    ...actual,
    useI18n: () => ({ t: (key: string) => key })
  }
})

describe('OpsErrorDetailModal', () => {
  beforeEach(() => {
    mocks.copyToClipboard.mockReset()
    mocks.copyToClipboard.mockResolvedValue(true)
    mocks.getRequestErrorDetail.mockReset()
    mocks.getUpstreamErrorDetail.mockReset()
    mocks.listRequestErrorUpstreamErrors.mockReset()
    mocks.listRequestErrorUpstreamErrors.mockResolvedValue({ items: [] })
  })

  it('prioritizes upstream root cause and deduplicates diagnostic payloads', async () => {
    mocks.getRequestErrorDetail.mockResolvedValue({
      id: 1,
      created_at: '2026-08-19T00:00:00Z',
      phase: 'request',
      type: 'upstream_error',
      error_owner: 'provider',
      error_source: 'gateway',
      severity: 'P1',
      status_code: 502,
      upstream_status_code: 429,
      platform: 'openai',
      model: 'gpt-5.6',
      resolved: false,
      request_id: 'rid-1',
      message: 'All available accounts exhausted',
      error_body: '{"error":"same"}',
      upstream_error_message: 'provider rate limit exhausted',
      upstream_error_detail: '{"error":"same"}',
      upstream_errors: '[]',
      account_name: 'account',
      group_name: 'group',
      is_business_limited: false
    })

    const wrapper = shallowMount(OpsErrorDetailModal, {
      props: { show: true, errorId: 1, errorType: 'request' },
      global: {
        stubs: {
          BaseDialog: { template: '<div><slot /></div>' },
          Icon: true
        }
      }
    })
    await flushPromises()

    expect(wrapper.text()).toContain('provider rate limit exhausted')
    expect(wrapper.text()).toContain('admin.ops.errorDetail.upstreamStatus')
    expect(wrapper.text()).toContain('429')
    expect(wrapper.findAll('pre')).toHaveLength(2)
    expect(wrapper.text()).not.toContain('admin.ops.errorDetail.payloads.upstream_detail')
    expect(wrapper.find('[data-testid="error-detail-reported-headers"]').exists()).toBe(false)
  })

  it('shows the identity headers that were reported upstream and copies them', async () => {
    mocks.getRequestErrorDetail.mockResolvedValue({
      id: 2,
      created_at: '2026-11-24T00:00:00Z',
      phase: 'upstream',
      error_owner: 'provider',
      status_code: 502,
      platform: 'openai',
      request_id: 'rid-2',
      upstream_errors: JSON.stringify([
        {
          account_id: 5,
          account_name: 'relay-a',
          upstream_status_code: 400,
          reported_headers: { 'x-gateway-user-id': '7' }
        }
      ])
    })

    const wrapper = shallowMount(OpsErrorDetailModal, {
      props: { show: true, errorId: 2, errorType: 'request' },
      global: { stubs: { BaseDialog: { template: '<div><slot /></div>' }, Icon: true } }
    })
    await flushPromises()

    const section = wrapper.get('[data-testid="error-detail-reported-headers"]')
    expect(section.text()).toContain('relay-a')
    expect(section.text()).toContain('x-gateway-user-id')
    await section.get('button').trigger('click')
    expect(mocks.copyToClipboard).toHaveBeenCalledWith(
      'x-gateway-user-id: 7',
      'admin.ops.errorDetail.reportedHeaders.copied'
    )
  })

  it('shows a WAF chip for Cloudflare 1010 bodies', async () => {
    mocks.getUpstreamErrorDetail.mockResolvedValue({
      id: 2,
      created_at: '2026-09-09T00:00:00Z',
      phase: 'upstream',
      type: 'upstream_error',
      error_owner: 'provider',
      error_source: 'gateway',
      severity: 'P1',
      status_code: 503,
      upstream_status_code: 403,
      platform: 'openai',
      model: 'gemini-3.8-flash',
      resolved: false,
      request_id: 'rid-1010',
      message: 'Upstream providers are temporarily cooling down; please retry later',
      error_body: 'error code: 1010',
      upstream_error_message: 'error code: 1010',
      account_name: 'account',
      group_name: 'group',
      is_business_limited: false
    })

    const wrapper = shallowMount(OpsErrorDetailModal, {
      props: { show: true, errorId: 2, errorType: 'upstream' },
      global: {
        stubs: {
          BaseDialog: { template: '<div><slot /></div>' },
          Icon: true
        }
      }
    })
    await flushPromises()

    expect(wrapper.text()).toContain('admin.ops.errorDetail.failureKind.cloudflare-waf')
  })

  it('renders clickable request ID, upstream ID, header snapshot IDs and correlated upstream event IDs', async () => {
    mocks.getRequestErrorDetail.mockResolvedValue({
      id: 9,
      created_at: '2026-12-04T03:43:11Z',
      phase: 'request',
      type: 'upstream_error',
      error_owner: 'provider',
      error_source: 'upstream_http',
      severity: 'P1',
      status_code: 503,
      upstream_status_code: 529,
      platform: 'anthropic',
      model: 'claude-sonnet-4-5',
      resolved: false,
      request_id: 'req-detail-001',
      client_request_id: 'cli-detail-001',
      upstream_request_id: '',
      upstream_response_headers: {
        'x-oneapi-request-id': '202612040343110636313488268d9d6hBPJEqUy'
      },
      message: 'overloaded',
      error_body: '{"error":"overloaded"}',
      account_name: 'acct-1',
      group_name: 'grp-1',
      is_business_limited: false
    })
    mocks.listRequestErrorUpstreamErrors.mockResolvedValue({
      total: 1,
      page: 1,
      page_size: 100,
      items: [
        {
          id: 91,
          created_at: '2026-12-04T03:43:10Z',
          phase: 'upstream',
          type: 'upstream_http',
          error_owner: 'provider',
          error_source: 'upstream_http',
          severity: 'P1',
          status_code: 529,
          platform: 'anthropic',
          model: 'claude-sonnet-4-5',
          resolved: false,
          request_id: 'req-detail-001',
          client_request_id: '',
          upstream_request_id: 'up-attempt-91',
          message: 'attempt overloaded'
        }
      ]
    })

    const wrapper = shallowMount(OpsErrorDetailModal, {
      props: { show: true, errorId: 9, errorType: 'request' },
      global: {
        stubs: {
          BaseDialog: { template: '<div><slot /></div>' },
          Icon: true,
          OpsCopyableId: false
        }
      }
    })
    await flushPromises()

    await wrapper.get('[data-testid="error-detail-request-id"]').trigger('click')
    await wrapper.get('[data-testid="error-detail-client-request-id"]').trigger('click')
    await wrapper.get('[data-testid="error-detail-upstream-request-id"]').trigger('click')
    await wrapper.get('[data-testid="correlated-upstream-request-id"]').trigger('click')
    await wrapper.get('[data-testid="correlated-upstream-upstream-id"]').trigger('click')
    await wrapper.get('[data-testid="header-snapshot-copy-upstream_response_headers-x-oneapi-request-id"]').trigger('click')
    await flushPromises()

    expect(mocks.copyToClipboard).toHaveBeenNthCalledWith(1, 'req-detail-001', 'admin.ops.errorLog.requestIdCopied')
    expect(mocks.copyToClipboard).toHaveBeenNthCalledWith(2, 'cli-detail-001', 'admin.ops.errorLog.requestIdCopied')
    expect(mocks.copyToClipboard).toHaveBeenNthCalledWith(
      3,
      '202612040343110636313488268d9d6hBPJEqUy',
      'admin.ops.errorLog.upstreamRequestIdCopied'
    )
    expect(mocks.copyToClipboard).toHaveBeenNthCalledWith(4, 'req-detail-001', 'admin.ops.errorLog.requestIdCopied')
    expect(mocks.copyToClipboard).toHaveBeenNthCalledWith(5, 'up-attempt-91', 'admin.ops.errorLog.upstreamRequestIdCopied')
    expect(mocks.copyToClipboard).toHaveBeenNthCalledWith(
      6,
      '202612040343110636313488268d9d6hBPJEqUy',
      'admin.ops.errorLog.upstreamRequestIdCopied'
    )
  })

  it('clears stale correlated upstream IDs when switching errors and ignores out-of-order responses', async () => {
    let resolveLateA!: (value: any) => void
    let resolveBCorrelated!: (value: any) => void

    mocks.getRequestErrorDetail
      .mockResolvedValueOnce({
        id: 101,
        created_at: '2026-12-04T03:00:00Z',
        phase: 'request',
        type: 'upstream_error',
        error_owner: 'provider',
        status_code: 502,
        platform: 'anthropic',
        request_id: 'req-A',
        upstream_request_id: '',
        message: 'err A'
      })
      .mockResolvedValueOnce({
        id: 102,
        created_at: '2026-12-04T03:01:00Z',
        phase: 'request',
        type: 'upstream_error',
        error_owner: 'provider',
        status_code: 502,
        platform: 'anthropic',
        request_id: 'req-B',
        upstream_request_id: '',
        message: 'err B'
      })

    mocks.listRequestErrorUpstreamErrors
      .mockImplementationOnce(() => new Promise((resolve) => { resolveLateA = resolve }))
      .mockImplementationOnce(() => new Promise((resolve) => { resolveBCorrelated = resolve }))

    const wrapper = shallowMount(OpsErrorDetailModal, {
      props: { show: true, errorId: 101, errorType: 'request' },
      global: {
        stubs: {
          BaseDialog: { template: '<div><slot /></div>' },
          Icon: true,
          OpsCopyableId: false
        }
      }
    })
    await flushPromises()

    // Switch to error B before A's correlated response finishes.
    await wrapper.setProps({ errorId: 102 })
    await flushPromises()

    // Late response from A must be discarded and never leak into B's upstream ID summary card.
    resolveLateA({
      total: 1,
      page: 1,
      page_size: 100,
      items: [{ id: 1011, request_id: 'req-A', upstream_request_id: 'up-stale-A', status_code: 529 }]
    })
    await flushPromises()
    expect(wrapper.find('[data-testid="error-detail-upstream-request-id"]').exists()).toBe(false)

    // Once B's correlated response arrives, B's fallback upstream ID renders and copies cleanly.
    resolveBCorrelated({
      total: 1,
      page: 1,
      page_size: 100,
      items: [{ id: 1021, request_id: 'req-B', upstream_request_id: 'up-fresh-B', status_code: 529 }]
    })
    await flushPromises()

    const upBtn = wrapper.get('[data-testid="error-detail-upstream-request-id"]')
    expect(upBtn.attributes('data-full-id')).toBe('up-fresh-B')
    await upBtn.trigger('click')
    expect(mocks.copyToClipboard).toHaveBeenCalledWith('up-fresh-B', 'admin.ops.errorLog.upstreamRequestIdCopied')
  })

  it('displays duration_ms, provider_error_code, and network_error_type when present', async () => {
    mocks.getRequestErrorDetail.mockResolvedValue({
      id: 205,
      created_at: '2026-12-10T10:00:00Z',
      phase: 'upstream',
      type: 'upstream_http',
      error_owner: 'provider',
      error_source: 'upstream_http',
      severity: 'error',
      status_code: 504,
      upstream_status_code: 504,
      platform: 'openai',
      model: 'gpt-6.2-sol',
      resolved: false,
      request_id: 'req-205',
      client_request_id: 'cli-205',
      upstream_request_id: 'demo-upstream-alpha-205',
      duration_ms: 1840,
      provider_error_code: 'overloaded_error',
      network_error_type: 'read_timeout',
      message: 'Upstream timed out',
      error_body: '{}',
      user_email: 'u@example.test',
      account_name: 'acct-demo',
      group_name: 'grp-demo',
      is_business_limited: false,
    })

    const wrapper = shallowMount(OpsErrorDetailModal, {
      props: { show: true, errorId: 205, errorType: 'request' },
      global: {
        stubs: {
          BaseDialog: { template: '<div><slot /><slot name="footer" /></div>' },
          Icon: { template: '<span />' },
          OpsCopyableId: { template: '<span />' },
        },
      },
    })
    await flushPromises()

    expect(wrapper.get('[data-testid="error-detail-duration-ms"]').text()).toContain('1.84s')
    expect(wrapper.get('[data-testid="error-detail-provider-error-code"]').text()).toContain('overloaded_error')
    expect(wrapper.get('[data-testid="error-detail-network-error-type"]').text()).toContain('read_timeout')
  })
})
