import { beforeEach, describe, expect, it, vi } from 'vitest'
import { defineComponent, h } from 'vue'
import { flushPromises, mount } from '@vue/test-utils'
import type { DOMWrapper, VueWrapper } from '@vue/test-utils'

import UCard from '@nuxt/ui/components/Card.vue'
import URadioGroup from '@nuxt/ui/components/RadioGroup.vue'
import RiskControlView from '../RiskControlView.vue'
import type { ContentModerationConfig, UpdateContentModerationConfig } from '@/api/admin/riskControl'

const {
  getConfig,
  updateConfig,
  getStatus,
  listLogs,
  getGroups,
  getProxies,
  showError,
  showSuccess,
} = vi.hoisted(() => ({
  getConfig: vi.fn(),
  updateConfig: vi.fn(),
  getStatus: vi.fn(),
  listLogs: vi.fn(),
  getGroups: vi.fn(),
  getProxies: vi.fn(),
  showError: vi.fn(),
  showSuccess: vi.fn(),
}))

vi.mock('@/api/admin', () => ({
  adminAPI: {
    riskControl: {
      getConfig,
      updateConfig,
      getStatus,
      listLogs,
      testAPIKeys: vi.fn(),
      deleteFlaggedHash: vi.fn(),
      clearFlaggedHashes: vi.fn(),
      unbanUser: vi.fn(),
    },
    groups: {
      getAll: getGroups,
    },
    proxies: {
      getAll: getProxies,
    },
  },
}))

vi.mock('@/stores/app', () => ({
  useAppStore: () => ({
    showError,
    showSuccess,
  }),
}))

vi.mock('@/utils/apiError', () => ({
  extractApiErrorMessage: (_err: unknown, fallback: string) => fallback,
}))

vi.mock('vue-i18n', async () => {
  const actual = await vi.importActual<typeof import('vue-i18n')>('vue-i18n')
  return {
    ...actual,
    useI18n: () => ({
      t: (key: string, params?: Record<string, string | number>) => {
        if (key === 'admin.riskControl.preBlockAPIKeyLoadSummary') {
          return `同步并发 ${params?.active} / 可用 Key ${params?.available}，累计 ${params?.total} 次，worker：${params?.workerActive} / ${params?.workerTotal}`
        }
        return key.replace(/\{(\w+)\}/g, (_, token) => String(params?.[token] ?? `{${token}}`))
      },
    }),
  }
})

const baseConfig = (): ContentModerationConfig => ({
  enabled: true,
  mode: 'pre_block',
  base_url: 'https://api.openai.com',
  model: 'omni-moderation-latest',
  proxy_id: null,
  api_key_configured: false,
  api_key_masked: '',
  api_key_count: 0,
  api_key_masks: [],
  api_key_statuses: [],
  timeout_ms: 3000,
  sample_rate: 100,
  all_groups: true,
  group_ids: [],
  record_non_hits: false,
  worker_count: 4,
  queue_size: 32768,
  block_status: 403,
  block_message: '内容审计命中风险规则，请调整输入后重试',
  email_on_hit: true,
  auto_ban_enabled: true,
  ban_threshold: 10,
  violation_window_hours: 720,
  retry_count: 2,
  hit_retention_days: 180,
  non_hit_retention_days: 3,
  pre_hash_check_enabled: false,
  blocked_keywords: [],
  keyword_blocking_mode: 'keyword_and_api',
  thresholds: {
    harassment: 0.98,
    sexual: 0.65,
  },
  model_filter: {
    type: 'all',
    models: [],
  },
  cyber_policy_exclude_from_ban_count: true,
})

const runtimeStatus = () => ({
  enabled: true,
  risk_control_enabled: true,
  mode: 'pre_block',
  keyword_blocking_mode: 'keyword_and_api',
  worker_count: 4,
  max_workers: 32,
  active_workers: 0,
  idle_workers: 4,
  queue_size: 32768,
  queue_length: 0,
  queue_usage_percent: 0,
  enqueued: 0,
  dropped: 0,
  processed: 0,
  errors: 0,
  pre_block_active: 0,
  pre_block_checked: 0,
  pre_block_allowed: 0,
  pre_block_blocked: 0,
  pre_block_errors: 0,
  pre_block_avg_latency_ms: 0,
  pre_block_api_key_active: 0,
  pre_block_api_key_available_count: 0,
  pre_block_api_key_total_calls: 0,
  pre_block_api_key_loads: [],
  api_key_statuses: [],
  flagged_hash_count: 0,
  last_cleanup_deleted_hit: 0,
  last_cleanup_deleted_non_hit: 0,
})

