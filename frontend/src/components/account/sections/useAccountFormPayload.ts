import { computed, ref, type Ref } from 'vue'
import { useI18n } from 'vue-i18n'
import { useAppStore } from '@/stores/app'
import { confirm } from '@/composables/useConfirmation'
import { mergeUpstreamIdentityMappings } from '@/composables/useModelWhitelist'
import { createStableObjectKeyResolver } from '@/utils/stableObjectKey'
import type {
  Account,
  AccountPlatform,
  CheckMixedChannelResponse,
  OpenAIEndpointCapability,
  OpenAIResponsesMode,
  UpstreamBalanceAlertConfig
} from '@/types'

export const DEFAULT_POOL_MODE_RETRY_COUNT = 3
export const MAX_POOL_MODE_RETRY_COUNT = 10
export const DEFAULT_POOL_MODE_RETRY_STATUS_CODES = [401, 403, 429]

export type AccountModelMapping = {
  from: string
  to: string
}

export type TempUnschedRuleForm = {
  error_code: number | null
  keywords: string
  duration_minutes: number | null
  description: string
}

export type MixedChannelWarningDetails = {
  groupName: string
  currentPlatform: string
  otherPlatform: string
}

export type CodexFingerprintMode = 'off' | 'device' | 'session' | 'full'
export type AnthropicAPIKeyAuthScheme = 'x_api_key' | 'authorization_bearer'

export function normalizePoolModeRetryCount(value: number): number {
  if (!Number.isFinite(value)) {
    return DEFAULT_POOL_MODE_RETRY_COUNT
  }
  const normalized = Math.trunc(value)
  if (normalized < 0) return 0
  if (normalized > MAX_POOL_MODE_RETRY_COUNT) return MAX_POOL_MODE_RETRY_COUNT
  return normalized
}

export function parsePoolModeRetryStatusCodes(input: string): number[] {
  if (!input || !input.trim()) return []
  const seen = new Set<number>()
  const out: number[] = []
  for (const token of input.split(/[,\s]+/)) {
    const trimmed = token.trim()
    if (!trimmed) continue
    const n = Number(trimmed)
    if (!Number.isFinite(n) || !Number.isInteger(n)) continue
    if (n < 100 || n > 599) continue
    if (seen.has(n)) continue
    seen.add(n)
    out.push(n)
  }
  return out.sort((a, b) => a - b)
}

export function defaultUpstreamBalanceAlertConfig(): UpstreamBalanceAlertConfig {
  return {
    enabled: false,
    threshold: null,
    cooldown_minutes: 60,
    notify_email: true,
    notify_bark: true,
    custom_emails: [],
    auto_pause_enabled: false,
    auto_pause_threshold: null,
    auto_pause_confirm_count: 2,
    auto_resume_enabled: false
  }
}

export function buildValidatedUpstreamBalanceAlertPayload(
  alertCfg: UpstreamBalanceAlertConfig,
  showError: (msg: string) => void,
  t: (key: string) => string
): { ok: true; payload: Record<string, unknown> } | { ok: false } {
  const notifyEmail = alertCfg.notify_email !== false
  const notifyBark = alertCfg.notify_bark !== false
  const autoPauseEnabled = alertCfg.enabled && alertCfg.auto_pause_enabled === true
  if (alertCfg.enabled) {
    if (
      alertCfg.threshold == null ||
      !Number.isFinite(alertCfg.threshold) ||
      alertCfg.threshold < 0 ||
      alertCfg.threshold > 10000000
    ) {
      showError(t('admin.accounts.upstreamBalanceAlert.thresholdRequired'))
      return { ok: false }
    }
    if (!notifyEmail && !notifyBark) {
      showError(t('admin.accounts.upstreamBalanceAlert.channelRequired'))
      return { ok: false }
    }
    if (
      autoPauseEnabled &&
      (alertCfg.auto_pause_threshold == null ||
        !Number.isFinite(alertCfg.auto_pause_threshold) ||
        alertCfg.auto_pause_threshold < 0 ||
        alertCfg.auto_pause_threshold > 10000000)
    ) {
      showError(t('admin.accounts.upstreamBalanceAlert.autoPauseThresholdRequired'))
      return { ok: false }
    }
  }
  const autoPauseConfirmCount =
    typeof alertCfg.auto_pause_confirm_count === 'number' && Number.isFinite(alertCfg.auto_pause_confirm_count)
      ? Math.max(1, Math.min(10, Math.round(alertCfg.auto_pause_confirm_count)))
      : 2
  const payload: Record<string, unknown> = {
    enabled: alertCfg.enabled,
    cooldown_minutes:
      typeof alertCfg.cooldown_minutes === 'number' && Number.isFinite(alertCfg.cooldown_minutes)
        ? Math.max(5, Math.min(10080, Math.round(alertCfg.cooldown_minutes)))
        : 60,
    notify_email: notifyEmail,
    notify_bark: notifyBark,
    auto_pause_enabled: autoPauseEnabled,
    auto_pause_confirm_count: autoPauseConfirmCount,
    auto_resume_enabled: alertCfg.auto_resume_enabled === true
  }
  if (alertCfg.threshold != null && Number.isFinite(alertCfg.threshold) && alertCfg.threshold >= 0) {
    payload.threshold = alertCfg.threshold
  }
  if (
    alertCfg.auto_pause_threshold != null &&
    Number.isFinite(alertCfg.auto_pause_threshold) &&
    alertCfg.auto_pause_threshold >= 0
  ) {
    payload.auto_pause_threshold = alertCfg.auto_pause_threshold
  }
  if (Array.isArray(alertCfg.custom_emails) && alertCfg.custom_emails.length > 0) {
    payload.custom_emails = alertCfg.custom_emails
  }
  return { ok: true, payload }
}

