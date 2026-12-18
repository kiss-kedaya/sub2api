/**
 * 错误请求/用量明细共享的徽章配色与列映射。
 * 配色统一 bg-X-100/text-X-800 体系,与 UsageTable 一致。
 */

import type { UsageRequestType } from '@/types'

export type UsageRequestKind = UsageRequestType

/** 状态码徽章:≥500 红、429 紫、≥400 琥珀、其余灰 */
export function statusCodeBadgeClass(code: number): string {
  if (code >= 500) return 'bg-red-100 text-red-800 dark:bg-red-900 dark:text-red-200'
  if (code === 429) return 'bg-purple-100 text-purple-800 dark:bg-purple-900 dark:text-purple-200'
  if (code >= 400) return 'bg-amber-100 text-amber-800 dark:bg-amber-900 dark:text-amber-200'
  return 'bg-gray-100 text-gray-800 dark:bg-dark-700 dark:text-gray-200'
}

/** 请求类型徽章配色(cyber 红、claude 拒答橙、上游零输出琥珀描边、live 绿、ws 紫、stream 蓝、sync 灰、未知琥珀) */
export function requestTypeBadgeClass(kind: UsageRequestKind): string {
  if (kind === 'cyber') return 'bg-red-100 text-red-800 dark:bg-red-900 dark:text-red-200'
  if (kind === 'claude_refusal') return 'bg-orange-100 text-orange-800 dark:bg-orange-900 dark:text-orange-200'
  if (kind === 'upstream_zero_output') return 'bg-amber-100 text-amber-900 ring-1 ring-inset ring-amber-400/50 dark:bg-amber-900/80 dark:text-amber-200 dark:ring-amber-500/40'
  if (kind === 'live') return 'bg-emerald-100 text-emerald-800 dark:bg-emerald-900 dark:text-emerald-200'
  if (kind === 'ws_v2') return 'bg-violet-100 text-violet-800 dark:bg-violet-900 dark:text-violet-200'
  if (kind === 'stream') return 'bg-blue-100 text-blue-800 dark:bg-blue-900 dark:text-blue-200'
  if (kind === 'sync') return 'bg-gray-100 text-gray-800 dark:bg-dark-700 dark:text-gray-200'
  return 'bg-amber-100 text-amber-800 dark:bg-amber-900 dark:text-amber-200'
}

/** 请求类型 i18n 键(展示方自行 t()) */
export function requestTypeLabelKey(kind: UsageRequestKind): string {
  if (kind === 'cyber') return 'usage.cyber'
  if (kind === 'claude_refusal') return 'usage.claudeRefusal'
  if (kind === 'upstream_zero_output') return 'usage.upstreamZeroOutput'
  if (kind === 'live') return 'usage.live'
  if (kind === 'ws_v2') return 'usage.ws'
  if (kind === 'stream') return 'usage.stream'
  if (kind === 'sync') return 'usage.sync'
  return 'usage.unknown'
}

/**
 * 数字 request_type(1 同步/2 流式/3 WS/4 cyber/5 live/6 claude 拒答/7 上游零输出)→ kind;
 * 缺失时按 stream 布尔回退,两者都缺返回 null(展示为 -)。
 */
export function numericRequestTypeKind(
  requestType?: number | null,
  stream?: boolean | null
): UsageRequestKind | null {
  const rt = requestType ?? (stream == null ? 0 : stream ? 2 : 1)
  if (rt === 7) return 'upstream_zero_output'
  if (rt === 6) return 'claude_refusal'
  if (rt === 5) return 'live'
  if (rt === 4) return 'cyber'
  if (rt === 3) return 'ws_v2'
  if (rt === 2) return 'stream'
  if (rt === 1) return 'sync'
  return null
}

/** 错误表列 key → 后端 sort_by(status 列实际按 status_code 排序) */
export function mapErrorSortKey(key: string): string {
  return key === 'status' ? 'status_code' : key
}

/**
 * 错误请求筛选的常用状态码固定候选(管理端 + 用户端共用)。
 * 用固定列表而非「当前页出现过的码」派生,避免目标状态码只在后续页/筛选外时无法选中
 * ——后端 status_code 过滤对全量数据生效,选项不应被当前页数据限制。
 */
export const COMMON_ERROR_STATUS_CODES = [400, 401, 403, 404, 408, 413, 429, 499, 500, 502, 503, 504, 529]

export const CLIENT_DISCONNECTED_STATUS_CODE = 499

export function isClientDisconnectedStatus(code?: number | null): boolean {
  return code === CLIENT_DISCONNECTED_STATUS_CODE
}

