import { resolveDocsOrigin } from '@/utils/docsOrigin'
export { getHomeAgentHighlights, type HomeAgentHighlight } from './homeAgentHighlights'
import { apiSiteRoot } from '@/utils/apiBaseUrl'
import { CC_SWITCH_APPS, type CcSwitchApp } from '@/utils/ccswitchImport'
import { resolveSiteEnvKeyName, resolveSiteProviderSlug } from '@/utils/siteBrand'
import type { GroupPlatform } from '@/types'

export type AgentWorkflow = 'terminal' | 'ide' | 'extension' | 'desktop'
export type AgentFilterKey = 'all' | 'ccswitch' | AgentWorkflow
export type AgentShellOs = 'unix' | 'powershell' | 'cmd'
export type AgentDeviceMode = 'desktop' | 'mobile'
export type MobileProtocolId = 'openai' | 'claude' | 'gemini'
export type MobilePlatformOs = 'ios' | 'android' | 'harmonyos'

export const DESKTOP_ONLY_ANCHORS = new Set(['site-ccswitch-workflow', 'pick-your-agent', 'troubleshooting'])
export const MOBILE_ONLY_ANCHORS = new Set(['mobile-quickstart', 'mobile-apps', 'mobile-protocols', 'mobile-faq'])

export interface MobileDownloadLink {
  label: string
  platform: 'ios' | 'android' | 'play' | 'web'
  href: string
  primary?: boolean
}

export interface MobileProtocolConfig {
  id: MobileProtocolId
  label: string
  badge?: string
  recommended?: boolean
  apiModeLabel: string
  baseUrl: string
  apiPathHint?: string
  endpointPath: string
  defaultModel: string
  modelPresets: string[]
  siteGroupAdvice: string
  ruleNote: string
  pitfallNote?: string
  extraRows?: AgentParamRow[]
}

export interface MobileWorkflowStep {
  step: string
  title: string
  where: string
  description: string
}

export interface MobileProtocolMatrixRow {
  appId: string
  appName: string
  platformsLabel: string
  openaiBaseUrl: string
  claudeBaseUrl: string
  geminiBaseUrl: string
  geminiRuleNote: string
  geminiBareOrigin?: boolean
}

export interface MobileSetupStep {
  title: string
  description: string
  showProtocolParams?: boolean
  calloutTone?: 'info' | 'tip' | 'warning'
  calloutTitle?: string
  calloutText?: string
}

export interface MobileAppGuide {
  id: string
  name: string
  vendor: string
  iconKey: string
  device: 'mobile'
  recommended?: boolean
  openSource?: boolean
  statusBadge?: string
  platforms: MobilePlatformOs[]
  platformsLabel: string
  summary: string
  description: string
  cardHighlight: string
  siteGroupAdvice: string
  defaultProtocol: MobileProtocolId
  protocols: MobileProtocolConfig[]
  downloads: MobileDownloadLink[]
  officialDocsUrl: string
  setupSteps: MobileSetupStep[]
  examplePrompts: string[]
  tips: string[]
  faq: AgentAccordionItem[]
  troubleshooting: AgentAccordionItem[]
}

export interface AgentCodeSnippet {
  label: string
  path?: string
  code: string
  note?: string
  copyKind?: 'command' | 'config' | 'value'
}

export interface AgentParamRow {
  label: string
  value: string
  kind?: 'select' | 'url' | 'apiKey' | 'model' | 'text'
  copyable?: boolean
  hint?: string
}

export interface AgentParamCard {
  title: string
  badge?: string
  description?: string
  rows: AgentParamRow[]
  note?: string
}

export interface AgentSetupStep {
  title: string
  description: string
  paramCards?: AgentParamCard[]
  snippets?: Partial<Record<AgentShellOs, AgentCodeSnippet[]>>
  genericSnippets?: AgentCodeSnippet[]
  links?: { label: string; href?: string; to?: string }[]
}

export interface AgentAccordionItem {
  question: string
  answer: string
}

export interface AgentCcSwitchProfile {
  supported: boolean
  oneClickInstallInApp: boolean
  appIds: CcSwitchApp[]
  appLabel: string
  sidebarName: string
  installNote: string
  endpoint: string
  protocolLabel: string
  defaultModel: string
  importHint: string
}

export interface AgentGuide {
  id: string
  name: string
  vendor: string
  iconKey: string
  platform?: GroupPlatform
  summary: string
  description: string
  workflows: AgentWorkflow[]
  recommended?: boolean
  openSource?: boolean
  siteGroupAdvice: string
  protocolLabel: string
  endpointPath: string
  baseUrl: string
  baseUrlRule: string
  defaultModel: string
  modelPresets: string[]
  officialDocsUrl: string
  launchCommand: string
  firstLaunchNote: string
  ccSwitch: AgentCcSwitchProfile
  manualSteps: AgentSetupStep[]
  verifyCommands: Partial<Record<AgentShellOs, string>>
  examplePrompts: string[]
  tips: string[]
  faq: AgentAccordionItem[]
  troubleshooting: AgentAccordionItem[]
}

export interface SiteWorkflowStep {
  step: string
  title: string
  where: string
  description: string
  tip?: string
}

export interface AgentConceptCard {
  title: string
  description: string
}

export interface AgentTradeoffItem {
  left: string
  right: string
  summary: string
}

export interface AgentSetupCatalog {
  origin: string
  v1BaseUrl: string
  v1BetaBaseUrl: string
  ccSwitchUrl: string
  ccSwitchRepoUrl: string
  ccSwitchApps: readonly CcSwitchApp[]
  siteWorkflowSteps: SiteWorkflowStep[]
  agents: AgentGuide[]
  keyConcepts: AgentConceptCard[]
  tradeoffs: AgentTradeoffItem[]
  globalTroubleshooting: AgentAccordionItem[]
  mobileWorkflowSteps: MobileWorkflowStep[]
  mobileProtocolMatrix: MobileProtocolMatrixRow[]
  mobileAgents: MobileAppGuide[]
  mobileGlobalFaq: AgentAccordionItem[]
}

export const CC_SWITCH_HOME_ZH = 'https://ccswitch.io/zh/'
export const CC_SWITCH_HOME_EN = 'https://ccswitch.io/en/'
export const CC_SWITCH_REPO_URL = 'https://github.com/farion1231/cc-switch'

export function resolveAgentGatewayOrigin(configuredBaseUrl: string | null | undefined, browserOrigin: string): string {
  const configuredRoot = apiSiteRoot(configuredBaseUrl)
  if (configuredRoot) {
    const resolved = resolveDocsOrigin(configuredRoot)
    if (resolved !== 'http://localhost' || /^https?:\/\/localhost(?::\d+)?(?:\/|$)/i.test(configuredRoot)) {
      return configuredRoot
    }
  }
  return resolveDocsOrigin(browserOrigin)
}

export interface SiteDefaultModels {
  claude?: string
  codex?: string
  gemini?: string
  geminiUsesAntigravity?: boolean
  grok?: string
  opencode?: string
}

export interface AgentSetupCatalogOptions {
  siteName?: string
  isSubsite?: boolean
  /** Live default model IDs derived from the site's Model Plaza when available. */
  siteDefaultModels?: SiteDefaultModels
}

export interface PlazaModelGroupLike {
  platform?: string
  models?: Array<{ name?: string; platform?: string; output_modalities?: string[] }>
}

/**
 * Strict allowlist for model IDs interpolated into copyable shell / PowerShell / CMD / TOML / .env snippets.
 * Forbids whitespace, newlines, quotes, shell metacharacters, and leading hyphens (CLI flag injection).
 * Permits only an optional literal trailing `[1m]`/`[1M]` Claude Code long-context selector (never arbitrary `[...]`).
 */
export const SAFE_MODEL_ID_RE = /^[A-Za-z0-9][A-Za-z0-9._:/@-]{0,127}(?:\[1[mM]\])?$/

function sanitizeModelId(raw: string | undefined, fallback: string): string {
  const cleaned = (raw ?? '').trim()
  return cleaned && SAFE_MODEL_ID_RE.test(cleaned) ? cleaned : fallback
}

const NON_CHAT_PLAZA_MODEL_RE =
  /^(deepseek-tools-|gpt-image|sora|grok-imagine|doubao-seedance|codex-auto-review|imagen|veo)|(?:^|-)embedding(?:-|$)|-image(?:-|$)/i

const EFFORT_OR_VARIANT_SUFFIX_RE =
  /-(low|medium|high|xhigh|tiered|sonar|fast|preview|highspeed|legal|exp|20\d{6}|\d{4})$/i

function parseModelVersionTuple(id: string): number[] {
  const matches = id.match(/\d+(?:\.\d+)?/g)
  if (!matches) return [0]
  return matches.flatMap((part) => part.split('.').map((seg) => Number(seg) || 0))
}

function compareModelVersionDesc(a: string, b: string): number {
  const aVariant = EFFORT_OR_VARIANT_SUFFIX_RE.test(a) ? 1 : 0
  const bVariant = EFFORT_OR_VARIANT_SUFFIX_RE.test(b) ? 1 : 0
  if (aVariant !== bVariant) return aVariant - bVariant

  const aVer = parseModelVersionTuple(a)
  const bVer = parseModelVersionTuple(b)
  const len = Math.max(aVer.length, bVer.length)
  for (let i = 0; i < len; i += 1) {
    const diff = (bVer[i] ?? 0) - (aVer[i] ?? 0)
    if (diff !== 0) return diff
  }
  return a.localeCompare(b)
}

function rankPlazaPlatformModels(models: string[], platform?: string): string[] {
  const deduped = Array.from(new Set(models.map((m) => m.trim()).filter(Boolean)))
  const chatModels = deduped.filter((id) => !NON_CHAT_PLAZA_MODEL_RE.test(id))
  if (platform === 'anthropic') {
    const claude = chatModels.filter((id) => /^claude-/i.test(id)).sort(compareModelVersionDesc)
    const others = chatModels.filter((id) => !/^claude-/i.test(id)).sort(compareModelVersionDesc)
    return [...claude, ...others]
  }
  if (platform === 'openai') {
    const gpt = chatModels.filter((id) => /^(gpt-|o[134])/i.test(id)).sort(compareModelVersionDesc)
    const others = chatModels.filter((id) => !/^(gpt-|o[134])/i.test(id)).sort(compareModelVersionDesc)
    return [...gpt, ...others]
  }
  if (platform === 'gemini') {
    const gemini = chatModels.filter((id) => /^gemini-/i.test(id)).sort(compareModelVersionDesc)
    const others = chatModels.filter((id) => !/^gemini-/i.test(id)).sort(compareModelVersionDesc)
    return [...gemini, ...others]
  }
  if (platform === 'grok') {
    const grok = chatModels.filter((id) => /^grok-/i.test(id)).sort(compareModelVersionDesc)
    const others = chatModels.filter((id) => !/^grok-/i.test(id)).sort(compareModelVersionDesc)
    return [...grok, ...others]
  }
  if (platform === 'deepseek') {
    const ds = chatModels.filter((id) => /^deepseek-/i.test(id)).sort(compareModelVersionDesc)
    const others = chatModels.filter((id) => !/^deepseek-/i.test(id)).sort(compareModelVersionDesc)
    return [...ds, ...others]
  }
  return chatModels.sort(compareModelVersionDesc)
}

/**
 * Ranks live models returned by GET /v1/models or /v1beta/models so the newest
 * base chat models for the target platform (and newest cross-platform models
 * when a key belongs to another platform, e.g. a GPT key used on Claude Code)
 * appear first instead of raw ascending alphabetical order.
 */
export function rankAgentLiveModels(models: readonly string[], platform?: string): string[] {
  const deduped = Array.from(new Set(models.map((m) => m.trim()).filter(Boolean)))
  if (!deduped.length) return []
  const rankedChat = rankPlazaPlatformModels(deduped, platform)
  if (rankedChat.length > 0) {
    const seen = new Set(rankedChat)
    const remaining = deduped.filter((id) => !seen.has(id)).sort(compareModelVersionDesc)
    return [...rankedChat, ...remaining]
  }
  return deduped.sort(compareModelVersionDesc)
}

function collectPlazaModelsByPlatform(groups: readonly PlazaModelGroupLike[]): Map<string, string[]> {
  const raw = new Map<string, string[]>()
  for (const group of groups) {
    const groupPlat = (group.platform || '').trim().toLowerCase()
    for (const model of group.models ?? []) {
      if (typeof model?.name !== 'string') continue
      const name = model.name.trim()
      if (!name || !SAFE_MODEL_ID_RE.test(name)) continue
      if (
        Array.isArray(model.output_modalities) &&
        model.output_modalities.length > 0 &&
        !model.output_modalities.includes('text')
      ) {
        continue
      }
      const plat = (model.platform || groupPlat).trim().toLowerCase()
      if (!plat) continue
      const list = raw.get(plat) ?? []
      list.push(name)
      raw.set(plat, list)
    }
  }
  const ranked = new Map<string, string[]>()
  for (const [plat, list] of raw.entries()) {
    const sorted = rankPlazaPlatformModels(list, plat)
    if (sorted.length > 0) ranked.set(plat, sorted)
  }
  return ranked
}

/**
 * Extracts real live site models from public Model Plaza groups for a desktop agent.
 * Returns clean base models ranked ahead of effort/tier variants so presets stay concise & accurate.
 */
export function extractPlazaModelsForAgent(
  groups: readonly PlazaModelGroupLike[],
  agent: Pick<AgentGuide, 'id' | 'platform'>,
): string[] {
  if (!groups.length) return []
  const byPlatform = collectPlazaModelsByPlatform(groups)
  if (agent.platform) {
    const exact = byPlatform.get(agent.platform)
    if (exact?.length) return exact
    if (agent.platform === 'gemini') {
      const ag = byPlatform.get('antigravity')
      if (ag?.length) return ag
    }
    return []
  }
  // Multi-protocol agents: pick top flagship from each live platform in priority order.
  const order = ['anthropic', 'openai', 'gemini', 'grok', 'deepseek', 'zhipu', 'kimi', 'minimax']
  const picked: string[] = []
  const seen = new Set<string>()
  for (const plat of order) {
    const first = byPlatform.get(plat)?.[0]
    if (first && !seen.has(first)) {
      seen.add(first)
      picked.push(first)
    }
  }
  for (const list of byPlatform.values()) {
    for (const id of list) {
      if (!seen.has(id)) {
        seen.add(id)
        picked.push(id)
      }
    }
  }
  return picked
}

/**
 * Extracts real live site models from public Model Plaza groups for a mobile protocol tab.
 */
export function extractPlazaModelsForMobileProtocol(
  groups: readonly PlazaModelGroupLike[],
  protocolId: MobileProtocolId,
): string[] {
  if (!groups.length) return []
  const byPlatform = collectPlazaModelsByPlatform(groups)
  if (protocolId === 'claude') {
    return byPlatform.get('anthropic') ?? []
  }
  if (protocolId === 'gemini') {
    return byPlatform.get('gemini') ?? byPlatform.get('antigravity') ?? []
  }
  // OpenAI Compatible: surface top live models across platforms.
  return extractPlazaModelsForAgent(groups, { id: 'opencode', platform: undefined })
}

/** Derives per-platform default models from Model Plaza groups for getAgentSetupCatalog. */
export function resolveSiteDefaultModelsFromPlaza(
  groups: readonly PlazaModelGroupLike[],
): SiteDefaultModels {
  if (!groups.length) return {}
  const byPlatform = collectPlazaModelsByPlatform(groups)
  const claude = byPlatform.get('anthropic')?.[0]
  const codex = byPlatform.get('openai')?.[0]
  const nativeGemini = byPlatform.get('gemini')?.[0]
  const antigravityGemini = byPlatform.get('antigravity')?.[0]
  const gemini = nativeGemini ?? antigravityGemini
  const geminiUsesAntigravity = Boolean(!nativeGemini && antigravityGemini)
  const grok = byPlatform.get('grok')?.[0]
  const opencode = claude || codex || gemini || grok
  return {
    ...(claude ? { claude } : {}),
    ...(codex ? { codex } : {}),
    ...(gemini ? { gemini } : {}),
    ...(geminiUsesAntigravity ? { geminiUsesAntigravity: true } : {}),
    ...(grok ? { grok } : {}),
    ...(opencode ? { opencode } : {}),
  }
}