export function splitTempUnschedKeywords(value: string): string[] {
  return value
    .split(/[,;]/)
    .map((item) => item.trim())
    .filter((item) => item.length > 0)
}

export function buildTempUnschedRules(rules: TempUnschedRuleForm[]) {
  const out: Array<{
    error_code: number
    keywords: string[]
    duration_minutes: number
    description: string
  }> = []

  for (const rule of rules) {
    const errorCode = Number(rule.error_code)
    const duration = Number(rule.duration_minutes)
    const keywords = splitTempUnschedKeywords(rule.keywords)
    if (!Number.isFinite(errorCode) || errorCode < 100 || errorCode > 599) continue
    if (!Number.isFinite(duration) || duration <= 0) continue
    if (keywords.length === 0) continue
    out.push({
      error_code: Math.trunc(errorCode),
      keywords,
      duration_minutes: Math.trunc(duration),
      description: rule.description.trim()
    })
  }

  return out
}

export function useTempUnschedForm(keyPrefix: string) {
  const { t } = useI18n()
  const appStore = useAppStore()
  const tempUnschedEnabled = ref(false)
  const tempUnschedRules = ref<TempUnschedRuleForm[]>([])
  const getTempUnschedRuleKey = createStableObjectKeyResolver<TempUnschedRuleForm>(keyPrefix)

  const tempUnschedPresets = computed(() => [
    {
      label: t('admin.accounts.tempUnschedulable.presets.overloadLabel'),
      rule: {
        error_code: 529,
        keywords: 'overloaded, too many',
        duration_minutes: 60,
        description: t('admin.accounts.tempUnschedulable.presets.overloadDesc')
      }
    },
    {
      label: t('admin.accounts.tempUnschedulable.presets.rateLimitLabel'),
      rule: {
        error_code: 429,
        keywords: 'rate limit, too many requests',
        duration_minutes: 10,
        description: t('admin.accounts.tempUnschedulable.presets.rateLimitDesc')
      }
    },
    {
      label: t('admin.accounts.tempUnschedulable.presets.unavailableLabel'),
      rule: {
        error_code: 503,
        keywords: 'unavailable, maintenance',
        duration_minutes: 30,
        description: t('admin.accounts.tempUnschedulable.presets.unavailableDesc')
      }
    }
  ])

  const addTempUnschedRule = (preset?: TempUnschedRuleForm) => {
    if (preset) {
      tempUnschedRules.value.push({ ...preset })
      return
    }
    tempUnschedRules.value.push({
      error_code: null,
      keywords: '',
      duration_minutes: 30,
      description: ''
    })
  }

  const removeTempUnschedRule = (index: number) => {
    tempUnschedRules.value.splice(index, 1)
  }

  const moveTempUnschedRule = (index: number, direction: number) => {
    const target = index + direction
    if (target < 0 || target >= tempUnschedRules.value.length) return
    const rules = tempUnschedRules.value
    const current = rules[index]
    rules[index] = rules[target]
    rules[target] = current
  }

  const applyTempUnschedConfig = (credentials: Record<string, unknown>) => {
    if (!tempUnschedEnabled.value) {
      delete credentials.temp_unschedulable_enabled
      delete credentials.temp_unschedulable_rules
      return true
    }

    const rules = buildTempUnschedRules(tempUnschedRules.value)
    if (rules.length === 0) {
      appStore.showError(t('admin.accounts.tempUnschedulable.rulesInvalid'))
      return false
    }

    credentials.temp_unschedulable_enabled = true
    credentials.temp_unschedulable_rules = rules
    return true
  }

  return {
    tempUnschedEnabled,
    tempUnschedRules,
    tempUnschedPresets,
    getTempUnschedRuleKey,
    addTempUnschedRule,
    removeTempUnschedRule,
    moveTempUnschedRule,
    applyTempUnschedConfig
  }
}

