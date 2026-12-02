import type { GroupPlatform } from '@/types'
import { extractHostname } from '@/utils/siteBrand'

export const OPENAI_CC_SWITCH_CODEX_MODEL = 'gpt-5.6-sol'
export const GROK_CC_SWITCH_MODEL = 'grok-4.6'
export const CLAUDE_CC_SWITCH_MODEL = 'claude-sonnet-4-6'
export const GEMINI_CC_SWITCH_MODEL = 'gemini-2.5-pro'

export type CcSwitchClientType = 'claude' | 'gemini'

// Mirrors farion1231/cc-switch APP_IDS / AppType.
export type CcSwitchApp =
  | 'claude'
  | 'claude-desktop'
  | 'codex'
  | 'gemini'
  | 'grokbuild'
  | 'opencode'
  | 'openclaw'
  | 'hermes'
  | 'pi'
  | 'mcode'
  | 'kimi'
  | 'dsh'
  | 'agy'
  | 'omp'

// Keep the order in step with AppType::all() in farion1231/cc-switch (v4.0.26).
export const CC_SWITCH_APPS: CcSwitchApp[] = [
  'claude',
  'claude-desktop',
  'codex',
  'gemini',
  'grokbuild',
  'opencode',
  'openclaw',
  'hermes',
  'pi',
  'mcode',
  'kimi',
  'dsh',
  'agy',
  'omp'
]

export const CC_SWITCH_APP_LABEL_KEYS: Record<CcSwitchApp, string> = {
  claude: 'claude',
  'claude-desktop': 'claudeDesktop',
  codex: 'codex',
  gemini: 'gemini',
  grokbuild: 'grok',
  opencode: 'opencode',
  openclaw: 'openclaw',
  hermes: 'hermes',
  pi: 'pi',
  mcode: 'mcode',
  kimi: 'kimi',
  dsh: 'dsh',
  agy: 'agy',
  omp: 'omp'
}

// src-tauri/src/deeplink/parser.rs provider allowlist (v4.0.26): every app
// accepts provider deeplinks, including claude-desktop, pi and the Pi-family
// apps added in v4 (mcode / kimi / dsh / omp). Pi-family apps require a model.
export const CC_SWITCH_PROVIDER_DEEPLINK_APPS: readonly CcSwitchApp[] = CC_SWITCH_APPS

export const CC_SWITCH_MODEL_SUGGESTIONS: Record<CcSwitchApp, string[]> = {
  claude: ['claude-sonnet-4-6', 'claude-sonnet-5', 'claude-opus-4-6', 'claude-haiku-4-5-20251001'],
  'claude-desktop': ['claude-sonnet-4-6', 'claude-sonnet-5', 'claude-opus-4-6', 'claude-haiku-4-5-20251001'],
  gemini: ['gemini-2.5-pro', 'gemini-3-pro-preview'],
  codex: ['gpt-5.6-sol', 'gpt-5.6', 'gpt-5.5', 'gpt-5.4', 'gpt-5.4-mini'],
  grokbuild: ['grok-4.6', 'grok-4.5', 'grok-build-0.1'],
  opencode: ['gpt-5.6-sol', 'claude-sonnet-4-6', 'grok-4.6'],
  openclaw: ['gpt-5.6-sol', 'claude-sonnet-4-6', 'grok-4.6'],
  hermes: ['gpt-5.6-sol', 'claude-sonnet-4-6'],
  pi: ['gpt-5.6-sol', 'claude-sonnet-4-6', 'grok-4.6'],
  mcode: ['gpt-5.6-sol', 'claude-sonnet-4-6', 'grok-4.6'],
  kimi: ['gpt-5.6-sol', 'claude-sonnet-4-6', 'grok-4.6'],
  dsh: ['gpt-5.6-sol', 'deepseek-v4.1', 'claude-sonnet-4-6'],
  agy: ['gemini-2.5-pro', 'gemini-3-pro-preview'],
  omp: ['gpt-5.6-sol', 'claude-sonnet-4-6', 'grok-4.6']
}

export interface CcSwitchImportConfig {
  app: CcSwitchApp
  endpoint: string
  model?: string
}

export interface CcSwitchImportDeeplinkInput {
  baseUrl: string
  platform?: GroupPlatform | null
  clientType?: CcSwitchClientType
  providerName: string
  apiKey: string
  usageScript: string
  app?: CcSwitchApp
  model?: string
}

function withV1Endpoint(baseUrl: string, path = ''): string {
  const url = new URL(baseUrl)
  const pathname = url.pathname.replace(/\/+$/, '')
  url.pathname = `${pathname.endsWith('/v1') ? pathname : `${pathname}/v1`}${path}`
  url.hash = ''
  return url.toString()
}

export function isCcSwitchApp(value: string): value is CcSwitchApp {
  return (CC_SWITCH_APPS as readonly string[]).includes(value)
}

export function ccSwitchProviderDeeplinkSupported(app: CcSwitchApp): boolean {
  return (CC_SWITCH_PROVIDER_DEEPLINK_APPS as readonly string[]).includes(app)
}

