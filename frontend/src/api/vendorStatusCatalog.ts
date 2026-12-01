export type VendorStatusCategory = 'overseas' | 'domestic' | 'gateway'
export type VendorStatusProbeMode = 'statuspage_v2' | 'google_incidents' | 'link_only'
export type VendorHealthStatus = 'operational' | 'degraded' | 'outage' | 'maintenance' | 'unknown'

export interface VendorStatusItem {
  id: string
  name_zh: string
  name_en: string
  category: VendorStatusCategory
  url: string
  description_zh: string
  description_en: string
  platforms: string[]
  probe_mode: VendorStatusProbeMode
  status: VendorHealthStatus
  status_description?: string
  incident_title?: string
  incident_url?: string
  checked_at?: string
  stale?: boolean
}

export interface VendorStatusSnapshot {
  updated_at: string
  stale: boolean
  refreshing: boolean
  active_incident_count: number
  vendors: VendorStatusItem[]
}

export const VENDOR_STATUS_CATALOG: readonly VendorStatusItem[] = [
  // Overseas mainstream model vendors
  {
    id: 'openai',
    name_zh: 'OpenAI (ChatGPT)',
    name_en: 'OpenAI (ChatGPT)',
    category: 'overseas',
    url: 'https://status.openai.com',
    description_zh: '涵盖 ChatGPT 网页端、API 接口（Chat Completions / Responses）、Codex 等',
    description_en: 'Covers ChatGPT web, API (Chat Completions / Responses), Codex, and related services',
    platforms: ['openai'],
    probe_mode: 'statuspage_v2',
    status: 'unknown',
  },
  {
    id: 'anthropic',
    name_zh: 'Anthropic (Claude)',
    name_en: 'Anthropic (Claude)',
    category: 'overseas',
    url: 'https://status.claude.com',
    description_zh: '涵盖 claude.ai、Claude API、Claude Code 及控制台状态',
    description_en: 'Covers claude.ai, Claude API, Claude Code, and Console status',
    platforms: ['anthropic'],
    probe_mode: 'statuspage_v2',
    status: 'unknown',
  },
  {
    id: 'google_ai_studio',
    name_zh: 'Google (AI Studio)',
    name_en: 'Google (AI Studio)',
    category: 'overseas',
    url: 'https://aistudio.google.com/status',
    description_zh: '开发者常用的 Gemini API 与 AI Studio 服务状态',
    description_en: 'Developer Gemini API and Google AI Studio service status',
    platforms: ['gemini', 'antigravity'],
    probe_mode: 'link_only',
    status: 'unknown',
  },
  {
    id: 'google_vertex_ai',
    name_zh: 'Google (Vertex AI)',
    name_en: 'Google (Vertex AI)',
    category: 'overseas',
    url: 'https://status.cloud.google.com',
    description_zh: '企业级 Google Cloud 与 Vertex AI 各区域运行状态',
    description_en: 'Enterprise Google Cloud and regional Vertex AI service health',
    platforms: ['gemini', 'antigravity'],
    probe_mode: 'google_incidents',
    status: 'unknown',
  },
  {
    id: 'google_gemini_app',
    name_zh: 'Google (Gemini 应用)',
    name_en: 'Google (Gemini App)',
    category: 'overseas',
    url: 'https://www.google.com/appsstatus/dashboard/',
    description_zh: '面向消费端与 Workspace 的 Gemini 网页/App 状态',
    description_en: 'Consumer and Google Workspace Gemini web/app service status',
    platforms: ['gemini', 'antigravity'],
    probe_mode: 'google_incidents',
    status: 'unknown',
  },
  {
    id: 'xai',
    name_zh: 'xAI (Grok)',
    name_en: 'xAI (Grok)',
    category: 'overseas',
    url: 'https://status.x.ai',
    description_zh: '涵盖 Grok 网页/移动端及 Grok API（全局与美区节点）',
    description_en: 'Covers Grok web/mobile apps and Grok API (global and US nodes)',
    platforms: ['grok', 'xai'],
    probe_mode: 'link_only',
    status: 'unknown',
  },
  {
    id: 'mistral',
    name_zh: 'Mistral AI',
    name_en: 'Mistral AI',
    category: 'overseas',
    url: 'https://status.mistral.ai',
    description_zh: '涵盖 Mistral 系列模型推理与 OCR 等 API 状态',
    description_en: 'Covers Mistral inference, OCR, and platform API status',
    platforms: ['mistral'],
    probe_mode: 'statuspage_v2',
    status: 'unknown',
  },
  {
    id: 'cohere',
    name_zh: 'Cohere',
    name_en: 'Cohere',
    category: 'overseas',
    url: 'https://status.cohere.com',
    description_zh: '涵盖 Command 对话模型、Embed 向量与 Rerank 重排接口',
    description_en: 'Covers Command chat models, Embed, and Rerank APIs',
    platforms: ['cohere'],
    probe_mode: 'statuspage_v2',
    status: 'unknown',
  },
  {
    id: 'perplexity',
    name_zh: 'Perplexity',
    name_en: 'Perplexity',
    category: 'overseas',
    url: 'https://status.perplexity.com',
    description_zh: '涵盖网页端、移动端 App 与 Sonar API 状态',
    description_en: 'Covers web, mobile apps, and Sonar API status',
    platforms: ['perplexity'],
    probe_mode: 'statuspage_v2',
    status: 'unknown',
  },

  // Domestic LLM & cloud platforms
  {
    id: 'deepseek',
    name_zh: 'DeepSeek (深度求索)',
    name_en: 'DeepSeek',
    category: 'domestic',
    url: 'https://status.deepseek.com',
    description_zh: '涵盖网页对话服务及各版本 API 接口延迟与故障记录',
    description_en: 'Covers web chat and API latency and incident history',
    platforms: ['deepseek'],
    probe_mode: 'link_only',
    status: 'unknown',
  },
  {
    id: 'moonshot',
    name_zh: '月之暗面 (Kimi)',
    name_en: 'Moonshot AI (Kimi)',
    category: 'domestic',
    url: 'https://status.moonshot.cn',
    description_zh: '涵盖 Moonshot AI 开放平台 API 实时与历史性能数据',
    description_en: 'Covers Moonshot AI open platform API real-time and historical performance',
    platforms: ['kimi', 'moonshot'],
    probe_mode: 'statuspage_v2',
    status: 'unknown',
  },
  {
    id: 'zhipu',
    name_zh: '智谱 AI (BigModel)',
    name_en: 'Zhipu AI (BigModel)',
    category: 'domestic',
    url: 'https://bigmodel.cn/status',
    description_zh: '涵盖 GLM 系列模型开放平台服务运行状态',
    description_en: 'Covers GLM series open platform service health',
    platforms: ['zhipu', 'glm'],
    probe_mode: 'link_only',
    status: 'unknown',
  },
  {
    id: 'aliyun',
    name_zh: '阿里云 (通义 / 百炼)',
    name_en: 'Alibaba Cloud (Qwen / Bailian)',
    category: 'domestic',
    url: 'https://status.aliyun.com',
    description_zh: '在「人工智能与机器学习」分类下按地域查看百炼平台状态',
    description_en: 'Check Bailian / Qwen status by region under AI & Machine Learning',
    platforms: ['qwen', 'dashscope'],
    probe_mode: 'link_only',
    status: 'unknown',
  },
  {
    id: 'baidu',
    name_zh: '百度智能云 (千帆)',
    name_en: 'Baidu AI Cloud (Qianfan)',
    category: 'domestic',
    url: 'https://cloud.baidu.com/status.html',
    description_zh: '可按产品筛选千帆大模型平台与文心接口健康状态',
    description_en: 'Filter health status for Qianfan LLM platform and ERNIE APIs',
    platforms: ['qianfan', 'baidu'],
    probe_mode: 'link_only',
    status: 'unknown',
  },

  // Routing gateway
  {
    id: 'openrouter',
    name_zh: 'OpenRouter',
    name_en: 'OpenRouter',
    category: 'gateway',
    url: 'https://status.openrouter.ai',
    description_zh: '如果通过聚合网关调用多厂商模型，可在此排查路由层自身是否异常',
    description_en: 'Check routing layer health when calling multi-vendor models via OpenRouter',
    platforms: ['openrouter'],
    probe_mode: 'link_only',
    status: 'unknown',
  },
] as const