export function useCustomErrorCodesForm() {
  const { t } = useI18n()
  const appStore = useAppStore()
  const customErrorCodesEnabled = ref(false)
  const selectedErrorCodes = ref<number[]>([])
  const customErrorCodeInput = ref<number | null>(null)

  const toggleErrorCode = async (code: number) => {
    const index = selectedErrorCodes.value.indexOf(code)
    if (index === -1) {
      if (code === 429) {
        if (!(await confirm(t('admin.accounts.customErrorCodes429Warning')))) return
      } else if (code === 529) {
        if (!(await confirm(t('admin.accounts.customErrorCodes529Warning')))) return
      }
      selectedErrorCodes.value.push(code)
    } else {
      selectedErrorCodes.value.splice(index, 1)
    }
  }

  const addCustomErrorCode = async () => {
    const code = customErrorCodeInput.value
    if (code === null || code < 100 || code > 599) {
      appStore.showError(t('admin.accounts.invalidErrorCode'))
      return
    }
    if (selectedErrorCodes.value.includes(code)) {
      appStore.showInfo(t('admin.accounts.errorCodeExists'))
      return
    }
    if (code === 429) {
      if (!(await confirm(t('admin.accounts.customErrorCodes429Warning')))) return
    } else if (code === 529) {
      if (!(await confirm(t('admin.accounts.customErrorCodes529Warning')))) return
    }
    selectedErrorCodes.value.push(code)
    customErrorCodeInput.value = null
  }

  const removeErrorCode = (code: number) => {
    const index = selectedErrorCodes.value.indexOf(code)
    if (index !== -1) {
      selectedErrorCodes.value.splice(index, 1)
    }
  }

  return {
    customErrorCodesEnabled,
    selectedErrorCodes,
    customErrorCodeInput,
    toggleErrorCode,
    addCustomErrorCode,
    removeErrorCode
  }
}

export function useModelMappingHelpers(
  modelMappings: Ref<AccountModelMapping[]>,
  openAICompactModelMappings: Ref<AccountModelMapping[]>,
  antigravityModelMappings: Ref<AccountModelMapping[]>
) {
  const { t } = useI18n()
  const appStore = useAppStore()

  const addModelMapping = () => {
    modelMappings.value.push({ from: '', to: '' })
  }
  const removeModelMapping = (index: number) => {
    modelMappings.value.splice(index, 1)
  }
  const addPresetMapping = (from: string, to: string) => {
    if (modelMappings.value.some((m) => m.from === from)) {
      appStore.showInfo(t('admin.accounts.mappingExists', { model: from }))
      return
    }
    modelMappings.value.push({ from, to })
  }
  const importUpstreamModelsToMapping = (models: string[]) => {
    modelMappings.value = mergeUpstreamIdentityMappings(modelMappings.value, models).mappings
  }
  const addOpenAICompactModelMapping = () => {
    openAICompactModelMappings.value.push({ from: '', to: '' })
  }
  const removeOpenAICompactModelMapping = (index: number) => {
    openAICompactModelMappings.value.splice(index, 1)
  }
  const addAntigravityModelMapping = () => {
    antigravityModelMappings.value.push({ from: '', to: '' })
  }
  const removeAntigravityModelMapping = (index: number) => {
    antigravityModelMappings.value.splice(index, 1)
  }
  const addAntigravityPresetMapping = (from: string, to: string) => {
    if (antigravityModelMappings.value.some((m) => m.from === from)) {
      appStore.showInfo(t('admin.accounts.mappingExists', { model: from }))
      return
    }
    antigravityModelMappings.value.push({ from, to })
  }
  const importUpstreamModelsToAntigravityMapping = (models: string[]) => {
    antigravityModelMappings.value = mergeUpstreamIdentityMappings(
      antigravityModelMappings.value,
      models
    ).mappings
  }

  return {
    addModelMapping,
    removeModelMapping,
    addPresetMapping,
    importUpstreamModelsToMapping,
    addOpenAICompactModelMapping,
    removeOpenAICompactModelMapping,
    addAntigravityModelMapping,
    removeAntigravityModelMapping,
    addAntigravityPresetMapping,
    importUpstreamModelsToAntigravityMapping
  }
}

