import { describe, it, expect, vi, beforeEach } from 'vitest'
import { mount, flushPromises } from '@vue/test-utils'
import { createPinia, setActivePinia } from 'pinia'

const apiMocks = vi.hoisted(() => ({
  showError: vi.fn(),
  getPlatformQuotas: vi.fn(),
  updatePlatformQuotas: vi.fn(),
  resetPlatformQuotaWindow: vi.fn(),
  listByUser: vi.fn(),
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    users: {
      getPlatformQuotas: apiMocks.getPlatformQuotas,
      updatePlatformQuotas: apiMocks.updatePlatformQuotas,
      resetPlatformQuotaWindow: apiMocks.resetPlatformQuotaWindow,
    },
    subscriptions: {
      listByUser: apiMocks.listByUser,
    },
  },
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError: apiMocks.showError,
    showSuccess: vi.fn(),
  }),
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, string>) => {
        if (params) {
          return key.replace(/\{(\w+)\}/g, (_, k) => params[k] ?? '')
        }
        return key
      },
    }),
  }
})

vi.mock('@/components/common/BaseDialog.vue', () => ({
  default: {
    name: 'BaseDialog',
    props: ['show', 'title', 'width', 'help'],
    template: '<div v-if="show" :data-help="help"><slot /><slot name="footer" /></div>',
  },
}))

const confirmMock = vi.hoisted(() => vi.fn())
vi.mock('@/composables/useConfirmation', () => ({ confirm: confirmMock }))

import UserPlatformQuotaModal from '../UserPlatformQuotaModal.vue'
import type { UserSubscription } from '@/types'

function makeUser(overrides: { subscriptions?: UserSubscription[] } = {}) {
  return { id: 99, email: 'u@example.com', ...overrides } as any
}

/** 挂载并触发 show：false → true，确保 watch 被激活 */
async function mountAndOpen(extraProps: Record<string, unknown> = {}) {
  const w = mount(UserPlatformQuotaModal, {
    props: { show: false, user: makeUser(), ...extraProps },
  })
  await w.setProps({ show: true })
  await flushPromises()
  return w
}

beforeEach(() => {
  setActivePinia(createPinia())
  vi.clearAllMocks()
  apiMocks.getPlatformQuotas.mockResolvedValue({ platform_quotas: [] })
  apiMocks.listByUser.mockResolvedValue([])
  apiMocks.updatePlatformQuotas.mockResolvedValue({ platform_quotas: [] })
  apiMocks.resetPlatformQuotaWindow.mockResolvedValue({ platform_quotas: [] })
})

