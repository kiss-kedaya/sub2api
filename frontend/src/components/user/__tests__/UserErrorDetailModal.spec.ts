import { enableAutoUnmount, flushPromises, mount } from '@vue/test-utils'
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest'
import UserErrorDetailModal from '../UserErrorDetailModal.vue'

const { getDetail } = vi.hoisted(() => ({ getDetail: vi.fn() }))
vi.mock('@/api/usage', () => ({ getMyErrorDetail: getDetail }))
vi.mock('@/utils/format', () => ({ formatDateTime: (value: string) => value }))
vi.mock('vue-i18n', () => ({ useI18n: () => ({ t: (key: string) => key }) }))
enableAutoUnmount(afterEach)
beforeEach(() => { getDetail.mockReset(); vi.spyOn(console, 'error').mockImplementation(() => {}) })
afterEach(() => vi.restoreAllMocks())
function deferred() {
  let resolve!: (value: unknown) => void
  let reject!: (error: Error) => void
  const promise = new Promise((res, rej) => { resolve = res; reject = rej })
  return { promise, resolve, reject }
}
const detail = (model: string) => ({ model, status_code: 500, category: 'upstream', created_at: '2026-09-20' })
async function open() {
  const wrapper = mount(UserErrorDetailModal, {
    props: { show: false, errorId: 1 },
    global: { stubs: { BaseDialog: { props: ['show'], template: '<div v-if="show"><slot /></div>' } } },
  })
  await wrapper.setProps({ show: true })
  return wrapper
}