export function needsMixedChannelCheck(platform: AccountPlatform): boolean {
  return platform === 'antigravity' || platform === 'anthropic'
}

export function buildMixedChannelDetails(
  resp?: CheckMixedChannelResponse
): MixedChannelWarningDetails | null {
  const details = resp?.details
  if (!details) return null
  return {
    groupName: details.group_name || 'Unknown',
    currentPlatform: details.current_platform || 'Unknown',
    otherPlatform: details.other_platform || 'Unknown'
  }
}

export function useMixedChannelCheck(defaultErrorKey: string, submitting: Ref<boolean>) {
  const { t } = useI18n()
  const showMixedChannelWarning = ref(false)
  const mixedChannelWarningDetails = ref<MixedChannelWarningDetails | null>(null)
  const mixedChannelWarningRawMessage = ref('')
  const mixedChannelWarningAction = ref<(() => Promise<void>) | null>(null)
  const antigravityMixedChannelConfirmed = ref(false)

  const mixedChannelWarningMessageText = computed(() => {
    if (mixedChannelWarningDetails.value) {
      return t('admin.accounts.mixedChannelWarning', mixedChannelWarningDetails.value)
    }
    return mixedChannelWarningRawMessage.value
  })

  const clearMixedChannelDialog = () => {
    showMixedChannelWarning.value = false
    mixedChannelWarningDetails.value = null
    mixedChannelWarningRawMessage.value = ''
    mixedChannelWarningAction.value = null
  }

  const openMixedChannelDialog = (opts: {
    response?: CheckMixedChannelResponse
    message?: string
    onConfirm: () => Promise<void>
  }) => {
    mixedChannelWarningDetails.value = buildMixedChannelDetails(opts.response)
    mixedChannelWarningRawMessage.value = opts.message || opts.response?.message || t(defaultErrorKey)
    mixedChannelWarningAction.value = opts.onConfirm
    showMixedChannelWarning.value = true
  }

  const handleMixedChannelConfirm = async () => {
    const action = mixedChannelWarningAction.value
    if (!action) {
      clearMixedChannelDialog()
      return
    }
    clearMixedChannelDialog()
    submitting.value = true
    try {
      await action()
    } finally {
      submitting.value = false
    }
  }

  const handleMixedChannelCancel = () => {
    clearMixedChannelDialog()
  }

  return {
    showMixedChannelWarning,
    mixedChannelWarningDetails,
    mixedChannelWarningRawMessage,
    mixedChannelWarningAction,
    antigravityMixedChannelConfirmed,
    mixedChannelWarningMessageText,
    clearMixedChannelDialog,
    openMixedChannelDialog,
    handleMixedChannelConfirm,
    handleMixedChannelCancel
  }
}

export function normalizeOpenAIEndpointCapabilities(
  values: OpenAIEndpointCapability[]
): OpenAIEndpointCapability[] {
  const allowed: OpenAIEndpointCapability[] = ['chat_completions', 'embeddings', 'seedance']
  const selected = allowed.filter((value) => values.includes(value))
  return selected.length > 0 ? selected : ['chat_completions', 'embeddings']
}