export function getAgentSetupCatalog(
  locale: string,
  originValue: string,
  modelOverride = '',
  apiKeyOverride = '',
  options: AgentSetupCatalogOptions = {},
): AgentSetupCatalog {
  const zh = locale.toLowerCase().startsWith('zh')
  const l = (cn: string, en: string) => (zh ? cn : en)
  const origin = resolveAgentGatewayOrigin(originValue, originValue)
  const v1Base = `${origin}/v1`
  const v1BetaBase = `${origin}/v1beta`
  const rawOverride = modelOverride.trim()
  const customModel = rawOverride && SAFE_MODEL_ID_RE.test(rawOverride) ? rawOverride : ''
  const pickModel = (fallback: string) => customModel || fallback
  const apiKey = apiKeyOverride.trim() || 'YOUR_API_KEY'
  const ccSwitchUrl = zh ? CC_SWITCH_HOME_ZH : CC_SWITCH_HOME_EN
  const providerSlug = resolveSiteProviderSlug(options.siteName, {
    isSubsite: options.isSubsite,
    fallbackOrigin: origin,
    defaultSlug: 'gateway',
  })
  const routedEnvKey = resolveSiteEnvKeyName(providerSlug)
  const keyCheckPath = '/v1/account/key'
  const accountSummaryPath = '/v1/account/summary'

  const siteDefaults = options.siteDefaultModels ?? {}
  const claudeDefault = sanitizeModelId(siteDefaults.claude, 'claude-sonnet-5-5')
  const codexDefault = sanitizeModelId(siteDefaults.codex, 'gpt-6.2-sol')
  const geminiDefault = sanitizeModelId(siteDefaults.gemini, 'gemini-4-neon')
  const geminiBaseOrigin = siteDefaults.geminiUsesAntigravity && !customModel ? `${origin}/antigravity` : origin
  const grokDefault = sanitizeModelId(siteDefaults.grok, 'grok-4.7')
  const openCodeDefault = sanitizeModelId(siteDefaults.opencode, claudeDefault)

  const claudeModel = customModel
  const claudeConcreteModel = pickModel(claudeDefault)
  const codexModel = pickModel(codexDefault)
  const geminiModel = pickModel(geminiDefault)
  const geminiCliModelArg = geminiModel.includes('[') ? `"${geminiModel}"` : geminiModel
  const grokModel = pickModel(grokDefault)
  const openCodeModel = pickModel(openCodeDefault)
  const deepSeekClaudeModel = 'deepseek-flash[1m]'
  const deepSeekClaudeBaseUrl = `${origin}/anthropic`
  const deepSeekClaudeEnv = {
    ANTHROPIC_BASE_URL: deepSeekClaudeBaseUrl,
    ANTHROPIC_AUTH_TOKEN: apiKey,
    ANTHROPIC_MODEL: deepSeekClaudeModel,
    ANTHROPIC_DEFAULT_OPUS_MODEL: deepSeekClaudeModel,
    ANTHROPIC_DEFAULT_SONNET_MODEL: deepSeekClaudeModel,
    ANTHROPIC_DEFAULT_HAIKU_MODEL: deepSeekClaudeModel,
    CLAUDE_CODE_SUBAGENT_MODEL: deepSeekClaudeModel,
    CLAUDE_CODE_EFFORT_LEVEL: 'max',
    CLAUDE_CODE_AUTO_COMPACT_WINDOW: '786432',
    CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC: '1',
  }
  const deepSeekCodexModel = 'deepseek-flash'
  const deepSeekCodexToml = [
    `model_provider = "${providerSlug}"`,
    `model = "${deepSeekCodexModel}"`,
    `review_model = "${deepSeekCodexModel}"`,
    'preferred_auth_method = "apikey"',
    'forced_login_method = "api"',
    'model_reasoning_effort = "high"',
    'show_raw_agent_reasoning = true',
    'suppress_unstable_features_warning = true',
    'disable_response_storage = true',
    '',
    `[model_providers.${providerSlug}]`,
    'name = "DeepSeek"',
    `base_url = "${v1Base}"`,
    `model_catalog_url = "${v1Base}/models"`,
    `env_key = "${routedEnvKey}"`,
    'wire_api = "responses"',
    'requires_openai_auth = false',
    'supports_websockets = false',
    '',
    '[desktop]',
    'enabled-reasoning-efforts = ["low", "medium", "high", "xhigh", "ultra", "max"]',
  ].join('\n')

  const siteWorkflowSteps: SiteWorkflowStep[] = [
    {
      step: '01',
      title: l('在 CC Switch 装智能体', 'Install agent in CC Switch'),
      where: l('CC Switch → 应用', 'CC Switch → Apps'),
      description: l(
        '左下角点「应用」，找到工具点「安装」并打开左侧栏开关。',
        'Open Apps in the bottom-left, click Install, and toggle it on.',
      ),
    },
    {
      step: '02',
      title: l('在本站创建 API 密钥', 'Create an API key here'),
      where: l('控制台 → API 密钥', 'Console → API Keys'),
      description: l(
        '选对应平台分组即可；想一把密钥通配多款 Agent，开启「智能路由」。',
        'Bind a group—or turn on Smart Routing to share one key across agents.',
      ),
    },
    {
      step: '03',
      title: l('点「导入到 CCS」', 'Click "Import to CCS"'),
      where: l('密钥明文回执', 'Key receipt dialog'),
      description: l(
        '在回执弹窗点「导入到 CCS」，选应用与模型确认，自动写入端点与余额。',
        'Click "Import to CCS" in the receipt, pick the app & model, and confirm.',
      ),
    },
    {
      step: '04',
      title: l('启用并开始使用', 'Activate & launch'),
      where: l('CC Switch → 启用', 'CC Switch → Activate'),
      description: l(
        '回 CC Switch 点「启用」，新开终端运行启动命令，用量可在「使用记录」核对。',
        'Click Activate in CC Switch, open a fresh terminal, and track usage here.',
      ),
    },
  ]

  const agents: AgentGuide[] = [
    {
      id: 'claude-code',
      name: 'Claude Code',
      vendor: 'Anthropic',
      iconKey: 'anthropic',
      platform: 'anthropic',
      recommended: true,
      summary: l(
        'Anthropic 终端编程 Agent，支持 Prompt 缓存。',
        'Anthropic terminal agent with native prompt caching.',
      ),
      description: l(
        '走 Anthropic Messages 协议。在 CC Switch「应用」安装后，从本站密钥回执点「导入到 CCS」即可开用。',
        'Uses Anthropic Messages. Install in CC Switch → Apps, then push your key via "Import to CCS".',
      ),
      workflows: ['terminal', 'extension'],
      siteGroupAdvice: l('Anthropic 分组 / 智能路由', 'Anthropic / Smart Routing'),
      protocolLabel: 'Anthropic Messages',
      endpointPath: '/v1/messages',
      baseUrl: origin,
      baseUrlRule: l('CCS 一键导入自动填裸域名；即使手动填成 /v1，本站网关也会自动折叠重复前缀。', 'CCS writes the bare origin automatically; even if /v1 is added manually, this gateway folds duplicates.'),
      defaultModel: claudeDefault,
      modelPresets: ['claude-sonnet-5-5', 'claude-opus-5-5', 'claude-sonnet-4-6', 'claude-opus-4-6'],
      officialDocsUrl: 'https://docs.anthropic.com/en/docs/claude-code',
      launchCommand: 'claude',
      firstLaunchNote: l('首次启动如果弹出 Anthropic 登录引导，保持 CC Switch 处于「使用中」并新开终端后即可直接走中转密钥，无需官方账号。', 'With CC Switch active and a fresh terminal, Claude Code authenticates via the imported key without needing an Anthropic account.'),
      ccSwitch: {
        supported: true,
        oneClickInstallInApp: true,
        appIds: ['claude'],
        appLabel: 'Claude Code (app=claude)',
        sidebarName: 'Claude Code',
        installNote: l('在 CC Switch 左下角「应用」找到 Claude Code 点击「安装」，安装完成后打开右侧开关显示在左侧栏。', 'In CC Switch → Apps, click Install next to Claude Code and enable its sidebar toggle.'),
        endpoint: origin,
        protocolLabel: 'Anthropic Messages',
        defaultModel: claudeDefault,
        importHint: l(
          '在控制台「API 密钥」新建或查看密钥 → 点击「导入到 CCS」→ 应用选 Claude Code → 从下拉列表选择本密钥可用模型（默认跟随平台），确认后自动写入端点、密钥、CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC 及余额查询脚本。',
          'In Console → API Keys, click "Import to CCS" → Claude Code → choose an allowed model from the live list to write endpoint, key, and balance tracking automatically.',
        ),
      },
      manualSteps: [
        {
          title: l('配置环境变量或写入 settings.json', 'Set environment variables or write settings.json'),
          description: l(
            '推荐写入 settings.json（保存后永久生效，VS Code 的 Claude Code 插件也会共用）；如果只是临时试用，直接复制第一段终端命令运行即可。',
            'Writing settings.json persists across restarts and is shared with the VS Code extension; use the terminal snippet for a quick temporary test.',
          ),
          snippets: {
            unix: [
              {
                label: 'Terminal (临时生效)',
                copyKind: 'command',
                code: [
                  `export ANTHROPIC_BASE_URL="${origin}"`,
                  `export ANTHROPIC_AUTH_TOKEN="${apiKey}"`,
                  ...(claudeModel ? [`export ANTHROPIC_MODEL="${claudeModel}"`] : []),
                  'export CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1',
                ].join('\n'),
              },
              {
                label: '~/.claude/settings.json',
                path: '~/.claude/settings.json',
                copyKind: 'config',
                code: JSON.stringify(
                  {
                    $schema: 'https://json.schemastore.org/claude-code-settings.json',
                    env: {
                      ANTHROPIC_BASE_URL: origin,
                      ANTHROPIC_AUTH_TOKEN: apiKey,
                      ...(claudeModel ? { ANTHROPIC_MODEL: claudeModel } : {}),
                      CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC: '1',
                    },
                  },
                  null,
                  2,
                ),
                note: l('保存后重开终端或 VS Code 即生效；VS Code 的 Claude Code 扩展会共用此文件。', 'Restart your terminal or VS Code after saving; the VS Code extension reads this file too.'),
              },
            ],
            powershell: [
              {
                label: 'PowerShell',
                copyKind: 'command',
                code: [
                  `$env:ANTHROPIC_BASE_URL="${origin}"`,
                  `$env:ANTHROPIC_AUTH_TOKEN="${apiKey}"`,
                  ...(claudeModel ? [`$env:ANTHROPIC_MODEL="${claudeModel}"`] : []),
                  '$env:CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1',
                ].join('\n'),
              },
              {
                label: '%USERPROFILE%\\.claude\\settings.json',
                path: '%USERPROFILE%\\.claude\\settings.json',
                copyKind: 'config',
                code: JSON.stringify(
                  {
                    $schema: 'https://json.schemastore.org/claude-code-settings.json',
                    env: {
                      ANTHROPIC_BASE_URL: origin,
                      ANTHROPIC_AUTH_TOKEN: apiKey,
                      ...(claudeModel ? { ANTHROPIC_MODEL: claudeModel } : {}),
                      CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC: '1',
                    },
                  },
                  null,
                  2,
                ),
              },
            ],
            cmd: [
              {
                label: 'Command Prompt',
                copyKind: 'command',
                code: [
                  `set ANTHROPIC_BASE_URL=${origin}`,
                  `set ANTHROPIC_AUTH_TOKEN=${apiKey}`,
                  ...(claudeModel ? [`set ANTHROPIC_MODEL=${claudeModel}`] : []),
                  'set CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1',
                ].join('\n'),
              },
              {
                label: '%USERPROFILE%\\.claude\\settings.json',
                path: '%USERPROFILE%\\.claude\\settings.json',
                copyKind: 'config',
                code: JSON.stringify(
                  {
                    $schema: 'https://json.schemastore.org/claude-code-settings.json',
                    env: {
                      ANTHROPIC_BASE_URL: origin,
                      ANTHROPIC_AUTH_TOKEN: apiKey,
                      ...(claudeModel ? { ANTHROPIC_MODEL: claudeModel } : {}),
                      CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC: '1',
                    },
                  },
                  null,
                  2,
                ),
              },
            ],
          },
        },
        {
          title: l('在项目根目录启动', 'Launch in your repository'),
          description: l('确认未装 CLI 时可从 CC Switch「应用」一键装或参考官方安装指南，随后在项目目录运行 claude。', 'Run claude inside your project folder once installed.'),
          genericSnippets: [{ label: 'Shell', copyKind: 'command', code: 'cd your-project\nclaude' }],
        },
        {
          title: l('DeepSeek 分组专用模板（可选）', 'DeepSeek group template (optional)'),
          description: l(
            '如使用本站 DeepSeek 分组跑 Claude Code，将 ANTHROPIC_BASE_URL 设为站点地址加 /anthropic，模型统一设为 "deepseek-flash[1m]"（保留双引号防止 Shell 展开方括号），并设置 CLAUDE_CODE_EFFORT_LEVEL=max 与 CLAUDE_CODE_AUTO_COMPACT_WINDOW=786432。',
            'When running Claude Code on a DeepSeek group, set ANTHROPIC_BASE_URL to origin + /anthropic, pin models to "deepseek-flash[1m]" (keep double quotes to prevent shell bracket globbing), and enable CLAUDE_CODE_EFFORT_LEVEL=max with CLAUDE_CODE_AUTO_COMPACT_WINDOW=786432.',
          ),
          snippets: {
            unix: [
              {
                label: 'Terminal (DeepSeek)',
                copyKind: 'command',
                code: Object.entries(deepSeekClaudeEnv)
                  .map(([name, value]) => `export ${name}="${value}"`)
                  .join('\n'),
              },
              {
                label: '~/.claude/settings.json (DeepSeek)',
                path: '~/.claude/settings.json',
                copyKind: 'config',
                code: JSON.stringify(
                  {
                    $schema: 'https://json.schemastore.org/claude-code-settings.json',
                    env: deepSeekClaudeEnv,
                  },
                  null,
                  2,
                ),
              },
            ],
            powershell: [
              {
                label: 'PowerShell (DeepSeek)',
                copyKind: 'command',
                code: Object.entries(deepSeekClaudeEnv)
                  .map(([name, value]) => `$env:${name}="${value}"`)
                  .join('\n'),
              },
              {
                label: '%USERPROFILE%\\.claude\\settings.json (DeepSeek)',
                path: '%USERPROFILE%\\.claude\\settings.json',
                copyKind: 'config',
                code: JSON.stringify(
                  {
                    $schema: 'https://json.schemastore.org/claude-code-settings.json',
                    env: deepSeekClaudeEnv,
                  },
                  null,
                  2,
                ),
              },
            ],
            cmd: [
              {
                label: 'Command Prompt (DeepSeek)',
                copyKind: 'command',
                code: Object.entries(deepSeekClaudeEnv)
                  .map(([name, value]) => `set ${name}=${value}`)
                  .join('\n'),
              },
              {
                label: '%USERPROFILE%\\.claude\\settings.json (DeepSeek)',
                path: '%USERPROFILE%\\.claude\\settings.json',
                copyKind: 'config',
                code: JSON.stringify(
                  {
                    $schema: 'https://json.schemastore.org/claude-code-settings.json',
                    env: deepSeekClaudeEnv,
                  },
                  null,
                  2,
                ),
              },
            ],
          },
        },
      ],
      verifyCommands: {
        unix: `curl ${origin}/v1/models \\\n  -H "Authorization: Bearer ${apiKey}"`,
        powershell: `Invoke-RestMethod -Uri "${origin}/v1/models" \`\n  -Headers @{ Authorization = "Bearer ${apiKey}" }`,
        cmd: `curl ${origin}/v1/models -H "Authorization: Bearer ${apiKey}"`,
      },
      examplePrompts: [
        l('帮我梳理当前仓库的目录结构、核心入口文件和运行测试的命令。', 'Summarize this repository structure, entry points, and test commands.'),
        l('阅读最近一次 git diff，检查有没有边界条件遗漏或潜在回归。', 'Review the latest git diff for edge cases or regressions.'),
      ],
      tips: [
        l('在本站创建「智能路由」密钥绑定多个 Anthropic 分组后，网关会综合可用率、缓存率、首字速度与倍率选组并粘住当前会话，减少缓存重复创建。', 'With Smart Routing across Anthropic groups, the gateway chooses the best group and sticks per session to preserve prompt cache hits.'),
        l('如果要在 Claude Code 里用本站的 Grok / DeepSeek / MiniMax 分组，可在控制台「使用密钥 → Claude Code」查看对应的模型别名映射。', 'To run Grok, DeepSeek, or MiniMax groups through Claude Code, check the model-alias env vars in Console → Use Key.'),
        l('CC Switch 导入的供应商默认自带本站余额查询脚本，在 CC Switch 卡片上就能直接看到实时余额。', 'Imported CC Switch providers include this site’s balance script automatically.'),
      ],
      faq: [
        {
          question: l('在 CC Switch 启用后，Claude Code 还是连官方或报 401？', 'Still hits official API or returns 401 after enabling in CC Switch?'),
          answer: l(
            '先检查当前终端是否之前手动 export 过 ANTHROPIC_BASE_URL / ANTHROPIC_AUTH_TOKEN / ANTHROPIC_API_KEY（Shell 环境变量优先级高于 settings.json）。关闭旧终端新开一个窗口再执行 claude 即可。',
            'Shell env vars override settings.json. Open a fresh terminal without stale ANTHROPIC_* exports and run claude again.',
          ),
        },
        {
          question: l('用 CC Switch 配好 Claude Code 后，VS Code 插件还要再配吗？', 'Do I need to configure the Claude Code VS Code extension separately?'),
          answer: l(
            '不需要。VS Code 里的 Claude Code 官方扩展直接读取同一份 ~/.claude/settings.json，在 CC Switch 点启用后重载 VS Code 窗口即可。',
            'No. The official VS Code extension reads ~/.claude/settings.json directly—just reload VS Code after activating in CC Switch.',
          ),
        },
        {
          question: l('怎么把同一把密钥既导入给 Claude Code 又导入给 Codex？', 'Can I import the same key into both Claude Code and Codex?'),
          answer: l(
            '可以。在本站创建密钥时开启「智能路由」，同时添加 Anthropic 分组和 OpenAI 分组；然后分别点两次「导入到 CCS」，一次选 Claude Code，一次选 Codex 即可。',
            'Yes. Create a Smart Routing key with both Anthropic and OpenAI groups, then click "Import to CCS" twice—once for Claude Code and once for Codex.',
          ),
        },
      ],
      troubleshooting: [
        {
          question: l('提示 403 或提示模型不可用', '403 Forbidden or model unavailable'),
          answer: l(
            '打开本站「API 密钥」确认密钥绑定的分组包含你选的模型，并核对账户余额、密钥额度上限或 IP 白名单。',
            'Check the key’s bound groups, wallet balance, quota cap, and IP allow-list in Console → API Keys.',
          ),
        },
        {
          question: l('手动填 Base URL 时多写了 /v1 会报错吗？', 'Will adding /v1 manually break Claude Code?'),
          answer: l(
            '不会。本站网关会自动把重复的 /v1/v1/messages 折叠为 /v1/messages，但仍推荐用裸域名保持规范。',
            'No—this gateway auto-folds /v1/v1/messages into /v1/messages, though the bare origin is still recommended.',
          ),
        },
      ],
    },
    {
      id: 'codex',
      name: 'Codex',
      vendor: 'OpenAI',
      iconKey: 'openai',
      platform: 'openai',
      recommended: true,
      openSource: true,
      summary: l(
        'OpenAI 终端与桌面 Agent，自动生成 config.toml。',
        'OpenAI CLI & desktop agent with auto-generated TOML config.',
      ),
      description: l(
        '走 OpenAI Responses 协议。在 CC Switch 安装后，从本站密钥一键「导入到 CCS → Codex」即可。',
        'Uses OpenAI Responses. Install in CC Switch → Apps and import directly via "Import to CCS" → Codex.',
      ),
      workflows: ['terminal', 'desktop', 'extension'],
      siteGroupAdvice: l('OpenAI 分组 / 智能路由', 'OpenAI / Smart Routing'),
      protocolLabel: 'OpenAI Responses',
      endpointPath: '/v1/responses',
      baseUrl: v1Base,
      baseUrlRule: l('CCS 导入自动配好 Responses 协议与端点；手动写 config.toml 时 base_url 填带 /v1 的地址。', 'CCS sets Responses protocol automatically; manual config.toml uses the /v1 base URL.'),
      defaultModel: codexDefault,
      modelPresets: ['gpt-6.2-sol', 'gpt-6.2-astra', 'gpt-6.1-sol', 'gpt-5.6-sol'],
      officialDocsUrl: 'https://developers.openai.com/codex/',
      launchCommand: 'codex',
      firstLaunchNote: l('启动后输入 /model 可查看当前可用的模型列表；若需在本站拉取完整模型清单，也可在控制台「使用密钥 → Codex」下载 codex-models.json。', 'Run /model inside Codex to verify available models; Console → Use Key can also fetch codex-models.json.'),
      ccSwitch: {
        supported: true,
        oneClickInstallInApp: true,
        appIds: ['codex'],
        appLabel: 'Codex (app=codex)',
        sidebarName: 'Codex',
        installNote: l('在 CC Switch 左下角「应用」找到 Codex 点「安装」，并打开右侧开关。', 'In CC Switch → Apps, click Install next to Codex and toggle it on.'),
        endpoint: origin,
        protocolLabel: 'OpenAI Responses',
        defaultModel: codexDefault,
        importHint: l(
          `对 OpenAI 分组（或含 OpenAI 的智能路由）密钥点「导入到 CCS」→ 应用选 Codex → 选择推荐模型（如 ${codexDefault}），CC Switch 会自动写好 config.toml、auth.json 与余额查询脚本。`,
          `Click "Import to CCS" → Codex on an OpenAI or Smart Routing key (e.g. ${codexDefault}) to auto-generate config.toml, auth.json, and usage tracking.`,
        ),
      },
      manualSteps: [
        {
          title: l('写入 config.toml 与 auth.json', 'Write config.toml and auth.json'),
          description: l(
            '把下面两份配置文件保存到对应路径即可；如果不想自己找文件夹，也可切到右上角「CC Switch 一键导入」自动写入。',
            'Save the two config files below to their paths, or switch to "CC Switch 1-click" above to write them automatically.',
          ),
          snippets: {
            unix: [
              {
                label: '~/.codex/config.toml',
                path: '~/.codex/config.toml',
                copyKind: 'config',
                code: [
                  'model_provider = "OpenAI"',
                  `model = "${codexModel}"`,
                  `review_model = "${codexModel}"`,
                  'disable_response_storage = true',
                  'network_access = "enabled"',
                  '',
                  '[model_providers.OpenAI]',
                  'name = "OpenAI"',
                  `base_url = "${v1Base}"`,
                  `model_catalog_url = "${v1Base}/models"`,
                  'wire_api = "responses"',
                  'requires_openai_auth = true',
                ].join('\n'),
              },
              {
                label: '~/.codex/auth.json',
                path: '~/.codex/auth.json',
                copyKind: 'config',
                code: JSON.stringify({ OPENAI_API_KEY: apiKey }, null, 2),
                note: l(`如走非 OpenAI 分组路由，把 requires_openai_auth 改为 false，并加 supports_websockets = false 与 env_key = "${routedEnvKey}"。`, `For non-OpenAI routed groups, set requires_openai_auth = false, supports_websockets = false, and env_key = "${routedEnvKey}".`),
              },
            ],
            powershell: [
              {
                label: '%USERPROFILE%\\.codex\\config.toml',
                path: '%USERPROFILE%\\.codex\\config.toml',
                copyKind: 'config',
                code: [
                  'model_provider = "OpenAI"',
                  `model = "${codexModel}"`,
                  `review_model = "${codexModel}"`,
                  'disable_response_storage = true',
                  'network_access = "enabled"',
                  'windows_wsl_setup_acknowledged = true',
                  '',
                  '[model_providers.OpenAI]',
                  'name = "OpenAI"',
                  `base_url = "${v1Base}"`,
                  `model_catalog_url = "${v1Base}/models"`,
                  'wire_api = "responses"',
                  'requires_openai_auth = true',
                ].join('\n'),
              },
              {
                label: '%USERPROFILE%\\.codex\\auth.json',
                path: '%USERPROFILE%\\.codex\\auth.json',
                copyKind: 'config',
                code: JSON.stringify({ OPENAI_API_KEY: apiKey }, null, 2),
              },
            ],
            cmd: [
              {
                label: '%USERPROFILE%\\.codex\\config.toml',
                path: '%USERPROFILE%\\.codex\\config.toml',
                copyKind: 'config',
                code: [
                  'model_provider = "OpenAI"',
                  `model = "${codexModel}"`,
                  `review_model = "${codexModel}"`,
                  'disable_response_storage = true',
                  'network_access = "enabled"',
                  'windows_wsl_setup_acknowledged = true',
                  '',
                  '[model_providers.OpenAI]',
                  'name = "OpenAI"',
                  `base_url = "${v1Base}"`,
                  `model_catalog_url = "${v1Base}/models"`,
                  'wire_api = "responses"',
                  'requires_openai_auth = true',
                ].join('\n'),
              },
              {
                label: '%USERPROFILE%\\.codex\\auth.json',
                path: '%USERPROFILE%\\.codex\\auth.json',
                copyKind: 'config',
                code: JSON.stringify({ OPENAI_API_KEY: apiKey }, null, 2),
              },
            ],
          },
        },
        {
          title: l('启动 Codex', 'Launch Codex'),
          description: l('在项目目录运行 codex 即可开始，使用 /model 切换当前模型。', 'Run codex in your project root and use /model to switch models.'),
          genericSnippets: [{ label: 'Shell', copyKind: 'command', code: 'cd your-project\ncodex' }],
        },
        {
          title: l('DeepSeek 分组专用配置（Codex 1.7.0+，可选）', 'DeepSeek group config (Codex 1.7.0+, optional)'),
          description: l(
            '如使用本站 DeepSeek 分组跑 Codex，推荐默认模型设为 deepseek-flash，并按 API Key 模式配置 config.toml 与终端环境变量。',
            'For DeepSeek groups on Codex 1.7.0+, use deepseek-flash as the default model with API key auth in config.toml and your shell environment.',
          ),
          snippets: {
            unix: [
              {
                label: 'Terminal (DeepSeek)',
                copyKind: 'command',
                code: `export ${routedEnvKey}="${apiKey}"`,
              },
              {
                label: '~/.codex/config.toml (DeepSeek)',
                path: '~/.codex/config.toml',
                copyKind: 'config',
                code: deepSeekCodexToml,
              },
            ],
            powershell: [
              {
                label: 'PowerShell (DeepSeek)',
                copyKind: 'command',
                code: `$env:${routedEnvKey}="${apiKey}"`,
              },
              {
                label: '%USERPROFILE%\\.codex\\config.toml (DeepSeek)',
                path: '%USERPROFILE%\\.codex\\config.toml',
                copyKind: 'config',
                code: deepSeekCodexToml,
              },
            ],
            cmd: [
              {
                label: 'Command Prompt (DeepSeek)',
                copyKind: 'command',
                code: `set ${routedEnvKey}=${apiKey}`,
              },
              {
                label: '%USERPROFILE%\\.codex\\config.toml (DeepSeek)',
                path: '%USERPROFILE%\\.codex\\config.toml',
                copyKind: 'config',
                code: deepSeekCodexToml,
              },
            ],
          },
        },
      ],
      verifyCommands: {
        unix: `curl ${v1Base}/responses \\\n  -H "Authorization: Bearer ${apiKey}" \\\n  -H "Content-Type: application/json" \\\n  -d '{"model":"${codexModel}","input":"Say ok"}'`,
        powershell: `Invoke-RestMethod -Method Post -Uri "${v1Base}/responses" \`\n  -Headers @{ Authorization = "Bearer ${apiKey}" } \`\n  -ContentType "application/json" \`\n  -Body '{"model":"${codexModel}","input":"Say ok"}'`,
        cmd: `curl ${v1Base}/responses -H "Authorization: Bearer ${apiKey}" -H "Content-Type: application/json" -d "{\\"model\\":\\"${codexModel}\\",\\"input\\":\\"Say ok\\"}"`,
      },
      examplePrompts: [
        l('分析当前仓库的构建脚本，找出可能拖慢构建的步骤。', 'Inspect the build scripts to find what slows down builds.'),
        l('先写复现失败用例，再给出最小修复并跑通测试。', 'Write a failing reproduction test first, then apply a minimal fix and run the test suite.'),
      ],
      tips: [
        l('保持 wire_api = "responses"，不要改成 chat_completions，否则工具调用与推理流事件会异常。', 'Keep wire_api = "responses" so tool calls and reasoning stream events work properly.'),
        l('如网络代理不支持 WebSocket，在配置中设 supports_websockets = false 即可平滑走 HTTP/SSE。', 'If your proxy blocks WebSockets, set supports_websockets = false to use HTTP/SSE.'),
      ],
      faq: [
        {
          question: l('Codex 启动后还是让我登录 ChatGPT 账号怎么办？', 'Why does Codex still prompt for ChatGPT sign-in?'),
          answer: l(
            '确认已在 CC Switch 中点击了本站配置右侧的「启用」，并确保没有旧的环境变量或残缺的 auth.json 干扰；新开终端再运行 codex。',
            'Confirm the imported provider is Activated in CC Switch and open a fresh terminal so auth.json and config.toml are loaded cleanly.',
          ),
        },
      ],
      troubleshooting: [
        {
          question: l('WebSocket 握手失败或频繁断连', 'WebSocket handshake fails or drops'),
          answer: l(
            '在 CC Switch 编辑该供应商配置（或 ~/.codex/config.toml），加上 supports_websockets = false 切换为 HTTP/SSE。',
            'Edit the provider in CC Switch (or ~/.codex/config.toml) and add supports_websockets = false for HTTP/SSE.',
          ),
        },
      ],
    },
    {
      id: 'gemini-cli',
      name: 'Gemini CLI',
      vendor: 'Google',
      iconKey: 'gemini',
      platform: 'gemini',
      openSource: true,
      summary: l(
        'Google 开源终端 Agent，原生 /v1beta 协议。',
        'Google open-source terminal agent on native /v1beta.',
      ),
      description: l(
        '走原生 /v1beta 路径（GOOGLE_GEMINI_BASE_URL 填裸域名，绝对不要加 /v1 或 /v1beta）。务必将模型设为本站 Gemini 分组真实在线模型，并通过 settings.json 锁定 API Key 认证。',
        'Uses native /v1beta (set GOOGLE_GEMINI_BASE_URL to the bare origin—never add /v1 or /v1beta). Pin an active model from this site’s Gemini group and lock API Key auth in settings.json.',
      ),
      workflows: ['terminal'],
      siteGroupAdvice: l('Gemini 分组 / 智能路由', 'Gemini / Smart Routing'),
      protocolLabel: 'Gemini Native',
      endpointPath: siteDefaults.geminiUsesAntigravity ? '/antigravity/v1beta' : '/v1beta',
      baseUrl: geminiBaseOrigin,
      baseUrlRule: l('必须填裸域名（Gemini CLI 会自动拼 /v1beta，绝对不能加 /v1 或 /v1beta！）；如站点另配了 Antigravity 分组则填 <origin>/antigravity。', 'Must be the bare origin (Gemini CLI appends /v1beta automatically—never add /v1 or /v1beta). Use <origin>/antigravity only for Antigravity groups.'),
      defaultModel: geminiDefault,
      modelPresets: ['gemini-4-neon', 'gemini-4-hydrogen', 'gemini-4-carbon', 'gemini-3.8-flash'],
      officialDocsUrl: 'https://github.com/google-gemini/gemini-cli',
      launchCommand: `gemini -m ${geminiCliModelArg}`,
      firstLaunchNote: l(`启动时请显式带 -m ${geminiModel}（或写入 ~/.gemini/settings.json 的 model.name），避免 Gemini CLI 默认走 auto 请求本站未提供的旧版模型导致 404；首次若弹认证请选择「Use Gemini API Key」。`, `Launch with -m ${geminiModel} (or set model.name in ~/.gemini/settings.json) so Gemini CLI does not default to auto/legacy models that return 404; if prompted for auth, pick "Use Gemini API Key".`),
      ccSwitch: {
        supported: true,
        oneClickInstallInApp: true,
        appIds: ['gemini'],
        appLabel: 'Gemini CLI (app=gemini)',
        sidebarName: 'Gemini CLI',
        installNote: l('在 CC Switch 左下角「应用」找到 Gemini CLI 点击「安装」并开启侧边栏显示。', 'In CC Switch → Apps, click Install next to Gemini CLI and enable the sidebar toggle.'),
        endpoint: geminiBaseOrigin,
        protocolLabel: 'Gemini Native (/v1beta)',
        defaultModel: geminiDefault,
        importHint: l(
          '在控制台为 Gemini 分组（或含 Gemini 的智能路由）密钥点「导入到 CCS」→ 应用选 Gemini CLI → 从自动拉取的实时列表里选择本站可用模型，CC Switch 会自动写入 ~/.gemini/.env 与 settings.json。',
          'Click "Import to CCS" → Gemini CLI on a Gemini or Smart Routing key and pick an active model from the live dropdown—CC Switch writes ~/.gemini/.env and settings.json automatically.',
        ),
      },
      manualSteps: [
        {
          title: l('安装 Gemini CLI（已安装可跳过）', 'Install Gemini CLI (skip if installed)'),
          description: l('确认本机已安装 Node.js 20+ 后全局安装官方 CLI，装完可执行 gemini --version 检查。', 'Requires Node.js 20+. Install globally and verify with gemini --version.'),
          snippets: {
            unix: [
              { label: 'npm / Homebrew', copyKind: 'command', code: 'npm install -g @google/gemini-cli\n# macOS 也可用：brew install gemini-cli' },
            ],
            powershell: [
              { label: 'PowerShell', copyKind: 'command', code: 'npm install -g @google/gemini-cli' },
            ],
            cmd: [
              { label: 'Command Prompt', copyKind: 'command', code: 'npm install -g @google/gemini-cli' },
            ],
          },
        },
        {
          title: l('写入配置或设置环境变量（注意不要带 /v1）', 'Write config files or set env vars (without /v1)'),
          description: l(
            '推荐同时保存 .gemini/.env 与 .gemini/settings.json（永久生效且自动锁定 API Key 认证）；临时在当前终端测试时，请一并清掉可能冲突的 GOOGLE_API_KEY / GOOGLE_GENAI_USE_VERTEXAI。',
            'Saving both .gemini/.env and .gemini/settings.json persists across terminals and locks API Key auth. For quick session env vars, clear conflicting GOOGLE_API_KEY / GOOGLE_GENAI_USE_VERTEXAI first.',
          ),
          snippets: {
            unix: [
              {
                label: 'Terminal (当前终端临时生效)',
                copyKind: 'command',
                code: [
                  'unset GOOGLE_API_KEY GOOGLE_GENAI_USE_VERTEXAI',
                  `export GOOGLE_GEMINI_BASE_URL="${geminiBaseOrigin}"`,
                  `export GEMINI_API_KEY="${apiKey}"`,
                  `export GEMINI_MODEL="${geminiModel}"`,
                ].join('\n'),
              },
              {
                label: '~/.gemini/.env',
                path: '~/.gemini/.env',
                copyKind: 'config',
                code: [
                  `GOOGLE_GEMINI_BASE_URL=${geminiBaseOrigin}`,
                  `GEMINI_API_KEY=${apiKey}`,
                  `GEMINI_MODEL=${geminiModel}`,
                ].join('\n'),
              },
              {
                label: '~/.gemini/settings.json',
                path: '~/.gemini/settings.json',
                copyKind: 'config',
                code: JSON.stringify(
                  {
                    security: {
                      auth: {
                        selectedType: 'gemini-api-key',
                      },
                    },
                    model: {
                      name: geminiModel,
                    },
                  },
                  null,
                  2,
                ),
                note: l('保存后新开终端即永久生效，不会弹出 Google OAuth 登录。注意：若当前项目目录存在其他 .env，Gemini CLI 会优先读取项目 .env 而不再合并 ~/.gemini/.env，此时请将变量写入项目内 .gemini/.env 或直接在终端导出。', 'Takes effect in new terminals and bypasses Google OAuth prompts. Note: if your project folder already has an unrelated .env, Gemini CLI stops at that file and will not merge ~/.gemini/.env—put these variables in project .gemini/.env or export them in your shell.'),
              },
            ],
            powershell: [
              {
                label: 'PowerShell (当前终端临时生效)',
                copyKind: 'command',
                code: [
                  'Remove-Item Env:GOOGLE_API_KEY, Env:GOOGLE_GENAI_USE_VERTEXAI -ErrorAction SilentlyContinue',
                  `$env:GOOGLE_GEMINI_BASE_URL="${geminiBaseOrigin}"`,
                  `$env:GEMINI_API_KEY="${apiKey}"`,
                  `$env:GEMINI_MODEL="${geminiModel}"`,
                ].join('\n'),
              },
              {
                label: '%USERPROFILE%\\.gemini\\.env',
                path: '%USERPROFILE%\\.gemini\\.env',
                copyKind: 'config',
                code: [
                  `GOOGLE_GEMINI_BASE_URL=${geminiBaseOrigin}`,
                  `GEMINI_API_KEY=${apiKey}`,
                  `GEMINI_MODEL=${geminiModel}`,
                ].join('\n'),
              },
              {
                label: '%USERPROFILE%\\.gemini\\settings.json',
                path: '%USERPROFILE%\\.gemini\\settings.json',
                copyKind: 'config',
                code: JSON.stringify(
                  {
                    security: {
                      auth: {
                        selectedType: 'gemini-api-key',
                      },
                    },
                    model: {
                      name: geminiModel,
                    },
                  },
                  null,
                  2,
                ),
                note: l('推荐保存在 %USERPROFILE%\\.gemini\\ 目录下，新开 PowerShell 窗口自动生效。注意：若项目目录已有无关 .env，Gemini CLI 会优先加载项目 .env 而跳过用户目录 .gemini\\.env，请写入项目 .gemini\\.env 或直接导出终端变量。', 'Save under %USERPROFILE%\\.gemini\\ so new PowerShell windows pick it up automatically. Note: if your project folder contains an unrelated .env, Gemini CLI loads it instead of ~/.gemini/.env—add these variables to project .gemini\\.env or export them in PowerShell.'),
              },
            ],
            cmd: [
              {
                label: 'Command Prompt (当前终端临时生效)',
                copyKind: 'command',
                code: [
                  'set GOOGLE_API_KEY=',
                  'set GOOGLE_GENAI_USE_VERTEXAI=',
                  `set GOOGLE_GEMINI_BASE_URL=${geminiBaseOrigin}`,
                  `set GEMINI_API_KEY=${apiKey}`,
                  `set GEMINI_MODEL=${geminiModel}`,
                ].join('\n'),
              },
              {
                label: '%USERPROFILE%\\.gemini\\.env',
                path: '%USERPROFILE%\\.gemini\\.env',
                copyKind: 'config',
                code: [
                  `GOOGLE_GEMINI_BASE_URL=${geminiBaseOrigin}`,
                  `GEMINI_API_KEY=${apiKey}`,
                  `GEMINI_MODEL=${geminiModel}`,
                ].join('\n'),
              },
              {
                label: '%USERPROFILE%\\.gemini\\settings.json',
                path: '%USERPROFILE%\\.gemini\\settings.json',
                copyKind: 'config',
                code: JSON.stringify(
                  {
                    security: {
                      auth: {
                        selectedType: 'gemini-api-key',
                      },
                    },
                    model: {
                      name: geminiModel,
                    },
                  },
                  null,
                  2,
                ),
                note: l('推荐保存在 %USERPROFILE%\\.gemini\\ 目录下。注意：若项目目录已有无关 .env，Gemini CLI 会优先加载项目 .env 而跳过用户目录 .gemini\\.env，请写入项目 .gemini\\.env 或在终端设置变量。', 'Save under %USERPROFILE%\\.gemini\\. Note: if your project folder contains an unrelated .env, Gemini CLI loads it instead of ~/.gemini/.env—add these variables to project .gemini\\.env or set them in Command Prompt.'),
              },
            ],
          },
        },
        {
          title: l('显式指定模型启动 Gemini CLI', 'Launch Gemini CLI with explicit -m model'),
          description: l(`在项目目录通过 -m ${geminiModel} 启动，避免 CLI 的 auto 路由去请求本站未上架的旧版默认模型。`, `Start with -m ${geminiModel} so the CLI does not fall back to auto/legacy default models unavailable on this site.`),
          genericSnippets: [{ label: 'Shell', copyKind: 'command', code: `cd your-project\ngemini -m ${geminiCliModelArg}` }],
        },
      ],
      verifyCommands: {
        unix: `curl -sS "${geminiBaseOrigin}/v1beta/models" \\\n  -H "x-goog-api-key: ${apiKey}"`,
        powershell: `(Invoke-RestMethod -Uri "${geminiBaseOrigin}/v1beta/models" \`\n  -Headers @{ "x-goog-api-key" = "${apiKey}" }).models.name`,
        cmd: `curl.exe -sS "${geminiBaseOrigin}/v1beta/models" -H "x-goog-api-key: ${apiKey}"`,
      },
      examplePrompts: [
        l('通读 docs/ 下的所有文档，帮我总结系统架构和关键配置项。', 'Read everything under docs/ and summarize the system architecture.'),
      ],
      tips: [
        l('只有 Gemini 原生接口走 /v1beta，不属于 /v1 折叠范围；GOOGLE_GEMINI_BASE_URL 填裸域名即可，不要加 /v1 或 /v1beta。', 'Gemini uses /v1beta (not rewritten by /v1 folding); set GOOGLE_GEMINI_BASE_URL to the bare origin without /v1 or /v1beta.'),
        l('可用模型完全以本站模型广场或 GET /v1beta/models 返回为准；启动时请用 gemini -m <模型ID> 或在 settings.json 指定 model.name。', 'Always pick an exact model from Model Plaza or GET /v1beta/models, and pass gemini -m <model> or set model.name in settings.json.'),
      ],
      faq: [
        {
          question: l('提示 404 Model "gemini-2.5-pro" / "gemini-3-flash-preview" is not available？', '404: Model "gemini-2.5-pro" or "gemini-3-flash-preview" is not available?'),
          answer: l(
            '这说明 Gemini CLI 仍在使用内置 auto 或辅助路由的旧模型名，而本站 Gemini 分组上架的是页面上方列出的真实在线模型。请先跑上方验证命令确认可用模型 ID，启动时加 -m <模型ID> 并在 ~/.gemini/settings.json 固定 model.name。',
            'Gemini CLI defaults to built-in auto or legacy helper model IDs that this site does not serve. Run the verify command above to list exact live IDs, pass -m <model>, and pin model.name in ~/.gemini/settings.json.',
          ),
        },
        {
          question: l('为什么加了 /v1 或 /v1beta 会报 404？', 'Why does adding /v1 or /v1beta return 404?'),
          answer: l(
            'Gemini CLI 底层 SDK 会自动拼接 /v1beta/models/*，多写 /v1 或 /v1beta 会拼出 /v1/v1beta/* 或 /v1beta/v1beta/* 导致 404。删掉后缀只留裸域名即可。',
            'The underlying Google GenAI SDK appends /v1beta/models/* automatically, so adding /v1 or /v1beta produces duplicated paths and 404s. Keep GOOGLE_GEMINI_BASE_URL as the bare origin.',
          ),
        },
      ],
      troubleshooting: [
        {
          question: l('启动后仍弹出 Google 账号 OAuth 登录，或忽略自定义 Base URL', 'Still prompts for Google OAuth login or ignores custom Base URL'),
          answer: l(
            '先确认终端未残留 GOOGLE_API_KEY / GOOGLE_GENAI_USE_VERTEXAI 环境变量，并在 ~/.gemini/settings.json 写入 "security": { "auth": { "selectedType": "gemini-api-key" } }，或在 CLI 内执行 /auth 切换为 Gemini API Key。',
            'Unset conflicting GOOGLE_API_KEY / GOOGLE_GENAI_USE_VERTEXAI variables, set security.auth.selectedType to "gemini-api-key" in ~/.gemini/settings.json, or run /auth inside Gemini CLI.',
          ),
        },
      ],
    },
    {
      id: 'grok-build',
      name: 'Grok Build',
      vendor: 'xAI',
      iconKey: 'grok',
      platform: 'grok',
      summary: l(
        'xAI 终端编程 CLI，导入自动补齐 /v1 端点。',
        'xAI terminal coding CLI with automatic /v1 endpoint setup.',
      ),
      description: l(
        '走 Grok Responses 协议。对本站 Grok 分组密钥点「导入到 CCS → Grok」即可完成配置。',
        'Uses Grok Responses. Click "Import to CCS" → Grok on a Grok-group key to finish setup.',
      ),
      workflows: ['terminal'],
      siteGroupAdvice: l('Grok 分组', 'Grok group'),
      protocolLabel: 'OpenAI Responses',
      endpointPath: '/v1/responses',
      baseUrl: v1Base,
      baseUrlRule: l('「导入到 CCS」会自动为 Grok Build 补齐 /v1 后缀。', '"Import to CCS" automatically appends /v1 for Grok Build.'),
      defaultModel: grokDefault,
      modelPresets: ['grok-4.7', 'grok-4.7-build-fast', 'grok-4.6', 'grok-4.5'],
      officialDocsUrl: 'https://docs.x.ai/',
      launchCommand: 'grok',
      firstLaunchNote: l('启动前可先跑一次 grok inspect，确认认证方式显示 api_key 且端点指向本站。', 'Run grok inspect first to confirm api_key auth and the gateway endpoint.'),
      ccSwitch: {
        supported: true,
        oneClickInstallInApp: true,
        appIds: ['grokbuild'],
        appLabel: 'Grok (app=grokbuild)',
        sidebarName: 'Grok Build',
        installNote: l('在 CC Switch 左下角「应用」找到 Grok Build 点击「安装」并开启左侧栏显示。', 'In CC Switch → Apps, install Grok Build and toggle it on in the sidebar.'),
        endpoint: v1Base,
        protocolLabel: 'OpenAI Responses',
        defaultModel: grokDefault,
        importHint: l(
          '在控制台为 Grok 分组密钥点「导入到 CCS」→ 应用默认自动选中 Grok，端点自动带 /v1，点击确认即可。',
          'Click "Import to CCS" on a Grok-group key—Grok and its /v1 endpoint are pre-selected automatically.',
        ),
      },
      manualSteps: [
        {
          title: l('不使用 CC Switch 时的环境变量与 config.toml', 'Manual env vars & config.toml (without CC Switch)'),
          description: l(
            '也可在控制台「使用密钥 → Grok CLI」复制完整配置。务必保留 api_backend = "responses" 与 preferred_method = "api_key"。',
            'Or copy the full config from Console → Use Key → Grok CLI. Keep api_backend = "responses" and preferred_method = "api_key".',
          ),
          snippets: {
            unix: [
              { label: 'Terminal', copyKind: 'command', code: `export GROK_MODELS_BASE_URL="${v1Base}"\nexport XAI_API_KEY="${apiKey}"` },
              {
                label: '~/.grok/config.toml',
                path: '~/.grok/config.toml',
                copyKind: 'config',
                code: [
                  '[endpoints]',
                  `models_base_url = "${v1Base}"`,
                  `models_list_url = "${v1Base}/models"`,
                  '',
                  '[auth]',
                  'preferred_method = "api_key"',
                  '',
                  `[model."${grokModel}"]`,
                  `model = "${grokModel}"`,
                  'env_key = "XAI_API_KEY"',
                  'api_backend = "responses"',
                  'supports_backend_search = true',
                  '',
                  '[models]',
                  `default = "${grokModel}"`,
                ].join('\n'),
              },
            ],
            powershell: [
              { label: 'PowerShell', copyKind: 'command', code: `$env:GROK_MODELS_BASE_URL="${v1Base}"\n$env:XAI_API_KEY="${apiKey}"` },
              {
                label: '%USERPROFILE%\\.grok\\config.toml',
                path: '%USERPROFILE%\\.grok\\config.toml',
                copyKind: 'config',
                code: [
                  '[endpoints]',
                  `models_base_url = "${v1Base}"`,
                  `models_list_url = "${v1Base}/models"`,
                  '',
                  '[auth]',
                  'preferred_method = "api_key"',
                  '',
                  `[model."${grokModel}"]`,
                  `model = "${grokModel}"`,
                  'env_key = "XAI_API_KEY"',
                  'api_backend = "responses"',
                  'supports_backend_search = true',
                  '',
                  '[models]',
                  `default = "${grokModel}"`,
                ].join('\n'),
              },
            ],
            cmd: [
              { label: 'Command Prompt', copyKind: 'command', code: `set GROK_MODELS_BASE_URL=${v1Base}\nset XAI_API_KEY=${apiKey}` },
            ],
          },
        },
        {
          title: l('校验并启动', 'Inspect & launch'),
          description: l('运行 grok inspect 校验配置，再运行 grok 开始会话。', 'Run grok inspect to verify, then start grok.'),
          genericSnippets: [{ label: 'Shell', copyKind: 'command', code: 'grok inspect\ngrok' }],
        },
      ],
      verifyCommands: {
        unix: `curl ${v1Base}/models \\\n  -H "Authorization: Bearer ${apiKey}"`,
        powershell: `Invoke-RestMethod -Uri "${v1Base}/models" \`\n  -Headers @{ Authorization = "Bearer ${apiKey}" }`,
        cmd: `curl ${v1Base}/models -H "Authorization: Bearer ${apiKey}"`,
      },
      examplePrompts: [
        l('检查这个后端 handler 的并发安全隐患并给出最小修复补丁。', 'Audit this backend handler for concurrency bugs and propose a minimal patch.'),
      ],
      tips: [
        l('Grok Build 默认如果不写 api_backend 会退回 chat_completions；通过 CC Switch 导入会自动保证走 Responses 协议。', 'CC Switch keeps Grok Build on Responses instead of falling back to chat_completions.'),
      ],
      faq: [
        {
          question: l('grok inspect 显示认证方式仍为 session 登录？', 'grok inspect still reports session login?'),
          answer: l(
            '确认在 CC Switch 中点击了「启用」并新开终端；手动配置时检查 [auth] preferred_method = "api_key" 与 XAI_API_KEY。',
            'Ensure the provider is Activated in CC Switch and open a new terminal; for manual config, verify preferred_method = "api_key".',
          ),
        },
      ],
      troubleshooting: [
        {
          question: l('调用生图/生视频报错 403', 'Image/video tools return 403'),
          answer: l(
            '在本站「可用渠道 / 模型广场」确认该密钥绑定的 Grok 分组已开启图像生成权限。',
            'Confirm the bound Grok group allows image generation on this site.',
          ),
        },
      ],
    },
    {
      id: 'opencode',
      name: 'OpenCode',
      vendor: 'Anomaly',
      iconKey: 'opencode',
      openSource: true,
      summary: l(
        '开源多模型终端 TUI，搭配智能路由最省心。',
        'Open-source multi-model TUI, ideal with Smart Routing.',
      ),
      description: l(
        '单界面自由切换 Claude / GPT / Gemini / Grok。推荐绑定本站「智能路由」密钥一键导入。',
        'Switch across Claude, GPT, Gemini, and Grok in one TUI. Best paired with a Smart Routing key.',
      ),
      workflows: ['terminal'],
      siteGroupAdvice: l('推荐「智能路由」密钥', 'Smart Routing key'),
      protocolLabel: 'Multi-protocol',
      endpointPath: '/v1/messages & /v1/responses',
      baseUrl: v1Base,
      baseUrlRule: l('CCS 导入自动处理；手动写 opencode.json 时 Anthropic/OpenAI/Grok 填 /v1，Gemini 填 /v1beta。', 'Handled by CCS; manual opencode.json uses /v1 for Anthropic/OpenAI/Grok and /v1beta for Gemini.'),
      defaultModel: openCodeDefault,
      modelPresets: [claudeDefault, codexDefault, geminiDefault, grokDefault],
      officialDocsUrl: 'https://opencode.ai/docs/',
      launchCommand: 'opencode',
      firstLaunchNote: l('进入界面后执行 /models 即可选择已导入的本站模型。', 'Run /models inside OpenCode to select your imported gateway model.'),
      ccSwitch: {
        supported: true,
        oneClickInstallInApp: true,
        appIds: ['opencode'],
        appLabel: 'OpenCode (app=opencode)',
        sidebarName: 'OpenCode',
        installNote: l('在 CC Switch 左下角「应用」找到 OpenCode 点击「安装」并开启左侧栏显示。', 'In CC Switch → Apps, install OpenCode and toggle it on.'),
        endpoint: origin,
        protocolLabel: 'Multi-protocol',
        defaultModel: codexDefault,
        importHint: l(
          '在控制台对密钥点「导入到 CCS」→ 应用选 OpenCode → 确认后在 CC Switch 点「启用」即可写好 opencode.json。',
          'Click "Import to CCS" → OpenCode from Console → API Keys, then Activate in CC Switch to write opencode.json.',
        ),
      },
      manualSteps: [
        {
          title: l('将配置保存到 opencode.json', 'Save configuration to opencode.json'),
          description: l(
            '先在上方填入或解锁你的密钥，然后直接复制下方完整 JSON 保存到 ~/.config/opencode/opencode.json（Windows 为 %USERPROFILE%\\.config\\opencode\\opencode.json）。',
            'Unlock or paste your key above, then copy this JSON directly into ~/.config/opencode/opencode.json (or %USERPROFILE%\\.config\\opencode\\opencode.json on Windows).',
          ),
          genericSnippets: [
            {
              label: '~/.config/opencode/opencode.json',
              path: '~/.config/opencode/opencode.json',
              copyKind: 'config',
              code: JSON.stringify(
                {
                  $schema: 'https://opencode.ai/config.json',
                  provider: {
                    anthropic: {
                      npm: '@ai-sdk/anthropic',
                      options: { baseURL: v1Base, apiKey },
                      models: {
                        [claudeConcreteModel]: { name: 'Claude via Gateway' },
                      },
                    },
                    openai: {
                      options: { baseURL: v1Base, apiKey },
                      models: {
                        [codexModel]: { name: 'GPT via Gateway', options: { store: false } },
                      },
                    },
                  },
                  agent: {
                    build: { options: { store: false } },
                    plan: { options: { store: false } },
                  },
                },
                null,
                2,
              ),
            },
          ],
        },
        {
          title: l('启动 OpenCode', 'Launch OpenCode'),
          description: l('在项目目录执行 opencode，输入 /models 即可选择本站模型开始对话。', 'Run opencode in your project and type /models to pick a model.'),
          genericSnippets: [{ label: 'Shell', copyKind: 'command', code: 'cd your-project\nopencode' }],
        },
      ],
      verifyCommands: {
        unix: `curl ${v1Base}/models \\\n  -H "Authorization: Bearer ${apiKey}"`,
        powershell: `Invoke-RestMethod -Uri "${v1Base}/models" \`\n  -Headers @{ Authorization = "Bearer ${apiKey}" }`,
        cmd: `curl ${v1Base}/models -H "Authorization: Bearer ${apiKey}"`,
      },
      examplePrompts: [
        l('先进入 Plan 模式，列出重构这个组件的分步计划，等我确认再动手。', 'Start in Plan mode and outline the refactor plan before editing files.'),
      ],
      tips: [
        l('OpenAI 分组在 opencode.json 中建议保留 options.store = false，与中转无状态行为对齐。', 'Keep options.store = false for OpenAI models to match stateless relay behavior.'),
      ],
      faq: [
        {
          question: l('OpenCode 报找不到模型怎么办？', 'OpenCode reports model not found?'),
          answer: l(
            '确认所选模型 ID 在该密钥的 GET /v1/models 返回结果里（智能路由密钥要确认对应平台分组已绑定）。',
            'Ensure the model ID appears in GET /v1/models for that key and the matching platform group is bound.',
          ),
        },
      ],
      troubleshooting: [
        {
          question: l('切换供应商后 OpenCode 仍读取旧模型', 'OpenCode still uses old provider'),
          answer: l(
            '检查当前项目根目录有没有残留的局部 opencode.json（项目级配置优先级高于全局配置），删掉或更新后重启 opencode。',
            'Check for a project-local opencode.json overriding the global config written by CC Switch.',
          ),
        },
      ],
    },
    {
      id: 'claude-desktop',
      name: 'Claude Desktop',
      vendor: 'Anthropic',
      iconKey: 'anthropic',
      platform: 'anthropic',
      summary: l(
        'Anthropic 桌面端与 MCP，经 CC Switch 路由托管。',
        'Anthropic desktop app routed via CC Switch with shared MCP.',
      ),
      description: l(
        '通过 CC Switch 本地路由接入本站，导入 Anthropic 密钥后重启桌面端即可生效。',
        'Routed locally through CC Switch. Import an Anthropic key, activate, and relaunch Claude Desktop.',
      ),
      workflows: ['desktop'],
      siteGroupAdvice: l('Anthropic 分组 / 智能路由', 'Anthropic / Smart Routing'),
      protocolLabel: 'Anthropic Messages',
      endpointPath: '/v1/messages',
      baseUrl: origin,
      baseUrlRule: l('由 CC Switch 托管路由到本站裸域名。', 'Routed to the bare site origin via CC Switch.'),
      defaultModel: claudeDefault,
      modelPresets: ['claude-sonnet-5-5', 'claude-opus-5-5', 'claude-sonnet-4-6', 'claude-opus-4-6'],
      officialDocsUrl: 'https://claude.ai/download',
      launchCommand: 'CC Switch → Claude Desktop → 启用',
      firstLaunchNote: l('在 CC Switch 点「启用」后，请完全退出 Claude Desktop（含托盘图标）再重新打开。', 'After clicking Activate in CC Switch, fully quit Claude Desktop (including tray) and reopen it.'),
      ccSwitch: {
        supported: true,
        oneClickInstallInApp: false,
        appIds: ['claude-desktop'],
        appLabel: 'Claude Desktop (app=claude-desktop)',
        sidebarName: 'Claude Desktop',
        installNote: l('先在电脑安装 Claude Desktop 客户端，并在 CC Switch 左下角「应用」打开 Claude Desktop 的左侧栏开关。', 'Install Claude Desktop on your computer, then enable it in CC Switch → Apps.'),
        endpoint: origin,
        protocolLabel: 'Anthropic Messages',
        defaultModel: claudeDefault,
        importHint: l(
          '在控制台点「导入到 CCS」→ 应用选 Claude Desktop → 确认导入，随后在 CC Switch 左侧切到 Claude Desktop 点「启用」。',
          'Click "Import to CCS" → Claude Desktop in Console → API Keys, then click Activate in CC Switch.',
        ),
      },
      manualSteps: [
        {
          title: l('在 CC Switch 中手动添加 Claude Desktop 供应商', 'Add provider manually in CC Switch'),
          description: l(
            '如果系统未注册 ccswitch:// 深链，在 CC Switch 左侧切到 Claude Desktop，点右上角 + 逐项填入以下参数并启用：',
            'If ccswitch:// deeplinks are unavailable, open Claude Desktop in CC Switch, click +, and enter each field below:',
          ),
          paramCards: [
            {
              title: 'CC Switch → Claude Desktop',
              badge: l('逐项填写', 'Form fields'),
              rows: [
                { label: 'App', value: 'Claude Desktop', kind: 'select', copyable: false },
                { label: 'Base URL', value: origin, kind: 'url', copyable: true, hint: l('填裸域名，不要加 /v1', 'Bare origin without /v1') },
                { label: 'API Key', value: apiKey, kind: 'apiKey', copyable: true },
                { label: 'Model', value: claudeConcreteModel, kind: 'model', copyable: true },
              ],
            },
          ],
        },
      ],
      verifyCommands: {
        unix: `curl ${origin}${keyCheckPath} \\\n  -H "x-api-key: ${apiKey}"`,
        powershell: `Invoke-RestMethod -Uri "${origin}${keyCheckPath}" \`\n  -Headers @{ "x-api-key" = "${apiKey}" }`,
        cmd: `curl ${origin}${keyCheckPath} -H "x-api-key: ${apiKey}"`,
      },
      examplePrompts: [
        l('把这份会议纪要整理成按负责人分组的行动清单。', 'Turn these meeting notes into an action list grouped by owner.'),
      ],
      tips: [
        l('可在 CC Switch 左侧「MCP」面板一次性把常用 MCP 同步给 Claude Desktop、Claude Code 和 Codex。', 'Use CC Switch’s MCP tab to share MCP servers across Claude Desktop, Claude Code, and Codex.'),
      ],
      faq: [
        {
          question: l('启用后桌面端没有切过来？', 'Desktop client did not switch after activating?'),
          answer: l(
            'macOS 用 Cmd+Q、Windows 在托盘右键彻底退出 Claude Desktop 后重开，并确认 CC Switch 本地路由已处于开启状态。',
            'Fully quit Claude Desktop (Cmd+Q or Windows tray) and relaunch it with CC Switch running.',
          ),
        },
      ],
      troubleshooting: [
        {
          question: l('提示连接本地路由失败', 'Local route connection error'),
          answer: l(
            '确认 CC Switch 正在后台运行，且安全软件未拦截本地回环端口。',
            'Make sure CC Switch is running in the background and local loopback traffic is allowed.',
          ),
        },
      ],
    },
    {
      id: 'openclaw',
      name: 'OpenClaw',
      vendor: 'OpenClaw',
      iconKey: 'openclaw',
      openSource: true,
      summary: l(
        '开源个人 AI 助手与网关，支持 CCS 一键导入。',
        'Open-source personal assistant & gateway with CCS import.',
      ),
      description: l(
        '在 CC Switch 启用 OpenClaw 后一键导入本站密钥，重启网关进程即可生效。',
        'Enable OpenClaw in CC Switch, import your site key, and restart the gateway process.',
      ),
      workflows: ['terminal', 'desktop'],
      siteGroupAdvice: l('智能路由 / 对应平台分组', 'Smart Routing / platform group'),
      protocolLabel: 'Multi-protocol',
      endpointPath: '/v1/chat/completions & /v1/messages',
      baseUrl: v1Base,
      baseUrlRule: l('CCS 导入自动配置；手动写配置时 OpenAI 兼容用 /v1，Anthropic 用裸域名。', 'Handled by CCS; manually use /v1 for OpenAI-compatible or bare origin for Anthropic.'),
      defaultModel: codexDefault,
      modelPresets: [codexDefault, claudeDefault, geminiDefault, grokDefault],
      officialDocsUrl: 'https://github.com/openclaw/openclaw',
      launchCommand: 'openclaw',
      firstLaunchNote: l('在 CC Switch 点「启用」写入配置后，记得重启 OpenClaw gateway 进程使其加载新供应商。', 'Restart the OpenClaw gateway process after clicking Activate in CC Switch.'),
      ccSwitch: {
        supported: true,
        oneClickInstallInApp: true,
        appIds: ['openclaw'],
        appLabel: 'OpenClaw (app=openclaw)',
        sidebarName: 'OpenClaw',
        installNote: l('在 CC Switch 左下角「应用」安装或启用 OpenClaw，使其出现在左侧栏。', 'Install or toggle on OpenClaw inside CC Switch → Apps.'),
        endpoint: origin,
        protocolLabel: 'Multi-protocol',
        defaultModel: codexDefault,
        importHint: l(
          '在控制台点「导入到 CCS」→ 应用选 OpenClaw → 确认导入，再回到 CC Switch 启用并重启 OpenClaw 网关。',
          'Click "Import to CCS" → OpenClaw, activate in CC Switch, and restart the OpenClaw gateway.',
        ),
      },
      manualSteps: [
        {
          title: l('手动配置 openclaw.json 自定义供应商', 'Manual provider snippet for openclaw.json'),
          description: l('修改 openclaw.json 前建议先备份旧文件，保存后重启 gateway 进程。', 'Back up openclaw.json before editing, then restart the gateway.'),
          genericSnippets: [
            {
              label: 'openclaw.json (provider snippet)',
              copyKind: 'config',
              code: JSON.stringify(
                {
                  provider: providerSlug,
                  baseUrl: v1Base,
                  apiKey,
                  model: customModel || codexDefault,
                },
                null,
                2,
              ),
            },
          ],
        },
      ],
      verifyCommands: {
        unix: `curl ${v1Base}/models \\\n  -H "Authorization: Bearer ${apiKey}"`,
        powershell: `Invoke-RestMethod -Uri "${v1Base}/models" \`\n  -Headers @{ Authorization = "Bearer ${apiKey}" }`,
        cmd: `curl ${v1Base}/models -H "Authorization: Bearer ${apiKey}"`,
      },
      examplePrompts: [
        l('帮我检查今天待办事项，按紧急程度排个优先级。', 'Review my tasks for today and rank them by urgency.'),
      ],
      tips: [
        l('通过本站「导入到 CCS」导入时，建议先用 GET /v1/models 核对密钥可用模型。', 'Pick a model listed by your key’s /v1/models in the Import to CCS modal.'),
      ],
      faq: [
        {
          question: l('启用后没生效？', 'Changes not taking effect?'),
          answer: l('OpenClaw 在网关启动时加载配置，需重启 OpenClaw gateway 进程。', 'Restart the OpenClaw gateway after activating the provider in CC Switch.'),
        },
      ],
      troubleshooting: [
        {
          question: l('返回 401 或 403', 'Getting 401 or 403'),
          answer: l(`用 GET ${keyCheckPath} 检查密钥是否过期、停用、超额或被 IP 白名单拦截。`, `Inspect key status, quota, expiry, and IP allow-list via GET ${keyCheckPath}.`),
        },
      ],
    },
    {
      id: 'ccswitch-ecosystem',
      name: l('Hermes / Pi 等 7 款应用', 'Hermes, Pi & 5 more'),
      vendor: 'CC Switch',
      iconKey: 'ccswitch',
      openSource: true,
      summary: l(
        '含 Kimi、MiniMax、DeepSeek Harness、Antigravity、Oh My Pi。',
        'Covers Kimi, MiniMax, DeepSeek Harness, Antigravity & Oh My Pi.',
      ),
      description: l(
        '7 款工具均支持在 CC Switch「应用」页一键安装，并全部覆盖在本站「导入到 CCS」菜单中。',
        'All 7 tools install in one click inside CC Switch → Apps and work with "Import to CCS".',
      ),
      workflows: ['terminal'],
      siteGroupAdvice: l('按模型选分组 / 智能路由', 'Match group / Smart Routing'),
      protocolLabel: 'Multi-protocol (CC Switch)',
      endpointPath: '/v1/* & /v1beta/*',
      baseUrl: origin,
      baseUrlRule: l('全部由「导入到 CCS」按所选应用自动填充；注意 Pi 系列（pi / mcode / kimi / dsh / omp）导入时必须选定默认模型。', 'Filled automatically by "Import to CCS". Note: Pi-family apps (pi, mcode, kimi, dsh, omp) require a model ID.'),
      defaultModel: codexDefault,
      modelPresets: [codexDefault, claudeDefault, 'deepseek-v4.1-flash', geminiDefault, grokDefault],
      officialDocsUrl: ccSwitchUrl,
      launchCommand: 'hermes / pi / dsh / agy / omp',
      firstLaunchNote: l('在 CC Switch 左侧切到对应应用并点击本站配置右侧「启用」后，新开终端运行该工具命令即可。', 'Activate the imported provider under that app in CC Switch, then open a fresh terminal.'),
      ccSwitch: {
        supported: true,
        oneClickInstallInApp: true,
        appIds: ['hermes', 'pi', 'mcode', 'kimi', 'dsh', 'agy', 'omp'],
        appLabel: 'hermes / pi / mcode / kimi / dsh / agy / omp',
        sidebarName: l('Hermes / Pi / MiniMax Code / Kimi Code / DeepSeek Harness / Antigravity / Oh My Pi', 'Hermes / Pi / MiniMax Code / Kimi Code / DeepSeek Harness / Antigravity / Oh My Pi'),
        installNote: l('在 CC Switch 左下角「应用」里，这几款工具均提供一键「安装」按钮（自动跑官方脚本或 npm），装完后打开右侧开关即可在左侧栏看到。', 'In CC Switch → Apps, click Install next to any of these tools and flip its sidebar toggle on.'),
        endpoint: origin,
        protocolLabel: 'Auto per app',
        defaultModel: codexDefault,
        importHint: l(
          '在控制台「API 密钥」点「导入到 CCS」，下拉框选择对应工具即可。Pi 系列（pi / mcode / kimi / dsh / omp）会强制要求填模型名，直接从弹窗自动拉取的下拉列表里选一个即可。',
          'Pick the app in Console → "Import to CCS". Pi-family apps (pi, mcode, kimi, dsh, omp) require a model—pick one from the auto-loaded dropdown.',
        ),
      },
      manualSteps: [
        {
          title: l('7 款应用手动新增供应商参数对照', 'App IDs & defaults for manual CC Switch entry'),
          description: l(
            '若需要手动在 CC Switch 新增供应商，可逐行复制本站地址与各工具默认模型（无需整块复制）：',
            'If adding a provider manually inside CC Switch instead of using the deeplink, copy the endpoint and model per app:',
          ),
          paramCards: [
            {
              title: l('CC Switch 7 款生态应用参数', 'CC Switch ecosystem parameters'),
              badge: l('逐项复制', 'Per-field copy'),
              rows: [
                { label: 'Base URL (7 款通用)', value: origin, kind: 'url', copyable: true, hint: l('7 款应用统一填本站裸域名', 'Shared bare origin for all 7 apps') },
                { label: 'API Key', value: apiKey, kind: 'apiKey', copyable: true },
                { label: 'hermes (Hermes Agent)', value: codexDefault, kind: 'model', copyable: true, hint: l(`也可选 ${claudeDefault}`, `or ${claudeDefault}`) },
                { label: 'pi / omp / mcode / kimi', value: codexDefault, kind: 'model', copyable: true, hint: l('Pi 系列导入或添加时必填模型 ID', 'Model ID is required for Pi-family apps') },
                { label: 'dsh (DeepSeek Harness)', value: 'deepseek-v4.1-flash', kind: 'model', copyable: true, hint: l(`也可选 ${codexDefault}`, `or ${codexDefault}`) },
                { label: 'agy (Antigravity)', value: geminiDefault, kind: 'model', copyable: true },
              ],
            },
          ],
        },
      ],
      verifyCommands: {
        unix: `curl ${origin}${accountSummaryPath} \\\n  -H "Authorization: Bearer ${apiKey}"`,
        powershell: `Invoke-RestMethod -Uri "${origin}${accountSummaryPath}" \`\n  -Headers @{ Authorization = "Bearer ${apiKey}" }`,
        cmd: `curl ${origin}${accountSummaryPath} -H "Authorization: Bearer ${apiKey}"`,
      },
      examplePrompts: [
        l('检查我当前目录的 git 状态，总结未提交的改动。', 'Check git status in this folder and summarize uncommitted changes.'),
      ],
      tips: [
        l('如果工具协议与所选分组不一致，可在 CC Switch 供应商详情中开启「本地路由」自动转换协议。', 'Enable CC Switch Local Router if an agent’s wire format differs from the bound group.'),
        l('所有通过「导入到 CCS」写入的配置都会自带本站余额查询脚本，在 CC Switch 左侧栏和卡片上可直接看到用量。', 'Every "Import to CCS" entry automatically attaches this site’s balance script.'),
      ],
      faq: [
        {
          question: l('为什么 Pi / Kimi / MiniMax / DSH / Oh My Pi 导入时必须选模型？', 'Why is a model required for Pi-family apps?'),
          answer: l(
            'CC Switch v4 深链协议要求 Pi 系列应用显式携带 model 字段。本站「导入到 CCS」弹窗已自动调用 /v1/models 帮你列出该密钥可用的模型，直接点选即可。',
            'CC Switch v4 requires the model field for Pi-family deeplinks. Our "Import to CCS" modal preloads your key’s /v1/models list so you can pick one in a click.',
          ),
        },
      ],
      troubleshooting: [
        {
          question: l('提示当前 CC Switch 版本不支持该应用深链', 'CC Switch says deeplink is unsupported for this app'),
          answer: l(
            '请在 CC Switch 右上角检查更新升级到 v4.0.26 及以上版本，或在 CC Switch 内手动点「+」新增供应商。',
            'Update CC Switch to v4.0.26+ from its top-right update button, or add the provider manually inside CC Switch.',
          ),
        },
      ],
    },
    {
      id: 'cursor',
      name: 'Cursor',
      vendor: 'Cursor',
      iconKey: 'cursor',
      summary: l(
        'AI 代码编辑器，在设置里填 /v1 地址与密钥直连。',
        'AI IDE — paste the /v1 Base URL & key in Settings → Models.',
      ),
      description: l(
        '无需 CC Switch。在 Cursor Settings → Models 填入本站 /v1 地址与密钥，添加可用模型即可。',
        'No CC Switch needed. Enter this site’s /v1 Base URL and key in Cursor Settings → Models.',
      ),
      workflows: ['ide'],
      siteGroupAdvice: l('推荐「智能路由」密钥', 'Smart Routing key'),
      protocolLabel: 'OpenAI Compatible',
      endpointPath: '/v1/chat/completions',
      baseUrl: v1Base,
      baseUrlRule: l('在 Override OpenAI Base URL 中填写完整的 <origin>/v1。', 'Enter the full <origin>/v1 URL in Override OpenAI Base URL.'),
      defaultModel: openCodeDefault,
      modelPresets: [claudeDefault, codexDefault, geminiDefault],
      officialDocsUrl: 'https://docs.cursor.com/',
      launchCommand: 'Cursor → Settings → Models',
      firstLaunchNote: l('点击 Verify 前，先在 Model Names 里添加并勾选你在本站有权限的模型 ID，关掉未绑定的默认模型。', 'Add a model ID from GET /v1/models and disable unavailable default models before clicking Verify.'),
      ccSwitch: {
        supported: false,
        oneClickInstallInApp: false,
        appIds: [],
        appLabel: l('IDE 内置图形设置（无需 CC Switch）', 'Built-in IDE Settings (no CC Switch needed)'),
        sidebarName: 'Cursor',
        installNote: l('Cursor 为独立桌面 IDE，在图形界面直接填入本站 /v1 地址与密钥即可。', 'Cursor is a standalone IDE configured directly inside Settings → Models.'),
        endpoint: v1Base,
        protocolLabel: 'OpenAI Compatible (/v1)',
        defaultModel: openCodeDefault,
        importHint: l('Cursor 不需要 CC Switch，直接在 Settings → Models 粘贴下方 Base URL 与本站密钥。', 'No CC Switch needed—paste the Base URL and key directly in Cursor Settings → Models.'),
      },
      manualSteps: [
        {
          title: l('打开 Cursor Settings → Models 逐项填入参数', 'Enter each field in Cursor Settings → Models'),
          description: l(
            '按 Ctrl + Shift + J（macOS 按 Cmd + Shift + J）打开设置，切到左侧 Models，按下表逐项点「复制」粘进对应输入框：',
            'Open Settings (Ctrl+Shift+J / Cmd+Shift+J) → Models, then copy each field below into its matching input:',
          ),
          paramCards: [
            {
              title: 'Cursor → Settings → Models',
              badge: l('逐项复制填写', 'Copy per field'),
              rows: [
                { label: 'OpenAI API Key', value: apiKey, kind: 'apiKey', copyable: true, hint: l('粘贴进 OpenAI API Key 栏并打开右侧开关', 'Paste into OpenAI API Key and enable the switch') },
                { label: 'Override OpenAI Base URL', value: v1Base, kind: 'url', copyable: true, hint: l('展开后填入带 /v1 的地址并打开开关', 'Enable Override OpenAI Base URL and paste this /v1 URL') },
                { label: '+ Add model', value: openCodeModel, kind: 'model', copyable: true, hint: l('先添加并勾选此模型，再关掉其他未订阅默认模型', 'Add & enable this model, then turn off unsubscribed defaults') },
              ],
            },
          ],
        },
        {
          title: l('点击 Verify 确认生效', 'Click Verify to confirm'),
          description: l(
            '确认列表里只勾选了你有权限的模型后，点击 OpenAI API Key 右侧的 Verify 按钮；出现绿色对勾即可在 Chat / Composer 中使用。',
            'After enabling only models your key can access, click Verify next to OpenAI API Key—a green check means you are ready.',
          ),
        },
      ],
      verifyCommands: {
        unix: `curl ${v1Base}/chat/completions \\\n  -H "Authorization: Bearer ${apiKey}" \\\n  -H "Content-Type: application/json" \\\n  -d '{"model":"${openCodeModel}","messages":[{"role":"user","content":"Hello!"}]}'`,
        powershell: `Invoke-RestMethod -Method Post -Uri "${v1Base}/chat/completions" \`\n  -Headers @{ Authorization = "Bearer ${apiKey}" } \`\n  -ContentType "application/json" \`\n  -Body '{"model":"${openCodeModel}","messages":[{"role":"user","content":"Hello!"}]}'`,
        cmd: `curl ${v1Base}/chat/completions -H "Authorization: Bearer ${apiKey}" -H "Content-Type: application/json" -d "{\\"model\\":\\"${openCodeModel}\\",\\"messages\\":[{\\"role\\":\\"user\\",\\"content\\":\\"Hello!\\"}]}"`,
      },
      examplePrompts: [
        l('用 Composer 帮我给这个表单补上校验逻辑和加载状态。', 'Use Composer to add validation and loading states to this form.'),
      ],
      tips: [
        l('自定义 API Key 适用于 Chat 与 Composer；Cursor 自带 Tab 自动补全仍依赖 Cursor 自身订阅。', 'Custom API keys power Chat and Composer; Cursor Tab autocomplete still uses Cursor’s own plan.'),
      ],
      faq: [
        {
          question: l('为什么 curl 通的，Cursor 点 Verify 却报错？', 'Why does Verify fail when curl succeeds?'),
          answer: l(
            'Verify 会拿列表里第一个勾选的模型做探测。把密钥没有权限的默认模型关掉，换成从本站 GET /v1/models 查到的模型名再试即可。',
            'Verify probes the first enabled model in the list. Disable models your key lacks, add one from GET /v1/models, and retry.',
          ),
        },
      ],
      troubleshooting: [
        {
          question: l('提示 404 或地址无效', '404 or invalid URL'),
          answer: l('确认 Override OpenAI Base URL 以 /v1 结尾且无多余空格，并确认站点使用 HTTPS。', 'Verify Override OpenAI Base URL ends in /v1 with no spaces and uses HTTPS.'),
        },
      ],
    },
    {
      id: 'vscode',
      name: l('VS Code 扩展', 'VS Code Extensions'),
      vendor: 'VS Code',
      iconKey: 'vscode',
      openSource: true,
      summary: l(
        'Claude / Codex 插件共享 CCS；Cline / Roo 填地址直连。',
        'Official plugins share CC Switch; Cline & Roo use Base URL.',
      ),
      description: l(
        'Claude Code / Codex 扩展自动继承 CC Switch 配置；Cline / Roo Code 在设置填本站地址与密钥。',
        'Claude Code & Codex extensions reuse CC Switch; configure Cline or Roo Code directly in settings.',
      ),
      workflows: ['ide', 'extension'],
      siteGroupAdvice: l('智能路由 / Anthropic 分组', 'Smart Routing / Anthropic'),
      protocolLabel: 'OpenAI / Anthropic Compatible',
      endpointPath: '/v1/chat/completions or /v1/messages',
      baseUrl: v1Base,
      baseUrlRule: l('OpenAI Compatible 填 <origin>/v1；Anthropic Custom Base URL 填 <origin>。', 'Use <origin>/v1 for OpenAI Compatible, or <origin> for Anthropic Custom Base URL.'),
      defaultModel: openCodeDefault,
      modelPresets: [claudeDefault, codexDefault, geminiDefault],
      officialDocsUrl: 'https://code.visualstudio.com/docs/copilot/overview',
      launchCommand: 'VS Code → Extensions → Cline / Roo Code',
      firstLaunchNote: l('使用 Claude 模型时，在 Cline / Roo Code 中选 Anthropic + 自定义 Base URL 可保留原生 Prompt 缓存。', 'Choose Anthropic + custom base URL in Cline/Roo for Claude models to preserve prompt caching.'),
      ccSwitch: {
        supported: false,
        oneClickInstallInApp: false,
        appIds: [],
        appLabel: l('扩展内填写（Claude/Codex 插件自动继承 CC Switch）', 'Extension settings (Claude/Codex extensions share CC Switch)'),
        sidebarName: 'VS Code',
        installNote: l('Claude Code / Codex 插件直接继承 CC Switch 配置；Cline / Roo Code 在插件设置面板填下方参数。', 'Claude Code & Codex extensions reuse CC Switch; configure Cline/Roo directly in the extension settings.'),
        endpoint: v1Base,
        protocolLabel: 'OpenAI / Anthropic',
        defaultModel: openCodeDefault,
        importHint: l('在 VS Code 扩展设置粘贴下方 Base URL 与本站 API 密钥即可。', 'Paste the Base URL and your site API key into extension settings.'),
      },
      manualSteps: [
        {
          title: l('在 Cline / Roo Code 扩展设置逐项填入本站参数', 'Enter each gateway field in Cline / Roo Code'),
          description: l(
            '打开扩展右上角齿轮设置，按你的用途二选一逐项复制填入（不用整段复制）：想一把密钥混用所有模型选方案 A；主用 Claude 并要原生 Prompt 缓存选方案 B。',
            'Open extension Settings (gear icon) and copy each field individually: pick Option A for multi-model Smart Routing, or Option B for native Claude Prompt Caching.',
          ),
          paramCards: [
            {
              title: l('方案 A：OpenAI Compatible', 'Option A: OpenAI Compatible'),
              badge: l('推荐 · 智能路由多模型', 'Recommended · Multi-model'),
              rows: [
                { label: 'API Provider', value: 'OpenAI Compatible', kind: 'select', copyable: false },
                { label: 'Base URL', value: v1Base, kind: 'url', copyable: true, hint: l('必须带 /v1 后缀', 'Must include /v1') },
                { label: 'API Key', value: apiKey, kind: 'apiKey', copyable: true },
                { label: 'Model ID', value: openCodeModel, kind: 'model', copyable: true },
              ],
            },
            {
              title: l('方案 B：Anthropic 原生', 'Option B: Anthropic Native'),
              badge: l('支持 Prompt 缓存', 'Prompt Caching'),
              rows: [
                { label: 'API Provider', value: 'Anthropic', kind: 'select', copyable: false },
                { label: 'Use custom base URL', value: origin, kind: 'url', copyable: true, hint: l('先勾选此开关，再粘贴裸域名（不要加 /v1）', 'Check this box first, then paste bare origin') },
                { label: 'Anthropic API Key', value: apiKey, kind: 'apiKey', copyable: true },
                { label: 'Model', value: claudeConcreteModel, kind: 'model', copyable: true },
              ],
            },
          ],
        },
      ],
      verifyCommands: {
        unix: `curl ${v1Base}/models \\\n  -H "Authorization: Bearer ${apiKey}"`,
        powershell: `Invoke-RestMethod -Uri "${v1Base}/models" \`\n  -Headers @{ Authorization = "Bearer ${apiKey}" }`,
        cmd: `curl ${v1Base}/models -H "Authorization: Bearer ${apiKey}"`,
      },
      examplePrompts: [
        l('阅读当前打开的文件，排查潜在空指针与未处理异常。', 'Inspect the active file for null-safety issues and unhandled exceptions.'),
      ],
      tips: [
        l('在 VS Code 用 Claude Code 或 Codex 官方扩展，用 CC Switch 配好后重载窗口就能直接共享，不必重复填密钥。', 'Official Claude Code and Codex VS Code extensions inherit CC Switch configs automatically after reloading the window.'),
      ],
      faq: [
        {
          question: l('Cline / Roo Code 里的 Model ID 从哪找？', 'Where do I find valid Model IDs for Cline/Roo?'),
          answer: l('前往本站「模型广场」直接复制，或用你的密钥请求 GET /v1/models 获取准确列表。', 'Copy exact IDs from this site’s Model Plaza or GET /v1/models with your key.'),
        },
      ],
      troubleshooting: [
        {
          question: l('提示上下文或最大输出超限', 'Context window or max output error'),
          answer: l('检查扩展自定义模型配置里的 Max Output Tokens，不要超过目标模型的实际输出上限。', 'Check Max Output Tokens in the extension’s custom model settings so it stays within upstream limits.'),
        },
      ],
    },
  ]

  const keyConcepts: AgentConceptCard[] = [
    {
      title: l('单分组 vs 智能路由（怎么建 Key 最省事）', 'Single Group vs. Smart Routing'),
      description: l(
        '在本站创建 API 密钥时，单分组适合锁定单一平台和倍率；开启「智能路由」可以按优先级同时绑定多个不同平台分组——一把密钥就能反复点「导入到 CCS」配给所有 Agent，网关按协议与模型自动选路并粘住会话。',
        'Single-group keys lock to one platform and multiplier; Smart Routing binds multiple groups in order so one key can be imported into every CC Switch agent with protocol-aware routing and session stickiness.',
      ),
    },
    {
      title: l('为什么「导入到 CCS」只在明文回执里出现？', 'Where to find "Import to CCS"'),
      description: l(
        '出于安全考虑，密钥列表只展示脱敏前缀。创建密钥后的明文回执弹窗（或点击某行「查看密钥」输入登录密码本地解密后）会显示「导入到 CCS」按钮，点击即可通过 ccswitch:// 写入完整配置。',
        'Key lists only store masked prefixes. Click "Import to CCS" right in the newly created receipt—or click "Reveal Key" with your password anytime later to import that key into another agent.',
      ),
    },
    {
      title: l('自动带余额脚本 & 实时查用量', 'Built-in Balance Script & Usage Tracking'),
      description: l(
        '每次通过本站「导入到 CCS」，都会自动把余额与用量查询脚本一起写进 CC Switch（每 30 分钟刷新）；你也可以随时在本站「使用记录」查看每条请求的缓存命中率、Token 构成与真实扣费。',
        'Every "Import to CCS" link attaches a 30-minute balance query script for CC Switch. You can also inspect per-request cache hits and finalized billing under Console → Usage Records.',
      ),
    },
    {
      title: l('Base URL 口诀与自动容错', 'Base URL Rules & Auto-Folding'),
      description: l(
        '用「导入到 CCS」会自动填对所有地址。手动填时记住：Anthropic 填裸域名、OpenAI/Grok 填 /v1（这两类即使多写或漏写 /v1 网关都会自动纠正）；唯一例外是 Gemini 原生走 /v1beta，绝对不能加 /v1。',
        '"Import to CCS" fills every URL accurately. Manually: bare origin for Anthropic, /v1 for OpenAI/Grok (extra/missing /v1 is auto-folded), and bare origin only for Gemini (/v1beta).',
      ),
    },
  ]

  const tradeoffs: AgentTradeoffItem[] = [
    {
      left: l('CC Switch「应用」一键安装 + 站内一键导入', 'CC Switch Apps + Site "Import to CCS"'),
      right: l('站内「使用密钥」手动复制配置', 'Console "Use Key" Manual Config'),
      summary: l(
        '日常电脑开发首选 CC Switch：装智能体、切换本站多个密钥、看余额、管 MCP 全在一个界面；无桌面环境的远程 Linux 服务器或 CI 流水线用「使用密钥」复制环境变量/配置文件即可。',
        'Use CC Switch on macOS/Windows/Linux desktops for one-click installs, switching, MCP, and balance; use Console → "Use Key" snippets on headless servers or CI.',
      ),
    },
    {
      left: l('智能路由（一把 Key 通配多款 Agent）', 'Smart Routing Key'),
      right: l('按工具拆分单分组 Key', 'Per-Tool Single-Group Keys'),
      summary: l(
        '新手推荐一把智能路由 Key 省心通配并支持同平台故障自动兜底；需要给不同工具单独设额度上限、单独统计花费或锁定低倍率分组时，按工具拆成多把 Key。',
        'One Smart Routing key is easiest for beginners with automatic fallback; split into separate keys when you want per-agent spend caps or separate usage tracking.',
      ),
    },
    {
      left: l('终端 CLI Agent（Claude Code / Codex / OpenCode）', 'Terminal CLI Agents'),
      right: l('IDE / 插件（Cursor / Cline）', 'IDE / Extensions'),
      summary: l(
        '终端 Agent 擅长跨文件重构、自动跑测试和 Git 工作流，且全部支持 CC Switch 托管；习惯图形化边看 Diff 边改代码可选 Cursor 或 VS Code + Cline。',
        'Terminal agents excel at repo-wide edits, tests, and Git under CC Switch; Cursor and VS Code + Cline excel at visual inline diffs.',
      ),
    },
  ]

  const globalTroubleshooting: AgentAccordionItem[] = [
    {
      question: l('在「API 密钥」列表里没看到「导入到 CCS」按钮怎么办？', 'Where is the "Import to CCS" button in the API Keys table?'),
      answer: l(
        '导入需要完整密钥明文，因此按钮放在「新建密钥完成后的回执弹窗」和每行操作菜单的「查看密钥」解密弹窗中。点开回执即可看到「导入到 CCS」，且可以连续导入给多个不同应用。',
        'Importing requires the plaintext key, so the button lives inside the post-create receipt and the "Reveal Key" dialog. Open the receipt to import the same key into as many apps as you need.',
      ),
    },
    {
      question: l('点击「导入到 CCS」没反应或提示未安装 CC Switch', '"Import to CCS" does nothing or warns CC Switch is not installed'),
      answer: l(
        '深链依赖系统注册的 ccswitch:// 协议。Windows 请用 .msi 安装版（便携版需先手动启动一次）；如浏览器拦截外部协议请点击允许。也可以展开对应 Agent 指南中的「手动填写参数」在 CC Switch 里点 + 新增。',
        'Deeplinks rely on the ccswitch:// handler (use the .msi installer on Windows or launch portable once, and allow external protocol prompts). You can also add the fields manually inside CC Switch.',
      ),
    },
    {
      question: l('在 CC Switch 点了「启用」，但终端里启动 Agent 没生效或报 401', 'Activated in CC Switch, but terminal still fails or returns 401'),
      answer: l(
        '旧终端窗口里可能残留之前手动 export 过的环境变量（优先级高于配置文件）。关闭旧终端重新打开一个新窗口再运行启动命令；同时确认本站密钥已启用且余额充足。',
        'Stale shell environment variables override config files written by CC Switch. Open a fresh terminal window and verify your key is active with available balance.',
      ),
    },
    {
      question: l('403 Forbidden 或提示模型不可用（Model is not available）', '403 Forbidden or "Model is not available"'),
      answer: l(
        '403 通常是余额不足、密钥额度/时间窗限额触发、来源 IP 不在白名单或分组权限未开；模型不可用说明所选模型不在该密钥绑定的分组里。在「导入到 CCS」弹窗里直接从下拉列表选本密钥拉出来的模型最稳妥。',
        '403 points to balance, quota/window caps, IP allow-list, or group permissions; model unavailable means the bound group lacks that model. Pick a model from the auto-fetched dropdown in "Import to CCS".',
      ),
    },
    {
      question: l('在 CC Switch「应用」页安装某个智能体失败怎么办？', 'What if installing an agent inside CC Switch → Apps fails?'),
      answer: l(
        '检查网络代理与本地是否已安装 Node.js（部分工具如 Codex / Gemini CLI / Copilot CLI 依赖 npm）。安装前可在终端执行 node -v 确认环境正常，再回到 CC Switch 重试安装。',
        'Check your network proxy and ensure Node.js (npm) is installed (`node -v`), then retry Install inside CC Switch → Apps.',
      ),
    },
  ]

  const chatboxSiteUrl = zh ? 'https://chatboxai.app/zh' : 'https://chatboxai.app/en'
  const chatboxAndroidApkUrl = zh
    ? 'https://chatboxai.app/zh/install?download=android_apk'
    : 'https://chatboxai.app/en/install?download=android_apk'

  const mobileWorkflowSteps: MobileWorkflowStep[] = [
    {
      step: '01',
      title: l('获取并复制本站 API 密钥', 'Create or unlock & copy your API key'),
      where: l('本页密钥条（无需跳转）', 'In-page key bar'),
      description: l(
        '在本页直接创建、解锁或粘贴密钥并点「复制密钥」。推荐开启「智能路由」通配多模型，并避开标注「仅限 Claude Code」的分组。',
        'Create, unlock, or paste a key below and tap Copy Key. Turn on Smart Routing for multi-model access and avoid Claude Code-only groups.',
      ),
    },
    {
      step: '02',
      title: l('安装一款手机聊天 App', 'Install a native mobile chat app'),
      where: l('首推 Chatbox · 无需 CC Switch', 'Chatbox first · no CC Switch'),
      description: l(
        '手机端不需要 CC Switch。默认首选 Chatbox（iOS / Android 均支持）；也可选开源跨端 Kelivo、安卓旗舰 RikkaHub 或 Cherry Studio Mobile。',
        'Mobile does not need CC Switch. Start with Chatbox (iOS & Android), or pick open-source Kelivo, Android-native RikkaHub, or Cherry Studio Mobile.',
      ),
    },
    {
      step: '03',
      title: l('粘贴 Base URL 与密钥并开聊', 'Paste Base URL & key, then chat'),
      where: l('App 内自定义服务商', 'App → Custom Provider'),
      description: l(
        '按下方速查表或详情页逐项复制 Base URL 与密钥；Chatbox 请务必开启「改善网络兼容性」，拉取模型即可发出第一条消息。',
        'Copy the exact Base URL and key per field below. In Chatbox, turn ON "Improve Network Compatibility", fetch models, and start chatting.',
      ),
    },
  ]

  const mobileProtocolMatrix: MobileProtocolMatrixRow[] = [
    {
      appId: 'chatbox',
      appName: 'Chatbox',
      platformsLabel: 'iOS · Android',
      openaiBaseUrl: v1Base,
      claudeBaseUrl: v1Base,
      geminiBaseUrl: origin,
      geminiRuleNote: l('仅填裸域名！Chatbox 会自动拼接 /v1beta，严禁填 /v1 或 /v1beta', 'Bare origin ONLY! Chatbox auto-appends /v1beta — never add /v1 or /v1beta'),
      geminiBareOrigin: true,
    },
    {
      appId: 'kelivo',
      appName: 'Kelivo',
      platformsLabel: 'iOS · Android · HarmonyOS',
      openaiBaseUrl: v1Base,
      claudeBaseUrl: v1Base,
      geminiBaseUrl: v1BetaBase,
      geminiRuleNote: l('填 /v1beta（严禁填 /v1），内置请求地址实时预览', 'Use /v1beta (never /v1); live request URL preview built in'),
    },
    {
      appId: 'rikkahub',
      appName: 'RikkaHub',
      platformsLabel: 'Android',
      openaiBaseUrl: v1Base,
      claudeBaseUrl: v1Base,
      geminiBaseUrl: v1BetaBase,
      geminiRuleNote: l('不做自动补全、末尾勿加 /；Gemini 必写 /v1beta', 'No auto version suffix and no trailing /; Gemini must end with /v1beta'),
    },
    {
      appId: 'cherry-studio-mobile',
      appName: 'Cherry Studio Mobile',
      platformsLabel: 'iOS · Android',
      openaiBaseUrl: v1Base,
      claudeBaseUrl: v1Base,
      geminiBaseUrl: v1BetaBase,
      geminiRuleNote: l('填 /v1beta（严禁填 /v1），勿贴 /chat/completions 后缀', 'Use /v1beta (never /v1); do not paste /chat/completions'),
    },
  ]

  const mobileAgents: MobileAppGuide[] = [
    {
      id: 'chatbox',
      name: 'Chatbox',
      vendor: 'Chatbox',
      iconKey: 'chatbox',
      device: 'mobile',
      recommended: true,
      platforms: ['ios', 'android'],
      platformsLabel: 'iOS · Android',
      summary: l(
        '默认首选手机客户端，iOS / 安卓全覆盖，上手最省心。',
        'Default top pick for iOS & Android with the smoothest setup.',
      ),
      description: l(
        '支持 OpenAI 兼容、Claude 与 Gemini 自定义提供商。请在手机安装原生 App，填好地址与密钥后务必开启「改善网络兼容性」。',
        'Supports OpenAI-compatible, Claude, and Gemini custom providers. Install the native mobile app and enable "Improve Network Compatibility".',
      ),
      cardHighlight: l('全协议支持 · 官网免 Play 下 APK · 记得开「改善网络兼容性」', 'All protocols · Direct Android APK · Turn ON network compatibility'),
      siteGroupAdvice: l('推荐「智能路由」（避开仅限 Claude Code 的分组）', 'Smart Routing (avoid Claude Code-only groups)'),
      defaultProtocol: 'openai',
      protocols: [
        {
          id: 'openai',
          label: l('OpenAI 兼容', 'OpenAI Compatible'),
          badge: l('默认推荐', 'Recommended'),
          recommended: true,
          apiModeLabel: l('OpenAI API 兼容', 'OpenAI API Compatible'),
          baseUrl: v1Base,
          apiPathHint: l('API 路径保持留空，Chatbox 会自动补全 /chat/completions', 'Leave API Path empty so Chatbox appends /chat/completions'),
          endpointPath: '/v1/chat/completions',
          defaultModel: claudeConcreteModel,
          modelPresets: [claudeDefault, codexDefault, geminiDefault, 'deepseek-v4.1-flash'],
          siteGroupAdvice: l('推荐「智能路由」或通用 OpenAI / 对话分组（勿选仅限 Claude Code 的分组）', 'Smart Routing or general chat/OpenAI group (avoid Claude Code-only groups)'),
          ruleNote: l('API 主机填带 /v1 的地址，API 路径留空；并打开「改善网络兼容性」。', 'Set API Host to the /v1 URL, leave API Path blank, and turn ON "Improve Network Compatibility".'),
          extraRows: [
            { label: l('API 路径', 'API Path'), value: l('留空（保持默认）', 'Leave blank (default)'), kind: 'select', copyable: false },
            { label: l('改善网络兼容性', 'Improve Network Compatibility'), value: l('务必开启（原生直连绕过 CORS）', 'Turn ON (native direct, bypasses CORS)'), kind: 'select', copyable: false },
          ],
        },
        {
          id: 'claude',
          label: l('Claude 原生', 'Claude Native'),
          badge: l('Anthropic', 'Anthropic'),
          apiModeLabel: l('Claude API 兼容', 'Claude API Compatible'),
          baseUrl: v1Base,
          apiPathHint: l('API 路径保持留空', 'Leave API Path empty'),
          endpointPath: '/v1/messages',
          defaultModel: claudeConcreteModel,
          modelPresets: ['claude-sonnet-5-5', 'claude-opus-5-5', 'claude-sonnet-4-6'],
          siteGroupAdvice: l('Anthropic 通用分组 / 智能路由（避开仅限 Claude Code 的分组）', 'General Anthropic / Smart Routing (avoid Claude Code-only groups)'),
          ruleNote: l(`API 主机填 ${v1Base}，API 路径留空；即使多带 /v1，本站网关也会自动折叠。`, `Set API Host to ${v1Base} and leave API Path blank; this gateway folds duplicate /v1 prefixes automatically.`),
          extraRows: [
            { label: l('API 路径', 'API Path'), value: l('留空（保持默认）', 'Leave blank (default)'), kind: 'select', copyable: false },
            { label: l('改善网络兼容性', 'Improve Network Compatibility'), value: l('务必开启', 'Turn ON'), kind: 'select', copyable: false },
          ],
        },
        {
          id: 'gemini',
          label: l('Gemini 原生', 'Gemini Native'),
          badge: l('仅填裸域名', 'Bare origin only'),
          apiModeLabel: l('Google Gemini API 兼容', 'Google Gemini API Compatible'),
          baseUrl: origin,
          endpointPath: '/v1beta/models',
          defaultModel: geminiModel,
          modelPresets: ['gemini-4-neon', 'gemini-4-hydrogen', 'gemini-4-carbon', 'gemini-3.8-flash'],
          siteGroupAdvice: l('Gemini 分组 / 智能路由', 'Gemini / Smart Routing'),
          ruleNote: l('Chatbox 内部会无条件为 Gemini 拼接 /v1beta，因此 API 主机必须只填裸域名！', 'Chatbox unconditionally appends /v1beta for Gemini—API Host MUST be the bare origin only!'),
          pitfallNote: l('严禁填 /v1 或 /v1beta：填 /v1 会拼出 /v1/v1beta 报 404，填 /v1beta 会重复拼接导致失败。', 'Never enter /v1 or /v1beta: Chatbox appends /v1beta internally, so adding either suffix causes 404.'),
          extraRows: [
            { label: l('改善网络兼容性', 'Improve Network Compatibility'), value: l('务必开启', 'Turn ON'), kind: 'select', copyable: false },
          ],
        },
      ],
      downloads: [
        { label: l('iOS App Store 下载', 'iOS App Store'), platform: 'ios', href: 'https://apps.apple.com/app/chatbox-ai/id6471368056', primary: true },
        { label: l('Android 官网 APK（免 Play）', 'Android Official APK'), platform: 'android', href: chatboxAndroidApkUrl, primary: true },
        { label: 'Google Play', platform: 'play', href: 'https://play.google.com/store/apps/details?id=xyz.chatboxapp.chatbox' },
        { label: l('Chatbox 官网', 'Chatbox Website'), platform: 'web', href: chatboxSiteUrl },
      ],
      officialDocsUrl: chatboxSiteUrl,
      setupSteps: [
        {
          title: l('下载并安装 Chatbox 原生手机 App', 'Install the native Chatbox mobile app'),
          description: l(
            'iPhone / iPad 前往 App Store 安装；Android 用户可直接通过官网安装页下载 APK（无需 Google Play），也可从 Google Play 安装。请优先使用原生 App，勿使用网页版。',
            'Install from the iOS App Store, or download the direct Android APK from Chatbox’s install page (no Google Play required). Use the native mobile app rather than the web version.',
          ),
        },
        {
          title: l('进入自定义提供商页面', 'Open Add Custom Provider'),
          description: l(
            '打开 Chatbox → 点「设置」→「模型提供方」→ 点「添加」→ 滑到底部找到「自定义添加」→ 点击「添加自定义提供商」。',
            'Open Chatbox → Settings → Model Providers → Add → scroll to "Add Custom Provider".',
          ),
        },
        {
          title: l('选择 API 模式、复制参数并开启「改善网络兼容性」', 'Pick API Mode, copy parameters & enable network compatibility'),
          description: l(
            '在上方切换你需要的协议（新手推荐默认 OpenAI 兼容），按下表逐项点「复制」粘贴到 Chatbox 对应栏位，并把「改善网络兼容性」开关打开。',
            'Select your preferred protocol above (OpenAI Compatible recommended), copy each row into Chatbox, and turn ON "Improve Network Compatibility".',
          ),
          showProtocolParams: true,
          calloutTone: 'warning',
          calloutTitle: l('为什么必须打开「改善网络兼容性」？', 'Why enable "Improve Network Compatibility"?'),
          calloutText: l(
            '在原生手机 App 内开启该开关后，Chatbox 会使用 Capacitor 原生网络层直连本站网关，绕过 WebView 跨域（CORS）拦截，全程不经第三方中继服务器。如使用网页版则无法直连，因此请务必安装原生 App。',
            'Inside the native mobile app, this switch routes requests through Capacitor’s native HTTP layer directly to this gateway—bypassing WebView CORS without any third-party relay. Avoid the web app.',
          ),
        },
        {
          title: l('拉取模型、检查连通并开始对话', 'Fetch models, check connection & start chatting'),
          description: l(
            '在当前提供商页面滑到「模型」区点「获取」，勾选你想用的模型（或手动输入模型 ID）；再点「检查」确认显示通过，最后回到新对话页面顶部选好模型即可开聊。',
            'Scroll to Models, tap "Fetch" and enable the models you want (or enter a model ID), tap "Check" to verify, then pick the model in a new chat.',
          ),
        },
      ],
      examplePrompts: [
        l('帮我把这段语音转文字的碎片想法整理成 3 条清晰的待办清单。', 'Turn these rough voice notes into 3 clear action items.'),
        l('用通俗的例子解释一下 HTTP 缓存和 ETag 是怎么工作的。', 'Explain HTTP caching and ETag with a simple real-world analogy.'),
      ],
      tips: [
        l('一套「智能路由」密钥 + Chatbox 的 OpenAI 兼容模式，即可同时调用你密钥下有权限的 Claude、GPT、Gemini、DeepSeek 等模型。', 'A single Smart Routing key in OpenAI Compatible mode lets you chat with all models permitted for that key.'),
        l('想给 Gemini 单独配原生模式时，切记 API 主机只填裸域名，不要带 /v1 或 /v1beta。', 'If adding a separate Gemini Native provider, enter only the bare origin without /v1 or /v1beta.'),
      ],
      faq: [
        {
          question: l('开启「改善网络兼容性」会把密钥发给第三方服务器吗？', 'Does "Improve Network Compatibility" send my key to a third-party server?'),
          answer: l(
            '在官方原生 iOS / Android App 中不会。该选项会切换为 Capacitor 原生 HTTP 请求，由你的手机直接请求本站网关，仅用于绕过 WebView 的 CORS 限制。请勿把密钥填进第三方网页版。',
            'Not in the official native iOS / Android app. It switches to Capacitor native networking so requests go straight from your phone to this gateway, bypassing WebView CORS.',
          ),
        },
        {
          question: l('Chatbox 选 Gemini 兼容模式一直 404 怎么办？', 'Why does Gemini mode in Chatbox return 404?'),
          answer: l(
            'Chatbox 源码（normalizeGeminiHost）会自动在 Gemini 主机后无条件拼 /v1beta。请把 API 主机改回裸域名（删掉末尾 /v1 或 /v1beta）再点「检查」。',
            'Chatbox’s normalizeGeminiHost unconditionally appends /v1beta. Remove any /v1 or /v1beta suffix so API Host is the bare site origin, then Check again.',
          ),
        },
        {
          question: l('点「获取」拉不出模型或提示 403 / CLAUDE_CODE_ONLY？', 'Fetch fails or returns 403 / CLAUDE_CODE_ONLY?'),
          answer: l(
            '403 且提示 CLAUDE_CODE_ONLY 表示该密钥绑定了「仅限 Claude Code CLI 使用」的专属分组。请在本页新建一把绑定通用分组（或智能路由）的密钥再填回 Chatbox。',
            'A 403 CLAUDE_CODE_ONLY error means the key is bound to a Claude Code CLI-only group. Create a key on a general or Smart Routing group and paste it into Chatbox.',
          ),
        },
      ],
      troubleshooting: [
        {
          question: l('点「检查」提示网络错误或 Failed to fetch', 'Check fails with Network Error or Failed to fetch'),
          answer: l(
            '先确认已打开「改善网络兼容性」且使用的是原生 App（非网页版）；再核对 API 主机以 https:// 开头且没有多余空格，并用下方「浏览器内一键测试连通」验证密钥本身正常。',
            'Verify "Improve Network Compatibility" is ON in the native app, check for spaces or missing https:// in API Host, and run the in-browser connectivity test below.',
          ),
        },
      ],
    },
    {
      id: 'kelivo',
      name: 'Kelivo',
      vendor: 'Kelivo',
      iconKey: 'kelivo',
      device: 'mobile',
      openSource: true,
      platforms: ['ios', 'android', 'harmonyos'],
      platformsLabel: 'iOS · Android · HarmonyOS',
      summary: l(
        '纯净开源跨端聊天客户端，支持 iOS / Android / 鸿蒙。',
        'Clean open-source mobile client for iOS, Android & HarmonyOS.',
      ),
      description: l(
        '界面清爽、原生支持 OpenAI Responses API 与 Claude Prompt Caching，内置请求地址实时预览与自定义余额查询。',
        'Clean UI supporting OpenAI Responses API and Claude Prompt Caching, with live request URL preview and custom balance checks.',
      ),
      cardHighlight: l('开源纯净 · 支持 Responses API 与提示缓存 · 内置请求地址实时预览', 'Open-source · Responses API & Prompt Caching · Live URL preview'),
      siteGroupAdvice: l('推荐「智能路由」或按协议选对应分组', 'Smart Routing or matching platform group'),
      defaultProtocol: 'openai',
      protocols: [
        {
          id: 'openai',
          label: l('OpenAI 兼容', 'OpenAI Compatible'),
          badge: l('支持 Responses', 'Responses API'),
          recommended: true,
          apiModeLabel: 'OpenAI',
          baseUrl: v1Base,
          endpointPath: '/v1/chat/completions',
          defaultModel: codexModel,
          modelPresets: [codexDefault, claudeDefault, geminiDefault, 'deepseek-v4.1-flash'],
          siteGroupAdvice: l('OpenAI 分组 / 智能路由', 'OpenAI / Smart Routing'),
          ruleNote: l(`API Base URL 填 ${v1Base}；Kelivo 支持同时切换 Chat Completions 与 Responses API，且页面实时预览完整请求地址。`, `Set API Base URL to ${v1Base}. Kelivo supports both Chat Completions and Responses API with a live URL preview.`),
        },
        {
          id: 'claude',
          label: l('Claude 原生', 'Claude Native'),
          badge: l('支持 Prompt 缓存', 'Prompt Caching'),
          apiModeLabel: 'Claude',
          baseUrl: v1Base,
          endpointPath: '/v1/messages',
          defaultModel: claudeConcreteModel,
          modelPresets: ['claude-sonnet-5-5', 'claude-opus-5-5', 'claude-sonnet-4-6'],
          siteGroupAdvice: l('Anthropic 通用分组 / 智能路由（避开仅限 Claude Code 的分组）', 'General Anthropic / Smart Routing (avoid Claude Code-only groups)'),
          ruleNote: l(`API Base URL 填 ${v1Base}，可保留原生 Claude Prompt Caching 降低多轮长对话成本。`, `Set API Base URL to ${v1Base} to keep native Claude Prompt Caching for multi-turn chats.`),
        },
        {
          id: 'gemini',
          label: l('Gemini 原生', 'Gemini Native'),
          badge: l('必填 /v1beta', 'Use /v1beta'),
          apiModeLabel: 'Gemini',
          baseUrl: v1BetaBase,
          endpointPath: '/v1beta/models',
          defaultModel: geminiModel,
          modelPresets: ['gemini-4-neon', 'gemini-4-hydrogen', 'gemini-4-carbon', 'gemini-3.8-flash'],
          siteGroupAdvice: l('Gemini 分组 / 智能路由', 'Gemini / Smart Routing'),
          ruleNote: l(`Gemini 供应商的 API Base URL 必须填 ${v1BetaBase}，可通过 Kelivo 实时预览确认最终路径正确。`, `Gemini providers require ${v1BetaBase}—verify the full request path in Kelivo’s live URL preview.`),
          pitfallNote: l('严禁填 /v1：多写或改写为 /v1 会导致 Gemini 请求 404。', 'Never use /v1 for Gemini native—doing so returns 404.'),
        },
      ],
      downloads: [
        { label: l('iOS App Store 下载', 'iOS App Store'), platform: 'ios', href: 'https://apps.apple.com/app/kelivo/id6752122930', primary: true },
        { label: l('Android Releases APK', 'Android Releases APK'), platform: 'android', href: 'https://github.com/Chevey339/kelivo/releases/latest', primary: true },
        { label: l('官方使用指南', 'Official Guide'), platform: 'web', href: 'https://kelivo.psycheas.top/guide' },
      ],
      officialDocsUrl: 'https://kelivo.psycheas.top/guide',
      setupSteps: [
        {
          title: l('安装 Kelivo 客户端', 'Install Kelivo'),
          description: l(
            'iOS 用户在 App Store 搜索或点上方按钮安装；Android 用户前往 GitHub Releases 下载最新 APK 安装（同样支持 HarmonyOS）。',
            'Install from the iOS App Store or grab the latest Android APK from GitHub Releases (HarmonyOS is also supported).',
          ),
        },
        {
          title: l('新增供应商并开启启用开关', 'Add a provider and enable it'),
          description: l(
            '打开 Kelivo →「设置」→「供应商」→ 点右上角「+」→ 选择对应的供应商类型（OpenAI / Claude / Gemini）→ 确认打开「是否启用」。',
            'Open Kelivo → Settings → Providers → tap "+" in the top-right → pick provider type (OpenAI / Claude / Gemini) → toggle "Enabled" ON.',
          ),
        },
        {
          title: l('逐项填入 API Base URL 与 API Key', 'Copy API Base URL & API Key'),
          description: l(
            '在上方选好协议并逐项复制填入。填写时可留意 Kelivo 下方的「请求地址实时预览」，确认拼接出的完整地址无重复路径后再点「保存」。',
            'Pick your protocol above and copy each row. Check Kelivo’s built-in live request URL preview to verify there are no duplicate path segments, then tap Save.',
          ),
          showProtocolParams: true,
        },
        {
          title: l('获取模型、测试并开始对话', 'Fetch models, test & chat'),
          description: l(
            '保存后切换到该供应商的「模型」页 → 点「获取」拉取当前密钥可用模型并勾选 → 点「测试」确认通过 → 返回聊天界面选模型即可对话。',
            'Switch to the provider’s Models tab → tap Fetch to import permitted models → tap Test to confirm → choose a model in chat.',
          ),
        },
      ],
      examplePrompts: [
        l('帮我把下面这段英文产品说明润色成自然克制的中文介绍。', 'Polish this draft product description into clear, concise English.'),
        l('列出我这周学习 TypeScript 泛型的 5 天练习清单。', 'Create a 5-day practice plan to master TypeScript generics.'),
      ],
      tips: [
        l('Kelivo 支持配置自定义余额查询，可结合本站密钥自助查询接口随时在手机查看余额。', 'Kelivo supports custom balance queries so you can inspect your remaining balance directly on mobile.'),
        l('使用 Claude 原生模式时，可直接在 Kelivo 中享受 Prompt Caching 缓存优惠。', 'Use Claude Native mode in Kelivo to benefit from native Prompt Caching.'),
      ],
      faq: [
        {
          question: l('Kelivo 保存后在聊天页找不到刚加的供应商？', 'Provider does not show up in chat after saving?'),
          answer: l(
            '请返回「设置 → 供应商」点进该供应商，确认「是否启用」开关已打开，并在「模型」页至少拉取并勾选了 1 个模型。',
            'Reopen Settings → Providers, confirm "Enabled" is toggled ON, and ensure at least one model is fetched/enabled under Models.',
          ),
        },
        {
          question: l('Kelivo 配 Gemini 时实时预览出现 /v1/models 报错？', 'Gemini live preview shows /v1/models and fails?'),
          answer: l(
            `Gemini 原生协议走 /v1beta，请把 API Base URL 改为 ${v1BetaBase}（不要填 /v1）。`,
            `Gemini native uses /v1beta—set API Base URL to ${v1BetaBase} instead of /v1.`,
          ),
        },
      ],
      troubleshooting: [
        {
          question: l('点「测试」报 401 或 403', 'Test fails with 401 or 403'),
          answer: l(
            '401 请确认粘贴的密钥完整无空格；403 请确认密钥余额充足且绑定的是普通通用分组（而非仅限 Claude Code 的分组）。',
            '401 indicates an incomplete or disabled key; 403 means insufficient balance, quota cap, or a Claude Code-only group restriction.',
          ),
        },
      ],
    },
    {
      id: 'rikkahub',
      name: 'RikkaHub',
      vendor: 'RikkaHub',
      iconKey: 'rikkahub',
      device: 'mobile',
      openSource: true,
      platforms: ['android'],
      platformsLabel: 'Android',
      summary: l(
        '安卓原生旗舰开源客户端，支持扫码导入、提示缓存与查余额。',
        'Flagship native Android open-source client with QR import & caching.',
      ),
      description: l(
        '专为 Android 打造的原生高性能 AI 聊天应用。注意 RikkaHub 不做自动版本号补全，请按协议准确填写 /v1 或 /v1beta 且末尾不加 /。',
        'Native Android AI chat client with QR config import, Claude prompt caching, and balance checks. Note: RikkaHub does not auto-append version suffixes—enter exact /v1 or /v1beta with no trailing slash.',
      ),
      cardHighlight: l('仅 Android · 不自动补全路径（勿加尾斜杠）· 支持扫码导入与查余额', 'Android only · Exact path (no trailing /) · QR import & balance'),
      siteGroupAdvice: l('推荐「智能路由」或按协议选对应分组', 'Smart Routing or matching platform group'),
      defaultProtocol: 'openai',
      protocols: [
        {
          id: 'openai',
          label: l('OpenAI 兼容', 'OpenAI Compatible'),
          badge: l('默认推荐', 'Recommended'),
          recommended: true,
          apiModeLabel: 'OpenAI',
          baseUrl: v1Base,
          endpointPath: '/v1/chat/completions',
          defaultModel: claudeConcreteModel,
          modelPresets: [claudeDefault, codexDefault, geminiDefault, 'deepseek-v4.1-flash'],
          siteGroupAdvice: l('推荐「智能路由」或通用 OpenAI 分组', 'Smart Routing or general OpenAI group'),
          ruleNote: l(`RikkaHub 不做自动版本补全，必须完整填 ${v1Base} 且末尾不要加斜杠 /。`, `RikkaHub does not auto-complete version paths: enter ${v1Base} exactly with no trailing slash.`),
        },
        {
          id: 'claude',
          label: l('Claude 原生', 'Claude Native'),
          badge: l('支持 Prompt 缓存', 'Prompt Caching'),
          apiModeLabel: 'Claude',
          baseUrl: v1Base,
          endpointPath: '/v1/messages',
          defaultModel: claudeConcreteModel,
          modelPresets: ['claude-sonnet-5-5', 'claude-opus-5-5', 'claude-sonnet-4-6'],
          siteGroupAdvice: l('Anthropic 通用分组 / 智能路由（避开仅限 Claude Code 的分组）', 'General Anthropic / Smart Routing (avoid Claude Code-only groups)'),
          ruleNote: l(`必须完整填 ${v1Base} 且末尾不要加 /；原生支持 Claude 提示缓存。`, `Enter ${v1Base} with no trailing slash; native Claude prompt caching is supported.`),
        },
        {
          id: 'gemini',
          label: l('Gemini 原生', 'Gemini Native'),
          badge: l('必写 /v1beta', 'Must be /v1beta'),
          apiModeLabel: 'Gemini',
          baseUrl: v1BetaBase,
          endpointPath: '/v1beta/models',
          defaultModel: geminiModel,
          modelPresets: ['gemini-4-neon', 'gemini-4-hydrogen', 'gemini-4-carbon', 'gemini-3.8-flash'],
          siteGroupAdvice: l('Gemini 分组 / 智能路由', 'Gemini / Smart Routing'),
          ruleNote: l(`RikkaHub 不会自动补 /v1beta，Gemini 模式必须显式填 ${v1BetaBase} 且末尾不加 /。`, `RikkaHub does not auto-append /v1beta—enter ${v1BetaBase} explicitly with no trailing slash.`),
          pitfallNote: l('勿填裸域名或 /v1，也不要在末尾多加 /（例如写成 /v1beta/）。', 'Do not use bare origin, /v1, or a trailing slash like /v1beta/.'),
        },
      ],
      downloads: [
        { label: l('官网直下 APK', 'Official Direct Download'), platform: 'android', href: 'https://rikka-ai.com/download', primary: true },
        { label: l('GitHub Releases APK', 'GitHub Releases APK'), platform: 'android', href: 'https://github.com/rikkahub/rikkahub/releases/latest', primary: true },
        { label: 'Google Play', platform: 'play', href: 'https://play.google.com/store/apps/details?id=me.rerere.rikkahub' },
      ],
      officialDocsUrl: 'https://rikka-ai.com/download',
      setupSteps: [
        {
          title: l('在 Android 手机安装 RikkaHub', 'Install RikkaHub on Android'),
          description: l(
            'RikkaHub 为 Android 专属原生应用，推荐从官网直下或 GitHub Releases 下载 APK，也可在 Google Play 安装。',
            'RikkaHub is an Android-only native app—download directly from the official page, GitHub Releases, or Google Play.',
          ),
        },
        {
          title: l('进入提供商管理并添加提供商', 'Add a provider in Settings'),
          description: l(
            '打开左上角菜单 →「设置」→「提供商」→ 点击「添加提供商」→ 选择对应协议类型，并确认开启「启用」开关。',
            'Open top-left menu → Settings → Providers → Add Provider → pick the protocol type and toggle "Enabled" ON.',
          ),
        },
        {
          title: l('准确复制 API Base Url 与 API Key（末尾勿加 /）', 'Copy API Base Url & API Key (no trailing /)'),
          description: l(
            '在上方选好协议，逐项点击复制粘贴到 RikkaHub。注意 RikkaHub 不会自动补全路径版本号，也不要在网址末尾多打斜杠。',
            'Select your protocol above and copy each value into RikkaHub. RikkaHub does not auto-append /v1 or /v1beta, and expects no trailing slash.',
          ),
          showProtocolParams: true,
          calloutTone: 'warning',
          calloutTitle: l('路径填写提醒', 'Path formatting note'),
          calloutText: l(
            `RikkaHub 不做自动版本补全：OpenAI 与 Claude 填 ${v1Base}，Gemini 必须填 ${v1BetaBase}，末尾都不要加 /。`,
            `No auto version completion: use ${v1Base} for OpenAI/Claude and ${v1BetaBase} for Gemini, with no trailing slash.`,
          ),
        },
        {
          title: l('拉取可用模型、测试连接并保存', 'Fetch models, test connection & save'),
          description: l(
            '在「可用模型」区点击获取或手动添加模型 → 点「测试连接」确认成功 → 点「保存」即可开始对话（后续也可用扫码导入快速同步多台安卓设备）。',
            'Fetch or add models under Available Models → tap Test Connection → Save. You can also share configs across Android devices via QR code import.',
          ),
        },
      ],
      examplePrompts: [
        l('帮我把这篇长文章提炼成 5 个要点，并标出最关键的数据。', 'Summarize this long article into 5 key takeaways with the main numbers.'),
        l('用对比表格总结 JSON、YAML 和 TOML 各自的适用场景。', 'Compare JSON, YAML, and TOML in a concise table with best use cases.'),
      ],
      tips: [
        l('RikkaHub 支持扫码导入配置、Claude 提示缓存与自定义余额查询，重度安卓用户非常顺手。', 'RikkaHub supports QR config import, Claude prompt caching, and balance lookup out of the box.'),
      ],
      faq: [
        {
          question: l('为什么 RikkaHub 填了裸域名报 404？', 'Why does entering the bare domain return 404 in RikkaHub?'),
          answer: l(
            'RikkaHub 不会自动拼接 /v1 或 /v1beta。请按协议补全为 /v1（OpenAI / Claude）或 /v1beta（Gemini），且末尾不要加 /。',
            'RikkaHub does not auto-append /v1 or /v1beta. Include /v1 (OpenAI/Claude) or /v1beta (Gemini) without a trailing slash.',
          ),
        },
        {
          question: l('iPhone 可以安装 RikkaHub 吗？', 'Is RikkaHub available on iPhone / iOS?'),
          answer: l(
            '目前 RikkaHub 仅支持 Android。iPhone / iPad 用户请返回选择 Chatbox、Kelivo 或 Cherry Studio Mobile（苹果生态也可参考 OpenCat）。',
            'RikkaHub is Android-only. On iOS/iPadOS, pick Chatbox, Kelivo, or Cherry Studio Mobile (or OpenCat for Apple ecosystem users).',
          ),
        },
      ],
      troubleshooting: [
        {
          question: l('地址末尾多打了 / 导致连接报错', 'Trailing slash causes connection errors'),
          answer: l(
            '删掉 API Base Url 末尾的 /（确保正好以 /v1 或 /v1beta 结尾）再点击测试连接。',
            'Remove the trailing slash so API Base Url ends cleanly with /v1 or /v1beta, then test again.',
          ),
        },
      ],
    },
    {
      id: 'cherry-studio-mobile',
      name: 'Cherry Studio Mobile',
      vendor: 'Cherry Studio',
      iconKey: 'cherry-studio',
      device: 'mobile',
      openSource: true,
      statusBadge: l('v0.6.x 迭代中 · 桌面同步', 'v0.6.x · Desktop Sync'),
      platforms: ['ios', 'android'],
      platformsLabel: 'iOS · Android',
      summary: l(
        'Cherry Studio 官方移动端，适合桌面老用户配对同步配置。',
        'Official Cherry Studio mobile app—great for syncing from desktop.',
      ),
      description: l(
        '支持在单个自定义服务商里分别配置 OpenAI / Claude / Gemini 协议地址，并支持与电脑端 Cherry Studio 配对同步服务商与模型列表（当前 v0.6.x 快速迭代中）。',
        'Supports per-protocol endpoints inside one custom provider and pairs with Cherry Studio Desktop to sync providers & models (actively iterating in v0.6.x).',
      ),
      cardHighlight: l('支持桌面配对同步 · 单服务商多协议分填 · v0.6.x 迭代中', 'Desktop pairing sync · Multi-protocol provider · v0.6.x iterating'),
      siteGroupAdvice: l('推荐「智能路由」密钥（一把通配多协议）', 'Smart Routing key across protocols'),
      defaultProtocol: 'openai',
      protocols: [
        {
          id: 'openai',
          label: l('OpenAI 兼容', 'OpenAI Compatible'),
          badge: l('默认推荐', 'Recommended'),
          recommended: true,
          apiModeLabel: l('OpenAI 兼容', 'OpenAI Compatible'),
          baseUrl: v1Base,
          endpointPath: '/v1/chat/completions',
          defaultModel: claudeConcreteModel,
          modelPresets: [claudeDefault, codexDefault, geminiDefault, 'deepseek-v4.1-flash'],
          siteGroupAdvice: l('推荐「智能路由」或通用 OpenAI 分组', 'Smart Routing or general OpenAI group'),
          ruleNote: l(`填入 ${v1Base} 即可，切勿手动粘贴 /chat/completions 后缀。`, `Enter ${v1Base} only—do not paste /chat/completions at the end.`),
        },
        {
          id: 'claude',
          label: l('Claude 原生', 'Claude Native'),
          badge: l('Anthropic', 'Anthropic'),
          apiModeLabel: 'Anthropic / Claude',
          baseUrl: v1Base,
          endpointPath: '/v1/messages',
          defaultModel: claudeConcreteModel,
          modelPresets: ['claude-sonnet-5-5', 'claude-opus-5-5', 'claude-sonnet-4-6'],
          siteGroupAdvice: l('Anthropic 通用分组 / 智能路由（避开仅限 Claude Code 的分组）', 'General Anthropic / Smart Routing (avoid Claude Code-only groups)'),
          ruleNote: l(`填入 ${v1Base}，勿附加 /messages 路径。`, `Enter ${v1Base} without appending /messages.`),
        },
        {
          id: 'gemini',
          label: l('Gemini 原生', 'Gemini Native'),
          badge: l('必填 /v1beta', 'Use /v1beta'),
          apiModeLabel: 'Gemini',
          baseUrl: v1BetaBase,
          endpointPath: '/v1beta/models',
          defaultModel: geminiModel,
          modelPresets: ['gemini-4-neon', 'gemini-4-hydrogen', 'gemini-4-carbon', 'gemini-3.8-flash'],
          siteGroupAdvice: l('Gemini 分组 / 智能路由', 'Gemini / Smart Routing'),
          ruleNote: l(`Gemini 协议地址请填写 ${v1BetaBase}（严禁填 /v1）。`, `Set the Gemini endpoint to ${v1BetaBase} (never /v1).`),
          pitfallNote: l('严禁填 /v1，也不要粘贴具体模型或 :generateContent 后缀。', 'Never enter /v1 or paste a model/:generateContent suffix.'),
        },
      ],
      downloads: [
        { label: l('iOS App Store 下载', 'iOS App Store'), platform: 'ios', href: 'https://apps.apple.com/app/id6809783714', primary: true },
        { label: l('Android Releases APK', 'Android Releases APK'), platform: 'android', href: 'https://github.com/CherryHQ/cherry-studio-app/releases/latest', primary: true },
        { label: l('官网下载页', 'Official Download'), platform: 'web', href: 'https://www.cherry-ai.com/download' },
      ],
      officialDocsUrl: 'https://www.cherry-ai.com/download',
      setupSteps: [
        {
          title: l('安装 Cherry Studio Mobile', 'Install Cherry Studio Mobile'),
          description: l(
            'iOS 前往 App Store 下载，Android 前往 GitHub Releases 下载 APK。当前移动端处于 v0.6.x 快速迭代期，建议保持更新到最新版本。',
            'Install from the iOS App Store or Android GitHub Releases. Mobile is actively iterating in v0.6.x—keep it updated to the latest build.',
          ),
        },
        {
          title: l('方式 A：电脑端配对同步（老用户最省事）', 'Option A: Pair & sync from Cherry Studio Desktop'),
          description: l(
            '如果你已在电脑端 Cherry Studio 配好本站，直接打开桌面端同步/配对功能扫码导入，即可把服务商、API 密钥和模型清单一次性同步到手机。',
            'Already configured on Cherry Studio Desktop? Use desktop pairing/sync to transfer your provider, key, and model list to mobile in one step.',
          ),
        },
        {
          title: l('方式 B：手机端手动新建自定义服务商', 'Option B: Manually add a custom provider on mobile'),
          description: l(
            '打开「设置」→「服务商」→ 新建自定义服务商。单个自定义服务商支持按 4 种协议分别填地址，请切换上方协议标签逐项复制（注意不要粘贴 /chat/completions 后缀）。',
            'Open Settings → Providers → add a custom provider. One custom provider can hold separate URLs per protocol—copy each field below without /chat/completions.',
          ),
          showProtocolParams: true,
        },
        {
          title: l('管理模型并验证连通', 'Manage models & verify connection'),
          description: l(
            '在服务商内点击拉取/管理模型，勾选可用模型并点检查连通，回到对话页选中模型即可开始使用。',
            'Fetch or select permitted models under the provider, run the connection check, and pick a model in chat.',
          ),
        },
      ],
      examplePrompts: [
        l('帮我把这两段中文草稿合并成一封简明礼貌的邮件。', 'Merge these two rough notes into one concise, polite email.'),
      ],
      tips: [
        l('Cherry Studio Mobile 当前在 v0.6.x 持续迭代；如果你更看重长期稳定或首次在手机配置，优先推荐 Chatbox 或 Kelivo。', 'Cherry Studio Mobile is actively evolving in v0.6.x; if you want the simplest first-time mobile setup, start with Chatbox or Kelivo.'),
      ],
      faq: [
        {
          question: l('为什么粘贴了完整 /v1/chat/completions 地址后报错？', 'Why does pasting the full /v1/chat/completions URL fail?'),
          answer: l(
            `Cherry Studio 只需要基础前缀（OpenAI / Claude 填 ${v1Base}，Gemini 填 ${v1BetaBase}），请删掉末尾的 /chat/completions 后重试。`,
            `Cherry Studio expects the base prefix only (${v1Base} for OpenAI/Claude, ${v1BetaBase} for Gemini)—remove /chat/completions.`,
          ),
        },
      ],
      troubleshooting: [
        {
          question: l('桌面同步后手机仍提示 403 或拉不出模型', 'Synced from desktop but still gets 403 or empty models'),
          answer: l(
            '确认电脑端导入的那把密钥不是「仅限 Claude Code」分组，且未设置仅限电脑出口的 IP 白名单。',
            'Verify the synced key is not restricted to a Claude Code-only group or locked to a desktop-only IP allow-list.',
          ),
        },
      ],
    },
  ]

  const mobileGlobalFaq: AgentAccordionItem[] = [
    {
      question: l('手机上需要安装 CC Switch 吗？', 'Do I need CC Switch on my phone?'),
      answer: l(
        '不需要。CC Switch 是给电脑端编程 Agent（Claude Code / Codex / Gemini CLI 等）用的桌面工具；手机上只需安装 Chatbox、Kelivo、RikkaHub 或 Cherry Studio Mobile 等原生聊天 App，把本站 Base URL 与 API 密钥复制进去就能直接聊天。',
        'No. CC Switch is only for desktop coding agents. On a phone, simply install a native chat app like Chatbox, Kelivo, RikkaHub, or Cherry Studio Mobile and paste your Base URL and API key.',
      ),
    },
    {
      question: l('Chatbox 的「改善网络兼容性」开关是什么原理？安全吗？', 'What does Chatbox’s "Improve Network Compatibility" switch do? Is it safe?'),
      answer: l(
        '在 Chatbox 原生手机 App 中打开「改善网络兼容性」后，请求会改走 Capacitor 原生网络层直接连接本站网关，用来绕过手机 WebView 的跨域（CORS）限制，不会把密钥发给第三方中继服务器。注意：该能力仅原生 App 具备，请勿使用网页版。',
        'In the native Chatbox mobile app, it routes requests through Capacitor’s native HTTP layer directly to this gateway to bypass WebView CORS—without going through a third-party relay. Always use the native app rather than the web version.',
      ),
    },
    {
      question: l('为什么 Chatbox 的 Gemini 填裸域名，而 Kelivo / RikkaHub / Cherry Studio 填 /v1beta？', 'Why does Gemini take bare origin in Chatbox but /v1beta in Kelivo, RikkaHub, and Cherry Studio?'),
      answer: l(
        '因为客户端拼接逻辑不同：Chatbox 源码（normalizeGeminiHost）会无条件在 Gemini 主机后自动加 /v1beta，手动多写反而会 404；而 Kelivo、RikkaHub 与 Cherry Studio 要求显式填写 /v1beta。唯一共同铁律是：4 款 App 的 Gemini 原生模式都绝对不要填 /v1！',
        'Client URL builders differ: Chatbox unconditionally appends /v1beta internally, so extra suffixes 404, whereas Kelivo, RikkaHub, and Cherry Studio expect /v1beta explicitly. One universal rule: NEVER enter /v1 for Gemini native in any app.',
      ),
    },
    {
      question: l('手机 App 测试连接返回 403 或提示 CLAUDE_CODE_ONLY 怎么解决？', 'How do I fix 403 or CLAUDE_CODE_ONLY in mobile apps?'),
      answer: l(
        '这说明当前密钥绑定了「仅限 Claude Code 客户端」的专属分组，普通手机聊天 App 无法使用该分组。请在上方密钥条新建一把密钥，选择通用对话分组或开启「智能路由」绑定可用通用分组，再把新密钥复制到手机 App。',
        'Your key is bound to a group restricted to Claude Code CLI. Create a new key bound to a general group or Smart Routing (without Claude Code-only groups) and paste it into your mobile app.',
      ),
    },
    {
      question: l('为什么推荐原生手机 App，而不是把密钥填进第三方在线聊天网页？', 'Why use a native mobile app instead of a third-party web chat site?'),
      answer: l(
        '原生 App 将 API 密钥保存在手机本地并直接请求本站网关；很多第三方网页版会把请求和密钥先发到对方代理服务器，不仅多一层延迟和风控拦截，还存在密钥泄露风险。',
        'Native mobile apps keep your API key locally on your device and connect directly to this gateway. Third-party web chat proxies often forward your key through their own servers, adding latency and security risk.',
      ),
    },
    {
      question: l('苹果全家桶（iPhone / iPad / Mac）还有其他推荐客户端吗？', 'Any other option for Apple ecosystem users (iPhone / iPad / Mac)?'),
      answer: l(
        `除了首推的 Chatbox、Kelivo 与 Cherry Studio Mobile，如果你深度使用苹果生态并需要 iCloud 跨设备同步，也可以在 App Store 选用 OpenCat，自定义 OpenAI 兼容填入 ${v1Base} 与本站密钥即可。`,
        `Alongside Chatbox, Kelivo, and Cherry Studio Mobile, Apple ecosystem users who want iCloud sync can also use OpenCat from the App Store with an OpenAI-compatible custom endpoint (${v1Base}) and your site key.`,
      ),
    },
  ]

  return {
    origin,
    v1BaseUrl: v1Base,
    v1BetaBaseUrl: v1BetaBase,
    ccSwitchUrl,
    ccSwitchRepoUrl: CC_SWITCH_REPO_URL,
    ccSwitchApps: CC_SWITCH_APPS,
    siteWorkflowSteps,
    agents,
    keyConcepts,
    tradeoffs,
    globalTroubleshooting,
    mobileWorkflowSteps,
    mobileProtocolMatrix,
    mobileAgents,
    mobileGlobalFaq,
  }
}

