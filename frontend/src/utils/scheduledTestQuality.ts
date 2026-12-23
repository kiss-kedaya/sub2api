import type { ChanshuiQualityConfig, ChanshuiStopCondition, ChanshuiStopRule, ProbeReasoningEffort, TextProbe } from '@/types'

export const chanshuiSections = ['fingerprint', 'injection', 'hidden', 'cache', 'tools', 'web', 'knowledge', 'thinking', 'iq'] as const
export const probeMatchModes = ['equals', 'contains', 'regex', 'not_contains'] as const
export const probeReasoningEfforts = ['none', 'minimal', 'low', 'medium', 'high', 'xhigh', 'max'] as const
export const maxProbesPerPlan = 5
export const defaultProbeOutputTokens = 16
export const maxProbeOutputTokens = 4096
export const minProbeWeight = 0.1
export const maxProbeWeight = 10
export const maxProbePromptBytes = 4096
export const maxProbeExpectBytes = 512
export const maxProbePromptTotalBytes = 20480

export function normalizeProbeReasoningEffort(value?: string | null): ProbeReasoningEffort | '' {
  const compact = (value?.trim().toLowerCase() ?? '').replace(/[-_\s]+/g, '')
  if (!compact) return ''
  if (compact === 'extrahigh') return 'xhigh'
  return (probeReasoningEfforts as readonly string[]).includes(compact)
    ? (compact as ProbeReasoningEffort)
    : ''
}

function utf8ByteLength(value: string): number {
  return new TextEncoder().encode(value).length
}

export const defaultChanshuiStopCondition = (): ChanshuiStopCondition => ({ match: 'any', expected_model: '', rules: [{ type: 'fingerprint_mismatch' }] })
export const defaultProbeStopCondition = (): ChanshuiStopCondition => ({ match: 'any', expected_model: '', rules: [{ type: 'probe_failed', min_failed: 1 }] })
export const defaultChanshuiConfig = (): ChanshuiQualityConfig => ({
  base_url: 'https://chanshui.dev', protocol: 'auto', timeout: 360, sections: ['fingerprint'],
  stop_condition: defaultChanshuiStopCondition(),
})
export const defaultTextProbe = (): TextProbe => ({
  prompt: '', expect: '', match: 'equals', case_sensitive: false, max_output_tokens: defaultProbeOutputTokens, weight: 1, critical: true,
})
export const defaultProbeConfig = (): ChanshuiQualityConfig => ({
  base_url: 'https://chanshui.dev', protocol: 'auto', timeout: 30, sections: [],
  probes: [defaultTextProbe()], stop_condition: defaultProbeStopCondition(),
})

export function completeChanshuiConfig(config?: Partial<ChanshuiQualityConfig>): ChanshuiQualityConfig {
  const condition = config?.stop_condition || defaultChanshuiStopCondition()
  return { ...defaultChanshuiConfig(), ...config,
    sections: [...(config?.sections ?? ['fingerprint'])],
    stop_condition: { ...condition, rules: condition.rules.map(rule => ({ ...rule })) },
  }
}

function completeProbeStopCondition(condition?: ChanshuiStopCondition): ChanshuiStopCondition {
  if (!condition || !condition.rules?.length) return defaultProbeStopCondition()
  const rules = condition.rules
    .filter(rule => rule.type === 'probe_failed' || rule.type === 'total_score_below')
    .map(rule => rule.type === 'probe_failed'
      ? { type: rule.type, min_failed: rule.min_failed ?? 1 }
      : { type: rule.type, threshold: rule.threshold ?? null })
  if (!rules.length) return defaultProbeStopCondition()
  return { match: condition.match === 'all' ? 'all' : 'any', expected_model: '', rules }
}

export function completeProbeConfig(config?: Partial<ChanshuiQualityConfig>): ChanshuiQualityConfig {
  const probes = (config?.probes?.length ? config.probes : [defaultTextProbe()]).map(probe => {
    const { pattern, reasoning_effort: rawEffort, ...rest } = probe
    const match = rest.match || 'equals'
    let expect = rest.expect ?? ''
    if (match === 'regex' && pattern) expect = pattern
    const trimmedEffort = rawEffort?.trim() ?? ''
    const canonicalEffort = normalizeProbeReasoningEffort(trimmedEffort)
    return {
      ...rest,
      match,
      expect,
      case_sensitive: rest.case_sensitive === true,
      max_output_tokens: typeof rest.max_output_tokens === 'number' && rest.max_output_tokens > 0 ? rest.max_output_tokens : defaultProbeOutputTokens,
      ...(trimmedEffort ? { reasoning_effort: (canonicalEffort || trimmedEffort) as TextProbe['reasoning_effort'] } : {}),
      weight: typeof rest.weight === 'number' && rest.weight > 0 ? rest.weight : 1,
      critical: rest.critical !== false,
    }
  })
  const base = defaultProbeConfig()
  return {
    ...base,
    ...config,
    protocol: config?.protocol ?? base.protocol,
    timeout: config?.timeout ?? base.timeout,
    sections: [],
    probes,
    stop_condition: completeProbeStopCondition(config?.stop_condition),
  }
}

export function isQualityCheckProvider(provider?: string): provider is 'chanshui' | 'probe' {
  return provider === 'chanshui' || provider === 'probe'
}