export function useOpenAIEndpointCapabilities(
  openAIResponsesMode: Ref<OpenAIResponsesMode>,
  openAIEndpointCapabilities: Ref<OpenAIEndpointCapability[]>,
  getAccountExtra?: () => Record<string, unknown> | undefined
) {
  const { t } = useI18n()

  const openAITextEndpointCapabilityLabel = computed(() => {
    if (openAIResponsesMode.value === 'force_responses') {
      return t('admin.accounts.openai.capabilityResponses')
    }
    if (openAIResponsesMode.value === 'force_chat_completions') {
      return t('admin.accounts.openai.capabilityChatCompletions')
    }
    const extra = getAccountExtra?.()
    if (extra?.openai_responses_supported === true) {
      return t('admin.accounts.openai.capabilityResponsesAuto')
    }
    if (extra?.openai_responses_supported === false) {
      return t('admin.accounts.openai.capabilityChatCompletionsAuto')
    }
    return t('admin.accounts.openai.capabilityTextAuto')
  })

  const openAIEndpointCapabilityOptions = computed<
    { value: OpenAIEndpointCapability; label: string }[]
  >(() => [
    { value: 'chat_completions', label: openAITextEndpointCapabilityLabel.value },
    { value: 'embeddings', label: t('admin.accounts.openai.capabilityEmbeddings') },
    { value: 'seedance', label: 'Seedance / Ark video' }
  ])

  const openAITextGenerationCapabilityEnabled = computed(() =>
    openAIEndpointCapabilities.value.includes('chat_completions')
  )

  const toggleOpenAIEndpointCapability = (capability: OpenAIEndpointCapability, event?: Event) => {
    if (openAIEndpointCapabilities.value.includes(capability)) {
      if (openAIEndpointCapabilities.value.length <= 1) {
        const input = event?.target as HTMLInputElement | null
        if (input) input.checked = true
        return
      }
      openAIEndpointCapabilities.value = openAIEndpointCapabilities.value.filter(
        (value) => value !== capability
      )
      if (!openAITextGenerationCapabilityEnabled.value) {
        openAIResponsesMode.value = 'auto'
      }
      return
    }
    openAIEndpointCapabilities.value = normalizeOpenAIEndpointCapabilities([
      ...openAIEndpointCapabilities.value,
      capability
    ])
  }

  const applyOpenAIEndpointCapabilities = (credentials: Record<string, unknown>) => {
    const capabilities = normalizeOpenAIEndpointCapabilities(openAIEndpointCapabilities.value)
    if (capabilities.length === 2) {
      delete credentials.openai_capabilities
      return
    }
    credentials.openai_capabilities = capabilities
  }

  return {
    openAIEndpointCapabilityOptions,
    openAITextGenerationCapabilityEnabled,
    toggleOpenAIEndpointCapability,
    applyOpenAIEndpointCapabilities
  }
}

export interface AnthropicOAuthQuotaState {
  windowCostEnabled: boolean
  windowCostLimit: number | null
  windowCostStickyReserve: number | null
  sessionLimitEnabled: boolean
  maxSessions: number | null
  sessionIdleTimeout: number | null
  rpmLimitEnabled: boolean
  baseRpm: number | null
  rpmStrategy: 'tiered' | 'sticky_exempt'
  rpmStickyBuffer: number | null
  userMsgQueueMode: string
  tlsFingerprintEnabled: boolean
  tlsFingerprintProfileId: number | null
  sessionIdMaskingEnabled: boolean
  cacheTTLOverrideEnabled: boolean
  cacheTTLOverrideTarget: string
  customBaseUrlEnabled: boolean
  customBaseUrl: string
}

export function createAnthropicOAuthQuotaState(): AnthropicOAuthQuotaState {
  return {
    windowCostEnabled: false,
    windowCostLimit: null,
    windowCostStickyReserve: null,
    sessionLimitEnabled: false,
    maxSessions: null,
    sessionIdleTimeout: null,
    rpmLimitEnabled: false,
    baseRpm: null,
    rpmStrategy: 'tiered',
    rpmStickyBuffer: null,
    userMsgQueueMode: '',
    tlsFingerprintEnabled: false,
    tlsFingerprintProfileId: null,
    sessionIdMaskingEnabled: false,
    cacheTTLOverrideEnabled: false,
    cacheTTLOverrideTarget: '5m',
    customBaseUrlEnabled: false,
    customBaseUrl: ''
  }
}

export function resetAnthropicOAuthQuotaState(state: AnthropicOAuthQuotaState) {
  Object.assign(state, createAnthropicOAuthQuotaState())
}