const AppLayoutStub = { template: '<div><slot /></div>' }
const BaseDialogStub = defineComponent({
  props: {
    show: {
      type: Boolean,
      default: false,
    },
  },
  template: '<div v-if="show"><slot /><slot name="footer" /></div>',
})
const ModelWhitelistSelectorStub = defineComponent({
  props: {
    modelValue: {
      type: Array,
      default: () => [],
    },
  },
  emits: ['update:modelValue'],
  setup(props, { emit }) {
    const onInput = (event: Event) => {
      const value = (event.target as HTMLInputElement).value
      emit(
        'update:modelValue',
        value
          .split(/[,\n]/)
          .map((item) => item.trim())
          .filter(Boolean)
      )
    }
    return () =>
      h('input', {
        'data-test': 'model-filter-input',
        value: (props.modelValue as string[]).join('\n'),
        onInput,
      })
  },
})

function findButtonByText(wrapper: VueWrapper, text: string): DOMWrapper<HTMLButtonElement> {
  const button = wrapper.findAll<HTMLButtonElement>('button').find((item) => item.text().includes(text))
  if (!button) {
    throw new Error(`button not found: ${text}`)
  }
  return button
}

// Settings tabs are Nuxt UI (reka) tab triggers, which activate on mousedown; other buttons on click.
async function pressButtonByText(wrapper: VueWrapper, text: string) {
  const button = findButtonByText(wrapper, text)
  if (button.attributes('role') === 'tab') await button.trigger('mousedown', { button: 0 })
  else await button.trigger('click')
}

async function chooseModelFilterType(wrapper: VueWrapper, type: string, label: string) {
  const group = wrapper.findAllComponents(URadioGroup).find((item) => item.attributes('data-test') === 'model-filter-type')
  if (!group) {
    throw new Error('model filter type radio group not found')
  }
  expect(group.text()).toContain(label)
  group.vm.$emit('update:modelValue', type)
  await flushPromises()
}