export function buildFallbackVendorStatusSnapshot(): VendorStatusSnapshot {
  return {
    updated_at: '',
    stale: false,
    refreshing: false,
    active_incident_count: 0,
    vendors: VENDOR_STATUS_CATALOG.map((item) => ({
      ...item,
      platforms: [...item.platforms],
    })),
  }
}

export function isVendorIncidentActive(status: VendorHealthStatus): boolean {
  return status === 'degraded' || status === 'outage'
}

export function isSafeExternalStatusUrl(raw?: string): boolean {
  if (!raw) return false
  try {
    const parsed = new URL(raw)
    return parsed.protocol === 'https:'
  } catch {
    return false
  }
}

export function matchVendorsForPlatform(
  vendors: readonly VendorStatusItem[],
  platform: string,
): VendorStatusItem[] {
  const normalized = platform.trim().toLowerCase()
  if (!normalized) return []
  const matched = vendors.filter((item) =>
    item.platforms.some((p) => p.toLowerCase() === normalized),
  )
  // For Gemini / Antigravity platform headers, prioritize AI Studio & Vertex AI
  // and include Gemini App only when it has an active incident to keep headings compact.
  if (normalized === 'gemini' || normalized === 'antigravity') {
    return matched.filter(
      (item) => item.id !== 'google_gemini_app' || isVendorIncidentActive(item.status),
    )
  }
  return matched
}