export function normalizeDeviceMode(value: unknown): AgentDeviceMode | null {
  if (typeof value !== 'string') return null
  const normalized = value.trim().toLowerCase()
  if (normalized === 'desktop' || normalized === 'mobile') return normalized
  return null
}

const MOBILE_UA_RE = /Android|webOS|iPhone|iPad|iPod|BlackBerry|IEMobile|Opera Mini|Mobile|HarmonyOS/i

export function detectDefaultDeviceMode(): AgentDeviceMode {
  if (typeof window === 'undefined' || typeof navigator === 'undefined') return 'desktop'
  const ua = navigator.userAgent || ''
  if (MOBILE_UA_RE.test(ua)) return 'mobile'
  if (typeof window.matchMedia === 'function') {
    const isNarrow = window.matchMedia('(max-width: 767px)')?.matches === true
    const isWide = window.matchMedia('(min-width: 768px)')?.matches === true
    // Only trust matchMedia when complementary queries agree on one side,
    // ignoring naive test stubs that return the same boolean for every query.
    if (isNarrow && !isWide) return 'mobile'
    if (isWide && !isNarrow) return 'desktop'
  }
  if (typeof window.innerWidth === 'number' && window.innerWidth > 0 && window.innerWidth < 768) {
    return 'mobile'
  }
  return 'desktop'
}

export function resolveAgentGuide(agents: AgentGuide[], agentId: unknown): AgentGuide | null {
  if (typeof agentId !== 'string') return null
  const normalized = agentId.trim().toLowerCase()
  if (!normalized) return null
  return agents.find((agent) => agent.id === normalized) ?? null
}

export function resolveMobileAgentGuide(mobileAgents: MobileAppGuide[], agentId: unknown): MobileAppGuide | null {
  if (typeof agentId !== 'string') return null
  const normalized = agentId.trim().toLowerCase()
  if (!normalized) return null
  return mobileAgents.find((agent) => agent.id === normalized) ?? null
}

export function resolveAgentDeviceForId(
  catalog: Pick<AgentSetupCatalog, 'agents' | 'mobileAgents'>,
  agentId: unknown,
): AgentDeviceMode | null {
  if (resolveMobileAgentGuide(catalog.mobileAgents, agentId)) return 'mobile'
  if (resolveAgentGuide(catalog.agents, agentId)) return 'desktop'
  return null
}