describe('admin RiskControlView', () => {
  beforeEach(() => {
    getConfig.mockReset()
    updateConfig.mockReset()
    getStatus.mockReset()
    listLogs.mockReset()
    getGroups.mockReset()
    showError.mockReset()
    showSuccess.mockReset()

    getConfig.mockResolvedValue(baseConfig())
    getStatus.mockResolvedValue(runtimeStatus())
    listLogs.mockResolvedValue({ items: [], total: 0, page: 1, page_size: 20, pages: 1 })
    getGroups.mockResolvedValue([])
    getProxies.mockResolvedValue([])
    updateConfig.mockImplementation(async (payload: UpdateContentModerationConfig) => ({
      ...baseConfig(),
      ...payload,
      model_filter: payload.model_filter ?? baseConfig().model_filter,
      api_key_configured: false,
      api_key_masked: '',
      api_key_count: 0,
      api_key_masks: [],
      api_key_statuses: [],
    }))
  })

  it('saves the selected model filter mode and models', async () => {
    const wrapper = mount(RiskControlView, {
      global: {
        stubs: {
          AppLayout: AppLayoutStub,
          BaseDialog: BaseDialogStub,
          Icon: true,
          Select: true,
          Toggle: true,
          Pagination: true,
          ModelWhitelistSelector: ModelWhitelistSelectorStub,
          ProxySelector: true,
        },
      },
    })

    await flushPromises()

    await pressButtonByText(wrapper, 'admin.riskControl.openSettings')
    await pressButtonByText(wrapper, 'admin.riskControl.tabs.scope')
    await chooseModelFilterType(wrapper, 'include', 'admin.riskControl.modelFilterInclude')
    await wrapper.get('[data-test="model-filter-input"]').setValue('gpt-5.5, gpt-5.4')
    await pressButtonByText(wrapper, 'admin.riskControl.saveConfig')
    await flushPromises()

    expect(updateConfig).toHaveBeenCalledWith(expect.objectContaining({
      model_filter: {
        type: 'include',
        models: ['gpt-5.5', 'gpt-5.4'],
      },
    }))
    expect(showError).not.toHaveBeenCalled()
  })

  it('submits edited risk control thresholds when saving moderation config', async () => {
    const wrapper = mount(RiskControlView, {
      global: {
        stubs: {
          AppLayout: AppLayoutStub,
          BaseDialog: BaseDialogStub,
          Icon: true,
          Select: true,
          Toggle: true,
          Pagination: true,
          ModelWhitelistSelector: ModelWhitelistSelectorStub,
          ProxySelector: true,
        },
      },
    })

    await flushPromises()

    await pressButtonByText(wrapper, 'admin.riskControl.openSettings')
    await pressButtonByText(wrapper, 'admin.riskControl.tabs.riskThresholds')
    await wrapper.get('[data-test="risk-threshold-sexual"]').setValue('72')
    await wrapper.get('[data-test="risk-threshold-harassment"]').setValue('99')
    await pressButtonByText(wrapper, 'admin.riskControl.saveConfig')
    await flushPromises()

    expect(updateConfig).toHaveBeenCalledWith(expect.objectContaining({
      thresholds: expect.objectContaining({
        sexual: 0.72,
        harassment: 0.99,
      }),
    }))
    expect(showError).not.toHaveBeenCalled()
  })

  it('describes worker runtime as async audit and pre-block record processing', async () => {
    getStatus.mockResolvedValue({
      ...runtimeStatus(),
      mode: 'observe',
      processed: 12,
      queue_length: 2,
    })

    const wrapper = mount(RiskControlView, {
      global: {
        stubs: {
          AppLayout: AppLayoutStub,
          BaseDialog: BaseDialogStub,
          Icon: true,
          Select: true,
          Toggle: true,
          Pagination: true,
          ModelWhitelistSelector: ModelWhitelistSelectorStub,
          ProxySelector: true,
        },
      },
    })

    await flushPromises()

    expect(wrapper.text()).toContain('admin.riskControl.workerStatusHint')
    expect(wrapper.text()).not.toContain('admin.riskControl.preBlockSyncStatus')
    expect(wrapper.text()).toContain('admin.riskControl.records')
    expect(wrapper.text()).toContain('12')
    expect(wrapper.text()).toContain('2 / 32,768')
  })

  it('shows pre-block synchronous moderation metrics separately from worker queue', async () => {
    getStatus.mockResolvedValue({
      ...runtimeStatus(),
      pre_block_active: 2,
      pre_block_checked: 128,
      pre_block_allowed: 120,
      pre_block_blocked: 8,
      pre_block_errors: 1,
      pre_block_avg_latency_ms: 86,
      pre_block_api_key_active: 2,
      pre_block_api_key_available_count: 2,
      pre_block_api_key_total_calls: 128,
      active_workers: 3,
      worker_count: 7,
      pre_block_api_key_loads: [
        {
          index: 0,
          key_hash: 'hash-one',
          masked: 'sk-...one',
          status: 'ok',
          active: 1,
          total: 72,
          success: 70,
          errors: 2,
          avg_latency_ms: 84,
          last_latency_ms: 80,
          last_http_status: 200,
        },
        {
          index: 1,
          key_hash: 'hash-two',
          masked: 'sk-...two',
          status: 'ok',
          active: 1,
          total: 56,
          success: 56,
          errors: 0,
          avg_latency_ms: 90,
          last_latency_ms: 92,
          last_http_status: 200,
        },
      ],
    })

    const wrapper = mount(RiskControlView, {
      global: {
        stubs: {
          AppLayout: AppLayoutStub,
          BaseDialog: BaseDialogStub,
          Icon: true,
          Select: true,
          Toggle: true,
          Pagination: true,
          ModelWhitelistSelector: ModelWhitelistSelectorStub,
          ProxySelector: true,
        },
      },
    })

    await flushPromises()

    expect(wrapper.text()).toContain('admin.riskControl.preBlockSyncStatus')
    expect(wrapper.text()).toContain('admin.riskControl.preBlockSyncHint')
    expect(wrapper.text()).not.toContain('admin.riskControl.workerStatus')
    expect(wrapper.text()).toContain('admin.riskControl.records')
    expect(wrapper.text()).toContain('128')
    expect(wrapper.text()).toContain('120')
    expect(wrapper.text()).toContain('8')
    expect(wrapper.text()).toContain('86 ms')
    expect(wrapper.text()).toContain('admin.riskControl.preBlockAPIKeyLoad')
    expect(wrapper.text()).toContain('sk-...one')
    expect(wrapper.text()).toContain('sk-...two')
    expect(wrapper.text()).toContain('72')
    expect(wrapper.text()).toContain('56')
    expect(wrapper.text()).toContain('同步并发 2 / 可用 Key 2，累计 128 次，worker：3 / 7')

    const runtimeCards = wrapper.get('[data-test="pre-block-runtime-cards"]')
    const syncCard = wrapper.get('[data-test="pre-block-sync-card"]')
    const apiKeyLoadCard = wrapper.get('[data-test="pre-block-api-key-load-card"]')

    expect(runtimeCards.classes()).toEqual(expect.arrayContaining([
      'grid',
      'grid-cols-1',
      'xl:grid-cols-[minmax(0,520px)_minmax(0,1fr)]',
    ]))
    expect(syncCard.element.parentElement).toBe(runtimeCards.element)
    expect(apiKeyLoadCard.element.parentElement).toBe(runtimeCards.element)
    // Both panels are Nuxt UI cards (the legacy `card` skin class is gone).
    const cardRoots = wrapper.findAllComponents(UCard).map((card) => card.element)
    expect(cardRoots).toContain(syncCard.element)
    expect(cardRoots).toContain(apiKeyLoadCard.element)
    expect(syncCard.get('h2').text()).toBe('admin.riskControl.preBlockSyncStatus')
    expect(syncCard.text()).toContain('admin.riskControl.preBlockSyncHint')
    expect(apiKeyLoadCard.get('h2').text()).toBe('admin.riskControl.preBlockAPIKeyLoad')
    expect(apiKeyLoadCard.text()).toContain('admin.riskControl.preBlockAPIKeyLoadHint')
    expect(wrapper.get('[data-test="pre-block-api-key-load-list"]').classes()).toEqual(expect.arrayContaining([
      'max-h-[280px]',
      'overflow-y-auto',
    ]))
    const metricGrid = wrapper.get('[data-test="pre-block-api-key-load-list"] .grid')
    expect(metricGrid.classes()).toEqual(expect.arrayContaining([
      'grid-cols-2',
      'sm:grid-cols-4',
      'text-left',
      'sm:text-right',
    ]))
    expect(metricGrid.findAll('.tabular-nums')).toHaveLength(4)
  })

  it('supports observe + keyword_only without engineUnavailable false alarm or pre-block warning, and shows response pause notice', async () => {
    getConfig.mockResolvedValue({
      ...baseConfig(),
      mode: 'observe',
      keyword_blocking_mode: 'keyword_only',
      blocked_keywords: ['secret-token'],
    })
    getStatus.mockResolvedValue({
      ...runtimeStatus(),
      mode: 'observe',
      keyword_blocking_mode: 'keyword_only',
      pre_block_api_key_available_count: 0,
    })

    const wrapper = mount(RiskControlView, {
      global: {
        stubs: {
          AppLayout: AppLayoutStub,
          BaseDialog: BaseDialogStub,
          Icon: true,
          Select: true,
          Toggle: true,
          Pagination: true,
          ModelWhitelistSelector: ModelWhitelistSelectorStub,
          ProxySelector: true,
        },
      },
    })

    await flushPromises()

    // No false alarm about missing API keys when strategy is keyword_only.
    expect(wrapper.text()).not.toContain('admin.riskControl.engineUnavailable')

    await pressButtonByText(wrapper, 'admin.riskControl.openSettings')
    await pressButtonByText(wrapper, 'admin.riskControl.tabs.keywords')
    expect(wrapper.text()).toContain('admin.riskControl.keywordModeKeywordOnlyObserveNotice')
    expect(wrapper.text()).not.toContain('admin.riskControl.blockedKeywordsModeWarning')

    await pressButtonByText(wrapper, 'admin.riskControl.tabs.response')
    expect(wrapper.get('[data-test="response-mode-notice"]').text()).toContain('admin.riskControl.responseObserveNoticeTitle')
  })

  it('renders hash_block and keyword observe logs distinctly and avoids legacyAuditSource on keyword observe detail', async () => {
    listLogs.mockResolvedValue({
      items: [
        {
          id: 1,
          request_id: 'req-kw-obs',
          user_id: 10,
          user_email: 'obs@example.com',
          api_key_id: 2,
          api_key_name: 'k1',
          group_id: 109,
          group_name: 'g109',
          endpoint: '/v1/messages',
          provider: 'anthropic',
          model: 'claude-sonnet-4',
          mode: 'observe',
          action: 'allow',
          flagged: true,
          highest_category: 'keyword',
          highest_score: 1,
          matched_keyword: 'secret-token',
          category_scores: { keyword: 1 },
          threshold_snapshot: {},
          input_excerpt: 'please inspect secret-token',
          upstream_latency_ms: null,
          error: '',
          violation_count: 0,
          auto_banned: false,
          email_sent: false,
          user_status: 'active',
          queue_delay_ms: 2,
          created_at: '2026-12-03T10:00:00Z',
        },
        {
          id: 2,
          request_id: 'req-hash-blk',
          user_id: 11,
          user_email: 'hash@example.com',
          api_key_id: 3,
          api_key_name: 'k2',
          group_id: 109,
          group_name: 'g109',
          endpoint: '/v1/messages',
          provider: 'anthropic',
          model: 'claude-sonnet-4',
          mode: 'pre_block',
          action: 'hash_block',
          flagged: true,
          highest_category: 'hash',
          highest_score: 1,
          matched_keyword: '',
          category_scores: { hash: 1 },
          threshold_snapshot: {},
          input_excerpt: 'hashed input',
          upstream_latency_ms: null,
          error: '',
          violation_count: 0,
          auto_banned: false,
          email_sent: false,
          user_status: 'active',
          queue_delay_ms: 1,
          created_at: '2026-12-03T10:01:00Z',
        },
      ],
      total: 2,
      page: 1,
      page_size: 20,
      pages: 1,
    })

    const wrapper = mount(RiskControlView, {
      global: {
        stubs: {
          AppLayout: AppLayoutStub,
          BaseDialog: BaseDialogStub,
          Icon: true,
          Select: true,
          Toggle: true,
          Pagination: true,
          ModelWhitelistSelector: ModelWhitelistSelectorStub,
          ProxySelector: true,
        },
      },
    })

    await flushPromises()

    expect(wrapper.text()).toContain('admin.riskControl.action.keywordObserve')
    expect(wrapper.text()).toContain('admin.riskControl.action.hashBlock')
    expect(wrapper.text()).toContain('admin.riskControl.violationNotCounted')

    // Open input detail dialog for the keyword observe log and verify audit source is local keyword, not legacy OpenAI.
    await pressButtonByText(wrapper, 'please inspect secret-token')
    await flushPromises()
    const engineMeta = wrapper.get('[data-test="audit-engine-meta"]').text()
    expect(engineMeta).toContain('admin.riskControl.localKeywordSource')
    expect(engineMeta).not.toContain('admin.riskControl.legacyAuditSource')
  })

  it('defaults cyber_policy_exclude_from_ban_count to true when omitted by API', async () => {
    const legacyCfg = { ...baseConfig() } as Partial<ContentModerationConfig>
    delete legacyCfg.cyber_policy_exclude_from_ban_count
    getConfig.mockResolvedValue(legacyCfg as ContentModerationConfig)

    const wrapper = mount(RiskControlView, {
      global: {
        stubs: {
          AppLayout: AppLayoutStub,
          BaseDialog: BaseDialogStub,
          Icon: true,
          Select: true,
          Toggle: true,
          Pagination: true,
          ModelWhitelistSelector: ModelWhitelistSelectorStub,
          ProxySelector: true,
        },
      },
    })

    await flushPromises()
    await pressButtonByText(wrapper, 'admin.riskControl.openSettings')
    await pressButtonByText(wrapper, 'admin.riskControl.saveConfig')
    await flushPromises()

    expect(updateConfig).toHaveBeenCalledWith(expect.objectContaining({
      cyber_policy_exclude_from_ban_count: true,
    }))
  })

  it('uses runtime status mode and strategy on overview card instead of stale configForm values', async () => {
    getConfig.mockResolvedValue({
      ...baseConfig(),
      mode: 'pre_block',
      keyword_blocking_mode: 'keyword_and_api',
    })
    getStatus.mockResolvedValue({
      ...runtimeStatus(),
      mode: 'observe',
      keyword_blocking_mode: 'keyword_only',
    })

    const wrapper = mount(RiskControlView, {
      global: {
        stubs: {
          AppLayout: AppLayoutStub,
          BaseDialog: BaseDialogStub,
          Icon: true,
          Select: true,
          Toggle: true,
          Pagination: true,
          ModelWhitelistSelector: ModelWhitelistSelectorStub,
          ProxySelector: true,
        },
      },
    })

    await flushPromises()

    expect(wrapper.text()).toContain('admin.riskControl.modeObserve · admin.riskControl.keywordModeKeywordOnly')
    expect(wrapper.text()).not.toContain('admin.riskControl.modePreBlock · admin.riskControl.keywordModeKeywordAndApi')
  })

  it('renders upstream safety, claude_safeguard, and log-only image_safety badges and modal upstream details', async () => {
    const safeguardRow = {
      engine_meta: null,
      id: 11,
      request_id: 'req-sg',
      user_id: 100,
      user_email: 'u@example.com',
      api_key_id: 9,
      api_key_name: 'key',
      group_id: 7,
      group_name: 'claude',
      endpoint: '/v1/messages',
      provider: 'anthropic',
      model: 'claude-opus-4-6',
      mode: 'post_upstream',
      action: 'claude_safeguard',
      flagged: true,
      highest_category: 'claude_safeguard:cyber',
      highest_score: 1,
      matched_keyword: '',
      category_scores: {},
      threshold_snapshot: {},
      input_excerpt: 'audit https://target.example.com/api/login',
      upstream_latency_ms: null,
      error: 'This request triggered cyber-related safeguards.',
      violation_count: 1,
      auto_banned: false,
      email_sent: true,
      user_status: 'active',
      queue_delay_ms: null,
      created_at: '2026-12-26T00:00:00Z',
    }
    const oaiSafetyRow = {
      ...safeguardRow,
      id: 12,
      request_id: 'req-oai',
      endpoint: '/v1/responses',
      provider: 'openai',
      model: 'gpt-5.4',
      mode: 'post_upstream',
      action: 'openai_safety',
      highest_category: 'openai_safety:invalid_prompt',
      input_excerpt: 'flagged reasoning prompt',
      error: 'upstream_status=400 code=invalid_prompt\nYour prompt was flagged as potentially violating our usage policy.',
      violation_count: 2,
      email_sent: true,
    }
    const imageSafetyRow = {
      ...safeguardRow,
      id: 13,
      request_id: 'req-img',
      endpoint: '/v1/images/generations',
      provider: 'openai',
      model: 'gpt-image-2',
      mode: 'risk_control_log_only',
      action: 'image_safety',
      highest_category: 'image_safety',
      input_excerpt: 'draw something restricted',
      error: 'upstream_status=400\nYour request was rejected by the safety system.',
      violation_count: 0,
      email_sent: false,
    }
    listLogs.mockResolvedValue({ items: [safeguardRow, oaiSafetyRow, imageSafetyRow], total: 3, page: 1, page_size: 20, pages: 1 })
    const wrapper = mount(RiskControlView, {
      global: {
        stubs: {
          AppLayout: AppLayoutStub,
          BaseDialog: BaseDialogStub,
          Icon: true,
          Select: true,
          Toggle: true,
          Pagination: true,
          ModelWhitelistSelector: ModelWhitelistSelectorStub,
          ProxySelector: true,
        },
      },
    })
    await flushPromises()

    const badges = wrapper.findAllComponents({ name: 'Badge' })
    const sgBadge = badges.find((b) => b.text() === 'admin.riskControl.action.claudeSafeguard')
    expect(sgBadge).toBeDefined()
    expect(sgBadge!.props('color')).toBe('error')

    const oaiBadge = badges.find((b) => b.text() === 'admin.riskControl.action.openaiSafety')
    expect(oaiBadge).toBeDefined()
    expect(oaiBadge!.props('color')).toBe('error')

    const imgBadge = badges.find((b) => b.text() === 'admin.riskControl.action.imageSafety')
    expect(imgBadge).toBeDefined()
    expect(imgBadge!.props('color')).toBe('warning')

    await pressButtonByText(wrapper, 'audit https://target.example.com/api/login')
    await flushPromises()
    expect(wrapper.text()).toContain('audit https://target.example.com/api/login')
    expect(wrapper.get('[data-test="input-detail-upstream-error"]').text()).toContain('This request triggered cyber-related safeguards.')
    wrapper.unmount()
  })
})
