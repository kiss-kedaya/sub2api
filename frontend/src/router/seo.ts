import type { RouteLocationNormalizedLoaded } from 'vue-router'

export interface RouteSeoMetaOptions {
  title?: string
  description?: string
  canonicalPath?: string
  indexable: boolean
  siteName?: string
  ogType?: 'website' | 'article'
}

const DEFAULT_SITE_NAME = 'AI API Gateway'
const MIN_SEO_DESCRIPTION_LENGTH = 55

function normalizeSiteName(siteName?: string): string {
  const trimmed = typeof siteName === 'string' ? siteName.trim() : ''
  return trimmed || DEFAULT_SITE_NAME
}

function upsertMetaTag(attr: 'name' | 'property', key: string, content: string): void {
  if (typeof document === 'undefined' || !document.head) return
  let el = document.head.querySelector(`meta[${attr}="${key}"]`) as HTMLMetaElement | null
  if (!content) {
    el?.remove()
    return
  }
  if (!el) {
    el = document.createElement('meta')
    el.setAttribute(attr, key)
    document.head.appendChild(el)
  }
  el.setAttribute('content', content)
}

function upsertCanonicalLink(href: string): void {
  if (typeof document === 'undefined' || !document.head) return
  let el = document.head.querySelector('link[rel="canonical"]') as HTMLLinkElement | null
  if (!href) {
    el?.remove()
    return
  }
  if (!el) {
    el = document.createElement('link')
    el.setAttribute('rel', 'canonical')
    document.head.appendChild(el)
  }
  el.setAttribute('href', href)
}

function resolveBrowserOrigin(): string {
  if (typeof window === 'undefined' || !window.location?.origin) return ''
  const origin = window.location.origin.trim()
  if (!origin || origin === 'null') return ''
  return origin.replace(/\/+$/, '')
}

function hasCJK(value: string): boolean {
  return /[\u3400-\u9fff]/.test(value)
}

/**
 * Ensures every SEO meta description is substantive (>=55 chars) so search engines
 * do not flag short endpoint-only strings such as "POST /v1/messages".
 */
export function expandSeoDescription(rawDescription: string, pageTitle: string, siteName?: string): string {
  const brand = normalizeSiteName(siteName)
  const cleanDesc = rawDescription.replace(/\s+/g, ' ').trim()
  const cleanTitle = pageTitle.replace(/\s+/g, ' ').trim()

  if (cleanDesc.length >= MIN_SEO_DESCRIPTION_LENGTH) {
    return cleanDesc
  }
  const preferChinese = hasCJK(cleanDesc) || hasCJK(cleanTitle) || hasCJK(brand)
  if (cleanDesc && cleanTitle) {
    return preferChinese
      ? `${brand} ${cleanTitle}（${cleanDesc}）完整开发指南：包含鉴权配置、请求参数、流式 SSE 与多语言 SDK 调用示例。`
      : `${brand} ${cleanTitle} (${cleanDesc}) API reference: authentication headers, request schema, SSE streaming, and SDK examples.`
  }
  if (cleanTitle) {
    return preferChinese
      ? `${brand} ${cleanTitle}——提供多模型统一 AI API 网关接入说明、协议兼容参考与实时用量查询服务。`
      : `${brand} ${cleanTitle} — unified multi-model AI API gateway documentation, protocol compatibility, and usage reference.`
  }
  return preferChinese
    ? `${brand} 提供多模型统一 AI API 网关服务，原生兼容 OpenAI、Anthropic 与 Gemini 协议，配备完整开发文档、模型广场与透明 Token 计费。`
    : `${brand} — unified multi-model AI API gateway compatible with OpenAI, Anthropic, and Gemini protocols with developer docs and transparent token billing.`
}