export function defaultCcSwitchApp(
  platform: GroupPlatform | undefined | null,
  clientType: CcSwitchClientType = 'claude'
): CcSwitchApp {
  switch (platform || 'anthropic') {
    case 'antigravity':
      return clientType === 'gemini' ? 'gemini' : 'claude'
    case 'openai':
      return 'codex'
    case 'gemini':
      return 'gemini'
    case 'grok':
      return 'grokbuild'
    default:
      return 'claude'
  }
}

export function defaultCcSwitchModel(app: CcSwitchApp): string {
  switch (app) {
    case 'claude':
    case 'claude-desktop':
      return CLAUDE_CC_SWITCH_MODEL
    case 'codex':
      return OPENAI_CC_SWITCH_CODEX_MODEL
    case 'gemini':
      return GEMINI_CC_SWITCH_MODEL
    case 'grokbuild':
      return GROK_CC_SWITCH_MODEL
    case 'agy':
      return GEMINI_CC_SWITCH_MODEL
    case 'mcode':
    case 'kimi':
    case 'dsh':
    case 'omp':
      return OPENAI_CC_SWITCH_CODEX_MODEL
    default:
      return CLAUDE_CC_SWITCH_MODEL
  }
}

export function parseCcSwitchModelsList(payload: unknown): string[] {
  if (!payload || typeof payload !== 'object') return []
  const data = (payload as { data?: unknown }).data
  if (!Array.isArray(data)) return []
  const seen = new Set<string>()
  const ids: string[] = []
  for (const item of data) {
    let id = ''
    if (typeof item === 'string') {
      id = item.trim()
    } else if (item && typeof item === 'object') {
      const row = item as { id?: unknown; name?: unknown }
      if (typeof row.id === 'string') id = row.id.trim()
      else if (typeof row.name === 'string') id = row.name.trim()
    }
    if (!id || seen.has(id)) continue
    seen.add(id)
    ids.push(id)
  }
  return ids
}

const CC_SWITCH_APP_MODEL_MATCHERS: Partial<Record<CcSwitchApp, RegExp>> = {
  claude: /^claude/i,
  'claude-desktop': /^claude/i,
  codex: /^(gpt|o[134]|codex)/i,
  gemini: /^gemini/i,
  agy: /^gemini/i,
  grokbuild: /^grok/i,
  dsh: /^deepseek/i,
  kimi: /^(kimi|moonshot)/i,
  mcode: /^(minimax|abab)/i
}

export function pickCcSwitchModel(
  preferred: string,
  available: string[],
  app?: CcSwitchApp
): string {
  if (preferred && available.includes(preferred)) return preferred
  if (app && available.length > 0) {
    const matcher = CC_SWITCH_APP_MODEL_MATCHERS[app]
    if (matcher) {
      const matched = available.find((id) => matcher.test(id))
      if (matched) return matched
    }
  }
  if (available.length > 0) return available[0]
  return preferred
}

export async function fetchCcSwitchModels(
  baseUrl: string,
  apiKey: string,
  signal?: AbortSignal
): Promise<string[]> {
  const response = await fetch(withV1Endpoint(baseUrl, '/models'), {
    headers: { Authorization: `Bearer ${apiKey}` },
    signal
  })
  if (!response.ok) {
    throw new Error(`models ${response.status}`)
  }
  return parseCcSwitchModelsList(await response.json())
}

export function resolveCcSwitchEndpoint(
  platform: GroupPlatform | undefined | null,
  app: CcSwitchApp,
  baseUrl: string
): string {
  if ((platform || 'anthropic') === 'antigravity') {
    return `${baseUrl}/antigravity`
  }
  if (app === 'grokbuild') {
    return withV1Endpoint(baseUrl)
  }
  return baseUrl
}

export function resolveCcSwitchImportConfig(
  platform: GroupPlatform | undefined | null,
  clientType: CcSwitchClientType,
  baseUrl: string,
  selectedApp?: CcSwitchApp
): CcSwitchImportConfig {
  const app = selectedApp ?? defaultCcSwitchApp(platform, clientType)
  const config: CcSwitchImportConfig = {
    app,
    endpoint: resolveCcSwitchEndpoint(platform, app, baseUrl)
  }
  const model = defaultCcSwitchModel(app)
  if (model) {
    config.model = model
  }
  return config
}

export function buildCcSwitchImportDeeplink(input: CcSwitchImportDeeplinkInput): string {
  const clientType = input.clientType ?? 'claude'
  const app = input.app ?? defaultCcSwitchApp(input.platform, clientType)
  const model =
    input.model !== undefined ? input.model.trim() : defaultCcSwitchModel(app)
  const endpoint = resolveCcSwitchEndpoint(input.platform, app, input.baseUrl)
  const providerName =
    input.providerName.trim() || extractHostname(input.baseUrl) || 'API Gateway'
  const entries: [string, string][] = [
    ['resource', 'provider'],
    ['app', app],
    ['name', providerName],
    ['homepage', input.baseUrl],
    ['endpoint', endpoint],
    ['apiKey', input.apiKey],
    ['configFormat', 'json'],
    ['usageEnabled', 'true'],
    ['usageScript', btoa(input.usageScript)],
    ['usageAutoInterval', '30']
  ]

  if (model) {
    entries.splice(2, 0, ['model', model])
  }

  return `ccswitch://v1/import?${new URLSearchParams(entries).toString()}`
}