function validProbe(probe: TextProbe): boolean {
  const prompt = probe.prompt?.trim()
  const expect = probe.expect?.trim()
  if (!prompt || !expect) return false
  if (!probeMatchModes.includes(probe.match)) return false
  // Regex syntax is validated by the backend (Go RE2); JS RegExp rejects valid
  // Go inline flags such as (?i). Enforce the backend's UTF-8 byte limits here.
  if (utf8ByteLength(prompt) > maxProbePromptBytes || utf8ByteLength(expect) > maxProbeExpectBytes) return false
  const tokens = probe.max_output_tokens ?? defaultProbeOutputTokens
  if (!Number.isInteger(tokens) || tokens < 1 || tokens > maxProbeOutputTokens) return false
  const rawEffort = probe.reasoning_effort?.trim() ?? ''
  if (rawEffort && !normalizeProbeReasoningEffort(rawEffort)) return false
  const weight = probe.weight ?? 1
  if (!Number.isFinite(weight) || weight < minProbeWeight || weight > maxProbeWeight) return false
  return true
}

export function isProbePolicyValid(config: ChanshuiQualityConfig): boolean {
  const probes = config.probes ?? []
  if (probes.length < 1 || probes.length > maxProbesPerPlan || !probes.every(validProbe)) return false
  if (probes.reduce((total, probe) => total + utf8ByteLength(probe.prompt?.trim() ?? ''), 0) > maxProbePromptTotalBytes) return false
  const policy = config.stop_condition || defaultProbeStopCondition()
  if (!['any', 'all'].includes(policy.match) || policy.rules.length < 1 || policy.rules.length > 10) return false
  return policy.rules.every(rule => {
    if (rule.type === 'probe_failed') {
      const minFailed = rule.min_failed
      return typeof minFailed === 'number' && Number.isInteger(minFailed) && minFailed >= 1 && minFailed <= probes.length
    }
    if (rule.type === 'total_score_below') {
      return typeof rule.threshold === 'number' && Number.isFinite(rule.threshold) && rule.threshold >= 0 && rule.threshold <= 100
    }
    return false
  })
}

export function isChanshuiPolicyValid(config: ChanshuiQualityConfig): boolean {
  const policy = config.stop_condition || defaultChanshuiStopCondition()
  const selected = (section: string) => config.sections.length === 0 || config.sections.includes(section)
  return ['any', 'all'].includes(policy.match) && policy.rules.length > 0 && policy.rules.length <= 10 && policy.rules.every(rule => {
    if (rule.type === 'fingerprint_mismatch') return selected('fingerprint')
    if (rule.type === 'total_score_below') return typeof rule.threshold === 'number' && Number.isFinite(rule.threshold) && rule.threshold >= 0 && rule.threshold <= 100 && !(config.sections.length === 1 && config.sections[0] === 'knowledge')
    return rule.type === 'section_status' && ['tools', 'web', 'cache', 'hidden', 'knowledge'].includes(rule.section || '') && selected(rule.section || '') && !!rule.status?.trim() && rule.status.length <= 64
  })
}

export function isQualityPolicyValid(provider: string | undefined, config: ChanshuiQualityConfig): boolean {
  return provider === 'probe' ? isProbePolicyValid(config) : isChanshuiPolicyValid(config)
}

export function defaultStopConditionFor(mode: 'chanshui' | 'probe'): ChanshuiStopCondition {
  return mode === 'probe' ? defaultProbeStopCondition() : defaultChanshuiStopCondition()
}

export function isProbeStopRule(rule: ChanshuiStopRule): boolean {
  return rule.type === 'probe_failed' || rule.type === 'total_score_below'
}

export function auditRecord(value: unknown): Record<string, unknown> {
  return value && typeof value === 'object' && !Array.isArray(value) ? value as Record<string, unknown> : {}
}

export function parseChanshuiReport(text: string): {
  provider: 'chanshui'; audit_id?: string; audit_status?: string; expires_at?: number; model?: string
  verdict?: Record<string, unknown>; probes?: unknown; skipped?: unknown
  decision?: { status: string; reason: string }
} | null {
  try {
    const result = JSON.parse(text)
    return result && result.provider === 'chanshui' ? result : null
  } catch { return null }
}

export interface ProbeReportEntry {
  id?: string
  status?: string
  matched?: boolean
  critical?: boolean
  weight?: number
  output?: string
  error?: string
  latency_ms?: number
}

export interface ProbeReport {
  provider: 'probe'
  model?: string
  probes?: ProbeReportEntry[]
  verdict?: { total?: { score?: number | null; max?: number; complete?: boolean }; probes?: Record<string, unknown> }
  decision?: { status: string; reason: string }
}

export function parseProbeReport(text: string): ProbeReport | null {
  try {
    const result = JSON.parse(text)
    if (!result || typeof result !== 'object' || Array.isArray(result) || result.provider !== 'probe') return null
    const probes = Array.isArray(result.probes)
      ? result.probes.filter((probe: unknown): probe is ProbeReportEntry => !!probe && typeof probe === 'object' && !Array.isArray(probe))
      : []
    const verdict = result.verdict && typeof result.verdict === 'object' && !Array.isArray(result.verdict) ? result.verdict : undefined
    const decision = result.decision && typeof result.decision === 'object' && !Array.isArray(result.decision) ? result.decision : undefined
    return { ...result, provider: 'probe', probes, verdict, decision } as ProbeReport
  } catch { return null }
}
