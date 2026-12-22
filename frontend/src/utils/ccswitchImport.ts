import type { GroupPlatform } from '@/types'
import { extractHostname } from '@/utils/siteBrand'
import { hasUnsafeControlOrBackslash } from '@/utils/url'
import {
  hasControlChars,
  hasExplicitHttpAuthority,
  hasNonCanonicalIPv4Authority,
  isLocalOrPrivateHost,
  isUnsafeNonRoutableHost,
  stripControlChars,
} from '@/utils/magpieImport'

export const OPENAI_CC_SWITCH_CODEX_MODEL = 'gpt-6.2-sol'
export const GROK_CC_SWITCH_MODEL = 'grok-4.7'
export const CLAUDE_CC_SWITCH_MODEL = 'claude-sonnet-5-5'
export const GEMINI_CC_SWITCH_MODEL = 'gemini-4-neon'
export const MINIMAX_CC_SWITCH_MODEL = 'MiniMax-M4'
export const KIMI_CC_SWITCH_MODEL = 'kimi-k3.1-pro'
export const DEEPSEEK_CC_SWITCH_MODEL = 'deepseek-v4.1-flash'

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
  claude: ['claude-sonnet-5-5', 'claude-opus-5-5', 'claude-sonnet-4-6', 'claude-opus-4-6'],
  'claude-desktop': ['claude-sonnet-5-5', 'claude-opus-5-5', 'claude-sonnet-4-6', 'claude-opus-4-6'],
  gemini: ['gemini-4-neon', 'gemini-4-hydrogen', 'gemini-4-carbon', 'gemini-3.8-flash'],
  codex: ['gpt-6.2-sol', 'gpt-6.2-astra', 'gpt-6.1-sol', 'gpt-5.6-sol'],
  grokbuild: ['grok-4.7', 'grok-4.7-build-fast', 'grok-4.6', 'grok-4.5'],
  opencode: ['claude-sonnet-5-5', 'gpt-6.2-sol', 'gemini-4-neon', 'grok-4.7'],
  openclaw: ['gpt-6.2-sol', 'claude-sonnet-5-5', 'grok-4.7'],
  hermes: ['gpt-6.2-sol', 'claude-sonnet-5-5'],
  pi: ['gpt-6.2-sol', 'claude-sonnet-5-5', 'grok-4.7'],
  mcode: ['MiniMax-M4', 'MiniMax-M3.1-Flash', 'gpt-6.2-sol'],
  kimi: ['kimi-k3.1-pro', 'kimi-k3', 'gpt-6.2-sol'],
  dsh: ['deepseek-v4.1-flash', 'deepseek-v4-pro', 'gpt-6.2-sol'],
  agy: ['gemini-4-neon', 'gemini-4-hydrogen', 'gemini-3.8-flash'],
  omp: ['gpt-6.2-sol', 'claude-sonnet-5-5', 'grok-4.7']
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

const MAX_PROVIDER_NAME_LENGTH = 80

function encodeBase64Utf8(value: string): string {
  if (!value) return ''
  const bytes = new TextEncoder().encode(value)
  let binary = ''
  const chunkSize = 0x8000
  for (let i = 0; i < bytes.length; i += chunkSize) {
    binary += String.fromCharCode(...bytes.subarray(i, i + chunkSize))
  }
  return btoa(binary)
}

export function normalizeCcSwitchBaseUrl(baseUrl: string): string {
  if (typeof baseUrl !== 'string' || hasUnsafeControlOrBackslash(baseUrl)) return ''
  const trimmed = baseUrl.trim()
  if (!trimmed || !hasExplicitHttpAuthority(trimmed) || hasNonCanonicalIPv4Authority(trimmed)) return ''
  let url: URL
  try {
    url = new URL(trimmed)
  } catch {
    return ''
  }
  const protocol = url.protocol.toLowerCase()
  if (protocol !== 'http:' && protocol !== 'https:') return ''
  if (isUnsafeNonRoutableHost(url.hostname)) return ''
  if (protocol === 'http:' && !isLocalOrPrivateHost(url.hostname)) return ''
  url.username = ''
  url.password = ''
  url.hash = ''
  if (url.pathname === '/' && !url.search) {
    return url.origin
  }
  if (url.pathname.length > 1) {
    url.pathname = url.pathname.replace(/\/+$/, '') || '/'
  }
  return url.toString()
}