export function applyRouteSeoMeta(options: RouteSeoMetaOptions): void {
  if (typeof document === 'undefined' || !document.head) return

  const brand = normalizeSiteName(options.siteName)
  const title = (options.title ?? document.title ?? brand).trim() || brand
  const description = (options.description ?? '').trim()
  const robots = options.indexable ? 'index, follow' : 'noindex, nofollow'

  if (description) {
    upsertMetaTag('name', 'description', description)
  }
  upsertMetaTag('name', 'robots', robots)

  const origin = resolveBrowserOrigin()
  const canonicalPath = (options.canonicalPath ?? '').trim()
  const canonicalUrl = origin && canonicalPath ? `${origin}${canonicalPath}` : ''
  upsertCanonicalLink(canonicalUrl)

  if (options.indexable) {
    upsertMetaTag('property', 'og:type', options.ogType ?? 'website')
    upsertMetaTag('property', 'og:site_name', brand)
    upsertMetaTag('property', 'og:title', title)
    upsertMetaTag('property', 'og:description', description)
    upsertMetaTag('property', 'og:url', canonicalUrl)
    upsertMetaTag('name', 'twitter:card', 'summary')
    upsertMetaTag('name', 'twitter:title', title)
    upsertMetaTag('name', 'twitter:description', description)
  } else {
    upsertMetaTag('property', 'og:title', '')
    upsertMetaTag('property', 'og:description', '')
    upsertMetaTag('property', 'og:url', '')
    upsertMetaTag('name', 'twitter:title', '')
    upsertMetaTag('name', 'twitter:description', '')
  }
}

export function syncRouteSeo(
  route: Partial<Pick<RouteLocationNormalizedLoaded, 'name' | 'path' | 'params' | 'query' | 'meta'>>,
  siteName: string | undefined,
  siteSubtitle: string | undefined,
  resolvedTitle: string,
): void {
  if (typeof document === 'undefined' || !document.head) return

  const brand = normalizeSiteName(siteName)
  const rawPath = typeof route.path === 'string' && route.path.trim() ? route.path.trim() : ''
  const path = rawPath.length > 1 ? rawPath.replace(/\/+$/, '') : rawPath

  // DocsView and LegalDocumentView manage their own dynamic per-page SEO meta via watchers;
  // avoid clobbering them when route path is absent (unit tests) or handled by the view.
  if (!path) {
    const requiresAuth = route.meta?.requiresAuth !== false
    applyRouteSeoMeta({
      title: resolvedTitle,
      description: expandSeoDescription('', resolvedTitle, brand),
      indexable: !requiresAuth,
      siteName: brand,
    })
    return
  }

  if (path === '/' || path === '/home') {
    const sub = typeof siteSubtitle === 'string' ? siteSubtitle.trim() : ''
    const desc = sub.length >= 24 && sub.length <= 90
      ? `${brand}（${sub}）——多模型统一 AI API 网关，兼容 OpenAI、Anthropic 与 Gemini 协议，支持高速流式输出、模型广场比价与开发者文档一站式接入。`
      : `${brand} 提供多模型统一 AI API 网关服务，原生兼容 OpenAI Chat/Responses、Anthropic Messages 与 Gemini 协议，配备完整开发文档、模型广场与透明 Token 计费。`
    applyRouteSeoMeta({
      title: resolvedTitle,
      description: desc,
      canonicalPath: '/',
      indexable: true,
      siteName: brand,
      ogType: 'website',
    })
    return
  }

  if (path === '/model-plaza') {
    applyRouteSeoMeta({
      title: resolvedTitle,
      description: `浏览 ${brand} 模型广场：按平台与分组实时查看在线大语言模型、多模态与工具模型清单、上下文窗口及折后计费倍率，一键复制精确模型 ID。`,
      canonicalPath: '/model-plaza',
      indexable: true,
      siteName: brand,
      ogType: 'website',
    })
    return
  }

  if (path === '/key-usage') {
    applyRouteSeoMeta({
      title: resolvedTitle,
      description: `使用 ${brand} 密钥用量查询工具：无需登录控制台即可自助查询 API 密钥剩余额度、已消耗 Token、绑定分组与有效状态。`,
      canonicalPath: '/key-usage',
      indexable: true,
      siteName: brand,
      ogType: 'website',
    })
    return
  }

  if (path === '/docs' || path.startsWith('/legal/')) {
    // Detailed title, description, and canonicalPath are set by DocsView / LegalDocumentView.
    return
  }

  // Auth, console, admin, callback, setup, and unknown routes must not be indexed.
  applyRouteSeoMeta({
    title: resolvedTitle,
    description: `${brand} 开发者控制台与账户管理页面，支持 API 密钥管理、用量明细查询与模型接入配置。`,
    indexable: false,
    siteName: brand,
  })
}
