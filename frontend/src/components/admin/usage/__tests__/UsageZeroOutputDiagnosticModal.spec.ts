import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'

const apiMocks = vi.hoisted(() => ({
  getZeroOutputDiagnostic: vi.fn(),
}))

const clipboardMocks = vi.hoisted(() => ({
  copyToClipboard: vi.fn().mockResolvedValue(true),
}))

vi.mock('@/api/admin/usage', () => ({
  adminUsageAPI: apiMocks,
}))

vi.mock('@/composables/useClipboard', () => ({
  useClipboard: () => clipboardMocks,
}))

vi.mock('vue-i18n', () => ({
  useI18n: () => ({
    t: (key: string, params?: Record<string, unknown>) =>
      params ? `${key}:${JSON.stringify(params)}` : key,
  }),
}))

import UsageZeroOutputDiagnosticModal from '../UsageZeroOutputDiagnosticModal.vue'
import type { AdminUsageLog } from '@/types'

const BaseDialogStub = {
  props: ['show', 'title'],
  emits: ['close'],
  template: '<div v-if="show" data-testid="base-dialog"><slot /><slot name="footer" /></div>',
}

const sampleRow = {
  id: 613074372,
  model: 'gpt-6.2-sol',
  input_tokens: 1448,
  output_tokens: 0,
  actual_cost: 0.012345,
} as AdminUsageLog