export function hydrateAnthropicOAuthQuotaState(
  state: AnthropicOAuthQuotaState,
  account: Account
) {
  resetAnthropicOAuthQuotaState(state)
  if (account.platform !== 'anthropic') return
  if (account.type !== 'oauth' && account.type !== 'setup-token') return

  if (account.window_cost_limit != null && account.window_cost_limit > 0) {
    state.windowCostEnabled = true
    state.windowCostLimit = account.window_cost_limit
    state.windowCostStickyReserve = account.window_cost_sticky_reserve ?? 10
  }
  if (account.max_sessions != null && account.max_sessions > 0) {
    state.sessionLimitEnabled = true
    state.maxSessions = account.max_sessions
    state.sessionIdleTimeout = account.session_idle_timeout_minutes ?? 5
  }
  if (account.base_rpm != null && account.base_rpm > 0) {
    state.rpmLimitEnabled = true
    state.baseRpm = account.base_rpm
    state.rpmStrategy = (account.rpm_strategy as 'tiered' | 'sticky_exempt') || 'tiered'
    state.rpmStickyBuffer = account.rpm_sticky_buffer ?? null
  }
  state.userMsgQueueMode = account.user_msg_queue_mode ?? ''
  if (account.enable_tls_fingerprint === true) {
    state.tlsFingerprintEnabled = true
  }
  state.tlsFingerprintProfileId = account.tls_fingerprint_profile_id ?? null
  if (account.session_id_masking_enabled === true) {
    state.sessionIdMaskingEnabled = true
  }
  if (account.cache_ttl_override_enabled === true) {
    state.cacheTTLOverrideEnabled = true
    state.cacheTTLOverrideTarget = account.cache_ttl_override_target || '5m'
  }
  if (account.custom_base_url_enabled === true) {
    state.customBaseUrlEnabled = true
    state.customBaseUrl = account.custom_base_url || ''
  }
}

export function applyAnthropicOAuthQuotaExtra(
  extra: Record<string, unknown>,
  state: AnthropicOAuthQuotaState,
  mode: 'create' | 'edit'
) {
  if (state.windowCostEnabled && state.windowCostLimit != null && state.windowCostLimit > 0) {
    extra.window_cost_limit = state.windowCostLimit
    extra.window_cost_sticky_reserve = state.windowCostStickyReserve ?? 10
  } else if (mode === 'edit') {
    delete extra.window_cost_limit
    delete extra.window_cost_sticky_reserve
  }

  if (state.sessionLimitEnabled && state.maxSessions != null && state.maxSessions > 0) {
    extra.max_sessions = state.maxSessions
    extra.session_idle_timeout_minutes = state.sessionIdleTimeout ?? 5
  } else if (mode === 'edit') {
    delete extra.max_sessions
    delete extra.session_idle_timeout_minutes
  }

  if (state.rpmLimitEnabled) {
    const DEFAULT_BASE_RPM = 15
    extra.base_rpm = state.baseRpm != null && state.baseRpm > 0 ? state.baseRpm : DEFAULT_BASE_RPM
    extra.rpm_strategy = state.rpmStrategy
    if (state.rpmStickyBuffer != null && state.rpmStickyBuffer > 0) {
      extra.rpm_sticky_buffer = state.rpmStickyBuffer
    } else if (mode === 'edit') {
      delete extra.rpm_sticky_buffer
    }
  } else if (mode === 'edit') {
    delete extra.base_rpm
    delete extra.rpm_strategy
    delete extra.rpm_sticky_buffer
  }

  if (state.userMsgQueueMode) {
    extra.user_msg_queue_mode = state.userMsgQueueMode
  } else if (mode === 'edit') {
    delete extra.user_msg_queue_mode
  }
  if (mode === 'edit') {
    delete extra.user_msg_queue_enabled
  }

  if (state.tlsFingerprintEnabled) {
    extra.enable_tls_fingerprint = true
    if (state.tlsFingerprintProfileId) {
      extra.tls_fingerprint_profile_id = state.tlsFingerprintProfileId
    } else if (mode === 'edit') {
      delete extra.tls_fingerprint_profile_id
    }
  } else if (mode === 'edit') {
    delete extra.enable_tls_fingerprint
    delete extra.tls_fingerprint_profile_id
  }

  if (state.sessionIdMaskingEnabled) {
    extra.session_id_masking_enabled = true
  } else if (mode === 'edit') {
    delete extra.session_id_masking_enabled
  }

  if (state.cacheTTLOverrideEnabled) {
    extra.cache_ttl_override_enabled = true
    extra.cache_ttl_override_target = state.cacheTTLOverrideTarget
  } else if (mode === 'edit') {
    delete extra.cache_ttl_override_enabled
    delete extra.cache_ttl_override_target
  }

  if (state.customBaseUrlEnabled && state.customBaseUrl.trim()) {
    extra.custom_base_url_enabled = true
    extra.custom_base_url = state.customBaseUrl.trim()
  } else if (mode === 'edit') {
    delete extra.custom_base_url_enabled
    delete extra.custom_base_url
  }
}