describe('UserPlatformQuotaModal', () => {
  it.each([0, 4, 14])('does not turn a negative limit in input %s into unlimited', async (index) => {
    const w = await mountAndOpen()
    await w.findAll('input[type=number]')[index].setValue('-1')
    await w.findAll('button').find(b => b.text() === 'admin.users.platformQuota.save')!.trigger('click')
    await flushPromises()
    expect(apiMocks.updatePlatformQuotas).not.toHaveBeenCalled()
    expect(apiMocks.showError).toHaveBeenCalledWith('admin.users.platformQuota.invalidNumber')
    expect(w.emitted('success')).toBeUndefined()
    w.unmount()
  })

  it.each([['0', 0], ['', null]])('preserves the meaning of a limit entered as %j', async (input, expected) => {
    const w = await mountAndOpen()
    await w.findAll('input[type=number]')[0].setValue(input)
    await w.findAll('button').find(b => b.text() === 'admin.users.platformQuota.save')!.trigger('click')
    await flushPromises()
    expect(apiMocks.updatePlatformQuotas).toHaveBeenCalledTimes(1)
    expect(apiMocks.updatePlatformQuotas.mock.calls[0][1][0].daily_limit_usd).toBe(expected)
    w.unmount()
  })

  it('挂载并 show=true 时调用 getPlatformQuotas', async () => {
    await mountAndOpen()
    expect(apiMocks.getPlatformQuotas).toHaveBeenCalledWith(99, expect.objectContaining({ signal: expect.any(AbortSignal) }))
  })

  it('空数据渲染全部 12 个 platform 行', async () => {
    const w = await mountAndOpen()
    const html = w.html()
    expect(html).toContain('anthropic')
    expect(html).toContain('openai')
    expect(html).toContain('gemini')
    expect(html).toContain('antigravity')
    expect(html).toContain('grok')
    expect(html).toContain('typesafe')
  })

  it('已有数据正确填充 limit input', async () => {
    apiMocks.getPlatformQuotas.mockResolvedValueOnce({
      platform_quotas: [
        { platform: 'anthropic', daily_limit_usd: 10, weekly_limit_usd: null, monthly_limit_usd: null,
          daily_usage_usd: 3.2, weekly_usage_usd: 0, monthly_usage_usd: 0 },
      ],
    })
    const w = await mountAndOpen()
    const inputs = w.findAll('input[type=number]')
    // 12 platforms × 3 windows = 36 inputs
    expect(inputs.length).toBe(36)
    // 第一个 input 是 anthropic.daily = 10
    expect((inputs[0].element as HTMLInputElement).value).toBe('10')
  })

  it('保存提交完整 12 platform payload', async () => {
    apiMocks.getPlatformQuotas.mockResolvedValueOnce({
      platform_quotas: [
        { platform: 'openai', daily_limit_usd: null, weekly_limit_usd: 20, monthly_limit_usd: null,
          daily_usage_usd: 0, weekly_usage_usd: 0, monthly_usage_usd: 0 },
      ],
    })
    const w = await mountAndOpen()
    // 找到「保存」按钮（包含中文「保存」字样的按钮）
    const buttons = w.findAll('button')
    const saveBtn = buttons.find((b) => b.text() === 'admin.users.platformQuota.save')
    expect(saveBtn).toBeTruthy()
    await saveBtn!.trigger('click')
    await flushPromises()
    expect(apiMocks.updatePlatformQuotas).toHaveBeenCalledTimes(1)
    const [uid, payload] = apiMocks.updatePlatformQuotas.mock.calls[0]
    expect(uid).toBe(99)
    expect(payload).toHaveLength(12) // 12 platforms always submitted
    const openai = payload.find((p: any) => p.platform === 'openai')
    expect(openai.weekly_limit_usd).toBe(20)
  })

  it('全部清空把所有 limit 置 null（确认通过）', async () => {
    confirmMock.mockResolvedValue(true)
    apiMocks.getPlatformQuotas.mockResolvedValueOnce({
      platform_quotas: [
        { platform: 'anthropic', daily_limit_usd: 10, weekly_limit_usd: 50, monthly_limit_usd: 100,
          daily_usage_usd: 0, weekly_usage_usd: 0, monthly_usage_usd: 0 },
      ],
    })
    const w = await mountAndOpen()
    const buttons = w.findAll('button')
    const clearBtn = buttons.find((b) => b.text() === 'admin.users.platformQuota.clearAll')
    expect(clearBtn).toBeTruthy()
    await clearBtn!.trigger('click')
    await flushPromises()
    expect(confirmMock).toHaveBeenCalledTimes(1)
    const inputs = w.findAll('input[type=number]')
    for (const inp of inputs) {
      expect((inp.element as HTMLInputElement).value).toBe('')
    }
  })

  it('全部清空 confirm 取消则保持原值', async () => {
    confirmMock.mockResolvedValue(false)
    apiMocks.getPlatformQuotas.mockResolvedValueOnce({
      platform_quotas: [
        { platform: 'anthropic', daily_limit_usd: 10, weekly_limit_usd: 50, monthly_limit_usd: 100,
          daily_usage_usd: 0, weekly_usage_usd: 0, monthly_usage_usd: 0 },
      ],
    })
    const w = await mountAndOpen()
    const clearBtn = w.findAll('button').find((b) => b.text() === 'admin.users.platformQuota.clearAll')
    await clearBtn!.trigger('click')
    await flushPromises()
    expect(confirmMock).toHaveBeenCalledTimes(1)
    // anthropic daily 应保持 10（未被清空）
    const inputs = w.findAll('input[type=number]')
    const dailyVal = (inputs[0].element as HTMLInputElement).value
    expect(dailyVal).toBe('10')
  })

  it('重置按钮 confirm 取消则不调用 API', async () => {
    confirmMock.mockResolvedValue(false)
    const w = await mountAndOpen()
    const resetBtns = w.findAll('button').filter((b) => b.text() === '↻')
    expect(resetBtns.length).toBeGreaterThan(0)
    await resetBtns[0].trigger('click')
    await flushPromises()
    expect(apiMocks.resetPlatformQuotaWindow).not.toHaveBeenCalled()
  })

  it('重置按钮 confirm 确认则调用 API', async () => {
    confirmMock.mockResolvedValue(true)
    const w = await mountAndOpen()
    const resetBtns = w.findAll('button').filter((b) => b.text() === '↻')
    await resetBtns[0].trigger('click') // 第一个是 anthropic.daily
    await flushPromises()
    expect(apiMocks.resetPlatformQuotaWindow).toHaveBeenCalledWith(99, 'anthropic', 'daily')
  })

  describe('subscription warning banner', () => {
    const activeSubscription = {
      id: 1, user_id: 99, group_id: 1, status: 'active',
      starts_at: '2026-01-01T00:00:00Z', expires_at: null,
      daily_usage_usd: 0, weekly_usage_usd: 0, monthly_usage_usd: 0,
      daily_window_start: null, weekly_window_start: null, monthly_window_start: null,
      created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-01T00:00:00Z',
    } as UserSubscription

    it('loads warning data lazily when the quota modal opens', async () => {
      apiMocks.listByUser.mockResolvedValueOnce([activeSubscription])
      const w = mount(UserPlatformQuotaModal, {
        props: { show: false, user: makeUser() },
      })
      expect(apiMocks.listByUser).not.toHaveBeenCalled()
      await w.setProps({ show: true })
      await flushPromises()
      expect(apiMocks.listByUser).toHaveBeenCalledWith(99, expect.objectContaining({ signal: expect.any(AbortSignal) }))
      expect(w.attributes('data-help')).toContain('admin.users.platformQuota.subscriptionWarning')
    })

    it('hides the warning when only expired subscriptions exist', async () => {
      apiMocks.listByUser.mockResolvedValueOnce([{ ...activeSubscription, status: 'expired' }])
      const w = mount(UserPlatformQuotaModal, { props: { show: true, user: makeUser() } })
      await flushPromises()
      expect(w.attributes('data-help')).not.toContain('admin.users.platformQuota.subscriptionWarning')
    })

    it('aborts secondary loads when closed', async () => {
      let capturedSignal: AbortSignal | undefined
      apiMocks.listByUser.mockImplementationOnce((_id: number, options?: { signal?: AbortSignal }) => {
        capturedSignal = options?.signal
        return new Promise(() => {})
      })
      const w = mount(UserPlatformQuotaModal, { props: { show: false, user: makeUser() } })
      await w.setProps({ show: true })
      await flushPromises()
      expect(capturedSignal?.aborted).toBe(false)
      await w.setProps({ show: false })
      expect(capturedSignal?.aborted).toBe(true)
    })
  })
})