describe('UsageZeroOutputDiagnosticModal', () => {
  beforeEach(() => {
    apiMocks.getZeroOutputDiagnostic.mockReset()
    clipboardMocks.copyToClipboard.mockClear()
  })

  it('renders pre_header_client_cancel explanation cleanly when upstream returned no headers', async () => {
    apiMocks.getZeroOutputDiagnostic.mockResolvedValue({
      found: true,
      diagnostic: {
        id: 1,
        usage_log_id: 613074372,
        request_id: 'client:abc',
        client_request_id: 'abc',
        account_id: 34787,
        group_id: 119,
        model: 'gpt-6.2-sol',
        platform: 'openai',
        phase: 'pre_header_client_cancel',
        request_written: true,
        upstream_status: 0,
        upstream_request_id: '',
        upstream_headers: null,
        upstream_body_snippet: '',
        body_bytes_total: 0,
        body_truncated: false,
        sse_event_count: 0,
        last_sse_event_type: '',
        response_bytes: 0,
        downstream_bytes: 39,
        duration_ms: 59979,
        error_summary: 'context canceled',
        created_at: '2026-12-09T15:00:00Z',
      },
    })

    const wrapper = mount(UsageZeroOutputDiagnosticModal, {
      props: { show: true, row: sampleRow },
      global: { stubs: { BaseDialog: BaseDialogStub } },
    })
    await flushPromises()

    expect(apiMocks.getZeroOutputDiagnostic).toHaveBeenCalledWith(613074372)
    expect(wrapper.get('[data-testid="zero-output-diag-phase-banner"]').text()).toContain(
      'admin.usage.zeroOutputDiag.phases.preHeaderClientCancelTitle',
    )
    expect(wrapper.text()).toContain('admin.usage.zeroOutputDiag.noHeaders')
    expect(wrapper.text()).toContain('admin.usage.zeroOutputDiag.noBody')
    wrapper.unmount()
  })

  it('renders redacted headers, raw body snippet, and copy button for upstream_zero_output', async () => {
    apiMocks.getZeroOutputDiagnostic.mockResolvedValue({
      found: true,
      diagnostic: {
        id: 2,
        usage_log_id: 613074372,
        request_id: 'up-req-1',
        client_request_id: '',
        account_id: 34787,
        group_id: 119,
        model: 'gpt-6.2-sol',
        platform: 'openai',
        phase: 'upstream_zero_output',
        request_written: true,
        upstream_status: 200,
        upstream_request_id: 'up-req-1',
        upstream_headers: { 'X-Request-Id': 'up-req-1', Authorization: '[redacted]' },
        upstream_body_snippet: 'event: response.completed\ndata: {"type":"response.completed"}\n',
        body_bytes_total: 20000,
        body_truncated: true,
        sse_event_count: 2,
        last_sse_event_type: 'response.completed',
        response_bytes: 20000,
        downstream_bytes: 128,
        duration_ms: 3200,
        error_summary: '',
        created_at: '2026-12-09T15:00:00Z',
      },
    })

    const wrapper = mount(UsageZeroOutputDiagnosticModal, {
      props: { show: true, row: sampleRow },
      global: { stubs: { BaseDialog: BaseDialogStub } },
    })
    await flushPromises()

    expect(wrapper.get('[data-testid="zero-output-diag-phase-banner"]').text()).toContain(
      'admin.usage.zeroOutputDiag.phases.upstreamZeroOutputTitle',
    )
    expect(wrapper.get('[data-testid="zero-output-diag-headers"]').text()).toContain('[redacted]')
    expect(wrapper.get('[data-testid="zero-output-diag-body"]').text()).toContain('response.completed')

    await wrapper.get('[data-testid="zero-output-diag-copy-body"]').trigger('click')
    expect(clipboardMocks.copyToClipboard).toHaveBeenCalledWith(
      'event: response.completed\ndata: {"type":"response.completed"}\n',
      'admin.usage.zeroOutputDiag.copied',
    )
    wrapper.unmount()
  })

  it('renders empty state when no diagnostic snapshot exists', async () => {
    apiMocks.getZeroOutputDiagnostic.mockResolvedValue({ found: false, diagnostic: null })

    const wrapper = mount(UsageZeroOutputDiagnosticModal, {
      props: { show: true, row: sampleRow },
      global: { stubs: { BaseDialog: BaseDialogStub } },
    })
    await flushPromises()

    expect(wrapper.get('[data-testid="zero-output-diag-empty"]').exists()).toBe(true)
    wrapper.unmount()
  })

  it('renders progress, vendor fingerprint, cost comparison, collapsible raw_usage_json, and correlated ops error link', async () => {
    apiMocks.getZeroOutputDiagnostic.mockResolvedValue({
      found: true,
      diagnostic: {
        id: 3,
        usage_log_id: 613074372,
        request_id: 'client:corr-99',
        client_request_id: 'cli-corr-99',
        account_id: 920001,
        group_id: 1,
        model: 'gpt-6.2-sol',
        platform: 'openai',
        phase: 'pre_header_client_cancel',
        request_written: true,
        upstream_status: 200,
        upstream_request_id: 'demo-upstream-alpha-99',
        upstream_headers: { 'x-request-id': 'demo-upstream-alpha-99' },
        upstream_body_snippet: ': keepalive\n',
        body_bytes_total: 12,
        body_truncated: false,
        sse_event_count: 1,
        last_sse_event_type: 'response.relay_ready',
        response_bytes: 12,
        downstream_bytes: 12,
        duration_ms: 2150,
        error_summary: 'context canceled',
        upstream_progress: 'none',
        vendor_fingerprint: 'new-api',
        waive_reason: 'client_cancel_before_accepted',
        pre_waive_cost: 0.0185,
        stop_reason: 'client_disconnect',
        delivered_content_bytes: 0,
        raw_usage_json: { input_tokens: 1448, output_tokens: 0 },
        created_at: '2026-12-10T10:00:00Z',
      },
    })

    const wrapper = mount(UsageZeroOutputDiagnosticModal, {
      props: { show: true, row: { ...sampleRow, actual_cost: 0 } },
      global: { stubs: { BaseDialog: BaseDialogStub } },
    })
    await flushPromises()

    expect(wrapper.get('[data-testid="zero-output-diag-progress-badge"]').text()).toContain(
      'admin.usage.zeroOutputDiag.progress.none',
    )
    expect(wrapper.get('[data-testid="zero-output-diag-vendor-badge"]').text()).toBe('new-api')
    expect(wrapper.get('[data-testid="zero-output-diag-cost-comparison"]').text()).toContain('$0.018500')
    expect(wrapper.get('[data-testid="zero-output-diag-waive-reason"]').text()).toContain('client_cancel_before_accepted')
    expect(wrapper.get('[data-testid="zero-output-diag-stop-reason"]').text()).toContain('client_disconnect')
    expect(wrapper.get('[data-testid="zero-output-diag-delivered-bytes"]').text()).toContain('0 B')

    expect(wrapper.find('[data-testid="zero-output-diag-raw-usage-json"]').exists()).toBe(false)
    await wrapper.get('[data-testid="zero-output-diag-raw-usage-toggle"]').trigger('click')
    expect(wrapper.get('[data-testid="zero-output-diag-raw-usage-json"]').text()).toContain('"input_tokens": 1448')

    await wrapper.get('[data-testid="zero-output-diag-view-ops-errors"]').trigger('click')
    expect(wrapper.emitted('viewOpsErrors')).toEqual([['cli-corr-99']])

    wrapper.unmount()
  })
})