export interface AccountQuotaLimitsState {
  quotaLimit: number | null
  quotaDailyLimit: number | null
  quotaWeeklyLimit: number | null
  dailyResetMode: 'rolling' | 'fixed' | null
  dailyResetHour: number | null
  weeklyResetMode: 'rolling' | 'fixed' | null
  weeklyResetDay: number | null
  weeklyResetHour: number | null
  resetTimezone: string | null
}

export function createAccountQuotaLimitsState(): AccountQuotaLimitsState {
  return {
    quotaLimit: null,
    quotaDailyLimit: null,
    quotaWeeklyLimit: null,
    dailyResetMode: null,
    dailyResetHour: null,
    weeklyResetMode: null,
    weeklyResetDay: null,
    weeklyResetHour: null,
    resetTimezone: null
  }
}

export function resetAccountQuotaLimitsState(state: AccountQuotaLimitsState) {
  Object.assign(state, createAccountQuotaLimitsState())
}

export function hydrateAccountQuotaLimitsState(
  state: AccountQuotaLimitsState,
  extra: Record<string, unknown> | undefined
) {
  const quotaVal = extra?.quota_limit as number | undefined
  state.quotaLimit = quotaVal && quotaVal > 0 ? quotaVal : null
  const dailyVal = extra?.quota_daily_limit as number | undefined
  state.quotaDailyLimit = dailyVal && dailyVal > 0 ? dailyVal : null
  const weeklyVal = extra?.quota_weekly_limit as number | undefined
  state.quotaWeeklyLimit = weeklyVal && weeklyVal > 0 ? weeklyVal : null
  state.dailyResetMode = (extra?.quota_daily_reset_mode as 'rolling' | 'fixed') || null
  state.dailyResetHour = (extra?.quota_daily_reset_hour as number) ?? null
  state.weeklyResetMode = (extra?.quota_weekly_reset_mode as 'rolling' | 'fixed') || null
  state.weeklyResetDay = (extra?.quota_weekly_reset_day as number) ?? null
  state.weeklyResetHour = (extra?.quota_weekly_reset_hour as number) ?? null
  state.resetTimezone = (extra?.quota_reset_timezone as string) || null
}

export function applyAccountQuotaLimitsExtra(
  extra: Record<string, unknown>,
  state: AccountQuotaLimitsState,
  mode: 'create' | 'edit'
) {
  if (state.quotaLimit != null && state.quotaLimit > 0) {
    extra.quota_limit = state.quotaLimit
  } else if (mode === 'edit') {
    delete extra.quota_limit
  }

  if (state.quotaDailyLimit != null && state.quotaDailyLimit > 0) {
    extra.quota_daily_limit = state.quotaDailyLimit
  } else if (mode === 'edit') {
    delete extra.quota_daily_limit
    delete extra.quota_daily_used
    delete extra.quota_daily_start
  }

  if (state.quotaWeeklyLimit != null && state.quotaWeeklyLimit > 0) {
    extra.quota_weekly_limit = state.quotaWeeklyLimit
  } else if (mode === 'edit') {
    delete extra.quota_weekly_limit
    delete extra.quota_weekly_used
    delete extra.quota_weekly_start
  }

  if (state.dailyResetMode === 'fixed') {
    extra.quota_daily_reset_mode = 'fixed'
    extra.quota_daily_reset_hour = state.dailyResetHour ?? 0
  } else if (mode === 'edit') {
    delete extra.quota_daily_reset_mode
    delete extra.quota_daily_reset_hour
  }

  if (state.weeklyResetMode === 'fixed') {
    extra.quota_weekly_reset_mode = 'fixed'
    extra.quota_weekly_reset_day = state.weeklyResetDay ?? 1
    extra.quota_weekly_reset_hour = state.weeklyResetHour ?? 0
  } else if (mode === 'edit') {
    delete extra.quota_weekly_reset_mode
    delete extra.quota_weekly_reset_day
    delete extra.quota_weekly_reset_hour
  }

  if (state.dailyResetMode === 'fixed' || state.weeklyResetMode === 'fixed') {
    extra.quota_reset_timezone = state.resetTimezone || 'UTC'
  } else if (mode === 'edit') {
    delete extra.quota_reset_timezone
  }
}