/**
 * 格式化错误状态码展示文案。
 * HTTP 499 明确提示用户主动断开或用户网络问题，避免误判为平台故障。
 */
export function formatErrorStatusLabel(
  code: number | null | undefined,
  t: (key: string) => string
): string {
  if (!code) return '-'
  if (isClientDisconnectedStatus(code)) {
    return t('usage.errors.status499Badge')
  }
  return String(code)
}

/**
 * 格式化错误请求分类展示文案。
 * 499 统一展示为用户侧断开分类，避免被误标为「上游错误」。
 */
export function formatErrorCategoryLabel(
  statusCode: number | null | undefined,
  category: string,
  t: (key: string) => string
): string {
  if (isClientDisconnectedStatus(statusCode)) {
    return t('usage.errors.categories.client_disconnected')
  }
  return t(`usage.errors.categories.${category}`)
}

const GENERIC_CLIENT_DISCONNECTED_MESSAGES = new Set([
  'context canceled',
  'request canceled',
  'request cancelled',
  'client canceled',
  'client cancelled',
  'client closed request',
  'client disconnected',
])

function isGenericClientDisconnectedMessage(message: string): boolean {
  const lower = message.toLowerCase()
  return (
    GENERIC_CLIENT_DISCONNECTED_MESSAGES.has(lower) ||
    lower.includes('context canceled') ||
    lower.includes('client closed request') ||
    lower.includes('client disconnected')
  )
}

/**
 * 格式化错误消息。
 * 状态码为 499 且消息为空或仅包含通用取消文案时，展示面向用户的清晰说明。
 */
export function formatErrorMessageForStatus(
  statusCode: number | null | undefined,
  message: string | null | undefined,
  t: (key: string) => string
): string {
  const trimmed = (message ?? '').trim()
  if (isClientDisconnectedStatus(statusCode) && (!trimmed || isGenericClientDisconnectedMessage(trimmed))) {
    return t('usage.errors.status499Label')
  }
  return trimmed
}

/**
 * 格式化错误请求响应时间（<1s 用 ms，1s–59.9s 保留 1 位小数如 1.0s，>=60s 用 Xm Ys）。
 */
export function formatErrorDuration(ms?: number | null): string {
  if (ms == null || !Number.isFinite(ms) || ms < 0) return '-'
  if (ms < 1000) return `${Math.round(ms)}ms`
  if (ms < 60_000) return `${(ms / 1000).toFixed(1)}s`
  const totalSec = Math.round(ms / 1000)
  return `${Math.floor(totalSec / 60)}m ${totalSec % 60}s`
}

/**
 * 格式化错误响应正文展示：若为合法 JSON 对象或数组则缩进美化，否则原样返回。
 */
export function formatErrorBodyForDisplay(body?: string | null): string {
  const trimmed = (body ?? '').trim()
  if (!trimmed) return ''
  if (trimmed.startsWith('{') || trimmed.startsWith('[')) {
    try {
      const parsed = JSON.parse(trimmed)
      if (parsed && typeof parsed === 'object') {
        return JSON.stringify(parsed, null, 2)
      }
    } catch {
      // Keep original malformed/truncated payload intact.
    }
  }
  return trimmed
}

/**
 * 轻量剪贴板复制（不依赖 Pinia/Toast store，支持 HTTPS Clipboard API 与非安全上下文/弹窗内降级复制）。
 */
export async function copyTextSafe(text: string): Promise<boolean> {
  if (!text) return false
  if (typeof navigator !== 'undefined' && navigator.clipboard && typeof window !== 'undefined' && window.isSecureContext) {
    try {
      await navigator.clipboard.writeText(text)
      return true
    } catch {
      // Fall through to execCommand fallback.
    }
  }
  if (typeof document === 'undefined') return false
  const activeEl = document.activeElement instanceof HTMLElement ? document.activeElement : null
  const container =
    (activeEl?.closest?.('[role="dialog"], .modal-overlay') as HTMLElement | null) ?? document.body
  const textarea = document.createElement('textarea')
  textarea.value = text
  textarea.readOnly = false
  textarea.inputMode = 'none'
  textarea.setAttribute('aria-hidden', 'true')
  textarea.style.cssText =
    'position:fixed;left:-9999px;top:0;width:1px;height:1px;font-size:12pt;opacity:0;pointer-events:none'
  container.appendChild(textarea)
  textarea.focus({ preventScroll: true })
  textarea.select()
  textarea.setSelectionRange(0, textarea.value.length)
  try {
    return document.execCommand('copy')
  } catch {
    return false
  } finally {
    container.removeChild(textarea)
    activeEl?.focus?.({ preventScroll: true })
  }
}
