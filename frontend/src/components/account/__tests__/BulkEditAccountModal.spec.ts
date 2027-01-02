import { describe, expect, it, vi, beforeEach } from 'vitest'
import { flushPromises, mount } from '@vue/test-utils'
import { nextTick } from 'vue'
import BulkEditAccountModal from '../BulkEditAccountModal.vue'
import GroupSelector from '@/components/common/GroupSelector.vue'
import ModelWhitelistSelector from '../ModelWhitelistSelector.vue'
import { adminAPI } from '@/api/admin'
import { syncUpstreamModels, update as updateAccount } from '@/api/admin/accounts'

// UCheckbox renders a role="checkbox" button: click only when the state has to change.
async function setChecked(el: { attributes: (name: string) => string | undefined; trigger: (event: string) => Promise<unknown> }, value: boolean) {
  if ((el.attributes('aria-checked') === 'true') !== value) await el.trigger('click')
}
const isChecked = (el: { attributes: (name: string) => string | undefined }) => el.attributes('aria-checked') === 'true'


const { showError, showSuccess, translate } = vi.hoisted(() => ({
  showError: vi.fn(),
  showSuccess: vi.fn(),
  translate: vi.fn((key: string) => key)
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError,
    showSuccess,
    showInfo: vi.fn()
  })
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    accounts: {
      bulkUpdate: vi.fn(),
      checkMixedChannelRisk: vi.fn()
    }
  }
}))

vi.mock('@/api/admin/accounts', () => ({
  getAntigravityDefaultModelMapping: vi.fn(),
  syncUpstreamModels: vi.fn(),
  update: vi.fn()
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: translate
    })
  }
})

function mountModal(extraProps: Record<string, unknown> = {}) {
  return mount(BulkEditAccountModal, {
    props: {
      show: true,
      accountIds: [1, 2],
      selectedPlatforms: ['antigravity'],
      selectedTypes: ['apikey'],
      proxies: [],
      groups: [],
      ...extraProps
    } as any,
    global: {
      stubs: {
        BaseDialog: { template: '<div><slot /><slot name="footer" /></div>' },
        ConfirmDialog: true,
        Select: {
          props: ['modelValue', 'options'],
          emits: ['update:modelValue'],
          template: `
            <select
              v-bind="$attrs"
              :value="modelValue"
              @change="$emit('update:modelValue', $event.target.value)"
            >
              <option v-for="option in options" :key="option.value" :value="option.value">
                {{ option.label }}
              </option>
            </select>
          `
        },
        ProxySelector: true,
        GroupSelector: true,
        Icon: true
      }
    }
  })
}

async function expandAdvancedOptions(wrapper: ReturnType<typeof mountModal>) {
  const trigger = wrapper.get('[data-testid="bulk-edit-advanced-options-toggle"]')
  if (trigger.attributes('aria-expanded') !== 'true') {
    await trigger.trigger('click')
  }
}

async function mountModalExpanded(extraProps: Record<string, unknown> = {}) {
  const wrapper = mountModal(extraProps)
  await expandAdvancedOptions(wrapper)
  return wrapper
}