describe('user error detail requests', () => {
  it('keeps the newer detail when an earlier request finishes last', async () => {
    const old = deferred(); const current = deferred()
    getDetail.mockReturnValueOnce(old.promise).mockReturnValueOnce(current.promise)
    const wrapper = await open()
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true, errorId: 2 })
    current.resolve(detail('current-model')); await flushPromises()
    old.resolve(detail('old-model')); await flushPromises()
    expect(wrapper.text()).toContain('current-model')
    expect(wrapper.text()).not.toContain('old-model')
  })

  it('keeps loading until the current request settles', async () => {
    const old = deferred(); const current = deferred()
    getDetail.mockReturnValueOnce(old.promise).mockReturnValueOnce(current.promise)
    const wrapper = await open()
    await wrapper.setProps({ errorId: 2 })
    old.resolve(detail('old-model')); await flushPromises()
    expect(wrapper.find('.animate-spin').exists()).toBe(true)
    current.resolve(detail('current-model')); await flushPromises()
    expect(wrapper.find('.animate-spin').exists()).toBe(false)
    expect(wrapper.text()).toContain('current-model')
  })

  it('ignores an obsolete failure, including when reopening the same record', async () => {
    const old = deferred()
    getDetail.mockReturnValueOnce(old.promise).mockResolvedValueOnce(detail('current-model'))
    const wrapper = await open()
    await wrapper.setProps({ show: false })
    await wrapper.setProps({ show: true }); await flushPromises()
    old.reject(new Error('obsolete')); await flushPromises()
    expect(wrapper.text()).toContain('current-model')
    expect(wrapper.text()).not.toContain('usage.errors.detail.loadFailed')
  })

  it('still reports a failure for the current record', async () => {
    getDetail.mockRejectedValueOnce(new Error('current failure'))
    const wrapper = await open(); await flushPromises()
    expect(wrapper.text()).toContain('usage.errors.detail.loadFailed')
    expect(wrapper.find('.animate-spin').exists()).toBe(false)
  })

  it('uses dvh and wrap-anywhere for the error response body', async () => {
    getDetail.mockResolvedValueOnce({ ...detail('claude-sonnet-4-5'), error_body: 'long_error_body_token', message: 'msg' })
    const wrapper = await open(); await flushPromises()
    const pre = wrapper.get('pre')
    expect(pre.classes()).toContain('max-h-[40dvh]')
    expect(pre.classes()).toContain('wrap-anywhere')
    expect(pre.classes()).not.toContain('max-h-[40vh]')
    expect(pre.classes()).not.toContain('break-all')
  })

  it('displays user-disconnected status, category, and message for 499 details even when message is empty', async () => {
    getDetail.mockResolvedValueOnce({
      ...detail('claude-opus-4-5'),
      status_code: 499,
      category: 'upstream',
      message: '',
    })
    const wrapper = await open(); await flushPromises()
    expect(wrapper.text()).toContain('usage.errors.status499Badge')
    expect(wrapper.text()).toContain('usage.errors.categories.client_disconnected')
    expect(wrapper.text()).toContain('usage.errors.status499Label')
    expect(wrapper.text()).not.toContain('usage.errors.categories.upstream')
  })

  it('supports custom fetchDetailFn and shows self-operated metadata only when is_self_operated is true', async () => {
    const customFetch = vi.fn().mockResolvedValueOnce({
      ...detail('claude-sonnet-4-5'),
      user_email: 'buyer@sub.example',
      request_id: 'req-self-9',
      duration_ms: 345,
      is_self_operated: true,
      account_id: 88,
      account_name: 'Own Account A',
      upstream_model: 'claude-sonnet-4-5-upstream',
      upstream_request_id: 'up-req-9',
      provider_error_code: 'overloaded_error',
      network_error_type: 'timeout',
    })
    const wrapper = mount(UserErrorDetailModal, {
      props: {
        show: false,
        errorId: 9,
        fetchDetailFn: customFetch,
        extraLabels: {
          user: 'User',
          requestId: 'Request ID',
          duration: 'Duration',
          accountSection: 'Own Channel Diagnostics',
          accountName: 'Upstream Account',
        },
      },
      global: { stubs: { BaseDialog: { props: ['show'], template: '<div v-if="show"><slot /></div>' } } },
    })
    await wrapper.setProps({ show: true })
    await flushPromises()
    expect(customFetch).toHaveBeenCalledWith(9)
    expect(getDetail).not.toHaveBeenCalled()
    expect(wrapper.find('[data-testid="error-detail-self-operated-meta"]').exists()).toBe(true)
    expect(wrapper.text()).toContain('Own Account A')
    expect(wrapper.text()).toContain('up-req-9')
    expect(wrapper.text()).toContain('buyer@sub.example')

    // Distributed row (is_self_operated = false) hides the metadata section
    customFetch.mockResolvedValueOnce({
      ...detail('claude-sonnet-4-5'),
      is_self_operated: false,
      account_name: 'should-not-render',
    })
    await wrapper.setProps({ errorId: 10 })
    await flushPromises()
    expect(wrapper.find('[data-testid="error-detail-self-operated-meta"]').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('should-not-render')
  })

  it('fetches exact retry attempt detail when attempt prop changes and supports 1-click copy', async () => {
    const writeText = vi.fn().mockResolvedValue(undefined)
    Object.defineProperty(window, 'isSecureContext', { value: true, configurable: true })
    Object.defineProperty(navigator, 'clipboard', { value: { writeText }, configurable: true })

    getDetail
      .mockResolvedValueOnce({
        ...detail('claude-sonnet-4-5'),
        id: 9001,
        request_id: 'req_retry_9001',
        key_name: 'prod-token',
        group_name: 'Claude Pro',
        client_ip: '203.0.113.42',
        duration_ms: 420,
        status_code: 429,
        category: 'rate_limit',
        message: 'Number of request tokens has exceeded your rate limit',
        error_body: '{"error":{"type":"rate_limit_error","message":"Number of request tokens has exceeded your rate limit"}}',
        attempt_index: 1,
        attempt_total: 2,
      })
      .mockResolvedValueOnce({
        ...detail('claude-sonnet-4-5'),
        id: 9001,
        request_id: 'req_retry_9001',
        key_name: 'prod-token',
        group_name: 'Claude Pro',
        client_ip: '203.0.113.42',
        duration_ms: 1000,
        status_code: 400,
        category: 'invalid_request',
        message: 'invalid request',
        error_body: '',
        attempt_index: 2,
        attempt_total: 2,
      })

    const wrapper = mount(UserErrorDetailModal, {
      props: { show: false, errorId: 9001, attempt: 1 },
      global: { stubs: { BaseDialog: { props: ['show'], template: '<div v-if="show"><slot /></div>' } } },
    })
    await wrapper.setProps({ show: true })
    await flushPromises()

    expect(getDetail).toHaveBeenNthCalledWith(1, 9001, 1)
    expect(wrapper.find('[data-testid="detail-error-badge"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="detail-retry-attempt-badge"]').exists()).toBe(true)
    expect(wrapper.find('[data-testid="detail-request-id"]').text()).toBe('req_retry_9001')
    expect(wrapper.find('[data-testid="detail-duration"]').text()).toBe('420ms')
    expect(wrapper.text()).toContain('prod-token')
    expect(wrapper.text()).toContain('Claude Pro')
    expect(wrapper.text()).toContain('203.0.113.42')

    // Copy request_id and error content.
    await wrapper.get('[data-testid="copy-request-id-btn"]').trigger('click')
    await flushPromises()
    expect(writeText).toHaveBeenCalledWith('req_retry_9001')

    await wrapper.get('[data-testid="copy-error-content-btn"]').trigger('click')
    await flushPromises()
    expect(writeText).toHaveBeenLastCalledWith(expect.stringContaining('Number of request tokens has exceeded your rate limit'))

    // Switching attempt on the same errorId re-fetches attempt 2 and falls back to status_code=400, message when error_body is empty.
    await wrapper.setProps({ attempt: 2 })
    await flushPromises()
    expect(getDetail).toHaveBeenNthCalledWith(2, 9001, 2)
    expect(wrapper.find('[data-testid="detail-duration"]').text()).toBe('1.0s')
    expect(wrapper.get('pre').text()).toBe('status_code=400, invalid request')
  })

  it('resets loading immediately when closed while a fetch is still in flight', async () => {
    const pending = deferred()
    getDetail.mockReturnValueOnce(pending.promise)
    const wrapper = await open()
    expect(wrapper.find('.animate-spin').exists()).toBe(true)

    // Close modal before the request settles.
    await wrapper.setProps({ show: false })
    pending.resolve(detail('late-model'))
    await flushPromises()

    // Reopen with errorId=null so no new fetch starts: loading must not stay stuck true.
    await wrapper.setProps({ show: true, errorId: null })
    expect(wrapper.find('.animate-spin').exists()).toBe(false)
    expect(wrapper.text()).not.toContain('late-model')
  })
})