function withV1Endpoint(baseUrl: string, path = ''): string {
  const normalized = normalizeCcSwitchBaseUrl(baseUrl)
  if (!normalized) return ''
  const url = new URL(normalized)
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
    case 'kimi':
      return 'kimi'
    case 'deepseek':
      return 'dsh'
    case 'minimax':
      return 'mcode'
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
    case 'omp':
      return OPENAI_CC_SWITCH_CODEX_MODEL
    case 'gemini':
    case 'agy':
      return GEMINI_CC_SWITCH_MODEL
    case 'grokbuild':
      return GROK_CC_SWITCH_MODEL
    case 'mcode':
      return MINIMAX_CC_SWITCH_MODEL
    case 'kimi':
      return KIMI_CC_SWITCH_MODEL
    case 'dsh':
      return DEEPSEEK_CC_SWITCH_MODEL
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

export function sanitizeCcSwitchPreferredModel(preferredModel?: string | null): string {
  if (typeof preferredModel !== 'string') return ''
  return stripControlChars(preferredModel).trim()
}

export function buildCcSwitchModelSuggestions(
  available: string[],
  preferredModel?: string | null
): string[] {
  const preset = sanitizeCcSwitchPreferredModel(preferredModel)
  const seen = new Set<string>()
  const out: string[] = []
  if (preset) {
    seen.add(preset)
    out.push(preset)
  }
  for (const raw of available) {
    const id = typeof raw === 'string' ? raw.trim() : ''
    if (!id || seen.has(id)) continue
    seen.add(id)
    out.push(id)
  }
  return out
}

export function pickCcSwitchModel(
  preferred: string,
  available: string[],
  app?: CcSwitchApp,
  groupPreferredModel?: string | null
): string {
  const preset = sanitizeCcSwitchPreferredModel(groupPreferredModel)
  if (preset) return preset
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
  if (typeof apiKey !== 'string' || hasControlChars(apiKey)) {
    throw new Error('Invalid API key')
  }
  const endpoint = withV1Endpoint(baseUrl, '/models')
  if (!endpoint) {
    throw new Error('Invalid base URL')
  }
  const response = await fetch(endpoint, {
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
  const normalized = normalizeCcSwitchBaseUrl(baseUrl)
  if (!normalized) return ''
  if ((platform || 'anthropic') === 'antigravity') {
    const url = new URL(normalized)
    const pathname = url.pathname.replace(/\/+$/, '')
    url.pathname = pathname.endsWith('/antigravity') ? pathname : `${pathname}/antigravity`
    url.hash = ''
    return url.toString()
  }
  if (app === 'grokbuild') {
    return withV1Endpoint(normalized)
  }
  return normalized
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
  const normalizedBaseUrl = normalizeCcSwitchBaseUrl(input.baseUrl)
  if (!normalizedBaseUrl) return ''
  if (typeof input.apiKey !== 'string' || hasUnsafeControlOrBackslash(input.apiKey)) {
    return ''
  }

  const clientType = input.clientType ?? 'claude'
  const app = input.app ?? defaultCcSwitchApp(input.platform, clientType)
  const model =
    input.model !== undefined ? stripControlChars(input.model).trim() : defaultCcSwitchModel(app)
  const endpoint = resolveCcSwitchEndpoint(input.platform, app, normalizedBaseUrl)
  if (!endpoint) return ''

  const cleanedName = stripControlChars(input.providerName ?? '').trim()
  const providerName = (
    cleanedName ||
    extractHostname(normalizedBaseUrl) ||
    'API Gateway'
  ).slice(0, MAX_PROVIDER_NAME_LENGTH)

  const entries: [string, string][] = [
    ['resource', 'provider'],
    ['app', app],
    ['name', providerName],
    ['homepage', normalizedBaseUrl],
    ['endpoint', endpoint],
    ['apiKey', input.apiKey],
    ['configFormat', 'json'],
    ['usageEnabled', 'true'],
    ['usageScript', encodeBase64Utf8(input.usageScript ?? '')],
    ['usageAutoInterval', '30']
  ]

  if (model) {
    entries.splice(2, 0, ['model', model])
  }

  return `ccswitch://v1/import?${new URLSearchParams(entries).toString()}`
}