describe('BulkEditAccountModal', () => {
  beforeEach(() => {
    vi.mocked(adminAPI.accounts.bulkUpdate).mockReset()
    vi.mocked(adminAPI.accounts.checkMixedChannelRisk).mockReset()
    vi.mocked(syncUpstreamModels).mockReset()
    vi.mocked(updateAccount).mockReset()
    showError.mockReset()
    showSuccess.mockReset()
    translate.mockClear()

    vi.mocked(adminAPI.accounts.bulkUpdate).mockResolvedValue({
      success: 2,
      failed: 0,
      results: []
    } as any)
    vi.mocked(adminAPI.accounts.checkMixedChannelRisk).mockResolvedValue({
      has_risk: false
    } as any)
  })

  it('sends zero priority in bulk updates and rejects invalid numeric input', async () => {
    const wrapper = mountModal()
    await setChecked(wrapper.get('#bulk-edit-priority-enabled'), true)
    const priority = wrapper.get<HTMLInputElement>('#bulk-edit-priority')
    expect(priority.attributes('min')).toBe('0')
    expect(priority.attributes('step')).toBe('1')
    await priority.setValue(-1)
    expect(priority.element.checkValidity()).toBe(false)
    await priority.setValue(0.5)
    expect(priority.element.checkValidity()).toBe(false)
    await priority.setValue(0)
    expect(priority.element.checkValidity()).toBe(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith(
      [1, 2], expect.objectContaining({ priority: 0 })
    )
    wrapper.unmount()
  })

  it('批量修改倍率时提示自动同步账号需要先关闭同步', async () => {
    const wrapper = mountModal()

    expect(wrapper.find('[data-testid="bulk-rate-sync-warning"]').exists()).toBe(false)
    await setChecked(wrapper.get('#bulk-edit-rate-multiplier-enabled'), true)

    expect(wrapper.get('[data-testid="bulk-rate-sync-warning"]').text()).toContain(
      'admin.accounts.bulkEdit.rateSyncWarning'
    )
  })

  it('后端拒绝修改同步账号倍率时展示专用错误', async () => {
    vi.mocked(adminAPI.accounts.bulkUpdate).mockRejectedValueOnce({
      status: 409,
      reason: 'UPSTREAM_BILLING_RATE_SYNC_BULK_CONFLICT',
      metadata: { count: '2' },
      message: 'conflict'
    })
    const wrapper = mountModal()

    await setChecked(wrapper.get('#bulk-edit-rate-multiplier-enabled'), true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(showError).toHaveBeenCalledWith('admin.accounts.bulkEdit.rateSyncConflict')
  })

  it('antigravity 白名单包含 Gemini 图片模型且过滤掉普通 GPT 模型', async () => {
    const wrapper = mountModal()
    const selector = wrapper.findComponent(ModelWhitelistSelector)
    expect(selector.exists()).toBe(true)

    await selector.find('div.cursor-pointer').trigger('click')

    expect(wrapper.text()).toContain('gemini-3.1-flash-image')
    expect(wrapper.text()).toContain('gemini-2.5-flash-image')
    expect(wrapper.text()).not.toContain('gpt-5.3-codex')
  })

  it('antigravity 映射预设包含图片映射并过滤 OpenAI 预设', async () => {
    const wrapper = mountModal()

    const mappingTab = wrapper.findAll('button').find((btn) => btn.text().includes('admin.accounts.modelMapping'))
    expect(mappingTab).toBeTruthy()
    await mappingTab!.trigger('click')

    expect(wrapper.text()).toContain('3.1-Flash-Image透传')
    expect(wrapper.text()).toContain('3-Pro-Image→3.1')
    expect(wrapper.text()).not.toContain('GPT-5.3 Codex Spark')
  })

  it('仅勾选模型限制且白名单留空时，应提交空 model_mapping 以支持所有模型', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['anthropic'],
      selectedTypes: ['apikey']
    })

    await setChecked(wrapper.get('#bulk-edit-model-restriction-enabled'), true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      credentials: {
        model_mapping: {}
      }
    })
  })

  it('全部目标为 Grok OAuth 时，官方主机 base_url 作为手动端点切换正常提交', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['grok'],
      selectedTypes: ['oauth']
    })

    await setChecked(wrapper.get('#bulk-edit-base-url-enabled'), true)
    await wrapper.get('#bulk-edit-base-url').setValue('https://api.x.ai/v1')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      credentials: {
        base_url: 'https://api.x.ai/v1'
      }
    })
  })

  it('所选全为 grok 时展示快捷端点，点击后填入并自动勾选 base_url', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['grok'],
      selectedTypes: ['oauth']
    })

    const presets = wrapper.findAll('[data-testid="grok-base-url-preset"]')
    expect(presets.length).toBe(5)

    // 第三个预设为区域 API (us-east-1.api.x.ai/v1)
    await presets[2].trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      credentials: {
        base_url: 'https://us-east-1.api.x.ai/v1'
      }
    })
  })

  it('所选含非 grok 平台时不展示快捷端点', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['grok', 'anthropic'],
      selectedTypes: ['apikey']
    })

    expect(wrapper.findAll('[data-testid="grok-base-url-preset"]').length).toBe(0)
  })

  it('高级选项折叠时延迟挂载，点击展开后渲染内部控件', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })

    expect(wrapper.find('#bulk-edit-openai-passthrough-enabled').exists()).toBe(false)
    await expandAdvancedOptions(wrapper)
    expect(wrapper.find('#bulk-edit-openai-passthrough-enabled').exists()).toBe(true)
  })

  it.each(['kimi', 'zhipu', 'deepseek', 'minimax'])('全部目标为 %s API Key 时展示请求头覆写', async (platform) => {
    const wrapper = await mountModalExpanded({
      selectedPlatforms: [platform],
      selectedTypes: ['apikey']
    })

    expect(wrapper.find('#bulk-edit-header-override-enabled').exists()).toBe(true)
  })

  it.each(['kimi', 'zhipu', 'deepseek', 'minimax'])('目标为 %s OAuth 时不展示请求头覆写', async (platform) => {
    const wrapper = await mountModalExpanded({
      selectedPlatforms: [platform],
      selectedTypes: ['oauth']
    })

    expect(wrapper.find('#bulk-edit-header-override-enabled').exists()).toBe(false)
  })

  it('全部目标为 Grok OAuth 时，第三方 base_url 正常提交', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['grok'],
      selectedTypes: ['oauth']
    })

    await setChecked(wrapper.get('#bulk-edit-base-url-enabled'), true)
    await wrapper.get('#bulk-edit-base-url').setValue('https://relay.example.com/v1')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      credentials: {
        base_url: 'https://relay.example.com/v1'
      }
    })
  })

  it('混合类型选择（含 apikey）时官方主机 base_url 不拦截', async () => {
    const wrapper = mountModal({
      selectedPlatforms: ['grok'],
      selectedTypes: ['apikey', 'oauth']
    })

    await setChecked(wrapper.get('#bulk-edit-base-url-enabled'), true)
    await wrapper.get('#bulk-edit-base-url').setValue('https://api.x.ai/v1')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      credentials: {
        base_url: 'https://api.x.ai/v1'
      }
    })
  })

  it('OpenAI 账号批量编辑可开启自动透传', async () => {
    const wrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await setChecked(wrapper.get('#bulk-edit-openai-passthrough-enabled'), true)
    await wrapper.get('#bulk-edit-openai-passthrough-toggle').trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        openai_passthrough: true
      }
    })
  })

  it('OpenAI OAuth 批量编辑可开启 namespace 摊平兼容开关', async () => {
    const wrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await setChecked(wrapper.get('#bulk-edit-openai-flatten-namespaces-enabled'), true)
    await wrapper.get('#bulk-edit-openai-flatten-namespaces-toggle').trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        openai_responses_flatten_namespaces: true
      }
    })
  })

  it('namespace 摊平开关不对 setup-token 等非 OAuth 选择展示', async () => {
    const wrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth', 'setup-token']
    })

    expect(wrapper.find('#bulk-edit-openai-flatten-namespaces-enabled').exists()).toBe(false)
  })

  it('OpenAI OAuth 批量编辑应提交 OAuth 专属 WS mode 字段（含 http_bridge）', async () => {
    const wrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await setChecked(wrapper.get('#bulk-edit-openai-ws-mode-enabled'), true)
    await wrapper.get('[data-testid="bulk-edit-openai-ws-mode-select"]').setValue('http_bridge')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        openai_oauth_responses_websockets_v2_mode: 'http_bridge',
        openai_oauth_responses_websockets_v2_enabled: true
      }
    })
  })

  it('OpenAI API Key 批量编辑不显示 WS mode 入口', async () => {
    const wrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })

    expect(wrapper.find('#bulk-edit-openai-ws-mode-enabled').exists()).toBe(false)
  })

  it('OpenAI OAuth 批量编辑应提交 codex_cli_only 字段', async () => {
    const wrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await setChecked(wrapper.get('#bulk-edit-openai-codex-cli-only-enabled'), true)
    await wrapper.get('#bulk-edit-openai-codex-cli-only-toggle').trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        codex_cli_only: true
      }
    })
  })

  it('OpenAI OAuth 批量编辑应提交 codex_cli_only_allow_app_server 字段（需同时开启父开关）', async () => {
    const wrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    // 子开关从属于 codex_cli_only：必须同时批量开启父开关才写入
    await setChecked(wrapper.get('#bulk-edit-openai-codex-cli-only-enabled'), true)
    await wrapper.get('#bulk-edit-openai-codex-cli-only-toggle').trigger('click')
    await setChecked(wrapper.get('#bulk-edit-openai-codex-app-server-enabled'), true)
    await wrapper.get('#bulk-edit-openai-codex-app-server-toggle').trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        codex_cli_only: true,
        codex_cli_only_allow_app_server: true
      }
    })
  })

  it('未同时开启父开关时不应写入 codex_cli_only_allow_app_server', async () => {
    const wrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    // 仅开启子开关、不批量设置父开关 codex_cli_only：不应写入孤立字段，也不应调用接口
    await setChecked(wrapper.get('#bulk-edit-openai-codex-app-server-enabled'), true)
    await wrapper.get('#bulk-edit-openai-codex-app-server-toggle').trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).not.toHaveBeenCalled()
  })

  it('OpenAI OAuth / Setup Token 批量编辑应显式提交 codex_request_compression', async () => {
    const wrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth', 'setup-token']
    })

    await setChecked(wrapper.get('#bulk-edit-openai-codex-request-compression-enabled'), true)
    await wrapper.get('#bulk-edit-openai-codex-request-compression-toggle').trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        codex_request_compression: true
      }
    })
  })

  it('OpenAI OAuth 批量编辑关闭 codex_request_compression 时应显式提交 false', async () => {
    const wrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await setChecked(wrapper.get('#bulk-edit-openai-codex-request-compression-enabled'), true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        codex_request_compression: false
      }
    })
  })

  it('OpenAI API Key 批量编辑不展示 codex_request_compression 开关', async () => {
    const wrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })

    expect(wrapper.find('#bulk-edit-openai-codex-request-compression-enabled').exists()).toBe(
      false
    )
  })

  it('OpenAI API Key 批量编辑应提交 API Key 专属 WS mode 字段', async () => {
    const wrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })

    await setChecked(wrapper.get('#bulk-edit-openai-apikey-ws-mode-enabled'), true)
    await wrapper.get('[data-testid="bulk-edit-openai-apikey-ws-mode-select"]').setValue('ctx_pool')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        openai_apikey_responses_websockets_v2_mode: 'ctx_pool',
        openai_apikey_responses_websockets_v2_enabled: true
      }
    })
  })

  it('OpenAI 支持类型展示长上下文设置，混合平台隐藏全部新增设置', async () => {
    for (const selectedTypes of [['oauth'], ['setup-token'], ['apikey'], ['oauth', 'setup-token', 'apikey']]) {
      const wrapper = await mountModalExpanded({
        selectedPlatforms: ['openai'],
        selectedTypes
      })
      expect(wrapper.find('#bulk-edit-openai-long-context-billing-enabled').exists()).toBe(true)
      wrapper.unmount()
    }

    const mixed = await mountModalExpanded({
      selectedPlatforms: ['openai', 'anthropic'],
      selectedTypes: ['apikey']
    })
    expect(mixed.find('#bulk-edit-openai-long-context-billing-enabled').exists()).toBe(false)
    expect(mixed.find('#bulk-edit-openai-endpoint-capabilities-enabled').exists()).toBe(false)
    expect(mixed.find('#bulk-edit-openai-responses-mode-enabled').exists()).toBe(false)
  })

  it('端点能力与 Responses 路由仅对全部 OpenAI API Key 目标展示', async () => {
    const apiKey = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })
    expect(apiKey.find('#bulk-edit-openai-endpoint-capabilities-enabled').exists()).toBe(true)
    expect(apiKey.find('#bulk-edit-openai-responses-mode-enabled').exists()).toBe(true)
    apiKey.unmount()

    const oauth = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })
    expect(oauth.find('#bulk-edit-openai-endpoint-capabilities-enabled').exists()).toBe(false)
    expect(oauth.find('#bulk-edit-openai-responses-mode-enabled').exists()).toBe(false)
  })

  it('长上下文设置独立启用并提交布尔值', async () => {
    const enabledWrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await setChecked(enabledWrapper.get('#bulk-edit-openai-long-context-billing-enabled'), true)
    await enabledWrapper.get('[data-testid="bulk-edit-openai-long-context-billing-toggle"]').trigger('click')
    await enabledWrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenLastCalledWith([1, 2], {
      extra: { openai_long_context_billing_enabled: true }
    })
    enabledWrapper.unmount()

    vi.mocked(adminAPI.accounts.bulkUpdate).mockClear()
    const disabledWrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['setup-token']
    })
    await setChecked(disabledWrapper.get('#bulk-edit-openai-long-context-billing-enabled'), true)
    await disabledWrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: { openai_long_context_billing_enabled: false }
    })
  })

  it('生图尺寸档位独立启用，全选时提交空列表表示不限', async () => {
    const restricted = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth', 'apikey']
    })
    await setChecked(restricted.get('#bulk-edit-openai-image-size-tiers-enabled'), true)
    await setChecked(restricted.get('[data-testid="bulk-edit-openai-image-size-tier-4K"]'), false)
    await restricted.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenLastCalledWith([1, 2], {
      extra: { openai_image_size_tiers: ['1K', '2K'] }
    })
    restricted.unmount()

    vi.mocked(adminAPI.accounts.bulkUpdate).mockClear()
    const unrestricted = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })
    await setChecked(unrestricted.get('#bulk-edit-openai-image-size-tiers-enabled'), true)
    await unrestricted.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: { openai_image_size_tiers: [] }
    })
    unrestricted.unmount()

    const mixed = await mountModalExpanded({
      selectedPlatforms: ['openai', 'anthropic'],
      selectedTypes: ['apikey']
    })
    expect(mixed.find('#bulk-edit-openai-image-size-tiers-enabled').exists()).toBe(false)
  })

  it('端点能力默认值提交 null，表示恢复两个默认端点', async () => {
    const wrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })

    await setChecked(wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled'), true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      credentials: { openai_capabilities: null }
    })
  })

  it('Responses 路由独立启用，auto 提交 null，强制模式提交明确值', async () => {
    const autoWrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })
    await setChecked(autoWrapper.get('#bulk-edit-openai-responses-mode-enabled'), true)
    await autoWrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenLastCalledWith([1, 2], {
      extra: { openai_responses_mode: null }
    })
    autoWrapper.unmount()

    vi.mocked(adminAPI.accounts.bulkUpdate).mockClear()
    const forcedWrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })
    await setChecked(forcedWrapper.get('#bulk-edit-openai-responses-mode-enabled'), true)
    await forcedWrapper.get('[data-testid="bulk-edit-openai-responses-mode-select"]').setValue('force_responses')
    await forcedWrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: { openai_responses_mode: 'force_responses' }
    })
  })

  it('仅启用 Embeddings 时恢复 Responses 自动模式并精确提交联动字段', async () => {
    const wrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })

    await setChecked(wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled'), true)
    await setChecked(wrapper.get('#bulk-edit-openai-responses-mode-enabled'), true)
    await wrapper.get('[data-testid="bulk-edit-openai-responses-mode-select"]').setValue('force_chat_completions')
    await setChecked(wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-chat_completions"]'), false)

    expect((wrapper.get('[data-testid="bulk-edit-openai-responses-mode-select"]').element as HTMLSelectElement).value)
      .toBe('auto')
    expect(wrapper.find('[data-testid="bulk-edit-openai-responses-mode-not-applicable"]').exists()).toBe(true)

    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      credentials: { openai_capabilities: ['embeddings'] },
      extra: { openai_responses_mode: null }
    })
  })

  it('关闭端点能力修改后 Responses 路由恢复独立可编辑', async () => {
    const wrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })

    await setChecked(wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled'), true)
    await setChecked(wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-chat_completions"]'), false)
    await setChecked(wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled'), false)
    await setChecked(wrapper.get('#bulk-edit-openai-responses-mode-enabled'), true)

    const select = wrapper.get('[data-testid="bulk-edit-openai-responses-mode-select"]')
    expect(select.attributes('disabled')).toBeUndefined()
    await select.setValue('force_responses')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: { openai_responses_mode: 'force_responses' }
    })
  })

  it('目标变化后不提交已经隐藏的 OpenAI 设置', async () => {
    const wrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })

    await setChecked(wrapper.get('#bulk-edit-openai-long-context-billing-enabled'), true)
    await setChecked(wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled'), true)
    await setChecked(wrapper.get('#bulk-edit-openai-responses-mode-enabled'), true)
    await wrapper.setProps({ selectedPlatforms: ['anthropic'], selectedTypes: ['apikey'] })
    await setChecked(wrapper.get('#bulk-edit-status-enabled'), true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      status: 'active'
    })
  })

  it('至少保留一个端点能力', async () => {
    const wrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })
    await setChecked(wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled'), true)
    await setChecked(wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-chat_completions"]'), false)
    await setChecked(wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-embeddings"]'), false)

    expect(isChecked(wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-embeddings"]')))
      .toBe(true)
  })

  it('关闭弹窗后重置新增设置的启用状态和值', async () => {
    const wrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })
    await setChecked(wrapper.get('#bulk-edit-openai-long-context-billing-enabled'), true)
    await wrapper.get('[data-testid="bulk-edit-openai-long-context-billing-toggle"]').trigger('click')
    await setChecked(wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled'), true)
    await setChecked(wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-chat_completions"]'), false)
    await setChecked(wrapper.get('#bulk-edit-openai-responses-mode-enabled'), true)

    await wrapper.setProps({ show: false })
    await nextTick()

    expect(isChecked(wrapper.get('#bulk-edit-openai-long-context-billing-enabled'))).toBe(false)
    expect(wrapper.get('[data-testid="bulk-edit-openai-long-context-billing-toggle"]').attributes('aria-checked')).toBe('false')
    expect(isChecked(wrapper.get('#bulk-edit-openai-endpoint-capabilities-enabled'))).toBe(false)
    expect(isChecked(wrapper.get('[data-testid="bulk-edit-openai-endpoint-capability-chat_completions"]'))).toBe(true)
    expect((wrapper.get('[data-testid="bulk-edit-openai-responses-mode-select"]').element as HTMLSelectElement).value).toBe('auto')
  })

  it('筛选全量模式固定展示影子继承说明并按 filters 提交', async () => {
    const wrapper = await mountModalExpanded({
      accountIds: [],
      selectedPlatforms: [],
      selectedTypes: [],
      target: {
        mode: 'filtered',
        filters: { platform: 'openai', type: 'oauth', status: 'active' },
        previewCount: 20,
        selectedPlatforms: ['openai'],
        selectedTypes: ['oauth']
      }
    })

    expect(wrapper.get('[data-testid="bulk-edit-openai-long-context-shadow-hint"]').text())
      .toContain('admin.accounts.bulkEdit.longContextShadowHint')
    await setChecked(wrapper.get('#bulk-edit-openai-long-context-billing-enabled'), true)
    await wrapper.get('[data-testid="bulk-edit-openai-long-context-billing-toggle"]').trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith({
      filters: { platform: 'openai', type: 'oauth', status: 'active' },
      extra: { openai_long_context_billing_enabled: true }
    })
  })

  it('成功响应包含影子继承数量时展示专用提示', async () => {
    vi.mocked(adminAPI.accounts.bulkUpdate).mockResolvedValueOnce({
      success: 2,
      failed: 0,
      long_context_inherited_count: 1,
      results: []
    } as any)
    const wrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })
    await setChecked(wrapper.get('#bulk-edit-openai-long-context-billing-enabled'), true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(showSuccess).toHaveBeenCalledWith('admin.accounts.bulkEdit.successWithInherited')
    expect(translate).toHaveBeenCalledWith('admin.accounts.bulkEdit.successWithInherited', {
      count: 2,
      inherited: 1
    })
  })

  it('部分成功且包含影子继承数量时展示组合提示', async () => {
    vi.mocked(adminAPI.accounts.bulkUpdate).mockResolvedValueOnce({
      success: 1,
      failed: 1,
      long_context_inherited_count: 1,
      results: []
    } as any)
    const wrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })
    await setChecked(wrapper.get('#bulk-edit-openai-long-context-billing-enabled'), true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(showError).toHaveBeenCalledWith('admin.accounts.bulkEdit.partialSuccessWithInherited')
    expect(translate).toHaveBeenCalledWith('admin.accounts.bulkEdit.partialSuccessWithInherited', {
      success: 1,
      failed: 1,
      inherited: 1
    })
  })

  it('全影子长上下文错误使用专用提示并保持弹窗打开', async () => {
    vi.mocked(adminAPI.accounts.bulkUpdate).mockRejectedValueOnce({
      status: 400,
      reason: 'OPENAI_LONG_CONTEXT_PARENT_REQUIRED',
      message: 'select parent'
    })
    const wrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })
    await setChecked(wrapper.get('#bulk-edit-openai-long-context-billing-enabled'), true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(showError).toHaveBeenCalledWith('admin.accounts.bulkEdit.longContextParentRequired')
    expect(wrapper.emitted('close')).toBeUndefined()
  })

  it('OpenAI API Key 批量编辑可统一开启上游倍率自动探测', async () => {
    const wrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })

    await setChecked(wrapper.get('#bulk-edit-upstream-billing-auto-probe-enabled'), true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      upstream_billing_probe_enabled: true
    })
  })

  it('非 OpenAI 平台的 API Key 批量编辑同样可开启上游倍率自动探测', async () => {
    // 探测已放宽到全部 API-key 平台，混合平台选择只要求类型全为 apikey。
    const wrapper = await mountModalExpanded({
      selectedPlatforms: ['grok', 'anthropic'],
      selectedTypes: ['apikey']
    })

    await setChecked(wrapper.get('#bulk-edit-upstream-billing-auto-probe-enabled'), true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      upstream_billing_probe_enabled: true
    })
  })

  it('OpenAI API Key 批量编辑可统一关闭上游倍率自动探测', async () => {
    const wrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })

    await setChecked(wrapper.get('#bulk-edit-upstream-billing-auto-probe-enabled'), true)
    await wrapper.get('[data-testid="bulk-edit-upstream-billing-auto-probe-select"]').setValue('disabled')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      upstream_billing_probe_enabled: false
    })
  })

  it('非 OpenAI API Key 目标不显示上游倍率自动探测批量开关', async () => {
    const wrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    expect(wrapper.find('#bulk-edit-upstream-billing-auto-probe-enabled').exists()).toBe(false)
  })

  it('筛选结果批量编辑可统一开启上游倍率自动探测', async () => {
    const wrapper = await mountModalExpanded({
      accountIds: [],
      selectedPlatforms: [],
      selectedTypes: [],
      target: {
        mode: 'filtered',
        filters: { platform: 'openai', type: 'apikey', status: 'active' },
        previewCount: 20,
        selectedPlatforms: ['openai'],
        selectedTypes: ['apikey']
      }
    })

    await setChecked(wrapper.get('#bulk-edit-upstream-billing-auto-probe-enabled'), true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith({
      filters: { platform: 'openai', type: 'apikey', status: 'active' },
      upstream_billing_probe_enabled: true
    })
  })

  it('筛选 OpenAI 账号批量编辑应提交 Compact 模式和专属模型映射', async () => {
    const wrapper = await mountModalExpanded({
      accountIds: [],
      selectedPlatforms: [],
      selectedTypes: [],
      target: {
        mode: 'filtered',
        filters: { platform: 'openai' },
        previewCount: 12,
        selectedPlatforms: ['openai'],
        selectedTypes: ['oauth', 'apikey']
      }
    })

    await setChecked(wrapper.get('#bulk-edit-openai-compact-mode-enabled'), true)
    await wrapper.get('[data-testid="bulk-edit-openai-compact-mode-select"]').setValue('force_on')
    await setChecked(wrapper.get('#bulk-edit-openai-compact-model-mapping-enabled'), true)
    await wrapper.get('[data-testid="bulk-edit-openai-compact-model-mapping-add"]').trigger('click')
    const inputs = wrapper.findAll('[data-testid="bulk-edit-openai-compact-model-mapping-input"]')
    await inputs[0].setValue('gpt-5.4')
    await inputs[1].setValue('gpt-5.4-openai-compact')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith({
      filters: { platform: 'openai' },
      extra: {
        openai_compact_mode: 'force_on'
      },
      credentials: {
        compact_model_mapping: {
          'gpt-5.4': 'gpt-5.4-openai-compact'
        }
      }
    })
  })

  it('OpenAI 账号批量编辑可关闭自动透传', async () => {
    const wrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['apikey']
    })

    await setChecked(wrapper.get('#bulk-edit-openai-passthrough-enabled'), true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        openai_passthrough: false,
        openai_oauth_passthrough: false
      }
    })
  })

  it('开启 OpenAI 自动透传时不再同时提交模型限制', async () => {
    const wrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await setChecked(wrapper.get('#bulk-edit-openai-passthrough-enabled'), true)
    await wrapper.get('#bulk-edit-openai-passthrough-toggle').trigger('click')
    await setChecked(wrapper.get('#bulk-edit-model-restriction-enabled'), true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        openai_passthrough: true
      }
    })
    expect(wrapper.text()).toContain('admin.accounts.openai.modelRestrictionDisabledByPassthrough')
  })

  it('filtered-results 模式下应提交 filters 而不是 account_ids', async () => {
    const wrapper = mountModal({
      accountIds: [],
      target: {
        mode: 'filtered',
        filters: {
          platform: 'openai',
          type: 'oauth',
          status: 'active',
          group: '12',
          search: 'bulk-target',
          privacy_mode: 'training_set_cf_blocked'
        },
        previewCount: 5,
        selectedPlatforms: ['openai'],
        selectedTypes: ['oauth']
      }
    })

    await setChecked(wrapper.get('#bulk-edit-status-enabled'), true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith({
      filters: {
        platform: 'openai',
        type: 'oauth',
        status: 'active',
        group: '12',
        search: 'bulk-target',
        privacy_mode: 'training_set_cf_blocked'
      },
      status: 'active'
    })
  })
  // issue #6327：批量编辑无法把 Codex 指纹收敛关掉。
  //
  // 批量更新走 JSONB 顶层合并（extra = COALESCE(extra,'{}') || payload），删掉 payload
  // 里的键只表示「本次不更新该键」，清不掉账号已有的 device/session/full；而且只删不写会让
  // payload 退化成 {extra:{}}，被后端 len(req.Extra) > 0 判为空更新直接 400
  // "No updates provided"。Create/Edit 那两个表单能删键，是因为它们提交完整 extra 对象、
  // 后端整体 SetExtra 覆盖——两种持久化语义不能共用同一套写法。
  it('OpenAI OAuth 批量编辑选择「关闭」时应显式提交 codex_fingerprint_mode=off（issue #6327）', async () => {
    const wrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    // 下拉框默认就是 off，用户只勾选「编辑该项」即提交——正是 issue 描述的操作路径。
    await setChecked(wrapper.get('#bulk-edit-openai-codex-fingerprint-mode-enabled'), true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledTimes(1)
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        codex_fingerprint_mode: 'off'
      }
    })

    // 缺陷时期的形状：extra 为空对象，后端必然回 400。显式钉死不得回退。
    const payload = vi.mocked(adminAPI.accounts.bulkUpdate).mock.calls[0][1] as {
      extra: Record<string, unknown>
    }
    expect(Object.keys(payload.extra).length).toBeGreaterThan(0)
  })

  // 与兄弟字段 codex_cli_only 的写法对齐：关闭态同样落显式值，不靠省略表达。
  it('OpenAI OAuth 批量编辑显式 opt-in 模式仍原样提交', async () => {
    const wrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await setChecked(wrapper.get('#bulk-edit-openai-codex-fingerprint-mode-enabled'), true)
    await wrapper
      .get('[data-testid="bulk-codex-fingerprint-mode-select"]')
      .setValue('session')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        codex_fingerprint_mode: 'session'
      }
    })
  })

  // 未勾选「编辑该项」时不得写入该键，否则批量编辑别的字段会顺手清掉账号的收敛设置。
  it('未勾选编辑该项时不写入 codex_fingerprint_mode', async () => {
    const wrapper = await mountModalExpanded({
      selectedPlatforms: ['openai'],
      selectedTypes: ['oauth']
    })

    await setChecked(wrapper.get('#bulk-edit-openai-codex-cli-only-enabled'), true)
    await wrapper.get('#bulk-edit-openai-codex-cli-only-toggle').trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        codex_cli_only: true
      }
    })
  })
  it('勾选上游模型自动同步默认跟随全局默认并支持自定义同步间隔', async () => {
    const wrapper = mountModal()

    await setChecked(wrapper.get('#bulk-edit-auto-sync-enabled'), true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        model_whitelist_auto_sync: null
      }
    })

    vi.mocked(adminAPI.accounts.bulkUpdate).mockClear()
    await wrapper.get('#bulk-edit-auto-sync-interval').setValue('custom')
    await flushPromises()
    await wrapper.get('[data-testid="bulk-edit-auto-sync-custom-interval"]').setValue('8')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        model_whitelist_auto_sync: {
          enabled: true,
          interval_hours: 8,
          mode: 'whitelist'
        }
      }
    })
  })

  it('关闭自动同步开关且跟随全局默认周期时保留 use_global_default_interval', async () => {
    const wrapper = mountModal()

    await setChecked(wrapper.get('#bulk-edit-auto-sync-enabled'), true)
    await wrapper.get('[data-testid="bulk-edit-auto-sync-switch"]').trigger('click')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()

    expect(adminAPI.accounts.bulkUpdate).toHaveBeenCalledWith([1, 2], {
      extra: {
        model_whitelist_auto_sync: {
          enabled: false,
          use_global_default_interval: true,
          mode: 'whitelist'
        }
      }
    })
  })

  it('立即同步按账号串行请求并逐个覆盖白名单', async () => {
    const order: string[] = []
    vi.mocked(syncUpstreamModels).mockImplementation(async (id: number) => {
      order.push(`start:${id}`)
      await Promise.resolve()
      order.push(`end:${id}`)
      return { models: [`model-${id}`] } as any
    })
    vi.mocked(updateAccount).mockResolvedValue({} as any)

    const wrapper = mountModal()
    await wrapper.get('[data-testid="bulk-edit-auto-sync-run"]').trigger('click')
    await flushPromises()

    expect(order).toEqual(['start:1', 'end:1', 'start:2', 'end:2'])
    expect(updateAccount).toHaveBeenNthCalledWith(1, 1, {
      credentials: { model_mapping: { 'model-1': 'model-1' } }
    })
    expect(updateAccount).toHaveBeenNthCalledWith(2, 2, {
      credentials: { model_mapping: { 'model-2': 'model-2' } }
    })
    expect(showSuccess).toHaveBeenCalledWith('admin.accounts.bulkEdit.autoSyncSuccess')
  })

  // The "n / total" line is the live result of the sync the operator just started, not a
  // field hint, so it stays on the page next to the progress bar.
  it('立即同步后在进度条旁显示已完成数量', async () => {
    vi.mocked(syncUpstreamModels).mockResolvedValue({ models: ['model-a'] } as any)
    vi.mocked(updateAccount).mockResolvedValue({} as any)

    const wrapper = mountModal()
    expect(wrapper.find('[data-testid="bulk-edit-auto-sync-progress"]').exists()).toBe(false)
    await wrapper.get('[data-testid="bulk-edit-auto-sync-run"]').trigger('click')
    await flushPromises()

    expect(wrapper.get('[data-testid="bulk-edit-auto-sync-progress"]').text()).toBe('admin.accounts.bulkEdit.autoSyncProgress')
    expect(translate).toHaveBeenCalledWith('admin.accounts.bulkEdit.autoSyncProgress', { done: 2, total: 2 })
  })

  it('上游返回空模型列表时不覆盖已有白名单', async () => {
    vi.mocked(syncUpstreamModels).mockResolvedValue({ models: [] } as any)

    const wrapper = mountModal()
    await wrapper.get('[data-testid="bulk-edit-auto-sync-run"]').trigger('click')
    await flushPromises()

    expect(updateAccount).not.toHaveBeenCalled()
    expect(showError).toHaveBeenCalledWith('admin.accounts.bulkEdit.autoSyncFailed')
  })

  it('按筛选条件批量时禁用立即同步并给出说明', async () => {
    const wrapper = mountModal({
      target: { mode: 'filtered', filters: {}, previewCount: 120 }
    })

    const runButton = wrapper.get('[data-testid="bulk-edit-auto-sync-run"]')
    expect(runButton.attributes('disabled')).toBeDefined()
    expect(wrapper.text()).toContain('admin.accounts.bulkEdit.autoSyncSelectOnly')
  })

  it('preserves positive load_factor typed from null and clears <=0/empty cleanly', async () => {
    const wrapper = mountModal()
    await setChecked(wrapper.get('#bulk-edit-load-factor-enabled'), true)

    const lfInput = wrapper.get<HTMLInputElement>('#bulk-edit-load-factor')
    expect(lfInput.element.value).toBe('')

    await lfInput.setValue('12')
    expect(lfInput.element.value).toBe('12')
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenLastCalledWith(
      [1, 2],
      expect.objectContaining({ load_factor: 12 })
    )

    // Typing 0 clears DOM value (stays HTML5-valid) and submits 0 sentinel to clear DB column.
    await lfInput.setValue('0')
    expect(lfInput.element.value).toBe('')
    expect(lfInput.element.checkValidity()).toBe(true)
    await wrapper.get('#bulk-edit-account-form').trigger('submit.prevent')
    await flushPromises()
    expect(adminAPI.accounts.bulkUpdate).toHaveBeenLastCalledWith(
      [1, 2],
      expect.objectContaining({ load_factor: 0 })
    )

    wrapper.unmount()
  })

  it('passes selected account platforms to GroupSelector in selected and filtered modes', () => {
    const selectedWrapper = mountModal({
      selectedPlatforms: ['openai', 'anthropic']
    })
    expect(selectedWrapper.findComponent(GroupSelector).props('platforms')).toEqual([
      'openai',
      'anthropic'
    ])
    expect(selectedWrapper.text()).toContain('admin.accounts.bulkEdit.mixedPlatformGroupsHint')
    selectedWrapper.unmount()

    const filteredWrapper = mountModal({
      accountIds: [],
      selectedPlatforms: [],
      target: {
        mode: 'filtered',
        filters: { platform: 'openai' },
        previewCount: 5,
        selectedPlatforms: ['openai'],
        selectedTypes: ['oauth']
      }
    })
    expect(filteredWrapper.findComponent(GroupSelector).props('platforms')).toEqual(['openai'])
    filteredWrapper.unmount()
  })

  it('forwards Antigravity mixedScheduling eligibility to GroupSelector and defaults unknown filtered targets to allow', () => {
    const enabledWrapper = mountModal({
      selectedPlatforms: ['antigravity'],
      selectedMixedScheduling: true,
      target: {
        mode: 'selected',
        accountIds: [1, 2],
        selectedPlatforms: ['antigravity'],
        selectedTypes: ['oauth'],
        mixedScheduling: true
      }
    })
    expect(enabledWrapper.findComponent(GroupSelector).props('mixedScheduling')).toBe(true)
    enabledWrapper.unmount()

    const disabledWrapper = mountModal({
      selectedPlatforms: ['antigravity'],
      selectedMixedScheduling: false,
      target: {
        mode: 'selected',
        accountIds: [1, 2],
        selectedPlatforms: ['antigravity'],
        selectedTypes: ['oauth'],
        mixedScheduling: false
      }
    })
    expect(disabledWrapper.findComponent(GroupSelector).props('mixedScheduling')).toBe(false)
    disabledWrapper.unmount()

    // Filtered mode with unknown mixedScheduling (beyond preview page) retains Anthropic/Gemini choices for backend validation.
    const unknownFilteredWrapper = mountModal({
      accountIds: [],
      selectedPlatforms: [],
      selectedMixedScheduling: false,
      target: {
        mode: 'filtered',
        filters: { platform: 'antigravity' },
        previewCount: 150,
        selectedPlatforms: ['antigravity'],
        selectedTypes: ['oauth'],
        mixedScheduling: undefined
      }
    })
    expect(unknownFilteredWrapper.findComponent(GroupSelector).props('mixedScheduling')).toBe(true)
    unknownFilteredWrapper.unmount()

    // Omitted metadata (no target and no selectedMixedScheduling prop) also defaults to true (never Vue Boolean-cast to false).
    const omittedWrapper = mountModal({
      selectedPlatforms: ['antigravity']
    })
    expect(omittedWrapper.findComponent(GroupSelector).props('mixedScheduling')).toBe(true)
    omittedWrapper.unmount()
  })
})
